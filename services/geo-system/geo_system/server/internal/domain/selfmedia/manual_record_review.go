package selfmedia

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

var ErrManualReviewConflict = errors.New("人工核验条件不满足，请核对记录与平台证据")
var ErrManualRecordStale = errors.New("发文记录状态已变化，请刷新后重试")
var ErrManualReviewUnavailable = errors.New("当前记录不可人工核验")
var ErrManualRetryUnavailable = errors.New("当前记录不可手动重发")
var ErrManualReviewEvidenceMissing = errors.New("缺少与当前核验编号匹配的审计记录，禁止重发")
var ErrManualRetryAlreadyUsed = errors.New("本轮核验已安排过重发，请等待新一轮核验")
var ErrManualRiskConfirmationRequired = errors.New("请确认重复发文风险后再操作")

type manualRecordReview struct {
	ID                          int64      `json:"id"`
	Outcome                     string     `json:"outcome"`
	ReviewedAt                  time.Time  `json:"reviewed_at"`
	UserID                      int64      `json:"user_id"`
	PlatformPostID              string     `json:"platform_post_id,omitempty"`
	PublishedURL                string     `json:"published_url,omitempty"`
	PlatformPublishedAt         *time.Time `json:"platform_published_at,omitempty"`
	ExactAccountArticleVerified bool       `json:"exact_account_article_verified,omitempty"`
	PlatformReviewStatus        string     `json:"platform_review_status,omitempty"`
	PlatformObservedAt          *time.Time `json:"platform_observed_at,omitempty"`
}

type ManualReviewEvidence struct {
	PlatformPostID                string
	PublishedURL                  string
	PlatformPublishedAt           time.Time
	ExactAccountArticleVerified   bool
	PlatformReviewStatus          string
	PlatformObservedAt            time.Time
	DuplicatePublishRiskConfirmed bool
}

type ManualReviewActions struct {
	CanReview         bool   `json:"can_review"`
	CanRetry          bool   `json:"can_retry"`
	ReviewKind        string `json:"review_kind,omitempty"`
	ReviewBlockReason string `json:"review_block_reason,omitempty"`
	RetryBlockReason  string `json:"retry_block_reason,omitempty"`
}

func pendingReviewReceipt(evidence ManualReviewEvidence) bool {
	return evidence.PlatformReviewStatus == "pending_review"
}

func observedPublishedReceipt(evidence ManualReviewEvidence) bool {
	return evidence.PlatformReviewStatus == "published"
}

func observedRejectedReceipt(evidence ManualReviewEvidence) bool {
	return evidence.PlatformReviewStatus == "review_rejected"
}

func observedIdentifiedReceipt(evidence ManualReviewEvidence) bool {
	return observedPublishedReceipt(evidence) || observedRejectedReceipt(evidence)
}

