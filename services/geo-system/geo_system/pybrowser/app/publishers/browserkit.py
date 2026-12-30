"""browserkit —— 平台无关的低层发文原语(逐字节移植自 Go
internal/domain/platform/browserkit/primitives.go + render.go/images.go 的纯函数部分)。

设计取向(照搬 Go 包注释):旧体系 A 把这些做成 DB 里的 JSON 步骤(browserpub DSL),
通用引擎再翻译执行 —— 通用 DSL 啃不动各家复杂编辑器,已下线。本包只沉淀**平台无关**的
低层动作,供各平台 publisher 直接按 BK_API 签名调用;平台特有的奇技(百家号 ClipboardEvent
合成、头条 SVG 指纹、Quill model 同步)各自写在平台模块里。

与 Go 的不可避免差异:
  - go-rod `page.Eval(js, args...)` → Playwright `page.evaluate(js, arg)`(单实参);需要多实参的
    JS 改成接收一个数组/对象并在函数体里解构。
  - go-rod 的 `proto.NetworkResponseReceived` 被动监听 → Playwright `page.on("response")` +
    `Response.text()`。
  - 注:cookies/UA/14 段指纹/Client Hints 已由常驻池(IdentityContext)在 context 级注入,
    localStorage/sessionStorage 由 api/publish 注入 —— **publisher 不要在这里重复注入指纹/cookie**。

铁律:对隐藏 <input type=file> 用 CDP DOM.setFileInputFiles(Playwright set_input_files 底层即此),
绝不去点系统文件框;判图床上传完成靠轮询 naturalWidth,绝不固定 sleep;合成事件优先(抗共享
浏览器抢焦点导致的静默落空)。
"""

from __future__ import annotations

import asyncio
from collections.abc import Awaitable, Callable, Sequence
from contextvars import ContextVar
from dataclasses import dataclass, field
import hashlib
from html.parser import HTMLParser
import inspect
import re
import unicodedata
from typing import TYPE_CHECKING, Any, Literal, Mapping
from urllib.parse import urlsplit, urlunsplit

from ..intervention import active_time, wait_if_paused
from ..logging import get_logger
from ..post_submit_navigation import (
    classify_loaded_article_page,
    note_final_publish_click,
    note_final_publish_click_completed,
    reject_final_click_success,
    require_publish_confirmation,
)
from ..publish_protocol import (
    BODY_WRITE_REASON_FORMAT_REPAIR_EXHAUSTED,
    MAX_BODY_WRITE_STRATEGIES,
)

if TYPE_CHECKING:
    from playwright.async_api import Locator, Page

_log = get_logger("publishers.browserkit")


FormatCapability = Literal["rich", "rich_degraded", "plain"]


# 平台正文能力只描述发布器应兑现的格式契约，不描述具体编辑器实现。新平台必须显式加入，
# 避免未知平台被意外当成纯文本平台而绕过格式校验。
PLATFORM_FORMAT_CAPABILITIES: Mapping[str, FormatCapability] = {
    "baijiahao": "rich",
    "toutiao": "rich",
    "zhihu": "rich",
    "csdn": "rich",
    "weixin_mp": "rich",
    "xiaohongshu": "plain",
    "smzdm": "rich",
    "qiehao": "rich",
    "douyin": "plain",
    "douyin_article": "rich",
    "jianshu": "rich_degraded",
    "sohu": "rich_degraded",
    "netease": "rich_degraded",
    "bilibili": "rich",
    "taojianghu": "rich",
    "eastmoney": "rich",
    "topnews": "rich",
    "lieju": "plain",
    "yidian": "rich",
    "tonghuashun": "rich",
}


@dataclass(frozen=True, slots=True)
class StructureSummary:
    """正文可见内容及关键语义节点的稳定摘要。"""

    text_length: int = 0
    text_fingerprint: str = ""
    heading: int = 0
    paragraph: int = 0
    bold: int = 0
    list_item: int = 0
    blockquote: int = 0
    table: int = 0
    image: int = 0
    link: int = 0
    code: int = 0
    italic: int = 0
    # Hashes only: prove semantic structure without retaining article text or
    # HTML in the persisted diagnostic payload.
    heading_level_fingerprint: str = ""
    heading_fingerprint: str = ""
    heading_text_fingerprint: str = ""
    paragraph_fingerprint: str = ""
    bold_fingerprint: str = ""
    image_order_fingerprint: str = ""
    image_anchor_fingerprint: str = ""
    link_target_fingerprint: str = ""
    list_fingerprint: str = ""
    table_fingerprint: str = ""
    table_shape_fingerprint: str = ""
    table_cell_text_fingerprint: str = ""
    table_cell_kind_fingerprint: str = ""
    blockquote_fingerprint: str = ""
    italic_fingerprint: str = ""
    code_fingerprint: str = ""
    link_fingerprint: str = ""


@dataclass(frozen=True, slots=True)
class BodyWriteResult:
    """正文写入的内部结果；``dispatched`` 表示写入调用已完成。"""

    # ``mode`` is the historical spelling used by existing publishers.  New
    # shared code uses ``strategy``; __post_init__ keeps both views identical.
    mode: str = ""
    capability: FormatCapability = "rich"
    expected_structure: StructureSummary = field(default_factory=StructureSummary)
    actual_structure: StructureSummary = field(default_factory=StructureSummary)
    format_preserved: bool = False
    dispatched: bool = False
    reason: str = ""
    strategy: str = ""
    text_coverage: float = -1.0
    draft_reloaded: bool = False
    attempts: tuple[BodyWriteAttempt, ...] = ()
    failure_stage: str = ""

    def __post_init__(self) -> None:
        if self.mode and self.strategy and self.mode != self.strategy:
            raise ValueError("BodyWriteResult mode and strategy disagree")
        resolved = self.strategy or self.mode
        object.__setattr__(self, "mode", resolved)
        object.__setattr__(self, "strategy", resolved)
        coverage = self.text_coverage
        if coverage < 0:
            coverage = text_coverage(self.expected_structure, self.actual_structure)
        object.__setattr__(self, "text_coverage", max(0.0, min(1.0, float(coverage))))


@dataclass(slots=True)
class BodyWriteAttempt:
    """Bounded, content-free evidence for one pre-submit body strategy."""

    strategy: str
    terminal_stage: str = "render"
    error_type: str = ""
    expected_structure: StructureSummary = field(default_factory=StructureSummary)
    actual_structure: StructureSummary = field(default_factory=StructureSummary)
    save_receipt: bool | None = None
    draft_reloaded: bool | None = None


@dataclass(slots=True)
class SohuNavigationTrace:
    direct_route: str = "unobserved"
    direct_status: str = "unobserved"
    management_route: str = "unobserved"
    management_status: str = "unobserved"
    matrix_state: str = "unobserved"
    account_binding: str = "unverified"
    entry_candidates: str = "unobserved"
    after_click_route: str = "unobserved"
    new_editor_tabs: str = "unobserved"
    title_candidates: str = "unobserved"
    body_editors: str = "unobserved"
    direct_root_state: str = "unobserved"
    direct_frame_count: str = "unobserved"
    direct_title_candidates: str = "unobserved"
    direct_entry_candidates: str = "unobserved"
    management_root_state: str = "unobserved"
    management_frame_count: str = "unobserved"
    management_title_candidates: str = "unobserved"
    management_entry_candidates: str = "unobserved"


@dataclass(slots=True)
class PreSubmitTrace:
    stage: str = "editor_prepare"
    failure_substage: str = ""
    final_request_status: str = ""
    final_receipt_status: str = ""
    attempts: list[BodyWriteAttempt] = field(default_factory=list)
    navigated_after_save: bool | None = None
    editor_reacquired: bool | None = None
    draft_save_attempted: bool = False
    editor_navigation_result: str = ""
    word_sync_state: str = ""
    frame_count_bucket: str = ""
    image_toolbar_result: str = ""
    image_toolbar_reason: str = ""
    image_toolbar_editor_bucket: str = ""
    image_toolbar_button_bucket: str = ""
    image_toolbar_visible_bucket: str = ""
    declaration_probe: dict[str, str] | None = None
    sohu_navigation: SohuNavigationTrace | None = None
    baijia_editor_shape: dict[str, str] | None = None
    baijia_server_probe: dict[str, str] | None = None


DIAGNOSTIC_ERROR_TYPES = frozenset({
    "AssertionError", "AttributeError", "Error", "KeyError", "OSError",
    "NotImplementedError", "PlatformDownError", "RuntimeError", "TimeoutError",
    "TypeError", "ValueError", "OtherError",
})

