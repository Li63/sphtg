package pybrowser

import (
	"encoding/json"
	"io"
	"math"
	"strings"
)

// Child-process output crosses from a browser process that handles cookies,
// article bodies and third-party responses into the durable Go log.  Treat it
// as untrusted even when it looks like the JSON emitted by app/logging.py:
// only the structure-only publishing fields below may cross this boundary.
var childLogPlatforms = map[string]struct{}{
	"baijiahao": {}, "bilibili": {}, "csdn": {}, "douyin": {}, "douyin_article": {},
	"eastmoney": {}, "jianshu": {}, "lieju": {}, "netease": {}, "qiehao": {},
	"smzdm": {}, "sohu": {}, "taojianghu": {}, "topnews": {}, "toutiao": {},
	"weixin_mp": {}, "xiaohongshu": {}, "yidian": {}, "zhihu": {}, "tonghuashun": {},
}

var childLogStrategies = map[string]struct{}{
	"ueditor_official": {}, "html_only_paste": {}, "dom_input_html": {},
	"prosemirror_transaction": {}, "insert_html": {}, "draft_state": {},
	"clipboard_html": {}, "ckeditor_set_data": {}, "iframe_model_html": {},
	"native_setter": {}, "plain_text_paste": {}, "insert_text": {},
	"prosemirror_model": {}, "kalamu_dom_input": {}, "quill_api": {},
	"dom_compatible_html": {}, "state_api": {}, "editor_state": {},
	"tinymce_api": {}, "official_editor_api": {}, "iframe_compat": {},
	"dom_range": {}, "tinymce_set_content": {}, "tinymce_insert_html": {},
	"dom_html": {}, "text_plain_paste": {}, "official_model": {},
}

// These labels are emitted only when an editor selector failed. Keep the
// exact selector positions here so a publisher cannot use strategy as a free
// text channel across the child-process log boundary.
var childLogSelectorStrategies = func() map[string]struct{} {
	prefixes := []string{
		"eastmoney_title_0", "eastmoney_title_1",
		"eastmoney_body_0", "eastmoney_body_1", "eastmoney_body_2",
		"zhihu_body_initial", "zhihu_body_reacquire",
	}
	outcomes := []string{"absent", "unique", "ambiguous", "probe_error"}
	allowed := make(map[string]struct{}, len(prefixes)*len(outcomes)+32)
	for _, prefix := range prefixes {
		for _, outcome := range outcomes {
			allowed[prefix+"_"+outcome] = struct{}{}
		}
	}
	resolutionOutcomes := []string{
		"raw_absent", "raw_multiple", "playwright_hidden",
		"prefilter_disabled", "prefilter_unwritable", "inspector_rejected",
		"inspector_eligible_after_failure", "probe_error",
	}
	inspectorGates := []string{
		"detached", "css_hidden", "undersized", "disabled_class",
		"nested_editable", "main_body", "rejected_metadata", "other",
	}
	for index := 0; index < 3; index++ {
		prefix := "eastmoney_body_resolution_" + string(rune('0'+index)) + "_"
		for _, outcome := range resolutionOutcomes {
			allowed[prefix+outcome] = struct{}{}
		}
		for _, gate := range inspectorGates {
			allowed[prefix+"inspector_rejected_"+gate] = struct{}{}
		}
	}
	for _, target := range []string{"initial", "reacquire"} {
		prefix := "zhihu_body_resolution_" + target + "_"
		for _, outcome := range []string{
			"raw_nonunique", "playwright_hidden", "inspector_eligible_after_failure", "probe_error",
		} {
			allowed[prefix+outcome] = struct{}{}
		}
		for _, gate := range inspectorGates {
			if gate != "main_body" {
				allowed[prefix+"inspector_rejected_"+gate] = struct{}{}
			}
		}
	}
	for _, outcome := range []string{"absent", "unique", "multiple", "probe_error"} {
		allowed["eastmoney_body_marker_"+outcome] = struct{}{}
	}
	return allowed
}()

