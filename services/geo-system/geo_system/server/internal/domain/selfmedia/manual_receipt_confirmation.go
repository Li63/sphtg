package selfmedia

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

// ManualReceiptConfirmation records a super-admin's read-only check of the
// exact account and article in a platform's content or review list. It never
// calls a publisher, changes a gate, or invents a platform post ID.
type ManualReceiptConfirmation struct {
	TenantID                    int64
	RecordID                    int64
	ArticleID                   int64
	AccountID                   int64
	PlatformCode                string
	EvidenceSource              string
	ExactAccountArticleVerified bool
	AdminUserID                 int64
	ClientIP                    string
	UserAgent                   string
}

const (
	manualReceiptContentList = "platform_content_list"
	manualReceiptReviewList  = "platform_review_list"
)

func validateManualReceiptConfirmation(input ManualReceiptConfirmation) error {
	if input.TenantID <= 0 || input.RecordID <= 0 || input.ArticleID <= 0 ||
		input.AccountID <= 0 || input.AdminUserID <= 0 || !input.ExactAccountArticleVerified {
		return fmt.Errorf("%w: exact account and article confirmation required", ErrUnknownVerificationRejected)
	}
	if input.PlatformCode == "" || strings.TrimSpace(input.PlatformCode) != input.PlatformCode || input.PlatformCode == "meiti" {
		return fmt.Errorf("%w: invalid platform", ErrUnknownVerificationRejected)
	}
	switch input.EvidenceSource {
	case manualReceiptContentList, manualReceiptReviewList:
		return nil
	default:
		return fmt.Errorf("%w: invalid manual evidence source", ErrUnknownVerificationRejected)
	}
}

func validateManualReceiptRecord(record publish.Record, input ManualReceiptConfirmation) error {
	if record.ExecutionChannel != publish.ExecutionOnline ||
		record.ArticleID != input.ArticleID || record.AccountID != input.AccountID ||
		record.PlatformCode != input.PlatformCode || record.PlatformCode == "meiti" ||
		record.FinalSubmitStartedAt == nil || record.PlatformPostID != "" || record.PublishedURL != "" ||
		!(record.Status == publish.StatusUnknown ||
			(record.Status == publish.StatusFailed &&
				(record.ErrorCode == "unknown" || record.ErrorCode == "submit_result_unknown"))) {
		return fmt.Errorf("%w: record is not an eligible unknown submission", ErrUnknownVerificationRejected)
	}
	return nil
}

// ConfirmUnknownReceiptManually is deliberately separate from automatic
// read-only reconciliation, which requires a stable platform post ID. A human
// confirmation is recorded in the existing JSON extra and admin audit table.
func (s *Service) ConfirmUnknownReceiptManually(input ManualReceiptConfirmation) error {
	if err := validateManualReceiptConfirmation(input); err != nil {
		return err
	}
	var articleID int64
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var record publish.Record
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ?", input.RecordID, input.TenantID).
			First(&record).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := validateManualReceiptRecord(record, input); err != nil {
			return err
		}
		var extra map[string]json.RawMessage
		if err := json.Unmarshal(record.Extra, &extra); err != nil || extra == nil {
			return fmt.Errorf("%w: record evidence missing", ErrUnknownVerificationRejected)
		}
		if _, exists := extra["manual_receipt_confirmation"]; exists {
			return fmt.Errorf("%w: record already manually confirmed", ErrUnknownVerificationRejected)
		}
		var kind string
		if err := json.Unmarshal(extra["kind"], &kind); err != nil || kind != "selfmedia" {
			return fmt.Errorf("%w: record is not selfmedia", ErrUnknownVerificationRejected)
		}
		now := time.Now()
		confirmation, err := json.Marshal(struct {
			Source      string    `json:"source"`
			AdminUserID int64     `json:"admin_user_id"`
			ConfirmedAt time.Time `json:"confirmed_at"`
		}{input.EvidenceSource, input.AdminUserID, now})
		if err != nil {
			return err
		}
		extra["manual_receipt_confirmation"] = confirmation
		extra["submission_receipt"] = json.RawMessage(`"manual_platform_receipt"`)
		extraJSON, err := json.Marshal(extra)
		if err != nil {
			return err
		}
		result := tx.Model(&publish.Record{}).
			Where("id = ? AND tenant_id = ? AND article_id = ? AND account_id = ? AND platform_code = ?",
				record.ID, record.TenantID, record.ArticleID, record.AccountID, record.PlatformCode).
			Where("final_submit_started_at IS NOT NULL AND platform_post_id = '' AND published_url = ''").
			Where("status = ? OR (status = ? AND error_code IN ?)", publish.StatusUnknown,
				publish.StatusFailed, []string{"unknown", "submit_result_unknown"}).
			Updates(map[string]any{
				"status": publish.StatusSuccess, "error_code": "", "error_message": "",
				"current_step": "人工核验确认平台已收稿", "extra": extraJSON, "updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("%w: record changed during manual confirmation", ErrUnknownVerificationRejected)
		}
		auditBody, err := json.Marshal(map[string]any{
			"evidence_source":                input.EvidenceSource,
			"exact_account_article_verified": true,
			"account_id":                     record.AccountID,
			"article_id":                     record.ArticleID,
			"platform_code":                  record.PlatformCode,
		})
		if err != nil {
			return err
		}
		if err := tx.Table("admin_audit_logs").Create(map[string]any{
			"admin_user_id": input.AdminUserID, "action": "confirm_selfmedia_submission",
			"target_type": "publish_record", "target_id": record.ID,
			"target_tenant_id": record.TenantID, "ip": input.ClientIP,
			"user_agent": input.UserAgent, "request_method": "POST",
			"request_path": "/api/v1/admin/selfmedia/records/:id/confirm-received",
			"request_body": auditBody, "response_status": 200, "created_at": now,
		}).Error; err != nil {
			return err
		}
		articleID = record.ArticleID
		return nil
	})
	if err != nil {
		return err
	}
	return s.articles.MarkPublished(input.TenantID, articleID)
}
