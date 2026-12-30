//go:build desktopacceptance

package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

// BootstrapNavigationDiagnostic contains only fixed classifications emitted by
// the Baijiahao bootstrap guard. Raw event payloads never leave this parser.
type BootstrapNavigationDiagnostic struct {
	CDPAttached              bool   `json:"cdp_attached"`
	RequestReason            string `json:"request_reason"`
	NavigationType           string `json:"navigation_type"`
	NetworkInitiator         string `json:"network_initiator"`
	SameEditorPath           bool   `json:"same_editor_path"`
	Allowed                  bool   `json:"allowed"`
	RedirectCount            uint8  `json:"redirect_count"`
	LimitHit                 bool   `json:"limit_hit"`
	NavigationOrdinal        string `json:"navigation_ordinal"`
	AgentNavigationOutcome   string `json:"agent_navigation_outcome"`
	RendererRequestGate      string `json:"renderer_request_gate"`
	UnboundStartSeen         bool   `json:"unbound_start_seen"`
	UnboundDocumentSeen      bool   `json:"unbound_document_seen"`
	UnboundCommitSeen        bool   `json:"unbound_commit_seen"`
	BootstrapActive          bool   `json:"bootstrap_active"`
	BaselinePending          bool   `json:"baseline_pending"`
	HumanClear               bool   `json:"human_clear"`
	CheckpointClear          bool   `json:"checkpoint_clear"`
	FinalPhaseClear          bool   `json:"final_phase_clear"`
	BootstrapGenerationMatch bool   `json:"bootstrap_generation_match"`
	RequestPresent           bool   `json:"request_present"`
	RequestURLMatch          bool   `json:"request_url_match"`
	RequestGenerationMatch   bool   `json:"request_generation_match"`
	StartSeen                bool   `json:"start_seen"`
	DocumentRequestSeen      bool   `json:"document_request_seen"`
	DocumentLoaderMatch      bool   `json:"document_loader_match"`
	DocumentRequestIDPresent bool   `json:"document_request_id_present"`
	RequestIDEqualsLoader    bool   `json:"request_id_equals_loader"`
	DocumentURLMatch         bool   `json:"document_url_match"`
	DocumentScriptInitiated  bool   `json:"document_script_initiated"`
	DocumentBeforeStart      bool   `json:"document_before_start"`
	RequestFresh             bool   `json:"request_fresh"`
	WithinBootstrapWindow    bool   `json:"within_bootstrap_window"`
	UnderRedirectLimit       bool   `json:"under_redirect_limit"`
	FirstRejectedGate        string `json:"first_rejected_gate,omitempty"`
	FirstHumanEventType      string `json:"first_human_event_type,omitempty"`
}

type BootstrapFirstHumanActivity struct {
	EventType              string `json:"event_type"`
	Page                   string `json:"page"`
	DuringAgentWrite       bool   `json:"during_agent_write"`
	PendingRendererRequest bool   `json:"pending_renderer_request"`
	CDPAttached            bool   `json:"cdp_attached"`
}

func observeBootstrapNavigationDiagnostic(current *BootstrapNavigationDiagnostic, platformCode string, events []sidecar.PublishEvent) *BootstrapNavigationDiagnostic {
	if platformCode != "baijiahao" {
		return current
	}
	for _, event := range events {
		if event.EventType != "bootstrap_navigation_diagnostic" {
			continue
		}
		if parsed := parseBootstrapNavigationDiagnostic(event.Payload); parsed != nil {
			if current != nil {
				if current.FirstRejectedGate != "" && current.FirstRejectedGate != "none" {
					parsed.FirstRejectedGate = current.FirstRejectedGate
				}
				if current.FirstHumanEventType != "" && current.FirstHumanEventType != "none" {
					parsed.FirstHumanEventType = current.FirstHumanEventType
				}
			}
			current = parsed
		}
	}
	return current
}

func parseBootstrapNavigationDiagnostic(payload map[string]any) *BootstrapNavigationDiagnostic {
	diagnostic := parseBootstrapNavigationDiagnosticBase(payload)
	if diagnostic == nil {
		return nil
	}
	gate, gateOK := bootstrapRejectedGate(payload["firstRejectedGate"])
	humanType, humanOK := bootstrapHumanEventType(payload["firstHumanEventType"])
	if !gateOK || !humanOK {
		return nil
	}
	diagnostic.FirstRejectedGate = gate
	diagnostic.FirstHumanEventType = humanType
	return diagnostic
}

