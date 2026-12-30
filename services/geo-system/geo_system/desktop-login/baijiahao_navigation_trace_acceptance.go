//go:build desktopacceptance

package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

const baijiahaoNavigationTraceLogName = "baijiahao-navigation-trace.jsonl"
const baijiahaoNavigationTraceMaxEvents = 32

type baijiahaoNavigationEvent struct {
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
}

type baijiahaoNavigationTrace struct {
	Events    []baijiahaoNavigationEvent `json:"events"`
	Truncated bool                       `json:"truncated"`
}

var baijiahaoNavigationTraceDetails = map[string]map[string]bool{
	"agent_navigate":       {"issued": true},
	"requested":            {"scriptInitiated": true, "httpHeaderRefresh": true, "metaTagRefresh": true, "reload": true, "other": true},
	"started":              {"differentDocument": true, "sameDocument": true, "reload": true, "reloadBypassingCache": true, "other": true},
	"within_document":      {"same_document": true},
	"document_request":     {"script": true, "other": true, "parser": true, "preload": true},
	"reload_script_source": {"baidu_first_party": true, "baidu_static": true, "browser_extension": true, "inline_or_unknown": true, "other_http": true, "other_scheme": true, "no_stack": true},
	"api_error":            {"401": true, "403": true, "429": true, "other_4xx": true, "5xx": true},
	"document_redirect":    {"2xx": true, "3xx": true, "4xx": true, "5xx": true, "other": true},
	"document_response":    {"2xx": true, "3xx": true, "4xx": true, "5xx": true, "other": true},
	"document_failed":      {"cancelled": true, "blocked": true, "network_or_other": true},
	"committed":            {"main_frame": true},
	"playwright_commit":    {"main_frame": true},
}

func observeBaijiahaoNavigationTrace(current *baijiahaoNavigationTrace, platform string, events []sidecar.PublishEvent) *baijiahaoNavigationTrace {
	if platform != "baijiahao" || current != nil {
		return current
	}
	for _, event := range events {
		if event.EventType == "bootstrap_navigation_trace" {
			if trace := parseBaijiahaoNavigationTrace(event.Payload); trace != nil {
				return trace
			}
		}
	}
	return nil
}

func parseBaijiahaoNavigationTrace(payload map[string]any) *baijiahaoNavigationTrace {
	if payload == nil {
		return nil
	}
	raw, ok := payload["events"].([]any)
	if !ok || len(raw) > baijiahaoNavigationTraceMaxEvents {
		return nil
	}
	truncated, ok := payload["truncated"].(bool)
	if !ok {
		return nil
	}
	trace := &baijiahaoNavigationTrace{Truncated: truncated}
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			return nil
		}
		kind, kindOK := m["kind"].(string)
		detail, detailOK := m["detail"].(string)
		if !kindOK || !detailOK || !baijiahaoNavigationTraceDetails[kind][detail] {
			return nil
		}
		trace.Events = append(trace.Events, baijiahaoNavigationEvent{Kind: kind, Detail: detail})
	}
	return trace
}

func baijiahaoNavigationTraceRecord(trace *baijiahaoNavigationTrace) ([]byte, error) {
	if trace == nil {
		return nil, nil
	}
	if len(trace.Events) > baijiahaoNavigationTraceMaxEvents {
		return nil, errors.New("Baijiahao navigation trace exceeds event limit")
	}
	events := make([]baijiahaoNavigationEvent, 0, len(trace.Events))
	for _, event := range trace.Events {
		if !baijiahaoNavigationTraceDetails[event.Kind][event.Detail] {
			return nil, errors.New("invalid Baijiahao navigation event classification")
		}
		events = append(events, baijiahaoNavigationEvent{Kind: event.Kind, Detail: event.Detail})
	}
	line, err := json.Marshal(map[string]any{
		"event": "baijiahao_navigation_trace", "events": events,
		"truncated": trace.Truncated,
	})
	if err != nil {
		return nil, err
	}
	if len(line)+1 > baijiahaoFirstRejectionMaxLine {
		return nil, errors.New("Baijiahao navigation trace exceeds line limit")
	}
	return append(line, '\n'), nil
}

func persistBaijiahaoNavigationTrace(trace *baijiahaoNavigationTrace) error {
	base, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	return writeBaijiahaoNavigationTrace(filepath.Join(base, "GeoSystem", "DesktopLogin", "baijiahao-acceptance"), trace)
}

func writeBaijiahaoNavigationTrace(directory string, trace *baijiahaoNavigationTrace) error {
	line, err := baijiahaoNavigationTraceRecord(trace)
	if err != nil || line == nil {
		return err
	}
	return appendBaijiahaoDiagnostic(directory, baijiahaoNavigationTraceLogName, line)
}
