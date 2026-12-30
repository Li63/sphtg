// article.go 站点文章详情页渲染 + markdown → HTML 净化 + JSON-LD 结构化数据。
//
// 设计:
//   - markdown 转 HTML 用 blackfriday-style 极简实现(项目要避免引入大依赖,这里只支持
//     最常见 markdown 子集:H1-H4 / 段落 / 列表 / 代码块 / 引用 / 链接 / 强调);若未来需要
//     完整支持,可换 github.com/yuukivpr/gomarkdown 等库
//   - 输出经过 bluemonday 风格的白名单 sanitize,因为内容可能来自 LLM(虽然受信但仍保守)
//   - JSON-LD Article schema 注入 head,提升被搜索引擎/GEO 引擎收录的可能
package site

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"regexp"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	domainsite "github.com/yuanxujie/geo-system/internal/domain/site"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// ArticleView 渲染时传给文章模板的视图模型。
type ArticleView struct {
	ID          int64
	Title       string
	Slug        string
	Summary     string
	CoverURL    string
	ContentHTML template.HTML
	CreatedAt   string
	URL         string
	Keywords    []string
}

// ArticleRenderInput 文章详情页渲染入参。
type ArticleRenderInput struct {
	Site    *domainsite.Site
	Theme   *domainsite.Theme
	Org     *tenant.Organization
	Article *article.Article
	// HeaderBlock / CTABlock 是可选的"区块包裹":站点想在文章顶部加导航、底部加 CTA。
	// nil 时不渲染。
	HeaderBlock *domainsite.BlockNode
	CTABlock    *domainsite.BlockNode
	// RouteBase 与 RenderInput.RouteBase 语义一致 — header/cta 区块里的链接(品牌名 / 导航项)
	// 需要它来正确指向"站点首页 /s/{slug}/" 而不是平台根 "/"
	RouteBase string
	// RelatedArticles 由上层(siterender handler)预先解析:同 collection / 同 tags 的近邻文章。
	// nil 或空时模板"相关文章"栏不展示。已经是渲染就绪的 ArticleSummary,可直接列表化。
	RelatedArticles []ArticleSummary
	// Filing 页脚备案(与 RenderInput.Filing 同义),文章详情页同样按访问域名归属展示。
	Filing *Filing
}

// ArticleLayoutCode 文章页布局变体。
//
// 与 site.Settings.article_layout 一一对应;读取与兜底见 readArticleLayout。
type ArticleLayoutCode string

const (
	ArticleLayoutNarrow       ArticleLayoutCode = "narrow"        // 760px 单栏(默认,通用)
	ArticleLayoutWide         ArticleLayoutCode = "wide"          // 1080px 单栏 + 全宽封面
	ArticleLayoutSidebarRight ArticleLayoutCode = "sidebar_right" // 正文 + 右侧栏(TOC / 相关)
	ArticleLayoutMagazine     ArticleLayoutCode = "magazine"      // 杂志:大封面铺顶 + 标题盖图
	ArticleLayoutCardStack    ArticleLayoutCode = "card_stack"    // 卡片堆叠
)

// HeadingItem 用于 sidebar_right layout 自动生成的 TOC 项。
type HeadingItem struct {
	Level  int    // 2 / 3
	Text   string // 标题文字
	Anchor string // <h2 id="xxx"> 锚点
}

