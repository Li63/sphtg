package selfmedia

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNewPlatformAccountConfigCoverage(t *testing.T) {
	wantRequired := map[string][]string{
		"taojianghu":  {"topic_id", "category_code"},
		"eastmoney":   {},
		"topnews":     {},
		"lieju":       {"city_code", "category_code", "zone_id", "contact_phone", "business_address"},
		"yidian":      {},
		"tonghuashun": {},
	}
	for code, keys := range wantRequired {
		spec, ok := Get(code)
		if !ok {
			t.Fatalf("平台 %s 缺失", code)
		}
		if !spec.PythonOnly {
			t.Errorf("平台 %s 应为 PythonOnly", code)
		}
		if !spec.Enabled {
			t.Errorf("平台 %s 应正式开放", code)
		}
		values := map[string]string{}
		for _, key := range keys {
			values[key] = "x"
		}
		// 有固定枚举的字段使用合法值。
		switch code {
		case "taojianghu":
			values["topic_id"] = "122601"
			values["category_code"] = "synthesis"
		}
		if reasons := spec.ValidateAccountConfig(values); len(reasons) != 0 {
			t.Errorf("平台 %s 完整配置仍被拒:%v", code, reasons)
		}
	}
}

func TestPlatformsWithoutAccountConfigHidePublishSettings(t *testing.T) {
	for _, code := range []string{"eastmoney", "topnews", "yidian", "tonghuashun"} {
		spec, _ := Get(code)
		if len(spec.AccountConfigFields) != 0 {
			t.Errorf("平台 %s 不应显示账号发布参数:%+v", code, spec.AccountConfigFields)
		}
		if reasons := spec.ValidateAccountConfig(nil); len(reasons) != 0 {
			t.Errorf("平台 %s 的安全默认配置应可直接发布:%v", code, reasons)
		}
	}
}

func TestTaojianghuAccountConfigDefaults(t *testing.T) {
	spec, ok := Get("taojianghu")
	if !ok {
		t.Fatal("缺少淘江湖规格")
	}
	fields := make(map[string]AccountConfigField, len(spec.AccountConfigFields))
	for _, field := range spec.AccountConfigFields {
		fields[field.Key] = field
	}
	if got := fields["topic_id"].Default; got != "122601" {
		t.Fatalf("目标板块默认值=%q, want 122601", got)
	}
	if options := fields["topic_id"].Options; len(options) != 1 || options[0].Value != "122601" || options[0].Label != "兴趣经验 > 实用经验" {
		t.Fatalf("目标板块选项错误:%+v", options)
	}
	if got := fields["category_code"].Default; got != "synthesis" {
		t.Fatalf("商品分类默认值=%q, want synthesis", got)
	}

	got, err := spec.NormalizeAccountConfig(nil)
	if err != nil {
		t.Fatalf("空配置应自动补齐默认值:%v", err)
	}
	if got["topic_id"] != "122601" || got["category_code"] != "synthesis" {
		t.Fatalf("默认配置错误:%v", got)
	}

	custom := spec.AccountConfigWithDefaults(map[string]string{"category_code": "fitment"})
	if custom["topic_id"] != "122601" || custom["category_code"] != "fitment" {
		t.Fatalf("非空自定义值应优先于默认值:%v", custom)
	}
}

func TestVisibleNonSensitiveConfigFieldsAreSelects(t *testing.T) {
	for _, code := range []string{"taojianghu", "lieju"} {
		spec, _ := Get(code)
		for _, field := range spec.AccountConfigFields {
			if field.Sensitive {
				continue
			}
			if field.Type != "select" {
				t.Errorf("平台 %s 参数 %s 应为下拉选择:%+v", code, field.Key, field)
			}
			if !field.Dynamic && len(field.Options) == 0 {
				t.Errorf("平台 %s 参数 %s 既没有固定选项也没有动态选项", code, field.Key)
			}
		}
	}
}

