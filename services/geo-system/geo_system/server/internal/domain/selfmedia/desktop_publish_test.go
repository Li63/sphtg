package selfmedia

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestDesktopPublishPlatformAllowlist(t *testing.T) {
	if got := len(desktopPublishPlatforms); got != 20 {
		t.Fatalf("desktop capability count=%d, want 20", got)
	}
	for _, code := range AllCodes() {
		if !DesktopPublishSupported(code) {
			t.Fatalf("expected %s to have a desktop adapter", code)
		}
	}
	for _, code := range []string{"", "unknown", "toutiao-extra"} {
		if DesktopPublishSupported(code) {
			t.Fatalf("unexpected desktop platform %s", code)
		}
	}
}

func TestDesktopAssetRefIsBoundToClaimedAttemptSnapshot(t *testing.T) {
	raw, err := json.Marshal(recordExtra{
		DesktopAttemptID: "attempt-a",
		DesktopAssets: []DesktopTaskAsset{
			{ID: "cover", SourceRef: "https://cdn.example.test/original.png", Kind: "cover"},
			{ID: "inline-0", SourceRef: "https://cdn.example.test/original-inline.png", Kind: "inline"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if ref, ok := desktopAssetRef(raw, "attempt-a", "cover"); !ok || ref != "https://cdn.example.test/original.png" {
		t.Fatalf("claimed snapshot was not resolved: ref=%q ok=%v", ref, ok)
	}
	if _, ok := desktopAssetRef(raw, "attempt-b", "cover"); ok {
		t.Fatal("another attempt must not reuse a stale asset snapshot")
	}
	if _, ok := desktopAssetRef(raw, "attempt-a", "inline-9"); ok {
		t.Fatal("an asset outside the claimed manifest must be rejected")
	}
}

func TestDesktopControlModes(t *testing.T) {
	for _, mode := range []string{"agent", "human_active", "resume_validating", "paused", "manual_final_waiting", "final_submitting"} {
		if !validDesktopControlMode(mode) {
			t.Fatalf("expected valid mode %s", mode)
		}
	}
	if validDesktopControlMode("concurrent") {
		t.Fatal("concurrent browser writers must never be accepted")
	}
}

func TestDesktopFailureEventPayloadUsesAuthoritativeResultAndSafeStage(t *testing.T) {
	raw := json.RawMessage(`{"code":"stale","message":"stale","failureStage":"baseline_capture","raw":"must-drop"}`)
	got := desktopFailureEventPayload(raw, "desktop_storage_baseline_failed", "登录态基线读取失败", "toutiao", false)
	var payload map[string]string
	if err := json.Unmarshal(got, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["code"] != "desktop_storage_baseline_failed" || payload["message"] != "登录态基线读取失败" ||
		payload["failureStage"] != "baseline_capture" || len(payload) != 3 {
		t.Fatalf("failure payload was not normalized: %#v", payload)
	}
	got = desktopFailureEventPayload(json.RawMessage(`{"broken"`), "submit_result_unknown", "待人工核验", "toutiao", true)
	payload = nil
	if err := json.Unmarshal(got, &payload); err != nil || payload["code"] != "submit_result_unknown" || len(payload) != 2 {
		t.Fatalf("invalid input changed authoritative failure payload: %s err=%v", got, err)
	}
}

func TestDesktopFailureReasonAllowlistAndSafeMessages(t *testing.T) {
	for _, test := range []struct {
		platform, code, raw, reason, message string
	}{
		{"jianshu", "platform_down", `{"draftSaveReason":"draft_identity_changed","url":"https://private.invalid"}`, "draft_identity_changed", "简书草稿身份变化，最终发布未开始"},
		{"jianshu", "platform_down", `{"draftSaveReason":"body_mismatch"}`, "body_mismatch", "简书草稿正文与目标文章不一致，最终发布未开始"},
		{"jianshu", "platform_down", `{"draftSaveReason":"readback_timeout"}`, "readback_timeout", "简书草稿回读超时，最终发布未开始"},
		{"jianshu", "platform_down", `{"draftSaveReason":"cookie=secret"}`, "", "平台发布页面暂时不可用"},
		{"sohu", "platform_down", `{"draftSaveReason":"body_mismatch"}`, "", "平台发布页面暂时不可用"},
		{"toutiao", "desktop_pre_submit_validation_failed", `{"failureStage":"human_interrupted"}`, "", "人工操作打断自动提交，最终发布未开始"},
	} {
		raw := json.RawMessage(test.raw)
		var payload map[string]string
		if err := json.Unmarshal(desktopFailureEventPayload(raw, test.code, "safe", test.platform, false), &payload); err != nil {
			t.Fatal(err)
		}
		if payload["draftSaveReason"] != test.reason {
			t.Fatalf("%s: reason=%q", test.platform, payload["draftSaveReason"])
		}
		if strings.Contains(string(desktopFailureEventPayload(raw, test.code, "safe", test.platform, false)), "private.invalid") || strings.Contains(string(desktopFailureEventPayload(raw, test.code, "safe", test.platform, false)), "cookie=secret") {
			t.Fatal("untrusted diagnostic leaked into event")
		}
		if got := desktopFailureSafeMessage(test.code, "平台发布页面暂时不可用", test.platform, raw, false); got != test.message {
			t.Fatalf("%s: message=%q, want %q", test.platform, got, test.message)
		}
	}
}

func TestDesktopFailureEventPayloadKeepsOnlyToutiaoTitleSubstage(t *testing.T) {
	for _, test := range []struct {
		name           string
		platform       string
		code           string
		postCheckpoint bool
		substage       string
		expected       string
	}{
		{"title value", "toutiao", "platform_down", false, "title_input_unconfirmed", "title_input_unconfirmed"},
		{"title control", "toutiao", "platform_down", false, "title_control_missing", "title_control_missing"},
		{"unknown value", "toutiao", "platform_down", false, "private_url", ""},
		{"other platform", "csdn", "platform_down", false, "title_input_unconfirmed", ""},
		{"after checkpoint", "toutiao", "submit_result_unknown", true, "title_input_unconfirmed", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]string{
				"failureStage": "platform_execution", "failureSubstage": test.substage,
			})
			var payload map[string]string
			if err := json.Unmarshal(desktopFailureEventPayload(raw, test.code, "safe", test.platform, test.postCheckpoint), &payload); err != nil {
				t.Fatal(err)
			}
			if payload["failureSubstage"] != test.expected {
				t.Fatalf("got failureSubstage=%q, want %q", payload["failureSubstage"], test.expected)
			}
		})
	}
}

func TestDesktopFailureEventPayloadWhitelistsZhihuFinalValidationDiagnostics(t *testing.T) {
	raw := json.RawMessage(`{
		"failureStage":"final_validation",
		"finalValidationCheck":"fingerprint",
		"finalValidationReason":"content_changed",
		"url":"https://example.test/private",
		"rawError":"token=secret"
	}`)
	got := desktopFailureEventPayload(raw, "desktop_pre_submit_validation_failed", "最终提交前校验未通过", "zhihu", false)
	var payload map[string]string
	if err := json.Unmarshal(got, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload) != 5 || payload["finalValidationCheck"] != "fingerprint" ||
		payload["finalValidationReason"] != "content_changed" || payload["failureStage"] != "final_validation" {
		t.Fatalf("unexpected final-validation payload: %#v", payload)
	}
}

func TestDesktopFailureEventPayloadAcceptsZhihuFinalValidationEnums(t *testing.T) {
	for field, values := range map[string][]string{
		"finalValidationCheck": {"page", "assets", "fingerprint", "manual_target", "unknown"},
		"finalValidationReason": {"closed_page", "extra_tab", "origin_changed", "path_changed", "cookies_changed",
			"storage_missing", "structure_changed", "editor_missing", "identity_changed", "content_changed",
			"asset_changed", "target_changed", "probe_error", "unknown"},
	} {
		for _, value := range values {
			raw, err := json.Marshal(map[string]string{"failureStage": "final_validation", field: value})
			if err != nil {
				t.Fatal(err)
			}
			got := desktopFailureEventPayload(raw, "desktop_pre_submit_validation_failed", "safe message", "zhihu", false)
			var payload map[string]string
			if err := json.Unmarshal(got, &payload); err != nil || payload[field] != value || len(payload) != 4 {
				t.Fatalf("contract enum %s=%q was not preserved: %#v err=%v", field, value, payload, err)
			}
		}
	}
}

func TestDesktopFailureEventPayloadRejectsUntrustedZhihuFinalValidationDiagnostics(t *testing.T) {
	for _, test := range []struct {
		name, platform, code, stage string
		postCheckpoint              bool
	}{
		{"wrong platform", "toutiao", "desktop_pre_submit_validation_failed", "final_validation", false},
		{"wrong code", "zhihu", "desktop_publish_failed", "final_validation", false},
		{"wrong stage", "zhihu", "desktop_pre_submit_validation_failed", "baseline_capture", false},
		{"after checkpoint", "zhihu", "desktop_pre_submit_validation_failed", "final_validation", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw, err := json.Marshal(map[string]string{
				"failureStage": test.stage, "finalValidationCheck": "page", "finalValidationReason": "closed_page",
			})
			if err != nil {
				t.Fatal(err)
			}
			got := desktopFailureEventPayload(raw, test.code, "safe message", test.platform, test.postCheckpoint)
			var payload map[string]string
			if err := json.Unmarshal(got, &payload); err != nil || len(payload) != 3 {
				t.Fatalf("diagnostics persisted outside Zhihu final validation: %#v err=%v", payload, err)
			}
		})
	}
	for _, raw := range []json.RawMessage{
		json.RawMessage(`{"failureStage":"final_validation","finalValidationCheck":"https://example.test/private","finalValidationReason":"token=secret"}`),
		json.RawMessage(`{"failureStage":"final_validation","finalValidationCheck":123,"finalValidationReason":{"rawError":"secret"}}`),
	} {
		got := desktopFailureEventPayload(raw, "desktop_pre_submit_validation_failed", "safe message", "zhihu", false)
		var payload map[string]string
		if err := json.Unmarshal(got, &payload); err != nil || len(payload) != 3 {
			t.Fatalf("untrusted diagnostics were persisted: %#v err=%v", payload, err)
		}
	}
}

func TestZhihuFinalValidationFailureKeepsUnknownRetrySafety(t *testing.T) {
	_, _, safety := deriveFailureDiagnostics(
		"zhihu", "final_validation", "desktop_pre_submit_validation_failed", false,
	)
	if safety != retrySafetyOutcomeUnknown {
		t.Fatalf("final validation retry safety = %q, want outcome_unknown", safety)
	}
}

func TestDesktopFailureEventPayloadWhitelistsPostSubmitDiagnostics(t *testing.T) {
	raw := json.RawMessage(`{
		"failureStage":"post_checkpoint",
		"postSubmitCause":"publisher_unconfirmed",
		"postSubmitRequestState":"sent_no_response",
		"postSubmitBusinessState":"unrecognized",
		"postSubmitRoute":"content_list",
		"postSubmitListSurface":"no_candidate_cards",
		"url":"https://example.test/secret",
		"platformPostID":"12345",
		"rawError":"token=secret"
	}`)
	got := desktopFailureEventPayload(raw, "submit_result_unknown", "待人工核验", "toutiao", true)
	var payload map[string]string
	if err := json.Unmarshal(got, &payload); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"code": "submit_result_unknown", "message": "待人工核验",
		"failureStage": "post_checkpoint", "postSubmitCause": "publisher_unconfirmed",
		"postSubmitRequestState": "sent_no_response", "postSubmitBusinessState": "unrecognized",
		"postSubmitRoute": "content_list", "postSubmitListSurface": "no_candidate_cards",
	}
	if len(payload) != len(want) {
		t.Fatalf("unexpected fields in failure event: %#v", payload)
	}
	for key, value := range want {
		if payload[key] != value {
			t.Fatalf("field %s=%q, want %q", key, payload[key], value)
		}
	}
}