// RenderArticle 渲染单篇文章详情页为 HTML。
//
// 入参里的 layout / RelatedArticles 是可选的:都没传则按 narrow + 不展示相关文章兜底。
func (e *Engine) RenderArticle(in ArticleRenderInput) (string, error) {
	if in.Site == nil || in.Article == nil {
		return "", fmt.Errorf("site and article required")
	}

	// markdown → HTML(本期还加 lazy/aspect-ratio/onerror 治理 + 提取 TOC)
	contentMD := in.Article.ContentMD
	if contentMD == "" {
		contentMD = in.Article.Content
	}
	htmlBody, toc := markdownToSafeHTMLWithTOC(contentMD, in.Article.Title)

	view := ArticleView{
		ID:          in.Article.ID,
		Title:       in.Article.Title,
		Slug:        in.Article.Slug,
		Summary:     in.Article.Summary,
		CoverURL:    in.Article.CoverURL,
		ContentHTML: template.HTML(htmlBody),
		CreatedAt:   formatDate(in.Article.CreatedAt),
		URL:         fmt.Sprintf("/s/%s/articles/%s", in.Site.Slug, in.Article.Slug),
	}

	// 可选 header / cta 区块。RouteBase 必须透传,否则 header_nav 里的
	// `siteLink "/" .RouteBase` 会退化成 "/",点品牌名直接跳到平台根域名。
	var headerHTML, ctaHTML template.HTML
	if in.HeaderBlock != nil {
		s, err := e.renderBlock(*in.HeaderBlock, RenderInput{
			Site: in.Site, Org: in.Org, RouteBase: in.RouteBase,
		})
		if err == nil {
			headerHTML = template.HTML(s)
		}
	}
	if in.CTABlock != nil {
		s, err := e.renderBlock(*in.CTABlock, RenderInput{
			Site: in.Site, Org: in.Org, RouteBase: in.RouteBase,
		})
		if err == nil {
			ctaHTML = template.HTML(s)
		}
	}

	// tokens — 主题颜色基调 + 站点级风格质感(article_style_override > style_preset)
	var rawTokens []byte
	if in.Theme != nil {
		rawTokens = in.Theme.Tokens
	}
	tokens := LoadTokens(rawTokens)
	tokens.ApplyStylePreset(readArticleStylePreset(in.Site))

	// SEO + JSON-LD
	seoTitle := in.Article.Title
	if in.Org != nil {
		if in.Org.DisplayName != "" {
			seoTitle = in.Article.Title + " · " + in.Org.DisplayName
		} else if in.Org.Name != "" {
			seoTitle = in.Article.Title + " · " + in.Org.Name
		}
	}
	seoDesc := strings.TrimSpace(in.Article.Summary)

	layout := readArticleLayout(in.Site)
	data := map[string]any{
		"Site":            siteView(in.Site),
		"Org":             orgView(in.Org),
		"Article":         view,
		"CSSVars":         tokens.CSSVariables(),
		"SEOTitle":        seoTitle,
		"SEODesc":         seoDesc,
		"JSONLD":          template.JS(buildArticleJSONLD(in, view, seoDesc)),
		"HeaderHTML":      headerHTML,
		"CTAHTML":         ctaHTML,
		"RouteBase":       in.RouteBase, // 模板里"返回首页"链接要用
		"Layout":          string(layout),
		"TOC":             toc,
		"RelatedArticles": in.RelatedArticles,
		"ShowSidebar":     layout == ArticleLayoutSidebarRight,
		"Filing":          in.Filing,
	}

	var buf bytes.Buffer
	if err := e.tpl.ExecuteTemplate(&buf, "article_detail.html", data); err != nil {
		return "", fmt.Errorf("execute article_detail: %w", err)
	}
	return buf.String(), nil
}

// readArticleLayout 从 Site.Settings 读 article_layout,未配置 / 非法 → narrow。
func readArticleLayout(s *domainsite.Site) ArticleLayoutCode {
	if s == nil || len(s.Settings) == 0 {
		return ArticleLayoutNarrow
	}
	var raw map[string]any
	if err := json.Unmarshal(s.Settings, &raw); err != nil {
		return ArticleLayoutNarrow
	}
	v, _ := raw["article_layout"].(string)
	switch ArticleLayoutCode(v) {
	case ArticleLayoutNarrow, ArticleLayoutWide, ArticleLayoutSidebarRight, ArticleLayoutMagazine, ArticleLayoutCardStack:
		return ArticleLayoutCode(v)
	}
	return ArticleLayoutNarrow
}

