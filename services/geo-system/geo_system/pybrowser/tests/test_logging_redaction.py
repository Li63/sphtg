from __future__ import annotations

import io
import json
import logging

import pytest

from app.logging import redact_sensitive, safe_publish_fields, setup_logging


def test_default_logging_redacts_credentials_body_and_clipboard() -> None:
    stream = io.StringIO()
    setup_logging(stream=stream)
    logging.getLogger("publishers.test").warning(
        "cookie=secret-cookie body=整篇文章 content=<h1>标题</h1>",
        extra={
            "fields": {
                "authorization": "Bearer secret-token",
                "clipboard": "markdown payload",
                "request_body": {"article": "正文"},
                "safe_status": 200,
            }
        },
    )

    rendered = stream.getvalue()
    for secret in ("secret-cookie", "secret-token", "整篇文章", "<h1>标题</h1>", "markdown payload", "正文"):
        assert secret not in rendered
    payload = json.loads(rendered)
    assert payload["msg"] == "publish_event"
    assert set(payload) == {"ts", "level", "logger", "msg"}


def test_publish_logging_is_allowlist_not_key_name_redaction() -> None:
    stream = io.StringIO()
    setup_logging(stream=stream)
    logging.getLogger("api.publish").warning(
        "unlabelled private article text",
        extra={
            "fields": {
                "record_id": 42,
                "platform": "TOUTIAO",
                "failure_phase": "BODY_WRITE",
                "failure_fingerprint": "toutiao:body_write:platform_down:body_editor",
                "strategy": "clipboard_html",
                "retry_safety": "safe_before_submit",
                "checkpoint": "none",
                "expected_structure": {
                    "paragraphs": 3,
                    "images": 2,
                    "private_text": "article body",
                },
                "actual_structure": {"paragraphs": 3, "images": 2},
                "err": "exception echoed PRIVATE ARTICLE",
                "state": {"editorText": "PRIVATE ARTICLE"},
                "debug_bundle": "/private/title/in/path",
            }
        },
    )

    rendered = stream.getvalue()
    assert "PRIVATE ARTICLE" not in rendered
    assert "unlabelled private article text" not in rendered
    assert "debug_bundle" not in rendered
    payload = json.loads(rendered)
    assert payload["record_id"] == 42
    assert payload["platform"] == "toutiao"
    assert payload["failure_phase"] == "body_write"
    assert payload["strategy"] == "clipboard_html"
    assert payload["expected_structure"] == {"paragraphs": 3, "images": 2}
    assert payload["actual_structure"] == {"paragraphs": 3, "images": 2}


def test_publish_exception_logs_only_exception_type() -> None:
    stream = io.StringIO()
    setup_logging(stream=stream)
    try:
        raise RuntimeError("PRIVATE BODY FROM EDITOR")
    except RuntimeError:
        logging.getLogger("publishers.toutiao").exception("PRIVATE TITLE")

    rendered = stream.getvalue()
    payload = json.loads(rendered)
    assert payload["exception_type"] == "RuntimeError"
    assert "PRIVATE BODY FROM EDITOR" not in rendered
    assert "PRIVATE TITLE" not in rendered
    assert "Traceback" not in rendered


def test_publish_logger_name_cannot_be_a_free_form_channel() -> None:
    stream = io.StringIO()
    setup_logging(stream=stream)
    logging.getLogger("publishers.PRIVATE_ARTICLE_TITLE").warning("safe")

    rendered = stream.getvalue()
    assert "PRIVATE_ARTICLE_TITLE" not in rendered
    assert json.loads(rendered)["logger"] == "publish"


def test_publish_allowlist_cannot_be_disabled_with_generic_redaction_flag() -> None:
    stream = io.StringIO()
    setup_logging(stream=stream, redact=False)
    logging.getLogger("publishers.toutiao").warning(
        "PRIVATE ARTICLE", extra={"fields": {"err": "PRIVATE BODY"}}
    )

    rendered = stream.getvalue()
    assert "PRIVATE ARTICLE" not in rendered
    assert "PRIVATE BODY" not in rendered
    assert json.loads(rendered)["msg"] == "publish_event"


@pytest.mark.parametrize(
    "logger_name",
    ["login", "viewer", "viewer.screencast", "pool", "identity", "desktop", "main", "api.config_options"],
)
def test_selfmedia_runtime_logging_uses_content_free_allowlist(logger_name: str) -> None:
    stream = io.StringIO()
    setup_logging(stream=stream)
    logging.getLogger(logger_name).exception(
        "PRIVATE ARTICLE WITHOUT A LABEL",
        extra={"fields": {"err": "PRIVATE RESPONSE BODY", "slots": 3}},
        exc_info=RuntimeError("PRIVATE COOKIE VALUE"),
    )

    rendered = stream.getvalue()
    assert "PRIVATE" not in rendered
    assert "slots" not in rendered
    payload = json.loads(rendered)
    assert payload["msg"] == "publish_event"
    assert payload["exception_type"] == "RuntimeError"