func TestDesktopFailureEventPayloadJianshuPostCheckpointUnknown(t *testing.T) {
	if got := desktopFailureRecordStatus("timeout", true); got != publish.StatusUnknown {
		t.Fatalf("post-checkpoint timeout status = %q, want unknown", got)
	}
	raw := json.RawMessage(`{
		"failureStage":"post_checkpoint",
		"postSubmitCause":"publisher_unconfirmed",
		"postSubmitRequestState":"sent_no_response",
		"postSubmitBusinessState":"unrecognized",
		"postSubmitRoute":"content_list",
		"postSubmitListSurface":"no_candidate_cards",
		"rawPrompt":"token=secret",
		"url":"https://example.test/private"
	}`)
	got := desktopFailureEventPayload(raw, "submit_result_unknown", "最终提交结果未知", "jianshu", true)
	var payload map[string]string
	if err := json.Unmarshal(got, &payload); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"code": "submit_result_unknown", "message": "最终提交结果未知",
		"failureStage": "post_checkpoint", "postSubmitCause": "publisher_unconfirmed",
		"postSubmitRequestState": "sent_no_response", "postSubmitBusinessState": "unrecognized",
		"postSubmitRoute": "content_list", "postSubmitListSurface": "no_candidate_cards",
	}
	if len(payload) != len(want) {
		t.Fatalf("unexpected Jianshu failure fields: %#v", payload)
	}
	for key, value := range want {
		if payload[key] != value {
			t.Fatalf("Jianshu field %s = %q, want %q", key, payload[key], value)
		}
	}
}

