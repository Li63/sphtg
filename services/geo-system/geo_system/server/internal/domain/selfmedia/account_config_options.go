package selfmedia

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

var (
	ErrConfigOptionsInvalid     = errors.New("配置选项参数无效")
	ErrConfigOptionsUnsupported = errors.New("该账号不支持动态配置选项")
	ErrConfigOptionsUnavailable = errors.New("读取平台配置选项失败，请稍后重试")
)

var dynamicConfigOptionFields = map[string]map[string]struct{}{
	"lieju": {
		"city_code": {}, "category_code": {}, "zone_id": {}, "street_id": {}, "leibie": {},
	},
	"taojianghu": {"category_code": {}},
}

var numericOptionCode = regexp.MustCompile(`^[0-9]{1,18}$`)
var safeOptionToken = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

func validAccountConfigOptionValue(platformCode, field, value string) bool {
	if value == "0" || value == "-1" {
		return false
	}
	if platformCode == "taojianghu" || field == "leibie" {
		return safeOptionToken.MatchString(value)
	}
	return numericOptionCode.MatchString(value)
}

// AccountConfigOptionsInput 只接收门户查询串中的公开分类上下文。
// 电话、地址等敏感发布参数不在此合同中。
type AccountConfigOptionsInput struct {
	Field        string
	CityCode     string
	CategoryCode string
	ZoneID       string
	TopicID      string
}

type AccountConfigOptionsResult struct {
	Items      []AccountConfigOption `json:"items"`
	Applicable bool                  `json:"applicable"`
	Required   bool                  `json:"required"`
}

type selfmediaConfigOptionsClient interface {
	SelfMediaConfigOptions(context.Context, pybrowser.SelfMediaConfigOptionsRequestDTO) (pybrowser.SelfMediaConfigOptionsResultDTO, error)
}

func normalizeAccountConfigOptionsInput(in AccountConfigOptionsInput) (AccountConfigOptionsInput, error) {
	in.Field = strings.TrimSpace(in.Field)
	in.CityCode = strings.TrimSpace(in.CityCode)
	in.CategoryCode = strings.TrimSpace(in.CategoryCode)
	in.ZoneID = strings.TrimSpace(in.ZoneID)
	in.TopicID = strings.TrimSpace(in.TopicID)
	known := false
	for _, fields := range dynamicConfigOptionFields {
		if _, ok := fields[in.Field]; ok {
			known = true
			break
		}
	}
	if !known {
		return AccountConfigOptionsInput{}, fmt.Errorf("%w: field", ErrConfigOptionsInvalid)
	}
	for name, value := range map[string]string{
		"city_code": in.CityCode, "category_code": in.CategoryCode, "zone_id": in.ZoneID, "topic_id": in.TopicID,
	} {
		if value != "" && !numericOptionCode.MatchString(value) {
			return AccountConfigOptionsInput{}, fmt.Errorf("%w: %s", ErrConfigOptionsInvalid, name)
		}
	}
	return in, nil
}

func validateAccountConfigOptionParents(platformCode string, in AccountConfigOptionsInput) error {
	switch platformCode + ":" + in.Field {
	case "lieju:category_code":
		if in.CityCode == "" {
			return fmt.Errorf("%w: category_code 需要 city_code", ErrConfigOptionsInvalid)
		}
	case "lieju:zone_id":
		if in.CityCode == "" || in.CategoryCode == "" {
			return fmt.Errorf("%w: zone_id 需要 city_code/category_code", ErrConfigOptionsInvalid)
		}
	case "lieju:street_id":
		if in.CityCode == "" || in.CategoryCode == "" || in.ZoneID == "" {
			return fmt.Errorf("%w: street_id 需要 city_code/category_code/zone_id", ErrConfigOptionsInvalid)
		}
	case "lieju:leibie":
		if in.CityCode == "" || in.CategoryCode == "" {
			return fmt.Errorf("%w: leibie 需要 city_code/category_code", ErrConfigOptionsInvalid)
		}
	case "taojianghu:category_code":
		if in.TopicID == "" {
			return fmt.Errorf("%w: category_code 需要 topic_id", ErrConfigOptionsInvalid)
		}
	}
	return nil
}

