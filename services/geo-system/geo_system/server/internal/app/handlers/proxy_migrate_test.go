package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func proxyMigrationContext(method, path, id, body, role string) (*gin.Context, *httptest.ResponseRecorder) {
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(method, path, strings.NewReader(body))
	context.Request.Header.Set("Content-Type", "application/json")
	context.Params = gin.Params{{Key: "id", Value: id}}
	context.Set(middleware.ContextKeyClaims, &jwt.GeoClaims{Role: role})
	return context, recorder
}

func TestProxyMigrateHandlersRejectNonSuperAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := &ProxyHandler{}
	cases := []struct {
		name   string
		method string
		path   string
		body   string
		call   func(*gin.Context)
	}{
		{name: "bindings", method: http.MethodGet, path: "/api/v1/admin/proxies/1/bindings", call: handler.ListBindings},
		{name: "preview", method: http.MethodPost, path: "/api/v1/admin/proxies/1/migrate/preview", body: `{"mode":"drain"}`, call: handler.PreviewMigrate},
		{name: "execute", method: http.MethodPost, path: "/api/v1/admin/proxies/1/migrate", body: `{"mode":"drain"}`, call: handler.Migrate},
		{name: "expiry", method: http.MethodPatch, path: "/api/v1/admin/proxies/1/expiry", body: `{"expires_at":"2027-01-01"}`, call: handler.UpdateExpiry},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			context, recorder := proxyMigrationContext(tc.method, tc.path, "1", tc.body, "tenant_admin")
			tc.call(context)
			if recorder.Code != http.StatusForbidden {
				t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
			}
		})
	}
}

func TestProxyMigrateHandlersRejectInvalidID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := &ProxyHandler{}
	cases := []struct {
		name string
		call func(*gin.Context)
	}{
		{name: "bindings", call: handler.ListBindings},
		{name: "preview", call: handler.PreviewMigrate},
		{name: "execute", call: handler.Migrate},
		{name: "expiry", call: handler.UpdateExpiry},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			context, recorder := proxyMigrationContext(http.MethodPost, "/", "not-a-number", `{"mode":"drain"}`, string(jwt.RoleSuperAdmin))
			tc.call(context)
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
			}
		})
	}
}

func TestProxyUpdateExpiryRejectsInvalidDate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := &ProxyHandler{}
	context, recorder := proxyMigrationContext(http.MethodPatch, "/api/v1/admin/proxies/1/expiry", "1", `{"expires_at":"not-a-date"}`, string(jwt.RoleSuperAdmin))
	handler.UpdateExpiry(context)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestProxyMigrateHandlersRejectInvalidMode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := &ProxyHandler{}
	for _, tc := range []struct {
		name string
		call func(*gin.Context)
	}{
		{name: "preview", call: handler.PreviewMigrate},
		{name: "execute", call: handler.Migrate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			context, recorder := proxyMigrationContext(http.MethodPost, "/", "1", `{"mode":"move"}`, string(jwt.RoleSuperAdmin))
			tc.call(context)
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
			}
		})
	}
}
