package selfmedia

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

func TestBaijiaFailureDiagnosticKeepsClipboardAttemptWithoutRelaxingSuccess(t *testing.T) {
	stages := []string{
		"baijia_body_source_empty",
		"baijia_body_render_unconfirmed",
		"baijia_body_image_rewrite_unconfirmed",
		"baijia_body_clipboard_dispatch_unconfirmed",
		"baijia_body_clipboard_focus_unconfirmed",
		"baijia_body_clipboard_permission_unconfirmed",
		"baijia_body_clipboard_write_unconfirmed",
		"baijia_body_clipboard_key_unconfirmed",
		"baijia_body_clipboard_event_unconfirmed",
		"baijia_body_ueditor_dispatch_unconfirmed",
		"baijia_body_model_unavailable",
		"baijia_body_model_wait_timeout",
		"baijia_model_frame_ambiguous",
		"baijia_model_body_ambiguous",
		"baijia_model_probe_unavailable",
		"baijia_model_ue_missing",
		"baijia_model_v2_absent_all_stages",
		"baijia_model_v2_absent_after_title",
		"baijia_model_v2_absent_after_refresh",
		"baijia_model_v2_absent_after_cover",
		"baijia_model_v2_absent_before_body",
		"baijia_model_lifecycle_unconfirmed",
		"baijia_model_child_v2_only",
		"baijia_model_parent_v2_late",
		"baijia_model_child_probe_unavailable",
		"baijia_model_api_missing",
		"baijia_model_legacy_only",
		"baijia_model_v2_unbound",
		"baijia_body_clipboard_unapproved",
	}
	for _, stage := range stages {
		got := validatedFailurePreSubmitDiagnostic("baijiahao", &platform.PublishPreSubmitDiagnostic{
			Stage: "body_editor", FailureSubstage: stage,
		})
		if got == nil || got.FailureSubstage != stage {
			t.Fatalf("fixed failure substage lost: %q %+v", stage, got)
		}
	}
	dto := &pybrowser.PreSubmitDiagnosticDTO{
		Stage: "body_editor", FailureSubstage: "baijia_body_clipboard_dispatch_unconfirmed",
		Attempts: []pybrowser.BodyAttemptDiagnosticDTO{{
			Strategy: "clipboard_html", TerminalStage: "write", ErrorType: "OtherError",
			ExpectedStructure: map[string]int{"text_length": 12},
			ActualStructure:   map[string]int{"text_length": 0},
		}},
	}
	err := publishExecutorError(&pybrowser.APIError{
		Code: "platform_down", Status: 200, PreSubmitDiagnostic: dto,
	})
	source := preSubmitDiagnosticOf(fmt.Errorf("worker: %w", err))
	got := validatedFailurePreSubmitDiagnostic("baijiahao", source)
	if got == nil || len(got.Attempts) != 1 || got.Attempts[0].Strategy != "clipboard_html" {
		t.Fatalf("bounded clipboard failure evidence lost: %+v", got)
	}
	if validatedPreSubmitDiagnostic("baijiahao", source) != nil {
		t.Fatal("failure-only clipboard strategy accepted by success diagnostic gate")
	}
	if _, ok := platformFormatContracts["baijiahao"].strategies["clipboard_html"]; ok {
		t.Fatal("success body-format contract was broadened")
	}
	source.Attempts[0].Strategy = "raw browser content"
	if validatedFailurePreSubmitDiagnostic("baijiahao", source) != nil {
		t.Fatal("unbounded failure strategy accepted")
	}
	source.Attempts[0].Strategy = "clipboard_html"
	source.FailureSubstage = "https://private.example/article"
	if validatedFailurePreSubmitDiagnostic("baijiahao", source) != nil {
		t.Fatal("unbounded failure substage accepted")
	}
}

func TestBaijiaTrustedPasteRequiresReloadAndExactStructure(t *testing.T) {
	valid := &platform.PublishFormatValidation{
		Strategy: "trusted_html_paste", Capability: "rich",
		ExpectedStructure: map[string]int{"text_length": 120, "paragraph": 3, "image": 2},
		ActualStructure:   map[string]int{"text_length": 120, "paragraph": 3, "image": 2},
		TextCoverage:      1, FormatPreserved: true, DraftReloaded: true, Reason: "trusted_editor_reload_verified",
	}
	if _, err := validatedFormatEvidence("baijiahao", valid); err != nil {
		t.Fatalf("trusted paste with reload proof rejected: %v", err)
	}
	valid.Reason = "editor_text_verified"
	if _, err := validatedFormatEvidence("baijiahao", valid); err == nil {
		t.Fatal("native paste without reload reason accepted")
	}
	valid.Reason = "trusted_editor_reload_verified"
	valid.DraftReloaded = false
	if _, err := validatedFormatEvidence("baijiahao", valid); err == nil {
		t.Fatal("native paste without reload proof accepted")
	}
	valid.DraftReloaded = true
	valid.ActualStructure["image"] = 1
	if _, err := validatedFormatEvidence("baijiahao", valid); err == nil {
		t.Fatal("native paste with wrong image count accepted")
	}
}

func TestBaijiaOfficialModelVerifiedSuccessRequiresExactStructure(t *testing.T) {
	valid := &platform.PublishFormatValidation{
		Strategy: "ueditor_official", Capability: "rich",
		ExpectedStructure: map[string]int{"text_length": 120, "paragraph": 3, "image": 1},
		ActualStructure:   map[string]int{"text_length": 120, "paragraph": 3, "image": 1},
		TextCoverage:      1, FormatPreserved: true, Reason: "editor_text_verified",
	}
	proof, err := validatedFormatEvidence("baijiahao", valid)
	if err != nil || proof == nil || !proof.FormatPreserved || proof.TextCoverage != 1 {
		t.Fatalf("exact official model proof rejected: %+v %v", proof, err)
	}
	valid.ActualStructure["paragraph"] = 4
	if proof.ActualStructure["paragraph"] != 3 {
		t.Fatal("accepted proof aliases mutable publisher result")
	}
	valid.ActualStructure["paragraph"] = 3
	bad := []struct {
		name string
		edit func(*platform.PublishFormatValidation)
	}{
		{"clipboard DOM only", func(v *platform.PublishFormatValidation) { v.Strategy = "clipboard_html" }},
		{"other platform", func(v *platform.PublishFormatValidation) { v.Capability = "plain" }},
		{"coverage short", func(v *platform.PublishFormatValidation) { v.TextCoverage = .99 }},
		{"format lost", func(v *platform.PublishFormatValidation) { v.FormatPreserved = false }},
		{"draft reloaded", func(v *platform.PublishFormatValidation) { v.DraftReloaded = true }},
		{"wrong reason", func(v *platform.PublishFormatValidation) { v.Reason = "write_dispatched" }},
		{"missing count key", func(v *platform.PublishFormatValidation) {
			v.ActualStructure = map[string]int{"text_length": 120, "paragraph": 3}
		}},
		{"mismatched count", func(v *platform.PublishFormatValidation) { v.ActualStructure["image"] = 0 }},
		{"empty body", func(v *platform.PublishFormatValidation) { v.ExpectedStructure["text_length"] = 0 }},
		{"unreviewed count", func(v *platform.PublishFormatValidation) { v.ActualStructure["raw_body"] = 1 }},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			copyValue := *valid
			copyValue.ExpectedStructure = map[string]int{"text_length": 120, "paragraph": 3, "image": 1}
			copyValue.ActualStructure = map[string]int{"text_length": 120, "paragraph": 3, "image": 1}
			tc.edit(&copyValue)
			if _, err := validatedFormatEvidence("baijiahao", &copyValue); err == nil {
				t.Fatal("unverified official model proof accepted")
			}
		})
	}
	if _, err := validatedFormatEvidence("toutiao", valid); err == nil {
		t.Fatal("Baijia-only verified proof accepted on another platform")
	}
}

