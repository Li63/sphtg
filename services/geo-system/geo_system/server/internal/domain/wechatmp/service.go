package wechatmp

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

// Service 公众号域服务。密钥经中心 master_key 加密落库;access_token 进程内按 appid 缓存 + 单飞刷新。
type Service struct {
	db      *gorm.DB
	cipher  *crypto.Cipher
	siteURL string // 系统公网基址(= cfg.Site.URL),拼推送消息跳转链接;setter 注入,可空
	// nodeMode 独立节点形态:节点库里的 platform 行即【节点代理自己】的公众号。节点本地客户的
	// parent_agent_id 存的是【中心侧】代理 id(建客户时锚定归属,供联邦计费),节点库中不存在对应的
	// OwnerAgent 号,按中心语义解析会永远落空 → 节点形态下 ResolveForTenant 一律解析到本地 platform 行。
	// 这不构成白标泄漏:节点部署本身就是该代理的白标环境,platform 行就是代理自己的号。
	nodeMode bool
	// featureGate 「商学院·公众号推送渠道」能力闸(迁移0161,超管逐代理授权;app.go 注入,内含
	// 节点/中心分支):对某企业返回 false = 其上级代理未获授权(或节点已关闭)→ ResolveForTenant
	// 一律落空,表现同"未配置公众号":二维码、关注绑定、业务推送、运营学堂可见性全部随之停用
	// (单一收口)。nil/未注入 = 不设闸(现状语义)。
	featureGate func(tenantID int64) bool

	mu     sync.Mutex
	tokens map[string]tokenEntry // appid → 缓存 access_token(微信全局唯一、限频,必须缓存)
	qr     map[string]qrEntry    // "appid:scene" → 缓存带参二维码(避免每次加载都打接口/耗配额)
}

// SetSiteURL 注入系统公网基址(推送消息跳转链接用;setter 避免改构造签名)。
func (s *Service) SetSiteURL(u string) { s.siteURL = strings.TrimRight(strings.TrimSpace(u), "/") }

// SetNodeMode 标记独立节点形态(见 nodeMode 字段注释;setter 避免改构造签名)。
func (s *Service) SetNodeMode(on bool) { s.nodeMode = on }

// SetFeatureGate 注入「公众号推送渠道」总闸(见 featureGate 字段注释;setter 避免改构造签名)。
func (s *Service) SetFeatureGate(gate func(tenantID int64) bool) { s.featureGate = gate }

type tokenEntry struct {
	token   string
	expires time.Time
}

type qrEntry struct {
	url     string
	expires time.Time
}

func NewService(db *gorm.DB, c *crypto.Cipher) *Service {
	return &Service{db: db, cipher: c, tokens: map[string]tokenEntry{}, qr: map[string]qrEntry{}}
}

// ── 配置 CRUD ───────────────────────────────────────────────────────────────

// SaveInput 配置入参。AppSecret/EncodingAESKey 为空表示「不修改」(编辑场景沿用旧密文)。
type SaveInput struct {
	OwnerType      string
	AgentTenantID  int64 // owner_type=agent 时必填
	TenantID       int64 // owner_type=tenant 时必填(企业自有号所属企业)
	AppID          string
	AppSecret      string
	MPToken        string
	EncodingAESKey string
	AccountType    string
	Name           string
	QRImageURL     string
	Enabled        int8
}

