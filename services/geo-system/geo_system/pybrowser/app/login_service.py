"""可复用交互式登录服务(有状态:Python 持 page 句柄)。

逐字搬 Go selfmedia/login.go 的 4 阶段状态机(复用 phase 列):
  interactive_login → probing → captcha_pending → finalizing

Python 是纯执行器(无 DB 无计费):调用方创建会话后开浏览器,viewer 或桌面有头窗口让用户自助
登录,collect 抓全量登录态(cookies + localStorage + sessionStorage)回 Go 落 platform_accounts。

命门(对齐 Go login.go 注释):
  - page 必须在 Navigate 之前就注册进 viewer 注册表(先暴露 about:blank),否则 viewer WS 早连
    取到 None → 前端无限重连黑屏;Navigate 慢/失败都不阻断,不当登录失败。
  - 用负数 pseudo accountID(= -sessID)隔离登录浏览器上下文,避免与真实账号/其它会话串 cookie。
  - 登录 context 走 no_viewport(pool.acquire no_viewport=True):页面直接用真实窗口
    (--window-size=1280,1000),screencast 合成面≈907≥800,人机验证确认键完整进帧(不下 device-metrics)。
  - cookie 收尾门槛:RequiredCookieNames 必须全齐才算可落库(防残缺登录态)。
"""

from __future__ import annotations

import asyncio
import json
import math
import time
import uuid
from dataclasses import dataclass, field
from datetime import datetime, timezone
from enum import Enum
from typing import TYPE_CHECKING, Any
from urllib.parse import urlsplit

from .logging import get_logger
from .baijia_subject import BaijiaSubjectObserver, unique_baijiahao_editor_page
from .prober.common import _canonical_http_origin
from .schemas import CookieBundle
from .toutiao_subject import read_toutiao_editor_subject, read_toutiao_subject
from .zhihu_subject import read_zhihu_subject

if TYPE_CHECKING:
    from playwright.async_api import Page

    from .pool import BrowserPool, Lease

_log = get_logger("login")

# 交互式登录给 15min(用户找手机/收验证码/扫码),对齐 Go loginSessionTTL。
LOGIN_SESSION_TTL_S = 15 * 60
AUTHENTICATED_OPEN_TTL_S = 30 * 60
_OPEN_PAGE_TIMEOUT_S = 20
_OPEN_RESTORE_TIMEOUT_S = 20
_OPEN_WINDOW_TIMEOUT_S = 12
_OPEN_STORAGE_TIMEOUT_S = 15

# metric 登录:detect 连续这么多次稳定为真才算登录(过滤登录页加载早期的渲染竞态误判)。
# 采样只由后台 worker 推进；HTTP/stdio status 轮询是纯读取，不能人为缩短稳定窗口。
_STABLE_LOGIN_NEEDED = 3
_METRIC_LOGIN_SETTLE_S = 1.5
_METRIC_LOGIN_SAMPLE_INTERVAL_S = 1.5
_DESKTOP_MAX_COOKIES = 500
_DESKTOP_MAX_ORIGINS = 24
_DESKTOP_MAX_STORAGE_ENTRIES = 5000
_DESKTOP_MAX_FIELD_BYTES = 1 << 20
_DESKTOP_MAX_STORAGE_BYTES = 1 << 20
_DESKTOP_MAX_BUNDLE_BYTES = 2 << 20
_DESKTOP_STORAGE_COMPACT_TARGET_BYTES = 768 << 10

# The server's older Sohu manifest only recognizes /mpfe/v4/. After passport
# login Sohu can instead land on /home, its creator center. This narrow desktop
# fallback reads only page structure; credential collection and local validation
# remain unchanged. Keep this in the packaged sidecar so desktop login works
# without a server deployment.
_SOHU_CREATOR_HOME_JS = r"""() => {
    if (location.hostname !== 'mp.sohu.com' || location.pathname !== '/home') return false;
    const body = document.body;
    if (!body) return false;
    const text = String(body.innerText || '').replace(/\s+/g, '');
    if (!text.includes('我的内容') || !text.includes('发布内容')) return false;
    const width = window.innerWidth || document.documentElement.clientWidth || 0;
    const visible = (node) => {
        if (!node) return false;
        const rect = node.getBoundingClientRect();
        const style = getComputedStyle(node);
        return rect.width > 0 && rect.height > 0 && style.display !== 'none' &&
            style.visibility !== 'hidden' && Number(style.opacity || 1) > 0;
    };
    return Array.from(document.images || []).some((image) => {
        if (!visible(image)) return false;
        const rect = image.getBoundingClientRect();
        if (rect.top < 0 || rect.top > 140 || rect.left < width * 0.55 ||
            rect.width < 16 || rect.width > 100) return false;
        let parent = image.parentElement;
        for (let level = 0; parent && level < 4; level++, parent = parent.parentElement) {
            if (!visible(parent)) continue;
            const name = String(parent.innerText || '').replace(/\s+/g, '').trim();
            if (name.length >= 2 && name.length <= 40 &&
                !/登录|注册|搜狐号|消息|申请认证/.test(name)) return true;
        }
        return false;
    });
}"""

# Sohu's normal post-login landing page is the public-looking feed at `/`.
# Its authenticated account card has account-switching and creator controls;
# the anonymous feed does not.  Do not treat the URL alone as login evidence.
_SOHU_ACCOUNT_FEED_JS = r"""() => {
    if (location.hostname !== 'mp.sohu.com' || location.pathname !== '/') return false;
    const width = window.innerWidth || document.documentElement.clientWidth || 0;
    if (!width) return false;
    const visible = (node) => {
        const rect = node.getBoundingClientRect();
        const style = getComputedStyle(node);
        return rect.width > 0 && rect.height > 0 && style.display !== 'none' &&
            style.visibility !== 'hidden' && Number(style.opacity || 1) > 0;
    };
    return Array.from(document.querySelectorAll('div,section,aside')).some((node) => {
        if (!visible(node)) return false;
        const rect = node.getBoundingClientRect();
        if (rect.left < width * 0.35 || rect.top < 0 || rect.top > 650 ||
            rect.width < 100 || rect.width > Math.min(900, width * 0.8) ||
            rect.height < 60 || rect.height > 900) return false;
        const text = String(node.innerText || '').replace(/\s+/g, '');
        if (text.length > 3000) return false;
        const creatorControls = ['发布内容', '任务中心', '创作中心']
            .every((part) => text.includes(part));
        // The account switcher can be hover-only on Sohu's default feed. New
        // accounts show "-文章 | -阅读" until counters load, rather than digits.
        // Require both metrics in the same visible card; the three controls
        // alone are not proof of login.
        const articles = /(?:[-—–]|\d+(?:\.\d+)?(?:万|亿)?)(?:篇)?文章/.test(text);
        const reads = /(?:[-—–]|\d+(?:\.\d+)?(?:万|亿)?)阅读/.test(text);
        const accountEvidence = text.includes('切换账号') ||
            (articles && reads);
        return creatorControls && accountEvidence;
    });
}"""

_SOHU_FEED_DIAG_JS = r"""() => {
    if (location.hostname !== 'mp.sohu.com' || location.pathname !== '/') return null;
    const text = String(document.body?.innerText || '').replace(/\s+/g, '');
    return {
        switch: text.includes('切换账号'),
        publish: text.includes('发布内容'),
        task: text.includes('任务中心'),
        creator: text.includes('创作中心'),
        articles: /(?:[-—–]|\d+(?:\.\d+)?(?:万|亿)?)(?:篇)?文章/.test(text),
        reads: /(?:[-—–]|\d+(?:\.\d+)?(?:万|亿)?)阅读/.test(text),
    };
}"""

# Storage keys are never logged: both names and values can contain credentials.
# Credential-looking entries always win over cache-looking entries (for example,
# ``session_history`` is retained).  The cloud read-only probe remains the final
# correctness gate for any bundle whose non-credential storage was compacted.
_DESKTOP_CREDENTIAL_KEY_MARKERS = (
    "auth",
    "token",
    "session",
    "jwt",
    "login",
    "credential",
    "account",
    "user",
    "uid",
    "refresh",
    "sso",
    "passport",
    "identity",
    "oauth",
    "csrf",
    "ticket",
)
_DESKTOP_CACHE_KEY_MARKERS = (
    "cache",
    "history",
    "draft",
    "conversation",
    "message",
    "telemetry",
    "analytics",
    "recent",
    "search",
    "feed",
    "model",
    "preference",
    "setting",
    "redux",
    "zustand",
    "chat",
    "thread",
)

# 这些平台的首页导航会破坏用户刚完成的登录落地页。淘江湖根路径在部分已登录账号上会
# 渲染 Not Found；账号名抓不到时宁可沿用平台默认名，也不能为一个展示字段改坏当前页面。
_SKIP_ACCOUNT_NAME_HOME_RETRY = {"taojianghu"}


class LoginPhase(str, Enum):
    INTERACTIVE_LOGIN = "interactive_login"
    PROBING = "probing"
    CAPTCHA_PENDING = "captcha_pending"
    FINALIZING = "finalizing"


class LoginStatus(str, Enum):
    WAITING = "waiting"
    SUCCESS = "success"
    FAILED = "failed"
    EXPIRED = "expired"
    CANCELLED = "cancelled"


# ── 与传输无关的请求/响应契约 ────────────────────────────────────────────────
@dataclass
class LoginOpenParams:
    # Go 的 DB 会话行 id(字符串化);缺省时 Python 生成一个(开发兜底)。
    platform_code: str
    login_url: str
    # Explicit desktop account kind. Legacy HTTP callers may omit it; their
    # nonempty rule still identifies a metric login as before.
    kind: str = ""
    session_id: str = ""
    home_url: str = ""
    # 登录态判定 cookie:出现任意一个非空即视为已登录(对齐 Spec.AuthCookieNames)。
    auth_cookie_names: list[str] = field(default_factory=list)
    # 每组至少命中一个非空 cookie；用于 cookie 名随登录链路变化的平台。
    auth_cookie_groups: list[list[str]] = field(default_factory=list)
    # 落库门槛 cookie:collect 时必须全齐(对齐 Spec.RequiredCookieNames)。
    required_cookie_names: list[str] = field(default_factory=list)
    proxy_url: str = ""
    # 隔离用 pseudo accountID;0 时由 session_id 派生 -sessID(对齐 Go)。
    account_id: int = 0
    # ── 登录规则；metric 使用完整 DSL，自媒体仅使用只读登录判定 ────────────────
    # rule:整条 metric_rules DSL(input/logged_in 选择器等),kind=metric 时:
    # 登录态靠连续稳定的 selector + 严格可编辑 composer 被动检测,绝不发送消息。
    rule: dict = field(default_factory=dict)
    # 仅为兼容现有 HTTP/Go 契约保留;metric 登录流程不读取或发送它。
    probe_question: str = ""
    # 指纹稳定种子。缺省沿用 account_id；桌面新账号由云端会话预先生成稳定值。
    fingerprint_seed: int = 0
    # desktop-login-v1 manifest 约束；HTTP 旧调用方省略时保持原收集范围。
    allowed_origins: list[str] = field(default_factory=list)
    bundle_schema_version: int = 2
    rule_version: str = ""
    collect_platform_subject: bool = False
    # Desktop-only authenticated open. The bundle is kept in memory only until it
    # has been installed into the newly-created ephemeral BrowserContext.
    initial_bundle: CookieBundle | None = None


