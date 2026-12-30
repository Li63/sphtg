"""发文失败现场调试包(FailureRecorder)。

调试包只保留排障所需的结构计数：DOM 标签/编辑器数量、网络方法/状态、错误类型和稳定任务 ID。
正文、标题、Cookie、Storage、URL 查询参数、请求/响应体、截图和原始控制台文本绝不落盘。

设计要点(命门):
  1. 网络/控制台/JS异常必须在 **page 创建后立刻挂监听**(attach),失败那一刻才采集拿不到
     已经发生过的请求与日志。失败时只读取不含文本/属性值的 DOM 计数。
  2. 采集全程 **绝不抛错、绝不拖死主流程**:每一子步独立 try + asyncio.wait_for 时间盒,任一失败只丢
     该项,整体仍尽量出包;capture 自身也有总预算,失败返回 None,绝不掩盖原始发布错误。
  3. **环形缓冲 + 字节封顶**:console/network 用有界 deque,响应体逐条封顶、总条数封顶,
     避免长会话内存膨胀;落盘前再对每个文件二次封顶。
  4. **不复用 page.on 的副作用**:本监听只读不消费(resp.text() 在 Playwright 内部带缓冲,可与
     publisher 自身的 page.on("response") 监听共存),绝不改请求/不阻断。
  5. 监听派生的取响应体任务用 **自清理任务集**(done 回调 discard),不留任务泄漏(对齐 viewer 修复)。

落盘根 = <storage_dir>/selfmedia_debug/，绝不落到对外只读的 /uploads；取用仍须经过
Go super_admin 鉴权端点。
"""

from __future__ import annotations

import asyncio
import contextlib
import json
import logging
import os
import re
import shutil
import tempfile
import time
from collections import deque
from dataclasses import dataclass, field
from datetime import datetime, timezone
from html.parser import HTMLParser
from typing import TYPE_CHECKING, Any
from urllib.parse import urlsplit

from .config import get_config
from .logging import (
    get_logger,
    is_publish_logger,
    redact_sensitive,
    safe_publish_log_record,
)

if TYPE_CHECKING:
    from playwright.async_api import Page

    from .schemas import Account, Article, PublishOpts

_log = get_logger("debugdump")


def redact_proxy_url(url: str) -> str:
    """代理 URL 脱敏:剥掉 user:pass 凭据,只留 scheme://host:port。

    调试包可被下载,代理账密绝不入包;但出口 host 必须留 —— 卡加载类故障(debug-4629/4630
    的 CDN 资源挂起)要按"当时走的哪个出口"归因(同一代理挂多平台=代理病;不同代理同时挂=
    节点出口病),没有这个字段只能回 geo-server 按时间点反查。空串(直连)原样返回;
    解析不出宁可整体打码,不冒漏凭据的险。"""
    u = (url or "").strip()
    if not u:
        return ""
    try:
        parts = urlsplit(u if "//" in u else "//" + u)
        host = parts.hostname or ""
        if not host:
            return "<redacted>"
        port = f":{parts.port}" if parts.port else ""
        scheme = f"{parts.scheme}://" if parts.scheme else ""
        return f"{scheme}{host}{port}"
    except Exception:  # noqa: BLE001 非法 port 等解析异常
        return "<redacted>"

# ── 进程级日志环形缓冲。只在进程内辅助诊断；自媒体失败包不再写 publisher.log，
# 避免动作参数或第三方响应片段把正文、URL token 等数据带到持久化文件。
# 单例 handler 装一次,各 recorder 按自己起始时间过滤,避免 N 个 handler。
_MAX_LOG_RING = 4000


