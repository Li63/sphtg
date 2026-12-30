"""自媒体发文端点 /v1/publish 与账号活性 /v1/health/account。

纯执行器(对齐 Go selfmedia/publish.go 的编排,但无 DB / 无计费 / 无去重 —— 那些不变量全在 Go):
  registry.autodiscover()(幂等,首次触发各平台模块自注册)
  → pool.acquire(account.id, proxy_url)
  → ctx.apply_cookies(把 CookieBundle.cookies 转 Playwright cookie dict)
  → page = ctx.new_page()(UA + Client Hints 已由池注入)
  → 注 localStorage/sessionStorage(page 级 init script,SPA 平台靠这个,cookie-only 平台为空 no-op)
  → publishers.get(platform_code).publish(page, account, article, opts)
  → 关 page → release。

失败一律归一为稳定 ErrorCode 回 PublishResult(HTTP 200,error_code 非空,绝不 5xx);
池不可用(PoolUnavailableError)→ platform_down。
"""

from __future__ import annotations

import asyncio
import base64
import binascii
import inspect
import json
import os
import re
import time
from collections.abc import Callable, Coroutine
from typing import TYPE_CHECKING, Any, Literal, get_args
from urllib.parse import parse_qs, urlsplit

from fastapi import APIRouter, Depends, HTTPException, Request
from pydantic import BaseModel

from .. import imageutil
from ..auth import require_token
from ..baijia_profile import BaijiaAuthorObserver, probe_baijiahao_author
from ..captcha_client import CaptchaTrace, make_solve_captcha
from ..config import get_config
from ..debugdump import FailureRecorder
from ..dry_run_inspections import registry as inspection_registry
from ..errors import ErrorCode, FormatRepairExhaustedError, PyBrowserError, UnknownError
from ..intervention import (
    InterventionError,
    InterventionGate,
    InterventionTimeoutError,
    intervention_registry,
    publish_viewer_session_id,
    reset_current_gate,
    set_current_gate,
    wrap_page_for_intervention,
)
from ..logging import get_logger
from ..pool import PoolUnavailableError
from ..progress import (
    _STRICT_CHECKPOINT_STEPS,
    SUBMIT_STATE_FINAL_STARTED,
    make_baijia_subject_binding,
    make_on_step,
    make_sohu_child_binding,
    make_toutiao_subject_binding,
)
from ..publish_evidence import stable_success_evidence
from ..post_submit_navigation import (
    NavigationEvidence,
    PostSubmitNavigationObserver,
    install_observer,
    reset_observer,
)
from ..publishers import browserkit as bk
from ..publishers import registry
from ..publishers.platform_rules_v2 import (
    SUPPORTED_V2_PLATFORMS,
    is_v2_rules_version,
    load_platform_rules_v2,
)
from ..schemas import (
    BaijiaEditorShapeDiagnostic,
    BaijiaPostSubmitDiagnostic,
    BaijiaServerProbeDiagnostic,
    Account,
    BodyAttemptDiagnostic,
    FormatValidation,
    HealthAccountRequest,
    PreSubmitDiagnostic,
    PostSubmitDiagnostic,
    SohuPostSubmitDiagnostic,
    ToutiaoDeclarationProbe,
    PublishRequest,
    PublishResult,
    SohuNavigationDiagnostic,
)
from ..storage_bootstrap import desktop_storage_seed_script
# viewer 会话注册表(别名 viewer_registry,与上面 publishers.registry 区分:同名不同物)。
from ..viewer import ViewerSession, registry as viewer_registry

if TYPE_CHECKING:
    from playwright.async_api import Page

router = APIRouter()
_log = get_logger("api.publish")


def _requires_toutiao_subject_binding(
    platform_code: str, rules_version: str, dry_run: bool
) -> bool:
    """Every online Toutiao rule that checks a durable subject needs its callback."""
    return (
        platform_code == "toutiao"
        and (
            rules_version in {"2026-12-05.5", "2026-12-06.1", "2026-12-06.2"}
            or is_v2_rules_version(rules_version)
        )
        and not dry_run
    )


def _requires_baijia_subject_binding(
    platform_code: str, rules_version: str, dry_run: bool
) -> bool:
    return (
        platform_code == "baijiahao"
        and (
            rules_version in {"2026-12-06.1", "2026-12-06.2", "2026-12-06.3", "2026-12-06.4", "2026-12-06.5", "2026-12-06.6", "2026-12-06.7", "2026-12-06.8", "2026-12-06.9", "2026-12-06.10"}
            or is_v2_rules_version(rules_version)
        )
        and not dry_run
    )


def _requires_sohu_child_binding(
    platform_code: str, rules_version: str, dry_run: bool
) -> bool:
    """Wire the durable child binding for every online child-bound Sohu rule."""
    return (
        platform_code == "sohu"
        and (
            rules_version in {"2026-12-05.3", "2026-12-06.1", "2026-12-06.2"}
            or is_v2_rules_version(rules_version)
        )
        and not dry_run
    )


def _normalize_success_evidence(platform_code: str, result: PublishResult) -> None:
    """Keep only safe article metadata for the receipt issued by the API."""
    if result.submission_receipt == "final_click_submitted":
        result.platform_post_id, result.url = stable_success_evidence(
            platform_code, result.platform_post_id, result.url,
        )
        result.navigation_target_kind = None
        result.navigation_page_source = None
        result.preview_url = ""
        return
    if (
        result.submission_receipt != "post_submit_navigation"
        or result.navigation_target_kind not in {"article", "submitted_list", "success_page"}
        or result.navigation_page_source not in {"same_tab", "new_tab"}
    ):
        raise UnknownError("本次提交没有有效页面跳转证据，结果待核验且禁止自动重试")
    if result.navigation_target_kind == "article":
        post_id, canonical = stable_success_evidence(platform_code, "", result.url)
        if not canonical:
            raise UnknownError("跳转文章页缺少可校验的页面链接，结果待核验且禁止自动重试")
        result.platform_post_id = post_id
        result.url = canonical
    else:
        result.platform_post_id = ""
        result.url = ""
    result.preview_url = ""


def _bounded_post_submit_diagnostic(raw: object) -> PostSubmitDiagnostic:
    """Keep only schema enums; raw page data cannot cross this boundary."""
    source = raw if type(raw) is dict else {}
    names = {
        "request_state": "postSubmitRequestState",
        "business_state": "postSubmitBusinessState",
        "route": "postSubmitRoute",
        "list_surface": "postSubmitListSurface",
        "submit_phase": "postSubmitPhase",
        "confirmation_state": "postSubmitConfirmationState",
        "receipt_post_id": "postSubmitReceiptPostID",
    }
    values = {}
    for field, source_key in names.items():
        value = source.get(source_key)
        allowed = get_args(PostSubmitDiagnostic.model_fields[field].annotation)
        values[field] = value if type(value) is str and value in allowed else "unavailable"
    return PostSubmitDiagnostic(**values)


def _bounded_sohu_post_submit_diagnostic(raw: object) -> SohuPostSubmitDiagnostic:
    """Persist only the reviewed Sohu result category, never page data."""
    source = raw if type(raw) is dict else {}
    value = source.get("sohuResult")
    allowed = get_args(SohuPostSubmitDiagnostic.model_fields["sohu_result"].annotation)
    return SohuPostSubmitDiagnostic(
        sohu_result=value if type(value) is str and value in allowed else "unavailable"
    )


def _bounded_baijia_post_submit_diagnostic(raw: object) -> BaijiaPostSubmitDiagnostic:
    """Persist only fixed Baijiahao post-submit categories, never page data."""
    source = raw if type(raw) is dict else {}
    names = {
        "baijia_route": "baijiaRoute",
        "baijia_request_state": "baijiaRequestState",
        "baijia_business_state": "baijiaBusinessState",
        "baijia_article_link": "baijiaArticleLink",
        "baijia_status_marker": "baijiaStatusMarker",
    }
    values = {}
    for field, source_key in names.items():
        value = source.get(source_key)
        allowed = get_args(BaijiaPostSubmitDiagnostic.model_fields[field].annotation)
        values[field] = value if type(value) is str and value in allowed else "unavailable"
    return BaijiaPostSubmitDiagnostic(**values)