var childLogInitialDraftStrategies = map[string]struct{}{
	"jianshu_initial_writer_shell_empty": {},
	"jianshu_initial_identity_unstable":  {},
	"jianshu_initial_unexpected_route":   {},
	"jianshu_initial_login_redirect":     {},
	"jianshu_initial_captcha":            {},
	"jianshu_initial_account_banned":     {},
	"jianshu_initial_probe_error":        {},
}

var childLogNewNoteStrategies = map[string]struct{}{
	"jianshu_new_note_initial_identity_unconfirmed": {},
	"jianshu_new_note_listener_arm":                 {},
	"jianshu_new_note_click_unconfirmed":            {},
	"jianshu_new_note_receipt_missing":              {},
	"jianshu_new_note_receipt_nonunique":            {},
	"jianshu_new_note_receipt_notebook_mismatch":    {},
	"jianshu_new_note_receipt_http_not_accepted":    {},
	"jianshu_new_note_receipt_invalid":              {},
	"jianshu_new_note_route_mismatch":               {},
	"jianshu_new_note_editor_not_ready":             {},
	"jianshu_new_note_editor_not_blank":             {},
	"jianshu_new_note_editor_reload_failed":         {},
	"jianshu_new_note_editor_unstable":              {},
	"jianshu_new_note_route_probe_error":            {},
}

var childLogCoverStrategies = map[string]struct{}{
	"baijiahao_cover_setfiles_exception": {},
}

var childLogSohuNavigationStrategies = func() map[string]struct{} {
	allowed := make(map[string]struct{})
	for _, target := range []string{"editor", "management"} {
		allowed["sohu_nav_target_"+target] = struct{}{}
	}
	for _, route := range []string{
		"public_home", "creator_editor", "creator_management", "creator_other",
		"passport", "other", "probe_error",
	} {
		allowed["sohu_nav_final_"+route] = struct{}{}
	}
	for _, status := range []string{"none", "2xx", "3xx", "4xx", "5xx", "other", "probe_error"} {
		allowed["sohu_nav_goto_status_"+status] = struct{}{}
	}
	for _, exception := range []string{"none", "timeout", "other"} {
		allowed["sohu_nav_exception_"+exception] = struct{}{}
	}
	return allowed
}()

// Only fixed post-submit route categories may cross from the browser process.
// These observations do not establish that the platform received a post.
var childLogPostSubmitStrategies = map[string]struct{}{
	"bilibili_post_submit_list_status_unverified": {},
	"eastmoney_post_submit_route_content_list":    {},
	"eastmoney_post_submit_route_editor":          {},
	"eastmoney_post_submit_route_login":           {},
	"eastmoney_post_submit_route_other":           {},
	"eastmoney_post_submit_route_probe_error":     {},
	"zhihu_post_submit_route_article":             {},
	"zhihu_post_submit_route_editor":              {},
	"zhihu_post_submit_route_login":               {},
	"zhihu_post_submit_route_other":               {},
	"zhihu_post_submit_route_probe_error":         {},
}

// These labels describe passive observation after an ambiguous final click.
// They carry no response body, URL, request ID or unbounded count.
var childLogSubmitObservationStrategies = map[string]struct{}{
	"csdn_primary_click_exception":         {},
	"csdn_confirmation_click_exception":    {},
	"csdn_post_click_probe_exception":      {},
	"csdn_api_response_timeout":            {},
	"csdn_api_response_unrecognized":       {},
	"smzdm_primary_click_exception":        {},
	"smzdm_primary_click_false":            {},
	"smzdm_confirmation_click_uncertain":   {},
	"smzdm_confirmation_probe_exception":   {},
	"smzdm_api_response_timeout":           {},
	"smzdm_api_response_unrecognized":      {},
	"smzdm_api_request_nonunique":          {},
	"netease_confirmation_click_uncertain": {},
}

var childLogBodyWriteSubstages = map[string]struct{}{
	"body_write": {}, "image_mapping": {}, "image_upload": {},
	"image_focus": {}, "image_toolbar": {}, "image_file_input": {},
	"image_file_dispatch": {}, "image_preview": {},
	"image_commit": {}, "html_paste_prepare": {}, "html_paste_dispatch": {},
	"ueditor_dispatch_unconfirmed": {}, "ueditor_dispatch_exception": {},
}

