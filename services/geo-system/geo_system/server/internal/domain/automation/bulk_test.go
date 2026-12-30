package automation

import (
	"errors"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newBulkService(t *testing.T) (*Service, sqlmock.Sqlmock) {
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
	return NewService(db), mock
}

const (
	bulkSelect = "SELECT .* FROM `automation_templates` WHERE .*tenant_id = \\? AND id IN .*`deleted_at` IS NULL FOR UPDATE"
	bulkUpdate = "UPDATE `automation_templates` SET `enabled`=\\?,`updated_at`=\\? WHERE .*tenant_id = \\? AND id IN .*`deleted_at` IS NULL"
)

func TestBulkSetEnabledFiltersByTenantAndReview(t *testing.T) {
	service, mock := newBulkService(t)
	ids := []int64{4, 0, 9, 3, 4, -1, 1, 8, 2, 9}
	for _, enabled := range []int8{1, 0} {
		mock.ExpectBegin()
		mock.ExpectQuery(bulkSelect).WithArgs(7, 4, 9, 3, 1, 8, 2).
			WillReturnRows(sqlmock.NewRows([]string{"id", "review_status"}).
				AddRow(1, ReviewApproved).AddRow(2, ReviewRejected).AddRow(3, ReviewPending).AddRow(4, ReviewApproved))
		want := &BulkSetEnabledResult{Updated: 2, Skipped: 4, SkippedItems: []BulkSkipItem{
			{ID: 9, Reason: "模板不存在"}, {ID: 3, Reason: "仅审核通过的模板可启用"},
			{ID: 8, Reason: "模板不存在"}, {ID: 2, Reason: "仅审核通过的模板可启用"},
		}}
		if enabled == 1 {
			mock.ExpectExec(bulkUpdate).WithArgs(1, sqlmock.AnyArg(), 7, 4, 1).WillReturnResult(sqlmock.NewResult(0, 2))
		} else {
			mock.ExpectExec(bulkUpdate).WithArgs(0, sqlmock.AnyArg(), 7, 4, 3, 1, 2).WillReturnResult(sqlmock.NewResult(0, 4))
			want = &BulkSetEnabledResult{Updated: 4, Skipped: 2, SkippedItems: []BulkSkipItem{
				{ID: 9, Reason: "模板不存在"}, {ID: 8, Reason: "模板不存在"},
			}}
		}
		mock.ExpectCommit()
		got, err := service.BulkSetEnabled(7, ids, enabled)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("enabled=%d: got %+v, err=%v, want %+v", enabled, got, err, want)
		}
	}
}

func TestBulkSetEnabledCountsRepeatedEnable(t *testing.T) {
	service, mock := newBulkService(t)
	for _, affected := range []int64{1, 0} {
		mock.ExpectBegin()
		mock.ExpectQuery(bulkSelect).WithArgs(7, 1).WillReturnRows(sqlmock.NewRows([]string{"id", "review_status"}).AddRow(1, ReviewApproved))
		mock.ExpectExec(bulkUpdate).WithArgs(1, sqlmock.AnyArg(), 7, 1).WillReturnResult(sqlmock.NewResult(0, affected))
		mock.ExpectCommit()
		got, err := service.BulkSetEnabled(7, []int64{1, 1}, 1)
		if err != nil || got.Updated != 1 || got.Skipped != 0 || got.SkippedItems == nil || len(got.SkippedItems) != 0 {
			t.Fatalf("affected=%d: got %+v, err=%v", affected, got, err)
		}
	}
}

func TestBulkSetEnabledValidation(t *testing.T) {
	service := NewService(nil)
	for _, test := range []struct {
		tenantID int64
		enabled  int8
	}{{0, 1}, {-1, 0}, {7, -1}, {7, 2}} {
		if _, err := service.BulkSetEnabled(test.tenantID, []int64{1}, test.enabled); err == nil {
			t.Fatalf("accepted %+v", test)
		}
	}
	got, err := service.BulkSetEnabled(7, []int64{0, -2}, 1)
	if err != nil || !reflect.DeepEqual(got, &BulkSetEnabledResult{SkippedItems: []BulkSkipItem{}}) {
		t.Fatalf("empty batch: got %+v, err=%v", got, err)
	}
}

func TestBulkSetEnabledRollsBackOnUpdateFailure(t *testing.T) {
	service, mock := newBulkService(t)
	writeErr := errors.New("write failed")
	mock.ExpectBegin()
	mock.ExpectQuery(bulkSelect).WithArgs(7, 1).WillReturnRows(sqlmock.NewRows([]string{"id", "review_status"}).AddRow(1, ReviewApproved))
	mock.ExpectExec(bulkUpdate).WillReturnError(writeErr)
	mock.ExpectRollback()
	if got, err := service.BulkSetEnabled(7, []int64{1}, 1); got != nil || !errors.Is(err, writeErr) {
		t.Fatalf("got %+v, err=%v", got, err)
	}
}
