package middleware

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"

	"github.com/yuanxujie/geo-system/internal/domain/apikey"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

type stubAPIKeyResolver struct {
	res *apikey.ResolvedKey
	err error
}

func (s stubAPIKeyResolver) Resolve(_ context.Context, _, _ string) (*apikey.ResolvedKey, error) {
	return s.res, s.err
}

func newMiniRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis.Run: %v", err)
	}
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() {
		_ = rdb.Close()
		mr.Close()
	})
	return mr, rdb
}

func TestAuthAPIKeyFlows(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("success via X-API-Key", func(t *testing.T) {
		r := gin.New()
		r.Use(Auth(AuthConfig{
			APIKeys: stubAPIKeyResolver{res: &apikey.ResolvedKey{
				KeyID:    88,
				UserID:   10,
				TenantID: 7,
				Role:     jwt.RoleOrgAdmin,
			}},
			AllowRoles: []jwt.Role{jwt.RoleOrgAdmin, jwt.RoleOrgUser},
		}))
		r.GET("/ping", func(c *gin.Context) {
			cl := MustClaims(c)
			c.JSON(http.StatusOK, gin.H{
				"uid":        cl.UserID,
				"tid":        cl.TenantID,
				"role":       cl.Role,
				"is_api_key": IsAPIKeyAuth(c),
				"key_id":     APIKeyID(c),
			})
		})

		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.Header.Set("X-API-Key", apikey.KeyPrefix+"secret123")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var got map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		if got["is_api_key"] != true || got["key_id"] != float64(88) || got["tid"] != float64(7) {
			t.Fatalf("unexpected body: %+v", got)
		}
	})

	t.Run("rejected when APIKeys resolver nil", func(t *testing.T) {
		r := gin.New()
		r.Use(Auth(AuthConfig{}))
		r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.Header.Set("Authorization", "Bearer "+apikey.KeyPrefix+"secret123")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "api_key_not_allowed") {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("error code mapping", func(t *testing.T) {
		cases := []struct {
			err      error
			wantCode string
		}{
			{apikey.ErrKeyExpired, "api_key_expired"},
			{apikey.ErrKeyRevoked, "api_key_revoked"},
			{apikey.ErrUserDisabled, "user_disabled"},
			{apikey.ErrInvalidKey, "invalid_api_key"},
		}
		for _, tc := range cases {
			r := gin.New()
			r.Use(Auth(AuthConfig{APIKeys: stubAPIKeyResolver{err: tc.err}}))
			r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

			req := httptest.NewRequest(http.MethodGet, "/ping", nil)
			req.Header.Set("X-API-Key", apikey.KeyPrefix+"bad")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), tc.wantCode) {
				t.Fatalf("err=%v status=%d body=%s want code=%s", tc.err, w.Code, w.Body.String(), tc.wantCode)
			}
		}
	})

	t.Run("role forbidden", func(t *testing.T) {
		r := gin.New()
		r.Use(Auth(AuthConfig{
			APIKeys: stubAPIKeyResolver{res: &apikey.ResolvedKey{
				KeyID:    1,
				UserID:   2,
				TenantID: 3,
				Role:     jwt.RoleOrgUser,
			}},
			AllowRoles: []jwt.Role{jwt.RoleOrgAdmin},
		}))
		r.GET("/admin-only", func(c *gin.Context) { c.Status(http.StatusOK) })

		req := httptest.NewRequest(http.MethodGet, "/admin-only", nil)
		req.Header.Set("X-API-Key", apikey.KeyPrefix+"secret")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("status=%d want 403", w.Code)
		}
	})
}

func TestForbidAPIKeyAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		if c.GetHeader("X-Test-Mode") == "api_key" {
			c.Set(ContextKeyAuthType, AuthTypeAPIKey)
		} else {
			c.Set(ContextKeyAuthType, AuthTypeJWT)
		}
		c.Next()
	})
	r.Use(ForbidAPIKeyAuth())
	r.GET("/api-keys", func(c *gin.Context) { c.Status(http.StatusOK) })

	// JWT allowed
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/api-keys", nil))
	if w1.Code != http.StatusOK {
		t.Fatalf("jwt status=%d want 200", w1.Code)
	}

	// API Key forbidden
	req2 := httptest.NewRequest(http.MethodGet, "/api-keys", nil)
	req2.Header.Set("X-Test-Mode", "api_key")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusForbidden || !strings.Contains(w2.Body.String(), "api_key_management_forbidden") {
		t.Fatalf("api key status=%d body=%s", w2.Code, w2.Body.String())
	}
}

func TestAPIKeyRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	_, rdb := newMiniRedis(t)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		if c.GetHeader("X-Test-Mode") == "api_key" {
			c.Set(ContextKeyAuthType, AuthTypeAPIKey)
			c.Set(ContextKeyAPIKeyID, int64(55))
		}
		c.Next()
	})
	r.Use(APIKeyRateLimit(rdb, 2, time.Minute))
	r.GET("/articles", func(c *gin.Context) { c.Status(http.StatusOK) })

	// JWT requests are never rate limited
	for i := 0; i < 4; i++ {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/articles", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("jwt request %d status=%d", i, w.Code)
		}
	}

	// API key: first 2 succeed, 3rd returns 429 with Retry-After
	for i := 1; i <= 3; i++ {
		req := httptest.NewRequest(http.MethodGet, "/articles", nil)
		req.Header.Set("X-Test-Mode", "api_key")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if i <= 2 && w.Code != http.StatusOK {
			t.Fatalf("req %d status=%d want 200", i, w.Code)
		}
		if i == 3 {
			if w.Code != http.StatusTooManyRequests {
				t.Fatalf("req 3 status=%d want 429", w.Code)
			}
			if w.Header().Get("Retry-After") == "" {
				t.Fatalf("missing Retry-After header")
			}
			if !strings.Contains(w.Body.String(), "rate_limit_exceeded") {
				t.Fatalf("unexpected body=%s", w.Body.String())
			}
		}
	}
}

func TestIdempotencyGuard(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr, rdb := newMiniRedis(t)

	var hits int32
	var shouldFail int32

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(ContextKeyClaims, &jwt.GeoClaims{TenantID: 7, UserID: 10, Role: string(jwt.RoleOrgAdmin)})
		c.Next()
	})
	r.Use(IdempotencyGuard(rdb, 10*time.Minute))
	r.POST("/articles", func(c *gin.Context) {
		n := atomic.AddInt32(&hits, 1)
		if atomic.LoadInt32(&shouldFail) == 1 {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "boom", "hit": n})
			return
		}
		c.JSON(http.StatusCreated, gin.H{"id": 100 + n})
	})

	// 1. First request executes handler and caches response
	req1 := httptest.NewRequest(http.MethodPost, "/articles", nil)
	req1.Header.Set("Idempotency-Key", "idem-001")
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, req1)
	if w1.Code != http.StatusCreated || w1.Header().Get("X-Idempotency-Replayed") != "" {
		t.Fatalf("req1 status=%d replayed=%q body=%s", w1.Code, w1.Header().Get("X-Idempotency-Replayed"), w1.Body.String())
	}

	// 2. Second request with same key replays cached response without hitting handler
	req2 := httptest.NewRequest(http.MethodPost, "/articles", nil)
	req2.Header.Set("Idempotency-Key", "idem-001")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusCreated || w2.Header().Get("X-Idempotency-Replayed") != "true" || w2.Body.String() != w1.Body.String() {
		t.Fatalf("req2 status=%d replayed=%q body=%s", w2.Code, w2.Header().Get("X-Idempotency-Replayed"), w2.Body.String())
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("hits=%d want 1", hits)
	}

	// 3. In-progress request returns 409 Conflict
	sum := sha256.Sum256([]byte("idem-busy"))
	busyKey := fmt.Sprintf("idempotency:%d:%s:%s:%s", 7, http.MethodPost, "/articles", hex.EncodeToString(sum[:]))
	_ = mr.Set(busyKey, idempotencyInProgress)

	req3 := httptest.NewRequest(http.MethodPost, "/articles", nil)
	req3.Header.Set("Idempotency-Key", "idem-busy")
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, req3)
	if w3.Code != http.StatusConflict || !strings.Contains(w3.Body.String(), "idempotency_in_progress") {
		t.Fatalf("req3 status=%d body=%s", w3.Code, w3.Body.String())
	}

	// 4. 5xx response deletes key so caller can safely retry
	atomic.StoreInt32(&shouldFail, 1)
	req4 := httptest.NewRequest(http.MethodPost, "/articles", nil)
	req4.Header.Set("Idempotency-Key", "idem-retry")
	w4 := httptest.NewRecorder()
	r.ServeHTTP(w4, req4)
	if w4.Code != http.StatusInternalServerError {
		t.Fatalf("req4 status=%d want 500", w4.Code)
	}

	atomic.StoreInt32(&shouldFail, 0)
	req5 := httptest.NewRequest(http.MethodPost, "/articles", nil)
	req5.Header.Set("Idempotency-Key", "idem-retry")
	w5 := httptest.NewRecorder()
	r.ServeHTTP(w5, req5)
	if w5.Code != http.StatusCreated || w5.Header().Get("X-Idempotency-Replayed") != "" {
		t.Fatalf("req5 status=%d replayed=%q body=%s", w5.Code, w5.Header().Get("X-Idempotency-Replayed"), w5.Body.String())
	}
}