def test_metric_logging_uses_content_free_allowlist() -> None:
    stream = io.StringIO()
    setup_logging(stream=stream)
    logging.getLogger("api.metric").warning(
        "metric failed with PRIVATE QUESTION",
        extra={"fields": {"err": "PRIVATE RESPONSE BODY", "slots": 3}},
    )

    payload = json.loads(stream.getvalue())
    assert payload["msg"] == "publish_event"
    assert "PRIVATE" not in stream.getvalue()
    assert "slots" not in payload


@pytest.mark.parametrize("key", ["body", "response_body", "request_body"])
def test_generic_redaction_consumes_multiword_sensitive_values(key: str) -> None:
    stream = io.StringIO()
    setup_logging(stream=stream)
    logging.getLogger("ordinary.worker").warning(
        f"request failed {key}=FIRST_SECRET SECOND_SECRET THIRD_SECRET; status=500"
    )

    rendered = stream.getvalue()
    assert "FIRST_SECRET" not in rendered
    assert "SECOND_SECRET" not in rendered
    assert "THIRD_SECRET" not in rendered
    assert "[REDACTED]" in rendered


def test_safe_publish_fields_rejects_arbitrary_tokens_and_non_counts() -> None:
    safe = safe_publish_fields(
        {
            "platform": "toutiao PRIVATE BODY",
            "failure_phase": "body;DROP PRIVATE",
            "failure_fingerprint": "正文内容",
            "error_code": "private_article",
            "error_type": "RuntimeError(PRIVATE)",
            "record_id": "PRIVATE_ARTICLE",
            "expected_structure": {
                "paragraphs": True,
                "images": -1,
                "links": 2,
                "body": "PRIVATE",
            },
        }
    )
    assert safe == {"expected_structure": {"links": 2}}

    assert safe_publish_fields({"error_type": "PrivateArticleError"}) == {
        "error_type": "Exception"
    }


def test_safe_publish_fields_keeps_only_known_body_write_substages() -> None:
    assert safe_publish_fields({
        "body_write_substage": "image_commit", "exception_type": "PlatformDownError",
    }) == {
        "body_write_substage": "image_commit", "exception_type": "PlatformDownError",
    }
    assert safe_publish_fields({
        "body_write_substage": "image_file_input", "exception_type": "PlatformDownError",
    }) == {
        "body_write_substage": "image_file_input", "exception_type": "PlatformDownError",
    }
    assert safe_publish_fields({"body_write_substage": "private article body"}) == {}


def test_jianshu_readiness_fields_keep_only_fixed_categories_and_small_counts() -> None:
    assert safe_publish_fields({
        "jianshu_document": "complete",
        "jianshu_editor": "placeholder_candidate",
        "jianshu_route": "receipt_note",
        "jianshu_initial_pattern": "old_note_after_shell",
        "jianshu_resource_count": 2,
        "jianshu_route_changes": 3,
    }) == {
        "jianshu_document": "complete",
        "jianshu_editor": "placeholder_candidate",
        "jianshu_route": "receipt_note",
        "jianshu_initial_pattern": "old_note_after_shell",
        "jianshu_resource_count": 2,
        "jianshu_route_changes": 3,
    }
    assert safe_publish_fields({
        "jianshu_document": "private article",
        "jianshu_editor": "<p>private body</p>",
        "jianshu_route": "/writer/secret-id",
        "jianshu_initial_pattern": "unknown-private",
        "jianshu_resource_count": 4,
        "jianshu_route_changes": True,
    }) == {}


@pytest.mark.parametrize(
    "substage",
    (
        "body_write", "image_mapping", "image_upload", "image_commit",
        "html_paste_prepare", "html_paste_dispatch",
    ),
)
def test_default_formatter_preserves_only_safe_toutiao_body_substage(substage: str) -> None:
    stream = io.StringIO()
    setup_logging(stream=stream, redact=True)
    logging.getLogger("publishers.toutiao").warning(
        "private body=article text",
        extra={"fields": {
            "body_write_substage": substage,
            "exception_type": "PlatformDownError",
            "request_body": "private article text",
            "html": "private HTML",
        }},
    )

    payload = json.loads(stream.getvalue())
    assert payload["platform"] == "toutiao"
    assert payload["body_write_substage"] == substage
    assert payload["exception_type"] == "PlatformDownError"
    assert "private" not in stream.getvalue()
    assert "request_body" not in payload
    assert "html" not in payload


