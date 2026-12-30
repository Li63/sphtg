package selfmedia

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	pybrowserinfra "github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

func TestApplyRateLimitRecoveryIsDisplayOnlyAndDeterministic(t *testing.T) {
	failedAt := time.Date(2026, 10, 11, 1, 40, 0, 0, time.UTC)
	var ex recordExtra
	step := applyRateLimitRecovery(&ex, "rate_limit", failedAt)
	if ex.RateLimitRecoverAt == nil || !ex.RateLimitRecoverAt.Equal(failedAt.Add(30*time.Minute)) {
		t.Fatalf("unexpected recovery time: %v", ex.RateLimitRecoverAt)
	}
	if step == "" || step != ex.CurrentStep || strings.Contains(step, "自动") || strings.Contains(step, "重试") {
		t.Fatalf("unsafe recovery step: %q", step)
	}
	untouched := recordExtra{}
	if got := applyRateLimitRecovery(&untouched, "platform_down", failedAt); got != "" || untouched.RateLimitRecoverAt != nil {
		t.Fatalf("non-rate-limit failure was mutated: step=%q extra=%+v", got, untouched)
	}
}

func TestFailureDiagnosticsNormalizesUntrustedCode(t *testing.T) {
	phase, fingerprint, safety := deriveFailureDiagnostics(
		"toutiao", "正文 token=SECRET", "token=SECRET/正文", false,
	)
	if strings.Contains(fingerprint, "SECRET") || strings.Contains(fingerprint, "正文") {
		t.Fatalf("untrusted content leaked into fingerprint: %q", fingerprint)
	}
	if phase != "body" || safety != retrySafetyOutcomeUnknown || fingerprint != "toutiao:body:unknown:body_editor" {
		t.Fatalf("unexpected normalized diagnostics: %q %q %q", phase, fingerprint, safety)
	}
}

func TestSafeOnlineFailureMessageNeverUsesRawCause(t *testing.T) {
	secret := "body=CANARY_FIRST CANARY_SECOND token=SECRET"
	for _, code := range []string{"platform_down", "content_rejected", "unknown", secret} {
		message := safeOnlineFailureMessage(code)
		if strings.Contains(message, "CANARY") || strings.Contains(message, "SECRET") || strings.Contains(message, secret) {
			t.Fatalf("unsafe failure message for %q: %q", code, message)
		}
	}
}

func TestContentRejectionRequiresFinalSubmitCheckpoint(t *testing.T) {
	for _, tc := range []struct {
		name        string
		started     bool
		wantCode    string
		wantMessage string
		wantSafety  string
	}{
		{"pre submit", false, "pre_submit_validation_failed", "发布前校验未通过，未取得平台拒稿证据", retrySafetyManualActionRequired},
		{"platform rejected after submit", true, "content_rejected", "平台明确拒绝本次内容", retrySafetyManualActionRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code := failureCodeForSubmitState("content_rejected", tc.started)
			if code != tc.wantCode || safeOnlineFailureMessage(code) != tc.wantMessage {
				t.Fatalf("code=%q message=%q", code, safeOnlineFailureMessage(code))
			}
			_, _, safety := deriveFailureDiagnostics("toutiao", "填写正文", code, tc.started)
			if safety != tc.wantSafety {
				t.Fatalf("retry safety=%q", safety)
			}
		})
	}
}

func TestDeriveFailureDiagnosticsPreSubmitPlatformDown(t *testing.T) {
	phase, fingerprint, safety := deriveFailureDiagnostics("toutiao", "写入正文", "platform_down", false)
	if phase != "body" {
		t.Fatalf("phase = %q, want body", phase)
	}
	if fingerprint != "toutiao:body:platform_down:body_editor" {
		t.Fatalf("fingerprint = %q", fingerprint)
	}
	if safety != retrySafetySafeBeforeSubmit {
		t.Fatalf("retry safety = %q, want %q", safety, retrySafetySafeBeforeSubmit)
	}
}

func TestDesktopTaskPrepareFailureIsConclusivePreSubmit(t *testing.T) {
	phase, fingerprint, safety := deriveFailureDiagnostics(
		"toutiao", "任务准备失败", "task_prepare_failed", false,
	)
	if phase != "navigation" || safety != retrySafetySafeBeforeSubmit {
		t.Fatalf("phase=%q safety=%q", phase, safety)
	}
	if fingerprint != "toutiao:navigation:task_prepare_failed:generic_control" {
		t.Fatalf("fingerprint=%q", fingerprint)
	}
}

