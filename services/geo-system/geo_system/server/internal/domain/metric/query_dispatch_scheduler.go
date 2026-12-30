package metric

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/browserengine"
	"go.uber.org/zap"
)

const metricQueryExecutionBudget = 20 * time.Minute

// proxyBlockerLoop reports the proxy-wide failure mode promptly without
// releasing an executor whose page might still be active. Repeat reports are
// throttled, while a cleared blocker may alert again if it returns.
func (s *Scheduler) proxyBlockerLoop() {
	defer s.wg.Done()
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	last := map[int64]time.Time{}
	for {
		select {
		case <-s.stop:
			return
		case <-tick.C:
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		limit := orDefault(s.config().QueryProxyConcurrency, 2)
		blockers, err := s.repo.ListProxyCapacityBlockers(ctx, limit)
		cancel()
		if err != nil {
			s.log.Warn("metric proxy blocker scan failed", zap.Error(err))
			continue
		}
		seen := map[int64]bool{}
		for _, b := range blockers {
			seen[b.ProxyID] = true
			if time.Since(last[b.ProxyID]) < 10*time.Minute {
				continue
			}
			last[b.ProxyID] = time.Now()
			s.log.Error("metric proxy capacity held by terminal query leases; operator review required",
				zap.Int64("proxy", b.ProxyID), zap.Int64("held", b.Held),
				zap.Int64("pending", b.Pending), zap.Int64("wait_minutes", b.WaitMinutes),
				zap.String("queries", b.QueryIDs), zap.String("accounts", b.AccountIDs))
		}
		for id := range last {
			if !seen[id] {
				delete(last, id)
			}
		}
	}
}

func (s *Scheduler) dispatchReadyQueries(ctx context.Context) {
	// The supervisor may still be unpacking a new browser archive after a
	// restart. Keep durable pending rows queued until it is ready.
	if s.pyClient != nil && s.pyClient.Enabled() && !s.pyClient.Healthy() {
		return
	}
	cfg := s.config()
	maxQuery := orDefault(cfg.QueryMaxConcurrency, 8)
	heads, err := s.repo.ListDispatchHeads(ctx, maxQuery*16)
	if err != nil {
		s.log.Warn("metric query candidate scan failed", zap.Error(err))
		return
	}
	if len(heads) == 0 {
		return
	}
	// Register every visible head before trying to claim any. This preserves
	// earlier waiters when several tasks become due at the same time.
	ready := make([]*Query, 0, len(heads))
	taskCache := make(map[int64]*Task, 16)
	for _, q := range heads {
		if err := s.prepareDispatchRouteCached(ctx, q, taskCache); err != nil {
			if errors.Is(err, ErrQueryStateConflict) {
				continue // another instance already claimed or closed the row
			}
			s.log.Warn("metric query route preparation failed", zap.Int64("query", q.ID), zap.Error(err))
			closed, closeErr := s.repo.FailPendingBeforeDispatch(ctx, q.ID, q.AccountID, q.ProxyID,
				"询问开始前账号或网络路线不可用: "+err.Error())
			if closeErr != nil {
				s.log.Warn("metric query pre-dispatch failure persistence failed", zap.Int64("query", q.ID), zap.Error(closeErr))
			} else if closed {
				if refreshErr := s.repo.RefreshTaskAfterQuery(ctx, q.TaskID); refreshErr != nil {
					s.log.Warn("metric task refresh after route failure failed", zap.Int64("task", q.TaskID), zap.Error(refreshErr))
				}
			}
			continue
		}
		if err := s.repo.EnsureQueryWaiter(ctx, q.ID); err != nil {
			s.log.Warn("metric query waiter registration failed", zap.Int64("query", q.ID), zap.Error(err))
			continue
		}
		ready = append(ready, q)
	}
	lim := QueryDispatchLimits{
		Global:          maxQuery,
		Tenant:          orDefault(cfg.QueryTenantConcurrency, 4),
		Proxy:           orDefault(cfg.QueryProxyConcurrency, 2),
		AccountCooldown: time.Duration(cfg.PerAccountCooldownSec) * time.Second,
		ProxyCooldown:   time.Duration(cfg.PerProxyCooldownSec) * time.Second,
	}
	tasks := make(map[int64]struct{}, len(ready))
	for _, q := range ready {
		select {
		case <-s.stop:
			return
		default:
		}
		owner := fmt.Sprintf("%s-%d-%d", s.dispatchInstanceID, q.ID, time.Now().UnixNano())
		claim, err := s.repo.TryClaimQuery(ctx, q.ID, q.AccountID, q.ProxyID, owner, lim)
		if err != nil {
			s.log.Warn("metric query claim failed", zap.Int64("query", q.ID), zap.Error(err))
			continue
		}
		tasks[q.TaskID] = struct{}{}
		if !claim.Claimed {
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.runClaimedQuery(claim.Task, claim.Query, owner)
		}()
	}
	for taskID := range tasks {
		if err := s.repo.RefreshTaskAfterQuery(ctx, taskID); err != nil {
			s.log.Warn("metric task waiting state refresh failed", zap.Int64("task", taskID), zap.Error(err))
		}
	}
}

// prepareDispatchRoute makes the proxy seen by the admission transaction the
// same proxy selected by the current credential policy. A direct route uses
// zero deliberately; it is never a placeholder for an unresolved proxy.
func (s *Scheduler) prepareDispatchRoute(ctx context.Context, q *Query) error {
	return s.prepareDispatchRouteCached(ctx, q, nil)
}

func (s *Scheduler) prepareDispatchRouteCached(ctx context.Context, q *Query, taskCache map[int64]*Task) error {
	if s.svc == nil || q == nil {
		return nil
	}
	var task *Task
	if taskCache != nil {
		task = taskCache[q.TaskID]
	}
	if task == nil {
		var err error
		task, err = s.repo.GetTaskForDispatch(ctx, q.TaskID)
		if err != nil {
			return err
		}
		if taskCache != nil && task != nil {
			taskCache[q.TaskID] = task
		}
	}
	// 准入预检只读账号归属与状态元数据,绝不在抢占槽位前解密 cookies_cipher(消除每 3s 128 次 AES-GCM 解密开销)。
	if task.ExecutionChannel == ExecutionChannelDesktop {
		return queryStateConflict(q.ID, "desktop")
	}
	account, err := s.metricAccountMeta(task.TenantID, q.AccountID)
	if err != nil || account == nil {
		if err != nil {
			return fmt.Errorf("account route unavailable: %w", err)
		}
		return fmt.Errorf("account %d route unavailable", q.AccountID)
	}
	proxyID, _, err := s.svc.resolveCredentialExecutionRoute(account)
	if err != nil {
		return err
	}
	if q.ProxyID != proxyID {
		if err := s.repo.AlignPendingQueryProxy(ctx, q.ID, q.AccountID, proxyID); err != nil {
			return err
		}
		q.ProxyID = proxyID
	}
	return nil
}

func (s *Scheduler) runClaimedQuery(task *Task, query *Query, owner string) {
	s.dispatchActive.Store(owner, struct{}{})
	oldAccountID := query.AccountID
	runCtx, cancel := context.WithTimeout(context.Background(), metricQueryExecutionBudget)
	defer cancel()
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				hctx, hcancel := context.WithTimeout(context.Background(), 5*time.Second)
				owned, err := s.repo.HeartbeatQuery(hctx, query.ID, owner)
				hcancel()
				if err != nil || !owned {
					s.log.Warn("metric query ownership heartbeat lost", zap.Int64("query", query.ID), zap.Error(err))
					cancel()
					return
				}
			}
		}
	}()
	insightHolder := &deferredInsightHolder{}
	defer func() {
		if recovered := recover(); recovered != nil {
			s.log.Error("metric query worker panic", zap.Int64("query", query.ID), zap.Any("panic", recovered))
		}
		cancel()
		<-heartbeatDone
		if insightHolder.fn != nil {
			// 在清空 dispatch_owner 前登记在途 insight,防止 dispatchReadyAnalyses 在极端竞态下抢先开跑报告聚合。
			s.beginInflightInsight(task.ID)
			defer s.endInflightInsight(task.ID)
		}
		// The Go worker has returned, but a timed-out Python request may still
		// hold the browser page. Do not release its account until the exact
		// executor confirms cleanup.
		s.dispatchActive.Delete(owner)
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 30*time.Second)
		latest, readErr := s.repo.GetDispatchQuery(closeCtx, query.ID)
		if readErr != nil {
			s.log.Error("metric query final state unavailable; account retained", zap.Int64("query", query.ID), zap.Error(readErr))
		} else if latest.DispatchOwner == owner {
			if !s.proveDispatchInactive(closeCtx, latest) {
				s.log.Error("metric query executor not confirmed stopped; account retained", zap.Int64("query", query.ID), zap.Int64("account", latest.AccountID))
			} else if latest.Status == QueryStatusDone || latest.Status == QueryStatusFailed || latest.Status == QueryStatusSkipped {
				if _, err := s.repo.ReleaseTerminalDispatch(closeCtx, query.ID, owner); err != nil {
					s.log.Error("metric terminal query lease release failed", zap.Int64("query", query.ID), zap.Error(err))
				}
			} else {
				changed, _, _, err := s.repo.CloseWorkerQueryFailClosed(closeCtx, query.ID, owner)
				if err != nil {
					s.log.Error("metric query fail-closed persistence failed", zap.Int64("query", query.ID), zap.Error(err))
				} else if changed {
					s.log.Warn("metric query ended without a durable result; closed without replay", zap.Int64("query", query.ID))
				}
			}
		}
		if err := s.repo.WakeAccountWaiter(closeCtx, oldAccountID); err != nil {
			s.log.Warn("metric account waiter wake failed", zap.Int64("account", oldAccountID), zap.Error(err))
		}
		if query.AccountID != oldAccountID {
			if err := s.repo.WakeAccountWaiter(closeCtx, query.AccountID); err != nil {
				s.log.Warn("metric switched account waiter wake failed", zap.Int64("account", query.AccountID), zap.Error(err))
			}
		}
		closeCancel()

		// 账号与代理租约已完全释放,此时再独立执行 per-query LLM 分析,不阻塞下一条排队提问认领账号。
		if insightHolder.fn != nil {
			ictx, icancel := context.WithTimeout(context.Background(), 60*time.Second)
			insightHolder.fn(ictx)
			icancel()
		}

		refreshCtx, refreshCancel := context.WithTimeout(context.Background(), 15*time.Second)
		if err := s.repo.RefreshTaskAfterQuery(refreshCtx, task.ID); err != nil {
			s.log.Warn("metric query task progress refresh failed", zap.Int64("task", task.ID), zap.Error(err))
		}
		refreshCancel()
	}()
	runCtx = context.WithValue(runCtx, managedAccountFailuresKey{}, &managedAccountFailures{causes: map[int64]error{}})
	runCtx = context.WithValue(runCtx, deferredInsightKey{}, insightHolder)
	if err := s.runScheduledQuery(runCtx, task, query); err != nil {
		if isAccountLeaseContention(err) {
			parkCtx, parkCancel := context.WithTimeout(context.Background(), 10*time.Second)
			parked, parkErr := s.repo.ParkClaimedBeforeAsk(parkCtx, query.ID, owner, time.Now().Add(accountBusyRetryDelay))
			parkCancel()
			if parkErr != nil {
				s.log.Error("metric pre-send account wait persistence failed", zap.Int64("query", query.ID), zap.Error(parkErr))
			} else if parked {
				s.log.Info("metric query parked before browser ask", zap.Int64("query", query.ID), zap.Int64("account", query.AccountID), zap.Error(err))
				return
			}
		}
		s.log.Warn("metric query worker returned", zap.Int64("query", query.ID), zap.Error(err))
	}
}

