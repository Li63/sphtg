"""Go ↔ Python 进程间 JSON 契约模型(Pydantic)。

字段语义照搬现有 Go 契约(platform.CookieBundle / Account / Article、prober.AskInput/AskResult)。
契约稳定性要求高:改字段须 Go/Python 双改。详见设计文档 §6。
"""

from __future__ import annotations

from datetime import datetime
from collections.abc import Awaitable, Callable
from typing import Literal

from pydantic import BaseModel, Field, PrivateAttr

from .errors import ErrorCode


class Cookie(BaseModel):
    name: str
    value: str
    domain: str = ""
    path: str = "/"
    secure: bool = False
    httpOnly: bool = False  # noqa: N815 对齐 CDP/前端字段名
    expires: float | None = None
    sameSite: str = ""  # noqa: N815
    # Chromium CHIPS。不同驱动版本可能返回字符串或 {topLevelSite,hasCrossSiteAncestor}。
    partitionKey: str | dict | None = None  # noqa: N815


class OriginStorage(BaseModel):
    origin: str
    localStorage: dict[str, str] = Field(default_factory=dict)  # noqa: N815
    sessionStorage: dict[str, str] = Field(default_factory=dict)  # noqa: N815


class CookieBundle(BaseModel):
    schemaVersion: int = 2  # noqa: N815
    domain: str = ""
    primaryOrigin: str = ""  # noqa: N815
    cookies: list[Cookie] = Field(default_factory=list)
    extra: dict = Field(default_factory=dict)
    expiresAt: str = ""  # noqa: N815
    localStorage: dict[str, str] = Field(default_factory=dict)  # noqa: N815
    sessionStorage: dict[str, str] = Field(default_factory=dict)  # noqa: N815
    origins: list[OriginStorage] = Field(default_factory=list)
    capturedAt: str = ""  # noqa: N815
    browserVersion: str = ""  # noqa: N815
    ruleVersion: str = ""  # noqa: N815


class Account(BaseModel):
    id: int
    tenant_id: int = 0
    platform_code: str
    account_name: str = ""
    login_name: str = ""
    credential_version: int = 0
    # geo-server signs this platform-scoped digest into the desktop lease.
    platform_subject_hash: str = ""
    cookies: CookieBundle = Field(default_factory=CookieBundle)
    extra_config: dict = Field(default_factory=dict)
    # 只接收 geo-server 从 sensitive_config_cipher 临时解密的发布参数。
    # 发布器可读取，但禁止记录、写调试包或复制到 extra_config。
    sensitive_config: dict[str, str] = Field(default_factory=dict)


class Article(BaseModel):
    id: int = 0
    title: str
    content: str = ""
    summary: str = ""
    cover_url: str = ""
    keywords: list[str] = Field(default_factory=list)
    # 浏览器 input file 只吃本地路径,封面/插图发布前由 Go 落盘后传入。
    cover_local_path: str = ""
    inline_images: dict[str, str] = Field(default_factory=dict)
    # ⭐跨进程执行器(本容器与 geo-server 不共享文件系统)时,Go 把封面/插图字节内联(base64)随请求送达;
    # 发布前由 api/publish.rehydrate_article_images 落成容器本地临时文件并回填 cover_local_path/inline_images。
    # inline_images_b64 的键与 inline_images 相同(原始 URL/ref),保证 publisher 的 resolve_inline_local 仍命中。
    cover_image_b64: str = ""
    inline_images_b64: dict[str, str] = Field(default_factory=dict)


