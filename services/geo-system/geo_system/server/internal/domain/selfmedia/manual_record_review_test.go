package selfmedia

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestManualReviewEligibilityAndProtection(t *testing.T) {
	now := time.Now()
	rec := publish.Record{Status: publish.StatusUnknown, ErrorCode: "submit_result_unknown", FinalSubmitStartedAt: &now}
	oldToken := ManualReviewToken(rec)
	rec.Extra = json.RawMessage(`{"verification":{"stage":"manual_required"}}`)
	if ManualReviewToken(rec) == oldToken {
		t.Fatal("verification changes within the same timestamp must invalidate review")
	}
	ex := recordExtra{Kind: "selfmedia", Verification: &unknownVerificationProgress{Stage: "manual_required"}}
	if !manualReviewEligible(rec, ex) {
		t.Fatal("manual unknown should be reviewable")
	}
	ex.Verification.Stage = "auto_checking"
	if manualReviewEligible(rec, ex) {
		t.Fatal("automatic verification is still running")
	}
	ex.Verification.Stage = "manual_required"
	ex.Acceptance = true
	if manualReviewEligible(rec, ex) {
		t.Fatal("one-time acceptance must remain locked")
	}
	ex.Acceptance = false
	rec.Status = publish.StatusFailed
	rec.ErrorCode = "platform_response_lost"
	if !manualReviewEligible(rec, ex) {
		t.Fatal("protected failed record should be reviewable regardless of error code")
	}
	rec.PublishedAt = &now
	if manualReviewEligible(rec, ex) {
		t.Fatal("publication timestamp is a receipt and must block failure review")
	}
	rec.PublishedAt = nil
	rec.ErrorCode = "verification_revoked"
	if manualReviewEligible(rec, ex) {
		t.Fatal("admin revocation must not be tenant-reviewed")
	}
	rec.ErrorCode = "manual_review_failed"
	rec.Status = publish.StatusFailed
	ex.ManualReview = &manualRecordReview{ID: 3, Outcome: "failed"}
	rec.FinalSubmitStartedAt = nil // legacy rows may have no checkpoint column
	rec.Extra, _ = json.Marshal(ex)
	if !RecordHasFinalSubmitEvidence(rec) {
		t.Fatal("manual failure must remain protected before retry")
	}
}

func TestHistoricalPreSubmitReviewCandidateRequiresSafeCurrentAttempt(t *testing.T) {
	extra := recordExtra{Kind: "selfmedia", RetrySafety: retrySafetySafeBeforeSubmit}
	raw, _ := json.Marshal(extra)
	rec := publish.Record{ExecutionChannel: publish.ExecutionOnline, Status: publish.StatusFailed,
		ErrorCode: "platform_down", ManualAttemptNo: 1, Extra: raw}
	if !historicalPreSubmitReviewCandidate(rec, extra) {
		t.Fatal("safe online attempt should be eligible for audit-chain validation")
	}
	for name, mutate := range map[string]func(*publish.Record){
		"first attempt": func(r *publish.Record) { r.ManualAttemptNo = 0 },
		"desktop":       func(r *publish.Record) { r.ExecutionChannel = publish.ExecutionDesktop },
		"unknown error": func(r *publish.Record) { r.ErrorCode = "unknown" },
		"receipt":       func(r *publish.Record) { r.PlatformPostID = "post" },
	} {
		t.Run(name, func(t *testing.T) {
			changed := rec
			mutate(&changed)
			if historicalPreSubmitReviewCandidate(changed, extra) {
				t.Fatal("unsafe attempt was eligible")
			}
		})
	}
}

