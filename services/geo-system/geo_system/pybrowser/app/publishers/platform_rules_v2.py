"""Shared, data-driven validation for schema-version 2 platform rules."""

from __future__ import annotations

import json
import math
import re
import sys
from pathlib import Path
from typing import Any


V2_VERSION_RE = re.compile(r"^v2\.\d{8}\.[1-9]\d*$")
SUPPORTED_V2_PLATFORMS = frozenset({"sohu", "baijiahao", "zhihu", "toutiao"})

_TOP_LEVEL_KEYS = {
    "schema_version",
    "platform",
    "rules_version",
    "status",
    "routes",
    "timeouts",
    "steps",
    "selectors",
    "labels",
    "policies",
    "platform_specific",
}
_SENSITIVE_KEY_PARTS = (
    "cookie",
    "password",
    "credential",
    "secret",
    "token",
    "script",
)
_COORDINATE_OR_ACTION_KEYS = {"x", "y", "left", "top", "click", "url", "href", "src"}
_COORDINATE_KEY_PARTS = ("coord", "click", "offset_x", "offset_y", "clientx", "clienty", "pagex", "pagey")
_UNSAFE_STRING_PARTS = (
    "javascript:",
    "data:",
    "vbscript:",
    "<script",
    "eval(",
    "expression(",
    "url(",
)
_EVENT_HANDLER_RE = re.compile(r"\bon[a-z]+\s*=", re.IGNORECASE)
_EXTERNAL_SELECTOR_RE = re.compile(
    r"(?:href|src|action)\s*[*^$|~]?=\s*['\"]?\s*(?:https?:|//|ftp:|javascript:|data:)",
    re.IGNORECASE,
)
_SELECTOR_FORBIDDEN_CHARS = frozenset(";{}<>`\\")
_ERROR = "invalid platform v2 rules"

_PLATFORM_ROUTE_PREFIXES: dict[str, tuple[str, ...]] = {
    "sohu": ("/mpfe/", "/a/"),
    "baijiahao": ("/builder/rc/", "/s"),
    "zhihu": ("/write", "/p/"),
    "toutiao": ("/profile_v4/", "/item/"),
}
_PLATFORM_ROUTE_KEYS: dict[str, frozenset[str]] = {
    "sohu": frozenset({"editor_path", "manage_path", "success_path_patterns"}),
    "baijiahao": frozenset({"editor_path", "settings_path", "content_path", "success_path_patterns"}),
    "zhihu": frozenset({"editor_path", "saved_editor_path_pattern", "success_path_patterns"}),
    "toutiao": frozenset({"editor_path", "articles_path", "success_path_patterns"}),
}
_PLATFORM_STEP_NAMES: dict[str, frozenset[str]] = {
    "sohu": frozenset({"management_entry", "title", "body", "summary", "cover", "declaration", "submit", "confirm"}),
    "baijiahao": frozenset({"title", "body", "cover", "declaration", "draft_save", "submit", "confirm"}),
    "zhihu": frozenset({"title", "body", "cover", "declaration", "submit", "confirm"}),
    "toutiao": frozenset({"title", "body", "cover", "image_toolbar", "declarations", "submit", "confirm"}),
}
_ALLOWED_TIMEOUT_KEYS = frozenset({
    "navigation_s", "editor_ready_s", "field_s", "upload_s",
    "publish_button_s", "confirm_dialog_s", "post_submit_observation_s",
})
_PLATFORM_POLICY_KEYS: dict[str, frozenset[str]] = {
    "sohu": frozenset({"accept_review_pending_as_success", "dismiss_overlays_before_submit", "allow_draft_clear", "strict_structure_readback"}),
    "baijiahao": frozenset({"accept_review_pending_as_success", "strict_structure_readback", "dismiss_overlays_before_submit"}),
    "zhihu": frozenset({"allow_draft_clear", "dismiss_overlays_before_submit", "accept_review_pending_as_success", "strict_structure_readback"}),
    "toutiao": frozenset({"cover_fallback_to_none", "accept_review_pending_as_success", "strict_structure_readback", "allow_draft_clear"}),
}
_PLATFORM_SPECIFIC_KEYS: dict[str, frozenset[str]] = {
    "sohu": frozenset({"title_min_len", "title_max_len", "management_list_max_rows", "review_pending_status_selectors"}),
    "baijiahao": frozenset({"title_max_len", "body_iframe_selector", "allow_native_paste_fallback", "publish_api_path_keywords"}),
    "zhihu": frozenset({"body_mode", "title_max_len", "backdrop_selector", "body_image_modal_selector"}),
    "toutiao": frozenset({
        "title_min_len", "title_max_len", "toolbar_image_svg_prefixes",
        "confirmation_footer_css", "confirmation_required",
        "postsubmit_row_css", "postsubmit_title_css", "postsubmit_state_css", "postsubmit_account_css",
    }),
}


