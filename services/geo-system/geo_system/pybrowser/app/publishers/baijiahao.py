"""百家号图文发布适配器。

GEO Markdown 先经共享的固定版本渲染器转为 HTML。当前真页的正文位于
``iframe#ueditor_0``，模型实例在 ``window.UE_V2.instants``；实例必须与
当前 iframe 唯一绑定。正文由该实例写入，并在写后及最终提交前核对完整
文字、图片身份和保留的结构。平台将标题级别统一为 h3，并规范列表项与
代码块包装，比较时仅归一化这些已观察到的变化。格式不一致时停止提交。

封面和图片上传、账号绑定、提交检查点及目的页证据仍由本适配器分别核验。
"""

from __future__ import annotations

import asyncio
from dataclasses import replace
import base64
import contextlib
import inspect
import json
import random
import re
import unicodedata
from datetime import datetime, timezone
from pathlib import PurePath
from typing import Any, TYPE_CHECKING
from urllib.parse import parse_qs, urlsplit
from urllib.parse import parse_qsl, urlencode, urlunsplit

from .. import imageutil
from ..errors import (
    AccountBannedError,
    CaptchaError,
    ContentRejectedError,
    FormatRepairExhaustedError,
    LoginRequiredError,
    PlatformDownError,
    PyBrowserError,
    UnknownError,
)
from ..logging import get_logger
from ..baijia_subject import BaijiaSubjectObserver, hash_baijiahao_subject
from ..baijia_stable_id import read_stable_subject
from ..schemas import Account, Article, PublishOpts, PublishResult
from ..portal_markdown import render_publish_body_html
from ..publish_evidence import stable_post_id_from_url
from . import browserkit as bk
from . import baijiahao_format
from . import formkit as fk
from . import registry
from .base import OnStep, Publisher, desktop_editor_prepared
from .healthcheck import check_authenticated_shell
from .platform_rules_v2 import is_v2_rules_version, load_platform_rules_v2

if TYPE_CHECKING:
    from playwright.async_api import Frame, Locator, Page

    from ..captcha_client import CaptchaTrace, SolveCaptcha

_log = get_logger("publishers.baijiahao")
_COVER_SETFILES_DIAGNOSTIC_TIMEOUT_S = 1.0
_COVER_SETFILES_EXCEPTION_TYPES = frozenset({
    "TimeoutError", "TargetClosedError", "FileNotFoundError",
    "PermissionError", "OSError", "ValueError", "RuntimeError",
})

CODE = "baijiahao"
_BODY_STRUCTURE_COUNT_FIELDS = (
    "text_length", "heading", "paragraph", "bold", "list_item", "blockquote",
    "table", "image", "link", "code", "italic",
)


def _body_structure_counts(summary: bk.StructureSummary) -> dict[str, int]:
    return {
        name: max(0, int(getattr(summary, name, 0) or 0))
        for name in _BODY_STRUCTURE_COUNT_FIELDS
    }


def _record_body_format_readback(
    strategy: str,
    expected: bk.StructureSummary,
    actual: bk.StructureSummary,
    *,
    preserved: bool,
) -> None:
    """Backfill the dispatched attempt with bounded, content-free readback."""
    trace = bk.current_pre_submit_trace()
    if trace is None:
        return
    attempt = next(
        (item for item in reversed(trace.attempts) if item.strategy == strategy),
        None,
    )
    if attempt is None:
        return
    attempt.expected_structure = expected
    attempt.actual_structure = actual
    attempt.terminal_stage = "local_verified" if preserved else "local_validation"


def _body_format_mismatch(
    message: str,
    expected: bk.StructureSummary,
    actual: bk.StructureSummary,
    *,
    strategy: str,
    draft_reloaded: bool = False,
) -> FormatRepairExhaustedError:
    """Build a structure-only failure that is safe to persist and inspect."""
    bk.mark_failure_substage("baijia_body_format")
    _record_body_format_readback(
        strategy, expected, actual, preserved=False,
    )
    return FormatRepairExhaustedError(
        message,
        detail="body_structure_mismatch",
        format_validation={
            "strategy": strategy,
            "capability": "rich",
            "expected_structure": _body_structure_counts(expected),
            "actual_structure": _body_structure_counts(actual),
            "text_coverage": bk.text_coverage(expected, actual),
            "format_preserved": False,
            "draft_reloaded": draft_reloaded,
            "reason": "body_structure_mismatch",
        },
    )


# 默认线上 URL(测试可通过实例字段覆盖指向本地假编辑器)。
_DEFAULT_EDITOR_URL = "https://baijiahao.baidu.com/builder/rc/edit?type=news"
_DEFAULT_HOME_URL = "https://baijiahao.baidu.com/builder/rc/home"
_DEFAULT_CONTENT_URL = "https://baijiahao.baidu.com/builder/rc/content"
# 文章公开链接格式:s?id=<文章id>(审核中也是这个格式,审核通过后可访问)。
_ARTICLE_URL_PREFIX = "https://baijiahao.baidu.com/s?id="

# 标题框选择器(lexical contenteditable)与字数上限。
# titleMaxRunes:真站标题计数器实测 N/64,取 64 作为防失控截断带(正常标题不受影响)。
_TITLE_SEL = '[data-testid="news-title-input"] [contenteditable="true"]'
_TITLE_MAX_RUNES = 64

_PUBLISH_BTN_SEL = 'button[data-testid="publish-btn"]'
_PUBLISH_CONFIRM_PANEL_SEL = '[role="dialog"],.cheetah-modal,.ant-modal'
_PUBLISH_CONFIRM_BUTTON_RE = re.compile(r"^(确认发布|继续发布|确定发布)$")
# 封面 modal 里的隐藏 image 文件输入(modal 开了才有,作为「modal 已打开/已关闭」的权威信号)。
_COVER_FILE_SEL = 'input[type="file"][accept*="image"]'
_BODY_DEDICATED = ("body.view",)
_BODY_MARKER = "data-geo-baijiahao-body"
_BAIDU_TELEMETRY_HOSTS = {
    "xlab.baidu.com",
    "fclog.baidu.com",
    "hm.baidu.com",
    "hpd.baidu.com",
    "sp0.baidu.com",
    "miao.baidu.com",
    "nsclick.baidu.com",
    "eclick.baidu.com",
}


def _canonical_baijia_resource_url(value: object) -> str:
    """Compare persisted page/media URLs across scheme and query ordering only."""
    if not isinstance(value, str) or not value:
        return ""
    try:
        parsed = urlsplit(value)
    except ValueError:
        return ""
    if parsed.scheme not in {"http", "https"} or not parsed.netloc:
        return value
    query = urlencode(sorted(parse_qsl(parsed.query, keep_blank_values=True)))
    return urlunsplit(("", parsed.netloc.lower(), parsed.path, query, parsed.fragment))


def _is_possible_final_submit_request(
    request: object, publish_api_path_keywords: list[str] | tuple[str, ...] | None = None,
) -> bool:
    """Fail closed on a Baidu write after the first publish click.

    Baijiahao has no stable documented final-submit endpoint. A same-page
    Baidu write could already be the final request, so a second click must not
    follow it. Non-Baidu URLs are included only when explicitly submit-like.
    """
    method = str(getattr(request, "method", "")).upper()
    if method not in {"POST", "PUT", "PATCH", "DELETE"}:
        return False
    try:
        route = urlsplit(str(getattr(request, "url", "")))
    except ValueError:
        return False
    host = (route.hostname or "").lower()
    if route.scheme != "https":
        return False
    if publish_api_path_keywords is not None:
        path = (route.path or "").lower()
        return any(
            isinstance(keyword, str) and keyword.strip()
            and keyword.strip().lower() in path
            for keyword in publish_api_path_keywords
        )
    if method == "POST" and host in _BAIDU_TELEMETRY_HOSTS:
        return False
    if host == "baidu.com" or host.endswith(".baidu.com"):
        return True
    return bool(re.search(r"(?:publish|submit|commit)", route.path, re.I))


def _is_baijia_publish_api_request(request: object) -> bool:
    """Match candidate Baijiahao publish API writes; exclude telemetry and draft saves."""
    method = str(getattr(request, "method", "") or "").upper()
    if method not in {"POST", "PUT", "PATCH"}:
        return False
    try:
        route = urlsplit(str(getattr(request, "url", "") or ""))
    except ValueError:
        return False
    if route.scheme != "https" or (route.hostname or "").lower() != "baijiahao.baidu.com":
        return False
    path = route.path or ""
    if re.search(r"(?:^|/)(?:log|stat|report|beacon|monitor|track)(?:/|$)", path, re.I):
        return False
    if re.search(r"(?:^|/)(?:publish|submit|commit)(?:/|$|[A-Z_])", path, re.I):
        return True
    if path == "/pcui/article/save":
        raw = getattr(request, "post_data", None)
        if isinstance(raw, str) and len(raw) <= 2_000_000:
            try:
                form = parse_qs(raw, keep_blank_values=True)
            except ValueError:
                return False
            statuses = {s.strip().lower() for s in form.get("status", [])}
            return bool(statuses & {"publish", "audit"})
    return False


def _extract_numeric_baijia_id(owner: object) -> str:
    if not isinstance(owner, dict):
        return ""
    for key in ("article_id", "nid", "id"):
        value = owner.get(key)
        if isinstance(value, bool):
            continue
        if isinstance(value, int) and value > 0:
            text = str(value)
        elif isinstance(value, str):
            text = value.strip()
        else:
            continue
        if re.fullmatch(r"[1-9][0-9]{5,39}", text):
            return text
    return ""


def _classify_baijia_publish_payload(payload: object) -> tuple[str, str]:
    """Classify a Baijiahao publish JSON body into fixed categories only."""
    if not isinstance(payload, dict):
        return "unrecognized", ""
    errno = payload.get("errno")
    if isinstance(errno, bool) or not isinstance(errno, (int, str)):
        return "unrecognized", ""
    if isinstance(errno, str):
        stripped = errno.strip()
        if not stripped.lstrip("-").isdigit():
            return "unrecognized", ""
        code = int(stripped)
    else:
        code = errno
    if code == 0:
        article_id = (
            _extract_numeric_baijia_id(payload.get("data"))
            or _extract_numeric_baijia_id(payload.get("ret"))
            or _extract_numeric_baijia_id(payload)
        )
        return "accepted", article_id
    return "rejected", ""


def _sync_baijia_final_trace_status(request_state: str, business_state: str) -> None:
    """Sync pre_submit_diagnostic request/receipt without downgrading loaded_destination."""
    request_map = {
        "sent_no_response": "dispatched",
        "multiple_requests": "dispatched",
        "response_2xx": "response_observed",
        "response_non2xx": "failed",
        "request_failed": "failed",
        "request_aborted": "failed",
    }
    mapped_request = request_map.get(request_state)
    if mapped_request:
        bk.mark_final_request_status(mapped_request)
    trace = bk.current_pre_submit_trace()
    if trace is not None and trace.final_receipt_status == "loaded_destination":
        return
    receipt_map = {
        "accepted": "business_accepted",
        "rejected": "business_rejected",
    }
    mapped_receipt = receipt_map.get(business_state)
    if mapped_receipt:
        bk.mark_final_receipt_status(mapped_receipt)


def _baijia_post_submit_route_class(url: str) -> str:
    """Classify a Baijiahao post-submit URL into a fixed, content-free route enum."""
    raw = (url or "").strip()
    if not raw:
        return "other"
    if stable_post_id_from_url(CODE, raw):
        return "article"
    try:
        parsed = urlsplit(raw)
    except ValueError:
        return "other"
    host = (parsed.hostname or "").rstrip(".").lower()
    if parsed.scheme.lower() != "https" or host != "baijiahao.baidu.com":
        return "other"
    path = parsed.path or "/"
    if path == "/builder/rc/edit":
        return "editor"
    if path == "/builder/rc/clue" or path.startswith("/builder/rc/clue/"):
        return "clue"
    if path == "/builder/rc/content" or path.startswith("/builder/rc/content/"):
        return "content_list"
    return "other_baijia"


def _baijia_creator_post_submit_kind(url: str) -> str | None:
    """Return a loaded creator destination kind, never an editor/login route."""
    try:
        parsed = urlsplit((url or "").strip())
        port = parsed.port
    except (ValueError, TypeError):
        return None
    if (
        parsed.scheme.lower() != "https"
        or (parsed.hostname or "").rstrip(".").lower() != "baijiahao.baidu.com"
        or port not in {None, 443}
        or parsed.username is not None
        or parsed.password is not None
    ):
        return None
    path = parsed.path or "/"
    prefix = "/builder/rc/"
    if not path.startswith(prefix):
        return None
    route = path[len(prefix):].split("/", 1)[0].lower()
    if not route or route in {
        "edit", "login", "register", "auth", "passport", "captcha",
        "verify", "security", "risk",
    }:
        return None
    if route == "content":
        return "submitted_list"
    return "success_page"


class _BaijiaPublishAPIWatcher:
    """Passive post-checkpoint publish-API observer retaining fixed enums only."""

    def __init__(
        self, page: "Page", *, publish_api_path_keywords: list[str] | None = None,
    ) -> None:
        self._page = page
        self.submit_request_seen = asyncio.Event()
        self.accepted_article_id = ""
        self._armed = False
        self._request_ids: set[int] = set()
        self._request_count = 0
        self._request_state = "none"
        self._business_state = "none"
        self._tasks: set[asyncio.Task[None]] = set()
        self._registered: list[tuple[str, object]] = []
        self._publish_api_path_keywords = publish_api_path_keywords

    @property
    def request_state(self) -> str:
        return self._request_state

    @property
    def business_state(self) -> str:
        return self._business_state

    def attach(self, *, strict: bool) -> None:
        on_fn = getattr(self._page, "on", None)
        if not callable(on_fn):
            if strict:
                raise PlatformDownError("无法监听百家号最终提交请求，已阻止点击")
            return
        for event, callback in (
            ("request", self._on_request),
            ("response", self._on_response),
            ("requestfailed", self._on_request_failed),
        ):
            try:
                on_fn(event, callback)
                self._registered.append((event, callback))
            except Exception as exc:  # noqa: BLE001
                if strict and event == "request":
                    raise PlatformDownError("无法监听百家号最终提交请求，已阻止点击") from exc

    def arm(self) -> None:
        self._armed = True

    def _on_request(self, request: object) -> None:
        if hasattr(request, "status") and not hasattr(request, "method"):
            return
        if _is_possible_final_submit_request(
            request, self._publish_api_path_keywords,
        ):
            self.submit_request_seen.set()
        if not self._armed or not _is_baijia_publish_api_request(request):
            return
        req_id = id(request)
        if req_id in self._request_ids:
            return
        self._request_ids.add(req_id)
        self._request_count += 1
        if self._request_count > 1:
            self._request_state = "multiple_requests"
            self._business_state = "multiple_requests"
        else:
            self._request_state = "sent_no_response"
        _sync_baijia_final_trace_status(self._request_state, self._business_state)

    def _on_request_failed(self, request: object) -> None:
        if id(request) not in self._request_ids:
            return
        if self._request_count > 1:
            self._request_state = "multiple_requests"
            self._business_state = "multiple_requests"
            return
        failure = getattr(request, "failure", None)
        if isinstance(failure, str):
            err_text = failure
        elif isinstance(failure, dict):
            err_text = str(failure.get("errorText") or "")
        else:
            err_text = ""
        if "ERR_ABORTED" in err_text or "aborted" in err_text.lower():
            self._request_state = "request_aborted"
        else:
            self._request_state = "request_failed"
        self._business_state = "http_failure"
        _sync_baijia_final_trace_status(self._request_state, self._business_state)

    def _on_response(self, response: object) -> None:
        if not hasattr(response, "status"):
            return
        req = getattr(response, "request", None)
        if req is None or id(req) not in self._request_ids:
            return
        if self._request_count > 1:
            self._request_state = "multiple_requests"
            self._business_state = "multiple_requests"
            return
        try:
            status = int(response.status)
        except Exception:  # noqa: BLE001
            status = 0
        if not 200 <= status < 300:
            self._request_state = "response_non2xx"
            self._business_state = "http_failure"
            _sync_baijia_final_trace_status(self._request_state, self._business_state)
            return
        self._request_state = "response_2xx"
        _sync_baijia_final_trace_status(self._request_state, self._business_state)
        task = asyncio.create_task(self._read_business_state(response))
        self._tasks.add(task)
        task.add_done_callback(self._tasks.discard)

    async def _read_business_state(self, response: object) -> None:
        if self._request_count > 1:
            return
        try:
            payload = await asyncio.wait_for(response.json(), timeout=2.0)
        except Exception:  # noqa: BLE001
            if self._request_count == 1:
                self._business_state = "read_failed"
                _sync_baijia_final_trace_status(self._request_state, self._business_state)
            return
        if self._request_count > 1:
            return
        business, article_id = _classify_baijia_publish_payload(payload)
        self._business_state = business
        if business == "accepted" and article_id and not self.accepted_article_id:
            self.accepted_article_id = article_id
        _sync_baijia_final_trace_status(self._request_state, self._business_state)

    async def flush(self) -> None:
        if self._tasks:
            with contextlib.suppress(Exception):
                await asyncio.wait_for(
                    asyncio.gather(*tuple(self._tasks), return_exceptions=True),
                    timeout=1.5,
                )

    async def close(self) -> None:
        remove_fn = getattr(self._page, "remove_listener", None)
        if callable(remove_fn):
            for event, callback in reversed(self._registered):
                with contextlib.suppress(Exception):
                    remove_fn(event, callback)
        self._registered.clear()
        await self.flush()


_UE_V2_BIND_JS = r"""
    const frames = document.querySelectorAll('iframe#ueditor_0');
    const frame = frames.length === 1 ? frames[0] : null;
    const v2Matches = frame && window.UE_V2
        ? Object.values(window.UE_V2.instants || {}).filter(e =>
            e && e.iframe === frame && e.container?.contains(frame))
        : [];
"""

_UE_WRITE_CAPABILITY_JS = r"""() => {
__UE_V2_BIND__
    const frameCount = frames.length;
    if (window.UE_V2) {
        if (v2Matches.length === 0) return ['v2_unbound', frameCount, 0];
        const ready = frameCount === 1 && v2Matches.length === 1 &&
            typeof v2Matches[0].setContent === 'function' &&
            typeof v2Matches[0].getContent === 'function';
        return [ready ? 'v2_bound_write_ready' : 'api_missing', frameCount, v2Matches.length];
    }
    const ue = window.UE;
    if (!ue) return ['ue_missing', frameCount, 0];
    const instants = Object.values(ue.instants || {});
    const ready = instants.some(e => e &&
        (typeof e.setContent === 'function' || typeof e.execCommand === 'function'));
    if (ready) return ['instance_write_ready', frameCount, instants.length];
    if (typeof ue.getEditor === 'function') return ['getter_only', frameCount, instants.length];
    return ['api_missing', frameCount, instants.length];
}""".replace("__UE_V2_BIND__", _UE_V2_BIND_JS)
_UE_CAPABILITY_STATES = frozenset({
    "ue_missing", "v2_bound_write_ready", "v2_unbound", "instance_write_ready", "getter_only", "api_missing", "probe_unavailable",
})

# This probe observes only which window owns an editor API. A model found in
# the iframe is not proof that it is bound to the parent document's editor,
# so it never authorizes a write or a second focus attempt.
_UE_MODEL_WINDOW_JS = r"""() => {
    const frames = document.querySelectorAll('iframe#ueditor_0');
    if (frames.length !== 1) return 'target_ambiguous';
    if (window.UE_V2) return 'parent_v2_late';
    try {
        const child = frames[0].contentWindow;
        if (!child) return 'child_probe_unavailable';
        return child.UE_V2 ? 'child_v2_only' : 'both_missing';
    } catch (e) {
        return 'child_probe_unavailable';
    }
}"""
# A pre-refresh snapshot must prove the editor route and a unique target before
# interpreting model absence. It reads capability only, never body content.
_UE_BINDING_SNAPSHOT_JS = r"""() => {
    if (location.pathname !== '/builder/rc/edit' ||
        new URLSearchParams(location.search).get('type') !== 'news')
        return 'unobserved';
    const frames = document.querySelectorAll('iframe#ueditor_0');
    if (frames.length !== 1) return 'unobserved';
    const frame = frames[0];
    try {
        if (frame.contentDocument?.querySelectorAll("body.view[contenteditable='true']").length !== 1)
            return 'unobserved';
    } catch (e) { return 'unobserved'; }
    if (!window.UE_V2) return 'missing';
    const matches = Object.values(window.UE_V2.instants || {}).filter(e =>
        e && e.iframe === frame && e.container?.contains(frame));
    if (matches.length === 1 &&
        typeof matches[0].setContent === 'function' &&
        typeof matches[0].getContent === 'function') return 'ready';
    return 'unconfirmed';
}"""
_UE_BINDING_SNAPSHOT_STATES = frozenset({"ready", "missing", "unconfirmed", "unobserved"})

# Read-only page shape: no text, attributes, URLs, identities or exceptions leave
# the browser. Every count is bucketed before crossing the process boundary.
_BAIJIA_EDITOR_SHAPE_JS = r"""() => {
    const bucket = n => n === 0 ? '0' : n === 1 ? '1' : '2_plus';
    const present = v => v ? 'present' : 'absent';
    const visible = el => {
        if (!el) return false;
        const r = el.getBoundingClientRect(), s = getComputedStyle(el);
        return r.width > 0 && r.height > 0 &&
            s.display !== 'none' && s.visibility !== 'hidden';
    };
    const result = {
        route_query: location.pathname === '/builder/rc/edit'
            ? (new URLSearchParams(location.search).get('type') === 'news'
                ? 'type_news' : 'editor_other_query') : 'other_route',
        edui_count: bucket(document.querySelectorAll('#edui1').length),
        iframe_count: bucket(document.querySelectorAll('iframe#ueditor_0').length),
        body_count: 'unobserved', body_writable: 'unobserved',
        top_other_editables: bucket([...document.querySelectorAll('[contenteditable="true"]')]
            .filter(el => !el.closest('[data-testid="news-title-input"]') && visible(el)).length),
        parent_ue: present(window.UE), parent_v2: present(window.UE_V2),
        child_ue: 'unobserved', child_v2: 'unobserved',
        bound_instances: 'unobserved',
    };
    const frames = document.querySelectorAll('iframe#ueditor_0');
    if (frames.length !== 1) return result;
    const frame = frames[0];
    try {
        const doc = frame.contentDocument;
        if (doc) {
            const bodies = doc.querySelectorAll("body.view[contenteditable='true']");
            result.body_count = bucket(bodies.length);
            if (bodies.length === 1)
                result.body_writable = bodies[0].isContentEditable &&
                    visible(frame) && visible(bodies[0]) ? 'yes' : 'no';
        }
        const child = frame.contentWindow;
        if (child) {
            result.child_ue = present(child.UE);
            result.child_v2 = present(child.UE_V2);
        }
    } catch (e) {}
    try {
        if (window.UE_V2) {
            result.bound_instances = bucket(Object.values(window.UE_V2.instants || {})
                .filter(e => e && e.iframe === frame && e.container?.contains(frame)).length);
        } else result.bound_instances = '0';
    } catch (e) {}
    return result;
}"""


def _server_body_matches(value: object, expected_html: str) -> bool:
    if not isinstance(value, str) or not value or len(value) > 2_000_000:
        return False
    preserved, expected, actual = baijiahao_format.compare_format(
        expected_html, value,
    )
    return preserved and expected.text_length > 0 and expected == actual


