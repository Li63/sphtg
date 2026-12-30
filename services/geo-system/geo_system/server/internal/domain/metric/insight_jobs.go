package metric

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Insight jobs are committed with the answer, so every completed question has
// durable analysis work even if its worker exits before invoking the LLM.
type insightJob struct {
	QueryID    int64 `gorm:"primaryKey"`
	TaskID     int64
	State      string
	Owner      string
	LeaseUntil *time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

func (insightJob) TableName() string { return "metric_query_insight_jobs" }

func (r *Repository) ListReadyInsightJobIDs(ctx context.Context, limit int) ([]int64, error) {
	if limit <= 0 {
		limit = 32
	}
	var ids []int64
	err := r.db.WithContext(ctx).Raw(`SELECT j.query_id FROM metric_query_insight_jobs j
		JOIN metric_queries q ON q.id = j.query_id
		JOIN metric_tasks t ON t.id = q.task_id AND t.execution_channel = 'online'
		WHERE q.status = ? AND q.dispatch_owner = ''
		AND (j.state = 'pending' OR (j.state = 'running' AND (j.lease_until IS NULL OR j.lease_until < ?)))
		ORDER BY j.query_id LIMIT ?`, QueryStatusDone, time.Now(), limit).Scan(&ids).Error
	return ids, err
}

// ClaimInsightJob serializes recovery and skips the LLM when the prior worker
// persisted its insight but died before closing the job.
func (r *Repository) ClaimInsightJob(ctx context.Context, queryID int64, owner string) (bool, error) {
	claimed := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var job insightJob
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("query_id = ?", queryID).Take(&job).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if job.State == "done" || (job.State == "running" && job.LeaseUntil != nil && job.LeaseUntil.After(time.Now())) {
			return nil
		}
		var available int64
		if err := tx.Model(&Query{}).Where("task_id IN (?)", onlineTaskIDs(tx)).Where("id = ? AND status = ? AND dispatch_owner = ''", queryID, QueryStatusDone).Count(&available).Error; err != nil {
			return err
		}
		if available == 0 {
			return nil
		}
		var count int64
		if err := tx.Table("metric_query_insights").Where("query_id = ?", queryID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return tx.Model(&job).Updates(map[string]any{"state": "done", "owner": "", "lease_until": nil, "updated_at": time.Now()}).Error
		}
		until := time.Now().Add(3 * time.Minute)
		if err := tx.Model(&job).Updates(map[string]any{"state": "running", "owner": owner, "lease_until": until, "updated_at": time.Now()}).Error; err != nil {
			return err
		}
		claimed = true
		return nil
	})
	return claimed, err
}

func (r *Repository) FinishInsightJob(ctx context.Context, queryID int64, owner string) (bool, error) {
	finished := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Table("metric_query_insights").Where("query_id = ?", queryID).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return nil
		}
		res := tx.Model(&insightJob{}).Where("query_id = ? AND state = 'running' AND owner = ?", queryID, owner).
			Updates(map[string]any{"state": "done", "owner": "", "lease_until": nil, "updated_at": time.Now()})
		finished = res.RowsAffected == 1
		return res.Error
	})
	return finished, err
}
