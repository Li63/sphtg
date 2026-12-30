package pybrowser

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSanitizeChildLogLineAllowsTonghuashunWithoutPrivateFields(t *testing.T) {
	got, ok := sanitizeChildLogLine(`{"platform":"tonghuashun","cookie":"sid=secret","title":"private"}`)
	if !ok || !strings.Contains(string(got), `"platform":"tonghuashun"`) || strings.Contains(string(got), "secret") || strings.Contains(string(got), "private") {
		t.Fatalf("unexpected sanitized log: %s", got)
	}
}

func TestSanitizeChildLogLineAllowsOnlyStructureEvidence(t *testing.T) {
	raw := `{"ts":"secret-title","level":"error","logger":"login","msg":"body=private article","record_id":42,"platform":"toutiao","failure_phase":"body_write","failure_fingerprint":"toutiao:body_write:format_repair_exhausted:body_editor","strategy":"html_only_paste","retry_safety":"safe_before_submit","submit_state":"none","expected_structure":{"heading":2,"body":"secret"},"actual_structure":{"heading":1},"text_coverage":0.75,"format_preserved":false,"cookie":"sid=secret","error":"https://x.test/?token=secret"}`
	got, ok := sanitizeChildLogLine(raw)
	if !ok {
		t.Fatal("valid JSON log was rejected")
	}
	for _, secret := range []string{"secret-title", "private article", "sid=secret", "token=secret", `"body"`} {
		if strings.Contains(string(got), secret) {
			t.Fatalf("sanitized child log leaked %q: %s", secret, got)
		}
	}
	var fields map[string]any
	if err := json.Unmarshal(got, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["record_id"] != float64(42) || fields["platform"] != "toutiao" || fields["retry_safety"] != "safe_before_submit" {
		t.Fatalf("safe evidence missing: %s", got)
	}
}

func TestSanitizeChildLogLineRejectsUnstructuredAndMultipleValues(t *testing.T) {
	for _, raw := range []string{
		`Traceback: Cookie=sid-secret article body`,
		`{"platform":"toutiao"}{"record_id":2}`,
	} {
		if got, ok := sanitizeChildLogLine(raw); ok || got != nil {
			t.Fatalf("unsafe child output accepted: %q => %s", raw, got)
		}
	}
}

func TestSanitizeChildLogLineDropsInvalidEnumsAndCovertCountKeys(t *testing.T) {
	got, ok := sanitizeChildLogLine(`{"platform":"evil","strategy":"secret article text","failure_phase":"raw body","expected_structure":{"heading":1,"private_text":999},"format_validation":{"capability":"rich","actual_structure":{"list_item":2,"token":4},"reason":"secret"}}`)
	if !ok {
		t.Fatal("JSON should be parsed and sanitized")
	}
	if strings.Contains(string(got), "secret") || strings.Contains(string(got), "private") || strings.Contains(string(got), "evil") {
		t.Fatalf("invalid fields leaked: %s", got)
	}
	if !strings.Contains(string(got), `"capability":"rich"`) || !strings.Contains(string(got), `"list_item":2`) {
		t.Fatalf("safe nested evidence missing: %s", got)
	}
}

func TestSanitizeChildLogLineKeepsOnlyBoundedEditorSelectorEvidence(t *testing.T) {
	raw := `{"logger":"publish","msg":"publish_event","platform":"eastmoney","strategy":"eastmoney_body_2_ambiguous","count":2,"frame_count":3,"title":"private article","url":"https://example.test/?token=secret"}`
	got, ok := sanitizeChildLogLine(raw)
	if !ok {
		t.Fatal("structured child log was rejected")
	}
	var fields map[string]any
	if err := json.Unmarshal(got, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["platform"] != "eastmoney" || fields["strategy"] != "eastmoney_body_2_ambiguous" || fields["count"] != float64(2) || fields["frame_count"] != float64(3) {
		t.Fatalf("selector evidence missing: %s", got)
	}
	if strings.Contains(string(got), "private article") || strings.Contains(string(got), "token=secret") {
		t.Fatalf("sensitive child fields leaked: %s", got)
	}

	got, ok = sanitizeChildLogLine(`{"platform":"zhihu","strategy":"zhihu_body_initial_probe_error","frame_count":1,"count":1001,"format_validation":{"count":1},"unexpected":"private article"}`)
	if !ok {
		t.Fatal("structured child log was rejected")
	}
	if strings.Contains(string(got), `"count"`) || strings.Contains(string(got), "private article") {
		t.Fatalf("out-of-range or nested count leaked: %s", got)
	}
	if !strings.Contains(string(got), `"strategy":"zhihu_body_initial_probe_error"`) || !strings.Contains(string(got), `"frame_count":1`) {
		t.Fatalf("safe probe error missing: %s", got)
	}

	got, ok = sanitizeChildLogLine(`{"strategy":"eastmoney_body_9_absent","count":-1,"frame_count":1.5}`)
	if !ok {
		t.Fatal("structured child log was rejected")
	}
	if strings.Contains(string(got), "strategy") || strings.Contains(string(got), "count") {
		t.Fatalf("unknown selector or invalid counts leaked: %s", got)
	}

	for _, raw := range []string{
		`{"strategy":"eastmoney_title_0_unique","count":1,"frame_count":1}`,
		`{"platform":"zhihu","strategy":"eastmoney_title_0_unique","count":1,"frame_count":1}`,
		`{"platform":"eastmoney","platform_code":"zhihu","strategy":"eastmoney_title_0_unique","count":1,"frame_count":1}`,
		`{"platform":"eastmoney","strategy":"html_only_paste","count":1,"frame_count":1}`,
	} {
		got, ok := sanitizeChildLogLine(raw)
		if !ok {
			t.Fatalf("structured child log was rejected: %s", raw)
		}
		if strings.Contains(string(got), `"count"`) || strings.Contains(string(got), `"frame_count"`) {
			t.Fatalf("unbound selector counts leaked: %s", got)
		}
	}
}

func TestSanitizeChildLogLineBindsPostSubmitRouteEvidence(t *testing.T) {
	tests := []struct {
		raw          string
		wantStrategy string
		wantCount    bool
	}{
		{`{"platform":"eastmoney","strategy":"eastmoney_post_submit_route_content_list","count":3,"frame_count":1,"url":"https://private.test/?token=secret"}`, "eastmoney_post_submit_route_content_list", true},
		{`{"platform":"eastmoney","strategy":"eastmoney_post_submit_route_editor","count":1}`, "eastmoney_post_submit_route_editor", false},
		{`{"platform":"zhihu","strategy":"zhihu_post_submit_route_article","count":1}`, "zhihu_post_submit_route_article", false},
		{`{"platform":"bilibili","strategy":"bilibili_post_submit_list_status_unverified","count":1}`, "bilibili_post_submit_list_status_unverified", false},
		{`{"platform":"sohu","strategy":"eastmoney_post_submit_route_content_list","count":1}`, "", false},
		{`{"platform":"eastmoney","strategy":"eastmoney_post_submit_route_content_list","count":4}`, "eastmoney_post_submit_route_content_list", false},
		{`{"platform":"eastmoney","strategy":"eastmoney_post_submit_route_private","count":1}`, "", false},
	}
	for _, tc := range tests {
		got, ok := sanitizeChildLogLine(tc.raw)
		if !ok {
			t.Fatalf("structured log rejected: %s", tc.raw)
		}
		var fields map[string]any
		if err := json.Unmarshal(got, &fields); err != nil {
			t.Fatal(err)
		}
		if fields["strategy"] != tc.wantStrategy && !(tc.wantStrategy == "" && fields["strategy"] == nil) {
			t.Fatalf("strategy=%v, want %q: %s", fields["strategy"], tc.wantStrategy, got)
		}
		_, hasCount := fields["count"]
		if hasCount != tc.wantCount {
			t.Fatalf("count=%v, want present=%v: %s", fields["count"], tc.wantCount, got)
		}
		if strings.Contains(string(got), "token=secret") || strings.Contains(string(got), "frame_count") {
			t.Fatalf("post-submit diagnostic leaked fields: %s", got)
		}
	}
}

func TestSanitizeChildLogLineBindsAmbiguousSubmitObservation(t *testing.T) {
	tests := []struct {
		platform string
		strategy string
		want     bool
	}{
		{"csdn", "csdn_primary_click_exception", true},
		{"csdn", "csdn_post_click_probe_exception", true},
		{"csdn", "csdn_confirmation_click_exception", true},
		{"csdn", "csdn_api_response_timeout", true},
		{"csdn", "csdn_api_response_unrecognized", true},
		{"smzdm", "smzdm_primary_click_exception", true},
		{"smzdm", "smzdm_confirmation_probe_exception", true},
		{"smzdm", "smzdm_primary_click_false", true},
		{"smzdm", "smzdm_confirmation_click_uncertain", true},
		{"smzdm", "smzdm_api_response_timeout", true},
		{"smzdm", "smzdm_api_response_unrecognized", true},
		{"smzdm", "smzdm_api_request_nonunique", true},
		{"netease", "netease_confirmation_click_uncertain", true},
		{"csdn", "smzdm_api_response_timeout", false},
		{"smzdm", "csdn_api_response_timeout", false},
		{"smzdm", "netease_confirmation_click_uncertain", false},
		{"csdn", "csdn_private_response", false},
		{"", "csdn_api_response_timeout", false},
	}
	for _, tc := range tests {
		raw, err := json.Marshal(map[string]any{
			"platform": tc.platform, "strategy": tc.strategy,
			"count": 3, "frame_count": 2, "exception_type": "TimeoutError",
			"url": "https://example.test/?token=secret", "body": "private article",
		})
		if err != nil {
			t.Fatal(err)
		}
		got, ok := sanitizeChildLogLine(string(raw))
		if !ok {
			t.Fatalf("structured log rejected: %s", raw)
		}
		var fields map[string]any
		if err := json.Unmarshal(got, &fields); err != nil {
			t.Fatal(err)
		}
		_, hasStrategy := fields["strategy"]
		if hasStrategy != tc.want {
			t.Fatalf("strategy presence=%v, want %v: %s", hasStrategy, tc.want, got)
		}
		for _, key := range []string{"count", "frame_count", "exception_type", "url", "body"} {
			if _, leaked := fields[key]; leaked {
				t.Fatalf("%s leaked: %s", key, got)
			}
		}
	}
	got, ok := sanitizeChildLogLine(`{"platform":"csdn","platform_code":"smzdm","strategy":"csdn_api_response_timeout"}`)
	if !ok || strings.Contains(string(got), `"strategy"`) {
		t.Fatalf("conflicting platform labels accepted: %s", got)
	}
}

func TestSanitizeChildLogLineBindsEastmoneyResolverEvidence(t *testing.T) {
	for _, raw := range []string{
		`{"platform":"eastmoney","strategy":"eastmoney_body_resolution_0_prefilter_disabled","frame_count":1,"body":"private article"}`,
		`{"platform":"eastmoney","strategy":"eastmoney_body_resolution_1_inspector_rejected","frame_count":1,"url":"https://example.test/?token=secret"}`,
		`{"platform":"eastmoney","strategy":"eastmoney_body_resolution_2_inspector_eligible_after_failure","frame_count":1}`,
		`{"platform":"eastmoney","strategy":"eastmoney_body_marker_multiple","count":2,"frame_count":1}`,
	} {
		got, ok := sanitizeChildLogLine(raw)
		if !ok || !strings.Contains(string(got), `"strategy":"eastmoney_body_`) {
			t.Fatalf("safe resolver evidence missing: %s", got)
		}
		if strings.Contains(string(got), "private") || strings.Contains(string(got), "token=secret") {
			t.Fatalf("resolver evidence leaked content: %s", got)
		}
	}
	for _, raw := range []string{
		`{"platform":"zhihu","strategy":"eastmoney_body_resolution_0_inspector_rejected","frame_count":1}`,
		`{"platform":"eastmoney","platform_code":"zhihu","strategy":"eastmoney_body_marker_absent","count":0}`,
		`{"platform":"eastmoney","strategy":"eastmoney_body_resolution_3_inspector_rejected","frame_count":1}`,
		`{"platform":"eastmoney","strategy":"eastmoney_body_resolution_1_private_article","frame_count":1}`,
		`{"platform":"eastmoney","strategy":"eastmoney_body_marker_unlisted","count":1}`,
	} {
		got, ok := sanitizeChildLogLine(raw)
		if !ok {
			t.Fatalf("structured child log rejected: %s", raw)
		}
		if strings.Contains(string(got), "strategy") || strings.Contains(string(got), "count") {
			t.Fatalf("unbound resolver evidence leaked: %s", got)
		}
	}
}

func TestSanitizeChildLogLineBindsSohuNavigationEvidence(t *testing.T) {
	for _, strategy := range []string{
		"sohu_nav_target_editor", "sohu_nav_target_management",
		"sohu_nav_final_public_home", "sohu_nav_final_creator_editor",
		"sohu_nav_final_creator_management", "sohu_nav_final_creator_other",
		"sohu_nav_final_passport", "sohu_nav_final_other", "sohu_nav_final_probe_error",
		"sohu_nav_goto_status_none", "sohu_nav_goto_status_2xx",
		"sohu_nav_goto_status_3xx", "sohu_nav_goto_status_4xx",
		"sohu_nav_goto_status_5xx", "sohu_nav_goto_status_other",
		"sohu_nav_goto_status_probe_error", "sohu_nav_exception_none",
		"sohu_nav_exception_timeout", "sohu_nav_exception_other",
	} {
		raw := `{"platform":"sohu","strategy":"` + strategy + `","count":3,"frame_count":2,"url":"https://example.test/?token=secret"}`
		got, ok := sanitizeChildLogLine(raw)
		if !ok || !strings.Contains(string(got), `"strategy":"`+strategy+`"`) {
			t.Fatalf("safe navigation evidence missing: %s", got)
		}
		if strings.Contains(string(got), "count") || strings.Contains(string(got), "token=secret") {
			t.Fatalf("navigation evidence leaked unrelated data: %s", got)
		}
	}
	for _, raw := range []string{
		`{"platform":"zhihu","strategy":"sohu_nav_final_public_home","count":1}`,
		`{"platform":"sohu","platform_code":"zhihu","strategy":"sohu_nav_target_editor"}`,
		`{"platform":"sohu","strategy":"sohu_nav_final_private_path"}`,
		`{"strategy":"sohu_nav_exception_timeout"}`,
	} {
		got, ok := sanitizeChildLogLine(raw)
		if !ok || strings.Contains(string(got), "strategy") || strings.Contains(string(got), "count") {
			t.Fatalf("unbound navigation evidence leaked: %s", got)
		}
	}
}

func TestSanitizeChildLogLineBindsInitialDraftEvidenceToJianshu(t *testing.T) {
	got, ok := sanitizeChildLogLine(`{"platform":"jianshu","strategy":"jianshu_initial_writer_shell_empty","count":2,"frame_count":1,"route":"/private-note"}`)
	if !ok {
		t.Fatal("structured child log was rejected")
	}
	if !strings.Contains(string(got), `"strategy":"jianshu_initial_writer_shell_empty"`) || !strings.Contains(string(got), `"count":2`) {
		t.Fatalf("safe initial draft evidence missing: %s", got)
	}
	if strings.Contains(string(got), "frame_count") || strings.Contains(string(got), "/private-note") {
		t.Fatalf("unrelated or sensitive fields leaked: %s", got)
	}

	for _, raw := range []string{
		`{"platform":"zhihu","strategy":"jianshu_initial_probe_error","count":1}`,
		`{"strategy":"jianshu_initial_probe_error","count":1}`,
		`{"platform":"jianshu","platform_code":"zhihu","strategy":"jianshu_initial_probe_error","count":1}`,
		`{"platform":"jianshu","strategy":"jianshu_initial_unlisted","count":1}`,
	} {
		got, ok := sanitizeChildLogLine(raw)
		if !ok {
			t.Fatalf("structured child log was rejected: %s", raw)
		}
		if strings.Contains(string(got), "jianshu_initial_") || strings.Contains(string(got), `"count"`) {
			t.Fatalf("unbound initial draft evidence leaked: %s", got)
		}
	}

	got, ok = sanitizeChildLogLine(`{"platform":"jianshu","strategy":"jianshu_initial_identity_unstable","count":4}`)
	if !ok || !strings.Contains(string(got), `"strategy":"jianshu_initial_identity_unstable"`) || strings.Contains(string(got), `"count"`) {
		t.Fatalf("out-of-range draft count accepted or safe label lost: %s", got)
	}
}

func TestSanitizeChildLogLineBindsJianshuEditorReadinessEvidence(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{`{"platform":"jianshu","strategy":"jianshu_new_note_editor_not_blank","jianshu_document":"complete","jianshu_editor":"placeholder_candidate","jianshu_route":"receipt_note","jianshu_resource_count":2,"jianshu_route_changes":3,"url":"/private-note","body":"private article"}`, true},
		{`{"platform":"jianshu","strategy":"jianshu_initial_writer_shell_empty","jianshu_document":"interactive","jianshu_initial_pattern":"old_note_after_shell","jianshu_resource_count":1,"jianshu_route_changes":2}`, true},
		{`{"platform":"zhihu","strategy":"jianshu_new_note_editor_not_blank","jianshu_editor":"blank","jianshu_resource_count":1}`, false},
		{`{"platform":"jianshu","strategy":"html_only_paste","jianshu_editor":"blank","jianshu_resource_count":1}`, false},
		{`{"platform":"jianshu","strategy":"jianshu_new_note_editor_not_blank","jianshu_editor":"private article","jianshu_resource_count":4,"jianshu_route_changes":true}`, false},
	} {
		got, ok := sanitizeChildLogLine(tc.raw)
		if !ok {
			t.Fatalf("structured child log rejected: %s", tc.raw)
		}
		var fields map[string]any
		if err := json.Unmarshal(got, &fields); err != nil {
			t.Fatal(err)
		}
		_, hasEditor := fields["jianshu_editor"]
		_, hasPattern := fields["jianshu_initial_pattern"]
		if (hasEditor || hasPattern) != tc.want {
			t.Fatalf("readiness evidence present=%v, want %v: %s", hasEditor || hasPattern, tc.want, got)
		}
		if strings.Contains(string(got), "private") || strings.Contains(string(got), "url") || strings.Contains(string(got), "body") {
			t.Fatalf("sensitive Jianshu fields leaked: %s", got)
		}
	}
}

func TestSanitizeChildLogLineBindsNewNoteStageToJianshu(t *testing.T) {
	reload, ok := sanitizeChildLogLine(`{"platform":"jianshu","strategy":"jianshu_new_note_editor_reload_failed","url":"/private-note"}`)
	if !ok || !strings.Contains(string(reload), `"strategy":"jianshu_new_note_editor_reload_failed"`) || strings.Contains(string(reload), "private") {
		t.Fatalf("safe reload stage missing or leaked route: %s", reload)
	}
	got, ok := sanitizeChildLogLine(`{"platform":"jianshu","strategy":"jianshu_new_note_receipt_missing","count":1,"frame_count":2,"exception_type":"PlatformDownError","route":"/private","note_id":"42","content":"secret"}`)
	if !ok || !strings.Contains(string(got), `"strategy":"jianshu_new_note_receipt_missing"`) {
		t.Fatalf("safe new note stage missing: %s", got)
	}
	for _, secret := range []string{"count", "frame_count", "exception_type", "route", "note_id", "content", "secret"} {
		if strings.Contains(string(got), secret) {
			t.Fatalf("new note stage leaked %s: %s", secret, got)
		}
	}
	for _, raw := range []string{
		`{"platform":"zhihu","strategy":"jianshu_new_note_listener_arm"}`,
		`{"strategy":"jianshu_new_note_listener_arm"}`,
		`{"platform":"jianshu","platform_code":"zhihu","strategy":"jianshu_new_note_listener_arm"}`,
		`{"platform":"jianshu","strategy":"jianshu_new_note_private_id"}`,
	} {
		filtered, ok := sanitizeChildLogLine(raw)
		if !ok || strings.Contains(string(filtered), `"strategy"`) {
			t.Fatalf("unbound new note stage accepted: %s", filtered)
		}
	}
}

func TestSanitizeChildLogLineBindsCoverAndBodySubstages(t *testing.T) {
	cover, ok := sanitizeChildLogLine(`{"platform":"baijiahao","strategy":"baijiahao_cover_setfiles_exception","exception_type":"TimeoutError","count":1,"frame_count":2,"path":"/private/cover.png"}`)
	if !ok || !strings.Contains(string(cover), `"strategy":"baijiahao_cover_setfiles_exception"`) || !strings.Contains(string(cover), `"exception_type":"TimeoutError"`) || !strings.Contains(string(cover), `"count":1`) {
		t.Fatalf("safe cover evidence missing: %s", cover)
	}
	if strings.Contains(string(cover), "private") || strings.Contains(string(cover), "frame_count") {
		t.Fatalf("cover evidence leaked unrelated data: %s", cover)
	}
	body, ok := sanitizeChildLogLine(`{"platform":"toutiao","body_write_substage":"image_commit","exception_type":"PlatformDownError","body":"private article"}`)
	if !ok || !strings.Contains(string(body), `"body_write_substage":"image_commit"`) || !strings.Contains(string(body), `"exception_type":"PlatformDownError"`) || strings.Contains(string(body), "private") {
		t.Fatalf("body substage was lost or leaked content: %s", body)
	}
	imageInput, ok := sanitizeChildLogLine(`{"platform":"toutiao","body_write_substage":"image_file_input","exception_type":"PlatformDownError","body":"private article"}`)
	if !ok || !strings.Contains(string(imageInput), `"body_write_substage":"image_file_input"`) || strings.Contains(string(imageInput), "private") {
		t.Fatalf("image input diagnosis was lost or leaked content: %s", imageInput)
	}
	for _, raw := range []string{
		`{"platform":"zhihu","body_write_substage":"image_commit","exception_type":"PlatformDownError"}`,
		`{"platform":"toutiao","platform_code":"zhihu","body_write_substage":"image_commit","exception_type":"PlatformDownError"}`,
		`{"platform":"toutiao","body_write_substage":"private_article","exception_type":"PlatformDownError"}`,
		`{"platform":"zhihu","strategy":"baijiahao_cover_setfiles_exception","count":1,"exception_type":"TimeoutError"}`,
		`{"platform":"baijiahao","strategy":"baijiahao_cover_setfiles_exception","count":101,"exception_type":"PrivateError"}`,
	} {
		got, ok := sanitizeChildLogLine(raw)
		if !ok {
			t.Fatalf("structured child log rejected: %s", raw)
		}
		if strings.Contains(string(got), "body_write_substage") || strings.Contains(string(got), "PrivateError") || strings.Contains(string(got), `"count":101`) || strings.Contains(string(got), `"strategy":"baijiahao_cover_setfiles_exception"`) && strings.Contains(raw, `"platform":"zhihu"`) {
			t.Fatalf("unbound diagnostic escaped: %s", got)
		}
	}
}

func TestSanitizeChildLogLineBindsNewEditorDiagnostics(t *testing.T) {
	for _, raw := range []string{
		`{"platform":"eastmoney","strategy":"eastmoney_body_resolution_1_inspector_rejected_undersized","frame_count":1,"body":"private"}`,
		`{"platform":"zhihu","strategy":"zhihu_body_resolution_initial_inspector_rejected_nested_editable","frame_count":1,"body":"private"}`,
		`{"platform":"zhihu","strategy":"zhihu_body_resolution_reacquire_inspector_eligible_after_failure","count":2,"frame_count":1,"body":"private"}`,
	} {
		got, ok := sanitizeChildLogLine(raw)
		if !ok || !strings.Contains(string(got), `"strategy"`) || strings.Contains(string(got), "private") {
			t.Fatalf("safe editor diagnostic lost or content leaked: %s", got)
		}
	}
	for _, raw := range []string{
		`{"platform":"zhihu","strategy":"zhihu_body_resolution_initial_inspector_rejected_main_body","count":1}`,
		`{"platform":"eastmoney","strategy":"zhihu_body_resolution_initial_inspector_rejected_undersized","count":1}`,
		`{"platform":"zhihu","strategy":"zhihu_body_resolution_reacquire_inspector_eligible_after_failure","count":4}`,
	} {
		got, ok := sanitizeChildLogLine(raw)
		if !ok {
			t.Fatalf("structured log rejected: %s", raw)
		}
		if strings.Contains(raw, `"count":4`) {
			if !strings.Contains(string(got), `"strategy"`) || strings.Contains(string(got), `"count"`) {
				t.Fatalf("out-of-range marker count escaped: %s", got)
			}
			continue
		}
		if strings.Contains(string(got), `"strategy"`) || strings.Contains(string(got), `"count"`) {
			t.Fatalf("unbound diagnostic escaped: %s", got)
		}
	}

	good, ok := sanitizeChildLogLine(`{"platform":"baijiahao","body_write_substage":"ueditor_dispatch_unconfirmed","editor_capability":"getter_only","frame_count":1,"editor_instance_count":2,"editor_body_candidate_count":1,"body":"private"}`)
	if !ok || !strings.Contains(string(good), `"body_write_substage":"ueditor_dispatch_unconfirmed"`) || !strings.Contains(string(good), `"editor_body_candidate_count":1`) || strings.Contains(string(good), "private") {
		t.Fatalf("safe UEditor diagnostic lost or content leaked: %s", good)
	}
	for _, raw := range []string{
		`{"platform":"zhihu","body_write_substage":"ueditor_dispatch_unconfirmed","editor_capability":"getter_only","editor_instance_count":2}`,
		`{"platform":"baijiahao","body_write_substage":"ueditor_dispatch_unconfirmed","editor_capability":"private","editor_instance_count":65,"editor_body_candidate_count":64}`,
	} {
		got, ok := sanitizeChildLogLine(raw)
		if !ok || strings.Contains(string(got), "private") || strings.Contains(string(got), `"editor_instance_count"`) {
			t.Fatalf("invalid UEditor diagnostic escaped: %s", got)
		}
	}
}

func TestSanitizeChildLogLineBindsToutiaoCoverDiagnosis(t *testing.T) {
	good, ok := sanitizeChildLogLine(`{"platform":"toutiao","cover_stage":"no_cover_select","cover_account_signal":"no_strong_signal","exception_type":"TimeoutError","path":"/private/cover.png"}`)
	if !ok || !strings.Contains(string(good), `"cover_stage":"no_cover_select"`) ||
		!strings.Contains(string(good), `"cover_account_signal":"no_strong_signal"`) ||
		!strings.Contains(string(good), `"exception_type":"TimeoutError"`) ||
		strings.Contains(string(good), "private") {
		t.Fatalf("safe cover diagnosis missing or private path leaked: %s", good)
	}
	for _, raw := range []string{
		`{"platform":"zhihu","cover_stage":"no_cover_select","cover_account_signal":"login"}`,
		`{"platform":"toutiao","platform_code":"zhihu","cover_stage":"no_cover_select","cover_account_signal":"login"}`,
		`{"platform":"toutiao","cover_stage":"private_stage","cover_account_signal":"login"}`,
		`{"platform":"toutiao","cover_account_signal":"login"}`,
	} {
		got, ok := sanitizeChildLogLine(raw)
		if !ok || strings.Contains(string(got), `"cover_stage"`) || strings.Contains(string(got), `"cover_account_signal"`) {
			t.Fatalf("unbound cover diagnosis escaped: %s", got)
		}
	}
}

func TestSanitizeChildLogLineBindsSohuSubmitObservation(t *testing.T) {
	good, ok := sanitizeChildLogLine(`{"platform":"sohu","sohu_submit_request":"response_observed","sohu_submit_response":"no_acceptance_evidence","sohu_submit_route":"editor_to_management","sohu_submit_list":"loaded","sohu_submit_error":"none","sohu_submit_classification":"review_pending","url":"https://private.test/?token=secret","response_body":"private article"}`)
	if !ok {
		t.Fatal("structured log rejected")
	}
	for _, label := range []string{
		`"sohu_submit_request":"response_observed"`,
		`"sohu_submit_response":"no_acceptance_evidence"`,
		`"sohu_submit_route":"editor_to_management"`,
		`"sohu_submit_list":"loaded"`,
		`"sohu_submit_error":"none"`,
		`"sohu_submit_classification":"review_pending"`,
	} {
		if !strings.Contains(string(good), label) {
			t.Fatalf("scoped Sohu evidence missing: %s", good)
		}
	}
	if strings.Contains(string(good), "private") || strings.Contains(string(good), "token=secret") {
		t.Fatalf("Sohu evidence leaked content: %s", good)
	}
	observer, ok := sanitizeChildLogLine(`{"platform":"sohu","sohu_submit_error":"observer_error","response_body":"private article"}`)
	if !ok || !strings.Contains(string(observer), `"sohu_submit_error":"observer_error"`) || strings.Contains(string(observer), "private") {
		t.Fatalf("Sohu observer diagnosis not safely retained: %s", observer)
	}
	for _, raw := range []string{
		`{"platform":"zhihu","sohu_submit_list":"loaded"}`,
		`{"platform":"sohu","platform_code":"zhihu","sohu_submit_request":"dispatched"}`,
		`{"platform":"sohu","sohu_submit_response":"private response"}`,
		`{"platform":"sohu","sohu_submit_classification":"private response"}`,
	} {
		got, ok := sanitizeChildLogLine(raw)
		if !ok || strings.Contains(string(got), "sohu_submit_") {
			t.Fatalf("unbound Sohu evidence escaped: %s", got)
		}
	}
}

func TestSanitizeChildLogLineBindsToutiaoPostSubmitObservation(t *testing.T) {
	good, ok := sanitizeChildLogLine(`{"platform":"toutiao","post_submit_request_state":"response_2xx","post_submit_business_state":"unrecognized","post_submit_route":"content_list","post_submit_list_surface":"candidate_cards_visible","post_submit_phase":"confirmation","post_submit_confirmation_state":"clicked","post_submit_receipt_post_id":"present","response_body":"private"}`)
	if !ok {
		t.Fatal("structured log rejected")
	}
	for _, label := range []string{
		`"post_submit_request_state":"response_2xx"`,
		`"post_submit_business_state":"unrecognized"`,
		`"post_submit_route":"content_list"`,
		`"post_submit_list_surface":"candidate_cards_visible"`,
		`"post_submit_phase":"confirmation"`,
		`"post_submit_confirmation_state":"clicked"`,
		`"post_submit_receipt_post_id":"present"`,
	} {
		if !strings.Contains(string(good), label) {
			t.Fatalf("scoped Toutiao evidence missing: %s", good)
		}
	}
	if strings.Contains(string(good), "private") {
		t.Fatalf("Toutiao evidence leaked response body: %s", good)
	}
	for _, raw := range []string{
		`{"platform":"sohu","post_submit_request_state":"response_2xx"}`,
		`{"platform":"toutiao","platform_code":"sohu","post_submit_route":"content_list"}`,
		`{"platform":"toutiao","post_submit_business_state":"private"}`,
		`{"platform":"toutiao","post_submit_phase":"raw phase"}`,
		`{"platform":"toutiao","post_submit_confirmation_state":"raw button text"}`,
		`{"platform":"toutiao","post_submit_receipt_post_id":"123456"}`,
	} {
		got, ok := sanitizeChildLogLine(raw)
		if !ok || strings.Contains(string(got), "post_submit_") {
			t.Fatalf("unbound Toutiao evidence escaped: %s", got)
		}
	}
}