func (s *Scheduler) dispatchReadyAnalyses(ctx context.Context) {
	s.dispatchReadyInsightJobs(ctx)
	ids, err := s.repo.ListAnalysisReadyTaskIDs(ctx, 32)
	if err != nil {
		s.log.Warn("metric analysis candidate scan failed", zap.Error(err))
		return
	}
	for _, taskID := range ids {
		if s.hasInflightInsight(taskID) {
			continue
		}
		if !s.globalLim.tryAcquire() {
			return
		}
		claimed, err := s.repo.ClaimAnalysisReady(ctx, taskID)
		if err != nil || !claimed {
			s.globalLim.release()
			if err != nil {
				s.log.Warn("metric analysis claim failed", zap.Int64("task", taskID), zap.Error(err))
			}
			continue
		}
		s.wg.Add(1)
		go func(id int64) {
			defer s.wg.Done()
			defer s.globalLim.release()
			s.runClaimedAnalysis(id)
		}(taskID)
	}
}

func (s *Scheduler) dispatchReadyInsightJobs(ctx context.Context) {
	if s.svc == nil || s.svc.insights == nil {
		return
	}
	ids, err := s.repo.ListReadyInsightJobIDs(ctx, 32)
	if err != nil {
		s.log.Warn("metric insight job scan failed", zap.Error(err))
		return
	}
	for _, id := range ids {
		if !s.globalLim.tryAcquire() {
			return
		}
		s.wg.Add(1)
		go func(queryID int64) {
			defer s.wg.Done()
			defer s.globalLim.release()
			jobCtx, cancel := context.WithTimeout(context.Background(), 70*time.Second)
			defer cancel()
			s.processInsightJob(jobCtx, queryID)
		}(id)
	}
}

