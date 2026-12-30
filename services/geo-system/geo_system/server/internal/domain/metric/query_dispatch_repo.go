package metric

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type QueryDispatchLimits struct {
	Global          int
	Tenant          int
	Proxy           int
	AccountCooldown time.Duration
	ProxyCooldown   time.Duration
}

type QueryDispatchClaim struct {
	Task       *Task
	Query      *Query
	Claimed    bool
	WaitReason string
}

// ProxyCapacityBlocker is a safe operational summary. It identifies terminal
// leases that exhaust an egress while pending work exists and nothing runs.
type ProxyCapacityBlocker struct {
	ProxyID     int64  `json:"proxy_id"`
	Held        int64  `json:"held"`
	Pending     int64  `json:"pending"`
	WaitMinutes int64  `json:"wait_minutes"`
	QueryIDs    string `json:"query_ids"`
	AccountIDs  string `json:"account_ids"`
}

func (r *Repository) ListProxyCapacityBlockers(ctx context.Context, proxyLimit int) ([]ProxyCapacityBlocker, error) {
	if proxyLimit <= 0 {
		proxyLimit = 2
	}
	var rows []ProxyCapacityBlocker
	sql := `SELECT held.proxy_id, held.held, held.query_ids, held.account_ids,
		(SELECT COUNT(*) FROM metric_queries AS p JOIN metric_tasks AS t ON t.id = p.task_id
		 WHERE p.proxy_id = held.proxy_id AND p.status = 'pending' AND t.deleted_at IS NULL AND t.execution_channel = 'online'
		 AND t.status IN ('queued','running','waiting_account')) AS pending,
		(SELECT COALESCE(TIMESTAMPDIFF(MINUTE, MIN(w.waiting_since), NOW()), 0)
		 FROM metric_query_waiters AS w JOIN metric_queries AS p ON p.id = w.query_id
		 WHERE w.proxy_id = held.proxy_id AND p.status = 'pending') AS wait_minutes
		FROM (SELECT proxy_id, COUNT(*) AS held, GROUP_CONCAT(id ORDER BY id) AS query_ids,
		 GROUP_CONCAT(DISTINCT account_id ORDER BY account_id) AS account_ids
		 FROM metric_queries WHERE proxy_id > 0 AND dispatch_owner <> ''
		 AND status IN ('done','failed','skipped') GROUP BY proxy_id) AS held
		WHERE held.held >= ? AND NOT EXISTS
		 (SELECT 1 FROM metric_queries AS active WHERE active.proxy_id = held.proxy_id
		  AND active.status = 'running')
		ORDER BY held.held DESC, held.proxy_id ASC LIMIT 50`
	if err := r.db.WithContext(ctx).Raw(sql, proxyLimit).Scan(&rows).Error; err != nil {
		return nil, err
	}
	filtered := rows[:0]
	for _, row := range rows {
		if row.Pending > 0 && row.WaitMinutes >= 5 {
			filtered = append(filtered, row)
		}
	}
	return filtered, nil
}

// Only the first unfinished query in a task/account lane may enter the
// account FIFO. A later waiter with an earlier waiting_since otherwise blocks
// the task head forever: candidate scanning and account admission disagree.
const metricTaskAccountHeadSQL = "NOT EXISTS (SELECT 1 FROM metric_queries AS prior " +
	"WHERE prior.task_id = q.task_id AND prior.account_id = q.account_id " +
	"AND prior.id < q.id AND prior.status IN ('pending','running'))"

// FailPendingBeforeDispatch closes only an unclaimed question. Another
// scheduler may claim it between candidate scanning and route preparation.
func (r *Repository) FailPendingBeforeDispatch(ctx context.Context, queryID, expectedAccountID, expectedProxyID int64, message string) (bool, error) {
	changed := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&Query{}).
			Where("task_id IN (?)", onlineTaskIDs(tx)).
			Where("id = ? AND status = ? AND dispatch_owner = '' AND account_id = ? AND proxy_id = ?",
				queryID, QueryStatusPending, expectedAccountID, expectedProxyID).
			Updates(map[string]any{
				"status": QueryStatusFailed, "error": message,
				"failure_stage": "proxy_check", "failure_reason": "route_unavailable",
				"dispatch_state": "not_started", "completed_at": time.Now(),
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		if err := tx.Table("metric_query_waiters").Where("query_id = ?", queryID).Delete(&QueryWaiter{}).Error; err != nil {
			return err
		}
		changed = true
		return nil
	})
	return changed, err
}

