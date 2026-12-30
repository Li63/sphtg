package selfmedia

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	DesktopAcceptancePending  = "pending"
	DesktopAcceptanceAccepted = "accepted"
	// 0.2.16 and earlier only include five unfinished desktop adapters. Never
	// approve a revision older than the first 19-platform client.
	minDesktopAcceptanceRevision = "0.2.17"
)

var desktopRevisionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
var desktopEvidenceSHA256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// DesktopAcceptanceEvent is append-only approval history. Its latest event is
// the effective state. A missing row, unknown platform, or database error
// never grants desktop publishing.
type DesktopAcceptanceEvent struct {
	ID                      int64     `gorm:"primaryKey" json:"id"`
	PlatformCode            string    `gorm:"size:40;not null;index:idx_desktop_acceptance_platform" json:"platform_code"`
	Status                  string    `gorm:"size:16;not null" json:"status"`
	MinimumExecutorRevision string    `gorm:"size:40;not null;default:''" json:"minimum_executor_revision"`
	EvidenceURL             string    `gorm:"size:500;not null;default:''" json:"evidence_url"`
	EvidenceSHA256          string    `gorm:"type:char(64);not null;default:''" json:"evidence_sha256"`
	Reason                  string    `gorm:"size:500;not null;default:''" json:"reason"`
	ActorUserID             int64     `gorm:"not null" json:"actor_user_id"`
	CreatedAt               time.Time `gorm:"not null" json:"created_at"`
}

func (DesktopAcceptanceEvent) TableName() string { return "desktop_platform_acceptance_events" }

type DesktopAcceptance struct {
	PlatformCode            string    `json:"platform_code"`
	CodeAvailable           bool      `json:"desktop_capability"`
	Status                  string    `json:"desktop_acceptance_status"`
	MinimumExecutorRevision string    `json:"minimum_executor_revision,omitempty"`
	EvidenceURL             string    `json:"evidence_url,omitempty"`
	EvidenceSHA256          string    `json:"evidence_sha256,omitempty"`
	ApprovedBy              int64     `json:"approved_by,omitempty"`
	ApprovedAt              time.Time `json:"approved_at,omitempty"`
	// acceptedSince is the start of the current uninterrupted, valid approval
	// period. Refreshing a report does not invalidate a record created during
	// that period; a pending/revocation event always starts a new period.
	acceptedSince time.Time
}

func (a DesktopAcceptance) acceptanceStartedAt() time.Time {
	if !a.acceptedSince.IsZero() {
		return a.acceptedSince
	}
	return a.ApprovedAt
}

func compareDesktopRevision(actual, minimum string) (int, bool) {
	a, b := desktopRevisionPattern.FindStringSubmatch(actual), desktopRevisionPattern.FindStringSubmatch(minimum)
	if a == nil || b == nil {
		return 0, false
	}
	for i := 1; i <= 3; i++ {
		left, leftErr := strconv.ParseUint(a[i], 10, 32)
		right, rightErr := strconv.ParseUint(b[i], 10, 32)
		if leftErr != nil || rightErr != nil {
			return 0, false
		}
		if left < right {
			return -1, true
		}
		if left > right {
			return 1, true
		}
	}
	return 0, true
}

// DesktopRevisionAtLeast is used by the signed native desktop endpoint before
// returning sensitive dry-run parameters to a client build.
func DesktopRevisionAtLeast(actual, minimum string) bool {
	compare, valid := compareDesktopRevision(actual, minimum)
	return valid && compare >= 0
}

func desktopEvidenceURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == "" && len(raw) <= 500
}

func validDesktopAcceptanceEvent(event DesktopAcceptanceEvent) bool {
	compare, ok := compareDesktopRevision(event.MinimumExecutorRevision, minDesktopAcceptanceRevision)
	return event.Status == DesktopAcceptanceAccepted && ok && compare >= 0 &&
		desktopEvidenceURL(event.EvidenceURL) && desktopEvidenceSHA256Pattern.MatchString(event.EvidenceSHA256) && event.ActorUserID > 0
}

func (s *Service) DesktopAcceptance(platformCode string) (DesktopAcceptance, error) {
	if !DesktopPublishSupported(platformCode) {
		return DesktopAcceptance{PlatformCode: platformCode, Status: DesktopAcceptancePending}, nil
	}
	if s == nil || s.db == nil {
		return DesktopAcceptance{}, errors.New("desktop acceptance database unavailable")
	}
	return desktopAcceptanceFromDB(s.db, platformCode)
}

func desktopAcceptanceFromDB(db *gorm.DB, platformCode string) (DesktopAcceptance, error) {
	state := DesktopAcceptance{PlatformCode: platformCode, CodeAvailable: DesktopPublishSupported(platformCode), Status: DesktopAcceptancePending}
	if !state.CodeAvailable {
		return state, nil
	}
	var events []DesktopAcceptanceEvent
	err := db.Where("platform_code = ?", platformCode).Order("id DESC").Find(&events).Error
	if err != nil {
		return state, err
	}
	if len(events) == 0 {
		return state, nil
	}
	event := events[0]
	if event.Status != DesktopAcceptanceAccepted {
		return state, nil
	}
	if !validDesktopAcceptanceEvent(event) {
		return state, errors.New("desktop acceptance evidence is invalid")
	}
	state.Status = DesktopAcceptanceAccepted
	state.MinimumExecutorRevision = event.MinimumExecutorRevision
	state.EvidenceURL = event.EvidenceURL
	state.EvidenceSHA256 = event.EvidenceSHA256
	state.ApprovedBy = event.ActorUserID
	state.ApprovedAt = event.CreatedAt
	state.acceptedSince = event.CreatedAt
	for _, previous := range events[1:] {
		if !validDesktopAcceptanceEvent(previous) {
			break
		}
		state.acceptedSince = previous.CreatedAt
	}
	return state, nil
}

