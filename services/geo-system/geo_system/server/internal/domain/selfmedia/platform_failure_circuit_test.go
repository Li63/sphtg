package selfmedia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	platformaccount "github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestFinalSubmitCircuitStateBlocksOnlyActiveEpoch(t *testing.T) {
	now := time.Date(2026, 10, 15, 4, 0, 0, 0, time.UTC)
	epoch := durablePlatformCircuit{
		Fingerprint: "sohu:body:platform_down", TriggeredAt: now.Add(-time.Minute),
		ResumeAt: now.Add(time.Hour),
	}
	for _, tc := range []struct {
		name  string
		state durablePlatformCircuit
		want  bool
	}{
		{name: "active", state: epoch, want: true},
		{name: "expired", state: durablePlatformCircuit{Fingerprint: epoch.Fingerprint, TriggeredAt: epoch.TriggeredAt, ResumeAt: now.Add(-time.Second)}},
		{name: "cleared", state: durablePlatformCircuit{Fingerprint: epoch.Fingerprint, TriggeredAt: epoch.TriggeredAt, ResumeAt: epoch.ResumeAt, ClearedAt: now}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(map[string]durablePlatformCircuit{"sohu": tc.state})
			if err != nil {
				t.Fatal(err)
			}
			active, err := platformCircuitActiveFromState(string(raw), "SOHU", now)
			if err != nil || active != tc.want {
				t.Fatalf("active=%v err=%v, want %v", active, err, tc.want)
			}
		})
	}
	if _, err := platformCircuitActiveFromState("{broken", "sohu", now); err == nil {
		t.Fatal("corrupt durable circuit state was accepted")
	}
	if _, err := platformCircuitActiveFromState("null", "sohu", now); err == nil {
		t.Fatal("null durable circuit state was accepted")
	}
	svc := &Service{}
	svc.setPlatformCircuitFailureOverride("sohu")
	if err := svc.requireNoActivePlatformCircuitTx(nil, "sohu", now); !errors.Is(err, errFinalSubmitCircuitOpen) {
		t.Fatalf("in-memory persistence failure admitted checkpoint: %v", err)
	}
	if code := classifyErr(errFinalSubmitCircuitOpen); code != "platform_circuit_open" {
		t.Fatalf("circuit error classified as %q", code)
	}
	if phase, _, safety := deriveFailureDiagnostics("sohu", "点击发布", "platform_circuit_open", false); phase != "pre_submit" || safety != retrySafetyManualActionRequired {
		t.Fatalf("circuit diagnostic phase=%q retry_safety=%q", phase, safety)
	}
}

func TestCircuitTriggeredAtRequiresThreeMatchingFailuresWithinWindow(t *testing.T) {
	base := time.Date(2026, 10, 11, 10, 0, 0, 0, time.UTC)
	if got := circuitTriggeredAt([]platformFailureSample{
		{Fingerprint: "toutiao:body:platform_down", At: base},
		{Fingerprint: "toutiao:title:platform_down", At: base.Add(time.Minute)},
		{Fingerprint: "toutiao:body:platform_down", At: base.Add(2 * time.Minute)},
	}); !got.IsZero() {
		t.Fatalf("different fingerprints opened circuit at %v", got)
	}
	want := base.Add(9 * time.Minute)
	got := circuitTriggeredAt([]platformFailureSample{
		{Fingerprint: "toutiao:body:platform_down", At: base},
		{Fingerprint: "toutiao:body:platform_down", At: base.Add(5 * time.Minute)},
		{Fingerprint: "toutiao:body:platform_down", At: want},
	})
	if !got.Equal(want) {
		t.Fatalf("triggered at %v, want %v", got, want)
	}
}

