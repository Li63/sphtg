// Package tenant 管理"企业/组织"。
//
// 设计：
//   - 平台默认存在 tenant_id=0(平台级,仅承载 super_admin 与系统级共享资源)
//   - 业务用户(org_admin/org_user)必有 tenant_id > 0
//   - 只有 super_admin 能创建/暂停/删除企业
package tenant

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Organization 组织/租户(对应 SQL 表 organizations)。
//
// CertPayload 用 json.RawMessage:写库时 GORM 把 []byte 直接当 JSON 字符串传;
// 出库时反序列化对象时透传给前端,前端拿到的是真 JSON 对象而非 base64 字符串。
type Organization struct {
	ID            int64  `gorm:"primaryKey" json:"id"`
	Name          string `gorm:"size:120;not null" json:"name"`
	DisplayName   string `gorm:"size:120;not null;default:''" json:"display_name"`
	OrgType       string `gorm:"column:org_type;size:20;not null;default:'enterprise'" json:"org_type"`
	ParentAgentID int64  `gorm:"column:parent_agent_id;not null;default:0" json:"parent_agent_id"`
	AgentName     string `gorm:"-" json:"agent_name,omitempty"` // 归属代理显示名(非持久化):超管企业列表按 parent_agent_id 填充,直属超管为空

	// 非持久展示字段(R4 企业列表「余额 + 最近自助充值」):由列表 handler 按页批量填充,平时不出现。
	BalanceCents      int64      `gorm:"-" json:"balance_cents,omitempty"`       // 企业钱包余额(分)
	LastRechargeCents int64      `gorm:"-" json:"last_recharge_cents,omitempty"` // 最近一次自助充值金额(分)
	LastRechargeAt    *time.Time `gorm:"-" json:"last_recharge_at,omitempty"`    // 最近一次自助充值时间

	LogoURL                     string          `gorm:"size:500;not null;default:''" json:"logo_url"`
	Industry                    string          `gorm:"size:60;not null;default:''" json:"industry"`
	Description                 string          `gorm:"type:text;not null" json:"description"` // 企业简介,放宽到 TEXT(医院/集团介绍可数百上千字;迁移 0143)
	ContactEmail                string          `gorm:"size:120;not null;default:''" json:"contact_email"`
	ContactPhone                string          `gorm:"size:40;not null;default:''" json:"contact_phone"`
	Address                     string          `gorm:"size:255;not null;default:''" json:"address"`
	Wechat                      string          `gorm:"size:120;not null;default:''" json:"wechat"`
	Slogan                      string          `gorm:"size:200;not null;default:''" json:"slogan"`
	BusinessHours               string          `gorm:"size:200;not null;default:''" json:"business_hours"`
	StorefrontEnabled           int8            `gorm:"not null;default:0" json:"storefront_enabled"`                             // 企业AI官网/立门面;默认不开通(0),由超管/代理按需开启
	MetricEnabled               int8            `gorm:"not null;default:1" json:"metric_enabled"`                                 // AI测评开关;默认开启(1)
	MetricAccountSource         string          `gorm:"size:16;not null;default:'tenant'" json:"metric_account_source"`           // tenant=企业自有(默认),platform=平台 GEO 体检账号;仅中心 enterprise 生效
	LLMProviderID               int64           `gorm:"column:llm_provider_id;not null;default:0" json:"llm_provider_id"`         // 企业选用的 LLM 模型(api_providers.id,平台公共池 tenant_id=0);0=平台默认(按优先级自动);所选模型被删/禁用时自动回落默认。仅作用于内容生成类 API(文章/标题/AI客服等),AI测评抓真站不受此影响。节点存的是中心 provider id
	ImageAutoAnnotate           int8            `gorm:"column:image_auto_annotate;not null;default:1" json:"image_auto_annotate"` // 上传图片后是否自动用多模态模型标注(按图片AI操作计费);1=自动(默认) 0=仅手动
	ImageGenEnabled             int8            `gorm:"column:image_gen_enabled;not null;default:0" json:"image_gen_enabled"`     // AI生图开关;1=开通 0=关闭(默认,迁移0152);关闭时门户隐藏全部生图入口+生图接口403+存量'ai'配图来源执行期降级gallery;由超管/两种代理逐企业控制;仅 org_type='enterprise' 有意义
	RechargeEnabled             int8            `gorm:"not null;default:1" json:"recharge_enabled"`                               // 充值下单开关;1=允许自助充值(默认) 0=禁用;关闭仅拦 payment.CreateRecharge,不影响已有余额消费与代理代充;由超管/两种代理逐企业控制
	CreditExchangeEnabled       int8            `gorm:"not null;default:1" json:"credit_exchange_enabled"`                        // 余额兑换算力开关;1=允许(默认) 0=禁用;关闭拦 credit.BuyCredits 与 node pricing.BuyCreditsNode;由超管/两种代理逐企业控制
	SelfmediaEnabled            int8            `gorm:"not null;default:0" json:"selfmedia_enabled"`                              // 自媒体发文开关;默认0=关闭;超管对直属客户、代理(须有 selfmedia_agent_enabled)对旗下客户控制
	CustomSiteEnabled           int8            `gorm:"not null;default:0" json:"custom_site_enabled"`                            // 自定义站点发布开关;默认0=关闭;超管对直属客户、代理(须有 custom_site_agent_enabled)对旗下客户控制(迁移0169)
	CustomSiteLimit             int             `gorm:"not null;default:10" json:"custom_site_limit"`                             // 每企业可配自定义站点数上限;默认10,0=不限;超管/代理在企业管理处可调(迁移0169)
	ArticleReviewRequired       int8            `gorm:"not null;default:1" json:"article_review_required"`                        // 文章发布(媒体广场投放)是否需平台审核;默认需审核(1)
	AutomationReviewRequired    int8            `gorm:"not null;default:1" json:"automation_review_required"`                     // 自动任务模板是否需平台审核;默认需审核(1)
	NodeDeployEnabled           int8            `gorm:"not null;default:0" json:"node_deploy_enabled"`                            // 独立部署入口开关;默认0=关闭;仅对 org_type='agent' 行有意义。超管开启后代理端才显示「独立部署」并放行发布包接口
	SelfmediaAgentEnabled       int8            `gorm:"not null;default:0" json:"selfmedia_agent_enabled"`                        // 自媒体发文代理能力位;默认0=未授权;仅对 org_type='agent' 有意义。超管授权后该代理才能为旗下客户开启自媒体发文(代理端菜单/接口才放行)
	CustomSiteAgentEnabled      int8            `gorm:"not null;default:0" json:"custom_site_agent_enabled"`                      // 自定义站点代理能力位;默认0=未授权;仅对 org_type='agent' 有意义。超管授权后该代理才能为旗下客户开启自定义站点(迁移0169)
	GeoCheckupEnabled           int8            `gorm:"not null;default:0" json:"geo_checkup_enabled"`                            // GEO体检报告代理能力位;默认0=未授权(该功能默认不是所有代理都能用,迁移0158);仅对 org_type='agent' 有意义;超管在代理管理授予后代理端才显示入口并放行接口
	WechatMpAgentEnabled        int8            `gorm:"not null;default:0" json:"wechat_mp_agent_enabled"`                        // 商学院·公众号推送渠道代理能力位;默认0=未授权(超管在代理管理逐代理开,迁移0161;升级时已配置公众号的存量代理自动回填1);0时代理端配置标签隐藏+接口403,公众号解析落空→名下客户学堂/绑定/推送全停(同未配置公众号);仅 org_type='agent' 有意义
	StationGroupAgentEnabled    int8            `gorm:"not null;default:0" json:"station_group_agent_enabled"`                    // 站群功能代理能力位;默认0=未授权(超管在代理管理逐代理开,迁移0166);0时代理端站群菜单/配置/接口全隐藏+403;仅 org_type='agent' 有意义
	ProxyDedicated              int8            `gorm:"not null;default:0" json:"proxy_dedicated"`                                // 企业代理IP分配;0=普通共享 1=企业固定出口IP(代理可由多企业共享)
	ProxyPoolEnabled            int8            `gorm:"column:proxy_pool_enabled;not null;default:0" json:"proxy_pool_enabled"`
	SelfmediaDedupMode          string          `gorm:"size:16;not null;default:'all'" json:"selfmedia_dedup_mode"`                  // 自媒体文章去重模式:none=不去重 all=全部去重(默认,每篇全网一次) per_platform=单平台去重;客户在门户「自媒体·发布设置」自助切换;仅 org_type='enterprise' 生效
	SelfmediaAccountFailover    int8            `gorm:"not null;default:0" json:"selfmedia_account_failover"`                        // 自媒体账号失败转投:某账号发文失败后是否自动轮询同平台其它账号重试;0=关(默认) 1=开;客户在门户「自媒体·发布设置」自助切换;仅 org_type='enterprise' 生效
	AutoPublishWhenUnready      int8            `gorm:"not null;default:0" json:"auto_publish_when_unready"`                         // 配图未就绪(生图失败/超时仍未完成)时自动/批量发布是否仍强发;0=不发缺图跳过(默认) 1=强发;客户在门户「自媒体·发布设置」自助切换;仅 org_type='enterprise' 生效
	DashboardEnabled            int8            `gorm:"not null;default:0" json:"dashboard_enabled"`                                 // 企业AI数据看板开关;默认0=关闭;由超管/代理逐企业开启
	DashboardFakeRatio          int8            `gorm:"not null;default:0" json:"dashboard_fake_ratio"`                              // 看板真假数据百分比 0-100;0=全真实,100=全亮眼虚构;由超管/代理逐企业调节
	DashboardShareToken         string          `gorm:"column:dashboard_share_token;size:64;not null;default:''" json:"-"`           // 看板公开分享 token;首次开启生成,稳定;严禁随企业列表外泄,仅归属方查看链接时透出
	DashboardFabricationAllowed int8            `gorm:"not null;default:0" json:"dashboard_fabrication_allowed"`                     // 看板「真假参半」授权;0=禁(默认) 1=许;仅 org_type='agent' 有意义;由中心超管控制;未授权时其代理客户看板一律纯真装配
	AgentSignupGiftEnabled      int8            `gorm:"not null;default:0" json:"agent_signup_gift_enabled"`                         // 代理新客自费赠送开关;0=关(默认,回落平台赠送) 1=开(从代理算力扣);仅 org_type='agent' 有意义
	AgentSignupGiftCredits      int64           `gorm:"not null;default:0" json:"agent_signup_gift_credits"`                         // 代理新客自费赠送的算力值数量(从代理算力扣);0=不赠送;仅 org_type='agent' 有意义
	AgentRechargeEnabled        int8            `gorm:"not null;default:1" json:"-"`                                                 // 代理级总闸:名下客户自助充值入口;1=名下客户均可自助充值(默认) 0=统一关闭(只能代理手动充值);仅 org_type='agent' 有意义;下单时动态判定(迁移0148)。json:"-" 不外发:仅经 /agent/settings/customer-recharge 专用端点取 Go 字段下发,避免随门户/列表 org 对象泄露内部治理位
	AgentCreditExchangeEnabled  int8            `gorm:"not null;default:1" json:"-"`                                                 // 代理级总闸:名下客户余额兑换算力入口;1=名下客户均可自助兑换(默认) 0=统一关闭(隐藏门户兑换UI);仅 org_type='agent' 有意义;兑换时动态判定(迁移0151)。json:"-" 不外发:仅经 /agent/settings/customer-credit-exchange 专用端点取 Go 字段下发,避免随门户/列表 org 对象泄露内部治理位
	AgentAcademyEnabled         int8            `gorm:"not null;default:1" json:"-"`                                                 // 代理级总闸:名下客户「运营学堂」显隐;1=显示(默认,仍须代理已配置 enabled 公众号) 0=统一隐藏(菜单/页面/接口);仅 org_type='agent' 有意义;PortalMe 下发时动态判定(迁移0153)。json:"-" 不外发:仅经 /agent/settings/customer-academy 专用端点下发
	AgentPlatformPromptsEnabled int8            `gorm:"not null;default:1" json:"-"`                                                 // 代理旗下企业使用平台公共提示词总闸
	MigrationStatus             string          `gorm:"column:migration_status;size:20;not null;default:''" json:"migration_status"` // 迁出状态;空=正常 'migrated'=已迁出到node(中心只读+禁登录);仅 org_type='enterprise' 有意义
	MigratedAt                  *time.Time      `gorm:"column:migrated_at" json:"migrated_at,omitempty"`                             // 迁出到node的确认时间
	Status                      int8            `gorm:"not null;default:1" json:"status"`                                            // 1=active 0=suspended
	CertStatus                  string          `gorm:"size:20;not null;default:'unverified'" json:"cert_status"`
	CertPayload                 json.RawMessage `gorm:"type:json" json:"cert_payload,omitempty"`
	CertSubmittedAt             *time.Time      `json:"cert_submitted_at,omitempty"`
	CertReviewedAt              *time.Time      `json:"cert_reviewed_at,omitempty"`
	CertReviewerID              int64           `gorm:"not null;default:0" json:"cert_reviewer_id"`
	CertReviewNote              string          `gorm:"size:500;not null;default:''" json:"cert_review_note"`
	ServicePlan                 string          `gorm:"size:40;not null;default:'trial'" json:"service_plan"`
	ServiceStartedAt            *time.Time      `json:"service_started_at,omitempty"`
	ServiceExpiresAt            *time.Time      `json:"service_expires_at,omitempty"`
	CreatedAt                   time.Time       `json:"created_at"`
	UpdatedAt                   time.Time       `json:"updated_at"`
	DeletedAt                   gorm.DeletedAt  `gorm:"index" json:"-"`

	// GeneratedPassword 非持久化:建"组织+管理员"时若未提供管理员密码、由系统自动生成,
	// 在创建响应里回显一次(明文,供超管/代理转交)。绝不入库(gorm:"-"),平时不出现(omitempty)。
	GeneratedPassword string `gorm:"-" json:"generated_password,omitempty"`

	// SignupGiftGranted / SignupGiftWarning 非持久化:建客户时迎新礼(平台或代理自费赠送)的结果回显,
	// 供前端建客户后提示。绝不入库(gorm:"-"),平时不出现(omitempty)。
	SignupGiftGranted int64  `gorm:"-" json:"signup_gift_granted,omitempty"` // 本次实际赠送给新客户的算力值
	SignupGiftWarning string `gorm:"-" json:"signup_gift_warning,omitempty"` // 代理自费赠送因算力不足等未生效时的提示
}

