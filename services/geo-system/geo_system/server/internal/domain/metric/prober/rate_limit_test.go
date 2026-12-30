package prober

import "testing"

// TestIsRateLimitText 锁定限流提示识别(与 Python prober.common.is_rate_limit_text 逐字对齐)。
// 命门:① 真实限流短提示要命中，供 Ask 在已派发边界折叠为 ErrUnknown 终态；
// ② 长正常答案即便偶含「服务繁忙」等词也绝不误判(限流提示一律很短,超
// rateLimitMaxLen rune 即视为正常答案)。
func TestIsRateLimitText(t *testing.T) {
	longBusy := "服务繁忙时段我们建议错峰使用。"
	for range 6 {
		longBusy += "这是一段足够长的正常回答内容用来测试不会被误判为限流。"
	}
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"z_ai限流", "当前模型使用人数较多，请稍后再试或切换到其他模型。", true},
		{"kimi限流", "不好意思，刚刚和Kimi聊的人太多了。Kimi有点累了，可以晚点再问我一遍。高峰期算力不足，请耐心等待，或前往升级", true},
		{"通用繁忙", "系统繁忙，请稍后重试。", true},
		{"正常短答", "我是豆包，很高兴认识你。", false},
		{"长答含繁忙词", longBusy, false}, // > rateLimitMaxLen rune,绝不误判
		{"空", "", false},
		{"纯空白", "   \n\t ", false},
	}
	for _, c := range cases {
		if got := IsRateLimitText(c.text); got != c.want {
			t.Errorf("%s: IsRateLimitText(%q)=%v, 期望 %v", c.name, c.text, got, c.want)
		}
	}
}
