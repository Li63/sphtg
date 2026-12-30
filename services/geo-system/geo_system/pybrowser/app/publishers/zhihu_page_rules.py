"""Bounded candidate selectors for Zhihu local editor investigation.

This file only validates data for pre-submit work. It never authorizes a final
publish click, credential transport, or a production route switch.
"""

from __future__ import annotations

import hashlib
import json
import re
import sys
from datetime import date
from pathlib import Path
from typing import Any


_RULE_NAME = "zhihu.json"
_BASELINE_VERSION = "2026-11-25.1"
_BASELINE_FINGERPRINT = "891d1cd1101bd83510227339cc73704f85e22f086f9e0d5474588f188bf451cb"
_ROUTE_VERSION = "2026-11-25.2"
_ROUTE_FINGERPRINT = "5fea970a7c8427ac872d973629d8f9676d92113d740994f121709cb7e42c0254"
_HIDDEN_COVER_VERSION = "2026-11-25.3"
_HIDDEN_COVER_FINGERPRINT = "a1796c6a0f73cc6d835a97a62b407db8dd0a7cc91b941547a339ba3497225cfc"
_CURRENT_VERSION = "2026-11-25.4"
_CURRENT_FINGERPRINT = "cfa67360dee50443f5a6866b553a1311fbf14bd15439aecf89bd1ba7e5605e16"
_COVER_FIRST_VERSION = "2026-11-25.5"
_COVER_FIRST_FINGERPRINT = "9fd66b1006d57f57aca6173c6dc0cf2894b7a2b06d5fe3b332a5e01d0ace9f83"
_COVER_AUTOSAVE_VERSION = "2026-11-26.1"
_COVER_AUTOSAVE_FINGERPRINT = "944cfd91081e29c727c84cb57420d34b84d142e5ba723e01ddfa235fc32cd879"
_BODY_IMAGE_MODAL_VERSION = "2026-11-26.2"
_BODY_IMAGE_MODAL_FINGERPRINT = "7f776b6dd59f7abca1c3ac5edbc1712e9f73ad1e9465a22d59ff038f27a3d6a9"
_PLAIN_TEXT_VERSION = "2026-11-26.3"
_PLAIN_TEXT_FINGERPRINT = "c5cd578b435551625bb89faafb92be79efe94244f314619d3aa220593f2eec25"
_SUPPORTED_VERSIONS = frozenset({
    _BASELINE_VERSION, _ROUTE_VERSION, _HIDDEN_COVER_VERSION,
    _CURRENT_VERSION, _COVER_FIRST_VERSION, _COVER_AUTOSAVE_VERSION,
    _BODY_IMAGE_MODAL_VERSION, _PLAIN_TEXT_VERSION,
})
_VERSION_RE = re.compile(r"([0-9]{4}-[0-9]{2}-[0-9]{2})\.([1-9][0-9]*)\Z")
_ERROR = "invalid Zhihu page rules"


def _object(value: Any, keys: set[str]) -> dict[str, Any]:
    if not isinstance(value, dict) or set(value) != keys:
        raise ValueError(_ERROR)
    return value


def _exact(value: Any, expected: Any) -> None:
    if type(value) is not type(expected) or value != expected:
        raise ValueError(_ERROR)


def _one(value: Any) -> None:
    if type(value) is not int or value != 1:
        raise ValueError(_ERROR)


def _selector(value: Any, *, tag: str, required: tuple[str, ...], visible: bool) -> str:
    if not isinstance(value, str) or not value or len(value) > 180:
        raise ValueError(_ERROR)
    lowered = value.lower()
    if (
        not value.startswith(tag)
        or any(part not in value for part in required)
        or (":visible" in value) is not visible
        or any(token in lowered for token in (
            "javascript:", "data:", "http:", "https:", "url(", "eval(",
            "expression(", "import(", "fetch(", "script", "onerror", "onload",
        ))
        or any(char in value for char in ";{}<>\\\n\r\t\x00")
        or chr(96) in value
    ):
        raise ValueError(_ERROR)
    return value


def _version(value: Any) -> str:
    if not isinstance(value, str):
        raise ValueError(_ERROR)
    match = _VERSION_RE.fullmatch(value)
    if match is None:
        raise ValueError(_ERROR)
    try:
        day = date.fromisoformat(match.group(1))
        revision = int(match.group(2))
        baseline_day, baseline_revision = date(2026, 11, 25), 1
        if (day, revision) < (baseline_day, baseline_revision):
            raise ValueError(_ERROR)
    except ValueError as exc:
        raise ValueError(_ERROR) from exc
    return value


