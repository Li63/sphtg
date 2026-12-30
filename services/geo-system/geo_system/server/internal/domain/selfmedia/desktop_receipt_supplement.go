package selfmedia

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

const desktopReceiptSupplementAction = "receipt_supplement"

// The original ID-less success review is immutable. This only points to a
// later, append-only audit event with a platform-bound article URL.
type desktopReceiptSupplement struct {
	EventID int64 `json:"event_id"`
}

type DesktopReceiptSupplementInput struct {
	TenantID                    int64
	RecordID                    int64
	ArticleID                   int64
	AccountID                   int64
	PlatformCode                string
	ExpectedToken               string
	PlatformPostID              string
	PublishedURL                string
	PlatformReviewStatus        string
	PlatformObservedAt          time.Time
	EvidenceSource              string
	ExactAccountArticleVerified bool
	ActorUserID                 int64
}

type DesktopReceiptSupplementCandidate struct {
	RecordID              int64                         `json:"record_id"`
	TenantID              int64                         `json:"tenant_id"`
	ArticleID             int64                         `json:"article_id"`
	AccountID             int64                         `json:"account_id"`
	PlatformCode          string                        `json:"platform_code"`
	ExpectedToken         string                        `json:"expected_token,omitempty"`
	OriginalReviewEventID int64                         `json:"original_review_event_id"`
	Supplemented          bool                          `json:"supplemented"`
	SupplementEventID     int64                         `json:"supplement_event_id,omitempty"`
	Receipt               *DesktopReceiptSupplementView `json:"receipt,omitempty"`
}

type DesktopReceiptSupplementView struct {
	PlatformPostID       string    `json:"platform_post_id"`
	PublishedURL         string    `json:"published_url"`
	PlatformReviewStatus string    `json:"platform_review_status"`
	PlatformObservedAt   time.Time `json:"platform_observed_at"`
	EvidenceSource       string    `json:"evidence_source"`
}

type desktopReceiptSupplementEvidence struct {
	AccountID                   int64     `json:"account_id"`
	ArticleID                   int64     `json:"article_id"`
	PlatformCode                string    `json:"platform_code"`
	PlatformPostID              string    `json:"platform_post_id"`
	PublishedURL                string    `json:"published_url"`
	PlatformReviewStatus        string    `json:"platform_review_status"`
	PlatformObservedAt          time.Time `json:"platform_observed_at"`
	EvidenceSource              string    `json:"evidence_source"`
	ExactAccountArticleVerified bool      `json:"exact_account_article_verified"`
}

func desktopReceiptSupplementEligible(rec publish.Record, ex recordExtra) bool {
	return DesktopAutoSupported(rec.PlatformCode) &&
		ex.Kind == "selfmedia" && !ex.Acceptance && ex.ReceiptSupplement == nil &&
		ex.ManualReview != nil && ex.ManualReview.ID > 0 && ex.ManualReview.Outcome == "success" &&
		ex.ManualReview.ExactAccountArticleVerified && ex.ManualReview.PlatformReviewStatus == "pending_review" &&
		ex.ManualReview.PlatformPostID == "" && ex.ManualReview.PublishedURL == "" &&
		rec.ExecutionChannel == publish.ExecutionDesktop && rec.Status == publish.StatusSuccess &&
		rec.FinalSubmitStartedAt != nil && rec.PlatformPostID == "" && rec.PublishedURL == "" && rec.PublishedAt == nil
}

func desktopSupplementReviewStatusAllowed(platformCode, status string) bool {
	switch status {
	case "pending_review":
		return DesktopPublishSupported(platformCode)
	case "published":
		// Match the existing manual receipt exception for an observed
		// published article without a platform publication timestamp.
		return platformCode == "baijiahao"
	case "review_rejected":
		return DesktopPublishSupported(platformCode)
	default:
		return false
	}
}

func desktopSupplementURLAllowed(platformCode, raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || u.RawFragment != "" {
		return false
	}
	if platformCode != "baijiahao" {
		return u.RawQuery == "" && !u.ForceQuery
	}
	q := u.Query()
	if len(q) != 1 || u.ForceQuery {
		return false
	}
	for _, key := range []string{"id", "nid"} {
		if values, ok := q[key]; ok && len(values) == 1 && values[0] != "" {
			return true
		}
	}
	return false
}

