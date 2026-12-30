package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func TestReadOnlyPortalAllowed(t *testing.T) {
	tests := []struct {
		name    string
		method  string
		route   string
		allowed bool
	}{
		{name: "ordinary read", method: http.MethodGet, route: "/articles", allowed: true},
		{name: "orders read", method: http.MethodGet, route: "/media-square/orders", allowed: true},
		{name: "providers read", method: http.MethodGet, route: "/media-square/providers", allowed: true},
		{name: "wallet hidden", method: http.MethodGet, route: "/wallet/transactions"},
		{name: "media resources hidden", method: http.MethodGet, route: "/media-square/resources/:id"},
		{name: "media facets hidden", method: http.MethodGet, route: "/media-square/facets"},
		{name: "members hidden", method: http.MethodGet, route: "/users"},
		{name: "metric login session readable", method: http.MethodGet, route: "/metric/login-sessions/:id", allowed: true},
		{name: "metric login viewer readable", method: http.MethodGet, route: "/metric/login-sessions/:id/viewer", allowed: true},
		{name: "metric browser session readable", method: http.MethodGet, route: "/metric/browser-sessions/:id", allowed: true},
		{name: "metric browser viewer readable", method: http.MethodGet, route: "/metric/browser-sessions/:id/viewer", allowed: true},
		{name: "metric accounts readable", method: http.MethodGet, route: "/metric/accounts", allowed: true},
		{name: "selfmedia accounts readable", method: http.MethodGet, route: "/selfmedia/accounts", allowed: true},
		{name: "selfmedia records readable", method: http.MethodGet, route: "/selfmedia/records", allowed: true},
		{name: "selfmedia record detail readable", method: http.MethodGet, route: "/selfmedia/records/:id", allowed: true},
		{name: "selfmedia manual browser hidden", method: http.MethodGet, route: "/selfmedia/browser-sessions/:id"},
		{name: "selfmedia config options hidden", method: http.MethodGet, route: "/selfmedia/accounts/:id/config-options"},
		{name: "selfmedia debug bundle hidden", method: http.MethodGet, route: "/selfmedia/records/:id/debug-bundle"},
		{name: "publish viewer hidden", method: http.MethodGet, route: "/selfmedia/records/:id/viewer"},
		{name: "account login viewer allowed", method: http.MethodGet, route: "/selfmedia/login-sessions/:id/viewer", allowed: true},
		{name: "metric debug bundle hidden", method: http.MethodGet, route: "/metric/tasks/:id/queries/:queryID/debug-bundle"},
		{name: "customsite plugin hidden", method: http.MethodGet, route: "/customsite/sites/:id/plugin"},
		{name: "wechat bind hidden", method: http.MethodGet, route: "/wechat-mp/bind-qrcode"},
		{name: "knowledge search", method: http.MethodPost, route: "/knowledge/search", allowed: true},
		{name: "keyword groups readable", method: http.MethodGet, route: "/keyword-groups", allowed: true},
		{name: "keyword group detail readable", method: http.MethodGet, route: "/keyword-groups/:id", allowed: true},
		{name: "keyword expand status readable", method: http.MethodGet, route: "/keyword-groups/:id/expand-status", allowed: true},
		{name: "keyword group create denied", method: http.MethodPost, route: "/keyword-groups"},
		{name: "keyword group update denied", method: http.MethodPut, route: "/keyword-groups/:id"},
		{name: "keyword group delete denied", method: http.MethodDelete, route: "/keyword-groups/:id"},
		{name: "keyword group bulk delete denied", method: http.MethodPost, route: "/keyword-groups/bulk-delete"},
		{name: "keyword expand action denied", method: http.MethodPost, route: "/keyword-groups/:id/expand"},
		{name: "keyword expand refresh denied", method: http.MethodPost, route: "/keyword-groups/:id/refresh-expand"},
		{name: "safe export", method: http.MethodPost, route: "/media-square/orders/export", allowed: true},
		{name: "announcement popped", method: http.MethodPost, route: "/announcements/:id/popped", allowed: true},
		{name: "announcement dismiss", method: http.MethodPost, route: "/announcements/:id/dismiss", allowed: true},
		{name: "cookie account binding", method: http.MethodPost, route: "/selfmedia/accounts/by-cookie", allowed: true},
		{name: "login session create", method: http.MethodPost, route: "/selfmedia/login-sessions", allowed: true},
		{name: "login session confirm", method: http.MethodPost, route: "/selfmedia/login-sessions/:id/confirm", allowed: true},
		{name: "login session cancel", method: http.MethodDelete, route: "/selfmedia/login-sessions/:id", allowed: true},
		{name: "metric cookie account binding", method: http.MethodPost, route: "/metric/accounts/by-cookie", allowed: true},
		{name: "metric account rename", method: http.MethodPut, route: "/metric/accounts/:id/name", allowed: true},
		{name: "metric account health check", method: http.MethodPost, route: "/metric/accounts/:id/check", allowed: true},
		{name: "metric account manual browser", method: http.MethodPost, route: "/metric/accounts/:id/browser-sessions", allowed: true},
		{name: "metric login session create", method: http.MethodPost, route: "/metric/login-sessions", allowed: true},
		{name: "metric login session confirm", method: http.MethodPost, route: "/metric/login-sessions/:id/confirm", allowed: true},
		{name: "metric login captcha solved", method: http.MethodPost, route: "/metric/login-sessions/:id/captcha-solved", allowed: true},
		{name: "metric login session cancel", method: http.MethodDelete, route: "/metric/login-sessions/:id", allowed: true},
		{name: "metric manual browser save", method: http.MethodPost, route: "/metric/browser-sessions/:id/save", allowed: true},
		{name: "metric manual browser close", method: http.MethodDelete, route: "/metric/browser-sessions/:id", allowed: true},
		{name: "metric account delete denied", method: http.MethodDelete, route: "/metric/accounts/:id"},
		{name: "article create denied", method: http.MethodPost, route: "/articles"},
		{name: "article update denied", method: http.MethodPut, route: "/articles/:id"},
		{name: "article delete denied", method: http.MethodDelete, route: "/articles/:id"},
		{name: "organization update denied", method: http.MethodPut, route: "/org/me"},
		{name: "cert upload denied", method: http.MethodPost, route: "/cert/upload"},
		{name: "wallet recharge denied", method: http.MethodPost, route: "/wallet/recharge"},
		{name: "media order denied", method: http.MethodPost, route: "/media-square/orders"},
		{name: "automation run denied", method: http.MethodPost, route: "/automation-templates/:id/run"},
		{name: "automation bulk enabled denied", method: http.MethodPost, route: "/automation-templates/bulk-enabled"},
		{name: "automation bulk run denied", method: http.MethodPost, route: "/automation-templates/bulk-run"},
		{name: "metric run denied", method: http.MethodPost, route: "/metric/tasks/:id/start"},
		{name: "metric task create denied", method: http.MethodPost, route: "/metric/tasks"},
		{name: "metric task update denied", method: http.MethodPut, route: "/metric/tasks/:id"},
		{name: "metric task delete denied", method: http.MethodDelete, route: "/metric/tasks/:id"},
		{name: "metric question generation denied", method: http.MethodPost, route: "/metric/tasks/:id/generate-questions"},
		{name: "metric question update denied", method: http.MethodPut, route: "/metric/tasks/:id/questions"},
		{name: "metric automation save denied", method: http.MethodPost, route: "/metric/my-automation"},
		{name: "metric automation toggle denied", method: http.MethodPatch, route: "/metric/automation-templates/:id/enabled"},
		{name: "metric automation delete denied", method: http.MethodDelete, route: "/metric/automation-templates/:id"},
		{name: "selfmedia publish denied", method: http.MethodPost, route: "/selfmedia/dispatch"},
		{name: "selfmedia health check denied", method: http.MethodPost, route: "/selfmedia/accounts/:id/check"},
		{name: "selfmedia rename denied", method: http.MethodPut, route: "/selfmedia/accounts/:id/name"},
		{name: "selfmedia config denied", method: http.MethodPut, route: "/selfmedia/accounts/:id/publish-config"},
		{name: "selfmedia delete denied", method: http.MethodDelete, route: "/selfmedia/accounts/:id"},
		{name: "selfmedia open platform denied", method: http.MethodPost, route: "/selfmedia/accounts/:id/browser-sessions"},
		{name: "selfmedia test publish denied", method: http.MethodPost, route: "/selfmedia/accounts/:id/dry-run"},
		{name: "selfmedia record retry denied", method: http.MethodPost, route: "/selfmedia/records/:id/retry"},
		{name: "selfmedia manual review denied", method: http.MethodPost, route: "/selfmedia/records/:id/manual-review"},
		{name: "selfmedia manual retry denied", method: http.MethodPost, route: "/selfmedia/records/:id/manual-retry"},
		{name: "selfmedia record delete denied", method: http.MethodDelete, route: "/selfmedia/records/:id"},
		{name: "custom site config denied", method: http.MethodPut, route: "/customsite/sites/:id"},
		{name: "options", method: http.MethodOptions, route: "/articles", allowed: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := readOnlyPortalAllowed(tt.method, tt.route); got != tt.allowed {
				t.Fatalf("readOnlyPortalAllowed(%q, %q) = %v, want %v", tt.method, tt.route, got, tt.allowed)
			}
		})
	}
}

