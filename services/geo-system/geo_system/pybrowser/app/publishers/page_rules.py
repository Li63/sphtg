"""Static, bounded page rules for the Toutiao local pre-submit survey.

Candidate rules are never an authority for a production final-submit action.
The loader rejects unknown keys so a JSON edit cannot add executable steps,
credentials, URLs, or a stored publish coordinate.
"""

from __future__ import annotations

import hashlib
import json
import re
import sys
from datetime import date
from pathlib import Path
from typing import Any


_RULE_NAME = "toutiao.json"
_BASELINE_VERSION = "2026-11-23.2"
_BASELINE_FINGERPRINT = "946447761c3941f50789c95bd833561b08bf7efe3ad5d646417e0cb67d641d4c"
_PREVIOUS_VERSION = "2026-11-27.2"
_PREVIOUS_FINGERPRINT = "4e8c57898136809c60362747840aa19664e9d6a14b568c3d30727ff4ece1b09a"
_EARLIER_VERSION = "2026-12-05.1"
_EARLIER_FINGERPRINT = "13b6182cc4e956fb7b3126da2f43f421c67ac2b52a16da2427cbc8f63281dfcf"
_INTERMEDIATE_VERSION = "2026-12-05.2"
_INTERMEDIATE_FINGERPRINT = "025de1a7997dc175702c9dc037deff434a773f67881deb19e39fb4c65354498a"
_PRIOR_VERSION = "2026-12-05.3"
_PRIOR_FINGERPRINT = "cab0dbb37eabff05eb58fa96fb6682e30a048c936214270e00116461f420f094"
_FOUR_VERSION = "2026-12-05.4"
_FOUR_FINGERPRINT = "a0ae97b7c11336aac8488390eebb74978cb2da007bfc752ca5d05a5f4e2d5647"
_FIVE_VERSION = "2026-12-05.5"
_FIVE_FINGERPRINT = "6cddf56dbab22fa7b08b4f805107755e2e8d325f04a7f3e218ddcee8579945e0"
_CURRENT_VERSION = "2026-12-06.1"
_STABLE_COVER_VERSION = "2026-12-06.2"
_STABLE_COVER_FINGERPRINT = "9233d9e228d34d92bf2f21c03bd0ea735d87c9ce51feb5a0a99d376dc5d7a55f"
_CURRENT_FINGERPRINT = "ce7b40172ab368b898c1e84280a466ead21aa4874453e2eaabf9136a3f8fc14f"
_BASELINE_COVER_LABELS = ["单图", "三图", "无封面"]
_BASELINE_PERSONAL_LABEL = "个人观点，仅供参考"
_BASELINE_AI_LABEL = "引用AI"
_VERSION_RE = re.compile(r"\d{4}-\d{2}-\d{2}\.\d+\Z")
_ROUTE_RE = re.compile(r"/profile_v4/[a-z0-9/_-]*\Z")


def _expect_keys(value: Any, keys: set[str]) -> dict[str, Any]:
    if not isinstance(value, dict) or set(value) != keys:
        raise ValueError("invalid Toutiao page rules")
    return value


def _text(value: Any, *, maximum: int = 160) -> str:
    if not isinstance(value, str) or not value or len(value) > maximum:
        raise ValueError("invalid Toutiao page rules")
    if "://" in value or any(ord(char) < 32 or ord(char) == 127 for char in value):
        raise ValueError("invalid Toutiao page rules")
    return value


def _label(value: Any, *, maximum: int) -> str:
    label = _text(value, maximum=maximum)
    if label != label.strip() or any(char in label for char in "<>{}`") or any(
        token in label.lower() for token in ("javascript:", "data:", "onerror=", "onload=")
    ):
        raise ValueError("invalid Toutiao page rules")
    return label


def _version_key(version: str) -> tuple[date, int]:
    day_text, revision_text = version.rsplit(".", 1)
    try:
        return date.fromisoformat(day_text), int(revision_text)
    except ValueError as exc:
        raise ValueError("invalid Toutiao page rules") from exc


def _selector(value: Any) -> str:
    selector = _text(value, maximum=240)
    if any(token in selector.lower() for token in (
        "javascript:", "data:", "://", "url(", "eval(", "expression(",
    )) or any(char in selector for char in ";{}<>`"):
        raise ValueError("invalid Toutiao page rules")
    return selector


def _file_input_selector(value: Any, *, scopes: tuple[str, ...]) -> str:
    selector = _selector(value)
    parts = [part.strip() for part in selector.split(",")]
    suffix = " input[type='file'][accept*='image']"
    if not parts or any(part != scope + suffix for part, scope in zip(parts, scopes)) or len(parts) != len(scopes):
        raise ValueError("invalid Toutiao page rules")
    return selector


