// Package announcement 公告系统:超管/代理按受众+页面发布公告,客户/代理端按频率弹窗 + 公告中心查看。
//
// 受众与归属:
//   - 超管(AgentTenantID=0)可面向 direct_customers / agents / agent_customers / node_agents 受众发布。
//     其中 agents=中心代理(agent-web),node_agents=独立部署节点代理(经联邦下发,节点 admin 展示)。
//   - 代理(AgentTenantID=代理 id)只能面向自己客户(own_customers)发布。
//
// 「按页面覆盖」:同一 page_key 下,代理的 own_customers 公告覆盖超管的 agent_customers 公告
// (代理在某页配了公告,就隐藏超管对其客户在该页的公告)。解析见 VisibleForCustomer。
package announcement

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 受众。
const (
	AudienceDirectCustomers = "direct_customers" // 超管→直属客户(portal,parent_agent_id=0)
	AudienceAgents          = "agents"           // 超管→中心代理(agent-web,依赖中心)
	AudienceAgentCustomers  = "agent_customers"  // 超管→所有非直属客户(portal,parent_agent_id>0)
	AudienceOwnCustomers    = "own_customers"    // 代理→本代理旗下客户(portal,parent_agent_id=该代理)
	AudienceNodeAgents      = "node_agents"      // 超管→独立部署节点代理(经联邦下发,节点 admin 展示;与中心代理 agents 区分)
)

// 公告分类(R1 商学院通道):
const (
	CategoryNotice    = "notice"     // 普通通知/公告(默认,走顶部铃铛 inbox)
	CategoryBizSchool = "biz_school"  // 商学院内容(企业门户独立「商学院」栏目展示)
)

// 级别(影响弹窗样式)。
const (
	LevelInfo     = "info"
	LevelWarning  = "warning"
	LevelCritical = "critical"
)

// 弹窗频率。
const (
	FreqOnce  = "once"  // 仅弹一次
	FreqDaily = "daily" // 每天一次
	FreqEvery = "every" // 每次进入都弹
)