class _BaijiaServerSaveProbe:
    """In-memory server evidence; persisted result contains fixed categories only."""

    def __init__(self, expected_html: str, expected_title: str) -> None:
        self.expected_html = expected_html
        self.expected_title = expected_title
        self.write_payload_match = "unobserved"
        self.write_business_ok = "unobserved"
        self.reload_read_body_match = "unobserved"
        self.contract = "unconfirmed"
        self.article_id = ""

    @staticmethod
    def _endpoint(value: str, path: str) -> bool:
        route = urlsplit(value)
        return (route.scheme == "https" and route.hostname == "baijiahao.baidu.com"
                and route.path == path)

    async def save_once(self, page: "Page", save_rule: dict[str, object]) -> None:
        before_route = urlsplit(page.url)
        before_query = parse_qs(before_route.query, keep_blank_values=True)
        before_ids = before_query.get("article_id", [])
        if (before_route.scheme != "https"
                or before_route.hostname != "baijiahao.baidu.com"
                or before_route.path != "/builder/rc/edit"
                or before_query.get("type") != ["news"]
                or len(before_ids) > 1
                or (before_ids and (not before_ids[0] or len(before_ids[0]) > 128))):
            raise PlatformDownError("百家号保存前草稿身份不唯一")
        before_id = before_ids[0] if before_ids else ""
        if "selectors" in save_rule:
            buttons = None
            for selector in save_rule.get("selectors", []):
                candidate = page.locator(selector)
                if (await candidate.count() == 1 and await candidate.is_visible()
                        and await candidate.is_enabled()):
                    buttons = candidate
                    break
            if buttons is None:
                raise PlatformDownError("百家号存草稿控件未唯一确认")
        else:
            if (save_rule.get("locator_kind") != "role_button_exact"
                    or save_rule.get("role") != "button"):
                raise PlatformDownError("百家号存草稿规则未确认")
            buttons = page.get_by_role(
                save_rule["role"], name=save_rule["label"], exact=True,
            )
            if (await buttons.count() != save_rule["count_required"]
                    or not await buttons.is_visible()
                    or not await buttons.is_enabled()):
                raise PlatformDownError("百家号存草稿控件未唯一确认")
        try:
            async with page.expect_response(
                lambda r: self._endpoint(r.url, "/pcui/article/save")
                and r.request.method == "POST",
                timeout=15000,
            ) as response_info:
                await buttons.click(timeout=5000)
            response = await response_info.value
            if response.status != 200:
                raise ValueError("save_http")
            raw = response.request.post_data
            if not isinstance(raw, str) or len(raw) > 2_000_000:
                raise ValueError("save_payload")
            form = parse_qs(raw, keep_blank_values=True, strict_parsing=True)
            if (form.get("type") != ["news"] or
                    form.get("title") != [self.expected_title] or
                    len(form.get("content", [])) != 1 or
                    (before_id and form.get("article_id") != [before_id]) or
                    (not before_id and form.get("article_id") not in (None, [""])) or
                    not _server_body_matches(form["content"][0], self.expected_html)):
                raise ValueError("save_payload")
            self.write_payload_match = "1"
            reply = await response.json()
            if not isinstance(reply, dict) or type(reply.get("errno")) is not int or reply["errno"] != 0:
                raise ValueError("save_business")
            receipt_ids = set()
            for owner in (reply, reply.get("data"), reply.get("ret")):
                if isinstance(owner, dict) and "article_id" in owner:
                    value = owner["article_id"]
                    if not isinstance(value, (str, int)) or isinstance(value, bool):
                        raise ValueError("save_identity")
                    text = str(value)
                    if not text or len(text) > 128:
                        raise ValueError("save_identity")
                    receipt_ids.add(text)
            if len(receipt_ids) > 1 or (not before_id and len(receipt_ids) != 1):
                raise ValueError("save_identity")
            if before_id and receipt_ids and receipt_ids != {before_id}:
                raise ValueError("save_identity")
            self.write_business_ok = "yes"
            for _ in range(20):
                route = urlsplit(page.url)
                article_ids = parse_qs(route.query).get("article_id", [])
                expected_id = before_id or next(iter(receipt_ids))
                if (route.path == before_route.path
                        and len(article_ids) == 1
                        and article_ids[0] == expected_id):
                    self.article_id = expected_id
                    return
                await asyncio.sleep(0.25)
            raise ValueError("save_identity")
        except Exception:
            raise PlatformDownError("百家号本次正文服务端保存未确认") from None

    async def verify_reload_response(
        self, response: object, article_id: str, cover_token: str,
        cover_rule: dict[str, object],
    ) -> None:
        try:
            if (not self._endpoint(response.url, "/pcui/article/edit")
                    or response.status != 200):
                raise ValueError("get_route")
            reply = await response.json()
            if not isinstance(reply, dict) or reply.get("errno") != 0:
                raise ValueError("get_business")
            article = reply.get("data", {}).get("article")
            if not isinstance(article, dict) or str(article.get("article_id", "")) != article_id:
                raise ValueError("get_identity")
            if (article.get("title") != self.expected_title
                    or not _server_body_matches(article.get("content"), self.expected_html)):
                raise ValueError("get_body")
            self.reload_read_body_match = "yes"
            cover = article.get("cover_images")
            if (article.get("cover_layout") != cover_rule["layout"] or
                    not isinstance(cover, str) or not cover or len(cover) > 100_000 or
                    not isinstance(cover_token, str) or not cover_token):
                bk.mark_failure_substage("baijia_body_server_cover_mismatch")
                raise ValueError("get_cover")
            try:
                cover_items = json.loads(cover)
            except (TypeError, ValueError):
                cover_items = None
            source_value = (
                cover_items[0].get(cover_rule["source_key"])
                if isinstance(cover_items, list) and len(cover_items) == 1
                and isinstance(cover_items[0], dict) else None
            )
            source_matches = (
                _canonical_baijia_resource_url(source_value)
                == _canonical_baijia_resource_url(cover_token)
                if cover_rule["source_compare"] == "canonical_pre_save_dom"
                else source_value == cover_token
            )
            if (cover_rule["images_encoding"] != "json_array" or
                    cover_rule["source_compare"] not in {
                        "exact_pre_save_dom", "canonical_pre_save_dom",
                    } or
                    not isinstance(cover_items, list) or
                    len(cover_items) != cover_rule["count_required"] or
                    not isinstance(cover_items[0], dict) or
                    not source_matches):
                bk.mark_failure_substage("baijia_body_server_cover_mismatch")
                raise ValueError("get_cover")
            self.contract = "confirmed"
        except Exception:
            raise PlatformDownError("百家号同一草稿服务端回读未确认") from None

    def fixed_result(self) -> dict[str, str]:
        return {
            "write_payload_match": self.write_payload_match,
            "write_http_2xx": "1" if self.write_business_ok == "yes" else "0",
            "reload_read_body_match": self.reload_read_body_match,
            "contract": self.contract,
        }


def _native_paste_shape_ready(
    shape: dict[str, str], *, ignore_unrelated_editables: bool = False,
) -> bool:
    """Allow only the observed model-free, unique writable UEditor iframe."""
    required = {
        "route_query": "type_news", "edui_count": "1", "iframe_count": "1",
        "body_count": "1", "body_writable": "yes",
        "parent_ue": "absent",
        "parent_v2": "absent", "child_ue": "absent", "child_v2": "absent",
        "bound_instances": "0",
    }
    if not ignore_unrelated_editables:
        required["top_other_editables"] = "0"
    return all(shape.get(key) == expected for key, expected in required.items())


_DEFAULT_BK_EVAL_SCRIPT = bk.eval_script


async def _eval_main_world_script(
    page: "Page",
    script: str | None,
    default: Any = None,
    *,
    _func: str | None = None,
    _arg: Any = None,
    timeout: float | None = None,
) -> Any:
    """Evaluate UEditor main-world globals (UE_V2/UE) under Patchright.

    Patchright runs page.evaluate in an isolated world by default, where
    document is shared but window.UE_V2 is undefined. Preserve monkeypatched
    bk.eval_script hooks and non-Patchright Page doubles unchanged.
    """
    extra_kw: dict[str, Any] = {} if timeout is None else {"timeout": timeout}
    if bk.eval_script is not _DEFAULT_BK_EVAL_SCRIPT:
        return await bk.eval_script(
            page, script, default=default, _func=_func, _arg=_arg, **extra_kw,
        )
    evaluate = getattr(page, "evaluate", None)
    if not callable(evaluate):
        return default
    supports_isolated_kw = False
    try:
        supports_isolated_kw = (
            "isolated_context" in inspect.signature(evaluate).parameters
        )
    except (TypeError, ValueError):
        supports_isolated_kw = False
    if not supports_isolated_kw:
        return await bk.eval_script(
            page, script, default=default, _func=_func, _arg=_arg, **extra_kw,
        )
    effective_timeout = 30.0 if timeout is None else timeout
    try:
        if _func is not None:
            return await asyncio.wait_for(
                evaluate(_func, _arg, isolated_context=False),
                timeout=effective_timeout,
            )
        if script is None:
            return default
        return await asyncio.wait_for(
            evaluate(bk._strip_iife(script), isolated_context=False),
            timeout=effective_timeout,
        )
    except Exception as exc:  # noqa: BLE001
        _log.debug("eval_main_world_script failed", extra={"fields": {"err": str(exc)}})
        return default


async def _probe_baijia_editor_shape(page: "Page") -> dict[str, str]:
    observed = await _eval_main_world_script(
        page, None, default=None, _func=_BAIJIA_EDITOR_SHAPE_JS, _arg=None, timeout=2.0,
    )
    shape = {
        key: "unobserved" for key in bk.BAIJIA_EDITOR_SHAPE_FIELDS
        if key != "page_errors"
    }
    if isinstance(observed, dict) and set(observed) == set(shape) and all(
        type(value) is str and value in bk.BAIJIA_EDITOR_SHAPE_FIELDS[key]
        for key, value in observed.items()
    ):
        return observed
    return shape


async def _probe_ueditor_binding_snapshot(page: "Page") -> str:
    """Return a fixed read-only binding category for the current editor page."""
    observed = await _eval_main_world_script(
        page, None, default=None, _func=_UE_BINDING_SNAPSHOT_JS, _arg=None, timeout=2.0,
    )
    return observed if observed in _UE_BINDING_SNAPSHOT_STATES else "unobserved"


_UE_MODEL_WINDOWS = frozenset({
    "target_ambiguous", "parent_v2_late", "child_probe_unavailable",
    "child_v2_only", "both_missing",
})


async def _probe_ueditor_model_window(page: "Page") -> str:
    """Classify model ownership without reading content or touching controls."""
    observed = await _eval_main_world_script(
        page, None, default=None, _func=_UE_MODEL_WINDOW_JS, _arg=None, timeout=2.0,
    )
    return observed if observed in _UE_MODEL_WINDOWS else "child_probe_unavailable"


def _bounded_editor_count(value: object) -> int:
    return min(64, max(0, value)) if isinstance(value, int) and not isinstance(value, bool) else 0


async def _probe_ueditor_write_state(page: "Page", editor: fk.DetectedEditor) -> dict[str, str | int]:
    """Read only editor APIs and target counts, without reading article content."""
    state: dict[str, str | int] = {
        "editor_capability": "probe_unavailable",
        "frame_count": 0,
        "editor_instance_count": 0,
        "editor_body_candidate_count": 0,
    }
    try:
        observed = await asyncio.wait_for(
            _eval_main_world_script(page, None, default=None, _func=_UE_WRITE_CAPABILITY_JS, _arg=None),
            timeout=2.0,
        )
        if not isinstance(observed, list) or len(observed) != 3:
            return state
        capability, frames, instances = observed
        if capability not in _UE_CAPABILITY_STATES:
            return state
        state["frame_count"] = _bounded_editor_count(frames)
        state["editor_instance_count"] = _bounded_editor_count(instances)
        candidates = await asyncio.wait_for(
            editor.root.evaluate(
                "selector => document.querySelectorAll(selector).length", editor.selector
            ),
            timeout=2.0,
        )
        state["editor_body_candidate_count"] = _bounded_editor_count(candidates)
        state["editor_capability"] = capability
    except Exception:  # noqa: BLE001 - diagnostic failure cannot block one body write
        pass
    return state


async def _wait_for_ueditor_write_state(
    page: "Page", editor: fk.DetectedEditor, *, timeout_s: float = 2.0,
    require_v2: bool = False,
) -> dict[str, str | int]:
    """Wait read-only for the observed iframe model to attach."""
    loop = asyncio.get_running_loop()
    deadline = loop.time() + max(0.0, timeout_s)
    observed: dict[str, str | int] = {
        "editor_capability": "probe_unavailable", "frame_count": 0,
        "editor_instance_count": 0, "editor_body_candidate_count": 0,
    }
    while True:
        remaining = deadline - loop.time()
        if remaining <= 0:
            return observed
        try:
            observed = await asyncio.wait_for(
                _probe_ueditor_write_state(page, editor), timeout=remaining,
            )
        except asyncio.TimeoutError:
            return observed
        if require_v2 and (
            observed["editor_capability"] == "v2_bound_write_ready"
            and observed["frame_count"] == 1
            and observed["editor_instance_count"] == 1
            and observed["editor_body_candidate_count"] == 1
        ):
            return observed
        retryable = require_v2 or observed["editor_capability"] == "probe_unavailable" or (
            observed["frame_count"] == 1
            and observed["editor_body_candidate_count"] == 1
            and observed["editor_capability"] in {"ue_missing", "api_missing"}
        )
        if not retryable:
            return observed
        remaining = deadline - loop.time()
        if remaining <= 0:
            return observed
        await asyncio.sleep(min(0.5, remaining))


def _model_failure_substage(observed: dict[str, str | int]) -> str:
    if observed["frame_count"] != 1:
        return "baijia_model_frame_ambiguous"
    if observed["editor_body_candidate_count"] != 1:
        return "baijia_model_body_ambiguous"
    capability = observed["editor_capability"]
    return {
        "probe_unavailable": "baijia_model_probe_unavailable",
        "ue_missing": "baijia_model_ue_missing",
        "api_missing": "baijia_model_api_missing",
        "v2_unbound": "baijia_model_v2_unbound",
        "instance_write_ready": "baijia_model_legacy_only",
        "getter_only": "baijia_model_legacy_only",
    }.get(capability, "baijia_model_api_missing")


def _model_lifecycle_failure_substage(observed: dict[str, str]) -> str:
    """Classify three read-only API snapshots; timing does not establish cause."""
    pre_refresh = observed.get("before_binding_refresh")
    post_refresh = observed.get("after_binding_refresh")
    before = observed.get("before_title")
    if pre_refresh == "ready" and post_refresh == "missing" and before == "both_missing":
        return "baijia_model_v2_absent_after_refresh"
    if pre_refresh in {"unobserved", "unconfirmed"} and post_refresh == "missing":
        return "baijia_model_lifecycle_unconfirmed"
    title = observed.get("after_title")
    cover = observed.get("after_cover")
    if (before, title, cover) == ("both_missing", "both_missing", "both_missing"):
        if pre_refresh == "missing" and post_refresh == "missing":
            return "baijia_model_v2_absent_all_stages"
        return "baijia_model_lifecycle_unconfirmed"
    present = {"parent_v2_late", "child_v2_only"}
    if before in present and title == "both_missing" and cover == "both_missing":
        return "baijia_model_v2_absent_after_title"
    if title in present and cover == "both_missing":
        return "baijia_model_v2_absent_after_cover"
    if cover in present:
        return "baijia_model_v2_absent_before_body"
    return "baijia_model_lifecycle_unconfirmed"


# 整体超时(对齐 Go ctx 5 分钟)。
_OVERALL_TIMEOUT_S = 300.0
_DESKTOP_MANUAL_OVERALL_TIMEOUT_S = 1800.0
# 慢代理下 React 外壳会先以隐藏态挂载标题框，随后 UEditor(#edui1) 完成初始化才显形；
# 首等与重载均需留足窗口，避免过早中止正在挂载的编辑页导致误报 baijia_title_missing。
_EDITOR_INITIAL_TITLE_TIMEOUT_S = 25.0
_EDITOR_RELOAD_LOAD_TIMEOUT_MS = 25000
_EDITOR_RELOAD_TITLE_TIMEOUT_S = 25.0

# ── 百度旋转验证码(passMod)打码 ────────────────────────────────────────────
# 选择器来自真实调试包 selfmedia-debug-4522:passMod 弹窗内联在主页面(非 iframe)。
# 流程:截可见圆形旋转图 → 调 geepass 单图旋转拿"顺时针摆正角度"→ 拖滑块 → 复验消失。
_ROT_IMG_SEL = ".passMod_spin-context"  # 可见圆形旋转图区(截图喂打码)
_ROT_HANDLE_SEL = ".passMod_slide-btn"  # 滑块拖拽手柄(其父元素=轨道)
_ROT_REFRESH_SEL = ".passMod_dialog-footer-refresh, .refresh-pos"  # 「换一张」
_ROT_MAX_ATTEMPTS = 3  # 最多尝试次数(失败换图重试)
# 拖拽距离映射:滑块拖满整条可用轨道 = 图旋转一整圈(360°)。**这是默认假设**,真实过码
# 成功率靠失败调试包 captcha/ 里的角度/几何/轨迹离线校准(拖拽像素 = angle/360 × 可用轨道宽,
# 可用轨道宽 = 轨道内宽 − 手柄宽 − 两侧 padding)。
_ROT_FULL_TURN_DEG = 360.0


# ── JS 片段(逐字搬 Go,多实参的改为单实参数组解构)─────────────────────────

# 标题:focus → 全选当前内容(含恢复的旧草稿)→ insertText 替换选区,返回替换后可见文本。
_TITLE_SET_JS = (
    "([selector, t]) => {"
    " const el = document.querySelector(selector);"
    " if (!el) return '__noel__';"
    " el.focus();"
    " try { document.execCommand('selectAll', false, null); } catch (e) {}"
    " try { document.execCommand('insertText', false, t); } catch (e) {}"
    " return (el.textContent || '');"
    "}"
)

# 关百家号新手引导遮罩(cheetah-tour-mask 等会吞封面/正文/发布区点击)。best-effort。
_DISMISS_TOUR_JS = r"""() => {
    const roots=[...document.querySelectorAll('[class*="cheetah-tour"],[class*="guide-mask"],[class*="driver-overlay"],[class*="driver-popover"],[class*="newbie"]')];
    roots.forEach(root => root.querySelectorAll('button,[class*="btn"],[role="button"]').forEach(el => {
        const t = (el.textContent||'').trim();
        if (t==='我知道了'||t==='知道了'||t==='跳过'||t==='不再提示'||t==='完成'||t==='知道啦') {
            try { el.click(); } catch(e){}
        }
    }));
    roots.forEach(el => {
        try { el.remove(); } catch(e){}
    });
    document.querySelectorAll('svg,div,section').forEach(el => {
        try {
            const cs = getComputedStyle(el);
            const z = parseInt(cs.zIndex)||0;
            const r = el.getBoundingClientRect();
            const cls = String(el.className);
            if (z >= 1000 && (cs.position==='fixed'||cs.position==='absolute') && r.width>500 && r.height>500
                && /mask|overlay|tour|guide/i.test(cls)) {
                el.style.display='none'; el.style.pointerEvents='none';
            }
        } catch(e){}
    });
    return true;
}"""

# 定位封面入口、滚入视野、标记 data-geo-cover-tile 并点击(有副作用)。真站两形态:
#   ① 已带封面(debug-4555):新版打开草稿自动带封面(#bjhNewsCover 内 picproxy <img>)+ hover「更换」按钮 →
#      点「更换」开重选 modal(合成 click 对隐藏 overlay 按钮也触发 handler,不依赖真显形)。
#   ② 空态(debug-4559):封面 tile 显示「选择封面」(FeEditorApp-*-default 方块,带 inline width/height)→ 点方块开上传 modal;
#      ⚠ 必须排除 <label> 里的表单标签「设置封面」(DOM 顺序先于真 tile,误命中→点 label 打不开 modal,正是 4559 的失败根因)。
_LOCATE_COVER_TILE_JS = r"""() => {
    const root = document.querySelector('#bjhNewsCover') || document.body;
    // ① 已带封面:先派发 hover 让 overlay 显形(best-effort),再点「更换」按钮开重选 modal。
    // 只认 picproxy(封面回显固定走 baidu picproxy 代理);活动投稿 banner 是 bdstatic 直链,绝不误命中。
    const existing = root.querySelector('img[src*="picproxy"]');
    if (existing) {
        const wrap = existing.closest('div') || existing;
        for (const t of ['mouseover','mouseenter','mousemove']) {
            try { wrap.dispatchEvent(new MouseEvent(t, {bubbles:true, view:window})); } catch (e) {}
        }
        const repl = [...root.querySelectorAll('button,[role="button"],span,div')].find(e => {
            const al = (e.getAttribute && e.getAttribute('aria-label')) || '';
            const tx = (e.textContent || '').trim();
            return /更换封面|更换/.test(al) || (tx === '更换' && e.childElementCount === 0);
        });
        if (repl) {
            repl.setAttribute('data-geo-cover-tile', '1');
            try { repl.scrollIntoView({block:'center'}); } catch (e) {}
            try { repl.click(); } catch (e) {}
            return JSON.stringify({mode:'replace', tag: repl.tagName});
        }
        // 更换按钮没定位到:点封面缩略图本身兜底。
        existing.setAttribute('data-geo-cover-tile', '1');
        try { existing.scrollIntoView({block:'center'}); existing.click(); } catch (e) {}
        return JSON.stringify({mode:'existing-click'});
    }
    // ② 空态:定位封面上传 tile 点开 modal。
    // 词表只含 tile 内真实文案;绝不含「设置封面」(那是 label 表单标签,点它不弹 modal)。
    // 排除 <label> 后代,避免误命中表单标签。
    const TXT = ['选择封面','选择封面图','添加封面','上传封面'];
    const txtEl = [...document.querySelectorAll('div,span,button')].find(e => {
        if (e.childElementCount !== 0) return false;
        if (e.offsetParent === null) return false;
        if (e.closest('label')) return false;
        return TXT.includes((e.textContent||'').trim());
    });
    if (!txtEl) return 'no';
    // 从文字往上找真 tile 方块:优先带 inline width/height 的容器(FeEditorApp-*-default),否则退尺寸范围。
    let tile = txtEl;
    for (let n = txtEl, i = 0; n && n !== root && i < 6; n = n.parentElement, i++) {
        const st = n.getAttribute('style') || '';
        const r = n.getBoundingClientRect();
        if ((/width:\s*\d+px/.test(st) && /height:\s*\d+px/.test(st)) ||
            (r.width >= 100 && r.width <= 620 && r.height >= 80 && r.height <= 320)) { tile = n; break; }
    }
    tile.setAttribute('data-geo-cover-tile', '1');
    try { tile.scrollIntoView({block: 'center'}); } catch (e) {}
    try { tile.click(); } catch (e) {}
    return JSON.stringify({mode:'tile', tag: tile.tagName, cls: String(tile.className).slice(0, 40)});
}"""

# 封面 tile 合成完整鼠标事件序列兜底(免疫抢焦点)。
_COVER_SYNTH_CLICK_JS = r"""() => {
    const el = document.querySelector('[data-geo-cover-tile="1"]');
    if (!el) return false;
    try { el.scrollIntoView({block:'center'}); } catch (e) {}
    const r = el.getBoundingClientRect();
    const o = {bubbles:true, cancelable:true, view:window, clientX:r.left+r.width/2, clientY:r.top+r.height/2};
    for (const t of ['pointerdown','mousedown','pointerup','mouseup','click']) {
        try { el.dispatchEvent(new MouseEvent(t, o)); } catch (e) {}
    }
    return true;
}"""

# 封面区现状诊断(失败时拼进报错,供远程排障)。best-effort。
_COVER_DIAG_JS = r"""() => {
    const cov=[];
    document.querySelectorAll('div,span,button').forEach(e => {
        if (e.childElementCount !== 0) return;
        const t=(e.textContent||'').trim();
        if (t && t.includes('封面')) cov.push(t.slice(0,12)+(e.offsetParent===null?'(隐藏)':''));
    });
    const files=[]; document.querySelectorAll('input[type=file]').forEach(e => files.push(e.accept||'(any)'));
    const masks=[];
    document.querySelectorAll('div,svg').forEach(e => {
        const cs=getComputedStyle(e); const z=parseInt(cs.zIndex)||0; const r=e.getBoundingClientRect();
        if (z>=1000 && r.width>400 && r.height>400 && (cs.position==='fixed'||cs.position==='absolute'))
            masks.push('z'+z+' '+String(e.className).slice(0,24));
    });
    return JSON.stringify({封面文案:[...new Set(cov)].slice(0,8), file输入:files, 高z遮罩:masks.slice(0,4)});
}"""

# 封面「确定」按钮:文案前缀匹配(上传后是「确定 (1)」),可用则合成 click。
_COVER_CONFIRM_JS = r"""() => {
    const b=[...document.querySelectorAll('button')].find(e=>{const t=(e.textContent||'').trim(); return (t.startsWith('确定')||t.startsWith('确认')) && e.offsetParent!==null;});
    if(!b) return 'none';
    const dis = b.disabled || b.getAttribute('aria-disabled')==='true' || /\bdisabled\b/i.test(String(b.className));
    if(dis) return 'disabled';
    b.click();
    return 'clicked';
}"""

# UEditor 正文区可编辑判定。
_EDITOR_EDITABLE_JS = r"""() => !!(document.body && document.body.isContentEditable)"""

# 清空 UEditor 正文区及内嵌图上传残留的 bjh-image-container，
# 再通过编辑器模型写入新的正文。
_CLEAR_BODY_JS = r"""(selector) => {
    const body = document.querySelector(selector);
    if (!body) return false;
    try { body.innerHTML = ''; return true; } catch(e){ return false; }
}"""


# UEditor 官方模型写入。真站不同版本可能把实例放在 UE.instants 或
# UE.getEditor('ueditor_0')，两路均只操作正文模型，不触碰发布控件。
_UEDITOR_OFFICIAL_WRITE_JS = r"""(html) => {
__UE_V2_BIND__
    try {
        let editor = null;
        if (window.UE_V2) {
            if (v2Matches.length !== 1) return false;
            editor = v2Matches[0];
        } else {
            if (!window.UE) return false;
            const instants = window.UE.instants || {};
            const keys = Object.keys(instants);
            if (keys.length) editor = instants[keys[0]];
            if (!editor && window.UE.getEditor) editor = window.UE.getEditor('ueditor_0');
        }
        if (!editor) return false;
        if (editor.setContent) {
            editor.setContent(html, false);
            return true;
        }
        if (editor.execCommand) {
            editor.execCommand('insertHtml', html);
            return true;
        }
    } catch(e) {}
    return false;
}""".replace("__UE_V2_BIND__", _UE_V2_BIND_JS)

_UEDITOR_OFFICIAL_CLEAR_JS = r"""() => {
__UE_V2_BIND__
    try {
        let editor = null;
        if (window.UE_V2) {
            if (v2Matches.length !== 1) return false;
            editor = v2Matches[0];
        } else {
            if (!window.UE) return false;
            const instants = window.UE.instants || {};
            const keys = Object.keys(instants);
            editor = keys.length ? instants[keys[0]] : null;
            if (!editor && window.UE.getEditor) editor = window.UE.getEditor('ueditor_0');
        }
        if (!editor || !editor.setContent) return false;
        editor.setContent('', false);
        return true;
    } catch(e) { return false; }
}""".replace("__UE_V2_BIND__", _UE_V2_BIND_JS)

_READ_UEDITOR_MODEL_HTML_JS = r"""() => {
__UE_V2_BIND__
    let editor = null;
    if (window.UE_V2) {
        if (v2Matches.length !== 1) return null;
        editor = v2Matches[0];
    } else {
        const editors = Object.values(window.UE?.instants || {})
            .filter(e => typeof e?.getContent === 'function');
        if (editors.length > 1) return null;
        // Legacy builds can expose only getEditor, without a registered instance.
        editor = editors[0] || window.UE?.getEditor?.('ueditor_0');
    }
    return typeof editor?.getContent === 'function' ? editor.getContent() : null;
}""".replace("__UE_V2_BIND__", _UE_V2_BIND_JS)

_REPLACE_UEDITOR_MODEL_JS = r"""(html) => {
__UE_V2_BIND__
    let editor = null;
    if (window.UE_V2) {
        if (v2Matches.length !== 1) return false;
        editor = v2Matches[0];
    } else {
        const editors = Object.values(window.UE?.instants || {})
            .filter(e => typeof e?.setContent === 'function');
        if (editors.length > 1) return false;
        editor = editors[0] || window.UE?.getEditor?.('ueditor_0');
    }
    if (typeof editor?.setContent !== 'function') return false;
    try { editor.setContent(html, false); return true; }
    catch (e) { return false; }
}""".replace("__UE_V2_BIND__", _UE_V2_BIND_JS)

_READ_BODY_HTML_JS = r"""(selector) => {
    const bodies = [...document.querySelectorAll(selector)]
        .filter(e => e.getClientRects().length && e.isContentEditable);
    return bodies.length === 1 ? bodies[0].innerHTML : null;
}"""

