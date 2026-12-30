"""结构化日志:每行一条 JSON 写 stdout,由 Go 的 PySupervisor 捕获桥接到 zap。

不自己写文件(交给 Go 统一落 storage/logs/pybrowser.log + lumberjack 滚动),
保证与 geo-server 日志同源、同滚动策略。
"""

from __future__ import annotations

import json
import logging
import re
import sys
from typing import Any, TextIO


_SENSITIVE_KEY = re.compile(
    r"password|token|cookie|authorization|secret|credential|clipboard|"
    r"(?:^|_)(?:body|content|html|markdown|storage)(?:$|_)",
    re.IGNORECASE,
)
_SENSITIVE_TEXT = re.compile(
    r"(?i)(password|token|cookie|authorization|secret|credential|clipboard|body|content|html|markdown)"
    # A sensitive value is not necessarily a single shell-style token.  Keep
    # consuming through spaces until a structural delimiter so text such as
    # ``response_body=first private second`` cannot leak its trailing words.
    r"(\s*[=:]\s*)([^,;&}\r\n]+)"
)
_URL_QUERY = re.compile(r"(https?://[^\s?#]+)\?[^\s]+", re.IGNORECASE)

# Publishing logs are a separate privacy boundary.  A publisher exception can
# contain the value of an input element, a clipboard payload, a response body,
# or a token-bearing URL even when the calling code labels it merely ``err``.
# Key-name redaction is therefore insufficient: publishing records are emitted
# from an allowlist and all free-form messages are replaced with a stable event.
_PUBLISH_LOGGER_PREFIXES = (
    "publishers.",
    "publish.",
    "desktop.publish",
)
_PUBLISH_LOGGERS = frozenset({"api.metric", "api.publish", "debugdump", "imageutil"})
# These components participate in self-media browser sessions even when they
# are also reused by login, viewer or metric flows.  Treat their logs as the
# same content-free privacy boundary: a free-form exception or page message
# can carry editor text, storage values, response bodies or signed URLs.
_SENSITIVE_RUNTIME_LOGGERS = frozenset(
    {
        "api.config_options",
        "desktop",
        "identity",
        "login",
        "main",
        "pool",
        "viewer",
    }
)
_SENSITIVE_RUNTIME_PREFIXES = ("viewer.",)
_SAFE_LABEL = re.compile(r"^[a-z][a-z0-9_.-]{0,63}$")
_SAFE_TYPE = re.compile(r"^[A-Za-z_][A-Za-z0-9_.]{0,127}$")
_SAFE_RECORD = re.compile(
    r"^(?:[0-9]{1,20}|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-5][0-9a-fA-F]{3}-"
    r"[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12})$"
)
_KNOWN_PLATFORMS = frozenset(
    {
        "baijiahao",
        "bilibili",
        "csdn",
        "douyin",
        "douyin_article",
        "eastmoney",
        "jianshu",
        "lieju",
        "netease",
        "qiehao",
        "smzdm",
        "sohu",
        "taojianghu",
        "tonghuashun",
        "topnews",
        "toutiao",
        "weixin_mp",
        "xiaohongshu",
        "yidian",
        "zhihu",
    }
)
_KNOWN_PHASES = frozenset(
    {
        "navigation",
        "validation",
        "authentication",
        "rate_limit",
        "title",
        "body",
        "body_write",
        "media",
        "declaration",
        "pre_submit",
        "result_verification",
    }
)
_KNOWN_ERROR_CODES = frozenset(
    {
        "login_required",
        "captcha",
        "rate_limit",
        "content_rejected",
        "account_banned",
        "platform_down",
        "unsupported",
        "unknown",
        "format_repair_exhausted",
        "submit_result_unknown",
        "cert_unverified",
    }
)
_KNOWN_EXCEPTION_TYPES = frozenset(
    {
        "Exception",
        "RuntimeError",
        "TimeoutError",
        "ValueError",
        "TypeError",
        "OSError",
        "OtherError",
        "IOError",
        "KeyError",
        "AttributeError",
        "LookupError",
        "ConnectionError",
        "PermissionError",
        "FileNotFoundError",
        "JSONDecodeError",
        "HTTPStatusError",
        "ConnectError",
        "ReadTimeout",
        "PoolTimeout",
        "CancelledError",
        "Error",
        "TargetClosedError",
        "AccountBannedError",
        "CaptchaError",
        "ComposerInputError",
        "ContentRejectedError",
        "FormatRepairExhaustedError",
        "LoginRequiredError",
        "LoginServiceError",
        "PlatformDownError",
        "PoolUnavailableError",
        "ProtocolError",
        "PyBrowserError",
        "RateLimitError",
        "UnknownError",
        "UnsupportedError",
    }
)
_KNOWN_CONTROL_CLASSES = frozenset(
    {
        "body_editor",
        "title_control",
        "media_control",
        "tag_control",
        "declaration_control",
        "submit_control",
        "authentication",
        "generic_control",
    }
)
_KNOWN_RETRY_SAFETY = frozenset(
    {"safe_before_submit", "manual_action_required", "outcome_unknown"}
)
_KNOWN_CHECKPOINTS = frozenset(
    {
        "none",
        "final_submit_started",
        "final_submit_continuation",
        "final_submit_continuation_end",
    }
)
_STRUCTURE_COUNT_KEYS = frozenset(
    {
        "text_length",
        "paragraph",
        "paragraphs",
        "heading",
        "headings",
        "h1",
        "h2",
        "h3",
        "h4",
        "h5",
        "h6",
        "bold",
        "code",
        "italic",
        "list",
        "lists",
        "list_item",
        "list_items",
        "blockquote",
        "blockquotes",
        "table",
        "tables",
        "link",
        "links",
        "image",
        "images",
    }
)
_SOHU_SUBMIT_ENUMS = {
    "sohu_submit_request": frozenset({
        "not_observed", "dispatched", "response_observed",
    }),
    "sohu_submit_response": frozenset({
        "not_observed", "unreadable", "http_failure", "business_failure",
        "business_accepted", "no_acceptance_evidence",
    }),
    "sohu_submit_route": frozenset({
        "editor_stayed", "editor_to_management", "editor_to_other", "start_not_editor",
    }),
    "sohu_submit_list": frozenset({
        "not_checked", "loaded", "not_loaded", "probe_error",
    }),
    "sohu_submit_error": frozenset({
        "none", "publish_response", "scoped_ui", "platform_text", "observer_error",
    }),
    "sohu_submit_classification": frozenset({
        "not_checked", "article_binding_unverified",
        "management_preconditions_unverified", "management_identity_missing",
        "management_identity_malformed", "parent_identity_invalid",
        "parent_subject_mismatch", "child_name_mismatch", "row_not_unique",
        "child_id_mismatch", "probe_error", "verified",
    }),
}
_TOUTIAO_POST_SUBMIT_ENUMS = {
    "post_submit_request_state": frozenset({
        "none", "sent_no_response", "response_2xx", "response_non2xx",
        "request_failed", "request_aborted", "multiple_requests",
    }),
    "post_submit_business_state": frozenset({
        "none", "accepted", "rejected", "unrecognized", "read_failed",
        "http_failure", "multiple_requests",
    }),
    "post_submit_route": frozenset({
        "editor", "content_list", "other", "probe_error",
    }),
    "post_submit_list_surface": frozenset({
        "not_applicable", "loading", "candidate_cards_visible",
        "no_candidate_cards", "probe_error",
    }),
    "post_submit_phase": frozenset({
        "none", "preview", "confirmation", "unavailable",
    }),
    "post_submit_confirmation_state": frozenset({
        "not_attempted", "not_seen", "unique", "clicked", "ambiguous",
        "changed_after_checkpoint", "click_unknown", "probe_error", "unavailable",
    }),
    "post_submit_receipt_post_id": frozenset({
        "none", "present", "missing", "invalid", "unavailable",
    }),
}
_BAIJIA_POST_SUBMIT_ENUMS = {
    "baijia_post_route": frozenset({
        "editor", "clue", "content_list", "article", "other_baijia",
        "other", "probe_error", "unavailable",
    }),
    "baijia_post_request_state": frozenset({
        "none", "sent_no_response", "multiple_requests", "response_non2xx",
        "response_2xx", "request_aborted", "request_failed", "unavailable",
    }),
    "baijia_post_business_state": frozenset({
        "none", "multiple_requests", "http_failure", "read_failed",
        "unrecognized", "accepted", "rejected", "unavailable",
    }),
    "baijia_post_article_link": frozenset({
        "absent", "matched", "mismatch", "multiple", "probe_error", "unavailable",
    }),
    "baijia_post_status_marker": frozenset({
        "published", "reviewing", "rejected", "none", "multiple",
        "probe_error", "unavailable",
    }),
}
_JIANSHU_EDITOR_ENUMS = {
    "jianshu_document": frozenset({"loading", "interactive", "complete", "unknown"}),
    "jianshu_editor": frozenset({
        "placeholder_candidate", "title_nonempty", "body_nonempty",
        "media_present", "blank", "not_ready", "unknown",
    }),
    "jianshu_route": frozenset({
        "receipt_note", "prior_note", "other_note", "not_note", "unobserved",
    }),
    "jianshu_initial_pattern": frozenset({
        "writer_shell_only", "old_note_after_shell", "note_identity_changed",
        "other_route", "unobserved",
    }),
}
_JIANSHU_LOGIN_ENUMS = {
    "jianshu_login_page": frozenset({
        "writer", "sign_in", "other_jianshu", "other_origin", "unavailable",
    }),
    "jianshu_auth_state": frozenset({"present", "absent", "unavailable"}),
}


