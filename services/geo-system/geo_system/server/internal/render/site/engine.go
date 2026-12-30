// Package site 提供企业 AI 官网的服务端渲染(SSR)引擎。
//
// 设计:
//   - 用 Go 标准库 html/template,go:embed 一份 templates/ 目录直出 HTML
//   - 渲染单元 = "区块(block)":一个 BlockNode 对应一份 blocks/<type>.html partial
//   - 整页骨架在 base.html,把所有 block HTML 片段顺序拼进去
//   - 主题 tokens 灌成 :root{--g-site-*} CSS Variables,各 block CSS 用 var(--g-site-*) 取色
//
// 渲染流程(对外只暴露 Render):
//
//  1. Parse page.layout → []site.BlockNode
//  2. 对每个 block 用 blocks/<type>.html 渲染成 HTML 片段
//     - 没注册的 type → 渲染成 HTML 注释,不报错(防止 1 个未知 block 整页打挂)
//  3. base.html 套上 CSS Variables + SEO head + block 片段
//
// M2 阶段只示范 hero / cta 两个区块,M3 才把 12 个区块全做出来。
package site

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"regexp"
	"strings"

	domainsite "github.com/yuanxujie/geo-system/internal/domain/site"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

//go:embed templates
var tplFS embed.FS

//go:embed widget.js
var widgetJSContent []byte

// WidgetJS 返回 AI 客服 widget.js 字节流(siterender 路由用)。
func WidgetJS() []byte { return widgetJSContent }

//go:embed ghs.png
var ghsPNGContent []byte

// GhsPNG 返回公安备案官方警徽图标(www.beian.gov.cn/img/ghs.png 原图,已无损压缩)字节流。
// 自托管而非外链官方域名:避免外部依赖被墙/变慢导致页脚图标加载失败。SSR 页脚通过 /ghs.png 路由引用。
func GhsPNG() []byte { return ghsPNGContent }

//go:embed leaflet/leaflet.js
var leafletJSContent []byte

// LeafletJS 返回自托管的 Leaflet 1.9.4 脚本字节流(「联系方式 + 地图」区块的 OSM 地图用)。
// 自托管而非外链 CDN(unpkg/jsdelivr):避免外部依赖被墙/变慢导致地图加载失败,与 widget.js/ghs.png 同理。
func LeafletJS() []byte { return leafletJSContent }

//go:embed leaflet/leaflet.css
var leafletCSSContent []byte

// LeafletCSS 返回自托管的 Leaflet 样式字节流。SSR 页面经 /cmap.js 注入 /leaflet.css 引用。
func LeafletCSS() []byte { return leafletCSSContent }

//go:embed cmap.js
var cmapJSContent []byte

// CmapJS 返回「联系方式 + 地图」区块的地图初始化脚本字节流(按需注入 Leaflet 并渲染 OSM 地图)。
func CmapJS() []byte { return cmapJSContent }

// Engine SSR 引擎(线程安全)。
//
// tpl 在 NewEngine 启动期 ParseFS 一次,后续读多写少,html/template 的 ExecuteTemplate
// 自己用拷贝输出 buf,不会改 tpl 本体,所以 *Engine 可在多个 goroutine 并发用。
type Engine struct {
	tpl *template.Template
}

// NewEngine 启动期一次性解析所有 embedded 模板。
func NewEngine() (*Engine, error) {
	root := template.New("site").Funcs(funcMap())
	tpl, err := root.ParseFS(tplFS,
		"templates/*.html",
		"templates/partials/*.html",
		"templates/blocks/*.html",
	)
	if err != nil {
		return nil, fmt.Errorf("parse site templates: %w", err)
	}
	return &Engine{tpl: tpl}, nil
}

// ArticleSummary 给 ArticleList 区块用的轻量文章视图。
type ArticleSummary struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Slug      string `json:"slug"`
	Summary   string `json:"summary"`
	CoverURL  string `json:"cover_url"`
	CreatedAt string `json:"created_at"` // 已格式化字符串,避免模板里再处理时区
	URL       string `json:"url"`        // 完整路径如 /s/{site.slug}/articles/{slug}
}

