package articletext

import "testing"

func TestVisibleCount(t *testing.T) {
	md := "# 主标题不计\n\n## 小节\n\n正文 **加粗** [链接文字](https://example.com)。\n\n![配图](inline://1)\n\n```go\nfmt.Println(\"好\")\n```"
	// 小节(2) + 正文(2) + 加粗(2) + 链接文字(4) + 。(1) + code(16) = 27.
	if got := VisibleCount(md); got != 27 {
		t.Fatalf("VisibleCount()=%d want 27", got)
	}
}

func TestBillingUnits(t *testing.T) {
	for _, tc := range []struct {
		n, want int
	}{
		{1, 1}, {5000, 1}, {5001, 2}, {10000, 2}, {10001, 3},
	} {
		if got := BillingUnits(string(make([]byte, tc.n))); got != tc.want {
			t.Fatalf("BillingUnits(%d)=%d want %d", tc.n, got, tc.want)
		}
	}
	if got := MarkdownCount("# 标题\n\n正文"); got != 5 {
		t.Fatalf("MarkdownCount()=%d want 5", got)
	}
}