func (s *Scheduler) processInsightJob(ctx context.Context, queryID int64) {
	if s.svc == nil || s.svc.insights == nil {
		return
	}
	owner := fmt.Sprintf("%s-insight-%d-%d", s.dispatchInstanceID, queryID, time.Now().UnixNano())
	claimed, err := s.repo.ClaimInsightJob(ctx, queryID, owner)
	if err != nil {
		s.log.Warn("metric insight job claim failed", zap.Int64("query", queryID), zap.Error(err))
		return
	}
	if !claimed {
		return
	}
	query, err := s.repo.GetDispatchQuery(ctx, queryID)
	if err != nil {
		s.log.Warn("metric insight query load failed", zap.Int64("query", queryID), zap.Error(err))
		return
	}
	question, err := s.repo.GetQuestion(ctx, query.QuestionID)
	if err != nil {
		s.log.Warn("metric insight question load failed", zap.Int64("query", queryID), zap.Error(err))
		return
	}
	task, err := s.repo.GetTaskForDispatch(ctx, query.TaskID)
	if err != nil {
		s.log.Warn("metric insight task load failed", zap.Int64("query", queryID), zap.Error(err))
		return
	}
	brandNames := s.brandNamesForTask(ctx, task)
	if query.GuidanceBrandName != "" {
		brandNames = appendBrandName(brandNames, query.GuidanceBrandName)
	}
	if err := s.svc.insights.Build(ctx, query, question, brandNames); err != nil {
		s.log.Warn("metric insight build failed", zap.Int64("query", queryID), zap.Error(err))
	}
	finishCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := s.repo.FinishInsightJob(finishCtx, queryID, owner); err != nil {
		s.log.Warn("metric insight job finish failed", zap.Int64("query", queryID), zap.Error(err))
	}
}

