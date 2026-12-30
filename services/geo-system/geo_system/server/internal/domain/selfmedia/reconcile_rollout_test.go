package selfmedia

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

type availableSchedulerProvider struct{ platform.BrowserProvider }

func (availableSchedulerProvider) Available() bool { return true }

func TestReconcileSkipsDeniedQueueHeadBeforeTakingWorkerSlot(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	svc.provider = availableSchedulerProvider{}
	svc.log = zap.NewNop()
	svc.schedulerDiagLast = time.Now()
	// No worker may start. Reaching the global limiter after the second record
	// proves that the denied first record did not consume a slot or stop the scan.
	svc.globalLim = newLimiter(0)
	svc.tenantLim = newTenantLimiters(1)
	now := time.Now().UTC()
	mock.ExpectQuery("SELECT .* FROM `publish_records`").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "tenant_id", "article_id", "account_id", "platform_code", "status",
			"execution_channel", "current_step", "created_at", "updated_at",
		}).
			AddRow(1, 1, 11, 21, "sohu", publish.StatusPending, publish.ExecutionOnline, "", now, now).
			AddRow(2, 1, 12, 22, "zhihu", publish.StatusPending, publish.ExecutionOnline, "", now, now.Add(time.Second)))
	mock.ExpectQuery("SELECT .* FROM `publish_records`").
		WillReturnRows(sqlmock.NewRows([]string{"tenant_id", "platform_code", "n"}))
	expectPoolPolicy(mock, 0, 0)
	config := `{"sohu":{"phase":"canary","canary_account_id":999,"canary_record_id":999},` +
		`"zhihu":{"phase":"manual_open","manual_review":true,"approved_at":"2026-10-27T00:00:00Z"}}`
	setting := func(key, value string) {
		mock.ExpectQuery("SELECT .* FROM `system_settings`").
			WithArgs(settingsCategory, key, 1).
			WillReturnRows(sqlmock.NewRows([]string{"setting_value", "updated_at"}).AddRow(value, now))
	}
	setting(keyOnlineRolloutOpenAll, "false")
	setting(keyRolloutGateConfig, config)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `publish_records`").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	setting(keyOnlineRolloutOpenAll, "false")
	setting(keyRolloutGateConfig, config)
	setting(keyRolloutGateState, "{}")
	setting(keySafeProbeTargets, "{}")
	state, err := json.Marshal(map[string]durablePlatformCircuit{
		"zhihu": {Fingerprint: "old", TriggeredAt: now.Add(-time.Hour), ResumeAt: now.Add(-time.Minute)},
	})
	if err != nil {
		t.Fatal(err)
	}
	setting(keyFailureCircuitState, string(state))
	svc.reconcileOnce()
	if got := svc.schedulerRolloutDenied.Load(); got != 1 {
		t.Fatalf("rollout denied count = %d, want 1", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestReconcileSkipsOpenCircuitBeforeTakingWorkerSlot(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	svc.provider = availableSchedulerProvider{}
	svc.log = zap.NewNop()
	svc.schedulerDiagLast = time.Now()
	svc.globalLim = newLimiter(0)
	svc.tenantLim = newTenantLimiters(1)
	now := time.Now().UTC()
	mock.ExpectQuery("SELECT .* FROM `publish_records`").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "tenant_id", "article_id", "account_id", "platform_code", "status",
			"execution_channel", "created_at", "updated_at",
		}).
			AddRow(1, 1, 11, 21, "sohu", publish.StatusPending, publish.ExecutionOnline, now, now).
			AddRow(2, 1, 12, 22, "zhihu", publish.StatusPending, publish.ExecutionOnline, now, now.Add(time.Second)))
	mock.ExpectQuery("SELECT .* FROM `publish_records`").
		WillReturnRows(sqlmock.NewRows([]string{"tenant_id", "platform_code", "n"}))
	expectPoolPolicy(mock, 0, 0)
	state, err := json.Marshal(map[string]durablePlatformCircuit{
		"sohu":  {Fingerprint: "public_home", TriggeredAt: now.Add(-time.Minute), ResumeAt: now.Add(time.Hour)},
		"zhihu": {Fingerprint: "old", TriggeredAt: now.Add(-time.Hour), ResumeAt: now.Add(-time.Minute)},
	})
	if err != nil {
		t.Fatal(err)
	}
	setting := func(key, value string) {
		mock.ExpectQuery("SELECT .* FROM `system_settings`").
			WithArgs(settingsCategory, key, 1).
			WillReturnRows(sqlmock.NewRows([]string{"setting_value", "updated_at"}).AddRow(value, now))
	}
	setting(keyOnlineRolloutOpenAll, "true")
	setting(keySafeProbeState, "{}")
	setting(keySafeProbeTargets, "{}")
	setting(keyFailureCircuitState, string(state))
	setting(keySafeProbeState, "{}")
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `publish_records`").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	setting(keyOnlineRolloutOpenAll, "true")
	setting(keySafeProbeState, "{}")
	setting(keySafeProbeTargets, "{}")
	setting(keyFailureCircuitState, string(state))
	svc.reconcileOnce()
	if got := svc.schedulerCircuitBlocked.Load(); got != 1 {
		t.Fatalf("circuit blocked count = %d, want 1", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestReconcileSkipsBusyAccountBeforeTakingWorkerSlot(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	svc.provider = availableSchedulerProvider{}
	svc.log = zap.NewNop()
	svc.schedulerDiagLast = time.Now()
	// A zero-capacity limiter makes the eligible second record stop only after
	// its account precheck. The busy first record must never reach that limiter.
	svc.globalLim = newLimiter(0)
	svc.tenantLim = newTenantLimiters(1)
	now := time.Now().UTC()
	mock.ExpectQuery("SELECT .* FROM `publish_records`").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "tenant_id", "article_id", "account_id", "platform_code", "status",
			"execution_channel", "created_at", "updated_at",
		}).
			AddRow(1, 1, 11, 21, "zhihu", publish.StatusPending, publish.ExecutionOnline, now, now).
			AddRow(2, 1, 12, 22, "sohu", publish.StatusPending, publish.ExecutionOnline, now, now.Add(time.Second)))
	mock.ExpectQuery("SELECT .* FROM `publish_records`").
		WillReturnRows(sqlmock.NewRows([]string{"tenant_id", "platform_code", "n"}))
	expectPoolPolicy(mock, 0, 0)
	setting := func(key, value string) {
		mock.ExpectQuery("SELECT .* FROM `system_settings`").
			WithArgs(settingsCategory, key, 1).
			WillReturnRows(sqlmock.NewRows([]string{"setting_value", "updated_at"}).AddRow(value, now))
	}
	state, err := json.Marshal(map[string]durablePlatformCircuit{
		"zhihu": {Fingerprint: "old", TriggeredAt: now.Add(-time.Hour), ResumeAt: now.Add(-time.Minute)},
		"sohu":  {Fingerprint: "old", TriggeredAt: now.Add(-time.Hour), ResumeAt: now.Add(-time.Minute)},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		setting(keyOnlineRolloutOpenAll, "true")
		setting(keySafeProbeState, "{}")
		setting(keySafeProbeTargets, "{}")
		setting(keyFailureCircuitState, string(state))
		mock.ExpectQuery("SELECT count.* FROM `publish_records`").
			WithArgs(int64(21+i), publish.StatusRunning).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery("SELECT count.* FROM `selfmedia_login_sessions`").
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1 - i))
		if i == 1 {
			mock.ExpectQuery("SELECT count.* FROM `desktop_login_sessions`").
				WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		}
	}
	svc.reconcileOnce()
	if got := svc.schedulerAccountBlocked.Load(); got != 1 {
		t.Fatalf("account blocked count = %d, want 1", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
