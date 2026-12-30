package site

import "testing"

// TestSanitizeSlug 锁定站点 slug 的清洗/校验契约:
//   - 自愈最常见的误填:把整段路径 /s/al(输入框带「/s/」前缀提示导致)修正为 al;
//   - 去首尾斜杠、小写、去空白;
//   - 含内部斜杠、空、非法字符一律报错(绝不静默改成另一个 slug)。
// 这是「官网链接畸形成 /s//s/al/、官网 404」那个 bug 的回归护栏。
func TestSanitizeSlug(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{"plain ok", "al", "al", false},
		{"uppercase lowered", "AL", "al", false},
		{"trim spaces", "  shop  ", "shop", false},
		{"with hyphen and digits", "my-shop-2026", "my-shop-2026", false},
		{"heal pasted /s/ prefix", "/s/al", "al", false},      // ← 本次 bug 的根因输入
		{"heal pasted s/ prefix no leading slash", "s/al", "al", false},
		{"heal trailing slash", "al/", "al", false},
		{"heal surrounding slashes", "/al/", "al", false},
		{"empty rejected", "", "", true},
		{"only slashes rejected", "///", "", true},
		{"inner slash rejected", "a/b/c", "", true},
		{"space inside rejected", "a b", "", true},
		{"underscore rejected", "a_b", "", true},
		{"leading hyphen rejected", "-al", "", true},
		{"non-ascii rejected", "公司", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := sanitizeSlug(c.in)
			if c.wantErr {
				if err == nil {
					t.Fatalf("sanitizeSlug(%q) = %q, want error", c.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("sanitizeSlug(%q) unexpected error: %v", c.in, err)
			}
			if got != c.want {
				t.Fatalf("sanitizeSlug(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}