func (s *Scheduler) runClaimedAnalysis(taskID int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if err := s.buildScheduledAnalysis(ctx, taskID); err != nil {
		if ctx.Err() != nil {
			s.log.Warn("metric analysis timed out; zombie recovery will retry", zap.Int64("task", taskID), zap.Error(err))
			return
		}
		s.failTask(taskID, "报告生成失败: "+err.Error())
		return
	}
	doneCtx, doneCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer doneCancel()
	if err := s.repo.SetTaskStatus(doneCtx, taskID, TaskStatusDone, TaskStageDone, 100, ""); err != nil {
		s.log.Error("metric analysis completed but task status write failed", zap.Int64("task", taskID), zap.Error(err))
		return
	}
	s.notifyReportReady(taskID)
}

func (s *Scheduler) notifyReportReady(taskID int64) {
	if s.wechat == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	task, err := s.repo.GetTaskNoTenant(ctx, taskID)
	cancel()
	if err != nil || task == nil {
		return
	}
	brand := ""
	if names := brandNamesFromTaskFields(task); len(names) > 0 {
		brand = names[0]
	}
	reportPath := fmt.Sprintf("/metric/tasks/%d", task.ID)
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				s.log.Error("metric report notify panic recovered", zap.Int64("task", taskID), zap.Any("panic", recovered))
			}
		}()
		notifyCtx, notifyCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer notifyCancel()
		s.wechat.NotifyReportReady(notifyCtx, task.TenantID, brand, task.Name, task.OverallScore, reportPath)
		s.wechat.NotifyScoreAlarm(notifyCtx, task.TenantID, brand, task.Name, task.OverallScore, reportPath)
	}()
}