func desktopOriginalIDLessSuccessAuditTx(tx *gorm.DB, rec publish.Record, ex recordExtra) (ManualRecordEvent, error) {
	if ex.ManualReview == nil || ex.ManualReview.ID <= 0 || ex.ManualReview.Outcome != "success" ||
		!ex.ManualReview.ExactAccountArticleVerified || ex.ManualReview.PlatformReviewStatus != "pending_review" ||
		ex.ManualReview.PlatformPostID != "" || ex.ManualReview.PublishedURL != "" {
		return ManualRecordEvent{}, ErrManualReviewConflict
	}
	var original ManualRecordEvent
	if err := tx.Where("id = ? AND tenant_id = ? AND record_id = ? AND action = ? AND had_final_submit_evidence = ?",
		ex.ManualReview.ID, rec.TenantID, rec.ID, "success", true).Take(&original).Error; err != nil {
		return ManualRecordEvent{}, ErrManualReviewConflict
	}
	var snapshot struct {
		Receipt struct {
			AccountID                   int64  `json:"account_id"`
			ArticleID                   int64  `json:"article_id"`
			PlatformPostID              string `json:"platform_post_id"`
			PublishedURL                string `json:"published_url"`
			PlatformReviewStatus        string `json:"platform_review_status"`
			ExactAccountArticleVerified bool   `json:"exact_account_article_verified"`
		} `json:"manual_review_evidence"`
	}
	if json.Unmarshal(original.RecordSnapshot, &snapshot) != nil || original.ActorUserID <= 0 ||
		snapshot.Receipt.AccountID != rec.AccountID || snapshot.Receipt.ArticleID != rec.ArticleID ||
		snapshot.Receipt.PlatformPostID != "" || snapshot.Receipt.PublishedURL != "" ||
		snapshot.Receipt.PlatformReviewStatus != "pending_review" ||
		!snapshot.Receipt.ExactAccountArticleVerified {
		return ManualRecordEvent{}, ErrManualReviewConflict
	}
	return original, nil
}

func validDesktopReceiptSupplement(rec publish.Record, ex recordExtra, in DesktopReceiptSupplementInput, now time.Time) bool {
	if in.TenantID <= 0 || in.RecordID <= 0 || in.ActorUserID <= 0 ||
		in.TenantID != rec.TenantID || in.RecordID != rec.ID ||
		in.AccountID != rec.AccountID || in.ArticleID != rec.ArticleID || in.PlatformCode != rec.PlatformCode ||
		!in.ExactAccountArticleVerified || !desktopReceiptSupplementEligible(rec, ex) ||
		in.EvidenceSource != manualReceiptContentList && in.EvidenceSource != manualReceiptReviewList ||
		!desktopSupplementReviewStatusAllowed(rec.PlatformCode, in.PlatformReviewStatus) ||
		in.PlatformObservedAt.IsZero() || in.PlatformObservedAt.Before(*rec.FinalSubmitStartedAt) ||
		in.PlatformObservedAt.Before(now.Add(-10*time.Minute)) || in.PlatformObservedAt.After(now.Add(time.Minute)) ||
		in.PlatformReviewStatus == "review_rejected" && strings.ContainsAny(in.PublishedURL, "?#") ||
		!desktopSupplementURLAllowed(rec.PlatformCode, in.PublishedURL) || len(in.PlatformPostID) > 120 || len(in.PublishedURL) > 500 {
		return false
	}
	id, url, err := normalizeDesktopSuccessEvidence(rec.PlatformCode, in.PlatformPostID, in.PublishedURL)
	return err == nil && id != "" && url != "" && id == in.PlatformPostID && url == in.PublishedURL
}