async def _record_missing_navigation(
    publisher: object, page: "Page", platform_code: str,
) -> PostSubmitDiagnostic | SohuPostSubmitDiagnostic | BaijiaPostSubmitDiagnostic | None:
    """Capture fixed platform categories after the full observer window."""
    if platform_code not in {"toutiao", "bilibili", "sohu", "baijiahao"}:
        return None
    if platform_code == "baijiahao":
        # Baijia diagnostics are account-routing independent. In particular,
        # an account without online page rules must still persist a bounded
        # record after any checkpointed navigation timeout.
        recorder_fn = getattr(publisher, "_record_post_submit_unknown", None)
        if not callable(recorder_fn):
            recorder_fn = getattr(publisher, "post_submit_diagnostic", None)
        if callable(recorder_fn):
            try:
                return _bounded_baijia_post_submit_diagnostic(
                    await recorder_fn(page)
                )
            except Exception:  # noqa: BLE001 diagnostics never change outcome
                pass
        return _bounded_baijia_post_submit_diagnostic(None)
    recorder_fn = getattr(publisher, "_record_post_submit_unknown", None)
    if callable(recorder_fn):
        try:
            raw = await recorder_fn(page)
            if platform_code in {"toutiao", "bilibili"}:
                return _bounded_post_submit_diagnostic(raw)
            rules = getattr(publisher, "_online_page_rules", None)
            if (
                platform_code == "sohu"
                and isinstance(rules, dict)
                and (
                    rules.get("rules_version") == "2026-12-06.2"
                    or is_v2_rules_version(str(rules.get("rules_version", "")))
                )
            ):
                return _bounded_sohu_post_submit_diagnostic(raw)
        except Exception:  # noqa: BLE001 diagnostics never change outcome
            pass
    if platform_code in {"toutiao", "bilibili"}:
        return _bounded_post_submit_diagnostic(None)
    rules = getattr(publisher, "_online_page_rules", None)
    if (
        platform_code == "sohu"
        and isinstance(rules, dict)
        and (
            rules.get("rules_version") == "2026-12-06.2"
            or is_v2_rules_version(str(rules.get("rules_version", "")))
        )
    ):
        return _bounded_sohu_post_submit_diagnostic(None)
    return None


def _reviewed_observation_timeout(platform_code: str, rules_version: str) -> float:
    """Use the pinned page rule; older attempts keep their previous window."""
    if not rules_version:
        return 30.0
    try:
        if (
            platform_code in SUPPORTED_V2_PLATFORMS
            and is_v2_rules_version(rules_version)
        ):
            rules = load_platform_rules_v2(platform_code, version=rules_version)
            return float(rules["timeouts"]["post_submit_observation_s"])
        if platform_code == "toutiao":
            from ..publishers.page_rules import load_toutiao_page_rules
            rules = load_toutiao_page_rules(version=rules_version)
        elif platform_code == "sohu":
            from ..publishers.sohu_page_rules import load_sohu_page_rules
            rules = load_sohu_page_rules(version=rules_version)
        else:
            return 30.0
        return float(rules.get("post_submit_observation", {}).get("timeout_seconds", 30))
    except ValueError:
        # The publisher will reject an unavailable rule before the final
        # click. The observer retains its conservative legacy window.
        return 30.0


def _apply_navigation_evidence(result: PublishResult, evidence: NavigationEvidence) -> None:
    """Convert a verified post-click target to the result contract."""
    result.submission_receipt = "post_submit_navigation"
    result.navigation_target_kind = evidence.kind
    result.navigation_page_source = evidence.page_source
    # API IDs/links are never independent success evidence in the online flow.
    # Keep only the article URL observed on the clicked destination itself.
    result.platform_post_id = ""
    result.url = evidence.article_url
    result.preview_url = ""


_NAVIGATION_GRACE_S = 3.0
_FINAL_SUBMIT_CONTINUATION = "final_submit_continuation"
_FINAL_SUBMIT_CONTINUATION_END = "final_submit_continuation_end"
_MAX_FINAL_SUBMIT_CONTINUATIONS = 4

_FORMAT_FAILURE_TERMS = (
    "format_repair_exhausted",
    "格式校验失败",
    "格式或文本完整性校验失败",
    "富文本写入或结构校验失败",
    "正文结构校验失败",
    "正文格式回读校验失败",
    "正文格式或文本完整性校验失败",
    "正文格式回读不完整",
    "正文格式自动修复路径已耗尽",
)
_STRUCTURE_COUNT_FIELDS = (
    "text_length",
    "heading",
    "paragraph",
    "bold",
    "list_item",
    "blockquote",
    "table",
    "image",
    "link",
    "code",
    "italic",
)


def _structure_counts(value) -> dict[str, int]:
    if value is None:
        return {}
    if isinstance(value, dict):
        source = value
    else:
        source = {name: getattr(value, name, 0) for name in _STRUCTURE_COUNT_FIELDS}
    return {
        name: max(0, int(source.get(name, 0) or 0))
        for name in _STRUCTURE_COUNT_FIELDS
        if name in source
    }


def _toutiao_declaration_probe(value: dict[str, str] | None) -> ToutiaoDeclarationProbe | None:
    if not isinstance(value, dict) or set(value) != set(bk.DECLARATION_PROBE_FIELDS):
        return None
    if any(
        not isinstance(item, str) or item not in bk.DECLARATION_PROBE_FIELDS[key]
        for key, item in value.items()
    ):
        return None
    return ToutiaoDeclarationProbe(**value)


def _pre_submit_diagnostic(trace: bk.PreSubmitTrace) -> PreSubmitDiagnostic:
    """Whitelist labels and counts before any diagnostic crosses the process boundary."""
    stages = {
        "editor_prepare", "editor_navigation", "title_input", "cover_media", "body_editor",
        "body_media", "post_body_fields", "publish_control", "body_write",
        "draft_save", "draft_reload", "body_verified",
    }
    attempt_stages = {
        "render", "clear", "clear_readback", "write", "local_readback",
        "local_validation", "local_verified", "draft_save", "draft_reload",
        "persisted_readback", "persisted_validation", "complete",
    }
    sohu_navigation = None
    if trace.sohu_navigation is not None:
        nav = trace.sohu_navigation
        if (
            nav.direct_route in bk.SOHU_NAVIGATION_ROUTES
            and nav.management_route in bk.SOHU_NAVIGATION_ROUTES
            and nav.direct_status in bk.SOHU_NAVIGATION_STATUSES
            and nav.management_status in bk.SOHU_NAVIGATION_STATUSES
            and nav.matrix_state in bk.SOHU_MATRIX_STATES
            and nav.account_binding == "unverified"
            and nav.entry_candidates in bk.SOHU_EDITOR_BUCKETS
            and nav.after_click_route in bk.SOHU_NAVIGATION_ROUTES
            and nav.new_editor_tabs in bk.SOHU_EDITOR_BUCKETS
            and nav.title_candidates in bk.SOHU_EDITOR_BUCKETS
            and nav.body_editors in bk.SOHU_EDITOR_BUCKETS
            and nav.direct_root_state in bk.SOHU_ROOT_STATES
            and nav.direct_frame_count in bk.SOHU_EDITOR_BUCKETS
            and nav.direct_title_candidates in bk.SOHU_EDITOR_BUCKETS
            and nav.direct_entry_candidates in bk.SOHU_EDITOR_BUCKETS
            and nav.management_root_state in bk.SOHU_ROOT_STATES
            and nav.management_frame_count in bk.SOHU_EDITOR_BUCKETS
            and nav.management_title_candidates in bk.SOHU_EDITOR_BUCKETS
            and nav.management_entry_candidates in bk.SOHU_EDITOR_BUCKETS
        ):
            sohu_navigation = SohuNavigationDiagnostic(
                direct_route=nav.direct_route,
                direct_status=nav.direct_status,
                management_route=nav.management_route,
                management_status=nav.management_status,
                matrix_state=nav.matrix_state,
                account_binding=nav.account_binding,
                entry_candidates=nav.entry_candidates,
                after_click_route=nav.after_click_route,
                new_editor_tabs=nav.new_editor_tabs,
                title_candidates=nav.title_candidates,
                body_editors=nav.body_editors,
                direct_root_state=nav.direct_root_state,
                direct_frame_count=nav.direct_frame_count,
                direct_title_candidates=nav.direct_title_candidates,
                direct_entry_candidates=nav.direct_entry_candidates,
                management_root_state=nav.management_root_state,
                management_frame_count=nav.management_frame_count,
                management_title_candidates=nav.management_title_candidates,
                management_entry_candidates=nav.management_entry_candidates,
            )
    toolbar_valid = (
        trace.image_toolbar_result in bk.IMAGE_TOOLBAR_RESULTS
        and trace.image_toolbar_reason in bk.IMAGE_TOOLBAR_REASONS
        and trace.image_toolbar_editor_bucket in bk.IMAGE_TOOLBAR_BUCKETS
        and trace.image_toolbar_button_bucket in bk.IMAGE_TOOLBAR_BUCKETS
        and trace.image_toolbar_visible_bucket in bk.IMAGE_TOOLBAR_BUCKETS
    )
    shape = trace.baijia_editor_shape
    baijia_shape = None
    if isinstance(shape, dict) and set(shape) == set(bk.BAIJIA_EDITOR_SHAPE_FIELDS) and all(
        type(value) is str and value in bk.BAIJIA_EDITOR_SHAPE_FIELDS[key]
        for key, value in shape.items()
    ):
        baijia_shape = BaijiaEditorShapeDiagnostic(**shape)
    server_probe = trace.baijia_server_probe
    baijia_server_probe = None
    if isinstance(server_probe, dict) and set(server_probe) == set(bk.BAIJIA_SERVER_PROBE_FIELDS) and all(
        type(value) is str and value in bk.BAIJIA_SERVER_PROBE_FIELDS[key]
        for key, value in server_probe.items()
    ):
        baijia_server_probe = BaijiaServerProbeDiagnostic(**server_probe)
    return PreSubmitDiagnostic(
        stage=trace.stage if trace.stage in stages else "editor_prepare",
        failure_substage=(
            trace.failure_substage
            if trace.failure_substage in bk.FAILURE_SUBSTAGES else None
        ),
        final_request_status=(
            trace.final_request_status
            if trace.final_request_status in bk.FINAL_REQUEST_STATUSES else None
        ),
        final_receipt_status=(
            trace.final_receipt_status
            if trace.final_receipt_status in bk.FINAL_RECEIPT_STATUSES else None
        ),
        attempts=[
            BodyAttemptDiagnostic(
                strategy=_diagnostic_label(attempt.strategy, "unknown"),
                terminal_stage=(
                    attempt.terminal_stage
                    if attempt.terminal_stage in attempt_stages else "render"
                ),
                error_type=(
                    attempt.error_type if attempt.error_type in bk.DIAGNOSTIC_ERROR_TYPES
                    else "OtherError" if attempt.error_type else ""
                ),
                expected_structure=_structure_counts(attempt.expected_structure),
                actual_structure=_structure_counts(attempt.actual_structure),
                save_receipt=attempt.save_receipt,
                draft_reloaded=attempt.draft_reloaded,
            )
            for attempt in trace.attempts[:3]
        ],
        navigated_after_save=trace.navigated_after_save,
        editor_reacquired=trace.editor_reacquired,
        editor_navigation_result=(
            trace.editor_navigation_result
            if trace.editor_navigation_result in bk.EDITOR_NAVIGATION_RESULTS else None
        ),
        word_sync_state=(
            trace.word_sync_state if trace.word_sync_state in bk.WORD_SYNC_STATES else None
        ),
        frame_count_bucket=(
            trace.frame_count_bucket
            if trace.frame_count_bucket in bk.FRAME_COUNT_BUCKETS else None
        ),
        image_toolbar_result=trace.image_toolbar_result if toolbar_valid else None,
        image_toolbar_reason=trace.image_toolbar_reason if toolbar_valid else None,
        image_toolbar_editor_bucket=(
            trace.image_toolbar_editor_bucket if toolbar_valid else None
        ),
        image_toolbar_button_bucket=(
            trace.image_toolbar_button_bucket if toolbar_valid else None
        ),
        image_toolbar_visible_bucket=(
            trace.image_toolbar_visible_bucket if toolbar_valid else None
        ),
        declaration_probe=_toutiao_declaration_probe(trace.declaration_probe),
        sohu_navigation=sohu_navigation,
        baijia_editor_shape=baijia_shape,
        baijia_server_probe=baijia_server_probe,
    )


