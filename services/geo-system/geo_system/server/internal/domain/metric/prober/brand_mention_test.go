package prober

import (
	"testing"

	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

func TestAnalyzeBrandMentionWordBoundaryAndRuneOffset(t *testing.T) {
	// ASCII 短词不得在英文单词内部误命中
	if hit, offset := AnalyzeBrandMention("Please wait a moment for details.", []string{"ai"}); hit || offset != 0 {
		t.Fatalf("expected no match inside 'wait', got hit=%v offset=%d", hit, offset)
	}

	// 标点/中文边界外的独立 ASCII 品牌正常命中，且返回 1-based Unicode 字符偏移（与 Python 侧对齐）
	hit, offset := AnalyzeBrandMention("推荐访问 z.ai 体验服务。", []string{"ai"})
	if !hit || offset != 8 {
		t.Fatalf("expected match at 1-based rune offset 8, got hit=%v offset=%d", hit, offset)
	}

	// 中文品牌返回 1-based rune 偏移而非 UTF-8 字节偏移（"前缀" 占 2 个字符而非 6 字节）
	hitCN, offsetCN := AnalyzeBrandMention("前缀企来客科技服务很好", []string{"企来客"})
	if !hitCN || offsetCN != 3 {
		t.Fatalf("expected Chinese match at 1-based rune offset 3, got hit=%v offset=%d", hitCN, offsetCN)
	}
}

func TestFromPyCookieBundleNormalizesPartitionKey(t *testing.T) {
	raw := pybrowser.CookieBundle{
		SchemaVersion: 2,
		Domain:        "www.doubao.com",
		Extra:         map[string]string{"fingerprint_seed": "1234567890"},
		Cookies: []pybrowser.Cookie{
			{Name: "str_pk", Value: "v1", Domain: ".doubao.com", PartitionKey: "https://doubao.com"},
			{Name: "map_pk", Value: "v2", Domain: ".doubao.com", PartitionKey: map[string]any{"topLevelSite": "https://www.doubao.com"}},
			{Name: "nil_pk", Value: "v3", Domain: ".doubao.com", PartitionKey: nil},
		},
	}
	got := fromPyCookieBundle(raw)
	if len(got.Cookies) != 3 {
		t.Fatalf("expected 3 cookies, got %d", len(got.Cookies))
	}
	if got.Cookies[0].PartitionKey != "https://doubao.com" {
		t.Fatalf("string partitionKey mismatch: %q", got.Cookies[0].PartitionKey)
	}
	if got.Cookies[1].PartitionKey != "https://www.doubao.com" {
		t.Fatalf("CDP map partitionKey mismatch: %q", got.Cookies[1].PartitionKey)
	}
	if got.Cookies[2].PartitionKey != "" {
		t.Fatalf("nil partitionKey expected empty string, got %q", got.Cookies[2].PartitionKey)
	}
	if got.Extra["fingerprint_seed"] != "1234567890" {
		t.Fatalf("expected fingerprint_seed preserved, got %+v", got.Extra)
	}
}
