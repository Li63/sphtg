"""Reviewed Sohu editor rules for account-scoped online routing."""

from __future__ import annotations

import hashlib
import json
import sys
from pathlib import Path
from typing import Any


_RULE_NAME = "sohu.json"
_OLDER_VERSION = "2026-12-05.1"
_PRIOR_VERSION = "2026-12-05.2"
_LAST_VERSION = "2026-12-05.3"
_PREVIOUS_CURRENT_VERSION = "2026-12-06.1"
_VERSION = "2026-12-06.2"
_FINGERPRINTS = {
    "2026-12-02.2": "57093d5d029ec16e58acd589eab8b873826cf2e7dd35924ff9c73da62e990a18",
    _OLDER_VERSION: "9eabbc40700efd9b4c25467c6ea99a6a79d55d8a5dff473935468be3c68f9cbc",
    _PRIOR_VERSION: "a4615b11ad684835c1a6e0b100b675a7509126ca58475d5b71486e9203a9f1e7",
    _LAST_VERSION: "2c6abf0d0553cb6783f78ce1d12af62b5dc2b0fcc26fbf14032d3bb6f6698486",
    _PREVIOUS_CURRENT_VERSION: "97d97334d90cb573263e8103334aac919579ffbe9ac6a8bdd31dedfeec347774",
    _VERSION: "5eb5f053d7d8490e8d63c3835aaab6fd146fa5a1f19ad83c0eff815809c5852a",
}
_ERROR = "invalid Sohu page rules"


def _object(value: Any, keys: set[str]) -> dict[str, Any]:
    if not isinstance(value, dict) or set(value) != keys:
        raise ValueError(_ERROR)
    return value


def _exact(value: Any, expected: Any) -> None:
    if type(value) is not type(expected) or value != expected:
        raise ValueError(_ERROR)


def _one(value: Any) -> None:
    _exact(value, 1)


def _field(
    fields: dict[str, Any], name: str, *, selector: str,
    evidence: str, readback: str, required: bool | None = None,
    extra_keys: set[str] | None = None,
) -> None:
    keys = {"locator", "locator_evidence", "count", "readback"}
    keys.update(extra_keys or set())
    if required is not None:
        keys.add("required")
    field = _object(fields[name], keys)
    _exact(field["locator"], selector)
    _exact(field["locator_evidence"], evidence)
    _one(field["count"])
    _exact(field["readback"], readback)
    if required is not None:
        _exact(field["required"], required)