func validateDesktopManualReviewReceipt(rec publish.Record, evidence ManualReviewEvidence, now time.Time) error {
	if rec.ExecutionChannel != publish.ExecutionDesktop {
		return nil
	}
	postID := evidence.PlatformPostID
	url := evidence.PublishedURL
	// A tenant administrator may confirm a platform receipt without copying a
	// public URL or inventing a post ID/publication time. Keep the observed
	// platform status and the exact account/article confirmation in the audit.
	if postID == "" && url == "" &&
		(pendingReviewReceipt(evidence) || observedIdentifiedReceipt(evidence)) {
		if !DesktopPublishSupported(rec.PlatformCode) || !evidence.ExactAccountArticleVerified ||
			!evidence.PlatformPublishedAt.IsZero() || evidence.PlatformObservedAt.IsZero() ||
			rec.FinalSubmitStartedAt == nil {
			return ErrManualReviewConflict
		}
		observedAt := evidence.PlatformObservedAt.UTC()
		checkpointAt := rec.FinalSubmitStartedAt.UTC()
		if observedAt.Before(checkpointAt) || observedAt.After(now.Add(5*time.Minute)) ||
			observedAt.After(checkpointAt.Add(24*time.Hour)) {
			return ErrManualReviewConflict
		}
		return nil
	}
	if observedIdentifiedReceipt(evidence) {
		if (observedPublishedReceipt(evidence) && rec.PlatformCode != "baijiahao") ||
			(observedRejectedReceipt(evidence) && !DesktopPublishSupported(rec.PlatformCode)) ||
			(observedRejectedReceipt(evidence) && strings.ContainsAny(url, "?#")) ||
			!evidence.ExactAccountArticleVerified ||
			postID == "" || url == "" || !evidence.PlatformPublishedAt.IsZero() ||
			evidence.PlatformObservedAt.IsZero() || rec.FinalSubmitStartedAt == nil {
			return ErrManualReviewConflict
		}
		canonicalID, canonicalURL, err := normalizeDesktopSuccessEvidence(rec.PlatformCode, postID, url)
		if err != nil || canonicalID != postID || canonicalURL != url {
			return ErrManualReviewConflict
		}
		observedAt := evidence.PlatformObservedAt.UTC()
		checkpointAt := rec.FinalSubmitStartedAt.UTC()
		if observedAt.Before(checkpointAt) || observedAt.After(now.Add(5*time.Minute)) ||
			observedAt.After(checkpointAt.Add(24*time.Hour)) {
			return ErrManualReviewConflict
		}
		return nil
	}
	if pendingReviewReceipt(evidence) {
		if !DesktopPublishSupported(rec.PlatformCode) || !evidence.ExactAccountArticleVerified ||
			postID != "" || url != "" || !evidence.PlatformPublishedAt.IsZero() ||
			evidence.PlatformObservedAt.IsZero() || rec.FinalSubmitStartedAt == nil {
			return ErrManualReviewConflict
		}
		observedAt := evidence.PlatformObservedAt.UTC()
		checkpointAt := rec.FinalSubmitStartedAt.UTC()
		if observedAt.Before(checkpointAt) || observedAt.After(now.Add(5*time.Minute)) ||
			observedAt.After(checkpointAt.Add(24*time.Hour)) {
			return ErrManualReviewConflict
		}
		return nil
	}
	if evidence.PlatformReviewStatus != "" || !evidence.PlatformObservedAt.IsZero() {
		return ErrManualReviewConflict
	}
	// Manual receipt reconciliation covers every desktop publisher. Automatic
	// final-submit approval is a separate, narrower platform gate.
	if !DesktopPublishSupported(rec.PlatformCode) || !evidence.ExactAccountArticleVerified ||
		postID == "" || len(postID) > 120 || len(url) > 500 || strings.ContainsAny(url, "?#") ||
		evidence.PlatformPublishedAt.IsZero() || rec.FinalSubmitStartedAt == nil {
		return ErrManualReviewConflict
	}
	canonicalID, canonicalURL, err := normalizeDesktopSuccessEvidence(rec.PlatformCode, postID, url)
	if err != nil || canonicalID != postID || canonicalURL != url {
		return ErrManualReviewConflict
	}
	publishedAt := evidence.PlatformPublishedAt.UTC()
	checkpointAt := rec.FinalSubmitStartedAt.UTC()
	if publishedAt.Before(checkpointAt.Add(-5*time.Minute)) ||
		publishedAt.After(checkpointAt.Add(2*time.Hour)) || publishedAt.After(now.Add(5*time.Minute)) {
		return ErrManualReviewConflict
	}
	return nil
}

// ManualRecordEvent is an append-only snapshot of the previous attempt. A
// desktop success snapshot also carries the receipt used for confirmation.
// It is never included in the tenant record DTO.
type ManualRecordEvent struct {
	ID                     int64           `gorm:"primaryKey"`
	TenantID               int64           `gorm:"not null"`
	RecordID               int64           `gorm:"not null"`
	AttemptNo              uint32          `gorm:"not null"`
	Action                 string          `gorm:"size:20;not null"`
	ReviewID               int64           `gorm:"not null"`
	ActorUserID            int64           `gorm:"not null"`
	HadFinalSubmitEvidence bool            `gorm:"not null"`
	RecordSnapshot         json.RawMessage `gorm:"type:json;not null"`
	CreatedAt              time.Time       `gorm:"autoCreateTime"`
}

