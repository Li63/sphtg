// repository.go 纯 SQL 访问层。
//
// 设计原则:
//   - service 层不直接持有 *gorm.DB,只通过 repo 操作
//   - 多租户隔离:所有"按 tenant 查"的方法都接受 tenantID 参数,强制 WHERE
//   - 状态机切换走 Update 系列方法,避免 service 直接拼 SQL
package metric

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrNotFound 资源不存在(供 handler 区分 404)。
var (
	ErrNotFound                 = errors.New("metric: not found")
	ErrTaskDeleteConflict       = errors.New("metric: only pending tasks without queries can be deleted")
	ErrQueryStateConflict       = errors.New("metric: query state conflict")
	ErrAccountBusy              = errors.New("metric: account already has a running query")
	ErrAccountCredentialChanged = errors.New("metric: account credentials changed before ask")
	ErrTaskNotRunning           = errors.New("metric: parent task is not running")
)

// Repository GORM 仓储。
type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

// DB 暴露底层 *gorm.DB,只给 service 跨域聚合查询用(比如 service.AIPrefill 要
// 从 keyword_groups 表拿数据,如果走 keywordgroup 包会触发循环 import)。
// 不建议给外部 handler 直接用。
func (r *Repository) DB() *gorm.DB { return r.db }

// ── Task ─────────────────────────────────────────────────────────────────

func (r *Repository) CreateTask(ctx context.Context, t *Task) error {
	lease, guarded := templateRunLeaseFromContext(ctx)
	if !guarded {
		return r.db.WithContext(ctx).Create(t).Error
	}
	if t.TemplateRunID == nil || *t.TemplateRunID != lease.runID {
		return ErrTemplateRunLeaseLost
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := checkTemplateRunLeaseTx(tx, lease); err != nil {
			return err
		}
		return tx.Create(t).Error
	})
}

func (r *Repository) UpdateTask(ctx context.Context, t *Task) error {
	return r.db.WithContext(ctx).Save(t).Error
}

// PatchTask 用 map 做 partial update,避免 zero-value 字段误覆盖。
func (r *Repository) PatchTask(ctx context.Context, tenantID, taskID int64, patch map[string]any) error {
	if len(patch) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Model(&Task{}).
		Where("id = ? AND tenant_id = ?", taskID, tenantID).
		Updates(patch).Error
}

// 合法状态转移白名单。
// 走完 done/failed/cancelled 终态后,SetTaskStatus 应该 no-op,
// 防止 scheduler 异常路径里把已结束任务再标 running 这种"幽灵复活"。
var allowedTransitions = map[string]map[string]bool{
	TaskStatusPending: {
		TaskStatusQueued:    true,
		TaskStatusFailed:    true,
		TaskStatusCancelled: true,
	},
	TaskStatusQueued: {
		TaskStatusRunning:        true,
		TaskStatusWaitingAccount: true,
		TaskStatusAnalyzing:      true,
		TaskStatusFailed:         true,
		TaskStatusCancelled:      true,
	},
	TaskStatusWaitingAccount: {
		TaskStatusRunning:   true,
		TaskStatusAnalyzing: true,
		TaskStatusFailed:    true,
		TaskStatusCancelled: true,
	},
	TaskStatusRunning: {
		TaskStatusWaitingAccount: true,
		TaskStatusAnalyzing:      true,
		TaskStatusDone:           true,
		TaskStatusFailed:         true,
		TaskStatusCancelled:      true,
	},
	TaskStatusAnalyzing: {
		TaskStatusDone:      true,
		TaskStatusFailed:    true,
		TaskStatusCancelled: true,
	},
	// 终态不允许出去
	TaskStatusDone:      {},
	TaskStatusFailed:    {},
	TaskStatusCancelled: {},
}

// SetTaskStatus 状态机切换(自带 progress 默认值,Stage 留空表示不改)。
//
// 守卫:终态不会被再次修改。这避免"已 done 任务被 scheduler 异常路径标 failed"
// 导致前端看到任务先成功后失败的诡异展示。
func (r *Repository) SetTaskStatus(ctx context.Context, taskID int64, status, stage string, progress uint8, errMsg string) error {
	// 取当前状态做转移合法性校验
	var cur Task
	if err := r.db.WithContext(ctx).Select("id, status").Where("id = ?", taskID).First(&cur).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		return err
	}
	if cur.Status == status {
		// 同状态允许(progress/stage 刷新)
	} else if allowed, ok := allowedTransitions[cur.Status]; ok {
		if !allowed[status] {
			// 静默忽略非法转移而不是返回 error:某些场景(如 cancelled 后又收到 done)
			// 不想让外层崩,只是不写库即可。配合日志找回归因。
			return nil
		}
	}

	patch := map[string]any{
		"status":   status,
		"progress": progress,
	}
	if stage != "" {
		patch["stage"] = stage
	}
	if errMsg != "" {
		patch["error"] = errMsg
	}
	switch status {
	case TaskStatusRunning:
		// started_at 只在真正 queued→running 跃迁时写一次:executeTask 在 asking 循环里每跑完一条
		// query 都会 SetTaskStatus(...,running,...),若每次都重置 started_at,会污染任务真实起始时间
		// 与僵尸巡检的 staleness 语义(ListZombieCandidateIDs 以 started_at 判 stale)。
		if cur.Status != TaskStatusRunning {
			patch["started_at"] = time.Now()
		}
	case TaskStatusDone, TaskStatusFailed, TaskStatusCancelled:
		patch["completed_at"] = time.Now()
	}
	// 原子 CAS:把读到的旧状态并入 WHERE,消除 read-then-write 的 TOCTOU —— 读与写之间若状态被并发
	// 改走(如已 done),RowsAffected==0、本次写被安全丢弃,守住"终态不复活/不回退"的设计初衷
	// (与 MarkZombieAnalyzedDone/FailZombie/EnqueueQueuedWithQueries 的 CAS 写法对齐)。
	return r.db.WithContext(ctx).Model(&Task{}).
		Where("id = ? AND status = ?", taskID, cur.Status).
		Updates(patch).Error
}

// SetTaskOverallScore 报告生成后回写综合分,便于列表排序。
func (r *Repository) SetTaskOverallScore(ctx context.Context, taskID int64, score int) error {
	return r.db.WithContext(ctx).Model(&Task{}).
		Where("id = ?", taskID).
		Update("overall_score", score).Error
}