def _validate_sohu_rules(raw: Any) -> dict[str, Any]:
    if not isinstance(raw, dict) or raw.get("rules_version") not in _FINGERPRINTS:
        raise ValueError(_ERROR)
    version = raw["rules_version"]
    keys = {
        "schema_version", "platform", "rules_version", "status", "routes",
        "identity", "fields", "submit_boundary",
    }
    if version in {_VERSION, _PREVIOUS_CURRENT_VERSION, _LAST_VERSION, _PRIOR_VERSION, _OLDER_VERSION}:
        keys.add("management_entry")
    if version in {_VERSION, _PREVIOUS_CURRENT_VERSION, _LAST_VERSION, _PRIOR_VERSION}:
        keys.add("post_submit_observation")
    rules = _object(raw, keys)
    _exact(rules["schema_version"], 1)
    _exact(rules["platform"], "sohu")
    _exact(rules["rules_version"], version)
    _exact(rules["status"], "reviewed_ready")
    if version in {_VERSION, _PREVIOUS_CURRENT_VERSION, _LAST_VERSION, _PRIOR_VERSION, _OLDER_VERSION}:
        entry = _object(rules["management_entry"], {
            "direct_selector", "exact_visible_labels", "locator_evidence",
            "count", "readback",
        })
        _exact(entry["direct_selector"],
               'button[report-attr*="content-button-publish"],a[href*="news/addarticle"],a[href*="contentManagement/news/addarticle"]')
        _exact(entry["exact_visible_labels"], ["发布内容"])
        _exact(entry["locator_evidence"], "current_management_page_visual_and_online_probe")
        _one(entry["count"])
        _exact(entry["readback"], "unique_editor_title_and_body_after_entry")
    if version in {_VERSION, _PREVIOUS_CURRENT_VERSION, _LAST_VERSION, _PRIOR_VERSION}:
        observation_keys = {"timeout_seconds", "evidence"}
        if version in {_VERSION, _PREVIOUS_CURRENT_VERSION}:
            observation_keys.add("error_source")
        if version == _VERSION:
            observation_keys.update({"management_list_wait_seconds", "published_result", "review_pending_result"})
        observation = _object(rules["post_submit_observation"], observation_keys)
        _exact(observation["timeout_seconds"], 120)
        _exact(observation["evidence"], "loaded_destination_after_final_click")
        if version in {_VERSION, _PREVIOUS_CURRENT_VERSION}:
            _exact(observation["error_source"], "current_visible_alert_only")
        if version == _VERSION:
            _exact(observation["management_list_wait_seconds"], 25)
            _exact(observation["published_result"], "exact_public_article_row_only")
            _exact(observation["review_pending_result"], "unknown_until_published")

    routes = _object(rules["routes"], {"editor_path", "accepted_query_shapes"})
    _exact(
        routes["editor_path"],
        "/mpfe/v4/contentManagement/news/addarticle?contentStatus=1",
    )
    _exact(routes["accepted_query_shapes"], ["contentStatus=1", "pcm_scm_spm_only"])
    identity_keys = {"status", "readback"}
    if version in {_VERSION, _PREVIOUS_CURRENT_VERSION, _LAST_VERSION}:
        identity_keys.add("child_binding")
    identity = _object(rules["identity"], identity_keys)
    _exact(identity["status"], "verified_parent_target")
    _exact(identity["readback"], "verified_subject_before_each_write")
    if version in {_VERSION, _PREVIOUS_CURRENT_VERSION, _LAST_VERSION}:
        _exact(identity["child_binding"], {
            "source": "saved_session_list_v2_unique_parent_child",
            "saved_in": "publish_record_extra_before_first_write",
            "claim_snapshot": "runtime_domain_separated_child_id_digest",
            "write_guard": "same_parent_child_card_before_each_write_and_submit",
            "missing_id": "stop_before_first_write",
        })

    fields = _object(rules["fields"], {
        "title", "body", "summary", "cover", "creation_declaration",
    })
    _field(
        fields, "title", selector="input[placeholder*='请输入标题']:visible",
        evidence="current_editor_candidate", readback="exact_value",
    )
    _field(
        fields, "body", selector=".ql-editor[contenteditable='true']:visible",
        evidence="current_editor_dom",
        readback="editor_dom_ordered_text_and_image_optional_quill_model",
        extra_keys={"image_upload"},
    )
    upload = _object(fields["body"]["image_upload"], {
        "toolbar_locator", "popup_locator", "file_input_locator",
        "file_input_visibility", "image_widget_locator", "widget_ui_text",
        "image_readback",
    })
    _exact(upload["toolbar_locator"], ".ql-toolbar:visible button.ql-image:visible")
    _exact(upload["popup_locator"], ".win-mask:visible")
    _exact(upload["file_input_locator"],
           ".main > .local-upload > .upload-area > .upload-button > input[type=file]")
    _exact(upload["file_input_visibility"], "attached_inside_visible_parent")
    _exact(upload["image_widget_locator"], ".ql-image-container")
    _exact(upload["widget_ui_text"], ["编辑", "点击添加图片描述（最多60个字）"])
    _exact(upload["image_readback"], "unique_loaded_same_host_sample_pixels")
    _field(
        fields, "summary", selector="textarea.abstract-main-textarea:visible",
        evidence="current_editor_candidate", readback="exact_value", required=False,
    )

    cover = _object(fields["cover"], {
        "locator", "locator_evidence", "count", "file_input_status",
        "file_input_locator_status", "file_input_locator", "preview_status", "overlay", "required",
    })
    _exact(cover["locator"], ".cover-button:visible")
    _exact(cover["locator_evidence"], "current_editor_dom")
    _one(cover["count"])
    _exact(cover["file_input_status"], "verified_unique_current_editor_dom")
    _exact(cover["file_input_locator_status"], "verified_unique_current_editor_dom")
    _exact(cover["file_input_locator"], ".el-dialog[role='dialog']:visible .upload-area .upload-button input#new-file[type='file']")
    _exact(cover["preview_status"], "verified_one_sample")
    overlay = _object(cover["overlay"], {
        "default_tab_label", "upload_tab_label", "thumbnail_selection",
        "selection_readback", "confirmation_label", "page_preview_locator",
        "page_preview_readback",
    })
    _exact(overlay["default_tab_label"], "正文图片")
    _exact(overlay["upload_tab_label"], "本地上传")
    _exact(overlay["thumbnail_selection"], "unique_candidate_overlay_click")
    _exact(overlay["selection_readback"], "selected_count_one")
    _exact(overlay["confirmation_label"], "确定")
    _exact(overlay["page_preview_locator"], ".pic-cover")
    _exact(overlay["page_preview_readback"], "same_domain_transformed_background_and_sample_pixels")
    _exact(cover["required"], False)

    declaration = _object(fields["creation_declaration"], {
        "labels", "locator_evidence", "count_per_exact_label",
        "radio_count_per_label", "readback", "required",
    })
    _exact(declaration["labels"], ["无需声明", "含有AI生成内容"])
    _exact(declaration["locator_evidence"], "current_editor_dom")
    _one(declaration["count_per_exact_label"])
    _one(declaration["radio_count_per_label"])
    _exact(declaration["readback"], "selected_radio_within_exact_label")
    _exact(declaration["required"], False)

    boundary = _object(rules["submit_boundary"], {
        "locator", "label", "locator_evidence", "count", "kind",
        "coordinate_allowed",
    })
    _exact(
        boundary["locator"],
        "li[report-attr*='content-button-commit']:not([report-attr*='commitdraft']):visible",
    )
    _exact(boundary["label"], "发布")
    _exact(boundary["locator_evidence"], "current_editor_dom")
    _one(boundary["count"])
    _exact(boundary["kind"], "potential_final_submit")
    _exact(boundary["coordinate_allowed"], False)

    canonical = json.dumps(
        rules, ensure_ascii=False, sort_keys=True, separators=(",", ":")
    ).encode("utf-8")
    if hashlib.sha256(canonical).hexdigest() != _FINGERPRINTS[version]:
        raise ValueError(_ERROR)
    return rules


