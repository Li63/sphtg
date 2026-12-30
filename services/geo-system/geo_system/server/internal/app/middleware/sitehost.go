// sitehost.go 自定义域名路由中间件。
//
// 当请求的 Host header 不是平台主域时,把它当作"某个 site 的自定义域名":
//   - 反查 sites 表(custom_domain 索引)
//   - 命中 → URL 改写为 /s/{slug}{原始路径},再继续走 r.HandleContext
//   - 不命中 → 走默认处理(SPA / API),不阻断
//
// 平台主域识别:cfg.Site.URL 解析出 host;或环境变量 GEO_PRIMARY_HOST。
// 此中间件挂在最外层,在所有路由之前。
package middleware

import (
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/site"
)

// SiteResolver 按 host 反查已发布企业官网(*site.Service 实现;接口化便于单测与解耦)。
type SiteResolver interface {
	GetSiteByCustomDomain(host string) (*site.Site, error)
}

// SiteHostConfig 配置项。
type SiteHostConfig struct {
	Sites          SiteResolver
	PrimaryHosts   []string // 平台主域列表(精确匹配,大小写无关)
	PrimaryDomains []string // 主域(suffix 匹配)如 "geo.example.com" → "x.geo.example.com" 也算主域
}

// SiteHost 中间件:按 Host 把自定义域名请求转发到 /s/{slug}/ 内部路径(命中已发布企业官网)。
//
// 关键:gin 在中间件执行前就**已按原始 path 选定了 handler**(如 `/` → 跳转 /portal/ 的 SPA handler)。
// 只把 c.Request.URL.Path 改成 /s/{slug} 并不会改变已选定的 handler —— 必须用 engine.HandleContext(c)
// 按新 path **重新进入路由**,命中 /s/:slug 的 storefront SSR,然后 c.Abort() 掉原链(否则原 / handler
// 会继续执行、把响应又跳到 /portal/login)。这是企业 AI 官网自定义域名一直打到登录页的根因修复。
func SiteHost(engine *gin.Engine, cfg SiteHostConfig) gin.HandlerFunc {
	primaryExact := make(map[string]bool, len(cfg.PrimaryHosts))
	for _, h := range cfg.PrimaryHosts {
		primaryExact[strings.ToLower(strings.TrimSpace(h))] = true
	}
	return func(c *gin.Context) {
		// 已是 storefront 内部路径(/s/...):放行。这既是 HandleContext 重入后的出口(防 /s//s/ 死循环),
		// 也允许平台域直接访问 /s/:slug 预览。
		if p := c.Request.URL.Path; p == "/s" || strings.HasPrefix(p, "/s/") {
			c.Next()
			return
		}
		// 平台保留路径:在企业自有域名上必须直达后端真实路由/handler,不能被当作 storefront 页面
		// 改写成 /s/{slug}{path}(改写后只会命中 /s/:slug 的 GET storefront,既无 POST 也无这些
		// 静态名 → gin 默认 404)。覆盖公开站点 API(AI 客服 chat/* 与建站表单 lead)、顶层自托管
		// 静态资源、运行时直取的 /uploads 资产(如 chat/init 返回的 agent_avatar)。详见 isReservedPlatformPath。
		if isReservedPlatformPath(c.Request.URL.Path) {
			c.Next()
			return
		}
		host := strings.ToLower(c.Request.Host)
		// 去掉 :port
		if i := strings.Index(host, ":"); i >= 0 {
			host = host[:i]
		}
		if host == "" {
			c.Next()
			return
		}
		if primaryExact[host] {
			c.Next()
			return
		}
		for _, d := range cfg.PrimaryDomains {
			d = strings.ToLower(strings.TrimSpace(d))
			if d != "" && (host == d || strings.HasSuffix(host, "."+d)) {
				c.Next()
				return
			}
		}
		// 自定义域名 → 反查已发布 site(GetSiteByCustomDomain 内含 status=published 过滤)
		if cfg.Sites == nil {
			c.Next()
			return
		}
		st, err := cfg.Sites.GetSiteByCustomDomain(host)
		if err != nil || st == nil {
			// 不是企业官网域名(可能是代理白标域名等)→ 放行,交给后续 SPA / 品牌解析处理。
			c.Next()
			return
		}
		// 改写 URL:把原始 path 变成 /s/{slug}{path},再按新 path 重新路由到 storefront SSR。
		origPath := c.Request.URL.Path
		if origPath == "" || origPath == "/" {
			origPath = ""
		}
		c.Request.URL.Path = "/s/" + st.Slug + origPath
		c.Request.URL.RawPath = ""
		engine.HandleContext(c) // 按新 path 重新进入路由(命中 /s/:slug)
		c.Abort()               // 阻止原 path 选定的 handler(/ → 跳 /portal/)继续执行
	}
}

// isReservedPlatformPath 判断 path 是否为「平台保留路径」——这些路径在企业自有域名上必须直达
// 后端真实路由,绝不能被 SiteHost 当作 storefront 页面改写成 /s/{slug}{path}。
//
// 背景:自有域名经 nginx `location /` 全量反代到后端(含 /api/*),SiteHost 此前把所有非 /s/ 路径
// 一律改写并重路由;但下列路径在后端各有真实顶层路由,改写后只会命中 /s/:slug 的 GET storefront
// (无 POST、也无这些静态名)→ gin 默认 404。典型受害者:AI 客服 POST /api/v1/public/sites/:slug/chat/init、
// /widget.js、/leaflet.* 等。改写它们属中间件过度匹配,这里精确豁免、走 c.Next() 让原匹配路由执行。
//
// 【严禁加入 /_assets/】:自有域名上 SSR 把正文图片的 /uploads/ 改写成 /_assets/(routeBase 为空,
// 见 render/site/engine.go rewriteAssetURLs),这些 /_assets/ 正依赖 SiteHost 改写成 /s/{slug}/_assets/
// 再由站点资产 handler 兜底;若豁免 /_assets/,自有域名上正文配图会全部 404。
//
// 维护提醒:顶层静态资源清单须与 app.go 顶层 r.GET 注册(/widget.js /ghs.png /leaflet.* /cmap.js)
// 保持同步——新增顶层静态路由时同步加入此处,否则又会在自有域名上 404。
func isReservedPlatformPath(p string) bool {
	// 公开站点 API:AI 客服 chat/init|send|feedback|lead 与建站表单 lead 都在 /api/v1/public 下。
	// 只豁免 public 前缀(不豁免 admin/agent/portal API),保持自有域名最小攻击面。
	if strings.HasPrefix(p, "/api/v1/public/") {
		return true
	}
	// 顶层只读上传资产:运行时由客户端 JS 直接以 /uploads/... 加载(如 chat/init 返回的 agent_avatar),
	// 不经 SSR 的 /uploads→/_assets 改写,故须单独豁免(app.go 已注册顶层 /uploads 静态路由)。
	if strings.HasPrefix(p, "/uploads/") {
		return true
	}
	// 平台自托管的顶层静态资源(企业自有域名 SSR 页面以绝对路径 <script src="/widget.js"> 等引用)。
	switch p {
	case "/widget.js", "/ghs.png", "/leaflet.js", "/leaflet.css", "/cmap.js":
		return true
	}
	return false
}

// ParseHostsFromURL 给 main / app 装配用:从 cfg.Site.URL 解析出 primary host。
func ParseHostsFromURL(siteURL string) []string {
	if siteURL == "" {
		return nil
	}
	u, err := url.Parse(siteURL)
	if err != nil {
		return nil
	}
	host := u.Hostname()
	if host == "" {
		return nil
	}
	return []string{host}
}
