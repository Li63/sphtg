package template

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"time"
)

const (
	RunDeferred         = "deferred"
	RunClaimed          = "claimed"
	RunWorking          = "working"
	RunEnqueued         = "enqueued"
	RunFailed           = "failed"
	RunSkipped          = "skipped"
	RunSuperseded       = "superseded"
	maxCronCatchupSlots = 10000
	maxRunAttempts      = 3
	runLeaseDuration    = 6 * time.Minute
	// A run can spend up to four minutes preparing questions. Stop admitting new
	// preparations at 05:45 so task enqueue remains inside the night window.
	latestNightAdmissionMinute = 5*60 + 45
	automaticStartGap          = 10 * time.Minute
	// Give an old worker time to finish preparing a task with no run identity.
	legacyPendingGrace = 30 * time.Minute
)

var shanghaiLocation = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*60*60)
	}
	return loc
}()

type Run struct {
	ID            int64      `gorm:"primaryKey"`
	TemplateID    int64      `gorm:"not null"`
	TenantID      int64      `gorm:"not null"`
	ScheduledSlot string     `gorm:"size:24;not null"`
	ScheduledAt   time.Time  `gorm:"not null"`
	Status        string     `gorm:"size:20;not null"`
	TaskID        *int64     `gorm:"default:null"`
	LeaseOwner    string     `gorm:"size:64;not null;default:''"`
	LeaseUntil    *time.Time `gorm:"default:null"`
	Attempts      int        `gorm:"not null;default:0"`
	Error         string     `gorm:"size:500;not null;default:''"`
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (Run) TableName() string { return "metric_template_runs" }

func cronSlot(at time.Time, catchup bool) string {
	prefix := ""
	if catchup {
		prefix = "C"
	}
	return prefix + at.In(shanghaiLocation).Format("200601021504")
}

// Automatic runs keep their original cron slot for deduplication, while task
// preparation starts only between 18:00 and 05:45 Beijing time. Manual tasks
// and queries already executing are outside this gate.
func nightAdmissionOpen(at time.Time) bool {
	local := at.In(shanghaiLocation)
	minute := local.Hour()*60 + local.Minute()
	return minute >= 18*60 || minute < latestNightAdmissionMinute
}

func (s *Service) latestDueSlot(t *Template, now time.Time) (time.Time, time.Time, bool, error) {
	if t.NextRunAt == nil || t.NextRunAt.After(now) {
		return time.Time{}, time.Time{}, false, nil
	}
	sched, err := s.parser.Parse(t.ScheduleCron)
	if err != nil {
		return time.Time{}, time.Time{}, false, err
	}
	current := t.NextRunAt.In(shanghaiLocation)
	var latest time.Time
	for i := 0; i < maxCronCatchupSlots && !current.After(now); i++ {
		latest = current
		current = sched.Next(current)
	}
	if !current.After(now) {
		latest = now.In(shanghaiLocation).Truncate(time.Minute)
		current = sched.Next(now.In(shanghaiLocation))
		return latest, current, true, nil
	}
	return latest, current, false, nil
}

func activeRunExists(tx *gorm.DB, templateID, tenantID, excludeRunID int64) (bool, error) {
	var count int64
	err := tx.Table("metric_template_runs AS mr").
		Joins("LEFT JOIN metric_tasks AS mt ON mt.template_run_id = mr.id AND mt.deleted_at IS NULL").
		Where("mr.template_id = ? AND mr.id <> ?", templateID, excludeRunID).
		Where("mr.status IN ? OR mt.status IN ?", []string{RunClaimed, RunWorking},
			[]string{"pending", "queued", "running", "analyzing", "waiting_account"}).Count(&count).Error
	if err != nil || count > 0 {
		return count > 0, err
	}
	// An old worker could crash after CreateTask and leave an unlinked pending
	// draft forever. This update races safely with StartTask on the task row:
	// only a pending task with no dispatched query or net charge can be closed.
	if err := tx.Exec(`UPDATE metric_tasks AS mt
		SET mt.status = 'failed', mt.stage = 'done',
		    mt.error = '旧自动任务准备超时，无询问记录及有效扣费；已停止以允许后续定时监测',
		    mt.completed_at = NOW(), mt.updated_at = NOW()
		WHERE mt.tenant_id = ? AND mt.template_run_id IS NULL
		  AND mt.deleted_at IS NULL AND mt.name LIKE ?
		  AND mt.status = 'pending' AND mt.started_at IS NULL AND mt.created_at < ?
		  AND NOT EXISTS (SELECT 1 FROM metric_queries AS mq WHERE mq.task_id = mt.id)
		  AND COALESCE((SELECT SUM(ct.delta) FROM credit_transactions AS ct
		                WHERE ct.ref_type = 'metric_task' AND ct.ref_id = mt.id), 0) >= 0
		  AND COALESCE((SELECT SUM(rs.gross_credits) FROM revenue_shares AS rs
		                WHERE rs.ref_type = 'metric_task' AND rs.ref_id = mt.id), 0) <= 0
		  AND COALESCE((SELECT SUM(rs.gross_cents) FROM revenue_shares AS rs
		                WHERE rs.ref_type = 'metric_task' AND rs.ref_id = mt.id), 0) <= 0`,
		tenantID, "% · 自动", time.Now().Add(-legacyPendingGrace)).Error; err != nil {
		return false, err
	}
	// Pre-migration automatic tasks have no run link. Each tenant has one
	// automatic metric template. A recent pending draft or a task with query or
	// billing evidence stays protected; stale empty drafts were closed above.
	err = tx.Table("metric_tasks").Where("tenant_id = ? AND template_run_id IS NULL AND deleted_at IS NULL", tenantID).
		Where("name LIKE ?", "% · 自动").Where("status IN ?",
		[]string{"pending", "queued", "running", "analyzing", "waiting_account"}).Count(&count).Error
	return count > 0, err
}

// ClaimDueRun advances the cron schedule and records its slot in one transaction.
func (s *Service) ClaimDueRun(ctx context.Context, templateID int64) (*Run, error) {
	var out *Run
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var tmpl Template
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", templateID).Take(&tmpl).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		now := time.Now()
		if tmpl.Enabled != 1 || tmpl.ReviewStatus != ReviewApproved || tmpl.NextRunAt == nil || tmpl.NextRunAt.After(now) {
			return nil
		}
		latest, next, catchup, err := s.latestDueSlot(&tmpl, now)
		if err != nil {
			return err
		}
		slot := cronSlot(latest, catchup)
		var existing Run
		lookupErr := tx.Where("template_id = ? AND scheduled_slot = ?", tmpl.ID, slot).Take(&existing).Error
		if lookupErr != nil && !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
			return lookupErr
		}
		excludeID := int64(0)
		if lookupErr == nil {
			excludeID = existing.ID
		}
		// A daytime slot can remain claimed until the night window. If another
		// slot arrives before preparation, retain only the newest unsent slot.
		// Working runs and linked tasks are protected by activeRunExists.
		if err := tx.Model(&Run{}).
			Where("template_id = ? AND status IN ? AND id <> ? AND task_id IS NULL",
				tmpl.ID, []string{RunClaimed, RunDeferred}, excludeID).
			Updates(map[string]any{"status": RunSuperseded, "updated_at": now}).Error; err != nil {
			return err
		}
		active, err := activeRunExists(tx, tmpl.ID, tmpl.TenantID, excludeID)
		if err != nil {
			return err
		}
		status := RunClaimed
		if active {
			status = RunDeferred
		}
		if err := tx.Model(&Template{}).Where("id = ?", tmpl.ID).Update("next_run_at", next).Error; err != nil {
			return err
		}
		if lookupErr == nil {
			if existing.Status == RunDeferred && !active {
				if err := tx.Model(&Run{}).Where("id = ?", existing.ID).Update("status", RunClaimed).Error; err != nil {
					return err
				}
				existing.Status = RunClaimed
				out = &existing
			}
			return nil
		}
		run := &Run{TemplateID: tmpl.ID, TenantID: tmpl.TenantID,
			ScheduledSlot: slot, ScheduledAt: latest.UTC(), Status: status}
		if err := tx.Create(run).Error; err != nil {
			return err
		}
		if status == RunClaimed {
			out = run
		}
		return nil
	})
	return out, err
}

