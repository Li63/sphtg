package selfmedia

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

const taojianghuCode = "taojianghu"

var errTaojianghuScheduleUnavailable = errors.New("淘江湖未来 7 天内没有可用发布时间，请减少任务或调整账号每日上限")

func taojianghuScheduleSpec() (interval time.Duration, maxDays int) {
	spec, _ := Get(taojianghuCode)
	interval = time.Duration(spec.MinPublishIntervalSeconds) * time.Second
	if interval <= 0 {
		interval = 330 * time.Second
	}
	maxDays = spec.MaxScheduleDays
	if maxDays <= 0 {
		maxDays = 7
	}
	return interval, maxDays
}

func formatBeijingMinute(t time.Time) string {
	return t.In(beijingZone).Format("2006-01-02 15:04:05")
}

func startOfBeijingDay(t time.Time) time.Time {
	local := t.In(beijingZone)
	y, m, d := local.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, beijingZone)
}

func nextBeijingDay(t time.Time) time.Time {
	return startOfBeijingDay(t).AddDate(0, 0, 1)
}

// createPublishRecord 为普通平台保留原创建路径；淘江湖则在账号行锁内分配权威计划时间。
func (s *Service) createPublishRecord(rec *publish.Record, acc *platformaccount.Account, requested *time.Time) error {
	if rec.PlatformCode != taojianghuCode {
		if isDouyinPlatform(rec.PlatformCode) && acc.DouyinGroupID > 0 {
			return s.db.Transaction(func(tx *gorm.DB) error {
				if err := lockArticleForPublish(tx, *rec); err != nil {
					return err
				}
				duplicate, err := douyinGroupRecordConflict(tx, *rec, false)
				if err != nil {
					return err
				}
				if duplicate {
					return errDouyinGroupDuplicate
				}
				return tx.Create(rec).Error
			})
		}
		return s.db.Create(rec).Error
	}
	now := time.Now()
	interval, maxDays := taojianghuScheduleSpec()
	// 排期窗口按北京时间自然日展示；第 7 天当天均可选择。
	horizon := nextBeijingDay(now.AddDate(0, 0, maxDays)).Add(-time.Millisecond)
	desired := now
	if requested != nil {
		desired = *requested
		if desired.Before(now.Add(-time.Minute)) {
			return errors.New("淘江湖定时时间已过，请重新选择")
		}
		if desired.Before(now) {
			desired = now
		}
		if desired.After(horizon) {
			return fmt.Errorf("淘江湖最多只能安排未来 %d 天内的任务", maxDays)
		}
	}
	desired = desired.Truncate(time.Millisecond)

	return s.db.Transaction(func(tx *gorm.DB) error {
		var locked platformaccount.Account
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "tenant_id", "platform_code", "daily_publish_limit", "last_submit_started_at").
			Where("id = ? AND tenant_id = ? AND platform_code = ?", acc.ID, rec.TenantID, taojianghuCode).
			First(&locked).Error; err != nil {
			return err
		}
		slot, err := s.firstTaojianghuSlot(tx, &locked, desired, now, horizon, interval)
		if err != nil {
			return err
		}
		rec.ScheduledAt = &slot
		var ex recordExtra
		_ = json.Unmarshal(rec.Extra, &ex)
		if slot.After(now.Add(time.Second)) {
			ex.CurrentStep = "等待定时发布，计划 " + formatBeijingMinute(slot) + " 开始"
		}
		rec.Extra, _ = json.Marshal(ex)
		return tx.Create(rec).Error
	})
}