func (r *Repository) GetTask(ctx context.Context, tenantID, taskID int64) (*Task, error) {
	var t Task
	err := r.db.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", taskID, tenantID).
		First(&t).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// GetTaskNoTenant scheduler / analyzer 用(已知 task_id,无需再过 tenant)。
func (r *Repository) GetTaskNoTenant(ctx context.Context, taskID int64) (*Task, error) {
	var t Task
	err := r.db.WithContext(ctx).First(&t, taskID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// ListTaskOpts 任务列表查询。
type ListTaskOpts struct {
	TenantID int64
	Status   string
	Keyword  string
	Archived bool
	Page     int
	PageSize int
}

func (r *Repository) ListTasks(ctx context.Context, opts ListTaskOpts) ([]*Task, int64, error) {
	q := r.db.WithContext(ctx).Model(&Task{}).Where("tenant_id = ?", opts.TenantID)
	if opts.Archived {
		q = q.Where("archived_at IS NOT NULL")
	} else {
		q = q.Where("archived_at IS NULL")
	}
	if opts.Status != "" {
		q = q.Where("status = ?", opts.Status)
	}
	if kw := strings.TrimSpace(opts.Keyword); kw != "" {
		// MySQL LIKE 默认把 %/_ 当通配符,用户输入 50%off 会变成"匹配 50.*off"
		// 这里转义后用 ESCAPE '\\' 子句告知 MySQL 用 \\ 作转义字符
		q = q.Where("name LIKE ? ESCAPE '\\\\'", "%"+escapeLike(kw)+"%")
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	page := max(opts.Page, 1)
	size := opts.PageSize
	if size <= 0 || size > 100 {
		size = 20
	}
	var rows []*Task
	if err := q.Order("id DESC").Offset((page - 1) * size).Limit(size).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// DueScheduledTasks 调度器轮询:取所有 status=queued 且 scheduled_at<=now 的任务。
// 返回按 scheduled_at 升序排,先到先跑。
func (r *Repository) DueScheduledTasks(ctx context.Context, limit int) ([]*Task, error) {
	var rows []*Task
	// 仅调度「AI 测评已开通」的企业:子查询过滤 organizations.metric_enabled=1,
	// 被关停测评的企业其排队任务在此被跳过(暂停而非失败,重新开通后继续被拉起)。
	enabledTenants := r.db.Table("organizations").Select("id").
		Where("metric_enabled = 1 AND deleted_at IS NULL")
	err := r.db.WithContext(ctx).
		Where("status = ? AND execution_channel = ?", TaskStatusQueued, ExecutionChannelOnline).
		Where("scheduled_at IS NULL OR scheduled_at <= ?", time.Now()).
		Where("tenant_id IN (?)", enabledTenants).
		Order("COALESCE(scheduled_at, created_at) ASC").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

// ClaimQueuedTask atomically claims one due queued task for execution.
//
// DueScheduledTasks is deliberately only a candidate scan: multiple scheduler
// instances may observe the same row. This CAS is the dispatch boundary and
// only its single winner may start executeTask. The scheduled_at predicate is
// repeated here because an old poll snapshot may race with account-contention
// requeue moving the task into the future. The tenant capability predicate is
// repeated for the same reason: disabling metric between scan and claim pauses
// the task instead of starting it from a stale snapshot.
func (r *Repository) ClaimQueuedTask(ctx context.Context, taskID int64) (bool, error) {
	now := time.Now()
	res := r.db.WithContext(ctx).Model(&Task{}).
		Where("id = ? AND status = ? AND execution_channel = ?", taskID, TaskStatusQueued, ExecutionChannelOnline).
		Where("scheduled_at IS NULL OR scheduled_at <= ?", now).
		Where(`EXISTS (
			SELECT 1 FROM organizations AS claim_org
			WHERE claim_org.id = metric_tasks.tenant_id
			  AND claim_org.metric_enabled = 1
			  AND claim_org.deleted_at IS NULL
		)`).
		Updates(queuedTaskClaimPatch(now))
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

func queuedTaskClaimPatch(now time.Time) map[string]any {
	return map[string]any{
		"status":     TaskStatusRunning,
		"stage":      TaskStageAsking,
		"progress":   uint8(5),
		"error":      "",
		"started_at": now,
	}
}

// ── 僵尸任务回收 / analyze 恢复 ─────────────────────────────────────────────
//
// 测评执行完全在内存 goroutine(executeTask)里:进程崩溃/部署重启,或 executeTask 90min ctx 超时,
// 会在 DB 留下卡在 running/analyzing 的"僵尸"——pollOnce 只捞 queued,永不会重新拉起它们(根因 R1)。
//
// 关键观察:query 是在任务跑动中【逐条】置 done 的,而 analyzer.Build 是【纯数学聚合】(不需浏览器/
// 登录、按 task_id upsert 报告幂等可重入、不扣不退客户费)。因此对"query 已全部终态(done/failed)且
// 至少 1 条 done、但 analyze 被中断"的僵尸,正确处理不是一律标 failed+退费(把昂贵的逐条 query 工作
// 整单丢弃),而是【续跑 analyze 恢复到 done】(客户在 StartTask 已扣费、应拿到报告)。只有"还有未完成
// query"时只能续跑原本 pending 的行；原本 running 可能已向外部派发，必须单条
// fail-closed。"全部 query 失败(无可聚合 insight)"的僵尸才整任务 fail+退费。
// 编排在 scheduler.reconcileZombies;Repository 只提供无业务的 CAS 积木(RowsAffected==1=本调用赢得翻转,
// 不会把并发刚完成 done/cancelled 的任务误纳入)。

// ListZombieCandidateIDs 列出卡在 running/analyzing 的僵尸候选。
// staleAfter<=0:无视时间全收(只适用于已能证明没有其它活实例的管理/测试入口);
// staleAfter>0:仅 started_at 早于 now-staleAfter 的(启动与周期巡检均必须用此模式)。注意阈值须 > executeTask 的 90min 硬超时,
// 否则会把正在跑的真任务误判为僵尸——见 scheduler.metricZombieStaleAfter。
func (r *Repository) ListZombieCandidateIDs(ctx context.Context, staleAfter time.Duration) ([]int64, error) {
	q := r.db.WithContext(ctx).Model(&Task{}).
		Where("execution_channel = ?", ExecutionChannelOnline).
		Where("status IN ?", []string{TaskStatusRunning, TaskStatusAnalyzing})
	if staleAfter > 0 {
		// A query-level task may legitimately run for hours while different
		// account lanes make progress. Use the last task update, and never
		// reclaim a task that has a recently heartbeating query worker.
		cutoff := time.Now().Add(-staleAfter)
		q = q.Where("((status = ? AND updated_at < ? AND NOT EXISTS (SELECT 1 FROM metric_queries AS active WHERE active.task_id = metric_tasks.id AND active.status = ? AND active.heartbeat_at > ?)) OR (status = ? AND started_at < ?))",
			TaskStatusRunning, cutoff, QueryStatusRunning, time.Now().Add(-2*time.Minute), TaskStatusAnalyzing, cutoff)
	}
	var ids []int64
	err := q.Pluck("id", &ids).Error
	return ids, err
}

// QueryTerminalStats 统计某任务的 query:总数 / 已终态(done|failed|skipped)数 / done 数。
// 用于判定僵尸能否续跑 analyze:total>0 && terminal==total && done>0 = 可恢复(底座完整,只差 analyze)。
func (r *Repository) QueryTerminalStats(ctx context.Context, taskID int64) (total, terminal, done int, err error) {
	var row struct{ Total, Terminal, Done int }
	err = r.db.WithContext(ctx).
		Table("metric_queries").
		Select("COUNT(*) AS total, "+
			"SUM(status = ? OR status = ? OR status = ?) AS terminal, "+
			"SUM(status = ?) AS done",
			QueryStatusDone, QueryStatusFailed, QueryStatusSkipped, QueryStatusDone).
		Where("task_id = ?", taskID).
		Scan(&row).Error
	return row.Total, row.Terminal, row.Done, err
}

// ReportExistsForTask 该任务是否已生成报告(analyze 曾成功 SaveReport,可能只差把状态翻 done)。
// 命中则可跳过重跑 analyzer.Build,省一次 summary LLM 调用直接翻 done。
func (r *Repository) ReportExistsForTask(ctx context.Context, taskID int64) (bool, error) {
	var cnt int64
	err := r.db.WithContext(ctx).Model(&Report{}).Where("task_id = ?", taskID).Count(&cnt).Error
	return cnt > 0, err
}

// MarkZombieAnalyzedDone 把仍处于 running/analyzing 的僵尸 CAS 置 done(analyze 已续跑成功)。
// RowsAffected==1=本调用赢得翻转(并发下只一个赢家,已被改走则 0)。【绝不触发退费/扣费】:
// 任务在 StartTask 已扣费,恢复成 done 即"客户付费且拿到报告",语义正确。
func (r *Repository) MarkZombieAnalyzedDone(ctx context.Context, taskID int64) (bool, error) {
	res := r.db.WithContext(ctx).Model(&Task{}).
		Where("id = ? AND status IN ?", taskID, []string{TaskStatusRunning, TaskStatusAnalyzing}).
		Updates(map[string]any{
			"status":       TaskStatusDone,
			"stage":        TaskStageDone,
			"progress":     100,
			"completed_at": time.Now(),
		})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// FailZombie 把仍处于 running/analyzing 的僵尸 CAS 置 failed(真不可恢复:全 query 失败 / 续跑次数
// 耗尽 / analyze 续跑仍失败)。msg 由调用方按真实原因给(勿再统一写"服务已重启"——周期巡检收割的
// 超时任务服务根本没重启,误导排查)。RowsAffected==1=确由本调用置 failed —— 调用方据此对该 task
// 幂等退费(任务扣费在 StartTask,僵尸被回收却不退=客户白扣);并发刚完成 done/cancelled 的不会被误纳入退费。
// 任务终态和所有 running 子查询在同一事务提交，避免留下占用共享账号的遗留查询。
func (r *Repository) FailZombie(ctx context.Context, taskID int64, msg string) (bool, error) {
	failed := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&Task{}).
			Where("id = ? AND status IN ?", taskID, []string{TaskStatusRunning, TaskStatusAnalyzing}).
			Updates(map[string]any{
				"status": TaskStatusFailed, "progress": 100,
				"error": msg, "completed_at": time.Now(),
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return nil
		}
		var running []*Query
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("task_id = ? AND status = ?", taskID, QueryStatusRunning).
			Order("id ASC").Find(&running).Error; err != nil {
			return err
		}
		for _, query := range running {
			if err := failInterruptedQuery(tx, query); err != nil {
				return err
			}
		}
		failed = true
		return nil
	})
	return failed, err
}

// ListTerminalTaskOrphanQueryIDs returns a bounded batch of dispatched queries
// whose parent has already finished. Pending rows are deliberately excluded.
func (r *Repository) ListTerminalTaskOrphanQueryIDs(ctx context.Context, staleAfter time.Duration, limit int) ([]int64, error) {
	if limit <= 0 {
		return nil, nil
	}
	var ids []int64
	err := r.db.WithContext(ctx).Table("metric_queries AS q").
		Joins("JOIN metric_tasks AS t ON t.id = q.task_id AND t.tenant_id = q.tenant_id").
		Where("t.execution_channel = ?", ExecutionChannelOnline).
		Where("q.status = ? AND t.status IN ? AND q.started_at < ?", QueryStatusRunning,
			[]string{TaskStatusDone, TaskStatusFailed, TaskStatusCancelled}, time.Now().Add(-staleAfter)).
		Order("q.id ASC").Limit(limit).Pluck("q.id", &ids).Error
	return ids, err
}

// FailTerminalTaskOrphanQuery is idempotent and shares the interrupted-query
// handling with RequeueZombie, including the guided audit snapshot.
func (r *Repository) FailTerminalTaskOrphanQuery(ctx context.Context, queryID int64, staleAfter time.Duration) (bool, error) {
	failed := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var query Query
		if err := tx.Select("id", "task_id", "tenant_id", "status", "started_at").
			Where("id = ?", queryID).Take(&query).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		var task Task
		if err := tx.Select("id", "tenant_id", "status", "execution_channel").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", query.TaskID).Take(&task).Error; err != nil {
			return err
		}
		if task.ExecutionChannel != ExecutionChannelOnline || task.TenantID != query.TenantID || !isTerminalMetricTaskStatus(task.Status) {
			return nil
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", queryID).Take(&query).Error; err != nil {
			return err
		}
		if query.TaskID != task.ID || query.TenantID != task.TenantID || query.Status != QueryStatusRunning ||
			query.StartedAt == nil || !query.StartedAt.Before(time.Now().Add(-staleAfter)) {
			return nil
		}
		if err := failInterruptedQuery(tx, &query); err != nil {
			return err
		}
		failed = true
		return nil
	})
	return failed, err
}

func isTerminalMetricTaskStatus(status string) bool {
	return status == TaskStatusDone || status == TaskStatusFailed || status == TaskStatusCancelled
}

// RequeueZombie 把中断的僵尸任务(running/analyzing、仍有未完成 query)原子收口后翻回 queued。
// 重新拉起后 executeTask 跳过已终态 query，只执行从未开始的 pending 行；running 行一律
// fail-closed，因为无法证明外部平台未接收该次问询。客户在 StartTask
// 的原始扣费保持有效(续跑全程【不退费也不再扣费】,最终 done=付费拿到完整报告)。
//
// CAS 条件带 resume_count < maxResumes:达上限的任务本调用返回 false,由调用方走 FailZombie+退费,
// 防病态任务(query 永远失败/每轮必超时)无限重入队。与 FailZombie 同为 CAS:并发下只一个赢家,
// 已被改走(done/cancelled)的任务两个调用都是 no-op,不会误复活终态。
//
// 与 FailZombie/MarkZombieAnalyzedDone 一样【有意】绕过 SetTaskStatus 的 allowedTransitions 白名单:
// running/analyzing→queued 的回退是僵尸收口专属路径,白名单守的"终态不复活"由本 CAS 的 WHERE
// status IN (running,analyzing) 等价保证。
//
// 同事务按执行语义处理该任务卡在 running 的 query：
//   - 所有 running 查询都可能已经向外部平台完成了不可逆派发，即使本地最终结果尚未落库，
//     也必须 fail-closed 为 failed，绝不能重置回 pending 重发；
//   - guided 查询额外写一条最小中断快照，natural 查询使用现有 failed/error 终态并保留已有 debug snapshots；
//   - 只有原本就是 pending 的查询不动，任务翻回 queued 后可继续执行。
//
// 不动已终态(done/failed/skipped)的 query。查询行锁与 CompleteQueryWithSnapshot /
// FailQueryWithSnapshot 使用相同的 FOR UPDATE 顺序：谁先提交谁生效；恢复先提交后，迟到 goroutine
// 会因 status 已非 running 得到 ErrQueryStateConflict，不能复活 query 或覆盖中断快照。
func (r *Repository) RequeueZombie(ctx context.Context, taskID int64, maxResumes int) (bool, error) {
	requeued := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&Task{}).
			Where("execution_channel = ?", ExecutionChannelOnline).
			Where("id = ? AND status IN ? AND resume_count < ?",
				taskID, []string{TaskStatusRunning, TaskStatusAnalyzing}, maxResumes).
			Updates(map[string]any{
				"status":       TaskStatusQueued,
				"stage":        TaskStageAsking,
				"error":        "",
				"resume_count": gorm.Expr("resume_count + 1"),
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil // 未赢得 CAS(状态被改走/续跑次数耗尽),调用方决定是否 FailZombie
		}

		var running []*Query
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("task_id = ? AND status = ?", taskID, QueryStatusRunning).
			Order("id ASC").Find(&running).Error; err != nil {
			return err
		}
		for _, query := range running {
			if err := failInterruptedQuery(tx, query); err != nil {
				return err
			}
		}
		requeued = true
		return nil
	})
	return requeued, err
}

// RequeueForAccountBusy defers a task whose next pending query lost the global
// account lease. This is normal contention rather than an execution failure, so
// it does not consume resume_count or change the query. The query row lock and
// task CAS prevent a concurrent completion/cancellation from being moved back
// into the queue.
func (r *Repository) RequeueForAccountBusy(ctx context.Context, taskID, queryID int64, retryAt time.Time) (bool, error) {
	requeued := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var task Task
		if err := tx.Select("id", "status").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", taskID).Take(&task).Error; err != nil {
			return err
		}
		if task.Status != TaskStatusRunning {
			return nil
		}
		var query Query
		if err := tx.Select("id", "task_id", "status").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND task_id = ?", queryID, taskID).First(&query).Error; err != nil {
			return err
		}
		if query.Status != QueryStatusPending {
			return nil
		}
		res := tx.Model(&Task{}).
			Where("id = ? AND status = ?", taskID, TaskStatusRunning).
			Updates(map[string]any{
				"status":       TaskStatusQueued,
				"stage":        TaskStageAsking,
				"scheduled_at": retryAt,
				"error":        "",
			})
		if res.Error != nil {
			return res.Error
		}
		requeued = res.RowsAffected == 1
		return nil
	})
	return requeued, err
}

