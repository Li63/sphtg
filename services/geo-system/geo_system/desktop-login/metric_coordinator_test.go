package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
	"github.com/yuanxujie/geo-system/desktop-login/internal/browser"
	"github.com/yuanxujie/geo-system/desktop-login/internal/securestore"
	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

const claimedMetric = `{"query":{"lease_id":"lease","query_id":37,"task_id":3,"task_name":"品牌监测","eval_kind":"branded","question":"问题","platform_code":"demo","account_id":4,"rule":{"home_url":"https://example.org"}}}`

type monitorTransport func(*http.Request) string

func (transport monitorTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(transport(request)))}, nil
}

type monitorWorker struct {
	workflowSidecar
	ask func(context.Context, sidecar.MetricAskParams) (*sidecar.MetricAskResult, error)
}

func (worker *monitorWorker) MetricAsk(ctx context.Context, params sidecar.MetricAskParams) (*sidecar.MetricAskResult, error) {
	return worker.ask(ctx, params)
}

func monitorApp(t *testing.T, worker *monitorWorker, transport monitorTransport) *App {
	t.Helper()
	previous := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = previous })
	app := authenticatedTestApp(t, "https://example.org", &loginRun{})
	app.runs = make(map[api.ID]*loginRun)
	app.sidecar = worker
	app.store = securestore.NewEphemeralForTesting()
	app.detectBrowser = func() browser.Status { return browser.Status{Available: true, ExecutablePath: "/test/chrome"} }
	t.Cleanup(func() { _, _ = app.StopMetricMonitor() })
	return app
}

func TestMetricMonitorReportsResultAndCleansScreenshot(t *testing.T) {
	var directory string
	worker := &monitorWorker{ask: func(ctx context.Context, params sidecar.MetricAskParams) (*sidecar.MetricAskResult, error) {
		if params.AccountID != 4 || params.Question != "问题" || params.EvalKind != "branded" || params.PlatformCode != "demo" {
			t.Error("claim was not forwarded")
		}
		directory = params.ScreenshotDir
		path := filepath.Join(directory, "answer.png")
		if err := os.WriteFile(path, []byte("\x89PNG\r\n\x1a\n"), 0600); err != nil {
			return nil, err
		}
		return &sidecar.MetricAskResult{ResponseText: "answer", ShareURL: "https://example.org/chat", ScreenshotPath: path, DurationMs: 42,
			Citations: []sidecar.MetricCitation{{Title: "source", URL: "https://example.org/source"}}}, nil
	}}
	var claims atomic.Int32
	var completion api.MetricCompleteRequest
	app := monitorApp(t, worker, func(request *http.Request) string {
		switch filepath.Base(request.URL.Path) {
		case "claim":
			if claims.Add(1) == 1 {
				return claimedMetric
			}
			return `{"query":null}`
		case "screenshot":
			return `{"screenshot_path":"remote/37.png"}`
		case "complete":
			if err := json.NewDecoder(request.Body).Decode(&completion); err != nil {
				t.Error(err)
			}
		default:
			t.Errorf("unexpected request %s", request.URL.Path)
		}
		return `{}`
	})
	if _, err := app.StartMetricMonitor(); err != nil {
		t.Fatal(err)
	}
	waitForCoordinator(t, func() bool { return claims.Load() >= 2 }, "did not return to polling")
	state, err := app.StopMetricMonitor()
	if err != nil || state.Running || state.Status != "idle" || state.CompletedCount != 1 || state.CurrentQueryID != 0 || claims.Load() != 2 {
		t.Fatalf("stop: %+v %v", state, err)
	}
	if completion.Status != "done" || completion.LeaseID != "lease" || completion.ResponseText != "answer" || completion.ShareURL != "https://example.org/chat" || completion.ScreenshotPath != "remote/37.png" || completion.DurationMs != 42 || len(completion.Citations) != 1 || completion.Citations[0].Link != "https://example.org/source" {
		t.Fatalf("completion: %+v", completion)
	}
	if _, err := os.Stat(directory); !os.IsNotExist(err) {
		t.Error("screenshot was not removed")
	}
}

func TestMetricMonitorStopsOnceDuringHumanWait(t *testing.T) {
	for _, action := range []string{"stop", "logout", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			var releases, claims atomic.Int32
			worker := &monitorWorker{ask: func(ctx context.Context, params sidecar.MetricAskParams) (*sidecar.MetricAskResult, error) {
				params.OnProgress("waiting_human")
				<-ctx.Done()
				return nil, ctx.Err()
			}}
			app := monitorApp(t, worker, func(request *http.Request) string {
				switch filepath.Base(request.URL.Path) {
				case "claim":
					claims.Add(1)
					return claimedMetric
				case "release":
					if request.Context().Err() != nil {
						t.Error("release context canceled")
					}
					releases.Add(1)
				case "current":
					if releases.Load() != 1 {
						t.Error("device revoked before release")
					}
				default:
					t.Errorf("unexpected request %s", request.URL.Path)
				}
				return `{}`
			})
			if _, err := app.StartMetricMonitor(); err != nil {
				t.Fatal(err)
			}
			waitForCoordinator(t, func() bool { return app.GetMetricMonitorState().Status == "waiting_human" }, "missing progress")
			state, err := app.StartMetricMonitor()
			if err != nil || !state.Running || state.Status != "waiting_human" || state.CurrentQueryID != 37 || state.CurrentTaskName != "品牌监测" || state.Hint == "" {
				t.Fatalf("restart: %+v %v", state, err)
			}
			switch action {
			case "stop":
				_, err = app.StopMetricMonitor()
			case "logout":
				err = app.Logout()
			case "shutdown":
				app.Shutdown(context.Background())
			}
			if err != nil {
				t.Fatal(err)
			}
			state, err = app.StopMetricMonitor()
			if err != nil || state.Running || state.Status != "idle" || releases.Load() != 1 || claims.Load() != 1 || state.FailedCount != 0 {
				t.Fatalf("stop: %+v %v", state, err)
			}
		})
	}
}