@dataclass
class LoginStatusResult:
    session_id: str
    status: LoginStatus
    phase: LoginPhase
    logged_in: bool = False
    manual_confirm: bool = False
    page_ready: bool = False
    note: str = ""
    authenticated_open: bool = False


@dataclass
class CollectResult:
    session_id: str
    complete: bool  # RequiredCookieNames 是否全齐
    missing: list[str] = field(default_factory=list)
    bundle: CookieBundle = field(default_factory=CookieBundle)
    account_name: str = ""  # 抓到的平台账号显示名(metric 登录;空=没抓到,Go 回落占位名)
    platform_subject: str = ""  # Stable ID for desktop and opted-in cloud login.
    logged_in: bool = False
    checked_at: datetime | None = None


# ── 会话对象 + 进程级注册表 ────────────────────────────────────────────────────
@dataclass
class LoginSession:
    session_id: str
    req: Any
    account_id: int
    fingerprint_seed: int = 0
    status: LoginStatus = LoginStatus.WAITING
    phase: LoginPhase = LoginPhase.INTERACTIVE_LOGIN
    manual_confirm: bool = False
    note: str = ""
    page: "Page | None" = None
    lease: "Lease | None" = None
    created_ts: float = field(default_factory=time.monotonic)
    opener_task: asyncio.Task | None = None
    ttl_task: asyncio.Task | None = None
    metric_task: asyncio.Task | None = None
    _released: bool = False
    # ── metric 登录专用状态 ───────────────────────────────────────────────────
    rule: object = None  # 解析后的 prober.Rule；自媒体也可提供只读登录规则
    api_bodies: list = field(default_factory=list)  # 被动捕获的 profile API 响应(account_name_api 抓昵称用)
    # 兼容既有 status 契约的完成标记；metric 登录现只做被动登录/editor 检测。
    probe_done: bool = False
    # 兼容既有登录状态/动作契约；被动 metric 登录不再主动触发此阶段。
    captcha_pending: bool = False
    captcha_solved: bool = False
    pool: "BrowserPool | None" = None
    enable_viewer: bool = True
    allow_probe: bool = True
    discard_on_release: bool = False
    require_manual_confirm: bool = False
    stable_login_detection: bool = False
    login_detection_streak: int = 0
    login_detection_started_at: float = 0.0
    authenticated_open: bool = False
    authenticated_storage_script: str = ""
    watched_page_ids: set[int] = field(default_factory=set)
    jianshu_diagnostic: tuple[str, str] | None = None
    baijia_subject_observer: BaijiaSubjectObserver | None = None
    capture_baijia_subject: bool = False

    def is_metric(self) -> bool:
        kind = getattr(self.req, "kind", "")
        if kind == "selfmedia":
            return False
        if kind == "metric":
            return True
        return self.rule is not None

    def page_ready(self) -> bool:
        return self.page is not None and not self.page.is_closed()


def _pseudo_account_id(session_id: str, override: int) -> int:
    """隔离登录上下文用的负数 pseudo accountID(-sessID),对齐 Go 用 -sessID。"""
    if override:
        return override
    try:
        return -abs(int(session_id))
    except ValueError:
        return -((abs(hash(session_id)) % (10**9)) + 1)


class LoginServiceError(RuntimeError):
    """传输无关业务错误；HTTP/stdio 适配器各自映射。"""

    def __init__(self, status_code: int, detail: str) -> None:
        super().__init__(detail)
        self.status_code = status_code
        self.detail = detail


class LoginService:
    """登录会话内核。无 FastAPI、无 HTTP、无 DB。"""

    def __init__(
        self,
        pool: "BrowserPool | None" = None,
        *,
        enable_viewer: bool = True,
        allow_probe: bool = True,
        discard_on_release: bool = False,
        require_manual_confirm: bool = False,
        stable_login_detection: bool = False,
        collect_account_name: bool = True,
        collect_platform_subject: bool = False,
        max_sessions: int = 0,
        session_ttl_s: int = LOGIN_SESSION_TTL_S,
        bundle_collector=None,
    ) -> None:
        self.pool = pool
        self.enable_viewer = enable_viewer
        self.allow_probe = allow_probe
        self.discard_on_release = discard_on_release
        self.require_manual_confirm = require_manual_confirm
        self.stable_login_detection = stable_login_detection
        self.collect_account_name = collect_account_name
        self.collect_platform_subject = collect_platform_subject
        self.max_sessions = max_sessions
        self.session_ttl_s = session_ttl_s
        self.bundle_collector = bundle_collector or _collect_bundle
        self.sessions: dict[str, LoginSession] = {}

    async def open(self, body: LoginOpenParams | Any) -> LoginStatusResult:
        pool = self.pool
        if pool is None or not getattr(pool, "available", False):
            raise LoginServiceError(503, "浏览器环境未就绪,请稍后重试")
        if int(getattr(body, "bundle_schema_version", 2)) != 2:
            raise LoginServiceError(400, "仅支持 Bundle schema v2")
        allowed_origins = list(getattr(body, "allowed_origins", []) or [])
        if any(_canonical_origin(origin) is None for origin in allowed_origins):
            raise LoginServiceError(400, "allowedOrigins 包含无效 origin")
        initial_bundle = getattr(body, "initial_bundle", None)
        authenticated_open = initial_bundle is not None
        if authenticated_open:
            if not allowed_origins:
                raise LoginServiceError(400, "authenticated open 必须提供 allowedOrigins")
            _validate_authenticated_open(body, initial_bundle)

        # A user can close the real Chrome window directly. The page-close/TTL
        # path releases the isolated browser context, but it cannot remove the
        # owning entry from this service's dictionary. Reap only sessions that
        # are already released or have reached a resource-free terminal state
        # before enforcing the one-session desktop limit. An actually live page
        # remains protected by max_sessions.
        await self._reap_inactive_sessions()
        if self.max_sessions > 0 and len(self.sessions) >= self.max_sessions:
            raise LoginServiceError(409, "已有登录会话进行中")
        sid = body.session_id or uuid.uuid4().hex
        if sid in self.sessions:
            raise LoginServiceError(409, "会话已存在")
        fp_seed = int(getattr(body, "fingerprint_seed", 0) or 0)
        # 隔离用 account_id 恒优先走负数会话 ID(防同账号重登并发/残留 context 串 cookie),
        # 设备指纹则独立由 fingerprint_seed 决定(保证登录与后续 Ask 100% 同设备指纹)。
        sess = LoginSession(
            session_id=sid,
            req=body,
            account_id=_pseudo_account_id(sid, body.account_id),
            fingerprint_seed=fp_seed,
            pool=pool,
            enable_viewer=self.enable_viewer,
            allow_probe=self.allow_probe,
            discard_on_release=self.discard_on_release,
            require_manual_confirm=self.require_manual_confirm,
            stable_login_detection=self.stable_login_detection,
            authenticated_open=authenticated_open,
            capture_baijia_subject=(
                body.platform_code == "baijiahao"
                and (self.collect_platform_subject
                     or bool(getattr(body, "collect_platform_subject", False)))
            ),
        )
        if body.rule:
            from .prober import parse_rule

            try:
                sess.rule = parse_rule(body.rule)
            except Exception as exc:  # noqa: BLE001
                _log.warning("login rule 解析失败,回落非 metric", extra={"fields": {"session": sid, "err": str(exc)}})
                sess.rule = None
        self.sessions[sid] = sess
        sess.opener_task = asyncio.create_task(_run_opener(pool, sess), name=f"login-open-{sid}")
        ttl_s = AUTHENTICATED_OPEN_TTL_S if authenticated_open else self.session_ttl_s
        sess.ttl_task = asyncio.create_task(_ttl_guard(sess, ttl_s), name=f"login-ttl-{sid}")
        return _status_of(sess, logged_in=False)

    async def status(self, session_id: str) -> LoginStatusResult:
        sess = self._required(session_id)
        logged_in = await _detect_logged_in(sess)
        await _probe_jianshu_login_diagnostic(sess)
        return _status_of(sess, logged_in=logged_in)

    async def confirm(self, session_id: str) -> LoginStatusResult:
        sess = self._required(session_id)
        if sess.status != LoginStatus.WAITING:
            raise LoginServiceError(400, "当前会话不在可操作阶段")
        sess.manual_confirm = True
        logged_in = await _detect_logged_in(sess)
        await _probe_jianshu_login_diagnostic(sess)
        return _status_of(sess, logged_in=logged_in)

    async def captcha_solved(self, session_id: str) -> LoginStatusResult:
        sess = self._required(session_id)
        if sess.is_metric():
            sess.captcha_solved = True
        elif sess.phase == LoginPhase.CAPTCHA_PENDING:
            sess.phase = LoginPhase.PROBING
        return _status_of(sess, logged_in=await _detect_logged_in(sess))

    async def collect(self, session_id: str) -> CollectResult:
        sess = self._required(session_id)
        if not sess.page_ready():
            raise LoginServiceError(409, "登录页准备中,请稍候")
        sohu_subject_requested = sess.req.platform_code == "sohu" and (
            self.collect_platform_subject
            or bool(getattr(sess.req, "collect_platform_subject", False))
        )
        toutiao_subject_requested = sess.req.platform_code == "toutiao" and (
            self.collect_platform_subject
            or bool(getattr(sess.req, "collect_platform_subject", False))
        )
        baijia_subject_requested = sess.capture_baijia_subject
        if baijia_subject_requested:
            editor_page = unique_baijiahao_editor_page(sess.page)
            if editor_page is not None and editor_page is not sess.page:
                sess.page = editor_page
                _watch_page_close(sess, editor_page)
        if sohu_subject_requested:
            from .sohu_subject import unique_sohu_editor_page

            editor_page = unique_sohu_editor_page(sess.page)
            if editor_page is not None and editor_page is not sess.page:
                sess.page = editor_page
                _watch_page_close(sess, editor_page)
        # Validate the selected local Chrome page before collecting credentials.
        if sess.stable_login_detection and not await _await_authenticated_login(sess):
            sess.phase = LoginPhase.INTERACTIVE_LOGIN
            return CollectResult(session_id, False, ["logged_in"], CookieBundle(), "")
        sess.phase = LoginPhase.FINALIZING
        bundle = await self.bundle_collector(sess.page, sess.req.home_url)
        _finalize_bundle_v2(sess, bundle)
        if getattr(sess.req, "allowed_origins", None):
            _compact_desktop_storage(
                bundle,
                platform_code=str(getattr(sess.req, "platform_code", "") or ""),
            )
            _validate_desktop_bundle_limits(bundle)
        missing = _missing_cookies(bundle, sess.req.required_cookie_names)
        # Manual confirmation only means the user believes the interactive flow is
        # finished; it must not turn anonymous/bootstrap cookies into a complete
        # desktop credential. When a desktop manifest provides auth cookie names,
        # require at least one of them (OR semantics). Storage-only manifests leave
        # auth_cookie_names empty and continue to complete from storage credentials.
        if getattr(sess.req, "allowed_origins", None):
            auth_missing = _missing_any_cookie(bundle, sess.req.auth_cookie_names)
            missing.extend(name for name in auth_missing if name not in missing)
            group_missing = _missing_cookie_groups(
                bundle, list(getattr(sess.req, "auth_cookie_groups", []) or [])
            )
            missing.extend(name for name in group_missing if name not in missing)
        if _is_desktop_jianshu(sess):
            auth_present = any(
                cookie.name == "remember_user_token" and bool(cookie.value.strip())
                for cookie in bundle.cookies
            )
            _record_jianshu_login_diagnostic(
                sess, _jianshu_login_page(sess),
                "present" if auth_present else "absent", stage="collect",
            )
        if missing:
            sess.phase = LoginPhase.INTERACTIVE_LOGIN
            return CollectResult(session_id, False, missing, bundle, "")
        complete = _bundle_has_credentials(bundle)
        if not complete:
            sess.phase = LoginPhase.INTERACTIVE_LOGIN
            return CollectResult(session_id, False, missing, bundle, "")
        # Account-name discovery is optional metadata.  It may click user menus or
        # navigate to a platform home page, which is useful for the cloud viewer but
        # unsafe in the desktop credential hand-off: some sites tear down the login
        # target after those interactions.  DesktopRPC therefore disables it and
        # returns the already-collected credentials without touching the page again.
        # The generic nickname probe may navigate away from Sohu's editor.
        # Read the stable editor identity first and reuse its verified name.
        account_name = (
            await _extract_account_name(sess)
            if self.collect_account_name
            and not sohu_subject_requested and not baijia_subject_requested
            and not toutiao_subject_requested else ""
        )
        platform_subject = ""
        collect_subject = (
            self.collect_platform_subject or sohu_subject_requested
            or toutiao_subject_requested
            or baijia_subject_requested
        )
        if collect_subject:
            if sess.req.platform_code == "zhihu":
                platform_subject = await read_zhihu_subject(sess.page)
            elif sess.req.platform_code == "toutiao":
                platform_subject = await read_toutiao_subject(sess.page)
                if not platform_subject:
                    platform_subject = await read_toutiao_editor_subject(sess.page)
            elif sess.req.platform_code == "sohu":
                from .sohu_subject import read_sohu_editor_subject

                platform_subject, target_name = await read_sohu_editor_subject(sess.page, bundle)
                if platform_subject:
                    bundle.extra["sohu_target_account_name"] = target_name
                    # Observe the platform account chooser in a separate tab;
                    # never infer a matrix child ID from its display name.
                    from .sohu_child_binding import read_sohu_child_id
                    child_id = await read_sohu_child_id(
                        sess.page, bundle.sessionStorage.get("currentAccount", ""), target_name)
                    if child_id:
                        bundle.extra["sohu_target_account_id"] = child_id
                    account_name = target_name
            elif sess.req.platform_code == "baijiahao":
                observer = sess.baijia_subject_observer
                platform_subject, account_name = (
                    await observer.result(sess.page) if observer is not None else ("", "")
                )
        if sess.stable_login_detection and not await _detect_logged_in(sess):
            sess.phase = LoginPhase.INTERACTIVE_LOGIN
            return CollectResult(session_id, False, ["logged_in_changed"], bundle, "")
        if baijia_subject_requested and not platform_subject:
            # Cookies alone do not identify the author selected in the editor.
            # Keep this session usable until the authenticated author is proven.
            sess.phase = LoginPhase.INTERACTIVE_LOGIN
            sess.note = "百家号编辑页账号身份待确认"
            return CollectResult(
                session_id=session_id, complete=False,
                missing=["platform_subject"], bundle=bundle, logged_in=True,
            )
        checked_at = datetime.now(timezone.utc)
        if baijia_subject_requested:
            sess.note = ""
        sess.status = LoginStatus.SUCCESS
        return CollectResult(
            session_id=session_id,
            complete=True,
            missing=missing,
            bundle=bundle,
            account_name=account_name,
            platform_subject=platform_subject,
            logged_in=True,
            checked_at=checked_at,
        )

    async def close(self, session_id: str) -> dict[str, bool]:
        sess = self.sessions.get(session_id)
        if sess is None:
            return {"ok": True}
        if sess.status == LoginStatus.WAITING:
            sess.status = LoginStatus.CANCELLED
        await _release(sess)
        self.sessions.pop(session_id, None)
        return {"ok": True}

    async def shutdown(self) -> None:
        for session_id in list(self.sessions):
            await self.close(session_id)

    async def _reap_inactive_sessions(self) -> None:
        terminal = {
            LoginStatus.FAILED,
            LoginStatus.EXPIRED,
            LoginStatus.CANCELLED,
        }
        for session_id, sess in list(self.sessions.items()):
            if not sess._released and not (
                sess.status in terminal and not sess.page_ready()
            ):
                continue
            await _release(sess)
            self.sessions.pop(session_id, None)

    def _required(self, session_id: str) -> LoginSession:
        sess = self.sessions.get(session_id)
        if sess is None:
            raise LoginServiceError(404, "会话不存在")
        return sess


