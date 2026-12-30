package wechatmp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
)

// menu_reply.go · 微信公众号自定义菜单 + 自动回复(重构后:以 owner 账号为单位)。
//
// 配置方为【中心(platform)/ 代理(agent)】号——由 admin-web / agent-web 配置;企业客户(portal)不再配置。
//
// 自定义菜单:存一棵 button 树 JSON,PublishMenu 调 cgi-bin/menu/create 下发微信。
// 自动回复:本系统填了「服务器配置(回调 URL+Token)」后,微信内置自动回复失效,必须在回调里自实现。
//   被关注回复(subscribe,单条)/ 关键词回复(keyword,多条)/ 收到消息默认回复(default,单条)。
//   匹配优先级:关键词(equal 优先于 contains,同类按 priority 大→小)→ 默认回复。

// accountForOwner 解析某 owner(platform/agent)号配置;未配置返回 error(配置类操作需先建号)。
func (s *Service) accountForOwner(ownerType string, agentTenantID int64) (*Account, error) {
	a, err := s.GetByOwner(ownerType, agentTenantID)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, errors.New("请先配置公众号(AppID/AppSecret)")
	}
	return a, nil
}

// ── 自定义菜单 ────────────────────────────────────────────────────────────────

// getMenuByAccount 取某号的菜单(无则 nil)。
func (s *Service) getMenuByAccount(mpAccountID int64) (*Menu, error) {
	var m Menu
	if err := s.db.Where("mp_account_id = ?", mpAccountID).First(&m).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &m, nil
}

// GetMenuForOwner 取某 owner 号的菜单(无号/无菜单均返回 nil,前端显示空)。
func (s *Service) GetMenuForOwner(ownerType string, agentTenantID int64) (*Menu, error) {
	a, err := s.GetByOwner(ownerType, agentTenantID)
	if err != nil || a == nil {
		return nil, err
	}
	return s.getMenuByAccount(a.ID)
}

// SaveMenuForOwner 保存(草稿)某 owner 号菜单树。menuJSON 必须是 {"button":[...]} 合法结构。仅落库,不下发微信。
func (s *Service) SaveMenuForOwner(ownerType string, agentTenantID int64, menuJSON string) (*Menu, error) {
	a, err := s.accountForOwner(ownerType, agentTenantID)
	if err != nil {
		return nil, err
	}
	if err := validateMenuJSON(menuJSON); err != nil {
		return nil, err
	}
	now := time.Now()
	existing, err := s.getMenuByAccount(a.ID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		m := &Menu{MPAccountID: a.ID, MenuJSON: menuJSON, Status: MenuStatusDraft, CreatedAt: now, UpdatedAt: now}
		if err := s.db.Create(m).Error; err != nil {
			return nil, err
		}
		return m, nil
	}
	if err := s.db.Model(&Menu{}).Where("id = ?", existing.ID).Updates(map[string]any{
		"menu_json":  menuJSON,
		"status":     MenuStatusDraft, // 改了内容回到未发布,提示需重新发布
		"updated_at": now,
	}).Error; err != nil {
		return nil, err
	}
	return s.getMenuByAccount(a.ID)
}

// PublishMenuForOwner 把某 owner 号当前菜单下发到微信(cgi-bin/menu/create)。
func (s *Service) PublishMenuForOwner(ctx context.Context, ownerType string, agentTenantID int64) (*Menu, error) {
	a, err := s.accountForOwner(ownerType, agentTenantID)
	if err != nil {
		return nil, err
	}
	if a.AccountType != AccountService || a.AppSecretCipher == "" {
		return nil, errors.New("自定义菜单需认证服务号(且已配置 AppSecret)")
	}
	m, err := s.getMenuByAccount(a.ID)
	if err != nil {
		return nil, err
	}
	if m == nil || strings.TrimSpace(m.MenuJSON) == "" {
		return nil, errors.New("请先保存菜单内容再发布")
	}
	token, err := s.getAccessToken(ctx, a)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if cerr := createMenu(ctx, token, json.RawMessage(m.MenuJSON)); cerr != nil {
		_ = s.db.Model(&Menu{}).Where("id = ?", m.ID).Updates(map[string]any{
			"status": MenuStatusFailed, "last_error": cerr.Error(), "updated_at": now,
		})
		return nil, cerr
	}
	_ = s.db.Model(&Menu{}).Where("id = ?", m.ID).Updates(map[string]any{
		"status": MenuStatusPublished, "last_error": "", "last_synced_at": now, "updated_at": now,
	})
	return s.getMenuByAccount(a.ID)
}

