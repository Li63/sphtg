// tenant_gate.go portal / agent 路由的"租户有效性 + 类别"门禁。
//
// 紧跟在 Auth 中间件后:
//   - 租户不存在 / 已软删 → 401
//   - 租户类别(org_type)与本路由组期望不符 → 403 + error_code=wrong_tenant_type
//     (portal 期望 enterprise,agent 期望 agent;防止持企业角色 token 落到代理租户、反之亦然)
//   - 租户 status=0(被超管停用) → 403 + error_code=tenant_suspended
//   - 服务期已过(service_expires_at < now) → 403 + error_code=tenant_expired
//
// super_admin 不经过此中间件(它走 /admin 路径)。
package middleware

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// TenantGate 租户有效性 + 类别检查。
//
// expectOrgType 为期望的组织类别:portal 组传 "enterprise",agent 组传 "agent";
// 传 "" 则跳过类别校验(仅做存在/停用/到期检查),保持向后兼容。
func TenantGate(svc *tenant.Service, expectOrgType string) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims := MustClaims(c)
		if claims.TenantID <= 0 {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "no tenant context",
				"code":  "no_tenant",
			})
			return
		}
		o, err := svc.Get(claims.TenantID)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": "您所在的企业账号不存在,请联系平台运营",
				"code":  "tenant_not_found",
			})
			return
		}
		// 类别门禁:防止"持企业角色 token 落到代理租户"(或反之)绕过域边界访问错域接口。
		if expectOrgType != "" && o.OrgType != expectOrgType {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "账号类别与访问入口不匹配",
				"code":  "wrong_tenant_type",
			})
			return
		}
		if o.Status != 1 {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "您所在的企业已被停用,请联系平台运营",
				"code":  "tenant_suspended",
			})
			return
		}
		// 已迁出到独立部署节点的企业:中心侧只读归档 + 禁止访问(防中心/node 双写分叉)。
		// 仅 org_type='enterprise' 会被标 migrated;数据仍保留在中心供超管/宽限期查阅。
		if o.Migrated() {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "您所在的企业数据已迁移至独立部署节点,请使用新的节点地址登录",
				"code":  "tenant_migrated",
			})
			return
		}
		if o.ServiceExpiresAt != nil && time.Now().After(*o.ServiceExpiresAt) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error":              "企业服务已到期,如需续期请联系平台运营",
				"code":               "tenant_expired",
				"service_expires_at": *o.ServiceExpiresAt,
			})
			return
		}
		c.Next()
	}
}
