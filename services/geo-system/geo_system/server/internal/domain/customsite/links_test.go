package customsite

import (
	"encoding/json"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestArticleLinkConfirmedOnly(t *testing.T) {
	const target = "https://city.example.org/article/post.html?src=site"
	for _, tc := range []struct {
		status, address, extra, want string
		preview                      bool
	}{
		{"success", target, "", target, false},
		{"pending", target, "", "", false},
		{"running", target, "", "", false},
		{"failed", target, "", "", false},
		{"success", "javascript:alert(1)", "", "", false},
		{"success", "https://user@example.org/share", "", "", false},
		{"success", "/preview/missing-host", "", "", false},
		{"success", "", `{"cluster":{"environment":"production","status":"success","publishedUrl":"` + target + `"}}`, target, false},
		{"success", target, `{"cluster":{"environment":"preview"}}`, target, true},
	} {
		got := articleLink(publish.Record{Status: tc.status, PublishedURL: tc.address, Extra: json.RawMessage(tc.extra)})
		if got.PublishedURL != tc.want || got.Preview != tc.preview {
			t.Errorf("case %+v got %+v", tc, got)
		}
	}
}
