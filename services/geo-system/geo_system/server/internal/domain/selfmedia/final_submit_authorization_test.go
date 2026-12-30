package selfmedia

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestCheckpointIdentityQueryIncludesExecutionChannel(t *testing.T) {
	conn, err := sql.Open("mysql", "test:test@tcp(127.0.0.1:1)/test?parseTime=true")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{
		Conn:                      conn,
		SkipInitializeWithVersion: true,
	}), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	var rec publish.Record
	stmt := checkpointIdentityQuery(db, 34).First(&rec).Statement
	if !strings.Contains(stmt.SQL.String(), "execution_channel") {
		t.Fatalf("checkpoint identity query omits execution_channel: %s", stmt.SQL.String())
	}
}

func validFinalSubmitAuthorizationFixture(now time.Time) (publish.Record, finalSubmitAuthorizationSnapshot) {
	rec := publish.Record{
		ID: 34, TenantID: 1, AccountID: 12, ArticleID: 56, PlatformCode: "toutiao",
		DeclareAIGenerated: true, ExecutionChannel: publish.ExecutionOnline,
	}
	target := safeProbeTarget{
		TenantID: rec.TenantID, AccountID: rec.AccountID, ArticleID: rec.ArticleID,
		DeclareAI: rec.DeclareAIGenerated, SnapshotDigest: testSnapshotDigest,
	}
	return rec, finalSubmitAuthorizationSnapshot{
		Config: rolloutPlatformConfig{
			Phase: rolloutPhaseCanary, CanaryAccountID: rec.AccountID, CanaryRecordID: rec.ID,
		},
		Configured: true, ProbeTarget: target, CurrentProbeTarget: target,
		ProbeOutcome: safeProbeOutcome{
			Status: "passed", TenantID: target.TenantID, AccountID: target.AccountID,
			ArticleID: target.ArticleID, DeclareAI: target.DeclareAI,
			SnapshotDigest: target.SnapshotDigest, CheckedAt: now,
		},
		ProbeFound: true, CurrentRecordDigest: testSnapshotDigest,
		CheckpointDigest: testSnapshotDigest, ProbeBootAt: now.Add(-time.Minute),
		Now: now, ProbeMaxAge: 12 * time.Hour,
	}
}

func TestFinalSubmitRevalidationStopsCanaryWhenPhaseChangesAfterAdmission(t *testing.T) {
	now := time.Now().UTC()
	rec, snap := validFinalSubmitAuthorizationFixture(now)
	if err := validateFinalSubmitAuthorization(rec, snap); err != nil {
		t.Fatalf("valid checkpoint denied: %v", err)
	}

	// Simulate the operator disabling rollout after processOne admitted the
	// record but before the publisher requested its irreversible checkpoint.
	snap.Config.Phase = rolloutPhaseDisabled
	if err := validateFinalSubmitAuthorization(rec, snap); !errors.Is(err, platform.ErrContentRejected) {
		t.Fatalf("disabled-at-checkpoint error=%v, want safe content rejection", err)
	}
}

func TestFinalSubmitRevalidationBindsCanaryToCurrentProbeAndPublishSnapshots(t *testing.T) {
	now := time.Now().UTC()
	rec, snap := validFinalSubmitAuthorizationFixture(now)

	t.Run("article_or_credentials_changed", func(t *testing.T) {
		changed := snap
		changed.CurrentRecordDigest = strings.Repeat("b", 64)
		if err := validateFinalSubmitAuthorization(rec, changed); !errors.Is(err, platform.ErrContentRejected) {
			t.Fatalf("changed publish snapshot error=%v", err)
		}
	})

	t.Run("canary_no_longer_matches_probe_target", func(t *testing.T) {
		changed := snap
		changed.CurrentProbeTarget.ArticleID++
		if err := validateFinalSubmitAuthorization(rec, changed); !errors.Is(err, platform.ErrContentRejected) {
			t.Fatalf("changed probe target error=%v", err)
		}
	})

	t.Run("probe_failed_while_browser_was_open", func(t *testing.T) {
		changed := snap
		changed.ProbeFailure = true
		if err := validateFinalSubmitAuthorization(rec, changed); !errors.Is(err, platform.ErrContentRejected) {
			t.Fatalf("concurrent probe failure error=%v", err)
		}
	})
}

