package selfmedia

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"regexp"
	"time"
)

// DesktopPreSubmitReview is an administrator assertion with a digest of the
// platform-side evidence. The server also checks all durable submit signals.
type DesktopPreSubmitReview struct {
	ExpectedToken                  string
	EvidenceSHA256                 string
	PlatformObservedAt             time.Time
	ExactAccountArticleVerified    bool
	DraftOnlyVerified              bool
	PublishedAndReviewListsChecked bool
	SingleRecordRetryAuthorized    bool
}
type desktopPreSubmitReview struct {
	ID             int64     `json:"id"`
	ActorUserID    int64     `json:"actor_user_id"`
	ReviewedAt     time.Time `json:"reviewed_at"`
	EvidenceSHA256 string    `json:"evidence_sha256"`
	AttemptNo      uint32    `json:"attempt_no"`
}

var desktopEvidenceDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// This operational recovery path is enabled per platform only after its
// interception and checkpoint ordering have been audited.
var desktopPreSubmitRecoveryPlatforms = map[string]bool{"csdn": true}

func validDesktopPreSubmitReview(in DesktopPreSubmitReview, now time.Time) bool {
	return in.ExpectedToken != "" && desktopEvidenceDigest.MatchString(in.EvidenceSHA256) &&
		in.ExactAccountArticleVerified && in.DraftOnlyVerified && in.PublishedAndReviewListsChecked &&
		!in.PlatformObservedAt.IsZero() && !in.PlatformObservedAt.Before(now.Add(-30*time.Minute)) &&
		!in.PlatformObservedAt.After(now.Add(5*time.Minute))
}

func desktopPreSubmitRecoverySafe(tx *gorm.DB, rec publish.Record) error {
	if !desktopPreSubmitRecoveryPlatforms[rec.PlatformCode] || rec.ExecutionChannel != publish.ExecutionDesktop ||
		rec.Status != publish.StatusFailed || rec.ErrorCode != "desktop_pre_submit_validation_failed" ||
		RecordHasFinalSubmitEvidence(rec) {
		return ErrManualReviewConflict
	}
	var ex recordExtra
	if json.Unmarshal(rec.Extra, &ex) != nil || ex.Kind != "selfmedia" || ex.Acceptance ||
		ex.ManualReview != nil || ex.SubmitState != "" {
		return ErrManualReviewConflict
	}
	var count int64
	if err := tx.Table("platform_accounts").Where("id = ? AND tenant_id = ? AND platform_code = ? AND deleted_at IS NULL",
		rec.AccountID, rec.TenantID, rec.PlatformCode).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return ErrManualReviewConflict
	}
	if err := tx.Model(&publish.Record{}).Where("tenant_id = ? AND account_id = ? AND article_id = ? AND id <> ?",
		rec.TenantID, rec.AccountID, rec.ArticleID, rec.ID).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return ErrManualReviewConflict
	}
	if err := tx.Model(&DesktopPublishLease{}).Where("record_id = ?", rec.ID).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return ErrManualReviewConflict
	}
	if err := tx.Model(&acceptancePublishAttempt{}).Where("tenant_id = ? AND account_id = ? AND article_id = ?",
		rec.TenantID, rec.AccountID, rec.ArticleID).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return ErrManualReviewConflict
	}
	var events []DesktopPublishEvent
	if err := tx.Select("event_type, payload").Where("record_id = ? AND tenant_id = ?", rec.ID, rec.TenantID).
		Order("id").Find(&events).Error; err != nil {
		return err
	}
	if len(events) == 0 || events[len(events)-1].EventType != "publish_failed" {
		return ErrManualReviewConflict
	}
	var finalFailure struct {
		FailureStage string `json:"failureStage"`
	}
	if json.Unmarshal(events[len(events)-1].Payload, &finalFailure) != nil ||
		finalFailure.FailureStage != "final_validation" {
		return ErrManualReviewConflict
	}
	allowed := map[string]bool{
		"agent_step": true, "agent_started": true, "baseline_established": true,
		"editor_ready": true, "human_activity": true, "manual_submit_waiting": true,
		"manual_submit_requested": true, "publish_failed": true,
	}
	for _, event := range events {
		if !allowed[event.EventType] {
			return ErrManualReviewConflict
		}
	}
	var reviews []ManualRecordEvent
	if err := tx.Select("action, had_final_submit_evidence").Where("record_id = ? AND tenant_id = ?", rec.ID, rec.TenantID).
		Find(&reviews).Error; err != nil {
		return err
	}
	for _, event := range reviews {
		if event.HadFinalSubmitEvidence || (event.Action != "pre_submit_review" && event.Action != "pre_submit_retry") {
			return ErrManualReviewConflict
		}
	}
	return nil
}

