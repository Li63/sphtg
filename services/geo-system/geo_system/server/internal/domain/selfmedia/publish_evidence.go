package selfmedia

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

const maxFormatStructureCount = 10_000_000

var baijiaPostSubmitRoutes = map[string]struct{}{
	"editor": {}, "clue": {}, "content_list": {}, "article": {},
	"other_baijia": {}, "other": {}, "probe_error": {}, "unavailable": {},
}

var baijiaPostSubmitRequestStates = map[string]struct{}{
	"none": {}, "sent_no_response": {}, "multiple_requests": {},
	"response_non2xx": {}, "response_2xx": {}, "request_aborted": {},
	"request_failed": {}, "unavailable": {},
}

var baijiaPostSubmitBusinessStates = map[string]struct{}{
	"none": {}, "multiple_requests": {}, "http_failure": {}, "read_failed": {},
	"unrecognized": {}, "accepted": {}, "rejected": {}, "unavailable": {},
}

var baijiaPostSubmitArticleLinks = map[string]struct{}{
	"absent": {}, "matched": {}, "mismatch": {}, "multiple": {},
	"probe_error": {}, "unavailable": {},
}

var baijiaPostSubmitStatusMarkers = map[string]struct{}{
	"published": {}, "reviewing": {}, "rejected": {}, "none": {},
	"multiple": {}, "probe_error": {}, "unavailable": {},
}

// Persist only platform-specific fixed post-submit labels. These labels never
// change an unknown outcome or weaken its final-submit protection.
func validatedPostSubmitDiagnostic(platformCode string, source *platform.PublishPostSubmitDiagnostic) *postSubmitDiagnostic {
	if source == nil {
		return nil
	}
	hasShared := source.RequestState != "" || source.BusinessState != "" || source.Route != "" ||
		source.ListSurface != "" || source.SubmitPhase != "" ||
		source.ConfirmationState != "" || source.ReceiptPostID != ""
	hasSohu := source.SohuResult != ""
	hasBaijia := source.BaijiaRoute != "" || source.BaijiaRequestState != "" ||
		source.BaijiaBusinessState != "" || source.BaijiaArticleLink != "" ||
		source.BaijiaStatusMarker != ""
	if platformCode == "sohu" {
		if hasShared || hasBaijia {
			return nil
		}
		switch source.SohuResult {
		case "review_pending", "published", "mismatch", "unavailable":
			return &postSubmitDiagnostic{SohuResult: source.SohuResult}
		default:
			return nil
		}
	}
	if platformCode == "baijiahao" {
		if hasShared || hasSohu {
			return nil
		}
		if _, ok := baijiaPostSubmitRoutes[source.BaijiaRoute]; !ok {
			return nil
		}
		if _, ok := baijiaPostSubmitRequestStates[source.BaijiaRequestState]; !ok {
			return nil
		}
		if _, ok := baijiaPostSubmitBusinessStates[source.BaijiaBusinessState]; !ok {
			return nil
		}
		if _, ok := baijiaPostSubmitArticleLinks[source.BaijiaArticleLink]; !ok {
			return nil
		}
		if _, ok := baijiaPostSubmitStatusMarkers[source.BaijiaStatusMarker]; !ok {
			return nil
		}
		return &postSubmitDiagnostic{
			BaijiaRoute:         source.BaijiaRoute,
			BaijiaRequestState:  source.BaijiaRequestState,
			BaijiaBusinessState: source.BaijiaBusinessState,
			BaijiaArticleLink:   source.BaijiaArticleLink,
			BaijiaStatusMarker:  source.BaijiaStatusMarker,
		}
	}
	if (platformCode != "toutiao" && platformCode != "bilibili") || hasSohu || hasBaijia {
		return nil
	}
	values := map[string]string{
		"postSubmitRequestState":      source.RequestState,
		"postSubmitBusinessState":     source.BusinessState,
		"postSubmitRoute":             source.Route,
		"postSubmitListSurface":       source.ListSurface,
		"postSubmitPhase":             source.SubmitPhase,
		"postSubmitConfirmationState": source.ConfirmationState,
		"postSubmitReceiptPostID":     source.ReceiptPostID,
	}
	for key, value := range values {
		if !desktopPostSubmitDiagnosticValues[key][value] {
			return nil
		}
	}
	return &postSubmitDiagnostic{
		RequestState: source.RequestState, BusinessState: source.BusinessState,
		Route: source.Route, ListSurface: source.ListSurface,
		SubmitPhase: source.SubmitPhase, ConfirmationState: source.ConfirmationState,
		ReceiptPostID: source.ReceiptPostID,
	}
}

type platformFormatContract struct {
	capability string
	strategies map[string]struct{}
}

func formatContract(capability string, strategies ...string) platformFormatContract {
	allowed := make(map[string]struct{}, len(strategies))
	for _, strategy := range strategies {
		allowed[strategy] = struct{}{}
	}
	return platformFormatContract{capability: capability, strategies: allowed}
}

var platformFormatContracts = map[string]platformFormatContract{
	"baijiahao":      formatContract("rich", "ueditor_official", "trusted_html_paste", "html_only_paste", "dom_input_html"),
	"toutiao":        formatContract("rich", "prosemirror_transaction", "html_only_paste", "insert_html"),
	"zhihu":          formatContract("rich", "draft_state", "clipboard_html", "insert_html"),
	"csdn":           formatContract("rich", "ckeditor_set_data", "iframe_model_html", "insert_html"),
	"weixin_mp":      formatContract("rich", "clipboard_html", "insert_html", "dom_input_html"),
	"xiaohongshu":    formatContract("plain", "native_setter", "plain_text_paste", "insert_text"),
	"smzdm":          formatContract("rich", "clipboard_html", "insert_html", "dom_input_html"),
	"qiehao":         formatContract("rich", "prosemirror_model", "html_only_paste", "insert_html"),
	"douyin":         formatContract("plain", "native_setter", "plain_text_paste", "insert_text"),
	"douyin_article": formatContract("rich", "prosemirror_transaction", "html_only_paste", "insert_html"),
	"jianshu":        formatContract("rich_degraded", "kalamu_dom_input", "html_only_paste", "insert_html"),
	"sohu":           formatContract("rich_degraded", "html_only_paste"),
	"netease":        formatContract("rich_degraded", "state_api", "clipboard_html", "insert_html"),
	"bilibili":       formatContract("rich", "editor_state", "clipboard_html", "insert_html"),
	"taojianghu":     formatContract("rich", "tinymce_api", "official_editor_api", "iframe_compat"),
	"eastmoney":      formatContract("rich", "clipboard_html", "insert_html", "dom_range"),
	"topnews":        formatContract("rich", "tinymce_set_content", "tinymce_insert_html", "dom_html"),
	"lieju":          formatContract("plain", "native_setter", "text_plain_paste", "insert_text"),
	"yidian":         formatContract("rich", "official_model", "insert_html", "dom_range"),
	"tonghuashun":    formatContract("rich", "insert_html", "clipboard_html", "dom_range"),
}

var formatStructureCountKeys = map[string]struct{}{
	"text_length": {}, "heading": {}, "paragraph": {}, "bold": {},
	"list_item": {}, "blockquote": {}, "table": {}, "image": {},
	"link": {}, "code": {}, "italic": {},
}