var childLogEditorCapabilities = map[string]struct{}{
	"ue_missing": {}, "instance_write_ready": {}, "getter_only": {},
	"api_missing": {}, "probe_unavailable": {},
}

var childLogCoverStages = map[string]struct{}{
	"single_not_requested": {}, "single_radio": {}, "single_drawer_open": {},
	"single_file_input": {}, "single_file_dispatch": {}, "single_upload_ack": {},
	"single_drawer_confirm": {}, "single_commit_thumbnail": {},
	"no_cover_select": {}, "no_cover_recheck": {}, "pre_submit_cover": {},
}

var childLogCoverAccountSignals = map[string]struct{}{
	"no_strong_signal": {}, "login": {}, "bind_mobile": {}, "register": {},
	"captcha": {}, "ban": {}, "no_creator": {}, "probe_error": {}, "other": {},
}

var childLogSohuSubmitEnums = map[string]map[string]struct{}{
	"sohu_submit_request": {
		"not_observed": {}, "dispatched": {}, "response_observed": {},
	},
	"sohu_submit_response": {
		"not_observed": {}, "unreadable": {}, "http_failure": {},
		"business_failure": {}, "business_accepted": {}, "no_acceptance_evidence": {},
	},
	"sohu_submit_route": {
		"editor_stayed": {}, "editor_to_management": {},
		"editor_to_other": {}, "start_not_editor": {},
	},
	"sohu_submit_list": {
		"not_checked": {}, "loaded": {}, "not_loaded": {}, "probe_error": {},
	},
	"sohu_submit_error": {
		"none": {}, "publish_response": {}, "scoped_ui": {}, "platform_text": {}, "observer_error": {},
	},
	"sohu_submit_classification": {
		"not_checked": {}, "verified": {}, "review_pending": {},
		"article_binding_unverified": {}, "management_preconditions_unverified": {},
		"management_identity_malformed": {}, "management_identity_missing": {},
		"parent_identity_invalid": {}, "child_name_mismatch": {},
		"parent_subject_mismatch": {}, "row_not_unique": {},
		"child_id_mismatch": {}, "probe_error": {},
	},
}

var childLogToutiaoPostSubmitEnums = map[string]map[string]struct{}{
	"post_submit_request_state": {
		"none": {}, "sent_no_response": {}, "response_2xx": {},
		"response_non2xx": {}, "request_failed": {}, "request_aborted": {},
		"multiple_requests": {},
	},
	"post_submit_business_state": {
		"none": {}, "accepted": {}, "rejected": {}, "unrecognized": {},
		"read_failed": {}, "http_failure": {}, "multiple_requests": {},
	},
	"post_submit_route": {
		"editor": {}, "content_list": {}, "other": {}, "probe_error": {},
	},
	"post_submit_list_surface": {
		"not_applicable": {}, "loading": {}, "candidate_cards_visible": {},
		"no_candidate_cards": {}, "probe_error": {},
	},
	"post_submit_phase": {
		"none": {}, "preview": {}, "confirmation": {}, "unavailable": {},
	},
	"post_submit_confirmation_state": {
		"not_attempted": {}, "not_seen": {}, "unique": {}, "clicked": {},
		"ambiguous": {}, "changed_after_checkpoint": {}, "click_unknown": {},
		"probe_error": {}, "unavailable": {},
	},
	"post_submit_receipt_post_id": {
		"none": {}, "present": {}, "missing": {}, "invalid": {}, "unavailable": {},
	},
}

var childLogJianshuEditorEnums = map[string]map[string]struct{}{
	"jianshu_document": {
		"loading": {}, "interactive": {}, "complete": {}, "unknown": {},
	},
	"jianshu_editor": {
		"placeholder_candidate": {}, "title_nonempty": {}, "body_nonempty": {},
		"media_present": {}, "blank": {}, "not_ready": {}, "unknown": {},
	},
	"jianshu_route": {
		"receipt_note": {}, "prior_note": {}, "other_note": {},
		"not_note": {}, "unobserved": {},
	},
	"jianshu_initial_pattern": {
		"writer_shell_only": {}, "old_note_after_shell": {},
		"note_identity_changed": {}, "other_route": {}, "unobserved": {},
	},
}