// accountConfigOptionsAccountDTO 只组装登录凭据与非敏感账号配置。即使历史
// extra_config 曾误写入敏感 key，也会被 Spec 白名单过滤，不会发给 pybrowser。
func accountConfigOptionsAccountDTO(acc *platformaccount.Account, bundle *platform.CookieBundle, spec Spec) pybrowser.AccountDTO {
	pa := toPlatformAccount(acc, bundle)
	filtered := make(map[string]string)
	for _, field := range spec.AccountConfigFields {
		if field.Sensitive {
			continue
		}
		if value := strings.TrimSpace(pa.ExtraConfig[field.Key]); value != "" {
			filtered[field.Key] = value
		}
	}
	pa.ExtraConfig = filtered
	pa.SensitiveConfig = nil
	dto := toAccountDTO(pa)
	dto.SensitiveConfig = nil
	return dto
}

// AccountConfigOptions 为企业自有账号读取真站动态分类选项。
// GetWithCookies 同时完成 tenant/account 强归属查询和登录态临时解密；
// sensitive_config_cipher 不会读取、解密或传输。
func (s *Service) AccountConfigOptions(ctx context.Context, tenantID, accountID int64, in AccountConfigOptionsInput) (*AccountConfigOptionsResult, error) {
	clean, err := normalizeAccountConfigOptionsInput(in)
	if err != nil {
		return nil, err
	}
	if err := s.requireOnline(tenantID); err != nil {
		return nil, err
	}
	acc, bundle, err := s.accounts.GetWithCookies(tenantID, accountID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		// 不向门户返回 Cookie 解密细节。
		return nil, ErrConfigOptionsUnavailable
	}
	fields, supported := dynamicConfigOptionFields[acc.PlatformCode]
	if !supported {
		return nil, ErrConfigOptionsUnsupported
	}
	if _, ok := fields[clean.Field]; !ok {
		return nil, ErrConfigOptionsUnsupported
	}
	if err := validateAccountConfigOptionParents(acc.PlatformCode, clean); err != nil {
		return nil, err
	}
	spec, ok := Get(acc.PlatformCode)
	if !ok || !spec.CanLogin() {
		return nil, ErrConfigOptionsUnsupported
	}
	if s.optionClient == nil {
		return nil, ErrConfigOptionsUnavailable
	}
	proxyURL, routeErr := s.proxyURLForAccount(tenantID, acc.ID, acc.PlatformCode)
	if errors.Is(routeErr, ErrOnlinePublishNotAllowed) {
		return nil, routeErr
	}
	if routeErr != nil {
		return nil, ErrConfigOptionsUnavailable
	}
	if proxyURL == "" && s.proxyRequiredForTenant(acc.TenantID) {
		return nil, ErrConfigOptionsUnavailable
	}
	req := pybrowser.SelfMediaConfigOptionsRequestDTO{
		PlatformCode: acc.PlatformCode,
		ProxyURL:     proxyURL,
		Account:      accountConfigOptionsAccountDTO(acc, bundle, spec),
		Field:        clean.Field,
		CityCode:     clean.CityCode,
		CategoryCode: clean.CategoryCode,
		ZoneID:       clean.ZoneID,
		TopicID:      clean.TopicID,
	}
	out, err := s.optionClient.SelfMediaConfigOptions(ctx, req)
	if err != nil || (out.Field != "" && out.Field != clean.Field) {
		// 不记录内部错误体，避免平台页面或执行器意外回显登录态。
		return nil, ErrConfigOptionsUnavailable
	}
	items := make([]AccountConfigOption, 0, len(out.Options))
	seen := make(map[string]bool, len(out.Options))
	for _, item := range out.Options {
		label := strings.TrimSpace(item.Label)
		value := strings.TrimSpace(item.Value)
		if label == "" || !validAccountConfigOptionValue(acc.PlatformCode, clean.Field, value) || utf8.RuneCountInString(label) > 120 || seen[value] {
			continue
		}
		seen[value] = true
		items = append(items, AccountConfigOption{Label: label, Value: value})
		if len(items) >= 500 {
			break
		}
	}
	return &AccountConfigOptionsResult{Items: items, Applicable: out.Applicable, Required: out.Required}, nil
}