var preSubmitStages = map[string]struct{}{
	"editor_prepare": {}, "editor_navigation": {}, "title_input": {}, "cover_media": {},
	"body_editor": {}, "body_media": {}, "post_body_fields": {},
	"publish_control": {}, "body_write": {}, "draft_save": {},
	"draft_reload": {}, "body_verified": {},
}

var sohuNavigationRoutes = map[string]struct{}{
	"unobserved": {}, "public_home": {}, "creator_editor": {},
	"creator_management": {}, "creator_other": {}, "passport": {},
	"other": {}, "probe_error": {},
}

var sohuNavigationStatuses = map[string]struct{}{
	"unobserved": {}, "none": {}, "2xx": {}, "3xx": {},
	"4xx": {}, "5xx": {}, "other": {}, "probe_error": {},
}

var sohuRootStates = map[string]struct{}{
	"unobserved": {}, "no_body": {}, "empty_body": {}, "root_empty": {},
	"root_mounted": {}, "body_mounted": {}, "probe_error": {},
}

var sohuEditorBuckets = map[string]struct{}{
	"unobserved": {}, "0": {}, "1": {}, "2_plus": {}, "probe_error": {},
}

var sohuMatrixStates = map[string]struct{}{
	"unobserved": {}, "not_seen": {}, "seen_empty": {},
	"seen_ambiguous": {}, "target_missing": {},
	"selected_unconfirmed": {}, "confirmed": {}, "probe_error": {},
}