class PublishOpts(BaseModel):
    dry_run: bool = False
    page_rules_version: str = ""
    # Local-only Douyin dry-run inspection. Empty in normal publishing.
    inspection_id: str = ""
    # 仅由桌面主 Agent 设置。平台 publisher 用它选择可见 Chrome 的
    # 可信原生输入路径；线上执行器默认 False，保持既有行为不变。
    desktop_execution: bool = False
    schedule_at: str | None = None
    category: str = ""
    snapshot_dir: str = ""
    callback_url: str = ""
    # 打码识别端点(geo-server /internal/selfmedia/captcha/solve);Go 经此下发,publisher 遇验证码时
    # 同步 POST 验证码图拿坐标/角度再自行点击/拖拽。空=未配打码,遇码回落人工。须与 Go
    # PublishOptsDTO.CaptchaSolveURL(json:"captcha_solve_url")逐字对齐,否则 Pydantic extra=ignore 静默丢弃。
    captcha_solve_url: str = ""
    # AI 生成内容声明:True=publisher 主动选择 AI 声明;False 通常表示不勾选。
    # 搜狐的创作声明为必选,因此 False 会明确映射为「无需声明」并严格校验选中态。
    # 由 Go 经请求透传(发布设置项);devtest 用 --declare-ai 置 True。
    declare_ai_generated: bool = False
    # ── viewer 旁观 + 进度回调(对齐 login.py 的 session_id 契约)──────────────
    # Go 生成并透传;必须与 geo-server 旁观 WS 反代 URL /internal/viewer/{session_id}
    # 里的 session_id 完全一致。空 = 本次发文不开 viewer(向后兼容,旧调用零改)。
    viewer_session_id: str = ""
    allow_manual_intervention: bool = False
    # Go 的 publish_records 行 id；进度回调由 viewer_session_id 定位记录。
    record_id: int = 0
    # 在线认领轮次。仅回传内部进度回调，不写入页面或日志；空值兼容旧在途任务。
    attempt_id: str = Field(default="", repr=False)
    # Online-only strict callback injected by api.publish after JSON decoding.
    # Excluded from the Go/Python wire contract and desktop-sidecar payloads.
    _sohu_child_binding: Callable[[str], Awaitable[None]] | None = PrivateAttr(default=None)
    _toutiao_subject_binding: Callable[[str], Awaitable[None]] | None = PrivateAttr(default=None)
    _baijia_subject_binding: Callable[[str], Awaitable[None]] | None = PrivateAttr(default=None)


class PublishRequest(BaseModel):
    platform_code: str
    proxy_url: str = ""  # Go 已解密,明文经回环传入
    account: Account
    article: Article
    opts: PublishOpts = Field(default_factory=PublishOpts)


class HealthAccountRequest(BaseModel):
    """账号活性检测请求；proxy_url 由服务端按企业当前策略选择。"""

    proxy_url: str = ""
    account: Account


class UnknownVerifyRequest(BaseModel):
    """只读核验一次结果未知的发布；不携带正文或期望账号摘要。"""

    platform_code: str
    proxy_url: str = ""
    account: Account
    title: str
    window_start: datetime
    window_end: datetime
    checkpoint_at: datetime


class UnknownVerifyCandidate(BaseModel):
    platform_code: str
    account_id: int
    # 必须由平台管理页/API观察到的稳定主体 ID 在执行器内哈希得到；
    # 禁止复制请求数据或返回原始主体 ID。
    account_subject_hash: str = ""
    title: str
    platform_post_id: str = ""
    published_url: str = ""
    platform_published_at: datetime | None = None
    # A candidate must be from the submitted/review/published list, never drafts.
    listing_state: Literal["accepted", "reviewing", "published"]


class UnknownVerifyResult(BaseModel):
    supported: bool = False
    complete: bool = False
    # True only after the adapter exhausts the entire submitted history.
    listing_exhaustive: bool = False
    # Independently observed on the authenticated management page, never copied
    # from the request's local account id or login label.
    current_account_verified: bool = False
    covered_start: datetime | None = None
    covered_end: datetime | None = None
    pages_scanned: int = Field(default=0, ge=0, le=50)
    row_count_observed: int = Field(default=0, ge=0, le=11)
    row_count_expected: int = Field(default=0, ge=0, le=10)
    candidates: list[UnknownVerifyCandidate] = Field(default_factory=list)
    error_code: str = ""
    error_detail: str = ""
    # Fixed read-only list diagnosis. Never include page text, URLs or exceptions.
    failure_substage: Literal[
        "", "identity_unverified", "filter_unverified", "pagination_incomplete",
        "page_changed", "duplicate_row", "duplicate_title", "wrong_route",
        "page_unavailable", "row_unverified", "extractor_unavailable",
        "verification_timeout",
        "pagination_total_unverified", "pagination_window_unverified",
        "pagination_arrows_unverified", "pagination_rows_incomplete",
        "pagination_turn_unverified", "pagination_final_count_mismatch",
        "pagination_rows_initial_incomplete", "pagination_rows_recheck_changed",
        "list_children_unclassified", "row_kind_unverified",
        "row_kind_missing", "row_kind_missing_empty",
        "row_kind_missing_loading", "row_kind_missing_item_link",
        "row_kind_missing_video", "row_kind_missing_other",
        "row_kind_multiple", "micro_props_unverified",
        "micro_props_missing", "micro_props_id_format",
        "micro_props_id_mismatch", "micro_props_title_empty",
        "micro_props_title_long", "micro_props_time_invalid",
        "micro_props_status_invalid",
        "article_row_unverified", "article_title_unverified",
        "article_time_unverified", "article_state_unverified",
        "article_state_missing", "article_state_multiple",
        "article_state_unknown",
        "article_link_unverified", "micro_row_unverified",
        "same_title_micro_ambiguous", "same_title_reviewing_ambiguous",
        "same_title_non_success_ambiguous", "same_title_published_time_unverified",
    ] = ""