def _diagnostic_label(value, default: str) -> str:
    label = str(value or "")
    return label if re.fullmatch(r"[A-Za-z_][A-Za-z0-9_.-]{0,63}", label) else default


def _stable_label(value, default: str) -> str:
    label = str(value or "").strip().lower()
    if not label or len(label) > 64 or any(
        not (char.isalnum() or char in "_-.") for char in label
    ):
        return default
    return label


def _public_error_detail(code: ErrorCode) -> str:
    return {
        ErrorCode.LOGIN_REQUIRED: "登录态已失效，请重新登录",
        ErrorCode.CAPTCHA: "平台要求完成人机验证",
        ErrorCode.RATE_LIMIT: "平台当前限流，请按恢复时间稍后处理",
        ErrorCode.CONTENT_REJECTED: "内容不符合平台规则，请检查标题、正文、图片和必填项",
        ErrorCode.ACCOUNT_BANNED: "账号已被平台限制发布",
        ErrorCode.PLATFORM_DOWN: "平台编辑器或控件当前不可用，未确认进入最终提交",
        ErrorCode.UNSUPPORTED: "当前平台能力尚未通过安全验收",
        ErrorCode.FORMAT_REPAIR_EXHAUSTED: "正文写入未完成，未点击发布",
        ErrorCode.UNKNOWN: "发布结果无法确认，禁止自动重试",
    }.get(code, "发布失败")


def _capture_error_detail(code: ErrorCode, stage: str) -> str:
    """Return a bounded, content-free label for debug-bundle classification.

    Public result text intentionally stays generic. Failure bundles also need the current
    pre-submit control family, otherwise a title error described by the generic unknown text
    is incorrectly fingerprinted as a submit-control failure.
    """
    return {
        "title_input": "标题控件写入未确认",
        "cover_media": "封面控件写入未确认",
        "body_editor": "正文编辑器写入未确认",
        "body_media": "正文图片控件写入未确认",
        "body_write": "正文编辑器写入未确认",
        "publish_control": "发布控件检查未确认",
    }.get(stage, _public_error_detail(code))


def _publisher_exception_code(
    exc: BaseException, *, checkpointed: bool, stage: str,
) -> ErrorCode:
    """Classify executor failures without inventing an ambiguous submit outcome.

    Explicit publisher errors retain their contract. Untyped title-control exceptions are
    platform_down before the durable final-submit checkpoint; unrelated untyped failures stay
    unknown because their side effects have not been reviewed here.
    """
    if isinstance(exc, (asyncio.TimeoutError, TimeoutError)):
        return ErrorCode.UNKNOWN if checkpointed else ErrorCode.PLATFORM_DOWN
    if isinstance(exc, PyBrowserError):
        return exc.code
    if not checkpointed and stage == "title_input":
        return ErrorCode.PLATFORM_DOWN
    return ErrorCode.UNKNOWN


_ZHIHU_BODY_FAILURE_STAGES = frozenset({
    "clear.zhihu.blank_probe",
    "clear.zhihu.draft_clear",
    "write.zhihu.paste_dispatch.platform_down",
    "write.zhihu.paste_dispatch.timeout",
    "write.zhihu.paste_dispatch.other",
    "readback.zhihu.empty",
    "readback.zhihu.mismatch",
    "readback.zhihu.text_mismatch",
    "readback.zhihu.quote_mismatch",
    "readback.zhihu.paragraph_mismatch",
    "readback.zhihu.structure_mismatch",
    "readback.zhihu.marker_unavailable",
    "readback.zhihu.read_error",
})


def _public_format_error_detail(
    code: ErrorCode, platform_code: str, validation: FormatValidation | None
) -> str:
    """Expose only reviewed, content-free Zhihu body stages to the desktop."""
    detail = _public_error_detail(code)
    if (code == ErrorCode.FORMAT_REPAIR_EXHAUSTED and platform_code == "zhihu"
            and validation is not None
            and validation.failure_stage in _ZHIHU_BODY_FAILURE_STAGES):
        return f"{detail}（诊断：{validation.failure_stage}）"
    return detail


def _format_validation_from_failure(
    exc: PyBrowserError, publisher, platform_code: str
) -> FormatValidation | None:
    """将发布器的提交前格式失败收敛为无正文的结构化契约。"""
    raw = getattr(exc, "format_validation", None)
    message = (getattr(exc, "message", "") or str(exc)).lower()
    if not isinstance(raw, dict) and not any(term in message for term in _FORMAT_FAILURE_TERMS):
        return None

    raw = raw if isinstance(raw, dict) else {}
    expected = raw.get("expected_structure")
    if expected is None:
        expected = getattr(publisher, "_expected_body_structure", None)
    if expected is None:
        expected = getattr(publisher, "_article_expected_structure", None)
    actual = raw.get("actual_structure")
    capability = str(
        raw.get("capability")
        or bk.PLATFORM_FORMAT_CAPABILITIES.get(platform_code, "rich")
    )
    if capability not in {"rich", "rich_degraded", "plain"}:
        capability = "rich"
    try:
        coverage = max(0.0, min(1.0, float(raw.get("text_coverage", 0.0))))
    except (TypeError, ValueError):
        coverage = 0.0
    return FormatValidation(
        strategy=_stable_label(
            raw.get("strategy") or raw.get("mode"), "publisher_repair_chain"
        ),
        capability=capability,
        expected_structure=_structure_counts(expected),
        actual_structure=_structure_counts(actual),
        text_coverage=coverage,
        format_preserved=False,
        draft_reloaded=bool(raw.get("draft_reloaded", False)),
        reason="format_repair_exhausted",
        failure_stage=_stable_label(raw.get("failure_stage"), ""),
    )


def _format_validation_from_success(publisher, platform_code: str) -> FormatValidation | None:
    """Collect structure-only diagnostics, mandatory for dry runs."""
    result = getattr(publisher, "_body_write_result", None)
    if not isinstance(result, bk.BodyWriteResult):
        return None
    capability = str(result.capability or bk.PLATFORM_FORMAT_CAPABILITIES.get(platform_code, "rich"))
    if capability not in {"rich", "rich_degraded", "plain"}:
        return None
    return FormatValidation(
        strategy=_stable_label(result.strategy, "publisher_repair_chain"),
        capability=capability,
        expected_structure=_structure_counts(result.expected_structure),
        actual_structure=_structure_counts(result.actual_structure),
        text_coverage=max(0.0, min(1.0, float(result.text_coverage))),
        format_preserved=bool(result.format_preserved),
        draft_reloaded=bool(result.draft_reloaded),
        reason=_stable_label(result.reason, "validated"),
    )