# The fallback uses a real browser paste. A DOM mutation alone is not proof that
# Baijia accepted the article; require trusted input and a reload proof.
_ARM_NATIVE_BODY_PROOF_JS = r"""(selector) => {
    const bodies = document.querySelectorAll(selector);
    if (bodies.length !== 1 || !bodies[0].isContentEditable ||
        !bodies[0].getClientRects().length) return false;
    const body = bodies[0], proof = {body, paste:false, input:false};
    window.__geoBaijiaBodyProof = proof;
    body.addEventListener('paste', e => {
        if (e.isTrusted && body.contains(e.target)) proof.paste = true;
    }, true);
    body.addEventListener('input', e => {
        if (e.isTrusted && body.contains(e.target)) {
            proof.input = true;
            try { window.parent.__geoBaijiaSaveProof.pasted = true; } catch (_) {}
        }
    }, true);
    return true;
}"""
_READ_NATIVE_BODY_PROOF_JS = r"""(selector) => {
    const bodies = document.querySelectorAll(selector);
    const proof = window.__geoBaijiaBodyProof;
    return bodies.length === 1 && proof?.body === bodies[0] &&
        proof.paste === true && proof.input === true;
}"""
_ARM_NATIVE_SAVE_PROOF_JS = r"""() => {
    const labels = () => [...document.querySelectorAll('body *')]
        .filter(e => e.children.length === 0 && e.getClientRects().length &&
            ['保存中', '已保存'].includes((e.textContent || '').trim()))
        .map(e => (e.textContent || '').trim());
    if (labels().filter(x => x === '保存中').length) return false;
    const proof = {pasted:false, saving:false, savedAbsent:false, saved:false};
    window.__geoBaijiaSaveProof = proof;
    const observer = new MutationObserver(() => {
        if (!proof.pasted) return;
        const current = labels();
        const savingCount = current.filter(x => x === '保存中').length;
        const savedCount = current.filter(x => x === '已保存').length;
        // Old "已保存" may coexist with this attempt's "保存中". It cannot
        // confirm this body write until it disappears and a new saved state
        // appears after saving ends.
        if (savingCount === 1) {
            proof.saving = true;
            if (savedCount === 0) proof.savedAbsent = true;
        }
        if (proof.saving && proof.savedAbsent &&
            savingCount === 0 && savedCount === 1) proof.saved = true;
    });
    observer.observe(document.body, {subtree:true, childList:true, characterData:true});
    proof.observer = observer;
    return true;
}"""
_READ_NATIVE_SAVE_PROOF_JS = r"""() => {
    const proof = window.__geoBaijiaSaveProof;
    return !!(proof?.pasted && proof.saving && proof.saved);
}"""
_STOP_NATIVE_SAVE_PROOF_JS = r"""() => {
    const proof = window.__geoBaijiaSaveProof;
    proof?.observer?.disconnect();
    return !!(proof?.pasted && proof.saving && proof.saved);
}"""


_PASTE_BODY_HTML_JS = r"""async (args) => {
    const body = document.querySelector(args.selector);
    if (!body || !body.isContentEditable) return false;
    body.focus();
    let changed = false;
    const observer = new MutationObserver(records => {
        if (records.length) changed = true;
    });
    observer.observe(body, {subtree:true, childList:true, characterData:true});
    try {
        const dt = new DataTransfer();
        dt.setData('text/html', args.html);
        dt.setData('text/plain', '');
        const ev = new ClipboardEvent('paste', {bubbles:true, cancelable:true, clipboardData:dt});
        try { Object.defineProperty(ev, 'clipboardData', {value:dt}); } catch(e) {}
        body.dispatchEvent(ev);
        // Observe only whether the editor accepted the paste; never read its
        // text or HTML.  A dispatched event alone is not acceptance evidence.
        for (let i = 0; i < 25 && !changed; i++) {
            await new Promise(resolve => setTimeout(resolve, 200));
        }
        return changed;
    } catch(e) {
        return false;
    } finally {
        observer.disconnect();
    }
}"""

_DOM_INPUT_BODY_JS = r"""(args) => {
    const body = document.querySelector(args.selector);
    if (!body) return false;
    body.focus();
    body.innerHTML = args.html;
    body.dispatchEvent(new InputEvent('input', {bubbles:true, inputType:'insertFromPaste'}));
    body.dispatchEvent(new Event('change', {bubbles:true}));
    return true;
}"""

# 合成 paste 喂 UEditor 上传内嵌图(Go 三实参 → 这里单实参数组解构)。
_PASTE_IMAGE_JS = r"""(args) => {
    const b64 = args[0], mime = args[1], name = args[2];
    const arr = Uint8Array.from(atob(b64), c => c.charCodeAt(0));
    const file = new File([arr], name, {type: mime});
    const dt = new DataTransfer();
    dt.items.add(file);
    const evt = new ClipboardEvent('paste', {clipboardData: dt, bubbles: true, cancelable: true});
    try { Object.defineProperty(evt, 'clipboardData', {value: dt}); } catch (e) {}
    document.body.focus();
    document.body.dispatchEvent(evt);
    return true;
}"""

# 读 paste 上传产生的 picproxy URL。
_READ_PASTED_IMG_JS = r"""() => { const im = document.querySelector('img[data-from-paste]'); return im ? (im.getAttribute('src')||im.src||'') : ''; }"""

# 删掉粘贴残留 img(连同只含它的空 <p>)。
_DEL_PASTED_IMG_JS = r"""() => {
    const im = document.querySelector('img[data-from-paste]');
    if (!im) return;
    const p = im.closest('p');
    im.remove();
    if (p && !p.textContent.trim() && !p.querySelector('img')) p.remove();
}"""

# 合成点「发布」。检查点后仍须唯一、可见、可用；不明时不补点。
_PUBLISH_CLICK_JS = r"""() => {
    const buttons = [...document.querySelectorAll('button[data-testid="publish-btn"]')];
    if (buttons.length !== 1) return false;
    const b = buttons[0];
    if (!b.getClientRects().length || b.disabled ||
        b.getAttribute('aria-disabled') === 'true' ||
        getComputedStyle(b).pointerEvents === 'none') return false;
    const label = (b.innerText || b.textContent || '').replace(/[\s\u200B\u200C\u200D\uFEFF]/g, '');
    if (label !== '发布') return false;
    b.click();
    return true;
}"""

# 二次确认只允许在唯一可见确认面板内标记唯一精确按钮。
# 禁止页面级扫描，也禁止裸「确认/确定」，避免命中编辑器、引导层或其他弹窗。
_MARK_PUBLISH_CONFIRM_JS = r"""() => {
    document.querySelectorAll('[data-geo-bjh-confirm="1"]').forEach(e=>e.removeAttribute('data-geo-bjh-confirm'));
    const norm=s=>(s||'').replace(/[\s\u200B\u200C\u200D\uFEFF]/g,'');
    const visible=e=>{
        if(!e) return false;
        const r=e.getBoundingClientRect();
        const cs=getComputedStyle(e);
        return r.width>2&&r.height>2&&cs.display!=='none'&&cs.visibility!=='hidden'&&cs.opacity!=='0';
    };
    const labels=new Set(['确认发布','继续发布','确定发布']);
    const raw=[...document.querySelectorAll(
        '[role="dialog"],.ant-modal,.cheetah-modal,[class*="Dialog"],[class*="dialog"],[class*="Modal"],[class*="modal"]'
    )].filter(visible);
    // 通用 class 选择器常同时命中外壳和内层面板；只保留最内层可见 surface。
    const scopes=raw.filter(s=>!raw.some(o=>o!==s&&s.contains(o)));
    const matches=[];
    for(const scope of scopes){
        const buttons=[...scope.querySelectorAll('button,[role="button"]')].filter(b=>
            visible(b)&&!b.disabled&&b.getAttribute('aria-disabled')!=='true'&&labels.has(norm(b.textContent))
        );
        if(buttons.length) matches.push({scope,buttons});
    }
    if(matches.length===0) return 'none';
    if(matches.length!==1) return 'ambiguous-panel';
    if(matches[0].buttons.length!==1) return 'ambiguous-button';
    matches[0].buttons[0].setAttribute('data-geo-bjh-confirm','1');
    return 'ready';
}"""

# 成功文案检测(对齐 Go HasR 正则)。
_SUCCESS_TEXT_JS = r"""() => { const re=/提交成功|正在审核|提交审核|发布成功|发表成功/; return re.test(document.body ? (document.body.innerText||'') : ''); }"""

_MARK_EXISTING_SUCCESS_MODAL_JS = r"""() => {
    document.querySelectorAll('.publish-success-modal').forEach(el =>
        el.setAttribute('data-geo-bjh-old-success', '1'));
    return true;
}"""
_NEW_SUCCESS_MODAL_JS = r"""() => {
    const nodes = [...document.querySelectorAll('.publish-success-modal')].filter(el => {
        const rect = el.getBoundingClientRect();
        return !el.hasAttribute('data-geo-bjh-old-success') && rect.width > 1 &&
            rect.height > 1 && /提交成功|正在审核|提交审核|发布成功|发表成功/.test(el.innerText || '');
    });
    if (nodes.length !== 1) return {ok:false, href:''};
    const a = nodes[0].querySelector('a.view-article');
    return {ok:true, href:a ? (a.getAttribute('href') || a.href || '') : ''};
}"""

# 平台拒绝文案抽取(命中返回提示原文截 120 字)。
_REJECTION_JS = r"""() => {
    const re = /今日.{0,6}0\s*篇|内容质量不足|存在违规|不能发布|发布失败|内容不符合|不符合.{0,8}要求/;
    for (const sel of ['[class*="dialog"]','[class*="Dialog"]','[class*="modal"]','[class*="Modal"]','[class*="toast"]','[class*="Toast"]','[class*="message"]','[class*="Message"]']) {
        for (const el of document.querySelectorAll(sel)) {
            if (el.offsetParent === null) continue;
            const t = (el.innerText || '').replace(/\s+/g, ' ').trim();
            if (t && re.test(t)) return t.slice(0, 120);
        }
    }
    const body = document.body ? document.body.innerText : '';
    for (const line of body.split('\n')) {
        const t = line.replace(/\s+/g, ' ').trim();
        if (t && re.test(t)) return t.slice(0, 120);
    }
    return '';
}"""

_POST_SUBMIT_GUARD_JS = r"""() => {
    const visible = (el) => {
        if (!el) return false;
        const r = el.getBoundingClientRect();
        const cs = getComputedStyle(el);
        return r.width > 0 && r.height > 0 && cs.display !== 'none' &&
            cs.visibility !== 'hidden';
    };
    const visibleLeafText = [...document.querySelectorAll('body *')]
        .filter(el => visible(el) && el.childElementCount <= 4)
        .map(el => (el.textContent || '').replace(/\s+/g, ' ').trim())
        .filter(t => t && t.length <= 80);
    const href = String(location.href || '').toLowerCase();
    const login = href.includes('passport.baidu.com') ||
        /\/builder\/rc\/(?:login|register|auth)(?:\/|$)/.test(location.pathname.toLowerCase()) ||
        visibleLeafText.some(t => /扫码登录|账号密码登录|请先登录|登录后进入/.test(t));
    const captcha = visibleLeafText.some(t =>
        /百度安全验证|请完成.{0,6}验证|拖动.{0,4}滑块|向右滑动|完成下方.{0,4}验证/.test(t));
    return {ready: document.readyState === 'complete', login, captcha};
}"""

# 内容管理页抓最新文章 id。
_EXTRACT_ID_JS = r"""() => { for (const a of document.querySelectorAll('a[href]')) { const m=(a.href||'').match(/\/s\?id=(\d{15,})/); if(m) return m[1]; } return ''; }"""

# Read-only post-submit surface probe returning only fixed enums (never text,
# URLs, or article IDs). Used exclusively for unknown diagnostics; never
# turns review/submission copy into published success.
_BAIJIA_POST_SUBMIT_SURFACE_JS = r"""(binding) => {
  const boundId = typeof binding === 'string' ? binding : (binding?.article_id || '');
  const safeBound = typeof boundId === 'string' && /^[1-9][0-9]{5,39}$/.test(boundId) ? boundId : '';
  const safeTitle = typeof binding === 'object' && typeof binding?.title === 'string'
    ? binding.title.replace(/\s+/g, ' ').trim().slice(0, 128) : '';
  const visible = (el) => {
    if (!el) return false;
    const r = el.getBoundingClientRect();
    const cs = getComputedStyle(el);
    return r.width > 0 && r.height > 0 && cs.display !== 'none' && cs.visibility !== 'hidden';
  };
  const extractId = (rawHref) => {
    if (typeof rawHref !== 'string' || !rawHref) return '';
    try {
      const u = new URL(rawHref, location.origin);
      if (u.protocol !== 'https:' || u.hostname !== 'baijiahao.baidu.com' || u.pathname !== '/s') {
        return '';
      }
      const id = u.searchParams.get('id') || u.searchParams.get('nid') || '';
      return /^[1-9][0-9]{5,39}$/.test(id) ? id : '';
    } catch (_) {
      return '';
    }
  };
  const linkEntries = [];
  const currentId = extractId(location.href);
  if (currentId) {
    linkEntries.push({id: currentId, el: document.body});
  }
  for (const a of document.querySelectorAll('a[href]')) {
    if (!visible(a)) continue;
    const id = extractId(a.getAttribute('href') || a.href || '');
    if (id) linkEntries.push({id, el: a});
  }
  const uniqueIds = [...new Set(linkEntries.map(x => x.id))];
  const titleEntries = safeTitle ? linkEntries.filter(x => x.el && x.el !== document.body
    && String(x.el.textContent || '').replace(/\s+/g, ' ').trim() === safeTitle) : [];
  const targetEntries = safeBound
    ? linkEntries.filter(x => x.id === safeBound)
    : (titleEntries.length === 1 ? titleEntries : []);
  let articleLink = 'absent';
  if (uniqueIds.length === 0) {
    articleLink = 'absent';
  } else if (safeBound || safeTitle) {
    const matchedIds = new Set(targetEntries.map(x => x.id));
    if (matchedIds.size === 1) {
      articleLink = 'matched';
    } else if (uniqueIds.length > 1) {
      articleLink = 'multiple';
    } else {
      articleLink = 'mismatch';
    }
  } else if (uniqueIds.length > 1) {
    articleLink = 'multiple';
  } else {
    articleLink = 'mismatch';
  }

  let scopeText = '';
  if (safeBound || safeTitle) {
    const matchedAnchors = targetEntries.filter(x => x.el && x.el !== document.body);
    if (matchedAnchors.length >= 1) {
      let cur = matchedAnchors[0].el;
      let chosen = cur;
      for (let depth = 0; depth < 6 && cur && cur !== document.body; depth++) {
        const parent = cur.parentElement;
        if (!parent || parent === document.body) break;
        const otherIds = new Set();
        for (const a of parent.querySelectorAll('a[href]')) {
          if (!visible(a)) continue;
          const aid = extractId(a.getAttribute('href') || a.href || '');
          if (aid && aid !== matchedAnchors[0].id) otherIds.add(aid);
        }
        if (otherIds.size > 0) break;
        chosen = parent;
        cur = parent;
      }
      scopeText = (chosen && chosen.innerText) || '';
    }
  }
  if (!scopeText && uniqueIds.length <= 1 && document.body) {
    scopeText = document.body.innerText || '';
  }
  const norm = String(scopeText || '').replace(/\s+/g, ' ').trim();
  const hasPublished = /已发布|发布成功|发表成功/.test(norm);
  const hasReviewing = /审核中|正在审核|提交审核|待审核|提交成功/.test(norm);
  const hasRejected = /未通过|审核不通过|已驳回|存在违规|不能发布|发布失败|内容质量不足/.test(norm);
  const hitCount = Number(hasPublished) + Number(hasReviewing) + Number(hasRejected);
  let statusMarker = 'none';
  if (hitCount > 1) {
    statusMarker = 'multiple';
  } else if (hasPublished) {
    statusMarker = 'published';
  } else if (hasReviewing) {
    statusMarker = 'reviewing';
  } else if (hasRejected) {
    statusMarker = 'rejected';
  }
  return {articleLink, statusMarker};
}"""


def _now_iso() -> str:
    return datetime.now(timezone.utc).isoformat()