class _LogRing(logging.Handler):
    def __init__(self) -> None:
        super().__init__(level=logging.DEBUG)
        self.buf: deque[tuple[float, str, str, str]] = deque(maxlen=_MAX_LOG_RING)

    def emit(self, record: logging.LogRecord) -> None:
        try:
            if is_publish_logger(record.name):
                # Keep the in-memory diagnostic ring behind the same strict
                # allowlist as stdout.  Although bundles no longer persist
                # publisher.log, helper callers must not be able to recover a
                # free-form exception or editor value from this buffer.
                safe_record = safe_publish_log_record(record)
                message = json.dumps(safe_record, ensure_ascii=False)
                logger_name = str(safe_record["logger"])
                extra = ""
            else:
                logger_name = record.name
                fields = getattr(record, "fields", None)
                extra = ""
                if isinstance(fields, dict) and fields:
                    with contextlib.suppress(Exception):
                        extra = " " + json.dumps(
                            redact_sensitive(fields), ensure_ascii=False, default=str
                        )
                message = str(redact_sensitive(record.getMessage()))
            self.buf.append((record.created, record.levelname.lower(), logger_name, message + extra))
        except Exception:  # noqa: BLE001 日志缓冲绝不抛错影响主流程
            pass


_log_ring: _LogRing | None = None


def _ensure_log_ring() -> _LogRing:
    global _log_ring
    if _log_ring is None:
        ring = _LogRing()
        root = logging.getLogger()
        root.addHandler(ring)  # 挂 root,捕获所有 publishers.*/pool/viewer 日志
        # 确保 publisher 的 INFO 级动作日志能到达 handler:logger 的 effective level 先于 handler 过滤,
        # root 若 >INFO(如默认 WARNING)会把 INFO 直接丢掉。生产 main.setup_logging('info') 已设 INFO,
        # 此处只在更高时下调作防御性兜底(不动已更低的 DEBUG)。
        if root.level == logging.NOTSET or root.level > logging.INFO:
            root.setLevel(logging.INFO)
        _log_ring = ring
    return _log_ring

# ── 容量护栏(全部可被字段化测试覆盖,默认值为生产推荐)──────────────────────────
_MAX_CONSOLE = 500          # 控制台消息环形缓冲条数
_MAX_PAGEERRORS = 120       # 页面 JS 异常条数
_MAX_NET = 400              # 网络条目环形缓冲条数
_TEXT_CAP = 16 * 1024       # 单条控制台/异常文本封顶(16KB)
_FRAME_LIMIT = 12           # 最多记录多少个子 frame 的纯结构计数
# 主动抓响应体的资源类型:只抓 API 形态(xhr/fetch)与文档(document)——发布接口的响应体是排障金矿;
# 绝不抓 script/stylesheet/image/font/media:JS 大包动辄数 MB、又无排障价值,且发布成功路径上也会被抓
# (每次响应都触发),平白吃内存/CPU。失败请求的 failure 信息对所有资源类型都记(见 _on_requestfailed)。
def _now() -> float:
    return time.time()


def _iso(ts: float) -> str:
    return datetime.fromtimestamp(ts, tz=timezone.utc).isoformat()


def _cap_text(s: str, cap: int = _TEXT_CAP) -> str:
    if s is None:
        return ""
    if len(s) <= cap:
        return s
    return s[:cap] + f"\n…(truncated, total {len(s)} chars)"


_SCRIPT_BODY_RE = re.compile(r"(<script\b[^>]*>).*?(</script\s*>)", re.IGNORECASE | re.DOTALL)
_JWT_RE = re.compile(r"\beyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b")
_BEARER_RE = re.compile(r"(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{12,}")
_SECRET_VALUE_RE = re.compile(
    r'''(?ix)
    (?P<prefix>
        ["']?(?:access[_-]?token|refresh[_-]?token|id[_-]?token|authorization|auth[_-]?token|cookie)["']?
        \s*[:=]\s*["']
    )
    (?P<value>[^"']+)
    (?P<suffix>["'])
    '''
)


_SAFE_DOM_ATTRS = frozenset(
    {
        "id",
        "class",
        "name",
        "type",
        "role",
        "contenteditable",
        "disabled",
        "readonly",
        "aria-disabled",
        "aria-hidden",
        "data-testid",
        "data-e2e",
    }
)