// Expired 服务期是否已过期(ServiceExpiresAt 为 NULL = 永久不过期)。
func (o *Organization) Expired() bool {
	if o.ServiceExpiresAt == nil {
		return false
	}
	return time.Now().After(*o.ServiceExpiresAt)
}

// DaysLeft 剩余天数(向下取整);永不过期返回 -1。
func (o *Organization) DaysLeft() int {
	if o.ServiceExpiresAt == nil {
		return -1
	}
	d := time.Until(*o.ServiceExpiresAt)
	if d < 0 {
		return 0
	}
	return int(d.Hours() / 24)
}

// TableName GORM 表名映射。
func (Organization) TableName() string { return "organizations" }

// MigrationStatusMigrated 企业已迁出到 node 的状态值(中心侧只读 + 禁登录)。
const MigrationStatusMigrated = "migrated"

// Migrated 该企业是否已迁出到 node 节点。迁出后中心侧应拒绝其用户登录并只读归档其数据。
func (o *Organization) Migrated() bool { return o.MigrationStatus == MigrationStatusMigrated }

// CertStatusVerified 企业认证「已通过」态(cert_status 取值之一)。
const CertStatusVerified = "verified"

// ErrCertUnverified 企业认证未通过;对外发布/投放/扣费类领域动作的服务层守卫返回此错误。
// 与 HTTP 中间件 CertVerifiedGate 同语义,作为不依赖路由挂载的最后一道防线。
var ErrCertUnverified = errors.New("企业认证未通过,完成认证审核后方可对外发布/投放")

// IsCertVerified 该企业认证是否已通过。
func (o *Organization) IsCertVerified() bool { return o.CertStatus == CertStatusVerified }