# Content-free, bounded labels shared with Go's publish-record validator.
FAILURE_SUBSTAGES = frozenset({
    "public_home", "login_challenge", "account_selection", "editor_load_timeout",
    "title_control_missing", "title_input_unconfirmed",
    "new_note_nonempty", "editor_rebuilt", "image_toolbar_missing",
    "image_upload_timeout", "image_source_temporary", "image_identity_unconfirmed",
    "image_toolbar_ambiguous", "image_toolbar_unavailable",
    "media_write_unconfirmed", "publish_control_missing",
    "zhihu_blank_probe", "zhihu_draft_clear_select",
    "zhihu_draft_clear_delete", "zhihu_draft_clear_verify",
    "jianshu_initial_identity", "jianshu_receipt_unbound",
    "jianshu_route_mismatch", "jianshu_editor_unready", "jianshu_editor_nonempty",
    "baijia_blank_root", "baijia_reload_navigation", "baijia_title_missing",
    "baijia_route_unconfirmed", "baijia_editor_layout_unconfirmed", "baijia_body_readback",
    "baijia_body_format",
    "baijia_body_source_empty", "baijia_body_render_unconfirmed", "baijia_body_image_rewrite_unconfirmed",
    "baijia_body_clipboard_dispatch_unconfirmed", "baijia_body_clipboard_focus_unconfirmed",
    "baijia_body_clipboard_permission_unconfirmed", "baijia_body_clipboard_write_unconfirmed",
    "baijia_body_clipboard_key_unconfirmed",
    "baijia_body_clipboard_event_unconfirmed", "baijia_body_ueditor_dispatch_unconfirmed",
    "baijia_body_model_unavailable", "baijia_body_clipboard_unapproved", "baijia_body_save_unconfirmed", "baijia_body_server_save_contract_unconfirmed", "baijia_body_server_cover_mismatch", "baijia_body_server_cover_unverified", "baijia_body_model_wait_timeout",
    "baijia_model_frame_ambiguous", "baijia_model_body_ambiguous", "baijia_model_probe_unavailable", "baijia_model_ue_missing", "baijia_model_v2_absent_all_stages", "baijia_model_v2_absent_after_title", "baijia_model_v2_absent_after_refresh", "baijia_model_v2_absent_after_cover", "baijia_model_v2_absent_before_body", "baijia_model_lifecycle_unconfirmed", "baijia_model_child_v2_only", "baijia_model_parent_v2_late", "baijia_model_child_probe_unavailable", "baijia_model_api_missing", "baijia_model_legacy_only", "baijia_model_v2_unbound",
    "baijia_subject_observer_missing", "baijia_subject_evidence_missing",
    "baijia_subject_mismatch",
    "baijia_subject_settings_unconfirmed", "baijia_subject_author_changed", "baijia_subject_editor_author_unconfirmed",
    "baijia_subject_editor_author_initial_request_missing", "baijia_subject_editor_author_initial_response_missing",
    "baijia_subject_editor_author_initial_response_unbound", "baijia_subject_editor_author_initial_response_rejected",
    "baijia_subject_editor_author_initial_route_changed", "baijia_subject_editor_author_initial_unconfirmed",
    "baijia_subject_editor_author_settings_name_mismatch", "baijia_subject_editor_author_settings_author_changed",
    "baijia_subject_editor_author_settings_route_changed", "baijia_subject_editor_author_settings_lost",
    "baijia_subject_editor_author_settings_unconfirmed",
    "baijia_subject_editor_author_refresh_request_missing", "baijia_subject_editor_author_refresh_response_missing",
    "baijia_subject_editor_author_refresh_response_unbound", "baijia_subject_editor_author_refresh_response_rejected",
    "baijia_subject_editor_author_refresh_name_mismatch", "baijia_subject_editor_author_refresh_route_changed",
    "baijia_subject_editor_author_refresh_unconfirmed",
    "baijia_subject_prewrite_required", "baijia_subject_editor_refresh_failed", "baijia_subject_binding_unacknowledged",
    "baijia_subject_settings_route_unconfirmed", "baijia_subject_settings_route_changed", "baijia_subject_settings_profile_missing", "baijia_subject_settings_profile_invalid", "baijia_subject_settings_dom_unconfirmed", "baijia_subject_settings_author_mismatch", "baijia_subject_settings_unavailable",
    "baijia_subject_request_missing", "baijia_subject_response_missing",
    "baijia_subject_response_invalid", "baijia_subject_name_mismatch",
    "baijia_subject_response_http_invalid", "baijia_subject_response_unreadable",
    "baijia_subject_response_author_missing", "baijia_subject_response_uid_route_changed",
    "baijia_subject_response_uid_corp_mode", "baijia_subject_response_uid_mode_other",
    "baijia_subject_response_uid_missing", "baijia_subject_response_uid_type",
    "baijia_subject_response_uid_shape", "baijia_subject_response_uid_unconfirmed",
    "baijia_subject_uid_missing_probe_unavailable",
    "baijia_subject_uid_missing_auth_absent",
    "baijia_subject_response_uid_missing_auth_absent",
    "baijia_subject_response_profile_route_changed",
    "baijia_subject_response_profile_editor_ambiguous",
    "baijia_subject_response_profile_page_mismatch",
    "baijia_subject_response_profile_missing",
    "baijia_subject_response_profile_author_changed",
    "baijia_subject_response_profile_author_mismatch",
    "baijia_subject_response_profile_author_mismatch_candidate_missing",
    "baijia_subject_response_profile_author_mismatch_candidate_ambiguous",
    "baijia_subject_response_profile_author_mismatch_candidate_type",
    "baijia_subject_response_profile_author_mismatch_candidate_shape",
    "baijia_subject_response_profile_author_mismatch_candidate_changed",
    "baijia_subject_response_profile_author_mismatch_candidate_single",
    "baijia_subject_response_profile_author_mismatch_candidate_stable",
    "baijia_subject_response_profile_candidate_missing",
    "baijia_subject_response_profile_candidate_ambiguous",
    "baijia_subject_response_profile_candidate_type",
    "baijia_subject_response_profile_candidate_shape",
    "baijia_subject_response_profile_candidate_changed",
    "baijia_subject_response_profile_candidate_single_user_id",
    "baijia_subject_response_profile_candidate_single_uid",
    "baijia_subject_response_profile_candidate_single_id",
    "baijia_subject_response_profile_candidate_single_nested_user_id",
    "baijia_subject_response_profile_candidate_single_nested_uid",
    "baijia_subject_response_profile_candidate_single_nested_id",
    "baijia_subject_response_profile_candidate_stable_user_id",
    "baijia_subject_response_profile_candidate_stable_uid",
    "baijia_subject_response_profile_candidate_stable_id",
    "baijia_subject_response_profile_candidate_stable_nested_user_id",
    "baijia_subject_response_profile_candidate_stable_nested_uid",
    "baijia_subject_response_profile_candidate_stable_nested_id",
    "baijia_subject_uid_missing_probe_invalid",
    "baijia_subject_uid_missing_probe_rejected",
    "baijia_subject_route_unconfirmed", "baijia_subject_account_mode_unconfirmed",
    "baijia_subject_account_mode_corp", "baijia_subject_account_mode_missing",
    "baijia_subject_account_mode_other",
    "baijia_subject_uid_missing", "baijia_subject_uid_type",
    "baijia_subject_uid_shape", "baijia_subject_uid_unconfirmed",
    "baijia_subject_uid_changed",
    "baijia_subject_payload_invalid", "baijia_subject_page_changed",
    "baijia_subject_profile_proxy_present", "baijia_subject_profile_proxy_unconfirmed",
    "baijia_subject_profile_candidate_missing", "baijia_subject_profile_candidate_ambiguous",
    "baijia_subject_profile_candidate_type", "baijia_subject_profile_candidate_shape",
    "baijia_subject_profile_candidate_changed",
    "baijia_subject_profile_candidate_stable_user_id", "baijia_subject_profile_candidate_stable_uid",
    "baijia_subject_profile_candidate_stable_id", "baijia_subject_profile_candidate_stable_nested_user_id",
    "baijia_subject_profile_candidate_stable_nested_uid", "baijia_subject_profile_candidate_stable_nested_id",
    "sohu_body_readback", "sohu_summary_unverified", "sohu_declaration_unverified",
    "sohu_cover_replacement_unverified",
    "sohu_identity_route", "sohu_identity_visible", "sohu_identity_subject",
    "sohu_identity_subject_missing", "sohu_identity_subject_malformed",
    "sohu_identity_subject_invalid_id", "sohu_identity_subject_invalid_name",
    "sohu_identity_subject_name_mismatch", "sohu_identity_subject_eval_error",
    "sohu_identity_recovery_nonblank",
    "sohu_identity_target", "sohu_identity_target_missing", "sohu_identity_target_invalid",
    "sohu_identity_target_conflict", "sohu_identity_hash", "sohu_title_locator",
    "sohu_title_readback",
    "toutiao_write_dispatch",
    "bilibili_editor_target_mismatch", "bilibili_paste_unaccepted", "bilibili_body_readback",
    "toutiao_body_route_changed", "toutiao_body_marker_missing", "toutiao_paste_unaccepted", "toutiao_dom_readback", "toutiao_image_readback",
    "toutiao_image_commit_confirm", "toutiao_image_commit_overlay",
    "toutiao_image_commit_node", "toutiao_image_commit_identity",
    "toutiao_cover_entry", "toutiao_cover_not_requested",
    "toutiao_cover_entry_cleanup", "toutiao_cover_existing_thumbnail",
    "toutiao_cover_overlay_present",
    "toutiao_cover_radio", "toutiao_cover_drawer_open",
    "toutiao_cover_file_input", "toutiao_cover_file_dispatch",
    "toutiao_cover_upload_ack", "toutiao_cover_commit", "toutiao_cover_recheck",
    "toutiao_cover_recheck_group", "toutiao_cover_recheck_group_missing",
    "toutiao_cover_recheck_group_multiple", "toutiao_cover_recheck_group_hidden",
    "toutiao_cover_recheck_group_probe", "toutiao_cover_recheck_label",
    "toutiao_cover_recheck_click", "toutiao_cover_recheck_readback",
    "toutiao_cover_confirm_overlay_invalid", "toutiao_cover_confirm_preview_changed",
    "toutiao_cover_confirm_button_missing", "toutiao_cover_confirm_button_ambiguous",
    "toutiao_cover_confirm_button_disabled", "toutiao_cover_confirm_click_unconfirmed",
    "toutiao_cover_confirm_overlay_not_closed", "toutiao_cover_confirm_overlay_replaced",
    "toutiao_cover_confirm_overlay_ambiguous",
    "toutiao_cover_thumbnail_missing", "toutiao_cover_thumbnail_ambiguous",
    "toutiao_cover_thumbnail_mismatch", "toutiao_cover_thumbnail_unreadable",
    "toutiao_cover_thumbnail_unstable",
    "toutiao_declaration_locator", "toutiao_declaration_click",
    "toutiao_declaration_readback",
    "toutiao_declaration_click_intercepted",
    "toutiao_declaration_click_detached",
    "toutiao_declaration_click_disabled",
    "toutiao_declaration_click_timeout",
    "toutiao_declaration_click_other",
    "toutiao_form_body",
    "toutiao_editor_guard", "toutiao_editor_open",
    "toutiao_editor_route_changed", "toutiao_editor_prewrite_toasts",
    "toutiao_editor_prewrite_body", "toutiao_editor_prewrite_controls",
    "toutiao_prewrite_account_link", "toutiao_prewrite_subject_unverified",
    "toutiao_prewrite_subject_mismatch", "toutiao_prewrite_title_control",
    "toutiao_prewrite_body_control", "toutiao_prewrite_draft_title",
    "toutiao_prewrite_draft_body",
    "toutiao_editor_subject_bind",
    "toutiao_editor_classify", "toutiao_editor_ready_wait",
    "toutiao_notice_recovery", "toutiao_draft_recovery",
    "toutiao_draft_clear",
    "toutiao_draft_clear_missing", "toutiao_draft_clear_ambiguous",
    "toutiao_draft_clear_probe", "toutiao_draft_clear_keys",
    "toutiao_draft_clear_verify", "toutiao_draft_clear_nonempty",
    "zhihu_readback_marker_unavailable", "zhihu_readback_error",
    "zhihu_readback_empty", "zhihu_readback_text_mismatch",
    "zhihu_readback_quote_mismatch", "zhihu_readback_paragraph_mismatch",
    "zhihu_readback_paragraph_merged", "zhihu_readback_paragraph_unmarked",
    "zhihu_readback_paragraph_empty_omitted",
    "zhihu_readback_structure_mismatch",
    "netease_editor_resolve_page", "netease_editor_resolve_frame",
    "netease_editor_absent", "netease_prewrite_check", "netease_editor_clear",
    "netease_second_phase_no_panel", "netease_second_phase_panel_no_button",
    "netease_second_phase_button_ambiguous", "netease_second_phase_validation_blocked",
    "yidian_editor_unresolved", "yidian_editor_missing",
    "yidian_clear_unconfirmed", "yidian_official_model_unavailable",
    "yidian_write_unconfirmed",
})

