package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/apikey"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func newAPIKeyTestHandler(t *testing.T) (*APIKeyHandler, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	gdb, err := gorm.Open(mysql.New(mysql.Config{
		Conn:                      sqlDB,
		SkipInitializeWithVersion: true,
	}), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		_ = sqlDB.Close()
		t.Fatalf("gorm.Open: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return &APIKeyHandler{Svc: apikey.NewService(gdb)}, mock
}

func newAPIKeyRouter(h *APIKeyHandler, role jwt.Role) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextKeyClaims, &jwt.GeoClaims{
			UserID:   10,
			TenantID: 7,
			Role:     string(role),
		})
		c.Next()
	})
	r.GET("/api-keys", h.List)
	r.POST("/api-keys", h.Create)
	r.DELETE("/api-keys/:id", h.Revoke)
	return r
}

func TestAPIKeyHandlerRequiresOrgAdmin(t *testing.T) {
	h, _ := newAPIKeyTestHandler(t)
	r := newAPIKeyRouter(h, jwt.RoleOrgUser)

	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api-keys", ""},
		{http.MethodPost, "/api-keys", `{"name":"test"}`},
		{http.MethodDelete, "/api-keys/1", ""},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s %s status=%d want 403", tc.method, tc.path, w.Code)
		}
	}
}

func TestAPIKeyHandlerListEmptyReturnsArray(t *testing.T) {
	h, mock := newAPIKeyTestHandler(t)
	r := newAPIKeyRouter(h, jwt.RoleOrgAdmin)

	mock.ExpectQuery("SELECT \\* FROM `portal_api_keys` WHERE tenant_id = \\? ORDER BY id DESC").
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api-keys", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if strings.TrimSpace(w.Body.String()) != `{"items":[]}` {
		t.Fatalf("body=%s want {\"items\":[]}", w.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
}

func TestAPIKeyHandlerCreateAndRevoke(t *testing.T) {
	h, mock := newAPIKeyTestHandler(t)
	r := newAPIKeyRouter(h, jwt.RoleOrgAdmin)

	mock.ExpectQuery("SELECT \\* FROM `users` WHERE .*id = \\? AND tenant_id = \\?").
		WithArgs(int64(10), int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "username", "email", "role", "display_name", "status"}).
			AddRow(10, 7, "alice", "alice@acme.com", string(jwt.RoleOrgAdmin), "Alice", 1))
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `portal_api_keys`").
		WillReturnResult(sqlmock.NewResult(15, 1))
	mock.ExpectCommit()

	body := bytes.NewBufferString(`{"name":"CLI Key","expires_in_days":30}`)
	req := httptest.NewRequest(http.MethodPost, "/api-keys", body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", w.Code, w.Body.String())
	}
	var created struct {
		Item apikey.APIKeyView `json:"item"`
		Key  string            `json:"key"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal create response: %v", err)
	}
	if !strings.HasPrefix(created.Key, apikey.KeyPrefix) {
		t.Fatalf("key=%q missing prefix", created.Key)
	}
	if created.Item.ExpiresAt == nil || created.Item.ExpiresAt.Before(time.Now().Add(29*24*time.Hour)) {
		t.Fatalf("unexpected expires_at: %v", created.Item.ExpiresAt)
	}

	// Revoke existing
	mock.ExpectQuery("SELECT \\* FROM `portal_api_keys` WHERE id = \\? AND tenant_id = \\?").
		WithArgs(int64(15), int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "status"}).AddRow(15, 7, 1))
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `portal_api_keys` SET").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, httptest.NewRequest(http.MethodDelete, "/api-keys/15", nil))
	if w2.Code != http.StatusOK || !strings.Contains(w2.Body.String(), `"ok":true`) {
		t.Fatalf("revoke status=%d body=%s", w2.Code, w2.Body.String())
	}

	// Revoke non-existent -> 404
	mock.ExpectQuery("SELECT \\* FROM `portal_api_keys` WHERE id = \\? AND tenant_id = \\?").
		WithArgs(int64(999), int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, httptest.NewRequest(http.MethodDelete, "/api-keys/999", nil))
	if w3.Code != http.StatusNotFound {
		t.Fatalf("revoke missing status=%d want 404", w3.Code)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
}