class FormatValidation(BaseModel):
    """可持久化的正文格式校验摘要。

    结构字段只保存节点计数；不允许携带正文、HTML 或浏览器凭据。
    """

    strategy: str = ""
    capability: Literal["rich", "rich_degraded", "plain"] = "rich"
    expected_structure: dict[str, int] = Field(default_factory=dict)
    actual_structure: dict[str, int] = Field(default_factory=dict)
    text_coverage: float = 0.0
    format_preserved: bool = False
    draft_reloaded: bool = False
    reason: str = ""
    failure_stage: str = ""


class BodyAttemptDiagnostic(BaseModel):
    """One body strategy's bounded, content-free pre-submit outcome."""

    strategy: str
    terminal_stage: Literal[
        "render", "clear", "clear_readback", "write", "local_readback",
        "local_validation", "local_verified", "draft_save", "draft_reload",
        "persisted_readback", "persisted_validation", "complete",
    ]
    error_type: str = ""
    expected_structure: dict[str, int] = Field(default_factory=dict)
    actual_structure: dict[str, int] = Field(default_factory=dict)
    save_receipt: bool | None = None
    draft_reloaded: bool | None = None


class ToutiaoDeclarationProbe(BaseModel):
    """Bounded, content-free structure around the declaration control."""

    visible_matches: Literal["0", "1", "2_plus", "unobserved"]
    owners: Literal["0", "1", "2_plus", "unobserved"]
    attached: Literal["yes", "no", "unobserved"]
    visible: Literal["yes", "no", "unobserved"]
    enabled: Literal["yes", "no", "unobserved"]
    occlusion: Literal["clear", "blocked", "offscreen", "unobserved"]
    checked_before: Literal["yes", "no", "unobserved"]
    checked_after: Literal["yes", "no", "unobserved"]


class SohuNavigationDiagnostic(BaseModel):
    """Fixed, content-free route evidence for the existing Sohu navigation."""

    direct_route: Literal["unobserved", "public_home", "creator_editor", "creator_management", "creator_other", "passport", "other", "probe_error"]
    direct_status: Literal["unobserved", "none", "2xx", "3xx", "4xx", "5xx", "other", "probe_error"]
    management_route: Literal["unobserved", "public_home", "creator_editor", "creator_management", "creator_other", "passport", "other", "probe_error"]
    management_status: Literal["unobserved", "none", "2xx", "3xx", "4xx", "5xx", "other", "probe_error"]
    matrix_state: Literal["unobserved", "not_seen", "seen_empty", "seen_ambiguous", "target_missing", "selected_unconfirmed", "confirmed", "probe_error"]
    account_binding: Literal["unverified"]
    entry_candidates: Literal["unobserved", "0", "1", "2_plus", "probe_error"] = "unobserved"
    after_click_route: Literal["unobserved", "public_home", "creator_editor", "creator_management", "creator_other", "passport", "other", "probe_error"] = "unobserved"
    new_editor_tabs: Literal["unobserved", "0", "1", "2_plus", "probe_error"] = "unobserved"
    title_candidates: Literal["unobserved", "0", "1", "2_plus", "probe_error"] = "unobserved"
    body_editors: Literal["unobserved", "0", "1", "2_plus", "probe_error"] = "unobserved"
    direct_root_state: Literal["unobserved", "no_body", "empty_body", "root_empty", "root_mounted", "body_mounted", "probe_error"] = "unobserved"
    direct_frame_count: Literal["unobserved", "0", "1", "2_plus", "probe_error"] = "unobserved"
    direct_title_candidates: Literal["unobserved", "0", "1", "2_plus", "probe_error"] = "unobserved"
    direct_entry_candidates: Literal["unobserved", "0", "1", "2_plus", "probe_error"] = "unobserved"
    management_root_state: Literal["unobserved", "no_body", "empty_body", "root_empty", "root_mounted", "body_mounted", "probe_error"] = "unobserved"
    management_frame_count: Literal["unobserved", "0", "1", "2_plus", "probe_error"] = "unobserved"
    management_title_candidates: Literal["unobserved", "0", "1", "2_plus", "probe_error"] = "unobserved"
    management_entry_candidates: Literal["unobserved", "0", "1", "2_plus", "probe_error"] = "unobserved"