func TestDesktopFailureEventPayloadJianshuRejectsUntrustedDiagnostics(t *testing.T) {
	raw := json.RawMessage(`{
		"postSubmitCause":"red prompt text",
		"postSubmitRequestState":"https://example.test/private",
		"postSubmitBusinessState":123,
		"postSubmitRoute":{"rawPrompt":"secret"},
		"postSubmitListSurface":"no_candidate_cards EXTRA",
		"rawPrompt":"red prompt text"
	}`)
	for _, test := range []struct {
		name, platform, code string
		postCheckpoint       bool
		payload              json.RawMessage
	}{
		{"untrusted values", "jianshu", "submit_result_unknown", true, raw},
		{"before checkpoint", "jianshu", "submit_result_unknown", false, json.RawMessage(`{"postSubmitCause":"publisher_unconfirmed"}`)},
		{"authoritative failure", "jianshu", "content_rejected", true, json.RawMessage(`{"postSubmitCause":"publisher_unconfirmed"}`)},
		{"other platform", "baijiahao", "submit_result_unknown", true, json.RawMessage(`{"postSubmitCause":"publisher_unconfirmed"}`)},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := desktopFailureEventPayload(test.payload, test.code, "safe message", test.platform, test.postCheckpoint)
			var payload map[string]string
			if err := json.Unmarshal(got, &payload); err != nil {
				t.Fatal(err)
			}
			if len(payload) != 2 {
				t.Fatalf("untrusted or out-of-scope diagnostics persisted: %#v", payload)
			}
		})
	}
}

