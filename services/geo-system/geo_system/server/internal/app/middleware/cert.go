// cert.go portal 「企业认证」门禁。
//
// 紧跟在 Auth / TenantGate 之后,挂在"对外发布 / 媒体广场投放"等高风险写操作路由前:
//   - 企业 cert_status != verified → 403 + error_code=cert_unverified
//
// 设计取舍:认证门禁只拦"对外/扣费"类动作,不拦浏览与配置(企业可登录、攒草稿、配置),
// 因此采用"按路由挂载"而非"整组拦截",最小化对未认证企业日常使用的打扰。
//
// super_admin 不经过此中间件(它走 /admin 路径)。
package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// CertStatusVerified 认证通过态(与 tenant 域 cert_status 取值保持一致)。
const CertStatusVerified = "verified"

// CertVerifiedGate 校验当前租户的企业认证已通过(cert_status=verified)。
//
// 用法(按需挂在高风险写操作路由前):
//
//	portalG.POST("/media-square/orders", middleware.CertVerifiedGate(a.tenantSvc), mediaSquareH.Place)
func CertVerifiedGate(svc *tenant.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		cl := MustClaims(c)
		if svc == nil || cl.TenantID <= 0 {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "企业账号异常,请联系平台运营",
				"code":  "no_tenant",
			})
			return
		}
		o, err := svc.Get(cl.TenantID)
		if err != nil || o == nil {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "企业账号异常,请联系平台运营",
				"code":  "tenant_not_found",
			})
			return
		}
		if o.CertStatus != CertStatusVerified {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "企业认证尚未通过,完成认证审核后方可对外发布/投放",
				"code":  "cert_unverified",
			})
			return
		}
		c.Next()
	}
}
