package site

import "testing"

// TestCanonicalPagePath 锁定页面 path 的归一化契约,这是「新建 /about 页面却 404」那个 bug 的
// 回归护栏:写入侧(CreatePage/UpdatePage)与渲染侧(siterender.normalizeSubPath)必须共用本函数,
// 保证「存储态」与「查询态」永不漂移。核心不变量:末尾斜杠一律剥掉(根路径 "/" 除外)。
func TestCanonicalPagePath(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"root kept", "/", "/"},
		{"empty is root", "", "/"},
		{"plain kept", "/about", "/about"},
		{"trailing slash stripped", "/about/", "/about"},   // ← 本次 bug 的根因输入
		{"multi trailing slash stripped", "/about///", "/about"},
		{"nested trailing slash stripped", "/a/b/", "/a/b"},
		{"missing leading slash added", "about", "/about"},
		{"missing leading + trailing", "about/", "/about"},
		{"spaces trimmed", "  /about/  ", "/about"},
		{"only slashes fall back to root", "///", "/"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := CanonicalPagePath(c.in); got != c.want {
				t.Fatalf("CanonicalPagePath(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// TestCanonicalPagePathMatchesRenderLookup 断言「渲染侧剥末尾斜杠后的请求路径」与「写入侧归一后的
// 存储路径」对同一逻辑页面收敛到同一个 key —— 即带不带末尾斜杠的写入,都能被带不带末尾斜杠的请求命中。
func TestCanonicalPagePathMatchesRenderLookup(t *testing.T) {
	// 同一页面的各种输入写法,归一后必须相等。
	groups := [][]string{
		{"/about", "/about/", "about", "about/", "/about//"},
		{"/", "", "///"},
		{"/a/b", "/a/b/", "a/b/"},
	}
	for _, g := range groups {
		want := CanonicalPagePath(g[0])
		for _, in := range g[1:] {
			if got := CanonicalPagePath(in); got != want {
				t.Fatalf("CanonicalPagePath(%q) = %q, want %q (same page as %q)", in, got, want, g[0])
			}
		}
	}
}