func TestZhihuPlainVerifiedEditorEvidenceRequiresExactTextOnly(t *testing.T) {
	valid := &platform.PublishFormatValidation{
		Strategy: "insert_text", Capability: "plain",
		ExpectedStructure: map[string]int{"text_length": 4730},
		ActualStructure:   map[string]int{"text_length": 4730},
		TextCoverage:      1, FormatPreserved: false, DraftReloaded: false, Reason: "editor_text_verified",
	}
	proof, err := validatedFormatEvidence("zhihu", valid)
	if err != nil || proof == nil || proof.FormatPreserved || proof.TextCoverage != 1 || proof.Reason != "editor_text_verified" {
		t.Fatalf("valid Zhihu plain verified readback rejected: %+v %v", proof, err)
	}
	bad := []struct {
		name string
		edit func(*platform.PublishFormatValidation)
	}{
		{"wrong strategy", func(v *platform.PublishFormatValidation) { v.Strategy = "insert_html" }},
		{"wrong capability", func(v *platform.PublishFormatValidation) { v.Capability = "rich" }},
		{"format preserved", func(v *platform.PublishFormatValidation) { v.FormatPreserved = true }},
		{"draft reloaded", func(v *platform.PublishFormatValidation) { v.DraftReloaded = true }},
		{"coverage short", func(v *platform.PublishFormatValidation) { v.TextCoverage = 0.99 }},
		{"text mismatch", func(v *platform.PublishFormatValidation) { v.ActualStructure["text_length"] = 4729 }},
		{"image present", func(v *platform.PublishFormatValidation) { v.ActualStructure["image"] = 1 }},
		{"empty body", func(v *platform.PublishFormatValidation) { v.ExpectedStructure["text_length"] = 0 }},
		{"wrong reason", func(v *platform.PublishFormatValidation) { v.Reason = "write_dispatched" }},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			copyValue := *valid
			copyValue.ExpectedStructure = map[string]int{"text_length": 4730}
			copyValue.ActualStructure = map[string]int{"text_length": 4730}
			tc.edit(&copyValue)
			if _, err := validatedFormatEvidence("zhihu", &copyValue); err == nil {
				t.Fatal("invalid Zhihu plain verified proof accepted")
			}
		})
	}
	if _, err := validatedFormatEvidence("toutiao", valid); err == nil {
		t.Fatal("Zhihu-only plain verified proof accepted on another platform")
	}
}

func TestSohuVerifiedEditorEvidenceRequiresCompleteTextAndImages(t *testing.T) {
	valid := &platform.PublishFormatValidation{
		Strategy: "html_only_paste", Capability: "rich_degraded",
		ExpectedStructure: map[string]int{"text_length": 120, "paragraph": 3, "image": 1},
		ActualStructure:   map[string]int{"text_length": 120, "paragraph": 1, "image": 1},
		TextCoverage:      1, FormatPreserved: false, DraftReloaded: false, Reason: "editor_text_verified",
	}
	proof, err := validatedFormatEvidence("sohu", valid)
	if err != nil || proof == nil || proof.FormatPreserved || proof.TextCoverage != 1 || proof.Reason != "editor_text_verified" {
		t.Fatalf("valid Sohu verified readback rejected: %+v %v", proof, err)
	}
	bad := []struct {
		name string
		edit func(*platform.PublishFormatValidation)
	}{
		{"wrong capability", func(v *platform.PublishFormatValidation) { v.Capability = "rich" }},
		{"wrong reason", func(v *platform.PublishFormatValidation) { v.Reason = "write_dispatched" }},
		{"fabricated format preserved", func(v *platform.PublishFormatValidation) { v.FormatPreserved = true }},
		{"draft reloaded", func(v *platform.PublishFormatValidation) { v.DraftReloaded = true }},
		{"coverage short", func(v *platform.PublishFormatValidation) { v.TextCoverage = 0.99 }},
		{"empty expected text", func(v *platform.PublishFormatValidation) { v.ExpectedStructure["text_length"] = 0 }},
		{"text length mismatch", func(v *platform.PublishFormatValidation) { v.ActualStructure["text_length"] = 119 }},
		{"image count mismatch", func(v *platform.PublishFormatValidation) { v.ActualStructure["image"] = 0 }},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			copyValue := *valid
			copyValue.ExpectedStructure = map[string]int{"text_length": 120, "paragraph": 3, "image": 1}
			copyValue.ActualStructure = map[string]int{"text_length": 120, "paragraph": 1, "image": 1}
			tc.edit(&copyValue)
			if _, err := validatedFormatEvidence("sohu", &copyValue); err == nil {
				t.Fatal("invalid Sohu editor readback accepted")
			}
		})
	}
	if _, err := validatedFormatEvidence("toutiao", valid); err == nil {
		t.Fatal("Sohu-only verified proof accepted on toutiao")
	}
	if _, err := validatedFormatEvidence("baijiahao", valid); err == nil {
		t.Fatal("Sohu-only verified proof accepted on baijiahao")
	}
}

func TestPreSubmitDiagnosticRejectsUntrustedLabelsAndCounts(t *testing.T) {
	trueValue, falseValue := true, false
	source := &platform.PublishPreSubmitDiagnostic{
		Stage: "draft_reload", NavigatedAfterSave: &trueValue,
		EditorReacquired: &falseValue,
		Attempts: []platform.PublishBodyAttemptDiagnostic{{
			Strategy: "html_only_paste", TerminalStage: "draft_reload",
			ErrorType: "TimeoutError", ExpectedStructure: map[string]int{"heading": 2},
			ActualStructure: map[string]int{"heading": 0}, SaveReceipt: &trueValue,
			DraftReloaded: &falseValue,
		}},
	}
	got := validatedPreSubmitDiagnostic("baijiahao", source)
	if got == nil || len(got.Attempts) != 1 || got.Attempts[0].ExpectedStructure["heading"] != 2 || got.Attempts[0].SaveReceipt != &trueValue {
		t.Fatalf("valid diagnostic lost: %+v", got)
	}
	source.Attempts[0].ExpectedStructure["heading"] = 99
	if got.Attempts[0].ExpectedStructure["heading"] != 2 {
		t.Fatal("diagnostic structure aliases mutable input")
	}
	for _, mutate := range []func(*platform.PublishPreSubmitDiagnostic){
		func(v *platform.PublishPreSubmitDiagnostic) { v.Attempts[0].Strategy = "article body" },
		func(v *platform.PublishPreSubmitDiagnostic) { v.Attempts[0].ErrorType = "https://private.example" },
		func(v *platform.PublishPreSubmitDiagnostic) { v.Attempts[0].ErrorType = "CustomError" },
		func(v *platform.PublishPreSubmitDiagnostic) {
			v.Attempts[0].ActualStructure = map[string]int{"raw_body": 1}
		},
		func(v *platform.PublishPreSubmitDiagnostic) { v.Stage = "https://private.example" },
	} {
		copyValue := *source
		copyValue.Attempts = append([]platform.PublishBodyAttemptDiagnostic(nil), source.Attempts...)
		mutate(&copyValue)
		if validatedPreSubmitDiagnostic("baijiahao", &copyValue) != nil {
			t.Fatal("untrusted diagnostic was accepted")
		}
	}
}