class _SafeDOMParser(HTMLParser):
    """Serialize selector-relevant DOM shape without user text or secrets."""

    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.parts: list[str] = []

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        safe = []
        for key, value in attrs:
            key = key.lower()
            if key not in _SAFE_DOM_ATTRS:
                continue
            rendered = str(value or "")[:256].replace("&", "&amp;").replace('"', "&quot;")
            safe.append(f' {key}="{rendered}"')
        self.parts.append(f"<{tag.lower()}{''.join(safe)}>")

    def handle_startendtag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        self.handle_starttag(tag, attrs)
        if self.parts:
            self.parts[-1] = self.parts[-1][:-1] + "/>"

    def handle_endtag(self, tag: str) -> None:
        self.parts.append(f"</{tag.lower()}>")

    def handle_data(self, data: str) -> None:
        visible_len = len((data or "").strip())
        if visible_len:
            self.parts.append(f'<redacted-text data-len="{visible_len}"></redacted-text>')


def _sanitize_html_snapshot(html: str) -> str:
    """Keep selector-relevant DOM shape while dropping all content and credentials."""
    if not html:
        return ""
    parser = _SafeDOMParser()
    try:
        parser.feed(html)
        parser.close()
    except Exception:  # noqa: BLE001 diagnostic sanitization must fail closed
        return ""
    return "".join(parser.parts)


@dataclass
class _NetEntry:
    """一次网络往返(request→response/requestfailed 跨事件累积)。"""

    seq: int
    started: float
    req_id: int = 0  # id(request),作 _by_req 索引键;deque 溢出时据此从索引精确摘除(防 dict 漏增)
    method: str = ""
    url: str = ""
    resource_type: str = ""
    request_headers: dict = field(default_factory=dict)
    status: int | None = None
    status_text: str = ""
    response_headers: dict = field(default_factory=dict)
    from_cache: bool = False
    failure: str = ""
    finished: float | None = None

    def to_dict(self) -> dict:
        return {
            "seq": self.seq,
            "started": _iso(self.started),
            "method": self.method,
            "url": _safe_debug_url(self.url),
            "resource_type": self.resource_type,
            "status": self.status,
            "status_text": "",
            "request_headers": _safe_headers_dict(self.request_headers),
            "response_headers": _safe_headers_dict(self.response_headers),
            "from_cache": self.from_cache,
            "failure": "request_failed" if self.failure else "",
            "duration_ms": (int((self.finished - self.started) * 1000) if self.finished else None),
        }


def _safe_debug_url(value: str) -> str:
    try:
        parsed = urlsplit(value or "")
        host = (parsed.hostname or "").lower()
        if not parsed.scheme or not host:
            return ""
        port = f":{parsed.port}" if parsed.port else ""
        return f"{parsed.scheme.lower()}://{host}{port}"
    except Exception:  # noqa: BLE001 malformed URLs are discarded, not persisted
        return ""


def _safe_headers_dict(headers: dict) -> dict:
    allowed = {"content-type", "content-length"}
    return {
        str(key).lower(): _cap_text(str(value), 256)
        for key, value in (headers or {}).items()
        if str(key).lower() in allowed
    }


def _diagnostic_phase(detail: str, error_code: str) -> str:
    value = f"{detail} {error_code}".lower()
    if error_code == "format_repair_exhausted":
        return "body_write"
    if error_code in {"cert_unverified", "content_rejected", "unsupported"}:
        return "validation"
    if error_code in {"login_required", "captcha", "account_banned"}:
        return "authentication"
    if error_code == "rate_limit":
        return "rate_limit"
    if re.search(r"登录|实名|cookie|封禁|验证码|captcha", value):
        return "authentication"
    if re.search(r"标题|title", value):
        return "title"
    if re.search(r"正文|编辑器|content|editor", value):
        return "body"
    if re.search(r"封面|图片|cover|image", value):
        return "media"
    if re.search(r"声明|declaration", value):
        return "declaration"
    if re.search(r"发布|提交|submit", value):
        return "pre_submit"
    return "navigation"


def _diagnostic_control_class(detail: str, error_code: str) -> str:
    value = f"{detail} {error_code}".lower()
    for pattern, label in (
        (r"正文|编辑器|editor|prosemirror|tinymce|ckeditor|draft\.js|contenteditable|iframe", "body_editor"),
        (r"标题|title", "title_control"),
        (r"封面|图片|image|upload", "media_control"),
        (r"标签|话题|tag", "tag_control"),
        (r"声明|declare", "declaration_control"),
        (r"提交|发布|submit", "submit_control"),
        (r"登录|cookie|captcha|验证码", "authentication"),
    ):
        if re.search(pattern, value):
            return label
    return "generic_control"