func TestDesktopFailureEventPayloadAcceptsContractEnums(t *testing.T) {
	fields := map[string][]string{
		"postSubmitCause":             {"authorization_invalidated", "publisher_unconfirmed", "unexpected_exception", "unavailable"},
		"postSubmitRequestState":      {"none", "sent_no_response", "multiple_requests", "response_non2xx", "response_2xx", "request_aborted", "request_failed", "unavailable"},
		"postSubmitBusinessState":     {"none", "multiple_requests", "http_failure", "read_failed", "unrecognized", "accepted", "rejected", "unavailable"},
		"postSubmitRoute":             {"editor", "content_list", "other", "probe_error", "unavailable"},
		"postSubmitListSurface":       {"not_applicable", "loading", "candidate_cards_visible", "no_candidate_cards", "probe_error", "unavailable"},
		"postSubmitPhase":             {"none", "preview", "confirmation", "unavailable"},
		"postSubmitConfirmationState": {"not_attempted", "not_seen", "unique", "clicked", "ambiguous", "changed_after_checkpoint", "click_unknown", "probe_error", "unavailable"},
		"postSubmitReceiptPostID":     {"none", "present", "missing", "invalid", "unavailable"},
	}
	for _, platformCode := range []string{"toutiao", "jianshu"} {
		for field, values := range fields {
			for _, value := range values {
				raw, err := json.Marshal(map[string]string{field: value})
				if err != nil {
					t.Fatal(err)
				}
				got := desktopFailureEventPayload(raw, "submit_result_unknown", "待人工核验", platformCode, true)
				var payload map[string]string
				if err := json.Unmarshal(got, &payload); err != nil {
					t.Fatal(err)
				}
				if payload[field] != value || len(payload) != 3 {
					t.Fatalf("%s contract enum %s=%q was not preserved: %#v", platformCode, field, value, payload)
				}
			}
		}
	}
}

