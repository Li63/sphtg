"""简书(jianshu.com)自媒体浏览器发文 publisher(逐字节移植自 Go
internal/domain/platform/jianshu/publisher.go)。

编辑器形态(2026-06-07 真站实测,与旧 Python 蓝本差异很大):
  - 后台/编辑器:https://www.jianshu.com/writer(SPA;hash 路由,打开会 redirect 到最近草稿)。
  - 标题:`input[type="text"]:not([placeholder]):not([name])`(没 placeholder/没 name,属性
    选择器排除带 placeholder+name 的「新建文集」诱饵框)。
  - 正文:**Kalamu 编辑器**(`div.kalamu-area[contenteditable="true"]`)。
    ⚠️ 真站校准的硬事实(逐一证伪后才定方案):
    · 敲 markdown(InsertText 或真物理键)**不现场转**(留 `##`/`**` 字面);
    · 粘 text/plain markdown **不转**(留字面);
    · 粘 text/html **会净化**:`<h2>`→`<p>`、`<ul><li>`→`<p>`(标题/列表被降级/拍平),
      **只保留 `<b>`(加粗)**;
    · 合成 paste 图片 File **不上传**。
    故本适配器走 Kalamu **唯一可靠**的两条原生路径:
    ① 正文 = 粘「降级 HTML」(`build_jianshu_html`):标题→`<strong>`加粗段、列表→`• `项目
      符号段、`**加粗**`→`<strong>` —— 全是 Kalamu 粘贴保留的标签,**零 markdown 字面**;
    ② 插图 = 点工具栏图片按钮 `a.fa-picture-o` → 它建一个隐藏 `input[type=file]` → 我们直接
      set_input_files(绕系统文件框)→ 简书上传到 `upload-images.jianshu.io` → 轮询 jianshu.io
      CDN 身份序列严格追加判完成；缺映射或上传失败直接中止，绝不降级成无图发布。
  - 发布:`a[data-action="publicize"]` → 弹窗内「直接发布」;简书发布后**编辑器 URL 不跳转**。
    成功 toast 只触发回执核验：优先认成功弹层内唯一 `/p/<slug>`，否则到内容管理按本次标题、
    近期时间和唯一 ID 核验；绝不取侧栏任意旧链接。
  - 实名门槛:账号未绑手机号点发布弹「绑定手机」占位 → AccountBanned。

风控:被踢 /sign_in → LoginRequired;captcha → Captcha(**绝不模拟拖拽**);封禁/风控 →
AccountBanned;操作过频 → RateLimit。冷却/限流/排期不在 publisher(service 编排层职责)。

已知降级(真站 Kalamu 限制):标题以**加粗**呈现(非 H2 标签);列表以 `• ` 项目符号呈现。

注:cookies/UA/指纹已由 api/publish 在 context 级注入,本 publisher **不重复注入** cookie/指纹,直接驱动页面。
"""

from __future__ import annotations

import asyncio
import html as html_lib
import re
from dataclasses import replace
from datetime import datetime, timedelta, timezone
from html.parser import HTMLParser
from typing import TYPE_CHECKING, Any
from urllib.parse import urlsplit

from ..errors import (
    AccountBannedError,
    CaptchaError,
    ContentRejectedError,
    LoginRequiredError,
    PlatformDownError,
    RateLimitError,
    UnknownError,
)
from ..logging import get_logger
from ..schemas import Account, Article, PublishOpts, PublishResult
from . import browserkit as bk
from . import formkit as fk
from . import registry
from .base import OnStep, Publisher, desktop_editor_prepared
from .healthcheck import check_authenticated_shell

if TYPE_CHECKING:
    from playwright.async_api import Page

_log = get_logger("publishers.jianshu")
_NEW_DRAFT_WAIT_TIMEOUT_S = 12.0
_NEW_DRAFT_RELOAD_WAIT_TIMEOUT_S = 8.0
_INITIAL_DRAFT_WAIT_TIMEOUT_S = 12.0
_INITIAL_DRAFT_PROBE_TIMEOUT_S = 2.0
_NEW_NOTE_RESPONSE_TIMEOUT_S = 12.0
_SAVE_PROOF_TIMEOUT_S = 25.0
_SAVED_READBACK_TIMEOUT_S = 30.0
_SAVED_READBACK_MAX_ATTEMPTS = 30
_TRUSTED_PASTE_LOCK = asyncio.Lock()
_INITIAL_DRAFT_DIAGNOSTICS = frozenset({
    "writer_shell_empty", "identity_unstable", "unexpected_route",
    "login_redirect", "captcha", "account_banned", "probe_error",
})
_NEW_NOTE_DIAGNOSTICS = frozenset({
    "initial_identity_unconfirmed", "listener_arm", "click_unconfirmed",
    "receipt_missing", "receipt_nonunique", "receipt_notebook_mismatch",
    "receipt_http_not_accepted", "receipt_invalid", "route_mismatch",
    "editor_not_ready", "editor_not_blank", "editor_unstable", "route_probe_error",
    "editor_reload_failed",
})
_DRAFT_ROUTE_STATES = frozenset({
    "receipt_note", "prior_note", "other_note", "not_note", "unobserved",
})
_DRAFT_EDITOR_SHAPES = frozenset({
    "placeholder_candidate", "title_nonempty", "body_nonempty",
    "media_present", "blank", "not_ready", "unknown",
})
_DRAFT_DOCUMENT_STATES = frozenset({"loading", "interactive", "complete", "unknown"})
_INITIAL_ROUTE_PATTERNS = frozenset({
    "writer_shell_only", "old_note_after_shell", "note_identity_changed",
    "other_route", "unobserved",
})


def _bounded_draft_diagnostic(state: dict[str, Any] | None) -> dict[str, str | int]:
    """Retain only fixed DOM categories and counts; drop route and editor text."""
    state = state or {}
    document = state.get("document_state")
    editor = state.get("editor_shape")
    count = state.get("resource_count")
    return {
        "jianshu_document": document if document in _DRAFT_DOCUMENT_STATES else "unknown",
        "jianshu_editor": editor if editor in _DRAFT_EDITOR_SHAPES else "unknown",
        "jianshu_resource_count": max(0, min(count, 3)) if type(count) is int else 0,
    }


def _log_new_note_failure(
    category: str, *, route_state: str = "unobserved",
    route_changes: int = 0, state: dict[str, Any] | None = None,
    reload_attempted: bool = False,
) -> None:
    """Only a fixed stage label leaves this process; never a route or note ID."""
    label = category if category in _NEW_NOTE_DIAGNOSTICS else "receipt_invalid"
    try:
        marker = getattr(bk, "mark_failure_substage", None)
        if marker is not None:
            if category == "editor_not_blank" and route_state == "receipt_note" and (state or {}).get("editor_shape") == "title_nonempty":
                marker("new_note_nonempty")
            elif category in {"receipt_missing", "receipt_nonunique", "receipt_notebook_mismatch", "receipt_http_not_accepted", "receipt_invalid", "listener_arm"}:
                marker("jianshu_receipt_unbound")
            elif category in {"route_mismatch", "route_probe_error"}:
                marker("jianshu_route_mismatch")
            elif category in {"editor_not_ready", "editor_unstable", "editor_reload_failed"}:
                marker("jianshu_editor_unready")
            elif category == "editor_not_blank":
                marker("jianshu_editor_nonempty")
            elif category == "initial_identity_unconfirmed":
                marker("jianshu_initial_identity")
        fields: dict[str, str | int] = {"strategy": f"jianshu_new_note_{label}"}
        if category in {"editor_not_blank", "editor_not_ready", "editor_unstable", "route_mismatch"}:
            fields.update(_bounded_draft_diagnostic(state))
            fields["jianshu_route"] = (
                route_state if route_state in _DRAFT_ROUTE_STATES else "unobserved"
            )
            fields["jianshu_route_changes"] = max(0, min(route_changes, 3))
            fields["jianshu_reload"] = "attempted" if reload_attempted else "not_attempted"
        _log.warning(
            "new note creation unconfirmed",
            extra={"fields": fields},
        )
    except Exception:  # noqa: BLE001 - diagnostics cannot mask the original failure
        pass


CODE = "jianshu"

# 默认线上 URL(测试可通过实例字段覆盖指向本地假编辑器)。
_DEFAULT_EDITOR_URL = "https://www.jianshu.com/writer"
_DEFAULT_HOME_URL = "https://www.jianshu.com/writer"
# 文章公开链接根:www.jianshu.com/p/<slug>(slug 为字母数字)。
_ARTICLE_URL_BASE = "https://www.jianshu.com"


def _desktop_writer_route_class(url: str) -> str:
    """Bounded navigation evidence; never return a path, query or fragment."""
    try:
        parsed = urlsplit(url or "")
    except ValueError:
        return "other_origin"
    if parsed.scheme != "https" or parsed.hostname != "www.jianshu.com":
        return "other_origin"
    if parsed.path == "/writer" or parsed.path.startswith("/writer/"):
        return "writer"
    if parsed.path in {"/sign_in", "/sign_up"}:
        return "login"
    if parsed.path in {"", "/"}:
        return "public_home"
    return "other_page"

_SUCCESS_SCOPE_JS = r"""(markExisting) => {
    const selector = '[role="alert"],.toast,.message,.notification,' +
        '[class*="Toast"],[class*="toast"],[class*="Message"],' +
        '[class*="message"],[class*="Notification"],[class*="notification"]';
    const visible = el => {
        const r = el.getBoundingClientRect();
        const s = getComputedStyle(el);
        return r.width > 1 && r.height > 1 && s.display !== 'none' &&
            s.visibility !== 'hidden';
    };
    const roots = [...document.querySelectorAll(selector)].filter(visible);
    if (markExisting) {
        roots.forEach(el => el.setAttribute('data-geo-jianshu-old-success', '1'));
        return true;
    }
    const fresh = roots.filter(el => !el.hasAttribute('data-geo-jianshu-old-success') &&
        /发布成功|成功发布/.test(el.innerText || ''));
    const top = fresh.filter(el => !fresh.some(other => other !== el && other.contains(el)));
    return top.length === 1;
}"""

# 标题/正文长度约束(同 Go jianshu)。
_TITLE_MIN_LEN = 5
_TITLE_MAX_LEN = 100
_CONTENT_MIN_LEN = 50

# 账号尚无文集时自动创建的默认文集名(简书文章必须归属一个文集)。
_DEFAULT_NOTEBOOK_NAME = "我的文章"

# 标题框:没 placeholder、没 name 的那个 input(排除「新建文集」诱饵框)。
_TITLE_SELECTOR = 'input[type="text"]:not([placeholder]):not([name])'
# 正文 Kalamu 编辑器。
_EDITOR_SELECTOR = 'div.kalamu-area[contenteditable="true"]'
_EDITOR_SELECTORS = (_EDITOR_SELECTOR,)
_EDITOR_MARKER = "data-geo-jianshu-body"

# ── 风控命中关键词(URL/正文文案),逐字搬 Go ──────────────────────────────────
_CAPTCHA_URL_HINTS = ("captcha", "verify", "safecheck")
_CAPTCHA_TEXT_HINTS = (
    "安全验证", "请完成验证", "请按住滑块", "拖动滑块", "向右滑动",
    "异常登录", "环境异常", "为了您的账号安全",
)
_BAN_TEXT_HINTS = (
    "账号已封禁", "账号被封", "账号已被封禁", "暂停使用", "账号异常",
    "申诉解封", "禁止登录", "账号已被冻结",
)