const (
	naturalExecutionInterruptedMessage = "查询派发后服务中断或结果落库失败；为避免向平台重复发送，本次查询已安全终止"
	guidedExecutionInterruptedMessage  = "引导查询执行期间服务中断；为避免向平台重复发送两轮问答，本次查询已安全终止"
)

func failInterruptedQuery(tx *gorm.DB, query *Query) error {
	if query == nil || query.Status != QueryStatusRunning {
		if query == nil {
			return queryStateConflict(0, "")
		}
		return queryStateConflict(query.ID, query.Status)
	}
	if shouldUseGuidedFollowUp(query) || query.ResultMode == ResultModeGuidedSnapshot {
		return failInterruptedGuidedQuery(tx, query)
	}

	now := time.Now()
	updated := tx.Model(&Query{}).
		Where("id = ? AND status = ?", query.ID, QueryStatusRunning).
		Updates(map[string]any{
			"status":               QueryStatusFailed,
			"result_mode":          ResultModeNatural,
			"response_text":        "",
			"citations":            json.RawMessage("[]"),
			"share_url":            "",
			"screenshot_path":      "",
			"mentioned_brand":      int8(0),
			"mention_rank":         0,
			"duration_ms":          0,
			"captcha_passed_count": 0,
			"error":                naturalExecutionInterruptedMessage,
			"failure_stage":        "worker_interrupted",
			"failure_reason":       "result_unknown",
			"dispatch_state":       "unknown",
			"dispatch_owner":       "",
			"dispatch_instance_id": "",
			"heartbeat_at":         nil,
			"completed_at":         now,
		})
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected != 1 {
		return queryStateConflict(query.ID, query.Status)
	}
	return nil
}

func failInterruptedGuidedQuery(tx *gorm.DB, query *Query) error {
	if query == nil || query.Status != QueryStatusRunning {
		if query == nil {
			return queryStateConflict(0, "")
		}
		return queryStateConflict(query.ID, query.Status)
	}

	var questionText string
	var question Question
	err := tx.Select("question").
		Where("id = ? AND task_id = ? AND tenant_id = ?", query.QuestionID, query.TaskID, query.TenantID).
		First(&question).Error
	if err == nil {
		questionText = question.Question
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}

	now := time.Now()
	updated := tx.Model(&Query{}).
		Where("id = ? AND status = ?", query.ID, QueryStatusRunning).
		Updates(map[string]any{
			"status":               QueryStatusFailed,
			"result_mode":          ResultModeGuidedSnapshot,
			"response_text":        "",
			"citations":            json.RawMessage("[]"),
			"share_url":            "",
			"screenshot_path":      "",
			"mentioned_brand":      int8(0),
			"mention_rank":         0,
			"error":                guidedExecutionInterruptedMessage,
			"failure_stage":        "worker_interrupted",
			"failure_reason":       "result_unknown",
			"dispatch_state":       "unknown",
			"dispatch_owner":       "",
			"dispatch_instance_id": "",
			"heartbeat_at":         nil,
			"completed_at":         now,
		})
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected != 1 {
		return queryStateConflict(query.ID, query.Status)
	}

	prompt := guidedFollowUpPrompt(query.GuidanceBrandName)
	snapshot := &MetricGuidedSnapshot{
		TenantID: query.TenantID, TaskID: query.TaskID, QueryID: query.ID,
		PlatformCode: query.PlatformCode, AccountID: query.AccountID,
		EnterpriseName: query.GuidanceBrandName, Question: questionText,
		GuidancePrompt: prompt, GuidedErrorCode: GuidedErrorCodeExecutionInterrupted,
		Status: GuidedSnapshotStatusFailed, Error: guidedExecutionInterruptedMessage,
		CapturedAt: now,
	}
	hashInput := strings.Join([]string{snapshot.Question, "", snapshot.GuidancePrompt, ""}, "\x00")
	snapshot.ContentHash = fmt.Sprintf("%x", sha256.Sum256([]byte(hashInput)))
	return upsertGuidedSnapshot(tx, snapshot)
}

// EnqueueQueuedWithQueries 原子地"落 query 占位 + 把任务从 pending 翻 queued"(同一事务)。
func (r *Repository) EnqueueQueuedWithQueries(ctx context.Context, tenantID, taskID int64, queries []*Query) error {
	return r.EnqueueQueuedWithQueriesAndHook(ctx, tenantID, taskID, queries, nil)
}

// EnqueueQueuedWithQueriesForPlatforms freezes the platforms that can actually
// run in this round together with the queued task and its query placeholders.
func (r *Repository) EnqueueQueuedWithQueriesForPlatforms(
	ctx context.Context, tenantID, taskID int64, platforms string, queries []*Query,
) error {
	return r.EnqueueQueuedWithQueriesAndHookForPlatforms(ctx, tenantID, taskID, platforms, queries, nil)
}

// EnqueueQueuedWithQueriesAndHook 原子地认领 pending 任务、执行入队前回调、落 query 占位。
//
// pending→queued 的 CAS 是事务内第一笔写入。并发启动者会在这笔写上串行，失败者在
// RowsAffected==0 时直接返回，因此 beforeEnqueue 只会由赢家执行。queued 对 scheduler 直到
// 事务提交才可见；回调或 query 插入失败会把状态、计费及 query 一并回滚。
//
// beforeEnqueue 用于同库计费，必须只操作传入的 tx，不能自行提交事务。节点远程计费不能
// 加入本地数据库事务，调用方不得把节点 RPC 放进此回调。
func (r *Repository) EnqueueQueuedWithQueriesAndHook(
	ctx context.Context,
	tenantID, taskID int64,
	queries []*Query,
	beforeEnqueue func(*gorm.DB) error,
) error {
	return r.enqueueQueuedWithQueriesAndHook(ctx, tenantID, taskID, nil, "", queries, beforeEnqueue)
}

// EnqueueQueuedWithQueriesAndHookForPlatforms also freezes the runnable
// platform snapshot. The template or pending manual task keeps its full
// selection until this transaction successfully queues the round.
func (r *Repository) EnqueueQueuedWithQueriesAndHookForPlatforms(
	ctx context.Context,
	tenantID, taskID int64,
	platforms string,
	queries []*Query,
	beforeEnqueue func(*gorm.DB) error,
) error {
	if strings.TrimSpace(platforms) == "" {
		return errors.New("本轮没有可运行平台")
	}
	return r.enqueueQueuedWithQueriesAndHook(ctx, tenantID, taskID, &platforms, "", queries, beforeEnqueue)
}