func (s *Scheduler) reconcileStaleDispatches() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	waiters, waitErr := s.repo.ListLongAccountWaiters(ctx, 100)
	if waitErr != nil {
		s.log.Warn("metric long account waiter scan failed", zap.Error(waitErr))
	} else {
		for _, waiter := range waiters {
			s.log.Error("metric account wait has no progress for two hours; account remains protected",
				zap.Int64("query", waiter.QueryID), zap.Int64("task", waiter.TaskID),
				zap.Int64("account", waiter.AccountID), zap.String("reason", waiter.WaitReason))
		}
	}
	ids, err := s.repo.ListStaleDispatchIDs(ctx, 100)
	cancel()
	if err != nil {
		s.log.Warn("metric stale query dispatch scan failed", zap.Error(err))
		return
	}
	for _, id := range ids {
		select {
		case <-s.stop:
			return
		default:
		}
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 30*time.Second)
		query, readErr := s.repo.GetDispatchQuery(closeCtx, id)
		if readErr != nil {
			s.log.Warn("metric stale query read failed", zap.Int64("query", id), zap.Error(readErr))
			closeCancel()
			continue
		}
		if !s.proveDispatchInactive(closeCtx, query) {
			if query.StartedAt != nil && time.Since(*query.StartedAt) >= 2*time.Hour {
				s.log.Error("metric query stalled; account retained for safety",
					zap.Int64("query", id), zap.Int64("account", query.AccountID),
					zap.String("engine", query.DispatchEngine))
			}
			closeCancel()
			continue
		}
		changed, taskID, accountID, err := s.repo.FailStaleDispatch(closeCtx, id, query.DispatchOwner, query.DispatchInstanceID, query.DispatchEngine)
		if err != nil {
			s.log.Warn("metric stale query close failed", zap.Int64("query", id), zap.Error(err))
		} else if changed {
			s.log.Warn("metric stale query closed without replay", zap.Int64("query", id), zap.Int64("task", taskID))
			if err := s.repo.RefreshTaskAfterQuery(closeCtx, taskID); err != nil {
				s.log.Warn("metric stale task refresh failed", zap.Int64("task", taskID), zap.Error(err))
			}
			if err := s.repo.WakeAccountWaiter(closeCtx, accountID); err != nil {
				s.log.Warn("metric stale account waiter wake failed", zap.Int64("account", accountID), zap.Error(err))
			}
		}
		closeCancel()
	}
}

// pyBrowserInstanceID pins the exact executor process before an Ask. The Ask
// request carries this ID and is rejected before browser work if it changed.
func (s *Scheduler) pyBrowserInstanceID(ctx context.Context) (string, error) {
	if s.pyClient == nil {
		return "", fmt.Errorf("metric PyBrowser client unavailable")
	}
	data, err := s.pyClient.GetJSON(ctx, "/v1/metric/instance")
	if err != nil {
		return "", err
	}
	var status struct {
		InstanceID string `json:"instance_id"`
	}
	if err := json.Unmarshal(data, &status); err != nil || status.InstanceID == "" {
		return "", fmt.Errorf("metric PyBrowser instance identity unavailable")
	}
	return status.InstanceID, nil
}