def _direct_write_evidence_is_unread(validation: FormatValidation) -> bool:
    """A serialized zero-only summary is still an unread editor."""
    return (
        not validation.draft_reloaded
        and not validation.format_preserved
        and validation.text_coverage == 0
        and not any(validation.actual_structure.values())
    )


def _baijia_verified_editor_evidence(validation: FormatValidation) -> bool:
    """Accept exact official-model or trusted-input/reload evidence."""
    expected = validation.expected_structure
    verified_path = (
        (validation.strategy == "ueditor_official" and validation.reason == "editor_text_verified")
        or (validation.strategy == "trusted_html_paste" and validation.reason == "trusted_editor_reload_verified")
    )
    return (
        verified_path
        and validation.capability == "rich"
        and validation.text_coverage == 1.0
        and validation.format_preserved
        and (
            not validation.draft_reloaded if validation.strategy == "ueditor_official"
            else validation.draft_reloaded
        )
        and expected.get("text_length", 0) > 0
        and expected == validation.actual_structure
    )


def _sohu_verified_editor_evidence(validation: FormatValidation) -> bool:
    """Accept Sohu's pre-submit Quill text/image readback without fabricating rich format proof."""
    expected = validation.expected_structure
    actual = validation.actual_structure
    expected_text = expected.get("text_length", 0)
    return (
        validation.strategy == "html_only_paste"
        and validation.capability == "rich_degraded"
        and validation.reason == "editor_text_verified"
        and validation.text_coverage == 1.0
        and not validation.format_preserved
        and not validation.draft_reloaded
        and expected_text > 0
        and actual.get("text_length", 0) == expected_text
        and actual.get("image", 0) == expected.get("image", 0)
    )


def _zhihu_verified_plain_editor_evidence(validation: FormatValidation) -> bool:
    """Accept Zhihu's plain-text online-rule exact readback without fabricating rich format proof."""
    expected = validation.expected_structure
    actual = validation.actual_structure
    expected_text = expected.get("text_length", 0)
    non_text_expected = any(v != 0 for k, v in expected.items() if k != "text_length")
    non_text_actual = any(v != 0 for k, v in actual.items() if k != "text_length")
    return (
        validation.strategy == "insert_text"
        and validation.capability == "plain"
        and validation.reason == "editor_text_verified"
        and validation.text_coverage == 1.0
        and not validation.format_preserved
        and not validation.draft_reloaded
        and expected_text > 0
        and actual.get("text_length", 0) == expected_text
        and not non_text_expected
        and not non_text_actual
    )


def _bilibili_verified_editor_evidence(validation: FormatValidation) -> bool:
    expected = validation.expected_structure
    actual = validation.actual_structure
    length = expected.get("text_length", 0)
    return (
        validation.strategy in {"clipboard_html", "editor_state", "insert_html"}
        and validation.capability == "rich" and validation.reason == "write_dispatched"
        and validation.format_preserved and not validation.draft_reloaded
        and length > 0 and 0.8 <= validation.text_coverage <= 1.0
        and validation.text_coverage == actual.get("text_length", 0) / length
        and actual.get("image", 0) == expected.get("image", 0)
        and all(not expected.get(key) or actual.get(key, 0) > 0 for key in ("heading", "list_item", "bold"))
    )


def _toutiao_verified_editor_evidence(validation: FormatValidation) -> bool:
    """Accept Toutiao's pre-submit ProseMirror DOM readback proof."""
    expected = validation.expected_structure
    actual = validation.actual_structure
    expected_text = expected.get("text_length", 0)
    return (
        validation.strategy in {"html_only_paste", "prosemirror_transaction", "insert_html"}
        and validation.capability == "rich"
        and validation.reason == "write_dispatched"
        and validation.text_coverage == 1.0
        and validation.format_preserved
        and not validation.draft_reloaded
        and expected_text > 0
        and actual.get("text_length", 0) == expected_text
        and actual.get("image", 0) == expected.get("image", 0)
    )


def _validate_dry_run_format(platform_code: str, validation: FormatValidation | None) -> None:
    verify = {
        "baijiahao": _baijia_verified_editor_evidence,
        "sohu": _sohu_verified_editor_evidence,
        "zhihu": _zhihu_verified_plain_editor_evidence,
        "toutiao": _toutiao_verified_editor_evidence,
        "bilibili": _bilibili_verified_editor_evidence,
    }.get(platform_code)
    editor_verified = validation is not None and verify is not None and verify(validation)
    if (
        validation is None
        or (validation.reason != "write_dispatched" and not editor_verified)
        or validation.expected_structure.get("text_length", 0) <= 0
    ):
        raise FormatRepairExhaustedError(
            "发布器未返回正文写入完成证据",
            detail="missing_body_write_evidence",
            format_validation=validation.model_dump() if validation is not None else {},
        )
    if not editor_verified and (
        platform_code == "bilibili" or not _direct_write_evidence_is_unread(validation)
    ):
        raise FormatRepairExhaustedError(
            "正文写入证据与直接发布流程不符",
            detail="invalid_body_write_evidence",
            format_validation=validation.model_dump(),
        )


def _stable_post_id_from_url(platform_code: str, value: str) -> str:
    """Extract only well-known canonical article IDs from a direct article URL."""
    try:
        parsed = urlsplit(value or "")
    except ValueError:
        return ""
    host = (parsed.hostname or "").lower()
    path = parsed.path or ""
    code = (platform_code or "").strip().lower()
    patterns: dict[str, tuple[tuple[str, str], ...]] = {
        "csdn": ((r"(?:^|\.)csdn\.net$", r"/article/details/(\d+)"),),
        "bilibili": (
            (r"(?:^|\.)bilibili\.com$", r"/opus/(\d+)"),
            (r"(?:^|\.)bilibili\.com$", r"/read/cv(\d+)"),
        ),
        "zhihu": ((r"(?:^|\.)zhihu\.com$", r"/p/(\d+)"),),
        "jianshu": ((r"(?:^|\.)jianshu\.com$", r"/p/([A-Za-z0-9]+)"),),
        "toutiao": (
            (r"(?:^|\.)toutiao\.com$", r"/(?:article|item)/(\d+)"),
        ),
        "netease": ((r"(?:^|\.)163\.com$", r"/article/([A-Za-z0-9_-]+)\.html"),),
        "sohu": ((r"(?:^|\.)sohu\.com$", r"/a/(\d+_\d+)"),),
        "smzdm": ((r"(?:^|\.)smzdm\.com$", r"/p/([A-Za-z0-9_-]+)"),),
    }
    for host_pattern, path_pattern in patterns.get(code, ()):
        if re.search(host_pattern, host) and (match := re.search(path_pattern, path)):
            return match.group(1)
    if code == "baijiahao" and (host == "baijiahao.baidu.com" or host.endswith(".baidu.com")):
        query = parse_qs(parsed.query)
        candidate = (query.get("id") or query.get("nid") or [""])[0]
        if re.fullmatch(r"\d{6,}", candidate):
            return candidate
    return ""


class _FinalSubmitLatch:
    """One-shot guard for irreversible actions in the online publisher path.

    The durable server checkpoint prevents retries by another worker or
    process. This latch protects the remaining in-process window so locator
    fallbacks cannot trigger a primary or confirmation action twice after an
    earlier click may already have reached the platform.
    """

    def __init__(self, sink) -> None:
        self._sink = sink
        self.checkpointed = False
        self._continuations: set[tuple[str, str]] = set()
        self._pending_continuations: set[tuple[str, str]] = set()

    async def emit(self, step: str, detail: str = "") -> None:
        if detail == SUBMIT_STATE_FINAL_STARTED:
            if self.checkpointed:
                raise UnknownError("最终提交动作已经开始，禁止再次触发")
            if self._sink is None:
                raise UnknownError("最终提交检查点不可用，已阻止真实发布")
            await self._sink(step, detail)
            self.checkpointed = True
            return
        if detail == _FINAL_SUBMIT_CONTINUATION:
            if not self.checkpointed:
                raise UnknownError("最终确认不能早于最终提交检查点")
            key = (detail, step.strip())
            if not key[1]:
                raise UnknownError("最终确认动作名称为空")
            if key in self._continuations or key in self._pending_continuations:
                raise UnknownError("最终确认动作已经尝试，禁止再次触发")
            if sum(
                state == _FINAL_SUBMIT_CONTINUATION
                for state, _ in self._continuations
            ) >= _MAX_FINAL_SUBMIT_CONTINUATIONS:
                raise UnknownError("最终确认动作数量超出安全上限")
            # Prevent concurrent duplicate callbacks, but only commit the
            # action after its durable checkpoint succeeds.  An explicit
            # persistence failure happens before the platform click and is
            # therefore safe to retry; an ambiguous/lost response is rejected
            # by the server's persisted latch on the next callback.
            self._pending_continuations.add(key)
        elif detail == _FINAL_SUBMIT_CONTINUATION_END:
            if not any(state == _FINAL_SUBMIT_CONTINUATION for state, _ in self._continuations):
                raise UnknownError("最终确认阶段状态无效")
            key = (detail, step.strip())
            if not key[1] or key in self._continuations:
                raise UnknownError("最终确认阶段状态无效")
            self._continuations.add(key)
        if self._sink is not None:
            try:
                await self._sink(step, detail)
            except Exception:
                if detail == _FINAL_SUBMIT_CONTINUATION:
                    self._pending_continuations.discard(key)
                raise
        if detail == _FINAL_SUBMIT_CONTINUATION:
            self._pending_continuations.discard(key)
            self._continuations.add(key)