class FailureRecorder:
    """绑定一个 page,失败时产出现场调试包。每个发布任务一个实例(构造轻量)。

    用法:
        rec = FailureRecorder(page, platform_code=..., account=..., article=..., opts=...)
        rec.attach()                      # page 创建后立即挂监听
        try:
            ... publish ...
        except BaseException as exc:
            rel = await rec.capture("platform_down", "标题框未出现", exc)  # page 关闭前
            raise
        finally:
            rec.detach()
    """

    def __init__(
        self,
        page: "Page",
        *,
        platform_code: str,
        account: "Account | None" = None,
        article: "Article | None" = None,
        opts: "PublishOpts | None" = None,
        base_dir: str | None = None,
        captcha_trace: object | None = None,
        proxy_url: str = "",
    ) -> None:
        self._page = page
        self._platform = platform_code or ""
        self._account = account
        self._article = article
        self._opts = opts
        # 入实例即脱敏,原始含凭据 URL 不在 recorder 上留存(防未来新增落盘路径误带出去)。
        self._proxy_display = redact_proxy_url(proxy_url)
        # 保留参数仅为调用方兼容；验证码图片/识别输入输出不得进入持久化调试包。
        del captcha_trace
        self._cfg = get_config()
        self._base_dir = base_dir if base_dir is not None else _resolve_base_dir(self._cfg)

        self._console: deque[dict] = deque(maxlen=_MAX_CONSOLE)
        self._pageerrors: deque[str] = deque(maxlen=_MAX_PAGEERRORS)
        self._net: deque[_NetEntry] = deque(maxlen=_MAX_NET)
        self._by_req: dict[int, _NetEntry] = {}  # id(request) → entry(跨事件关联)
        self._seq = 0
        self._attached = False
        self._last_bundle_rel: str | None = None
        self._start_ts = _now()  # 起始时间:capture 时按此过滤进程级日志环,只取本次发布窗口的日志
        # 强引用监听器,detach 时按对象身份摘除(Playwright remove_listener 要求同一对象)。
        self._on_console_cb = self._on_console
        self._on_pageerror_cb = self._on_pageerror
        self._on_request_cb = self._on_request
        self._on_response_cb = self._on_response
        self._on_requestfailed_cb = self._on_requestfailed

    @property
    def last_bundle_rel(self) -> str | None:
        """最近一次 capture 产出的调试包路径(相对 storage_dir;dev 无 storage_dir 时为绝对路径)。"""
        return self._last_bundle_rel

    # ── 挂载/摘除监听 ────────────────────────────────────────────────────────────
    def attach(self) -> None:
        if self._attached or not self._cfg.debug_capture or self._page is None:
            return
        try:
            _ensure_log_ring()  # 装进程级日志环(只装一次),capture 时按起始时间过滤本次发布日志
            self._start_ts = _now()
            self._page.on("console", self._on_console_cb)
            self._page.on("pageerror", self._on_pageerror_cb)
            self._page.on("request", self._on_request_cb)
            self._page.on("response", self._on_response_cb)
            self._page.on("requestfailed", self._on_requestfailed_cb)
            self._attached = True
        except Exception as exc:  # noqa: BLE001 监听挂载失败不致命(只是没有现场数据)
            _log.debug("debugdump attach failed", extra={"fields": {"error_type": type(exc).__name__}})

    def detach(self) -> None:
        if not self._attached:
            return
        self._attached = False
        for ev, cb in (
            ("console", self._on_console_cb),
            ("pageerror", self._on_pageerror_cb),
            ("request", self._on_request_cb),
            ("response", self._on_response_cb),
            ("requestfailed", self._on_requestfailed_cb),
        ):
            with contextlib.suppress(Exception):
                self._page.remove_listener(ev, cb)

    # ── 事件回调(同步,尽量轻;重活派生任务)──────────────────────────────────────
    def _on_console(self, msg: Any) -> None:
        try:
            loc = msg.location or {}
            self._console.append({
                "ts": _iso(_now()),
                "type": getattr(msg, "type", "") or "",
                "text": "<redacted>",
                "url": _safe_debug_url(loc.get("url", "")) if isinstance(loc, dict) else "",
                "line": loc.get("lineNumber", 0) if isinstance(loc, dict) else 0,
            })
        except Exception:  # noqa: BLE001 单条采集失败不影响后续
            pass

    def _on_pageerror(self, err: Any) -> None:
        try:
            self._pageerrors.append(type(err).__name__)
        except Exception:  # noqa: BLE001
            pass

    def _track_entry(self, req: Any) -> _NetEntry:
        self._seq += 1
        entry = _NetEntry(seq=self._seq, started=_now(), req_id=id(req))
        try:
            entry.method = req.method or ""
            entry.url = req.url or ""
            entry.resource_type = req.resource_type or ""
            entry.request_headers = _safe_headers(req)
        except Exception:  # noqa: BLE001
            pass
        # 入环形缓冲并维护 id→entry 索引;溢出时按 req_id(= 索引键)精确摘除被挤出项(防 dict 漏增)。
        if len(self._net) == self._net.maxlen:
            old = self._net[0]  # 即将被 append 挤出的最旧条目
            self._by_req.pop(old.req_id, None)
        self._net.append(entry)
        self._by_req[entry.req_id] = entry
        return entry

    def _on_request(self, req: Any) -> None:
        try:
            self._track_entry(req)
        except Exception:  # noqa: BLE001
            pass

    def _on_response(self, resp: Any) -> None:
        try:
            req = resp.request
            entry = self._by_req.get(id(req))
            if entry is None:
                entry = self._track_entry(req)
            entry.status = resp.status
            entry.status_text = ""
            entry.response_headers = _safe_headers(resp)
            with contextlib.suppress(Exception):
                entry.from_cache = bool(resp.from_service_worker)
            # Request/response bodies may contain the article, cookies or
            # platform tokens and are therefore never retained.
        except Exception:  # noqa: BLE001
            pass

    def _on_requestfailed(self, req: Any) -> None:
        try:
            entry = self._by_req.get(id(req))
            if entry is None:
                entry = self._track_entry(req)
            entry.failure = "request_failed"
            entry.finished = _now()
        except Exception:  # noqa: BLE001
            pass

    # ── 失败时采集落盘 ────────────────────────────────────────────────────────────
    async def capture(
        self, error_code: str, error_detail: str, exc: BaseException | None = None
    ) -> str | None:
        """采集现场并落盘,返回调试包相对路径(相对 storage_dir);失败/未开启返回 None。

        必须在 page 关闭前调用。全程绝不抛错。
        """
        if not self._cfg.debug_capture:
            return None
        try:
            return await asyncio.wait_for(
                self._capture_inner(error_code, error_detail, exc), timeout=45.0
            )
        except Exception as exc2:  # noqa: BLE001 采集失败绝不掩盖原始发布错误
            _log.warning("debugdump capture failed", extra={"fields": {"error_type": type(exc2).__name__}})
            return None

    async def _capture_inner(
        self, error_code: str, error_detail: str, exc: BaseException | None
    ) -> str | None:
        bundle_dir, rel = _new_bundle_dir(self._base_dir, self._cfg, self._platform, self._account)
        if not bundle_dir:
            return None
        page = self._page

        page_url = await _safe(self._eval_url(page), "")

        files: list[str] = []

        # Never materialize HTML or screenshots: even a sanitizer can miss a
        # newly introduced attribute or embedded article fragment.  The JS
        # collector returns counts only, with no text or attribute values.
        dom_shape = await _safe(self._dom_shape(page), {})
        if dom_shape:
            _write_text(bundle_dir, "dom_shape.json", json.dumps(dom_shape, ensure_ascii=False, indent=2))
            files.append("dom_shape.json")
        frames_meta = await _safe(self._frame_shapes(page), [])

        # Console entries contain only type/location; message text is redacted
        # at collection time.
        if self._console:
            lines = [f"[{c['ts']}] {c['type']}: {c['text']}" + (f"  @{c['url']}:{c['line']}" if c['url'] else "")
                     for c in self._console]
            _write_text(bundle_dir, "console.log", "\n".join(lines))
            files.append("console.log")

        # Network entries contain method, query-free URL, status and a tiny
        # response-header allowlist. Bodies are never retained.
        net = [e.to_dict() for e in self._net]
        _write_text(bundle_dir, "network.json", json.dumps(net, ensure_ascii=False, indent=2))
        files.append("network.json")

        # 7) 页面 JS 异常。
        if self._pageerrors:
            _write_text(bundle_dir, "pageerrors.log", "\n\n".join(self._pageerrors))
            files.append("pageerrors.log")

        # Persist stable error metadata only. Raw details/tracebacks can carry
        # article text, URLs or response bodies.
        error_txt = (
            f"error_code: {error_code}\n"
            f"exc_type: {type(exc).__name__ if exc else ''}\n"
            f"page_url: {_safe_debug_url(page_url)}\n"
        )
        _write_text(bundle_dir, "error.txt", error_txt)
        files.append("error.txt")

        # 9) manifest(总览;给排障者一眼定位)。
        manifest = self._build_manifest(error_code, error_detail, exc, page_url, net, frames_meta, files)
        _write_text(bundle_dir, "manifest.json", json.dumps(manifest, ensure_ascii=False, indent=2))

        self._last_bundle_rel = rel
        _log.warning(
            "发文失败已留存调试包",
            extra={"fields": {
                "platform": self._platform, "code": error_code, "bundle": rel,
                "net": len(net), "console": len(self._console), "pageerrors": len(self._pageerrors),
            }},
        )
        # 轮转(在新包写好后做,绝不删到刚产出的这个)。
        with contextlib.suppress(Exception):
            _prune_bundles(self._base_dir, self._cfg.debug_max_bundles, self._cfg.debug_max_age_days)
        return rel

    def _build_manifest(self, error_code, error_detail, exc, page_url, net, frames_meta, files) -> dict:
        acc = self._account
        art = self._article
        opts = self._opts
        # 网络概要:失败请求 + 非 2xx,给排障者直接看"哪条接口挂了"。
        net_failures = [
            {"seq": e["seq"], "method": e["method"], "url": e["url"],
             "status": e["status"], "failure": e["failure"]}
            for e in net if e.get("failure") or (e.get("status") and e["status"] >= 400)
        ][:40]
        return {
            "schema": "geo-pybrowser/selfmedia-debug-bundle@2",
            "captured_at": _iso(_now()),
            "platform_code": self._platform,
            "error_code": error_code,
            "error_detail": "",
            "failure_phase": _diagnostic_phase(error_detail, error_code),
            "control_class": _diagnostic_control_class(error_detail, error_code),
            "exc_type": type(exc).__name__ if exc else "",
            "driver": getattr(self._cfg, "driver", ""),
            "headless": getattr(self._cfg, "headless", None),
            # 本次发文实际使用的代理出口(已脱敏 host:port,空=直连)——卡加载/CDN 挂起类故障按出口归因的关键。
            "proxy": self._proxy_display,
            "page_url": _safe_debug_url(page_url),
            "account": ({
                "id": getattr(acc, "id", 0),
                "tenant_id": getattr(acc, "tenant_id", 0),
                "platform_code": getattr(acc, "platform_code", ""),
            } if acc else None),
            "article": ({
                "id": getattr(art, "id", 0),
                "inline_image_count": len(getattr(art, "inline_images", {}) or {}),
                "content_len": len(getattr(art, "content", "") or ""),
            } if art else None),
            "opts": ({
                "dry_run": getattr(opts, "dry_run", False),
                "declare_ai_generated": getattr(opts, "declare_ai_generated", False),
                "record_id": getattr(opts, "record_id", 0),
            } if opts else None),
            "counts": {
                "network": len(net),
                "console": len(self._console),
                "pageerrors": len(self._pageerrors),
                "frames": len(frames_meta),
            },
            "network_failures": net_failures,
            "frames": frames_meta,
            "files": files,
        }

    # ── 采集子步(各自带时间盒)──────────────────────────────────────────────────
    async def _eval_url(self, page: "Page") -> str:
        return page.url or ""

    async def _safe_title(self, page: "Page") -> str:
        return await asyncio.wait_for(page.title(), timeout=5.0)

    async def _dom_shape(self, surface: Any) -> dict:
        js = """() => {
          const tags = {};
          for (const el of document.querySelectorAll('*')) {
            const tag = String(el.tagName || '').toLowerCase();
            if (tag) tags[tag] = (tags[tag] || 0) + 1;
          }
          return {
            tags,
            editable_count: document.querySelectorAll('[contenteditable=true],textarea').length,
            iframe_count: document.querySelectorAll('iframe').length,
            input_count: document.querySelectorAll('input').length,
            button_count: document.querySelectorAll('button,[role=button]').length
          };
        }"""
        value = await asyncio.wait_for(surface.evaluate(js), timeout=5.0)
        return value if isinstance(value, dict) else {}

    async def _frame_shapes(self, page: "Page") -> list[dict]:
        out: list[dict] = []
        frames = list(getattr(page, "frames", []) or [])
        idx = 0
        for fr in frames:
            if idx >= _FRAME_LIMIT:
                break
            with contextlib.suppress(Exception):
                if fr is page.main_frame:
                    continue
                furl = _safe_debug_url(fr.url or "")
                shape = await self._dom_shape(fr)
                if not shape:
                    continue
                out.append({"index": idx, "url": furl, "shape": shape})
                idx += 1
        return out