func TestBilibiliBodyEvidenceRequiresStableReadback(t *testing.T) {
	for _, stage := range []string{"bilibili_editor_target_mismatch", "bilibili_paste_unaccepted", "bilibili_body_readback"} {
		got := validatedFailurePreSubmitDiagnostic("bilibili", &platform.PublishPreSubmitDiagnostic{
			Stage: "body_write", FailureSubstage: stage,
		})
		if got == nil || got.FailureSubstage != stage {
			t.Fatalf("lost Bilibili failure substage %q", stage)
		}
	}
	valid := platform.PublishFormatValidation{
		Strategy: "clipboard_html", Capability: "rich", Reason: "write_dispatched",
		ExpectedStructure: map[string]int{"text_length": 10, "heading": 1, "list_item": 1, "bold": 1, "image": 1},
		ActualStructure:   map[string]int{"text_length": 8, "heading": 1, "list_item": 1, "bold": 1, "image": 1},
		TextCoverage:      0.8, FormatPreserved: true,
	}
	if _, err := validatedDryRunFormatEvidence("bilibili", &valid); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"text_length", "heading", "list_item", "bold", "image"} {
		bad := valid
		bad.ActualStructure = cloneStructureCounts(valid.ActualStructure)
		delete(bad.ActualStructure, key)
		if _, err := validatedFormatEvidence("bilibili", &bad); err == nil {
			t.Fatalf("accepted missing %s", key)
		}
	}
	valid.ActualStructure["text_length"] = 7
	valid.TextCoverage = 0.7
	if _, err := validatedFormatEvidence("bilibili", &valid); err == nil {
		t.Fatal("accepted partial Bilibili body")
	}
}

func TestPostSubmitDiagnosticAcceptsOnlyToutiaoAndBilibiliFixedLabels(t *testing.T) {
	source := &platform.PublishPostSubmitDiagnostic{
		RequestState: "response_2xx", BusinessState: "accepted",
		Route: "content_list", ListSurface: "candidate_cards_visible",
		SubmitPhase: "confirmation", ConfirmationState: "clicked",
		ReceiptPostID: "present",
	}
	for _, code := range []string{"toutiao", "bilibili"} {
		if got := validatedPostSubmitDiagnostic(code, source); got == nil || got.BusinessState != "accepted" {
			t.Fatalf("%s valid bounded diagnostic rejected: %+v", code, got)
		}
	}
	if validatedPostSubmitDiagnostic("zhihu", source) != nil {
		t.Fatal("shared diagnostic accepted for another platform")
	}
	for _, change := range []func(*platform.PublishPostSubmitDiagnostic){
		func(v *platform.PublishPostSubmitDiagnostic) { v.RequestState = "" },
		func(v *platform.PublishPostSubmitDiagnostic) { v.BusinessState = "https://private.example/article" },
		func(v *platform.PublishPostSubmitDiagnostic) { v.Route = "raw editor content" },
		func(v *platform.PublishPostSubmitDiagnostic) { v.ListSurface = "999" },
		func(v *platform.PublishPostSubmitDiagnostic) { v.SubmitPhase = "final" },
		func(v *platform.PublishPostSubmitDiagnostic) { v.ConfirmationState = "raw button text" },
		func(v *platform.PublishPostSubmitDiagnostic) { v.ReceiptPostID = "123456" },
		func(v *platform.PublishPostSubmitDiagnostic) { v.SohuResult = "review_pending" },
		func(v *platform.PublishPostSubmitDiagnostic) { v.BaijiaRoute = "editor" },
	} {
		copyValue := *source
		change(&copyValue)
		if validatedPostSubmitDiagnostic("toutiao", &copyValue) != nil || validatedPostSubmitDiagnostic("bilibili", &copyValue) != nil {
			t.Fatal("untrusted post-submit label accepted")
		}
	}
	mapped := toPostSubmitDiagnostic(&pybrowser.PostSubmitDiagnosticDTO{
		RequestState: "response_2xx", BusinessState: "accepted",
		Route: "content_list", ListSurface: "candidate_cards_visible",
		SubmitPhase: "confirmation", ConfirmationState: "clicked",
		ReceiptPostID: "present",
	})
	if validatedPostSubmitDiagnostic("toutiao", mapped) == nil {
		t.Fatal("wire mapping dropped bounded diagnostic")
	}
}

func TestSohuPostSubmitDiagnosticAcceptsOnlyFixedResult(t *testing.T) {
	for _, result := range []string{"review_pending", "published", "mismatch", "unavailable"} {
		source := &platform.PublishPostSubmitDiagnostic{SohuResult: result}
		got := validatedPostSubmitDiagnostic("sohu", source)
		if got == nil || got.SohuResult != result {
			t.Fatalf("valid Sohu result rejected: %q", result)
		}
		if validatedPostSubmitDiagnostic("toutiao", source) != nil {
			t.Fatal("Sohu result crossed platform boundary")
		}
	}
	for _, source := range []*platform.PublishPostSubmitDiagnostic{
		{SohuResult: "raw page content"},
		{SohuResult: "review_pending", Route: "editor"},
		{},
	} {
		if validatedPostSubmitDiagnostic("sohu", source) != nil {
			t.Fatal("untrusted Sohu result accepted")
		}
	}
	mapped := toPostSubmitDiagnostic(&pybrowser.PostSubmitDiagnosticDTO{SohuResult: "review_pending"})
	if got := validatedPostSubmitDiagnostic("sohu", mapped); got == nil || got.SohuResult != "review_pending" {
		t.Fatal("Sohu wire mapping dropped fixed result")
	}
}

func TestBaijiaPostSubmitDiagnosticAcceptsOnlyFixedLabels(t *testing.T) {
	source := &platform.PublishPostSubmitDiagnostic{
		BaijiaRoute:         "clue",
		BaijiaRequestState:  "response_2xx",
		BaijiaBusinessState: "accepted",
		BaijiaArticleLink:   "matched",
		BaijiaStatusMarker:  "reviewing",
	}
	got := validatedPostSubmitDiagnostic("baijiahao", source)
	if got == nil || got.BaijiaRoute != "clue" || got.BaijiaStatusMarker != "reviewing" {
		t.Fatalf("valid Baijiahao post-submit diagnostic rejected: %+v", got)
	}
	for _, other := range []string{"toutiao", "sohu", "zhihu"} {
		if validatedPostSubmitDiagnostic(other, source) != nil {
			t.Fatalf("Baijiahao diagnostic crossed platform boundary to %s", other)
		}
	}
	for _, change := range []func(*platform.PublishPostSubmitDiagnostic){
		func(v *platform.PublishPostSubmitDiagnostic) { v.BaijiaRoute = "" },
		func(v *platform.PublishPostSubmitDiagnostic) {
			v.BaijiaRoute = "https://baijiahao.baidu.com/builder/rc/clue"
		},
		func(v *platform.PublishPostSubmitDiagnostic) { v.BaijiaRequestState = "raw" },
		func(v *platform.PublishPostSubmitDiagnostic) { v.BaijiaBusinessState = "errno_0" },
		func(v *platform.PublishPostSubmitDiagnostic) { v.BaijiaArticleLink = "1880725322464123451" },
		func(v *platform.PublishPostSubmitDiagnostic) { v.BaijiaStatusMarker = "正在审核" },
		func(v *platform.PublishPostSubmitDiagnostic) { v.SohuResult = "review_pending" },
		func(v *platform.PublishPostSubmitDiagnostic) { v.Route = "editor" },
	} {
		copyValue := *source
		change(&copyValue)
		if validatedPostSubmitDiagnostic("baijiahao", &copyValue) != nil {
			t.Fatalf("untrusted or mixed Baijiahao post-submit label accepted: %+v", copyValue)
		}
	}
	mapped := toPostSubmitDiagnostic(&pybrowser.PostSubmitDiagnosticDTO{
		BaijiaRoute:         "content_list",
		BaijiaRequestState:  "response_2xx",
		BaijiaBusinessState: "accepted",
		BaijiaArticleLink:   "absent",
		BaijiaStatusMarker:  "none",
	})
	if got := validatedPostSubmitDiagnostic("baijiahao", mapped); got == nil || got.BaijiaRoute != "content_list" {
		t.Fatalf("Baijiahao wire mapping dropped bounded diagnostic: %+v", got)
	}
}

