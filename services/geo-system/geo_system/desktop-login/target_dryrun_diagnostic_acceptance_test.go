//go:build desktopacceptance

package main

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

func validBootstrapPayload() map[string]any {
	return map[string]any{
		"cdpAttached": true, "requestReason": "reload", "navigationType": "reload",
		"networkInitiator": "other", "sameEditorPath": true, "allowed": false,
		"redirectCount": float64(2), "limitHit": false,
		"navigationOrdinal": "second", "agentNavigationOutcome": "denied", "rendererRequestGate": "overlap",
		"unboundStartSeen": true, "unboundDocumentSeen": false, "unboundCommitSeen": true,
		"bootstrapActive": true, "baselinePending": true, "humanClear": true,
		"checkpointClear": true, "finalPhaseClear": true, "bootstrapGenerationMatch": true,
		"requestPresent": true, "requestUrlMatch": true, "requestGenerationMatch": true,
		"startSeen": true, "documentRequestSeen": true, "documentLoaderMatch": true,
		"documentRequestIdPresent": true, "requestIdEqualsLoader": true, "documentUrlMatch": true,
		"documentScriptInitiated": true, "documentBeforeStart": true, "requestFresh": true,
		"withinBootstrapWindow": true, "underRedirectLimit": true,
		"firstRejectedGate": "navigationOverlap", "firstHumanEventType": "navigation",
	}
}

func TestBootstrapNavigationDiagnosticIsStrictlyWhitelisted(t *testing.T) {
	payload := validBootstrapPayload()
	payload["url"] = "https://example.invalid/editor?token=secret"
	payload["cookie"] = "session=secret"
	payload["content"] = "private article text"
	diagnostic := observeBootstrapNavigationDiagnostic(nil, "baijiahao", []sidecar.PublishEvent{{EventType: "bootstrap_navigation_diagnostic", Payload: payload}})
	want := &BootstrapNavigationDiagnostic{
		CDPAttached: true, RequestReason: "reload", NavigationType: "reload", NetworkInitiator: "other",
		SameEditorPath: true, Allowed: false, RedirectCount: 2, LimitHit: false,
		NavigationOrdinal: "second", AgentNavigationOutcome: "denied", RendererRequestGate: "overlap",
		UnboundStartSeen: true, UnboundDocumentSeen: false, UnboundCommitSeen: true,
		BootstrapActive: true, BaselinePending: true, HumanClear: true, CheckpointClear: true,
		FinalPhaseClear: true, BootstrapGenerationMatch: true, RequestPresent: true, RequestURLMatch: true,
		RequestGenerationMatch: true, StartSeen: true, DocumentRequestSeen: true, DocumentLoaderMatch: true,
		DocumentRequestIDPresent: true, RequestIDEqualsLoader: true, DocumentURLMatch: true,
		DocumentScriptInitiated: true, DocumentBeforeStart: true, RequestFresh: true,
		WithinBootstrapWindow: true, UnderRedirectLimit: true,
		FirstRejectedGate: "navigationOverlap", FirstHumanEventType: "navigation",
	}
	if !reflect.DeepEqual(diagnostic, want) {
		t.Fatalf("valid diagnostic was not parsed: %+v", diagnostic)
	}
	encoded, err := json.Marshal(diagnostic)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"example.invalid", "secret", "private article text", "\"url\"", "\"cookie\"", "\"content\""} {
		if strings.Contains(string(encoded), private) || strings.Contains(bootstrapDiagnosticStep(diagnostic), private) {
			t.Fatalf("diagnostic leaked unapproved payload %q: %s", private, encoded)
		}
	}
	if step := bootstrapDiagnosticStep(diagnostic); !strings.Contains(step, "状态[bootstrapActive=true") ||
		!strings.Contains(step, "请求[requestPresent=true") || !strings.Contains(step, "文档[startSeen=true") ||
		!strings.Contains(step, "requestIdEqualsLoader(仅诊断)=true") || !strings.Contains(step, "首拒门禁=navigationOverlap") || !strings.Contains(step, "首人工=navigation") ||
		!strings.Contains(step, "序位=second") || !strings.Contains(step, "Agent导航=denied") ||
		!strings.Contains(step, "渲染请求门禁=overlap") || !strings.Contains(step, "未绑定导航[unboundStartSeen=true") {
		t.Fatalf("guard flags missing from grouped diagnostic: %s", step)
	}
	laterPayload := validBootstrapPayload()
	laterPayload["firstRejectedGate"] = "sameEditorPath"
	laterPayload["firstHumanEventType"] = "click"
	later := observeBootstrapNavigationDiagnostic(diagnostic, "baijiahao", []sidecar.PublishEvent{{EventType: "bootstrap_navigation_diagnostic", Payload: laterPayload}})
	if later.FirstRejectedGate != "navigationOverlap" || later.FirstHumanEventType != "navigation" {
		t.Fatalf("first diagnostic classifications were overwritten: %+v", later)
	}
	if got := observeBootstrapNavigationDiagnostic(nil, "sohu", []sidecar.PublishEvent{{EventType: "bootstrap_navigation_diagnostic", Payload: payload}}); got != nil {
		t.Fatalf("non-Baijiahao event was accepted: %+v", got)
	}
}