// SaveAccount 新建/更新公众号配置(按 owner_type + agent_tenant_id + tenant_id upsert)。
func (s *Service) SaveAccount(in SaveInput) (*Account, error) {
	switch in.OwnerType {
	case OwnerPlatform:
		in.AgentTenantID, in.TenantID = 0, 0
	case OwnerAgent:
		in.TenantID = 0
		if in.AgentTenantID <= 0 {
			return nil, errors.New("代理公众号需指定 agent_tenant_id")
		}
	default:
		return nil, errors.New("owner_type 必须是 platform / agent")
	}
	in.AppID = strings.TrimSpace(in.AppID)
	now := time.Now()

	existing, _ := s.getByKey(in.OwnerType, in.AgentTenantID, in.TenantID)
	a := &Account{
		OwnerType:     in.OwnerType,
		AgentTenantID: in.AgentTenantID,
		TenantID:      in.TenantID,
		AppID:         in.AppID,
		MPToken:       strings.TrimSpace(in.MPToken),
		AccountType:   defaultAccountType(in.AccountType),
		Name:          strings.TrimSpace(in.Name),
		QRImageURL:    strings.TrimSpace(in.QRImageURL),
		Enabled:       in.Enabled,
		UpdatedAt:     now,
	}
	// 密钥:传了就加密,没传沿用旧密文(编辑不必重填密钥)。
	if strings.TrimSpace(in.AppSecret) != "" {
		ct, err := s.cipher.Encrypt([]byte(strings.TrimSpace(in.AppSecret)))
		if err != nil {
			return nil, err
		}
		a.AppSecretCipher = ct
	} else if existing != nil {
		a.AppSecretCipher = existing.AppSecretCipher
	}
	if strings.TrimSpace(in.EncodingAESKey) != "" {
		ct, err := s.cipher.Encrypt([]byte(strings.TrimSpace(in.EncodingAESKey)))
		if err != nil {
			return nil, err
		}
		a.EncodingAESKeyCipher = ct
	} else if existing != nil {
		a.EncodingAESKeyCipher = existing.EncodingAESKeyCipher
	}

	if existing != nil {
		a.ID = existing.ID
		a.CreatedAt = existing.CreatedAt
		if err := s.db.Model(&Account{}).Where("id = ?", existing.ID).Updates(map[string]any{
			"app_id":                  a.AppID,
			"app_secret_cipher":       a.AppSecretCipher,
			"mp_token":                a.MPToken,
			"encoding_aes_key_cipher": a.EncodingAESKeyCipher,
			"account_type":            a.AccountType,
			"name":                    a.Name,
			"qr_image_url":            a.QRImageURL,
			"enabled":                 a.Enabled,
			"updated_at":              now,
		}).Error; err != nil {
			return nil, err
		}
		// 改了凭据 → 清掉旧 token 缓存,强制下次重取。
		s.invalidateToken(a.AppID)
		return a, nil
	}
	a.CreatedAt = now
	if err := s.db.Create(a).Error; err != nil {
		return nil, err
	}
	return a, nil
}

