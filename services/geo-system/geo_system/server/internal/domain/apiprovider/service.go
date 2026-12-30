// Package apiprovider 管理 LLM / embedding 等 provider。
//
// 设计借鉴 sale-server：
//   - Provider 表里多条记录,按 (tenant_id, kind, enabled, priority) 选最优
//   - api_key 字段经 AES-256-GCM 加密存储(api_key_cipher)
//   - 编辑场景下 plainAPIKey 为空表示"不修改",从 DB 取回旧密文
//
// 多租户：
//   - tenant_id=0:平台默认池(super_admin 维护,所有租户都能用)
//   - tenant_id>0:租户私有池(org_admin 维护,优先于平台默认)
package apiprovider

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

// Kind 枚举。
//
// 仅 llm / image 是当前业务在用的两类。
// KindEmbedding / KindVision 保留为常量是为了不破坏历史数据(老租户库里可能存在这两类记录,
// 读出时仍可识别枚举值);但 isValidKind 不再接受这两类做新建/编辑,引导收敛到 llm + image。
const (
	KindLLM       = "llm"
	KindEmbedding = "embedding" // deprecated: 仅用于读取旧记录
	KindVision    = "vision"    // deprecated: 仅用于读取旧记录
	KindImage     = "image"
)

// Driver 枚举(provider 协议适配器)。MVP 只接 openai 兼容的几个,后续可扩。
const (
	DriverOpenAI    = "openai"    // OpenAI / DeepSeek / 智谱 / 通义 / 月之暗面 / SiliconFlow 等
	DriverAnthropic = "anthropic" // Claude 官方 messages API(预留)
)