func TestPortalReadOnlyGuardReturnsStableForbiddenCode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(ContextKeyClaims, &jwt.GeoClaims{Role: string(jwt.RoleOrgUser)})
	})
	r.Use(PortalReadOnlyGuard())
	r.POST("/api/v1/portal/articles", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/portal/articles", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusForbidden)
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Code != ErrCodeReadOnlyMember {
		t.Fatalf("code = %q, want %q", body.Code, ErrCodeReadOnlyMember)
	}
}

func TestPortalReadOnlyGuardBlocksMetricAccountDeleteWithStableCode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(ContextKeyClaims, &jwt.GeoClaims{Role: string(jwt.RoleOrgUser)})
	})
	r.Use(PortalReadOnlyGuard())
	r.DELETE("/api/v1/portal/metric/accounts/:id", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/portal/metric/accounts/12", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusForbidden)
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Code != ErrCodeReadOnlyMember {
		t.Fatalf("code = %q, want %q", body.Code, ErrCodeReadOnlyMember)
	}
}

func TestPortalReadOnlyGuardDoesNotRestrictOrgAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(ContextKeyClaims, &jwt.GeoClaims{Role: string(jwt.RoleOrgAdmin)})
	})
	r.Use(PortalReadOnlyGuard())
	r.POST("/api/v1/portal/articles", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/portal/articles", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusNoContent)
	}
}