func TestDeriveFailureDiagnosticsManualAction(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		{code: "login_required", want: "authentication"},
		{code: "captcha", want: "authentication"},
		{code: "rate_limit", want: "rate_limit"},
		{code: "content_rejected", want: "validation"},
	}
	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			phase, _, safety := deriveFailureDiagnostics("csdn", "原始错误可能包含敏感内容", tt.code, false)
			if phase != tt.want {
				t.Fatalf("phase = %q, want %q", phase, tt.want)
			}
			if safety != retrySafetyManualActionRequired {
				t.Fatalf("retry safety = %q, want %q", safety, retrySafetyManualActionRequired)
			}
		})
	}
}

func TestDeriveFailureDiagnosticsCheckpointForcesUnknown(t *testing.T) {
	phase, fingerprint, safety := deriveFailureDiagnostics("qiehao", "写入正文", "platform_down", true)
	if phase != "result_verification" {
		t.Fatalf("phase = %q, want result_verification", phase)
	}
	if fingerprint != "qiehao:result_verification:submit_result_unknown:body_editor" {
		t.Fatalf("fingerprint = %q", fingerprint)
	}
	if safety != retrySafetyOutcomeUnknown {
		t.Fatalf("retry safety = %q, want %q", safety, retrySafetyOutcomeUnknown)
	}
}

func TestDeriveFailureDiagnosticsCheckpointPreservesAuthoritativeRejection(t *testing.T) {
	for _, code := range []string{"content_rejected", "rate_limit", "account_banned"} {
		t.Run(code, func(t *testing.T) {
			phase, fingerprint, safety := deriveFailureDiagnostics("douyin", "最终提交", code, true)
			if phase != "result_verification" {
				t.Fatalf("phase = %q, want result_verification", phase)
			}
			if fingerprint != "douyin:result_verification:"+code+":submit_control" {
				t.Fatalf("fingerprint = %q", fingerprint)
			}
			if safety != retrySafetyManualActionRequired {
				t.Fatalf("retry safety = %q, want %q", safety, retrySafetyManualActionRequired)
			}
		})
	}
}

func TestFailureDiagnosticsJSONDoesNotContainRawErrorOrContent(t *testing.T) {
	phase, fingerprint, safety := deriveFailureDiagnostics("toutiao", "写入正文", "platform_down", false)
	extra := recordExtra{
		FailurePhase:       phase,
		FailureFingerprint: fingerprint,
		RetrySafety:        safety,
		FormatValidation: &formatValidation{
			Strategy:          "html_paste",
			Capability:        "rich",
			ExpectedStructure: map[string]int{"headings": 2, "list_items": 3},
			ActualStructure:   map[string]int{"headings": 0, "list_items": 0},
			TextCoverage:      0.5,
			FormatPreserved:   false,
			DraftReloaded:     false,
			Reason:            "format_repair_exhausted",
		},
	}
	b, err := json.Marshal(extra)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, forbidden := range []string{"secret-cookie", "article body", "raw error"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("diagnostic JSON leaked %q: %s", forbidden, got)
		}
	}
	for _, required := range []string{"failure_phase", "failure_fingerprint", "retry_safety", "format_validation", "format_preserved"} {
		if !strings.Contains(got, required) {
			t.Fatalf("diagnostic JSON missing %q: %s", required, got)
		}
	}
}

func TestFormatRepairExhaustedDiagnosticsFromExecutorMarker(t *testing.T) {
	marker := pybrowserinfra.EncodeFormatValidationMarker(&pybrowserinfra.FormatValidationDTO{
		Strategy: "clipboard_html", Capability: "rich",
		ExpectedStructure: map[string]int{"heading": 2, "list_item": 3},
		ActualStructure:   map[string]int{"heading": 0, "list_item": 1},
		TextCoverage:      0.73, FormatPreserved: false, DraftReloaded: false,
		Reason: "format_repair_exhausted", FailureStage: "write.image.editor_commit.platform_down",
	})
	err := fmt.Errorf("%w: 正文格式修复失败%s", platform.ErrUnknown, marker)
	if got := classifyErr(err); got != "format_repair_exhausted" {
		t.Fatalf("classifyErr=%q", got)
	}
	clean, validation := formatValidationOf(err)
	if validation == nil || validation.Strategy != "clipboard_html" || validation.TextCoverage != 0.73 || validation.FailureStage != "write.image.editor_commit.platform_down" {
		t.Fatalf("validation=%+v", validation)
	}
	if strings.Contains(clean, "FORMAT_VALIDATION") {
		t.Fatalf("internal marker leaked into persisted message: %q", clean)
	}
	phase, fingerprint, safety := deriveFailureDiagnostics("toutiao", "写入正文", classifyErr(err), false)
	if phase != "body_write" || safety != retrySafetySafeBeforeSubmit || fingerprint != "toutiao:body_write:format_repair_exhausted:body_editor" {
		t.Fatalf("diagnostics=%q %q %q", phase, fingerprint, safety)
	}
}

