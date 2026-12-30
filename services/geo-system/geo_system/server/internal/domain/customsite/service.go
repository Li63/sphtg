// Package customsite 是「铺矩阵 · 自定义站点」发布通道:客户把文章发布到自己拥有的网站。
//
// 设计稿 docs/custom-site-publish-design.md(2026-07-11 已拍板):
//   - P1 两种接入:wordpress(WP REST + 应用密码,客户零开发)/ webhook(我方定协议
//     HMAC-SHA256 签名 HTTP 推送,客户站点写接收端);
//   - 发布 = HTTP 直发,不进浏览器队列:Dispatch 建 publish_records(platform_code='customsite',
//     account_id 借位存站点配置 id,免审 auto_approved 不计费),独立对账循环认领执行;
//   - 失败退避重试 3 次(1min/10min/1h),排程持久化在 record.Extra,进程重启不丢;
//   - 凭据 AES-256-GCM(AAD=custom-site)加密存储,绝不下发前端;
//   - 出站 SSRF 硬防护:仅 http/https,拨号前逐 IP 拒内网/环回/链路本地段(见 ssrf.go)。
//
// 开关三级(仿 selfmedia,迁移 0169):超管控代理 custom_site_agent_enabled → 代理控企业
// custom_site_enabled(写入时坍缩);运行时 EnsureEnabled 单查企业列。
package customsite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"github.com/yuanxujie/geo-system/internal/pkg/seqno"
)

// PlatformCode 自定义站点在 publish_records 里的平台码(与 selfmedia AllCodes()、meiti 互斥,
// 各域对账循环按各自平台码认领,共用表零冲突)。
const PlatformCode = "customsite"

// cipherAAD 域分隔:自定义站点凭据密文只能被同 AAD 的解密器解开。
const cipherAAD = "custom-site"

// 接入类型。pbootcms/eyoucms = 我方官方 PHP 接入插件(客户上传到站点根目录),
// 传输层复用 webhook 的 HMAC-SHA256 签名协议(wh_url=插件地址、wh_secret=通信密钥),
// 差异仅在:密钥由我方生成注入插件、ping 会带回栏目列表、发文必须带默认栏目(cms_category_id)。
const (
	TypeCluster   = "city_cluster"
	TypeWordPress = "wordpress"
	TypeWebhook   = "webhook"
	TypePbootCMS  = "pbootcms"
	TypeEyouCMS   = "eyoucms"
)

// IsCMSPlugin 该接入类型是否走「我方官方 PHP 插件」形态(协议同 webhook,语义像 WP)。
func IsCMSPlugin(siteType string) bool {
	return siteType == TypePbootCMS || siteType == TypeEyouCMS
}

// 通用错误。
var (
	ErrFeatureDisabled = errors.New("企业未开通自定义站点发布")
	ErrNotFound        = errors.New("站点不存在或无权访问")
)

