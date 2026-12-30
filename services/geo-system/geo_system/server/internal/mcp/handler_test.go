package mcp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func init() {
	gin.SetMode(gin.TestMode)
}

type testEnv struct {
	engine *gin.Engine
	// Captured headers from the last internal portal call.
	lastSourceHeader string
	lastIdemKey      string
	lastAuthHeader   string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	env := &testEnv{}
	r := gin.New()

	// Stub auth middleware: reads X-Test-Role (defaults to org_admin) or Authorization bearer token.
	stubAuth := func(c *gin.Context) {
		role := jwt.RoleOrgAdmin
		if strings.Contains(c.GetHeader("Authorization"), "org_user") || c.GetHeader("X-API-Key") == "geo_pk_org_user" {
			role = jwt.RoleOrgUser
		}
		c.Set(middleware.ContextKeyClaims, &jwt.GeoClaims{
			UserID:   10,
			TenantID: 42,
			Role:     string(role),
		})
		c.Next()
	}

	portalG := r.Group("/api/v1/portal", stubAuth, middleware.PortalReadOnlyGuard())
	portalG.Use(func(c *gin.Context) {
		env.lastSourceHeader = c.GetHeader("X-Request-Source")
		env.lastIdemKey = c.GetHeader("Idempotency-Key")
		env.lastAuthHeader = c.GetHeader("Authorization")
		c.Next()
	})

	portalG.GET("/org/me", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"id": 42, "name": "Acme GEO Corp", "cert_status": "verified"})
	})
	portalG.GET("/dashboard/home-overview", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"articles_total": 18, "knowledge_total": 35})
	})
	portalG.GET("/articles", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"items":  []gin.H{{"id": 101, "title": "GEO 入门指南"}},
			"status": c.Query("status"),
			"page":   c.Query("page"),
		})
	})
	portalG.POST("/articles", func(c *gin.Context) {
		var body map[string]any
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusCreated, gin.H{"id": 202, "title": body["title"]})
	})
	portalG.POST("/selfmedia/dispatch", func(c *gin.Context) {
		var body map[string]any
		_ = c.ShouldBindJSON(&body)
		c.JSON(http.StatusOK, gin.H{
			"dispatched":      true,
			"idempotency_key": c.GetHeader("Idempotency-Key"),
			"article_ids":     body["article_ids"],
			"account_ids":     body["account_ids"],
		})
	})
	portalG.GET("/prompts", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"items": []gin.H{{"id": 1, "name": "行业深度解析模板"}}})
	})
	portalG.GET("/api-keys", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"should_never_be_reached_via_mcp": true})
	})

	// Admin route outside /api/v1/portal to verify traversal cannot reach it.
	r.GET("/api/v1/admin/users", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"secret_admin_users": true})
	})

	mcpH := NewHandler(r, "test-1.2.3")
	mcpG := r.Group("/mcp/v1", stubAuth)
	mcpG.POST("", mcpH.HandlePost)
	mcpG.GET("", mcpH.HandleGet)
	mcpG.DELETE("", mcpH.HandleDelete)

	env.engine = r
	return env
}

func (e *testEnv) postMCP(t *testing.T, path string, authHeader string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	var bodyBytes []byte
	switch v := payload.(type) {
	case string:
		bodyBytes = []byte(v)
	default:
		var err error
		bodyBytes, err = json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	rec := httptest.NewRecorder()
	e.engine.ServeHTTP(rec, req)
	return rec
}

func decodeRPCResponse(t *testing.T, rec *httptest.ResponseRecorder) RPCResponse {
	t.Helper()
	var resp RPCResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal RPCResponse failed: %v; body=%s", err, rec.Body.String())
	}
	return resp
}