func (ManualRecordEvent) TableName() string { return "selfmedia_manual_record_events" }

func hasManualSubmitHistory(tx *gorm.DB, recordID int64) (bool, error) {
	var count int64
	err := tx.Model(&ManualRecordEvent{}).
		Where("record_id = ? AND action = ? AND had_final_submit_evidence = ?", recordID, "retry", true).
		Count(&count).Error
	return count > 0, err
}

func (s *Service) HasManualSubmitHistory(recordID int64) (bool, error) {
	return hasManualSubmitHistory(s.db, recordID)
}

// ManualReviewToken binds a review decision to the exact record state shown in
// the portal. updated_at alone is insufficient because older MySQL timestamps
// have only second precision.
func ManualReviewToken(rec publish.Record) string {
	raw, err := json.Marshal(rec)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func manualReviewEligible(rec publish.Record, ex recordExtra) bool {
	if ex.Kind != "selfmedia" || ex.Acceptance || ex.ManualReview != nil ||
		rec.ErrorCode == "verification_revoked" || !RecordHasFinalSubmitEvidence(rec) ||
		rec.PlatformPostID != "" || rec.PublishedURL != "" || rec.PublishedAt != nil {
		return false
	}
	if rec.Status == publish.StatusUnknown {
		return ex.Verification == nil || ex.Verification.Stage != "auto_checking"
	}
	return rec.Status == publish.StatusFailed
}

const (
	manualReviewKindFinalSubmit         = "final_submit"
	manualReviewKindPreSubmitAfterRetry = "pre_submit_after_manual_retry"
)

func historicalPreSubmitReviewCandidate(rec publish.Record, ex recordExtra) bool {
	return ex.Kind == "selfmedia" && !ex.Acceptance && ex.ManualReview == nil &&
		rec.ManualAttemptNo > 0 && rec.ExecutionChannel == publish.ExecutionOnline &&
		rec.PlatformPostID == "" && rec.PublishedURL == "" && rec.PublishedAt == nil &&
		retryablePreSubmitFailure(rec)
}

func protectedOnlineFinalSubmit(rec publish.Record) bool {
	return rec.ExecutionChannel == publish.ExecutionOnline && RecordHasFinalSubmitEvidence(rec)
}

func priorManualRetryEvent(tx *gorm.DB, rec publish.Record) (ManualRecordEvent, error) {
	var events []ManualRecordEvent
	if rec.ManualAttemptNo == 0 {
		return ManualRecordEvent{}, ErrManualReviewEvidenceMissing
	}
	if err := tx.Where("tenant_id = ? AND record_id = ? AND action = ? AND attempt_no = ?",
		rec.TenantID, rec.ID, "retry", rec.ManualAttemptNo-1).
		Order("id DESC").Limit(2).Find(&events).Error; err != nil {
		return ManualRecordEvent{}, err
	}
	if len(events) != 1 || events[0].ReviewID <= 0 {
		return ManualRecordEvent{}, ErrManualReviewEvidenceMissing
	}
	event := events[0]
	var snapshot publish.Record
	var snapshotExtra recordExtra
	var meta struct {
		DuplicatePublishRiskConfirmed bool `json:"duplicate_publish_risk_confirmed"`
	}
	if json.Unmarshal(event.RecordSnapshot, &snapshot) != nil ||
		json.Unmarshal(event.RecordSnapshot, &meta) != nil ||
		json.Unmarshal(snapshot.Extra, &snapshotExtra) != nil ||
		!meta.DuplicatePublishRiskConfirmed ||
		snapshot.ID != rec.ID || snapshot.TenantID != rec.TenantID ||
		snapshot.ManualAttemptNo != event.AttemptNo ||
		snapshot.ErrorCode != "manual_review_failed" ||
		snapshotExtra.ManualReview == nil || snapshotExtra.ManualReview.ID != event.ReviewID ||
		snapshotExtra.ManualReview.Outcome != "failed" {
		return ManualRecordEvent{}, ErrManualReviewEvidenceMissing
	}
	var review ManualRecordEvent
	if err := tx.Where("id = ? AND tenant_id = ? AND record_id = ? AND action = ? AND attempt_no = ?",
		event.ReviewID, rec.TenantID, rec.ID, "failed", event.AttemptNo).
		Take(&review).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ManualRecordEvent{}, ErrManualReviewEvidenceMissing
		}
		return ManualRecordEvent{}, err
	}
	historical, err := hasManualSubmitHistory(tx, rec.ID)
	if err != nil {
		return ManualRecordEvent{}, err
	}
	if !historical {
		return ManualRecordEvent{}, ErrManualReviewEvidenceMissing
	}
	return event, nil
}

