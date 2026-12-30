package site

import (
	"strings"
	"testing"

	domainsite "github.com/yuanxujie/geo-system/internal/domain/site"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// TestRender_HelloHero 验证 Engine 能加载模板 + 渲染 hero 区块,产物含主题色 + 标题文字。
func TestRender_HelloHero(t *testing.T) {
	eng, err := NewEngine()
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	st := &domainsite.Site{ID: 1, TenantID: 1, Slug: "demo", Name: "Demo Site"}
	page := &domainsite.Page{
		ID:     1,
		SiteID: 1,
		Path:   "/",
		Name:   "首页",
		Layout: []byte(`[
			{"type":"hero","props":{"title":"Hello World","subtitle":"by GEO","cta_label":"开始","cta_url":"#start"}},
			{"type":"cta","props":{"title":"准备好了吗?","button_label":"留资","button_url":"#contact"}},
			{"type":"unknown_block","props":{}}
		]`),
		SEOTitle: "Demo Page · GEO",
	}
	org := &tenant.Organization{
		ID:          1,
		Name:        "demo-org",
		DisplayName: "演示公司",
		Description: "我们做 AI 写作工具",
		Industry:    "SaaS",
	}

	html, err := eng.Render(RenderInput{Site: st, Page: page, Org: org})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	// 1. 标题必须出现在 <title>
	if !strings.Contains(html, "<title>Demo Page · GEO</title>") {
		t.Errorf("expected SEO title in <title>, got:\n%s", excerpt(html))
	}
	// 2. hero 区块的 title 必须出现
	if !strings.Contains(html, "Hello World") {
		t.Errorf("expected hero title in HTML")
	}
	// 3. cta 区块的 button 必须出现
	if !strings.Contains(html, "留资") {
		t.Errorf("expected cta button label in HTML")
	}
	// 4. 未知 block 不应该报错,而是渲染成注释
	if !strings.Contains(html, "unknown_block") || !strings.Contains(html, "<!--") {
		t.Errorf("expected unknown block to be rendered as HTML comment")
	}
	// 5. CSS Variables 必须被注入 :root
	if !strings.Contains(html, "--g-site-primary:") {
		t.Errorf("expected CSS variables in <style>:root{}")
	}
}

// TestRender_EmptyLayout 空 layout 也能渲染(只有 base 骨架)。
func TestRender_EmptyLayout(t *testing.T) {
	eng, err := NewEngine()
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	st := &domainsite.Site{ID: 1, Slug: "x", Name: "X"}
	page := &domainsite.Page{ID: 1, SiteID: 1, Path: "/", Name: "P", Layout: []byte("[]")}
	html, err := eng.Render(RenderInput{Site: st, Page: page})
	if err != nil {
		t.Fatalf("Render empty: %v", err)
	}
	if !strings.Contains(html, "<!DOCTYPE html>") {
		t.Errorf("expected base skeleton in HTML")
	}
}

// TestLoadTokens_Sanitize 验证 token 注入防护。
func TestLoadTokens_Sanitize(t *testing.T) {
	t.Run("inject </style>", func(t *testing.T) {
		raw := []byte(`{"primary":"#ff0000</style><script>alert(1)</script>"}`)
		tk := LoadTokens(raw)
		// 危险值应被拒,回退默认
		if !strings.HasPrefix(tk["primary"], "#3b82f6") {
			t.Errorf("expected primary fallback to default, got %q", tk["primary"])
		}
	})
	t.Run("multiline", func(t *testing.T) {
		raw := []byte("{\"primary\":\"#ff0000\\nbody{display:none}\"}")
		tk := LoadTokens(raw)
		if !strings.HasPrefix(tk["primary"], "#3b82f6") {
			t.Errorf("expected primary fallback, got %q", tk["primary"])
		}
	})
	t.Run("unknown key dropped", func(t *testing.T) {
		raw := []byte(`{"primary":"#abcdef","attacker":"haha"}`)
		tk := LoadTokens(raw)
		if tk["primary"] != "#abcdef" {
			t.Errorf("expected primary kept, got %q", tk["primary"])
		}
		if _, ok := tk["attacker"]; ok {
			t.Errorf("unknown token key should not be kept")
		}
	})
}

// TestRender_SchemaJSONLD 验证页面结构化数据(schema.org JSON-LD)被注入 <head>,
// 且非法/空时不注入、危险字符被转义。
func TestRender_SchemaJSONLD(t *testing.T) {
	eng, err := NewEngine()
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	st := &domainsite.Site{ID: 1, Slug: "x", Name: "X"}

	t.Run("valid injects ld+json", func(t *testing.T) {
		page := &domainsite.Page{ID: 1, SiteID: 1, Path: "/", Name: "P", Layout: []byte("[]"),
			SchemaJSONLD: []byte(`{"@context":"https://schema.org","@type":"Organization","name":"演示"}`)}
		html, err := eng.Render(RenderInput{Site: st, Page: page})
		if err != nil {
			t.Fatalf("Render: %v", err)
		}
		if !strings.Contains(html, `<script type="application/ld+json">`) {
			t.Errorf("expected ld+json script injected, got:\n%s", excerpt(html))
		}
		if !strings.Contains(html, `"@type":"Organization"`) {
			t.Errorf("expected schema content in output")
		}
	})

	t.Run("invalid json not injected", func(t *testing.T) {
		page := &domainsite.Page{ID: 1, SiteID: 1, Path: "/", Name: "P", Layout: []byte("[]"),
			SchemaJSONLD: []byte(`{not json`)}
		html, _ := eng.Render(RenderInput{Site: st, Page: page})
		if strings.Contains(html, "application/ld+json") {
			t.Errorf("invalid JSON-LD must not be injected")
		}
	})

	t.Run("script breakout escaped", func(t *testing.T) {
		// JSON 字符串里塞 </script> 注入尝试 → Go json.Marshal 把 < 转义成 <,不应原样出现。
		page := &domainsite.Page{ID: 1, SiteID: 1, Path: "/", Name: "P", Layout: []byte("[]"),
			SchemaJSONLD: []byte(`{"@context":"https://schema.org","name":"</script><script>alert(1)</script>"}`)}
		html, _ := eng.Render(RenderInput{Site: st, Page: page})
		if strings.Contains(html, "</script><script>alert(1)") {
			t.Errorf("script breakout must be escaped, got:\n%s", excerpt(html))
		}
	})
}

// TestRender_OverrideColors 验证扩展后的精选部位配色覆盖被注入区块 inline style。
func TestRender_OverrideColors(t *testing.T) {
	eng, err := NewEngine()
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	st := &domainsite.Site{ID: 1, Slug: "x", Name: "X"}
	page := &domainsite.Page{ID: 1, SiteID: 1, Path: "/", Name: "P", Layout: []byte(`[
		{"type":"cta","props":{"title":"T","button_label":"go","button_url":"#c",
			"_override_button_text":"#112233","_override_border":"#445566","_override_surface":"#778899"}}
	]`)}
	html, err := eng.Render(RenderInput{Site: st, Page: page})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	for _, want := range []string{"--g-site-primary-text: #112233", "--g-site-border: #445566", "--g-site-bg-subtle: #778899"} {
		if !strings.Contains(html, want) {
			t.Errorf("expected override CSS var %q in output, got:\n%s", want, excerpt(html))
		}
	}
}

// TestRender_ContactMap 验证「联系方式 + 地图」区块三条渲染分支:
//  1. 填了经纬度 → 渲染 Leaflet 容器 + 自托管 /cmap.js,坐标/地址进 data-*;
//  2. 只填了不可嵌入的 map_embed_url → 当图片但带 onerror 兜底(不再裸露 alt「位置地图」);
//  3. 都没填 → 占位提示;
//
// 并验证地址在 props.address 为空时回退到企业资料 Org.Address。
func TestRender_ContactMap(t *testing.T) {
	eng, err := NewEngine()
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	st := &domainsite.Site{ID: 1, Slug: "x", Name: "X"}
	org := &tenant.Organization{ID: 1, Name: "o", DisplayName: "演示公司", Address: "河北省保定市示例路 88 号"}

	render := func(props string) string {
		page := &domainsite.Page{ID: 1, SiteID: 1, Path: "/", Name: "P",
			Layout: []byte(`[{"type":"contact_map","props":` + props + `}]`)}
		html, err := eng.Render(RenderInput{Site: st, Page: page, Org: org})
		if err != nil {
			t.Fatalf("Render: %v", err)
		}
		return html
	}

	t.Run("lat/lng renders leaflet + cmap.js", func(t *testing.T) {
		html := render(`{"lat":"39.9042","lng":"116.4074","zoom":"16"}`)
		for _, want := range []string{
			`class="g-cmap__leaflet"`,
			`data-lat="39.9042"`,
			`data-lng="116.4074"`,
			`data-zoom="16"`,
			`src="/cmap.js"`,
		} {
			if !strings.Contains(html, want) {
				t.Errorf("expected %q in leaflet branch, got:\n%s", want, excerpt(html))
			}
		}
		// 地址(回退企业资料)应进 data-label 与左侧信息卡
		if !strings.Contains(html, "河北省保定市示例路 88 号") {
			t.Errorf("expected Org.Address fallback rendered")
		}
	})

	t.Run("non-embeddable map_embed_url has onerror fallback", func(t *testing.T) {
		html := render(`{"map_embed_url":"https://www.amap.com/place/abc"}`)
		if !strings.Contains(html, "onerror=") {
			t.Errorf("expected broken-image onerror fallback, got:\n%s", excerpt(html))
		}
		// 兜底提示存在(坏图时浏览器切到它),不再只剩 alt「位置地图」
		if !strings.Contains(html, "地图图片加载失败") {
			t.Errorf("expected img-fail placeholder text")
		}
	})

	t.Run("amap uri uses iframe", func(t *testing.T) {
		html := render(`{"map_embed_url":"https://uri.amap.com/marker?position=116,39"}`)
		if !strings.Contains(html, "<iframe") {
			t.Errorf("expected iframe for embeddable amap uri")
		}
	})

	t.Run("empty shows placeholder not broken image", func(t *testing.T) {
		html := render(`{}`)
		if !strings.Contains(html, "填写经纬度即显示内嵌地图") {
			t.Errorf("expected placeholder prompt, got:\n%s", excerpt(html))
		}
		if strings.Contains(html, "data-lat=") || strings.Contains(html, "/cmap.js") {
			t.Errorf("no leaflet container/script expected when lat/lng absent")
		}
	})
}

// TestRender_HeaderNavMobileMenu 验证顶部导航在有链接时渲染移动端汉堡菜单(纯 CSS checkbox-hack):
// 含开关 checkbox + 汉堡 label + :checked 展开规则;无链接时不渲染汉堡(空菜单无意义)。
func TestRender_HeaderNavMobileMenu(t *testing.T) {
	eng, err := NewEngine()
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	st := &domainsite.Site{ID: 1, Slug: "x", Name: "X"}
	org := &tenant.Organization{ID: 1, Name: "o", DisplayName: "演示公司"}

	render := func(props string) string {
		page := &domainsite.Page{ID: 1, SiteID: 1, Path: "/", Name: "P",
			Layout: []byte(`[{"type":"header_nav","props":` + props + `}]`)}
		html, err := eng.Render(RenderInput{Site: st, Page: page, Org: org})
		if err != nil {
			t.Fatalf("Render: %v", err)
		}
		return html
	}

	t.Run("with nav_links renders burger + toggle", func(t *testing.T) {
		html := render(`{"nav_links":[{"label":"首页","url":"/"},{"label":"关于","url":"#about"}]}`)
		for _, want := range []string{
			`class="g-nav__burger"`,
			`id="g-nav-toggle"`,
			`.g-nav__toggle:checked ~ .g-nav__links`, // 展开规则存在
			`@media (max-width: 768px)`,
			"首页", "关于",
		} {
			if !strings.Contains(html, want) {
				t.Errorf("header nav missing %q, got:\n%s", want, excerpt(html))
			}
		}
	})

	t.Run("no nav_links → no burger", func(t *testing.T) {
		html := render(`{}`)
		if strings.Contains(html, `class="g-nav__burger"`) {
			t.Errorf("empty nav should not render hamburger button element")
		}
	})
}

// TestRender_CardWrappers_NoDynamicTag 回归守卫:case_gallery / product_grid / news_list /
// course_list / jobs_list 这五个"整卡可点击"区块曾用动态标签名
// `<{{ if $link }}a ...{{ else }}div{{ end }} class=...>` 写卡片外层 —— Go html/template
// 把紧跟 `<` 的 action 当作不可静态确定的标签名,会把这个 `<` 转义成 `&lt;`,导致整段
// `<div class="g-case">` 以字面文本显示在页面上(线上 /s/al 标杆案例即此症)。
//
// 修复改为"拆分标签":`{{ if $link }}<a ...>{{ else }}<div ...>{{ end }} ... {{ if $link }}</a>{{ else }}</div>{{ end }}`,
// 两个分支都收敛到同一 HTML 上下文,标签名静态可见。
//
// 本测试对每个区块各渲染"有链接"+"无链接"两项,断言:
//   - 产物里不得出现任何被转义的外层标签(&lt;a / &lt;div / &lt;/a> / &lt;/div>);
//   - 有链接项渲染成真实 <a href=...>;无链接项渲染成真实 <div class=...>;
//   - 带封面项的 <img alt> 取到当前项标题(此前误用根 $ 取不到字段,alt 恒空)。
func TestRender_CardWrappers_NoDynamicTag(t *testing.T) {
	eng, err := NewEngine()
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	st := &domainsite.Site{ID: 1, Slug: "x", Name: "X"}

	cases := []struct {
		name       string
		layout     string
		linkOpen   string // 有链接项应出现的真实 <a> 外层
		divOpen    string // 无链接项应出现的真实 <div> 外层
		wantAlt    string // 带封面项 <img> 的 alt 应等于当前项标题
	}{
		{
			name:     "case_gallery",
			layout:   `[{"type":"case_gallery","props":{"items":[{"title":"案例一","cover":"/img/a.jpg","link":"/c/1"},{"title":"案例二"}]}}]`,
			linkOpen: `<a href="/c/1" class="g-case">`,
			divOpen:  `<div class="g-case">`,
			wantAlt:  `alt="案例一"`,
		},
		{
			name:     "product_grid",
			layout:   `[{"type":"product_grid","props":{"products":[{"name":"商品甲","price":"99","cover":"/img/p.jpg","link":"/p/1"},{"name":"商品乙","price":"88"}]}}]`,
			linkOpen: `<a href="/p/1" class="g-prod__card">`,
			divOpen:  `<div class="g-prod__card">`,
			wantAlt:  `alt="商品甲"`,
		},
		{
			name:     "news_list",
			layout:   `[{"type":"news_list","props":{"items":[{"title":"动态甲","cover":"/img/n.jpg","link":"/n/1"},{"title":"动态乙"}]}}]`,
			linkOpen: `<a href="/n/1" class="g-news__item">`,
			divOpen:  `<div class="g-news__item">`,
			wantAlt:  `alt="动态甲"`,
		},
		{
			name:     "course_list",
			layout:   `[{"type":"course_list","props":{"courses":[{"name":"课程甲","image":"/img/c.jpg","cta_url":"/k/1"},{"name":"课程乙"}]}}]`,
			linkOpen: `<a href="/k/1" class="g-courses__item">`,
			divOpen:  `<div class="g-courses__item">`,
			wantAlt:  `alt="课程甲"`,
		},
		{
			name:     "jobs_list",
			layout:   `[{"type":"jobs_list","props":{"jobs":[{"position":"岗位甲","link":"https://x.com/j"},{"position":"岗位乙"}]}}]`,
			linkOpen: `<a href="https://x.com/j" target="_blank" rel="noopener" class="g-jobs__item">`,
			divOpen:  `<div class="g-jobs__item">`,
			wantAlt:  "", // jobs 无封面
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page := &domainsite.Page{ID: 1, SiteID: 1, Path: "/", Name: "P", Layout: []byte(tc.layout)}
			html, err := eng.Render(RenderInput{Site: st, Page: page})
			if err != nil {
				t.Fatalf("Render: %v", err)
			}
			// 任何被转义的外层标签都说明动态标签名 bug 复发
			for _, bad := range []string{"&lt;a ", "&lt;div ", "&lt;/a>", "&lt;/div>"} {
				if strings.Contains(html, bad) {
					t.Errorf("found escaped wrapper %q (dynamic-tag-name bug regressed), got:\n%s", bad, excerpt(html))
				}
			}
			if !strings.Contains(html, tc.linkOpen) {
				t.Errorf("expected real anchor wrapper %q, got:\n%s", tc.linkOpen, excerpt(html))
			}
			if !strings.Contains(html, tc.divOpen) {
				t.Errorf("expected real div wrapper %q, got:\n%s", tc.divOpen, excerpt(html))
			}
			if tc.wantAlt != "" && !strings.Contains(html, tc.wantAlt) {
				t.Errorf("expected img %q (item title), got:\n%s", tc.wantAlt, excerpt(html))
			}
		})
	}
}

