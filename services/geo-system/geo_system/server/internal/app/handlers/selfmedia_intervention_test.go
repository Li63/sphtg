package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func TestRecordInterventionHandlers(t *testing.T) {
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	handler := SelfMediaHandler{Tenants: tenant.NewService(db), Svc: selfmedia.NewService(db, nil, nil, nil, nil, nil, nil, "", "", nil)}
	defer handler.Svc.Shutdown()
	request := func(role jwt.Role, handle gin.HandlerFunc, status int, code string) {
		t.Helper()
		mock.ExpectQuery("SELECT .* FROM `organizations`").WithArgs(7, 1).WillReturnRows(sqlmock.NewRows([]string{"id", "selfmedia_enabled"}).AddRow(7, 1))
		writer := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(writer)
		ctx.Set(middleware.ContextKeyClaims, &jwt.GeoClaims{TenantID: 7, UserID: 9, Role: string(role)})
		ctx.Params = gin.Params{{Key: "id", Value: "42"}}
		ctx.Request = httptest.NewRequest(http.MethodPost, "/", nil)
		handle(ctx)
		var body struct {
			Code string `json:"code"`
			selfmedia.OnlineInterventionResult
		}
		if err := json.Unmarshal(writer.Body.Bytes(), &body); err != nil || writer.Code != status || body.Code != code || strings.Contains(writer.Body.String(), "private") {
			t.Fatalf("got %d %s, want %d %s", writer.Code, writer.Body, status, code)
		}
		if status == 200 && (!body.OK || body.ControlMode != "agent" || !body.Readonly || body.RemainingInterventionSeconds != 380) {
			t.Fatalf("wrong response: %s", writer.Body)
		}
	}
	for _, handle := range []gin.HandlerFunc{handler.PauseRecordIntervention, handler.ResumeRecordIntervention} {
		for _, role := range []jwt.Role{jwt.RoleOrgUser, jwt.RoleSuperAdmin, jwt.RoleAgentAdmin, jwt.RoleAgentUser} {
			request(role, handle, 403, "org_admin_required")
		}
	}
	for _, test := range []struct {
		err    error
		status int
		code   string
	}{
		{nil, 200, ""},
		{selfmedia.ErrNotFound, 404, ""},
		{selfmedia.ErrRecordNotRunning, 409, "not_running"},
		{selfmedia.ErrInterventionNotAllowed, 409, "intervention_not_allowed"},
		{selfmedia.ErrFinalSubmitLocked, 409, "final_submit_locked"},
		{selfmedia.ErrEngineUnsupported, 409, "engine_unsupported"},
		{selfmedia.ErrInterventionTimeout, 409, "intervention_timeout"},
		{selfmedia.ErrPublishSessionNotFound, 409, "publish_session_not_found"},
		{selfmedia.ErrAttemptMismatch, 409, "attempt_mismatch"},
		{errors.New("private"), 500, ""},
	} {
		request(jwt.RoleOrgAdmin, func(ctx *gin.Context) {
			handler.recordIntervention(ctx, func(_ context.Context, tenantID, recordID, userID int64) (selfmedia.OnlineInterventionResult, error) {
				if tenantID != 7 || recordID != 42 || userID != 9 {
					t.Fatal("incorrect actor or record")
				}
				if test.err != nil {
					return selfmedia.OnlineInterventionResult{}, fmt.Errorf("wrapped: %w", test.err)
				}
				return selfmedia.OnlineInterventionResult{OK: true, ControlMode: "agent", Readonly: true, RemainingInterventionSeconds: 380}, nil
			})
		}, test.status, test.code)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