func TestMCPHandshakeAndLifecycle(t *testing.T) {
	env := newTestEnv(t)

	// 1. initialize
	rec := env.postMCP(t, "/mcp/v1", "Bearer org_admin_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": ProtocolVersion,
			"clientInfo":      map[string]any{"name": "unit-test", "version": "0.1"},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("initialize expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if sid := rec.Header().Get("Mcp-Session-Id"); sid == "" {
		t.Fatalf("expected Mcp-Session-Id header on initialize")
	}
	resp := decodeRPCResponse(t, rec)
	if resp.Error != nil {
		t.Fatalf("unexpected RPC error: %+v", resp.Error)
	}
	rawRes, _ := json.Marshal(resp.Result)
	var initRes InitializeResult
	if err := json.Unmarshal(rawRes, &initRes); err != nil {
		t.Fatalf("decode InitializeResult: %v", err)
	}
	if initRes.ProtocolVersion != ProtocolVersion || initRes.ServerInfo.Version != "test-1.2.3" {
		t.Fatalf("unexpected initialize result: %+v", initRes)
	}

	// 2. notifications/initialized -> 202 Accepted
	recNotif := env.postMCP(t, "/mcp/v1", "Bearer org_admin_token", map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	})
	if recNotif.Code != http.StatusAccepted {
		t.Fatalf("notification expected 202, got %d", recNotif.Code)
	}
	if recNotif.Body.Len() != 0 {
		t.Fatalf("notification expected empty body, got %q", recNotif.Body.String())
	}

	// 3. ping -> 200 OK
	recPing := env.postMCP(t, "/mcp/v1", "Bearer org_admin_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      "ping-1",
		"method":  "ping",
	})
	if recPing.Code != http.StatusOK {
		t.Fatalf("ping expected 200, got %d", recPing.Code)
	}
	pingResp := decodeRPCResponse(t, recPing)
	if pingResp.Error != nil {
		t.Fatalf("ping error: %+v", pingResp.Error)
	}

	// 4. GET /mcp/v1 -> 405 Method Not Allowed with Allow: POST, DELETE
	getReq := httptest.NewRequest(http.MethodGet, "/mcp/v1", nil)
	getRec := httptest.NewRecorder()
	env.engine.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /mcp/v1 expected 405, got %d", getRec.Code)
	}
	if allow := getRec.Header().Get("Allow"); allow != "POST, DELETE" {
		t.Fatalf("GET /mcp/v1 expected Allow 'POST, DELETE', got %q", allow)
	}

	// 5. DELETE /mcp/v1 -> 204 No Content
	delReq := httptest.NewRequest(http.MethodDelete, "/mcp/v1", nil)
	delRec := httptest.NewRecorder()
	env.engine.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /mcp/v1 expected 204, got %d", delRec.Code)
	}
}

func TestMCPToolsListRoleAndModuleFiltering(t *testing.T) {
	env := newTestEnv(t)

	// org_admin sees write tools + read tools
	adminRec := env.postMCP(t, "/mcp/v1", "Bearer org_admin_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	})
	adminResp := decodeRPCResponse(t, adminRec)
	var adminTools ListToolsResult
	raw, _ := json.Marshal(adminResp.Result)
	_ = json.Unmarshal(raw, &adminTools)

	if len(adminTools.Tools) < 40 {
		t.Fatalf("expected >=40 tools for org_admin, got %d", len(adminTools.Tools))
	}
	adminSet := map[string]bool{}
	for _, tl := range adminTools.Tools {
		adminSet[tl.Name] = true
	}
	if !adminSet["create_article"] || !adminSet["dispatch_selfmedia_publish"] || !adminSet["portal_discover_endpoints"] || !adminSet["portal_call_api"] {
		t.Fatalf("missing expected core/meta tools for org_admin")
	}

	// org_user only sees read-only tools + meta tools
	userRec := env.postMCP(t, "/mcp/v1", "Bearer org_user_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
	})
	userResp := decodeRPCResponse(t, userRec)
	var userTools ListToolsResult
	rawUser, _ := json.Marshal(userResp.Result)
	_ = json.Unmarshal(rawUser, &userTools)

	userSet := map[string]bool{}
	for _, tl := range userTools.Tools {
		userSet[tl.Name] = true
	}
	if userSet["create_article"] || userSet["dispatch_selfmedia_publish"] || userSet["place_media_square_order"] {
		t.Fatalf("org_user should not see write tools in tools/list")
	}
	if !userSet["list_articles"] || !userSet["portal_discover_endpoints"] || !userSet["portal_call_api"] {
		t.Fatalf("org_user should still see read-only and meta tools")
	}

	// ?modules=articles,metric filters Layer 1 tools while keeping meta tools
	modRec := env.postMCP(t, "/mcp/v1?modules=articles,metric", "Bearer org_admin_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/list",
	})
	modResp := decodeRPCResponse(t, modRec)
	var modTools ListToolsResult
	rawMod, _ := json.Marshal(modResp.Result)
	_ = json.Unmarshal(rawMod, &modTools)

	modSet := map[string]bool{}
	for _, tl := range modTools.Tools {
		modSet[tl.Name] = true
	}
	if !modSet["list_articles"] || !modSet["get_metric_dashboard_summary"] {
		t.Fatalf("expected articles and metric tools when ?modules=articles,metric")
	}
	if !modSet["portal_discover_endpoints"] || !modSet["portal_call_api"] {
		t.Fatalf("expected meta tools to always be present regardless of ?modules=")
	}
	if modSet["list_sites"] || modSet["list_gallery_images"] || modSet["dispatch_selfmedia_publish"] {
		t.Fatalf("unexpected tools from excluded modules in filtered tools/list")
	}
}