// SiteConfig 一行 = 企业配置的一个自有网站(custom_site_configs 表,迁移 0169)。
// 两个 *_cipher 字段绝不外发(json:"-"),前端改凭据传明文、留空 = 不改。
type SiteConfig struct {
	platformCategory *PlatformCategory
	ID               int64  `gorm:"primaryKey" json:"id"`
	SeqNo            int64  `gorm:"column:seq_no;not null;default:0" json:"seq_no"`
	TenantID         int64  `gorm:"not null" json:"tenant_id"`
	Name             string `gorm:"size:120;not null" json:"name"`
	HomeURL          string `gorm:"column:home_url;size:255;not null;default:''" json:"home_url"`
	SiteType         string `gorm:"column:site_type;size:20;not null" json:"site_type"`
	PublishStatus    string `gorm:"column:publish_status;size:10;not null;default:'publish'" json:"publish_status"`
	ImageMode        string `gorm:"column:image_mode;size:10;not null;default:'upload'" json:"image_mode"`
	DailyLimit       int    `gorm:"column:daily_limit;not null;default:0" json:"daily_limit"`
	Enabled          int8   `gorm:"not null;default:1" json:"enabled"`

	WPBaseURL           string `gorm:"column:wp_base_url;size:255;not null;default:''" json:"wp_base_url"`
	WPUsername          string `gorm:"column:wp_username;size:120;not null;default:''" json:"wp_username"`
	WPAppPasswordCipher string `gorm:"column:wp_app_password_cipher" json:"-"` // 绝不外发
	WPCategoryID        int64  `gorm:"column:wp_category_id;not null;default:0" json:"wp_category_id"`
	WPTags              string `gorm:"column:wp_tags;size:255;not null;default:''" json:"wp_tags"`

	ClusterEnvironment string          `json:"cluster_environment"`
	ClusterSites       json.RawMessage `gorm:"type:json" json:"cluster_sites"`
	WHURL              string          `gorm:"column:wh_url;size:500;not null;default:''" json:"wh_url"`
	WHSecretCipher     string          `gorm:"column:wh_secret_cipher" json:"-"` // 绝不外发
	WHFormat           string          `gorm:"column:wh_format;size:10;not null;default:'html'" json:"wh_format"`
	WHHeaders          json.RawMessage `gorm:"column:wh_headers;type:json" json:"wh_headers,omitempty"`
	WHTimeoutSec       int             `gorm:"column:wh_timeout_sec;not null;default:15" json:"wh_timeout_sec"`

	// pbootcms/eyoucms 专属(迁移 0171):默认栏目。id 统一存字符串(Pboot 栏目是 scode 编码,
	// Eyou 是数字 typeid);name 冗余存展示名(测试连接拉回栏目列表后由前端选定带回)。
	// 插件地址/通信密钥复用上面的 wh_url / wh_secret_cipher(传输协议同 webhook)。
	CMSCategoryID   string `gorm:"column:cms_category_id;size:64;not null;default:''" json:"cms_category_id"`
	CMSCategoryName string `gorm:"column:cms_category_name;size:120;not null;default:''" json:"cms_category_name"`

	LastTestAt    *time.Time `gorm:"column:last_test_at" json:"last_test_at,omitempty"`
	LastTestOK    int8       `gorm:"column:last_test_ok;not null;default:0" json:"last_test_ok"`
	LastTestError string     `gorm:"column:last_test_error;size:500;not null;default:''" json:"last_test_error"`

	CreatedBy int64          `gorm:"not null;default:0" json:"created_by"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`

	// HasCredential 派生:凭据是否已配置(前端据此显示「已配置,留空不改」占位)。
	HasCredential bool `gorm:"-" json:"has_credential"`
}

// TableName 指定表名。
func (SiteConfig) TableName() string { return "custom_site_configs" }

// BeforeCreate 分配每租户展示序号(并发安全,见 pkg/seqno;0090 惯例:新表必配)。
func (c *SiteConfig) BeforeCreate(tx *gorm.DB) error {
	return seqno.Assign(tx, &c.SeqNo, c.TenantID, seqno.EntityCustomSites)
}

// AfterFind 计算凭据已配置信号(密文本体绝不外发)。
func (c *SiteConfig) AfterFind(*gorm.DB) error {
	switch c.SiteType {
	case TypeWordPress:
		c.HasCredential = c.WPAppPasswordCipher != ""
	case TypeCluster, TypeWebhook, TypePbootCMS, TypeEyouCMS:
		c.HasCredential = c.WHSecretCipher != ""
	}
	return nil
}

// ChannelConfig 发布入口(手动/批量/自动任务)声明的自定义站点渠道,形态对齐 selfmedia.ChannelConfig。
type ChannelConfig struct {
	Enabled bool    `json:"enabled"`
	SiteIDs []int64 `json:"site_ids"`
}

// Active 渠道是否实际启用。
func (c *ChannelConfig) Active() bool {
	return c != nil && c.Enabled && len(c.SiteIDs) > 0
}

// Service 自定义站点域服务。
type Service struct {
	db       *gorm.DB
	cipher   *crypto.Cipher
	tenants  *tenant.Service
	articles *article.Service
	// uploadsDir 本地图床磁盘根(/uploads 静态映射对应目录,ResolveLocalPath 反解用);
	// siteBase 对外可达的站点根(cfg.Site.URL,如 https://geo.example.com,link 模式图片绝对化用;
	// 空 = 本地开发未配,link 模式图片保持相对路径,对方站可能显示不出,upload 模式不受影响)。
	uploadsDir string
	siteBase   string
	log        *zap.Logger

	platform     *PlatformOptions
	clusterHosts []string
	clusterAI    clusterGenerator
	rootCtx      context.Context
	cancel       context.CancelFunc
}

// NewService 构造。siteBase 传 cfg.Site.URL(可空)。
func NewService(db *gorm.DB, cipher *crypto.Cipher, tenants *tenant.Service, articles *article.Service,
	uploadsDir, siteBase string, log *zap.Logger) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{
		db: db, cipher: cipher, tenants: tenants, articles: articles,
		uploadsDir: uploadsDir, siteBase: strings.TrimRight(strings.TrimSpace(siteBase), "/"),
		log: log, rootCtx: ctx, cancel: cancel,
	}
}