func TestToutiaoImageToolbarDiagnosticAcceptsOnlyFixedEvidence(t *testing.T) {
	source := &platform.PublishPreSubmitDiagnostic{
		Stage: "body_write", ImageToolbarResult: "probe_missing",
		ImageToolbarReason: "outer_absent", ImageToolbarEditorBucket: "1",
		ImageToolbarButtonBucket: "0", ImageToolbarVisibleBucket: "0",
	}
	got := validatedPreSubmitDiagnostic("toutiao", source)
	if got == nil || got.ImageToolbarResult != "probe_missing" || got.ImageToolbarReason != "outer_absent" {
		t.Fatalf("valid toolbar diagnostic lost: %+v", got)
	}
	if validatedPreSubmitDiagnostic("zhihu", source) != nil {
		t.Fatal("Toutiao toolbar diagnostic accepted for another platform")
	}
	for _, mutate := range []func(*platform.PublishPreSubmitDiagnostic){
		func(v *platform.PublishPreSubmitDiagnostic) { v.ImageToolbarResult = "private body" },
		func(v *platform.PublishPreSubmitDiagnostic) { v.ImageToolbarReason = "https://private.example" },
		func(v *platform.PublishPreSubmitDiagnostic) { v.ImageToolbarButtonBucket = "3" },
		func(v *platform.PublishPreSubmitDiagnostic) { v.ImageToolbarVisibleBucket = "" },
	} {
		copyValue := *source
		mutate(&copyValue)
		if validatedPreSubmitDiagnostic("toutiao", &copyValue) != nil {
			t.Fatal("untrusted toolbar diagnostic accepted")
		}
	}
	if validatedPreSubmitDiagnostic("toutiao", &platform.PublishPreSubmitDiagnostic{Stage: "body_write"}) == nil {
		t.Fatal("legacy executor without toolbar diagnostic rejected")
	}
	mapped := toPreSubmitDiagnostic(&pybrowser.PreSubmitDiagnosticDTO{
		Stage: "body_write", ImageToolbarResult: "file_input_missing",
		ImageToolbarReason: "unobserved", ImageToolbarEditorBucket: "unobserved",
		ImageToolbarButtonBucket: "unobserved", ImageToolbarVisibleBucket: "unobserved",
	})
	if persisted := validatedPreSubmitDiagnostic("toutiao", mapped); persisted == nil || persisted.ImageToolbarResult != "file_input_missing" {
		t.Fatalf("wire toolbar diagnostic lost: %+v", persisted)
	}
}

func TestToutiaoDeclarationProbeIsBoundedAndPlatformScoped(t *testing.T) {
	probe := &platform.PublishToutiaoDeclarationProbe{
		VisibleMatches: "1", Owners: "2_plus", Attached: "yes",
		Visible: "yes", Enabled: "no", Occlusion: "blocked",
		CheckedBefore: "no", CheckedAfter: "unobserved",
	}
	source := &platform.PublishPreSubmitDiagnostic{Stage: "post_body_fields", DeclarationProbe: probe}
	got := validatedPreSubmitDiagnostic("toutiao", source)
	if got == nil || got.DeclarationProbe == nil || got.DeclarationProbe.Owners != "2_plus" {
		t.Fatalf("valid Toutiao declaration probe lost: %+v", got)
	}
	if validatedPreSubmitDiagnostic("zhihu", source) != nil {
		t.Fatal("Toutiao declaration probe accepted for another platform")
	}
	for _, mutate := range []func(*platform.PublishToutiaoDeclarationProbe){
		func(p *platform.PublishToutiaoDeclarationProbe) { p.Owners = "private body" },
		func(p *platform.PublishToutiaoDeclarationProbe) { p.Occlusion = "https://private.example" },
		func(p *platform.PublishToutiaoDeclarationProbe) { p.CheckedAfter = "" },
	} {
		copyProbe := *probe
		mutate(&copyProbe)
		copySource := *source
		copySource.DeclarationProbe = &copyProbe
		if validatedPreSubmitDiagnostic("toutiao", &copySource) != nil {
			t.Fatalf("untrusted declaration probe accepted: %+v", copyProbe)
		}
	}
	if validatedPreSubmitDiagnostic("toutiao", &platform.PublishPreSubmitDiagnostic{Stage: "post_body_fields"}) == nil {
		t.Fatal("old executor without declaration probe rejected")
	}
	mapped := toPreSubmitDiagnostic(&pybrowser.PreSubmitDiagnosticDTO{
		Stage: "post_body_fields",
		DeclarationProbe: &pybrowser.ToutiaoDeclarationProbeDTO{
			VisibleMatches: "1", Owners: "2_plus", Attached: "yes",
			Visible: "yes", Enabled: "no", Occlusion: "blocked",
			CheckedBefore: "no", CheckedAfter: "unobserved",
		},
	})
	if persisted := validatedPreSubmitDiagnostic("toutiao", mapped); persisted == nil || persisted.DeclarationProbe == nil || persisted.DeclarationProbe.Occlusion != "blocked" {
		t.Fatalf("wire declaration probe lost before persistence: %+v", persisted)
	}
}

func TestPreSubmitDiagnosticAcceptsEditorPreparationStages(t *testing.T) {
	for _, stage := range []string{
		"editor_navigation", "title_input", "cover_media", "body_editor", "body_media",
		"post_body_fields", "publish_control",
	} {
		t.Run(stage, func(t *testing.T) {
			got := validatedPreSubmitDiagnostic("sohu", &platform.PublishPreSubmitDiagnostic{Stage: stage})
			if got == nil || got.Stage != stage {
				t.Fatalf("editor preparation stage lost: %+v", got)
			}
		})
	}
	if got := validatedPreSubmitDiagnostic("sohu", &platform.PublishPreSubmitDiagnostic{Stage: "https://private.example/body"}); got != nil {
		t.Fatalf("untrusted stage accepted: %+v", got)
	}
}

func TestSohuNavigationDiagnosticAllowsOnlyFixedEvidence(t *testing.T) {
	nav := &platform.PublishSohuNavigationDiagnostic{
		DirectRoute: "public_home", DirectStatus: "2xx",
		ManagementRoute: "public_home", ManagementStatus: "2xx",
		MatrixState: "not_seen", AccountBinding: "unverified",
		EntryCandidates: "1", AfterClickRoute: "creator_management",
		NewEditorTabs: "0", TitleCandidates: "0", BodyEditors: "1",
		DirectRootState: "root_empty", DirectFrameCount: "1", DirectTitleCandidates: "0", DirectEntryCandidates: "0",
		ManagementRootState: "root_mounted", ManagementFrameCount: "0", ManagementTitleCandidates: "0", ManagementEntryCandidates: "1",
	}
	source := &platform.PublishPreSubmitDiagnostic{Stage: "editor_navigation", SohuNavigation: nav}
	got := validatedPreSubmitDiagnostic("sohu", source)
	if got == nil || got.SohuNavigation == nil || got.SohuNavigation.ManagementRoute != "public_home" {
		t.Fatalf("fixed Sohu evidence lost: %+v", got)
	}
	if validatedPreSubmitDiagnostic("toutiao", source) != nil {
		t.Fatal("Sohu evidence accepted on another platform")
	}
	for _, mutate := range []func(*platform.PublishSohuNavigationDiagnostic){
		func(v *platform.PublishSohuNavigationDiagnostic) { v.DirectRoute = "https://private.invalid" },
		func(v *platform.PublishSohuNavigationDiagnostic) { v.ManagementStatus = "200" },
		func(v *platform.PublishSohuNavigationDiagnostic) { v.MatrixState = "raw account" },
		func(v *platform.PublishSohuNavigationDiagnostic) { v.AccountBinding = "verified" },
		func(v *platform.PublishSohuNavigationDiagnostic) { v.TitleCandidates = "99" },
		func(v *platform.PublishSohuNavigationDiagnostic) { v.AfterClickRoute = "https://private.invalid" },
		func(v *platform.PublishSohuNavigationDiagnostic) { v.DirectRootState = "raw text" },
		func(v *platform.PublishSohuNavigationDiagnostic) { v.ManagementFrameCount = "9999" },
	} {
		copyNav := *nav
		mutate(&copyNav)
		copySource := *source
		copySource.SohuNavigation = &copyNav
		if validatedPreSubmitDiagnostic("sohu", &copySource) != nil {
			t.Fatal("untrusted Sohu evidence accepted")
		}
	}
}