// ParkClaimedBeforeAsk releases a claim only when the worker never selected an
// execution engine. Every browser Ask records dispatch_engine first, so this
// transition cannot replay a prompt whose send status is uncertain.
func (r *Repository) ParkClaimedBeforeAsk(ctx context.Context, queryID int64, owner string, next time.Time) (bool, error) {
	if queryID <= 0 || owner == "" {
		return false, errors.New("query and dispatch owner are required")
	}
	parked := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var gate struct{ ID int64 }
		if err := tx.Table("metric_query_dispatch_gate").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = 1").Take(&gate).Error; err != nil {
			return err
		}
		var scope Query
		if err := tx.Select("id", "task_id").Where("id = ?", queryID).Take(&scope).Error; err != nil {
			return err
		}
		var task Task
		if err := tx.Select("id", "status", "execution_channel").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", scope.TaskID).Take(&task).Error; err != nil {
			return err
		}
		if task.ExecutionChannel != ExecutionChannelOnline || (task.Status != TaskStatusRunning && task.Status != TaskStatusWaitingAccount) {
			return nil
		}
		var q Query
		if err := tx.Select("id", "task_id", "tenant_id", "account_id", "proxy_id", "status", "dispatch_owner", "dispatch_engine", "dispatch_instance_id", "created_at").
			Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", queryID).Take(&q).Error; err != nil {
			return err
		}
		if q.Status != QueryStatusRunning || q.DispatchOwner != owner || q.DispatchEngine != "" || q.DispatchInstanceID != "" {
			return nil
		}
		result := tx.Model(&Query{}).Where("id = ? AND status = ? AND dispatch_owner = ? AND dispatch_engine = '' AND dispatch_instance_id = ''",
			queryID, QueryStatusRunning, owner).Updates(map[string]any{
			"status": QueryStatusPending, "started_at": nil, "dispatch_owner": "", "heartbeat_at": nil,
		})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return nil
		}
		if err := tx.Exec("INSERT INTO metric_query_waiters "+
			"(query_id, task_id, tenant_id, account_id, proxy_id, wait_reason, waiting_since, next_eligible_at) "+
			"VALUES (?, ?, ?, ?, ?, 'account_busy', ?, ?) ON DUPLICATE KEY UPDATE "+
			"wait_reason = 'account_busy', next_eligible_at = VALUES(next_eligible_at)",
			q.ID, q.TaskID, q.TenantID, q.AccountID, q.ProxyID, q.CreatedAt, next).Error; err != nil {
			return err
		}
		parked = true
		return nil
	})
	return parked, err
}

func onlineTaskIDs(tx *gorm.DB) *gorm.DB {
	return tx.Model(&Task{}).Select("id").Where("execution_channel = ?", ExecutionChannelOnline)
}

func onlineDispatchable(task *Task) bool {
	return task.ExecutionChannel == ExecutionChannelOnline && (task.Status == TaskStatusQueued || task.Status == TaskStatusRunning || task.Status == TaskStatusWaitingAccount)
}

// ListDispatchHeads returns one pending query per task/account pair.
func (r *Repository) ListDispatchHeads(ctx context.Context, limit int) ([]*Query, error) {
	if limit <= 0 {
		limit = 128
	}
	var rows []*Query
	sql := "SELECT q.* FROM metric_queries AS q " +
		"JOIN metric_tasks AS t ON t.id = q.task_id " +
		"JOIN organizations AS o ON o.id = t.tenant_id " +
		"LEFT JOIN metric_query_waiters AS w ON w.query_id = q.id " +
		"WHERE q.status = ? AND t.deleted_at IS NULL AND t.execution_channel = 'online' " +
		"AND t.status IN (?, ?, ?) " +
		"AND (t.status <> ? OR t.scheduled_at IS NULL OR t.scheduled_at <= ?) " +
		"AND o.metric_enabled = 1 AND o.deleted_at IS NULL " +
		"AND (w.query_id IS NULL OR w.next_eligible_at IS NULL OR w.next_eligible_at <= ?) " +
		"AND " + metricTaskAccountHeadSQL + " " +
		"ORDER BY COALESCE(w.waiting_since, t.created_at) ASC, q.id ASC LIMIT ?"
	err := r.db.WithContext(ctx).Raw(sql, QueryStatusPending,
		TaskStatusQueued, TaskStatusRunning, TaskStatusWaitingAccount,
		TaskStatusQueued, time.Now(), time.Now(), limit).Scan(&rows).Error
	return rows, err
}

// EnsureQueryWaiter records the first time a question requested its account.
func (r *Repository) EnsureQueryWaiter(ctx context.Context, queryID int64) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var scope Query
		if err := tx.Select("id", "task_id", "tenant_id", "account_id", "proxy_id", "status").
			Where("id = ?", queryID).Take(&scope).Error; err != nil {
			return err
		}
		if scope.Status != QueryStatusPending {
			return nil
		}
		var task Task
		if err := tx.Select("id", "status", "execution_channel").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", scope.TaskID).Take(&task).Error; err != nil {
			return err
		}
		if !onlineDispatchable(&task) {
			return nil
		}
		var q Query
		if err := tx.Select("id", "task_id", "account_id", "proxy_id", "status").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", queryID).Take(&q).Error; err != nil {
			return err
		}
		if q.Status != QueryStatusPending {
			return nil
		}
		if err := lockMetricExecutionAccountRows(tx, scope.TenantID, []int64{q.AccountID}, false); err != nil {
			return err
		}
		var predecessor int64
		if err := tx.Model(&Query{}).Where("task_id = ? AND account_id = ? AND id < ? AND status IN ?",
			q.TaskID, q.AccountID, q.ID, []string{QueryStatusPending, QueryStatusRunning}).Count(&predecessor).Error; err != nil {
			return err
		}
		if predecessor > 0 {
			return tx.Table("metric_query_waiters").Where("query_id = ?", q.ID).Delete(&QueryWaiter{}).Error
		}
		return tx.Exec("INSERT IGNORE INTO metric_query_waiters "+
			"(query_id, task_id, tenant_id, account_id, proxy_id, wait_reason, waiting_since) "+
			"VALUES (?, ?, ?, ?, ?, 'account_busy', NOW())",
			queryID, scope.TaskID, scope.TenantID, q.AccountID, q.ProxyID).Error
	})
}