def _allow_page_init_scripts(platform_code: str) -> bool:
    """列举网旧编码页面在 Patchright + 代理下不能承受任何 init script。"""
    return (platform_code or "").strip().lower() != "lieju"

# 发布级总超时(看门狗):page.evaluate / fetch 等无默认超时,单点 stall 会把 publisher 永久挂住,
# 导致 LEASED context 永不回收(heartbeat 只探浏览器进程存活、回收只碰 IDLE)。给整篇 publish 套一道
# 硬超时:超时即取消 publisher 协程(CancelledError 沿栈回到 finally 关 page)。最终提交
# 检查点前归一为 platform_down；检查点后只有已完成的最终点击可签发回执。
_PUBLISH_TIMEOUT_S = 300.0


def _remaining_publish_seconds(gate: InterventionGate, started: float) -> float:
    return _PUBLISH_TIMEOUT_S - (time.monotonic() - started - gate.paused_seconds)


async def _publish_with_timeout(
    operation: Coroutine[Any, Any, PublishResult], gate: InterventionGate, started: float,
) -> PublishResult:
    """独立监控两段预算，即使发布器阻塞在页面调用中也能中止。"""
    async def watchdog() -> None:
        while True:
            gate.changed.clear()
            remaining = _remaining_publish_seconds(gate, started)
            if remaining <= 0:
                raise asyncio.TimeoutError
            await gate.wait_if_paused()
            if gate.changed.is_set():
                continue
            try:
                await asyncio.wait_for(gate.changed.wait(), timeout=remaining)
            except asyncio.TimeoutError:
                if not gate.changed.is_set():
                    raise

    publisher = asyncio.create_task(operation)
    timer = asyncio.create_task(watchdog())
    try:
        await asyncio.wait((publisher, timer), return_when=asyncio.FIRST_COMPLETED)
        if timer.done():
            timer.result()
        return publisher.result()
    finally:
        timer.cancel()
        publisher.cancel()
        await asyncio.gather(publisher, timer, return_exceptions=True)


# Keep the executor boundary fail-closed even when an internal caller bypasses
# the Go dispatch service. Values mirror selfmedia/spec.go and are covered by
# an exact 20-platform contract test.
_CONTENT_RULES: dict[str, tuple[int, int, int, bool, bool]] = {
    # title_min, title_max, content_min, cover_required, inline_image_required
    "baijiahao": (4, 30, 50, True, False),
    "toutiao": (2, 30, 50, False, False),
    "zhihu": (0, 100, 50, False, False),
    "csdn": (5, 100, 50, False, False),
    "weixin_mp": (1, 64, 50, True, False),
    "xiaohongshu": (0, 20, 1, False, True),
    "smzdm": (5, 64, 50, False, False),
    "qiehao": (5, 64, 50, False, False),
    "douyin": (0, 55, 1, False, True),
    "douyin_article": (1, 30, 1, True, False),
    "jianshu": (5, 100, 50, False, False),
    "sohu": (5, 72, 50, False, False),
    "netease": (5, 64, 50, False, False),
    "bilibili": (1, 40, 50, False, False),
    "taojianghu": (5, 80, 10, False, False),
    "eastmoney": (1, 64, 50, False, False),
    "topnews": (2, 35, 50, True, False),
    "lieju": (5, 30, 10, False, False),
    "yidian": (5, 30, 50, False, False),
    "tonghuashun": (1, 60, 50, False, False),
}
_REQUIRED_ACCOUNT_CONFIG: dict[str, tuple[tuple[str, bool], ...]] = {
    "taojianghu": (("topic_id", False), ("category_code", False)),
    "lieju": (
        ("city_code", False),
        ("category_code", False),
        ("zone_id", False),
        ("contact_phone", True),
        ("business_address", True),
    ),
}


def _publish_preflight(req: PublishRequest) -> str:
    """Validate request metadata without touching the browser or filesystem."""
    code = (req.platform_code or "").strip().lower()
    inspection_id = (req.opts.inspection_id or "").strip()
    if inspection_id and (
        os.environ.get("GEO_LOCAL_DOUYIN_INSPECTION") != "1"
        or not req.opts.dry_run
        or code not in {"douyin", "douyin_article"}
        or re.fullmatch(r"[0-9a-f]{32}", inspection_id) is None
        or req.opts.viewer_session_id != inspection_id
    ):
        return "本地发布前检查模式不可用"
    if code not in _CONTENT_RULES:
        return "不支持的发布平台"
    if (req.account.platform_code or "").strip().lower() != code:
        return "账号与目标平台不匹配"
    title = (req.article.title or "").strip()
    content = (req.article.content or "").strip()
    title_min, title_max, content_min, _, _ = _CONTENT_RULES[code]
    if not title:
        return "标题为空"
    if title_min and len(title) < title_min:
        return f"标题过短(至少 {title_min} 字)"
    if title_max and len(title) > title_max:
        return f"标题过长(上限 {title_max} 字)"
    if not content or (content_min and len(content) < content_min):
        return f"正文过短(至少 {content_min} 字)"

    for key, sensitive in _REQUIRED_ACCOUNT_CONFIG.get(code, ()):
        source = req.account.sensitive_config if sensitive else req.account.extra_config
        if not str(source.get(key, "") or "").strip():
            return f"账号缺少必要发布参数:{key}"
    return ""


def _readable_file(path: str) -> bool:
    path = (path or "").strip()
    if not path or not os.path.isfile(path) or not os.access(path, os.R_OK):
        return False
    try:
        with open(path, "rb") as fh:
            return bool(fh.read(1))
    except OSError:
        return False


def _publish_media_preflight(req: PublishRequest) -> str:
    """Require media that the publisher can actually upload.

    This runs after base64 payloads have been rehydrated. Remote URLs and
    Markdown/HTML image references are deliberately ignored: Playwright file
    inputs need a readable file in the executor's own filesystem.
    """
    code = (req.platform_code or "").strip().lower()
    if code not in _CONTENT_RULES:
        return "不支持的发布平台"
    _, _, _, cover_required, inline_required = _CONTENT_RULES[code]
    inline_paths = (req.article.inline_images or {}).values()
    has_inline = any(_readable_file(path) for path in inline_paths)
    has_cover = _readable_file(req.article.cover_local_path) or has_inline
    if code == "topnews" and str(
        req.account.extra_config.get("cover_mode", "small") or "small"
    ).strip().lower() == "none":
        cover_required = False
    if cover_required and not has_cover:
        return "该平台要求可读取的本地封面图"
    if inline_required and not has_inline:
        return "该平台要求可读取的本地正文插图"
    return ""


def _checkpoint_unknown_result(
    latch: _FinalSubmitLatch,
    *,
    error_code: ErrorCode | None = None,
    debug_bundle: str = "",
) -> PublishResult | None:
    """检查点后保留明确的失败分类，未分类失败仍禁止自动重试。"""
    if not latch.checkpointed or error_code not in (None, ErrorCode.UNKNOWN):
        return None
    return PublishResult(
        error_code=ErrorCode.UNKNOWN,
        error_detail="最终提交已开始但结果无法确认，请登录平台人工核验，禁止自动重试",
        debug_bundle=debug_bundle,
    )


def _cookies_to_playwright(account: Account) -> list[dict]:
    """CookieBundle.cookies → Playwright context.add_cookies 入参。

    Playwright 要求每条 cookie 要么带 (domain, path),要么带 url。无 domain 的 cookie 用
    bundle.domain 兜出一个 https url;两者都没有则丢弃(add_cookies 会因非法条目整体抛错,
    宁可少注一条也不能毁掉整批)。
    """
    out: list[dict] = []
    bundle = account.cookies
    fallback_host = (bundle.domain or "").lstrip(".")
    for c in bundle.cookies:
        item: dict = {
            "name": c.name,
            "value": c.value,
            "secure": c.secure,
            "httpOnly": c.httpOnly,
        }
        if c.domain:
            item["domain"] = c.domain
            item["path"] = c.path or "/"
        elif fallback_host:
            item["url"] = f"https://{fallback_host}/"
        else:
            # 既无 domain 也无 bundle.domain → 无法定位 origin,跳过该条。
            continue
        out.append(item)
    return out


