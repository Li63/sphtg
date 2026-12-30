// Package meiti(媒体)对外称作"媒体广场",对接外部媒体采购供应商 API。
//
// 命名说明:
//   - 域/包名、platform_code、各数据表统一使用通用名 meiti(媒体);旧代号 chaojimeijie 已全量改名
//     (迁移 0063 把 chaojimeijie_* 表重命名为 meiti_*,并把 publish_records.platform_code
//     由 chaojimeijie 更新为 meiti);
//   - 对企业用户可见的所有文案一律称"媒体广场 / 媒体资源",绝不暴露任何上游供应商品牌。
//
// 设计要点:
//   - 协议:出站 PHP serialize + AES-256-CBC + md5 签名(见 protocol.go);响应明文 JSON,errorCode 为空即成功
//   - 资源:增量同步到本地 meiti_resources 表,前端筛选不依赖上游
//   - 下单:必须经超管审核(publish_records.review_status=pending),通过后才真正调上游 API
//   - 凭证:app_key 经主密钥加密落库;接口基址(base_url)支持测试/正式切换
package meiti

import (
	"encoding/json"
	"time"
)

// PlatformCode 在 publish 体系内的统一编码(历史代号,前端不展示)。
const PlatformCode = "meiti"

// TestBaseURL 文档给出的测试环境接口基址。正式地址由超管在凭证里配置。
const TestBaseURL = "http://39.108.71.152:8990"

// 媒体类型(model_id)。短视频(13)、代写(9)本期不接入。
const (
	ModelNews        = 1  // 网络媒体
	ModelWeMedia     = 2  // 自媒体
	ModelWeixin      = 3  // 微信
	ModelWeibo       = 4  // 微博
	ModelTieba       = 5  // 贴吧
	ModelForum       = 6  // 论坛
	ModelQA          = 7  // 问答
	ModelFriendLink  = 8  // 友链
	ModelXiaohongshu = 10 // 小红书
	ModelBaike       = 11 // 百度百科
	ModelBrand       = 12 // 品牌宝
)

// SupportedModels 本期对接(同步/可下单)的媒体类型(有序,用于同步循环与前端 tab 顺序)。
//
// 业务约束:对接「网络媒体」「自媒体」「问答」三类;微信/微博/贴吧/论坛/友链/小红书/
// 百度百科/品牌宝 8 类一律排除——既不从上游同步,也不允许新下单。历史订单的中文名仍由
// modelLabels(全量)负责展示,故这两者分离:SupportedModels 控对接,modelLabels 控展示。
var SupportedModels = []int{ModelNews, ModelWeMedia, ModelQA}

// supportedSet 由 SupportedModels 派生,供 IsSupportedModel O(1) 判定。
var supportedSet = func() map[int]bool {
	m := make(map[int]bool, len(SupportedModels))
	for _, id := range SupportedModels {
		m[id] = true
	}
	return m
}()

// modelLabels 媒体类型中文名(媒体"品类"名称,非供应商品牌,可对企业展示)。
// 保留全部历史类型:用于已存在订单(可能含已排除类型)的中文名回显。
var modelLabels = map[int]string{
	ModelNews:        "网络媒体",
	ModelWeMedia:     "自媒体",
	ModelWeixin:      "微信",
	ModelWeibo:       "微博",
	ModelTieba:       "贴吧",
	ModelForum:       "论坛",
	ModelQA:          "问答",
	ModelFriendLink:  "友链",
	ModelXiaohongshu: "小红书",
	ModelBaike:       "百度百科",
	ModelBrand:       "品牌宝",
}

// IsSupportedModel 判断 model_id 是否在本期对接范围内(网络媒体/自媒体/问答)。
func IsSupportedModel(modelID int) bool {
	return supportedSet[modelID]
}

// ModelLabel 返回媒体类型中文名;未知返回空串。
func ModelLabel(modelID int) string { return modelLabels[modelID] }