def _redact(value: Any) -> Any:
    if isinstance(value, dict):
        return {
            key: "[REDACTED]" if _SENSITIVE_KEY.search(str(key)) else _redact(item)
            for key, item in value.items()
        }
    if isinstance(value, list):
        return [_redact(item) for item in value]
    if isinstance(value, str):
        value = _URL_QUERY.sub(r"\1?[REDACTED]", value)
        return _SENSITIVE_TEXT.sub(r"\1\2[REDACTED]", value)
    return value


def redact_sensitive(value: Any) -> Any:
    """Public redaction boundary for non-log payloads leaving the process."""
    return _redact(value)


def is_publish_logger(name: str) -> bool:
    """Return whether *name* belongs to the publishing privacy boundary."""

    return (
        name in _PUBLISH_LOGGERS
        or name in _SENSITIVE_RUNTIME_LOGGERS
        or name.startswith(_PUBLISH_LOGGER_PREFIXES)
        or name.startswith(_SENSITIVE_RUNTIME_PREFIXES)
    )


def _enum_value(value: Any, allowed: frozenset[str]) -> str | None:
    if not isinstance(value, str):
        return None
    token = value.strip().lower()
    return token if token in allowed else None


def _safe_exception_type(value: Any) -> str | None:
    if not isinstance(value, str):
        return None
    token = value.strip()
    if not _SAFE_TYPE.fullmatch(token):
        return None
    # Unknown class names are still represented without making the class name
    # itself a covert free-text field.  Stable known types retain full value.
    return token if token in _KNOWN_EXCEPTION_TYPES else "Exception"