func failedReviewEvent(tx *gorm.DB, rec publish.Record, reviewID int64) error {
	var event ManualRecordEvent
	if err := tx.Where("id = ? AND tenant_id = ? AND record_id = ? AND action = ?",
		reviewID, rec.TenantID, rec.ID, "failed").Take(&event).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrManualReviewEvidenceMissing
		}
		return err
	}
	var snapshot publish.Record
	if json.Unmarshal(event.RecordSnapshot, &snapshot) != nil ||
		snapshot.ID != rec.ID || snapshot.TenantID != rec.TenantID ||
		event.AttemptNo != rec.ManualAttemptNo {
		return ErrManualReviewEvidenceMissing
	}
	if event.HadFinalSubmitEvidence {
		if !RecordHasFinalSubmitEvidence(snapshot) {
			return ErrManualReviewEvidenceMissing
		}
		return nil
	}
	var extra recordExtra
	var meta struct {
		ReviewKind         string `json:"manual_review_kind"`
		ParentRetryEventID int64  `json:"parent_retry_event_id"`
	}
	if json.Unmarshal(snapshot.Extra, &extra) != nil ||
		json.Unmarshal(event.RecordSnapshot, &meta) != nil ||
		meta.ReviewKind != manualReviewKindPreSubmitAfterRetry ||
		!historicalPreSubmitReviewCandidate(snapshot, extra) {
		return ErrManualReviewEvidenceMissing
	}
	parent, err := priorManualRetryEvent(tx, snapshot)
	if err != nil || parent.ID != meta.ParentRetryEventID {
		return ErrManualReviewEvidenceMissing
	}
	return nil
}

func retryUsedForReview(tx *gorm.DB, rec publish.Record, reviewID int64) (bool, error) {
	var count int64
	err := tx.Model(&ManualRecordEvent{}).
		Where("tenant_id = ? AND record_id = ? AND review_id = ? AND action = ?",
			rec.TenantID, rec.ID, reviewID, "retry").Count(&count).Error
	return count != 0, err
}

func riskConfirmedSnapshot(raw []byte) ([]byte, error) {
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return nil, err
	}
	snapshot["duplicate_publish_risk_confirmed"] = json.RawMessage("true")
	return json.Marshal(snapshot)
}

func preSubmitReviewSnapshot(raw []byte, parentRetryID int64) ([]byte, error) {
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return nil, err
	}
	kind, _ := json.Marshal(manualReviewKindPreSubmitAfterRetry)
	parent, _ := json.Marshal(parentRetryID)
	snapshot["manual_review_kind"] = kind
	snapshot["parent_retry_event_id"] = parent
	return json.Marshal(snapshot)
}