func TestExecutorFormatFailureTypedEvidenceSurvivesWrappers(t *testing.T) {
	proof := &pybrowserinfra.FormatValidationDTO{
		Strategy: "html_only_paste", Capability: "rich",
		FailureStage:      "readback.toutiao.empty",
		ExpectedStructure: map[string]int{"text_length": 4890, "heading": 10},
		ActualStructure:   map[string]int{"text_length": 0, "heading": 0},
		TextCoverage:      0, Reason: "format_repair_exhausted",
	}
	err := publishExecutorError(&pybrowserinfra.APIError{
		Code:    pybrowserinfra.CodeFormatRepairExhausted,
		Message: "正文完整回读未通过", Status: 200,
		FormatValidation: proof,
	})
	wrapped := fmt.Errorf("worker: %w", err)
	if classifyErr(wrapped) != "format_repair_exhausted" {
		t.Fatalf("classification lost: %v", wrapped)
	}
	_, observed := formatValidationOf(wrapped)
	if observed == nil || observed.FailureStage != proof.FailureStage ||
		observed.ExpectedStructure["text_length"] != 4890 ||
		observed.ActualStructure["text_length"] != 0 {
		t.Fatalf("typed evidence lost: %+v", observed)
	}
	proof.FailureStage = "readback.toutiao.private_article"
	_, observed = formatValidationOf(wrapped)
	if observed != nil {
		t.Fatalf("unreviewed stage persisted: %+v", observed)
	}
}

func TestFormatFailureKeepsOnlyFixedPlatformSubstages(t *testing.T) {
	for _, stage := range []string{
		"write.zhihu.paste_dispatch.other",
		"write.zhihu.image_cdn_identity.platform_down",
		"write.image.cdn_identity_protocol_relative.platform_down",
		"write.image.cdn_identity_blob_source.timeout",
		"clear.zhihu.blank_probe",
		"clear.zhihu.draft_clear",
		"readback.zhihu.empty",
		"readback.zhihu.marker_unavailable",
		"readback.zhihu.read_error",
		"readback.zhihu.text_mismatch",
		"readback.zhihu.quote_mismatch",
		"readback.zhihu.paragraph_mismatch",
		"readback.zhihu.structure_mismatch",
		"readback.toutiao.editor_missing",
		"readback.toutiao.unreadable",
		"readback.toutiao.empty",
		"readback.toutiao.text_mismatch",
		"readback.toutiao.structure_mismatch",
		"readback.toutiao.heading_mismatch",
		"readback.toutiao.heading_count_mismatch",
		"readback.toutiao.heading_level_mismatch",
		"readback.toutiao.heading_text_scope_mismatch",
		"readback.toutiao.paragraph_mismatch",
		"readback.toutiao.bold_mismatch",
		"readback.toutiao.list_mismatch",
		"readback.toutiao.table_mismatch",
		"readback.toutiao.table_count_mismatch",
		"readback.toutiao.table_shape_mismatch",
		"readback.toutiao.table_cell_text_mismatch",
		"readback.toutiao.table_cell_kind_mismatch",
		"readback.toutiao.image_mismatch",
		"readback.toutiao.link_mismatch",
		"readback.toutiao.blockquote_mismatch",
		"readback.toutiao.code_mismatch",
		"readback.toutiao.italic_mismatch",
	} {
		marker := pybrowserinfra.EncodeFormatValidationMarker(&pybrowserinfra.FormatValidationDTO{
			Strategy: "clipboard_html", Capability: "rich", Reason: "format_repair_exhausted",
			FailureStage: stage,
		})
		_, validation := formatValidationOf(fmt.Errorf("%w%s", platform.ErrUnknown, marker))
		if validation == nil || validation.FailureStage != stage {
			t.Fatalf("fixed stage %q lost: %+v", stage, validation)
		}
	}
}