async def _extract_account_name(sess: LoginSession) -> str:
    """登录完成后抓账号名；失败不影响凭据收集。"""
    account_name = ""
    try:
        from .prober import common

        if sess.is_metric() and sess.rule is not None:
            account_name = await common.extract_account_name(sess.page, sess.rule, sess.api_bodies)
        else:
            account_name = await common.extract_account_name_generic(
                sess.page, platform_code=sess.req.platform_code
            )
            if not account_name and _should_retry_account_name_on_home(sess):
                try:
                    await asyncio.wait_for(sess.page.goto(sess.req.home_url, wait_until="commit"), timeout=15)
                    try:
                        await asyncio.wait_for(sess.page.wait_for_load_state("load"), timeout=8)
                    except Exception:  # noqa: BLE001
                        pass
                    await asyncio.sleep(2.0)
                    account_name = await common.extract_account_name_generic(
                        sess.page, platform_code=sess.req.platform_code
                    )
                except Exception as exc:  # noqa: BLE001
                    _log.debug("retry account name on home failed", extra={"fields": {"session": sess.session_id, "err": str(exc)}})
    except Exception as exc:  # noqa: BLE001
        _log.debug("extract account name failed", extra={"fields": {"session": sess.session_id, "err": str(exc)}})
    return account_name


def _should_retry_account_name_on_home(sess: LoginSession) -> bool:
    platform_code = (getattr(sess.req, "platform_code", "") or "").strip().lower()
    home_url = (getattr(sess.req, "home_url", "") or "").strip()
    return bool(home_url) and platform_code not in _SKIP_ACCOUNT_NAME_HOME_RETRY


def _validate_authenticated_open(body: LoginOpenParams | Any, bundle: CookieBundle) -> None:
    """Validate a server-stored bundle before any credential reaches Chrome.

    Unlike collection, authenticated open rejects out-of-manifest material rather
    than silently filtering it. A server/client contract error must never make the
    desktop helper install credentials for a different origin.
    """
    if not isinstance(bundle, CookieBundle) or bundle.schemaVersion != 2:
        raise LoginServiceError(400, "authenticated open 仅支持 Bundle schema v2")
    _validate_desktop_bundle_limits(bundle)
    if not (
        bundle.cookies
        or bundle.localStorage
        or bundle.sessionStorage
        or any(item.localStorage or item.sessionStorage for item in bundle.origins)
    ):
        raise LoginServiceError(400, "authenticated open 缺少可用登录态")

    allowed = set(_canonical_origins(list(getattr(body, "allowed_origins", []) or [])))
    home_origin = _url_origin(getattr(body, "home_url", ""))
    if home_origin is None or home_origin not in allowed:
        raise LoginServiceError(400, "homeUrl 不在 allowedOrigins 内")

    primary = _canonical_origin(bundle.primaryOrigin) if bundle.primaryOrigin else home_origin
    if primary is None or primary not in allowed:
        raise LoginServiceError(400, "Bundle primaryOrigin 不在 allowedOrigins 内")
    allowed_hosts = {_origin_host(origin) for origin in allowed}
    for item in bundle.origins:
        origin = _canonical_origin(item.origin)
        if origin is None or origin not in allowed:
            raise LoginServiceError(400, "Bundle storage origin 不在 allowedOrigins 内")
    for cookie in bundle.cookies:
        domain = (cookie.domain or _origin_host(primary)).strip().lower().rstrip(".")
        validation_domain = domain.lstrip(".")
        cookie_fields = (cookie.name, cookie.value, cookie.domain, cookie.path)
        if (
            not cookie.name.strip()
            or not validation_domain
            or any(mark in value for value in cookie_fields for mark in ("\r", "\n", "\x00"))
            or not _cookie_host_allowed(validation_domain, allowed_hosts)
            or not _partition_key_allowed(cookie.partitionKey, allowed)
            or (cookie.expires is not None and not math.isfinite(float(cookie.expires)))
        ):
            raise LoginServiceError(400, "Bundle cookie 不在 allowedOrigins 内")
        if cookie.sameSite.strip().lower() not in ("", "lax", "strict", "none"):
            raise LoginServiceError(400, "Bundle cookie sameSite 无效")


async def _install_authenticated_bundle(sess: LoginSession, lease: "Lease") -> None:
    """Install cookies and prepare one-shot per-origin Web Storage injection."""
    bundle = getattr(sess.req, "initial_bundle", None)
    if not isinstance(bundle, CookieBundle):
        raise LoginServiceError(400, "authenticated open 缺少 Bundle")
    allowed = set(_canonical_origins(list(getattr(sess.req, "allowed_origins", []) or [])))
    home_origin = _url_origin(getattr(sess.req, "home_url", ""))
    primary = _canonical_origin(bundle.primaryOrigin) if bundle.primaryOrigin else home_origin
    if primary is None or primary not in allowed:
        raise LoginServiceError(400, "Bundle primaryOrigin 无效")

    cookies = [_cookie_for_playwright(cookie, primary, allowed) for cookie in bundle.cookies]
    await lease.context.apply_cookies(cookies)

    storage: dict[str, dict[str, dict[str, str]]] = {}
    for item in bundle.origins:
        origin = _canonical_origin(item.origin)
        if origin is None or origin not in allowed:
            continue  # validation already rejected this; defensive only
        storage[origin] = {
            "local": dict(item.localStorage),
            "session": dict(item.sessionStorage),
        }
    if bundle.localStorage or bundle.sessionStorage:
        target = storage.setdefault(primary, {"local": {}, "session": {}})
        # Origin-specific v2 entries are authoritative; root fields only fill the
        # v1-compatible mirror when the stored record has not populated origins.
        for key, value in bundle.localStorage.items():
            target["local"].setdefault(key, value)
        for key, value in bundle.sessionStorage.items():
            target["session"].setdefault(key, value)
    sess.authenticated_storage_script = _storage_seed_script(storage)

    # Drop the Python-side credential object as soon as it has crossed into the
    # isolated context. The page/context remains the sole live copy until collect.
    sess.req.initial_bundle = None


