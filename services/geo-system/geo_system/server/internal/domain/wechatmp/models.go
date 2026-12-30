// Package wechatmp 「运营学堂」微信公众号对接。
//
// 形态(重构后):公众号是【中心/代理(两种)配置 → 下发给企业客户】的能力,在企业客户侧体现为
// 「运营学堂」。企业客户关注其【上级(代理或中心)的公众号】、扫带参二维码绑定本企业(scene=bind_<tenantID>),
// 此后经该号接收业务通知(文章/媒体/自动任务/AI 测评…)与运营知识/资讯。企业自己的 AI 官网【不再】有公众号。
//
// 模块:
//
//	models.go    GORM 模型(Account/Follower/Menu/AutoReply/PushRule/TenantPref + 事件枚举)
//	client.go    微信公众号 API 客户端(access_token 单飞缓存 / 带参二维码 / 模板消息 / 菜单)
//	callback.go  服务器 URL 验签 + WXBizMsgCrypt 收发加解密 + 事件解析
//	service.go   配置 CRUD(密钥 master_key 加密)+ 归属解析(ResolveForTenant)+ 关注者绑定 + 推送规则/偏好
//	push.go      主动推送主路径(解析上级号 → 规则 → 偏好 → 绑定关注者 → 模板消息)
//	menu_reply.go 自定义菜单 + 自动回复(以 owner 账号为单位)
//
// ⚠ 需真号联调:带参二维码、模板消息均要求【微信认证服务号】;订阅号/未认证号退化为静态二维码 + 无模板消息。
package wechatmp

import "time"

// 归属类型。企业自有号(owner_type='tenant')已于重构中废弃(迁移 0146)。
const (
	OwnerPlatform = "platform" // 中心总后台:下发给直属中心企业客户的公众号(运营学堂)
	OwnerAgent    = "agent"    // 代理:下发给旗下企业客户的公众号(运营学堂,白标隔离)
)

// 公众号类型。
const (
	AccountService      = "service"      // 认证服务号:可带参二维码 + 模板消息
	AccountSubscription = "subscription" // 订阅号:能力受限
)