// EnsureCertVerified 服务层认证守卫:企业 cert_status != verified → 返回 ErrCertUnverified。
//
// 注入到「对外发布/投放」类领域动作(meiti.Place / site.PublishSite)里,使认证门禁成为
// 领域不变量:HTTP 中间件 CertVerifiedGate 是第一道快速失败,本守卫确保任何不经该中间件的
// 调用路径(后台自动任务、未来内部直调)同样无法绕过认证完成对外发布/扣费。
func (s *Service) EnsureCertVerified(tenantID int64) error {
	o, err := s.Get(tenantID)
	if err != nil {
		return err
	}
	if !o.IsCertVerified() {
		return ErrCertUnverified
	}
	return nil
}

// MarkMigrated 把若干企业标记为「已迁出到 node」(迁移对账通过后由迁移流程调用)。
// 仅对 org_type='enterprise' 生效,避免误标代理行。
func (s *Service) MarkMigrated(tenantIDs []int64) error {
	if len(tenantIDs) == 0 {
		return nil
	}
	now := time.Now()
	return s.db.Model(&Organization{}).
		Where("id IN ? AND org_type = ?", tenantIDs, "enterprise").
		Updates(map[string]any{
			"migration_status": MigrationStatusMigrated,
			"migrated_at":      &now,
			// 迁出即吊销中心侧公开看板:关开关 + 清 token,避免中心继续用只读归档数据对外渲染
			// (与 node 实时看板分叉)。公开端点另有 Migrated() 兜底,这里做数据层收口。
			"dashboard_enabled":     0,
			"dashboard_share_token": "",
		}).Error
}

// ListOpts 列表查询参数。
type ListOpts struct {
	Keyword       string // 模糊匹配 name / display_name
	Status        *int8  // nil=全部,0/1=指定
	OrgType       string // ""=全部;enterprise/agent
	ParentAgentID *int64 // nil=不限;0=超管直客;>0=指定代理名下
	Page          int
	PageSize      int
}

// Service 组织域服务。
type Service struct {
	db *gorm.DB

	// TrialDaysFn 返回"新建企业"默认试用期天数(可运行时配置)。
	// 可空:nil 或返回 <=0 时回落 defaultTrialDays。由 app 启动期注入(读 systemsettings)。
	TrialDaysFn func() int

	// OnEnterpriseCreated 可空:新建 org_type=enterprise 成功(已拿到 o.ID)后触发的回调。
	// 由 app 启动期注入(异步为新企业插入默认知识库模板等"建企业副作用");nil 时跳过。
	// 仅对 enterprise 触发——代理(org_type=agent)不触发,绝不给代理灌默认知识库。
	// 回调自身须 best-effort(内部异步、吞错),绝不阻断/失败企业创建。
	OnEnterpriseCreated func(tenantID int64)
}

// defaultTrialDays 新建企业兜底试用期(天)。绝不让企业默认"永久"。
const defaultTrialDays = 90

const (
	// MetricAccountSourceTenant 保持既有行为：企业只使用自己登录的 AI 测评账号。
	MetricAccountSourceTenant = "tenant"
	// MetricAccountSourcePlatform 使用中心维护的公共 AI 测评账号池。
	MetricAccountSourcePlatform = "platform"
)