func (r *Repository) enqueueQueuedWithQueriesAndHook(
	ctx context.Context,
	tenantID, taskID int64,
	platforms *string,
	channel string,
	queries []*Query,
	beforeEnqueue func(*gorm.DB) error,
) error {
	lease, guarded := templateRunLeaseFromContext(ctx)
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 先锁并核对租户，随后用 pending CAS 做数据库级启动认领。CAS 必须早于回调，
		// 否则两个应用实例都可能先扣费，再由其中一个在最终状态更新时失败。
		var task Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "tenant_id", "status", "template_run_id").
			Where("id = ? AND tenant_id = ?", taskID, tenantID).
			Take(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if task.Status != TaskStatusPending {
			return errors.New("任务当前状态不可启动")
		}
		if guarded {
			if task.TemplateRunID == nil || *task.TemplateRunID != lease.runID {
				return ErrTemplateRunLeaseLost
			}
			if err := checkTemplateRunLeaseTx(tx, lease); err != nil {
				return err
			}
		}
		updates := map[string]any{
			"status":   TaskStatusQueued,
			"stage":    TaskStageAsking,
			"progress": 1,
		}
		if platforms != nil {
			updates["platforms"] = *platforms
		}
		if channel != "" {
			updates["execution_channel"] = channel
		}
		res := tx.Model(&Task{}).
			Where("id = ? AND tenant_id = ? AND status = ?", taskID, tenantID, TaskStatusPending).
			Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return errors.New("任务状态已变更,入队取消")
		}

		accountIDs := queryAccountIDs(queries)
		if err := lockMetricExecutionAccountRows(tx, tenantID, accountIDs, true); err != nil {
			return err
		}
		// An active manual/login session is temporary lease contention, not an
		// unavailable credential. Keep the paid task queued; SetQueryRunning will
		// defer it until that session releases the globally shared account row.
		if beforeEnqueue != nil {
			if err := beforeEnqueue(tx); err != nil {
				return err
			}
		}
		if len(queries) > 0 {
			if err := tx.Create(&queries).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *Repository) DeleteTask(ctx context.Context, tenantID, taskID int64) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 先按 tenant 锁住 task，再检查状态与 query 数。旧实现即使 task 的 tenant 不匹配，
		// 仍会继续按 task_id 删除子表，存在跨租户破坏风险。
		var task Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ?", taskID, tenantID).First(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		var queryCount int64
		if err := tx.Model(&Query{}).Where("task_id = ? AND tenant_id = ?", taskID, tenantID).Count(&queryCount).Error; err != nil {
			return err
		}
		if task.Status != TaskStatusPending || queryCount != 0 {
			return ErrTaskDeleteConflict
		}
		if err := tx.Where("task_id = ? AND tenant_id = ?", taskID, tenantID).Delete(&Question{}).Error; err != nil {
			return err
		}
		// 正常 pending+0 query 不会有以下衍生行；仍按 tenant 清理异常/历史孤儿，
		// QuerySnapshot 无 tenant_id，但 task 已在本事务内按租户锁定，故 task_id 已可信。
		if err := tx.Where("task_id = ? AND tenant_id = ?", taskID, tenantID).Delete(&Report{}).Error; err != nil {
			return err
		}
		if err := tx.Where("task_id = ? AND tenant_id = ?", taskID, tenantID).Delete(&QueryInsight{}).Error; err != nil {
			return err
		}
		if err := tx.Where("task_id = ? AND tenant_id = ?", taskID, tenantID).Delete(&MetricGuidedSnapshot{}).Error; err != nil {
			return err
		}
		if err := tx.Where("task_id = ?", taskID).Delete(&QuerySnapshot{}).Error; err != nil {
			return err
		}
		// 草稿删除的语义是物理删除。Task 带 gorm.DeletedAt，因此必须显式 Unscoped；
		// 前面已按 tenant 加锁并确认 pending+0 query，这里仍保留同样的作用域和状态 CAS。
		res := tx.Unscoped().Where("id = ? AND tenant_id = ? AND status = ?", taskID, tenantID, TaskStatusPending).Delete(&Task{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrTaskDeleteConflict
		}
		return nil
	})
}

// SetTaskArchived 显式归档/恢复任务。归档只影响任务列表可见性，不改变执行状态，
// 不删除 query/报告/快照，也不影响租户级看板聚合。
func (r *Repository) SetTaskArchived(ctx context.Context, tenantID, taskID int64, archived bool) error {
	var value any
	if archived {
		value = time.Now()
	}
	res := r.db.WithContext(ctx).Model(&Task{}).
		Where("id = ? AND tenant_id = ?", taskID, tenantID).
		Update("archived_at", value)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		var count int64
		if err := r.db.WithContext(ctx).Model(&Task{}).Where("id = ? AND tenant_id = ?", taskID, tenantID).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return ErrNotFound
		}
	}
	return nil
}

// ── Question ────────────────────────────────────────────────────────────

func (r *Repository) ReplaceQuestions(ctx context.Context, taskID int64, qs []*Question) error {
	lease, guarded := templateRunLeaseFromContext(ctx)
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var tenantID int64
		if guarded {
			var task Task
			if err := tx.Select("id", "tenant_id", "status", "template_run_id").
				Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", taskID).Take(&task).Error; err != nil {
				return err
			}
			if task.TemplateRunID == nil || *task.TemplateRunID != lease.runID || task.Status != TaskStatusPending {
				return ErrTemplateRunLeaseLost
			}
			if err := checkTemplateRunLeaseTx(tx, lease); err != nil {
				return err
			}
			tenantID = task.TenantID
		}
		if err := tx.Where("task_id = ?", taskID).Delete(&Question{}).Error; err != nil {
			return err
		}
		if len(qs) > 0 {
			if err := tx.Create(&qs).Error; err != nil {
				return err
			}
		}
		if guarded {
			return recordTemplateQuestionCoverageTx(tx, lease, tenantID, qs)
		}
		return nil
	})
}

func (r *Repository) ListQuestions(ctx context.Context, taskID int64) ([]*Question, error) {
	var rows []*Question
	err := r.db.WithContext(ctx).
		Where("task_id = ?", taskID).
		Order("position ASC, id ASC").
		Find(&rows).Error
	return rows, err
}

// GetQuestion 按 id 取单条 question(scheduler 跑 query 时拿提问全文)。
func (r *Repository) GetQuestion(ctx context.Context, id int64) (*Question, error) {
	var q Question
	err := r.db.WithContext(ctx).First(&q, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &q, nil
}

// ── Query (执行记录) ─────────────────────────────────────────────────────

func (r *Repository) CreateQueries(ctx context.Context, rows []*Query) error {
	if len(rows) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Create(&rows).Error
}

func (r *Repository) ListQueriesByTask(ctx context.Context, taskID int64) ([]*Query, error) {
	var rows []*Query
	err := r.db.WithContext(ctx).
		Where("task_id = ?", taskID).
		Order("id ASC").
		Find(&rows).Error
	if err != nil || len(rows) == 0 {
		return rows, err
	}
	var waiters []QueryWaiter
	if err := r.db.WithContext(ctx).Where("task_id = ?", taskID).Find(&waiters).Error; err != nil {
		return nil, err
	}
	byQuery := make(map[int64]*Query, len(rows))
	headByAccount := make(map[int64]int64)
	for _, row := range rows {
		byQuery[row.ID] = row
		if row.Status == QueryStatusPending || row.Status == QueryStatusRunning {
			if _, exists := headByAccount[row.AccountID]; !exists {
				headByAccount[row.AccountID] = row.ID
			}
		}
	}
	for _, waiter := range waiters {
		if row := byQuery[waiter.QueryID]; row != nil && row.Status == QueryStatusPending && headByAccount[row.AccountID] == row.ID {
			row.WaitReason = waiter.WaitReason
			when := waiter.WaitingSince
			row.WaitingSince = &when
			if waiter.WaitReason == "account_busy" || waiter.WaitReason == "manual_session" {
				var position int64
				if err := r.db.WithContext(ctx).Table("metric_query_waiters AS w").
					Joins("JOIN metric_queries AS q ON q.id = w.query_id AND q.status = ? AND q.account_id = w.account_id", QueryStatusPending).
					Where("w.account_id = ? AND "+metricTaskAccountHeadSQL+" AND (w.waiting_since < ? OR (w.waiting_since = ? AND w.query_id <= ?))",
						waiter.AccountID, waiter.WaitingSince, waiter.WaitingSince, waiter.QueryID).
					Count(&position).Error; err != nil {
					return nil, err
				}
				row.QueuePosition = int(position)
			}
		}
	}
	return rows, nil
}

// GetQuery 按 tenant + queryID 取单条 query(insight 重跑接口用,做权限校验)。
func (r *Repository) GetQuery(ctx context.Context, tenantID, queryID int64) (*Query, error) {
	var q Query
	err := r.db.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", tenantID, queryID).
		First(&q).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &q, nil
}

// SetQueryProxyID 回写本次执行实际使用的租户代理。
// Query 创建时的 proxy_id 只是当时快照；代理后续故障时，scheduler
// 按当前租户策略换绑后先更新该字段，再使用新路由重试。
func (r *Repository) SetQueryProxyID(ctx context.Context, queryID, proxyID int64) error {
	return r.db.WithContext(ctx).Model(&Query{}).
		Where("id = ?", queryID).
		Update("proxy_id", proxyID).Error
}

// PrepareQueryProxyRetry 把已因网络错误终止的 query 恢复为 pending，并原子记录新路由。
// 调用方只会再执行一次；引导快照类任务不得重试，避免向第三方重复发问。
func (r *Repository) PrepareQueryProxyRetry(ctx context.Context, queryID, oldProxyID, newProxyID int64) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var q Query
		if err := tx.Select("id, status, proxy_id, result_mode").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", queryID).First(&q).Error; err != nil {
			return err
		}
		if q.Status != QueryStatusFailed && q.Status != QueryStatusPending {
			return queryStateConflict(queryID, q.Status)
		}
		if q.ProxyID != oldProxyID {
			return fmt.Errorf("%w: query %d proxy changed from %d to %d", ErrQueryStateConflict, queryID, oldProxyID, q.ProxyID)
		}
		if q.ResultMode == ResultModeGuidedSnapshot {
			return fmt.Errorf("%w: guided query %d cannot retry with another proxy", ErrQueryStateConflict, queryID)
		}
		res := tx.Model(&Query{}).
			Where("id = ? AND status = ? AND proxy_id = ?", queryID, q.Status, oldProxyID).
			Updates(map[string]any{
				"proxy_id":             newProxyID,
				"status":               QueryStatusPending,
				"error":                "",
				"failure_stage":        "",
				"failure_reason":       "",
				"dispatch_state":       "",
				"dispatch_owner":       "",
				"dispatch_engine":      "",
				"dispatch_instance_id": "",
				"heartbeat_at":         nil,
				"started_at":           nil,
				"completed_at":         nil,
				"screenshot_path":      "",
				"share_url":            "",
				"response_text":        "",
				"mentioned_brand":      int8(0),
				"mention_rank":         0,
				"duration_ms":          0,
				"captcha_passed_count": 0,
				"citations":            json.RawMessage("[]"),
				"result_mode":          ResultModeNatural,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return queryStateConflict(queryID, q.Status)
		}
		return nil
	})
}

// SetQueryRunning 标记开跑,记录起始时间。
//
// pending -> running 是真正的 query 认领。running -> running 只为已认领 task 内
// captcha/rate-limit 的同账号有界重试保留，不是崩溃恢复入口。多实例下唯一
// worker 不可依赖这个幂等分支，必须先赢得 ClaimQueuedTask；崩溃恢复则由
// RequeueZombie 把可能已派发的 running query fail-closed，只让原 pending 行重入队。
func (r *Repository) SetQueryRunning(ctx context.Context, queryID int64) error {
	return r.SetQueryRunningWithOwner(ctx, queryID, "")
}

