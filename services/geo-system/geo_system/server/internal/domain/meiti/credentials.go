// credentials.go 凭证管理。
//
// 表 meiti_providers 多行；默认平台兼容旧单平台入口。
// app_key 用主密钥(crypto.Cipher / AES-256-GCM)加密落库;base_url 明文存,决定测试/正式环境。
package meiti

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"github.com/yuanxujie/geo-system/internal/pkg/safehttp"
)

// CredentialsService 凭证读写,被 Service 持有。
type CredentialsService struct {
	db     *gorm.DB
	cipher *crypto.Cipher
}

// NewCredentialsService 构造。cipher 不能为 nil。
func NewCredentialsService(db *gorm.DB, cipher *crypto.Cipher) *CredentialsService {
	return &CredentialsService{db: db, cipher: cipher}
}

// Get 取迁移生成的稳定默认平台(最早 id);排序变化不能让旧订单改投其它平台。
func (s *CredentialsService) Get() (*Credentials, error) {
	var row Credentials
	err := s.db.Order("id ASC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// GetByID 取指定平台。
func (s *CredentialsService) GetByID(id int64) (*Credentials, error) {
	if id <= 0 {
		return s.Get()
	}
	var row Credentials
	err := s.db.First(&row, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &row, err
}

// List 返回平台列表。enabledOnly 供企业端/节点端只展示启用平台。
func (s *CredentialsService) List(enabledOnly bool) ([]Credentials, error) {
	q := s.db.Order("sort_order ASC, id ASC")
	if enabledOnly {
		q = q.Where("enabled = 1")
	}
	var rows []Credentials
	return rows, q.Find(&rows).Error
}

// GetPlain 解出明文 app_key 与 base_url 给业务使用。
//
// 未配置时 appKey/baseURL 为空,error=nil(由调用方判断"app_key 空"=未配置)。
func (s *CredentialsService) GetPlain() (appKey, baseURL string, err error) {
	row, err := s.Get()
	return s.getPlain(row, err)
}

// GetPlainFor 解出指定平台的凭证；停用平台仍可供历史订单履约。
func (s *CredentialsService) GetPlainFor(providerID int64) (appKey, baseURL string, err error) {
	row, err := s.GetByID(providerID)
	return s.getPlain(row, err)
}

func (s *CredentialsService) getPlain(row *Credentials, err error) (appKey, baseURL string, outErr error) {
	if err != nil || row == nil {
		return "", "", err
	}
	if strings.TrimSpace(row.AppKeyCipher) != "" {
		plain, derr := s.cipher.Decrypt(row.AppKeyCipher)
		if derr != nil {
			return "", "", derr
		}
		appKey = string(plain)
	}
	return appKey, row.BaseURL, nil
}

// PublicView 给前端 UI 的脱敏视图(不含 app_key 明文,只告知是否已设置)。
type PublicView struct {
	Protocol             string `json:"protocol"`
	AppSecretSet         bool   `json:"app_secret_set"`
	ID                   int64  `json:"id"`
	Name                 string `json:"name"`
	LogoURL              string `json:"logo_url"`
	Enabled              bool   `json:"enabled"`
	SortOrder            int    `json:"sort_order"`
	AppKeySet            bool   `json:"app_key_set"`
	BaseURL              string `json:"base_url"`
	SupportsRefund       bool   `json:"supports_refund"`
	CallbackRelayEnabled bool   `json:"callback_relay_enabled"`
	CallbackRelayBaseURL string `json:"callback_relay_base_url"`
	// IsTest base_url 是否指向文档给的测试地址(用于前端切换控件回显)。
	IsTest bool `json:"is_test"`
	// ExcludeKeywords 同步排除关键词(英文逗号分隔),非敏感,直接回显给超管编辑。
	ExcludeKeywords string `json:"exclude_keywords"`
	UpdatedAt       string `json:"updated_at,omitempty"`
}

// View 返回脱敏后的当前配置。
func (s *CredentialsService) View() (*PublicView, error) {
	row, err := s.Get()
	return s.view(row, err)
}

func (s *CredentialsService) ViewByID(id int64) (*PublicView, error) {
	row, err := s.GetByID(id)
	return s.view(row, err)
}

func (s *CredentialsService) view(row *Credentials, err error) (*PublicView, error) {
	if err != nil {
		return nil, err
	}
	if row == nil {
		return &PublicView{Protocol: ProtocolLegacy, SupportsRefund: true}, nil
	}
	protocol := effectiveProtocol(row.Protocol, row.BaseURL)
	v := &PublicView{
		Protocol:             protocol,
		AppSecretSet:         strings.TrimSpace(row.AppSecretCipher) != "",
		ID:                   row.ID,
		Name:                 row.Name,
		LogoURL:              row.LogoURL,
		Enabled:              row.Enabled == 1,
		SortOrder:            row.SortOrder,
		AppKeySet:            strings.TrimSpace(row.AppKeyCipher) != "",
		BaseURL:              row.BaseURL,
		SupportsRefund:       protocol != ProtocolKuaiyibo,
		CallbackRelayEnabled: row.CallbackRelayEnabled == 1,
		CallbackRelayBaseURL: row.CallbackRelayBaseURL,
		IsTest:               strings.TrimRight(row.BaseURL, "/") == TestBaseURL,
		ExcludeKeywords:      row.ExcludeKeywords,
	}
	if !row.UpdatedAt.IsZero() {
		v.UpdatedAt = row.UpdatedAt.Format(time.RFC3339)
	}
	return v, nil
}

func (s *CredentialsService) Views(enabledOnly bool) ([]PublicView, error) {
	rows, err := s.List(enabledOnly)
	if err != nil {
		return nil, err
	}
	out := make([]PublicView, 0, len(rows))
	for i := range rows {
		v, _ := s.view(&rows[i], nil)
		out = append(out, *v)
	}
	return out, nil
}

// ExcludeKeywords 取当前配置的同步排除关键词(已切分/去空/去重)。
// 未配置(无凭证行)时返回空切片。支持英文逗号、中文逗号、空白分隔。
func (s *CredentialsService) ExcludeKeywords() ([]string, error) {
	row, err := s.Get()
	return excludeKeywordsFor(row, err)
}

func (s *CredentialsService) ExcludeKeywordsFor(providerID int64) ([]string, error) {
	row, err := s.GetByID(providerID)
	return excludeKeywordsFor(row, err)
}

func excludeKeywordsFor(row *Credentials, err error) ([]string, error) {
	if err != nil || row == nil {
		return nil, err
	}
	return parseExcludeKeywords(row.ExcludeKeywords), nil
}

// parseExcludeKeywords 把 "测试,测测、 foo" 切成 ["测试","测测","foo"](去空去重)。
func parseExcludeKeywords(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == ';' || r == '；' || r == ' ' || r == '\t' || r == '\n'
	})
	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// SaveInput 超管"保存"提交的字段。
//
// AppKey 为空字符串表示"不修改 app_key",保留旧密文;非空则覆盖加密落库。
// ExcludeKeywords 总是按提交值覆盖(允许清空)。
type SaveInput struct {
	Protocol             string
	ProtocolSet          bool
	AppSecret            string
	Name                 string
	LogoURL              string
	SortOrder            int
	AppKey               string
	BaseURL              string
	ExcludeKeywords      string
	CallbackRelayEnabled *bool
	CallbackRelayBaseURL *string
}

// normalizeExcludeKeywords 把提交的关键词规整为 "测试,测测" 这样的英文逗号串再落库。
func normalizeExcludeKeywords(raw string) string {
	return strings.Join(parseExcludeKeywords(raw), ",")
}

// Save 新建或更新单行凭证。
func (s *CredentialsService) Save(in SaveInput) error {
	existing, err := s.Get()
	if err != nil {
		return err
	}
	if existing == nil {
		_, err = s.Create(in)
		return err
	}
	// 旧接口不提交展示字段时保留默认平台原值。
	if strings.TrimSpace(in.Name) == "" {
		in.Name = existing.Name
	}
	if in.LogoURL == "" {
		in.LogoURL = existing.LogoURL
	}
	if in.SortOrder == 0 {
		in.SortOrder = existing.SortOrder
	}
	return s.Update(existing.ID, in)
}

func validateProviderInput(in SaveInput) error {
	switch in.Protocol {
	case "", ProtocolLegacy, ProtocolKuaiyibo, ProtocolChaojimeijieV2:
	default:
		return errors.New("不支持的媒体平台协议")
	}
	in.Name = strings.TrimSpace(in.Name)
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if in.Name == "" {
		return errors.New("平台名称必填")
	}
	if len([]rune(in.Name)) > 80 {
		return errors.New("平台名称不能超过 80 字")
	}
	if in.BaseURL != "" && !strings.HasPrefix(in.BaseURL, "http://") && !strings.HasPrefix(in.BaseURL, "https://") {
		return errors.New("接口地址必须以 http:// 或 https:// 开头")
	}
	if u := strings.TrimSpace(in.LogoURL); u != "" && !strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return errors.New("Logo 地址必须是站内路径或 http(s) URL")
	}
	return nil
}

var callbackRelayURLOptions = safehttp.Options{RequireHTTPS: true}

func normalizeCallbackRelayBaseURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", nil
	}
	if err := safehttp.ValidateURL(raw, callbackRelayURLOptions); err != nil {
		return "", fmt.Errorf("回调转发地址无效: %w", err)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Path != "" || u.RawPath != "" {
		return "", errors.New("回调转发地址只能填写 HTTPS 公网域名和可选端口，不能包含路径")
	}
	return u.Scheme + "://" + u.Host, nil
}

