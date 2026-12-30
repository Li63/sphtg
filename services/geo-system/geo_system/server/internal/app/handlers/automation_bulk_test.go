package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/automation"
	"github.com/yuanxujie/geo-system/internal/domain/automationexec"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func mockAutomationService(t *testing.T) (*automation.Service, sqlmock.Sqlmock) {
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
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{
		Logger: logger.Discard, SkipDefaultTransaction: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return automation.NewService(db), mock
}

func checkBulkResponse(t *testing.T, handler gin.HandlerFunc, role jwt.Role, body string, status int, want string) {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Set(middleware.ContextKeyClaims, &jwt.GeoClaims{TenantID: 7, Role: string(role)})
	ctx.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	handler(ctx)
	if recorder.Code != status {
		t.Fatalf("body=%s: got %d %s, want %d", body, recorder.Code, recorder.Body, status)
	}
	if want != "" {
		var actual, expected any
		if err := json.Unmarshal(recorder.Body.Bytes(), &actual); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(want), &expected); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(actual, expected) {
			t.Fatalf("body=%s: got %s, want %s", body, recorder.Body, want)
		}
	}
}

func TestAutomationBulkValidation(t *testing.T) {
	handler := &AutomationHandler{}
	ids := make([]int64, 101)
	for index := range ids {
		ids[index] = int64(index + 1)
	}
	tooMany, err := json.Marshal(ids)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []gin.HandlerFunc{handler.PortalBulkSetEnabled, handler.PortalBulkTrigger} {
		checkBulkResponse(t, action, jwt.RoleOrgUser, `{"ids":[1],"enabled":1}`, http.StatusForbidden, `{"error":"仅企业管理员可执行此操作","code":"org_admin_required"}`)
		for _, body := range []string{
			`{`, `{"enabled":1}`, `{"ids":null,"enabled":1}`, `{"ids":[],"enabled":1}`,
			`{"ids":[-1,0],"enabled":1}`, `{"ids":["1"],"enabled":1}`, fmt.Sprintf(`{"ids":%s,"enabled":0}`, tooMany),
		} {
			checkBulkResponse(t, action, jwt.RoleOrgAdmin, body, http.StatusBadRequest, "")
		}
	}
	for _, body := range []string{`{"ids":[1]}`, `{"ids":[1],"enabled":null}`, `{"ids":[1],"enabled":-1}`, `{"ids":[1],"enabled":2}`, `{"ids":[1],"enabled":true}`} {
		checkBulkResponse(t, handler.PortalBulkSetEnabled, jwt.RoleOrgAdmin, body, http.StatusBadRequest, "")
	}
	checkBulkResponse(t, handler.PortalBulkTrigger, jwt.RoleOrgAdmin, `{"ids":[1]}`, http.StatusServiceUnavailable, `{"error":"执行器未就绪"}`)
	got, err := normalizeBulkIDs(append(ids[:100:100], 1, 0, -1))
	if err != nil || !reflect.DeepEqual(got, ids[:100]) {
		t.Fatalf("expected 100 unique positive IDs, got %v, err=%v", got, err)
	}
}

type bulkScheduler struct{ reloads int }

func (scheduler *bulkScheduler) Reload() error {
	scheduler.reloads++
	return nil
}

func TestPortalBulkSetEnabled(t *testing.T) {
	service, mock := mockAutomationService(t)
	scheduler := &bulkScheduler{}
	handler := &AutomationHandler{Svc: service, Scheduler: scheduler}
	selectSQL := "SELECT .* FROM `automation_templates` WHERE .*tenant_id = \\? AND id IN"
	updateSQL := "UPDATE `automation_templates` SET .* WHERE .*tenant_id = \\? AND id IN"
	rows := func() *sqlmock.Rows { return sqlmock.NewRows([]string{"id", "review_status"}) }
	mock.ExpectBegin()
	mock.ExpectQuery(selectSQL).WithArgs(7, 3, 1, 8).WillReturnRows(rows().AddRow(1, "approved").AddRow(3, "pending"))
	mock.ExpectExec(updateSQL).WithArgs(1, sqlmock.AnyArg(), 7, 1).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	checkBulkResponse(t, handler.PortalBulkSetEnabled, jwt.RoleOrgAdmin, `{"ids":[3,1,1,0,8],"enabled":1}`, http.StatusOK,
		`{"ok":true,"updated":1,"skipped":2,"skipped_items":[{"id":3,"reason":"仅审核通过的模板可启用"},{"id":8,"reason":"模板不存在"}]}`)
	if scheduler.reloads != 1 {
		t.Fatalf("repeat enable: reloads=%d", scheduler.reloads)
	}
	mock.ExpectBegin()
	mock.ExpectQuery(selectSQL).WithArgs(7, 3, 1).WillReturnRows(rows().AddRow(1, "approved").AddRow(3, "rejected"))
	mock.ExpectExec(updateSQL).WithArgs(0, sqlmock.AnyArg(), 7, 3, 1).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()
	checkBulkResponse(t, handler.PortalBulkSetEnabled, jwt.RoleOrgAdmin, `{"ids":[3,1],"enabled":0}`, http.StatusOK,
		`{"ok":true,"updated":2,"skipped":0,"skipped_items":[]}`)
	if scheduler.reloads != 2 {
		t.Fatalf("disable: reloads=%d", scheduler.reloads)
	}
	mock.ExpectBegin()
	mock.ExpectQuery(selectSQL).WithArgs(7, 8).WillReturnRows(rows())
	mock.ExpectCommit()
	checkBulkResponse(t, handler.PortalBulkSetEnabled, jwt.RoleOrgAdmin, `{"ids":[8],"enabled":0}`, http.StatusOK,
		`{"ok":true,"updated":0,"skipped":1,"skipped_items":[{"id":8,"reason":"模板不存在"}]}`)
	if scheduler.reloads != 2 {
		t.Fatalf("all skipped: reloads=%d", scheduler.reloads)
	}
}