func TestDesktopFailureEventPayloadRejectsUntrustedPostSubmitValues(t *testing.T) {
	raw := json.RawMessage(`{
		"postSubmitCause":"token=secret",
		"postSubmitRequestState":"https://example.test/private",
		"postSubmitBusinessState":123,
		"postSubmitRoute":{"rawError":"secret"},
		"postSubmitListSurface":"no_candidate_cards EXTRA"
	}`)
	got := desktopFailureEventPayload(raw, "submit_result_unknown", "待人工核验", "toutiao", true)
	var payload map[string]string
	if err := json.Unmarshal(got, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload) != 2 {
		t.Fatalf("untrusted diagnostics were persisted: %#v", payload)
	}
	for _, test := range []struct {
		name, platform, code string
		postCheckpoint       bool
	}{
		{"before checkpoint", "toutiao", "submit_result_unknown", false},
		{"another platform", "baijiahao", "submit_result_unknown", true},
		{"authoritative failure", "toutiao", "content_rejected", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := desktopFailureEventPayload(json.RawMessage(`{"postSubmitCause":"publisher_unconfirmed"}`),
				test.code, "safe message", test.platform, test.postCheckpoint)
			var payload map[string]string
			if err := json.Unmarshal(got, &payload); err != nil {
				t.Fatal(err)
			}
			if len(payload) != 2 {
				t.Fatalf("diagnostics persisted outside Toutiao post-checkpoint unknown: %#v", payload)
			}
		})
	}
}

func TestNormalizeDesktopFailureRejectsClientContent(t *testing.T) {
	code, message := normalizeDesktopFailure("token=SECRET/正文")
	if code != "unknown" || strings.Contains(code, "SECRET") || strings.Contains(message, "SECRET") {
		t.Fatalf("untrusted desktop failure leaked: code=%q message=%q", code, message)
	}
	code, message = normalizeDesktopFailure("rate_limit")
	if code != "rate_limit" || message != "平台触发频率限制" {
		t.Fatalf("known failure was not normalized: code=%q message=%q", code, message)
	}
}

func TestDesktopFailureStageUsesAllowlist(t *testing.T) {
	if got := desktopFailureStage(json.RawMessage(`{"failureStage":"body=SECRET"}`)); got != "" {
		t.Fatalf("untrusted stage was accepted: %q", got)
	}
	if got := desktopFailureStage(json.RawMessage(`{"failureStage":"baseline_capture"}`)); got != "baseline_capture" {
		t.Fatalf("known stage was lost: %q", got)
	}
}

