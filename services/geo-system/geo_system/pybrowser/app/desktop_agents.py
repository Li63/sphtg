"""Deterministic desktop publishing agents with parallel human browser control.

This module has no HTTP server and never talks to geo-server. The native Go
coordinator owns the cloud lease and forwards only explicit commands over
stdio. One session and one platform publisher may be active at a time.
"""

from __future__ import annotations

import asyncio
import hashlib
import importlib
import inspect
import json
import os
import re
import secrets
import stat
import time
from dataclasses import dataclass, field
from datetime import datetime, timezone
from typing import Any
from urllib.parse import unquote, urlsplit

from .baijia_profile import BaijiaAuthorObserver
from .errors import ErrorCode, PyBrowserError
from .logging import get_logger, redact_sensitive
from .pool import BrowserPool, PoolUnavailableError
from .publish_evidence import stable_success_evidence
from .publishers import browserkit as bk, registry
from .schemas import Account, Article, PublishRequest, PublishResult
from .storage_bootstrap import desktop_storage_seed_script
from .toutiao_list_preflight import inspect_toutiao_no_duplicate
from .toutiao_subject import hash_toutiao_subject, read_toutiao_editor_subject
from .zhihu_subject import hash_zhihu_subject, read_zhihu_subject

_log = get_logger("desktop.publish")
_SUPPORTED = frozenset({
    "baijiahao", "toutiao", "zhihu", "csdn", "weixin_mp", "xiaohongshu",
    "smzdm", "qiehao", "douyin", "douyin_article", "jianshu", "sohu",
    "netease", "bilibili", "taojianghu", "eastmoney", "topnews", "lieju",
    "yidian", "tonghuashun",
})
_FINAL_SUBMIT = "final_submit_started"
_FINAL_CONTINUATION = "final_submit_continuation"
_FINAL_CONTINUATION_END = "final_submit_continuation_end"
_FIVE_PLATFORM_ARTICLES = frozenset({"csdn", "baijiahao", "sohu", "toutiao", "jianshu"})
_EDITOR_SNAPSHOT_PLATFORMS = _FIVE_PLATFORM_ARTICLES | {"eastmoney", "zhihu"}
_MAX_ASSET_BYTES = 12 << 20
_MAX_TASK_ASSET_BYTES = 96 << 20
_HUMAN_EVENT_SYNC_INTERVAL_S = 5.0
_FINAL_GESTURE_MAX_MS = 1500
_EXPECTED_POINT_TOLERANCE_PX = 3
_BASELINE_STABILITY_WINDOW_S = 2.0
_BAIJIA_BOOTSTRAP_REDIRECT_WINDOW_S = 60.0
_BAIJIA_BOOTSTRAP_REDIRECT_MATCH_S = 10.0
_BAIJIA_BOOTSTRAP_REDIRECT_MAX = 3
_BAIJIA_BOOTSTRAP_EVIDENCE_WAIT_S = 0.5
_BAIJIA_AGENT_NAVIGATION_WAIT_S = 12.0
_BAIJIA_FIXED_EDITOR_URL = "https://baijiahao.baidu.com/builder/rc/edit?type=news"
_BAIJIA_PROFILE_NAME_JS = r"""async () => {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 2500);
    try {
        const response = await fetch(
            'https://baijiahao.baidu.com/user-ui/cms/settingInfo',
            {credentials: 'include', cache: 'no-store', signal: controller.signal}
        );
        if (!response.ok) return '';
        const result = await response.json();
        const data = (result && result.data) || result || {};
        const user = (data.user && typeof data.user === 'object') ? data.user : {};
        return String(data.name || user.name || '').trim().slice(0, 120);
    } catch (_) {
        return '';
    } finally {
        clearTimeout(timer);
    }
}"""
_JIANSHU_PROFILE_NAME_JS = r"""async () => {
    // /writer does not expose the signed-in nickname in its visible DOM.
    // Use only Jianshu's first-party settings response for account identity.
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 2500);
    try {
        if (location.origin !== 'https://www.jianshu.com') return '';
        const response = await fetch('/settings/basic.json', {
            credentials: 'include', cache: 'no-store',
            headers: {'Accept': 'application/json'}, signal: controller.signal
        });
        if (!response.ok) return '';
        const result = await response.json();
        if (!result || result.success === false || result.error || result.errors ||
            !result.data || typeof result.data !== 'object' ||
            typeof result.data.nickname !== 'string') return '';
        return result.data.nickname.trim().slice(0, 120);
    } catch (_) {
        return '';
    } finally {
        clearTimeout(timer);
    }
}"""
_BAIJIA_TRACE_MAX_EVENTS = 32
_BAIJIA_TRACE_DETAILS = {
    "agent_navigate": frozenset({"issued"}),
    "requested": frozenset({"scriptInitiated", "httpHeaderRefresh", "metaTagRefresh", "reload", "other"}),
    "started": frozenset({"differentDocument", "sameDocument", "reload", "reloadBypassingCache", "other"}),
    "within_document": frozenset({"same_document"}),
    "document_request": frozenset({"script", "other", "parser", "preload"}),
    "reload_script_source": frozenset({
        "baidu_first_party", "baidu_static", "browser_extension",
        "inline_or_unknown", "other_http", "other_scheme", "no_stack",
    }),
    "api_error": frozenset({"401", "403", "429", "other_4xx", "5xx"}),
    "document_redirect": frozenset({"2xx", "3xx", "4xx", "5xx", "other"}),
    "document_response": frozenset({"2xx", "3xx", "4xx", "5xx", "other"}),
    "document_failed": frozenset({"cancelled", "blocked", "network_or_other"}),
    "committed": frozenset({"main_frame"}),
    "playwright_commit": frozenset({"main_frame"}),
}


def _baijia_status_class(value: Any) -> str:
    if isinstance(value, (int, float)) and not isinstance(value, bool):
        status = int(value)
        if status == value and 200 <= status < 600:
            return f"{status // 100}xx"
    return "other"


def _baijia_script_source(initiator: Any) -> str:
    """Classify the first script stack frame without logging its URL."""
    if not isinstance(initiator, dict):
        return "no_stack"
    stack = initiator.get("stack")
    if not isinstance(stack, dict):
        return "no_stack"
    frames = stack.get("callFrames")
    if not isinstance(frames, list) or not frames:
        return "no_stack"
    for frame in frames:
        if not isinstance(frame, dict):
            continue
        raw_url = frame.get("url")
        if not isinstance(raw_url, str) or not raw_url:
            continue
        try:
            parsed = urlsplit(raw_url)
            host = (parsed.hostname or "").lower()
        except ValueError:
            return "other_scheme"
        if parsed.scheme == "chrome-extension":
            return "browser_extension"
        if parsed.scheme not in {"http", "https"}:
            return "other_scheme"
        if host == "baijiahao.baidu.com" or host.endswith(".baidu.com"):
            return "baidu_first_party"
        if host == "bdstatic.com" or host.endswith(".bdstatic.com"):
            return "baidu_static"
        return "other_http"
    return "inline_or_unknown"


_BAIJIA_ACTIVITY_TYPES = frozenset({
    "navigation", "page_created", "page_closed", "pointerdown", "pointerup",
    "mousedown", "mouseup", "click", "submit", "keydown", "keypress",
    "keyup", "input", "change", "wheel", "touchstart", "touchend",
    "manual_submit_requested",
})
_URL_IN_STATUS = re.compile(r"https?://[^\s]+", re.IGNORECASE)
_AUTHORITATIVE_POST_CHECKPOINT_CODES = frozenset(
    {
        ErrorCode.CONTENT_REJECTED.value,
        ErrorCode.RATE_LIMIT.value,
        ErrorCode.ACCOUNT_BANNED.value,
    }
)
_POST_SUBMIT_ENUMS = {
    "postSubmitRequestState": frozenset({
        "none", "sent_no_response", "multiple_requests", "response_non2xx",
        "response_2xx", "request_aborted", "request_failed", "unavailable",
    }),
    "postSubmitBusinessState": frozenset({
        "none", "multiple_requests", "http_failure", "read_failed",
        "unrecognized", "accepted", "rejected", "unavailable",
    }),
    "postSubmitRoute": frozenset({
        "editor", "content_list", "other", "probe_error", "unavailable",
    }),
    "postSubmitListSurface": frozenset({
        "not_applicable", "loading", "candidate_cards_visible",
        "no_candidate_cards", "probe_error", "unavailable",
    }),
    "postSubmitPhase": frozenset({
        "none", "preview", "confirmation", "unavailable",
    }),
    "postSubmitConfirmationState": frozenset({
        "not_attempted", "not_seen", "unique", "clicked", "ambiguous",
        "changed_after_checkpoint", "click_unknown", "probe_error", "unavailable",
    }),
    "postSubmitReceiptPostID": frozenset({
        "none", "present", "missing", "invalid", "unavailable",
    }),
}
_EDITOR_RULES: dict[str, dict[str, Any]] = {
    "toutiao": {
        "hosts": ("mp.toutiao.com",),
        "paths": ("/profile_v4/graphic/publish",),
        "title": ('textarea[placeholder*="标题"]',),
        "body": ('.ProseMirror[contenteditable="true"]',),
        "final": ('button:has-text("预览并发布")', 'button.publish-btn.publish-btn-last'),
    },
    "csdn": {
        "hosts": ("mp.csdn.net",),
        "paths": ("/mp_blog/creation/editor",),
        "title": ("#txtTitle",),
        # CSDN still exposes the CKEditor iframe, but recent editor builds no
        # longer guarantee the legacy cke_editable class on its body.  The
        # publisher writes through CKEDITOR.setData(), so the safety contract
        # must verify that same iframe body instead of a cosmetic class name.
        "body": (
            'iframe.cke_wysiwyg_frame >>> body',
            'iframe.cke_wysiwyg_frame >>> body.cke_editable',
            'body.cke_editable',
        ),
        "final": ('[data-geo-publish="1"]',),
    },
    "baijiahao": {
        "hosts": ("baijiahao.baidu.com",),
        "paths": ("/builder/rc/edit",),
        "title": ('[data-testid="news-title-input"] [contenteditable="true"]',),
        "body": ('iframe#ueditor_0 >>> body', 'body.view'),
        "final": ('button[data-testid="publish-btn"]',),
    },
    "jianshu": {
        "hosts": ("www.jianshu.com",),
        "paths": ("/writer",),
        "title": ('input[type="text"]:not([placeholder]):not([name])',),
        "body": ('div.kalamu-area[contenteditable="true"]',),
        "final": ('[data-action="publicize"]',),
    },
    "sohu": {
        "hosts": ("mp.sohu.com",),
        "paths": ("/mpfe/v4/contentManagement/news/addarticle",),
        "title": ('input[placeholder*="请输入标题"]',),
        "body": ('.ql-editor[contenteditable="true"]',),
        "final": ('li[report-attr*="content-button-commit"]:not([report-attr*="commitdraft"])',),
    },
}
_PUBLISHER_MODULES: dict[str, Any] = {}
_GENERIC_ACCOUNT_IDENTITIES: dict[str, frozenset[str]] = {
    # Portal account rows created before desktop subject binding commonly use
    # the platform display name as a label.  Those values identify the
    # platform, not the signed-in author, and must not be required verbatim in
    # the editor header. Other platforms may still bind an explicit author.
    "toutiao": frozenset({"今日头条", "头条号", "今日头条号", "toutiao"}),
    "csdn": frozenset({"csdn"}),
    "baijiahao": frozenset({"百家号", "baijiahao", "baijiahao 桌面登录账号"}),
    "jianshu": frozenset({"简书", "jianshu"}),
    "sohu": frozenset({"搜狐", "搜狐号", "sohu", "sohu 桌面登录账号"}),
    "zhihu": frozenset({"知乎", "知乎号", "知乎专栏", "zhihu"}),
    "weixin_mp": frozenset({"微信公众号", "微信公众平台", "weixin_mp"}),
    "xiaohongshu": frozenset({"小红书", "xiaohongshu"}),
    "smzdm": frozenset({"什么值得买", "smzdm"}),
    "qiehao": frozenset({"企鹅号", "qiehao"}),
    "douyin": frozenset({"抖音图文", "抖音", "douyin"}),
    "douyin_article": frozenset({"抖音文章", "douyin_article"}),
    "netease": frozenset({"网易号", "netease"}),
    "bilibili": frozenset({"b站专栏", "哔哩哔哩", "bilibili"}),
    "taojianghu": frozenset({"淘江湖", "taojianghu"}),
    "eastmoney": frozenset({"东方财富", "eastmoney"}),
    "topnews": frozenset({"顶端新闻", "topnews"}),
    "lieju": frozenset({"列举网", "lieju"}),
    "yidian": frozenset({"一点号", "yidian"}),
    "tonghuashun": frozenset({"同花顺", "同顺号", "tonghuashun"}),
}
_ACCOUNT_IDENTITY_SELECTORS: dict[str, tuple[str, ...]] = {
    # Keep platform selectors fixed and auditable.  In particular, Toutiao's
    # author name is outside the generic [class*=account|user] regions.
    "csdn": (
        ".user-info-box .name",
        ".name-box .name",
    ),
    "toutiao": (
        ".auth-avator-name",
        ".user-panel .auth-avator-name",
        ".user-auth-avator .auth-avator-name",
    ),
    "eastmoney": (".user-info .nick-name", ".avator-wrap .nick-name"),
    "tonghuashun": (".user-info .nickname", ".user-name", ".nick-name"),
    "zhihu": (
        ".AppHeader-profile img.Avatar[alt]",
        "img.AppHeader-profileAvatar[alt]",
        ".AppHeader-profileAvatar img.Avatar[alt]",
    ),
}
_ZHIHU_IDENTITY_SHAPE_JS = r"""platformSelectors => {
    // Only bounded counts leave the browser. Never return an author label.
    const fixed = [...new Set(document.querySelectorAll(platformSelectors.join(',')))];
    const visible = fixed.filter(el => !!(
        el.offsetWidth || el.offsetHeight || el.getClientRects().length
    ));
    const labels = new Set(visible.map(el =>
        String(el.getAttribute('alt') || '').replace(/\s+/g, '').trim().toLowerCase()
    ).filter(Boolean));
    return {
        fixed: Math.min(fixed.length, 2),
        visible: Math.min(visible.length, 2),
        nonemptyAlt: Math.min(labels.size, 2),
    };
}"""
_ZHIHU_AVATAR_API_NAME_RELATION_JS = r"""async platformSelectors => {
    // Return only a fixed enum. Neither the avatar alt nor the API response
    // may cross the browser boundary or enter the publish failure message.
    const normalize = value => String(value || '').replace(/\s+/g, '').trim().toLowerCase();
    const fixed = [...new Set(document.querySelectorAll(platformSelectors.join(',')))];
    const visible = fixed.filter(el => !!(
        el.offsetWidth || el.offsetHeight || el.getClientRects().length
    ));
    const labels = new Set(visible.map(el => normalize(el.getAttribute('alt'))).filter(Boolean));
    if (labels.size !== 1) return 'unavailable';
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 4000);
    try {
        const response = await fetch('https://www.zhihu.com/api/v4/me?include=name', {
            credentials: 'include', cache: 'no-store', signal: controller.signal,
        });
        if (!response.ok || response.redirected) return 'unavailable';
        const data = await response.json();
        const name = normalize(data && typeof data.name === 'string' ? data.name : '');
        if (!name) return 'unavailable';
        return labels.has(name) ? 'equal' : 'different';
    } catch (_) {
        // CORS, expired login, and network errors are indistinguishable here.
        return 'unavailable';
    } finally {
        clearTimeout(timer);
    }
}"""
_READ_METHODS = frozenset(
    {
        "all",
        "all_inner_texts",
        "all_text_contents",
        "bounding_box",
        "content",
        "count",
        "element_handle",
        "element_handles",
        "get_attribute",
        "inner_html",
        "inner_text",
        "input_value",
        "is_checked",
        "is_closed",
        "is_disabled",
        "is_editable",
        "is_enabled",
        "is_hidden",
        "is_visible",
        "query_selector",
        "query_selector_all",
        "screenshot",
        "text_content",
        "title",
        "wait_for",
        "wait_for_element_state",
        "wait_for_function",
        "wait_for_load_state",
        "wait_for_selector",
        "wait_for_timeout",
    }
)


def _register_supported_publishers() -> None:
    # Fixed allowlist: the desktop package must never discover or execute a
    # newly added server publisher merely because it appears on disk.
    for code in sorted(_SUPPORTED):
        module_name = "douyin" if code == "douyin_article" else code
        module = importlib.import_module(f"{__package__}.publishers.{module_name}")
        _PUBLISHER_MODULES[code] = module
        if code not in _EDITOR_RULES:
            rule = getattr(module, "DESKTOP_EDITOR_RULE", None)
            if isinstance(rule, dict) and code in rule:
                rule = rule[code]
            if not isinstance(rule, dict) or not all(
                isinstance(rule.get(key), tuple) and rule[key]
                for key in ("hosts", "paths", "title", "body", "final")
            ):
                raise RuntimeError(f"desktop editor safety rule missing for {code}")
            _EDITOR_RULES[code] = rule


def _editor_url_matches(
    platform_code: str, raw_url: str, account: Account, *, zhihu_edit_path: str = "",
) -> bool:
    """Match the fixed platform editor, including a bound Zhihu draft edit route."""
    rule = _EDITOR_RULES[platform_code]
    parsed = urlsplit(raw_url)
    if parsed.scheme.lower() != "https" or (parsed.hostname or "").lower() not in rule["hosts"]:
        return False
    path = parsed.path or "/"
    if platform_code == "zhihu" and zhihu_edit_path and path == zhihu_edit_path:
        return bool(re.fullmatch(r"/p/\d+/edit/?", path))
    if platform_code == "lieju":
        builder = getattr(registry.get(platform_code), "desktop_editor_url", None)
        if not callable(builder) or not re.fullmatch(r"/[0-9]+/[0-9]+/", path):
            return False
        try:
            expected = urlsplit(str(builder(account)))
        except Exception:  # noqa: BLE001 invalid or missing account-scoped settings
            return False
        return expected.scheme == "https" and expected.hostname == parsed.hostname and expected.path == path
    paths = rule["paths"]
    if paths == ("/",):
        if path != "/" or not rule.get("fragments"):
            return False
    elif not any(
        prefix != "/" and (
            path == prefix
            or (prefix.endswith("/") and path.startswith(prefix))
            or path.startswith(prefix + "/")
        )
        for prefix in paths
    ):
        return False
    fragments = rule.get("fragments")
    if fragments and not any(
        parsed.fragment == prefix
        or parsed.fragment.startswith(prefix + "/")
        or parsed.fragment.startswith(prefix + "?")
        for prefix in fragments
    ):
        return False
    return True


def _bundle_domain_host(value: str) -> str:
    """Accept a captured HTTPS home URL or a bare cookie-domain scope."""
    raw = str(value or "").strip().lower()
    if not raw:
        return ""
    if "://" in raw:
        try:
            parsed = urlsplit(raw)
            if parsed.scheme != "https" or parsed.username or parsed.password or parsed.port is not None:
                return ""
            return (parsed.hostname or "").rstrip(".")
        except ValueError:
            return ""
    host = raw.lstrip(".").rstrip(".")
    if any(char in host for char in ("/", "?", "#", ":", "@")):
        return ""
    return host


def _account_allowed_domain(account: Account) -> str:
    raw_domain = account.cookies.domain
    allowed_domain = _bundle_domain_host(raw_domain)
    if not raw_domain and not allowed_domain:
        allowed_domain = _bundle_domain_host(account.cookies.primaryOrigin)
    if not raw_domain and not allowed_domain:
        allowed_domain = next(
            (_bundle_domain_host(cookie.domain) for cookie in account.cookies.cookies if cookie.domain),
            "",
        )
    return allowed_domain


def _zhihu_origin_diagnostic(
    raw_url: str, bundle_domain: str, allowed_domain: str
) -> dict[str, str | bool]:
    """Return only fixed categories and booleans for a failed Zhihu baseline."""
    try:
        parsed = urlsplit(raw_url)
        host = (parsed.hostname or "").lower()
        path = parsed.path or ""
        scheme = parsed.scheme.lower()
    except ValueError:
        host, path, scheme = "", "", ""

    def host_class(value: str) -> str:
        if not value:
            return "blank"
        if value == "zhuanlan.zhihu.com":
            return "editor"
        if value == "www.zhihu.com":
            return "www"
        if value == "zhihu.com" or value.endswith(".zhihu.com"):
            return "zhihu_other"
        return "external"

    if not path:
        path_class = "blank"
    elif path == "/write":
        path_class = "write"
    elif path in {"/signin", "/sign_in", "/login"} or path.startswith(
        ("/signin/", "/sign_in/", "/login/")
    ):
        path_class = "login"
    elif re.fullmatch(r"/p/\d+/?", path):
        path_class = "article"
    else:
        path_class = "other"

    raw_scope = str(bundle_domain or "").strip()
    parsed_scope = _bundle_domain_host(raw_scope)
    if not raw_scope:
        scope_class = "empty"
    elif not parsed_scope:
        scope_class = "invalid"
    elif parsed_scope == "zhihu.com":
        scope_class = "root"
    elif parsed_scope == "www.zhihu.com":
        scope_class = "www"
    elif parsed_scope == "zhuanlan.zhihu.com":
        scope_class = "editor"
    else:
        scope_class = host_class(parsed_scope)

    return {
        "pageHostClass": host_class(host),
        "pagePathClass": path_class,
        "bundleScopeClass": scope_class,
        "bundleDomainParsed": bool(parsed_scope),
        "editorRuleMatch": (
            scheme == "https" and host == "zhuanlan.zhihu.com" and path == "/write"
        ),
        "pageWithinAllowedScope": bool(
            host and allowed_domain
            and (
                host == allowed_domain
                or host.endswith("." + allowed_domain)
                or (allowed_domain == "www.zhihu.com" and host == "zhuanlan.zhihu.com")
            )
        ),
        "loginRedirect": host_class(host) in {"editor", "www", "zhihu_other"}
        and path_class == "login",
    }


_BASELINE_CAPTURE_PHASES = frozenset({
    "bootstrap", "after_write", "navigation", "resume", "before_manual_wait", "other",
})


def _zhihu_baseline_path_class(raw_url: str) -> str:
    """Classify a failed editor route without retaining any URL component."""
    try:
        path = urlsplit(raw_url).path
    except ValueError:
        return "probe_error"
    if re.fullmatch(r"/p/\d+/?", path):
        return "article_public"
    if re.fullmatch(r"/p/\d+/edit/?", path):
        return "article_edit"
    if re.match(r"/p/\d+/[^/]+", path):
        return "article_subpath"
    if path == "/draft" or path.startswith("/draft/"):
        return "draft_tree"
    if path in {"/signin", "/sign_in", "/login"} or path.startswith(
        ("/signin/", "/sign_in/", "/login/")
    ):
        return "login"
    return "other"


def _format_zhihu_origin_diagnostic(flags: dict[str, str | bool]) -> str:
    keys = (
        "pageHostClass", "pagePathClass", "bundleScopeClass",
        "bundleDomainParsed", "editorRuleMatch", "pageWithinAllowedScope",
        "loginRedirect",
    )
    def item(key: str) -> str:
        value = flags[key]
        return f"{key}={int(value) if isinstance(value, bool) else value}"

    return "[zhihu_origin:" + ",".join(item(key) for key in keys) + "]"


def _editor_bootstrap_failure_message(
    platform_code: str, raw_url: str, account: Account
) -> str:
    message = "平台未进入目标账号的固定发布编辑器，任务已停止"
    if platform_code == "zhihu":
        flags = _zhihu_origin_diagnostic(
            raw_url, account.cookies.domain, _account_allowed_domain(account)
        )
        message += " " + _format_zhihu_origin_diagnostic(flags)
    return message


def _safe_status_message(value: Any, fallback: str) -> str:
    """Return a bounded diagnostic safe for stdio, journals and cloud state."""
    text = str(redact_sensitive(str(value or ""))).strip()
    text = _URL_IN_STATUS.sub("<redacted-url>", text)
    text = " ".join(text.split())
    return (text or fallback)[:300]


_ZHIHU_BODY_FAILURE_STAGES = frozenset({
    "clear.zhihu.blank_probe",
    "clear.zhihu.draft_clear",
    "write.zhihu.paste_dispatch.platform_down",
    "write.zhihu.paste_dispatch.timeout",
    "write.zhihu.paste_dispatch.other",
    "readback.zhihu.empty",
    "readback.zhihu.mismatch",  # Older sidecar versions.
    "readback.zhihu.text_mismatch",
    "readback.zhihu.quote_mismatch",
    "readback.zhihu.paragraph_mismatch",
    "readback.zhihu.structure_mismatch",
    "readback.zhihu.marker_unavailable",
    "readback.zhihu.read_error",
})


def _zhihu_body_failure_stage(exc: PyBrowserError, platform_code: str) -> str:
    """Return only a reviewed, content-free pre-submit body failure label."""
    if platform_code != "zhihu" or exc.code != ErrorCode.FORMAT_REPAIR_EXHAUSTED:
        return ""
    validation = getattr(exc, "format_validation", None)
    if not isinstance(validation, dict):
        return ""
    stage = validation.get("failure_stage")
    return stage if isinstance(stage, str) and stage in _ZHIHU_BODY_FAILURE_STAGES else ""


_ZHIHU_CLEAR_SHAPE = re.compile(
    r"(?:heading|unstyled|list|atomic|other)_(?:text|media|blank)_(?:single|multi)"
)
_ZHIHU_EMPTY_REJECTIONS = frozenset({
    "nonunique", "unavailable", "text", "media", "children", "contents",
    "block", "block_class", "data_editor", "block_offset", "block_children",
    "wrapper", "wrapper_class", "wrapper_offset", "wrapper_children",
    "span", "span_offset", "span_children", "placeholder", "empty",
    "probe_error",
})


def _zhihu_clear_failure_payload(
    exc: PyBrowserError, platform_code: str, body_stage: str
) -> dict[str, str]:
    """Carry reviewed, content-free clear categories across the stdio boundary."""
    if platform_code != "zhihu" or body_stage != "clear.zhihu.draft_clear":
        return {}
    validation = getattr(exc, "format_validation", None)
    diagnostic = validation.get("clear_diagnostic") if isinstance(validation, dict) else None
    if not isinstance(diagnostic, dict):
        return {}
    phase = diagnostic.get("phase")
    before = diagnostic.get("before")
    after = diagnostic.get("after")
    rejection = diagnostic.get("rejection", "unavailable")
    if (
        not isinstance(phase, str) or phase not in {"select", "delete", "verify"}
        or not isinstance(before, str)
        or (before != "probe_error" and not _ZHIHU_CLEAR_SHAPE.fullmatch(before))
        or not isinstance(after, str)
        or (after != "probe_error" and not _ZHIHU_CLEAR_SHAPE.fullmatch(after))
        or not isinstance(rejection, str) or rejection not in _ZHIHU_EMPTY_REJECTIONS
    ):
        return {}
    return {
        "zhihuClearPhase": phase,
        "zhihuClearBefore": before,
        "zhihuClearAfter": after,
        "zhihuEmptyReject": rejection,
    }


async def _post_submit_diagnostic_payload(
    publisher: Any, page: Any, cause: str, platform_code: str
) -> dict[str, str]:
    """Send fixed labels only; diagnostic observations never authorize a retry."""
    payload = {key: "unavailable" for key in _POST_SUBMIT_ENUMS}
    payload["postSubmitCause"] = (
        cause if cause in {
            "authorization_invalidated", "publisher_unconfirmed",
            "unexpected_exception", "unavailable",
        } else "unavailable"
    )
    if platform_code in {"toutiao", "jianshu"} and publisher is not None:
        try:
            diagnostic = getattr(publisher, "post_submit_diagnostic", None)
            if callable(diagnostic):
                observed = await asyncio.wait_for(diagnostic(page), timeout=2.0)
                if isinstance(observed, dict):
                    for key, allowed in _POST_SUBMIT_ENUMS.items():
                        value = observed.get(key)
                        if isinstance(value, str) and value in allowed:
                            payload[key] = value
        except Exception:  # noqa: BLE001 diagnostics cannot mask publication failure
            pass
    return payload


_GENERIC_FAILURE_TYPES = frozenset({
    "ValueError", "TypeError", "RuntimeError", "TimeoutError", "OSError",
    "AssertionError", "KeyError", "AttributeError",
})
_GENERIC_FAILURE_PHASES = frozenset({
    "setup", "bootstrap", "assets", "form_fill", "result_validation", "result",
})
_ASSET_FAILURE_REASONS = {
    "素材清单与文章本地文件不一致": "manifest_count_mismatch",
    "素材清单格式无效": "manifest_format_invalid",
    "素材标识或路径无效": "asset_identity_invalid",
    "素材文件大小字段无效": "asset_size_field_invalid",
    "素材文件不存在": "asset_missing",
    "素材必须是普通文件且不能是符号链接": "asset_file_type_invalid",
    "素材文件大小无效": "asset_size_mismatch",
    "任务素材必须位于同一隔离目录": "asset_directory_mismatch",
    "素材 SHA-256 校验失败": "asset_digest_mismatch",
    "任务素材总大小超过限制": "asset_total_limit",
    "素材清单未覆盖文章全部本地文件": "manifest_path_mismatch",
    "素材文件无法安全打开": "asset_open_failed",
    "素材文件在校验期间发生变化": "asset_changed_during_validation",
}


def _generic_failure_message(exc: Exception, phase: str) -> str:
    """Report only a fixed execution phase and whitelisted exception class."""
    error_type = type(exc).__name__
    if error_type not in _GENERIC_FAILURE_TYPES:
        error_type = "OtherError"
    if phase not in _GENERIC_FAILURE_PHASES:
        phase = "unknown"
    if phase == "assets" and isinstance(exc, ValueError):
        # Only emit one of our own fixed codes. Exception messages can include
        # local paths or article data and must never cross the sidecar boundary.
        reason = _ASSET_FAILURE_REASONS.get(str(exc), "asset_error_unclassified")
        return f"桌面发布执行失败（{error_type}；阶段：assets；原因：{reason}）"
    return f"桌面发布执行失败（{error_type}；阶段：{phase}）"