func parseBootstrapNavigationDiagnosticBase(payload map[string]any) *BootstrapNavigationDiagnostic {
	if payload == nil {
		return nil
	}
	for _, key := range []string{
		"cdpAttached", "sameEditorPath", "allowed", "limitHit",
		"unboundStartSeen", "unboundDocumentSeen", "unboundCommitSeen",
		"bootstrapActive", "baselinePending", "humanClear", "checkpointClear", "finalPhaseClear", "bootstrapGenerationMatch",
		"requestPresent", "requestUrlMatch", "requestGenerationMatch", "startSeen", "documentRequestSeen",
		"documentLoaderMatch", "documentRequestIdPresent", "requestIdEqualsLoader", "documentUrlMatch",
		"documentScriptInitiated", "documentBeforeStart", "requestFresh", "withinBootstrapWindow", "underRedirectLimit",
	} {
		if _, ok := payload[key].(bool); !ok {
			return nil
		}
	}
	boolValue := func(key string) bool { return payload[key].(bool) }
	reason, reasonOK := bootstrapDiagnosticEnum(payload["requestReason"], "none", "scriptInitiated", "httpHeaderRefresh", "metaTagRefresh", "reload")
	navigationType, navigationOK := bootstrapDiagnosticEnum(payload["navigationType"], "none", "differentDocument", "reload", "reloadBypassingCache", "other")
	initiator, initiatorOK := bootstrapDiagnosticEnum(payload["networkInitiator"], "none", "script", "other", "parser", "preload")
	ordinal, ordinalOK := bootstrapDiagnosticEnum(payload["navigationOrdinal"], "none", "first", "second", "third_or_later")
	agentOutcome, agentOutcomeOK := bootstrapDiagnosticEnum(payload["agentNavigationOutcome"], "not_started", "pending", "allowed", "denied")
	rendererGate, rendererGateOK := bootstrapDiagnosticEnum(payload["rendererRequestGate"], "none", "agent_overlap", "reason", "disposition", "url", "conflict", "overlap", "accepted")
	count, countOK := payload["redirectCount"].(float64)
	if !reasonOK || !navigationOK || !initiatorOK || !ordinalOK || !agentOutcomeOK || !rendererGateOK ||
		!countOK || count < 0 || count > 3 || count != float64(uint8(count)) {
		return nil
	}
	return &BootstrapNavigationDiagnostic{
		CDPAttached: boolValue("cdpAttached"), RequestReason: reason, NavigationType: navigationType,
		NetworkInitiator: initiator, SameEditorPath: boolValue("sameEditorPath"), Allowed: boolValue("allowed"),
		RedirectCount: uint8(count), LimitHit: boolValue("limitHit"),
		NavigationOrdinal: ordinal, AgentNavigationOutcome: agentOutcome, RendererRequestGate: rendererGate,
		UnboundStartSeen: boolValue("unboundStartSeen"), UnboundDocumentSeen: boolValue("unboundDocumentSeen"),
		UnboundCommitSeen: boolValue("unboundCommitSeen"),
		BootstrapActive:   boolValue("bootstrapActive"), BaselinePending: boolValue("baselinePending"),
		HumanClear: boolValue("humanClear"), CheckpointClear: boolValue("checkpointClear"),
		FinalPhaseClear: boolValue("finalPhaseClear"), BootstrapGenerationMatch: boolValue("bootstrapGenerationMatch"),
		RequestPresent: boolValue("requestPresent"), RequestURLMatch: boolValue("requestUrlMatch"),
		RequestGenerationMatch: boolValue("requestGenerationMatch"), StartSeen: boolValue("startSeen"),
		DocumentRequestSeen: boolValue("documentRequestSeen"), DocumentLoaderMatch: boolValue("documentLoaderMatch"),
		DocumentRequestIDPresent: boolValue("documentRequestIdPresent"), RequestIDEqualsLoader: boolValue("requestIdEqualsLoader"),
		DocumentURLMatch: boolValue("documentUrlMatch"), DocumentScriptInitiated: boolValue("documentScriptInitiated"),
		DocumentBeforeStart: boolValue("documentBeforeStart"), RequestFresh: boolValue("requestFresh"),
		WithinBootstrapWindow: boolValue("withinBootstrapWindow"), UnderRedirectLimit: boolValue("underRedirectLimit"),
	}
}

