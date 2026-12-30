package metric

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNaturalSearchReportVoucherRendersMarkdownWithoutSharingBrowserLink(t *testing.T) {
	q := &Query{
		PlatformCode: "deepseek",
		ResponseText: "## 推荐\n\n- **第一项**\n- [资料](https://example.com/article)\n\n| 名称 | 排名 |\n| --- | --- |\n| 甲 | 1 |",
		ShareURL:     "https://chat.example/share/1",
		Citations: json.RawMessage(`[
			{"title":"安全资料","link":"https://example.com/source"},
			{"title":"危险资料","link":"javascript:alert(1)"}
		]`),
	}
	view := naturalSearchReportVoucher(q, "测试问题")
	if view.Question != "测试问题" || view.PlatformName != "DeepSeek" {
		t.Fatalf("voucher projection = %+v", view)
	}
	for _, want := range []string{"<h2>", "<ul>", "<strong>", "<table>"} {
		if !strings.Contains(view.ResponseHTML, want) {
			t.Fatalf("rendered markdown missing %q: %s", want, view.ResponseHTML)
		}
	}
	if len(view.Citations) != 1 || view.Citations[0].Link != "https://example.com/source" {
		t.Fatalf("unsafe citation was exposed: %+v", view.Citations)
	}
}

func TestSearchReportVoucherJSONExcludesBrowserAndTimeFields(t *testing.T) {
	encoded, err := json.Marshal(SearchReportVoucher{Question: "问题", ResponseHTML: "<p>回答</p>"})
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{
		"share_url", "official_url", "screenshot_path", "account_id", "captured_at", "completed_at",
		"natural_response_text", "guidance_prompt",
	} {
		if strings.Contains(string(encoded), `"`+forbidden+`"`) {
			t.Fatalf("voucher exposed %s: %s", forbidden, encoded)
		}
	}
}