func (s *Service) firstTaojianghuSlot(tx *gorm.DB, acc *platformaccount.Account, desired, now, horizon time.Time, interval time.Duration) (time.Time, error) {
	candidate := desired
	if acc.LastSubmitStartedAt != nil {
		candidate = laterTime(candidate, acc.LastSubmitStartedAt.Add(interval))
	}
	var occupied []time.Time
	if err := tx.Model(&publish.Record{}).
		Where("account_id = ? AND platform_code = ? AND status IN ? AND scheduled_at IS NOT NULL",
			acc.ID, taojianghuCode, []string{publish.StatusPending, publish.StatusRunning}).
		Where("scheduled_at >= ? AND scheduled_at <= ?", now.Add(-interval), horizon.Add(interval)).
		Order("scheduled_at ASC").Pluck("scheduled_at", &occupied).Error; err != nil {
		return time.Time{}, err
	}

	for !candidate.After(horizon) {
		if acc.DailyPublishLimit > 0 {
			dayStart := startOfBeijingDay(candidate)
			dayEnd := dayStart.AddDate(0, 0, 1)
			n, err := countTaojianghuDay(tx, acc.ID, dayStart, dayEnd)
			if err != nil {
				return time.Time{}, err
			}
			if n >= int64(acc.DailyPublishLimit) {
				candidate = nextBeijingDay(candidate)
				if acc.LastSubmitStartedAt != nil {
					candidate = laterTime(candidate, acc.LastSubmitStartedAt.Add(interval))
				}
				continue
			}
		}

		conflicted := false
		for _, slot := range occupied {
			// 间隔恰好等于 interval 可用；只处理 [candidate-interval, candidate+interval) 内冲突。
			if !slot.After(candidate.Add(-interval)) {
				continue
			}
			if !slot.Before(candidate.Add(interval)) {
				break
			}
			candidate = slot.Add(interval)
			conflicted = true
			break
		}
		if conflicted {
			continue
		}
		return candidate.Truncate(time.Millisecond), nil
	}
	return time.Time{}, errTaojianghuScheduleUnavailable
}

func countTaojianghuDay(tx *gorm.DB, accountID int64, start, end time.Time) (int64, error) {
	var n int64
	// 新任务以计划执行日占位；迁移前没有 scheduled_at 的历史记录回落到实际发布时间/创建时间。
	effectiveAt := `COALESCE(scheduled_at, published_at, created_at)`
	err := tx.Model(&publish.Record{}).
		Where("account_id = ? AND platform_code = ?", accountID, taojianghuCode).
		Where(`(status IN ? OR COALESCE(JSON_UNQUOTE(JSON_EXTRACT(extra, '$.submit_state')), '') = ?)`,
			activeDedupStatuses, submitStateFinalStarted).
		Where(effectiveAt+" >= ? AND "+effectiveAt+" < ?", start, end).
		Count(&n).Error
	return n, err
}

func laterTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// claimTaojianghuRecord 在账号锁内重新核验到点、同账号单飞和最近真实提交冷却。
func (s *Service) claimTaojianghuRecord(rec publish.Record) bool {
	return s.claimTaojianghuRecordWithGrant(rec, false)
}

func (s *Service) claimTaojianghuRecordWithGrant(rec publish.Record, onlineGlobalGrant bool) bool {
	return s.claimTaojianghuRecordWithGrantAndAttempt(&rec, onlineGlobalGrant, "")
}