func (s *Service) ReadyRunIDs(ctx context.Context, limit int) ([]int64, error) {
	if limit <= 0 {
		limit = 20
	}
	var ids []int64
	err := s.db.WithContext(ctx).Model(&Run{}).
		Where("status IN ? OR (status = ? AND (lease_until IS NULL OR lease_until <= ?))",
			[]string{RunClaimed, RunDeferred}, RunWorking, time.Now()).
		Order("CASE WHEN status = 'deferred' THEN 1 ELSE 0 END, updated_at ASC, id ASC").
		Limit(limit).Pluck("id", &ids).Error
	return ids, err
}

func newLeaseOwner() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// AcquireReadyRun serializes materialization across instances. The lease
// outlives the four-minute question-generation context.
func (s *Service) AcquireReadyRun(ctx context.Context, runID int64) (*Run, string, error) {
	owner, err := newLeaseOwner()
	if err != nil {
		return nil, "", err
	}
	var out *Run
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// This singleton is the cross-instance admission clock. Lock it before
		// template/run rows so two schedulers cannot start at the same instant.
		var gate struct {
			ID      int64
			Blocked bool
		}
		if err := tx.Table("metric_template_start_gate").
			Select("id, next_allowed_at > NOW(3) AS blocked").
			Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = 1").Take(&gate).Error; err != nil {
			return fmt.Errorf("metric template start gate unavailable: %w", err)
		}
		if gate.Blocked || !nightAdmissionOpen(s.clock()) {
			return nil
		}
		var scope Run
		if err := tx.Select("id", "template_id").Where("id = ?", runID).Take(&scope).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		var tmpl Template
		// All template/run paths use template -> run lock order.
		if err := tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", scope.TemplateID).Take(&tmpl).Error; err != nil {
			return err
		}
		var run Run
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", runID).Take(&run).Error; err != nil {
			return err
		}
		now := time.Now()
		if run.Status != RunClaimed && run.Status != RunDeferred &&
			!(run.Status == RunWorking && (run.LeaseUntil == nil || !run.LeaseUntil.After(now))) {
			return nil
		}
		if run.Status == RunDeferred {
			active, err := activeRunExists(tx, tmpl.ID, tmpl.TenantID, run.ID)
			if err != nil {
				return err
			}
			if active {
				// Rotate blocked slots so a fixed scan limit cannot starve others.
				return tx.Model(&Run{}).Where("id = ?", run.ID).Update("updated_at", now).Error
			}
		}
		until := now.Add(runLeaseDuration)
		if err := tx.Model(&Run{}).Where("id = ?", run.ID).
			Updates(map[string]any{"status": RunWorking, "lease_owner": owner,
				"lease_until": until, "attempts": run.Attempts + 1, "updated_at": now}).Error; err != nil {
			return err
		}
		if err := tx.Table("metric_template_start_gate").Where("id = 1").
			Updates(map[string]any{
				"next_allowed_at": gorm.Expr("DATE_ADD(NOW(3), INTERVAL ? SECOND)", int(automaticStartGap.Seconds())),
				"updated_at":      gorm.Expr("NOW(3)"),
			}).Error; err != nil {
			return err
		}
		run.Status, run.LeaseOwner, run.LeaseUntil, run.Attempts = RunWorking, owner, &until, run.Attempts+1
		out = &run
		return nil
	})
	return out, owner, err
}