// NormalizeMetricAccountSource 收口账号来源枚举。空值只用于兼容旧调用方，按 tenant 处理；
// 非法值必须拒绝，避免数据库出现执行层无法解释的第三种来源。
func NormalizeMetricAccountSource(source string) (string, error) {
	source = strings.ToLower(strings.TrimSpace(source))
	if source == "" {
		return MetricAccountSourceTenant, nil
	}
	if source != MetricAccountSourceTenant && source != MetricAccountSourcePlatform {
		return "", errors.New("metric_account_source must be tenant or platform")
	}
	return source, nil
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

// trialDays 取新建企业默认试用期天数;注入源无效时回落 defaultTrialDays。
func (s *Service) trialDays() int {
	if s.TrialDaysFn != nil {
		if d := s.TrialDaysFn(); d > 0 {
			return d
		}
	}
	return defaultTrialDays
}

// Create 创建组织。name 唯一(软删后可重用,uk 含 deleted_at)。
//
// org_type 是"代理 / 企业"两域的唯一物理判据,这里做收口白名单:空回落 enterprise,
// 非 {enterprise, agent} 一律拒绝,避免上层疏漏写入既不进企业列表也不进代理列表的"幽灵组织"。
// ErrNameTaken 企业/代理名称已被占用(活跃行)。供 handler 直接回友好文案。
var ErrNameTaken = errors.New("该名称已被占用,企业/代理名称需唯一")

func (s *Service) Create(o *Organization) error {
	o.Name = strings.TrimSpace(o.Name)
	if o.Name == "" {
		return errors.New("name is required")
	}
	// 活跃行名称预检(现有 uk_name_alive 含 deleted_at,对活跃行不生效;0080 加生成列唯一后
	// DB 兜底,这里给友好提示)。Count 经 GORM 软删过滤,只计活跃行。
	var nameCnt int64
	if err := s.db.Model(&Organization{}).Where("name = ?", o.Name).Count(&nameCnt).Error; err != nil {
		return err
	}
	if nameCnt > 0 {
		return ErrNameTaken
	}
	o.OrgType = strings.TrimSpace(o.OrgType)
	if o.OrgType == "" {
		o.OrgType = "enterprise"
	}
	if o.OrgType != "enterprise" && o.OrgType != "agent" {
		return errors.New("invalid org_type")
	}
	if o.OrgType == "enterprise" {
		metricAccountSource, err := NormalizeMetricAccountSource(o.MetricAccountSource)
		if err != nil {
			return err
		}
		o.MetricAccountSource = metricAccountSource
	} else {
		// 代理组织不运行企业测评任务，固定保留兼容默认值。
		o.MetricAccountSource = MetricAccountSourceTenant
	}
	if o.Status == 0 {
		o.Status = 1
	}
	if strings.TrimSpace(o.CertStatus) == "" {
		o.CertStatus = "unverified"
	}
	// 服务期默认值收口:企业(enterprise)若调用方未显式指定到期时间,给一段有限试用期,
	// 绝不默认"永久"(NULL=不过期)。永久仅允许超管在续期弹窗里显式设置。
	// 代理(agent)不在此默认——agent 路由同样过 TenantGate 的到期门禁,默认有限期会把代理
	// 自己锁死;其服务期由超管按需设置。
	if o.OrgType == "enterprise" && o.ServiceExpiresAt == nil {
		now := time.Now()
		if o.ServiceStartedAt == nil {
			o.ServiceStartedAt = &now
		}
		exp := o.ServiceStartedAt.AddDate(0, 0, s.trialDays())
		o.ServiceExpiresAt = &exp
		if strings.TrimSpace(o.ServicePlan) == "" {
			o.ServicePlan = "trial"
		}
	}
	if err := s.db.Create(o).Error; err != nil {
		if strings.Contains(err.Error(), "Duplicate entry") {
			return ErrNameTaken // 并发兜底:预检与插入之间被抢注
		}
		return err
	}
	// 建企业副作用回调(仅 enterprise):超管建企业 / 代理建客户都经此入库,故都会触发;
	// 代理(agent)被 org_type 守卫排除。回调内部异步 best-effort,不影响本次创建结果。
	if o.OrgType == "enterprise" && s.OnEnterpriseCreated != nil {
		s.OnEnterpriseCreated(o.ID)
	}
	return nil
}

// ── 运营方内部组织(售前体检工作台) ─────────────────────────────────────────
//
// GEO 体检是【售前】动作:超管/节点给还不是客户的公司出报告,执行用的 AI 账号是运营方
// 自己登录维护的。账号/任务等 metric 数据都按 tenant_id 归属,而 super_admin 的用户行
// tenant_id 恒 0,platform_accounts 里 tenant_id=0 又是「平台公共池」的保留语义 —— 因此
// 给运营方懒创建一个专用内部组织(org_type='internal')承接归属。
//
// 'internal' 不在 Create 的 org_type 白名单里(那是防【误】写幽灵组织;这里是显式建),
// 全库 org_type 判断均为等值比较,internal 行天然不进企业列表/代理列表/各类统计与计费。
// 中心代理不用它:代理本身就是 org_type='agent' 的组织,直接以自己为操作租户。

// OperatorOrgName 内部售前工作台组织的固定 name(uk 唯一;双下划线技术名避免与真实客户撞名)。
const OperatorOrgName = "__presales_checkup_ops__"

// FindOperatorOrgID returns the existing central GEO checkup account owner
// without creating it. Managed enterprise metric tasks must not implicitly
// create an empty operator workspace while checking account availability.
func (s *Service) FindOperatorOrgID() (int64, error) {
	var o Organization
	if err := s.db.Select("id").Where("org_type = ?", "internal").Order("id ASC").First(&o).Error; err != nil {
		return 0, err
	}
	return o.ID, nil
}

// EnsureOperatorOrg 取(无则建)本部署的内部售前工作台组织,返回其 id。
// 中心与每个独立节点的库里各有一个;并发首調由 name 唯一键兜底(撞键即重查)。
func (s *Service) EnsureOperatorOrg() (int64, error) {
	var o Organization
	err := s.db.Where("org_type = ?", "internal").Order("id ASC").First(&o).Error
	if err == nil {
		return o.ID, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, err
	}
	now := time.Now()
	fresh := &Organization{
		Name:        OperatorOrgName,
		DisplayName: "售前体检工作台",
		OrgType:     "internal",
		Description: "系统内部组织:承接运营方(超管/节点)售前 GEO 体检的 AI 账号与测评任务归属;不面向任何客户,无登录账号。",
		// metric_enabled 必须为 1:调度器只拉起 metric_enabled=1 的租户任务(DueScheduledTasks)。
		MetricEnabled: 1,
		Status:        1,
		CertStatus:    "unverified", // 无认证概念;metric 侧对 internal/agent 跳过 cert 门禁
		ServicePlan:   "internal",   // 无服务期(NULL=不过期):没有登录态,不经 TenantGate,不会被试用期锁死
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if cerr := s.db.Create(fresh).Error; cerr != nil {
		// 并发抢建/名称被占:回查一次,查得到就用现成的。
		if e2 := s.db.Where("org_type = ?", "internal").Order("id ASC").First(&o).Error; e2 == nil {
			return o.ID, nil
		}
		return 0, cerr
	}
	return fresh.ID, nil
}

// OrgTypeOf 取某组织的 org_type('enterprise'/'agent');不存在返回错误。
// 供 user 域在建号时校验 role 与所属组织类别是否匹配(避免在代理租户里建企业管理员等错配)。
func (s *Service) OrgTypeOf(id int64) (string, error) {
	var o Organization
	if err := s.db.Select("org_type").First(&o, id).Error; err != nil {
		return "", err
	}
	return o.OrgType, nil
}

// Update 更新组织资料;只动资料字段。
// 注意:cert_status 不在此处更新——认证状态只能由 SubmitCertification / ReviewCertification 改,
// 否则"编辑资料"读旧值整体回写会与并发的提交/审核竞态,静默回滚认证状态。
func (s *Service) Update(o *Organization) error {
	if o.ID <= 0 {
		return errors.New("id required")
	}
	return s.db.Model(&Organization{}).Where("id = ?", o.ID).Updates(map[string]any{
		"display_name":  o.DisplayName,
		"logo_url":      o.LogoURL,
		"industry":      o.Industry,
		"description":   o.Description,
		"contact_email": o.ContactEmail,
		"contact_phone": o.ContactPhone,
		"updated_at":    time.Now(),
	}).Error
}

// SubmitCertification 企业端提交认证材料(payload 由前端 JSON 直传)。
// 状态从 unverified/rejected 变 pending,记录 submitted_at。
func (s *Service) SubmitCertification(id int64, payload json.RawMessage) error {
	if id <= 0 {
		return errors.New("id required")
	}
	now := time.Now()
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(map[string]any{
		"cert_payload":      payload,
		"cert_status":       "pending",
		"cert_submitted_at": now,
		"cert_review_note":  "",
		"updated_at":        now,
	}).Error
}

// ReviewCertification 超管审核。decision 取 'approved' / 'rejected'。
func (s *Service) ReviewCertification(id, reviewerID int64, decision, note string) error {
	if id <= 0 || reviewerID <= 0 {
		return errors.New("id and reviewer_id required")
	}
	if decision != "approved" && decision != "rejected" {
		return errors.New("decision must be approved/rejected")
	}
	now := time.Now()
	target := "verified"
	if decision == "rejected" {
		target = "rejected"
	}
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(map[string]any{
		"cert_status":      target,
		"cert_reviewed_at": now,
		"cert_reviewer_id": reviewerID,
		"cert_review_note": note,
		"updated_at":       now,
	}).Error
}

// SetStatus 启停组织。
func (s *Service) SetStatus(id int64, status int8) error {
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(map[string]any{
		"status":     status,
		"updated_at": time.Now(),
	}).Error
}

// SetStorefrontEnabled 由超管控制企业是否开通"05 立门面"。
//
// 关闭后 portal 站点 / 留资 / AI 客服 等 API 都会返回 403;
// 已发布的对外站点 (/s/:slug/*) 是否同步下线由 caller 决定:当前实现是"关 storefront 不主动下线已发布站点"。
// 若要强制下线,在关闭时手动 PUT site status=suspended。
func (s *Service) SetStorefrontEnabled(id int64, enabled int8) error {
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(map[string]any{
		"storefront_enabled": enabled,
		"updated_at":         time.Now(),
	}).Error
}

// SetMetricEnabled 由超管/代理控制企业是否开通「AI 测评」。
// 关闭后该企业手动启动测评返回错误,定时调度也会跳过其任务/模板。
func (s *Service) SetMetricEnabled(id int64, enabled int8) error {
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(map[string]any{
		"metric_enabled": enabled,
		"updated_at":     time.Now(),
	}).Error
}

// SetMetricAccountSource 由中心超管为企业选择 AI 测评账号来源。
// 仅 enterprise 行可写；调用方应在 HTTP 层先做中心形态门禁。
func (s *Service) SetMetricAccountSource(id int64, source string) error {
	if id <= 0 {
		return errors.New("id required")
	}
	normalized, err := NormalizeMetricAccountSource(source)
	if err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		// Serialize source switches with every final private-account mutation.
		// Those paths lock this same organization row before creating, replacing,
		// renaming, or deleting credentials, so an older portal/desktop request can
		// never commit after this setting has changed to platform management.
		var org Organization
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id").Where("id = ? AND org_type = ?", id, "enterprise").
			Take(&org).Error; err != nil {
			return err
		}
		res := tx.Model(&Organization{}).Where("id = ?", org.ID).Updates(map[string]any{
			"metric_account_source": normalized,
			"updated_at":            time.Now(),
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
}

// SetImageAutoAnnotate 设置「上传图片后是否自动标注」(1=自动 0=手动)。企业在图库自助切换。
func (s *Service) SetImageAutoAnnotate(id int64, enabled int8) error {
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(map[string]any{
		"image_auto_annotate": enabled,
		"updated_at":          time.Now(),
	}).Error
}

// SetImageGenEnabled 由超管/两种代理逐企业控制「AI 生图」开关(1=开通 0=关闭,默认关闭,迁移 0152)。
// 关闭后门户隐藏全部生图入口、生图任务接口返回 403;存量模板/队列任务里配图来源为 'ai' 的,
// 执行期由 imagejob.EffectiveSourceMode 降级为 'gallery',自动链路不报错。仅对 enterprise 行有意义。
func (s *Service) SetImageGenEnabled(id int64, enabled int8) error {
	return s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", id, "enterprise").Updates(map[string]any{
		"image_gen_enabled": enabled,
		"updated_at":        time.Now(),
	}).Error
}

// SetRechargeEnabled 由超管/两种代理逐企业控制「充值下单」开关(0=禁用 1=允许)。
// 关闭后 payment.CreateRecharge 拒绝下单;不影响已有余额消费与代理代充。仅对 enterprise 行有意义。
func (s *Service) SetRechargeEnabled(id int64, enabled int8) error {
	return s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", id, "enterprise").Updates(map[string]any{
		"recharge_enabled": enabled,
		"updated_at":       time.Now(),
	}).Error
}

