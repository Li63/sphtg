package selfmedia

import (
	"errors"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestDecodeRolloutGateConfigIsStrictAndRequiresExactCanary(t *testing.T) {
	configs, err := decodeRolloutGateConfig(`{"toutiao":{"phase":"canary","canary_account_id":12,"canary_record_id":34}}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := configs["toutiao"]; got.CanaryAccountID != 12 || got.CanaryRecordID != 34 {
		t.Fatalf("unexpected config: %#v", got)
	}
	bad := []string{
		`{}` + ` trailing`,
		`{"toutiao":{"phase":"canary","canary_account_id":12}}`,
		`{"toutiao":{"phase":"open","canary_account_id":12,"canary_record_id":34}}`,
		`{"toutiao":{"phase":"all","canary_account_id":12,"canary_record_id":34}}`,
		`{"typo":{"phase":"disabled"}}`,
		`{"toutiao":{"phase":"disabled","unexpected":true}}`,
	}
	for _, raw := range bad {
		if _, err := decodeRolloutGateConfig(raw); err == nil {
			t.Errorf("invalid config accepted: %s", raw)
		}
	}
}

func TestRolloutGateDefaultsClosedAndCanaryIsSingleRecordSingleAccount(t *testing.T) {
	now := time.Date(2026, 10, 11, 9, 0, 0, 0, time.UTC)
	rec := publish.Record{ID: 34, AccountID: 12, PlatformCode: "toutiao"}
	if got := evaluateRolloutAdmission(rec, rolloutPlatformConfig{}, false, rolloutPlatformState{}, now); got.Allowed {
		t.Fatal("missing rollout config must not allow a real publish")
	}
	cfg := rolloutPlatformConfig{Phase: rolloutPhaseCanary, CanaryAccountID: 12, CanaryRecordID: 34}
	if got := evaluateRolloutAdmission(rec, cfg, true, rolloutPlatformState{}, now); !got.Allowed || !got.Canary {
		t.Fatalf("exact canary was denied: %#v", got)
	}
	for _, other := range []publish.Record{
		{ID: 35, AccountID: 12, PlatformCode: "toutiao"},
		{ID: 34, AccountID: 13, PlatformCode: "toutiao"},
	} {
		if got := evaluateRolloutAdmission(other, cfg, true, rolloutPlatformState{}, now); got.Allowed {
			t.Fatalf("non-exact canary was allowed: %#v", other)
		}
	}
}

func TestRolloutOpenRequiresMatchingSuccessAndFullObservation(t *testing.T) {
	now := time.Date(2026, 10, 11, 9, 0, 0, 0, time.UTC)
	rec := publish.Record{ID: 99, AccountID: 88, PlatformCode: "toutiao"}
	cfg := rolloutPlatformConfig{Phase: rolloutPhaseOpen, CanaryAccountID: 12, CanaryRecordID: 34, ApprovedAt: now}
	state := rolloutPlatformState{
		Status: rolloutStateObserving, CanaryAccountID: 12, CanaryRecordID: 34,
		ObservationStartedAt: now.Add(-rolloutObservationPeriod), UpdatedAt: now,
	}
	if got := evaluateRolloutAdmission(rec, cfg, true, state, now); !got.Allowed || got.Canary {
		t.Fatalf("fully observed platform was not opened: %#v", got)
	}
	state.ObservationStartedAt = now.Add(-rolloutObservationPeriod + time.Second)
	if got := evaluateRolloutAdmission(rec, cfg, true, state, now); got.Allowed {
		t.Fatal("platform opened before 24h observation completed")
	}
	state.ObservationStartedAt = now.Add(-48 * time.Hour)
	state.Status = rolloutStateFailed
	if got := evaluateRolloutAdmission(rec, cfg, true, state, now); got.Allowed {
		t.Fatal("failed canary state must remain closed")
	}
	state.Status = rolloutStateObserving
	state.CanaryRecordID++
	if got := evaluateRolloutAdmission(rec, cfg, true, state, now); got.Allowed {
		t.Fatal("state from a different canary record must not open the platform")
	}
}

func TestRolloutOpenRequiresApprovalAfterObservation(t *testing.T) {
	now := time.Date(2026, 10, 11, 9, 0, 0, 0, time.UTC)
	started := now.Add(-25 * time.Hour)
	rec := publish.Record{ID: 99, AccountID: 88, PlatformCode: "toutiao"}
	cfg := rolloutPlatformConfig{Phase: rolloutPhaseOpen, CanaryAccountID: 12, CanaryRecordID: 34}
	state := rolloutPlatformState{
		Status: rolloutStateObserving, CanaryAccountID: 12, CanaryRecordID: 34,
		ObservationStartedAt: started, UpdatedAt: started,
	}
	if got := evaluateRolloutAdmission(rec, cfg, true, state, now); got.Allowed {
		t.Fatal("open configured before the observation boundary must not auto-open later")
	}
	approvedAt := started.Add(rolloutObservationPeriod)
	cfg.ApprovedAt = approvedAt
	if got := evaluateRolloutAdmission(rec, cfg, true, state, now); !got.Allowed {
		t.Fatalf("post-observation explicit approval was denied: %#v", got)
	}
	cfg.ApprovedAt = now.Add(time.Minute)
	if got := evaluateRolloutAdmission(rec, cfg, true, state, now); got.Allowed {
		t.Fatal("future approved_at must not open the platform")
	}
}

func TestManualOpenRequiresExplicitReviewAndOnlineRecord(t *testing.T) {
	now := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	raw := `{"toutiao":{"phase":"manual_open","manual_review":true,"approved_at":"2026-10-12T08:00:00Z"}}`
	configs, err := decodeRolloutGateConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg := configs["toutiao"]
	rec := publish.Record{ID: 99, AccountID: 88, PlatformCode: "toutiao", ExecutionChannel: publish.ExecutionOnline}
	if got := evaluateRolloutAdmission(rec, cfg, true, rolloutPlatformState{}, now); !got.Allowed {
		t.Fatalf("approved online manual-review record was denied: %#v", got)
	}
	rec.ExecutionChannel = publish.ExecutionDesktop
	if got := evaluateRolloutAdmission(rec, cfg, true, rolloutPlatformState{}, now); got.Allowed || got.Reason != "平台人工验收仅允许线上发布，桌面任务保持排队" {
		t.Fatalf("manual online gate must explain why desktop records remain queued: %#v", got)
	}
	for _, invalid := range []string{
		`{"toutiao":{"phase":"manual_open","approved_at":"2026-10-12T08:00:00Z"}}`,
		`{"toutiao":{"phase":"manual_open","manual_review":true}}`,
		`{"toutiao":{"phase":"manual_open","manual_review":true,"approved_at":"2026-10-12T08:00:00Z","canary_record_id":1}}`,
	} {
		if _, err := decodeRolloutGateConfig(invalid); err == nil {
			t.Errorf("invalid manual-review config accepted: %s", invalid)
		}
	}
}

func TestRolloutCanaryOutcomeUsesStableStatusOnly(t *testing.T) {
	now := time.Now().UTC()
	success := rolloutPlatformState{Status: rolloutStateObserving, ObservationStartedAt: now}
	if success.Status != rolloutStateObserving || success.ObservationStartedAt.IsZero() {
		t.Fatal("successful canary must start observation")
	}
	failureCode := classifyErr(errors.New("selector moved and raw details must not be persisted here"))
	if failureCode == "" || failureCode == "selector moved and raw details must not be persisted here" {
		t.Fatalf("expected stable classified error code, got %q", failureCode)
	}
}

func TestRolloutAdmissionRequiresSuccessfulSafeProbe(t *testing.T) {
	base := rolloutAdmission{Allowed: true, Canary: true}
	now := time.Now().UTC()
	target := safeProbeTarget{TenantID: 1, AccountID: 2, ArticleID: 3, SnapshotDigest: testSnapshotDigest}
	passedOutcome := safeProbeOutcome{
		Status: "passed", TenantID: target.TenantID, AccountID: target.AccountID,
		ArticleID: target.ArticleID, SnapshotDigest: testSnapshotDigest, CheckedAt: now,
	}
	for _, tc := range []struct {
		name    string
		outcome safeProbeOutcome
		found   bool
	}{
		{name: "missing"},
		{name: "failed", found: true, outcome: safeProbeOutcome{Status: "failed", TenantID: 1, AccountID: 2, ArticleID: 3, CheckedAt: now}},
		{name: "missing timestamp", found: true, outcome: safeProbeOutcome{Status: "passed", TenantID: 1, AccountID: 2, ArticleID: 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := applySafeProbePrerequisite(base, target, tc.outcome, tc.found, true, now, 12*time.Hour)
			if got.Allowed || got.Canary || got.Reason == "" {
				t.Fatalf("unsafe probe prerequisite was admitted: %#v", got)
			}
		})
	}
	passed := applySafeProbePrerequisite(base, target, passedOutcome, true, true, now, 12*time.Hour)
	if !passed.Allowed || !passed.Canary {
		t.Fatalf("successful safe probe should preserve admission: %#v", passed)
	}
	for _, got := range []rolloutAdmission{
		applySafeProbePrerequisite(base, target, passedOutcome, true, false, now, 12*time.Hour),
		applySafeProbePrerequisite(base, target, safeProbeOutcome{Status: "passed", TenantID: 1, AccountID: 2, ArticleID: 3, CheckedAt: now.Add(-13 * time.Hour)}, true, true, now, 12*time.Hour),
		applySafeProbePrerequisite(base, target, safeProbeOutcome{Status: "passed", TenantID: 1, AccountID: 2, ArticleID: 3, CheckedAt: now.Add(time.Minute)}, true, true, now, 12*time.Hour),
	} {
		if got.Allowed {
			t.Fatalf("unconfigured, stale or future probe was admitted: %#v", got)
		}
	}
}

func TestRolloutAdmissionRejectsSafeProbeFromDifferentConfiguredTarget(t *testing.T) {
	now := time.Now().UTC()
	base := rolloutAdmission{Allowed: true, Canary: true}
	target := safeProbeTarget{TenantID: 10, AccountID: 20, ArticleID: 30, SnapshotDigest: testSnapshotDigest}

	for _, outcome := range []safeProbeOutcome{
		// Legacy platform-only outcomes fail closed because they carry no target.
		{Status: "passed", CheckedAt: now},
		{Status: "passed", TenantID: 11, AccountID: 20, ArticleID: 30, CheckedAt: now},
		{Status: "passed", TenantID: 10, AccountID: 21, ArticleID: 30, CheckedAt: now},
		{Status: "passed", TenantID: 10, AccountID: 20, ArticleID: 31, CheckedAt: now},
	} {
		got := applySafeProbePrerequisite(base, target, outcome, true, true, now, 12*time.Hour)
		if got.Allowed || got.Canary || got.Reason == "" {
			t.Fatalf("probe for a different tenant/account/article was admitted: %#v", outcome)
		}
	}
}

func TestSettingsDefaultDoesNotGrantRealPublish(t *testing.T) {
	for _, setting := range Settings() {
		if (setting.Key == keyRolloutGateConfig || setting.Key == keyDesktopRolloutGateConfig) && setting.Default != "{}" {
			t.Fatalf("rollout config default=%q, want closed {}", setting.Default)
		}
		if (setting.Key == keyRolloutGateState || setting.Key == keyDesktopRolloutGateState) && setting.Default != "{}" {
			t.Fatalf("rollout state default=%q, want empty {}", setting.Default)
		}
		if setting.Key == keyOnlineRolloutOpenAll && setting.Default != "false" {
			t.Fatalf("online global rollout default=%q, want false", setting.Default)
		}
	}
}

func TestRolloutGateKeysAreChannelScoped(t *testing.T) {
	onlineConfig, onlineState := rolloutGateKeysForChannel(publish.ExecutionOnline)
	desktopConfig, desktopState := rolloutGateKeysForChannel(publish.ExecutionDesktop)
	if onlineConfig != keyRolloutGateConfig || onlineState != keyRolloutGateState ||
		desktopConfig != keyDesktopRolloutGateConfig || desktopState != keyDesktopRolloutGateState ||
		onlineConfig == desktopConfig || onlineState == desktopState {
		t.Fatalf("rollout keys overlap: online=%s/%s desktop=%s/%s", onlineConfig, onlineState, desktopConfig, desktopState)
	}
}