// DeleteMenuForOwner 删除某 owner 号的菜单(同时清空微信侧)。
func (s *Service) DeleteMenuForOwner(ctx context.Context, ownerType string, agentTenantID int64) error {
	a, err := s.GetByOwner(ownerType, agentTenantID)
	if err != nil || a == nil {
		return err
	}
	if a.AccountType == AccountService && a.AppSecretCipher != "" {
		if token, terr := s.getAccessToken(ctx, a); terr == nil {
			_ = deleteMenu(ctx, token) // best-effort 清空微信侧
		}
	}
	return s.db.Where("mp_account_id = ?", a.ID).Delete(&Menu{}).Error
}

// PullMenuForOwner 从微信反向拉取公众号【当前生效】菜单,降级映射成本系统模型后存为草稿。
//
// 返回 (菜单, imported=可表达的按钮数, needFix=类型不支持被转为占位待补的按钮数, err)。
// 存为草稿而非已发布:① 微信侧可能含本编辑器无法表达的类型(图文/小程序等),映射是有损的,
// 需人工核对补全后再「同步到微信」;② 避免误标「已同步」让用户以为无需再操作。
func (s *Service) PullMenuForOwner(ctx context.Context, ownerType string, agentTenantID int64) (*Menu, int, int, error) {
	a, err := s.accountForOwner(ownerType, agentTenantID)
	if err != nil {
		return nil, 0, 0, err
	}
	if a.AccountType != AccountService || a.AppSecretCipher == "" {
		return nil, 0, 0, errors.New("拉取菜单需认证服务号(且已配置 AppSecret)")
	}
	token, err := s.getAccessToken(ctx, a)
	if err != nil {
		return nil, 0, 0, err
	}
	resp, err := getCurrentSelfMenuInfo(ctx, token)
	if err != nil {
		return nil, 0, 0, err
	}
	if resp.IsMenuOpen != 1 || len(resp.SelfMenuInfo.Button) == 0 {
		return nil, 0, 0, errors.New("该公众号当前未设置自定义菜单(微信侧为空),无可拉取内容")
	}
	menuJSON, imported, needFix, err := selfMenuToInternal(resp.SelfMenuInfo.Button)
	if err != nil {
		return nil, 0, 0, err
	}
	m, err := s.SaveMenuForOwner(ownerType, agentTenantID, menuJSON)
	if err != nil {
		return nil, 0, 0, err
	}
	return m, imported, needFix, nil
}

// selfMenuToInternal 把微信 get_current_selfmenu_info 的按钮树转成本系统内部 {"button":[...]}。
// 本编辑器仅支持 click(带 key)/ view(带 url)两种叶子;其它类型无法表达 → 降级为空 Key 的 click 占位(计入 needFix)。
func selfMenuToInternal(src []selfMenuButton) (string, int, int, error) {
	imported, needFix := 0, 0
	buttons := make([]any, 0, len(src))
	for _, b := range src {
		subs := parseSubButtons(b.SubButton)
		if len(subs) > 0 {
			subOut := make([]any, 0, len(subs))
			for _, sb := range subs {
				leaf, ok := leafToInternal(sb)
				if ok {
					imported++
				} else {
					needFix++
				}
				subOut = append(subOut, leaf)
			}
			buttons = append(buttons, map[string]any{"name": b.Name, "sub_button": subOut})
			continue
		}
		leaf, ok := leafToInternal(b)
		if ok {
			imported++
		} else {
			needFix++
		}
		buttons = append(buttons, leaf)
	}
	out, err := json.Marshal(map[string]any{"button": buttons})
	if err != nil {
		return "", 0, 0, err
	}
	return string(out), imported, needFix, nil
}

// leafToInternal 把一个叶子按钮映射成本系统支持的 click/view;
// 不支持的类型(news/text/img/voice/video/media_id/view_limited/scancode_*/pic_*/location_select 等)
// 降级为空 Key 的 click 占位(ok=false),保留名称,提示用户补全后再同步。
func leafToInternal(b selfMenuButton) (map[string]any, bool) {
	switch b.Type {
	case "view":
		if b.URL != "" {
			return map[string]any{"type": "view", "name": b.Name, "url": b.URL}, true
		}
	case "click":
		if b.Key != "" {
			return map[string]any{"type": "click", "name": b.Name, "key": b.Key}, true
		}
	case "miniprogram":
		// 小程序按钮的 url 是不支持小程序客户端的兜底跳转 → 退化为 view 保留可点性(丢失 appid/pagepath)。
		if b.URL != "" {
			return map[string]any{"type": "view", "name": b.Name, "url": b.URL}, true
		}
	}
	return map[string]any{"type": "click", "name": b.Name, "key": ""}, false
}