FINAL_REQUEST_STATUSES = frozenset({
    "dispatched", "response_observed", "completed", "failed",
})
FINAL_RECEIPT_STATUSES = frozenset({
    "business_accepted", "business_rejected", "scoped_success_ui",
    "loaded_content_list", "loaded_destination", "unconfirmed",
})


BAIJIA_EDITOR_SHAPE_FIELDS = {
    "route_query": frozenset({"type_news", "editor_other_query", "other_route", "unobserved"}),
    "edui_count": frozenset({"0", "1", "2_plus", "unobserved"}),
    "iframe_count": frozenset({"0", "1", "2_plus", "unobserved"}),
    "body_count": frozenset({"0", "1", "2_plus", "unobserved"}),
    "body_writable": frozenset({"yes", "no", "unobserved"}),
    "top_other_editables": frozenset({"0", "1", "2_plus", "unobserved"}),
    "parent_ue": frozenset({"present", "absent", "unobserved"}),
    "parent_v2": frozenset({"present", "absent", "unobserved"}),
    "child_ue": frozenset({"present", "absent", "unobserved"}),
    "child_v2": frozenset({"present", "absent", "unobserved"}),
    "bound_instances": frozenset({"0", "1", "2_plus", "unobserved"}),
    "page_errors": frozenset({"0", "1", "2_plus", "unobserved"}),
}


BAIJIA_SERVER_PROBE_FIELDS = {
    "write_payload_match": frozenset({"0", "1", "2_plus", "unobserved"}),
    "write_http_2xx": frozenset({"0", "1", "2_plus", "unobserved"}),
    "reload_read_body_match": frozenset({"yes", "no", "unobserved"}),
    "contract": frozenset({"unconfirmed", "confirmed"}),
}

BAIJIA_POST_SUBMIT_ROUTES = frozenset({
    "editor", "clue", "content_list", "article", "other_baijia",
    "other", "probe_error", "unavailable",
})
BAIJIA_POST_SUBMIT_REQUEST_STATES = frozenset({
    "none", "sent_no_response", "multiple_requests", "response_non2xx",
    "response_2xx", "request_aborted", "request_failed", "unavailable",
})
BAIJIA_POST_SUBMIT_BUSINESS_STATES = frozenset({
    "none", "multiple_requests", "http_failure", "read_failed",
    "unrecognized", "accepted", "rejected", "unavailable",
})
BAIJIA_POST_SUBMIT_ARTICLE_LINKS = frozenset({
    "absent", "matched", "mismatch", "multiple", "probe_error", "unavailable",
})
BAIJIA_POST_SUBMIT_STATUS_MARKERS = frozenset({
    "published", "reviewing", "rejected", "none", "multiple",
    "probe_error", "unavailable",
})
TOUTIAO_POST_SUBMIT_PHASES = frozenset({
    "none", "preview", "confirmation", "unavailable",
})
TOUTIAO_POST_SUBMIT_CONFIRMATION_STATES = frozenset({
    "not_attempted", "not_seen", "unique", "clicked", "ambiguous",
    "changed_after_checkpoint", "click_unknown", "probe_error", "unavailable",
})
TOUTIAO_POST_SUBMIT_RECEIPT_POST_IDS = frozenset({
    "none", "present", "missing", "invalid", "unavailable",
})


def mark_baijia_server_probe(value: dict[str, str]) -> None:
    if set(value) != set(BAIJIA_SERVER_PROBE_FIELDS) or any(
        type(item) is not str or item not in BAIJIA_SERVER_PROBE_FIELDS[key]
        for key, item in value.items()
    ):
        return
    if trace := _pre_submit_trace.get():
        trace.baijia_server_probe = dict(value)


def mark_baijia_editor_shape(value: dict[str, str]) -> None:
    if set(value) != set(BAIJIA_EDITOR_SHAPE_FIELDS) or any(
        type(item) is not str or item not in BAIJIA_EDITOR_SHAPE_FIELDS[key]
        for key, item in value.items()
    ):
        return
    if trace := _pre_submit_trace.get():
        trace.baijia_editor_shape = dict(value)


def mark_failure_substage(value: str) -> None:
    """Record a fixed failure reason without article content or browser URLs."""
    if value not in FAILURE_SUBSTAGES:
        raise ValueError("invalid failure substage")
    if trace := _pre_submit_trace.get():
        trace.failure_substage = value


IMAGE_TOOLBAR_RESULTS = frozenset({
    "probe_missing", "probe_ambiguous", "probe_unavailable", "probe_unknown",
    "editor_invalid", "click_unconfirmed", "file_input_missing",
})
IMAGE_TOOLBAR_REASONS = frozenset({
    "editor_missing", "editor_ambiguous", "no_toolbar_scope", "semantic_only",
    "hidden_toolbar", "multiple_svg", "multiple_labels", "icon_unmatched",
    "probe_inconsistent", "probe_error", "outer_absent", "outer_unique",
    "outer_ambiguous", "outer_disabled", "outer_scope_wide", "unobserved",
})
IMAGE_TOOLBAR_BUCKETS = frozenset({"0", "1", "2_plus", "unobserved"})


def mark_toutiao_image_toolbar_probe(
    result: str, *, reason: str = "unobserved",
    editor_bucket: str = "unobserved",
    button_bucket: str = "unobserved",
    visible_bucket: str = "unobserved",
) -> None:
    """Retain only fixed labels and bounded counts from the image toolbar."""
    if (result not in IMAGE_TOOLBAR_RESULTS or reason not in IMAGE_TOOLBAR_REASONS
            or any(value not in IMAGE_TOOLBAR_BUCKETS for value in (
                editor_bucket, button_bucket, visible_bucket,
            ))):
        raise ValueError("invalid image toolbar probe")
    if trace := _pre_submit_trace.get():
        trace.image_toolbar_result = result
        trace.image_toolbar_reason = reason
        trace.image_toolbar_editor_bucket = editor_bucket
        trace.image_toolbar_button_bucket = button_bucket
        trace.image_toolbar_visible_bucket = visible_bucket

DECLARATION_PROBE_COUNT_STATES = frozenset({"0", "1", "2_plus", "unobserved"})
DECLARATION_PROBE_BOOL_STATES = frozenset({"yes", "no", "unobserved"})
DECLARATION_PROBE_OCCLUSION_STATES = frozenset({
    "clear", "blocked", "offscreen", "unobserved",
})
DECLARATION_PROBE_FIELDS = {
    "visible_matches": DECLARATION_PROBE_COUNT_STATES,
    "owners": DECLARATION_PROBE_COUNT_STATES,
    "attached": DECLARATION_PROBE_BOOL_STATES,
    "visible": DECLARATION_PROBE_BOOL_STATES,
    "enabled": DECLARATION_PROBE_BOOL_STATES,
    "occlusion": DECLARATION_PROBE_OCCLUSION_STATES,
    "checked_before": DECLARATION_PROBE_BOOL_STATES,
    "checked_after": DECLARATION_PROBE_BOOL_STATES,
}


def mark_declaration_probe(value: dict[str, str]) -> None:
    """Keep only the approved Toutiao structural categories."""
    if set(value) != set(DECLARATION_PROBE_FIELDS) or any(
        not isinstance(item, str) or item not in DECLARATION_PROBE_FIELDS[key]
        for key, item in value.items()
    ):
        raise ValueError("invalid declaration probe")
    if trace := _pre_submit_trace.get():
        trace.declaration_probe = dict(value)


WORD_SYNC_STATES = frozenset({"aligned", "low", "unobserved"})
FRAME_COUNT_BUCKETS = frozenset({"0", "1", "2_plus", "unobserved"})


def mark_word_sync_state(value: str) -> None:
    """Store only a fixed read-only word-counter observation."""
    if value not in WORD_SYNC_STATES:
        raise ValueError("invalid word sync state")
    if trace := _pre_submit_trace.get():
        trace.word_sync_state = value


def mark_frame_count_bucket(value: str) -> None:
    """Store a bounded count of child frames, never their identities or URLs."""
    if value not in FRAME_COUNT_BUCKETS:
        raise ValueError("invalid frame count bucket")
    if trace := _pre_submit_trace.get():
        trace.frame_count_bucket = value


def mark_final_request_status(value: str) -> None:
    if value not in FINAL_REQUEST_STATUSES:
        raise ValueError("invalid final request status")
    if trace := _pre_submit_trace.get():
        trace.final_request_status = value


def mark_final_receipt_status(value: str) -> None:
    if value not in FINAL_RECEIPT_STATUSES:
        raise ValueError("invalid final receipt status")
    if trace := _pre_submit_trace.get():
        trace.final_receipt_status = value


_pre_submit_trace: ContextVar[PreSubmitTrace | None] = ContextVar(
    "pre_submit_trace", default=None
)


def start_pre_submit_trace() -> PreSubmitTrace:
    """Create per-request evidence shared with the publisher's child task."""
    trace = PreSubmitTrace()
    _pre_submit_trace.set(trace)
    return trace


def clear_pre_submit_trace() -> None:
    _pre_submit_trace.set(None)


def current_pre_submit_trace() -> PreSubmitTrace | None:
    return _pre_submit_trace.get()


def mark_pre_submit_stage(stage: str) -> None:
    if stage not in {
        "editor_prepare", "editor_navigation", "title_input", "cover_media", "body_editor",
        "body_media", "post_body_fields", "publish_control", "body_write",
        "draft_save", "draft_reload", "body_verified",
    }:
        raise ValueError("invalid pre-submit stage")
    if trace := _pre_submit_trace.get():
        trace.stage = stage


EDITOR_NAVIGATION_RESULTS = frozenset({
    "public_home", "login_page", "account_selection",
    "resource_stalled", "title_missing", "navigation_error", "editor_ready",
})


def mark_editor_navigation_result(value: str) -> None:
    """Keep only a bounded navigation outcome; never persist a URL or page text."""
    if value not in EDITOR_NAVIGATION_RESULTS:
        raise ValueError("invalid editor navigation result")
    if trace := _pre_submit_trace.get():
        trace.editor_navigation_result = value


SOHU_NAVIGATION_ROUTES = frozenset({
    "unobserved", "public_home", "creator_editor", "creator_management",
    "creator_other", "passport", "other", "probe_error",
})
SOHU_NAVIGATION_STATUSES = frozenset({
    "unobserved", "none", "2xx", "3xx", "4xx", "5xx", "other", "probe_error",
})
SOHU_MATRIX_STATES = frozenset({
    "unobserved", "not_seen", "seen_empty", "seen_ambiguous",
    "target_missing", "selected_unconfirmed", "confirmed", "probe_error",
})

SOHU_EDITOR_BUCKETS = frozenset({"unobserved", "0", "1", "2_plus", "probe_error"})
SOHU_ROOT_STATES = frozenset({"unobserved", "no_body", "empty_body", "root_empty", "root_mounted", "body_mounted", "probe_error"})