func metricWaiterPatch(tx *gorm.DB, queryID int64, reason string, next *time.Time) error {
	return tx.Table("metric_query_waiters").Where("query_id = ?", queryID).
		Updates(map[string]any{"wait_reason": reason, "next_eligible_at": next}).Error
}

func metricLater(now time.Time, delay time.Duration) *time.Time {
	at := now.Add(delay)
	return &at
}

func sameMetricWaitUntil(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// TryClaimQuery serializes global capacity, account FIFO, manual sessions,
// proxy capacity, and both cooldowns in one transaction.
func (r *Repository) TryClaimQuery(ctx context.Context, queryID, expectedAccountID, expectedProxyID int64, owner string, lim QueryDispatchLimits) (QueryDispatchClaim, error) {
	out := QueryDispatchClaim{}
	if queryID <= 0 || expectedAccountID <= 0 || owner == "" {
		return out, errors.New("invalid query dispatch claim")
	}
	if lim.Global <= 0 || lim.Tenant <= 0 || lim.Proxy <= 0 {
		return out, errors.New("invalid query dispatch limits")
	}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var gate struct{ ID int64 }
		if err := tx.Table("metric_query_dispatch_gate").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = 1").Take(&gate).Error; err != nil {
			return err
		}
		var scope Query
		if err := tx.Select("id", "task_id").Where("id = ?", queryID).Take(&scope).Error; err != nil {
			return err
		}
		var task Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", scope.TaskID).
			Take(&task).Error; err != nil {
			return err
		}
		if !onlineDispatchable(&task) {
			return nil
		}
		var enabled int64
		if err := tx.Table("organizations").Where("id = ? AND metric_enabled = 1 AND deleted_at IS NULL", task.TenantID).
			Count(&enabled).Error; err != nil {
			return err
		}
		if enabled != 1 {
			return nil
		}
		if task.Status == TaskStatusQueued && task.ScheduledAt != nil && task.ScheduledAt.After(time.Now()) {
			return nil
		}
		var q Query
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", queryID).
			Take(&q).Error; err != nil {
			return err
		}
		if q.Status != QueryStatusPending || q.TaskID != task.ID || q.TenantID != task.TenantID ||
			q.AccountID != expectedAccountID || q.ProxyID != expectedProxyID {
			return nil
		}
		if err := lockMetricExecutionAccountRows(tx, q.TenantID, []int64{q.AccountID}, false); err != nil {
			return err
		}
		var predecessor int64
		if err := tx.Model(&Query{}).Where("task_id = ? AND account_id = ? AND id < ? AND status IN ?",
			q.TaskID, q.AccountID, q.ID, []string{QueryStatusPending, QueryStatusRunning}).Count(&predecessor).Error; err != nil {
			return err
		}
		if predecessor > 0 {
			out.WaitReason = "account_busy"
			return tx.Table("metric_query_waiters").Where("query_id = ?", q.ID).Delete(&QueryWaiter{}).Error
		}
		var waiter QueryWaiter
		if err := tx.Table("metric_query_waiters").Where("query_id = ?", q.ID).Take(&waiter).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if waiter.AccountID != q.AccountID || waiter.ProxyID != q.ProxyID {
			return fmt.Errorf("query %d waiter account/proxy drift", q.ID)
		}
		now := time.Now()
		if waiter.NextEligibleAt != nil && waiter.NextEligibleAt.After(now) {
			return nil
		}
		var head QueryWaiter
		if err := tx.Table("metric_query_waiters AS w").
			Joins("JOIN metric_queries AS q ON q.id = w.query_id AND q.status = ? AND q.account_id = w.account_id", QueryStatusPending).
			Joins("JOIN metric_tasks AS ht ON ht.id = q.task_id AND ht.deleted_at IS NULL AND ht.execution_channel = 'online' AND ht.status IN ?",
				[]string{TaskStatusQueued, TaskStatusRunning, TaskStatusWaitingAccount}).
			Joins("JOIN organizations AS ho ON ho.id = ht.tenant_id AND ho.metric_enabled = 1 AND ho.deleted_at IS NULL").
			Where("w.account_id = ? AND "+metricTaskAccountHeadSQL, q.AccountID).
			Order("w.waiting_since ASC, w.query_id ASC").Select("w.*").Take(&head).Error; err != nil {
			return err
		}
		wait := func(reason string, next *time.Time) error {
			out.WaitReason = reason
			if waiter.WaitReason == reason && sameMetricWaitUntil(waiter.NextEligibleAt, next) {
				return nil
			}
			return metricWaiterPatch(tx, q.ID, reason, next)
		}
		if head.QueryID != q.ID {
			return wait("account_busy", metricLater(now, time.Minute))
		}
		manual, err := countActiveManualSessions(tx, q.TenantID, []int64{q.AccountID})
		if err != nil {
			return err
		}
		if manual > 0 {
			// Poll every three seconds while login owns the account. Session
			// completion has several paths; this bounded recheck wakes pending
			// work promptly without requiring every path to publish an event.
			return wait("manual_session", metricLater(now, 3*time.Second))
		}
		var accountRunning int64
		if err := tx.Model(&Query{}).Where("account_id = ? AND (status = ? OR dispatch_owner <> '')", q.AccountID, QueryStatusRunning).
			Count(&accountRunning).Error; err != nil {
			return err
		}
		if accountRunning > 0 {
			return wait("account_busy", metricLater(now, time.Minute))
		}
		var globalRunning int64
		if err := tx.Model(&Query{}).Where("task_id IN (?)", onlineTaskIDs(tx)).Where("status = ? OR dispatch_owner <> ''", QueryStatusRunning).Count(&globalRunning).Error; err != nil {
			return err
		}
		if globalRunning >= int64(lim.Global) {
			return wait("capacity", metricLater(now, 5*time.Second))
		}
		var tenantRunning int64
		if err := tx.Model(&Query{}).Where("task_id IN (?)", onlineTaskIDs(tx)).Where("tenant_id = ? AND (status = ? OR dispatch_owner <> '')", q.TenantID, QueryStatusRunning).
			Count(&tenantRunning).Error; err != nil {
			return err
		}
		if tenantRunning >= int64(lim.Tenant) {
			return wait("capacity", metricLater(now, 5*time.Second))
		}
		if q.ProxyID > 0 {
			var proxyRunning int64
			if err := tx.Model(&Query{}).Where("task_id IN (?)", onlineTaskIDs(tx)).Where("proxy_id = ? AND (status = ? OR dispatch_owner <> '')", q.ProxyID, QueryStatusRunning).
				Count(&proxyRunning).Error; err != nil {
				return err
			}
			var manualRunning int64
			if err := tx.Model(&LoginSession{}).
				Where("proxy_id = ? AND status IN ? AND phase IN ?", q.ProxyID,
					[]string{LoginStatusWaiting, LoginStatusScanned}, manualBrowserPhases()).
				Count(&manualRunning).Error; err != nil {
				return err
			}
			proxyRunning += manualRunning
			if proxyRunning >= int64(lim.Proxy) {
				return wait("capacity", metricLater(now, 5*time.Second))
			}
		}
		if lim.AccountCooldown > 0 {
			last, err := metricLastCompleted(tx, "account_id", q.AccountID)
			if err != nil {
				return err
			}
			if last != nil && last.Add(lim.AccountCooldown).After(now) {
				until := last.Add(lim.AccountCooldown)
				return wait("account_cooldown", &until)
			}
		}
		// 验证码风控与普通账号问询间隔独立，即使后者配置为零也必须冷却。
		if capAt, capErr := metricLastUnrefreshedCaptchaAt(tx, q.AccountID); capErr != nil {
			return capErr
		} else if capAt != nil {
			until := capAt.Add(15 * time.Minute)
			if until.After(now) {
				return wait("account_cooldown", &until)
			}
		}
		if q.ProxyID > 0 && lim.ProxyCooldown > 0 {
			last, err := metricLastCompleted(tx, "proxy_id", q.ProxyID)
			if err != nil {
				return err
			}
			if last != nil && last.Add(lim.ProxyCooldown).After(now) {
				until := last.Add(lim.ProxyCooldown)
				return wait("proxy_cooldown", &until)
			}
		}
		if task.Status != TaskStatusRunning {
			patch := map[string]any{"status": TaskStatusRunning, "stage": TaskStageAsking}
			if task.StartedAt == nil {
				patch["started_at"] = now
			}
			res := tx.Model(&Task{}).Where("id = ? AND status = ?", task.ID, task.Status).Updates(patch)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return ErrTaskNotRunning
			}
			task.Status = TaskStatusRunning
		}
		res := tx.Model(&Query{}).Where("id = ? AND status = ? AND account_id = ?", q.ID, QueryStatusPending, q.AccountID).
			Updates(map[string]any{"status": QueryStatusRunning, "started_at": now, "dispatch_owner": owner, "heartbeat_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return queryStateConflict(q.ID, q.Status)
		}
		if err := tx.Exec("DELETE FROM metric_query_waiters WHERE query_id = ?", q.ID).Error; err != nil {
			return err
		}
		q.Status = QueryStatusRunning
		q.StartedAt = &now
		q.DispatchOwner = owner
		q.HeartbeatAt = &now
		out.Task, out.Query, out.Claimed = &task, &q, true
		return nil
	})
	return out, err
}