def _route(value: Any) -> str:
    route = _text(value)
    if not _ROUTE_RE.fullmatch(route):
        raise ValueError("invalid Toutiao page rules")
    return route


def _one(value: Any) -> None:
    if type(value) is not int or value != 1:
        raise ValueError("invalid Toutiao page rules")


def _exact(value: Any, expected: str) -> None:
    if value != expected:
        raise ValueError("invalid Toutiao page rules")


def _validate_toutiao_rules(raw: Any) -> dict[str, Any]:
    version = raw.get("rules_version") if isinstance(raw, dict) else None
    required_keys = {
        "schema_version", "platform", "rules_version", "status", "routes",
        "identity", "fields", "submit_boundary",
    }
    if version in {_STABLE_COVER_VERSION, _CURRENT_VERSION, _FIVE_VERSION, _FOUR_VERSION, _PRIOR_VERSION}:
        required_keys.add("confirmation_boundary")
    if version in {_STABLE_COVER_VERSION, _CURRENT_VERSION, _FIVE_VERSION, _FOUR_VERSION}:
        required_keys.add("post_submit_observation")
    rules = _expect_keys(raw, required_keys)
    if type(rules["schema_version"]) is not int or rules["schema_version"] != 1:
        raise ValueError("invalid Toutiao page rules")
    _exact(rules["platform"], "toutiao")
    version = _text(rules["rules_version"], maximum=32)
    if not _VERSION_RE.fullmatch(version):
        raise ValueError("invalid Toutiao page rules")
    version_key = _version_key(version)
    _exact(rules["status"], "candidate")

    route_keys = (
        {"editor_path"} if version_key >= _version_key("2026-11-25.1")
        else {"editor_path", "draft_path", "content_path_prefix"}
    )
    routes = _expect_keys(rules["routes"], route_keys)
    for path in routes.values():
        _route(path)
    _exact(routes["editor_path"], "/profile_v4/graphic/publish")

    identity = _expect_keys(rules["identity"], {
        "account_link_css", "evidence", "readback",
    })
    _exact(_selector(identity["account_link_css"]), "a[href*='/c/user/']")
    _exact(identity["evidence"], "current_editor_ax_and_dom")
    _exact(identity["readback"], "unique_official_subject_hash_durable_prewrite"
           if version in {_STABLE_COVER_VERSION, _CURRENT_VERSION, _FIVE_VERSION} else "unique_official_subject_hash_before_each_write")

    fields = _expect_keys(rules["fields"], {
        "title", "body", "image_toolbar", "cover", "declarations",
    })
    editor_evidence = (
        "current_editor_dom" if version_key >= _version_key("2026-11-25.1")
        else "source_candidate"
    )
    for name, readback in (
        ("title", "exact_value"),
        ("body", "ordered_text_images_nonheading_table_cell_kind"
         if version in {_STABLE_COVER_VERSION, _CURRENT_VERSION, _FIVE_VERSION, _FOUR_VERSION, _PRIOR_VERSION, _INTERMEDIATE_VERSION} else
         "ordered_text_images_nonheading_format"
         if version == _EARLIER_VERSION else "ordered_text_and_images"),
    ):
        keys = {"locator", "locator_evidence", "count", "readback"}
        if name == "body" and version in {_STABLE_COVER_VERSION, _CURRENT_VERSION}:
            keys.add("quote_wrapper_policy")
        field = _expect_keys(fields[name], keys)
        _selector(field["locator"])
        _exact(field["locator_evidence"], editor_evidence)
        _one(field["count"])
        _exact(field["readback"], readback)
        if name == "body" and version in {_STABLE_COVER_VERSION, _CURRENT_VERSION}:
            _exact(field["quote_wrapper_policy"], "single_direct_paragraph_strict")

    scoped_upload = version_key > _version_key(_BASELINE_VERSION)
    toolbar_keys = {"scope", "svg_path_prefix", "locator_evidence", "count", "readback"}
    if scoped_upload:
        toolbar_keys.update({"overlay_locator", "file_input_locator", "file_input_evidence"})
    toolbar = _expect_keys(fields["image_toolbar"], toolbar_keys)
    _exact(toolbar["scope"], "current_body_editor")
    prefix = _text(toolbar["svg_path_prefix"], maximum=64)
    if not re.fullmatch(r"[A-Za-z0-9 .,+-]+", prefix) or not prefix.startswith("M"):
        raise ValueError("invalid Toutiao page rules")
    _exact(toolbar["locator_evidence"], editor_evidence)
    _one(toolbar["count"])
    _exact(toolbar["readback"], "ordered_committed_body_images")
    if scoped_upload:
        if version_key >= _version_key("2026-11-25.1"):
            _exact(_selector(toolbar["overlay_locator"]), ".byte-drawer:visible")
            _exact(
                _selector(toolbar["file_input_locator"]),
                ".byte-drawer:visible .btn-upload-handle.upload-handler input[type='file'][accept*='image']",
            )
            _exact(toolbar["file_input_evidence"], "current_editor_dom")
        else:
            _exact(_selector(toolbar["overlay_locator"]),
                   ".byte-modal:visible, .byte-dialog:visible, [role='dialog']:visible")
            _file_input_selector(toolbar["file_input_locator"], scopes=(
                ".byte-modal:visible", ".byte-dialog:visible", "[role='dialog']:visible",
            ))
            _exact(toolbar["file_input_evidence"], "source_candidate")

    cover_keys = {
        "group_locator", "locator_evidence", "visible_labels", "label_evidence",
        "readback",
    }
    if scoped_upload:
        cover_keys.update({"overlay_locator", "file_input_locator", "file_input_evidence"})
    if version == _STABLE_COVER_VERSION:
        cover_keys.add("readback_stability")
    cover = _expect_keys(fields["cover"], cover_keys)
    _selector(cover["group_locator"])
    _exact(cover["locator_evidence"], editor_evidence)
    labels = cover["visible_labels"]
    if not isinstance(labels, list) or len(labels) != 3 or any(
        not isinstance(label, str) or not label or len(label) > 32
        for label in labels
    ) or len(set(labels)) != len(labels):
        raise ValueError("invalid Toutiao page rules")
    for label in labels:
        _label(label, maximum=32)
    # Fixed positions mean single / three / none. Reject reordered known labels.
    if set(labels) == set(_BASELINE_COVER_LABELS) and labels != _BASELINE_COVER_LABELS:
        raise ValueError("invalid Toutiao page rules")
    _exact(cover["label_evidence"], "current_page_ax")
    _exact(cover["readback"], "selected_radio_and_cover_thumbnail")
    if version == _STABLE_COVER_VERSION:
        stability = _expect_keys(cover["readback_stability"], {
            "timeout_seconds", "required_consecutive_matches", "on_unstable",
        })
        _exact(stability["timeout_seconds"], 15)
        _exact(stability["required_consecutive_matches"], 2)
        _exact(stability["on_unstable"], "stop_before_submit")
    if scoped_upload:
        _exact(_selector(cover["overlay_locator"]), ".byte-drawer:visible")
        if version_key >= _version_key("2026-11-25.1"):
            _exact(
                _selector(cover["file_input_locator"]),
                ".byte-drawer:visible .btn-upload-handle.upload-handler input[type='file'][accept*='image']",
            )
            _exact(cover["file_input_evidence"], "current_editor_dom")
        else:
            _file_input_selector(cover["file_input_locator"], scopes=(".byte-drawer:visible",))
            _exact(cover["file_input_evidence"], "source_candidate")

    declarations = _expect_keys(fields["declarations"], {
        "personal_opinion_label", "ai_label", "label_evidence", "readback",
    })
    personal_label = _label(declarations["personal_opinion_label"], maximum=48)
    ai_label = _label(declarations["ai_label"], maximum=48)
    if personal_label == ai_label or personal_label in labels or ai_label in labels:
        raise ValueError("invalid Toutiao page rules")
    if (
        labels != _BASELINE_COVER_LABELS
        or personal_label != _BASELINE_PERSONAL_LABEL
        or ai_label != _BASELINE_AI_LABEL
    ) and version_key <= _version_key(_BASELINE_VERSION):
        raise ValueError("invalid Toutiao page rules")
    _exact(declarations["label_evidence"], "current_page_ax")
    _exact(declarations["readback"], "checked_input_or_aria_or_component_state")

    boundary_keys = {
        "label", "label_evidence", "kind", "count", "coordinate_allowed",
    }
    if version_key >= _version_key("2026-11-27.2"):
        boundary_keys.update({"role", "name_match"})
    boundary = _expect_keys(rules["submit_boundary"], boundary_keys)
    if version_key >= _version_key("2026-11-27.2"):
        _exact(boundary["role"], "button")
        _exact(boundary["name_match"], "exact")
    _exact(boundary["label"], "预览并发布")
    _exact(boundary["label_evidence"], "current_page_ax")
    _exact(boundary["kind"], "potential_final_submit")
    _one(boundary["count"])
    if boundary["coordinate_allowed"] is not False:
        raise ValueError("invalid Toutiao page rules")
    if version in {_STABLE_COVER_VERSION, _CURRENT_VERSION, _FIVE_VERSION, _FOUR_VERSION, _PRIOR_VERSION}:
        confirm = _expect_keys(rules["confirmation_boundary"], {
            "context_css", "context_evidence", "confirm_labels", "back_label",
            "preview_label", "preview_button_css", "unverified_generic_ok", "count",
        })
        _exact(_selector(confirm["context_css"]), ".publish-footer.inline-editor")
        _exact(confirm["context_evidence"], "observed_inline_footer_variants")
        if confirm["confirm_labels"] != ["确认发布", "立即发布"]:
            raise ValueError("invalid Toutiao page rules")
        _exact(confirm["back_label"], "返回编辑")
        _exact(confirm["preview_label"], "预览")
        _exact(_selector(confirm["preview_button_css"]),
               "button.publish-btn.publish-btn-last")
        _exact(confirm["unverified_generic_ok"], "disallowed")
        _one(confirm["count"])
    if version in {_STABLE_COVER_VERSION, _CURRENT_VERSION, _FIVE_VERSION, _FOUR_VERSION}:
        observation = _expect_keys(rules["post_submit_observation"], {
            "timeout_seconds", "evidence",
        })
        _exact(observation["timeout_seconds"], 150)
        _exact(observation["evidence"], "loaded_destination_after_final_click")
    # The surveyed baseline and current reviewed candidate are immutable.
    # A changed rule must name a higher version for review.
    expected_fingerprint = {
        _BASELINE_VERSION: _BASELINE_FINGERPRINT,
        _PREVIOUS_VERSION: _PREVIOUS_FINGERPRINT,
        _EARLIER_VERSION: _EARLIER_FINGERPRINT,
        _INTERMEDIATE_VERSION: _INTERMEDIATE_FINGERPRINT,
        _PRIOR_VERSION: _PRIOR_FINGERPRINT,
        _FOUR_VERSION: _FOUR_FINGERPRINT,
        _FIVE_VERSION: _FIVE_FINGERPRINT,
        _CURRENT_VERSION: _CURRENT_FINGERPRINT,
        _STABLE_COVER_VERSION: _STABLE_COVER_FINGERPRINT,
    }.get(version)
    if expected_fingerprint is not None:
        canonical = json.dumps(
            rules, ensure_ascii=False, sort_keys=True, separators=(",", ":")
        ).encode("utf-8")
        if hashlib.sha256(canonical).hexdigest() != expected_fingerprint:
            raise ValueError("invalid Toutiao page rules")
    return rules