def _cookie_for_playwright(
    cookie: Any, primary_origin: str, allowed_origins: set[str]
) -> dict[str, Any]:
    domain = (cookie.domain or _origin_host(primary_origin)).strip().lower().rstrip(".")
    if cookie.domain and cookie.domain.strip().startswith("."):
        domain = "." + domain.lstrip(".")
    out: dict[str, Any] = {
        "name": cookie.name.strip(),
        "value": cookie.value,
        "domain": domain,
        "path": cookie.path or "/",
        "secure": bool(cookie.secure),
        "httpOnly": bool(cookie.httpOnly),
    }
    if cookie.expires is not None and float(cookie.expires) > 0:
        out["expires"] = float(cookie.expires)
    same_site = cookie.sameSite.strip().lower()
    if same_site:
        out["sameSite"] = {"lax": "Lax", "strict": "Strict", "none": "None"}[same_site]
    partition_key = _normalized_partition_key(cookie.partitionKey, allowed_origins)
    if partition_key:
        out["partitionKey"] = partition_key
    return out


def _storage_seed_script(storage: dict[str, dict[str, dict[str, str]]]) -> str:
    if not any(value["local"] or value["session"] for value in storage.values()):
        return ""
    payload = json.dumps(storage, ensure_ascii=True, separators=(",", ":"))
    return (
        "(() => { try { const all="
        + payload
        + "; const data=all[location.origin]; if(!data)return;"
        " for(const [k,v] of Object.entries(data.local||{}))localStorage.setItem(k,v);"
        " for(const [k,v] of Object.entries(data.session||{}))sessionStorage.setItem(k,v);"
        " } catch (_) {} })();"
    )


async def _add_one_shot_storage_script(page: "Page", source: str):
    """Install storage before site JavaScript, returning an async cleanup callback."""
    if not source:
        return None, ""
    cdp = await asyncio.wait_for(page.context.new_cdp_session(page), timeout=5)
    result = await asyncio.wait_for(
        cdp.send("Page.addScriptToEvaluateOnNewDocument", {"source": source}),
        timeout=5,
    )
    identifier = str((result or {}).get("identifier") or "")
    if not identifier:
        try:
            await asyncio.wait_for(cdp.detach(), timeout=2)
        except Exception:  # noqa: BLE001
            pass
        raise RuntimeError("storage init script identifier unavailable")
    return cdp, identifier


async def _remove_one_shot_storage_script(cdp: Any, identifier: str) -> None:
    if cdp is None:
        return
    try:
        if identifier:
            await asyncio.wait_for(
                cdp.send("Page.removeScriptToEvaluateOnNewDocument", {"identifier": identifier}),
                timeout=5,
            )
    except Exception:  # noqa: BLE001 removal is best-effort; context is always ephemeral
        pass
    try:
        await asyncio.wait_for(cdp.detach(), timeout=2)
    except Exception:  # noqa: BLE001
        pass


def _watch_page_close(sess: LoginSession, page: "Page") -> None:
    """Treat a user-closed Chrome window as discard, never as implicit save."""
    on = getattr(page, "on", None)
    if on is None or id(page) in sess.watched_page_ids:
        return
    sess.watched_page_ids.add(id(page))

    def closed(*_args: Any) -> None:
        if sess._released:
            return
        try:
            asyncio.get_running_loop().create_task(_discard_closed_page(sess, page))
        except RuntimeError:
            pass

    on("close", closed)


async def _discard_closed_page(sess: LoginSession, closed_page: "Page") -> None:
    if sess._released:
        return
    if sess.capture_baijia_subject and sess.page is closed_page:
        editor = unique_baijiahao_editor_page(closed_page)
        if editor is not None:
            sess.page = editor
            _watch_page_close(sess, editor)
            return
    if _is_desktop_sohu(sess):
        # Sohu's creator center opens a second tab. Closing the original feed
        # must not discard an otherwise live login, and closing that second tab
        # must not discard a still-open authenticated feed.
        live_pages = _candidate_sohu_pages(sess, closed_page)
        if live_pages:
            if sess.page is closed_page:
                sess.page = live_pages[0]
                _watch_page_close(sess, sess.page)
            return
    if sess.status == LoginStatus.WAITING:
        sess.status = LoginStatus.CANCELLED
        sess.note = "本地 Chrome 窗口已关闭，本次更改已放弃"
    await _release(sess)


def _url_origin(value: Any) -> str | None:
    try:
        raw = str(value or "").strip()
        parsed = urlsplit(raw)
        if (
            parsed.scheme.lower() not in ("http", "https")
            or not parsed.netloc
            or parsed.username is not None
            or parsed.password is not None
        ):
            return None
        _ = parsed.hostname
        _ = parsed.port
        canonical = _canonical_http_origin(raw)
        # Keep one strict origin contract for both full URLs and persisted
        # origin-only values.  _url_origin deliberately ignores path/query,
        # but its result must still pass the origin-only validator.
        return _canonical_origin(canonical) if canonical else None
    except (TypeError, ValueError):
        return None


# ── 后台 worker / helpers ──────────────────────────────────────────────────────
async def _run_opener(pool: "BrowserPool", sess: LoginSession) -> None:
    """开页 + 收窄视口 + 注册 viewer(Navigate 之前)+ 导航(对齐 Go runLoginWorker)。"""
    if sess.pool is None:
        sess.pool = pool
    req = sess.req
    try:
        # no_viewport:登录页直接用真实窗口(--window-size=1280,1000)→ screencast 合成面≈907≥800,
        # 消除人机验证窗口底部裁切(新版 --headless=new 下有 viewport 时 device-metrics/窗口都撑不动合成面)。
        acquire_kwargs: dict[str, Any] = {
            "no_viewport": True,
            "no_init_scripts": (req.platform_code or "").strip().lower() == "lieju",
        }
        if sess.fingerprint_seed and sess.fingerprint_seed != sess.account_id:
            acquire_kwargs["fingerprint_seed"] = sess.fingerprint_seed
        lease = await pool.acquire(
            sess.account_id,
            req.proxy_url,
            **acquire_kwargs,
        )
    except Exception as exc:  # noqa: BLE001
        sess.status = LoginStatus.FAILED
        sess.note = "本机 Chrome 启动失败，请检查 Chrome 安装和系统权限"
        _log.warning("login acquire failed", extra={"fields": {"session": sess.session_id, "err": str(exc)}})
        return
    sess.lease = lease
    try:
        # Chrome starts without a window. Create its blank page before restoring
        # credentials so a stalled cookie operation cannot leave it invisible.
        page = await asyncio.wait_for(lease.context.new_page(), timeout=_OPEN_PAGE_TIMEOUT_S)
    except Exception as exc:  # noqa: BLE001
        sess.status = LoginStatus.FAILED
        sess.note = "本机 Chrome 启动失败，请检查 Chrome 安装和系统权限"
        await _release(sess)
        _log.warning("login new_page failed", extra={"fields": {"session": sess.session_id, "err": str(exc)}})
        return

    # Desktop mode uses the monitor's native DPI and maximizes the real Chromium window.
    # no_viewport then tracks every user resize automatically. Cloud viewer slots expose
    # the same method as a no-op, so their fixed 1280x1000 screencast geometry is unchanged.
    adapt_window = getattr(lease.slot, "adapt_native_window", None)
    if adapt_window is not None:
        try:
            await asyncio.wait_for(adapt_window(page), timeout=_OPEN_WINDOW_TIMEOUT_S)
        except Exception:  # noqa: BLE001 maximization must not block opening
            _log.warning(
                "login window adaptation skipped",
                extra={"fields": {"session": sess.session_id}},
            )

    if sess.authenticated_open:
        try:
            # Cookies are required before navigation, but not before the blank
            # page exists. Keep page_ready false until restoration completes.
            await asyncio.wait_for(
                _install_authenticated_bundle(sess, lease), timeout=_OPEN_RESTORE_TIMEOUT_S
            )
        except Exception as exc:  # noqa: BLE001 credentials must never be echoed
            sess.status = LoginStatus.FAILED
            sess.note = "恢复平台登录态失败，请重新登录该账号"
            await _release(sess)
            _log.warning(
                "authenticated bundle install failed",
                extra={"fields": {"session": sess.session_id, "error_type": type(exc).__name__}},
            )
            return

    if sess.capture_baijia_subject:
        try:
            sess.baijia_subject_observer = BaijiaSubjectObserver(page)
        except Exception:  # noqa: BLE001 no subject evidence means no bound login
            sess.baijia_subject_observer = None

    # metric + 配了 account_name_api:导航前挂 profile API 被动捕获(平台 profile 接口带鉴权,
    # 裸 fetch 取不到,只能捕获页面登录后自身请求的响应),collect 时按 name_path 解析昵称。
    if sess.is_metric() and sess.rule is not None:
        api = getattr(sess.rule, "account_name_api", None)
        if api is not None and api.enabled():
            from .prober import common

            sess.api_bodies = common.attach_api_capture(page, api.url_pattern)

    # 登录 context 已是 no_viewport(见 acquire):页面直接用真实窗口(--window-size=1280,1000),
    # 合成面≈907≥800、底部确认键进帧。不再下 device-metrics(set_viewport 会重挂 device-metrics
    # 把合成面打回 ~713,故【绝不】对登录页 set_viewport)。

    # 立即暴露页面给 viewer —— 必须在 Navigate 之前(viewer 秒连,用户看着登录页加载)。
    sess.page = page
    _watch_page_close(sess, page)
    if sess.enable_viewer:
        from .viewer import ViewerSession, registry

        registry.put(ViewerSession(session_id=sess.session_id, page=page, readonly=False))

    # Authenticated open installs storage as a one-shot CDP new-document script:
    # it runs before the platform's JavaScript on the initial redirect chain, then
    # is removed so logout/storage changes cannot be resurrected by later navigation.
    storage_cdp = None
    storage_script_id = ""
    if sess.authenticated_open and sess.authenticated_storage_script:
        try:
            storage_cdp, storage_script_id = await asyncio.wait_for(
                _add_one_shot_storage_script(page, sess.authenticated_storage_script),
                timeout=_OPEN_STORAGE_TIMEOUT_S,
            )
        except Exception as exc:  # noqa: BLE001 credentials must never be echoed
            sess.status = LoginStatus.FAILED
            sess.note = "恢复平台登录态失败，请重新登录该账号"
            sess.authenticated_storage_script = ""
            await _release(sess)
            _log.warning(
                "authenticated storage setup failed",
                extra={"fields": {"session": sess.session_id, "error_type": type(exc).__name__}},
            )
            return

    # 导航到登录页/平台首页(带超时,卡/失败都不阻断):页面已暴露,用户能自助操作。
    # 用 wait_until="commit" 不等完整 load(CSDN passport 这类页 load 可能永不触发)。
    navigation_failed = False
    try:
        target_url = req.home_url if sess.authenticated_open else req.login_url
        await _navigate_with_gateway_retry(page, target_url)
        if sess.authenticated_open and storage_script_id:
            # Keep the one-shot script through initial frame creation so allowed
            # SSO/embedded origins receive their own storage before site code.
            wait_for_load = getattr(page, "wait_for_load_state", None)
            if wait_for_load is not None:
                try:
                    await asyncio.wait_for(wait_for_load("domcontentloaded"), timeout=5)
                except Exception:  # noqa: BLE001 SPA/long-poll pages may never settle
                    pass
    except Exception as exc:  # noqa: BLE001 legacy login keeps its self-service fallback
        navigation_failed = True
        _log.warning(
            "login navigate slow or failed (page already exposed for viewer)",
            extra={
                "fields": {
                    "session": sess.session_id,
                    "platform": req.platform_code,
                    "error_type": type(exc).__name__,
                }
            },
        )
    finally:
        if sess.authenticated_open:
            sess.authenticated_storage_script = ""
            await _remove_one_shot_storage_script(storage_cdp, storage_script_id)
    if sess.authenticated_open:
        if navigation_failed:
            sess.status = LoginStatus.FAILED
            sess.note = "本机网络无法打开平台首页，请检查本机网络或代理设置后重试"
            await _release(sess)
            return
        # An authenticated open is user-driven browsing, not a login detector and
        # never a metric probe. It stays open until explicit collect/close or until
        # the user closes the real Chrome window.
        sess.phase = LoginPhase.PROBING
        return
    if sess.is_metric():
        # metric 登录:留在 interactive_login,由 driver 连续被动检测
        # 登录证据 + 严格可编辑 composer,绝不发探针消息。
        sess.metric_task = asyncio.create_task(
            _run_metric_login(sess), name=f"login-metric-{sess.session_id}"
        )
    elif sess.phase == LoginPhase.INTERACTIVE_LOGIN:
        sess.phase = LoginPhase.PROBING  # 自媒体:进入 cookie 轮询阶段(由 Go 轮 status 判定)