def _storage_init_script(account: Account) -> str:
    """生成 page 级 init script:在目标 origin 文档脚本运行前注 localStorage/sessionStorage。

    storage 是 origin 作用域,只能在导航到该 origin 后才存在 —— 用 page.add_init_script 在每次
    导航的文档启动早期注入,且按 bundle.domain 收窄(hostname endsWith domain),避免把登录态
    泄漏到无关 origin。SPA 平台(知乎/CSDN 把 JWT 放 localStorage)靠这个;cookie-only 平台(博客园)
    localStorage/sessionStorage 为空 → 返回空串,调用方跳过注入(零副作用)。
    """
    ls = account.cookies.localStorage or {}
    ss = account.cookies.sessionStorage or {}
    if not ls and not ss:
        origins = getattr(account.cookies, "origins", None) or ()
        if any((item.localStorage or item.sessionStorage) for item in origins):
            return desktop_storage_seed_script(account)
        return ""
    host = (account.cookies.domain or "").lstrip(".")
    payload = json.dumps({"ls": ls, "ss": ss, "host": host}, ensure_ascii=False)
    return (
        "(() => { try {"
        " const data = __DATA__;"
        " const h = (location.hostname || '');"
        " if (data.host && !(h === data.host || h.endsWith('.' + data.host) || h.endsWith(data.host))) return;"
        " try { for (const k in data.ls) { localStorage.setItem(k, data.ls[k]); } } catch (e) {}"
        " try { for (const k in data.ss) { sessionStorage.setItem(k, data.ss[k]); } } catch (e) {}"
        "} catch (e) {} })()"
    ).replace("__DATA__", payload)


# 内联图片字节嗅探(写临时文件时给个合理扩展名;个别平台的 file chooser 校验后缀)。
def _sniff_image_ext(data: bytes) -> str:
    if data[:3] == b"\xff\xd8\xff":
        return ".jpg"
    if data[:8] == b"\x89PNG\r\n\x1a\n":
        return ".png"
    if data[:6] in (b"GIF87a", b"GIF89a"):
        return ".gif"
    if len(data) >= 12 and data[:4] == b"RIFF" and data[8:12] == b"WEBP":
        return ".webp"
    if data[:2] == b"BM":
        return ".bmp"
    return ".png"  # 默认 .png(多数平台接受;真类型由内容定,扩展名仅作 file chooser 兜底)


def rehydrate_article_images(article, *, files: imageutil.UploadImages | None = None) -> Callable[[], None]:
    """把 Go 内联(base64)的封面/插图字节落成**容器本地**临时文件,回填 article.cover_local_path /
    article.inline_images,使各 publisher 的 set_input_files 拿到的是执行器内真实存在的文件。

    ⭐根因:Go(geo-server)与本执行器(pybrowser 容器)不共享文件系统,Go 落盘的本地路径在容器内
    不存在 → 直接 set_input_files 必失败(百家号封面/抖音/小红书 "图片 SetFiles 失败")。这里据随请求
    内联的字节在容器内重落临时文件,彻底摆脱"跨进程共享盘"假设。

    返回 cleanup,统一清理本次请求的落盘图片和压缩产物。
    inline_images_b64 的键与 inline_images 相同(原始 URL/ref),回填后 publisher 的 resolve_inline_local 仍命中。
    """
    files = files or imageutil.UploadImages()
    cover_b64 = (getattr(article, "cover_image_b64", "") or "").strip()
    inline_b64 = getattr(article, "inline_images_b64", None) or {}
    if not cover_b64 and not inline_b64:
        return files.close

    try:
        tmpdir = files.directory
    except OSError as exc:
        _log.warning("内联图片临时目录创建失败", extra={"fields": {"exception_type": type(exc).__name__}})
        return files.close
    counter = {"n": 0}

    def _write(b64: str) -> str:
        try:
            data = base64.b64decode(b64, validate=True)
        except (binascii.Error, TypeError, ValueError):
            return ""
        if not data:
            return ""
        counter["n"] += 1
        path = os.path.join(tmpdir, f"img{counter['n']}{_sniff_image_ext(data)}")
        try:
            with open(path, "wb") as fh:
                fh.write(data)
        except OSError as exc:
            _log.warning(
                "内联图片落盘失败",
                extra={"fields": {"exception_type": type(exc).__name__}},
            )
            return ""
        return path

    try:
        if cover_b64:
            path = _write(cover_b64)
            if path:
                article.cover_local_path = path

        if inline_b64:
            merged = dict(getattr(article, "inline_images", None) or {})
            for ref, b64 in inline_b64.items():
                path = _write(b64)
                if path:
                    merged[ref] = path
            article.inline_images = merged

        _log.info(
            "rehydrate 内联图片",
            extra={"fields": {"dir": tmpdir, "count": counter["n"], "cover": bool(cover_b64)}},
        )
    except BaseException:
        files.close()
        raise

    return files.close


class _InterventionRequest(BaseModel):
    action: Literal["pause", "resume", "status"]
    attempt_id: str = ""


@router.post("/v1/publish/{session_id}/intervention", dependencies=[Depends(require_token)])
async def intervention(session_id: str, body: _InterventionRequest) -> dict:
    gate = intervention_registry.get(session_id)
    if gate is None:
        raise HTTPException(status_code=404, detail="publish_session_not_found")
    if not gate.allow_manual_intervention:
        raise HTTPException(status_code=409, detail="intervention_not_allowed")
    if (gate.attempt_id or body.attempt_id) and body.attempt_id != gate.attempt_id:
        raise HTTPException(status_code=409, detail="attempt_mismatch")
    if body.action != "status":
        try:
            if body.action == "pause":
                gate.pause()
            else:
                gate.resume()
        except InterventionError as exc:
            raise HTTPException(status_code=409, detail=exc.detail) from exc
    manual = gate.state == "paused"
    return {
        "ok": True,
        "control_mode": "manual" if manual else "agent",
        "readonly": not manual,
        "remaining_intervention_seconds": gate.remaining_intervention_seconds,
    }


@router.post("/v1/publish", response_model=PublishResult, dependencies=[Depends(require_token)])
async def publish(req: PublishRequest, request: Request) -> PublishResult:
    registry.autodiscover()
    if reason := _publish_preflight(req):
        return PublishResult(error_code=ErrorCode.CONTENT_REJECTED, error_detail=reason)
    # Rehydrate before acquiring a browser so invalid/missing upload media is
    # rejected without consuming a pool slot. All exits below clean the temp
    # directory, including media rejection and pool acquisition failure.
    files = imageutil.UploadImages()
    cleanup_imgs = rehydrate_article_images(req.article, files=files)
    try:
        if reason := _publish_media_preflight(req):
            return PublishResult(error_code=ErrorCode.CONTENT_REJECTED, error_detail=reason)
        article = req.article
        if _readable_file(article.cover_local_path):
            article.cover_local_path = await files.compress(article.cover_local_path)
        for ref, path in article.inline_images.items():
            if _readable_file(path):
                article.inline_images[ref] = await files.compress(path)
        return await _publish_with_browser(req, request)
    finally:
        cleanup_imgs()