class BaijiahaoPublisher(Publisher):
    """百家号适配器。"""

    code = CODE

    async def classify_post_submit_navigation(
        self, page: "Page", article: Article
    ) -> str | None:
        """Recognize a loaded article or an accepted same-tab creator target."""
        try:
            article_kind = await bk.classify_loaded_article_page(
                page, self._truncate_online_title(article.title or ""), CODE
            )
        except Exception:  # noqa: BLE001 conservative classifier boundary
            article_kind = None
        if article_kind:
            return article_kind

        # Creator pages are success evidence only for the exact tab that held
        # this attempt's editor immediately before its irreversible click.
        if (
            page is not self._final_submit_source_page
            or not self._final_submit_source_was_editor
        ):
            return None
        kind = _baijia_creator_post_submit_kind(getattr(page, "url", "") or "")
        if kind is None:
            return None

        watcher = self._publish_api_watcher
        if watcher is not None:
            await watcher.flush()
            if watcher.business_state in {"rejected", "multiple_requests", "http_failure"}:
                return None
            if watcher.business_state == "accepted":
                self._submission_receipt = "publish_api_accepted"
        if getattr(self, "_submission_receipt", None) != "publish_api_accepted":
            return None

        try:
            guard = await asyncio.wait_for(page.evaluate(_POST_SUBMIT_GUARD_JS), timeout=2.0)
            if (
                not isinstance(guard, dict)
                or guard.get("ready") is not True
                or guard.get("login") is not False
                or guard.get("captcha") is not False
            ):
                return None
            if await asyncio.wait_for(page.evaluate(_REJECTION_JS), timeout=2.0):
                return None
            surface = await asyncio.wait_for(
                page.evaluate(
                    _BAIJIA_POST_SUBMIT_SURFACE_JS,
                    (
                        {
                            "article_id": self._bound_post_submit_article_id(),
                            "title": self._expected_submit_title,
                        }
                        if self._v2_rules_enabled else
                        self._bound_post_submit_article_id()
                    ),
                ),
                timeout=2.0,
            )
        except Exception:  # noqa: BLE001 missing negative evidence fails closed
            return None
        if not isinstance(surface, dict):
            return None
        article_link = surface.get("articleLink")
        status_marker = surface.get("statusMarker")
        # Only accept when the probe actually scoped to a uniquely bound row
        # ("matched") or a single-surface destination with no conflicting links
        # ("absent"), so rejection copy ("未通过"/"已驳回") cannot be skipped.
        if article_link not in {"matched", "absent"}:
            return None
        # "multiple" can contain both success/review and rejection copy; it is
        # deliberately not accepted. On the content list, also require an
        # explicit reviewing/published marker rather than "none".
        allowed_markers = (
            {"reviewing", "published"}
            if kind == "submitted_list"
            else {"none", "reviewing", "published"}
        )
        if (
            status_marker == "reviewing"
            and self._v2_rules_enabled
            and not self._v2_policy("accept_review_pending_as_success", False)
        ):
            return None
        if status_marker not in allowed_markers:
            return None
        return kind

    def __init__(self) -> None:
        # 默认线上;测试覆盖成本地假编辑器服务地址。
        self.editor_url = _DEFAULT_EDITOR_URL
        self.home_url = _DEFAULT_HOME_URL
        self.content_url = _DEFAULT_CONTENT_URL
        # 打码器 + 验证码现场累加器(publish() 时按入参赋值;check_health 等非发文路径保持 None)。
        self._solve_captcha: "SolveCaptcha | None" = None
        self._captcha_trace: "CaptchaTrace | None" = None
        self._body_write_result: bk.BodyWriteResult | None = None
        self._online_rules_enabled = False
        self._v2_rules_enabled = False
        self._online_page_rules: dict | None = None
        self._online_expected_body_html = ""
        self._online_native_body_route = ""
        self._online_native_cover_token = ""
        self._expected_submit_title = ""
        self._online_submit_checkpoint_started = False
        self._online_title_write_started = False
        self._online_prewrite_refresh_used = False
        self._online_subject_hash = ""
        self._online_account_name = ""
        self._online_stable_name = ""
        self._online_stable_binding = None
        self._online_stable_bound = False
        self._online_subject_observer: BaijiaSubjectObserver | None = None
        self._model_lifecycle: dict[str, str] = {}
        self._pageerror_count: int | None = None
        self._pageerror_handler = None
        self._publish_api_watcher: _BaijiaPublishAPIWatcher | None = None
        self._pre_submit_editor_article_id = ""
        self._final_submit_source_page: Page | None = None
        self._final_submit_source_was_editor = False

    def _v2_selectors(self, name: str) -> tuple[str, ...]:
        if not self._v2_rules_enabled or not self._online_page_rules:
            return ()
        values = self._online_page_rules.get("selectors", {}).get(name, [])
        return tuple(value for value in values if isinstance(value, str) and value)

    def _v2_labels(self, name: str) -> tuple[str, ...]:
        if not self._v2_rules_enabled or not self._online_page_rules:
            return ()
        values = self._online_page_rules.get("labels", {}).get(name, [])
        return tuple(value for value in values if isinstance(value, str) and value)

    def _v2_policy(self, name: str, default: bool = False) -> bool:
        if not self._v2_rules_enabled or not self._online_page_rules:
            return default
        value = self._online_page_rules.get("policies", {}).get(name, default)
        return value if type(value) is bool else default

    def _v2_platform_value(self, name: str, default: Any = None) -> Any:
        if not self._v2_rules_enabled or not self._online_page_rules:
            return default
        return self._online_page_rules.get("platform_specific", {}).get(name, default)

    def _v2_timeout(self, name: str, default: float) -> float:
        if not self._v2_rules_enabled or not self._online_page_rules:
            return default
        value = self._online_page_rules.get("timeouts", {}).get(name, default)
        return float(value) if type(value) in {int, float} else default

    async def _v2_first_visible_selector(
        self, page: "Page", name: str, timeout: float, fallback: str,
    ) -> str:
        selectors = self._v2_selectors(name) or (fallback,)
        loop = asyncio.get_running_loop()
        deadline = loop.time() + max(0.0, timeout)
        for index, selector in enumerate(selectors):
            remaining = max(0.05, deadline - loop.time())
            slots = max(1, len(selectors) - index)
            try:
                await bk.wait_visible(
                    page, "css", selector, "", max(0.05, remaining / slots),
                )
                return selector
            except Exception:
                if loop.time() >= deadline:
                    break
        raise PlatformDownError(f"百家号{name}控件未出现")

    def _stable_id_proof(self) -> dict[str, str]:
        if self._v2_rules_enabled and self._online_page_rules:
            return {
                "settings_path": self._online_page_rules["routes"]["settings_path"],
                "container_locator": '[class*="userInfoBox"]',
                "id_locator": '[class*="bjhIdName"]',
                "name_locator": '[class*="userName"]',
            }
        return self._online_page_rules["identity"]["stable_id_proof"]

    def _title_max_len(self) -> int:
        value = self._v2_platform_value("title_max_len", _TITLE_MAX_RUNES)
        return value if type(value) is int and value > 0 else _TITLE_MAX_RUNES

    def _truncate_online_title(self, raw: str) -> str:
        title = (raw or "").strip()
        maximum = self._title_max_len()
        return title if len(title) <= maximum else title[:maximum].rstrip(_TITLE_TRIM_CUTSET)

    def _relaxed_body_readback(
        self, expected: bk.StructureSummary, actual: bk.StructureSummary,
    ) -> bool:
        return bool(
            self._v2_rules_enabled
            and not self._v2_policy("strict_structure_readback", True)
            and expected.text_length > 0
            and bk.text_coverage(expected, actual) == 1.0
            and actual.image == expected.image
        )

    def _draft_save_rule(self) -> dict[str, object]:
        if self._v2_rules_enabled:
            return {
                "selectors": list(self._v2_selectors("draft_save")),
                "labels": list(self._v2_labels("draft_save")),
            }
        return self._online_page_rules["actions"]["draft_save"]

    def _server_cover_rule(self) -> dict[str, object]:
        if self._v2_rules_enabled:
            return {
                "layout": "one", "images_encoding": "json_array",
                "count_required": 1, "source_key": "src",
                "source_compare": "canonical_pre_save_dom",
            }
        return self._online_page_rules["fields"]["cover"]["server_readback"]

    async def desktop_prepare_editor(self, page: "Page", account: Account) -> None:
        """Open the fixed editor once before desktop's strict baseline.

        The desktop coordinator establishes its recovery baseline before it
        calls ``publish``. A blank React root must stop this attempt; another
        navigation cannot inherit the first document's loader-bound permit.
        No form, captcha, tour or final-submit control changes before baseline.
        """
        secure_navigate = getattr(page, "desktop_baijia_navigate_editor", None)
        if callable(secure_navigate):
            # The desktop gate must correlate its own CDP Page.navigate loader
            # with the committed editor document before the publisher reads it.
            await secure_navigate(self.editor_url)
        else:
            try:
                await page.goto(
                    self.editor_url, wait_until="commit",
                    timeout=int(self._v2_timeout("navigation_s", 30.0) * 1000),
                )
            except Exception:
                # A committed document can keep loading after Playwright's
                # timeout. Its URL and editor controls are checked below, and the
                # desktop baseline still decides whether it is safe to proceed.
                if not str(getattr(page, "url", "") or "").strip() or page.url == "about:blank":
                    raise
        guarded_wait = getattr(page, "desktop_baijia_wait_for_load_or_rejection", None)
        if callable(guarded_wait):
            # The desktop gate owns navigation provenance. A denied navigation
            # must interrupt this otherwise 25-second browser load wait.
            await guarded_wait()
        else:
            try:
                await page.wait_for_load_state("load", timeout=25000)
            except Exception:  # noqa: BLE001 editor structure is authoritative
                pass
        guarded_preflight = getattr(page, "desktop_baijia_guard_preflight", None)
        if callable(guarded_preflight):
            await guarded_preflight(self._ensure_editor_ready(page, preflight=True))
        else:
            await self._ensure_editor_ready(page, preflight=True)

    # ── 保活检测 ────────────────────────────────────────────────────────────
    async def check_health(self, page: "Page", account: Account) -> bool:
        return await check_authenticated_shell(
            page, url=self.home_url, platform_name="百家号",
            auth_cookie_names=("BDUSS",),
            login_url_markers=("passport.baidu.com", "/builder/rc/login"),
            login_texts=("扫码登录", "账号密码登录", "请先登录"),
            shell_selectors=("a[href*='/builder/rc/content']", "[class*='user-info']", "[class*='userInfo']"),
            shell_texts=(),
            challenge_texts=("安全验证", "拖动滑块", "人机验证"),
            stable_shell_polls=3,
        )

    # ── 发布主流程 ──────────────────────────────────────────────────────────
    async def publish(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None" = None,
        solve_captcha: "SolveCaptcha | None" = None,
        captcha_trace: "CaptchaTrace | None" = None,
    ) -> PublishResult:
        """线上整体 5 分钟超时；桌面人工提交保留 30 分钟核对时间。

        solve_captcha/captcha_trace 由 api/publish 按 inspect.signature 门控注入(均可 None:
        未配打码时遇验证码回落人工,与接入前行为一致)。
        """
        self._solve_captcha = solve_captcha
        self._captcha_trace = captcha_trace
        self._online_rules_enabled = False
        self._v2_rules_enabled = False
        self._online_page_rules = None
        self.editor_url = _DEFAULT_EDITOR_URL
        self.content_url = _DEFAULT_CONTENT_URL
        self._online_expected_body_html = ""
        self._online_native_body_route = ""
        self._online_native_cover_token = ""
        self._expected_submit_title = ""
        self._online_submit_checkpoint_started = False
        self._online_title_write_started = False
        self._online_prewrite_refresh_used = False
        self._online_subject_hash = ""
        self._online_account_name = ""
        self._online_stable_name = ""
        self._online_stable_binding = None
        self._online_stable_bound = False
        self._online_subject_observer = None
        self._model_lifecycle = {}
        self._pageerror_count = None
        self._pageerror_handler = None
        self._publish_api_watcher = None
        self._pre_submit_editor_article_id = ""
        self._final_submit_source_page = None
        self._final_submit_source_was_editor = False
        if opts is not None and opts.page_rules_version:
            if opts.desktop_execution:
                raise PlatformDownError("百家号页面规则与执行模式不匹配，已停止")
            if is_v2_rules_version(opts.page_rules_version):
                try:
                    rules = load_platform_rules_v2(
                        "baijiahao", version=opts.page_rules_version,
                    )
                except ValueError:
                    raise PlatformDownError("百家号页面规则不可用，已停止") from None
                self._v2_rules_enabled = True
                self.editor_url = "https://baijiahao.baidu.com" + rules["routes"]["editor_path"]
            else:
                from .baijiahao_page_rules import (
                    load_baijiahao_page_rules, require_baijiahao_page_rules_ready,
                )
                try:
                    rules = load_baijiahao_page_rules(version=opts.page_rules_version)
                except ValueError:
                    raise PlatformDownError("百家号页面规则不可用，已停止") from None
                # Enter the existing writer only with the reviewed page contract;
                # it checks the authenticated editor subject before any field write.
                try:
                    require_baijiahao_page_rules_ready(rules)
                except ValueError:
                    raise PlatformDownError("百家号页面规则证据待验证，已停止") from None
            if opts.page_rules_version != rules["rules_version"]:
                raise PlatformDownError("百家号页面规则版本不匹配，已停止")
            bound_hash = str(account.platform_subject_hash or "").strip()
            if bound_hash and not re.fullmatch(r"[0-9a-f]{64}", bound_hash):
                raise PlatformDownError("百家号账号主体证据无效，已停止")
            self._online_page_rules = rules
            self._online_subject_hash = bound_hash
            self._online_account_name = unicodedata.normalize(
                "NFC", account.account_name or ""
            ).strip()
            self._online_rules_enabled = True
            if self._v2_rules_enabled or rules["rules_version"] in {"2026-12-06.1", "2026-12-06.2", "2026-12-06.3", "2026-12-06.4", "2026-12-06.5", "2026-12-06.6", "2026-12-06.7", "2026-12-06.8", "2026-12-06.9", "2026-12-06.10"}:
                self._online_stable_binding = opts._baijia_subject_binding
                if not opts.dry_run and self._online_stable_binding is None:
                    raise PlatformDownError("百家号账号绑定回执不可用，已停止")
            try:
                self._online_subject_observer = BaijiaSubjectObserver(page)
            except Exception:  # noqa: BLE001 no authenticated response means no write
                raise PlatformDownError("百家号账号主体监听不可用，已停止") from None
        if self._online_page_rules and self._online_page_rules["rules_version"] in {"2026-12-06.8", "2026-12-06.9", "2026-12-06.10"}:
            try:
                self._pageerror_count = 0
                def on_pageerror(_error: object) -> None:
                    self._pageerror_count = min(2, (self._pageerror_count or 0) + 1)
                page.on("pageerror", on_pageerror)
                self._pageerror_handler = on_pageerror
            except Exception:  # noqa: BLE001 diagnostic only
                self._pageerror_count = None
        timeout_s = (
            _DESKTOP_MANUAL_OVERALL_TIMEOUT_S
            if getattr(page, "_geo_desktop_manual_final", False)
            else _OVERALL_TIMEOUT_S
        )
        try:
            return await asyncio.wait_for(
                self._run(page, account, article, opts, on_step), timeout=timeout_s
            )
        except asyncio.TimeoutError:
            if self._online_submit_checkpoint_started:
                raise UnknownError("百家号最终提交后超时，结果待核验且禁止重试") from None
            raise PlatformDownError("百家号发文超时") from None
        finally:
            if self._pageerror_handler is not None:
                try:
                    page.remove_listener("pageerror", self._pageerror_handler)
                except Exception:  # noqa: BLE001 cleanup cannot change result
                    pass
                self._pageerror_handler = None
            if self._online_subject_observer is not None:
                self._online_subject_observer.close()
                self._online_subject_observer = None

    async def _assert_online_subject(
        self, page: "Page", *, allow_prewrite_refresh: bool = False,
    ) -> None:
        if self._v2_rules_enabled or (
            self._online_page_rules and self._online_page_rules["rules_version"] in {"2026-12-06.1", "2026-12-06.2", "2026-12-06.3", "2026-12-06.4", "2026-12-06.5", "2026-12-06.6", "2026-12-06.7", "2026-12-06.8", "2026-12-06.9", "2026-12-06.10"}
        ):
            await self._assert_online_stable_subject(page, allow_prewrite_refresh=allow_prewrite_refresh)
            return
        observer = self._online_subject_observer
        if observer is None:
            bk.mark_failure_substage("baijia_subject_observer_missing")
            raise PlatformDownError("百家号账号主体证据缺失，已停止")
        waiter = getattr(observer, "wait_result", None)
        subject, name = (
            await waiter(page) if callable(waiter) else await observer.result(page)
        )
        observed_hash = hash_baijiahao_subject(subject)
        reason_reader = getattr(observer, "failure_reason", None)
        reason = reason_reader(page) if callable(reason_reader) else ""
        can_response_refresh = getattr(observer, "can_prewrite_uid_refresh", None)
        refresh_reason_confirmed = (
            reason == "uid_missing"
            or (
                reason == "response_uid_missing"
                and callable(can_response_refresh)
                and can_response_refresh(page)
            )
        )
        if (
            not observed_hash and refresh_reason_confirmed
            and allow_prewrite_refresh
            and not self._online_prewrite_refresh_used
            and not self._online_title_write_started
            and not self._online_submit_checkpoint_started
        ):
            # Only before the first title write. A fresh editor load can
            # initialize its UID and replay the page's own author request;
            # the post-reload observer must establish full identity again.
            self._online_prewrite_refresh_used = True
            try:
                await page.reload(wait_until="commit", timeout=30000)
                await self._ensure_editor_ready(page)
                await self._require_legacy_editor_layout(page)
            except Exception:  # noqa: BLE001 uncertain page remains a hard stop
                bk.mark_failure_substage("baijia_subject_uid_missing")
                raise PlatformDownError("百家号账号主体重新加载失败，已停止") from None
            subject, name = (
                await waiter(page) if callable(waiter) else await observer.result(page)
            )
            observed_hash = hash_baijiahao_subject(subject)
            reason = reason_reader(page) if callable(reason_reader) else ""
        if not observed_hash and reason in {
            "request_missing", "response_missing", "evidence_unbound"
        } and self._online_account_name:
            recovery = getattr(observer, "recover_authenticated_subject", None)
            if callable(recovery):
                # One authenticated, same-origin read before any field write.
                # The observer checks route generation, page UID, proxy state,
                # and the exact account name; an invalid site response cannot
                # be replaced by this fallback.
                subject, name = await recovery(page, self._online_account_name)
                observed_hash = hash_baijiahao_subject(subject)
                reason = reason_reader(page) if callable(reason_reader) else ""
        if not observed_hash:
            substage = {
                "request_missing": "baijia_subject_request_missing",
                "response_missing": "baijia_subject_response_missing",
                "response_invalid": "baijia_subject_response_invalid",
                "response_http_invalid": "baijia_subject_response_http_invalid",
                "response_unreadable": "baijia_subject_response_unreadable",
                "response_author_missing": "baijia_subject_response_author_missing",
                "response_uid_route_changed": "baijia_subject_response_uid_route_changed",
                "response_uid_corp_mode": "baijia_subject_response_uid_corp_mode",
                "response_uid_mode_other": "baijia_subject_response_uid_mode_other",
                "response_uid_missing": "baijia_subject_response_uid_missing",
                "response_uid_type": "baijia_subject_response_uid_type",
                "response_uid_shape": "baijia_subject_response_uid_shape",
                "response_uid_unconfirmed": "baijia_subject_response_uid_unconfirmed",
                "route_unconfirmed": "baijia_subject_route_unconfirmed",
                "account_mode_corp": "baijia_subject_account_mode_corp",
                "account_mode_missing": "baijia_subject_account_mode_missing",
                "account_mode_other": "baijia_subject_account_mode_other",
                "uid_missing": "baijia_subject_uid_missing",
                "uid_type": "baijia_subject_uid_type",
                "uid_shape": "baijia_subject_uid_shape",
                "uid_unconfirmed": "baijia_subject_uid_unconfirmed",
                "uid_changed": "baijia_subject_uid_changed",
                "payload_invalid": "baijia_subject_payload_invalid",
                "page_changed": "baijia_subject_page_changed",
                "name_mismatch": "baijia_subject_name_mismatch",
            }.get(reason, "baijia_subject_evidence_missing")
            if reason in {"uid_missing", "response_uid_missing"} and not self._online_submit_checkpoint_started:
                probe = getattr(observer, "probe_missing_uid", None)
                if callable(probe):
                    try:
                        substage = await probe(page, self._online_account_name) or substage
                    except Exception:  # noqa: BLE001 probe cannot change publish safety
                        pass
            if (
                reason in {"uid_missing", "response_uid_missing"}
                and substage == "baijia_subject_uid_missing_auth_absent"
            ):
                # The page-owned author response can still classify its own
                # author/proxy/candidate fields without another request. This
                # diagnostic cannot authorize an editor write.
                captured = getattr(observer, "captured_response_profile_category", None)
                category = (
                    captured(page, self._online_account_name)
                    if callable(captured) else ""
                )
                if category and category != "baijia_subject_response_profile_missing":
                    substage = category
                elif reason == "response_uid_missing":
                    substage = "baijia_subject_response_uid_missing_auth_absent"
            bk.mark_failure_substage(substage)
            if self._online_subject_hash:
                raise PlatformDownError("百家号账号主体与认领账号不一致，已停止")
            raise PlatformDownError("百家号当前页面账号主体无法确认，已停止")
        if self._online_subject_hash and observed_hash != self._online_subject_hash:
            bk.mark_failure_substage("baijia_subject_mismatch")
            raise PlatformDownError("百家号账号主体与认领账号不一致，已停止")
        if not self._online_subject_hash:
            # Old accounts may lack a persisted subject hash. In that case the
            # authenticated author must also exactly match the system account.
            if not self._online_account_name or name != self._online_account_name:
                bk.mark_failure_substage("baijia_subject_name_mismatch")
                raise PlatformDownError("百家号账号主体与认领账号不一致，已停止")
            self._online_subject_hash = observed_hash

    @staticmethod
    def _mark_stable_editor_author_failure(
        phase: str, observer: Any, page: "Page", expected_name: str = "",
    ) -> None:
        reader = getattr(observer, "stable_author_failure_reason", None)
        reason = reader(page, expected_name) if callable(reader) else ""
        if phase == "initial":
            substage = {
                "request_missing": "baijia_subject_editor_author_initial_request_missing",
                "response_missing": "baijia_subject_editor_author_initial_response_missing",
                "response_unbound": "baijia_subject_editor_author_initial_response_unbound",
                "response_rejected": "baijia_subject_editor_author_initial_response_rejected",
                "route_changed": "baijia_subject_editor_author_initial_route_changed",
                "page_ambiguous": "baijia_subject_editor_author_initial_route_changed",
            }.get(reason, "baijia_subject_editor_author_initial_unconfirmed")
        elif phase == "settings":
            substage = {
                "name_mismatch": "baijia_subject_editor_author_settings_name_mismatch",
                "author_changed": "baijia_subject_editor_author_settings_author_changed",
                "route_changed": "baijia_subject_editor_author_settings_route_changed",
                "page_ambiguous": "baijia_subject_editor_author_settings_route_changed",
                "request_missing": "baijia_subject_editor_author_settings_lost",
                "response_missing": "baijia_subject_editor_author_settings_lost",
                "response_unbound": "baijia_subject_editor_author_settings_lost",
                "response_rejected": "baijia_subject_editor_author_settings_lost",
            }.get(reason, "baijia_subject_editor_author_settings_unconfirmed")
        else:
            substage = {
                "request_missing": "baijia_subject_editor_author_refresh_request_missing",
                "response_missing": "baijia_subject_editor_author_refresh_response_missing",
                "response_unbound": "baijia_subject_editor_author_refresh_response_unbound",
                "response_rejected": "baijia_subject_editor_author_refresh_response_rejected",
                "name_mismatch": "baijia_subject_editor_author_refresh_name_mismatch",
                "route_changed": "baijia_subject_editor_author_refresh_route_changed",
                "page_ambiguous": "baijia_subject_editor_author_refresh_route_changed",
            }.get(reason, "baijia_subject_editor_author_refresh_unconfirmed")
        bk.mark_failure_substage(substage)

    async def _assert_online_stable_subject(
        self, page: "Page", *, allow_prewrite_refresh: bool = False,
    ) -> None:
        """Prove the current editor and settings card describe one stable ID."""
        observer = self._online_subject_observer
        if observer is None or not self._online_page_rules:
            bk.mark_failure_substage("baijia_subject_observer_missing")
            raise PlatformDownError("百家号账号主体证据缺失，已停止")
        if self._v2_rules_enabled and self._online_stable_bound:
            if not self._online_stable_name or not await observer.wait_authenticated_author(
                page, self._online_stable_name,
            ):
                self._mark_stable_editor_author_failure(
                    "refresh", observer, page, self._online_stable_name,
                )
                raise PlatformDownError("百家号编辑页作者证据不足，已停止")
            return
        if not await observer.wait_authenticated_author_present(page):
            refresher = getattr(observer, "refresh_settled_editor_author", None)
            if not (
                not self._online_submit_checkpoint_started
                and callable(refresher)
                and await refresher(page)
                and await observer.wait_authenticated_author_present(page)
            ):
                self._mark_stable_editor_author_failure("initial", observer, page)
                raise PlatformDownError("百家号编辑页作者证据不足，已停止")
        subject, name, reason = await read_stable_subject(
            page, self._stable_id_proof()
        )
        observed_hash = hash_baijiahao_subject(subject)
        if reason or not observed_hash:
            substage = {
                "settings_route_unconfirmed": "baijia_subject_settings_route_unconfirmed",
                "settings_route_changed": "baijia_subject_settings_route_changed",
                "settings_profile_missing": "baijia_subject_settings_profile_missing",
                "settings_profile_invalid": "baijia_subject_settings_profile_invalid",
                "settings_dom_unconfirmed": "baijia_subject_settings_dom_unconfirmed",
                "settings_author_mismatch": "baijia_subject_settings_author_mismatch",
                "settings_unavailable": "baijia_subject_settings_unavailable",
            }.get(reason, "baijia_subject_settings_unconfirmed")
            bk.mark_failure_substage(substage)
            raise PlatformDownError("百家号账号设置页证据不足，已停止")
        if self._online_stable_name and name != self._online_stable_name:
            bk.mark_failure_substage("baijia_subject_author_changed")
            raise PlatformDownError("百家号平台作者已变化，已停止")
        if self._online_subject_hash and observed_hash != self._online_subject_hash:
            bk.mark_failure_substage("baijia_subject_mismatch")
            raise PlatformDownError("百家号平台账号已变化，已停止")
        if not await observer.wait_authenticated_author(page, name):
            self._mark_stable_editor_author_failure("settings", observer, page, name)
            raise PlatformDownError("百家号编辑页作者证据不足，已停止")
        if allow_prewrite_refresh and not self._online_stable_bound:
            if self._online_title_write_started or self._online_submit_checkpoint_started:
                bk.mark_failure_substage("baijia_subject_prewrite_required")
                raise PlatformDownError("百家号首次绑定必须在写入前完成")
            await self._observe_model_binding(page, "before_binding_refresh")
            # Revalidate the editor after the settings detour; no old response
            # from the previous document generation may authorize the write.
            try:
                await page.reload(wait_until="commit", timeout=30000)
                await self._ensure_editor_ready(page)
                await self._require_legacy_editor_layout(page)
            except Exception:
                bk.mark_failure_substage("baijia_subject_editor_refresh_failed")
                raise PlatformDownError("百家号编辑页重新核验失败，已停止") from None
            if not await observer.wait_authenticated_author(page, name):
                refresher = getattr(observer, "refresh_settled_editor_author", None)
                if not (
                    not self._online_submit_checkpoint_started
                    and callable(refresher)
                    and await refresher(page)
                    and await observer.wait_authenticated_author(page, name)
                ):
                    self._mark_stable_editor_author_failure("refresh", observer, page, name)
                    raise PlatformDownError("百家号编辑页作者证据不足，已停止")
            if self._online_stable_binding is not None:
                try:
                    await self._online_stable_binding(observed_hash)
                except Exception:
                    bk.mark_failure_substage("baijia_subject_binding_unacknowledged")
                    raise PlatformDownError("百家号账号绑定未落库，已停止") from None
            self._online_subject_hash = observed_hash
            self._online_stable_name = name
            self._online_stable_bound = True
        elif not self._online_stable_bound:
            bk.mark_failure_substage("baijia_subject_prewrite_required")
            raise PlatformDownError("百家号账号主体尚未绑定，已停止")

    async def _assert_online_subject_after_checkpoint(self, page: "Page") -> None:
        if not self._online_rules_enabled:
            return
        try:
            await self._assert_online_subject(page)
        except Exception:  # noqa: BLE001 uncertainty after checkpoint is never retryable
            raise UnknownError(
                "检查点后百家号账号主体无法确认，未点击且禁止重试"
            ) from None

    async def _run(
        self, page: "Page", account: Account, article: Article, opts: PublishOpts,
        on_step: "OnStep | None" = None,
    ) -> PublishResult:
        # Publisher 实例可被常驻 worker 复用；上一篇文章的格式校验结果绝不能放行下一篇。
        self._body_write_result = None
        self._online_expected_body_html = ""
        self._legacy_layout_confirmed = False
        self._model_lifecycle = {}
        desktop_kw = {"desktop_execution": True} if opts.desktop_execution else {}

        # 1) 打开编辑器(cookie 已由 api/publish 注入,不重复注入)。
        bk.mark_pre_submit_stage("editor_navigation")
        if not desktop_editor_prepared(page):
            try:
                await page.goto(
                    self.editor_url, wait_until="commit",
                    timeout=int(self._v2_timeout("navigation_s", 30.0) * 1000),
                )
            except Exception as exc:  # noqa: BLE001
                bk.mark_editor_navigation_result("navigation_error")
                raise PlatformDownError("打开编辑器失败", detail=str(exc)) from exc
            # 百家号编辑器是 SPA,导航后常再做客户端重定向;容忍 load 报错,真正"加载好"以关键元素出现为准。
            try:
                await page.wait_for_load_state("load", timeout=25000)
            except Exception:  # noqa: BLE001
                pass
        await self._dismiss_tour(page, **desktop_kw)

        # 1.5) 强信号风控早探:登录失效 / 百度安全验证 / 未开通注册 / 封号 → 立即给确切原因
        # (不空等标题框 30s 超时后再报笼统的「标题框未出现」)。
        _signal, fatal = await self._classify_page(page)
        if fatal is not None:
            # 打开编辑器即弹百度旋转验证码:先尝试打码过码,过了继续发文,过不了才回落人工。
            if _signal == "captcha" and await self._try_solve_captcha(page):
                pass
            else:
                raise fatal

        # 1.6) 编辑器就绪门:root 空白时仅做既有的有限次重新导航检查。
        if opts.desktop_execution:
            await self._ensure_editor_ready(page, preflight=True)
        else:
            await self._ensure_editor_ready(page)

        # The legacy writer uses UEditor-specific model and image APIs. Prove
        # that layout before creating a partial title/cover draft. A different
        # editor (including the observed FeEditorApp variant) needs its own
        # verified write and readback path.
        await self._require_legacy_editor_layout(page)
        if self._online_rules_enabled:
            await self._assert_online_subject(
                page,
                allow_prewrite_refresh=bool(
                    self._online_page_rules
                    and (
                        self._v2_rules_enabled
                        or self._online_page_rules["identity"].get("prewrite_uid_recovery")
                    )
                ),
            )

        await self._observe_model_binding(page, "after_binding_refresh")
        await self._observe_model_lifecycle(page, "before_title")

        # 2) 标题(lexical execCommand insertText,清空再插防雪崩)。
        bk.mark_pre_submit_stage("title_input")
        self._online_title_write_started = True
        await self._fill_title(page, article.title or "", **desktop_kw)
        self._expected_submit_title = self._truncate_online_title(article.title or "")
        await self._observe_model_lifecycle(page, "after_title")

        # 3) 封面(默认强制; v2 可由 steps.optional_steps / on_optional_failure 控制)。
        cover_mode = self._v2_step_mode("cover") if self._v2_rules_enabled else "required"
        if cover_mode != "skip":
            if not (article.cover_local_path or ""):
                if cover_mode == "required" or self._v2_optional_failure_action() == "fail":
                    raise ContentRejectedError("百家号必须有封面图")
            else:
                bk.mark_pre_submit_stage("cover_media")
                try:
                    await self._upload_cover(page, article.cover_local_path, **desktop_kw)
                except Exception as exc:  # noqa: BLE001
                    if (
                        isinstance(exc, (AccountBannedError, CaptchaError, LoginRequiredError))
                        or cover_mode == "required"
                        or self._v2_optional_failure_action() == "fail"
                    ):
                        raise
                    _log.info("baijiahao optional cover", extra={"fields": {"err": str(exc)}})
                await self._observe_model_lifecycle(page, "after_cover")

        # 4) 正文 + 内嵌图(UEditor iframe)。
        bk.mark_pre_submit_stage("body_editor")
        await self._fill_body(page, article, **desktop_kw)

        # AI 生成声明(opts.declare_ai_generated 时勾「发文设置→创作声明→采用AI生成内容」复选框)。隔离 + 非阻断。
        decl_mode = self._v2_step_mode("declaration") if self._v2_rules_enabled else "optional"
        if decl_mode != "skip":
            await self._declare_ai(page, opts)
        if self._online_rules_enabled:
            await self._recheck_online_body_before_submit(page)
            await self._assert_online_subject(page)
        # 5) 发布并抓链接。dry-run 只确认唯一可用的提交边界，不点击。
        if opts.dry_run:
            try:
                if self._v2_rules_enabled:
                    await self._v2_first_visible_selector(
                        page, "submit", self._v2_timeout("field_s", 15.0),
                        _PUBLISH_BTN_SEL,
                    )
                else:
                    await bk.wait_visible(page, "css", _PUBLISH_BTN_SEL, "", 15.0)
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError("dry-run 未找到发布按钮") from exc
            await self._dismiss_tour(page, **desktop_kw)
            await self._unique_publish_button(page)
            return PublishResult(platform_post_id="dry-run")

        url = await self._click_publish_and_extract(
            page, on_step, **desktop_kw
        )
        return PublishResult(
            url=url,
            platform_post_id=stable_post_id_from_url("baijiahao", url),
            published_at=_now_iso(),
            submission_receipt=getattr(self, "_submission_receipt", None),
        )

    def _v2_step_mode(self, step: str) -> str:
        if not self._v2_rules_enabled or not isinstance(self._online_page_rules, dict):
            return "required"
        steps = self._online_page_rules.get("steps") or {}
        if step in (steps.get("required_steps") or []):
            return "required"
        if step in (steps.get("optional_steps") or []):
            return "optional"
        return "skip"

    def _v2_optional_failure_action(self) -> str:
        if not self._v2_rules_enabled or not isinstance(self._online_page_rules, dict):
            return "log_diagnostic"
        return str((self._online_page_rules.get("steps") or {}).get("on_optional_failure", "log_diagnostic"))

    # ── AI 生成内容声明(发文设置→创作声明→采用AI生成内容 复选框)──────────────────
    async def _declare_ai(self, page: "Page", opts: "PublishOpts") -> None:
        """AI 声明尽力勾选；失败只记固定结果，继续发文流程。"""
        if not opts.declare_ai_generated:
            return
        try:
            await self._declare_ai_checked(page, opts)
        except Exception:  # noqa: BLE001 - optional declaration cannot block publishing
            _log.warning("百家号 AI 声明", extra={"fields": {"strategy": "baijiahao_ai_declaration_unconfirmed"}})

    async def _declare_ai_checked(self, page: "Page", opts: "PublishOpts") -> None:
        """尝试声明控件操作并回读；调用方处理未确认结果。"""
        if opts.desktop_execution:
            declaration = page.get_by_text("采用AI生成内容", exact=True)
            if await declaration.count() != 1 or not await declaration.is_visible():
                settings = page.get_by_text("发文设置", exact=True)
                if await settings.count() == 1 and await settings.is_visible():
                    await settings.click(timeout=4000)
            if await declaration.count() != 1 or not await declaration.is_visible():
                raise PlatformDownError("百家号桌面 AI 声明控件未唯一出现")
            checkbox = page.get_by_role("checkbox", name="采用AI生成内容")
            if await checkbox.count() == 1:
                if not await checkbox.is_checked():
                    await checkbox.check(timeout=4000)
            else:
                raise PlatformDownError("百家号桌面 AI 声明缺少可核验复选框")
            if not await checkbox.is_checked():
                raise PlatformDownError("百家号桌面 AI 声明未选中")
            _log.info("百家号 AI 声明", extra={"fields": {"strategy": "baijiahao_ai_declaration_checked"}})
            return
        try:
            probe = r"""()=>{const w=[...document.querySelectorAll('label.cheetah-checkbox-wrapper,.cheetah-checkbox-wrapper,label')].filter(e=>(e.textContent||'').trim()==='采用AI生成内容'&&e.getBoundingClientRect().width>2);if(w.length!==1)return 'unconfirmed';w[0].setAttribute('data-geo-aichk','1');return /checked/.test(String(w[0].className))||!!w[0].querySelector('input[type=checkbox]:checked')?'already':'ready';}"""
            state = await bk.eval_script(
                page, None, default="unconfirmed", _arg=None, _func=probe,
            )
            if state == "unconfirmed":
                opened = await bk.eval_script(
                    page, None, default=False, _arg=None,
                    _func=r"""()=>{const e=[...document.querySelectorAll('*')].filter(x=>x.children.length<=2&&/^发文设置$/.test((x.textContent||'').trim())&&x.getBoundingClientRect().width>2);if(e.length!==1)return false;e[0].click();return true;}""",
                )
                if opened is True:
                    await asyncio.sleep(0.8)
                    state = await bk.eval_script(
                        page, None, default="unconfirmed", _arg=None, _func=probe,
                    )
            if state not in {"ready", "already"}:
                raise PlatformDownError("百家号 AI 声明控件未唯一出现")
            if state == "ready":
                target = page.locator('[data-geo-aichk="1"]')
                if await target.count() != 1:
                    raise PlatformDownError("百家号 AI 声明控件不唯一")
                await target.click(timeout=4000)
                await asyncio.sleep(0.6)
            checked = await bk.eval_script(
                page, None, default=False, _arg=None,
                _func=r"""()=>{const w=document.querySelectorAll('[data-geo-aichk="1"]');return w.length===1&&(/checked/.test(String(w[0].className))||!!w[0].querySelector('input[type=checkbox]:checked'));}""",
            )
            if checked is not True:
                raise PlatformDownError("百家号 AI 声明未确认勾选")
            _log.info("百家号 AI 声明", extra={"fields": {"strategy": "baijiahao_ai_declaration_checked"}})
        except PlatformDownError:
            raise
        except Exception:  # noqa: BLE001
            raise PlatformDownError("百家号 AI 声明无法确认") from None

    # ── 新手引导 ────────────────────────────────────────────────────────────
    async def _dismiss_tour(
        self, page: "Page", *, desktop_execution: bool = False
    ) -> None:
        if desktop_execution:
            for label in ("知道了", "我知道了", "跳过", "关闭"):
                button = page.get_by_role("button", name=label, exact=True)
                if await button.count() == 1 and await button.is_visible():
                    await button.click(timeout=2000)
            return
        await bk.eval_script(page, None, default=None, _func=_DISMISS_TOUR_JS, _arg=None)

    # ── 风控/账号态分类(登录失效 / 未开通 / 百度安全验证)──────────────────────
    async def _classify_page(
        self, page: "Page", strict: bool = False
    ) -> tuple[str, PyBrowserError | None]:
        """读当前 url + body,分类账号态,给出确切失败原因(对齐头条 _classify_page)。

        strict=False(打开编辑器后早探):只对登录失效/百度安全验证/注册确认/封号等**强信号**置错,
        「编辑器还没加载出来」(noeditor)先不报错,交后续 _fill_title 等真流程。
        strict=True 可供独立账号诊断使用；发布流程中的标题超时会把 noeditor
        归为未进入编辑器，不推断登录失效或账号资质。
        """
        s = await bk.eval_script(
            page,
            None,
            default="ok",
            _arg=None,
            _func=r"""()=>{
                const u=(location.href||'').toLowerCase();
                const body=(document.body?document.body.innerText:'').slice(0,6000);
                if(u.includes('passport.baidu.com')) return 'login';
                // 百度安全验证(滑块/转图):只认可见的验证提示,避免预加载隐藏文本误报。
                const cap=[...document.querySelectorAll('*')].some(e=>{
                    if(e.offsetParent===null||e.childElementCount>4)return false;
                    const t=(e.textContent||'').trim();
                    return t.length<=30 && /百度安全验证|请完成.{0,6}验证|拖动.{0,4}滑块|向右滑动|完成下方.{0,4}验证/.test(t);
                });
                if(cap) return 'captcha';
                // 账号未完成注册/实名开通(被重定向到注册确认页)。
                if(/\/register\/confirm|\/theme\/bjh\/register|\/register(\/|$)/.test(u)) return 'register';
                const ban=['账号已被封','账号被冻结','账号已注销','永久封禁','账号存在违规'].find(x=>body.includes(x));
                if(ban) return 'ban:'+ban;
                // 编辑器路径没加载出来(被弹回首页等):弱信号。
                if((location.pathname||'').toLowerCase()==='/builder/rc/home') return 'public_home';
                if(!u.includes('/builder/rc/edit')) return 'noeditor';
                return 'ok';
            }""",
        )
        if not isinstance(s, str) or not s:
            return "ok", None
        if s == "login":
            bk.mark_editor_navigation_result("login_page")
            return s, LoginRequiredError("被重定向到百度登录页,cookie 已失效,请重新登录该账号")
        if s == "captcha":
            return s, CaptchaError(
                "百家号触发百度安全验证(滑块/转图验证码),无人值守无法自动过验证,请人工处理后重试"
            )
        if s == "register":
            return s, LoginRequiredError(
                "账号未完成百家号注册/实名开通(被重定向到注册确认页),请人工登录完成账号资质后重试"
            )
        if s.startswith("ban:"):
            return s, AccountBannedError(f"账号被封禁/冻结:{s}")
        if strict and s == "noeditor":
            return s, LoginRequiredError(
                "账号无法进入百家号发文编辑器(被重定向回首页/其他页),多为账号未开通图文权限或实名未完成,"
                "请人工登录检查账号状态"
            )
        return s, None

    async def _captcha_present(self, page: "Page") -> bool:
        """当前是否弹出可见的百度安全验证(滑块/转图);点发布后轮询用。"""
        return bool(
            await bk.eval_script(
                page,
                None,
                default=False,
                _arg=None,
                _func=r"""()=>[...document.querySelectorAll('*')].some(e=>{
                    if(e.offsetParent===null||e.childElementCount>4)return false;
                    const t=(e.textContent||'').trim();
                    return t.length<=30 && /百度安全验证|请完成.{0,6}验证|拖动.{0,4}滑块|向右滑动|完成下方.{0,4}验证/.test(t);
                })""",
            )
        )

    # ── 百度旋转验证码打码 ──────────────────────────────────────────────────
    async def _try_solve_captcha(self, page: "Page") -> bool:
        """百度旋转验证码打码:截可见圆形旋转图 → 调打码拿摆正角度 → 拖滑块 → 复验消失。

        成功过码 True;未配打码 / 识别不出 / 拖拽后仍在 → False(调用方回落人工 CaptchaError)。
        每次尝试都往 captcha_trace 留证(截图/角度/几何/轨迹/结果),失败或卡住时进失败调试包 captcha/。
        铁律:打码过程任何异常都不外抛,只返回 False → 主流程回落人工,与"未接打码"行为一致。
        """
        solve = self._solve_captcha
        if solve is None:
            return False
        for attempt in range(_ROT_MAX_ATTEMPTS):
            meta: dict = {"index": attempt, "kind": "rotate", "platform": CODE}
            images: dict[str, bytes] = {}
            try:
                img_el = await page.query_selector(_ROT_IMG_SEL)
                handle_el = await page.query_selector(_ROT_HANDLE_SEL)
                if img_el is None or handle_el is None:
                    meta["outcome"] = "no_element"
                    self._trace_captcha(meta, images)
                    return False
                main_png = await img_el.screenshot(type="png")
                images["main.png"] = main_png

                result = await solve(main_png, "rotate", platform_code=CODE, circular=True)
                meta["solve_result"] = result
                angle = (
                    float(result["angle"])
                    if isinstance(result, dict) and result.get("angle") is not None
                    else None
                )
                if angle is None:
                    meta["outcome"] = "solve_failed"  # 识别不出:换图也大概率不出,直接回落人工
                    self._trace_captcha(meta, images)
                    return False

                # 几何:一次 JS 取手柄 + 轨道(手柄父元素)的 viewport 坐标框(与 page.mouse 同坐标系)。
                box = await bk.eval_script(
                    page, None, default=None, _arg=None,
                    _func=r"""()=>{
                        const h=document.querySelector('.passMod_slide-btn');
                        if(!h||h.offsetParent===null)return null;
                        const t=h.parentElement, hr=h.getBoundingClientRect(), tr=t.getBoundingClientRect();
                        return {hx:hr.x, hy:hr.y, hw:hr.width, hh:hr.height, tw:tr.width};
                    }""",
                )
                if not isinstance(box, dict) or not box.get("tw"):
                    meta["outcome"] = "no_geometry"
                    self._trace_captcha(meta, images)
                    return False
                max_drag = max(0.0, float(box["tw"]) - float(box["hw"]) - 6.0)  # 轨道两侧各 3px padding
                drag_px = (angle / _ROT_FULL_TURN_DEG) * max_drag
                start_x = float(box["hx"]) + float(box["hw"]) / 2
                start_y = float(box["hy"]) + float(box["hh"]) / 2
                meta.update({
                    "angle": angle, "max_drag": round(max_drag, 1), "drag_px": round(drag_px, 1),
                    "handle_box": box,
                })

                meta["drag_track"] = await self._human_drag(page, start_x, start_y, drag_px)
                await asyncio.sleep(1.2)  # 等旋转动画 + 服务端校验回执

                after_el = await page.query_selector(_ROT_IMG_SEL)
                if after_el is not None:
                    with contextlib.suppress(Exception):
                        images["after.png"] = await after_el.screenshot(type="png")

                if not await self._captcha_present(page):
                    meta["outcome"] = "passed"
                    self._trace_captcha(meta, images)
                    _log.info("百度旋转验证码打码通过",
                              extra={"fields": {"angle": angle, "drag_px": round(drag_px, 1)}})
                    return True

                meta["outcome"] = "still_present"
                self._trace_captcha(meta, images)
                await self._refresh_captcha(page)  # 换一张重试
                await asyncio.sleep(1.2)
            except Exception as exc:  # noqa: BLE001 打码任何异常都不掩盖主流程,回落人工
                meta["outcome"] = "error"
                meta["error"] = str(exc)
                self._trace_captcha(meta, images)
                _log.warning("百度旋转验证码打码异常", extra={"fields": {"err": str(exc)}})
                return False
        return False

    async def _human_drag(
        self, page: "Page", sx: float, sy: float, dx: float
    ) -> list:
        """从 (sx,sy) 类人地向右拖 dx 像素(smoothstep 缓动 + 轻抖动 + 分步微延时)。返回轨迹点留证。"""
        track: list = []
        await page.mouse.move(sx, sy)
        await page.mouse.down()
        steps = 28
        for i in range(1, steps + 1):
            t = i / steps
            ease = t * t * (3 - 2 * t)  # smoothstep 缓动:起步/收尾慢,中段快,近似人手
            x = sx + dx * ease + random.uniform(-0.6, 0.6)
            y = sy + random.uniform(-1.2, 1.2)
            await page.mouse.move(x, y)
            track.append([round(x, 1), round(y, 1)])
            await asyncio.sleep(random.uniform(0.008, 0.02))
        await asyncio.sleep(0.12)
        await page.mouse.up()
        return track

    async def _refresh_captcha(self, page: "Page") -> None:
        """点验证码「换一张/刷新」(best-effort;找不到就算了,下一轮重试仍用当前图)。"""
        with contextlib.suppress(Exception):
            el = await page.query_selector(_ROT_REFRESH_SEL)
            if el is not None:
                await el.click(timeout=3000)

    def _trace_captcha(self, meta: dict, images: "dict[str, bytes]") -> None:
        """把一次验证码尝试的现场记入 captcha_trace(失败/卡住时由 FailureRecorder 落进调试包)。"""
        tr = self._captcha_trace
        if tr is not None:
            tr.add_attempt(meta=meta, images=images)

    # ── 编辑器就绪门(空白根节点检查)────────────────────────────────────────
    async def _ensure_editor_ready(self, page: "Page", *, preflight: bool = False) -> None:
        """等标题框出现；非桌面预检时 root 空白可做有限次重新导航。

        空白根节点只证明编辑器尚未渲染，不能确定是资源、登录、网络还是
        平台页面原因。页面非空白时沿用现有标题及账号状态检查。
        """
        if await self._wait_title_ok(page, _EDITOR_INITIAL_TITLE_TIMEOUT_S):
            return
        if preflight:
            # Desktop's initial navigation is bound to one CDP loader. A
            # second automatic navigation before the identity baseline adds
            # another document whose provenance may be impossible to prove,
            # and can amplify a platform-side refresh loop. Stop this attempt
            # instead of trying the ordinary publisher's reload recovery.
            _signal, fatal = await self._classify_page(page)
            if fatal is not None:
                raise fatal
            if await self._editor_blank(page):
                bk.mark_editor_navigation_result("resource_stalled")
                bk.mark_failure_substage("baijia_blank_root")
                raise PlatformDownError("百家号编辑器首次加载未渲染，桌面联调已停止")
            return
        blank = await self._editor_blank(page)
        shell_without_title = not blank
        if shell_without_title:
            # React can render its shell while the title and UEditor are still
            # absent. No field has been written, so one fresh navigation is safe.
            signal, fatal = await self._classify_page(page)
            if fatal is not None:
                raise fatal
            if signal != "ok":
                bk.mark_failure_substage("baijia_route_unconfirmed")
                raise PlatformDownError("百家号编辑页路由尚未就绪")
        for attempt in (1,) if shell_without_title else (1, 2):
            if not shell_without_title and not blank:
                break
            _log.warning(
                "百家号编辑器标题尚未就绪，执行有限次重新导航",
                extra={"fields": {"attempt": attempt}},
            )
            try:
                secure_navigate = getattr(page, "desktop_baijia_navigate_editor", None)
                if preflight and callable(secure_navigate):
                    await secure_navigate(self.editor_url)
                else:
                    await page.goto(self.editor_url, wait_until="commit", timeout=20000)
            except Exception as exc:  # noqa: BLE001
                bk.mark_failure_substage("baijia_reload_navigation")
                raise PlatformDownError("百家号编辑器未渲染后重新导航失败") from exc
            with contextlib.suppress(Exception):
                await page.wait_for_load_state("load", timeout=_EDITOR_RELOAD_LOAD_TIMEOUT_MS)
            if not preflight:
                await self._dismiss_tour(page)
            # 重载后重跑强信号早探(这次可能弹出登录/安全验证);旋转验证码照常先试打码。
            _signal, fatal = await self._classify_page(page)
            if fatal is not None:
                if not preflight and _signal == "captcha" and await self._try_solve_captcha(page):
                    pass
                else:
                    raise fatal
            if await self._wait_title_ok(page, _EDITOR_RELOAD_TITLE_TIMEOUT_S):
                _log.info("百家号编辑器重载自救成功", extra={"fields": {"attempt": attempt}})
                return
            blank = await self._editor_blank(page)
        if blank:
            bk.mark_editor_navigation_result("resource_stalled")
            bk.mark_failure_substage("baijia_blank_root")
            raise PlatformDownError(
                "百家号编辑器页面未渲染；重新导航 2 次后仍为空白，原因待核对"
            )
        bk.mark_editor_navigation_result("title_missing")
        bk.mark_failure_substage("baijia_title_missing")
        raise PlatformDownError("百家号编辑器外壳已出现但标题框仍未就绪")

    async def _wait_title_ok(self, page: "Page", timeout: float) -> bool:
        """标题框可见返 True,超时/异常返 False(不抛)。"""
        try:
            await bk.wait_visible(page, "css", _TITLE_SEL, "", timeout)
            return True
        except Exception:  # noqa: BLE001
            return False

    async def _editor_blank(self, page: "Page") -> bool:
        """是否停在「编辑器未渲染」空白态:仍在 /builder/rc/edit 且 React root 无子节点。
        被重定向走(登录/注册/首页)不算空白,交 _classify_page 归因。"""
        r = await bk.eval_script(
            page, None, default=False, _arg=None,
            _func=r"""()=>{const u=(location.href||'').toLowerCase();
                if(!u.includes('/builder/rc/edit'))return false;
                const root=document.getElementById('root');
                return !root || root.childElementCount===0;}""",
        )
        return bool(r)

    # ── 标题 ────────────────────────────────────────────────────────────────
    async def _fill_title(
        self, page: "Page", raw_title: str, *, desktop_execution: bool = False
    ) -> None:
        """纯 JS 清空再插入,校验标题文本 == 期望(没被追加/残留),不达标在 deadline 内重试。"""
        title = self._truncate_online_title(raw_title)
        if self._v2_rules_enabled:
            title_selector = (self._v2_selectors("title") or (_TITLE_SEL,))[0]
        else:
            title_selector = (
                self._online_page_rules["fields"]["title"]["locator"]
                if self._online_rules_enabled else _TITLE_SEL
            )
        try:
            if self._v2_rules_enabled:
                title_selector = await self._v2_first_visible_selector(
                    page, "title", self._v2_timeout("field_s", 30.0), _TITLE_SEL,
                )
            else:
                await bk.wait_visible(page, "css", title_selector, "", 30.0)
        except Exception as exc:  # noqa: BLE001 标题框没出现:复探强信号并分类路由，避免猜测账号状态
            _signal, fatal = await self._classify_page(page, strict=False)
            if fatal is not None:
                fatal.message = f"{fatal.message}(编辑器未加载,页面停在 {_signal})"
                raise fatal from exc
            if _signal in {"noeditor", "public_home"}:
                bk.mark_pre_submit_stage("editor_navigation")
                bk.mark_editor_navigation_result(
                    "public_home" if _signal == "public_home" else "navigation_error"
                )
                bk.mark_failure_substage("baijia_route_unconfirmed")
                raise PlatformDownError("未进入百家号发文编辑器，已在提交前停止") from exc
            bk.mark_editor_navigation_result("title_missing")
            bk.mark_failure_substage("baijia_title_missing")
            raise PlatformDownError("标题框未出现", detail=str(exc)) from exc
        bk.mark_editor_navigation_result("editor_ready")
        if desktop_execution:
            title_box = page.locator(title_selector)
            if await title_box.count() != 1:
                raise PlatformDownError("百家号标题框不唯一")
            await title_box.click(timeout=5000)
            await title_box.press("ControlOrMeta+a")
            await title_box.fill(title, timeout=5000)
            if (await title_box.inner_text()).strip() != title:
                raise PlatformDownError("百家号标题真实输入后回读不符")
            return
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 20.0
        last = ""
        while True:
            try:
                res = await page.evaluate(_TITLE_SET_JS, [title_selector, title])
                if isinstance(res, str):
                    last = res.strip()
            except Exception:  # noqa: BLE001 抢 CDP 瞬时报错只重试
                pass
            if last == title:
                return
            if loop.time() > deadline:
                raise PlatformDownError(
                    "标题清空后仍异常(草稿未清干净/追加?):实得"
                    f"{len(last)}字 期望{len(title)}字 内容={_trunc_for_log(last)!r}"
                )
            await asyncio.sleep(0.5)

    # ── 封面 ────────────────────────────────────────────────────────────────
    async def _upload_cover(
        self, page: "Page", cover_path: str, *, desktop_execution: bool = False
    ) -> None:
        """优先上传指定封面；已有可用封面时允许继续提交。"""
        if desktop_execution:
            before_token = await self._cover_image_token(page)
            try:
                await self._upload_cover_desktop(page, cover_path)
            except PlatformDownError:
                if (before_token and await self._cover_image_token(page) == before_token
                        and await page.locator(_COVER_FILE_SEL).count() == 0):
                    _log.warning("百家号封面", extra={"fields": {"strategy": "baijiahao_cover_existing_retained"}})
                    return
                raise
            if before_token and await self._cover_image_token(page) == before_token:
                _log.warning("百家号封面", extra={"fields": {"strategy": "baijiahao_cover_existing_retained"}})
            return
        file_selector = (
            (self._v2_selectors("cover") or (_COVER_FILE_SEL,))[-1]
            if self._v2_rules_enabled else
            self._online_page_rules["fields"]["cover"]["file_input_locator"]
            if self._online_rules_enabled else _COVER_FILE_SEL
        )
        before_token = await self._cover_image_token(page)
        try:
            await self._open_cover_modal(page)
        except PlatformDownError:
            # 弹层未打开且旧封面仍唯一可见时，页面已满足必填封面条件。
            if (before_token and await self._cover_image_token(page) == before_token
                    and not await bk.has_element(page, "css", file_selector, "", 1.0)):
                _log.warning("百家号封面", extra={"fields": {"strategy": "baijiahao_cover_existing_retained"}})
                return
            raise
        # modal 里的 image 文件输入,直接 SetFiles(CDP setFileInputFiles 对隐藏 input 生效)。
        if not await bk.has_element(
            page, "css", file_selector, "", self._v2_timeout("upload_s", 15.0),
        ):
            raise PlatformDownError("封面 image 文件输入未出现")
        with contextlib.closing(imageutil.UploadImages()) as files:
            upload_path = await files.compress(cover_path)
            await self._dispatch_cover(page, file_selector, upload_path)
            await self._confirm_cover_modal(page, 30.0)
            after_token = await self._cover_image_token(page)
        if not after_token:
            raise PlatformDownError("百家号封面未确认回显")
        if before_token and after_token == before_token:
            _log.warning("百家号封面", extra={"fields": {"strategy": "baijiahao_cover_existing_retained"}})

    async def _dispatch_cover(self, page: "Page", file_selector: str, cover_path: str) -> None:
        try:
            await bk.set_files_on_input(page, file_selector, cover_path)
        except Exception as exc:  # noqa: BLE001
            fields: dict[str, str | int] = {
                "strategy": "baijiahao_cover_setfiles_exception",
                "exception_type": (
                    type(exc).__name__
                    if type(exc).__name__ in _COVER_SETFILES_EXCEPTION_TYPES else "Exception"
                ),
            }
            try:
                count = await asyncio.wait_for(
                    page.locator(file_selector).count(),
                    timeout=_COVER_SETFILES_DIAGNOSTIC_TIMEOUT_S,
                )
                if type(count) is int and 0 <= count <= 100:
                    fields["count"] = count
            except Exception:  # noqa: BLE001 - diagnosis cannot change the failure
                pass
            try:
                _log.warning("cover input file dispatch failed", extra={"fields": fields})
            except Exception:  # noqa: BLE001 - logging cannot change the failure
                pass
            raise UnknownError("封面 SetFiles 失败") from None

    async def _upload_cover_desktop(self, page: "Page", cover_path: str) -> None:
        """Use the visible cover control and Chromium file selection."""
        cover = page.locator("#bjhNewsCover")
        if await cover.count() != 1:
            raise PlatformDownError("百家号封面区域不唯一")
        if await page.locator(_COVER_FILE_SEL).count() == 0:
            choices = (
                cover.get_by_text("选择封面", exact=True),
                cover.get_by_text("上传封面", exact=True),
                cover.get_by_text("更换", exact=True),
            )
            clicked = False
            for choice in choices:
                if await choice.count() == 1 and await choice.is_visible():
                    await choice.click(timeout=5000)
                    clicked = True
                    break
            if not clicked:
                raise PlatformDownError("百家号封面入口未唯一出现")
        file_input = page.locator(_COVER_FILE_SEL)
        if await file_input.count() != 1:
            raise PlatformDownError("百家号封面文件输入不唯一")
        with contextlib.closing(imageutil.UploadImages()) as files:
            upload_path = await files.compress(cover_path)
            await file_input.set_input_files(upload_path)
            confirm = page.get_by_role("button", name=re.compile(r"^(确定|确认)(\s*\(\d+\))?$"))
            if await confirm.count() != 1:
                raise PlatformDownError("百家号封面确认按钮不唯一")
            await confirm.click(timeout=30000)
            await file_input.wait_for(state="detached", timeout=15000)
            if not await self._cover_already_set(page):
                raise PlatformDownError("百家号封面未回显")

    async def _open_cover_modal(self, page: "Page") -> None:
        """在限定时间内尝试打开封面弹层；调用方决定旧封面兜底。"""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 30.0
        while True:
            await self._dismiss_tour(page)  # 清掉迟到冒出的引导/AI 封面遮罩(会吞封面区点击)
            got = await bk.eval_script(
                page, None, default="", _func=_LOCATE_COVER_TILE_JS, _arg=None
            )
            got = got if isinstance(got, str) else ""
            if got not in ("no", ""):
                # 合成 click 开了吗?image 文件输入出现即判定 modal 已开。
                if await bk.has_element(page, "css", _COVER_FILE_SEL, "", 3.0):
                    return
                # 真实 Playwright click(cheetah 上传 tile 常忽略 JS 合成 click,需 isTrusted 事件)。
                try:
                    await page.locator('[data-geo-cover-tile="1"]').first.click(timeout=3000)
                except Exception:  # noqa: BLE001
                    pass
                if await bk.has_element(page, "css", _COVER_FILE_SEL, "", 3.0):
                    return
                # 仍没开:合成完整鼠标事件序列兜底(免疫抢焦点)。
                await bk.eval_script(
                    page, None, default=None, _func=_COVER_SYNTH_CLICK_JS, _arg=None
                )
                if await bk.has_element(page, "css", _COVER_FILE_SEL, "", 3.0):
                    return
            if loop.time() > deadline:
                diag = await self._cover_area_diag(page)
                raise PlatformDownError(
                    "找不到「选择封面」或打不开封面弹窗(封面区未渲染?)" + diag
                )
            await asyncio.sleep(0.8)

    async def _cover_image_token(self, page: "Page") -> str | None:
        """只比较唯一封面图的源标识，不记录或输出源地址。"""
        token = await bk.eval_script(
            page, None, default=None, _arg=None,
            _func=r"""()=>{const roots=document.querySelectorAll('#bjhNewsCover');if(roots.length!==1)return null;const imgs=roots[0].querySelectorAll('img[src*="picproxy"]');return imgs.length===1?imgs[0].getAttribute('src'):null;}""",
        )
        return token if isinstance(token, str) and token else None

    async def _cover_already_set(self, page: "Page") -> bool:
        return bool(await self._cover_image_token(page))

    async def _cover_area_diag(self, page: "Page") -> str:
        out = await bk.eval_script(page, None, default="", _func=_COVER_DIAG_JS, _arg=None)
        return (" 封面区现状=" + out) if out else ""

    async def _confirm_cover_modal(self, page: "Page", timeout: float) -> None:
        """轮询「确定」变可用并合成点击,以封面 modal 关闭(image file input 消失)为权威成功信号。"""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        clicked = False
        while True:
            if loop.time() > deadline:
                raise PlatformDownError("封面「确定」点击未生效/modal 没关(预览没出来/被遮挡?)")
            # 权威成功:封面 modal 已关。仅在点过确定后才认,避免「还没点」时因 input 短暂不在而误判。
            if clicked and not await bk.has_element(page, "css", _COVER_FILE_SEL, "", 1.0):
                await asyncio.sleep(0.5)
                return
            await self._dismiss_tour(page)  # 清迟到引导浮层(白名单不含确定/确认,不误点)
            res = await bk.eval_script(
                page, None, default="none", _func=_COVER_CONFIRM_JS, _arg=None
            )
            if res == "clicked":
                clicked = True
            await asyncio.sleep(0.7)

    async def _observe_model_binding(self, page: "Page", point: str) -> None:
        """Observe a bound model only on the unique current editor route."""
        if not self._online_page_rules or self._online_page_rules["rules_version"] not in {"2026-12-06.7", "2026-12-06.8", "2026-12-06.9", "2026-12-06.10"}:
            return
        try:
            state = await _probe_ueditor_binding_snapshot(page)
        except Exception:  # noqa: BLE001 - no diagnostic may change the flow
            state = "unobserved"
        self._model_lifecycle[point] = state

    async def _observe_model_lifecycle(self, page: "Page", point: str) -> None:
        """Read only whether the editor API is present at a fixed workflow boundary."""
        if not self._online_page_rules or self._online_page_rules["rules_version"] not in {"2026-12-06.7", "2026-12-06.8", "2026-12-06.9", "2026-12-06.10"}:
            return
        try:
            state = await _probe_ueditor_model_window(page)
        except Exception:  # noqa: BLE001 - diagnostic failure must not change publishing
            state = "child_probe_unavailable"
        self._model_lifecycle[point] = state

    # ── 正文 ────────────────────────────────────────────────────────────────
    async def _fill_body(
        self, page: "Page", article: Article, *, desktop_execution: bool = False
    ) -> None:
        """从权威 Markdown 向 UEditor 写入正文。"""
        if desktop_execution:
            await self._fill_body_desktop(page, article)
            return
        if getattr(self, "_legacy_layout_confirmed", False):
            editor = await self._resolve_ueditor_frame(
                page, timeout=15.0, canonical_required=True
            )
        else:
            editor = await self._resolve_ueditor_frame(page, timeout=15.0)
        active = {"editor": editor}

        md = bk.strip_leading_title(article.content or "")
        if not md.strip():
            bk.mark_failure_substage("baijia_body_source_empty")
            raise ContentRejectedError("提交前校验失败(百家号正文为空)")

        # Image upload is a side effect. Complete it once before the selected
        # body write, without attempting another write if that path fails.
        try:
            html = await render_publish_body_html(page, md)
        except Exception:
            bk.mark_failure_substage("baijia_body_render_unconfirmed")
            raise PlatformDownError("百家号正文渲染未完成，已在最终提交前停止") from None
        try:
            html = await self._upload_and_rewrite_images(
                active["editor"], html, article.inline_images or {}
            )
        except Exception:
            bk.mark_failure_substage("baijia_body_image_rewrite_unconfirmed")
            raise
        prepared_html = _apply_inline_style(html)

        def render(source: str) -> str:
            if source != md:
                raise ValueError("百家号正文来源已变化")
            return prepared_html

        async def clear() -> None:
            await _eval_main_world_script(
                page, None, default=False, _func=_UEDITOR_OFFICIAL_CLEAR_JS, _arg=None
            )
            editor = active["editor"]
            if not await editor.root.evaluate(_CLEAR_BODY_JS, editor.selector):
                raise PlatformDownError("百家号正文编辑器无法清空，已在最终提交前中止")

        async def official_write(html: str) -> bool:
            observed = await _probe_ueditor_write_state(page, active["editor"])
            try:
                written = bool(await _eval_main_world_script(
                    page,
                    None,
                    default=False,
                    _func=_UEDITOR_OFFICIAL_WRITE_JS,
                    _arg=html,
                ))
            except Exception as exc:  # noqa: BLE001 - the click may already have changed UEditor
                _log.warning("百家号正文写入回执异常", extra={"fields": {
                    "platform": CODE, "failure_phase": "body_write",
                    "body_write_substage": "ueditor_dispatch_exception",
                    "error_type": type(exc).__name__, **observed,
                }})
                raise
            if not written:
                _log.warning("百家号正文写入未确认", extra={"fields": {
                    "platform": CODE, "failure_phase": "body_write",
                    "body_write_substage": "ueditor_dispatch_unconfirmed", **observed,
                }})
            return written

        # A single iframe may appear before its UEditor model attaches.
        # Wait read-only, then write only through the official model API.
        long_wait = (
            self._v2_rules_enabled
            or self._online_page_rules is not None
            and self._online_page_rules["rules_version"] in {"2026-12-06.3", "2026-12-06.4", "2026-12-06.5", "2026-12-06.6", "2026-12-06.7", "2026-12-06.8", "2026-12-06.9", "2026-12-06.10"}
        )
        observed = await _wait_for_ueditor_write_state(
            page, active["editor"],
            timeout_s=(self._v2_timeout("field_s", 15.0) if self._v2_rules_enabled
                       else 15.0) if long_wait else 2.0,
            require_v2=long_wait,
        )
        if (
            self._online_page_rules is not None
            and (self._v2_rules_enabled or self._online_page_rules["rules_version"] in {"2026-12-06.5", "2026-12-06.6", "2026-12-06.7", "2026-12-06.8", "2026-12-06.9", "2026-12-06.10"})
            and observed["editor_capability"] != "v2_bound_write_ready"
            and observed["frame_count"] == 1
            and observed["editor_body_candidate_count"] == 1
        ):
            # Some editor builds attach the model only after a real focus.
            # This single pre-submit click cannot write or publish content.
            try:
                await active["editor"].root.locator(active["editor"].selector).click(timeout=5000)
            except Exception:  # noqa: BLE001 - the click may have focused before timing out
                pass
            observed = await _wait_for_ueditor_write_state(
                page, active["editor"], timeout_s=5.0, require_v2=True,
            )
        if long_wait and not (
            observed["editor_capability"] == "v2_bound_write_ready"
            and observed["frame_count"] == 1
            and observed["editor_instance_count"] == 1
            and observed["editor_body_candidate_count"] == 1
        ):
            substage = _model_failure_substage(observed)
            if (
                self._v2_rules_enabled
                and self._v2_platform_value("allow_native_paste_fallback", False) is True
                and substage == "baijia_model_ue_missing"
            ):
                shape = await _probe_baijia_editor_shape(page)
                if _native_paste_shape_ready(
                    shape, ignore_unrelated_editables=True,
                ):
                    if shape.get("top_other_editables") != "0":
                        _log.info(
                            "百家号原生粘贴忽略无关可编辑控件",
                            extra={"fields": {"strategy": "v2_native_paste_shape_diagnostic"}},
                        )
                    await self._fill_body_trusted_paste(
                        page, active["editor"], prepared_html,
                    )
                    return
            if (
                self._online_page_rules["rules_version"] in {"2026-12-06.9", "2026-12-06.10"}
                and substage == "baijia_model_ue_missing"
                and _model_lifecycle_failure_substage(self._model_lifecycle)
                    == "baijia_model_v2_absent_all_stages"
            ):
                shape = await _probe_baijia_editor_shape(page)
                if _native_paste_shape_ready(shape):
                    await self._fill_body_trusted_paste(
                        page, active["editor"], prepared_html,
                    )
                    return
            if (
                self._online_page_rules["rules_version"] in {"2026-12-06.6", "2026-12-06.7", "2026-12-06.8", "2026-12-06.9", "2026-12-06.10"}
                and substage == "baijia_model_ue_missing"
            ):
                window_location = await _probe_ueditor_model_window(page)
                substage = {
                    "target_ambiguous": "baijia_model_frame_ambiguous",
                    "parent_v2_late": "baijia_model_parent_v2_late",
                    "child_probe_unavailable": "baijia_model_child_probe_unavailable",
                    "child_v2_only": "baijia_model_child_v2_only",
                    "both_missing": "baijia_model_ue_missing",
                }[window_location]
                if self._online_page_rules["rules_version"] in {"2026-12-06.7", "2026-12-06.8", "2026-12-06.9", "2026-12-06.10"} and window_location == "both_missing":
                    substage = _model_lifecycle_failure_substage(self._model_lifecycle)
            if self._online_page_rules["rules_version"] in {"2026-12-06.8", "2026-12-06.9", "2026-12-06.10"}:
                try:
                    shape = await _probe_baijia_editor_shape(page)
                except Exception:  # noqa: BLE001 diagnostics cannot change failure
                    shape = {key: "unobserved" for key in bk.BAIJIA_EDITOR_SHAPE_FIELDS
                             if key != "page_errors"}
                shape["page_errors"] = (
                    "unobserved" if self._pageerror_count is None else
                    "0" if self._pageerror_count == 0 else
                    "1" if self._pageerror_count == 1 else "2_plus"
                )
                bk.mark_baijia_editor_shape(shape)
            _log.warning("百家号编辑器模型未唯一就绪", extra={"fields": {
                "platform": CODE, "failure_phase": "body_write",
                "body_write_substage": "model_wait_unready",
                **({"failure_substage": substage}
                   if self._online_page_rules["rules_version"] in {"2026-12-06.6", "2026-12-06.7", "2026-12-06.8", "2026-12-06.9", "2026-12-06.10"}
                   else {}),
                **observed,
            }})
            bk.mark_failure_substage(
                substage
                if self._online_page_rules["rules_version"] in {"2026-12-06.5", "2026-12-06.6", "2026-12-06.7", "2026-12-06.8", "2026-12-06.9", "2026-12-06.10"}
                else "baijia_body_model_wait_timeout"
            )
            raise PlatformDownError("百家号编辑器模型未唯一就绪，已在最终提交前停止")
        if (
            observed["frame_count"] == 1
            and observed["editor_body_candidate_count"] == 1
            and observed["editor_capability"] in {"ue_missing", "api_missing"}
        ):
            bk.mark_failure_substage("baijia_body_clipboard_unapproved")
            raise PlatformDownError("百家号编辑器模型未就绪，已在最终提交前停止")

        strategy = bk.BodyWriteStrategy(
            "ueditor_official", render, clear, official_write,
        )
        try:
            result = await bk.execute_body_write_repair(
                authoritative_source=md,
                capability="rich",
                strategies=(strategy,),
            )
        except Exception:
            bk.mark_failure_substage("baijia_body_ueditor_dispatch_unconfirmed")
            raise PlatformDownError("百家号正文写入未确认，已在最终提交前停止") from None
        if not result.dispatched:
            bk.mark_failure_substage("baijia_body_ueditor_dispatch_unconfirmed")
            # A session can expire while the editor is open. Reclassify only
            # strong account/page signals before reporting an editor failure.
            _signal, fatal = await self._classify_page(page, strict=False)
            if fatal is not None:
                raise fatal
            raise PlatformDownError(
                "百家号正文写入未确认，已在最终提交前中止",
                detail=f"stage={result.failure_stage or 'not_attempted'};strategy={result.strategy or 'none'}",
            )
        last_model_html: str | None = None

        async def read_model() -> str | None:
            nonlocal last_model_html
            model_html = await _eval_main_world_script(
                page, None, default=None,
                _func=_READ_UEDITOR_MODEL_HTML_JS, _arg=None,
            )
            if isinstance(model_html, str):
                last_model_html = model_html
                return model_html
            # Visible DOM alone might not be what the platform submits.
            return None

        readback = await bk.wait_full_editor_text(
            read_model, prepared_html,
            timeout_s=min(20.0, max(5.0, len(prepared_html) / 300)),
        )
        if not readback.complete and readback.exact_prefix:
            # A model replacement is deterministic; a second paste or append
            # could duplicate text if the first paste was only delayed.
            repaired = await _eval_main_world_script(
                page, None, default=False,
                _func=_REPLACE_UEDITOR_MODEL_JS, _arg=prepared_html,
            )
            if repaired:
                readback = await bk.wait_full_editor_text(
                    read_model, prepared_html, timeout_s=8.0,
                )
        if not readback.complete:
            bk.mark_failure_substage(
                "baijia_body_model_unavailable" if last_model_html is None
                else "baijia_body_readback"
            )
            raise PlatformDownError("百家号正文未完整进入编辑器，已阻止残缺发文")
        preserved, expected_structure, actual_structure = baijiahao_format.compare_format(
            prepared_html, last_model_html or ""
        )
        if not self._relaxed_body_readback(expected_structure, actual_structure) and (
            not preserved or expected_structure.text_length == 0
            or expected_structure != actual_structure
        ):
            raise _body_format_mismatch(
                "百家号正文格式未完整进入编辑器，已阻止错版发文",
                expected_structure, actual_structure,
                strategy="ueditor_official",
            )
        _record_body_format_readback(
            "ueditor_official", expected_structure, actual_structure,
            preserved=True,
        )
        self._online_expected_body_html = prepared_html
        self._body_write_result = replace(
            result,
            expected_structure=expected_structure,
            actual_structure=actual_structure,
            text_coverage=1.0,
            format_preserved=True,
            reason="editor_text_verified",
        )

    async def _fill_body_trusted_paste(
        self, page: "Page", editor: object, prepared_html: str,
    ) -> None:
        """One native paste; .10 requires same-draft server save and readback."""
        probe = (
            _BaijiaServerSaveProbe(prepared_html, self._expected_submit_title)
            if self._online_page_rules
            and (
                self._v2_rules_enabled
                or self._online_page_rules["rules_version"] == "2026-12-06.10"
            )
            else None
        )
        try:
            await self._fill_body_trusted_paste_work(
                page, editor, prepared_html, probe,
            )
        finally:
            if probe is not None:
                try:
                    bk.mark_baijia_server_probe(probe.fixed_result())
                except Exception:
                    pass

    async def _fill_body_trusted_paste_work(
        self, page: "Page", editor: object, prepared_html: str,
        probe: _BaijiaServerSaveProbe | None,
    ) -> None:
        body = editor.root.locator(editor.selector)
        before = await editor.root.evaluate(_READ_BODY_HTML_JS, editor.selector)
        if not isinstance(before, str) or bk.normalized_html_visible_text(before).strip() or (
            bk.summarize_html_structure(before).image
        ):
            bk.mark_failure_substage("baijia_body_clipboard_unapproved")
            raise PlatformDownError("百家号正文区域非空，已在最终提交前停止")
        if not await editor.root.evaluate(_ARM_NATIVE_BODY_PROOF_JS, editor.selector):
            bk.mark_failure_substage("baijia_body_clipboard_unapproved")
            raise PlatformDownError("百家号正文输入目标未唯一确认")
        if not await page.evaluate(_ARM_NATIVE_SAVE_PROOF_JS):
            bk.mark_failure_substage("baijia_body_save_unconfirmed")
            raise PlatformDownError("百家号保存状态未就绪")
        try:
            await body.click(timeout=5000)
        except Exception:
            bk.mark_failure_substage("baijia_body_clipboard_focus_unconfirmed")
            raise PlatformDownError("百家号正文输入目标聚焦未确认") from None
        try:
            await page.context.grant_permissions(
                ["clipboard-read", "clipboard-write"],
                origin="https://baijiahao.baidu.com",
            )
        except Exception:
            bk.mark_failure_substage("baijia_body_clipboard_permission_unconfirmed")
            raise PlatformDownError("百家号正文剪贴板权限未确认") from None
        try:
            await page.evaluate(
                """async (html) => {
                    const plain = new DOMParser().parseFromString(html, 'text/html').body.textContent || '';
                    await navigator.clipboard.write([new ClipboardItem({
                        'text/html': new Blob([html], {type:'text/html'}),
                        'text/plain': new Blob([plain], {type:'text/plain'}),
                    })]);
                }""",
                prepared_html,
            )
        except Exception:
            try:
                await page.evaluate("async () => { await navigator.clipboard.writeText(''); }")
            except Exception:
                pass
            bk.mark_failure_substage("baijia_body_clipboard_write_unconfirmed")
            raise PlatformDownError("百家号正文剪贴板准备未确认") from None
        press_uncertain = False
        trusted_events = False
        last_html: str | None = None

        async def read_dom() -> str | None:
            nonlocal last_html
            try:
                value = await editor.root.evaluate(_READ_BODY_HTML_JS, editor.selector)
            except Exception:
                return None
            if isinstance(value, str):
                last_html = value
            return value

        try:
            bring_to_front = getattr(page, "bring_to_front", None)
            if callable(bring_to_front):
                with contextlib.suppress(Exception):
                    await bring_to_front()
            try:
                await body.click(timeout=5000)
            except Exception:
                bk.mark_failure_substage("baijia_body_clipboard_focus_unconfirmed")
                raise PlatformDownError("百家号正文输入目标聚焦未确认") from None
            try:
                # A timeout may happen after Chromium delivered the paste. Never
                # send another keypress in this attempt; inspect the result only.
                await body.press("ControlOrMeta+v")
            except Exception:
                press_uncertain = True
            readback = await bk.wait_full_editor_text(
                read_dom, prepared_html,
                timeout_s=min(20.0, max(5.0, len(prepared_html) / 300)),
            )
            try:
                trusted_events = await editor.root.evaluate(
                    _READ_NATIVE_BODY_PROOF_JS, editor.selector,
                ) is True
            except Exception:
                trusted_events = False
        finally:
            try:
                await page.evaluate("async () => { await navigator.clipboard.writeText(''); }")
            except Exception:
                pass
        if not readback.complete:
            bk.mark_failure_substage(
                "baijia_body_clipboard_key_unconfirmed" if press_uncertain else
                "baijia_body_clipboard_event_unconfirmed" if not trusted_events else
                "baijia_body_readback"
            )
            raise PlatformDownError("百家号正文未完整进入编辑器")
        preserved, expected, actual = baijiahao_format.compare_format(
            prepared_html, last_html or "",
        )
        if not self._relaxed_body_readback(expected, actual) and (
            not preserved or expected.text_length == 0 or expected != actual
        ):
            raise _body_format_mismatch(
                "百家号正文结构或图片顺序回读不一致",
                expected, actual, strategy="trusted_html_paste",
            )
        if probe is None and (press_uncertain or not trusted_events):
            # Older rules have no bound POST/GET proof. Keep their original
            # trusted-event requirement, even when the DOM looks complete.
            bk.mark_failure_substage(
                "baijia_body_clipboard_key_unconfirmed" if press_uncertain
                else "baijia_body_clipboard_event_unconfirmed"
            )
            raise PlatformDownError("百家号正文可信输入事件未确认")
        # UI save text is advisory: a stale "已保存" or a missed quick
        # transition cannot prove or disprove persistence. Give autosave a
        # bounded window, then require the same draft to survive one reload.
        for _ in range(20):
            if await bk.eval_script(
                page, None, default=False,
                _func=_READ_NATIVE_SAVE_PROOF_JS, _arg=None,
            ):
                break
            await asyncio.sleep(0.5)
        await bk.eval_script(
            page, None, default=False,
            _func=_STOP_NATIVE_SAVE_PROOF_JS, _arg=None,
        )
        if probe is not None:
            try:
                await probe.save_once(
                    page, self._draft_save_rule(),
                )
            except PlatformDownError:
                bk.mark_failure_substage("baijia_body_server_save_contract_unconfirmed")
                raise
        await self._verify_native_body_after_reload(page, prepared_html, probe)
        if probe is not None and probe.contract != "confirmed":
            bk.mark_failure_substage("baijia_body_server_save_contract_unconfirmed")
            raise PlatformDownError("百家号同一草稿服务端保存未确认")
        self._online_expected_body_html = prepared_html
        self._body_write_result = bk.BodyWriteResult(
            strategy="trusted_html_paste", capability="rich",
            expected_structure=expected, actual_structure=actual,
            text_coverage=1.0, format_preserved=True, dispatched=True,
            draft_reloaded=True, reason="trusted_editor_reload_verified",
        )

    async def _verify_native_body_after_reload(
        self, page: "Page", expected_html: str,
        probe: _BaijiaServerSaveProbe | None = None,
    ) -> None:
        """Require the same account, title, cover and full body after one reload."""
        route = page.url
        if (urlsplit(route).path != "/builder/rc/edit" or
                not self._expected_submit_title):
            bk.mark_failure_substage("baijia_body_save_unconfirmed")
            raise PlatformDownError("百家号草稿路由或标题证据不足")
        title_selector = (
            (self._v2_selectors("title") or (_TITLE_SEL,))[0]
            if self._v2_rules_enabled else
            self._online_page_rules["fields"]["title"]["locator"]
            if self._online_rules_enabled else _TITLE_SEL
        )
        title_box = page.locator(title_selector)
        if (await title_box.count() != 1 or
                (await title_box.inner_text()).strip() != self._expected_submit_title):
            bk.mark_failure_substage("baijia_body_save_unconfirmed")
            raise PlatformDownError("百家号草稿标题未唯一确认")
        cover_token = await self._cover_image_token(page)
        if not cover_token:
            bk.mark_failure_substage("baijia_body_save_unconfirmed")
            raise PlatformDownError("百家号草稿封面未唯一确认")
        try:
            if probe is not None:
                if parse_qs(urlsplit(page.url).query).get("article_id") != [probe.article_id]:
                    raise PlatformDownError("百家号草稿标识不一致")
                async with page.expect_response(
                    lambda r: probe._endpoint(r.url, "/pcui/article/edit")
                    and r.request.method == "GET" and r.status == 200, timeout=30000,
                ) as response_info:
                    await page.reload(wait_until="commit", timeout=30000)
                read_response = await response_info.value
                await probe.verify_reload_response(
                    read_response, probe.article_id, cover_token,
                    self._server_cover_rule(),
                )
            else:
                await page.reload(wait_until="commit", timeout=30000)
            # Do not call the normal editor self-recovery here: it may navigate
            # a second time after content was already written.
            if not await self._wait_title_ok(page, _EDITOR_RELOAD_TITLE_TIMEOUT_S):
                raise PlatformDownError("百家号重载后标题未出现")
            await self._require_legacy_editor_layout(page)
            await self._assert_online_subject(page)
        except PlatformDownError:
            raise
        except Exception:
            bk.mark_failure_substage("baijia_body_save_unconfirmed")
            raise PlatformDownError("百家号草稿重载或账号复核失败") from None
        if (
            _canonical_baijia_resource_url(page.url)
            != _canonical_baijia_resource_url(route)
            if self._v2_rules_enabled else page.url != route
        ):
            bk.mark_failure_substage("baijia_body_save_unconfirmed")
            raise PlatformDownError("百家号草稿重载后路由已变化")
        title_box = page.locator(title_selector)
        if (await title_box.count() != 1 or
                (await title_box.inner_text()).strip() != self._expected_submit_title or
                (
                    _canonical_baijia_resource_url(await self._cover_image_token(page))
                    != _canonical_baijia_resource_url(cover_token)
                    if self._v2_rules_enabled else
                    await self._cover_image_token(page) != cover_token
                )):
            bk.mark_failure_substage("baijia_body_save_unconfirmed")
            raise PlatformDownError("百家号草稿标题或封面未持久化")
        editor = await self._resolve_ueditor_frame(
            page, timeout=5.0, canonical_required=True,
        )
        last_html: str | None = None

        async def read_dom() -> str | None:
            nonlocal last_html
            value = await editor.root.evaluate(_READ_BODY_HTML_JS, editor.selector)
            if isinstance(value, str):
                last_html = value
            return value

        readback = await bk.wait_full_editor_text(
            read_dom, expected_html, timeout_s=20.0,
        )
        if not readback.complete:
            bk.mark_failure_substage("baijia_body_save_unconfirmed")
            raise PlatformDownError("百家号重载后正文未完整恢复")
        preserved, expected, actual = baijiahao_format.compare_format(
            expected_html, last_html or "",
        )
        if not self._relaxed_body_readback(expected, actual) and (
            not preserved or expected.text_length == 0 or expected != actual
        ):
            raise _body_format_mismatch(
                "百家号重载后正文结构或图片顺序不一致",
                expected, actual, strategy="trusted_html_paste",
                draft_reloaded=True,
            )
        model_html = await _eval_main_world_script(
            page, None, default=None,
            _func=_READ_UEDITOR_MODEL_HTML_JS, _arg=None,
        )
        if isinstance(model_html, str):
            model_ok, model_expected, model_structure = baijiahao_format.compare_format(
                expected_html, model_html,
            )
            if not self._relaxed_body_readback(model_expected, model_structure) and (
                not model_ok or model_structure != expected
            ):
                raise _body_format_mismatch(
                    "百家号重载后模型与正文不一致",
                    model_expected, model_structure,
                    strategy="trusted_html_paste", draft_reloaded=True,
                )
        self._online_native_body_route = route
        self._online_native_cover_token = cover_token

    def _assert_bound_native_draft_route(self, page: "Page") -> None:
        """Keep the persisted model-free draft bound through final click."""
        if (not self._online_page_rules
                or (
                    not self._v2_rules_enabled
                    and self._online_page_rules["rules_version"] != "2026-12-06.10"
                )
                or getattr(self._body_write_result, "strategy", "") != "trusted_html_paste"):
            return
        bound = urlsplit(self._online_native_body_route)
        current = urlsplit(page.url)
        bound_query = parse_qs(bound.query, keep_blank_values=True)
        current_query = parse_qs(current.query, keep_blank_values=True)
        bound_ids = bound_query.get("article_id", [])
        if (not self._online_native_body_route
                or (
                    _canonical_baijia_resource_url(page.url)
                    != _canonical_baijia_resource_url(self._online_native_body_route)
                    if self._v2_rules_enabled else
                    page.url != self._online_native_body_route
                )
                or current.scheme != "https"
                or current.hostname != "baijiahao.baidu.com"
                or current.path != "/builder/rc/edit"
                or current_query.get("type") != ["news"]
                or len(bound_ids) != 1
                or not bound_ids[0]
                or current_query.get("article_id") != bound_ids):
            bk.mark_failure_substage("baijia_body_server_save_contract_unconfirmed")
            raise PlatformDownError("百家号最终提交草稿身份已变化")

    async def _recheck_online_body_before_submit(self, page: "Page") -> None:
        """Recheck the complete UEditor body after optional form operations.

        This read never repairs, pastes, or clicks. A changed or unreadable
        model stops before the final-submit checkpoint.
        """
        expected_html = self._online_expected_body_html
        if not expected_html:
            bk.mark_failure_substage("baijia_body_readback")
            raise PlatformDownError("百家号提交前缺少已核验正文")

        if getattr(self._body_write_result, "strategy", "") == "trusted_html_paste":
            if (not self._body_write_result.draft_reloaded or
                    page.url != self._online_native_body_route or
                    not self._online_native_cover_token):
                bk.mark_failure_substage("baijia_body_save_unconfirmed")
                raise PlatformDownError("百家号提交前草稿持久化证据丢失")
            title_selector = (
                (self._v2_selectors("title") or (_TITLE_SEL,))[0]
                if self._v2_rules_enabled else
                self._online_page_rules["fields"]["title"]["locator"]
                if self._online_rules_enabled else _TITLE_SEL
            )
            title_box = page.locator(title_selector)
            if (await title_box.count() != 1 or
                    (await title_box.inner_text()).strip() != self._expected_submit_title or
                    (
                        _canonical_baijia_resource_url(await self._cover_image_token(page))
                        != _canonical_baijia_resource_url(self._online_native_cover_token)
                        if self._v2_rules_enabled else
                        await self._cover_image_token(page) != self._online_native_cover_token
                    )):
                bk.mark_failure_substage("baijia_body_save_unconfirmed")
                raise PlatformDownError("百家号提交前草稿标题或封面已变化")
            editor = await self._resolve_ueditor_frame(
                page, timeout=1.0, canonical_required=True,
            )
            actual_html = await editor.root.evaluate(
                _READ_BODY_HTML_JS, editor.selector,
            )
            if not isinstance(actual_html, str):
                bk.mark_failure_substage("baijia_body_readback")
                raise PlatformDownError("百家号提交前正文不可回读")
            preserved, expected, actual = baijiahao_format.compare_format(
                expected_html, actual_html,
            )
            if not self._relaxed_body_readback(expected, actual) and (
                not preserved or expected.text_length == 0 or expected != actual
            ):
                raise _body_format_mismatch(
                    "百家号提交前正文结构或图片顺序不一致",
                    expected, actual, strategy="trusted_html_paste",
                    draft_reloaded=True,
                )
            model_html = await _eval_main_world_script(
                page, None, default=None,
                _func=_READ_UEDITOR_MODEL_HTML_JS, _arg=None,
            )
            if isinstance(model_html, str):
                model_ok, model_expected, model_structure = baijiahao_format.compare_format(
                    expected_html, model_html,
                )
                if not self._relaxed_body_readback(model_expected, model_structure) and (
                    not model_ok or model_structure != expected
                ):
                    raise _body_format_mismatch(
                        "百家号提交前编辑器模型与正文不一致",
                        model_expected, model_structure,
                        strategy="trusted_html_paste", draft_reloaded=True,
                    )
            return

        last_model_html: str | None = None

        async def read_model() -> str | None:
            nonlocal last_model_html
            model_html = await _eval_main_world_script(
                page, None, default=None,
                _func=_READ_UEDITOR_MODEL_HTML_JS, _arg=None,
            )
            if isinstance(model_html, str):
                last_model_html = model_html
                return model_html
            if getattr(self._body_write_result, "strategy", "") != "clipboard_html":
                return None
            editor = await self._resolve_ueditor_frame(
                page, timeout=1.0, canonical_required=True
            )
            model_html = await editor.root.evaluate(_READ_BODY_HTML_JS, editor.selector)
            if isinstance(model_html, str):
                last_model_html = model_html
            return model_html

        readback = await bk.wait_full_editor_text(
            read_model, expected_html, timeout_s=2.0,
        )
        if not readback.complete:
            bk.mark_failure_substage("baijia_body_readback")
            raise PlatformDownError("百家号提交前正文回读不一致")
        preserved, expected_structure, actual_structure = baijiahao_format.compare_format(
            expected_html, last_model_html or ""
        )
        if not self._relaxed_body_readback(expected_structure, actual_structure) and (
            not preserved or expected_structure.text_length == 0
            or expected_structure != actual_structure
        ):
            raise _body_format_mismatch(
                "百家号提交前正文格式回读不一致",
                expected_structure, actual_structure,
                strategy="ueditor_official",
            )

    async def _fill_body_desktop(self, page: "Page", article: Article) -> None:
        """Real keyboard paste into UEditor; require independent editor-model readback."""
        self._body_write_result = None
        md = bk.strip_leading_title(article.content or "")
        if not md.strip():
            raise ContentRejectedError("百家号正文为空")
        html = _apply_inline_style(await render_publish_body_html(page, md))
        if _HTML_IMG_TAG_RE.search(html):
            raise PlatformDownError("百家号桌面正文含图片，缺少真实浏览器上传路径")
        body = page.frame_locator("iframe#ueditor_0").locator("body.view[contenteditable='true']")
        if await body.count() != 1 or not await body.is_visible():
            raise PlatformDownError("百家号正文编辑器未唯一出现")
        await body.click(timeout=5000)
        await body.press("ControlOrMeta+a")
        await body.press("Backspace")
        await page.context.grant_permissions(
            ["clipboard-write"], origin="https://baijiahao.baidu.com"
        )
        try:
            await page.evaluate(
                "async (html) => { const plain=new DOMParser().parseFromString(html,'text/html').body.textContent||''; await navigator.clipboard.write([new ClipboardItem({'text/html': new Blob([html], {type:'text/html'}), 'text/plain': new Blob([plain], {type:'text/plain'})})]); }",
                html,
            )
            await body.click(timeout=5000)
            await body.press("ControlOrMeta+v")
        finally:
            await page.evaluate("async () => { await navigator.clipboard.writeText(''); }")
        await asyncio.sleep(0.5)
        actual_html = await _eval_main_world_script(
            page, None, default=None,
            _func="() => { const xs=Object.values(window.UE?.instants || {}).filter(e => typeof e.getContent === 'function'); return xs.length===1 ? xs[0].getContent() : null; }",
            _arg=None,
        )
        if not isinstance(actual_html, str):
            raise PlatformDownError("百家号无法读取 UEditor 模型，已在提交前停止")
        expected = bk.summarize_html_structure(html)
        actual = bk.summarize_html_structure(actual_html)
        preserved = bk.format_structure_preserved(expected, actual, "rich")
        self._body_write_result = bk.BodyWriteResult(
            strategy="trusted_html_paste", capability="rich",
            expected_structure=expected, actual_structure=actual,
            format_preserved=preserved, dispatched=True,
            reason="editor_model_verified" if preserved else "editor_model_mismatch",
        )
        if not preserved:
            raise PlatformDownError("百家号真实粘贴后编辑器模型与原文不符")
        self._online_expected_body_html = html

    async def _require_legacy_editor_layout(self, page: "Page", timeout: float = 15.0) -> None:
        """Require one visible, editable canonical UEditor body before writing."""
        body_rules = (
            self._online_page_rules["fields"]["body"]
            if self._online_rules_enabled and not self._v2_rules_enabled else None
        )
        iframe_selector = (
            str(self._v2_platform_value("body_iframe_selector", "iframe#ueditor_0"))
            if self._v2_rules_enabled else
            body_rules["iframe_locator"] if body_rules else "iframe#ueditor_0"
        )
        body_selectors = (
            self._v2_selectors("body") or ("body.view",)
            if self._v2_rules_enabled else
            (body_rules["editor_locator"],) if body_rules else ("body.view",)
        )
        try:
            iframe = await page.wait_for_selector(
                iframe_selector, state="attached", timeout=int(timeout * 1000)
            )
            if iframe is None or await page.locator(iframe_selector).count() != 1:
                raise ValueError("iframe_not_unique")
            frame = await iframe.content_frame()
            if frame is None:
                raise ValueError("frame_unavailable")
            body = None
            for body_selector in body_selectors:
                try:
                    await frame.wait_for_selector(
                        body_selector, state="visible", timeout=int(timeout * 1000)
                    )
                    candidate = frame.locator(body_selector)
                    if await candidate.count() == 1 and await candidate.is_editable():
                        body = candidate
                        break
                except Exception:
                    continue
            if body is None:
                raise ValueError("body_not_unique_or_editable")
        except Exception:  # noqa: BLE001 page details must not enter diagnostics
            bk.mark_failure_substage("baijia_editor_layout_unconfirmed")
            raise PlatformDownError("百家号正文编辑器布局未确认，已在写入前停止") from None
        self._legacy_layout_confirmed = True

    async def _resolve_ueditor_frame(
        self, page: "Page", timeout: float, *, canonical_required: bool = False
    ) -> fk.DetectedEditor:
        """Prefer the canonical UEditor iframe, then use the fail-closed detector."""
        loop = asyncio.get_running_loop()
        deadline = loop.time() + max(0.0, timeout)
        dedicated_frame = None
        body_rules = (
            self._online_page_rules["fields"]["body"]
            if self._online_rules_enabled and not self._v2_rules_enabled else None
        )
        iframe_selector = (
            str(self._v2_platform_value("body_iframe_selector", "iframe#ueditor_0"))
            if self._v2_rules_enabled else
            body_rules["iframe_locator"] if body_rules else "iframe#ueditor_0"
        )
        body_selectors = (
            self._v2_selectors("body") if self._v2_rules_enabled else
            (body_rules["editor_locator"],) if body_rules else _BODY_DEDICATED
        )
        try:
            frame_el = await page.wait_for_selector(
                iframe_selector,
                state="attached",
                timeout=int(min(max(0.0, timeout), 2.0) * 1000),
            )
            dedicated_frame = await frame_el.content_frame() if frame_el else None
        except Exception:  # noqa: BLE001 canonical iframe may have changed
            pass
        if canonical_required and dedicated_frame is None:
            bk.mark_failure_substage("baijia_editor_layout_unconfirmed")
            raise PlatformDownError("百家号正文编辑器布局已变化，已在写入前停止")

        editor = await fk.resolve_body_editor(
            page,
            body_selectors,
            timeout=(
                0.0
                if dedicated_frame is not None
                else max(0.0, deadline - loop.time())
            ),
            marker=_BODY_MARKER,
        )
        if editor is not None and (
            dedicated_frame is None or editor.root is dedicated_frame
        ) and (not canonical_required or editor.priority == "dedicated"):
            return editor
        if canonical_required:
            bk.mark_failure_substage("baijia_editor_layout_unconfirmed")
            raise PlatformDownError("百家号正文编辑器布局已变化，已在写入前停止")
        if dedicated_frame is not None:
            # The canonical iframe existed but did not contain a safe body target;
            # let the generic detector inspect other child frames without trusting
            # title/comment contenteditables.
            editor = await fk.resolve_body_editor(
                page,
                (),
                timeout=max(0.0, deadline - loop.time()),
                marker=_BODY_MARKER,
            )
            if editor is not None:
                return editor
        raise PlatformDownError("百家号正文编辑器未找到或未通过安全校验")

    async def _wait_editor_editable(self, frame: "Frame", timeout: float) -> None:
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while True:
            try:
                ok = await frame.evaluate(_EDITOR_EDITABLE_JS)
            except Exception:  # noqa: BLE001
                ok = False
            if ok:
                return
            if loop.time() > deadline:
                raise PlatformDownError("UEditor 正文区未就绪(contentEditable 未生效)")
            await asyncio.sleep(0.4)

    async def _upload_and_rewrite_images(
        self, editor: fk.DetectedEditor, html: str, inline: dict[str, str]
    ) -> str:
        """每个 <img> 只上传一次并换成 picproxy URL；缺图立即停止。"""

        def local_for(m: "re.Match") -> str:
            sm = _IMG_SRC_RE.search(m.group(0))
            if not sm or not sm.group(1):
                raise PlatformDownError("百家号正文图片缺少有效来源，已阻止不完整发布")
            local = _resolve_inline_local(sm.group(1), inline)
            if not local:
                raise PlatformDownError("百家号正文图片缺少本地文件映射，已阻止不完整发布")
            return local

        # Validate every image before the first upload, so a later missing
        # mapping cannot leave earlier images partially uploaded in the editor.
        for image_tag in _HTML_IMG_TAG_RE.finditer(html):
            local_for(image_tag)

        async def _repl(m: "re.Match") -> str:
            local = local_for(m)
            cdn = await self._upload_inline_image(editor.root, local)
            if not cdn:
                raise UnknownError("百家号正文图片上传结果不明，已阻止不完整发布")
            return '<img src="' + _escape_html(cdn) + '" />'

        return await _async_sub(_HTML_IMG_TAG_RE, _repl, html)

    async def _upload_inline_image(self, frame: "Frame", local_path: str) -> str:
        """合成 paste 喂 UEditor → 轮询读 img[data-from-paste].src 拿 picproxy URL → 删残留 img。"""
        try:
            with open(local_path, "rb") as f:
                data = f.read()
        except OSError as exc:
            _log.debug("读图失败", extra={"fields": {"path": local_path, "err": str(exc)}})
            return ""
        b64 = base64.b64encode(data).decode("ascii")
        mime = _mime_from_ext(local_path)
        name = PurePath(local_path).name

        try:
            await frame.evaluate(_PASTE_IMAGE_JS, [b64, mime, name])
        except Exception as exc:  # noqa: BLE001
            _log.debug("派发 paste 失败", extra={"fields": {"err": str(exc)}})
            return ""

        loop = asyncio.get_event_loop()
        deadline = loop.time() + 25.0
        cdn = ""
        while loop.time() < deadline:
            try:
                s = await frame.evaluate(_READ_PASTED_IMG_JS)
            except Exception:  # noqa: BLE001
                s = ""
            if isinstance(s, str) and s:
                cdn = s
                break
            await asyncio.sleep(0.5)
        if not cdn:
            return ""
        try:
            await frame.evaluate(_DEL_PASTED_IMG_JS)
        except Exception:  # noqa: BLE001
            pass
        return cdn




    # ── 发布 ────────────────────────────────────────────────────────────────
    async def _unique_publish_button(self, page: "Page") -> "Locator":
        """Require the same actionable main button for dry-run and real submit."""
        try:
            rules = self._online_page_rules if self._online_rules_enabled else None
            if self._v2_rules_enabled:
                button = None
                for selector in self._v2_selectors("submit"):
                    candidate = page.locator(selector)
                    if (await candidate.count() == 1 and await candidate.is_visible()
                            and await candidate.is_enabled()):
                        button = candidate
                        break
                if button is None:
                    raise PlatformDownError("百家号发布按钮不唯一或不可用")
            else:
                selector = (
                    rules["submit_boundary"]["locator"] if rules else _PUBLISH_BTN_SEL
                )
                button = page.locator(selector)
            if (await button.count() != 1 or not await button.is_visible()
                    or not await button.is_enabled()):
                raise PlatformDownError("百家号发布按钮不唯一或不可用")
            label = re.sub(
                r"[\s\u200b\u200c\u200d\ufeff]+", "",
                await button.inner_text(),
            )
            expected_labels = (
                self._v2_labels("submit") if self._v2_rules_enabled else
                (rules["submit_boundary"]["label"],) if rules else ("发布",)
            )
            if label not in expected_labels:
                raise PlatformDownError("百家号发布按钮文案未确认")
            return button
        except PlatformDownError:
            raise
        except Exception as exc:  # noqa: BLE001 - unconfirmed control stops before checkpoint
            raise PlatformDownError("百家号发布按钮状态无法确认") from exc

    async def _click_publish_and_extract(
        self, page: "Page", on_step: "OnStep | None" = None,
        *, desktop_execution: bool = False,
    ) -> str:
        """点「发布」→ 处理二次确认 → 检测成功/被拒 → 抓原文链接。"""
        self._submission_receipt = None
        strict_submit = desktop_execution or self._online_rules_enabled
        try:
            if self._v2_rules_enabled:
                await self._v2_first_visible_selector(
                    page, "submit", self._v2_timeout("field_s", 15.0),
                    _PUBLISH_BTN_SEL,
                )
            else:
                await bk.wait_visible(page, "css", _PUBLISH_BTN_SEL, "", 15.0)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("发布按钮未出现", detail=str(exc)) from exc
        await self._dismiss_tour(page, desktop_execution=desktop_execution)
        if on_step is None:
            raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
        # A later render race is unknown after checkpoint and must never
        # trigger a second click.
        button = await self._unique_publish_button(page)
        if not strict_submit:
            marked = await bk.eval_script(
                page, None, default=False, _func=_MARK_EXISTING_SUCCESS_MODAL_JS, _arg=None
            )
            if marked is not True:
                raise PlatformDownError("无法建立百家号本次成功提示基线，已阻止最终发布")
        else:
            await button.click(timeout=5000, trial=True)
        if self._online_rules_enabled:
            await self._assert_online_subject(page)
        publish_watcher = _BaijiaPublishAPIWatcher(
            page,
            publish_api_path_keywords=(
                list(self._v2_platform_value("publish_api_path_keywords", []))
                if self._v2_rules_enabled else None
            ),
        )
        self._publish_api_watcher = publish_watcher
        self._pre_submit_editor_article_id = ""
        submit_request_seen = publish_watcher.submit_request_seen
        try:
            if self._online_rules_enabled:
                if (self._online_page_rules and (
                        self._v2_rules_enabled
                        or self._online_page_rules["rules_version"] == "2026-12-06.10")):
                    # Optional form operations or an autosave can switch
                    # drafts after the earlier body check.
                    await self._recheck_online_body_before_submit(page)
                    self._assert_bound_native_draft_route(page)
                    await self._assert_online_subject(page)
                    await self._unique_publish_button(page)
            publish_watcher.attach(strict=strict_submit)
            if self._online_rules_enabled:
                self._online_submit_checkpoint_started = True
            await on_step("提交百家号最终发布", "final_submit_started")
            if self._online_rules_enabled:
                try:
                    self._assert_bound_native_draft_route(page)
                    button = await self._unique_publish_button(page)
                    await self._assert_online_subject(page)
                except Exception:
                    raise UnknownError(
                        "检查点后百家号发布按钮、账号或草稿已变化，未点击且禁止重试"
                    ) from None
            if strict_submit and submit_request_seen.is_set():
                raise UnknownError("百家号提交检查点期间已有平台写请求，已阻止最终点击")
            self._pre_submit_editor_article_id = self._extract_editor_route_article_id(
                getattr(page, "url", "") or ""
            )
            self._final_submit_source_page = page
            self._final_submit_source_was_editor = (
                _baijia_post_submit_route_class(getattr(page, "url", "") or "")
                == "editor"
            )
            publish_watcher.arm()
            bk.note_final_publish_click(page)
            if strict_submit:
                try:
                    await button.click(timeout=5000)
                except Exception as exc:  # noqa: BLE001 checkpoint makes dispatch ambiguous
                    raise UnknownError("百家号最终发布点击结果无法确认，禁止再次点击") from exc
            else:
                ok = await bk.eval_script(page, None, default=False, _func=_PUBLISH_CLICK_JS, _arg=None)
                if not ok:
                    raise UnknownError("百家号最终发布点击结果无法确认，禁止再次点击")
            bk.note_final_publish_click_completed(page)

            # A same-page write might already be the final submission. Only
            # an unsubmitted attempt can reach a scoped confirmation button.
            await asyncio.sleep(1.5)
            if not submit_request_seen.is_set() and await self._click_publish_confirmation_once(
                page, on_step, timeout=6.0, desktop_execution=strict_submit,
                submit_request_seen=submit_request_seen if strict_submit else None,
            ):
                await on_step("百家号确认阶段结束", "final_submit_continuation_end")

            # 轮询发布结果:成功(URL跳走/成功弹窗/「发布成功」)或被拒(配额/质量/违规)。
            loop = asyncio.get_event_loop()
            result_wait_s = self._v2_timeout("post_submit_observation_s", 45.0)
            deadline = loop.time() + result_wait_s
            while True:
                if loop.time() > deadline:
                    raise UnknownError(
                        "点发布后未检测到成功信号，发布结果未知，禁止自动重试"
                    )
                # 点发布后弹百度安全验证(滑块/转图):先尝试打码过码;过不了(未配打码/识别不出/拖拽失败)
                # 才给确切原因回落人工,不空耗 45s 后报笼统「未检测到成功信号」。
                if await self._captcha_present(page):
                    if not await self._try_solve_captcha(page):
                        raise CaptchaError(
                            "发布时触发百度安全验证(滑块/转图验证码),无人值守无法自动过验证,请人工处理后重试"
                        )
                    deadline = loop.time() + result_wait_s  # 过码后重置轮询窗口
                    continue
                # 被平台拒(配额/内容质量/违规)→ 不重试,把页面原话带回。
                msg = await bk.eval_script(page, None, default="", _func=_REJECTION_JS, _arg=None)
                if msg:
                    raise ContentRejectedError("平台拒绝发布: " + msg)
                evidence = (
                    await bk.eval_script(
                        page, None, default={"ok": False, "href": ""},
                        _func=_NEW_SUCCESS_MODAL_JS, _arg=None,
                    ) if not strict_submit else {"ok": False, "href": ""}
                )
                if isinstance(evidence, dict) and evidence.get("ok") is True:
                    self._submission_receipt = "scoped_success_ui"
                    if (trace := bk.current_pre_submit_trace()) is None or trace.final_receipt_status != "loaded_destination":
                        bk.mark_final_receipt_status("scoped_success_ui")
                    href = str(evidence.get("href") or "")
                    return href if stable_post_id_from_url("baijiahao", href) else ""
                navigation_kind = await self.classify_post_submit_navigation(
                    page, Article(title=self._expected_submit_title)
                )
                if navigation_kind == "article":
                    return getattr(page, "url", "") or ""
                if navigation_kind in {"submitted_list", "success_page"}:
                    return ""
                # 真站成功:出现成功文案,或跳到 builder/rc/clue 成功页/离开编辑器。
                ok2 = bool(
                    await bk.eval_script(page, None, default=False, _func=_SUCCESS_TEXT_JS, _arg=None)
                ) if not strict_submit else False
                if not ok2 and not strict_submit:
                    cur = await bk.eval_script(page, "location.href", default="") or ""
                    if "/builder/rc/clue" in cur or (
                        "baijiahao.baidu.com" in cur and "/edit" not in cur
                    ):
                        ok2 = True
                if ok2:
                    current = await bk.eval_script(page, "location.href", default="") or ""
                    if isinstance(current, str) and re.search(
                        r"baijiahao\.baidu\.com/s\?(?:[^#]*&)?(?:id|nid)=\d{6,}", current
                    ):
                        return current
                    raise UnknownError(
                        "百家号成功提示未携带本次响应或导航绑定的文章 ID，禁止通过内容列表推断成功"
                    )
                await asyncio.sleep(1.0)
        finally:
            await publish_watcher.close()

    @staticmethod
    def _extract_editor_route_article_id(raw_url: str) -> str:
        try:
            parsed = urlsplit(raw_url or "")
        except ValueError:
            return ""
        if (parsed.scheme.lower() != "https"
                or (parsed.hostname or "").lower() != "baijiahao.baidu.com"
                or parsed.path != "/builder/rc/edit"):
            return ""
        ids = parse_qs(parsed.query).get("article_id", [])
        if len(ids) == 1 and re.fullmatch(r"[1-9][0-9]{5,39}", ids[0]):
            return ids[0]
        return ""

    def _bound_post_submit_article_id(self) -> str:
        """Return digits-only bound article_id in memory, or empty string."""
        bound = self._extract_editor_route_article_id(self._online_native_body_route)
        if bound:
            return bound
        if self._pre_submit_editor_article_id:
            return self._pre_submit_editor_article_id
        watcher = self._publish_api_watcher
        if watcher is not None and re.fullmatch(r"[1-9][0-9]{5,39}", watcher.accepted_article_id):
            return watcher.accepted_article_id
        return ""

    async def post_submit_diagnostic(self, page: "Page") -> dict[str, str]:
        """Classify post-submit route, publish API state, link match and status marker."""
        watcher = self._publish_api_watcher
        if watcher is not None:
            await watcher.flush()
        raw_req = watcher.request_state if watcher is not None else "none"
        raw_biz = watcher.business_state if watcher is not None else "none"
        request_state = (
            raw_req if raw_req in bk.BAIJIA_POST_SUBMIT_REQUEST_STATES else "unavailable"
        )
        business_state = (
            raw_biz if raw_biz in bk.BAIJIA_POST_SUBMIT_BUSINESS_STATES else "unavailable"
        )
        try:
            route = _baijia_post_submit_route_class(getattr(page, "url", "") or "")
        except Exception:  # noqa: BLE001
            route = "probe_error"
        if route not in bk.BAIJIA_POST_SUBMIT_ROUTES:
            route = "unavailable"
        if route == "probe_error":
            article_link = "probe_error"
            status_marker = "probe_error"
        elif route in {"editor", "other", "unavailable"}:
            # Never inspect editor DOM text where draft body copy could spoof
            # status markers or links.
            article_link = "absent"
            status_marker = "none"
        else:
            bound_id = self._bound_post_submit_article_id()
            try:
                surface = await asyncio.wait_for(
                    page.evaluate(_BAIJIA_POST_SUBMIT_SURFACE_JS, bound_id),
                    timeout=2.0,
                )
            except Exception:  # noqa: BLE001
                surface = None
            raw_link = surface.get("articleLink") if isinstance(surface, dict) else None
            raw_marker = surface.get("statusMarker") if isinstance(surface, dict) else None
            article_link = (
                raw_link if type(raw_link) is str and raw_link in bk.BAIJIA_POST_SUBMIT_ARTICLE_LINKS
                else "probe_error"
            )
            status_marker = (
                raw_marker if type(raw_marker) is str and raw_marker in bk.BAIJIA_POST_SUBMIT_STATUS_MARKERS
                else "probe_error"
            )
        return {
            "baijiaRoute": route,
            "baijiaRequestState": request_state,
            "baijiaBusinessState": business_state,
            "baijiaArticleLink": article_link,
            "baijiaStatusMarker": status_marker,
        }

    async def _record_post_submit_unknown(self, page: "Page") -> dict[str, str]:
        """Observe post-submit state without navigating or weakening success gates."""
        diagnostic = await self.post_submit_diagnostic(page)
        _sync_baijia_final_trace_status(
            diagnostic["baijiaRequestState"],
            diagnostic["baijiaBusinessState"],
        )
        _log.warning("百家号最终提交结果未确定", extra={"fields": {
            "baijia_post_route": diagnostic["baijiaRoute"],
            "baijia_post_request_state": diagnostic["baijiaRequestState"],
            "baijia_post_business_state": diagnostic["baijiaBusinessState"],
            "baijia_post_article_link": diagnostic["baijiaArticleLink"],
            "baijia_post_status_marker": diagnostic["baijiaStatusMarker"],
        }})
        return diagnostic

    async def _click_publish_confirmation_once(
        self,
        page: "Page",
        on_step: "OnStep",
        *,
        timeout: float,
        desktop_execution: bool = False,
        submit_request_seen: asyncio.Event | None = None,
    ) -> bool:
        """若唯一可见发布确认面板出现，持久化 continuation 后只点击一次。"""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            if desktop_execution:
                if submit_request_seen is None:
                    raise PlatformDownError("缺少百家号最终请求监听，已阻止确认点击")
                if submit_request_seen.is_set():
                    return False
                if self._v2_rules_enabled:
                    matches: list[tuple[str, Any]] = []
                    for selector in self._v2_selectors("confirm"):
                        candidate = page.locator(selector)
                        if (await candidate.count() == 1 and await candidate.is_visible()
                                and await candidate.is_enabled()):
                            matches.append((selector, candidate))
                    if matches:
                        bk.require_publish_confirmation()
                    if len(matches) > 1:
                        raise UnknownError("百家号发布确认按钮不唯一")
                    if len(matches) == 1:
                        confirm_selector, buttons = matches[0]
                        label = re.sub(
                            r"[\s\u200b\u200c\u200d\ufeff]+", "",
                            await buttons.inner_text(),
                        )
                        if label not in self._v2_labels("confirm"):
                            raise UnknownError("百家号发布确认按钮文案未确认")
                        await on_step("确认百家号最终发布", "final_submit_continuation")
                        if submit_request_seen.is_set():
                            return False
                        await self._assert_online_subject_after_checkpoint(page)
                        try:
                            await self._recheck_online_body_before_submit(page)
                            self._assert_bound_native_draft_route(page)
                            buttons = page.locator(confirm_selector)
                            if (await buttons.count() != 1
                                    or not await buttons.is_visible()
                                    or not await buttons.is_enabled()):
                                raise ValueError("confirm_button")
                        except Exception:
                            raise UnknownError(
                                "百家号确认检查点后草稿、面板或按钮已变化，未点击且禁止重试"
                            ) from None
                        try:
                            bk.note_final_publish_click(page)
                            await buttons.click(timeout=6000)
                            bk.note_final_publish_click_completed(page)
                        except Exception as exc:
                            raise UnknownError(
                                "百家号最终确认点击结果无法确认，禁止再次点击"
                            ) from exc
                        return True
                    await asyncio.sleep(0.4)
                    continue
                panels = page.locator(_PUBLISH_CONFIRM_PANEL_SEL)
                visible = [p for p in await panels.all() if await p.is_visible()]
                if visible:
                    bk.require_publish_confirmation()
                if len(visible) > 1:
                    raise UnknownError("百家号发布确认面板不唯一")
                if len(visible) == 1:
                    buttons = visible[0].get_by_role(
                        "button", name=_PUBLISH_CONFIRM_BUTTON_RE
                    )
                    button_count = await buttons.count()
                    if button_count > 1:
                        raise UnknownError("百家号发布确认按钮不唯一")
                    if button_count == 0:
                        await asyncio.sleep(0.4)
                        continue
                    if submit_request_seen.is_set():
                        return False
                    await on_step("确认百家号最终发布", "final_submit_continuation")
                    if submit_request_seen.is_set():
                        return False
                    await self._assert_online_subject_after_checkpoint(page)
                    if (self._online_page_rules and (
                            self._v2_rules_enabled
                            or self._online_page_rules["rules_version"] == "2026-12-06.10")):
                        try:
                            await self._recheck_online_body_before_submit(page)
                            self._assert_bound_native_draft_route(page)
                        except Exception:
                            raise UnknownError(
                                "确认检查点后百家号草稿或正文已变化，未点击且禁止重试"
                            ) from None
                    if submit_request_seen.is_set():
                        return False
                    if (self._online_page_rules and (
                            self._v2_rules_enabled
                            or self._online_page_rules["rules_version"] == "2026-12-06.10")):
                        # The panel can rerender during the continuation
                        # checkpoint. Resolve the button again, then click once.
                        try:
                            panels = page.locator(_PUBLISH_CONFIRM_PANEL_SEL)
                            visible = [p for p in await panels.all() if await p.is_visible()]
                            if len(visible) != 1:
                                raise ValueError("confirm_panel")
                            buttons = visible[0].get_by_role(
                                "button", name=_PUBLISH_CONFIRM_BUTTON_RE
                            )
                            if (await buttons.count() != 1 or
                                    not await buttons.is_visible() or
                                    not await buttons.is_enabled()):
                                raise ValueError("confirm_button")
                            self._assert_bound_native_draft_route(page)
                        except Exception:
                            raise UnknownError(
                                "百家号确认检查点后草稿、面板或按钮已变化，未点击且禁止重试"
                            ) from None
                    try:
                        bk.note_final_publish_click(page)
                        await buttons.click(timeout=6000)
                        bk.note_final_publish_click_completed(page)
                    except Exception as exc:  # noqa: BLE001 checkpointed click is uncertain
                        raise UnknownError("百家号最终确认点击结果无法确认，禁止再次点击") from exc
                    return True
                await asyncio.sleep(0.4)
                continue
            state = await bk.eval_script(
                page, None, default="none", _func=_MARK_PUBLISH_CONFIRM_JS, _arg=None
            )
            if state in {"ambiguous-panel", "ambiguous-button"}:
                bk.require_publish_confirmation()
                raise UnknownError("百家号发布确认面板或按钮不唯一，已停止续点")
            if state == "ready":
                await on_step("确认百家号最终发布", "final_submit_continuation")
                await self._assert_online_subject_after_checkpoint(page)
                try:
                    bk.note_final_publish_click(page)
                    await page.locator('[data-geo-bjh-confirm="1"]').first.click(timeout=6000)
                    bk.note_final_publish_click_completed(page)
                except Exception as exc:  # noqa: BLE001 点击是否送达不可证明
                    raise UnknownError(
                        "百家号最终确认点击结果无法确认，禁止再次点击"
                    ) from exc
                return True
            await asyncio.sleep(0.4)
        return False

    async def _extract_article_url(self, page: "Page") -> str:
        """Deprecated: management/history pages are never submit evidence."""
        del page
        return ""
        """Legacy unreachable implementation kept for patch compatibility."""
        try:
            await page.goto(self.content_url, wait_until="commit", timeout=20000)
        except Exception:  # noqa: BLE001
            return ""
        try:
            await page.wait_for_load_state("load", timeout=20000)
        except Exception:  # noqa: BLE001
            pass
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 20.0
        while loop.time() < deadline:
            rid = await bk.eval_script(page, None, default="", _func=_EXTRACT_ID_JS, _arg=None)
            if rid:
                return _ARTICLE_URL_PREFIX + rid
            await asyncio.sleep(1.0)
        return ""