def _structure_counts(value: Any) -> dict[str, int] | None:
    if not isinstance(value, dict):
        return None
    result: dict[str, int] = {}
    for raw_key, raw_value in value.items():
        key = str(raw_key).strip().lower()
        # A structure payload is counts only.  bool is deliberately rejected
        # even though it is an int subclass in Python.
        if (
            key in _STRUCTURE_COUNT_KEYS
            and isinstance(raw_value, int)
            and not isinstance(raw_value, bool)
            and 0 <= raw_value <= 100_000_000
        ):
            result[key] = raw_value
    return result


def _safe_fingerprint(value: Any) -> str | None:
    if not isinstance(value, str):
        return None
    parts = value.strip().lower().split(":")
    if len(parts) != 4:
        return None
    platform, phase, error_code, control = parts
    if (
        platform not in _KNOWN_PLATFORMS
        or phase not in _KNOWN_PHASES
        or error_code not in _KNOWN_ERROR_CODES
        or control not in _KNOWN_CONTROL_CLASSES
    ):
        return None
    return ":".join(parts)


def safe_publish_fields(fields: Any) -> dict[str, Any]:
    """Return the only structured fields allowed to leave publish loggers.

    Unknown keys are dropped rather than recursively redacted.  This is
    intentional: a harmless-looking key such as ``err`` or ``state`` has
    historically carried editor text or a third-party response body.
    """

    if not isinstance(fields, dict):
        return {}
    out: dict[str, Any] = {}
    for raw_key, value in fields.items():
        key = str(raw_key).strip().lower()
        if key in {"record", "record_id", "publish_record_id"}:
            if isinstance(value, int) and not isinstance(value, bool) and value >= 0:
                out[key] = value
            elif isinstance(value, str) and _SAFE_RECORD.fullmatch(value.strip()):
                out[key] = value.strip()
        elif key in {"platform", "platform_code"}:
            platform = _enum_value(value, _KNOWN_PLATFORMS)
            if platform is not None:
                out[key] = platform
        elif key in {"failure_phase", "phase"}:
            phase = _enum_value(value, _KNOWN_PHASES)
            if phase is not None:
                out[key] = phase
        elif key in {"error_code", "code"}:
            code = _enum_value(value, _KNOWN_ERROR_CODES)
            if code is not None:
                out[key] = code
        elif key in {"error_type", "exception_type", "exc_type"}:
            exc_type = _safe_exception_type(value)
            if exc_type is not None:
                out[key] = exc_type
        elif key == "failure_fingerprint":
            fingerprint = _safe_fingerprint(value)
            if fingerprint is not None:
                out[key] = fingerprint
        elif key == "strategy":
            if isinstance(value, str):
                strategy = value.strip().lower()
                if _SAFE_LABEL.fullmatch(strategy):
                    out[key] = strategy
        elif key == "body_write_substage":
            substage = _enum_value(value, frozenset({
                "body_write", "image_mapping", "image_upload", "image_commit",
                "image_focus", "image_toolbar", "image_file_input",
                "image_file_dispatch", "image_preview",
                "html_paste_prepare", "html_paste_dispatch",
                "ueditor_dispatch_unconfirmed", "ueditor_dispatch_exception",
            }))
            if substage is not None:
                out[key] = substage
        elif key == "editor_capability":
            capability = _enum_value(value, frozenset({
                "ue_missing", "instance_write_ready", "getter_only",
                "api_missing", "probe_unavailable",
            }))
            if capability is not None:
                out[key] = capability
        elif key == "cover_stage":
            stage = _enum_value(value, frozenset({
                "single_not_requested", "single_radio", "single_drawer_open",
                "single_file_input", "single_file_dispatch", "single_upload_ack",
                "single_drawer_confirm", "single_commit_thumbnail",
                "no_cover_select", "no_cover_recheck", "pre_submit_cover",
            }))
            if stage is not None:
                out[key] = stage
        elif key == "cover_account_signal":
            signal = _enum_value(value, frozenset({
                "no_strong_signal", "login", "bind_mobile", "register",
                "captcha", "ban", "no_creator", "probe_error", "other",
            }))
            if signal is not None:
                out[key] = signal
        elif key in _SOHU_SUBMIT_ENUMS:
            observation = _enum_value(value, _SOHU_SUBMIT_ENUMS[key])
            if observation is not None:
                out[key] = observation
        elif key in _TOUTIAO_POST_SUBMIT_ENUMS:
            observation = _enum_value(value, _TOUTIAO_POST_SUBMIT_ENUMS[key])
            if observation is not None:
                out[key] = observation
        elif key in _BAIJIA_POST_SUBMIT_ENUMS:
            observation = _enum_value(value, _BAIJIA_POST_SUBMIT_ENUMS[key])
            if observation is not None:
                out[key] = observation
        elif key in _JIANSHU_EDITOR_ENUMS:
            observation = _enum_value(value, _JIANSHU_EDITOR_ENUMS[key])
            if observation is not None:
                out[key] = observation
        elif key in _JIANSHU_LOGIN_ENUMS:
            observation = _enum_value(value, _JIANSHU_LOGIN_ENUMS[key])
            if observation is not None:
                out[key] = observation
        elif key in {"jianshu_resource_count", "jianshu_route_changes"}:
            if isinstance(value, int) and not isinstance(value, bool) and 0 <= value <= 3:
                out[key] = value
        elif key == "retry_safety":
            safety = _enum_value(value, _KNOWN_RETRY_SAFETY)
            if safety is not None:
                out[key] = safety
        elif key in {"checkpoint", "submit_state"}:
            checkpoint = _enum_value(value, _KNOWN_CHECKPOINTS)
            if checkpoint is not None:
                out[key] = checkpoint
        elif key in {"checkpointed", "final_submit_started", "format_preserved", "draft_reloaded"}:
            if isinstance(value, bool):
                out[key] = value
        elif key in {"expected_structure", "actual_structure"}:
            counts = _structure_counts(value)
            if counts is not None:
                out[key] = counts
        elif key in {
            "count",
            "frame_count",
            "network_event_count",
            "network_failure_count",
            "editor_instance_count",
            "editor_body_candidate_count",
        }:
            limit = 64 if key in {"editor_instance_count", "editor_body_candidate_count"} else 100_000_000
            if isinstance(value, int) and not isinstance(value, bool) and 0 <= value <= limit:
                out[key] = value
        elif key == "text_coverage":
            if isinstance(value, (int, float)) and not isinstance(value, bool):
                number = float(value)
                if 0.0 <= number <= 1.0:
                    out[key] = number
        elif key == "capability":
            capability = _enum_value(value, frozenset({"rich", "rich_degraded", "plain"}))
            if capability is not None:
                out[key] = capability
        elif key == "format_validation" and isinstance(value, dict):
            nested = safe_publish_fields(value)
            allowed_nested = {
                "strategy",
                "capability",
                "expected_structure",
                "actual_structure",
                "text_coverage",
                "format_preserved",
                "draft_reloaded",
            }
            out[key] = {name: item for name, item in nested.items() if name in allowed_nested}
    return out


