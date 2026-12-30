package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
	"github.com/yuanxujie/geo-system/desktop-login/internal/securestore"
	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
	"github.com/yuanxujie/geo-system/desktop-login/internal/version"
)

const (
	publishJournalName = "desktop-publish-event-journal"
	publishPollPeriod  = 750 * time.Millisecond
	publishIdlePeriod  = 5 * time.Second
	publishLeasePeriod = 10 * time.Second
	maxTaskAssetBytes  = int64(12 << 20)
	maxTaskTotalBytes  = int64(96 << 20)
)

var errJournalWrite = errors.New("desktop publish journal write failed")

// A missing mode comes from older servers and stays human-controlled. Only an
// explicit server-issued auto_final may enable the sidecar's automatic path.
func resolveFinalSubmitMode(raw, clientVersion string) (taskMode, sidecarMode string, err error) {
	switch raw {
	case "", "manual_final":
		return "manual_final", "manual_final", nil
	case "auto_final":
		parts := strings.Split(clientVersion, ".")
		if len(parts) != 3 {
			return "", "", errors.New("客户端版本无法验证自动最终提交能力")
		}
		major, majorErr := strconv.Atoi(parts[0])
		minor, minorErr := strconv.Atoi(parts[1])
		patch, patchErr := strconv.Atoi(parts[2])
		if majorErr != nil || minorErr != nil || patchErr != nil || major < 0 || minor < 0 || patch < 0 ||
			major == 0 && (minor < 2 || minor == 2 && patch < 27) {
			return "", "", errors.New("当前客户端版本不支持自动最终提交，请升级至 0.2.27 或更高版本")
		}
		return "auto_final", "parallel", nil
	default:
		return "", "", fmt.Errorf("未知的最终提交模式 %q", raw)
	}
}

type publishBatchOutcome uint8

const (
	publishOutcomeBlocked publishBatchOutcome = iota
	publishOutcomeSuccess
	publishOutcomeFailed
	publishOutcomeUnknown
)

type publishSidecar interface {
	SetBrowserPath(string) error
	PublishStart(context.Context, sidecar.PublishStartParams) (*sidecar.PublishStatus, error)
	PublishStatus(context.Context, string, uint64) (*sidecar.PublishStatus, error)
	PublishPause(context.Context, string, string) error
	PublishResume(context.Context, string) error
	PublishCheckpointAck(context.Context, string) error
	ToutiaoPreflightAck(context.Context, string) error
	PublishCancel(context.Context, string) error
	PublishClose(context.Context, string) error
}

type PublishAgentView struct {
	Active         bool   `json:"active"`
	CanStart       bool   `json:"can_start"`
	BatchActive    bool   `json:"batch_active"`
	BatchProcessed uint64 `json:"batch_processed"`
	BatchSucceeded uint64 `json:"batch_succeeded"`
	BatchFailed    uint64 `json:"batch_failed"`
	BatchUnknown   uint64 `json:"batch_unknown"`
	// Keep exact record identities visible while later tasks in the same batch
	// replace RecordID. These IDs describe this process's current batch only.
	UnknownIDs      []int64                 `json:"batch_unknown_record_ids"`
	RecordID        int64                   `json:"record_id"`
	ArticleID       int64                   `json:"article_id"`
	ArticleTitle    string                  `json:"article_title"`
	AccountID       int64                   `json:"account_id"`
	AccountName     string                  `json:"account_name"`
	PlatformCode    string                  `json:"platform_code"`
	FinalSubmitMode string                  `json:"final_submit_mode"`
	CurrentAgent    string                  `json:"current_agent"`
	CurrentStep     string                  `json:"current_step"`
	ControlMode     string                  `json:"control_mode"`
	ProgressPercent uint8                   `json:"progress_percent"`
	Status          string                  `json:"status"`
	LastError       string                  `json:"last_error,omitempty"`
	FinalValidation *FinalValidationFailure `json:"final_validation,omitempty"`
	UpdatedAt       time.Time               `json:"updated_at"`
}

// FinalValidationFailure contains only fixed, non-sensitive enum values. It is
// retained for the current batch after the coordinator returns to idle.
type FinalValidationFailure struct {
	RecordID int64  `json:"record_id"`
	Check    string `json:"check"`
	Reason   string `json:"reason"`
}

type publishJournal struct {
	RecordID      int64                  `json:"record_id"`
	AttemptID     string                 `json:"attempt_id"`
	LeaseID       string                 `json:"lease_id"`
	PlatformCode  string                 `json:"platform_code,omitempty"`
	EventSequence uint64                 `json:"event_sequence"`
	Checkpointed  bool                   `json:"checkpointed"`
	PendingEvents []api.PublishTaskEvent `json:"pending_events,omitempty"`
	// PendingCompletion keeps the deterministic platform result beside the
	// event. The sidecar may be gone after a client restart, so the event alone
	// is not enough to finish an already confirmed publish safely.
	PendingCompletion *api.PublishCompleteRequest `json:"pending_completion,omitempty"`
	UpdatedAt         time.Time                   `json:"updated_at"`
}

type PublishCoordinator struct {
	app     *App
	store   securestore.Store
	sidecar publishSidecar

	lifecycleMu     sync.Mutex
	mu              sync.RWMutex
	view            PublishAgentView
	cancel          context.CancelFunc
	done            chan struct{}
	taskCancel      context.CancelFunc
	taskSession     string
	taskStopped     bool
	taskLeaseLost   bool
	taskSequence    atomic.Uint64
	batchWake       chan struct{}
	batchGeneration uint64
	// emptyBatchStep keeps the last explicit empty-claim result visible until the
	// user starts another batch, even after the idle heartbeat refreshes.
	emptyBatchStep string
	// journalQuarantined means a local recovery journal could not be trusted.
	// The raw entry is removed so secrets/corrupt bytes are not retained, but
	// publishing remains disabled until heartbeat proves the server owns no
	// active lease for this device.
	journalQuarantined bool

	assetRoot   func() (string, error)
	removeAll   func(string) error
	leasePeriod time.Duration
	pollPeriod  time.Duration
	idlePeriod  time.Duration
}

func newPublishCoordinator(app *App) *PublishCoordinator {
	publisher, ok := app.sidecar.(publishSidecar)
	if !ok {
		return nil
	}
	return &PublishCoordinator{
		app: app, store: app.store, sidecar: publisher,
		view:      PublishAgentView{Status: "idle", ControlMode: "agent", UpdatedAt: time.Now()},
		batchWake: make(chan struct{}, 1),
		assetRoot: publishAssetRoot, removeAll: os.RemoveAll, leasePeriod: publishLeasePeriod,
		pollPeriod: publishPollPeriod, idlePeriod: publishIdlePeriod,
	}
}

func (c *PublishCoordinator) Start(parent context.Context) {
	if c == nil {
		return
	}
	c.lifecycleMu.Lock()
	defer c.lifecycleMu.Unlock()
	c.stopLocked()
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	c.mu.Lock()
	if c.batchWake == nil {
		c.batchWake = make(chan struct{}, 1)
	}
	c.cancel = cancel
	c.done = done
	c.view = PublishAgentView{Status: "idle", ControlMode: "agent", UpdatedAt: time.Now()}
	c.mu.Unlock()
	go func() {
		defer close(done)
		c.loop(ctx)
	}()
}

func (c *PublishCoordinator) Stop() {
	if c == nil {
		return
	}
	c.lifecycleMu.Lock()
	defer c.lifecycleMu.Unlock()
	c.stopLocked()
}

// stopLocked does not return until the old loop has exited. Start and Stop are
// serialized by lifecycleMu, so a slow release/sidecar shutdown can never let a
// replacement loop overlap the previous one.
func (c *PublishCoordinator) stopLocked() {
	c.mu.RLock()
	cancel, done := c.cancel, c.done
	c.mu.RUnlock()
	if cancel != nil {
		c.update(func(view *PublishAgentView) {
			if view.Active {
				view.Status = "stopping"
				view.CurrentStep = "正在安全停止桌面发布任务"
			}
		})
		cancel()
	}
	if done != nil {
		<-done
	}
	c.mu.Lock()
	if c.done == done {
		c.cancel = nil
		c.done = nil
	}
	c.mu.Unlock()
}