def mark_sohu_editor_probe(**values: str) -> None:
    allowed = {
        "entry_candidates": SOHU_EDITOR_BUCKETS,
        "after_click_route": SOHU_NAVIGATION_ROUTES,
        "new_editor_tabs": SOHU_EDITOR_BUCKETS,
        "title_candidates": SOHU_EDITOR_BUCKETS,
        "body_editors": SOHU_EDITOR_BUCKETS,
        "direct_root_state": SOHU_ROOT_STATES,
        "direct_frame_count": SOHU_EDITOR_BUCKETS,
        "direct_title_candidates": SOHU_EDITOR_BUCKETS,
        "direct_entry_candidates": SOHU_EDITOR_BUCKETS,
        "management_root_state": SOHU_ROOT_STATES,
        "management_frame_count": SOHU_EDITOR_BUCKETS,
        "management_title_candidates": SOHU_EDITOR_BUCKETS,
        "management_entry_candidates": SOHU_EDITOR_BUCKETS,
    }
    if any(key not in allowed or value not in allowed[key] for key, value in values.items()):
        raise ValueError("invalid Sohu editor diagnostic")
    if trace := _pre_submit_trace.get():
        state = trace.sohu_navigation or SohuNavigationTrace()
        for key, value in values.items():
            setattr(state, key, value)
        trace.sohu_navigation = state


def mark_sohu_navigation_leg(target: str, route: str, status: str) -> None:
    """Record only fixed route/status classes for a completed navigation leg."""
    if (target not in ("editor", "management") or route not in SOHU_NAVIGATION_ROUTES
            or status not in SOHU_NAVIGATION_STATUSES):
        raise ValueError("invalid Sohu navigation diagnostic")
    if trace := _pre_submit_trace.get():
        state = trace.sohu_navigation or SohuNavigationTrace()
        if target == "editor":
            state.direct_route, state.direct_status = route, status
        else:
            state.management_route, state.management_status = route, status
        trace.sohu_navigation = state


def mark_sohu_matrix_state(value: str) -> None:
    if value not in SOHU_MATRIX_STATES:
        raise ValueError("invalid Sohu matrix diagnostic")
    if trace := _pre_submit_trace.get():
        state = trace.sohu_navigation or SohuNavigationTrace()
        if value == "not_seen" and state.matrix_state not in {"unobserved", "not_seen"}:
            return
        state.matrix_state = value
        trace.sohu_navigation = state


def mark_pre_submit_navigation() -> None:
    if trace := _pre_submit_trace.get():
        trace.navigated_after_save = True


def mark_editor_reacquired(reacquired: bool) -> None:
    if trace := _pre_submit_trace.get():
        trace.editor_reacquired = bool(reacquired)


class _StructureParser(HTMLParser):
    _IGNORED = frozenset(("script", "style", "template"))
    _VOID = frozenset((
        "area", "base", "br", "col", "embed", "hr", "img", "input",
        "link", "meta", "source", "wbr",
    ))

    def __init__(
        self, *, draft_js_unstyled: bool = False,
        normalize_quote_paragraphs: bool = False,
        normalize_single_container_paragraphs: bool = False,
    ) -> None:
        super().__init__(convert_charrefs=True)
        self._draft_js_unstyled = draft_js_unstyled
        self._normalize_quote_paragraphs = normalize_quote_paragraphs
        self._normalize_single_container_paragraphs = normalize_single_container_paragraphs
        self._tag_stack: list[str] = []
        self._container_paragraphs: list[dict[str, int | bool]] = []
        self._container_paragraphs_invalid = False
        self._draft_div_stack: list[bool] = []
        self._p_paragraph_stack: list[bool] = []
        self.text_parts: list[str] = []
        self.heading = 0
        self.paragraph = 0
        self.bold = 0
        self.list_item = 0
        self.blockquote = 0
        self.table = 0
        self.image = 0
        self.link = 0
        self.code = 0
        self.italic = 0
        self.heading_levels: list[str] = []
        self.heading_parts: list[tuple[str, list[str]]] = []
        self.paragraph_parts: list[list[str]] = []
        self.bold_parts: list[list[str]] = []
        self.image_identities: list[tuple[str, str]] = []
        self.image_anchors: list[tuple[int, str]] = []
        self.link_targets: list[str] = []
        self.list_tokens: list[str | tuple[str, str, int, list[str]]] = []
        self.table_tokens: list[str | tuple[str, str, list[str]]] = []
        self.blockquote_parts: list[list[str]] = []
        self.italic_parts: list[list[str]] = []
        self.code_parts: list[list[str]] = []
        self.link_parts: list[tuple[str, list[str]]] = []
        self._paragraph_stack: list[list[str]] = []
        self._heading_stack: list[list[str]] = []
        self._bold_stack: list[list[str]] = []
        self._bold_tags: list[str] = []
        self._list_stack: list[str] = []
        self._list_item_stack: list[list[str]] = []
        self._table_depth = 0
        self._table_cell_stack: list[list[str]] = []
        self._blockquote_stack: list[list[str]] = []
        self._italic_stack: list[list[str]] = []
        self._italic_tags: list[str] = []
        self._code_stack: list[list[str]] = []
        self._link_stack: list[list[str]] = []
        self._ignored_depth = 0

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        tag = tag.lower()
        if tag in self._IGNORED:
            self._ignored_depth += 1
            return
        if self._ignored_depth:
            return
        parent = self._tag_stack[-1] if self._tag_stack else ""
        if self._normalize_single_container_paragraphs:
            if tag not in self._VOID:
                self._tag_stack.append(tag)
            if tag in {"li", "th", "td"}:
                self._container_paragraphs.append(
                    {"depth": len(self._tag_stack), "count": 0, "direct_text": False}
                )
        if tag == "div" and self._draft_js_unstyled:
            # Draft.js renders an unstyled block as div[data-block=true],
            # while the authoritative Markdown renderer uses <p>. Count only
            # the outer block; nested data-offset-key wrappers are not blocks.
            # A Zhihu quote block is not an additional ordinary paragraph.
            is_block = (dict(attrs).get("data-block") == "true" and not (
                self._normalize_quote_paragraphs and self._blockquote_stack
            ))
            self._draft_div_stack.append(is_block)
            if is_block:
                self.paragraph += 1
                paragraph: list[str] = []
                self.paragraph_parts.append(paragraph)
                self._paragraph_stack.append(paragraph)
        if re.fullmatch(r"h[1-6]", tag):
            self.heading += 1
            self.heading_levels.append(tag[1:])
            heading: list[str] = []
            self.heading_parts.append((tag[1:], heading))
            self._heading_stack.append(heading)
        elif tag == "p":
            # The Markdown quote wrapper has a paragraph that Draft.js omits.
            # Quote text remains in the separate quote fingerprint.
            container_wrapper = bool(
                self._normalize_single_container_paragraphs
                and parent in {"li", "th", "td"}
                and self._container_paragraphs
                and self._container_paragraphs[-1]["depth"] == len(self._tag_stack) - 1
            )
            if container_wrapper:
                self._container_paragraphs[-1]["count"] += 1
            is_paragraph = not (
                (self._normalize_quote_paragraphs and self._blockquote_stack)
                or container_wrapper
            )
            self._p_paragraph_stack.append(is_paragraph)
            if is_paragraph:
                self.paragraph += 1
                paragraph: list[str] = []
                self.paragraph_parts.append(paragraph)
                self._paragraph_stack.append(paragraph)
        elif tag in ("b", "strong") or _has_bold_style(attrs):
            self.bold += 1
            bold: list[str] = []
            self.bold_parts.append(bold)
            self._bold_stack.append(bold)
            self._bold_tags.append(tag)
        if tag in ("ol", "ul"):
            self._list_stack.append(tag)
            self.list_tokens.append(f"+{tag}:{len(self._list_stack)}")
        elif tag == "li":
            self.list_item += 1
            parts: list[str] = []
            self._list_item_stack.append(parts)
            list_kind = self._list_stack[-1] if self._list_stack else "none"
            self.list_tokens.append(("li", list_kind, len(self._list_stack), parts))
        elif tag == "blockquote":
            self.blockquote += 1
            parts = []
            self.blockquote_parts.append(parts)
            self._blockquote_stack.append(parts)
        elif tag == "table":
            self.table += 1
            self._table_depth += 1
            self.table_tokens.append(f"+table:{self._table_depth}")
        elif tag == "tr" and self._table_depth:
            self.table_tokens.append(f"+{tag}:{self._table_depth}")
        elif tag in ("th", "td") and self._table_depth:
            parts = []
            self._table_cell_stack.append(parts)
            self.table_tokens.append((tag, str(self._table_depth), parts))
        if tag == "img":
            self.image += 1
            self.image_identities.append(_image_identity_parts(attrs))
            prefix = normalize_visible_text("".join(self.text_parts))
            self.image_anchors.append(
                (len(prefix), _semantic_text_fingerprint(prefix))
            )
        elif tag == "a":
            self.link += 1
            target = _link_target(attrs)
            self.link_targets.append(target)
            parts = []
            self.link_parts.append((target, parts))
            self._link_stack.append(parts)
        elif tag == "code":
            self.code += 1
            parts = []
            self.code_parts.append(parts)
            self._code_stack.append(parts)
        elif tag in ("em", "i") or _has_italic_style(attrs):
            self.italic += 1
            parts = []
            self.italic_parts.append(parts)
            self._italic_stack.append(parts)
            self._italic_tags.append(tag)

    def handle_startendtag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        self.handle_starttag(tag, attrs)
        self.handle_endtag(tag)

    def handle_endtag(self, tag: str) -> None:
        tag = tag.lower()
        if tag in self._IGNORED and self._ignored_depth:
            self._ignored_depth -= 1
            return
        if self._ignored_depth:
            return
        if self._normalize_single_container_paragraphs and tag not in self._VOID:
            while self._tag_stack:
                closing = self._tag_stack.pop()
                if closing in {"li", "th", "td"} and self._container_paragraphs:
                    container = self._container_paragraphs.pop()
                    if (container["count"] > 1 or
                            (container["count"] == 1 and container["direct_text"])):
                        self._container_paragraphs_invalid = True
                if closing == tag:
                    break
        if tag == "div" and self._draft_js_unstyled and self._draft_div_stack:
            if self._draft_div_stack.pop() and self._paragraph_stack:
                self._paragraph_stack.pop()
        if tag == "p" and self._p_paragraph_stack:
            if self._p_paragraph_stack.pop() and self._paragraph_stack:
                self._paragraph_stack.pop()
        elif re.fullmatch(r"h[1-6]", tag) and self._heading_stack:
            self._heading_stack.pop()
        elif self._bold_tags and tag == self._bold_tags[-1]:
            self._bold_tags.pop()
            self._bold_stack.pop()
        if tag == "li" and self._list_item_stack:
            self._list_item_stack.pop()
        elif tag in ("ol", "ul") and self._list_stack:
            depth = len(self._list_stack)
            self.list_tokens.append(f"-{tag}:{depth}")
            self._list_stack.pop()
        elif tag == "blockquote" and self._blockquote_stack:
            self._blockquote_stack.pop()
        elif tag in ("th", "td") and self._table_cell_stack:
            self._table_cell_stack.pop()
        elif tag == "tr" and self._table_depth:
            self.table_tokens.append(f"-{tag}:{self._table_depth}")
        elif tag == "table" and self._table_depth:
            self.table_tokens.append(f"-table:{self._table_depth}")
            self._table_depth -= 1
        if tag == "a" and self._link_stack:
            self._link_stack.pop()
        elif tag == "code" and self._code_stack:
            self._code_stack.pop()
        elif self._italic_tags and tag == self._italic_tags[-1]:
            self._italic_tags.pop()
            self._italic_stack.pop()

    def handle_data(self, data: str) -> None:
        if not self._ignored_depth:
            if (self._normalize_single_container_paragraphs
                    and self._tag_stack
                    and self._tag_stack[-1] in {"li", "th", "td"}
                    and self._container_paragraphs
                    and normalize_visible_text(data)):
                self._container_paragraphs[-1]["direct_text"] = True
            self.text_parts.append(data)
            for part in self._heading_stack:
                part.append(data)
            for part in self._paragraph_stack:
                part.append(data)
            for part in self._bold_stack:
                part.append(data)
            for part in self._list_item_stack:
                part.append(data)
            for part in self._table_cell_stack:
                part.append(data)
            for part in self._blockquote_stack:
                part.append(data)
            for part in self._italic_stack:
                part.append(data)
            for part in self._code_stack:
                part.append(data)
            for part in self._link_stack:
                part.append(data)


