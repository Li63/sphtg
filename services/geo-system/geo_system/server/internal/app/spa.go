// spa.go 把 embed 的 admin-web/portal-web SPA 挂到 gin engine。
//
// SPA 路由 fallback 策略:
//   - 明确 asset 扩展名(.js/.css/.png/.svg/.woff/...) 不存在 → 404
//     (不能 fallback 到 index.html,否则浏览器 dynamic import 会拿到 HTML 解析失败 → 死循环)
//   - 无扩展名 / .html 的路径(SPA history mode 内部路由)不存在 → 返回 index.html
package app

import (
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// mountSPAs 把 admin/portal 两个 SPA 挂到 /admin/* 与 /portal/*,根路径跳 /portal/。
//
// isNode=true(独立部署节点)时不挂载 /agent SPA:节点不部署中心代理控制台(agent-web),
// 节点运营者用 node 版 admin-web 管理本地客户,/agent 在节点上无意义,故不对外提供。
func mountSPAs(r *gin.Engine, isNode bool) {
	if adminSub, err := fs.Sub(AdminFS(), "admin-web/dist"); err == nil {
		mountSPA(r, "/admin", adminSub)
	}
	if portalSub, err := fs.Sub(PortalFS(), "portal-web/dist"); err == nil {
		mountSPA(r, "/portal", portalSub)
	}
	if !isNode {
		if agentSub, err := fs.Sub(AgentFS(), "agent-web/dist"); err == nil {
			mountSPA(r, "/agent", agentSub)
		}
	}
	r.GET("/", func(c *gin.Context) {
		c.Redirect(http.StatusTemporaryRedirect, "/portal/")
	})
}

// 已知 asset 扩展名;不在此列表的"路径"被认为是 SPA history route,fallback 到 index.html。
var assetExtSet = map[string]bool{
	".js": true, ".mjs": true, ".css": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true,
	".svg": true, ".ico": true, ".webp": true, ".avif": true,
	".woff": true, ".woff2": true, ".ttf": true, ".otf": true, ".eot": true,
	".map": true, ".json": true, ".txt": true,
	".mp3": true, ".mp4": true, ".webm": true,
	".wasm": true,
}

func isAssetPath(rel string) bool {
	return assetExtSet[strings.ToLower(path.Ext(rel))]
}

// mountSPA 把 fsys 挂到 prefix(如 "/admin")下。
func mountSPA(r *gin.Engine, prefix string, fsys fs.FS) {
	r.GET(prefix+"/*filepath", func(c *gin.Context) {
		rel := strings.TrimPrefix(c.Request.URL.Path, prefix+"/")
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" || strings.HasSuffix(rel, "/") {
			rel = "index.html"
		}
		rel = path.Clean(rel)
		if strings.HasPrefix(rel, "../") || rel == ".." {
			c.Status(http.StatusForbidden)
			return
		}

		if err := serveAsset(c, fsys, rel); err == nil {
			return
		}

		// 明确 asset 扩展名(.js / .css / 图片 / 字体 / map ...) 不存在 → 404。
		// 关键:不能 fallback 到 index.html,否则浏览器 dynamic import 拿到 HTML,
		// 解析失败 → router.onError 触发 reload → 又拿同一个不存在的 chunk → 死循环。
		if isAssetPath(rel) {
			c.Status(http.StatusNotFound)
			return
		}

		// SPA history mode fallback(无扩展名 / .html 路径)
		if err := serveAsset(c, fsys, "index.html"); err != nil {
			c.Status(http.StatusNotFound)
		}
	})
}

func serveAsset(c *gin.Context, fsys fs.FS, name string) error {
	f, err := fsys.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fs.ErrNotExist
	}

	writeAsset(c, name, f, info.Size())
	return nil
}

func writeAsset(c *gin.Context, name string, src io.Reader, size int64) {
	ct := mime.TypeByExtension(path.Ext(name))
	if ct == "" {
		ct = "application/octet-stream"
	}
	c.Header("Content-Type", ct)
	c.Header("Content-Length", strconv.FormatInt(size, 10))
	if name == "index.html" {
		c.Header("Cache-Control", "no-store, no-cache, must-revalidate")
		c.Header("Pragma", "no-cache")
		c.Header("Expires", "0")
	} else {
		// vite 产物文件名带 hash,immutable 长缓存(1 年),升级时 hash 变,自然刷新。
		c.Header("Cache-Control", "public, max-age=31536000, immutable")
	}
	c.Status(http.StatusOK)
	_, _ = io.Copy(c.Writer, src)
}