func metricLastCompleted(tx *gorm.DB, column string, id int64) (*time.Time, error) {
	if column != "account_id" && column != "proxy_id" {
		return nil, errors.New("invalid metric cooldown dimension")
	}
	var row struct{ LastAt *time.Time }
	err := tx.Model(&Query{}).Select("MAX(completed_at) AS last_at").
		Where(column+" = ? AND completed_at IS NOT NULL", id).Scan(&row).Error
	return row.LastAt, err
}

func metricLastUnrefreshedCaptchaAt(tx *gorm.DB, accountID int64) (*time.Time, error) {
	var latest struct {
		Status        string
		FailureReason string
		Error         string
		CompletedAt   *time.Time
	}
	err := tx.Model(&Query{}).
		Select("status", "failure_reason", "error", "completed_at").
		Where("account_id = ? AND status = ? AND failure_reason LIKE 'captcha%' AND completed_at IS NOT NULL", accountID, QueryStatusFailed).
		Order("completed_at DESC, id DESC").
		Limit(1).
		Take(&latest).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if latest.CompletedAt == nil {
		return nil, nil
	}
	isCaptchaFail := len(latest.FailureReason) >= 7 && latest.FailureReason[:7] == "captcha"
	if !isCaptchaFail {
		return nil, nil
	}
	var acc struct{ ManualCredentialUpdatedAt *time.Time }
	if err := tx.Table("platform_accounts").Select("manual_credential_updated_at").Where("id = ?", accountID).Take(&acc).Error; err == nil {
		if acc.ManualCredentialUpdatedAt != nil && acc.ManualCredentialUpdatedAt.After(*latest.CompletedAt) {
			// 管理员在撞码后已通过手动浏览或重登保存了新凭据/放行 Cookie,立即解除验证码冷却。
			return nil, nil
		}
	}
	return latest.CompletedAt, nil
}