// readArticleStylePreset 文章页风格:article_style_override 优先,空时退到站点级 style_preset。
//
// **向后兼容**:与 readSiteStylePreset 一致,旧站点没显式配置时返回空字符串,
// ApplyStylePreset 收到空时 noop,不强行覆盖 theme 已有的 radius / shadow。
func readArticleStylePreset(s *domainsite.Site) StylePresetCode {
	if s == nil || len(s.Settings) == 0 {
		return ""
	}
	var raw map[string]any
	if err := json.Unmarshal(s.Settings, &raw); err != nil {
		return ""
	}
	if v, _ := raw["article_style_override"].(string); v != "" {
		switch StylePresetCode(v) {
		case StyleBusinessGray, StyleTechBlue, StyleMinimal, StyleWarm, StyleIllustration:
			return StylePresetCode(v)
		}
	}
	// fallback 到站点级
	if v, _ := raw["style_preset"].(string); v != "" {
		switch StylePresetCode(v) {
		case StyleBusinessGray, StyleTechBlue, StyleMinimal, StyleWarm, StyleIllustration:
			return StylePresetCode(v)
		}
	}
	return ""
}

// buildArticleJSONLD 产出 schema.org/Article JSON-LD,搜索引擎可识别。
func buildArticleJSONLD(in ArticleRenderInput, view ArticleView, desc string) string {
	publisher := map[string]any{"@type": "Organization"}
	if in.Org != nil {
		if in.Org.DisplayName != "" {
			publisher["name"] = in.Org.DisplayName
		} else if in.Org.Name != "" {
			publisher["name"] = in.Org.Name
		}
		if in.Org.LogoURL != "" {
			publisher["logo"] = map[string]any{
				"@type": "ImageObject",
				"url":   in.Org.LogoURL,
			}
		}
	}
	ld := map[string]any{
		"@context":         "https://schema.org",
		"@type":            "Article",
		"headline":         view.Title,
		"datePublished":    in.Article.CreatedAt.Format(time.RFC3339),
		"dateModified":     in.Article.UpdatedAt.Format(time.RFC3339),
		"publisher":        publisher,
		"mainEntityOfPage": view.URL,
	}
	if desc != "" {
		ld["description"] = desc
	}
	if view.CoverURL != "" {
		ld["image"] = view.CoverURL
	}
	b, _ := json.Marshal(ld)
	return string(b)
}

func formatDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02")
}

// ─── 极简 markdown 渲染 ───────────────────────────────────────────────────

var (
	mdHeadingRE = regexp.MustCompile(`^(#{1,4})\s+(.+)$`)
	mdBoldRE    = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	mdItalicRE  = regexp.MustCompile(`\*([^*]+)\*`)
	mdLinkRE    = regexp.MustCompile(`\[([^\]]+)\]\(([^)]+)\)`)
	mdCodeRE    = regexp.MustCompile("`([^`]+)`")
)