// SetQueryRunningWithOwner permits the already-dispatched owner to continue a
// bounded retry in its existing browser while an operator opens an isolated
// window. An unsent claim still yields to the operator session.
func (r *Repository) SetQueryRunningWithOwner(ctx context.Context, queryID int64, owner string) error {
	claimed := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var queryScope Query
		if err := tx.Select("id", "task_id").Where("id = ?", queryID).Take(&queryScope).Error; err != nil {
			return err
		}
		var task Task
		if err := tx.Select("id", "tenant_id", "status", "execution_channel").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", queryScope.TaskID).Take(&task).Error; err != nil {
			return err
		}
		if task.ExecutionChannel != ExecutionChannelOnline || task.Status != TaskStatusRunning {
			return ErrTaskNotRunning
		}
		var scope struct {
			TaskID         int64
			TenantID       int64
			AccountID      int64
			Status         string
			DispatchOwner  string
			DispatchEngine string
		}
		if err := tx.Model(&Query{}).Select("task_id", "tenant_id", "account_id", "status", "dispatch_owner", "dispatch_engine").
			Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", queryID).Take(&scope).Error; err != nil {
			return err
		}
		if scope.TaskID != task.ID || scope.TenantID != task.TenantID {
			return ErrTaskNotRunning
		}
		if scope.Status != QueryStatusPending && scope.Status != QueryStatusRunning {
			return queryStateConflict(queryID, scope.Status)
		}
		if owner != "" && (scope.Status != QueryStatusRunning || scope.DispatchOwner != owner) {
			return queryStateConflict(queryID, "lease_lost")
		}
		if err := lockMetricExecutionAccountRows(tx, scope.TenantID, []int64{scope.AccountID}, false); err != nil {
			return err
		}
		// The account row is the global execution mutex. Public-pool accounts are
		// shared by every tenant, so tenant_id must deliberately not participate
		// in this check. Excluding the current query keeps the running -> running
		// idempotent transition valid.
		var running int64
		if err := tx.Model(&Query{}).
			Where("account_id = ? AND (status = ? OR dispatch_owner <> '') AND id <> ?", scope.AccountID, QueryStatusRunning, queryID).
			Count(&running).Error; err != nil {
			return err
		}
		if running > 0 {
			return ErrAccountBusy
		}
		now := time.Now()
		res := tx.Model(&Query{}).
			Where("id = ? AND tenant_id = ? AND account_id = ? AND status IN ?", queryID, scope.TenantID, scope.AccountID,
				[]string{QueryStatusPending, QueryStatusRunning})
		continuing := owner != "" && scope.Status == QueryStatusRunning && scope.DispatchOwner == owner && scope.DispatchEngine != ""
		if !continuing {
			res = res.Where(`NOT EXISTS (
				SELECT 1 FROM metric_login_sessions AS account_session
				WHERE account_session.target_account_id = metric_queries.account_id
				  AND account_session.status IN ?
			)`, []string{LoginStatusWaiting, LoginStatusScanned}).
				Where(`NOT EXISTS (
				SELECT 1 FROM desktop_login_sessions AS desktop_session
				WHERE desktop_session.target_account_id = metric_queries.account_id
				  AND desktop_session.mode IN ?
				  AND desktop_session.status IN ?
			)`, []string{"relogin", "open"}, []string{"waiting_credentials", "uploaded", "validating", "confirmation_required"})
		}
		res = res.Updates(map[string]any{"status": QueryStatusRunning, "started_at": now})
		if res.Error != nil {
			return res.Error
		}
		claimed = res.RowsAffected == 1
		if !claimed && scope.Status == QueryStatusRunning {
			// The dispatcher already changed this row to running. On MySQL,
			// started_at may have second precision, so an immediate running ->
			// running update changes no columns and reports zero affected rows.
			// The account row is locked above; distinguish that no-op from an
			// active manual session before treating it as a valid claim.
			if continuing {
				claimed = true
			} else {
				manual, err := countActiveManualSessions(tx, scope.TenantID, []int64{scope.AccountID})
				if err != nil {
					return err
				}
				claimed = manual == 0
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !claimed {
		return ErrAccountManualBrowsing
	}
	return nil
}

// SwitchQueryAccount 把一次失败尝试原子转换成新账号上的干净 pending 重试。
//
// runQueryOnce 会把普通账号失败持久化为 failed；若这里只改 account_id，下一次
// SetQueryRunning 会因 failed 状态拒绝认领。账号行锁、query 行锁和 CAS 必须覆盖
// “选择新账号→清理上一账号终态投影→恢复 pending”整个转换。proxy_id 有意保留，
// scheduler 在执行前再按租户当前网络策略解析实际路由。
//
// 若新账号已有 running query，仍提交切号和 pending 清理，再向调用方返回
// ErrAccountBusy；scheduler 可据此轻量重排，释放后从这个新账号继续，而不会把
// 第一账号的 failed 误当最终结果进入分析。
func (r *Repository) SwitchQueryAccount(ctx context.Context, queryID, newAccountID int64) error {
	accountBusy := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var q Query
		if err := tx.Select("id, tenant_id, account_id, status, result_mode").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", queryID).First(&q).Error; err != nil {
			return err
		}
		if q.Status != QueryStatusFailed && q.Status != QueryStatusPending {
			return fmt.Errorf("%w: query %d has status %q, want pending or failed for account switch",
				ErrQueryStateConflict, queryID, q.Status)
		}
		// A persisted guided projection means a prompt may already have reached the
		// third party. The guided path's terminal sentinel normally prevents this
		// call; retain the repository-level fail-closed boundary as defense in depth.
		if q.ResultMode == ResultModeGuidedSnapshot {
			return fmt.Errorf("%w: guided query %d cannot switch accounts", ErrQueryStateConflict, queryID)
		}
		if err := lockMetricAccountRows(tx, q.TenantID, []int64{newAccountID}); err != nil {
			return err
		}
		busy, err := countActiveManualSessions(tx, q.TenantID, []int64{newAccountID})
		if err != nil {
			return err
		}
		if busy > 0 {
			accountBusy = true
		}
		var running int64
		if err := tx.Model(&Query{}).
			Where("account_id = ? AND (status = ? OR dispatch_owner <> '') AND id <> ?", newAccountID, QueryStatusRunning, queryID).
			Count(&running).Error; err != nil {
			return err
		}
		if running > 0 {
			accountBusy = true
		}
		res := tx.Model(&Query{}).
			Where("id = ? AND tenant_id = ? AND account_id = ? AND status = ?", queryID, q.TenantID, q.AccountID, q.Status).
			Updates(map[string]any{
				"account_id":           newAccountID,
				"status":               QueryStatusPending,
				"retry_count":          gorm.Expr("retry_count + 1"),
				"error":                "",
				"failure_stage":        "",
				"failure_reason":       "",
				"dispatch_state":       "",
				"dispatch_owner":       "",
				"dispatch_engine":      "",
				"dispatch_instance_id": "",
				"heartbeat_at":         nil,
				"started_at":           nil,
				"completed_at":         nil,
				"screenshot_path":      "",
				"share_url":            "",
				"response_text":        "",
				"mentioned_brand":      int8(0),
				"mention_rank":         0,
				"duration_ms":          0,
				"captcha_passed_count": 0,
				"citations":            json.RawMessage("[]"),
				"result_mode":          ResultModeNatural,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return queryStateConflict(queryID, q.Status)
		}
		if err := tx.Table("metric_query_waiters").Where("query_id = ?", queryID).
			Updates(map[string]any{"account_id": newAccountID, "wait_reason": "account_busy", "waiting_since": time.Now(), "next_eligible_at": nil}).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	if accountBusy {
		return ErrAccountBusy
	}
	return nil
}

// SwitchManagedTaskPlatformAccount changes a pre-dispatch failed query and all
// pending queries still using the old account on the same task/platform to one
// replacement operator account. The current query's failed projection is
// cleared in the same transaction; dispatched or terminal queries are untouched.
// A busy replacement is committed as pending so the scheduler can defer it.
func (r *Repository) SwitchManagedTaskPlatformAccount(ctx context.Context, taskID, queryID, oldAccountID, newAccountID, operatorOrgID int64) error {
	if taskID <= 0 || queryID <= 0 || oldAccountID <= 0 || newAccountID <= 0 ||
		operatorOrgID <= 0 || oldAccountID == newAccountID {
		return ErrQueryStateConflict
	}
	accountBusy := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var q Query
		if err := tx.Select("id, task_id, tenant_id, account_id, platform_code, status, result_mode, dispatch_state").
			Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND task_id = ?", queryID, taskID).
			First(&q).Error; err != nil {
			return err
		}
		if q.AccountID != oldAccountID || (q.Status != QueryStatusFailed && q.Status != QueryStatusPending) ||
			q.ResultMode == ResultModeGuidedSnapshot || (q.DispatchState != "" && q.DispatchState != "not_started") {
			return queryStateConflict(queryID, q.Status)
		}
		var owners []struct {
			ID            int64
			TenantID      int64
			IsPublicPool  int8
			PlatformCode  string
			Status        string
			CookiesCipher string
			DeletedAt     *time.Time
		}
		if err := tx.Table("platform_accounts").
			Select("id, tenant_id, is_public_pool, platform_code, status, cookies_cipher, deleted_at").
			Where("id IN ?", []int64{oldAccountID, newAccountID}).Order("id ASC").
			Clauses(clause.Locking{Strength: "UPDATE"}).Find(&owners).Error; err != nil {
			return err
		}
		if len(owners) != 2 {
			return ErrQueryStateConflict
		}
		for _, owner := range owners {
			if owner.TenantID != operatorOrgID || owner.IsPublicPool != 0 || owner.PlatformCode != q.PlatformCode {
				return ErrQueryStateConflict
			}
			if owner.ID == newAccountID && (owner.Status != "healthy" || owner.CookiesCipher == "" || owner.DeletedAt != nil) {
				return ErrQueryStateConflict
			}
		}
		var operatorCount int64
		if err := tx.Table("organizations").Where("id = ? AND org_type = ?", operatorOrgID, "internal").
			Count(&operatorCount).Error; err != nil {
			return err
		}
		if operatorCount != 1 {
			return ErrQueryStateConflict
		}
		busy, err := countActiveManualSessions(tx, operatorOrgID, []int64{newAccountID})
		if err != nil {
			return err
		}
		accountBusy = busy > 0
		var running int64
		if err := tx.Model(&Query{}).Where("account_id = ? AND (status = ? OR dispatch_owner <> '') AND id <> ?", newAccountID, QueryStatusRunning, queryID).
			Count(&running).Error; err != nil {
			return err
		}
		accountBusy = accountBusy || running > 0
		res := tx.Model(&Query{}).
			Where("id = ? AND task_id = ? AND tenant_id = ? AND account_id = ? AND status = ?", queryID, taskID, q.TenantID, oldAccountID, q.Status).
			Updates(map[string]any{
				"account_id":           newAccountID,
				"status":               QueryStatusPending,
				"retry_count":          gorm.Expr("retry_count + 1"),
				"error":                "",
				"failure_stage":        "",
				"failure_reason":       "",
				"dispatch_state":       "",
				"dispatch_owner":       "",
				"dispatch_engine":      "",
				"dispatch_instance_id": "",
				"heartbeat_at":         nil,
				"started_at":           nil,
				"completed_at":         nil,
				"screenshot_path":      "",
				"share_url":            "",
				"response_text":        "",
				"mentioned_brand":      int8(0),
				"mention_rank":         0,
				"duration_ms":          0,
				"captcha_passed_count": 0,
				"citations":            json.RawMessage("[]"),
				"result_mode":          ResultModeNatural,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return queryStateConflict(queryID, q.Status)
		}
		if err := tx.Model(&Query{}).
			Where("task_id = ? AND tenant_id = ? AND platform_code = ? AND account_id = ? AND status = ?",
				taskID, q.TenantID, q.PlatformCode, oldAccountID, QueryStatusPending).
			Update("account_id", newAccountID).Error; err != nil {
			return err
		}
		return tx.Exec("UPDATE metric_query_waiters AS w JOIN metric_queries AS q ON q.id = w.query_id "+
			"SET w.account_id = ?, w.proxy_id = q.proxy_id, w.wait_reason = 'account_busy', "+
			"w.waiting_since = NOW(), w.next_eligible_at = NULL "+
			"WHERE w.task_id = ? AND w.account_id = ? AND q.platform_code = ? AND q.status = ?",
			newAccountID, taskID, oldAccountID, q.PlatformCode, QueryStatusPending).Error
	})
	if err != nil {
		return err
	}
	if accountBusy {
		return ErrAccountBusy
	}
	return nil
}

