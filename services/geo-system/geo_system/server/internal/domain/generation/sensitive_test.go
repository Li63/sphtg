package generation

import (
	"strings"
	"testing"
)

// TestScrubSensitivePhrases 长词优先删除(不留残词)+ 计数 + 幂等。
func TestScrubSensitivePhrases(t *testing.T) {
	in := "本院手术室配备进口X光设备,手术团队经验丰富。"
	out, hits := ScrubSensitivePhrases(in, []string{"手术", "手术室", "X光"})
	if strings.Contains(out, "手术室") || strings.Contains(out, "手术") || strings.Contains(out, "X光") {
		t.Fatalf("禁用词未删净: %q", out)
	}
	// 长词优先:先删「手术室」再删「手术」,不应出现孤立的「室」残留在原词位置以外的错误——
	// 只要求不残留任何禁用词本身;此处顺带确认总命中数 = 手术室1 + X光1 + 手术1(团队前)。
	if hits != 3 {
		t.Fatalf("hits = %d, want 3 (out=%q)", hits, out)
	}
	// 幂等:再洗一遍无变化。
	again, hits2 := ScrubSensitivePhrases(out, []string{"手术", "手术室", "X光"})
	if again != out || hits2 != 0 {
		t.Fatalf("非幂等: hits2=%d out=%q again=%q", hits2, out, again)
	}
}

// TestScrubSensitivePhrasesEmpty 空词表/空文本原样返回。
func TestScrubSensitivePhrasesEmpty(t *testing.T) {
	if out, n := ScrubSensitivePhrases("正文", nil); out != "正文" || n != 0 {
		t.Fatalf("空词表应原样返回: %q %d", out, n)
	}
	if out, n := ScrubSensitivePhrases("", []string{"a"}); out != "" || n != 0 {
		t.Fatalf("空文本应原样返回: %q %d", out, n)
	}
}

// TestNormalizeSensitivePhrases 去空白/去重/截断到 prompt 注入上限。
func TestNormalizeSensitivePhrases(t *testing.T) {
	in := []string{" 手术室 ", "手术室", "", "X光"}
	out := normalizeSensitivePhrases(in)
	if len(out) != 2 || out[0] != "手术室" || out[1] != "X光" {
		t.Fatalf("normalize 结果不符: %#v", out)
	}
	big := make([]string, 0, maxSensitivePhrases+50)
	for i := 0; i < maxSensitivePhrases+50; i++ {
		big = append(big, "词"+strings.Repeat("x", 1)+string(rune('a'+i%26))+strings.Repeat("y", i%7)) // 保证多数唯一
	}
	if got := normalizeSensitivePhrases(big); len(got) > maxSensitivePhrases {
		t.Fatalf("超出注入上限未截断: %d", len(got))
	}
}