func TestDesktopPostCheckpointPreservesOnlyAuthoritativePlatformFailures(t *testing.T) {
	for _, code := range []string{"content_rejected", "rate_limit", "account_banned"} {
		if !desktopAuthoritativePostCheckpointFailure(code) {
			t.Fatalf("authoritative code %q was lost", code)
		}
	}
	for _, code := range []string{"", "unknown", "platform_down", "timeout", "captcha", "login_required"} {
		if desktopAuthoritativePostCheckpointFailure(code) {
			t.Fatalf("ambiguous code %q must become unknown after checkpoint", code)
		}
	}
}

func TestDesktopPublishAvailabilityDefaultsClosed(t *testing.T) {
	var service Service
	for _, code := range AllCodes() {
		if service.DesktopPublishEnabled(42, code) {
			t.Fatalf("platform %s was enabled without durable acceptance", code)
		}
	}
}

func TestReadLimitedAssetRejectsOversizeAndNonImage(t *testing.T) {
	if _, _, err := readLimitedAsset(strings.NewReader("plain text")); err == nil {
		t.Fatal("non-image asset should be rejected")
	}
	oversize := bytes.Repeat([]byte{0x89}, desktopAssetMaxBytes+1)
	if _, _, err := readLimitedAsset(bytes.NewReader(oversize)); err == nil {
		t.Fatal("oversize asset should be rejected")
	}
}

func TestDesktopReleaseEventTypeOnlyAllowsExplicitCancellation(t *testing.T) {
	if got := desktopReleaseEventType("publish_cancelled"); got != "publish_cancelled" {
		t.Fatalf("explicit cancellation was lost: %q", got)
	}
	for _, value := range []string{"", "publish_released", "publish_complete", "unknown"} {
		if got := desktopReleaseEventType(value); got != "publish_released" {
			t.Fatalf("unexpected release event type for %q: %q", value, got)
		}
	}
}

func TestDesktopDuplicateEventMustMatchLeaseAndType(t *testing.T) {
	existing := DesktopPublishEvent{LeaseID: "lease-1", EventType: "human_activity"}
	input := DesktopEventInput{LeaseID: "lease-1"}
	if !desktopDuplicateEventMatches(existing, input, "human_activity") {
		t.Fatal("identical replay should be idempotent")
	}
	if desktopDuplicateEventMatches(existing, input, "final_submit_checkpoint") {
		t.Fatal("same sequence with a different event type must not authorize a checkpoint")
	}
	input.LeaseID = "lease-2"
	if desktopDuplicateEventMatches(existing, input, "human_activity") {
		t.Fatal("same sequence from another lease must be rejected")
	}
}

func TestDesktopCheckpointPayloadBindsTaskArticle(t *testing.T) {
	challenge := strings.Repeat("ab", 32)
	lease := &DesktopPublishLease{RecordID: 17, AttemptID: "attempt-1", TaskSnapshotDigest: strings.Repeat("cd", 32), CheckpointChallenge: challenge}
	token := desktopCheckpointToken(challenge, lease.TaskSnapshotDigest, lease.RecordID, lease.AttemptID)
	valid := json.RawMessage(`{"articleId":9,"contentFingerprint":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","submittedTitle":"最终标题","taskChallenge":"` + token + `","humanModified":true}`)
	if _, err := validateDesktopCheckpointPayload(9, lease, valid); err != nil {
		t.Fatalf("valid checkpoint rejected: %v", err)
	}
	if _, err := validateDesktopCheckpointPayload(10, lease, valid); err != ErrDesktopUnsafeCheckpoint {
		t.Fatalf("wrong article err=%v, want unsafe checkpoint", err)
	}
	invalid := json.RawMessage(`{"articleId":9,"contentFingerprint":"short"}`)
	if _, err := validateDesktopCheckpointPayload(9, lease, invalid); err != ErrDesktopUnsafeCheckpoint {
		t.Fatalf("invalid fingerprint err=%v, want unsafe checkpoint", err)
	}
	wrongChallenge := json.RawMessage(`{"articleId":9,"contentFingerprint":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","submittedTitle":"最终标题","taskChallenge":"` + strings.Repeat("ef", 32) + `","humanModified":true}`)
	if _, err := validateDesktopCheckpointPayload(9, lease, wrongChallenge); err != ErrDesktopUnsafeCheckpoint {
		t.Fatalf("wrong task challenge err=%v, want unsafe checkpoint", err)
	}
}