def is_v2_rules_version(version: str) -> bool:
    """Return whether *version* names a schema-version 2 rule release."""
    return isinstance(version, str) and V2_VERSION_RE.fullmatch(version) is not None


def _reject_duplicate_keys(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    result: dict[str, Any] = {}
    for key, value in pairs:
        if key in result:
            raise ValueError(_ERROR)
        result[key] = value
    return result


def _reject_constant(_value: str) -> None:
    raise ValueError(_ERROR)


def _validate_safe_tree(value: Any) -> None:
    if isinstance(value, dict):
        for key, nested in value.items():
            if not isinstance(key, str):
                raise ValueError(_ERROR)
            lowered_key = key.lower()
            if (
                any(part in lowered_key for part in _SENSITIVE_KEY_PARTS)
                or lowered_key in _COORDINATE_OR_ACTION_KEYS
                or any(part in lowered_key for part in _COORDINATE_KEY_PARTS)
                or lowered_key.endswith(("_x", "_y"))
            ):
                raise ValueError(_ERROR)
            _validate_safe_tree(nested)
        return
    if isinstance(value, list):
        for nested in value:
            _validate_safe_tree(nested)
        return
    if isinstance(value, str):
        lowered = value.lower()
        if (
            "://" in value
            or value.startswith("//")
            or any(part in lowered for part in _UNSAFE_STRING_PARTS)
            or _EVENT_HANDLER_RE.search(value) is not None
            or any("\x00" <= char <= "\x1f" for char in value)
        ):
            raise ValueError(_ERROR)
        return
    if isinstance(value, float) and not math.isfinite(value):
        raise ValueError(_ERROR)
    if value is not None and not isinstance(value, (bool, int, float)):
        raise ValueError(_ERROR)


def _mapping(value: Any, *, nonempty: bool = False) -> dict[str, Any]:
    if not isinstance(value, dict) or (nonempty and not value):
        raise ValueError(_ERROR)
    return value


def _validate_routes(value: Any, platform: str) -> None:
    routes = _mapping(value, nonempty=True)
    allowed_keys = _PLATFORM_ROUTE_KEYS[platform]
    allowed_prefixes = _PLATFORM_ROUTE_PREFIXES[platform]
    if not set(routes).issubset(allowed_keys):
        raise ValueError(_ERROR)
    for name, route in routes.items():
        if name == "success_path_patterns":
            if not isinstance(route, list) or not route:
                raise ValueError(_ERROR)
            for pattern in route:
                if not isinstance(pattern, str) or not any(
                    pattern.startswith(prefix) or pattern.startswith("^" + prefix)
                    for prefix in allowed_prefixes
                ):
                    raise ValueError(_ERROR)
            patterns = route
        elif name.endswith("_path_pattern"):
            if not isinstance(route, str) or not route.startswith("^/"):
                raise ValueError(_ERROR)
            if not any(route.startswith("^" + prefix) for prefix in allowed_prefixes):
                raise ValueError(_ERROR)
            patterns = [route]
        elif name.endswith("_path"):
            if (
                not isinstance(route, str)
                or not route.startswith("/")
                or route.startswith("//")
                or not any(route.startswith(prefix) for prefix in allowed_prefixes)
            ):
                raise ValueError(_ERROR)
            continue
        else:
            raise ValueError(_ERROR)
        for pattern in patterns:
            if (
                not isinstance(pattern, str)
                or not pattern
                or len(pattern) > 240
            ):
                raise ValueError(_ERROR)
            try:
                re.compile(pattern)
            except re.error as exc:
                raise ValueError(_ERROR) from exc


def _validate_timeouts(value: Any) -> None:
    timeouts = _mapping(value, nonempty=True)
    if not set(timeouts).issubset(_ALLOWED_TIMEOUT_KEYS):
        raise ValueError(_ERROR)
    for timeout in timeouts.values():
        if (
            isinstance(timeout, bool)
            or not isinstance(timeout, (int, float))
            or not math.isfinite(float(timeout))
            or not 1 <= timeout <= 180
        ):
            raise ValueError(_ERROR)


def _validate_steps(value: Any, platform: str) -> None:
    steps = _mapping(value, nonempty=True)
    if set(steps) != {"required_steps", "optional_steps", "on_optional_failure"}:
        raise ValueError(_ERROR)
    allowed_steps = _PLATFORM_STEP_NAMES[platform]
    required = steps["required_steps"]
    optional = steps["optional_steps"]
    on_failure = steps["on_optional_failure"]
    if not isinstance(required, list) or not required or not isinstance(optional, list):
        raise ValueError(_ERROR)
    if any(not isinstance(step, str) or step not in allowed_steps for step in required):
        raise ValueError(_ERROR)
    if any(not isinstance(step, str) or step not in allowed_steps for step in optional):
        raise ValueError(_ERROR)
    if len(set(required)) != len(required) or len(set(optional)) != len(optional):
        raise ValueError(_ERROR)
    if set(required) & set(optional):
        raise ValueError(_ERROR)
    if not {"title", "body", "submit"}.issubset(set(required)):
        raise ValueError(_ERROR)
    if on_failure not in {"log_diagnostic", "fail"}:
        raise ValueError(_ERROR)


def _validate_selectors(value: Any, platform: str) -> None:
    selectors = _mapping(value, nonempty=True)
    if not set(selectors).issubset(_PLATFORM_STEP_NAMES[platform]):
        raise ValueError(_ERROR)
    for fallbacks in selectors.values():
        if not isinstance(fallbacks, list) or not fallbacks:
            raise ValueError(_ERROR)
        for selector in fallbacks:
            if (
                not isinstance(selector, str)
                or not selector.strip()
                or len(selector) > 240
                or any(char in _SELECTOR_FORBIDDEN_CHARS for char in selector)
                or _EXTERNAL_SELECTOR_RE.search(selector) is not None
            ):
                raise ValueError(_ERROR)


def _validate_labels(value: Any, platform: str) -> None:
    labels = _mapping(value, nonempty=True)
    if not set(labels).issubset(_PLATFORM_STEP_NAMES[platform]):
        raise ValueError(_ERROR)
    for fallbacks in labels.values():
        if not isinstance(fallbacks, list) or not fallbacks:
            raise ValueError(_ERROR)
        if any(not isinstance(label, str) or not label.strip() for label in fallbacks):
            raise ValueError(_ERROR)


def _validate_policies(value: Any, platform: str) -> None:
    policies = _mapping(value, nonempty=True)
    if not set(policies).issubset(_PLATFORM_POLICY_KEYS[platform]):
        raise ValueError(_ERROR)
    if any(type(policy) is not bool for policy in policies.values()):
        raise ValueError(_ERROR)


def _validate_platform_specific(value: Any, platform: str) -> None:
    specific = _mapping(value, nonempty=True)
    if not set(specific).issubset(_PLATFORM_SPECIFIC_KEYS[platform]):
        raise ValueError(_ERROR)
    for key, item in specific.items():
        if key in {"title_min_len", "title_max_len"}:
            if type(item) is not int or not 1 <= item <= 300:
                raise ValueError(_ERROR)
        elif key == "management_list_max_rows":
            if type(item) is not int or not 1 <= item <= 500:
                raise ValueError(_ERROR)
        elif key in {"allow_native_paste_fallback", "confirmation_required"}:
            if type(item) is not bool:
                raise ValueError(_ERROR)
        elif key == "body_mode":
            if item not in {"rich", "plain"}:
                raise ValueError(_ERROR)
        elif key in {"toolbar_image_svg_prefixes", "publish_api_path_keywords"}:
            if not isinstance(item, list) or not item or any(
                not isinstance(v, str) or not v.strip() or len(v) > 120 for v in item
            ):
                raise ValueError(_ERROR)
        elif key.endswith("_css") or key.endswith("_selector"):
            if (
                not isinstance(item, str)
                or not item.strip()
                or len(item) > 240
                or any(char in _SELECTOR_FORBIDDEN_CHARS for char in item)
                or _EXTERNAL_SELECTOR_RE.search(item) is not None
            ):
                raise ValueError(_ERROR)
        elif key.endswith("_selectors"):
            if not isinstance(item, list) or not item:
                raise ValueError(_ERROR)
            for selector in item:
                if (
                    not isinstance(selector, str)
                    or not selector.strip()
                    or len(selector) > 240
                    or any(char in _SELECTOR_FORBIDDEN_CHARS for char in selector)
                    or _EXTERNAL_SELECTOR_RE.search(selector) is not None
                ):
                    raise ValueError(_ERROR)
    if (
        "title_min_len" in specific
        and "title_max_len" in specific
        and specific["title_min_len"] > specific["title_max_len"]
    ):
        raise ValueError(_ERROR)


def validate_platform_rules_v2(
    raw: Any, *, expected_platform: str | None = None,
) -> dict[str, Any]:
    """Validate the inert v2 rule schema without pinning page-specific values."""
    _validate_safe_tree(raw)
    if not isinstance(raw, dict) or set(raw) != _TOP_LEVEL_KEYS:
        raise ValueError(_ERROR)
    if type(raw["schema_version"]) is not int or raw["schema_version"] != 2:
        raise ValueError(_ERROR)
    platform = raw["platform"]
    if not isinstance(platform, str) or platform not in SUPPORTED_V2_PLATFORMS:
        raise ValueError(_ERROR)
    if expected_platform is not None and platform != expected_platform:
        raise ValueError(_ERROR)
    if not is_v2_rules_version(raw["rules_version"]):
        raise ValueError(_ERROR)
    if not isinstance(raw["status"], str) or raw["status"] not in {"active", "canary"}:
        raise ValueError(_ERROR)

    _validate_routes(raw["routes"], platform)
    _validate_timeouts(raw["timeouts"])
    _validate_steps(raw["steps"], platform)
    _validate_selectors(raw["selectors"], platform)
    _validate_labels(raw["labels"], platform)
    _validate_policies(raw["policies"], platform)
    _validate_platform_specific(raw["platform_specific"], platform)
    return raw


def _rules_directory() -> Path:
    frozen_root = getattr(sys, "_MEIPASS", None)
    if frozen_root:
        return Path(frozen_root) / "app" / "publishers" / "platform_rules"
    return Path(__file__).resolve().parent / "platform_rules"


def load_platform_rules_v2(
    platform: str, *, version: str | None = None, path: Path | None = None,
) -> dict[str, Any]:
    """Load one platform's v2 rules, preferring a version-pinned sidecar."""
    if platform not in SUPPORTED_V2_PLATFORMS:
        raise ValueError(_ERROR)
    if version is not None and not is_v2_rules_version(version):
        raise ValueError(_ERROR)

    selected_path = path
    if selected_path is None:
        rules_directory = _rules_directory()
        selected_path = rules_directory / f"{platform}.v2.json"
        if version is not None:
            versioned_path = rules_directory / f"{platform}-{version}.json"
            if versioned_path.is_file():
                selected_path = versioned_path

    try:
        raw = json.loads(
            selected_path.read_text(encoding="utf-8"),
            object_pairs_hook=_reject_duplicate_keys,
            parse_constant=_reject_constant,
        )
    except (OSError, UnicodeError, json.JSONDecodeError) as exc:
        raise ValueError("platform v2 rules unavailable") from exc

    rules = validate_platform_rules_v2(raw, expected_platform=platform)
    if path is None and version is not None and rules["rules_version"] != version:
        raise ValueError(_ERROR)
    return rules