// Account 微信公众号配置:中心一行(owner_type=platform)/ 每代理一行(owner_type=agent)。
// (企业自有号 owner_type=tenant 已废弃,见迁移 0146。)
type Account struct {
	ID            int64  `gorm:"primaryKey" json:"id"`
	OwnerType     string `gorm:"column:owner_type;size:10;not null;default:'agent'" json:"owner_type"`
	AgentTenantID int64  `gorm:"column:agent_tenant_id;not null;default:0" json:"agent_tenant_id"`
	TenantID      int64  `gorm:"column:tenant_id;not null;default:0" json:"tenant_id"` // 历史列;platform/agent 行恒为 0
	AppID         string `gorm:"column:app_id;size:64;not null;default:''" json:"app_id"`
	// 密钥密文绝不外泄(json:"-");前端只看「是否已配置」。
	AppSecretCipher      string    `gorm:"column:app_secret_cipher;size:512;not null;default:''" json:"-"`
	MPToken              string    `gorm:"column:mp_token;size:64;not null;default:''" json:"mp_token"`
	EncodingAESKeyCipher string    `gorm:"column:encoding_aes_key_cipher;size:512;not null;default:''" json:"-"`
	AccountType          string    `gorm:"column:account_type;size:20;not null;default:'service'" json:"account_type"`
	Name                 string    `gorm:"column:name;size:120;not null;default:''" json:"name"`
	QRImageURL           string    `gorm:"column:qr_image_url;size:500;not null;default:''" json:"qr_image_url"`
	Enabled              int8      `gorm:"column:enabled;not null;default:0" json:"enabled"`
	// 主动推送规则已迁出到 wechat_push_rules 表(PushRule),不再用 Account 上的列(0146 已删)。
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (Account) TableName() string { return "wechat_official_accounts" }

// HasSecret 是否已配置 AppSecret(前端展示用,不外泄密文)。
func (a *Account) HasSecret() bool { return a.AppSecretCipher != "" }

// HasAesKey 是否已配置 EncodingAESKey(安全模式;与 AppSecret 独立,前端占位文案据此判断)。
func (a *Account) HasAesKey() bool { return a.EncodingAESKeyCipher != "" }

// Follower 公众号关注者(openid)与所属企业绑定。
type Follower struct {
	ID             int64      `gorm:"primaryKey" json:"id"`
	MPAccountID    int64      `gorm:"column:mp_account_id;not null" json:"mp_account_id"`
	OpenID         string     `gorm:"column:open_id;size:64;not null" json:"open_id"`
	UnionID        string     `gorm:"column:union_id;size:64;not null;default:''" json:"union_id"`
	SceneValue     string     `gorm:"column:scene_value;size:64;not null;default:''" json:"scene_value"`
	BoundTenantID  int64      `gorm:"column:bound_tenant_id;not null;default:0" json:"bound_tenant_id"`
	// IsOperator=1:企业运营人员(经运营关注码 ops_<tenantID> 关注),接收报告/批量/告警推送,不落客资。
	IsOperator     int8       `gorm:"column:is_operator;not null;default:0" json:"is_operator"`
	Subscribed     int8       `gorm:"column:subscribed;not null;default:1" json:"subscribed"`
	Nickname       string     `gorm:"column:nickname;size:120;not null;default:''" json:"nickname"`
	SubscribedAt   *time.Time `json:"subscribed_at,omitempty"`
	UnsubscribedAt *time.Time `json:"unsubscribed_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

func (Follower) TableName() string { return "wechat_followers" }

// 自动回复类型(需求4)。
const (
	ReplyTypeSubscribe = "subscribe" // 被关注回复(单条)
	ReplyTypeKeyword   = "keyword"   // 关键词回复(多条)
	ReplyTypeDefault   = "default"   // 收到消息默认回复(单条)

	MatchModeEqual    = "equal"    // 全等
	MatchModeContains = "contains" // 包含

	ReplyContentText = "text" // 回复内容类型:文本(MVP)
)

// 菜单下发状态。
const (
	MenuStatusDraft     = "draft"
	MenuStatusPublished = "published"
	MenuStatusFailed    = "failed"
)

// Menu 公众号自定义菜单(每号一棵树;需求4)。MenuJSON 是微信 menu/create 的 button 数组 JSON。
type Menu struct {
	ID           int64      `gorm:"primaryKey" json:"id"`
	MPAccountID  int64      `gorm:"column:mp_account_id;not null" json:"mp_account_id"`
	MenuJSON     string     `gorm:"column:menu_json;type:mediumtext;not null" json:"menu_json"`
	Status       string     `gorm:"column:status;size:20;not null;default:'draft'" json:"status"`
	LastError    string     `gorm:"column:last_error;size:500;not null;default:''" json:"last_error"`
	LastSyncedAt *time.Time `gorm:"column:last_synced_at" json:"last_synced_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

func (Menu) TableName() string { return "wechat_menus" }

// AutoReply 公众号自动回复规则(被关注/关键词/默认;需求4)。
type AutoReply struct {
	ID          int64     `gorm:"primaryKey" json:"id"`
	MPAccountID int64     `gorm:"column:mp_account_id;not null" json:"mp_account_id"`
	ReplyType   string    `gorm:"column:reply_type;size:16;not null" json:"reply_type"`
	Keyword     string    `gorm:"column:keyword;size:120;not null;default:''" json:"keyword"`
	MatchMode   string    `gorm:"column:match_mode;size:16;not null;default:'equal'" json:"match_mode"`
	ContentType string    `gorm:"column:content_type;size:16;not null;default:'text'" json:"content_type"`
	Content     string    `gorm:"column:content;type:mediumtext;not null" json:"content"`
	Priority    int       `gorm:"column:priority;not null;default:0" json:"priority"`
	Enabled     int8      `gorm:"column:enabled;not null;default:1" json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (AutoReply) TableName() string { return "wechat_auto_replies" }

// ── 推送事件枚举(需求3 扩展) ────────────────────────────────────────────────
//
// 业务域在终态收敛点经 WechatNotifier 触发;wechat_push_rules 按 (账号,事件) 决定是否推送 + 用哪个模板。
// 模板策略:8 类事件复用少量通用模板(见 push.go 注释 T1/T2/T3),代理/中心只需在微信后台申请 2~3 个模板。
const (
	EventArticleGenerated  = "article_generated"   // 文章生成成功
	EventSelfmediaResult   = "selfmedia_result"    // 自媒体发文结果(按平台逐条,每平台终态一条)
	EventMediaSquareStatus = "media_square_status"  // 媒体广场订单状态(已安排/已发布/已退稿)
	EventPublishBatchDone  = "publish_batch_done"   // 批量自动发布整批完成
	EventAutomationDone    = "automation_done"      // 自动任务全链路完成
	EventMetricReport      = "metric_report"        // AI 测评报告生成完成
	EventMetricAlarm       = "metric_alarm"         // AI 可见度评分告警
	EventSchoolNew         = "school_new"           // 运营学堂上新(biz_school 公告发布)
)

// AllEventTypes 全部事件枚举(前端渲染推送规则列表 / 偏好列表用)。
func AllEventTypes() []string {
	return []string{
		EventArticleGenerated, EventSelfmediaResult, EventMediaSquareStatus,
		EventPublishBatchDone, EventAutomationDone, EventMetricReport,
		EventMetricAlarm, EventSchoolNew,
	}
}

// isValidEventType 校验事件枚举(防脏数据写入规则/偏好表)。
func isValidEventType(t string) bool {
	switch t {
	case EventArticleGenerated, EventSelfmediaResult, EventMediaSquareStatus,
		EventPublishBatchDone, EventAutomationDone, EventMetricReport,
		EventMetricAlarm, EventSchoolNew:
		return true
	}
	return false
}

// PushRule 推送规则:某【代理/中心号】对某类事件是否推送、用哪个模板、附加阈值(迁移 0144)。
type PushRule struct {
	ID           int64     `gorm:"primaryKey" json:"id"`
	MPAccountID  int64     `gorm:"column:mp_account_id;not null" json:"mp_account_id"`
	EventType    string    `gorm:"column:event_type;size:40;not null" json:"event_type"`
	Enabled      int8      `gorm:"column:enabled;not null;default:0" json:"enabled"`
	TemplateID   string    `gorm:"column:template_id;size:64;not null;default:''" json:"template_id"`
	FieldMap     string    `gorm:"column:field_map;type:mediumtext" json:"field_map"` // 模板字段→内容模板JSON(含{var}占位);空=用内置默认(迁移0147)
	ThresholdInt int       `gorm:"column:threshold_int;not null;default:0" json:"threshold_int"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func (PushRule) TableName() string { return "wechat_push_rules" }

// TenantPref 企业级通知偏好(减法开关):企业可关闭上级已启用的某类通知(无行=默认开;迁移 0145)。
type TenantPref struct {
	TenantID  int64     `gorm:"column:tenant_id;not null" json:"tenant_id"`
	EventType string    `gorm:"column:event_type;size:40;not null" json:"event_type"`
	Enabled   int8      `gorm:"column:enabled;not null;default:1" json:"enabled"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (TenantPref) TableName() string { return "wechat_tenant_prefs" }