class DesktopPublishFailure(RuntimeError):
    """A stable, sanitized desktop failure safe to cross stdio/cloud boundaries."""

    def __init__(
        self,
        code: str,
        message: str,
        stage: str,
        post_submit_cause: str = "unavailable",
        *,
        final_validation_check: str = "",
        final_validation_reason: str = "",
    ) -> None:
        super().__init__(message)
        self.code = code
        self.safe_message = message
        self.stage = stage
        self.post_submit_cause = post_submit_cause
        self.final_validation_check = final_validation_check
        self.final_validation_reason = final_validation_reason


_FINAL_VALIDATION_CHECKS = frozenset({
    "page", "assets", "fingerprint", "manual_target", "unknown",
})
_FINAL_VALIDATION_REASONS = frozenset({
    "closed_page", "extra_tab", "origin_changed", "path_changed",
    "cookies_changed", "storage_missing", "structure_changed",
    "editor_missing", "identity_changed", "content_changed",
    "asset_changed", "target_changed", "probe_error", "unknown",
})
_FINAL_VALIDATION_PAGE_REASONS = (
    ("人工已关闭发布页面", "closed_page"),
    ("无法确认额外浏览器标签页状态", "extra_tab"),
    ("人工导航到非目标平台页面", "origin_changed"),
    ("人工改变了发布页地址", "path_changed"),
    ("当前页面不是原发布编辑器", "path_changed"),
    ("检测到平台账号登录态变化", "cookies_changed"),
    ("检测到平台账号本地登录态缺失", "storage_missing"),
    ("无法确认平台账号本地登录态连续性", "storage_missing"),
    ("发布页关键结构已变化", "structure_changed"),
    ("发布页标题或正文编辑器不可用", "editor_missing"),
    ("检测到平台账号身份信号变化", "identity_changed"),
)


def _final_validation_failure(check: str, exc: Exception) -> DesktopPublishFailure:
    """Classify only fixed local failures; never serialize the original error."""
    if check not in _FINAL_VALIDATION_CHECKS:
        check = "unknown"
    reason = "probe_error"
    if check == "page" and isinstance(exc, RuntimeError):
        reason = next(
            (code for prefix, code in _FINAL_VALIDATION_PAGE_REASONS
             if str(exc).startswith(prefix)),
            "probe_error",
        )
    elif check == "assets" and isinstance(exc, ValueError):
        reason = "asset_changed"
    elif check == "fingerprint" and isinstance(exc, RuntimeError):
        message = str(exc)
        if message.startswith("标题或正文编辑器不可用"):
            reason = "editor_missing"
        elif message.startswith(("最终提交控件不可用", "平台缺少可核验的最终提交按钮文案")):
            reason = "target_changed"
        elif message.startswith((
            "最终提交前页面缺少标题或正文", "知乎页面标题与派发文章不一致",
            "知乎正文写入证据缺失", "知乎正文编辑器无法唯一回读",
            "知乎页面正文或图片与派发文章不一致",
            "页面标题与派发文章不一致", "页面正文与派发文章不一致",
        )):
            reason = "content_changed"
    elif check == "manual_target" and isinstance(exc, RuntimeError):
        reason = "target_changed"
    elif check == "unknown":
        reason = "unknown"
    return DesktopPublishFailure(
        "desktop_pre_submit_validation_failed",
        "最终提交前校验未通过",
        "final_validation",
        final_validation_check=check,
        final_validation_reason=reason,
    )


def _final_validation_payload(exc: DesktopPublishFailure) -> dict[str, str]:
    if exc.code != "desktop_pre_submit_validation_failed" or exc.stage != "final_validation":
        return {}
    return {
        "finalValidationCheck": (
            exc.final_validation_check
            if exc.final_validation_check in _FINAL_VALIDATION_CHECKS else "unknown"
        ),
        "finalValidationReason": (
            exc.final_validation_reason
            if exc.final_validation_reason in _FINAL_VALIDATION_REASONS else "unknown"
        ),
    }


class EastmoneyInlineImagesUnsupported(ValueError):
    """Fixed pre-browser rejection for images without per-asset proof."""

    def __init__(self) -> None:
        super().__init__("东方财富正文图片暂不支持逐张核验，已在浏览器填写前停止")

_HUMAN_SCRIPT = r"""
(() => {
  if (window.__geoHumanGuardInstalled) return;
  window.__geoHumanGuardInstalled = true;
  const stateRoot = () => document.documentElement;
  const readFlag = name => stateRoot()?.getAttribute(name) === '1';
  const writeState = (name, value) => {
    const root = stateRoot();
    if (root) root.setAttribute(name, value);
  };
  writeState('data-geo-agent-writing', '0');
  writeState('data-geo-agent-final-permit', '0');
  writeState('data-geo-agent-final-consumed', '0');
  // Multiple BrowserContext init scripts have no ordering contract. Never
  // downgrade a final-phase marker installed by _FINAL_PHASE_SCRIPT first.
  if (!stateRoot()?.hasAttribute('data-geo-agent-final-phase')) {
    writeState('data-geo-agent-final-phase', '0');
  }
  writeState('data-geo-agent-expected-events', '{}');
  writeState('data-geo-agent-expected-target', '');
  writeState('data-geo-agent-expected-point', '');
  writeState('data-geo-agent-expected-origin', 'any');
  writeState('data-geo-agent-permit-epoch', '0');
  writeState('data-geo-human-generation', '0');
  // Bare “提交” is also used by cover/tag/declaration dialogs. People may
  // operate those before the final phase, so only platform final controls or
  // unambiguous publish wording are blocked here.
  const finalText = /^(预览并发布|发布博客|发布文章|发布帖子|发布|发表|确认发布|确定发布|立即发布|直接发布|提交审核)$/;
  // Dry-run deliberately sacrifices ambiguous dialog actions to prevent a
  // site's alternate final-submit wording from reaching the live backend.
  const dryRunFinalText = /^(提交|群发|确认群发|立即群发|发布笔记)$/;
  const finalPhaseText = /^(确认|确定)$/;
  const finalSelectors = __FINAL_SELECTORS__;
  const dryRun = __DRY_RUN__;
  const humanGuardNonce = '__HUMAN_GUARD_NONCE__';
  let permittedFinalTarget = null;
  let permittedFinalUntil = 0;
  let permittedFinalEventsSeen = new Set();
  let manualFinalRequestedAt = -Infinity;
  let activePermitEpoch = -1;
  const handledEvents = new WeakSet();
  const pointNear = (event, point, tolerance) => {
    if (!point || typeof point.x !== 'number' || typeof point.y !== 'number') return true;
    return Math.abs(Number(event.clientX || 0) - point.x) <= tolerance
      && Math.abs(Number(event.clientY || 0) - point.y) <= tolerance;
  };
  const matchesExpected = (event, consume = true) => {
    let expected = {};
    try { expected = JSON.parse(stateRoot()?.getAttribute('data-geo-agent-expected-events') || '{}'); } catch (_) {}
    const remaining = Number(expected[event.type] || 0);
    if (remaining <= 0) return false;
    const origin = stateRoot()?.getAttribute('data-geo-agent-expected-origin') || 'any';
    if (origin === 'trusted' && !event.isTrusted) return false;
    // A synthetic final action must begin with an untrusted event emitted by
    // the Agent's page.evaluate call. A later native submit generated by that
    // activation may be trusted, but human input cannot start the gesture.
    if (origin === 'synthetic' && event.isTrusted && permittedFinalEventsSeen.size === 0) return false;
    const selector = stateRoot()?.getAttribute('data-geo-agent-expected-target') || '';
    if (selector) {
      try {
        const candidate = event.type === 'submit' && event.submitter ? event.submitter : event.target;
        if (!candidate?.closest?.(selector)) return false;
      } catch (_) { return false; }
    }
    let point = null;
    try { point = JSON.parse(stateRoot()?.getAttribute('data-geo-agent-expected-point') || 'null'); } catch (_) {}
    const coordinateEvent = [
      'pointerdown', 'pointerup', 'mousedown', 'mouseup', 'click',
      'touchstart', 'touchend'
    ].includes(event.type);
    // Submit/keyboard events have no meaningful client coordinates. They stay
    // bound by event budget plus the gesture's exact submitter/target.
    if (coordinateEvent && !pointNear(event, point, __POINT_TOLERANCE__)) return false;
    if (consume) {
      expected[event.type] = remaining - 1;
      writeState('data-geo-agent-expected-events', JSON.stringify(expected));
    }
    return true;
  };
  const handler = (event) => {
    // Install on both window and document for defense in depth. Window capture
    // runs before platform/document handlers; the WeakSet prevents processing
    // the same event twice when it continues down the capture path.
    if (handledEvents.has(event)) return;
    handledEvents.add(event);
    const permitEpoch = Number(stateRoot()?.getAttribute('data-geo-agent-permit-epoch') || '0');
    if (permitEpoch !== activePermitEpoch) {
      activePermitEpoch = permitEpoch;
      permittedFinalTarget = null;
      permittedFinalUntil = 0;
      permittedFinalEventsSeen = new Set();
      manualFinalRequestedAt = -Infinity;
    }
    const rawTarget = event.type === 'submit' && event.submitter ? event.submitter : event.target;
    const submittedForm = event.type === 'submit' && event.target?.matches?.('form') ? event.target : null;
    // Zhihu's primary 发布 control can include zero-width formatting chars.
    // Normalize them here as well as in the pre-checkpoint label readback so
    // the final-action guard cannot mistake that control for a normal click.
    const normalize = value => String(value || '').replace(/[\s\u200B\u200C\u200D\uFEFF]+/g, '');
    const labelOf = element => normalize(
      element?.innerText || element?.textContent || element?.value
      || element?.getAttribute?.('submit-text') || element?.getAttribute?.('aria-label')
    );
    const finalMatch = finalSelectors.map(rule => {
      if (rule.blocked && !dryRun) return null;
      try {
        const candidate = rawTarget?.closest?.(rule.selector)
          || submittedForm?.querySelector(rule.selector);
        return candidate && (!rule.label || labelOf(candidate) === rule.label)
          ? { candidate, blocked: !!rule.blocked } : null;
      } catch (_) { return null; }
    }).find(Boolean);
    const target = finalMatch?.candidate || rawTarget?.closest?.(
      'button,a,[role="button"],li,input[type="submit"],input[type="button"],ne-button,xhs-publish-btn'
    ) || rawTarget;
    const text = labelOf(target);
    const finalTarget = !!finalMatch;
    const blockedFinalTarget = dryRun && (!!finalMatch?.blocked || dryRunFinalText.test(text));
    const finalPhaseTarget = readFlag('data-geo-agent-final-phase') && finalPhaseText.test(text);
    const keyboardEvent = event.type === 'keydown' || event.type === 'keypress' || event.type === 'keyup';
    const finalShortcut = keyboardEvent && event.key === 'Enter' && (event.ctrlKey || event.metaKey);
    const finalKeyTarget = keyboardEvent && (event.key === 'Enter' || event.key === ' ') && finalTarget;
    const finalEvent = [
      'pointerdown', 'pointerup', 'mousedown', 'mouseup', 'click', 'submit',
      'touchstart', 'touchend', 'keydown', 'keypress', 'keyup'
    ].includes(event.type);
    let expectedConsumedByFinal = false;
    let manualIntentReported = false;
    if (finalEvent && (finalTarget || blockedFinalTarget || finalText.test(text) || finalPhaseTarget || finalShortcut || finalKeyTarget)) {
      // Playwright also dispatches trusted pointer events. A final control is
      // allowed only during the single write armed after the cloud checkpoint;
      // ordinary Agent writes never create a window in which a human final
      // click can slip through.
      const permitted = !dryRun && !blockedFinalTarget
        && readFlag('data-geo-agent-writing') && readFlag('data-geo-agent-final-permit');
      const consumed = readFlag('data-geo-agent-final-consumed');
      const now = performance.now();
      let allow = false;
      const startsGesture = event.type === 'pointerdown' || event.type === 'touchstart';
      const expected = permitted && matchesExpected(event, false);
      if (startsGesture) {
        allow = expected && !consumed;
        if (allow) {
          permittedFinalTarget = target;
          permittedFinalUntil = now + __GESTURE_MAX_MS__;
          permittedFinalEventsSeen = new Set([event.type]);
        }
      } else {
        if (!consumed && (permittedFinalTarget === null || now > permittedFinalUntil)) {
          // Keyboard activation and split mouse-up calls may have no
          // pointerdown in this browser primitive. Bind the remainder of the
          // one atomic action to its concrete target.
          permittedFinalTarget = target;
          permittedFinalUntil = now + __GESTURE_MAX_MS__;
          permittedFinalEventsSeen = new Set();
        }
        allow = expected
          && target === permittedFinalTarget
          && now <= permittedFinalUntil
          && !permittedFinalEventsSeen.has(event.type);
        if (allow) {
          permittedFinalEventsSeen.add(event.type);
        }
      }
      if (!allow) {
        event.preventDefault();
        event.stopImmediatePropagation();
        // The human gesture expresses intent only.  The original event stays
        // blocked; Python revalidates the editor, requests the durable cloud
        // checkpoint and lets the fixed publisher perform its one permitted
        // click.  Report once per gesture so pointerdown/click/submit cannot
        // create multiple checkpoint requests.
        const requestsManualSubmit = !blockedFinalTarget && event.isTrusted && (
          event.type === 'pointerdown' || event.type === 'touchstart'
          || event.type === 'keydown' || event.type === 'click'
        );
        if (requestsManualSubmit && performance.now() - manualFinalRequestedAt > 500) {
          manualFinalRequestedAt = performance.now();
          const generation = Number(stateRoot()?.getAttribute('data-geo-human-generation') || '0') + 1;
          writeState('data-geo-human-generation', String(generation));
          let targetToken = '';
          if (target) {
            targetToken = target.getAttribute('data-geo-manual-submit-target') || '';
            if (!targetToken) {
              const bytes = new Uint8Array(16);
              crypto.getRandomValues(bytes);
              targetToken = Array.from(bytes, value => value.toString(16).padStart(2, '0')).join('');
              target.setAttribute('data-geo-manual-submit-target', targetToken);
            }
          }
          manualIntentReported = true;
          try {
            window.__geoHumanActivity({
              type:'manual_submit_requested', sourceEvent:event.type,
              text:text.slice(0,40), targetToken, at:Date.now(), generation,
              guardNonce:humanGuardNonce
            });
          } catch (_) {}
        }
        if (event.isTrusted && performance.now() - manualFinalRequestedAt <= 500) {
          manualIntentReported = true;
        }
      } else if (
        event.type === 'pointerup' || event.type === 'mouseup'
        || event.type === 'click' || event.type === 'submit' || keyboardEvent
      ) {
        // pointerdown/mousedown only starts the gesture, preserving the permit
        // for publishers that issue mouse.down/up as separate gated writes.
        // A release, click, submit or keyboard final action consumes it.
        writeState('data-geo-agent-final-consumed', '1');
      }
      if (allow) {
        matchesExpected(event, true);
        expectedConsumedByFinal = true;
      }
    }
    if (manualIntentReported) return;
    if (!event.isTrusted) return;
    if (readFlag('data-geo-agent-writing') && (expectedConsumedByFinal || matchesExpected(event))) return;
    const generation = Number(stateRoot()?.getAttribute('data-geo-human-generation') || '0') + 1;
    writeState('data-geo-human-generation', String(generation));
    try { window.__geoHumanActivity({type:event.type, text:text.slice(0,40), at:Date.now(), generation}); } catch (_) {}
  };
  [
    'pointerdown','pointerup','mousedown','mouseup','click','submit',
    'keydown','keypress','keyup','input','change','wheel','touchstart','touchend'
  ].forEach(type => {
    window.addEventListener(type, handler, true);
    document.addEventListener(type, handler, true);
  });
})();
"""

_FINAL_PHASE_SCRIPT = r"""
(() => {
  const mark = () => document.documentElement?.setAttribute('data-geo-agent-final-phase', '1');
  if (document.documentElement) mark();
  else document.addEventListener('DOMContentLoaded', mark, {once: true});
})();
"""


def _cookies_to_playwright(account: Account) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    fallback_host = (account.cookies.domain or "").lstrip(".")
    for cookie in account.cookies.cookies:
        item: dict[str, Any] = {
            "name": cookie.name,
            "value": cookie.value,
            "secure": cookie.secure,
            "httpOnly": cookie.httpOnly,
        }
        if cookie.domain:
            item["domain"] = cookie.domain
            item["path"] = cookie.path or "/"
        elif fallback_host:
            item["url"] = f"https://{fallback_host}/"
        else:
            continue
        out.append(item)
    return out


def _storage_init_script(account: Account) -> str:
    return desktop_storage_seed_script(account)


@dataclass
class AgentEvent:
    sequence: int
    agent_name: str
    event_type: str
    control_mode: str
    current_step: str
    progress_percent: int
    payload: dict[str, Any] = field(default_factory=dict)
    occurred_at: str = field(
        default_factory=lambda: datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")
    )


@dataclass
class _BaijiaBootstrapNavigation:
    url: str
    requested_at: float
    generation: int
    reason: str
    started: bool = False
    loader_id: str = ""
    document_seen: bool = False
    document_loader_id: str = ""
    document_request_id: str = ""
    document_url: str = ""
    document_initiator: str = ""
    document_before_start: bool = False


@dataclass
class _BaijiaAgentNavigation:
    url: str
    issued_at: float
    generation: int
    response_frame_id: str = ""
    response_loader_id: str = ""
    start_seen: bool = False
    start_loader_id: str = ""
    start_url: str = ""
    start_type: str = ""
    document_seen: bool = False
    document_loader_id: str = ""
    document_request_id: str = ""
    document_url: str = ""
    commit_seen: bool = False
    committed_loader_id: str = ""
    committed_url: str = ""
    current_frame_id: str = ""
    current_loader_id: str = ""
    current_url: str = ""
    playwright_count: int = 0
    playwright_url_match: bool = False
    conflict: bool = False


@dataclass
class PublishSession:
    session_id: str
    request: PublishRequest
    task_challenge: str = ""
    raw_assets: Any = None
    asset_manifest: tuple[dict[str, Any], ...] = ()
    status: str = "running"
    control_mode: str = "agent"
    current_agent: str = "PreflightAgent"
    current_step: str = "检查发布任务"
    progress_percent: int = 1
    events: list[AgentEvent] = field(default_factory=list)
    result: PublishResult | None = None
    checkpoint_requested: bool = False
    checkpoint_confirmed: bool = False
    checkpoint_event: asyncio.Event = field(default_factory=asyncio.Event)
    task: asyncio.Task[Any] | None = None
    page: Any = None
    gate: "BrowserActionGate | None" = None
    closed: bool = False
    human_intervened: bool = False
    final_submit_dispatched: bool = False
    final_continuation_dispatched: bool = False
    final_reauthorize: Any = None
    human_control_mode: str = "parallel"
    editor_snapshot_digest: str = ""
    manual_submit_requested: bool = False
    manual_submit_target_token: str = ""
    manual_submit_event: asyncio.Event = field(default_factory=asyncio.Event)
    toutiao_recheck_requested: bool = False
    toutiao_recheck_approved: bool = False
    toutiao_recheck_event: asyncio.Event = field(default_factory=asyncio.Event)

    def emit(
        self,
        agent: str,
        event_type: str,
        mode: str,
        step: str,
        progress: int,
        payload: dict[str, Any] | None = None,
    ) -> None:
        event = AgentEvent(
            sequence=len(self.events) + 1,
            agent_name=agent,
            event_type=event_type,
            control_mode=mode,
            current_step=step,
            progress_percent=max(0, min(100, int(progress))),
            payload=payload or {},
        )
        self.events.append(event)
        self.current_agent = agent
        self.current_step = step
        self.control_mode = mode
        self.progress_percent = event.progress_percent

    def observe(
        self,
        agent: str,
        event_type: str,
        payload: dict[str, Any] | None = None,
    ) -> None:
        """Append a diagnostic event without replacing the active Agent step."""
        self.events.append(
            AgentEvent(
                sequence=len(self.events) + 1,
                agent_name=agent,
                event_type=event_type,
                control_mode=self.control_mode,
                current_step=self.current_step,
                progress_percent=self.progress_percent,
                payload=payload or {},
            )
        )


