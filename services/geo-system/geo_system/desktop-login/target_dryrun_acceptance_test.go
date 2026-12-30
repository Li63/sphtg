//go:build desktopacceptance

package main

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

func TestTargetDryRunRequiresExplicitEditorReadyEvent(t *testing.T) {
	sequence, ready, humanEventType := observeTargetDryRunEvents(0, false, "", []sidecar.PublishEvent{{Sequence: 1, CurrentStep: "打开平台编辑器", EventType: "step_completed"}})
	if sequence != 1 || ready {
		t.Fatal("localized step text must not count as editor readiness")
	}
	sequence, ready, _ = observeTargetDryRunEvents(sequence, ready, humanEventType, []sidecar.PublishEvent{{Sequence: 2, EventType: "editor_ready"}})
	if sequence != 2 || !ready {
		t.Fatal("explicit editor_ready event was not recognized")
	}
}

func TestTargetDryRunPausedStepShowsOnlySafeHumanEventType(t *testing.T) {
	_, _, eventType := observeTargetDryRunEvents(0, false, "", []sidecar.PublishEvent{{EventType: "human_activity", Payload: map[string]any{
		"type": "navigation", "url": "https://example.invalid/private?token=secret",
	}}})
	step := targetDryRunStep(&sidecar.PublishStatus{CurrentStep: "https://example.invalid/private?token=secret", ControlMode: "human_active"}, eventType, "baijiahao", parseBootstrapNavigationDiagnostic(validBootstrapPayload()))
	if !strings.Contains(step, "navigation") || !strings.Contains(step, "发起=other") || strings.Contains(step, "example.invalid") || strings.Contains(step, "secret") {
		t.Fatalf("paused step leaked event payload or omitted type: %s", step)
	}
	_, _, eventType = observeTargetDryRunEvents(0, false, "", []sidecar.PublishEvent{{EventType: "human_activity", Payload: map[string]any{
		"type": "private-url-token",
	}}})
	if eventType != "other" {
		t.Fatalf("unexpected event type must be redacted: %s", eventType)
	}
}

func TestTargetDryRunCancellationIsAResultNotPlatformFailure(t *testing.T) {
	coordinator := &PublishCoordinator{view: PublishAgentView{Active: true, Status: "running"}}
	firstRejected := validBootstrapPayload()
	delete(firstRejected, "firstHumanEventType")
	out := &TargetArticleDryRunResult{RunID: "acceptance-run", ArticleID: 3054, PlatformCode: "baijiahao", Status: "running",
		BootstrapNavigationDiagnostic:    parseBootstrapNavigationDiagnostic(validBootstrapPayload()),
		BootstrapFirstRejectedNavigation: parseBootstrapFirstRejectedNavigation(firstRejected),
		BootstrapFirstHumanActivity: parseBootstrapFirstHumanActivity(map[string]any{
			"eventType": "navigation", "page": "primary", "duringAgentWrite": false,
			"pendingRendererRequest": true, "cdpAttached": true,
		})}
	err := fmt.Errorf("sidecar stopped: %w", context.Canceled)
	finishTargetDryRun(coordinator, TargetArticleDryRunInput{ArticleID: 3054}, &out, &err)
	if err != nil || out.Status != "cancelled" || out.RunID != "acceptance-run" || out.BootstrapNavigationDiagnostic == nil || !out.BootstrapNavigationDiagnostic.RequestFresh || out.BootstrapFirstRejectedNavigation == nil || out.BootstrapFirstHumanActivity == nil {
		t.Fatalf("cancellation must return a cancelled result: result=%+v err=%v", out, err)
	}
	if coordinator.view.Active || coordinator.view.Status != "cancelled" || coordinator.view.LastError != "" || !strings.Contains(coordinator.view.CurrentStep, "启动导航诊断") || !strings.Contains(coordinator.view.CurrentStep, "首拒导航") || !strings.Contains(coordinator.view.CurrentStep, "首个人工事件") {
		t.Fatalf("cancellation must not show an offline or platform failure: %+v", coordinator.view)
	}
}

func TestTargetDryRunFailureReportsSidecarClassification(t *testing.T) {
	err := targetDryRunFailure(sidecar.PublishStatus{Status: "failed", Result: &sidecar.PublishResult{
		ErrorCode: "desktop_pre_submit_validation_failed", ErrorDetail: "正文编辑器未就绪",
	}})
	if !strings.Contains(err.Error(), "desktop_pre_submit_validation_failed") || !strings.Contains(err.Error(), "正文编辑器未就绪") {
		t.Fatalf("missing actionable sidecar failure: %v", err)
	}
	if got := targetDryRunFailure(sidecar.PublishStatus{Status: "cancelled"}).Error(); got != "目标文章 dry-run 已取消" {
		t.Fatalf("cancellation was reported as a platform failure: %s", got)
	}
	toutiao := targetDryRunFailure(sidecar.PublishStatus{Status: "failed", Result: &sidecar.PublishResult{
		ErrorCode:   "desktop_account_validation_failed",
		ErrorDetail: "头条号固定作者名与目标账号名称不一致 [toutiao_identity:fixed_author_state=different]",
	}}).Error()
	if !strings.Contains(toutiao, "fixed_author_state=different") || strings.Contains(toutiao, "原始作者昵称") {
		t.Fatalf("safe Toutiao author classification was lost or exposed a nickname: %s", toutiao)
	}
}