async def _publish_with_browser(req: PublishRequest, request: Request) -> PublishResult:
    pool = request.app.state.pool
    allow_init_scripts = _allow_page_init_scripts(req.platform_code)
    try:
        lease = await pool.acquire(
            req.account.id,
            req.proxy_url,
            no_init_scripts=not allow_init_scripts,
        )
    except PoolUnavailableError as exc:
        exc_type = type(exc).__name__
        _log.warning("pool unavailable", extra={"fields": {"exception_type": exc_type}})
        return PublishResult(
            error_code=ErrorCode.PLATFORM_DOWN,
            error_detail=f"浏览器资源暂不可用({exc_type})",
        )

    # viewer 旁观 session_id(Go 透传);进度回调钩子(callback_url 空 → None → 全程 no-op)。
    sid = (req.opts.viewer_session_id or "").strip()
    raw_on_step = make_on_step(
        callback_url=req.opts.callback_url,
        record_id=req.opts.record_id,
        viewer_session_id=sid,
        attempt_id=req.opts.attempt_id,
    )
    final_submit_latch = _FinalSubmitLatch(raw_on_step)
    if _requires_sohu_child_binding(
        req.platform_code, req.opts.page_rules_version, req.opts.dry_run
    ):
        req.opts._sohu_child_binding = make_sohu_child_binding(
            callback_url=req.opts.callback_url,
            viewer_session_id=sid,
            attempt_id=req.opts.attempt_id,
        )
    if _requires_toutiao_subject_binding(
        req.platform_code, req.opts.page_rules_version, req.opts.dry_run
    ):
        req.opts._toutiao_subject_binding = make_toutiao_subject_binding(
            callback_url=req.opts.callback_url,
            viewer_session_id=sid,
            attempt_id=req.opts.attempt_id,
        )
    if _requires_baijia_subject_binding(
        req.platform_code, req.opts.page_rules_version, req.opts.dry_run
    ):
        req.opts._baijia_subject_binding = make_baijia_subject_binding(
            callback_url=req.opts.callback_url,
            viewer_session_id=sid,
            attempt_id=req.opts.attempt_id,
        )

    gate = InterventionGate(
        session_id=sid, attempt_id=req.opts.attempt_id,
        allow_manual_intervention=req.opts.allow_manual_intervention,
    )

    async def on_step(step: str, detail: str = "") -> None:
        await gate.wait_if_paused()
        if detail == SUBMIT_STATE_FINAL_STARTED or step in _STRICT_CHECKPOINT_STEPS:
            gate.lock()
        if detail == _FINAL_SUBMIT_CONTINUATION:
            bk.require_publish_confirmation()
        await final_submit_latch.emit(step, detail)

    # 打码器(solve_url 空 → None → publisher 遇码回落人工)+ 验证码现场累加器(供失败调试包留证)。
    # solve_url 由 Go 经 opts.captcha_solve_url 下发;token 与 on_step 同源(supervisor 共享密钥)。
    solve_captcha = make_solve_captcha(
        solve_url=req.opts.captcha_solve_url, token=get_config().token
    )
    captcha_trace = CaptchaTrace()

    # 失败现场调试包记录器(new_page 后挂监听;失败时 page 关闭前采集)。在 try 外置 None,
    # 使外层 except 即便在 new_page 之前就出错也能安全引用(recorder 仍为 None → 不附调试包)。
    recorder: FailureRecorder | None = None
    pub = None
    trace = bk.start_pre_submit_trace()
    inspection_retained = False
    post_submit_diagnostic: (
        PostSubmitDiagnostic | SohuPostSubmitDiagnostic | BaijiaPostSubmitDiagnostic | None
    ) = None

    gate_token = set_current_gate(gate)
    try:
        if raw_on_step is not None:
            await on_step("打开浏览器")
        try:
            await lease.context.apply_cookies(_cookies_to_playwright(req.account))
        except Exception as exc:  # noqa: BLE001 cookie 注入失败按登录失效处理
            # Playwright 的 cookie 校验异常可能回显整条 cookie/value，禁止写日志或持久化。
            exc_type = type(exc).__name__
            _log.warning("apply_cookies 失败", extra={"fields": {"exception_type": exc_type}})
            return PublishResult(
                error_code=ErrorCode.LOGIN_REQUIRED,
                error_detail=f"cookie 注入失败({exc_type})，请重新登录",
                pre_submit_diagnostic=_pre_submit_diagnostic(trace),
            )

        page: "Page" = await lease.context.new_page()
        # 失败现场记录器:必须在 publisher 跑之前挂监听,才能采到途中已发生的网络/控制台/JS异常。
        recorder = FailureRecorder(
            page,
            platform_code=req.platform_code,
            account=req.account,
            article=req.article,
            opts=req.opts,
            captcha_trace=captcha_trace,  # 验证码没过/卡住时,把本次识别现场写进失败调试包 captcha/
            proxy_url=req.proxy_url,  # manifest 记脱敏出口(host:port),CDN 挂起类故障按出口归因
        )
        recorder.attach()
        # 粗粒度兜底:注册/导航前再报一帧。
        if raw_on_step is not None:
            await on_step("准备编辑器")
        # viewer 旁观:必须在 publisher 导航编辑器之前就把 page 注册进 registry(命门同 login.py:244-246),
        # 否则 geo-server 旁观 WS 早连取到 None → 前端无限重连黑屏。readonly=True=只推帧不收输入(旁观)。
        viewer_sid = publish_viewer_session_id(sid)
        if sid:
            viewer_registry.put(ViewerSession(session_id=viewer_sid, page=page, readonly=True))
            intervention_registry.put(gate)
        try:
            init_js = _storage_init_script(req.account)
            # 列举网 GB2312/GBK 在 Patchright + 代理下与任意 init script 冲突；该平台
            # 登录态以 cookie 为准，必须连 page 级 storage init script 也完全跳过。
            if init_js and allow_init_scripts:
                try:
                    await page.add_init_script(init_js)
                except Exception as exc:  # noqa: BLE001 注 storage 失败不致命(多数平台 cookie 足够)
                    _log.debug(
                        "storage init script 注入失败",
                        extra={"fields": {"exception_type": type(exc).__name__}},
                    )

            pub = registry.get(req.platform_code)
            # 增量接入:用 inspect.signature 探测 publisher 声明了哪些可选形参,只给声明了的传,
            # 未改造平台照旧零改不报错(on_step / solve_captcha / captcha_trace 均按此门控)。
            kwargs: dict = {}
            pub_params = inspect.signature(pub.publish).parameters
            if (raw_on_step is not None or gate.allow_manual_intervention) and "on_step" in pub_params:
                kwargs["on_step"] = on_step
            if solve_captcha is not None and "solve_captcha" in pub_params:
                kwargs["solve_captcha"] = solve_captcha
            if "captcha_trace" in pub_params:
                kwargs["captcha_trace"] = captcha_trace
            observer = PostSubmitNavigationObserver(
                platform_code=req.platform_code, article=req.article,
                publisher=pub, checkpointed=lambda: final_submit_latch.checkpointed,
                timeout_s=min(
                    _NAVIGATION_GRACE_S,
                    _reviewed_observation_timeout(req.platform_code, req.opts.page_rules_version),
                ),
            )
            observer_token = install_observer(observer)
            publish_started = time.monotonic() - gate.paused_seconds

            try:
                receipt_wait_failed = False
                try:
                    await gate.wait_if_paused()
                    exec_page = wrap_page_for_intervention(page, gate)
                    result = await _publish_with_timeout(
                        pub.publish(exec_page, req.account, req.article, req.opts, **kwargs),
                        gate, publish_started,
                    )
                except Exception as exc:
                    if (
                        not req.opts.dry_run
                        and final_submit_latch.checkpointed
                        and observer.final_click_completed
                        and not isinstance(exc, InterventionTimeoutError)
                        and (
                            isinstance(exc, (UnknownError, asyncio.TimeoutError, TimeoutError))
                            or (
                                type(exc).__name__ == "TimeoutError"
                                and type(exc).__module__.startswith(("playwright.", "patchright."))
                            )
                        )
                    ):
                        receipt_wait_failed = True
                        result = PublishResult()
                    else:
                        if final_submit_latch.checkpointed:
                            post_submit_diagnostic = await _record_missing_navigation(
                                pub, page, req.platform_code
                            )
                        cap_code = _publisher_exception_code(
                            exc, checkpointed=final_submit_latch.checkpointed,
                            stage=trace.stage,
                        )
                        cap_detail = _capture_error_detail(cap_code, trace.stage)
                        await recorder.capture(cap_code.value, cap_detail, exc)
                        raise

                if req.opts.dry_run:
                    validation = _format_validation_from_success(pub, req.platform_code)
                    _validate_dry_run_format(req.platform_code, validation)
                    result.format_validation = validation
                else:
                    if result.error_code is not None:
                        result.pre_submit_diagnostic = _pre_submit_diagnostic(trace)
                        if final_submit_latch.checkpointed and result.error_code == ErrorCode.UNKNOWN:
                            result.post_submit_diagnostic = await _record_missing_navigation(
                                pub, page, req.platform_code
                            )
                        return result
                    if not final_submit_latch.checkpointed:
                        if raw_on_step is not None:
                            await on_step("发布器缺少最终提交前检查点，结果待人工核验", SUBMIT_STATE_FINAL_STARTED)
                        raise UnknownError("发布器未执行最终提交前检查点，结果禁止确认为成功或自动重试")
                    if not observer.final_click_completed:
                        post_submit_diagnostic = await _record_missing_navigation(pub, page, req.platform_code)
                        raise UnknownError("最终发布点击未完成，禁止确认为成功或自动重试")

                    evidence = observer.evidence
                    if evidence is None and not receipt_wait_failed:
                        remaining = _remaining_publish_seconds(gate, publish_started)
                        evidence = await observer.wait(min(_NAVIGATION_GRACE_S, max(0.0, remaining)))
                    if evidence is not None:
                        _apply_navigation_evidence(result, evidence)
                        bk.mark_final_receipt_status("loaded_destination")
                    else:
                        result.submission_receipt = "final_click_submitted"
                    _normalize_success_evidence(req.platform_code, result)
                    try:
                        result.format_validation = _format_validation_from_success(pub, req.platform_code)
                    except Exception:
                        result.format_validation = None
                result.pre_submit_diagnostic = _pre_submit_diagnostic(trace)
                if raw_on_step is not None:
                    await on_step("发布完成")
                if req.opts.inspection_id:
                    if result.platform_post_id != "dry-run":
                        raise UnknownError("发布前检查未返回 dry-run 标记")
                    if req.platform_code in {"douyin", "douyin_article"}:
                        await bk.eval_script(
                            page, None, default=None, _arg=None,
                            _func="()=>{window.scrollTo(0,0);return true;}",
                        )
                    recorder.detach()
                    await inspection_registry.retain(sid, page, pool, lease)
                    result.inspection_id = sid
                    inspection_retained = True
                return result
            finally:
                reset_observer(observer_token)
                await observer.close()
        finally:
            gate.lock()
            # 先摘 viewer 注册再关 page(避免 WS 端拿到已关 page),与 login._release 同序。
            if not inspection_retained:
                if viewer_sid:
                    viewer_registry.drop(viewer_sid)
                if recorder is not None:
                    recorder.detach()
                try:
                    await page.close()
                except Exception:  # noqa: BLE001
                    pass
    except PyBrowserError as exc:
        bundle = recorder.last_bundle_rel if recorder is not None else ""
        if guarded := _checkpoint_unknown_result(
            final_submit_latch, error_code=exc.code, debug_bundle=bundle or ""
        ):
            if not trace.final_receipt_status:
                bk.mark_final_receipt_status("unconfirmed")
            guarded.pre_submit_diagnostic = _pre_submit_diagnostic(trace)
            guarded.post_submit_diagnostic = post_submit_diagnostic
            return guarded
        if isinstance(exc, InterventionTimeoutError):
            return PublishResult(
                error_code=ErrorCode.UNKNOWN, error_detail=exc.message,
                debug_bundle=bundle or "", pre_submit_diagnostic=_pre_submit_diagnostic(trace),
            )
        validation = None
        if not final_submit_latch.checkpointed or isinstance(exc, FormatRepairExhaustedError):
            validation = _format_validation_from_failure(exc, pub, req.platform_code)
        error_code = (
            ErrorCode.FORMAT_REPAIR_EXHAUSTED if validation is not None else exc.code
        )
        _log.info(
            "publish 业务失败",
            extra={"fields": {"code": error_code.value, "platform": req.platform_code, "error_type": type(exc).__name__, "debug_bundle": bundle or ""}},
        )
        return PublishResult(
            error_code=error_code,
            error_detail=_public_format_error_detail(error_code, req.platform_code, validation),
            debug_bundle=bundle or "",
            format_validation=validation,
            pre_submit_diagnostic=_pre_submit_diagnostic(trace),
        )
    except (asyncio.TimeoutError, TimeoutError):
        bundle = recorder.last_bundle_rel if recorder is not None else ""
        if guarded := _checkpoint_unknown_result(final_submit_latch, debug_bundle=bundle or ""):
            if not trace.final_receipt_status:
                bk.mark_final_receipt_status("unconfirmed")
            guarded.pre_submit_diagnostic = _pre_submit_diagnostic(trace)
            guarded.post_submit_diagnostic = post_submit_diagnostic
            return guarded
        _log.warning(
            "publish 超时被中止(看门狗)",
            extra={"fields": {"platform": req.platform_code, "timeout_s": _PUBLISH_TIMEOUT_S, "debug_bundle": bundle or ""}},
        )
        return PublishResult(
            error_code=ErrorCode.PLATFORM_DOWN,
            error_detail=f"发布超时(>{int(_PUBLISH_TIMEOUT_S)}s)被中止",
            debug_bundle=bundle or "",
            pre_submit_diagnostic=_pre_submit_diagnostic(trace),
        )
    except Exception as exc:  # noqa: BLE001 未分类异常仅按已审核阶段收敛
        bundle = recorder.last_bundle_rel if recorder is not None else ""
        if guarded := _checkpoint_unknown_result(final_submit_latch, debug_bundle=bundle or ""):
            if not trace.final_receipt_status:
                bk.mark_final_receipt_status("unconfirmed")
            guarded.pre_submit_diagnostic = _pre_submit_diagnostic(trace)
            guarded.post_submit_diagnostic = post_submit_diagnostic
            return guarded
        exc_type = type(exc).__name__
        error_code = _publisher_exception_code(
            exc, checkpointed=final_submit_latch.checkpointed, stage=trace.stage,
        )
        _log.warning(
            "publish 未分类失败",
            extra={"fields": {"platform": req.platform_code, "exception_type": exc_type, "debug_bundle": bundle or ""}},
        )
        return PublishResult(
            error_code=error_code,
            error_detail=(
                _public_error_detail(error_code)
                if error_code == ErrorCode.PLATFORM_DOWN
                else f"未分类发布器异常({exc_type})"
            ),
            debug_bundle=bundle or "",
            pre_submit_diagnostic=_pre_submit_diagnostic(trace),
        )
    finally:
        reset_current_gate(gate_token)
        gate.lock()
        if sid and intervention_registry.get(sid) is gate:
            intervention_registry.drop(sid)
        bk.clear_pre_submit_trace()
        if not inspection_retained:
            await pool.release(lease)


