package selfmedia

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
	platformaccount "github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/safehttp"
)

const (
	desktopLeaseTTL             = 45 * time.Second
	desktopAssetMaxBytes        = 12 << 20
	DesktopAssetTotalMax        = 96 << 20
	DesktopFinalSubmitManual    = "manual_final"
	DesktopFinalSubmitAuto      = "auto_final"
	DesktopFinalSubmitBatchAuto = "batch_auto_final"

	// An expired task lease only proves that the server stopped hearing from the
	// desktop executor. It does not prove that the browser process stopped or
	// that an in-flight third-party submit cannot still complete. Keep a
	// non-expiring account guard until an operator has confirmed the old
	// executor is gone.
	desktopLeaseExpiryGuardPrefix = "account-operation:desktop-expired:"
)

var desktopPublishPlatforms = map[string]struct{}{
	"baijiahao": {}, "toutiao": {}, "zhihu": {}, "csdn": {}, "weixin_mp": {},
	"xiaohongshu": {}, "smzdm": {}, "qiehao": {}, "douyin": {}, "douyin_article": {},
	"jianshu": {}, "sohu": {}, "netease": {}, "bilibili": {}, "taojianghu": {},
	"eastmoney": {}, "topnews": {}, "lieju": {}, "yidian": {}, "tonghuashun": {},
}

func DesktopPublishSupported(platformCode string) bool {
	_, ok := desktopPublishPlatforms[strings.TrimSpace(platformCode)]
	return ok
}

var (
	ErrDesktopLeaseConflict    = errors.New("desktop publish lease conflict")
	ErrDesktopEventGap         = errors.New("desktop publish event sequence gap")
	ErrDesktopUnsafeResult     = errors.New("desktop publish result is not conclusive")
	ErrDesktopUnsafeCheckpoint = errors.New("desktop final-submit checkpoint is not bound to the task article")
	ErrDesktopSubmitStarted    = errors.New("desktop final-submit checkpoint already exists")
)