// ManualReviewActionsForRecord reports eligibility; mutations recheck under a row lock.
func (s *Service) ManualReviewActionsForRecord(rec publish.Record) (ManualReviewActions, error) {
	state := ManualReviewActions{ReviewBlockReason: "record_not_reviewable", RetryBlockReason: "review_required"}
	var ex recordExtra
	if json.Unmarshal(rec.Extra, &ex) != nil {
		return state, nil
	}
	if ex.Acceptance {
		state.ReviewBlockReason, state.RetryBlockReason = "acceptance_locked", "acceptance_locked"
		return state, nil
	}
	if rec.ErrorCode == "verification_revoked" {
		state.ReviewBlockReason = "verification_revoked"
	} else if rec.PlatformPostID != "" || rec.PublishedURL != "" || rec.PublishedAt != nil {
		state.ReviewBlockReason = "receipt_exists"
	} else if ex.Verification != nil && ex.Verification.Stage == "auto_checking" {
		state.ReviewBlockReason = "auto_checking"
	} else if ex.ManualReview != nil {
		state.ReviewBlockReason = "already_reviewed"
	} else if historicalPreSubmitReviewCandidate(rec, ex) {
		if _, err := priorManualRetryEvent(s.db, rec); err == nil {
			state.CanReview, state.ReviewBlockReason = true, ""
			state.ReviewKind = manualReviewKindPreSubmitAfterRetry
		} else if errors.Is(err, ErrManualReviewEvidenceMissing) {
			state.ReviewBlockReason = "review_evidence_missing"
		} else {
			return state, err
		}
	} else if !RecordHasFinalSubmitEvidence(rec) {
		state.ReviewBlockReason = "not_final_submit_record"
	} else if manualReviewEligible(rec, ex) {
		state.CanReview, state.ReviewBlockReason = true, ""
		state.ReviewKind = manualReviewKindFinalSubmit
	}
	if state.CanReview || (rec.Status == publish.StatusFailed && rec.ErrorCode == "manual_review_failed" &&
		ex.ManualReview != nil && ex.ManualReview.Outcome == "failed") {
		locked, err := s.acceptanceRecordLockedTx(s.db, rec.TenantID, rec.ID)
		if err != nil {
			return state, err
		}
		if locked {
			state.CanReview = false
			state.ReviewBlockReason, state.RetryBlockReason = "acceptance_locked", "acceptance_locked"
			return state, nil
		}
	}
	if ex.Kind != "selfmedia" || rec.Status != publish.StatusFailed || rec.ErrorCode != "manual_review_failed" ||
		ex.ManualReview == nil || ex.ManualReview.Outcome != "failed" {
		return state, nil
	}
	if rec.PlatformPostID != "" || rec.PublishedURL != "" || rec.PublishedAt != nil {
		state.RetryBlockReason = "receipt_exists"
		return state, nil
	}
	if err := failedReviewEvent(s.db, rec, ex.ManualReview.ID); err != nil {
		if errors.Is(err, ErrManualReviewEvidenceMissing) {
			state.RetryBlockReason = "review_evidence_missing"
			return state, nil
		}
		return state, err
	}
	used, err := retryUsedForReview(s.db, rec, ex.ManualReview.ID)
	if err != nil {
		return state, err
	}
	if used {
		state.RetryBlockReason = "retry_already_used"
		return state, nil
	}
	state.CanRetry, state.RetryBlockReason = true, ""
	return state, nil
}

func (s *Service) acceptanceRecordLockedTx(tx *gorm.DB, tenantID, recordID int64) (bool, error) {
	var count int64
	err := tx.Table("selfmedia_acceptance_attempts").
		Where("tenant_id = ? AND record_id = ?", tenantID, recordID).Count(&count).Error
	return count > 0, err
}

func (s *Service) ManualReviewRecord(tenantID, recordID, userID int64, outcome, expectedToken string) error {
	return s.ManualReviewRecordWithEvidence(tenantID, recordID, userID, outcome, expectedToken, ManualReviewEvidence{})
}