func TestBootstrapNavigationDiagnosticRejectsMissingOrInvalidEvent(t *testing.T) {
	if got := observeBootstrapNavigationDiagnostic(nil, "baijiahao", nil); got != nil {
		t.Fatalf("missing event must stay absent: %+v", got)
	}
	for _, mutation := range []func(map[string]any){
		func(payload map[string]any) { delete(payload, "cdpAttached") },
		func(payload map[string]any) { delete(payload, "requestFresh") },
		func(payload map[string]any) { payload["requestReason"] = "https://private.invalid/" },
		func(payload map[string]any) { payload["redirectCount"] = float64(3.5) },
		func(payload map[string]any) { payload["allowed"] = "true" },
		func(payload map[string]any) { payload["documentUrlMatch"] = "https://private.invalid/" },
		func(payload map[string]any) { delete(payload, "firstRejectedGate") },
		func(payload map[string]any) { delete(payload, "firstHumanEventType") },
		func(payload map[string]any) { payload["firstRejectedGate"] = "requestIdEqualsLoader" },
		func(payload map[string]any) { payload["firstHumanEventType"] = "https://private.invalid/" },
		func(payload map[string]any) { delete(payload, "navigationOrdinal") },
		func(payload map[string]any) { payload["navigationOrdinal"] = "https://private.invalid/" },
		func(payload map[string]any) { payload["agentNavigationOutcome"] = "https://private.invalid/" },
		func(payload map[string]any) { payload["rendererRequestGate"] = "https://private.invalid/" },
		func(payload map[string]any) { payload["unboundStartSeen"] = "true" },
		func(payload map[string]any) { delete(payload, "unboundDocumentSeen") },
		func(payload map[string]any) { payload["unboundCommitSeen"] = "https://private.invalid/" },
	} {
		payload := validBootstrapPayload()
		mutation(payload)
		if got := parseBootstrapNavigationDiagnostic(payload); got != nil {
			t.Fatalf("invalid event must be discarded: %+v", got)
		}
	}
	if got := bootstrapDiagnosticStep(nil); got != "启动导航诊断：未收到" {
		t.Fatalf("missing diagnostic was not explicit: %s", got)
	}
}

func TestBootstrapFirstSnapshotsRejectInvalidAndNeverOverwrite(t *testing.T) {
	rejected := validBootstrapPayload()
	delete(rejected, "firstHumanEventType")
	firstHuman := map[string]any{
		"eventType": "navigation", "page": "primary", "duringAgentWrite": false,
		"pendingRendererRequest": true, "cdpAttached": true,
		"url": "https://example.invalid/private?token=secret",
	}
	events := []sidecar.PublishEvent{
		{EventType: "bootstrap_first_rejected_navigation", Payload: rejected},
		{EventType: "bootstrap_first_human_activity", Payload: firstHuman},
	}
	firstRejected := observeBootstrapFirstRejectedNavigation(nil, "baijiahao", events)
	firstActivity := observeBootstrapFirstHumanActivity(nil, "baijiahao", events)
	if firstRejected == nil || firstRejected.FirstRejectedGate != "navigationOverlap" || firstActivity == nil || firstActivity.EventType != "navigation" {
		t.Fatalf("first snapshots missing: rejected=%+v human=%+v", firstRejected, firstActivity)
	}
	encoded, err := json.Marshal(struct {
		Rejected *BootstrapNavigationDiagnostic `json:"rejected"`
		Human    *BootstrapFirstHumanActivity   `json:"human"`
	}{firstRejected, firstActivity})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "example.invalid") || strings.Contains(string(encoded), "secret") {
		t.Fatalf("first snapshots leaked raw payload: %s", encoded)
	}
	laterRejected := validBootstrapPayload()
	laterRejected["firstRejectedGate"] = "sameEditorPath"
	laterHuman := map[string]any{"eventType": "click", "page": "popup", "duringAgentWrite": true, "pendingRendererRequest": false, "cdpAttached": false}
	keptRejected := observeBootstrapFirstRejectedNavigation(firstRejected, "baijiahao", []sidecar.PublishEvent{{EventType: "bootstrap_first_rejected_navigation", Payload: laterRejected}})
	keptHuman := observeBootstrapFirstHumanActivity(firstActivity, "baijiahao", []sidecar.PublishEvent{{EventType: "bootstrap_first_human_activity", Payload: laterHuman}})
	if keptRejected != firstRejected || keptHuman != firstActivity {
		t.Fatal("later events overwrote the first snapshots")
	}
	for _, mutation := range []func(map[string]any){
		func(payload map[string]any) { delete(payload, "firstRejectedGate") },
		func(payload map[string]any) { payload["firstRejectedGate"] = "https://private.invalid/" },
	} {
		payload := validBootstrapPayload()
		mutation(payload)
		if got := parseBootstrapFirstRejectedNavigation(payload); got != nil {
			t.Fatalf("invalid first rejection was accepted: %+v", got)
		}
	}
	for _, mutation := range []func(map[string]any){
		func(payload map[string]any) { delete(payload, "page") },
		func(payload map[string]any) { payload["eventType"] = "https://private.invalid/" },
		func(payload map[string]any) { payload["duringAgentWrite"] = "false" },
	} {
		payload := map[string]any{"eventType": "navigation", "page": "primary", "duringAgentWrite": false, "pendingRendererRequest": true, "cdpAttached": true}
		mutation(payload)
		if got := parseBootstrapFirstHumanActivity(payload); got != nil {
			t.Fatalf("invalid first human event was accepted: %+v", got)
		}
	}
}