async def _navigate_with_gateway_retry(page, target_url: str, attempts: int = 3) -> None:
    """Retry bounded 502/503/504 responses during an interactive SSO hand-off.

    Playwright treats an HTTP gateway error as a successful navigation. Without
    inspecting the response, the user remains on a Bad Gateway document even
    after the platform has recovered. This helper only repeats the same GET; it
    never clicks or submits a platform control.
    """
    attempts = max(1, attempts)
    for attempt in range(attempts):
        response = await asyncio.wait_for(
            page.goto(target_url, wait_until="commit"), timeout=20
        )
        status = int(getattr(response, "status", 0) or 0)
        if status not in (502, 503, 504):
            return
        if attempt + 1 < attempts:
            await asyncio.sleep(0.8 * (attempt + 1))
    raise RuntimeError("platform gateway remained unavailable after bounded retries")


_CAPTCHA_FRAME_KEYS = ("captcha", "rmc.bytedance", "/verifycenter/", "secsdk")


async def _find_captcha_frame(page):
    """在所有帧里找验证码跨域帧(rmc.bytedance/verifycenter/captcha)。"""
    for fr in page.frames:
        if any(k in (fr.url or "") for k in _CAPTCHA_FRAME_KEYS):
            return fr
    return None


_CAP_IFRAME_SEL = (
    'iframe[src*="verifycenter"],iframe[src*="rmc.bytedance"],iframe[src*="/captcha/"]'
)
# 只在【被裁】(内容真实高 > 当前 iframe 高)时把 iframe 撑到内容高;**不加余量**。
# 命门:验证码内部有 min-height:100% 类元素——内容会填满 iframe 视口。若加余量(height=content+N),
# 内容随即填满新高度、下轮又量到 content=新高度,每轮 +N 无限长高(用户实测"拉高拉高不停")。
# 去余量 + 仅被裁才长 + 撑到内容高:内容=iframe 后 content<=cur 即不再动,收敛稳定(实测 496 处停住)。cap 兜底防极端。
_FIT_CAP_IFRAME_JS = (
    "(h) => { const ifr=document.querySelector('"
    + _CAP_IFRAME_SEL.replace("'", "\\'")
    + "'); if(!ifr) return -1;"
    " const cur=Math.round(ifr.getBoundingClientRect().height)||parseFloat(ifr.style.height)||0;"
    " const cap=Math.max(200,(window.innerHeight||913)-12);"
    " const want=Math.min(h,cap);"
    " if(want>cur+4){ifr.style.setProperty('height',want+'px','important');"
    " ifr.style.setProperty('max-height','none','important');"
    " ifr.style.setProperty('overflow','visible','important'); return want;} return cur; }"
)


async def _fit_captcha_iframe(page) -> None:
    """把验证码跨域 iframe 撑到内容真实高度,修底栏(刷新/反馈/提交)被 iframe `overflow:clip` 裁掉。

    验证码是跨域 OOPIF(rmc.bytedance,独立进程),context.add_init_script【注不进】OOPIF,故不能靠注入脚本
    在 iframe 内自撑;但 Playwright 的 frame.evaluate 能跨进程读到它。方案:Python 侧读 iframe 内容真实高
    (CAPTCHA_DIAG 实测 iframe 元素仅 154px、内容 496px、被裁 346px)→ 在父页面**仅被裁时**把该 iframe 撑到内容高
    (无余量,见 _FIT_CAP_IFRAME_JS 注释;有余量会无限长高)。captcha_pending 循环里周期调用,抵消 SDK 复位。
    """
    fr = await _find_captcha_frame(page)
    if fr is None:
        return
    try:
        h = await fr.evaluate(
            "() => Math.max(document.body?document.body.scrollHeight:0,"
            " document.body?document.body.offsetHeight:0,"
            " document.documentElement.scrollHeight, 0)"
        )
    except Exception:  # noqa: BLE001 OOPIF 忙/导航中读不到,下轮再试
        return
    if not isinstance(h, (int, float)) or h <= 160:
        return  # 仍是初始 150 态或读不到,别把 iframe 压更矮
    try:
        await page.evaluate(_FIT_CAP_IFRAME_JS, int(h))
    except Exception:  # noqa: BLE001
        pass


async def _run_metric_login(sess: LoginSession) -> None:
    """metric(AI 测评)交互式登录驱动;全程只读。

    连续多次同时观测到可靠登录证据和真实可编辑 composer 后进入
    finalizing。保留 ``probe_done`` 作为现有 status 契约的内部完成标记,
    但不读取 ``probe_question``,也不聚焦、输入或派发任何聊天消息。
    """
    from .prober import common, detect_logged_in_by_rule
    from .prober.login_detector import has_visible_login_challenge

    page = sess.page
    rule = sess.rule
    if page is None or rule is None:
        return
    # Phase0:跑 login_prepare_steps 自动把登录弹窗点开(对齐 Go Login 的 LoginPrepareSteps)。
    # 命门:kimi/千问/豆包等登录页**不会自动弹登录框**,要先点页面上的「登录」入口按钮(规则里配的
    # click/click_by_text 步骤)弹窗才出现 —— 不跑这步用户在 viewer 里看到的是聊天页、根本没法登录。
    try:
        await asyncio.wait_for(page.wait_for_load_state("load"), timeout=8)
    except Exception:  # noqa: BLE001 load 不触发(SPA 长连)不阻断
        pass
    await asyncio.sleep(_METRIC_LOGIN_SETTLE_S)  # 等登录入口完成首屏渲染
    steps = getattr(rule, "login_prepare_steps", None) or []
    for step in steps:
        if sess.status != LoginStatus.WAITING or sess._released or not sess.page_ready():
            return
        await common.run_prepare_step(page, step)  # 单步失败不致命(对齐 Go runPrepareStep)
    if steps:
        _log.info(
            "metric login prepare steps done (login modal opened)",
            extra={"fields": {"session": sess.session_id, "platform": sess.req.platform_code, "steps": len(steps)}},
        )

    # 登录页加载早期有竞态——聊天框 shell 可能先渲染、「登录」按钮稍后出现,这段窗口里
    # no_text(无「登录」按钮)会瞬时为真。先 settle,再要求规则登录证据与真实可编辑 composer
    # 同时连续稳定命中；manual_confirm 只请求重新检查,绝不替代任何登录证据。
    await asyncio.sleep(_METRIC_LOGIN_SETTLE_S)  # 弹窗打开后再 settle 一下进入稳定检测
    sess.login_detection_streak = 0
    while sess.status == LoginStatus.WAITING and not sess._released and sess.page_ready():
        captcha_visible: bool | None = None
        try:
            captcha_visible = await common.detect_captcha(
                page, rule.captcha_config
            )
            if captcha_visible:
                ok = False
            else:
                challenge_visible = await has_visible_login_challenge(page, rule)
                if challenge_visible:
                    ok = False
                else:
                    login_ok = await detect_logged_in_by_rule(page, rule)
                    composer_ok = await common.has_interactable_input(
                        page, rule.input_selectors
                    )
                    ok = login_ok and composer_ok
        except Exception:  # noqa: BLE001 检测瞬时报错按未登录处理
            ok = False
        if captcha_visible is True:
            if not sess.captcha_pending:
                sess.captcha_solved = False
            sess.captcha_pending = True
            sess.phase = LoginPhase.CAPTCHA_PENDING
        elif captcha_visible is False and sess.captcha_pending:
            # The overlay itself, not the acknowledgement button, is the gate.
            # Once it disappears, restart the full stability window.
            sess.captcha_pending = False
            sess.captcha_solved = False
            sess.phase = LoginPhase.INTERACTIVE_LOGIN
        if ok:
            sess.login_detection_streak += 1
            if sess.login_detection_streak >= _STABLE_LOGIN_NEEDED:
                break
        else:
            sess.login_detection_streak = 0  # 出现一次未登录即清零(瞬时误判不累积)
        await asyncio.sleep(_METRIC_LOGIN_SAMPLE_INTERVAL_S)
    if sess.status != LoginStatus.WAITING or sess._released or not sess.page_ready():
        return

    # 被动检测稳定后直接收尾。probe_question 仅保留为旧契约字段,
    # 此流程不会聚焦、输入或发送任何 AI 消息。
    sess.phase = LoginPhase.FINALIZING
    sess.probe_done = True


async def _ttl_guard(sess: LoginSession, ttl_s: int = LOGIN_SESSION_TTL_S) -> None:
    """TTL 看门狗:超时自动标 expired + 释放(对齐 Go loginSessionTTL deadline)。"""
    try:
        await asyncio.sleep(ttl_s)
    except asyncio.CancelledError:
        return
    if sess.status == LoginStatus.WAITING:
        sess.status = LoginStatus.EXPIRED
        sess.note = "登录超时,请重试"
    await _release(sess)


async def _release(sess: LoginSession) -> None:
    """释放 page/lease + 摘 viewer 注册(幂等)。"""
    if sess._released:
        return
    sess._released = True
    sess.authenticated_storage_script = ""
    if sess.baijia_subject_observer is not None:
        sess.baijia_subject_observer.close()
        sess.baijia_subject_observer = None
    if hasattr(sess.req, "initial_bundle"):
        sess.req.initial_bundle = None
    if sess.enable_viewer:
        from .viewer import registry

        registry.drop(sess.session_id)
    current_task = asyncio.current_task()
    if (
        sess.ttl_task is not None
        and sess.ttl_task is not current_task
        and not sess.ttl_task.done()
    ):
        sess.ttl_task.cancel()
    if (
        sess.opener_task is not None
        and sess.opener_task is not current_task
        and not sess.opener_task.done()
    ):
        sess.opener_task.cancel()
    if (
        sess.metric_task is not None
        and sess.metric_task is not current_task
        and not sess.metric_task.done()
    ):
        sess.metric_task.cancel()
    page = sess.page
    sess.page = None
    if page is not None:
        try:
            await page.close()
        except Exception:  # noqa: BLE001
            pass
    if sess.lease is not None:
        try:
            pool = sess.pool
            if pool is not None:
                if sess.discard_on_release:
                    await pool.discard(sess.lease)
                else:
                    await pool.release(sess.lease)
        except Exception:  # noqa: BLE001
            pass
        sess.lease = None


