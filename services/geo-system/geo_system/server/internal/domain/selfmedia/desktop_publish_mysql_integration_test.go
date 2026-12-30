package selfmedia

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	desktoplogin "github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	appcrypto "github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

func TestDesktopPublishStateMachineMySQL(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN to run desktop publish state-machine integration test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("connect test MySQL: %v", err)
	}
	models := []any{
		&DesktopPublishEvent{}, &DesktopPublishLease{}, &DesktopDryRun{}, &DesktopAcceptanceEvent{}, &acceptancePublishAttempt{},
		&DesktopAutoApprovalState{}, &DesktopAutoApprovalEvent{},
		&ManualRecordEvent{},
		&LoginSession{}, &desktoplogin.LoginSession{},
		&publish.Record{}, &platformaccount.Account{}, &article.Article{}, &systemsettings.Setting{}, &tenant.Organization{},
	}
	for _, model := range models {
		_ = db.Migrator().DropTable(model)
	}
	if err := db.Exec("DROP TABLE IF EXISTS tenant_seq_counters").Error; err != nil {
		t.Fatalf("drop stale sequence table: %v", err)
	}
	if err := db.AutoMigrate(
		&tenant.Organization{}, &article.Article{}, &platformaccount.Account{}, &publish.Record{},
		&DesktopPublishLease{}, &DesktopPublishEvent{}, &DesktopDryRun{}, &DesktopAcceptanceEvent{}, &acceptancePublishAttempt{},
		&DesktopAutoApprovalState{}, &DesktopAutoApprovalEvent{},
		&ManualRecordEvent{}, &systemsettings.Setting{},
		&LoginSession{}, &desktoplogin.LoginSession{},
	); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	if err := db.Exec(`CREATE TABLE tenant_seq_counters
		(tenant_id BIGINT NOT NULL, entity VARCHAR(64) NOT NULL, seq BIGINT NOT NULL DEFAULT 0,
		 PRIMARY KEY (tenant_id, entity))`).Error; err != nil {
		t.Fatalf("create sequence table: %v", err)
	}
	defer db.Exec("DROP TABLE IF EXISTS tenant_seq_counters") //nolint:errcheck

	cipher, err := appcrypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	accounts := platformaccount.NewService(db, cipher)
	articles := article.NewService(db)
	settings := systemsettings.NewService(db)
	if err := db.Create(&tenant.Organization{ID: 42, Name: "desktop tenant", SelfmediaEnabled: 1, CertStatus: tenant.CertStatusVerified}).Error; err != nil {
		t.Fatal(err)
	}
	if err := settings.RegisterDefaults(Settings()); err != nil {
		t.Fatal(err)
	}
	svc := NewService(db, nil, accounts, articles, tenant.NewService(db), settings, nil, "", "", zap.NewNop())
	defer svc.Shutdown()
	if _, err := svc.SetDesktopAcceptance("toutiao", DesktopAcceptanceAccepted, "0.2.17",
		"https://reports.example.test/desktop/toutiao/0.2.17/report.json", strings.Repeat("a", 64),
		"isolated state-machine test", 7); err != nil {
		t.Fatalf("approve isolated desktop platform: %v", err)
	}

	account, err := accounts.Save(platformaccount.SaveInput{
		TenantID: 42, PlatformCode: "toutiao", AccountName: "desktop account",
		CookieJSON: `[{
			"name":"sessionid","value":"desktop-session","domain":".toutiao.com","path":"/",
			"secure":true,"httpOnly":true
		}]`,
		CookieDefaultDomain: "https://mp.toutiao.com", CreatedBy: 7,
	})
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	// Most of this state-machine test deliberately creates many terminal rows;
	// keep quota behavior isolated to the explicit claim-time gate section.
	if err := accounts.SetDailyPublishLimit(42, account.ID, 0); err != nil {
		t.Fatalf("disable primary account daily limit for state-machine test: %v", err)
	}
	leaseCtx, finishGuard, err := svc.acquireAccountBrowserLeaseControlled(
		context.Background(), 42, account.ID, "transport ambiguity regression",
	)
	if err != nil || leaseCtx == nil {
		t.Fatalf("acquire controlled account lease: ctx=%v err=%v", leaseCtx, err)
	}
	finishGuard(true)
	var preservedGuard LoginSession
	if err := db.Where("target_account_id = ? AND status = ? AND worker_id LIKE ?",
		account.ID, LoginStatusWaiting, "account-operation:%").First(&preservedGuard).Error; err != nil {
		t.Fatalf("ambiguous transport did not preserve account guard: %v", err)
	}
	if preservedGuard.ExpiresAt != nil || !strings.Contains(preservedGuard.Note, "响应中断") {
		t.Fatalf("preserved account guard is not non-expiring: %+v", preservedGuard)
	}
	// Test-only cleanup after proving the production fail-closed state.
	if err := db.Delete(&LoginSession{}, preservedGuard.ID).Error; err != nil {
		t.Fatal(err)
	}
	createArticle := func(title string) *article.Article {
		t.Helper()
		content := strings.Repeat("正文内容", 15)
		item := &article.Article{TenantID: 42, Title: title, Content: content, ContentMD: content, Status: article.StatusApproved}
		if err := db.Create(item).Error; err != nil {
			t.Fatalf("create article: %v", err)
		}
		return item
	}
	seedDesktopEvidence := func(targetAccountID int64, art *article.Article) {
		t.Helper()
		_, digest, err := svc.desktopDryRunTask(context.Background(), 42, targetAccountID, art.ID, "toutiao", false)
		if err != nil {
			t.Fatalf("build desktop dry-run fixture: %v", err)
		}
		var count int64
		if err := db.Model(&DesktopDryRun{}).Where("tenant_id = ? AND account_id = ? AND article_id = ? AND snapshot_digest = ? AND status = ?",
			42, targetAccountID, art.ID, digest, desktopDryRunPassed).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count > 0 {
			return
		}
		id, err := desktopUUID()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		if err := db.Create(&DesktopDryRun{
			ID: id, TenantID: 42, AccountID: targetAccountID, ArticleID: art.ID, DeviceID: "test-fixture",
			PlatformCode: "toutiao", ClientVersion: "0.2.17", SnapshotDigest: digest,
			Status: desktopDryRunPassed, PlatformPostID: "dry-run", OpenedEditor: true,
			ExpiresAt: now.Add(desktopDryRunExecutionTTL), CompletedAt: &now, CreatedAt: now,
		}).Error; err != nil {
			t.Fatalf("seed desktop dry-run fixture: %v", err)
		}
	}
	createPending := func(art *article.Article, channel string) *publish.Record {
		t.Helper()
		if channel == publish.ExecutionDesktop {
			seedDesktopEvidence(account.ID, art)
		}
		rec := &publish.Record{TenantID: 42, ArticleID: art.ID, PlatformCode: "toutiao", AccountID: account.ID,
			Mode: publish.ModeManual, Status: publish.StatusPending, ExecutionChannel: channel,
			ControlMode: "agent", ReviewStatus: publish.ReviewAutoApproved, Extra: json.RawMessage(`{}`)}
		if err := db.Create(rec).Error; err != nil {
			t.Fatalf("create publish record: %v", err)
		}
		return rec
	}

	firstArticle := createArticle("desktop state one")
	const claimedCover = "https://cdn.example.test/claimed-cover.png"
	firstContent := strings.Repeat("正文内容", 15)
	if err := db.Model(firstArticle).Updates(map[string]any{
		"cover_url": claimedCover, "content": firstContent, "content_md": firstContent,
	}).Error; err != nil {
		t.Fatalf("set claimed article inputs: %v", err)
	}
	dryRun, err := svc.PrepareDesktopDryRun(context.Background(), DesktopDryRunPrepareInput{
		TenantID: 42, DeviceID: "device-a", ClientVersion: "0.2.17",
		AccountID: account.ID, ArticleID: firstArticle.ID,
	})
	if err != nil {
		t.Fatalf("prepare exact desktop dry-run before creating the publish record: %v", err)
	}
	if _, err := svc.CompleteDesktopDryRun(context.Background(), 42, "device-a", dryRun.RunID,
		DesktopDryRunCompleteInput{Status: desktopDryRunPassed, PlatformPostID: "dry-run", OpenedEditor: true}); err != nil {
		t.Fatalf("complete exact desktop dry-run: %v", err)
	}
	online := createPending(firstArticle, publish.ExecutionOnline)
	desktop := createPending(firstArticle, publish.ExecutionDesktop)
	// Desktop uses its own default-closed rollout gate. Explicitly open this
	// isolated test platform after a completed canary observation and a fresh
	// exact dry-run result.
	rolloutNow := time.Now().UTC()
	rolloutConfig, _ := json.Marshal(map[string]rolloutPlatformConfig{
		"toutiao": {
			Phase: rolloutPhaseOpen, CanaryAccountID: account.ID, CanaryRecordID: desktop.ID,
			ApprovedAt: rolloutNow.Add(-30 * time.Minute),
		},
	})
	onlineRolloutConfig, _ := json.Marshal(map[string]rolloutPlatformConfig{
		"toutiao": {Phase: rolloutPhaseManualOpen, ApprovedAt: rolloutNow.Add(-30 * time.Minute)},
	})
	rolloutState, _ := json.Marshal(map[string]rolloutPlatformState{
		"toutiao": {
			Status: rolloutStateObserving, CanaryAccountID: account.ID, CanaryRecordID: desktop.ID,
			ObservationStartedAt: rolloutNow.Add(-25 * time.Hour), UpdatedAt: rolloutNow.Add(-25 * time.Hour),
		},
	})
	probeTarget := safeProbeTarget{TenantID: 42, AccountID: account.ID, ArticleID: firstArticle.ID, DeclareAI: false}
	probeEvidence, err := svc.currentSafeProbeTarget("toutiao", probeTarget)
	if err != nil {
		t.Fatalf("compute safe-probe snapshot: %v", err)
	}
	probeTargets, _ := json.Marshal(map[string]safeProbeTarget{"toutiao": probeTarget})
	probeState, _ := json.Marshal(map[string]safeProbeOutcome{
		"toutiao": {
			Status: "passed", TenantID: 42, AccountID: account.ID, ArticleID: firstArticle.ID,
			DeclareAI: false, SnapshotDigest: probeEvidence.SnapshotDigest, CheckedAt: rolloutNow,
		},
	})
	for key, value := range map[string]string{
		keyRolloutGateConfig: string(onlineRolloutConfig), keyRolloutGateState: string(rolloutState),
		keyDesktopRolloutGateConfig: string(rolloutConfig), keyDesktopRolloutGateState: string(rolloutState),
		keySafeProbeTargets: string(probeTargets), keySafeProbeState: string(probeState),
	} {
		if err := db.Model(&systemsettings.Setting{}).
			Where("category = ? AND setting_key = ?", settingsCategory, key).
			Updates(map[string]any{"setting_value": value, "updated_at": rolloutNow}).Error; err != nil {
			t.Fatal(err)
		}
	}
	settings.Invalidate()
	manualExpiredAt := time.Now().Add(-time.Minute)
	expiredManualGuard := &LoginSession{
		TenantID: 42, PlatformCode: "toutiao", AccountID: account.ID, TargetAccountID: account.ID,
		Status: LoginStatusWaiting, Phase: LoginPhaseManualBrowse,
		WorkerID: "desktop-claim-manual-worker-still-draining", ExpiresAt: &manualExpiredAt,
	}
	if err := db.Create(expiredManualGuard).Error; err != nil {
		t.Fatalf("create expired manual worker guard: %v", err)
	}
	blockedTask, err := svc.ClaimDesktopPublishTask(context.Background(), 42, "device-blocked-by-manual", "0.2.17")
	if err != nil {
		t.Fatalf("desktop claim while expired manual worker drains: %v", err)
	}
	if blockedTask != nil {
		t.Fatalf("desktop claim bypassed expired manual worker guard: %+v", blockedTask)
	}
	var retainedExpiredManual LoginSession
	if err := db.First(&retainedExpiredManual, expiredManualGuard.ID).Error; err != nil || retainedExpiredManual.Status != LoginStatusWaiting {
		t.Fatalf("desktop claim released expired manual guard: %+v err=%v", retainedExpiredManual, err)
	}
	// Test-only cleanup stands in for the coordinated cancel+drain reconciler so
	// the remainder of this state-machine test can claim the prepared task.
	if err := db.Delete(&LoginSession{}, expiredManualGuard.ID).Error; err != nil {
		t.Fatal(err)
	}
	task, err := svc.ClaimDesktopPublishTask(context.Background(), 42, "device-a", "0.2.26")
	if err != nil {
		t.Fatalf("claim desktop task: %v", err)
	}
	if task == nil || task.RecordID != desktop.ID || task.RecordID == online.ID {
		t.Fatalf("desktop claimant selected wrong channel: task=%+v online=%d desktop=%d", task, online.ID, desktop.ID)
	}
	if len(task.CheckpointChallenge) != sha256.Size*2 {
		t.Fatalf("claim did not return a checkpoint challenge: %q", task.CheckpointChallenge)
	}
	if len(task.Assets) != 1 || task.Assets[0].SourceRef != claimedCover {
		t.Fatalf("claim did not return the article asset snapshot: %+v", task.Assets)
	}
	var leaseBeforeHeartbeat DesktopPublishLease
	if err := db.First(&leaseBeforeHeartbeat, "id = ?", task.LeaseID).Error; err != nil {
		t.Fatalf("read lease before executor heartbeat: %v", err)
	}
	control, err := svc.DesktopExecutorHeartbeat(context.Background(), 42, "device-a", "heartbeat-revision")
	if err != nil {
		t.Fatalf("executor heartbeat: %v", err)
	}
	if control.Status != publish.StatusRunning {
		t.Fatalf("executor heartbeat status=%q, want running", control.Status)
	}
	var leaseAfterHeartbeat DesktopPublishLease
	if err := db.First(&leaseAfterHeartbeat, "id = ?", task.LeaseID).Error; err != nil {
		t.Fatalf("read lease after executor heartbeat: %v", err)
	}
	if !leaseAfterHeartbeat.LeaseUntil.Equal(leaseBeforeHeartbeat.LeaseUntil) ||
		!leaseAfterHeartbeat.LastHeartbeatAt.Equal(leaseBeforeHeartbeat.LastHeartbeatAt) {
		t.Fatalf("executor heartbeat renewed task lease without attempt proof: before=%+v after=%+v", leaseBeforeHeartbeat, leaseAfterHeartbeat)
	}
	if err := db.Model(firstArticle).Update("cover_url", "https://cdn.example.test/edited-after-claim.png").Error; err != nil {
		t.Fatalf("edit article after claim: %v", err)
	}
	var claimedRecord publish.Record
	if err := db.Select("extra").First(&claimedRecord, desktop.ID).Error; err != nil {
		t.Fatalf("read claimed task snapshot: %v", err)
	}
	if ref, ok := desktopAssetRef(claimedRecord.Extra, task.AttemptID, "cover"); !ok || ref != claimedCover {
		t.Fatalf("asset download was not bound to claimed snapshot: ref=%q ok=%v", ref, ok)
	}
	var claimedExtra recordExtra
	if err := json.Unmarshal(claimedRecord.Extra, &claimedExtra); err != nil {
		t.Fatal(err)
	}
	if claimedExtra.SubmittedTitle != "" || claimedExtra.CheckpointSnapshotDigest != "" {
		t.Fatalf("claim-time article was incorrectly frozen as final submitted evidence: %+v", claimedExtra)
	}

	event := func(sequence uint64, eventType, mode, device string) DesktopEventInput {
		return DesktopEventInput{RecordID: task.RecordID, AttemptID: task.AttemptID, LeaseID: task.LeaseID,
			DeviceID: device, EventSequence: sequence, AgentName: "PreflightAgent", EventType: eventType,
			ControlMode: mode, CurrentStep: eventType, Progress: uint8(sequence * 10), OccurredAt: time.Now()}
	}
	first := event(1, "human_activity", "human_active", "device-a")
	if err := svc.AppendDesktopPublishEvent(context.Background(), 42, first); err != nil {
		t.Fatalf("append first event: %v", err)
	}
	if err := svc.AppendDesktopPublishEvent(context.Background(), 42, first); err != nil {
		t.Fatalf("identical replay must be idempotent: %v", err)
	}
	wrongDeviceReplay := first
	wrongDeviceReplay.DeviceID = "device-b"
	if err := svc.AppendDesktopPublishEvent(context.Background(), 42, wrongDeviceReplay); !errors.Is(err, ErrDesktopLeaseConflict) {
		t.Fatalf("cross-device replay err=%v, want lease conflict", err)
	}
	if _, err := svc.CheckpointDesktopFinalSubmit(context.Background(), 42, first); !errors.Is(err, ErrDesktopEventGap) {
		t.Fatalf("same sequence with different type err=%v, want event gap", err)
	}
	if err := svc.AppendDesktopPublishEvent(context.Background(), 42,
		event(3, "agent_step", "agent", "device-a")); !errors.Is(err, ErrDesktopEventGap) {
		t.Fatalf("out-of-order event err=%v, want event gap", err)
	}
	if err := svc.AppendDesktopPublishEvent(context.Background(), 42,
		event(2, "agent_step", "agent", "device-b")); !errors.Is(err, ErrDesktopLeaseConflict) {
		t.Fatalf("wrong device event err=%v, want lease conflict", err)
	}
	checkpoint := event(2, "checkpoint_request", "final_submitting", "device-a")
	checkpoint.Payload = json.RawMessage(`{"articleId":999999,"contentFingerprint":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}`)
	if _, err := svc.CheckpointDesktopFinalSubmit(context.Background(), 42, checkpoint); !errors.Is(err, ErrDesktopUnsafeCheckpoint) {
		t.Fatalf("wrong-article checkpoint err=%v, want unsafe checkpoint", err)
	}
	checkpoint.Payload = json.RawMessage(fmt.Sprintf(`{"articleId":%d,"contentFingerprint":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","submittedTitle":"人工最终标题","taskChallenge":%q,"humanModified":true,"submitInitiator":"human"}`, firstArticle.ID, task.CheckpointChallenge))
	// Revoking the exact record grant while the desktop editor is open must
	// prevent the final checkpoint, even though claim already succeeded.
	disabledConfig, _ := json.Marshal(map[string]rolloutPlatformConfig{
		"toutiao": {Phase: rolloutPhaseDisabled},
	})
	if err := db.Model(&systemsettings.Setting{}).
		Where("category = ? AND setting_key = ?", settingsCategory, keyDesktopRolloutGateConfig).
		Update("setting_value", string(disabledConfig)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CheckpointDesktopFinalSubmit(context.Background(), 42, checkpoint); !errors.Is(err, ErrDesktopUnsafeCheckpoint) {
		t.Fatalf("revoked rollout grant checkpoint err=%v, want unsafe checkpoint", err)
	}
	var beforeRelease publish.Record
	if err := db.Select("final_submit_started_at").First(&beforeRelease, desktop.ID).Error; err != nil || beforeRelease.FinalSubmitStartedAt != nil {
		t.Fatalf("revoked grant persisted final-submit checkpoint: record=%+v err=%v", beforeRelease, err)
	}
	if err := db.Model(&systemsettings.Setting{}).
		Where("category = ? AND setting_key = ?", settingsCategory, keyDesktopRolloutGateConfig).
		Update("setting_value", string(rolloutConfig)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CheckpointDesktopFinalSubmit(context.Background(), 42, checkpoint); !errors.Is(err, ErrDesktopUnsafeCheckpoint) {
		t.Fatalf("checkpoint without persisted manual wait err=%v, want unsafe checkpoint", err)
	}
	waiting := event(2, "manual_submit_waiting", "manual_final_waiting", "device-a")
	if err := svc.AppendDesktopPublishEvent(context.Background(), 42, waiting); err != nil {
		t.Fatalf("persist manual submit waiting event: %v", err)
	}
	checkpoint.EventSequence = 3
	for _, initiator := range []string{"agent", ""} {
		rejected := checkpoint
		rejected.Payload = json.RawMessage(fmt.Sprintf(`{"articleId":%d,"contentFingerprint":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","submittedTitle":"人工最终标题","taskChallenge":%q,"submitInitiator":%q}`,
			firstArticle.ID, task.CheckpointChallenge, initiator))
		if _, err := svc.CheckpointDesktopFinalSubmit(context.Background(), 42, rejected); !errors.Is(err, ErrDesktopUnsafeCheckpoint) {
			t.Fatalf("checkpoint initiator %q err=%v, want unsafe checkpoint", initiator, err)
		}
		var rejectedRecord publish.Record
		if err := db.Select("final_submit_started_at", "event_sequence").First(&rejectedRecord, desktop.ID).Error; err != nil ||
			rejectedRecord.FinalSubmitStartedAt != nil || rejectedRecord.EventSequence != waiting.EventSequence {
			t.Fatalf("rejected checkpoint %q changed final submit state: record=%+v err=%v", initiator, rejectedRecord, err)
		}
	}
	checkpointResult, err := svc.CheckpointDesktopFinalSubmit(context.Background(), 42, checkpoint)
	if err != nil || !checkpointResult.Armed || checkpointResult.AlreadyStarted {
		t.Fatalf("checkpoint: %v", err)
	}
	replayResult, err := svc.CheckpointDesktopFinalSubmit(context.Background(), 42, checkpoint)
	if err != nil || replayResult.Armed || !replayResult.AlreadyStarted {
		t.Fatalf("exact checkpoint replay re-armed submit: result=%+v err=%v", replayResult, err)
	}
	changedReplay := checkpoint
	changedReplay.Payload = json.RawMessage(fmt.Sprintf(`{"articleId":%d,"contentFingerprint":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","submittedTitle":"人工最终标题","taskChallenge":%q,"humanModified":false,"submitInitiator":"human"}`, firstArticle.ID, task.CheckpointChallenge))
	if _, err := svc.CheckpointDesktopFinalSubmit(context.Background(), 42, changedReplay); !errors.Is(err, ErrDesktopEventGap) {
		t.Fatalf("changed checkpoint replay err=%v, want event gap", err)
	}
	secondCheckpoint := checkpoint
	secondCheckpoint.EventSequence = 4
	if _, err := svc.CheckpointDesktopFinalSubmit(context.Background(), 42, secondCheckpoint); !errors.Is(err, ErrDesktopSubmitStarted) {
		t.Fatalf("second checkpoint err=%v, want submit already started", err)
	}
	failed := event(4, "publish_failed", "paused", "device-a")
	failed.Payload = json.RawMessage(`{"code":"timeout","message":"lost result","failureStage":"platform_execution"}`)
	if err := svc.FailDesktopPublish(context.Background(), 42, failed, "timeout", "lost result"); err != nil {
		t.Fatalf("fail after checkpoint: %v", err)
	}
	if err := svc.FailDesktopPublish(context.Background(), 42, failed, "timeout", "lost result"); err != nil {
		t.Fatalf("terminal failure replay must be idempotent: %v", err)
	}
	var unknown publish.Record
	if err := db.First(&unknown, task.RecordID).Error; err != nil {
		t.Fatal(err)
	}
	if unknown.Status != publish.StatusUnknown || unknown.FinalSubmitStartedAt == nil || unknown.ManualInterventionAt == nil || unknown.EventSequence != 4 ||
		unknown.CurrentStep != "最终提交结果未知，请人工核验" || unknown.ControlMode != "paused" {
		t.Fatalf("unexpected unknown record: %+v", unknown)
	}
	var unknownExtra recordExtra
	if err := json.Unmarshal(unknown.Extra, &unknownExtra); err != nil {
		t.Fatal(err)
	}
	if unknownExtra.SubmittedTitle != "人工最终标题" || unknownExtra.CheckpointSnapshotDigest != "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" {
		t.Fatalf("checkpoint did not freeze final editor evidence: %+v", unknownExtra)
	}
	if err := json.Unmarshal(unknown.Extra, &unknownExtra); err != nil {
		t.Fatal(err)
	}
	if unknownExtra.FailurePhase != "result_verification" || unknownExtra.RetrySafety != retrySafetyOutcomeUnknown ||
		!strings.Contains(unknownExtra.FailureFingerprint, "submit_result_unknown") {
		t.Fatalf("desktop unknown diagnostics are not fail-closed: %+v", unknownExtra)
	}
	var failureEvent DesktopPublishEvent
	if err := db.Where("record_id = ? AND event_sequence = ?", task.RecordID, 4).First(&failureEvent).Error; err != nil {
		t.Fatal(err)
	}
	var failurePayload struct {
		FailureStage string `json:"failureStage"`
	}
	if err := json.Unmarshal(failureEvent.Payload, &failurePayload); err != nil || failurePayload.FailureStage != "platform_execution" {
		t.Fatalf("failure stage was not persisted: payload=%s err=%v", failureEvent.Payload, err)
	}
	if err := svc.RetryRecord(42, unknown.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown retry err=%v, want not found", err)
	}
	if err := svc.DeleteRecord(42, unknown.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown delete err=%v, want not found", err)
	}
	if count, err := svc.countTodayForAccount(account.ID); err != nil || count != 2 {
		t.Fatalf("daily limit count=%d err=%v, want pending online + unknown desktop", count, err)
	}
	protectedArticle := createArticle("legacy pending evidence")
	protectedPending := createPending(protectedArticle, publish.ExecutionDesktop)
	protectedAt := time.Now().Add(-time.Minute)
	if err := db.Model(protectedPending).Update("final_submit_started_at", protectedAt).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.ChangeExecutionChannel(42, protectedPending.ID, publish.ExecutionOnline); !errors.Is(err, ErrExecutionChannelLocked) {
		t.Fatalf("protected pending channel switch err=%v, want locked", err)
	}
	// Restore the configured safe-probe article snapshot. Mutating the canary
	// article must invalidate its previous evidence until the exact payload is
	// restored or a new dry-run succeeds.
	if err := db.Model(firstArticle).Update("cover_url", claimedCover).Error; err != nil {
		t.Fatal(err)
	}

	secondArticle := createArticle("desktop state success")
	successPending := createPending(secondArticle, publish.ExecutionDesktop)
	successTask, err := svc.ClaimDesktopPublishTask(context.Background(), 42, "device-a", "0.2.17")
	if err != nil || successTask == nil || successTask.RecordID != successPending.ID {
		t.Fatalf("claim success task=%+v err=%v", successTask, err)
	}
	if successTask.FinalSubmitMode != DesktopFinalSubmitManual {
		t.Fatalf("legacy client received unsafe submit mode: %q", successTask.FinalSubmitMode)
	}
	successCheckpoint := DesktopEventInput{RecordID: successTask.RecordID, AttemptID: successTask.AttemptID,
		LeaseID: successTask.LeaseID, DeviceID: "device-a", EventSequence: 1, AgentName: "PublishCoordinator",
		EventType: "checkpoint_request", ControlMode: "final_submitting", CurrentStep: "checkpoint", OccurredAt: time.Now(),
		Payload: json.RawMessage(fmt.Sprintf(`{"articleId":%d,"contentFingerprint":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","submittedTitle":"成功最终标题","taskChallenge":%q}`, secondArticle.ID, successTask.CheckpointChallenge))}
	if result, err := svc.CheckpointDesktopFinalSubmit(context.Background(), 42, successCheckpoint); err != nil || !result.Armed {
		t.Fatalf("success checkpoint result=%+v err=%v", result, err)
	}
	complete := DesktopCompleteInput{RecordID: successTask.RecordID, AttemptID: successTask.AttemptID,
		LeaseID: successTask.LeaseID, DeviceID: "device-a", EventSequence: 2,
		PlatformPostID: "7698668205984793124", PublishedURL: "https://www.toutiao.com/article/7698668205984793124/",
		SubmissionReceipt: "post_submit_navigation"}
	if err := svc.CompleteDesktopPublish(context.Background(), 42, complete); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if err := svc.CompleteDesktopPublish(context.Background(), 42, complete); err != nil {
		t.Fatalf("complete replay: %v", err)
	}
	var succeeded publish.Record
	if err := db.First(&succeeded, successTask.RecordID).Error; err != nil {
		t.Fatal(err)
	}
	if succeeded.Status != publish.StatusSuccess || succeeded.PlatformPostID != "7698668205984793124" || succeeded.PublishedURL == "" {
		t.Fatalf("unexpected successful record: %+v", succeeded)
	}
	var successEvent DesktopPublishEvent
	if err := db.Where("record_id = ? AND event_type = ?", succeeded.ID, "publish_complete").Take(&successEvent).Error; err != nil {
		t.Fatalf("completion event missing: %v", err)
	}
	var completionEvidence struct {
		SubmissionReceipt string `json:"submission_receipt"`
	}
	if err := json.Unmarshal(successEvent.Payload, &completionEvidence); err != nil ||
		completionEvidence.SubmissionReceipt != "post_submit_navigation" {
		t.Fatalf("receipt missing from audited completion: %+v err=%v", successEvent, err)
	}
	var publishedArticle article.Article
	if err := db.First(&publishedArticle, secondArticle.ID).Error; err != nil || publishedArticle.Status != article.StatusPublished {
		t.Fatalf("article not marked published: %+v err=%v", publishedArticle, err)
	}

	// A release replay is idempotent only for the exact lease. After release the
	// record no longer carries the attempt/device, so the event row is the sole
	// durable identity available to distinguish the original executor from a
	// stale or forged lease tuple.
	releaseArticle := createArticle("release-replay")
	releaseRecord := publish.Record{TenantID: 42, ArticleID: releaseArticle.ID, PlatformCode: "toutiao", AccountID: account.ID,
		Mode: publish.ModeManual, Status: publish.StatusRunning, ExecutionChannel: publish.ExecutionDesktop,
		AttemptID: "attempt-release", DeviceID: "device-a", ControlMode: "agent",
		ReviewStatus: publish.ReviewAutoApproved, Extra: json.RawMessage(`{}`)}
	if err := db.Create(&releaseRecord).Error; err != nil {
		t.Fatal(err)
	}
	releaseLease := DesktopPublishLease{ID: "lease-release", RecordID: releaseRecord.ID, TenantID: 42, DeviceID: "device-a",
		AttemptID: releaseRecord.AttemptID, LeaseUntil: time.Now().Add(time.Minute), LastHeartbeatAt: time.Now(),
		CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := db.Create(&releaseLease).Error; err != nil {
		t.Fatal(err)
	}
	releaseInput := DesktopEventInput{RecordID: releaseRecord.ID, AttemptID: releaseRecord.AttemptID,
		LeaseID: releaseLease.ID, DeviceID: "device-a", EventSequence: 1,
		AgentName: "PublishCoordinator", EventType: "publish_released", ControlMode: "paused", OccurredAt: time.Now()}
	if err := svc.ReleaseDesktopPublish(context.Background(), 42, releaseInput); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := svc.ReleaseDesktopPublish(context.Background(), 42, releaseInput); err != nil {
		t.Fatalf("exact release replay should be idempotent: %v", err)
	}
	wrongLeaseReplay := releaseInput
	wrongLeaseReplay.LeaseID = "lease-other"
	if err := svc.ReleaseDesktopPublish(context.Background(), 42, wrongLeaseReplay); !errors.Is(err, ErrDesktopLeaseConflict) {
		t.Fatalf("release replay from another lease err=%v, want lease conflict", err)
	}
	if err := db.Delete(&publish.Record{}, releaseRecord.ID).Error; err != nil {
		t.Fatal(err)
	}

	createRunning := func(name string, checkpointed, cancelRequested bool) (publish.Record, DesktopPublishLease) {
		t.Helper()
		art := createArticle(name)
		rec := publish.Record{TenantID: 42, ArticleID: art.ID, PlatformCode: "toutiao", AccountID: account.ID,
			Mode: publish.ModeManual, Status: publish.StatusRunning, ExecutionChannel: publish.ExecutionDesktop,
			AttemptID: "attempt-" + name, DeviceID: "device-a", ControlMode: "agent",
			ReviewStatus: publish.ReviewAutoApproved, Extra: json.RawMessage(`{}`)}
		if checkpointed {
			started := time.Now().Add(-time.Minute)
			rec.FinalSubmitStartedAt = &started
		}
		if err := db.Create(&rec).Error; err != nil {
			t.Fatal(err)
		}
		lease := DesktopPublishLease{ID: "lease-" + name, RecordID: rec.ID, TenantID: 42, DeviceID: "device-" + name,
			AttemptID: rec.AttemptID, LeaseUntil: time.Now().Add(-time.Second), LastHeartbeatAt: time.Now().Add(-time.Minute),
			CancelRequested: cancelRequested, CreatedAt: time.Now().Add(-time.Minute), UpdatedAt: time.Now().Add(-time.Minute)}
		if err := db.Create(&lease).Error; err != nil {
			t.Fatal(err)
		}
		return rec, lease
	}
	preCrash, _ := createRunning("pre-crash", false, false)
	postCrash, _ := createRunning("post-crash", true, false)
	cancelled, _ := createRunning("cancelled", false, true)
	expiredInput := DesktopEventInput{RecordID: preCrash.ID, AttemptID: preCrash.AttemptID,
		LeaseID: "lease-pre-crash", DeviceID: "device-pre-crash", EventSequence: 1,
		AgentName: "PreflightAgent", EventType: "agent_step", ControlMode: "agent", OccurredAt: time.Now()}
	if err := svc.AppendDesktopPublishEvent(context.Background(), 42, expiredInput); !errors.Is(err, ErrDesktopLeaseConflict) {
		t.Fatalf("expired lease event err=%v, want lease conflict", err)
	}
	// tenantID=0 is the server background sweeper path. Recovery must not
	// depend on the crashed desktop device ever reconnecting.
	svc.recoverExpiredDesktopLeases(context.Background(), 0)
	var preRecovered publish.Record
	if err := db.First(&preRecovered, preCrash.ID).Error; err != nil || preRecovered.Status != publish.StatusUnknown ||
		preRecovered.ErrorCode != "desktop_lease_expired" || preRecovered.AttemptID == "" || preRecovered.ControlMode != "paused" {
		t.Fatalf("pre-submit disconnect did not fail closed: %+v err=%v", preRecovered, err)
	}
	var postRecovered publish.Record
	if err := db.First(&postRecovered, postCrash.ID).Error; err != nil || postRecovered.Status != publish.StatusUnknown ||
		postRecovered.ErrorCode != "submit_result_unknown" || postRecovered.ControlMode != "paused" {
		t.Fatalf("post-submit crash did not become unknown: %+v err=%v", postRecovered, err)
	}
	var cancelRecovered publish.Record
	if err := db.First(&cancelRecovered, cancelled.ID).Error; err != nil || cancelRecovered.Status != publish.StatusUnknown ||
		cancelRecovered.ErrorCode != "desktop_cancel_unacknowledged" || cancelRecovered.ControlMode != "paused" {
		t.Fatalf("unacknowledged cancellation did not fail closed: %+v err=%v", cancelRecovered, err)
	}
	for _, recovered := range []publish.Record{preRecovered, postRecovered, cancelRecovered} {
		if err := svc.RetryRecord(42, recovered.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expired desktop record %d retry err=%v, want not found", recovered.ID, err)
		}
		if err := svc.DeleteRecord(42, recovered.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expired desktop record %d delete err=%v, want not found", recovered.ID, err)
		}
	}
	var expiredLeaseCount int64
	if err := db.Model(&DesktopPublishLease{}).
		Where("record_id IN ?", []int64{preCrash.ID, postCrash.ID, cancelled.ID}).
		Count(&expiredLeaseCount).Error; err != nil || expiredLeaseCount != 0 {
		t.Fatalf("expired desktop leases retained after guard install: count=%d err=%v", expiredLeaseCount, err)
	}
	var disconnectGuard LoginSession
	if err := db.Where("target_account_id = ? AND status = ?", account.ID, LoginStatusWaiting).
		First(&disconnectGuard).Error; err != nil {
		t.Fatalf("read disconnect account guard: %v", err)
	}
	if disconnectGuard.ExpiresAt != nil || !strings.HasPrefix(disconnectGuard.WorkerID, desktopLeaseExpiryGuardPrefix) ||
		disconnectGuard.Phase != LoginPhaseManualSaving {
		t.Fatalf("disconnect account guard is not permanent/internal: %+v", disconnectGuard)
	}
	// A manual/login worker that owned this row before recovery must not be able
	// to release the converted permanent guard when it returns late.
	if err := svc.markManualSessionClosed(disconnectGuard.ID, 42); !errors.Is(err, ErrManualSessionBusy) {
		t.Fatalf("late manual close released desktop guard: %v", err)
	}
	svc.setManualBrowserExpired(disconnectGuard.ID)
	svc.setLoginFailed(disconnectGuard.ID, "late owner failure")
	if err := svc.CancelLoginSession(42, disconnectGuard.ID); !errors.Is(err, ErrManualSessionBusy) && !errors.Is(err, ErrNotFound) {
		t.Fatalf("generic login cancel released desktop guard: %v", err)
	}
	if err := db.First(&disconnectGuard, disconnectGuard.ID).Error; err != nil || disconnectGuard.Status != LoginStatusWaiting {
		t.Fatalf("late owner changed permanent desktop guard: status=%q err=%v", disconnectGuard.Status, err)
	}
	blockedAfterDisconnect := createPending(createArticle("blocked-after-disconnect"), publish.ExecutionDesktop)
	if claimed, err := svc.ClaimDesktopPublishTask(context.Background(), 42, "device-after-disconnect", "0.2.17"); err != nil || claimed != nil {
		t.Fatalf("disconnect-protected account was claimable: task=%+v err=%v", claimed, err)
	}
	// Test cleanup only: production intentionally has no automatic release for
	// this guard. Later state-machine cases need the fixture account again.
	if err := db.Model(&LoginSession{}).Where("id = ?", disconnectGuard.ID).
		Updates(map[string]any{"status": LoginStatusCancelled, "updated_at": time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("id IN ?", []int64{preCrash.ID, postCrash.ID, cancelled.ID, blockedAfterDisconnect.ID}).
		Delete(&publish.Record{}).Error; err != nil {
		t.Fatal(err)
	}

	// A missing record is not proof that its old desktop executor stopped. With
	// no account identity left, retain a permanent device quarantine instead of
	// deleting the only remaining durable evidence.
	orphan := DesktopPublishLease{ID: "lease-orphan", RecordID: 99999999, TenantID: 42, DeviceID: "device-orphan",
		AttemptID: "attempt-orphan", LeaseUntil: time.Now().Add(-time.Second), LastHeartbeatAt: time.Now().Add(-time.Minute)}
	if err := db.Create(&orphan).Error; err != nil {
		t.Fatal(err)
	}
	svc.recoverExpiredDesktopLeases(context.Background(), 42)
	var preservedOrphan DesktopPublishLease
	if err := db.First(&preservedOrphan, "id = ?", orphan.ID).Error; err != nil {
		t.Fatalf("orphan device quarantine was removed: %v", err)
	}
	if !preservedOrphan.LeaseUntil.After(time.Now().AddDate(90, 0, 0)) {
		t.Fatalf("orphan lease was not converted to permanent quarantine: %+v", preservedOrphan)
	}

	// A cancel request closes the irreversible checkpoint. DeleteRecord and the
	// checkpoint both take record -> lease locks, so concurrent calls either
	// cancel or checkpoint, never deadlock and never both succeed.
	cancelArticle := createArticle("cancel-before-checkpoint")
	cancelPending := createPending(cancelArticle, publish.ExecutionDesktop)
	cancelTask, err := svc.ClaimDesktopPublishTask(context.Background(), 42, "device-cancel", "0.2.17")
	if err != nil || cancelTask == nil || cancelTask.RecordID != cancelPending.ID {
		t.Fatalf("claim cancel task=%+v err=%v", cancelTask, err)
	}
	if err := svc.DeleteRecord(42, cancelTask.RecordID); err != nil {
		t.Fatalf("request cancellation: %v", err)
	}
	cancelCheckpoint := DesktopEventInput{RecordID: cancelTask.RecordID, AttemptID: cancelTask.AttemptID,
		LeaseID: cancelTask.LeaseID, DeviceID: "device-cancel", EventSequence: 1, AgentName: "PublishCoordinator",
		Payload: json.RawMessage(fmt.Sprintf(`{"articleId":%d,"contentFingerprint":"%s","submittedTitle":"取消标题","taskChallenge":%q}`,
			cancelArticle.ID, strings.Repeat("1", 64), cancelTask.CheckpointChallenge))}
	if _, err := svc.CheckpointDesktopFinalSubmit(context.Background(), 42, cancelCheckpoint); !errors.Is(err, ErrDesktopLeaseConflict) {
		t.Fatalf("cancel-requested checkpoint err=%v, want lease conflict", err)
	}
	cancelCheckpoint.EventType = "publish_cancelled"
	if err := svc.ReleaseDesktopPublish(context.Background(), 42, cancelCheckpoint); err != nil {
		t.Fatalf("release cancelled task: %v", err)
	}

	raceArticle := createArticle("cancel-checkpoint-race")
	racePending := createPending(raceArticle, publish.ExecutionDesktop)
	raceTask, err := svc.ClaimDesktopPublishTask(context.Background(), 42, "device-race", "0.2.17")
	if err != nil || raceTask == nil || raceTask.RecordID != racePending.ID {
		t.Fatalf("claim race task=%+v err=%v", raceTask, err)
	}
	raceCheckpoint := DesktopEventInput{RecordID: raceTask.RecordID, AttemptID: raceTask.AttemptID,
		LeaseID: raceTask.LeaseID, DeviceID: "device-race", EventSequence: 1, AgentName: "PublishCoordinator",
		Payload: json.RawMessage(fmt.Sprintf(`{"articleId":%d,"contentFingerprint":"%s","submittedTitle":"竞态标题","taskChallenge":%q}`,
			raceArticle.ID, strings.Repeat("2", 64), raceTask.CheckpointChallenge))}
	startRace := make(chan struct{})
	results := make(chan error, 2)
	go func() { <-startRace; results <- svc.DeleteRecord(42, raceTask.RecordID) }()
	go func() {
		<-startRace
		_, err := svc.CheckpointDesktopFinalSubmit(context.Background(), 42, raceCheckpoint)
		results <- err
	}()
	close(startRace)
	var raceErrs []error
	for range 2 {
		select {
		case raceErr := <-results:
			raceErrs = append(raceErrs, raceErr)
		case <-time.After(5 * time.Second):
			t.Fatal("cancel/checkpoint race deadlocked")
		}
	}
	successes := 0
	for _, raceErr := range raceErrs {
		if raceErr == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("cancel/checkpoint race successes=%d errs=%v, want exactly one", successes, raceErrs)
	}
	var raced publish.Record
	if err := db.First(&raced, raceTask.RecordID).Error; err != nil {
		t.Fatal(err)
	}
	if raced.FinalSubmitStartedAt != nil {
		fail := raceCheckpoint
		fail.EventSequence = 2
		if err := svc.FailDesktopPublish(context.Background(), 42, fail, "timeout", "test cleanup"); err != nil {
			t.Fatal(err)
		}
	} else {
		release := raceCheckpoint
		release.EventType = "publish_cancelled"
		if err := svc.ReleaseDesktopPublish(context.Background(), 42, release); err != nil {
			t.Fatal(err)
		}
	}

	// Online failure and the online final checkpoint race on the same record
	// lock. A committed checkpoint may become unknown, but never ordinary failed.
	for index := range 8 {
		art := createArticle(fmt.Sprintf("online-checkpoint-race-%d", index))
		rec := publish.Record{TenantID: 42, ArticleID: art.ID, PlatformCode: "toutiao", AccountID: account.ID,
			Mode: publish.ModeManual, Status: publish.StatusRunning, ExecutionChannel: publish.ExecutionOnline,
			ReviewStatus: publish.ReviewAutoApproved, Extra: json.RawMessage(`{}`)}
		if err := db.Create(&rec).Error; err != nil {
			t.Fatal(err)
		}
		checkpointDone := make(chan error, 1)
		failureDone := make(chan bool, 1)
		gate := make(chan struct{})
		go func() {
			<-gate
			checkpointDone <- svc.writeExtraWithCheckpoint(rec.ID, recordExtra{SubmitState: submitStateFinalStarted})
		}()
		go func() { <-gate; failureDone <- svc.failRecord(rec.ID, errors.New("pre-submit failure")) }()
		close(gate)
		checkpointErr := <-checkpointDone
		<-failureDone
		var stored publish.Record
		if err := db.First(&stored, rec.ID).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Status == publish.StatusFailed && stored.FinalSubmitStartedAt != nil {
			t.Fatalf("TOCTOU produced retryable failed row with checkpoint: %+v checkpointErr=%v", stored, checkpointErr)
		}
		if checkpointErr == nil && stored.Status != publish.StatusUnknown {
			t.Fatalf("committed checkpoint ended status=%q, want unknown", stored.Status)
		}
	}

	// The article row is the shared dedup mutex across execution channels.
	secondAccount, err := accounts.Save(platformaccount.SaveInput{TenantID: 42, PlatformCode: "toutiao", AccountName: "desktop account 2",
		CookieJSON:          `[{"name":"sessionid","value":"desktop-session-2","domain":".toutiao.com","path":"/"}]`,
		CookieDefaultDomain: "https://mp.toutiao.com", CreatedBy: 7})
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.SetDailyPublishLimit(42, secondAccount.ID, 0); err != nil {
		t.Fatal(err)
	}
	dedupArticle := createArticle("cross-channel-dedup")
	onlineDedup := &publish.Record{TenantID: 42, ArticleID: dedupArticle.ID, PlatformCode: "toutiao", AccountID: account.ID,
		Mode: publish.ModeManual, Status: publish.StatusPending, ExecutionChannel: publish.ExecutionOnline, ReviewStatus: publish.ReviewAutoApproved, Extra: json.RawMessage(`{}`)}
	desktopDedup := &publish.Record{TenantID: 42, ArticleID: dedupArticle.ID, PlatformCode: "toutiao", AccountID: secondAccount.ID,
		Mode: publish.ModeManual, Status: publish.StatusPending, ExecutionChannel: publish.ExecutionDesktop, ReviewStatus: publish.ReviewAutoApproved, Extra: json.RawMessage(`{}`)}
	if err := db.Create(onlineDedup).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(desktopDedup).Error; err != nil {
		t.Fatal(err)
	}
	dedupGate := make(chan struct{})
	dedupDone := make(chan struct{}, 2)
	go func() { <-dedupGate; _ = svc.claimPublishRecord(*onlineDedup); dedupDone <- struct{}{} }()
	go func() {
		<-dedupGate
		_, _ = svc.ClaimDesktopPublishTask(context.Background(), 42, "device-dedup", "0.2.17")
		dedupDone <- struct{}{}
	}()
	close(dedupGate)
	for range 2 {
		<-dedupDone
	}
	var runningDedup int64
	if err := db.Model(&publish.Record{}).Where("id IN ? AND status = ?", []int64{onlineDedup.ID, desktopDedup.ID}, publish.StatusRunning).Count(&runningDedup).Error; err != nil || runningDedup != 1 {
		t.Fatalf("cross-channel dedup running=%d err=%v, want exactly one", runningDedup, err)
	}
	if err := db.Where("tenant_id = ?", 42).Delete(&DesktopPublishLease{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&publish.Record{}).Where("id IN ?", []int64{onlineDedup.ID, desktopDedup.ID}).
		Updates(map[string]any{"status": publish.StatusFailed, "attempt_id": "", "device_id": ""}).Error; err != nil {
		t.Fatal(err)
	}

	// Final checkpoint is a second dedup backstop for legacy rows that were
	// already running before claim serialization was deployed. The rejected
	// desktop attempt must become a pre-submit failure, lose its lease, and
	// return a conflict so the coordinator never acknowledges/clicks.
	legacyArticle := createArticle("legacy competing final submit")
	finalStartedAt := time.Now().Add(-time.Second)
	legacyOnline := &publish.Record{TenantID: 42, ArticleID: legacyArticle.ID, PlatformCode: "toutiao", AccountID: account.ID,
		Mode: publish.ModeManual, Status: publish.StatusRunning, ExecutionChannel: publish.ExecutionOnline,
		FinalSubmitStartedAt: &finalStartedAt, ReviewStatus: publish.ReviewAutoApproved, Extra: json.RawMessage(`{}`)}
	legacyDesktop := &publish.Record{TenantID: 42, ArticleID: legacyArticle.ID, PlatformCode: "toutiao", AccountID: secondAccount.ID,
		Mode: publish.ModeManual, Status: publish.StatusRunning, ExecutionChannel: publish.ExecutionDesktop,
		AttemptID: "attempt-dedup-backstop", DeviceID: "device-dedup-backstop", ReviewStatus: publish.ReviewAutoApproved, Extra: json.RawMessage(`{}`)}
	if err := db.Create(legacyOnline).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(legacyDesktop).Error; err != nil {
		t.Fatal(err)
	}
	legacyLease := DesktopPublishLease{ID: "lease-dedup-backstop", RecordID: legacyDesktop.ID, TenantID: 42,
		DeviceID: legacyDesktop.DeviceID, AttemptID: legacyDesktop.AttemptID,
		TaskSnapshotDigest: strings.Repeat("a", 64), CheckpointChallenge: strings.Repeat("b", 64),
		LeaseUntil: time.Now().Add(time.Minute), LastHeartbeatAt: time.Now(), CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := db.Create(&legacyLease).Error; err != nil {
		t.Fatal(err)
	}
	legacyToken := desktopCheckpointToken(legacyLease.CheckpointChallenge, legacyLease.TaskSnapshotDigest, legacyDesktop.ID, legacyDesktop.AttemptID)
	legacyCheckpoint := DesktopEventInput{RecordID: legacyDesktop.ID, AttemptID: legacyDesktop.AttemptID,
		LeaseID: legacyLease.ID, DeviceID: legacyDesktop.DeviceID, EventSequence: 1, AgentName: "PublishCoordinator",
		EventType: "checkpoint_request", ControlMode: "final_submitting", CurrentStep: "checkpoint", OccurredAt: time.Now(),
		Payload: json.RawMessage(fmt.Sprintf(`{"articleId":%d,"contentFingerprint":%q,"submittedTitle":"旧任务标题","taskChallenge":%q}`,
			legacyArticle.ID, strings.Repeat("c", 64), legacyToken))}
	if _, err := svc.CheckpointDesktopFinalSubmit(context.Background(), 42, legacyCheckpoint); !errors.Is(err, ErrDesktopLeaseConflict) {
		t.Fatalf("competing desktop checkpoint err=%v, want lease conflict", err)
	}
	var rejected publish.Record
	if err := db.First(&rejected, legacyDesktop.ID).Error; err != nil {
		t.Fatal(err)
	}
	if rejected.Status != publish.StatusFailed || rejected.ErrorCode != "dedup_submit_blocked" || rejected.FinalSubmitStartedAt != nil {
		t.Fatalf("competing checkpoint was not retired safely: %+v", rejected)
	}
	var rejectedLeases int64
	if err := db.Model(&DesktopPublishLease{}).Where("id = ?", legacyLease.ID).Count(&rejectedLeases).Error; err != nil || rejectedLeases != 0 {
		t.Fatalf("competing checkpoint lease count=%d err=%v, want zero", rejectedLeases, err)
	}
	if err := db.Model(&publish.Record{}).Where("id = ?", legacyOnline.ID).
		Updates(map[string]any{"status": publish.StatusFailed, "final_submit_started_at": nil}).Error; err != nil {
		t.Fatal(err)
	}

	// When no task is claimable, safety updates made while scanning candidates
	// must still commit. A durable success sibling retires the desktop pending
	// row instead of rolling the whole no-claim transaction back.
	retiredArticle := createArticle("durable dedup retirement")
	retiredNow := time.Now()
	retiredSuccess := publish.Record{TenantID: 42, ArticleID: retiredArticle.ID, PlatformCode: "toutiao", AccountID: account.ID,
		Mode: publish.ModeManual, Status: publish.StatusSuccess, ExecutionChannel: publish.ExecutionOnline,
		PlatformPostID: "retired-success", PublishedAt: &retiredNow,
		ReviewStatus: publish.ReviewAutoApproved, Extra: json.RawMessage(`{}`)}
	retiredPending := publish.Record{TenantID: 42, ArticleID: retiredArticle.ID, PlatformCode: "toutiao", AccountID: secondAccount.ID,
		Mode: publish.ModeManual, Status: publish.StatusPending, ExecutionChannel: publish.ExecutionDesktop,
		ReviewStatus: publish.ReviewAutoApproved, Extra: json.RawMessage(`{}`)}
	if err := db.Create(&retiredSuccess).Error; err != nil {
		t.Fatal(err)
	}
	seedDesktopEvidence(secondAccount.ID, retiredArticle)
	if err := db.Create(&retiredPending).Error; err != nil {
		t.Fatal(err)
	}
	if retiredTask, claimErr := svc.ClaimDesktopPublishTask(context.Background(), 42, "device-dedup-retire", "0.2.17"); claimErr != nil || retiredTask != nil {
		t.Fatalf("durable dedup sibling should produce no desktop task: task=%+v err=%v", retiredTask, claimErr)
	}
	var retiredStored publish.Record
	if err := db.First(&retiredStored, retiredPending.ID).Error; err != nil || retiredStored.Status != publish.StatusFailed || retiredStored.ErrorCode != "duplicate" {
		t.Fatalf("no-claim dedup decision was not committed: %+v err=%v", retiredStored, err)
	}

	// Daily quota is rechecked under the same account row lock at claim time.
	// This closes the cross-midnight/offline gap left by the earlier Dispatch
	// soft check and applies identically to online and desktop claimants.
	// Retire older pending desktop fixtures so the 20-row candidate window in
	// this long state-machine test reaches the quota-specific record below.
	if err := db.Model(&publish.Record{}).
		Where("status = ? AND execution_channel = ? AND final_submit_started_at IS NULL", publish.StatusPending, publish.ExecutionDesktop).
		Updates(map[string]any{"status": publish.StatusFailed, "error_code": "test_fixture_retired"}).Error; err != nil {
		t.Fatal(err)
	}
	dailyAccount, err := accounts.Save(platformaccount.SaveInput{TenantID: 42, PlatformCode: "toutiao", AccountName: "daily limit account",
		CookieJSON:          `[{"name":"sessionid","value":"daily-session","domain":".toutiao.com","path":"/"}]`,
		CookieDefaultDomain: "https://mp.toutiao.com", CreatedBy: 7})
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.SetDailyPublishLimit(42, dailyAccount.ID, 1); err != nil {
		t.Fatal(err)
	}
	dailyEvidenceArticle := createArticle("daily limit evidence")
	now := time.Now()
	dailyEvidence := publish.Record{TenantID: 42, ArticleID: dailyEvidenceArticle.ID, PlatformCode: "toutiao", AccountID: dailyAccount.ID,
		Mode: publish.ModeManual, Status: publish.StatusSuccess, ExecutionChannel: publish.ExecutionOnline,
		FinalSubmitStartedAt: &now, PublishedAt: &now, PlatformPostID: "daily-evidence",
		ReviewStatus: publish.ReviewAutoApproved, Extra: json.RawMessage(`{}`)}
	if err := db.Create(&dailyEvidence).Error; err != nil {
		t.Fatal(err)
	}
	dailyOnline := publish.Record{TenantID: 42, ArticleID: createArticle("daily online blocked").ID, PlatformCode: "toutiao", AccountID: dailyAccount.ID,
		Mode: publish.ModeManual, Status: publish.StatusPending, ExecutionChannel: publish.ExecutionOnline,
		ReviewStatus: publish.ReviewAutoApproved, Extra: json.RawMessage(`{}`)}
	dailyDesktopArticle := createArticle("daily desktop blocked")
	seedDesktopEvidence(dailyAccount.ID, dailyDesktopArticle)
	dailyDesktop := publish.Record{TenantID: 42, ArticleID: dailyDesktopArticle.ID, PlatformCode: "toutiao", AccountID: dailyAccount.ID,
		Mode: publish.ModeManual, Status: publish.StatusPending, ExecutionChannel: publish.ExecutionDesktop,
		ReviewStatus: publish.ReviewAutoApproved, Extra: json.RawMessage(`{}`)}
	if err := db.Create(&dailyOnline).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&dailyDesktop).Error; err != nil {
		t.Fatal(err)
	}
	if svc.claimPublishRecord(dailyOnline) {
		t.Fatal("online claimant bypassed the account daily limit")
	}
	var dailyAccountRow platformaccount.Account
	if err := db.Select("id", "daily_publish_limit").First(&dailyAccountRow, dailyAccount.ID).Error; err != nil {
		t.Fatal(err)
	}
	reached, err := claimDailyLimitReachedTx(db, dailyAccount.ID, dailyDesktop.ID, dailyAccountRow.DailyPublishLimit, now)
	if err != nil || !reached {
		t.Fatalf("direct claim-time daily gate reached=%v limit=%d err=%v", reached, dailyAccountRow.DailyPublishLimit, err)
	}
	var desktopCandidateIDs []int64
	if err := db.Model(&publish.Record{}).
		Where("tenant_id = ? AND platform_code IN ? AND execution_channel = ? AND status = ?", 42, AllCodes(), publish.ExecutionDesktop, publish.StatusPending).
		Where("scheduled_at IS NULL OR scheduled_at <= ?", now).
		Order("COALESCE(scheduled_at, updated_at) ASC, id ASC").Limit(20).Pluck("id", &desktopCandidateIDs).Error; err != nil {
		t.Fatal(err)
	}
	foundDailyCandidate := false
	for _, candidateID := range desktopCandidateIDs {
		foundDailyCandidate = foundDailyCandidate || candidateID == dailyDesktop.ID
	}
	if !foundDailyCandidate {
		t.Fatalf("daily desktop fixture was outside claim window: candidates=%v daily=%d", desktopCandidateIDs, dailyDesktop.ID)
	}
	if dailyTask, claimErr := svc.ClaimDesktopPublishTask(context.Background(), 42, "device-daily-limit", "0.2.17"); claimErr != nil || dailyTask != nil {
		t.Fatalf("desktop claimant bypassed daily limit: task=%+v err=%v", dailyTask, claimErr)
	}
	for _, recordID := range []int64{dailyOnline.ID, dailyDesktop.ID} {
		var waiting publish.Record
		if err := db.First(&waiting, recordID).Error; err != nil || waiting.Status != publish.StatusPending || waiting.CurrentStep != "账号今日发布已达上限，等待次日继续" {
			t.Fatalf("daily-limited record %d was not left safely pending: %+v err=%v", recordID, waiting, err)
		}
	}
	yesterday := now.Add(-24 * time.Hour)
	if err := db.Model(&publish.Record{}).Where("id = ?", dailyEvidence.ID).
		Updates(map[string]any{"final_submit_started_at": yesterday, "published_at": yesterday, "updated_at": yesterday}).Error; err != nil {
		t.Fatal(err)
	}
	if !svc.claimPublishRecord(dailyOnline) {
		t.Fatal("yesterday's publish incorrectly consumed today's online quota")
	}
	if err := db.Model(&publish.Record{}).Where("id = ?", dailyOnline.ID).
		Updates(map[string]any{"status": publish.StatusFailed, "updated_at": time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	dailyTask, err := svc.ClaimDesktopPublishTask(context.Background(), 42, "device-daily-limit", "0.2.17")
	if err != nil || dailyTask == nil || dailyTask.RecordID != dailyDesktop.ID {
		t.Fatalf("desktop task did not resume after quota day rolled over: task=%+v err=%v", dailyTask, err)
	}
	dailyRelease := DesktopEventInput{RecordID: dailyTask.RecordID, AttemptID: dailyTask.AttemptID, LeaseID: dailyTask.LeaseID,
		DeviceID: "device-daily-limit", EventSequence: 1, AgentName: "PublishCoordinator", EventType: "publish_released",
		ControlMode: "paused", CurrentStep: "test cleanup", OccurredAt: time.Now()}
	if err := svc.ReleaseDesktopPublish(context.Background(), 42, dailyRelease); err != nil {
		t.Fatal(err)
	}

	// A blocked first page must not make the claimant report an empty queue.
	// Use a platform known to the server but intentionally unavailable to the
	// desktop publisher so all 25 leading rows are deterministic skips.
	if err := db.Model(&publish.Record{}).
		Where("status = ? AND execution_channel = ?", publish.StatusPending, publish.ExecutionDesktop).
		Updates(map[string]any{"status": publish.StatusFailed, "error_code": "test_fixture_retired"}).Error; err != nil {
		t.Fatal(err)
	}
	for index := range 25 {
		blocked := createPending(createArticle(fmt.Sprintf("unsupported-before-eligible-%02d", index)), publish.ExecutionDesktop)
		if err := db.Model(blocked).Update("platform_code", "netease").Error; err != nil {
			t.Fatal(err)
		}
	}
	beyondFirstPage := createPending(createArticle("eligible-after-unsupported"), publish.ExecutionDesktop)
	beyondTask, err := svc.ClaimDesktopPublishTask(context.Background(), 42, "device-paged", "0.2.17")
	if err != nil || beyondTask == nil || beyondTask.RecordID != beyondFirstPage.ID {
		t.Fatalf("paged claim task=%+v err=%v, want record %d", beyondTask, err, beyondFirstPage.ID)
	}
	beyondRelease := DesktopEventInput{RecordID: beyondTask.RecordID, AttemptID: beyondTask.AttemptID, LeaseID: beyondTask.LeaseID,
		DeviceID: "device-paged", EventSequence: 1, AgentName: "PublishCoordinator", EventType: "publish_cancelled",
		ControlMode: "paused", CurrentStep: "test cleanup", OccurredAt: time.Now()}
	if err := svc.ReleaseDesktopPublish(context.Background(), 42, beyondRelease); err != nil {
		t.Fatal(err)
	}

	// A changed article invalidates its exact dry-run evidence before task
	// materialization. The claimant skips it and continues to the next eligible
	// record without creating a lease or treating it as a publish attempt.
	prepareBadArticle := createArticle("prepare-failure-before-task")
	prepareBad := createPending(prepareBadArticle, publish.ExecutionDesktop)
	if err := db.Model(prepareBadArticle).Update("status", article.StatusDraft).Error; err != nil {
		t.Fatal(err)
	}
	prepareGood := createPending(createArticle("valid-after-prepare-failure"), publish.ExecutionDesktop)
	prepareResult, err := svc.ClaimDesktopPublishBatchTask(context.Background(), 42, "device-prepare", "0.2.17")
	if err != nil {
		t.Fatalf("batch claim after pre-start failure: %v", err)
	}
	if prepareResult.FailedBeforeStart != 0 || prepareResult.Task == nil || prepareResult.Task.RecordID != prepareGood.ID {
		t.Fatalf("batch claim result=%+v, want changed article skipped then record %d", prepareResult, prepareGood.ID)
	}
	var failedPrepareRecord publish.Record
	if err := db.First(&failedPrepareRecord, prepareBad.ID).Error; err != nil {
		t.Fatal(err)
	}
	if failedPrepareRecord.Status != publish.StatusPending || failedPrepareRecord.FinalSubmitStartedAt != nil {
		t.Fatalf("changed article was not held behind the dry-run gate: %+v", failedPrepareRecord)
	}
	var failedPrepareLeases int64
	if err := db.Model(&DesktopPublishLease{}).Where("record_id = ?", prepareBad.ID).Count(&failedPrepareLeases).Error; err != nil || failedPrepareLeases != 0 {
		t.Fatalf("changed article retained lease: count=%d err=%v", failedPrepareLeases, err)
	}
	prepareRelease := DesktopEventInput{RecordID: prepareResult.Task.RecordID, AttemptID: prepareResult.Task.AttemptID, LeaseID: prepareResult.Task.LeaseID,
		DeviceID: "device-prepare", EventSequence: 1, AgentName: "PublishCoordinator", EventType: "publish_cancelled",
		ControlMode: "paused", CurrentStep: "test cleanup", OccurredAt: time.Now()}
	if err := svc.ReleaseDesktopPublish(context.Background(), 42, prepareRelease); err != nil {
		t.Fatal(err)
	}

	for _, title := range []string{"same-device-a", "same-device-b"} {
		createPending(createArticle(title), publish.ExecutionDesktop)
	}
	deviceGate := make(chan struct{})
	type deviceClaimResult struct {
		task *DesktopPublishTask
		err  error
	}
	deviceResults := make(chan deviceClaimResult, 2)
	for range 2 {
		go func() {
			<-deviceGate
			claimedTask, claimErr := svc.ClaimDesktopPublishTask(context.Background(), 42, "device-single", "0.2.17")
			deviceResults <- deviceClaimResult{task: claimedTask, err: claimErr}
		}()
	}
	close(deviceGate)
	var successfulDeviceTask *DesktopPublishTask
	var successfulClaims, conflictingClaims int
	for range 2 {
		result := <-deviceResults
		switch {
		case result.err == nil && result.task != nil:
			successfulClaims++
			successfulDeviceTask = result.task
		case errors.Is(result.err, ErrDesktopLeaseConflict) && result.task == nil:
			conflictingClaims++
		default:
			t.Fatalf("concurrent same-device claim returned task=%+v err=%v", result.task, result.err)
		}
	}
	if successfulClaims != 1 || conflictingClaims != 1 {
		t.Fatalf("same-device results: successes=%d conflicts=%d, want one each", successfulClaims, conflictingClaims)
	}
	var deviceLeases int64
	if err := db.Model(&DesktopPublishLease{}).
		Where("tenant_id = ? AND device_id = ? AND lease_until > ?", 42, "device-single", time.Now()).
		Count(&deviceLeases).Error; err != nil || deviceLeases != 1 {
		t.Fatalf("same device active leases=%d err=%v, want one", deviceLeases, err)
	}
	var retainedDeviceLease DesktopPublishLease
	if err := db.Where("tenant_id = ? AND device_id = ?", 42, "device-single").First(&retainedDeviceLease).Error; err != nil {
		t.Fatal(err)
	}
	if successfulDeviceTask == nil || retainedDeviceLease.AttemptID != successfulDeviceTask.AttemptID || retainedDeviceLease.ID != successfulDeviceTask.LeaseID {
		t.Fatalf("conflicting claim replaced winning attempt: task=%+v lease=%+v", successfulDeviceTask, retainedDeviceLease)
	}

	// An untouched formal record may outlive its 12-hour evidence. Refreshing
	// must retain the same record, and a claim between prepare and complete
	// must invalidate the new evidence instead of creating another publish path.
	refreshArticle := createArticle("desktop evidence refresh")
	refreshRecord := createPending(refreshArticle, publish.ExecutionDesktop)
	staleEvidenceAt := time.Now().Add(-13 * time.Hour)
	if err := db.Model(&DesktopDryRun{}).Where("article_id = ?", refreshArticle.ID).
		Update("completed_at", staleEvidenceAt).Error; err != nil {
		t.Fatal(err)
	}
	refreshInput := DesktopDryRunPrepareInput{TenantID: 42, DeviceID: "device-refresh",
		ClientVersion: "0.2.17", AccountID: account.ID, ArticleID: refreshArticle.ID}
	refreshed, err := svc.PrepareDesktopDryRun(context.Background(), refreshInput)
	if err != nil {
		t.Fatalf("refresh untouched pending record evidence: %v", err)
	}
	if _, err := svc.CompleteDesktopDryRun(context.Background(), 42, "device-refresh", refreshed.RunID,
		DesktopDryRunCompleteInput{Status: desktopDryRunPassed, PlatformPostID: "dry-run", OpenedEditor: true}); err != nil {
		t.Fatalf("complete refreshed dry-run: %v", err)
	}
	var refreshRecordCount int64
	if err := db.Model(&publish.Record{}).Where("tenant_id = ? AND account_id = ? AND article_id = ?",
		42, account.ID, refreshArticle.ID).Count(&refreshRecordCount).Error; err != nil || refreshRecordCount != 1 {
		t.Fatalf("refresh changed formal record count=%d err=%v", refreshRecordCount, err)
	}
	if err := db.Model(refreshRecord).Update("status", publish.StatusRunning).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PrepareDesktopDryRun(context.Background(), refreshInput); !errors.Is(err, ErrDesktopDryRunConflict) {
		t.Fatalf("running record refreshed evidence: %v", err)
	}
	if err := db.Model(refreshRecord).Update("status", publish.StatusPending).Error; err != nil {
		t.Fatal(err)
	}
	preparedBeforeClaim, err := svc.PrepareDesktopDryRun(context.Background(), refreshInput)
	if err != nil {
		t.Fatalf("prepare second refresh before claim: %v", err)
	}
	if err := db.Model(refreshRecord).Updates(map[string]any{
		"status": publish.StatusRunning, "attempt_id": "claimed-between-prepare-and-complete",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CompleteDesktopDryRun(context.Background(), 42, "device-refresh", preparedBeforeClaim.RunID,
		DesktopDryRunCompleteInput{Status: desktopDryRunPassed, PlatformPostID: "dry-run", OpenedEditor: true}); !errors.Is(err, ErrDesktopDryRunConflict) {
		t.Fatalf("claimed record accepted fresh evidence: %v", err)
	}
	if err := db.Model(refreshRecord).Update("status", publish.StatusPending).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PrepareDesktopDryRun(context.Background(), refreshInput); !errors.Is(err, ErrDesktopDryRunConflict) {
		t.Fatalf("previously attempted pending record refreshed evidence: %v", err)
	}

	// Re-registering a fresh report must preserve records created during the
	// uninterrupted accepted period, while a revocation resets that period.
	if _, err := svc.SetDesktopAcceptance("toutiao", DesktopAcceptanceAccepted, "0.2.26",
		"https://reports.example.test/desktop/toutiao/refresh.json", strings.Repeat("b", 64),
		"fresh report", 7); err != nil {
		t.Fatalf("refresh acceptance report: %v", err)
	}
	if allowed, reason, err := svc.desktopClaimAdmission("toutiao", "0.2.26", desktop.CreatedAt); err != nil || !allowed {
		t.Fatalf("report refresh invalidated pre-existing canary: allowed=%v reason=%q err=%v", allowed, reason, err)
	}
	if allowed, _, err := svc.desktopClaimAdmission("toutiao", "0.2.25", desktop.CreatedAt); err != nil || allowed {
		t.Fatalf("old client bypassed latest acceptance revision: allowed=%v err=%v", allowed, err)
	}
	// A server-issued auto-final lease must lose its checkpoint grant when
	// desktop acceptance is revoked after claim, even if auto approval remains.
	autoArticle := createArticle("auto acceptance revoked after claim")
	autoRecord := publish.Record{TenantID: 42, ArticleID: autoArticle.ID, PlatformCode: "toutiao", AccountID: account.ID,
		Mode: publish.ModeManual, Status: publish.StatusRunning, ExecutionChannel: publish.ExecutionDesktop,
		AttemptID: "attempt-auto-acceptance", DeviceID: "device-auto-acceptance", ExecutorRevision: "0.2.27",
		ControlMode: "agent", ReviewStatus: publish.ReviewAutoApproved, Extra: json.RawMessage(`{}`)}
	if err := db.Create(&autoRecord).Error; err != nil {
		t.Fatal(err)
	}
	autoApproval := DesktopAutoApprovalEvent{PlatformCode: "toutiao", Status: DesktopAutoApproved,
		MinimumExecutorRevision: "0.2.27", EvidenceURL: "https://reports.example.test/toutiao-auto.json",
		EvidenceSHA256: strings.Repeat("d", 64), CanaryRecordID: desktop.ID, ActorUserID: 7, CreatedAt: time.Now().UTC()}
	if err := db.Create(&autoApproval).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&DesktopAutoApprovalState{PlatformCode: "toutiao", Status: DesktopAutoApproved,
		EventID: autoApproval.ID, UpdatedAt: time.Now().UTC()}).Error; err != nil {
		t.Fatal(err)
	}
	autoLease := DesktopPublishLease{ID: "lease-auto-acceptance", RecordID: autoRecord.ID, TenantID: 42,
		DeviceID: autoRecord.DeviceID, AttemptID: autoRecord.AttemptID, FinalSubmitMode: DesktopFinalSubmitAuto,
		TaskSnapshotDigest: strings.Repeat("a", 64), CheckpointChallenge: strings.Repeat("b", 64),
		LeaseUntil: time.Now().Add(time.Minute), LastHeartbeatAt: time.Now(), CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := db.Create(&autoLease).Error; err != nil {
		t.Fatal(err)
	}
	autoCheckpoint := DesktopEventInput{RecordID: autoRecord.ID, AttemptID: autoRecord.AttemptID,
		LeaseID: autoLease.ID, DeviceID: autoLease.DeviceID, EventSequence: 1, AgentName: "PublishCoordinator",
		EventType: "checkpoint_request", ControlMode: "final_submitting", OccurredAt: time.Now(),
		Payload: json.RawMessage(fmt.Sprintf(`{"articleId":%d,"contentFingerprint":%q,"submittedTitle":%q,"taskChallenge":%q,"submitInitiator":"agent"}`,
			autoArticle.ID, strings.Repeat("c", 64), autoArticle.Title,
			desktopCheckpointToken(autoLease.CheckpointChallenge, autoLease.TaskSnapshotDigest, autoRecord.ID, autoRecord.AttemptID)))}
	if err := db.Transaction(func(tx *gorm.DB) error {
		approved, err := desktopAutoAdmissionTx(tx, autoRecord.PlatformCode, autoRecord.ExecutorRevision)
		if err != nil || !approved {
			t.Fatalf("auto grant fixture unavailable before revocation: approved=%v err=%v", approved, err)
		}
		acceptance, err := desktopAcceptanceFromDB(tx, autoRecord.PlatformCode)
		if err != nil {
			return err
		}
		if allowed, reason := evaluateDesktopClaimAdmission(acceptance, autoRecord.ExecutorRevision, autoRecord.CreatedAt); !allowed {
			t.Fatalf("desktop acceptance fixture unavailable before revocation: %s", reason)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetDesktopAcceptance("toutiao", DesktopAcceptancePending, "", "", "", "revoked for test", 7); err != nil {
		t.Fatalf("revoke acceptance for test: %v", err)
	}
	if _, err := svc.CheckpointDesktopFinalSubmit(context.Background(), 42, autoCheckpoint); !errors.Is(err, ErrDesktopUnsafeCheckpoint) {
		t.Fatalf("auto checkpoint after acceptance revocation err=%v, want unsafe checkpoint", err)
	}
	var afterRevocation publish.Record
	if err := db.First(&afterRevocation, autoRecord.ID).Error; err != nil || afterRevocation.FinalSubmitStartedAt != nil {
		t.Fatalf("revoked auto task gained final-submit checkpoint: %+v err=%v", afterRevocation, err)
	}
	if _, err := svc.SetDesktopAcceptance("toutiao", DesktopAcceptanceAccepted, "0.2.26",
		"https://reports.example.test/desktop/toutiao/reaccepted.json", strings.Repeat("c", 64),
		"reaccepted for test", 7); err != nil {
		t.Fatalf("reaccept platform for test: %v", err)
	}
	if allowed, reason, err := svc.desktopClaimAdmission("toutiao", "0.2.26", desktop.CreatedAt); err != nil || allowed || !strings.Contains(reason, "早于") {
		t.Fatalf("revocation failed to invalidate old record: allowed=%v reason=%q err=%v", allowed, reason, err)
	}

	// Certification is checked again at desktop claim time, after dispatch.
	if err := db.Model(&tenant.Organization{}).Where("id = ?", 42).Update("cert_status", "rejected").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ClaimDesktopPublishTask(context.Background(), 42, "device-cert", "0.2.17"); !errors.Is(err, tenant.ErrCertUnverified) {
		t.Fatalf("revoked certification claim err=%v, want cert_unverified", err)
	}

	// A clicked batch is a separate grant from platform-wide auto approval.
	// Exercise its persisted lease and one-shot checkpoint against real MySQL.
	if err := db.Model(&tenant.Organization{}).Where("id = ?", 42).
		Update("cert_status", tenant.CertStatusVerified).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetDesktopAcceptance("toutiao", DesktopAcceptanceAccepted, minDesktopBatchAutoRevision,
		"https://reports.example.test/desktop/toutiao/batch.json", strings.Repeat("e", 64),
		"clicked batch integration test", 7); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&DesktopAutoApprovalState{}).Where("platform_code = ?", "toutiao").
		Updates(map[string]any{"status": DesktopAutoRevoked, "event_id": 0}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&publish.Record{}).Where("execution_channel = ? AND status IN ?", publish.ExecutionDesktop,
		[]string{publish.StatusPending, publish.StatusRunning}).Update("status", publish.StatusFailed).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("tenant_id = ?", 42).Delete(&DesktopPublishLease{}).Error; err != nil {
		t.Fatal(err)
	}
	batchArticle := createArticle("clicked batch real mysql")
	batchRecord := createPending(batchArticle, publish.ExecutionDesktop)
	batchClaim, err := svc.ClaimDesktopPublishBatchTask(context.Background(), 42, "device-clicked-batch", minDesktopBatchAutoRevision, true)
	if err != nil || batchClaim.Task == nil || batchClaim.Task.RecordID != batchRecord.ID ||
		batchClaim.Task.FinalSubmitMode != DesktopFinalSubmitAuto {
		t.Fatalf("clicked batch claim=%+v err=%v", batchClaim, err)
	}
	var batchLease DesktopPublishLease
	if err := db.First(&batchLease, "id = ?", batchClaim.Task.LeaseID).Error; err != nil ||
		batchLease.FinalSubmitMode != DesktopFinalSubmitBatchAuto {
		t.Fatalf("clicked batch lease=%+v err=%v", batchLease, err)
	}
	batchCheckpoint := DesktopEventInput{RecordID: batchRecord.ID, AttemptID: batchClaim.Task.AttemptID,
		LeaseID: batchLease.ID, DeviceID: batchLease.DeviceID, EventSequence: 1, AgentName: "PublishCoordinator",
		EventType: "checkpoint_request", ControlMode: "final_submitting", OccurredAt: time.Now(),
		Payload: json.RawMessage(fmt.Sprintf(`{"articleId":%d,"contentFingerprint":%q,"submittedTitle":%q,"taskChallenge":%q,"submitInitiator":"agent"}`,
			batchArticle.ID, strings.Repeat("f", 64), batchArticle.Title, batchClaim.Task.CheckpointChallenge))}
	armed, err := svc.CheckpointDesktopFinalSubmit(context.Background(), 42, batchCheckpoint)
	if err != nil || !armed.Armed || armed.AlreadyStarted {
		t.Fatalf("clicked batch checkpoint=%+v err=%v", armed, err)
	}
	replay, err := svc.CheckpointDesktopFinalSubmit(context.Background(), 42, batchCheckpoint)
	if err != nil || replay.Armed || !replay.AlreadyStarted {
		t.Fatalf("clicked batch replay=%+v err=%v", replay, err)
	}
	var afterBatch publish.Record
	if err := db.First(&afterBatch, batchRecord.ID).Error; err != nil || afterBatch.FinalSubmitStartedAt == nil {
		t.Fatalf("clicked batch checkpoint not durable: record=%+v err=%v", afterBatch, err)
	}
	batchComplete := DesktopCompleteInput{RecordID: batchRecord.ID, AttemptID: batchClaim.Task.AttemptID,
		LeaseID: batchLease.ID, DeviceID: batchLease.DeviceID, EventSequence: 2,
		PlatformPostID: "7698668205984793999", PublishedURL: "https://www.toutiao.com/article/7698668205984793999/",
		SubmissionReceipt: "post_submit_navigation"}
	if err := svc.CompleteDesktopPublish(context.Background(), 42, batchComplete); err != nil {
		t.Fatalf("complete clicked batch task: %v", err)
	}
	var completedBatch publish.Record
	if err := db.First(&completedBatch, batchRecord.ID).Error; err != nil ||
		completedBatch.Status != publish.StatusSuccess || completedBatch.PlatformPostID != batchComplete.PlatformPostID {
		t.Fatalf("clicked batch receipt not persisted: record=%+v err=%v", completedBatch, err)
	}

	// An explicit administrator revoke after the next claim must prevent its
	// final checkpoint while leaving the submitted first task untouched.
	revokedArticle := createArticle("batch revoked")
	revokedRecord := createPending(revokedArticle, publish.ExecutionDesktop)
	revokedClaim, err := svc.ClaimDesktopPublishBatchTask(context.Background(), 42, "device-clicked-batch", minDesktopBatchAutoRevision, true)
	if err != nil || revokedClaim.Task == nil || revokedClaim.Task.RecordID != revokedRecord.ID {
		t.Fatalf("claim second clicked batch task=%+v err=%v", revokedClaim, err)
	}
	if _, err := svc.SetDesktopAutoApproval("toutiao", DesktopAutoRevoked, "", "", "", "stop clicked batch", 7); err != nil {
		t.Fatalf("revoke clicked batch platform: %v", err)
	}
	revokedCheckpoint := DesktopEventInput{RecordID: revokedRecord.ID, AttemptID: revokedClaim.Task.AttemptID,
		LeaseID: revokedClaim.Task.LeaseID, DeviceID: "device-clicked-batch", EventSequence: 1,
		AgentName: "PublishCoordinator", EventType: "checkpoint_request", ControlMode: "final_submitting", OccurredAt: time.Now(),
		Payload: json.RawMessage(fmt.Sprintf(`{"articleId":%d,"contentFingerprint":%q,"submittedTitle":%q,"taskChallenge":%q,"submitInitiator":"agent"}`,
			revokedArticle.ID, strings.Repeat("f", 64), revokedArticle.Title, revokedClaim.Task.CheckpointChallenge))}
	if _, err := svc.CheckpointDesktopFinalSubmit(context.Background(), 42, revokedCheckpoint); !errors.Is(err, ErrDesktopUnsafeCheckpoint) {
		t.Fatalf("revoked clicked batch checkpoint err=%v, want unsafe checkpoint", err)
	}
	var afterBatchRevocation publish.Record
	if err := db.First(&afterBatchRevocation, revokedRecord.ID).Error; err != nil || afterBatchRevocation.FinalSubmitStartedAt != nil {
		t.Fatalf("revoked task gained final checkpoint: record=%+v err=%v", afterBatchRevocation, err)
	}
}