class BrowserActionGate:
    def __init__(self, session: PublishSession, page: Any, account: Account) -> None:
        self.session = session
        self.page = page
        self.context = page.context
        self.platform_code = session.request.platform_code
        self.account = account
        self.allowed_domain = _account_allowed_domain(account)
        self.expected_cookie_names = {
            cookie.name
            for cookie in account.cookies.cookies
            if cookie.name and cookie.value
        }
        # CSDN may rotate non-identity cookies while saving a draft. Narrow
        # continuity to exact author/auth cookie keys only when both were
        # captured; an incomplete pair retains the original full comparison.
        self._csdn_identity_cookie_keys = {
            (
                cookie.name,
                cookie.domain.lstrip(".").lower(),
                cookie.path or "/",
            )
            for cookie in account.cookies.cookies
            if self.platform_code == "csdn"
            and cookie.name in {"UserToken", "UserNick"}
            and cookie.value
            and (
                cookie.domain.lstrip(".").lower() == "csdn.net"
                or cookie.domain.lstrip(".").lower().endswith(".csdn.net")
            )
        }
        self._csdn_narrow_cookie_continuity = {
            key[0] for key in self._csdn_identity_cookie_keys
        } == {"UserToken", "UserNick"}
        self._csdn_last_continuity_diagnostic: str | None = None
        self.expected_local_storage_keys = set(account.cookies.localStorage)
        self.expected_session_storage_keys = set(account.cookies.sessionStorage)
        self._baijia_profile_cache: tuple[int, int, str] | None = None
        self._baijia_author_observer: BaijiaAuthorObserver | None = None
        for origin in account.cookies.origins:
            self.expected_local_storage_keys.update(origin.localStorage)
            self.expected_session_storage_keys.update(origin.sessionStorage)
        self.agent_writing = False
        self.final_submit_armed = False
        self.final_phase_started = False
        self._current_final_write = False
        self._current_action_name = ""
        self._last_agent_action_name = ""
        self._last_agent_action_final = False
        self.agent_closing = False
        self._closed = False
        self.control_started_at = time.monotonic()
        self.last_agent_write_at = 0.0
        self.last_human_at = 0.0
        self.last_human_observed_at = 0.0
        self.last_human_event_at = 0.0
        self.human_generation = 0
        self._final_arm_generation = -1
        self._write_lock = asyncio.Lock()
        self._activity_event = asyncio.Event()
        self._explicit_pause = False
        self._background_tasks: set[asyncio.Task[Any]] = set()
        self._human_recovery_task: asyncio.Task[Any] | None = None
        self._baseline_url = ""
        self._baseline_cookies: dict[tuple[str, str, str], str] = {}
        self._baseline_storage: tuple[tuple[str, str, str | None], ...] = ()
        self._baseline_structure: tuple[bool, bool] = (False, False)
        self._baseline_account_identity: tuple[str, ...] = ()
        self._baseline_ready = False
        self._baseline_reason = "not_captured"
        self._zhihu_wrong_path_diagnostic: dict[str, str] = {}
        self._zhihu_write_baseline_seen = False
        self._zhihu_bound_edit_path = ""
        self._baseline_revision = -1
        self._baseline_capture_epoch = 0
        self._navigation_revision = 0
        self._baijia_bootstrap_started_at = 0.0
        self._baijia_bootstrap_generation = -1
        self._baijia_bootstrap_redirects = 0
        self._baijia_bootstrap_limit_hit = False
        self._baijia_main_frame_id = ""
        self._baijia_pending_redirect: _BaijiaBootstrapNavigation | None = None
        self._baijia_last_start_type = "none"
        self._baijia_last_network_initiator = "none"
        self._baijia_cdp: Any = None
        self._baijia_navigation_resolution_task: asyncio.Task[Any] | None = None
        self._baijia_navigation_conflict = False
        self._baijia_first_human_event_type = "none"
        self._baijia_first_rejected_gate = "none"
        self._baijia_agent_navigation: _BaijiaAgentNavigation | None = None
        self._baijia_bootstrap_revision = 0
        self._baijia_agent_navigation_outcome = "not_started"
        self._baijia_renderer_request_gate = "none"
        self._baijia_unbound_start_seen = False
        self._baijia_unbound_document_seen = False
        self._baijia_unbound_commit_seen = False
        self._baijia_rejection_event = asyncio.Event()
        self._baijia_navigation_trace: list[dict[str, str]] = []
        self._baijia_trace_truncated = False
        self._baijia_trace_emitted = False
        self._baijia_document_request_ids: set[str] = set()
        self._baijia_reload_source_logged = False
        self._baijia_api_errors_logged = 0
        self._baijia_agent_document_loader_id = ""
        self._baijia_within_document: tuple[str, float] | None = None
        self._eastmoney_cdp: Any = None
        self._eastmoney_main_frame_id = ""
        self._eastmoney_post_submit_navigation: tuple[str, float, int, bool] | None = None
        self._agent_pointer: tuple[float, float] | None = None
        self._pending_target_selector = ""
        self._manual_final_target_selector = ""
        self._guarded_page_ids: set[int] = set()
        self._final_permit_epoch = 0
        self._human_guard_nonce = secrets.token_hex(32)

    def set_expected_target(self, selector: str) -> None:
        self._pending_target_selector = selector

    def begin_bootstrap_navigation(self) -> None:
        if self.platform_code != "baijiahao":
            return
        self._baijia_bootstrap_started_at = time.monotonic()
        self._baijia_bootstrap_generation = self.human_generation
        self._baijia_bootstrap_redirects = 0
        self._baijia_bootstrap_limit_hit = False
        self._baijia_pending_redirect = None
        self._baijia_last_start_type = "none"
        self._baijia_last_network_initiator = "none"
        self._baijia_navigation_resolution_task = None
        self._baijia_navigation_conflict = False
        self._baijia_first_human_event_type = "none"
        self._baijia_first_rejected_gate = "none"
        self._baijia_agent_navigation = None
        self._baijia_bootstrap_revision = self._navigation_revision
        self._baijia_agent_navigation_outcome = "not_started"
        self._baijia_rejection_event.clear()
        self._baijia_navigation_trace.clear()
        self._baijia_trace_truncated = False
        self._baijia_trace_emitted = False
        self._baijia_document_request_ids.clear()
        self._baijia_reload_source_logged = False
        self._baijia_api_errors_logged = 0
        self._baijia_agent_document_loader_id = ""
        self._baijia_within_document = None
        self._reset_baijia_unbound_navigation_diagnostic()

    def _trace_baijia_navigation(self, kind: str, detail: str) -> None:
        if not (self.session.request.opts.dry_run and self._baijia_bootstrap_started_at):
            return
        allowed = _BAIJIA_TRACE_DETAILS.get(kind)
        if allowed is None:
            return
        if detail not in allowed:
            detail = "other" if "other" in allowed else next(iter(sorted(allowed)))
        if len(self._baijia_navigation_trace) >= _BAIJIA_TRACE_MAX_EVENTS:
            self._baijia_trace_truncated = True
            return
        self._baijia_navigation_trace.append({"kind": kind, "detail": detail})

    def emit_baijia_navigation_trace(self) -> None:
        if (self.platform_code == "baijiahao" and self.session.request.opts.dry_run
                and not self._baijia_trace_emitted):
            self._baijia_trace_emitted = True
            self.session.observe("PreflightAgent", "bootstrap_navigation_trace", {
                "events": list(self._baijia_navigation_trace),
                "truncated": self._baijia_trace_truncated,
            })

    async def _baijia_await_or_rejection(self, awaitable: Any) -> Any:
        """Cancel a pending preflight read when navigation provenance fails."""
        if self._baijia_first_rejected_gate != "none":
            if inspect.iscoroutine(awaitable):
                awaitable.close()
            raise DesktopPublishFailure(
                "desktop_baseline_not_ready", "百家号编辑器出现来源未获证的导航，任务已停止",
                "navigation_bootstrap",
            )
        load_task = asyncio.create_task(awaitable)
        rejection_task = asyncio.create_task(self._baijia_rejection_event.wait())
        try:
            done, _ = await asyncio.wait(
                (load_task, rejection_task), return_when=asyncio.FIRST_COMPLETED,
            )
            if rejection_task in done and self._baijia_first_rejected_gate != "none":
                raise DesktopPublishFailure(
                    "desktop_baseline_not_ready", "百家号编辑器出现来源未获证的导航，任务已停止",
                    "navigation_bootstrap",
                )
            return await load_task
        finally:
            for task in (load_task, rejection_task):
                if not task.done():
                    task.cancel()
            await asyncio.gather(load_task, rejection_task, return_exceptions=True)

    async def desktop_baijia_wait_for_load_or_rejection(self) -> None:
        try:
            await self._baijia_await_or_rejection(
                self.page.wait_for_load_state("load", timeout=25000)
            )
        except DesktopPublishFailure:
            raise
        except Exception:  # noqa: BLE001 editor structure remains authoritative
            pass

    async def desktop_baijia_guard_preflight(self, awaitable: Any) -> Any:
        return await self._baijia_await_or_rejection(awaitable)

    def end_bootstrap_navigation(self) -> None:
        self._baijia_bootstrap_started_at = 0.0
        self._baijia_pending_redirect = None
        self._baijia_agent_navigation = None
        self._baijia_within_document = None

    def _reset_baijia_unbound_navigation_diagnostic(self) -> None:
        self._baijia_renderer_request_gate = "none"
        self._baijia_unbound_start_seen = False
        self._baijia_unbound_document_seen = False
        self._baijia_unbound_commit_seen = False

    @staticmethod
    def _eastmoney_content_list_url(url: str) -> bool:
        try:
            parsed = urlsplit(url)
            return (
                parsed.scheme == "https"
                and parsed.hostname == "mp.eastmoney.com"
                and parsed.path == "/collect/pc_writer/index.html"
                and parsed.fragment.split("?", 1)[0] == "/content/articlelist"
            )
        except ValueError:
            return False

    def _note_eastmoney_post_submit_navigation(self, event: Any) -> None:
        """Remember one renderer navigation after the checked final action."""
        if (
            not isinstance(event, dict)
            or self.platform_code != "eastmoney"
            or not self.session.checkpoint_confirmed
            or not self.session.final_submit_dispatched
            or not self.final_phase_started
            or self.last_human_at
            or event.get("frameId") != self._eastmoney_main_frame_id
            or event.get("disposition") != "currentTab"
            or event.get("reason") not in {"scriptInitiated", "httpHeaderRefresh", "metaTagRefresh"}
        ):
            return
        url = str(event.get("url") or "")
        if self._eastmoney_content_list_url(url):
            self._eastmoney_post_submit_navigation = (
                url, time.monotonic(), self.human_generation, False
            )

    def _note_eastmoney_navigation_started(self, event: Any) -> None:
        pending = self._eastmoney_post_submit_navigation
        if not isinstance(event, dict) or event.get("frameId") != self._eastmoney_main_frame_id:
            return
        if (
            pending
            and event.get("navigationType") == "differentDocument"
            and event.get("url") == pending[0]
            and self.human_generation == pending[2]
        ):
            self._eastmoney_post_submit_navigation = (*pending[:3], True)
        else:
            self._eastmoney_post_submit_navigation = None

    def _consume_eastmoney_post_submit_navigation(self, url: str) -> bool:
        pending = self._eastmoney_post_submit_navigation
        self._eastmoney_post_submit_navigation = None
        return bool(
            pending
            and pending[3]
            and pending[0] == url
            and time.monotonic() - pending[1] <= 5.0
            and pending[2] == self.human_generation
            and not self.last_human_at
            and self.session.checkpoint_confirmed
            and self.session.final_submit_dispatched
        )

    def _note_baijia_renderer_navigation(self, event: Any) -> None:
        """Remember only an explicitly renderer-initiated editor navigation.

        Browser-chrome refresh/history/navigation has no such permit. A page
        script reload needs an additional matching Document request whose CDP
        initiator is script. URLs remain in memory only for an exact one-shot
        match; no URL enters an event, log or error detail.
        """
        if not isinstance(event, dict) or not self._baijia_bootstrap_started_at:
            return
        if event.get("frameId") != self._baijia_main_frame_id:
            return
        self._trace_baijia_navigation("requested", str(event.get("reason") or "other"))
        if self._baijia_agent_navigation is not None:
            # A page-script navigation overlapping the Agent's one-shot CDP
            # command cannot inherit the command's loader permit.
            self._baijia_agent_navigation.conflict = True
            self._baijia_renderer_request_gate = "agent_overlap"
            return
        reason = str(event.get("reason") or "")
        if reason not in {"scriptInitiated", "httpHeaderRefresh", "metaTagRefresh", "reload"}:
            self._baijia_renderer_request_gate = "reason"
            return
        if event.get("disposition") != "currentTab":
            self._baijia_renderer_request_gate = "disposition"
            return
        url = str(event.get("url") or "")
        if not self._baijia_bootstrap_editor_url(url):
            self._baijia_renderer_request_gate = "url"
            return
        if self._baijia_navigation_conflict:
            self._baijia_renderer_request_gate = "conflict"
            return
        if self._baijia_pending_redirect is not None:
            self._baijia_renderer_request_gate = "overlap"
            self._baijia_navigation_conflict = True
            self._baijia_pending_redirect = None
            return
        self._baijia_renderer_request_gate = "accepted"
        self._baijia_pending_redirect = _BaijiaBootstrapNavigation(
            url=url,
            requested_at=time.monotonic(),
            generation=self.human_generation,
            reason=reason,
        )

    def _note_baijia_navigation_started(self, event: Any) -> None:
        """Reject browser refresh even if an earlier script request was pending."""
        if not isinstance(event, dict) or event.get("frameId") != self._baijia_main_frame_id:
            return
        navigation_type = str(event.get("navigationType") or "")
        self._trace_baijia_navigation("started", navigation_type)
        self._baijia_last_start_type = navigation_type if navigation_type in {
            "differentDocument", "reload", "reloadBypassingCache",
        } else "other"
        pending = self._baijia_pending_redirect
        expected_type = "reload" if pending and pending.reason == "reload" else "differentDocument"
        loader_id = str(event.get("loaderId") or "")
        agent_nav = self._baijia_agent_navigation
        if agent_nav is not None:
            if agent_nav.start_seen:
                agent_nav.conflict = True
            else:
                agent_nav.start_seen = True
                agent_nav.start_loader_id = loader_id
                agent_nav.start_url = str(event.get("url") or "")
                agent_nav.start_type = navigation_type
                if not loader_id:
                    agent_nav.conflict = True
            return
        self._baijia_unbound_start_seen = True
        if pending and pending.started and pending.loader_id != loader_id:
            self._baijia_navigation_conflict = True
            self._baijia_pending_redirect = None
            return
        if (
            pending
            and navigation_type == expected_type
            and str(event.get("url") or "") == pending.url
            and pending.generation == self.human_generation
            and (pending.reason != "reload" or loader_id)
        ):
            pending.started = True
            pending.loader_id = loader_id
        else:
            self._baijia_pending_redirect = None

    def _note_baijia_document_request(self, event: Any) -> None:
        """Capture Document evidence for the pending main-frame navigation.

        Page and Network events may arrive in either order. Their loader IDs
        must still agree before a script reload can receive a permit.
        """
        if not isinstance(event, dict) or event.get("frameId") != self._baijia_main_frame_id:
            return
        if event.get("type") != "Document":
            return
        initiator = event.get("initiator") or {}
        initiator_type = str(initiator.get("type") or "") if isinstance(initiator, dict) else ""
        self._trace_baijia_navigation("document_request", initiator_type)
        if (initiator_type == "script" and self._baijia_bootstrap_redirects
                and not self._baijia_reload_source_logged):
            self._baijia_reload_source_logged = True
            self._trace_baijia_navigation(
                "reload_script_source", _baijia_script_source(initiator),
            )
        request_id = str(event.get("requestId") or "")
        if request_id and len(self._baijia_document_request_ids) < _BAIJIA_TRACE_MAX_EVENTS:
            self._baijia_document_request_ids.add(request_id)
        redirect = event.get("redirectResponse")
        if isinstance(redirect, dict):
            self._trace_baijia_navigation("document_redirect", _baijia_status_class(redirect.get("status")))
        self._baijia_last_network_initiator = (
            initiator_type if initiator_type in {"script", "other", "parser", "preload"} else "other"
        )
        request = event.get("request")
        agent_nav = self._baijia_agent_navigation
        if not isinstance(request, dict):
            if agent_nav is not None:
                agent_nav.conflict = True
            return
        if agent_nav is not None:
            if agent_nav.document_seen:
                agent_nav.conflict = True
            else:
                agent_nav.document_seen = True
                agent_nav.document_loader_id = str(event.get("loaderId") or "")
                agent_nav.document_request_id = str(event.get("requestId") or "")
                agent_nav.document_url = str(request.get("url") or "")
                if not agent_nav.document_loader_id or not agent_nav.document_request_id:
                    agent_nav.conflict = True
            return
        self._baijia_unbound_document_seen = True
        pending = self._baijia_pending_redirect
        if pending and pending.reason == "reload":
            next_loader = str(event.get("loaderId") or "")
            if pending.document_seen and pending.document_loader_id != next_loader:
                self._baijia_navigation_conflict = True
                self._baijia_pending_redirect = None
                return
            pending.document_seen = True
            pending.document_loader_id = next_loader
            pending.document_request_id = str(event.get("requestId") or "")
            pending.document_url = str(request.get("url") or "")
            pending.document_initiator = initiator_type
            pending.document_before_start = not pending.started

    def _note_baijia_within_document(self, event: Any) -> None:
        if isinstance(event, dict) and event.get("frameId") == self._baijia_main_frame_id:
            self._trace_baijia_navigation("within_document", "same_document")
            self._baijia_within_document = (
                str(event.get("url") or ""), time.monotonic(),
            )

    def _note_baijia_document_response(self, event: Any) -> None:
        if not isinstance(event, dict) or event.get("frameId") != self._baijia_main_frame_id:
            return
        if (event.get("type") in {"XHR", "Fetch"}
                and self._baijia_api_errors_logged < 4):
            response = event.get("response")
            status = response.get("status") if isinstance(response, dict) else None
            detail = (
                "401" if status == 401 else "403" if status == 403 else
                "429" if status == 429 else
                "other_4xx" if isinstance(status, (int, float)) and 400 <= status < 500 else
                "5xx" if isinstance(status, (int, float)) and 500 <= status < 600 else ""
            )
            if detail:
                self._baijia_api_errors_logged += 1
                self._trace_baijia_navigation("api_error", detail)
        if event.get("type") != "Document":
            return
        response = event.get("response")
        if isinstance(response, dict):
            self._trace_baijia_navigation("document_response", _baijia_status_class(response.get("status")))

    def _note_baijia_document_failed(self, event: Any) -> None:
        if not isinstance(event, dict) or str(event.get("requestId") or "") not in self._baijia_document_request_ids:
            return
        self._baijia_document_request_ids.discard(str(event.get("requestId")))
        category = (
            "cancelled" if event.get("canceled") is True else
            "blocked" if event.get("blockedReason") is not None else
            "network_or_other"
        )
        self._trace_baijia_navigation("document_failed", category)

    def _note_baijia_frame_navigated(self, event: Any) -> None:
        agent_nav = self._baijia_agent_navigation
        if not isinstance(event, dict):
            return
        frame = event.get("frame")
        if not isinstance(frame, dict) or frame.get("id") != self._baijia_main_frame_id:
            return
        self._trace_baijia_navigation("committed", "main_frame")
        if agent_nav is None:
            self._baijia_unbound_commit_seen = True
            return
        if agent_nav.commit_seen:
            agent_nav.conflict = True
        else:
            agent_nav.commit_seen = True
            agent_nav.committed_loader_id = str(frame.get("loaderId") or "")
            agent_nav.committed_url = str(frame.get("url") or "")
            if not agent_nav.committed_loader_id:
                agent_nav.conflict = True

    def _baijia_bootstrap_editor_url(self, url: str) -> bool:
        return (
            _editor_url_matches("baijiahao", url, self.account)
            and urlsplit(url).path == "/builder/rc/edit"
        )

    def _baijia_bootstrap_evidence(self, url: str) -> dict[str, bool]:
        pending = self._baijia_pending_redirect
        now = time.monotonic()
        return {
            "bootstrapActive": bool(self._baijia_bootstrap_started_at),
            "baselinePending": not self._baseline_ready,
            "humanClear": not self.session.human_intervened and not self.last_human_at,
            "checkpointClear": not self.session.checkpoint_requested and not self.session.checkpoint_confirmed,
            "finalPhaseClear": not self.final_phase_started,
            "bootstrapGenerationMatch": self.human_generation == self._baijia_bootstrap_generation,
            "requestPresent": pending is not None,
            "requestUrlMatch": bool(pending and pending.url == url),
            "requestGenerationMatch": bool(pending and pending.generation == self.human_generation),
            "startSeen": bool(pending and pending.started),
            "documentRequestSeen": bool(pending and pending.document_seen),
            "documentLoaderMatch": bool(
                pending and pending.loader_id and pending.document_loader_id
                and pending.loader_id == pending.document_loader_id
            ),
            "documentRequestIdPresent": bool(pending and pending.document_request_id),
            "requestIdEqualsLoader": bool(
                pending and pending.document_request_id and pending.loader_id
                and pending.document_request_id == pending.loader_id
            ),
            "documentUrlMatch": bool(pending and pending.document_url == pending.url),
            "documentScriptInitiated": bool(pending and pending.document_initiator == "script"),
            "documentBeforeStart": bool(pending and pending.document_before_start),
            "requestFresh": bool(
                pending and now - pending.requested_at <= _BAIJIA_BOOTSTRAP_REDIRECT_MATCH_S
            ),
            "withinBootstrapWindow": bool(
                self._baijia_bootstrap_started_at
                and now - self._baijia_bootstrap_started_at <= _BAIJIA_BOOTSTRAP_REDIRECT_WINDOW_S
            ),
            "underRedirectLimit": self._baijia_bootstrap_redirects < _BAIJIA_BOOTSTRAP_REDIRECT_MAX,
        }

    def _consume_baijia_bootstrap_redirect(self, url: str, evidence: dict[str, bool]) -> bool:
        pending = self._baijia_pending_redirect
        self._baijia_pending_redirect = None
        core = (
            "bootstrapActive", "baselinePending", "humanClear", "checkpointClear",
            "finalPhaseClear", "bootstrapGenerationMatch", "requestPresent",
            "requestUrlMatch", "requestGenerationMatch", "startSeen", "requestFresh",
        )
        if (
            self.platform_code != "baijiahao"
            or not self._baijia_bootstrap_editor_url(url)
            or not all(evidence[name] for name in core)
            or (pending and pending.reason == "reload" and not all(
                evidence[name] for name in (
                    "documentRequestSeen", "documentLoaderMatch",
                    "documentRequestIdPresent", "documentUrlMatch",
                    "documentScriptInitiated",
                )
            ))
        ):
            return False
        if not evidence["withinBootstrapWindow"] or not evidence["underRedirectLimit"]:
            self._baijia_bootstrap_limit_hit = True
            return True
        self._baijia_bootstrap_redirects += 1
        return True

    def _baijia_navigation_evidence_ready(self, evidence: dict[str, bool]) -> bool:
        if self._baijia_navigation_conflict:
            return False
        pending = self._baijia_pending_redirect
        if not pending or not evidence["startSeen"]:
            return False
        if pending.reason != "reload":
            return True
        return all(evidence[name] for name in (
            "documentRequestSeen", "documentLoaderMatch", "documentRequestIdPresent",
            "documentUrlMatch", "documentScriptInitiated",
        ))

    def _baijia_navigation_failure_gate(
        self, evidence: dict[str, bool], same_editor_path: bool,
        pending: _BaijiaBootstrapNavigation | None,
    ) -> str:
        if not same_editor_path:
            return "sameEditorPath"
        core = (
            "bootstrapActive", "baselinePending", "humanClear", "checkpointClear",
            "finalPhaseClear", "bootstrapGenerationMatch", "requestPresent",
            "requestUrlMatch", "requestGenerationMatch", "startSeen",
        )
        document = (
            "documentRequestSeen", "documentLoaderMatch", "documentRequestIdPresent",
            "documentUrlMatch", "documentScriptInitiated",
        ) if pending and pending.reason == "reload" else ()
        for name in (*core, *document, "requestFresh", "withinBootstrapWindow", "underRedirectLimit"):
            if not evidence[name]:
                return name
        return "other"

    def _finish_baijia_bootstrap_navigation(
        self, url: str, revision: int, *, forced_gate: str = "",
    ) -> None:
        pending = self._baijia_pending_redirect
        same_editor_path = self._baijia_bootstrap_editor_url(url)
        evidence = self._baijia_bootstrap_evidence(url)
        failure_gate = forced_gate or self._baijia_navigation_failure_gate(
            evidence, same_editor_path, pending,
        )
        allowed = False if forced_gate else self._consume_baijia_bootstrap_redirect(url, evidence)
        if forced_gate:
            self._baijia_pending_redirect = None
        ordinal = max(0, revision - self._baijia_bootstrap_revision)
        payload: dict[str, Any] = {
            "cdpAttached": self._baijia_cdp is not None,
            "requestReason": pending.reason if pending else "none",
            "navigationType": self._baijia_last_start_type,
            "networkInitiator": self._baijia_last_network_initiator,
            "sameEditorPath": same_editor_path,
            "allowed": allowed and not self._baijia_bootstrap_limit_hit,
            "redirectCount": self._baijia_bootstrap_redirects,
            "limitHit": self._baijia_bootstrap_limit_hit,
            "navigationOrdinal": (
                "first" if ordinal == 1 else "second" if ordinal == 2
                else "third_or_later" if ordinal > 2 else "none"
            ),
            "agentNavigationOutcome": self._baijia_agent_navigation_outcome,
            "rendererRequestGate": self._baijia_renderer_request_gate,
            "unboundStartSeen": self._baijia_unbound_start_seen,
            "unboundDocumentSeen": self._baijia_unbound_document_seen,
            "unboundCommitSeen": self._baijia_unbound_commit_seen,
            **evidence,
        }
        if not allowed and self._baijia_first_rejected_gate == "none":
            self._baijia_first_rejected_gate = failure_gate
            self._baijia_rejection_event.set()
            self.session.observe(
                "PreflightAgent", "bootstrap_first_rejected_navigation",
                {**payload, "firstRejectedGate": self._baijia_first_rejected_gate},
            )
        self.session.observe(
            "PreflightAgent", "bootstrap_navigation_diagnostic",
            {
                **payload,
                "firstRejectedGate": self._baijia_first_rejected_gate,
                "firstHumanEventType": self._baijia_first_human_event_type,
            },
        )
        self._baijia_last_start_type = "none"
        self._baijia_last_network_initiator = "none"
        self._reset_baijia_unbound_navigation_diagnostic()
        if allowed:
            if not self._baijia_bootstrap_limit_hit:
                epoch = self._next_baseline_capture_epoch()
                self._track_background(self._capture_navigation_baseline(revision, epoch))
            return
        self.note_human_activity({"type": "navigation", "page": "primary"})

    async def _resolve_baijia_bootstrap_navigation(self, url: str, revision: int) -> None:
        """Wait briefly for CDP evidence without allowing any Agent form write."""
        deadline = time.monotonic() + _BAIJIA_BOOTSTRAP_EVIDENCE_WAIT_S
        while not self.session.closed and self._baijia_bootstrap_started_at:
            # Playwright emits framenavigated for history.pushState/replaceState.
            # CDP reports that event as navigatedWithinDocument, sometimes
            # *after* Playwright's callback. It is not a document refresh: the
            # original loader remains in place. Prove all three facts before
            # accepting this editor route; a real reload still needs its own
            # renderer request and Document evidence below.
            within = self._baijia_within_document
            if (
                within is not None and within[0] == url
                and time.monotonic() - within[1] <= _BAIJIA_BOOTSTRAP_EVIDENCE_WAIT_S
                and self._baijia_bootstrap_editor_url(url)
                and self._baijia_agent_document_loader_id
                and self._baijia_pending_redirect is None
                and not self._baijia_navigation_conflict
                and not any((self._baijia_unbound_start_seen,
                             self._baijia_unbound_document_seen,
                             self._baijia_unbound_commit_seen))
                and not self.session.human_intervened and not self.last_human_at
                and self.human_generation == self._baijia_bootstrap_generation
                and not self._baseline_ready
                and not self.session.checkpoint_requested
                and not self.session.checkpoint_confirmed
                and not self.final_phase_started
                and self._baijia_bootstrap_redirects < _BAIJIA_BOOTSTRAP_REDIRECT_MAX
                and self._baijia_cdp is not None
            ):
                try:
                    tree = await self._baijia_cdp.send("Page.getFrameTree")
                    frame = (tree.get("frameTree") or {}).get("frame") or {}
                    if (
                        frame.get("id") == self._baijia_main_frame_id
                        and frame.get("loaderId") == self._baijia_agent_document_loader_id
                        and frame.get("url") == url
                        and not any((self._baijia_unbound_start_seen,
                                     self._baijia_unbound_document_seen,
                                     self._baijia_unbound_commit_seen))
                    ):
                        self._baijia_within_document = None
                        self._baijia_bootstrap_redirects += 1
                        self.session.observe(
                            "PreflightAgent", "bootstrap_same_document_navigation",
                            {"allowed": True, "loaderMatch": True,
                             "redirectCount": self._baijia_bootstrap_redirects},
                        )
                        epoch = self._next_baseline_capture_epoch()
                        self._track_background(self._capture_navigation_baseline(revision, epoch))
                        return
                except Exception:  # noqa: BLE001 fail closed when CDP is unavailable
                    pass
            evidence = self._baijia_bootstrap_evidence(url)
            same_editor_path = self._baijia_bootstrap_editor_url(url)
            if (
                self._baijia_navigation_conflict
                or not same_editor_path
                or not evidence["humanClear"]
                or not evidence["checkpointClear"]
                or not evidence["finalPhaseClear"]
                or self._baijia_navigation_evidence_ready(evidence)
                or time.monotonic() >= deadline
            ):
                self._finish_baijia_bootstrap_navigation(
                    url, revision,
                    forced_gate="navigationOverlap" if self._baijia_navigation_conflict else "",
                )
                return
            await asyncio.sleep(0.01)

    async def wait_for_baijia_navigation_resolution(self) -> None:
        task = self._baijia_navigation_resolution_task
        if task is not None and task is not asyncio.current_task():
            await asyncio.shield(task)

    def _baijia_agent_navigation_evidence(
        self, navigation: _BaijiaAgentNavigation,
    ) -> dict[str, bool]:
        loader = navigation.response_loader_id
        return {
            "responseLoaderPresent": bool(loader),
            "responseFrameMatch": navigation.response_frame_id == self._baijia_main_frame_id,
            "startSeen": navigation.start_seen,
            "startLoaderMatch": bool(loader and navigation.start_loader_id == loader),
            "startUrlMatch": navigation.start_url == navigation.url,
            "startTypeMatch": navigation.start_type == "differentDocument",
            "documentSeen": navigation.document_seen,
            "documentLoaderMatch": bool(loader and navigation.document_loader_id == loader),
            "documentRequestIdPresent": bool(navigation.document_request_id),
            "documentUrlMatch": navigation.document_url == navigation.url,
            "commitSeen": navigation.commit_seen,
            "commitLoaderMatch": bool(loader and navigation.committed_loader_id == loader),
            "commitUrlMatch": navigation.committed_url == navigation.url,
            "currentFrameMatch": navigation.current_frame_id == self._baijia_main_frame_id,
            "currentLoaderMatch": bool(loader and navigation.current_loader_id == loader),
            "currentUrlMatch": navigation.current_url == navigation.url,
            "playwrightCommitSeen": navigation.playwright_count == 1,
            "playwrightUrlMatch": navigation.playwright_url_match,
            "humanClear": (
                self.human_generation == navigation.generation
                and not self.session.human_intervened and not self.last_human_at
            ),
            "baselinePending": not self._baseline_ready,
            "checkpointClear": not self.session.checkpoint_requested and not self.session.checkpoint_confirmed,
            "finalPhaseClear": not self.final_phase_started,
            "withinBootstrapWindow": bool(
                self._baijia_bootstrap_started_at
                and time.monotonic() - self._baijia_bootstrap_started_at
                <= _BAIJIA_BOOTSTRAP_REDIRECT_WINDOW_S
            ),
            "underRedirectLimit": self._baijia_bootstrap_redirects <= _BAIJIA_BOOTSTRAP_REDIRECT_MAX,
            "conflictClear": not navigation.conflict,
        }

    async def desktop_baijia_navigate_editor(self, url: str) -> None:
        """Navigate one fixed editor document with a CDP loader-bound Agent permit.

        Keep the writer token until both CDP and Playwright have observed this
        document. A late Playwright callback can then never borrow the permit
        after the Agent write ends.
        """
        if (
            self.platform_code != "baijiahao" or url != _BAIJIA_FIXED_EDITOR_URL
            or self._baijia_cdp is None or not self._baijia_main_frame_id
            or not self._baijia_bootstrap_started_at or self._baseline_ready
            or self.session.checkpoint_requested or self.session.checkpoint_confirmed
            or self.final_phase_started or self.last_human_at or self.session.human_intervened
            or self.human_generation != self._baijia_bootstrap_generation
            or self._baijia_agent_navigation is not None
            or self._baijia_bootstrap_redirects >= _BAIJIA_BOOTSTRAP_REDIRECT_MAX
            or time.monotonic() - self._baijia_bootstrap_started_at
            > _BAIJIA_BOOTSTRAP_REDIRECT_WINDOW_S
        ):
            raise DesktopPublishFailure(
                "desktop_baseline_not_ready", "百家号编辑器导航凭证不可用，任务已停止",
                "navigation_bootstrap",
            )
        await self.before_write("goto", (url,), self.page)
        allowed = False
        try:
            if (
                self.human_generation != self._baijia_bootstrap_generation
                or self._baseline_ready or self.session.checkpoint_requested
                or self.session.checkpoint_confirmed or self.final_phase_started
                or self.last_human_at or self.session.human_intervened
            ):
                raise DesktopPublishFailure(
                    "desktop_baseline_not_ready", "百家号编辑器导航期间安全状态已变化，任务已停止",
                    "navigation_bootstrap",
                )
            navigation = _BaijiaAgentNavigation(
                url=url, issued_at=time.monotonic(), generation=self.human_generation,
            )
            self._baijia_agent_navigation = navigation
            self._trace_baijia_navigation("agent_navigate", "issued")
            self._baijia_agent_navigation_outcome = "pending"
            self._baijia_bootstrap_redirects += 1
            try:
                response = await asyncio.wait_for(
                    self._baijia_cdp.send("Page.navigate", {"url": url}),
                    timeout=_BAIJIA_AGENT_NAVIGATION_WAIT_S,
                )
                if isinstance(response, dict) and not response.get("errorText"):
                    navigation.response_frame_id = str(response.get("frameId") or "")
                    navigation.response_loader_id = str(response.get("loaderId") or "")
                deadline = navigation.issued_at + _BAIJIA_AGENT_NAVIGATION_WAIT_S
                while (
                    navigation.response_loader_id
                    and navigation.response_frame_id == self._baijia_main_frame_id
                    and time.monotonic() < deadline and not navigation.conflict
                ):
                    evidence = self._baijia_agent_navigation_evidence(navigation)
                    if all(value for key, value in evidence.items() if not key.startswith("current")):
                        # The Playwright callback has no loader ID. Read the
                        # authoritative current CDP frame after it arrives so
                        # a later browser-chrome refresh cannot borrow the
                        # Agent document's earlier commit.
                        tree = await asyncio.wait_for(
                            self._baijia_cdp.send("Page.getFrameTree"),
                            timeout=max(0.001, deadline - time.monotonic()),
                        )
                        frame = (tree.get("frameTree") or {}).get("frame") or {}
                        if isinstance(frame, dict):
                            navigation.current_frame_id = str(frame.get("id") or "")
                            navigation.current_loader_id = str(frame.get("loaderId") or "")
                            navigation.current_url = str(frame.get("url") or "")
                        allowed = all(self._baijia_agent_navigation_evidence(navigation).values())
                        break
                    if not all(evidence[name] for name in (
                        "humanClear", "baselinePending", "checkpointClear",
                        "finalPhaseClear", "withinBootstrapWindow", "conflictClear",
                    )):
                        break
                    await asyncio.sleep(0.01)
            except Exception:  # noqa: BLE001 fail closed on CDP errors
                pass
            evidence = self._baijia_agent_navigation_evidence(navigation)
            allowed = allowed and all(evidence.values())
            self._baijia_agent_navigation_outcome = "allowed" if allowed else "denied"
            if allowed:
                self._baijia_agent_document_loader_id = navigation.response_loader_id
            failure_gate = next((key for key, value in evidence.items() if not value), "none")
            self.session.observe(
                "PreflightAgent", "bootstrap_agent_navigation_diagnostic",
                {**evidence, "allowed": allowed, "failureGate": failure_gate},
            )
            if not allowed:
                raise DesktopPublishFailure(
                    "desktop_baseline_not_ready", "百家号编辑器导航凭证不完整，任务已停止",
                    "navigation_bootstrap",
                )
        finally:
            self._baijia_agent_navigation = None
            self._reset_baijia_unbound_navigation_diagnostic()
            await self.after_write()

    async def install(self) -> None:
        if self.platform_code == "baijiahao":
            self._baijia_author_observer = BaijiaAuthorObserver(self.page)

        def note_activity(payload: dict[str, Any]) -> None:
            self.note_human_activity(payload)

        async def human_activity(source: Any, payload: Any = None) -> None:
            if self.session.closed:
                return
            activity = payload if isinstance(payload, dict) else {}
            if activity.get("type") == "manual_submit_requested":
                if (
                    not isinstance(source, dict)
                    or source.get("page") is not self.page
                    or not secrets.compare_digest(
                        str(activity.get("guardNonce") or ""), self._human_guard_nonce
                    )
                ):
                    return
                activity = {key: value for key, value in activity.items() if key != "guardNonce"}
            note_activity(activity)

        def page_is_closed(candidate: Any) -> bool:
            try:
                return bool(candidate.is_closed())
            except Exception:  # noqa: BLE001 browser is closing
                return False

        def attach_page(candidate: Any) -> None:
            """Observe every page in the task context, including popups.

            The publisher currently operates the primary page only. A popup
            therefore never inherits an Agent final-submit permit, but it must
            inherit the human-input guard and navigation/close detection so a
            person cannot continue the task through an unobserved tab.
            """
            page_id = id(candidate)
            if page_id in self._guarded_page_ids:
                return
            self._guarded_page_ids.add(page_id)
            if candidate is not self.page and not page_is_closed(candidate):
                # The fixed desktop publishers do not use popups. Treat every
                # additional tab as human control immediately, including tabs
                # created from browser chrome while a primary-page action is
                # finishing. Future popup support must introduce an explicit,
                # URL-bound one-shot permit instead of sharing this exemption.
                note_activity({"type": "page_created", "page": "popup"})

            def navigated(frame: Any) -> None:
                # A top-level navigation outside a gated atomic action includes
                # address-bar navigation, history controls, and page initiated
                # redirects after a human click. Treat it as human control even
                # if the old document could not deliver a DOM event.
                if self.session.closed:
                    return
                try:
                    if frame != candidate.main_frame or str(frame.url or "") == "about:blank":
                        return
                    if candidate is self.page:
                        self._navigation_revision += 1
                        revision = self._navigation_revision
                        self._trace_baijia_navigation("playwright_commit", "main_frame")
                    else:
                        revision = -1
                    if candidate is self.page and self.agent_writing:
                        agent_nav = self._baijia_agent_navigation
                        if (
                            self.platform_code == "baijiahao"
                            and self._baijia_bootstrap_started_at
                            and self._current_action_name == "goto"
                            and agent_nav is None
                        ):
                            # The one-shot Agent document has already been
                            # consumed. A second navigation during cleanup is
                            # still an interruption, not an Agent write.
                            note_activity({"type": "navigation", "page": "primary"})
                            return
                        if agent_nav is not None:
                            agent_nav.playwright_count += 1
                            agent_nav.playwright_url_match = str(frame.url or "") == agent_nav.url
                            if agent_nav.playwright_count != 1 or not agent_nav.playwright_url_match:
                                agent_nav.conflict = True
                        # The guarded browser primitive awaits its navigation;
                        # after_write captures the final URL synchronously.
                        if self.platform_code == "eastmoney" and self.final_phase_started:
                            # Consume a renderer permit that lands inside the
                            # guarded click as well; it must not authorize a
                            # later unrelated navigation to the same route.
                            self._consume_eastmoney_post_submit_navigation(str(frame.url or ""))
                        self._baijia_pending_redirect = None
                        self._baijia_last_start_type = "none"
                        self._baijia_last_network_initiator = "none"
                        return
                    if candidate is self.page and self._baijia_bootstrap_started_at:
                        resolution = self._baijia_navigation_resolution_task
                        if resolution is not None and not resolution.done():
                            # A second document arrived before the first was
                            # proven. Neither inherits the first one's permit.
                            resolution.cancel()
                            self._baijia_navigation_resolution_task = None
                            self._finish_baijia_bootstrap_navigation(
                                str(frame.url or ""), revision,
                                forced_gate="navigationOverlap",
                            )
                            return
                        self._baijia_navigation_resolution_task = self._track_background(
                            self._resolve_baijia_bootstrap_navigation(
                                str(frame.url or ""), revision,
                            )
                        )
                        return
                    if candidate is self.page and self.final_phase_started and self.platform_code == "eastmoney":
                        if self._consume_eastmoney_post_submit_navigation(str(frame.url or "")):
                            # This is the same tab's renderer-initiated route
                            # after the one checked final action. Keep observing
                            # the bound API response; the management list alone
                            # is never a success receipt or an editor baseline.
                            return
                        note_activity({"type": "navigation", "page": "primary"})
                        return
                    if candidate is self.page and time.monotonic() - self.last_agent_write_at <= 1.5:
                        # A platform redirect can land just after goto returns.
                        # Bind the delayed capture to this exact navigation so
                        # it can never overwrite a newer page or human state.
                        epoch = self._next_baseline_capture_epoch()
                        self._track_background(
                            self._capture_navigation_baseline(revision, epoch)
                        )
                        return
                    note_activity(
                        {
                            "type": "navigation",
                            "page": "primary" if candidate is self.page else "popup",
                        }
                    )
                except Exception:  # noqa: BLE001 browser is already closing
                    return

            def closed() -> None:
                if not self.session.closed and not self.agent_closing:
                    note_activity(
                        {
                            "type": "page_closed",
                            "page": "primary" if candidate is self.page else "popup",
                        }
                    )

            candidate.on("framenavigated", navigated)
            candidate.on("close", closed)

        # Bind and inject at BrowserContext scope. Page-level installation
        # misses window.open/new-tab documents and would let a popup bypass
        # both human pre-emption and the final-submit interception guard.
        # The guard script is injected into every frame. A Playwright frame
        # selector is not valid DOM CSS inside the frame, so use its inner
        # fixed selector there while the final verifier keeps the full path.
        final_selectors = _dom_final_selector_rules(self.platform_code)
        human_script = (
            _HUMAN_SCRIPT.replace("__FINAL_SELECTORS__", json.dumps(final_selectors))
            .replace("__DRY_RUN__", "true" if self.session.request.opts.dry_run else "false")
            .replace("__GESTURE_MAX_MS__", str(_FINAL_GESTURE_MAX_MS))
            .replace("__POINT_TOLERANCE__", str(_EXPECTED_POINT_TOLERANCE_PX))
            .replace("__HUMAN_GUARD_NONCE__", self._human_guard_nonce)
        )
        self.context.on("page", attach_page)
        # Register the interception script before the binding. If a tab is
        # created in the tiny interval between these awaits, its final controls
        # are still blocked and the page-created listener already revokes the
        # primary writer; expose_binding then becomes available context-wide.
        await self.context.add_init_script(human_script)
        await self.context.expose_binding("__geoHumanActivity", human_activity)

        existing_pages = [
            candidate
            for candidate in list(getattr(self.context, "pages", ()) or ())
            if not page_is_closed(candidate)
        ]
        for candidate in existing_pages:
            attach_page(candidate)
            # add_init_script is not retroactive for an already loaded
            # document. Execute the exact same idempotent guard immediately.
            try:
                await candidate.evaluate(human_script)
            except Exception as exc:
                raise DesktopPublishFailure(
                    "desktop_guard_install_failed",
                    "无法在发布页面安装人工介入保护，任务已停止",
                    "guard_install",
                ) from exc
        if any(candidate is not self.page for candidate in existing_pages):
            raise DesktopPublishFailure(
                "desktop_unexpected_tab",
                "检测到额外浏览器标签页，关闭后再重新执行任务",
                "guard_install",
            )
        attach_page(self.page)
        if self.platform_code == "baijiahao":
            cdp = None
            try:
                cdp = await self.context.new_cdp_session(self.page)
                await cdp.send("Page.enable")
                await cdp.send("Network.enable")
                tree = await cdp.send("Page.getFrameTree")
                frame_id = str((tree.get("frameTree") or {}).get("frame", {}).get("id") or "")
                if frame_id:
                    self._baijia_main_frame_id = frame_id
                    self._baijia_cdp = cdp
                    cdp.on("Page.frameRequestedNavigation", self._note_baijia_renderer_navigation)
                    cdp.on("Page.frameStartedNavigating", self._note_baijia_navigation_started)
                    cdp.on("Page.frameNavigated", self._note_baijia_frame_navigated)
                    cdp.on("Page.navigatedWithinDocument", self._note_baijia_within_document)
                    cdp.on("Network.requestWillBeSent", self._note_baijia_document_request)
                    cdp.on("Network.responseReceived", self._note_baijia_document_response)
                    cdp.on("Network.loadingFailed", self._note_baijia_document_failed)
                else:
                    await cdp.detach()
            except Exception:
                # CDP is optional evidence. Without it every delayed
                # navigation retains the existing fail-closed human pause.
                self._baijia_main_frame_id = ""
                self._baijia_cdp = None
                if cdp is not None:
                    try:
                        await cdp.detach()
                    except Exception:  # noqa: BLE001 browser may already have closed
                        pass
        elif self.platform_code == "eastmoney":
            cdp = None
            try:
                cdp = await self.context.new_cdp_session(self.page)
                await cdp.send("Page.enable")
                tree = await cdp.send("Page.getFrameTree")
                frame_id = str((tree.get("frameTree") or {}).get("frame", {}).get("id") or "")
                if frame_id:
                    self._eastmoney_main_frame_id = frame_id
                    self._eastmoney_cdp = cdp
                    cdp.on("Page.frameRequestedNavigation", self._note_eastmoney_post_submit_navigation)
                    cdp.on("Page.frameStartedNavigating", self._note_eastmoney_navigation_started)
                else:
                    await cdp.detach()
            except Exception:
                # Without a matching renderer event, a late route remains an
                # interruption. No URL or request body is persisted.
                self._eastmoney_main_frame_id = ""
                self._eastmoney_cdp = None
                if cdp is not None:
                    try:
                        await cdp.detach()
                    except Exception:  # noqa: BLE001 browser may already have closed
                        pass
        # about:blank has an opaque origin in Chromium. Reading local/session
        # storage here raises SecurityError for every account bundle containing
        # storage keys. The platform baseline is established after the first
        # guarded navigation instead.

    def note_human_activity(self, payload: dict[str, Any] | None = None) -> None:
        """Record trusted input and pause only for disruptive browser changes.

        Keyboard editing generates both keydown and input events. The local
        generation must advance for every one of them so final-submit safety
        remains strict, but ordinary input runs in parallel with Agent writes.
        Navigation, extra tabs and page closure still revoke writes because
        they invalidate the page/account identity assumed by the publisher.
        """
        if self.session.closed or self._closed:
            return
        activity = payload or {}
        event_type = str(activity.get("type") or "")
        manual_submit = event_type == "manual_submit_requested"
        current_budget = _agent_event_budget(self._current_action_name)
        recent_budget = _agent_event_budget(self._last_agent_action_name)
        if (
            event_type
            and (
                (
                    self.agent_writing
                    and event_type in current_budget
                    and not self._current_final_write
                )
                or (
                    event_type in recent_budget
                    and not self._last_agent_action_final
                    and time.monotonic() - self.last_agent_write_at <= 0.05
                )
            )
        ):
            # Framework-level label activation and controlled components can
            # emit an additional trusted click/input/change after the exact JS
            # event budget has already been consumed. The binding still runs
            # inside the same gated primitive (or its 50 ms browser tail), so
            # it belongs to the non-preemptible Agent action rather than to a
            # person. Final-submit actions deliberately never use this grace:
            # their one-shot permit remains exact and fail-closed.
            return
        disruptive = event_type in {"navigation", "page_created", "page_closed"}
        pause_active = bool(self.last_human_at) or self.session.control_mode in {
            "human_active",
            "resume_validating",
            "paused",
        }
        now = time.monotonic()
        should_emit = (
            disruptive and self.session.control_mode != "human_active"
            or now - self.last_human_event_at >= _HUMAN_EVENT_SYNC_INTERVAL_S
        )
        if (
            self.platform_code == "baijiahao"
            and self._baijia_bootstrap_started_at
            and self._baijia_first_human_event_type == "none"
        ):
            fixed_type = event_type if event_type in _BAIJIA_ACTIVITY_TYPES else "other"
            page_kind = str(activity.get("page") or "")
            if page_kind not in {"primary", "popup"}:
                page_kind = "none"
            self._baijia_first_human_event_type = fixed_type
            self.session.observe(
                "PreflightAgent", "bootstrap_first_human_activity",
                {
                    "eventType": fixed_type,
                    "page": page_kind,
                    "duringAgentWrite": self.agent_writing,
                    "pendingRendererRequest": self._baijia_pending_redirect is not None,
                    "cdpAttached": self._baijia_cdp is not None,
                },
            )
        self.last_human_observed_at = now
        reported_generation = int(activity.get("generation") or 0)
        self.human_generation = max(self.human_generation + 1, reported_generation)
        self.session.human_intervened = True
        if manual_submit:
            target_token = str(activity.get("targetToken") or "").strip()
            if not re.fullmatch(r"[A-Za-z0-9-]{8,80}", target_token):
                target_token = ""
            if self.session.human_control_mode == "manual_final" and (
                self.session.control_mode != "manual_final_waiting"
                or not target_token
                or str(activity.get("sourceEvent") or "")
                not in {"pointerdown", "touchstart", "keydown", "click"}
            ):
                # A click before the form is ready cannot authorize a later
                # submit. The capture guard still blocks its native action.
                return
            self.session.manual_submit_requested = True
            self.session.manual_submit_target_token = target_token
            self.session.manual_submit_event.set()
            self.last_human_event_at = now
            self.session.observe(
                "PublishCoordinator",
                "manual_submit_requested",
                {
                    "sourceEvent": str(activity.get("sourceEvent") or "")[:20],
                    "targetBound": bool(target_token),
                },
            )
            return
        if self.session.human_control_mode == "pause" or disruptive or pause_active:
            self.last_human_at = now
            self._activity_event.set()
            self._ensure_human_recovery_task()
            if should_emit:
                self.last_human_event_at = now
                self.session.emit(
                    "PublishCoordinator",
                    "human_activity",
                    "human_active",
                    "检测到页面身份变化，Agent 已暂停"
                    if disruptive
                    else "检测到人工操作，Agent 已暂停",
                    self.session.progress_percent,
                    activity,
                )
            return
        if should_emit:
            self.last_human_event_at = now
            self.session.observe(
                self.session.current_agent,
                "human_activity",
                activity,
            )

    def _ensure_human_recovery_task(self) -> None:
        """Start one idle/recovery watcher for the current human-control run.

        Browser publishers legitimately spend tens of seconds polling read-only
        state (for example, waiting for a draft counter).  Recovery therefore
        cannot depend on the publisher eventually attempting another write.
        The watcher shares the same writer lock as ``before_write`` so page
        validation and the next Agent mutation can never overlap.
        """
        current = self._human_recovery_task
        if current is not None and not current.done():
            return
        try:
            loop = asyncio.get_running_loop()
        except RuntimeError:
            # Some pure state-machine tests call note_human_activity without an
            # event loop. Production bindings always execute on the sidecar
            # loop, where the watcher is created normally.
            return
        task = loop.create_task(
            self._watch_human_idle_recovery(),
            name=f"desktop-human-recovery-{self.session.session_id}",
        )
        self._human_recovery_task = task
        self._background_tasks.add(task)

        def finished(completed: asyncio.Task[Any]) -> None:
            self._background_tasks.discard(completed)
            if self._human_recovery_task is completed:
                self._human_recovery_task = None

        task.add_done_callback(finished)

    async def _watch_human_idle_recovery(self) -> None:
        """Recover Agent control after 15 quiet seconds, even during reads."""
        while not self.session.closed and self.last_human_at:
            if self._explicit_pause:
                self._activity_event.clear()
                if not self._explicit_pause:
                    continue
                await self._activity_event.wait()
                continue

            generation = self.human_generation
            remaining = 15.0 - (time.monotonic() - self.last_human_at)
            if remaining > 0:
                await asyncio.sleep(min(remaining, 0.5))
                continue

            blocked = False
            await self._write_lock.acquire()
            try:
                # A writer may have completed recovery while this watcher was
                # queued, or a newer input may have restarted the quiet window.
                if not self.last_human_at:
                    return
                if (
                    self._explicit_pause
                    or generation != self.human_generation
                    or time.monotonic() - self.last_human_at < 15.0
                ):
                    continue
                self.session.emit(
                    "PreflightAgent",
                    "resume_validating",
                    "resume_validating",
                    "人工操作结束，正在校验页面、账号和编辑器状态",
                    self.session.progress_percent,
                )
                try:
                    await self.validate_page()
                except Exception as exc:
                    # If another trusted input arrived during validation, its
                    # fresh quiet window wins; do not publish a stale blocked
                    # result for the older generation.
                    if generation != self.human_generation:
                        continue
                    self.session.emit(
                        "PreflightAgent",
                        "resume_blocked",
                        "paused",
                        str(exc) or "恢复校验失败，请人工处理",
                        self.session.progress_percent,
                    )
                    blocked = True
                else:
                    if generation != self.human_generation:
                        continue
                    self.last_human_at = 0.0
                    await self._capture_baseline(capture_phase="resume")
                    if self.last_human_at or generation != self.human_generation:
                        continue
                    self.session.emit(
                        self.session.current_agent,
                        "agent_resumed",
                        "agent",
                        "页面状态校验通过，Agent 已恢复",
                        self.session.progress_percent,
                    )
                    return
            finally:
                self._write_lock.release()

            if blocked:
                # A failed recovery remains fail-closed. Only a new trusted
                # input (after the person fixes the page) starts another quiet
                # window; no automatic validation loop runs against bad state.
                self._activity_event.clear()
                if generation != self.human_generation:
                    continue
                await self._activity_event.wait()

    def _track_background(self, awaitable: Any) -> asyncio.Task[Any]:
        task = asyncio.create_task(awaitable)
        self._background_tasks.add(task)
        task.add_done_callback(self._background_tasks.discard)
        return task

    async def close(self) -> None:
        self._closed = True
        self.end_bootstrap_navigation()
        tasks = tuple(self._background_tasks)
        self._background_tasks.clear()
        for task in tasks:
            task.cancel()
        if tasks:
            await asyncio.gather(*tasks, return_exceptions=True)
        if self._baijia_cdp is not None:
            try:
                await self._baijia_cdp.detach()
            except Exception:  # noqa: BLE001 browser may already have closed
                pass
            self._baijia_cdp = None
        if self._eastmoney_cdp is not None:
            try:
                await self._eastmoney_cdp.detach()
            except Exception:  # noqa: BLE001 browser may already have closed
                pass
            self._eastmoney_cdp = None

    async def before_write(
        self,
        action_name: str = "",
        action_args: tuple[Any, ...] = (),
        browser_target: Any = None,
    ) -> None:
        await self._write_lock.acquire()
        owns_lock = True
        try:
            await self.wait_for_baijia_navigation_resolution()
            if self._baijia_bootstrap_limit_hit:
                await self.validate_page()
            while self.final_submit_armed and self.human_generation != self._final_arm_generation:
                self.final_submit_armed = False
                callback = self.session.final_reauthorize
                if callback is None:
                    raise RuntimeError("最终提交授权后检测到人工操作，已阻止本次提交")
                # A post-countdown human event invalidates the whole decision,
                # not just this primitive. Re-run 15s quiet, page/account/SHA
                # validation, fingerprint, checkpoint and countdown before the
                # publisher may continue. Release the writer token because the
                # reauthorization path performs its own gated validation.
                self._write_lock.release()
                owns_lock = False
                await callback()
                await self._write_lock.acquire()
                owns_lock = True
            while self._explicit_pause:
                self._activity_event.clear()
                await self._activity_event.wait()
            while self.last_human_at:
                remaining = 15.0 - (time.monotonic() - self.last_human_at)
                if remaining > 0:
                    await asyncio.sleep(min(remaining, 0.5))
                    continue
                self.session.emit(
                    "PreflightAgent",
                    "resume_validating",
                    "resume_validating",
                    "人工操作结束，正在校验页面、账号和编辑器状态",
                    self.session.progress_percent,
                )
                try:
                    await self.validate_page()
                except Exception as exc:
                    self.session.emit(
                        "PreflightAgent",
                        "resume_blocked",
                        "paused",
                        str(exc) or "恢复校验失败，请人工处理",
                        self.session.progress_percent,
                    )
                    self._activity_event.clear()
                    await self._activity_event.wait()
                    continue
                self.last_human_at = 0.0
                await self._capture_baseline(capture_phase="resume")
                self.session.emit(
                    self.session.current_agent,
                    "agent_resumed",
                    "agent",
                    "页面状态校验通过，Agent 已恢复",
                    self.session.progress_percent,
                )
            if action_name == "set_input_files":
                _validate_local_assets(list(self.session.asset_manifest), self.session.request.article)
            if action_name == "move" and len(action_args) >= 2:
                try:
                    self._agent_pointer = (float(action_args[0]), float(action_args[1]))
                except (TypeError, ValueError):
                    self._agent_pointer = None
            self.agent_writing = True
            self._current_final_write = self.final_submit_armed
            self._current_action_name = action_name
            self.final_submit_armed = False
            self.last_agent_write_at = time.monotonic()
            if self._current_final_write and not self.final_phase_started:
                # Persist the guarded final phase across a platform navigation
                # caused by the primary submit control. Otherwise a new
                # confirmation document could reset the generic 确认/确定 guard
                # during the gap before the continuation action.
                await self.context.add_init_script(_FINAL_PHASE_SCRIPT)
                for candidate in list(getattr(self.context, "pages", ()) or ()):
                    try:
                        await candidate.evaluate(_FINAL_PHASE_SCRIPT)
                    except Exception as exc:
                        try:
                            closed = candidate.is_closed()
                        except Exception:  # noqa: BLE001 browser is closing
                            closed = False
                        if not closed:
                            raise RuntimeError(
                                "无法在全部发布页面启用最终提交保护，已阻止本次提交"
                            ) from exc
                self.final_phase_started = True
            try:
                expected_target = self._pending_target_selector
                if self._current_final_write and self._manual_final_target_selector:
                    expected_target = self._manual_final_target_selector
                    evaluator = getattr(browser_target, "evaluate", None)
                    if callable(evaluator) and _browser_target_selector(browser_target):
                        try:
                            matches_manual_target = await evaluator(
                                "(element, selector) => element.matches(selector)",
                                expected_target,
                            )
                        except Exception as exc:
                            raise RuntimeError(
                                "无法确认发布器使用了人工选择的最终提交按钮"
                            ) from exc
                        if not matches_manual_target:
                            raise RuntimeError("发布器最终按钮与人工选择不一致，已阻止提交")
                contract = _agent_event_contract(
                    action_name,
                    action_args,
                    self._agent_pointer,
                    expected_target,
                )
                self._pending_target_selector = ""
                if self._current_final_write:
                    if action_name in {"evaluate", "eval_on_selector", "dispatch_event"}:
                        contract["events"] = {"click": 1, "submit": 1}
                        contract["origin"] = "synthetic"
                    else:
                        if action_name == "click":
                            contract["events"] = {
                                "pointerdown": 1,
                                "mousedown": 1,
                                "pointerup": 1,
                                "mouseup": 1,
                                "click": 1,
                                "submit": 1,
                            }
                        if action_name == "up":
                            # Keep the final-submit gesture narrower than a
                            # normal radio-label activation. One final click
                            # remains the hard limit even for raw mouse input.
                            contract["events"] = {
                                "pointerup": 1,
                                "mouseup": 1,
                                "click": 1,
                                "submit": 1,
                            }
                        contract["origin"] = "trusted"
                        if contract["events"] and not contract["target"] and not contract["point"]:
                            contract["target"] = await self._mark_final_browser_target(browser_target)
                        if contract["events"] and not contract["target"] and not contract["point"]:
                            raise RuntimeError("无法绑定最终提交控件，已阻止本次提交")
                    self._final_permit_epoch += 1
                guard_state = {
                    "permit": self._current_final_write,
                    "epoch": self._final_permit_epoch,
                    **contract,
                }
                await self.page.evaluate(
                    """state => {
                        const root = document.documentElement;
                        root.setAttribute('data-geo-agent-writing', '1');
                        root.setAttribute('data-geo-agent-final-permit', state.permit ? '1' : '0');
                        root.setAttribute('data-geo-agent-final-consumed', '0');
                        if (state.permit) root.setAttribute('data-geo-agent-final-phase', '1');
                        root.setAttribute('data-geo-agent-expected-events', JSON.stringify(state.events || {}));
                        root.setAttribute('data-geo-agent-expected-target', state.target || '');
                        root.setAttribute('data-geo-agent-expected-point', JSON.stringify(state.point || null));
                        root.setAttribute('data-geo-agent-expected-origin', state.origin || 'any');
                        root.setAttribute('data-geo-agent-permit-epoch', String(state.epoch || 0));
                    }""",
                    guard_state,
                )
                frame_selector = self._final_frame_selector()
                if frame_selector:
                    try:
                        await self.page.frame_locator(frame_selector).locator("html").evaluate(
                            """(element, state) => {
                                const root = element.ownerDocument.documentElement;
                                root.setAttribute('data-geo-agent-writing', '1');
                                root.setAttribute('data-geo-agent-final-permit', state.permit ? '1' : '0');
                                root.setAttribute('data-geo-agent-final-consumed', '0');
                                if (state.permit) root.setAttribute('data-geo-agent-final-phase', '1');
                                root.setAttribute('data-geo-agent-expected-events', JSON.stringify(state.events || {}));
                                root.setAttribute('data-geo-agent-expected-target', state.target || '');
                                root.setAttribute('data-geo-agent-expected-point', JSON.stringify(state.point || null));
                                root.setAttribute('data-geo-agent-expected-origin', state.origin || 'any');
                                root.setAttribute('data-geo-agent-permit-epoch', String(state.epoch || 0));
                            }""",
                            guard_state,
                            timeout=2000,
                        )
                    except Exception as exc:
                        if self._current_final_write:
                            raise RuntimeError(
                                "无法在最终按钮所在 iframe 启用提交守卫，已阻止本次提交"
                            ) from exc
                if (
                    self._current_final_write
                    and self.human_generation != self._final_arm_generation
                ):
                    raise RuntimeError("最终提交授权后检测到人工操作，已阻止本次提交")
            except Exception:
                self.agent_writing = False
                self._current_final_write = False
                self._current_action_name = ""
                raise
        except BaseException:
            self.agent_writing = False
            self._current_final_write = False
            self._current_action_name = ""
            if owns_lock:
                self._write_lock.release()
            raise

    async def after_write(self) -> None:
        self._last_agent_action_name = self._current_action_name
        self._last_agent_action_final = self._current_final_write
        try:
            try:
                consumed = await self.page.evaluate(
                    """() => {
                        const root = document.documentElement;
                        const consumed = root.getAttribute('data-geo-agent-final-consumed') === '1';
                        root.setAttribute('data-geo-agent-writing', '0');
                        root.setAttribute('data-geo-agent-final-permit', '0');
                        root.setAttribute('data-geo-agent-final-consumed', '0');
                        root.setAttribute('data-geo-agent-expected-events', '{}');
                        root.setAttribute('data-geo-agent-expected-target', '');
                        root.setAttribute('data-geo-agent-expected-point', '');
                        root.setAttribute('data-geo-agent-expected-origin', 'any');
                        return consumed;
                    }"""
                )
            except Exception:
                consumed = self._current_final_write
            if self._final_frame_selector():
                try:
                    frame_consumed = await self.page.frame_locator(
                        self._final_frame_selector()
                    ).locator("html").evaluate(
                        """element => {
                            const root = element.ownerDocument.documentElement;
                            const consumed = root.getAttribute('data-geo-agent-final-consumed') === '1';
                            root.setAttribute('data-geo-agent-writing', '0');
                            root.setAttribute('data-geo-agent-final-permit', '0');
                            root.setAttribute('data-geo-agent-final-consumed', '0');
                            root.setAttribute('data-geo-agent-expected-events', '{}');
                            root.setAttribute('data-geo-agent-expected-target', '');
                            root.setAttribute('data-geo-agent-expected-point', '');
                            root.setAttribute('data-geo-agent-expected-origin', 'any');
                            return consumed;
                        }""",
                        timeout=2000,
                    )
                    consumed = consumed or bool(frame_consumed)
                except Exception:
                    # A frame navigation may have followed a real submit. Its
                    # outcome is unknown; never re-arm and click again.
                    if self._current_final_write:
                        consumed = True
            if self._current_final_write and not consumed:
                # Mouse-based clicks are several gated writes (move/down/up).
                # Keep the permit until the guarded final control actually
                # receives its pointer/click event, not merely until move().
                self.final_submit_armed = True
            elif self._current_final_write and consumed:
                self._manual_final_target_selector = ""
            self.agent_writing = False
            self._current_final_write = False
            self._current_action_name = ""
            self.last_agent_write_at = time.monotonic()
            await self.wait_for_baijia_navigation_resolution()
            if (
                not self.last_human_at
                and not self.page.is_closed()
                and not (self.platform_code == "eastmoney" and self._last_agent_action_final and consumed)
            ):
                epoch = self._next_baseline_capture_epoch()
                if self._baseline_ready:
                    await self._capture_baseline(
                        self._navigation_revision, epoch, "after_write"
                    )
                else:
                    # The first editor document often rotates account storage
                    # shortly after its controls appear. Establish the initial
                    # recovery baseline synchronously after two identical
                    # snapshots. The writer token stays held until this exact
                    # navigation revision is either trusted or rejected.
                    await self._capture_stable_baseline(
                        self._navigation_revision, epoch, "after_write"
                    )
        finally:
            self._write_lock.release()

    async def _mark_final_browser_target(self, target: Any) -> str:
        """Bind a final permit to the exact Locator element when CSS is opaque."""
        evaluator = getattr(target, "evaluate", None)
        if not callable(evaluator):
            return ""
        token = secrets.token_hex(16)
        try:
            await evaluator(
                "(element, value) => element.setAttribute('data-geo-agent-final-target', value)",
                token,
            )
        except Exception as exc:
            raise RuntimeError("无法锁定最终提交控件，已阻止本次提交") from exc
        return f'[data-geo-agent-final-target="{token}"]'

    def _final_frame_selector(self) -> str:
        frames = {
            selector.split(">>>", 1)[0].strip()
            for selector in _EDITOR_RULES[self.platform_code]["final"]
            if ">>>" in selector
        }
        return next(iter(frames)) if len(frames) == 1 else ""

    def _observe_csdn_continuity(self, failure_class: str) -> None:
        """Expose only fixed categories; never emit cookie keys or values."""
        if self.platform_code != "csdn":
            return
        category = failure_class if failure_class in {"not_checked", "none", "cookie", "identity", "page"} else "page"
        if category == self._csdn_last_continuity_diagnostic:
            return
        self._csdn_last_continuity_diagnostic = category
        self.session.observe(
            "PreflightAgent", "csdn_continuity_diagnostic",
            {
                "credentialPairComplete": self._csdn_narrow_cookie_continuity,
                "comparisonMode": (
                    "identity_pair" if self._csdn_narrow_cookie_continuity else "full_snapshot"
                ),
                "failureClass": category,
            },
        )

    async def validate_page(self) -> None:
        try:
            await self._validate_page_impl()
        except Exception as exc:
            category = "page"
            if isinstance(exc, DesktopPublishFailure) and exc.code == "desktop_account_validation_failed":
                category = "identity"
            elif isinstance(exc, RuntimeError):
                message = str(exc)
                if message.startswith("检测到平台账号登录态变化"):
                    category = "cookie"
                elif message.startswith((
                    "检测到平台账号身份信号变化",
                    "检测到平台账号本地登录态缺失",
                    "无法确认平台账号本地登录态连续性",
                )):
                    category = "identity"
            self._observe_csdn_continuity(category)
            raise
        self._observe_csdn_continuity("none")

    async def _validate_page_impl(self) -> None:
        if self.page.is_closed():
            raise RuntimeError("人工已关闭发布页面")
        if self._baijia_bootstrap_limit_hit:
            raise DesktopPublishFailure(
                "desktop_baseline_not_ready",
                "百家号编辑器在准备阶段持续跳转，已停止（bootstrap_redirect_limit）",
                "navigation_bootstrap",
            )
        for candidate in list(getattr(self.context, "pages", ()) or ()):
            if candidate is self.page:
                continue
            try:
                if not candidate.is_closed():
                    raise DesktopPublishFailure(
                        "desktop_unexpected_tab",
                        "检测到额外浏览器标签页，Agent 已保持暂停",
                        "resume_validation",
                    )
            except RuntimeError:
                raise
            except Exception as exc:
                raise RuntimeError("无法确认额外浏览器标签页状态，Agent 已保持暂停") from exc
        if not self._baseline_ready:
            reason_messages = {
                "wrong_origin": "发布页域名不符合安全基线，Agent 已保持暂停",
                "wrong_path": "当前页面不是目标发布编辑器，Agent 已保持暂停",
                "title_missing": "发布页标题编辑器不可用，Agent 已保持暂停",
                "body_frame_missing": "发布页正文 iframe 不可用，Agent 已保持暂停",
                "body_unreadable": "发布页正文不可读取，Agent 已保持暂停",
                "editor_unavailable": "发布页标题或正文编辑器不可用，Agent 已保持暂停",
                "page_unstable": "发布页尚未稳定，Agent 已保持暂停",
            }
            reason_code = self._baseline_reason if self._baseline_reason in reason_messages else "not_captured"
            message = reason_messages.get(
                reason_code,
                "发布页安全基线尚未建立，Agent 已保持暂停",
            )
            if self.platform_code == "baijiahao" and reason_code in {
                "title_missing", "editor_unavailable",
            }:
                # Only fixed selector presence bits are exposed.  Neither
                # article text nor DOM/URL/cookies enter the status or cloud
                # dry-run record, and a diagnostic can never satisfy baseline.
                message += " " + await _baijia_editor_diagnostic(self.page)
            diagnostic_payload: dict[str, Any] = {"reasonCode": reason_code}
            if self.platform_code == "zhihu" and reason_code == "wrong_path":
                diagnostic_payload["zhihuWrongPath"] = dict(
                    self._zhihu_wrong_path_diagnostic
                )
            if self.platform_code == "zhihu" and reason_code == "wrong_origin":
                origin_flags = _zhihu_origin_diagnostic(
                    str(self.page.url or ""), self.account.cookies.domain,
                    self.allowed_domain,
                )
                diagnostic_payload["zhihuOrigin"] = origin_flags
                message += " " + _format_zhihu_origin_diagnostic(origin_flags)
            self.session.observe(
                "PreflightAgent",
                "baseline_diagnostic",
                diagnostic_payload,
            )
            raise DesktopPublishFailure(
                "desktop_baseline_not_ready",
                message,
                "resume_validation",
            )
        current = str(self.page.url or "")
        host = (urlsplit(current).hostname or "").lower()
        if not self._within_allowed_domain(host):
            raise RuntimeError("人工导航到非目标平台页面，Agent 已保持暂停")
        if self._baseline_url and self._page_identity(current) != self._page_identity(self._baseline_url):
            raise RuntimeError("人工改变了发布页地址，Agent 已保持暂停")
        current_cookies = await self._cookie_signature()
        if self._baseline_cookies and current_cookies != self._baseline_cookies:
            raise RuntimeError("检测到平台账号登录态变化，Agent 已保持暂停")
        current_storage = await self._storage_signature()
        storage_changed = bool(
            self._baseline_storage and current_storage != self._baseline_storage
        )
        if storage_changed and not self._storage_credentials_present(
            self._baseline_storage, current_storage
        ):
            local_changes, session_changes = self._storage_change_counts(
                self._baseline_storage, current_storage
            )
            raise RuntimeError(
                "检测到平台账号本地登录态缺失"
                f"（local:{local_changes}/session:{session_changes}），Agent 已保持暂停"
            )
        current_structure = await self._editor_structure()
        if any(self._baseline_structure) and current_structure != self._baseline_structure:
            raise RuntimeError("发布页关键结构已变化，Agent 已保持暂停")
        if not _editor_url_matches(
            self.platform_code, current, self.account,
            zhihu_edit_path=self._zhihu_bound_edit_path,
        ):
            raise RuntimeError("当前页面不是原发布编辑器，Agent 已保持暂停")
        if not all(current_structure):
            raise RuntimeError("发布页标题或正文编辑器不可用，Agent 已保持暂停")
        if self.platform_code == "toutiao" and self.session.request.opts.dry_run:
            # The management lists bind the stable subject before editor
            # navigation. Recheck that same subject on the editor before
            # every local write: matrix-account switches can retain cookies.
            expected = str(self.account.platform_subject_hash or "")
            if not re.fullmatch(r"[0-9a-f]{64}", expected):
                raise DesktopPublishFailure(
                    "desktop_account_validation_failed",
                    "头条账号缺少稳定主体绑定，已在写入前停止 [toutiao_subject:state=unbound]",
                    "account_validation",
                )
            observed = hash_toutiao_subject(
                await read_toutiao_editor_subject(self.page)
            )
            if not observed or not secrets.compare_digest(observed, expected):
                state = "different" if observed else "unavailable"
                raise DesktopPublishFailure(
                    "desktop_account_validation_failed",
                    "头条编辑页账号主体未能与管理页绑定，已在写入前停止 "
                    f"[toutiao_subject:state={state}]",
                    "account_validation",
                )
        current_identity = await self._account_identity_signature(enforce=True)
        if self._baseline_account_identity and current_identity != self._baseline_account_identity:
            raise RuntimeError("检测到平台账号身份信号变化，Agent 已保持暂停")
        if (
            self._csdn_narrow_cookie_continuity
            and self._csdn_identity_cookie_keys
            and set(current_cookies) != self._csdn_identity_cookie_keys
        ):
            # Preserve the existing account-identity diagnostic for a bad
            # initial snapshot, but never accept a missing captured identity
            # cookie even when a visible author label happens to match.
            raise RuntimeError("检测到平台账号登录态变化，Agent 已保持暂停")
        if storage_changed and not (
            self._baseline_cookies
            or (
                self._baseline_account_identity
                and current_identity == self._baseline_account_identity
            )
        ):
            # Editors commonly rotate draft/session values after a human edit.
            # Treat that as platform-owned refresh only when another durable
            # identity signal still proves continuity. Without cookies or a
            # stable account signal, changing storage remains fail-closed.
            local_changes, session_changes = self._storage_change_counts(
                self._baseline_storage, current_storage
            )
            raise RuntimeError(
                "无法确认平台账号本地登录态连续性"
                f"（local:{local_changes}/session:{session_changes}），Agent 已保持暂停"
            )

    async def confirm_stable_manual_wait_baseline(self) -> None:
        """Reject a stale editor before inviting a human final-submit gesture."""
        if not self._baseline_ready:
            await self.validate_page()
        epoch = self._next_baseline_capture_epoch()
        stable = await self._capture_stable_baseline(
            self._navigation_revision, epoch, "before_manual_wait"
        )
        if not stable:
            self._baseline_ready = False
            self._baseline_revision = -1
            if self._baseline_reason == "ready":
                self._baseline_reason = "page_unstable"
        await self.validate_page()

    async def validate_manual_submit_target(self, token: str) -> str:
        """Bind a human submit request to exactly one still-usable element."""
        if not re.fullmatch(r"[A-Za-z0-9-]{8,80}", token or ""):
            raise DesktopPublishFailure(
                "manual_submit_target_missing",
                "无法确认人工选择的最终提交按钮，请重新点击",
                "final_validation",
            )
        selector = f'[data-geo-manual-submit-target="{token}"]'
        locator = self.page.locator(selector)
        if await locator.count() != 1 and self._final_frame_selector():
            locator = self.page.frame_locator(self._final_frame_selector()).locator(selector)
        try:
            count = await locator.count()
            visible = count == 1 and await locator.is_visible()
            enabled = visible and await locator.is_enabled()
        except Exception as exc:
            raise DesktopPublishFailure(
                "manual_submit_target_unreadable",
                "无法重新读取人工选择的最终提交按钮，请重新点击",
                "final_validation",
            ) from exc
        if count != 1 or not visible or not enabled:
            raise DesktopPublishFailure(
                "manual_submit_target_changed",
                "人工选择的最终提交按钮已变化，请重新点击",
                "final_validation",
            )
        return selector

    async def pause(self, reason: str = "主 Agent 请求暂停") -> None:
        self._explicit_pause = True
        self._activity_event.set()
        self.session.emit(
            "PublishCoordinator", "control_changed", "paused", reason, self.session.progress_percent
        )

    async def resume(self) -> None:
        if self.last_human_at and time.monotonic() - self.last_human_at < 15.0:
            raise RuntimeError("人工操作尚未连续空闲 15 秒，暂不能恢复")
        await self.validate_page()
        self._explicit_pause = False
        self.last_human_at = 0.0
        await self._capture_baseline(capture_phase="resume")
        self._activity_event.set()
        self.session.emit(
            "PublishCoordinator", "control_changed", "agent", "主 Agent 已恢复自动操作", self.session.progress_percent
        )

    def _is_allowed_platform_origin(self, raw_url: str) -> bool:
        parsed = urlsplit(raw_url)
        host = (parsed.hostname or "").lower()
        rule_hosts = _EDITOR_RULES[self.platform_code]["hosts"]
        return (
            parsed.scheme.lower() == "https"
            and host in rule_hosts
            and self._within_allowed_domain(host)
        )

    def _within_allowed_domain(self, host: str) -> bool:
        if not self.allowed_domain:
            return False
        if host == self.allowed_domain or host.endswith("." + self.allowed_domain):
            return True
        # Zhihu's login bundle can be scoped to www while its fixed article
        # editor is on zhuanlan. Never accept any other sibling subdomain.
        return (
            self.platform_code == "zhihu"
            and self.allowed_domain == "www.zhihu.com"
            and host == "zhuanlan.zhihu.com"
        )

    def _next_baseline_capture_epoch(self) -> int:
        self._baseline_capture_epoch += 1
        return self._baseline_capture_epoch

    def _bind_zhihu_draft_edit_route(self, url_snapshot: str, capture_phase: str) -> None:
        """Bind one exact draft edit path after an established /write baseline.

        The SPA may create a draft while the Agent writes. A direct entry into
        an edit path, a different draft ID, or a route reached after final
        submission never receives this permit. The usual structure, account,
        navigation, and content checks still apply.
        """
        if (
            self.platform_code != "zhihu"
            or not self._zhihu_write_baseline_seen
            or self.final_phase_started
            or self.session.control_mode == "manual_final_waiting"
            or self.last_human_at
            or capture_phase not in {"after_write", "navigation"}
        ):
            return
        parsed = urlsplit(url_snapshot)
        path = parsed.path or ""
        if (
            parsed.scheme != "https"
            or parsed.hostname != "zhuanlan.zhihu.com"
            or not re.fullmatch(r"/p/\d+/edit/?", path)
        ):
            return
        if self._zhihu_bound_edit_path and self._zhihu_bound_edit_path != path:
            return
        if self._baseline_url and urlsplit(self._baseline_url).path not in {
            "/write", path,
        }:
            return
        self._zhihu_bound_edit_path = path

    def _record_wrong_path(self, url_snapshot: str, capture_phase: str) -> None:
        self._baseline_reason = "wrong_path"
        if self.platform_code == "zhihu":
            self._zhihu_wrong_path_diagnostic = {
                "routeClass": _zhihu_baseline_path_class(url_snapshot),
                "capturePhase": (
                    capture_phase if capture_phase in _BASELINE_CAPTURE_PHASES else "other"
                ),
            }

    async def _capture_baseline(
        self,
        navigation_revision: int | None = None,
        capture_epoch: int | None = None,
        capture_phase: str = "other",
    ) -> bool:
        """Atomically capture a platform-page baseline, never an opaque page."""
        if self.page.is_closed():
            return False
        revision = self._navigation_revision if navigation_revision is None else navigation_revision
        epoch = self._next_baseline_capture_epoch() if capture_epoch is None else capture_epoch
        url_snapshot = str(self.page.url or "")
        human_generation = self.human_generation
        if epoch != self._baseline_capture_epoch:
            return False
        if not self._is_allowed_platform_origin(url_snapshot):
            self._baseline_ready = False
            self._baseline_revision = -1
            self._baseline_reason = "wrong_origin"
            return False

        self._bind_zhihu_draft_edit_route(url_snapshot, capture_phase)
        if not _editor_url_matches(
            self.platform_code, url_snapshot, self.account,
            zhihu_edit_path=self._zhihu_bound_edit_path,
        ):
            self._baseline_ready = False
            self._baseline_revision = -1
            self._record_wrong_path(url_snapshot, capture_phase)
            return False

        # Reaching an allowed platform origin is not enough: redirects and
        # loading shells can expose account storage before the actual editor is
        # ready.  Never promote those transient documents to the recovery
        # baseline.  A later guarded write (or delayed Agent navigation
        # capture) will retry once both fixed editor controls exist.
        structure = await self._editor_structure()
        if not all(structure):
            self._baseline_ready = False
            self._baseline_revision = -1
            self._baseline_reason = await self._editor_structure_reason(structure)
            return False

        cookies = await self._cookie_signature()
        storage = await self._storage_signature()
        account_identity = await self._account_identity_signature(enforce=False)

        # The reads above are asynchronous. Only commit a coherent snapshot
        # when navigation, URL and human-control generation are unchanged.
        if (
            self.page.is_closed()
            or revision != self._navigation_revision
            or str(self.page.url or "") != url_snapshot
            or self.human_generation != human_generation
            or self.last_human_at
            or epoch != self._baseline_capture_epoch
        ):
            self._baseline_reason = "page_unstable"
            return False
        self._baseline_url = url_snapshot
        if self.platform_code == "zhihu" and urlsplit(url_snapshot).path == "/write":
            self._zhihu_write_baseline_seen = True
        self._baseline_cookies = cookies
        self._baseline_storage = storage
        self._baseline_structure = structure
        self._baseline_account_identity = account_identity
        self._baseline_ready = True
        self._baseline_reason = "ready"
        self._zhihu_wrong_path_diagnostic = {}
        self._baseline_revision = revision
        return True

    async def _capture_navigation_baseline(
        self, navigation_revision: int, capture_epoch: int | None = None
    ) -> None:
        """Promote the initial editor baseline only after a stable quiet sample."""
        epoch = self._next_baseline_capture_epoch() if capture_epoch is None else capture_epoch
        human_generation = self.human_generation
        await asyncio.sleep(0.5)
        if not self._baseline_capture_still_valid(
            navigation_revision, human_generation, epoch
        ):
            return
        await self._capture_stable_baseline(
            navigation_revision, epoch, "navigation", human_generation=human_generation
        )

    async def _capture_stable_baseline(
        self,
        navigation_revision: int,
        capture_epoch: int,
        capture_phase: str = "other",
        *,
        human_generation: int | None = None,
    ) -> bool:
        generation = self.human_generation if human_generation is None else human_generation
        if not self._baseline_capture_still_valid(
            navigation_revision, generation, capture_epoch
        ):
            return False
        first = await self._read_baseline_snapshot(
            navigation_revision, generation, capture_epoch, capture_phase
        )
        if first is None:
            return False
        await asyncio.sleep(_BASELINE_STABILITY_WINDOW_S)
        if not self._baseline_capture_still_valid(
            navigation_revision, generation, capture_epoch
        ):
            return False
        second = await self._read_baseline_snapshot(
            navigation_revision, generation, capture_epoch, capture_phase
        )
        if second is None or second != first:
            # A rotating shell/login token is not a recovery baseline. A later
            # guarded write or navigation callback will retry safely.
            self._baseline_reason = "page_unstable"
            return False
        return self._commit_baseline_snapshot(
            second, navigation_revision, capture_epoch
        )

    def _baseline_capture_still_valid(
        self, navigation_revision: int, human_generation: int, capture_epoch: int
    ) -> bool:
        return (
            not self.session.closed
            and not self.page.is_closed()
            and not self.agent_writing
            and not self.last_human_at
            and self.human_generation == human_generation
            and self._navigation_revision == navigation_revision
            and self._baseline_capture_epoch == capture_epoch
        )

    async def _read_baseline_snapshot(
        self, navigation_revision: int, human_generation: int, capture_epoch: int,
        capture_phase: str = "other",
    ) -> tuple[
        str,
        dict[tuple[str, str, str], str],
        tuple[tuple[str, str, str | None], ...],
        tuple[bool, bool],
        tuple[str, ...],
    ] | None:
        url_snapshot = str(self.page.url or "")
        if not self._is_allowed_platform_origin(url_snapshot):
            self._baseline_reason = "wrong_origin"
            return None
        self._bind_zhihu_draft_edit_route(url_snapshot, capture_phase)
        if not _editor_url_matches(
            self.platform_code, url_snapshot, self.account,
            zhihu_edit_path=self._zhihu_bound_edit_path,
        ):
            self._record_wrong_path(url_snapshot, capture_phase)
            return None
        structure = await self._editor_structure()
        if not all(structure):
            self._baseline_reason = await self._editor_structure_reason(structure)
            return None
        cookies = await self._cookie_signature()
        storage = await self._storage_signature()
        account_identity = await self._account_identity_signature(enforce=False)
        if (
            not self._baseline_capture_still_valid(
                navigation_revision, human_generation, capture_epoch
            )
            or str(self.page.url or "") != url_snapshot
        ):
            return None
        return url_snapshot, cookies, storage, structure, account_identity

    def _commit_baseline_snapshot(
        self,
        snapshot: tuple[
            str,
            dict[tuple[str, str, str], str],
            tuple[tuple[str, str, str | None], ...],
            tuple[bool, bool],
            tuple[str, ...],
        ],
        navigation_revision: int,
        capture_epoch: int,
    ) -> bool:
        if capture_epoch != self._baseline_capture_epoch:
            return False
        (
            self._baseline_url,
            self._baseline_cookies,
            self._baseline_storage,
            self._baseline_structure,
            self._baseline_account_identity,
        ) = snapshot
        self._baseline_ready = True
        self._baseline_reason = "ready"
        if self.platform_code == "zhihu" and urlsplit(self._baseline_url).path == "/write":
            self._zhihu_write_baseline_seen = True
        self._zhihu_wrong_path_diagnostic = {}
        self._baseline_revision = navigation_revision
        return True

    @staticmethod
    def _storage_change_counts(
        baseline: tuple[tuple[str, str, str | None], ...],
        current: tuple[tuple[str, str, str | None], ...],
    ) -> tuple[int, int]:
        before = {(area, key): value for area, key, value in baseline}
        after = {(area, key): value for area, key, value in current}
        changed = {
            item
            for item in before.keys() | after.keys()
            if before.get(item) != after.get(item)
        }
        return (
            sum(1 for area, _key in changed if area == "local"),
            sum(1 for area, _key in changed if area == "session"),
        )

    @staticmethod
    def _storage_credentials_present(
        baseline: tuple[tuple[str, str, str | None], ...],
        current: tuple[tuple[str, str, str | None], ...],
    ) -> bool:
        """Require every previously populated storage credential to remain.

        Values may rotate while an editor autosaves or refreshes a short-lived
        token. Presence is therefore checked here while account continuity is
        independently proven by stable cookies or fixed page identity signals.
        Empty values captured in the original bundle are not credentials and
        do not become mandatory merely because the platform later populates
        them.
        """
        after = {(area, key): value for area, key, value in current}
        return all(
            bool(after.get((area, key)))
            for area, key, value in baseline
            if value
        )

    async def _cookie_signature(self) -> dict[tuple[str, str, str], str]:
        if not self.expected_cookie_names:
            return {}
        rows = await self.page.context.cookies()
        if self._csdn_narrow_cookie_continuity:
            return {
                key: str(row.get("value") or "")
                for row in rows
                if (key := (
                    str(row.get("name") or ""),
                    str(row.get("domain") or "").lstrip(".").lower(),
                    str(row.get("path") or "/"),
                )) in self._csdn_identity_cookie_keys
            }
        return {
            (str(row.get("name") or ""), str(row.get("domain") or "").lstrip(".").lower(), str(row.get("path") or "/")): str(row.get("value") or "")
            for row in rows
            if str(row.get("name") or "") in self.expected_cookie_names
        }

    async def _storage_signature(self) -> tuple[tuple[str, str, str | None], ...]:
        local_keys = sorted(self.expected_local_storage_keys)
        session_keys = sorted(self.expected_session_storage_keys)
        if not local_keys and not session_keys:
            return ()
        try:
            values = await self.page.evaluate(
                """keys => ({
                    local: Object.fromEntries(keys.local.map(key => [key, localStorage.getItem(key)])),
                    session: Object.fromEntries(keys.session.map(key => [key, sessionStorage.getItem(key)]))
                })""",
                {"local": local_keys, "session": session_keys},
            )
        except Exception as exc:
            raise DesktopPublishFailure(
                "desktop_storage_baseline_failed",
                "无法校验平台账号本地登录态，Agent 已保持暂停",
                "baseline_capture",
            ) from exc
        if not isinstance(values, dict):
            raise DesktopPublishFailure(
                "desktop_storage_baseline_failed",
                "平台账号本地登录态格式异常，Agent 已保持暂停",
                "baseline_capture",
            )
        local = values.get("local") if isinstance(values.get("local"), dict) else {}
        session = values.get("session") if isinstance(values.get("session"), dict) else {}
        return tuple(
            [("local", key, local.get(key)) for key in local_keys]
            + [("session", key, session.get(key)) for key in session_keys]
        )

    async def _strict_editor_structure(self) -> tuple[bool, bool]:
        rule = _EDITOR_RULES[self.platform_code]
        return (
            await _selector_exists(self.page, list(rule["title"])),
            await _selector_exists(self.page, list(rule["body"])),
        )

    async def _editor_structure(self) -> tuple[bool, bool]:
        structure = await self._strict_editor_structure()
        if all(structure) or any(structure):
            return structure
        # Image-first editors reveal the article controls only after upload.
        # A fixed upload/mode control is enough to establish the initial page
        # identity, never enough to claim that a dry-run reached submit-ready.
        entry = _EDITOR_RULES[self.platform_code].get("entry", ())
        if self.platform_code in {"xiaohongshu", "douyin"} and entry:
            if await _selector_exists(self.page, list(entry)):
                return True, True
        return structure

    async def _editor_structure_reason(self, structure: tuple[bool, bool]) -> str:
        if not structure[0]:
            return "title_missing"
        if structure[1]:
            return "ready"
        if self.platform_code != "csdn":
            return "editor_unavailable"
        try:
            if await self.page.locator("iframe.cke_wysiwyg_frame").count() == 0:
                return "body_frame_missing"
            # The frame exists but no readable body was exposed.  Keep the
            # diagnostic categorical; never serialize DOM or editor content.
            await self.page.frame_locator("iframe.cke_wysiwyg_frame").locator("body").count()
        except Exception:
            return "body_unreadable"
        return "body_unreadable"

    async def _account_identity_signature(self, *, enforce: bool) -> tuple[str, ...]:
        """Hash a platform account signal and require configured identity to exist.

        Zhihu requires a server-bound stable subject plus one fixed avatar
        signal. Baijiahao reads the same authenticated profile endpoint used
        at login because its author name is not reliably present in the DOM.
        Other platforms retain their existing cookie and DOM rules.
        """
        generic_targets = {
            _normalize_identity(value)
            for value in _GENERIC_ACCOUNT_IDENTITIES.get(self.platform_code, frozenset())
        }
        targets = {
            _normalize_identity(self.account.account_name),
            _normalize_identity(self.account.login_name),
        } - {""} - generic_targets
        if self.platform_code == "jianshu":
            try:
                profile_name = await self.page.evaluate(_JIANSHU_PROFILE_NAME_JS)
            except Exception:  # noqa: BLE001 - page details must not enter diagnostics
                profile_name = ""
            profile_identity = _normalize_identity(
                profile_name if isinstance(profile_name, str) else ""
            )
            if profile_identity in generic_targets:
                profile_identity = ""
            if enforce and (not targets or not profile_identity or profile_identity not in targets):
                state = "different" if profile_identity else "unavailable"
                raise DesktopPublishFailure(
                    "desktop_account_validation_failed",
                    "简书平台作者与目标账号未能匹配，Agent 已在填表前停止 "
                    f"[jianshu_identity:state={state},target_present={int(bool(targets))}]",
                    "account_validation",
                )
            return (
                (hashlib.sha256(profile_identity.encode("utf-8")).hexdigest(),)
                if profile_identity else ()
            )
        if self.platform_code == "baijiahao":
            cache = self._baijia_profile_cache
            if (
                not enforce and cache is not None
                and cache[:2] == (self._navigation_revision, self.human_generation)
            ):
                profile_identity = cache[2]
            else:
                profile_name = ""
                observed_state = "missing_name"
                if self._baijia_author_observer is not None:
                    profile_name, observed_state = await self._baijia_author_observer.result()
                if observed_state == "missing_name":
                    try:
                        profile_name = await self.page.evaluate(_BAIJIA_PROFILE_NAME_JS)
                    except Exception:
                        profile_name = ""
                profile_identity = _normalize_identity(
                    profile_name if isinstance(profile_name, str) else ""
                )
                if profile_identity in generic_targets:
                    profile_identity = ""
                self._baijia_profile_cache = (
                    self._navigation_revision, self.human_generation, profile_identity,
                )
            # The selected GEO account ID supplies this browser's credential
            # snapshot. Its editable label is not a platform author binding.
            # A readable author is retained as a hashed continuity signal;
            # a later switch is rejected by validate_page, alongside cookie
            # and editor-path continuity checks.
            return (
                (hashlib.sha256(profile_identity.encode("utf-8")).hexdigest(),)
                if profile_identity else ()
            )
        platform_selectors = list(_ACCOUNT_IDENTITY_SELECTORS.get(self.platform_code, ()))
        csdn_diagnostic = {
            "account_name": bool(str(self.account.account_name or "").strip()),
            "login_name": bool(str(self.account.login_name or "").strip()),
            "target": bool(targets),
            "snapshot_usernick": False,
            "current_usernick": False,
            "cookie_key": False,
            "cookie_value": False,
            "cookie_nickname": False,
            "auth_cookie": False,
            "fixed_selector": False,
            "dom_nickname": False,
        }
        csdn_credential_bound = False
        toutiao_diagnostic = {
            "target": bool(targets),
            "fixed_selector": False,
            "fixed_author_state": "absent",
            "snapshot_uid": False,
            "current_uid": False,
            "uid_match": False,
            "snapshot_auth": False,
            "auth_match": False,
        }
        toutiao_credential_bound = False

        def toutiao_failure_detail() -> str:
            flags = ",".join(
                f"{key}={int(value)}" for key, value in toutiao_diagnostic.items()
                if isinstance(value, bool)
            )
            state = toutiao_diagnostic["fixed_author_state"]
            detail = f"{flags},fixed_author_state={state}"
            if state == "different":
                return (
                    "无法校验目标平台账号身份：头条号固定作者名与目标账号名称不一致，"
                    "请核对并绑定平台作者昵称，"
                    f"Agent 已保持暂停 [toutiao_identity:{detail}]"
                )
            return f"页面未找到目标平台账号身份，Agent 已保持暂停 [toutiao_identity:{detail}]"

        def csdn_failure_detail() -> str:
            # Only fixed keys and boolean digits cross stdio/cloud boundaries.
            flags = ",".join(
                f"{key}={int(value)}" for key, value in csdn_diagnostic.items()
            )
            return f"页面未找到目标平台账号身份，Agent 已保持暂停 [csdn_identity:{flags}]"

        try:
            rows = await self.page.evaluate(
                r"""platformSelectors => {
                    const selectors = [...platformSelectors,
                      '[data-account-id]','[data-user-id]','[data-testid*="account"]',
                      '[data-testid*="user"]','header [class*="account"]',
                      'header [class*="user"]','header [class*="avatar"]',
                      '[class*="account-info"]','[class*="user-info"]'
                    ];
                    const visible = el => !!(el.offsetWidth || el.offsetHeight || el.getClientRects().length);
                    const fixed = new Set(platformSelectors.length
                      ? document.querySelectorAll(platformSelectors.join(',')) : []);
                    const candidates = [...new Set([...fixed, ...document.querySelectorAll(selectors.join(','))])];
                    return candidates
                      .filter(visible).slice(0, 40).map(el => ({
                        text: String(el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim().slice(0, 300),
                        accountId: String(el.getAttribute('data-account-id') || ''),
                        userId: String(el.getAttribute('data-user-id') || ''),
                        alt: String(el.getAttribute('alt') || ''),
                        fixed: fixed.has(el)
                      }));
                }""",
                platform_selectors,
            )
        except Exception as exc:
            if ((targets and self.platform_code != "sohu") or self.platform_code == "zhihu") and enforce:
                raise DesktopPublishFailure(
                    "desktop_account_validation_failed",
                    (
                        "无法校验平台账号身份，Agent 已保持暂停 [csdn_identity:dom_read_error]"
                        if self.platform_code == "csdn"
                        else (
                            "无法校验平台账号身份，Agent 已保持暂停 [toutiao_identity:dom_read_error]"
                            if self.platform_code == "toutiao"
                            else (
                                "无法校验平台账号身份，Agent 已保持暂停 "
                                "[zhihu_identity:target_present="
                                f"{int(bool(targets))},fixed_dom=u,visible=u,"
                                "nonempty_alt=u,state=probe_error]"
                                if self.platform_code == "zhihu"
                                else "无法校验平台账号身份，Agent 已保持暂停"
                            )
                        )
                    ),
                    "account_validation",
                ) from exc
            return ()
        rows = rows if isinstance(rows, list) else []
        if self.platform_code == "zhihu":
            # The server-bound stable person ID is authoritative. A unique
            # visible fixed avatar is still required as a secondary editor
            # signal, but its display label may differ from the cloud nickname.
            fixed_names = {
                _normalize_identity(row.get("alt"))
                for row in rows
                if isinstance(row, dict) and row.get("fixed") is True
            } - {""} - generic_targets
            expected_hash = str(self.account.platform_subject_hash or "").strip()
            if not re.fullmatch(r"[0-9a-f]{64}", expected_hash):
                if enforce:
                    raise DesktopPublishFailure(
                        "desktop_account_validation_failed",
                        "知乎账号缺少服务端稳定主体绑定，Agent 已在填表前停止 "
                        "[zhihu_subject:state=unbound]",
                        "account_validation",
                    )
                return ()
            current_id = await read_zhihu_subject(self.page)
            current_hash = hash_zhihu_subject(current_id)
            if current_hash != expected_hash:
                if enforce:
                    state = "different" if current_hash else "unavailable"
                    raise DesktopPublishFailure(
                        "desktop_account_validation_failed",
                        "无法核对当前知乎账号稳定主体，Agent 已在填表前停止 "
                        f"[zhihu_subject:state={state}]",
                        "account_validation",
                    )
                return ()
            if enforce and len(fixed_names) != 1:
                diagnostic = await _zhihu_identity_diagnostic(
                    self.page, platform_selectors, targets, fixed_names, generic_targets
                )
                raise DesktopPublishFailure(
                    "desktop_account_validation_failed",
                    f"页面未找到目标知乎作者身份，Agent 已保持暂停 [{diagnostic}]",
                    "account_validation",
                )
            if len(fixed_names) != 1:
                return ()
            return (expected_hash, *tuple(sorted(
                hashlib.sha256(value.encode("utf-8")).hexdigest()
                for value in fixed_names
            )))
        normalized = {
            _normalize_identity(value)
            for row in rows
            if isinstance(row, dict)
            for value in (row.get("text"), row.get("accountId"), row.get("userId"))
            if str(value or "").strip()
        }
        if self.platform_code == "eastmoney" and enforce:
            # A generic platform label, cookie baseline, or unrelated page
            # text cannot identify the author of an Eastmoney article. Require
            # the configured author name in a fixed account nickname element.
            fixed_names = {
                _normalize_identity(row.get("text"))
                for row in rows
                if isinstance(row, dict) and row.get("fixed") is True
                and str(row.get("text") or "").strip()
            }
            if not targets or len(fixed_names) != 1 or fixed_names.isdisjoint(targets):
                raise DesktopPublishFailure(
                    "desktop_account_validation_failed",
                    "东方财富编辑器未显示目标账号作者名，Agent 已保持暂停",
                    "account_validation",
                )
        if self.platform_code == "csdn":
            fixed_rows = [
                row for row in rows if isinstance(row, dict) and row.get("fixed") is True
            ]
            csdn_diagnostic["fixed_selector"] = bool(fixed_rows)
            csdn_diagnostic["dom_nickname"] = any(
                _normalize_identity(row.get("text")) in targets for row in fixed_rows
            )
            # CSDN's editor does not reliably expose the author name in its
            # header.  UserNick is an identity signal only when the exact
            # cookie from this task's captured account is still present in
            # this page's browser context.  Never treat an arbitrary login
            # cookie, or text from the editor body, as the target identity.
            expected_nicks = {
                (cookie.name, cookie.domain.lstrip(".").lower(), cookie.path or "/"): cookie.value
                for cookie in self.account.cookies.cookies
                if cookie.name == "UserNick"
                and cookie.value
                and (
                    cookie.domain.lstrip(".").lower() == "csdn.net"
                    or cookie.domain.lstrip(".").lower().endswith(".csdn.net")
                )
            }
            csdn_diagnostic["snapshot_usernick"] = bool(expected_nicks)
            try:
                current_cookies = await self.context.cookies()
            except Exception:
                current_cookies = []
            csdn_diagnostic["current_usernick"] = any(
                isinstance(row, dict) and row.get("name") == "UserNick"
                for row in current_cookies
            )
            if expected_nicks:
                for row in current_cookies:
                    if not isinstance(row, dict):
                        continue
                    key = (
                        str(row.get("name") or ""),
                        str(row.get("domain") or "").lstrip(".").lower(),
                        str(row.get("path") or "/"),
                    )
                    value = str(row.get("value") or "")
                    if key not in expected_nicks:
                        continue
                    csdn_diagnostic["cookie_key"] = True
                    if not value or expected_nicks[key] != value:
                        continue
                    csdn_diagnostic["cookie_value"] = True
                    decoded_nick = _normalize_identity(unquote(value))
                    csdn_diagnostic["cookie_nickname"] |= decoded_nick in targets
                    normalized.add(decoded_nick)
            # GEO's account label can differ from CSDN's UserNick.  In that
            # case the captured credential still identifies the account only
            # when both its nickname and authenticated UserToken are present
            # unchanged in this editor context.  A nickname cookie by itself
            # is not proof of an authenticated account.
            expected_tokens = {
                (cookie.name, cookie.domain.lstrip(".").lower(), cookie.path or "/"): cookie.value
                for cookie in self.account.cookies.cookies
                if cookie.name == "UserToken"
                and cookie.value
                and (
                    cookie.domain.lstrip(".").lower() == "csdn.net"
                    or cookie.domain.lstrip(".").lower().endswith(".csdn.net")
                )
            }
            csdn_diagnostic["auth_cookie"] = any(
                isinstance(row, dict)
                and expected_tokens.get(
                    (
                        str(row.get("name") or ""),
                        str(row.get("domain") or "").lstrip(".").lower(),
                        str(row.get("path") or "/"),
                    )
                ) == str(row.get("value") or "")
                and bool(str(row.get("value") or ""))
                for row in current_cookies
            )
            csdn_credential_bound = (
                csdn_diagnostic["cookie_value"]
                and csdn_diagnostic["auth_cookie"]
                and not csdn_diagnostic["fixed_selector"]
            )
        if self.platform_code == "toutiao":
            # A Toutiao account's GEO label is often its organization name,
            # whereas the editor header shows an author nickname.  Permit
            # that alias only when a captured subject cookie AND a separate
            # authenticated session cookie still exactly match this account's
            # credential snapshot.  A generic login cookie alone is never an
            # account identity signal.
            toutiao_diagnostic["fixed_selector"] = any(
                isinstance(row, dict) and row.get("fixed") is True for row in rows
            )
            toutiao_diagnostic["fixed_author_state"] = _fixed_author_state(
                rows, targets, generic_targets
            )
            expected_cookies = {
                (cookie.name, cookie.domain.lstrip(".").lower(), cookie.path or "/"): cookie.value
                for cookie in self.account.cookies.cookies
                if cookie.name in {"uid_tt", "sessionid", "sid_tt"}
                and cookie.value
                and (
                    cookie.domain.lstrip(".").lower() == "toutiao.com"
                    or cookie.domain.lstrip(".").lower().endswith(".toutiao.com")
                )
            }
            toutiao_diagnostic["snapshot_uid"] = any(
                key[0] == "uid_tt" for key in expected_cookies
            )
            toutiao_diagnostic["snapshot_auth"] = any(
                key[0] in {"sessionid", "sid_tt"} for key in expected_cookies
            )
            try:
                current_cookies = await self.context.cookies()
            except Exception:
                current_cookies = []
            toutiao_diagnostic["current_uid"] = any(
                isinstance(row, dict) and row.get("name") == "uid_tt"
                for row in current_cookies
            )
            for row in current_cookies:
                if not isinstance(row, dict):
                    continue
                key = (
                    str(row.get("name") or ""),
                    str(row.get("domain") or "").lstrip(".").lower(),
                    str(row.get("path") or "/"),
                )
                value = str(row.get("value") or "")
                if not value or expected_cookies.get(key) != value:
                    continue
                if key[0] == "uid_tt":
                    toutiao_diagnostic["uid_match"] = True
                elif key[0] in {"sessionid", "sid_tt"}:
                    toutiao_diagnostic["auth_match"] = True
            toutiao_credential_bound = (
                toutiao_diagnostic["uid_match"]
                and toutiao_diagnostic["auth_match"]
                # A mounted author element with no text is not a conflicting
                # identity.  Keep rejecting a populated, different (or
                # ambiguous) author even when both cookies match.
                and toutiao_diagnostic["fixed_author_state"] in {"absent", "empty", "generic"}
            )
            if enforce and toutiao_diagnostic["fixed_author_state"] in {"different", "ambiguous"}:
                # A generic header may repeat the GEO account label. It must
                # never override a conflicting fixed platform author, even
                # when the cookie pair is still bound to the account snapshot.
                raise DesktopPublishFailure(
                    "desktop_account_validation_failed",
                    toutiao_failure_detail(),
                    "account_validation",
                )
        if enforce and self.platform_code != "sohu" and targets and not any(
            target == signal or (self.platform_code != "csdn" and target in signal)
            for target in targets
            for signal in normalized
        ) and not csdn_credential_bound and not toutiao_credential_bound:
            raise DesktopPublishFailure(
                "desktop_account_validation_failed",
                (
                    csdn_failure_detail()
                    if self.platform_code == "csdn"
                    else (
                        toutiao_failure_detail()
                        if self.platform_code == "toutiao"
                        else "页面未找到目标平台账号身份，Agent 已保持暂停"
                    )
                ),
                "account_validation",
            )
        return tuple(sorted(hashlib.sha256(value.encode("utf-8")).hexdigest() for value in normalized))

    @staticmethod
    def _page_identity(raw: str) -> tuple[str, str, str, str, str]:
        parsed = urlsplit(raw)
        return (
            parsed.scheme.lower(),
            (parsed.hostname or "").lower(),
            parsed.path,
            parsed.query,
            parsed.fragment,
        )

    async def wait_for_agent_control(self) -> None:
        """Wait for the 15-second human idle window and validate recovery."""
        await self.before_write()
        await self.after_write()

    async def wait_for_final_quiet_window(self) -> None:
        """Require a full human-free window before the cloud checkpoint.

        Normal writes may start immediately when no person has interacted with
        the page. Final submission is stricter: even a brand-new session must
        have existed for 15 seconds without trusted input. Any later human
        activity moves the start of this window forward.
        """
        reported_seconds: int | None = None
        observed_generation = self.human_generation
        while True:
            await self.wait_for_agent_control()
            generation = self.human_generation
            if generation != observed_generation:
                self.session.emit(
                    "PublishCoordinator", "agent_step", "agent",
                    "检测到人工操作，自动提交已取消，等待重新校验", 86,
                    {"autoSubmitPhase": "interrupted"},
                )
                observed_generation = generation
                reported_seconds = None
            quiet_since = max(self.control_started_at, self.last_human_observed_at)
            remaining = 15.0 - (time.monotonic() - quiet_since)
            if remaining > 0:
                seconds = max(1, int(remaining + 0.999))
                if reported_seconds is None or (seconds in {10, 5} and seconds != reported_seconds):
                    self.session.emit(
                        "PublishCoordinator", "agent_step", "agent",
                        f"等待无人操作（约 {seconds} 秒）", 86,
                        {"autoSubmitPhase": "quiet_wait", "remainingSeconds": seconds},
                    )
                    reported_seconds = seconds
                await asyncio.sleep(min(remaining, 0.5))
                continue
            await self.validate_page()
            if generation == self.human_generation and not self.last_human_at:
                return
            observed_generation = self.human_generation
            reported_seconds = None

    async def final_countdown(self) -> int | None:
        """Return the generation token after the pre-checkpoint quiet countdown."""
        if self.last_human_at:
            return None
        started = time.monotonic()
        generation = self.human_generation
        rendered = -1
        while time.monotonic() - started < 5.0:
            remaining = max(1, 5 - int(time.monotonic() - started))
            if remaining != rendered:
                rendered = remaining
                self.session.emit(
                    "PublishCoordinator", "agent_step", "agent",
                    f"自动提交安全倒计时：{remaining} 秒", 87,
                    {"autoSubmitPhase": "countdown", "remainingSeconds": remaining},
                )
            await asyncio.sleep(0.2)
            if self.last_human_at or self.human_generation != generation:
                self.session.emit(
                    "PublishCoordinator", "agent_step", "agent",
                    "检测到人工操作，自动提交已取消，等待重新校验", 86,
                    {"autoSubmitPhase": "interrupted"},
                )
                return None
        if self.last_human_at or self.human_generation != generation:
            self.session.emit(
                "PublishCoordinator", "agent_step", "agent",
                "检测到人工操作，自动提交已取消，等待重新校验", 86,
                {"autoSubmitPhase": "interrupted"},
            )
            return None
        return generation

    def arm_final_submit(
        self,
        expected_generation: int | None = None,
        manual_target_selector: str = "",
    ) -> None:
        """Permit the next guarded final-control event after a checkpoint."""
        if self.session.request.opts.dry_run:
            raise RuntimeError("模拟发布禁止放行最终提交控件")
        if self.final_submit_armed or self._current_final_write:
            raise RuntimeError("最终提交动作已经放行，禁止重复授权")
        if expected_generation is not None and (
            self.last_human_at or self.human_generation != expected_generation
        ):
            raise RuntimeError("最终提交倒计时后检测到人工操作，授权已失效")
        self.final_submit_armed = True
        self._final_arm_generation = self.human_generation
        self._manual_final_target_selector = manual_target_selector

    def disarm_final_submit(self) -> None:
        self.final_submit_armed = False
        self._final_arm_generation = -1
        self._manual_final_target_selector = ""


