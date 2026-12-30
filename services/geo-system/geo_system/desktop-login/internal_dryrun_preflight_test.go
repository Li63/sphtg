package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

func TestToutiaoInternalDryRunRequiresClearSystemPreflight(t *testing.T) {
	clear := api.InternalPreSubmitPreflightResponse{
		Status: "clear", Reason: "clear", SameTitleRecords: 0, ActiveSessions: 0,
	}
	if !internalToutiaoSystemPreflightClear(&clear) {
		t.Fatal("clear system preflight rejected")
	}
	for name, result := range map[string]*api.InternalPreSubmitPreflightResponse{
		"missing":        nil,
		"unverified":     {Status: "unverified", Reason: "subject_unverified"},
		"duplicate":      {Status: "blocked", Reason: "duplicate_title", SameTitleRecords: 1},
		"busy":           {Status: "blocked", Reason: "active_session", ActiveSessions: 1},
		"inconsistent":   {Status: "clear", Reason: "clear", ActiveSessions: 1},
		"missing reason": {Status: "clear"},
	} {
		if internalToutiaoSystemPreflightClear(result) {
			t.Errorf("%s unexpectedly permitted prefill", name)
		}
	}
}

func TestInternalToutiaoSampleTitleMatchesSignedServerRule(t *testing.T) {
	title := internalToutiaoSampleTitle("session-1")
	if title != "头条预填-84097828fc31a8c8d29210df" ||
		len([]rune(title)) > 30 || strings.Contains(title, "session-1") {
		t.Fatalf("invalid session-bound local sample title")
	}
}

func TestToutiaoRecheckEventRequiresFixedAgentAndCode(t *testing.T) {
	valid := sidecar.PublishEvent{Sequence: 7, AgentName: "PreflightAgent",
		EventType: "toutiao_system_recheck_requested", Payload: map[string]any{"code": "required"}}
	if requested, err := toutiaoRecheckRequest([]sidecar.PublishEvent{valid}, 6); err != nil || !requested {
		t.Fatalf("valid event rejected: requested=%v err=%v", requested, err)
	}
	if requested, err := toutiaoRecheckRequest([]sidecar.PublishEvent{valid}, 7); err != nil || requested {
		t.Fatalf("old event replayed: requested=%v err=%v", requested, err)
	}
	for name, event := range map[string]sidecar.PublishEvent{
		"wrong agent": {Sequence: 7, AgentName: "PublisherAgent", EventType: valid.EventType, Payload: valid.Payload},
		"wrong code":  {Sequence: 7, AgentName: "PreflightAgent", EventType: valid.EventType, Payload: map[string]any{"code": "clear"}},
	} {
		if requested, err := toutiaoRecheckRequest([]sidecar.PublishEvent{event}, 6); err == nil || requested {
			t.Errorf("%s admitted: requested=%v err=%v", name, requested, err)
		}
	}
	if requested, err := toutiaoRecheckRequest([]sidecar.PublishEvent{valid, valid}, 6); err == nil || requested {
		t.Fatalf("duplicate event admitted: requested=%v err=%v", requested, err)
	}
}

func TestToutiaoSecondPreflightNeverAcknowledgesUnverifiedSession(t *testing.T) {
	for name, response := range map[string]*api.InternalPreSubmitPreflightResponse{
		"missing":   nil,
		"cancelled": {Status: "unverified", Reason: "session_unverified"},
		"busy":      {Status: "blocked", Reason: "account_busy", ActiveSessions: 1},
	} {
		acked := false
		err := runToutiaoRecheck(context.Background(),
			func(context.Context) (*api.InternalPreSubmitPreflightResponse, error) { return response, nil },
			func(context.Context) error { acked = true; return nil })
		if err == nil || acked {
			t.Errorf("%s permitted acknowledgement: err=%v acked=%v", name, err, acked)
		}
	}
	acked := false
	err := runToutiaoRecheck(context.Background(),
		func(context.Context) (*api.InternalPreSubmitPreflightResponse, error) {
			return nil, errors.New("private database failure")
		},
		func(context.Context) error { acked = true; return nil })
	if err == nil || acked || strings.Contains(err.Error(), "private") {
		t.Fatalf("query failure leaked or acknowledged: err=%v acked=%v", err, acked)
	}
	clear := &api.InternalPreSubmitPreflightResponse{Status: "clear", Reason: "clear"}
	err = runToutiaoRecheck(context.Background(),
		func(context.Context) (*api.InternalPreSubmitPreflightResponse, error) { return clear, nil },
		func(context.Context) error { acked = true; return nil })
	if err != nil || !acked {
		t.Fatalf("clear preflight was not acknowledged: err=%v acked=%v", err, acked)
	}
}