func (s *Service) ManualReviewRecordWithEvidence(tenantID, recordID, userID int64, outcome, expectedToken string, evidence ManualReviewEvidence) error {
	if tenantID <= 0 || recordID <= 0 || userID <= 0 ||
		(outcome != "success" && outcome != "failed") || strings.TrimSpace(expectedToken) == "" {
		return ErrManualReviewConflict
	}
	var reviewed publish.Record
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var rec publish.Record
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ? AND platform_code IN ?", recordID, tenantID, AllCodes()).First(&rec).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if ManualReviewToken(rec) != expectedToken {
			return ErrManualRecordStale
		}
		var ex recordExtra
		if json.Unmarshal(rec.Extra, &ex) != nil {
			return ErrManualReviewUnavailable
		}
		reviewKind := manualReviewKindFinalSubmit
		var parentRetryID int64
		if !manualReviewEligible(rec, ex) {
			if outcome != "failed" || !historicalPreSubmitReviewCandidate(rec, ex) {
				return ErrManualReviewUnavailable
			}
			parent, err := priorManualRetryEvent(tx, rec)
			if err != nil {
				return err
			}
			reviewKind, parentRetryID = manualReviewKindPreSubmitAfterRetry, parent.ID
		}
		// This choice means receipt was not confirmed; submission remains possible.
		if outcome == "failed" && !evidence.DuplicatePublishRiskConfirmed {
			return ErrManualRiskConfirmationRequired
		}
		desktopSuccess := outcome == "success" && rec.ExecutionChannel == publish.ExecutionDesktop
		if desktopSuccess {
			if err := validateDesktopManualReviewReceipt(rec, evidence, time.Now().UTC()); err != nil {
				return err
			}
			// A platform post ID identifies one public article even if the
			// tenant owns multiple accounts. Serialize all manual confirmations
			// within the tenant before checking for a reused receipt.
			var organization struct{ ID int64 }
			if err := tx.Table("organizations").Select("id").Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("id = ? AND deleted_at IS NULL", tenantID).Take(&organization).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrManualReviewConflict
				}
				return err
			}
			// Also ensure the recorded account still belongs to this tenant and
			// platform before assigning the public receipt to it.
			var account struct{ ID int64 }
			if err := tx.Table("platform_accounts").Select("id").
				Where("id = ? AND tenant_id = ? AND platform_code = ? AND deleted_at IS NULL",
					rec.AccountID, tenantID, rec.PlatformCode).Take(&account).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrManualReviewConflict
				}
				return err
			}
			var duplicate int64
			q := tx.Model(&publish.Record{}).Where("tenant_id = ? AND platform_code = ? AND id <> ?", tenantID, rec.PlatformCode, rec.ID)
			if evidence.PlatformPostID == "" && evidence.PublishedURL == "" {
				// Without a public post ID, a second protected attempt for this
				// article/account cannot be distinguished from the same submission.
				q = q.Where("article_id = ? AND account_id = ? AND (status IN ? OR final_submit_started_at IS NOT NULL)",
					rec.ArticleID, rec.AccountID, []string{publish.StatusSuccess, publish.StatusRunning, publish.StatusUnknown})
			} else {
				q = q.Where("(platform_post_id = ? OR published_url = ?)", evidence.PlatformPostID, evidence.PublishedURL)
			}
			if err := q.Count(&duplicate).Error; err != nil {
				return err
			}
			if duplicate != 0 {
				return ErrManualReviewConflict
			}
		}
		if locked, err := s.acceptanceRecordLockedTx(tx, tenantID, recordID); err != nil {
			return err
		} else if locked {
			return ErrAcceptanceLocked
		}
		previous, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		if outcome == "failed" {
			previous, err = riskConfirmedSnapshot(previous)
			if err != nil {
				return err
			}
			if reviewKind == manualReviewKindPreSubmitAfterRetry {
				previous, err = preSubmitReviewSnapshot(previous, parentRetryID)
				if err != nil {
					return err
				}
			}
		}
		if desktopSuccess {
			var snapshot map[string]json.RawMessage
			if err := json.Unmarshal(previous, &snapshot); err != nil {
				return err
			}
			receiptEvidence := map[string]any{
				"account_id": rec.AccountID, "article_id": rec.ArticleID,
				"platform_post_id": evidence.PlatformPostID, "published_url": evidence.PublishedURL,
				"exact_account_article_verified": true,
			}
			if pendingReviewReceipt(evidence) || observedIdentifiedReceipt(evidence) {
				receiptEvidence["platform_review_status"] = evidence.PlatformReviewStatus
				receiptEvidence["platform_observed_at"] = evidence.PlatformObservedAt.UTC()
			} else {
				receiptEvidence["platform_published_at"] = evidence.PlatformPublishedAt.UTC()
			}
			receipt, err := json.Marshal(receiptEvidence)
			if err != nil {
				return err
			}
			snapshot["manual_review_evidence"] = receipt
			previous, err = json.Marshal(snapshot)
			if err != nil {
				return err
			}
		}
		now := time.Now().UTC()
		event := ManualRecordEvent{TenantID: tenantID, RecordID: recordID, AttemptNo: rec.ManualAttemptNo,
			Action: outcome, ActorUserID: userID, HadFinalSubmitEvidence: RecordHasFinalSubmitEvidence(rec),
			RecordSnapshot: previous, CreatedAt: now}
		if err := tx.Create(&event).Error; err != nil {
			return err
		}
		ex.ManualReview = &manualRecordReview{ID: event.ID, Outcome: outcome, ReviewedAt: now, UserID: userID}
		if desktopSuccess {
			publishedAt := evidence.PlatformPublishedAt.UTC()
			ex.ManualReview.PlatformPostID = evidence.PlatformPostID
			ex.ManualReview.PublishedURL = evidence.PublishedURL
			if !pendingReviewReceipt(evidence) && !observedIdentifiedReceipt(evidence) {
				ex.ManualReview.PlatformPublishedAt = &publishedAt
			}
			if pendingReviewReceipt(evidence) || observedIdentifiedReceipt(evidence) {
				observedAt := evidence.PlatformObservedAt.UTC()
				ex.ManualReview.PlatformReviewStatus = evidence.PlatformReviewStatus
				ex.ManualReview.PlatformObservedAt = &observedAt
			}
			ex.ManualReview.ExactAccountArticleVerified = true
		}
		ex.CurrentStep = "人工核对确认平台已收稿"
		if desktopSuccess && pendingReviewReceipt(evidence) {
			ex.CurrentStep = "人工核对确认平台已收稿，审核中"
		}
		if desktopSuccess && observedPublishedReceipt(evidence) {
			ex.CurrentStep = "人工核对确认平台已发布"
		}
		if desktopSuccess && observedRejectedReceipt(evidence) {
			ex.CurrentStep = "人工核对确认平台已收稿，审核未通过"
		}
		updates := map[string]any{"status": publish.StatusSuccess, "error_code": "", "error_message": "",
			"current_step": ex.CurrentStep, "updated_at": now}
		if desktopSuccess {
			if evidence.PlatformPostID != "" && evidence.PublishedURL != "" {
				updates["platform_post_id"] = evidence.PlatformPostID
				updates["published_url"] = evidence.PublishedURL
				if !observedIdentifiedReceipt(evidence) {
					updates["published_at"] = evidence.PlatformPublishedAt.UTC()
				}
			}
		}
		if outcome == "failed" {
			ex.CurrentStep = "人工核对未确认收稿，可手动重发"
			updates["status"] = publish.StatusFailed
			updates["error_code"] = "manual_review_failed"
			updates["error_message"] = "企业管理员人工核对未确认收稿"
			updates["current_step"] = ex.CurrentStep
		}
		ex.StepHistory = append(ex.StepHistory, ex.CurrentStep)
		if len(ex.StepHistory) > maxStepHistory {
			ex.StepHistory = ex.StepHistory[len(ex.StepHistory)-maxStepHistory:]
		}
		extra, err := json.Marshal(ex)
		if err != nil {
			return err
		}
		updates["extra"] = extra
		if err := tx.Model(&publish.Record{}).Where("id = ? AND tenant_id = ?", recordID, tenantID).Updates(updates).Error; err != nil {
			return err
		}
		if outcome == "success" {
			if err := tx.Table("articles").Where("id = ? AND tenant_id = ? AND status = ?", rec.ArticleID, tenantID, "approved").
				Updates(map[string]any{"status": "published", "updated_at": now}).Error; err != nil {
				return err
			}
			reviewed = rec
		}
		return nil
	})
	if err != nil {
		return err
	}
	if reviewed.ID != 0 && reviewed.ExecutionChannel == publish.ExecutionDesktop {
		// A confirmed canary starts observation even when the platform has not
		// assigned a public URL yet. Admission still binds the exact record.
		if admission, gateErr := s.rolloutGateAdmission(reviewed, time.Now().UTC()); gateErr == nil && admission.Canary {
			_ = s.recordRolloutCanaryOutcome(reviewed, nil, time.Now().UTC())
		}
	}
	return nil
}