class GatedBrowserObject:
    def __init__(self, target: Any, gate: BrowserActionGate) -> None:
        self.__target = target
        self.__gate = gate

    async def desktop_jianshu_read_note(
        self, note_id: str, notebook_id: str
    ) -> dict[str, str]:
        """Fetch only the current Jianshu draft; never expose a generic API client."""
        if self.__target is not self.__gate.page:
            raise RuntimeError("jianshu_read_target_invalid")
        route = urlsplit(str(self.__target.url or ""))
        if (
            route.scheme != "https" or route.netloc != "www.jianshu.com"
            or not re.fullmatch(r"[0-9]+", note_id)
            or not re.fullmatch(r"[0-9]+", notebook_id)
            or not re.search(rf"(?:^|[/#])notes/{note_id}(?:[/?#&]|$)", str(self.__target.url))
            or not re.search(rf"(?:^|[/#])notebooks/{notebook_id}(?:[/?#&]|$)", str(self.__target.url))
        ):
            raise RuntimeError("jianshu_read_identity_invalid")
        # Fetch in the already authenticated editor origin. A separate API
        # request context can miss the editor's session headers and report a
        # false read failure. Both requests are fixed same-origin GETs.
        result = await self.__target.evaluate(
            """async ({noteId, notebookId}) => {
                const options={method:'GET',credentials:'same-origin',cache:'no-store',redirect:'manual'};
                const get=async path => {
                    try {
                        const response=await fetch(path,options);
                        return {status:response.status,body:await response.json().catch(()=>null)};
                    } catch (_) { return {status:0,body:null}; }
                };
                return {
                    notes:await get(`/author/notebooks/${notebookId}/notes`),
                    content:await get(`/author/notes/${noteId}/content`),
                };
            }""",
            {"noteId": note_id, "notebookId": notebook_id},
        )
        if not isinstance(result, dict):
            raise RuntimeError("jianshu_read_fetch_invalid")
        notes = result.get("notes")
        content = result.get("content")
        if not isinstance(notes, dict) or not isinstance(content, dict):
            raise RuntimeError("jianshu_read_fetch_invalid")
        if notes.get("status") != 200:
            raise RuntimeError("jianshu_read_notes_http")
        if content.get("status") != 200:
            raise RuntimeError("jianshu_read_content_http")
        entries = notes.get("body")
        body = content.get("body")
        if not isinstance(entries, list) or not isinstance(body, dict):
            raise RuntimeError("jianshu_read_shape_invalid")
        matches = [item for item in entries if isinstance(item, dict) and str(item.get("id")) == note_id]
        if len(matches) != 1 or not isinstance(body.get("content"), str):
            raise RuntimeError("jianshu_read_note_invalid")
        return {"title": str(matches[0].get("title") or ""), "content": body["content"]}

    async def desktop_baijia_navigate_editor(self, url: str) -> None:
        if self.__target is not self.__gate.page:
            raise DesktopPublishFailure(
                "desktop_baseline_not_ready", "百家号编辑器导航目标异常，任务已停止",
                "navigation_bootstrap",
            )
        await self.__gate.desktop_baijia_navigate_editor(url)

    async def desktop_baijia_wait_for_load_or_rejection(self) -> None:
        if self.__target is not self.__gate.page:
            raise DesktopPublishFailure(
                "desktop_baseline_not_ready", "百家号编辑器导航目标异常，任务已停止",
                "navigation_bootstrap",
            )
        await self.__gate.desktop_baijia_wait_for_load_or_rejection()

    async def desktop_baijia_guard_preflight(self, awaitable: Any) -> Any:
        if self.__target is not self.__gate.page:
            if inspect.iscoroutine(awaitable):
                awaitable.close()
            raise DesktopPublishFailure(
                "desktop_baseline_not_ready", "百家号编辑器导航目标异常，任务已停止",
                "navigation_bootstrap",
            )
        return await self.__gate.desktop_baijia_guard_preflight(awaitable)

    def __getattr__(self, name: str) -> Any:
        attr = getattr(self.__target, name)
        if not callable(attr):
            return _wrap_browser_value(attr, self.__gate)

        def guarded_call(*args: Any, **kwargs: Any) -> Any:
            # Patchright exposes some asynchronous API methods through wrappers
            # that inspect.iscoroutinefunction() reports as synchronous. Detect
            # the returned awaitable instead; otherwise those writes would
            # bypass BrowserActionGate entirely.
            result = attr(*args, **kwargs)
            if not inspect.isawaitable(result):
                return _wrap_browser_value(result, self.__gate)

            async def await_result() -> Any:
                # Publishers receive only this proxy. Unknown browser methods
                # fail safe as writes; only the fixed read allowlist bypasses
                # the single-writer token.
                if name not in _READ_METHODS:
                    selector = _browser_target_selector(self.__target)
                    if selector:
                        self.__gate.set_expected_target(selector)
                    try:
                        await self.__gate.before_write(name, args, self.__target)
                    except BaseException:
                        if inspect.iscoroutine(result):
                            result.close()
                        raise
                    try:
                        return _wrap_browser_value(await result, self.__gate)
                    finally:
                        await self.__gate.after_write()
                return _wrap_browser_value(await result, self.__gate)

            return await_result()

        return guarded_call