func (c *PublishCoordinator) View() PublishAgentView {
	if c == nil {
		return PublishAgentView{Status: "unavailable", ControlMode: "paused", UpdatedAt: time.Now()}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.view
}

func (c *PublishCoordinator) PauseActive() error {
	if c == nil {
		return errors.New("桌面发布主 Agent 不可用")
	}
	c.mu.RLock()
	sessionID, active := c.taskSession, c.view.Active
	c.mu.RUnlock()
	if !active || sessionID == "" {
		return errors.New("当前没有正在执行的桌面发布任务")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return c.sidecar.PublishPause(ctx, sessionID, "用户在桌面客户端暂停了 Agent")
}

func (c *PublishCoordinator) ResumeActive() error {
	if c == nil {
		return errors.New("桌面发布主 Agent 不可用")
	}
	c.mu.RLock()
	sessionID, active := c.taskSession, c.view.Active
	c.mu.RUnlock()
	if !active || sessionID == "" {
		return errors.New("当前没有正在执行的桌面发布任务")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	return c.sidecar.PublishResume(ctx, sessionID)
}

func (c *PublishCoordinator) CancelActive() error {
	if c == nil {
		return errors.New("桌面发布主 Agent 不可用")
	}
	c.mu.RLock()
	cancel, active := c.taskCancel, c.view.Active
	c.mu.RUnlock()
	if !active || cancel == nil {
		return errors.New("当前没有正在执行的桌面发布任务")
	}
	c.mu.Lock()
	c.taskStopped = true
	c.mu.Unlock()
	cancel()
	return nil
}

// StartBatch grants this process one explicit user-authorized drain of the
// currently available desktop queue. The grant is intentionally in-memory: a
// restart may recover an interrupted attempt, but must never begin claiming new
// work without another click.
func (c *PublishCoordinator) StartBatch() error {
	if !regularPublishingEnabled {
		return errors.New("验收模拟包已关闭正式发布队列")
	}
	if c == nil {
		return errors.New("桌面发布主 Agent 不可用")
	}
	c.mu.Lock()
	if c.cancel == nil || c.done == nil {
		c.mu.Unlock()
		return errors.New("桌面发布主 Agent 尚未启动")
	}
	if c.view.Active || c.view.BatchActive {
		c.mu.Unlock()
		return errors.New("桌面发布批次正在执行")
	}
	if !c.view.CanStart {
		c.mu.Unlock()
		return errors.New("当前环境尚未满足开始发布条件")
	}
	c.view.CanStart = false
	c.view.BatchActive = true
	c.view.BatchProcessed = 0
	c.view.BatchSucceeded = 0
	c.view.BatchFailed = 0
	c.view.BatchUnknown = 0
	c.view.UnknownIDs = nil
	c.emptyBatchStep = ""
	c.batchGeneration++
	c.view.Status = "batch_starting"
	c.view.ControlMode = "agent"
	c.view.CurrentStep = "正在领取本轮桌面发布任务"
	c.view.LastError = ""
	c.view.FinalValidation = nil
	c.view.UpdatedAt = time.Now()
	wake := c.batchWake
	c.mu.Unlock()
	if wake != nil {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	return nil
}

// StopBatch revokes the current drain grant and, when a task is active,
// cancels that task through the normal release/checkpoint safety path.
func (c *PublishCoordinator) StopBatch() error {
	if c == nil {
		return errors.New("桌面发布主 Agent 不可用")
	}
	c.mu.Lock()
	if !c.view.BatchActive {
		c.mu.Unlock()
		return errors.New("当前没有正在执行的桌面发布批次")
	}
	c.view.BatchActive = false
	c.batchGeneration++
	c.view.CanStart = !c.view.Active
	c.view.LastError = ""
	if c.view.Active {
		c.taskStopped = true
		c.view.Status = "stopping"
		c.view.CurrentStep = "正在安全停止当前任务及本轮发布"
		cancel := c.taskCancel
		c.view.UpdatedAt = time.Now()
		c.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return nil
	}
	c.view.Status = "idle"
	c.view.ControlMode = "agent"
	c.view.CurrentStep = "本轮已停止，等待手动开始下一轮"
	c.view.UpdatedAt = time.Now()
	c.mu.Unlock()
	return nil
}

// attachLocalTaskControl exposes the same pause/resume/cancel controls used by
// claimed tasks to the internal dry-run. The coordinator loop is stopped before
// this is called, so a non-empty task session is always a fail-closed conflict.
// Keeping this ownership in PublishCoordinator prevents the WebView from
// talking to the sidecar directly.
func (c *PublishCoordinator) attachLocalTaskControl(sessionID string, cancel context.CancelFunc) error {
	if c == nil || strings.TrimSpace(sessionID) == "" || cancel == nil {
		return errors.New("内部 dry-run 控制会话无效")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.taskSession != "" || c.taskCancel != nil {
		return errors.New("桌面发布主 Agent 已有活动控制会话")
	}
	c.taskSession = sessionID
	c.taskCancel = cancel
	c.taskStopped = false
	c.taskLeaseLost = false
	return nil
}

func (c *PublishCoordinator) detachLocalTaskControl(sessionID string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.taskSession == sessionID {
		c.taskSession = ""
		c.taskCancel = nil
		c.taskStopped = false
		c.taskLeaseLost = false
	}
	c.mu.Unlock()
}

func (c *PublishCoordinator) update(update func(*PublishAgentView)) {
	c.mu.Lock()
	update(&c.view)
	c.view.UpdatedAt = time.Now()
	c.mu.Unlock()
}

func (c *PublishCoordinator) loop(ctx context.Context) {
	idlePeriod := c.idlePeriod
	if idlePeriod <= 0 {
		idlePeriod = publishIdlePeriod
	}
	for ctx.Err() == nil {
		// The desktop app is single-instance. Directories left here belong to a
		// completed/interrupted attempt. A cleanup failure blocks new claims and is
		// retried on the next loop without exposing sensitive paths in the UI.
		if err := c.cleanupPublishAssets(); err != nil {
			c.setIdleError(err)
			if !waitContext(ctx, idlePeriod) {
				return
			}
			continue
		}
		// A journal is written before each cloud state transition. Recover it
		// before heartbeating or claiming another task so a process restart cannot
		// strand an acknowledged sidecar event or run two attempts locally.
		if err := c.recoverJournal(ctx); err != nil {
			c.setIdleError(err)
			if !waitContext(ctx, idlePeriod) {
				return
			}
			continue
		}
		client, err := c.app.client()
		if err != nil {
			c.setIdleError(err)
			if !waitContext(ctx, idlePeriod) {
				return
			}
			continue
		}
		heartbeatCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		control, err := client.ExecutorHeartbeat(heartbeatCtx, version.Client)
		cancel()
		if err != nil {
			c.setIdleError(err)
			if !waitContext(ctx, idlePeriod) {
				return
			}
			continue
		}
		c.mu.RLock()
		journalQuarantined := c.journalQuarantined
		c.mu.RUnlock()
		if control != nil && control.Status == "running" {
			// The loop has no active local task here. A server-side running lease
			// therefore belongs to an interrupted/ambiguous claim. Device heartbeat
			// deliberately does not renew it; wait for authoritative expiry recovery
			// instead of claiming or allowing a new manual batch meanwhile.
			c.update(func(view *PublishAgentView) {
				view.Active = false
				view.CanStart = false
				view.BatchActive = false
				view.Status = "claim_recovery_wait"
				view.ControlMode = "paused"
				view.CurrentStep = "等待服务端安全回收未确认的任务租约"
				view.LastError = "任务领取结果尚未确认，暂不领取其他任务"
			})
			if !waitContext(ctx, idlePeriod) {
				return
			}
			continue
		}
		if journalQuarantined {
			// Only an explicit idle result from the authoritative server clears a
			// corrupt-journal quarantine. Nil or an unfamiliar status is not proof
			// that the old attempt is safe to replace.
			if control == nil || control.Status != "idle" {
				c.update(func(view *PublishAgentView) {
					view.Active = false
					view.CanStart = false
					view.BatchActive = false
					view.Status = "journal_recovery_wait"
					view.ControlMode = "paused"
					view.CurrentStep = "等待服务端确认遗留任务已安全回收"
					view.LastError = "本地安全日志无法校验，暂不领取其他任务"
				})
				if !waitContext(ctx, idlePeriod) {
					return
				}
				continue
			}
			c.mu.Lock()
			c.journalQuarantined = false
			c.mu.Unlock()
		}
		if c.app.hasActiveSession() {
			c.update(func(view *PublishAgentView) {
				view.CanStart = false
				view.Status = "waiting_for_login_window"
				view.CurrentStep = "等待账号登录窗口关闭"
				view.LastError = ""
			})
			if !waitContext(ctx, idlePeriod) {
				return
			}
			continue
		}
		browserStatus := c.app.currentBrowser()
		if !browserStatus.Available {
			c.update(func(view *PublishAgentView) {
				view.CanStart = false
				view.Status = "browser_unavailable"
				view.CurrentStep = "未检测到 Google Chrome"
				view.LastError = "请安装或更新 Google Chrome"
			})
			if !waitContext(ctx, idlePeriod) {
				return
			}
			continue
		}
		if err := c.sidecar.SetBrowserPath(browserStatus.ExecutablePath); err != nil {
			c.setIdleError(err)
			if !waitContext(ctx, idlePeriod) {
				return
			}
			continue
		}
		c.mu.RLock()
		batchActive := c.view.BatchActive
		c.mu.RUnlock()
		if !batchActive {
			c.update(func(view *PublishAgentView) {
				view.Active = false
				view.CanStart = true
				view.Status = "idle"
				view.ControlMode = "agent"
				if view.BatchProcessed > 0 {
					view.CurrentStep = "本轮已完成，等待手动开始下一轮"
				} else if c.emptyBatchStep != "" {
					view.CurrentStep = c.emptyBatchStep
				} else {
					view.CurrentStep = "等待手动开始桌面发布"
				}
				view.LastError = ""
			})
			if !c.waitForBatch(ctx, idlePeriod) {
				return
			}
			continue
		}
		// Login/open sessions and desktop publishing share one visible browser
		// capacity. Serialize the final recheck and cloud claim with App's login
		// launch path so neither side can pass an earlier check concurrently.
		if !c.app.launchMu.TryLock() {
			if !waitContext(ctx, 250*time.Millisecond) {
				return
			}
			continue
		}
		if c.app.hasActiveSession() {
			c.app.launchMu.Unlock()
			c.update(func(view *PublishAgentView) {
				view.CanStart = false
				view.Status = "waiting_for_login_window"
				view.CurrentStep = "等待账号登录窗口关闭"
				view.LastError = ""
			})
			if !waitContext(ctx, idlePeriod) {
				return
			}
			continue
		}
		c.mu.RLock()
		claimGeneration := c.batchGeneration
		c.mu.RUnlock()
		claimCtx, claimCancel := context.WithTimeout(ctx, 15*time.Second)
		claimResult, err := client.ClaimPublishTask(claimCtx, version.Client, true)
		claimCancel()
		var task *api.PublishTask
		if claimResult != nil {
			task = claimResult.Task
			c.recordPreStartFailures(claimGeneration, claimResult.FailedBeforeStart)
		}
		claimAuthorized := false
		if task != nil {
			c.mu.Lock()
			claimAuthorized = c.claimAuthorizedLocked(claimGeneration)
			if claimAuthorized {
				c.view.Active = true
				c.view.CanStart = false
				c.view.RecordID = task.RecordID
				c.view.ArticleID = task.Article.ID
				c.view.ArticleTitle = task.Article.Title
				c.view.AccountID = task.Account.ID
				c.view.AccountName = task.Account.AccountName
				c.view.PlatformCode = task.PlatformCode
				c.view.FinalSubmitMode = ""
				c.view.Status = "starting"
				c.view.CurrentStep = "已领取任务，正在启动子 Agent"
				c.view.UpdatedAt = time.Now()
			}
			c.mu.Unlock()
		}
		c.app.launchMu.Unlock()
		if err != nil {
			// A timed-out claim may already have created a server-side lease even
			// though this process never received the task identity. Re-running
			// claim under the same batch grant could release/reclaim that attempt
			// and become an automatic retry. Revoke the grant and wait for another
			// explicit StartBatch instead.
			c.stopBatchAfterUncertainClaim(err)
		} else if task != nil && !claimAuthorized {
			c.releaseUnstartedClaim(ctx, task)
			continue
		} else if task != nil {
			if task.FinalSubmitMode != "auto_final" {
				// An older server ignores batch_auto_final and could return a
				// manual task. Release it before opening the browser instead of
				// silently switching this one-click batch to per-article clicks.
				if !c.releaseUnstartedClaim(ctx, task, false) {
					continue
				}
				c.update(func(view *PublishAgentView) {
					view.Active = false
					view.BatchActive = false
					view.CanStart = false
					view.Status = "unsupported_submit_mode"
					view.ControlMode = "paused"
					view.CurrentStep = "服务端尚未支持本轮自动提交，已安全停止"
					view.LastError = "请更新服务端后重新开始；当前任务尚未打开浏览器"
				})
				continue
			}
			outcome := c.execute(ctx, task, claimGeneration)
			c.recordBatchOutcome(outcome)
			continue
		} else {
			c.update(func(view *PublishAgentView) {
				if view.BatchProcessed == 0 {
					c.emptyBatchStep = emptyClaimStep(claimResult)
				}
				view.Active = false
				view.CanStart = true
				view.BatchActive = false
				view.RecordID = 0
				view.ArticleID = 0
				view.ArticleTitle = ""
				view.AccountID = 0
				view.AccountName = ""
				view.PlatformCode = ""
				view.FinalSubmitMode = ""
				view.CurrentAgent = ""
				view.Status = "idle"
				view.ControlMode = "agent"
				view.ProgressPercent = 0
				if view.BatchProcessed == 0 {
					view.CurrentStep = c.emptyBatchStep
				} else {
					view.CurrentStep = "本轮已完成，等待手动开始下一轮"
				}
				view.LastError = ""
			})
		}
		if !waitContext(ctx, idlePeriod) {
			return
		}
	}
}

func emptyClaimStep(result *api.PublishClaimResult) string {
	if result == nil || result.PendingDesktop <= 0 {
		return "当前没有可领取的桌面发布任务"
	}
	step := fmt.Sprintf("有 %d 条桌面任务排队，但当前无法领取", result.PendingDesktop)
	if reason := strings.TrimSpace(result.BlockedReason); reason != "" {
		step += "：" + reason
	}
	return step
}

func (c *PublishCoordinator) claimAuthorizedLocked(generation uint64) bool {
	return c.view.BatchActive && c.batchGeneration == generation
}

func (c *PublishCoordinator) releaseUnstartedClaim(parent context.Context, task *api.PublishTask, cancelRecord ...bool) bool {
	cancelled := len(cancelRecord) == 0 || cancelRecord[0]
	journal := publishJournal{RecordID: task.RecordID, AttemptID: task.AttemptID, LeaseID: task.LeaseID}
	eventType := "publish_released"
	if cancelled {
		eventType = "publish_cancelled"
	}
	event := taskEvent(task, 1, "PublishCoordinator", eventType, c.View())
	journal.PendingEvents = []api.PublishTaskEvent{event}
	if err := c.saveJournal(journal); err != nil {
		c.failClosedJournal(err)
		return false
	}
	releaseCtx, cancel := context.WithTimeout(parent, 8*time.Second)
	err := c.releaseTask(releaseCtx, task, 1, cancelled)
	cancel()
	if err != nil {
		c.setIdleError(errors.New("停止批次后的任务租约尚未释放，将自动重试"))
		return false
	}
	if err := c.store.Delete(publishJournalName); err != nil {
		c.failClosedJournal(err)
		return false
	}
	return true
}

func (c *PublishCoordinator) waitForBatch(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	case <-c.batchWake:
		return true
	}
}

func (c *PublishCoordinator) recordBatchOutcome(outcome publishBatchOutcome) {
	c.update(func(view *PublishAgentView) {
		switch outcome {
		case publishOutcomeSuccess:
			view.BatchProcessed++
			view.BatchSucceeded++
		case publishOutcomeFailed:
			view.BatchProcessed++
			view.BatchFailed++
		case publishOutcomeUnknown:
			view.BatchProcessed++
			view.BatchUnknown++
			if view.RecordID > 0 {
				view.UnknownIDs = append(view.UnknownIDs, view.RecordID)
			}
		case publishOutcomeBlocked:
			// An unresolved release, lease or local journal must end this drain
			// grant. Recovery may continue, but no new work is claimed until the
			// user explicitly starts another batch.
			view.BatchActive = false
			view.CanStart = false
		}
	})
}

func (c *PublishCoordinator) recordPreStartFailures(generation, count uint64) {
	if count == 0 {
		return
	}
	c.mu.Lock()
	if c.claimAuthorizedLocked(generation) {
		c.view.BatchProcessed += count
		c.view.BatchFailed += count
		c.view.UpdatedAt = time.Now()
	}
	c.mu.Unlock()
}

func (c *PublishCoordinator) stopBatchAfterUncertainClaim(err error) {
	c.mu.Lock()
	c.view.Active = false
	c.view.CanStart = false
	c.view.BatchActive = false
	c.batchGeneration++
	c.view.Status = "claim_uncertain"
	c.view.ControlMode = "paused"
	c.view.CurrentStep = "任务领取结果无法确认，本轮已停止；请确认网络后重新开始"
	c.view.LastError = err.Error()
	c.view.UpdatedAt = time.Now()
	c.mu.Unlock()
}

func (c *PublishCoordinator) cleanupPublishAssets() error {
	rootFn := c.assetRoot
	if rootFn == nil {
		rootFn = publishAssetRoot
	}
	root, err := rootFn()
	if err == nil {
		remove := c.removeAll
		if remove == nil {
			remove = os.RemoveAll
		}
		err = cleanupAllPublishAssetDirsWith(root, remove)
	}
	if err != nil {
		return errors.New("清理桌面发布临时素材失败，将自动重试")
	}
	return nil
}

func (c *PublishCoordinator) execute(parent context.Context, task *api.PublishTask, claimGenerations ...uint64) publishBatchOutcome {
	finalSubmitMode, sidecarControlMode, modeErr := resolveFinalSubmitMode(task.FinalSubmitMode, version.Client)
	if modeErr != nil {
		c.releaseUnstartedClaim(parent, task)
		c.update(func(view *PublishAgentView) {
			view.Active = false
			view.BatchActive = false
			view.CanStart = false
			view.Status = "unsupported_submit_mode"
			view.ControlMode = "paused"
			view.CurrentStep = "服务端下发了不支持的最终提交模式，本轮已停止"
			view.LastError = modeErr.Error()
		})
		return publishOutcomeBlocked
	}
	ctx, cancel := context.WithCancel(parent)
	c.mu.Lock()
	// StopBatch may race with the short hand-off between a successful cloud
	// claim and installing taskCancel. Re-check the original grant while
	// holding the same mutex used by StopBatch; never start the sidecar after
	// the user has revoked that grant.
	claimRevoked := c.taskStopped
	if len(claimGenerations) > 0 {
		claimRevoked = claimRevoked || !c.claimAuthorizedLocked(claimGenerations[0])
	}
	if claimRevoked {
		c.mu.Unlock()
		cancel()
		c.releaseUnstartedClaim(parent, task)
		return publishOutcomeBlocked
	}
	c.taskCancel = cancel
	c.taskSession = task.AttemptID
	c.taskLeaseLost = false
	c.taskSequence.Store(0)
	c.mu.Unlock()
	defer cancel()
	defer func() {
		c.mu.Lock()
		if c.taskSession == task.AttemptID {
			c.taskCancel = nil
			c.taskSession = ""
			c.taskStopped = false
			c.taskLeaseLost = false
		}
		c.mu.Unlock()
	}()
	c.update(func(view *PublishAgentView) {
		view.Active = true
		view.CanStart = false
		view.RecordID = task.RecordID
		view.ArticleID = task.Article.ID
		view.ArticleTitle = task.Article.Title
		view.AccountID = task.Account.ID
		view.AccountName = task.Account.AccountName
		view.PlatformCode = task.PlatformCode
		view.FinalSubmitMode = finalSubmitMode
		view.CurrentAgent = "PreflightAgent"
		view.CurrentStep = "校验桌面任务身份与最终提交风险"
		view.ControlMode = "agent"
		view.ProgressPercent = 1
		view.Status = "running"
		view.LastError = ""
	})
	journal := publishJournal{RecordID: task.RecordID, AttemptID: task.AttemptID, LeaseID: task.LeaseID,
		PlatformCode: task.PlatformCode, UpdatedAt: time.Now()}
	if err := c.saveJournal(journal); err != nil {
		c.failClosedJournal(err)
		return publishOutcomeBlocked
	}
	control, renewErr := c.renewLease(ctx, task)
	if renewErr != nil && authoritativeJournalRejection(renewErr) {
		c.markLeaseLost(cancel)
		c.discardRejectedJournal()
		return publishOutcomeBlocked
	}
	if renewErr == nil && control != nil && control.CancelRequested {
		cancel()
	}
	leaseCtx, stopLease := context.WithCancel(ctx)
	leaseDone := make(chan struct{})
	go func() {
		defer close(leaseDone)
		c.renewLeaseLoop(leaseCtx, cancel, task)
	}()
	defer func() {
		stopLease()
		<-leaseDone
	}()
	if ctx.Err() != nil {
		return c.handleTaskCancellation(task, &journal, false)
	}
	if err := c.reportCoordinatorStep(ctx, task, &journal, "PreflightAgent", "校验桌面任务身份与最终提交风险", 3); err != nil {
		return publishOutcomeBlocked
	}
	if strings.TrimSpace(task.CheckpointChallenge) == "" {
		if c.failBeforeSubmit(ctx, task, &journal, "PreflightAgent", "checkpoint_challenge_missing", "任务缺少最终提交挑战值") {
			return publishOutcomeFailed
		}
		return publishOutcomeBlocked
	}
	if err := c.reportCoordinatorStep(ctx, task, &journal, "AssetAgent", "创建任务隔离目录并下载校验素材", 5); err != nil {
		return publishOutcomeBlocked
	}
	rootFn := c.assetRoot
	if rootFn == nil {
		rootFn = publishAssetRoot
	}
	assetRoot, err := rootFn()
	if err == nil {
		err = os.MkdirAll(assetRoot, 0o700)
	}
	if err != nil {
		if c.failBeforeSubmit(ctx, task, &journal, "AssetAgent", "asset_prepare_failed", err.Error()) {
			return publishOutcomeFailed
		}
		return publishOutcomeBlocked
	}
	temporaryDir, err := os.MkdirTemp(assetRoot, fmt.Sprintf("task-%d-", task.RecordID))
	if err != nil {
		if c.failBeforeSubmit(ctx, task, &journal, "AssetAgent", "asset_prepare_failed", err.Error()) {
			return publishOutcomeFailed
		}
		return publishOutcomeBlocked
	}
	_ = os.Chmod(temporaryDir, 0o700)
	defer c.removeTaskAssetDir(temporaryDir)

	article, assets, err := c.prepareAssets(ctx, task, temporaryDir)
	if err != nil {
		if ctx.Err() != nil {
			return c.handleTaskCancellation(task, &journal, false)
		}
		if c.failBeforeSubmit(ctx, task, &journal, "AssetAgent", "asset_prepare_failed", err.Error()) {
			return publishOutcomeFailed
		}
		return publishOutcomeBlocked
	}
	if err := c.reportCoordinatorStep(ctx, task, &journal, "AssetAgent", "素材下载与 SHA-256 校验完成", 10); err != nil {
		return publishOutcomeBlocked
	}
	// The Python child owns a session-local sequence beginning at one. Cloud
	// events emitted by the Go coordinator already consumed the leading task
	// sequence numbers, so translate every child event by this immutable offset.
	sidecarSequenceOffset := journal.EventSequence
	params := sidecar.PublishStartParams{
		SessionID: task.AttemptID, PlatformCode: task.PlatformCode, TaskChallenge: task.CheckpointChallenge,
		HumanControlMode: sidecarControlMode,
		Account:          publishAccountFromTask(task.Account),
		Article:          article, Assets: assets, DeclareAIGenerated: task.DeclareAIGenerated,
	}
	if task.ScheduledAt != nil {
		params.ScheduleAt = task.ScheduledAt.UTC().Format(time.RFC3339)
	}
	startCtx, startCancel := context.WithTimeout(ctx, 30*time.Second)
	_, err = c.sidecar.PublishStart(startCtx, params)
	startCancel()
	params.Account = sidecar.PublishAccount{}
	if err != nil {
		// publishStart may have reached the sidecar even when its reply timed out.
		// Always address the deterministic session id and tear it down before the
		// cloud attempt can be released/retried.
		c.stopSidecarSession(task.AttemptID)
		if ctx.Err() != nil {
			return c.handleTaskCancellation(task, &journal, false)
		}
		if c.failBeforeSubmit(ctx, task, &journal, "PreflightAgent", "sidecar_start_failed", err.Error()) {
			return publishOutcomeFailed
		}
		return publishOutcomeBlocked
	}
	defer func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = c.sidecar.PublishClose(closeCtx, task.AttemptID)
		closeCancel()
	}()

	pollPeriod := c.pollPeriod
	if pollPeriod <= 0 {
		pollPeriod = publishPollPeriod
	}
	pollTicker := time.NewTicker(pollPeriod)
	defer pollTicker.Stop()
	checkpointed := false
	terminal := false
	terminalOutcome := publishOutcomeBlocked
	statusFailures := 0
	for !terminal {
		select {
		case <-ctx.Done():
			return c.handleTaskCancellation(task, &journal, true)
		case <-pollTicker.C:
			statusCtx, statusCancel := context.WithTimeout(ctx, 10*time.Second)
			afterSidecarSequence := journal.EventSequence - sidecarSequenceOffset
			status, statusErr := c.sidecar.PublishStatus(statusCtx, task.AttemptID, afterSidecarSequence)
			statusCancel()
			if statusErr != nil {
				statusFailures++
				if statusFailures >= 3 {
					// Never release a pre-submit sidecar failure back to pending
					// while this batch grant is active: the next claim could select
					// the same record and become an automatic retry.
					if !checkpointed {
						c.stopSidecarSession(task.AttemptID)
						if c.failBeforeSubmit(ctx, task, &journal, "PreflightAgent", "desktop_sidecar_unavailable", "桌面发布子 Agent 无响应") {
							return publishOutcomeFailed
						}
						return publishOutcomeBlocked
					}
					cancel()
				}
				continue
			}
			statusFailures = 0
			translateSidecarEventSequences(status, sidecarSequenceOffset)
			var applyErr error
			terminal, checkpointed, applyErr = c.applyStatus(ctx, task, status, &journal, checkpointed)
			if applyErr != nil {
				c.failClosedJournal(applyErr)
				c.stopSidecarSession(task.AttemptID)
				return publishOutcomeBlocked
			}
			if terminal {
				terminalOutcome = confirmedTerminalOutcome(status.Events, checkpointed)
			}
		}
	}
	if err := c.store.Delete(publishJournalName); err != nil {
		c.failClosedJournal(err)
		return publishOutcomeBlocked
	}
	return terminalOutcome
}

func confirmedTerminalOutcome(events []sidecar.PublishEvent, checkpointed bool) publishBatchOutcome {
	for index := len(events) - 1; index >= 0; index-- {
		switch events[index].EventType {
		case "publish_complete":
			return publishOutcomeSuccess
		case "publish_failed":
			code, _ := events[index].Payload["code"].(string)
			if checkpointed && !authoritativePostCheckpointFailure(code) {
				return publishOutcomeUnknown
			}
			return publishOutcomeFailed
		}
	}
	return publishOutcomeBlocked
}

func (c *PublishCoordinator) renewLease(ctx context.Context, task *api.PublishTask) (*api.PublishControl, error) {
	client, err := c.app.client()
	if err != nil {
		return nil, err
	}
	renewCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	event := taskEvent(task, c.taskSequence.Load(), "PublishCoordinator", "lease_renew", c.View())
	return client.RenewPublishLease(renewCtx, task.RecordID, event)
}

func (c *PublishCoordinator) renewLeaseLoop(ctx context.Context, cancelTask context.CancelFunc, task *api.PublishTask) {
	period := c.leasePeriod
	if period <= 0 {
		period = publishLeasePeriod
	}
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			control, err := c.renewLease(ctx, task)
			if err != nil {
				if authoritativeJournalRejection(err) {
					c.markLeaseLost(cancelTask)
					return
				}
				continue
			}
			if control != nil && control.CancelRequested {
				cancelTask()
				return
			}
		}
	}
}

func (c *PublishCoordinator) markLeaseLost(cancel context.CancelFunc) {
	c.mu.Lock()
	c.taskLeaseLost = true
	c.mu.Unlock()
	cancel()
}

func (c *PublishCoordinator) handleTaskCancellation(task *api.PublishTask, journal *publishJournal, sidecarStarted bool) publishBatchOutcome {
	if sidecarStarted {
		c.stopSidecarSession(task.AttemptID)
	}
	c.mu.RLock()
	leaseLost, stoppedByUser := c.taskLeaseLost, c.taskStopped
	c.mu.RUnlock()
	if leaseLost {
		c.discardRejectedJournal()
		return publishOutcomeBlocked
	}
	releaseType := "publish_released"
	if stoppedByUser {
		releaseType = "publish_cancelled"
	}
	releaseEvent := taskEvent(task, journal.EventSequence+1, "PublishCoordinator", releaseType, c.View())
	journal.PendingEvents = upsertPendingEvent(journal.PendingEvents, releaseEvent)
	if err := c.saveJournal(*journal); err != nil {
		c.failClosedJournal(err)
		return publishOutcomeBlocked
	}
	releaseCtx, releaseCancel := context.WithTimeout(context.Background(), 5*time.Second)
	err := c.releaseTask(releaseCtx, task, journal.EventSequence+1, stoppedByUser)
	releaseCancel()
	if err == nil {
		if deleteErr := c.store.Delete(publishJournalName); deleteErr != nil {
			c.failClosedJournal(deleteErr)
			return publishOutcomeBlocked
		}
		if journal.Checkpointed {
			c.finishView("unknown", "最终提交结果未知，请人工核验", "最终提交已开始但结果未知，禁止自动重试")
			return publishOutcomeUnknown
		}
		c.finishView("cancelled", "当前任务已安全停止", "")
	}
	return publishOutcomeBlocked
}

func (c *PublishCoordinator) discardRejectedJournal() {
	if err := c.store.Delete(publishJournalName); err != nil {
		c.failClosedJournal(err)
		return
	}
	c.finishView("lease_lost", "任务租约已失效，已停止本地执行", "")
}

func (c *PublishCoordinator) stopSidecarSession(sessionID string) {
	cancelCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = c.sidecar.PublishCancel(cancelCtx, sessionID)
	cancel()
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = c.sidecar.PublishClose(closeCtx, sessionID)
	closeCancel()
}

func (c *PublishCoordinator) removeTaskAssetDir(directory string) {
	remove := c.removeAll
	if remove == nil {
		remove = os.RemoveAll
	}
	if err := remove(directory); err != nil {
		c.update(func(view *PublishAgentView) {
			view.Status = "cleanup_pending"
			view.CurrentStep = "临时素材清理失败，将自动重试"
			view.LastError = "临时素材清理失败，将自动重试"
		})
	}
}

func (c *PublishCoordinator) failClosedJournal(_ error) {
	c.update(func(view *PublishAgentView) {
		view.Active = false
		view.Status = "storage_error"
		view.ControlMode = "paused"
		view.CurrentStep = "安全日志保存失败，已停止任务"
		view.LastError = "无法安全保存发布状态；未继续执行关键状态转换"
	})
}

func (c *PublishCoordinator) applyStatus(ctx context.Context, task *api.PublishTask, status *sidecar.PublishStatus, journal *publishJournal, checkpointed bool) (bool, bool, error) {
	if status == nil {
		return false, checkpointed, nil
	}
	safeStep := status.CurrentStep
	for _, event := range status.Events {
		if isFinalValidationFailureEvent(event, desktopFailureCodeForEvent(status, event)) {
			safeStep = "最终提交前校验未通过"
			break
		}
	}
	c.update(func(view *PublishAgentView) {
		view.CurrentAgent, view.CurrentStep, view.ControlMode = status.CurrentAgent, safeStep, status.ControlMode
		view.ProgressPercent, view.Status, view.LastError = status.Progress, status.Status, ""
	})
	// The cloud checkpoint may have succeeded while the acknowledgement RPC to
	// the sidecar was interrupted. The sidecar deliberately remains blocked;
	// repeat only the acknowledgement, never the checkpoint or final click.
	if status.CheckpointRequested && checkpointed && !containsCheckpointRequest(status.Events) {
		ackCtx, ackCancel := context.WithTimeout(ctx, 5*time.Second)
		err := c.sidecar.PublishCheckpointAck(ackCtx, task.AttemptID)
		ackCancel()
		if err != nil {
			return false, checkpointed, nil
		}
	}
	for eventIndex := range status.Events {
		event := status.Events[eventIndex]
		if event.Sequence != journal.EventSequence+1 {
			return false, checkpointed, nil
		}
		if event.EventType == "checkpoint_request" {
			payload, _ := json.Marshal(event.Payload)
			var checkpointErr error
			failureCode, failureStep := "checkpoint_identity_mismatch", "最终提交前文章身份校验失败"
			if task.FinalSubmitMode == "auto_final" && event.Payload["submitInitiator"] != "agent" {
				checkpointErr = errors.New("自动最终提交期间检测到人工提交意图，已停止本次任务")
				failureCode, failureStep = "desktop_pre_submit_validation_failed", "自动最终提交已被人工操作打断"
			} else if task.FinalSubmitMode != "auto_final" && event.Payload["submitInitiator"] != "human" {
				checkpointErr = errors.New("人工最终提交模式缺少人工点击意图，已停止本次任务")
				failureCode, failureStep = "desktop_pre_submit_validation_failed", "人工最终提交缺少人工点击意图"
			} else {
				checkpointErr = validateCheckpointPayload(payload, task.Article.ID, task.CheckpointChallenge)
			}
			if checkpointErr != nil {
				c.stopSidecarSession(task.AttemptID)
				event.AgentName = "PreflightAgent"
				event.EventType = "publish_failed"
				event.ControlMode = "paused"
				event.CurrentStep = failureStep
				event.Payload = map[string]any{"code": failureCode, "failureStage": "pre_submit"}
				status.Result = &sidecar.PublishResult{
					ErrorCode: failureCode, ErrorDetail: checkpointErr.Error(),
				}
				// execute derives the batch outcome from the acknowledged status
				// events after applyStatus returns. Persist the fail-closed rewrite in
				// that authoritative slice rather than mutating only the range copy.
				status.Events[eventIndex] = event
			}
		}
		publishedURL := ""
		if status.Result != nil {
			publishedURL = firstNonEmpty(status.Result.URL, status.Result.PreviewURL)
			if status.Result.PlatformPostID == "" && status.Result.URL == "" {
				// A preview or draft link is not a public identity for the
				// private-receipt path.
				publishedURL = ""
			}
			if strings.EqualFold(strings.TrimSpace(task.PlatformCode), "zhihu") ||
				strings.EqualFold(strings.TrimSpace(task.PlatformCode), "eastmoney") {
				publishedURL = status.Result.URL
			}
		}
		evidenceOK := false
		if event.EventType == "publish_complete" && checkpointed && journal.Checkpointed && status.Result != nil {
			status.Result.PlatformPostID, publishedURL, evidenceOK = normalizeDesktopCompletionEvidence(
				task.PlatformCode, status.Result.PlatformPostID, publishedURL, status.Result.SubmissionReceipt,
			)
			if evidenceOK {
				status.Result.URL = publishedURL
			}
			if !evidenceOK {
				publishedURL = ""
			}
		}
		if event.EventType == "publish_complete" && checkpointed && journal.Checkpointed &&
			!evidenceOK {
			// A post-checkpoint result needs a platform-bound public identity or
			// an explicitly scoped receipt for this single final submit. Otherwise
			// preserve the unknown path rather than guessing success.
			event.AgentName = "ResultVerifierAgent"
			event.EventType = "publish_failed"
			event.ControlMode = "paused"
			event.CurrentStep = "平台成功回执缺少稳定文章标识"
			event.Payload = map[string]any{"code": "submit_result_unknown", "failureStage": "post_checkpoint"}
			status.Result = &sidecar.PublishResult{
				ErrorCode: "submit_result_unknown", ErrorDetail: "平台成功回执缺少稳定文章标识，需要人工核验",
			}
			status.Events[eventIndex] = event
		}
		cloudEvent := api.PublishTaskEvent{AttemptID: task.AttemptID, LeaseID: task.LeaseID,
			EventSequence: event.Sequence, AgentName: event.AgentName, EventType: event.EventType,
			ControlMode: event.ControlMode, CurrentStep: event.CurrentStep, ProgressPercent: event.Progress,
			OccurredAt: event.OccurredAt}
		if cloudEvent.OccurredAt.IsZero() {
			cloudEvent.OccurredAt = time.Now()
		}
		if event.Payload != nil {
			cloudEvent.Payload, _ = json.Marshal(event.Payload)
		}
		if event.EventType == "publish_failed" {
			code, message := desktopFailure(status)
			code = desktopFailureCodeForEvent(status, event)
			diagnostic := finalValidationFailure(event, code, checkpointed, task.RecordID)
			finalValidation := isFinalValidationFailureEvent(event, code)
			if finalValidation {
				message = "最终提交前校验未通过，本次任务已停止"
				cloudEvent.CurrentStep = "最终提交前校验未通过"
			}
			// Keep the sidecar's sanitized failureStage while making the
			// authoritative result code/message win. Never copy raw exception,
			// URL, DOM, cookie or storage data into the cloud event journal.
			failurePayload := make(map[string]any, len(event.Payload)+2)
			if finalValidation {
				failurePayload["failureStage"] = "final_validation"
				if diagnostic != nil {
					failurePayload["finalValidationCheck"] = diagnostic.Check
					failurePayload["finalValidationReason"] = diagnostic.Reason
				}
			} else {
				for key, value := range event.Payload {
					failurePayload[key] = value
				}
			}
			failurePayload["code"] = code
			failurePayload["message"] = message
			cloudEvent.Payload, _ = json.Marshal(failurePayload)
		}
		if event.EventType == "publish_complete" && checkpointed && journal.Checkpointed && status.Result != nil {
			journal.PendingCompletion = &api.PublishCompleteRequest{
				AttemptID: task.AttemptID, LeaseID: task.LeaseID, EventSequence: event.Sequence,
				PlatformPostID:    status.Result.PlatformPostID,
				PublishedURL:      publishedURL,
				SubmissionReceipt: acceptedSubmissionReceipt(status.Result.SubmissionReceipt),
				PublishedAt:       parsePublishedAt(status.Result.PublishedAt),
			}
		}
		journal.PendingEvents = upsertPendingEvent(journal.PendingEvents, cloudEvent)
		if err := c.saveJournal(*journal); err != nil {
			return false, checkpointed, err
		}
		client, err := c.app.client()
		if err != nil {
			return false, checkpointed, nil
		}
		requestCtx, requestCancel := context.WithTimeout(ctx, 10*time.Second)
		switch event.EventType {
		case "checkpoint_request":
			var checkpointResult *api.FinalSubmitCheckpointResponse
			checkpointResult, err = client.FinalSubmitCheckpoint(requestCtx, task.RecordID, cloudEvent)
			if denial := authoritativeCheckpointDenial(err); denial != "" {
				requestCancel()
				c.stopSidecarSession(task.AttemptID)
				switch denial {
				case "publish_lease_conflict":
					// The record is no longer ours; neither a failure event nor a
					// second checkpoint may be sent with this stale lease.
					c.discardRejectedJournal()
					return true, checkpointed, nil
				case "publish_checkpoint_already_started":
					// A different checkpoint already exists. Submission may have
					// started, so close the attempt conservatively as unknown.
					if err = c.closeReplayedCheckpoint(ctx, task, journal, event.Sequence); err != nil {
						return false, true, err
					}
					status.Events = append(status.Events, sidecar.PublishEvent{
						Sequence: event.Sequence + 1, EventType: "publish_failed",
						Payload: map[string]any{"code": "submit_result_unknown"},
					})
					return true, true, nil
				default:
					// Reuse the original event sequence. Persist the failure over
					// the pending checkpoint before reporting it to the server.
					event.AgentName = "PreflightAgent"
					event.EventType = "publish_failed"
					event.ControlMode = "paused"
					event.CurrentStep = "服务端拒绝最终提交检查点"
					failureCode := "desktop_pre_submit_validation_failed"
					if denial == "platform_circuit_open" {
						failureCode = denial
					}
					event.Payload = map[string]any{"code": failureCode, "failureStage": "pre_submit"}
					status.Result = &sidecar.PublishResult{ErrorCode: failureCode, ErrorDetail: "服务端拒绝最终提交，本次任务已停止"}
					status.Events[eventIndex] = event
					return c.applyStatus(ctx, task, status, journal, checkpointed)
				}
			}
			if err == nil && (checkpointResult == nil || !checkpointResult.OK ||
				checkpointResult.Armed == checkpointResult.AlreadyStarted) {
				err = errors.New("最终提交检查点返回了无效的一次性授权状态")
			}
			if err == nil && checkpointResult.AlreadyStarted {
				// The server has already consumed this checkpoint authorization.
				// Never acknowledge the sidecar from a replay response: doing so
				// could turn an old/retried HTTP response into a second final click.
				requestCancel()
				if err = c.closeReplayedCheckpoint(ctx, task, journal, event.Sequence); err != nil {
					return false, true, err
				}
				status.Events = append(status.Events, sidecar.PublishEvent{
					Sequence: event.Sequence + 1, AgentName: "ResultVerifierAgent",
					EventType: "publish_failed", ControlMode: "paused",
					CurrentStep: "最终提交检查点已存在，禁止重复授权",
					Payload:     map[string]any{"code": "submit_result_unknown"},
				})
				return true, true, nil
			}
			if err == nil && checkpointResult.Armed {
				checkpointed = true
				journal.Checkpointed = true
				journal.EventSequence = event.Sequence
				journal.PendingEvents = removePendingEvent(journal.PendingEvents, event.Sequence)
				if err = c.saveJournal(*journal); err != nil {
					break
				}
				c.taskSequence.Store(event.Sequence)
				err = c.sidecar.PublishCheckpointAck(requestCtx, task.AttemptID)
			}
		case "publish_complete":
			if !checkpointed || !journal.Checkpointed || journal.PendingCompletion == nil {
				err = errors.New("缺少最终提交检查点或确定性发布结果")
				break
			}
			err = client.CompletePublishTask(requestCtx, task.RecordID, *journal.PendingCompletion)
			if err == nil {
				journal.EventSequence = event.Sequence
				journal.PendingEvents = removePendingEvent(journal.PendingEvents, event.Sequence)
				journal.PendingCompletion = nil
				if err = c.saveJournal(*journal); err != nil {
					break
				}
				c.taskSequence.Store(event.Sequence)
				requestCancel()
				c.finishView("success", "发布成功", "")
				return true, checkpointed, nil
			}
		case "publish_failed":
			code, message := desktopFailure(status)
			code = desktopFailureCodeForEvent(status, event)
			diagnostic := finalValidationFailure(event, code, checkpointed, task.RecordID)
			if isFinalValidationFailureEvent(event, code) {
				message = "最终提交前校验未通过，本次任务已停止"
			}
			err = client.FailPublishTask(requestCtx, task.RecordID, cloudEvent, code, message)
			if err == nil {
				journal.EventSequence = event.Sequence
				journal.PendingEvents = removePendingEvent(journal.PendingEvents, event.Sequence)
				if err = c.saveJournal(*journal); err != nil {
					break
				}
				c.taskSequence.Store(event.Sequence)
				requestCancel()
				if checkpointed && !authoritativePostCheckpointFailure(code) {
					c.finishView("unknown", "最终提交结果未知，请人工核验", "最终提交已开始但结果未知，禁止自动重试")
				} else {
					step := "发布失败"
					if diagnostic != nil {
						step = "最终提交前校验未通过"
					}
					c.finishView("failed", step, message)
					if diagnostic != nil {
						c.update(func(view *PublishAgentView) { view.FinalValidation = diagnostic })
					}
				}
				return true, checkpointed, nil
			}
		default:
			err = client.PublishTaskEvent(requestCtx, task.RecordID, cloudEvent)
		}
		requestCancel()
		if err != nil {
			if errors.Is(err, errJournalWrite) {
				return false, checkpointed, err
			}
			return false, checkpointed, nil
		}
		journal.EventSequence = event.Sequence
		journal.PendingEvents = removePendingEvent(journal.PendingEvents, event.Sequence)
		journal.UpdatedAt = time.Now()
		if err := c.saveJournal(*journal); err != nil {
			return false, checkpointed, err
		}
		c.taskSequence.Store(event.Sequence)
		c.update(func(view *PublishAgentView) {
			view.CurrentAgent, view.CurrentStep, view.ControlMode = event.AgentName, event.CurrentStep, event.ControlMode
			view.ProgressPercent = event.Progress
		})
	}
	return false, checkpointed, nil
}

func validDesktopPlatformPostID(value string) bool {
	value = strings.TrimSpace(value)
	if len(value) < 3 || len(value) > 120 || strings.ContainsAny(value, "\r\n\t ") {
		return false
	}
	switch strings.ToLower(value) {
	case "published", "unknown", "success", "succeeded", "ok", "true", "false", "none", "null":
		return false
	}
	for _, char := range value {
		if char < 0x20 || char == 0x7f {
			return false
		}
	}
	return true
}

var desktopSuccessPathPatterns = map[string]*regexp.Regexp{
	"csdn":    regexp.MustCompile(`/article/details/([^/]+)(?:/|$)`),
	"jianshu": regexp.MustCompile(`/p/([^/]+)(?:/|$)`),
	"toutiao": regexp.MustCompile(`/(?:article|item)/([^/]+)(?:/|$)`),
	"sohu":    regexp.MustCompile(`/a/([^/]+)(?:/|$)`),
}

var desktopSuccessDomains = map[string]string{
	"baijiahao": "baidu.com",
	"toutiao":   "toutiao.com",
	"csdn":      "csdn.net",
	"jianshu":   "jianshu.com",
	"sohu":      "sohu.com",
}

func acceptedSubmissionReceipt(value string) string {
	switch value {
	case "publish_api_accepted", "scoped_success_ui", "post_submit_content_list", "post_submit_navigation":
		return value
	default:
		return ""
	}
}

var zhihuPublishedArticlePath = regexp.MustCompile(`^/p/([0-9]+)$`)
var eastmoneyPublishedArticlePath = regexp.MustCompile(`^/news/([A-Za-z0-9_-]{3,120})$`)

// Only these sidecar receipts establish collection without a public article
// identity. The checkpoint and publish_complete event are required separately
// by applyStatus and recoverJournal before this evidence is considered.
func acceptedPrivateDesktopReceipt(platformCode, receipt string) bool {
	switch strings.ToLower(strings.TrimSpace(platformCode)) {
	case "csdn", "toutiao", "eastmoney":
		return receipt == "publish_api_accepted"
	case "baijiahao":
		return receipt == "scoped_success_ui"
	default:
		return false
	}
}

// Zhihu's success UI and Eastmoney's article list can predate this submit.
// Only a platform-specific causal receipt and its exact public article URL/ID,
// bound to the checkpointed attempt, can establish a successful completion.
func normalizeDesktopCompletionEvidence(platformCode, reportedID, rawURL, receipt string) (string, string, bool) {
	code := strings.ToLower(strings.TrimSpace(platformCode))
	if reportedID == "" && rawURL == "" {
		return "", "", acceptedPrivateDesktopReceipt(code, receipt)
	}
	if code != "zhihu" && code != "eastmoney" {
		return normalizeDesktopSuccessEvidence(platformCode, reportedID, rawURL)
	}
	if (code == "zhihu" && receipt != "post_submit_navigation") ||
		(code == "eastmoney" && receipt != "publish_api_accepted") {
		return "", "", false
	}
	host := "zhuanlan.zhihu.com"
	path := zhihuPublishedArticlePath
	if code == "eastmoney" {
		host = "caifuhao.eastmoney.com"
		path = eastmoneyPublishedArticlePath
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, host) ||
		u.User != nil || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery ||
		u.Fragment != "" || u.RawFragment != "" {
		return "", "", false
	}
	match := path.FindStringSubmatch(u.Path)
	if len(match) != 2 || !validDesktopPlatformPostID(match[1]) || reportedID != match[1] {
		return "", "", false
	}
	if code == "eastmoney" {
		switch strings.ToLower(match[1]) {
		case "0", "draft", "dry-run", "accepted", "done", "submitted", "successful":
			return "", "", false
		}
	}
	return match[1], "https://" + host + u.Path, true
}

func normalizeDesktopSuccessEvidence(platformCode, reportedID, rawURL string) (string, string, bool) {
	if strings.TrimSpace(rawURL) == "" {
		return "", "", false
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Port() != "" {
		return "", "", false
	}
	code := strings.ToLower(strings.TrimSpace(platformCode))
	domain := desktopSuccessDomains[code]
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if domain == "" || (host != domain && !strings.HasSuffix(host, "."+domain)) {
		return "", "", false
	}
	canonical := *u
	canonical.Scheme = "https"
	canonical.Host = host
	if canonical.Path == "" {
		canonical.Path = "/"
	}
	canonical.RawQuery = canonical.Query().Encode()
	canonical.Fragment = ""
	canonical.RawFragment = ""
	canonical.ForceQuery = false
	canonicalURL := canonical.String()
	extractedID := ""
	if pattern := desktopSuccessPathPatterns[code]; pattern != nil {
		match := pattern.FindStringSubmatch(canonical.Path)
		if len(match) != 2 {
			return "", "", false
		}
		extractedID = match[1]
	} else if code == "baijiahao" && strings.TrimSuffix(canonical.Path, "/") == "/s" {
		extractedID = canonical.Query().Get("id")
		if extractedID == "" {
			extractedID = canonical.Query().Get("nid")
		}
		if extractedID == "" {
			return "", "", false
		}
	} else {
		return "", "", false
	}
	reportedID = strings.TrimSpace(reportedID)
	if extractedID != "" && stableDesktopURLPostID(code, extractedID) {
		if reportedID != "" && reportedID != extractedID {
			return "", "", false
		}
		return extractedID, canonicalURL, true
	}
	fallback := "url:" + canonicalURL
	if !validDesktopPlatformPostID(fallback) || (reportedID != "" && reportedID != fallback) {
		return "", "", false
	}
	return fallback, canonicalURL, true
}

func stableDesktopURLPostID(platformCode, value string) bool {
	switch platformCode {
	case "csdn", "toutiao", "baijiahao":
		if len(value) < 1 {
			return false
		}
		for _, char := range value {
			if char < '0' || char > '9' {
				return false
			}
		}
		return platformCode != "baijiahao" || len(value) >= 6
	case "jianshu":
		return regexp.MustCompile(`^[A-Za-z0-9]+$`).MatchString(value)
	case "sohu":
		return regexp.MustCompile(`^\d+_\d+$`).MatchString(value)
	default:
		return false
	}
}

func containsCheckpointRequest(events []sidecar.PublishEvent) bool {
	for _, event := range events {
		if event.EventType == "checkpoint_request" {
			return true
		}
	}
	return false
}

func translateSidecarEventSequences(status *sidecar.PublishStatus, offset uint64) {
	if status == nil || offset == 0 {
		return
	}
	for index := range status.Events {
		status.Events[index].Sequence += offset
	}
}

func desktopFailure(status *sidecar.PublishStatus) (string, string) {
	code, message := "desktop_publish_failed", "桌面发布执行失败"
	if status != nil && status.Result != nil {
		code = firstNonEmpty(status.Result.ErrorCode, code)
		message = firstNonEmpty(status.Result.ErrorDetail, message)
	}
	return code, message
}

func desktopFailureCodeForEvent(status *sidecar.PublishStatus, event sidecar.PublishEvent) string {
	code, _ := desktopFailure(status)
	if code == "desktop_publish_failed" && event.Payload["code"] == "desktop_pre_submit_validation_failed" {
		return "desktop_pre_submit_validation_failed"
	}
	return code
}

func isFinalValidationFailureEvent(event sidecar.PublishEvent, code string) bool {
	return event.EventType == "publish_failed" && code == "desktop_pre_submit_validation_failed" &&
		event.Payload["failureStage"] == "final_validation"
}

func finalValidationFailure(event sidecar.PublishEvent, code string, checkpointed bool, recordID int64) *FinalValidationFailure {
	if checkpointed || recordID <= 0 || !isFinalValidationFailureEvent(event, code) {
		return nil
	}
	check, _ := event.Payload["finalValidationCheck"].(string)
	reason, _ := event.Payload["finalValidationReason"].(string)
	switch check {
	case "page", "assets", "fingerprint", "manual_target":
	default:
		check = "unknown"
	}
	switch reason {
	case "closed_page", "extra_tab", "origin_changed", "path_changed", "cookies_changed",
		"storage_missing", "structure_changed", "editor_missing", "identity_changed",
		"content_changed", "asset_changed", "target_changed", "probe_error":
	default:
		reason = "unknown"
	}
	return &FinalValidationFailure{RecordID: recordID, Check: check, Reason: reason}
}

func authoritativePostCheckpointFailure(code string) bool {
	switch strings.TrimSpace(code) {
	case "content_rejected", "rate_limit", "account_banned":
		return true
	default:
		return false
	}
}

func validateCheckpointPayload(raw json.RawMessage, articleID int64, taskChallenge string) error {
	var payload struct {
		ArticleID          int64  `json:"articleId"`
		ContentFingerprint string `json:"contentFingerprint"`
		SubmittedTitle     string `json:"submittedTitle"`
		TaskChallenge      string `json:"taskChallenge"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return errors.New("最终提交检查点负载无效")
	}
	if articleID <= 0 || payload.ArticleID != articleID {
		return errors.New("最终提交检查点与任务文章身份不一致")
	}
	if strings.TrimSpace(payload.SubmittedTitle) == "" {
		return errors.New("最终提交检查点缺少最终标题")
	}
	if strings.TrimSpace(taskChallenge) == "" || payload.TaskChallenge == "" || payload.TaskChallenge != taskChallenge {
		return errors.New("最终提交检查点挑战值无效")
	}
	fingerprint := strings.TrimSpace(payload.ContentFingerprint)
	digest, err := hex.DecodeString(fingerprint)
	if err != nil || len(digest) != 32 || fingerprint != strings.ToLower(fingerprint) {
		return errors.New("最终提交内容指纹无效")
	}
	return nil
}

// closeReplayedCheckpoint handles the ambiguous case where the cloud already
// persisted the exact checkpoint but this coordinator has no locally durable
// armed response. The sidecar remains blocked, the browser session is stopped,
// and the server record is conservatively released as unknown. No replay
// response is ever forwarded as permission to click.
func (c *PublishCoordinator) closeReplayedCheckpoint(
	ctx context.Context,
	task *api.PublishTask,
	journal *publishJournal,
	checkpointSequence uint64,
) error {
	journal.Checkpointed = true
	journal.EventSequence = checkpointSequence
	journal.PendingEvents = removePendingEvent(journal.PendingEvents, checkpointSequence)
	c.taskSequence.Store(checkpointSequence)

	releaseSequence := checkpointSequence + 1
	releaseEvent := taskEvent(task, releaseSequence, "PublishCoordinator", "publish_released", c.View())
	releaseEvent.ControlMode = "paused"
	releaseEvent.CurrentStep = "最终提交检查点已存在，停止重放并等待只读核验"
	journal.PendingEvents = upsertPendingEvent(journal.PendingEvents, releaseEvent)
	if err := c.saveJournal(*journal); err != nil {
		return err
	}

	c.stopSidecarSession(task.AttemptID)
	client, err := c.app.client()
	if err != nil {
		return err
	}
	releaseCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err = client.ReleasePublishTask(releaseCtx, task.RecordID, releaseEvent)
	cancel()
	if err != nil {
		return err
	}
	journal.EventSequence = releaseSequence
	journal.PendingEvents = removePendingEvent(journal.PendingEvents, releaseSequence)
	c.taskSequence.Store(releaseSequence)
	if err := c.saveJournal(*journal); err != nil {
		return err
	}
	c.finishView("unknown", "最终提交结果未知，请人工核验", "检查点授权已被此前请求消耗，未执行重复提交")
	return nil
}

// recoverJournal replays the one unacknowledged state transition persisted in
// the DPAPI-backed store and then closes the orphaned attempt. A restarted
// process never recreates the browser session: before the checkpoint the record
// returns to pending; after it the server conservatively records unknown.
func (c *PublishCoordinator) recoverJournal(ctx context.Context) error {
	raw, err := c.store.Get(publishJournalName)
	if errors.Is(err, securestore.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取桌面发布恢复日志失败: %w", err)
	}
	var journal publishJournal
	if err := json.Unmarshal(raw, &journal); err != nil || journal.RecordID <= 0 ||
		strings.TrimSpace(journal.AttemptID) == "" || strings.TrimSpace(journal.LeaseID) == "" {
		return c.quarantineInvalidJournal("桌面发布恢复日志无效，已等待服务端回收原租约")
	}
	client, err := c.app.client()
	if err != nil {
		return err
	}
	for len(journal.PendingEvents) > 0 {
		event := journal.PendingEvents[0]
		if event.EventSequence <= journal.EventSequence {
			journal.PendingEvents = removePendingEvent(journal.PendingEvents, event.EventSequence)
			if err := c.saveJournal(journal); err != nil {
				return err
			}
			continue
		}
		if event.EventSequence != journal.EventSequence+1 {
			return c.quarantineInvalidJournal("桌面发布恢复日志事件序号不连续，已等待服务端回收原租约")
		}
		requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		terminal := false
		switch event.EventType {
		case "checkpoint_request":
			var checkpointResult *api.FinalSubmitCheckpointResponse
			checkpointResult, err = client.FinalSubmitCheckpoint(requestCtx, journal.RecordID, event)
			if err == nil && (checkpointResult == nil || !checkpointResult.OK ||
				checkpointResult.Armed == checkpointResult.AlreadyStarted) {
				err = errors.New("最终提交检查点返回了无效的一次性授权状态")
			}
			if err == nil {
				// Recovery never recreates or acknowledges the old browser. Both a
				// newly armed checkpoint and an already-started replay therefore
				// converge to an unknown release after the journal is advanced.
				journal.Checkpointed = true
			}
		case "publish_complete":
			if !journal.Checkpointed || journal.PendingCompletion == nil ||
				event.AttemptID != journal.AttemptID || event.LeaseID != journal.LeaseID ||
				journal.PendingCompletion.AttemptID != journal.AttemptID ||
				journal.PendingCompletion.LeaseID != journal.LeaseID ||
				journal.PendingCompletion.EventSequence != event.EventSequence {
				// The final click may already have happened, but its deterministic
				// result was not durably captured. Do not guess success or retry.
				cancel()
				return c.releaseRecoveredJournal(ctx, &journal, event.EventSequence)
			}
			postID, publishedURL, ok := normalizeDesktopCompletionEvidence(journal.PlatformCode,
				journal.PendingCompletion.PlatformPostID, journal.PendingCompletion.PublishedURL,
				journal.PendingCompletion.SubmissionReceipt)
			if !ok {
				// Old or corrupt journals may contain a syntactically plausible ID
				// without the platform-bound article URL. Never replay such a record
				// into the success endpoint after restart.
				cancel()
				return c.releaseRecoveredJournal(ctx, &journal, event.EventSequence)
			}
			journal.PendingCompletion.PlatformPostID = postID
			journal.PendingCompletion.PublishedURL = publishedURL
			err = client.CompletePublishTask(requestCtx, journal.RecordID, *journal.PendingCompletion)
			terminal = err == nil
		case "publish_failed":
			code, message := failureFromEvent(event)
			err = client.FailPublishTask(requestCtx, journal.RecordID, event, code, message)
			terminal = err == nil
		case "publish_cancelled", "publish_released":
			err = client.ReleasePublishTask(requestCtx, journal.RecordID, event)
			terminal = err == nil
		default:
			err = client.PublishTaskEvent(requestCtx, journal.RecordID, event)
		}
		cancel()
		if err != nil {
			if authoritativeJournalRejection(err) {
				return c.store.Delete(publishJournalName)
			}
			return fmt.Errorf("补报桌面发布事件失败: %w", err)
		}
		if terminal {
			return c.store.Delete(publishJournalName)
		}
		journal.EventSequence = event.EventSequence
		journal.PendingEvents = removePendingEvent(journal.PendingEvents, event.EventSequence)
		if event.EventType == "publish_complete" {
			journal.PendingCompletion = nil
		}
		if err := c.saveJournal(journal); err != nil {
			return err
		}
	}
	return c.releaseRecoveredJournal(ctx, &journal, journal.EventSequence+1)
}

func (c *PublishCoordinator) quarantineInvalidJournal(message string) error {
	if err := c.store.Delete(publishJournalName); err != nil {
		return fmt.Errorf("隔离无效桌面发布恢复日志失败: %w", err)
	}
	c.mu.Lock()
	c.journalQuarantined = true
	c.mu.Unlock()
	return errors.New(message)
}

func (c *PublishCoordinator) releaseRecoveredJournal(ctx context.Context, journal *publishJournal, sequence uint64) error {
	event := api.PublishTaskEvent{AttemptID: journal.AttemptID, LeaseID: journal.LeaseID,
		EventSequence: sequence, AgentName: "PublishCoordinator", EventType: "publish_released",
		ControlMode: "paused", CurrentStep: "客户端重启，结束遗留任务", OccurredAt: time.Now()}
	journal.PendingEvents = upsertPendingEvent(journal.PendingEvents, event)
	if err := c.saveJournal(*journal); err != nil {
		return err
	}
	client, err := c.app.client()
	if err == nil {
		requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err = client.ReleasePublishTask(requestCtx, journal.RecordID, event)
		cancel()
	}
	if err != nil && !authoritativeJournalRejection(err) {
		return fmt.Errorf("释放桌面发布遗留任务失败: %w", err)
	}
	return c.store.Delete(publishJournalName)
}

func failureFromEvent(event api.PublishTaskEvent) (string, string) {
	var payload struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(event.Payload, &payload)
	return firstNonEmpty(payload.Code, "desktop_publish_failed"), firstNonEmpty(payload.Message, "桌面发布执行失败")
}

func authoritativeJournalRejection(err error) bool {
	var responseErr *api.ResponseError
	return errors.As(err, &responseErr) && responseErr.Code == "publish_lease_conflict"
}

// Only explicit server error codes are authoritative. A timeout or malformed
// response might follow a persisted checkpoint, so those cases retain the
// existing replay-safe path instead of being classified as a pre-submit denial.
func authoritativeCheckpointDenial(err error) string {
	var responseErr *api.ResponseError
	if !errors.As(err, &responseErr) {
		return ""
	}
	switch responseErr.Code {
	case "publish_checkpoint_invalid", "platform_circuit_open", "publish_lease_conflict", "publish_checkpoint_already_started":
		return responseErr.Code
	default:
		return ""
	}
}

func (c *PublishCoordinator) prepareAssets(ctx context.Context, task *api.PublishTask, directory string) (sidecar.PublishArticle, []sidecar.PublishAsset, error) {
	return c.prepareAssetsWithDownload(ctx, task, directory, func(ctx context.Context, client *api.Client, assetID string, destination *os.File, limit int64) (*api.DownloadedAsset, error) {
		return client.DownloadPublishAsset(ctx, task.RecordID, assetID, destination, limit)
	})
}

func (c *PublishCoordinator) prepareDryRunAssets(ctx context.Context, runID string, task *api.PublishTask, directory string) (sidecar.PublishArticle, []sidecar.PublishAsset, error) {
	return c.prepareAssetsWithDownload(ctx, task, directory, func(ctx context.Context, client *api.Client, assetID string, destination *os.File, limit int64) (*api.DownloadedAsset, error) {
		return client.DownloadDryRunAsset(ctx, runID, assetID, destination, limit)
	})
}

func (c *PublishCoordinator) prepareAssetsWithDownload(ctx context.Context, task *api.PublishTask, directory string, downloadAsset func(context.Context, *api.Client, string, *os.File, int64) (*api.DownloadedAsset, error)) (sidecar.PublishArticle, []sidecar.PublishAsset, error) {
	article := sidecar.PublishArticle{ID: task.Article.ID, Title: task.Article.Title, Content: task.Article.Content,
		Summary: task.Article.Summary, CoverURL: task.Article.CoverURL, Keywords: task.Article.Keywords,
		InlineImages: make(map[string]string)}
	maxSingle := task.MaxAssetBytes
	if maxSingle <= 0 || maxSingle > maxTaskAssetBytes {
		maxSingle = maxTaskAssetBytes
	}
	maxTotal := task.MaxTotalAssetBytes
	if maxTotal <= 0 || maxTotal > maxTaskTotalBytes {
		maxTotal = maxTaskTotalBytes
	}
	var total int64
	manifest := make([]sidecar.PublishAsset, 0, len(task.Assets))
	usedPaths := make(map[string]struct{}, len(task.Assets))
	for index, asset := range task.Assets {
		client, err := c.app.client()
		if err != nil {
			return article, nil, err
		}
		remaining := maxTotal - total
		limit := maxSingle
		if remaining < limit {
			limit = remaining
		}
		if limit <= 0 {
			return article, nil, errors.New("任务素材超过大小限制")
		}
		partialPath := filepath.Join(directory, fmt.Sprintf("asset-%d.part", index))
		file, err := os.OpenFile(partialPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return article, nil, err
		}
		downloadCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		download, err := downloadAsset(downloadCtx, client, asset.ID, file, limit)
		cancel()
		if syncErr := file.Sync(); err == nil && syncErr != nil {
			err = syncErr
		}
		if closeErr := file.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(partialPath)
			return article, nil, err
		}
		path := filepath.Join(directory, safeAssetName(asset.ID, asset.SourceRef, download.ContentType))
		if _, exists := usedPaths[path]; exists {
			_ = os.Remove(partialPath)
			return article, nil, errors.New("任务素材文件名冲突")
		}
		usedPaths[path] = struct{}{}
		if err := os.Rename(partialPath, path); err != nil {
			_ = os.Remove(partialPath)
			return article, nil, err
		}
		manifest = append(manifest, sidecar.PublishAsset{ID: asset.ID, Kind: asset.Kind, Path: path,
			SHA256: download.SHA256, Size: download.Size, SourceRef: asset.SourceRef})
		total += download.Size
		if asset.Kind == "cover" {
			article.CoverLocalPath = path
		} else {
			article.InlineImages[asset.SourceRef] = path
			// Toutiao and Baijiahao resolve Markdown image references against
			// InlineImages before uploading the verified local file. Replacing
			// the source reference with our generated asset path breaks that map.
			if task.PlatformCode != "toutiao" && task.PlatformCode != "baijiahao" {
				article.Content = strings.ReplaceAll(article.Content, asset.SourceRef, path)
			}
		}
	}
	return article, manifest, nil
}

func publishAssetRoot() (string, error) {
	root, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return publishAssetRootForMode(root, targetArticleDryRunEnabled), nil
}

func publishAssetRootForMode(cacheRoot string, acceptance bool) string {
	if acceptance {
		// The acceptance app can run alongside the regular desktop app. The
		// regular coordinator clears its own task directories on each loop;
		// sharing that root could delete an in-flight dry-run asset before the
		// sidecar's independent file/hash validation.
		return filepath.Join(cacheRoot, "geo-system", "desktop-acceptance-dry-run")
	}
	return filepath.Join(cacheRoot, "geo-system", "desktop-publish")
}

func cleanupStalePublishAssetDirs(root string, now time.Time) error {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "task-") {
			continue
		}
		info, err := entry.Info()
		if err != nil || now.Sub(info.ModTime()) < 24*time.Hour {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func cleanupAllPublishAssetDirs(root string) error {
	return cleanupAllPublishAssetDirsWith(root, os.RemoveAll)
}

func cleanupAllPublishAssetDirsWith(root string, removeAll func(string) error) error {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "task-") {
			continue
		}
		if err := removeAll(filepath.Join(root, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func upsertPendingEvent(events []api.PublishTaskEvent, event api.PublishTaskEvent) []api.PublishTaskEvent {
	for index := range events {
		if events[index].EventSequence == event.EventSequence {
			events[index] = event
			return events
		}
	}
	return append(events, event)
}

func removePendingEvent(events []api.PublishTaskEvent, sequence uint64) []api.PublishTaskEvent {
	out := events[:0]
	for _, event := range events {
		if event.EventSequence != sequence {
			out = append(out, event)
		}
	}
	return out
}

func (c *PublishCoordinator) reportCoordinatorStep(ctx context.Context, task *api.PublishTask, journal *publishJournal, agent, step string, progress uint8) error {
	c.update(func(view *PublishAgentView) {
		view.CurrentAgent = agent
		view.CurrentStep = step
		view.ControlMode = "agent"
		view.ProgressPercent = progress
		view.Status = "running"
	})
	event := taskEvent(task, journal.EventSequence+1, agent, "agent_step", c.View())
	journal.PendingEvents = upsertPendingEvent(journal.PendingEvents, event)
	if err := c.saveJournal(*journal); err != nil {
		c.failClosedJournal(err)
		return err
	}
	client, err := c.app.client()
	if err == nil {
		requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err = client.PublishTaskEvent(requestCtx, task.RecordID, event)
		cancel()
	}
	if err != nil {
		c.update(func(view *PublishAgentView) {
			view.Active = false
			view.Status = "sync_uncertain"
			view.ControlMode = "paused"
			view.CurrentStep = "任务阶段状态同步失败，本轮已停止"
			view.LastError = err.Error()
		})
		return err
	}
	journal.EventSequence = event.EventSequence
	journal.PendingEvents = removePendingEvent(journal.PendingEvents, event.EventSequence)
	if err := c.saveJournal(*journal); err != nil {
		c.failClosedJournal(err)
		return err
	}
	c.taskSequence.Store(event.EventSequence)
	return nil
}

func (c *PublishCoordinator) failBeforeSubmit(ctx context.Context, task *api.PublishTask, journal *publishJournal, agent, code, message string) bool {
	sequence := journal.EventSequence + 1
	event := taskEvent(task, sequence, agent, "publish_failed", c.View())
	event.Payload, _ = json.Marshal(map[string]string{"code": code, "message": message})
	journal.PendingEvents = upsertPendingEvent(journal.PendingEvents, event)
	if err := c.saveJournal(*journal); err != nil {
		c.failClosedJournal(err)
		return false
	}
	client, err := c.app.client()
	if err == nil {
		requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err = client.FailPublishTask(requestCtx, task.RecordID, event, code, message)
		cancel()
	}
	c.finishView("failed", "任务准备失败", message)
	if err == nil {
		journal.EventSequence = sequence
		journal.PendingEvents = removePendingEvent(journal.PendingEvents, sequence)
		c.taskSequence.Store(sequence)
		if deleteErr := c.store.Delete(publishJournalName); deleteErr != nil {
			c.failClosedJournal(deleteErr)
			return false
		}
		return true
	}
	return false
}

func (c *PublishCoordinator) releaseTask(ctx context.Context, task *api.PublishTask, sequence uint64, cancelled bool) error {
	client, err := c.app.client()
	if err != nil {
		return err
	}
	eventType := "publish_released"
	if cancelled {
		eventType = "publish_cancelled"
	}
	return client.ReleasePublishTask(ctx, task.RecordID, taskEvent(task, sequence, "PublishCoordinator", eventType, c.View()))
}

func (c *PublishCoordinator) finishView(status, step, message string) {
	c.update(func(view *PublishAgentView) {
		view.Active = false
		view.Status = status
		view.CurrentAgent = "ResultVerifierAgent"
		view.CurrentStep = step
		view.LastError = message
		if status == "success" {
			view.ProgressPercent = 100
		}
	})
}

func (c *PublishCoordinator) setIdleError(err error) {
	c.update(func(view *PublishAgentView) {
		view.Active = false
		view.CanStart = false
		view.Status = "offline"
		view.ControlMode = "paused"
		view.CurrentStep = "等待与企业服务重新连接"
		view.LastError = err.Error()
	})
}

func (c *PublishCoordinator) saveJournal(journal publishJournal) error {
	journal.UpdatedAt = time.Now()
	encoded, err := json.Marshal(journal)
	if err != nil {
		return fmt.Errorf("%w: %v", errJournalWrite, err)
	}
	if err := c.store.Put(publishJournalName, encoded); err != nil {
		return fmt.Errorf("%w: %v", errJournalWrite, err)
	}
	return nil
}

func taskEvent(task *api.PublishTask, sequence uint64, agent, eventType string, view PublishAgentView) api.PublishTaskEvent {
	mode := view.ControlMode
	if mode == "" {
		mode = "agent"
	}
	return api.PublishTaskEvent{AttemptID: task.AttemptID, LeaseID: task.LeaseID,
		EventSequence: sequence, AgentName: agent, EventType: eventType, ControlMode: mode,
		CurrentStep: view.CurrentStep, ProgressPercent: view.ProgressPercent, OccurredAt: time.Now()}
}

func safeAssetName(id, sourceRef, contentType string) string {
	extension := strings.ToLower(filepath.Ext(strings.Split(sourceRef, "?")[0]))
	switch extension {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp":
	default:
		switch strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0])) {
		case "image/png":
			extension = ".png"
		case "image/gif":
			extension = ".gif"
		case "image/webp":
			extension = ".webp"
		default:
			extension = ".jpg"
		}
	}
	clean := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, id)
	if clean == "" {
		clean = "asset"
	}
	return clean + extension
}

func parsePublishedAt(value string) *time.Time {
	if value == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil
	}
	return &parsed
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func waitContext(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