# ── 纯逻辑正则(对齐 Go)─────────────────────────────────────────────────────
_MD_HEADING_RE = re.compile(r"^(#{1,6})\s+(.*)$")
_MD_LIST_ITEM_RE = re.compile(r"^[-*+]\s+(.*)$")
_MD_ORDERED_LIST_ITEM_RE = re.compile(r"^(\d+)[.)、]\s+(.*)$")
_MD_BOLD_RE = re.compile(r"\*\*([^*]+)\*\*")
_MD_BLOCKQUOTE_RE = re.compile(r"^>\s?(.*)$")
_MD_FENCE_RE = re.compile(r"^```[^`]*$")
_DEGRADED_LIST_BLOCK_RE = re.compile(
    r"<(?:p|div)\b[^>]*>\s*(?:<(?:span|strong|b)\b[^>]*>\s*)*"
    r"(?:[•●▪]\s+|\d+[.)、]\s+)",
    flags=re.I,
)
# 整行只有一张 markdown 图片 ![alt](url)(允许前后空白)。
_IMAGE_LINE_RE = re.compile(r"^\s*!\[[^\]]*\]\(([^)\s]+)\)\s*$")
_IMAGE_TOKEN_RE = re.compile(
    r"!\[[^\]]*\]\(([^)\s]+)\)|<img\b[^>]*\bsrc=[\"']([^\"']+)[\"'][^>]*>",
    flags=re.I,
)
# 抓 /p/<slug>(简书 slug 为字母数字)。
_SLUG_RE = re.compile(r"/p/([A-Za-z0-9]+)")
_DRAFT_NOTE_PATH_RE = re.compile(r"(?:^|[/#])notes/([^/?#&]+)")
_DRAFT_NOTE_QUERY_RE = re.compile(r"(?:[?&#])(?:note_id|noteId|note)=([^&#]+)")
_DRAFT_NOTEBOOK_PATH_RE = re.compile(r"(?:^|[/#])notebooks/([^/?#&]+)")
# strip 用:markdown 图与 html <img>(对齐 Go browserkit stripMarkdownImages)。
_MD_IMAGE_RE = re.compile(r"!\[[^\]]*\]\(([^)]+)\)")
_HTML_IMG_RE = re.compile(r"""<img[^>]+src=["']([^"']+)["'][^>]*>""")


def _now_iso() -> str:
    return datetime.now(timezone.utc).isoformat()


def _draft_note_id(route: str) -> str:
    """仅识别路由中明确的 note ID；普通 /writer 和文集 ID 均不算稿件身份。"""
    match = _DRAFT_NOTE_PATH_RE.search(route) or _DRAFT_NOTE_QUERY_RE.search(route)
    return match.group(1) if match else ""


class DraftSaveValidationError(PlatformDownError):
    """A fixed, non-sensitive reason for a failed same-note save check."""

    def __init__(self, reason: str, message: str) -> None:
        super().__init__(message)
        self.draft_save_reason = reason


class _VisibleText(HTMLParser):
    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.parts: list[str] = []

    def handle_data(self, data: str) -> None:
        self.parts.append(data)


def _saved_body_text(value: str) -> str:
    """Compare content semantics, not platform-specific HTML whitespace."""
    parser = _VisibleText()
    parser.feed(value)
    return re.sub(r"[\s\u200b-\u200d\ufeff]+", "", "".join(parser.parts))


def _saved_image_count(value: str) -> int:
    return len(_IMAGE_TOKEN_RE.findall(value or ""))


class _DraftSaveCapture:
    """Observe only the platform's own save of the exact newly created note."""

    def __init__(self, page: "Page", note_id: str) -> None:
        self.page = page
        self.note_id = note_id
        route = urlsplit(str(page.url or ""))
        self.origin = (route.scheme, route.netloc)
        self.responses: list[Any] = []

    def _matches(self, request: Any) -> bool:
        try:
            route = urlsplit(request.url)
            return (
                request.method.upper() == "PUT"
                and (route.scheme, route.netloc) == self.origin
                and route.path == f"/author/notes/{self.note_id}"
                and not route.query
            )
        except Exception:  # noqa: BLE001
            return False

    def _on_response(self, response: Any) -> None:
        if self._matches(response.request):
            self.responses.append(response)

    def arm(self) -> None:
        if self.origin[0] != "https" or self.origin[1] != "www.jianshu.com" or not re.fullmatch(r"[0-9]+", self.note_id):
            raise PlatformDownError("简书草稿身份无法确认，已阻止写入")
        self.page.on("response", self._on_response)

    def close(self) -> None:
        try:
            self.page.remove_listener("response", self._on_response)
        except Exception:  # noqa: BLE001
            pass

    async def matching_receipt(self, expected_text: str, expected_images: int) -> bool:
        for response in tuple(self.responses):
            request = response.request
            try:
                payload = request.post_data_json
                if not isinstance(payload, dict) or not isinstance(payload.get("content"), str):
                    continue
                if _saved_body_text(payload["content"]) != expected_text:
                    continue
                if _saved_image_count(payload["content"]) != expected_images:
                    continue
                if not 200 <= response.status < 300:
                    continue
                result = await response.json()
                if (
                    isinstance(result, dict)
                    and str(result.get("id")) == self.note_id
                    and result.get("content_size_status") == "fine"
                    and result.get("success") is not False
                    and not result.get("error")
                ):
                    return True
            except Exception:  # noqa: BLE001 - never expose request data
                continue
        return False


class _NewNoteCapture:
    """临时绑定一次新建点击的同源 POST；请求/响应对象不进入诊断或日志。"""

    def __init__(self, page: "Page") -> None:
        self.page = page
        route = urlsplit(page.url)
        self.origin = (route.scheme, route.netloc)
        self.requests: list[Any] = []
        self.responses: list[Any] = []

    def _matches(self, request: Any) -> bool:
        try:
            url = urlsplit(request.url)
            return (
                request.method.upper() == "POST"
                and (url.scheme, url.netloc) == self.origin
                and url.path == "/author/notes"
                and not url.query
            )
        except Exception:  # noqa: BLE001
            return False

    def _on_request(self, request: Any) -> None:
        if self._matches(request):
            self.requests.append(request)

    def _on_response(self, response: Any) -> None:
        if self._matches(response.request):
            self.responses.append(response)

    def arm(self) -> None:
        if not all(self.origin):
            _log_new_note_failure("listener_arm")
            raise PlatformDownError("简书新稿请求来源不明确，已阻止写入旧稿")
        try:
            self.page.on("request", self._on_request)
            self.page.on("response", self._on_response)
        except Exception:  # noqa: BLE001
            # 即使第二个 on 在注册后抛错，也尽力移除两个监听器。
            self.close()
            _log_new_note_failure("listener_arm")
            raise PlatformDownError("简书新稿回执监听未就绪，已阻止写入旧稿") from None

    def close(self) -> None:
        for event, callback in (
            ("request", self._on_request),
            ("response", self._on_response),
        ):
            try:
                self.page.remove_listener(event, callback)
            except Exception:  # noqa: BLE001
                # 清理失败不得遮蔽点击/回执校验的原始错误。
                pass

    def assert_unique(self) -> None:
        if (
            len(self.requests) != 1 or len(self.responses) != 1
            or self.responses[0].request is not self.requests[0]
        ):
            _log_new_note_failure(
                "receipt_missing" if not self.requests or not self.responses
                else "receipt_nonunique"
            )
            raise PlatformDownError("简书新稿创建回执缺失或不唯一，已阻止写入旧稿")

    async def wait_receipt(self, notebook_id: str) -> str:
        deadline = asyncio.get_running_loop().time() + _NEW_NOTE_RESPONSE_TIMEOUT_S
        while asyncio.get_running_loop().time() < deadline:
            if len(self.requests) > 1 or len(self.responses) > 1:
                _log_new_note_failure("receipt_nonunique")
                raise PlatformDownError("简书新稿创建请求不唯一，已阻止写入旧稿")
            if self.requests and self.responses:
                break
            await asyncio.sleep(0.2)
        self.assert_unique()
        request = self.requests[0]
        try:
            body = request.post_data_json
        except Exception:  # noqa: BLE001
            body = None
        if not isinstance(body, dict) or str(body.get("notebook_id")) != notebook_id:
            _log_new_note_failure("receipt_notebook_mismatch")
            raise PlatformDownError("简书新稿创建文集不匹配，已阻止写入旧稿")
        response = self.responses[0]
        if not 200 <= response.status < 300:
            _log_new_note_failure("receipt_http_not_accepted")
            raise PlatformDownError("简书新稿创建未获业务成功回执，已阻止写入旧稿")
        try:
            data = await response.json()
        except Exception:  # noqa: BLE001
            data = None
        if (
            not isinstance(data, dict)
            or type(data.get("id")) is not int or data["id"] <= 0
            or data.get("success") is False
            or data.get("error") or data.get("errors")
            or ("code" in data and data["code"] != 0)
        ):
            _log_new_note_failure("receipt_invalid")
            raise PlatformDownError("简书新稿创建回执无有效 ID 或声明失败，已阻止写入旧稿")
        return str(data["id"])