def safe_publish_log_record(record: logging.LogRecord) -> dict[str, Any]:
    """Create a content-free representation of a publishing log record."""

    payload: dict[str, Any] = {
        "logger": "publish",
        "msg": "publish_event",
        **safe_publish_fields(getattr(record, "fields", None)),
    }
    if record.name.startswith("publishers.") and "platform" not in payload:
        candidate = record.name.removeprefix("publishers.").strip().lower()
        if candidate in _KNOWN_PLATFORMS:
            payload["platform"] = candidate
    if record.exc_info and record.exc_info[0] is not None:
        payload["exception_type"] = (
            _safe_exception_type(record.exc_info[0].__name__) or "Exception"
        )
    return payload


class _JsonFormatter(logging.Formatter):
    def __init__(self, *, redact: bool = False) -> None:
        super().__init__()
        self._redact = redact

    def format(self, record: logging.LogRecord) -> str:
        payload: dict[str, Any] = {
            "ts": self.formatTime(record, "%Y-%m-%dT%H:%M:%S%z"),
            "level": record.levelname.lower(),
            "logger": record.name,
        }
        safe_publish_payload: dict[str, Any] = {}
        if is_publish_logger(record.name):
            safe_publish_payload = safe_publish_log_record(record)
            payload.update(safe_publish_payload)
        else:
            payload["msg"] = record.getMessage()
            # 透传 extra 里的结构化字段(logger.info("...", extra={"fields": {...}}))。
            fields = getattr(record, "fields", None)
            if isinstance(fields, dict):
                payload.update(fields)
            if record.exc_info:
                payload["exc"] = self.formatException(record.exc_info)
        if self._redact:
            payload = _redact(payload)
            # The generic key rule redacts every ``body_*`` field. Restore
            # only this already allowlisted enum from the publishing boundary;
            # arbitrary body fields must remain redacted.
            if safe_publish_payload.get("platform") in {"toutiao", "baijiahao"}:
                substage = safe_publish_payload.get("body_write_substage")
                if substage is not None:
                    payload["body_write_substage"] = substage
                if safe_publish_payload.get("platform") == "baijiahao" and substage in {
                    "ueditor_dispatch_unconfirmed", "ueditor_dispatch_exception",
                }:
                    body_candidate_count = safe_publish_payload.get("editor_body_candidate_count")
                    if body_candidate_count is not None:
                        payload["editor_body_candidate_count"] = body_candidate_count
        return json.dumps(payload, ensure_ascii=False)


def setup_logging(
    level: str = "info", *, stream: TextIO | None = None, redact: bool = True
) -> None:
    handler = logging.StreamHandler(stream or sys.stdout)
    handler.setFormatter(_JsonFormatter(redact=redact))
    root = logging.getLogger()
    root.handlers.clear()
    root.addHandler(handler)
    root.setLevel(getattr(logging, level.upper(), logging.INFO))


def get_logger(name: str) -> logging.Logger:
    return logging.getLogger(name)