def _status_of(sess: LoginSession, *, logged_in: bool) -> LoginStatusResult:
    return LoginStatusResult(
        session_id=sess.session_id,
        status=sess.status,
        phase=sess.phase,
        logged_in=logged_in,
        manual_confirm=sess.manual_confirm,
        page_ready=sess.page_ready(),
        note=sess.note,
        authenticated_open=sess.authenticated_open,
    )


def _is_desktop_jianshu(sess: LoginSession) -> bool:
    return (
        str(getattr(sess.req, "kind", "")).strip().lower() == "selfmedia"
        and str(getattr(sess.req, "platform_code", "")).strip().lower() == "jianshu"
        and bool(getattr(sess.req, "allowed_origins", None))
    )


def _jianshu_login_page(sess: LoginSession) -> str:
    if not sess.page_ready():
        return "unavailable"
    try:
        parsed = urlsplit(str(sess.page.url))
        if parsed.scheme != "https" or parsed.hostname != "www.jianshu.com":
            return "other_origin"
        path = parsed.path.rstrip("/")
        if path == "/writer" or path.startswith("/writer/"):
            return "writer"
        if path == "/sign_in" or path.startswith("/sign_in/"):
            return "sign_in"
        return "other_jianshu"
    except Exception:  # noqa: BLE001 transient navigation has no safe URL to report
        return "unavailable"


def _record_jianshu_login_diagnostic(
    sess: LoginSession, page_class: str, auth_state: str, *, stage: str,
) -> None:
    # Only fixed enums leave the sidecar. Never include a URL, cookie name/value,
    # page text, or account identity in the note or structured log.
    page_label = {
        "writer": "创作后台",
        "sign_in": "登录页",
        "other_jianshu": "简书其他页面",
        "other_origin": "其他站点",
        "unavailable": "页面不可用",
    }[page_class]
    auth_label = {
        "present": "已识别",
        "absent": "未识别",
        "unavailable": "无法检测",
    }[auth_state]
    strategy = {"status": "login_status", "collect": "login_collect"}[stage]
    sess.note = f"简书登录诊断 J01：页面={page_label}；登录凭据={auth_label}"
    current = (page_class, auth_state)
    if current != sess.jianshu_diagnostic or stage == "collect":
        _log.info(
            "jianshu_login_diagnostic",
            extra={"fields": {
                "platform": "jianshu",
                "strategy": strategy,
                "jianshu_login_page": page_class,
                "jianshu_auth_state": auth_state,
            }},
        )
        sess.jianshu_diagnostic = current


async def _probe_jianshu_login_diagnostic(sess: LoginSession) -> None:
    if not _is_desktop_jianshu(sess):
        return
    if not sess.page_ready():
        _record_jianshu_login_diagnostic(sess, "unavailable", "unavailable", stage="status")
        return
    try:
        cookies = await asyncio.wait_for(sess.page.context.cookies(), timeout=5)
        auth_state = "present" if any(
            c.get("name") == "remember_user_token" and bool(str(c.get("value") or "").strip())
            for c in cookies
        ) else "absent"
    except Exception:  # noqa: BLE001 a closed or navigating page cannot prove absence
        auth_state = "unavailable"
    _record_jianshu_login_diagnostic(sess, _jianshu_login_page(sess), auth_state, stage="status")


async def _detect_logged_in(sess: LoginSession) -> bool:
    """登录态判定：可靠规则或 auth cookie 稳定命中；人工确认保留为兜底。

    非 metric 的 DesktopRPC 对 cookie 型平台要求连续多次命中后才自动收尾，避免登录页加载
    早期的临时/访客 cookie 让窗口提前关闭；其既有人工确认兜底保持不变。
    HTTP/cloud 默认保持原有的一次命中行为。

    metric 登录例外:由 _run_metric_login 连续稳定地被动检测登录证据与可编辑 composer,
    成功后沿用既有 ``probe_done`` 内部字段对外报告 logged_in=True；人工确认不能替代规则
    登录证据,检测过程绝不发送消息。
    """
    if sess.is_metric():
        if sess.authenticated_open:
            return await _detect_authenticated_metric_login(sess)
        # Metric stability is advanced exclusively by _run_metric_login. Status
        # and manual-confirm requests are pure reads so a fast client cannot turn
        # one transient guest-shell frame into three "stable" observations.
        return sess.probe_done
    if sess.require_manual_confirm and not sess.manual_confirm:
        return False
    rule = sess.rule
    has_selfmedia_rule = (
        getattr(sess.req, "kind", "") == "selfmedia"
        and rule is not None
        and (not rule.login_check.is_empty() or rule.logged_in_check_js.strip())
    )
    if not sess.require_manual_confirm and sess.manual_confirm and not has_selfmedia_rule:
        # Keep legacy HTTP/cloud confirmation behavior, including sessions
        # without a live page. Desktop self-media with an explicit rule must
        # still satisfy that rule before any credential collection starts.
        return True
    # A self-media manifest can supply a read-only page predicate instead of
    # stable cookie names (Sohu is one example). Do not mistake that rule for a
    # metric composer rule: self-media has no input_selectors, so the metric
    # detector would wait forever and manual confirmation would appear inert.
    if has_selfmedia_rule:
        from .prober import detect_logged_in_by_rule
        from .prober.login_detector import has_visible_login_challenge

        desktop_sohu = _is_desktop_sohu(sess)
        pages = _candidate_sohu_pages(sess) if desktop_sohu else ([sess.page] if sess.page_ready() else [])
        challenge_visible = False
        for page in pages:
            try:
                detected = await detect_logged_in_by_rule(page, rule)
                if not detected and str(sess.req.platform_code).strip().lower() == "sohu":
                    detected = await _detect_sohu_creator_home(page)
                    if not detected and desktop_sohu:
                        detected = await _detect_sohu_account_feed(page)
                blocked = detected and await has_visible_login_challenge(page, rule)
            except Exception:  # noqa: BLE001 transient navigation is not login evidence
                detected, blocked = False, False
            challenge_visible = challenge_visible or blocked
            if not detected or blocked:
                continue
            if page is not sess.page:
                sess.page = page
                _watch_page_close(sess, page)
                sess.login_detection_streak = 0
            sess.note = ""
            if sess.manual_confirm or not sess.stable_login_detection:
                return True
            sess.login_detection_streak += 1
            return sess.login_detection_streak >= _STABLE_LOGIN_NEEDED
        sess.login_detection_streak = 0
        if sess.manual_confirm:
            if desktop_sohu:
                sess.note = _sohu_login_failure_note(pages, challenge_visible)
                if not challenge_visible:
                    sess.note += await _sohu_feed_diagnostic(pages)
            elif str(sess.req.platform_code).strip().lower() == "sohu":
                # A packaged desktop Sohu session should never reach this
                # branch: desktop RPC requires allowedOrigins, and the server
                # signs kind=selfmedia. Surface only fixed, non-secret flags so
                # a mismatched session or stale client can be identified without
                # exposing the URL, account name, cookies, or storage.
                kind_ok = str(getattr(sess.req, "kind", "")).strip().lower() == "selfmedia"
                origins_ok = bool(getattr(sess.req, "allowed_origins", None))
                sess.note = (
                    "搜狐登录检测上下文异常 S01："
                    f"kind_selfmedia={int(kind_ok)}，allowed_origins_present={int(origins_ok)}；"
                    "登录态尚未上传"
                )
            else:
                sess.note = "尚未识别到已登录的平台后台，请保持浏览器打开并确认页面已完成登录"
        return False
    if not sess.page_ready():
        sess.login_detection_streak = 0
        return False
    names = set(sess.req.auth_cookie_names)
    groups = [
        set(group)
        for group in (getattr(sess.req, "auth_cookie_groups", []) or [])
        if group
    ]
    if not names and not groups:
        # Storage-only platforms cannot be detected without collecting storage.
        # Manual confirmation is therefore their explicit signal to attempt collect.
        return sess.manual_confirm
    try:
        cookies = await asyncio.wait_for(sess.page.context.cookies(), timeout=5)
    except Exception:  # noqa: BLE001 导航黑洞挂起态 cookies 可能不返回,按未登录处理
        return False
    present = {
        str(c.get("name") or "")
        for c in cookies
        if (c.get("value") or "").strip()
    }
    detected = (not names or bool(present & names)) and all(present & group for group in groups)
    if not sess.stable_login_detection:
        return detected
    if not detected:
        sess.login_detection_streak = 0
        return False
    sess.login_detection_streak += 1
    return sess.login_detection_streak >= _STABLE_LOGIN_NEEDED


async def _detect_authenticated_metric_login(sess: LoginSession) -> bool:
    """Read the current AI page without preparing login or sending a message."""
    from .prober import common, detect_logged_in_by_rule
    from .prober.login_detector import has_visible_login_challenge

    rule = sess.rule
    if not sess.page_ready() or rule is None or not rule.input_selectors:
        sess.login_detection_streak = 0
        sess.login_detection_started_at = 0.0
        return False
    try:
        ready = (
            not await has_visible_login_challenge(sess.page, rule)
            and await detect_logged_in_by_rule(sess.page, rule)
            and await common.has_interactable_input(sess.page, rule.input_selectors)
        )
    except Exception:  # noqa: BLE001 navigation and renderer changes are not evidence
        ready = False
    if not ready:
        sess.login_detection_streak = 0
        sess.login_detection_started_at = 0.0
        return False
    if not sess.stable_login_detection:
        return True
    if sess.login_detection_streak == 0:
        sess.login_detection_started_at = time.monotonic()
    sess.login_detection_streak += 1
    return (
        sess.login_detection_streak >= _STABLE_LOGIN_NEEDED
        and time.monotonic() - sess.login_detection_started_at
        >= (_STABLE_LOGIN_NEEDED - 1) * _METRIC_LOGIN_SAMPLE_INTERVAL_S
    )


async def _await_authenticated_login(sess: LoginSession) -> bool:
    if not sess.authenticated_open:
        return await _detect_logged_in(sess)
    # Save is explicit. Give a freshly opened page enough time for three real
    # observations instead of depending on how quickly the UI happened to poll.
    deadline = time.monotonic() + 5
    while sess.page_ready() and sess.status == LoginStatus.WAITING:
        if await _detect_logged_in(sess):
            return True
        if time.monotonic() >= deadline:
            break
        await asyncio.sleep(0.75)
    return False


async def _detect_sohu_creator_home(page: "Page") -> bool:
    """Recognize only Sohu's authenticated /home creator shell, never its feed."""
    from .prober import common

    try:
        parsed = urlsplit(str(page.url))
        if parsed.scheme != "https" or parsed.hostname != "mp.sohu.com" or parsed.path != "/home":
            return False
        return await common.eval_bool(page, _SOHU_CREATOR_HOME_JS)
    except Exception:  # noqa: BLE001 navigation/renderer changes are not login evidence
        return False


def _is_desktop_sohu(sess: LoginSession) -> bool:
    return (
        str(getattr(sess.req, "kind", "")).strip().lower() == "selfmedia"
        and str(getattr(sess.req, "platform_code", "")).strip().lower() == "sohu"
        and bool(getattr(sess.req, "allowed_origins", None))
    )