// markdownToSafeHTMLWithTOC 主入口:正文 markdown → 安全 HTML + 抽出 H2/H3 目录。
//
// 比旧版 markdownToSafeHTML 多做几件事:
//   - H2 / H3 自动加 id,顺手收集成 TOC(供 sidebar_right layout 渲染目录)
//   - 图片标签统一加 loading=lazy / decoding=async / onerror 占位 + alt 兜底
//   - 支持扩展语法 ![][full](url) → <img class="g-article__img--full">,跳出窄列宽
//   - 支持 ![][bleed](url) → <img class="g-article__img--bleed">,出血到屏宽
//   - 简单识别 alt 中的 [16:9] [w×h] 自动设 aspect-ratio,减少加载时跳动
//
// 与旧版的入参 / 返回签名兼容旧调用方:把 markdownToSafeHTML 保留为薄壳。
func markdownToSafeHTMLWithTOC(src, fallbackAlt string) (string, []HeadingItem) {
	if strings.TrimSpace(src) == "" {
		return "", nil
	}
	lines := strings.Split(src, "\n")
	var out strings.Builder
	var inUL, inOL, inPre bool
	var paraBuf []string
	var toc []HeadingItem
	anchorTally := map[string]int{} // 同名标题用计数后缀避免锚点冲突

	flushPara := func() {
		if len(paraBuf) == 0 {
			return
		}
		p := strings.Join(paraBuf, " ")
		paraBuf = paraBuf[:0]
		out.WriteString("<p>")
		out.WriteString(applyInline(p, fallbackAlt))
		out.WriteString("</p>\n")
	}
	closeLists := func() {
		if inUL {
			out.WriteString("</ul>\n")
			inUL = false
		}
		if inOL {
			out.WriteString("</ol>\n")
			inOL = false
		}
	}

	for _, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		trim := strings.TrimSpace(line)

		// 代码块开关
		if strings.HasPrefix(trim, "```") {
			flushPara()
			closeLists()
			if inPre {
				out.WriteString("</code></pre>\n")
				inPre = false
			} else {
				out.WriteString("<pre><code>")
				inPre = true
			}
			continue
		}
		if inPre {
			out.WriteString(html.EscapeString(line))
			out.WriteByte('\n')
			continue
		}

		// 空行 → 段落分隔
		if trim == "" {
			flushPara()
			closeLists()
			continue
		}

		// 标题:h2 / h3 收 TOC
		if m := mdHeadingRE.FindStringSubmatch(trim); m != nil {
			flushPara()
			closeLists()
			level := len(m[1])
			text := m[2]
			anchor := ""
			if level == 2 || level == 3 {
				anchor = anchorize(text, anchorTally)
				toc = append(toc, HeadingItem{Level: level, Text: text, Anchor: anchor})
			}
			if anchor != "" {
				fmt.Fprintf(&out, "<h%d id=\"%s\">%s</h%d>\n", level, anchor, applyInline(text, fallbackAlt), level)
			} else {
				fmt.Fprintf(&out, "<h%d>%s</h%d>\n", level, applyInline(text, fallbackAlt), level)
			}
			continue
		}

		// 引用
		if strings.HasPrefix(trim, "> ") {
			flushPara()
			closeLists()
			fmt.Fprintf(&out, "<blockquote>%s</blockquote>\n", applyInline(strings.TrimPrefix(trim, "> "), fallbackAlt))
			continue
		}

		// 无序列表 - / *
		if strings.HasPrefix(trim, "- ") || strings.HasPrefix(trim, "* ") {
			flushPara()
			if inOL {
				out.WriteString("</ol>\n")
				inOL = false
			}
			if !inUL {
				out.WriteString("<ul>\n")
				inUL = true
			}
			item := strings.TrimSpace(trim[2:])
			fmt.Fprintf(&out, "<li>%s</li>\n", applyInline(item, fallbackAlt))
			continue
		}

		// 有序列表 "1. " / "2. " ...
		if mdOLPrefix(trim) {
			flushPara()
			if inUL {
				out.WriteString("</ul>\n")
				inUL = false
			}
			if !inOL {
				out.WriteString("<ol>\n")
				inOL = true
			}
			item := stripOLPrefix(trim)
			fmt.Fprintf(&out, "<li>%s</li>\n", applyInline(item, fallbackAlt))
			continue
		}

		// 普通行 → 段落 buffer
		closeLists()
		paraBuf = append(paraBuf, trim)
	}
	flushPara()
	closeLists()
	if inPre {
		out.WriteString("</code></pre>\n")
	}
	return out.String(), toc
}

// markdownToSafeHTML 旧调用方兼容:不需要 TOC 时用这个薄壳。
func markdownToSafeHTML(src string) string {
	html, _ := markdownToSafeHTMLWithTOC(src, "")
	return html
}

// imgAspectRE 识别 alt 末尾的 [16:9] / [4:3] / [1:1] / [3:4] 标记
var imgAspectRE = regexp.MustCompile(`\s*\[(\d+):(\d+)\]\s*$`)

// imgInlineRE 普通 markdown 图片 ![alt](url)
var imgInlineRE = regexp.MustCompile(`!\[([^\]]*)\]\(([^)]+)\)`)

