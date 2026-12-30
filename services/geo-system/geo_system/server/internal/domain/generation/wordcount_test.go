package generation

import "testing"

// TestNormalizeWordCountRange 钉住「生成字数」自由输入的规整规则:
// 兼容单值(±10% 派生区间)/区间(校正保留)/空与非法(回落默认),并钳制越界,
// 确保前端改成手动数字输入后,任何输入都不会把脏字符串/越界数注入 LLM prompt。
func TestNormalizeWordCountRange(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"空回落默认", "", DefaultWordCountRange},
		{"纯空格回落默认", "   ", DefaultWordCountRange},
		{"单值派生±10%", "1800", "1620-1980"},
		{"单值去空格", "  2000 ", "1800-2200"},
		{"区间原样保留", "1500-2000", "1500-2000"},
		{"区间高低颠倒自动交换", "2000-1500", "1500-2000"},
		{"全角波浪号分隔", "1500～2000", "1500-2000"},
		{"中文破折号分隔", "1500–2000", "1500-2000"},
		{"单值过小钳到下限", "100", "200-220"},
		// 上限 30000(3万字,单次生成):单值 999999 → clamp 30000 → ±10% 派生并再钳上限。
		{"单值过大钳到上限", "999999", "27000-30000"},
		{"区间越界双向钳制", "50-99999", "200-30000"},
		{"非数字回落默认", "约三千字", DefaultWordCountRange},
		{"零回落默认", "0", DefaultWordCountRange},
		{"负数回落默认", "-500", DefaultWordCountRange},
		{"残缺区间回落默认", "1500-", DefaultWordCountRange},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := normalizeWordCountRange(c.in); got != c.want {
				t.Errorf("normalizeWordCountRange(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}