# ── 纯逻辑辅助(单测覆盖,无浏览器依赖)──────────────────────────────────────

# 标题截断保留的标点(对齐 Go truncateBaijiahaoTitle 的 cutset)。
_TITLE_TRIM_CUTSET = "，。！？、,.;:; "

_HTML_IMG_TAG_RE = re.compile(r"(?i)<img\b[^>]*>")
_IMG_SRC_RE = re.compile(r"""(?i)\bsrc\s*=\s*["']([^"']*)["']""")
_HTML_TAG_RE = re.compile(r"(?s)<[^>]*>")


def _truncate_title(raw: str) -> str:
    """防失控截断到 _TITLE_MAX_RUNES,尽量在标点处断。正常标题不受影响。对齐 Go truncateBaijiahaoTitle。"""
    t = (raw or "").strip()
    if len(t) <= _TITLE_MAX_RUNES:
        return t
    return t[:_TITLE_MAX_RUNES].rstrip(_TITLE_TRIM_CUTSET)


def _trunc_for_log(s: str) -> str:
    """截断错误日志里的长串(防把超长异常标题整段塞进错误信息)。对齐 Go truncForLog。"""
    return s if len(s) <= 60 else s[:60] + "…"


def _visible_rune_len(html: str) -> int:
    """粗估 HTML 去标签、去空白后的可见正文字数,用于校验 insertHTML 真灌进去了。对齐 Go visibleRuneLen。"""
    t = _HTML_TAG_RE.sub("", html)
    return len("".join(t.split()))


