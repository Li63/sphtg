package browserkit

import (
	"strings"
	"testing"
)

func TestRenderMarkdownToHTML_GFMTable(t *testing.T) {
	markdown := `| 对比维度 | 公开案例 |
| :--- | ---: |
| 制造主体 | **四川德阳** |`
	got := RenderMarkdownToHTML(markdown)
	for _, want := range []string{
		"<table>", "<thead>", "<tbody>", "<th", "<td", "制造主体", "<strong>四川德阳</strong>",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("GFM 表格缺少 %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "| :--- |") {
		t.Fatalf("GFM 分隔行泄漏到 HTML:\n%s", got)
	}
}