# ── 模块级辅助 ────────────────────────────────────────────────────────────────
def _safe_headers(obj: Any) -> dict:
    """取无凭据的极小头部白名单；失败返回空 dict。"""
    try:
        h = obj.headers
        if isinstance(h, dict):
            return _safe_headers_dict(h)
    except Exception:  # noqa: BLE001
        pass
    return {}


async def _safe(coro, default):
    """await 一个协程,任何异常/超时回落 default(采集子步统一兜底)。"""
    try:
        return await coro
    except Exception as exc:  # noqa: BLE001
        _log.debug("debugdump sub-step failed", extra={"fields": {"error_type": type(exc).__name__}})
        return default


# 写进调试包 publisher.log 的 logger 前缀(发布器/登录/池/旁观/发文端点的"动作轨迹";过滤掉无关噪音)。
_LOG_KEEP_PREFIXES = ("publishers.", "login", "pool", "viewer.", "api.publish", "metric", "browserkit", "imageutil")


def _dump_publisher_log(since_ts: float) -> str:
    """把进程级日志环里 since_ts 之后、且属于排障相关 logger 的记录格式化成文本。

    ⚠ 并发发布(池内多任务)时会含其它任务的日志;按 logger 名 + 时间戳人工区分即可(每条带平台 logger)。"""
    ring = _log_ring
    if ring is None:
        return ""
    out: list[str] = []
    for created, level, name, msg in list(ring.buf):
        if created < since_ts - 1.0:  # 留 1s 余量
            continue
        if not name.startswith(_LOG_KEEP_PREFIXES):
            continue
        out.append(f"[{_iso(created)}] {level:<5} {name}: {msg}")
    return "\n".join(out)