// 上游订单状态码(getOrderStatus 返回 status)。
const (
	ExtPending   = 1011 // 待安排
	ExtArranged  = 1001 // 已安排
	ExtPublished = 1002 // 已发布
	ExtRejected  = 1004 // 已退稿
	ExtRefunding = 1005 // 退单申请
	ExtRewriting = 1006 // 改稿中
)

// 同步触发方式枚举。
const (
	TriggerManual = "manual"
	TriggerAuto   = "auto"
	TriggerNotify = "notify"
)

// 同步结果枚举。
const (
	ResultSuccess = "success"
	ResultFailed  = "failed"
)

// 价格类型(微信 / 微博 receive 时必填,选择哪一档分配价)。
const (
	PriceTypeDefault = 0 // 微信:头条 / 微博:直发
	PriceTypeTask    = 1 // 微博:任务
	PriceTypeSecond  = 2 // 微信:普条 / 微博:转发
)

// Credentials meiti_providers 多行平台表。
//
// app_key 经主密钥(crypto.Cipher / AES-256-GCM)加密存 app_key_cipher;
// base_url 决定对接环境(测试 / 正式),明文存。
type Credentials struct {
	ID                   int64  `gorm:"primaryKey" json:"id"`
	Name                 string `gorm:"size:80;not null" json:"name"`
	LogoURL              string `gorm:"column:logo_url;size:500;not null;default:''" json:"logo_url"`
	Enabled              int8   `gorm:"not null;default:0" json:"enabled"`
	SortOrder            int    `gorm:"column:sort_order;not null;default:0" json:"sort_order"`
	AppKeyCipher         string `gorm:"type:mediumtext;not null" json:"-"`
	AppSecretCipher      string `gorm:"type:mediumtext;not null" json:"-"`
	Protocol             string `gorm:"size:32;not null;default:''" json:"protocol"`
	BaseURL              string `gorm:"size:200;not null;default:''" json:"base_url"`
	CallbackRelayEnabled int8   `gorm:"column:callback_relay_enabled;not null;default:0" json:"callback_relay_enabled"`
	CallbackRelayBaseURL string `gorm:"column:callback_relay_base_url;size:500;not null;default:''" json:"callback_relay_base_url"`
	// ExcludeKeywords 同步时按媒体名称排除的关键词(英文逗号分隔);命中即不入库并清理存量。
	ExcludeKeywords string    `gorm:"column:exclude_keywords;size:500;not null;default:''" json:"exclude_keywords"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

func (Credentials) TableName() string { return "meiti_providers" }

// Resource meiti_resources 表(统一存全部媒体类型)。
//
// 上游返回的多数属性是中文字符串标签(区域/频道/平台等),因此本地以字符串列缓存,
// 前端筛选直接用字符串值;raw 保留整条原始 JSON,类型专属字段从 raw 取。
type Resource struct {
	ID         int64           `gorm:"primaryKey" json:"id"`
	ProviderID int64           `gorm:"column:provider_id;not null" json:"provider_id"`
	ModelID    int             `gorm:"column:model_id;not null;default:0" json:"model_id"`
	ResourceID int64           `gorm:"column:resource_id;not null" json:"resource_id"`
	Name       string          `gorm:"size:200;not null;default:''" json:"name"`
	Price      float64         `gorm:"type:decimal(10,2);not null;default:0" json:"price"`  // price_assign 主成本价
	Price2     float64         `gorm:"type:decimal(10,2);not null;default:0" json:"price2"` // price_yc_assign 次价(微信普条/微博转发)
	Price3     float64         `gorm:"type:decimal(10,2);not null;default:0" json:"price3"` // price_car_assign 三价(微博任务)
	Area       string          `gorm:"size:60;not null;default:''" json:"area"`             // quyu 区域
	Category   string          `gorm:"size:60;not null;default:''" json:"category"`         // 频道/垂直/常见分类
	Platform   string          `gorm:"size:60;not null;default:''" json:"platform"`         // 平台/综合门户
	Industry   string          `gorm:"size:60;not null;default:''" json:"industry"`         // 行业类型/特别行业
	Weight     int             `gorm:"not null;default:0" json:"weight"`                    // 媒体权重
	Fans       string          `gorm:"size:60;not null;default:''" json:"fans"`             // 参考粉丝(区间字符串)
	Speed      string          `gorm:"size:60;not null;default:''" json:"speed"`            // 出稿/发布速度
	LinkType   string          `gorm:"size:60;not null;default:''" json:"link_type"`        // 链接类型
	AIInclude  string          `gorm:"size:120;not null;default:''" json:"ai_include"`      // AI收录(GEO 关键能力)
	CaseLink   string          `gorm:"size:500;not null;default:''" json:"case_link"`       // 媒体案例
	Logo       string          `gorm:"size:500;not null;default:''" json:"logo"`            // 媒体 LOGO/头像
	Remark     string          `gorm:"size:1000;not null;default:''" json:"remark"`         // 媒体备注
	Status     int             `gorm:"not null" json:"status"`                              // 1 正常 0 暂停 -1 删除
	Raw        json.RawMessage `gorm:"type:json" json:"raw,omitempty"`
	FetchedAt  *time.Time      `json:"fetched_at,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

func (Resource) TableName() string { return "meiti_resources" }

// SyncLog meiti_sync_log 表(限频 + 审计)。
type SyncLog struct {
	ID           int64      `gorm:"primaryKey" json:"id"`
	ProviderID   int64      `gorm:"column:provider_id;not null" json:"provider_id"`
	TenantID     int64      `gorm:"not null;default:0" json:"tenant_id"`
	ModelID      int        `gorm:"column:model_id;not null;default:0" json:"model_id"`
	TriggerType  string     `gorm:"size:20;not null;default:''" json:"trigger_type"`
	Result       string     `gorm:"size:20;not null;default:''" json:"result"`
	Affected     int        `gorm:"not null;default:0" json:"affected"`
	ErrorMessage string     `gorm:"size:500;not null;default:''" json:"error_message"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
}

func (SyncLog) TableName() string { return "meiti_sync_log" }

// RewriteMessage meiti_rewrite_messages 表:某条投放订单的改稿沟通线程。
//
// Direction:out=企业发起的改稿留言/同意/拒绝;in=上游编辑回复的改稿留言/结果。
type RewriteMessage struct {
	ID        int64     `gorm:"primaryKey" json:"id"`
	RecordID  int64     `gorm:"column:record_id;not null;index" json:"record_id"`
	TenantID  int64     `gorm:"not null;default:0" json:"tenant_id"`
	Direction string    `gorm:"size:8;not null;default:''" json:"direction"` // out / in
	Kind      string    `gorm:"size:16;not null;default:''" json:"kind"`     // message / agree / reject / result
	Content   string    `gorm:"type:text;not null" json:"content"`
	CreatedAt time.Time `json:"created_at"`
}

func (RewriteMessage) TableName() string { return "meiti_rewrite_messages" }

// 改稿留言方向 / 类型枚举。
const (
	RewriteOut = "out"
	RewriteIn  = "in"

	RewriteKindMessage = "message" // 改稿留言
	RewriteKindAgree   = "agree"   // 同意改稿
	RewriteKindReject  = "reject"  // 拒绝改稿
	RewriteKindResult  = "result"  // 上游改稿结果通知
)

// OrderExtra publish_records.extra 中存放的媒体广场订单字段。
//
// 之所以塞 extra:避免每接一个平台都给 publish_records 加列。
type OrderExtra struct {
	ProviderID   int64   `json:"provider_id,omitempty"`
	ProviderName string  `json:"provider_name,omitempty"`
	ModelID      int     `json:"model_id"`      // 媒体类型 1..12
	ResourceID   int64   `json:"resource_id"`   // 上游资源 id
	ResourceName string  `json:"resource_name"` // 缓存资源名,前端表格直接显示
	Price        float64 `json:"price"`         // 锁定价:客户实付价(含差价)
	PriceType    int     `json:"price_type,omitempty"`
	// ResourceOrderID / ResourceOrderNum:receive 成功后上游返回,回写留痕。
	ResourceOrderID  string `json:"resource_order_id,omitempty"`
	ResourceOrderNum string `json:"resource_order_num,omitempty"`
	ExternalStatus   int    `json:"external_status,omitempty"` // getOrderStatus 状态码(1001..1011)
	PublishedURL     string `json:"published_url,omitempty"`   // 稿件回链
	RejectReason     string `json:"reject_reason,omitempty"`   // 退稿/退单原因
	Owner            string `json:"owner,omitempty"`           // 稿件所属客户备注
	Remark           string `json:"remark,omitempty"`          // 备注
	// 类型专属(按需填写,据文章自适配后仍需用户补充的少量字段)。
	Keyword         string `json:"keyword,omitempty"`          // 友链:关键词(biaoti)
	NewsLinks       string `json:"news_links,omitempty"`       // 百科:新闻媒体链接(;分隔)
	BusinessLicense string `json:"business_license,omitempty"` // 百科:营业执照图
	CompanyLogo     string `json:"company_logo,omitempty"`     // 百科:企业 LOGO
	WxOriginalURL   string `json:"wx_original_url,omitempty"`  // 微信:原文链接
	WxCover         string `json:"wx_cover,omitempty"`         // 微信:封面图
	BaikeSiteURL    string `json:"baike_site_url,omitempty"`   // 百科:官网链接(laiyuan)
	// RewriteStatus 改稿线程状态:none/requested/agreed/rejected/done。
	RewriteStatus string `json:"rewrite_status,omitempty"`
	// LastSyncedAt 最近一次主动同步外部状态的时间(UTC RFC3339)。
	LastSyncedAt string `json:"last_synced_at,omitempty"`
	// ReconcileNote 待对账备注:外投响应不确定(可能已受理)时记录,保留扣费、不退款,交 SyncStaleOrders 复核。
	ReconcileNote string `json:"reconcile_note,omitempty"`
}

// AutomationExtra automation_templates.extra 中存放的媒体广场字段。
type AutomationExtra struct {
	Enabled     bool    `json:"enabled"`
	ProviderID  int64   `json:"provider_id,omitempty"`
	ModelID     int     `json:"model_id"`     // 媒体类型 1..12
	ResourceIDs []int64 `json:"resource_ids"` // 优先按 id 列表下单
	Filter      *Filter `json:"filter,omitempty"`
	PriceType   int     `json:"price_type,omitempty"`
	// Strategy 每次自动跑时从所选媒体里怎么挑:all(全投,默认)/ random(随机 N 个)/ rotate(轮流 N 个)。
	// PickCount 即 N,上限=所选媒体数;N<=0 或 N>=所选数 等价全投。rotate 的游标存在
	// automation_templates.media_rotate_cursor(每次派发后前移),不放 JSON 里避免每次回写。
	Strategy  string `json:"strategy,omitempty"`
	PickCount int    `json:"pick_count,omitempty"`
}

// Filter 资源动态筛选条件(自动任务模板备用 / portal 列表)。空值/0 表示不限。
type Filter struct {
	ModelID   int     `json:"model_id"`
	Keyword   string  `json:"keyword,omitempty"`
	Area      string  `json:"area,omitempty"`
	Category  string  `json:"category,omitempty"`
	Platform  string  `json:"platform,omitempty"`
	Industry  string  `json:"industry,omitempty"`
	AIInclude string  `json:"ai_include,omitempty"`
	PriceMin  float64 `json:"price_min,omitempty"`
	PriceMax  float64 `json:"price_max,omitempty"`
	Status    int     `json:"status,omitempty"`
}