type DesktopPublishLease struct {
	ID                  string    `gorm:"type:char(36);primaryKey" json:"lease_id"`
	RecordID            int64     `gorm:"not null;uniqueIndex" json:"record_id"`
	TenantID            int64     `gorm:"not null;uniqueIndex:uk_desktop_publish_device,priority:1" json:"tenant_id"`
	DeviceID            string    `gorm:"type:char(36);not null;uniqueIndex:uk_desktop_publish_device,priority:2" json:"device_id"`
	AttemptID           string    `gorm:"size:64;not null" json:"attempt_id"`
	FinalSubmitMode     string    `gorm:"size:16;not null;default:'manual_final'" json:"final_submit_mode"`
	TaskSnapshotDigest  string    `gorm:"type:char(64);not null;default:''" json:"-"`
	CheckpointChallenge string    `gorm:"type:char(64);not null;default:''" json:"-"`
	LeaseUntil          time.Time `gorm:"not null" json:"lease_until"`
	LastHeartbeatAt     time.Time `gorm:"not null" json:"last_heartbeat_at"`
	CancelRequested     bool      `gorm:"not null;default:0" json:"cancel_requested"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

func (DesktopPublishLease) TableName() string { return "desktop_publish_leases" }

func desktopLeaseMode(lease *DesktopPublishLease) string {
	if lease != nil && (lease.FinalSubmitMode == DesktopFinalSubmitAuto || lease.FinalSubmitMode == DesktopFinalSubmitBatchAuto) {
		return DesktopFinalSubmitAuto
	}
	return DesktopFinalSubmitManual
}

type DesktopPublishEvent struct {
	ID            int64           `gorm:"primaryKey" json:"id"`
	RecordID      int64           `gorm:"not null;index" json:"record_id"`
	TenantID      int64           `gorm:"not null" json:"tenant_id"`
	AttemptID     string          `gorm:"size:64;not null" json:"attempt_id"`
	LeaseID       string          `gorm:"type:char(36);not null;index" json:"lease_id"`
	EventSequence uint64          `gorm:"not null" json:"event_sequence"`
	AgentName     string          `gorm:"size:64;not null;default:''" json:"agent_name"`
	EventType     string          `gorm:"size:40;not null" json:"event_type"`
	ControlMode   string          `gorm:"size:24;not null;default:'agent'" json:"control_mode"`
	Payload       json.RawMessage `gorm:"type:json" json:"payload,omitempty"`
	OccurredAt    time.Time       `gorm:"not null" json:"occurred_at"`
	CreatedAt     time.Time       `json:"created_at"`
}

func (DesktopPublishEvent) TableName() string { return "desktop_publish_events" }

type DesktopTaskAsset struct {
	ID        string `json:"id"`
	SourceRef string `json:"source_ref"`
	Kind      string `json:"kind"`
}

type DesktopTaskArticle struct {
	ID       int64    `json:"id"`
	Title    string   `json:"title"`
	Content  string   `json:"content"`
	Summary  string   `json:"summary"`
	CoverURL string   `json:"cover_url"`
	Keywords []string `json:"keywords"`
}

type DesktopTaskAccount struct {
	ID                  int64                 `json:"id"`
	TenantID            int64                 `json:"tenant_id"`
	PlatformCode        string                `json:"platform_code"`
	AccountName         string                `json:"account_name"`
	LoginName           string                `json:"login_name"`
	PlatformSubjectHash string                `json:"platform_subject_hash"`
	Cookies             platform.CookieBundle `json:"cookies"`
	ExtraConfig         map[string]string     `json:"extra_config"`
	SensitiveConfig     map[string]string     `json:"sensitive_config"`
}

type DesktopPublishTask struct {
	RecordID            int64              `json:"record_id"`
	AttemptID           string             `json:"attempt_id"`
	LeaseID             string             `json:"lease_id"`
	LeaseUntil          time.Time          `json:"lease_until"`
	PlatformCode        string             `json:"platform_code"`
	FinalSubmitMode     string             `json:"final_submit_mode"`
	DeclareAIGenerated  bool               `json:"declare_ai_generated"`
	ScheduledAt         *time.Time         `json:"scheduled_at,omitempty"`
	Article             DesktopTaskArticle `json:"article"`
	Account             DesktopTaskAccount `json:"account"`
	Assets              []DesktopTaskAsset `json:"assets"`
	MaxAssetBytes       int64              `json:"max_asset_bytes"`
	MaxTotalAssetBytes  int64              `json:"max_total_asset_bytes"`
	CheckpointChallenge string             `json:"checkpoint_challenge"`
}

// DesktopPublishClaimResult is the batch-aware claim response. A record whose
// immutable task snapshot cannot be prepared is terminalized before submit and
// counted here; the claimant then keeps scanning for the next eligible record.
// Keeping the count next to the task lets the desktop coordinator account for
// those failures without treating them as an uncertain claim transport error.
type DesktopPublishClaimResult struct {
	Task              *DesktopPublishTask `json:"task"`
	FailedBeforeStart uint64              `json:"failed_before_start"`
	PendingDesktop    int64               `json:"pending_desktop"`
	BlockedReason     string              `json:"blocked_reason,omitempty"`
}

type DesktopControl struct {
	CancelRequested bool   `json:"cancel_requested"`
	ControlMode     string `json:"control_mode"`
	Status          string `json:"status"`
}

type DesktopEventInput struct {
	RecordID      int64
	AttemptID     string
	LeaseID       string
	DeviceID      string
	EventSequence uint64
	AgentName     string
	EventType     string
	ControlMode   string
	CurrentStep   string
	Progress      uint8
	Payload       json.RawMessage
	OccurredAt    time.Time
}

type DesktopCompleteInput struct {
	RecordID          int64
	AttemptID         string
	LeaseID           string
	DeviceID          string
	EventSequence     uint64
	PlatformPostID    string
	PublishedURL      string
	PublishedAt       *time.Time
	SubmissionReceipt string
}

func validDesktopSubmissionReceipt(value string) bool {
	switch value {
	case "", "publish_api_accepted", "scoped_success_ui", "post_submit_content_list", "post_submit_navigation":
		return true
	default:
		return false
	}
}

func validDesktopPlatformReceipt(platformCode, receipt string) bool {
	if !validDesktopSubmissionReceipt(receipt) {
		return false
	}
	switch platformCode {
	case "zhihu":
		return receipt == "post_submit_navigation"
	case "eastmoney":
		return receipt == "publish_api_accepted"
	default:
		return true
	}
}

// desktopIDLessSubmissionReceipt accepts only a platform's explicit receipt
// from this final submission. A management-list route or a generic success
// message cannot establish platform acceptance without an article identity.
func desktopIDLessSubmissionReceipt(platformCode, receipt string) bool {
	switch platformCode {
	case "csdn", "toutiao", "eastmoney":
		return receipt == "publish_api_accepted"
	case "baijiahao":
		return receipt == "scoped_success_ui"
	default:
		return false
	}
}

func desktopCompletionEvidence(platformCode, receipt, postID, publishedURL string) (string, string, error) {
	if !validDesktopPlatformReceipt(platformCode, receipt) {
		return "", "", ErrDesktopUnsafeResult
	}
	// The caller independently requires the current lease, final-submit
	// checkpoint and next event sequence before persisting success. Keep the
	// platform ID and public URL empty until the platform actually supplies one.
	if postID == "" && publishedURL == "" && desktopIDLessSubmissionReceipt(platformCode, receipt) {
		return "", "", nil
	}
	return normalizeDesktopSuccessEvidence(platformCode, postID, publishedURL)
}

// DesktopExecutorHeartbeat reports device/queue health without renewing a
// publish lease. An active task is renewed only by RenewDesktopPublishLease,
// which proves possession of record_id, attempt_id and lease_id. This keeps an
// idle/restarted client from extending an orphaned lease whose claim response
// it never received.
func (s *Service) DesktopExecutorHeartbeat(ctx context.Context, tenantID int64, deviceID, revision string) (*DesktopControl, error) {
	s.recoverExpiredDesktopLeases(ctx, tenantID)
	now := time.Now()
	var lease DesktopPublishLease
	err := s.db.WithContext(ctx).Where("tenant_id = ? AND device_id = ? AND lease_until > ?", tenantID, deviceID, now).
		Order("created_at DESC").First(&lease).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &DesktopControl{ControlMode: "agent", Status: "idle"}, nil
	}
	if err != nil {
		return nil, err
	}
	var rec publish.Record
	if err := s.db.WithContext(ctx).Select("status", "control_mode").First(&rec, lease.RecordID).Error; err != nil {
		return nil, err
	}
	_ = revision
	return &DesktopControl{CancelRequested: lease.CancelRequested, ControlMode: rec.ControlMode, Status: rec.Status}, nil
}

// ClaimDesktopPublishTask preserves the original service API for callers that
// only need a task. Batch-aware callers should use ClaimDesktopPublishBatchTask
// so pre-start failures can be reflected in batch counters.
func (s *Service) ClaimDesktopPublishTask(ctx context.Context, tenantID int64, deviceID, revision string) (*DesktopPublishTask, error) {
	result, err := s.ClaimDesktopPublishBatchTask(ctx, tenantID, deviceID, revision)
	if err != nil {
		return nil, err
	}
	return result.Task, nil
}

// ClaimDesktopPublishBatchTask atomically claims the next desktop task. If an
// otherwise claimable record cannot be converted into its immutable task
// snapshot, it is conclusively failed before submit and the scan continues.
// Infrastructure errors and failures to persist that terminal state are still
// returned because the client cannot safely infer the claim outcome.
func (s *Service) ClaimDesktopPublishBatchTask(ctx context.Context, tenantID int64, deviceID, revision string, batchAuto ...bool) (DesktopPublishClaimResult, error) {
	var result DesktopPublishClaimResult
	wantsBatchAuto := len(batchAuto) > 0 && batchAuto[0]
	if wantsBatchAuto && !DesktopRevisionAtLeast(revision, minDesktopBatchAutoRevision) {
		return result, ErrDesktopUnsafeCheckpoint
	}
	for {
		task, err := s.claimDesktopPublishTaskOnce(ctx, tenantID, deviceID, revision, wantsBatchAuto)
		if err == nil {
			result.Task = task
			if task == nil {
				result.PendingDesktop, result.BlockedReason = s.desktopQueueDiagnostic(ctx, tenantID, revision)
			}
			return result, nil
		}
		var prepareFailure *desktopTaskPrepareFailure
		if !errors.As(err, &prepareFailure) {
			return DesktopPublishClaimResult{}, err
		}
		result.FailedBeforeStart++
		if err := ctx.Err(); err != nil {
			return DesktopPublishClaimResult{}, err
		}
	}
}

// desktopQueueDiagnostic only describes a failed claim. It never changes
// admission, releases a lease, or turns a diagnostic read failure into a retry.
func (s *Service) desktopQueueDiagnostic(ctx context.Context, tenantID int64, revision string) (int64, string) {
	query := s.db.WithContext(ctx).Model(&publish.Record{}).
		Where("tenant_id = ? AND execution_channel = ? AND status = ?", tenantID, publish.ExecutionDesktop, publish.StatusPending)
	var pending int64
	if err := query.Count(&pending).Error; err != nil || pending == 0 {
		return 0, ""
	}
	var first publish.Record
	if err := query.Order("COALESCE(scheduled_at, updated_at) ASC, id ASC").First(&first).Error; err != nil {
		return pending, "排队任务状态暂时无法读取"
	}
	if first.ScheduledAt != nil && first.ScheduledAt.After(time.Now()) {
		return pending, "下一条任务尚未到计划发布时间"
	}
	if allowed, reason, err := s.desktopClaimAdmission(first.PlatformCode, revision, first.CreatedAt); err != nil || !allowed {
		return pending, reason
	}
	if DesktopAutoSupported(first.PlatformCode) && DesktopRevisionAtLeast(revision, minDesktopAutoRevision) {
		approval, err := s.DesktopAutoApproval(first.PlatformCode)
		if err != nil {
			return pending, "桌面自动发布批准状态暂时无法读取"
		}
		if approval.Status == DesktopAutoApproved && DesktopRevisionAtLeast(revision, approval.MinimumExecutorRevision) {
			return pending, "任务暂未满足领取条件，请查看账号状态、每日额度及安全门禁"
		}
	}
	first.ExecutorRevision = revision
	admission, err := s.rolloutGateAdmission(first, time.Now())
	if err != nil {
		return pending, "真实发布门禁状态暂时无法读取"
	}
	if !admission.Allowed {
		return pending, admission.Reason
	}
	return pending, "任务暂未满足领取条件，请查看账号状态、每日额度及安全门禁"
}

type desktopTaskPrepareFailure struct {
	err error
}

func (e *desktopTaskPrepareFailure) Error() string {
	return fmt.Sprintf("desktop task preparation failed before submit: %v", e.err)
}

func (e *desktopTaskPrepareFailure) Unwrap() error { return e.err }

// claimDesktopPublishTaskOnce claims at most one record. A task is never
// visible to the legacy online reconciler.
func (s *Service) claimDesktopPublishTaskOnce(ctx context.Context, tenantID int64, deviceID, revision string, batchAuto ...bool) (*DesktopPublishTask, error) {
	wantsBatchAuto := len(batchAuto) > 0 && batchAuto[0]
	if s.tenants == nil {
		return nil, errors.New("desktop publish certification guard is unavailable")
	}
	// Re-check immediately before claim, not merely when Dispatch created the
	// record. Certification can be revoked while a task waits in the queue.
	if err := s.tenants.EnsureCertVerified(tenantID); err != nil {
		return nil, err
	}
	s.recoverExpiredDesktopLeases(ctx, tenantID)
	now := time.Now()
	var claimed publish.Record
	var lease DesktopPublishLease
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// One enterprise has one active desktop device. Locking its durable tenant
		// row serializes simultaneous claim requests before either can create a
		// lease; the unique (tenant_id, device_id) key remains the DB backstop.
		var lockedTenant struct {
			ID         int64
			CertStatus string
		}
		if err := tx.Table("organizations").Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id, cert_status").Where("id = ?", tenantID).Scan(&lockedTenant).Error; err != nil {
			return err
		}
		if lockedTenant.ID == 0 {
			return gorm.ErrRecordNotFound
		}
		if lockedTenant.CertStatus != tenant.CertStatusVerified {
			return tenant.ErrCertUnverified
		}
		var existing DesktopPublishLease
		if err := tx.
			Where("tenant_id = ? AND device_id = ? AND lease_until > ?", tenantID, deviceID, now).
			First(&existing).Error; err == nil {
			// A repeated claim can be the retry of a request whose response was
			// lost. Never destroy or replace a still-valid attempt here. The
			// attempt owner proves possession through the dedicated lease-renew
			// endpoint; otherwise it expires and recoverExpiredDesktopLeases
			// performs the only safe recovery.
			return ErrDesktopLeaseConflict
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		// Candidate discovery is intentionally non-locking. The transaction then
		// takes account -> article locks and finally CAS-updates the chosen record,
		// matching the online claimant's order and avoiding cross-channel
		// article<->record deadlocks. Scan in fixed-size keyset pages so blocked
		// rows at the head of a large queue cannot hide a later eligible task,
		// while memory use remains bounded and request cancellation is honored.
		const candidatePageSize = 20
		var cursorAt time.Time
		var cursorID int64
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			var candidates []publish.Record
			query := tx.Where("tenant_id = ? AND platform_code IN ? AND execution_channel = ? AND status = ?", tenantID, AllCodes(), publish.ExecutionDesktop, publish.StatusPending).
				Where("scheduled_at IS NULL OR scheduled_at <= ?", now)
			if cursorID > 0 {
				query = query.Where("COALESCE(scheduled_at, updated_at) > ? OR (COALESCE(scheduled_at, updated_at) = ? AND id > ?)", cursorAt, cursorAt, cursorID)
			}
			if err := query.Order("COALESCE(scheduled_at, updated_at) ASC, id ASC").Limit(candidatePageSize).Find(&candidates).Error; err != nil {
				return err
			}
			if len(candidates) == 0 {
				break
			}
			for _, candidate := range candidates {
				if RecordHasFinalSubmitEvidence(candidate) {
					continue
				}
				if allowed, _, err := s.desktopClaimAdmission(candidate.PlatformCode, revision, candidate.CreatedAt); err != nil || !allowed {
					continue
				}
				autoApproved, autoErr := desktopAutoAdmissionTx(tx, candidate.PlatformCode, revision)
				if autoErr != nil {
					return autoErr
				}
				batchAutoAllowed := false
				if wantsBatchAuto {
					batchAutoAllowed, autoErr = desktopBatchAutoAdmissionTx(tx, candidate.PlatformCode, revision)
					if autoErr != nil {
						return autoErr
					}
					if !batchAutoAllowed {
						continue
					}
				}
				// Desktop is an execution channel, not an escape hatch around the
				// production rollout gate. With no explicit grant the record remains
				// pending exactly like an online task.
				candidate.ExecutorRevision = revision
				if !autoApproved && !batchAutoAllowed {
					rollout, rolloutErr := s.rolloutGateAdmission(candidate, now)
					if rolloutErr != nil {
						return rolloutErr
					}
					if !rollout.Allowed {
						continue
					}
				}
				// A platform circuit protects every publishing channel. A desktop
				// claimant must not bypass a circuit opened by repeated online
				// adapter failures; only the same safe dry-run/cooldown policy may
				// reopen it. Run this before taking the account row lock so its
				// diagnostic update cannot invert the account -> record lock order.
				circuitOpen, circuitErr := s.platformFailureCircuitOpen(candidate)
				if circuitErr != nil {
					return circuitErr
				}
				if circuitOpen {
					continue
				}
				// Use the same account-row lock as the online claimant. Without this
				// shared serialization point, desktop and online transactions could
				// both observe zero running rows and claim different records for the
				// same platform account concurrently.
				if err := lockDouyinGroupAnchor(tx, tenantID, candidate.AccountID); err != nil {
					return err
				}
				physicalAccountIDs, err := douyinSafetyAccountIDs(tx, tenantID, candidate.AccountID)
				if err != nil {
					return err
				}
				var lockedAccount struct {
					ID                int64
					DailyPublishLimit int
					Status            string
				}
				if err := tx.Table("platform_accounts").
					// Every channel uses the account row as the shared mutex. Do not
					// SKIP LOCKED here: a transient concurrent quota/claim check must
					// complete before this claimant decides, otherwise the task can be
					// silently skipped without recording why it remains pending.
					Clauses(clause.Locking{Strength: "UPDATE"}).
					Select("id, daily_publish_limit, status").
					Where("id = ? AND (tenant_id = ? OR (tenant_id = 0 AND is_public_pool = 1))", candidate.AccountID, tenantID).
					Scan(&lockedAccount).Error; err != nil {
					return err
				}
				if lockedAccount.ID == 0 {
					continue
				}
				if lockedAccount.Status == platformaccount.StatusExpired || lockedAccount.Status == platformaccount.StatusBanned {
					step := "账号登录已失效，重新登录前停止发布"
					if lockedAccount.Status == platformaccount.StatusBanned {
						step = "账号已封禁，停止发布"
					}
					if err := tx.Model(&publish.Record{}).
						Where("id = ? AND status = ?", candidate.ID, publish.StatusPending).
						Updates(map[string]any{"current_step": step, "updated_at": now}).Error; err != nil {
						return err
					}
					continue
				}
				if err := expireStaleAccountBrowserLeasesTx(tx, candidate.AccountID, now); err != nil {
					return err
				}
				var browserBusy int64
				if err := tx.Model(&LoginSession{}).
					Where("target_account_id IN ? AND status = ? AND phase IN ?", physicalAccountIDs, LoginStatusWaiting,
						[]string{LoginPhaseManualBrowse, LoginPhaseManualSaving}).
					Count(&browserBusy).Error; err != nil {
					return err
				}
				if browserBusy > 0 {
					continue
				}
				for _, accountID := range physicalAccountIDs {
					desktopBrowserBusy, err := desktopAccountBrowserBusyTx(tx, accountID)
					if err != nil {
						return err
					}
					if desktopBrowserBusy {
						browserBusy++
					}
				}
				if browserBusy > 0 {
					continue
				}
				var busy int64
				if err := tx.Model(&publish.Record{}).
					Where("account_id IN ? AND status = ? AND id <> ?", physicalAccountIDs, publish.StatusRunning, candidate.ID).
					Count(&busy).Error; err != nil {
					return err
				}
				if busy > 0 {
					continue
				}
				dailyLimitReached, err := claimDailyLimitReachedForAccountsTx(tx, physicalAccountIDs, candidate.ID, lockedAccount.DailyPublishLimit, now)
				if err != nil {
					return err
				}
				if dailyLimitReached {
					if err := tx.Model(&publish.Record{}).
						Where("id = ? AND status = ? AND current_step <> ?", candidate.ID, publish.StatusPending, "账号今日发布已达上限，等待次日继续").
						Updates(map[string]any{"current_step": "账号今日发布已达上限，等待次日继续", "updated_at": now}).Error; err != nil {
						return err
					}
					continue
				}
				conflict, err := s.lockArticleAndCheckClaim(tx, candidate)
				if err != nil {
					return err
				}
				if conflict {
					continue
				}
				leaseID, err := desktopUUID()
				if err != nil {
					return err
				}
				attemptID, err := desktopUUID()
				if err != nil {
					return err
				}
				until := now.Add(desktopLeaseTTL)
				res := tx.Model(&publish.Record{}).
					Where("id = ? AND status = ? AND execution_channel = ? AND final_submit_started_at IS NULL",
						candidate.ID, publish.StatusPending, publish.ExecutionDesktop).
					Updates(map[string]any{
						"status": publish.StatusRunning, "attempt_id": attemptID,
						"device_id": deviceID, "executor_revision": truncate(revision, 40),
						"current_agent": "PreflightAgent", "current_step": "桌面客户端已领取任务",
						"control_mode": "agent", "progress_percent": 1, "event_sequence": 0,
						"last_heartbeat_at": now, "updated_at": now,
					})
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected != 1 {
					continue
				}
				mode := DesktopFinalSubmitManual
				if batchAutoAllowed {
					mode = DesktopFinalSubmitBatchAuto
				} else if autoApproved {
					mode = DesktopFinalSubmitAuto
				}
				lease = DesktopPublishLease{ID: leaseID, RecordID: candidate.ID, TenantID: tenantID, FinalSubmitMode: mode,
					DeviceID: deviceID, AttemptID: attemptID, LeaseUntil: until, LastHeartbeatAt: now,
					CreatedAt: now, UpdatedAt: now}
				if err := tx.Create(&lease).Error; err != nil {
					return err
				}
				claimed = candidate
				claimed.Status = publish.StatusRunning
				claimed.AttemptID = attemptID
				return nil
			}
			last := candidates[len(candidates)-1]
			cursorAt = last.UpdatedAt
			if last.ScheduledAt != nil {
				cursorAt = *last.ScheduledAt
			}
			cursorID = last.ID
			if len(candidates) < candidatePageSize {
				break
			}
		}
		// No claim is a normal outcome. Commit any safety decisions made while
		// scanning candidates (for example daily-limit waiting state or retiring
		// a durable dedup conflict) instead of using a sentinel error that rolls
		// the whole transaction back.
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	if claimed.ID == 0 {
		return nil, nil
	}
	task, err := s.buildDesktopTask(ctx, &claimed, &lease)
	if err != nil {
		if failErr := s.failDesktopBeforeSubmit(ctx, claimed.ID, lease.AttemptID, lease.ID, "task_prepare_failed", err.Error()); failErr != nil {
			return nil, fmt.Errorf("prepare desktop task: %w; persist pre-submit failure: %v", err, failErr)
		}
		return nil, &desktopTaskPrepareFailure{err: err}
	}
	return task, nil
}

func (s *Service) buildDesktopTask(ctx context.Context, rec *publish.Record, lease *DesktopPublishLease) (*DesktopPublishTask, error) {
	art, err := s.articles.Get(rec.TenantID, rec.ArticleID)
	if err != nil {
		return nil, fmt.Errorf("文章不可用: %w", err)
	}
	if art.Status != article.StatusApproved && art.Status != article.StatusPublished {
		return nil, errors.New("文章已不处于可发布状态")
	}
	acc, bundle, err := s.accounts.GetWithCookiesForPublish(rec.TenantID, rec.AccountID)
	if err != nil {
		return nil, fmt.Errorf("账号不可用: %w", err)
	}
	accountPayload, err := s.desktopTaskAccount(rec.TenantID, acc, bundle)
	if err != nil {
		return nil, err
	}
	content := articleContent(art)
	assets := desktopTaskAssets(art.CoverURL, content)
	task := &DesktopPublishTask{
		RecordID: rec.ID, AttemptID: lease.AttemptID, LeaseID: lease.ID, LeaseUntil: lease.LeaseUntil,
		// The server claimant already enforces scheduled_at <= now. Never ask
		// the desktop browser to interpret or re-schedule the same timestamp:
		// a stale/future value could turn a due task into an early/duplicate post.
		PlatformCode: rec.PlatformCode, FinalSubmitMode: desktopLeaseMode(lease), DeclareAIGenerated: rec.DeclareAIGenerated,
		Article: DesktopTaskArticle{ID: art.ID, Title: strings.TrimSpace(art.Title), Content: content,
			Summary: strings.TrimSpace(art.Summary), CoverURL: strings.TrimSpace(art.CoverURL), Keywords: keywordsOf(art)},
		Account: accountPayload,
		Assets:  assets, MaxAssetBytes: desktopAssetMaxBytes, MaxTotalAssetBytes: DesktopAssetTotalMax,
	}
	digest, err := desktopTaskSnapshotDigest(task, acc.CredentialVersion, acc.BundleSchemaVersion, acc.PlatformSubjectHash)
	if err != nil {
		return nil, err
	}
	challenge, err := desktopCheckpointChallenge()
	if err != nil {
		return nil, err
	}
	if err := s.persistDesktopTaskSnapshot(ctx, rec, lease, assets, digest, challenge); err != nil {
		return nil, err
	}
	task.CheckpointChallenge = desktopCheckpointToken(challenge, digest, task.RecordID, task.AttemptID)
	return task, nil
}

// desktopTaskAccount is the one payload construction path for both formal
// claims and target-article dry-runs. Defaults must be included in both.
func (s *Service) desktopTaskAccount(tenantID int64, acc *platformaccount.Account, bundle *platform.CookieBundle) (DesktopTaskAccount, error) {
	if acc == nil || bundle == nil {
		return DesktopTaskAccount{}, errors.New("desktop account credentials unavailable")
	}
	publicConfig, sensitiveConfig, err := s.accountPublishConfig(acc)
	if err != nil {
		return DesktopTaskAccount{}, err
	}
	return DesktopTaskAccount{ID: acc.ID, TenantID: tenantID, PlatformCode: acc.PlatformCode,
		AccountName: acc.AccountName, LoginName: acc.LoginName, PlatformSubjectHash: acc.PlatformSubjectHash,
		Cookies:     *bundle,
		ExtraConfig: publicConfig, SensitiveConfig: sensitiveConfig}, nil
}

// persistDesktopTaskSnapshot freezes the asset reference list under the
// current attempt. The article may still be edited after claim; serving assets
// by re-reading that mutable row could otherwise pair old text with new images.
func (s *Service) persistDesktopTaskSnapshot(ctx context.Context, rec *publish.Record, lease *DesktopPublishLease, assets []DesktopTaskAsset, digest, challenge string) error {
	var extra recordExtra
	if len(rec.Extra) > 0 {
		if err := json.Unmarshal(rec.Extra, &extra); err != nil {
			return fmt.Errorf("发布记录素材快照无效: %w", err)
		}
	}
	extra.DesktopAttemptID = lease.AttemptID
	extra.DesktopAssets = append([]DesktopTaskAsset(nil), assets...)
	extra.DesktopSnapshotDigest = digest
	encoded, err := json.Marshal(extra)
	if err != nil {
		return err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked publish.Record
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ? AND attempt_id = ? AND status = ? AND execution_channel = ?",
				rec.ID, rec.TenantID, lease.AttemptID, publish.StatusRunning, publish.ExecutionDesktop).
			First(&locked).Error; err != nil {
			return ErrDesktopLeaseConflict
		}
		var current DesktopPublishLease
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND record_id = ? AND attempt_id = ?", lease.ID, rec.ID, lease.AttemptID).
			First(&current).Error; err != nil || current.CancelRequested {
			return ErrDesktopLeaseConflict
		}
		if err := tx.Model(&publish.Record{}).Where("id = ? AND attempt_id = ?", rec.ID, lease.AttemptID).
			Update("extra", encoded).Error; err != nil {
			return err
		}
		res := tx.Model(&DesktopPublishLease{}).Where("id = ? AND attempt_id = ?", lease.ID, lease.AttemptID).
			Updates(map[string]any{"task_snapshot_digest": digest, "checkpoint_challenge": challenge, "updated_at": time.Now()})
		if res.Error != nil || res.RowsAffected != 1 {
			return ErrDesktopLeaseConflict
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	rec.Extra = encoded
	lease.TaskSnapshotDigest = digest
	lease.CheckpointChallenge = challenge
	return nil
}

func desktopTaskAssets(coverURL, content string) []DesktopTaskAsset {
	assets := make([]DesktopTaskAsset, 0)
	if coverURL = strings.TrimSpace(coverURL); coverURL != "" {
		assets = append(assets, DesktopTaskAsset{ID: "cover", SourceRef: coverURL, Kind: "cover"})
	}
	for index, ref := range browserkit.ExtractImageRefs(content) {
		assets = append(assets, DesktopTaskAsset{ID: "inline-" + strconv.Itoa(index), SourceRef: ref, Kind: "inline"})
	}
	return assets
}

func desktopTaskSnapshotDigest(task *DesktopPublishTask, credentialVersion uint64, bundleSchemaVersion int, platformSubjectHash string) (string, error) {
	// Keep the digest scoped to immutable task identity plus the exact article
	// and asset snapshot. Account secrets are deliberately excluded.
	snapshot := struct {
		RecordID            int64              `json:"record_id"`
		AttemptID           string             `json:"attempt_id"`
		PlatformCode        string             `json:"platform_code"`
		FinalSubmitMode     string             `json:"final_submit_mode"`
		Article             DesktopTaskArticle `json:"article"`
		AccountID           int64              `json:"account_id"`
		DeclareAI           bool               `json:"declare_ai"`
		CredentialVersion   uint64             `json:"credential_version"`
		BundleSchemaVersion int                `json:"bundle_schema_version"`
		PlatformSubjectHash string             `json:"platform_subject_hash"`
		PublicConfig        map[string]string  `json:"public_config"`
		SensitiveConfig     map[string]string  `json:"sensitive_config"`
		Assets              []DesktopTaskAsset `json:"assets"`
	}{
		RecordID: task.RecordID, AttemptID: task.AttemptID, PlatformCode: task.PlatformCode,
		FinalSubmitMode: task.FinalSubmitMode,
		Article:         task.Article, AccountID: task.Account.ID, DeclareAI: task.DeclareAIGenerated,
		CredentialVersion: credentialVersion, BundleSchemaVersion: bundleSchemaVersion,
		PlatformSubjectHash: strings.TrimSpace(platformSubjectHash),
		PublicConfig:        task.Account.ExtraConfig, SensitiveConfig: task.Account.SensitiveConfig,
		Assets: task.Assets,
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func desktopCheckpointChallenge() (string, error) {
	var challenge [32]byte
	if _, err := rand.Read(challenge[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(challenge[:]), nil
}

func desktopCheckpointToken(challenge, snapshotDigest string, recordID int64, attemptID string) string {
	hash := sha256.New()
	_, _ = io.WriteString(hash, "desktop-checkpoint-v1\x00")
	_, _ = io.WriteString(hash, challenge)
	_, _ = io.WriteString(hash, "\x00"+snapshotDigest)
	_, _ = io.WriteString(hash, "\x00"+strconv.FormatInt(recordID, 10)+"\x00"+attemptID)
	return hex.EncodeToString(hash.Sum(nil))
}

func (s *Service) RenewDesktopPublishLease(ctx context.Context, tenantID int64, input DesktopEventInput) (*DesktopControl, error) {
	now := time.Now()
	until := now.Add(desktopLeaseTTL)
	res := s.db.WithContext(ctx).Model(&DesktopPublishLease{}).
		Where("id = ? AND record_id = ? AND tenant_id = ? AND device_id = ? AND attempt_id = ? AND lease_until > ?",
			input.LeaseID, input.RecordID, tenantID, input.DeviceID, input.AttemptID, now).
		Updates(map[string]any{"lease_until": until, "last_heartbeat_at": now, "updated_at": now})
	if res.Error != nil || res.RowsAffected != 1 {
		return nil, ErrDesktopLeaseConflict
	}
	var lease DesktopPublishLease
	if err := s.db.WithContext(ctx).First(&lease, "id = ?", input.LeaseID).Error; err != nil {
		return nil, err
	}
	var rec publish.Record
	if err := s.db.WithContext(ctx).Select("status", "control_mode").First(&rec, input.RecordID).Error; err != nil {
		return nil, err
	}
	_ = s.db.WithContext(ctx).Model(&publish.Record{}).Where("id = ? AND attempt_id = ?", input.RecordID, input.AttemptID).
		Updates(map[string]any{"last_heartbeat_at": now, "updated_at": now}).Error
	return &DesktopControl{CancelRequested: lease.CancelRequested, ControlMode: rec.ControlMode, Status: rec.Status}, nil
}

func (s *Service) AppendDesktopPublishEvent(ctx context.Context, tenantID int64, input DesktopEventInput) error {
	if !validDesktopControlMode(input.ControlMode) || strings.TrimSpace(input.EventType) == "" || input.EventSequence == 0 {
		return errors.New("invalid desktop publish event")
	}
	if input.OccurredAt.IsZero() {
		input.OccurredAt = time.Now()
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		rec, lease, duplicate, err := lockDesktopAttempt(tx, tenantID, input, input.EventType)
		if err != nil || duplicate {
			return err
		}
		if input.EventSequence != rec.EventSequence+1 {
			return ErrDesktopEventGap
		}
		payload := input.Payload
		if len(payload) == 0 || !json.Valid(payload) {
			payload = json.RawMessage(`{}`)
		}
		event := DesktopPublishEvent{RecordID: rec.ID, TenantID: tenantID, AttemptID: input.AttemptID,
			LeaseID: lease.ID, EventSequence: input.EventSequence, AgentName: truncate(input.AgentName, 64),
			EventType: truncate(input.EventType, 40), ControlMode: input.ControlMode,
			Payload: payload, OccurredAt: input.OccurredAt, CreatedAt: time.Now()}
		if err := tx.Create(&event).Error; err != nil {
			return err
		}
		updates := map[string]any{"event_sequence": input.EventSequence, "current_agent": truncate(input.AgentName, 64),
			"current_step": truncate(input.CurrentStep, 200), "control_mode": input.ControlMode,
			"progress_percent": input.Progress, "last_heartbeat_at": time.Now(), "updated_at": time.Now()}
		if input.EventType == "human_activity" || input.ControlMode == "human_active" {
			updates["manual_intervention_at"] = input.OccurredAt
		}
		return tx.Model(&publish.Record{}).Where("id = ? AND attempt_id = ? AND status = ?", rec.ID, input.AttemptID, publish.StatusRunning).
			Updates(updates).Error
	})
}

type desktopCheckpointPayload struct {
	ArticleID          int64  `json:"articleId"`
	ContentFingerprint string `json:"contentFingerprint"`
	SubmittedTitle     string `json:"submittedTitle"`
	TaskChallenge      string `json:"taskChallenge"`
	SubmitInitiator    string `json:"submitInitiator"`
}

// DesktopCheckpointResult is a one-shot authorization result. Armed is true
// only for the transaction that durably creates the final-submit checkpoint.
// An identical replay proves that submission may already have started, but it
// must never be interpreted as a second permission to click the final control.
type DesktopCheckpointResult struct {
	Armed          bool `json:"armed"`
	AlreadyStarted bool `json:"already_started"`
}

func parseDesktopCheckpointPayload(articleID int64, lease *DesktopPublishLease, raw json.RawMessage) (desktopCheckpointPayload, json.RawMessage, error) {
	var payload desktopCheckpointPayload
	if err := json.Unmarshal(raw, &payload); err != nil || articleID <= 0 || payload.ArticleID != articleID || lease == nil {
		return desktopCheckpointPayload{}, nil, ErrDesktopUnsafeCheckpoint
	}
	if payload.SubmitInitiator != "" && payload.SubmitInitiator != "human" && payload.SubmitInitiator != "agent" {
		return desktopCheckpointPayload{}, nil, ErrDesktopUnsafeCheckpoint
	}
	payload.ContentFingerprint = strings.TrimSpace(payload.ContentFingerprint)
	payload.SubmittedTitle = strings.Join(strings.Fields(payload.SubmittedTitle), " ")
	digest, err := hex.DecodeString(payload.ContentFingerprint)
	if err != nil || len(digest) != sha256.Size || payload.ContentFingerprint != strings.ToLower(payload.ContentFingerprint) || payload.SubmittedTitle == "" {
		return desktopCheckpointPayload{}, nil, ErrDesktopUnsafeCheckpoint
	}
	wantChallenge, err := hex.DecodeString(desktopCheckpointToken(
		lease.CheckpointChallenge, lease.TaskSnapshotDigest, lease.RecordID, lease.AttemptID))
	gotChallenge, gotErr := hex.DecodeString(strings.TrimSpace(payload.TaskChallenge))
	if err != nil || gotErr != nil || len(wantChallenge) != sha256.Size || len(gotChallenge) != sha256.Size ||
		len(strings.TrimSpace(lease.TaskSnapshotDigest)) != sha256.Size*2 ||
		subtle.ConstantTimeCompare(wantChallenge, gotChallenge) != 1 {
		return desktopCheckpointPayload{}, nil, ErrDesktopUnsafeCheckpoint
	}
	return payload, append(json.RawMessage(nil), raw...), nil
}

func validateDesktopCheckpointPayload(articleID int64, lease *DesktopPublishLease, raw json.RawMessage) (json.RawMessage, error) {
	_, validated, err := parseDesktopCheckpointPayload(articleID, lease, raw)
	return validated, err
}

// New desktop executors must persist the manual waiting state before a human
// can arm the one-shot final-submit checkpoint. Older executors retain their
// existing checkpoint contract until their platform acceptance is upgraded.
func requireDesktopManualFinalCheckpointTx(tx *gorm.DB, rec *publish.Record, lease *DesktopPublishLease, sequence uint64, initiator string) error {
	if desktopLeaseMode(lease) == DesktopFinalSubmitAuto {
		if initiator != "agent" || !DesktopRevisionAtLeast(rec.ExecutorRevision, minDesktopAutoRevision) {
			return ErrDesktopUnsafeCheckpoint
		}
		approved, err := desktopFinalAutoAdmissionTx(tx, lease, rec.PlatformCode, rec.ExecutorRevision)
		if err != nil || !approved {
			return ErrDesktopUnsafeCheckpoint
		}
		return nil
	}
	if !DesktopRevisionAtLeast(rec.ExecutorRevision, "0.2.26") {
		return nil
	}
	if initiator != "human" {
		return ErrDesktopUnsafeCheckpoint
	}
	var waitingCount int64
	if err := tx.Model(&DesktopPublishEvent{}).
		Where("record_id = ? AND tenant_id = ? AND attempt_id = ? AND lease_id = ? AND event_type = ? AND event_sequence < ?",
			rec.ID, rec.TenantID, rec.AttemptID, lease.ID, "manual_submit_waiting", sequence).
		Limit(1).Count(&waitingCount).Error; err != nil {
		return err
	}
	if waitingCount == 0 {
		return ErrDesktopUnsafeCheckpoint
	}
	return nil
}

func (s *Service) CheckpointDesktopFinalSubmit(ctx context.Context, tenantID int64, input DesktopEventInput) (DesktopCheckpointResult, error) {
	input.EventType = "final_submit_checkpoint"
	input.ControlMode = "final_submitting"
	if input.CurrentStep == "" {
		input.CurrentStep = "最终提交检查点已确认"
	}
	if input.OccurredAt.IsZero() {
		input.OccurredAt = time.Now()
	}
	dedupRejected := false
	armed := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		rec, lease, duplicate, err := lockDesktopAttempt(tx, tenantID, input, input.EventType)
		if err != nil {
			return err
		}
		if duplicate {
			if rec.Status == publish.StatusFailed && rec.ErrorCode == "dedup_submit_blocked" {
				dedupRejected = true
			}
			var existing DesktopPublishEvent
			if err := tx.Select("payload").Where("record_id = ? AND tenant_id = ? AND attempt_id = ? AND event_sequence = ?",
				rec.ID, tenantID, input.AttemptID, input.EventSequence).First(&existing).Error; err != nil || !sameJSON(existing.Payload, input.Payload) {
				return ErrDesktopEventGap
			}
			// The original transaction already consumed the one-shot submit
			// authorization. Preserve idempotent state recognition without
			// returning another armed result to the browser coordinator.
			return nil
		}
		// DeleteRecord sets cancel_requested while holding the same record ->
		// lease lock order. Once observed, the irreversible checkpoint is closed.
		if lease.CancelRequested {
			return ErrDesktopLeaseConflict
		}
		if input.EventSequence != rec.EventSequence+1 {
			return ErrDesktopEventGap
		}
		if rec.FinalSubmitStartedAt != nil {
			return ErrDesktopSubmitStarted
		}
		if desktopLeaseMode(lease) == DesktopFinalSubmitAuto {
			approved, approvalErr := desktopFinalAutoAdmissionTx(tx, lease, rec.PlatformCode, rec.ExecutorRevision)
			if approvalErr != nil || !approved {
				return ErrDesktopUnsafeCheckpoint
			}
			acceptance, acceptanceErr := desktopAcceptanceFromDB(tx, rec.PlatformCode)
			if acceptanceErr != nil {
				return ErrDesktopUnsafeCheckpoint
			}
			if allowed, _ := evaluateDesktopClaimAdmission(acceptance, rec.ExecutorRevision, rec.CreatedAt); !allowed {
				return ErrDesktopUnsafeCheckpoint
			}
		} else {
			if err := desktopCheckpointRolloutAdmissionTx(tx, *rec, time.Now()); err != nil {
				return err
			}
		}
		if err := requireDesktopCheckpointAccountTx(tx, rec); err != nil {
			return err
		}
		// A circuit can open after claim while the browser is filling the form.
		// Recheck the shared durable circuit immediately before the irreversible
		// checkpoint, using the established record -> circuit lock order.
		if err := s.requireNoActivePlatformCircuitTx(tx, rec.PlatformCode, time.Now()); err != nil {
			return err
		}
		checkpoint, payload, err := parseDesktopCheckpointPayload(rec.ArticleID, lease, input.Payload)
		if err != nil {
			return err
		}
		if err := requireDesktopManualFinalCheckpointTx(tx, rec, lease, input.EventSequence, checkpoint.SubmitInitiator); err != nil {
			return err
		}
		if err := s.lockArticleAndRejectCompetingSubmit(tx, *rec); err != nil {
			if !errors.Is(err, errCompetingSubmit) {
				return err
			}
			// This is a legacy/race backstop: normal claim serialization prevents
			// two records from reaching running. If one does, retire this attempt
			// inside the same transaction and remove its lease. Returning a lease
			// conflict after commit guarantees the coordinator never acknowledges
			// the checkpoint or permits a browser click.
			event := DesktopPublishEvent{RecordID: rec.ID, TenantID: tenantID, AttemptID: input.AttemptID,
				LeaseID: lease.ID, EventSequence: input.EventSequence, AgentName: "PublishCoordinator",
				EventType: input.EventType, ControlMode: "paused", Payload: payload,
				OccurredAt: input.OccurredAt, CreatedAt: time.Now()}
			if err := tx.Create(&event).Error; err != nil {
				return err
			}
			res := tx.Model(&publish.Record{}).
				Where("id = ? AND attempt_id = ? AND status = ? AND final_submit_started_at IS NULL",
					rec.ID, input.AttemptID, publish.StatusRunning).
				Updates(map[string]any{
					"status": publish.StatusFailed, "event_sequence": input.EventSequence,
					"current_agent": "PublishCoordinator", "current_step": "去重策略已阻止最终提交",
					"control_mode": "paused", "error_code": "dedup_submit_blocked",
					"error_message": "其它发布任务已进入最终提交，当前任务未点击发布按钮",
					"updated_at":    time.Now(),
				})
			if res.Error != nil || res.RowsAffected != 1 {
				return ErrDesktopLeaseConflict
			}
			if err := tx.Delete(&DesktopPublishLease{}, "id = ?", lease.ID).Error; err != nil {
				return err
			}
			dedupRejected = true
			return nil
		}
		event := DesktopPublishEvent{RecordID: rec.ID, TenantID: tenantID, AttemptID: input.AttemptID,
			LeaseID: lease.ID, EventSequence: input.EventSequence, AgentName: truncate(input.AgentName, 64),
			EventType: input.EventType, ControlMode: input.ControlMode, Payload: payload,
			OccurredAt: input.OccurredAt, CreatedAt: time.Now()}
		if err := tx.Create(&event).Error; err != nil {
			return err
		}
		updates := map[string]any{"event_sequence": input.EventSequence, "current_agent": truncate(input.AgentName, 64),
			"current_step": truncate(input.CurrentStep, 200), "control_mode": "final_submitting",
			"last_heartbeat_at": time.Now(), "updated_at": time.Now()}
		if rec.FinalSubmitStartedAt == nil {
			updates["final_submit_started_at"] = input.OccurredAt
		}
		var extra recordExtra
		if len(rec.Extra) > 0 {
			if err := json.Unmarshal(rec.Extra, &extra); err != nil {
				return ErrDesktopUnsafeCheckpoint
			}
		}
		extra.SubmittedTitle = checkpoint.SubmittedTitle
		extra.CheckpointSnapshotDigest = checkpoint.ContentFingerprint
		encodedExtra, err := json.Marshal(extra)
		if err != nil {
			return err
		}
		updates["extra"] = encodedExtra
		res := tx.Model(&publish.Record{}).
			Where("id = ? AND attempt_id = ? AND status = ?", rec.ID, input.AttemptID, publish.StatusRunning).
			Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrDesktopLeaseConflict
		}
		armed = true
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return DesktopCheckpointResult{}, err
	}
	if dedupRejected {
		return DesktopCheckpointResult{}, ErrDesktopLeaseConflict
	}
	return DesktopCheckpointResult{Armed: armed, AlreadyStarted: !armed}, nil
}

func sameJSON(left, right json.RawMessage) bool {
	leftCanonical, leftErr := canonicalJSON(left)
	rightCanonical, rightErr := canonicalJSON(right)
	return leftErr == nil && rightErr == nil && bytes.Equal(leftCanonical, rightCanonical)
}

func canonicalJSON(raw json.RawMessage) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("multiple JSON values")
		}
		return nil, err
	}
	return json.Marshal(value)
}

func (s *Service) CompleteDesktopPublish(ctx context.Context, tenantID int64, input DesktopCompleteInput) error {
	if !validDesktopSubmissionReceipt(input.SubmissionReceipt) {
		return ErrDesktopUnsafeResult
	}
	now := time.Now()
	if input.PublishedAt == nil {
		input.PublishedAt = &now
	}
	var completed publish.Record
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		eventInput := DesktopEventInput{RecordID: input.RecordID, AttemptID: input.AttemptID, LeaseID: input.LeaseID,
			DeviceID: input.DeviceID, EventSequence: input.EventSequence}
		rec, lease, duplicate, err := lockDesktopAttempt(tx, tenantID, eventInput, "publish_complete")
		if err != nil {
			return err
		}
		if duplicate && rec.Status == publish.StatusSuccess {
			return nil
		}
		postID, publishedURL, evidenceErr := desktopCompletionEvidence(
			rec.PlatformCode, input.SubmissionReceipt, input.PlatformPostID, input.PublishedURL,
		)
		if evidenceErr != nil {
			return ErrDesktopUnsafeResult
		}
		input.PlatformPostID = postID
		input.PublishedURL = publishedURL
		if input.EventSequence != rec.EventSequence+1 || rec.FinalSubmitStartedAt == nil {
			return ErrDesktopEventGap
		}
		var ex map[string]json.RawMessage
		if len(rec.Extra) != 0 {
			if err := json.Unmarshal(rec.Extra, &ex); err != nil {
				return ErrDesktopUnsafeResult
			}
		}
		if ex == nil {
			ex = make(map[string]json.RawMessage)
		}
		if input.SubmissionReceipt != "" {
			receiptJSON, err := json.Marshal(input.SubmissionReceipt)
			if err != nil {
				return err
			}
			ex["submission_receipt"] = receiptJSON
		}
		updatedExtra, err := json.Marshal(ex)
		if err != nil {
			return err
		}
		payload, err := json.Marshal(struct {
			SubmissionReceipt string `json:"submission_receipt,omitempty"`
		}{SubmissionReceipt: input.SubmissionReceipt})
		if err != nil {
			return err
		}
		event := DesktopPublishEvent{RecordID: rec.ID, TenantID: tenantID, AttemptID: input.AttemptID,
			LeaseID: lease.ID, EventSequence: input.EventSequence, AgentName: "ResultVerifierAgent",
			EventType: "publish_complete", ControlMode: "agent", Payload: payload,
			OccurredAt: now, CreatedAt: now}
		if err := tx.Create(&event).Error; err != nil {
			return err
		}
		res := tx.Model(&publish.Record{}).Where("id = ? AND attempt_id = ? AND status = ?", rec.ID, input.AttemptID, publish.StatusRunning).
			Updates(map[string]any{"status": publish.StatusSuccess, "event_sequence": input.EventSequence,
				"current_agent": "ResultVerifierAgent", "current_step": "发布成功", "control_mode": "agent", "progress_percent": 100,
				"platform_post_id": input.PlatformPostID, "published_url": input.PublishedURL,
				"published_at": input.PublishedAt, "error_code": "", "error_message": "", "extra": updatedExtra, "updated_at": now})
		if res.Error != nil || res.RowsAffected != 1 {
			return ErrDesktopLeaseConflict
		}
		if err := tx.Delete(&DesktopPublishLease{}, "id = ?", lease.ID).Error; err != nil {
			return err
		}
		completed = *rec
		return nil
	})
	if err != nil {
		return err
	}
	if completed.ID != 0 {
		_ = s.articles.MarkPublished(completed.TenantID, completed.ArticleID)
		_ = s.accounts.MarkHealth(completed.TenantID, completed.AccountID, platformaccount.StatusHealthy, "桌面发布成功")
		if admission, gateErr := s.rolloutGateAdmission(completed, now); gateErr == nil && admission.Canary {
			_ = s.recordRolloutCanaryOutcome(completed, nil, now)
		}
	}
	return nil
}

var desktopSuccessIDPatterns = map[string]*regexp.Regexp{
	"csdn":    regexp.MustCompile(`/article/details/(\d+)(?:/|$)`),
	"jianshu": regexp.MustCompile(`/p/([A-Za-z0-9]+)(?:/|$)`),
	"toutiao": regexp.MustCompile(`/(?:article|item)/(\d+)(?:/|$)`),
	"sohu":    regexp.MustCompile(`/a/(\d+_\d+)(?:/|$)`),
}

var desktopZhihuArticlePath = regexp.MustCompile(`^/p/(\d+)$`)

// normalizeDesktopSuccessEvidence makes the success identity deterministic
// across the Python sidecar and cloud service. A real platform ID wins. When a
// platform exposes only a direct article URL, the canonical URL itself is kept
// with an explicit prefix rather than inventing a random or content-derived ID.
func normalizeDesktopSuccessEvidence(platformCode, reportedID, rawURL string) (string, string, error) {
	canonicalURL, err := canonicalDesktopPublishedURL(platformCode, rawURL)
	if err != nil {
		return "", "", err
	}
	// All five desktop publishers expose a direct article URL. An ID without
	// that platform-bound URL cannot be audited and must not terminalize the
	// checkpointed attempt as success.
	if !desktopDirectArticleURL(platformCode, canonicalURL) {
		return "", "", ErrDesktopUnsafeResult
	}
	extractedID := desktopPostIDFromURL(platformCode, canonicalURL)
	reportedID = strings.TrimSpace(reportedID)
	if extractedID != "" {
		if reportedID != "" && reportedID != extractedID {
			return "", "", ErrDesktopUnsafeResult
		}
		return extractedID, canonicalURL, nil
	}
	fallback := "url:" + canonicalURL
	if reportedID != "" && reportedID != fallback {
		return "", "", ErrDesktopUnsafeResult
	}
	if canonicalURL == "" || !stableVerificationPostID(fallback) {
		return "", "", ErrDesktopUnsafeResult
	}
	return fallback, canonicalURL, nil
}

func desktopDirectArticleURL(platformCode, canonicalURL string) bool {
	u, err := url.Parse(canonicalURL)
	if err != nil || canonicalURL == "" {
		return false
	}
	if platformCode == "zhihu" {
		return strings.EqualFold(u.Host, "zhuanlan.zhihu.com") && u.RawQuery == "" &&
			u.RawPath == "" && u.Fragment == "" &&
			desktopZhihuArticlePath.MatchString(u.Path)
	}
	if platformCode == "eastmoney" || platformCode == "tonghuashun" {
		return persistedCanonicalArticleURL(platformCode, canonicalURL) == canonicalURL
	}
	patterns := map[string]*regexp.Regexp{
		"csdn":    regexp.MustCompile(`/article/details/[^/]+(?:/|$)`),
		"jianshu": regexp.MustCompile(`/p/[^/]+(?:/|$)`),
		"toutiao": regexp.MustCompile(`/(?:article|item)/[^/]+(?:/|$)`),
		"sohu":    regexp.MustCompile(`/a/[^/]+(?:/|$)`),
	}
	code := strings.TrimSpace(platformCode)
	if pattern := patterns[code]; pattern != nil {
		return pattern.MatchString(u.Path)
	}
	if code == "baijiahao" && strings.TrimSuffix(u.Path, "/") == "/s" {
		return u.Query().Get("id") != "" || u.Query().Get("nid") != ""
	}
	return false
}

func canonicalDesktopPublishedURL(platformCode, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if !safeVerifiedPublishedURL(platformCode, raw) {
		return "", ErrDesktopUnsafeResult
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", ErrDesktopUnsafeResult
	}
	u.Scheme = "https"
	u.Host = strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if u.Path == "" {
		u.Path = "/"
	}
	u.RawQuery = u.Query().Encode()
	u.Fragment = ""
	u.RawFragment = ""
	u.ForceQuery = false
	return u.String(), nil
}

func desktopPostIDFromURL(platformCode, canonicalURL string) string {
	if canonicalURL == "" {
		return ""
	}
	if platformCode == "zhihu" {
		u, err := url.Parse(canonicalURL)
		if err != nil {
			return ""
		}
		if match := desktopZhihuArticlePath.FindStringSubmatch(u.Path); len(match) == 2 {
			return match[1]
		}
		return ""
	}
	if platformCode == "eastmoney" || platformCode == "tonghuashun" {
		return stablePostIDFromCanonicalArticleURL(platformCode, canonicalURL)
	}
	u, err := url.Parse(canonicalURL)
	if err != nil {
		return ""
	}
	code := strings.TrimSpace(platformCode)
	if pattern := desktopSuccessIDPatterns[code]; pattern != nil {
		if match := pattern.FindStringSubmatch(u.Path); len(match) == 2 {
			return match[1]
		}
	}
	if code == "baijiahao" {
		candidate := u.Query().Get("id")
		if candidate == "" {
			candidate = u.Query().Get("nid")
		}
		if len(candidate) >= 6 {
			if _, err := strconv.ParseUint(candidate, 10, 64); err == nil {
				return candidate
			}
		}
	}
	if code == "toutiao" {
		candidate := u.Query().Get("pgc_id")
		if candidate != "" {
			if _, err := strconv.ParseUint(candidate, 10, 64); err == nil {
				return candidate
			}
		}
	}
	return ""
}

func (s *Service) FailDesktopPublish(ctx context.Context, tenantID int64, input DesktopEventInput, code, message string) error {
	now := time.Now()
	code, message = normalizeDesktopFailure(code)
	originalCode := code
	var failedAccountID int64
	var failedRecord publish.Record
	circuitPlatform := ""
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		rec, lease, duplicate, err := lockDesktopAttempt(tx, tenantID, input, "publish_failed")
		if err != nil {
			return err
		}
		if duplicate && (rec.Status == publish.StatusFailed || rec.Status == publish.StatusUnknown) {
			return nil
		}
		if input.EventSequence != rec.EventSequence+1 {
			return ErrDesktopEventGap
		}
		message = desktopFailureSafeMessage(code, message, rec.PlatformCode, input.Payload, rec.FinalSubmitStartedAt != nil)
		var ex recordExtra
		_ = json.Unmarshal(rec.Extra, &ex)
		failureStep := ex.CurrentStep
		if stage := desktopFailureStage(input.Payload); stage != "" {
			failureStep = stage
		}
		status := desktopFailureRecordStatus(code, rec.FinalSubmitStartedAt != nil)
		currentStep := "发布失败"
		if rec.FinalSubmitStartedAt == nil && rec.PlatformCode == "toutiao" && code == "desktop_pre_submit_validation_failed" && desktopFailureStage(input.Payload) == "human_interrupted" {
			currentStep = "人工操作打断自动提交"
		}
		if rec.FinalSubmitStartedAt == nil && rec.PlatformCode == "jianshu" && code == "platform_down" && desktopDraftSaveReason(input.Payload) != "" {
			currentStep = message
		}
		if rec.FinalSubmitStartedAt != nil {
			if status == publish.StatusFailed {
				currentStep = "平台明确拒绝（最终提交已开始，禁止重试）"
			} else {
				currentStep = "最终提交结果未知，请人工核验"
				code = "submit_result_unknown"
				message = "最终提交已开始但结果未知，请登录平台人工核验，禁止重试"
			}
		}
		event := DesktopPublishEvent{RecordID: rec.ID, TenantID: tenantID, AttemptID: input.AttemptID,
			LeaseID: lease.ID, EventSequence: input.EventSequence, AgentName: truncate(input.AgentName, 64),
			EventType: "publish_failed", ControlMode: "paused", Payload: desktopFailureEventPayload(input.Payload, code, message, rec.PlatformCode, rec.FinalSubmitStartedAt != nil), OccurredAt: now, CreatedAt: now}
		if err := tx.Create(&event).Error; err != nil {
			return err
		}
		ex.CurrentStep = currentStep
		if rateLimitStep := applyRateLimitRecovery(&ex, code, now); rateLimitStep != "" {
			currentStep = rateLimitStep
			ex.CurrentStep = rateLimitStep
		}
		ex.FailurePhase, ex.FailureFingerprint, ex.RetrySafety = deriveFailureDiagnostics(
			rec.PlatformCode, failureStep, code, rec.FinalSubmitStartedAt != nil,
		)
		extraJSON, err := json.Marshal(ex)
		if err != nil {
			return err
		}
		if err := tx.Model(&publish.Record{}).Where("id = ? AND attempt_id = ? AND status = ?", rec.ID, input.AttemptID, publish.StatusRunning).
			Updates(map[string]any{"status": status, "event_sequence": input.EventSequence, "current_agent": truncate(input.AgentName, 64),
				"current_step": currentStep, "control_mode": "paused", "error_code": truncate(code, 60),
				"error_message": truncate(message, 480), "extra": extraJSON, "updated_at": now}).Error; err != nil {
			return err
		}
		if status == publish.StatusFailed && rec.FinalSubmitStartedAt == nil &&
			ex.RetrySafety == retrySafetySafeBeforeSubmit && ex.FailureFingerprint != "" {
			circuitPlatform = rec.PlatformCode
			if err := recordPlatformFailureEventTx(tx, rec.PlatformCode, ex.FailureFingerprint, now); err != nil {
				return err
			}
		}
		failedAccountID = rec.AccountID
		failedRecord = *rec
		return tx.Delete(&DesktopPublishLease{}, "id = ?", lease.ID).Error
	})
	if circuitPlatform != "" {
		if err != nil {
			s.setPlatformCircuitFailureOverride(circuitPlatform)
		}
	}
	if err != nil {
		return err
	}
	if failedAccountID != 0 {
		switch originalCode {
		case "login_required":
			_ = s.accounts.MarkHealth(tenantID, failedAccountID, platformaccount.StatusExpired, "桌面发布检测到登录失效")
		case "account_banned":
			_ = s.accounts.MarkHealth(tenantID, failedAccountID, platformaccount.StatusBanned, "桌面发布检测到账号封禁")
		}
		if admission, gateErr := s.rolloutGateAdmission(failedRecord, now); gateErr == nil && admission.Canary {
			_ = s.recordRolloutCanaryOutcome(failedRecord, errors.New("desktop publish failed"), now)
		}
	}
	return nil
}

func desktopAuthoritativePostCheckpointFailure(code string) bool {
	switch strings.TrimSpace(code) {
	case "content_rejected", "rate_limit", "account_banned":
		return true
	default:
		return false
	}
}

func desktopFailureRecordStatus(code string, postCheckpoint bool) string {
	if postCheckpoint && !desktopAuthoritativePostCheckpointFailure(code) {
		return publish.StatusUnknown
	}
	return publish.StatusFailed
}

func desktopFailureEventPayload(raw json.RawMessage, code, message, platformCode string, postCheckpoint bool) json.RawMessage {
	payload := map[string]string{
		"code":    truncate(code, 60),
		"message": truncate(message, 480),
	}
	if stage := desktopFailureStage(raw); stage != "" &&
		(stage != "human_interrupted" || (platformCode == "toutiao" && code == "desktop_pre_submit_validation_failed" && !postCheckpoint)) {
		payload["failureStage"] = stage
	}
	if platformCode == "jianshu" && code == "platform_down" && !postCheckpoint {
		if reason := desktopDraftSaveReason(raw); reason != "" {
			payload["draftSaveReason"] = reason
		}
	}
	if platformCode == "toutiao" && code == "platform_down" && !postCheckpoint &&
		payload["failureStage"] == "platform_execution" {
		var incoming map[string]json.RawMessage
		if json.Unmarshal(raw, &incoming) == nil {
			var substage string
			if json.Unmarshal(incoming["failureSubstage"], &substage) == nil &&
				(substage == "title_control_missing" || substage == "title_input_unconfirmed") {
				payload["failureSubstage"] = substage
			}
		}
	}
	if platformCode == "zhihu" && code == "desktop_pre_submit_validation_failed" &&
		payload["failureStage"] == "final_validation" && !postCheckpoint {
		var incoming map[string]json.RawMessage
		if json.Unmarshal(raw, &incoming) == nil {
			for key, allowed := range desktopFinalValidationDiagnosticValues {
				var value string
				if json.Unmarshal(incoming[key], &value) == nil && allowed[value] {
					payload[key] = value
				}
			}
		}
	}
	if (platformCode == "toutiao" || platformCode == "jianshu") && postCheckpoint && code == "submit_result_unknown" {
		var incoming map[string]json.RawMessage
		if json.Unmarshal(raw, &incoming) == nil {
			for key, allowed := range desktopPostSubmitDiagnosticValues {
				var value string
				if json.Unmarshal(incoming[key], &value) == nil && allowed[value] {
					payload[key] = value
				}
			}
		}
	}
	encoded, _ := json.Marshal(payload)
	return encoded
}

var desktopFinalValidationDiagnosticValues = map[string]map[string]bool{
	"finalValidationCheck": {
		"page": true, "assets": true, "fingerprint": true,
		"manual_target": true, "unknown": true,
	},
	"finalValidationReason": {
		"closed_page": true, "extra_tab": true, "origin_changed": true,
		"path_changed": true, "cookies_changed": true, "storage_missing": true,
		"structure_changed": true, "editor_missing": true, "identity_changed": true,
		"content_changed": true, "asset_changed": true, "target_changed": true,
		"probe_error": true, "unknown": true,
	},
}

var desktopPostSubmitDiagnosticValues = map[string]map[string]bool{
	"postSubmitCause": {
		"authorization_invalidated": true, "publisher_unconfirmed": true,
		"unexpected_exception": true, "unavailable": true,
	},
	"postSubmitRequestState": {
		"none": true, "sent_no_response": true, "multiple_requests": true,
		"response_non2xx": true, "response_2xx": true, "request_aborted": true,
		"request_failed": true, "unavailable": true,
	},
	"postSubmitBusinessState": {
		"none": true, "multiple_requests": true, "http_failure": true,
		"read_failed": true, "unrecognized": true, "accepted": true,
		"rejected": true, "unavailable": true,
	},
	"postSubmitRoute": {
		"editor": true, "content_list": true, "other": true,
		"probe_error": true, "unavailable": true,
	},
	"postSubmitListSurface": {
		"not_applicable": true, "loading": true, "candidate_cards_visible": true,
		"no_candidate_cards": true, "probe_error": true, "unavailable": true,
	},
	"postSubmitPhase": {
		"none": true, "preview": true, "confirmation": true, "unavailable": true,
	},
	"postSubmitConfirmationState": {
		"not_attempted": true, "not_seen": true, "unique": true, "clicked": true,
		"ambiguous": true, "changed_after_checkpoint": true, "click_unknown": true,
		"probe_error": true, "unavailable": true,
	},
	"postSubmitReceiptPostID": {
		"none": true, "present": true, "missing": true, "invalid": true,
		"unavailable": true,
	},
}

func desktopFailureStage(raw json.RawMessage) string {
	var incoming struct {
		FailureStage string `json:"failureStage"`
	}
	_ = json.Unmarshal(raw, &incoming)
	stage := strings.ToLower(strings.TrimSpace(incoming.FailureStage))
	switch stage {
	case "browser_acquire", "guard_install", "resume_validation", "baseline_capture",
		"account_validation", "navigation_bootstrap", "final_validation", "human_interrupted",
		"platform_execution", "platform_rejected", "post_checkpoint":
		return stage
	default:
		return ""
	}
}

func desktopDraftSaveReason(raw json.RawMessage) string {
	var incoming struct {
		Reason string `json:"draftSaveReason"`
	}
	if json.Unmarshal(raw, &incoming) != nil {
		return ""
	}
	switch incoming.Reason {
	case "draft_identity_changed", "body_mismatch", "readback_timeout":
		return incoming.Reason
	default:
		return ""
	}
}

func desktopFailureSafeMessage(code, fallback, platformCode string, raw json.RawMessage, postCheckpoint bool) string {
	if postCheckpoint {
		return fallback
	}
	if platformCode == "toutiao" && code == "desktop_pre_submit_validation_failed" && desktopFailureStage(raw) == "human_interrupted" {
		return "人工操作打断自动提交，最终发布未开始"
	}
	if platformCode == "jianshu" && code == "platform_down" {
		switch desktopDraftSaveReason(raw) {
		case "draft_identity_changed":
			return "简书草稿身份变化，最终发布未开始"
		case "body_mismatch":
			return "简书草稿正文与目标文章不一致，最终发布未开始"
		case "readback_timeout":
			return "简书草稿回读超时，最终发布未开始"
		}
	}
	return fallback
}

// normalizeDesktopFailure treats every desktop payload as untrusted. Neither
// a client-provided code nor its free-form message may enter events, records or
// circuit fingerprints without a server-owned enumeration and message.
func normalizeDesktopFailure(code string) (string, string) {
	code = stableFailureCode(code)
	messages := map[string]string{
		"cert_unverified":                      "租户认证状态不允许发布",
		"login_required":                       "平台登录已失效，请重新登录",
		"captcha":                              "平台要求完成人机验证",
		"rate_limit":                           "平台触发频率限制",
		"content_rejected":                     "平台明确拒绝本次内容",
		"account_banned":                       "平台账号已被限制",
		"platform_down":                        "平台发布页面暂时不可用",
		"format_repair_exhausted":              "正文写入未完成，未点击发布",
		"unsupported":                          "当前平台发布模式暂不支持",
		"task_prepare_failed":                  "桌面发布任务准备失败",
		"submit_result_unknown":                "最终提交已开始但结果未知，请人工核验，禁止自动重试",
		"desktop_publish_failed":               "桌面发布执行失败",
		"desktop_guard_install_failed":         "无法安装桌面发布安全保护",
		"desktop_unexpected_tab":               "检测到额外浏览器标签页，任务已暂停",
		"desktop_baseline_not_ready":           "发布页安全基线尚未建立，任务已暂停",
		"manual_submit_target_missing":         "无法确认人工选择的最终提交控件",
		"manual_submit_target_unreadable":      "无法读取人工选择的最终提交控件",
		"manual_submit_target_changed":         "人工选择的最终提交控件已经变化",
		"desktop_storage_baseline_failed":      "无法校验平台账号本地登录态",
		"desktop_account_validation_failed":    "无法校验目标平台账号身份",
		"desktop_pre_submit_validation_failed": "最终提交前校验未通过",
		"desktop_draft_save_failed":            "平台草稿保存校验未通过",
		"unknown":                              "桌面发布发生未识别错误，详细内容已隐藏",
	}
	return code, messages[code]
}

func (s *Service) ReleaseDesktopPublish(ctx context.Context, tenantID int64, input DesktopEventInput) error {
	now := time.Now()
	eventType := desktopReleaseEventType(input.EventType)
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var released int64
		if input.EventSequence > 0 {
			if err := tx.Model(&DesktopPublishEvent{}).
				Where("record_id = ? AND tenant_id = ? AND attempt_id = ? AND lease_id = ? AND event_sequence = ? AND event_type = ?",
					input.RecordID, tenantID, input.AttemptID, input.LeaseID, input.EventSequence, eventType).
				Count(&released).Error; err != nil {
				return err
			}
			if released == 1 {
				return nil
			}
		}
		rec, lease, _, err := lockDesktopAttempt(tx, tenantID, input, eventType)
		if err != nil {
			return err
		}
		if input.EventSequence != rec.EventSequence+1 {
			return ErrDesktopEventGap
		}
		if err := tx.Create(&DesktopPublishEvent{RecordID: rec.ID, TenantID: tenantID, AttemptID: input.AttemptID,
			LeaseID: lease.ID, EventSequence: input.EventSequence, AgentName: "PublishCoordinator",
			EventType: eventType, ControlMode: "paused", Payload: json.RawMessage(`{}`),
			OccurredAt: now, CreatedAt: now}).Error; err != nil {
			return err
		}
		updates := map[string]any{"updated_at": now, "control_mode": "agent", "device_id": "", "event_sequence": input.EventSequence}
		if rec.FinalSubmitStartedAt != nil {
			updates["status"] = publish.StatusUnknown
			updates["current_step"] = "最终提交结果未知，请人工核验"
			updates["control_mode"] = "paused"
			updates["error_code"] = "submit_result_unknown"
			updates["error_message"] = "最终提交后客户端退出，结果未知，请人工核验"
		} else if lease.CancelRequested || eventType == "publish_cancelled" {
			if err := tx.Where("id = ? AND tenant_id = ? AND attempt_id = ? AND status = ?",
				rec.ID, tenantID, input.AttemptID, publish.StatusRunning).Delete(&publish.Record{}).Error; err != nil {
				return err
			}
			return tx.Delete(&DesktopPublishLease{}, "id = ?", lease.ID).Error
		} else {
			updates["status"] = publish.StatusPending
			updates["attempt_id"] = ""
			updates["current_agent"] = ""
			updates["current_step"] = "等待桌面客户端"
			updates["progress_percent"] = 0
			updates["event_sequence"] = 0
		}
		if err := tx.Model(&publish.Record{}).Where("id = ? AND attempt_id = ? AND status = ?", rec.ID, input.AttemptID, publish.StatusRunning).
			Updates(updates).Error; err != nil {
			return err
		}
		return tx.Delete(&DesktopPublishLease{}, "id = ?", lease.ID).Error
	})
}

func desktopReleaseEventType(requested string) string {
	if requested == "publish_cancelled" {
		return requested
	}
	return "publish_released"
}

func lockDesktopAttempt(tx *gorm.DB, tenantID int64, input DesktopEventInput, expectedEventType string) (*publish.Record, *DesktopPublishLease, bool, error) {
	var rec publish.Record
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND tenant_id = ? AND execution_channel = ? AND attempt_id = ?", input.RecordID, tenantID, publish.ExecutionDesktop, input.AttemptID).
		First(&rec).Error; err != nil {
		return nil, nil, false, ErrDesktopLeaseConflict
	}
	if input.EventSequence > 0 && input.EventSequence <= rec.EventSequence {
		// Idempotency is scoped to the exact executor. A different active device
		// must not be able to replay a known lease/event tuple after device
		// replacement, even though the replay would not advance state.
		if rec.DeviceID == "" || rec.DeviceID != input.DeviceID {
			return nil, nil, false, ErrDesktopLeaseConflict
		}
		var existing DesktopPublishEvent
		err := tx.Select("lease_id", "event_type").
			Where("record_id = ? AND tenant_id = ? AND attempt_id = ? AND event_sequence = ?",
				rec.ID, tenantID, input.AttemptID, input.EventSequence).
			First(&existing).Error
		if err != nil || !desktopDuplicateEventMatches(existing, input, expectedEventType) {
			return nil, nil, false, ErrDesktopEventGap
		}
		return &rec, nil, true, nil
	}
	if rec.Status != publish.StatusRunning {
		return nil, nil, false, ErrDesktopLeaseConflict
	}
	var lease DesktopPublishLease
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND record_id = ? AND tenant_id = ? AND device_id = ? AND attempt_id = ? AND lease_until > ?",
			input.LeaseID, input.RecordID, tenantID, input.DeviceID, input.AttemptID, time.Now()).First(&lease).Error; err != nil {
		return nil, nil, false, ErrDesktopLeaseConflict
	}
	return &rec, &lease, false, nil
}

func desktopDuplicateEventMatches(existing DesktopPublishEvent, input DesktopEventInput, expectedEventType string) bool {
	return existing.LeaseID == input.LeaseID && existing.EventType == truncate(expectedEventType, 40)
}

func (s *Service) recoverExpiredDesktopLeases(ctx context.Context, tenantID int64) {
	var leases []DesktopPublishLease
	now := time.Now()
	query := s.db.WithContext(ctx).Where("lease_until <= ?", now)
	limit := 100
	if tenantID > 0 {
		query = query.Where("tenant_id = ?", tenantID)
		limit = 20
	}
	if err := query.Order("lease_until ASC").Limit(limit).Find(&leases).Error; err != nil {
		return
	}
	for _, item := range leases {
		// Resolve the account without a row lock first. All mutable rows below are
		// then locked in the global order account -> record -> desktop lease. The
		// record can disappear between this read and the transaction; its account
		// identity is still sufficient to preserve the slot for the old executor.
		var identity struct {
			AccountID    int64
			TenantID     int64
			PlatformCode string
		}
		identityErr := s.db.WithContext(ctx).Model(&publish.Record{}).
			Select("account_id, tenant_id, platform_code").
			Where("id = ?", item.RecordID).Take(&identity).Error
		if identityErr != nil {
			if errors.Is(identityErr, gorm.ErrRecordNotFound) {
				// There is no account identity left from which a durable account guard
				// can be built. Absence of the record still does not prove the old
				// desktop process stopped, so retain the lease as a permanent device
				// quarantine for explicit operator investigation.
				_ = s.db.WithContext(ctx).Model(&DesktopPublishLease{}).
					Where("id = ? AND lease_until <= ?", item.ID, now).
					Updates(map[string]any{
						"lease_until": now.AddDate(100, 0, 0),
						"updated_at":  now,
					}).Error
			}
			continue
		}
		_ = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var account platformaccount.Account
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Select("id, tenant_id, platform_code").Where("id = ?", identity.AccountID).
				First(&account).Error; err != nil {
				return err
			}

			var rec publish.Record
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&rec, item.RecordID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					// The pre-read found this attempt, so deletion raced recovery. The
					// old executor may still run even though its record disappeared;
					// preserve the account before retiring the lease.
					var lease DesktopPublishLease
					if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
						Where("id = ? AND record_id = ? AND lease_until <= ?", item.ID, item.RecordID, now).
						First(&lease).Error; err != nil {
						return err
					}
					if err := preserveExpiredDesktopAccountGuardTx(tx, identity, account, lease, now); err != nil {
						return err
					}
					return tx.Delete(&DesktopPublishLease{}, "id = ?", lease.ID).Error
				}
				return err
			}
			var lease DesktopPublishLease
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("id = ? AND record_id = ? AND lease_until <= ?", item.ID, rec.ID, now).
				First(&lease).Error; err != nil {
				return err
			}
			if rec.Status == publish.StatusSuccess {
				// CompleteDesktopPublish normally removes the lease in the same
				// transaction. A historical leftover beside an authoritative success
				// is safe to retire and must not manufacture a permanent guard.
				return tx.Delete(&DesktopPublishLease{}, "id = ?", lease.ID).Error
			}
			if err := preserveExpiredDesktopAccountGuardTx(tx, identity, account, lease, now); err != nil {
				return err
			}
			updates, err := expiredDesktopRecordUpdates(rec, lease, now)
			if err != nil {
				return err
			}
			if rec.Status != publish.StatusUnknown {
				result := tx.Model(&publish.Record{}).
					Where("id = ? AND status IN ?", rec.ID,
						[]string{publish.StatusPending, publish.StatusRunning, publish.StatusFailed}).
					Updates(updates)
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != 1 {
					return errors.New("expired desktop record did not enter conservative terminal state")
				}
			}
			return tx.Delete(&DesktopPublishLease{}, "id = ?", lease.ID).Error
		})
	}
}

func preserveExpiredDesktopAccountGuardTx(
	tx *gorm.DB,
	identity struct {
		AccountID    int64
		TenantID     int64
		PlatformCode string
	},
	account platformaccount.Account,
	lease DesktopPublishLease,
	now time.Time,
) error {
	workerID := fmt.Sprintf("%s%d", desktopLeaseExpiryGuardPrefix, lease.RecordID)
	note := fmt.Sprintf("桌面发布记录 %d 执行器失联；账号保持锁定，需运维确认旧客户端已停止", lease.RecordID)
	var active LoginSession
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("target_account_id = ? AND status = ? AND phase IN ?", identity.AccountID,
			LoginStatusWaiting, []string{LoginPhaseManualBrowse, LoginPhaseManualSaving}).
		Order("id ASC").First(&active).Error
	switch {
	case err == nil:
		result := tx.Model(&LoginSession{}).Where("id = ? AND status = ?", active.ID, LoginStatusWaiting).
			Updates(map[string]any{
				"account_id": identity.AccountID, "target_account_id": identity.AccountID,
				"phase": LoginPhaseManualSaving, "manual_confirm": 0, "expires_at": nil,
				"worker_id": workerID, "note": note, "updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("expired desktop account guard was not preserved")
		}
		return nil
	case !errors.Is(err, gorm.ErrRecordNotFound):
		return err
	}
	guardTenantID := identity.TenantID
	if guardTenantID == 0 {
		guardTenantID = lease.TenantID
	}
	platformCode := strings.TrimSpace(identity.PlatformCode)
	if platformCode == "" {
		platformCode = account.PlatformCode
	}
	guard := LoginSession{
		TenantID: guardTenantID, PlatformCode: platformCode,
		AccountID: identity.AccountID, TargetAccountID: identity.AccountID,
		Status: LoginStatusWaiting, Phase: LoginPhaseManualSaving,
		Note: note, WorkerID: workerID,
	}
	return tx.Create(&guard).Error
}

func expiredDesktopRecordUpdates(rec publish.Record, lease DesktopPublishLease, now time.Time) (map[string]any, error) {
	var ex recordExtra
	_ = json.Unmarshal(rec.Extra, &ex)
	code := "desktop_lease_expired"
	message := "桌面发布执行器失联且旧客户端可能仍在运行，结果不可确认；禁止重试、删除或转投"
	step := "桌面发布执行器失联，结果不确定；账号已锁定等待运维核验"
	if lease.CancelRequested {
		code = "desktop_cancel_unacknowledged"
		message = "桌面客户端未确认停止，取消请求不能证明发布已终止；禁止重试、删除或转投"
		step = "取消请求未获客户端确认；结果不确定且账号已锁定"
	}
	if RecordHasFinalSubmitEvidence(rec) {
		code = "submit_result_unknown"
		message = "最终提交后桌面客户端失联，结果不可确认；禁止重试、删除或转投"
		step = "最终提交结果未知；账号已锁定等待只读核验"
	}
	ex.CurrentStep = step
	ex.FailurePhase = "result_verification"
	ex.FailureFingerprint = strings.ToLower(strings.TrimSpace(rec.PlatformCode)) + ":result_verification:" + code + ":desktop_executor"
	ex.RetrySafety = retrySafetyOutcomeUnknown
	extraJSON, err := json.Marshal(ex)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"status": publish.StatusUnknown, "device_id": "", "control_mode": "paused",
		"current_step": step, "error_code": code, "error_message": message,
		"extra": extraJSON, "updated_at": now,
	}, nil
}

func (s *Service) failDesktopBeforeSubmit(ctx context.Context, recordID int64, attemptID, leaseID, code, message string) error {
	failedAt := time.Now()
	circuitPlatform := ""
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rec publish.Record
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND attempt_id = ? AND status = ? AND final_submit_started_at IS NULL", recordID, attemptID, publish.StatusRunning).
			First(&rec).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrDesktopLeaseConflict
			}
			return err
		}
		var ex recordExtra
		_ = json.Unmarshal(rec.Extra, &ex)
		ex.CurrentStep = "任务准备失败"
		ex.FailurePhase, ex.FailureFingerprint, ex.RetrySafety = deriveFailureDiagnostics(
			rec.PlatformCode, ex.CurrentStep, code, false,
		)
		extraJSON, err := json.Marshal(ex)
		if err != nil {
			return err
		}
		result := tx.Model(&publish.Record{}).
			Where("id = ? AND attempt_id = ? AND status = ? AND final_submit_started_at IS NULL", recordID, attemptID, publish.StatusRunning).
			Updates(map[string]any{"status": publish.StatusFailed, "error_code": truncate(code, 60),
				"error_message": truncate(message, 480), "current_step": ex.CurrentStep, "control_mode": "paused",
				"extra": extraJSON, "updated_at": failedAt})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrDesktopLeaseConflict
		}
		if ex.RetrySafety == retrySafetySafeBeforeSubmit && ex.FailureFingerprint != "" {
			circuitPlatform = rec.PlatformCode
			if err := recordPlatformFailureEventTx(tx, rec.PlatformCode, ex.FailureFingerprint, failedAt); err != nil {
				return err
			}
		}
		return tx.Delete(&DesktopPublishLease{}, "id = ?", leaseID).Error
	})
	if circuitPlatform != "" {
		if err != nil {
			s.setPlatformCircuitFailureOverride(circuitPlatform)
		}
	}
	return err
}

type DesktopAsset struct {
	Name        string
	ContentType string
	SHA256      string
	Data        []byte
}

func (s *Service) DesktopPublishAsset(ctx context.Context, tenantID int64, deviceID string, recordID int64, assetID string) (*DesktopAsset, error) {
	var lease DesktopPublishLease
	if err := s.db.WithContext(ctx).Where("record_id = ? AND tenant_id = ? AND device_id = ? AND lease_until > ?",
		recordID, tenantID, deviceID, time.Now()).First(&lease).Error; err != nil {
		return nil, ErrDesktopLeaseConflict
	}
	var rec publish.Record
	if err := s.db.WithContext(ctx).Where("id = ? AND tenant_id = ? AND attempt_id = ? AND status = ?",
		recordID, tenantID, lease.AttemptID, publish.StatusRunning).First(&rec).Error; err != nil {
		return nil, ErrDesktopLeaseConflict
	}
	ref, ok := desktopAssetRef(rec.Extra, lease.AttemptID, assetID)
	if !ok {
		return nil, ErrNotFound
	}
	data, contentType, err := s.readDesktopAsset(ctx, ref)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	return &DesktopAsset{Name: assetID, ContentType: contentType, SHA256: hex.EncodeToString(sum[:]), Data: data}, nil
}

func desktopAssetRef(raw json.RawMessage, attemptID, assetID string) (string, bool) {
	var extra recordExtra
	if json.Unmarshal(raw, &extra) != nil || extra.DesktopAttemptID != attemptID {
		return "", false
	}
	for _, asset := range extra.DesktopAssets {
		if asset.ID == assetID {
			ref := strings.TrimSpace(asset.SourceRef)
			return ref, ref != ""
		}
	}
	return "", false
}

func (s *Service) readDesktopAsset(ctx context.Context, ref string) ([]byte, string, error) {
	if path, ok := browserkit.ResolveLocalPath(ref, s.uploadsDir, s.publicBase); ok {
		file, err := os.Open(path)
		if err != nil {
			return nil, "", err
		}
		defer file.Close()
		return readLimitedAsset(file)
	}
	parsed, err := url.Parse(ref)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, "", errors.New("unsupported asset URL")
	}
	validationURL := *parsed
	validationURL.RawQuery = ""
	validationURL.ForceQuery = false
	if err := safehttp.ValidateURL(validationURL.String(), safehttp.Options{}); err != nil {
		return nil, "", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, "", err
	}
	response, err := safehttp.NewClient(safehttp.Options{Timeout: 30 * time.Second}).Do(request)
	if err != nil {
		return nil, "", err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, "", fmt.Errorf("asset download status %d", response.StatusCode)
	}
	data, contentType, err := readLimitedAsset(response.Body)
	if contentType == "application/octet-stream" {
		contentType = strings.TrimSpace(strings.Split(response.Header.Get("Content-Type"), ";")[0])
	}
	return data, contentType, err
}

func readLimitedAsset(reader io.Reader) ([]byte, string, error) {
	data, err := io.ReadAll(io.LimitReader(reader, desktopAssetMaxBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > desktopAssetMaxBytes {
		return nil, "", errors.New("asset exceeds 12 MiB")
	}
	contentType := http.DetectContentType(data)
	if !strings.HasPrefix(contentType, "image/") {
		return nil, "", errors.New("asset is not an image")
	}
	return data, contentType, nil
}

func validDesktopControlMode(value string) bool {
	switch value {
	case "agent", "human_active", "resume_validating", "paused", "manual_final_waiting", "final_submitting":
		return true
	default:
		return false
	}
}

func desktopUUID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16]), nil
}