// HeartbeatQuery proves that the worker still owns an externally dispatched
// question. A lost claim must stop its browser context before another claim.
func (r *Repository) HeartbeatQuery(ctx context.Context, queryID int64, owner string) (bool, error) {
	res := r.db.WithContext(ctx).Model(&Query{}).
		Where("id = ? AND status = ? AND dispatch_owner = ?", queryID, QueryStatusRunning, owner).
		Update("heartbeat_at", time.Now())
	return res.RowsAffected == 1, res.Error
}

// WakeAccountWaiter makes the FIFO head immediately eligible after a question
// has reached a terminal state. The periodic scan remains a crash fallback.
func (r *Repository) WakeAccountWaiter(ctx context.Context, accountID int64) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row struct{ ID int64 }
		if err := tx.Table("platform_accounts").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", accountID).Take(&row).Error; err != nil {
			return err
		}
		var waiter QueryWaiter
		if err := tx.Table("metric_query_waiters AS w").
			Joins("JOIN metric_queries AS q ON q.id = w.query_id AND q.status = ? AND q.account_id = w.account_id", QueryStatusPending).
			Joins("JOIN metric_tasks AS t ON t.id = q.task_id AND t.deleted_at IS NULL AND t.execution_channel = 'online' AND t.status IN ?",
				[]string{TaskStatusQueued, TaskStatusRunning, TaskStatusWaitingAccount}).
			Joins("JOIN organizations AS o ON o.id = t.tenant_id AND o.metric_enabled = 1 AND o.deleted_at IS NULL").
			Where("w.account_id = ? AND "+metricTaskAccountHeadSQL, accountID).
			Order("w.waiting_since ASC, w.query_id ASC").Select("w.*").Take(&waiter).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		return tx.Table("metric_query_waiters").Where("query_id = ?", waiter.QueryID).
			Update("next_eligible_at", nil).Error
	})
}

// RefreshTaskAfterQuery keeps task progress monotonic and parks a task only
// when no question is currently running. Pending questions remain dispatchable.
func (r *Repository) RefreshTaskAfterQuery(ctx context.Context, taskID int64) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var task Task
		if err := tx.Select("id", "status", "progress", "execution_channel").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", taskID).Take(&task).Error; err != nil {
			return err
		}
		if !onlineDispatchable(&task) {
			return nil
		}
		var counts struct {
			Total    int64
			Pending  int64
			Running  int64
			Terminal int64
		}
		if err := tx.Table("metric_queries").Select("COUNT(*) AS total, "+
			"SUM(status = 'pending') AS pending, SUM(status = 'running') AS running, "+
			"SUM(status IN ('done','failed','skipped')) AS terminal").
			Where("task_id = ?", taskID).Scan(&counts).Error; err != nil {
			return err
		}
		if counts.Total == 0 {
			return nil
		}
		progress := 10 + int(counts.Terminal*80/counts.Total)
		if progress < int(task.Progress) {
			progress = int(task.Progress)
		}
		next := task.Status
		var waiters int64
		if err := tx.Table("metric_query_waiters").Where("task_id = ?", taskID).
			Count(&waiters).Error; err != nil {
			return err
		}
		if counts.Running == 0 && counts.Pending > 0 && waiters > 0 {
			next = TaskStatusWaitingAccount
		}
		if counts.Running > 0 {
			next = TaskStatusRunning
		}
		return tx.Model(&Task{}).Where("id = ? AND status = ?", taskID, task.Status).
			Updates(map[string]any{"status": next, "progress": progress}).Error
	})
}

// ClaimAnalysisReady is the online transition into report analysis. With query
// workers parallel, their completion order cannot decide who builds a report.
func (r *Repository) ClaimAnalysisReady(ctx context.Context, taskID int64) (bool, error) {
	claimed := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var task Task
		if err := tx.Select("id", "status", "execution_channel").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", taskID).Take(&task).Error; err != nil {
			return err
		}
		if !onlineDispatchable(&task) {
			return nil
		}
		var total, open int64
		if err := tx.Model(&Query{}).Where("task_id = ?", taskID).Count(&total).Error; err != nil {
			return err
		}
		if total == 0 {
			return nil
		}
		if err := tx.Model(&Query{}).Where("task_id = ? AND (status IN ? OR dispatch_owner <> '')", taskID,
			[]string{QueryStatusPending, QueryStatusRunning}).Count(&open).Error; err != nil {
			return err
		}
		if open != 0 {
			return nil
		}
		if err := tx.Table("metric_query_insight_jobs").Where("task_id = ? AND state <> 'done'", taskID).Count(&open).Error; err != nil {
			return err
		}
		if open != 0 {
			return nil
		}
		res := tx.Model(&Task{}).Where("id = ? AND status = ?", taskID, task.Status).
			Updates(map[string]any{"status": TaskStatusAnalyzing, "stage": TaskStageAnalyzing, "progress": 92})
		if res.Error != nil {
			return res.Error
		}
		claimed = res.RowsAffected == 1
		return nil
	})
	return claimed, err
}