def test_formatter_drops_untrusted_or_other_platform_body_substage() -> None:
    stream = io.StringIO()
    setup_logging(stream=stream, redact=True)
    logger = logging.getLogger("publishers.toutiao")
    logger.warning("safe", extra={"fields": {"body_write_substage": "private body text"}})
    logging.getLogger("publishers.zhihu").warning(
        "safe", extra={"fields": {"body_write_substage": "image_upload"}}
    )

    first, second = (json.loads(line) for line in stream.getvalue().splitlines())
    assert "body_write_substage" not in first
    assert second["body_write_substage"] == "[REDACTED]"
    assert redact_sensitive({"body_write_substage": "image_upload"}) == {
        "body_write_substage": "[REDACTED]"
    }


def test_baijiahao_ueditor_diagnostic_preserves_only_bounded_enums_and_counts() -> None:
    stream = io.StringIO()
    setup_logging(stream=stream, redact=True)
    logging.getLogger("publishers.baijiahao").warning(
        "private body text",
        extra={"fields": {
            "body_write_substage": "ueditor_dispatch_unconfirmed",
            "editor_capability": "getter_only",
            "frame_count": 1,
            "editor_instance_count": 2,
            "editor_body_candidate_count": 1,
            "article_body": "private article",
        }},
    )
    payload = json.loads(stream.getvalue())
    assert payload["platform"] == "baijiahao"
    assert payload["body_write_substage"] == "ueditor_dispatch_unconfirmed"
    assert payload["editor_capability"] == "getter_only"
    assert payload["editor_instance_count"] == 2
    assert payload["editor_body_candidate_count"] == 1
    assert "private" not in stream.getvalue()
    assert "article_body" not in payload
    assert safe_publish_fields({
        "editor_capability": "private editor", "editor_instance_count": 65,
        "editor_body_candidate_count": True,
    }) == {}


def test_toutiao_cover_diagnostic_keeps_only_fixed_labels() -> None:
    stream = io.StringIO()
    setup_logging(stream=stream, redact=True)
    logging.getLogger("publishers.toutiao").warning(
        "private cover error",
        extra={"fields": {
            "cover_stage": "no_cover_select",
            "cover_account_signal": "no_strong_signal",
            "exception_type": "TimeoutError",
            "cover_path": "/private/cover.png",
        }},
    )
    payload = json.loads(stream.getvalue())
    assert payload["platform"] == "toutiao"
    assert payload["cover_stage"] == "no_cover_select"
    assert payload["cover_account_signal"] == "no_strong_signal"
    assert payload["exception_type"] == "TimeoutError"
    assert "private" not in stream.getvalue()
    assert safe_publish_fields({
        "cover_stage": "private stage", "cover_account_signal": "private account",
    }) == {}


def test_sohu_submit_observation_keeps_only_fixed_categories() -> None:
    stream = io.StringIO()
    setup_logging(stream=stream, redact=True)
    logging.getLogger("publishers.sohu").warning(
        "private submit response",
        extra={"fields": {
            "sohu_submit_request": "response_observed",
            "sohu_submit_response": "no_acceptance_evidence",
            "sohu_submit_route": "editor_to_management",
            "sohu_submit_list": "loaded",
            "sohu_submit_error": "none",
            "response_body": "private response",
            "url": "https://private.example/?token=secret",
        }},
    )
    payload = json.loads(stream.getvalue())
    assert {key: payload[key] for key in (
        "sohu_submit_request", "sohu_submit_response", "sohu_submit_route",
        "sohu_submit_list", "sohu_submit_error",
    )} == {
        "sohu_submit_request": "response_observed",
        "sohu_submit_response": "no_acceptance_evidence",
        "sohu_submit_route": "editor_to_management",
        "sohu_submit_list": "loaded",
        "sohu_submit_error": "none",
    }
    assert "private" not in stream.getvalue()
    assert safe_publish_fields({"sohu_submit_response": "private response"}) == {}
    assert safe_publish_fields({"sohu_submit_error": "observer_error"}) == {
        "sohu_submit_error": "observer_error",
    }


def test_toutiao_post_submit_observation_keeps_only_fixed_categories() -> None:
    stream = io.StringIO()
    setup_logging(stream=stream, redact=True)
    logging.getLogger("publishers.toutiao").warning(
        "private result text",
        extra={"fields": {
            "post_submit_request_state": "response_2xx",
            "post_submit_business_state": "unrecognized",
            "post_submit_route": "content_list",
            "post_submit_list_surface": "candidate_cards_visible",
            "response_body": "private response",
        }},
    )
    payload = json.loads(stream.getvalue())
    assert {key: payload[key] for key in (
        "post_submit_request_state", "post_submit_business_state",
        "post_submit_route", "post_submit_list_surface",
    )} == {
        "post_submit_request_state": "response_2xx",
        "post_submit_business_state": "unrecognized",
        "post_submit_route": "content_list",
        "post_submit_list_surface": "candidate_cards_visible",
    }
    assert "private" not in stream.getvalue()
    assert safe_publish_fields({"post_submit_route": "private route"}) == {}