def _attribute(attrs: list[tuple[str, str | None]], name: str) -> str:
    return next(
        (value or "" for key, value in attrs if key.lower() == name), ""
    ).strip()


def _stable_sequence_fingerprint(parts: list[str]) -> str:
    if not parts:
        return ""
    framed = "".join(f"{len(part)}:{part};" for part in parts)
    return _text_fingerprint(framed)


def _semantic_sequence_fingerprint(parts: list[str]) -> str:
    """Hash an ordered semantic sequence without exposing scoped body text."""
    if not parts:
        return ""
    digest = hashlib.sha256()
    for part in parts:
        encoded = part.encode("utf-8")
        digest.update(len(encoded).to_bytes(8, "big"))
        digest.update(encoded)
    return digest.hexdigest()


def _semantic_text_fingerprint(value: str) -> str:
    return hashlib.sha256(value.encode("utf-8")).hexdigest() if value else ""


def _list_semantic_tokens(
    tokens: list[str | tuple[str, str, int, list[str]]],
) -> list[str]:
    values: list[str] = []
    for token in tokens:
        if isinstance(token, str):
            values.append(token)
            continue
        marker, list_kind, depth, parts = token
        scoped_text = normalize_visible_text("".join(parts))
        values.append(
            f"{marker}:{list_kind}:{depth}:{len(scoped_text)}:"
            f"{_semantic_text_fingerprint(scoped_text)}"
        )
    return values


def _table_semantic_tokens(
    tokens: list[str | tuple[str, str, list[str]]],
) -> list[str]:
    values: list[str] = []
    for token in tokens:
        if isinstance(token, str):
            values.append(token)
            continue
        cell_kind, depth, parts = token
        scoped_text = normalize_visible_text("".join(parts))
        values.append(
            f"{cell_kind}:{depth}:{len(scoped_text)}:"
            f"{_semantic_text_fingerprint(scoped_text)}"
        )
    return values


def _table_diff_tokens(
    tokens: list[str | tuple[str, str, list[str]]],
) -> tuple[list[str], list[str], list[str]]:
    """Separate table geometry, cell text, and header rendering in memory."""
    shape: list[str] = []
    cell_text: list[str] = []
    cell_kind: list[str] = []
    for token in tokens:
        if isinstance(token, str):
            shape.append(token)
            cell_text.append(token)
            cell_kind.append(token)
            continue
        kind, depth, parts = token
        value = normalize_visible_text("".join(parts))
        shape.append(f"cell:{depth}")
        cell_text.append(f"cell:{depth}:{len(value)}:{_semantic_text_fingerprint(value)}")
        cell_kind.append(f"{kind}:{depth}")
    return shape, cell_text, cell_kind


def _scoped_text_tokens(parts: list[list[str]]) -> list[str]:
    values: list[str] = []
    for item in parts:
        scoped_text = normalize_visible_text("".join(item))
        values.append(f"{len(scoped_text)}:{_semantic_text_fingerprint(scoped_text)}")
    return values


def _heading_semantic_tokens(parts: list[tuple[str, list[str]]]) -> list[str]:
    values: list[str] = []
    for level, item in parts:
        scoped_text = normalize_visible_text("".join(item))
        values.append(
            f"{level}:{len(scoped_text)}:{_semantic_text_fingerprint(scoped_text)}"
        )
    return values


def _image_anchor_tokens(parts: list[tuple[int, str]]) -> list[str]:
    return [
        f"{prefix_length}:{prefix_fingerprint}"
        for prefix_length, prefix_fingerprint in parts
    ]


def _link_semantic_tokens(parts: list[tuple[str, list[str]]]) -> list[str]:
    values: list[str] = []
    for target, item in parts:
        scoped_text = normalize_visible_text("".join(item))
        values.append(
            f"{_semantic_text_fingerprint(target)}:{len(scoped_text)}:"
            f"{_semantic_text_fingerprint(scoped_text)}"
        )
    return values


def _link_target(attrs: list[tuple[str, str | None]]) -> str:
    href = _attribute(attrs, "href")
    if not href:
        return ""
    try:
        parsed = urlsplit(href)
        return urlunsplit(
            (parsed.scheme.lower(), parsed.netloc.lower(), parsed.path, parsed.query, "")
        )
    except ValueError:
        return href


def _image_identity_parts(attrs: list[tuple[str, str | None]]) -> tuple[str, str]:
    """Return source-independent and source-specific image identity parts."""
    alt = normalize_visible_text(_attribute(attrs, "alt"))
    src = _attribute(attrs, "src")
    normalized_src = ""
    if src:
        try:
            parsed = urlsplit(src)
            normalized_src = urlunsplit(
                (parsed.scheme.lower(), parsed.netloc.lower(), parsed.path, "", "")
            )
        except ValueError:
            normalized_src = src
    return alt, normalized_src


def _image_sequence_identities(parts: list[tuple[str, str]]) -> list[str]:
    """Build source-bound image identities in document order.

    Alt text describes an image but does not identify its bytes: a stale draft
    can carry the same unique alt while pointing at a different resource.  CDN
    rewrites therefore require an explicit, measured platform source map (as
    used by the Toutiao/Zhihu/Bilibili publishers); the shared gate never
    treats unique alt text alone as proof of image identity.
    """
    identities: list[str] = []
    for alt, src in parts:
        if alt and src:
            identities.append(f"alt:{alt}|src:{src}")
        elif src:
            identities.append("src:" + src)
        else:
            identities.append("")
    return identities


def _has_bold_style(attrs: list[tuple[str, str | None]]) -> bool:
    style = next((value or "" for key, value in attrs if key.lower() == "style"), "")
    match = re.search(r"font-weight\s*:\s*([^;]+)", style, flags=re.I)
    if not match:
        return False
    weight = match.group(1).strip().lower()
    if weight in ("bold", "bolder"):
        return True
    number = re.match(r"\d+", weight)
    return bool(number and int(number.group(0)) >= 600)


def _has_italic_style(attrs: list[tuple[str, str | None]]) -> bool:
    style = next((value or "" for key, value in attrs if key.lower() == "style"), "")
    return bool(re.search(r"font-style\s*:\s*(italic|oblique)\b", style, flags=re.I))


_TEXT_HASH_BASE = 1_000_003
_TEXT_HASH_MOD = 1 << 64
_ZERO_WIDTH = frozenset("\u200b\u200c\u200d\ufeff")


def normalize_visible_text(value: str) -> str:
    """Normalize editor-visible text without retaining/logging the article body."""
    normalized = unicodedata.normalize("NFKC", value or "")
    return "".join(
        char for char in normalized if not char.isspace() and char not in _ZERO_WIDTH
    )


def normalized_html_visible_text(value: str) -> str:
    """Return editor-visible HTML text for in-memory prefix checks only.

    Callers must never log or persist this value; diagnostics use bounded
    structure counts and fixed result labels instead.
    """
    parser = _StructureParser()
    parser.feed(value or "")
    parser.close()
    return normalize_visible_text("".join(parser.text_parts))


@dataclass(frozen=True, slots=True)
class BodyTextReadback:
    complete: bool
    exact_prefix: bool
    actual_structure: StructureSummary


async def wait_full_editor_text(
    read_html: Callable[[], str | None | Awaitable[str | None]],
    expected_html: str,
    *,
    timeout_s: float,
) -> BodyTextReadback:
    """Wait for the editor model to contain all ordered visible text.

    Two consecutive exact reads avoid accepting a transient intermediate DOM.
    A partial prefix only permits a platform-specific *replacement* operation;
    this helper never blindly appends or repeats a paste.
    """
    expected_text = normalized_html_visible_text(expected_html)
    if not expected_text:
        return BodyTextReadback(False, False, StructureSummary())
    deadline = active_time() + max(0.0, timeout_s)
    last_text: str | None = None
    last_summary = StructureSummary()
    exact_reads = 0
    while True:
        await wait_if_paused()
        try:
            html = await _await_maybe(read_html())
        except Exception:  # noqa: BLE001 - an unreadable model cannot prove a write
            html = None
        if isinstance(html, str):
            last_text = normalized_html_visible_text(html)
            last_summary = summarize_html_structure(html)
            if last_text == expected_text:
                exact_reads += 1
                if exact_reads >= 2:
                    return BodyTextReadback(True, True, last_summary)
            else:
                exact_reads = 0
        else:
            last_text = None
            exact_reads = 0
        if active_time() >= deadline:
            break
        await asyncio.sleep(min(0.25, max(0.0, deadline - active_time())))
    return BodyTextReadback(
        False,
        last_text is not None and expected_text.startswith(last_text),
        last_summary,
    )


def _text_fingerprint(normalized: str) -> str:
    value = 0
    for char in normalized:
        value = (value * _TEXT_HASH_BASE + ord(char)) % _TEXT_HASH_MOD
    return f"{value:016x}" if normalized else ""