// pyBrowserQueryInactive proves that the original executor process released
// its page. A different process saying active=false says nothing about the
// previous process, so account admission must remain blocked.
func (s *Scheduler) pyBrowserQueryInactive(ctx context.Context, query *Query) bool {
	if s.pyClient == nil || query.DispatchOwner == "" || query.DispatchInstanceID == "" {
		return false
	}
	status, err := s.pyClient.QuiesceMetricQuery(
		ctx, query.ID, query.DispatchOwner, query.DispatchInstanceID)
	if err != nil {
		s.log.Warn("metric executor quiesce unavailable", zap.Int64("query", query.ID), zap.Error(err))
		return false
	}
	return status.Matched && !status.Active && status.QueryID == query.ID &&
		status.DispatchOwner == query.DispatchOwner &&
		status.InstanceID == query.DispatchInstanceID
}

// proveDispatchInactive is the stale-recovery gate. Python can be proven
// across Go restarts only when the original PyBrowser instance still answers.
// A Go browser from a prior Go process needs operator review.
func (s *Scheduler) proveDispatchInactive(ctx context.Context, query *Query) bool {
	if query == nil || query.DispatchOwner == "" {
		return false
	}
	ownProcess := s.dispatchInstanceID != "" &&
		strings.HasPrefix(query.DispatchOwner, s.dispatchInstanceID+"-")
	if ownProcess {
		if _, active := s.dispatchActive.Load(query.DispatchOwner); active {
			return false
		}
	}
	if query.DispatchEngine == "" {
		// The engine identity is committed before Ask. An empty engine means
		// the worker never crossed the external-send boundary, including a
		// crash between claim and goroutine startup.
		return true
	}
	if query.DispatchEngine == browserengine.EnginePython {
		// The exact Ask handler rejected this request before acquiring a
		// browser page because its process identity had changed. The in-band
		// response is definitive evidence that this attempt was not sent.
		if query.Status == QueryStatusFailed && query.DispatchState == "not_started" &&
			query.FailureReason == "executor_instance_changed" {
			return true
		}
		return s.pyBrowserQueryInactive(ctx, query)
	}
	return ownProcess && query.DispatchEngine == browserengine.EngineGo
}

// proveExecutorInactive is used after a synchronous Ask returned, before
// rebinding a query to another account or proxy. The Go worker itself is
// still active, so its local registry is intentionally not consulted here.
func (s *Scheduler) proveExecutorInactive(ctx context.Context, query *Query) bool {
	if query == nil || query.DispatchOwner == "" || s.dispatchInstanceID == "" ||
		!strings.HasPrefix(query.DispatchOwner, s.dispatchInstanceID+"-") {
		return false
	}
	if query.DispatchEngine == browserengine.EnginePython {
		return s.pyBrowserQueryInactive(ctx, query)
	}
	return query.DispatchEngine == browserengine.EngineGo || query.DispatchEngine == ""
}

// reconcileStaleAnalyses recovers only reports whose questions and executor
// leases are all closed. It never requeues or rewrites a dispatched question.
func (s *Scheduler) reconcileStaleAnalyses() {
	if s.svc != nil && s.svc.desktopAnalysis != nil {
		recoveryCtx, stopRecovery := context.WithTimeout(context.Background(), 30*time.Second)
		s.svc.recoverDesktopAnalyses(recoveryCtx)
		stopRecovery()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	ids, err := s.repo.ListStaleAnalyzingTaskIDs(ctx, 20)
	cancel()
	if err != nil {
		s.log.Warn("metric stale analysis scan failed", zap.Error(err))
		return
	}
	for _, id := range ids {
		select {
		case <-s.stop:
			return
		default:
		}
		if !s.recoverZombieAnalyze(id) {
			s.log.Warn("metric stale analysis recovery failed", zap.Int64("task", id))
		}
	}
}

func (s *Scheduler) cleanupInvalidWaiters() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	removed, err := s.repo.CleanupInvalidQueryWaiters(ctx)
	if err != nil {
		s.log.Warn("metric invalid waiter cleanup failed", zap.Error(err))
	} else if removed > 0 {
		s.log.Info("metric invalid or non-head waiters removed", zap.Int64("count", removed))
	}
}
