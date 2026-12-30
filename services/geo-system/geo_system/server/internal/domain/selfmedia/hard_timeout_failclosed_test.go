package selfmedia

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

func TestWorkerHardTimeoutPolicyIsFailClosed(t *testing.T) {
	rec := publish.Record{
		ExecutionChannel: publish.ExecutionOnline, Status: publish.StatusFailed, ErrorCode: "worker_hard_timeout",
		Extra: json.RawMessage(`{"retry_safety":"outcome_unknown"}`),
	}
	if retryablePreSubmitFailure(rec) {
		t.Fatal("hard-timeout failure must never be retryable")
	}
	if shouldFailover(rec.ErrorCode) {
		t.Fatal("hard-timeout failure must never fail over to another account")
	}
	if !RecordHasFinalSubmitEvidence(rec) {
		t.Fatal("hard-timeout failure must remain protected even without a checkpoint")
	}
}

func TestOnlineInterruptedWorkerPersistsProtectedFailure(t *testing.T) {
	for _, tc := range []struct {
		code string
		mark func(*Service, publish.Record, time.Time) error
	}{
		{"worker_hard_timeout", (*Service).markWorkerHardTimeout},
		{"submit_not_completed", (*Service).markTransportAmbiguous},
	} {
		t.Run(tc.code, func(t *testing.T) {
			svc, mock := onlineRolloutMockService(t)
			record := publish.Record{ID: 17, TenantID: 1, AccountID: 2, AttemptID: "active"}
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT .* FROM `platform_accounts` .* FOR UPDATE").
				WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "platform_code"}).AddRow(2, 1, "toutiao"))
			mock.ExpectQuery("SELECT .*execution_channel.* FROM `publish_records` .* FOR UPDATE").
				WillReturnRows(sqlmock.NewRows([]string{"id", "status", "platform_code", "execution_channel", "extra", "attempt_id"}).
					AddRow(17, publish.StatusRunning, "toutiao", publish.ExecutionOnline, []byte(`{"verification":{"stage":"auto_checking"}}`), record.AttemptID))
			mock.ExpectQuery("SELECT .* FROM `selfmedia_login_sessions` .* FOR UPDATE").
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(3))
			mock.ExpectExec("UPDATE `selfmedia_login_sessions` SET").WillReturnResult(sqlmock.NewResult(0, 1))
			update := mock.ExpectExec("UPDATE `publish_records` SET")
			extra := postSubmitExtraArg{safety: retrySafetyOutcomeUnknown}
			if tc.code == "worker_hard_timeout" {
				update.WithArgs("agent", sqlmock.AnyArg(), tc.code, sqlmock.AnyArg(), extra, publish.StatusFailed, sqlmock.AnyArg(),
					record.ID, record.AttemptID, publish.StatusPending, publish.StatusRunning, publish.StatusFailed)
			} else {
				update.WithArgs("agent", sqlmock.AnyArg(), tc.code, sqlmock.AnyArg(), extra, publish.StatusFailed, sqlmock.AnyArg(),
					record.ID, record.AttemptID, publish.StatusRunning)
			}
			update.WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			if err := tc.mark(svc, record, time.Now()); err != nil {
				t.Fatal(err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestHardTimeoutDoneDoesNotBypassFailClosedWhileRecordRunning(t *testing.T) {
	// Regression: the watchdog latch can win first; the worker then observes the
	// latch, skips failRecord/failover, and closes done. A done channel in that
	// ordering must not let the outer worker exit while the durable row remains
	// running.
	if hardTimeoutDoneStateSafe(publish.StatusRunning) {
		t.Fatal("done + running must still persist hard-timeout failure and account lease")
	}
	if hardTimeoutDoneStateSafe(publish.StatusPending) {
		t.Fatal("done + pending is not an authoritative terminal result")
	}
	for _, status := range []string{publish.StatusSuccess, publish.StatusFailed, publish.StatusUnknown} {
		if !hardTimeoutDoneStateSafe(status) {
			t.Errorf("done + terminal status %q should use the already-persisted result", status)
		}
	}
}

// TestWorkerHardTimeoutFailClosedMySQL exercises the durable boundary without
// starting a browser or performing a real publish. It proves that the watchdog
// terminal state and account slot survive every automatic cleanup path and a
// late return from the abandoned worker.
func TestWorkerHardTimeoutFailClosedMySQL(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN to run hard-timeout fail-closed integration test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range []any{
		&acceptancePublishAttempt{}, &LoginSession{}, &desktoplogin.LoginSession{},
		&publish.Record{}, &platformaccount.Account{}, &article.Article{}, &tenant.Organization{},
	} {
		_ = db.Migrator().DropTable(model)
	}
	if err := db.Exec("DROP TABLE IF EXISTS tenant_seq_counters").Error; err != nil {
		t.Fatalf("drop stale sequence table: %v", err)
	}
	if err := db.AutoMigrate(
		&tenant.Organization{}, &article.Article{}, &platformaccount.Account{}, &publish.Record{},
		&LoginSession{}, &desktoplogin.LoginSession{}, &acceptancePublishAttempt{},
	); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE tenant_seq_counters
		(tenant_id BIGINT NOT NULL, entity VARCHAR(64) NOT NULL, seq BIGINT NOT NULL DEFAULT 0,
		 PRIMARY KEY (tenant_id, entity))`).Error; err != nil {
		t.Fatalf("create sequence table: %v", err)
	}
	defer db.Exec("DROP TABLE IF EXISTS tenant_seq_counters") //nolint:errcheck
	if err := db.Create(&tenant.Organization{ID: 1, Name: "hard-timeout tenant", SelfmediaDedupMode: DedupModeNone}).Error; err != nil {
		t.Fatal(err)
	}
	for _, art := range []article.Article{
		{ID: 1, TenantID: 1, Title: "timed out", Status: article.StatusApproved},
		{ID: 2, TenantID: 1, Title: "next", Status: article.StatusApproved},
	} {
		if err := db.Create(&art).Error; err != nil {
			t.Fatal(err)
		}
	}
	account := platformaccount.Account{
		TenantID: 1, PlatformCode: "toutiao", AccountName: "account", CookiesCipher: "credential",
	}
	if err := db.Create(&account).Error; err != nil {
		t.Fatal(err)
	}
	running := publish.Record{
		TenantID: 1, ArticleID: 1, AccountID: account.ID, PlatformCode: "toutiao",
		Mode: publish.ModeManual, Status: publish.StatusRunning, ExecutionChannel: publish.ExecutionOnline,
		ReviewStatus: publish.ReviewAutoApproved,
	}
	next := publish.Record{
		TenantID: 1, ArticleID: 2, AccountID: account.ID, PlatformCode: "toutiao",
		Mode: publish.ModeManual, Status: publish.StatusPending, ExecutionChannel: publish.ExecutionOnline,
		ReviewStatus: publish.ReviewAutoApproved,
	}
	if err := db.Create(&running).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&next).Error; err != nil {
		t.Fatal(err)
	}
	svc := &Service{db: db, log: zap.NewNop()}
	now := time.Now().Truncate(time.Second)

	// An expired manual-session deadline is not evidence that its browser worker
	// has drained. Generic account acquisition (dry-run/health/unknown reconcile)
	// and the online claimant must both leave the waiting guard intact until the
	// coordinated manual cleanup observes manualDone.
	if err := db.Create(&article.Article{ID: 3, TenantID: 1, Title: "guarded", Status: article.StatusApproved}).Error; err != nil {
		t.Fatal(err)
	}
	guardedAccount := platformaccount.Account{
		TenantID: 1, PlatformCode: "toutiao", AccountName: "manual-worker-active", CookiesCipher: "credential",
	}
	if err := db.Create(&guardedAccount).Error; err != nil {
		t.Fatal(err)
	}
	expiredAt := now.Add(-time.Minute)
	manualGuard := LoginSession{
		TenantID: 1, PlatformCode: "toutiao", AccountID: guardedAccount.ID,
		TargetAccountID: guardedAccount.ID, Status: LoginStatusWaiting,
		Phase: LoginPhaseManualBrowse, WorkerID: "manual-worker-still-draining", ExpiresAt: &expiredAt,
	}
	if err := db.Create(&manualGuard).Error; err != nil {
		t.Fatal(err)
	}
	guardedPending := publish.Record{
		TenantID: 1, ArticleID: 3, AccountID: guardedAccount.ID, PlatformCode: "toutiao",
		Mode: publish.ModeManual, Status: publish.StatusPending, ExecutionChannel: publish.ExecutionOnline,
		ReviewStatus: publish.ReviewAutoApproved,
	}
	if err := db.Create(&guardedPending).Error; err != nil {
		t.Fatal(err)
	}
	if _, finish, err := svc.acquireAccountBrowserLeaseControlled(
		context.Background(), 1, guardedAccount.ID, "expired manual worker regression",
	); !errors.Is(err, ErrAccountPublishing) {
		if finish != nil {
			finish(false)
		}
		t.Fatalf("generic acquire bypassed expired manual worker guard: %v", err)
	}
	if svc.claimPublishRecord(guardedPending) {
		t.Fatal("online publish claimed account before expired manual worker drained")
	}
	var retainedManualGuard LoginSession
	if err := db.First(&retainedManualGuard, manualGuard.ID).Error; err != nil || retainedManualGuard.Status != LoginStatusWaiting {
		t.Fatalf("expired manual guard was released by acquire/online claim: %+v err=%v", retainedManualGuard, err)
	}
	// Test-only cleanup stands in for a subsequently confirmed worker drain and
	// keeps the original hard-timeout fixture's record-count assertions isolated.
	if err := db.Delete(&publish.Record{}, guardedPending.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Delete(&LoginSession{}, manualGuard.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Delete(&platformaccount.Account{}, guardedAccount.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Delete(&article.Article{}, 3).Error; err != nil {
		t.Fatal(err)
	}

	// A late worker can commit success before the watchdog transaction obtains
	// its locks. That authoritative outcome must not leave a permanent account
	// lease behind.
	succeeded := publish.Record{
		TenantID: 1, ArticleID: 1, AccountID: account.ID, PlatformCode: "toutiao",
		Mode: publish.ModeManual, Status: publish.StatusSuccess, ExecutionChannel: publish.ExecutionOnline,
		ReviewStatus: publish.ReviewAutoApproved,
	}
	if err := db.Create(&succeeded).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.markWorkerHardTimeout(succeeded, now); err != nil {
		t.Fatal(err)
	}
	var successLeaseCount int64
	if err := db.Model(&LoginSession{}).
		Where("target_account_id = ? AND status = ?", account.ID, LoginStatusWaiting).
		Count(&successLeaseCount).Error; err != nil || successLeaseCount != 0 {
		t.Fatalf("successful late worker left hard-timeout lease count=%d err=%v", successLeaseCount, err)
	}
	// The success row above is an isolated race fixture, not part of the two-row
	// fail-closed scenario asserted below.
	if err := db.Delete(&succeeded).Error; err != nil {
		t.Fatal(err)
	}
	// The watchdog latch wins atomically over a cancellation-induced worker
	// error, so login/account errors cannot enter the failover path in the gap
	// before the durable failure transition commits.
	svc.markWorkerAbandoned(running.ID)
	if svc.failRecordFromWorker(running.ID, platform.ErrLoginRequired) {
		t.Fatal("abandoned worker created a retryable/failover-eligible failure")
	}
	var beforeTransition publish.Record
	if err := db.First(&beforeTransition, running.ID).Error; err != nil || beforeTransition.Status != publish.StatusRunning {
		t.Fatalf("abandoned worker mutated record before durable transition: status=%q err=%v", beforeTransition.Status, err)
	}
	if err := svc.markWorkerHardTimeout(running, now); err != nil {
		t.Fatal(err)
	}

	var stored publish.Record
	if err := db.First(&stored, running.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != publish.StatusFailed || stored.ErrorCode != "worker_hard_timeout" {
		t.Fatalf("hard-timeout record = status %q code %q", stored.Status, stored.ErrorCode)
	}
	var ex recordExtra
	if err := json.Unmarshal(stored.Extra, &ex); err != nil {
		t.Fatal(err)
	}
	if ex.Verification != nil || ex.RetrySafety != retrySafetyOutcomeUnknown || ex.FailurePhase != "result_verification" {
		t.Fatalf("hard-timeout diagnostics = %+v", ex)
	}
	if err := svc.RetryRecord(1, stored.ID); !errors.Is(err, ErrFinalSubmitProtected) {
		t.Fatalf("retry hard-timeout = %v, want protected", err)
	}
	if err := svc.DeleteRecord(1, stored.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete hard-timeout = %v, want not found", err)
	}
	if shouldFailover(stored.ErrorCode) {
		t.Fatal("hard-timeout record qualified for account failover")
	}

	var lease LoginSession
	if err := db.Where("target_account_id = ? AND status = ?", account.ID, LoginStatusWaiting).
		First(&lease).Error; err != nil {
		t.Fatal(err)
	}
	if lease.ExpiresAt != nil || !strings.HasPrefix(lease.WorkerID, hardTimeoutLeasePrefix) {
		t.Fatalf("hard-timeout lease is not permanent/internal: %+v", lease)
	}

	// Neither generic expiry nor the old manual-browser worker may release the
	// converted slot.
	if err := expireStaleAccountBrowserLeasesTx(db, account.ID, now.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := svc.markManualSessionClosed(lease.ID, 1); !errors.Is(err, ErrManualSessionBusy) {
		t.Fatalf("manual close hard-timeout lease = %v", err)
	}
	svc.setManualBrowserExpired(lease.ID)
	if _, _, _, err := svc.reconcileStaleManualBrowserSessions(account.ID, now.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&lease, lease.ID).Error; err != nil || lease.Status != LoginStatusWaiting {
		t.Fatalf("hard-timeout lease was released: status=%q err=%v", lease.Status, err)
	}

	if svc.claimPublishRecord(next) {
		t.Fatal("next task claimed the account protected by a hard-timeout browser slot")
	}

	// A late failure/success from the abandoned goroutine cannot rewrite the
	// failed record, and no cleanup is connected to its return.
	if svc.failRecordFromWorker(running.ID, platform.ErrPlatformDown) {
		t.Fatal("late abandoned worker failure changed the hard-timeout record")
	}
	lateSuccess := db.Model(&publish.Record{}).
		Where("id = ? AND status = ?", running.ID, publish.StatusRunning).
		Update("status", publish.StatusSuccess)
	if lateSuccess.Error != nil || lateSuccess.RowsAffected != 0 {
		t.Fatalf("late abandoned worker success update = rows %d err %v", lateSuccess.RowsAffected, lateSuccess.Error)
	}
	if err := db.First(&stored, running.ID).Error; err != nil || stored.Status != publish.StatusFailed {
		t.Fatalf("late worker changed conservative terminal state: status=%q err=%v", stored.Status, err)
	}
	if err := db.First(&lease, lease.ID).Error; err != nil || lease.Status != LoginStatusWaiting {
		t.Fatalf("late worker released browser slot: status=%q err=%v", lease.Status, err)
	}
	var recordCount int64
	if err := db.Model(&publish.Record{}).Count(&recordCount).Error; err != nil || recordCount != 2 {
		t.Fatalf("abandoned worker manufactured failover record: count=%d err=%v", recordCount, err)
	}

	if _, err := svc.ClearOrphanAccountGuard(1, account.ID, lease.ID, 99, false); !errors.Is(err, ErrOrphanGuardConfirmationRequired) {
		t.Fatalf("guard cleared without explicit old-process confirmation: %v", err)
	}
	cleared, err := svc.ClearOrphanAccountGuard(1, account.ID, lease.ID, 99, true)
	if err != nil {
		t.Fatalf("clear confirmed orphan guard: %v", err)
	}
	if cleared.Status != LoginStatusCancelled || cleared.WorkerID != lease.WorkerID || !strings.Contains(cleared.Note, "99") {
		t.Fatalf("cleared guard lost audit evidence: %+v", cleared)
	}
	var retained LoginSession
	if err := db.First(&retained, lease.ID).Error; err != nil || retained.Status != LoginStatusCancelled || retained.WorkerID != lease.WorkerID {
		t.Fatalf("guard row was deleted or audit identity changed: %+v err=%v", retained, err)
	}
	if !svc.claimPublishRecord(next) {
		t.Fatal("confirmed orphan release did not make the protected account claimable")
	}

	// A normal internal lease whose owner process crashed retains its last
	// heartbeat deadline. It must stay locked while that deadline is live, then
	// become explicitly clearable after expiry and operator process-stop proof.
	crashedAccount := platformaccount.Account{
		TenantID: 1, PlatformCode: "toutiao", AccountName: "crashed-owner", CookiesCipher: "credential",
	}
	if err := db.Create(&crashedAccount).Error; err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	crashedLease := LoginSession{
		TenantID: 1, PlatformCode: "toutiao", AccountID: crashedAccount.ID,
		TargetAccountID: crashedAccount.ID, Status: LoginStatusWaiting,
		Phase: LoginPhaseManualSaving, WorkerID: "account-operation:crashed-owner", ExpiresAt: &future,
	}
	if err := db.Create(&crashedLease).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ClearOrphanAccountGuard(1, crashedAccount.ID, crashedLease.ID, 99, true); !errors.Is(err, ErrOrphanGuardNotClearable) {
		t.Fatalf("live internal lease was clearable: %v", err)
	}
	past := time.Now().Add(-time.Minute)
	if err := db.Model(&LoginSession{}).Where("id = ?", crashedLease.ID).Update("expires_at", past).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ClearOrphanAccountGuard(1, crashedAccount.ID, crashedLease.ID, 99, true); err != nil {
		t.Fatalf("expired crashed-owner lease was not clearable: %v", err)
	}

	ambiguousAccount := platformaccount.Account{
		TenantID: 1, PlatformCode: "toutiao", AccountName: "ambiguous", CookiesCipher: "credential",
	}
	if err := db.Create(&ambiguousAccount).Error; err != nil {
		t.Fatal(err)
	}
	ambiguousRecord := publish.Record{
		TenantID: 1, ArticleID: 1, AccountID: ambiguousAccount.ID, PlatformCode: "toutiao",
		Mode: publish.ModeManual, Status: publish.StatusRunning, ExecutionChannel: publish.ExecutionOnline,
		ReviewStatus: publish.ReviewAutoApproved,
	}
	if err := db.Create(&ambiguousRecord).Error; err != nil {
		t.Fatal(err)
	}
	transportLost := &transportAmbiguousPlatformError{err: platform.ErrPlatformDown}
	if svc.failRecord(ambiguousRecord.ID, transportLost) {
		t.Fatal("ambiguous transport must never create a retryable/failover-eligible failure")
	}
	if err := db.First(&ambiguousRecord, ambiguousRecord.ID).Error; err != nil {
		t.Fatal(err)
	}
	if ambiguousRecord.Status != publish.StatusFailed || ambiguousRecord.ErrorCode != "submit_not_completed" || !RecordHasFinalSubmitEvidence(ambiguousRecord) {
		t.Fatalf("ambiguous transport state=%q code=%q", ambiguousRecord.Status, ambiguousRecord.ErrorCode)
	}
	var ambiguousGuard LoginSession
	if err := db.Where("target_account_id = ? AND status = ?", ambiguousAccount.ID, LoginStatusWaiting).
		First(&ambiguousGuard).Error; err != nil {
		t.Fatal(err)
	}
	if ambiguousGuard.ExpiresAt != nil || !strings.HasPrefix(ambiguousGuard.WorkerID, "account-operation:transport-ambiguous:") {
		t.Fatalf("ambiguous transport did not preserve account guard: %+v", ambiguousGuard)
	}
	guardInfo := svc.ActiveAccountRecoveryGuard(1, ambiguousAccount.ID)
	if guardInfo == nil || guardInfo.ID != ambiguousGuard.ID || guardInfo.RecordID != ambiguousRecord.ID ||
		guardInfo.Reason != "transport_ambiguous" {
		t.Fatalf("ambiguous guard not diagnosed for tenant: %+v", guardInfo)
	}
	if otherTenant := svc.ActiveAccountRecoveryGuard(2, ambiguousAccount.ID); otherTenant != nil {
		t.Fatalf("recovery guard leaked across tenants: %+v", otherTenant)
	}
	guards, err := svc.ListOrphanAccountGuards()
	if err != nil {
		t.Fatalf("list orphan account guards: %v", err)
	}
	found := false
	for _, guard := range guards {
		if guard.ID == ambiguousGuard.ID {
			found = guard.RecordID == ambiguousRecord.ID && guard.AccountID == ambiguousAccount.ID &&
				guard.RecordStatus == publish.StatusFailed
		}
	}
	if !found {
		t.Fatalf("ambiguous guard missing from recovery list: %+v", guards)
	}

	staleAccount := platformaccount.Account{
		TenantID: 1, PlatformCode: "toutiao", AccountName: "stale", CookiesCipher: "credential",
	}
	if err := db.Create(&staleAccount).Error; err != nil {
		t.Fatal(err)
	}
	staleRecord := publish.Record{
		TenantID: 1, ArticleID: 2, AccountID: staleAccount.ID, PlatformCode: "toutiao",
		Mode: publish.ModeManual, Status: publish.StatusRunning, ExecutionChannel: publish.ExecutionOnline,
		ReviewStatus: publish.ReviewAutoApproved, UpdatedAt: time.Now().Add(-staleRunningAfter - time.Minute),
	}
	if err := db.Create(&staleRecord).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&staleRecord).Update("updated_at", time.Now().Add(-staleRunningAfter-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	svc.recoverStaleRunning()
	if err := db.First(&staleRecord, staleRecord.ID).Error; err != nil || staleRecord.Status != publish.StatusFailed || !RecordHasFinalSubmitEvidence(staleRecord) {
		t.Fatalf("stale worker was made retryable: status=%q err=%v", staleRecord.Status, err)
	}
	var staleGuard LoginSession
	if err := db.Where("target_account_id = ? AND status = ?", staleAccount.ID, LoginStatusWaiting).
		First(&staleGuard).Error; err != nil || staleGuard.ExpiresAt != nil {
		t.Fatalf("stale worker account was not durably guarded: %+v err=%v", staleGuard, err)
	}
}