func TestOnlineManualRetryRoundsIntegration(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("GEO_TEST_MYSQL_DSN not set")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	seed := time.Now().UnixNano() & 0x1fffffffffffffff
	checkpoint := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	extra, _ := json.Marshal(recordExtra{Kind: "selfmedia"})
	rec := publish.Record{ID: seed, TenantID: seed + 1, ArticleID: seed + 2, AccountID: seed + 3,
		PlatformCode: "sohu", Mode: publish.ModeManual, ExecutionChannel: publish.ExecutionOnline,
		Status: publish.StatusUnknown, ErrorCode: "submit_result_unknown", FinalSubmitStartedAt: &checkpoint, Extra: extra}
	if err := db.Table("organizations").Create(map[string]any{"id": rec.TenantID, "name": fmt.Sprintf("mr-%d", rec.TenantID),
		"display_name": "测试企业", "description": "", "org_type": "enterprise", "parent_agent_id": 0, "status": 1}).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Table("organizations").Where("id = ?", rec.TenantID).Delete(map[string]any{}) })
	if err := db.Table("articles").Create(map[string]any{"id": rec.ArticleID, "tenant_id": rec.TenantID,
		"title": "测试", "content": "正文", "content_md": "正文", "prompt_snapshot": "测试", "status": "approved"}).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Table("articles").Where("id = ?", rec.ArticleID).Delete(map[string]any{}) })
	if err := db.Create(&rec).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Where("record_id = ?", rec.ID).Delete(&ManualRecordEvent{})
		db.Delete(&publish.Record{}, rec.ID)
	})
	if err := db.First(&rec, rec.ID).Error; err != nil {
		t.Fatal(err)
	}
	svc := &Service{db: db}
	firstToken := ManualReviewToken(rec)
	if err := svc.ManualReviewRecordWithEvidence(rec.TenantID+1, rec.ID, 9, "failed", firstToken,
		ManualReviewEvidence{DuplicatePublishRiskConfirmed: true}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant review: %v", err)
	}
	if err := svc.ManualReviewRecordWithEvidence(rec.TenantID, rec.ID, 9, "failed", firstToken,
		ManualReviewEvidence{DuplicatePublishRiskConfirmed: true}); err != nil {
		t.Fatalf("confirmed failure review: %v", err)
	}
	if err := db.First(&rec, rec.ID).Error; err != nil {
		t.Fatal(err)
	}
	var state recordExtra
	if json.Unmarshal(rec.Extra, &state) != nil || state.ManualReview == nil ||
		rec.Status != publish.StatusFailed || rec.FinalSubmitStartedAt == nil {
		t.Fatalf("failure review lost checkpoint: status=%s checkpoint=%v", rec.Status, rec.FinalSubmitStartedAt)
	}
	reviewID := state.ManualReview.ID
	if err := svc.RetryRecord(rec.TenantID, rec.ID); !errors.Is(err, ErrFinalSubmitProtected) {
		t.Fatalf("ordinary retry bypassed checkpoint: %v", err)
	}
	if err := svc.DeleteRecord(rec.TenantID, rec.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete bypassed checkpoint: %v", err)
	}
	retryToken := ManualReviewToken(rec)
	if err := svc.ManualRetryRecord(rec.TenantID+1, rec.ID, 9, reviewID, retryToken, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant retry: %v", err)
	}
	if err := svc.ManualRetryRecord(rec.TenantID, rec.ID, 9, reviewID, retryToken, false); !errors.Is(err, ErrManualRiskConfirmationRequired) {
		t.Fatalf("retry without second confirmation: %v", err)
	}
	if err := svc.ManualRetryRecord(rec.TenantID, rec.ID, 9, reviewID+1, retryToken, true); !errors.Is(err, ErrManualRetryUnavailable) {
		t.Fatalf("wrong review number: %v", err)
	}
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- svc.ManualRetryRecord(rec.TenantID, rec.ID, 9, reviewID, retryToken, true)
		}()
	}
	wg.Wait()
	close(results)
	success, stale := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else if errors.Is(err, ErrManualRecordStale) {
			stale++
		} else {
			t.Fatalf("concurrent retry: %v", err)
		}
	}
	if success != 1 || stale != 1 {
		t.Fatalf("concurrent retry results: success=%d stale=%d", success, stale)
	}
	var events []ManualRecordEvent
	if err := db.Where("record_id = ?", rec.ID).Order("id").Find(&events).Error; err != nil || len(events) != 2 {
		t.Fatalf("audit event count=%d err=%v", len(events), err)
	}
	for _, event := range events {
		var snapshot map[string]json.RawMessage
		if json.Unmarshal(event.RecordSnapshot, &snapshot) != nil ||
			string(snapshot["duplicate_publish_risk_confirmed"]) != "true" ||
			!event.HadFinalSubmitEvidence {
			t.Fatalf("risk/checkpoint audit missing for %s", event.Action)
		}
	}
	var afterRetry publish.Record
	if err := db.First(&afterRetry, rec.ID).Error; err != nil {
		t.Fatal(err)
	}
	rec = afterRetry
	if rec.Status != publish.StatusPending || rec.FinalSubmitStartedAt != nil || rec.ManualAttemptNo != 1 {
		t.Fatalf("retry state=%s checkpoint=%v attempt=%d", rec.Status, rec.FinalSubmitStartedAt, rec.ManualAttemptNo)
	}
	if err := svc.DeleteRecord(rec.TenantID, rec.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete bypassed historical audit: %v", err)
	}
	if err := db.Model(&publish.Record{}).Where("id = ?", rec.ID).Updates(map[string]any{
		"status": publish.StatusFailed, "error_code": "platform_down",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.RetryRecord(rec.TenantID, rec.ID); !errors.Is(err, ErrFinalSubmitProtected) {
		t.Fatalf("ordinary retry bypassed historical audit: %v", err)
	}
	nextCheckpoint := time.Now().UTC().Truncate(time.Second)
	if err := db.Model(&publish.Record{}).Where("id = ?", rec.ID).Updates(map[string]any{
		"status": publish.StatusUnknown, "error_code": "submit_result_unknown",
		"final_submit_started_at": nextCheckpoint,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&rec, rec.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.ManualRetryRecord(rec.TenantID, rec.ID, 9, reviewID, ManualReviewToken(rec), true); !errors.Is(err, ErrManualRetryUnavailable) {
		t.Fatalf("previous review reused: %v", err)
	}
	if err := svc.ManualReviewRecordWithEvidence(rec.TenantID, rec.ID, 9, "failed", ManualReviewToken(rec),
		ManualReviewEvidence{DuplicatePublishRiskConfirmed: true}); err != nil {
		t.Fatalf("second review: %v", err)
	}
	if err := db.First(&rec, rec.ID).Error; err != nil {
		t.Fatal(err)
	}
	if json.Unmarshal(rec.Extra, &state) != nil || state.ManualReview == nil || state.ManualReview.ID == reviewID {
		t.Fatal("second review number missing")
	}
	if err := svc.ManualRetryRecord(rec.TenantID, rec.ID, 9, state.ManualReview.ID, ManualReviewToken(rec), true); err != nil {
		t.Fatalf("second round retry: %v", err)
	}
}

func TestProtectedOnlineFinalSubmit(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name string
		rec  publish.Record
		want bool
	}{
		{"online checkpoint", publish.Record{ExecutionChannel: publish.ExecutionOnline, FinalSubmitStartedAt: &now}, true},
		{"online historical submit state", publish.Record{ExecutionChannel: publish.ExecutionOnline, Extra: []byte(`{"submit_state":"final_submit_started"}`)}, true},
		{"online legacy manual failure", publish.Record{ExecutionChannel: publish.ExecutionOnline, Extra: []byte(`{"manual_review":{"outcome":"failed"}}`)}, true},
		{"online pre-submit", publish.Record{ExecutionChannel: publish.ExecutionOnline}, false},
		{"desktop checkpoint", publish.Record{ExecutionChannel: publish.ExecutionDesktop, FinalSubmitStartedAt: &now}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := protectedOnlineFinalSubmit(tc.rec); got != tc.want {
				t.Fatalf("protectedOnlineFinalSubmit = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestOnlinePreSubmitAfterManualRetryIntegration(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("GEO_TEST_MYSQL_DSN not set")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	seed := time.Now().UnixNano() & 0x1fffffffffffffff
	checkpoint := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	extra, _ := json.Marshal(recordExtra{Kind: "selfmedia"})
	rec := publish.Record{ID: seed, TenantID: seed + 1, ArticleID: seed + 2, AccountID: seed + 3,
		PlatformCode: "sohu", Mode: publish.ModeManual, ExecutionChannel: publish.ExecutionOnline,
		Status: publish.StatusUnknown, ErrorCode: "submit_result_unknown", FinalSubmitStartedAt: &checkpoint, Extra: extra}
	if err := db.Table("organizations").Create(map[string]any{"id": rec.TenantID, "name": fmt.Sprintf("mr-%d", rec.TenantID),
		"display_name": "测试企业", "description": "", "org_type": "enterprise", "parent_agent_id": 0, "status": 1}).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Table("organizations").Where("id = ?", rec.TenantID).Delete(map[string]any{}) })
	if err := db.Table("articles").Create(map[string]any{"id": rec.ArticleID, "tenant_id": rec.TenantID,
		"title": "测试", "content": "正文", "content_md": "正文", "prompt_snapshot": "测试", "status": "approved"}).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Table("articles").Where("id = ?", rec.ArticleID).Delete(map[string]any{}) })
	if err := db.Create(&rec).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Where("record_id = ?", rec.ID).Delete(&ManualRecordEvent{})
		db.Delete(&publish.Record{}, rec.ID)
	})
	svc := &Service{db: db}
	var current publish.Record
	if err := db.First(&current, rec.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.ManualReviewRecordWithEvidence(rec.TenantID, rec.ID, 9, "failed", ManualReviewToken(current),
		ManualReviewEvidence{DuplicatePublishRiskConfirmed: true}); err != nil {
		t.Fatal(err)
	}
	current = publish.Record{}
	if err := db.First(&current, rec.ID).Error; err != nil {
		t.Fatal(err)
	}
	var state recordExtra
	if json.Unmarshal(current.Extra, &state) != nil || state.ManualReview == nil {
		t.Fatal("first review missing")
	}
	if err := svc.ManualRetryRecord(rec.TenantID, rec.ID, 9, state.ManualReview.ID, ManualReviewToken(current), true); err != nil {
		t.Fatal(err)
	}
	for round := 1; round <= 2; round++ {
		current = publish.Record{}
		if err := db.First(&current, rec.ID).Error; err != nil {
			t.Fatal(err)
		}
		if current.Status != publish.StatusPending || current.FinalSubmitStartedAt != nil || current.ManualAttemptNo != uint32(round) {
			t.Fatalf("round %d queued state=%s checkpoint=%v attempt=%d", round, current.Status, current.FinalSubmitStartedAt, current.ManualAttemptNo)
		}
		safeExtra, _ := json.Marshal(recordExtra{Kind: "selfmedia", RetrySafety: retrySafetySafeBeforeSubmit})
		if err := db.Model(&publish.Record{}).Where("id = ?", rec.ID).Updates(map[string]any{
			"status": publish.StatusFailed, "error_code": "platform_down", "extra": safeExtra,
		}).Error; err != nil {
			t.Fatal(err)
		}
		current = publish.Record{}
		if err := db.First(&current, rec.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := svc.RetryRecord(rec.TenantID, rec.ID); !errors.Is(err, ErrFinalSubmitProtected) {
			t.Fatalf("round %d ordinary retry bypassed history: %v", round, err)
		}
		actions, err := svc.ManualReviewActionsForRecord(current)
		if err != nil || !actions.CanReview || actions.ReviewKind != manualReviewKindPreSubmitAfterRetry {
			t.Fatalf("round %d review actions=%+v err=%v", round, actions, err)
		}
		token := ManualReviewToken(current)
		if err := svc.ManualReviewRecordWithEvidence(rec.TenantID, rec.ID, 9, "success", token,
			ManualReviewEvidence{}); !errors.Is(err, ErrManualReviewUnavailable) {
			t.Fatalf("round %d pre-submit success accepted: %v", round, err)
		}
		if err := svc.ManualReviewRecordWithEvidence(rec.TenantID, rec.ID, 9, "failed", token,
			ManualReviewEvidence{}); !errors.Is(err, ErrManualRiskConfirmationRequired) {
			t.Fatalf("round %d failure without risk confirmation: %v", round, err)
		}
		if err := svc.ManualReviewRecordWithEvidence(rec.TenantID, rec.ID, 9, "failed", token,
			ManualReviewEvidence{DuplicatePublishRiskConfirmed: true}); err != nil {
			t.Fatalf("round %d review: %v", round, err)
		}
		current = publish.Record{}
		if err := db.First(&current, rec.ID).Error; err != nil {
			t.Fatal(err)
		}
		if json.Unmarshal(current.Extra, &state) != nil || state.ManualReview == nil ||
			current.FinalSubmitStartedAt != nil {
			t.Fatalf("round %d review state invalid", round)
		}
		var event ManualRecordEvent
		if err := db.First(&event, state.ManualReview.ID).Error; err != nil {
			t.Fatal(err)
		}
		if event.HadFinalSubmitEvidence {
			t.Fatalf("round %d pre-submit review fabricated checkpoint", round)
		}
		if err := svc.ManualRetryRecord(rec.TenantID, rec.ID, 9, state.ManualReview.ID,
			ManualReviewToken(current), true); err != nil {
			t.Fatalf("round %d retry: %v", round, err)
		}
		var retryEvent ManualRecordEvent
		if err := db.Where("tenant_id = ? AND record_id = ? AND action = ? AND attempt_no = ?",
			rec.TenantID, rec.ID, "retry", round).Take(&retryEvent).Error; err != nil {
			t.Fatal(err)
		}
		if retryEvent.HadFinalSubmitEvidence || retryEvent.ReviewID != state.ManualReview.ID {
			t.Fatalf("round %d retry audit incorrectly claims final submission", round)
		}
	}
	orphanExtra, _ := json.Marshal(recordExtra{Kind: "selfmedia", RetrySafety: retrySafetySafeBeforeSubmit})
	orphan := publish.Record{ID: seed + 10, TenantID: rec.TenantID, ArticleID: rec.ArticleID, AccountID: seed + 11,
		PlatformCode: "sohu", Mode: publish.ModeManual, ExecutionChannel: publish.ExecutionOnline,
		Status: publish.StatusFailed, ErrorCode: "platform_down", ManualAttemptNo: 1, Extra: orphanExtra}
	if err := db.Create(&orphan).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Delete(&publish.Record{}, orphan.ID) })
	orphanID := orphan.ID
	orphan = publish.Record{}
	if err := db.First(&orphan, orphanID).Error; err != nil {
		t.Fatal(err)
	}
	actions, err := svc.ManualReviewActionsForRecord(orphan)
	if err != nil || actions.CanReview || actions.ReviewBlockReason != "review_evidence_missing" {
		t.Fatalf("missing parent audit actions=%+v err=%v", actions, err)
	}
	if err := svc.ManualReviewRecordWithEvidence(orphan.TenantID, orphan.ID, 9, "failed", ManualReviewToken(orphan),
		ManualReviewEvidence{DuplicatePublishRiskConfirmed: true}); !errors.Is(err, ErrManualReviewEvidenceMissing) {
		t.Fatalf("missing parent audit review: %v", err)
	}
}

