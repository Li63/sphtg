package middleware

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"

	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

const (
	idempotencyInProgress = "in_progress"
	idempotencyLockTTL    = 60 * time.Second
	maxIdempotencyKeyLen  = 128
)

// ForbidAPIKeyAuth blocks API-key-authenticated requests from accessing API key management routes.
func ForbidAPIKeyAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if IsAPIKeyAuth(c) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "API 密钥管理仅允许通过网页登录会话操作",
				"code":  "api_key_management_forbidden",
			})
			return
		}
		c.Next()
	}
}

// APIKeyRateLimit enforces a fixed-window per-API-key rate limit backed by Redis.
// It only applies to API-key-authenticated requests and fails open on Redis errors.
func APIKeyRateLimit(rdb *redis.Client, limit int, window time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !IsAPIKeyAuth(c) || rdb == nil || limit <= 0 || window <= 0 {
			c.Next()
			return
		}

		keyID := APIKeyID(c)
		now := time.Now()
		windowNanos := window.Nanoseconds()
		bucket := now.UnixNano() / windowNanos
		redisKey := fmt.Sprintf("ratelimit:apikey:%d:%d", keyID, bucket)

		ctx, cancel := context.WithTimeout(c.Request.Context(), 200*time.Millisecond)
		defer cancel()

		count, err := rdb.Incr(ctx, redisKey).Result()
		if err != nil {
			// Fail-open on Redis errors.
			c.Next()
			return
		}
		if count == 1 {
			_ = rdb.Expire(ctx, redisKey, window+time.Second).Err()
		}
		if count > int64(limit) {
			nextBucketStart := (bucket + 1) * windowNanos
			remainSec := int((nextBucketStart - now.UnixNano() + int64(time.Second) - 1) / int64(time.Second))
			if remainSec < 1 {
				remainSec = 1
			}
			c.Header("Retry-After", strconv.Itoa(remainSec))
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"error": "API 调用频率超限，请稍后重试",
				"code":  "rate_limit_exceeded",
			})
			return
		}
		c.Next()
	}
}

type cachedIdempotencyResponse struct {
	Status      int    `json:"status"`
	ContentType string `json:"content_type,omitempty"`
	Body        string `json:"body"`
}

type idempotencyResponseWriter struct {
	gin.ResponseWriter
	body bytes.Buffer
}

func (w *idempotencyResponseWriter) Write(b []byte) (int, error) {
	_, _ = w.body.Write(b)
	return w.ResponseWriter.Write(b)
}

func (w *idempotencyResponseWriter) WriteString(s string) (int, error) {
	_, _ = w.body.WriteString(s)
	return w.ResponseWriter.WriteString(s)
}

// IdempotencyGuard deduplicates requests carrying an Idempotency-Key header using Redis.
// Concurrent duplicate requests receive 409 Conflict; completed (<500) responses are replayed
// with X-Idempotency-Replayed: true; >=500 failures clear the key to allow safe retries.
func IdempotencyGuard(rdb *redis.Client, ttl time.Duration) gin.HandlerFunc {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	return func(c *gin.Context) {
		if rdb == nil {
			c.Next()
			return
		}
		rawKey := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
		if rawKey == "" {
			c.Next()
			return
		}
		if len(rawKey) > maxIdempotencyKeyLen {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
				"error": "Idempotency-Key 长度不能超过 128 个字符",
				"code":  "invalid_idempotency_key",
			})
			return
		}

		var tenantID int64
		if v, ok := c.Get(ContextKeyClaims); ok {
			if cl, ok := v.(*jwt.GeoClaims); ok && cl != nil {
				tenantID = cl.TenantID
			}
		}

		sum := sha256.Sum256([]byte(rawKey))
		redisKey := fmt.Sprintf("idempotency:%d:%s:%s:%s", tenantID, c.Request.Method, c.Request.URL.Path, hex.EncodeToString(sum[:]))

		ctx, cancel := context.WithTimeout(c.Request.Context(), 300*time.Millisecond)
		acquired, err := rdb.SetNX(ctx, redisKey, idempotencyInProgress, idempotencyLockTTL).Result()
		cancel()
		if err != nil {
			// Fail-open on Redis errors.
			c.Next()
			return
		}

		if !acquired {
			getCtx, getCancel := context.WithTimeout(c.Request.Context(), 300*time.Millisecond)
			val, getErr := rdb.Get(getCtx, redisKey).Result()
			getCancel()
			if getErr != nil {
				c.Next()
				return
			}
			if val == idempotencyInProgress {
				c.AbortWithStatusJSON(http.StatusConflict, gin.H{
					"error": "相同 Idempotency-Key 的请求正在处理中，请勿重复提交",
					"code":  "idempotency_in_progress",
				})
				return
			}
			var cached cachedIdempotencyResponse
			if unmarshalErr := json.Unmarshal([]byte(val), &cached); unmarshalErr == nil && cached.Status > 0 {
				contentType := cached.ContentType
				if contentType == "" {
					contentType = "application/json; charset=utf-8"
				}
				c.Header("X-Idempotency-Replayed", "true")
				c.Data(cached.Status, contentType, []byte(cached.Body))
				c.Abort()
				return
			}
			c.Next()
			return
		}

		writer := &idempotencyResponseWriter{ResponseWriter: c.Writer}
		c.Writer = writer
		c.Next()

		status := writer.Status()
		saveCtx, saveCancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer saveCancel()

		if status == 0 || status >= http.StatusInternalServerError {
			_ = rdb.Del(saveCtx, redisKey).Err()
			return
		}

		payload, marshalErr := json.Marshal(cachedIdempotencyResponse{
			Status:      status,
			ContentType: writer.Header().Get("Content-Type"),
			Body:        writer.body.String(),
		})
		if marshalErr != nil {
			_ = rdb.Del(saveCtx, redisKey).Err()
			return
		}
		_ = rdb.Set(saveCtx, redisKey, payload, ttl).Err()
	}
}