func (s *Service) DesktopReceiptSupplementCandidate(recordID int64) (DesktopReceiptSupplementCandidate, error) {
	if s == nil || s.db == nil || recordID <= 0 {
		return DesktopReceiptSupplementCandidate{}, ErrManualReviewConflict
	}
	var candidate DesktopReceiptSupplementCandidate
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var rec publish.Record
		if err := tx.Where("id = ?", recordID).Take(&rec).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		var ex recordExtra
		if json.Unmarshal(rec.Extra, &ex) != nil || ex.Kind != "selfmedia" || ex.Acceptance ||
			ex.ManualReview == nil || ex.ManualReview.ID <= 0 {
			return ErrManualReviewConflict
		}
		candidate = DesktopReceiptSupplementCandidate{RecordID: rec.ID, TenantID: rec.TenantID,
			ArticleID: rec.ArticleID, AccountID: rec.AccountID, PlatformCode: rec.PlatformCode,
			OriginalReviewEventID: ex.ManualReview.ID}
		if ex.ReceiptSupplement == nil {
			if !desktopReceiptSupplementEligible(rec, ex) {
				return ErrManualReviewConflict
			}
			candidate.ExpectedToken = ManualReviewToken(rec)
			return nil
		}
		if !DesktopAutoSupported(rec.PlatformCode) || rec.ExecutionChannel != publish.ExecutionDesktop ||
			rec.Status != publish.StatusSuccess || rec.FinalSubmitStartedAt == nil {
			return ErrManualReviewConflict
		}
		if _, err := desktopOriginalIDLessSuccessAuditTx(tx, rec, ex); err != nil {
			return err
		}
		event, err := desktopSupplementReceiptAuditTx(tx, rec, ex)
		if err != nil {
			return err
		}
		var snapshot struct {
			Receipt desktopReceiptSupplementEvidence `json:"receipt_supplement_evidence"`
		}
		if json.Unmarshal(event.RecordSnapshot, &snapshot) != nil {
			return ErrManualReviewConflict
		}
		candidate.Supplemented = true
		candidate.SupplementEventID = event.ID
		candidate.Receipt = &DesktopReceiptSupplementView{PlatformPostID: rec.PlatformPostID,
			PublishedURL: rec.PublishedURL, PlatformReviewStatus: snapshot.Receipt.PlatformReviewStatus,
			PlatformObservedAt: snapshot.Receipt.PlatformObservedAt, EvidenceSource: snapshot.Receipt.EvidenceSource}
		return nil
	})
	if err != nil {
		return DesktopReceiptSupplementCandidate{}, err
	}
	return candidate, nil
}