func resolveCallbackRelayInput(in SaveInput, existing *Credentials) (enabled bool, baseURL string, err error) {
	if existing != nil {
		enabled = existing.CallbackRelayEnabled == 1
		baseURL = existing.CallbackRelayBaseURL
	}
	if in.CallbackRelayEnabled != nil {
		enabled = *in.CallbackRelayEnabled
	}
	if in.CallbackRelayBaseURL != nil {
		baseURL = *in.CallbackRelayBaseURL
	}
	baseURL, err = normalizeCallbackRelayBaseURL(baseURL)
	if err != nil {
		return false, "", err
	}
	if enabled && baseURL == "" {
		return false, "", errors.New("启用回调转发前必须填写转发基址")
	}
	return enabled, baseURL, nil
}

func (s *CredentialsService) encryptOptional(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	return s.cipher.Encrypt([]byte(value))
}

func (row *Credentials) checkEnabled() error {
	missing := strings.TrimSpace(row.AppKeyCipher) == "" || strings.TrimSpace(row.BaseURL) == ""
	if effectiveProtocol(row.Protocol, row.BaseURL) == ProtocolChaojimeijieV2 && (missing || strings.TrimSpace(row.AppSecretCipher) == "") {
		return errors.New("请先完整配置接口地址、app_key（appid）与 app_secret 后再启用")
	}
	if missing {
		return errors.New("请先完整配置 app_key 与接口地址后再启用")
	}
	return nil
}