func TestDesktopManualSuccessWithoutPublicURL(t *testing.T) {
	checkpoint := time.Now().UTC().Add(-time.Minute)
	for _, platform := range []string{"sohu", "jianshu", "baijiahao", "csdn", "toutiao"} {
		for _, status := range []string{"pending_review", "published", "review_rejected"} {
			t.Run(platform+"/"+status, func(t *testing.T) {
				rec := publish.Record{PlatformCode: platform, ExecutionChannel: publish.ExecutionDesktop,
					FinalSubmitStartedAt: &checkpoint}
				evidence := ManualReviewEvidence{PlatformReviewStatus: status,
					PlatformObservedAt: checkpoint.Add(time.Second), ExactAccountArticleVerified: true}
				if err := validateDesktopManualReviewReceipt(rec, evidence, time.Now().UTC()); err != nil {
					t.Fatalf("verified status without URL was rejected: %v", err)
				}
				evidence.ExactAccountArticleVerified = false
				if err := validateDesktopManualReviewReceipt(rec, evidence, time.Now().UTC()); !errors.Is(err, ErrManualReviewConflict) {
					t.Fatalf("unverified account/article was accepted: %v", err)
				}
				evidence.ExactAccountArticleVerified = true
				evidence.PlatformObservedAt = checkpoint.Add(-time.Second)
				if err := validateDesktopManualReviewReceipt(rec, evidence, time.Now().UTC()); !errors.Is(err, ErrManualReviewConflict) {
					t.Fatalf("pre-submit observation was accepted: %v", err)
				}
			})
		}
	}
}