// SetCreditExchangeEnabled 由超管/两种代理逐企业控制「余额兑换算力」开关(0=禁用 1=允许)。
// 关闭后 credit.BuyCredits/BuyCreditsBySpend 与 node pricing.BuyCreditsNode 拒绝兑换;不影响已有算力消费。仅对 enterprise 行有意义。
func (s *Service) SetCreditExchangeEnabled(id int64, enabled int8) error {
	return s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", id, "enterprise").Updates(map[string]any{
		"credit_exchange_enabled": enabled,
		"updated_at":              time.Now(),
	}).Error
}

// SetLLMProvider 设置企业选用的 LLM 模型(api_providers.id;0=平台默认)。
// 企业自己在门户切换、或超管/代理代设。provider 合法性(存在/enabled/属平台池)由 handler 校验;
// 这里只落库。所选 provider 被删/禁用时由 llm 选择层自动回落平台默认池(见 SelectByID 失败回落)。
func (s *Service) SetLLMProvider(id, providerID int64) error {
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(map[string]any{
		"llm_provider_id": providerID,
		"updated_at":      time.Now(),
	}).Error
}

// SetSelfmediaEnabled 由超管(直属客户)/代理(旗下客户,须先有 selfmedia_agent_enabled)控制企业是否开通「自媒体发文」。
// 关闭后该企业 portal 不显示自媒体菜单/页面,相关接口也返回 403。
func (s *Service) SetSelfmediaEnabled(id int64, enabled int8) error {
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(map[string]any{
		"selfmedia_enabled": enabled,
		"updated_at":        time.Now(),
	}).Error
}

// SetSelfmediaDedupMode 由客户在门户自助切换「自媒体·文章去重模式」。
//
// 取值:none=不去重 / all=全部去重(每篇全网一次) / per_platform=单平台去重。
// 这里只做合法值兜底(防绕过 handler 传入脏值);具体去重判定由 selfmedia.Dispatch
// 按本字段执行。不引入 selfmedia 包(防 selfmedia→tenant 反向导入成环),故合法值在此内联。
func (s *Service) SetSelfmediaDedupMode(id int64, mode string) error {
	switch mode {
	case "none", "all", "per_platform":
	default:
		return errors.New("selfmedia_dedup_mode 必须为 none / all / per_platform 之一")
	}
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(map[string]any{
		"selfmedia_dedup_mode": mode,
		"updated_at":           time.Now(),
	}).Error
}

// SetSelfmediaAccountFailover 由客户在门户自助切换「自媒体·账号失败转投」(0=关 1=开)。
// 仅 org_type='enterprise' 有意义(限定防误置到代理行)。开启后某账号发文失败会自动轮询同平台
// 其它账号重投(具体逻辑由 selfmedia 域执行,见 tryAccountFailover)。
func (s *Service) SetSelfmediaAccountFailover(id int64, enabled int8) error {
	if enabled != 0 && enabled != 1 {
		return errors.New("selfmedia_account_failover 必须为 0 或 1")
	}
	return s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", id, "enterprise").Updates(map[string]any{
		"selfmedia_account_failover": enabled,
		"updated_at":                 time.Now(),
	}).Error
}

// SetAutoPublishWhenUnready 设置「配图未就绪时自动/批量发布是否仍强发」(0=不发缺图跳过[默认] 1=强发)。
// 客户在门户「自媒体·发布设置」自助切换。仅 enterprise 行有意义。R2 软策略,与「生成中硬不可发」无关。
func (s *Service) SetAutoPublishWhenUnready(id int64, enabled int8) error {
	if enabled != 0 && enabled != 1 {
		return errors.New("auto_publish_when_unready 必须为 0 或 1")
	}
	return s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", id, "enterprise").Updates(map[string]any{
		"auto_publish_when_unready": enabled,
		"updated_at":                time.Now(),
	}).Error
}

// SetCustomSiteEnabled 由超管(直属客户)/代理(旗下客户,须先有 custom_site_agent_enabled)控制企业是否开通「自定义站点」。
// 关闭后该企业 portal 不显示自定义站点菜单/页面,相关接口也返回 403。
func (s *Service) SetCustomSiteEnabled(id int64, enabled int8) error {
	if enabled != 0 && enabled != 1 {
		return errors.New("custom_site_enabled 必须为 0 或 1")
	}
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(map[string]any{
		"custom_site_enabled": enabled,
		"updated_at":          time.Now(),
	}).Error
}

// SetCustomSiteLimit 调整企业可配自定义站点数上限(0=不限);由超管/代理在企业管理处运营时调整。
func (s *Service) SetCustomSiteLimit(id int64, limit int) error {
	if limit < 0 {
		return errors.New("custom_site_limit 不能为负")
	}
	return s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", id, "enterprise").Updates(map[string]any{
		"custom_site_limit": limit,
		"updated_at":        time.Now(),
	}).Error
}

// SetCustomSiteAgentEnabled 由中心超管控制某代理是否具备「自定义站点」能力(仅对 org_type='agent' 有意义)。
// 关闭(0,默认)时代理端隐藏「为客户开自定义站点」入口且其设置接口被拒;开启(1)后代理才能逐客户开关。
func (s *Service) SetCustomSiteAgentEnabled(id int64, enabled int8) error {
	if enabled != 0 && enabled != 1 {
		return errors.New("custom_site_agent_enabled 必须为 0 或 1")
	}
	return s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", id, "agent").Updates(map[string]any{
		"custom_site_agent_enabled": enabled,
		"updated_at":                time.Now(),
	}).Error
}

// SetSelfmediaAgentEnabled 由中心超管控制某代理是否具备「自媒体发文」能力(仅对 org_type='agent' 有意义)。
// 关闭(0,默认)时代理端隐藏「为客户开自媒体发文」入口且其设置接口被拒;开启(1)后代理才能逐客户开关。
func (s *Service) SetSelfmediaAgentEnabled(id int64, enabled int8) error {
	if enabled != 0 && enabled != 1 {
		return errors.New("selfmedia_agent_enabled 必须为 0 或 1")
	}
	// 限定 org_type='agent':该位仅对代理有意义,防误置到企业行。
	return s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", id, "agent").Updates(map[string]any{
		"selfmedia_agent_enabled": enabled,
		"updated_at":              time.Now(),
	}).Error
}

func (s *Service) SetProxyPoolEnabled(id int64, enabled int8) error {
	if enabled != 0 && enabled != 1 {
		return errors.New("proxy_pool_enabled 必须为 0 或 1")
	}
	return s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", id, "agent").Update("proxy_pool_enabled", enabled).Error
}

// SetArticleReviewRequired 控制企业「文章发布(媒体广场投放)」是否需平台审核。
// 1=投放下单后挂 pending 等超管审核(默认);0=投放即自动放行(免审)。
func (s *Service) SetArticleReviewRequired(id int64, required int8) error {
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(map[string]any{
		"article_review_required": required,
		"updated_at":              time.Now(),
	}).Error
}

// SetAutomationReviewRequired 控制企业「自动任务模板」是否需平台审核。
// 1=模板每次保存挂 pending 等超管审核后才能启用(默认);0=保存即自动通过,可直接启用。
func (s *Service) SetAutomationReviewRequired(id int64, required int8) error {
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(map[string]any{
		"automation_review_required": required,
		"updated_at":                 time.Now(),
	}).Error
}

// SetGeoCheckupEnabled 由中心超管控制某代理是否开通「GEO 体检报告」能力(仅对 org_type='agent' 有意义,迁移0158)。
// 该功能默认不是所有代理都能用:关闭(0,默认)时代理端隐藏入口且体检接口被拒;开启(1)后代理可给名下企业发起严格版测评体检。
func (s *Service) SetGeoCheckupEnabled(id int64, enabled int8) error {
	if enabled != 0 && enabled != 1 {
		return errors.New("geo_checkup_enabled 必须为 0 或 1")
	}
	res := s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", id, "agent").Updates(map[string]any{
		"geo_checkup_enabled": enabled,
		"updated_at":          time.Now(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("目标不是代理")
	}
	return nil
}