@router.post("/v1/dry-run-inspections/{inspection_id}/close", dependencies=[Depends(require_token)])
async def close_dry_run_inspection(inspection_id: str) -> dict[str, bool]:
    """Close a local inspection before Go releases the durable account lease."""
    if re.fullmatch(r"[0-9a-f]{32}", inspection_id) is None:
        return {"closed": False}
    return {"closed": await inspection_registry.close(inspection_id)}


@router.post("/v1/health/account", dependencies=[Depends(require_token)])
async def health_account(req: HealthAccountRequest, request: Request) -> dict:
    """注 cookie 打平台后台首页判登录态(对应 Go platformaccount healthcheck)。

    返回镜像 Go HealthReport 的小写字段:{ok, status, note, quota_left}。池不可用 → platform_down。
    """
    registry.autodiscover()
    pool = request.app.state.pool

    account = req.account
    allow_init_scripts = _allow_page_init_scripts(account.platform_code)
    from ..pool import fingerprint as fp

    fp_seed = fp.account_fingerprint_seed(account)
    health_acquire_kwargs: dict[str, object] = {
        "no_init_scripts": not allow_init_scripts,
        "ephemeral": True,
    }
    if fp_seed and fp_seed != account.id:
        health_acquire_kwargs["fingerprint_seed"] = fp_seed
    try:
        lease = await pool.acquire(
            account.id,
            req.proxy_url,
            **health_acquire_kwargs,
        )
    except PoolUnavailableError as exc:
        return {
            "ok": False,
            "status": "platform_down",
            "note": f"浏览器资源暂不可用: error_type={type(exc).__name__}",
            "quota_left": -1,
        }

    try:
        try:
            await lease.context.apply_cookies(_cookies_to_playwright(account))
        except Exception as exc:  # noqa: BLE001
            # Playwright validation errors may echo the rejected cookie dict,
            # including its value.  Health notes can be persisted by Go, so
            # expose only the exception type and never the credential payload.
            return {
                "ok": False,
                "status": "unknown",
                "note": f"注入 cookie 失败: error_type={type(exc).__name__}",
                "quota_left": -1,
            }

        page = await lease.context.new_page()
        author_observer = (
            BaijiaAuthorObserver(page) if account.platform_code == "baijiahao" else None
        )
        try:
            # Health checks navigate after this point. Install the same
            # origin-scoped storage bootstrap used by publish so SPA accounts
            # whose auth token lives in local/session storage are validated
            # against the complete candidate, without clicking or submitting.
            init_js = (
                desktop_storage_seed_script(account)
                if account.platform_code == "baijiahao"
                else _storage_init_script(account)
            )
            if init_js and allow_init_scripts:
                await page.add_init_script(init_js)
            pub = registry.get(account.platform_code)
            try:
                ok = await pub.check_health(page, account)
            except NotImplementedError:
                return {"ok": False, "status": "unknown", "note": "该平台未实现保活检测", "quota_left": -1}
            if ok:
                # best-effort 抓平台真实昵称(check_health 已导航到后台首页 → 当前页 DOM 可抽)。
                # 供 Go「粘贴 Cookie 添加账号」回落作账号备注名;抓不到返回 ""(Go 端保留默认名)。
                nickname = ""
                author_probe_state = ""
                if account.platform_code == "baijiahao":
                    nickname, author_probe_state = await probe_baijiahao_author(
                        page, author_observer
                    )
                else:
                    try:
                        from ..prober import common as prober_common

                        nickname = await prober_common.extract_account_name_generic(
                            page, platform_code=account.platform_code
                        )
                    except Exception:  # noqa: BLE001
                        nickname = ""
                result = {"ok": True, "status": "healthy", "note": "已登录", "quota_left": -1, "account_name": nickname or ""}
                if author_probe_state:
                    result["author_probe_state"] = author_probe_state
                return result
            return {"ok": False, "status": "expired", "note": "cookie 已失效", "quota_left": -1}
        finally:
            if author_observer is not None:
                author_observer.close()
            try:
                await page.close()
            except Exception:  # noqa: BLE001
                pass
    except PyBrowserError as exc:
        return {
            "ok": False,
            "status": exc.code.value,
            "note": _public_error_detail(exc.code),
            "quota_left": -1,
        }
    except Exception as exc:  # noqa: BLE001
        return {
            "ok": False,
            "status": "unknown",
            "note": f"账号状态检查失败: error_type={type(exc).__name__}",
            "quota_left": -1,
        }
    finally:
        await pool.release(lease)