// getByKey 按完整归属键 (owner_type, agent_tenant_id, tenant_id) 取配置。无则 (nil,nil)。
func (s *Service) getByKey(ownerType string, agentTenantID, tenantID int64) (*Account, error) {
	var a Account
	err := s.db.Where("owner_type = ? AND agent_tenant_id = ? AND tenant_id = ?",
		ownerType, agentTenantID, tenantID).First(&a).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// GetByOwner 按平台/代理归属取配置(tenant_id=0)。无则 (nil,nil)。
func (s *Service) GetByOwner(ownerType string, agentTenantID int64) (*Account, error) {
	if ownerType == OwnerPlatform {
		agentTenantID = 0
	}
	return s.getByKey(ownerType, agentTenantID, 0)
}

// GetByID 按 id 取(回调按 :bindingID 取配置用)。
func (s *Service) GetByID(id int64) (*Account, error) {
	var a Account
	if err := s.db.First(&a, id).Error; err != nil {
		return nil, err
	}
	return &a, nil
}

// resolveOwnerAgent 解析某租户的归属代理 id(自身是代理→自身;有 parent_agent_id→父代理;否则 0=平台直客)。
// 与 branding.ResolvePublisher 同口径,但这里只要 agentID。
func (s *Service) resolveOwnerAgent(tenantID int64) int64 {
	var org struct {
		OrgType       string `gorm:"column:org_type"`
		ParentAgentID int64  `gorm:"column:parent_agent_id"`
	}
	if err := s.db.Table("organizations").Select("org_type, parent_agent_id").
		Where("id = ?", tenantID).Scan(&org).Error; err != nil {
		return 0
	}
	if org.OrgType == "agent" {
		return tenantID
	}
	if org.ParentAgentID > 0 {
		return org.ParentAgentID
	}
	return 0
}

// ResolveForTenant 返回某企业【应关注】的公众号。无则 (nil,nil)。
//
// 白标命门(审查 high):归属某代理的客户/代理自身(agentID>0)只能拿到【该代理】的公众号,
// 代理未配/未启用即返回 nil(客户端不渲染入口),【绝不回落平台公众号】——否则会把平台品牌的
// 公众号名/二维码下发给代理白标客户,粉丝/线索归因也被吸入平台库。仅平台直客(agentID==0)
// 才回落平台公众号。与 branding.ResolvePublisher 的 belongsToAgent 分支真正同口径。
func (s *Service) ResolveForTenant(tenantID int64) (*Account, error) {
	// 能力闸(迁移0161):上级代理未获超管授权(或节点已关闭)→ 一律解析不到号,表现同未配置。
	// 这里是唯一收口:二维码、关注绑定校验、业务推送(push.go 三处)、OperationsAcademyEnabled
	// (学堂可见性)全经本函数,关闸即全停。
	if s.featureGate != nil && !s.featureGate(tenantID) {
		return nil, nil
	}
	// 独立节点:本地 platform 行即节点代理自己的号,所有本地客户一律解析到它。节点客户的
	// parent_agent_id 是中心侧代理 id,节点库无对应 OwnerAgent 行,走中心语义会永远落空(详见 nodeMode 注释)。
	if s.nodeMode {
		if a, _ := s.GetByOwner(OwnerPlatform, 0); a != nil && a.Enabled == 1 {
			return a, nil
		}
		return nil, nil
	}
	if agentID := s.resolveOwnerAgent(tenantID); agentID > 0 {
		if a, _ := s.GetByOwner(OwnerAgent, agentID); a != nil && a.Enabled == 1 {
			return a, nil
		}
		return nil, nil // 代理旗下客户:不回落平台,防白标泄漏
	}
	if a, _ := s.GetByOwner(OwnerPlatform, 0); a != nil && a.Enabled == 1 {
		return a, nil
	}
	return nil, nil
}

// OperationsAcademyEnabled 该企业的上级(代理/中心)是否已开启公众号(运营学堂)功能:有一个 enabled 的上级号
// 即视为已开启。供 portal 菜单/路由前置门控——上级未开启则其下企业客户完全不显示「运营学堂」。
func (s *Service) OperationsAcademyEnabled(tenantID int64) bool {
	a, _ := s.ResolveForTenant(tenantID)
	return a != nil
}

// ── access_token 缓存 + 单飞 ─────────────────────────────────────────────────

func (s *Service) invalidateToken(appID string) {
	s.mu.Lock()
	delete(s.tokens, appID)
	s.mu.Unlock()
}

// getAccessToken 取某公众号 access_token:命中未过期缓存直接用;否则解密 secret 重取并缓存。
// 用 s.mu 串行化(简单单飞),避免并发刷新互踩使 token 失效。
func (s *Service) getAccessToken(ctx context.Context, a *Account) (string, error) {
	if a == nil || a.AppID == "" || a.AppSecretCipher == "" {
		return "", errors.New("公众号未配置 AppID/AppSecret")
	}
	// 快路径:命中未过期缓存,锁内只做内存读后立即释放。
	s.mu.Lock()
	if e, ok := s.tokens[a.AppID]; ok && time.Now().Before(e.expires) {
		s.mu.Unlock()
		return e.token, nil
	}
	s.mu.Unlock()
	// 慢路径:解密 + HTTP 取 token 全在【锁外】执行(审查:此前在锁内做 8s 网络往返会阻塞所有
	// appid 的 token/二维码缓存读)。stable_token 幂等(force_refresh=false 返同一个),并发刷新不互踩,
	// 故无需锁内串行化。
	secretBytes, err := s.cipher.Decrypt(a.AppSecretCipher)
	if err != nil {
		return "", err
	}
	token, expiresIn, err := fetchAccessToken(ctx, a.AppID, string(secretBytes))
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	// 双检:期间可能有并发 goroutine 已写入更新的 token,优先复用不覆盖。
	if e, ok := s.tokens[a.AppID]; ok && time.Now().Before(e.expires) {
		s.mu.Unlock()
		return e.token, nil
	}
	// 提前 5 分钟过期,留刷新余量;下限 60s 防 stable_token 轮换窗口偶返小 expires_in 时负缓冲把缓存写到过去致反复重取(deep-review L-12)。
	buf := expiresIn - 300
	if buf < 60 {
		buf = 60
	}
	s.tokens[a.AppID] = tokenEntry{token: token, expires: time.Now().Add(time.Duration(buf) * time.Second)}
	s.mu.Unlock()
	return token, nil
}

// ── 关注者绑定(回调事件) ────────────────────────────────────────────────────

// HandleEvent 处理一条公众号事件(subscribe/unsubscribe/SCAN),落/更新 wechat_followers。
// account 由回调按 :bindingID 取得(必为代理/中心号);event 已验签解析。
//
// 重构后:关注者=企业运营者。带参 scene=bind_<tenantID>(兼容旧 ops_<tenantID>)→ 绑定该企业(is_operator=1)。
// 防伪造:scene 声称要绑的企业,其 ResolveForTenant 必须命中本回调号(=该企业的真实上级号),否则丢弃绑定
// (只记一个未绑定的关注者),杜绝伪造 scene 把自己绑到别家企业蹭推送。
func (s *Service) HandleEvent(account *Account, ev *eventMessage) {
	if account == nil || ev == nil || ev.FromUserName == "" {
		return
	}
	now := time.Now()
	switch ev.Event {
	case "subscribe", "SCAN":
		scene := sceneFromEventKey(ev.EventKey)
		boundTenant := bindTenantFromScene(scene)
		if boundTenant > 0 {
			if owner, _ := s.ResolveForTenant(boundTenant); owner == nil || owner.ID != account.ID {
				boundTenant = 0 // 归属校验不通过:不绑定(防越权)
			}
		}
		f := Follower{
			MPAccountID:  account.ID,
			OpenID:       ev.FromUserName,
			SceneValue:   scene,
			Subscribed:   1,
			SubscribedAt: &now,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		// upsert by (mp_account_id, open_id);已存在则置 subscribed=1 并刷新 scene/绑定。
		updates := map[string]any{"subscribed": 1, "subscribed_at": now, "updated_at": now}
		if scene != "" {
			updates["scene_value"] = scene
		}
		if boundTenant > 0 {
			f.BoundTenantID = boundTenant
			f.IsOperator = 1
			updates["bound_tenant_id"] = boundTenant
			updates["is_operator"] = 1 // 绑定即运营身份,一旦标记不回退
		}
		s.db.Where("mp_account_id = ? AND open_id = ?", account.ID, ev.FromUserName).
			Assign(updates).FirstOrCreate(&f)
	case "unsubscribe":
		s.db.Model(&Follower{}).
			Where("mp_account_id = ? AND open_id = ?", account.ID, ev.FromUserName).
			Updates(map[string]any{"subscribed": 0, "unsubscribed_at": now, "updated_at": now})
	}
}

// ListFollowers 列出某公众号的关注者(admin/agent 查看)。
func (s *Service) ListFollowers(mpAccountID int64, page, pageSize int) ([]Follower, int64, error) {
	q := s.db.Model(&Follower{}).Where("mp_account_id = ?", mpAccountID)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 20
	}
	var rows []Follower
	err := q.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error
	return rows, total, err
}

// ── 推送规则(wechat_push_rules) ──────────────────────────────────────────────

// GetPushRule 取某号某事件的推送规则(无则 nil)。
func (s *Service) GetPushRule(mpAccountID int64, eventType string) (*PushRule, error) {
	var r PushRule
	err := s.db.Where("mp_account_id = ? AND event_type = ?", mpAccountID, eventType).First(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// ListPushRulesForOwner 列某 owner 号(platform/agent)的全部推送规则。无号→空列表;
// 前端按 AllEventTypes() 渲染,缺失事件视为未配置(关闭)。
func (s *Service) ListPushRulesForOwner(ownerType string, agentTenantID int64) ([]PushRule, error) {
	a, err := s.GetByOwner(ownerType, agentTenantID)
	if err != nil || a == nil {
		return []PushRule{}, err
	}
	var rows []PushRule
	err = s.db.Where("mp_account_id = ?", a.ID).Order("event_type ASC").Find(&rows).Error
	return rows, err
}

// SavePushRuleInput 推送规则保存入参。
type SavePushRuleInput struct {
	OwnerType     string
	AgentTenantID int64
	EventType     string
	Enabled       int8
	TemplateID    string
	FieldMap      string // 模板字段→内容模板JSON(含{var});空=用内置默认
	ThresholdInt  int
}

// SavePushRuleForOwner upsert 一条推送规则(按 mp_account_id + event_type)。
func (s *Service) SavePushRuleForOwner(in SavePushRuleInput) (*PushRule, error) {
	if !isValidEventType(in.EventType) {
		return nil, errors.New("不支持的事件类型")
	}
	// 评分告警启用时阈值须 1-100:阈值<=0 会退化为"仅可见度为0时告警"(正常低分永不触发=静默失效,deep-review L-9)。
	if in.EventType == EventMetricAlarm && norm01(in.Enabled) == 1 && (in.ThresholdInt <= 0 || in.ThresholdInt > 100) {
		return nil, errors.New("启用评分告警需设置阈值(1-100)")
	}
	a, err := s.GetByOwner(in.OwnerType, in.AgentTenantID)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, errors.New("请先配置公众号")
	}
	fm, ferr := validateFieldMap(in.FieldMap)
	if ferr != nil {
		return nil, errors.New("模板字段内容格式错误(需合法 JSON 对象)")
	}
	now := time.Now()
	tid := strings.TrimSpace(in.TemplateID)
	var existing PushRule
	e := s.db.Where("mp_account_id = ? AND event_type = ?", a.ID, in.EventType).First(&existing).Error
	if errors.Is(e, gorm.ErrRecordNotFound) {
		r := &PushRule{
			MPAccountID: a.ID, EventType: in.EventType, Enabled: norm01(in.Enabled),
			TemplateID: tid, FieldMap: fm, ThresholdInt: in.ThresholdInt, CreatedAt: now, UpdatedAt: now,
		}
		if err := s.db.Create(r).Error; err != nil {
			return nil, err
		}
		return r, nil
	} else if e != nil {
		return nil, e
	}
	if err := s.db.Model(&PushRule{}).Where("id = ?", existing.ID).Updates(map[string]any{
		"enabled": norm01(in.Enabled), "template_id": tid, "field_map": fm,
		"threshold_int": in.ThresholdInt, "updated_at": now,
	}).Error; err != nil {
		return nil, err
	}
	return s.GetPushRule(a.ID, in.EventType)
}

// ListTemplatesForOwner 拉取某 owner 号(platform/agent)在微信后台已申请的全部模板,供前端下拉选择。
// 需认证服务号 + AppSecret;否则返回 error(前端回落为手填 template_id)。
func (s *Service) ListTemplatesForOwner(ctx context.Context, ownerType string, agentTenantID int64) ([]PrivateTemplate, error) {
	a, err := s.GetByOwner(ownerType, agentTenantID)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, errors.New("请先配置公众号")
	}
	if a.AccountType != AccountService || a.AppSecretCipher == "" {
		return nil, errors.New("拉取模板列表需认证服务号(且已配置 AppSecret)")
	}
	token, err := s.getAccessToken(ctx, a)
	if err != nil {
		return nil, err
	}
	return getAllPrivateTemplates(ctx, token)
}

// ── 企业通知偏好(wechat_tenant_prefs;减法开关) ───────────────────────────────

// tenantPrefDisabled 该企业是否关闭了某类通知(有行且 enabled=0 才算关;无行/错误=默认开)。
func (s *Service) tenantPrefDisabled(tenantID int64, eventType string) bool {
	var p TenantPref
	if err := s.db.Where("tenant_id = ? AND event_type = ?", tenantID, eventType).First(&p).Error; err != nil {
		return false
	}
	return p.Enabled == 0
}

// ListTenantPrefs 列某企业的偏好(前端按 AllEventTypes() 渲染,缺失=默认开)。
func (s *Service) ListTenantPrefs(tenantID int64) ([]TenantPref, error) {
	var rows []TenantPref
	err := s.db.Where("tenant_id = ?", tenantID).Find(&rows).Error
	return rows, err
}

// SaveTenantPref upsert 一条企业偏好(tenant_id + event_type)。
func (s *Service) SaveTenantPref(tenantID int64, eventType string, enabled int8) error {
	if !isValidEventType(eventType) {
		return errors.New("不支持的事件类型")
	}
	now := time.Now()
	p := TenantPref{TenantID: tenantID, EventType: eventType, Enabled: norm01(enabled), UpdatedAt: now}
	return s.db.Where("tenant_id = ? AND event_type = ?", tenantID, eventType).
		Assign(map[string]any{"enabled": norm01(enabled), "updated_at": now}).
		FirstOrCreate(&p).Error
}

// norm01 归一为 0/1(供推送规则/偏好/自动回复保存使用)。
func norm01(v int8) int8 {
	if v != 0 {
		return 1
	}
	return 0
}

// VerifyCallbackSignature 暴露给 handler:校验服务器 URL 验证签名(GET echostr,所有模式都用明文签名)。
func (s *Service) VerifyCallbackSignature(account *Account, signature, timestamp, nonce string) bool {
	if account == nil {
		return false
	}
	return verifySignature(account.MPToken, signature, timestamp, nonce)
}

// ParseCallbackEvent 解析事件 POST,自动兼容【明文模式】与【安全模式/兼容模式】:
//   - encrypt_type=aes 或带 msg_signature → 安全模式:验 msg_signature → 用 EncodingAESKey AES 解密 → 解析内层事件 XML。
//   - 否则 → 明文模式:直接解析 body。
//
// 安全模式校验失败 / 解密失败返回 error,handler 据此拒绝(不落库)。
func (s *Service) ParseCallbackEvent(account *Account, body []byte, encryptType, msgSignature, timestamp, nonce string) (*eventMessage, error) {
	if account == nil {
		return nil, errors.New("account nil")
	}
	if encryptType == "aes" || msgSignature != "" {
		encrypt, err := parseEncryptedEnvelope(body)
		if err != nil {
			return nil, err
		}
		if !verifyMsgSignature(account.MPToken, msgSignature, timestamp, nonce, encrypt) {
			return nil, errors.New("msg_signature 校验失败")
		}
		aesKey, err := s.decryptedEncodingAESKey(account)
		if err != nil {
			return nil, err
		}
		plain, gotAppID, err := decryptMessage(aesKey, encrypt)
		if err != nil {
			return nil, err
		}
		if account.AppID != "" && gotAppID != "" && gotAppID != account.AppID {
			return nil, errors.New("appid 不匹配")
		}
		return parseEvent(plain)
	}
	return parseEvent(body)
}

// decryptedEncodingAESKey 解出明文 EncodingAESKey(安全模式用)。未配则报错。
func (s *Service) decryptedEncodingAESKey(account *Account) (string, error) {
	if account.EncodingAESKeyCipher == "" {
		return "", errors.New("未配置 EncodingAESKey(安全模式必填)")
	}
	plain, err := s.cipher.Decrypt(account.EncodingAESKeyCipher)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// ── 工具 ─────────────────────────────────────────────────────────────────────

func defaultAccountType(t string) string {
	if t == AccountSubscription {
		return AccountSubscription
	}
	return AccountService
}

// bindTenantFromScene 从带参 scene 解析"要绑定的企业 id"。
// 新前缀 bind_<id>;兼容旧运营关注前缀 ops_<id>。非该形态返回 0。
func bindTenantFromScene(scene string) int64 {
	for _, p := range []string{"bind_", "ops_"} {
		if rest, ok := strings.CutPrefix(scene, p); ok {
			if id, err := strconv.ParseInt(rest, 10, 64); err == nil {
				return id
			}
		}
	}
	return 0
}