func TestSohuNavigationDiagnosticCrossesDTOAndPersistenceBoundary(t *testing.T) {
	dto := &pybrowser.PreSubmitDiagnosticDTO{
		Stage: "editor_navigation",
		SohuNavigation: &pybrowser.SohuNavigationDiagnosticDTO{
			DirectRoute: "public_home", DirectStatus: "2xx",
			ManagementRoute: "public_home", ManagementStatus: "2xx",
			MatrixState: "not_seen", AccountBinding: "unverified",
			EntryCandidates: "1", AfterClickRoute: "creator_management",
			NewEditorTabs: "0", TitleCandidates: "0", BodyEditors: "1",
			DirectRootState: "root_empty", DirectFrameCount: "1", DirectTitleCandidates: "0", DirectEntryCandidates: "0",
			ManagementRootState: "root_mounted", ManagementFrameCount: "0", ManagementTitleCandidates: "0", ManagementEntryCandidates: "1",
		},
	}
	validated := validatedPreSubmitDiagnostic("sohu", toPreSubmitDiagnostic(dto))
	if validated == nil || validated.SohuNavigation == nil ||
		validated.SohuNavigation.EntryCandidates != "1" ||
		validated.SohuNavigation.AfterClickRoute != "creator_management" ||
		validated.SohuNavigation.TitleCandidates != "0" ||
		validated.SohuNavigation.DirectRootState != "root_empty" ||
		validated.SohuNavigation.ManagementEntryCandidates != "1" {
		t.Fatal("Sohu editor evidence dropped before persistence")
	}
	payload, err := json.Marshal(validated)
	if err != nil || !json.Valid(payload) {
		t.Fatalf("Sohu diagnostic serialization failed: %v", err)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(payload, &decoded); err != nil || len(decoded["sohu_navigation"]) == 0 {
		t.Fatalf("Sohu diagnostic missing from JSON: %v", err)
	}
}

func TestEditorNavigationResultAllowsOnlyKnownEnums(t *testing.T) {
	for _, result := range []string{"public_home", "login_page", "account_selection", "resource_stalled", "title_missing", "navigation_error", "editor_ready"} {
		got := validatedPreSubmitDiagnostic("sohu", &platform.PublishPreSubmitDiagnostic{Stage: "editor_navigation", EditorNavigationResult: result})
		if got == nil || got.EditorNavigationResult != result {
			t.Fatalf("navigation result lost: %q %+v", result, got)
		}
	}
	for _, value := range []string{"https://private.example/path", "public_home\nsecret", "unknown"} {
		if got := validatedPreSubmitDiagnostic("sohu", &platform.PublishPreSubmitDiagnostic{Stage: "editor_navigation", EditorNavigationResult: value}); got != nil {
			t.Fatalf("untrusted navigation result accepted: %+v", got)
		}
	}
}

func TestFailureSubstageAllowsOnlyKnownEnums(t *testing.T) {
	for _, value := range []string{"sohu_body_readback", "sohu_summary_unverified", "sohu_declaration_unverified", "sohu_cover_replacement_unverified", "image_source_temporary", "editor_rebuilt", "new_note_nonempty", "title_control_missing", "title_input_unconfirmed",
		"sohu_identity_route", "sohu_identity_visible", "sohu_identity_subject", "sohu_identity_target", "sohu_identity_hash", "sohu_title_locator", "sohu_title_readback",
		"zhihu_blank_probe", "zhihu_draft_clear_select", "zhihu_draft_clear_delete", "zhihu_draft_clear_verify",
		"jianshu_initial_identity", "jianshu_receipt_unbound", "jianshu_route_mismatch", "jianshu_editor_unready", "jianshu_editor_nonempty",
		"baijia_blank_root", "baijia_reload_navigation", "baijia_title_missing", "baijia_route_unconfirmed", "baijia_editor_layout_unconfirmed", "baijia_body_readback", "baijia_body_format",
		"baijia_subject_observer_missing", "baijia_subject_evidence_missing", "baijia_subject_mismatch",
		"baijia_subject_uid_missing", "baijia_subject_uid_type", "baijia_subject_uid_shape",
		"baijia_subject_uid_missing_auth_absent", "baijia_subject_response_uid_missing_auth_absent",
		"baijia_subject_response_profile_route_changed", "baijia_subject_response_profile_editor_ambiguous",
		"baijia_subject_response_profile_page_mismatch", "baijia_subject_response_profile_missing",
		"baijia_subject_response_profile_candidate_single_uid", "baijia_subject_response_profile_candidate_stable_uid",
		"baijia_subject_profile_proxy_present", "baijia_subject_profile_proxy_unconfirmed",
		"baijia_subject_profile_candidate_missing", "baijia_subject_profile_candidate_ambiguous",
		"baijia_subject_profile_candidate_type", "baijia_subject_profile_candidate_shape",
		"baijia_subject_profile_candidate_changed",
		"baijia_subject_profile_candidate_stable_user_id", "baijia_subject_profile_candidate_stable_uid",
		"baijia_subject_profile_candidate_stable_id", "baijia_subject_profile_candidate_stable_nested_user_id",
		"baijia_subject_profile_candidate_stable_nested_uid", "baijia_subject_profile_candidate_stable_nested_id",
		"toutiao_write_dispatch", "toutiao_body_route_changed", "toutiao_body_marker_missing", "toutiao_paste_unaccepted", "toutiao_dom_readback", "toutiao_image_readback",
		"toutiao_image_commit_confirm", "toutiao_image_commit_overlay",
		"toutiao_image_commit_node", "toutiao_image_commit_identity",
		"toutiao_cover_entry", "toutiao_cover_not_requested", "toutiao_cover_radio",
		"toutiao_cover_entry_cleanup", "toutiao_cover_existing_thumbnail",
		"toutiao_cover_overlay_present",
		"toutiao_cover_drawer_open", "toutiao_cover_file_input", "toutiao_cover_file_dispatch", "toutiao_cover_upload_ack", "toutiao_cover_commit", "toutiao_cover_recheck",
		"toutiao_cover_recheck_group", "toutiao_cover_recheck_group_missing",
		"toutiao_cover_recheck_group_multiple", "toutiao_cover_recheck_group_hidden",
		"toutiao_cover_recheck_group_probe", "toutiao_cover_recheck_label",
		"toutiao_cover_recheck_click", "toutiao_cover_recheck_readback", "toutiao_form_body",
		"toutiao_cover_thumbnail_unstable",
		"toutiao_editor_guard", "toutiao_editor_open", "toutiao_editor_route_changed", "toutiao_editor_prewrite_toasts", "toutiao_editor_prewrite_body", "toutiao_editor_prewrite_controls", "toutiao_prewrite_account_link", "toutiao_prewrite_subject_unverified", "toutiao_prewrite_subject_mismatch", "toutiao_prewrite_title_control", "toutiao_prewrite_body_control", "toutiao_prewrite_draft_title", "toutiao_prewrite_draft_body", "toutiao_editor_subject_bind", "toutiao_editor_classify", "toutiao_editor_ready_wait", "toutiao_notice_recovery", "toutiao_draft_recovery", "toutiao_draft_clear",
		"toutiao_draft_clear_missing", "toutiao_draft_clear_ambiguous", "toutiao_draft_clear_probe", "toutiao_draft_clear_keys", "toutiao_draft_clear_verify", "toutiao_draft_clear_nonempty",
		"toutiao_declaration_locator", "toutiao_declaration_click", "toutiao_declaration_readback",
		"toutiao_declaration_click_intercepted", "toutiao_declaration_click_detached",
		"toutiao_declaration_click_disabled", "toutiao_declaration_click_timeout",
		"toutiao_declaration_click_other", "image_toolbar_ambiguous", "image_toolbar_unavailable",
		"zhihu_readback_marker_unavailable", "zhihu_readback_error", "zhihu_readback_empty",
		"zhihu_readback_text_mismatch", "zhihu_readback_quote_mismatch", "zhihu_readback_paragraph_mismatch",
		"zhihu_readback_paragraph_merged", "zhihu_readback_paragraph_unmarked", "zhihu_readback_paragraph_empty_omitted",
		"zhihu_readback_structure_mismatch",
		"netease_editor_resolve_page", "netease_editor_resolve_frame", "netease_editor_absent", "netease_prewrite_check", "netease_editor_clear",
		"netease_second_phase_no_panel", "netease_second_phase_panel_no_button", "netease_second_phase_button_ambiguous", "netease_second_phase_validation_blocked",
		"yidian_editor_unresolved", "yidian_editor_missing", "yidian_clear_unconfirmed",
		"yidian_official_model_unavailable", "yidian_write_unconfirmed"} {
		got := validatedPreSubmitDiagnostic("sohu", &platform.PublishPreSubmitDiagnostic{Stage: "body_write", FailureSubstage: value})
		if got == nil || got.FailureSubstage != value {
			t.Fatalf("failure substage lost: %q %+v", value, got)
		}
	}
	for _, value := range []string{"https://private.example/path", "image_source_temporary\nsecret", "unknown"} {
		if got := validatedPreSubmitDiagnostic("sohu", &platform.PublishPreSubmitDiagnostic{Stage: "body_write", FailureSubstage: value}); got != nil {
			t.Fatalf("untrusted failure substage accepted: %+v", got)
		}
	}
}

func TestWordSyncStateAllowsOnlyToutiaoFixedEnums(t *testing.T) {
	for _, value := range []string{"aligned", "low", "unobserved"} {
		got := validatedPreSubmitDiagnostic("toutiao", &platform.PublishPreSubmitDiagnostic{Stage: "post_body_fields", WordSyncState: value})
		if got == nil || got.WordSyncState != value {
			t.Fatalf("word sync state lost: %q %+v", value, got)
		}
	}
	for _, code := range []string{"zhihu", "jianshu"} {
		if got := validatedPreSubmitDiagnostic(code, &platform.PublishPreSubmitDiagnostic{Stage: "post_body_fields", WordSyncState: "low"}); got != nil {
			t.Fatalf("non-Toutiao word state accepted: %+v", got)
		}
	}
	if got := validatedPreSubmitDiagnostic("toutiao", &platform.PublishPreSubmitDiagnostic{Stage: "post_body_fields", WordSyncState: "https://private.example"}); got != nil {
		t.Fatalf("untrusted word state accepted: %+v", got)
	}
}

func TestFrameCountBucketAllowsOnlyNetEaseFixedEnums(t *testing.T) {
	for _, value := range []string{"0", "1", "2_plus", "unobserved"} {
		got := validatedPreSubmitDiagnostic("netease", &platform.PublishPreSubmitDiagnostic{Stage: "body_editor", FrameCountBucket: value})
		if got == nil || got.FrameCountBucket != value {
			t.Fatalf("frame count bucket lost: %q %+v", value, got)
		}
	}
	if got := validatedPreSubmitDiagnostic("toutiao", &platform.PublishPreSubmitDiagnostic{Stage: "body_editor", FrameCountBucket: "1"}); got != nil {
		t.Fatalf("non-NetEase frame bucket accepted: %+v", got)
	}
	for _, value := range []string{"3", "https://private.example", "1\nsecret"} {
		if got := validatedPreSubmitDiagnostic("netease", &platform.PublishPreSubmitDiagnostic{Stage: "body_editor", FrameCountBucket: value}); got != nil {
			t.Fatalf("untrusted frame bucket accepted: %+v", got)
		}
	}
}

func TestFinalRequestAndReceiptStatusesAllowOnlyKnownEnums(t *testing.T) {
	valid := &platform.PublishPreSubmitDiagnostic{Stage: "publish_control", FinalRequestStatus: "response_observed", FinalReceiptStatus: "business_accepted"}
	got := validatedPreSubmitDiagnostic("sohu", valid)
	if got == nil || got.FinalRequestStatus != "response_observed" || got.FinalReceiptStatus != "business_accepted" {
		t.Fatalf("final request evidence lost: %+v", got)
	}
	for _, value := range []string{"https://private.example", "response_observed\nsecret", "unknown"} {
		copyValue := *valid
		copyValue.FinalRequestStatus = value
		if validatedPreSubmitDiagnostic("sohu", &copyValue) != nil {
			t.Fatalf("untrusted request status accepted: %q", value)
		}
		copyValue = *valid
		copyValue.FinalReceiptStatus = value
		if validatedPreSubmitDiagnostic("sohu", &copyValue) != nil {
			t.Fatalf("untrusted receipt status accepted: %q", value)
		}
	}
}

func TestValidatedFormatEvidenceAcceptsDirectWriteOnly(t *testing.T) {
	valid := &platform.PublishFormatValidation{
		Strategy: "html_only_paste", Capability: "rich",
		ExpectedStructure: map[string]int{"text_length": 20, "paragraph": 2},
		// Python serializes a StructureSummary with zero-valued keys even when
		// the direct-publish workflow never read the editor back.
		ActualStructure: map[string]int{"text_length": 0, "paragraph": 0, "image": 0},
		Reason:          "write_dispatched",
	}
	proof, err := validatedFormatEvidence("toutiao", valid)
	if err != nil || proof == nil || proof.FormatPreserved || proof.TextCoverage != 0 {
		t.Fatalf("valid write evidence rejected: proof=%+v err=%v", proof, err)
	}
	valid.ExpectedStructure["paragraph"] = 9
	if proof.ExpectedStructure["paragraph"] != 2 {
		t.Fatal("persisted evidence aliases mutable publisher result")
	}
	if _, err := validatedDryRunFormatEvidence("toutiao", valid); err != nil {
		t.Fatalf("dry-run write evidence rejected: %v", err)
	}
	bad := []struct {
		name string
		edit func(*platform.PublishFormatValidation)
	}{
		{"fabricated coverage", func(v *platform.PublishFormatValidation) { v.TextCoverage = 1 }},
		{"fabricated format", func(v *platform.PublishFormatValidation) { v.FormatPreserved = true }},
		{"fabricated actual", func(v *platform.PublishFormatValidation) { v.ActualStructure = map[string]int{"text_length": 20} }},
		{"draft reload", func(v *platform.PublishFormatValidation) { v.DraftReloaded = true }},
		{"wrong reason", func(v *platform.PublishFormatValidation) { v.Reason = "pre_submit_verified" }},
		{"empty body", func(v *platform.PublishFormatValidation) { v.ExpectedStructure = map[string]int{} }},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			copyValue := *valid
			copyValue.ExpectedStructure = map[string]int{"text_length": 20}
			tc.edit(&copyValue)
			if _, err := validatedFormatEvidence("toutiao", &copyValue); err == nil {
				t.Fatal("unsafe evidence accepted")
			}
		})
	}
}