var failureSubstages = map[string]struct{}{
	"sohu_body_readback": {}, "sohu_summary_unverified": {}, "sohu_declaration_unverified": {}, "sohu_cover_replacement_unverified": {},
	"sohu_identity_route": {}, "sohu_identity_visible": {}, "sohu_identity_subject": {},
	"sohu_identity_subject_missing": {}, "sohu_identity_subject_malformed": {},
	"sohu_identity_subject_invalid_id": {}, "sohu_identity_subject_invalid_name": {},
	"sohu_identity_subject_name_mismatch": {}, "sohu_identity_subject_eval_error": {},
	"sohu_identity_recovery_nonblank": {},
	"sohu_identity_target":            {}, "sohu_identity_target_missing": {},
	"sohu_identity_target_invalid": {}, "sohu_identity_target_conflict": {},
	"sohu_identity_hash": {}, "sohu_title_locator": {},
	"sohu_title_readback": {},
	"public_home":         {}, "login_challenge": {}, "account_selection": {},
	"editor_load_timeout": {}, "title_control_missing": {},
	"title_input_unconfirmed": {}, "new_note_nonempty": {}, "editor_rebuilt": {},
	"image_toolbar_missing": {}, "image_upload_timeout": {},
	"image_source_temporary": {}, "image_identity_unconfirmed": {},
	"image_toolbar_ambiguous": {}, "image_toolbar_unavailable": {},
	"media_write_unconfirmed": {}, "publish_control_missing": {},
	"zhihu_blank_probe": {}, "zhihu_draft_clear_select": {},
	"zhihu_draft_clear_delete": {}, "zhihu_draft_clear_verify": {},
	"jianshu_initial_identity": {}, "jianshu_receipt_unbound": {},
	"jianshu_route_mismatch": {}, "jianshu_editor_unready": {}, "jianshu_editor_nonempty": {},
	"baijia_blank_root": {}, "baijia_reload_navigation": {}, "baijia_title_missing": {},
	"baijia_route_unconfirmed":         {},
	"baijia_editor_layout_unconfirmed": {},
	"baijia_body_source_empty":         {}, "baijia_body_render_unconfirmed": {},
	"baijia_body_image_rewrite_unconfirmed":        {},
	"baijia_body_clipboard_dispatch_unconfirmed":   {},
	"baijia_body_clipboard_focus_unconfirmed":      {},
	"baijia_body_clipboard_permission_unconfirmed": {},
	"baijia_body_clipboard_write_unconfirmed":      {},
	"baijia_body_clipboard_key_unconfirmed":        {},
	"baijia_body_clipboard_event_unconfirmed":      {},
	"baijia_body_ueditor_dispatch_unconfirmed":     {},
	"baijia_body_model_unavailable":                {},
	"baijia_body_model_wait_timeout":               {},
	"baijia_model_frame_ambiguous":                 {},
	"baijia_model_body_ambiguous":                  {},
	"baijia_model_probe_unavailable":               {},
	"baijia_model_ue_missing":                      {},
	"baijia_model_v2_absent_all_stages":            {},
	"baijia_model_v2_absent_after_title":           {},
	"baijia_model_v2_absent_after_refresh":         {},
	"baijia_model_v2_absent_after_cover":           {},
	"baijia_model_v2_absent_before_body":           {},
	"baijia_model_lifecycle_unconfirmed":           {},
	"baijia_model_child_v2_only":                   {},
	"baijia_model_parent_v2_late":                  {},
	"baijia_model_child_probe_unavailable":         {},
	"baijia_model_api_missing":                     {},
	"baijia_model_legacy_only":                     {},
	"baijia_model_v2_unbound":                      {},
	"baijia_body_clipboard_unapproved":             {},
	"baijia_body_save_unconfirmed":                 {},
	"baijia_body_server_save_contract_unconfirmed": {},
	"baijia_body_server_cover_mismatch":            {},
	"baijia_body_server_cover_unverified":          {},
	"baijia_subject_observer_missing":              {}, "baijia_subject_evidence_missing": {},
	"baijia_subject_mismatch":             {},
	"baijia_subject_settings_unconfirmed": {}, "baijia_subject_author_changed": {}, "baijia_subject_editor_author_unconfirmed": {},
	"baijia_subject_editor_author_initial_request_missing": {}, "baijia_subject_editor_author_initial_response_missing": {},
	"baijia_subject_editor_author_initial_response_unbound": {}, "baijia_subject_editor_author_initial_response_rejected": {},
	"baijia_subject_editor_author_initial_route_changed": {}, "baijia_subject_editor_author_initial_unconfirmed": {},
	"baijia_subject_editor_author_settings_name_mismatch": {}, "baijia_subject_editor_author_settings_author_changed": {},
	"baijia_subject_editor_author_settings_route_changed": {}, "baijia_subject_editor_author_settings_lost": {},
	"baijia_subject_editor_author_settings_unconfirmed":    {},
	"baijia_subject_editor_author_refresh_request_missing": {}, "baijia_subject_editor_author_refresh_response_missing": {},
	"baijia_subject_editor_author_refresh_response_unbound": {}, "baijia_subject_editor_author_refresh_response_rejected": {},
	"baijia_subject_editor_author_refresh_name_mismatch": {}, "baijia_subject_editor_author_refresh_route_changed": {},
	"baijia_subject_editor_author_refresh_unconfirmed": {},
	"baijia_subject_prewrite_required":                 {}, "baijia_subject_editor_refresh_failed": {}, "baijia_subject_binding_unacknowledged": {},
	"baijia_subject_settings_route_unconfirmed": {}, "baijia_subject_settings_route_changed": {}, "baijia_subject_settings_profile_missing": {}, "baijia_subject_settings_profile_invalid": {}, "baijia_subject_settings_dom_unconfirmed": {}, "baijia_subject_settings_author_mismatch": {}, "baijia_subject_settings_unavailable": {},
	"baijia_subject_request_missing": {}, "baijia_subject_response_missing": {},
	"baijia_subject_response_invalid": {}, "baijia_subject_name_mismatch": {},
	"baijia_subject_response_http_invalid": {}, "baijia_subject_response_unreadable": {},
	"baijia_subject_response_author_missing": {}, "baijia_subject_response_uid_route_changed": {},
	"baijia_subject_response_uid_corp_mode": {}, "baijia_subject_response_uid_mode_other": {},
	"baijia_subject_response_uid_missing": {}, "baijia_subject_response_uid_type": {},
	"baijia_subject_response_uid_shape": {}, "baijia_subject_response_uid_unconfirmed": {},
	"baijia_subject_uid_missing_probe_unavailable":                        {},
	"baijia_subject_uid_missing_auth_absent":                              {},
	"baijia_subject_response_uid_missing_auth_absent":                     {},
	"baijia_subject_response_profile_route_changed":                       {},
	"baijia_subject_response_profile_editor_ambiguous":                    {},
	"baijia_subject_response_profile_page_mismatch":                       {},
	"baijia_subject_response_profile_missing":                             {},
	"baijia_subject_response_profile_author_changed":                      {},
	"baijia_subject_response_profile_author_mismatch":                     {},
	"baijia_subject_response_profile_author_mismatch_candidate_missing":   {},
	"baijia_subject_response_profile_author_mismatch_candidate_ambiguous": {},
	"baijia_subject_response_profile_author_mismatch_candidate_type":      {},
	"baijia_subject_response_profile_author_mismatch_candidate_shape":     {},
	"baijia_subject_response_profile_author_mismatch_candidate_changed":   {},
	"baijia_subject_response_profile_author_mismatch_candidate_single":    {},
	"baijia_subject_response_profile_author_mismatch_candidate_stable":    {},
	"baijia_subject_response_profile_candidate_missing":                   {},
	"baijia_subject_response_profile_candidate_ambiguous":                 {},
	"baijia_subject_response_profile_candidate_type":                      {},
	"baijia_subject_response_profile_candidate_shape":                     {},
	"baijia_subject_response_profile_candidate_changed":                   {},
	"baijia_subject_response_profile_candidate_single_user_id":            {},
	"baijia_subject_response_profile_candidate_single_uid":                {},
	"baijia_subject_response_profile_candidate_single_id":                 {},
	"baijia_subject_response_profile_candidate_single_nested_user_id":     {},
	"baijia_subject_response_profile_candidate_single_nested_uid":         {},
	"baijia_subject_response_profile_candidate_single_nested_id":          {},
	"baijia_subject_response_profile_candidate_stable_user_id":            {},
	"baijia_subject_response_profile_candidate_stable_uid":                {},
	"baijia_subject_response_profile_candidate_stable_id":                 {},
	"baijia_subject_response_profile_candidate_stable_nested_user_id":     {},
	"baijia_subject_response_profile_candidate_stable_nested_uid":         {},
	"baijia_subject_response_profile_candidate_stable_nested_id":          {},
	"baijia_subject_uid_missing_probe_invalid":                            {},
	"baijia_subject_uid_missing_probe_rejected":                           {},
	"baijia_subject_route_unconfirmed":                                    {}, "baijia_subject_account_mode_unconfirmed": {},
	"baijia_subject_account_mode_corp": {}, "baijia_subject_account_mode_missing": {},
	"baijia_subject_account_mode_other": {},
	"baijia_subject_uid_missing":        {}, "baijia_subject_uid_type": {},
	"baijia_subject_uid_shape": {}, "baijia_subject_uid_unconfirmed": {},
	"baijia_subject_uid_changed":     {},
	"baijia_subject_payload_invalid": {}, "baijia_subject_page_changed": {},
	"baijia_subject_profile_proxy_present": {}, "baijia_subject_profile_proxy_unconfirmed": {},
	"baijia_subject_profile_candidate_missing": {}, "baijia_subject_profile_candidate_ambiguous": {},
	"baijia_subject_profile_candidate_type": {}, "baijia_subject_profile_candidate_shape": {},
	"baijia_subject_profile_candidate_changed":        {},
	"baijia_subject_profile_candidate_stable_user_id": {}, "baijia_subject_profile_candidate_stable_uid": {},
	"baijia_subject_profile_candidate_stable_id": {}, "baijia_subject_profile_candidate_stable_nested_user_id": {},
	"baijia_subject_profile_candidate_stable_nested_uid": {}, "baijia_subject_profile_candidate_stable_nested_id": {},
	"baijia_body_readback":            {},
	"baijia_body_format":              {},
	"bilibili_editor_target_mismatch": {}, "bilibili_paste_unaccepted": {}, "bilibili_body_readback": {},
	"toutiao_body_route_changed":  {},
	"toutiao_body_marker_missing": {},
	"toutiao_paste_unaccepted":    {},
	"toutiao_write_dispatch":      {}, "toutiao_dom_readback": {}, "toutiao_image_readback": {},
	"toutiao_image_commit_confirm": {}, "toutiao_image_commit_overlay": {},
	"toutiao_image_commit_node": {}, "toutiao_image_commit_identity": {},
	"toutiao_cover_entry": {}, "toutiao_cover_not_requested": {},
	"toutiao_cover_entry_cleanup": {}, "toutiao_cover_existing_thumbnail": {},
	"toutiao_cover_overlay_present": {},
	"toutiao_cover_radio":           {}, "toutiao_cover_drawer_open": {}, "toutiao_cover_file_input": {}, "toutiao_cover_file_dispatch": {},
	"toutiao_cover_upload_ack": {}, "toutiao_cover_commit": {},
	"toutiao_cover_confirm_overlay_invalid": {}, "toutiao_cover_confirm_preview_changed": {},
	"toutiao_cover_confirm_button_missing": {}, "toutiao_cover_confirm_button_ambiguous": {},
	"toutiao_cover_confirm_button_disabled": {}, "toutiao_cover_confirm_click_unconfirmed": {},
	"toutiao_cover_confirm_overlay_not_closed": {}, "toutiao_cover_confirm_overlay_replaced": {},
	"toutiao_cover_confirm_overlay_ambiguous": {},
	"toutiao_cover_recheck":                   {},
	"toutiao_cover_recheck_group":             {},
	"toutiao_cover_recheck_group_missing":     {},
	"toutiao_cover_recheck_group_multiple":    {},
	"toutiao_cover_recheck_group_hidden":      {},
	"toutiao_cover_recheck_group_probe":       {},
	"toutiao_cover_recheck_label":             {},
	"toutiao_cover_recheck_click":             {},
	"toutiao_cover_recheck_readback":          {},
	"toutiao_cover_thumbnail_missing":         {},
	"toutiao_cover_thumbnail_ambiguous":       {},
	"toutiao_cover_thumbnail_mismatch":        {},
	"toutiao_cover_thumbnail_unreadable":      {},
	"toutiao_cover_thumbnail_unstable":        {},
	"toutiao_declaration_locator":             {}, "toutiao_declaration_click": {},
	"toutiao_declaration_click_intercepted": {},
	"toutiao_declaration_click_detached":    {},
	"toutiao_declaration_click_disabled":    {},
	"toutiao_declaration_click_timeout":     {},
	"toutiao_declaration_click_other":       {},
	"toutiao_declaration_readback":          {},
	"toutiao_form_body":                     {},
	"toutiao_editor_guard":                  {}, "toutiao_editor_open": {},
	"toutiao_editor_route_changed": {}, "toutiao_editor_prewrite_toasts": {}, "toutiao_editor_prewrite_body": {}, "toutiao_editor_prewrite_controls": {}, "toutiao_editor_subject_bind": {},
	"toutiao_prewrite_account_link": {}, "toutiao_prewrite_subject_unverified": {}, "toutiao_prewrite_subject_mismatch": {}, "toutiao_prewrite_title_control": {}, "toutiao_prewrite_body_control": {}, "toutiao_prewrite_draft_title": {}, "toutiao_prewrite_draft_body": {},
	"toutiao_editor_classify": {}, "toutiao_editor_ready_wait": {},
	"toutiao_notice_recovery": {}, "toutiao_draft_recovery": {},
	"toutiao_draft_clear":         {},
	"toutiao_draft_clear_missing": {}, "toutiao_draft_clear_ambiguous": {},
	"toutiao_draft_clear_probe": {}, "toutiao_draft_clear_keys": {},
	"toutiao_draft_clear_verify": {}, "toutiao_draft_clear_nonempty": {},
	"zhihu_readback_marker_unavailable": {}, "zhihu_readback_error": {},
	"zhihu_readback_empty": {}, "zhihu_readback_text_mismatch": {},
	"zhihu_readback_quote_mismatch":          {},
	"zhihu_readback_paragraph_mismatch":      {},
	"zhihu_readback_paragraph_merged":        {},
	"zhihu_readback_paragraph_unmarked":      {},
	"zhihu_readback_paragraph_empty_omitted": {},
	"zhihu_readback_structure_mismatch":      {},
	"netease_editor_resolve_page":            {}, "netease_editor_resolve_frame": {},
	"netease_editor_absent": {}, "netease_prewrite_check": {}, "netease_editor_clear": {},
	"netease_second_phase_no_panel": {}, "netease_second_phase_panel_no_button": {},
	"netease_second_phase_button_ambiguous": {}, "netease_second_phase_validation_blocked": {},
	"yidian_editor_unresolved": {}, "yidian_editor_missing": {},
	"yidian_clear_unconfirmed": {}, "yidian_official_model_unavailable": {},
	"yidian_write_unconfirmed": {},
}