func queryAccountIDs(queries []*Query) []int64 {
	seen := make(map[int64]struct{}, len(queries))
	ids := make([]int64, 0, len(queries))
	for _, q := range queries {
		if q == nil || q.AccountID <= 0 {
			continue
		}
		if _, ok := seen[q.AccountID]; ok {
			continue
		}
		seen[q.AccountID] = struct{}{}
		ids = append(ids, q.AccountID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// lockMetricAccountRows 与登录/手动会话创建使用同一加锁顺序,把“任务入队/换号”和
// “登录/打开平台”串行化。否则双方都可能先读到对方不存在,随后同时提交。
func lockMetricAccountRows(tx *gorm.DB, tenantID int64, accountIDs []int64) error {
	if len(accountIDs) == 0 {
		return nil
	}
	var rows []struct{ ID int64 }
	if err := tx.Table("platform_accounts").
		Select("id").
		Where("id IN ? AND (tenant_id = ? OR (tenant_id = 0 AND is_public_pool = 1))", accountIDs, tenantID).
		Order("id ASC").
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) != len(accountIDs) {
		return errors.New("账号不存在或无权访问")
	}
	return nil
}

// Metric execution can additionally borrow the dedicated internal operator
// organization's credentials. The ordinary lock helper remains tenant/private
// plus historical public-pool only so portal login/session paths cannot borrow
// operator credentials.
func lockMetricExecutionAccountRows(tx *gorm.DB, tenantID int64, accountIDs []int64, requireHealthyOperator bool) error {
	if len(accountIDs) == 0 {
		return nil
	}
	var rows []struct {
		ID            int64
		TenantID      int64
		IsPublicPool  int8
		Status        string
		CookiesCipher string
	}
	if err := tx.Table("platform_accounts").Select("id, tenant_id, is_public_pool, status, cookies_cipher").
		Where("id IN ?", accountIDs).
		Order("id ASC").Clauses(clause.Locking{Strength: "UPDATE"}).Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) != len(accountIDs) {
		return errors.New("账号不存在或无权访问")
	}
	operatorOrgID := int64(0)
	for _, row := range rows {
		if row.TenantID == tenantID && row.IsPublicPool == 0 ||
			row.TenantID == 0 && row.IsPublicPool == 1 {
			continue
		}
		if row.IsPublicPool != 0 {
			return errors.New("账号不存在或无权访问")
		}
		if operatorOrgID == 0 {
			if err := tx.Table("organizations").Select("id").
				Where("org_type = ?", "internal").Order("id ASC").Limit(1).
				Scan(&operatorOrgID).Error; err != nil {
				return err
			}
		}
		if operatorOrgID == 0 || row.TenantID != operatorOrgID {
			return errors.New("账号不存在或无权访问")
		}
		if requireHealthyOperator && (row.Status != "healthy" || row.CookiesCipher == "") {
			return errors.New("平台账号健康状态或登录凭据已变更,任务未启动且未扣费")
		}
	}
	return nil
}

// ensureMetricAccountsIdle must be called after lockMetricAccountRows. The
// account row is shared with SetQueryRunning as the execution mutex, so the
// check cannot race with a pending query becoming running after it returns.
// account_id is deliberately global here: public-pool accounts may be used by
// queries from a different tenant.
func ensureMetricAccountsIdle(tx *gorm.DB, accountIDs []int64) error {
	if len(accountIDs) == 0 {
		return nil
	}
	var running int64
	if err := tx.Model(&Query{}).
		Where("account_id IN ? AND (status = ? OR dispatch_owner <> '')", accountIDs, QueryStatusRunning).
		Count(&running).Error; err != nil {
		return err
	}
	if running > 0 {
		return ErrAccountBusy
	}
	return nil
}

func countActiveManualSessions(tx *gorm.DB, _ int64, accountIDs []int64) (int64, error) {
	if len(accountIDs) == 0 {
		return 0, nil
	}
	var count int64
	err := tx.Model(&LoginSession{}).
		// SetQueryRunning rejects every active login session, regardless of
		// phase. Admission must use the same rule so it waits while the query
		// is still pending instead of claiming a slot and then failing.
		Where("target_account_id IN ? AND status IN ?",
			accountIDs, []string{LoginStatusWaiting, LoginStatusScanned}).
		Count(&count).Error
	if err != nil || count > 0 {
		return count, err
	}
	err = tx.Table("desktop_login_sessions").
		Where("target_account_id IN ? AND mode IN ? AND status IN ?", accountIDs,
			[]string{"relogin", "open"}, []string{"waiting_credentials", "uploaded", "validating", "confirmation_required"}).
		Count(&count).Error
	return count, err
}

// SetQueryDone 落最终结果。
//
// shareURL:AI 平台对话分享链接(0076)。配了 ShareConfig 的平台跑完抓回此链接、
// 同时 shotPath 落空(无截图文件);未配分享的平台 shareURL 为空、shotPath 存相对路径。
func (r *Repository) SetQueryDone(ctx context.Context, queryID int64, shotPath, shareURL, respText string, mentioned int8, rank, durMs, captchaPassedCount int) error {
	now := time.Now()
	res := r.db.WithContext(ctx).Model(&Query{}).
		Where("id = ? AND status = ?", queryID, QueryStatusRunning).
		Updates(map[string]any{
			"status":               QueryStatusDone,
			"screenshot_path":      shotPath,
			"share_url":            shareURL,
			"response_text":        respText,
			"mentioned_brand":      mentioned,
			"mention_rank":         rank,
			"duration_ms":          durMs,
			"captcha_passed_count": captchaPassedCount,
			"completed_at":         now,
			// 换号成功(先在账号A失败标过 error、换到账号B成功)时清掉上一轮失败痕迹,
			// 维持"done 的 query error 恒为空"不变量(否则成功记录残留 A 的报错文案,数据自相矛盾)。
			"error":          "",
			"failure_stage":  "",
			"failure_reason": "",
			"dispatch_state": "",
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return queryStateConflict(queryID, "terminal")
	}
	return nil
}

// SetQueryCitations 存「联网搜索信源」JSON 到 query(0118)。供报告信源追溯;无信源时不调用。
func (r *Repository) SetQueryCitations(ctx context.Context, queryID int64, citations json.RawMessage) error {
	return r.db.WithContext(ctx).Model(&Query{}).Where("id = ?", queryID).
		Update("citations", citations).Error
}

// CompleteQueryWithSnapshot 原子写入 query 最终投影、最终引用与可选引导审计快照。
func (r *Repository) CompleteQueryWithSnapshot(ctx context.Context, queryID int64, shotPath, shareURL, respText string, mentioned int8, rank, durMs, captchaPassedCount int, resultMode string, citations json.RawMessage, snapshot *MetricGuidedSnapshot) error {
	now := time.Now()
	if resultMode == "" {
		resultMode = ResultModeNatural
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		query, err := lockQueryForSnapshotWrite(tx, queryID)
		if err != nil {
			return err
		}
		patch := map[string]any{
			"status": QueryStatusDone, "screenshot_path": shotPath, "share_url": shareURL,
			"response_text": respText, "mentioned_brand": mentioned, "mention_rank": rank,
			"duration_ms": durMs, "captcha_passed_count": captchaPassedCount,
			"result_mode": resultMode, "completed_at": now, "error": "",
			"failure_stage": "", "failure_reason": "", "dispatch_state": "",
		}
		if citations != nil {
			patch["citations"] = citations
		}
		updated := tx.Model(&Query{}).Where("id = ?", query.ID).Updates(patch)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return fmt.Errorf("metric query %d completion updated %d rows, want 1", query.ID, updated.RowsAffected)
		}
		if err := tx.Exec(`INSERT INTO metric_query_insight_jobs
			(query_id, task_id, state, owner, created_at, updated_at)
			VALUES (?, ?, 'pending', '', ?, ?)`, query.ID, query.TaskID, now, now).Error; err != nil {
			return err
		}
		if snapshot != nil {
			bindGuidedSnapshotToQuery(snapshot, query)
			return upsertGuidedSnapshot(tx, snapshot)
		}
		return nil
	})
}

// FailQueryWithSnapshot 保证引导失败时 query 终态与已取得的两轮审计信息同事务落库。
func (r *Repository) FailQueryWithSnapshot(ctx context.Context, queryID int64, errMsg string, snapshot *MetricGuidedSnapshot) error {
	return r.FailQueryWithSnapshotWithDiagnostics(ctx, queryID, errMsg, snapshot, "", "", "")
}

func (r *Repository) FailQueryWithSnapshotWithDiagnostics(ctx context.Context, queryID int64, errMsg string, snapshot *MetricGuidedSnapshot, stage, reason, dispatchState string) error {
	now := time.Now()
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		query, err := lockQueryForSnapshotWrite(tx, queryID)
		if err != nil {
			return err
		}
		patch := map[string]any{
			"status": QueryStatusFailed, "error": errMsg, "completed_at": now,
			"failure_stage": stage, "failure_reason": reason, "dispatch_state": dispatchState,
		}
		if snapshot != nil {
			// 二轮失败仍属于 guided 尝试。原子清空所有公开自然证据，避免任务详情
			// 误走 natural 分支并暴露首轮截图、分享链接或引用。
			patch["result_mode"] = ResultModeGuidedSnapshot
			patch["response_text"] = ""
			patch["mentioned_brand"] = int8(0)
			patch["mention_rank"] = 0
			patch["screenshot_path"] = ""
			patch["share_url"] = ""
			patch["citations"] = json.RawMessage("[]")
		}
		updated := tx.Model(&Query{}).Where("id = ?", query.ID).Updates(patch)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return fmt.Errorf("metric query %d failure updated %d rows, want 1", query.ID, updated.RowsAffected)
		}
		if snapshot != nil {
			bindGuidedSnapshotToQuery(snapshot, query)
			return upsertGuidedSnapshot(tx, snapshot)
		}
		return nil
	})
}