def _wrap_browser_value(value: Any, gate: BrowserActionGate) -> Any:
    if value is None or isinstance(value, (str, bytes, int, float, bool)):
        return value
    if isinstance(value, list):
        return [_wrap_browser_value(item, gate) for item in value]
    if isinstance(value, tuple):
        return tuple(_wrap_browser_value(item, gate) for item in value)
    if isinstance(value, dict):
        return {key: _wrap_browser_value(item, gate) for key, item in value.items()}
    module = type(value).__module__
    if "playwright" in module or "patchright" in module:
        return GatedBrowserObject(value, gate)
    return value


def _browser_target_selector(target: Any) -> str:
    """Best-effort CSS binding for expected events from Locator writes."""
    selector = str(
        getattr(target, "_selector", "")
        or getattr(getattr(target, "_impl_obj", None), "_selector", "")
        or ""
    ).strip()
    if (
        not selector
        or "internal:" in selector
        # Locator.first/nth and frame composition use Playwright's ``>>``
        # syntax, which is not valid inside Element.closest(). Returning it to
        # the page guard would misclassify the Agent's own event as human.
        or ">>" in selector
        or ":has-text(" in selector
        or ":text-is(" in selector
        or selector.startswith("text=")
    ):
        return ""
    return selector[:500]


def _dom_final_selector_rules(platform_code: str) -> tuple[dict[str, Any], ...]:
    """Convert fixed Playwright text selectors into DOM-safe guard rules."""
    rules: list[dict[str, Any]] = []
    rule = _EDITOR_RULES[platform_code]
    for rule_key, blocked in (("blocked_final", True), ("final", False)):
        for selector in rule.get(rule_key, ()):
            inner = selector.split(">>>", 1)[-1].strip()
            text_match = re.search(r":(?:has-text|text-is)\((['\"])(.*?)\1\)$", inner)
            label = "".join(text_match.group(2).split()) if text_match else ""
            css = inner[: text_match.start()].strip() if text_match else inner
            if not css or ">>" in css or ":has-text(" in css or ":text-is(" in css:
                raise RuntimeError("最终控件缺少可用于浏览器守卫的固定选择器")
            rules.append({"selector": css, "label": label, "blocked": blocked})
    return tuple(rules)