var childLogDiagnosticExceptionTypes = map[string]struct{}{
	"Exception": {}, "OtherError": {}, "Error": {}, "TimeoutError": {},
	"TargetClosedError": {}, "FileNotFoundError": {}, "PermissionError": {},
	"OSError": {}, "ValueError": {}, "RuntimeError": {},
	"PlatformDownError": {}, "UnknownError": {}, "TypeError": {},
}

var childLogControls = map[string]struct{}{
	"body_editor": {}, "title_control": {}, "media_control": {}, "tag_control": {},
	"declaration_control": {}, "submit_control": {}, "authentication": {}, "generic_control": {},
}

var childLogEnum = map[string]map[string]struct{}{
	"failure_phase": {
		"navigation": {}, "validation": {}, "authentication": {}, "rate_limit": {},
		"title": {}, "body": {}, "body_write": {}, "media": {}, "declaration": {},
		"pre_submit": {}, "result_verification": {},
	},
	"error_code": {
		"login_required": {}, "captcha": {}, "rate_limit": {}, "content_rejected": {},
		"account_banned": {}, "platform_down": {}, "unsupported": {}, "unknown": {},
		"format_repair_exhausted": {}, "submit_result_unknown": {}, "cert_unverified": {},
	},
	"retry_safety": {
		"safe_before_submit": {}, "manual_action_required": {}, "outcome_unknown": {},
	},
	"submit_state": {
		"none": {}, "final_submit_started": {}, "final_submit_continuation": {},
		"final_submit_continuation_end": {},
	},
	"capability": {"rich": {}, "rich_degraded": {}, "plain": {}},
}

var childLogStructureKeys = map[string]struct{}{
	"text_length": {}, "paragraph": {}, "paragraphs": {}, "heading": {}, "headings": {},
	"h1": {}, "h2": {}, "h3": {}, "h4": {}, "h5": {}, "h6": {}, "bold": {},
	"code": {}, "italic": {}, "list": {}, "lists": {}, "list_item": {}, "list_items": {},
	"blockquote": {}, "blockquotes": {}, "table": {}, "tables": {}, "link": {},
	"links": {}, "image": {}, "images": {},
}

func sanitizeChildLogLine(raw string) ([]byte, bool) {
	var input map[string]any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&input); err != nil {
		return nil, false
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, false
	}
	out := sanitizeChildLogFields(input, false)
	encoded, err := json.Marshal(out)
	return encoded, err == nil
}

