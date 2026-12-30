//go:build desktopacceptance

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

func TestBaijiahaoNavigationTraceStrictSchemaAndPrivacy(t *testing.T) {
	unsafe := "https://secret.invalid/?cookie=private"
	payload := map[string]any{
		"events": []any{
			map[string]any{"kind": "requested", "detail": "scriptInitiated", "url": unsafe},
			map[string]any{"kind": "document_redirect", "detail": "3xx", "title": unsafe},
			map[string]any{"kind": "document_failed", "detail": "cancelled", "requestId": unsafe},
			map[string]any{"kind": "reload_script_source", "detail": "baidu_first_party", "scriptURL": unsafe},
			map[string]any{"kind": "api_error", "detail": "401", "endpoint": unsafe},
		},
		"truncated": false,
		"raw":       unsafe,
	}
	trace := parseBaijiahaoNavigationTrace(payload)
	if trace == nil {
		t.Fatal("valid fixed classifications were rejected")
	}
	line, err := baijiahaoNavigationTraceRecord(trace)
	if err != nil || strings.Contains(string(line), unsafe) || len(line) > baijiahaoFirstRejectionMaxLine {
		t.Fatalf("unsafe trace: %s %v", line, err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(line, &decoded); err != nil || len(decoded) != 3 {
		t.Fatalf("unexpected record schema: %v %v", decoded, err)
	}
	for _, bad := range []map[string]any{
		{"events": []any{map[string]any{"kind": "requested", "detail": unsafe}}, "truncated": false},
		{"events": []any{map[string]any{"kind": unsafe, "detail": "other"}}, "truncated": false},
		{"events": make([]any, 33), "truncated": false},
		{"events": []any{}, "truncated": unsafe},
	} {
		if parseBaijiahaoNavigationTrace(bad) != nil {
			t.Fatalf("accepted unsafe trace: %v", bad)
		}
	}
	bounded := &baijiahaoNavigationTrace{Truncated: true}
	for range baijiahaoNavigationTraceMaxEvents {
		bounded.Events = append(bounded.Events, baijiahaoNavigationEvent{Kind: "requested", Detail: "httpHeaderRefresh"})
	}
	if line, err := baijiahaoNavigationTraceRecord(bounded); err != nil || len(line) > baijiahaoFirstRejectionMaxLine {
		t.Fatalf("maximum trace cannot fit in one bounded line: %d %v", len(line), err)
	}
}

func TestBaijiahaoFailedDryRunPersistsTraceBeforeClose(t *testing.T) {
	payload := map[string]any{"events": []any{map[string]any{"kind": "started", "detail": "reload"}}, "truncated": false}
	out := &TargetArticleDryRunResult{PlatformCode: "baijiahao"}
	out.navigationTrace = observeBaijiahaoNavigationTrace(nil, "baijiahao", []sidecar.PublishEvent{{EventType: "bootstrap_navigation_trace", Payload: payload}})
	if out.navigationTrace == nil {
		t.Fatal("sidecar trace was not parsed")
	}
	actions := []string{}
	directory := t.TempDir()
	closeTargetDryRunSession(firstRejectionCloser{&actions}, "run-secret", errors.New("failed"), out,
		func(*BootstrapNavigationDiagnostic) error { t.Fatal("unexpected first-rejection record"); return nil },
		func(trace *baijiahaoNavigationTrace) error {
			actions = append(actions, "persist")
			return writeBaijiahaoNavigationTrace(directory, trace)
		})
	if strings.Join(actions, ",") != "cancel,persist,close" {
		t.Fatalf("wrong cleanup order: %v", actions)
	}
	data, err := os.ReadFile(filepath.Join(directory, baijiahaoNavigationTraceLogName))
	if err != nil || strings.Contains(string(data), "run-secret") {
		t.Fatalf("trace unavailable or leaked run ID: %s %v", data, err)
	}
	info, err := os.Stat(filepath.Join(directory, baijiahaoNavigationTraceLogName))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("trace permissions: %v %v", info, err)
	}
	// Cancellation also carries the trace; other platforms do not.
	count := 0
	closeTargetDryRunSession(firstRejectionCloser{&actions}, "run-secret", context.Canceled,
		&TargetArticleDryRunResult{PlatformCode: "zhihu", navigationTrace: out.navigationTrace},
		func(*BootstrapNavigationDiagnostic) error { return nil },
		func(*baijiahaoNavigationTrace) error { count++; return nil })
	if count != 0 {
		t.Fatal("non-Baijiahao trace was persisted")
	}
}
