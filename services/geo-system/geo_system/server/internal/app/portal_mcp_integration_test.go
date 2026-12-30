package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/apikey"
	"github.com/yuanxujie/geo-system/internal/mcp"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

type stubAPIKeyResolver struct {
	keys map[string]*apikey.ResolvedKey
}

func (s *stubAPIKeyResolver) Resolve(_ context.Context, rawKey, _ string) (*apikey.ResolvedKey, error) {
	k, ok := s.keys[rawKey]
	if !ok {
		return nil, apikey.ErrInvalidKey
	}
	return k, nil
}

func TestPortalAPIKeyAndMCPEndToEnd(t *testing.T) {
	gin.SetMode(gin.TestMode)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	adminKey := apikey.KeyPrefix + "admin_e2e_secret_00000000000000000001"
	userKey := apikey.KeyPrefix + "user_e2e_secret_00000000000000000002"

	resolver := &stubAPIKeyResolver{
		keys: map[string]*apikey.ResolvedKey{
			adminKey: {KeyID: 101, UserID: 11, TenantID: 7, Role: jwt.RoleOrgAdmin},
			userKey:  {KeyID: 102, UserID: 12, TenantID: 7, Role: jwt.RoleOrgUser},
		},
	}

	var dispatchCalls atomic.Int32

	r := gin.New()

	// Admin group must NOT accept portal API keys.
	adminG := r.Group("/api/v1/admin",
		middleware.Auth(middleware.AuthConfig{
			AllowRoles: []jwt.Role{jwt.RoleSuperAdmin},
		}),
	)
	adminG.GET("/tenants", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	// Portal group with API key auth + read-only guard + rate limit + idempotency.
	portalG := r.Group("/api/v1/portal",
		middleware.Auth(middleware.AuthConfig{
			APIKeys:    resolver,
			AllowRoles: []jwt.Role{jwt.RoleOrgAdmin, jwt.RoleOrgUser},
		}),
		middleware.PortalReadOnlyGuard(),
		middleware.APIKeyRateLimit(rdb, 60, time.Minute),
	)
	apiKeyG := portalG.Group("/api-keys", middleware.ForbidAPIKeyAuth())
	apiKeyG.GET("", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"items": []any{}})
	})
	idemp := middleware.IdempotencyGuard(rdb, time.Hour)
	portalG.GET("/articles", func(c *gin.Context) {
		cl := middleware.MustClaims(c)
		c.JSON(http.StatusOK, gin.H{
			"tenant_id": cl.TenantID,
			"role":      cl.Role,
			"source":    c.GetHeader("X-Request-Source"),
			"items":     []gin.H{{"id": 42, "title": "GEO Test Article"}},
		})
	})
	portalG.POST("/selfmedia/dispatch", idemp, func(c *gin.Context) {
		n := dispatchCalls.Add(1)
		c.JSON(http.StatusOK, gin.H{
			"dispatched": true,
			"call_seq":   n,
		})
	})

	// Built-in MCP endpoint wired to the same engine.
	mcpH := mcp.NewHandler(r, "test-1.0.0")
	mcpG := r.Group("/mcp",
		middleware.Auth(middleware.AuthConfig{
			APIKeys:    resolver,
			AllowRoles: []jwt.Role{jwt.RoleOrgAdmin, jwt.RoleOrgUser},
		}),
		middleware.APIKeyRateLimit(rdb, 60, time.Minute),
	)
	mcpG.POST("/v1", mcpH.HandlePost)
	mcpG.GET("/v1", mcpH.HandleGet)
	mcpG.DELETE("/v1", mcpH.HandleDelete)

	// 1. Portal API key must be rejected on /api/v1/admin/*
	{
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenants", nil)
		req.Header.Set("Authorization", "Bearer "+adminKey)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 on admin endpoint with portal API key, got %d: %s", w.Code, w.Body.String())
		}
	}

	// 2. Portal API key must be forbidden from managing /api/v1/portal/api-keys
	{
		req := httptest.NewRequest(http.MethodGet, "/api/v1/portal/api-keys", nil)
		req.Header.Set("X-API-Key", adminKey)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403 on api-keys management with API key, got %d: %s", w.Code, w.Body.String())
		}
	}

	// 3. Direct REST call with API key works for org_admin and org_user
	{
		req := httptest.NewRequest(http.MethodGet, "/api/v1/portal/articles", nil)
		req.Header.Set("Authorization", "Bearer "+adminKey)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 on REST /articles, got %d: %s", w.Code, w.Body.String())
		}
	}

	// 4. MCP initialize + tools/call list_articles via X-API-Key
	mcpCall := func(key, url string, payload map[string]any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, url, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-API-Key", key)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	{
		w := mcpCall(adminKey, "/mcp/v1", map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "initialize",
			"params":  map[string]any{"protocolVersion": mcp.ProtocolVersion},
		})
		if w.Code != http.StatusOK {
			t.Fatalf("mcp initialize failed: %d %s", w.Code, w.Body.String())
		}
		if w.Header().Get("Mcp-Session-Id") == "" {
			t.Fatalf("expected Mcp-Session-Id header on initialize")
		}
	}

	{
		w := mcpCall(adminKey, "/mcp/v1", map[string]any{
			"jsonrpc": "2.0",
			"id":      2,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "list_articles",
				"arguments": map[string]any{"page": 1},
			},
		})
		if w.Code != http.StatusOK {
			t.Fatalf("mcp list_articles failed: %d %s", w.Code, w.Body.String())
		}
		if !bytes.Contains(w.Body.Bytes(), []byte("GEO Test Article")) {
			t.Fatalf("expected article payload in MCP result, got: %s", w.Body.String())
		}
	}

	// 5. High-risk publish tool via MCP with idempotency_key prevents duplicate execution
	{
		callPayload := map[string]any{
			"jsonrpc": "2.0",
			"id":      3,
			"method":  "tools/call",
			"params": map[string]any{
				"name": "dispatch_selfmedia_publish",
				"arguments": map[string]any{
					"article_ids":     []int64{42},
					"account_ids":     []int64{9},
					"idempotency_key": "pub-e2e-article-42-acc-9",
				},
			},
		}
		w1 := mcpCall(adminKey, "/mcp/v1", callPayload)
		if w1.Code != http.StatusOK {
			t.Fatalf("first dispatch failed: %d %s", w1.Code, w1.Body.String())
		}
		w2 := mcpCall(adminKey, "/mcp/v1", callPayload)
		if w2.Code != http.StatusOK {
			t.Fatalf("second idempotent dispatch failed: %d %s", w2.Code, w2.Body.String())
		}
		if got := dispatchCalls.Load(); got != 1 {
			t.Fatalf("expected dispatch handler to execute exactly once with same idempotency_key, got %d", got)
		}
	}

	// 6. org_user API key cannot call write tools through MCP
	{
		w := mcpCall(userKey, "/mcp/v1", map[string]any{
			"jsonrpc": "2.0",
			"id":      4,
			"method":  "tools/call",
			"params": map[string]any{
				"name": "dispatch_selfmedia_publish",
				"arguments": map[string]any{
					"article_ids": []int64{42},
					"account_ids": []int64{9},
				},
			},
		})
		if w.Code != http.StatusOK {
			t.Fatalf("expected JSON-RPC 200 error envelope, got %d", w.Code)
		}
		if !bytes.Contains(w.Body.Bytes(), []byte(`"isError":true`)) {
			t.Fatalf("expected isError:true for org_user write tool call, got: %s", w.Body.String())
		}
		if got := dispatchCalls.Load(); got != 1 {
			t.Fatalf("org_user write attempt must not reach handler, dispatchCalls=%d", got)
		}
	}

	// 7. Revoking the key immediately blocks subsequent MCP & REST requests
	delete(resolver.keys, adminKey)
	{
		w := mcpCall(adminKey, "/mcp/v1", map[string]any{
			"jsonrpc": "2.0",
			"id":      5,
			"method":  "ping",
		})
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 after key revocation, got %d: %s", w.Code, w.Body.String())
		}
	}
}