func (r *Repository) ListAnalysisReadyTaskIDs(ctx context.Context, limit int) ([]int64, error) {
	if limit <= 0 {
		limit = 50
	}
	var ids []int64
	sql := "SELECT t.id FROM metric_tasks AS t WHERE t.execution_channel = 'online' AND t.status IN (?, ?, ?) " +
		"AND t.deleted_at IS NULL AND EXISTS (SELECT 1 FROM metric_queries q WHERE q.task_id = t.id) " +
		"AND NOT EXISTS (SELECT 1 FROM metric_queries q WHERE q.task_id = t.id AND (q.status IN (?, ?) OR q.dispatch_owner <> '')) " +
		"AND NOT EXISTS (SELECT 1 FROM metric_query_insight_jobs j WHERE j.task_id = t.id AND j.state <> 'done') " +
		"ORDER BY t.id ASC LIMIT ?"
	err := r.db.WithContext(ctx).Raw(sql, TaskStatusQueued, TaskStatusRunning, TaskStatusWaitingAccount,
		QueryStatusPending, QueryStatusRunning, limit).Scan(&ids).Error
	return ids, err
}

// ListStaleDispatchIDs includes queued-parent orphans and workers whose browser
// budget has ended. A recent heartbeat protects a live worker on another node.
func (r *Repository) ListStaleDispatchIDs(ctx context.Context, limit int) ([]int64, error) {
	if limit <= 0 {
		limit = 100
	}
	var ids []int64
	sql := "SELECT q.id FROM metric_queries AS q " +
		"JOIN metric_tasks AS t ON t.id = q.task_id " +
		"WHERE t.execution_channel = 'online' AND ((q.status = ? AND q.started_at < ?) OR (q.status IN (?, ?, ?) AND q.dispatch_owner <> '')) " +
		"AND (q.heartbeat_at IS NULL OR q.heartbeat_at < ?) " +
		"AND (q.dispatch_owner <> '' OR q.started_at < ?) " +
		"ORDER BY q.started_at ASC LIMIT ?"
	err := r.db.WithContext(ctx).Raw(sql, QueryStatusRunning,
		time.Now().Add(-25*time.Minute), QueryStatusDone, QueryStatusFailed, QueryStatusSkipped,
		time.Now().Add(-2*time.Minute),
		time.Now().Add(-95*time.Minute), limit).Scan(&ids).Error
	return ids, err
}

// FailStaleDispatch never restores a possibly sent question to pending.
func (r *Repository) FailStaleDispatch(ctx context.Context, queryID int64, expectedOwner, expectedInstance, expectedEngine string) (bool, int64, int64, error) {
	changed := false
	var taskID, accountID int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var q Query
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", queryID).
			Take(&q).Error; err != nil {
			return err
		}
		// The proof was obtained outside this transaction. A later worker may
		// have rebound the query while it was in flight; never close its lease.
		if expectedOwner == "" || q.DispatchOwner != expectedOwner ||
			q.DispatchInstanceID != expectedInstance || q.DispatchEngine != expectedEngine {
			return nil
		}
		if q.DispatchOwner != "" && (q.Status == QueryStatusDone || q.Status == QueryStatusFailed || q.Status == QueryStatusSkipped) {
			if err := tx.Model(&Query{}).Where("id = ? AND dispatch_owner = ?", q.ID, q.DispatchOwner).
				Updates(map[string]any{"dispatch_owner": "", "dispatch_instance_id": "", "heartbeat_at": nil}).Error; err != nil {
				return err
			}
			taskID, accountID, changed = q.TaskID, q.AccountID, true
			return nil
		}
		if q.Status != QueryStatusRunning || q.StartedAt == nil {
			return nil
		}
		now := time.Now()
		if q.StartedAt.After(now.Add(-25 * time.Minute)) {
			return nil
		}
		if q.HeartbeatAt != nil && q.HeartbeatAt.After(now.Add(-2*time.Minute)) {
			return nil
		}
		if q.DispatchOwner == "" && q.StartedAt.After(now.Add(-95*time.Minute)) {
			return nil
		}
		if err := failInterruptedQuery(tx, &q); err != nil {
			return err
		}
		taskID, accountID, changed = q.TaskID, q.AccountID, true
		return nil
	})
	return changed, taskID, accountID, err
}

// ReleaseTerminalDispatch releases admission capacity only after the exact
// browser executor has been proven inactive. A terminal result alone is not
// proof that a timed-out external request stopped using the account.
func (r *Repository) ReleaseTerminalDispatch(ctx context.Context, queryID int64, owner string) (bool, error) {
	res := r.db.WithContext(ctx).Model(&Query{}).
		Where("id = ? AND dispatch_owner = ? AND status IN ?", queryID, owner,
			[]string{QueryStatusDone, QueryStatusFailed, QueryStatusSkipped}).
		Updates(map[string]any{"dispatch_owner": "", "dispatch_instance_id": "", "heartbeat_at": nil})
	return res.RowsAffected == 1, res.Error
}