// validateMenuJSON 校验菜单 JSON:合法 {"button":[...]},≤3 个一级、每个 sub_button ≤5 个。
func validateMenuJSON(menuJSON string) error {
	type btn struct {
		Name      string `json:"name"`
		SubButton []struct {
			Name string `json:"name"`
		} `json:"sub_button"`
	}
	var doc struct {
		Button []btn `json:"button"`
	}
	if err := json.Unmarshal([]byte(menuJSON), &doc); err != nil {
		return fmt.Errorf("菜单 JSON 格式错误: %w", err)
	}
	if len(doc.Button) == 0 {
		return errors.New("菜单至少要有一个一级按钮")
	}
	if len(doc.Button) > 3 {
		return errors.New("一级菜单最多 3 个")
	}
	for i, b := range doc.Button {
		// 微信菜单名按 UTF-8 字节硬限:一级 ≤16 字节、二级 ≤60 字节(防绕过前端的脏 JSON 直发被微信拒)。
		if len(b.Name) > 16 {
			return fmt.Errorf("第 %d 个一级菜单名过长(微信限 16 字节)", i+1)
		}
		if len(b.SubButton) > 5 {
			return fmt.Errorf("第 %d 个一级菜单的子菜单最多 5 个", i+1)
		}
		for _, sb := range b.SubButton {
			if len(sb.Name) > 60 {
				return fmt.Errorf("第 %d 个一级菜单下有二级菜单名过长(微信限 60 字节)", i+1)
			}
		}
	}
	return nil
}

// ── 自动回复 ──────────────────────────────────────────────────────────────────

// ListAutoRepliesForOwner 列某 owner 号的全部自动回复规则。
func (s *Service) ListAutoRepliesForOwner(ownerType string, agentTenantID int64) ([]AutoReply, error) {
	a, err := s.GetByOwner(ownerType, agentTenantID)
	if err != nil || a == nil {
		return []AutoReply{}, err
	}
	var rows []AutoReply
	err = s.db.Where("mp_account_id = ?", a.ID).Order("reply_type ASC, priority DESC, id ASC").Find(&rows).Error
	return rows, err
}

// SaveAutoReplyInput 自动回复保存入参(以 owner 账号为单位)。
type SaveAutoReplyInput struct {
	ID            int64
	OwnerType     string
	AgentTenantID int64
	ReplyType     string
	Keyword       string
	MatchMode     string
	Content       string
	Priority      int
	Enabled       int8
}

// SaveAutoReplyForOwner 新建/更新一条自动回复规则。
func (s *Service) SaveAutoReplyForOwner(in SaveAutoReplyInput) (*AutoReply, error) {
	a, err := s.accountForOwner(in.OwnerType, in.AgentTenantID)
	if err != nil {
		return nil, err
	}
	switch in.ReplyType {
	case ReplyTypeSubscribe, ReplyTypeDefault:
		in.Keyword = ""
	case ReplyTypeKeyword:
		if strings.TrimSpace(in.Keyword) == "" {
			return nil, errors.New("关键词回复必须填写触发关键词")
		}
	default:
		return nil, errors.New("reply_type 必须是 subscribe / keyword / default")
	}
	if strings.TrimSpace(in.Content) == "" {
		return nil, errors.New("回复内容不能为空")
	}
	if in.MatchMode != MatchModeContains {
		in.MatchMode = MatchModeEqual
	}
	now := time.Now()
	row := &AutoReply{
		ID:          in.ID,
		MPAccountID: a.ID,
		ReplyType:   in.ReplyType,
		Keyword:     strings.TrimSpace(in.Keyword),
		MatchMode:   in.MatchMode,
		ContentType: ReplyContentText,
		Content:     in.Content,
		Priority:    in.Priority,
		Enabled:     norm01(in.Enabled),
		UpdatedAt:   now,
	}
	if in.ID > 0 {
		if err := s.db.Model(&AutoReply{}).Where("id = ? AND mp_account_id = ?", in.ID, a.ID).Updates(map[string]any{
			"reply_type": row.ReplyType, "keyword": row.Keyword, "match_mode": row.MatchMode,
			"content_type": row.ContentType, "content": row.Content, "priority": row.Priority,
			"enabled": row.Enabled, "updated_at": now,
		}).Error; err != nil {
			return nil, err
		}
		return row, nil
	}
	row.CreatedAt = now
	if err := s.db.Create(row).Error; err != nil {
		return nil, err
	}
	return row, nil
}

// DeleteAutoReplyForOwner 删除一条自动回复规则(强归属校验)。
func (s *Service) DeleteAutoReplyForOwner(ownerType string, agentTenantID, id int64) error {
	a, err := s.GetByOwner(ownerType, agentTenantID)
	if err != nil || a == nil {
		return err
	}
	return s.db.Where("id = ? AND mp_account_id = ?", id, a.ID).Delete(&AutoReply{}).Error
}