var finalRequestStatuses = map[string]struct{}{
	"dispatched": {}, "response_observed": {}, "completed": {}, "failed": {},
}

var finalReceiptStatuses = map[string]struct{}{
	"business_accepted": {}, "business_rejected": {}, "scoped_success_ui": {},
	"loaded_content_list": {}, "loaded_destination": {}, "unconfirmed": {},
}

var editorNavigationResults = map[string]struct{}{
	"public_home": {}, "login_page": {}, "account_selection": {},
	"resource_stalled": {}, "title_missing": {}, "navigation_error": {},
	"editor_ready": {},
}

var wordSyncStates = map[string]struct{}{
	"aligned": {}, "low": {}, "unobserved": {},
}

var frameCountBuckets = map[string]struct{}{
	"0": {}, "1": {}, "2_plus": {}, "unobserved": {},
}

var imageToolbarResults = map[string]struct{}{
	"probe_missing": {}, "probe_ambiguous": {}, "probe_unavailable": {}, "probe_unknown": {},
	"editor_invalid": {}, "click_unconfirmed": {}, "file_input_missing": {},
}

var imageToolbarReasons = map[string]struct{}{
	"editor_missing": {}, "editor_ambiguous": {}, "no_toolbar_scope": {}, "semantic_only": {},
	"hidden_toolbar": {}, "multiple_svg": {}, "multiple_labels": {}, "icon_unmatched": {},
	"probe_inconsistent": {}, "probe_error": {}, "outer_absent": {}, "outer_unique": {},
	"outer_ambiguous": {}, "outer_disabled": {}, "outer_scope_wide": {}, "unobserved": {},
}

var imageToolbarBuckets = map[string]struct{}{
	"0": {}, "1": {}, "2_plus": {}, "unobserved": {},
}

var declarationProbeCountStates = map[string]struct{}{
	"0": {}, "1": {}, "2_plus": {}, "unobserved": {},
}

var declarationProbeBoolStates = map[string]struct{}{
	"yes": {}, "no": {}, "unobserved": {},
}

var declarationProbeOcclusionStates = map[string]struct{}{
	"clear": {}, "blocked": {}, "offscreen": {}, "unobserved": {},
}

func validToutiaoDeclarationProbe(p *platform.PublishToutiaoDeclarationProbe) bool {
	if p == nil {
		return true
	}
	for _, value := range []string{p.VisibleMatches, p.Owners} {
		if _, ok := declarationProbeCountStates[value]; !ok {
			return false
		}
	}
	for _, value := range []string{p.Attached, p.Visible, p.Enabled, p.CheckedBefore, p.CheckedAfter} {
		if _, ok := declarationProbeBoolStates[value]; !ok {
			return false
		}
	}
	_, ok := declarationProbeOcclusionStates[p.Occlusion]
	return ok
}

var bodyAttemptStages = map[string]struct{}{
	"render": {}, "clear": {}, "clear_readback": {}, "write": {},
	"local_readback": {}, "local_validation": {}, "local_verified": {},
	"draft_save": {}, "draft_reload": {}, "persisted_readback": {},
	"persisted_validation": {}, "complete": {},
}

var preSubmitErrorTypes = map[string]struct{}{
	"AssertionError": {}, "AttributeError": {}, "Error": {}, "KeyError": {},
	"OSError": {}, "NotImplementedError": {}, "PlatformDownError": {},
	"RuntimeError": {}, "TimeoutError": {}, "TypeError": {},
	"ValueError": {}, "OtherError": {},
}

// Persist only values from the internal diagnostic vocabulary. Invalid data is
// discarded rather than letting a browser exception carry article text or URLs.
func validatedPreSubmitDiagnostic(platformCode string, source *platform.PublishPreSubmitDiagnostic) *preSubmitDiagnostic {
	return validatedPreSubmitDiagnosticWithFailureStrategies(platformCode, source, false)
}

// Failure diagnostics can describe a selected write strategy that stopped
// before format validation. Keep that vocabulary separate from the success
// format contract, which must not gain a new way to confirm publication.
func validatedFailurePreSubmitDiagnostic(platformCode string, source *platform.PublishPreSubmitDiagnostic) *preSubmitDiagnostic {
	return validatedPreSubmitDiagnosticWithFailureStrategies(platformCode, source, true)
}

func confirmedBaijiaServerDraftProof(source *platform.PublishPreSubmitDiagnostic) bool {
	clean := validatedPreSubmitDiagnostic("baijiahao", source)
	if clean == nil || clean.BaijiaServerProbe == nil {
		return false
	}
	p := clean.BaijiaServerProbe
	return p.Contract == "confirmed" && p.WritePayloadMatch == "1" &&
		p.WriteHTTP2xx == "1" && p.ReloadReadBodyMatch == "yes"
}

func validBaijiaServerProbe(p *platform.PublishBaijiaServerProbe) bool {
	count := map[string]bool{"0": true, "1": true, "2_plus": true, "unobserved": true}
	read := map[string]bool{"yes": true, "no": true, "unobserved": true}
	contract := map[string]bool{"confirmed": true, "unconfirmed": true}
	return count[p.WritePayloadMatch] && count[p.WriteHTTP2xx] &&
		read[p.ReloadReadBodyMatch] && contract[p.Contract]
}

