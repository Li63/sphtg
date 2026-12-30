// siterender.go 企业 AI 官网对外渲染入口。
//
// 路由(在 app.go 装配,不在 portal/admin 中间件下):
//
//	GET /s/:slug                             首页
//	GET /s/:slug/sitemap.xml                 站点 sitemap
//	GET /s/:slug/robots.txt                  robots
//	GET /s/:slug/articles/:article_slug      单篇文章详情
//	GET /s/:slug/*sub_path                   普通页面
package handlers

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"

	domainarticle "github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/branding"
	"github.com/yuanxujie/geo-system/internal/domain/chat"
	domainsite "github.com/yuanxujie/geo-system/internal/domain/site"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	renderengine "github.com/yuanxujie/geo-system/internal/render/site"
)

// SiteRenderHandler 站点 SSR handler。
type SiteRenderHandler struct {
	Site       *domainsite.Service
	Tenants    *tenant.Service
	Articles   *domainarticle.Service
	Chat       *chat.Service
	Engine     *renderengine.Engine
	UploadsDir string // 物理上 storage/uploads 目录,Asset handler 用它做静态文件兜底
	// Settings / Branding 用于页脚备案号按访问域名归属解析(平台默认 / 代理自有域名)。
	// 可为 nil(则对应层级跳过):Settings nil → 不展示平台默认备案;Branding nil → 不解析代理备案。
	Settings *systemsettings.Service
	Branding *branding.Service
}

// serveAsset 把站点专属资产路径转回平台 uploads 目录的静态文件。
//
// 调用入口:Render handler 在 sub_path 匹配 "/_assets/" 前缀时调用。
// 不单独注册成 GET 路由(gin 不允许同 :slug 节点下挂 *sub_path 与命名子树,会启动失败)。
//
// 同一份 storage/uploads 通过两个 URL 暴露:
//   - /uploads/...           portal-web 后台用,路径"系统语义"
//   - /s/{slug}/_assets/...  SSR 输出引用,路径"站点语义",不暴露平台
//
// 安全:不做 slug-tenant 鉴权 — uploads 文件路径里已经带 tenant 前缀,且站点本身就是公开 SSR,
// 路径猜测攻击的"收益"是看公开图片,与直接访问 /uploads 等价,可接受。
func (h *SiteRenderHandler) serveAsset(c *gin.Context, sub string) {
	if h.UploadsDir == "" {
		c.String(http.StatusNotFound, "")
		return
	}
	if sub == "" {
		c.String(http.StatusNotFound, "")
		return
	}
	// 防穿越:任何 ".." 或开头的 "/" 都拒绝
	if strings.Contains(sub, "..") || strings.HasPrefix(sub, "/") {
		c.String(http.StatusBadRequest, "bad path")
		return
	}
	full := filepath.Join(h.UploadsDir, filepath.FromSlash(sub))
	absRoot, _ := filepath.Abs(h.UploadsDir)
	absFull, _ := filepath.Abs(full)
	if !strings.HasPrefix(absFull, absRoot) {
		c.String(http.StatusBadRequest, "bad path")
		return
	}
	c.Header("Cache-Control", "public, max-age=86400")
	c.File(full)
}

// Render 主入口。根据 sub_path 路由到不同渲染流程。
func (h *SiteRenderHandler) Render(c *gin.Context) {
	if h.Engine == nil {
		c.String(http.StatusInternalServerError, "render engine not initialized")
		return
	}
	slug := c.Param("slug")
	subPath := normalizeSubPath(c.Param("sub_path"))

	st, err := h.Site.GetSiteForPublic(slug)
	if err != nil {
		c.Header("Content-Type", "text/html; charset=utf-8")
		c.String(http.StatusNotFound, simpleNotFoundHTML("站点不存在或尚未发布"))
		return
	}

	// 特殊路径分发
	switch {
	case subPath == "/sitemap.xml":
		h.renderSitemap(c, st)
		return
	case subPath == "/robots.txt":
		h.renderRobots(c, st)
		return
	case strings.HasPrefix(subPath, "/_assets/"):
		// 站点专属资产路径(由 engine.rewriteAssetURLs 写入 HTML)→ 转回 uploads 静态文件。
		// 注意:不能用单独的 GET 路由注册,gin 不允许同一 :slug 节点下同时挂 *sub_path 和命名子树。
		h.serveAsset(c, strings.TrimPrefix(subPath, "/_assets/"))
		return
	case strings.HasPrefix(subPath, "/articles/"):
		articleSlug := strings.TrimPrefix(subPath, "/articles/")
		if articleSlug == "" || strings.Contains(articleSlug, "/") {
			c.Header("Content-Type", "text/html; charset=utf-8")
			c.String(http.StatusNotFound, simpleNotFoundHTML("文章路径不合法"))
			return
		}
		h.renderArticle(c, st, articleSlug)
		return
	}

	// 默认:普通页面
	h.renderPage(c, st, subPath)
}

