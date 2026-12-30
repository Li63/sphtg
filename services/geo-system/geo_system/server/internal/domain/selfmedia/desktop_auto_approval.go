package selfmedia

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
)

const (
	DesktopAutoApproved         = "approved"
	DesktopAutoRevoked          = "revoked"
	minDesktopAutoRevision      = "0.2.27"
	minDesktopBatchAutoRevision = "0.2.94"
)

var desktopAutoPlatforms = map[string]struct{}{
	"csdn": {}, "baijiahao": {}, "sohu": {}, "toutiao": {}, "jianshu": {},
	"zhihu": {}, "eastmoney": {},
}

func DesktopAutoSupported(code string) bool {
	_, ok := desktopAutoPlatforms[code]
	return ok
}

// The event log is append-only. The separate singleton is the lock target at
// claim and checkpoint, so a concurrent revocation cannot race past either.
type DesktopAutoApprovalEvent struct {
	ID                      int64     `gorm:"primaryKey" json:"id"`
	PlatformCode            string    `gorm:"size:40;not null;index" json:"platform_code"`
	Status                  string    `gorm:"size:16;not null" json:"status"`
	MinimumExecutorRevision string    `gorm:"size:40;not null;default:''" json:"minimum_executor_revision"`
	EvidenceURL             string    `gorm:"size:500;not null;default:''" json:"evidence_url"`
	EvidenceSHA256          string    `gorm:"type:char(64);not null;default:''" json:"evidence_sha256"`
	Reason                  string    `gorm:"size:500;not null;default:''" json:"reason"`
	CanaryRecordID          int64     `gorm:"not null;default:0" json:"canary_record_id"`
	ActorUserID             int64     `gorm:"not null" json:"actor_user_id"`
	CreatedAt               time.Time `gorm:"not null" json:"created_at"`
}

func (DesktopAutoApprovalEvent) TableName() string { return "desktop_platform_auto_approval_events" }