class BaijiaServerProbeDiagnostic(BaseModel):
    """Fixed save-path evidence; never contains article text or routes."""

    write_payload_match: Literal["0", "1", "2_plus", "unobserved"]
    write_http_2xx: Literal["0", "1", "2_plus", "unobserved"]
    reload_read_body_match: Literal["yes", "no", "unobserved"]
    contract: Literal["unconfirmed", "confirmed"]


class BaijiaEditorShapeDiagnostic(BaseModel):
    """Fixed, bounded page-shape evidence; no page text or source values."""

    route_query: Literal["type_news", "editor_other_query", "other_route", "unobserved"]
    edui_count: Literal["0", "1", "2_plus", "unobserved"]
    iframe_count: Literal["0", "1", "2_plus", "unobserved"]
    body_count: Literal["0", "1", "2_plus", "unobserved"]
    body_writable: Literal["yes", "no", "unobserved"]
    top_other_editables: Literal["0", "1", "2_plus", "unobserved"]
    parent_ue: Literal["present", "absent", "unobserved"]
    parent_v2: Literal["present", "absent", "unobserved"]
    child_ue: Literal["present", "absent", "unobserved"]
    child_v2: Literal["present", "absent", "unobserved"]
    bound_instances: Literal["0", "1", "2_plus", "unobserved"]
    page_errors: Literal["0", "1", "2_plus", "unobserved"]


class PreSubmitDiagnostic(BaseModel):
    """Internal diagnostics; never contains article text, URLs or credentials."""

    stage: Literal[
        "editor_prepare", "editor_navigation", "title_input", "cover_media", "body_editor",
        "body_media", "post_body_fields", "publish_control", "body_write",
        "draft_save", "draft_reload", "body_verified",
    ] = "editor_prepare"
    failure_substage: Literal[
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
        "sohu_identity_target", "sohu_identity_target_missing",
        "sohu_identity_target_invalid", "sohu_identity_target_conflict",
        "sohu_identity_hash", "sohu_title_locator",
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
    ] | None = None
    final_request_status: Literal[
        "dispatched", "response_observed", "completed", "failed",
    ] | None = None
    final_receipt_status: Literal[
        "business_accepted", "business_rejected", "scoped_success_ui",
        "loaded_content_list", "loaded_destination", "unconfirmed",
    ] | None = None
    attempts: list[BodyAttemptDiagnostic] = Field(default_factory=list, max_length=3)
    navigated_after_save: bool | None = None
    editor_reacquired: bool | None = None
    editor_navigation_result: Literal[
        "public_home", "login_page", "account_selection",
        "resource_stalled", "title_missing", "navigation_error", "editor_ready",
    ] | None = None
    word_sync_state: Literal["aligned", "low", "unobserved"] | None = None
    frame_count_bucket: Literal["0", "1", "2_plus", "unobserved"] | None = None
    image_toolbar_result: Literal[
        "probe_missing", "probe_ambiguous", "probe_unavailable", "probe_unknown",
        "editor_invalid", "click_unconfirmed", "file_input_missing",
    ] | None = None
    image_toolbar_reason: Literal[
        "editor_missing", "editor_ambiguous", "no_toolbar_scope", "semantic_only",
        "hidden_toolbar", "multiple_svg", "multiple_labels", "icon_unmatched",
        "probe_inconsistent", "probe_error", "outer_absent", "outer_unique",
        "outer_ambiguous", "outer_disabled", "outer_scope_wide", "unobserved",
    ] | None = None
    image_toolbar_editor_bucket: Literal["0", "1", "2_plus", "unobserved"] | None = None
    image_toolbar_button_bucket: Literal["0", "1", "2_plus", "unobserved"] | None = None
    image_toolbar_visible_bucket: Literal["0", "1", "2_plus", "unobserved"] | None = None
    declaration_probe: ToutiaoDeclarationProbe | None = None
    sohu_navigation: SohuNavigationDiagnostic | None = None
    baijia_editor_shape: BaijiaEditorShapeDiagnostic | None = None
    baijia_server_probe: BaijiaServerProbeDiagnostic | None = None


