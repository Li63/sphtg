package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

func TestFinalValidationFailureUsesOnlyFixedEnums(t *testing.T) {
	event := sidecar.PublishEvent{EventType: "publish_failed", Payload: map[string]any{
		"failureStage": "final_validation", "finalValidationCheck": "page", "finalValidationReason": "extra_tab",
	}}
	got := finalValidationFailure(event, "desktop_pre_submit_validation_failed", false, 6322)
	if got == nil || *got != (FinalValidationFailure{RecordID: 6322, Check: "page", Reason: "extra_tab"}) {
		t.Fatalf("unexpected safe diagnostic: %+v", got)
	}
	event.Payload["finalValidationCheck"] = "<private-page>"
	event.Payload["finalValidationReason"] = "cookie=secret"
	got = finalValidationFailure(event, "desktop_pre_submit_validation_failed", false, 6322)
	if got == nil || got.Check != "unknown" || got.Reason != "unknown" {
		t.Fatalf("untrusted fields escaped the enum: %+v", got)
	}
	if finalValidationFailure(event, "desktop_pre_submit_validation_failed", true, 6322) != nil ||
		finalValidationFailure(event, "submit_result_unknown", false, 6322) != nil {
		t.Fatal("unknown or post-checkpoint result must not be shown as a pre-submit failure")
	}
}

func TestFinalValidationFailureIsSanitizedAndRetainedForBatch(t *testing.T) {
	var cloudEvent api.PublishTaskEvent
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/desktop/publish-tasks/6322/fail" {
			t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
		}
		if err := json.NewDecoder(request.Body).Decode(&cloudEvent); err != nil {
			t.Errorf("decode failure: %v", err)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	coordinator, _ := recoveryCoordinator(t, server.URL)
	coordinator.view = PublishAgentView{Active: true, BatchActive: true, Status: "running", RecordID: 6322}
	task := &api.PublishTask{RecordID: 6322, AttemptID: "attempt-a", LeaseID: "lease-a"}
	status := &sidecar.PublishStatus{
		Status: "failed", CurrentStep: "private-page-secret", ControlMode: "paused",
		Events: []sidecar.PublishEvent{{Sequence: 1, EventType: "publish_failed", CurrentStep: "private-page-secret",
			Payload: map[string]any{"code": "desktop_pre_submit_validation_failed", "failureStage": "final_validation",
				"finalValidationCheck": "fingerprint", "finalValidationReason": "content_changed", "raw": "cookie=secret"}}},
		Result: &sidecar.PublishResult{ErrorCode: "desktop_pre_submit_validation_failed", ErrorDetail: "cookie=secret"},
	}
	journal := publishJournal{RecordID: 6322, AttemptID: "attempt-a", LeaseID: "lease-a"}
	terminal, checkpointed, err := coordinator.applyStatus(context.Background(), task, status, &journal, false)
	if err != nil || !terminal || checkpointed {
		t.Fatalf("failure was not confirmed before checkpoint: terminal=%v checkpointed=%v err=%v", terminal, checkpointed, err)
	}
	coordinator.recordBatchOutcome(publishOutcomeFailed)
	view := coordinator.View()
	if view.Status != "failed" || view.BatchFailed != 1 || view.FinalValidation == nil ||
		view.FinalValidation.RecordID != 6322 || view.FinalValidation.Check != "fingerprint" ||
		view.FinalValidation.Reason != "content_changed" {
		t.Fatalf("diagnostic missing from batch view: %+v", view)
	}
	encoded, _ := json.Marshal(cloudEvent)
	if strings.Contains(string(encoded), "cookie=secret") || strings.Contains(string(encoded), "private-page-secret") ||
		strings.Contains(string(encoded), `"raw"`) {
		t.Fatalf("private detail escaped into cloud event: %s", encoded)
	}
	if strings.Contains(view.CurrentStep+view.LastError, "secret") {
		t.Fatalf("private detail escaped into desktop view: %+v", view)
	}
	var payload map[string]string
	if err := json.Unmarshal(cloudEvent.Payload, &payload); err != nil ||
		payload["finalValidationCheck"] != "fingerprint" || payload["finalValidationReason"] != "content_changed" {
		t.Fatalf("safe diagnosis missing from cloud event: %v %+v", err, payload)
	}
}
