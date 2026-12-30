//go:build desktopacceptance

package main

import (
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

func TestObserveCSDNContinuityDiagnosticWhitelist(t *testing.T) {
	valid := sidecar.PublishEvent{AgentName: "PreflightAgent", EventType: "csdn_continuity_diagnostic", Payload: map[string]any{
		"credentialPairComplete": true, "comparisonMode": "identity_pair", "failureClass": "cookie",
	}}
	got := observeCSDNContinuityDiagnostic(nil, "csdn", []sidecar.PublishEvent{valid})
	if got == nil || !got.CredentialPairComplete || got.ComparisonMode != "identity_pair" || got.FailureClass != "cookie" {
		t.Fatalf("expected fixed CSDN diagnosis, got %#v", got)
	}
	if step := csdnContinuityStep(got); !strings.Contains(step, "Cookie 连续性失败") || strings.Contains(step, "UserToken") {
		t.Fatalf("diagnosis must contain only fixed labels: %s", step)
	}
	for _, event := range []sidecar.PublishEvent{
		{AgentName: "OtherAgent", EventType: valid.EventType, Payload: valid.Payload},
		{AgentName: valid.AgentName, EventType: valid.EventType, Payload: map[string]any{"credentialPairComplete": true, "comparisonMode": "identity_pair", "failureClass": "cookie", "UserToken": "secret"}},
		{AgentName: valid.AgentName, EventType: valid.EventType, Payload: map[string]any{"credentialPairComplete": true, "comparisonMode": "full_snapshot", "failureClass": "cookie"}},
		{AgentName: valid.AgentName, EventType: valid.EventType, Payload: map[string]any{"credentialPairComplete": true, "comparisonMode": "identity_pair", "failureClass": "UserToken=secret"}},
	} {
		if next := observeCSDNContinuityDiagnostic(got, "csdn", []sidecar.PublishEvent{event}); next != got {
			t.Fatalf("unexpected payload must not replace fixed diagnosis: %#v", next)
		}
	}
	if observeCSDNContinuityDiagnostic(nil, "sohu", []sidecar.PublishEvent{valid}) != nil {
		t.Fatal("CSDN diagnosis must not appear on another platform")
	}
}
