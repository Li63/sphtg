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

// RevokeAutomaticVerification corrects an automatic inference without
// releasing the durable final-submit checkpoint or enabling a new submission.
func (s *Service) RevokeAutomaticVerification(tenantID, recordID, adminUserID int64, reason, clientIP, userAgent string) error {
	reason = strings.TrimSpace(reason)
	if tenantID <= 0 || recordID <= 0 || adminUserID <= 0 || len([]rune(reason)) < 8 || len([]rune(reason)) > 500 {
		return fmt.Errorf("%w: correction reason required", ErrUnknownVerificationRejected)
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var record publish.Record
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ?", recordID, tenantID).First(&record).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if record.ExecutionChannel != publish.ExecutionOnline || record.Status != publish.StatusSuccess ||
			record.FinalSubmitStartedAt == nil {
			return fmt.Errorf("%w: record is not an automatic online confirmation", ErrUnknownVerificationRejected)
		}
		var extra map[string]json.RawMessage
		if err := json.Unmarshal(record.Extra, &extra); err != nil || extra == nil {
			return fmt.Errorf("%w: verification evidence missing", ErrUnknownVerificationRejected)
		}
		var method string
		if err := json.Unmarshal(extra["verification_method"], &method); err != nil ||
			(method != verificationMethodExact && method != verificationMethodUnique && method != verificationMethodLegacy) {
			return fmt.Errorf("%w: record was not automatically verified", ErrUnknownVerificationRejected)
		}
		if _, exists := extra["verification_revocation"]; exists {
			return fmt.Errorf("%w: correction already recorded", ErrUnknownVerificationRejected)
		}
		now := time.Now()
		correction, err := json.Marshal(map[string]any{
			"method": method, "reason": reason, "admin_user_id": adminUserID, "revoked_at": now,
			"platform_post_id": record.PlatformPostID, "published_url": record.PublishedURL,
		})
		if err != nil {
			return err
		}
		extra["verification_revocation"] = correction
		delete(extra, "verification_method")
		delete(extra, "verification_confirmed_at")
		progress, err := json.Marshal(unknownVerificationProgress{
			Stage: "failed", Reason: "verification_revoked", LastCheckedAt: &now,
		})
		if err != nil {
			return err
		}
		extra["verification"] = progress
		extra["current_step"] = json.RawMessage(`"自动核验误判已撤销，发布失败"`)
		extra["retry_safety"] = json.RawMessage(`"manual_action_required"`)
		encoded, err := json.Marshal(extra)
		if err != nil {
			return err
		}
		result := tx.Model(&publish.Record{}).
			Where("id = ? AND tenant_id = ? AND status = ? AND final_submit_started_at IS NOT NULL", recordID, tenantID, publish.StatusSuccess).
			Updates(map[string]any{
				"status": publish.StatusFailed, "error_code": "verification_revoked",
				"error_message": "自动核验结果已由管理员撤销",
				"current_step":  "自动核验误判已撤销，发布失败",
				"extra":         encoded, "updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("%w: record changed during correction", ErrUnknownVerificationRejected)
		}
		auditBody, err := json.Marshal(map[string]any{"reason": reason, "prior_method": method, "record_id": recordID})
		if err != nil {
			return err
		}
		return tx.Table("admin_audit_logs").Create(map[string]any{
			"admin_user_id": adminUserID, "action": "revoke_selfmedia_auto_verification",
			"target_type": "publish_record", "target_id": recordID,
			"target_tenant_id": tenantID, "ip": clientIP, "user_agent": userAgent,
			"request_method": "POST", "request_path": "/api/v1/admin/selfmedia/records/:id/revoke-auto-verification",
			"request_body": auditBody, "response_status": 200, "created_at": now,
		}).Error
	})
}