func (s *Service) AttachTask(ctx context.Context, runID int64, owner string, taskID int64) error {
	res := s.db.WithContext(ctx).Model(&Run{}).
		Where("id = ? AND status = ? AND lease_owner = ? AND lease_until > ? AND (task_id IS NULL OR task_id = ?)",
			runID, RunWorking, owner, time.Now(), taskID).Update("task_id", taskID)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return fmt.Errorf("template run %d lease or task changed", runID)
	}
	return nil
}

func (s *Service) FinishRun(ctx context.Context, runID int64, owner, status, reason string) error {
	if status != RunEnqueued && status != RunFailed && status != RunSkipped {
		return fmt.Errorf("invalid template run final status %q", status)
	}
	if len(reason) > 500 {
		reason = reason[:500]
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var scope Run
		if err := tx.Select("id", "template_id").Where("id = ?", runID).Take(&scope).Error; err != nil {
			return err
		}
		var tmpl Template
		if err := tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", scope.TemplateID).Take(&tmpl).Error; err != nil {
			return err
		}
		var run Run
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND status = ? AND lease_owner = ?", runID, RunWorking, owner).Take(&run).Error; err != nil {
			return err
		}
		now := time.Now()
		if run.LeaseUntil == nil || !run.LeaseUntil.After(now) {
			return fmt.Errorf("template run %d lease expired", runID)
		}
		if err := tx.Model(&Run{}).Where("id = ?", run.ID).
			Updates(map[string]any{"status": status, "error": reason,
				"lease_owner": "", "lease_until": nil, "updated_at": now}).Error; err != nil {
			return err
		}
		if status == RunEnqueued {
			return tx.Model(&Template{}).Where("id = ?", run.TemplateID).Update("last_run_at", now).Error
		}
		return nil
	})
}

func (s *Service) RunTemplate(ctx context.Context, templateID int64) (*Template, error) {
	var tmpl Template
	err := s.db.WithContext(ctx).Where("id = ?", templateID).Take(&tmpl).Error
	return &tmpl, err
}

func MaxRunAttempts() int { return maxRunAttempts }