func TestValidatedFormatEvidenceAcceptsOnlyExactPlatformContracts(t *testing.T) {
	if len(platformFormatContracts) != 20 {
		t.Fatalf("format contracts=%d, want 20", len(platformFormatContracts))
	}
	for code, contract := range platformFormatContracts {
		for strategy := range contract.strategies {
			evidence := &platform.PublishFormatValidation{
				Strategy: strategy, Capability: contract.capability,
				ExpectedStructure: map[string]int{"text_length": 8, "paragraph": 2},
				Reason:            "write_dispatched",
			}
			if code == "bilibili" {
				if _, err := validatedFormatEvidence(code, evidence); err == nil {
					t.Fatal("accepted unread Bilibili body")
				}
				evidence.FormatPreserved = true
				evidence.TextCoverage = 1
				evidence.ActualStructure = cloneStructureCounts(evidence.ExpectedStructure)
			}
			if _, err := validatedFormatEvidence(code, evidence); err != nil {
				t.Fatalf("%s/%s rejected: %v", code, strategy, err)
			}
		}
	}
	base := func() *platform.PublishFormatValidation {
		return &platform.PublishFormatValidation{
			Strategy: "prosemirror_transaction", Capability: "rich",
			ExpectedStructure: map[string]int{"text_length": 8}, Reason: "write_dispatched",
		}
	}
	tests := []struct {
		name string
		edit func(*platform.PublishFormatValidation)
	}{
		{"cross-platform strategy", func(v *platform.PublishFormatValidation) { v.Strategy = "ueditor_official" }},
		{"capability mismatch", func(v *platform.PublishFormatValidation) { v.Capability = "plain" }},
		{"unknown structure key", func(v *platform.PublishFormatValidation) { v.ExpectedStructure["article_body"] = 1 }},
		{"negative count", func(v *platform.PublishFormatValidation) { v.ExpectedStructure["paragraph"] = -1 }},
		{"oversized count", func(v *platform.PublishFormatValidation) {
			v.ExpectedStructure["text_length"] = maxFormatStructureCount + 1
		}},
		{"nan coverage", func(v *platform.PublishFormatValidation) { v.TextCoverage = math.NaN() }},
		{"infinite coverage", func(v *platform.PublishFormatValidation) { v.TextCoverage = math.Inf(1) }},
		{"arbitrary reason", func(v *platform.PublishFormatValidation) { v.Reason = "正文全文可藏在这里" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			value := base()
			tc.edit(value)
			if _, err := validatedFormatEvidence("toutiao", value); err == nil {
				t.Fatal("unsafe evidence accepted")
			}
		})
	}
}