func validBaijiaEditorShape(shape *platform.PublishBaijiaEditorShape) bool {
	route := map[string]bool{"type_news": true, "editor_other_query": true, "other_route": true, "unobserved": true}
	count := map[string]bool{"0": true, "1": true, "2_plus": true, "unobserved": true}
	present := map[string]bool{"present": true, "absent": true, "unobserved": true}
	writable := map[string]bool{"yes": true, "no": true, "unobserved": true}
	if !route[shape.RouteQuery] || !writable[shape.BodyWritable] {
		return false
	}
	for _, value := range []string{
		shape.EduiCount, shape.IframeCount, shape.BodyCount,
		shape.TopOtherEditables, shape.BoundInstances, shape.PageErrors,
	} {
		if !count[value] {
			return false
		}
	}
	for _, value := range []string{
		shape.ParentUE, shape.ParentV2, shape.ChildUE, shape.ChildV2,
	} {
		if !present[value] {
			return false
		}
	}
	return true
}

func validatedPreSubmitDiagnosticWithFailureStrategies(platformCode string, source *platform.PublishPreSubmitDiagnostic, failure bool) *preSubmitDiagnostic {
	if source == nil || len(source.Attempts) > 3 {
		return nil
	}
	if _, ok := preSubmitStages[source.Stage]; !ok {
		return nil
	}
	if source.FailureSubstage != "" {
		if _, ok := failureSubstages[source.FailureSubstage]; !ok {
			return nil
		}
	}
	if source.FinalRequestStatus != "" {
		if _, ok := finalRequestStatuses[source.FinalRequestStatus]; !ok {
			return nil
		}
	}
	if source.FinalReceiptStatus != "" {
		if _, ok := finalReceiptStatuses[source.FinalReceiptStatus]; !ok {
			return nil
		}
	}
	if source.EditorNavigationResult != "" {
		if _, ok := editorNavigationResults[source.EditorNavigationResult]; !ok {
			return nil
		}
	}
	if source.WordSyncState != "" {
		if platformCode != "toutiao" {
			return nil
		}
		if _, ok := wordSyncStates[source.WordSyncState]; !ok {
			return nil
		}
	}
	if source.FrameCountBucket != "" {
		if platformCode != "netease" {
			return nil
		}
		if _, ok := frameCountBuckets[source.FrameCountBucket]; !ok {
			return nil
		}
	}
	toolbarFieldsPresent := source.ImageToolbarResult != "" || source.ImageToolbarReason != "" ||
		source.ImageToolbarEditorBucket != "" || source.ImageToolbarButtonBucket != "" ||
		source.ImageToolbarVisibleBucket != ""
	if toolbarFieldsPresent {
		if platformCode != "toutiao" || source.ImageToolbarResult == "" ||
			source.ImageToolbarReason == "" || source.ImageToolbarEditorBucket == "" ||
			source.ImageToolbarButtonBucket == "" || source.ImageToolbarVisibleBucket == "" {
			return nil
		}
		if _, ok := imageToolbarResults[source.ImageToolbarResult]; !ok {
			return nil
		}
		if _, ok := imageToolbarReasons[source.ImageToolbarReason]; !ok {
			return nil
		}
		for _, value := range []string{source.ImageToolbarEditorBucket, source.ImageToolbarButtonBucket, source.ImageToolbarVisibleBucket} {
			if _, ok := imageToolbarBuckets[value]; !ok {
				return nil
			}
		}
	}
	if source.DeclarationProbe != nil &&
		(platformCode != "toutiao" || !validToutiaoDeclarationProbe(source.DeclarationProbe)) {
		return nil
	}
	if probe := source.BaijiaServerProbe; probe != nil {
		if platformCode != "baijiahao" || !validBaijiaServerProbe(probe) {
			return nil
		}
	}
	if shape := source.BaijiaEditorShape; shape != nil {
		if platformCode != "baijiahao" || !validBaijiaEditorShape(shape) {
			return nil
		}
	}
	if nav := source.SohuNavigation; nav != nil {
		if platformCode != "sohu" || nav.AccountBinding != "unverified" {
			return nil
		}
		if _, ok := sohuNavigationRoutes[nav.DirectRoute]; !ok {
			return nil
		}
		if _, ok := sohuNavigationRoutes[nav.ManagementRoute]; !ok {
			return nil
		}
		if _, ok := sohuNavigationStatuses[nav.DirectStatus]; !ok {
			return nil
		}
		if _, ok := sohuNavigationStatuses[nav.ManagementStatus]; !ok {
			return nil
		}
		if _, ok := sohuMatrixStates[nav.MatrixState]; !ok {
			return nil
		}
		afterClickRoute := nav.AfterClickRoute
		if afterClickRoute == "" {
			afterClickRoute = "unobserved"
		}
		if _, ok := sohuNavigationRoutes[afterClickRoute]; !ok {
			return nil
		}
		for _, value := range []string{nav.DirectRootState, nav.ManagementRootState} {
			if value == "" {
				value = "unobserved"
			}
			if _, ok := sohuRootStates[value]; !ok {
				return nil
			}
		}
		for _, value := range []string{
			nav.DirectFrameCount, nav.DirectTitleCandidates, nav.DirectEntryCandidates,
			nav.ManagementFrameCount, nav.ManagementTitleCandidates, nav.ManagementEntryCandidates,
		} {
			if value == "" {
				value = "unobserved"
			}
			if _, ok := sohuEditorBuckets[value]; !ok {
				return nil
			}
		}
		for _, value := range []string{nav.EntryCandidates, nav.NewEditorTabs, nav.TitleCandidates, nav.BodyEditors} {
			if value == "" {
				value = "unobserved"
			}
			if _, ok := sohuEditorBuckets[value]; !ok {
				return nil
			}
		}
	}
	contract, ok := platformFormatContracts[platformCode]
	if !ok {
		return nil
	}
	out := &preSubmitDiagnostic{
		Stage: source.Stage, NavigatedAfterSave: source.NavigatedAfterSave,
		FailureSubstage:           source.FailureSubstage,
		FinalRequestStatus:        source.FinalRequestStatus,
		FinalReceiptStatus:        source.FinalReceiptStatus,
		EditorReacquired:          source.EditorReacquired,
		EditorNavigationResult:    source.EditorNavigationResult,
		WordSyncState:             source.WordSyncState,
		FrameCountBucket:          source.FrameCountBucket,
		ImageToolbarResult:        source.ImageToolbarResult,
		ImageToolbarReason:        source.ImageToolbarReason,
		ImageToolbarEditorBucket:  source.ImageToolbarEditorBucket,
		ImageToolbarButtonBucket:  source.ImageToolbarButtonBucket,
		ImageToolbarVisibleBucket: source.ImageToolbarVisibleBucket,
	}
	if p := source.DeclarationProbe; p != nil {
		out.DeclarationProbe = &toutiaoDeclarationProbe{
			VisibleMatches: p.VisibleMatches, Owners: p.Owners,
			Attached: p.Attached, Visible: p.Visible, Enabled: p.Enabled,
			Occlusion: p.Occlusion, CheckedBefore: p.CheckedBefore,
			CheckedAfter: p.CheckedAfter,
		}
	}
	if p := source.BaijiaServerProbe; p != nil {
		out.BaijiaServerProbe = &baijiaServerProbeDiagnostic{
			WritePayloadMatch:   p.WritePayloadMatch,
			WriteHTTP2xx:        p.WriteHTTP2xx,
			ReloadReadBodyMatch: p.ReloadReadBodyMatch,
			Contract:            p.Contract,
		}
	}
	if shape := source.BaijiaEditorShape; shape != nil {
		out.BaijiaEditorShape = &baijiaEditorShapeDiagnostic{
			RouteQuery:        shape.RouteQuery,
			EduiCount:         shape.EduiCount,
			IframeCount:       shape.IframeCount,
			BodyCount:         shape.BodyCount,
			BodyWritable:      shape.BodyWritable,
			TopOtherEditables: shape.TopOtherEditables,
			ParentUE:          shape.ParentUE,
			ParentV2:          shape.ParentV2,
			ChildUE:           shape.ChildUE,
			ChildV2:           shape.ChildV2,
			BoundInstances:    shape.BoundInstances,
			PageErrors:        shape.PageErrors,
		}
	}
	if nav := source.SohuNavigation; nav != nil {
		out.SohuNavigation = &sohuNavigationDiagnostic{
			DirectRoute: nav.DirectRoute, DirectStatus: nav.DirectStatus,
			ManagementRoute: nav.ManagementRoute, ManagementStatus: nav.ManagementStatus,
			MatrixState: nav.MatrixState, AccountBinding: nav.AccountBinding,
			EntryCandidates: nav.EntryCandidates, AfterClickRoute: nav.AfterClickRoute,
			NewEditorTabs: nav.NewEditorTabs, TitleCandidates: nav.TitleCandidates, BodyEditors: nav.BodyEditors,
			DirectRootState:           nav.DirectRootState,
			DirectFrameCount:          nav.DirectFrameCount,
			DirectTitleCandidates:     nav.DirectTitleCandidates,
			DirectEntryCandidates:     nav.DirectEntryCandidates,
			ManagementRootState:       nav.ManagementRootState,
			ManagementFrameCount:      nav.ManagementFrameCount,
			ManagementTitleCandidates: nav.ManagementTitleCandidates,
			ManagementEntryCandidates: nav.ManagementEntryCandidates,
		}
	}
	for _, item := range source.Attempts {
		if _, ok := contract.strategies[item.Strategy]; !ok {
			if !failure || platformCode != "baijiahao" || item.Strategy != "clipboard_html" {
				return nil
			}
		}
		if _, ok := bodyAttemptStages[item.TerminalStage]; !ok {
			return nil
		}
		if item.ErrorType != "" {
			if _, ok := preSubmitErrorTypes[item.ErrorType]; !ok {
				return nil
			}
		}
		if validateStructureCounts(item.ExpectedStructure, false) != nil ||
			validateStructureCounts(item.ActualStructure, false) != nil {
			return nil
		}
		out.Attempts = append(out.Attempts, bodyAttemptDiagnostic{
			Strategy: item.Strategy, TerminalStage: item.TerminalStage,
			ErrorType:         item.ErrorType,
			ExpectedStructure: cloneStructureCounts(item.ExpectedStructure),
			ActualStructure:   cloneStructureCounts(item.ActualStructure),
			SaveReceipt:       item.SaveReceipt, DraftReloaded: item.DraftReloaded,
		})
	}
	return out
}