// ArticleResolver 给 ArticleList 区块解析数据源。
//
// 输入:tenantID(从 site 反推) + collectionID(区块 Props 里的 collection_id) + limit
// 输出:已经按集合过滤 + 排序好的 ArticleSummary 列表
//
// M3 此接口可为 nil(article_list 区块会显示占位提示),M5 起在 siterender handler
// 装配一个实际实现注入到 RenderInput。
type ArticleResolver interface {
	ResolveCollection(tenantID, collectionID int64, limit int) ([]ArticleSummary, error)
}

// RenderInput 渲染一份页面所需的全部上下文。
type RenderInput struct {
	Site        *domainsite.Site
	Page        *domainsite.Page
	Theme       *domainsite.Theme    // 可为 nil → 走默认主题
	Org         *tenant.Organization // 可为 nil → 用占位
	Articles    ArticleResolver      // 可为 nil → ArticleList 区块走占位
	ChatEnabled bool                 // true → base 模板自动注入 widget.js

	// RouteBase 当前请求的"站点路径前缀":
	//   /s/{slug}  → 通过平台子路径访问(默认),内部链接需要加这个前缀
	//   ""         → 通过 custom_domain 访问,内部链接保持绝对路径
	// 模板里通过 siteLink helper 用,自动选择是否加前缀。
	RouteBase string

	// Filing 页脚备案信息(ICP / 公安网备),由 handler 按访问域名归属解析后注入:
	// 企业自有域名→企业备案;代理白标域名→代理备案;平台默认域名→平台备案。nil 则页脚不展示备案。
	Filing *Filing
}

// Filing 渲染用备案信息:号文字 + 推导出的可点击链接(链接由 handler 侧 buildFiling 生成)。
type Filing struct {
	ICP        string // ICP 备案号文字,如 京ICP备12345678号-1
	ICPLink    string // 工信部备案系统链接(号空则空)
	Gongan     string // 公安网备号文字,如 京公网安备 11010802012345号
	GonganLink string // 公安备案查询链接(抽不到数字则空)
}

// Render 主入口:把页面渲染成最终 HTML 字符串。
func (e *Engine) Render(in RenderInput) (string, error) {
	if in.Site == nil || in.Page == nil {
		return "", errors.New("site and page required")
	}

	// 1. 解析 page.layout
	var nodes []domainsite.BlockNode
	if len(in.Page.Layout) > 0 {
		if err := json.Unmarshal(in.Page.Layout, &nodes); err != nil {
			return "", fmt.Errorf("parse layout: %w", err)
		}
	}

	// 2. 逐区块渲染成 HTML 片段
	blockHTML := make([]template.HTML, 0, len(nodes))
	for _, n := range nodes {
		frag, err := e.renderBlock(n, in)
		if err != nil {
			return "", fmt.Errorf("render block %s: %w", n.Type, err)
		}
		blockHTML = append(blockHTML, template.HTML(frag))
	}

	// 3. tokens — 主题颜色基调,叠加站点级"风格"质感(Site.Settings.style_preset)
	var rawTokens []byte
	if in.Theme != nil {
		rawTokens = in.Theme.Tokens
	}
	tokens := LoadTokens(rawTokens)
	tokens.ApplyStylePreset(readSiteStylePreset(in.Site))

	// 4. base 模板
	page := pageView(in.Page)
	site := siteView(in.Site)
	org := orgView(in.Org)
	data := map[string]any{
		"Site":         site,
		"Page":         page,
		"Org":          org,
		"Blocks":       blockHTML,
		"CSSVars":      tokens.CSSVariables(),
		"SEOTitle":     resolveSEOTitle(in.Page, in.Site, in.Org),
		"SEODesc":      resolveSEODesc(in.Page, in.Org),
		"SchemaJSONLD": schemaJSONLD(in.Page),
		"ChatEnabled":  in.ChatEnabled,
		"RouteBase":    in.RouteBase,
		"Filing":       in.Filing,
	}

	var buf bytes.Buffer
	if err := e.tpl.ExecuteTemplate(&buf, "base.html", data); err != nil {
		return "", fmt.Errorf("execute base: %w", err)
	}
	// URL 重写:把 /uploads/<path> 改写为站点专属资产路径 {RouteBase}/_assets/<path>。
	//
	// 这样:
	//   - 子路径模式(主站 platform.com/s/{slug}/):图片走 platform.com/s/{slug}/_assets/X.jpg
	//     站点路由组下的 GET /s/:slug/_assets/* handler 转回 uploadsDir 同一文件。
	//   - 自定义域名 example.com 反代场景:routeBase 可为空,此时图片走 example.com/_assets/X.jpg,
	//     不再暴露 /uploads 这个平台内部路径,也不会把平台主域名带到企业站点里。
	//
	// 替换粒度故意保留全字符串 replace 而非正则:uploads 这个段名罕见出现在正文中,
	// 即便偶有误伤,落到 _assets 路径上也会被资产 handler 兜底(404 比错误链接更明显)。
	return rewriteAssetURLs(buf.String(), in.RouteBase), nil
}