func TestOnlineManualReviewRejectsFailureBeforeWritingEvent(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	checkpoint := time.Now().UTC().Truncate(time.Second)
	extra, _ := json.Marshal(recordExtra{Kind: "selfmedia"})
	rec := publish.Record{ID: 42, TenantID: 7, PlatformCode: "zhihu", ExecutionChannel: publish.ExecutionOnline,
		Status: publish.StatusUnknown, ErrorCode: "submit_result_unknown", FinalSubmitStartedAt: &checkpoint, Extra: extra}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM `publish_records`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "platform_code", "execution_channel",
			"status", "error_code", "final_submit_started_at", "extra"}).
			AddRow(rec.ID, rec.TenantID, rec.PlatformCode, rec.ExecutionChannel,
				rec.Status, rec.ErrorCode, checkpoint, extra))
	mock.ExpectRollback()
	if err := svc.ManualReviewRecord(rec.TenantID, rec.ID, 9, "failed", ManualReviewToken(rec)); !errors.Is(err, ErrManualRiskConfirmationRequired) {
		t.Fatalf("online manual failure = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestOnlineLegacyManualFailureCannotRequeue(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	checkpoint := time.Now().UTC().Truncate(time.Second)
	extra, _ := json.Marshal(recordExtra{Kind: "selfmedia", ManualReview: &manualRecordReview{ID: 17, Outcome: "failed"}})
	rec := publish.Record{ID: 42, TenantID: 7, PlatformCode: "zhihu", ExecutionChannel: publish.ExecutionOnline,
		Status: publish.StatusFailed, ErrorCode: "manual_review_failed", FinalSubmitStartedAt: &checkpoint, Extra: extra}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM `publish_records`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "platform_code", "execution_channel",
			"status", "error_code", "final_submit_started_at", "extra"}).
			AddRow(rec.ID, rec.TenantID, rec.PlatformCode, rec.ExecutionChannel,
				rec.Status, rec.ErrorCode, checkpoint, extra))
	mock.ExpectQuery("SELECT .* FROM `selfmedia_manual_record_events`").
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectRollback()
	if err := svc.ManualRetryRecord(rec.TenantID, rec.ID, 9, 17, ManualReviewToken(rec), true); !errors.Is(err, ErrManualReviewEvidenceMissing) {
		t.Fatalf("legacy online manual retry = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestFailedReviewEventRequiresDurableMatchingEvidence(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	checkpoint := time.Now().UTC().Truncate(time.Second)
	rec := publish.Record{ID: 42, TenantID: 7, ManualAttemptNo: 2, FinalSubmitStartedAt: &checkpoint}
	snapshot, _ := json.Marshal(rec)
	columns := []string{"id", "tenant_id", "record_id", "attempt_no", "action", "had_final_submit_evidence", "record_snapshot"}
	mock.ExpectQuery("SELECT .* FROM `selfmedia_manual_record_events`").
		WillReturnRows(sqlmock.NewRows(columns).AddRow(19, 7, 42, 2, "failed", true, snapshot))
	if err := failedReviewEvent(svc.db, rec, 19); err != nil {
		t.Fatalf("matching review event rejected: %v", err)
	}
	wrong := rec
	wrong.ID = 43
	wrongSnapshot, _ := json.Marshal(wrong)
	mock.ExpectQuery("SELECT .* FROM `selfmedia_manual_record_events`").
		WillReturnRows(sqlmock.NewRows(columns).AddRow(19, 7, 42, 2, "failed", true, wrongSnapshot))
	if err := failedReviewEvent(svc.db, rec, 19); !errors.Is(err, ErrManualReviewEvidenceMissing) {
		t.Fatalf("mismatched snapshot accepted: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

type onlineRetryExtra struct{}

func (onlineRetryExtra) Match(value driver.Value) bool {
	raw, ok := value.([]byte)
	var extra recordExtra
	return ok && json.Unmarshal(raw, &extra) == nil && extra.AllowManualIntervention &&
		extra.CurrentStep == "排队中" && extra.ManualReview == nil && extra.SubmitState == ""
}

func TestSafeBeforeSubmitOrdinaryRetryEnqueuesOffline(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	extra, _ := json.Marshal(recordExtra{Kind: "selfmedia", RetrySafety: retrySafetySafeBeforeSubmit})
	rec := publish.Record{ID: 42, TenantID: 7, PlatformCode: "zhihu", ExecutionChannel: publish.ExecutionOnline,
		Status: publish.StatusFailed, ErrorCode: "platform_down", Extra: extra}
	mock.ExpectQuery("SELECT count\\(\\*\\) FROM `selfmedia_acceptance_attempts`").
		WillReturnRows(sqlmock.NewRows([]string{"count(*)"}).AddRow(0))
	mock.ExpectQuery("SELECT .* FROM `publish_records`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "platform_code", "execution_channel",
			"status", "error_code", "final_submit_started_at", "extra"}).
			AddRow(rec.ID, rec.TenantID, rec.PlatformCode, rec.ExecutionChannel,
				rec.Status, rec.ErrorCode, nil, extra))
	expectPoolPolicy(mock, 0, 0)
	mock.ExpectQuery("SELECT count\\(\\*\\) FROM `selfmedia_manual_record_events`").
		WillReturnRows(sqlmock.NewRows([]string{"count(*)"}).AddRow(0))
	mock.ExpectBegin()
	updateArgs := []driver.Value{
		"", "agent", "", "排队中", "", "", "", 0, "", onlineRetryExtra{},
		nil, nil, nil, "", 0, nil, "", publish.StatusPending, sqlmock.AnyArg(),
		rec.ID, rec.TenantID,
	}
	for _, code := range AllCodes() {
		updateArgs = append(updateArgs, code)
	}
	updateArgs = append(updateArgs, publish.StatusFailed)
	mock.ExpectExec("UPDATE `publish_records` SET .*`final_submit_started_at`=\\?.*`status`=\\?").
		WithArgs(updateArgs...).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	if err := svc.RetryRecord(rec.TenantID, rec.ID); err != nil {
		t.Fatalf("safe before-submit retry = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestManualRetryEnablesOnlineIntervention(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	now := time.Now().UTC().Truncate(time.Second)
	extra, _ := json.Marshal(recordExtra{Kind: "selfmedia", SubmitState: submitStateFinalStarted, ManualReview: &manualRecordReview{ID: 17, Outcome: "failed"}})
	rec := publish.Record{ID: 42, TenantID: 7, ArticleID: 11, PlatformCode: "zhihu", ExecutionChannel: publish.ExecutionOnline,
		Status: publish.StatusFailed, ErrorCode: "manual_review_failed", FinalSubmitStartedAt: &now, Extra: extra,
		ControlMode: "manual", ManualInterventionAt: &now}
	snapshot, _ := json.Marshal(rec)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM `publish_records`.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{
		"id", "tenant_id", "article_id", "platform_code", "execution_channel", "status", "error_code", "final_submit_started_at", "extra", "control_mode", "manual_intervention_at",
	}).AddRow(rec.ID, rec.TenantID, rec.ArticleID, rec.PlatformCode, rec.ExecutionChannel, rec.Status, rec.ErrorCode, now, extra, "manual", now))
	mock.ExpectQuery("SELECT .* FROM `selfmedia_manual_record_events`").WillReturnRows(sqlmock.NewRows([]string{"had_final_submit_evidence", "record_snapshot"}).AddRow(true, snapshot))
	mock.ExpectQuery("SELECT .* FROM `selfmedia_manual_record_events`").WillReturnRows(sqlmock.NewRows([]string{"had_final_submit_evidence"}).AddRow(true))
	mock.ExpectQuery("SELECT count.* FROM `selfmedia_manual_record_events`").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery("SELECT count.* FROM `selfmedia_acceptance_attempts`").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery("FROM organizations AS enterprise").WillReturnRows(sqlmock.NewRows([]string{"parent_agent_id", "proxy_pool_enabled"}).AddRow(0, 0))
	expectInterventionDedup(mock)
	mock.ExpectExec("INSERT INTO `selfmedia_manual_record_events`").WillReturnResult(sqlmock.NewResult(18, 1))
	mock.ExpectExec("UPDATE `publish_records` SET .*`control_mode`=.*`extra`=.*`manual_intervention_at`=").
		WithArgs("", "agent", "", "排队中", "", "", "", 0, "", onlineRetryExtra{}, nil, nil, 1, nil, "", 0, nil, "", publish.StatusPending, sqlmock.AnyArg(), rec.ID, rec.TenantID, publish.StatusFailed).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	if err := svc.ManualRetryRecord(7, 42, 9, 17, ManualReviewToken(rec), true); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopManualReviewReceiptValidation(t *testing.T) {
	now := time.Date(2026, 10, 28, 2, 0, 0, 0, time.UTC)
	checkpoint := now.Add(-8 * time.Minute)
	rec := publish.Record{ExecutionChannel: publish.ExecutionDesktop, Status: publish.StatusUnknown,
		PlatformCode: "sohu", FinalSubmitStartedAt: &checkpoint}
	evidence := ManualReviewEvidence{PlatformPostID: "1093705511_122646526",
		PublishedURL:        "https://www.sohu.com/a/1093705511_122646526",
		PlatformPublishedAt: checkpoint.Add(-time.Second), ExactAccountArticleVerified: true}
	if err := validateDesktopManualReviewReceipt(rec, evidence, now); err != nil {
		t.Fatalf("same-minute Sohu receipt rejected: %v", err)
	}
	tests := []struct {
		name   string
		change func(*ManualReviewEvidence)
	}{
		{"missing id", func(e *ManualReviewEvidence) { e.PlatformPostID = "" }},
		{"mismatched id", func(e *ManualReviewEvidence) { e.PlatformPostID = "1093705512_122646526" }},
		{"query string", func(e *ManualReviewEvidence) { e.PublishedURL += "?x=1" }},
		{"other host", func(e *ManualReviewEvidence) { e.PublishedURL = "https://sohu.example/a/" + e.PlatformPostID }},
		{"missing exact confirmation", func(e *ManualReviewEvidence) { e.ExactAccountArticleVerified = false }},
		{"before checkpoint window", func(e *ManualReviewEvidence) { e.PlatformPublishedAt = checkpoint.Add(-6 * time.Minute) }},
		{"after checkpoint window", func(e *ManualReviewEvidence) { e.PlatformPublishedAt = checkpoint.Add(3 * time.Hour) }},
		{"future timestamp", func(e *ManualReviewEvidence) { e.PlatformPublishedAt = now.Add(6 * time.Minute) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			changed := evidence
			tc.change(&changed)
			if err := validateDesktopManualReviewReceipt(rec, changed, now); !errors.Is(err, ErrManualReviewConflict) {
				t.Fatalf("invalid receipt accepted: %v", err)
			}
		})
	}
	rec.Status = publish.StatusFailed
	if err := validateDesktopManualReviewReceipt(rec, ManualReviewEvidence{}, now); !errors.Is(err, ErrManualReviewConflict) {
		t.Fatalf("failed desktop receipt omission accepted: %v", err)
	}
	if err := validateDesktopManualReviewReceipt(rec, evidence, now); err != nil {
		t.Fatalf("failed desktop valid receipt rejected: %v", err)
	}
	rec.ExecutionChannel = publish.ExecutionOnline
	if err := validateDesktopManualReviewReceipt(rec, ManualReviewEvidence{}, now); err != nil {
		t.Fatalf("legacy online review changed: %v", err)
	}
}

func TestBaijiahaoObservedPublishedReceipt(t *testing.T) {
	now := time.Date(2026, 11, 2, 6, 10, 0, 0, time.UTC)
	checkpoint := now.Add(-6 * time.Minute)
	rec := publish.Record{ExecutionChannel: publish.ExecutionDesktop, Status: publish.StatusUnknown,
		PlatformCode: "baijiahao", FinalSubmitStartedAt: &checkpoint}
	evidence := ManualReviewEvidence{PlatformPostID: "1880725322464123451",
		PublishedURL:         "https://baijiahao.baidu.com/s?id=1880725322464123451",
		PlatformReviewStatus: "published", PlatformObservedAt: now, ExactAccountArticleVerified: true}
	if err := validateDesktopManualReviewReceipt(rec, evidence, now); err != nil {
		t.Fatalf("published Baijiahao receipt rejected: %v", err)
	}
	evidence.PlatformPostID = "1880725322464123452"
	if err := validateDesktopManualReviewReceipt(rec, evidence, now); err == nil {
		t.Fatal("mismatched post ID accepted")
	}
	evidence.PlatformPostID = "1880725322464123451"
	evidence.PlatformObservedAt = checkpoint.Add(-time.Second)
	if err := validateDesktopManualReviewReceipt(rec, evidence, now); err == nil {
		t.Fatal("pre-checkpoint observation accepted")
	}
}

func TestCSDNObservedRejectedReceipt(t *testing.T) {
	now := time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	checkpoint := now.Add(-6 * time.Minute)
	rec := publish.Record{ExecutionChannel: publish.ExecutionDesktop, Status: publish.StatusUnknown,
		PlatformCode: "csdn", FinalSubmitStartedAt: &checkpoint}
	evidence := ManualReviewEvidence{PlatformPostID: "169946159",
		PublishedURL:         "https://blog.csdn.net/li778888/article/details/169946159",
		PlatformReviewStatus: "review_rejected", PlatformObservedAt: now,
		ExactAccountArticleVerified: true}
	if err := validateDesktopManualReviewReceipt(rec, evidence, now); err != nil {
		t.Fatalf("CSDN rejected moderation receipt must still confirm platform acceptance: %v", err)
	}
	for name, change := range map[string]func(*ManualReviewEvidence){
		"missing id":           func(e *ManualReviewEvidence) { e.PlatformPostID = "" },
		"mismatched id":        func(e *ManualReviewEvidence) { e.PlatformPostID = "169946160" },
		"tracking query":       func(e *ManualReviewEvidence) { e.PublishedURL += "?spm=1" },
		"wrong account":        func(e *ManualReviewEvidence) { e.ExactAccountArticleVerified = false },
		"claimed publish time": func(e *ManualReviewEvidence) { e.PlatformPublishedAt = now },
		"before checkpoint":    func(e *ManualReviewEvidence) { e.PlatformObservedAt = checkpoint.Add(-time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			changed := evidence
			change(&changed)
			if err := validateDesktopManualReviewReceipt(rec, changed, now); !errors.Is(err, ErrManualReviewConflict) {
				t.Fatalf("invalid receipt accepted: %v", err)
			}
		})
	}
}

func TestDesktopManualReviewReceiptValidationOtherDesktopPlatforms(t *testing.T) {
	now := time.Now().UTC()
	checkpoint := now.Add(-time.Minute)
	for _, test := range []struct{ code, id, url string }{
		{"csdn", "123456789", "https://blog.csdn.net/example/article/details/123456789"},
		{"toutiao", "7698668205984793124", "https://www.toutiao.com/article/7698668205984793124/"},
		{"jianshu", "abcdef1234", "https://www.jianshu.com/p/abcdef1234"},
		{"zhihu", "2096603611958718689", "https://zhuanlan.zhihu.com/p/2096603611958718689"},
		{"eastmoney", "20261029123456789", "https://caifuhao.eastmoney.com/news/20261029123456789"},
	} {
		t.Run(test.code, func(t *testing.T) {
			rec := publish.Record{ExecutionChannel: publish.ExecutionDesktop, PlatformCode: test.code,
				FinalSubmitStartedAt: &checkpoint}
			evidence := ManualReviewEvidence{PlatformPostID: test.id, PublishedURL: test.url,
				PlatformPublishedAt: checkpoint, ExactAccountArticleVerified: true}
			if err := validateDesktopManualReviewReceipt(rec, evidence, now); err != nil {
				t.Fatalf("valid %s receipt rejected: %v", test.code, err)
			}
		})
	}
}

func TestDesktopPendingReviewReceiptValidation(t *testing.T) {
	now := time.Date(2026, 10, 29, 9, 10, 0, 0, time.UTC)
	checkpoint := now.Add(-10 * time.Minute)
	rec := publish.Record{ExecutionChannel: publish.ExecutionDesktop, PlatformCode: "eastmoney",
		FinalSubmitStartedAt: &checkpoint}
	evidence := ManualReviewEvidence{PlatformReviewStatus: "pending_review",
		PlatformObservedAt: now.Add(-time.Minute), ExactAccountArticleVerified: true}
	for platformCode := range desktopPublishPlatforms {
		rec.PlatformCode = platformCode
		if err := validateDesktopManualReviewReceipt(rec, evidence, now); err != nil {
			t.Fatalf("%s platform moderation receipt rejected: %v", platformCode, err)
		}
	}
	rec.PlatformCode = "eastmoney"
	for name, change := range map[string]func(*ManualReviewEvidence){
		"missing account and article confirmation": func(e *ManualReviewEvidence) { e.ExactAccountArticleVerified = false },
		"observation predates final submit":        func(e *ManualReviewEvidence) { e.PlatformObservedAt = checkpoint.Add(-time.Second) },
		"future observation":                       func(e *ManualReviewEvidence) { e.PlatformObservedAt = now.Add(6 * time.Minute) },
		"fabricated post id":                       func(e *ManualReviewEvidence) { e.PlatformPostID = "123" },
		"mixed public URL":                         func(e *ManualReviewEvidence) { e.PublishedURL = "https://example.com" },
		"other status":                             func(e *ManualReviewEvidence) { e.PlatformReviewStatus = "draft" },
	} {
		t.Run(name, func(t *testing.T) {
			changed := evidence
			change(&changed)
			if err := validateDesktopManualReviewReceipt(rec, changed, now); !errors.Is(err, ErrManualReviewConflict) {
				t.Fatalf("invalid moderation receipt accepted: %v", err)
			}
		})
	}
	rec.FinalSubmitStartedAt = nil
	if err := validateDesktopManualReviewReceipt(rec, evidence, now); !errors.Is(err, ErrManualReviewConflict) {
		t.Fatalf("receipt without final-submit checkpoint accepted: %v", err)
	}
}

func TestOnlineManualFailurePreservesUnknownIntegration(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("GEO_TEST_MYSQL_DSN not set")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	seed := time.Now().UnixNano() & 0x1fffffffffffffff
	checkpoint := time.Now().Add(-time.Minute).Truncate(time.Second)
	extra, _ := json.Marshal(recordExtra{Kind: "selfmedia", Verification: &unknownVerificationProgress{Stage: "manual_required"}})
	rec := publish.Record{ID: seed, TenantID: seed + 1, ArticleID: seed + 2, AccountID: seed + 3,
		PlatformCode: "sohu", Mode: publish.ModeManual, ExecutionChannel: publish.ExecutionOnline,
		Status: publish.StatusUnknown, ErrorCode: "submit_result_unknown", FinalSubmitStartedAt: &checkpoint, Extra: extra}
	for _, articleID := range []int64{rec.ArticleID, seed + 11, seed + 13} {
		if err := db.Table("articles").Create(map[string]any{"id": articleID, "tenant_id": rec.TenantID,
			"title": "人工核对测试", "content": "正文", "content_md": "正文", "prompt_snapshot": "测试", "status": "approved"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		db.Table("articles").Where("id IN ?", []int64{rec.ArticleID, seed + 11, seed + 13}).Delete(map[string]any{})
	})
	if err := db.Create(&rec).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&rec, rec.ID).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Where("record_id = ?", rec.ID).Delete(&ManualRecordEvent{})
		db.Delete(&publish.Record{}, rec.ID)
	})
	svc := &Service{db: db}
	version := ManualReviewToken(rec)
	if err := svc.ManualReviewRecord(rec.TenantID+100, rec.ID, 9, "failed", version); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross tenant review = %v", err)
	}
	if err := svc.ManualReviewRecord(rec.TenantID, rec.ID, 9, "failed", "stale"); !errors.Is(err, ErrManualRecordStale) {
		t.Fatalf("stale review = %v", err)
	}
	if err := svc.ManualReviewRecord(rec.TenantID, rec.ID, 9, "failed", version); !errors.Is(err, ErrManualRiskConfirmationRequired) {
		t.Fatalf("online unknown marked failed without platform evidence: %v", err)
	}
	if err := svc.RetryRecord(rec.TenantID, rec.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ordinary retry = %v", err)
	}
	if err := svc.DeleteRecord(rec.TenantID, rec.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete protected record = %v", err)
	}
	var reviewed publish.Record
	if err := db.First(&reviewed, rec.ID).Error; err != nil {
		t.Fatal(err)
	}
	if reviewed.Status != publish.StatusUnknown || reviewed.FinalSubmitStartedAt == nil {
		t.Fatalf("protected state changed: %s, checkpoint %v", reviewed.Status, reviewed.FinalSubmitStartedAt)
	}
	var events []ManualRecordEvent
	if err := db.Where("record_id = ?", rec.ID).Find(&events).Error; err != nil || len(events) != 0 {
		t.Fatalf("failure review event written: count %d, error %v", len(events), err)
	}
	// Simulate the older release's manual failure without touching live records.
	legacyExtra, _ := json.Marshal(recordExtra{Kind: "selfmedia", ManualReview: &manualRecordReview{ID: 7, Outcome: "failed"}})
	if err := db.Model(&publish.Record{}).Where("id = ?", rec.ID).Updates(map[string]any{
		"status": publish.StatusFailed, "error_code": "manual_review_failed", "extra": legacyExtra,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&rec, rec.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.ManualRetryRecord(rec.TenantID, rec.ID, 9, 7, ManualReviewToken(rec), true); !errors.Is(err, ErrManualReviewEvidenceMissing) {
		t.Fatalf("legacy online retry = %v", err)
	}
	if blocked, err := hasAmbiguousPlatformSubmit(db, publish.Record{TenantID: rec.TenantID, ArticleID: rec.ArticleID,
		PlatformCode: rec.PlatformCode, AccountID: rec.AccountID}); err != nil || !blocked {
		t.Fatalf("new dispatch guard = %v, %v", blocked, err)
	}
	// A separate failure with durable before-submit evidence still follows the
	// ordinary explicit retry path; the new guard must not close this route.
	safeExtra, _ := json.Marshal(recordExtra{Kind: "selfmedia", RetrySafety: retrySafetySafeBeforeSubmit})
	safe := publish.Record{ID: seed + 14, TenantID: rec.TenantID, ArticleID: seed + 13, AccountID: seed + 15,
		PlatformCode: "sohu", Mode: publish.ModeManual, ExecutionChannel: publish.ExecutionOnline,
		Status: publish.StatusFailed, ErrorCode: "platform_down", Extra: safeExtra}
	if err := db.Create(&safe).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Delete(&publish.Record{}, safe.ID) })
	if err := svc.RetryRecord(safe.TenantID, safe.ID); err != nil {
		t.Fatalf("safe pre-submit retry = %v", err)
	}
	if err := db.First(&safe, safe.ID).Error; err != nil || safe.Status != publish.StatusPending || safe.FinalSubmitStartedAt != nil {
		t.Fatalf("safe pre-submit retry state = %s, checkpoint %v, error %v", safe.Status, safe.FinalSubmitStartedAt, err)
	}
	success := publish.Record{ID: seed + 10, TenantID: rec.TenantID, ArticleID: seed + 11, AccountID: seed + 12,
		PlatformCode: "sohu", Mode: publish.ModeManual, ExecutionChannel: publish.ExecutionOnline,
		Status: publish.StatusUnknown, ErrorCode: "submit_result_unknown", FinalSubmitStartedAt: &checkpoint, Extra: extra}
	if err := db.Create(&success).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&success, success.ID).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Where("record_id = ?", success.ID).Delete(&ManualRecordEvent{})
		db.Delete(&publish.Record{}, success.ID)
	})
	if err := svc.ManualReviewRecord(success.TenantID, success.ID, 9, "success",
		ManualReviewToken(success)); err != nil {
		t.Fatal(err)
	}
	var confirmed publish.Record
	if err := db.First(&confirmed, success.ID).Error; err != nil {
		t.Fatal(err)
	}
	if confirmed.Status != publish.StatusSuccess || confirmed.FinalSubmitStartedAt == nil ||
		confirmed.PlatformPostID != "" || confirmed.PublishedURL != "" || confirmed.PublishedAt != nil {
		t.Fatalf("manual success fabricated a platform receipt: %+v", confirmed)
	}
	var articleStatus string
	if err := db.Table("articles").Where("id = ?", success.ArticleID).Select("status").Scan(&articleStatus).Error; err != nil {
		t.Fatal(err)
	}
	if articleStatus != "published" {
		t.Fatalf("article status = %s", articleStatus)
	}
}

