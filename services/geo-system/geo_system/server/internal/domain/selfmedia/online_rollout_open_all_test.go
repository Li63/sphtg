package selfmedia

import (
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func onlineRolloutMockService(t *testing.T) (*Service, sqlmock.Sqlmock) {
	t.Helper()
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}),
		&gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	return &Service{db: db}, mock
}

func TestOnlineGlobalAdmissionCoversEveryPlatformAndFailedSohuCanary(t *testing.T) {
	for _, code := range AllCodes() {
		t.Run(code, func(t *testing.T) {
			svc, mock := onlineRolloutMockService(t)
			mock.ExpectQuery("SELECT .* FROM `system_settings`").
				WithArgs(settingsCategory, keyOnlineRolloutOpenAll, 1).
				WillReturnRows(sqlmock.NewRows([]string{"setting_value", "updated_at"}).AddRow("true", time.Now()))
			mock.ExpectQuery("SELECT .* FROM `system_settings`").
				WithArgs(settingsCategory, keySafeProbeState, 1).
				WillReturnRows(sqlmock.NewRows([]string{"setting_value"}).AddRow("{}"))
			rec := publish.Record{ID: 42, TenantID: 1, AccountID: 2, PlatformCode: code, ExecutionChannel: publish.ExecutionOnline}
			admission, err := svc.rolloutGateAdmission(rec, time.Now())
			if err != nil || !admission.Allowed || !admission.OnlineGlobal || admission.Canary {
				t.Fatalf("online global admission for %s: %+v, %v", code, admission, err)
			}
			// The global grant does not consult the failed Sohu canary state.
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOnlineGlobalSwitchDoesNotReleaseDesktop(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	mock.ExpectQuery("SELECT .* FROM `system_settings`").
		WithArgs(settingsCategory, keyDesktopRolloutGateConfig, 1).
		WillReturnRows(sqlmock.NewRows([]string{"setting_value", "updated_at"}).AddRow("{}", time.Now()))
	rec := publish.Record{ID: 42, TenantID: 1, AccountID: 2, PlatformCode: "sohu", ExecutionChannel: publish.ExecutionDesktop}
	admission, err := svc.rolloutGateAdmission(rec, time.Now())
	if err != nil || admission.Allowed || admission.OnlineGlobal {
		t.Fatalf("desktop rollout unexpectedly changed: %+v, %v", admission, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyOnlineManualOpenDoesNotGrantDesktop(t *testing.T) {
	now := time.Now().UTC()
	online := publish.Record{ID: 71, AccountID: 29, PlatformCode: "csdn", ExecutionChannel: publish.ExecutionOnline}
	svc, mock := onlineRolloutMockService(t)
	mock.ExpectQuery("SELECT .* FROM `system_settings`").WithArgs(settingsCategory, keyOnlineRolloutOpenAll, 1).
		WillReturnRows(sqlmock.NewRows([]string{"setting_value", "updated_at"}).AddRow("false", now))
	mock.ExpectQuery("SELECT .* FROM `system_settings`").WithArgs(settingsCategory, keyRolloutGateConfig, 1).
		WillReturnRows(sqlmock.NewRows([]string{"setting_value", "updated_at"}).AddRow(
			`{"csdn":{"phase":"manual_open","manual_review":true,"approved_at":"2026-10-15T03:58:39Z"}}`, now))
	mock.ExpectQuery("SELECT .* FROM `system_settings`").WithArgs(settingsCategory, keyRolloutGateState, 1).
		WillReturnRows(sqlmock.NewRows([]string{"setting_value", "updated_at"}).AddRow("{}", now))
	admission, err := svc.rolloutGateAdmission(online, now)
	if err != nil || !admission.Allowed {
		t.Fatalf("legacy online manual-open changed: %+v err=%v", admission, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}

	svc, mock = onlineRolloutMockService(t)
	mock.ExpectQuery("SELECT .* FROM `system_settings`").WithArgs(settingsCategory, keyDesktopRolloutGateConfig, 1).
		WillReturnRows(sqlmock.NewRows([]string{"setting_value", "updated_at"}))
	desktop := online
	desktop.ExecutionChannel = publish.ExecutionDesktop
	admission, err = svc.rolloutGateAdmission(desktop, now)
	if err != nil || admission.Allowed {
		t.Fatalf("legacy online config released desktop: %+v err=%v", admission, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopCheckpointUsesOnlyDesktopRolloutGrant(t *testing.T) {
	now := time.Now().UTC()
	rec := publish.Record{ID: 71, AccountID: 29, PlatformCode: "csdn", ExecutionChannel: publish.ExecutionDesktop}
	for _, tc := range []struct {
		name       string
		config     string
		wantUnsafe bool
	}{
		{"missing desktop config", "", true},
		{"revoked desktop config", `{"csdn":{"phase":"disabled"}}`, true},
		{"exact desktop canary", `{"csdn":{"phase":"canary","canary_account_id":29,"canary_record_id":71}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, mock := onlineRolloutMockService(t)
			mock.ExpectQuery("SELECT .* FROM `system_settings` .* FOR UPDATE").
				WithArgs(settingsCategory, keyDesktopRolloutGateConfig, keyDesktopRolloutGateState).
				WillReturnRows(sqlmock.NewRows([]string{"setting_key", "setting_value"}).
					AddRow(keyDesktopRolloutGateConfig, tc.config).AddRow(keyDesktopRolloutGateState, "{}"))
			err := desktopCheckpointRolloutAdmissionTx(svc.db, rec, now)
			if tc.wantUnsafe != errors.Is(err, ErrDesktopUnsafeCheckpoint) {
				t.Fatalf("checkpoint admission err=%v, wantUnsafe=%v", err, tc.wantUnsafe)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCanaryObservationWritesOnlyItsChannelState(t *testing.T) {
	for _, tc := range []struct {
		channel  string
		stateKey string
	}{
		{publish.ExecutionDesktop, keyDesktopRolloutGateState},
		{publish.ExecutionOnline, keyRolloutGateState},
	} {
		t.Run(tc.channel, func(t *testing.T) {
			svc, mock := onlineRolloutMockService(t)
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT .* FROM `system_settings` .* FOR UPDATE").
				WithArgs(settingsCategory, tc.stateKey, 1).
				WillReturnRows(sqlmock.NewRows([]string{"id", "setting_value"}).AddRow(12, "{}"))
			mock.ExpectExec("UPDATE `system_settings`").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			rec := publish.Record{ID: 71, AccountID: 29, PlatformCode: "csdn", ExecutionChannel: tc.channel}
			if err := svc.recordRolloutCanaryOutcome(rec, nil, time.Now().UTC()); err != nil {
				t.Fatalf("record canary outcome: %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOnlineGlobalClaimRereadsLockedSwitch(t *testing.T) {
	for _, raw := range []string{"true", "false"} {
		t.Run(raw, func(t *testing.T) {
			svc, mock := onlineRolloutMockService(t)
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT .* FROM `system_settings` .* FOR UPDATE").
				WithArgs(settingsCategory, keyOnlineRolloutOpenAll, 1).
				WillReturnRows(sqlmock.NewRows([]string{"setting_value"}).AddRow(raw))
			mock.ExpectCommit()
			if err := svc.db.Transaction(func(tx *gorm.DB) error {
				got, err := onlineRolloutOpenAllTx(tx)
				if err != nil || got != (raw == "true") {
					t.Fatalf("locked switch %q: got %v, %v", raw, got, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