def _candidate_sohu_pages(sess: LoginSession, closed_page: "Page | None" = None) -> list["Page"]:
    page = sess.page or closed_page
    context = getattr(page, "context", None)
    candidates = list(getattr(context, "pages", None) or [])
    if sess.page is not None and sess.page not in candidates:
        candidates.append(sess.page)
    out: list["Page"] = []
    for candidate in reversed(candidates):
        try:
            if candidate is not closed_page and not candidate.is_closed():
                out.append(candidate)
        except Exception:  # noqa: BLE001 page may vanish during tab navigation
            continue
    return out


def _sohu_login_failure_note(pages: list["Page"], challenge_visible: bool) -> str:
    if challenge_visible:
        return "搜狐页面仍有登录或验证弹窗；完成后重试，登录态尚未上传"
    routes = []
    for page in pages:
        try:
            parsed = urlsplit(str(page.url))
            if parsed.scheme == "https" and parsed.hostname == "mp.sohu.com":
                routes.append(parsed.path)
        except Exception:  # noqa: BLE001 tab may close during inspection
            continue
    if "/home" in routes:
        return "已找到搜狐创作中心标签页，但已登录控件未匹配；登录态尚未上传"
    if any(route in ("", "/") for route in routes):
        return "已找到搜狐首页，但账号卡片未匹配；登录态尚未上传"
    return "未找到搜狐已登录首页或创作中心标签页；登录态尚未上传"


async def _sohu_feed_diagnostic(pages: list["Page"]) -> str:
    """Return only safe control-presence flags from the independent Chrome tab."""
    from .prober import common

    for page in pages:
        try:
            parsed = urlsplit(str(page.url))
            if parsed.scheme != "https" or parsed.hostname != "mp.sohu.com" or parsed.path not in ("", "/"):
                continue
            result = await common.eval_js(page, _SOHU_FEED_DIAG_JS, default=None)
            if not isinstance(result, dict):
                continue
            bits = "".join("1" if result.get(key) is True else "0" for key in
                           ("switch", "publish", "task", "creator", "articles", "reads"))
            return f"；首页控件码 {bits}（依次为切换账号、发布内容、任务中心、创作中心、文章数、阅读数）"
        except Exception:  # noqa: BLE001 navigation/renderer changes are not evidence
            continue
    return ""


async def _detect_sohu_account_feed(page: "Page") -> bool:
    """Recognize Sohu's signed-in feed account card, not its anonymous homepage."""
    from .prober import common

    try:
        parsed = urlsplit(str(page.url))
        if parsed.scheme != "https" or parsed.hostname != "mp.sohu.com" or parsed.path not in ("", "/"):
            return False
        return await common.eval_bool(page, _SOHU_ACCOUNT_FEED_JS)
    except Exception:  # noqa: BLE001 navigation/renderer changes are not login evidence
        return False

# ── 登录态收集(移植 selfmedia/cookies.go collectBundle / bundleMissingCookies)──────
async def _collect_bundle(page: "Page", domain: str) -> CookieBundle:
    """抓 cookies(页面级 ∪ 上下文全量 jar)+ localStorage + sessionStorage。

    SPA 平台(知乎/CSDN)把 JWT/refresh_token 放 localStorage,只复制 cookies 不够;
    跨域(passport/SSO 子站)cookie 靠 CDP Network.getAllCookies 补齐。
    """
    from . import schemas

    bundle = CookieBundle(domain=domain)
    seen: set[tuple[str, str, str, str]] = set()
    cookies_out: list = []

    def add(cookie: dict) -> None:
        name = str(cookie.get("name", ""))
        value = str(cookie.get("value", ""))
        dom = str(cookie.get("domain", ""))
        path = str(cookie.get("path", "/"))
        partition = json.dumps(cookie.get("partitionKey"), sort_keys=True, separators=(",", ":"))
        key = (name, dom, path, partition)
        if key in seen:
            return
        seen.add(key)
        cookies_out.append(
            schemas.Cookie(
                name=name,
                value=value,
                domain=dom,
                path=path,
                secure=bool(cookie.get("secure", False)),
                httpOnly=bool(cookie.get("httpOnly", False)),
                expires=_cookie_expires(cookie.get("expires")),
                sameSite=str(cookie.get("sameSite", "") or ""),
                partitionKey=cookie.get("partitionKey"),
            )
        )

    # 页面级 cookie(Playwright context.cookies():当前上下文 jar)。
    try:
        for c in await asyncio.wait_for(page.context.cookies(), timeout=10):
            add(c)
    except Exception as exc:  # noqa: BLE001
        _log.debug("collect context.cookies failed", extra={"fields": {"err": str(exc)}})

    # CDP Network.getAllCookies 全量 jar 兜底(跨域部分;失败不致命)。
    try:
        cdp = await page.context.new_cdp_session(page)
        res = await asyncio.wait_for(cdp.send("Network.getAllCookies"), timeout=10)
        for c in (res or {}).get("cookies", []):
            add(c)
        try:
            await cdp.detach()
        except Exception:  # noqa: BLE001
            pass
    except Exception as exc:  # noqa: BLE001
        _log.debug("collect getAllCookies failed", extra={"fields": {"err": str(exc)}})

    bundle.cookies = cookies_out
    bundle.origins = await _collect_origins(page)
    # v1 兼容字段继续表示当前页 origin 的 storage；旧 Go/调用方无需升级即可消费。
    current_origin = await _page_origin(page)
    bundle.primaryOrigin = current_origin
    current = next((item for item in bundle.origins if item.origin == current_origin), None)
    if current is not None:
        bundle.localStorage = dict(current.localStorage)
        bundle.sessionStorage = dict(current.sessionStorage)
    else:
        bundle.localStorage = await _read_storage(page, "localStorage")
        bundle.sessionStorage = await _read_storage(page, "sessionStorage")
    return bundle


def _finalize_bundle_v2(sess: LoginSession, bundle: CookieBundle) -> None:
    """补齐桌面 Bundle v2 元数据，并在边界内剔除非 manifest origin 凭据。"""
    req = sess.req
    bundle.schemaVersion = int(getattr(req, "bundle_schema_version", 2))
    bundle.ruleVersion = str(getattr(req, "rule_version", "") or "")
    bundle.capturedAt = datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")
    bundle.browserVersion = _browser_version(sess)
    if sess.fingerprint_seed:
        if bundle.extra is None:
            bundle.extra = {}
        bundle.extra["fingerprint_seed"] = str(sess.fingerprint_seed)

    allowed = _canonical_origins(list(getattr(req, "allowed_origins", []) or []))
    if not allowed:
        if not bundle.primaryOrigin:
            bundle.primaryOrigin = _first_origin(
                [getattr(req, "home_url", ""), getattr(req, "login_url", "")]
                + [item.origin for item in bundle.origins]
            )
        return

    allowed_set = set(allowed)
    allowed_hosts = {_origin_host(origin) for origin in allowed}
    filtered_origins = []
    for item in bundle.origins:
        canonical = _canonical_origin(item.origin)
        if canonical is None or canonical not in allowed_set:
            continue
        item.origin = canonical
        filtered_origins.append(item)
    bundle.origins = filtered_origins

    primary = _canonical_origin(bundle.primaryOrigin)
    if primary not in allowed_set:
        candidates = [
            getattr(req, "home_url", ""),
            getattr(req, "login_url", ""),
            *[item.origin for item in bundle.origins],
        ]
        primary = next(
            (origin for raw in candidates if (origin := _canonical_origin(raw)) in allowed_set),
            allowed[0],
        )
    bundle.primaryOrigin = primary
    primary_host = _origin_host(primary)
    bundle.domain = primary_host

    filtered_cookies = []
    for cookie in bundle.cookies:
        # Preserve Chromium's leading-dot domain-cookie marker. Removing it
        # turns a parent-domain cookie such as `.taobao.com` into a host-only
        # cookie that is not sent to `jianghu.taobao.com`. Only the validation
        # copy is stripped for allowlist comparison.
        domain = (cookie.domain or primary_host).strip().lower().rstrip(".")
        validation_domain = domain.lstrip(".")
        cookie.name = cookie.name.strip()
        if (
            not cookie.name
            or not validation_domain
            or validation_domain.startswith(".")
            or any(mark in cookie.name or mark in cookie.value for mark in ("\r", "\n", "\x00"))
            or not _cookie_host_allowed(validation_domain, allowed_hosts)
        ):
            continue
        partition_key = _normalized_partition_key(cookie.partitionKey, allowed_set)
        if partition_key is None:
            continue
        # CDP may return {topLevelSite, hasCrossSiteAncestor}; the current Go
        # Bundle v2/runtime accepts the canonical top-level origin string.
        cookie.partitionKey = partition_key
        cookie.domain = domain
        cookie.path = cookie.path or "/"
        same_site = cookie.sameSite.strip().lower()
        cookie.sameSite = {"lax": "Lax", "strict": "Strict", "none": "None"}.get(
            same_site, ""
        )
        filtered_cookies.append(cookie)
    bundle.cookies = filtered_cookies

    current = next((item for item in bundle.origins if item.origin == primary), None)
    bundle.localStorage = dict(current.localStorage) if current is not None else {}
    bundle.sessionStorage = dict(current.sessionStorage) if current is not None else {}


def _canonical_origins(values: list[str]) -> list[str]:
    out: list[str] = []
    for value in values:
        canonical = _canonical_origin(value)
        if canonical is not None and canonical not in out:
            out.append(canonical)
    return out


def _canonical_origin(value: Any) -> str | None:
    try:
        raw = str(value or "").strip()
        parsed = urlsplit(raw)
        if (
            parsed.scheme.lower() not in ("http", "https")
            or not parsed.netloc
            or parsed.username is not None
            or parsed.password is not None
            or parsed.query
            or parsed.fragment
            or parsed.path not in ("", "/")
        ):
            return None
        # hostname access also rejects malformed IPv6 ports.
        _ = parsed.hostname
        _ = parsed.port
        return _canonical_http_origin(raw) or None
    except (TypeError, ValueError):
        return None


def _first_origin(values: list[str]) -> str:
    return next((origin for value in values if (origin := _canonical_origin(value))), "")


def _origin_host(origin: str) -> str:
    try:
        return (urlsplit(origin).hostname or "").lower().rstrip(".")
    except ValueError:
        return ""


def _cookie_host_allowed(domain: str, allowed_hosts: set[str]) -> bool:
    if not domain:
        return False
    return any(
        domain == host or domain.endswith("." + host) or host.endswith("." + domain)
        for host in allowed_hosts
        if host
    )


def _normalized_partition_key(value: Any, allowed_origins: set[str]) -> str | None:
    if value in (None, "", {}):
        return ""
    raw = value.get("topLevelSite", "") if isinstance(value, dict) else value
    canonical = _canonical_origin(raw)
    if canonical is None or canonical not in allowed_origins:
        return None
    return canonical


def _partition_key_allowed(value: Any, allowed_origins: set[str]) -> bool:
    return _normalized_partition_key(value, allowed_origins) is not None


def _browser_version(sess: LoginSession) -> str:
    slot = getattr(sess.lease, "slot", None)
    version = str(getattr(slot, "_real_chrome", "") or "").strip()
    if version:
        return version if "/" in version else f"Chrome/{version}"
    try:
        browser = sess.page.context.browser
        value = str(browser.version or "").strip()
        return value if "/" in value or not value else f"Chrome/{value}"
    except Exception:  # noqa: BLE001 browser/version 在 mock 或已断连时可不可用
        return ""