func TestValidatedFailureFormatEvidenceRejectsSmuggledFields(t *testing.T) {
	valid := &formatValidation{
		Strategy: "html_only_paste", Capability: "rich",
		ExpectedStructure: map[string]int{"text_length": 20},
		ActualStructure:   map[string]int{"text_length": 10},
		TextCoverage:      .5, Reason: "format_repair_exhausted",
	}
	proof := validatedFailureFormatEvidence("toutiao", valid)
	if proof == nil || proof.TextCoverage != .5 {
		t.Fatalf("valid failure proof rejected: %+v", proof)
	}
	valid.ExpectedStructure["raw_html"] = 1
	if validatedFailureFormatEvidence("toutiao", valid) != nil {
		t.Fatal("failure proof with arbitrary structure key accepted")
	}
	delete(valid.ExpectedStructure, "raw_html")
	valid.Strategy = "native_setter"
	if validatedFailureFormatEvidence("toutiao", valid) != nil {
		t.Fatal("failure proof with another platform strategy accepted")
	}
	valid.Strategy = "html_only_paste"
	valid.TextCoverage = math.NaN()
	if validatedFailureFormatEvidence("toutiao", valid) != nil {
		t.Fatal("failure proof with non-finite coverage accepted")
	}
}

func TestValidStablePlatformPostID(t *testing.T) {
	for _, value := range []string{"123456", "abcDEF_123", "post-123", "123_456"} {
		if !validStablePlatformPostID("zhihu", value) {
			t.Fatalf("stable id rejected: %q", value)
		}
	}
	for _, value := range []string{"", "0", "published", "success", "draft", "unknown", "dry-run", "post 123", "文章123"} {
		if validStablePlatformPostID("zhihu", value) {
			t.Fatalf("unstable id accepted: %q", value)
		}
	}
}

func TestPublishEvidenceDigestBindsBehaviorInputsOnly(t *testing.T) {
	spec, ok := Get("toutiao")
	if !ok {
		t.Fatal("toutiao spec missing")
	}
	account := &platformaccount.Account{
		ID: 2, TenantID: 1, PlatformCode: "toutiao", CredentialVersion: 7,
		BundleSchemaVersion: 2, PlatformSubjectHash: "subject-hash",
	}
	art := &article.Article{
		ID: 3, TenantID: 1, Title: "title", ContentMD: "body", Summary: "summary",
		CoverURL: "https://cdn.example.test/cover.png", Keywords: json.RawMessage(`["one"]`),
	}
	public := map[string]string{"category": "news"}
	sensitive := map[string]string{"contact_phone": "secret"}
	base, err := publishEvidenceDigest(spec, account, art, "body", public, sensitive, false)
	if err != nil || !validPublishEvidenceDigest(base) {
		t.Fatalf("base digest=%q err=%v", base, err)
	}
	assertDifferent := func(name, got string, err error) {
		t.Helper()
		if err != nil || got == base {
			t.Fatalf("%s did not invalidate evidence digest: %q err=%v", name, got, err)
		}
	}
	got, err := publishEvidenceDigest(spec, account, art, "changed body", public, sensitive, false)
	assertDifferent("content", got, err)
	got, err = publishEvidenceDigest(spec, account, art, "body", public, sensitive, true)
	assertDifferent("AI declaration", got, err)
	account.CredentialVersion++
	got, err = publishEvidenceDigest(spec, account, art, "body", public, sensitive, false)
	assertDifferent("credential version", got, err)
	account.CredentialVersion--
	public["category"] = "finance"
	got, err = publishEvidenceDigest(spec, account, art, "body", public, sensitive, false)
	assertDifferent("publish config", got, err)

	// Operational health/status timestamps are intentionally not evidence: they
	// change after successful probes and publications without changing payload.
	public["category"] = "news"
	account.UpdatedAt = time.Now().Add(24 * time.Hour)
	art.UpdatedAt = time.Now().Add(48 * time.Hour)
	stable, err := publishEvidenceDigest(spec, account, art, "body", public, sensitive, false)
	if err != nil || stable != base {
		t.Fatalf("non-behavior timestamps invalidated digest: %q err=%v", stable, err)
	}
}