func validateStructureCounts(source map[string]int, requireText bool) error {
	if requireText && (source == nil || source["text_length"] <= 0) {
		return errors.New("缺少正文结构计数")
	}
	for key, value := range source {
		if _, ok := formatStructureCountKeys[key]; !ok {
			return fmt.Errorf("非法结构计数项 %q", key)
		}
		if value < 0 || value > maxFormatStructureCount {
			return fmt.Errorf("结构计数 %q 越界", key)
		}
	}
	return nil
}

func validateFormatEvidenceShape(platformCode string, evidence *platform.PublishFormatValidation, success, dryRun bool) error {
	if evidence == nil {
		return errors.New("缺少完整格式校验证据")
	}
	trimmedPlatform := strings.TrimSpace(platformCode)
	zhihuPlainVerified := success && trimmedPlatform == "zhihu" &&
		evidence.Capability == "plain" && evidence.Strategy == "insert_text" &&
		evidence.Reason == "editor_text_verified"
	contract, ok := platformFormatContracts[trimmedPlatform]
	if !ok || (!zhihuPlainVerified && evidence.Capability != contract.capability) {
		return errors.New("格式能力与平台不匹配")
	}
	if !zhihuPlainVerified {
		if _, ok := contract.strategies[evidence.Strategy]; !ok {
			return errors.New("正文写入策略与平台不匹配")
		}
	}
	if math.IsNaN(evidence.TextCoverage) || math.IsInf(evidence.TextCoverage, 0) ||
		evidence.TextCoverage < 0 || evidence.TextCoverage > 1 {
		return errors.New("正文覆盖率非法")
	}
	if err := validateStructureCounts(evidence.ExpectedStructure, success); err != nil {
		return err
	}
	if err := validateStructureCounts(evidence.ActualStructure, false); err != nil {
		return err
	}
	reason := evidence.Reason
	if success {
		// Zhihu's online plain-text rule verifies exact normalized visible text
		// with zero images/markup before submit without claiming rich format.
		if zhihuPlainVerified {
			expectedText := evidence.ExpectedStructure["text_length"]
			if evidence.FormatPreserved || evidence.TextCoverage != 1 || evidence.DraftReloaded ||
				expectedText <= 0 || evidence.ActualStructure["text_length"] != expectedText ||
				hasNonzeroNonTextStructureCount(evidence.ExpectedStructure) ||
				hasNonzeroNonTextStructureCount(evidence.ActualStructure) {
				return errors.New("知乎纯文字正文回读证据不完整")
			}
			return nil
		}
		// A native paste must survive an editor reload with exact structure.
		// The official model path remains accepted without a reload.
		if platformCode == "baijiahao" && ((evidence.Strategy == "ueditor_official" && reason == "editor_text_verified") ||
			(evidence.Strategy == "trusted_html_paste" && reason == "trusted_editor_reload_verified")) {
			if !evidence.FormatPreserved || evidence.TextCoverage != 1 ||
				evidence.DraftReloaded != (evidence.Strategy == "trusted_html_paste") ||
				len(evidence.ExpectedStructure) != len(evidence.ActualStructure) {
				return errors.New("百家号正文模型回读证据不完整")
			}
			for key, expected := range evidence.ExpectedStructure {
				if actual, ok := evidence.ActualStructure[key]; !ok || actual != expected {
					return errors.New("百家号正文模型回读结构不一致")
				}
			}
			return nil
		}
		// Sohu verifies complete visible text and ordered image count in its
		// Quill model/DOM before submit without claiming lossless rich format.
		if platformCode == "sohu" && evidence.Strategy == "html_only_paste" && reason == "editor_text_verified" {
			expectedText := evidence.ExpectedStructure["text_length"]
			if evidence.FormatPreserved || evidence.TextCoverage != 1 || evidence.DraftReloaded ||
				expectedText <= 0 || evidence.ActualStructure["text_length"] != expectedText ||
				evidence.ActualStructure["image"] != evidence.ExpectedStructure["image"] {
				return errors.New("搜狐正文模型回读证据不完整")
			}
			return nil
		}
		if trimmedPlatform == "bilibili" {
			expected, actual := evidence.ExpectedStructure, evidence.ActualStructure
			if reason != "write_dispatched" || !evidence.FormatPreserved || evidence.DraftReloaded ||
				evidence.TextCoverage < 0.8 || evidence.TextCoverage != float64(actual["text_length"])/float64(expected["text_length"]) ||
				actual["image"] != expected["image"] {
				return errors.New("B站专栏正文回读证据不完整")
			}
			for _, key := range []string{"heading", "list_item", "bold"} {
				if expected[key] > 0 && actual[key] == 0 {
					return errors.New("B站专栏正文回读结构缺失")
				}
			}
			return nil
		}
		// Direct publishing records only that the body write call completed.
		// Do not turn absent readback into fabricated format proof.
		if reason != "write_dispatched" || evidence.FormatPreserved ||
			evidence.TextCoverage != 0 || evidence.DraftReloaded || hasNonzeroStructureCount(evidence.ActualStructure) {
			return errors.New("正文写入证据与直接发布流程不符")
		}
		return nil
	}
	if evidence.FormatPreserved || (reason != "format_repair_exhausted" && reason != "body_readback_failed") {
		return errors.New("格式失败证据语义非法")
	}
	return nil
}

