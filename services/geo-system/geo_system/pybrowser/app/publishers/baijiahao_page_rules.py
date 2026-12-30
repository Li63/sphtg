"""Versioned Baijiahao editor rules for account-scoped online routing."""

from __future__ import annotations

import hashlib
import json
import sys
from pathlib import Path
from typing import Any


_RULE_NAME = "baijiahao.json"
_VERSION = "2026-12-05.4"
_STABLE_VERSION = "2026-12-06.1"
_WAITED_VERSION = "2026-12-06.2"
_LONG_WAIT_VERSION = "2026-12-06.3"
_ALL_UNREADY_VERSION = "2026-12-06.4"
_FOCUS_REPROBE_VERSION = "2026-12-06.5"
_WINDOW_PROBE_VERSION = "2026-12-06.6"
_LIFECYCLE_VERSION = "2026-12-06.7"
_EDITOR_SHAPE_VERSION = "2026-12-06.8"
_NATIVE_PASTE_VERSION = "2026-12-06.9"
_SERVER_SAVE_VERSION = "2026-12-06.10"
_INTERMEDIATE_VERSION = "2026-12-05.3"
_EARLIER_VERSION = "2026-12-05.2"
_OLDER_VERSION = "2026-12-05.1"
_PREVIOUS_VERSION = "2026-12-02.3"
_FINGERPRINT = "4375ac11f4607858a3ad86b9539b78d9990fbfc01e13e4c33702584e9781d579"
_ALL_UNREADY_FINGERPRINT = "31061c49ee52b884284e2f026e6fd94b32b27e96931f20b42b82a9312c86d0e0"
_FOCUS_REPROBE_FINGERPRINT = "247945b19d2a711fcecd0693ad1083fcb6aafaea48c53cd13eaed7b4a3277a88"
_WINDOW_PROBE_FINGERPRINT = "9646169ba03a0962243a4d34a7b8a09bdcb0a6d21d8eab58f58f48f88791cee1"
_LIFECYCLE_FINGERPRINT = "6a4b96dbd27ec4948de626d0fe29165768e5aefe616aa3ed632d48ab8efc7022"
_EDITOR_SHAPE_FINGERPRINT = "247f7d36c0f3f58a4b8cfeca7732020381304c4937808f0ced5abf23bb326d09"
_NATIVE_PASTE_FINGERPRINT = "f411143bebb4ce707da6203e8aadbe33df04a3d67246ef6611b801b59e9b3431"
_SERVER_SAVE_FINGERPRINT = "1c34e238b9d37871d3cf7a6cb808306232e3cb41e0cba3bed67a77005b0ad00a"
_LONG_WAIT_FINGERPRINT = "83167fcc65369459ed7ef38590e8c078d49966180343c5f5b11eaf2ddd7dbda0"
_WAITED_FINGERPRINT = "4db9ab387c5388ecc54d1fed3fc0a46c41dda5d237e8ed26d08449ddc3f34ef8"
_STABLE_FINGERPRINT = "7d4a2e8747b2e2a17909818749b95f3d1097778830201bc89fcd370efc86bcf2"
_INTERMEDIATE_FINGERPRINT = "825eaeab272b3f357c7b0578602fac6664ee7306d63b55eb8de77c60e723b7c4"
_EARLIER_FINGERPRINT = "b45633a59e02a1a4e4d3bcdbc07318daa1c5f5f1e95585a5b6d2400c7c467119"
_OLDER_FINGERPRINT = "c38ff609d92c88cea9225d2baf439ba21fd6fb7a312596118a3c1bcf8b8b37b5"
_PREVIOUS_FINGERPRINT = "2f39a0585036182d52debd0d0fa4d2c8ecf86b3240fa7e3e04568222010c5ff8"
_ERROR = "invalid Baijiahao page rules"


def _object(value: Any, keys: set[str]) -> dict[str, Any]:
    if not isinstance(value, dict) or set(value) != keys:
        raise ValueError(_ERROR)
    return value


def _exact(value: Any, expected: Any) -> None:
    if type(value) is not type(expected) or value != expected:
        raise ValueError(_ERROR)


