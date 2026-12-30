package middleware

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"

	"github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/domain/user"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

const (
	desktopActorKey   = "geo.desktop_actor"
	maxDesktopBodyLen = (2 << 20) + (128 << 10)
)

// DesktopActor 是已通过设备 token、用户状态与 Ed25519 请求证明的桌面调用者。
type DesktopActor struct {
	TenantID      int64
	UserID        int64
	Role          string
	DeviceID      string
	ClientVersion string
}

func MustDesktopActor(c *gin.Context) DesktopActor {
	value, ok := c.Get(desktopActorKey)
	if !ok {
		panic("desktop actor missing from authenticated route")
	}
	actor, ok := value.(DesktopActor)
	if !ok {
		panic("desktop actor has unexpected type")
	}
	return actor
}

type DesktopAuthConfig struct {
	Service *desktoplogin.Service
	Users   *user.Service
	Tenants *tenant.Service
	Nonces  desktoplogin.NonceStore
}

// DesktopAuth 同时校验短期设备 token、用户即时状态和设备私钥请求签名。
func DesktopAuth(cfg DesktopAuthConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if cfg.Service == nil || cfg.Users == nil || cfg.Nonces == nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"code": "desktop_auth_unavailable", "error": "桌面认证服务未就绪"})
			return
		}
		authorization := strings.TrimSpace(c.GetHeader("Authorization"))
		if !strings.HasPrefix(authorization, "Bearer ") {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": "invalid_device_token", "error": "设备登录已失效，请重新登录"})
			return
		}
		token := strings.TrimSpace(strings.TrimPrefix(authorization, "Bearer "))
		device, err := cfg.Service.LookupAccess(c.Request.Context(), token)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": "invalid_device_token", "error": "设备登录已失效，请重新登录"})
			return
		}
		current, err := cfg.Users.Get(device.UserID)
		if err != nil || current.Status != 1 || current.TenantID != device.TenantID || current.SessionVersion != device.UserSessionVersion {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": "user_session_changed", "error": "企业账号状态已变更，请重新登录"})
			return
		}
		role := jwt.Role(current.Role)
		if role != jwt.RoleOrgAdmin && role != jwt.RoleOrgUser {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "role_mismatch", "error": "当前账号不是企业用户"})
			return
		}
		if cfg.Tenants != nil {
			org, tenantErr := cfg.Tenants.Get(device.TenantID)
			if tenantErr != nil || org == nil || org.Status != 1 || org.OrgType != "enterprise" || org.Expired() {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "tenant_unavailable", "error": "企业已停用或服务已到期"})
				return
			}
		}
		deviceHeader := strings.TrimSpace(c.GetHeader("X-Geo-Device-Id"))
		if deviceHeader == "" || deviceHeader != device.ID {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": "device_mismatch", "error": "设备身份不匹配"})
			return
		}
		body, readErr := readAndRestoreDesktopBody(c)
		if readErr != nil {
			c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"code": "request_too_large", "error": "请求内容过大"})
			return
		}
		timestamp, parseErr := strconv.ParseInt(strings.TrimSpace(c.GetHeader("X-Geo-Timestamp")), 10, 64)
		if parseErr != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": "invalid_request_proof", "error": "设备请求签名无效"})
			return
		}
		proof := desktoplogin.RequestProof{
			Method: c.Request.Method, RequestURI: c.Request.URL.RequestURI(), Body: body,
			Timestamp: timestamp, Nonce: c.GetHeader("X-Geo-Nonce"), AccessToken: token,
			Signature: c.GetHeader("X-Geo-Signature"),
		}
		if err := desktoplogin.VerifyRequest(c.Request.Context(), device.PublicKey, device.ID, proof, time.Now(), cfg.Nonces); err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": "invalid_request_proof", "error": "设备请求签名无效或已重放"})
			return
		}
		clientVersion := strings.TrimSpace(c.GetHeader("X-Geo-Client-Version"))
		if clientVersion == "" {
			clientVersion = device.ClientVersion
		}
		cfg.Service.TouchDevice(c.Request.Context(), device.ID, c.ClientIP(), clientVersion)
		c.Header("Cache-Control", "no-store")
		c.Set(desktopActorKey, DesktopActor{TenantID: device.TenantID, UserID: device.UserID, Role: current.Role, DeviceID: device.ID, ClientVersion: clientVersion})
		c.Next()
	}
}

func readAndRestoreDesktopBody(c *gin.Context) ([]byte, error) {
	if c.Request.Body == nil {
		return nil, nil
	}
	limit := maxDesktopBodyLen
	if c.FullPath() == "/api/v1/desktop/metric/queries/:id/screenshot" {
		limit = 10 << 20
		if c.ContentType() == "application/json" {
			limit = (limit+2)/3*4 + 1024
		}
	}
	limited := io.LimitReader(c.Request.Body, int64(limit)+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if len(body) > limit {
		return nil, io.ErrUnexpectedEOF
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	return body, nil
}

// RedisDesktopNonceStore 使用 SET NX 实现跨实例请求重放保护。
type RedisDesktopNonceStore struct {
	Client *redis.Client
}

func (s RedisDesktopNonceStore) UseNonce(ctx context.Context, deviceID, nonce string, ttl time.Duration) (bool, error) {
	if s.Client == nil {
		return false, errors.New("desktop nonce store unavailable")
	}
	sum := sha256.Sum256([]byte(nonce))
	key := "geo:desktop:nonce:" + deviceID + ":" + hex.EncodeToString(sum[:])
	return s.Client.SetNX(ctx, key, "1", ttl).Result()
}