def _validate_desktop_bundle_limits(bundle: CookieBundle) -> None:
    """对齐 desktop-login 和云端 Bundle v2 硬限制；拒绝而非静默截断凭据。"""
    if len(bundle.cookies) > _DESKTOP_MAX_COOKIES or len(bundle.origins) > _DESKTOP_MAX_ORIGINS:
        raise LoginServiceError(409, "登录态条目超过安全限制")
    storage_entries = _unique_storage_entries(bundle)
    if storage_entries > _DESKTOP_MAX_STORAGE_ENTRIES:
        raise LoginServiceError(409, "登录态 storage 条目超过安全限制")
    if _unique_storage_bytes(bundle) > _DESKTOP_MAX_STORAGE_BYTES:
        raise LoginServiceError(409, "登录态 storage 超过安全限制")
    for cookie in bundle.cookies:
        partition_key = cookie.partitionKey
        if isinstance(partition_key, dict):
            partition_key = partition_key.get("topLevelSite", "")
        field_bytes = sum(
            _text_bytes(value)
            for value in (cookie.name, cookie.value, cookie.domain, partition_key or "")
        )
        if field_bytes > _DESKTOP_MAX_FIELD_BYTES:
            raise LoginServiceError(409, "登录态 Cookie 字段超过安全限制")
    if len(bundle.model_dump_json().encode("utf-8")) > _DESKTOP_MAX_BUNDLE_BYTES:
        raise LoginServiceError(409, "登录态总大小超过安全限制")


def _compact_desktop_storage(bundle: CookieBundle, *, platform_code: str = "") -> bool:
    """Drop expendable storage only when the desktop bundle truly exceeds a limit.

    ``localStorage``/``sessionStorage`` at the bundle root are a compatibility
    mirror of ``primaryOrigin``.  The origin collection is authoritative whenever
    present, so the mirror is neither counted nor compacted independently.

    Credential-looking entries are immutable.  Obvious cache/history entries are
    removed first, followed by the largest remaining non-credential entries.  We
    never truncate values: if credential entries alone exceed a hard limit, normal
    validation rejects the bundle instead of producing a corrupted credential.
    """
    before_bytes = _unique_storage_bytes(bundle)
    before_entries = _unique_storage_entries(bundle)
    before_bundle_bytes = _bundle_bytes(bundle)
    if (
        before_bytes <= _DESKTOP_MAX_STORAGE_BYTES
        and before_entries <= _DESKTOP_MAX_STORAGE_ENTRIES
        and before_bundle_bytes <= _DESKTOP_MAX_BUNDLE_BYTES
    ):
        return False

    candidates: list[tuple[int, int, dict[str, str], str]] = []
    for values in _unique_storage_maps(bundle):
        for key, value in values.items():
            if _storage_key_has_marker(key, _DESKTOP_CREDENTIAL_KEY_MARKERS):
                continue
            cache_rank = 0 if _storage_key_has_marker(key, _DESKTOP_CACHE_KEY_MARKERS) else 1
            candidates.append((cache_rank, -(_text_bytes(key) + _text_bytes(value)), values, key))
    candidates.sort(key=lambda item: (item[0], item[1], item[3]))

    # A compacted primary origin is serialized twice for v1 compatibility.  The
    # lower target leaves room for cookies and Bundle v2 metadata under the 2 MiB
    # transport cap without changing the 1 MiB unique-storage security boundary.
    target_bytes = (
        _DESKTOP_STORAGE_COMPACT_TARGET_BYTES
        if before_bytes > _DESKTOP_MAX_STORAGE_BYTES
        else _DESKTOP_MAX_STORAGE_BYTES
    )
    dropped = 0
    next_candidate = 0

    while next_candidate < len(candidates) and (
        _unique_storage_bytes(bundle) > target_bytes
        or _unique_storage_entries(bundle) > _DESKTOP_MAX_STORAGE_ENTRIES
    ):
        _, _, values, key = candidates[next_candidate]
        next_candidate += 1
        if key in values:
            del values[key]
            dropped += 1

    _mirror_primary_storage(bundle)

    # Storage may be below its own limit while the compatibility mirror still
    # pushes the JSON bundle over 2 MiB.  Continue in the same safe priority order.
    while next_candidate < len(candidates) and _bundle_bytes(bundle) > _DESKTOP_MAX_BUNDLE_BYTES:
        _, _, values, key = candidates[next_candidate]
        next_candidate += 1
        if key not in values:
            continue
        del values[key]
        dropped += 1
        _mirror_primary_storage(bundle)

    if dropped:
        _log.info(
            "desktop storage compacted",
            extra={
                "fields": {
                    "platform": platform_code,
                    "before_bytes": before_bytes,
                    "after_bytes": _unique_storage_bytes(bundle),
                    "dropped_entries": dropped,
                }
            },
        )
    return dropped > 0


def _unique_storage_maps(bundle: CookieBundle) -> list[dict[str, str]]:
    """Return authoritative storage maps without the v1 compatibility mirror."""
    if bundle.origins:
        return [
            values
            for item in bundle.origins
            for values in (item.localStorage, item.sessionStorage)
        ]
    return [bundle.localStorage, bundle.sessionStorage]


def _unique_storage_entries(bundle: CookieBundle) -> int:
    return sum(len(values) for values in _unique_storage_maps(bundle))


def _unique_storage_bytes(bundle: CookieBundle) -> int:
    size = sum(_map_bytes(values) for values in _unique_storage_maps(bundle))
    if bundle.origins:
        size += sum(_text_bytes(item.origin) for item in bundle.origins)
    return size


def _mirror_primary_storage(bundle: CookieBundle) -> None:
    if not bundle.origins:
        return
    current = next(
        (item for item in bundle.origins if item.origin == bundle.primaryOrigin),
        None,
    )
    bundle.localStorage = dict(current.localStorage) if current is not None else {}
    bundle.sessionStorage = dict(current.sessionStorage) if current is not None else {}


def _storage_key_has_marker(key: str, markers: tuple[str, ...]) -> bool:
    normalized = str(key).casefold()
    return any(marker in normalized for marker in markers)


def _bundle_bytes(bundle: CookieBundle) -> int:
    return len(bundle.model_dump_json().encode("utf-8"))


def _bundle_has_credentials(bundle: CookieBundle) -> bool:
    if bundle.cookies or bundle.localStorage or bundle.sessionStorage or bundle.extra:
        return True
    return any(item.localStorage or item.sessionStorage for item in bundle.origins)


def _map_bytes(values: dict[str, str]) -> int:
    return sum(_text_bytes(key) + _text_bytes(value) for key, value in values.items())


def _text_bytes(value: Any) -> int:
    return len(str(value).encode("utf-8"))


def _cookie_expires(value: Any) -> float | None:
    try:
        return float(value) if value is not None else None
    except (TypeError, ValueError):
        return None


async def _page_origin(page: "Page") -> str:
    try:
        value = await asyncio.wait_for(page.evaluate("() => location.origin"), timeout=5)
        return str(value or "")
    except Exception:  # noqa: BLE001
        return ""


async def _collect_origins(page: "Page") -> list:
    """合并 storage_state(local) 与全部可访问 frame(local/session)，按 origin 去重。"""
    from . import schemas

    merged: dict[str, dict[str, dict[str, str]]] = {}
    try:
        state = await asyncio.wait_for(page.context.storage_state(), timeout=10)
        for item in (state or {}).get("origins", []):
            origin = str(item.get("origin", "") or "")
            if not origin:
                continue
            target = merged.setdefault(origin, {"local": {}, "session": {}})
            for entry in item.get("localStorage", []) or []:
                target["local"][str(entry.get("name", ""))] = str(entry.get("value", ""))
    except Exception as exc:  # noqa: BLE001
        _log.debug("collect storage_state failed", extra={"fields": {"err": str(exc)}})

    pages = getattr(page.context, "pages", None) or [page]
    for candidate in pages:
        frames = getattr(candidate, "frames", None) or [candidate]
        for frame in frames:
            try:
                item = await asyncio.wait_for(
                    frame.evaluate(
                        "() => { const read=s=>{const o={};for(let i=0;i<s.length;i++){"
                        "const k=s.key(i);o[k]=s.getItem(k)}return o};return {origin:location.origin,"
                        "localStorage:read(localStorage),sessionStorage:read(sessionStorage)}}"
                    ),
                    timeout=5,
                )
            except Exception:  # noqa: BLE001 跨域/导航中的 frame 可暂不可执行
                continue
            if not isinstance(item, dict) or not item.get("origin"):
                continue
            target = merged.setdefault(str(item["origin"]), {"local": {}, "session": {}})
            target["local"].update(_string_map(item.get("localStorage")))
            target["session"].update(_string_map(item.get("sessionStorage")))

    return [
        schemas.OriginStorage(
            origin=origin,
            localStorage=value["local"],
            sessionStorage=value["session"],
        )
        for origin, value in sorted(merged.items())
    ]


def _string_map(value: Any) -> dict[str, str]:
    if not isinstance(value, dict):
        return {}
    return {str(key): str(item) for key, item in value.items()}


async def _read_storage(page: "Page", storage: str) -> dict[str, str]:
    """读 window.<storage> 全量键值;失败(跨域/未就绪)返回空 dict,不致命(移植 readStorage)。"""
    js = (
        "() => { try { const s = window." + storage + "; const o = {};"
        " for (let i=0;i<s.length;i++){ const k=s.key(i); o[k]=s.getItem(k); } return o; }"
        " catch(e){ return {}; } }"
    )
    try:
        res = await asyncio.wait_for(page.evaluate(js), timeout=5)
        if isinstance(res, dict):
            return {str(k): str(v) for k, v in res.items()}
    except Exception as exc:  # noqa: BLE001
        _log.debug("read storage failed", extra={"fields": {"storage": storage, "err": str(exc)}})
    return {}


def _missing_cookies(bundle: CookieBundle, names: list[str]) -> list[str]:
    """返回 names 中 bundle 缺失(或值为空)的 cookie 名;空=全齐(移植 bundleMissingCookies)。"""
    if not names:
        return []
    have = {c.name for c in bundle.cookies if (c.value or "").strip()}
    return [n for n in names if n not in have]


def _missing_any_cookie(bundle: CookieBundle, names: list[str]) -> list[str]:
    """Return no missing items when any configured non-empty cookie is present.

    If none match, return every configured candidate. This preserves OR semantics
    while giving desktop callers useful names for their "credentials incomplete"
    message. An empty configuration deliberately imposes no cookie requirement.
    """
    wanted = [name for name in names if name]
    if not wanted:
        return []
    have = {cookie.name for cookie in bundle.cookies if (cookie.value or "").strip()}
    return [] if any(name in have for name in wanted) else wanted


def _missing_cookie_groups(bundle: CookieBundle, groups: list[list[str]]) -> list[str]:
    """Return one non-sensitive label for each alternative cookie group not met."""
    have = {cookie.name for cookie in bundle.cookies if (cookie.value or "").strip()}
    missing: list[str] = []
    for group in groups:
        wanted = [name for name in group if name]
        if wanted and not any(name in have for name in wanted):
            missing.append("|".join(wanted))
    return missing