func (s *Service) claimTaojianghuRecordWithGrantAndAttempt(rec *publish.Record, onlineGlobalGrant bool, preparedAttemptID string) bool {
	if !s.admitPendingOnline(*rec, nil) {
		return false
	}
	now := time.Now()
	interval, _ := taojianghuScheduleSpec()
	executorRevision := s.onlineExecutorRevision()
	claimed := false
	var attemptID string
	_ = s.db.Transaction(func(tx *gorm.DB) error {
		if onlineGlobalGrant {
			openAll, err := onlineRolloutOpenAllTx(tx)
			if err != nil || !openAll {
				return err
			}
		}
		var acc platformaccount.Account
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "tenant_id", "platform_code", "status", "last_submit_started_at").
			Where("id = ? AND platform_code = ? AND (tenant_id = ? OR (tenant_id = 0 AND is_public_pool = 1))",
				rec.AccountID, taojianghuCode, rec.TenantID).
			First(&acc).Error; err != nil {
			return err
		}
		if acc.Status == platformaccount.StatusExpired || acc.Status == platformaccount.StatusBanned {
			step := "账号登录已失效，重新登录前停止发布"
			if acc.Status == platformaccount.StatusBanned {
				step = "账号已封禁，停止发布"
			}
			return tx.Model(&publish.Record{}).Where("id = ? AND status = ?", rec.ID, publish.StatusPending).
				Updates(map[string]any{"current_step": step, "updated_at": now}).Error
		}
		var current publish.Record
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "tenant_id", "article_id", "account_id", "platform_code", "status", "scheduled_at", "extra", "error_code", "final_submit_started_at", "platform_post_id", "published_url", "published_at").
			Where("id = ? AND status = ? AND execution_channel = ? AND final_submit_started_at IS NULL",
				rec.ID, publish.StatusPending, publish.ExecutionOnline).
			First(&current).Error; err != nil {
			return err
		}
		if RecordHasFinalSubmitEvidence(current) {
			return nil
		}
		if current.ScheduledAt != nil && current.ScheduledAt.After(now) {
			return nil
		}
		var running int64
		if err := tx.Model(&publish.Record{}).
			Where("account_id = ? AND platform_code = ? AND status = ? AND id <> ?",
				rec.AccountID, taojianghuCode, publish.StatusRunning, rec.ID).
			Count(&running).Error; err != nil {
			return err
		}
		if running > 0 {
			return updatePendingStep(tx, &current, "等待同一淘江湖账号的上一条任务完成")
		}
		conflict, err := s.lockArticleAndCheckClaim(tx, current)
		if err != nil {
			return err
		}
		if conflict {
			return nil
		}
		if acc.LastSubmitStartedAt != nil {
			eligibleAt := acc.LastSubmitStartedAt.Add(interval)
			if eligibleAt.After(now) {
				return updatePendingSchedule(tx, &current, eligibleAt,
					"等待淘江湖账号发布间隔，计划 "+formatBeijingMinute(eligibleAt)+" 开始")
			}
		}
		attemptID = preparedAttemptID
		if attemptID == "" {
			attemptID, err = desktopUUID()
			if err != nil {
				return err
			}
		}
		res := tx.Model(&publish.Record{}).
			Where("id = ? AND status = ? AND execution_channel = ? AND final_submit_started_at IS NULL",
				rec.ID, publish.StatusPending, publish.ExecutionOnline).
			Where(`NOT EXISTS (
				SELECT 1 FROM selfmedia_login_sessions AS manual_session
				WHERE manual_session.target_account_id = publish_records.account_id
				  AND manual_session.status = ?
				  AND manual_session.phase IN ?
				)`, LoginStatusWaiting, []string{LoginPhaseManualBrowse, LoginPhaseManualSaving}).
			Where(`NOT EXISTS (
					SELECT 1 FROM desktop_login_sessions AS desktop_session
					WHERE desktop_session.target_account_id = publish_records.account_id
					  AND desktop_session.mode IN ?
					  AND desktop_session.status IN ?
				)`, []string{"relogin", "open"}, []string{"waiting_credentials", "uploaded", "validating", "confirmation_required"}).
			Updates(map[string]any{"status": publish.StatusRunning, "attempt_id": attemptID,
				"executor_revision": executorRevision, "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		claimed = res.RowsAffected == 1
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if claimed {
		rec.AttemptID = attemptID
	}
	return claimed
}

func updatePendingSchedule(tx *gorm.DB, rec *publish.Record, at time.Time, step string) error {
	return updatePendingRecord(tx, rec, step, map[string]any{"scheduled_at": at})
}

func updatePendingStep(tx *gorm.DB, rec *publish.Record, step string) error {
	return updatePendingRecord(tx, rec, step, nil)
}

func updatePendingRecord(tx *gorm.DB, rec *publish.Record, step string, updates map[string]any) error {
	var ex recordExtra
	_ = json.Unmarshal(rec.Extra, &ex)
	ex.CurrentStep = step
	extra, _ := json.Marshal(ex)
	if updates == nil {
		updates = make(map[string]any, 2)
	}
	updates["extra"] = extra
	updates["updated_at"] = time.Now()
	return tx.Model(&publish.Record{}).
		Where("id = ? AND status = ?", rec.ID, publish.StatusPending).
		Updates(updates).Error
}

// persistTaojianghuFinalCheckpoint 将不可逆闩锁和账号冷却锚点原子落库。
func (s *Service) persistTaojianghuFinalCheckpoint(rec *publish.Record, extra recordExtra) error {
	return s.persistTaojianghuFinalCheckpointWithProxy(rec, extra, 0)
}

func (s *Service) persistTaojianghuFinalCheckpointWithProxy(rec *publish.Record, extra recordExtra, lockedProxyID int64) error {
	now := time.Now()
	interval, _ := taojianghuScheduleSpec()
	payload, err := json.Marshal(extra)
	if err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		// Read identity without a row lock, then revalidate and lock the rollout,
		// probe, credential and article inputs before acquiring the publish row.
		// This uses the same global lock order as the normal checkpoint path.
		var candidate publish.Record
		if err := checkpointIdentityQuery(tx, rec.ID, rec.AttemptID).First(&candidate).Error; err != nil {
			return errors.New("发布记录已不在 running 状态")
		}
		if err := s.verifyFinalSubmitProxyTx(tx, candidate.TenantID, lockedProxyID, now); err != nil {
			return err
		}
		if err := s.revalidateFinalSubmitAuthorizationTx(tx, candidate, extra.CheckpointSnapshotDigest, extra.OnlineGlobalGrant, now); err != nil {
			return err
		}
		var acc platformaccount.Account
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "tenant_id", "is_public_pool", "last_submit_started_at").
			Where("id = ? AND platform_code = ? AND (tenant_id = ? OR (tenant_id = 0 AND is_public_pool = 1))",
				candidate.AccountID, taojianghuCode, candidate.TenantID).
			First(&acc).Error; err != nil {
			return err
		}
		var current publish.Record
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "tenant_id", "article_id", "account_id", "platform_code", "declare_ai_generated", "status", "extra").
			Where("id = ? AND attempt_id = ? AND tenant_id = ? AND article_id = ? AND account_id = ? AND platform_code = ? AND declare_ai_generated = ? AND status = ? AND final_submit_started_at IS NULL",
				candidate.ID, rec.AttemptID, candidate.TenantID, candidate.ArticleID, candidate.AccountID, candidate.PlatformCode,
				candidate.DeclareAIGenerated, publish.StatusRunning).
			First(&current).Error; err != nil {
			return errors.New("发布记录已不在 running 状态")
		}
		var existing recordExtra
		_ = json.Unmarshal(current.Extra, &existing)
		if existing.SubmitState == submitStateFinalStarted {
			return nil // HTTP 响应丢失后的同记录重放必须幂等，不能再次推进冷却时间。
		}
		if err := s.lockArticleAndRejectCompetingSubmit(tx, current); err != nil {
			return err
		}
		if acc.LastSubmitStartedAt != nil && acc.LastSubmitStartedAt.Add(interval).After(now) {
			return fmt.Errorf("淘江湖发布间隔尚未结束，最早可在 %s 提交", formatBeijingMinute(acc.LastSubmitStartedAt.Add(interval)))
		}
		if err := s.requireNoActivePlatformCircuitTx(tx, current.PlatformCode, now); err != nil {
			return err
		}
		res := tx.Model(&publish.Record{}).
			Where("id = ? AND attempt_id = ? AND status = ? AND final_submit_started_at IS NULL", candidate.ID, rec.AttemptID, publish.StatusRunning).
			Updates(map[string]any{"extra": payload, "final_submit_started_at": now, "control_mode": "agent", "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errors.New("发布记录已不在 running 状态")
		}
		return tx.Model(&platformaccount.Account{}).
			Where("id = ? AND tenant_id = ? AND is_public_pool = ? AND platform_code = ?",
				candidate.AccountID, acc.TenantID, acc.IsPublicPool, taojianghuCode).
			Updates(map[string]any{"last_submit_started_at": now, "updated_at": now}).Error
	})
}