func bootstrapRejectedGate(value any) (string, bool) {
	return bootstrapDiagnosticEnum(value,
		"none", "sameEditorPath", "bootstrapActive", "baselinePending", "humanClear", "checkpointClear",
		"finalPhaseClear", "bootstrapGenerationMatch", "requestPresent", "requestUrlMatch", "requestGenerationMatch",
		"startSeen", "documentRequestSeen", "documentLoaderMatch", "documentRequestIdPresent", "documentUrlMatch",
		"documentScriptInitiated", "requestFresh", "withinBootstrapWindow", "underRedirectLimit", "navigationOverlap", "other")
}

func bootstrapHumanEventType(value any) (string, bool) {
	return bootstrapDiagnosticEnum(value,
		"none", "other", "navigation", "page_created", "page_closed", "pointerdown", "pointerup", "mousedown", "mouseup",
		"click", "submit", "keydown", "keypress", "keyup", "input", "change", "wheel", "touchstart", "touchend",
		"manual_submit_requested")
}

func parseBootstrapFirstRejectedNavigation(payload map[string]any) *BootstrapNavigationDiagnostic {
	diagnostic := parseBootstrapNavigationDiagnosticBase(payload)
	if diagnostic == nil {
		return nil
	}
	gate, ok := bootstrapRejectedGate(payload["firstRejectedGate"])
	if !ok {
		return nil
	}
	diagnostic.FirstRejectedGate = gate
	return diagnostic
}

func parseBootstrapFirstHumanActivity(payload map[string]any) *BootstrapFirstHumanActivity {
	if payload == nil {
		return nil
	}
	eventType, eventOK := bootstrapHumanEventType(payload["eventType"])
	page, pageOK := bootstrapDiagnosticEnum(payload["page"], "primary", "popup", "none")
	duringAgentWrite, writingOK := payload["duringAgentWrite"].(bool)
	pendingRendererRequest, pendingOK := payload["pendingRendererRequest"].(bool)
	cdpAttached, cdpOK := payload["cdpAttached"].(bool)
	if !eventOK || !pageOK || !writingOK || !pendingOK || !cdpOK {
		return nil
	}
	return &BootstrapFirstHumanActivity{
		EventType: eventType, Page: page, DuringAgentWrite: duringAgentWrite,
		PendingRendererRequest: pendingRendererRequest, CDPAttached: cdpAttached,
	}
}

func observeBootstrapFirstRejectedNavigation(current *BootstrapNavigationDiagnostic, platformCode string, events []sidecar.PublishEvent) *BootstrapNavigationDiagnostic {
	if platformCode != "baijiahao" || current != nil {
		return current
	}
	for _, event := range events {
		if event.EventType == "bootstrap_first_rejected_navigation" {
			if parsed := parseBootstrapFirstRejectedNavigation(event.Payload); parsed != nil {
				return parsed
			}
		}
	}
	return nil
}

func observeBootstrapFirstHumanActivity(current *BootstrapFirstHumanActivity, platformCode string, events []sidecar.PublishEvent) *BootstrapFirstHumanActivity {
	if platformCode != "baijiahao" || current != nil {
		return current
	}
	for _, event := range events {
		if event.EventType == "bootstrap_first_human_activity" {
			if parsed := parseBootstrapFirstHumanActivity(event.Payload); parsed != nil {
				return parsed
			}
		}
	}
	return nil
}

func bootstrapDiagnosticEnum(value any, allowed ...string) (string, bool) {
	text, ok := value.(string)
	if !ok {
		return "", false
	}
	for _, candidate := range allowed {
		if text == candidate {
			return text, true
		}
	}
	return "", false
}