func TestManualOpenFinalSubmitStillRequiresCurrentAuthorizationAndSnapshot(t *testing.T) {
	now := time.Now().UTC()
	rec, snap := validFinalSubmitAuthorizationFixture(now)
	snap.Config = rolloutPlatformConfig{Phase: rolloutPhaseManualOpen, ManualReview: true, ApprovedAt: now.Add(-time.Minute)}
	snap.ProbeTarget = safeProbeTarget{}
	snap.CurrentProbeTarget = safeProbeTarget{}
	snap.ProbeOutcome = safeProbeOutcome{}
	snap.ProbeFound = false
	if err := validateFinalSubmitAuthorization(rec, snap); err != nil {
		t.Fatalf("explicit manual release denied at checkpoint: %v", err)
	}
	desktop := rec
	desktop.ExecutionChannel = publish.ExecutionDesktop
	if err := validateFinalSubmitAuthorization(desktop, snap); !errors.Is(err, platform.ErrContentRejected) {
		t.Fatalf("manual release admitted desktop checkpoint: %v", err)
	}
	for name, change := range map[string]func(*finalSubmitAuthorizationSnapshot){
		"disabled_after_admission": func(s *finalSubmitAuthorizationSnapshot) { s.Config.Phase = rolloutPhaseDisabled },
		"approval_removed":         func(s *finalSubmitAuthorizationSnapshot) { s.Config.ApprovedAt = time.Time{} },
		"manual_ack_removed":       func(s *finalSubmitAuthorizationSnapshot) { s.Config.ManualReview = false },
		"content_changed":          func(s *finalSubmitAuthorizationSnapshot) { s.CurrentRecordDigest = strings.Repeat("b", 64) },
		"known_failed_probe": func(s *finalSubmitAuthorizationSnapshot) {
			s.ProbeFound = true
			s.ProbeOutcome.Status = "failed"
		},
		"probe_failed_in_memory": func(s *finalSubmitAuthorizationSnapshot) { s.ProbeFailure = true },
	} {
		t.Run(name, func(t *testing.T) {
			changed := snap
			change(&changed)
			if err := validateFinalSubmitAuthorization(rec, changed); !errors.Is(err, platform.ErrContentRejected) {
				t.Fatalf("unsafe manual checkpoint was admitted: %v", err)
			}
		})
	}
}

func TestOnlineGlobalFinalSubmitRequiresLiveSwitchAndAllExistingProtections(t *testing.T) {
	now := time.Now().UTC()
	rec, snap := validFinalSubmitAuthorizationFixture(now)
	snap.OnlineGlobalGranted = true
	snap.OnlineGlobalEnabled = true
	snap.Config = rolloutPlatformConfig{Phase: rolloutPhaseCanary, CanaryAccountID: 999, CanaryRecordID: 999}
	snap.State = rolloutPlatformState{Status: rolloutStateFailed}
	snap.ProbeFound = false
	if err := validateFinalSubmitAuthorization(rec, snap); err != nil {
		t.Fatalf("online global release should bypass failed platform rollout: %v", err)
	}
	for name, change := range map[string]func(*publish.Record, *finalSubmitAuthorizationSnapshot){
		"switch_revoked": func(_ *publish.Record, s *finalSubmitAuthorizationSnapshot) { s.OnlineGlobalEnabled = false },
		"desktop": func(r *publish.Record, _ *finalSubmitAuthorizationSnapshot) {
			r.ExecutionChannel = publish.ExecutionDesktop
		},
		"known_failed_probe": func(_ *publish.Record, s *finalSubmitAuthorizationSnapshot) {
			s.ProbeFound = true
			s.ProbeOutcome.Status = "failed"
		},
		"in_memory_failed_probe": func(_ *publish.Record, s *finalSubmitAuthorizationSnapshot) { s.ProbeFailure = true },
		"changed_article_or_account": func(_ *publish.Record, s *finalSubmitAuthorizationSnapshot) {
			s.CurrentRecordDigest = strings.Repeat("b", 64)
		},
		"missing_checkpoint_digest": func(_ *publish.Record, s *finalSubmitAuthorizationSnapshot) { s.CheckpointDigest = "" },
	} {
		t.Run(name, func(t *testing.T) {
			changedRec, changedSnap := rec, snap
			change(&changedRec, &changedSnap)
			if err := validateFinalSubmitAuthorization(changedRec, changedSnap); !errors.Is(err, platform.ErrContentRejected) {
				t.Fatalf("unsafe online global checkpoint was admitted: %v", err)
			}
		})
	}
}

func TestOnlineGlobalSwitchIsDefaultClosedAndStrict(t *testing.T) {
	for raw, want := range map[string]bool{"": false, "false": false, "true": true, " true ": true} {
		got, err := decodeOnlineRolloutOpenAll(raw)
		if err != nil || got != want {
			t.Fatalf("switch %q: got %v, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"1", "TRUE", "null", "yes"} {
		if _, err := decodeOnlineRolloutOpenAll(raw); err == nil {
			t.Fatalf("malformed switch %q was accepted", raw)
		}
	}
}

func TestLegacyAcceptanceRealSubmitIsFailClosedBeforeDependencies(t *testing.T) {
	svc := &Service{}
	result, err := svc.AcceptancePublishAccount(t.Context(), AcceptancePublishInput{
		TenantID: 1, UserID: 2, AccountID: 3, ArticleID: 4,
	})
	if result != nil || !errors.Is(err, ErrPlatformDisabled) {
		t.Fatalf("legacy acceptance result=%#v err=%v, want explicit disabled error", result, err)
	}
}