func TestMetricMonitorLeaseCancellationInterruptsAsk(t *testing.T) {
	worker := &monitorWorker{ask: func(ctx context.Context, params sidecar.MetricAskParams) (*sidecar.MetricAskResult, error) {
		params.OnProgress("waiting_human")
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	var renewals atomic.Int32
	app := monitorApp(t, worker, func(request *http.Request) string {
		switch filepath.Base(request.URL.Path) {
		case "claim":
			return claimedMetric
		case "renew":
			if renewals.Add(1) == 1 {
				return `{"cancelled":false}`
			}
			return `{"cancelled":true}`
		default:
			t.Errorf("unexpected request after lease cancellation: %s", request.URL.Path)
		}
		return `{}`
	})
	ctx, cancel := context.WithCancel(context.Background())
	monitor := newMetricCoordinator(app, app.api, worker, cancel)
	monitor.renewPeriod = 5 * time.Millisecond
	app.metric = monitor
	go monitor.run(ctx)
	waitForCoordinator(t, func() bool { return app.GetMetricMonitorState().FailedCount == 1 }, "worker did not stop after cancellation")
	if renewals.Load() != 2 {
		t.Fatal("unexpected renewals")
	}
}

func TestMetricMonitorReleasesClaimArrivingAfterStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	worker := &monitorWorker{ask: func(context.Context, sidecar.MetricAskParams) (*sidecar.MetricAskResult, error) {
		t.Error("started browser after cancellation")
		return nil, context.Canceled
	}}
	var releases atomic.Int32
	app := monitorApp(t, worker, func(request *http.Request) string {
		switch filepath.Base(request.URL.Path) {
		case "claim":
			cancel()
			if request.Context().Err() != nil {
				t.Error("claim response cannot drain")
			}
			return claimedMetric
		case "release":
			releases.Add(1)
		default:
			t.Errorf("unexpected request: %s", request.URL.Path)
		}
		return `{}`
	})
	app.ctx = ctx
	if _, err := app.StartMetricMonitor(); err != nil {
		t.Fatal(err)
	}
	waitForCoordinator(t, func() bool { return !app.GetMetricMonitorState().Running }, "did not drain claim")
	if releases.Load() != 1 {
		t.Fatalf("release count: %d", releases.Load())
	}
}

func TestMetricScreenshotRejectsForeignFiles(t *testing.T) {
	directory := t.TempDir()
	foreign := filepath.Join(t.TempDir(), "other.png")
	if err := os.WriteFile(foreign, []byte("\x89PNG\r\n\x1a\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readMetricPNG(directory, foreign); err == nil {
		t.Error("file outside query directory accepted")
	}
	local := filepath.Join(directory, "answer.png")
	if err := os.WriteFile(local, []byte("not a PNG"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readMetricPNG(directory, local); err == nil {
		t.Error("invalid PNG accepted")
	}
	link := filepath.Join(directory, "link.png")
	if err := os.Symlink(foreign, link); err == nil {
		if _, err := readMetricPNG(directory, link); err == nil {
			t.Error("symbolic link accepted")
		}
	}
}

func TestMetricMonitorFailureAndJSON(t *testing.T) {
	worker := &monitorWorker{ask: func(context.Context, sidecar.MetricAskParams) (*sidecar.MetricAskResult, error) {
		return nil, &sidecar.RPCError{Code: "captcha_timeout", Message: "secret"}
	}}
	app := monitorApp(t, worker, func(request *http.Request) string {
		if filepath.Base(request.URL.Path) == "claim" {
			return claimedMetric
		}
		var result api.MetricCompleteRequest
		if err := json.NewDecoder(request.Body).Decode(&result); err != nil || result.ErrorCode != "captcha_timeout" || result.Status != "failed" || strings.Contains(result.ErrorMessage, "secret") {
			t.Error("invalid failure report")
		}
		return `{}`
	})
	if _, err := app.StartMetricMonitor(); err != nil {
		t.Fatal(err)
	}
	waitForCoordinator(t, func() bool { return app.GetMetricMonitorState().FailedCount == 1 }, "missing failure")
	state := app.GetMetricMonitorState()
	data, err := json.Marshal(state)
	var fields map[string]any
	if err != nil || json.Unmarshal(data, &fields) != nil || len(fields) != 11 || state.Status != "error" || strings.Contains(string(data), "secret") {
		t.Fatalf("state: %s", data)
	}
	for _, key := range strings.Fields("running status current_task_name current_platform current_question current_query_id completed_count failed_count last_error last_activity_at hint") {
		if _, ok := fields[key]; !ok {
			t.Errorf("missing field %s", key)
		}
	}
}