def _normalize_identity(value: Any) -> str:
    return re.sub(r"\s+", "", str(value or "")).strip().casefold()


async def _zhihu_avatar_api_name_relation(page: Any, selectors: list[str]) -> str:
    """Read-only comparison; never return the API name or fixed avatar alt."""
    try:
        relation = await page.evaluate(_ZHIHU_AVATAR_API_NAME_RELATION_JS, selectors)
    except Exception:  # noqa: BLE001 - diagnostics must not change the identity gate
        return "unavailable"
    return relation if relation in {"equal", "different", "unavailable"} else "unavailable"


async def _zhihu_identity_diagnostic(
    page: Any,
    selectors: list[str],
    targets: set[str],
    fixed_names: set[str],
    generic_targets: set[str],
) -> str:
    """Describe a failed fixed-avatar check without returning account data."""
    target_present = int(bool(targets))
    unknown = (
        f"zhihu_identity:target_present={target_present},fixed_dom=u,visible=u,"
        "nonempty_alt=u,state=probe_error"
    )
    try:
        shape = await page.evaluate(_ZHIHU_IDENTITY_SHAPE_JS, selectors)
    except Exception:  # noqa: BLE001 - diagnostics must preserve the original failure
        return unknown
    if not isinstance(shape, dict):
        return unknown
    counts = (shape.get("fixed"), shape.get("visible"), shape.get("nonemptyAlt"))
    if any(type(value) is not int or value not in (0, 1, 2) for value in counts):
        return unknown
    fixed_count, visible_count, alt_count = counts
    if visible_count > fixed_count or alt_count > visible_count:
        return unknown
    if fixed_count == 0:
        state = "absent"
    elif visible_count == 0:
        state = "hidden"
    elif alt_count == 0 or not fixed_names:
        # Generic labels are not author identities.
        state = "empty"
    elif alt_count == 2 or len(fixed_names - generic_targets) != 1:
        state = "ambiguous"
    elif targets and not fixed_names.isdisjoint(targets):
        state = "match"
    else:
        state = "different"
    def bucket(value: int) -> str:
        return "2+" if value == 2 else str(value)

    return (
        f"zhihu_identity:target_present={target_present},"
        f"fixed_dom={bucket(fixed_count)},visible={bucket(visible_count)},"
        f"nonempty_alt={bucket(alt_count)},state={state}"
    )


def _fixed_author_state(
    rows: list[Any], targets: set[str], generic_targets: set[str]
) -> str:
    """Classify a fixed author region without exposing its text in diagnostics."""
    fixed_rows = [
        row for row in rows if isinstance(row, dict) and row.get("fixed") is True
    ]
    if not fixed_rows:
        return "absent"
    names = {
        _normalize_identity(row.get("text")) for row in fixed_rows
    } - {""}
    if not names:
        return "empty"
    authors = names - generic_targets
    if not authors:
        return "generic"
    if len(authors) != 1:
        return "ambiguous"
    return "target" if not authors.isdisjoint(targets) else "different"


def _agent_event_budget(action_name: str, action_args: tuple[Any, ...] = ()) -> dict[str, int]:
    """Expected trusted DOM events for one Playwright atomic write.

    Trusted events outside this narrow budget are treated as human activity
    even while an atomic action is finishing. This cannot make two writers
    concurrent; it only ensures unexpected events remain observable.
    """
    if action_name in {"type", "press_sequentially"}:
        count = max(1, min(len(str(action_args[0])) if action_args else 1, 4096))
        return {"keydown": count, "keypress": count, "keyup": count, "input": count}
    if action_name == "press":
        # Playwright expands a shortcut such as ``Control+a`` into trusted
        # keydown(Control), keydown(a), keyup(a), keyup(Control).  Treating it
        # as one key event consumes only the modifier and then misclassifies
        # the Agent's base-key event as human input.  Count each declared
        # modifier plus one base key.  The primitive lasts only milliseconds;
        # the one-event budgets for keypress/input/change/submit retain the
        # existing cross-editor compatibility without opening a second write.
        shortcut = str(action_args[0] if action_args else "")
        modifiers = {
            token.casefold()
            for token in shortcut.split("+")[:-1]
            if token.strip()
        }
        modifier_names = {
            "alt",
            "control",
            "controlormeta",
            "meta",
            "shift",
        }
        key_events = 1 + len(modifiers & modifier_names)
        return {
            "keydown": key_events,
            "keypress": 1,
            "keyup": key_events,
            "input": 1,
            "change": 1,
            "submit": 1,
        }
    if action_name == "insert_text":
        # CDP ``Input.insertText`` emits one trusted input event without the
        # keydown/keypress/keyup sequence.  Toutiao uses it only as a
        # compatibility fallback when the editor rejects a synthetic HTML
        # paste.  Without this exact budget the Agent's own fallback would be
        # reported as human activity and park the task after it had already
        # modified the editor.
        return {"input": 1}
    return {
        "click": {
            "pointerdown": 1,
            "mousedown": 1,
            "pointerup": 1,
            "mouseup": 1,
            "click": 1,
            "input": 1,
            "change": 1,
            "submit": 1,
        },
        "dblclick": {
            "pointerdown": 2,
            "mousedown": 2,
            "pointerup": 2,
            "mouseup": 2,
            "click": 2,
            "submit": 1,
        },
        "check": {
            "pointerdown": 1,
            "mousedown": 1,
            "pointerup": 1,
            "mouseup": 1,
            "click": 1,
            "input": 1,
            "change": 1,
        },
        "uncheck": {
            "pointerdown": 1,
            "mousedown": 1,
            "pointerup": 1,
            "mouseup": 1,
            "click": 1,
            "input": 1,
            "change": 1,
        },
        "tap": {
            "touchstart": 1,
            "touchend": 1,
            "pointerdown": 1,
            "pointerup": 1,
            "click": 1,
        },
        "down": {"pointerdown": 1, "mousedown": 1},
        "up": {"pointerup": 1, "mouseup": 1, "click": 1, "submit": 1},
        "fill": {"input": 1},
        "clear": {"input": 1},
        "select_option": {"input": 1, "change": 1},
        "set_input_files": {"input": 1, "change": 1},
    }.get(action_name, {})


def _agent_event_contract(
    action_name: str,
    action_args: tuple[Any, ...],
    pointer: tuple[float, float] | None,
    target: str = "",
) -> dict[str, Any]:
    """Bind expected events to a target and/or pointer where APIs expose it.

    Human input has priority outside the currently executing browser primitive.
    Inside one atomic primitive, browser events do not carry an actor identity;
    target and coordinate binding minimize accidental attribution, but that one
    primitive is the documented non-preemptible boundary.
    """
    point = None
    if action_name in {"down", "up"} and pointer is not None:
        point = {"x": pointer[0], "y": pointer[1]}
    return {
        "events": _agent_event_budget(action_name, action_args),
        "target": target,
        "point": point,
    }


def _preflight_request(request: PublishRequest) -> None:
    if request.account.id <= 0 or request.article.id <= 0:
        raise ValueError("账号或文章标识无效")
    if request.account.platform_code != request.platform_code:
        raise ValueError("任务平台与账号平台不一致")
    if not request.article.title.strip() or not request.article.content.strip():
        raise ValueError("文章标题和正文不能为空")
    if not request.account.cookies.cookies:
        raise ValueError("账号登录态为空")
    if request.opts.schedule_at:
        raise ValueError("桌面发布暂不支持预约排期，已阻止提前发布")
    if request.platform_code == "eastmoney" and (
        bk.summarize_markdown_structure(request.article.content).image
        or request.article.inline_images
    ):
        raise EastmoneyInlineImagesUnsupported()


async def _baijia_editor_diagnostic(page: Any) -> str:
    """Return bounded presence bits for a missing Baijiahao editor control.

    This is a read-only failure hint. It cannot select an alternate editor or
    change the fail-closed baseline decision.
    """
    selectors = (
        ("root", "#root > *"),
        ("wrapper", '[data-testid="news-title-input"]'),
        ("editable", '[contenteditable="true"]'),
        ("title_input", 'input[placeholder*="标题"]'),
        ("body_frame", "iframe#ueditor_0"),
        ("body_view", "body.view"),
        ("submit", 'button[data-testid="publish-btn"]'),
    )
    bits: list[str] = []
    probe_error = False
    for name, selector in selectors:
        try:
            present = await page.locator(selector).count() > 0
        except Exception:  # noqa: BLE001 diagnostic must never mask baseline failure
            present = False
            probe_error = True
        bits.append(f"{name}={int(present)}")
    bits.append(f"probe_error={int(probe_error)}")
    return "[baijia_editor:" + ",".join(bits) + "]"