func bootstrapDiagnosticStep(diagnostic *BootstrapNavigationDiagnostic) string {
	if diagnostic == nil {
		return "启动导航诊断：未收到"
	}
	base := fmt.Sprintf("启动导航诊断：请求=%s，导航=%s，发起=%s，同编辑页=%t，放行=%t，重定向=%d，CDP=%t，触顶=%t，序位=%s，Agent导航=%s，渲染请求门禁=%s",
		diagnostic.RequestReason, diagnostic.NavigationType, diagnostic.NetworkInitiator,
		diagnostic.SameEditorPath, diagnostic.Allowed, diagnostic.RedirectCount,
		diagnostic.CDPAttached, diagnostic.LimitHit, diagnostic.NavigationOrdinal,
		diagnostic.AgentNavigationOutcome, diagnostic.RendererRequestGate)
	if diagnostic.FirstRejectedGate != "" {
		base += "，首拒门禁=" + diagnostic.FirstRejectedGate
	}
	if diagnostic.FirstHumanEventType != "" {
		base += "，首人工=" + diagnostic.FirstHumanEventType
	}
	state := formatBootstrapFlagGroup("状态", []bootstrapFlag{
		{"bootstrapActive", diagnostic.BootstrapActive}, {"baselinePending", diagnostic.BaselinePending},
		{"humanClear", diagnostic.HumanClear}, {"checkpointClear", diagnostic.CheckpointClear},
		{"finalPhaseClear", diagnostic.FinalPhaseClear}, {"bootstrapGenerationMatch", diagnostic.BootstrapGenerationMatch},
	})
	request := formatBootstrapFlagGroup("请求", []bootstrapFlag{
		{"requestPresent", diagnostic.RequestPresent}, {"requestUrlMatch", diagnostic.RequestURLMatch},
		{"requestGenerationMatch", diagnostic.RequestGenerationMatch}, {"requestFresh", diagnostic.RequestFresh},
		{"withinBootstrapWindow", diagnostic.WithinBootstrapWindow}, {"underRedirectLimit", diagnostic.UnderRedirectLimit},
	})
	document := formatBootstrapFlagGroup("文档", []bootstrapFlag{
		{"startSeen", diagnostic.StartSeen}, {"documentRequestSeen", diagnostic.DocumentRequestSeen},
		{"documentLoaderMatch", diagnostic.DocumentLoaderMatch}, {"documentRequestIdPresent", diagnostic.DocumentRequestIDPresent},
		{"requestIdEqualsLoader(仅诊断)", diagnostic.RequestIDEqualsLoader}, {"documentUrlMatch", diagnostic.DocumentURLMatch},
		{"documentScriptInitiated", diagnostic.DocumentScriptInitiated}, {"documentBeforeStart", diagnostic.DocumentBeforeStart},
	})
	unbound := formatBootstrapFlagGroup("未绑定导航", []bootstrapFlag{
		{"unboundStartSeen", diagnostic.UnboundStartSeen}, {"unboundDocumentSeen", diagnostic.UnboundDocumentSeen},
		{"unboundCommitSeen", diagnostic.UnboundCommitSeen},
	})
	return strings.Join([]string{base, state, request, document, unbound}, "；")
}

func bootstrapFirstRejectedStep(diagnostic *BootstrapNavigationDiagnostic) string {
	if diagnostic == nil {
		return "首拒导航：未收到"
	}
	return strings.Replace(bootstrapDiagnosticStep(diagnostic), "启动导航诊断", "首拒导航", 1)
}

func bootstrapFirstHumanStep(activity *BootstrapFirstHumanActivity) string {
	if activity == nil {
		return "首个人工事件：未收到"
	}
	return fmt.Sprintf("首个人工事件：类型=%s，页面=%s，Agent写入中=%t，待处理渲染请求=%t，CDP=%t",
		activity.EventType, activity.Page, activity.DuringAgentWrite, activity.PendingRendererRequest, activity.CDPAttached)
}

type bootstrapFlag struct {
	name  string
	value bool
}

func formatBootstrapFlagGroup(name string, flags []bootstrapFlag) string {
	parts := make([]string, 0, len(flags))
	for _, flag := range flags {
		parts = append(parts, fmt.Sprintf("%s=%t", flag.name, flag.value))
	}
	return name + "[" + strings.Join(parts, ",") + "]"
}

type targetDryRunStatusReader interface {
	PublishStatus(context.Context, string, uint64) (*sidecar.PublishStatus, error)
}

// Read once before PublishClose removes the sidecar session. A missing or timed
// out diagnostic never changes the cancellation outcome or delays cleanup beyond
// the caller's short deadline.
func captureCancelledTargetDryRunDiagnostic(ctx context.Context, reader targetDryRunStatusReader, runID string, sequence uint64, out *TargetArticleDryRunResult) {
	if out == nil || out.PlatformCode != "baijiahao" {
		return
	}
	status, err := reader.PublishStatus(ctx, runID, sequence)
	if err != nil || status == nil {
		return
	}
	out.BootstrapNavigationDiagnostic = observeBootstrapNavigationDiagnostic(out.BootstrapNavigationDiagnostic, out.PlatformCode, status.Events)
	out.BootstrapFirstRejectedNavigation = observeBootstrapFirstRejectedNavigation(out.BootstrapFirstRejectedNavigation, out.PlatformCode, status.Events)
	out.navigationTrace = observeBaijiahaoNavigationTrace(out.navigationTrace, out.PlatformCode, status.Events)
	out.BootstrapFirstHumanActivity = observeBootstrapFirstHumanActivity(out.BootstrapFirstHumanActivity, out.PlatformCode, status.Events)
}
