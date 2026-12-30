package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	"github.com/yuanxujie/geo-system/internal/domain/metric"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func desktopMetricService(t *testing.T) (*metric.Service, sqlmock.Sqlmock) {
	t.Helper()
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
		_ = conn.Close()
	})
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `metric_login_sessions`").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("UPDATE `metric_login_sessions`").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `metric_login_sessions`").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	svc := metric.NewService(metric.NewRepository(db), nil, nil, nil, nil, proxy.NewService(db, nil), nil, tenant.NewService(db), nil, nil, nil, nil, nil, nil, zap.NewNop())
	t.Cleanup(svc.Shutdown)
	return svc, mock
}

func desktopMetricRequest(handler gin.HandlerFunc, role, id, body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Set("geo.desktop_actor", middleware.DesktopActor{TenantID: 7, UserID: 13, Role: role, DeviceID: "signed-device", ClientVersion: "1.0"})
	ctx.Params = gin.Params{{Key: "id", Value: id}}
	ctx.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	handler(ctx)
	return recorder
}

func TestDesktopMetricActorScope(t *testing.T) {
	svc, mock := desktopMetricService(t)
	handler := &DesktopLoginHandler{Metric: svc}
	mock.ExpectBegin()
	mock.ExpectQuery("FROM `metric_desktop_leases` .*FOR UPDATE").WithArgs(sqlmock.AnyArg(), 7, 50).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery("t.execution_channel = .*a.created_by = .*q.platform_code IN .*FOR UPDATE SKIP LOCKED").
		WithArgs(7, "pending", "desktop", "queued", "running", sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), 13, "doubao", 1).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectCommit()
	response := desktopMetricRequest(handler.ClaimMetricQuery, desktoplogin.RoleOrgUser, "", `{"tenant_id":8,"user_id":22,"supported_platforms":["doubao"]}`)
	if response.Code != http.StatusOK || response.Body.String() != `{"query":null}` || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("empty claim: %d %s", response.Code, response.Body)
	}
	mock.ExpectBegin()
	mock.ExpectQuery("FROM `metric_desktop_leases` .*FOR UPDATE").WithArgs("lease", 7, "signed-device", 11, 1).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectRollback()
	response = desktopMetricRequest(handler.RenewMetricLease, desktoplogin.RoleOrgAdmin, "11", `{"lease_id":"lease","device_id":"other","tenant_id":8}`)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), `"lease_lost"`) {
		t.Fatalf("renew: %d %s", response.Code, response.Body)
	}
}

func TestDesktopMetricRejectsInvalidRequests(t *testing.T) {
	handler := &DesktopLoginHandler{Metric: &metric.Service{}}
	for _, test := range []struct {
		handle   gin.HandlerFunc
		id, body string
	}{
		{handler.ClaimMetricQuery, "", `{"supported_platforms":1}`},
		{handler.RenewMetricLease, "-1", `{"lease_id":"lease"}`},
		{handler.UploadMetricScreenshot, "1", `{"lease_id":"lease","png_base64":"bm90IHBuZw=="}`},
		{handler.CompleteMetricQuery, "1", `{"lease_id":"lease","status":"done","response_text":" "}`},
		{handler.CompleteMetricQuery, "1", `{"lease_id":"lease","status":"done","response_text":"ok","share_url":"javascript:alert(1)"}`},
		{handler.ReleaseMetricQuery, "1", `{}`},
	} {
		response := desktopMetricRequest(test.handle, desktoplogin.RoleOrgAdmin, test.id, test.body)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", test.body, response.Code, response.Body)
		}
	}
	if response := desktopMetricRequest(handler.ClaimMetricQuery, "agent", "", `{}`); response.Code != http.StatusForbidden {
		t.Fatalf("role: %d", response.Code)
	}
}

func TestDesktopMetricPortalScreenshot(t *testing.T) {
	svc, mock := desktopMetricService(t)
	root := t.TempDir()
	svc.SetScreenshotRoot(root)
	if err := os.Mkdir(filepath.Join(root, "task-5"), 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "task-5", "11.png"), []byte("shot"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tenantID := range []int64{7, 8} {
		tasks := sqlmock.NewRows([]string{"id", "execution_channel"})
		if tenantID == 7 {
			tasks.AddRow(5, "desktop")
		}
		mock.ExpectQuery("FROM `metric_tasks`").WithArgs(5, tenantID, 1).WillReturnRows(tasks)
		if tenantID == 7 {
			mock.ExpectQuery("FROM `metric_queries`").WithArgs(7, 11, 1).WillReturnRows(sqlmock.NewRows([]string{"id", "task_id", "screenshot_path"}).AddRow(11, 5, "task-5/11.png"))
		}
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Set(middleware.ContextKeyClaims, &jwt.GeoClaims{TenantID: tenantID})
		ctx.Request = httptest.NewRequest(http.MethodGet, "/task-5/11.png", nil)
		ctx.Params = gin.Params{{Key: "id", Value: "task-5"}, {Key: "filename", Value: "11.png"}}
		(&MetricHandler{Svc: svc}).Screenshot(ctx)
		if tenantID == 7 && (recorder.Code != http.StatusOK || recorder.Body.String() != "shot") || tenantID == 8 && recorder.Code != http.StatusNotFound {
			t.Fatalf("tenant %d: %d %s", tenantID, recorder.Code, recorder.Body)
		}
	}
}

func TestDesktopMetricPortalPlatforms(t *testing.T) {
	svc, mock := desktopMetricService(t)
	mock.ExpectQuery("FROM `organizations`").WillReturnRows(sqlmock.NewRows([]string{"id", "parent_agent_id", "org_type", "metric_account_source"}).AddRow(7, 9, "enterprise", "tenant"))
	mock.ExpectQuery("enterprise.parent_agent_id").WillReturnRows(sqlmock.NewRows([]string{"parent_agent_id", "proxy_pool_enabled"}).AddRow(9, 0))
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Set(middleware.ContextKeyClaims, &jwt.GeoClaims{TenantID: 7})
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/v1/portal/metric/platforms", nil)
	(&MetricHandler{Svc: svc}).ListPlatforms(ctx)
	var result struct {
		Channel string `json:"execution_channel"`
		Reason  string `json:"desktop_only_reason"`
		Items   []any  `json:"items"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil || recorder.Code != http.StatusOK || result.Items == nil || result.Channel != "desktop" || result.Reason == "" {
		t.Fatalf("platforms: %d %s %v", recorder.Code, recorder.Body, err)
	}
}