def _validate_local_assets(raw_assets: Any, article: Article) -> tuple[dict[str, Any], ...]:
    assets = raw_assets if isinstance(raw_assets, list) else []
    expected_paths = {
        os.path.abspath(path)
        for path in ([article.cover_local_path] + list(article.inline_images.values()))
        if str(path or "").strip()
    }
    if len(assets) != len(expected_paths):
        raise ValueError("素材清单与文章本地文件不一致")
    seen_ids: set[str] = set()
    seen_paths: set[str] = set()
    task_directory = ""
    total = 0
    verified: list[dict[str, Any]] = []
    for item in assets:
        if not isinstance(item, dict):
            raise ValueError("素材清单格式无效")
        asset_id = str(item.get("id") or "").strip()
        raw_path = str(item.get("path") or "").strip()
        path = os.path.abspath(raw_path) if raw_path else ""
        expected_sha = str(item.get("sha256") or "").strip().lower()
        try:
            declared_size = int(item.get("size") or 0)
        except (TypeError, ValueError) as exc:
            raise ValueError("素材文件大小字段无效") from exc
        if not asset_id or asset_id in seen_ids or not path or not os.path.isabs(path):
            raise ValueError("素材标识或路径无效")
        seen_ids.add(asset_id)
        try:
            info = os.lstat(path)
        except OSError as exc:
            raise ValueError("素材文件不存在") from exc
        if stat.S_ISLNK(info.st_mode) or not stat.S_ISREG(info.st_mode):
            raise ValueError("素材必须是普通文件且不能是符号链接")
        if info.st_size <= 0 or info.st_size > _MAX_ASSET_BYTES or info.st_size != declared_size:
            raise ValueError("素材文件大小无效")
        parent = os.path.dirname(path)
        if not task_directory:
            task_directory = parent
        elif parent != task_directory:
            raise ValueError("任务素材必须位于同一隔离目录")
        digest, verified_size = _hash_regular_file(path, info)
        if len(expected_sha) != 64 or digest != expected_sha:
            raise ValueError("素材 SHA-256 校验失败")
        total += info.st_size
        if total > _MAX_TASK_ASSET_BYTES:
            raise ValueError("任务素材总大小超过限制")
        seen_paths.add(path)
        verified.append(
            {"id": asset_id, "path": path, "sha256": digest, "size": verified_size}
        )
    if seen_paths != expected_paths:
        raise ValueError("素材清单未覆盖文章全部本地文件")
    return tuple(sorted(verified, key=lambda item: (item["id"], item["path"])))


def _hash_regular_file(path: str, before: os.stat_result) -> tuple[str, int]:
    """Hash one immutable-looking regular file without following symlinks."""
    flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0)
    try:
        descriptor = os.open(path, flags)
    except OSError as exc:
        raise ValueError("素材文件无法安全打开") from exc
    digest = hashlib.sha256()
    try:
        opened = os.fstat(descriptor)
        if not stat.S_ISREG(opened.st_mode) or (
            opened.st_dev,
            opened.st_ino,
        ) != (before.st_dev, before.st_ino):
            raise ValueError("素材文件在校验期间发生变化")
        with os.fdopen(descriptor, "rb", closefd=False) as source:
            for chunk in iter(lambda: source.read(1024 * 1024), b""):
                digest.update(chunk)
        after = os.fstat(descriptor)
        if (
            after.st_size != opened.st_size
            or after.st_mtime_ns != opened.st_mtime_ns
            or after.st_ctime_ns != opened.st_ctime_ns
        ):
            raise ValueError("素材文件在校验期间发生变化")
        return digest.hexdigest(), after.st_size
    finally:
        os.close(descriptor)


async def _selector_exists(page: Any, selectors: list[str]) -> bool:
    for selector in selectors:
        try:
            if ">>>" in selector:
                frame_selector, inner_selector = [item.strip() for item in selector.split(">>>", 1)]
                if await page.frame_locator(frame_selector).locator(inner_selector).count() > 0:
                    return True
            elif await page.locator(selector).count() > 0:
                return True
        except Exception:  # noqa: BLE001 fixed fallback selector
            continue
    return False


class PreflightAgent:
    """Deterministic task, page and final-form safety checks."""

    name = "PreflightAgent"

    def validate_request(self, request: PublishRequest) -> None:
        _preflight_request(request)

    async def validate_page(self, gate: "BrowserActionGate") -> None:
        await gate.validate_page()

    async def establish_baseline(
        self,
        gate: "BrowserActionGate",
        timeout_s: float = 35.0,
    ) -> None:
        """Establish the editor identity before any form-changing operation."""
        deadline = time.monotonic() + timeout_s
        while not gate._baseline_ready and time.monotonic() < deadline:
            await gate.wait_for_baijia_navigation_resolution()
            if gate.platform_code == "baijiahao" and gate._baijia_first_rejected_gate != "none":
                raise DesktopPublishFailure(
                    "desktop_baseline_not_ready",
                    "百家号编辑器出现来源未获证的导航，任务已停止",
                    "navigation_bootstrap",
                )
            if gate._baijia_bootstrap_limit_hit:
                await gate.validate_page()
            epoch = gate._next_baseline_capture_epoch()
            await gate._capture_stable_baseline(
                gate._navigation_revision, epoch, "bootstrap"
            )
            if gate._baseline_ready:
                break
            await asyncio.sleep(0.25)
        await gate.wait_for_baijia_navigation_resolution()
        await gate.validate_page()

    async def fingerprint(
        self,
        page: Any,
        session: PublishSession,
        publisher: Any = None,
    ) -> tuple[str, str]:
        await _validate_final_submit_ready(page, session.request.platform_code)
        if session.request.platform_code == "jianshu":
            if publisher is None:
                raise RuntimeError("简书发布器缺少草稿保存校验，Agent 已停止")
            await publisher.desktop_validate_saved_body(
                page, session.request.article
            )
        if session.request.platform_code in _EDITOR_SNAPSHOT_PLATFORMS:
            snapshot_args = (
                page, session.request.platform_code, session.request.article.id,
                session.asset_manifest,
            )
            if session.request.platform_code == "eastmoney":
                digest, submitted_title = await _content_snapshot(
                    *snapshot_args, eastmoney_session=session
                )
            else:
                digest, submitted_title = await _content_snapshot(*snapshot_args)
            session.editor_snapshot_digest = digest
            if session.request.platform_code == "zhihu":
                if publisher is None:
                    raise RuntimeError("知乎发布器缺少编辑器内容校验，Agent 已停止")
                await publisher.desktop_validate_editor_content(
                    page, session.request.article, submitted_title
                )
            elif session.request.platform_code != "eastmoney" and session.human_control_mode == "parallel":
                await _validate_auto_editor_content(page, session, submitted_title)
            return digest, submitted_title
        return _task_input_snapshot(session)


async def _validate_auto_editor_content(
    page: Any,
    session: PublishSession,
    submitted_title: str,
) -> None:
    """Require the automatic path to match the assigned article before checkpoint.

    Manual final permits deliberate human edits. Automatic final cannot infer
    consent for a changed title, lost text, or missing inline media.
    """
    request = session.request
    if submitted_title != " ".join(request.article.title.split()):
        raise RuntimeError("页面标题与派发文章不一致，自动提交已停止")
    body_markup = await _read_first_editor_markup(
        page, list(_EDITOR_RULES[request.platform_code]["body"])
    )
    expected = bk.summarize_markdown_structure(request.article.content)
    actual = bk.summarize_html_structure(body_markup)
    # The shared normalizer ignores rich-editor whitespace and zero-width
    # markers, but any missing, reordered or substituted visible character
    # must stop the automatic path.
    if bk.text_coverage(expected, actual) != 1.0:
        raise RuntimeError("页面正文与派发文章不一致，自动提交已停止")
    if actual.image != expected.image:
        raise RuntimeError("页面正文插图数量不一致，自动提交已停止")
    if expected.image and (
        not actual.image_order_fingerprint
        or actual.image_anchor_fingerprint != expected.image_anchor_fingerprint
    ):
        raise RuntimeError("页面正文插图位置或来源不可核验，自动提交已停止")
    if expected.link != actual.link or (
        expected.link and (
            not expected.link_target_fingerprint
            or actual.link_target_fingerprint != expected.link_target_fingerprint
        )
    ):
        raise RuntimeError("页面正文链接与派发文章不一致，自动提交已停止")


def _validate_eastmoney_editor_content(
    session: PublishSession, submitted_title: str, body_markup: str
) -> None:
    """Compare one captured editor state with Eastmoney's no-link payload."""
    from .publishers import formkit as fk

    article = session.request.article
    if submitted_title != " ".join(article.title.split()):
        raise RuntimeError("东方财富页面标题与派发文章不一致，已停止")
    expected_markdown = fk.without_external_links(fk.without_images(article.content or ""))
    expected = bk.summarize_markdown_structure(expected_markdown)
    actual = bk.summarize_html_structure(body_markup)
    if bk.text_coverage(expected, actual) != 1.0:
        raise RuntimeError("东方财富页面正文与去外链后的派发文章不一致，已停止")
    expected_images = bk.summarize_markdown_structure(article.content or "").image
    staged_images = len(fk.local_image_paths(article, limit=32, include_cover=False))
    if expected_images or staged_images or actual.image:
        raise RuntimeError("东方财富正文图片尚无法逐张核验，已停止")
    if actual.link:
        raise RuntimeError("东方财富页面正文仍包含外链，已停止")


def _task_input_snapshot(session: PublishSession) -> tuple[str, str]:
    """Bind the checkpoint to its task input without reading the editor body."""
    request = session.request
    title = " ".join(request.article.title.split())
    if not title or not request.article.content.strip():
        raise RuntimeError("文章标题或正文输入为空，最终提交已停止")
    payload = json.dumps(
        {
            "version": "task_input_v1",
            "articleId": request.article.id,
            "accountId": request.account.id,
            "recordId": request.opts.record_id,
            "platform": request.platform_code,
            "taskChallenge": session.task_challenge,
            "title": title,
            "contentSha256": hashlib.sha256(request.article.content.encode("utf-8")).hexdigest(),
            "summarySha256": hashlib.sha256(request.article.summary.encode("utf-8")).hexdigest(),
            "assetManifest": [
                {
                    "id": str(item.get("id") or ""),
                    "sha256": str(item.get("sha256") or "").lower(),
                    "size": int(item.get("size") or 0),
                }
                for item in session.asset_manifest
            ],
        },
        ensure_ascii=False,
        sort_keys=True,
        separators=(",", ":"),
    )
    return hashlib.sha256(payload.encode("utf-8")).hexdigest(), title


class AssetAgent:
    """Verify the signed files staged by the Go coordinator.

    The child Agent intentionally accepts only local paths and hashes. The Go
    main Agent owns the authenticated asset stream, so this component cannot
    call cloud task or asset APIs even though it owns all independent file
    validation before upload and immediately before final submission.
    """

    name = "AssetAgent"

    def validate(
        self,
        raw_assets: Any,
        article: Article,
    ) -> tuple[dict[str, Any], ...]:
        return _validate_local_assets(raw_assets, article)

    def revalidate(self, session: PublishSession) -> tuple[dict[str, Any], ...]:
        return _validate_local_assets(list(session.asset_manifest), session.request.article)


@dataclass(frozen=True)
class PlatformPublisherAgent:
    """One fixed platform state machine; never discovers selectors dynamically."""

    platform_code: str

    @property
    def name(self) -> str:
        return f"{self.platform_code}PublisherAgent"

    def create_publisher(self) -> Any:
        return registry.get(self.platform_code)

    async def bootstrap_editor(
        self,
        page: Any,
        publisher: Any,
        account: Account | None = None,
        article: Article | None = None,
    ) -> None:
        """Enter the platform editor through its fixed, bounded entry flow."""
        account = account or getattr(page, "_geo_desktop_account", None)
        article = article or getattr(page, "_geo_desktop_article", None)
        module = _PUBLISHER_MODULES.get(self.platform_code)
        prepare = getattr(publisher, "desktop_prepare_editor", None)
        if prepare is None and module is not None:
            prepare = getattr(module, "desktop_prepare_editor", None)
        if callable(prepare) and account is not None and article is not None:
            parameter_count = len(inspect.signature(prepare).parameters)
            if parameter_count == 2:
                await prepare(page, account)
            elif parameter_count == 3:
                await prepare(page, account, article)
            else:
                raise DesktopPublishFailure(
                    "desktop_baseline_not_ready",
                    "平台编辑器入口参数不符合安全契约，任务已停止",
                    "navigation_bootstrap",
                )
            if not _editor_url_matches(self.platform_code, str(page.url or ""), account):
                raise DesktopPublishFailure(
                    "desktop_baseline_not_ready",
                    _editor_bootstrap_failure_message(
                        self.platform_code, str(page.url or ""), account
                    ),
                    "navigation_bootstrap",
                )
            return
        url_builder = getattr(publisher, "desktop_editor_url", None)
        if url_builder is None and module is not None:
            url_builder = getattr(module, "desktop_editor_url", None)
        editor_url = str(
            url_builder(account) if callable(url_builder) and account is not None
            else getattr(publisher, "editor_url", "") or ""
        ).strip()
        if not editor_url:
            raise DesktopPublishFailure(
                "desktop_baseline_not_ready",
                "平台发布器缺少固定编辑器地址，任务已停止",
                "navigation_bootstrap",
            )
        try:
            await page.goto(editor_url, wait_until="commit", timeout=30000)
        except Exception as exc:
            current_url = str(getattr(page, "url", "") or "").strip()
            if not current_url or current_url == "about:blank":
                raise DesktopPublishFailure(
                    "desktop_baseline_not_ready",
                    "无法打开平台编辑器，任务已停止",
                    "navigation_bootstrap",
                ) from exc
        try:
            await page.wait_for_load_state("load", timeout=25000)
        except Exception:  # noqa: BLE001 editor structure is authoritative
            pass
        if account is not None and not _editor_url_matches(
            self.platform_code, str(page.url or ""), account
        ):
            raise DesktopPublishFailure(
                "desktop_baseline_not_ready",
                _editor_bootstrap_failure_message(
                    self.platform_code, str(page.url or ""), account
                ),
                "navigation_bootstrap",
            )

    async def publish(
        self,
        page: Any,
        request: PublishRequest,
        on_step: Any,
        publisher: Any | None = None,
    ) -> PublishResult:
        publisher = publisher or self.create_publisher()
        parameters = inspect.signature(publisher.publish).parameters
        kwargs: dict[str, Any] = {}
        if "on_step" in parameters:
            kwargs["on_step"] = on_step
        return await publisher.publish(
            page,
            request.account,
            request.article,
            request.opts,
            **kwargs,
        )


class ResultVerifierAgent:
    """Convert only deterministic platform evidence into a success result."""

    name = "ResultVerifierAgent"
    _IDLESS_ACCEPTANCE_RECEIPTS = {
        "csdn": "publish_api_accepted",
        "baijiahao": "scoped_success_ui",
        "toutiao": "publish_api_accepted",
        "eastmoney": "publish_api_accepted",
    }

    def verify(self, session: PublishSession, result: PublishResult) -> None:
        if session.request.opts.dry_run:
            if result.platform_post_id != "dry-run":
                raise RuntimeError("dry-run 发布器返回了非演练结果")
            if session.checkpoint_requested or session.checkpoint_confirmed or session.final_submit_dispatched:
                raise RuntimeError("dry-run 不得请求检查点或执行最终提交")
            if not any(event.event_type == "editor_ready" for event in session.events):
                raise RuntimeError("dry-run 缺少已验证的编辑器就绪证据")
            return
        if not session.checkpoint_confirmed:
            raise RuntimeError("发布器未执行最终提交检查点，结果禁止确认为成功")
        if (
            result.submission_receipt is not None
            and self._IDLESS_ACCEPTANCE_RECEIPTS.get(session.request.platform_code)
            == result.submission_receipt
            and session.final_submit_dispatched
            and result.error_code is None
            and not result.platform_post_id
            and not result.url
            and not result.preview_url
        ):
            # These publisher-specific receipts are bound to this final action:
            # the CSDN/Toutiao/Eastmoney API business response or Baijiahao's
            # newly appeared, unique success modal. Acceptance does not mean
            # that moderation finished or a public article URL exists.
            return
        evidence_id, canonical_url = stable_success_evidence(
            session.request.platform_code,
            result.platform_post_id,
            result.url or result.preview_url,
        )
        if not evidence_id:
            raise RuntimeError("平台未返回稳定文章 ID 或可安全规范化的平台链接，发布结果按未知处理")
        result.platform_post_id = evidence_id
        if result.url:
            result.url = canonical_url
        elif result.preview_url:
            result.preview_url = canonical_url


_FIXED_PLATFORM_AGENTS = {
    code: PlatformPublisherAgent(code)
    for code in sorted(_SUPPORTED)
}