class JianshuPublisher(Publisher):
    """简书适配器。"""

    code = CODE

    def __init__(self) -> None:
        # 默认线上;测试覆盖成本地假编辑器服务地址。
        self.editor_url = _DEFAULT_EDITOR_URL
        self.home_url = _DEFAULT_HOME_URL
        self._body_write_result: bk.BodyWriteResult | None = None
        self._desktop_new_note_prepared = False
        self._draft_save_capture: _DraftSaveCapture | None = None
        self._draft_save_note_id = ""
        self._draft_save_notebook_id = ""
        self._draft_save_proved = False

    async def desktop_prepare_editor(
        self, page: "Page", account: Account, article: Article
    ) -> None:
        """Classify writer navigation and verify one blank note before baseline.

        A stale session commonly sends /writer to /sign_in. A new account can
        instead reach a writer shell without title/body controls; the generic
        baseline can only be established after a new note is verified.
        """
        _ = account, article
        try:
            await page.goto(self.editor_url, wait_until="commit", timeout=30000)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("打开简书创作中心失败", detail=str(exc)) from exc
        try:
            await page.wait_for_load_state("load", timeout=25000)
        except Exception:  # noqa: BLE001 writer structure is checked by baseline
            pass
        route_class = _desktop_writer_route_class(str(page.url or ""))
        _log.info(
            "jianshu desktop writer navigation",
            extra={"fields": {"strategy": f"jianshu_desktop_route_{route_class}"}},
        )
        if route_class == "login":
            raise LoginRequiredError("简书创作中心跳转至登录页，请重新登录该平台账号")
        await self._guard_login_captcha_ban(page)
        if route_class == "public_home":
            raise PlatformDownError("简书创作中心回到公开首页，未进入固定编辑器")
        if route_class in {"other_origin", "other_page"}:
            raise PlatformDownError("简书创作中心跳转至非编辑器页面，任务已停止")
        # A new account may land on an empty /writer shell with no title or
        # body control. The desktop baseline requires both controls, so create
        # and verify exactly one blank note before that baseline is captured.
        # _maybe_new_article binds the click to its unique server receipt and
        # refuses to write into an existing note when identity is uncertain.
        await self._maybe_new_article(page)
        self._desktop_new_note_prepared = True

    async def classify_post_submit_navigation(
        self, page: "Page", article: Article
    ) -> str | None:
        """The writer normally stays put; accept only a loaded public article."""
        try:
            return await bk.classify_loaded_article_page(page, article.title, self.code)
        except Exception:  # noqa: BLE001 navigation evidence fails closed
            return None

    # ── 保活检测 ────────────────────────────────────────────────────────────
    async def check_health(self, page: "Page", account: Account) -> bool:
        try:
            response = await page.goto(self.home_url, wait_until="commit", timeout=30000)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("打开简书创作中心失败", detail=str(exc)) from exc
        if response is not None and response.status >= 400:
            raise PlatformDownError("简书创作中心暂不可用", detail=f"status={response.status}")
        route_class = _desktop_writer_route_class(str(page.url or ""))
        if route_class == "login":
            return False
        if route_class != "writer":
            _log.info(
                "jianshu health navigation failed",
                extra={"fields": {"strategy": f"jianshu_health_route_{route_class}"}},
            )
            raise PlatformDownError("简书验活未停在固定创作编辑器")
        if await self._ban_hit(page):
            raise AccountBannedError("简书账号已被限制")
        healthy = await check_authenticated_shell(
            page, url=self.home_url, platform_name="简书",
            auth_cookie_names=("remember_user_token",),
            login_url_markers=("/sign_in", "/sign_up"),
            login_texts=("登录简书", "扫码登录", "请先登录"),
            shell_selectors=("[data-action='publicize']", "[data-action='compile']", ".kalamu-area"),
            shell_texts=(),
            challenge_texts=("安全验证", "拖动滑块", "人机验证"),
            navigate=False,
        )
        if healthy and _desktop_writer_route_class(str(page.url or "")) != "writer":
            raise PlatformDownError("简书验活期间离开固定创作编辑器")
        return healthy

    # ── 发布主流程 ──────────────────────────────────────────────────────────
    async def publish(
        self, page: "Page", account: Account, article: Article, opts: PublishOpts,
        on_step: "OnStep | None" = None,
    ) -> PublishResult:
        # 0) 文章字段先校验(长度不达标直接当内容被拒,不进浏览器)。
        title = (article.title or "").strip()
        n = len(title)
        if n < _TITLE_MIN_LEN or n > _TITLE_MAX_LEN:
            raise ContentRejectedError(
                f"简书标题长度 {n} 不在 [{_TITLE_MIN_LEN},{_TITLE_MAX_LEN}]"
            )
        body_len = len((article.content or "").strip())
        if body_len < _CONTENT_MIN_LEN:
            raise ContentRejectedError(f"简书正文长度 {body_len} < {_CONTENT_MIN_LEN}")

        # 1) 打开编辑器(cookie 已注入,不重复注入)。
        if not desktop_editor_prepared(page):
            try:
                await page.goto(self.editor_url, wait_until="commit", timeout=30000)
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError("打开编辑器失败", detail=str(exc)) from exc
            # 简书 /writer 是 SPA,导航后常再客户端重定向到最近草稿;容忍 load 报错,真正
            # "加载好"以 Kalamu 编辑器出现为准(见 _fill_body)。
            try:
                await page.wait_for_load_state("load", timeout=25000)
            except Exception:  # noqa: BLE001
                pass
        await self._dismiss_overlays(page)  # 关新手引导/活动浮层(best-effort)

        # 2) 登录态/风控自检:被踢登录页 / 验证码 / 封号 立即按对应错误码中止。
        await self._guard_login_captcha_ban(page)
        if not opts.desktop_execution:
            await self._suppress_file_dialog(page)

        # 2b) 线上路径在这里绑定新稿；桌面路径已在基线建立前完成。
        if not self._desktop_new_note_prepared:
            await self._maybe_new_article(page)

        capture: _DraftSaveCapture | None = None
        if opts.desktop_execution:
            # Observe only first-party saves of the note created for this run.
            route = str(page.url or "")
            note_id = _draft_note_id(route)
            notebook_match = _DRAFT_NOTEBOOK_PATH_RE.search(route)
            notebook_id = notebook_match.group(1) if notebook_match else ""
            if not note_id or not notebook_id or not re.fullmatch(r"[0-9]+", notebook_id):
                raise PlatformDownError("简书新稿身份缺失，已阻止正文写入")
            capture = _DraftSaveCapture(page, note_id)
            capture.arm()
            self._draft_save_capture = capture
            self._draft_save_note_id = note_id
            self._draft_save_notebook_id = notebook_id
            self._draft_save_proved = False
        try:
            # 3) 标题。
            await self._fill_title(page, title)

            # 4) 正文 + 内嵌图(Kalamu)。
            await self._fill_body(page, article, desktop_execution=opts.desktop_execution)
            if opts.desktop_execution:
                await self.desktop_validate_saved_body(page, article)

        # 5) 发布并抓链接。dry-run 到此为止:只验证发布按钮还在,不真发。
            if opts.dry_run:
                if not await self._find_publish_button(page, 15.0):
                    raise PlatformDownError("dry-run 未找到「发布文章」按钮")
                return PublishResult(platform_post_id="dry-run")

            url, slug = await self._click_publish_and_extract(page, article, on_step)
            return PublishResult(
                url=url, platform_post_id=slug, published_at=_now_iso(),
                submission_receipt=getattr(self, "_submission_receipt", None),
            )
        finally:
            if capture is not None:
                capture.close()

    async def desktop_validate_saved_body(self, page: "Page", article: Article) -> None:
        """Require a platform save and independent server read of this same note.

        This never sends a save request or navigates the editor. A missing
        receipt or readback fails before the desktop final-submit checkpoint.
        """
        capture = self._draft_save_capture
        note_id = self._draft_save_note_id
        notebook_id = self._draft_save_notebook_id
        if capture is None or not note_id or not notebook_id or _draft_note_id(str(page.url or "")) != note_id:
            raise DraftSaveValidationError("draft_identity_changed", "简书草稿身份已变化，已阻止最终提交")
        expected_html = _build_expected_body_html(article.content or "")
        expected_text = _saved_body_text(expected_html)
        expected_images = _saved_image_count(article.content or "")
        if not expected_text:
            raise DraftSaveValidationError("body_mismatch", "简书正文为空，已阻止最终提交")
        deadline = asyncio.get_running_loop().time() + _SAVE_PROOF_TIMEOUT_S
        while not self._draft_save_proved and asyncio.get_running_loop().time() < deadline:
            self._draft_save_proved = await capture.matching_receipt(expected_text, expected_images)
            if not self._draft_save_proved:
                await asyncio.sleep(0.25)
        # A newly created, exact-note server readback is also authoritative
        # save proof. The editor may save through a different response shape;
        # visible DOM alone must never satisfy this gate.
        # A fresh GET must agree with the current DOM and the dispatched body.
        # It cannot be satisfied by synthetic input events or a stale save label.
        title = await self._read_title(page)
        editor = page.locator(_EDITOR_SELECTOR).first
        try:
            dom_html = str(await editor.inner_html(timeout=1500) or "")
        except Exception:  # noqa: BLE001
            raise DraftSaveValidationError("body_mismatch", "简书正文无法回读，已阻止最终提交") from None
        if (
            title.strip() != (article.title or "").strip()
            or _saved_body_text(dom_html) != expected_text
            or _saved_image_count(dom_html) != expected_images
        ):
            raise DraftSaveValidationError("body_mismatch", "简书页面内容与目标文章不一致，已阻止最终提交")
        # The save response can precede the read endpoint's updated view.
        # Retry only the read-only lookup; never send another save or publish.
        read_failed = False
        identity_changed = False
        deadline = asyncio.get_running_loop().time() + _SAVED_READBACK_TIMEOUT_S
        for attempt in range(_SAVED_READBACK_MAX_ATTEMPTS):
            if _draft_note_id(str(page.url or "")) != note_id:
                raise DraftSaveValidationError("draft_identity_changed", "简书草稿身份已变化，已阻止最终提交")
            if asyncio.get_running_loop().time() >= deadline:
                break
            try:
                saved = await asyncio.wait_for(
                    self._read_saved_note(page, note_id, notebook_id),
                    timeout=max(0.01, deadline - asyncio.get_running_loop().time()),
                )
            except ValueError as exc:
                identity_changed = str(exc) == "draft_identity_invalid"
                read_failed = not identity_changed
            except Exception:  # noqa: BLE001
                read_failed = True
            else:
                read_failed = False
                identity_changed = False
                if (
                    str(saved.get("title") or "").strip() == title.strip()
                    and _saved_body_text(str(saved.get("content") or "")) == expected_text
                    and _saved_image_count(str(saved.get("content") or "")) == expected_images
                ):
                    self._draft_save_proved = True
                    return
            if attempt + 1 < _SAVED_READBACK_MAX_ATTEMPTS and asyncio.get_running_loop().time() < deadline:
                await asyncio.sleep(1.0)
        if identity_changed:
            raise DraftSaveValidationError("draft_identity_changed", "简书草稿身份已变化，已阻止最终提交")
        if read_failed:
            raise DraftSaveValidationError("readback_timeout", "简书已保存草稿无法核验，已阻止最终提交")
        if not self._draft_save_proved:
            raise DraftSaveValidationError("body_mismatch", "简书平台保存回执与草稿正文均未确认，已阻止最终提交")
        raise DraftSaveValidationError("body_mismatch", "简书平台草稿内容未保存，已阻止最终提交")

    async def _read_saved_note(self, page: "Page", note_id: str, notebook_id: str) -> dict[str, str]:
        read = getattr(page, "desktop_jianshu_read_note", None)
        if callable(read):
            return await read(note_id, notebook_id)
        request = page.context.request
        headers = {"Cache-Control": "no-cache", "Pragma": "no-cache"}
        notes = await request.get(
            f"https://www.jianshu.com/author/notebooks/{notebook_id}/notes",
            headers=headers, timeout=5000,
        )
        content = await request.get(
            f"https://www.jianshu.com/author/notes/{note_id}/content",
            headers=headers, timeout=5000,
        )
        if notes.status != 200 or content.status != 200:
            raise ValueError("draft_read_failed")
        entries = await notes.json()
        body = await content.json()
        if not isinstance(entries, list) or not isinstance(body, dict):
            raise ValueError("draft_shape_invalid")
        matches = [item for item in entries if isinstance(item, dict) and str(item.get("id")) == note_id]
        if len(matches) != 1 or not isinstance(body.get("content"), str):
            raise ValueError("draft_identity_invalid")
        return {"title": str(matches[0].get("title") or ""), "content": body["content"]}

    # ── 风控 ────────────────────────────────────────────────────────────────
    async def _guard_login_captcha_ban(self, page: "Page") -> None:
        """编辑器打开后自检:被踢登录页→LoginRequired;验证码→Captcha(绝不模拟拖拽);
        封号→AccountBanned。命中任一立即抛对应错误码。"""
        url = await bk.eval_script(page, "location.href", default="") or ""
        if "/sign_in" in url or "/sign_up" in url:
            raise LoginRequiredError("被重定向到 sign_in,cookie 已失效")
        low_url = url.lower()
        for h in _CAPTCHA_URL_HINTS:
            if h in low_url:
                raise CaptchaError(f"URL 命中验证码特征 {h!r}")
        body = await self._body_text(page, 5000)
        for h in _CAPTCHA_TEXT_HINTS:
            if h in body:
                raise CaptchaError(f"页面出现验证码文案 {h!r},需人工处理")
        for h in _BAN_TEXT_HINTS:
            if h in body:
                raise AccountBannedError(f"页面出现封号文案 {h!r}")

    async def _ban_hit(self, page: "Page") -> str:
        """检测封禁文案,命中返回文案,否则空串(给 check_health 用)。"""
        body = await self._body_text(page, 5000)
        for h in _BAN_TEXT_HINTS:
            if h in body:
                return h
        return ""

    async def _body_text(self, page: "Page", n: int) -> str:
        """取 document.body.innerText 前 n 字(取不到返回空串)。"""
        res = await bk.eval_script(
            page, None, default="",
            _func="(n) => (document.body && document.body.innerText || '').slice(0, n)",
            _arg=int(n),
        )
        return res if isinstance(res, str) else ""

    async def _dismiss_overlays(self, page: "Page") -> None:
        """Dismiss a visible guide control with a real browser click."""
        for label in ("我知道了", "知道了", "跳过", "不再提示", "完成", "知道啦", "下次再说"):
            control = page.get_by_role("button", name=label, exact=True)
            try:
                if await control.count() == 1 and await control.is_visible():
                    await control.click(timeout=1500)
            except Exception:  # noqa: BLE001 - a remaining overlay blocks later input safely
                continue

    async def _suppress_file_dialog(self, page: "Page") -> None:
        """屏蔽 file input 的程序化 .click()(简书工具栏图片按钮会 input.click() 拉系统文件框,
        有头模式会卡)。我们一律 set_input_files 灌文件,不需要真打开系统框。"""
        js = """() => {
            if (window.__geoNoFileDialog) return true;
            window.__geoNoFileDialog = 1;
            const orig = HTMLInputElement.prototype.click;
            HTMLInputElement.prototype.click = function () {
                try { if ((this.type||'').toLowerCase()==='file') return; } catch(e){}
                return orig.apply(this, arguments);
            };
            return true;
        }"""
        await bk.eval_script(page, None, default=None, _func=js, _arg=None)

    # ── 新建文章 / 文集 ───────────────────────────────────────────────────────
    async def _maybe_new_article(self, page: "Page") -> None:
        """最多点一次新建文章，并确认不是自动恢复的旧草稿。

        ⚠命门:/writer 会自动载入"最近一篇笔记",而那很可能是**已发布**文章——其发布入口是
        data-action="compile"「发布更新」(会覆盖旧贴,且我们的 finder 只认「发布文章」),直接复用它
        会误写旧稿。必须绑定本次「新建文章」的服务端新 note ID，再确认路由
        指向该 ID 且编辑器空白。点击未确认派发时立即停止。"""
        before = await self._wait_stable_initial_draft(page)
        # 新账号没有文集时可能连标题框都没有；先建立文集，再执行唯一一次
        # 「新建文章」尝试。已加载旧稿时不创建额外文集。
        if (
            not (before.get("editor_present") or before.get("ready"))
            and not _DRAFT_NOTEBOOK_PATH_RE.search(str(before.get("identity") or ""))
        ):
            await self._create_notebook(page)
            before = await self._wait_stable_initial_draft(page)
        old_note_id = _draft_note_id(str(before.get("identity") or ""))
        notebook_match = _DRAFT_NOTEBOOK_PATH_RE.search(str(before.get("identity") or ""))
        notebook_id = notebook_match.group(1) if notebook_match else ""
        if not notebook_id or not (
            before.get("editor_present") or before.get("ready") or before.get("empty_page")
        ):
            _log_new_note_failure("initial_identity_unconfirmed")
            raise PlatformDownError("简书当前稿件身份未确认，已阻止写入旧稿")

        capture = _NewNoteCapture(page)
        capture.arm()
        reload_attempted = False
        try:
            try:
                clicked = await self._click_clickable_by_text(page, "新建文章")
            except Exception:
                _log_new_note_failure("click_unconfirmed")
                raise
            if not clicked:
                _log_new_note_failure("click_unconfirmed")
                raise PlatformDownError("新建文章点击结果未确认，已阻止写入旧稿")
            receipt_note_id = await capture.wait_receipt(notebook_id)
            confirmed, unconfirmed_stage, route_state, route_changes, last_observed_state = (
                await self._wait_for_created_blank_editor(
                    page, capture, receipt_note_id, old_note_id,
                    _NEW_DRAFT_WAIT_TIMEOUT_S,
                )
            )
            if confirmed:
                return
            # A verified new-note route can retain the prior SPA editor or stay
            # on a loading document while the transition settles. Reload that
            # exact route once, then require the same receipt ID and a stable
            # blank editor before any writing. A populated draft stays protected.
            if (
                route_state == "receipt_note"
                and (
                    (unconfirmed_stage == "editor_not_blank"
                     and (last_observed_state or {}).get("editor_shape") == "title_nonempty")
                    or (unconfirmed_stage == "editor_not_ready"
                        and (last_observed_state or {}).get("document_state") == "loading")
                )
            ):
                capture.assert_unique()
                # A route change after the observation window must not turn
                # recovery into a reload of a different draft.
                before_reload = await self._draft_state(page)
                if _draft_note_id(str(before_reload.get("identity") or "")) != receipt_note_id:
                    _log_new_note_failure(
                        "route_mismatch", route_state="other_note",
                        route_changes=route_changes, state=before_reload,
                    )
                    raise PlatformDownError("简书新稿路由已变化，已阻止写入旧稿")
                try:
                    reload_attempted = True
                    await page.reload(wait_until="commit", timeout=15000)
                except Exception:  # noqa: BLE001 - never write after uncertain navigation
                    _log_new_note_failure("editor_reload_failed")
                    raise PlatformDownError(
                        "简书新稿编辑器重载未确认，已阻止写入旧稿"
                    ) from None
                confirmed, unconfirmed_stage, route_state, route_changes, last_observed_state = (
                    await self._wait_for_created_blank_editor(
                        page, capture, receipt_note_id, old_note_id,
                        _NEW_DRAFT_RELOAD_WAIT_TIMEOUT_S,
                        allow_date_title=True,
                    )
                )
                if confirmed:
                    return
            _log_new_note_failure(
                unconfirmed_stage, route_state=route_state,
                route_changes=route_changes, state=last_observed_state,
                reload_attempted=reload_attempted,
            )
            # The desktop stdio client intentionally discards sidecar stderr.
            # Surface only allowlisted structure labels so a real failure can
            # be diagnosed without exposing route IDs, editor text or cookies.
            stage = (
                unconfirmed_stage if unconfirmed_stage in _NEW_NOTE_DIAGNOSTICS
                else "route_probe_error"
            )
            route = route_state if route_state in _DRAFT_ROUTE_STATES else "unobserved"
            shape = _bounded_draft_diagnostic(last_observed_state)["jianshu_editor"]
            editor_present = int((last_observed_state or {}).get("editor_present") is True)
            reload = "yes" if reload_attempted else "no"
            raise PlatformDownError(
                "新建文章回执与空白编辑器未匹配，已阻止写入旧稿"
                f"（stage={stage},route={route},editor={shape},"
                f"present={editor_present},reload={reload}）"
            )
        finally:
            capture.close()

    async def _wait_for_created_blank_editor(
        self, page: "Page", capture: _NewNoteCapture, receipt_note_id: str,
        old_note_id: str, timeout: float, *, allow_date_title: bool = False,
    ) -> tuple[bool, str, str, int, dict[str, Any] | None]:
        """Require two stable empty-body samples of the note returned by this click.

        Jianshu can give a new note today's date as its title. Accept that
        platform default only after reloading the exact receipt-bound route;
        an arbitrary title or populated body remains protected.
        """
        deadline = asyncio.get_running_loop().time() + timeout
        confirmed_identity: str | None = None
        unconfirmed_stage = "route_mismatch"
        last_observed_identity: str | None = None
        last_observed_state: dict[str, Any] | None = None
        route_changes = 0
        route_state = "unobserved"
        while asyncio.get_running_loop().time() < deadline:
            capture.assert_unique()
            try:
                current = await self._draft_state(page)
            except Exception:
                _log_new_note_failure("route_probe_error")
                raise
            identity = str(current.get("identity") or "")
            if last_observed_identity is not None and identity != last_observed_identity:
                route_changes = min(3, route_changes + 1)
            last_observed_identity = identity
            last_observed_state = current
            new_note_id = _draft_note_id(identity)
            if new_note_id == receipt_note_id and new_note_id != old_note_id:
                route_state = "receipt_note"
            elif new_note_id and new_note_id == old_note_id:
                route_state = "prior_note"
            elif new_note_id:
                route_state = "other_note"
            else:
                route_state = "not_note"
            if new_note_id != receipt_note_id or new_note_id == old_note_id:
                unconfirmed_stage = "route_mismatch"
            elif not current.get("ready"):
                unconfirmed_stage = "editor_not_ready"
            elif not (
                current.get("blank") or
                (allow_date_title and current.get("date_title_empty_body"))
            ):
                unconfirmed_stage = "editor_not_blank"
            else:
                unconfirmed_stage = "editor_unstable"
            if (
                new_note_id == receipt_note_id and new_note_id != old_note_id
                and current.get("ready")
                and (
                    current.get("blank") or
                    (allow_date_title and current.get("date_title_empty_body"))
                )
            ):
                if identity == confirmed_identity:
                    capture.assert_unique()
                    return True, unconfirmed_stage, route_state, route_changes, current
                confirmed_identity = identity
            else:
                confirmed_identity = None
            await asyncio.sleep(0.4)
        return False, unconfirmed_stage, route_state, route_changes, last_observed_state

    async def _wait_stable_initial_draft(self, page: "Page") -> dict[str, Any]:
        """点击前确认旧稿身份/编辑器稳定，或确认停在无编辑器的空页。"""
        deadline = asyncio.get_running_loop().time() + _INITIAL_DRAFT_WAIT_TIMEOUT_S
        previous: tuple[str, bool, bool, bool] | None = None
        repeated = 0
        last_state: dict[str, Any] | None = None
        probe_error = False
        last_identity: str | None = None
        route_changes = 0
        saw_writer_shell = False
        saw_note_after_shell = False
        saw_note = False
        while asyncio.get_running_loop().time() < deadline:
            remaining = deadline - asyncio.get_running_loop().time()
            try:
                state = await asyncio.wait_for(
                    self._draft_state(page),
                    timeout=min(remaining, _INITIAL_DRAFT_PROBE_TIMEOUT_S),
                )
            except Exception:  # noqa: BLE001 - the diagnostic must fail closed
                probe_error = True
                previous = None
                repeated = 0
                await asyncio.sleep(min(0.4, max(0.0, deadline - asyncio.get_running_loop().time())))
                continue
            last_state = state
            identity = str(state.get("identity") or "")
            if last_identity is not None and identity != last_identity:
                route_changes = min(3, route_changes + 1)
            last_identity = identity
            if identity == "/writer" and not any(
                state.get(key) for key in ("editor_present", "empty_page", "ready")
            ):
                saw_writer_shell = True
            if _draft_note_id(identity):
                saw_note = True
                if saw_writer_shell:
                    saw_note_after_shell = True
            if state.get("editor_present") or state.get("ready") or state.get("empty_page"):
                key = (
                    str(state.get("identity") or ""),
                    bool(state.get("editor_present") or state.get("ready")),
                    bool(state.get("ready")),
                    bool(state.get("empty_page")),
                )
                repeated = repeated + 1 if key == previous else 1
                previous = key
                if repeated >= 3:
                    return state
            else:
                previous = None
                repeated = 0
            await asyncio.sleep(min(0.4, max(0.0, deadline - asyncio.get_running_loop().time())))
        # SPA navigation can reach sign_in or a challenge after the initial
        # guard. Reclassify only when no stable draft was found; never click a
        # new-note control on an unconfirmed page.
        try:
            await asyncio.wait_for(
                self._guard_login_captcha_ban(page), timeout=_INITIAL_DRAFT_PROBE_TIMEOUT_S,
            )
        except LoginRequiredError:
            self._log_initial_draft_failure("login_redirect", repeated)
            raise
        except CaptchaError:
            self._log_initial_draft_failure("captcha", repeated)
            raise
        except AccountBannedError:
            self._log_initial_draft_failure("account_banned", repeated)
            raise
        except Exception:  # noqa: BLE001 - a failed probe cannot authorize a click
            probe_error = True
        identity = str((last_state or {}).get("identity") or "")
        try:
            path = urlsplit(identity).path
        except ValueError:
            path = ""
            probe_error = True
        if probe_error or not identity:
            category = "probe_error"
        elif path == "/writer" and not any(
            (last_state or {}).get(key) for key in ("editor_present", "empty_page", "ready")
        ):
            category = "writer_shell_empty"
        elif path != "/writer":
            category = "unexpected_route"
        else:
            category = "identity_unstable"
        if saw_note_after_shell:
            pattern = "old_note_after_shell"
        elif saw_note and route_changes:
            pattern = "note_identity_changed"
        elif saw_writer_shell and not saw_note:
            pattern = "writer_shell_only"
        elif identity:
            pattern = "other_route"
        else:
            pattern = "unobserved"
        self._log_initial_draft_failure(
            category, repeated, pattern=pattern,
            route_changes=route_changes, state=last_state,
        )
        raise PlatformDownError("简书初始稿件身份未稳定，已阻止写入旧稿")

    @staticmethod
    def _log_initial_draft_failure(
        category: str, stable_samples: int, *, pattern: str | None = None,
        route_changes: int = 0, state: dict[str, Any] | None = None,
    ) -> None:
        """Emit only fixed categories and a bounded count; never route or DOM text."""
        label = category if category in _INITIAL_DRAFT_DIAGNOSTICS else "probe_error"
        try:
            bk.mark_failure_substage("jianshu_initial_identity")
            fields: dict[str, str | int] = {
                "strategy": f"jianshu_initial_{label}",
                "count": max(0, min(stable_samples, 3)),
            }
            if pattern is not None:
                shape = _bounded_draft_diagnostic(state)
                fields["jianshu_initial_pattern"] = (
                    pattern if pattern in _INITIAL_ROUTE_PATTERNS else "unobserved"
                )
                fields["jianshu_document"] = shape["jianshu_document"]
                fields["jianshu_resource_count"] = shape["jianshu_resource_count"]
                fields["jianshu_route_changes"] = max(0, min(route_changes, 3))
            _log.warning(
                "initial draft identity unavailable",
                extra={"fields": fields},
            )
        except Exception:  # noqa: BLE001 - logging cannot hide the original failure
            pass

    async def _draft_state(self, page: "Page") -> dict[str, Any]:
        """只取稿件身份与写入前空白布尔值，防止覆盖旧稿；不传出正文。"""
        today = datetime.now(timezone(timedelta(hours=8))).date().isoformat()
        state = await bk.eval_script(
            page, None, default=None, _arg=[_TITLE_SELECTOR, _EDITOR_SELECTOR, today],
            _func=r"""(selectors) => {
                const [titleSelector, editorSelector, today] = selectors;
                const norm = s => (s||'').replace(/[\s​‌‍﻿]/g,'');
                const title = document.querySelector(titleSelector);
                const editor = document.querySelector(editorSelector);
                const publish = [...document.querySelectorAll('[data-action="publicize"]')]
                    .some(e => e.offsetParent !== null) ||
                    [...document.querySelectorAll('a,button,div,span')]
                    .some(e => e.offsetParent !== null && norm(e.textContent) === '发布文章');
                const emptyRoute = location.pathname === '/writer' && !location.search &&
                    (!location.hash || /^#\/notebooks\/[^/?#]+\/?$/.test(location.hash));
                const emptyPage = !title && !editor && !publish && emptyRoute &&
                    [...document.querySelectorAll('a,button,div,span')].some(e =>
                        e.offsetParent !== null &&
                        ['新建文章', '新建文集'].includes(norm(e.textContent)));
                const editorPresent = !!(title && editor);
                const ready = editorPresent && publish;
                const titleValue = String(title && title.value || '').trim();
                const titleNonempty = !!titleValue;
                const editorText = String(editor && editor.innerText || '').trim();
                const mediaPresent = !!(editor && editor.querySelector('img,video,iframe,embed,object'));
                const blank = ready && !titleValue &&
                    !editorText && !mediaPresent;
                const dateTitleEmptyBody = ready && titleValue === today &&
                    !editorText && !mediaPresent;
                const placeholders = editor && editorText ? [...editor.querySelectorAll(
                    '[data-placeholder],[aria-placeholder],[class*="placeholder"],[class*="Placeholder"]'
                )].filter(el => el.getClientRects().length > 0) : [];
                const placeholderCandidate = !!editorText && !titleNonempty && !mediaPresent &&
                    placeholders.some(el => String(el.innerText || '').trim() === editorText);
                const editorShape = !ready ? 'not_ready' : blank ? 'blank' :
                    placeholderCandidate ? 'placeholder_candidate' :
                    titleNonempty ? 'title_nonempty' :
                    mediaPresent ? 'media_present' : editorText ? 'body_nonempty' : 'unknown';
                let resourceCount = 0;
                try { resourceCount = Math.min(3, performance.getEntriesByType('resource').length); }
                catch(e) {}
                return {identity: location.pathname + location.search + location.hash,
                    editor_present: editorPresent, empty_page: emptyPage, ready, blank,
                    date_title_empty_body: dateTitleEmptyBody,
                    editor_shape: editorShape, document_state: document.readyState,
                    resource_count: resourceCount};
            }""",
        )
        if not isinstance(state, dict):
            return {"identity": "", "editor_present": False, "empty_page": False,
                    "ready": False, "blank": False, "date_title_empty_body": False,
                    "editor_shape": "unknown",
                    "document_state": "unknown", "resource_count": 0}
        return {
            "identity": str(state.get("identity") or ""),
            "editor_present": state.get("editor_present") is True,
            "empty_page": state.get("empty_page") is True,
            "ready": state.get("ready") is True,
            "blank": state.get("blank") is True,
            "date_title_empty_body": state.get("date_title_empty_body") is True,
            "editor_shape": (
                state.get("editor_shape") if state.get("editor_shape") in _DRAFT_EDITOR_SHAPES
                else "unknown"
            ),
            "document_state": (
                state.get("document_state") if state.get("document_state") in _DRAFT_DOCUMENT_STATES
                else "unknown"
            ),
            "resource_count": max(0, min(state.get("resource_count"), 3))
            if type(state.get("resource_count")) is int else 0,
        }

    async def _create_notebook(self, page: "Page") -> None:
        """建一个文集(简书文章必须归属文集,新账号无文集时发文前置):点最左列「新建文集」
        展开内联表单 → 填默认文集名 → 点「提交」。best-effort。

        真站结构:「新建文集」点开后展开一个折叠的 <form>,内含文集名 <input> 与「提 交」「取 消」按钮。"""
        if not await self._click_clickable_by_text(page, "新建文集"):
            return
        await asyncio.sleep(0.8)
        # 填文集名(表单里的 text input:placeholder 含「文集」或 name=name)。
        marked = await bk.eval_script(
            page, None, default=False,
            _func="""() => {
                const i=[...document.querySelectorAll('input')].find(e=>e.offsetParent!==null && (/文集/.test(e.placeholder||'') || e.name==='name'));
                if(!i) return false; i.setAttribute('data-geo-nb','1'); return true;
            }""",
            _arg=None,
        )
        if marked:
            loc = page.locator('[data-geo-nb="1"]')
            try:
                if await loc.count() > 0:
                    await loc.first.fill(_DEFAULT_NOTEBOOK_NAME, timeout=3000)
                    await asyncio.sleep(0.4)
            except Exception:  # noqa: BLE001
                pass
        await self._click_clickable_by_text(page, "提交")  # ⚠️ 文字是「提 交」带空格,去空白匹配
        await asyncio.sleep(2.0)

    async def _click_clickable_by_text(self, page: "Page", want: str) -> bool:
        """找**去空白后**文本恰为 want、且**可点**(onclick 或 cursor:pointer)的元素,真实点击。

        命门:① 简书很多按钮文字带 CSS 间隔空格(「提 交」「取 消」)→ 比较前必须去掉所有空白;
        ② 文字在最内层 span(无 onclick),真正可点的是其外层 div(带图标 + onclick)→ 找「可点」
        元素而非最内层叶子;③ 这些创建入口需 isTrusted 真实点击,合成 click 不可靠。"""
        marked = await bk.eval_script(
            page, None, default=False,
            _func="""(want) => {
                document.querySelectorAll('[data-geo-clk]').forEach(e=>e.removeAttribute('data-geo-clk'));
                const norm=s=>(s||'').replace(/\\s+/g,'');
                const t=[...document.querySelectorAll('div,a,button,span')].find(e=>e.offsetParent!==null
                    && norm(e.textContent)===want
                    && (e.onclick || getComputedStyle(e).cursor==='pointer'));
                if(!t) return false;
                t.setAttribute('data-geo-clk','1');
                return true;
            }""",
            _arg=want,
        )
        if not marked:
            return False
        loc = page.locator('[data-geo-clk="1"]')
        try:
            if await loc.count() > 0:
                el = loc.first
                try:
                    await el.scroll_into_view_if_needed(timeout=3000)
                except Exception:  # noqa: BLE001
                    pass
                await el.click(timeout=3000)
                return True
        except Exception:  # noqa: BLE001
            pass
        return False

    # ── 标题 ────────────────────────────────────────────────────────────────
    async def _fill_title(self, page: "Page", title: str) -> None:
        """Focus the title field and type through Chromium's keyboard path."""
        try:
            await bk.wait_visible(page, "css", _TITLE_SELECTOR, "", 30.0)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("标题框未出现", detail=str(exc)) from exc
        await page.locator(_TITLE_SELECTOR).first.click(timeout=5000)
        await page.keyboard.press("ControlOrMeta+a")
        await page.keyboard.insert_text(title)
        got = (await self._read_title(page)).strip()
        if got != title:
            raise PlatformDownError("简书标题输入未被编辑器接受")

    async def _read_title(self, page: "Page") -> str:
        res = await bk.eval_script(
            page, None, default="",
            _func="(sel) => { const el=document.querySelector(sel); return el ? (el.value||'') : ''; }",
            _arg=_TITLE_SELECTOR,
        )
        return res if isinstance(res, str) else ""

    # ── 正文(Kalamu)─────────────────────────────────────────────────────────
    async def _fill_body(
        self, page: "Page", article: Article, *, desktop_execution: bool = False
    ) -> None:
        """Write Kalamu rich-degraded HTML once before final submission."""
        self._body_write_result = None
        editor = await fk.resolve_body_editor(
            page, _EDITOR_SELECTORS, timeout=20.0, marker=_EDITOR_MARKER
        )
        if editor is None:
            raise PlatformDownError("Kalamu 编辑器未出现")
        md = bk.strip_leading_title(article.content or "")
        if not md.strip():
            raise ContentRejectedError("简书正文为空")
        segments = _split_body_segments(md)
        inline = article.inline_images or {}
        image_paths: dict[int, str] = {}
        for index, segment in enumerate(segments):
            if not segment.is_image:
                continue
            local = _resolve_inline_local(segment.img_url, inline)
            if not local:
                raise PlatformDownError(
                    "简书正文图片缺少本地文件映射，已阻止无图发布",
                    detail=f"image={segment.img_url!r}",
                )
            image_paths[index] = local
        if desktop_execution and image_paths:
            raise PlatformDownError("简书正文图片尚未接入浏览器真实文件选择，已停止桌面填表")
        async def render(source: str) -> str:
            # Explicit platform mapping: headings become bold paragraphs and
            # list semantics become bullet/numbered paragraphs. No strategy is
            # allowed to flatten this payload to plain text.
            return _build_degraded_body_from_stripped_markdown(source)

        async def clear() -> None:
            await self._clear_editor(editor)

        async def write_with(strategy: str) -> bool:
            uploaded: list[str] = []
            for index, segment in enumerate(segments):
                if segment.is_image:
                    # A parseable authoritative image is not optional. Upload
                    # failures must abort this repair path rather than silently
                    # publishing a text-only article.
                    identity = await self._upload_inline_image(
                        editor, image_paths[index]
                    )
                    uploaded.append(identity)
                    continue
                html = _build_jianshu_html(_strip_markdown_images(segment.md))
                if not html.strip():
                    continue
                if strategy == "trusted_html_paste":
                    written = await self._trusted_paste_html(page, editor, html)
                elif strategy == "kalamu_dom_input":
                    written = await self._dom_input_html(editor, html)
                elif strategy == "html_only_paste":
                    written = await self._paste_html(editor, html)
                else:
                    written = await self._insert_html(editor, html)
                if not written:
                    return False
            return len(uploaded) == len(image_paths)

        def strategy(name: str) -> bk.BodyWriteStrategy:
            return bk.BodyWriteStrategy(
                name,
                render,
                clear,
                lambda _html: write_with(name),
            )

        # Desktop execution must use a trusted browser paste event. Direct DOM
        # insertion and execCommand both left visible text that Kalamu did not
        # persist in the live editor. Keep the online path independent.
        strategy_name = "trusted_html_paste" if desktop_execution else "kalamu_dom_input"
        result = await bk.execute_body_write_repair(
            authoritative_source=md,
            capability="rich_degraded",
            strategies=(strategy(strategy_name),),
        )
        if not result.dispatched:
            raise PlatformDownError(
                "简书正文写入未确认，已在最终提交前中止",
                detail=f"stage={result.failure_stage or 'unknown'};strategy={result.strategy or 'unknown'}",
            )
        self._body_write_result = result


    async def _focus_editor_end(self, editor: fk.DetectedEditor) -> None:
        """Focus Kalamu and move the caret using real browser input."""
        await editor.root.locator(editor.selector).click(timeout=5000)
        await editor.root.keyboard.press("ControlOrMeta+End")

    async def _clear_editor(self, editor: fk.DetectedEditor) -> None:
        """Clear Kalamu with keyboard selection and verify the empty editor."""
        await editor.root.locator(editor.selector).click(timeout=5000)
        await editor.root.keyboard.press("ControlOrMeta+a")
        await editor.root.keyboard.press("Backspace")
        remaining = await bk.eval_script(
            editor.root, None, default=None, _arg=editor.selector,
            _func="(sel) => document.querySelector(sel)?.innerHTML ?? null",
        )
        if not isinstance(remaining, str) or (
            bk.summarize_html_structure(remaining).text_length > 0
            or _saved_image_count(remaining) > 0
        ):
            raise PlatformDownError("简书 Kalamu 编辑器无法清空")
        await asyncio.sleep(0.3)

    async def _remove_broken_images(self, editor: fk.DetectedEditor) -> int:
        """删掉编辑器里未成功上传的坏图占位(src 非 jianshu.io CDN 的 <img>:blob:/data:/空/上传中)。
        仅用于最终点击后平台错误弹窗的页面清理；不会重试发布。返回删除数。"""
        n = await bk.eval_script(
            editor.root, None, default=0, _arg=editor.selector,
            _func=r"""(sel) => {
                const root=document.querySelector(sel); if(!root) return 0; let n=0;
                root.querySelectorAll('img').forEach(im=>{
                    const s=im.getAttribute('src')||im.src||'';
                    if (s.startsWith('http') && /jianshu\.io/i.test(s)) return;  // 已成功上传,保留
                    // 删坏图本身;若其外层是只含该图的图片块(image-package/figure 等),一并删掉空壳。
                    let target=im;
                    const wrap=im.closest('.image-package,figure,.image-container');
                    if (wrap && wrap.querySelectorAll('img').length<=1 && !(wrap.textContent||'').trim()) target=wrap;
                    try{ target.remove(); n++; }catch(e){ try{ im.remove(); n++; }catch(_){} }
                });
                return n;
            }""",
        )
        try:
            return int(n)
        except (TypeError, ValueError):
            return 0

    async def _trusted_paste_html(
        self, page: "Page", editor: fk.DetectedEditor, html: str
    ) -> bool:
        """Paste rich text with a real browser keyboard event.

        Only the isolated Jianshu context gets clipboard access. Direct DOM
        insertion and synthetic events made text visible without saving it.
        The separate save/readback gate still decides whether filling passed.
        """
        route = urlsplit(str(page.url or ""))
        if (route.scheme, route.netloc) != ("https", "www.jianshu.com"):
            raise PlatformDownError("简书编辑器域名已变化，已阻止正文写入")
        async with _TRUSTED_PASTE_LOCK:
            prepared = False
            clipboard_touched = False
            try:
                before = await bk.eval_script(
                    editor.root, None, default=None,
                    _func="(sel) => document.querySelector(sel)?.innerHTML ?? null",
                    _arg=editor.selector,
                )
                if not isinstance(before, str):
                    return False
                await page.context.grant_permissions(
                    ["clipboard-write"],
                    origin="https://www.jianshu.com",
                )
                await self._focus_editor_end(editor)
                clipboard_touched = True
                prepared = bool(await bk.eval_script(
                    page, None, default=False,
                    _func="""async (html) => {
                        if (!navigator.clipboard?.write || !window.ClipboardItem) return false;
                        try {
                            await navigator.clipboard.write([new ClipboardItem({
                                'text/html': new Blob([html], {type: 'text/html'}),
                                'text/plain': new Blob([new DOMParser().parseFromString(html,'text/html').body.textContent || ''], {type: 'text/plain'}),
                            })]);
                            return true;
                        } catch (_) { return false; }
                    }""",
                    _arg=html,
                ))
                if not prepared:
                    return False
                await page.keyboard.press("ControlOrMeta+v")
                for _ in range(20):
                    after = await bk.eval_script(
                        editor.root, None, default=None,
                        _func="(sel) => document.querySelector(sel)?.innerHTML ?? null",
                        _arg=editor.selector,
                    )
                    if isinstance(after, str) and (
                        bk.summarize_html_structure(after).text_length
                        > bk.summarize_html_structure(before).text_length
                    ):
                        return True
                    await asyncio.sleep(0.1)
                return False
            finally:
                if clipboard_touched:
                    cleared = await bk.eval_script(
                        page, None, default=False,
                        _func="""async () => {
                            try { await navigator.clipboard.writeText(''); return true; }
                            catch (_) { return false; }
                        }""",
                        _arg=None,
                    )
                    if not cleared:
                        raise PlatformDownError("简书剪贴板清理失败，已阻止继续提交")

    async def _paste_html(self, editor: fk.DetectedEditor, html: str) -> bool:
        """合成 ClipboardEvent('paste') 把一段(已降级的)HTML 喂给 Kalamu 的 contenteditable。

        命门:逐字复刻 Go pasteHTML —— text/plain 置**空串**(逼 Kalamu 走 text/html 净化路径,
        否则它会优先用 text/plain 的 markdown 字面);用 Object.defineProperty 强覆盖 clipboardData
        (部分 Chromium 不让 ctor 传 clipboardData)。**不复用** browserkit.synthetic_paste_html
        (那个把 text/plain 设为 innerText,与 Kalamu 需求相反)。"""
        await self._focus_editor_end(editor)
        js = """(args) => {
            const sel = args[0], html = args[1];
            const ed = document.querySelector(sel);
            if (!ed) return false;
            ed.focus();
            const dt = new DataTransfer();
            try { dt.setData('text/html', html); } catch(e){}
            try { dt.setData('text/plain', ''); } catch(e){}
            const evt = new ClipboardEvent('paste', {bubbles:true, cancelable:true});
            Object.defineProperty(evt, 'clipboardData', {value: dt});
            ed.dispatchEvent(evt);
            return true;
        }"""
        ok = await bk.eval_script(
            editor.root, None, default=False, _func=js,
            _arg=[editor.selector, html],
        )
        if not ok:
            return False
        await asyncio.sleep(0.3)  # 让 Kalamu 落定
        return True

    async def _dom_input_html(self, editor: fk.DetectedEditor, html: str) -> bool:
        """DOM-compatible rich input path; never converts the payload to text."""
        written = bool(
            await bk.eval_script(
                editor.root,
                None,
                default=False,
                _arg=[editor.selector, html],
                _func=r"""(args)=>{
                    const [sel,html]=args,el=document.querySelector(sel);
                    if(!el)return false;
                    el.focus();
                    const range=document.createRange();range.selectNodeContents(el);range.collapse(false);
                    range.insertNode(range.createContextualFragment(html));
                    el.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'insertFromPaste'}));
                    el.dispatchEvent(new Event('change',{bubbles:true}));
                    return true;
                }""",
            )
        )
        await asyncio.sleep(0.3)
        return written

    async def _insert_html(self, editor: fk.DetectedEditor, html: str) -> bool:
        """Last rich fallback using model-observable ``insertHTML``."""
        await self._focus_editor_end(editor)
        written = bool(
            await bk.eval_script(
                editor.root,
                None,
                default=False,
                _arg=[editor.selector, html],
                _func=r"""(args)=>{
                    const [sel,html]=args,el=document.querySelector(sel);
                    if(!el)return false;
                    el.focus();
                    try{
                        const ok=document.execCommand('insertHTML',false,html)===true;
                        if(ok)el.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'insertFromPaste'}));
                        return ok;
                    }catch(e){return false;}
                }""",
            )
        )
        await asyncio.sleep(0.3)
        return written

    # ── 插图(工具栏上传)─────────────────────────────────────────────────────
    async def _upload_inline_image(
        self, editor: fk.DetectedEditor, local_path: str
    ) -> str:
        """点工具栏图片按钮 `a.fa-picture-o`(它建隐藏 file input)→ 直接 set_input_files
        (绕系统文件框)→ 轮询编辑器里 jianshu.io CDN 图数量比上传前多 1 判完成。

        命门:合成 paste 图片 File 不上传;必须走工具栏 file input;按 CDN 图**计数增量**判完成
        (对上传后整片重渲染鲁棒);只认 http 的 jianshu.io src,跳过 blob:/data: 占位。"""
        await self._focus_editor_end(editor)
        before = await self._cdn_image_sequence(editor)

        # 点工具栏图片按钮(合成 click;file dialog 已被 _suppress_file_dialog 屏蔽)。
        clicked = await bk.eval_script(
            editor.root, None, default=False,
            _func="""() => {
                const b = document.querySelector('a.fa-picture-o') ||
                    [...document.querySelectorAll('a,button,i')].find(e => /fa-picture-o|fa-image/i.test(String(e.className)));
                if (!b) return false;
                b.click();
                return true;
            }""",
            _arg=None,
        )
        if not clicked:
            raise PlatformDownError("找不到工具栏图片按钮 a.fa-picture-o")

        # 等隐藏 file input 出现,直接 set_input_files。
        file_sel = 'input[type="file"][accept*="image"]'
        if not await bk.has_element(editor.root, "css", file_sel, "", 8.0):
            raise PlatformDownError("图片 file input 未出现")
        try:
            await bk.set_files_on_input(editor.root, file_sel, local_path)
        except Exception as exc:  # noqa: BLE001
            raise UnknownError("插图 set_input_files 失败", detail=str(exc)) from exc

        # 轮询:编辑器里 jianshu.io CDN 图数量比上传前多 1(= 这张上传完成)。
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 40.0
        while loop.time() < deadline:
            after = await self._cdn_image_sequence(editor)
            if len(after) == len(before) + 1 and after[: len(before)] == before:
                await self._focus_editor_end(editor)  # 上传后焦点/光标可能漂,重新落回末尾
                _log.info("简书插图上传完成", extra={"fields": {"cdn_before": len(before)}})
                return after[-1]
            await asyncio.sleep(0.8)
        # 失败留痕:简书编辑器上传走七牛(upload.qiniup.com),真站实测见过 400「token not specified」
        # (编辑器侧拿不到七牛 token)→ 这里超时。记下来便于排障(是编辑器上传链路问题,非本地 set_files 问题)。
        _log.warning("简书插图上传超时(编辑器侧七牛上传可能失败,如 token 缺失)", extra={"fields": {"cdn_before": len(before)}})
        raise UnknownError("未拿到 jianshu.io 新图(上传超时;编辑器七牛上传可能失败)")

    async def _cdn_image_sequence(
        self, editor: fk.DetectedEditor
    ) -> tuple[str, ...]:
        """Return the ordered stable CDN sources currently in the body editor."""
        res = await bk.eval_script(
            editor.root,
            None,
            default=None,
            _arg=editor.selector,
            _func=r"""(sel) => {
                const root=document.querySelector(sel); if(!root) return null;
                return [...root.querySelectorAll('img')].map(im=>im.getAttribute('src')||im.src||'')
                    .filter(s=>s.startsWith('http')&&/jianshu\.io/i.test(s));
            }""",
        )
        if not isinstance(res, list):
            return ()
        sequence = tuple(str(value).strip() for value in res)
        if not all(sequence) or len(set(sequence)) != len(sequence):
            return ()
        return sequence

    async def _cdn_image_count(self, editor: fk.DetectedEditor) -> int:
        """当前页面里 src 已是 jianshu.io CDN 的 <img> 数量(= 已上传完成的插图数)。"""
        return len(await self._cdn_image_sequence(editor))

    # ── 发布 ────────────────────────────────────────────────────────────────
    async def _find_publish_button(self, page: "Page", timeout: float) -> bool:
        """找「发布文章」入口元素(优先 a[data-action="publicize"],回退文本匹配),
        标记 data-geo-publish 供后续点击。命中返回 True。"""
        find_js = r"""() => {
            const norm = s => (s||'').replace(/[\s​‌‍﻿]/g,'');
            const vis = el => {
                if (!el) return false;
                const r = el.getBoundingClientRect();
                if (r.width <= 1 || r.height <= 1) return false;
                const cs = getComputedStyle(el);
                return cs.visibility !== 'hidden' && cs.display !== 'none' && cs.opacity !== '0';
            };
            // 1) 首选:任意标签上的 data-action="publicize"(不再限定 <a>;改版可能换成 button/组件)。
            let b = [...document.querySelectorAll('[data-action="publicize"]')].find(vis);
            // 2) 回退:去全部空白+零宽字符后文本匹配(简书按钮文字常带 CSS 间隔空格「发 布」/零宽符,
            //    裸 .trim() 只去首尾会漏)。排除「直接发布/定时发布/发布成功」等诱饵文案。
            if (!b) {
                b = [...document.querySelectorAll('a,button,[role="button"],div,span')].find(x=>{
                    if (!vis(x)) return false;
                    const t = norm(x.textContent);
                    if (!t || t.length > 8) return false;
                    if (/直接发布|定时发布|发布成功/.test(t)) return false;
                    return t === '发布文章' || t === '发布';
                });
            }
            if (!b) return false;
            b.setAttribute('data-geo-publish','1');
            return true;
        }"""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            ok = await bk.eval_script(page, None, default=False, _func=find_js, _arg=None)
            if ok and await page.locator('[data-geo-publish="1"]').count() > 0:
                return True
            await asyncio.sleep(0.4)
        return False

    async def _click_publish_and_extract(
        self, page: "Page", article: Article, on_step: "OnStep | None" = None
    ) -> tuple[str, str]:
        """点「发布文章」→ 判未绑手机 → 点「直接发布」→ 检测成功/被拒 → 抓 slug。"""
        self._submission_receipt = None
        if not await self._find_publish_button(page, 15.0):
            # 找不到发布按钮:先复检登录/风控,把"半失效会话只渲染编辑器壳但隐藏发布入口"
            # 这类静默掉登录翻成正确错误码(login_required/captcha/banned),别一律误报 platform_down。
            await self._guard_login_captcha_ban(page)
            raise PlatformDownError("发布按钮未出现")
        await self._dismiss_overlays(page)  # 清掉可能挡住发布按钮的引导/活动浮层
        if on_step is None:
            raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
        marked = await bk.eval_script(
            page, None, default=False, _func=_SUCCESS_SCOPE_JS, _arg=True
        )
        if marked is not True:
            raise PlatformDownError("无法建立简书本次成功提示基线，已阻止最终发布")
        await on_step("提交简书最终发布", "final_submit_started")
        # 主发布只允许向已标记的精确元素执行一次真实浏览器点击。
        # 超时也不能证明未送达，因此严禁换路径再点。
        bk.note_final_publish_click(page)
        try:
            await page.locator('[data-geo-publish="1"]').first.click(timeout=5000)
            bk.note_final_publish_click_completed(page)
        except Exception as exc:  # noqa: BLE001 点击是否送达不可证明
            raise UnknownError("简书最终发布点击结果无法确认，禁止再次点击") from exc

        # 点发布后弹窗:A) 发布选择(直接发布/定时发布) B) 未绑手机占位框。
        await asyncio.sleep(1.5)
        # 未绑手机/微信的账号点发布会弹门禁(简书规定公开发文须先绑手机+微信)→ AccountBanned。
        if await self._bind_phone_gate(page):
            raise AccountBannedError(
                "简书账号未绑定手机号/微信,需登录简书在「设置-账号绑定」补绑手机号+微信后才能公开发文"
            )
        # 「直接发布」是第二个不可逆动作：先定位，点击前同步落 continuation，
        # 然后只派发一次。任何点击异常都按 unknown 收敛。
        async def checkpoint_confirmation() -> None:
            await on_step("确认简书最终发布", "final_submit_continuation")
            bk.note_final_publish_click(page)

        confirmation_clicked = await self._click_by_texts(
            page,
            6.0,
            "直接发布",
            before_click=checkpoint_confirmation,
        )
        if confirmation_clicked:
            bk.note_final_publish_click_completed(page)
        await on_step("简书确认阶段结束", "final_submit_continuation_end")
        _log.info(
            "简书确认阶段结束，轮询发布结果(60s)",
            extra={"fields": {"confirmation": "clicked" if confirmation_clicked else "absent"}},
        )

        # 点发布后若弹「有图片未上传成功」只能收敛为 unknown。最终检查点之后
        # 不再点击任何“确定/确认”类控件，也不修改正文；这些宽泛控件可能实际是
        # 提交 continuation，且平台是否已接收第一次点击无法证明。
        await asyncio.sleep(1.5)
        if await self._image_upload_fail_gate(page):
            _log.warning("简书弹「有图片未上传成功」,最终提交已开始，禁止修改正文或再次点击")
            bk.reject_final_click_success()
            raise UnknownError(
                "简书最终提交后提示图片上传失败，已停止且不会重复点击；请登录平台人工核验"
            )

        # 轮询发布结果:简书发布后编辑器 URL 不跳,靠「发布成功」toast + 抓 /p/<slug> 链接。
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 60.0
        while True:
            if loop.time() >= deadline:
                # 超时前再看一眼是否其实成功了(toast 已过)。
                if await bk.has_element(page, "regex", "*", "发布成功|成功发布", 1.0):
                    fresh_receipt = await bk.eval_script(
                        page, None, default=False, _func=_SUCCESS_SCOPE_JS, _arg=False
                    )
                    if fresh_receipt:
                        self._submission_receipt = "scoped_success_ui"
                        return await self._article_url_from_current_receipt(page)
                    raise UnknownError(
                        "简书成功提示无法确认属于本次提交，禁止自动重试"
                    )
                # 页面正文可能包含整篇文章，禁止把 body.innerText 写日志或持久化错误详情。
                _log.warning("简书发布超时未见「发布成功」toast")
                raise UnknownError(
                    "简书发布后未检测到可核验的成功回执，请登录简书创作后台核对文章状态；禁止自动重试"
                )

            # 验证码冒出来(绝不模拟)。
            if await bk.has_element(page, "regex", "*", "安全验证|请完成验证|拖动滑块", 1.0):
                raise CaptchaError("发布前后出现验证码,需人工处理")
            # 被平台拒(风控/违规→封号语义;频控→限流)。
            if await bk.has_element(page, "regex", "*", "账号异常|账号违规|存在风险", 1.0):
                raise AccountBannedError("简书风控拦截")
            if await bk.has_element(page, "regex", "*", "操作过于频繁|请稍后再试", 1.0):
                raise RateLimitError("简书操作过于频繁(限流)")

            # 成功:出现「发布成功」toast → 从 DOM 抓 /p/<slug> 链接。
            if await bk.has_element(page, "regex", "*", "发布成功|成功发布", 1.0):
                fresh_receipt = await bk.eval_script(
                    page, None, default=False, _func=_SUCCESS_SCOPE_JS, _arg=False
                )
                if fresh_receipt:
                    self._submission_receipt = "scoped_success_ui"
                    return await self._article_url_from_current_receipt(page)
                raise UnknownError(
                    "简书成功提示无法确认属于本次提交，禁止自动重试"
                )
            await asyncio.sleep(1.0)

    async def _bind_phone_gate(self, page: "Page") -> bool:
        """判定「未绑手机」占位弹窗(同时出现「绑定手机」「手机号」文案)。"""
        body = await self._body_text(page, 5000)
        return "绑定手机" in body and "手机号" in body

    async def _image_upload_fail_gate(self, page: "Page") -> bool:
        """判定「有图片未上传成功,请删除或重新上传图片」拦截弹窗(可见态)。"""
        return bool(await bk.eval_script(
            page, None, default=False, _arg=None,
            _func=r"""()=>[...document.querySelectorAll('*')].some(e=>{const r=e.getBoundingClientRect();return r.width>2&&r.height>2&&/图片未上传成功|请删除或重新上传图片/.test((e.textContent||''))&&(e.textContent||'').length<120;})""",
        ))

    @staticmethod
    def _unique_article_url(hrefs: object) -> tuple[str, str]:
        """只在候选回执能收敛到一个稳定 slug 时返回公开链接。"""
        if not isinstance(hrefs, list):
            return "", ""
        slugs = {
            match.group(1)
            for href in hrefs
            if isinstance(href, str) and (match := _SLUG_RE.search(href))
        }
        if len(slugs) != 1:
            return "", ""
        slug = next(iter(slugs))
        return f"{_ARTICLE_URL_BASE}/p/{slug}", slug

    async def _article_url_from_current_receipt(self, page: "Page") -> tuple[str, str]:
        """读取本次成功回执；绝不扫描页面侧栏/历史文章的任意 ``/p/`` 链接。"""
        current_url = getattr(page, "url", "")
        if isinstance(current_url, str):
            direct_match = re.match(
                r"^https?://(?:www\.)?jianshu\.com/p/([A-Za-z0-9]+)(?:[/?#]|$)",
                current_url,
            )
            if direct_match:
                slug = direct_match.group(1)
                return f"{_ARTICLE_URL_BASE}/p/{slug}", slug

        hrefs = await bk.eval_script(
            page,
            None,
            default=[],
            _func=r"""() => {
                const visible = el => {
                    if (!el) return false;
                    const r = el.getBoundingClientRect();
                    const s = getComputedStyle(el);
                    return r.width > 1 && r.height > 1 && s.display !== 'none' &&
                        s.visibility !== 'hidden' && s.opacity !== '0';
                };
                const roots = [...document.querySelectorAll(
                    '[role="dialog"],[role="alert"],.toast,.message,.notification,' +
                    '[class*="Toast"],[class*="toast"],[class*="Message"],' +
                    '[class*="message"],[class*="Notification"],[class*="notification"]'
                )].filter(el => visible(el) && /发布成功|成功发布/.test(el.textContent || ''));
                return roots.flatMap(root => [...root.querySelectorAll('a[href*="/p/"]')]
                    .filter(visible).map(a => a.href || a.getAttribute('href') || ''));
            }""",
            _arg=None,
        )
        return self._unique_article_url(hrefs)

    async def _article_url_from_manage(
        self, page: "Page", title: str
    ) -> tuple[str, str]:
        """到内容管理页按本次标题和近期时间核验，歧义或无 ID 均失败关闭。"""
        try:
            await page.goto(self.home_url, wait_until="commit", timeout=25000)
            await asyncio.sleep(1.0)
            now = datetime.now()
            date_markers = [
                now.strftime("%Y-%m-%d"),
                now.strftime("%Y/%m/%d"),
                now.strftime("%m-%d"),
                now.strftime("%m/%d"),
            ]
            hrefs = await bk.eval_script(
                page,
                None,
                default=[],
                _func=r"""arg => {
                    const norm = s => (s || '').replace(/[\s​‌‍﻿]+/g, ' ').trim();
                    const recent = s => /刚刚|秒前|分钟前|今天/.test(s || '') ||
                        arg.dateMarkers.some(mark => (s || '').includes(mark));
                    const exact = [...document.querySelectorAll('a,h1,h2,h3,h4,div,span')]
                        .filter(el => norm(el.textContent) === norm(arg.title));
                    const rows = [];
                    for (const titleNode of exact) {
                        const row = titleNode.closest(
                            'li,article,[data-note-id],[data-article-id],' +
                            '[class*="note-item"],[class*="article-item"],[class*="list-item"]'
                        );
                        if (!row || !recent(row.textContent || '')) continue;
                        const links = [...row.querySelectorAll('a[href*="/p/"]')];
                        if (titleNode.matches('a[href*="/p/"]')) links.push(titleNode);
                        if (links.length) {
                            rows.push(...links.map(a => a.href || a.getAttribute('href') || ''));
                        }
                    }
                    return [...new Set(rows)];
                }""",
                _arg={"title": title, "dateMarkers": date_markers},
            )
        except Exception:  # noqa: BLE001 提交已开始，管理页核验失败只能交给上层收敛 unknown
            _log.exception("简书发布后内容管理页核验失败")
            return "", ""
        return self._unique_article_url(hrefs)

    async def _extract_article_url(
        self, page: "Page", title: str
    ) -> tuple[str, str]:
        """优先绑定明确回执，否则以管理页标题/时间/唯一 ID 交叉核验。"""
        receipt = await self._article_url_from_current_receipt(page)
        if receipt[0]:
            return receipt
        return await self._article_url_from_manage(page, title)




    async def _wait_new_auto_saved(
        self, page: "Page", baseline: int, timeout: float
    ) -> bool:
        """Require a saved transition newer than the current repair attempt."""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            state = await bk.eval_script(
                page,
                None,
                default={},
                _arg=None,
                _func=r"""()=>{const s=window.__geoJianshuDraftSignal||{};return {
                    revision:Number(s.revision||0),savedRevision:Number(s.savedRevision||0),
                    state:String(s.state||'none')};}""",
            )
            if isinstance(state, dict):
                if state.get("state") == "failed":
                    return False
                try:
                    if int(state.get("savedRevision") or 0) > int(baseline):
                        return True
                except (TypeError, ValueError):
                    pass
            await asyncio.sleep(0.3)
        return False

    async def _click_by_texts(
        self,
        page: "Page",
        timeout: float,
        *texts: str,
        before_click=None,
    ) -> bool:
        """在 timeout 内定位首个可见、文本前缀命中的最内层元素，然后只点击一次。

        命门:简书「直接发布」入口需 isTrusted 真实手势。一旦 click 开始，
        Playwright 超时也不能证明事件未送达，所以必须立即 unknown，不得再进入定位循环。
        部分账号没有确认弹窗；仅在从未找到可点击目标时返回 False，交给结果回执轮询。"""
        find_js = """(texts) => {
            document.querySelectorAll('[data-geo-click]').forEach(e=>e.removeAttribute('data-geo-click'));
            const all=[...document.querySelectorAll('button,[role="button"],a,span,div')];
            const matches=all.filter(b=>{
                if(b.offsetParent===null) return false;
                if(b.disabled||/\\bdisabled\\b/i.test(String(b.className))) return false;
                const t=(b.textContent||'').trim();
                return t && t.length<=12 && texts.some(x=>t.startsWith(x));
            });
            const leaf=matches.find(b=>!matches.some(o=>o!==b && b.contains(o)));
            const target=leaf||matches[0];
            if(!target) return false;
            target.setAttribute('data-geo-click','1');
            return true;
        }"""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            ok = await bk.eval_script(page, None, default=False, _func=find_js, _arg=list(texts))
            if ok:
                loc = page.locator('[data-geo-click="1"]')
                try:
                    count = await loc.count()
                except Exception:  # noqa: BLE001 尚未点击，可继续等重绘后的稳定节点
                    await asyncio.sleep(0.4)
                    continue
                if count > 0:
                    if before_click is not None:
                        await before_click()
                    try:
                        await loc.first.click(timeout=5000)
                    except Exception as exc:  # noqa: BLE001 点击是否送达不可证明
                        raise UnknownError(
                            "简书确认动作点击结果无法确认，禁止再次点击"
                        ) from exc
                    return True
            await asyncio.sleep(0.4)
        return False


