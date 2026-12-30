package selfmedia

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

func TestNormalizeAccountConfigOptionsInputWhitelistAndParents(t *testing.T) {
	valid := []AccountConfigOptionsInput{
		{Field: "city_code"},
		{Field: "category_code", CityCode: "108"},
		{Field: "zone_id", CityCode: "108", CategoryCode: "103"},
		{Field: "street_id", CityCode: "108", CategoryCode: "103", ZoneID: "9"},
		{Field: "leibie", CityCode: "108", CategoryCode: "103"},
	}
	for _, input := range valid {
		if _, err := normalizeAccountConfigOptionsInput(input); err != nil {
			t.Errorf("合法查询 %+v 被拒:%v", input, err)
		}
	}
	invalid := []AccountConfigOptionsInput{
		{Field: "channel_id"},
		{Field: "contact_phone"},
		{Field: "zone_id", CityCode: "../108", CategoryCode: "103"},
		{Field: "street_id", CityCode: "108", CategoryCode: "103", ZoneID: "9 OR 1=1"},
	}
	for _, input := range invalid {
		if _, err := normalizeAccountConfigOptionsInput(input); !errors.Is(err, ErrConfigOptionsInvalid) {
			t.Errorf("非法查询 %+v 应拒绝, got %v", input, err)
		}
	}
}

func TestAccountConfigOptionParentsArePlatformSpecific(t *testing.T) {
	valid := []struct {
		platform string
		input    AccountConfigOptionsInput
	}{
		{"lieju", AccountConfigOptionsInput{Field: "category_code", CityCode: "108"}},
		{"lieju", AccountConfigOptionsInput{Field: "leibie", CityCode: "108", CategoryCode: "74"}},
		{"taojianghu", AccountConfigOptionsInput{Field: "category_code", TopicID: "122601"}},
	}
	for _, tc := range valid {
		if err := validateAccountConfigOptionParents(tc.platform, tc.input); err != nil {
			t.Errorf("合法父级 %+v 被拒:%v", tc, err)
		}
	}
	invalid := []struct {
		platform string
		input    AccountConfigOptionsInput
	}{
		{"lieju", AccountConfigOptionsInput{Field: "category_code"}},
		{"lieju", AccountConfigOptionsInput{Field: "zone_id", CityCode: "108"}},
		{"lieju", AccountConfigOptionsInput{Field: "street_id", CityCode: "108", CategoryCode: "103"}},
		{"lieju", AccountConfigOptionsInput{Field: "leibie", CategoryCode: "103"}},
		{"taojianghu", AccountConfigOptionsInput{Field: "category_code"}},
	}
	for _, tc := range invalid {
		if err := validateAccountConfigOptionParents(tc.platform, tc.input); !errors.Is(err, ErrConfigOptionsInvalid) {
			t.Errorf("非法父级 %+v 应拒绝,got %v", tc, err)
		}
	}
}

func TestAccountConfigOptionValueWhitelist(t *testing.T) {
	if !validAccountConfigOptionValue("lieju", "zone_id", "108") || validAccountConfigOptionValue("lieju", "zone_id", "zone-a") {
		t.Fatal("城市/栏目/区域/街道选项必须为数字代码")
	}
	for _, value := range []string{"service.house", "repair_home", "second-hand"} {
		if !validAccountConfigOptionValue("lieju", "leibie", value) {
			t.Errorf("子类别安全 token 被拒:%s", value)
		}
	}
	for _, value := range []string{"../login", "a b", "中文", strings.Repeat("a", 65)} {
		if validAccountConfigOptionValue("lieju", "leibie", value) {
			t.Errorf("子类别非法 token 未拒:%q", value)
		}
	}
	if validAccountConfigOptionValue("taojianghu", "category_code", "0") || !validAccountConfigOptionValue("taojianghu", "category_code", "synthesis") {
		t.Fatal("动态选项必须拒绝占位值并允许淘江湖安全分类 code")
	}
}

func TestAccountConfigOptionsAccountDTOExcludesSensitiveAndUnknownExtra(t *testing.T) {
	acc := &platformaccount.Account{
		ID:                    12,
		TenantID:              7,
		PlatformCode:          "lieju",
		AccountName:           "列举网账号",
		SensitiveConfigCipher: "encrypted-sensitive-value",
		ExtraConfig: json.RawMessage(`{
			"city_code":"108","category_code":"103",
			"contact_phone":"legacy-phone","business_address":"legacy-address","unknown":"x"
		}`),
	}
	bundle := &platform.CookieBundle{
		Cookies:      []platform.Cookie{{Name: "session", Value: "internal-cookie"}},
		LocalStorage: map[string]string{"session": "internal-storage"},
	}
	spec, _ := Get("lieju")
	dto := accountConfigOptionsAccountDTO(acc, bundle, spec)
	if len(dto.SensitiveConfig) != 0 {
		t.Fatal("动态选项不得携带敏感发布配置")
	}
	if len(dto.Cookies.Cookies) != 1 || dto.Cookies.Cookies[0].Value != "internal-cookie" {
		t.Fatal("内部 pybrowser 请求必须携带解密后登录态")
	}
	if dto.ExtraConfig["city_code"] != "108" || dto.ExtraConfig["category_code"] != "103" {
		t.Fatalf("非敏感父级配置丢失:%v", dto.ExtraConfig)
	}
	for _, forbidden := range []string{"contact_phone", "business_address", "unknown"} {
		if _, ok := dto.ExtraConfig[forbidden]; ok {
			t.Fatalf("配置发现请求混入禁止字段:%s", forbidden)
		}
	}
	portal, err := json.Marshal(AccountConfigOptionsResult{
		Items: []AccountConfigOption{{Label: "金水区", Value: "9"}}, Applicable: true, Required: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	text := string(portal)
	if text != `{"items":[{"label":"金水区","value":"9"}],"applicable":true,"required":true}` {
		t.Fatalf("portal 响应合同错误:%s", text)
	}
	for _, forbidden := range []string{"cookie", "storage", "phone", "address", "sensitive"} {
		if strings.Contains(strings.ToLower(text), forbidden) {
			t.Fatalf("portal 响应泄漏禁止字段:%s", text)
		}
	}
}