func TestMCPToolsCallCoreAndMeta(t *testing.T) {
	env := newTestEnv(t)

	// 1. list_articles
	rec := env.postMCP(t, "/mcp/v1", "Bearer org_admin_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "list_articles",
			"arguments": map[string]any{
				"page":   1,
				"status": "approved",
			},
		},
	})
	resp := decodeRPCResponse(t, rec)
	if resp.Error != nil {
		t.Fatalf("list_articles RPC error: %+v", resp.Error)
	}
	var callRes CallToolResult
	raw, _ := json.Marshal(resp.Result)
	_ = json.Unmarshal(raw, &callRes)
	if callRes.IsError || !strings.Contains(callRes.Content[0].Text, "GEO 入门指南") {
		t.Fatalf("unexpected list_articles result: %+v", callRes)
	}
	if env.lastSourceHeader != "mcp" {
		t.Fatalf("expected X-Request-Source: mcp, got %q", env.lastSourceHeader)
	}

	// 2. create_article as org_admin succeeds
	recCreate := env.postMCP(t, "/mcp/v1", "Bearer org_admin_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      11,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "create_article",
			"arguments": map[string]any{
				"title":   "MCP 新稿件",
				"content": "正文内容",
			},
		},
	})
	var createRes CallToolResult
	rawC, _ := json.Marshal(decodeRPCResponse(t, recCreate).Result)
	_ = json.Unmarshal(rawC, &createRes)
	if createRes.IsError || !strings.Contains(createRes.Content[0].Text, "MCP 新稿件") {
		t.Fatalf("unexpected create_article result: %+v", createRes)
	}

	// 3. create_article as org_user is rejected
	recCreateUser := env.postMCP(t, "/mcp/v1", "Bearer org_user_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      12,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "create_article",
			"arguments": map[string]any{
				"title":   "禁止写入",
				"content": "内容",
			},
		},
	})
	var createUserRes CallToolResult
	rawCU, _ := json.Marshal(decodeRPCResponse(t, recCreateUser).Result)
	_ = json.Unmarshal(rawCU, &createUserRes)
	if !createUserRes.IsError {
		t.Fatalf("expected org_user create_article to return isError=true")
	}

	// 4. dispatch_selfmedia_publish forwards idempotency_key header
	recPub := env.postMCP(t, "/mcp/v1", "Bearer org_admin_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      13,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "dispatch_selfmedia_publish",
			"arguments": map[string]any{
				"article_ids":     []int{101},
				"account_ids":     []int{5},
				"idempotency_key": "idem-pub-101-5",
			},
		},
	})
	var pubRes CallToolResult
	rawP, _ := json.Marshal(decodeRPCResponse(t, recPub).Result)
	_ = json.Unmarshal(rawP, &pubRes)
	if pubRes.IsError {
		t.Fatalf("dispatch_selfmedia_publish failed: %+v", pubRes)
	}
	if env.lastIdemKey != "idem-pub-101-5" {
		t.Fatalf("expected Idempotency-Key 'idem-pub-101-5', got %q", env.lastIdemKey)
	}
	if !strings.Contains(pubRes.Content[0].Text, "idem-pub-101-5") {
		t.Fatalf("expected response to echo idempotency_key: %s", pubRes.Content[0].Text)
	}

	// 5. portal_discover_endpoints
	recDisc := env.postMCP(t, "/mcp/v1", "Bearer org_admin_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      14,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "portal_discover_endpoints",
			"arguments": map[string]any{
				"module":  "templates",
				"keyword": "prompts",
			},
		},
	})
	var discRes CallToolResult
	rawD, _ := json.Marshal(decodeRPCResponse(t, recDisc).Result)
	_ = json.Unmarshal(rawD, &discRes)
	if discRes.IsError || !strings.Contains(discRes.Content[0].Text, "/prompts") {
		t.Fatalf("unexpected portal_discover_endpoints result: %+v", discRes)
	}

	// 6. portal_call_api (GET /prompts)
	recCall := env.postMCP(t, "/mcp/v1", "Bearer org_admin_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      15,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "portal_call_api",
			"arguments": map[string]any{
				"method": "GET",
				"path":   "/prompts",
			},
		},
	})
	var apiRes CallToolResult
	rawA, _ := json.Marshal(decodeRPCResponse(t, recCall).Result)
	_ = json.Unmarshal(rawA, &apiRes)
	if apiRes.IsError || !strings.Contains(apiRes.Content[0].Text, "行业深度解析模板") {
		t.Fatalf("unexpected portal_call_api result: %+v", apiRes)
	}

	// 7. portal_call_api POST as org_user is rejected
	recUserPost := env.postMCP(t, "/mcp/v1", "Bearer org_user_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      16,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "portal_call_api",
			"arguments": map[string]any{
				"method": "POST",
				"path":   "/articles",
				"body":   map[string]any{"title": "nope", "content": "nope"},
			},
		},
	})
	var userPostRes CallToolResult
	rawUP, _ := json.Marshal(decodeRPCResponse(t, recUserPost).Result)
	_ = json.Unmarshal(rawUP, &userPostRes)
	if !userPostRes.IsError {
		t.Fatalf("expected org_user POST via portal_call_api to fail")
	}
}