// SetDesktopAcceptance appends one operator decision; it never overwrites the
// prior evidence. Callers must take actorUserID from authenticated admin claims.
func (s *Service) SetDesktopAcceptance(platformCode, status, revision, evidenceURL, evidenceSHA256, reason string, actorUserID int64) (DesktopAcceptance, error) {
	if !DesktopPublishSupported(platformCode) || actorUserID <= 0 {
		return DesktopAcceptance{}, errors.New("平台或管理员身份无效")
	}
	if status != DesktopAcceptancePending && status != DesktopAcceptanceAccepted {
		return DesktopAcceptance{}, errors.New("验收状态只能为 pending 或 accepted")
	}
	if status == DesktopAcceptanceAccepted {
		if compare, ok := compareDesktopRevision(revision, minDesktopAcceptanceRevision); !ok || compare < 0 {
			return DesktopAcceptance{}, fmt.Errorf("客户端最低版本必须不低于 %s", minDesktopAcceptanceRevision)
		}
		if !desktopEvidenceURL(evidenceURL) || !desktopEvidenceSHA256Pattern.MatchString(evidenceSHA256) {
			return DesktopAcceptance{}, errors.New("验收证据需要 HTTPS 报告地址和小写 SHA-256")
		}
	} else if strings.TrimSpace(reason) == "" {
		return DesktopAcceptance{}, errors.New("撤回验收必须说明原因")
	}
	if len(reason) > 500 {
		return DesktopAcceptance{}, errors.New("原因过长")
	}
	if s == nil || s.db == nil {
		return DesktopAcceptance{}, errors.New("desktop acceptance database unavailable")
	}
	event := DesktopAcceptanceEvent{PlatformCode: platformCode, Status: status,
		MinimumExecutorRevision: revision, EvidenceURL: evidenceURL, EvidenceSHA256: evidenceSHA256,
		Reason: reason, ActorUserID: actorUserID, CreatedAt: time.Now().UTC()}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		// An auto-final checkpoint holds this same row while it verifies the
		// current acceptance. Serialize revocation with that last safety gate.
		if DesktopAutoSupported(platformCode) {
			var autoState DesktopAutoApprovalState
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("platform_code = ?", platformCode).Take(&autoState).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}
		return tx.Create(&event).Error
	}); err != nil {
		return DesktopAcceptance{}, err
	}
	return s.DesktopAcceptance(platformCode)
}

func (s *Service) DesktopAcceptanceHistory(platformCode string) ([]DesktopAcceptanceEvent, error) {
	if !DesktopPublishSupported(platformCode) || s == nil || s.db == nil {
		return nil, errors.New("平台或验收数据库无效")
	}
	var events []DesktopAcceptanceEvent
	err := s.db.Where("platform_code = ?", platformCode).Order("id DESC").Find(&events).Error
	return events, err
}

func (s *Service) desktopClaimAdmission(platformCode, revision string, recordCreatedAt time.Time) (bool, string, error) {
	acceptance, err := s.DesktopAcceptance(platformCode)
	if err != nil {
		return false, "桌面平台验收状态暂时无法读取，任务保持排队", err
	}
	allowed, reason := evaluateDesktopClaimAdmission(acceptance, revision, recordCreatedAt)
	return allowed, reason, nil
}

func (s *Service) desktopDispatchAdmission(platformCode string) (bool, string) {
	acceptance, err := s.DesktopAcceptance(platformCode)
	if err != nil {
		return false, "桌面平台验收状态暂时无法读取，任务未创建且不会改走线上"
	}
	if !acceptance.CodeAvailable {
		return false, "该平台客户端尚未内置桌面适配器，任务未创建且不会改走线上"
	}
	if acceptance.Status != DesktopAcceptanceAccepted {
		return false, "该平台尚未通过桌面发布安全验收，任务未创建且不会改走线上"
	}
	return true, ""
}

func evaluateDesktopClaimAdmission(acceptance DesktopAcceptance, revision string, recordCreatedAt time.Time) (bool, string) {
	if !acceptance.CodeAvailable {
		return false, "该平台客户端代码尚未内置，任务保持排队"
	}
	if acceptance.Status != DesktopAcceptanceAccepted {
		return false, "该平台尚未通过真实后台桌面验收，任务保持排队"
	}
	acceptedSince := acceptance.acceptanceStartedAt()
	if acceptedSince.IsZero() || !recordCreatedAt.After(acceptedSince) {
		return false, "该任务早于桌面平台验收，保持排队且不会自动重试"
	}
	compare, valid := compareDesktopRevision(revision, acceptance.MinimumExecutorRevision)
	if !valid {
		return false, "客户端未上报可识别版本，任务保持排队"
	}
	if compare < 0 {
		return false, "客户端版本低于该平台验收版本，请更新客户端"
	}
	return true, ""
}
