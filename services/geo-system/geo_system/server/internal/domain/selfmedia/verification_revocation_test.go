package selfmedia

import (
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestRevokeAutomaticVerificationRecordsProtectedOnlineFailure(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM `publish_records` .* FOR UPDATE").WithArgs(2, 1, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "execution_channel", "status", "final_submit_started_at", "extra"}).
			AddRow(2, 1, "online", "success", time.Now(), []byte(`{"verification_method":"read_only_exact"}`)))
	mock.ExpectExec("UPDATE `publish_records` SET .*final_submit_started_at IS NOT NULL").
		WithArgs(sqlmock.AnyArg(), "verification_revoked", sqlmock.AnyArg(), sqlmock.AnyArg(), "failed", sqlmock.AnyArg(), 2, 1, "success").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO `admin_audit_logs`").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	if err := svc.RevokeAutomaticVerification(1, 2, 3, "核验列表匹配了旧稿", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRevokeAutomaticVerificationRequiresAuditReasonBeforeDatabaseAccess(t *testing.T) {
	svc := &Service{}
	for _, tc := range []struct {
		name   string
		tenant int64
		record int64
		admin  int64
		reason string
	}{
		{"tenant", 0, 2, 3, "核验列表匹配了旧稿"},
		{"record", 1, 0, 3, "核验列表匹配了旧稿"},
		{"admin", 1, 2, 0, "核验列表匹配了旧稿"},
		{"reason", 1, 2, 3, "误判"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := svc.RevokeAutomaticVerification(tc.tenant, tc.record, tc.admin, tc.reason, "", "")
			if !errors.Is(err, ErrUnknownVerificationRejected) {
				t.Fatalf("error=%v, want rejected", err)
			}
		})
	}
}