func TestBaijiaEditorShapeDiagnosticIsFixedAndScoped(t *testing.T) {
	shape := &platform.PublishBaijiaEditorShape{
		RouteQuery: "type_news", EduiCount: "1", IframeCount: "1",
		BodyCount: "1", BodyWritable: "yes", TopOtherEditables: "1",
		ParentUE: "absent", ParentV2: "absent", ChildUE: "absent",
		ChildV2: "absent", BoundInstances: "0", PageErrors: "0",
	}
	source := &platform.PublishPreSubmitDiagnostic{Stage: "body_editor", BaijiaEditorShape: shape}
	got := validatedFailurePreSubmitDiagnostic("baijiahao", source)
	if got == nil || got.BaijiaEditorShape == nil || got.BaijiaEditorShape.BodyWritable != "yes" {
		t.Fatal("fixed Baijia editor shape lost")
	}
	if validatedFailurePreSubmitDiagnostic("toutiao", source) != nil {
		t.Fatal("Baijia editor shape accepted on another platform")
	}
	for _, mutate := range []func(*platform.PublishBaijiaEditorShape){
		func(v *platform.PublishBaijiaEditorShape) { v.RouteQuery = "https://private.invalid" },
		func(v *platform.PublishBaijiaEditorShape) { v.BodyCount = "999" },
		func(v *platform.PublishBaijiaEditorShape) { v.ParentV2 = "raw data" },
		func(v *platform.PublishBaijiaEditorShape) { v.PageErrors = "" },
	} {
		copyShape := *shape
		mutate(&copyShape)
		copySource := *source
		copySource.BaijiaEditorShape = &copyShape
		if validatedFailurePreSubmitDiagnostic("baijiahao", &copySource) != nil {
			t.Fatal("untrusted Baijia editor shape accepted")
		}
	}
	dto := &pybrowser.PreSubmitDiagnosticDTO{
		Stage: "body_editor",
		BaijiaEditorShape: &pybrowser.BaijiaEditorShapeDTO{
			RouteQuery: "type_news", EduiCount: "1", IframeCount: "1",
			BodyCount: "1", BodyWritable: "yes", TopOtherEditables: "1",
			ParentUE: "absent", ParentV2: "absent", ChildUE: "absent",
			ChildV2: "absent", BoundInstances: "0", PageErrors: "0",
		},
	}
	mapped := validatedFailurePreSubmitDiagnostic("baijiahao", toPreSubmitDiagnostic(dto))
	if mapped == nil || mapped.BaijiaEditorShape == nil ||
		mapped.BaijiaEditorShape.BoundInstances != "0" {
		t.Fatal("Baijia shape dropped across DTO boundary")
	}
}

func TestBaijiaServerSaveProbeIsFixedAndScoped(t *testing.T) {
	probe := &platform.PublishBaijiaServerProbe{
		WritePayloadMatch: "1", WriteHTTP2xx: "1",
		ReloadReadBodyMatch: "yes", Contract: "confirmed",
	}
	source := &platform.PublishPreSubmitDiagnostic{Stage: "body_editor", BaijiaServerProbe: probe}
	got := validatedFailurePreSubmitDiagnostic("baijiahao", source)
	if got == nil || got.BaijiaServerProbe == nil || got.BaijiaServerProbe.Contract != "confirmed" {
		t.Fatal("fixed Baijia server save evidence lost")
	}
	if validatedFailurePreSubmitDiagnostic("toutiao", source) != nil {
		t.Fatal("Baijia server save evidence accepted on another platform")
	}
	for _, change := range []func(*platform.PublishBaijiaServerProbe){
		func(v *platform.PublishBaijiaServerProbe) { v.WritePayloadMatch = "full article text" },
		func(v *platform.PublishBaijiaServerProbe) { v.WriteHTTP2xx = "999" },
		func(v *platform.PublishBaijiaServerProbe) { v.ReloadReadBodyMatch = "https://private.invalid" },
		func(v *platform.PublishBaijiaServerProbe) { v.Contract = "" },
	} {
		copyProbe := *probe
		change(&copyProbe)
		copySource := *source
		copySource.BaijiaServerProbe = &copyProbe
		if validatedFailurePreSubmitDiagnostic("baijiahao", &copySource) != nil {
			t.Fatal("untrusted Baijia server save evidence accepted")
		}
	}
	dto := &pybrowser.PreSubmitDiagnosticDTO{
		Stage: "body_editor",
		BaijiaServerProbe: &pybrowser.BaijiaServerProbeDTO{
			WritePayloadMatch: "1", WriteHTTP2xx: "1",
			ReloadReadBodyMatch: "yes", Contract: "confirmed",
		},
	}
	mapped := validatedFailurePreSubmitDiagnostic("baijiahao", toPreSubmitDiagnostic(dto))
	if mapped == nil || mapped.BaijiaServerProbe == nil || mapped.BaijiaServerProbe.Contract != "confirmed" {
		t.Fatal("Baijia server save evidence dropped across DTO boundary")
	}
}

func TestBaijiaSuccessRequiresServerDraftProof(t *testing.T) {
	good := &platform.PublishPreSubmitDiagnostic{
		Stage: "body_verified",
		BaijiaServerProbe: &platform.PublishBaijiaServerProbe{
			WritePayloadMatch: "1", WriteHTTP2xx: "1",
			ReloadReadBodyMatch: "yes", Contract: "confirmed",
		},
	}
	if !confirmedBaijiaServerDraftProof(good) {
		t.Fatal("complete server draft proof rejected")
	}
	if confirmedBaijiaServerDraftProof(nil) {
		t.Fatal("missing server draft proof accepted")
	}
	for _, change := range []func(*platform.PublishBaijiaServerProbe){
		func(v *platform.PublishBaijiaServerProbe) { v.WritePayloadMatch = "0" },
		func(v *platform.PublishBaijiaServerProbe) { v.WriteHTTP2xx = "unobserved" },
		func(v *platform.PublishBaijiaServerProbe) { v.ReloadReadBodyMatch = "no" },
		func(v *platform.PublishBaijiaServerProbe) { v.Contract = "unconfirmed" },
	} {
		copyProbe := *good.BaijiaServerProbe
		change(&copyProbe)
		copyGood := *good
		copyGood.BaijiaServerProbe = &copyProbe
		if confirmedBaijiaServerDraftProof(&copyGood) {
			t.Fatal("incomplete server draft proof accepted")
		}
	}
}

func TestToutiaoReadbackFailureStagesAreBounded(t *testing.T) {
	for _, stage := range []string{
		"readback.toutiao.route_changed",
		"readback.toutiao.marker_replaced",
	} {
		if !safeBodyWriteFailureStage(stage) {
			t.Fatalf("expected fixed stage %q", stage)
		}
	}
	for _, stage := range []string{
		"readback.toutiao.route_changed:private",
		"readback.toutiao.marker_replaced https://example.invalid/",
	} {
		if safeBodyWriteFailureStage(stage) {
			t.Fatalf("unexpected unbounded stage %q", stage)
		}
	}
}

func TestBaijiaEditorAuthorSplitSubstagesAreBounded(t *testing.T) {
	for _, substage := range []string{
		"baijia_subject_editor_author_initial_request_missing",
		"baijia_subject_editor_author_initial_response_missing",
		"baijia_subject_editor_author_initial_response_unbound",
		"baijia_subject_editor_author_initial_response_rejected",
		"baijia_subject_editor_author_initial_route_changed",
		"baijia_subject_editor_author_initial_unconfirmed",
		"baijia_subject_editor_author_settings_name_mismatch",
		"baijia_subject_editor_author_settings_author_changed",
		"baijia_subject_editor_author_settings_route_changed",
		"baijia_subject_editor_author_settings_lost",
		"baijia_subject_editor_author_settings_unconfirmed",
		"baijia_subject_editor_author_refresh_request_missing",
		"baijia_subject_editor_author_refresh_response_missing",
		"baijia_subject_editor_author_refresh_response_unbound",
		"baijia_subject_editor_author_refresh_response_rejected",
		"baijia_subject_editor_author_refresh_name_mismatch",
		"baijia_subject_editor_author_refresh_route_changed",
		"baijia_subject_editor_author_refresh_unconfirmed",
	} {
		got := validatedFailurePreSubmitDiagnostic("baijiahao", &platform.PublishPreSubmitDiagnostic{
			Stage:           "editor_navigation",
			FailureSubstage: substage,
		})
		if got == nil || got.FailureSubstage != substage {
			t.Fatalf("expected substage %q to be preserved, got %+v", substage, got)
		}
	}
	rejected := validatedFailurePreSubmitDiagnostic("baijiahao", &platform.PublishPreSubmitDiagnostic{
		Stage:           "editor_navigation",
		FailureSubstage: "baijia_subject_editor_author_initial_secret_name",
	})
	if rejected != nil && rejected.FailureSubstage != "" {
		t.Fatalf("expected unknown author substage to be dropped, got %+v", rejected)
	}
}
