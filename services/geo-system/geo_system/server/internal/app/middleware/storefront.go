// storefront.go portal「立门面」功能开关中间件。
//
// 超管在 admin OrgsView 里把企业的 storefront_enabled 设为 0,
// 该企业下所有访问 /api/v1/portal/(sites|article-collections|leads|chat-*|themes|site-templates|...)
// 的 portal 请求都被本中间件拦下,返回 403 + 友好提示。
//
// 不影响其他模块(企业认证 / 知识库 / 文章 / 关键词矩阵 / 平台账号 等)。
package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// StorefrontGate 校验当前租户的 storefront_enabled。
//
// 用法:挂在所有 storefront 相关 portal 路由前。MustClaims 已确保有 tenant_id。
//
//	siteGroup := portalG.Group("", middleware.StorefrontGate(a.tenantSvc))
//	siteGroup.GET("/sites", siteH.List)
//	...
func StorefrontGate(svc *tenant.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		cl := MustClaims(c)
		// 统一返回 {error: 友好中文, code: 稳定机器码, msg: 兼容老字段}:
		// 前端 client.ts friendlyMessage 先按 code 命中 FRIENDLY_BY_CODE,再回落 error,
		// 故必须带 code,否则 toast 会把机器码原样弹给用户(与 cert.go / tenant_gate.go 约定一致)。
		if svc == nil || cl.TenantID <= 0 {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "「立门面」功能未开通,请联系平台运营开通",
				"code":  "storefront_not_enabled",
				"msg":   "「立门面」功能未开通,请联系平台运营开通",
			})
			return
		}
		o, err := svc.Get(cl.TenantID)
		if err != nil || o == nil {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "企业账号异常,请联系平台运营",
				"code":  "tenant_not_found",
				"msg":   "企业账号异常,请联系平台运营",
			})
			return
		}
		if o.StorefrontEnabled != 1 {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "「立门面」功能未开通,请联系平台运营开通",
				"code":  "storefront_not_enabled",
				"msg":   "「立门面」功能未开通,请联系平台运营开通",
			})
			return
		}
		c.Next()
	}
}
