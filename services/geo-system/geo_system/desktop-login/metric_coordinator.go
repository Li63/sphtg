package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
	"github.com/yuanxujie/geo-system/desktop-login/internal/version"
)

type MetricMonitorState struct {
	Running         bool      `json:"running"`
	Status          string    `json:"status"`
	CurrentTaskName string    `json:"current_task_name"`
	CurrentPlatform string    `json:"current_platform"`
	CurrentQuestion string    `json:"current_question"`
	CurrentQueryID  int64     `json:"current_query_id"`
	CompletedCount  uint64    `json:"completed_count"`
	FailedCount     uint64    `json:"failed_count"`
	LastError       string    `json:"last_error"`
	LastActivityAt  time.Time `json:"last_activity_at"`
	Hint            string    `json:"hint"`
}

type metricSidecar interface {
	SetBrowserPath(string) error
	MetricAsk(context.Context, sidecar.MetricAskParams) (*sidecar.MetricAskResult, error)
}

type metricCoordinator struct {
	app         *App
	client      *api.Client
	worker      metricSidecar
	cancel      context.CancelFunc
	done        chan struct{}
	renewPeriod time.Duration
	pollPeriod  time.Duration
	mu          sync.Mutex
	state       MetricMonitorState
	stopErr     error
}

func newMetricCoordinator(app *App, client *api.Client, worker metricSidecar, cancel context.CancelFunc) *metricCoordinator {
	return &metricCoordinator{
		app: app, client: client, worker: worker, cancel: cancel, done: make(chan struct{}),
		renewPeriod: time.Minute, pollPeriod: 6 * time.Second,
		state: MetricMonitorState{Running: true, Status: "polling", LastActivityAt: time.Now()},
	}
}

func (a *App) stopMetricMonitor() (MetricMonitorState, error) {
	a.mu.Lock()
	monitor := a.metric
	a.mu.Unlock()
	if monitor == nil {
		return MetricMonitorState{Status: "idle"}, nil
	}
	monitor.cancel()
	<-monitor.done
	return monitor.snapshot(), monitor.stopErr
}

func (a *App) clearMetricMonitor() {
	_, _ = a.stopMetricMonitor()
	a.mu.Lock()
	a.metric = nil
	a.mu.Unlock()
}

func (monitor *metricCoordinator) snapshot() MetricMonitorState {
	if monitor == nil {
		return MetricMonitorState{Status: "idle"}
	}
	monitor.mu.Lock()
	defer monitor.mu.Unlock()
	return monitor.state
}

func (monitor *metricCoordinator) update(change func(*MetricMonitorState)) {
	monitor.mu.Lock()
	defer monitor.mu.Unlock()
	change(&monitor.state)
	monitor.state.LastActivityAt = time.Now()
}

func (state *MetricMonitorState) clearQuery() {
	state.CurrentTaskName, state.CurrentPlatform, state.CurrentQuestion = "", "", ""
	state.CurrentQueryID = 0
	state.Hint = ""
}

func (monitor *metricCoordinator) sessionActive() bool {
	client, err := monitor.app.client()
	return err == nil && client == monitor.client
}

func (monitor *metricCoordinator) run(ctx context.Context) {
	defer close(monitor.done)
	defer monitor.cancel()
	defer monitor.update(func(state *MetricMonitorState) {
		state.clearQuery()
		state.Running = false
		state.Status = "idle"
		if monitor.stopErr != nil {
			state.Status, state.LastError = "error", monitor.stopErr.Error()
		}
	})
	for ctx.Err() == nil {
		if !monitor.sessionActive() {
			monitor.stopErr = errors.New("企业登录状态已变化，请重新启动监测")
			return
		}
		monitor.update(func(state *MetricMonitorState) { state.Status = "polling" })
		if ctx.Err() != nil {
			return
		}
		claimCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
		query, err := monitor.client.ClaimMetricQuery(claimCtx, version.Client)
		cancel()
		if err != nil {
			monitor.update(func(state *MetricMonitorState) {
				state.Status, state.LastError = "error", "认领监测任务失败，请检查网络和账号状态"
			})
		} else if query != nil {
			err = monitor.execute(ctx, query)
			if ctx.Err() != nil {
				return
			}
			monitor.update(func(state *MetricMonitorState) {
				state.clearQuery()
				if err != nil {
					state.FailedCount++
					state.Status, state.LastError = "error", err.Error()
				} else {
					state.CompletedCount++
					state.Status, state.LastError = "polling", ""
				}
			})
			if err == nil {
				continue
			}
		}
		if !waitContext(ctx, monitor.pollPeriod) {
			return
		}
	}
}

func (monitor *metricCoordinator) renew(ctx context.Context, query *api.MetricQuery, cancel context.CancelCauseFunc) {
	ticker := time.NewTicker(monitor.renewPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !monitor.sessionActive() {
				cancel(errors.New("监测登录状态失效"))
				return
			}
			lease, err := monitor.client.RenewMetricLease(ctx, query.QueryID, query.LeaseID)
			if err != nil || lease.Cancelled {
				if err == nil || ctx.Err() == nil {
					cancel(errors.New("监测任务已取消或续租失败"))
				}
				return
			}
		}
	}
}