// SetWechatMpAgentEnabled 由中心超管控制某代理是否开通「商学院·公众号推送渠道」能力
// (仅对 org_type='agent' 有意义,迁移0161;默认不开放,升级时已配置公众号的存量代理自动回填开)。
// 关闭(0)时表现同"未配置公众号":代理端隐藏「推送渠道」配置且接口被拒,名下客户的运营学堂/
// 扫码绑定/微信业务推送全停(wechatmp.ResolveForTenant 落空);开启(1)后恢复现状语义。
func (s *Service) SetWechatMpAgentEnabled(id int64, enabled int8) error {
	if enabled != 0 && enabled != 1 {
		return errors.New("wechat_mp_agent_enabled 必须为 0 或 1")
	}
	res := s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", id, "agent").Updates(map[string]any{
		"wechat_mp_agent_enabled": enabled,
		"updated_at":              time.Now(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("目标不是代理")
	}
	return nil
}

// WechatMpAgentEnabled 读某代理(org_type='agent')的「商学院·公众号推送渠道」能力位:true=已授权。
// 供 wechatmp.ResolveForTenant 功能闸(app.go 注入)与代理端配置接口守卫动态判定。读不到(代理不存在/
// 已软删等)按开启处理,避免瞬时读障误停存量推送——最终可见性仍要求命中 enabled 公众号。
func (s *Service) WechatMpAgentEnabled(agentID int64) bool {
	if agentID <= 0 {
		return true
	}
	var row struct{ WechatMpAgentEnabled int8 }
	if err := s.db.Model(&Organization{}).Select("wechat_mp_agent_enabled").
		Where("id = ? AND org_type = ?", agentID, "agent").Take(&row).Error; err != nil {
		return true
	}
	return row.WechatMpAgentEnabled != 0
}

// SetStationGroupAgentEnabled 由中心超管控制某代理是否具备「站群」能力(仅对 org_type='agent' 有意义,迁移0166)。
// 关闭(0,默认)时代理端隐藏站群菜单/账号配置且接口被拒;开启(1)后代理才能配置自建实例账号并给名下企业分配子站。
func (s *Service) SetStationGroupAgentEnabled(id int64, enabled int8) error {
	if enabled != 0 && enabled != 1 {
		return errors.New("station_group_agent_enabled 必须为 0 或 1")
	}
	res := s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", id, "agent").Updates(map[string]any{
		"station_group_agent_enabled": enabled,
		"updated_at":                  time.Now(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("目标不是代理")
	}
	return nil
}

// StationGroupAgentEnabled 读某代理的站群能力位:true=已授权。
// 供代理端站群路由门禁与 AgentMe 下发动态判定。注意与 WechatMp 等不同:站群是全新默认关能力位,
// 无存量需保护,读不到(代理不存在/软删)一律 fail-closed 返 false,绝不误授权。
func (s *Service) StationGroupAgentEnabled(agentID int64) bool {
	if agentID <= 0 {
		return false
	}
	var row struct{ StationGroupAgentEnabled int8 }
	if err := s.db.Model(&Organization{}).Select("station_group_agent_enabled").
		Where("id = ? AND org_type = ?", agentID, "agent").Take(&row).Error; err != nil {
		return false
	}
	return row.StationGroupAgentEnabled != 0
}

// SetNodeDeployEnabled 由超管控制某代理是否开放「独立部署」入口(仅对 org_type='agent' 有意义)。
// 关闭时:代理端菜单/路由隐藏 + 后端发布包接口拒绝(双重门禁)。
// 与 license 联动:签发 license 自动开启;吊销且该代理已无其它有效 license 时自动关闭。
func (s *Service) SetNodeDeployEnabled(id int64, enabled int8) error {
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(map[string]any{
		"node_deploy_enabled": enabled,
		"updated_at":          time.Now(),
	}).Error
}

// SetDashboardEnabled 由超管/代理控制企业「AI 数据看板」开关(逐企业)。
// 关闭后 portal 不显示看板菜单/页面,接口也返回 disabled。
func (s *Service) SetDashboardEnabled(id int64, enabled int8) error {
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(map[string]any{
		"dashboard_enabled": enabled,
		"updated_at":        time.Now(),
	}).Error
}

// SetDashboardFakeRatio 设置企业「AI 数据看板」真假数据百分比(0-100,逐企业)。
// 0=全真实,100=全亮眼虚构;调用方须先把 ratio 夹到 [0,100]。由超管/代理控制。
func (s *Service) SetDashboardFakeRatio(id int64, ratio int8) error {
	if ratio < 0 || ratio > 100 {
		return errors.New("dashboard_fake_ratio 必须在 0-100 之间")
	}
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(map[string]any{
		"dashboard_fake_ratio": ratio,
		"updated_at":           time.Now(),
	}).Error
}

// SetDashboardFabricationAllowed 由中心超管控制某代理的「看板真假参半」授权(逐代理,仅对 org_type='agent' 有意义)。
// 关闭(0,默认)时该代理只能出纯真看板:无论其客户库里存的 dashboard_fake_ratio 是多少,装配时一律按 0;
// 设 ratio>0 的接口也会被拒。开启(1)后该代理(含其 node 节点)才能调比例美化数据。
func (s *Service) SetDashboardFabricationAllowed(id int64, allowed int8) error {
	if allowed != 0 && allowed != 1 {
		return errors.New("dashboard_fabrication_allowed 必须为 0 或 1")
	}
	// 限定 org_type='agent':该位仅对代理有意义,防未来非 HTTP 调用(license 导入/批量工具)误置到企业行。
	return s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", id, "agent").Updates(map[string]any{
		"dashboard_fabrication_allowed": allowed,
		"updated_at":                    time.Now(),
	}).Error
}

// MaxAgentSignupGiftCredits 代理「新客自费赠送」单笔金额上界:防误填巨额(如多打几个 0)一次扣空代理算力。
const MaxAgentSignupGiftCredits = 1_000_000

// SetAgentSignupGift 代理自助配置「新客自费赠送」:开关 + 金额(从代理算力扣)。仅对 org_type='agent' 行生效。
// 限定 org_type='agent' 防误置到企业行;金额非负且 <= MaxAgentSignupGiftCredits。
func (s *Service) SetAgentSignupGift(id int64, enabled int8, credits int64) error {
	if enabled != 0 && enabled != 1 {
		return errors.New("agent_signup_gift_enabled 必须为 0 或 1")
	}
	if credits < 0 || credits > MaxAgentSignupGiftCredits {
		return fmt.Errorf("赠送算力值须在 0 - %d 之间", MaxAgentSignupGiftCredits)
	}
	if enabled == 1 && credits <= 0 {
		return errors.New("开启自费赠送时,赠送算力值需为正")
	}
	res := s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", id, "agent").Updates(map[string]any{
		"agent_signup_gift_enabled": enabled,
		"agent_signup_gift_credits": credits,
		"updated_at":                time.Now(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("仅代理可配置新客赠送")
	}
	return nil
}

// SetAgentRechargeEnabled 代理自助配置「名下客户自助充值入口」总闸。仅对 org_type='agent' 行生效。
// 0=统一关闭名下所有客户的自助充值(只能由代理手动充值)、1=允许(默认)。门禁在 payment.CreateRecharge
// 下单时按客户归属代理动态判定,对已有客户与新客户同时即时生效;无需逐客户写值。限定 org_type='agent' 防误置到企业行。
func (s *Service) SetAgentRechargeEnabled(id int64, enabled int8) error {
	if enabled != 0 {
		enabled = 1
	}
	res := s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", id, "agent").Updates(map[string]any{
		"agent_recharge_enabled": enabled,
		"updated_at":             time.Now(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("仅代理可配置名下客户充值入口")
	}
	return nil
}

// AgentRechargeEnabled 读某代理(org_type='agent')的「名下客户自助充值入口」总闸:true=允许。
// 供 payment 下单门禁 / portal 入口显示动态判定。读不到(代理不存在/已软删等)按允许处理,避免误拦;
// 真正的硬拦截以 payment.CreateRecharge 为准。用 Model(&Organization{}) 让 GORM 注入软删 scope
// (deleted_at IS NULL),避免读到已软删代理的陈旧总闸值。
func (s *Service) AgentRechargeEnabled(agentID int64) bool {
	if agentID <= 0 {
		return true
	}
	var row struct{ AgentRechargeEnabled int8 }
	if err := s.db.Model(&Organization{}).Select("agent_recharge_enabled").
		Where("id = ? AND org_type = ?", agentID, "agent").Take(&row).Error; err != nil {
		return true
	}
	return row.AgentRechargeEnabled != 0
}