// SupplementDesktopReceipt never calls a publisher or changes an approval.
// It serializes receipt assignment across tenants on the existing desktop
// rollout setting row, then records the exact old state and new evidence.
func (s *Service) SupplementDesktopReceipt(in DesktopReceiptSupplementInput) (int64, error) {
	if s == nil || s.db == nil || strings.TrimSpace(in.ExpectedToken) == "" {
		return 0, ErrManualReviewConflict
	}
	var eventID int64
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var rec publish.Record
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ?", in.RecordID, in.TenantID).Take(&rec).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		var ex recordExtra
		if json.Unmarshal(rec.Extra, &ex) != nil || ManualReviewToken(rec) != in.ExpectedToken ||
			!validDesktopReceiptSupplement(rec, ex, in, time.Now().UTC()) {
			return ErrManualReviewConflict
		}
		// Match ConfirmDesktopAutoCanary's record-then-setting lock order.
		// The shared setting serializes cross-tenant receipt deduplication.
		var lock struct{ ID int64 }
		if err := tx.Table("system_settings").Select("id").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("category = ? AND setting_key = ?", settingsCategory, keyDesktopRolloutGateState).Take(&lock).Error; err != nil {
			return ErrManualReviewConflict
		}
		original, err := desktopOriginalIDLessSuccessAuditTx(tx, rec, ex)
		if err != nil {
			return err
		}
		var account struct{ ID int64 }
		if err := tx.Table("platform_accounts").Select("id").Where("id = ? AND tenant_id = ? AND platform_code = ? AND deleted_at IS NULL",
			rec.AccountID, rec.TenantID, rec.PlatformCode).Take(&account).Error; err != nil {
			return ErrManualReviewConflict
		}
		var duplicates int64
		if err := tx.Model(&publish.Record{}).Where("id <> ? AND platform_code = ? AND (platform_post_id = ? OR published_url = ?)",
			rec.ID, rec.PlatformCode, in.PlatformPostID, in.PublishedURL).Count(&duplicates).Error; err != nil {
			return err
		}
		if duplicates != 0 {
			return ErrManualReviewConflict
		}
		if err := tx.Model(&publish.Record{}).Where("id <> ? AND tenant_id = ? AND account_id = ? AND article_id = ? AND platform_code = ? AND (status IN ? OR final_submit_started_at IS NOT NULL)",
			rec.ID, rec.TenantID, rec.AccountID, rec.ArticleID, rec.PlatformCode,
			[]string{publish.StatusRunning, publish.StatusSuccess, publish.StatusUnknown}).Count(&duplicates).Error; err != nil {
			return err
		}
		if duplicates != 0 {
			return ErrManualReviewConflict
		}
		previous, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		var snapshot map[string]json.RawMessage
		if err := json.Unmarshal(previous, &snapshot); err != nil {
			return err
		}
		evidence := desktopReceiptSupplementEvidence{AccountID: rec.AccountID, ArticleID: rec.ArticleID,
			PlatformCode: rec.PlatformCode, PlatformPostID: in.PlatformPostID, PublishedURL: in.PublishedURL,
			PlatformReviewStatus: in.PlatformReviewStatus, PlatformObservedAt: in.PlatformObservedAt.UTC(),
			EvidenceSource: in.EvidenceSource, ExactAccountArticleVerified: true}
		encoded, err := json.Marshal(evidence)
		if err != nil {
			return err
		}
		snapshot["receipt_supplement_evidence"] = encoded
		previous, err = json.Marshal(snapshot)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		event := ManualRecordEvent{TenantID: rec.TenantID, RecordID: rec.ID, AttemptNo: rec.ManualAttemptNo,
			Action: desktopReceiptSupplementAction, ReviewID: original.ID, ActorUserID: in.ActorUserID,
			HadFinalSubmitEvidence: true, RecordSnapshot: previous, CreatedAt: now}
		if err := tx.Create(&event).Error; err != nil {
			return err
		}
		ex.ReceiptSupplement = &desktopReceiptSupplement{EventID: event.ID}
		ex.CurrentStep = "管理员补录平台收稿凭证"
		ex.StepHistory = append(ex.StepHistory, ex.CurrentStep)
		if len(ex.StepHistory) > maxStepHistory {
			ex.StepHistory = ex.StepHistory[len(ex.StepHistory)-maxStepHistory:]
		}
		extra, err := json.Marshal(ex)
		if err != nil {
			return err
		}
		result := tx.Model(&publish.Record{}).Where("id = ? AND tenant_id = ? AND status = ? AND platform_post_id = '' AND published_url = ''",
			rec.ID, rec.TenantID, publish.StatusSuccess).Updates(map[string]any{
			"platform_post_id": in.PlatformPostID, "published_url": in.PublishedURL,
			"current_step": ex.CurrentStep, "extra": extra, "updated_at": now,
		})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrManualReviewConflict
		}
		eventID = event.ID
		return nil
	})
	return eventID, err
}