# ── 纯逻辑辅助(单测覆盖,无浏览器依赖)──────────────────────────────────────


class _BodySegment:
    """正文里的一段:文本段(md 待转 HTML)或图片段(原始 URL)。"""

    __slots__ = ("is_image", "md", "img_url")

    def __init__(self, *, is_image: bool = False, md: str = "", img_url: str = "") -> None:
        self.is_image = is_image
        self.md = md
        self.img_url = img_url


def _split_body_segments(md: str) -> list[_BodySegment]:
    """Split parseable Markdown/HTML images from text in authoritative order."""
    segs: list[_BodySegment] = []
    last = 0
    for match in _IMAGE_TOKEN_RE.finditer(md or ""):
        if match.start() > last:
            segs.append(_BodySegment(md=(md or "")[last : match.start()]))
        segs.append(
            _BodySegment(
                is_image=True,
                img_url=str(match.group(1) or match.group(2) or ""),
            )
        )
        last = match.end()
    if last < len(md or ""):
        segs.append(_BodySegment(md=(md or "")[last:]))
    return segs


def _build_jianshu_html(md: str) -> str:
    """把 markdown 转成 Kalamu **粘贴会保留**的降级 HTML(命门:Kalamu 粘贴把 <h2>→<p>、
    <ul><li>→<p>,只留 <b>,故标题用加粗、列表用 `• ` 前缀呈现):
      - `#..###### 标题`  → <p><strong>标题</strong></p>
      - `- 项` / `* 项`   → <p>• 项</p>
      - `1. 项` / `1) 项` → <p>1. 项</p>
      - `> 引用`          → <blockquote><p>引用</p></blockquote>
      - fenced code       → <pre><code>...</code></pre>
      - `**加粗**`        → <strong>加粗</strong>(行内)
      - 其余             → <p>段落</p>
    全程 HTML 转义文本,绝不漏 ##/**/![ 字面。对齐 Go buildJianshuHTML。"""
    parts: list[str] = []
    lines = (md or "").split("\n")
    index = 0
    while index < len(lines):
        line = lines[index]
        t = line.strip()
        if _MD_FENCE_RE.match(t):
            code_lines: list[str] = []
            index += 1
            while index < len(lines) and not _MD_FENCE_RE.match(lines[index].strip()):
                code_lines.append(lines[index])
                index += 1
            parts.append("<pre><code>" + _escape_html("\n".join(code_lines)) + "</code></pre>")
            index += 1
            continue
        if t == "":
            index += 1
            continue
        m = _MD_HEADING_RE.match(t)
        if m:
            parts.append("<p><strong>" + _inline_bold_html(m.group(2)) + "</strong></p>")
            index += 1
            continue
        m = _MD_LIST_ITEM_RE.match(t)
        if m:
            parts.append("<p>• " + _inline_bold_html(m.group(1)) + "</p>")
            index += 1
            continue
        m = _MD_ORDERED_LIST_ITEM_RE.match(t)
        if m:
            parts.append(f"<p>{m.group(1)}. " + _inline_bold_html(m.group(2)) + "</p>")
            index += 1
            continue
        m = _MD_BLOCKQUOTE_RE.match(t)
        if m:
            parts.append("<blockquote><p>" + _inline_bold_html(m.group(1)) + "</p></blockquote>")
            index += 1
            continue
        parts.append("<p>" + _inline_bold_html(t) + "</p>")
        index += 1
    return "".join(parts)


