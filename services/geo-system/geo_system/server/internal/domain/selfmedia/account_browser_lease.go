package selfmedia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

const (
	accountBrowserLeaseTTL       = workerHardTimeout + 2*time.Minute
	accountBrowserLeaseHeartbeat = time.Minute
	hardTimeoutLeasePrefix       = "account-operation:hard-timeout:"
)

// OrphanAccountGuard is a deliberately small, administrator-only view of a
// durable account guard. Worker IDs and browser details never leave the server.
type OrphanAccountGuard struct {
	ID            int64     `json:"id"`
	TenantID      int64     `json:"tenant_id"`
	AccountID     int64     `json:"account_id"`
	PlatformCode  string    `json:"platform_code"`
	RecordID      int64     `json:"record_id,omitempty"`
	RecordStatus  string    `json:"record_status,omitempty"`
	SubmitStarted bool      `json:"submit_started"`
	Reason        string    `json:"reason"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func orphanAccountGuardInfo(sess LoginSession, now time.Time) *OrphanAccountGuard {
	if sess.Status != LoginStatusWaiting || sess.Phase != LoginPhaseManualSaving ||
		!strings.HasPrefix(sess.WorkerID, "account-operation:") ||
		(sess.ExpiresAt != nil && sess.ExpiresAt.After(now)) {
		return nil
	}
	info := &OrphanAccountGuard{
		ID: sess.ID, TenantID: sess.TenantID, AccountID: sess.TargetAccountID,
		PlatformCode: sess.PlatformCode, UpdatedAt: sess.UpdatedAt, Reason: "executor_exit_unconfirmed",
	}
	for _, item := range []struct{ prefix, reason string }{
		{"account-operation:transport-ambiguous:", "transport_ambiguous"},
		{hardTimeoutLeasePrefix, "worker_hard_timeout"},
		{"account-operation:desktop-expired:", "desktop_lease_expired"},
		{"account-operation:manual-orphan:", "manual_window_orphaned"},
	} {
		if strings.HasPrefix(sess.WorkerID, item.prefix) {
			info.Reason = item.reason
			if id, err := strconv.ParseInt(strings.TrimPrefix(sess.WorkerID, item.prefix), 10, 64); err == nil && id > 0 {
				info.RecordID = id
			}
			break
		}
	}
	return info
}

// ActiveAccountRecoveryGuard identifies an account slot which cannot clear on
// its own. A live browser lease is intentionally excluded.
func (s *Service) ActiveAccountRecoveryGuard(tenantID, accountID int64) *OrphanAccountGuard {
	sess := s.ActiveManualBrowserSession(tenantID, accountID)
	if sess == nil {
		return nil
	}
	return orphanAccountGuardInfo(*sess, time.Now())
}

// ListOrphanAccountGuards supports the super-admin recovery screen. It is
// read-only and excludes active leases with a future heartbeat deadline.
func (s *Service) ListOrphanAccountGuards() ([]OrphanAccountGuard, error) {
	var sessions []LoginSession
	now := time.Now()
	err := s.db.Select("id, tenant_id, target_account_id, platform_code, status, phase, worker_id, expires_at, updated_at").
		Where("status = ? AND phase = ? AND worker_id LIKE ? AND (expires_at IS NULL OR expires_at <= ?)",
			LoginStatusWaiting, LoginPhaseManualSaving, "account-operation:%", now).
		Order("updated_at DESC, id DESC").Limit(100).Find(&sessions).Error
	if err != nil {
		return nil, err
	}
	result := make([]OrphanAccountGuard, 0, len(sessions))
	for _, sess := range sessions {
		if info := orphanAccountGuardInfo(sess, now); info != nil {
			result = append(result, *info)
		}
	}
	ids := make([]int64, 0, len(result))
	for _, guard := range result {
		if guard.RecordID > 0 {
			ids = append(ids, guard.RecordID)
		}
	}
	if len(ids) == 0 {
		return result, nil
	}
	var records []publish.Record
	if err := s.db.Select("id, tenant_id, account_id, platform_code, status, final_submit_started_at").
		Where("id IN ?", ids).Find(&records).Error; err != nil {
		return nil, err
	}
	byID := make(map[int64]publish.Record, len(records))
	for _, record := range records {
		byID[record.ID] = record
	}
	for i := range result {
		record, ok := byID[result[i].RecordID]
		if ok && record.TenantID == result[i].TenantID && record.AccountID == result[i].AccountID &&
			record.PlatformCode == result[i].PlatformCode {
			result[i].RecordStatus = record.Status
			result[i].SubmitStarted = record.FinalSubmitStartedAt != nil
		}
	}
	return result, nil
}

// ClearOrphanAccountGuard is the only supported escape hatch for a durable
// account-operation guard. It never deletes history and requires an exact
// tenant/account/session CAS plus an explicit operator assertion that the old
// browser process is gone. A live lease whose heartbeat deadline is still in
// the future is rejected; an expired internal lease is clearable only with the
// same explicit assertion. This is the recovery path after an owner process
// dies before it can convert expires_at to the permanent nil guard.
func (s *Service) ClearOrphanAccountGuard(
	tenantID, accountID, sessionID, operatorID int64,
	oldBrowserProcessStopped bool,
) (*LoginSession, error) {
	if !oldBrowserProcessStopped {
		return nil, ErrOrphanGuardConfirmationRequired
	}
	if tenantID <= 0 || accountID <= 0 || sessionID <= 0 || operatorID <= 0 {
		return nil, ErrOrphanGuardNotClearable
	}
	var cleared LoginSession
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var account platformaccount.Account
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id, tenant_id, platform_code, is_public_pool").
			Where("id = ? AND (tenant_id = ? OR (tenant_id = 0 AND is_public_pool = 1))", accountID, tenantID).
			First(&account).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ? AND target_account_id = ? AND platform_code = ?",
				sessionID, tenantID, accountID, account.PlatformCode).
			First(&cleared).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		now := time.Now()
		if cleared.Status != LoginStatusWaiting ||
			cleared.Phase != LoginPhaseManualSaving ||
			(cleared.ExpiresAt != nil && cleared.ExpiresAt.After(now)) ||
			!strings.HasPrefix(cleared.WorkerID, "account-operation:") {
			return ErrOrphanGuardNotClearable
		}
		note := fmt.Sprintf("超管 %d 已确认旧浏览器进程停止，人工解除账号保护（%s）",
			operatorID, now.UTC().Format(time.RFC3339))
		result := tx.Model(&LoginSession{}).
			Where("id = ? AND status = ? AND phase = ? AND worker_id = ? AND (expires_at IS NULL OR expires_at <= ?)",
				cleared.ID, LoginStatusWaiting, LoginPhaseManualSaving, cleared.WorkerID, now).
			Updates(map[string]any{
				"status": LoginStatusCancelled, "note": truncate(note, 500), "updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrOrphanGuardNotClearable
		}
		cleared.Status = LoginStatusCancelled
		cleared.Note = truncate(note, 500)
		cleared.UpdatedAt = now
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &cleared, nil
}

// markWorkerHardTimeout durably closes the uncertainty window created when
// runWorker's outer watchdog fires while the inner goroutine is still alive.
// The browser may still have an in-flight third-party operation, so neither a
// pre-submit classification nor cancellation is evidence that the account is
// safe to reuse.
//
// The online record is marked failed (unless it already reached success), and the
// real account receives a non-expiring manual-browser slot. The slot is
// deliberately not owned by the abandoned goroutine: its eventual return must
// not release it. An operator may clear it only after confirming the old
// browser/process is gone.
func (s *Service) markWorkerHardTimeout(rec publish.Record, now time.Time) error {
	if rec.AccountID <= 0 {
		return errors.New("hard-timeout record has no account_id")
	}
	workerID := fmt.Sprintf("%s%d", hardTimeoutLeasePrefix, rec.ID)
	note := fmt.Sprintf("发布记录 %d worker 硬超时；账号保持锁定，需运维确认旧浏览器已停止", rec.ID)
	return s.db.Transaction(func(tx *gorm.DB) error {
		// Use the same account-row serialization order as every other account
		// claimant. This closes the gap between changing the record terminal
		// state and installing the durable browser slot.
		var account platformaccount.Account
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id, tenant_id, platform_code").Where("id = ?", rec.AccountID).
			First(&account).Error; err != nil {
			return fmt.Errorf("lock hard-timeout account: %w", err)
		}

		// Inspect the authoritative record before installing a permanent lease.
		// A late worker may have committed success just before this transaction
		// acquired the account lock; in that case there is no uncertainty left and
		// an orphaned non-expiring lease would unnecessarily disable the account.
		var current publish.Record
		recordMissing := false
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id, status, platform_code, execution_channel, extra, attempt_id").First(&current, rec.ID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				recordMissing = true
			} else {
				return fmt.Errorf("lock hard-timeout record: %w", err)
			}
		}
		if !recordMissing && current.AttemptID == rec.AttemptID && current.Status == publish.StatusSuccess {
			return nil
		}

		// A normal manual/session lease cannot legitimately begin while this
		// record is running. If one nevertheless won a race, convert that slot
		// into the permanent hard-timeout guard instead of allowing it to expire
		// or be released later by its former owner.
		var active LoginSession
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("target_account_id = ? AND status = ? AND phase IN ?", rec.AccountID,
				LoginStatusWaiting, []string{LoginPhaseManualBrowse, LoginPhaseManualSaving}).
			Order("id ASC").First(&active).Error
		switch {
		case err == nil:
			if err := tx.Model(&LoginSession{}).Where("id = ? AND status = ?", active.ID, LoginStatusWaiting).
				Updates(map[string]any{
					"phase": LoginPhaseManualSaving, "manual_confirm": 0,
					"expires_at": nil, "worker_id": workerID, "note": note, "updated_at": now,
				}).Error; err != nil {
				return fmt.Errorf("preserve hard-timeout account slot: %w", err)
			}
		case errors.Is(err, gorm.ErrRecordNotFound):
			lease := LoginSession{
				TenantID: rec.TenantID, PlatformCode: account.PlatformCode,
				AccountID: rec.AccountID, TargetAccountID: rec.AccountID,
				Status: LoginStatusWaiting, Phase: LoginPhaseManualSaving,
				Note: note, WorkerID: workerID,
			}
			if err := tx.Create(&lease).Error; err != nil {
				return fmt.Errorf("create hard-timeout account slot: %w", err)
			}
		default:
			return fmt.Errorf("query hard-timeout account slot: %w", err)
		}

		if recordMissing {
			// The browser slot is still required: a user-side cancellation may
			// have deleted the row without proving the abandoned goroutine died.
			return nil
		}
		if current.AttemptID != rec.AttemptID &&
			!(current.Status == publish.StatusPending && current.AttemptID == "") {
			// Preserve the old browser's account guard without overwriting a
			// newer claim on the same record.
			return nil
		}
		if current.Status == publish.StatusUnknown {
			return nil
		}
		var ex recordExtra
		_ = json.Unmarshal(current.Extra, &ex)
		ex.CurrentStep = "发布 worker 硬超时，结果不确定；账号已锁定等待运维核验"
		ex.FailurePhase = "result_verification"
		ex.FailureFingerprint = strings.ToLower(strings.TrimSpace(current.PlatformCode)) + ":result_verification:worker_hard_timeout:browser_session"
		ex.RetrySafety = retrySafetyOutcomeUnknown
		status := publish.StatusUnknown
		if current.ExecutionChannel == publish.ExecutionOnline {
			status = publish.StatusFailed
			ex.CurrentStep = "发布执行器硬超时，发布失败；账号已锁定"
			ex.Verification = nil
		}
		extraJSON, err := json.Marshal(ex)
		if err != nil {
			return fmt.Errorf("marshal hard-timeout diagnostics: %w", err)
		}
		result := tx.Model(&publish.Record{}).
			Where("id = ? AND attempt_id = ? AND status IN ?", current.ID, current.AttemptID,
				[]string{publish.StatusPending, publish.StatusRunning, publish.StatusFailed}).
			Updates(map[string]any{
				"status": status, "control_mode": "agent", "error_code": "worker_hard_timeout",
				"error_message": "发布执行器硬超时且旧 worker 可能仍在运行，结果不可确认；禁止重试、删除或转投",
				"current_step":  ex.CurrentStep, "extra": extraJSON, "updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("hard-timeout record did not enter conservative terminal state")
		}
		return nil
	})
}

// markTransportAmbiguous atomically turns a lost remote-publisher response
// into a protected failure and a non-expiring account guard. A missing callback
// checkpoint is not evidence that the Python browser did not click submit: the
// HTTP request had already crossed the local transport boundary.
func (s *Service) markTransportAmbiguous(rec publish.Record, now time.Time) error {
	if rec.AccountID <= 0 {
		return errors.New("ambiguous-transport record has no account_id")
	}
	workerID := fmt.Sprintf("account-operation:transport-ambiguous:%d", rec.ID)
	note := fmt.Sprintf("发布记录 %d 的远端浏览器响应中断；账号保持锁定，需运维确认旧浏览器已停止", rec.ID)
	return s.db.Transaction(func(tx *gorm.DB) error {
		// Keep the global lock order identical to claim and hard-timeout paths:
		// account first, then record/session rows.
		var account platformaccount.Account
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id, tenant_id, platform_code").Where("id = ?", rec.AccountID).
			First(&account).Error; err != nil {
			return fmt.Errorf("lock ambiguous-transport account: %w", err)
		}

		var current publish.Record
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id, status, platform_code, execution_channel, extra, attempt_id").First(&current, rec.ID).Error; err != nil {
			return fmt.Errorf("lock ambiguous-transport record: %w", err)
		}
		if current.AttemptID == rec.AttemptID && current.Status == publish.StatusSuccess {
			return nil
		}

		var active LoginSession
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("target_account_id = ? AND status = ? AND phase IN ?", rec.AccountID,
				LoginStatusWaiting, []string{LoginPhaseManualBrowse, LoginPhaseManualSaving}).
			Order("id ASC").First(&active).Error
		switch {
		case err == nil:
			if err := tx.Model(&LoginSession{}).
				Where("id = ? AND status = ?", active.ID, LoginStatusWaiting).
				Updates(map[string]any{
					"phase": LoginPhaseManualSaving, "manual_confirm": 0,
					"expires_at": nil, "worker_id": workerID, "note": note, "updated_at": now,
				}).Error; err != nil {
				return fmt.Errorf("preserve ambiguous-transport account slot: %w", err)
			}
		case errors.Is(err, gorm.ErrRecordNotFound):
			lease := LoginSession{
				TenantID: rec.TenantID, PlatformCode: account.PlatformCode,
				AccountID: rec.AccountID, TargetAccountID: rec.AccountID,
				Status: LoginStatusWaiting, Phase: LoginPhaseManualSaving,
				Note: note, WorkerID: workerID,
			}
			if err := tx.Create(&lease).Error; err != nil {
				return fmt.Errorf("create ambiguous-transport account slot: %w", err)
			}
		default:
			return fmt.Errorf("query ambiguous-transport account slot: %w", err)
		}

		if current.AttemptID != rec.AttemptID {
			return nil
		}
		if current.Status == publish.StatusUnknown {
			return nil
		}
		if current.Status != publish.StatusRunning {
			return errors.New("ambiguous-transport record is not running")
		}
		var ex recordExtra
		_ = json.Unmarshal(current.Extra, &ex)
		ex.CurrentStep = "远端发布响应中断，结果不确定；账号已锁定等待只读核验"
		ex.FailurePhase = "result_verification"
		ex.FailureFingerprint = strings.ToLower(strings.TrimSpace(current.PlatformCode)) +
			":result_verification:submit_result_unknown:submit_control"
		ex.RetrySafety = retrySafetyOutcomeUnknown
		status, code := publish.StatusUnknown, "submit_result_unknown"
		if current.ExecutionChannel == publish.ExecutionOnline {
			status, code = publish.StatusFailed, "submit_not_completed"
			ex.CurrentStep = "远端发布响应中断，发布失败；账号已锁定"
			ex.Verification = nil
		}
		extraJSON, err := json.Marshal(ex)
		if err != nil {
			return fmt.Errorf("marshal ambiguous-transport diagnostics: %w", err)
		}
		result := tx.Model(&publish.Record{}).
			Where("id = ? AND attempt_id = ? AND status = ?", current.ID, rec.AttemptID, publish.StatusRunning).
			Updates(map[string]any{
				"status": status, "control_mode": "agent", "error_code": code,
				"error_message": "远端浏览器响应中断且结果无法确认；禁止重试、删除或转投",
				"current_step":  ex.CurrentStep, "extra": extraJSON, "updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("ambiguous-transport record did not enter protected terminal state")
		}
		return nil
	})
}

// acquireAccountBrowserLease reuses the existing durable manual-browser slot:
// no schema change is needed and the generated unique key on active manual
// sessions remains the database backstop. Holding the account row lock makes
// acquisition atomic with online/desktop/acceptance claims across processes.
// The internal lease uses manual_saving so portal close/save actions cannot
// terminate it while a health check or dry-run still owns the browser session.
// Internal leases are never auto-expired: a missed heartbeat cannot prove that
// an external browser stopped. If the owner crashes, the account remains
// fail-closed until an operator confirms the old process is gone and clears the
// orphaned row.
func (s *Service) acquireAccountBrowserLease(
	ctx context.Context,
	tenantID, accountID int64,
	note string,
) (context.Context, func(), error) {
	leaseCtx, finish, err := s.acquireAccountBrowserLeaseControlled(ctx, tenantID, accountID, note)
	if err != nil {
		return nil, nil, err
	}
	return leaseCtx, func() { finish(false) }, nil
}

// acquireAccountBrowserLeaseControlled lets callers preserve the durable slot
// when the remote browser request may still be running after transport loss.
// preserve=true never releases the account; an operator must first prove the
// old executor has stopped and then clear the guard explicitly.
func (s *Service) acquireAccountBrowserLeaseControlled(
	ctx context.Context,
	tenantID, accountID int64,
	note string,
) (context.Context, func(preserve bool), error) {
	if tenantID < 0 || accountID <= 0 {
		return nil, nil, errors.New("tenant_id must be nonnegative and account_id required")
	}
	now := time.Now()
	expiresAt := now.Add(accountBrowserLeaseTTL)
	lease := LoginSession{
		TenantID: tenantID, AccountID: accountID, TargetAccountID: accountID,
		Status: LoginStatusWaiting, Phase: LoginPhaseManualSaving,
		Note: "系统账号操作中：" + note, ExpiresAt: &expiresAt,
		WorkerID: "account-operation:" + newWorkerID(),
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var account platformaccount.Account
		if err := tx.Select("id, tenant_id, platform_code, douyin_group_id").
			Where("id = ? AND (tenant_id = ? OR (tenant_id = 0 AND is_public_pool = 1))", accountID, tenantID).
			First(&account).Error; err != nil {
			return err
		}
		busyIDs := []int64{accountID}
		if account.TenantID == tenantID && isDouyinPlatform(account.PlatformCode) {
			ids, _, err := douyinAccountIDs(tx, tenantID, accountID)
			if err != nil {
				return err
			}
			busyIDs = ids
			// Every paired format takes the same first row before its own row.
			// This serializes simultaneous image/text and article operations.
			if err := lockDouyinGroupAnchor(tx, tenantID, accountID); err != nil {
				return err
			}
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id").Where("id = ?", accountID).First(&account).Error; err != nil {
			return err
		}
		lease.PlatformCode = account.PlatformCode
		if err := expireStaleAccountBrowserLeasesTx(tx, accountID, now); err != nil {
			return err
		}
		for _, busyID := range busyIDs {
			busy, err := accountBrowserBusyTx(tx, busyID)
			if err != nil {
				return err
			}
			if busy {
				return ErrAccountPublishing
			}
		}
		return tx.Create(&lease).Error
	})
	if err != nil {
		if isUniqueConstraintError(err) {
			return nil, nil, ErrAccountPublishing
		}
		return nil, nil, err
	}
	leaseCtx, cancelLease := context.WithCancel(ctx)
	var ownershipLost atomic.Bool
	stopHeartbeat := make(chan struct{})
	heartbeatDone := make(chan struct{})
	go s.renewAccountBrowserLease(lease.ID, lease.WorkerID, stopHeartbeat, heartbeatDone, cancelLease, &ownershipLost)
	var once sync.Once
	return leaseCtx, func(preserve bool) {
		once.Do(func() {
			cancelLease()
			close(stopHeartbeat)
			<-heartbeatDone
			if preserve || ownershipLost.Load() {
				// A lost heartbeat means exclusivity can no longer be proven. Keep
				// the durable row waiting/fail-closed; an operator must confirm the
				// old browser is gone before clearing it. Never turn this row into
				// cancelled merely because the owner returned after cancellation.
				note := "系统账号操作租约心跳失效，保持锁定等待运维确认"
				if preserve {
					note = "远端浏览器响应中断，旧操作可能仍在运行；保持锁定等待运维确认"
				}
				result := s.db.Model(&LoginSession{}).
					Where("id = ? AND worker_id = ? AND status = ?", lease.ID, lease.WorkerID, LoginStatusWaiting).
					Updates(map[string]any{
						"expires_at": nil, "note": note, "updated_at": time.Now(),
					})
				if result.Error != nil && s.log != nil {
					s.log.Warn("preserve lost selfmedia account browser lease failed")
				}
				return
			}
			result := s.db.Model(&LoginSession{}).
				Where("id = ? AND worker_id = ? AND status = ?", lease.ID, lease.WorkerID, LoginStatusWaiting).
				Updates(map[string]any{
					"status": LoginStatusCancelled, "note": "系统账号操作已结束", "updated_at": time.Now(),
				})
			if result.Error != nil && s.log != nil {
				s.log.Warn("release selfmedia account browser lease failed")
			}
		})
	}, nil
}

// renewAccountBrowserLease keeps a live-but-stuck browser operation exclusive.
// A request cancellation alone is not proof that a third-party browser call
// stopped, so renewal ends only when the owning call returns and invokes its
// release closure, or when the process dies. Internal leases deliberately do
// not expire automatically after a process crash: timeout alone cannot prove
// the external browser stopped, so an operator must clear an orphaned lease.
func (s *Service) renewAccountBrowserLease(
	id int64,
	workerID string,
	stop <-chan struct{},
	done chan<- struct{},
	cancelOwner context.CancelFunc,
	ownershipLost *atomic.Bool,
) {
	defer close(done)
	ticker := time.NewTicker(accountBrowserLeaseHeartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case now := <-ticker.C:
			result := s.db.Model(&LoginSession{}).
				Where("id = ? AND worker_id = ? AND status = ?", id, workerID, LoginStatusWaiting).
				Updates(map[string]any{"expires_at": now.Add(accountBrowserLeaseTTL), "updated_at": now})
			if result.Error != nil {
				if s.log != nil {
					s.log.Warn("renew selfmedia account browser lease failed")
				}
				// 失去续租能力后已无法证明本进程仍独占该账号，必须立即中止
				// 拥有者的浏览器调用，不能在互斥状态不明时继续写入或提交。
				ownershipLost.Store(true)
				cancelOwner()
				return
			}
			if result.RowsAffected != 1 {
				ownershipLost.Store(true)
				cancelOwner()
				return
			}
		}
	}
}

func expireStaleAccountBrowserLeasesTx(_ *gorm.DB, _ int64, _ time.Time) error {
	// Expiry is only a request to stop a manual browser worker; it is not proof
	// that the page/context has actually stopped. Claim/acquire transactions must
	// therefore never terminalize a waiting row themselves. The periodic/manual
	// reconciliation path owns cancellation and waits for manualDone before it
	// changes the row to expired/success. If that drain cannot be confirmed, the
	// waiting row deliberately remains the durable account guard.
	//
	// Keep the parameters for the shared call-site contract: callers still invoke
	// this hook before their busy check, but cleanup is coordinated outside their
	// account-row transaction by reconcileStaleManualBrowserSessions.
	return nil
}

func accountBrowserBusyTx(tx *gorm.DB, accountID int64) (bool, error) {
	var running int64
	if err := tx.Model(&publish.Record{}).
		Where("account_id = ? AND status = ?", accountID, publish.StatusRunning).
		Count(&running).Error; err != nil {
		return false, fmt.Errorf("query running publish: %w", err)
	}
	if running > 0 {
		return true, nil
	}
	var manual int64
	if err := tx.Model(&LoginSession{}).
		Where("target_account_id = ? AND status = ? AND phase IN ?", accountID, LoginStatusWaiting,
			[]string{LoginPhaseManualBrowse, LoginPhaseManualSaving}).
		Count(&manual).Error; err != nil {
		return false, fmt.Errorf("query manual browser: %w", err)
	}
	if manual > 0 {
		return true, nil
	}
	desktop, err := desktopAccountBrowserBusyTx(tx, accountID)
	if err != nil {
		return false, err
	}
	return desktop, nil
}

func desktopAccountBrowserBusyTx(tx *gorm.DB, accountID int64) (bool, error) {
	var desktop int64
	if err := tx.Table("desktop_login_sessions").
		Where("target_account_id = ? AND mode IN ? AND status IN ?", accountID,
			[]string{"relogin", "open"}, []string{"waiting_credentials", "uploaded", "validating", "confirmation_required"}).
		Count(&desktop).Error; err != nil {
		return false, fmt.Errorf("query desktop browser: %w", err)
	}
	return desktop > 0, nil
}