// A supplemented receipt is valid only when the immutable event and the
// current record agree. The event timestamp, not the earlier ID-less success,
// anchors the automatic-rollout observation period.
func desktopSupplementReceiptAuditTx(tx *gorm.DB, rec publish.Record, ex recordExtra) (ManualRecordEvent, error) {
	if ex.ReceiptSupplement == nil || ex.ReceiptSupplement.EventID <= 0 ||
		ex.ManualReview == nil || ex.ManualReview.Outcome != "success" ||
		ex.ManualReview.PlatformReviewStatus != "pending_review" ||
		rec.PlatformPostID == "" || rec.PublishedURL == "" || rec.PublishedAt != nil || rec.FinalSubmitStartedAt == nil {
		return ManualRecordEvent{}, ErrManualReviewConflict
	}
	var event ManualRecordEvent
	if err := tx.Where("id = ? AND tenant_id = ? AND record_id = ? AND action = ? AND review_id = ? AND had_final_submit_evidence = ?",
		ex.ReceiptSupplement.EventID, rec.TenantID, rec.ID, desktopReceiptSupplementAction,
		ex.ManualReview.ID, true).Take(&event).Error; err != nil {
		return ManualRecordEvent{}, ErrManualReviewConflict
	}
	var snapshot struct {
		ID                   int64      `json:"id"`
		TenantID             int64      `json:"tenant_id"`
		AccountID            int64      `json:"account_id"`
		ArticleID            int64      `json:"article_id"`
		PlatformCode         string     `json:"platform_code"`
		ExecutionChannel     string     `json:"execution_channel"`
		Status               string     `json:"status"`
		FinalSubmitStartedAt *time.Time `json:"final_submit_started_at"`
		PlatformPostID       string     `json:"platform_post_id"`
		PublishedURL         string     `json:"published_url"`
		Extra                struct {
			ManualReview      *manualRecordReview       `json:"manual_review"`
			ReceiptSupplement *desktopReceiptSupplement `json:"receipt_supplement"`
		} `json:"extra"`
		Receipt desktopReceiptSupplementEvidence `json:"receipt_supplement_evidence"`
	}
	if json.Unmarshal(event.RecordSnapshot, &snapshot) != nil || event.ActorUserID <= 0 || event.CreatedAt.IsZero() ||
		snapshot.ID != rec.ID || snapshot.TenantID != rec.TenantID ||
		snapshot.AccountID != rec.AccountID || snapshot.ArticleID != rec.ArticleID || snapshot.PlatformCode != rec.PlatformCode ||
		snapshot.ExecutionChannel != publish.ExecutionDesktop || snapshot.Status != publish.StatusSuccess ||
		snapshot.FinalSubmitStartedAt == nil || !snapshot.FinalSubmitStartedAt.Equal(*rec.FinalSubmitStartedAt) ||
		snapshot.PlatformPostID != "" || snapshot.PublishedURL != "" || snapshot.Extra.ReceiptSupplement != nil ||
		snapshot.Extra.ManualReview == nil || snapshot.Extra.ManualReview.ID != ex.ManualReview.ID ||
		snapshot.Extra.ManualReview.Outcome != "success" || snapshot.Extra.ManualReview.PlatformReviewStatus != "pending_review" ||
		snapshot.Receipt.AccountID != rec.AccountID || snapshot.Receipt.ArticleID != rec.ArticleID ||
		snapshot.Receipt.PlatformCode != rec.PlatformCode || snapshot.Receipt.PlatformPostID != rec.PlatformPostID ||
		snapshot.Receipt.PublishedURL != rec.PublishedURL || !snapshot.Receipt.ExactAccountArticleVerified ||
		snapshot.Receipt.EvidenceSource != manualReceiptContentList && snapshot.Receipt.EvidenceSource != manualReceiptReviewList ||
		!desktopSupplementReviewStatusAllowed(rec.PlatformCode, snapshot.Receipt.PlatformReviewStatus) ||
		snapshot.Receipt.PlatformObservedAt.IsZero() || snapshot.Receipt.PlatformObservedAt.Before(*rec.FinalSubmitStartedAt) ||
		snapshot.Receipt.PlatformObservedAt.After(event.CreatedAt.Add(time.Minute)) ||
		snapshot.Receipt.PlatformObservedAt.Before(event.CreatedAt.Add(-10*time.Minute)) ||
		snapshot.Receipt.PlatformReviewStatus == "review_rejected" && strings.ContainsAny(rec.PublishedURL, "?#") {
		return ManualRecordEvent{}, ErrManualReviewConflict
	}
	id, url, err := normalizeDesktopSuccessEvidence(rec.PlatformCode, rec.PlatformPostID, rec.PublishedURL)
	if err != nil || id != rec.PlatformPostID || url != rec.PublishedURL ||
		!desktopSupplementURLAllowed(rec.PlatformCode, rec.PublishedURL) {
		return ManualRecordEvent{}, ErrManualReviewConflict
	}
	return event, nil
}