def summarize_plain_text_structure(value: str) -> StructureSummary:
    normalized = normalize_visible_text(value)
    # Plain platforms use line boundaries as their only formatting primitive;
    # collapsing two lines into one must not pass merely because the visible
    # characters are unchanged.
    paragraphs = [
        normalize_visible_text(part) for part in re.split(r"\r?\n", value or "")
    ]
    paragraphs = [part for part in paragraphs if part]
    return StructureSummary(
        text_length=len(normalized),
        text_fingerprint=_text_fingerprint(normalized),
        paragraph=len(paragraphs),
        paragraph_fingerprint=_stable_sequence_fingerprint(paragraphs),
    )


def combine_text_fingerprints(parts: list[StructureSummary]) -> str:
    value = 0
    for part in parts:
        if part.text_length and not part.text_fingerprint:
            return ""
        value = (
            value * pow(_TEXT_HASH_BASE, part.text_length, _TEXT_HASH_MOD)
            + (int(part.text_fingerprint, 16) if part.text_fingerprint else 0)
        ) % _TEXT_HASH_MOD
    return f"{value:016x}" if any(part.text_length for part in parts) else ""


def suffix_text_fingerprint(
    current: StructureSummary, before: StructureSummary, suffix_length: int
) -> str:
    if suffix_length <= 0 or not current.text_fingerprint:
        return ""
    if before.text_length == 0:
        return current.text_fingerprint
    if not before.text_fingerprint:
        return ""
    value = (
        int(current.text_fingerprint, 16)
        - int(before.text_fingerprint, 16)
        * pow(_TEXT_HASH_BASE, suffix_length, _TEXT_HASH_MOD)
    ) % _TEXT_HASH_MOD
    return f"{value:016x}"


def structure_suffix_delta(
    current: StructureSummary, before: StructureSummary
) -> StructureSummary:
    """Return the structure appended after ``before`` in an editor-wide readback."""
    suffix_length = max(0, current.text_length - before.text_length)
    return StructureSummary(
        text_length=suffix_length,
        text_fingerprint=suffix_text_fingerprint(current, before, suffix_length),
        heading=max(0, current.heading - before.heading),
        paragraph=max(0, current.paragraph - before.paragraph),
        bold=max(0, current.bold - before.bold),
        list_item=max(0, current.list_item - before.list_item),
        blockquote=max(0, current.blockquote - before.blockquote),
        table=max(0, current.table - before.table),
        image=max(0, current.image - before.image),
        link=max(0, current.link - before.link),
        code=max(0, current.code - before.code),
        italic=max(0, current.italic - before.italic),
        heading_level_fingerprint=(
            current.heading_level_fingerprint if _structure_is_empty(before) else ""
        ),
        heading_fingerprint=(
            current.heading_fingerprint if _structure_is_empty(before) else ""
        ),
        paragraph_fingerprint=(
            current.paragraph_fingerprint if _structure_is_empty(before) else ""
        ),
        bold_fingerprint=(current.bold_fingerprint if _structure_is_empty(before) else ""),
        image_order_fingerprint=(
            current.image_order_fingerprint if _structure_is_empty(before) else ""
        ),
        image_anchor_fingerprint=(
            current.image_anchor_fingerprint if _structure_is_empty(before) else ""
        ),
        link_target_fingerprint=(
            current.link_target_fingerprint if _structure_is_empty(before) else ""
        ),
        list_fingerprint=(current.list_fingerprint if _structure_is_empty(before) else ""),
        table_fingerprint=(
            current.table_fingerprint if _structure_is_empty(before) else ""
        ),
        blockquote_fingerprint=(
            current.blockquote_fingerprint if _structure_is_empty(before) else ""
        ),
        italic_fingerprint=(
            current.italic_fingerprint if _structure_is_empty(before) else ""
        ),
        code_fingerprint=(current.code_fingerprint if _structure_is_empty(before) else ""),
        link_fingerprint=(current.link_fingerprint if _structure_is_empty(before) else ""),
    )


def summarize_html_structure(
    html: str, *, draft_js_unstyled: bool = False,
    normalize_quote_paragraphs: bool = False,
    normalize_single_container_paragraphs: bool = False,
) -> StructureSummary:
    """从 HTML 提取与平台无关的格式摘要；畸形 HTML 也按浏览器式宽容解析。"""
    parser = _StructureParser(
        draft_js_unstyled=draft_js_unstyled,
        normalize_quote_paragraphs=normalize_quote_paragraphs,
        normalize_single_container_paragraphs=normalize_single_container_paragraphs,
    )
    try:
        parser.feed(html or "")
        parser.close()
    except Exception as exc:  # noqa: BLE001 摘要失败必须收口为不通过，不能放行发布
        _log.debug("html structure summary failed", extra={"fields": {"err": str(exc)}})
        return StructureSummary()
    if parser._container_paragraphs_invalid or parser._container_paragraphs:
        return StructureSummary()
    visible = normalize_visible_text("".join(parser.text_parts))
    paragraph_text = [
        normalize_visible_text("".join(part)) for part in parser.paragraph_parts
    ]
    bold_text = [normalize_visible_text("".join(part)) for part in parser.bold_parts]
    table_shape, table_cell_text, table_cell_kind = _table_diff_tokens(parser.table_tokens)
    return StructureSummary(
        text_length=len(visible),
        text_fingerprint=_text_fingerprint(visible),
        heading=parser.heading,
        paragraph=parser.paragraph,
        bold=parser.bold,
        list_item=parser.list_item,
        blockquote=parser.blockquote,
        table=parser.table,
        image=parser.image,
        link=parser.link,
        code=parser.code,
        italic=parser.italic,
        heading_level_fingerprint=_stable_sequence_fingerprint(parser.heading_levels),
        heading_fingerprint=_semantic_sequence_fingerprint(
            _heading_semantic_tokens(parser.heading_parts)
        ),
        heading_text_fingerprint=_semantic_sequence_fingerprint(
            _scoped_text_tokens([parts for _, parts in parser.heading_parts])
        ),
        paragraph_fingerprint=_stable_sequence_fingerprint(paragraph_text),
        bold_fingerprint=_stable_sequence_fingerprint(bold_text),
        image_order_fingerprint=(
            _stable_sequence_fingerprint(image_identities)
            if (image_identities := _image_sequence_identities(parser.image_identities))
            and all(image_identities)
            else ""
        ),
        image_anchor_fingerprint=_semantic_sequence_fingerprint(
            _image_anchor_tokens(parser.image_anchors)
        ),
        link_target_fingerprint=(
            _stable_sequence_fingerprint(parser.link_targets)
            if parser.link_targets and all(parser.link_targets)
            else ""
        ),
        list_fingerprint=_semantic_sequence_fingerprint(
            _list_semantic_tokens(parser.list_tokens)
        ),
        table_fingerprint=_semantic_sequence_fingerprint(
            _table_semantic_tokens(parser.table_tokens)
        ),
        table_shape_fingerprint=_semantic_sequence_fingerprint(
            table_shape
        ),
        table_cell_text_fingerprint=_semantic_sequence_fingerprint(
            table_cell_text
        ),
        table_cell_kind_fingerprint=_semantic_sequence_fingerprint(
            table_cell_kind
        ),
        blockquote_fingerprint=_semantic_sequence_fingerprint(
            _scoped_text_tokens(parser.blockquote_parts)
        ),
        italic_fingerprint=_semantic_sequence_fingerprint(
            _scoped_text_tokens(parser.italic_parts)
        ),
        code_fingerprint=_semantic_sequence_fingerprint(
            _scoped_text_tokens(parser.code_parts)
        ),
        link_fingerprint=_semantic_sequence_fingerprint(
            _link_semantic_tokens(parser.link_parts)
        ),
    )


def summarize_markdown_structure(markdown: str) -> StructureSummary:
    """用线上共享渲染器把 Markdown 转为 HTML 后提取预期结构。"""
    from .mdrender import render_markdown_to_html

    return summarize_html_structure(render_markdown_to_html(markdown or ""))