// imgFullRE / imgBleedRE 自定义扩展:![][full](url) / ![][bleed](url)
// 用于让图片跳出文章主区 max-width,撑满整宽或出血到屏边。
var imgFullRE = regexp.MustCompile(`!\[\]\[full\]\(([^)]+)\)`)
var imgBleedRE = regexp.MustCompile(`!\[\]\[bleed\]\(([^)]+)\)`)

// renderImgTag 统一图片渲染:lazy + decoding=async + onerror 占位 + alt 兜底 + aspect-ratio。
//
// extraClass 留给 full / bleed 这类语义类。caller 传 escape 过的 url / alt(注意!这里收到的
// 已经是 html.EscapeString 之后的字符串)。
func renderImgTag(escapedURL, escapedAlt, fallbackAlt, extraClass string) string {
	if escapedAlt == "" && fallbackAlt != "" {
		escapedAlt = html.EscapeString(fallbackAlt)
	}
	// 解析 alt 末尾的比例标记;命中则去掉标记 + 给 figure 加 aspect-ratio inline style
	aspectStyle := ""
	if m := imgAspectRE.FindStringSubmatch(escapedAlt); m != nil {
		escapedAlt = strings.TrimSpace(imgAspectRE.ReplaceAllString(escapedAlt, ""))
		aspectStyle = "aspect-ratio: " + m[1] + " / " + m[2] + ";"
	}
	cls := "g-article__img"
	if extraClass != "" {
		cls += " " + extraClass
	}
	// onerror 用 inline base64 SVG 占位,1KB,避免坏图跳红 X
	onerr := "this.classList.add('g-article__img--broken'); this.src='data:image/svg+xml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCA0MDAgMjI1Ij48cmVjdCB3aWR0aD0iMTAwJSIgaGVpZ2h0PSIxMDAlIiBmaWxsPSIjZjFmNWY5Ii8+PHRleHQgeD0iNTAlIiB5PSI1MCUiIGZvbnQtZmFtaWx5PSJzeXN0ZW0tdWkiIGZvbnQtc2l6ZT0iMTQiIGZpbGw9IiM5NGEzYjgiIHRleHQtYW5jaG9yPSJtaWRkbGUiIGR5PSIuM2VtIj7lm77niYfliqDovb3lpLHotKU8L3RleHQ+PC9zdmc+';"
	if aspectStyle != "" {
		return fmt.Sprintf(
			`<figure class="g-article__img-wrap" style="%s"><img src="%s" alt="%s" loading="lazy" decoding="async" class="%s" onerror="%s"></figure>`,
			aspectStyle, escapedURL, escapedAlt, cls, onerr,
		)
	}
	return fmt.Sprintf(
		`<img src="%s" alt="%s" loading="lazy" decoding="async" class="%s" onerror="%s">`,
		escapedURL, escapedAlt, cls, onerr,
	)
}