def _validate_zhihu_rules(raw: Any) -> dict[str, Any]:
    rules = _object(raw, {
        "schema_version", "platform", "rules_version", "status",
        "routes", "identity", "fields", "submit_boundary",
    })
    _exact(rules["schema_version"], 1)
    _exact(rules["platform"], "zhihu")
    version = _version(rules["rules_version"])
    if version not in _SUPPORTED_VERSIONS:
        raise ValueError(_ERROR)
    _exact(rules["status"], "candidate")

    route_keys = {"editor_path"} if version == _BASELINE_VERSION else {
        "editor_path", "saved_editor_path_shape",
    }
    routes = _object(rules["routes"], route_keys)
    _exact(routes["editor_path"], "/write")
    if version != _BASELINE_VERSION:
        _exact(routes["saved_editor_path_shape"], "/p/<opaque>/edit")

    identity = _object(rules["identity"], {"method", "evidence", "readback"})
    _exact(identity["method"], "verified_person_id_hash")
    _exact(identity["evidence"], "current_local_editor")
    _exact(identity["readback"], "same_subject_before_each_write")

    plain_text_only = version not in {
        _BASELINE_VERSION, _ROUTE_VERSION, _HIDDEN_COVER_VERSION,
        _CURRENT_VERSION, _COVER_FIRST_VERSION, _COVER_AUTOSAVE_VERSION,
        _BODY_IMAGE_MODAL_VERSION,
    }
    has_body_image_modal = version == _BODY_IMAGE_MODAL_VERSION
    field_keys = {"title", "body"}
    if not plain_text_only:
        field_keys.update({"quote_toolbar", "image_toolbar", "cover"})
    if has_body_image_modal:
        field_keys.add("body_image_upload")
    fields = _object(rules["fields"], field_keys)
    field_contracts = {
        "title": ("textarea", ("placeholder", "标题"), "exact_value"),
        "body": (
            ".", ("DraftEditor",),
            "exact_normalized_visible_text" if plain_text_only
            else "ordered_text_paragraphs_quotes_images",
        ),
    }
    if not plain_text_only:
        field_contracts.update({
            "quote_toolbar": ("button", ("aria-label", "引用"), "quote_block_count_and_order"),
            "image_toolbar": ("button", ("aria-label", "图片"), "ordered_committed_body_images"),
        })
    for name, (tag, required, readback) in field_contracts.items():
        field = _object(fields[name], {"locator", "locator_evidence", "count", "readback"})
        _selector(field["locator"], tag=tag, required=required, visible=True)
        _exact(field["locator_evidence"], "current_editor_dom")
        _one(field["count"])
        _exact(field["readback"], readback)
    if has_body_image_modal:
        body_image = _object(fields["body_image_upload"], {
            "modal_locator", "input_locator", "locator_evidence", "count",
        })
        _exact(body_image["modal_locator"], ".Modal-content:visible")
        _exact(
            body_image["input_locator"],
            'input[type="file"][accept*="image"]',
        )
        _exact(body_image["locator_evidence"], "current_image_dialog_dom")
        _one(body_image["count"])

    if not plain_text_only:
        cover_keys = {
            "input_locator", "owner_locator", "locator_evidence", "count",
            "readback", "readback_evidence",
        }
        if version not in {_BASELINE_VERSION, _ROUTE_VERSION}:
            cover_keys.add("saved_variant")
        if version not in {_BASELINE_VERSION, _ROUTE_VERSION, _HIDDEN_COVER_VERSION}:
            cover_keys.add("saved_visible_variant")
        has_cover_first = version not in {
            _BASELINE_VERSION, _ROUTE_VERSION, _HIDDEN_COVER_VERSION, _CURRENT_VERSION,
        }
        has_cover_autosave = version not in {
            _BASELINE_VERSION, _ROUTE_VERSION, _HIDDEN_COVER_VERSION,
            _CURRENT_VERSION, _COVER_FIRST_VERSION,
        }
        if has_cover_first:
            cover_keys.add("fill_order")
        if has_cover_autosave:
            cover_keys.add("route_after_file_before_title")
        cover = _object(fields["cover"], cover_keys)
        if has_cover_first:
            _exact(cover["fill_order"], "before_title")
        if has_cover_autosave:
            _exact(
                cover["route_after_file_before_title"],
                "may_autosave_to_saved_editor",
            )
        _selector(cover["input_locator"], tag="input", required=("UploadPicture-input",), visible=False)
        _selector(
            cover["owner_locator"], tag="label",
            required=("UploadPicture-wrapper",), visible=True,
        )
        _exact(cover["locator_evidence"], "current_editor_dom")
        _one(cover["count"])
        _exact(cover["readback"], "unique_loaded_preview")
        if cover["readback_evidence"] not in {"pending_write", "current_editor_write"}:
            raise ValueError(_ERROR)
        if version == _BASELINE_VERSION:
            _exact(cover["readback_evidence"], "pending_write")
        if version not in {_BASELINE_VERSION, _ROUTE_VERSION}:
            saved_variant_keys = {
                "owner_locator", "container_relation", "placeholder_icon_locator",
                "preview_scope",
            }
            if has_cover_autosave:
                saved_variant_keys.add("placeholder_image_evidence")
            variant = _object(cover["saved_variant"], saved_variant_keys)
            if has_cover_autosave:
                _exact(variant["placeholder_image_evidence"], "non_zhimg_host")
            _selector(
                variant["owner_locator"], tag="label",
                required=("UploadPicture-wrapper",), visible=False,
            )
            _exact(variant["owner_locator"], "label.UploadPicture-wrapper")
            _exact(variant["container_relation"], "parent")
            _selector(
                variant["placeholder_icon_locator"], tag="img",
                required=("css-1n3bltk",), visible=False,
            )
            _exact(variant["placeholder_icon_locator"], "img.css-1n3bltk")
            _exact(variant["preview_scope"], "parent_loaded_zhimg")
        if version not in {_BASELINE_VERSION, _ROUTE_VERSION, _HIDDEN_COVER_VERSION}:
            visible_variant = _object(cover["saved_visible_variant"], {
                "owner_locator", "container_relation", "placeholder_icon_count",
                "preview_scope",
            })
            _selector(
                visible_variant["owner_locator"], tag="label",
                required=("UploadPicture-wrapper",), visible=True,
            )
            _exact(visible_variant["owner_locator"], "label.UploadPicture-wrapper:visible")
            _exact(visible_variant["container_relation"], "parent")
            _exact(visible_variant["placeholder_icon_count"], 0)
            _exact(visible_variant["preview_scope"], "parent_loaded_zhimg")

    boundary = _object(rules["submit_boundary"], {
        "locator", "label", "locator_evidence", "kind",
        "count", "coordinate_allowed",
    })
    _selector(
        boundary["locator"], tag="button",
        required=("Button--primary",), visible=True,
    )
    _exact(boundary["label"], "发布")
    _exact(boundary["locator_evidence"], "current_editor_dom")
    _exact(boundary["kind"], "potential_final_submit")
    _one(boundary["count"])
    _exact(boundary["coordinate_allowed"], False)

    frozen_fingerprint = {
        _BASELINE_VERSION: _BASELINE_FINGERPRINT,
        _ROUTE_VERSION: _ROUTE_FINGERPRINT,
        _HIDDEN_COVER_VERSION: _HIDDEN_COVER_FINGERPRINT,
        _CURRENT_VERSION: _CURRENT_FINGERPRINT,
        _COVER_FIRST_VERSION: _COVER_FIRST_FINGERPRINT,
        _COVER_AUTOSAVE_VERSION: _COVER_AUTOSAVE_FINGERPRINT,
        _BODY_IMAGE_MODAL_VERSION: _BODY_IMAGE_MODAL_FINGERPRINT,
        _PLAIN_TEXT_VERSION: _PLAIN_TEXT_FINGERPRINT,
    }.get(version)
    if frozen_fingerprint is not None:
        canonical = json.dumps(
            rules, ensure_ascii=False, sort_keys=True, separators=(",", ":")
        ).encode("utf-8")
        if hashlib.sha256(canonical).hexdigest() != frozen_fingerprint:
            raise ValueError(_ERROR)
    return rules


def _default_rule_path() -> Path:
    frozen_root = getattr(sys, "_MEIPASS", None)
    if frozen_root:
        return Path(frozen_root) / "app" / "publishers" / "platform_rules" / _RULE_NAME
    return Path(__file__).resolve().parent / "platform_rules" / _RULE_NAME


def load_zhihu_page_rules(*, path: Path | None = None) -> dict[str, Any]:
    """Load a candidate for local pre-submit use, failing before mutation."""
    try:
        raw = json.loads((path or _default_rule_path()).read_text(encoding="utf-8"))
    except (OSError, UnicodeError, json.JSONDecodeError) as exc:
        raise ValueError("Zhihu page rules unavailable") from exc
    return _validate_zhihu_rules(raw)