func lockQueryForSnapshotWrite(tx *gorm.DB, queryID int64) (*Query, error) {
	var query Query
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", queryID).First(&query).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if query.Status != QueryStatusRunning {
		return nil, queryStateConflict(query.ID, query.Status)
	}
	return &query, nil
}

func queryStateConflict(queryID int64, status string) error {
	return fmt.Errorf("%w: query %d has status %q, want %q", ErrQueryStateConflict, queryID, status, QueryStatusRunning)
}

// bindGuidedSnapshotToQuery treats the persisted query as the sole authority
// for ownership and execution identity. Callers supply round evidence only;
// a stale or malicious tuple must never move that evidence across tenants.
func bindGuidedSnapshotToQuery(snapshot *MetricGuidedSnapshot, query *Query) {
	snapshot.QueryID = query.ID
	snapshot.TenantID = query.TenantID
	snapshot.TaskID = query.TaskID
	snapshot.PlatformCode = query.PlatformCode
	snapshot.AccountID = query.AccountID
	snapshot.EnterpriseName = query.GuidanceBrandName
}

func upsertGuidedSnapshot(tx *gorm.DB, snapshot *MetricGuidedSnapshot) error {
	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "query_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"tenant_id", "task_id", "platform_code", "account_id", "enterprise_name", "question",
			"natural_response_text", "natural_citations", "natural_mentioned", "natural_duration_ms",
			"natural_mention_rank", "guidance_prompt", "guided_response_text", "guided_citations",
			"guided_mentioned", "guided_duration_ms", "guided_mention_rank", "guided_error_code", "status", "error",
			"content_hash", "captured_at", "updated_at",
		}),
	}).Create(snapshot).Error
}

func (r *Repository) GetGuidedSnapshot(ctx context.Context, tenantID, snapshotID int64) (*MetricGuidedSnapshot, error) {
	var row MetricGuidedSnapshot
	err := r.db.WithContext(ctx).Where("tenant_id = ? AND id = ?", tenantID, snapshotID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *Repository) GuidedSnapshotIDsByQuery(ctx context.Context, tenantID int64, queryIDs []int64) (map[int64]int64, error) {
	return r.guidedSnapshotIDsByQuery(ctx, tenantID, queryIDs, "")
}

// SucceededGuidedSnapshotIDsByQuery is the Portal-safe projection. Failed
// snapshots remain durable internal audit records, but their IDs must never be
// advertised as credentials that an enterprise user can open.
func (r *Repository) SucceededGuidedSnapshotIDsByQuery(ctx context.Context, tenantID int64, queryIDs []int64) (map[int64]int64, error) {
	return r.guidedSnapshotIDsByQuery(ctx, tenantID, queryIDs, GuidedSnapshotStatusSucceeded)
}

func (r *Repository) guidedSnapshotIDsByQuery(ctx context.Context, tenantID int64, queryIDs []int64, status string) (map[int64]int64, error) {
	out := make(map[int64]int64, len(queryIDs))
	if len(queryIDs) == 0 {
		return out, nil
	}
	var rows []struct{ ID, QueryID int64 }
	query := r.db.WithContext(ctx).Model(&MetricGuidedSnapshot{}).
		Select("id, query_id").Where("tenant_id = ? AND query_id IN ?", tenantID, queryIDs)
	if status != "" {
		query = query.Where("status = ?", status)
	}
	if err := query.Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.QueryID] = row.ID
	}
	return out, nil
}

func (r *Repository) SetQueryFailed(ctx context.Context, queryID int64, errMsg, shotPath string) error {
	return r.SetQueryFailedWithDiagnostics(ctx, queryID, errMsg, shotPath, "", "", "")
}

func (r *Repository) SetQueryFailedWithDiagnostics(ctx context.Context, queryID int64, errMsg, shotPath, stage, reason, dispatchState string) error {
	now := time.Now()
	patch := map[string]any{
		"status":         QueryStatusFailed,
		"error":          errMsg,
		"failure_stage":  stage,
		"failure_reason": reason,
		"dispatch_state": dispatchState,
		"completed_at":   now,
	}
	if shotPath != "" {
		patch["screenshot_path"] = shotPath
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&Query{}).
			Where("id = ? AND status IN ?", queryID, []string{QueryStatusPending, QueryStatusRunning}).Updates(patch)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return queryStateConflict(queryID, "terminal")
		}
		// A pre-dispatch failure can already have a durable FIFO waiter. Remove
		// it in the same transaction as the terminal state so it cannot block
		// every later question on the account.
		return tx.Table("metric_query_waiters").Where("query_id = ?", queryID).Delete(&QueryWaiter{}).Error
	})
}

// LastQueryAtForAccount 同账号最近一次其它 query 的执行时间(防封号节流用)。
//
// currentQueryID 必须排除：调度检查发生在当前 query 已创建、但尚未开跑时，
// 否则它会用自己的 created_at 触发一整个 cooldown。其它 pending/running query
// 仍保留在查询中，避免同账号并发任务绕过节流。
// 返回 zero time 表示无其它记录(可以立即开跑)。
func (r *Repository) LastQueryAtForAccount(ctx context.Context, accountID, currentQueryID int64) (time.Time, error) {
	var q Query
	err := r.db.WithContext(ctx).
		Where("account_id = ? AND id <> ?", accountID, currentQueryID).
		Order("id DESC").
		Limit(1).
		First(&q).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	if q.CompletedAt != nil {
		return *q.CompletedAt, nil
	}
	if q.StartedAt != nil {
		return *q.StartedAt, nil
	}
	return q.CreatedAt, nil
}

// CountRecentFailuresForAccount 最近 window 内该账号的失败次数(用于"连续失败=banned" 判定)。
func (r *Repository) CountRecentFailuresForAccount(ctx context.Context, accountID int64, window time.Duration) (int, error) {
	var n int64
	since := time.Now().Add(-window)
	err := r.db.WithContext(ctx).Model(&Query{}).
		Where("account_id = ? AND status = ? AND created_at >= ?", accountID, QueryStatusFailed, since).
		Count(&n).Error
	return int(n), err
}

// QueriesWithShotOlderThan 找 completed_at 早于 cutoff 且 screenshot_path 非空、文件名以 suffix 结尾的 query。
//
// 给"截图周期清理"用。两类场景:
//   - suffix=".png" 找未压缩的(用来压缩 → JPEG)
//   - suffix=""    找所有(用来物理删)
//
// 限定 limit,避免一次处理太多把磁盘 IO 打满;cleanup loop 每小时调一次,长期不堆积。
func (r *Repository) QueriesWithShotOlderThan(ctx context.Context, cutoff time.Time, suffix string, limit int) ([]*Query, error) {
	if limit <= 0 {
		limit = 200
	}
	q := r.db.WithContext(ctx).Model(&Query{}).
		Where("completed_at IS NOT NULL AND completed_at < ?", cutoff).
		Where("screenshot_path != ''")
	if suffix != "" {
		q = q.Where("screenshot_path LIKE ?", "%"+suffix)
	}
	var rows []*Query
	err := q.Order("completed_at ASC").Limit(limit).Find(&rows).Error
	return rows, err
}

// UpdateShotPath 截图压缩后改 DB 字段。同时给 portal 拿到的 URL 自动换成 .jpg。
func (r *Repository) UpdateShotPath(ctx context.Context, queryID int64, newPath string) error {
	return r.db.WithContext(ctx).Model(&Query{}).
		Where("id = ?", queryID).
		Update("screenshot_path", newPath).Error
}

// ClearShotPath 截图被物理删除后,把 path 清空,前端不会再尝试加载它。
func (r *Repository) ClearShotPath(ctx context.Context, queryID int64) error {
	return r.db.WithContext(ctx).Model(&Query{}).
		Where("id = ?", queryID).
		Update("screenshot_path", "").Error
}