def _resolve_inline_local(src: str, inline: dict[str, str]) -> str:
    """把正文 img src 映射到本地文件:先精确匹配 inline key,再按文件名匹配。对齐 Go resolveInlineLocal。"""
    if src in inline:
        return inline[src]
    want = _base_name(src)
    if not want:
        return ""
    for k, lp in inline.items():
        if _base_name(k) == want:
            return lp
    return ""


def _base_name(u: str) -> str:
    for i, ch in enumerate(u):
        if ch in "?#":
            u = u[:i]
            break
    idx = max(u.rfind("/"), u.rfind("\\"))
    if idx >= 0:
        u = u[idx + 1:]
    return u


def _mime_from_ext(path: str) -> str:
    """由文件后缀推断 image MIME(对齐 Go mimeFromExt:png/gif/webp,其余 jpeg)。"""
    return {
        ".png": "image/png",
        ".gif": "image/gif",
        ".webp": "image/webp",
    }.get(PurePath(path).suffix.lower(), "image/jpeg")


def _escape_html(s: str) -> str:
    """极简转义,防正文纯文本里的 < & " 破坏 insertHTML 字符串。对齐 Go escapeHTML。"""
    return (
        s.replace("&", "&amp;")
        .replace("<", "&lt;")
        .replace(">", "&gt;")
        .replace('"', "&quot;")
        .replace("'", "&#39;")
    )