func TestDurablePlatformCircuitOrdersEventsAndRearmsAfterSafeProbeMySQL(t *testing.T) {
	db := openPlatformCircuitTestDB(t)
	errRollback := errors.New("rollback ordering and rearm test")
	err := db.Transaction(func(tx *gorm.DB) error {
		code := "toutiao"
		if err := tx.Where("category = ? AND setting_key IN ?", settingsCategory,
			[]string{keyFailureCircuitState, keySafeProbeState}).Delete(&systemsettings.Setting{}).Error; err != nil {
			t.Fatal(err)
		}
		fingerprint := code + ":body_write:platform_down:body_editor"
		base := time.Now().UTC().Add(-time.Minute)
		for _, at := range []time.Time{base.Add(2 * time.Second), base, base.Add(time.Second)} {
			if err := recordPlatformFailureEventTx(tx, code, fingerprint, at); err != nil {
				t.Fatal(err)
			}
		}
		svc := &Service{db: tx, failureCircuitFailures: map[string]struct{}{}, safeProbeFailures: map[string]safeProbeOutcome{}}
		state, found, err := svc.durablePlatformCircuit(code)
		if err != nil || !found || !state.active(time.Now()) {
			t.Fatalf("reverse-ordered events did not open circuit: state=%+v found=%v err=%v", state, found, err)
		}
		if len(state.Samples) != 3 || state.Samples[1].At.Before(state.Samples[0].At) || state.Samples[2].At.Before(state.Samples[1].At) {
			t.Fatalf("durable samples are not sorted: %+v", state.Samples)
		}

		svc, target, art := exactSafeProbeFixture(t, tx, code)
		svc.setPlatformCircuitFailureOverride(code)
		if err := svc.recordSafeProbeOutcome(code, target, "passed", ""); err != nil {
			t.Fatalf("record passed safe probe: %v", err)
		}
		if svc.platformCircuitFailureOverride(code) {
			t.Fatal("persisted exact safe probe did not clear fail-closed override")
		}
		state, found, err = svc.durablePlatformCircuit(code)
		if err != nil || !found || state.ClearedAt.IsZero() || state.active(time.Now()) {
			t.Fatalf("safe probe did not persist circuit clear epoch: state=%+v found=%v err=%v", state, found, err)
		}
		if err := tx.Model(&article.Article{}).Where("id = ?", art.ID).
			Updates(map[string]any{"content": "changed after safe probe", "content_md": "changed after safe probe"}).Error; err != nil {
			t.Fatal(err)
		}
		if open, err := svc.platformFailureCircuitOpen(publish.Record{PlatformCode: code, Status: publish.StatusPending}); err != nil || !open {
			t.Fatalf("cleared circuit bypassed current snapshot validation: open=%v err=%v", open, err)
		}
		for i := 1; i <= platformFailureThreshold; i++ {
			if err := recordPlatformFailureEventTx(tx, code, fingerprint, state.ClearedAt.Add(time.Duration(i)*time.Nanosecond)); err != nil {
				t.Fatal(err)
			}
		}
		state, _, err = svc.durablePlatformCircuit(code)
		if err != nil || !state.active(time.Now()) || !state.TriggeredAt.After(state.ClearedAt) {
			t.Fatalf("three post-probe failures did not re-open circuit: state=%+v err=%v", state, err)
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("transaction = %v", err)
	}
}

func TestPassedProbeRechecksSnapshotBeforeClearingCircuitMySQL(t *testing.T) {
	db := openPlatformCircuitTestDB(t)
	errRollback := errors.New("rollback probe snapshot test")
	err := db.Transaction(func(tx *gorm.DB) error {
		code := "toutiao"
		if err := tx.Where("category = ? AND setting_key IN ?", settingsCategory,
			[]string{keyFailureCircuitState, keySafeProbeState, keySafeProbeTargets}).Delete(&systemsettings.Setting{}).Error; err != nil {
			t.Fatal(err)
		}
		fingerprint := code + ":body_write:platform_down:body_editor"
		base := time.Now().UTC().Add(-time.Minute)
		for i := 0; i < platformFailureThreshold; i++ {
			if err := recordPlatformFailureEventTx(tx, code, fingerprint, base.Add(time.Duration(i)*time.Second)); err != nil {
				t.Fatal(err)
			}
		}
		svc, staleTarget, art := exactSafeProbeFixture(t, tx, code)
		if err := tx.Model(&article.Article{}).Where("id = ?", art.ID).
			Updates(map[string]any{"content": "new immutable snapshot", "content_md": "new immutable snapshot"}).Error; err != nil {
			t.Fatal(err)
		}
		if err := svc.recordSafeProbeOutcome(code, staleTarget, "passed", ""); err == nil {
			t.Fatal("changed snapshot was allowed to clear durable circuit")
		}
		state, found, err := svc.durablePlatformCircuit(code)
		if err != nil || !found || !state.ClearedAt.IsZero() || !state.active(time.Now()) {
			t.Fatalf("changed snapshot mutated circuit state: state=%+v found=%v err=%v", state, found, err)
		}
		if !svc.platformCircuitFailureOverride(code) {
			t.Fatal("snapshot race did not leave admission fail closed")
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("transaction = %v", err)
	}
}

func TestPersistedFailedProbeSurvivesRestartOnlyWhenConfiguredMySQL(t *testing.T) {
	db := openPlatformCircuitTestDB(t)
	errRollback := errors.New("rollback persisted failed probe test")
	err := db.Transaction(func(tx *gorm.DB) error {
		code := "toutiao"
		if err := tx.Where("category = ? AND setting_key IN ?", settingsCategory,
			[]string{keySafeProbeState, keySafeProbeTargets}).Delete(&systemsettings.Setting{}).Error; err != nil {
			t.Fatal(err)
		}
		targets := `{"toutiao":{"tenant_id":1,"account_id":2,"article_id":3,"declare_ai":false}}`
		failedStates, _ := json.Marshal(map[string]safeProbeOutcome{code: {
			Status: "failed", TenantID: 1, AccountID: 2, ArticleID: 3,
			CheckedAt: time.Now().UTC().Add(-time.Hour), ErrorCode: "platform_down",
		}})
		if err := tx.Create(&[]systemsettings.Setting{
			{Category: settingsCategory, SettingKey: keySafeProbeTargets, SettingValue: targets},
			{Category: settingsCategory, SettingKey: keySafeProbeState, SettingValue: string(failedStates)},
		}).Error; err != nil {
			t.Fatal(err)
		}
		settingsSvc := systemsettings.NewService(tx)
		svc := &Service{db: tx, settings: settingsSvc, safeProbeBootAt: time.Now().UTC(), safeProbeFailures: map[string]safeProbeOutcome{}}
		if maintenance, err := svc.platformProbeMaintenance(publish.Record{PlatformCode: code}); err != nil || !maintenance {
			t.Fatalf("persisted configured failure ignored after restart: maintenance=%v err=%v", maintenance, err)
		}
		if err := tx.Model(&systemsettings.Setting{}).Where("category = ? AND setting_key = ?", settingsCategory, keySafeProbeTargets).
			Update("setting_value", "{}").Error; err != nil {
			t.Fatal(err)
		}
		settingsSvc.Invalidate()
		if maintenance, err := svc.platformProbeMaintenance(publish.Record{PlatformCode: code}); err != nil || maintenance {
			t.Fatalf("unconfigured platform was locked by historical failure: maintenance=%v err=%v", maintenance, err)
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("transaction = %v", err)
	}
}

func TestConfiguredProbeRequiresCurrentBootSuccessMySQL(t *testing.T) {
	db := openPlatformCircuitTestDB(t)
	errRollback := errors.New("rollback current boot probe test")
	err := db.Transaction(func(tx *gorm.DB) error {
		code := "toutiao"
		if err := tx.Where("category = ? AND setting_key IN ?", settingsCategory,
			[]string{keySafeProbeState, keySafeProbeTargets}).Delete(&systemsettings.Setting{}).Error; err != nil {
			t.Fatal(err)
		}
		targets := `{"toutiao":{"tenant_id":1,"account_id":2,"article_id":3,"declare_ai":false}}`
		if err := tx.Create(&systemsettings.Setting{Category: settingsCategory, SettingKey: keySafeProbeTargets,
			SettingValue: targets}).Error; err != nil {
			t.Fatal(err)
		}
		bootAt := time.Now().UTC()
		settingsSvc := systemsettings.NewService(tx)
		svc := &Service{db: tx, settings: settingsSvc, safeProbeBootAt: bootAt, safeProbeFailures: map[string]safeProbeOutcome{}}
		if maintenance, err := svc.platformProbeMaintenance(publish.Record{PlatformCode: code}); err != nil || !maintenance {
			t.Fatalf("configured platform with missing boot outcome was admitted: maintenance=%v err=%v", maintenance, err)
		}
		oldPassed, _ := json.Marshal(map[string]safeProbeOutcome{code: {
			Status: "passed", TenantID: 1, AccountID: 2, ArticleID: 3, SnapshotDigest: testSnapshotDigest,
			CheckedAt: bootAt.Add(-time.Minute),
		}})
		if err := tx.Create(&systemsettings.Setting{Category: settingsCategory, SettingKey: keySafeProbeState,
			SettingValue: string(oldPassed)}).Error; err != nil {
			t.Fatal(err)
		}
		if maintenance, err := svc.platformProbeMaintenance(publish.Record{PlatformCode: code}); err != nil || !maintenance {
			t.Fatalf("configured platform reused pre-boot success: maintenance=%v err=%v", maintenance, err)
		}
		if err := tx.Model(&systemsettings.Setting{}).Where("category = ? AND setting_key = ?", settingsCategory, keySafeProbeTargets).
			Update("setting_value", "{}").Error; err != nil {
			t.Fatal(err)
		}
		settingsSvc.Invalidate()
		if maintenance, err := svc.platformProbeMaintenance(publish.Record{PlatformCode: code}); err != nil || maintenance {
			t.Fatalf("unconfigured platform was locked without a boot outcome: maintenance=%v err=%v", maintenance, err)
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("transaction = %v", err)
	}
}

func TestProbeMaintenanceRequiresExactCurrentSnapshotAndStrictConfigMySQL(t *testing.T) {
	db := openPlatformCircuitTestDB(t)
	errRollback := errors.New("rollback exact maintenance test")
	err := db.Transaction(func(tx *gorm.DB) error {
		code := "toutiao"
		if err := tx.Where("category = ? AND setting_key IN ?", settingsCategory,
			[]string{keySafeProbeState, keySafeProbeTargets, keyFailureCircuitState}).Delete(&systemsettings.Setting{}).Error; err != nil {
			t.Fatal(err)
		}
		svc, target, art := exactSafeProbeFixture(t, tx, code)
		if err := svc.recordSafeProbeOutcome(code, target, "passed", ""); err != nil {
			t.Fatalf("persist exact current probe: %v", err)
		}
		check := func(name string, wantMaintenance, wantErr bool) {
			t.Helper()
			maintenance, err := svc.platformProbeMaintenance(publish.Record{PlatformCode: code})
			if maintenance != wantMaintenance || (err != nil) != wantErr {
				t.Fatalf("%s: maintenance=%v err=%v", name, maintenance, err)
			}
		}
		check("exact current snapshot", false, false)

		if err := tx.Model(&article.Article{}).Where("id = ?", art.ID).
			Updates(map[string]any{"content": "article changed", "content_md": "article changed"}).Error; err != nil {
			t.Fatal(err)
		}
		check("article changed", true, false)
		if err := tx.Model(&article.Article{}).Where("id = ?", art.ID).
			Updates(map[string]any{"content": "stable probe content", "content_md": "stable probe content"}).Error; err != nil {
			t.Fatal(err)
		}

		if err := tx.Model(&platformaccount.Account{}).Where("id = ?", target.AccountID).
			Update("credential_version", gorm.Expr("credential_version + 1")).Error; err != nil {
			t.Fatal(err)
		}
		check("credential changed", true, false)
		if err := tx.Model(&platformaccount.Account{}).Where("id = ?", target.AccountID).
			Update("credential_version", gorm.Expr("credential_version - 1")).Error; err != nil {
			t.Fatal(err)
		}

		changedDeclaration, _ := json.Marshal(map[string]safeProbeTarget{code: {
			TenantID: target.TenantID, AccountID: target.AccountID, ArticleID: target.ArticleID, DeclareAI: true,
		}})
		if err := tx.Model(&systemsettings.Setting{}).Where("category = ? AND setting_key = ?", settingsCategory, keySafeProbeTargets).
			Update("setting_value", string(changedDeclaration)).Error; err != nil {
			t.Fatal(err)
		}
		svc.settings.Invalidate()
		check("declare ai changed", true, false)

		otherAccount := platformaccount.Account{
			TenantID: target.TenantID, PlatformCode: code, AccountName: "changed target", Status: platformaccount.StatusHealthy,
			CookiesCipher: "", ExtraConfig: json.RawMessage(`{}`), BundleSchemaVersion: 1,
		}
		if err := tx.Create(&otherAccount).Error; err != nil {
			t.Fatal(err)
		}
		changedAccount, _ := json.Marshal(map[string]safeProbeTarget{code: {
			TenantID: target.TenantID, AccountID: otherAccount.ID, ArticleID: target.ArticleID, DeclareAI: false,
		}})
		if err := tx.Model(&systemsettings.Setting{}).Where("category = ? AND setting_key = ?", settingsCategory, keySafeProbeTargets).
			Update("setting_value", string(changedAccount)).Error; err != nil {
			t.Fatal(err)
		}
		svc.settings.Invalidate()
		check("target account changed", true, false)

		if err := tx.Model(&systemsettings.Setting{}).Where("category = ? AND setting_key = ?", settingsCategory, keySafeProbeTargets).
			Update("setting_value", "{").Error; err != nil {
			t.Fatal(err)
		}
		svc.settings.Invalidate()
		check("malformed targets", true, true)

		if err := tx.Model(&systemsettings.Setting{}).Where("category = ? AND setting_key = ?", settingsCategory, keySafeProbeTargets).
			Update("setting_value", "{}").Error; err != nil {
			t.Fatal(err)
		}
		svc.settings.Invalidate()
		check("explicitly unconfigured", false, false)
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("transaction = %v", err)
	}
}

func TestLegacyCircuitMigrationPreservesHistoricalEpochAcrossAdmissionsMySQL(t *testing.T) {
	db := openPlatformCircuitTestDB(t)
	errRollback := errors.New("rollback legacy circuit migration test")
	err := db.Transaction(func(tx *gorm.DB) error {
		code := "toutiao"
		if err := tx.Where("category = ? AND setting_key IN ?", settingsCategory,
			[]string{keyFailureCircuitState, keySafeProbeState, keySafeProbeTargets}).Delete(&systemsettings.Setting{}).Error; err != nil {
			t.Fatal(err)
		}
		base := time.Now().UTC().Add(-22 * time.Minute)
		fingerprint := code + ":body_write:platform_down:body_editor"
		extra, _ := json.Marshal(recordExtra{FailureFingerprint: fingerprint, RetrySafety: retrySafetySafeBeforeSubmit})
		for i := 0; i < platformFailureThreshold; i++ {
			rec := publish.Record{TenantID: 901, ArticleID: int64(910 + i), AccountID: int64(920 + i), PlatformCode: code,
				Status: publish.StatusFailed, ExecutionChannel: publish.ExecutionOnline, Extra: extra,
				UpdatedAt: base.Add(time.Duration(i) * time.Minute)}
			if err := tx.Create(&rec).Error; err != nil {
				t.Fatal(err)
			}
		}
		svc := &Service{db: tx, failureCircuitFailures: map[string]struct{}{}, safeProbeFailures: map[string]safeProbeOutcome{}}
		for admission := 1; admission <= 2; admission++ {
			open, err := svc.platformFailureCircuitOpen(publish.Record{PlatformCode: code, Status: publish.StatusPending})
			if err != nil || !open {
				t.Fatalf("admission %d lost active legacy cooldown: open=%v err=%v", admission, open, err)
			}
		}
		state, found, err := svc.durablePlatformCircuit(code)
		wantTriggered := base.Add(2 * time.Minute)
		if err != nil || !found ||
			state.TriggeredAt.Sub(wantTriggered).Abs() >= time.Millisecond ||
			state.ResumeAt.Sub(wantTriggered.Add(platformFailureCooldown)).Abs() >= time.Millisecond {
			t.Fatalf("legacy epoch not directly persisted: state=%+v found=%v err=%v", state, found, err)
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("transaction = %v", err)
	}
}

func TestDesktopPreSubmitFailurePersistsCircuitEventMySQL(t *testing.T) {
	db := openPlatformCircuitTestDB(t)
	errRollback := errors.New("rollback desktop circuit test")
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("category = ? AND setting_key = ?", settingsCategory, keyFailureCircuitState).
			Delete(&systemsettings.Setting{}).Error; err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		tenantID := now.UnixNano()
		rec := publish.Record{
			TenantID: tenantID, ArticleID: 31, AccountID: 41, PlatformCode: "toutiao",
			Status: publish.StatusRunning, ExecutionChannel: publish.ExecutionDesktop,
			AttemptID: "desktop-attempt", DeviceID: "desktop-device", Extra: json.RawMessage(`{"current_step":"填写正文"}`),
		}
		if err := tx.Create(&rec).Error; err != nil {
			t.Fatal(err)
		}
		lease := DesktopPublishLease{ID: "desktop-lease", RecordID: rec.ID, TenantID: tenantID, DeviceID: rec.DeviceID,
			AttemptID: rec.AttemptID, LeaseUntil: now.Add(time.Minute), LastHeartbeatAt: now}
		if err := tx.Create(&lease).Error; err != nil {
			t.Fatal(err)
		}
		svc := &Service{db: tx, failureCircuitFailures: map[string]struct{}{}}
		input := DesktopEventInput{RecordID: rec.ID, AttemptID: rec.AttemptID, LeaseID: lease.ID, DeviceID: rec.DeviceID,
			EventSequence: 1, AgentName: "PublisherAgent", Payload: json.RawMessage(`{"failureStage":"正文编辑器"}`)}
		if err := svc.FailDesktopPublish(context.Background(), tenantID, input, "platform_down", "editor unavailable"); err != nil {
			t.Fatalf("FailDesktopPublish: %v", err)
		}
		state, found, err := svc.durablePlatformCircuit("toutiao")
		if err != nil || !found || len(state.Samples) != 1 {
			t.Fatalf("desktop transition omitted durable circuit event: state=%+v found=%v err=%v", state, found, err)
		}

		prepareRec := publish.Record{
			TenantID: tenantID, ArticleID: 32, AccountID: 42, PlatformCode: "toutiao",
			Status: publish.StatusRunning, ExecutionChannel: publish.ExecutionDesktop,
			AttemptID: "prepare-attempt", DeviceID: "prepare-device", Extra: json.RawMessage(`{"current_step":"任务准备"}`),
		}
		if err := tx.Create(&prepareRec).Error; err != nil {
			t.Fatal(err)
		}
		prepareLease := DesktopPublishLease{ID: "prepare-lease", RecordID: prepareRec.ID, TenantID: tenantID, DeviceID: prepareRec.DeviceID,
			AttemptID: prepareRec.AttemptID, LeaseUntil: now.Add(time.Minute), LastHeartbeatAt: now}
		if err := tx.Create(&prepareLease).Error; err != nil {
			t.Fatal(err)
		}
		if err := svc.failDesktopBeforeSubmit(context.Background(), prepareRec.ID, prepareRec.AttemptID, prepareLease.ID,
			"task_prepare_failed", "snapshot unavailable"); err != nil {
			t.Fatalf("failDesktopBeforeSubmit: %v", err)
		}
		state, _, err = svc.durablePlatformCircuit("toutiao")
		if err != nil || len(state.Samples) != 2 {
			t.Fatalf("desktop preparation transition omitted durable event: state=%+v err=%v", state, err)
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("transaction = %v", err)
	}
}

func TestCircuitPersistenceFailureSetsFailClosedOverrideMySQL(t *testing.T) {
	db := openPlatformCircuitTestDB(t)
	errRollback := errors.New("rollback circuit override test")
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("category = ? AND setting_key = ?", settingsCategory, keyFailureCircuitState).
			Delete(&systemsettings.Setting{}).Error; err != nil {
			t.Fatal(err)
		}
		if err := tx.Create(&systemsettings.Setting{Category: settingsCategory, SettingKey: keyFailureCircuitState,
			SettingValue: "{"}).Error; err != nil {
			t.Fatal(err)
		}
		tenantID := time.Now().UnixNano()
		makeRunning := func(articleID int64) *publish.Record {
			extra, _ := json.Marshal(recordExtra{CurrentStep: "填写正文"})
			rec := &publish.Record{TenantID: tenantID, ArticleID: articleID, AccountID: 77, PlatformCode: "toutiao",
				Status: publish.StatusRunning, ExecutionChannel: publish.ExecutionOnline, Extra: extra}
			if err := tx.Create(rec).Error; err != nil {
				t.Fatal(err)
			}
			return rec
		}
		svc := &Service{db: tx, failureCircuitFailures: map[string]struct{}{}}
		first := makeRunning(51)
		if svc.failRecord(first.ID, platform.ErrPlatformDown) {
			t.Fatal("record transition must roll back when durable event cannot be written")
		}
		if !svc.platformCircuitFailureOverride("toutiao") {
			t.Fatal("durable write failure did not set process-local fail-closed override")
		}
		if open, err := svc.platformFailureCircuitOpen(publish.Record{ID: first.ID, PlatformCode: "toutiao", Status: publish.StatusPending}); err != nil || !open {
			t.Fatalf("override did not stop admission: open=%v err=%v", open, err)
		}
		if err := tx.Model(&systemsettings.Setting{}).
			Where("category = ? AND setting_key = ?", settingsCategory, keyFailureCircuitState).
			Update("setting_value", "{}").Error; err != nil {
			t.Fatal(err)
		}
		second := makeRunning(52)
		if !svc.failRecord(second.ID, platform.ErrPlatformDown) {
			t.Fatal("successful durable write did not commit record failure")
		}
		if !svc.platformCircuitFailureOverride("toutiao") {
			t.Fatal("ordinary durable failure event must not clear fail-closed override")
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("transaction = %v", err)
	}
}

func openPlatformCircuitTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN to run durable circuit integration test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&systemsettings.Setting{}, &publish.Record{}, &DesktopPublishLease{}, &DesktopPublishEvent{},
		&DesktopDryRun{}, &ManualRecordEvent{}, &acceptancePublishAttempt{}, &platformaccount.Account{}, &article.Article{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func exactSafeProbeFixture(t *testing.T, tx *gorm.DB, code string) (*Service, safeProbeTarget, *article.Article) {
	t.Helper()
	tenantID := time.Now().UnixNano()
	if err := tx.Table("organizations").Create(map[string]any{"id": tenantID, "name": fmt.Sprintf("fc-%d", tenantID),
		"display_name": "测试企业", "description": "", "org_type": "enterprise", "parent_agent_id": 0, "status": 1}).Error; err != nil {
		t.Fatal(err)
	}
	account := &platformaccount.Account{
		TenantID: tenantID, PlatformCode: code, AccountName: "circuit probe", Status: platformaccount.StatusHealthy,
		CookiesCipher: "", ExtraConfig: json.RawMessage(`{}`), BundleSchemaVersion: 1,
	}
	if err := tx.Create(account).Error; err != nil {
		t.Fatal(err)
	}
	art := &article.Article{
		TenantID: tenantID, SeqNo: 1, Title: "safe probe article", Content: "stable probe content",
		ContentMD: "stable probe content", Status: article.StatusApproved, Keywords: json.RawMessage(`[]`),
	}
	if err := tx.Create(art).Error; err != nil {
		t.Fatal(err)
	}
	targetJSON, _ := json.Marshal(map[string]safeProbeTarget{code: {
		TenantID: tenantID, AccountID: account.ID, ArticleID: art.ID, DeclareAI: false,
	}})
	if err := tx.Where("category = ? AND setting_key = ?", settingsCategory, keySafeProbeTargets).
		Delete(&systemsettings.Setting{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Create(&systemsettings.Setting{Category: settingsCategory, SettingKey: keySafeProbeTargets,
		SettingValue: string(targetJSON)}).Error; err != nil {
		t.Fatal(err)
	}
	settingsSvc := systemsettings.NewService(tx)
	svc := &Service{
		db: tx, accounts: platformaccount.NewService(tx, nil), articles: article.NewService(tx), settings: settingsSvc,
		safeProbeBootAt: time.Now().UTC().Add(-time.Minute), safeProbeFailures: map[string]safeProbeOutcome{},
		failureCircuitFailures: map[string]struct{}{},
	}
	target := safeProbeTarget{TenantID: tenantID, AccountID: account.ID, ArticleID: art.ID}
	current, err := svc.currentSafeProbeTarget(code, target)
	if err != nil {
		t.Fatal(err)
	}
	return svc, current, art
}

func TestDurablePlatformCircuitSurvivesRetryAndDeleteMySQL(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN to run durable circuit integration test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&systemsettings.Setting{}, &publish.Record{}, &acceptancePublishAttempt{}); err != nil {
		t.Fatal(err)
	}
	errRollback := errors.New("rollback durable circuit test")
	err = db.Transaction(func(tx *gorm.DB) error {
		code := "toutiao"
		tenantID := time.Now().UnixNano()
		base := time.Now().UTC().Add(-time.Minute)
		for i := 0; i < platformFailureThreshold; i++ {
			if err := recordPlatformFailureEventTx(
				tx, code, code+":body_write:platform_down:editor", base.Add(time.Duration(i)*time.Second),
			); err != nil {
				t.Fatal(err)
			}
		}
		svc := &Service{db: tx}
		state, found, err := svc.durablePlatformCircuit(code)
		if err != nil || !found || !state.active(time.Now()) {
			t.Fatalf("durable circuit missing before mutable row operations: %+v found=%v err=%v", state, found, err)
		}

		extra, _ := json.Marshal(recordExtra{
			FailureFingerprint: code + ":body_write:platform_down:editor",
			RetrySafety:        retrySafetySafeBeforeSubmit,
		})
		makeFailed := func(articleID int64) *publish.Record {
			rec := &publish.Record{
				TenantID: tenantID, ArticleID: articleID, AccountID: 777, PlatformCode: code,
				Status: publish.StatusFailed, ExecutionChannel: publish.ExecutionOnline,
				ErrorCode: "platform_down", Extra: extra,
			}
			if err := tx.Create(rec).Error; err != nil {
				t.Fatal(err)
			}
			return rec
		}
		retryRec := makeFailed(1)
		deleteRec := makeFailed(2)
		bulkDeleteRec := makeFailed(3)
		// Exercise the public mutations that previously erased the only circuit
		// evidence: retry, individual deletion, and bulk failed deletion.
		if err := svc.RetryRecord(tenantID, retryRec.ID); err != nil {
			t.Fatalf("RetryRecord: %v", err)
		}
		if err := svc.DeleteRecord(tenantID, deleteRec.ID); err != nil {
			t.Fatalf("DeleteRecord: %v", err)
		}
		if deleted, err := svc.DeleteAllFailed(tenantID, code); err != nil || deleted != 1 {
			t.Fatalf("DeleteAllFailed: deleted=%d err=%v", deleted, err)
		}
		var remaining int64
		if err := tx.Model(&publish.Record{}).Where("id = ?", bulkDeleteRec.ID).Count(&remaining).Error; err != nil || remaining != 0 {
			t.Fatalf("bulk failed row still exists: count=%d err=%v", remaining, err)
		}
		state, found, err = svc.durablePlatformCircuit(code)
		if err != nil || !found || !state.active(time.Now()) {
			t.Fatalf("retry/delete cleared durable circuit: %+v found=%v err=%v", state, found, err)
		}
		open, err := svc.platformFailureCircuitOpen(publish.Record{PlatformCode: code})
		if err != nil || !open {
			t.Fatalf("retry/delete prematurely reopened platform: open=%v err=%v", open, err)
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("transaction = %v", err)
	}
}

func TestCircuitTriggeredAtDoesNotCombineFailuresOutsideWindow(t *testing.T) {
	base := time.Date(2026, 10, 11, 10, 0, 0, 0, time.UTC)
	got := circuitTriggeredAt([]platformFailureSample{
		{Fingerprint: "sohu:title:platform_down", At: base},
		{Fingerprint: "sohu:title:platform_down", At: base.Add(11 * time.Minute)},
		{Fingerprint: "sohu:title:platform_down", At: base.Add(12 * time.Minute)},
	})
	if !got.IsZero() {
		t.Fatalf("out-of-window failures opened circuit at %v", got)
	}
}

func TestCircuitClearedOnlyByNewSuccessfulSafeProbeForExactTarget(t *testing.T) {
	triggered := time.Date(2026, 10, 11, 10, 0, 0, 0, time.UTC)
	now := triggered.Add(time.Minute)
	target := safeProbeTarget{TenantID: 1, AccountID: 2, ArticleID: 3, SnapshotDigest: testSnapshotDigest}
	passed := safeProbeOutcome{
		Status: "passed", TenantID: 1, AccountID: 2, ArticleID: 3, SnapshotDigest: testSnapshotDigest,
		CheckedAt: triggered.Add(time.Second),
	}
	if !circuitClearedBySafeProbe(triggered, now, target, passed, true, true) {
		t.Fatal("熔断后、精确目标的持久化成功安全探针应提前解除熔断")
	}

	for _, tc := range []struct {
		name       string
		triggered  time.Time
		now        time.Time
		target     safeProbeTarget
		outcome    safeProbeOutcome
		found      bool
		configured bool
	}{
		{name: "no trigger", now: now, target: target, outcome: passed, found: true, configured: true},
		{name: "unconfigured", triggered: triggered, now: now, target: target, outcome: passed, found: true},
		{name: "missing durable state", triggered: triggered, now: now, target: target, outcome: passed, configured: true},
		{name: "failed state", triggered: triggered, now: now, target: target, outcome: safeProbeOutcome{Status: "failed", TenantID: 1, AccountID: 2, ArticleID: 3, CheckedAt: triggered.Add(time.Second)}, found: true, configured: true},
		{name: "pre-trigger success", triggered: triggered, now: now, target: target, outcome: safeProbeOutcome{Status: "passed", TenantID: 1, AccountID: 2, ArticleID: 3, CheckedAt: triggered.Add(-time.Second)}, found: true, configured: true},
		{name: "future success", triggered: triggered, now: now, target: target, outcome: safeProbeOutcome{Status: "passed", TenantID: 1, AccountID: 2, ArticleID: 3, CheckedAt: now.Add(time.Second)}, found: true, configured: true},
		{name: "different tenant", triggered: triggered, now: now, target: safeProbeTarget{TenantID: 9, AccountID: 2, ArticleID: 3}, outcome: passed, found: true, configured: true},
		{name: "different account", triggered: triggered, now: now, target: safeProbeTarget{TenantID: 1, AccountID: 9, ArticleID: 3}, outcome: passed, found: true, configured: true},
		{name: "different article", triggered: triggered, now: now, target: safeProbeTarget{TenantID: 1, AccountID: 2, ArticleID: 9}, outcome: passed, found: true, configured: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if circuitClearedBySafeProbe(tc.triggered, tc.now, tc.target, tc.outcome, tc.found, tc.configured) {
				t.Fatal("不安全或不匹配的探针状态不能解除熔断")
			}
		})
	}
}

func TestPlatformFailureSampleIncludesDiagnosedOnlineAndDesktopFailures(t *testing.T) {
	at := time.Date(2026, 10, 11, 10, 0, 0, 0, time.UTC)
	diagnosed, err := json.Marshal(recordExtra{
		FailureFingerprint: "toutiao:body_write:platform_down",
		RetrySafety:        retrySafetySafeBeforeSubmit,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, channel := range []string{publish.ExecutionOnline, publish.ExecutionDesktop} {
		sample, ok := platformFailureSampleFromRecord(channel, diagnosed, at)
		if !ok || sample.Fingerprint != "toutiao:body_write:platform_down" || !sample.At.Equal(at) {
			t.Fatalf("channel %q diagnostic was not sampled: %#v, %v", channel, sample, ok)
		}
	}
	if _, ok := platformFailureSampleFromRecord("unknown", diagnosed, at); ok {
		t.Fatal("unknown execution channel must not affect the circuit")
	}
	unsafe, err := json.Marshal(recordExtra{
		FailureFingerprint: "toutiao:result_verification:unknown",
		RetrySafety:        retrySafetyOutcomeUnknown,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := platformFailureSampleFromRecord(publish.ExecutionDesktop, unsafe, at); ok {
		t.Fatal("desktop outcome_unknown must not affect the pre-submit circuit")
	}
}

func TestHealthCheckStoredNoteDistinguishesPublishSuccess(t *testing.T) {
	if got := healthCheckStoredNote("healthy", "账号正常"); got != "健康检查通过：账号正常" {
		t.Fatalf("healthy note = %q", got)
	}
	if got := healthCheckStoredNote("expired", "登录失效"); got != "登录失效" {
		t.Fatalf("expired note = %q", got)
	}
}
