package middleware

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/audit"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

// AgentAudit 记录代理端「成功的写请求(POST/PUT/PATCH/DELETE)」到审计日志。
// 必须挂在 Auth 之后(依赖 claims);异步写入,best-effort,不影响主流程。
// path 取路由模式(c.FullPath,如 /api/v1/agent/customers/:id),稳定且不泄露具体 id。
func AgentAudit(svc *audit.Service) gin.HandlerFunc {
	return mutationAudit(svc, false)
}

// AdminAudit records successful central-admin mutations in the existing audit
// ledger. It records the concrete URL path so an organization/account target is
// attributable, but never reads query parameters or the request body, so
// cookies and proxy credentials cannot enter logs.
func AdminAudit(svc *audit.Service) gin.HandlerFunc {
	return mutationAudit(svc, true)
}

func mutationAudit(svc *audit.Service, centralAdmin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		if svc == nil {
			return
		}
		switch c.Request.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			return
		}
		if c.Writer.Status() >= 400 {
			return
		}
		v, ok := c.Get(ContextKeyClaims)
		if !ok {
			return
		}
		cl, ok := v.(*jwt.GeoClaims)
		if !ok || cl == nil {
			return
		}
		auditTenantID := cl.TenantID
		auditPath := c.FullPath()
		if centralAdmin {
			auditTenantID = 0
			auditPath = c.Request.URL.Path
		}
		entry := &audit.Log{
			ActorUserID:   cl.UserID,
			AgentTenantID: auditTenantID,
			Action:        c.Request.Method,
			Path:          auditPath,
			Status:        c.Writer.Status(),
			IP:            c.ClientIP(),
			CreatedAt:     time.Now(),
		}
		go func() { _ = svc.Write(entry) }()
	}
}