func expectBulkTemplate(mock sqlmock.Sqlmock, id int64, review string) {
	rows := sqlmock.NewRows([]string{"id", "tenant_id", "review_status", "enabled"})
	if review != "" {
		rows.AddRow(id, 7, review, 0)
	}
	mock.ExpectQuery("SELECT .* FROM `automation_templates` WHERE tenant_id = \\? AND .*`id` = \\? AND .*`deleted_at` IS NULL").
		WithArgs(7, id, 1).WillReturnRows(rows)
}

func expectManualClaim(mock sqlmock.Sqlmock, id int64, slot string, runID int64, claimErr error) {
	arg := sqlmock.AnyArg()
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `automation_templates` SET .*run_seq \\+ 1.* WHERE .*id = \\? AND tenant_id = \\?").
		WithArgs(arg, arg, id, 7).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT `run_seq` FROM `automation_templates`").WithArgs(id).WillReturnRows(sqlmock.NewRows([]string{"run_seq"}).AddRow(1))
	insert := mock.ExpectExec("INSERT INTO `automation_runs`").WithArgs(id, 7, "manual", slot, 1, "running", "claimed", 0, 0, "", "", arg, nil, arg, arg)
	if claimErr != nil {
		insert.WillReturnError(claimErr)
		mock.ExpectRollback()
		return
	}
	insert.WillReturnResult(sqlmock.NewResult(runID, 1))
	mock.ExpectCommit()
}

func TestPortalBulkTrigger(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service, mock := mockAutomationService(t)
		execService, execMock := mockAutomationService(t)
		execMock.MatchExpectationsInOrder(false)
		handler := &AutomationHandler{Svc: service, Exec: automationexec.NewService(execService, nil, nil, nil, nil, nil, nil, nil, nil)}
		slot := "manual:" + time.Now().Format("200601021504")
		expectBulkTemplate(mock, 3, "approved")
		expectManualClaim(mock, 3, slot, 52, nil)
		expectBulkTemplate(mock, 8, "")
		expectBulkTemplate(mock, 4, "pending")
		expectBulkTemplate(mock, 2, "approved")
		expectManualClaim(mock, 2, slot, 0, gorm.ErrDuplicatedKey)
		expectBulkTemplate(mock, 5, "approved")
		expectManualClaim(mock, 5, slot, 0, errors.New("claim failed"))
		mock.ExpectQuery("SELECT .* FROM `automation_templates` WHERE tenant_id = \\?").WithArgs(7, 6, 1).
			WillDelayFor(time.Minute).WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "review_status"}).AddRow(6, 7, "approved"))
		expectManualClaim(mock, 6, slot, 51, nil)
		for _, runID := range []int64{52, 51} {
			execMock.ExpectQuery("SELECT .* FROM `organizations`").WithArgs(7, 1).WillReturnRows(sqlmock.NewRows([]string{"status"}))
			execMock.ExpectExec("UPDATE `automation_runs` SET").WithArgs("claimed_failed", sqlmock.AnyArg(), sqlmock.AnyArg(), "claimed", "failed", sqlmock.AnyArg(), runID).
				WillReturnResult(sqlmock.NewResult(0, 1))
			execMock.ExpectExec("UPDATE `automation_templates` SET `last_error`").WillReturnResult(sqlmock.NewResult(0, 1))
		}
		checkBulkResponse(t, handler.PortalBulkTrigger, jwt.RoleOrgAdmin, `{"ids":[3,8,4,3,2,0,-1,5,6]}`, http.StatusOK,
			`{"ok":true,"triggered":2,"run_ids":[52,51],"skipped":4,"skipped_items":[
				{"id":8,"reason":"模板不存在"},{"id":4,"reason":"仅审核通过的模板可手动执行"},
				{"id":2,"reason":"该模板本分钟已有手动执行在进行"},{"id":5,"reason":"claim failed"}]}`)
		synctest.Wait()
	})
}

func TestPortalBulkTriggerAllSkipped(t *testing.T) {
	service, mock := mockAutomationService(t)
	handler := &AutomationHandler{Svc: service, Exec: &automationexec.Service{}}
	expectBulkTemplate(mock, 8, "")
	expectBulkTemplate(mock, 4, "rejected")
	checkBulkResponse(t, handler.PortalBulkTrigger, jwt.RoleOrgAdmin, `{"ids":[8,4,8]}`, http.StatusOK,
		`{"ok":true,"triggered":0,"run_ids":[],"skipped":2,"skipped_items":[{"id":8,"reason":"模板不存在"},{"id":4,"reason":"仅审核通过的模板可手动执行"}]}`)
}