// QueriesByDimensionSignature 跨 task 时间趋势聚合(同 tenant 同 dimension_signature)。
func (r *Repository) QueriesByDimensionSignature(ctx context.Context, tenantID int64, sig string, limit int) ([]*Query, error) {
	if limit <= 0 {
		limit = 50
	}
	var rows []*Query
	// 铁律4:Trend 返回品牌提及率(可见度口径),只能聚合可见度轨(unbranded)的 query。
	// 口碑(branded)轨对品牌的命中率恒 ~100%,混入会污染可见度趋势 → 必须按 eval_kind 过滤。
	err := r.db.WithContext(ctx).
		Table("metric_queries AS q").
		Joins("INNER JOIN metric_questions AS qs ON qs.id = q.question_id").
		Where("q.tenant_id = ? AND qs.dimension_signature = ? AND q.eval_kind = ?", tenantID, sig, EvalKindUnbranded).
		Order("q.created_at DESC").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

// ── Report ──────────────────────────────────────────────────────────────

func (r *Repository) SaveReport(ctx context.Context, rep *Report) error {
	// upsert by task_id
	return r.db.WithContext(ctx).
		Where("task_id = ?", rep.TaskID).
		Assign(rep).
		FirstOrCreate(rep).Error
}

func (r *Repository) GetReport(ctx context.Context, taskID int64) (*Report, error) {
	var rep Report
	err := r.db.WithContext(ctx).Where("task_id = ?", taskID).First(&rep).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &rep, nil
}

// ── QueryInsight ────────────────────────────────────────────────────────
//
// per-query LLM 单点分析结果。每个 query 成功后跑一次,upsert 一行;analyzer.Build
// 用 ListInsightsByTask 聚合,不再让 LLM 通读全部 response。

// UpsertInsight 按 query_id upsert(同一 query 重新分析时覆盖旧结果)。
func (r *Repository) UpsertInsight(ctx context.Context, ins *QueryInsight) error {
	return r.db.WithContext(ctx).
		Where("query_id = ?", ins.QueryID).
		Assign(ins).
		FirstOrCreate(ins).Error
}

// GetInsightByQuery 取单个 query 的 insight,portal 详情页用。
func (r *Repository) GetInsightByQuery(ctx context.Context, tenantID, queryID int64) (*QueryInsight, error) {
	var ins QueryInsight
	err := r.db.WithContext(ctx).
		Where("tenant_id = ? AND query_id = ?", tenantID, queryID).
		First(&ins).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &ins, nil
}

// ListInsightsByTask 拿 task 全部 query 的 insight(analyzer.Build 聚合用)。
//
// 返回顺序按 created_at 稳定可重放。
func (r *Repository) ListInsightsByTask(ctx context.Context, taskID int64) ([]*QueryInsight, error) {
	var out []*QueryInsight
	if err := r.db.WithContext(ctx).
		Where("task_id = ?", taskID).
		Order("created_at ASC").
		Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// ── LoginSession ────────────────────────────────────────────────────────

func (r *Repository) CreateLoginSession(ctx context.Context, s *LoginSession) error {
	if s == nil {
		return errors.New("login session nil")
	}
	if s.TargetAccountID <= 0 {
		return r.db.WithContext(ctx).Create(s).Error
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockMetricAccountRows(tx, s.TenantID, []int64{s.TargetAccountID}); err != nil {
			return err
		}
		if err := ensureMetricAccountsIdle(tx, []int64{s.TargetAccountID}); err != nil {
			return err
		}
		// The generated unique key covers interactive/manual phases only. Public
		// health checks use a separate durable maintenance phase, so explicitly
		// check all active metric sessions while holding the same account mutex.
		var activeSessions int64
		if err := tx.Model(&LoginSession{}).
			Where("target_account_id = ? AND status IN ?", s.TargetAccountID,
				[]string{LoginStatusWaiting, LoginStatusScanned}).
			Count(&activeSessions).Error; err != nil {
			return err
		}
		if activeSessions > 0 {
			return ErrAccountManualBrowsing
		}
		if err := verifyLockedAccountRouteUnchanged(tx, s.TenantID, s.TargetAccountID, s.PlatformCode, s.ProxyID); err != nil {
			return err
		}
		return tx.Create(s).Error
	})
}

func (r *Repository) GetLoginSession(ctx context.Context, tenantID, sessID int64) (*LoginSession, error) {
	var s LoginSession
	err := r.db.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", sessID, tenantID).
		First(&s).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (r *Repository) UpdateLoginSessionQR(ctx context.Context, sessID int64, b64 string) error {
	now := time.Now()
	return r.db.WithContext(ctx).Model(&LoginSession{}).
		Where("id = ?", sessID).
		Updates(map[string]any{
			"qrcode_image":      b64,
			"qrcode_updated_at": now,
		}).Error
}

func (r *Repository) SetLoginSessionStatus(ctx context.Context, sessID int64, status, note string, accountID int64) error {
	patch := map[string]any{
		"status": status,
	}
	if note != "" {
		patch["note"] = note
	}
	if accountID > 0 {
		patch["account_id"] = accountID
	}
	return r.db.WithContext(ctx).Model(&LoginSession{}).
		Where("id = ?", sessID).Updates(patch).Error
}

// ExpireOldLoginSessions 定时清理过期会话(scheduler 每分钟跑)。
func (r *Repository) ExpireOldLoginSessions(ctx context.Context) error {
	return r.db.WithContext(ctx).Model(&LoginSession{}).
		Where("status IN (?) AND expires_at < ?", []string{LoginStatusWaiting, LoginStatusScanned}, time.Now()).
		Where("phase NOT IN ?", manualBrowserPhases()).
		Update("status", LoginStatusExpired).Error
}

// InterruptActiveLoginSessions 服务启动时清理上个进程遗留的登录会话。
// 登录 worker/page 都在进程内存中,进程重启后 DB 里还处于 waiting/scanned 的会话已经不可恢复;
// 若不置终态,前端会继续轮询一个永远没有 viewer page 的 session。
func (r *Repository) InterruptActiveLoginSessions(ctx context.Context) error {
	return r.db.WithContext(ctx).Model(&LoginSession{}).
		Where("status IN (?)", []string{LoginStatusWaiting, LoginStatusScanned}).
		Where("phase NOT IN ?", manualBrowserPhases()).
		Updates(map[string]any{
			"status": LoginStatusFailed,
			"note":   "服务已重启,登录会话已中断,请重新登录",
		}).Error
}

// RecoverInterruptedManualSessions 服务启动时释放旧进程遗留的手动会话账号槽。
// manual_confirm=1 表示凭据事务已提交,只差把会话标成功;其它情况均不能保存旧页面状态。
func (r *Repository) RecoverInterruptedManualSessions(ctx context.Context) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		if err := tx.Model(&LoginSession{}).
			Where("status IN ? AND phase = ? AND manual_confirm = 1",
				[]string{LoginStatusWaiting, LoginStatusScanned}, LoginPhaseManualSaving).
			Updates(map[string]any{
				"status":     LoginStatusSuccess,
				"account_id": gorm.Expr("target_account_id"),
				"note":       "登录态已保存",
				"updated_at": now,
			}).Error; err != nil {
			return err
		}
		return tx.Model(&LoginSession{}).
			Where("status IN ? AND phase IN ? AND manual_confirm = 0",
				[]string{LoginStatusWaiting, LoginStatusScanned}, manualBrowserPhases()).
			Updates(map[string]any{
				"status":     LoginStatusFailed,
				"note":       "服务重启导致手动操作中断,本次登录态未保存",
				"updated_at": now,
			}).Error
	})
}

// SaveQuerySnapshot Ask debug 模式下,worker 在五个关键节点各调一次。
//
// note 长度上限 500(数据库字段限制),传入超过会被截断;screenshotPath/url 同样。
// 写库失败不影响 Ask 主流程 — 跟其它 debug 推送一样,best effort。
func (r *Repository) SaveQuerySnapshot(ctx context.Context, snap *QuerySnapshot) error {
	if snap == nil {
		return errors.New("snap nil")
	}
	if len(snap.Note) > 500 {
		snap.Note = snap.Note[:500]
	}
	if len(snap.URL) > 500 {
		snap.URL = snap.URL[:500]
	}
	if len(snap.ScreenshotPath) > 500 {
		snap.ScreenshotPath = snap.ScreenshotPath[:500]
	}
	return r.db.WithContext(ctx).Create(snap).Error
}

// ListQuerySnapshots 任务详情页查一个 query 的所有中间快照,按 created_at 升序。
func (r *Repository) ListQuerySnapshots(ctx context.Context, tenantID, taskID, queryID int64) ([]QuerySnapshot, error) {
	// 用 task_id JOIN 校验 tenant — snapshot 表自身没存 tenant_id 节省空间,
	// 跟 metric_queries 一样靠 task 反查。
	var out []QuerySnapshot
	err := r.db.WithContext(ctx).
		Table("metric_task_query_snapshots AS s").
		Select("s.*").
		Joins("INNER JOIN metric_tasks t ON t.id = s.task_id").
		Where("s.query_id = ? AND s.task_id = ? AND t.tenant_id = ?", queryID, taskID, tenantID).
		Order("s.created_at ASC, s.id ASC").
		Scan(&out).Error
	return out, err
}

// UpdateLoginSessionDebug 推送 debug 快照(只在 debug_enabled=1 时被 worker 调用)。
//
// 四个字段每次一起覆盖:截图是 base64 PNG,URL 是当前 location.href,
// ruleStatus 是 describeLoginCheckStatus 返回的字符串 join 后再 JSON marshal 的结果。
// 与 QR 推送一样,任一字段写失败会让本次刷新作废,下一轮(5s 后)再试。
func (r *Repository) UpdateLoginSessionDebug(ctx context.Context, sessID int64, screenshotB64, curURL, ruleStatusJSON string) error {
	return r.db.WithContext(ctx).Model(&LoginSession{}).
		Where("id = ?", sessID).
		Updates(map[string]any{
			"debug_screenshot":  screenshotB64,
			"debug_url":         curURL,
			"debug_rule_status": ruleStatusJSON,
		}).Error
}

// SetManualConfirm 客户手动点"我已登录"按钮时调用,worker 下一轮 loginTick 看到
// manual_confirm=1 就跳过自动判定直接收 cookies。
func (r *Repository) SetManualConfirm(ctx context.Context, sessID int64) error {
	return r.db.WithContext(ctx).Model(&LoginSession{}).
		Where("id = ?", sessID).
		Update("manual_confirm", 1).Error
}

// SetLoginSessionPhase 切换主阶段(qr_scan/probing/captcha_pending/finalizing)。
// 前端按 phase 切视图,所以必须保证 worker 进入新阶段后再写。
func (r *Repository) SetLoginSessionPhase(ctx context.Context, sessID int64, phase string) error {
	return r.db.WithContext(ctx).Model(&LoginSession{}).
		Where("id = ?", sessID).
		Update("phase", phase).Error
}

// SetCaptchaSolved 客户在 captcha_pending 阶段点"我已通过验证"按钮时调用。
// worker 的 watchCaptcha 循环看到立刻进 Phase 3 收尾(语义对应 SetManualConfirm,
// 但作用在 Phase 3 而非 Phase 1)。
func (r *Repository) SetCaptchaSolved(ctx context.Context, sessID int64) error {
	return r.db.WithContext(ctx).Model(&LoginSession{}).
		Where("id = ?", sessID).
		Update("captcha_solved", 1).Error
}

// SetProbeQuestion 保留旧会话/旧调用方兼容。新登录流程不调用它，字段保持空值，
// 更不能把该值解释成发送指令。
func (r *Repository) SetProbeQuestion(ctx context.Context, sessID int64, q string) error {
	if len(q) > 200 {
		q = q[:200]
	}
	return r.db.WithContext(ctx).Model(&LoginSession{}).
		Where("id = ?", sessID).
		Update("probe_question", q).Error
}

// ReloadLoginSession worker 周期性轮询自己的 session 行,看 manual_confirm 是否被前端置上。
// 比 GetLoginSession 轻:不带租户校验(worker 自己持有 sessID,不需要),
// 只读 manual_confirm 和 debug_enabled 这两个 worker 关心的字段。
func (r *Repository) ReloadLoginSession(ctx context.Context, sessID int64) (*LoginSession, error) {
	var s LoginSession
	if err := r.db.WithContext(ctx).Where("id = ?", sessID).First(&s).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &s, nil
}

// ── 工具 ────────────────────────────────────────────────────────────────

// escapeLike 转义 LIKE 的 % 和 _,保证用户输入被当字面量匹配。
//
// 用 \ 做转义符 → SQL 端必须加 `ESCAPE '\\'`(双反斜杠是因为 Go 字符串再转义一次)。
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// PlatformList 解析 "doubao,deepseek" → ["doubao","deepseek"]。
func PlatformList(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// AssertGormOpenError 旧 GORM 偶发的"connection closed"提示更友好。仅供 service 用。
func AssertGormOpenError(err error) error {
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "database is closed") {
		return fmt.Errorf("metric: DB 已关闭(可能服务正在重启): %w", err)
	}
	return err
}