func hasNonzeroStructureCount(counts map[string]int) bool {
	for _, count := range counts {
		if count != 0 {
			return true
		}
	}
	return false
}

func hasNonzeroNonTextStructureCount(counts map[string]int) bool {
	for key, count := range counts {
		if key != "text_length" && count != 0 {
			return true
		}
	}
	return false
}

func validatedFormatEvidence(platformCode string, evidence *platform.PublishFormatValidation) (*formatValidation, error) {
	if err := validateFormatEvidenceShape(platformCode, evidence, true, false); err != nil {
		return nil, err
	}
	return &formatValidation{
		Strategy: evidence.Strategy, Capability: evidence.Capability,
		ExpectedStructure: cloneStructureCounts(evidence.ExpectedStructure),
		ActualStructure:   cloneStructureCounts(evidence.ActualStructure),
		TextCoverage:      evidence.TextCoverage, FormatPreserved: evidence.FormatPreserved,
		DraftReloaded: evidence.DraftReloaded, Reason: evidence.Reason,
	}, nil
}

func validatedDryRunFormatEvidence(platformCode string, evidence *platform.PublishFormatValidation) (*formatValidation, error) {
	if err := validateFormatEvidenceShape(platformCode, evidence, true, true); err != nil {
		return nil, err
	}
	return &formatValidation{
		Strategy: evidence.Strategy, Capability: evidence.Capability,
		ExpectedStructure: cloneStructureCounts(evidence.ExpectedStructure),
		ActualStructure:   cloneStructureCounts(evidence.ActualStructure),
		TextCoverage:      evidence.TextCoverage, FormatPreserved: evidence.FormatPreserved,
		DraftReloaded: evidence.DraftReloaded, Reason: evidence.Reason,
	}, nil
}

func validatedFailureFormatEvidence(platformCode string, evidence *formatValidation) *formatValidation {
	if evidence == nil {
		return nil
	}
	if !safeBodyWriteFailureStage(evidence.FailureStage) {
		return nil
	}
	if evidence.Reason == "body_readback_failed" &&
		(platformCode != "zhihu" || !strings.HasPrefix(evidence.FailureStage, "readback.zhihu.")) {
		return nil
	}
	candidate := &platform.PublishFormatValidation{
		Strategy: evidence.Strategy, Capability: evidence.Capability,
		ExpectedStructure: evidence.ExpectedStructure, ActualStructure: evidence.ActualStructure,
		TextCoverage: evidence.TextCoverage, FormatPreserved: evidence.FormatPreserved,
		DraftReloaded: evidence.DraftReloaded, Reason: evidence.Reason,
	}
	if err := validateFormatEvidenceShape(platformCode, candidate, false, false); err != nil {
		return nil
	}
	return &formatValidation{
		Strategy: candidate.Strategy, Capability: candidate.Capability,
		FailureStage:      evidence.FailureStage,
		ExpectedStructure: cloneStructureCounts(candidate.ExpectedStructure),
		ActualStructure:   cloneStructureCounts(candidate.ActualStructure),
		TextCoverage:      candidate.TextCoverage, FormatPreserved: false,
		DraftReloaded: candidate.DraftReloaded, Reason: candidate.Reason,
	}
}

// Keep only bounded write-stage labels from the executor. In particular, an
// exception message, selector, editor text, or URL cannot enter the record.
func safeBodyWriteFailureStage(stage string) bool {
	switch stage {
	case "", "not_attempted", "render", "clear", "write",
		"clear.zhihu.blank_probe", "clear.zhihu.draft_clear",
		"readback.zhihu.empty", "readback.zhihu.marker_unavailable",
		"readback.zhihu.read_error", "readback.zhihu.text_mismatch",
		"readback.zhihu.quote_mismatch", "readback.zhihu.paragraph_mismatch",
		"readback.zhihu.structure_mismatch",
		"readback.toutiao.route_changed", "readback.toutiao.marker_replaced",
		"readback.toutiao.editor_missing", "readback.toutiao.unreadable",
		"readback.toutiao.empty", "readback.toutiao.text_mismatch",
		"readback.toutiao.structure_mismatch", "readback.toutiao.heading_mismatch",
		"readback.toutiao.heading_count_mismatch", "readback.toutiao.heading_level_mismatch",
		"readback.toutiao.heading_text_scope_mismatch",
		"readback.toutiao.paragraph_mismatch", "readback.toutiao.bold_mismatch",
		"readback.toutiao.list_mismatch", "readback.toutiao.table_mismatch",
		"readback.toutiao.table_count_mismatch", "readback.toutiao.table_shape_mismatch",
		"readback.toutiao.table_cell_text_mismatch", "readback.toutiao.table_cell_kind_mismatch",
		"readback.toutiao.image_mismatch", "readback.toutiao.link_mismatch",
		"readback.toutiao.blockquote_mismatch", "readback.toutiao.code_mismatch",
		"readback.toutiao.italic_mismatch",
		"readback.douyin_article.text_mismatch", "readback.douyin_article.image_mismatch",
		"readback.douyin_article.heading_mismatch", "readback.douyin_article.paragraph_mismatch",
		"readback.douyin_article.list_mismatch", "readback.douyin_article.bold_mismatch",
		"readback.douyin_article.structure_mismatch":
		return true
	}
	parts := strings.Split(stage, ".")
	if len(parts) != 4 || parts[0] != "write" {
		return false
	}
	switch parts[1] {
	case "image":
		switch parts[2] {
		case "image_mapping", "editor_focus", "toolbar_state", "baseline_snapshot",
			"menu_open", "file_chooser", "file_dispatch", "editor_commit",
			"cdn_identity", "source_identity",
			"cdn_identity_editor_missing", "cdn_identity_no_image",
			"cdn_identity_protocol_relative", "cdn_identity_blob_source",
			"cdn_identity_data_source", "cdn_identity_relative_source",
			"cdn_identity_http_only", "cdn_identity_empty_source",
			"cdn_identity_probe_error":
		default:
			return false
		}
	case "zhihu":
		switch parts[2] {
		case "paste_dispatch", "image_mapping", "image_upload",
			"image_toolbar", "image_file_input", "image_file_dispatch",
			"image_cdn_identity", "source_identity":
		default:
			return false
		}
	default:
		return false
	}
	switch parts[3] {
	case "platform_down", "rate_limit", "timeout", "other":
		return true
	default:
		return false
	}
}