// schemaJSONLD 把页面的结构化数据(schema.org JSON-LD)规整成可安全注入 <script> 的字符串。
//
// 取 page.SchemaJSONLD,做一轮 unmarshal→marshal:
//   - 非法 JSON / 空 → 返回空 template.JS(base 模板里据此不注入 <script>);
//   - 合法 → Go 的 json.Marshal 默认会把 < > & 转义成 < 等,贴进
//     <script type="application/ld+json"> 时不会被 "</script>" 之类提前闭合,杜绝注入面
//     (与 article_detail 的 template.JS(buildArticleJSONLD) 同款安全前提)。
func schemaJSONLD(p *domainsite.Page) template.JS {
	if p == nil || len(p.SchemaJSONLD) == 0 {
		return ""
	}
	var v any
	if err := json.Unmarshal(p.SchemaJSONLD, &v); err != nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return template.JS(b)
}

// rewriteAssetURLs 把 HTML 里的 /uploads/ 路径前缀改写为站点专属的 {routeBase}/_assets/。
// 单独抽出来方便单测,且未来若需要处理 url() / srcset 也好在此扩展。
func rewriteAssetURLs(html, routeBase string) string {
	// 站点专属资产前缀:routeBase 已规整,空时变成 "/_assets/",非空时变成 "/s/foo/_assets/"
	assetPrefix := strings.TrimRight(routeBase, "/") + "/_assets/"
	if assetPrefix == "/_assets/" || strings.HasPrefix(assetPrefix, "/") {
		// noop:已经是合法路径
	}
	// 注意:这里不能漏写 "/uploads"(无尾斜杠),否则 "/uploads.bak" 之类会被误改;
	// 同时保留尾斜杠确保只匹配目录边界。
	return strings.ReplaceAll(html, "/uploads/", assetPrefix)
}

// renderBlock 渲染单个 block 为 HTML 片段。
//
// 未注册的 type 不抛错,渲染成 HTML 注释 — 避免编辑器里塞了一个未知 block
// 就让整页 500。这是 SSR 的健壮性要求。
//
// 命名约定:模板文件在 templates/blocks/<type>.html;ParseFS 取 base name,
// 所以 Lookup 时用 "<type>.html" 即可。block 名不允许与 partials 同名(部署期肉眼校验)。
//
// 特殊类型 article_list 需要"动态数据源":Engine 调 RenderInput.Articles 解析出文章列表,
// 注入到模板 .Articles 上下文里。Articles 为 nil → 模板里走"暂无文章"占位。
func (e *Engine) renderBlock(n domainsite.BlockNode, in RenderInput) (string, error) {
	tplName := n.Type + ".html"
	if e.tpl.Lookup(tplName) == nil {
		return fmt.Sprintf("<!-- unknown block type: %s -->",
			template.HTMLEscapeString(n.Type)), nil
	}
	ctx := map[string]any{
		"Type":      n.Type,
		"Props":     n.Props,
		"Variant":   n.Variant,
		"Extras":    n.Extras,
		"Org":       orgView(in.Org),
		"Site":      siteView(in.Site),
		"RouteBase": in.RouteBase,
	}
	// 区块特定的数据预解析
	switch n.Type {
	case "article_list":
		ctx["Articles"] = resolveArticleList(n.Props, in)
	}
	var buf bytes.Buffer
	if err := e.tpl.ExecuteTemplate(&buf, tplName, ctx); err != nil {
		return "", err
	}
	// 后处理:_override_primary / _override_bg / _override_text 这三个"高级配色"字段
	// 在 BlockNode.Props 里时,给渲染出的 HTML 最外层 section / header / footer / article
	// 注入一段 style="--g-site-primary: ..."。这样不用每个模板都改 — 只要 block 用了
	// var(--g-site-*) 取色,override 自动生效。
	//
	// 安全:每个值会经过 isSafeColorValue 白名单校验,不通过的直接丢掉(不进 HTML)。
	if style := extractOverrideStyle(n.Props); style != "" {
		return injectInlineStyle(buf.String(), style), nil
	}
	return buf.String(), nil
}