func sanitizeChildLogFields(input map[string]any, nested bool) map[string]any {
	out := make(map[string]any)
	for key, value := range input {
		switch key {
		case "record", "record_id", "publish_record_id":
			if n, ok := childLogNonnegativeInt(value, 1<<62); ok {
				out[key] = n
			}
		case "platform", "platform_code":
			if token, ok := childLogStringEnum(value, childLogPlatforms); ok {
				out[key] = token
			}
		case "phase", "failure_phase":
			if token, ok := childLogStringEnum(value, childLogEnum["failure_phase"]); ok {
				out[key] = token
			}
		case "code", "error_code":
			if token, ok := childLogStringEnum(value, childLogEnum["error_code"]); ok {
				out[key] = token
			}
		case "retry_safety":
			if token, ok := childLogStringEnum(value, childLogEnum["retry_safety"]); ok {
				out[key] = token
			}
		case "checkpoint", "submit_state":
			if token, ok := childLogStringEnum(value, childLogEnum["submit_state"]); ok {
				out[key] = token
			}
		case "capability":
			if token, ok := childLogStringEnum(value, childLogEnum["capability"]); ok {
				out[key] = token
			}
		case "strategy":
			if token, ok := childLogStringEnum(value, childLogStrategies); ok {
				out[key] = token
			} else if token, ok := childLogStringEnum(value, childLogSelectorStrategies); ok {
				out[key] = token
			} else if token, ok := childLogStringEnum(value, childLogInitialDraftStrategies); ok {
				out[key] = token
			} else if token, ok := childLogStringEnum(value, childLogNewNoteStrategies); ok {
				out[key] = token
			} else if token, ok := childLogStringEnum(value, childLogCoverStrategies); ok {
				out[key] = token
			} else if token, ok := childLogStringEnum(value, childLogSohuNavigationStrategies); ok {
				out[key] = token
			} else if token, ok := childLogStringEnum(value, childLogPostSubmitStrategies); ok {
				out[key] = token
			} else if token, ok := childLogStringEnum(value, childLogSubmitObservationStrategies); ok {
				out[key] = token
			}
		case "body_write_substage":
			if token, ok := childLogStringEnum(value, childLogBodyWriteSubstages); ok {
				out[key] = token
			}
		case "editor_capability":
			if token, ok := childLogStringEnum(value, childLogEditorCapabilities); ok {
				out[key] = token
			}
		case "cover_stage":
			if token, ok := childLogStringEnum(value, childLogCoverStages); ok {
				out[key] = token
			}
		case "cover_account_signal":
			if token, ok := childLogStringEnum(value, childLogCoverAccountSignals); ok {
				out[key] = token
			}
		case "sohu_submit_request", "sohu_submit_response", "sohu_submit_route", "sohu_submit_list", "sohu_submit_error", "sohu_submit_classification":
			if token, ok := childLogStringEnum(value, childLogSohuSubmitEnums[key]); ok {
				out[key] = token
			}
		case "post_submit_request_state", "post_submit_business_state", "post_submit_route", "post_submit_list_surface",
			"post_submit_phase", "post_submit_confirmation_state", "post_submit_receipt_post_id":
			if token, ok := childLogStringEnum(value, childLogToutiaoPostSubmitEnums[key]); ok {
				out[key] = token
			}
		case "jianshu_document", "jianshu_editor", "jianshu_route", "jianshu_initial_pattern":
			if token, ok := childLogStringEnum(value, childLogJianshuEditorEnums[key]); ok {
				out[key] = token
			}
		case "jianshu_resource_count", "jianshu_route_changes":
			if !nested {
				if n, ok := childLogNonnegativeInt(value, 3); ok {
					out[key] = n
				}
			}
		case "exception_type", "error_type":
			if token, ok := value.(string); ok && hasChildDiagnosticExceptionType(token) {
				out["exception_type"] = token
			}
		case "count", "frame_count", "editor_instance_count", "editor_body_candidate_count":
			if !nested {
				if n, ok := childLogNonnegativeInt(value, 1000); ok {
					out[key] = n
				}
			}
		case "failure_fingerprint":
			if token, ok := value.(string); ok && validChildFailureFingerprint(token) {
				out[key] = token
			}
		case "checkpointed", "final_submit_started", "format_preserved", "draft_reloaded":
			if flag, ok := value.(bool); ok {
				out[key] = flag
			}
		case "text_coverage":
			if number, ok := childLogFloat(value); ok && number >= 0 && number <= 1 {
				out[key] = number
			}
		case "expected_structure", "actual_structure":
			if counts, ok := value.(map[string]any); ok {
				out[key] = sanitizeChildStructure(counts)
			}
		case "format_validation":
			if !nested {
				if validation, ok := value.(map[string]any); ok {
					filtered := sanitizeChildLogFields(validation, true)
					allowed := map[string]struct{}{
						"strategy": {}, "capability": {}, "expected_structure": {},
						"actual_structure": {}, "text_coverage": {},
						"format_preserved": {}, "draft_reloaded": {},
					}
					for nestedKey := range filtered {
						if _, keep := allowed[nestedKey]; !keep {
							delete(filtered, nestedKey)
						}
					}
					out[key] = filtered
				}
			}
		}
	}
	if strategy, ok := out["strategy"].(string); ok {
		_, selector := childLogSelectorStrategies[strategy]
		_, initialDraft := childLogInitialDraftStrategies[strategy]
		_, newNote := childLogNewNoteStrategies[strategy]
		_, cover := childLogCoverStrategies[strategy]
		_, sohuNavigation := childLogSohuNavigationStrategies[strategy]
		_, postSubmit := childLogPostSubmitStrategies[strategy]
		_, submitObservation := childLogSubmitObservationStrategies[strategy]
		if (selector || initialDraft || newNote || cover || sohuNavigation || postSubmit || submitObservation) && !validChildDiagnosticLogContext(out, strategy) {
			delete(out, "strategy")
		}
	}
	if substage, ok := out["body_write_substage"].(string); ok {
		baijia := strings.HasPrefix(substage, "ueditor_dispatch_")
		if (baijia && !validChildLogPlatform(out, "baijiahao")) ||
			(!baijia && !validChildLogPlatform(out, "toutiao")) {
			delete(out, "body_write_substage")
		}
	}
	if substage, ok := out["body_write_substage"].(string); !ok || !strings.HasPrefix(substage, "ueditor_dispatch_") {
		delete(out, "editor_capability")
		delete(out, "editor_instance_count")
		delete(out, "editor_body_candidate_count")
	} else {
		for _, key := range []string{"frame_count", "editor_instance_count", "editor_body_candidate_count"} {
			if count, ok := out[key].(int64); ok && count > 64 {
				delete(out, key)
			}
		}
	}
	if _, ok := out["cover_stage"].(string); !ok || !validChildLogPlatform(out, "toutiao") {
		delete(out, "cover_stage")
		delete(out, "cover_account_signal")
	}
	if !validChildLogPlatform(out, "sohu") {
		for key := range childLogSohuSubmitEnums {
			delete(out, key)
		}
	}
	if !validChildLogPlatform(out, "toutiao") {
		for key := range childLogToutiaoPostSubmitEnums {
			delete(out, key)
		}
	}
	jianshuStrategy, _ := out["strategy"].(string)
	_, jianshuInitial := childLogInitialDraftStrategies[jianshuStrategy]
	_, jianshuNewNote := childLogNewNoteStrategies[jianshuStrategy]
	if !validChildLogPlatform(out, "jianshu") || (!jianshuInitial && !jianshuNewNote) {
		for key := range childLogJianshuEditorEnums {
			delete(out, key)
		}
		delete(out, "jianshu_resource_count")
		delete(out, "jianshu_route_changes")
	} else if jianshuInitial {
		delete(out, "jianshu_editor")
		delete(out, "jianshu_route")
	} else {
		delete(out, "jianshu_initial_pattern")
	}
	strategy, hasStrategy := out["strategy"].(string)
	_, cover := childLogCoverStrategies[strategy]
	_, bodyWrite := out["body_write_substage"]
	_, coverStage := out["cover_stage"]
	if (!hasStrategy || !cover) && !bodyWrite && !coverStage {
		delete(out, "exception_type")
	}
	baijiaBodyWrite := false
	if substage, ok := out["body_write_substage"].(string); ok {
		baijiaBodyWrite = strings.HasPrefix(substage, "ueditor_dispatch_")
	}
	if strategy, ok := out["strategy"].(string); (!ok || !validChildDiagnosticLogContext(out, strategy)) && !baijiaBodyWrite {
		delete(out, "count")
		delete(out, "frame_count")
	} else if baijiaBodyWrite {
		delete(out, "count")
	} else if _, initialDraft := childLogInitialDraftStrategies[strategy]; initialDraft {
		delete(out, "frame_count")
		if count, ok := out["count"].(int64); ok && count > 3 {
			delete(out, "count")
		}
	} else if _, newNote := childLogNewNoteStrategies[strategy]; newNote {
		delete(out, "count")
		delete(out, "frame_count")
	} else if _, cover := childLogCoverStrategies[strategy]; cover {
		delete(out, "frame_count")
		if count, ok := out["count"].(int64); ok && count > 100 {
			delete(out, "count")
		}
	} else if _, sohuNavigation := childLogSohuNavigationStrategies[strategy]; sohuNavigation {
		delete(out, "count")
		delete(out, "frame_count")
	} else if _, postSubmit := childLogPostSubmitStrategies[strategy]; postSubmit {
		delete(out, "frame_count")
		if strategy != "eastmoney_post_submit_route_content_list" {
			delete(out, "count")
		} else if count, ok := out["count"].(int64); ok && count > 3 {
			delete(out, "count")
		}
	} else if _, submitObservation := childLogSubmitObservationStrategies[strategy]; submitObservation {
		delete(out, "count")
		delete(out, "frame_count")
	} else if strings.HasPrefix(strategy, "zhihu_body_resolution_") {
		if count, ok := out["count"].(int64); ok && count > 3 {
			delete(out, "count")
		}
	}
	return out
}