// Provider GORM 模型。
//
// Extra 用 json.RawMessage:GORM 写库直接当 JSON 字符串;读出来透传给前端
// 仍是真 JSON 对象(而不是被 []byte 序列化成 base64)。
type Provider struct {
	ID           int64  `gorm:"primaryKey" json:"id"`
	TenantID     int64  `gorm:"not null;default:0" json:"tenant_id"`
	Kind         string `gorm:"size:20;not null" json:"kind"`
	Name         string `gorm:"size:120;not null" json:"name"`
	Driver       string `gorm:"size:40;not null" json:"driver"`
	BaseURL      string `gorm:"size:255;not null;default:''" json:"base_url"`
	APIKeyCipher string `gorm:"type:text;not null" json:"-"`
	Model        string `gorm:"size:120;not null;default:''" json:"model"`
	Enabled      int8   `gorm:"not null;default:1" json:"enabled"`
	// Multimodal 是否多模态模型(可看图输入);1=支持(用于图片标注/智能选图),0=纯文本(默认)。仅 kind=llm 有意义。
	Multimodal int8 `gorm:"not null;default:0" json:"multimodal"`
	// CaptchaRecognition 是否用于「验证码识别」(测评/发文撞码时,用此多模态模型看九宫格图判哪些匹配)。
	// 仅当 Multimodal=1 才有意义(前端也只在开了多模态后才可勾);1=启用,0=否(默认)。
	CaptchaRecognition int8 `gorm:"not null;default:0" json:"captcha_recognition"`
	// MaxTokens 该模型单次输出 token 上限(权威值),所有 LLM 调用都从这里取(见 llm.resolveMaxTokens):
	// 调用方未指定时用它、指定了也不得超过它(从源头防 max_tokens 超模型上限被供应商整单拒绝)。
	// 0 = 不限(底层 max_tokens,omitempty 省略,用供应商 API 自身默认上限)。仅 kind=llm 有意义。
	MaxTokens int             `gorm:"not null;default:0" json:"max_tokens"`
	Priority  int             `gorm:"not null;default:100" json:"priority"`
	Extra     json.RawMessage `gorm:"type:json" json:"extra,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

func (Provider) TableName() string { return "api_providers" }

// inheritProviderUpdateFields 继承编辑请求不应覆盖的存量字段。
// Provider 更新使用 GORM Save(整行更新),因此必须带回 CreatedAt；否则 Go 零时间会被
// MySQL 序列化为 0000-00-00,在严格模式下触发 Error 1292。未传的新 key / Extra 同理继承。
func inheritProviderUpdateFields(next, old *Provider) {
	next.CreatedAt = old.CreatedAt
	next.APIKeyCipher = old.APIKeyCipher
	if len(next.Extra) == 0 {
		next.Extra = old.Extra
	}
}

// defaultProviderEnabled 只对新建且未显式启用的历史调用维持“默认开启”语义。
// 更新时必须保留 enabled=0,否则管理端关闭开关会被静默改回开启。
func defaultProviderEnabled(p *Provider) {
	if p.ID == 0 && p.Enabled == 0 {
		p.Enabled = 1
	}
}

// ListOpts 列表查询参数。
type ListOpts struct {
	TenantID *int64 // nil=不限(超管列表用);非 nil 强制按租户过滤
	Kind     string
	Enabled  *int8
}

// Service provider 域服务。
type Service struct {
	db     *gorm.DB
	cipher *crypto.Cipher
}

// NewService 必须传入非 nil 的 cipher,否则加解密不可用。
func NewService(db *gorm.DB, c *crypto.Cipher) *Service {
	return &Service{db: db, cipher: c}
}

// SaveInput 保存参数。
//
// 当 ID==0:新建,PlainAPIKey 必填。
// 当 ID>0:更新;PlainAPIKey 为空表示"不修改 key"(从 DB 取回旧密文)。
type SaveInput struct {
	ID          int64
	TenantID    int64
	Kind        string
	Name        string
	Driver      string
	BaseURL     string
	PlainAPIKey string
	Model       string
	Enabled     int8
	Multimodal  int8 // 是否多模态模型(可看图);仅 kind=llm 有意义
	// CaptchaRecognition 是否用于验证码识别;仅当 Multimodal=1 才生效(否则 Save 强制归 0)。
	CaptchaRecognition int8
	MaxTokens          int // 单次输出 token 上限;0=不限(用供应商默认)。仅 kind=llm 有意义
	Priority           int
	// Extra 透传到 provider.extra JSON 字段。
	// 目前 image kind 用它承载 poll_timeout_sec / poll_interval_ms / request_timeout_sec(imagegen 域读取)。
	// 长度 0 时不动旧值,>0 时覆盖。
	Extra json.RawMessage
}

// Save 新建或更新 provider。
func (s *Service) Save(in SaveInput) (*Provider, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Kind = strings.TrimSpace(in.Kind)
	in.Driver = strings.TrimSpace(in.Driver)
	if in.Name == "" || in.Kind == "" || in.Driver == "" {
		return nil, errors.New("name/kind/driver required")
	}
	if !isValidKind(in.Kind) {
		return nil, errors.New("invalid kind")
	}
	if in.Priority == 0 {
		in.Priority = 100
	}
	if in.MaxTokens < 0 {
		in.MaxTokens = 0 // 负数无意义,归一为「不限」
	}

	// 验证码识别依赖看图能力:非多模态 provider 强制关掉该标志,杜绝勾了却不能看图。
	if in.Multimodal == 0 {
		in.CaptchaRecognition = 0
	}

	p := &Provider{
		ID:                 in.ID,
		TenantID:           in.TenantID,
		Kind:               in.Kind,
		Name:               in.Name,
		Driver:             in.Driver,
		BaseURL:            in.BaseURL,
		Model:              in.Model,
		Enabled:            in.Enabled,
		Multimodal:         in.Multimodal,
		CaptchaRecognition: in.CaptchaRecognition,
		MaxTokens:          in.MaxTokens,
		Priority:           in.Priority,
		Extra:              in.Extra,
	}
	defaultProviderEnabled(p)

	// 编辑时一次读取并继承 created_at / api_key_cipher / 未传的 extra。
	// 后续 Save 会整行更新,漏掉 CreatedAt 就会写入 0000-00-00。
	var old *Provider
	if p.ID != 0 {
		var existing Provider
		if err := s.db.Select("created_at", "api_key_cipher", "extra").First(&existing, p.ID).Error; err != nil {
			return nil, err
		}
		old = &existing
		inheritProviderUpdateFields(p, old)
	}

	// api_key_cipher 处理
	switch {
	case in.PlainAPIKey != "":
		ct, err := s.cipher.Encrypt([]byte(in.PlainAPIKey))
		if err != nil {
			return nil, err
		}
		p.APIKeyCipher = ct
	case old != nil:
		// 编辑场景未传 key → inheritProviderUpdateFields 已沿用旧密文。
	default:
		return nil, errors.New("api_key required for new provider")
	}

	if p.ID == 0 {
		p.CreatedAt = time.Now()
	}
	p.UpdatedAt = time.Now()
	if err := s.db.Save(p).Error; err != nil {
		return nil, err
	}
	return p, nil
}

// Delete 删除 provider。
func (s *Service) Delete(id int64) error {
	return s.db.Delete(&Provider{}, id).Error
}

// Get 单查。
func (s *Service) Get(id int64) (*Provider, error) {
	var p Provider
	if err := s.db.First(&p, id).Error; err != nil {
		return nil, err
	}
	return &p, nil
}

// List 列表(不分页;运维表通常条数有限)。
func (s *Service) List(opts ListOpts) ([]Provider, error) {
	q := s.db.Model(&Provider{}).Order("priority ASC, id ASC")
	if opts.TenantID != nil {
		q = q.Where("tenant_id = ?", *opts.TenantID)
	}
	if opts.Kind != "" {
		q = q.Where("kind = ?", opts.Kind)
	}
	if opts.Enabled != nil {
		q = q.Where("enabled = ?", *opts.Enabled)
	}
	var rows []Provider
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// SelectActive 选 enabled provider。
//
// 设计取舍:2026 起 LLM 池由平台统一维护,企业不再自配,所以参数 tenantID 被忽略,
// 始终在 tenant_id=0(平台公共池)里按 priority/id 取最优。保留入参形态是为了
// 给历史调用方留兼容。
func (s *Service) SelectActive(_ int64, kind string) (*Provider, string, error) {
	var p Provider
	err := s.db.Where("kind = ? AND enabled = 1 AND tenant_id = 0", kind).
		Order("priority ASC, id ASC").First(&p).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, "", errors.New("平台尚未配置可用的 " + kind + " provider,请联系平台运营方")
		}
		return nil, "", err
	}
	return s.decryptAndReturn(&p)
}

// SelectByID 取指定 id 的 enabled provider(限平台公共池 tenant_id=0、kind 匹配),
// 用于「企业选定模型」按 organizations.llm_provider_id 精确取模型。
//
// 找不到 / 已被删除 / 被禁用 / kind 不符 → 返回错误(gorm.ErrRecordNotFound 或其它),
// 调用方(llm 选择层)据此**回落平台默认池**(SelectActive),实现"所选模型被删自动切换"。
func (s *Service) SelectByID(id int64, kind string) (*Provider, string, error) {
	if id <= 0 {
		return nil, "", gorm.ErrRecordNotFound
	}
	var p Provider
	err := s.db.Where("id = ? AND kind = ? AND enabled = 1 AND tenant_id = 0", id, kind).First(&p).Error
	if err != nil {
		return nil, "", err
	}
	return s.decryptAndReturn(&p)
}

// SelectMultimodalLLM 选一个 enabled 的**多模态** LLM provider(平台公共池 tenant_id=0,按优先级)。
// 用于图片标注/智能选图等需要看图的场景。找不到 → 错误(调用方据此提示"未配置多模态模型")。
func (s *Service) SelectMultimodalLLM() (*Provider, string, error) {
	var p Provider
	err := s.db.Where("kind = ? AND enabled = 1 AND multimodal = 1 AND tenant_id = 0", KindLLM).
		Order("priority ASC, id ASC").First(&p).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, "", errors.New("平台尚未配置可用的多模态模型,请联系平台运营方开启某个 LLM 的「多模态」标志")
		}
		return nil, "", err
	}
	return s.decryptAndReturn(&p)
}

// SelectCaptchaLLM 选一个 enabled 的、且勾选了「验证码识别」的多模态 LLM provider(平台公共池 tenant_id=0)。
// 用于测评/发文撞码时看九宫格图判匹配项。找不到 → 错误(调用方据此回落人工兜底)。
func (s *Service) SelectCaptchaLLM() (*Provider, string, error) {
	var p Provider
	err := s.db.Where("kind = ? AND enabled = 1 AND multimodal = 1 AND captcha_recognition = 1 AND tenant_id = 0", KindLLM).
		Order("priority ASC, id ASC").First(&p).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, "", errors.New("平台尚未配置可用的验证码识别模型,请在某个多模态 LLM 上开启「验证码识别」")
		}
		return nil, "", err
	}
	return s.decryptAndReturn(&p)
}

// HasCaptchaLLM 只检查是否存在可用识别模型，不解密 API key。
func (s *Service) HasCaptchaLLM() bool {
	var count int64
	return s.db.Model(&Provider{}).
		Where("kind = ? AND enabled = 1 AND multimodal = 1 AND captcha_recognition = 1 AND tenant_id = 0", KindLLM).
		Limit(1).Count(&count).Error == nil && count > 0
}

func (s *Service) decryptAndReturn(p *Provider) (*Provider, string, error) {
	key, err := s.cipher.Decrypt(p.APIKeyCipher)
	if err != nil {
		return nil, "", err
	}
	return p, string(key), nil
}

func isValidKind(k string) bool {
	switch k {
	case KindLLM, KindImage:
		return true
	}
	return false
}