func TestMCPSecurityBoundaries(t *testing.T) {
	env := newTestEnv(t)

	blockedCases := []struct {
		name   string
		method string
		path   string
	}{
		{"path traversal ../admin/users", "GET", "../admin/users"},
		{"encoded path traversal", "GET", "/%2e%2e/admin/users"},
		{"double slash", "GET", "//articles"},
		{"query smuggling in path", "GET", "/articles?status=draft"},
		{"forbidden api-keys root", "GET", "/api-keys"},
		{"forbidden api-keys create", "POST", "/api-keys"},
		{"forbidden api-keys subpath", "DELETE", "/api-keys/12"},
		{"forbidden api-keys with prefix", "GET", "/api/v1/portal/api-keys"},
		{"forbidden selfmedia login viewer WS", "GET", "/selfmedia/login-sessions/1/viewer"},
		{"forbidden metric login viewer WS", "GET", "/metric/login-sessions/9/viewer"},
		{"forbidden selfmedia record viewer WS", "GET", "/selfmedia/records/5/viewer"},
	}

	for _, tc := range blockedCases {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.postMCP(t, "/mcp/v1", "Bearer org_admin_token", map[string]any{
				"jsonrpc": "2.0",
				"id":      100,
				"method":  "tools/call",
				"params": map[string]any{
					"name": "portal_call_api",
					"arguments": map[string]any{
						"method": tc.method,
						"path":   tc.path,
					},
				},
			})
			var res CallToolResult
			raw, _ := json.Marshal(decodeRPCResponse(t, rec).Result)
			_ = json.Unmarshal(raw, &res)
			if !res.IsError {
				t.Fatalf("case %q expected isError=true, got success: %+v", tc.name, res)
			}
			if strings.Contains(res.Content[0].Text, "secret_admin_users") || strings.Contains(res.Content[0].Text, "should_never_be_reached") {
				t.Fatalf("case %q leaked forbidden endpoint response: %s", tc.name, res.Content[0].Text)
			}
		})
	}
}