// TestRender_AuditFixes 锁住一批审查发现的修复(回归守卫):
//   - video_section 的 inline aspect-ratio 不再被 CSS 过滤成 ZgotmplZ;
//   - contact_form 选 with_map 但没填地图 URL → 降级 default 不再两列空半屏;
//   - feature_grid 的 icon 取站内相对路径时当图片而非文字;
//   - footer 链接缺 url → 不再产出 <nil> 死链;
//   - integrations_grid / award_showcase 缺 logo → 不再输出空 src 的 <img>;
//   - menu_showcase 菜品图 alt 取到菜名(此前误用根 $ 恒空)。
func TestRender_AuditFixes(t *testing.T) {
	eng, err := NewEngine()
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	st := &domainsite.Site{ID: 1, Slug: "x", Name: "X"}
	render := func(layout string) string {
		page := &domainsite.Page{ID: 1, SiteID: 1, Path: "/", Name: "P", Layout: []byte(layout)}
		html, err := eng.Render(RenderInput{Site: st, Page: page})
		if err != nil {
			t.Fatalf("Render: %v", err)
		}
		return html
	}

	t.Run("video_section aspect-ratio not ZgotmplZ", func(t *testing.T) {
		html := render(`[{"type":"video_section","props":{"video_url":"https://www.youtube.com/embed/abc"}}]`)
		if strings.Contains(html, "ZgotmplZ") {
			t.Errorf("aspect-ratio was filtered to ZgotmplZ:\n%s", excerpt(html))
		}
		if !strings.Contains(html, "aspect-ratio: 16 / 9") {
			t.Errorf("expected safe 'aspect-ratio: 16 / 9' in inline style")
		}
	})

	t.Run("contact_form with_map without url degrades to default", func(t *testing.T) {
		html := render(`[{"type":"contact_form","variant":"with_map","props":{}}]`)
		// 注意:模板 <style> 里有 `.g-form--with_map ...` CSS 规则,不能裸搜 "g-form--with_map";
		// 只断言 section 标签上的 class(降级后应是 g-form--default,而非 with_map)。
		if strings.Contains(html, `class="g-form g-form--with_map"`) {
			t.Errorf("with_map without map_embed_url should degrade section class, got:\n%s", excerpt(html))
		}
		if !strings.Contains(html, `class="g-form g-form--default"`) {
			t.Errorf("expected degraded section class g-form--default")
		}
	})

	t.Run("feature_grid relative icon renders as img", func(t *testing.T) {
		html := render(`[{"type":"feature_grid","props":{"features":[{"icon":"/img/i.png","title":"特性A"}]}}]`)
		if !strings.Contains(html, `<img src="/img/i.png"`) {
			t.Errorf("relative-path icon should render as <img>, got:\n%s", excerpt(html))
		}
	})

	t.Run("footer link without url has no nil deadlink", func(t *testing.T) {
		html := render(`[{"type":"footer","props":{"columns":[{"title":"导航","links":[{"label":"关于我们"}]}]}}]`)
		for _, bad := range []string{"<nil>", "%3cnil%3e", "%3Cnil%3E"} {
			if strings.Contains(html, bad) {
				t.Errorf("footer link without url leaked %q:\n%s", bad, excerpt(html))
			}
		}
		if !strings.Contains(html, "关于我们") {
			t.Errorf("expected label text still rendered")
		}
	})

	t.Run("integrations_grid missing logo has no empty img src", func(t *testing.T) {
		html := render(`[{"type":"integrations_grid","props":{"integrations":[{"name":"伙伴A"}]}}]`)
		if strings.Contains(html, `src=""`) {
			t.Errorf("missing logo produced empty <img src=\"\">:\n%s", excerpt(html))
		}
	})

	t.Run("award_showcase missing logo has no empty img src", func(t *testing.T) {
		html := render(`[{"type":"award_showcase","props":{"items":[{"quote":"很好","source":"36氪"}]}}]`)
		if strings.Contains(html, `src=""`) {
			t.Errorf("missing logo produced empty <img src=\"\">:\n%s", excerpt(html))
		}
	})

	t.Run("menu_showcase image alt is dish name", func(t *testing.T) {
		html := render(`[{"type":"menu_showcase","props":{"categories":[{"name":"招牌","items":[{"name":"招牌菜","image":"/img/d.jpg"}]}]}}]`)
		if !strings.Contains(html, `alt="招牌菜"`) {
			t.Errorf("menu image alt should be dish name, got:\n%s", excerpt(html))
		}
	})
}

func excerpt(s string) string {
	if len(s) > 600 {
		return s[:600] + "..."
	}
	return s
}