func validChildDiagnosticLogContext(fields map[string]any, strategy string) bool {
	platform, hasPlatform := fields["platform"].(string)
	code, hasCode := fields["platform_code"].(string)
	if hasPlatform && hasCode && platform != code {
		return false
	}
	if !hasPlatform {
		platform = code
	}
	if _, ok := childLogSelectorStrategies[strategy]; ok {
		return (platform == "eastmoney" && strings.HasPrefix(strategy, "eastmoney_")) ||
			(platform == "zhihu" && strings.HasPrefix(strategy, "zhihu_"))
	}
	if _, ok := childLogInitialDraftStrategies[strategy]; ok {
		return platform == "jianshu"
	}
	if _, ok := childLogNewNoteStrategies[strategy]; ok {
		return platform == "jianshu"
	}
	if _, ok := childLogCoverStrategies[strategy]; ok {
		return platform == "baijiahao"
	}
	if _, ok := childLogSohuNavigationStrategies[strategy]; ok {
		return platform == "sohu"
	}
	if _, ok := childLogPostSubmitStrategies[strategy]; ok {
		return (platform == "bilibili" && strategy == "bilibili_post_submit_list_status_unverified") ||
			(platform == "eastmoney" && strings.HasPrefix(strategy, "eastmoney_post_submit_route_")) ||
			(platform == "zhihu" && strings.HasPrefix(strategy, "zhihu_post_submit_route_"))
	}
	if _, ok := childLogSubmitObservationStrategies[strategy]; ok {
		return (platform == "csdn" && strings.HasPrefix(strategy, "csdn_")) ||
			(platform == "smzdm" && strings.HasPrefix(strategy, "smzdm_")) ||
			(platform == "netease" && strategy == "netease_confirmation_click_uncertain")
	}
	return false
}