// CloseWorkerQueryFailClosed runs after a worker returned, if its usual result
// write failed. It closes only the exact owner and leaves completed rows alone.
func (r *Repository) CloseWorkerQueryFailClosed(ctx context.Context, queryID int64, owner string) (bool, int64, int64, error) {
	changed := false
	var taskID, accountID int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var q Query
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", queryID).
			Take(&q).Error; err != nil {
			return err
		}
		if q.Status != QueryStatusRunning || q.DispatchOwner != owner {
			return nil
		}
		if err := failInterruptedQuery(tx, &q); err != nil {
			return err
		}
		changed, taskID, accountID = true, q.TaskID, q.AccountID
		return nil
	})
	return changed, taskID, accountID, err
}

func (r *Repository) GetTaskForDispatch(ctx context.Context, taskID int64) (*Task, error) {
	var task Task
	err := r.db.WithContext(ctx).Where("id = ? AND execution_channel = ?", taskID, ExecutionChannelOnline).Take(&task).Error
	return &task, err
}

// AlignPendingQueryProxy freezes the route used by admission before an account
// or proxy slot is acquired. Existing FIFO position survives a route refresh.
func (r *Repository) AlignPendingQueryProxy(ctx context.Context, queryID, expectedAccountID, proxyID int64) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var q Query
		if err := tx.Select("id", "task_id", "status", "account_id", "proxy_id").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("task_id IN (?)", onlineTaskIDs(tx)).
			Where("id = ?", queryID).Take(&q).Error; err != nil {
			return err
		}
		if q.Status != QueryStatusPending || q.AccountID != expectedAccountID {
			return queryStateConflict(queryID, q.Status)
		}
		if q.ProxyID == proxyID {
			return nil
		}
		res := tx.Model(&Query{}).Where("id = ? AND status = ?", queryID, QueryStatusPending).
			Update("proxy_id", proxyID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return queryStateConflict(queryID, q.Status)
		}
		return tx.Table("metric_query_waiters").Where("query_id = ?", queryID).
			Updates(map[string]any{"proxy_id": proxyID, "next_eligible_at": nil}).Error
	})
}

func (r *Repository) RecordQueryDispatchEngine(ctx context.Context, queryID int64, owner, engine, instanceID string, expectedCredentialVersion uint64) error {
	if owner == "" || engine == "" || (engine == "python" && instanceID == "") {
		return errors.New("missing metric dispatch identity")
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var scope Query
		if err := tx.Select("id", "task_id").Where("id = ?", queryID).Take(&scope).Error; err != nil {
			return err
		}
		var task Task
		if err := tx.Select("id", "tenant_id").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", scope.TaskID).Take(&task).Error; err != nil {
			return err
		}
		var q Query
		if err := tx.Select("id", "tenant_id", "account_id", "status", "dispatch_owner", "dispatch_engine", "dispatch_instance_id").
			Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", queryID).Take(&q).Error; err != nil {
			return err
		}
		return recordQueryDispatchEngineLocked(tx, queryID, task.TenantID, q, owner, engine, instanceID, expectedCredentialVersion)
	})
}

func recordQueryDispatchEngineLocked(tx *gorm.DB, queryID, tenantID int64, q Query, owner, engine, instanceID string, expectedCredentialVersion uint64) error {
	if q.TenantID != tenantID || q.Status != QueryStatusRunning || q.DispatchOwner != owner {
		return queryStateConflict(queryID, "lease_lost")
	}
	if q.DispatchEngine != "" || q.DispatchInstanceID != "" {
		if q.DispatchEngine == engine && q.DispatchInstanceID == instanceID {
			return nil
		}
		return queryStateConflict(queryID, "executor_changed")
	}
	return recordQueryDispatchEngineFresh(tx, queryID, q, owner, engine, instanceID, expectedCredentialVersion)
}

func recordQueryDispatchEngineFresh(tx *gorm.DB, queryID int64, q Query, owner, engine, instanceID string, expectedCredentialVersion uint64) error {
	if err := lockMetricExecutionAccountRows(tx, q.TenantID, []int64{q.AccountID}, false); err != nil {
		return err
	}
	var account struct{ CredentialVersion uint64 }
	if err := tx.Table("platform_accounts").Select("credential_version").Where("id = ?", q.AccountID).Take(&account).Error; err != nil {
		return err
	}
	if account.CredentialVersion != expectedCredentialVersion {
		return ErrAccountCredentialChanged
	}
	manual, err := countActiveManualSessions(tx, q.TenantID, []int64{q.AccountID})
	if err != nil {
		return err
	}
	if manual > 0 {
		return ErrAccountManualBrowsing
	}
	res := tx.Model(&Query{}).
		Where("id = ? AND status = ? AND dispatch_owner = ? AND dispatch_engine = '' AND dispatch_instance_id = ''", queryID, QueryStatusRunning, owner).
		Updates(map[string]any{"dispatch_engine": engine, "dispatch_instance_id": instanceID})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return queryStateConflict(queryID, "lease_lost")
	}
	return nil
}