func TestLiejuSensitiveConfigFields(t *testing.T) {
	spec, ok := Get("lieju")
	if !ok {
		t.Fatal("缺少列举网规格")
	}
	want := map[string]bool{"contact_phone": true, "business_address": true}
	for _, field := range spec.AccountConfigFields {
		if want[field.Key] {
			if !field.Sensitive || !field.Required {
				t.Errorf("%s 应为必填敏感字段:%+v", field.Key, field)
			}
			delete(want, field.Key)
		}
	}
	if len(want) != 0 {
		t.Fatalf("列举网缺少敏感字段:%v", want)
	}
}

func TestLiejuDynamicConfigFields(t *testing.T) {
	spec, ok := Get("lieju")
	if !ok {
		t.Fatal("缺少列举网规格")
	}
	want := map[string]string{
		"city_code": "城市", "category_code": "末级栏目", "zone_id": "区域",
		"street_id": "街道", "leibie": "子类别",
	}
	for _, field := range spec.AccountConfigFields {
		label, exists := want[field.Key]
		if !exists {
			continue
		}
		wantNumeric := field.Key != "leibie"
		if field.Type != "select" || !field.Dynamic || field.Numeric != wantNumeric || field.Label != label || len(field.Options) != 0 {
			t.Errorf("列举网动态字段定义错误:%+v", field)
		}
		if field.Key == "leibie" && field.Required {
			t.Error("子类别控件并非所有末级栏目都存在，Go 规格不应强制必填")
		}
		delete(want, field.Key)
	}
	if len(want) != 0 {
		t.Fatalf("缺少列举网动态字段:%v", want)
	}
	values := map[string]string{
		"city_code": "108", "category_code": "103", "zone_id": "9", "leibie": "service.house",
		"contact_phone": "13800138000", "business_address": "测试地址",
	}
	if _, err := spec.NormalizeAccountConfig(values); err != nil {
		t.Fatalf("合法子类别 token 被拒:%v", err)
	}
	delete(values, "leibie")
	if _, err := spec.NormalizeAccountConfig(values); err != nil {
		t.Fatalf("无子类别控件的末级栏目应允许保存:%v", err)
	}
	values["leibie"] = "../login"
	if _, err := spec.NormalizeAccountConfig(values); err == nil {
		t.Fatal("非法子类别 token 应被保存入口拒绝")
	}
}

func TestNormalizeAccountConfigRejectsUnknownAndInvalidOption(t *testing.T) {
	spec, _ := Get("topnews")
	for _, key := range []string{"channel_id", "work_declaration", "cover_mode", "password"} {
		_, err := spec.NormalizeAccountConfig(map[string]string{key: "removed"})
		if err == nil || !strings.Contains(err.Error(), "不支持的发布参数") {
			t.Errorf("顶端新闻已移除参数 %q 应被拒,got %v", key, err)
		}
	}
}

func TestNormalizeAccountConfigRejectsDynamicPlaceholderValues(t *testing.T) {
	spec, _ := Get("taojianghu")
	for _, value := range []string{"0", "-1"} {
		_, err := spec.NormalizeAccountConfig(map[string]string{
			"topic_id": "122601", "category_code": value,
		})
		if err == nil || !strings.Contains(err.Error(), "值无效") {
			t.Errorf("淘江湖分类占位值 %q 应被拒,got %v", value, err)
		}
	}
}

func TestNormalizeAccountConfigSelectsAndDecode(t *testing.T) {
	spec, _ := Get("taojianghu")
	got, err := spec.NormalizeAccountConfig(map[string]string{
		"topic_id":      " 122601 ",
		"category_code": "fitment",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got["topic_id"] != "122601" || got["category_code"] != "fitment" {
		t.Fatalf("归一结果错误:%v", got)
	}
	raw, _ := json.Marshal(got)
	decoded := DecodeAccountConfig(raw)
	if decoded["topic_id"] != got["topic_id"] || decoded["category_code"] != got["category_code"] {
		t.Fatalf("decode 不一致:%v", decoded)
	}
}

func TestNormalizeAccountConfigRejectsNonNumericRouteCode(t *testing.T) {
	spec, _ := Get("taojianghu")
	_, err := spec.NormalizeAccountConfig(map[string]string{"topic_id": "../../login"})
	if err == nil || !strings.Contains(err.Error(), "只能填写数字") {
		t.Fatalf("topic_id 非数字应被拒,got %v", err)
	}
}