func validChildLogPlatform(fields map[string]any, expected string) bool {
	platform, hasPlatform := fields["platform"].(string)
	code, hasCode := fields["platform_code"].(string)
	if hasPlatform && hasCode && platform != code {
		return false
	}
	return (hasPlatform && platform == expected) || (hasCode && code == expected)
}

func sanitizeChildStructure(input map[string]any) map[string]int64 {
	out := make(map[string]int64)
	for key, value := range input {
		if _, ok := childLogStructureKeys[key]; !ok {
			continue
		}
		if n, ok := childLogNonnegativeInt(value, 100_000_000); ok {
			out[key] = n
		}
	}
	return out
}

func childLogStringEnum(value any, allowed map[string]struct{}) (string, bool) {
	token, ok := value.(string)
	if !ok {
		return "", false
	}
	token = strings.TrimSpace(strings.ToLower(token))
	_, ok = allowed[token]
	return token, ok
}

func hasChildDiagnosticExceptionType(token string) bool {
	_, ok := childLogDiagnosticExceptionTypes[token]
	return ok
}

func childLogNonnegativeInt(value any, max int64) (int64, bool) {
	valueNumber, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	n, err := valueNumber.Int64()
	return n, err == nil && n >= 0 && n <= max
}

func childLogFloat(value any) (float64, bool) {
	valueNumber, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	n, err := valueNumber.Float64()
	return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
}

func validChildFailureFingerprint(value string) bool {
	parts := strings.Split(strings.TrimSpace(strings.ToLower(value)), ":")
	if len(parts) != 4 {
		return false
	}
	if _, ok := childLogPlatforms[parts[0]]; !ok {
		return false
	}
	if _, ok := childLogEnum["failure_phase"][parts[1]]; !ok {
		return false
	}
	if _, ok := childLogEnum["error_code"][parts[2]]; !ok {
		return false
	}
	_, ok := childLogControls[parts[3]]
	return ok
}