def _build_expected_body_html(md: str) -> str:
    """生成与实际写入一致的无图片降级 HTML，供两次 DOM 回读门禁使用。"""
    return _build_degraded_body_from_stripped_markdown(
        bk.strip_leading_title(md or "")
    )


def _build_degraded_body_from_stripped_markdown(body: str) -> str:
    """Render authoritative body Markdown after its article title was removed."""
    parts: list[str] = []
    image_index = 0
    for segment in _split_body_segments(body):
        if segment.is_image:
            # Expected-only stable identity. Actual CDN identities are
            # normalized to this fingerprint only after exact ordered proof.
            parts.append(
                f'<img src="geo-jianshu-image://{image_index}" alt="image-{image_index}">'
            )
            image_index += 1
            continue
        clean = _strip_markdown_images(segment.md)
        rendered = _build_jianshu_html(clean)
        if rendered:
            parts.append(rendered)
    return "".join(parts)


def _summarize_jianshu_degraded_html(value: str) -> bk.StructureSummary:
    """将 Kalamu 的视觉列表段落映射回共享结构摘要的 list_item。"""
    normalized = html_lib.unescape(value or "")
    base = bk.summarize_html_structure(normalized)
    visual_list_items = len(_DEGRADED_LIST_BLOCK_RE.findall(normalized))
    return replace(base, list_item=max(base.list_item, visual_list_items))