func (monitor *metricCoordinator) execute(parent context.Context, query *api.MetricQuery) error {
	monitor.update(func(state *MetricMonitorState) {
		state.Status, state.LastError = "asking", ""
		state.CurrentTaskName = query.TaskName
		if state.CurrentTaskName == "" {
			state.CurrentTaskName = fmt.Sprintf("监测任务 #%d", query.TaskID)
		}
		state.CurrentQueryID, state.CurrentPlatform, state.CurrentQuestion = query.QueryID, query.PlatformCode, query.Question
	})
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	renewCtx, stopRenew := context.WithCancel(ctx)
	renewed := make(chan struct{})
	go func() {
		defer close(renewed)
		monitor.renew(renewCtx, query, cancel)
	}()
	result := monitor.ask(ctx, query)
	stopRenew()
	<-renewed
	result.LeaseID = query.LeaseID
	if ctx.Err() == nil && monitor.sessionActive() {
		if err := monitor.client.CompleteMetricQuery(ctx, query.QueryID, result); err == nil {
			if result.Status == "failed" {
				return errors.New(result.ErrorMessage)
			}
			return nil
		}
	}
	if parent.Err() != nil {
		releaseCtx, releaseCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer releaseCancel()
		if err := monitor.client.ReleaseMetricQuery(releaseCtx, query.QueryID, query.LeaseID, "monitor_stopped"); err != nil {
			monitor.stopErr = errors.New("监测已停止，未能确认租约释放")
		}
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return errors.New("监测结果上报失败")
}

func metricFailure(code, message string) api.MetricCompleteRequest {
	return api.MetricCompleteRequest{Status: "failed", ErrorCode: code, ErrorMessage: message, ResultMode: "natural"}
}

func (monitor *metricCoordinator) ask(ctx context.Context, query *api.MetricQuery) api.MetricCompleteRequest {
	if ctx.Err() != nil {
		return api.MetricCompleteRequest{}
	}
	directory, err := os.MkdirTemp("", "geo-metric-*")
	if err != nil {
		return metricFailure("screenshot_failed", "无法创建监测截图目录")
	}
	defer os.RemoveAll(directory)
	askCtx, cancel := context.WithTimeout(ctx, 14*time.Minute)
	defer cancel()
	result, err := monitor.worker.MetricAsk(askCtx, sidecar.MetricAskParams{
		QueryID: query.QueryID, PlatformCode: query.PlatformCode, AccountID: query.AccountID,
		Question: query.Question, EvalKind: query.EvalKind, Rule: query.Rule, BrandNames: query.BrandNames,
		Bundle: sidecar.BundleFromAPI(query.CookieBundle), ScreenshotDir: directory,
		OnProgress: func(status string) {
			monitor.update(func(state *MetricMonitorState) {
				if state.CurrentQueryID != query.QueryID || askCtx.Err() != nil {
					return
				}
				state.Status, state.Hint = status, ""
				if status == "waiting_human" {
					state.Hint = "请在打开的浏览器中完成验证或登录（最多 120 秒）"
				}
			})
		},
	})
	if err != nil {
		var rpc *sidecar.RPCError
		if errors.As(err, &rpc) {
			switch rpc.Code {
			case "captcha_timeout":
				return metricFailure(rpc.Code, "等待人工完成验证码超时")
			case "login_required":
				return metricFailure(rpc.Code, "请重新登录平台账号")
			case "ask_timeout", "screenshot_failed", "platform_down", "rate_limit", "account_banned", "empty_answer", "invalid_params":
				return metricFailure(rpc.Code, "平台监测失败："+rpc.Code)
			}
		}
		return metricFailure("unknown", "本地浏览器提问失败")
	}
	if result == nil || strings.TrimSpace(result.ResponseText) == "" {
		return metricFailure("empty_answer", "平台未返回回答")
	}
	png, err := readMetricPNG(directory, result.ScreenshotPath)
	if err != nil {
		return metricFailure("screenshot_failed", "监测截图无效")
	}
	if ctx.Err() != nil || !monitor.sessionActive() {
		return metricFailure("unknown", "监测登录状态失效")
	}
	path, err := monitor.client.UploadMetricScreenshot(ctx, query.QueryID, query.LeaseID, png)
	if err != nil {
		return metricFailure("screenshot_failed", "监测截图上传失败")
	}
	citations := make([]api.MetricCitation, 0, len(result.Citations))
	for _, source := range result.Citations {
		citations = append(citations, api.MetricCitation{Link: source.URL, Title: source.Title})
	}
	return api.MetricCompleteRequest{Status: "done", ResponseText: result.ResponseText, ShareURL: result.ShareURL,
		DurationMs: result.DurationMs, ScreenshotPath: path, Citations: citations, ResultMode: "natural"}
}

func readMetricPNG(directory, path string) ([]byte, error) {
	invalid := errors.New("无效的监测截图")
	if filepath.Dir(path) != filepath.Clean(directory) || filepath.Ext(path) != ".png" {
		return nil, invalid
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > api.MetricScreenshotMaxBytes {
		return nil, invalid
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, api.MetricScreenshotMaxBytes+1))
	if err != nil || len(data) > api.MetricScreenshotMaxBytes || !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
		return nil, invalid
	}
	return data, nil
}