func TestDesktopTaskAssetsAddsEachInlineImageOnce(t *testing.T) {
	assets := desktopTaskAssets(
		" https://cdn.example.test/cover.png ",
		"![first](https://cdn.example.test/one.png)\n<img src=\"https://cdn.example.test/two.webp\">",
	)
	if len(assets) != 3 {
		t.Fatalf("expected one cover and two inline assets, got %#v", assets)
	}
	want := []DesktopTaskAsset{
		{ID: "cover", SourceRef: "https://cdn.example.test/cover.png", Kind: "cover"},
		{ID: "inline-0", SourceRef: "https://cdn.example.test/one.png", Kind: "inline"},
		{ID: "inline-1", SourceRef: "https://cdn.example.test/two.webp", Kind: "inline"},
	}
	for index := range want {
		if assets[index] != want[index] {
			t.Fatalf("asset %d mismatch: got %#v want %#v", index, assets[index], want[index])
		}
	}
}

func TestDesktopTaskSnapshotBindsDeclarationCredentialAndConfig(t *testing.T) {
	task := &DesktopPublishTask{
		RecordID: 1, AttemptID: "attempt", PlatformCode: "toutiao",
		Article: DesktopTaskArticle{ID: 2, Title: "title", Content: "body"},
		Account: DesktopTaskAccount{ID: 3, ExtraConfig: map[string]string{"category": "news"},
			SensitiveConfig: map[string]string{"phone": "secret"}},
	}
	base, err := desktopTaskSnapshotDigest(task, 7, 2, "subject-hash")
	if err != nil {
		t.Fatal(err)
	}
	assertChanged := func(name string, got string, err error) {
		t.Helper()
		if err != nil || got == base {
			t.Fatalf("%s did not invalidate desktop snapshot: digest=%q err=%v", name, got, err)
		}
	}
	task.DeclareAIGenerated = true
	got, err := desktopTaskSnapshotDigest(task, 7, 2, "subject-hash")
	assertChanged("AI declaration", got, err)
	task.DeclareAIGenerated = false
	got, err = desktopTaskSnapshotDigest(task, 8, 2, "subject-hash")
	assertChanged("credential version", got, err)
	task.Account.ExtraConfig["category"] = "finance"
	got, err = desktopTaskSnapshotDigest(task, 7, 2, "subject-hash")
	assertChanged("public config", got, err)
}

func TestDesktopCompletionEvidenceTonghuashun(t *testing.T) {
	for _, tc := range []struct {
		name string
		url  string
		id   string
	}{
		{"shtml", "https://t.10jqka.com.cn/pid_123456789.shtml", "123456789"},
		{"share", "https://t.10jqka.com.cn/m/post/articleShare/articleshare.html?pid=123456789", "123456789"},
	} {
		if !desktopDirectArticleURL("tonghuashun", tc.url) {
			t.Fatalf("%s: expected direct article URL", tc.name)
		}
		if got := desktopPostIDFromURL("tonghuashun", tc.url); got != tc.id {
			t.Fatalf("%s: post id=%q, want %q", tc.name, got, tc.id)
		}
	}
	if desktopDirectArticleURL("tonghuashun", "https://t.10jqka.com.cn/newcircle/creation/") {
		t.Fatal("creation page must not be accepted as desktop direct article URL")
	}
}
