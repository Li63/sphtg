// Package middleware 持有 gin 中间件。
package middleware

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/apikey"
	"github.com/yuanxujie/geo-system/internal/domain/auth"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

// Cookie 名约定。
const (
	CookieAdmin  = "geo_admin_token"
	CookiePortal = "geo_portal_token"
	CookieAgent  = "geo_agent_token"

	// ContextKeyClaims gin context 中存放 *jwt.GeoClaims 的 key。
	ContextKeyClaims = "geo_claims"
	// ContextKeyAPIKeyID gin context 中存放 API Key ID (int64) 的 key。
	ContextKeyAPIKeyID = "geo_api_key_id"
	// ContextKeyAuthType gin context 中存放鉴权方式 ("jwt" / "api_key") 的 key。
	ContextKeyAuthType = "geo_auth_type"

	AuthTypeJWT    = "jwt"
	AuthTypeAPIKey = "api_key"
)

// AuthConfig 鉴权中间件配置。
type AuthConfig struct {
	Svc        *auth.Service
	APIKeys    apikey.Resolver
	CookieName string // CookieAdmin / CookiePortal
	// AllowRoles 限制可通过的角色集合。空 = 所有角色都可。
	AllowRoles []jwt.Role
}

// Auth 校验 cookie / Authorization / X-API-Key 中的 JWT 或 API Key,把 claims 存到 ctx。
//
// 失败:401。角色不匹配:403。
func Auth(cfg AuthConfig) gin.HandlerFunc {
	allowed := make(map[jwt.Role]struct{}, len(cfg.AllowRoles))
	for _, r := range cfg.AllowRoles {
		allowed[r] = struct{}{}
	}

	return func(c *gin.Context) {
		token := extractToken(c, cfg.CookieName)
		if token == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "missing token"})
			return
		}
		if strings.HasPrefix(token, apikey.KeyPrefix) {
			if cfg.APIKeys == nil {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
					"error": "api key not allowed on this endpoint",
					"code":  "api_key_not_allowed",
				})
				return
			}
			resolveCtx, resolveCancel := context.WithTimeout(c.Request.Context(), time.Second)
			defer resolveCancel()
			res, err := cfg.APIKeys.Resolve(resolveCtx, token, c.ClientIP())
			if err != nil {
				msg, code := mapAPIKeyAuthError(err)
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
					"error": msg,
					"code":  code,
				})
				return
			}
			if len(allowed) > 0 {
				if _, ok := allowed[res.Role]; !ok {
					c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "role not allowed"})
					return
				}
			}
			c.Set(ContextKeyClaims, &jwt.GeoClaims{
				UserID:   res.UserID,
				TenantID: res.TenantID,
				Role:     string(res.Role),
			})
			c.Set(ContextKeyAPIKeyID, res.KeyID)
			c.Set(ContextKeyAuthType, AuthTypeAPIKey)
			c.Next()
			return
		}
		claims, err := cfg.Svc.Parse(token)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid token"})
			return
		}
		// 黑名单(登出后立即生效)
		ctx, cancel := context.WithTimeout(c.Request.Context(), 200*time.Millisecond)
		defer cancel()
		if cfg.Svc.IsBlacklisted(ctx, token) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "token revoked"})
			return
		}
		// 数据库会话版本是停用用户、重置密码和角色变更后的即时失效兜底。
		// 不能复用上面的 Redis 超时 context（该 context 可能已经接近 deadline）。
		sessionCtx, sessionCancel := context.WithTimeout(c.Request.Context(), time.Second)
		defer sessionCancel()
		if !cfg.Svc.IsSessionCurrent(sessionCtx, claims) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": "session revoked",
				"code":  "session_revoked",
			})
			return
		}
		if len(allowed) > 0 {
			if _, ok := allowed[jwt.Role(claims.Role)]; !ok {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "role not allowed"})
				return
			}
		}
		c.Set(ContextKeyClaims, claims)
		c.Set(ContextKeyAuthType, AuthTypeJWT)
		c.Next()
	}
}

func mapAPIKeyAuthError(err error) (msg, code string) {
	switch {
	case errors.Is(err, apikey.ErrKeyExpired):
		return "api key expired", "api_key_expired"
	case errors.Is(err, apikey.ErrKeyRevoked):
		return "api key revoked", "api_key_revoked"
	case errors.Is(err, apikey.ErrUserDisabled):
		return "bound user disabled", "user_disabled"
	default:
		return "invalid api key", "invalid_api_key"
	}
}

// extractToken 优先 Cookie,其次 Authorization(Bearer 或裸 geo_pk_),再次 X-API-Key,最后查询参数 api_key(仅 geo_pk_)。
func extractToken(c *gin.Context, cookieName string) string {
	if cookieName != "" {
		if v, err := c.Cookie(cookieName); err == nil && v != "" {
			return v
		}
	}
	auth := strings.TrimSpace(c.GetHeader("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	if strings.HasPrefix(auth, apikey.KeyPrefix) {
		return auth
	}
	if key := strings.TrimSpace(c.GetHeader("X-API-Key")); key != "" {
		return key
	}
	if qKey := strings.TrimSpace(c.Query("api_key")); strings.HasPrefix(qKey, apikey.KeyPrefix) {
		return qKey
	}
	return ""
}

// IsAPIKeyAuth 判断当前请求是否通过 API Key 鉴权。
func IsAPIKeyAuth(c *gin.Context) bool {
	return c.GetString(ContextKeyAuthType) == AuthTypeAPIKey
}

// APIKeyID 返回当前请求使用的 API Key ID（非 API Key 鉴权时返回 0）。
func APIKeyID(c *gin.Context) int64 {
	return c.GetInt64(ContextKeyAPIKeyID)
}

// MustClaims 从 ctx 取 claims。未通过 Auth 中间件就调会 panic。
func MustClaims(c *gin.Context) *jwt.GeoClaims {
	v, ok := c.Get(ContextKeyClaims)
	if !ok {
		panic("middleware.MustClaims called without Auth")
	}
	return v.(*jwt.GeoClaims)
}