def _reject_duplicate_keys(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    result: dict[str, Any] = {}
    for key, value in pairs:
        if key in result:
            raise ValueError(_ERROR)
        result[key] = value
    return result


def _default_rule_path(version: str) -> Path:
    name = {
        _VERSION: _RULE_NAME,
        _PREVIOUS_CURRENT_VERSION: "sohu-2026-12-06.1.json",
        _LAST_VERSION: "sohu-2026-12-05.3.json",
        _PRIOR_VERSION: "sohu-2026-12-05.2.json",
        _OLDER_VERSION: "sohu-2026-12-05.1.json",
        "2026-12-02.2": "sohu-2026-12-02.2.json",
    }[version]
    frozen_root = getattr(sys, "_MEIPASS", None)
    if frozen_root:
        return Path(frozen_root) / "app" / "publishers" / "platform_rules" / name
    return Path(__file__).resolve().parent / "platform_rules" / name


def load_sohu_page_rules(*, path: Path | None = None,
                         version: str = _VERSION) -> dict[str, Any]:
    """Load only the reviewed candidate, failing before any page mutation."""
    try:
        if version not in _FINGERPRINTS:
            raise ValueError(_ERROR)
        raw = json.loads(
            (path or _default_rule_path(version)).read_text(encoding="utf-8"),
            object_pairs_hook=_reject_duplicate_keys,
        )
    except (OSError, UnicodeError, json.JSONDecodeError) as exc:
        raise ValueError("Sohu page rules unavailable") from exc
    rules = _validate_sohu_rules(raw)
    if path is None and rules["rules_version"] != version:
        raise ValueError(_ERROR)
    return rules


def require_sohu_local_prefill_ready(rules: dict[str, Any]) -> None:
    """Authorize only the reviewed account-scoped editor contract.

    Candidate order: verify editor route, account and blank draft; write/read
    title; paste/read Quill model; optionally write/read summary and cover;
    select/read declaration; stop at unique submit control. Never click it.
    """
    _validate_sohu_rules(rules)
    if (
        rules["identity"]["status"] != "verified_parent_target"
        or rules["fields"]["cover"]["file_input_status"] != "verified_unique_current_editor_dom"
        or rules["fields"]["cover"]["file_input_locator_status"] != "verified_unique_current_editor_dom"
        or rules["fields"]["cover"]["preview_status"] != "verified_one_sample"
    ):
        raise ValueError("Sohu real prefill evidence pending")
