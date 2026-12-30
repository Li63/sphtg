package selfmedia

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestOnlineStepSinkRejectsOldAttemptAndOldCleanup(t *testing.T) {
	svc := &Service{}
	oldCalls, newCalls := 0, 0
	svc.registerStepSink(17, "old", func(string, string) error { oldCalls++; return nil })
	svc.registerStepSink(17, "new", func(string, string) error { newCalls++; return nil })
	if found, err := svc.OnRecordStep(17, "old", "late", ""); found || err != nil {
		t.Fatalf("stale callback accepted: found=%v err=%v", found, err)
	}
	svc.unregisterStepSink(17, "old")
	if found, err := svc.OnRecordStep(17, "new", "current", "final_submit_started"); !found || err != nil {
		t.Fatalf("current callback rejected: found=%v err=%v", found, err)
	}
	if oldCalls != 0 || newCalls != 1 {
		t.Fatalf("unexpected sink calls old=%d new=%d", oldCalls, newCalls)
	}
	svc.unregisterStepSink(17, "new")
	if found, _ := svc.OnRecordStep(17, "new", "late", ""); found {
		t.Fatal("callback accepted after current sink cleanup")
	}
}

func TestOnlineOldWorkerCannotRemoveCurrentCancelOrTimeoutLatch(t *testing.T) {
	svc := &Service{recordCancels: map[int64]onlineRecordCancel{}}
	oldCtx, oldCancel := context.WithCancel(context.Background())
	defer oldCancel()
	newCtx, newCancel := context.WithCancel(context.Background())
	defer newCancel()
	svc.setRecordCancel(17, "old", oldCancel)
	svc.setRecordCancel(17, "new", newCancel)
	svc.clearRecordCancel(17, "old")
	svc.interruptRecord(17)
	if oldCtx.Err() != nil || newCtx.Err() == nil {
		t.Fatal("old worker cleanup removed or replaced the current cancel")
	}
	svc.markWorkerAbandoned(17, "old")
	if _, abandoned := svc.hardTimedOut[onlineWorkerKey(17, []string{"new"})]; abandoned {
		t.Fatal("old attempt's watchdog abandoned the new attempt")
	}
	svc.clearWorkerAbandoned(17, "new")
	if _, abandoned := svc.hardTimedOut[onlineWorkerKey(17, []string{"old"})]; !abandoned {
		t.Fatal("new attempt cleanup removed the old watchdog latch")
	}
}

func TestOnlineStepWriteIsScopedToCurrentAttempt(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `publish_records` SET").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), int64(17), publish.StatusRunning, "new").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	if err := svc.writeExtra(17, recordExtra{CurrentStep: "step"}, "new"); err == nil {
		t.Fatal("stale attempt update was accepted without a matching row")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestOnlineFinalCheckpointRejectsStaleAttemptBeforeAuthorization(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM `publish_records`").
		WithArgs(int64(17), publish.StatusRunning, "old", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "attempt_id"}))
	mock.ExpectRollback()
	err := svc.writeExtraWithCheckpoint(17, recordExtra{SubmitState: submitStateFinalStarted}, "old")
	if err == nil {
		t.Fatal("stale attempt reached the final-submit authorization path")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestOnlineStaleAttemptCannotChangeCanaryGate(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM `system_settings` .* FOR UPDATE").
		WithArgs(settingsCategory, keyRolloutGateState, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "setting_value"}).AddRow(12, "{}"))
	mock.ExpectQuery("SELECT .* FROM `publish_records` .* FOR UPDATE").
		WithArgs(int64(17), "old", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "attempt_id"}))
	mock.ExpectCommit()
	rec := publish.Record{ID: 17, AccountID: 29, PlatformCode: "toutiao", ExecutionChannel: publish.ExecutionOnline, AttemptID: "old"}
	if err := svc.recordRolloutCanaryOutcome(rec, nil, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