// Announcement 公告。
type Announcement struct {
	ID             int64          `gorm:"primaryKey" json:"id"`
	AgentTenantID  int64          `gorm:"column:agent_tenant_id;not null;default:0" json:"agent_tenant_id"`
	Audience       string         `gorm:"column:audience;size:30;not null" json:"audience"`
	Category       string         `gorm:"column:category;size:20;not null;default:'notice'" json:"category"` // notice=普通通知 / biz_school=商学院(R1)
	PageKey        string         `gorm:"column:page_key;size:60;not null;default:''" json:"page_key"`
	Title          string         `gorm:"column:title;size:200;not null" json:"title"`
	Content        string         `gorm:"column:content;type:text;not null" json:"content"`
	Level          string         `gorm:"column:level;size:20;not null;default:'info'" json:"level"`
	PopupFrequency string         `gorm:"column:popup_frequency;size:20;not null;default:'once'" json:"popup_frequency"`
	Pinned         int8           `gorm:"column:pinned;not null;default:0" json:"pinned"`
	Status         int8           `gorm:"column:status;not null;default:1" json:"status"`
	StartAt        *time.Time     `gorm:"column:start_at" json:"start_at,omitempty"`
	EndAt          *time.Time     `gorm:"column:end_at" json:"end_at,omitempty"`
	CreatedBy      int64          `gorm:"column:created_by;not null;default:0" json:"created_by"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
	DeletedAt      gorm.DeletedAt `gorm:"index" json:"-"`
}

func (Announcement) TableName() string { return "announcements" }

// UserState 每用户每公告的弹窗/不再提示状态。
type UserState struct {
	ID             int64      `gorm:"primaryKey" json:"id"`
	UserID         int64      `gorm:"column:user_id;not null" json:"user_id"`
	AnnouncementID int64      `gorm:"column:announcement_id;not null" json:"announcement_id"`
	Dismissed      int8       `gorm:"column:dismissed;not null;default:0" json:"dismissed"`
	LastPoppedAt   *time.Time `gorm:"column:last_popped_at" json:"last_popped_at,omitempty"`
	CreatedAt      time.Time  `json:"-"`
	UpdatedAt      time.Time  `json:"-"`
}

func (UserState) TableName() string { return "announcement_user_state" }

// View 公告 + 当前用户的弹窗/不再提示状态(供 inbox / 公告中心)。
type View struct {
	Announcement
	Dismissed    bool       `json:"dismissed"`
	LastPoppedAt *time.Time `json:"last_popped_at,omitempty"`
}

// Service 公告服务。
type Service struct {
	db     *gorm.DB
	log    *zap.Logger
	wechat WechatNotifier // 微信公众号推送钩子(运营学堂上新);app.go 注入;nil=不推送
}

func NewService(db *gorm.DB, log *zap.Logger) *Service {
	if log == nil {
		log = zap.NewNop()
	}
	return &Service{db: db, log: log}
}

// WechatNotifier 运营学堂(biz_school)上新的微信公众号推送钩子。由 app.go 注入 wechatmp.Service;nil=不推送。
type WechatNotifier interface {
	NotifySchoolNewForOwner(ctx context.Context, ownerType string, agentTenantID int64, title, category, path string)
}

// SetWechatNotifier 注入微信公众号推送钩子(运营学堂上新推送绑定关注者)。
func (s *Service) SetWechatNotifier(n WechatNotifier) { s.wechat = n }

// notifySchoolNew 运营学堂(biz_school)内容"对客户可见"(status=1)时推送绑定关注者。best-effort 异步。
// owner:超管(agentTenantID=0)→ 中心号(platform);代理 → 该代理号(agent)。
func (s *Service) notifySchoolNew(category string, agentTenantID int64, title string) {
	if s.wechat == nil || category != CategoryBizSchool {
		return
	}
	ownerType, atid := "platform", int64(0)
	if agentTenantID > 0 {
		ownerType, atid = "agent", agentTenantID
	}
	t := title
	go func() {
		defer func() {
			if r := recover(); r != nil {
				s.log.Error("announcement school notify panic recovered",
					zap.String("title", t), zap.String("owner_type", ownerType),
					zap.Int64("agent_tenant_id", atid), zap.Any("panic", r))
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s.wechat.NotifySchoolNewForOwner(ctx, ownerType, atid, t, "运营学堂", "/biz-school")
	}()
}

var (
	ErrInvalidAudience = errors.New("公告受众无效")
	ErrTitleRequired   = errors.New("公告标题不能为空")
	ErrContentRequired = errors.New("公告内容不能为空")
	ErrNotFound        = errors.New("公告不存在")
)

// ── 解析(展示端)────────────────────────────────────────────────────────────

// active 返回「当前生效」的查询(已发布 + 在生效窗口内 + 未删)。
func (s *Service) active() *gorm.DB {
	now := time.Now()
	return s.db.Model(&Announcement{}).
		Where("status = 1").
		Where("start_at IS NULL OR start_at <= ?", now).
		Where("end_at IS NULL OR end_at >= ?", now)
}

// VisibleForCustomer 解析某企业客户当前可见的【普通通知】公告(顶部铃铛 inbox,不含商学院)。
// parentAgentID=0 → 直属客户;>0 → 该代理旗下客户。
func (s *Service) VisibleForCustomer(parentAgentID int64) ([]Announcement, error) {
	return s.visibleForCustomerCat(parentAgentID, CategoryNotice)
}

// VisibleBizSchoolForCustomer 解析某企业客户当前可见的【商学院】内容(门户独立栏目;同样应用按页面覆盖)。
func (s *Service) VisibleBizSchoolForCustomer(parentAgentID int64) ([]Announcement, error) {
	return s.visibleForCustomerCat(parentAgentID, CategoryBizSchool)
}

// visibleForCustomerCat 按分类解析企业客户当前可见的公告/商学院内容(已应用「按页面覆盖」)。
func (s *Service) visibleForCustomerCat(parentAgentID int64, category string) ([]Announcement, error) {
	cat := func(q *gorm.DB) *gorm.DB { return q.Where("category = ?", category) }
	if parentAgentID <= 0 {
		var rows []Announcement
		err := cat(s.active()).
			Where("agent_tenant_id = 0 AND audience = ?", AudienceDirectCustomers).
			Order("pinned DESC, id DESC").Find(&rows).Error
		return rows, err
	}
	var adminRows, agentRows []Announcement
	if err := cat(s.active()).
		Where("agent_tenant_id = 0 AND audience = ?", AudienceAgentCustomers).
		Order("pinned DESC, id DESC").Find(&adminRows).Error; err != nil {
		return nil, err
	}
	if err := cat(s.active()).
		Where("agent_tenant_id = ? AND audience = ?", parentAgentID, AudienceOwnCustomers).
		Order("pinned DESC, id DESC").Find(&agentRows).Error; err != nil {
		return nil, err
	}
	out := make([]Announcement, 0, len(agentRows)+len(adminRows))
	out = append(out, agentRows...)
	if category == CategoryBizSchool {
		// 商学院是「内容列表栏目」:门户忽略 page_key,只按置顶+时间聚合展示一整库内容。
		// 故代理内容与平台内容必须【共存(并集)】,绝不能套用 notice 的「同 page_key 代理覆盖平台」语义——
		// 否则代理只要发 1 条 page_key=''(默认)的商学院内容,就会把平台所有 page_key='' 的商学院内容
		// 对其旗下客户整体隐藏(覆盖粒度从「页面级弹窗去重」错误坍缩为「投一条压制全部」)。
		out = append(out, adminRows...)
	} else {
		// notice:按 page_key 覆盖——代理在某 page_key 配了公告,就隐藏超管在该 page_key 的 agent_customers 公告。
		agentKeys := make(map[string]bool, len(agentRows))
		for _, a := range agentRows {
			agentKeys[a.PageKey] = true
		}
		for _, a := range adminRows {
			if !agentKeys[a.PageKey] {
				out = append(out, a)
			}
		}
	}
	sortAnnouncements(out)
	return out, nil
}

// VisibleForAgent 解析某中心代理当前可见的公告(超管→中心代理 agents)。
// 只取普通通知:商学院(biz_school)是面向企业客户的门户栏目,不该串进代理铃铛(与客户侧 inbox 分流对齐)。
func (s *Service) VisibleForAgent() ([]Announcement, error) {
	var rows []Announcement
	err := s.active().
		Where("agent_tenant_id = 0 AND audience = ? AND category = ?", AudienceAgents, CategoryNotice).
		Order("pinned DESC, id DESC").Find(&rows).Error
	return rows, err
}

// VisibleForNodeAgents 解析「超管→独立部署节点代理」当前生效的公告。
// 节点经联邦(/api/v1/node/announcements)拉取本结果在其 admin 端展示;
// node_agents 是全节点广播(agent_tenant_id=0),无需按具体节点细分。
func (s *Service) VisibleForNodeAgents() ([]Announcement, error) {
	var rows []Announcement
	// 只取普通通知:商学院内容不进节点 admin「来自中心的公告」卡(与代理铃铛/客户侧分流一致)。
	err := s.active().
		Where("agent_tenant_id = 0 AND audience = ? AND category = ?", AudienceNodeAgents, CategoryNotice).
		Order("pinned DESC, id DESC").Find(&rows).Error
	return rows, err
}

func sortAnnouncements(rows []Announcement) {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Pinned != rows[j].Pinned {
			return rows[i].Pinned > rows[j].Pinned
		}
		return rows[i].ID > rows[j].ID
	})
}

// AttachUserState 给公告列表附上当前用户的弹窗/不再提示状态。
func (s *Service) AttachUserState(userID int64, list []Announcement) ([]View, error) {
	states := map[int64]UserState{}
	if userID > 0 && len(list) > 0 {
		ids := make([]int64, len(list))
		for i, a := range list {
			ids[i] = a.ID
		}
		var rows []UserState
		if err := s.db.Where("user_id = ? AND announcement_id IN ?", userID, ids).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, st := range rows {
			states[st.AnnouncementID] = st
		}
	}
	out := make([]View, 0, len(list))
	for _, a := range list {
		v := View{Announcement: a}
		if st, ok := states[a.ID]; ok {
			v.Dismissed = st.Dismissed == 1
			v.LastPoppedAt = st.LastPoppedAt
		}
		out = append(out, v)
	}
	return out, nil
}

// exists 公告是否存在(GORM 默认已过滤 deleted_at)。用于挡掉对不存在/未来 id 写状态。
func (s *Service) exists(id int64) bool {
	var n int64
	s.db.Model(&Announcement{}).Where("id = ?", id).Count(&n)
	return n > 0
}

// MarkPopped 记录一次弹窗(供频率控制)。幂等 upsert。
func (s *Service) MarkPopped(userID, announcementID int64) error {
	if userID <= 0 || announcementID <= 0 {
		return errors.New("参数无效")
	}
	if !s.exists(announcementID) {
		return ErrNotFound // 挡掉对不存在/未来 id 的无界写入(评审 #2)
	}
	now := time.Now()
	rec := UserState{UserID: userID, AnnouncementID: announcementID, LastPoppedAt: &now}
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "announcement_id"}},
		DoUpdates: clause.Assignments(map[string]any{"last_popped_at": now}),
	}).Create(&rec).Error
}

// Dismiss 用户选择「不再提示」。幂等 upsert。
func (s *Service) Dismiss(userID, announcementID int64) error {
	if userID <= 0 || announcementID <= 0 {
		return errors.New("参数无效")
	}
	if !s.exists(announcementID) {
		return ErrNotFound // 挡掉对不存在/未来 id 的无界写入(评审 #2)
	}
	rec := UserState{UserID: userID, AnnouncementID: announcementID, Dismissed: 1}
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "announcement_id"}},
		DoUpdates: clause.Assignments(map[string]any{"dismissed": 1}),
	}).Create(&rec).Error
}

// ── 管理(超管 / 代理)──────────────────────────────────────────────────────

// AdminList 超管列出公告(可按受众过滤,audience=” = 全部)。仅列超管自己发布的(agent_tenant_id=0)。
// AdminList 超管列出自己发布的公告。category 非空时按分类过滤(notice 普通通知 / biz_school 商学院),
// 让「公告管理」只看通知、「商学院」模块只看 biz_school 各自分流。
func (s *Service) AdminList(audience, category string, page, pageSize int) ([]Announcement, int64, error) {
	q := s.db.Model(&Announcement{}).Where("agent_tenant_id = 0")
	if audience != "" {
		q = q.Where("audience = ?", audience)
	}
	if category != "" {
		q = q.Where("category = ?", category)
	}
	return paginate(q, page, pageSize)
}

// AgentList 代理列出自己发布的公告(own_customers)。category 同 AdminList。
func (s *Service) AgentList(agentTenantID int64, category string, page, pageSize int) ([]Announcement, int64, error) {
	q := s.db.Model(&Announcement{}).Where("agent_tenant_id = ?", agentTenantID)
	if category != "" {
		q = q.Where("category = ?", category)
	}
	return paginate(q, page, pageSize)
}

func paginate(q *gorm.DB, page, pageSize int) ([]Announcement, int64, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 20
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []Announcement
	if err := q.Order("pinned DESC, id DESC").
		Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// Get 取单条(管理端,带归属校验由调用方做)。
func (s *Service) Get(id int64) (*Announcement, error) {
	var a Announcement
	if err := s.db.First(&a, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &a, nil
}

// Create 创建公告。受众由调用方按角色限定后传入(超管三类 / 代理仅 own_customers)。
func (s *Service) Create(a *Announcement) error {
	if err := normalizeAndValidate(a); err != nil {
		return err
	}
	if err := s.db.Create(a).Error; err != nil {
		return err
	}
	// 运营学堂(biz_school)内容发布且已上架 → 微信推送绑定关注者。best-effort 异步。
	// owner:超管(agent_tenant_id=0)→ 中心号(platform);代理 → 该代理号(agent)。
	if a.Status == 1 {
		s.notifySchoolNew(a.Category, a.AgentTenantID, a.Title)
	}
	return nil
}

// Update 更新公告字段(白名单)。ownerAgentID>0 时强制归属校验(代理只能改自己的)。
func (s *Service) Update(id, ownerAgentID int64, fields map[string]any) error {
	cur, err := s.Get(id)
	if err != nil {
		return err
	}
	if cur.AgentTenantID != ownerAgentID {
		return ErrNotFound // 越权:当作不存在
	}
	clean, err := normalizeUpdate(fields)
	if err != nil {
		return err
	}
	if len(clean) == 0 {
		return nil
	}
	// 归属条件随 SQL 一起下推(纵深防御,与批量操作一致):Get 已校验过归属,这里再带一道
	// agent_tenant_id 收口,杜绝 Get→Update 之间的 TOCTOU 窗口被越权改写。
	if err := s.db.Model(&Announcement{}).Where("id = ? AND agent_tenant_id = ?", id, ownerAgentID).Updates(clean).Error; err != nil {
		return err
	}
	// 草稿→发布(status 由非1变为1)是"对客户可见"的真正时刻 → 补推学堂上新(deep-review M-2)。
	if st, ok := clean["status"]; ok && toInt(st) == 1 && cur.Status != 1 {
		cat := cur.Category
		if v, ok := clean["category"]; ok {
			cat = toStr(v)
		}
		ttl := cur.Title
		if v, ok := clean["title"]; ok {
			ttl = toStr(v)
		}
		s.notifySchoolNew(cat, cur.AgentTenantID, ttl)
	}
	return nil
}

// Delete 删除公告(软删)。ownerAgentID 用于归属校验。
func (s *Service) Delete(id, ownerAgentID int64) error {
	cur, err := s.Get(id)
	if err != nil {
		return err
	}
	if cur.AgentTenantID != ownerAgentID {
		return ErrNotFound
	}
	// 归属条件随 SQL 下推(纵深防御,与批量一致):闭合 Get→Delete 之间的 TOCTOU 窗口。
	return s.db.Where("id = ? AND agent_tenant_id = ?", id, ownerAgentID).Delete(&Announcement{}).Error
}

// ── 批量操作(归属收口:ownerAgentID 必须匹配,跨归属的 id 静默跳过)─────────────────
//
// 超管传 ownerAgentID=0(管理自己发布的),代理传本代理 tenantID。所有批量都返回实际
// 命中条数,前端据此反馈"已处理 N 项"。WHERE 同时限定 agent_tenant_id,杜绝越权批量。

// BulkDelete 批量软删。返回实际删除条数。
func (s *Service) BulkDelete(ids []int64, ownerAgentID int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	res := s.db.Where("id IN ? AND agent_tenant_id = ?", ids, ownerAgentID).Delete(&Announcement{})
	return res.RowsAffected, res.Error
}

// BulkSetStatus 批量上/下架(status:1=上架,0=下架)。返回实际更新条数。
func (s *Service) BulkSetStatus(ids []int64, ownerAgentID int64, status int8) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	if status != 0 && status != 1 {
		return 0, errors.New("status 仅支持 0/1")
	}
	// 先查出本批真正会从"非上架"翻成"上架"的 biz_school 行(翻转后补推学堂上新,且不重复推已上架行;deep-review M-2)。
	var toPublish []Announcement
	if status == 1 {
		_ = s.db.Where("id IN ? AND agent_tenant_id = ? AND status <> 1 AND category = ?",
			ids, ownerAgentID, CategoryBizSchool).Find(&toPublish).Error
	}
	res := s.db.Model(&Announcement{}).
		Where("id IN ? AND agent_tenant_id = ?", ids, ownerAgentID).
		Update("status", status)
	if res.Error == nil && status == 1 {
		for i := range toPublish {
			s.notifySchoolNew(toPublish[i].Category, toPublish[i].AgentTenantID, toPublish[i].Title)
		}
	}
	return res.RowsAffected, res.Error
}

// BulkSetPinned 批量置顶/取消置顶(pinned:1/0)。返回实际更新条数。
func (s *Service) BulkSetPinned(ids []int64, ownerAgentID int64, pinned int8) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	if pinned != 0 && pinned != 1 {
		return 0, errors.New("pinned 仅支持 0/1")
	}
	res := s.db.Model(&Announcement{}).
		Where("id IN ? AND agent_tenant_id = ?", ids, ownerAgentID).
		Update("pinned", pinned)
	return res.RowsAffected, res.Error
}

// ── 校验 / 规范化 ─────────────────────────────────────────────────────────────

func validAudience(a string) bool {
	switch a {
	case AudienceDirectCustomers, AudienceAgents, AudienceAgentCustomers, AudienceOwnCustomers, AudienceNodeAgents:
		return true
	}
	return false
}

func normLevel(v string) string {
	switch v {
	case LevelWarning, LevelCritical:
		return v
	default:
		return LevelInfo
	}
}

func normFreq(v string) string {
	switch v {
	case FreqDaily, FreqEvery:
		return v
	default:
		return FreqOnce
	}
}

// normCategory 规范化公告分类:非 biz_school 一律归 notice(默认)。
func normCategory(v string) string {
	if strings.TrimSpace(v) == CategoryBizSchool {
		return CategoryBizSchool
	}
	return CategoryNotice
}

func normalizeAndValidate(a *Announcement) error {
	a.Audience = strings.TrimSpace(a.Audience)
	if !validAudience(a.Audience) {
		return ErrInvalidAudience
	}
	a.Category = normCategory(a.Category)
	a.Title = strings.TrimSpace(a.Title)
	if a.Title == "" {
		return ErrTitleRequired
	}
	if strings.TrimSpace(a.Content) == "" {
		return ErrContentRequired
	}
	a.PageKey = strings.TrimSpace(a.PageKey)
	a.Level = normLevel(a.Level)
	a.PopupFrequency = normFreq(a.PopupFrequency)
	if a.Pinned != 1 {
		a.Pinned = 0
	}
	if a.Status != 0 {
		a.Status = 1
	}
	return nil
}

// normalizeUpdate 把前端传来的字段白名单过滤 + 规范化(不允许改 audience/agent_tenant_id 等归属字段)。
func normalizeUpdate(in map[string]any) (map[string]any, error) {
	out := map[string]any{}
	if v, ok := in["title"]; ok {
		t := strings.TrimSpace(toStr(v))
		if t == "" {
			return nil, ErrTitleRequired
		}
		out["title"] = t
	}
	if v, ok := in["content"]; ok {
		c := toStr(v)
		if strings.TrimSpace(c) == "" {
			return nil, ErrContentRequired
		}
		out["content"] = c
	}
	if v, ok := in["page_key"]; ok {
		out["page_key"] = strings.TrimSpace(toStr(v))
	}
	if v, ok := in["category"]; ok {
		out["category"] = normCategory(toStr(v))
	}
	if v, ok := in["level"]; ok {
		out["level"] = normLevel(toStr(v))
	}
	if v, ok := in["popup_frequency"]; ok {
		out["popup_frequency"] = normFreq(toStr(v))
	}
	if v, ok := in["pinned"]; ok {
		if toInt(v) == 1 {
			out["pinned"] = 1
		} else {
			out["pinned"] = 0
		}
	}
	if v, ok := in["status"]; ok {
		if toInt(v) == 0 {
			out["status"] = 0
		} else {
			out["status"] = 1
		}
	}
	return out, nil
}

func toStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func toInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case bool:
		if n {
			return 1
		}
		return 0
	}
	return 0
}