type targetStatusReaderFunc func(context.Context, string, uint64) (*sidecar.PublishStatus, error)

func (read targetStatusReaderFunc) PublishStatus(ctx context.Context, runID string, sequence uint64) (*sidecar.PublishStatus, error) {
	return read(ctx, runID, sequence)
}

func TestCancelledTargetDryRunReadsPendingDiagnosticOnce(t *testing.T) {
	reads := 0
	out := &TargetArticleDryRunResult{RunID: "run-1", PlatformCode: "baijiahao", Status: "running"}
	captureCancelledTargetDryRunDiagnostic(context.Background(), targetStatusReaderFunc(func(_ context.Context, runID string, sequence uint64) (*sidecar.PublishStatus, error) {
		reads++
		if runID != "run-1" || sequence != 7 {
			t.Fatalf("unexpected status cursor: %s %d", runID, sequence)
		}
		firstRejected := validBootstrapPayload()
		delete(firstRejected, "firstHumanEventType")
		return &sidecar.PublishStatus{Events: []sidecar.PublishEvent{
			{EventType: "bootstrap_navigation_diagnostic", Payload: validBootstrapPayload()},
			{EventType: "bootstrap_first_rejected_navigation", Payload: firstRejected},
			{EventType: "bootstrap_first_human_activity", Payload: map[string]any{
				"eventType": "navigation", "page": "primary", "duringAgentWrite": false,
				"pendingRendererRequest": true, "cdpAttached": true,
			}},
		}}, nil
	}), out.RunID, 7, out)
	if reads != 1 || out.BootstrapNavigationDiagnostic == nil || out.BootstrapFirstRejectedNavigation == nil || out.BootstrapFirstHumanActivity == nil {
		t.Fatalf("pending event was not retained: reads=%d result=%+v", reads, out)
	}
}

func TestCancelledTargetDryRunDiagnosticFailureKeepsCancelledOutcome(t *testing.T) {
	for _, read := range []targetStatusReaderFunc{
		func(context.Context, string, uint64) (*sidecar.PublishStatus, error) {
			return nil, errors.New("sidecar unavailable")
		},
		func(ctx context.Context, _ string, _ uint64) (*sidecar.PublishStatus, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	} {
		out := &TargetArticleDryRunResult{RunID: "run-2", ArticleID: 3054, PlatformCode: "baijiahao", Status: "running"}
		readCtx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
		captureCancelledTargetDryRunDiagnostic(readCtx, read, out.RunID, 0, out)
		cancel()
		coordinator := &PublishCoordinator{view: PublishAgentView{Active: true, Status: "running"}}
		var err error = context.Canceled
		finishTargetDryRun(coordinator, TargetArticleDryRunInput{ArticleID: 3054}, &out, &err)
		if err != nil || out.Status != "cancelled" || out.BootstrapNavigationDiagnostic != nil || coordinator.view.Status != "cancelled" {
			t.Fatalf("diagnostic failure changed cancellation: result=%+v err=%v view=%+v", out, err, coordinator.view)
		}
	}
}