func (s *CredentialsService) client(row *Credentials) (*Client, error) {
	if row == nil {
		return nil, errors.New("媒体广场凭证未配置")
	}
	if err := row.checkEnabled(); err != nil {
		return nil, err
	}
	key, base, err := s.getPlain(row, nil)
	if err != nil {
		return nil, err
	}
	client := NewClient(base, key)
	client.protocol = effectiveProtocol(row.Protocol, base)
	switch client.protocol {
	case ProtocolChaojimeijieV2:
		secret, err := s.cipher.Decrypt(row.AppSecretCipher)
		if err != nil {
			return nil, err
		}
		client.appSecret = string(secret)
	case ProtocolLegacy, ProtocolKuaiyibo:
	default:
		return nil, errors.New("不支持的媒体平台协议")
	}
	return client, nil
}

// Create 新平台默认停用，配置完成后由独立启停接口开放。
func (s *CredentialsService) Create(in SaveInput) (*Credentials, error) {
	in.Protocol = strings.TrimSpace(in.Protocol)
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	excludeKw := normalizeExcludeKeywords(in.ExcludeKeywords)
	if err := validateProviderInput(in); err != nil {
		return nil, err
	}
	relayEnabled, relayBaseURL, err := resolveCallbackRelayInput(in, nil)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	ct, err := s.encryptOptional(in.AppKey)
	if err != nil {
		return nil, err
	}
	secret, err := s.encryptOptional(in.AppSecret)
	if err != nil {
		return nil, err
	}
	row := &Credentials{Name: strings.TrimSpace(in.Name), LogoURL: strings.TrimSpace(in.LogoURL), Enabled: 0,
		Protocol: in.Protocol, AppSecretCipher: secret,
		SortOrder: in.SortOrder, AppKeyCipher: ct, BaseURL: in.BaseURL, ExcludeKeywords: excludeKw,
		CallbackRelayEnabled: boolToTinyInt(relayEnabled), CallbackRelayBaseURL: relayBaseURL,
		CreatedAt: now, UpdatedAt: now}
	if err := s.db.Create(row).Error; err != nil {
		return nil, fmt.Errorf("保存平台失败(名称不能重复): %w", err)
	}
	return row, nil
}