def _resolve_base_dir(cfg) -> str:
    """调试包落盘根:debug_dir 覆盖 > <storage_dir>/selfmedia_debug > 系统临时目录。"""
    if (cfg.debug_dir or "").strip():
        return cfg.debug_dir.strip()
    if (cfg.storage_dir or "").strip():
        return os.path.join(cfg.storage_dir.strip(), "selfmedia_debug")
    return os.path.join(tempfile.gettempdir(), "geo-pybrowser-debug")


def _sanitize(s: str) -> str:
    out = "".join(c if (c.isalnum() or c in "-_") else "_" for c in (s or ""))
    return out[:40] or "x"


def _ensure_private_dir(path: str) -> None:
    """Create a debug directory and enforce owner-only access regardless of umask."""
    os.makedirs(path, mode=0o700, exist_ok=True)
    os.chmod(path, 0o700)


def _open_private(path: str, *, binary: bool):
    """Open a debug artifact with mode 0600, including existing files."""
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    os.fchmod(fd, 0o600)
    if binary:
        return os.fdopen(fd, "wb")
    return os.fdopen(fd, "w", encoding="utf-8")


def _new_bundle_dir(base_dir: str, cfg, platform_code: str, account) -> tuple[str, str]:
    """新建一个调试包目录;返回 (绝对路径, 相对 storage_dir 的路径)。失败返回 ("","")。

    相对路径用于回传 Go(Go 在 Storage.Root 下解析);storage_dir 为空(dev)时相对路径回落绝对路径。
    """
    now = datetime.now(timezone.utc)
    day = now.strftime("%Y-%m-%d")
    stamp = now.strftime("%H%M%S")
    acc_id = _sanitize(str(getattr(account, "id", "0")))
    # 微秒 + pid 防同秒并发同名(单进程多协程也可能同秒撞)。
    uniq = f"{now.microsecond:06d}{os.getpid() % 1000:03d}"
    name = f"{stamp}_{_sanitize(platform_code)}_acc{acc_id}_{uniq}"
    day_dir = os.path.join(base_dir, day)
    abs_dir = os.path.join(day_dir, name)
    try:
        _ensure_private_dir(base_dir)
        _ensure_private_dir(day_dir)
        _ensure_private_dir(abs_dir)
    except OSError as exc:
        _log.warning("debugdump mkdir failed", extra={"fields": {"error_type": type(exc).__name__}})
        return "", ""
    # 相对 storage_dir(Go 据此在 Storage.Root 下定位);无 storage_dir 时回落绝对路径。
    storage = (cfg.storage_dir or "").strip()
    if storage:
        try:
            rel = os.path.relpath(abs_dir, storage).replace("\\", "/")
        except ValueError:
            rel = abs_dir.replace("\\", "/")
    else:
        rel = abs_dir.replace("\\", "/")
    return abs_dir, rel