type DesktopAutoApprovalState struct {
	PlatformCode string    `gorm:"size:40;primaryKey" json:"platform_code"`
	Status       string    `gorm:"size:16;not null;default:'revoked'" json:"status"`
	EventID      int64     `gorm:"not null;default:0" json:"event_id"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type DesktopAutoCanaryConfirmationEvent struct {
	ID                   int64     `gorm:"primaryKey" json:"id"`
	PlatformCode         string    `gorm:"size:40;not null;index" json:"platform_code"`
	CanaryRecordID       int64     `gorm:"not null" json:"canary_record_id"`
	ManualReviewEventID  int64     `gorm:"not null" json:"manual_review_event_id"`
	ActorUserID          int64     `gorm:"not null" json:"actor_user_id"`
	ObservationStartedAt time.Time `gorm:"not null" json:"observation_started_at"`
	CreatedAt            time.Time `gorm:"not null" json:"created_at"`
}

func (DesktopAutoCanaryConfirmationEvent) TableName() string {
	return "desktop_auto_canary_confirmation_events"
}

func (DesktopAutoApprovalState) TableName() string { return "desktop_platform_auto_approval_states" }

type DesktopAutoApproval struct {
	PlatformCode            string    `json:"platform_code"`
	Status                  string    `json:"status"`
	MinimumExecutorRevision string    `json:"minimum_executor_revision,omitempty"`
	EvidenceURL             string    `json:"evidence_url,omitempty"`
	EvidenceSHA256          string    `json:"evidence_sha256,omitempty"`
	CanaryRecordID          int64     `json:"canary_record_id,omitempty"`
	ApprovedBy              int64     `json:"approved_by,omitempty"`
	ApprovedAt              time.Time `json:"approved_at,omitempty"`
}

func desktopAutoEventValid(state DesktopAutoApprovalState, event DesktopAutoApprovalEvent) bool {
	return state.Status == DesktopAutoApproved && state.EventID == event.ID &&
		state.PlatformCode == event.PlatformCode && event.Status == DesktopAutoApproved &&
		DesktopRevisionAtLeast(event.MinimumExecutorRevision, minDesktopAutoRevision) &&
		desktopEvidenceURL(event.EvidenceURL) && desktopEvidenceSHA256Pattern.MatchString(event.EvidenceSHA256) &&
		event.CanaryRecordID > 0 && event.ActorUserID > 0 && !event.CreatedAt.IsZero()
}

func desktopAutoObservationMature(startedAt, receiptUpdatedAt, now time.Time) bool {
	return !startedAt.IsZero() && !receiptUpdatedAt.IsZero() &&
		!now.Before(startedAt.Add(rolloutObservationPeriod)) &&
		!now.Before(receiptUpdatedAt.Add(rolloutObservationPeriod))
}

// An audited content-list receipt can prove platform acceptance without an
// exact platform publish time. Moderation rejection is still an accepted
// submission; the review event starts observation without fabricating a time.
func desktopAutoObservedIdentifiedReceipt(rec publish.Record, review *manualRecordReview,
	snapshotStatus string, snapshotObservedAt time.Time) bool {
	if review == nil {
		return false
	}
	validStatus := (rec.PlatformCode == "baijiahao" && review.PlatformReviewStatus == "published") ||
		(DesktopPublishSupported(rec.PlatformCode) && review.PlatformReviewStatus == "review_rejected")
	return validStatus && rec.PublishedAt == nil && rec.PlatformPostID != "" && rec.PublishedURL != "" &&
		rec.FinalSubmitStartedAt != nil && review.Outcome == "success" &&
		review.ExactAccountArticleVerified &&
		review.PlatformObservedAt != nil && review.PlatformPostID == rec.PlatformPostID &&
		review.PublishedURL == rec.PublishedURL && snapshotStatus == review.PlatformReviewStatus &&
		!snapshotObservedAt.IsZero() &&
		snapshotObservedAt.Equal(*review.PlatformObservedAt) &&
		!snapshotObservedAt.Before(*rec.FinalSubmitStartedAt) &&
		!snapshotObservedAt.After(rec.UpdatedAt.Add(5*time.Minute))
}

func desktopAutoAdmissionTx(tx *gorm.DB, platformCode, revision string) (bool, error) {
	if !DesktopAutoSupported(platformCode) || !DesktopRevisionAtLeast(revision, minDesktopAutoRevision) {
		return false, nil
	}
	var state DesktopAutoApprovalState
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("platform_code = ?", platformCode).Take(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if state.Status != DesktopAutoApproved || state.EventID <= 0 {
		return false, nil
	}
	var event DesktopAutoApprovalEvent
	if err := tx.Where("id = ?", state.EventID).Take(&event).Error; err != nil {
		return false, err
	}
	return desktopAutoEventValid(state, event) && DesktopRevisionAtLeast(revision, event.MinimumExecutorRevision), nil
}

// A manual batch start is an explicit request to finish every eligible task in
// that drain. An administrator's explicit revoke remains an emergency stop;
// the absence of a platform-wide approval does not turn a clicked batch into
// per-article manual mode. Older clients cannot request this path.
func desktopBatchAutoAdmissionTx(tx *gorm.DB, platformCode, revision string) (bool, error) {
	if !DesktopAutoSupported(platformCode) || !DesktopRevisionAtLeast(revision, minDesktopBatchAutoRevision) {
		return false, nil
	}
	var state DesktopAutoApprovalState
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("platform_code = ?", platformCode).Take(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if state.Status == DesktopAutoRevoked {
		return state.EventID == 0, nil
	}
	if state.Status != DesktopAutoApproved || state.EventID <= 0 {
		return false, nil
	}
	var event DesktopAutoApprovalEvent
	if err := tx.Where("id = ?", state.EventID).Take(&event).Error; err != nil {
		return false, err
	}
	return desktopAutoEventValid(state, event) && DesktopRevisionAtLeast(revision, event.MinimumExecutorRevision), nil
}

func desktopFinalAutoAdmissionTx(tx *gorm.DB, lease *DesktopPublishLease, platformCode, revision string) (bool, error) {
	if lease != nil && lease.FinalSubmitMode == DesktopFinalSubmitBatchAuto {
		return desktopBatchAutoAdmissionTx(tx, platformCode, revision)
	}
	return desktopAutoAdmissionTx(tx, platformCode, revision)
}

func (s *Service) DesktopAutoApproval(code string) (DesktopAutoApproval, error) {
	result := DesktopAutoApproval{PlatformCode: code, Status: DesktopAutoRevoked}
	if !DesktopAutoSupported(code) {
		return result, errors.New("未知桌面自动发布平台")
	}
	if s == nil || s.db == nil {
		return result, errors.New("desktop auto approval database unavailable")
	}
	var state DesktopAutoApprovalState
	if err := s.db.Where("platform_code = ?", code).Take(&state).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return result, nil
	} else if err != nil {
		return result, err
	}
	if state.Status != DesktopAutoApproved || state.EventID <= 0 {
		return result, nil
	}
	var event DesktopAutoApprovalEvent
	if err := s.db.Where("id = ?", state.EventID).Take(&event).Error; err != nil {
		return result, err
	}
	if !desktopAutoEventValid(state, event) {
		return result, errors.New("桌面自动发布批准证据无效")
	}
	return DesktopAutoApproval{PlatformCode: code, Status: DesktopAutoApproved,
		MinimumExecutorRevision: event.MinimumExecutorRevision, EvidenceURL: event.EvidenceURL,
		EvidenceSHA256: event.EvidenceSHA256, CanaryRecordID: event.CanaryRecordID,
		ApprovedBy: event.ActorUserID, ApprovedAt: event.CreatedAt}, nil
}

func (s *Service) DesktopAutoApprovalHistory(code string) ([]DesktopAutoApprovalEvent, error) {
	if !DesktopAutoSupported(code) || s == nil || s.db == nil {
		return nil, errors.New("平台或批准数据库无效")
	}
	var events []DesktopAutoApprovalEvent
	err := s.db.Where("platform_code = ?", code).Order("id DESC").Find(&events).Error
	return events, err
}

func (s *Service) SetDesktopAutoApproval(code, status, revision, evidenceURL, evidenceSHA256, reason string, actorUserID int64) (DesktopAutoApproval, error) {
	if !DesktopAutoSupported(code) || actorUserID <= 0 {
		return DesktopAutoApproval{}, errors.New("平台或管理员身份无效")
	}
	if status != DesktopAutoApproved && status != DesktopAutoRevoked {
		return DesktopAutoApproval{}, errors.New("状态只能为 approved 或 revoked")
	}
	if len(reason) > 500 {
		return DesktopAutoApproval{}, errors.New("原因过长")
	}
	if status == DesktopAutoApproved {
		if !DesktopRevisionAtLeast(revision, minDesktopAutoRevision) {
			return DesktopAutoApproval{}, fmt.Errorf("自动发布最低客户端版本必须不低于 %s", minDesktopAutoRevision)
		}
		if !desktopEvidenceURL(evidenceURL) || !desktopEvidenceSHA256Pattern.MatchString(evidenceSHA256) {
			return DesktopAutoApproval{}, errors.New("批准证据需要 HTTPS 报告地址和小写 SHA-256")
		}
	} else if strings.TrimSpace(reason) == "" {
		return DesktopAutoApproval{}, errors.New("撤销批准必须说明原因")
	}
	if s == nil || s.db == nil {
		return DesktopAutoApproval{}, errors.New("desktop auto approval database unavailable")
	}
	now := time.Now().UTC()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var state DesktopAutoApprovalState
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("platform_code = ?", code).Take(&state).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			state = DesktopAutoApprovalState{PlatformCode: code, Status: DesktopAutoRevoked, UpdatedAt: now}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&state).Error; err != nil {
				return err
			}
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("platform_code = ?", code).Take(&state).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		canaryID := int64(0)
		if status == DesktopAutoApproved {
			var err error
			canaryID, err = desktopAutoCanaryReadyTx(tx, code, now)
			if err != nil {
				return err
			}
			if err := s.requireNoActivePlatformCircuitTx(tx, code, now); err != nil {
				return errors.New("平台熔断未解除，禁止自动放量")
			}
		}
		event := DesktopAutoApprovalEvent{PlatformCode: code, Status: status, MinimumExecutorRevision: revision,
			EvidenceURL: evidenceURL, EvidenceSHA256: evidenceSHA256, Reason: reason,
			CanaryRecordID: canaryID, ActorUserID: actorUserID, CreatedAt: now}
		if err := tx.Create(&event).Error; err != nil {
			return err
		}
		return tx.Model(&DesktopAutoApprovalState{}).Where("platform_code = ?", code).
			Updates(map[string]any{"status": status, "event_id": event.ID, "updated_at": now}).Error
	})
	if err != nil {
		return DesktopAutoApproval{}, err
	}
	return s.DesktopAutoApproval(code)
}

// Approval is based only on server-persisted, one-record desktop success and
// its observation period. The online rollout config remains untouched.
func desktopAutoCanaryReadyTx(tx *gorm.DB, code string, now time.Time) (int64, error) {
	var acceptance DesktopAcceptanceEvent
	if err := tx.Where("platform_code = ?", code).Order("id DESC").Take(&acceptance).Error; err != nil || !validDesktopAcceptanceEvent(acceptance) {
		return 0, errors.New("平台桌面验收未通过")
	}
	var row systemsettings.Setting
	if err := tx.Where("category = ? AND setting_key = ?", settingsCategory, keyDesktopRolloutGateConfig).Take(&row).Error; err != nil {
		return 0, errors.New("平台缺少单记录灰度配置")
	}
	configs, err := decodeRolloutGateConfig(row.SettingValue)
	if err != nil {
		return 0, err
	}
	cfg := configs[code]
	if (cfg.Phase != rolloutPhaseCanary && cfg.Phase != rolloutPhaseOpen) || cfg.CanaryRecordID <= 0 || cfg.CanaryAccountID <= 0 {
		return 0, errors.New("平台尚未配置有效单记录灰度")
	}
	var rec publish.Record
	if err := tx.Where("id = ? AND platform_code = ? AND account_id = ? AND execution_channel = ?", cfg.CanaryRecordID, code, cfg.CanaryAccountID, publish.ExecutionDesktop).Take(&rec).Error; err != nil {
		return 0, errors.New("平台灰度记录与配置不匹配")
	}
	if rec.Status != publish.StatusSuccess || rec.FinalSubmitStartedAt == nil ||
		rec.PlatformPostID == "" || rec.PublishedURL == "" ||
		rec.UpdatedAt.IsZero() {
		return 0, errors.New("平台灰度未成功或缺少收稿凭证")
	}
	var stateRow systemsettings.Setting
	if err := tx.Where("category = ? AND setting_key = ?", settingsCategory, keyDesktopRolloutGateState).Take(&stateRow).Error; err != nil {
		return 0, errors.New("平台缺少可信观察状态")
	}
	states, err := decodeRolloutGateState(stateRow.SettingValue)
	if err != nil {
		return 0, err
	}
	state := states[code]
	if state.Status != rolloutStateObserving || state.CanaryRecordID != rec.ID || state.CanaryAccountID != rec.AccountID ||
		!desktopAutoObservationMature(state.ObservationStartedAt, rec.UpdatedAt, now) {
		return 0, errors.New("平台灰度未成功或观察未满24小时")
	}
	if _, _, err := normalizeDesktopSuccessEvidence(code, rec.PlatformPostID, rec.PublishedURL); err != nil {
		return 0, errors.New("平台灰度缺少可核对的收稿凭证")
	}
	var competing []publish.Record
	if err := tx.Where("id <> ? AND tenant_id = ? AND account_id = ? AND article_id = ? AND platform_code = ?",
		rec.ID, rec.TenantID, rec.AccountID, rec.ArticleID, code).Find(&competing).Error; err != nil {
		return 0, err
	}
	for _, other := range competing {
		if other.Status == publish.StatusRunning || other.Status == publish.StatusSuccess ||
			other.Status == publish.StatusUnknown || RecordHasFinalSubmitEvidence(other) {
			return 0, errors.New("灰度账号与文章存在重复发布记录")
		}
	}
	var reusedReceipt int64
	if err := tx.Model(&publish.Record{}).Where("id <> ? AND platform_code = ? AND (platform_post_id = ? OR published_url = ?)",
		rec.ID, code, rec.PlatformPostID, rec.PublishedURL).Count(&reusedReceipt).Error; err != nil {
		return 0, err
	}
	if reusedReceipt > 0 {
		return 0, errors.New("平台收稿凭证已被其他记录使用")
	}
	var completeCount int64
	if err := tx.Model(&DesktopPublishEvent{}).Where("record_id = ? AND tenant_id = ? AND event_type = ?",
		rec.ID, rec.TenantID, "publish_complete").Count(&completeCount).Error; err != nil {
		return 0, err
	}
	if completeCount == 0 || rec.PublishedAt == nil {
		var extra recordExtra
		if err := json.Unmarshal(rec.Extra, &extra); err != nil || extra.ManualReview == nil ||
			extra.ManualReview.Outcome != "success" || !extra.ManualReview.ExactAccountArticleVerified {
			return 0, errors.New("平台灰度缺少服务端收稿审计")
		}
		if extra.ReceiptSupplement != nil {
			event, err := desktopSupplementReceiptAuditTx(tx, rec, extra)
			if err != nil || !event.CreatedAt.UTC().Equal(state.ObservationStartedAt) {
				return 0, errors.New("平台灰度缺少可信的补录收稿凭证")
			}
			var confirmation DesktopAutoCanaryConfirmationEvent
			if err := tx.Where("platform_code = ? AND canary_record_id = ? AND manual_review_event_id = ?",
				code, rec.ID, event.ID).Order("id DESC").Take(&confirmation).Error; err != nil ||
				!confirmation.ObservationStartedAt.Equal(state.ObservationStartedAt) {
				return 0, errors.New("平台灰度缺少补录收稿确认审计")
			}
		} else {
			if rec.PublishedAt == nil {
				if extra.ManualReview.PlatformObservedAt == nil ||
					!desktopAutoObservedIdentifiedReceipt(rec, extra.ManualReview,
						extra.ManualReview.PlatformReviewStatus, *extra.ManualReview.PlatformObservedAt) {
					return 0, errors.New("平台灰度缺少可信的人工收稿凭证")
				}
			}
			var confirmation DesktopAutoCanaryConfirmationEvent
			if err := tx.Where("platform_code = ? AND canary_record_id = ? AND manual_review_event_id = ?",
				code, rec.ID, extra.ManualReview.ID).Order("id DESC").Take(&confirmation).Error; err != nil ||
				!confirmation.ObservationStartedAt.Equal(state.ObservationStartedAt) {
				return 0, errors.New("平台灰度缺少人工收稿确认审计")
			}
		}
	}
	var bad int64
	if err := tx.Model(&publish.Record{}).Where("platform_code = ? AND execution_channel = ? AND status IN ? AND updated_at >= ?",
		code, publish.ExecutionDesktop, []string{publish.StatusFailed, publish.StatusUnknown}, state.ObservationStartedAt).
		Count(&bad).Error; err != nil {
		return 0, err
	}
	if bad > 0 {
		return 0, errors.New("观察期间存在失败或未知结果，禁止自动放量")
	}
	return rec.ID, nil
}

// ConfirmDesktopAutoCanary restores observation only from an already audited
// manual success receipt. It cannot manufacture a success or advance the
// observation clock to the current time on repeated calls.
func (s *Service) ConfirmDesktopAutoCanary(code string, actorUserID int64) (time.Time, error) {
	if !DesktopAutoSupported(code) || actorUserID <= 0 || s == nil || s.db == nil {
		return time.Time{}, errors.New("平台或管理员身份无效")
	}
	var startedAt time.Time
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var configRow systemsettings.Setting
		if err := tx.Where("category = ? AND setting_key = ?", settingsCategory, keyDesktopRolloutGateConfig).Take(&configRow).Error; err != nil {
			return errors.New("平台缺少单记录灰度配置")
		}
		configs, err := decodeRolloutGateConfig(configRow.SettingValue)
		if err != nil {
			return err
		}
		cfg := configs[code]
		if (cfg.Phase != rolloutPhaseCanary && cfg.Phase != rolloutPhaseOpen) || cfg.CanaryRecordID <= 0 || cfg.CanaryAccountID <= 0 {
			return errors.New("平台尚未配置有效单记录灰度")
		}
		var rec publish.Record
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND platform_code = ? AND account_id = ? AND execution_channel = ?",
			cfg.CanaryRecordID, code, cfg.CanaryAccountID, publish.ExecutionDesktop).Take(&rec).Error; err != nil {
			return errors.New("平台灰度记录与配置不匹配")
		}
		if rec.Status != publish.StatusSuccess || rec.FinalSubmitStartedAt == nil || rec.PlatformPostID == "" ||
			rec.PublishedURL == "" || rec.UpdatedAt.IsZero() {
			return errors.New("平台灰度缺少成功收稿凭证")
		}
		if _, _, err := normalizeDesktopSuccessEvidence(code, rec.PlatformPostID, rec.PublishedURL); err != nil {
			return errors.New("平台收稿凭证无法核对")
		}
		var extra recordExtra
		if err := json.Unmarshal(rec.Extra, &extra); err != nil || extra.ManualReview == nil ||
			extra.ManualReview.Outcome != "success" || !extra.ManualReview.ExactAccountArticleVerified {
			return errors.New("灰度记录缺少可信人工对账")
		}
		if extra.ReceiptSupplement != nil {
			event, err := desktopSupplementReceiptAuditTx(tx, rec, extra)
			if err != nil {
				return errors.New("灰度记录缺少可信补录收稿审计")
			}
			startedAt = event.CreatedAt.UTC()
			return confirmDesktopAutoCanaryObservationTx(tx, code, actorUserID, rec, startedAt, event.ID)
		}
		if extra.ManualReview.PlatformPostID != rec.PlatformPostID || extra.ManualReview.PublishedURL != rec.PublishedURL {
			return errors.New("灰度记录原始人工收稿凭证不匹配")
		}
		var review ManualRecordEvent
		if err := tx.Where("id = ? AND tenant_id = ? AND record_id = ? AND action = ? AND had_final_submit_evidence = ?",
			extra.ManualReview.ID, rec.TenantID, rec.ID, "success", true).Take(&review).Error; err != nil {
			return errors.New("找不到可信人工对账事件")
		}
		var snapshot struct {
			Receipt struct {
				AccountID            int64     `json:"account_id"`
				ArticleID            int64     `json:"article_id"`
				PlatformPostID       string    `json:"platform_post_id"`
				PublishedURL         string    `json:"published_url"`
				Verified             bool      `json:"exact_account_article_verified"`
				PlatformReviewStatus string    `json:"platform_review_status"`
				PlatformObservedAt   time.Time `json:"platform_observed_at"`
			} `json:"manual_review_evidence"`
		}
		if err := json.Unmarshal(review.RecordSnapshot, &snapshot); err != nil ||
			snapshot.Receipt.AccountID != rec.AccountID || snapshot.Receipt.ArticleID != rec.ArticleID ||
			snapshot.Receipt.PlatformPostID != rec.PlatformPostID || snapshot.Receipt.PublishedURL != rec.PublishedURL ||
			!snapshot.Receipt.Verified || review.ActorUserID <= 0 || review.CreatedAt.IsZero() {
			return errors.New("人工对账事件与平台收稿凭证不一致")
		}
		if rec.PublishedAt == nil && !desktopAutoObservedIdentifiedReceipt(rec, extra.ManualReview,
			snapshot.Receipt.PlatformReviewStatus, snapshot.Receipt.PlatformObservedAt) {
			return errors.New("人工对账事件缺少可信的收稿凭证")
		}
		startedAt = review.CreatedAt.UTC()
		return confirmDesktopAutoCanaryObservationTx(tx, code, actorUserID, rec, startedAt, review.ID)
	})
	return startedAt, err
}

func confirmDesktopAutoCanaryObservationTx(tx *gorm.DB, code string, actorUserID int64,
	rec publish.Record, startedAt time.Time, receiptEventID int64) error {
	var stateRow systemsettings.Setting
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("category = ? AND setting_key = ?", settingsCategory, keyDesktopRolloutGateState).Take(&stateRow).Error; err != nil {
		return errors.New("平台观察状态不可用")
	}
	states, err := decodeRolloutGateState(stateRow.SettingValue)
	if err != nil {
		return err
	}
	current := states[code]
	if current.Status != rolloutStateObserving || current.CanaryRecordID != rec.ID ||
		current.CanaryAccountID != rec.AccountID || !current.ObservationStartedAt.Equal(startedAt) {
		states[code] = rolloutPlatformState{Status: rolloutStateObserving,
			CanaryAccountID: rec.AccountID, CanaryRecordID: rec.ID,
			ObservationStartedAt: startedAt, UpdatedAt: time.Now().UTC()}
		encoded, err := json.Marshal(states)
		if err != nil {
			return err
		}
		if err := tx.Model(&systemsettings.Setting{}).Where("id = ?", stateRow.ID).
			Updates(map[string]any{"setting_value": string(encoded), "updated_at": time.Now().UTC()}).Error; err != nil {
			return err
		}
	}
	var confirmation DesktopAutoCanaryConfirmationEvent
	lookup := tx.Where("platform_code = ? AND canary_record_id = ? AND manual_review_event_id = ?",
		code, rec.ID, receiptEventID).Order("id DESC").Take(&confirmation)
	if lookup.Error == nil && confirmation.ActorUserID > 0 && confirmation.ObservationStartedAt.Equal(startedAt) {
		return nil
	}
	if lookup.Error != nil && !errors.Is(lookup.Error, gorm.ErrRecordNotFound) {
		return lookup.Error
	}
	return tx.Create(&DesktopAutoCanaryConfirmationEvent{PlatformCode: code, CanaryRecordID: rec.ID,
		ManualReviewEventID: receiptEventID, ActorUserID: actorUserID,
		ObservationStartedAt: startedAt, CreatedAt: time.Now().UTC()}).Error
}

func requireDesktopCheckpointAccountTx(tx *gorm.DB, rec *publish.Record) error {
	var account struct {
		ID           int64
		TenantID     int64
		PlatformCode string
		Status       string
		IsPublicPool bool
	}
	// Hold the account identity and health state through the irreversible
	// checkpoint commit. A concurrent logout, ban, or account reassignment
	// must not invalidate this read before final-submit authorization is armed.
	if err := tx.Table("platform_accounts").Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("id, tenant_id, platform_code, status, is_public_pool").
		Where("id = ?", rec.AccountID).Take(&account).Error; err != nil {
		return ErrDesktopUnsafeCheckpoint
	}
	if account.ID != rec.AccountID || account.PlatformCode != rec.PlatformCode ||
		!(account.TenantID == rec.TenantID || (account.TenantID == 0 && account.IsPublicPool)) ||
		account.Status == platformaccount.StatusExpired || account.Status == platformaccount.StatusBanned {
		return ErrDesktopUnsafeCheckpoint
	}
	return nil
}