class DesktopPublishAgents:
    def __init__(self, pool: BrowserPool) -> None:
        self.pool = pool
        self.session: PublishSession | None = None
        self.preflight_agent = PreflightAgent()
        self.asset_agent = AssetAgent()
        self.platform_agents = _FIXED_PLATFORM_AGENTS
        self.result_verifier_agent = ResultVerifierAgent()

    async def start(self, params: dict[str, Any]) -> dict[str, Any]:
        if self.session is not None and not self.session.closed:
            raise ValueError("已有桌面发布任务正在执行")
        session_id = str(params.get("sessionId") or "").strip()
        platform_code = str(params.get("platformCode") or "").strip()
        if not session_id or platform_code not in _SUPPORTED:
            raise ValueError("桌面发布任务或平台无效")
        raw = {
            "platform_code": platform_code,
            "account": params.get("account"),
            "article": params.get("article"),
            "opts": {
                "dry_run": bool(params.get("dryRun")),
                "desktop_execution": True,
                "declare_ai_generated": bool(params.get("declareAiGenerated")),
                "schedule_at": params.get("scheduleAt") or None,
            },
        }
        request = PublishRequest.model_validate(raw)
        self.preflight_agent.validate_request(request)
        task_challenge = str(params.get("taskChallenge") or "")
        human_control_mode = str(
            params.get("humanControlMode")
            or ("parallel" if request.opts.dry_run else "manual_final")
        ).strip()
        if human_control_mode not in {"parallel", "pause", "manual_final"}:
            raise ValueError("人工协作模式无效")
        if not request.opts.dry_run and not task_challenge.strip():
            raise ValueError("真实发布任务缺少检查点 challenge")
        if request.opts.dry_run and task_challenge:
            raise ValueError("模拟发布任务不得携带检查点 challenge")
        session = PublishSession(
            session_id=session_id,
            request=request,
            task_challenge=task_challenge,
            human_control_mode=human_control_mode,
            raw_assets=params.get("assets"),
        )
        session.emit("PreflightAgent", "agent_started", "agent", "检查发布任务", 1)
        self.session = session
        session.task = asyncio.create_task(self._run(session), name=f"desktop-publish-{session_id}")
        return self._status(session, 0)

    async def status(self, session_id: str, after_sequence: int = 0) -> dict[str, Any]:
        session = self._require(session_id)
        return self._status(session, after_sequence)

    async def checkpoint_ack(self, session_id: str) -> dict[str, bool]:
        session = self._require(session_id)
        if not session.checkpoint_requested:
            raise ValueError("当前任务未请求最终提交检查点")
        session.checkpoint_confirmed = True
        session.checkpoint_event.set()
        return {"ok": True}

    async def toutiao_preflight_ack(self, session_id: str) -> dict[str, bool]:
        session = self._require(session_id)
        if (
            session.request.platform_code != "toutiao"
            or not session.request.opts.dry_run
            or not session.toutiao_recheck_requested
            or session.toutiao_recheck_approved
            or session.status != "running"
            or session.control_mode != "agent"
        ):
            raise ValueError("头条二次预检当前不可确认")
        session.toutiao_recheck_approved = True
        session.toutiao_recheck_event.set()
        return {"ok": True}

    async def pause(self, session_id: str, reason: str = "") -> dict[str, bool]:
        session = self._require(session_id)
        if session.gate is None:
            session.control_mode = "paused"
            session.emit("PublishCoordinator", "control_changed", "paused", reason or "主 Agent 请求暂停", session.progress_percent)
        else:
            await session.gate.pause(reason or "主 Agent 请求暂停")
        return {"ok": True}

    async def resume(self, session_id: str) -> dict[str, bool]:
        session = self._require(session_id)
        if session.gate is None:
            session.control_mode = "agent"
        else:
            await session.gate.resume()
        return {"ok": True}

    async def cancel(self, session_id: str) -> dict[str, bool]:
        session = self._require(session_id)
        if session.task is not None and not session.task.done():
            session.task.cancel()
        return {"ok": True}

    async def close(self, session_id: str) -> dict[str, bool]:
        session = self._require(session_id)
        session.closed = True
        if session.task is not None and not session.task.done():
            session.task.cancel()
            try:
                await session.task
            except (asyncio.CancelledError, Exception):  # noqa: BLE001
                pass
        if session.gate is not None:
            await session.gate.close()
        if session.page is not None and not session.page.is_closed():
            await session.page.close()
        self.session = None
        return {"ok": True}

    async def shutdown(self) -> None:
        session = self.session
        if session is None:
            return
        session.closed = True
        if session.task is not None and not session.task.done():
            session.task.cancel()
            try:
                await session.task
            except (asyncio.CancelledError, Exception):  # noqa: BLE001
                pass
        self.session = None

    def _require(self, session_id: str) -> PublishSession:
        if self.session is None or self.session.session_id != session_id:
            raise ValueError("桌面发布会话不存在")
        return self.session

    def _status(self, session: PublishSession, after_sequence: int) -> dict[str, Any]:
        result = None
        if session.result is not None:
            raw_result = session.result.model_dump(mode="json")
            result = {
                "url": raw_result.get("url") or "",
                "previewUrl": raw_result.get("preview_url") or "",
                "platformPostId": raw_result.get("platform_post_id") or "",
                "submissionReceipt": raw_result.get("submission_receipt") or "",
                "publishedAt": raw_result.get("published_at") or "",
                "errorCode": raw_result.get("error_code") or "",
                "errorDetail": raw_result.get("error_detail") or "",
            }
        return {
            "sessionId": session.session_id,
            "status": session.status,
            "controlMode": session.control_mode,
            "currentAgent": session.current_agent,
            "currentStep": session.current_step,
            "progressPercent": session.progress_percent,
            "checkpointRequested": session.checkpoint_requested and not session.checkpoint_confirmed,
            "events": [
                {
                    "sequence": event.sequence,
                    "agentName": event.agent_name,
                    "eventType": event.event_type,
                    "controlMode": event.control_mode,
                    "currentStep": event.current_step,
                    "progressPercent": event.progress_percent,
                    "payload": event.payload,
                    "occurredAt": event.occurred_at,
                }
                for event in session.events
                if event.sequence > after_sequence
            ],
            "result": result,
        }

    async def _run(self, session: PublishSession) -> None:
        request = session.request
        diagnostic_trace = (
            bk.start_pre_submit_trace() if request.platform_code == "toutiao" else None
        )
        lease = None
        page = None
        publisher = None
        diagnostic_phase = "setup"
        try:
            _register_supported_publishers()
            platform_agent = self.platform_agents[request.platform_code]
            publisher = platform_agent.create_publisher()
            # Desktop publishing is a visible, user-resizable browser.  Do not
            # install Playwright device metrics: the page must follow the real
            # native window on both macOS and Windows.
            lease = await self.pool.acquire(request.account.id, "", no_viewport=True)
            await lease.context.apply_cookies(_cookies_to_playwright(request.account))
            page = await lease.context.new_page()
            adapt_window = getattr(getattr(lease, "slot", None), "adapt_native_window", None)
            if adapt_window is not None:
                await adapt_window(page, strict=True)
            session.page = page
            init_script = _storage_init_script(request.account)
            if init_script:
                await page.add_init_script(init_script)
            gate = BrowserActionGate(session, page, request.account)
            session.gate = gate
            if request.platform_code == "csdn":
                gate._observe_csdn_continuity("not_checked")
            if request.platform_code == "toutiao" and request.opts.dry_run:
                # The reviewed list probe uses this dedicated sidecar page
                # before opening an editor that can auto-save a draft. Install
                # the editor action guard immediately after clearance so its
                # navigation baseline cannot be set to a management list.
                diagnostic_phase = "toutiao_list_preflight"
                list_check = await inspect_toutiao_no_duplicate(
                    page,
                    request.account.platform_subject_hash,
                    request.article.title,
                )
                if list_check.code not in {
                    "clear", "extractor_unavailable", "identity_unverified",
                    "filter_unverified", "pagination_incomplete", "page_changed",
                    "duplicate_row", "duplicate_title", "wrong_route",
                    "page_unavailable", "row_unverified",
                }:
                    raise DesktopPublishFailure(
                        "desktop_pre_submit_validation_failed",
                        "头条列表核验返回未知结果，已在写入前停止",
                        "dry_run_validation",
                    )
                session.observe(
                    self.preflight_agent.name,
                    "toutiao_list_preflight",
                    {
                        "code": list_check.code,
                        "pages_checked": min(100, max(0, list_check.pages_checked)),
                        "rows_seen": min(1000, max(0, list_check.rows_seen)),
                    },
                )
                if list_check.code != "clear":
                    raise DesktopPublishFailure(
                        "desktop_pre_submit_validation_failed",
                        f"头条列表核验未通过 [{list_check.code}]，已在写入前停止",
                        "dry_run_validation",
                    )
                # The native client must repeat its signed system preflight
                # after the complete list walk. Pause/resume does not release
                # this separate one-shot gate.
                session.toutiao_recheck_requested = True
                session.observe(
                    self.preflight_agent.name,
                    "toutiao_system_recheck_requested",
                    {"code": "required"},
                )
                try:
                    await asyncio.wait_for(session.toutiao_recheck_event.wait(), timeout=45)
                except asyncio.TimeoutError as exc:
                    raise DesktopPublishFailure(
                        "desktop_pre_submit_validation_failed",
                        "头条系统二次预检未确认，已在写入前停止",
                        "dry_run_validation",
                    ) from exc
                if not session.toutiao_recheck_approved:
                    raise DesktopPublishFailure(
                        "desktop_pre_submit_validation_failed",
                        "头条系统二次预检未通过，已在写入前停止",
                        "dry_run_validation",
                    )
            await gate.install()
            gated_page = GatedBrowserObject(page, gate)
            setattr(gated_page, "_geo_desktop_account", request.account)
            setattr(gated_page, "_geo_desktop_article", request.article)
            gate.begin_bootstrap_navigation()
            try:
                session.emit(
                    platform_agent.name,
                    "agent_step",
                    "agent",
                    "打开平台编辑器",
                    6,
                )
                diagnostic_phase = "bootstrap"
                await platform_agent.bootstrap_editor(gated_page, publisher)
                await self.preflight_agent.establish_baseline(gate)
            finally:
                gate.end_bootstrap_navigation()
            session.emit(
                self.preflight_agent.name,
                "baseline_established",
                "agent",
                "发布页安全基线已建立",
                12,
            )
            # The explicit event is evidence that the fixed editor URL,
            # account identity and title/body structure passed the stable
            # baseline. Merely opening a browser tab must never count.
            session.observe(self.preflight_agent.name, "editor_ready")
            diagnostic_phase = "assets"
            session.asset_manifest = self.asset_agent.validate(
                session.raw_assets,
                request.article,
            )
            session.emit(
                self.asset_agent.name,
                "agent_step",
                "agent",
                "素材校验完成",
                18,
            )
            # In-process marker consumed by the fixed publisher. It prevents a
            # second navigation after the coordinator has verified this exact
            # URL/account/task identity.
            setattr(gated_page, "_geo_desktop_editor_prepared", True)
            setattr(
                gated_page,
                "_geo_desktop_manual_final",
                session.human_control_mode == "manual_final",
            )
            session.emit(
                platform_agent.name,
                "agent_step",
                "agent",
                "填写平台发布表单",
                20,
            )
            diagnostic_phase = "form_fill"

            async def authorize_final_submit(step: str) -> None:
                if request.opts.dry_run:
                    raise DesktopPublishFailure(
                        "desktop_pre_submit_validation_failed",
                        "模拟发布禁止请求最终提交检查点",
                        "dry_run_validation",
                    )

                def stop_on_auto_manual_intent() -> None:
                    if session.human_control_mode != "manual_final" and (
                        session.manual_submit_requested
                        or session.manual_submit_event.is_set()
                    ):
                        # The page guard has already blocked the native click.
                        # An auto-final task cannot turn that human gesture into
                        # a human checkpoint (nor silently resume its countdown).
                        raise DesktopPublishFailure(
                            "desktop_pre_submit_validation_failed",
                            "人工点击最终发布按钮，自动提交已安全停止",
                            "human_interrupted",
                        )

                async def wait_for_first(*tasks: asyncio.Task[Any]) -> set[asyncio.Task[Any]]:
                    # Cancellation of the parent must not leave the quiet or
                    # manual-intent waiter running against a closed page.
                    try:
                        done, _ = await asyncio.wait(
                            tasks, return_when=asyncio.FIRST_COMPLETED
                        )
                        return done
                    finally:
                        for task in tasks:
                            if not task.done():
                                task.cancel()
                        await asyncio.gather(*tasks, return_exceptions=True)

                while True:
                    if session.checkpoint_confirmed:
                        raise DesktopPublishFailure(
                            "submit_result_unknown",
                            "最终提交检查点已确认但页面状态发生变化，需要人工核验",
                            "post_checkpoint",
                        )
                    stop_on_auto_manual_intent()
                    initiator = "agent"
                    validation_generation: int | None = None
                    manual_target_token = ""
                    manual_target_selector = ""
                    if session.human_control_mode == "manual_final":
                        if request.platform_code == "zhihu":
                            await gate.confirm_stable_manual_wait_baseline()
                        # Only an intent made after the completed form enters
                        # this explicit wait can begin checkpoint validation.
                        # No quiet-window/countdown task is created in this
                        # mode, including after a stale intent is invalidated.
                        session.manual_submit_requested = False
                        session.manual_submit_target_token = ""
                        session.manual_submit_event.clear()
                        session.emit(
                            "PublishCoordinator",
                            "manual_submit_waiting",
                            "manual_final_waiting",
                            "等待人工点击平台最终发布按钮",
                            88,
                        )
                        await session.manual_submit_event.wait()
                        initiator = "human"
                        manual_target_token = session.manual_submit_target_token
                        session.manual_submit_requested = False
                        session.manual_submit_event.clear()
                        validation_generation = gate.human_generation
                    else:
                        quiet_task = asyncio.create_task(gate.wait_for_final_quiet_window())
                        manual_task = asyncio.create_task(session.manual_submit_event.wait())
                        await wait_for_first(quiet_task, manual_task)
                        stop_on_auto_manual_intent()
                        await quiet_task
                        countdown_task = asyncio.create_task(gate.final_countdown())
                        manual_task = asyncio.create_task(session.manual_submit_event.wait())
                        await wait_for_first(countdown_task, manual_task)
                        stop_on_auto_manual_intent()
                        validation_generation = await countdown_task
                        if validation_generation is None:
                            continue
                    validation_check = "page"
                    try:
                        if initiator == "agent":
                            session.emit(
                                "PublishCoordinator", "agent_step", "agent",
                                "正在核对标题、正文、素材与提交按钮", 88,
                                {"autoSubmitPhase": "validating"},
                            )
                        await self.preflight_agent.validate_page(gate)
                        # Re-open and hash every local file immediately before
                        # the checkpoint. This catches path replacement or
                        # in-place mutation after upload preparation.
                        validation_check = "assets"
                        session.asset_manifest = self.asset_agent.revalidate(session)
                        validation_check = "fingerprint"
                        fingerprint, submitted_title = await self.preflight_agent.fingerprint(page, session, publisher)
                        if initiator == "human":
                            validation_check = "manual_target"
                            manual_target_selector = await gate.validate_manual_submit_target(
                                manual_target_token
                            )
                    except (DesktopPublishFailure, PyBrowserError):
                        raise
                    except Exception as exc:  # noqa: BLE001 - fail closed before checkpoint
                        raise _final_validation_failure(validation_check, exc) from exc
                    stop_on_auto_manual_intent()
                    if gate.last_human_at:
                        continue
                    if validation_generation != gate.human_generation:
                        # The person edited or clicked again while validation
                        # was running.  That intent is stale; consume a fresh
                        # request or return to the automatic quiet path.
                        continue
                    session.checkpoint_requested = True
                    session.checkpoint_confirmed = False
                    session.checkpoint_event.clear()
                    checkpoint_step = (
                        "人工修改已校验，准备最终提交"
                        if session.human_intervened
                        else step
                    )
                    session.emit(
                        "PublishCoordinator",
                        "checkpoint_request",
                        "final_submitting",
                        checkpoint_step,
                        90,
                        {
                            "articleId": request.article.id,
                            "contentFingerprint": fingerprint,
                            "submittedTitle": submitted_title,
                            "taskChallenge": session.task_challenge,
                            "humanModified": session.human_intervened,
                            "submitInitiator": initiator,
                        },
                    )
                    await session.checkpoint_event.wait()
                    if (
                        validation_generation != gate.human_generation
                        or session.manual_submit_event.is_set()
                        or gate.last_human_at
                    ):
                        raise DesktopPublishFailure(
                            "submit_result_unknown",
                            "最终提交检查点确认后检测到页面变化，未再次提交，需要人工核验",
                            "post_checkpoint",
                            "authorization_invalidated",
                        )
                    try:
                        # No await between token verification and arming:
                        # this is the smallest atomic authorization edge.
                        gate.arm_final_submit(
                            validation_generation,
                            manual_target_selector=manual_target_selector,
                        )
                    except RuntimeError as exc:
                        raise DesktopPublishFailure(
                            "submit_result_unknown",
                            "最终提交检查点确认后授权失效，未再次提交，需要人工核验",
                            "post_checkpoint",
                            "authorization_invalidated",
                        ) from exc
                    return

            session.final_reauthorize = lambda: authorize_final_submit(
                "人工输入使最终授权失效，重新校验后准备提交"
            )

            async def on_step(step: str, detail: str = "") -> None:
                if request.opts.dry_run and detail in {
                    _FINAL_SUBMIT, _FINAL_CONTINUATION, _FINAL_CONTINUATION_END,
                }:
                    raise DesktopPublishFailure(
                        "desktop_pre_submit_validation_failed",
                        "模拟发布禁止执行最终提交或确认",
                        "dry_run_validation",
                    )
                if detail == _FINAL_CONTINUATION_END:
                    gate.disarm_final_submit()
                    return
                if detail == _FINAL_CONTINUATION:
                    if not session.final_submit_dispatched:
                        raise RuntimeError("最终提交确认不能早于服务端检查点")
                    if session.final_continuation_dispatched:
                        raise RuntimeError("最终提交确认动作已锁定，禁止再次执行")
                    session.final_continuation_dispatched = True
                    try:
                        gate.arm_final_submit(gate._final_arm_generation)
                    except RuntimeError:
                        await authorize_final_submit(step)
                    return
                if detail == _FINAL_SUBMIT:
                    if session.final_submit_dispatched:
                        raise RuntimeError("最终提交动作已锁定，禁止再次执行")
                    await authorize_final_submit(step)
                    session.final_submit_dispatched = True
                    return
                session.emit(
                    platform_agent.name,
                    "agent_step",
                    session.control_mode,
                    step,
                    min(88, max(25, session.progress_percent + 4)),
                )

            result = await platform_agent.publish(
                gated_page,
                request,
                on_step,
                publisher,
            )
            if request.opts.dry_run and request.platform_code == "csdn":
                # This diagnostic sample observes continuity after the form
                # write. It cannot turn a dry-run failure into a pass or add a
                # new gate to an otherwise successful dry-run.
                try:
                    await gate.validate_page()
                except Exception:
                    pass
            diagnostic_phase = "result_validation"
            if request.opts.dry_run and not all(await gate._strict_editor_structure()):
                raise DesktopPublishFailure(
                    "desktop_pre_submit_validation_failed",
                    "模拟发布未进入完整标题和正文编辑状态，未触及最终提交",
                    "dry_run_validation",
                )
            if request.opts.dry_run:
                await _validate_final_submit_ready(gated_page, request.platform_code)
                if request.platform_code in {"eastmoney", "zhihu"}:
                    try:
                        if request.platform_code == "zhihu":
                            await self.preflight_agent.fingerprint(
                                gated_page, session, publisher
                            )
                        else:
                            await self.preflight_agent.fingerprint(gated_page, session)
                    except RuntimeError as exc:
                        raise DesktopPublishFailure(
                            "desktop_pre_submit_validation_failed",
                            str(exc),
                            "dry_run_validation",
                        ) from exc
            self.result_verifier_agent.verify(session, result)
            diagnostic_phase = "result"
            session.result = result
            session.status = "success"
            session.emit(
                self.result_verifier_agent.name,
                "publish_complete",
                "agent",
                "发布结果已确认",
                100,
            )
        except asyncio.CancelledError:
            if session.gate is not None:
                session.gate.emit_baijia_navigation_trace()
            session.status = "cancelled"
            session.emit("PublishCoordinator", "publish_cancelled", "paused", "任务已安全停止", session.progress_percent)
        except PoolUnavailableError as exc:
            _ = exc
            session.result = PublishResult(
                error_code=ErrorCode.PLATFORM_DOWN,
                error_detail="桌面浏览器当前不可用",
            )
            session.status = "failed"
            session.emit(
                "PreflightAgent",
                "publish_failed",
                "paused",
                "浏览器不可用",
                session.progress_percent,
                {
                    "code": ErrorCode.PLATFORM_DOWN.value,
                    "message": "桌面浏览器当前不可用",
                    "failureStage": "browser_acquire",
                },
            )
        except DesktopPublishFailure as exc:
            if session.gate is not None:
                session.gate.emit_baijia_navigation_trace()
            post_checkpoint = session.checkpoint_confirmed
            authoritative = post_checkpoint and exc.code in _AUTHORITATIVE_POST_CHECKPOINT_CODES
            code = exc.code if authoritative or not post_checkpoint else "submit_result_unknown"
            message = exc.safe_message if authoritative or not post_checkpoint else "最终提交检查点已确认但平台结果无法确认，需要人工核验"
            session.result = PublishResult(error_code=code, error_detail=message)
            session.status = "failed" if authoritative or not post_checkpoint else "unknown"
            session.emit(
                "ResultVerifierAgent",
                # The Go coordinator terminalizes the existing publish_failed
                # protocol event, then maps submit_result_unknown plus the
                # durable checkpoint to the cloud `unknown` state.
                "publish_failed",
                "paused",
                message,
                session.progress_percent,
                {
                    "code": code,
                    "message": message,
                    "failureStage": "platform_rejected" if authoritative else ("post_checkpoint" if post_checkpoint else exc.stage),
                    **(_final_validation_payload(exc) if not post_checkpoint else {}),
                    **(await _post_submit_diagnostic_payload(
                        publisher, page, exc.post_submit_cause, request.platform_code
                    ) if post_checkpoint else {}),
                },
            )
        except PyBrowserError as exc:
            if session.gate is not None:
                session.gate.emit_baijia_navigation_trace()
            # Publisher details can contain a current URL or DOM excerpt. Only
            # the stable, user-facing classification crosses the stdio/cloud
            # boundary; raw diagnostics stay out of the event journal.
            post_checkpoint = session.checkpoint_confirmed
            raw_code = exc.code.value if isinstance(exc.code, ErrorCode) else str(exc.code)
            authoritative = post_checkpoint and raw_code in _AUTHORITATIVE_POST_CHECKPOINT_CODES
            body_stage = (
                _zhihu_body_failure_stage(exc, request.platform_code)
                if not post_checkpoint else ""
            )
            clear_diagnostic = _zhihu_clear_failure_payload(
                exc, request.platform_code, body_stage
            ) if not post_checkpoint else {}
            if (
                raw_code == ErrorCode.FORMAT_REPAIR_EXHAUSTED.value
                and request.platform_code == "zhihu"
                and not post_checkpoint
            ):
                safe_message = "知乎正文写入未完成，未点击发布"
                if body_stage:
                    safe_message += f"（诊断：{body_stage}）"
                if clear_diagnostic:
                    safe_message += (
                        "（清空：{zhihuClearPhase}/{zhihuClearBefore}/"
                        "{zhihuClearAfter}/{zhihuEmptyReject}）"
                    ).format(**clear_diagnostic)
            else:
                safe_message = (
                    _safe_status_message(exc.message, "桌面发布执行失败")
                    if authoritative or not post_checkpoint
                    else "最终提交检查点已确认但平台结果无法确认，需要人工核验"
                )
            code: Any = exc.code if authoritative or not post_checkpoint else "submit_result_unknown"
            session.result = PublishResult(error_code=code, error_detail=safe_message)
            session.status = "failed" if authoritative or not post_checkpoint else "unknown"
            session.emit(
                "ResultVerifierAgent",
                "publish_failed",
                "paused",
                safe_message,
                session.progress_percent,
                {
                    "code": code if isinstance(code, str) else code.value,
                    "message": safe_message,
                    "failureStage": (
                        "platform_rejected" if authoritative else
                        "post_checkpoint" if post_checkpoint else
                        body_stage or "platform_execution"
                    ),
                    **(
                        {"draftSaveReason": exc.draft_save_reason}
                        if request.platform_code == "jianshu"
                        and not post_checkpoint
                        and getattr(exc, "draft_save_reason", "") in {
                            "draft_identity_changed", "body_mismatch", "readback_timeout"
                        }
                        else {}
                    ),
                    **(
                        {"failureSubstage": diagnostic_trace.failure_substage}
                        if request.platform_code == "toutiao"
                        and not post_checkpoint
                        and diagnostic_trace is not None
                        and diagnostic_trace.failure_substage in {
                            "title_control_missing", "title_input_unconfirmed"
                        }
                        else {}
                    ),
                    **clear_diagnostic,
                    **(await _post_submit_diagnostic_payload(
                        publisher, page, "publisher_unconfirmed", request.platform_code
                    ) if post_checkpoint else {}),
                },
            )
        except Exception as exc:  # noqa: BLE001
            if session.gate is not None:
                session.gate.emit_baijia_navigation_trace()
            if (
                not session.checkpoint_confirmed
                and session.gate is not None
                and session.gate.last_human_at
            ):
                # A trusted human action can invalidate an in-flight Playwright
                # operation (most notably closing the tab or navigating away)
                # before the next gated write gets a chance to park itself.
                # The publisher stack has already unwound, so resuming from an
                # inferred step would be unsafe. Keep the lease/session paused
                # until the native coordinator explicitly cancels it.
                await _hold_for_manual_recovery(session)
            else:
                post_checkpoint = session.checkpoint_confirmed
                diagnostic = _generic_failure_message(exc, diagnostic_phase)
                session.result = PublishResult(
                    error_code=(
                        "submit_result_unknown" if post_checkpoint else "desktop_publish_failed"
                    ),
                    error_detail=(
                        "最终提交检查点已确认但平台结果无法确认，需要人工核验"
                        if post_checkpoint
                        else diagnostic
                    ),
                )
                session.status = "unknown" if post_checkpoint else "failed"
                session.emit(
                    "ResultVerifierAgent",
                    "publish_failed",
                    "paused",
                    "最终提交结果待人工核验" if post_checkpoint else "桌面发布执行失败",
                    session.progress_percent,
                    {
                        "code": (
                            "submit_result_unknown"
                            if post_checkpoint
                            else "desktop_publish_failed"
                        ),
                        "message": (
                            "最终提交检查点已确认但平台结果无法确认，需要人工核验"
                            if post_checkpoint
                            else diagnostic
                        ),
                        "failureStage": (
                            "post_checkpoint" if post_checkpoint else "platform_execution"
                        ),
                        **(await _post_submit_diagnostic_payload(
                            publisher, page, "unexpected_exception", request.platform_code
                        ) if post_checkpoint else {}),
                    },
                )
                _log.error("desktop publish failed", extra={"fields": {"type": type(exc).__name__}})
        finally:
            if diagnostic_trace is not None:
                bk.clear_pre_submit_trace()
            if session.gate is not None and session.status != "success":
                session.gate.emit_baijia_navigation_trace()
            if page is not None:
                try:
                    if session.gate is not None:
                        session.gate.agent_closing = True
                        await session.gate.close()
                    await page.close()
                except Exception:  # noqa: BLE001
                    pass
            if lease is not None:
                await self.pool.discard(lease)


async def _hold_for_manual_recovery(session: PublishSession) -> None:
    """Stay paused after a human action invalidates the publisher call stack.

    There is deliberately no automatic resume path here. A closed/replaced page
    cannot be restored to a provably equivalent platform state, so only an
    explicit task cancellation may release the pre-submit lease safely.
    """
    session.status = "paused"
    session.emit(
        "PreflightAgent",
        "resume_blocked",
        "paused",
        "人工改变或关闭了发布页面，请取消任务后重新执行",
        session.progress_percent,
        {"reasonCode": "manual_page_invalidated"},
    )
    try:
        await asyncio.Future()
    except asyncio.CancelledError:
        session.status = "cancelled"
        session.emit(
            "PublishCoordinator",
            "publish_cancelled",
            "paused",
            "任务已安全停止",
            session.progress_percent,
        )


async def _content_fingerprint(
    page: Any,
    platform_code: str,
    article_id: int = 0,
    asset_manifest: tuple[dict[str, Any], ...] | list[dict[str, Any]] = (),
) -> str:
    fingerprint, _ = await _content_snapshot(page, platform_code, article_id, asset_manifest)
    return fingerprint


async def _eastmoney_marked_body_locator(page: Any) -> Any:
    """Read only the editor selected and marked by the Eastmoney publisher."""
    marker = _EDITOR_RULES["eastmoney"].get("body_marker")
    if marker != "data-geo-eastmoney-body":
        raise RuntimeError("东方财富正文编辑器标记无效，已停止")
    selector = f'[{marker}="1"]'
    try:
        frames = list(page.frames)
        matches: list[Any] = []
        for frame in frames:
            locator = frame.locator(selector)
            count = await locator.count()
            if count > 1:
                raise RuntimeError("东方财富正文编辑器不唯一，已停止")
            if count == 1:
                matches.append(locator)
        if len(matches) != 1:
            raise RuntimeError("东方财富已填写的正文编辑器不存在或不唯一，已停止")
        locator = matches[0]
        if not await locator.is_visible() or not await locator.is_editable():
            raise RuntimeError("东方财富已填写的正文编辑器不可用，已停止")
        return locator
    except RuntimeError:
        raise
    except Exception as exc:
        raise RuntimeError("东方财富正文编辑器标记无法校验，已停止") from exc


async def _content_snapshot(
    page: Any,
    platform_code: str,
    article_id: int = 0,
    asset_manifest: tuple[dict[str, Any], ...] | list[dict[str, Any]] = (),
    eastmoney_session: PublishSession | None = None,
) -> tuple[str, str]:
    """Read the actual editor state immediately before the cloud checkpoint.

    This is intentionally fixed per platform. It never guesses selectors or
    mutates the page, and a missing required field fails closed before submit.
    """
    selectors = {
        "toutiao": (
            ['textarea[placeholder*="标题"]'],
            ['.ProseMirror[contenteditable="true"]'],
        ),
        "csdn": (
            ["#txtTitle"],
            [
                'iframe.cke_wysiwyg_frame >>> body',
                'iframe.cke_wysiwyg_frame >>> body.cke_editable',
                'body.cke_editable',
            ],
        ),
        "baijiahao": (
            ['[data-testid="news-title-input"] [contenteditable="true"]'],
            ['iframe#ueditor_0 >>> body', 'body.view'],
        ),
        "jianshu": (
            ['input[type="text"]:not([placeholder]):not([name])'],
            ['div.kalamu-area[contenteditable="true"]'],
        ),
        "sohu": (
            ['input[placeholder*="请输入标题"]'],
            ['.ql-editor[contenteditable="true"]'],
        ),
        "eastmoney": (
            ["input[placeholder='标题(1-64字)']", "input[placeholder*='标题'][maxlength='64']"],
            [".cfh_editor_area[contenteditable='true']", ".cfh_editor_area", ".ProseMirror[contenteditable='true']"],
        ),
        "zhihu": (
            ["textarea.Input[placeholder*='标题']"],
            ['[data-geo-zhihu-body="1"]'],
        ),
    }
    title_selectors, body_selectors = selectors[platform_code]
    title = await _read_first_editor_value(page, title_selectors)
    if platform_code == "eastmoney":
        body_locator = await _eastmoney_marked_body_locator(page)
        try:
            body = str(await body_locator.inner_text(timeout=1500) or "")
            body_markup = str(await body_locator.inner_html(timeout=1500) or "")
        except Exception as exc:
            raise RuntimeError("东方财富已填写的正文编辑器无法回读，已停止") from exc
    else:
        body = await _read_first_editor_value(page, body_selectors)
        body_markup = await _read_first_editor_markup(page, body_selectors)
    form_state = await _read_publish_form_state(page)
    media_state = await _read_publish_media_state(page)
    if not title.strip() or not body.strip():
        if platform_code == "zhihu":
            diagnostic = await _zhihu_missing_snapshot_diagnostic(page)
            raise RuntimeError(
                f"最终提交前页面缺少标题或正文，Agent 已停止 ({diagnostic})"
            )
        raise RuntimeError("最终提交前页面缺少标题或正文，Agent 已停止")
    submitted_title = " ".join(title.split())
    if platform_code == "eastmoney":
        if eastmoney_session is None:
            raise RuntimeError("东方财富缺少可比对的派发任务，已停止")
        _validate_eastmoney_editor_content(eastmoney_session, submitted_title, body_markup)
    payload = json.dumps(
        {
            # Bind the actual editor snapshot to the immutable cloud task.
            # Human edits remain allowed, but a child Agent cannot checkpoint
            # content under another article identity.
            "articleId": article_id,
            "platform": platform_code,
            "title": submitted_title,
            "body": " ".join(body.split()),
            # The editor markup captures image sources/order and non-text
            # declarations that an inner-text-only fingerprint would miss.
            "bodyMarkup": " ".join(body_markup.split()),
            "formState": form_state,
            # Only verified digest metadata enters the hash; local paths never
            # cross the checkpoint protocol boundary.
            "assetManifest": [
                {
                    "id": str(item.get("id") or ""),
                    "sha256": str(item.get("sha256") or "").lower(),
                    "size": int(item.get("size") or 0),
                }
                for item in asset_manifest
            ],
            "visibleMedia": media_state,
        },
        ensure_ascii=False,
        sort_keys=True,
        separators=(",", ":"),
    )
    return hashlib.sha256(payload.encode("utf-8")).hexdigest(), submitted_title


async def _validate_final_submit_ready(page: Any, platform_code: str) -> None:
    """Fail closed unless a fixed, visible and enabled final control exists.

    Platform publishers perform their own required-field actions. This check
    only confirms editor controls and the final publish control still exist.
    """
    rule = _EDITOR_RULES[platform_code]
    if platform_code == "eastmoney":
        try:
            await _eastmoney_marked_body_locator(page)
            body_ready = True
        except RuntimeError:
            body_ready = False
    else:
        body_ready = await _selector_exists(page, list(rule["body"]))
    if not (await _selector_exists(page, list(rule["title"])) and body_ready):
        raise RuntimeError("标题或正文编辑器不可用，最终提交已停止")
    final_labels = tuple(rule.get("final_labels", ()))
    final_attributes = dict(rule.get("final_attributes", {}))
    if platform_code not in {"toutiao", "csdn", "baijiahao", "jianshu", "sohu"} and not (
        final_labels or final_attributes
    ):
        raise RuntimeError("平台缺少可核验的最终提交按钮文案，已停止")
    for selector in rule["final"]:
        try:
            if ">>>" in selector:
                frame_selector, inner_selector = [
                    part.strip() for part in selector.split(">>>", 1)
                ]
                locator = page.frame_locator(frame_selector).locator(inner_selector)
            else:
                locator = page.locator(selector)
            if await locator.count() != 1 or not await locator.is_visible():
                continue
            if final_labels:
                tag = str(await locator.evaluate("(el) => el.tagName.toLowerCase()") or "").lower()
                if tag == "input":
                    raw_label = await locator.get_attribute("value")
                else:
                    raw_label = await locator.inner_text()
                label = re.sub(r"[\s\u200b\u200c\u200d\ufeff]+", "", str(raw_label or ""))
                if label not in {
                    re.sub(r"[\s\u200b\u200c\u200d\ufeff]+", "", item)
                    for item in final_labels
                }:
                    continue
            attributes_match = True
            for name, value in final_attributes.items():
                if str(await locator.get_attribute(name) or "") != value:
                    attributes_match = False
                    break
            if not attributes_match:
                continue
            if await locator.get_attribute("disabled") is not None:
                continue
            if str(await locator.get_attribute("aria-disabled") or "").lower() == "true":
                continue
            if str(await locator.get_attribute("submit-disabled") or "").lower() == "true":
                continue
            box = await locator.bounding_box()
            if box and float(box.get("width") or 0) > 0 and float(box.get("height") or 0) > 0:
                return
        except Exception:  # noqa: BLE001 fixed selector fallback
            continue
    raise RuntimeError("最终提交控件不可用，可能仍有必填项缺失，Agent 已停止")


async def _zhihu_missing_snapshot_diagnostic(page: Any) -> str:
    """Classify a failed fixed readback without exposing editor content or DOM."""
    async def field(selector: str, read_method: str) -> str:
        try:
            locator = page.locator(selector)
            count = await asyncio.wait_for(locator.count(), timeout=1.5)
            if count == 0:
                return "missing"
            if count != 1:
                return "ambiguous"
            value = await asyncio.wait_for(
                getattr(locator.first, read_method)(timeout=1500), timeout=2.0
            )
            return "present" if str(value or "").strip() else "empty"
        except Exception:  # noqa: BLE001 - diagnostic must preserve fail-closed result
            return "read_error"

    async def editor_count() -> str:
        try:
            count = await asyncio.wait_for(
                page.locator(".public-DraftEditor-content").count(), timeout=1.5
            )
            return "absent" if count == 0 else "unique" if count == 1 else "ambiguous"
        except Exception:  # noqa: BLE001 - diagnostic must preserve fail-closed result
            return "probe_error"

    title = await field("textarea.Input[placeholder*='标题']", "input_value")
    body = await field('[data-geo-zhihu-body="1"]', "inner_text")
    editor = await editor_count() if body == "missing" else "not_checked"
    return f"zhihu_snapshot:title={title};body={body};editor={editor}"


async def _read_first_editor_value(page: Any, selectors: list[str]) -> str:
    for selector in selectors:
        if ">>>" in selector:
            frame_selector, inner_selector = [item.strip() for item in selector.split(">>>", 1)]
            try:
                frame = page.frame_locator(frame_selector)
                locator = frame.locator(inner_selector).first
                if await locator.count() > 0:
                    value = await locator.inner_text(timeout=1500)
                    if str(value or "").strip():
                        return str(value)
            except Exception:  # noqa: BLE001 fixed fallback selector
                continue
        try:
            locator = page.locator(selector).first
            if await locator.count() == 0:
                continue
            tag = await locator.evaluate("el => el.tagName.toLowerCase()")
            if tag in ("input", "textarea"):
                value = await locator.input_value(timeout=1500)
            else:
                value = await locator.inner_text(timeout=1500)
            if str(value or "").strip():
                return str(value)
        except Exception:  # noqa: BLE001 fixed fallback selector
            continue
    return ""


async def _read_first_editor_markup(page: Any, selectors: list[str]) -> str:
    for selector in selectors:
        if ">>>" in selector:
            frame_selector, inner_selector = [item.strip() for item in selector.split(">>>", 1)]
            try:
                locator = page.frame_locator(frame_selector).locator(inner_selector).first
                if await locator.count() > 0:
                    return str(await locator.inner_html(timeout=1500) or "")
            except Exception:  # noqa: BLE001 fixed fallback selector
                continue
        try:
            locator = page.locator(selector).first
            if await locator.count() > 0:
                return str(await locator.inner_html(timeout=1500) or "")
        except Exception:  # noqa: BLE001 fixed fallback selector
            continue
    return ""


async def _read_publish_form_state(page: Any) -> list[dict[str, Any]]:
    """Capture bounded, non-secret form state for the final content hash.

    Fixed title/body selectors remain authoritative for required fields. This
    supplemental state captures human changes to tags, declarations, covers,
    radios and selects without returning their plaintext to the coordinator.
    """
    try:
        value = await page.evaluate(
            r"""() => {
                const marker = 'data-geo-content-state';
                const visible = el => !!(el.offsetWidth || el.offsetHeight || el.getClientRects().length);
                const text = value => String(value || '').replace(/\s+/g, ' ').trim().slice(0, 2000);
                const controls = [...document.querySelectorAll(
                    'input,textarea,select,[contenteditable="true"],[role="checkbox"],[role="radio"],[aria-checked],[aria-selected]'
                )].filter(visible).slice(0, 500);
                return controls.map((el, index) => {
                    const tag = el.tagName.toLowerCase();
                    const type = String(el.getAttribute('type') || '').toLowerCase();
                    const sensitive = type === 'password' || /password|token|secret/i.test(
                        String(el.getAttribute('name') || '') + ' ' + String(el.getAttribute('autocomplete') || '')
                    );
                    let current = '';
                    if (!sensitive) {
                        if (type === 'file') current = [...(el.files || [])].map(
                            file => `${file.name}:${file.size}:${file.type}:${file.lastModified}`
                        ).join('|');
                        else if (tag === 'select') current = [...el.selectedOptions].map(x => x.value || x.textContent).join('|');
                        else if ('value' in el) current = el.value;
                        else if (el.isContentEditable) current = el.innerHTML;
                    }
                    return {
                        marker,
                        index,
                        tag,
                        type,
                        name: text(el.getAttribute('name') || el.id || el.getAttribute('aria-label')),
                        value: text(current),
                        checked: 'checked' in el ? !!el.checked : null,
                        ariaChecked: el.getAttribute('aria-checked'),
                        ariaSelected: el.getAttribute('aria-selected')
                    };
                });
            }"""
        )
    except Exception as exc:
        raise RuntimeError("无法读取发布表单实际状态，Agent 已停止") from exc
    if not isinstance(value, list):
        raise RuntimeError("发布表单实际状态格式异常，Agent 已停止")
    return [item for item in value if isinstance(item, dict)]


async def _read_publish_media_state(page: Any) -> list[dict[str, Any]]:
    """Capture visible cover/body image state without returning image bytes."""
    try:
        value = await page.evaluate(
            r"""() => {
                const visible = el => {
                  const r = el.getBoundingClientRect();
                  const s = getComputedStyle(el);
                  return r.width > 0 && r.height > 0 && s.display !== 'none'
                    && s.visibility !== 'hidden' && Number(s.opacity || 1) > 0;
                };
                return [...document.querySelectorAll('img,[role="img"],[class*="cover"],[class*="image"]')]
                  .filter(visible).slice(0, 300).map((el, index) => {
                    const r = el.getBoundingClientRect();
                    const style = getComputedStyle(el);
                    return {
                      index,
                      tag: el.tagName.toLowerCase(),
                      src: String(el.currentSrc || el.getAttribute('src') || style.backgroundImage || '').slice(0, 2000),
                      alt: String(el.getAttribute('alt') || el.getAttribute('aria-label') || '').slice(0, 300),
                      width: Math.round(r.width),
                      height: Math.round(r.height)
                    };
                  });
            }"""
        )
    except Exception as exc:
        raise RuntimeError("无法读取封面或正文图片可见状态，Agent 已停止") from exc
    if not isinstance(value, list):
        raise RuntimeError("封面或正文图片可见状态格式异常，Agent 已停止")
    return [item for item in value if isinstance(item, dict)]