// EnsureEnabled 服务层门禁:企业未开通自定义站点 → ErrFeatureDisabled。
// handler 已按 /me 的 custom_site_enabled 前置,服务层兜底防绕过。
func (s *Service) EnsureEnabled(tenantID int64) error {
	o, err := s.tenants.Get(tenantID)
	if err != nil {
		return err
	}
	if o.CustomSiteEnabled != 1 {
		return ErrFeatureDisabled
	}
	return nil
}

// ─────────────────────────────── 配置 CRUD ───────────────────────────────

// SaveInput 建/改站点入参。凭据传明文,服务端加密落库;改站点时留空 = 不改凭据。
type SaveInput struct {
	ID            int64
	TenantID      int64
	UserID        int64
	Name          string
	HomeURL       string
	SiteType      string
	PublishStatus string
	ImageMode     string
	DailyLimit    int
	Enabled       *int8

	WPBaseURL     string
	WPUsername    string
	WPAppPassword string // 明文;空=不改
	WPCategoryID  int64
	WPTags        string

	ClusterEnvironment string
	ClusterSites       []string
	WHURL              string
	WHSecret           string // 明文;空=不改
	WHFormat           string
	WHHeaders          json.RawMessage
	WHTimeoutSec       int

	CMSCategoryID   string
	CMSCategoryName string
}

// validateSaveInput 逐接入类型校验参数与 URL(SSRF 第一道:落库前就拒绝非法目标)。
func (s *Service) validateSaveInput(in *SaveInput, isCreate bool) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return errors.New("站点名称必填")
	}
	if in.SiteType != TypeWordPress && in.SiteType != TypeWebhook && in.SiteType != TypeCluster && !IsCMSPlugin(in.SiteType) {
		return errors.New("不支持的站点类型")
	}
	if in.PublishStatus != "publish" && in.PublishStatus != "draft" {
		return errors.New("发布状态必须为 publish(直接发布)或 draft(存草稿)")
	}
	if in.ImageMode != "upload" && in.ImageMode != "link" {
		return errors.New("图片处理必须为 upload(传对方站)或 link(保留外链)")
	}
	if in.DailyLimit < 0 {
		return errors.New("每日上限不能为负")
	}
	in.HomeURL = strings.TrimSpace(in.HomeURL)
	if in.HomeURL != "" {
		if err := ValidateOutboundURL(in.HomeURL); err != nil {
			return fmt.Errorf("站点首页 %w", err)
		}
	}
	switch in.SiteType {
	case TypeCluster:
		return s.validateCluster(in, isCreate)
	case TypeWordPress:
		in.WPBaseURL = strings.TrimRight(strings.TrimSpace(in.WPBaseURL), "/")
		if in.WPBaseURL == "" || strings.TrimSpace(in.WPUsername) == "" {
			return errors.New("WordPress 站点地址与用户名必填")
		}
		if err := ValidateOutboundURL(in.WPBaseURL); err != nil {
			return fmt.Errorf("WordPress 站点地址 %w", err)
		}
		// WordPress 用 Basic Auth(用户名+应用密码)认证:http 下凭据明文过网,中间人可直接截获
		// 并拿到站点发文权限。保存时强制 https;内网/调试确需 http 的,运维显式设
		// GEO_ALLOW_HTTP_WORDPRESS=1 放行(存量 http 站点编辑时也会被要求升级)。
		if strings.HasPrefix(strings.ToLower(in.WPBaseURL), "http://") &&
			!strings.EqualFold(os.Getenv("GEO_ALLOW_HTTP_WORDPRESS"), "1") {
			return errors.New("WordPress 站点地址必须使用 https(应用密码经 Basic Auth 明文传输,http 会泄露凭据)")
		}
		if isCreate && strings.TrimSpace(in.WPAppPassword) == "" {
			return errors.New("新建 WordPress 站点须提供应用密码(WP 后台「用户→应用密码」生成)")
		}
	case TypeWebhook:
		in.WHURL = strings.TrimSpace(in.WHURL)
		if in.WHURL == "" {
			return errors.New("Webhook 接收地址必填")
		}
		if err := ValidateOutboundURL(in.WHURL); err != nil {
			return fmt.Errorf("接收地址 %w", err)
		}
		if isCreate && strings.TrimSpace(in.WHSecret) == "" {
			return errors.New("新建 Webhook 站点须提供签名密钥")
		}
		if in.WHFormat != "" && in.WHFormat != "html" && in.WHFormat != "markdown" {
			return errors.New("内容格式必须为 html 或 markdown")
		}
		if in.WHFormat == "" {
			in.WHFormat = "html"
		}
		if in.WHTimeoutSec <= 0 {
			in.WHTimeoutSec = 15
		}
		if in.WHTimeoutSec > 60 {
			in.WHTimeoutSec = 60
		}
		if len(in.WHHeaders) > 0 {
			var hdr map[string]string
			if err := json.Unmarshal(in.WHHeaders, &hdr); err != nil {
				return errors.New("自定义请求头必须为 {名称: 值} 形式")
			}
		}
		// 部分通用 webhook 也会在 ping 响应中提供栏目。与 CMS 插件一样
		// 保留用户选定的栏目,供后续推送的 category 字段使用。
		in.CMSCategoryID = strings.TrimSpace(in.CMSCategoryID)
		in.CMSCategoryName = strings.TrimSpace(in.CMSCategoryName)
	case TypePbootCMS, TypeEyouCMS:
		in.WHURL = strings.TrimSpace(in.WHURL)
		if in.WHURL == "" {
			return errors.New("接入插件地址必填(下载插件上传到网站根目录后,地址形如 https://你的域名/geo-connector.php)")
		}
		if err := ValidateOutboundURL(in.WHURL); err != nil {
			return fmt.Errorf("插件地址 %w", err)
		}
		if isCreate && strings.TrimSpace(in.WHSecret) == "" {
			return errors.New("新建站点须提供通信密钥(可点「随机生成」,下载的插件会自动内置同一密钥)")
		}
		// 传输细节不暴露给客户:格式恒 HTML、无自定义请求头;超时恒 [30,60](base64 传图较大;
		// 前端 CMS 表单不暴露超时字段,表单默认值 15 会原样传上来,故下限按 30 抬而非只补零值)。
		in.WHFormat = "html"
		in.WHHeaders = nil
		if in.WHTimeoutSec < 30 {
			in.WHTimeoutSec = 30
		}
		if in.WHTimeoutSec > 60 {
			in.WHTimeoutSec = 60
		}
		in.CMSCategoryID = strings.TrimSpace(in.CMSCategoryID)
		in.CMSCategoryName = strings.TrimSpace(in.CMSCategoryName)
		if in.CMSCategoryID == "" {
			in.CMSCategoryName = "" // 栏目清空时展示名一并清,防残留误导
		}
	}
	return nil
}

