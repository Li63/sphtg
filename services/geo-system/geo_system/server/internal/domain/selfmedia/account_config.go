package selfmedia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

// AccountPublishConfigResult 是账号发布参数保存结果。
// Config 只含可回显的非敏感值；SensitiveConfig 只含 has_value 状态。
type AccountPublishConfigResult struct {
	Config          map[string]string                              `json:"config"`
	SensitiveConfig map[string]platformaccount.SensitiveValueState `json:"sensitive_config"`
}

// UpdateAccountPublishConfig 保存企业自有账号的平台发布参数。
// Sensitive 字段加密落 sensitive_config_cipher，空值表示「保留已存值」；
// 非敏感字段落 extra_config。两类值在同一次 SQL UPDATE 中提交。
func (s *Service) UpdateAccountPublishConfig(ctx context.Context, tenantID, accountID int64, values map[string]string) (*AccountPublishConfigResult, error) {
	acc, err := s.accounts.Get(tenantID, accountID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	spec, ok := Get(acc.PlatformCode)
	if !ok {
		return nil, ErrPlatformDisabled
	}
	if len(spec.AccountConfigFields) == 0 {
		return nil, fmt.Errorf("平台「%s」无需配置额外发布参数", spec.Name)
	}

	fieldByKey := make(map[string]AccountConfigField, len(spec.AccountConfigFields))
	for _, field := range spec.AccountConfigFields {
		fieldByKey[field.Key] = field
	}
	for key := range values {
		if _, ok := fieldByKey[key]; !ok {
			return nil, fmt.Errorf("不支持的发布参数:%s", key)
		}
	}

	publicAll := DecodeAccountConfig(acc.ExtraConfig)
	sensitiveAll, err := s.accounts.DecodeSensitiveConfig(acc)
	if err != nil {
		// 不把密文、解密细节或已有值带到门户。
		return nil, errors.New("账号敏感发布参数无法解密，请联系管理员处理")
	}

	// 只把本平台已声明的字段送入归一器；历史扩展键保留在原容器，
	// 但不能借此绕过当前平台的白名单。
	declared := make(map[string]string, len(spec.AccountConfigFields))
	for _, field := range spec.AccountConfigFields {
		if field.Sensitive {
			if value := strings.TrimSpace(sensitiveAll[field.Key]); value != "" {
				declared[field.Key] = value
			}
			continue
		}
		if value := strings.TrimSpace(publicAll[field.Key]); value != "" {
			declared[field.Key] = value
		}
	}
	for key, raw := range values {
		field := fieldByKey[key]
		value := strings.TrimSpace(raw)
		if field.Sensitive && value == "" {
			// 门户从不回显明文，因此开窗时必然是空输入。留空必须保留旧值，
			// 否则用户只改一个城市代码就会意外擦除电话/地址。
			continue
		}
		if value == "" {
			delete(declared, key)
		} else {
			declared[key] = value
		}
	}

	normalized, err := spec.NormalizeAccountConfig(declared)
	if err != nil {
		return nil, err
	}
	if err := s.validateLiveDynamicConfig(ctx, tenantID, accountID, spec.Code, normalized); err != nil {
		return nil, err
	}
	for _, field := range spec.AccountConfigFields {
		if field.Sensitive {
			delete(sensitiveAll, field.Key)
		} else {
			delete(publicAll, field.Key)
		}
	}
	publicResult := make(map[string]string)
	for key, value := range normalized {
		if fieldByKey[key].Sensitive {
			sensitiveAll[key] = value
		} else {
			publicAll[key] = value
			publicResult[key] = value
		}
	}
	raw, err := json.Marshal(publicAll)
	if err != nil {
		return nil, err
	}
	if err := s.accounts.SetPublishConfigs(tenantID, accountID, raw, sensitiveAll); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	state := make(map[string]platformaccount.SensitiveValueState)
	for _, field := range spec.AccountConfigFields {
		if field.Sensitive && strings.TrimSpace(sensitiveAll[field.Key]) != "" {
			state[field.Key] = platformaccount.SensitiveValueState{HasValue: true}
		}
	}
	return &AccountPublishConfigResult{Config: publicResult, SensitiveConfig: state}, nil
}

// validateLiveDynamicConfig 在落库前用当前账号登录态复核关键动态下拉。
// 它只读取平台选项，不填写文章也不触碰最终提交控件。
func (s *Service) validateLiveDynamicConfig(
	ctx context.Context,
	tenantID, accountID int64,
	platformCode string,
	values map[string]string,
) error {
	var field string
	in := AccountConfigOptionsInput{}
	switch platformCode {
	case "lieju":
		field = "leibie"
		in = AccountConfigOptionsInput{
			Field:        field,
			CityCode:     strings.TrimSpace(values["city_code"]),
			CategoryCode: strings.TrimSpace(values["category_code"]),
		}
	case "taojianghu":
		field = "category_code"
		in = AccountConfigOptionsInput{
			Field:   field,
			TopicID: strings.TrimSpace(values["topic_id"]),
		}
	default:
		return nil
	}

	result, err := s.AccountConfigOptions(ctx, tenantID, accountID, in)
	if err != nil {
		return fmt.Errorf("无法校验动态发布参数，请确认账号登录有效后重试: %w", err)
	}
	value := strings.TrimSpace(values[field])
	if !result.Applicable {
		if value != "" {
			return fmt.Errorf("账号发布参数「%s」在当前上级条件下不适用，请重新选择", configFieldLabel(platformCode, field))
		}
		return nil
	}
	if result.Required && value == "" {
		return fmt.Errorf("请先配置账号发布参数「%s」", configFieldLabel(platformCode, field))
	}
	if value == "" {
		return nil
	}
	for _, option := range result.Items {
		if option.Value == value {
			return nil
		}
	}
	return fmt.Errorf("账号发布参数「%s」已失效，请从下拉列表重新选择", configFieldLabel(platformCode, field))
}

func configFieldLabel(platformCode, key string) string {
	spec, ok := Get(platformCode)
	if ok {
		for _, field := range spec.AccountConfigFields {
			if field.Key == key {
				return field.Label
			}
		}
	}
	return key
}

// accountPublishConfig 组装一次发布所需的非敏感/敏感参数。
// 敏感值保持独立 map，只通过内部 pybrowser DTO 传输，不混入 ExtraConfig。
func (s *Service) accountPublishConfig(acc *platformaccount.Account) (map[string]string, map[string]string, error) {
	public := DecodeAccountConfig(acc.ExtraConfig)
	if spec, ok := Get(acc.PlatformCode); ok {
		public = spec.AccountConfigWithDefaults(public)
	}
	sensitive, err := s.accounts.DecodeSensitiveConfig(acc)
	if err != nil {
		return nil, nil, errors.New("账号敏感发布参数无法解密")
	}
	return public, sensitive, nil
}

// DesktopDryRunAccountConfig is a native-process-only data source for the
// authenticated desktop dry-run endpoint. Callers must enforce account/device
// authorization before invoking it; the result must never be sent to portal JS.
func (s *Service) DesktopDryRunAccountConfig(acc *platformaccount.Account) (map[string]string, map[string]string, error) {
	if acc == nil {
		return nil, nil, ErrNotFound
	}
	return s.accountPublishConfig(acc)
}

func mergeAccountPublishConfig(public, sensitive map[string]string) map[string]string {
	merged := make(map[string]string, len(public)+len(sensitive))
	for key, value := range public {
		merged[key] = value
	}
	for key, value := range sensitive {
		merged[key] = value
	}
	return merged
}