// ── 被动回复匹配(回调内,不分 owner,按 accountID 直查) ───────────────────────

// matchReply 按入站事件挑一条回复内容(空=无匹配)。
//   - subscribe 事件 → subscribe 规则
//   - text 消息 / CLICK 菜单事件 → 关键词规则(equal 优先,其次 contains,同类 priority 大先);无则 default
func (s *Service) matchReply(accountID int64, msgType, event, content, eventKey string) string {
	// 1) 被关注回复
	if msgType == "event" && event == "subscribe" {
		if c := s.firstReply(accountID, ReplyTypeSubscribe); c != "" {
			return c
		}
		return "" // 无被关注回复也允许(交回 HandleEvent 处理)
	}
	// 2) 关键词来源:文本消息内容 或 菜单 CLICK 的 key
	var keyText string
	switch {
	case msgType == "text":
		keyText = strings.TrimSpace(content)
	case msgType == "event" && event == "CLICK":
		keyText = strings.TrimSpace(eventKey)
	default:
		return "" // 其它消息类型暂不自动回复
	}
	if keyText == "" {
		return ""
	}
	if c := s.matchKeyword(accountID, keyText); c != "" {
		return c
	}
	// 3) 默认回复(仅文本消息回落;菜单 CLICK 无匹配不回默认,避免点菜单总弹默认语)
	if msgType == "text" {
		return s.firstReply(accountID, ReplyTypeDefault)
	}
	return ""
}

// firstReply 取某类型(subscribe/default)启用的第一条回复内容。
func (s *Service) firstReply(accountID int64, replyType string) string {
	var r AutoReply
	err := s.db.Where("mp_account_id = ? AND reply_type = ? AND enabled = 1", accountID, replyType).
		Order("priority DESC, id ASC").First(&r).Error
	if err != nil {
		return ""
	}
	return r.Content
}

// matchKeyword 关键词匹配:equal 全等优先,其次 contains 包含;同类按 priority 大→小。
func (s *Service) matchKeyword(accountID int64, text string) string {
	var rows []AutoReply
	if err := s.db.Where("mp_account_id = ? AND reply_type = ? AND enabled = 1", accountID, ReplyTypeKeyword).
		Find(&rows).Error; err != nil || len(rows) == 0 {
		return ""
	}
	// equal 优先于 contains;同类 priority 大→小(稳定:再按 id)。
	sort.SliceStable(rows, func(i, j int) bool {
		ei, ej := rows[i].MatchMode == MatchModeEqual, rows[j].MatchMode == MatchModeEqual
		if ei != ej {
			return ei // equal 在前
		}
		if rows[i].Priority != rows[j].Priority {
			return rows[i].Priority > rows[j].Priority
		}
		return rows[i].ID < rows[j].ID
	})
	for _, r := range rows {
		kw := strings.TrimSpace(r.Keyword)
		if kw == "" {
			continue
		}
		if r.MatchMode == MatchModeContains {
			if strings.Contains(text, kw) {
				return r.Content
			}
		} else if text == kw {
			return r.Content
		}
	}
	return ""
}

// BuildPassiveReply 据入站事件生成被动回复 XML(空=无需回复,调用方回 "success")。
// best-effort:任何错误都返回 nil(回 success),绝不让回复失败拖垮 5s 响应。
func (s *Service) BuildPassiveReply(account *Account, ev *eventMessage, encryptType string, timestamp int64, nonce string) []byte {
	if account == nil || ev == nil || ev.FromUserName == "" {
		return nil
	}
	content := s.matchReply(account.ID, ev.MsgType, ev.Event, ev.Content, ev.EventKey)
	if strings.TrimSpace(content) == "" {
		return nil
	}
	// 明文回复 XML:ToUserName=用户 openid,FromUserName=公众号原始 ID(入站的 ToUserName)。
	plain, err := buildTextReplyXML(ev.FromUserName, account.appOriginID(ev), content, timestamp)
	if err != nil {
		return nil
	}
	// 回复加密【只】跟随入站:入站是密文(encrypt_type=aes,安全模式)才加密回包;明文/兼容模式回明文。
	if encryptType != "aes" {
		return plain
	}
	aesKey, err := s.decryptedEncodingAESKey(account)
	if err != nil {
		return plain
	}
	out, err := buildEncryptedReplyXML(account.MPToken, aesKey, account.AppID, plain, timestamp, nonce)
	if err != nil {
		return plain
	}
	return out
}

// appOriginID 回复里的 FromUserName 用公众号原始 ID = 入站消息的 ToUserName(微信原始 gh_ 号)。
func (a *Account) appOriginID(ev *eventMessage) string {
	if ev != nil && ev.ToUserName != "" {
		return ev.ToUserName
	}
	return a.AppID
}