func TestZhihuReadbackFailureEvidenceRoundTrip(t *testing.T) {
	for _, state := range []string{"empty", "marker_unavailable", "read_error", "text_mismatch", "structure_mismatch"} {
		stage := "readback.zhihu." + state
		marker := pybrowserinfra.EncodeFormatValidationMarker(&pybrowserinfra.FormatValidationDTO{
			Strategy: "clipboard_html", Capability: "rich", Reason: "body_readback_failed",
			FailureStage: stage, ActualStructure: map[string]int{"text_length": 0},
		})
		clean, validation := formatValidationOf(fmt.Errorf("%w: failed%s", platform.ErrUnknown, marker))
		if validation == nil || validation.Reason != "body_readback_failed" || validation.FailureStage != stage {
			t.Fatalf("readback stage %q lost: %+v", stage, validation)
		}
		if strings.Contains(clean, "FORMAT_VALIDATION") {
			t.Fatalf("internal marker leaked: %q", clean)
		}
	}
	for _, stage := range []string{"write.zhihu.paste_dispatch.other", "readback.zhihu.private_text"} {
		marker := pybrowserinfra.EncodeFormatValidationMarker(&pybrowserinfra.FormatValidationDTO{
			Strategy: "clipboard_html", Capability: "rich", Reason: "body_readback_failed", FailureStage: stage,
		})
		_, validation := formatValidationOf(fmt.Errorf("%w%s", platform.ErrUnknown, marker))
		if validation != nil {
			t.Fatalf("non-readback stage %q accepted: %+v", stage, validation)
		}
	}
}

func TestFormatRepairMarkerRejectsContentBearingEvidence(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*pybrowserinfra.FormatValidationDTO)
	}{
		{"unknown structure key", func(v *pybrowserinfra.FormatValidationDTO) { v.ActualStructure["raw_body"] = 1 }},
		{"unknown strategy", func(v *pybrowserinfra.FormatValidationDTO) { v.Strategy = "正文全文" }},
		{"unknown capability", func(v *pybrowserinfra.FormatValidationDTO) { v.Capability = "html_with_content" }},
		{"unknown reason", func(v *pybrowserinfra.FormatValidationDTO) { v.Reason = "正文全文" }},
		{"content bearing stage", func(v *pybrowserinfra.FormatValidationDTO) { v.FailureStage = "write.image.private_article.other" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			validation := &pybrowserinfra.FormatValidationDTO{
				Strategy: "clipboard_html", Capability: "rich",
				ExpectedStructure: map[string]int{"text_length": 20},
				ActualStructure:   map[string]int{"text_length": 10},
				TextCoverage:      .5, Reason: "format_repair_exhausted",
			}
			tc.mutate(validation)
			marker := pybrowserinfra.EncodeFormatValidationMarker(validation)
			err := fmt.Errorf("%w: repair failed%s", platform.ErrUnknown, marker)
			clean, proof := formatValidationOf(err)
			if proof != nil {
				t.Fatalf("unsafe marker produced proof: %+v", proof)
			}
			if strings.Contains(clean, "FORMAT_VALIDATION") || strings.Contains(clean, marker) {
				t.Fatalf("rejected marker leaked into clean message: %q", clean)
			}
		})
	}
}

func TestRequireFinalSubmitCheckpointFailsClosed(t *testing.T) {
	var latch finalSubmitLatch
	if err := requireFinalSubmitCheckpoint(&latch); !errors.Is(err, platform.ErrUnknown) {
		t.Fatalf("missing checkpoint error = %v, want ErrUnknown", err)
	}
	if latch.checkpointed() {
		t.Fatal("read-only checkpoint test must not mark the latch")
	}

	persisted := false
	if err := latch.checkpoint(func() error {
		persisted = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !persisted || !latch.checkpointed() {
		t.Fatal("successful persistence must mark the latch checkpointed")
	}
	if err := requireFinalSubmitCheckpoint(&latch); err != nil {
		t.Fatalf("persisted checkpoint rejected: %v", err)
	}
}

func TestFinalSubmitLatchFailedPersistenceIsNotCheckpointed(t *testing.T) {
	var latch finalSubmitLatch
	want := errors.New("database unavailable")
	if err := latch.checkpoint(func() error { return want }); !errors.Is(err, want) {
		t.Fatalf("checkpoint error = %v, want %v", err, want)
	}
	if latch.checkpointed() {
		t.Fatal("failed persistence must not mark the latch checkpointed")
	}
}

func TestFinalSubmitLatchConcurrentCheckpoint(t *testing.T) {
	var latch finalSubmitLatch
	var persisted atomic.Int32
	var successful atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := latch.checkpoint(func() error {
				persisted.Add(1)
				return nil
			}); err == nil {
				successful.Add(1)
			} else if !errors.Is(err, platform.ErrUnknown) {
				t.Errorf("duplicate checkpoint error = %v, want ErrUnknown", err)
			}
		}()
	}
	wg.Wait()
	if persisted.Load() != 1 || successful.Load() != 1 || !latch.checkpointed() {
		t.Fatalf("persisted=%d successful=%d checkpointed=%v", persisted.Load(), successful.Load(), latch.checkpointed())
	}
}