// ResetDispatchEngineAfterVerifiedUnsent is only for an executor response
// explicitly proving that its Ask never began. The worker still owns the
// query; the next attempt must pass manual-session admission again.
func (r *Repository) ResetDispatchEngineAfterVerifiedUnsent(ctx context.Context, queryID int64, owner, dispatchState string) error {
	if owner == "" || dispatchState != "not_started" {
		return errors.New("executor did not prove the query was unsent")
	}
	res := r.db.WithContext(ctx).Model(&Query{}).
		Where("id = ? AND status = ? AND dispatch_owner = ? AND dispatch_engine <> '' AND dispatch_state IN ('', 'not_started') AND response_text = '' AND share_url = '' AND screenshot_path = ''", queryID, QueryStatusRunning, owner).
		Updates(map[string]any{"dispatch_engine": "", "dispatch_instance_id": ""})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return queryStateConflict(queryID, "lease_lost")
	}
	return nil
}

func (r *Repository) GetDispatchQuery(ctx context.Context, queryID int64) (*Query, error) {
	var q Query
	err := r.db.WithContext(ctx).Where("id = ?", queryID).Take(&q).Error
	return &q, err
}

func (r *Repository) ListLongAccountWaiters(ctx context.Context, limit int) ([]QueryWaiter, error) {
	if limit <= 0 {
		limit = 100
	}
	var rows []QueryWaiter
	cutoff := time.Now().Add(-2 * time.Hour)
	sql := "SELECT w.* FROM metric_query_waiters AS w " +
		"JOIN metric_queries AS q ON q.id = w.query_id AND q.status = 'pending' AND q.account_id = w.account_id " +
		"JOIN metric_tasks AS t ON t.id = q.task_id AND t.deleted_at IS NULL AND t.execution_channel = 'online' AND t.status IN ('queued','running','waiting_account') " +
		"JOIN organizations AS o ON o.id = t.tenant_id AND o.metric_enabled = 1 AND o.deleted_at IS NULL " +
		"WHERE " + metricTaskAccountHeadSQL + " AND w.waiting_since < ? " +
		"AND NOT EXISTS (SELECT 1 FROM metric_queries AS q WHERE q.account_id = w.account_id " +
		"AND q.completed_at > ?) " +
		"AND NOT EXISTS (SELECT 1 FROM metric_queries AS q WHERE q.account_id = w.account_id " +
		"AND q.status = ? AND q.heartbeat_at > ?) " +
		"ORDER BY w.waiting_since ASC LIMIT ?"
	err := r.db.WithContext(ctx).Raw(sql, cutoff, cutoff, QueryStatusRunning,
		time.Now().Add(-2*time.Minute), limit).Scan(&rows).Error
	return rows, err
}

// ListStaleAnalyzingTaskIDs never includes a task with an open question or
// unreleased browser lease. Legacy task-level zombie recovery is not safe for
// query-level workers and is deliberately not called by the scheduler.
func (r *Repository) ListStaleAnalyzingTaskIDs(ctx context.Context, limit int) ([]int64, error) {
	if limit <= 0 {
		limit = 50
	}
	var ids []int64
	sql := "SELECT t.id FROM metric_tasks AS t WHERE t.execution_channel = 'online' AND t.status = ? AND t.updated_at < ? " +
		"AND NOT EXISTS (SELECT 1 FROM metric_queries q WHERE q.task_id = t.id " +
		"AND (q.status IN (?, ?) OR q.dispatch_owner <> '')) ORDER BY t.id ASC LIMIT ?"
	err := r.db.WithContext(ctx).Raw(sql, TaskStatusAnalyzing, time.Now().Add(-metricZombieStaleAfter),
		QueryStatusPending, QueryStatusRunning, limit).Scan(&ids).Error
	return ids, err
}

// CleanupInvalidQueryWaiters also removes future queries that entered an
// account FIFO before their task/account predecessor finished. Admission
// independently filters these rows, so cleanup failure cannot deadlock a lane.
func (r *Repository) CleanupInvalidQueryWaiters(ctx context.Context) (int64, error) {
	sql := "DELETE w FROM metric_query_waiters AS w " +
		"LEFT JOIN metric_queries AS q ON q.id = w.query_id " +
		"LEFT JOIN metric_tasks AS t ON t.id = w.task_id " +
		"LEFT JOIN organizations AS o ON o.id = w.tenant_id " +
		"WHERE q.id IS NULL OR q.status <> ? OR q.task_id <> w.task_id " +
		"OR q.tenant_id <> w.tenant_id OR q.account_id <> w.account_id OR q.proxy_id <> w.proxy_id " +
		"OR t.id IS NULL OR t.deleted_at IS NOT NULL OR t.execution_channel <> 'online' OR t.status NOT IN (?, ?, ?) " +
		"OR o.id IS NULL OR o.deleted_at IS NOT NULL OR o.metric_enabled <> 1 " +
		"OR (q.status = 'pending' AND NOT (" + metricTaskAccountHeadSQL + "))"
	res := r.db.WithContext(ctx).Exec(sql, QueryStatusPending,
		TaskStatusQueued, TaskStatusRunning, TaskStatusWaitingAccount)
	return res.RowsAffected, res.Error
}