// Save 新建/更新站点配置。新建时检查企业站点数上限(custom_site_limit,0=不限)。
func (s *Service) Save(in SaveInput) (*SiteConfig, error) {
	if in.TenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	if err := s.validateSaveInput(&in, in.ID == 0); err != nil {
		return nil, err
	}

	if in.ID == 0 {
		// 站点数上限(默认 10,超管/代理可调;0=不限)。软限流:极端并发下可能轻微超额,可接受。
		o, err := s.tenants.Get(in.TenantID)
		if err != nil {
			return nil, err
		}
		if o.CustomSiteLimit > 0 {
			var n int64
			if err := s.db.Model(&SiteConfig{}).Where("tenant_id = ?", in.TenantID).Count(&n).Error; err != nil {
				return nil, err
			}
			if n >= int64(o.CustomSiteLimit) {
				return nil, fmt.Errorf("站点数已达上限(%d 个),如需增加请联系服务方调整", o.CustomSiteLimit)
			}
		}
		c := &SiteConfig{
			TenantID: in.TenantID, Name: in.Name, HomeURL: in.HomeURL, SiteType: in.SiteType,
			PublishStatus: in.PublishStatus, ImageMode: in.ImageMode, DailyLimit: in.DailyLimit, Enabled: 1,
			WPBaseURL: in.WPBaseURL, WPUsername: strings.TrimSpace(in.WPUsername),
			WPCategoryID: in.WPCategoryID, WPTags: strings.TrimSpace(in.WPTags),
			WHURL: in.WHURL, WHFormat: in.WHFormat, WHHeaders: in.WHHeaders, WHTimeoutSec: in.WHTimeoutSec,
			CMSCategoryID: in.CMSCategoryID, CMSCategoryName: in.CMSCategoryName,
			CreatedBy: in.UserID,
		}
		if in.SiteType == TypeCluster {
			c.ClusterEnvironment = in.ClusterEnvironment
			c.ClusterSites, _ = json.Marshal(in.ClusterSites)
		}
		if err := s.encryptCredentials(c, in.WPAppPassword, in.WHSecret); err != nil {
			return nil, err
		}
		if err := s.db.Create(c).Error; err != nil {
			return nil, err
		}
		return c, nil
	}

	c, err := s.Get(in.TenantID, in.ID)
	if err != nil {
		return nil, err
	}
	// 接入类型不允许改(wordpress↔webhook 凭据/语义完全不同,改类型请删了重建,防脏字段残留)。
	if c.SiteType != in.SiteType {
		return nil, errors.New("接入类型不可修改,如需更换请删除后重建")
	}
	if in.SiteType == TypeCluster {
		if in.WHURL != c.WHURL || in.ClusterEnvironment != c.ClusterEnvironment {
			return nil, errors.New("站群地址及环境不可变更，请新建连接")
		}
		c.ClusterSites, _ = json.Marshal(in.ClusterSites)
	}
	c.Name, c.HomeURL = in.Name, in.HomeURL
	c.PublishStatus, c.ImageMode, c.DailyLimit = in.PublishStatus, in.ImageMode, in.DailyLimit
	c.WPBaseURL, c.WPUsername = in.WPBaseURL, strings.TrimSpace(in.WPUsername)
	c.WPCategoryID, c.WPTags = in.WPCategoryID, strings.TrimSpace(in.WPTags)
	c.WHURL, c.WHFormat, c.WHTimeoutSec = in.WHURL, in.WHFormat, in.WHTimeoutSec
	c.CMSCategoryID, c.CMSCategoryName = in.CMSCategoryID, in.CMSCategoryName
	if len(in.WHHeaders) > 0 || in.SiteType == TypeWebhook {
		c.WHHeaders = in.WHHeaders
	}
	if in.Enabled != nil {
		if *in.Enabled != 0 {
			c.Enabled = 1
		} else {
			c.Enabled = 0
		}
	}
	if err := s.encryptCredentials(c, in.WPAppPassword, in.WHSecret); err != nil {
		return nil, err
	}
	if err := s.db.Save(c).Error; err != nil {
		return nil, err
	}
	return c, nil
}