func TestMCPResourcesAndPrompts(t *testing.T) {
	env := newTestEnv(t)

	// resources/list
	recRL := env.postMCP(t, "/mcp/v1", "Bearer org_admin_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      20,
		"method":  "resources/list",
	})
	var rl ListResourcesResult
	rawRL, _ := json.Marshal(decodeRPCResponse(t, recRL).Result)
	_ = json.Unmarshal(rawRL, &rl)
	if len(rl.Resources) != 3 {
		t.Fatalf("expected 3 resources, got %d", len(rl.Resources))
	}

	// resources/read geo://org/profile
	recOrg := env.postMCP(t, "/mcp/v1", "Bearer org_admin_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      21,
		"method":  "resources/read",
		"params":  map[string]any{"uri": "geo://org/profile"},
	})
	var orgRes ReadResourceResult
	rawOrg, _ := json.Marshal(decodeRPCResponse(t, recOrg).Result)
	_ = json.Unmarshal(rawOrg, &orgRes)
	if len(orgRes.Contents) != 1 || !strings.Contains(orgRes.Contents[0].Text, "Acme GEO Corp") {
		t.Fatalf("unexpected geo://org/profile result: %+v", orgRes)
	}

	// resources/read geo://dashboard/overview
	recDash := env.postMCP(t, "/mcp/v1", "Bearer org_admin_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      22,
		"method":  "resources/read",
		"params":  map[string]any{"uri": "geo://dashboard/overview"},
	})
	var dashRes ReadResourceResult
	rawDash, _ := json.Marshal(decodeRPCResponse(t, recDash).Result)
	_ = json.Unmarshal(rawDash, &dashRes)
	if len(dashRes.Contents) != 1 || !strings.Contains(dashRes.Contents[0].Text, "articles_total") {
		t.Fatalf("unexpected geo://dashboard/overview result: %+v", dashRes)
	}

	// resources/read geo://catalog/endpoints
	recCat := env.postMCP(t, "/mcp/v1", "Bearer org_user_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      23,
		"method":  "resources/read",
		"params":  map[string]any{"uri": "geo://catalog/endpoints"},
	})
	var catRes ReadResourceResult
	rawCat, _ := json.Marshal(decodeRPCResponse(t, recCat).Result)
	_ = json.Unmarshal(rawCat, &catRes)
	if len(catRes.Contents) != 1 || !strings.Contains(catRes.Contents[0].Text, `"read_only": true`) {
		t.Fatalf("unexpected geo://catalog/endpoints result: %+v", catRes)
	}

	// prompts/list
	recPL := env.postMCP(t, "/mcp/v1", "Bearer org_admin_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      24,
		"method":  "prompts/list",
	})
	var pl ListPromptsResult
	rawPL, _ := json.Marshal(decodeRPCResponse(t, recPL).Result)
	_ = json.Unmarshal(rawPL, &pl)
	if len(pl.Prompts) != 4 {
		t.Fatalf("expected 4 prompts, got %d", len(pl.Prompts))
	}

	// prompts/get geo_safe_publish_check
	recPG := env.postMCP(t, "/mcp/v1", "Bearer org_admin_token", map[string]any{
		"jsonrpc": "2.0",
		"id":      25,
		"method":  "prompts/get",
		"params": map[string]any{
			"name": "geo_safe_publish_check",
			"arguments": map[string]string{
				"article_id": "101",
				"platform":   "zhihu",
			},
		},
	})
	var pg GetPromptResult
	rawPG, _ := json.Marshal(decodeRPCResponse(t, recPG).Result)
	_ = json.Unmarshal(rawPG, &pg)
	if len(pg.Messages) != 1 || !strings.Contains(pg.Messages[0].Content.Text, "101") || !strings.Contains(pg.Messages[0].Content.Text, "zhihu") {
		t.Fatalf("unexpected prompts/get result: %+v", pg)
	}
}

func TestMCPBatchRequest(t *testing.T) {
	env := newTestEnv(t)

	rec := env.postMCP(t, "/mcp/v1", "Bearer org_admin_token", []map[string]any{
		{"jsonrpc": "2.0", "id": 1, "method": "ping"},
		{"jsonrpc": "2.0", "method": "notifications/initialized"},
		{"jsonrpc": "2.0", "id": 2, "method": "resources/list"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("batch expected 200, got %d", rec.Code)
	}
	var resps []RPCResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resps); err != nil {
		t.Fatalf("decode batch responses: %v", err)
	}
	// Notification should be omitted from batch response array.
	if len(resps) != 2 {
		t.Fatalf("expected 2 responses in batch, got %d", len(resps))
	}
}
