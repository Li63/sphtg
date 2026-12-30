package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

// ErrCodeReadOnlyMember 是企业只读成员调用受限接口时的稳定错误码。
const ErrCodeReadOnlyMember = "read_only_member"

// PortalReadOnlyGuard 对 org_user 建立默认拒绝写操作的统一边界。
//
// 前端隐藏按钮只改善体验，不能承担授权职责；本守卫挂在整个 /portal 路由组上，
// org_user 仅能读取非敏感资源，并使用少量明确列出的个人状态/账号登录接口。
// org_admin 的现有行为不变。
func PortalReadOnlyGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		claims := MustClaims(c)
		if jwt.Role(claims.Role) != jwt.RoleOrgUser {
			c.Next()
			return
		}

		route := strings.TrimPrefix(c.FullPath(), "/api/v1/portal")
		if route == "" {
			route = strings.TrimPrefix(c.Request.URL.Path, "/api/v1/portal")
		}
		if readOnlyPortalAllowed(c.Request.Method, route) {
			c.Next()
			return
		}
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"error": "企业成员仅可查看，不能执行此操作",
			"code":  ErrCodeReadOnlyMember,
		})
	}
}

func readOnlyPortalAllowed(method, route string) bool {
	if method == http.MethodOptions {
		return true
	}

	if method == http.MethodGet || method == http.MethodHead {
		return !sensitiveReadOnlyRoute(route)
	}

	switch method {
	case http.MethodPost:
		switch route {
		case "/knowledge/search",
			"/media-square/orders/export",
			"/announcements/:id/popped",
			"/announcements/:id/dismiss",
			"/metric/accounts/by-cookie",
			"/metric/accounts/:id/check",
			"/metric/accounts/:id/browser-sessions",
			"/metric/login-sessions",
			"/metric/login-sessions/:id/confirm",
			"/metric/login-sessions/:id/captcha-solved",
			"/metric/browser-sessions/:id/save",
			"/selfmedia/accounts/by-cookie",
			"/selfmedia/login-sessions",
			"/selfmedia/login-sessions/:id/confirm":
			return true
		}
	case http.MethodPut:
		return route == "/metric/accounts/:id/name"
	case http.MethodDelete:
		switch route {
		case "/metric/login-sessions/:id",
			"/metric/browser-sessions/:id",
			"/selfmedia/login-sessions/:id":
			return true
		}
	}
	return false
}

func sensitiveReadOnlyRoute(route string) bool {
	if route == "/users" ||
		route == "/api-keys" ||
		strings.HasPrefix(route, "/api-keys/") ||
		route == "/media-square/facets" ||
		route == "/wechat-mp/bind-qrcode" ||
		route == "/customsite/sites/:id/plugin" ||
		route == "/selfmedia/accounts/:id/config-options" ||
		route == "/selfmedia/records/:id/debug-bundle" ||
		route == "/selfmedia/records/:id/viewer" {
		return true
	}
	if route == "/metric/tasks/:id/queries/:queryID/debug-bundle" {
		return true
	}
	for _, prefix := range []string{
		"/wallet",
		"/b2b-shop",
		"/media-square/resources",
		"/selfmedia/browser-sessions",
	} {
		if route == prefix || strings.HasPrefix(route, prefix+"/") {
			return true
		}
	}
	return false
}