func TestDesktopManualReviewReceiptIntegration(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("GEO_TEST_MYSQL_DSN not set")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	seed := time.Now().UnixNano() & 0x1fffffffffffffff
	tenantID, accountID, secondAccountID := seed+1, seed+2, seed+9
	now := time.Now().UTC().Truncate(time.Second)
	checkpoint := now.Add(-time.Minute)
	if err := db.Table("organizations").Create(map[string]any{
		"id": tenantID, "name": "核验租户", "description": "", "created_at": now, "updated_at": now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Table("organizations").Where("id = ?", tenantID).Delete(map[string]any{}) })
	for _, id := range []int64{accountID, secondAccountID} {
		if err := db.Table("platform_accounts").Create(map[string]any{
			"id": id, "tenant_id": tenantID, "platform_code": "sohu", "account_name": "核验账号",
			"cookies_cipher": "test-fixture", "created_at": now, "updated_at": now,
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		db.Table("platform_accounts").Where("id IN ?", []int64{accountID, secondAccountID}).Delete(map[string]any{})
	})
	articleIDs := []int64{seed + 3, seed + 4, seed + 8, seed + 13}
	for _, articleID := range articleIDs {
		if err := db.Table("articles").Create(map[string]any{
			"id": articleID, "tenant_id": tenantID, "title": "精确文章", "content": "正文",
			"content_md": "正文", "prompt_snapshot": "测试", "status": "approved",
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { db.Table("articles").Where("id IN ?", articleIDs).Delete(map[string]any{}) })
	extra, _ := json.Marshal(recordExtra{Kind: "selfmedia", Verification: &unknownVerificationProgress{Stage: "manual_required"}})
	recordIDs := []int64{seed + 5, seed + 6, seed + 7, seed + 14}
	for i, recordID := range recordIDs {
		status := publish.StatusUnknown
		recordAccountID := accountID
		if i == 1 {
			recordAccountID = secondAccountID
		}
		if i == 2 {
			status = publish.StatusFailed
		}
		rec := publish.Record{ID: recordID, TenantID: tenantID, AccountID: recordAccountID, ArticleID: articleIDs[i],
			PlatformCode: "sohu", ExecutionChannel: publish.ExecutionDesktop, Status: status,
			ErrorCode: "submit_result_unknown", FinalSubmitStartedAt: &checkpoint, Extra: extra}
		if err := db.Create(&rec).Error; err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		db.Where("record_id IN ?", recordIDs).Delete(&ManualRecordEvent{})
		db.Where("id IN ?", recordIDs).Delete(&publish.Record{})
	})
	var first publish.Record
	if err := db.First(&first, recordIDs[0]).Error; err != nil {
		t.Fatal(err)
	}
	svc := &Service{db: db}
	evidence := ManualReviewEvidence{PlatformPostID: "1093705511_122646526",
		PublishedURL:        "https://www.sohu.com/a/1093705511_122646526",
		PlatformPublishedAt: checkpoint.Add(-time.Second), ExactAccountArticleVerified: true}
	token := ManualReviewToken(first)
	if err := svc.ManualReviewRecordWithEvidence(tenantID, first.ID, 9, "success", token, ManualReviewEvidence{}); !errors.Is(err, ErrManualReviewConflict) {
		t.Fatalf("missing receipt review err=%v", err)
	}
	var unchanged publish.Record
	if err := db.First(&unchanged, first.ID).Error; err != nil || unchanged.Status != publish.StatusUnknown || unchanged.PublishedAt != nil {
		t.Fatalf("rejected review changed record: %+v err=%v", unchanged, err)
	}
	if err := svc.ManualReviewRecordWithEvidence(tenantID, first.ID, 9, "success", token, evidence); err != nil {
		t.Fatalf("valid receipt review: %v", err)
	}
	var confirmed publish.Record
	if err := db.First(&confirmed, first.ID).Error; err != nil {
		t.Fatal(err)
	}
	if confirmed.Status != publish.StatusSuccess || confirmed.PlatformPostID != evidence.PlatformPostID ||
		confirmed.PublishedURL != evidence.PublishedURL || confirmed.PublishedAt == nil ||
		!confirmed.PublishedAt.Equal(evidence.PlatformPublishedAt) {
		t.Fatalf("receipt not persisted: %+v", confirmed)
	}
	var confirmedExtra recordExtra
	if err := json.Unmarshal(confirmed.Extra, &confirmedExtra); err != nil || confirmedExtra.ManualReview == nil ||
		confirmedExtra.ManualReview.UserID != 9 || !confirmedExtra.ManualReview.ExactAccountArticleVerified ||
		confirmedExtra.ManualReview.PlatformPostID != evidence.PlatformPostID {
		t.Fatalf("receipt audit missing: %+v err=%v", confirmedExtra.ManualReview, err)
	}
	var audit ManualRecordEvent
	if err := db.Where("record_id = ? AND action = ?", first.ID, "success").First(&audit).Error; err != nil || audit.ActorUserID != 9 {
		t.Fatalf("append-only review audit missing: %+v err=%v", audit, err)
	}
	var auditSnapshot map[string]json.RawMessage
	if err := json.Unmarshal(audit.RecordSnapshot, &auditSnapshot); err != nil {
		t.Fatal(err)
	}
	var auditedReceipt struct {
		AccountID                   int64  `json:"account_id"`
		ArticleID                   int64  `json:"article_id"`
		PlatformPostID              string `json:"platform_post_id"`
		ExactAccountArticleVerified bool   `json:"exact_account_article_verified"`
	}
	if err := json.Unmarshal(auditSnapshot["manual_review_evidence"], &auditedReceipt); err != nil ||
		auditedReceipt.AccountID != accountID || auditedReceipt.ArticleID != first.ArticleID ||
		auditedReceipt.PlatformPostID != evidence.PlatformPostID || !auditedReceipt.ExactAccountArticleVerified {
		t.Fatalf("immutable receipt audit mismatch: %+v err=%v", auditedReceipt, err)
	}
	var second publish.Record
	if err := db.First(&second, recordIDs[1]).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.ManualReviewRecordWithEvidence(tenantID, second.ID, 9, "success", ManualReviewToken(second), evidence); !errors.Is(err, ErrManualReviewConflict) {
		t.Fatalf("cross-account duplicate post id review err=%v", err)
	}
	if err := db.First(&second, second.ID).Error; err != nil || second.Status != publish.StatusUnknown || second.PlatformPostID != "" {
		t.Fatalf("duplicate review changed record: %+v err=%v", second, err)
	}
	var failed publish.Record
	if err := db.First(&failed, recordIDs[2]).Error; err != nil {
		t.Fatal(err)
	}
	failedToken := ManualReviewToken(failed)
	if err := svc.ManualReviewRecordWithEvidence(tenantID, failed.ID, 9, "success", failedToken, ManualReviewEvidence{}); !errors.Is(err, ErrManualReviewConflict) {
		t.Fatalf("failed desktop success without receipt err=%v", err)
	}
	if err := db.First(&failed, failed.ID).Error; err != nil || failed.Status != publish.StatusFailed || failed.PlatformPostID != "" {
		t.Fatalf("rejected failed desktop review changed record: %+v err=%v", failed, err)
	}
	failedEvidence := ManualReviewEvidence{PlatformPostID: "1093705512_122646526",
		PublishedURL:        "https://www.sohu.com/a/1093705512_122646526",
		PlatformPublishedAt: checkpoint.Add(-time.Second), ExactAccountArticleVerified: true}
	if err := svc.ManualReviewRecordWithEvidence(tenantID, failed.ID, 9, "success", failedToken, failedEvidence); err != nil {
		t.Fatalf("failed desktop valid receipt review: %v", err)
	}
	if err := db.First(&failed, failed.ID).Error; err != nil || failed.Status != publish.StatusSuccess ||
		failed.PlatformPostID != failedEvidence.PlatformPostID || failed.PublishedURL != failedEvidence.PublishedURL ||
		failed.PublishedAt == nil || !failed.PublishedAt.Equal(failedEvidence.PlatformPublishedAt) {
		t.Fatalf("failed desktop receipt not persisted: %+v err=%v", failed, err)
	}
	var pendingReview publish.Record
	if err := db.First(&pendingReview, recordIDs[3]).Error; err != nil {
		t.Fatal(err)
	}
	moderationEvidence := ManualReviewEvidence{PlatformReviewStatus: "pending_review",
		PlatformObservedAt: now, ExactAccountArticleVerified: true}
	if err := svc.ManualReviewRecordWithEvidence(tenantID, pendingReview.ID, 9, "success",
		ManualReviewToken(pendingReview), moderationEvidence); err != nil {
		t.Fatalf("pending moderation review: %v", err)
	}
	if err := db.First(&pendingReview, pendingReview.ID).Error; err != nil || pendingReview.Status != publish.StatusSuccess ||
		pendingReview.PlatformPostID != "" || pendingReview.PublishedURL != "" || pendingReview.PublishedAt != nil ||
		pendingReview.FinalSubmitStartedAt == nil {
		t.Fatalf("pending moderation result: %+v err=%v", pendingReview, err)
	}
	var moderationExtra recordExtra
	if err := json.Unmarshal(pendingReview.Extra, &moderationExtra); err != nil || moderationExtra.ManualReview == nil ||
		moderationExtra.ManualReview.PlatformReviewStatus != "pending_review" ||
		moderationExtra.ManualReview.PlatformObservedAt == nil || moderationExtra.ManualReview.UserID != 9 {
		t.Fatalf("pending moderation audit: %+v err=%v", moderationExtra.ManualReview, err)
	}
	if err := svc.ManualReviewRecordWithEvidence(tenantID, pendingReview.ID, 9, "success",
		ManualReviewToken(pendingReview), moderationEvidence); !errors.Is(err, ErrManualReviewConflict) {
		t.Fatalf("duplicate confirmation accepted: %v", err)
	}
	csdnAccountID, csdnArticleID, csdnRecordID := seed+15, seed+16, seed+17
	if err := db.Table("platform_accounts").Create(map[string]any{
		"id": csdnAccountID, "tenant_id": tenantID, "platform_code": "csdn",
		"account_name": "核验 CSDN 账号", "cookies_cipher": "test-fixture", "created_at": now, "updated_at": now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Table("platform_accounts").Where("id = ?", csdnAccountID).Delete(map[string]any{}) })
	if err := db.Table("articles").Create(map[string]any{
		"id": csdnArticleID, "tenant_id": tenantID, "title": "CSDN 已收稿稿件",
		"content": "正文", "content_md": "正文", "prompt_snapshot": "测试", "status": "approved",
	}).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Table("articles").Where("id = ?", csdnArticleID).Delete(map[string]any{}) })
	csdnRecord := publish.Record{ID: csdnRecordID, TenantID: tenantID, AccountID: csdnAccountID,
		ArticleID: csdnArticleID, PlatformCode: "csdn", ExecutionChannel: publish.ExecutionDesktop,
		Status: publish.StatusUnknown, ErrorCode: "submit_result_unknown", FinalSubmitStartedAt: &checkpoint, Extra: extra}
	if err := db.Create(&csdnRecord).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Where("record_id = ?", csdnRecordID).Delete(&ManualRecordEvent{})
		db.Delete(&publish.Record{}, csdnRecordID)
	})
	if err := db.First(&csdnRecord, csdnRecordID).Error; err != nil {
		t.Fatal(err)
	}
	csdnEvidence := ManualReviewEvidence{PlatformPostID: "169946159",
		PublishedURL:         "https://blog.csdn.net/li778888/article/details/169946159",
		PlatformReviewStatus: "review_rejected", PlatformObservedAt: now,
		ExactAccountArticleVerified: true}
	if err := svc.ManualReviewRecordWithEvidence(tenantID, csdnRecordID, 9, "success",
		ManualReviewToken(csdnRecord), csdnEvidence); err != nil {
		t.Fatalf("CSDN rejected moderation reconciliation: %v", err)
	}
	if err := db.First(&csdnRecord, csdnRecordID).Error; err != nil ||
		csdnRecord.Status != publish.StatusSuccess || csdnRecord.PlatformPostID != csdnEvidence.PlatformPostID ||
		csdnRecord.PublishedURL != csdnEvidence.PublishedURL || csdnRecord.PublishedAt != nil ||
		csdnRecord.FinalSubmitStartedAt == nil {
		t.Fatalf("CSDN accepted result with rejected moderation: %+v err=%v", csdnRecord, err)
	}
	var csdnExtra recordExtra
	if err := json.Unmarshal(csdnRecord.Extra, &csdnExtra); err != nil || csdnExtra.ManualReview == nil ||
		csdnExtra.ManualReview.PlatformReviewStatus != "review_rejected" ||
		csdnExtra.ManualReview.PlatformObservedAt == nil || csdnExtra.ManualReview.PlatformPublishedAt != nil {
		t.Fatalf("CSDN moderation audit: %+v err=%v", csdnExtra.ManualReview, err)
	}
}