def _default_rule_path(version: str) -> Path:
    if version not in {_STABLE_COVER_VERSION, _CURRENT_VERSION, _FIVE_VERSION, _FOUR_VERSION, _PRIOR_VERSION, _INTERMEDIATE_VERSION, _EARLIER_VERSION, _PREVIOUS_VERSION}:
        raise ValueError("invalid Toutiao page rules")
    name = {
        _CURRENT_VERSION: _RULE_NAME,
        _STABLE_COVER_VERSION: "toutiao-2026-12-06.2.json",
        _FIVE_VERSION: "toutiao-2026-12-05.5.json",
        _FOUR_VERSION: "toutiao-2026-12-05.4.json",
        _PRIOR_VERSION: "toutiao-2026-12-05.3.json",
        _INTERMEDIATE_VERSION: "toutiao-2026-12-05.2.json",
        _EARLIER_VERSION: "toutiao-2026-12-05.1.json",
        _PREVIOUS_VERSION: "toutiao-2026-11-27.2.json",
    }[version]
    frozen_root = getattr(sys, "_MEIPASS", None)
    if frozen_root:
        return Path(frozen_root) / "app" / "publishers" / "platform_rules" / name
    return Path(__file__).resolve().parent / "platform_rules" / name


def load_toutiao_page_rules(*, path: Path | None = None,
                            version: str = _CURRENT_VERSION) -> dict[str, Any]:
    """Load a versioned candidate; fail closed before any local page mutation."""
    try:
        raw = json.loads((path or _default_rule_path(version)).read_text(encoding="utf-8"))
    except (OSError, UnicodeError, json.JSONDecodeError) as exc:
        raise ValueError("Toutiao page rules unavailable") from exc
    rules = _validate_toutiao_rules(raw)
    if path is None and rules["rules_version"] != version:
        raise ValueError("invalid Toutiao page rules")
    return rules