func TestFinalSubmitLatchRecordsOnlyKnownPreSubmitRefusals(t *testing.T) {
	for _, tc := range []struct {
		name      string
		err       error
		wantCode  string
		wantPhase string
		wantTrack bool
	}{
		{"competing submit", errCompetingSubmit, "duplicate", "pre_submit", true},
		{"circuit open", errFinalSubmitCircuitOpen, "platform_circuit_open", "pre_submit", true},
		{"auth expired", errFinalSubmitAuthorizationExpired, "content_rejected", "validation", true},
		{"db error", errors.New("database unavailable"), "unknown", "navigation", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var latch finalSubmitLatch
			if err := latch.checkpoint(func() error { return tc.err }); !errors.Is(err, tc.err) {
				t.Fatalf("checkpoint error = %v, want %v", err, tc.err)
			}
			gotRefusal := latch.checkpointRefusal()
			if tc.wantTrack && !errors.Is(gotRefusal, tc.err) {
				t.Fatalf("checkpointRefusal = %v, want %v", gotRefusal, tc.err)
			}
			if !tc.wantTrack && gotRefusal != nil {
				t.Fatalf("unexpected refusal for non-refusal error: %v", gotRefusal)
			}
			code := classifyErr(tc.err)
			if code != tc.wantCode {
				t.Fatalf("classifyErr = %q, want %q", code, tc.wantCode)
			}
			if tc.wantCode == "duplicate" {
				msg := safeOnlineFailureMessage(code)
				if !strings.Contains(msg, "去重") {
					t.Fatalf("unexpected duplicate message: %q", msg)
				}
				phase, _, safety := deriveFailureDiagnostics("douyin_article", "传文章头图", code, false)
				if phase != tc.wantPhase || safety != retrySafetyManualActionRequired {
					t.Fatalf("phase=%q safety=%q", phase, safety)
				}
			}
		})
	}
}

func TestResolvePublishFailurePriority(t *testing.T) {
	t.Run("restores known pre-submit refusals when executor returns unknown", func(t *testing.T) {
		for _, refusal := range []error{
			errCompetingSubmit,
			errFinalSubmitCircuitOpen,
			errFinalSubmitAuthorizationExpired,
		} {
			var latch finalSubmitLatch
			_ = latch.checkpoint(func() error { return refusal })
			got := resolvePublishFailure(&latch, fmt.Errorf("%w: http 500", platform.ErrUnknown))
			if !errors.Is(got, refusal) {
				t.Fatalf("got %v, want %v", got, refusal)
			}
		}
	})

	t.Run("does not override non-unknown executor errors", func(t *testing.T) {
		var latch finalSubmitLatch
		_ = latch.checkpoint(func() error { return errCompetingSubmit })
		downErr := fmt.Errorf("%w: editor missing", platform.ErrPlatformDown)
		got := resolvePublishFailure(&latch, downErr)
		if !errors.Is(got, platform.ErrPlatformDown) {
			t.Fatalf("got %v, want PlatformDown preserved", got)
		}
	})

	t.Run("never restores refusal after checkpoint is persisted", func(t *testing.T) {
		var latch finalSubmitLatch
		_ = latch.checkpoint(func() error { return errCompetingSubmit })
		if err := latch.checkpoint(func() error { return nil }); err != nil {
			t.Fatalf("second checkpoint persist failed: %v", err)
		}
		unknownErr := fmt.Errorf("%w: post-submit lost", platform.ErrUnknown)
		got := resolvePublishFailure(&latch, unknownErr)
		if !errors.Is(got, platform.ErrUnknown) || errors.Is(got, errCompetingSubmit) {
			t.Fatalf("got %v, want ErrUnknown preserved after checkpoint", got)
		}
	})
}