// SetAgentCreditExchangeEnabled 代理自助配置「名下客户余额兑换算力入口」总闸(与充值总闸 SetAgentRechargeEnabled 对称,迁移0151)。
// 仅对 org_type='agent' 行生效。0=统一关闭名下所有客户的自助兑换(隐藏门户兑换 UI)、1=允许(默认)。门禁在兑换时
// 按客户归属代理动态判定(中心 credit.BuyCredits/BuyCreditsBySpend、node pricing.BuyCreditsNode),对已有客户与新客户
// 同时即时生效;无需逐客户写值。限定 org_type='agent' 防误置到企业行。
func (s *Service) SetAgentCreditExchangeEnabled(id int64, enabled int8) error {
	if enabled != 0 {
		enabled = 1
	}
	res := s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", id, "agent").Updates(map[string]any{
		"agent_credit_exchange_enabled": enabled,
		"updated_at":                    time.Now(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("仅代理可配置名下客户兑换入口")
	}
	return nil
}

// AgentCreditExchangeEnabled 读某代理(org_type='agent')的「名下客户余额兑换算力入口」总闸:true=允许。
// 供 credit/pricing 兑换门禁 / portal 入口显示动态判定。读不到(代理不存在/已软删等)按允许处理,避免误拦;
// 真正的硬拦截以 credit.BuyCredits / pricing.BuyCreditsNode 为准。用 Model(&Organization{}) 让 GORM 注入软删 scope
// (deleted_at IS NULL),避免读到已软删代理的陈旧总闸值。
func (s *Service) AgentCreditExchangeEnabled(agentID int64) bool {
	if agentID <= 0 {
		return true
	}
	var row struct{ AgentCreditExchangeEnabled int8 }
	if err := s.db.Model(&Organization{}).Select("agent_credit_exchange_enabled").
		Where("id = ? AND org_type = ?", agentID, "agent").Take(&row).Error; err != nil {
		return true
	}
	return row.AgentCreditExchangeEnabled != 0
}

// SetAgentAcademyEnabled 代理自助配置「名下客户运营学堂显隐」总闸(与充值/兑换总闸同构,迁移0153)。
// 仅对 org_type='agent' 行生效。0=名下所有客户统一隐藏运营学堂(菜单/页面/接口)、1=显示(默认,仍须该代理
// 已配置 enabled 公众号才真正可见)。PortalMe 下发 wechat_ops_enabled 时按客户归属代理动态判定,对已有客户
// 与新客户同时即时生效;无需逐客户写值。限定 org_type='agent' 防误置到企业行。
func (s *Service) SetAgentAcademyEnabled(id int64, enabled int8) error {
	if enabled != 0 {
		enabled = 1
	}
	res := s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", id, "agent").Updates(map[string]any{
		"agent_academy_enabled": enabled,
		"updated_at":            time.Now(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("仅代理可配置名下客户运营学堂显隐")
	}
	return nil
}

// AgentAcademyEnabled 读某代理(org_type='agent')的「名下客户运营学堂显隐」总闸:true=显示。
// 供 PortalMe 的 wechat_ops_enabled 折算与 portal 学堂接口门禁动态判定。读不到(代理不存在/已软删等)
// 按显示处理,避免误拦——最终可见性仍要求 wechatmp.ResolveForTenant 命中 enabled 公众号。
func (s *Service) AgentAcademyEnabled(agentID int64) bool {
	if agentID <= 0 {
		return true
	}
	var row struct{ AgentAcademyEnabled int8 }
	if err := s.db.Model(&Organization{}).Select("agent_academy_enabled").
		Where("id = ? AND org_type = ?", agentID, "agent").Take(&row).Error; err != nil {
		return true
	}
	return row.AgentAcademyEnabled != 0
}

// ParentAgentID 读某企业的归属代理 id(parent_agent_id);0=超管直属/读取失败。供充值总闸解析客户归属。
// 同样走 Model(&Organization{}) 继承软删 scope,不读软删行。
func (s *Service) ParentAgentID(tenantID int64) int64 {
	var row struct{ ParentAgentID int64 }
	if err := s.db.Model(&Organization{}).Select("parent_agent_id").
		Where("id = ?", tenantID).Take(&row).Error; err != nil {
		return 0
	}
	return row.ParentAgentID
}

// PlatformPromptsAllowed checks the enterprise and its agent on every read so
// switching the agent gate takes effect for saved jobs as well as the UI.
func (s *Service) PlatformPromptsAllowed(tenantID int64) bool {
	var org Organization
	if err := s.db.Select("id", "parent_agent_id").Where("id = ? AND org_type = ?", tenantID, "enterprise").First(&org).Error; err != nil {
		return false
	}
	if org.ParentAgentID == 0 {
		return true
	}
	var agent Organization
	if err := s.db.Select("id", "agent_platform_prompts_enabled").Where("id = ? AND org_type = ?", org.ParentAgentID, "agent").First(&agent).Error; err != nil {
		return false
	}
	return agent.AgentPlatformPromptsEnabled == 1
}