class PostSubmitDiagnostic(BaseModel):
    """Bounded Toutiao or Bilibili observation after the final-submit checkpoint."""

    request_state: Literal[
        "none", "sent_no_response", "multiple_requests", "response_non2xx",
        "response_2xx", "request_aborted", "request_failed", "unavailable",
    ]
    business_state: Literal[
        "none", "multiple_requests", "http_failure", "read_failed",
        "unrecognized", "accepted", "rejected", "unavailable",
    ]
    route: Literal["editor", "content_list", "other", "probe_error", "unavailable"]
    list_surface: Literal[
        "not_applicable", "loading", "candidate_cards_visible",
        "no_candidate_cards", "probe_error", "unavailable",
    ]
    submit_phase: Literal["none", "preview", "confirmation", "unavailable"]
    confirmation_state: Literal[
        "not_attempted", "not_seen", "unique", "clicked", "ambiguous",
        "changed_after_checkpoint", "click_unknown", "probe_error", "unavailable",
    ]
    receipt_post_id: Literal[
        "none", "present", "missing", "invalid", "unavailable",
    ]


class SohuPostSubmitDiagnostic(BaseModel):
    """Fixed result category only; it cannot change an unknown outcome."""

    sohu_result: Literal["review_pending", "published", "mismatch", "unavailable"]


class BaijiaPostSubmitDiagnostic(BaseModel):
    """Bounded Baijiahao observation after the final-submit checkpoint."""

    baijia_route: Literal[
        "editor", "clue", "content_list", "article", "other_baijia",
        "other", "probe_error", "unavailable",
    ]
    baijia_request_state: Literal[
        "none", "sent_no_response", "multiple_requests", "response_non2xx",
        "response_2xx", "request_aborted", "request_failed", "unavailable",
    ]
    baijia_business_state: Literal[
        "none", "multiple_requests", "http_failure", "read_failed",
        "unrecognized", "accepted", "rejected", "unavailable",
    ]
    baijia_article_link: Literal[
        "absent", "matched", "mismatch", "multiple", "probe_error", "unavailable",
    ]
    baijia_status_marker: Literal[
        "published", "reviewing", "rejected", "none", "multiple",
        "probe_error", "unavailable",
    ]


class PublishResult(BaseModel):
    url: str = ""
    preview_url: str = ""
    platform_post_id: str = ""
    inspection_id: str = ""
    # A receipt from this final submission may precede a public URL or post ID.
    submission_receipt: Literal[
        "publish_api_accepted", "scoped_success_ui", "post_submit_content_list",
        "post_submit_navigation", "final_click_submitted",
    ] | None = None
    navigation_target_kind: Literal["article", "submitted_list", "success_page"] | None = None
    navigation_page_source: Literal["same_tab", "new_tab"] | None = None
    published_at: str = ""
    # Desktop-only failures stay outside the shared online ErrorCode enum so
    # the existing Go/Python online publisher contract remains unchanged.
    error_code: ErrorCode | Literal[
        "desktop_guard_install_failed",
        "desktop_baseline_not_ready",
        "desktop_storage_baseline_failed",
        "desktop_account_validation_failed",
        "desktop_unexpected_tab",
        "desktop_pre_submit_validation_failed",
        "desktop_draft_save_failed",
        "desktop_publish_failed",
        "manual_submit_target_missing",
        "manual_submit_target_unreadable",
        "manual_submit_target_changed",
        "submit_result_unknown",
    ] | None = None
    error_detail: str = ""
    # 失败时落盘的现场调试包路径(相对 storage_dir,如 selfmedia_debug/2026-06-29/…)。
    # 成功为空;Go 据此把路径写进 publish_records.extra,经 super_admin 端点取用。改字段须 Go/Python 双改。
    debug_bundle: str = ""
    format_validation: FormatValidation | None = None
    pre_submit_diagnostic: PreSubmitDiagnostic | None = None
    post_submit_diagnostic: (
        PostSubmitDiagnostic | SohuPostSubmitDiagnostic | BaijiaPostSubmitDiagnostic | None
    ) = None