// renderPage 普通页面(layout JSON)渲染。
func (h *SiteRenderHandler) renderPage(c *gin.Context, st *domainsite.Site, subPath string) {
	page, err := h.lookupPage(st.ID, subPath)
	if err != nil {
		c.Header("Content-Type", "text/html; charset=utf-8")
		c.String(http.StatusNotFound, simpleNotFoundHTML("页面不存在"))
		return
	}

	theme := h.loadTheme(st.ThemeID)
	org := h.loadOrg(st.TenantID)

	resolver := h.buildResolver(st)
	html, err := h.Engine.Render(renderengine.RenderInput{
		Site:        st,
		Page:        page,
		Theme:       theme,
		Org:         org,
		Articles:    resolver,
		ChatEnabled: h.isChatEnabled(st),
		RouteBase:   h.routeBaseFor(c, st),
		Filing:      h.resolveFiling(c, st),
	})
	if err != nil {
		c.Header("Content-Type", "text/html; charset=utf-8")
		c.String(http.StatusInternalServerError, simpleNotFoundHTML("渲染失败: "+err.Error()))
		return
	}
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Header("Cache-Control", "public, max-age=60")
	c.String(http.StatusOK, html)
}

// renderArticle 文章详情页渲染。
func (h *SiteRenderHandler) renderArticle(c *gin.Context, st *domainsite.Site, articleSlug string) {
	if h.Articles == nil {
		c.Header("Content-Type", "text/html; charset=utf-8")
		c.String(http.StatusNotFound, simpleNotFoundHTML("文章服务未配置"))
		return
	}
	art, err := h.Articles.GetBySlug(st.TenantID, articleSlug)
	if err != nil {
		c.Header("Content-Type", "text/html; charset=utf-8")
		c.String(http.StatusNotFound, simpleNotFoundHTML("文章不存在或未发布"))
		return
	}

	theme := h.loadTheme(st.ThemeID)
	org := h.loadOrg(st.TenantID)

	// 从站点首页 layout 里抠出 header_nav 和 cta 块,套到文章前后
	header, cta := h.extractHeaderAndCTA(st.ID)

	// 拉同租户已发布文章(排除当前)取前 4 条作为"相关文章"
	related := h.resolveRelatedArticles(st, art)

	html, err := h.Engine.RenderArticle(renderengine.ArticleRenderInput{
		Site:            st,
		Theme:           theme,
		Org:             org,
		Article:         art,
		HeaderBlock:     header,
		CTABlock:        cta,
		RouteBase:       h.routeBaseFor(c, st),
		RelatedArticles: related,
		Filing:          h.resolveFiling(c, st),
	})
	if err != nil {
		c.Header("Content-Type", "text/html; charset=utf-8")
		c.String(http.StatusInternalServerError, simpleNotFoundHTML("渲染失败: "+err.Error()))
		return
	}
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Header("Cache-Control", "public, max-age=300")
	c.String(http.StatusOK, html)
}