def _write_bytes(bundle_dir: str, name: str, data: bytes) -> None:
    try:
        _ensure_private_dir(bundle_dir)
        with _open_private(os.path.join(bundle_dir, name), binary=True) as fh:
            fh.write(data)
    except OSError as exc:
        _log.debug("debugdump write bytes failed", extra={"fields": {"error_type": type(exc).__name__}})


def _write_text(bundle_dir: str, name: str, text: str) -> None:
    try:
        _ensure_private_dir(bundle_dir)
        with _open_private(os.path.join(bundle_dir, name), binary=False) as fh:
            fh.write(text or "")
    except OSError as exc:
        _log.debug("debugdump write text failed", extra={"fields": {"error_type": type(exc).__name__}})


def _prune_bundles(base_dir: str, max_bundles: int, max_age_days: int) -> None:
    """轮转:删超龄(> max_age_days)与超量(保留最新 max_bundles 个)调试包。

    调试包目录结构 = <base>/<YYYY-MM-DD>/<bundle>/;按 bundle 目录 mtime 排序。
    """
    if not os.path.isdir(base_dir):
        return
    bundles: list[tuple[float, str]] = []
    for day in os.listdir(base_dir):
        day_dir = os.path.join(base_dir, day)
        if not os.path.isdir(day_dir):
            continue
        for b in os.listdir(day_dir):
            bdir = os.path.join(day_dir, b)
            if not os.path.isdir(bdir):
                continue
            try:
                bundles.append((os.path.getmtime(bdir), bdir))
            except OSError:
                continue
    now = _now()
    age_cutoff = now - max(1, max_age_days) * 86400 if max_age_days > 0 else 0
    # 删超龄。
    survivors: list[tuple[float, str]] = []
    for mtime, bdir in bundles:
        if age_cutoff and mtime < age_cutoff:
            shutil.rmtree(bdir, ignore_errors=True)
        else:
            survivors.append((mtime, bdir))
    # 删超量(留最新 max_bundles)。
    if max_bundles > 0 and len(survivors) > max_bundles:
        survivors.sort(key=lambda x: x[0])  # 旧→新
        for _mtime, bdir in survivors[: len(survivors) - max_bundles]:
            shutil.rmtree(bdir, ignore_errors=True)
    # 清空目录(最后顺手删空的日期目录)。
    for day in os.listdir(base_dir):
        day_dir = os.path.join(base_dir, day)
        if os.path.isdir(day_dir) and not os.listdir(day_dir):
            with contextlib.suppress(OSError):
                os.rmdir(day_dir)