func desktopPreSubmitDeleteProtected(rec publish.Record) bool {
	if rec.ExecutionChannel != publish.ExecutionDesktop {
		return false
	}
	// A failed final validation has no checkpoint, but its absence alone does
	// not prove that the platform never received a submit. Keep the original
	// record for every desktop platform, even where audited recovery is not
	// available yet, so deleting it cannot reopen first publication.
	if rec.ErrorCode == "desktop_pre_submit_validation_failed" {
		return true
	}
	if !desktopPreSubmitRecoveryPlatforms[rec.PlatformCode] {
		return false
	}
	var ex recordExtra
	return json.Unmarshal(rec.Extra, &ex) == nil && ex.PreSubmitReview != nil
}

func preSubmitRecoveryAuditExists(tx *gorm.DB, recordID int64) (bool, error) {
	var count int64
	err := tx.Model(&ManualRecordEvent{}).Where("record_id = ? AND action IN ?",
		recordID, []string{"pre_submit_review", "pre_submit_retry"}).Count(&count).Error
	return count > 0, err
}

func (s *Service) ReviewDesktopPreSubmit(tenantID, recordID, userID int64, in DesktopPreSubmitReview) (int64, error) {
	now := time.Now().UTC()
	if tenantID <= 0 || recordID <= 0 || userID <= 0 || !validDesktopPreSubmitReview(in, now) {
		return 0, ErrManualReviewConflict
	}
	var reviewID int64
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var rec publish.Record
		if err := tx.Where("id = ? AND tenant_id = ?", recordID, tenantID).First(&rec).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := lockArticleForPublish(tx, rec); err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND tenant_id = ?", recordID, tenantID).First(&rec).Error; err != nil {
			return err
		}
		if ManualReviewToken(rec) != in.ExpectedToken {
			return ErrManualReviewConflict
		}
		if err := desktopPreSubmitRecoverySafe(tx, rec); err != nil {
			return err
		}
		var ex recordExtra
		if err := json.Unmarshal(rec.Extra, &ex); err != nil {
			return err
		}
		if ex.PreSubmitReview != nil {
			return ErrManualReviewConflict
		}
		snapshot, err := json.Marshal(map[string]any{"record": rec, "evidence_sha256": in.EvidenceSHA256,
			"platform_observed_at": in.PlatformObservedAt.UTC(), "draft_only_verified": true,
			"published_and_review_lists_checked": true, "exact_account_article_verified": true})
		if err != nil {
			return err
		}
		event := ManualRecordEvent{TenantID: tenantID, RecordID: recordID, AttemptNo: rec.ManualAttemptNo,
			Action: "pre_submit_review", ActorUserID: userID, RecordSnapshot: snapshot, CreatedAt: now}
		if err := tx.Create(&event).Error; err != nil {
			return err
		}
		ex.PreSubmitReview = &desktopPreSubmitReview{ID: event.ID, ActorUserID: userID, ReviewedAt: now,
			EvidenceSHA256: in.EvidenceSHA256, AttemptNo: rec.ManualAttemptNo}
		extra, err := json.Marshal(ex)
		if err != nil {
			return err
		}
		res := tx.Model(&publish.Record{}).Where("id = ? AND status = ?", rec.ID, publish.StatusFailed).
			Updates(map[string]any{"extra": extra, "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrManualReviewConflict
		}
		reviewID = event.ID
		return nil
	})
	return reviewID, err
}

func desktopReviewedDryRunSafe(tx *gorm.DB, rec publish.Record) error {
	var ex recordExtra
	if json.Unmarshal(rec.Extra, &ex) != nil || ex.PreSubmitReview == nil ||
		ex.PreSubmitReview.AttemptNo != rec.ManualAttemptNo {
		return ErrDesktopDryRunConflict
	}
	if err := desktopPreSubmitRecoverySafe(tx, rec); err != nil {
		return ErrDesktopDryRunConflict
	}
	var audit ManualRecordEvent
	if err := tx.Where("id = ? AND tenant_id = ? AND record_id = ? AND action = ?",
		ex.PreSubmitReview.ID, rec.TenantID, rec.ID, "pre_submit_review").First(&audit).Error; err != nil {
		return ErrDesktopDryRunConflict
	}
	return nil
}

type DesktopPreSubmitRecoveryState struct {
	ReviewID     int64     `json:"review_id"`
	ReviewedAt   time.Time `json:"reviewed_at,omitempty"`
	DryRunPassed bool      `json:"dry_run_passed"`
	RetryReady   bool      `json:"retry_ready"`
	RecordToken  string    `json:"record_token"`
}