func (s *CredentialsService) Update(id int64, in SaveInput) error {
	existing, err := s.GetByID(id)
	if err != nil {
		return err
	}
	if existing == nil {
		return gorm.ErrRecordNotFound
	}
	in.Protocol = strings.TrimSpace(in.Protocol)
	if !in.ProtocolSet && in.Protocol == "" {
		in.Protocol = existing.Protocol
	}
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if err := validateProviderInput(in); err != nil {
		return err
	}
	if existing.Enabled == 1 && in.BaseURL == "" {
		return errors.New("启用中的平台不能清空接口地址，请先停用")
	}
	relayEnabled, relayBaseURL, err := resolveCallbackRelayInput(in, existing)
	if err != nil {
		return err
	}
	excludeKw := normalizeExcludeKeywords(in.ExcludeKeywords)
	updates := map[string]any{
		"protocol":                in.Protocol,
		"name":                    strings.TrimSpace(in.Name),
		"logo_url":                strings.TrimSpace(in.LogoURL),
		"sort_order":              in.SortOrder,
		"base_url":                in.BaseURL,
		"exclude_keywords":        excludeKw,
		"callback_relay_enabled":  boolToTinyInt(relayEnabled),
		"callback_relay_base_url": relayBaseURL,
		"updated_at":              time.Now(),
	}
	if ct, err := s.encryptOptional(in.AppKey); err != nil {
		return err
	} else if ct != "" {
		updates["app_key_cipher"] = ct
		existing.AppKeyCipher = ct
	}
	if secret, err := s.encryptOptional(in.AppSecret); err != nil {
		return err
	} else if secret != "" {
		updates["app_secret_cipher"] = secret
		existing.AppSecretCipher = secret
	}
	if existing.Enabled == 1 {
		existing.Protocol, existing.BaseURL = in.Protocol, in.BaseURL
		if err := existing.checkEnabled(); err != nil {
			return err
		}
	}
	if err := s.db.Model(&Credentials{}).Where("id = ?", existing.ID).Updates(updates).Error; err != nil {
		return fmt.Errorf("保存平台失败(名称不能重复): %w", err)
	}
	return nil
}

func boolToTinyInt(value bool) int8 {
	if value {
		return 1
	}
	return 0
}

func (s *CredentialsService) SetEnabled(id int64, enabled bool) error {
	row, err := s.GetByID(id)
	if err != nil {
		return err
	}
	if row == nil {
		return gorm.ErrRecordNotFound
	}
	if enabled {
		if err := row.checkEnabled(); err != nil {
			return err
		}
	}
	return s.db.Model(&Credentials{}).Where("id = ?", id).Updates(map[string]any{"enabled": boolToTinyInt(enabled), "updated_at": time.Now()}).Error
}