// applyInline 应用行内 markdown 规则。先 escape,再按规则替换。
//
// fallbackAlt:img 标签 alt 为空时用作兜底(通常传文章标题)。
func applyInline(s, fallbackAlt string) string {
	esc := html.EscapeString(s)
	// 代码先,避免代码里的 ** 被误判
	esc = mdCodeRE.ReplaceAllStringFunc(esc, func(m string) string {
		inner := m[1 : len(m)-1]
		return "<code>" + inner + "</code>"
	})
	esc = mdBoldRE.ReplaceAllString(esc, `<strong>$1</strong>`)
	esc = mdItalicRE.ReplaceAllString(esc, `<em>$1</em>`)

	// 扩展语法:![][full](url) → 充满主区
	esc = imgFullRE.ReplaceAllStringFunc(esc, func(m string) string {
		match := imgFullRE.FindStringSubmatch(m)
		if len(match) != 2 || !isSafeURL(match[1]) {
			return ""
		}
		return renderImgTag(match[1], "", fallbackAlt, "g-article__img--full")
	})
	// 扩展语法:![][bleed](url) → 出血到屏幕边
	esc = imgBleedRE.ReplaceAllStringFunc(esc, func(m string) string {
		match := imgBleedRE.FindStringSubmatch(m)
		if len(match) != 2 || !isSafeURL(match[1]) {
			return ""
		}
		return renderImgTag(match[1], "", fallbackAlt, "g-article__img--bleed")
	})

	// 普通图片 ![alt](url) — 在普通链接之前判断(否则 ! 前缀会被 link 正则截掉)
	esc = imgInlineRE.ReplaceAllStringFunc(esc, func(m string) string {
		match := imgInlineRE.FindStringSubmatch(m)
		if len(match) != 3 {
			return m
		}
		if !isSafeURL(match[2]) {
			return ""
		}
		return renderImgTag(match[2], match[1], fallbackAlt, "")
	})

	esc = mdLinkRE.ReplaceAllStringFunc(esc, func(m string) string {
		match := mdLinkRE.FindStringSubmatch(m)
		if len(match) != 3 {
			return m
		}
		if !isSafeURL(match[2]) {
			return match[1]
		}
		return fmt.Sprintf(`<a href="%s" rel="noopener" target="_blank">%s</a>`, match[2], match[1])
	})
	return esc
}

// anchorize 标题文字 → URL 友好的锚点 id。
//
// 策略:
//   - 中英文混排时保留中文(URL 编码后浏览器还是能跳),但去掉空格 / 标点 / markdown 残留
//   - 同名标题加 -2 / -3 后缀,避免重复 id
//   - 上限 60 字符
//   - **安全**:任何会破坏 HTML 属性或路径的字符都剔除(",',<,>,&,#,/,等),
//     防止标题文字注入到 id="..." 时产生 XSS
func anchorize(text string, tally map[string]int) string {
	// 第一步:去掉 markdown 残留 + 空格转 -
	clean := strings.NewReplacer(
		"**", "", "*", "", "`", "",
		"[", "", "]", "", "(", "", ")", "",
		" ", "-",
	).Replace(strings.TrimSpace(text))
	// 第二步:逐 rune 过滤,只保留字母 / 数字 / -_ / 中文(CJK 统一表意),其余丢掉
	var b strings.Builder
	for _, r := range clean {
		if r == '-' || r == '_' {
			b.WriteRune(r)
			continue
		}
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			b.WriteRune(r)
			continue
		}
		// 中日韩统一表意 + 韩文 + 假名等常见范围;放宽到 0x3000+
		if r >= 0x3000 {
			b.WriteRune(r)
			continue
		}
		// 其他全部丢弃("、'、<、>、&、#、/、?、空格、ASCII 控制字符等)
	}
	clean = b.String()
	// 限长(rune,中文友好)
	rs := []rune(clean)
	if len(rs) > 60 {
		clean = string(rs[:60])
	}
	if clean == "" {
		clean = "section"
	}
	// 重名 → 加后缀
	tally[clean]++
	if tally[clean] > 1 {
		return fmt.Sprintf("%s-%d", clean, tally[clean])
	}
	return clean
}

func mdOLPrefix(s string) bool {
	if len(s) < 3 {
		return false
	}
	dotIdx := strings.Index(s, ". ")
	if dotIdx <= 0 || dotIdx > 3 {
		return false
	}
	for i := 0; i < dotIdx; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
func stripOLPrefix(s string) string {
	dot := strings.Index(s, ". ")
	return strings.TrimSpace(s[dot+2:])
}

// isSafeURL 白名单:http/https/mailto/tel/相对路径。挡 javascript:/data: 等。
func isSafeURL(u string) bool {
	u = strings.TrimSpace(u)
	if u == "" {
		return false
	}
	if strings.HasPrefix(u, "/") || strings.HasPrefix(u, "#") {
		return true
	}
	lower := strings.ToLower(u)
	for _, p := range []string{"http://", "https://", "mailto:", "tel:"} {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}
