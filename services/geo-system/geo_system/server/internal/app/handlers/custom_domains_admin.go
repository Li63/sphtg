// custom_domains_admin.go 超管「客户自有域名」运维接口。
//
// 路由(app.go 装配,super_admin 鉴权):
//
//	POST /api/v1/admin/custom-domains/reconcile  强制重写 server_name 清单 + nginx reload
//	GET  /api/v1/admin/custom-domains             查看当前已接入(会被 nginx 接管)的客户域名
//
// 平时域名增删/校验后 reconciler 会自动对账,这里仅供运维应急(如手动改过 nginx、
// reload 曾失败需补一刀)。未启用 nginx 对账(site.nginx_reconcile_enabled=false)时返回 503。
package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/infra/nginx"
)

// CustomDomainsAdminHandler 依赖 nginx reconciler。
//
// ReconcilerFn 优先(支持「一键配置」运行时热构造 reconciler、零重启即生效);为 nil 时回落 Reconciler。
// 取到 nil 表示未启用对账。
type CustomDomainsAdminHandler struct {
	Reconciler   *nginx.Reconciler
	ReconcilerFn func() *nginx.Reconciler
}

// reconciler 取当前生效的 reconciler(热值优先)。
func (h *CustomDomainsAdminHandler) reconciler() *nginx.Reconciler {
	if h.ReconcilerFn != nil {
		if r := h.ReconcilerFn(); r != nil {
			return r
		}
	}
	return h.Reconciler
}

// Reconcile POST /api/v1/admin/custom-domains/reconcile
// 同步执行一次对账(渲染清单 → nginx -t → reload),返回结果与当前域名集合。
func (h *CustomDomainsAdminHandler) Reconcile(c *gin.Context) {
	r := h.reconciler()
	if r == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "未启用客户域名对账(可在系统状态→自有域名 HTTPS 一键配置)"})
		return
	}
	if err := r.Apply(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "domains": r.Domains()})
}

// List GET /api/v1/admin/custom-domains
// 返回当前应被 nginx 接管的客户域名(已校验白标 + 已发布且有 ICP 的企业官网)。
func (h *CustomDomainsAdminHandler) List(c *gin.Context) {
	r := h.reconciler()
	if r == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "未启用客户域名对账(可在系统状态→自有域名 HTTPS 一键配置)"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"domains": r.Domains()})
}