def format_structure_preserved(
    expected: StructureSummary,
    actual: StructureSummary,
    capability: FormatCapability,
) -> bool:
    """按平台能力判断回读结构是否足以继续最终提交。"""
    if not expected.text_length:
        return False
    # 编辑器会规范空白或插入零宽字符，但正文覆盖率不得低于 99.5%。
    minimum_text_length = max(1, (expected.text_length * 995 + 999) // 1000)
    if actual.text_length < minimum_text_length:
        return False
    if expected.text_fingerprint and actual.text_fingerprint != expected.text_fingerprint:
        return False
    if capability == "plain":
        return (
            actual.paragraph == expected.paragraph
            and actual.paragraph_fingerprint == expected.paragraph_fingerprint
            # Plain/image-text platforms still have a structural media
            # contract.  Missing, duplicated, or stale draft images are all
            # unsafe; accepting ``>= expected`` can publish unrelated media.
            and actual.image == expected.image
        )
    if capability == "rich_degraded":
        # Each strategy renders its already-degraded platform payload first;
        # the expected summary therefore describes the explicit mapping, not
        # the original unsupported Markdown. That mapped structure must remain
        # exact after save/reload just like strict rich content.
        return _rich_structure_exact(expected, actual)
    return _rich_structure_exact(expected, actual)


def _rich_structure_exact(expected: StructureSummary, actual: StructureSummary) -> bool:
    return (
        actual.heading == expected.heading
        and actual.heading_level_fingerprint == expected.heading_level_fingerprint
        and actual.heading_fingerprint == expected.heading_fingerprint
        and actual.paragraph == expected.paragraph
        and actual.paragraph_fingerprint == expected.paragraph_fingerprint
        and actual.bold == expected.bold
        and actual.bold_fingerprint == expected.bold_fingerprint
        and actual.list_item == expected.list_item
        and actual.blockquote == expected.blockquote
        and actual.table == expected.table
        and actual.image == expected.image
        and actual.image_anchor_fingerprint == expected.image_anchor_fingerprint
        and actual.link == expected.link
        and actual.code == expected.code
        and actual.italic == expected.italic
        and actual.list_fingerprint == expected.list_fingerprint
        and actual.table_fingerprint == expected.table_fingerprint
        and actual.blockquote_fingerprint == expected.blockquote_fingerprint
        and actual.italic_fingerprint == expected.italic_fingerprint
        and actual.code_fingerprint == expected.code_fingerprint
        and actual.link_fingerprint == expected.link_fingerprint
        and _identity_sequence_preserved(expected, actual)
    )


def _identity_sequence_preserved(
    expected: StructureSummary, actual: StructureSummary
) -> bool:
    if expected.image:
        if not expected.image_order_fingerprint or not actual.image_order_fingerprint:
            return False
        if actual.image_order_fingerprint != expected.image_order_fingerprint:
            return False
    if expected.link:
        if not expected.link_target_fingerprint or not actual.link_target_fingerprint:
            return False
        if actual.link_target_fingerprint != expected.link_target_fingerprint:
            return False
    return True


def text_coverage(expected: StructureSummary, actual: StructureSummary) -> float:
    """Return conservative visible-text coverage without retaining article text.

    Matching full-text fingerprints prove complete ordered coverage. For a
    shorter readback the length ratio is useful truncation evidence. A
    same-size or longer mismatched fingerprint can mean reorder or duplication,
    so it must never be reported as complete coverage.
    """
    if expected.text_length <= 0:
        return 0.0
    if (
        expected.text_fingerprint
        and actual.text_fingerprint == expected.text_fingerprint
        and actual.text_length == expected.text_length
    ):
        return 1.0
    if actual.text_length < expected.text_length:
        return max(0.0, actual.text_length / expected.text_length)
    return 0.0 if expected.text_fingerprint else 1.0


def _structure_is_empty(summary: StructureSummary) -> bool:
    return not any(
        (
            summary.text_length,
            summary.heading,
            summary.paragraph,
            summary.bold,
            summary.list_item,
            summary.blockquote,
            summary.table,
            summary.image,
            summary.link,
            summary.code,
            summary.italic,
        )
    )


@dataclass(frozen=True, slots=True)
class BodyWriteStrategy:
    """One side-effect-bounded editor write path.

    Every callback is intentionally limited to rendering or manipulating the
    body editor.  Final-submit and checkpoint callbacks are not part of this
    interface.
    """

    strategy: str
    render: Callable[[str], str | Awaitable[str]]
    clear: Callable[[], None | Awaitable[None]]
    write: Callable[[str], bool | None | Awaitable[bool | None]]
    summarize_expected: Callable[[str], StructureSummary] = summarize_html_structure
    summarize_actual: Callable[[str], StructureSummary] = summarize_html_structure


async def _await_maybe(value: Any) -> Any:
    return await value if inspect.isawaitable(value) else value


async def execute_body_write_repair(
    *,
    authoritative_source: str,
    capability: FormatCapability,
    strategies: Sequence[BodyWriteStrategy],
) -> BodyWriteResult:
    """Write the body without saving a draft or reading it back.

    A write that returns false or raises may already have reached the editor,
    so do not try a second strategy after that point. Final submission remains
    the publisher's separate, checkpointed, single-click operation.
    """
    paths = tuple(strategies)
    if len(paths) > MAX_BODY_WRITE_STRATEGIES:
        raise ValueError(
            f"body repair accepts at most {MAX_BODY_WRITE_STRATEGIES} strategies"
        )

    attempts: list[BodyWriteAttempt] = []
    trace = current_pre_submit_trace()
    if trace:
        trace.stage = "body_write"
    last_strategy = ""
    last_expected = StructureSummary()

    for path in paths:
        last_strategy = path.strategy
        attempt = BodyWriteAttempt(strategy=path.strategy)
        write_attempted = False
        try:
            # Render each candidate from the authoritative source, never from
            # an earlier strategy's partial editor state.
            payload = str(await _await_maybe(path.render(authoritative_source)) or "")
            expected = path.summarize_expected(payload)
            last_expected = expected
            attempt.expected_structure = expected
            if expected.text_length <= 0:
                attempt.error_type = "ValueError"
                break

            attempt.terminal_stage = "clear"
            await _await_maybe(path.clear())
            attempt.terminal_stage = "write"
            write_attempted = True
            dispatched = await _await_maybe(path.write(payload))
            if dispatched is False:
                attempt.error_type = "OtherError"
                break
            attempt.terminal_stage = "complete"
            return BodyWriteResult(
                strategy=path.strategy,
                capability=capability,
                expected_structure=expected,
                actual_structure=StructureSummary(),
                text_coverage=0.0,
                format_preserved=False,
                dispatched=True,
                draft_reloaded=False,
                reason="write_dispatched",
                attempts=(*attempts, attempt),
            )
        except Exception as exc:  # noqa: BLE001 - a failed safe path advances to the next one
            # Do not include exception text: browser errors can contain editor
            # payloads or token-bearing URLs.
            _log.debug(
                "body write strategy failed",
                extra={
                    "fields": {
                        "strategy": path.strategy,
                        "error_type": type(exc).__name__,
                    }
                },
            )
            exception_type = type(exc).__name__
            attempt.error_type = (
                exception_type if exception_type in DIAGNOSTIC_ERROR_TYPES else "OtherError"
            )
            if write_attempted:
                break
        finally:
            attempts.append(attempt)
            if trace:
                trace.attempts.append(attempt)

    return BodyWriteResult(
        strategy=last_strategy,
        capability=capability,
        expected_structure=last_expected,
        actual_structure=StructureSummary(),
        text_coverage=0.0,
        format_preserved=False,
        dispatched=False,
        draft_reloaded=False,
        reason=BODY_WRITE_REASON_FORMAT_REPAIR_EXHAUSTED,
        attempts=tuple(attempts),
        failure_stage=attempts[-1].terminal_stage if attempts else "not_attempted",
    )


# ── 1) 文件上传:CDP DOM.setFileInputFiles(对隐藏 input 有效)─────────────────


async def set_files_on_input(page: "Page", selector: str, *paths: str) -> None:
    """给(通常隐藏的)<input type=file> 喂本地绝对路径。

    命门(对齐 Go SetFilesOnInput):Playwright 的 ElementHandle.set_input_files 底层走
    CDP DOM.setFileInputFiles,对**隐藏 input 同样有效** —— 绝不要先去"点击触发系统文件框"
    (无头里根本没有)。selector 只要在 DOM 里即可,不要求 visible。
    """
    await wait_if_paused()
    if not paths:
        raise ValueError("browserkit: set_files_on_input no paths")
    el = await page.query_selector(selector)
    if el is None:
        raise RuntimeError(f"browserkit: file input {selector!r} not found")
    await el.set_input_files(list(paths))


# ── 2) 图床上传完成判定:轮询 naturalWidth(绝不固定 sleep)──────────────────

_WAIT_IMAGE_PREVIEW_JS = """(args) => {
    const sel = args[0], minW = args[1];
    const im = document.querySelector(sel);
    if (!im) return "";
    const s = im.getAttribute('src') || im.src || "";
    if (!s) return "";
    const ok = (s.startsWith('http') || s.startsWith('data:image')) && (im.naturalWidth||0) > minW;
    return ok ? s : "";
}"""


async def wait_image_preview(
    page: "Page", img_selector: str, min_w: int, timeout: float
) -> str:
    """轮询 img_selector 命中的 <img>,直到 src 是真实图(http/data:image 且 naturalWidth>min_w)
    或超时,返回该 src(逐字节移植 Go WaitImagePreview)。

    "判图床上传完成"的通用做法 —— 绝不用固定 sleep。需按 CDN host 白名单判定的平台,自行
    对返回的 src 再做 host 校验。超时抛 TimeoutError(由各 publisher 归一为 platform_down)。
    """
    deadline = active_time() + timeout
    interval = 0.6
    while True:
        await wait_if_paused()
        s = await eval_script(page, None, default="", _func=_WAIT_IMAGE_PREVIEW_JS, _arg=[img_selector, int(min_w)])
        if isinstance(s, str) and s:
            return s
        if active_time() >= deadline:
            raise TimeoutError(
                f"browserkit: image preview {img_selector!r} not ready in {timeout}s"
            )
        await asyncio.sleep(interval)


# ── 3) 元素等待 / 存在判定(kind∈css/xpath/text/regex)─────────────────────────


def _locator(page: "Page", kind: str, selector: str, match_text: str) -> "Locator":
    """按 kind 构造 Playwright Locator(对齐 Go WaitVisibleBy 的 selector_kind 切换器)。"""
    kind = kind or "css"
    if kind in ("", "css"):
        return page.locator(selector)
    if kind == "xpath":
        return page.locator("xpath=" + selector)
    if kind in ("text", "regex"):
        # 与 Go ElementR 同义:在 root(空=*)范围内挑 innerText 匹配正则的元素。
        needle = match_text or selector
        root = selector if match_text else "*"
        return page.locator(root).filter(has_text=re.compile(needle))
    raise ValueError(f"browserkit: unknown selector_kind {kind!r} (want css/xpath/text/regex)")


async def wait_visible(
    page: "Page", kind: str, selector: str, match_text: str, timeout: float
) -> "Locator":
    """在 timeout 内等元素出现且可见,返回该 Locator(对齐 Go WaitVisibleBy)。

    超时抛 playwright TimeoutError —— 各 publisher 据上下文归一为 platform_down。
    """
    await wait_if_paused()
    if not selector and not match_text:
        raise ValueError("browserkit: empty selector")
    loc = _locator(page, kind, selector, match_text).first
    await loc.wait_for(state="visible", timeout=max(0.0, timeout) * 1000.0)
    return loc


async def has_element(
    page: "Page", kind: str, selector: str, match_text: str, timeout: float
) -> bool:
    """在 timeout 内只判定元素是否存在,不抛错(找不到返 False)。对齐 Go HasElementBy。"""
    await wait_if_paused()
    if not selector and not match_text:
        return False
    loc = _locator(page, kind, selector, match_text)
    deadline = active_time() + max(0.0, timeout)
    while True:
        await wait_if_paused()
        try:
            if await loc.count() > 0:
                return True
        except Exception:  # noqa: BLE001 选择器在 SPA 重渲染瞬间可能抛,容忍后重试
            pass
        if active_time() >= deadline:
            return False
        await asyncio.sleep(0.2)


# ── 4) page.evaluate 包装(自动兼容 IIFE / 裸函数,异常吞掉返 default)─────────

_IIFE_TAIL = re.compile(r"\)\(\)$")


def _strip_iife(script: str) -> str:
    """剥 IIFE 外壳 `(function(){...})()` → 裸函数 `function(){...}`(对齐 Go EvalScript)。

    Playwright 对"函数表达式"会自动调用一次;旧 Python/Go 照搬来的 IIFE 与新写的裸函数都能跑。
    """
    s = script.strip().rstrip(" \t\n;")
    if not _IIFE_TAIL.search(s):
        return s
    inner = s[:-2]  # 去掉结尾 ()
    if len(inner) >= 2 and inner[0] == "(" and inner[-1] == ")":
        candidate = inner[1:-1].strip()
        if (
            candidate.startswith("function")
            or candidate.startswith("async function")
            or candidate.startswith("(")
        ):
            return candidate
    return s


async def eval_script(
    page: "Page",
    script: str | None,
    default: Any = None,
    *,
    _func: str | None = None,
    _arg: Any = None,
    timeout: float = 30.0,
) -> Any:
    """在 page 里执行 JS;异常一律吞掉返回 default(对齐 Go `if err==nil && res!=nil`)。

    自动兼容 IIFE `(function(){...})()` 与裸函数 `function(){...}` / 箭头函数。
    内部带实参的调用走 _func/_arg(Playwright evaluate 单实参,需 JS 自行解构)。

    铁律(命门):Playwright `page.evaluate` 对【async/含 fetch 的 JS】**没有任何默认超时**——
    一旦那个 Promise 永不 resolve(如上传端点 TCP 连上但服务端永不回包),`await` 会永久挂住、
    既不抛异常也吞不掉,进而拖死整个 publisher 协程与其占用的 pool context(实测网易 picupload 经
    SPA hash 路由即此故障)。故在此对所有 evaluate 套一道 `asyncio.wait_for(timeout)` 硬兜底:
    同步 JS 瞬时返回不受影响;挂死/超时按既有语义返回 default 并记 debug。async-fetch 类 JS 仍应在
    JS 内自带更短的 AbortController,使正常路径优先由 JS 结算、本超时只作最后防线。
    """
    await wait_if_paused()
    try:
        if _func is not None:
            return await asyncio.wait_for(page.evaluate(_func, _arg), timeout=timeout)
        if script is None:
            return default
        return await asyncio.wait_for(page.evaluate(_strip_iife(script)), timeout=timeout)
    except Exception as exc:  # noqa: BLE001 含 asyncio.TimeoutError:永不 resolve 的 async JS 在此被硬超时收口
        _log.debug("eval_script failed", extra={"fields": {"err": str(exc)}})
        return default


# ── 5) 合成 HTML-only paste,保编辑器 model 同步且禁止静默降级纯文本 ─────────

_SYNTHETIC_PASTE_JS = """(args) => {
    try {
        const sel = args[0], html = args[1];
        const el = document.querySelector(sel);
        if (!el) return false;
        try { el.focus(); } catch (e) {}
        const dt = new DataTransfer();
        try { dt.setData('text/html', html); } catch (e) {}
        // 富文本安全契约：明确提供空的 text/plain。编辑器拒绝 HTML 时必须写入失败，
        // 不能悄悄吃掉纯文本后让上层仅凭字数误判成功。
        try { dt.setData('text/plain', ''); } catch (e) {}
        const ev = new ClipboardEvent('paste', {bubbles: true, cancelable: true, clipboardData: dt});
        // 个别 Chromium 构造时不接受 clipboardData,补挂一份兜底。
        try { if (!ev.clipboardData) Object.defineProperty(ev, 'clipboardData', {value: dt}); } catch (e) {}
        el.dispatchEvent(ev);
        return true;
    } catch (e) { return false; }
}"""


async def synthetic_paste_html(page: "Page", selector: str, html: str) -> bool:
    """向 selector 命中的编辑器合成 HTML-only paste 事件。

    命门(对齐搜狐号/知乎):富文本编辑器(Quill/Draft.js)靠监听 paste 同步内部 model,
    直接改 innerHTML 会丢 model;合成 paste 才能让 model 与 DOM 一致。为兼容已有发布器，本接口
    仍只返回是否派发成功；新代码必须使用 ``synthetic_paste_html_checked`` 回读结构，派发成功不等于
    编辑器接受了 HTML。
    """
    await wait_if_paused()
    return bool(await eval_script(page, None, default=False, _func=_SYNTHETIC_PASTE_JS, _arg=[selector, html]))


_READ_EDITOR_HTML_JS = """(selector) => {
    const el = document.querySelector(selector);
    return el ? (el.innerHTML || '') : '';
}"""


async def synthetic_paste_html_checked(
    page: "Page",
    selector: str,
    html: str,
    *,
    platform: str,
    settle_seconds: float = 0.1,
    append: bool = False,
) -> BodyWriteResult:
    """派发 HTML-only paste，回读 DOM 并按平台正文能力验证格式。

    未登记的平台采用严格 rich 契约并在结果中注明原因，绝不默认绕过格式门禁。
    """
    known_platform = platform in PLATFORM_FORMAT_CAPABILITIES
    capability = PLATFORM_FORMAT_CAPABILITIES.get(platform, "rich")
    expected = summarize_html_structure(html)
    before = StructureSummary()
    before_html = ""
    if append:
        before_html = str(
            await eval_script(
                page,
                None,
                default="",
                _func=_READ_EDITOR_HTML_JS,
                _arg=selector,
            )
            or ""
        )
        before = summarize_html_structure(before_html)
    dispatched = await synthetic_paste_html(page, selector, html)
    if dispatched and settle_seconds > 0:
        await asyncio.sleep(settle_seconds)
    actual_html = ""
    if dispatched:
        actual_html = str(
            await eval_script(
                page,
                None,
                default="",
                _func=_READ_EDITOR_HTML_JS,
                _arg=selector,
            )
            or ""
        )
    actual = summarize_html_structure(actual_html)
    if append:
        # When the editor preserves the existing prefix, summarize the exact
        # appended fragment so level/range/URL fingerprints remain provable.
        # A model that rewrites the prefix falls back to count/hash deltas and
        # therefore fails closed when semantic fingerprints cannot be proven.
        if before_html and actual_html.startswith(before_html):
            actual = summarize_html_structure(actual_html[len(before_html) :])
        else:
            actual = structure_suffix_delta(actual, before)
    preserved = (
        dispatched
        and known_platform
        and format_structure_preserved(expected, actual, capability)
    )
    reason = ""
    if not dispatched:
        reason = "paste_not_dispatched"
    elif not known_platform:
        reason = "unknown_platform_strict_rich"
    elif not preserved:
        reason = "format_structure_mismatch"
    return BodyWriteResult(
        mode="synthetic_html_paste",
        capability=capability,
        expected_structure=expected,
        actual_structure=actual,
        format_preserved=preserved,
        dispatched=dispatched,
        reason=reason,
    )


# ── 6) 被动监听响应(page.on("response") 命中含 url_substr 的响应)──────────────


async def wait_response(page: "Page", url_substr: str, timeout: float) -> tuple[int, str]:
    """监听 page 的网络响应,命中首个 URL 含 url_substr 的响应即返回 (status, body_text)。

    对齐 Go cnblogs 的 CDP Network 被动监听:页面自己发的请求(带真实 cookie/代理),不重发不改请求。
    典型用法(订阅必须早于触发点击):
        task = asyncio.ensure_future(bk.wait_response(page, "/api/posts", 45))
        await asyncio.sleep(0.3)   # 让监听就绪
        await click_publish()
        status, body = await task

    超时抛 asyncio.TimeoutError(由 caller 归一)。
    """
    loop = asyncio.get_event_loop()
    fut: asyncio.Future = loop.create_future()
    _tasks: set = set()  # 保持 _capture task 强引用,防事件循环提前 GC 掉未完成的 fire-and-forget task

    async def _capture(resp) -> None:
        # ⚠ resp.text() 必须带超时:与其它监听(如 debugdump 网络记录器)并发读同一 response 时,
        #   裸 await 可能永久挂起(CSDN saveArticle 400 实测 debug-458),致 fut 永不完成→上层空等到超时。
        try:
            body = await asyncio.wait_for(resp.text(), 6.0)
        except Exception:  # noqa: BLE001 读 body 超时/失败:仍用 status 兜底完成 fut,绝不永久挂起
            body = ""
        if not fut.done():
            fut.set_result((resp.status, body))

    def _handler(resp) -> None:
        if fut.done():
            return
        try:
            if url_substr in (resp.url or ""):
                t = asyncio.ensure_future(_capture(resp))
                _tasks.add(t)
                t.add_done_callback(_tasks.discard)
        except Exception:  # noqa: BLE001
            pass

    page.on("response", _handler)
    try:
        return await asyncio.wait_for(fut, timeout)
    finally:
        try:
            page.remove_listener("response", _handler)
        except Exception:  # noqa: BLE001
            pass


# ── 7) AI 生成内容声明:best-effort 勾选发布页的「声明为 AI 生成」控件 ─────────────
#
# 各平台控件形态不一(checkbox / switch / 自定义 div),文案也不同(AI生成/人工智能生成/
# AIGC/内容由 AI 生成…)。此处给一个通用兜底:按文案定位声明项 → 找其关联的可勾选控件 → 未勾则勾。
# 平台 publisher 校准后可改用精确选择器覆盖本兜底。返回是否成功勾上(找不到控件返回 False,
# **绝不抛错**——AI 声明是可选增强,绝不能因它挡住发文主流程)。

_DECLARE_AI_JS = r"""(opts) => {
    const reText = new RegExp(opts.text);
    const isChecked = (el) => {
        if (!el) return false;
        if (el.checked === true) return true;
        const ac = el.getAttribute && el.getAttribute('aria-checked');
        if (ac === 'true') return true;
        const cls = String(el.className || '');
        return /checked|active|selected|on\b/i.test(cls);
    };
    // 候选:原生 checkbox / switch role / 文案命中的叶子节点附近的可点元素。
    const labels = [...document.querySelectorAll('label,span,div,p,a,button,[role="checkbox"],[role="switch"]')];
    for (const lab of labels) {
        if (lab.offsetParent === null) continue;
        const t = (lab.innerText || lab.textContent || '').trim();
        if (!t || t.length > 40 || !reText.test(t)) continue;
        // 在该文案节点自身/祖先链上找 checkbox/switch,或同容器内的 input[type=checkbox]。
        let scope = lab;
        for (let i = 0; i < 4 && scope; i++, scope = scope.parentElement) {
            const box = scope.querySelector('input[type="checkbox"],[role="checkbox"],[role="switch"],[class*="checkbox"],[class*="switch"]');
            if (box) {
                if (isChecked(box)) return 'already';
                try { box.click(); } catch (e) {}
                if (isChecked(box)) return 'clicked';
                // 自定义控件:点文案本身兜底。
                try { lab.click(); } catch (e) {}
                return isChecked(box) ? 'clicked' : 'tried';
            }
        }
        // 没找到独立控件:文案本身可能就是开关。
        try { lab.click(); } catch (e) {}
        return 'tried';
    }
    return 'none';
}"""

# 常见 AI 声明文案(正则,用于通用兜底)。
_DEFAULT_AI_DECLARE_TEXT = r"AI生成|AI 生成|人工智能生成|AIGC|内容由.{0,4}AI|疑似AI|声明.{0,6}AI|生成式"


async def try_declare_ai_generated(
    page: "Page", text_re: str = _DEFAULT_AI_DECLARE_TEXT
) -> str:
    """best-effort 勾选「AI 生成内容」声明;返回 'clicked'/'already'/'tried'/'none'(绝不抛错)。

    text_re:声明文案匹配正则(平台可传更精确的)。返回值供 publisher 记日志/进度,不据此中断发文。
    """
    res = await eval_script(page, None, default="none", _func=_DECLARE_AI_JS, _arg={"text": text_re})
    return res if isinstance(res, str) else "none"


# ── 纯函数辅助(移植自 Go browserkit render.go,可单测、无浏览器依赖)──────────

_LEADING_H1_RE = re.compile(r"\A\s*#\s+[^\n]*\r?\n?")


def strip_leading_title(md: str) -> str:
    """去掉正文开头的一级标题行(# xxx)。对齐 Go StripLeadingTitle。

    自媒体编辑器的标题单独有输入框,正文若再带一个 # 一级标题会和标题重复。
    """
    return _LEADING_H1_RE.sub("", md or "", count=1)