async def _async_sub(pattern: "re.Pattern", repl, text: str) -> str:
    """re.sub 的 async 版:逐个匹配调用 async repl(返回替换串),拼回字符串。

    标准库 re.sub 不支持 async 替换函数(每张图要 await 上传),故手写。
    """
    out: list[str] = []
    last = 0
    for m in pattern.finditer(text):
        out.append(text[last:m.start()])
        out.append(await repl(m))
        last = m.end()
    out.append(text[last:])
    return "".join(out)


# ── markdown → 干净 HTML(纯 Python GFM 子集,对齐 Go browserkit.RenderMarkdownToHTML 产物)──
#
# 不可避免差异:Go 用 goldmark;Python 运行环境无 markdown 库,故自带覆盖文章常见构件的渲染器
# (标题/段落/加粗/斜体/行内代码/链接/图片/有序无序列表/引用/围栏代码块/GFM 表格/分割线)。
# 输出形如 <h2 id="...">..</h2><p>..<strong>..</strong></p><ul><li>..</li></ul><p><img ...></p>,
# 不含任何 markdown 字面。整体 try/except 兜底:解析异常时退化为逐行转义段落,绝不丢正文。

_FENCE_RE = re.compile(r"^(\s*)(`{3,}|~{3,})(.*)$")
_FENCE_CLOSE_RE = re.compile(r"^(`{3,}|~{3,})\s*$")
_HEADING_RE = re.compile(r"^(#{1,6})\s+(.*)$")
_HR_RE = re.compile(r"^\s*([-*_])(\s*\1){2,}\s*$")
_UL_RE = re.compile(r"^(\s*)([-*+])\s+(.*)$")
_OL_RE = re.compile(r"^(\s*)(\d+)[.)]\s+(.*)$")
_TABLE_SEP_RE = re.compile(r"^\s*\|?\s*:?-{1,}:?\s*(\|\s*:?-{1,}:?\s*)*\|?\s*$")