def _reject_duplicate_keys(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    result: dict[str, Any] = {}
    for key, value in pairs:
        if key in result:
            raise ValueError(_ERROR)
        result[key] = value
    return result


def _reject_constant(_value: str) -> None:
    raise ValueError(_ERROR)


def _reject_sensitive(value: Any) -> None:
    if isinstance(value, dict):
        for key, nested in value.items():
            if any(token in key.lower() for token in (
                "cookie", "password", "credential", "secret", "token", "script",
            )) or key.lower() in {"x", "y", "left", "top", "click", "url"}:
                raise ValueError(_ERROR)
            _reject_sensitive(nested)
    elif isinstance(value, list):
        for nested in value:
            _reject_sensitive(nested)
    elif isinstance(value, str):
        lowered = value.lower()
        if ("://" in value or value.startswith("//") or any(
            token in lowered for token in (
                "javascript:", "data:", "<script", "onerror=", "onload=",
                "cookie=", "password=", "credential=", "token=",
            )
        )):
            raise ValueError(_ERROR)


def _validate(raw: Any) -> dict[str, Any]:
    rules = _object(raw, {
        "schema_version", "platform", "rules_version", "status", "routes",
        "observed_layout_variant", "identity", "fields", "actions", "submit_boundary",
    })
    _exact(rules["schema_version"], 1)
    _exact(rules["platform"], "baijiahao")
    version = rules["rules_version"]
    if version not in {_VERSION, _STABLE_VERSION, _WAITED_VERSION, _LONG_WAIT_VERSION, _ALL_UNREADY_VERSION, _FOCUS_REPROBE_VERSION, _WINDOW_PROBE_VERSION, _LIFECYCLE_VERSION, _EDITOR_SHAPE_VERSION, _NATIVE_PASTE_VERSION, _SERVER_SAVE_VERSION, _INTERMEDIATE_VERSION, _EARLIER_VERSION, _OLDER_VERSION, _PREVIOUS_VERSION}:
        raise ValueError(_ERROR)
    _exact(rules["status"], "reviewed_ready")

    routes = _object(rules["routes"], {
        "editor_path", "locator_evidence", "page_identity_status",
    })
    _exact(routes["editor_path"], "/builder/rc/edit?type=news")
    _exact(routes["locator_evidence"], "current_editor_dom")
    _exact(routes["page_identity_status"], "editor_route_observed")
    # The AX hint was misleading: inputTextArea belongs to the AI assistant.
    # The title and UEditor iframe selectors below were separately seen in DOM.
    variant = _object(rules["observed_layout_variant"], {
        "name", "evidence", "assistant_ax_dom_identifier",
        "title_ax_class_prefix_hint", "ueditor_iframe_status",
        "title_dom_status", "body_dom_status", "editor_model_status",
        "cover_dom_status", "publish_dom_status",
    })
    _exact(variant["name"], "fe_title_ueditor_body")
    _exact(variant["evidence"], "current_editor_dom")
    _exact(variant["assistant_ax_dom_identifier"], "inputTextArea")
    _exact(variant["title_ax_class_prefix_hint"], "FeEditorApp-")
    _exact(variant["ueditor_iframe_status"], "present_in_dom")
    _exact(variant["title_dom_status"], "unique_visible_editable")
    _exact(variant["body_dom_status"], "unique_visible_editable")
    _exact(variant["editor_model_status"], "ue_v2_instance_bound")
    _exact(variant["cover_dom_status"], "unique_loaded_preview")
    _exact(variant["publish_dom_status"], "unique_enabled")

    identity = _object(rules["identity"], {
        "account_subject_status", "readback_status",
        *({"prewrite_uid_recovery", "page_owned_response_uid_wait"}
          if version in {_VERSION, _STABLE_VERSION, _WAITED_VERSION, _LONG_WAIT_VERSION, _ALL_UNREADY_VERSION, _FOCUS_REPROBE_VERSION, _WINDOW_PROBE_VERSION, _LIFECYCLE_VERSION, _EDITOR_SHAPE_VERSION, _NATIVE_PASTE_VERSION, _SERVER_SAVE_VERSION, _INTERMEDIATE_VERSION, _EARLIER_VERSION, _OLDER_VERSION} else set()),
        *({"profile_probe_status"} if version in {_VERSION, _STABLE_VERSION, _WAITED_VERSION, _LONG_WAIT_VERSION, _ALL_UNREADY_VERSION, _FOCUS_REPROBE_VERSION, _WINDOW_PROBE_VERSION, _LIFECYCLE_VERSION, _EDITOR_SHAPE_VERSION, _NATIVE_PASTE_VERSION, _SERVER_SAVE_VERSION, _INTERMEDIATE_VERSION, _EARLIER_VERSION} else set()),
        *({"stable_id_proof"} if version in {_STABLE_VERSION, _WAITED_VERSION, _LONG_WAIT_VERSION, _ALL_UNREADY_VERSION, _FOCUS_REPROBE_VERSION, _WINDOW_PROBE_VERSION, _LIFECYCLE_VERSION, _EDITOR_SHAPE_VERSION, _NATIVE_PASTE_VERSION, _SERVER_SAVE_VERSION} else set()),
    })
    _exact(identity["account_subject_status"], "settings_stable_id_bound" if version in {_STABLE_VERSION, _WAITED_VERSION, _LONG_WAIT_VERSION, _ALL_UNREADY_VERSION, _FOCUS_REPROBE_VERSION, _WINDOW_PROBE_VERSION, _LIFECYCLE_VERSION, _EDITOR_SHAPE_VERSION, _NATIVE_PASTE_VERSION, _SERVER_SAVE_VERSION} else "authenticated_setting_response_bound")
    _exact(identity["readback_status"], "editor_settings_editor_same_context" if version in {_STABLE_VERSION, _WAITED_VERSION, _LONG_WAIT_VERSION, _ALL_UNREADY_VERSION, _FOCUS_REPROBE_VERSION, _WINDOW_PROBE_VERSION, _LIFECYCLE_VERSION, _EDITOR_SHAPE_VERSION, _NATIVE_PASTE_VERSION, _SERVER_SAVE_VERSION} else "request_response_editor_generation")
    if version in {_STABLE_VERSION, _WAITED_VERSION, _LONG_WAIT_VERSION, _ALL_UNREADY_VERSION, _FOCUS_REPROBE_VERSION, _WINDOW_PROBE_VERSION, _LIFECYCLE_VERSION, _EDITOR_SHAPE_VERSION, _NATIVE_PASTE_VERSION, _SERVER_SAVE_VERSION}:
        proof = _object(identity["stable_id_proof"], {"settings_path", "container_locator", "id_locator", "name_locator", "id_shape", "author_evidence", "binding", "name_policy", "submit_checkpoint"})
        for key, expected in {
            "settings_path": "/builder/rc/settings/accountSet",
            "container_locator": '[class*="userInfoBox"]',
            "id_locator": '[class*="bjhIdName"]',
            "name_locator": '[class*="userName"]',
            "id_shape": "16_digit_baijiahao_id",
            "author_evidence": "editor_authenticated_response_before_after_settings",
            "binding": "account_credential_attempt_cas_before_write",
            "name_policy": "editor_responses_equal_settings_label",
            "submit_checkpoint": "same_stable_id_reverified",
        }.items():
            _exact(proof[key], expected)
    if version in {_VERSION, _STABLE_VERSION, _WAITED_VERSION, _LONG_WAIT_VERSION, _ALL_UNREADY_VERSION, _FOCUS_REPROBE_VERSION, _WINDOW_PROBE_VERSION, _LIFECYCLE_VERSION, _EDITOR_SHAPE_VERSION, _NATIVE_PASTE_VERSION, _SERVER_SAVE_VERSION, _INTERMEDIATE_VERSION, _EARLIER_VERSION, _OLDER_VERSION}:
        _exact(identity["page_owned_response_uid_wait"], "same_editor_generation_bounded")
        recovery = _object(identity["prewrite_uid_recovery"], {
            "condition", "action", "submit_checkpoint_allowed",
        })
        _exact(recovery["condition"], "uid_missing_before_title")
        _exact(recovery["action"], "reload_editor_once_then_reverify_subject")
        _exact(recovery["submit_checkpoint_allowed"], False)
    if version in {_VERSION, _STABLE_VERSION, _WAITED_VERSION}:
        _exact(identity["profile_probe_status"], "page_owned_or_same_origin_missing_uid_diagnostic")
    elif version == _INTERMEDIATE_VERSION:
        _exact(identity["profile_probe_status"], "page_generated_header_and_absence_diagnostic")
    elif version == _EARLIER_VERSION:
        _exact(identity["profile_probe_status"], "page_generated_header_readonly_diagnostic")

    fields = _object(rules["fields"], {
        "title", "body", "cover", "declarations",
    })
    title = _object(fields["title"], {
        "locator", "locator_evidence", "visual_label_prefix",
        "visible_length_hint", "visual_label_evidence",
        "count_required", "uniqueness_status", "visual_readback_status", "readback_status",
    })
    _exact(title["locator"], '[data-testid="news-title-input"] [contenteditable="true"]')
    _exact(title["locator_evidence"], "current_editor_dom")
    _exact(title["visual_label_prefix"], "请输入标题")
    _exact(title["visible_length_hint"], "2-64字")
    _exact(title["visual_label_evidence"], "visual_observed")
    _exact(title["count_required"], 1)
    _exact(title["uniqueness_status"], "passed")
    _exact(title["visual_readback_status"], "passed")
    _exact(title["readback_status"], "source_exact_persisted")

    body = _object(fields["body"], {
        "iframe_locator", "editor_locator", "locator_evidence",
        "visual_editor_evidence", "count_required", "uniqueness_status",
        "visual_readback_status", "readback_status",
        *({"write_contract"} if version in {_WAITED_VERSION, _LONG_WAIT_VERSION, _ALL_UNREADY_VERSION, _FOCUS_REPROBE_VERSION, _WINDOW_PROBE_VERSION, _LIFECYCLE_VERSION, _EDITOR_SHAPE_VERSION, _NATIVE_PASTE_VERSION, _SERVER_SAVE_VERSION} else set()),
    })
    if version in {_WAITED_VERSION, _LONG_WAIT_VERSION, _ALL_UNREADY_VERSION, _FOCUS_REPROBE_VERSION, _WINDOW_PROBE_VERSION, _LIFECYCLE_VERSION, _EDITOR_SHAPE_VERSION, _NATIVE_PASTE_VERSION, _SERVER_SAVE_VERSION}:
        contract = _object(body["write_contract"], {
            "model_wait", "dispatch", "clipboard_without_model", "before_submit",
        })
        for key, expected in {
            "model_wait": (
                "unique_iframe_15_second_then_focus_and_trusted_paste_if_model_absent" if version in {_NATIVE_PASTE_VERSION, _SERVER_SAVE_VERSION}
                else "unique_iframe_15_second_then_focus_and_readonly_editor_shape_probe" if version == _EDITOR_SHAPE_VERSION
                else "unique_iframe_15_second_then_focus_and_readonly_lifecycle_probe" if version == _LIFECYCLE_VERSION
                else "unique_iframe_15_second_then_focus_and_readonly_window_origin_probe" if version == _WINDOW_PROBE_VERSION
                else "unique_iframe_15_second_then_single_body_focus_bounded_readonly_reprobe" if version == _FOCUS_REPROBE_VERSION
                else "unique_iframe_15_second_all_unready_readonly" if version == _ALL_UNREADY_VERSION
                else "unique_iframe_15_second_readonly" if version == _LONG_WAIT_VERSION
                else "unique_iframe_bounded_readonly"
            ),
            "dispatch": "official_model_or_single_trusted_html_paste" if version in {_NATIVE_PASTE_VERSION, _SERVER_SAVE_VERSION} else "ueditor_official_only",
            "clipboard_without_model": ("unique_blank_writable_body_with_trusted_input_and_server_draft_proof" if version == _SERVER_SAVE_VERSION else "unique_blank_writable_body_with_trusted_input_and_reload_proof") if version in {_NATIVE_PASTE_VERSION, _SERVER_SAVE_VERSION} else "stop_before_write",
            "before_submit": ("exact_model_or_server_saved_same_draft_title_cover_body_structure" if version == _SERVER_SAVE_VERSION else "exact_model_or_trusted_reload_structure_and_same_account_title_cover") if version in {_NATIVE_PASTE_VERSION, _SERVER_SAVE_VERSION} else "exact_model_structure_and_nonempty_text",
        }.items():
            _exact(contract[key], expected)
    _exact(body["iframe_locator"], "iframe#ueditor_0")
    _exact(body["editor_locator"], "body.view[contenteditable='true']")
    _exact(body["locator_evidence"], "current_editor_dom")
    _exact(body["visual_editor_evidence"], "visual_observed")
    _exact(body["count_required"], 1)
    _exact(body["uniqueness_status"], "passed")
    _exact(body["visual_readback_status"], "passed")
    _exact(body["readback_status"], "source_format_persisted")

    cover = _object(fields["cover"], {
        "container_locator", "locator_evidence", "mode_labels", "default_mode",
        "open_label", "replace_label", "confirm_label", "confirm_kind",
        "source_tabs", "visible_format_examples", "max_file_mb",
        "preview_ratio", "visual_evidence", "visual_readback_status",
        "file_input_locator", "replace_button_locator", "file_input_scope",
        "file_input_status", "file_input_evidence", "selected_source_tab",
        "readback_status",
        *({"server_readback"} if version == _SERVER_SAVE_VERSION else set()),
    })
    if version == _SERVER_SAVE_VERSION:
        server_cover = _object(cover["server_readback"], {
            "layout", "images_encoding", "count_required",
            "source_key", "source_compare",
        })
        for key, expected in {
            "layout": "one", "images_encoding": "json_array",
            "count_required": 1, "source_key": "src",
            "source_compare": "exact_pre_save_dom",
        }.items():
            _exact(server_cover[key], expected)
    _exact(cover["container_locator"], "#bjhNewsCover")
    _exact(cover["locator_evidence"], "current_editor_dom")
    _exact(cover["mode_labels"], ["单图", "三图"])
    _exact(cover["default_mode"], "单图")
    _exact(cover["open_label"], "选择封面")
    _exact(cover["replace_label"], "更换")
    _exact(cover["confirm_label"], "确定")
    _exact(cover["confirm_kind"], "cover_only")
    _exact(cover["source_tabs"], ["正文/本地上传", "AI封面", "免费正版图库"])
    _exact(cover["visible_format_examples"], ["JPG", "PNG"])
    _exact(cover["max_file_mb"], 5)
    _exact(cover["preview_ratio"], "4:3")
    _exact(cover["visual_evidence"], "visual_observed")
    _exact(cover["visual_readback_status"], "passed")
    _exact(cover["file_input_locator"], 'input[type="file"][accept*="image"]')
    _exact(cover["replace_button_locator"], 'button[aria-label="更换封面"]')
    _exact(cover["file_input_scope"], "one_visible_cover_dialog")
    _exact(cover["file_input_status"], "unique_in_cover_dialog")
    _exact(cover["file_input_evidence"], "current_cover_modal_dom")
    _exact(cover["selected_source_tab"], "正文/本地上传")
    _exact(cover["readback_status"], "loaded_preview_observed")

    declarations = _object(fields["declarations"], {
        "auto_podcast", "ai_generated", "source_note", "locator_status",
        "readback_status",
    })
    for name, label, checked in (
        ("auto_podcast", "自动生成播客", True),
        ("ai_generated", "采用AI生成内容", False),
        ("source_note", "来源说明", False),
    ):
        item = _object(declarations[name], {"label", "default_checked", "evidence"})
        _exact(item["label"], label)
        _exact(item["default_checked"], checked)
        _exact(item["evidence"], "visual_observed")
    _exact(declarations["locator_status"], "pending_dom")
    _exact(declarations["readback_status"], "pending_dom")

    actions = _object(rules["actions"], {"draft_save", "preview", "schedule_publish"})
    for name, label in (
        ("draft_save", "存草稿"),
        ("preview", "预览"),
        ("schedule_publish", "定时发布"),
    ):
        if name == "draft_save" and version == _SERVER_SAVE_VERSION:
            item = _object(actions[name], {
                "label", "role", "locator_kind", "count_required",
                "evidence", "locator_status",
            })
            for key, expected in {
                "label": label, "role": "button",
                "locator_kind": "role_button_exact", "count_required": 1,
                "evidence": "current_editor_dom",
                "locator_status": "unique_visible_enabled",
            }.items():
                _exact(item[key], expected)
        else:
            item = _object(actions[name], {"label", "evidence", "locator_status"})
            _exact(item["label"], label)
            _exact(item["evidence"], "visual_observed")
            _exact(item["locator_status"], "pending_dom")

    boundary = _object(rules["submit_boundary"], {
        "locator", "locator_evidence", "label", "label_evidence",
        "count_required", "uniqueness_status", "kind", "coordinate_allowed",
        "status",
    })
    _exact(boundary["locator"], 'button[data-testid="publish-btn"]')
    _exact(boundary["locator_evidence"], "current_editor_dom")
    _exact(boundary["label"], "发布")
    _exact(boundary["label_evidence"], "visual_observed")
    _exact(boundary["count_required"], 1)
    _exact(boundary["uniqueness_status"], "passed")
    _exact(boundary["kind"], "potential_final_submit")
    _exact(boundary["coordinate_allowed"], False)
    _exact(boundary["status"], "dom_observed_not_clicked")

    _reject_sensitive(rules)
    canonical = json.dumps(
        rules, ensure_ascii=False, sort_keys=True, separators=(",", ":")
    ).encode("utf-8")
    expected = {
        _VERSION: _FINGERPRINT,
        _STABLE_VERSION: _STABLE_FINGERPRINT,
        _WAITED_VERSION: _WAITED_FINGERPRINT,
        _LONG_WAIT_VERSION: _LONG_WAIT_FINGERPRINT,
        _ALL_UNREADY_VERSION: _ALL_UNREADY_FINGERPRINT,
        _FOCUS_REPROBE_VERSION: _FOCUS_REPROBE_FINGERPRINT,
        _WINDOW_PROBE_VERSION: _WINDOW_PROBE_FINGERPRINT,
        _LIFECYCLE_VERSION: _LIFECYCLE_FINGERPRINT,
        _EDITOR_SHAPE_VERSION: _EDITOR_SHAPE_FINGERPRINT,
        _NATIVE_PASTE_VERSION: _NATIVE_PASTE_FINGERPRINT,
        _SERVER_SAVE_VERSION: _SERVER_SAVE_FINGERPRINT,
        _INTERMEDIATE_VERSION: _INTERMEDIATE_FINGERPRINT,
        _EARLIER_VERSION: _EARLIER_FINGERPRINT,
        _OLDER_VERSION: _OLDER_FINGERPRINT,
        _PREVIOUS_VERSION: _PREVIOUS_FINGERPRINT,
    }[version]
    if hashlib.sha256(canonical).hexdigest() != expected:
        raise ValueError(_ERROR)
    return rules


def _default_rule_path(version: str) -> Path:
    if version not in {_VERSION, _STABLE_VERSION, _WAITED_VERSION, _LONG_WAIT_VERSION, _ALL_UNREADY_VERSION, _FOCUS_REPROBE_VERSION, _WINDOW_PROBE_VERSION, _LIFECYCLE_VERSION, _EDITOR_SHAPE_VERSION, _NATIVE_PASTE_VERSION, _SERVER_SAVE_VERSION, _INTERMEDIATE_VERSION, _EARLIER_VERSION, _OLDER_VERSION, _PREVIOUS_VERSION}:
        raise ValueError(_ERROR)
    name = {
        _VERSION: _RULE_NAME,
        _STABLE_VERSION: "baijiahao-2026-12-06.1.json",
        _WAITED_VERSION: "baijiahao-2026-12-06.2.json",
        _LONG_WAIT_VERSION: "baijiahao-2026-12-06.3.json",
        _ALL_UNREADY_VERSION: "baijiahao-2026-12-06.4.json",
        _FOCUS_REPROBE_VERSION: "baijiahao-2026-12-06.5.json",
        _WINDOW_PROBE_VERSION: "baijiahao-2026-12-06.6.json",
        _LIFECYCLE_VERSION: "baijiahao-2026-12-06.7.json",
        _EDITOR_SHAPE_VERSION: "baijiahao-2026-12-06.8.json",
        _NATIVE_PASTE_VERSION: "baijiahao-2026-12-06.9.json",
        _SERVER_SAVE_VERSION: "baijiahao-2026-12-06.10.json",
        _INTERMEDIATE_VERSION: "baijiahao-2026-12-05.3.json",
        _EARLIER_VERSION: "baijiahao-2026-12-05.2.json",
        _OLDER_VERSION: "baijiahao-2026-12-05.1.json",
        _PREVIOUS_VERSION: "baijiahao-2026-12-02.3.json",
    }[version]
    frozen_root = getattr(sys, "_MEIPASS", None)
    if frozen_root:
        return Path(frozen_root) / "app" / "publishers" / "platform_rules" / name
    return Path(__file__).resolve().parent / "platform_rules" / name


def load_baijiahao_page_rules(*, path: Path | None = None,
                              version: str = _VERSION) -> dict[str, Any]:
    """Return only the frozen, reviewed editor rules."""
    try:
        raw = json.loads(
            (path or _default_rule_path(version)).read_text(encoding="utf-8"),
            object_pairs_hook=_reject_duplicate_keys,
            parse_constant=_reject_constant,
        )
    except (OSError, UnicodeError, json.JSONDecodeError) as exc:
        raise ValueError("Baijiahao page rules unavailable") from exc
    rules = _validate(raw)
    if rules["rules_version"] != version:
        raise ValueError(_ERROR)
    return rules


def require_baijiahao_page_rules_ready(rules: dict[str, Any]) -> None:
    """Authorize only the verified account-scoped editor contract."""
    _validate(rules)