func (s *Service) desktopPreSubmitDryRunCurrent(tx *gorm.DB, rec publish.Record, reviewedAt time.Time, now time.Time) (bool, error) {
	var run DesktopDryRun
	err := tx.Where("tenant_id = ? AND account_id = ? AND article_id = ? AND platform_code = ? AND declare_ai_generated = ? AND status = ? AND completed_at > ?",
		rec.TenantID, rec.AccountID, rec.ArticleID, rec.PlatformCode, rec.DeclareAIGenerated, desktopDryRunPassed, reviewedAt).
		Order("completed_at DESC").First(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, digest, err := s.desktopDryRunTask(context.Background(), rec.TenantID, rec.AccountID, rec.ArticleID, rec.PlatformCode, rec.DeclareAIGenerated)
	if err != nil {
		return false, nil
	}
	return desktopDryRunEvidenceMatches(run, run.ClientVersion, digest, now), nil
}

func (s *Service) DesktopPreSubmitRecovery(tenantID, recordID int64) (*DesktopPreSubmitRecoveryState, error) {
	if tenantID <= 0 || recordID <= 0 {
		return nil, ErrNotFound
	}
	var state DesktopPreSubmitRecoveryState
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var rec publish.Record
		if err := tx.Where("id = ? AND tenant_id = ?", recordID, tenantID).First(&rec).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		state.RecordToken = ManualReviewToken(rec)
		var ex recordExtra
		if json.Unmarshal(rec.Extra, &ex) != nil || ex.PreSubmitReview == nil {
			return nil
		}
		state.ReviewID = ex.PreSubmitReview.ID
		state.ReviewedAt = ex.PreSubmitReview.ReviewedAt
		if err := desktopReviewedDryRunSafe(tx, rec); err != nil {
			return nil
		}
		passed, err := s.desktopPreSubmitDryRunCurrent(tx, rec, ex.PreSubmitReview.ReviewedAt, time.Now().UTC())
		if err != nil {
			return err
		}
		state.DryRunPassed = passed
		if !passed {
			return nil
		}
		state.RetryReady = s.lockArticleAndRejectCompetingSubmit(tx, rec) == nil
		return nil
	})
	return &state, err
}

// RetryDesktopPreSubmit is separate from the ordinary retry API. A fresh,
// matching dry-run and a second explicit administrator action are mandatory.
func (s *Service) RetryDesktopPreSubmit(tenantID, recordID, userID, reviewID int64, in DesktopPreSubmitReview) error {
	if tenantID <= 0 || recordID <= 0 || userID <= 0 || reviewID <= 0 ||
		!in.SingleRecordRetryAuthorized || !validDesktopPreSubmitReview(in, time.Now().UTC()) {
		return ErrManualReviewConflict
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var rec publish.Record
		if err := tx.Where("id = ? AND tenant_id = ?", recordID, tenantID).First(&rec).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := lockArticleForPublish(tx, rec); err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND tenant_id = ?", recordID, tenantID).First(&rec).Error; err != nil {
			return err
		}
		if ManualReviewToken(rec) != in.ExpectedToken {
			return ErrManualReviewConflict
		}
		if err := desktopReviewedDryRunSafe(tx, rec); err != nil {
			return ErrManualReviewConflict
		}
		var ex recordExtra
		if err := json.Unmarshal(rec.Extra, &ex); err != nil {
			return err
		}
		if ex.PreSubmitReview.ID != reviewID {
			return ErrManualReviewConflict
		}
		passed, err := s.desktopPreSubmitDryRunCurrent(tx, rec, ex.PreSubmitReview.ReviewedAt, time.Now().UTC())
		if err != nil || !passed {
			return ErrManualReviewConflict
		}
		if err := s.lockArticleAndRejectCompetingSubmit(tx, rec); err != nil {
			return ErrManualReviewConflict
		}
		previous, err := json.Marshal(map[string]any{"record": rec, "second_platform_check": map[string]any{
			"evidence_sha256": in.EvidenceSHA256, "platform_observed_at": in.PlatformObservedAt.UTC(),
			"exact_account_article_verified": true, "draft_only_verified": true,
			"published_and_review_lists_checked": true, "single_record_retry_authorized": true}})
		if err != nil {
			return err
		}
		event := ManualRecordEvent{TenantID: tenantID, RecordID: recordID, AttemptNo: rec.ManualAttemptNo,
			Action: "pre_submit_retry", ReviewID: reviewID, ActorUserID: userID, RecordSnapshot: previous, CreatedAt: time.Now().UTC()}
		if err := tx.Create(&event).Error; err != nil {
			return err
		}
		updates := retryRecordUpdates(rec)
		var reset recordExtra
		if err := json.Unmarshal(updates["extra"].([]byte), &reset); err != nil {
			return err
		}
		reset.PreSubmitReview = nil
		extra, err := json.Marshal(reset)
		if err != nil {
			return err
		}
		updates["extra"] = extra
		updates["manual_attempt_no"] = rec.ManualAttemptNo + 1
		res := tx.Model(&publish.Record{}).Where("id = ? AND tenant_id = ? AND status = ?", rec.ID, tenantID, publish.StatusFailed).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrManualReviewConflict
		}
		return nil
	})
}
