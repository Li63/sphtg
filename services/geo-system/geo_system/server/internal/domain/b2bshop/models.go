package b2bshop

import (
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrInvalid     = errors.New("B2B 请求参数无效")
	ErrDisabled    = errors.New("B2B 店铺未开通")
	ErrPrice       = errors.New("客户售价不能低于代理进货价")
	ErrCredentials = errors.New("请检查黄页88渠道配置")
	ErrApproved    = errors.New("企业认证已通过，不能重复提交或修改")
	ErrPending     = errors.New("请求已提交，结果待核对，请勿重复提交")
	ErrActive      = errors.New("店铺已开通")
	ErrInactive    = errors.New("请先开通店铺")
	ErrMobile      = errors.New("请使用已注册的店铺手机号")
	ErrDuplicate   = errors.New("该文章已提交，请勿重复发布")
	ErrRejected    = errors.New("黄页88明确拒绝了请求")
	ErrRemote      = errors.New("黄页88响应异常")
)

const (
	ShopOpen    = "shop_open"
	NewsPublish = "news_publish"
)

type ProviderConfig struct {
	ID                  int64      `json:"-"`
	BaseURL             string     `json:"base_url"`
	ChannelID           string     `json:"channel_id"`
	Username            string     `json:"username"`
	HasPassword         bool       `gorm:"-" json:"has_password"`
	PasswordCipher      string     `json:"-"`
	TokenCache          string     `json:"-"`
	TokenExpiresAt      *time.Time `json:"-"`
	GlobalEnabled       int        `json:"global_enabled"`
	DirectPortalVisible int        `json:"direct_portal_visible"`
	CostOpenCents       int64      `json:"cost_open_cents"`
	CostNewsCents       int64      `json:"cost_news_cents"`
	AgentOpenCents      int64      `json:"agent_open_cents"`
	AgentNewsCents      int64      `json:"agent_news_cents"`
	DirectOpenCents     int64      `json:"direct_open_cents"`
	DirectNewsCents     int64      `json:"direct_news_cents"`
}

func (ProviderConfig) TableName() string { return "b2b_provider_configs" }

type AgentConfig struct {
	ID                      int64  `json:"-"`
	AgentTenantID           int64  `gorm:"uniqueIndex" json:"agent_tenant_id"`
	AgentName               string `gorm:"-" json:"agent_name"`
	PlatformAgentEnabled    int    `json:"platform_agent_enabled"`
	OverrideAgentOpenCents  *int64 `json:"override_agent_open_cents"`
	OverrideAgentNewsCents  *int64 `json:"override_agent_news_cents"`
	EffectiveAgentOpenCents int64  `gorm:"-" json:"effective_agent_open_cents"`
	EffectiveAgentNewsCents int64  `gorm:"-" json:"effective_agent_news_cents"`
	PortalVisible           int    `json:"portal_visible"`
	CustomerOpenCents       *int64 `json:"customer_open_cents"`
	CustomerNewsCents       *int64 `json:"customer_news_cents"`
}

func (AgentConfig) TableName() string { return "b2b_agent_configs" }

type AgentPrices struct {
	GlobalEnabled        int   `json:"global_enabled"`
	PlatformAgentEnabled int   `json:"platform_agent_enabled"`
	AgentOpenCents       int64 `json:"agent_open_cents"`
	AgentNewsCents       int64 `json:"agent_news_cents"`
	PortalVisible        int   `json:"portal_visible"`
	CustomerOpenCents    int64 `json:"customer_open_cents"`
	CustomerNewsCents    int64 `json:"customer_news_cents"`
}

type Shop struct {
	ID                   int64           `json:"id"`
	TenantID             int64           `gorm:"uniqueIndex" json:"tenant_id"`
	HyUID                int64           `gorm:"column:hy_uid" json:"hy_uid"`
	HyCompanyID          int64           `json:"hy_company_id"`
	UserMobile           string          `json:"user_mobile"`
	PasswordCipher       string          `json:"-"`
	Status               string          `json:"status"`
	CompanyName          string          `json:"company_name"`
	CategoryID           int64           `json:"category_id"`
	AreaID               int64           `json:"area_id"`
	CompanyPayloadJSON   json.RawMessage `gorm:"type:json" json:"company_payload_json"`
	PersonPayloadJSON    json.RawMessage `gorm:"type:json" json:"person_payload_json"`
	SEOTitle             string          `json:"seo_title"`
	SEOKeyword           string          `json:"seo_keyword"`
	SEODescription       string          `json:"seo_description"`
	LogoURL              string          `json:"logo_url"`
	BannerURL            string          `json:"banner_url"`
	PersonalCertStatus   string          `json:"personal_cert_status"`
	EnterpriseCertStatus string          `json:"enterprise_cert_status"`
	OpenOrderID          int64           `json:"open_order_id"`
	OpenedAt             *time.Time      `json:"opened_at"`
	CreatedAt            time.Time       `json:"created_at"`
	UpdatedAt            time.Time       `json:"updated_at"`
}

func (Shop) TableName() string { return "b2b_shops" }

type NewsFields struct {
	Subject  string `json:"subject"`
	Surface  string `json:"surface"`
	Tags     string `json:"tags"`
	Content  string `json:"content"`
	Markdown *int   `gorm:"-" json:"markdown,omitempty"`
}
type NewsArticle struct {
	ID              int64  `json:"id"`
	TenantID        int64  `json:"tenant_id"`
	ShopID          int64  `json:"shop_id"`
	SourceArticleID int64  `json:"source_article_id"`
	PublishDigest   string `json:"-"`
	HyNewsID        int64  `json:"hy_news_id"`
	NewsFields      `gorm:"embedded"`
	Status          string     `json:"status"`
	ErrorMsg        string     `json:"error_msg"`
	OrderID         int64      `json:"order_id"`
	PublishedAt     *time.Time `json:"published_at"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

func (NewsArticle) TableName() string { return "b2b_news_articles" }

type Order struct {
	ID                 int64     `json:"id"`
	IdemKey            string    `gorm:"uniqueIndex" json:"idem_key"`
	TenantID           int64     `json:"tenant_id"`
	AgentTenantID      int64     `json:"agent_tenant_id"`
	BizType            string    `json:"biz_type"`
	RefID              int64     `json:"ref_id"`
	GrossCents         int64     `json:"gross_cents"`
	PlatformCostCents  int64     `json:"platform_cost_cents"`
	SuperProfitCents   int64     `json:"super_profit_cents"`
	AgentProfitCents   int64     `json:"agent_profit_cents"`
	AgentRecoveryCents int64     `json:"agent_recovery_cents,omitempty"`
	Status             string    `json:"status"`
	ErrorMsg           string    `json:"error_msg"`
	OperatorID         int64     `json:"operator_id"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

func (Order) TableName() string { return "b2b_orders" }

type DictCache struct {
	ID          int64
	CacheKey    string          `gorm:"uniqueIndex"`
	PayloadJSON json.RawMessage `gorm:"type:json"`
	UpdatedAt   time.Time
}

func (DictCache) TableName() string { return "b2b_dict_cache" }