// ManualRetryRecord is the sole exception to the final-submit retry guard.
// An org admin must first mark this exact attempt failed, then explicitly
// request another submission. The prior checkpoint remains in the event log;
// ordinary dispatch, retry and delete continue to treat it as protected.
func (s *Service) ManualRetryRecord(tenantID, recordID, userID, reviewID int64, expectedToken string, riskConfirmed bool) error {
	if tenantID <= 0 || recordID <= 0 || userID <= 0 || reviewID <= 0 || strings.TrimSpace(expectedToken) == "" {
		return ErrManualRetryUnavailable
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var rec publish.Record
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ? AND platform_code IN ?", recordID, tenantID, AllCodes()).First(&rec).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if ManualReviewToken(rec) != expectedToken {
			return ErrManualRecordStale
		}
		if !riskConfirmed {
			return ErrManualRiskConfirmationRequired
		}
		if rec.Status != publish.StatusFailed {
			return ErrManualRetryUnavailable
		}
		var ex recordExtra
		if json.Unmarshal(rec.Extra, &ex) != nil || ex.Kind != "selfmedia" || ex.ManualReview == nil ||
			ex.ManualReview.ID != reviewID || ex.ManualReview.Outcome != "failed" || ex.Acceptance ||
			rec.ErrorCode != "manual_review_failed" ||
			rec.PlatformPostID != "" || rec.PublishedURL != "" || rec.PublishedAt != nil {
			return ErrManualRetryUnavailable
		}
		if err := failedReviewEvent(tx, rec, reviewID); err != nil {
			return err
		}
		var reviewedEvent ManualRecordEvent
		if err := tx.Select("had_final_submit_evidence").
			Where("id = ? AND tenant_id = ? AND record_id = ?", reviewID, tenantID, recordID).
			Take(&reviewedEvent).Error; err != nil {
			return err
		}
		used, err := retryUsedForReview(tx, rec, reviewID)
		if err != nil {
			return err
		}
		if used {
			return ErrManualRetryAlreadyUsed
		}
		if locked, err := s.acceptanceRecordLockedTx(tx, tenantID, recordID); err != nil {
			return err
		} else if locked {
			return ErrAcceptanceLocked
		}
		if rec.ExecutionChannel == publish.ExecutionOnline {
			if err := s.requireOnlineTx(tx, tenantID); err != nil {
				return err
			}
		}
		if err := s.lockArticleAndRejectCompetingSubmit(tx, rec); err != nil {
			if errors.Is(err, errCompetingSubmit) {
				return ErrManualReviewConflict
			}
			return err
		}
		previous, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		previous, err = riskConfirmedSnapshot(previous)
		if err != nil {
			return err
		}
		event := ManualRecordEvent{TenantID: tenantID, RecordID: recordID, AttemptNo: rec.ManualAttemptNo,
			Action: "retry", ReviewID: reviewID, ActorUserID: userID,
			HadFinalSubmitEvidence: reviewedEvent.HadFinalSubmitEvidence, RecordSnapshot: previous, CreatedAt: time.Now().UTC()}
		if err := tx.Create(&event).Error; err != nil {
			return err
		}
		updates := retryRecordUpdates(rec)
		var reset recordExtra
		if err := json.Unmarshal(updates["extra"].([]byte), &reset); err != nil {
			return err
		}
		reset.ManualReview = nil
		reset.Verification = nil
		reset.VerificationMethod = ""
		reset.VerificationConfirmedAt = nil
		reset.SubmissionReceipt = ""
		extra, err := json.Marshal(reset)
		if err != nil {
			return err
		}
		updates["extra"] = extra
		updates["manual_attempt_no"] = rec.ManualAttemptNo + 1
		res := tx.Model(&publish.Record{}).Where("id = ? AND tenant_id = ? AND status = ?", recordID, tenantID, publish.StatusFailed).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return fmt.Errorf("%w: retry state changed", ErrManualReviewConflict)
		}
		return nil
	})
}