// readSiteStylePreset 从 Site.Settings JSON 读 style_preset 字段。
//
// **向后兼容关键**:旧站点(settings 没设 style_preset)返回空字符串,
// ApplyStylePreset 收到空字符串时不做任何覆盖,保持 theme 原有的 radius / shadow 不变。
// 不要兜底成 StyleBusinessGray—它的预设值会强制覆盖 radius / shadow 等,破坏现网视觉。
func readSiteStylePreset(s *domainsite.Site) StylePresetCode {
	if s == nil || len(s.Settings) == 0 {
		return ""
	}
	var raw map[string]any
	if err := json.Unmarshal(s.Settings, &raw); err != nil {
		return ""
	}
	v, _ := raw["style_preset"].(string)
	switch StylePresetCode(v) {
	case StyleTechBlue, StyleBusinessGray, StyleMinimal, StyleWarm, StyleIllustration:
		return StylePresetCode(v)
	}
	return ""
}

// extractOverrideStyle 把 BlockNode.Props 里的 _override_* 值翻译成一段
// 形如 "--g-site-primary: #ff5722; --g-site-bg: #f8fafc;" 的 inline css。
//
// 白名单:只接受 #abc / #aabbcc / rgb(...) / rgba(...) — 其余视为非法直接忽略,
// 防止用户构造 CSS 注入(如 `; background:url(javascript:...)`)。
func extractOverrideStyle(props map[string]any) string {
	if len(props) == 0 {
		return ""
	}
	var styles []string
	pairs := []struct {
		key string
		css string
	}{
		{"_override_primary", "--g-site-primary"},
		{"_override_button_text", "--g-site-primary-text"},
		{"_override_heading", "--g-site-heading-color"},
		{"_override_text", "--g-site-text"},
		{"_override_text_muted", "--g-site-text-muted"},
		{"_override_bg", "--g-site-bg"},
		{"_override_surface", "--g-site-bg-subtle"},
		{"_override_border", "--g-site-border"},
	}
	for _, p := range pairs {
		v, _ := props[p.key].(string)
		v = strings.TrimSpace(v)
		if v == "" || !isSafeColorValue(v) {
			continue
		}
		styles = append(styles, p.css+": "+v)
	}
	if len(styles) == 0 {
		return ""
	}
	return strings.Join(styles, "; ") + ";"
}