// renderSitemap 输出该站点的 sitemap.xml。
func (h *SiteRenderHandler) renderSitemap(c *gin.Context, st *domainsite.Site) {
	scheme := "http"
	if c.Request.TLS != nil || c.GetHeader("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	host := c.Request.Host
	base := fmt.Sprintf("%s://%s/s/%s", scheme, host, st.Slug)
	// 自定义域名优先
	if st.CustomDomain != "" {
		base = fmt.Sprintf("%s://%s", scheme, st.CustomDomain)
	}

	type urlEntry struct {
		XMLName xml.Name `xml:"url"`
		Loc     string   `xml:"loc"`
		LastMod string   `xml:"lastmod,omitempty"`
		Pri     string   `xml:"priority,omitempty"`
	}
	type urlset struct {
		XMLName xml.Name   `xml:"urlset"`
		XMLNS   string     `xml:"xmlns,attr"`
		URLs    []urlEntry `xml:"url"`
	}

	out := urlset{XMLNS: "http://www.sitemaps.org/schemas/sitemap/0.9"}

	// 收录 pages
	pages, _ := h.Site.ListPages(st.ID)
	for _, p := range pages {
		if p.Status != domainsite.StatusPublished {
			continue
		}
		loc := base
		if p.Path != "/" {
			loc = base + p.Path
		}
		out.URLs = append(out.URLs, urlEntry{
			Loc:     loc,
			LastMod: p.UpdatedAt.Format("2006-01-02"),
			Pri:     pickPriority(p.IsHome == 1),
		})
	}

	// 收录已发布文章(限 200,防过大)
	if h.Articles != nil {
		articles, _, _ := h.Articles.List(domainarticle.ListOpts{
			TenantID: st.TenantID,
			Status:   domainarticle.StatusPublished,
			Page:     1, PageSize: 200,
		})
		for _, a := range articles {
			if a.Slug == "" {
				continue
			}
			out.URLs = append(out.URLs, urlEntry{
				Loc:     base + "/articles/" + a.Slug,
				LastMod: a.UpdatedAt.Format("2006-01-02"),
				Pri:     "0.6",
			})
		}
	}

	c.Header("Content-Type", "application/xml; charset=utf-8")
	c.Header("Cache-Control", "public, max-age=600")
	_ = xml.NewEncoder(c.Writer).Encode(out)
}

// renderRobots 输出 robots.txt。
func (h *SiteRenderHandler) renderRobots(c *gin.Context, st *domainsite.Site) {
	scheme := "http"
	if c.Request.TLS != nil || c.GetHeader("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	host := c.Request.Host
	sitemap := fmt.Sprintf("%s://%s/s/%s/sitemap.xml", scheme, host, st.Slug)
	if st.CustomDomain != "" {
		sitemap = fmt.Sprintf("%s://%s/sitemap.xml", scheme, st.CustomDomain)
	}
	c.Header("Content-Type", "text/plain; charset=utf-8")
	c.String(http.StatusOK, "User-agent: *\nAllow: /\nSitemap: "+sitemap+"\n")
}

// ─── 辅助 ─────────────────────────────────────────────────────────────────

func (h *SiteRenderHandler) loadTheme(themeID int64) *domainsite.Theme {
	if themeID <= 0 {
		return nil
	}
	t, err := h.Site.GetTheme(themeID)
	if err != nil {
		return nil
	}
	return t
}

// routeBaseFor 返回当前请求该用的"站点路径前缀"。
//
//	通过 custom_domain 访问  → "" (内部链接绝对路径,如 /about)
//	通过 /s/{slug}/ 访问     → "/s/{slug}" (所有 /about 实际是 /s/{slug}/about)
//
// 判断依据:c.Request.URL.Path 是否以 /s/{slug} 开头。
// (SiteHost 中间件改写过 path,所以即使来自 custom_domain,Path 也会是 /s/{slug}/...)
//
// 这里改用 Host 是否平台主域来判断更准:
//   - 平台主域(geo.example.com / cname.example.com) → 用 /s/{slug} 前缀
//   - custom_domain → 不加前缀(因为 host 已经是 client 的域)
func (h *SiteRenderHandler) routeBaseFor(c *gin.Context, st *domainsite.Site) string {
	if st == nil {
		return ""
	}
	host := strings.ToLower(c.Request.Host)
	if i := strings.Index(host, ":"); i >= 0 {
		host = host[:i]
	}
	if st.CustomDomain != "" && strings.EqualFold(strings.TrimSpace(st.CustomDomain), host) {
		return "" // 访客通过自定义域名访问,内部链接保持绝对路径
	}
	return "/s/" + st.Slug
}

// resolveFiling 按访问域名归属解析页脚备案(ICP / 公安网备),实现产品归属规则:
//
//  1. 企业自有已验证域名访问其 AI 官网 → 用站点(企业)自己的备案。
//     企业未填则不展示(绝不把平台/代理号泄露到企业自有域名上)。
//  2. host 命中代理【自有已验证域名】→ 用该代理备案(命中后即便为空也不回落,平台号不上代理域名)。
//     代理【二级域名】(<sub>.<平台主域>)不在此列 —— 归属平台已备案主域,走第 3 步显示平台号。
//  3. 其余(平台主域:含直属客户、依赖中心且未绑定自有域名/只用二级域名的代理) → 平台默认备案。
//
// 任一层都可能解析出空备案 → 返回 nil,模板里页脚不展示备案块。
func (h *SiteRenderHandler) resolveFiling(c *gin.Context, st *domainsite.Site) *renderengine.Filing {
	host := strings.ToLower(strings.TrimSpace(c.Request.Host))
	if i := strings.Index(host, ":"); i >= 0 {
		host = host[:i]
	}
	// 1) 企业自有域名访问其 AI 官网
	if st != nil && st.CustomDomain != "" && strings.EqualFold(strings.TrimSpace(st.CustomDomain), host) {
		return buildFiling(st.ICPNumber, st.GonganBeian)
	}
	// 2) 代理自有已验证域名(不含二级域名)
	if h.Branding != nil {
		if icp, gongan, matched := h.Branding.FilingByCustomDomain(host); matched {
			return buildFiling(icp, gongan)
		}
	}
	// 3) 平台默认
	if h.Settings != nil {
		return buildFiling(
			h.Settings.String(systemsettings.CatGeneral, systemsettings.KeyICPNumber),
			h.Settings.String(systemsettings.CatGeneral, systemsettings.KeyGonganBeian),
		)
	}
	return nil
}

// RenderPreview 给编辑器用:接受一个"虚拟 page"(未入库的 layout),用同一渲染管线产出 HTML。
//
// 实现 SitePreviewRenderer 接口,从 SiteHandler.PreviewPage 调用。复用 loadTheme/loadOrg/buildResolver/isChatEnabled
// 等内部逻辑,确保预览效果与对外渲染一致。
func (h *SiteRenderHandler) RenderPreview(ctx context.Context, st *domainsite.Site, virtualPage *domainsite.Page, eng *renderengine.Engine) (string, error) {
	if eng == nil {
		eng = h.Engine
	}
	if eng == nil {
		return "", fmt.Errorf("render engine not initialized")
	}
	_ = ctx // 占位,目前 Engine.Render 不接 ctx;后续若 ArticleResolver 异步可扩展
	theme := h.loadTheme(st.ThemeID)
	org := h.loadOrg(st.TenantID)
	resolver := h.buildResolver(st)
	return eng.Render(renderengine.RenderInput{
		Site:        st,
		Page:        virtualPage,
		Theme:       theme,
		Org:         org,
		Articles:    resolver,
		ChatEnabled: false, // 预览不注入 widget.js,避免编辑器里弹气泡
		RouteBase:   "/s/" + st.Slug,
		// 预览无 gin.Context(拿不到访问 host),直接用站点自身备案 —— 编辑器预览的就是企业本站,
		// 与"自有域名访问"口径一致(resolveFiling 第 1 层);未填则 nil 不展示。
		Filing: buildFiling(st.ICPNumber, st.GonganBeian),
	})
}

// isChatEnabled 查 chat_settings 决定是否注入 widget.js;失败 / 没记录 / disabled → false。
func (h *SiteRenderHandler) isChatEnabled(st *domainsite.Site) bool {
	if h.Chat == nil {
		return false
	}
	s, err := h.Chat.GetOrInitSettings(st.TenantID, st.ID)
	if err != nil || s == nil {
		return false
	}
	return s.Enabled == 1
}

func (h *SiteRenderHandler) loadOrg(tenantID int64) *tenant.Organization {
	if h.Tenants == nil || tenantID <= 0 {
		return nil
	}
	o, err := h.Tenants.Get(tenantID)
	if err != nil {
		return nil
	}
	return o
}

func (h *SiteRenderHandler) buildResolver(st *domainsite.Site) renderengine.ArticleResolver {
	if h.Articles == nil {
		return nil
	}
	return &SiteArticleResolver{
		Articles: h.Articles,
		Sites:    h.Site,
		SiteSlug: st.Slug,
	}
}

// resolveRelatedArticles 拉同租户已发布文章里"最近 4 篇"作为相关推荐。
//
// 故意做最简实现:不算语义相似度(没向量检索),只按时间倒序剔除当前文章。
// 后续可加分类匹配 / tag 匹配 — 但此处给前端模板有可展示数据已够用。
//
// 返回值类型与 ArticleResolver.ResolveCollection 对齐(ArticleSummary),
// 模板里相关文章卡和首页 article_list 卡可共用 CSS。
func (h *SiteRenderHandler) resolveRelatedArticles(st *domainsite.Site, current *domainarticle.Article) []renderengine.ArticleSummary {
	if h.Articles == nil || st == nil || current == nil {
		return nil
	}
	// ListPublic 取已发布的 6 条(默认 newest),剔除当前后保留前 4 条
	rows, err := h.Articles.ListPublic(st.TenantID, domainarticle.CollectionFilter{}, nil, "newest", 6)
	if err != nil {
		return nil
	}
	out := make([]renderengine.ArticleSummary, 0, 4)
	for _, a := range rows {
		if a.ID == current.ID {
			continue
		}
		out = append(out, renderengine.ArticleSummary{
			ID:        a.ID,
			Title:     a.Title,
			Slug:      a.Slug,
			Summary:   a.Summary,
			CoverURL:  a.CoverURL,
			CreatedAt: a.CreatedAt.Format("2006-01-02"),
			URL:       "/s/" + st.Slug + "/articles/" + a.Slug,
		})
		if len(out) >= 4 {
			break
		}
	}
	return out
}

// extractHeaderAndCTA 从该 site 首页 layout 里抠 header_nav 和 cta 块,
// 给文章详情页套用同样的导航与底部 CTA,保持视觉一致性。
//
// 找不到就返回 nil — 文章页只会渲染最简单的版本。
func (h *SiteRenderHandler) extractHeaderAndCTA(siteID int64) (header *domainsite.BlockNode, cta *domainsite.BlockNode) {
	pages, err := h.Site.ListPages(siteID)
	if err != nil {
		return nil, nil
	}
	var home *domainsite.Page
	for i, p := range pages {
		if p.IsHome == 1 {
			home = &pages[i]
			break
		}
	}
	if home == nil && len(pages) > 0 {
		home = &pages[0]
	}
	if home == nil {
		return nil, nil
	}
	var nodes []domainsite.BlockNode
	if err := jsonUnmarshalLoose(home.Layout, &nodes); err != nil {
		return nil, nil
	}
	for i := range nodes {
		if nodes[i].Type == "header_nav" && header == nil {
			n := nodes[i]
			header = &n
		}
		if nodes[i].Type == "cta" && cta == nil {
			n := nodes[i]
			cta = &n
		}
	}
	return header, cta
}

// jsonUnmarshalLoose 把 []byte 反序列化到 v;nil/空 → nil 错误。
func jsonUnmarshalLoose(data []byte, v any) error {
	if len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, v)
}

// lookupPage 根据 sub_path 查页面。
//
//   - "/"     → is_home=1 的页面;若无,尝试 path="/"
//   - 其他   → 直接按 path 精确匹配
func (h *SiteRenderHandler) lookupPage(siteID int64, subPath string) (*domainsite.Page, error) {
	if subPath == "/" {
		pages, err := h.Site.ListPages(siteID)
		if err == nil {
			for i, p := range pages {
				if p.IsHome == 1 && p.Status == domainsite.StatusPublished {
					return &pages[i], nil
				}
			}
		}
	}
	return h.Site.GetPageByPath(siteID, subPath)
}

// normalizeSubPath 处理 gin wildcard 拿到的 sub_path,归一到与页面「存储态」一致的规范形式。
//
// 复用 domainsite.CanonicalPagePath 作为唯一口径,确保「查询态」与「存储态」不漂移:
// 曾因两处各写一份归一逻辑、写入侧不剥末尾斜杠(/about/ 存、/about 查)导致新建页面 404。
func normalizeSubPath(p string) string {
	return domainsite.CanonicalPagePath(p)
}

func pickPriority(isHome bool) string {
	if isHome {
		return "1.0"
	}
	return "0.8"
}

// simpleNotFoundHTML 给一段最小可看的 404 HTML(不依赖渲染引擎)。
func simpleNotFoundHTML(msg string) string {
	safe := strings.NewReplacer(
		"<", "&lt;", ">", "&gt;",
		"\"", "&quot;", "'", "&#39;",
	).Replace(msg)
	return `<!DOCTYPE html>
<html lang="zh-CN"><head><meta charset="UTF-8"><title>页面未找到</title>
<style>body{font-family:system-ui,sans-serif;display:flex;min-height:100vh;align-items:center;justify-content:center;margin:0;background:#f8fafc;color:#0f172a}.box{text-align:center;padding:32px}.code{font-size:64px;color:#94a3b8;margin:0}.msg{font-size:16px;color:#475569;margin-top:8px}</style>
</head><body><div class="box"><p class="code">404</p><p class="msg">` + safe + `</p></div></body></html>`
}