func (s *Service) SetAgentPlatformPromptsEnabled(agentID int64, enabled int8) error {
	if enabled != 0 && enabled != 1 {
		return errors.New("enabled must be 0 or 1")
	}
	res := s.db.Model(&Organization{}).Where("id = ? AND org_type = ?", agentID, "agent").Updates(map[string]any{
		"agent_platform_prompts_enabled": enabled,
		"updated_at":                     time.Now(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("agent not found")
	}
	return nil
}

// EnsureDashboardToken 确保企业有看板公开分享 token:已有则原样返回(稳定不变,关再开复用旧链接),
// 没有则生成一个不可猜 token 落库并返回。开启看板时调用。
func (s *Service) EnsureDashboardToken(id int64) (string, error) {
	var o Organization
	if err := s.db.Select("id", "dashboard_share_token").First(&o, id).Error; err != nil {
		return "", err
	}
	if o.DashboardShareToken != "" {
		return o.DashboardShareToken, nil
	}
	token, err := genShareToken()
	if err != nil {
		return "", err
	}
	if err := s.db.Model(&Organization{}).Where("id = ?", id).Updates(map[string]any{
		"dashboard_share_token": token,
		"updated_at":            time.Now(),
	}).Error; err != nil {
		return "", err
	}
	return token, nil
}

// GetByDashboardToken 按看板分享 token 取企业(公开页用)。token 空直接拒,防 default ” 命中。
func (s *Service) GetByDashboardToken(token string) (*Organization, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New("token 为空")
	}
	var o Organization
	if err := s.db.Where("dashboard_share_token = ?", token).First(&o).Error; err != nil {
		return nil, err
	}
	return &o, nil
}

// genShareToken 生成 32 hex 字符(128bit)的不可猜分享 token。
func genShareToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Get 取单个组织。
func (s *Service) Get(id int64) (*Organization, error) {
	var o Organization
	if err := s.db.First(&o, id).Error; err != nil {
		return nil, err
	}
	return &o, nil
}

// List 分页查询。
func (s *Service) List(opts ListOpts) ([]Organization, int64, error) {
	q := s.db.Model(&Organization{})
	if k := strings.TrimSpace(opts.Keyword); k != "" {
		like := "%" + k + "%"
		q = q.Where("name LIKE ? OR display_name LIKE ?", like, like)
	}
	if opts.Status != nil {
		q = q.Where("status = ?", *opts.Status)
	}
	if opts.OrgType != "" {
		q = q.Where("org_type = ?", opts.OrgType)
	}
	if opts.ParentAgentID != nil {
		q = q.Where("parent_agent_id = ?", *opts.ParentAgentID)
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.PageSize <= 0 || opts.PageSize > 200 {
		opts.PageSize = 20
	}

	var rows []Organization
	err := q.Order("id DESC").Offset((opts.Page - 1) * opts.PageSize).
		Limit(opts.PageSize).Find(&rows).Error
	return rows, total, err
}

// Delete 软删。
// NamesByIDs 批量取租户显示名(用于跨租户列表的展示)。
// 优先取 display_name,空则退到 name。
func (s *Service) NamesByIDs(ids []int64) (map[int64]string, error) {
	if len(ids) == 0 {
		return map[int64]string{}, nil
	}
	type row struct {
		ID          int64
		Name        string
		DisplayName string
	}
	var rows []row
	if err := s.db.Model(&Organization{}).
		Select("id, name, display_name").Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(rows))
	for _, r := range rows {
		if r.DisplayName != "" {
			out[r.ID] = r.DisplayName
		} else {
			out[r.ID] = r.Name
		}
	}
	return out, nil
}

func (s *Service) Delete(id int64) error {
	return s.db.Delete(&Organization{}, id).Error
}

// AgentOwner 企业归属代理的精简信息(供超管审核列表显示「归属代理」,代审时知道归属)。
type AgentOwner struct {
	AgentID   int64  `json:"agent_id"`
	AgentName string `json:"agent_name"`
}

// AgentOwnersByTenants 批量解析若干企业 tenant 的归属代理(parent_agent_id>0 才有)。
// 返回 map[企业tenantID]AgentOwner;超管直客(parent_agent_id=0)不在 map 中。
func (s *Service) AgentOwnersByTenants(tenantIDs []int64) (map[int64]AgentOwner, error) {
	out := map[int64]AgentOwner{}
	if len(tenantIDs) == 0 {
		return out, nil
	}
	type row struct {
		ID            int64
		ParentAgentID int64
	}
	var rows []row
	if err := s.db.Model(&Organization{}).
		Select("id, parent_agent_id").Where("id IN ?", tenantIDs).Find(&rows).Error; err != nil {
		return nil, err
	}
	agentSet := map[int64]struct{}{}
	for _, r := range rows {
		if r.ParentAgentID > 0 {
			agentSet[r.ParentAgentID] = struct{}{}
		}
	}
	agentIDs := make([]int64, 0, len(agentSet))
	for id := range agentSet {
		agentIDs = append(agentIDs, id)
	}
	names, _ := s.NamesByIDs(agentIDs)
	for _, r := range rows {
		if r.ParentAgentID > 0 {
			out[r.ID] = AgentOwner{AgentID: r.ParentAgentID, AgentName: names[r.ParentAgentID]}
		}
	}
	return out, nil
}

// CountPendingCertByAgent 本代理名下企业中待审认证数(待办/通知用)。
func (s *Service) CountPendingCertByAgent(agentTenantID int64) (int64, error) {
	if agentTenantID <= 0 {
		return 0, nil
	}
	var n int64
	err := s.db.Model(&Organization{}).
		Where("parent_agent_id = ? AND org_type = ? AND cert_status = ?", agentTenantID, "enterprise", "pending").
		Count(&n).Error
	return n, err
}

// CustomerCountByAgents 批量统计若干代理名下的企业客户数(已自动排除软删)。
func (s *Service) CustomerCountByAgents(ids []int64) (map[int64]int64, error) {
	out := map[int64]int64{}
	if len(ids) == 0 {
		return out, nil
	}
	type row struct {
		ParentAgentID int64
		Cnt           int64
	}
	var rows []row
	if err := s.db.Model(&Organization{}).
		Select("parent_agent_id, COUNT(*) AS cnt").
		Where("parent_agent_id IN ? AND org_type = ?", ids, "enterprise").
		Group("parent_agent_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ParentAgentID] = r.Cnt
	}
	return out, nil
}

// 服务期调整单位。
const (
	UnitDay     = "day"
	UnitMonth   = "month"
	UnitQuarter = "quarter"
	UnitYear    = "year"
)

// addByUnit 在 base 上加 amount 个 unit(amount 可负,表示往前回退)。
// 非法 unit 回落按天。AddDate 自然处理月末/闰年(如 1月31日 +1月 → 3月初)。
func addByUnit(base time.Time, amount int, unit string) time.Time {
	switch unit {
	case UnitYear:
		return base.AddDate(amount, 0, 0)
	case UnitQuarter:
		return base.AddDate(0, amount*3, 0)
	case UnitMonth:
		return base.AddDate(0, amount, 0)
	default: // UnitDay
		return base.AddDate(0, 0, amount)
	}
}

// Extend 调整服务期 + 可选换套餐。
//
// amount 可正可负,配合 unit(day/month/quarter/year)增减服务期:
//   - amount>0(续期):从 max(now, 当前到期日) 起加,保证给已过期企业续期是从今天算起;
//   - amount<0(缩短):从"当前到期日"(NULL=永久视为 now)往前减;结果不早于创建日(兜底)。
//
// plan 非空时一并换套餐。要"设为永久"请用 SetPermanent。
func (s *Service) Extend(id int64, amount int, unit, plan string) error {
	if amount == 0 {
		return errors.New("amount must be non-zero")
	}
	// unit 白名单:空回落按天(addByUnit 默认),其余非法值显式拒绝,避免"传错单位静默按天"。
	if unit != "" && unit != UnitDay && unit != UnitMonth && unit != UnitQuarter && unit != UnitYear {
		return errors.New("invalid unit: " + unit)
	}
	var o Organization
	if err := s.db.First(&o, id).Error; err != nil {
		return err
	}
	now := time.Now()
	base := now
	if amount > 0 {
		// 续期:已过期/永久从今天起算,未过期在原到期日上累加。
		if o.ServiceExpiresAt != nil && o.ServiceExpiresAt.After(now) {
			base = *o.ServiceExpiresAt
		}
	} else {
		// 缩短:必须有明确到期日才能往前回退;永久(NULL)无可缩短的基准,
		// 否则会以 now 为基准算出过去日期、被创建日兜底成"刚创建即过期"导致自锁。
		if o.ServiceExpiresAt == nil {
			return errors.New("服务期为永久,无法缩短;如需设有限期请用正数延长(从今天起算)")
		}
		base = *o.ServiceExpiresAt
	}
	newExp := addByUnit(base, amount, unit)
	// 缩短兜底:不早于创建日(创建日之前的到期时间无意义)。
	if amount < 0 && !o.CreatedAt.IsZero() && newExp.Before(o.CreatedAt) {
		newExp = o.CreatedAt
	}

	updates := map[string]any{
		"service_expires_at": newExp,
		"updated_at":         now,
	}
	if o.ServiceStartedAt == nil {
		updates["service_started_at"] = now
	}
	if plan != "" {
		updates["service_plan"] = plan
	}
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(updates).Error
}

// SetPermanent 把企业服务期设为"永久"(service_expires_at = NULL,绕过 TenantGate 到期门禁)。
// 永久是特权,仅超管可调;代理端不暴露此能力。可选一并换套餐。
//
// 用 map 更新而非 struct,确保 nil 被显式写成 NULL(struct 更新会跳过零值)。
func (s *Service) SetPermanent(id int64, plan string) error {
	updates := map[string]any{
		"service_expires_at": nil,
		"updated_at":         time.Now(),
	}
	if plan != "" {
		updates["service_plan"] = plan
	}
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(updates).Error
}

// SetExpiresAt 直接把企业服务期设为指定的「绝对到期日」(便于用日期选择器一次设定,不必再按天/月相对加减)。
// expiresAt==nil 等价于设为永久(service_expires_at=NULL,但永久是超管特权,代理端不会传 nil)。
// 绝对日期不早于创建日(更早无意义,兜底抬到创建日);首次设定时补 service_started_at。可选一并换套餐。
// 与 Extend(相对加减)、SetPermanent(永久)互补,由 handler 按前端选择分流(优先级 expires_at > permanent > amount+unit)。
//
// 用 map 更新而非 struct,确保 nil 被显式写成 NULL(struct 更新会跳过零值)。
func (s *Service) SetExpiresAt(id int64, expiresAt *time.Time, plan string) error {
	now := time.Now()
	updates := map[string]any{"updated_at": now}
	if expiresAt == nil {
		updates["service_expires_at"] = nil // 永久
	} else {
		var o Organization
		if err := s.db.First(&o, id).Error; err != nil {
			return err
		}
		exp := *expiresAt
		// 兜底:绝对到期日不早于创建日(创建日之前的到期时间无意义,且会被 TenantGate 立即判过期自锁)。
		if !o.CreatedAt.IsZero() && exp.Before(o.CreatedAt) {
			exp = o.CreatedAt
		}
		updates["service_expires_at"] = exp
		if o.ServiceStartedAt == nil {
			updates["service_started_at"] = now
		}
	}
	if plan != "" {
		updates["service_plan"] = plan
	}
	return s.db.Model(&Organization{}).Where("id = ?", id).Updates(updates).Error
}