func validatedFailureFormatEvidenceForAnyPlatform(evidence *formatValidation) *formatValidation {
	if evidence == nil {
		return nil
	}
	for platformCode := range platformFormatContracts {
		if validated := validatedFailureFormatEvidence(platformCode, evidence); validated != nil {
			return validated
		}
	}
	return nil
}

func cloneStructureCounts(source map[string]int) map[string]int {
	if source == nil {
		return nil
	}
	cloned := make(map[string]int, len(source))
	for key, value := range source {
		cloned[key] = value
	}
	return cloned
}

type platformPostIDPolicy struct {
	Pattern   string `json:"pattern"`
	MinLength int    `json:"min_length"`
	MaxLength int    `json:"max_length"`
}

var platformPostIDPolicies = map[string]platformPostIDPolicy{
	"baijiahao":      {Pattern: `[0-9]+`, MinLength: 6, MaxLength: 40},
	"bilibili":       {Pattern: `[A-Za-z0-9_-]+`, MinLength: 3, MaxLength: 120},
	"csdn":           {Pattern: `[0-9]+`, MinLength: 3, MaxLength: 40},
	"douyin":         {Pattern: `[A-Za-z0-9_-]+`, MinLength: 3, MaxLength: 120},
	"douyin_article": {Pattern: `[A-Za-z0-9_-]+`, MinLength: 3, MaxLength: 120},
	"eastmoney":      {Pattern: `[A-Za-z0-9_-]+`, MinLength: 3, MaxLength: 120},
	"jianshu":        {Pattern: `[A-Za-z0-9_-]+`, MinLength: 3, MaxLength: 120},
	"lieju":          {Pattern: `[0-9]+`, MinLength: 5, MaxLength: 40},
	"netease":        {Pattern: `[A-Za-z0-9_-]+`, MinLength: 3, MaxLength: 120},
	"qiehao":         {Pattern: `[A-Za-z0-9_-]+`, MinLength: 3, MaxLength: 120},
	"smzdm":          {Pattern: `[A-Za-z0-9_-]+`, MinLength: 3, MaxLength: 120},
	"sohu":           {Pattern: `[A-Za-z0-9_-]+`, MinLength: 3, MaxLength: 120},
	"taojianghu":     {Pattern: `[A-Za-z0-9_-]+`, MinLength: 3, MaxLength: 120},
	"topnews":        {Pattern: `[A-Za-z0-9_-]+`, MinLength: 3, MaxLength: 120},
	"tonghuashun":    {Pattern: `[0-9]+`, MinLength: 3, MaxLength: 40},
	"toutiao":        {Pattern: `[0-9]+`, MinLength: 3, MaxLength: 40},
	"weixin_mp":      {Pattern: `[A-Za-z0-9_-]+`, MinLength: 3, MaxLength: 120},
	"xiaohongshu":    {Pattern: `[A-Za-z0-9_-]+`, MinLength: 3, MaxLength: 120},
	"yidian":         {Pattern: `[A-Za-z0-9_-]+`, MinLength: 3, MaxLength: 120},
	"zhihu":          {Pattern: `[A-Za-z0-9_-]+`, MinLength: 3, MaxLength: 120},
}

func validStablePlatformPostID(platformCode, value string) bool {
	value = strings.TrimSpace(value)
	policy, ok := platformPostIDPolicies[strings.TrimSpace(platformCode)]
	if !ok || len(value) < policy.MinLength || len(value) > policy.MaxLength || placeholderPlatformPostID(value) {
		return false
	}
	matched, err := regexp.MatchString(`^(?:`+policy.Pattern+`)$`, value)
	return err == nil && matched
}

const publishEvidenceSchemaV1 = "selfmedia-publish-evidence-v1"

// publishEvidenceDigest binds a dry-run/checkpoint to the exact behavior-
// affecting input without persisting article text, credentials, or config.
// encoding/json orders map keys deterministically, so equivalent configuration
// produces the same digest across processes.
func publishEvidenceDigest(
	spec Spec,
	account *platformaccount.Account,
	art *article.Article,
	effectiveContent string,
	publicConfig, sensitiveConfig map[string]string,
	declareAI bool,
) (string, error) {
	type evidence struct {
		Schema                string            `json:"schema"`
		PlatformCode          string            `json:"platform_code"`
		TableMode             TableMode         `json:"table_mode"`
		TenantID              int64             `json:"tenant_id"`
		AccountID             int64             `json:"account_id"`
		ArticleID             int64             `json:"article_id"`
		CredentialVersion     uint64            `json:"credential_version"`
		BundleSchemaVersion   int               `json:"bundle_schema_version"`
		PlatformSubjectHash   string            `json:"platform_subject_hash"`
		DeclareAI             bool              `json:"declare_ai"`
		Title                 string            `json:"title"`
		Content               string            `json:"content"`
		Summary               string            `json:"summary"`
		CoverURL              string            `json:"cover_url"`
		Keywords              json.RawMessage   `json:"keywords"`
		PublicConfig          map[string]string `json:"public_config"`
		SensitiveConfig       map[string]string `json:"sensitive_config"`
		CoverRequired         bool              `json:"cover_required"`
		RequireInlineImage    bool              `json:"require_inline_image"`
		TitleMin              int               `json:"title_min"`
		TitleMax              int               `json:"title_max"`
		ContentMin            int               `json:"content_min"`
		ScheduleEnabled       bool              `json:"schedule_enabled"`
		MinPublishIntervalSec int               `json:"min_publish_interval_seconds"`
	}
	if account == nil || art == nil {
		return "", ErrNotFound
	}
	payload, err := json.Marshal(evidence{
		Schema: publishEvidenceSchemaV1, PlatformCode: strings.TrimSpace(spec.Code), TableMode: spec.TableMode,
		TenantID: art.TenantID, AccountID: account.ID, ArticleID: art.ID,
		CredentialVersion: account.CredentialVersion, BundleSchemaVersion: account.BundleSchemaVersion,
		PlatformSubjectHash: strings.TrimSpace(account.PlatformSubjectHash), DeclareAI: declareAI,
		Title: strings.TrimSpace(art.Title), Content: effectiveContent, Summary: strings.TrimSpace(art.Summary),
		CoverURL: strings.TrimSpace(art.CoverURL), Keywords: art.Keywords,
		PublicConfig: publicConfig, SensitiveConfig: sensitiveConfig,
		CoverRequired: spec.CoverRequired, RequireInlineImage: spec.RequireInlineImage,
		TitleMin: spec.TitleMin, TitleMax: spec.TitleMax, ContentMin: spec.ContentMin,
		ScheduleEnabled: spec.ScheduleEnabled, MinPublishIntervalSec: spec.MinPublishIntervalSeconds,
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}

func validPublishEvidenceDigest(value string) bool {
	value = strings.TrimSpace(value)
	if len(value) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