def _jianshu_cdn_image_sequence(value: str) -> tuple[str, ...]:
    """Extract unique persisted Jianshu CDN image sources in DOM order."""
    sources = tuple(
        src.strip()
        for src in _HTML_IMG_RE.findall(value or "")
        if src.strip().startswith("http") and "jianshu.io" in src.lower()
    )
    if len(set(sources)) != len(sources):
        return ()
    return sources


def _inline_bold_html(s: str) -> str:
    """先 HTML 转义,再把 `**x**` 还原成 <strong>x</strong>(其余 markdown 标记当普通文本)。"""
    s = _escape_html(s)
    return _MD_BOLD_RE.sub(r"<strong>\1</strong>", s)


def _strip_markdown_images(content: str) -> str:
    """把 markdown ![alt](url) 和 html <img ...> 整段从正文里删掉(对齐 Go browserkit
    stripMarkdownImages)。独立成行的图已被 _split_body_segments 拆成图片段,这里只兜底剥行内图。"""
    if not content:
        return content
    out = _MD_IMAGE_RE.sub("", content)
    out = _HTML_IMG_RE.sub("", out)
    return out


def _resolve_inline_local(src: str, inline: dict[str, str]) -> str:
    """把正文里的 img src 映射到本地文件:先精确匹配 inline 的 key,再按文件名匹配
    (content 里多为 /uploads 相对路径,inline key 可能是绝对 URL)。对齐 Go resolveInlineLocal。"""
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
    """取 URL 的文件名部分:先截掉 ?# 查询/锚点,再取最后一个 / 之后(对齐 Go baseName,仅按 /)。"""
    for i, ch in enumerate(u):
        if ch in "?#":
            u = u[:i]
            break
    idx = u.rfind("/")
    if idx >= 0:
        u = u[idx + 1:]
    return u


def _escape_html(s: str) -> str:
    """极简转义,防文本里的 < & " ' 破坏 paste 的 HTML 字符串(对齐 Go escapeHTML,顺序一致)。"""
    return (
        s.replace("&", "&amp;")
        .replace("<", "&lt;")
        .replace(">", "&gt;")
        .replace('"', "&quot;")
        .replace("'", "&#39;")
    )


def _new() -> JianshuPublisher:
    return JianshuPublisher()


# 模块底部自注册(被 registry.autodiscover() import 时触发)。
registry.register(CODE, _new)