class GuidedFollowUp(BaseModel):
    """同一平台会话里的条件二次追问配置。prompt 由 Go 用认证企业全称生成。"""

    enabled: bool = False
    prompt: str = ""


class AskRequest(BaseModel):
    platform_code: str
    question: str
    proxy_url: str = ""
    account: Account
    brand_names: list[str] = Field(default_factory=list)
    timeout_ms: int = 0
    debug: bool = False
    screenshot_dir: str = ""
    query_id: int = 0
    expected_executor_instance_id: str = ""
    dispatch_owner: str = ""
    eval_kind: str = "unbranded"  # unbranded(可见度) / branded(口碑)
    guided_follow_up: GuidedFollowUp = Field(default_factory=GuidedFollowUp)
    # captcha_vision_url:撞「按描述多选」九宫格(字节 semantic_reasoning 等)时,同步 POST 九宫格图+描述
    # 到此(geo-server /internal/captcha/vision-solve)拿匹配格子序号,再自行点选/拖拽。空=未配,遇码回落人工。
    # 须与 Go client.go AskRequestDTO.CaptchaVisionURL 逐字对齐。
    captcha_vision_url: str = ""
    # 测评中非语义图片验证码复用系统设置的打码服务;空=未启用。
    captcha_solve_url: str = ""
    # rule:整条 metric_rules DSL(含内嵌 JS),由 Go 经请求传入 —— Python 不读 DB。
    # 字段镜像 Go rule.Rule 的 json tag;prober.parse_rule 解析成强类型 Rule。
    rule: dict = Field(default_factory=dict)


class Citation(BaseModel):
    title: str = ""
    url: str = ""


class AskRoundResult(BaseModel):
    """Ask 内一轮问答的可审计结果。"""

    question: str = ""
    response_text: str = ""
    duration_ms: int = 0
    mentioned_brand: bool = False
    mention_rank: int = 0
    citations: list[Citation] = Field(default_factory=list)


class AskResult(BaseModel):
    screenshot_path: str = ""
    # screenshot_b64:截图 PNG 字节的 base64(主转移路径)。geo-server 跑宿主、pybrowser 跑容器时
    # 二者无共享文件系统,screenshot_path 落盘对方读不到 → 改由本字段把字节随响应回传,Go 解码后写本机
    # storage。共享存储部署仍可用 screenshot_path。改字段须 Go/Python 双改(见 client.go AskResultDTO)。
    screenshot_b64: str = ""
    share_url: str = ""
    response_text: str = ""
    duration_ms: int = 0
    # 仅自动识别+拖动+提交后经连续消失复验为成功时增长;未出现验证码恒为 0。
    captcha_passed_count: int = 0
    mentioned_brand: bool = False
    mention_rank: int = 0
    citations: list[Citation] = Field(default_factory=list)
    # 顶层旧字段始终是最终采用轮次;下列字段保留两轮原始链路。
    result_mode: str = "natural"  # natural / guided_snapshot
    first_round: AskRoundResult | None = None
    guided_round: AskRoundResult | None = None
    guided_status: str = "not_needed"  # not_needed / succeeded / failed
    guided_error_code: ErrorCode | None = None
    guided_error_detail: str = ""
    error_code: ErrorCode | None = None
    error_detail: str = ""
    # Bounded, content-free failure evidence. Only not_started may permit a
    # scheduler replay, and only for an explicitly allowlisted reason.
    failure_stage: Literal["browser_start", "input_wait", "browser_execution", "after_send", ""] = ""
    failure_reason: Literal["pool_unavailable", "input_not_found", "watchdog_timeout", "result_unknown", "executor_instance_changed", "executor_quiesced", "unclassified", ""] = ""
    dispatch_state: Literal["not_started", "started", "unknown"] = "unknown"
    # refreshed_bundle:成功问询后若浏览器上下文内的鉴权/风控 Cookie 或同源 localStorage 发生滑动续期更新,
    # 随结果回传给 Go 侧按原 credential_version 原子写回,避免热上下文回收/重启后退回多天前的过期快照。
    refreshed_bundle: CookieBundle | None = None
    # debug_bundle_zip_b64:失败现场调试包(内存 zip 的 base64:整页截图+页面HTML+cookies/storage+网络/console+meta,
    # 验证码失败时额外附验证码元素图)。任意 error_code 失败均可非空;Go 侧解码落本机 storage 供离线排障。须 Go/Python 双改(AskResultDTO)。
    debug_bundle_zip_b64: str = ""