var (
	colorHexRE = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)
	colorRGBRE = regexp.MustCompile(`^rgba?\(\s*\d{1,3}\s*,\s*\d{1,3}\s*,\s*\d{1,3}\s*(?:,\s*(?:0|1|0?\.\d+)\s*)?\)$`)
	firstTagRE = regexp.MustCompile(`(?i)<(section|header|footer|article|div)\b([^>]*)>`)
	// aspectRatioRE 校验 "W/H"(或 "W / H")形式的宽高比,W/H 为正整数或小数。
	// 用于 aspectRatio helper:只有匹配才回传,否则回落 16/9,杜绝把任意串塞进 CSS 值。
	aspectRatioRE = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*/\s*([0-9]+(?:\.[0-9]+)?)$`)
	// styleAttrRE 匹配标签属性串里的 ` style = `(到等号后空白为止),
	// FindStringIndex 的结束位置即 style 值的开引号处。不匹配 style 值本身:
	// Go 的 RE2 不支持反向引用,且 style 值里可能含另一种引号
	// (如 background-image:url('...') 处于双引号 style 内),用字符类 [^'"]* 会在内层引号处提前截断。
	styleAttrRE = regexp.MustCompile(`(?i)\sstyle\s*=\s*`)
)

func isSafeColorValue(v string) bool {
	if colorHexRE.MatchString(v) {
		return true
	}
	if colorRGBRE.MatchString(v) {
		return true
	}
	return false
}

// injectInlineStyle 给 HTML 第一个 section/header/footer/article/div 标签注入 style 属性。
//
// 如果该标签已经有 style,在末尾追加(用 "; " 分隔),保留模板原有的 style。
// 找不到合适的容器 → 原样返回,override 无效(模板的责任,不破坏页面)。
func injectInlineStyle(html, style string) string {
	loc := firstTagRE.FindStringSubmatchIndex(html)
	if loc == nil {
		return html
	}
	tagStart := loc[0]
	tagEnd := loc[1]
	attrs := html[loc[4]:loc[5]] // 标签内 attributes 部分(<tag $attrs>)
	tagName := html[loc[2]:loc[3]]

	return html[:tagStart] + "<" + tagName + mergeStyleAttr(attrs, style) + ">" + html[tagEnd:]
}

// mergeStyleAttr 把 style 追加进 attrs 里已有的 style="..." 引号内(置于闭引号前),
// 既有的 CSS 保留;若没有 style 属性 / 格式异常,则新增一个 style 属性。
//
// 不用带反向引用的正则(Go 的 RE2 不支持,regexp.MustCompile 会 panic),
// 改为手动按开引号同种类型扫到闭引号,从而正确跳过 style 值内层的另一种引号
// (background-image:url('...') 这类),避免截断或漏配。
func mergeStyleAttr(attrs, style string) string {
	fresh := attrs + ` style="` + style + `"`
	m := styleAttrRE.FindStringIndex(attrs)
	if m == nil {
		return fresh // 没有 style 属性 → 新增
	}
	q := m[1] // 开引号位置(紧跟在 =\s* 之后)
	if q >= len(attrs) || (attrs[q] != '"' && attrs[q] != '\'') {
		return fresh // style 无引号 / 格式异常 → 退化为新增,绝不破坏原标签
	}
	quote := attrs[q]
	rel := strings.IndexByte(attrs[q+1:], quote)
	if rel < 0 {
		return fresh // 引号不闭合 → 退化为新增
	}
	closePos := q + 1 + rel // 闭引号位置
	return attrs[:closePos] + "; " + style + attrs[closePos:]
}

// resolveArticleList 把 article_list 区块 Props 里的 collection_id/limit 解析成文章列表。
// 失败 / 无 resolver → 返回空切片,模板自己处理占位。
func resolveArticleList(props map[string]any, in RenderInput) []ArticleSummary {
	if in.Articles == nil || in.Site == nil {
		return nil
	}
	var cid int64
	if v, ok := props["collection_id"]; ok {
		switch x := v.(type) {
		case float64:
			cid = int64(x)
		case int64:
			cid = x
		case int:
			cid = int64(x)
		}
	}
	limit := 6
	if v, ok := props["limit"]; ok {
		if n, ok := v.(float64); ok {
			limit = int(n)
		}
	}
	if limit <= 0 || limit > 50 {
		limit = 6
	}
	rows, err := in.Articles.ResolveCollection(in.Site.TenantID, cid, limit)
	if err != nil {
		return nil
	}
	return rows
}

// ─── 视图模型(对模板暴露的精简结构) ───────────────────────────────────────

// SiteView 只暴露模板需要的字段,避免内部字段(deleted_at 等)暴露到模板。
type SiteView struct {
	ID           int64
	Slug         string
	Name         string
	TemplateCode string
	CustomDomain string
}

func siteView(s *domainsite.Site) SiteView {
	if s == nil {
		return SiteView{}
	}
	return SiteView{
		ID:           s.ID,
		Slug:         s.Slug,
		Name:         s.Name,
		TemplateCode: s.TemplateCode,
		CustomDomain: s.CustomDomain,
	}
}

// PageView 模板可见字段。
type PageView struct {
	ID    int64
	Path  string
	Name  string
	Title string
}

func pageView(p *domainsite.Page) PageView {
	if p == nil {
		return PageView{}
	}
	return PageView{
		ID:    p.ID,
		Path:  p.Path,
		Name:  p.Name,
		Title: p.SEOTitle,
	}
}

// OrgView 模板可见字段。手机 / 邮件 等敏感字段按需暴露。
type OrgView struct {
	Name        string
	DisplayName string
	LogoURL     string
	Industry    string
	Description string
	Slogan      string
	Email       string
	Phone       string
	Wechat      string
	Address     string
	Hours       string
}

func orgView(o *tenant.Organization) OrgView {
	if o == nil {
		return OrgView{}
	}
	dn := o.DisplayName
	if dn == "" {
		dn = o.Name
	}
	return OrgView{
		Name:        o.Name,
		DisplayName: dn,
		LogoURL:     o.LogoURL,
		Industry:    o.Industry,
		Description: o.Description,
		Slogan:      o.Slogan,
		Email:       o.ContactEmail,
		Phone:       o.ContactPhone,
		Wechat:      o.Wechat,
		Address:     o.Address,
		Hours:       o.BusinessHours,
	}
}

// ─── SEO 兜底 ──────────────────────────────────────────────────────────────

func resolveSEOTitle(p *domainsite.Page, s *domainsite.Site, o *tenant.Organization) string {
	if p != nil && p.SEOTitle != "" {
		return p.SEOTitle
	}
	parts := []string{}
	if p != nil && p.Name != "" {
		parts = append(parts, p.Name)
	}
	if o != nil {
		switch {
		case o.DisplayName != "":
			parts = append(parts, o.DisplayName)
		case o.Name != "":
			parts = append(parts, o.Name)
		}
	} else if s != nil {
		parts = append(parts, s.Name)
	}
	if len(parts) == 0 {
		// 末位兜底用站点名(企业自有);实在无名则空标题 —— 白标:企业官网标题绝不回落平台署名。
		if s != nil {
			return s.Name
		}
		return ""
	}
	return strings.Join(parts, " · ")
}

func resolveSEODesc(p *domainsite.Page, o *tenant.Organization) string {
	if p != nil && p.SEODescription != "" {
		return p.SEODescription
	}
	if o != nil && o.Description != "" {
		return o.Description
	}
	if o != nil && o.Slogan != "" {
		return o.Slogan
	}
	return ""
}

// ─── 模板函数 ─────────────────────────────────────────────────────────────

// funcMap 给模板里用的辅助函数。
//
// prop:从 .Props 安全取字符串,缺失返回默认值。区块模板里大量用这个,
// 避免 nil map 取值 panic。
// propBool:类似但取 bool。
// propList:取 []any。
// default:Go 模板没自带 default 函数,自己加。
func funcMap() template.FuncMap {
	return template.FuncMap{
		"prop": func(m map[string]any, key string, def string) string {
			if m == nil {
				return def
			}
			if v, ok := m[key]; ok && v != nil {
				if s, ok := v.(string); ok && s != "" {
					return s
				}
				if n, ok := v.(float64); ok {
					return fmt.Sprintf("%v", n)
				}
				if b, ok := v.(bool); ok {
					return fmt.Sprintf("%v", b)
				}
			}
			return def
		},
		"propBool": func(m map[string]any, key string, def bool) bool {
			if m == nil {
				return def
			}
			if v, ok := m[key]; ok {
				if b, ok := v.(bool); ok {
					return b
				}
			}
			return def
		},
		"propList": func(m map[string]any, key string) []any {
			if m == nil {
				return nil
			}
			if v, ok := m[key]; ok {
				if l, ok := v.([]any); ok {
					return l
				}
			}
			return nil
		},
		"default": func(def, v string) string {
			if strings.TrimSpace(v) == "" {
				return def
			}
			return v
		},
		"safeURL": func(s string) template.URL {
			// 调用方需自己保证 URL 来源可信(企业自己填的)。
			// template.URL 跳过 URL 上下文 escape;若来自访客输入永远不要走这个。
			return template.URL(s)
		},
		// siteLink 把模板里写的"内部相对路径"自动补上 RouteBase 前缀。
		//
		// 规则:
		//   "/about" + base="/s/abc"  → "/s/abc/about"
		//   "/about" + base=""        → "/about"
		//   "#contact"                → "#contact"     (锚点保持原样)
		//   "https://..." / "//..."   → 原样           (外链不动)
		//   "mailto:" / "tel:"        → 原样
		//   "" / nil                  → "#"
		//
		// 用法:模板里把所有 href / cta_url 都套一下,例如:
		//   <a href="{{ siteLink .CTAURL .RouteBase }}">...
		"siteLink": func(rawURL, base string) template.URL {
			u := strings.TrimSpace(rawURL)
			if u == "" {
				return template.URL("#")
			}
			// 外链/锚点/特殊协议保持原样
			if strings.HasPrefix(u, "#") ||
				strings.HasPrefix(u, "//") ||
				strings.HasPrefix(strings.ToLower(u), "http://") ||
				strings.HasPrefix(strings.ToLower(u), "https://") ||
				strings.HasPrefix(strings.ToLower(u), "mailto:") ||
				strings.HasPrefix(strings.ToLower(u), "tel:") {
				return template.URL(u)
			}
			// 内部路径
			if !strings.HasPrefix(u, "/") {
				u = "/" + u
			}
			base = strings.TrimSpace(base)
			if base == "" {
				return template.URL(u)
			}
			base = strings.TrimRight(base, "/")
			// 已经带 base 前缀(防双重前缀)
			if strings.HasPrefix(u, base+"/") || u == base {
				return template.URL(u)
			}
			return template.URL(base + u)
		},
		"hasPrefix": strings.HasPrefix,
		"hasSuffix": strings.HasSuffix,
		"contains":  strings.Contains,
		"add":       func(a, b int) int { return a + b },
		"mod": func(a, b int) int {
			if b == 0 {
				return 0
			}
			return a % b
		},
		"join": func(sep string, items []any) string {
			parts := make([]string, 0, len(items))
			for _, it := range items {
				if s, ok := it.(string); ok {
					parts = append(parts, s)
				}
			}
			return strings.Join(parts, sep)
		},
		// aspectRatio 把 "16/9" 这类宽高比安全地输出到 inline style 的 CSS 值上下文。
		//
		// 直接 {{ $ar }} 落在 style="aspect-ratio: {{ $ar }};" 里时,html/template 的
		// cssValueFilter 会把含 '/' 的值判为不安全 → 替换成 "ZgotmplZ" → 浏览器忽略该声明
		// → 依赖此比例撑高的视频/媒体容器塌成 0 高度。这里先用白名单正则校验(只允许 W/H 正数),
		// 通过则以 template.CSS 回传(告知模板该值可信、跳过过滤),非法值统一回落 16/9。
		"aspectRatio": func(s string) template.CSS {
			s = strings.TrimSpace(s)
			if m := aspectRatioRE.FindStringSubmatch(s); m != nil {
				return template.CSS(m[1] + " / " + m[2])
			}
			return template.CSS("16 / 9")
		},
		"truncate": func(s string, n int) string {
			r := []rune(s)
			if len(r) <= n {
				return s
			}
			return string(r[:n]) + "…"
		},
		"slice": func(items []any, end int) []any {
			if end < 0 || end > len(items) {
				end = len(items)
			}
			return items[:end]
		},
		// listItemText 兼容两种历史 schema 形态:
		//   ① 标准 list-of-object:每项是 {text: "..."} → 返回 .text
		//   ② 老 seed 偶有的纯字符串数组 → 直接返回字符串
		// 在 feature_split.bullets / team_grid.badges 这类只有一个 text 字段的 list 上用,
		// 避免每个模板都写 if kindIs。
		"listItemText": func(v any) string {
			if v == nil {
				return ""
			}
			if s, ok := v.(string); ok {
				return s
			}
			if m, ok := v.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					return t
				}
			}
			return ""
		},
	}
}
