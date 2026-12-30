package metric

import "testing"

func TestPlatformDisplayNameCoversGuidedSnapshotPlatforms(t *testing.T) {
	tests := map[string]string{
		"doubao":          "豆包",
		"deepseek":        "DeepSeek",
		"qianwen":         "通义千问",
		"tencent_yuanbao": "腾讯元宝",
		"kimi":            "Kimi",
		"wenxin":          "文心一言",
		"z_ai":            "Z.ai",
		"nano_ai":         "纳米 AI",
	}
	for code, want := range tests {
		t.Run(code, func(t *testing.T) {
			if got := platformDisplayName(code); got != want {
				t.Fatalf("platformDisplayName(%q) = %q, want %q", code, got, want)
			}
			if got := platformColor(code); got == "" {
				t.Fatalf("platformColor(%q) is empty", code)
			}
		})
	}
}
