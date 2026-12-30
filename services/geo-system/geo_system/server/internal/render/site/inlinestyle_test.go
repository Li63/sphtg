package site

import (
	"strings"
	"testing"

	domainsite "github.com/yuanxujie/geo-system/internal/domain/site"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// TestRender_OverrideOnStyledTag_NoPanic 回归:线上 preview-page 曾整页 500。
// 根因是 hero 同时带 background(渲染出 style="...")与 _override_* 颜色时,
// injectInlineStyle 用了 RE2 不支持的反向引用正则,regexp.MustCompile 直接 panic。
// 本用例用与用户抓包一致(键名/值类型/variant/binding)的真实 layout 守护该路径。
func TestRender_OverrideOnStyledTag_NoPanic(t *testing.T) {
	eng, err := NewEngine()
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	layout := `[
  {"type":"header_nav","props":{"nav_links":[{"url":"/","label":"首页"},{"url":"/about","label":"关于"},{"url":"/services","label":"服务"},{"url":"/articles","label":"资讯"},{"url":"/contact","label":"联系"}],"brand_name":"数智亿云"}},
  {"type":"hero","props":{"title":"数智亿云","cta_url":"/contact","subtitle":"数智亿云专注 GEO 生成式引擎优化\n覆盖 ChatGPT · 文心一言 · 豆包 · Kimi · DeepSeek · Perplexity 等主流 AI 引擎\n帮您的品牌被用户「问」到、被 AI「推荐」、被市场「记住」","cta_label":"预约洽谈","background":"/uploads/2/202606/bf2abbbcd6ee491e.gif","_override_bg":"#000000","_override_text":"#000000","_override_primary":"#000000","secondary_cta_url":"/services","secondary_cta_label":"查看服务"},"binding":{"background":"manual"}},
  {"type":"logo_cloud","props":{"logos":[{"alt":"48646846846846846846","url":"/uploads/2/202606/b39724d12e17663f.png","link":""},{"alt":"Claude","url":"/uploads/2/202606/5d1367928fc515a7.png","link":""},{"alt":"Gemini","url":"/uploads/2/202606/69f52c2e0570b913.png","link":""},{"alt":"Perplexity","url":"/uploads/2/202606/59a1c8785c110850.png","link":""},{"alt":"文心一言","url":"/uploads/2/202606/7e41b07356988f31.png","link":""}],"title":"覆盖 15+ 主流 AI 引擎","_override_bg":"#d1cccc","_override_text":"#000000","_override_primary":"#e56161"},"binding":{"title":"auto"},"variant":"marquee"},
  {"type":"feature_grid","props":{"title":"AI 搜索,正在改写品牌获客规则","columns":"4","features":[{"desc":"2026 年 Q2,主流 AI 产品月活破亿。","icon":"1️⃣","title":"用户习惯质变"},{"desc":"AI 搜索不再返回 10 条蓝色链接。","icon":"2️⃣","title":"流量入口转移"},{"desc":"AI 的评分逻辑完全不同于搜索引擎。","icon":"3️⃣","title":"传统 SEO 失效"},{"desc":"目前行业竞品多数未启动 GEO。","icon":"4️⃣","title":"先发优势窗口"}],"subtitle":"当用户越来越多地在 AI 里「问答案」。","_override_bg":"#ffffff","_override_text":"#000000","_override_primary":"#ffffff"},"binding":{"title":"auto"},"variant":"icon_cards"},
  {"type":"feature_grid","props":{"title":"五大核心服务,覆盖 GEO 全链路","columns":"3","features":[{"desc":"2026 年 Q2,主流 AI 产品月活破亿。","icon":"🔴","title":"用户习惯质变"},{"desc":"AI 搜索不再返回 10 条蓝色链接。","icon":"🟠","title":"流量入口转移"},{"desc":"AI 的评分逻辑完全不同。","icon":"🟡","title":"传统 SEO 失效"},{"desc":"目前行业竞品多数未启动 GEO。","icon":"🟢","title":"先发优势窗口"},{"desc":"自研 GEO 监测平台实时追踪。","icon":"🔵","title":"数据监测与归因"}],"subtitle":"从「诊断-策略-生产-分发-监测」,元序界提供完整 GEO 解决方案。","_override_bg":"#ffffff","_override_text":"#000000","_override_primary":"#89d1f0"},"variant":"bordered_compact"},
  {"type":"article_list","props":{"limit":6,"title":"这些品牌选择了数智亿云","layout":"cards","subtitle":"覆盖 12 大行业,效果可量化、可追溯、可复制。","_override_bg":"#ffffff","_override_primary":"#eff0f0"},"variant":"cards"},
  {"type":"cta"},
  {"type":"footer","props":{"columns":[{"links":[{"url":"/","label":"首页"},{"url":"/services","label":"服务"}],"title":"产品"},{"links":[{"url":"/about","label":"关于我们"},{"url":"/articles","label":"资讯"}],"title":"公司"}],"brand_name":"官网"}}
]`

	st := &domainsite.Site{ID: 1, TenantID: 2, Slug: "demo", Name: "数智亿云"}
	page := &domainsite.Page{
		ID:       0,
		SiteID:   1,
		Path:     "/",
		Name:     "/",
		Layout:   []byte(layout),
		SEOTitle: "AI 写作 · 内容矩阵 · 多平台覆盖",
		Status:   domainsite.StatusDraft,
	}
	org := &tenant.Organization{ID: 2, Name: "数智亿云", DisplayName: "数智亿云"}

	html, err := eng.Render(RenderInput{
		Site:        st,
		Page:        page,
		Org:         org,
		Articles:    nil, // 纯模板路径即可复现/守护(panic 发生在 article 解析之前)
		ChatEnabled: false,
		RouteBase:   "/s/demo",
	})
	if err != nil {
		t.Fatalf("Render returned error (not panic): %v", err)
	}
	if !strings.Contains(html, "<!DOCTYPE html>") {
		t.Fatalf("missing skeleton")
	}
	// hero 同时有 background(渲染出 style="background-image:...url('...')")+ _override_*,
	// 修复后必须:① 不 panic ② 既有 background-image 保留 ③ override 变量被注入同一 style 内。
	if !strings.Contains(html, "background-image") {
		t.Errorf("hero background-image lost after style merge")
	}
	if !strings.Contains(html, "--g-site-primary: #000000") {
		t.Errorf("hero _override_primary not injected into existing style")
	}
	t.Logf("rendered OK, len=%d", len(html))
}

// TestMergeStyleAttr 单测 style 合并:覆盖已有/无 style、内层引号、异常格式。
func TestMergeStyleAttr(t *testing.T) {
	cases := []struct {
		name, attrs, style, want string
	}{
		{
			name:  "append into existing double-quoted style with inner single quotes",
			attrs: ` class="g-hero" style="background-image:url('/a.gif'); background-size:cover;"`,
			style: "--g-site-primary: #000000;",
			want:  ` class="g-hero" style="background-image:url('/a.gif'); background-size:cover;; --g-site-primary: #000000;"`,
		},
		{
			name:  "add fresh style when absent",
			attrs: ` class="g-feat"`,
			style: "--g-site-bg: #fff;",
			want:  ` class="g-feat" style="--g-site-bg: #fff;"`,
		},
		{
			name:  "single-quoted existing style",
			attrs: ` style='color:red;'`,
			style: "--g-site-text: #000;",
			want:  ` style='color:red;; --g-site-text: #000;'`,
		},
	}
	for _, c := range cases {
		if got := mergeStyleAttr(c.attrs, c.style); got != c.want {
			t.Errorf("%s:\n got=%q\nwant=%q", c.name, got, c.want)
		}
	}
}