// encryptCredentials 明文凭据非空时加密写入(留空 = 保留旧密文不改)。
func (s *Service) encryptCredentials(c *SiteConfig, wpAppPassword, whSecret string) error {
	if p := strings.TrimSpace(wpAppPassword); p != "" {
		ct, err := s.cipher.EncryptWithAAD([]byte(p), []byte(cipherAAD))
		if err != nil {
			return err
		}
		c.WPAppPasswordCipher = ct
	}
	if sec := strings.TrimSpace(whSecret); sec != "" {
		ct, err := s.cipher.EncryptWithAAD([]byte(sec), []byte(cipherAAD))
		if err != nil {
			return err
		}
		c.WHSecretCipher = ct
	}
	return nil
}

// List 列出企业全部站点(含停用;前端按 enabled 区分)。
func (s *Service) List(tenantID int64) ([]SiteConfig, error) {
	var rows []SiteConfig
	err := s.db.Where("tenant_id = ?", tenantID).Order("id DESC").Find(&rows).Error
	return rows, err
}

// Get 单查(强 tenant 隔离)。
func (s *Service) Get(tenantID, id int64) (*SiteConfig, error) {
	var c SiteConfig
	err := s.db.Where("id = ? AND tenant_id = ?", id, tenantID).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// Delete 软删站点(发布记录保留可读,account_id 借位关联不受影响)。
func (s *Service) Delete(tenantID, id int64) error {
	res := s.db.Where("tenant_id = ?", tenantID).Delete(&SiteConfig{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// SetEnabled 启停站点。
func (s *Service) SetEnabled(tenantID, id int64, enabled int8) error {
	if enabled != 0 {
		enabled = 1
	}
	res := s.db.Model(&SiteConfig{}).Where("id = ? AND tenant_id = ?", id, tenantID).Updates(map[string]any{
		"enabled":    enabled,
		"updated_at": time.Now(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// markTestResult 「测试连接」结果留痕(前端回显最近一次测试状态)。
func (s *Service) markTestResult(id int64, ok bool, errMsg string) {
	now := time.Now()
	okBit := int8(0)
	if ok {
		okBit = 1
	}
	_ = s.db.Model(&SiteConfig{}).Where("id = ?", id).Updates(map[string]any{
		"last_test_at":    now,
		"last_test_ok":    okBit,
		"last_test_error": truncate(errMsg, 480),
		"updated_at":      now,
	}).Error
}

// ─────────────────────────────── 派发 ───────────────────────────────

// DispatchInput 发文请求:一篇文章 → 一组站点。
type DispatchInput struct {
	TenantID  int64
	UserID    int64
	ArticleID int64
	SiteIDs   []int64
}

// BatchDispatchInput 批量发文请求:一组文章 → 一组站点。
type BatchDispatchInput struct {
	TenantID   int64
	UserID     int64
	ArticleIDs []int64
	SiteIDs    []int64
}

// DispatchSkip 某篇文章或某个文章-站点组合被跳过的原因。
type DispatchSkip struct {
	SiteID       int64    `json:"site_id"`
	SiteName     string   `json:"site_name"`
	Reasons      []string `json:"reasons"`
	ArticleID    int64    `json:"article_id,omitempty"`
	ArticleTitle string   `json:"article_title,omitempty"`
}

// DispatchResult 派发结果。
type DispatchResult struct {
	Created []publish.Record `json:"created"`
	Skipped []DispatchSkip   `json:"skipped"`
}

// Dispatch 选文发布到一组自定义站点:逐站点校验,通过的建一条 pending 发布记录
// (免审 auto_approved、不计费),交对账循环异步 HTTP 直发;不通过的归入 skipped 并附原因。
func (s *Service) Dispatch(in DispatchInput) (*DispatchResult, error) {
	if err := s.ensureDispatchAllowed(in.TenantID); err != nil {
		return nil, err
	}
	if err := validateTargets(in.SiteIDs); err != nil {
		return nil, err
	}
	if in.ArticleID <= 0 || len(in.SiteIDs) == 0 {
		return nil, errors.New("article_id 与 site_ids 必填")
	}
	art, err := s.articles.Get(in.TenantID, in.ArticleID)
	if err != nil {
		return nil, fmt.Errorf("文章不存在或无权访问: %w", err)
	}
	if strings.TrimSpace(art.Title) == "" {
		return nil, errors.New("文章标题为空,无法发布")
	}
	return s.dispatchArticle(in.TenantID, in.UserID, art, in.SiteIDs), nil
}

// BatchDispatch 批量选文发布到一组自定义站点。文章级失败记入 skipped,
// 同批其他文章继续;合法文章完全复用 Dispatch 的逐站点派发路径。
func (s *Service) BatchDispatch(in BatchDispatchInput) (*DispatchResult, error) {
	if err := s.ensureDispatchAllowed(in.TenantID); err != nil {
		return nil, err
	}
	if err := validateTargets(in.SiteIDs); err != nil {
		return nil, err
	}
	articleIDs := dedupIDs(in.ArticleIDs)
	if len(articleIDs) == 0 {
		return nil, errors.New("article_ids 必填")
	}
	if len(articleIDs) > 50 {
		return nil, errors.New("每次最多派发 50 篇文章")
	}
	if len(in.SiteIDs) == 0 {
		return nil, errors.New("site_ids 必填")
	}

	res := &DispatchResult{Created: []publish.Record{}, Skipped: []DispatchSkip{}}
	for _, articleID := range articleIDs {
		art, err := s.articles.Get(in.TenantID, articleID)
		if err != nil {
			res.Skipped = append(res.Skipped, DispatchSkip{
				ArticleID: articleID,
				Reasons:   []string{"文章不存在或无权访问"},
			})
			continue
		}
		articleTitle := strings.TrimSpace(art.Title)
		if articleTitle == "" {
			res.Skipped = append(res.Skipped, DispatchSkip{
				ArticleID: articleID,
				Reasons:   []string{"文章标题为空,无法发布"},
			})
			continue
		}

		one := s.dispatchArticle(in.TenantID, in.UserID, art, in.SiteIDs)
		res.Created = append(res.Created, one.Created...)
		for _, skipped := range one.Skipped {
			skipped.ArticleID = articleID
			skipped.ArticleTitle = articleTitle
			res.Skipped = append(res.Skipped, skipped)
		}
	}
	return res, nil
}

// ensureDispatchAllowed 派发公共门禁:功能开关 + 企业认证。
func (s *Service) ensureDispatchAllowed(tenantID int64) error {
	if err := s.EnsureEnabled(tenantID); err != nil {
		return err
	}
	// 认证域门禁(与媒体广场/自媒体同口径):未认证企业不可对外发布。
	return s.tenants.EnsureCertVerified(tenantID)
}

// dispatchArticle 对已通过文章校验的单篇文章执行逐站点派发。
func (s *Service) dispatchArticle(tenantID, userID int64, art *article.Article, siteIDs []int64) *DispatchResult {
	articleID := art.ID

	// Created/Skipped 必须初始化为空切片:nil 切片 JSON 序列化成 null,前端 .length 会 TypeError。
	res := &DispatchResult{Created: []publish.Record{}, Skipped: []DispatchSkip{}}
	for _, siteID := range dedupIDs(siteIDs) {
		site, err := s.dispatchSite(tenantID, siteID, true)
		if err != nil {
			res.Skipped = append(res.Skipped, DispatchSkip{SiteID: siteID, Reasons: []string{"站点不存在或无权访问"}})
			continue
		}
		if site.Enabled != 1 {
			res.Skipped = append(res.Skipped, DispatchSkip{SiteID: siteID, SiteName: site.Name, Reasons: []string{"站点已停用"}})
			continue
		}
		if site.SiteType == TypeCluster && !clusterEligible(art) {
			res.Skipped = append(res.Skipped, DispatchSkip{SiteID: siteID, SiteName: site.Name, Reasons: []string{"站群仅接收已批准或已发布且无需确认的稿件"}})
			continue
		}
		// CMS 插件类站点必须先选定默认栏目(文章在对方站无栏目可挂),提前拦截给确切指引。
		if IsCMSPlugin(site.SiteType) && strings.TrimSpace(site.CMSCategoryID) == "" {
			res.Skipped = append(res.Skipped, DispatchSkip{SiteID: siteID, SiteName: site.Name,
				Reasons: []string{"未选择默认栏目:请到「自定义站点」先「测试连接」拉取栏目,再编辑站点选定"}})
			continue
		}
		// 幂等硬上限:同一 (租户, 文章, 站点) 最多一条发布记录,含 failed(与 selfmedia 同口径:
		// failed 重发语义由 RetryRecord 承担,不在 Dispatch 放开,防自动流每轮堆重复记录)。
		var existing publish.Record
		dupErr := s.db.Select("id, status").
			Where("tenant_id = ? AND article_id = ? AND account_id = ? AND platform_code = ?",
				tenantID, articleID, siteID, PlatformCode).
			Order("id DESC").First(&existing).Error
		if dupErr == nil {
			reason := "该文章在此站点已有发布记录"
			switch existing.Status {
			case publish.StatusSuccess:
				reason = "该文章已发布到此站点"
			case publish.StatusPending, publish.StatusRunning:
				reason = "该文章在此站点已有进行中的发布"
			case publish.StatusFailed:
				reason = "该文章在此站点已有失败记录,如需重发请到发布记录里点「重试」"
			}
			res.Skipped = append(res.Skipped, DispatchSkip{SiteID: siteID, SiteName: site.Name, Reasons: []string{reason}})
			continue
		}
		if !errors.Is(dupErr, gorm.ErrRecordNotFound) {
			res.Skipped = append(res.Skipped, DispatchSkip{SiteID: siteID, SiteName: site.Name, Reasons: []string{"去重检查失败,请稍后重试"}})
			continue
		}
		// 每日上限(站点级,0=不限;北京时区当天;软限流)。
		if site.DailyLimit > 0 {
			todayN, cerr := s.countTodayForSite(siteID)
			if cerr != nil {
				res.Skipped = append(res.Skipped, DispatchSkip{SiteID: siteID, SiteName: site.Name, Reasons: []string{"每日上限检查失败,请稍后重试"}})
				continue
			}
			if todayN >= int64(site.DailyLimit) {
				res.Skipped = append(res.Skipped, DispatchSkip{SiteID: siteID, SiteName: site.Name,
					Reasons: []string{fmt.Sprintf("该站点今日发布已达上限(%d 篇),明日自动恢复;如需提高请到「自定义站点」调整", site.DailyLimit)}})
				continue
			}
		}

		extra, _ := json.Marshal(recordExtra{
			Kind:     "customsite",
			SiteName: site.Name,
			SiteType: site.SiteType,
		})
		rec := &publish.Record{
			TenantID:     tenantID,
			ArticleID:    articleID,
			PlatformCode: PlatformCode,
			AccountID:    siteID, // 借位:自定义站点无「账号」,存站点配置 id(见设计稿 §7)
			Mode:         publish.ModeManual,
			Status:       publish.StatusPending,
			ReviewStatus: publish.ReviewAutoApproved, // 发客户自己的站,免审
			Extra:        extra,
			CreatedBy:    userID,
		}
		if err := s.createDispatch(rec, site); err != nil {
			// 活跃槽唯一键(迁移0179)兜住并发派发 TOCTOU:同 (租户,文章,customsite,站点) 已有
			// 进行中/成功记录 → 按去重跳过,不再双建重复发布任务。
			if strings.Contains(err.Error(), "Duplicate entry") {
				res.Skipped = append(res.Skipped, DispatchSkip{SiteID: siteID, SiteName: site.Name, Reasons: []string{"该站点已有此文章的进行中/成功发布记录(并发去重)"}})
				continue
			}
			res.Skipped = append(res.Skipped, DispatchSkip{SiteID: siteID, SiteName: site.Name, Reasons: []string{"创建发布记录失败"}})
			continue
		}
		res.Created = append(res.Created, *rec)
	}
	return res
}

// countTodayForSite 该站点当天(北京)排队/发布中/已发布条数。
func (s *Service) countTodayForSite(siteID int64) (int64, error) {
	var n int64
	err := s.db.Model(&publish.Record{}).
		Where("account_id = ? AND platform_code = ? AND status IN ? AND created_at >= ?",
			siteID, PlatformCode, []string{publish.StatusPending, publish.StatusRunning, publish.StatusSuccess},
			startOfTodayBeijing()).
		Count(&n).Error
	return n, err
}

// startOfTodayBeijing 北京时区今日零点(与 selfmedia 每日上限同口径;服务器时区无关)。
func startOfTodayBeijing() time.Time {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Now().In(loc)
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
}

// ─────────────────────────────── 记录 ───────────────────────────────

// ListRecordsOpts 记录列表过滤。
type ListRecordsOpts struct {
	TenantID  int64
	SiteID    int64
	Status    string
	ArticleID int64
	Page      int
	PageSize  int
}

// ListRecords 列出企业的自定义站点发布记录(独立于 selfmedia 列表:那边按 AllCodes() 过滤,
// 刻意不含本平台码,与 meiti 各查各的同一先例)。
func (s *Service) ListRecords(opts ListRecordsOpts) ([]RecordWithTitle, int64, error) {
	q := s.db.Model(&publish.Record{}).
		Where("tenant_id = ? AND platform_code = ?", opts.TenantID, PlatformCode)
	if opts.SiteID > 0 {
		q = q.Where("account_id = ?", opts.SiteID)
	}
	if opts.Status != "" {
		q = q.Where("status = ?", opts.Status)
	}
	if opts.ArticleID > 0 {
		q = q.Where("article_id = ?", opts.ArticleID)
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
	var rows []RecordWithTitle
	err := q.Select("publish_records.*, COALESCE((SELECT a.title FROM articles a WHERE a.id=publish_records.article_id AND a.tenant_id=publish_records.tenant_id AND a.deleted_at IS NULL AND a.generation_status <> 'needs_review'), '') AS article_title").
		Order("id DESC").Offset((opts.Page - 1) * opts.PageSize).Limit(opts.PageSize).Find(&rows).Error
	return rows, total, err
}

// RetryRecord 把一条 failed 记录重置为 pending(重试计数清零),交对账循环重发。
func (s *Service) RetryRecord(tenantID, id int64) error {
	var rec publish.Record
	err := s.db.Select("id, extra").
		Where("id = ? AND tenant_id = ? AND platform_code = ? AND status = ?", id, tenantID, PlatformCode, publish.StatusFailed).
		First(&rec).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	var ex recordExtra
	_ = json.Unmarshal(rec.Extra, &ex)
	ex.Attempts, ex.NextRetryAt, ex.LastError = 0, "", ""
	extra, _ := json.Marshal(ex)
	return s.db.Model(&publish.Record{}).Where("id = ? AND status = ?", id, publish.StatusFailed).Updates(map[string]any{
		"status":        publish.StatusPending,
		"error_code":    "",
		"error_message": "",
		"extra":         extra,
		"updated_at":    time.Now(),
	}).Error
}

// ─────────────────────────────── 小工具 ───────────────────────────────

// recordExtra 本域写入 publish_records.extra 的结构(kind=customsite;与 selfmedia/meiti
// 的 extra 结构按 platform_code 天然隔离,零冲突)。退避重试排程持久化在此,进程重启不丢。
type recordExtra struct {
	Cluster     *clusterReceipt `json:"cluster,omitempty"`
	Kind        string          `json:"kind"`
	SiteName    string          `json:"site_name"`
	SiteType    string          `json:"site_type"`
	Attempts    int             `json:"attempts,omitempty"`
	NextRetryAt string          `json:"next_retry_at,omitempty"` // RFC3339;pending 且未到点=等待退避重试
	LastError   string          `json:"last_error,omitempty"`
}

func dedupIDs(ids []int64) []int64 {
	seen := make(map[int64]bool, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// hostOf 提取 URL host(测试连接错误提示用)。
func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return u.Host
}