_MD_IMAGE_RE = re.compile(r"!\[([^\]]*)\]\(([^)]+)\)")
_MD_LINK_RE = re.compile(r"\[([^\]]+)\]\(([^)]+)\)")
_INLINE_CODE_SPLIT_RE = re.compile(r"(`[^`]+`)")


def _render_markdown_to_html(md: str) -> str:
    if not md or not md.strip():
        return ""
    text = md.replace("\r\n", "\n").replace("\r", "\n")
    lines = text.split("\n")
    try:
        return _render_blocks(lines, 0, len(lines))
    except Exception as exc:  # noqa: BLE001 渲染异常不丢正文:退化为逐行转义段落
        _log.debug("markdown 渲染异常,退化为段落", extra={"fields": {"err": str(exc)}})
        paras = [
            "<p>" + _escape_html(ln.strip()) + "</p>" for ln in lines if ln.strip()
        ]
        return "".join(paras)


def _indent(line: str) -> int:
    return len(line) - len(line.lstrip(" "))


def _render_blocks(lines: list[str], start: int, end: int) -> str:
    out: list[str] = []
    i = start
    while i < end:
        line = lines[i]
        if line.strip() == "":
            i += 1
            continue
        # 围栏代码块
        fm = _FENCE_RE.match(line)
        if fm:
            fence_char = fm.group(2)[0]
            i += 1
            buf: list[str] = []
            while i < end:
                cl = lines[i].strip()
                if _FENCE_CLOSE_RE.match(cl) and cl[0] == fence_char:
                    i += 1
                    break
                buf.append(lines[i])
                i += 1
            out.append("<pre><code>" + _escape_html("\n".join(buf)) + "</code></pre>")
            continue
        # 标题
        hm = _HEADING_RE.match(line)
        if hm:
            level = len(hm.group(1))
            txt = hm.group(2).strip().rstrip("#").strip()
            out.append(
                f'<h{level} id="{_slug(txt)}">' + _inline(txt) + f"</h{level}>"
            )
            i += 1
            continue
        # 分割线
        if _HR_RE.match(line):
            out.append("<hr>")
            i += 1
            continue
        # 引用
        if line.lstrip().startswith(">"):
            qbuf: list[str] = []
            while i < end and lines[i].lstrip().startswith(">"):
                s = lines[i].lstrip()[1:]
                if s.startswith(" "):
                    s = s[1:]
                qbuf.append(s)
                i += 1
            out.append("<blockquote>" + _render_blocks(qbuf, 0, len(qbuf)) + "</blockquote>")
            continue
        # 列表
        if _UL_RE.match(line) or _OL_RE.match(line):
            html, i = _parse_list(lines, i, end)
            out.append(html)
            continue
        # GFM 表格(当前行含 | 且下一行是对齐分隔行)
        if "|" in line and i + 1 < end and _TABLE_SEP_RE.match(lines[i + 1]):
            html, i = _parse_table(lines, i, end)
            out.append(html)
            continue
        # 段落(聚合到空行或下一个块起始)
        pbuf = [line]
        i += 1
        while i < end:
            ln = lines[i]
            if ln.strip() == "" or _is_block_start(ln):
                break
            pbuf.append(ln)
            i += 1
        out.append("<p>" + _inline(" ".join(x.strip() for x in pbuf)) + "</p>")
    return "".join(out)


def _is_block_start(line: str) -> bool:
    return bool(
        _HEADING_RE.match(line)
        or _HR_RE.match(line)
        or _FENCE_RE.match(line)
        or line.lstrip().startswith(">")
        or _UL_RE.match(line)
        or _OL_RE.match(line)
    )


def _parse_list(lines: list[str], i: int, end: int) -> tuple[str, int]:
    """解析一个列表块(支持按缩进的简单嵌套);返回 (html, next_i)。"""
    first = lines[i]
    ordered = bool(_OL_RE.match(first))
    tag = "ol" if ordered else "ul"
    # 同类标记才属于同一个列表:`-` 后接 `1.` 应是两个独立列表(对齐 goldmark),不能并进一个。
    item_re = _OL_RE if ordered else _UL_RE
    base = _indent(first)
    items: list[tuple[str, list[str]]] = []
    while i < end:
        line = lines[i]
        if line.strip() == "":
            j = i + 1
            while j < end and lines[j].strip() == "":
                j += 1
            if j < end and item_re.match(lines[j]) and _indent(lines[j]) >= base:
                i = j
                continue
            break
        m = item_re.match(line)
        if not (m and _indent(line) == base):
            break
        content = m.group(3)
        i += 1
        sub: list[str] = []
        while i < end:
            l2 = lines[i]
            if l2.strip() == "":
                j = i + 1
                while j < end and lines[j].strip() == "":
                    j += 1
                if j < end and _indent(lines[j]) > base:
                    sub.append("")
                    i += 1
                    continue
                break
            if (_UL_RE.match(l2) or _OL_RE.match(l2)) and _indent(l2) == base:
                break
            if _indent(l2) > base or not _is_block_start(l2):
                sub.append(l2)
                i += 1
                continue
            break
        items.append((content, sub))
    parts = ["<" + tag + ">"]
    for content, sub in items:
        inner = _inline(content.strip())
        if any(s.strip() for s in sub):
            inner += _render_blocks(sub, 0, len(sub))
        parts.append("<li>" + inner + "</li>")
    parts.append("</" + tag + ">")
    return "".join(parts), i


def _split_table_row(line: str) -> list[str]:
    s = line.strip()
    if s.startswith("|"):
        s = s[1:]
    if s.endswith("|"):
        s = s[:-1]
    return [c.strip() for c in s.split("|")]


def _parse_aligns(sep: str) -> list[str]:
    aligns: list[str] = []
    for c in _split_table_row(sep):
        c = c.strip()
        left = c.startswith(":")
        right = c.endswith(":")
        if left and right:
            aligns.append("center")
        elif right:
            aligns.append("right")
        elif left:
            aligns.append("left")
        else:
            aligns.append("")
    return aligns


def _parse_table(lines: list[str], i: int, end: int) -> tuple[str, int]:
    headers = _split_table_row(lines[i])
    aligns = _parse_aligns(lines[i + 1])
    i += 2
    rows: list[list[str]] = []
    while i < end:
        ln = lines[i]
        if ln.strip() == "" or "|" not in ln:
            break
        rows.append(_split_table_row(ln))
        i += 1

    def _cell(tag: str, idx: int, txt: str) -> str:
        a = aligns[idx] if idx < len(aligns) else ""
        st = f' style="text-align:{a}"' if a else ""
        return f"<{tag}{st}>" + _inline(txt) + f"</{tag}>"

    parts = ["<table><thead><tr>"]
    for idx, h in enumerate(headers):
        parts.append(_cell("th", idx, h))
    parts.append("</tr></thead><tbody>")
    for row in rows:
        parts.append("<tr>")
        for idx, c in enumerate(row):
            parts.append(_cell("td", idx, c))
        parts.append("</tr>")
    parts.append("</tbody></table>")
    return "".join(parts), i


def _slug(text: str) -> str:
    s = re.sub(r"<[^>]+>", "", text).strip().lower()
    s = re.sub(r"[*_`]", "", s)
    s = re.sub(r"[^\w一-鿿]+", "-", s).strip("-")
    return s


def _inline(text: str) -> str:
    """行内 markdown → HTML:先切出行内代码(内部不再解析强调),其余转义后套强调/链接/图片。"""
    res: list[str] = []
    for part in _INLINE_CODE_SPLIT_RE.split(text):
        if len(part) >= 2 and part.startswith("`") and part.endswith("`"):
            res.append("<code>" + _escape_html(part[1:-1]) + "</code>")
        else:
            res.append(_inline_emphasis(_escape_html(part)))
    return "".join(res)


def _first_url(raw: str) -> str:
    """取 markdown ()内的 URL:去首尾空白,截到第一个空白前(丢掉 `url "title"` 的 title)。"""
    raw = raw.strip()
    for i, ch in enumerate(raw):
        if ch in " \t":
            return raw[:i].strip()
    return raw


def _inline_emphasis(s: str) -> str:
    """在已转义文本上套图片/链接/加粗/斜体(图片先于链接,加粗先于斜体)。"""
    s = _MD_IMAGE_RE.sub(
        lambda m: f'<img src="{_first_url(m.group(2))}" alt="{m.group(1)}">', s
    )
    s = _MD_LINK_RE.sub(
        lambda m: f'<a href="{_first_url(m.group(2))}">{m.group(1)}</a>', s
    )
    s = re.sub(r"\*\*([^*]+)\*\*", r"<strong>\1</strong>", s)
    s = re.sub(r"__([^_]+)__", r"<strong>\1</strong>", s)
    s = re.sub(r"\*([^*\n]+)\*", r"<em>\1</em>", s)
    s = re.sub(r"(?<!\w)_([^_\n]+)_(?!\w)", r"<em>\1</em>", s)
    return s


# ── 行内样式注入(纯 Python token 遍历,对齐 Go inlinestyle.DefaultProfile 产物)────────
#
# 不可避免差异:Go 用 x/net/html 解析成树后按祖先链遍历;Python 无 html parser,故用正则切 tag +
# 维护块级祖先计数栈(blockquote/list/table/pre)来恢复上下文,对 goldmark 这类结构良好的 HTML
# 等效。规则与 inlinestyle.go DefaultProfile 逐项对齐:已带非空 style 跳过(th/td 纯对齐声明做
# 合并而非跳过);整体 try/except 兜底,解析失败原样返回输入(绝不挡发文主流程)。

_FULL_PAGE_RE = re.compile(r"(?i)<!doctype\s|<html[\s>]")
_TAG_SCAN_RE = re.compile(r"""<(/?)([a-zA-Z][\w-]*)((?:"[^"]*"|'[^']*'|[^>])*?)(/?)>""")
_STYLE_ATTR_RE = re.compile(r"""(?i)(\bstyle\s*=\s*)("|')(.*?)\2""")
_ALIGN_ONLY_RE = re.compile(r"(?i)^\s*text-align:\s*(left|right|center)\s*;?\s*$")

# DefaultProfile 灰阶常量(品牌中性)。
_BODY_FS = 16
_LINE_H = "1.8"
_LETTER = "0.5px"
_PARA_SP = 18
_INDENT = "2em"
_TEXT_C = "#333333"
_HEAD_C = "#1f1f1f"
_QUOTE_C = "#595959"
_BORDER_C = "#e0e3e8"
_QBAR_C = "#d9d9d9"
_QBG_C = "#f7f8fa"
_CODE_BG = "#f6f8fa"
_IMG_SP = 24
_IMG_RADIUS = 6

_S_IMG_PARA = f"margin:{_IMG_SP}px 0;text-indent:0;text-align:center;line-height:1"
_S_BLOCKQUOTE = (
    f"margin:{_PARA_SP + 6}px 0;padding:12px 20px;border-left:4px solid {_QBAR_C};"
    f"background:{_QBG_C};color:{_QUOTE_C};font-size:{_BODY_FS - 1}px"
)
_S_TABLE = f"border-collapse:collapse;margin:{_IMG_SP}px auto;max-width:100%;font-size:{_BODY_FS - 1}px"
_S_PRE = (
    f"background:{_CODE_BG};padding:14px 16px;border-radius:6px;overflow-x:auto;"
    f"line-height:1.6;font-size:{_BODY_FS - 2}px;margin:0 0 {_PARA_SP}px"
)
_S_INLINE_CODE = f"background:{_CODE_BG};padding:2px 6px;border-radius:4px;font-size:{_BODY_FS - 2}px"
_S_HR = f"border:none;border-top:1px solid {_BORDER_C};margin:{_PARA_SP * 2}px 0"


def _style_paragraph(in_table: bool, in_bq: bool, in_list: bool) -> str:
    parts = [f"line-height:{_LINE_H}", f"letter-spacing:{_LETTER}", "word-break:break-word"]
    if in_table:
        parts.append("margin:0")
    elif in_bq or in_list:
        parts.append(f"margin:0 0 {_PARA_SP // 2}px")
    else:
        parts += [
            f"margin:0 0 {_PARA_SP}px",
            f"font-size:{_BODY_FS}px",
            f"color:{_TEXT_C}",
            f"text-indent:{_INDENT}",
            "text-align:justify",
        ]
    return ";".join(parts)


def _style_heading(level: int) -> str:
    deltas = (8, 5, 3, 1)
    d = deltas[min(level, 4) - 1]
    top = max(40 - 4 * level, 24)
    return (
        f"font-size:{_BODY_FS + d}px;font-weight:700;line-height:1.5;"
        f"margin:{top}px 0 {_PARA_SP - 2}px;color:{_HEAD_C};letter-spacing:{_LETTER}"
    )


def _style_list(in_list: bool) -> str:
    m = f"margin:{_PARA_SP // 3}px 0" if in_list else f"margin:0 0 {_PARA_SP}px"
    return m + ";padding-left:2em"


def _style_listitem() -> str:
    return (
        f"line-height:{_LINE_H};letter-spacing:{_LETTER};margin:{_PARA_SP // 3}px 0;"
        f"font-size:{_BODY_FS}px;color:{_TEXT_C};text-align:justify"
    )


def _style_image(image_block: bool) -> str:
    if image_block:
        return f"max-width:100%;height:auto;display:block;margin:0 auto;border-radius:{_IMG_RADIUS}px"
    return "max-width:100%;height:auto;display:inline-block;margin:0;vertical-align:middle"


def _style_cell(header: bool) -> str:
    base = f"border:1px solid {_BORDER_C};padding:8px 14px;line-height:1.7"
    return base + (f";background:{_QBG_C};font-weight:600" if header else "")


def _apply_inline_style(fragment: str) -> str:
    """对齐 Go inlinestyle.Apply:整页文档或解析失败原样返回,否则注入灰阶行内样式。"""
    if not fragment.strip() or _FULL_PAGE_RE.search(fragment):
        return fragment
    try:
        return _decorate_html(fragment)
    except Exception as exc:  # noqa: BLE001 排版美化绝不挡发文主流程
        _log.debug("行内样式注入异常,原样返回", extra={"fields": {"err": str(exc)}})
        return fragment


def _p_image_only(fragment: str, start: int) -> bool:
    """判断从 <p> 开标签后到匹配 </p> 之间是否只有图片(对齐 Go isImageOnly:img/br/a/span 包图+空白)。"""
    idx = fragment.find("</p>", start)
    inner = fragment[start:] if idx < 0 else fragment[start:idx]
    if "<img" not in inner.lower():
        return False
    t = re.sub(r"(?is)<img\b[^>]*>", "", inner)
    t = re.sub(r"(?is)</?(?:br|a|span)\b[^>]*>", "", t)
    t = re.sub(r"(?s)<!--.*?-->", "", t)
    return t.strip() == ""


def _inject_style(attrs: str, style: str, merge_align: bool) -> str:
    """把 style 注入标签的属性串:已有非空 style 跳过(merge_align 时纯对齐声明做合并)。对齐 setStyle/setCellStyle。"""
    m = _STYLE_ATTR_RE.search(attrs)
    if m:
        val = m.group(3)
        if val.strip() == "":
            new_val = style
        elif merge_align and _ALIGN_ONLY_RE.match(val):
            new_val = style + ";" + val.strip().rstrip(";")
        else:
            return attrs  # 尊重既有手工样式
        return attrs[: m.start()] + m.group(1) + m.group(2) + new_val + m.group(2) + attrs[m.end():]
    if not style:
        return attrs
    return attrs + ' style="' + style + '"'


def _decorate_html(fragment: str) -> str:
    bq = lst = tbl = pre = 0
    image_block = False
    out: list[str] = []
    pos = 0
    for m in _TAG_SCAN_RE.finditer(fragment):
        out.append(fragment[pos:m.start()])
        pos = m.end()
        closing = m.group(1) == "/"
        name = m.group(2).lower()
        attrs = m.group(3)
        selfclose = m.group(4) == "/"
        if closing:
            if name == "blockquote":
                bq = max(0, bq - 1)
            elif name in ("ul", "ol", "li"):
                lst = max(0, lst - 1)
            elif name == "table":
                tbl = max(0, tbl - 1)
            elif name == "pre":
                pre = max(0, pre - 1)
            elif name == "p":
                image_block = False
            out.append(m.group(0))
            continue

        style: str | None = None
        merge = False
        p_is_img = False
        if name == "p":
            p_is_img = _p_image_only(fragment, m.end())
            style = _S_IMG_PARA if p_is_img else _style_paragraph(tbl > 0, bq > 0, lst > 0)
        elif name in ("h1", "h2", "h3", "h4", "h5", "h6"):
            style = _style_heading(int(name[1]))
        elif name in ("ul", "ol"):
            style = _style_list(lst > 0)
        elif name == "li":
            style = _style_listitem()
        elif name == "blockquote":
            style = _S_BLOCKQUOTE
        elif name == "img":
            style = _style_image(image_block)
        elif name == "table":
            style = _S_TABLE
        elif name == "th":
            style = _style_cell(True)
            merge = True
        elif name == "td":
            style = _style_cell(False)
            merge = True
        elif name == "pre":
            style = _S_PRE
        elif name == "code":
            if pre == 0:
                style = _S_INLINE_CODE
        elif name == "hr":
            style = _S_HR

        if style is not None:
            new_attrs = _inject_style(attrs, style, merge)
            out.append("<" + name + new_attrs + ("/>" if selfclose else ">"))
        else:
            out.append(m.group(0))

        # 进入子节点前更新块级上下文(self-closing 不开作用域)。
        if not selfclose:
            if name == "blockquote":
                bq += 1
            elif name in ("ul", "ol", "li"):
                lst += 1
            elif name == "table":
                tbl += 1
            elif name == "pre":
                pre += 1
            elif name == "p" and p_is_img:
                image_block = True
    out.append(fragment[pos:])
    return "".join(out)


def _new() -> BaijiahaoPublisher:
    return BaijiahaoPublisher()


# 模块底部自注册(被 registry.autodiscover() import 时触发)。
registry.register(CODE, _new)
