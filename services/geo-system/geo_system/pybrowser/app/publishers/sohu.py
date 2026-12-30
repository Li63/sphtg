"""搜狐号(mp.sohu.com)自媒体浏览器发文 publisher(逐字节移植自 Go
internal/domain/platform/sohu/publisher.go)。

编辑器形态(2026-05 旧 Python 实测 + 2026-09 改版校准):
  - 进编辑器:mp.sohu.com 是 v4 SPA;旧 addarticle 直达地址现会落到已登录的“我的内容”页,
    必须在当前页点击黄色「发布内容」按钮进编辑器。站点根地址现为公开信息流,不能用作后台兜底。
  - 标题:普通受控 input `input[placeholder*="请输入标题"]`(5-72 字硬限);原生 value setter +
    dispatch input/change 注入(绕开 React/Vue 受控组件吃键)。
  - 正文:**Quill** 富文本(`.ql-editor[contenteditable=true]`)。企业端统一渲染并清洗后的
    HTML 仅合成 paste(text/html) 一次,让 clipboard 模块解析进 Delta model;
    纯 innerHTML 改 DOM 不更新 model,不能作为发文兜底。
  - 正文使用企业端统一渲染结果,不做搜狐专属 Markdown/标题降级;只替换需上传图片的 src。
  - 正文插图:合成 ClipboardEvent('paste') 喂图片文件给 Quill image handler、读回搜狐图床 CDN
    URL(protocol-relative `//res.mp.sohu.com/...` 补 https:)只替换图片 src;无本地文件或
    上传结果不明时在最终提交前停止。
  - 企业号:cookie 落地后可能先弹「选择账号登录」(accountSelect)矩阵号选择页;有绑定目标子
    账号则**唯一精确/唯一包含**定向选,无绑定时仅选唯一一张子账号卡片(点卡内 .login-btn「进入」,而非整卡)。
    目标子账号名来自 extra_config / cookies.extra[sohu_target_account_name] / localStorage
    currentAccount.name(加密 round-trip,用户不可编辑)。
  - 封面:搜狐封面**非强制**(无封面自动取正文首图),best-effort 上传,任一步失败只 log 跳过、
    绝不阻断发文。
  - 发布按钮:是 `<li>` 不是 `<button>` —— `li[report-attr*="content-button-commit"]`(用 :not
    排除「存草稿」的 commitdraft);二次确认走 element-ui `.el-dialog`。

风控:passport 重定向 / 未实名(addmoment / 文案)/ 短信验证墙(企业号选子账号)/ captcha /
封号,分别归类 8 码异常。须实名号才能发文章。

注:cookies/UA/14 段指纹/Client Hints 由常驻池在 context 级注入,localStorage/sessionStorage 由
api/publish 注入 —— 本 publisher **不重复注入** cookie/指纹,直接驱动页面(与 cnblogs 同)。

与 Go 的不可避免差异:
  - go-rod `page.Eval(js, a, b)` 多实参 → Playwright `page.evaluate(js, arg)` 单实参,JS 改成
    接收数组并在函数体解构(matrixSelectJS 等)。
  - 正文从 Go 传来的 Markdown 按企业端 marked/DOMPurify 配置渲染为 HTML；只向唯一验证的 Quill
    编辑器派发一次 HTML paste。当前流程不回读正文，也不验证平台最终保留的格式。
  - Go Run 内 ApplyCookies;Python 契约 cookie 已 context 级注入,**不再重复注入**。
  - 发布步骤通过 OnStep 回调同步；最终提交回调失败时禁止点击发布按钮。
"""

from __future__ import annotations

import asyncio
import base64
import hashlib
import json
import re
from collections.abc import Awaitable, Callable
from dataclasses import replace
from datetime import datetime, timezone
from pathlib import PurePath
from typing import TYPE_CHECKING
from urllib.parse import urlsplit, urlunsplit

from ..errors import (
    AccountBannedError,
    CaptchaError,
    ContentRejectedError,
    LoginRequiredError,
    PlatformDownError,
    PyBrowserError,
    RateLimitError,
    UnknownError,
)
from ..logging import get_logger
from ..schemas import Account, Article, PublishOpts, PublishResult
from ..publish_evidence import stable_post_id_from_url
from . import browserkit as bk
from . import formkit as fk
from ..portal_markdown import render_publish_body_html, reject_pending_inline_images
from . import registry
from .base import OnStep, Publisher, desktop_editor_prepared
from .healthcheck import check_authenticated_shell

if TYPE_CHECKING:
    from playwright.async_api import Page

_log = get_logger("publishers.sohu")

CODE = "sohu"

# 企业号「目标子账号名」在凭证里的存放键(随 cookie 一起 AES 加密入库、完整 round-trip 到
# publisher,天然不可被用户在后台编辑)。
SUB_ACCOUNT_EXTRA_KEY = "sohu_target_account_name"

# 默认线上 URL(测试可通过实例字段覆盖指向本地假编辑器)。
# 2026-09 改版后 https://mp.sohu.com/ 是公开信息流首页,即使创作中心 cookie 有效也会
# 显示“登录/注册”;账号探活和发文兜底都必须进入已登录的创作中心“我的内容”页。
_DEFAULT_HOME_URL = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
# 2026-09 改版后该旧直达地址会落到“我的内容”页,需再点黄色“发布内容”进入编辑器。
_DEFAULT_EDITOR_URL = (
    "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle?contentStatus=1"
)
_DEFAULT_MANAGE_URL = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"

# 关键 selector(旧 sohu.py 2026-05 实测)。
_TITLE_SELECTOR = (
    'input[placeholder*="请输入标题"],'
    'textarea[placeholder*="请输入标题"],'
    '[contenteditable="true"][data-placeholder*="请输入标题"],'
    '[contenteditable="true"][aria-label*="标题"]'
)
_QUILL_SELECTOR = '.ql-editor[contenteditable="true"]'
_BODY_SELECTORS = (_QUILL_SELECTOR,)
_BODY_MARKER = "data-geo-sohu-body"
_PUBLISH_BTN_SELECTOR = (
    'li[report-attr*="content-button-commit"]:not([report-attr*="commitdraft"])'
)

# 标题长度硬限(搜狐:5-72 字)。
_TITLE_MIN_LEN = 5
_TITLE_MAX_LEN = 72
_PUBLISH_RESULT_TIMEOUT_SECONDS = 90.0
_UNCERTAIN_CLICK_OBSERVE_SECONDS = 90.0
_REVIEW_PENDING_RELOAD_INTERVAL_SECONDS = 15.0
_REVIEW_PENDING_MAX_RELOADS = 5
_CHILD_BOUND_RULE_VERSIONS = frozenset({"2026-12-05.3", "2026-12-06.1", "2026-12-06.2"})


def _configured_url(current: str, route: str) -> str:
    """Keep an overridden test origin while applying a reviewed route."""
    base = urlsplit(current)
    configured = urlsplit(route)
    return urlunsplit((base.scheme, base.netloc, configured.path, configured.query, ""))

# The management route is also the pre-publish home.  It can prove acceptance
# only after this attempt leaves the editor as a result of the final click.
_MANAGEMENT_LIST_READY_JS = """() => [...document.querySelectorAll('li.content-item')]
    .some(el => el.getClientRects().length > 0 &&
        [...el.querySelectorAll('h3.title a[href]')].some(a => {
            try {
                const url = new URL(a.getAttribute('href'), location.href);
                return (url.origin === location.origin &&
                    /\\/articlepreview$/.test(url.pathname) &&
                    /^\\d+$/.test(url.searchParams.get('id') || '')) ||
                    (url.origin === 'https://www.sohu.com' &&
                    /^\\/a\\/\\d+_\\d+$/.test(url.pathname));
            } catch (_) { return false; }
        }))"""

# A generic management list is also the pre-submit landing page. Only a row
# bound to this attempt's accepted article ID, title and account can prove the
# automatic post-submit destination. Return the account ID only in memory.
_MATCH_SUBMITTED_LIST_JS = """({postId, title, maxRows, statusSelectors, allowTitlePrefix}) => {
    if (document.readyState !== 'complete') return null;
    const normalize = value => String(value || '').normalize('NFKC')
        .replace(/[\\s\\u200b\\u200c\\u200d\\ufeff]/g, '');
    const rows = [...document.querySelectorAll('li.content-item')]
        .filter(el => el.getClientRects().length > 0);
    const rowLimit = Number.isInteger(maxRows) && maxRows > 0 ? maxRows : 30;
    if (!rows.length || rows.length > rowLimit) return null;
    const pendingSelectors = Array.isArray(statusSelectors) && statusSelectors.length
        ? statusSelectors : ['.status-text-2'];
    const pendingStatus = row => pendingSelectors.some(selector => {
        try { return !!row.querySelector(selector); } catch (_) { return false; }
    });
    const matches = [], pending = [];
    for (const row of rows) {
        const links = [...row.querySelectorAll('h3.title a[href]')]
            .filter(el => el.getClientRects().length > 0);
        if (links.length !== 1) continue;
        const actualTitle = normalize(links[0].textContent).replace(/[...\u2026]+$/g, '');
        const expectedTitle = normalize(title);
        const titleMatches = actualTitle === expectedTitle ||
            (allowTitlePrefix === true && actualTitle.length >= 8 &&
             expectedTitle.startsWith(actualTitle));
        if (!titleMatches)
            continue;
        let url;
        try { url = new URL(links[0].getAttribute('href'), location.href); }
        catch (_) { continue; }
        let id = '', accountId = '';
        if (url.origin === location.origin &&
            /\\/articlepreview$/.test(url.pathname) &&
            pendingStatus(row)) {
            id = url.searchParams.get('id') || '';
            accountId = url.searchParams.get('accountId') || '';
        } else if (url.origin === 'https://www.sohu.com' &&
            !row.querySelector('[class*="status-text-"]')) {
            const match = /^\\/a\\/(\\d+)_(\\d+)$/.exec(url.pathname);
            if (match) [, id, accountId] = match;
        }
        if (id === postId && /^\\d+$/.test(accountId)) {
            if (url.origin === "https://www.sohu.com") matches.push(accountId);
            else pending.push(accountId);
        }
    }
    if (matches.length === 1 && pending.length === 0) return matches[0];
    if (pending.length === 1 && matches.length === 0) return `review_pending:${pending[0]}`;
    return null;
}"""
_MANAGEMENT_IDENTITY_JS = """() => {
    const names = [...document.querySelectorAll(
        '#header-user .user-name,.user-info-wrap .user-name,span.user-name'
    )].filter(el => !!el.getClientRects().length)
      .map(el => (el.innerText || '').trim()).filter(Boolean);
    const raw = sessionStorage.getItem('currentAccount');
    if (raw === null || !raw.trim()) return {state: 'missing', names};
    try {
        const account = JSON.parse(raw);
        if (!account || typeof account !== 'object' || Array.isArray(account))
            return {state: 'malformed', names};
        return {state: 'ready', id: String(account.id ?? ''),
            name: String(account.name ?? account.nickName ?? '').trim(), names};
    } catch (_) { return {state: 'malformed', names}; }
}"""
_SCOPED_SUBMIT_ERROR_JS = r"""() => {
    const visible = el => el && el.getClientRects().length > 0;
    const scopes = '.el-message--error,.el-notification--error,[role="alert"],.el-dialog';
    return [...document.querySelectorAll(scopes)].some(el => {
        if (!visible(el)) return false;
        const text = (el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim();
        return text.length <= 160 &&
            /(发布失败|提交失败|操作过于频繁|内容包含敏感词|存在违规|标题不能为空|正文不能为空|验证码|安全验证)/.test(text);
    });
}"""


def _verified_quill_editor(editor: fk.DetectedEditor | None) -> bool:
    """The HTML write path is valid only for the dedicated Quill node.

    ``resolve_body_editor`` may return a generic textarea or another rich
    editor when the platform changes modes. A visible Markdown hint alone is
    insufficient evidence that raw Markdown is the editor's storage format.
    """
    return editor is not None and getattr(editor, "priority", "") == "dedicated"


def _is_public_home_url(url: str) -> bool:
    """The public feed is never a valid Sohu creator/editor landing page."""
    parsed = urlsplit(url or "")
    return parsed.hostname == "mp.sohu.com" and parsed.path in {"", "/"}


def _is_private_management_url(url: str) -> bool:
    """Only the fixed creator management route can prove Sohu health."""
    try:
        parsed = urlsplit(url or "")
    except ValueError:
        return False
    return (
        parsed.scheme == "https"
        and parsed.hostname == "mp.sohu.com"
        and parsed.path.rstrip("/") == "/mpfe/v4/contentManagement/first/page"
    )


def _navigation_route_class(url: str) -> str:
    """Classify a route without persisting its path, query, or fragment."""
    try:
        parsed = urlsplit(url or "")
        if not parsed.scheme or not parsed.hostname:
            return "probe_error"
        if _is_public_home_url(url):
            return "public_home"
        if parsed.hostname == "passport.sohu.com":
            return "passport"
        if parsed.hostname != "mp.sohu.com":
            return "other"
        if parsed.path.startswith("/mpfe/v4/contentManagement/news/addarticle"):
            return "creator_editor"
        if parsed.path.startswith("/mpfe/v4/contentManagement/first/page"):
            return "creator_management"
        return "creator_other"
    except Exception:  # noqa: BLE001 - diagnostics must not change navigation
        return "probe_error"


def _navigation_status_class(response: object | None) -> str:
    if response is None:
        return "none"
    try:
        status = response.status
    except Exception:  # noqa: BLE001 - response may be detached
        return "probe_error"
    if type(status) is not int:
        return "probe_error"
    if 200 <= status < 300:
        return "2xx"
    if 300 <= status < 400:
        return "3xx"
    if 400 <= status < 500:
        return "4xx"
    if 500 <= status < 600:
        return "5xx"
    return "other"


def _log_navigation_failure(
    page: "Page", *, target: str, response: object | None = None,
    exception: Exception | None = None,
) -> None:
    """Emit fixed enums only after a failed creator navigation."""
    if target not in {"editor", "management"}:
        return
    exception_class = "none" if exception is None else (
        "timeout" if type(exception).__name__ == "TimeoutError" else "other"
    )
    try:
        try:
            current_url = page.url
        except Exception:  # noqa: BLE001 - page may be closing
            current_url = ""
        route = _navigation_route_class(current_url)
        status = _navigation_status_class(response)
        bk.mark_sohu_navigation_leg(
            target, "probe_error" if exception is not None else route,
            "none" if exception is not None else status,
        )
        for label in (
            f"sohu_nav_target_{target}",
            f"sohu_nav_final_{route}",
            f"sohu_nav_goto_status_{status}",
            f"sohu_nav_exception_{exception_class}",
        ):
            _log.info("sohu editor navigation failed", extra={"fields": {"strategy": label}})
    except Exception:  # noqa: BLE001 - retain the original page failure
        pass


def _mark_editor_navigation_result(result: str) -> None:
    """Report only a fixed navigation outcome through the shared diagnostic hook."""
    if result not in {
        "public_home", "login_page", "account_selection",
        "resource_stalled", "title_missing", "navigation_error",
        "editor_ready",
    }:
        raise ValueError("invalid Sohu navigation result")
    marker = getattr(bk, "mark_editor_navigation_result", None)
    if marker is not None:
        marker(result)
    substage = {
        "public_home": "public_home",
        "login_page": "login_challenge",
        "account_selection": "account_selection",
        "resource_stalled": "editor_load_timeout",
        "title_missing": "editor_load_timeout",
    }.get(result)
    failure_marker = getattr(bk, "mark_failure_substage", None)
    if substage is not None and failure_marker is not None:
        failure_marker(substage)

# ── 风控文案/DOM 模式(JS 正则字面;旧 sohu.py 实测词表)──────────────────────────
_CAPTCHA_TEXT_PATTERN = "安全验证|请完成验证|请按住滑块|拖动滑块|向右滑动|环境异常|异常登录|为了您的账号安全"
_BAN_TEXT_PATTERN = "账号已封禁|账号被封|账号已被封禁|暂停使用|账号异常|申诉解封|禁止登录|账号已被冻结"
_UNVERIFIED_TEXT_PATTERN = "您的账号未实名|立即实名认证|仅支持发布动态|未实名认证|请先完成实名"
_CAPTCHA_DOM_SELECTOR = (
    '[class*="captcha"],[class*="Captcha"],[class*="slide-verify"],[class*="verify-img"]'
)
# 短信验证墙(企业号在新会话里选子账号=新登录会触发,机器无法自动完成)。
_SMS_VERIFY_TEXT_PATTERN = "完成短信验证|短信验证|为保障您的账号安全"
# 企业号「选择账号登录」页标题文案 + 独立 URL token。
_ACCOUNT_SELECT_HEADING_PATTERN = "选择账号登录|选择登录账号|选择要?登录的账号"
_ACCOUNT_SELECT_URL_TOKEN = "accountSelect"
# 兴趣认证过期(部分搜狐号须更新兴趣认证后才开放发文入口)。
_INTEREST_CERT_EXPIRED_PATTERN = "兴趣认证已过期|完成兴趣认证|更新兴趣认证"
_LOGIN_PAGE_TEXT_PATTERN = (
    "登录搜狐号|扫码登录|密码登录|手机验证码登录|请先登录|登录后进入创作中心"
)

# 腾讯防水墙(turing.captcha.gtimg.com)可见判定:搜狐后台**默认预载**该 iframe(隐藏态
# opacity:0 / top:-1e6px),故只在**真正弹出可见**时才判为 captcha(否则每次发文都会误伤)。
_TENCENT_CAPTCHA_VISIBLE_JS = r"""() => {
    const nodes = document.querySelectorAll('#tcaptcha_transform_dy,#tcaptcha_transform,#tcaptcha_iframe_dy,iframe[src*="turing.captcha"]');
    for (const el of nodes) {
        const cs = getComputedStyle(el);
        const r = el.getBoundingClientRect();
        const op = parseFloat(cs.opacity || '1');
        if (cs.display !== 'none' && cs.visibility !== 'hidden' && op > 0.05
            && r.top > -10000 && r.width > 80 && r.height > 80) return true;
    }
    return false;
}"""


# ── JS 片段(go-rod 多实参 → Playwright 单实参数组解构)──────────────────────────

# 标题受控 input 注入。
_TITLE_JS = """(args) => {
    const sel = args[0], val = args[1];
    const visible = (node) => !!node && node.offsetParent !== null;
    const el = [...document.querySelectorAll(sel)].find(visible);
    if (!el) return '';
    el.focus();
    if (el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) {
        const proto = el instanceof HTMLTextAreaElement
            ? window.HTMLTextAreaElement.prototype : window.HTMLInputElement.prototype;
        const set = Object.getOwnPropertyDescriptor(proto, 'value').set;
        set.call(el, val);
    } else {
        el.textContent = val;
    }
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
    return el.value || el.textContent || '';
}"""

# Quill 三条互相独立的结构化写入路径；任何路径都不得改用纯文本。
_SET_QUILL_API_JS = """(args) => {
    const sel = args[0], html = args[1];
    const el = document.querySelector(sel);
    if (!el) return false;
    el.focus();
    const q = (window.Quill && window.Quill.find && window.Quill.find(el)) || el.__quill || null;
    if (q && q.clipboard && q.clipboard.dangerouslyPasteHTML) {
        try { q.clipboard.dangerouslyPasteHTML(0, html, 'api'); return true; } catch (e) {}
    }
    return false;
}"""

_PASTE_QUILL_HTML_JS = """(args) => {
    const sel = args[0], html = args[1];
    const el = document.querySelector(sel);
    if (!el) return false;
    el.focus();
    try {
        const dt = new DataTransfer();
        dt.setData('text/html', html);
        dt.setData('text/plain', '');
        const evt = new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true });
        Object.defineProperty(evt, 'clipboardData', { value: dt });
        el.dispatchEvent(evt);
        // A synthetic event reaching the DOM is not proof that the editor
        // accepted it. Quill's paste handler cancels a handled paste.
        return evt.defaultPrevented;
    } catch (e) { return false; }
}"""

_READ_QUILL_MODEL_HTML_JS = """(sel) => {
    const editors = [...document.querySelectorAll(sel)].filter(el => el.getClientRects().length);
    if (editors.length !== 1) return null;
    const el = editors[0];
    const q = (window.Quill?.find?.(el)) || el.__quill;
    if (!q) {
        // The current Sohu editor exposes a Quill-shaped DOM but no public
        // instance. Its own save state and complete ordered DOM are the only
        // available readback. Never use DOM to overrule a partial Delta.
        const clone = el.cloneNode(true);
        for (const widget of clone.querySelectorAll('.ql-image-container')) {
            const images = widget.querySelectorAll('img');
            if (images.length !== 1) return null;
            widget.replaceWith(images[0].cloneNode(false));
        }
        if (clone.querySelector('script,style,iframe,button,input,textarea')) return null;
        return '<div>' + clone.innerHTML + '</div>';
    }
    if (typeof q.getContents !== 'function' || q.root !== el) return null;
    const delta = q.getContents();
    if (!Array.isArray(delta?.ops)) return null;
    const escape = s => s.replace(/&/g,'&amp;').replace(/</g,'&lt;')
        .replace(/>/g,'&gt;').replace(/"/g,'&quot;');
    const imageKey = value => {
        try {
            const url = new URL(value, location.href);
            return url.protocol === 'https:' ? url.origin + url.pathname : '';
        } catch (_) { return ''; }
    };
    const modelImages = [];
    const domImageNodes = [...el.querySelectorAll('img')];
    const fragments = [];
    for (const op of delta.ops) {
        if (typeof op?.insert === 'string') {
            fragments.push(escape(op.insert));
        } else if (op?.insert && typeof op.insert === 'object'
                   && typeof op.insert.image === 'string') {
            const key = imageKey(op.insert.image);
            if (!key) return null;
            modelImages.push(key);
            const domImage = domImageNodes[modelImages.length - 1];
            if (!domImage) return null;
            fragments.push('<img src="' + escape(op.insert.image) +
                '" alt="' + escape(domImage.alt || '') + '">');
        } else {
            return null;
        }
    }
    const domImages = domImageNodes.map(img =>
        imageKey(img.currentSrc || img.src || ''));
    if (modelImages.length !== domImages.length ||
        modelImages.some((key, index) => !key || key !== domImages[index]))
        return null;
    return '<div>' + fragments.join('') + '</div>';
}"""

_REPLACE_QUILL_MODEL_JS = """(args) => {
    const [sel, html] = args;
    const editors = [...document.querySelectorAll(sel)].filter(el => el.getClientRects().length);
    if (editors.length !== 1) return false;
    const el = editors[0];
    const q = (window.Quill?.find?.(el)) || el.__quill;
    if (!q || q.root !== el || typeof q.setContents !== 'function' || !q.clipboard?.convert) return false;
    try {
        const plain = new DOMParser().parseFromString(html, 'text/html').body.textContent || '';
        const norm = s => String(s || '').normalize('NFKC').replace(/[\\s\\u200B-\\u200D\\uFEFF]/g, '');
        const matches = d => Array.isArray(d?.ops) &&
            norm(d.ops.map(op => typeof op.insert === 'string' ? op.insert : '').join('')) === norm(plain);
        let delta = null;
        try { delta = q.clipboard.convert({html, text: plain}); } catch (_) {}
        if (!matches(delta)) {
            try { delta = q.clipboard.convert(html); } catch (_) { return false; }
        }
        if (!matches(delta)) return false;
        q.setContents(delta, 'api');
        return true;
    } catch (e) { return false; }
}"""

_QUILL_DOM_INPUT_JS = """(args) => {
    const sel = args[0], html = args[1];
    const el = document.querySelector(sel);
    if (!el) return false;
    el.focus();
    const range=document.createRange();range.selectNodeContents(el);range.deleteContents();
    range.insertNode(range.createContextualFragment(html));
    el.classList.remove('ql-blank');
    el.dispatchEvent(new InputEvent('input', { bubbles: true, inputType:'insertFromPaste' }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
    return true;
}"""

_CLEAR_QUILL_JS = """(sel) => {
    const el=document.querySelector(sel);if(!el)return false;
    const q=(window.Quill&&window.Quill.find&&window.Quill.find(el))||el.__quill||null;
    try{
        if(q&&q.setContents){q.setContents([], 'api');return true;}
        el.focus();document.execCommand('selectAll',false,null);document.execCommand('delete',false,null);
        el.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'deleteContentBackward'}));
        return true;
    }catch(e){return false;}
}"""


# 合成 paste 把本地图喂给 Quill image handler。
_PASTE_IMAGE_JS = """(args) => {
    const sel = args[0], b64 = args[1], mime = args[2], name = args[3];
    const el = document.querySelector(sel);
    if (!el) return 'no-editor';
    const before = new Set();
    el.querySelectorAll('img').forEach(im => { const s = im.getAttribute('src') || im.src || ''; if (s) before.add(s); });
    window.__geoSohuBeforeImgs = before;
    const arr = Uint8Array.from(atob(b64), c => c.charCodeAt(0));
    const file = new File([arr], name, { type: mime });
    const dt = new DataTransfer();
    dt.items.add(file);
    const evt = new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true });
    Object.defineProperty(evt, 'clipboardData', { value: dt });
    el.focus();
    el.dispatchEvent(evt);
    return 'ok';
}"""

# 轮询读回"新出现且是 http(s)// CDN"的 img src(拒 data: base64)。
_READ_NEW_IMG_JS = """(sel) => {
    const el = document.querySelector(sel);
    if (!el) return '';
    const before = window.__geoSohuBeforeImgs || new Set();
    for (const im of el.querySelectorAll('img')) {
        const s = im.getAttribute('src') || im.src || '';
        if (!s || before.has(s)) continue;
        if (s.startsWith('http') || s.startsWith('//')) return s;
    }
    return '';
}"""

# 删掉临时 paste 图(连同只含它的空段)。
_DEL_IMG_JS = """(args) => {
    const sel = args[0], url = args[1];
    const el = document.querySelector(sel);
    if (!el) return;
    el.querySelectorAll('img').forEach(im => {
        const s = im.getAttribute('src') || im.src || '';
        if (s === url) {
            const box = im.closest('p,div');
            im.remove();
            if (box && !(box.textContent || '').trim() && !box.querySelector('img')) box.remove();
        }
    });
}"""

# 摘要 textarea 注入。
_SUMMARY_JS = """(val) => {
    const el = document.querySelector('textarea.abstract-main-textarea') || document.querySelector('textarea[placeholder*="摘要"]');
    if (!el) return 'no-summary';
    el.focus();
    const set = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value').set;
    set.call(el, val);
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
    return 'ok';
}"""

# 封面入口(「上传图片」/已设封面时「编辑封面」双态)。
_COVER_OPEN_JS = """() => {
    const b = document.querySelector('.cover-button');
    if (!b) return '';
    b.scrollIntoView({block:'center'});
    const leaf = [...b.querySelectorAll('*')].find(e =>
        e.childElementCount === 0 && /上传图片|编辑封面/.test((e.textContent||'').trim()));
    (leaf || b).click();
    return 'opened';
}"""

# 封面弹窗:等图床回填 → 切「本地上传」tab → 点 tile 选中。
_COVER_SELECT_JS = """() => {
    const dlg = [...document.querySelectorAll('.el-dialog')].find(d => d.offsetParent !== null);
    if (!dlg) return 'dialog-gone';
    const cdn = /res\\.mp\\.sohu\\.com|sohucs/;
    const vis = [...dlg.querySelectorAll('img')].find(i => cdn.test(i.src||'') && i.offsetParent !== null);
    if (vis) { (vis.closest('.img-wrapper,li,[class*=item]') || vis).click(); return 'selected'; }
    if (![...dlg.querySelectorAll('img')].some(i => cdn.test(i.src||''))) return 'uploading';
    const tab = [...dlg.querySelectorAll('*')].find(e => e.childElementCount === 0 && (e.textContent||'').trim() === '本地上传');
    if (tab) tab.click();
    return 'tab-switched';
}"""

_COVER_SELECT_UNIQUE_JS = """() => {
    const dialogs = [...document.querySelectorAll('.el-dialog[role="dialog"]')]
        .filter(d => d.offsetParent !== null);
    if (dialogs.length !== 1) return 'dialog-gone';
    const images = [...dialogs[0].querySelectorAll('img')].filter(i =>
        /res\\.mp\\.sohu\\.com|sohucs/.test(i.src || '') && i.offsetParent !== null);
    if (images.length > 1) return 'ambiguous';
    if (images.length === 0) return 'uploading';
    (images[0].closest('.img-wrapper,li,[class*=item]') || images[0]).click();
    return 'selected';
}"""

# 封面「确定」(p.button.positive-button;未选图时是 disable-button)。
_COVER_CONFIRM_JS = """() => {
    const btn = [...document.querySelectorAll('.el-dialog p.button,.el-dialog button')].find(e =>
        (e.textContent||'').trim() === '确定' && e.offsetParent !== null && /positive/.test(String(e.className)));
    if (!btn) return false;
    btn.click();
    return true;
}"""

# 封面区回填校验。
_COVER_FILLED_JS = (
    "() => { const pc = document.querySelector('.pic-cover'); "
    "return !!(pc && pc.offsetParent !== null && /sohu/.test(String(pc.style.backgroundImage))); }"
)

# 关封面弹窗(取消/X)。
_COVER_DISMISS_JS = """() => {
    const dlg = [...document.querySelectorAll('.el-dialog')].find(d => d.offsetParent !== null);
    if (!dlg) return true;
    const cancel = [...dlg.querySelectorAll('p.button,button')].find(e => (e.textContent||'').trim() === '取消' && e.offsetParent !== null);
    if (cancel) { cancel.click(); return true; }
    const x = dlg.querySelector('.el-dialog__headerbtn,.el-dialog__close');
    if (x) { x.click(); }
    return true;
}"""

# 合成 click 发布 li。
_CLICK_SEL_JS = "(sel) => { const b = document.querySelector(sel); if (!b) return false; b.click(); return true; }"

_SELECT_CREATION_DECLARATION_JS = r"""(target) => {
    const norm = (v) => String(v || '').replace(/\s+/g, '');
    const visible = (el) => !!el && el.offsetParent !== null;
    const all = [...document.querySelectorAll('section,div,li,label,span,p,h1,h2,h3,h4,h5,h6')];
    const heading = all.find((el) => visible(el) && norm(el.innerText || el.textContent) === '创作声明');
    if (!heading) return 'missing-section';
    let scope = heading;
    for (let i = 0; i < 10 && scope; i++, scope = scope.parentElement) {
        const text = norm(scope.innerText || scope.textContent);
        if (text.includes('无需声明') && text.includes('含有AI生成内容')) break;
    }
    if (!scope) return 'missing-section';
    const candidates = [...scope.querySelectorAll('label,span,div,li,p')]
        .filter((el) => visible(el) && norm(el.innerText || el.textContent) === target)
        .sort((a, b) => a.children.length - b.children.length);
    const textEl = candidates[0];
    if (!textEl) return 'missing-option';
    let clickable = textEl.closest('label,[role="radio"]');
    if (!clickable || !scope.contains(clickable)) {
        clickable = textEl;
        for (let i = 0; i < 4 && clickable && clickable !== scope; i++, clickable = clickable.parentElement) {
            if (clickable.querySelector && clickable.querySelector('input[type="radio"],[role="radio"],[class*="radio"]')) break;
        }
    }
    const host = clickable && scope.contains(clickable) ? clickable : textEl;
    const input = host.matches && host.matches('input[type="radio"]')
        ? host : host.querySelector && host.querySelector('input[type="radio"]');
    if (input && input.checked) return 'selected';
    try { (input || host).click(); } catch (_) { return 'click-failed'; }
    return 'clicked';
}"""

_VERIFY_CREATION_DECLARATION_JS = r"""(target) => {
    const norm = (v) => String(v || '').replace(/\s+/g, '');
    const visible = (el) => !!el && el.offsetParent !== null;
    const all = [...document.querySelectorAll('section,div,li,label,span,p,h1,h2,h3,h4,h5,h6')];
    const heading = all.find((el) => visible(el) && norm(el.innerText || el.textContent) === '创作声明');
    if (!heading) return false;
    let scope = heading;
    for (let i = 0; i < 10 && scope; i++, scope = scope.parentElement) {
        const text = norm(scope.innerText || scope.textContent);
        if (text.includes('无需声明') && text.includes('含有AI生成内容')) break;
    }
    if (!scope) return false;
    const textEl = [...scope.querySelectorAll('label,span,div,li,p')]
        .filter((el) => visible(el) && norm(el.innerText || el.textContent) === target)
        .sort((a, b) => a.children.length - b.children.length)[0];
    if (!textEl) return false;
    for (let el = textEl, i = 0; el && scope.contains(el) && i < 6; el = el.parentElement, i++) {
        const input = el.matches && el.matches('input[type="radio"]') ? el : el.querySelector && el.querySelector('input[type="radio"]');
        if (input && input.checked) return true;
        if (el.getAttribute && el.getAttribute('aria-checked') === 'true') return true;
        if (/(^|\s)(is-checked|checked|selected|active)(\s|$)/i.test(String(el.className || ''))) return true;
    }
    return false;
}"""

# 关新手引导浮层(绝不碰 .el-dialog 发布二次确认弹窗)。
_DISMISS_OVERLAYS_JS = """() => {
    document.querySelectorAll('button,[class*="btn"],[role="button"]').forEach(el => {
        const t = (el.textContent || '').trim();
        if (t === '我知道了' || t === '知道了' || t === '跳过' || t === '下次再说' || t === '暂不' || t === '不再提示' || t === '知道啦') {
            try { el.click(); } catch (e) {}
        }
    });
    document.querySelectorAll('[class*="guide-mask"],[class*="guide-overlay"],[class*="newbie"],[class*="driver-overlay"]').forEach(el => {
        try { el.remove(); } catch (e) {}
    });
    return true;
}"""

def _editor_count_bucket(value: object) -> str:
    if type(value) is not int or value < 0:
        return "probe_error"
    return "2_plus" if value >= 2 else str(value)


# Count only visible nodes; never return labels, DOM, URLs, or article data.
_PUBLISH_ENTRY_COUNT_JS = """() => {
    const visible = e => !!e && e.getClientRects().length > 0;
    const norm = s => String(s || '').replace(/\\s+/g, ' ').trim();
    const labels = new Set(['发布内容', '发布文章', '写文章', '创作文章']);
    const direct = [...document.querySelectorAll(
        'button[report-attr*="content-button-publish"],a[href*="news/addarticle"],a[href*="contentManagement/news/addarticle"]'
    )].filter(visible);
    const text = [...document.querySelectorAll('button,a,[role="button"],.el-button,div,li,span')]
        .filter(e => visible(e) && labels.has(norm(e.textContent)) &&
            !direct.some(d => d === e || d.contains(e)));
    const leaves = text.filter(e => !text.some(child => child !== e && e.contains(child)));
    return new Set([...direct, ...leaves]).size;
}"""

_PAGE_LEG_DOM_JS = """({title}) => {
    const visible = e => !!e && e.getClientRects().length > 0 &&
        getComputedStyle(e).visibility !== 'hidden';
    const body = document.body;
    let root = 'no_body';
    if (body) {
        const app = document.querySelector('#app,#root,[data-reactroot],.app-root');
        if (app) root = [...app.querySelectorAll('*')].some(visible)
            ? 'root_mounted' : 'root_empty';
        else root = [...body.children].some(visible) ? 'body_mounted' : 'empty_body';
    }
    return {
        root: root,
        frames: document.querySelectorAll('iframe').length,
        titles: [...document.querySelectorAll(title)].filter(visible).length,
    };
}"""

_EDITOR_SURFACE_COUNT_JS = """({title, body}) => {
    const visible = e => !!e && e.getClientRects().length > 0 &&
        getComputedStyle(e).visibility !== 'hidden';
    return [
        [...document.querySelectorAll(title)].filter(visible).length,
        [...document.querySelectorAll(body)].filter(visible).length,
    ];
}"""


# 创作中心“发布内容”入口(轮询等异步渲染再点)。新版按钮已移除旧 report-attr,
# 因此同一轮优先按属性、随后按可见且文案精确等于“发布内容”的可点元素定位。
_PUBLISH_ENTRY_JS = """(rules = {}) => {
    rules = rules || {};
    const visible = e => !!e && e.getClientRects().length > 0 &&
        getComputedStyle(e).visibility !== 'hidden';
    const direct = [...document.querySelectorAll(rules.directSelector ||
        'button[report-attr*="content-button-publish"],a[href*="news/addarticle"],a[href*="contentManagement/news/addarticle"]'
    )].filter(visible);
    if (direct.length > 1) return 'wait';
    if (direct.length === 1) {
        try { direct[0].click(); return 'direct-entry'; } catch (_) { return 'wait'; }
    }
    const norm = s => String(s || '').replace(/\\s+/g, ' ').trim();
    const labels = new Set(rules.exactVisibleLabels || ['发布内容', '发布文章', '写文章', '创作文章']);
    const cands = [...document.querySelectorAll('button,a,[role="button"],.el-button,div,li,span')]
        .filter(e => visible(e) && labels.has(norm(e.textContent)));
    const leaves = cands.filter(e => !cands.some(child => child !== e && e.contains(child)));
    if (leaves.length === 1) {
        try { leaves[0].click(); return 'text-entry'; } catch (_) { return 'wait'; }
    }
    return 'wait';
}"""

_PUBLISH_ENTRY_FALLBACK_JS = """() => {
    const labels = /^(发布内容|发布文章|写文章|创作文章)$/;
    const cands = [...document.querySelectorAll('button,a,[role="button"],.el-button,div,li,span')]
        .filter(e => e.getClientRects().length > 0 &&
            getComputedStyle(e).visibility !== 'hidden' &&
            labels.test((e.textContent || '').replace(/\\s+/g, '').trim()));
    const leaves = cands.filter(e => !cands.some(child => child !== e && e.contains(child)));
    if (leaves.length === 1) {
        try { leaves[0].click(); return true; } catch (_) { return false; }
    }
    return false;
}"""

# 最终确认只能绑定一个可见确认面板内的唯一语义按钮。禁止裸「确认/确定」和
# 全页 div/span 扫描，否则可能误点封面、声明或其它设置弹窗。
_PROBE_PUBLISH_CONFIRM_JS = """() => {
    const visible = e => e && e.offsetParent !== null;
    const enabled = e => !(e.disabled || e.getAttribute('aria-disabled') === 'true' || /\\bdisabled\\b/i.test(String(e.className)));
    const dialogs = [...document.querySelectorAll('.el-dialog,.el-message-box,[role="dialog"]')].filter(visible);
    for (const e of document.querySelectorAll('[data-geo-sohu-publish-confirm]')) e.removeAttribute('data-geo-sohu-publish-confirm');
    if (!dialogs.length) return 'absent';
    if (dialogs.length !== 1) return 'ambiguous';
    const labels = new Set(['确认发布', '确定发布', '继续发布']);
    const buttons = [...dialogs[0].querySelectorAll('button,[role="button"],.el-button')]
        .filter(e => visible(e) && enabled(e) && labels.has((e.textContent || '').replace(/\\s+/g, '').trim()));
    if (buttons.length !== 1) return buttons.length ? 'ambiguous' : 'absent';
    buttons[0].setAttribute('data-geo-sohu-publish-confirm', '1');
    return 'ready';
}"""

_CLICK_MARKED_PUBLISH_CONFIRM_JS = """() => {
    const buttons = [...document.querySelectorAll('[data-geo-sohu-publish-confirm="1"]')]
        .filter(e => e.offsetParent !== null);
    if (buttons.length !== 1) return false;
    buttons[0].removeAttribute('data-geo-sohu-publish-confirm');
    buttons[0].click();
    return true;
}"""

# 文档内 body innerText 正则命中(等价 Go page.HasR("*", pattern))。
_BODY_REGEX_TEST_JS = (
    "(pat) => { try { return new RegExp(pat).test((document.body && document.body.innerText) || ''); } "
    "catch (e) { return false; } }"
)

# 企业号「选择账号登录」页检测 + 唯一子账号选择。先 dry 观察稳定卡片集合，
# 再用同一 JS 单次点击；账号名只在页面内匹配，不返回到日志。
_MATRIX_SELECT_JS = r"""(args) => {
    const target = args[0], dry = args[1];
    const norm = s => (s || '').replace(/\s+/g, ' ').trim();
    const onSelect = /accountSelect/i.test(location.href || '') ||
        /选择账号登录|选择登录账号|选择要?登录的账号/.test(norm(document.body && document.body.innerText));
    if (!onSelect) return JSON.stringify({screen:false});
    const isVis = el => {
        if (!el || el.offsetParent === null) return false;
        const rc = el.getBoundingClientRect();
        return rc.width > 0 && rc.height > 0;
    };
    let list = [...document.querySelectorAll('.account-item')].filter(isVis);
    if (!list.length) {
        const cardSet = new Set(), cards = [];
        [...document.querySelectorAll('img')].filter(im => {
            if (!isVis(im)) return false;
            const rc = im.getBoundingClientRect();
            return rc.width >= 16 && rc.width <= 160 && rc.height >= 16 && rc.height <= 160;
        }).forEach(im => {
            let el = im.parentElement, card = null;
            for (let i = 0; i < 7 && el && el !== document.body; i++, el = el.parentElement) {
                const rc = el.getBoundingClientRect();
                const t = norm(el.textContent);
                if (t && t.length <= 120 && el.querySelectorAll('img').length === 1 &&
                    rc.width >= 90 && rc.width <= 640 && rc.height >= 32 && rc.height <= 260) {
                    card = el; break;
                }
            }
            if (card && !cardSet.has(card)) { cardSet.add(card); cards.push(card); }
        });
        list = cards.filter(isVis);
    }
    if (!list.length) return JSON.stringify({screen:true, cards:0});
    list.sort((a,b) => (a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING) ? -1 : 1);
    const nameOf = c => {
        const n = c.querySelector('.account-item-title-name');
        return norm((n && n.textContent) || c.textContent);
    };
    const names = list.map(nameOf);
    let idx = -1, matched = false;
    const tn = norm(target || '');
    if (tn) {
        const exact = names.map((n, i) => norm(n) === tn ? i : -1).filter(i => i >= 0);
        if (exact.length === 1) idx = exact[0];
        if (exact.length === 0) {
            const cand = [];
            names.forEach((n, i) => { const nn = norm(n); if (nn && nn.indexOf(tn) >= 0) cand.push(i); });
            if (cand.length === 1) idx = cand[0];
        }
        matched = idx >= 0;
        if (!matched) return JSON.stringify({screen:true, cards:list.length, matched:false});
    } else {
        if (list.length !== 1) return JSON.stringify({screen:true, cards:list.length, matched:false});
        idx = 0;
        matched = true;
    }
    const card = list[idx];
    const clickTarget = card.querySelector('.login-btn')
        || [...card.querySelectorAll('*')].find(e => norm(e.textContent) === '进入')
        || card;
    const clicked = (clickTarget === card ? 'card' : 'login-btn');
    if (!dry) {
        try { card.scrollIntoView({block:'center'}); } catch (e) {}
        try { clickTarget.click(); } catch (e) {}
    }
    return JSON.stringify({screen:true, cards:list.length, matched:matched, clicked:clicked});
}"""


def _now_iso() -> str:
    return datetime.now(timezone.utc).isoformat()


def _image_sequence_matches(
    expected: bk.StructureSummary, actual: bk.StructureSummary,
) -> bool:
    if expected.image != actual.image:
        return False
    if expected.image == 0:
        return True
    return bool(
        expected.image_order_fingerprint
        and expected.image_order_fingerprint == actual.image_order_fingerprint
        and expected.image_anchor_fingerprint
        == actual.image_anchor_fingerprint
    )


class SohuPublisher(Publisher):
    """搜狐号适配器。"""

    code = CODE

    def __init__(self) -> None:
        # 默认线上;测试覆盖成本地假编辑器服务地址。
        self.editor_url = _DEFAULT_EDITOR_URL
        self.home_url = _DEFAULT_HOME_URL
        self.manage_url = _DEFAULT_MANAGE_URL
        self._accepted_post_id = ""
        self._accepted_account_id = ""
        self._post_submit_classification = "not_checked"
        self._reloading_management_list = False
        self._last_management_names_present = True
        self._body_write_result: bk.BodyWriteResult | None = None
        self._body_editor_root = None
        self._body_editor_selector = ""
        self._online_rules_enabled = False
        self._v2_rules_enabled = False
        self._online_page_rules: dict | None = None
        self._v2_identity_initial_verified = False
        self._v2_identity_final_verified = False
        self._online_matrix_name = ""
        self._online_matrix_child_id = ""
        self._online_child_binding_persisted = False
        self._online_parent_storage = ""
        self._online_account_label = ""
        self._online_subject_hash = ""
        self._online_runtime_target_allowed = False
        self._pending_matrix_name = ""
        self._pending_parent_storage = ""
        self._online_expected_body_html = ""
        self._online_expected_title = ""
        self._final_submit_attempted = False
        self._sohu_editor_tab_ids_before: set[int] | None = None
        self._sohu_entry_clicked = False

    def _child_binding_enabled(self) -> bool:
        rules = self._online_page_rules or {}
        return bool(
            self._v2_rules_enabled
            or rules.get("rules_version") in _CHILD_BOUND_RULE_VERSIONS
        )

    def _v2_selectors(self, name: str) -> tuple[str, ...]:
        if not self._v2_rules_enabled or self._online_page_rules is None:
            return ()
        values = self._online_page_rules.get("selectors", {}).get(name, [])
        return tuple(value for value in values if isinstance(value, str) and value)

    def _v2_labels(self, name: str) -> tuple[str, ...]:
        if not self._v2_rules_enabled or self._online_page_rules is None:
            return ()
        values = self._online_page_rules.get("labels", {}).get(name, [])
        return tuple(value for value in values if isinstance(value, str) and value)

    def _v2_timeout(self, name: str, default: float) -> float:
        if not self._v2_rules_enabled or self._online_page_rules is None:
            return default
        value = self._online_page_rules.get("timeouts", {}).get(name, default)
        return float(value) if isinstance(value, (int, float)) else default

    def _title_selectors(self) -> tuple[str, ...]:
        if self._v2_rules_enabled:
            return self._v2_selectors("title")
        if self._online_rules_enabled and self._online_page_rules is not None:
            return (self._online_page_rules["fields"]["title"]["locator"],)
        return (_TITLE_SELECTOR,)

    async def _first_visible_configured(
        self, page: "Page", selectors: tuple[str, ...],
        *, labels: tuple[str, ...] = (), enabled: bool = False,
    ):
        """Resolve the first visible configured fallback, ignoring hidden twins."""
        normalized_labels = {
            re.sub(r"[\s\u200b\u200c\u200d\ufeff]+", "", label)
            for label in labels
        }
        for selector in selectors:
            try:
                candidates = page.locator(selector)
                count = await candidates.count()
                visible_matches = []
                for index in range(count):
                    candidate = candidates.nth(index) if count > 1 else candidates
                    if not await candidate.is_visible():
                        continue
                    if enabled and not await candidate.is_enabled():
                        continue
                    if normalized_labels:
                        text = re.sub(
                            r"[\s\u200b\u200c\u200d\ufeff]+", "",
                            await candidate.inner_text(),
                        )
                        if text not in normalized_labels:
                            continue
                    visible_matches.append(candidate)
                if len(visible_matches) == 1:
                    return visible_matches[0]
                if len(visible_matches) > 1:
                    return None
            except Exception:  # noqa: BLE001 fallback selectors are independent
                continue
        return None

    async def _online_submit_button(self, page: "Page", *, recover_cover: bool = False):
        """Resolve one exact, unobstructed control; recover only before checkpoint."""
        rules = self._online_page_rules
        if rules is None:
            return None
        if self._v2_rules_enabled:
            button = await self._first_visible_configured(
                page, self._v2_selectors("submit"),
                labels=self._v2_labels("submit"), enabled=True,
            )
            if button is None:
                return None
            try:
                await button.click(trial=True, timeout=1500)
            except Exception:  # noqa: BLE001 optional overlays may cover the control
                if not recover_cover:
                    return None
                await self._dismiss_cover_dialog(page)
                try:
                    await button.click(trial=True, timeout=1500)
                except Exception:  # noqa: BLE001 unstable controls fail closed
                    return None
            return button
        try:
            boundary = rules["submit_boundary"]
            button = page.locator(boundary["locator"])
            if (
                await button.count() != 1
                or not await button.is_visible()
                or not await button.is_enabled()
            ):
                return None
            label = re.sub(
                r"[\s\u200b\u200c\u200d\ufeff]+", "",
                await button.inner_text(),
            )
            if label != boundary["label"]:
                return None
            try:
                await button.click(trial=True, timeout=1500)
            except Exception:  # noqa: BLE001 optional cover panel may cover the control
                if not recover_cover:
                    return None
                dialog = page.locator(".el-dialog[role='dialog']:visible")
                if await dialog.count() != 1:
                    return None
                dialog_text = await dialog.inner_text()
                overlay = rules["fields"]["cover"]["overlay"]
                if (overlay["default_tab_label"] not in dialog_text
                        or overlay["upload_tab_label"] not in dialog_text):
                    return None
                await self._dismiss_cover_dialog(page)
                await button.click(trial=True, timeout=1500)
            return button
        except Exception:  # noqa: BLE001 an unstable button never authorizes submit
            return None

    async def _online_child_scope_ok(self, page: "Page") -> bool:
        """Observe one numeric child from the authenticated parent session."""
        if not self._child_binding_enabled():
            return True
        effective_name = self._online_matrix_name or self._pending_matrix_name
        effective_parent = self._online_parent_storage or self._pending_parent_storage
        if not effective_name and not self._online_runtime_target_allowed:
            return False
        if effective_name and not effective_parent:
            return False
        try:
            api = await asyncio.wait_for(page.evaluate(
                """async () => {
                  const r = await fetch('/mpbp/bp/account/listV2',
                    {method:'GET', credentials:'same-origin', redirect:'error'});
                  const u = new URL(r.url);
                  if (!r.ok || r.redirected || u.origin !== location.origin ||
                      u.pathname !== '/mpbp/bp/account/listV2' || u.search || u.hash)
                    return null;
                  const text = await r.text();
                  if (text.length > 262144) return null;
                  return JSON.parse(text);
                }"""
            ), 5)
            from ..sohu_child_binding import account_scope, unique_single_child_scope
            if not effective_name:
                child_id, child_name, resolved_parent, parent_id = unique_single_child_scope(
                    api, effective_parent,
                )
                if not child_id or not child_name or not resolved_parent or not parent_id:
                    return False
                if self._online_matrix_child_id and child_id != self._online_matrix_child_id:
                    return False
                observed_hash = hashlib.sha256(
                    b"sohu\0" + parent_id.encode("ascii")
                ).hexdigest()
                if self._online_subject_hash and observed_hash != self._online_subject_hash:
                    return False
                self._online_matrix_child_id = child_id
                self._online_matrix_name = child_name
                self._online_parent_storage = resolved_parent
                self._online_subject_hash = observed_hash
                self._online_runtime_target_allowed = False
                return True
            child_id = account_scope(api, effective_name, effective_parent)
            if not child_id:
                return False
            if self._online_matrix_child_id and child_id != self._online_matrix_child_id:
                return False
            self._online_matrix_child_id = child_id
            if not self._online_parent_storage:
                self._online_parent_storage = effective_parent
            return True
        except Exception:  # noqa: BLE001 no page data or exception enters diagnostics
            return False

    async def _persist_online_child_binding(self, opts: PublishOpts) -> None:
        """Synchronous durable acknowledgement before the first title write."""
        if not self._child_binding_enabled():
            return
        if not self._online_matrix_child_id:
            bk.mark_failure_substage("sohu_identity_target")
            raise PlatformDownError("搜狐子账号数字身份未确认，已停止")
        if self._online_subject_hash and not re.fullmatch(
            r"[0-9a-f]{64}", self._online_subject_hash
        ):
            bk.mark_failure_substage("sohu_identity_hash")
            raise PlatformDownError("搜狐账号主体证据无效，已停止")
        binder = opts._sohu_child_binding
        if binder is None:
            bk.mark_failure_substage("sohu_identity_target")
            raise PlatformDownError("搜狐子账号绑定回调不可用，已停止")
        try:
            if getattr(binder, "_accepts_subject_hash", None) is True and self._online_subject_hash:
                await binder(self._online_matrix_child_id, self._online_subject_hash)
            else:
                await binder(self._online_matrix_child_id)
        except Exception:
            bk.mark_failure_substage("sohu_identity_target")
            raise PlatformDownError("搜狐子账号绑定未持久化，已停止") from None
        self._online_child_binding_persisted = True

    async def _online_identity_failure(self, page: "Page") -> str:
        """Return only a fixed reason; never persist the account ID or name."""
        if _navigation_route_class(page.url or "") != "creator_editor":
            return "sohu_identity_route"
        try:
            names = await page.evaluate(
                """() => [...document.querySelectorAll(
                    '#header-user .user-name,.user-info-wrap .user-name,span.user-name'
                )].filter(el => !!el.getClientRects().length)
                  .map(el => (el.innerText || '').trim()).filter(Boolean)"""
            )
            subject = await page.evaluate(
                """() => {
                    const raw = sessionStorage.getItem('currentAccount');
                    if (raw === null || !raw.trim()) return {state: 'missing'};
                    try {
                        const parsed = JSON.parse(raw);
                        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed))
                            return {state: 'malformed'};
                        return {state: 'ready', id: String(parsed.id ?? ''),
                            name: String(parsed.name ?? parsed.nickName ?? '').trim(),
                            raw: raw};
                    } catch (_) { return {state: 'malformed'}; }
                }"""
            )
        except Exception:  # noqa: BLE001 no raw browser exception enters evidence
            return "sohu_identity_subject_eval_error"
        if not isinstance(names, list):
            return "sohu_identity_visible"
        clean_names = [
            name.strip() for name in names if isinstance(name, str) and name.strip()
        ]
        unique_names = list(dict.fromkeys(clean_names))
        if (
            len(unique_names) != 1
            or (not self._v2_rules_enabled and len(clean_names) != 1)
        ):
            return "sohu_identity_visible"
        visible_name = unique_names[0]
        if not isinstance(subject, dict):
            return "sohu_identity_subject_malformed"
        state = subject.get("state", "ready")
        if state == "missing":
            return "sohu_identity_subject_missing"
        if state != "ready":
            return "sohu_identity_subject_malformed"
        subject_id = str(subject.get("id", ""))
        if not re.fullmatch(r"[1-9][0-9]{0,19}", subject_id):
            return "sohu_identity_subject_invalid_id"
        subject_name = subject.get("name")
        if not isinstance(subject_name, str) or not subject_name:
            return "sohu_identity_subject_invalid_name"
        is_child_bound = self._child_binding_enabled()
        target = self._online_matrix_name
        runtime_candidate = ""
        if not target:
            if not (is_child_bound and self._online_runtime_target_allowed):
                return "sohu_identity_target"
            runtime_candidate = visible_name
        elif visible_name != target:
            return "sohu_identity_target"
        observed_hash = hashlib.sha256(
            b"sohu\0" + subject_id.encode("ascii")
        ).hexdigest()
        if self._online_subject_hash and observed_hash != self._online_subject_hash:
            return "sohu_identity_hash"
        # Matrix editors show the child label, while currentAccount may name
        # the authenticated parent. Without child-bound listV2 scope proof, a
        # differing name requires a pre-bound parent ID.
        if visible_name != subject_name and not self._online_subject_hash and not is_child_bound:
            return "sohu_identity_subject_name_mismatch"
        self._pending_matrix_name = runtime_candidate
        self._pending_parent_storage = (
            str(subject.get("raw") or "") if not self._online_parent_storage else ""
        )
        try:
            if not await self._online_child_scope_ok(page):
                return "sohu_identity_target"
        finally:
            self._pending_matrix_name = ""
            self._pending_parent_storage = ""
        if not self._online_subject_hash:
            self._online_subject_hash = observed_hash
        if not self._online_matrix_name:
            self._online_matrix_name = runtime_candidate or visible_name
        self._online_runtime_target_allowed = False
        return ""

    async def _blank_for_identity_recovery(self, page: "Page") -> bool:
        """Never abandon a hydrated draft to repair a missing storage key."""
        try:
            return await page.evaluate(
                """selector => {
                    const titles = [...document.querySelectorAll(selector)]
                        .filter(el => !!el.getClientRects().length);
                    const bodies = [...document.querySelectorAll('.ql-editor[contenteditable="true"]')]
                        .filter(el => !!el.getClientRects().length);
                    if (titles.length !== 1 || bodies.length !== 1) return false;
                    const title = titles[0].value ?? titles[0].innerText ?? '';
                    const body = bodies[0].textContent || '';
                    return !title.trim() && !body.replace(/[\\s\\u200b\\ufeff]/g, '')
                        && !bodies[0].querySelector('img,video,iframe,table,blockquote,ul,ol,pre');
                }""",
                _TITLE_SELECTOR,
            ) is True
        except Exception:  # noqa: BLE001 unknown draft state forbids navigation
            return False

    async def _assert_online_identity(
        self, page: "Page", *, recover_missing: bool = False,
        final: bool = False,
    ) -> None:
        """Verify the exact editor account; initialize missing storage at most once."""
        if self._v2_rules_enabled:
            if final and self._v2_identity_final_verified:
                return
            if not final and self._v2_identity_initial_verified:
                return
        failure = await self._online_identity_failure(page)
        if failure == "sohu_identity_subject_missing" and recover_missing:
            target = self._online_matrix_name
            if (target or self._online_runtime_target_allowed) and await self._blank_for_identity_recovery(page):
                # No form input has been sent. Use the existing private route
                # and exact matrix target, then verify identity again.
                await self._open_editor_from_management(page, target, reloads=0)
                if not await self._blank_for_identity_recovery(page):
                    failure = "sohu_identity_recovery_nonblank"
                else:
                    failure = await self._online_identity_failure(page)
        if failure:
            bk.mark_failure_substage(failure)
            raise PlatformDownError("搜狐矩阵账号主体未确认，已停止")
        if self._v2_rules_enabled:
            if final:
                self._v2_identity_final_verified = True
            else:
                self._v2_identity_initial_verified = True

    async def _online_form_ready(self, page: "Page", title: str) -> bool:
        """Before the checkpoint, recover optional cover and check required form."""
        if await self._online_submit_button(page, recover_cover=True) is None:
            return False
        if self._v2_rules_enabled:
            try:
                await self._assert_online_identity(page, final=True)
            except (PlatformDownError, LoginRequiredError):
                return False
        return (await self._online_fields_ready(page, title)
                and await self._online_submit_button(page) is not None)

    async def _online_fields_ready(self, page: "Page", title: str) -> bool:
        """Read account and required content without changing the page."""
        rules = self._online_page_rules
        if rules is None:
            return False
        try:
            await self._assert_online_identity(page)
            if self._v2_rules_enabled:
                field = await self._first_visible_configured(
                    page, self._v2_selectors("title")
                )
            else:
                field = page.locator(rules["fields"]["title"]["locator"])
                if await field.count() != 1 or not await field.is_visible():
                    field = None
            if field is None or await field.input_value() != title:
                return False
            if (
                not self._online_expected_body_html
                or not getattr(self, "_body_editor_root", None)
                or not getattr(self, "_body_editor_selector", "")
            ):
                return False
            async def read_model() -> str | None:
                return await bk.eval_script(
                    self._body_editor_root, None, default=None,
                    _func=_READ_QUILL_MODEL_HTML_JS,
                    _arg=self._body_editor_selector,
                )
            readback = await bk.wait_full_editor_text(
                read_model, self._online_expected_body_html, timeout_s=3.0,
            )
            if not readback.complete or not _image_sequence_matches(
                bk.summarize_html_structure(self._online_expected_body_html),
                readback.actual_structure,
            ):
                return False
            return True
        except Exception:  # noqa: BLE001 no raw page data may become a diagnosis
            return False

    async def classify_post_submit_navigation(
        self, page: "Page", article: Article
    ) -> str | None:
        """Recognize a loaded article or this attempt's exact management row."""
        if getattr(self, "_reloading_management_list", False):
            return None
        classification = "not_checked"
        names_present = True
        kind: str | None = None
        try:
            article_kind = await bk.classify_loaded_article_page(
                page, article.title, self.code
            )
            if article_kind:
                parsed = urlsplit(page.url or "")
                match = re.fullmatch(r"/a/([1-9][0-9]{0,19})_([1-9][0-9]{0,19})", parsed.path)
                if (
                    parsed.scheme != "https" or parsed.hostname != "www.sohu.com"
                    or match is None
                    or getattr(self, "_submission_receipt", None) != "publish_api_accepted"
                    or match.group(1) != self._accepted_post_id
                    or not re.fullmatch(r"[0-9a-f]{64}", self._online_subject_hash)
                    or not self._public_article_child_matches(match.group(2))
                ):
                    classification = "article_binding_unverified"
                else:
                    # The stored subject is the authenticated parent. The article
                    # URL's child must match the durable matrix binding or, for
                    # older routes, the accepted publish response.
                    classification = "verified"
                    kind = article_kind
            elif (
                _navigation_route_class(page.url or "") != "creator_management"
                or getattr(self, "_submission_receipt", None) != "publish_api_accepted"
                or not re.fullmatch(r"[1-9][0-9]{0,19}", self._accepted_post_id)
                or not re.fullmatch(r"[0-9a-f]{64}", self._online_subject_hash)
                or not self._online_matrix_name
            ):
                classification = "management_preconditions_unverified"
            else:
                identity = await bk.eval_script(
                    page, None, default=None, _func=_MANAGEMENT_IDENTITY_JS, _arg=None,
                )
                if not isinstance(identity, dict) or identity.get("state") != "ready":
                    classification = (
                        "management_identity_malformed"
                        if isinstance(identity, dict) and identity.get("state") == "malformed"
                        else "management_identity_missing"
                    )
                else:
                    parent_id = str(identity.get("id", ""))
                    parent_name = identity.get("name")
                    visible_names = identity.get("names")
                    names_present = bool(isinstance(visible_names, list) and visible_names)
                    if (not re.fullmatch(r"[1-9][0-9]{0,19}", parent_id)
                            or not isinstance(parent_name, str) or not parent_name):
                        classification = "parent_identity_invalid"
                    elif (
                        not isinstance(visible_names, list)
                        or (
                            self._v2_rules_enabled
                            and set(visible_names) != {self._online_matrix_name}
                        )
                        or (
                            not self._v2_rules_enabled
                            and visible_names != [self._online_matrix_name]
                        )
                    ):
                        classification = "child_name_mismatch"
                    elif (hashlib.sha256(b"sohu\0" + parent_id.encode("ascii")).hexdigest()
                            != self._online_subject_hash):
                        classification = "parent_subject_mismatch"
                    else:
                        match_arg: dict[str, Any] = {
                            "postId": self._accepted_post_id,
                            "title": article.title,
                        }
                        if self._v2_rules_enabled:
                            platform_specific = (
                                self._online_page_rules.get("platform_specific", {})
                                if self._online_page_rules else {}
                            )
                            match_arg.update({
                                "maxRows": platform_specific.get("management_list_max_rows", 100),
                                "statusSelectors": platform_specific.get(
                                    "review_pending_status_selectors", [".status-text-2"]
                                ),
                                "allowTitlePrefix": True,
                            })
                        account_id = await bk.eval_script(
                            page, None, default=None, _func=_MATCH_SUBMITTED_LIST_JS,
                            _arg=match_arg,
                        )
                        if isinstance(account_id, str) and account_id.startswith("review_pending:"):
                            pending_child = account_id.removeprefix("review_pending:")
                            if (
                                self._child_binding_enabled()
                                and not self._public_article_child_matches(pending_child)
                            ):
                                classification = "child_id_mismatch"
                            elif self._accepted_account_id and pending_child != self._accepted_account_id:
                                classification = "child_id_mismatch"
                            else:
                                classification = "review_pending"
                                if (
                                    self._v2_rules_enabled
                                    and self._online_page_rules
                                    and self._online_page_rules.get("policies", {}).get(
                                        "accept_review_pending_as_success"
                                    ) is True
                                ):
                                    kind = "submitted_list"
                        elif not isinstance(account_id, str) or not re.fullmatch(
                            r"[1-9][0-9]{0,19}", account_id
                        ):
                            classification = "row_not_unique"
                        # The publish API returns only the article ID. A management row's
                        # child author is trusted only inside the bound parent/child view.
                        elif (
                            self._child_binding_enabled()
                            and not self._public_article_child_matches(account_id)
                        ):
                            classification = "child_id_mismatch"
                        elif self._accepted_account_id and account_id != self._accepted_account_id:
                            classification = "child_id_mismatch"
                        else:
                            classification = "verified"
                            kind = "submitted_list"
        except Exception:  # noqa: BLE001 navigation evidence fails closed
            classification = "probe_error"
            kind = None
        if not getattr(self, "_reloading_management_list", False):
            self._last_management_names_present = names_present
            self._post_submit_classification = classification
        return kind

    def _public_article_child_matches(self, url_child_id: str) -> bool:
        """Bind a public article to the persisted matrix child or API receipt."""
        accepted = str(self._accepted_account_id or "")
        rules = self._online_page_rules
        if rules and self._child_binding_enabled():
            saved = str(self._online_matrix_child_id or "")
            return bool(
                self._online_child_binding_persisted is True
                and re.fullmatch(r"[1-9][0-9]{0,19}", saved)
                and url_child_id == saved
                and (not accepted or accepted == saved)
            )
        return bool(
            re.fullmatch(r"[1-9][0-9]{0,19}", accepted)
            and url_child_id == accepted
        )

    async def _record_post_submit_unknown(self, page: "Page") -> dict[str, str]:
        """Log fixed page categories after the shared navigation window ends."""
        route = _navigation_route_class(page.url or "")
        route_state = {
            "creator_editor": "editor_stayed",
            "creator_management": "editor_to_management",
        }.get(route, "editor_to_other")
        list_state = "not_checked"
        if route == "creator_management":
            try:
                ready = await asyncio.wait_for(
                    bk.eval_script(
                        page, None, default=False, _func=_MANAGEMENT_LIST_READY_JS,
                        _arg=None,
                    ), 2.0,
                )
                list_state = "loaded" if ready is True else "not_loaded"
            except Exception:  # noqa: BLE001 diagnostic only
                list_state = "probe_error"
        _log.info("sohu post-submit final observation", extra={"fields": {
            "sohu_submit_request": (
                "response_observed" if getattr(self, "_submission_receipt", None) == "publish_api_accepted"
                else "not_observed"
            ),
            "sohu_submit_response": (
                "business_accepted" if getattr(self, "_submission_receipt", None) == "publish_api_accepted"
                else "not_observed"
            ),
            "sohu_submit_route": route_state,
            "sohu_submit_list": list_state,
            "sohu_submit_error": "none",
            "sohu_submit_classification": self._post_submit_classification,
        }})
        classification = self._post_submit_classification
        if classification == "review_pending":
            result = "review_pending"
        elif classification == "verified":
            result = "published"
        elif classification in {
            "article_binding_unverified", "child_id_mismatch", "child_name_mismatch",
            "parent_subject_mismatch", "parent_identity_invalid",
        }:
            result = "mismatch"
        else:
            result = "unavailable"
        return {"sohuResult": result}

    async def desktop_prepare_editor(
        self, page: "Page", account: Account, article: Article
    ) -> None:
        """Finish Sohu's creator-center redirect before desktop baselining."""
        _ = article
        await self._open_editor(page, _target_sub_account(account))

    # ── 保活检测 ────────────────────────────────────────────────────────────
    async def check_health(self, page: "Page", account: Account) -> bool:
        """Require the private content-management shell, never the public feed."""
        try:
            response = await page.goto(self.home_url, wait_until="commit", timeout=25000)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("打开首页失败", detail=str(exc)) from exc
        if response is not None and response.status >= 400:
            raise PlatformDownError("搜狐号后台暂不可用", detail=f"status={response.status}")
        await _wait_load(page, 25000)
        if not _is_private_management_url(page.url or ""):
            _log_navigation_failure(page, target="management", response=response)
            raise PlatformDownError("搜狐号验活未停在固定后台管理页")
        if await self._has_text(page, _BAN_TEXT_PATTERN):
            raise AccountBannedError("搜狐号账号已被限制")
        healthy = await check_authenticated_shell(
            page, url=self.home_url, platform_name="搜狐号",
            auth_cookie_names=(),
            login_url_markers=("passport.sohu.com", "/login"),
            login_texts=("扫码登录", "密码登录", "请先登录"),
            shell_selectors=(
                "button[report-attr*='content-button-publish']",
                "a[href*='contentManagement/news/addarticle']",
            ),
            shell_texts=(),
            challenge_texts=("安全验证", "拖动滑块", "短信验证"),
            navigate=False,
        )
        if healthy and not _is_private_management_url(page.url or ""):
            _log_navigation_failure(page, target="management", response=response)
            raise PlatformDownError("搜狐号验活期间离开固定后台管理页")
        return healthy

    # ── 发布主流程(对齐 Go Run)──────────────────────────────────────────────
    async def publish(
        self, page: "Page", account: Account, article: Article, opts: PublishOpts,
        on_step: "OnStep | None" = None,
    ) -> PublishResult:
        def step(s: str) -> None:
            # Legacy cover helpers may include driver exception text in their
            # progress string. Versioned attempts retain only fixed stages.
            if self._online_rules_enabled:
                return
            _log.debug("sohu step", extra={"fields": {"step": s}})

        self._body_write_result = None
        self._body_editor_root = None
        self._body_editor_selector = ""
        self._reloading_management_list = False
        self._last_management_names_present = True
        self._online_rules_enabled = False
        self._v2_rules_enabled = False
        self._online_page_rules = None
        self._v2_identity_initial_verified = False
        self._v2_identity_final_verified = False
        self._online_matrix_name = ""
        self._online_matrix_child_id = ""
        self._online_child_binding_persisted = False
        self._online_parent_storage = ""
        self._online_account_label = ""
        self._online_subject_hash = ""
        self._online_runtime_target_allowed = False
        self._pending_matrix_name = ""
        self._pending_parent_storage = ""
        self._online_expected_body_html = ""
        self._online_expected_title = ""
        self._final_submit_attempted = False
        if opts.page_rules_version:
            if opts.desktop_execution:
                raise PlatformDownError("搜狐页面规则与执行模式不匹配，已停止")
            from .platform_rules_v2 import is_v2_rules_version
            self._v2_rules_enabled = is_v2_rules_version(opts.page_rules_version)
            if self._v2_rules_enabled:
                from .platform_rules_v2 import load_platform_rules_v2
                try:
                    rules = load_platform_rules_v2(
                        "sohu", version=opts.page_rules_version
                    )
                except ValueError:
                    raise PlatformDownError("搜狐页面规则不可用，已停止") from None
                self.editor_url = _configured_url(
                    self.editor_url, rules["routes"]["editor_path"]
                )
                self.manage_url = _configured_url(
                    self.manage_url, rules["routes"]["manage_path"]
                )
                self.home_url = self.manage_url
            else:
                from .sohu_page_rules import (
                    load_sohu_page_rules, require_sohu_local_prefill_ready,
                )
                try:
                    rules = load_sohu_page_rules(version=opts.page_rules_version)
                except ValueError:
                    raise PlatformDownError("搜狐页面规则不可用，已停止") from None
                if opts.page_rules_version != rules["rules_version"]:
                    raise PlatformDownError("搜狐页面规则版本不匹配，已停止")
                # The reviewed v1 contract remains byte-for-byte validated.
                try:
                    require_sohu_local_prefill_ready(rules)
                except ValueError:
                    raise PlatformDownError("搜狐页面规则证据待验证，已停止") from None
            is_child_bound = (
                self._v2_rules_enabled
                or rules["rules_version"] in _CHILD_BOUND_RULE_VERSIONS
            )
            target_name = _online_target_sub_account(
                account, allow_runtime_single_child=is_child_bound,
            )
            parent_storage = (
                _sohu_origin_parent_storage(account.cookies) if is_child_bound else ""
            )
            subject_hash = (account.platform_subject_hash or "").strip()
            if subject_hash:
                if not re.fullmatch(r"[0-9a-f]{64}", subject_hash):
                    bk.mark_failure_substage("sohu_identity_hash")
                    raise PlatformDownError("搜狐矩阵目标或账号主体证据无效，已停止")
            elif is_child_bound:
                subject_hash = _sohu_parent_hash_from_storage(parent_storage)
            else:
                bk.mark_failure_substage("sohu_identity_hash")
                raise PlatformDownError("搜狐矩阵目标或账号主体证据无效，已停止")
            self._online_page_rules = rules
            self._online_matrix_name = target_name
            saved_child_id = (
                (account.cookies.extra or {}).get("sohu_target_account_id", "")
                if is_child_bound else ""
            )
            if saved_child_id and not re.fullmatch(r"[1-9][0-9]{0,19}", str(saved_child_id)):
                bk.mark_failure_substage("sohu_identity_target_invalid")
                raise PlatformDownError("搜狐子账号数字身份无效，已停止")
            self._online_matrix_child_id = str(saved_child_id or "")
            self._online_parent_storage = parent_storage
            self._online_account_label = ""  # online routing never selects a generic account label
            self._online_subject_hash = subject_hash
            self._online_runtime_target_allowed = bool(is_child_bound and not target_name)
            self._online_rules_enabled = True

        # 标题长度本地预校验(搜狐 5-72 字硬限,超范围真站会拒)。
        title = (article.title or "").strip()
        n = len(title)
        limits = (
            self._online_page_rules.get("platform_specific", {})
            if self._v2_rules_enabled and self._online_page_rules else {}
        )
        title_min = limits.get("title_min_len", _TITLE_MIN_LEN)
        title_max = limits.get("title_max_len", _TITLE_MAX_LEN)
        if n < title_min or n > title_max:
            raise ContentRejectedError(
                f"标题长度 {n} 不在搜狐要求的 [{title_min},{title_max}] 字"
            )
        self._online_expected_title = title if self._online_rules_enabled else ""
        desktop_kw = {"desktop_execution": True} if opts.desktop_execution else {}

        # 1) cookie 已由 api/publish 在 context 级注入,这里不重复注入。

        # 2) 进编辑器(v4 SPA 两段式;企业号先弹「选择账号登录」→ 唯一定向选子账号),含风控自检。
        target = (
            self._online_matrix_name
            if self._online_rules_enabled else _target_sub_account(account)
        )
        bk.mark_pre_submit_stage("editor_navigation")
        step("打开编辑器")
        if desktop_editor_prepared(page):
            await self._guard_risk_control(page)
            _mark_editor_navigation_result("editor_ready")
        elif opts.desktop_execution:
            raise PlatformDownError("搜狐桌面编辑器未通过原生导航预检")
        else:
            await self._open_editor(page, target)

        # 3) 标题。
        bk.mark_pre_submit_stage("title_input")
        step("填标题")
        if self._online_rules_enabled:
            await self._assert_online_identity(page, recover_missing=True)
            if not opts.dry_run:
                await self._persist_online_child_binding(opts)
        await self._fill_title(page, title, **desktop_kw)

        # 4) 正文 + 内嵌图(Quill)。
        bk.mark_pre_submit_stage("body_editor")
        step("填正文与插图")
        if self._online_rules_enabled and not self._v2_rules_enabled:
            await self._assert_online_identity(page)
        await self._fill_body(page, article, **desktop_kw)

        # 4b) 摘要(选填,best-effort; v2 按 steps 配置驱动)。
        bk.mark_pre_submit_stage("post_body_fields")
        summary_mode = self._v2_step_mode("summary") if self._v2_rules_enabled else "default"
        if summary_mode != "skip":
            step("填摘要")
            if self._online_rules_enabled and not self._v2_rules_enabled:
                await self._assert_online_identity(page)
            try:
                await self._fill_summary(page, article.summary, **desktop_kw)
            except Exception as exc:
                if (
                    not self._online_rules_enabled
                    or isinstance(exc, (AccountBannedError, CaptchaError, LoginRequiredError))
                    or (self._v2_rules_enabled and (
                        summary_mode == "required"
                        or self._v2_optional_failure_action() == "fail"
                    ))
                ):
                    raise
                bk.mark_failure_substage("sohu_summary_unverified")
                _log.info("sohu optional summary", extra={"fields": {"result": "unverified"}})

        # 5) 封面(best-effort,非强制; v2 按 steps 配置驱动)。
        cover_mode = self._v2_step_mode("cover") if self._v2_rules_enabled else "default"
        if cover_mode != "skip":
            step("上传封面")
            if self._online_rules_enabled and not self._v2_rules_enabled:
                await self._assert_online_identity(page)
            try:
                await self._upload_cover(
                    page, article.cover_local_path, step, **desktop_kw
                )
            except Exception as exc:
                if (
                    not self._online_rules_enabled
                    or isinstance(exc, (AccountBannedError, CaptchaError, LoginRequiredError))
                    or (self._v2_rules_enabled and (
                        cover_mode == "required"
                        or self._v2_optional_failure_action() == "fail"
                    ))
                ):
                    raise
                bk.mark_failure_substage("sohu_cover_replacement_unverified")
                _log.info("sohu optional cover", extra={"fields": {"result": "unverified"}})
            if self._online_rules_enabled and article.cover_local_path:
                try:
                    filled = await bk.eval_script(
                        page, None, default=False, _func=_COVER_FILLED_JS, _arg=None,
                    )
                except Exception:  # noqa: BLE001 optional probe cannot prove a cover
                    filled = False
                if filled is not True:
                    bk.mark_failure_substage("sohu_cover_replacement_unverified")
                    _log.info("sohu optional cover", extra={"fields": {"result": "unverified"}})

        # 6) 创作声明:试选并回读；新版按 steps 配置驱动。
        decl_mode = self._v2_step_mode("declaration") if self._v2_rules_enabled else "default"
        if decl_mode != "skip":
            step("填写创作声明")
            if self._online_rules_enabled and not self._v2_rules_enabled:
                await self._assert_online_identity(page)
            try:
                declaration = await self._select_creation_declaration(
                    page, opts.declare_ai_generated, **desktop_kw
                )
                step(f"创作声明:{declaration}")
            except Exception as exc:
                if (
                    not self._online_rules_enabled
                    or isinstance(exc, (AccountBannedError, CaptchaError, LoginRequiredError))
                    or (self._v2_rules_enabled and (
                        decl_mode == "required"
                        or self._v2_optional_failure_action() == "fail"
                    ))
                ):
                    raise
                bk.mark_failure_substage("sohu_declaration_unverified")
                _log.info("sohu optional declaration", extra={"fields": {"result": "unverified"}})

        # 7) 发布并抓链接。dry-run 到此为止:只验证发布按钮还在,不真发。
        bk.mark_pre_submit_stage("publish_control")
        if self._online_rules_enabled and not await self._online_form_ready(page, title):
            raise PlatformDownError("搜狐提交前账号或表单未确认，已停止")
        if (not opts.dry_run and self._online_page_rules and
                self._child_binding_enabled() and
                not self._online_child_binding_persisted):
            raise PlatformDownError("搜狐子账号绑定未持久化，已停止")
        if opts.dry_run:
            if not await _wait_visible_ok(page, _PUBLISH_BTN_SELECTOR, 15.0):
                raise PlatformDownError("dry-run 未找到发布按钮")
            step("dry-run:已到发布前(未点发布)")
            return PublishResult(platform_post_id="dry-run")

        step("发布")
        url = await self._click_publish_and_extract(
            page, on_step, article=article, **desktop_kw
        )
        step("本地回执已处理，等待导航核验")
        return PublishResult(
            url=url,
            platform_post_id=(self._accepted_post_id or stable_post_id_from_url("sohu", url)),
            submission_receipt=getattr(self, "_submission_receipt", None),
            published_at=_now_iso(),
        )

    async def _select_creation_declaration(
        self, page: "Page", declare_ai: bool, *, desktop_execution: bool = False
    ) -> str:
        """尝试选择并回读创作声明；新版将失败交给可选项诊断。"""
        target = "含有AI生成内容" if declare_ai else "无需声明"
        if self._v2_rules_enabled:
            allowed = self._v2_labels("declaration")
            if target not in allowed:
                raise PlatformDownError("搜狐创作声明文案未配置")
            choice = await self._first_visible_configured(
                page,
                tuple(
                    selector for selector in self._v2_selectors("declaration")
                    if target in selector
                ) or self._v2_selectors("declaration"),
                labels=(target,),
            )
            if choice is None:
                choice = page.get_by_text(target, exact=True)
                if await choice.count() < 1:
                    raise PlatformDownError("搜狐创作声明选项未出现")
                choice = choice.first
            await choice.click(timeout=int(self._v2_timeout("field_s", 20.0) * 1000))
            return target
        if desktop_execution:
            choice = page.get_by_text(target, exact=True)
            if await choice.count() != 1 or not await choice.is_visible():
                raise PlatformDownError("搜狐创作声明选项未唯一出现")
            await choice.click(timeout=5000)
            for _ in range(12):
                if await bk.eval_script(
                    page, None, default=False,
                    _func=_VERIFY_CREATION_DECLARATION_JS, _arg=target,
                ):
                    return target
                await asyncio.sleep(0.15)
            raise PlatformDownError("搜狐创作声明真实点击后未选中")
        status = await bk.eval_script(
            page,
            None,
            default="eval-failed",
            _func=_SELECT_CREATION_DECLARATION_JS,
            _arg=target,
        )
        if status not in {"clicked", "selected"}:
            raise PlatformDownError(
                f"搜狐创作声明 {target!r} 不可用({status}),页面结构可能已变化"
            )
        for _ in range(12):
            selected = await bk.eval_script(
                page,
                None,
                default=False,
                _func=_VERIFY_CREATION_DECLARATION_JS,
                _arg=target,
            )
            if selected:
                return target
            await asyncio.sleep(0.15)
        raise PlatformDownError(
            f"搜狐创作声明 {target!r} 点击后未进入选中状态,已停止发布"
        )

    # ── 进编辑器 ──────────────────────────────────────────────────────────────
    async def _open_editor(self, page: "Page", target: str) -> None:
        """三段式进搜狐 v4 编辑器:① 试直达 EditorURL,标题框出现即就绪(停在白屏/「加载中」
        时重新导航冷加载自救);② 改版后直达会落到“我的内容”,在当前登录页点“发布内容”;
        ③ 当前页没有入口或点击无效时再开创作中心首页 → 点“发布内容”→ 等标题框。
        每段都做账号门控 + 风控自检。"""
        title_selector = ",".join(self._title_selectors())
        navigation_ms = int(self._v2_timeout("navigation_s", 30.0) * 1000)
        field_wait = self._v2_timeout("field_s", 20.0)
        # ① 试直达。
        try:
            response = await page.goto(
                self.editor_url, wait_until="commit", timeout=navigation_ms
            )
        except Exception as exc:  # noqa: BLE001
            _log_navigation_failure(page, target="editor", exception=exc)
            _mark_editor_navigation_result("navigation_error")
            raise PlatformDownError("打开编辑器", detail=str(exc)) from exc
        landed_public_home = False
        try:
            await _wait_load(page, 25000)
            await self._handle_account_gate(page, target)
            bk.mark_sohu_navigation_leg(
                "editor", _navigation_route_class(page.url or ""),
                _navigation_status_class(response),
            )
            landed_public_home = _is_public_home_url(page.url or "")
            if not landed_public_home:
                await self._guard_risk_control(page)
        except Exception:  # noqa: BLE001 - preserve original failure
            _log_navigation_failure(page, target="editor", response=response)
            raise
        if landed_public_home:
            # The direct editor route can fall back to the public feed even
            # while the private management route is still available. Never
            # click a public-page entry; try the known private route once.
            _log_navigation_failure(page, target="editor", response=response)
            await self._open_editor_from_management(
                page, self._online_matrix_name or target, reloads=0,
            )
            return
        direct_title_ready = await _wait_visible_ok(
            page, title_selector, min(8.0, field_wait)
        )
        await self._record_page_leg_probe(page, "direct")
        if direct_title_ready:
            await asyncio.sleep(0.8)  # 等 SPA 的 addmoment 重定向/未实名弹窗稳定再确认
            await self._guard_risk_control(page)
            _mark_editor_navigation_result("editor_ready")
            return

        # ①b) 标题框没出现且页面停在白屏/「加载中」= 微前端静态资源挂起(节点代理对 g1.itc.cn
        #     的连接挂死,如 debug-4629:CSS 全 200 而 JS chunk 无一返回,内容区永远转圈)。
        #     重新导航会掐掉挂死的 pending 请求换新连接重拉,冷加载多数一次即自愈(网易同款先例);
        #     最多 2 次,仍卡再走 ② 的首页入口路径。
        reloads = 0
        for _ in range(2):
            if not await self._spa_stalled(page):
                break
            reloads += 1
            _log.warning(
                "sohu 编辑器停在白屏/加载中(静态资源挂起),重新导航自救",
                extra={"fields": {"attempt": reloads}},
            )
            try:
                response = await page.goto(
                    self.editor_url, wait_until="commit", timeout=navigation_ms
                )
            except Exception as exc:  # noqa: BLE001
                _log_navigation_failure(page, target="editor", exception=exc)
                _mark_editor_navigation_result("navigation_error")
                raise PlatformDownError("编辑器资源挂起后重载失败", detail=str(exc)) from exc
            try:
                await _wait_load(page, 15000)
                await self._handle_account_gate(page, self._online_matrix_name or target)
                await self._guard_risk_control(page)
            except Exception:  # noqa: BLE001 - preserve original failure
                _log_navigation_failure(page, target="editor", response=response)
                raise
            direct_title_ready = await _wait_visible_ok(
                page, title_selector, min(12.0, field_wait)
            )
            await self._record_page_leg_probe(page, "direct")
            if direct_title_ready:
                await asyncio.sleep(0.8)
                await self._guard_risk_control(page)
                _mark_editor_navigation_result("editor_ready")
                return

        # ② 2026-09 新版会把旧 addarticle 直达地址落到“我的内容”列表。不要离开当前
        #    已登录页面跳 mp.sohu.com 公开首页;直接点列表顶部黄色“发布内容”。
        await self._dismiss_overlays(page)
        if await self._click_publish_entry(page):
            await self._handle_account_gate(page, self._online_matrix_name or target)
            if await _wait_visible_ok(page, title_selector, field_wait):
                await asyncio.sleep(0.8)
                await self._guard_risk_control(page)
                _mark_editor_navigation_result("editor_ready")
                return
            await self._guard_risk_control(page)

        # ③ 当前落地页没有入口/点击未进入编辑器:从创作中心“我的内容”页再试一次。
        await self._open_editor_from_management(
            page, self._online_matrix_name or target, reloads,
        )

    async def _open_editor_from_management(
        self, page: "Page", target: str, reloads: int
    ) -> None:
        """Use only the private creator route after direct navigation fails."""
        title_selector = ",".join(self._title_selectors())
        navigation_ms = int(self._v2_timeout("navigation_s", 30.0) * 1000)
        field_wait = self._v2_timeout("field_s", 20.0)
        try:
            response = await page.goto(
                self.manage_url if self._v2_rules_enabled else self.home_url,
                wait_until="commit", timeout=navigation_ms,
            )
        except Exception as exc:  # noqa: BLE001
            _log_navigation_failure(page, target="management", exception=exc)
            _mark_editor_navigation_result("navigation_error")
            raise PlatformDownError("打开后台首页", detail=str(exc)) from exc
        try:
            await _wait_load(page, 25000)
            await self._handle_account_gate(page, target)
            bk.mark_sohu_navigation_leg(
                "management", _navigation_route_class(page.url or ""),
                _navigation_status_class(response),
            )
            if _is_public_home_url(page.url or ""):
                # A direct editor URL may bounce to the public feed. This is
                # the private management fallback; a second public landing
                # has no authenticated creator controls to inspect or click.
                _mark_editor_navigation_result("public_home")
                raise PlatformDownError(
                    "搜狐固定后台入口跳转到公开首页，未进入发布编辑器"
                )
            await self._guard_risk_control(page)
        except Exception:  # noqa: BLE001 - preserve original failure
            _log_navigation_failure(page, target="management", response=response)
            raise
        await self._record_page_leg_probe(page, "management")
        clicked = await self._click_publish_entry(page)
        if not clicked:
            await self._record_page_leg_probe(page, "management")
        if not await _wait_visible_ok(page, title_selector, field_wait):
            # 点「发布内容」后可能又弹「选择账号登录」(企业号矩阵号):再处理一次后重试等标题框。
            await self._handle_account_gate(page, target)
            if await _wait_visible_ok(page, title_selector, field_wait):
                await asyncio.sleep(0.8)
                await self._guard_risk_control(page)
                _mark_editor_navigation_result("editor_ready")
                return
            # 未实名时点「发布内容」会跳 addmoment → guardRiskControl 归类。
            await self._guard_risk_control(page)
            raise await self._editor_missing_error(page, reloads)
        await asyncio.sleep(0.8)
        await self._guard_risk_control(page)
        _mark_editor_navigation_result("editor_ready")

    # ── 账号门控(关浮层 + 企业号选子账号)────────────────────────────────────
    async def _handle_account_gate(self, page: "Page", target: str) -> None:
        await self._dismiss_overlays(page)
        selected = await self._select_matrix_account(page, target)
        if selected:
            await _wait_load(page, 25000)
            await self._dismiss_overlays(page)

    async def _select_matrix_account(self, page: "Page", target: str) -> bool:
        """处理企业号「选择账号登录」页:有 target 唯一匹配,无 target 只选唯一卡片。
        非该页返回 False;该页存在却选不到 → 抛错(selector 漂移 PlatformDown;绑定子账号缺失
        LoginRequired)。命门:必须在 guardRiskControl 之前调用。"""
        saw_screen = False
        saw_cards = False
        max_cards = 0
        stable_choice: tuple[int, bool] | None = None
        stable_samples = 0
        loop = asyncio.get_event_loop()
        start = loop.time()
        deadline = start + 8.0
        while loop.time() < deadline:
            # 标题框已出现 = 已在编辑器,肯定不是选择页,早退。
            if await _has(page, _TITLE_SELECTOR):
                bk.mark_sohu_matrix_state("not_seen" if not saw_screen else "selected_unconfirmed")
                return False
            try:
                raw = await page.evaluate(_MATRIX_SELECT_JS, [target, True])
            except Exception as exc:  # noqa: BLE001
                bk.mark_sohu_matrix_state("probe_error")
                _mark_editor_navigation_result("account_selection")
                raise PlatformDownError("选择子账号页面检查失败") from exc
            out: dict = {}
            if raw:
                try:
                    out = json.loads(raw)
                except (json.JSONDecodeError, TypeError):
                    out = {}
            screen = bool(out.get("screen"))
            cards = int(out.get("cards", 0) or 0)
            matched = bool(out.get("matched"))
            if screen:
                saw_screen = True
                if cards > 0:
                    saw_cards = True
                max_cards = max(max_cards, cards)
                choice = (cards, matched)
                stable_samples = stable_samples + 1 if choice == stable_choice else 1
                stable_choice = choice
                if cards > 0 and matched and stable_samples >= 3 and loop.time() - start >= 1.2:
                    if not await self._online_child_scope_ok(page):
                        bk.mark_failure_substage("sohu_identity_target")
                        raise PlatformDownError("搜狐子账号数字身份未确认，已阻止进入")
                    try:
                        clicked_raw = await page.evaluate(_MATRIX_SELECT_JS, [target, False])
                        clicked = json.loads(clicked_raw) if clicked_raw else {}
                    except Exception as exc:  # noqa: BLE001 - a click may have navigated
                        bk.mark_sohu_matrix_state("selected_unconfirmed")
                        _mark_editor_navigation_result("account_selection")
                        raise PlatformDownError("选择子账号结果未确认") from exc
                    if (isinstance(clicked, dict) and clicked.get("screen") and clicked.get("cards") == cards
                            and clicked.get("matched") and clicked.get("clicked") in {"login-btn", "card"}):
                        if not await self._wait_account_screen_cleared(page):
                            bk.mark_sohu_matrix_state("selected_unconfirmed")
                            _mark_editor_navigation_result("account_selection")
                            raise PlatformDownError("企业号子账号进入后选择页未消失，已阻止继续发布")
                        bk.mark_sohu_matrix_state("confirmed")
                        return True
                    # The card set changed before the click; JavaScript did not
                    # click an ambiguous choice. Observe again without retrying a
                    # possibly delivered click.
                    _mark_editor_navigation_result("account_selection")
                    bk.mark_sohu_matrix_state("selected_unconfirmed")
                    raise PlatformDownError("企业号子账号选择结果不确定，已阻止继续发布")
            elif not saw_screen and (loop.time() - start) > 2.5:
                bk.mark_sohu_matrix_state("not_seen")
                # 明确不是选择页(2.5s 宽限内 SPA 也没跳 accountSelect)→ 个人号/已选子账号/回弹首页。
                return False
            await asyncio.sleep(0.4)

        if saw_screen:
            if not saw_cards:
                bk.mark_sohu_matrix_state("seen_empty")
                _mark_editor_navigation_result("account_selection")
                raise PlatformDownError(
                    "企业号「选择账号登录」页未识别到子账号卡片(请跑 SOHU_PROBE_ACCOUNT 校准 selector)"
                )
            if (target or "").strip():
                bk.mark_sohu_matrix_state("target_missing")
                _mark_editor_navigation_result("account_selection")
                raise LoginRequiredError(
                    "企业号选择页未唯一匹配到绑定的目标子账号，"
                    "请用该子账号重新捕获 cookie"
                )
            _mark_editor_navigation_result("account_selection")
            bk.mark_sohu_matrix_state("seen_ambiguous" if max_cards > 1 else "selected_unconfirmed")
            raise PlatformDownError(
                "企业号选择页有多个子账号且未绑定目标，已阻止随机进入"
                if max_cards > 1 else "企业号选择页子账号入口未确认"
            )
        bk.mark_sohu_matrix_state("not_seen")
        return False

    async def _wait_account_screen_cleared(self, page: "Page") -> bool:
        """点中子账号后确认「选择账号登录」页消失。"""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 12.0
        while loop.time() < deadline:
            if await _has(page, _TITLE_SELECTOR):
                return True
            url = page.url or ""
            if _ACCOUNT_SELECT_URL_TOKEN not in url:
                if not await self._has_text(page, _ACCOUNT_SELECT_HEADING_PATTERN):
                    return True
            await asyncio.sleep(0.5)
        return False

    # ── 风控自检 ──────────────────────────────────────────────────────────────
    async def _guard_risk_control(self, page: "Page") -> None:
        """passport 重定向 / 未实名 / 短信验证墙 / captcha / 封号,命中即抛对应错误码。"""
        url = page.url or ""
        if "passport.sohu.com" in url:
            _mark_editor_navigation_result("login_page")
            raise LoginRequiredError("被重定向到 passport,cookie 已失效")
        # 未实名:点「发布内容」跳到 addmoment(动态),搜狐未实名仅能发动态。
        if "addmoment" in url:
            raise AccountBannedError("账号未实名认证,搜狐仅允许发动态")
        # 短信验证墙:须在通用 captcha 判定之前给出专属可操作报错。
        if await self._has_text(page, _SMS_VERIFY_TEXT_PATTERN):
            raise LoginRequiredError(
                "触发短信验证(企业号选子账号需短信,机器无法自动完成)——请用「已登录子账号」的 cookie "
                "重新导入(人工登录→选子账号→过短信→进后台后再导出)"
            )
        low_url = url.lower()
        for h in ("captcha", "verify", "safecheck"):
            if h in low_url:
                raise CaptchaError(f"触发安全验证(url:{h})")
        if await self._has_text(page, _CAPTCHA_TEXT_PATTERN):
            raise CaptchaError("触发安全验证(滑块/图形码)")
        # 腾讯防水墙(id 容器,通用 class 选择器命中不了):仅在真正弹出可见时报。
        if await self._tencent_captcha_visible(page):
            raise CaptchaError("触发腾讯防水墙滑块验证(拖拽人机验证)")
        if await _has(page, _CAPTCHA_DOM_SELECTOR):
            raise CaptchaError("触发安全验证(captcha DOM)")
        if await self._has_text(page, _BAN_TEXT_PATTERN):
            raise AccountBannedError("账号被封禁/冻结")
        if await self._has_text(page, _UNVERIFIED_TEXT_PATTERN):
            raise AccountBannedError("账号未实名认证,搜狐仅允许发动态")
        if await self._has_text(page, _LOGIN_PAGE_TEXT_PATTERN):
            _mark_editor_navigation_result("login_page")
            raise LoginRequiredError("搜狐创作中心出现登录挑战,请重新登录")
        # 线上 5088/5089:保护的编辑/后台地址均落到公开信息流根页。这里没有正文控件，
        # 也没有足够证据断定是 Cookie 失效；在尝试点击公开页上的「发布」入口前停止。
        if _is_public_home_url(url):
            _mark_editor_navigation_result("public_home")
            raise PlatformDownError("搜狐创作中心跳转到公开首页,未进入后台编辑器")

    async def _guard_after_publish(self, page: "Page") -> None:
        """发布阶段轻量风控:只看 URL(passport/captcha)+ captcha DOM,**不扫页面文案**(正文已灌入,
        扫 ban/未实名文案会被正文内容误伤)。"""
        url = page.url or ""
        if "passport.sohu.com" in url:
            raise LoginRequiredError("发布时被踢到 passport,cookie 已失效")
        low_url = url.lower()
        for h in ("captcha", "verify", "safecheck"):
            if h in low_url:
                raise CaptchaError(f"发布时触发安全验证(url:{h})")
        if await _has(page, _CAPTCHA_DOM_SELECTOR):
            raise CaptchaError("发布时触发安全验证(captcha DOM)")

    # ── 标题 ──────────────────────────────────────────────────────────────────
    async def _fill_title(
        self, page: "Page", title: str, *, desktop_execution: bool = False
    ) -> None:
        selector = ",".join(self._title_selectors())
        if not await _wait_visible_ok(page, selector, 20.0):
            if self._online_rules_enabled:
                bk.mark_failure_substage("sohu_title_locator")
            await self._guard_risk_control(page)
            raise await self._editor_missing_error(page)
        if desktop_execution or self._online_rules_enabled:
            field = (
                await self._first_visible_configured(page, self._title_selectors())
                if self._v2_rules_enabled else page.locator(selector)
            )
            if field is None or (
                not self._v2_rules_enabled and await field.count() != 1
            ):
                if self._online_rules_enabled:
                    bk.mark_failure_substage("sohu_title_locator")
                raise PlatformDownError("搜狐标题输入框不唯一")
            try:
                await field.fill(
                    title,
                    timeout=int(self._v2_timeout("field_s", 5.0) * 1000),
                )
                got = await field.input_value() if await field.evaluate(
                    "el => 'value' in el"
                ) else await field.inner_text()
            except Exception:  # noqa: BLE001 no page or article data in diagnostics
                if self._online_rules_enabled:
                    bk.mark_failure_substage("sohu_title_readback")
                raise UnknownError("搜狐标题输入或回读失败") from None
            if got.strip() != title:
                if self._online_rules_enabled:
                    bk.mark_failure_substage("sohu_title_readback")
                raise UnknownError("搜狐标题真实输入后回读不符")
        else:
            if self._online_rules_enabled and await page.locator(selector).count() != 1:
                bk.mark_failure_substage("sohu_title_locator")
                raise PlatformDownError("搜狐页面规则标题输入框不唯一")
            # Playwright understands :visible, native querySelectorAll does not.
            native_selector = selector.replace(":visible", "")
            try:
                res = await page.evaluate(_TITLE_JS, [native_selector, title])
            except Exception as exc:  # noqa: BLE001
                if self._online_rules_enabled:
                    bk.mark_failure_substage("sohu_title_readback")
                raise UnknownError("注入标题失败", detail=str(exc)) from exc
            if not (res or "").strip():
                if self._online_rules_enabled:
                    bk.mark_failure_substage("sohu_title_readback")
                raise UnknownError("标题填入后为空(selector 漂移?)")

    # ── 正文 ──────────────────────────────────────────────────────────────────
    async def _render_body_html(self, page: "Page", source: str) -> str:
        """Use the same sanitized HTML as the enterprise article preview."""
        return await render_publish_body_html(page, source)

    async def _fill_body(
        self, page: "Page", article: Article, *, desktop_execution: bool = False
    ) -> bk.BodyWriteResult:
        if desktop_execution:
            return await self._fill_body_desktop(page, article)
        source = article.content or ""
        if not source.strip():
            raise ContentRejectedError("搜狐正文为空")
        reject_pending_inline_images(source)
        body_selectors = (
            self._v2_selectors("body")
            if self._v2_rules_enabled
            else (
                (self._online_page_rules["fields"]["body"]["locator"],)
                if self._online_rules_enabled else _BODY_SELECTORS
            )
        )
        active = {
            "editor": await fk.resolve_body_editor(
                page, body_selectors,
                timeout=self._v2_timeout("field_s", 20.0), marker=_BODY_MARKER
            )
        }
        if active["editor"] is None:
            raise PlatformDownError("搜狐正文编辑器未找到或不安全")
        if not _verified_quill_editor(active["editor"]):
            raise PlatformDownError("搜狐正文编辑器不是已验证的 Quill 模式，已停止富文本写入")
        html = await self._render_body_html(page, source)
        editor = active["editor"]
        prepared_html = await self._upload_and_rewrite_images(
            editor.root, editor.selector, html, article.inline_images or {}
        )

        async def render(authoritative_source: str) -> str:
            if authoritative_source != source:
                raise ValueError("搜狐权威正文来源已变化")
            return prepared_html

        async def clear() -> None:
            editor = active["editor"]
            if editor is None:
                raise PlatformDownError("搜狐正文编辑器已失效")
            cleared = await bk.eval_script(
                editor.root,
                None,
                default=False,
                _func=_CLEAR_QUILL_JS,
                _arg=editor.selector,
            )
            if not cleared:
                raise PlatformDownError("搜狐 Quill 编辑器无法清空")
            await asyncio.sleep(0.3)

        async def write(script: str, html: str) -> bool:
            editor = active["editor"]
            if editor is None:
                return False
            written = bool(
                await bk.eval_script(
                    editor.root,
                    None,
                    default=False,
                    _func=script,
                    _arg=[editor.selector, html],
                )
            )
            await asyncio.sleep(0.8)
            return written

        result = await bk.execute_body_write_repair(
            authoritative_source=source,
            capability="rich_degraded",
            strategies=(
                bk.BodyWriteStrategy(
                    "html_only_paste",
                    render,
                    clear,
                    lambda html: write(_PASTE_QUILL_HTML_JS, html),
                ),
            ),
        )
        if not result.dispatched:
            raise PlatformDownError("搜狐正文 HTML 粘贴未确认派发，已在最终提交前中止")
        editor = active["editor"]
        if editor is not None:
            self._body_editor_root = editor.root
            self._body_editor_selector = editor.selector
        async def read_model() -> str | None:
            return await bk.eval_script(
                editor.root, None, default=None,
                _func=_READ_QUILL_MODEL_HTML_JS, _arg=editor.selector,
            )

        readback = await bk.wait_full_editor_text(
            read_model, prepared_html,
            timeout_s=min(20.0, max(5.0, len(prepared_html) / 300)),
        )
        if not readback.complete and readback.exact_prefix:
            # The first paste reached the editor but may have been truncated.
            # Replace the Quill model atomically, never append or repeat paste.
            repaired = await bk.eval_script(
                editor.root, None, default=False,
                _func=_REPLACE_QUILL_MODEL_JS,
                _arg=[editor.selector, prepared_html],
            )
            if repaired:
                readback = await bk.wait_full_editor_text(
                    read_model, prepared_html, timeout_s=8.0,
                )
        if not readback.complete:
            bk.mark_failure_substage("sohu_body_readback")
            raise PlatformDownError("搜狐正文未完整进入编辑器，已阻止残缺发文")
        expected_structure = bk.summarize_html_structure(prepared_html)
        actual_structure = readback.actual_structure
        if not _image_sequence_matches(expected_structure, actual_structure):
            bk.mark_failure_substage("sohu_body_readback")
            raise PlatformDownError("搜狐正文图片数量或顺序未确认，已阻止残缺发文")
        result = replace(
            result,
            expected_structure=expected_structure,
            actual_structure=readback.actual_structure,
            text_coverage=1.0,
            reason="editor_text_verified",
        )
        self._body_write_result = result
        self._online_expected_body_html = prepared_html
        return result

    async def _fill_body_desktop(self, page: "Page", article: Article) -> bk.BodyWriteResult:
        """Paste through Chromium into Quill and verify its Delta model."""
        self._body_write_result = None
        source = article.content or ""
        if not source.strip():
            raise ContentRejectedError("搜狐正文为空")
        reject_pending_inline_images(source)
        html = await self._render_body_html(page, source)
        if _HTML_IMG_TAG_RE.search(html):
            raise PlatformDownError("搜狐桌面正文含图片，缺少真实浏览器上传路径")
        editor = page.locator(_QUILL_SELECTOR)
        if await editor.count() != 1 or not await editor.is_visible():
            raise PlatformDownError("搜狐 Quill 编辑器未唯一出现")
        await editor.click(timeout=5000)
        await editor.press("ControlOrMeta+a")
        await editor.press("Backspace")
        await page.context.grant_permissions(
            ["clipboard-write"], origin="https://mp.sohu.com"
        )
        try:
            await page.evaluate(
                "async (html) => { const plain=new DOMParser().parseFromString(html,'text/html').body.textContent||''; await navigator.clipboard.write([new ClipboardItem({'text/html': new Blob([html], {type:'text/html'}), 'text/plain': new Blob([plain], {type:'text/plain'})})]); }",
                html,
            )
            await editor.click(timeout=5000)
            await editor.press("ControlOrMeta+v")
        finally:
            await page.evaluate("async () => { await navigator.clipboard.writeText(''); }")
        await asyncio.sleep(0.8)
        model = await bk.eval_script(
            page, None, default=None,
            _func="() => { const e=document.querySelector('.ql-editor[contenteditable=true]'); const q=e && (window.Quill?.find?.(e) || e.__quill); if (!q || typeof q.getContents !== 'function') return null; return {html:q.root.innerHTML, ops:q.getContents().ops}; }",
            _arg=None,
        )
        if not isinstance(model, dict) or not isinstance(model.get("ops"), list):
            raise PlatformDownError("搜狐无法读取 Quill 模型，已在提交前停止")
        if not "".join(
            op.get("insert", "") for op in model["ops"]
            if isinstance(op, dict) and isinstance(op.get("insert"), str)
        ).strip():
            raise PlatformDownError("搜狐 Quill 模型正文为空，已在提交前停止")
        expected = bk.summarize_html_structure(html)
        actual = bk.summarize_html_structure(str(model.get("html") or ""))
        preserved = bk.format_structure_preserved(expected, actual, "rich_degraded")
        result = bk.BodyWriteResult(
            strategy="trusted_html_paste", capability="rich_degraded",
            expected_structure=expected, actual_structure=actual,
            format_preserved=preserved, dispatched=True,
            reason="quill_delta_verified" if preserved else "quill_delta_mismatch",
        )
        self._body_write_result = result
        self._body_editor_root = page
        self._body_editor_selector = _QUILL_SELECTOR
        if not preserved:
            raise PlatformDownError("搜狐真实粘贴后 Quill 模型与原文不符")
        return result

    async def _upload_and_rewrite_images(
        self, root: "Page", selector: str, html: str, inline: dict
    ) -> str:
        """预检所有本地图，逐个上传一次，再原位换成 CDN 图片。"""

        local_paths: list[str] = []
        for match in _HTML_IMG_TAG_RE.finditer(html):
            src_match = _IMG_SRC_RE.search(match.group(0))
            if not src_match or not src_match.group(1):
                raise PlatformDownError("搜狐正文图片缺少 src")
            local = str(_resolve_inline_local(src_match.group(1), inline) or "")
            if not local:
                raise PlatformDownError("搜狐正文图片缺少可上传的本地文件")
            try:
                with open(local, "rb") as file:
                    file.read(1)
            except OSError as exc:
                raise PlatformDownError("搜狐正文图片本地文件不可读取") from exc
            local_paths.append(local)

        local_iter = iter(local_paths)
        uploaded: dict[str, str] = {}

        async def _repl(m: re.Match) -> str:
            local = next(local_iter)
            cdn = uploaded.get(local)
            if cdn is None:
                cdn = await self._upload_inline_image(root, selector, local)
                if not cdn:
                    raise PlatformDownError("搜狐正文图片上传失败，已停止以避免重复请求")
                uploaded[local] = cdn
            # Keep the portal-rendered element and its layout/alt attributes;
            # only the local image reference must become a platform CDN URL.
            tag = m.group(0)
            src_match = _IMG_SRC_RE.search(tag)
            if src_match is None:
                raise PlatformDownError("搜狐正文图片缺少 src")
            start, end = src_match.span(1)
            return tag[:start] + _escape_html(cdn) + tag[end:]

        return await _async_sub(_HTML_IMG_TAG_RE, _repl, html)

    async def _upload_inline_image(
        self, root: "Page", selector: str, local_path: str
    ) -> str:
        """合成 ClipboardEvent('paste') 把本地图喂给搜狐 Quill image handler,轮询读回新出现的
        http(s)// 图床 URL(拒 data: base64),拿到后删掉临时图。protocol-relative 补 https:。
        一旦 paste 可能送达而结果不明，直接停止，不再次派发。"""
        try:
            with open(local_path, "rb") as f:
                data = f.read()
        except OSError as exc:
            raise PlatformDownError("搜狐正文图片本地文件不可读取") from exc
        b64 = base64.b64encode(data).decode("ascii")
        mime = _mime_from_ext(local_path)
        name = PurePath(local_path).name

        try:
            res = await asyncio.wait_for(
                root.evaluate(_PASTE_IMAGE_JS, [selector, b64, mime, name]),
                timeout=10.0,
            )
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("搜狐正文图片粘贴结果不确定，已停止以避免重复上传") from exc
        if res == "no-editor":
            raise PlatformDownError("搜狐正文编辑器在图片粘贴前消失")
        if res != "ok":
            raise PlatformDownError("搜狐正文图片粘贴结果不确定，已停止以避免重复上传")

        # 轮询找"新出现且是 http(s)// CDN 的 img"。
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 25.0
        raw_src = ""
        while loop.time() < deadline:
            s = await bk.eval_script(
                root, None, default="", _func=_READ_NEW_IMG_JS, _arg=selector
            )
            if isinstance(s, str) and s:
                raw_src = s
                break
            await asyncio.sleep(0.5)
        if not raw_src:
            raise PlatformDownError("搜狐正文图片上传回执不明，已停止以避免重复上传")
        # 删掉临时 paste 图(连同只含它的空段)。
        await bk.eval_script(
            root, None, default=None, _func=_DEL_IMG_JS, _arg=[selector, raw_src]
        )
        if raw_src.startswith("//"):
            return "https:" + raw_src
        return raw_src


    # ── 摘要 ──────────────────────────────────────────────────────────────────
    async def _fill_summary(
        self, page: "Page", summary: str, *, desktop_execution: bool = False
    ) -> None:
        if not (summary or "").strip():
            return
        if self._v2_rules_enabled:
            field = await self._first_visible_configured(
                page, self._v2_selectors("summary")
            )
            if field is None:
                raise PlatformDownError("搜狐摘要框未出现")
            await field.fill(
                summary, timeout=int(self._v2_timeout("field_s", 20.0) * 1000)
            )
            if await field.input_value() != summary:
                raise PlatformDownError("搜狐摘要真实输入后回读不符")
            return
        if desktop_execution:
            field = page.locator(
                'textarea.abstract-main-textarea,textarea[placeholder*="摘要"]'
            )
            if await field.count() != 1:
                raise PlatformDownError("搜狐摘要框未唯一出现")
            await field.fill(summary, timeout=5000)
            if await field.input_value() != summary:
                raise PlatformDownError("搜狐摘要真实输入后回读不符")
            return
        await bk.eval_script(page, None, default=None, _func=_SUMMARY_JS, _arg=summary)

    # ── 封面(best-effort)────────────────────────────────────────────────────
    async def _set_candidate_cover_file(self, page: "Page", cover_path: str) -> None:
        """Open the verified cover tab before locating its unique file input."""
        rules = self._online_page_rules
        if rules is None:
            raise PlatformDownError("搜狐封面规则不可用")
        if self._v2_rules_enabled:
            selectors = self._v2_selectors("cover")
            opener = await self._first_visible_configured(page, selectors)
            if opener is not None:
                try:
                    if await opener.get_attribute("type") == "file":
                        await opener.set_input_files(cover_path)
                        return
                except Exception:  # noqa: BLE001 try the configured dialog path
                    pass
                await opener.click(
                    timeout=int(self._v2_timeout("field_s", 20.0) * 1000)
                )
            for selector in selectors:
                try:
                    candidate = page.locator(selector)
                    count = await candidate.count()
                    for index in range(count):
                        file_input = candidate.nth(index) if count > 1 else candidate
                        if await file_input.get_attribute("type") == "file":
                            await file_input.set_input_files(cover_path)
                            return
                except Exception:  # noqa: BLE001 continue ordered fallbacks
                    continue
            raise PlatformDownError("搜狐封面文件输入未出现")
        cover = rules["fields"]["cover"]
        opener = page.locator(cover["locator"])
        if await opener.count() != 1 or not await opener.is_visible():
            raise PlatformDownError("搜狐封面入口未唯一出现")
        await opener.click(timeout=5000)
        dialog = page.locator(".el-dialog[role='dialog']:visible")
        await dialog.wait_for(state="visible", timeout=5000)
        if await dialog.count() != 1:
            raise PlatformDownError("搜狐封面弹层未唯一出现")
        local_tab = dialog.get_by_text(
            cover["overlay"]["upload_tab_label"], exact=True,
        )
        if await local_tab.count() != 1:
            raise PlatformDownError("搜狐本地上传入口未唯一出现")
        await local_tab.click(timeout=5000)
        file_input = page.locator(cover["file_input_locator"])
        await file_input.wait_for(state="attached", timeout=5000)
        if await file_input.count() != 1:
            raise PlatformDownError("搜狐封面文件输入未唯一出现")
        await file_input.set_input_files(cover_path)

    async def _upload_cover(
        self, page: "Page", cover_path: str, step, *, desktop_execution: bool = False
    ) -> None:
        if not cover_path:
            return
        if desktop_execution:
            await self._upload_cover_desktop(page, cover_path)
            return
        if self._online_rules_enabled:
            try:
                await self._set_candidate_cover_file(page, cover_path)
            except Exception:
                await self._dismiss_cover_dialog(page)
                raise
        else:
            # 旧路径保持原行为；新版只用已验证的弹层内唯一输入框。
            opened = await bk.eval_script(page, None, default="", _func=_COVER_OPEN_JS, _arg=None)
            if not opened:
                step("封面入口(.cover-button)未找到,跳过(搜狐会自动取正文首图)")
                return
            in_sel = None
            if await bk.has_element(page, "css", "input#new-file", "", 8.0):
                in_sel = "input#new-file"
            elif await bk.has_element(page, "css", '.el-dialog input[type="file"]', "", 3.0):
                in_sel = '.el-dialog input[type="file"]'
            if in_sel is None:
                step("封面弹窗 file input 未出现,跳过")
                await self._dismiss_cover_dialog(page)
                return
            try:
                await bk.set_files_on_input(page, in_sel, cover_path)
            except Exception as exc:  # noqa: BLE001
                step("封面 SetFiles 失败,跳过:" + str(exc))
                await self._dismiss_cover_dialog(page)
                return
        # ③④ 等图床回填并选中唯一候选图片；新版已在派发前切至本地上传。
        loop = asyncio.get_event_loop()
        deadline = loop.time() + self._v2_timeout("upload_s", 30.0)
        selected = False
        while loop.time() < deadline and not selected:
            selector = _COVER_SELECT_UNIQUE_JS if self._online_rules_enabled else _COVER_SELECT_JS
            r = await bk.eval_script(page, None, default="", _func=selector, _arg=None)
            if r == "selected":
                selected = True
            elif r == "ambiguous":
                await self._dismiss_cover_dialog(page)
                return
            elif r == "dialog-gone":
                step("封面弹窗意外关闭,跳过")
                return
            if not selected:
                await asyncio.sleep(0.8)
        if not selected:
            step("封面上传超时(图床未回填),跳过")
            await self._dismiss_cover_dialog(page)
            return
        # ⑤ 点可见且解禁的「确定」。
        confirmed = False
        for _ in range(10):
            r = await bk.eval_script(page, None, default=False, _func=_COVER_CONFIRM_JS, _arg=None)
            if r:
                confirmed = True
                break
            await asyncio.sleep(0.5)
        if not confirmed:
            step("封面「确定」未解禁,跳过")
            await self._dismiss_cover_dialog(page)
            return
        # ⑥ 验证封面区回填(不回填也不阻断,搜狐有自动封面兜底)。
        filled = False
        rb_deadline = loop.time() + 8.0
        while loop.time() < rb_deadline:
            r = await bk.eval_script(page, None, default=False, _func=_COVER_FILLED_JS, _arg=None)
            if r:
                filled = True
                break
            await asyncio.sleep(0.8)
        step("封面已上传" if filled else "封面已提交(回填确认超时,通常仍生效)")

    async def _upload_cover_desktop(self, page: "Page", cover_path: str) -> None:
        opener = page.locator(".cover-button")
        if await opener.count() != 1 or not await opener.is_visible():
            raise PlatformDownError("搜狐封面入口未唯一出现")
        await opener.click(timeout=5000)
        file_input = page.locator('input#new-file,.el-dialog input[type="file"]')
        if await file_input.count() != 1:
            raise PlatformDownError("搜狐封面文件输入不唯一")
        await file_input.set_input_files(cover_path)
        dialog = page.locator(".el-dialog:visible")
        if await dialog.count() != 1:
            raise PlatformDownError("搜狐封面弹窗不唯一")
        local_tab = dialog.get_by_text("本地上传", exact=True)
        if await local_tab.count() == 1:
            await local_tab.click(timeout=5000)
        tiles = dialog.locator('img[src^="http"]')
        if await tiles.count() != 1:
            raise PlatformDownError("搜狐封面上传结果未唯一回显")
        await tiles.click(timeout=5000)
        confirm = dialog.get_by_role("button", name="确定", exact=True)
        if await confirm.count() != 1:
            raise PlatformDownError("搜狐封面确认按钮不唯一")
        await confirm.click(timeout=5000)
        await dialog.wait_for(state="hidden", timeout=10000)

    async def _dismiss_cover_dialog(self, page: "Page") -> None:
        await bk.eval_script(page, None, default=None, _func=_COVER_DISMISS_JS, _arg=None)

    async def _wait_for_reviewed_result(
        self, page: "Page", article: Article, *, final_click_at: float | None = None,
    ) -> None:
        """Keep the clicked page open while its management list renders.

        This only observes the existing click. A pending review row never
        becomes published evidence; the shared navigation observer remains
        responsible for the final result. When Sohu has already navigated to
        its creator management list and confirmed this attempt's row as
        ``review_pending``, bounded read-only reloads of that management list
        let the static SPA reflect a completed review within the configured
        observation window without ever returning to the editor or resubmitting.
        """
        rules = self._online_page_rules or {}
        observation = rules.get("post_submit_observation", {})
        seconds = observation.get("management_list_wait_seconds", 0)
        if type(seconds) is not int or not 0 <= seconds <= 25:
            return
        timeout_seconds = observation.get("timeout_seconds", 0)
        max_wait_seconds = (
            min(timeout_seconds - 15, 100)
            if type(timeout_seconds) is int and timeout_seconds > seconds + 15
            else seconds
        )
        loop = asyncio.get_running_loop()
        start = loop.time()
        window_start = final_click_at if final_click_at is not None else start
        initial_deadline = start + seconds
        extended_deadline = max(
            initial_deadline,
            min(start + max(seconds, max_wait_seconds), window_start + max(seconds, max_wait_seconds)),
        )
        reloads_done = 0
        next_reload_at: float | None = None
        review_pending_observed = False
        while True:
            now = loop.time()
            route = _navigation_route_class(page.url or "")
            deadline = (
                extended_deadline
                if review_pending_observed and route == "creator_management"
                else initial_deadline
            )
            if now >= deadline:
                return
            if page.is_closed():
                return
            if route not in {"creator_editor", "creator_management"}:
                return
            if route == "creator_management":
                try:
                    kind = await asyncio.wait_for(
                        self.classify_post_submit_navigation(page, article), 2.0,
                    )
                except Exception:  # noqa: BLE001 read-only probe
                    kind = None
                if (
                    kind == "submitted_list"
                    or self._post_submit_classification in {
                        "child_id_mismatch",
                        "parent_subject_mismatch", "parent_identity_invalid",
                    }
                    or (
                        self._post_submit_classification == "child_name_mismatch"
                        and getattr(self, "_last_management_names_present", True)
                    )
                ):
                    return
                if self._post_submit_classification == "review_pending":
                    review_pending_observed = True
                if (
                    self._post_submit_classification == "review_pending"
                    and extended_deadline > initial_deadline
                    and reloads_done < _REVIEW_PENDING_MAX_RELOADS
                ):
                    if next_reload_at is None:
                        next_reload_at = loop.time() + _REVIEW_PENDING_RELOAD_INTERVAL_SECONDS
                    elif loop.time() >= next_reload_at and loop.time() + 5.0 < extended_deadline:
                        # Re-check the route immediately before reloading so we
                        # can never reload an editor page or trigger a resubmit.
                        if _navigation_route_class(page.url or "") != "creator_management":
                            return
                        reload_fn = getattr(page, "reload", None)
                        if not callable(reload_fn):
                            return
                        reloads_done += 1
                        self._reloading_management_list = True
                        try:
                            await asyncio.wait_for(
                                reload_fn(wait_until="domcontentloaded", timeout=15000),
                                16.0,
                            )
                            if callable(getattr(page, "wait_for_load_state", None)):
                                await _wait_load(page, 5000)
                        except Exception:  # noqa: BLE001 read-only refresh best effort
                            pass
                        finally:
                            self._reloading_management_list = False
                        next_reload_at = loop.time() + _REVIEW_PENDING_RELOAD_INTERVAL_SECONDS
                        continue
            await asyncio.sleep(
                min(0.5, max(0, deadline - loop.time()))
            )

    # ── 发布并抓链接 ──────────────────────────────────────────────────────────
    async def _click_publish_and_extract(
        self,
        page: "Page",
        on_step: "OnStep | None" = None,
        *, article: Article | None = None, desktop_execution: bool = False,
    ) -> str:
        """点「发布」li → 处理 el-dialog 二次确认 → 检测成功/被拒 → 抓原文链接。"""
        publish_button = None
        if self._online_rules_enabled:
            publish_button = await self._online_submit_button(page)
            if publish_button is None:
                raise PlatformDownError("搜狐唯一发布按钮未确认，已停止")
        elif not await _wait_visible_ok(page, _PUBLISH_BTN_SELECTOR, 15.0):
            raise PlatformDownError("发布按钮未出现")
        dismiss_online = bool(
            self._v2_rules_enabled
            and self._online_page_rules
            and self._online_page_rules.get("policies", {}).get(
                "dismiss_overlays_before_submit"
            ) is True
        )
        if not self._online_rules_enabled or dismiss_online:
            await self._dismiss_overlays(page, desktop_execution=desktop_execution)
        if on_step is None:
            raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
        if self._v2_rules_enabled:
            if self._final_submit_attempted:
                raise UnknownError("搜狐最终提交已尝试，禁止再次点击")
            self._final_submit_attempted = True
        self._submission_receipt = None
        self._accepted_post_id = ""
        self._accepted_account_id = ""
        self._post_submit_classification = "not_checked"
        editor_url = page.url or ""
        if await bk.eval_script(page, None, default=False, _func=_SCOPED_SUBMIT_ERROR_JS, _arg=None):
            raise PlatformDownError("最终提交前已有平台错误提示")
        if desktop_execution:
            publish_button = page.locator(_PUBLISH_BTN_SELECTOR)
            if await publish_button.count() != 1:
                raise PlatformDownError("搜狐发布按钮不唯一")
            await publish_button.click(timeout=5000, trial=True)

        # 仅接受本次最终点击之后的明确发布 API 回执。
        loop = asyncio.get_event_loop()
        receipt = loop.create_future()
        response_tasks: set[asyncio.Task] = set()
        submit_requests: set[object] = set()
        settled_requests: set[object] = set()
        finished_requests: set[object] = set()
        failed_requests: set[object] = set()
        submit_failure = {"hit": False}
        final_click_armed = False
        # Fixed, bounded categories only.  In particular, neither response
        # content nor route values may enter the persisted diagnostic log.
        submit_diagnostic = {
            "request": "not_observed",
            "response": "not_observed",
            "route": "editor_stayed",
            "list": "not_checked",
            "error": "none",
        }

        async def emit_submit_diagnostic() -> None:
            try:
                current_route = _navigation_route_class(page.url or "")
                if (_navigation_route_class(editor_url) == "creator_editor"
                        and current_route == "creator_management"):
                    submit_diagnostic["route"] = "editor_to_management"
                elif (_navigation_route_class(editor_url) == "creator_editor"
                      and current_route == "creator_editor"):
                    submit_diagnostic["route"] = "editor_stayed"
                elif _navigation_route_class(editor_url) != "creator_editor":
                    submit_diagnostic["route"] = "start_not_editor"
                else:
                    submit_diagnostic["route"] = "editor_to_other"
                if current_route == "creator_management":
                    try:
                        list_ready = await asyncio.wait_for(
                            self._post_submit_content_list(page, editor_url), 2.0
                        )
                        submit_diagnostic["list"] = (
                            "loaded" if list_ready else "not_loaded"
                        )
                    except Exception:  # noqa: BLE001 - passive diagnostic only
                        submit_diagnostic["list"] = "probe_error"
                _log.info("sohu submit observation", extra={"fields": {
                    "sohu_submit_request": submit_diagnostic["request"],
                    "sohu_submit_response": submit_diagnostic["response"],
                    "sohu_submit_route": submit_diagnostic["route"],
                    "sohu_submit_list": submit_diagnostic["list"],
                    "sohu_submit_error": submit_diagnostic["error"],
                }})
            except Exception:  # noqa: BLE001 - diagnostics must never mask publish outcome
                pass

        async def capture_publish_response(response) -> None:
            response_unreadable = False
            try:
                body = await asyncio.wait_for(response.text(), 8.0)
            except Exception:  # noqa: BLE001
                body = ""
                response_unreadable = True
                submit_diagnostic["response"] = "unreadable"
            if _publish_response_explicit_failure(response.status, body):
                submit_failure["hit"] = True
                bk.reject_final_click_success()
                bk.mark_final_request_status("failed")
                bk.mark_final_receipt_status("business_rejected")
                submit_diagnostic["response"] = (
                    "http_failure" if not 200 <= response.status < 300
                    else "business_failure"
                )
                submit_diagnostic["error"] = "publish_response"
                return
            evidence = _publish_response_evidence(response.status, body, response.url or "")
            if evidence:
                if not submit_failure["hit"]:
                    submit_diagnostic["response"] = "business_accepted"
                    bk.mark_final_receipt_status("business_accepted")
                if not receipt.done():
                    receipt.set_result(evidence)
            elif (not response_unreadable and submit_diagnostic["response"]
                  not in {"business_accepted", "business_failure", "http_failure"}):
                submit_diagnostic["response"] = "no_acceptance_evidence"

        def watch_publish_request(request) -> None:
            if (final_click_armed and str(getattr(request, "method", "")).upper() == "POST"
                    and _is_publish_api_url(getattr(request, "url", ""))):
                submit_requests.add(request)
                submit_diagnostic["request"] = "dispatched"
                bk.mark_final_request_status("dispatched")

        def watch_publish_response(response) -> None:
            if receipt.done() or not final_click_armed or not _is_publish_api_url(response.url or ""):
                return
            request = getattr(response, "request", None)
            if request not in submit_requests:
                return
            settled_requests.add(request)
            submit_diagnostic["request"] = "response_observed"
            bk.mark_final_request_status("response_observed")
            task = asyncio.create_task(capture_publish_response(response))
            response_tasks.add(task)
            task.add_done_callback(response_tasks.discard)

        def watch_publish_finished(request) -> None:
            if request in submit_requests:
                finished_requests.add(request)

        def watch_publish_failed(request) -> None:
            if request in submit_requests:
                failed_requests.add(request)

        async def may_click_confirmation() -> bool:
            if (receipt.done() or submit_requests or submit_failure["hit"] or
                    _navigation_route_class(page.url or "") != "creator_editor"):
                return False
            return (await bk.eval_script(
                page, None, default=None, _func=_SCOPED_SUBMIT_ERROR_JS, _arg=None
            )) is False

        await on_step("提交搜狐最终发布", "final_submit_started")
        if self._online_rules_enabled:
            if not await self._online_fields_ready(page, self._online_expected_title):
                raise UnknownError("检查点后搜狐账号或必填内容已变化，未点击，禁止再次尝试")
            publish_button = await self._online_submit_button(page)
            if publish_button is None:
                raise UnknownError("检查点后搜狐发布按钮已变化，未点击，禁止再次尝试")
        page.on("request", watch_publish_request)
        page.on("response", watch_publish_response)
        page.on("requestfinished", watch_publish_finished)
        page.on("requestfailed", watch_publish_failed)
        final_click_at: float | None = None
        try:
            # The desktop path dispatches one trusted browser click.
            final_click_armed = True
            final_click_at = loop.time()
            bk.note_final_publish_click(page)
            try:
                if desktop_execution or self._online_rules_enabled:
                    await publish_button.click(timeout=5000)
                    clicked = True
                else:
                    clicked = await bk.eval_script(
                        page, None, default=False, _func=_CLICK_SEL_JS, _arg=_PUBLISH_BTN_SELECTOR
                    )
            except Exception:  # noqa: BLE001 - navigation can destroy the click context
                clicked = False
            # A false return can follow a delivered click and a navigation.  Do
            # not click again; passively observe only this attempt's evidence.
            click_uncertain = not clicked
            if clicked is True:
                bk.note_final_publish_click_completed(page)

            # 搜狐点发布后可能弹 element-ui 二次确认。只在唯一确认面板内定位一次，
            # continuation 必须先持久化；任何点击不确定性都不能触发第二次尝试。
            confirm_mode = self._v2_step_mode("confirm") if self._v2_rules_enabled else "optional"
            if confirm_mode == "required":
                bk.require_publish_confirmation()
            if not click_uncertain and confirm_mode != "skip":
                await asyncio.sleep(1.5)
                if await may_click_confirmation():
                    try:
                        confirmed = await self._click_publish_confirmation_once(
                            page, on_step,
                            timeout=min(6.0, self._v2_timeout("field_s", 6.0)),
                            receipt=receipt,
                            can_confirm=may_click_confirmation,
                            desktop_execution=(
                                desktop_execution or self._online_rules_enabled
                            ),
                        )
                        if confirmed:
                            final_click_at = loop.time()
                    except UnknownError:
                        # The confirmation may have been delivered before its
                        # execution context vanished.  Observe without clicking.
                        click_uncertain = True
        except Exception:  # noqa: BLE001 - a delivered click may destroy the page context
            # Keep the listeners alive after the first click. A response for
            # that very click can still arrive while a confirmation probe or
            # navigation raises; detaching here discards authoritative proof.
            click_uncertain = True
            submit_diagnostic["error"] = "observer_error"

        async def accepted_receipt() -> str:
            article_id, account_id = receipt.result()
            # Response callbacks can run outside this publish task's ContextVar
            # context. Persist the accepted status from the task that returns it.
            bk.mark_final_request_status("response_observed")
            bk.mark_final_receipt_status("business_accepted")
            self._accepted_post_id = article_id
            self._accepted_account_id = account_id
            self._submission_receipt = "publish_api_accepted"
            if article is not None:
                await self._wait_for_reviewed_result(
                    page, article, final_click_at=final_click_at,
                )
            if account_id:
                return f"https://www.sohu.com/a/{article_id}_{account_id}"
            return ""

        # 轮询发布结果。
        configured_observation = self._v2_timeout(
            "post_submit_observation_s", _PUBLISH_RESULT_TIMEOUT_SECONDS
        )
        deadline = loop.time() + (
            configured_observation if self._v2_rules_enabled else (
                _UNCERTAIN_CLICK_OBSERVE_SECONDS if click_uncertain
                else _PUBLISH_RESULT_TIMEOUT_SECONDS
            )
        )
        deferred_challenge_err: Exception | None = None
        try:
            while True:
                if submit_failure["hit"]:
                    bk.reject_final_click_success()
                    raise UnknownError("搜狐本次发布请求返回失败，结果待核验且禁止重试")
                if receipt.done():
                    return await accepted_receipt()
                if loop.time() >= deadline:
                    if deferred_challenge_err is not None:
                        raise deferred_challenge_err
                    if click_uncertain:
                        raise UnknownError("搜狐最终发布点击结果不确定，禁止再次点击")
                    raise UnknownError(
                        "点发布后未检测到可归属于本次提交的成功回执，"
                        "发布结果未知，禁止自动重试"
                    )
                # A post-click management-list transition is scoped to this
                # attempt only when the editor route was the starting point and
                # the list itself has rendered.  Old rows are not inspected.
                try:
                    if await bk.eval_script(
                        page, None, default=False, _func=_SCOPED_SUBMIT_ERROR_JS, _arg=None
                    ):
                        submit_diagnostic["error"] = "scoped_ui"
                        raise ContentRejectedError("搜狐本次提交出现平台错误提示")
                    await self._guard_after_publish(page)
                    if any(not task.done() for task in response_tasks):
                        await asyncio.sleep(0.1)
                        continue
                    if submit_requests and await self._post_submit_content_list(page, editor_url):
                        # The request can precede a SPA transition while its
                        # response arrives later. An old list row cannot
                        # promote an unsettled submission to success.
                        if submit_failure["hit"]:
                            bk.reject_final_click_success()
                            raise UnknownError("搜狐本次发布请求返回失败，结果待核验且禁止重试")
                        if deferred_challenge_err is not None:
                            raise deferred_challenge_err
                        if (len(submit_requests) == 1
                                and not failed_requests
                                and submit_requests <= settled_requests
                                and submit_requests <= finished_requests):
                            self._submission_receipt = "post_submit_content_list"
                            bk.mark_final_receipt_status("loaded_content_list")
                            return ""
                    # After navigation, the management list can contain old
                    # rejected rows. Only the scoped, visible error probe above
                    # may classify this attempt as rejected.
                except (LoginRequiredError, CaptchaError, AccountBannedError) as exc:
                    # A post-click redirect can reach passport before the
                    # response task for this same publish request finishes.
                    # Keep observing that request; an accepted receipt takes
                    # precedence over a later session challenge.
                    if receipt.done() and not submit_failure["hit"]:
                        return await accepted_receipt()
                    deferred_challenge_err = exc
                    bk.reject_final_click_success()
                    submit_diagnostic["error"] = "observer_error"
                    await asyncio.sleep(1.0)
                    continue
                except (ContentRejectedError, RateLimitError, UnknownError):
                    if receipt.done() and not submit_failure["hit"]:
                        return await accepted_receipt()
                    raise
                except Exception:  # noqa: BLE001 - passive observation only
                    # Browser probes may fail as the editor navigates. The
                    # request listener remains authoritative and no click is
                    # retried while waiting for its result.
                    submit_diagnostic["error"] = "observer_error"
                    if receipt.done() and not submit_failure["hit"]:
                        return await accepted_receipt()
                await asyncio.sleep(1.0)
        finally:
            try:
                page.remove_listener("request", watch_publish_request)
            except Exception:  # noqa: BLE001
                pass
            try:
                page.remove_listener("response", watch_publish_response)
            except Exception:  # noqa: BLE001
                pass
            try:
                page.remove_listener("requestfinished", watch_publish_finished)
            except Exception:  # noqa: BLE001
                pass
            try:
                page.remove_listener("requestfailed", watch_publish_failed)
            except Exception:  # noqa: BLE001
                pass
            for task in response_tasks:
                task.cancel()
            await emit_submit_diagnostic()

    async def _post_submit_content_list(self, page: "Page", editor_url: str) -> bool:
        if _navigation_route_class(editor_url) != "creator_editor":
            return False
        if _navigation_route_class(page.url or "") != "creator_management":
            return False
        return bool(await bk.eval_script(
            page, None, default=False, _func=_MANAGEMENT_LIST_READY_JS, _arg=None
        ))

    # ── 浮层 / 入口 / 二次确认 ────────────────────────────────────────────────
    async def _dismiss_overlays(
        self, page: "Page", *, desktop_execution: bool = False
    ) -> None:
        if desktop_execution:
            for label in ("我知道了", "知道了", "跳过", "关闭"):
                button = page.get_by_role("button", name=label, exact=True)
                if await button.count() == 1 and await button.is_visible():
                    await button.click(timeout=2000)
            return
        await bk.eval_script(page, None, default=None, _func=_DISMISS_OVERLAYS_JS, _arg=None)

    async def _record_page_leg_probe(self, page: "Page", leg: str) -> None:
        if leg not in {"direct", "management"}:
            raise ValueError("invalid Sohu navigation leg")
        try:
            raw = await bk.eval_script(
                page, None, default=None, _func=_PAGE_LEG_DOM_JS,
                _arg={"title": _TITLE_SELECTOR},
            )
            entry = await bk.eval_script(
                page, None, default=None, _func=_PUBLISH_ENTRY_COUNT_JS, _arg=None,
            )
        except Exception:  # noqa: BLE001 - diagnostics cannot stop publishing
            raw, entry = None, None
        root = raw.get("root") if isinstance(raw, dict) else None
        if root not in bk.SOHU_ROOT_STATES or root == "unobserved":
            root = "probe_error"
        bk.mark_sohu_editor_probe(**{
            f"{leg}_root_state": root,
            f"{leg}_frame_count": _editor_count_bucket(raw.get("frames") if isinstance(raw, dict) else None),
            f"{leg}_title_candidates": _editor_count_bucket(raw.get("titles") if isinstance(raw, dict) else None),
            f"{leg}_entry_candidates": _editor_count_bucket(entry),
        })

    async def _record_editor_surface_probe(self, page: "Page") -> None:
        try:
            counts = await bk.eval_script(
                page, None, default=None, _func=_EDITOR_SURFACE_COUNT_JS,
                _arg={"title": _TITLE_SELECTOR, "body": _QUILL_SELECTOR},
            )
            if not isinstance(counts, list) or len(counts) != 2:
                counts = [None, None]
            bk.mark_sohu_editor_probe(
                title_candidates=_editor_count_bucket(counts[0]),
                body_editors=_editor_count_bucket(counts[1]),
            )
        except Exception:  # noqa: BLE001 - diagnostics cannot alter publishing
            bk.mark_sohu_editor_probe(title_candidates="probe_error", body_editors="probe_error")
        try:
            before = self._sohu_editor_tab_ids_before
            if self._sohu_entry_clicked:
                bk.mark_sohu_editor_probe(after_click_route=_navigation_route_class(page.url or ""))
            if self._sohu_entry_clicked and before is not None:
                tabs = page.context.pages
                opened = sum(id(tab) not in before and
                             _navigation_route_class(tab.url or "") == "creator_editor"
                             for tab in tabs)
                bk.mark_sohu_editor_probe(new_editor_tabs=_editor_count_bucket(opened))
            elif self._sohu_entry_clicked:
                bk.mark_sohu_editor_probe(new_editor_tabs="probe_error")
        except Exception:  # noqa: BLE001
            bk.mark_sohu_editor_probe(new_editor_tabs="probe_error")

    async def _click_publish_entry(self, page: "Page") -> bool:
        """点搜狐创作中心的「发布内容」按钮;返回是否实际找到并点击了入口。"""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 10.0
        self._sohu_entry_clicked = False
        try:
            self._sohu_editor_tab_ids_before = {id(tab) for tab in page.context.pages}
        except Exception:  # noqa: BLE001
            self._sohu_editor_tab_ids_before = None
        entry = (self._online_page_rules or {}).get("management_entry")
        if self._v2_rules_enabled:
            entry_args = {
                "directSelector": ",".join(self._v2_selectors("management_entry")),
                "exactVisibleLabels": list(self._v2_labels("management_entry")),
            }
        else:
            entry_args = (
                {"directSelector": entry["direct_selector"],
                 "exactVisibleLabels": entry["exact_visible_labels"]}
                if entry else None
            )
        while loop.time() < deadline:
            count = await bk.eval_script(page, None, default=None, _func=_PUBLISH_ENTRY_COUNT_JS, _arg=None)
            bk.mark_sohu_editor_probe(entry_candidates=_editor_count_bucket(count))
            r = await bk.eval_script(page, None, default="", _func=_PUBLISH_ENTRY_JS, _arg=entry_args)
            if r in {"direct-entry", "text-entry", "btn-publish", "text-publish"}:
                self._sohu_entry_clicked = True
                return True
            await asyncio.sleep(0.5)
        if entry is not None or self._v2_rules_enabled:
            return False
        self._sohu_entry_clicked = bool(
            await bk.eval_script(
                page, None, default=False, _func=_PUBLISH_ENTRY_FALLBACK_JS, _arg=None
            )
        )
        return self._sohu_entry_clicked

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

    async def _click_v2_publish_confirmation_once(
        self, page: "Page", on_step: "OnStep", *,
        receipt: "asyncio.Future | None" = None,
    ) -> bool:
        button = await self._first_visible_configured(
            page, self._v2_selectors("confirm"),
            labels=self._v2_labels("confirm"), enabled=True,
        )
        if button is None:
            return False
        await on_step("确认搜狐最终发布", "final_submit_continuation")
        if receipt is not None and receipt.done():
            return False
        bk.note_final_publish_click(page)
        try:
            await button.click(timeout=5000)
            bk.note_final_publish_click_completed(page)
        except Exception as exc:  # noqa: BLE001 checkpointed click is uncertain
            raise UnknownError("搜狐最终确认点击结果不确定，禁止再次点击") from exc
        await on_step("搜狐确认阶段结束", "final_submit_continuation_end")
        return True

    async def _click_publish_confirmation_once(
        self, page: "Page", on_step: "OnStep", *, timeout: float,
        receipt: "asyncio.Future | None" = None,
        can_confirm: Callable[[], Awaitable[bool]] | None = None,
        desktop_execution: bool = False,
    ) -> bool:
        """Click at most one unique confirmation inside one visible publish dialog."""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            if receipt is not None and receipt.done():
                return False
            if can_confirm is not None and not await can_confirm():
                return False
            if desktop_execution:
                if self._v2_rules_enabled:
                    if await self._click_v2_publish_confirmation_once(
                        page, on_step, receipt=receipt
                    ):
                        return True
                    await asyncio.sleep(0.4)
                    continue
                dialogs = page.locator(".el-dialog:visible,.el-message-box:visible,[role='dialog']:visible")
                dialog_count = await dialogs.count()
                if dialog_count:
                    bk.require_publish_confirmation()
                if dialog_count > 1:
                    raise UnknownError("搜狐最终确认弹窗不唯一")
                if dialog_count == 1:
                    button = dialogs.get_by_role(
                        "button", name=re.compile(r"^(确认发布|确定发布|继续发布)$")
                    )
                    if await button.count() != 1:
                        raise UnknownError("搜狐最终确认按钮不唯一")
                    if self._online_rules_enabled and not await self._online_fields_ready(
                        page, self._online_expected_title
                    ):
                        raise UnknownError("搜狐最终确认前账号或必填内容已变化，禁止续点")
                    await on_step("确认搜狐最终发布", "final_submit_continuation")
                    if receipt is not None and receipt.done():
                        return False
                    if self._online_rules_enabled and not await self._online_fields_ready(
                        page, self._online_expected_title
                    ):
                        raise UnknownError("搜狐最终确认前账号或必填内容已变化，禁止续点")
                    bk.note_final_publish_click(page)
                    try:
                        await button.click(timeout=5000)
                        bk.note_final_publish_click_completed(page)
                    except Exception as exc:  # noqa: BLE001 checkpointed click is uncertain
                        raise UnknownError("搜狐最终确认点击结果不确定，禁止再次点击") from exc
                    await on_step("搜狐确认阶段结束", "final_submit_continuation_end")
                    return True
                await asyncio.sleep(0.4)
                continue
            state = await bk.eval_script(
                page,
                None,
                default="probe-error",
                _func=_PROBE_PUBLISH_CONFIRM_JS,
                _arg=None,
            )
            if state == "ready":
                if receipt is not None and receipt.done():
                    return False
                if can_confirm is not None and not await can_confirm():
                    return False
                bk.require_publish_confirmation()
                if self._online_rules_enabled and not await self._online_fields_ready(
                    page, self._online_expected_title
                ):
                    raise UnknownError("搜狐最终确认前账号或必填内容已变化，禁止续点")
                await on_step("确认搜狐最终发布", "final_submit_continuation")
                if receipt is not None and receipt.done():
                    return False
                if can_confirm is not None and not await can_confirm():
                    return False
                if self._online_rules_enabled and not await self._online_fields_ready(
                    page, self._online_expected_title
                ):
                    raise UnknownError("搜狐最终确认前账号或必填内容已变化，禁止续点")
                bk.note_final_publish_click(page)
                clicked = await bk.eval_script(
                    page,
                    None,
                    default=False,
                    _func=_CLICK_MARKED_PUBLISH_CONFIRM_JS,
                    _arg=None,
                )
                if not clicked:
                    raise UnknownError("搜狐最终确认点击结果不确定，禁止再次点击")
                bk.note_final_publish_click_completed(page)
                await on_step("搜狐确认阶段结束", "final_submit_continuation_end")
                return True
            if state in {"ambiguous", "probe-error"}:
                bk.require_publish_confirmation()
                raise UnknownError("搜狐最终确认面板不唯一或无法核验，禁止点击")
            await asyncio.sleep(0.4)
        return False

    # ── 文案/DOM 命中判定 ─────────────────────────────────────────────────────
    async def _has_text(self, page: "Page", pattern: str) -> bool:
        """等价 Go page.HasR("*", pattern):body innerText 命中正则即 True(异常吞掉返 False)。"""
        r = await bk.eval_script(page, None, default=False, _func=_BODY_REGEX_TEST_JS, _arg=pattern)
        return bool(r)

    async def _tencent_captcha_visible(self, page: "Page") -> bool:
        """腾讯防水墙(turing.captcha)是否真正弹出可见(搜狐后台默认预载隐藏 iframe,只认可见态)。"""
        return bool(await bk.eval_script(
            page, None, default=False, _func=_TENCENT_CAPTCHA_VISIBLE_JS, _arg=None
        ))

    async def _spa_stalled(self, page: "Page") -> bool:
        """页面是否停在「白屏/持续加载」= SPA 静态资源挂起未渲染(debug-4535/4560/4629 同证:
        4560 白屏仅剩 loading spinner、连「加载中」文字都没有,故并入 body 文本极短判定;
        4629 主框架已渲染但微前端 JS 挂起,内容区永远「加载中」)。"""
        return await self._body_text_len(page) < 15 or await self._has_text(page, "加载中")

    async def _editor_missing_error(self, page: "Page", reloads: int = 0) -> PyBrowserError:
        """标题框始终没出现时细分真因,别笼统甩「未实名/改版」误导排障。
        次序:登录失效 > 短信/验证码 > 账号资格 > 白屏/加载 > 兜底改版。"""
        await self._record_editor_surface_probe(page)
        url = (page.url or "").lower()
        if "passport.sohu.com" in url or await self._has_text(
            page, _LOGIN_PAGE_TEXT_PATTERN
        ):
            _mark_editor_navigation_result("login_page")
            return LoginRequiredError("搜狐创作中心登录态已失效,请重新登录")
        if await self._has_text(page, _SMS_VERIFY_TEXT_PATTERN):
            return LoginRequiredError(
                "触发短信验证(企业号选子账号需人工完成),请重新导入已进入后台的子账号登录态"
            )
        if await self._tencent_captcha_visible(page):
            return CaptchaError("触发腾讯防水墙滑块验证,编辑器未加载(拖拽人机验证)")
        if any(token in url for token in ("captcha", "verify", "safecheck")) or await self._has_text(
            page, _CAPTCHA_TEXT_PATTERN
        ):
            return CaptchaError("搜狐创作中心触发安全验证,编辑器未加载")
        if "addmoment" in url or await self._has_text(page, _UNVERIFIED_TEXT_PATTERN):
            return AccountBannedError("账号未实名认证,搜狐仅允许发动态")
        if await self._has_text(page, _INTEREST_CERT_EXPIRED_PATTERN):
            return AccountBannedError("搜狐号兴趣认证已过期,需在后台「更新认证」后才能发文")
        if await self._has_text(page, _BAN_TEXT_PATTERN):
            return AccountBannedError("账号被封禁/冻结")
        # Sparse account-selection pages may also look like a stalled SPA.
        # Check the explicit route or heading before the generic loading probe.
        if _ACCOUNT_SELECT_URL_TOKEN.lower() in url or await self._has_text(
            page, _ACCOUNT_SELECT_HEADING_PATTERN
        ):
            _mark_editor_navigation_result("account_selection")
            return PlatformDownError("企业号仍停留在「选择账号登录」页,子账号入口结构可能已变化")
        # 页面白屏 / 内容区持续「加载中」= SPA 未渲染出编辑器(节点网络/代理最常见:静态资源
        # g1.itc.cn 的 JS chunk 下载挂起,微前端渲染不出来)。
        if await self._spa_stalled(page):
            hint = f"已自动重载 {reloads} 次仍未渲染;" if reloads else ""
            _mark_editor_navigation_result("resource_stalled")
            return PlatformDownError(
                "搜狐后台页面白屏/持续加载,未渲染出编辑器(静态资源 g1.itc.cn 下载挂起,"
                f"{hint}多为节点网络/代理对 CDN 连接异常,非账号问题)"
            )
        _mark_editor_navigation_result("title_missing")
        return PlatformDownError("搜狐编辑器可见标题控件未出现,页面结构可能已改版")

    async def _body_text_len(self, page: "Page") -> int:
        """body 可见文本(去空白)长度,判白屏(SPA 未渲染)。异常返大数,拿不到时不误判白屏。"""
        try:
            n = await page.evaluate(
                "() => ((document.body && document.body.innerText) || '').replace(/\\s+/g, '').length"
            )
            return int(n) if isinstance(n, (int, float)) else 9999
        except Exception:  # noqa: BLE001
            return 9999


# ── page 级小工具 ───────────────────────────────────────────────────────────────


async def _has(page: "Page", selector: str) -> bool:
    """等价 Go page.Has(css):元素存在即 True(异常吞掉返 False)。"""
    try:
        return await page.locator(selector).count() > 0
    except Exception:  # noqa: BLE001
        return False


async def _wait_visible_ok(page: "Page", selector: str, timeout: float) -> bool:
    """等价 Go `_, err := WaitVisibleBy(...); err == nil`:可见返 True,超时返 False。"""
    try:
        await bk.wait_visible(page, "css", selector, "", timeout)
        return True
    except Exception:  # noqa: BLE001
        return False


async def _wait_load(page: "Page", timeout_ms: float) -> None:
    """等价 Go rod.Try(MustWaitLoad):容忍 load 不触发。"""
    try:
        await page.wait_for_load_state("load", timeout=timeout_ms)
    except Exception:  # noqa: BLE001
        pass


# ── 纯逻辑辅助(单测覆盖,无浏览器依赖)──────────────────────────────────────────

_HTML_IMG_TAG_RE = re.compile(r"(?i)<img\b[^>]*>")
# Go imgSrcRE 只匹配双引号 src(渲染器输出即双引号);保持一致。
_IMG_SRC_RE = re.compile(r'(?i)\bsrc\s*=\s*"([^"]*)"')
_SOHU_NEWS_PUBLISH_V2_RE = re.compile(
    r"^https://mp\.sohu\.com/mpbp/bp/news/v4/news/publish/v2(?:[?#]|$)", re.I
)






def _is_publish_api_url(url: str) -> bool:
    """Only accept Sohu article-submit endpoints; draft saves are never receipts."""
    return bool(_SOHU_NEWS_PUBLISH_V2_RE.match(str(url or "")))


def _publish_response_explicit_failure(status: int, body: str) -> bool:
    """Classify only explicit rejection from the scoped final publish response."""
    if int(status or 0) >= 400:
        return True
    try:
        payload = json.loads(body)
    except (json.JSONDecodeError, TypeError):
        return False
    if not isinstance(payload, dict):
        return False
    if payload.get("success") is False:
        return True
    code = payload.get("code")
    if code is not None and str(code).strip() not in {"2000000"}:
        return True
    for key in ("status", "ret", "errorCode"):
        if key in payload and payload[key] is not None:
            if str(payload[key]).strip().lower() not in {"0", "200", "2000000", "ok", "success"}:
                return True
    return False


def _publish_response_evidence(status: int, body: str, url: str = "") -> tuple[str, str] | None:
    """Return explicit publish acceptance and any assigned article/account IDs.

    The caller has already limited this to the final article-submit endpoint
    after the final click. A generic HTTP 2xx or success word is insufficient.
    """
    if not 200 <= int(status or 0) < 300 or not body:
        return None
    try:
        payload = json.loads(body)
    except (json.JSONDecodeError, TypeError):
        return None
    if not isinstance(payload, dict):
        return None

    # The current Sohu editor treats code 2000000 with a scalar data value as
    # accepted. An object instead opens its originality check and is not a
    # completed publish. Only recognize this contract on the final v2 endpoint.
    if not _SOHU_NEWS_PUBLISH_V2_RE.match(url) or payload.get("success") is False:
        return None
    for key in ("status", "ret", "errorCode"):
        if key in payload and payload[key] is not None:
            if str(payload[key]).strip().lower() not in {"0", "200", "2000000", "ok", "success"}:
                return None
    data = payload.get("data")
    if (payload.get("code") != 2000000 or not isinstance(data, int)
            or isinstance(data, bool) or data <= 0):
        return None
    return str(data), ""


def _sohu_mp_storage_snapshots(bundle: object) -> list[dict[str, str]]:
    """Collect mp.sohu.com sessionStorage snapshots across Bundle v2 origins and legacy fields."""
    snapshots: list[dict[str, str]] = []
    for origin in getattr(bundle, "origins", None) or ():
        parsed = urlsplit(getattr(origin, "origin", "") or "")
        if parsed.scheme == "https" and parsed.netloc == "mp.sohu.com":
            snapshots.append(getattr(origin, "sessionStorage", None) or {})
    primary_raw = getattr(bundle, "primaryOrigin", "") or ""
    primary = urlsplit(primary_raw) if primary_raw else None
    if primary is None or (primary.scheme == "https" and primary.netloc == "mp.sohu.com"):
        snapshots.append(getattr(bundle, "sessionStorage", None) or {})
    return snapshots


def _sohu_origin_parent_storage(bundle: object) -> str:
    """Return the saved mp.sohu.com currentAccount snapshot from Bundle v2 or legacy storage."""
    for storage in _sohu_mp_storage_snapshots(bundle):
        raw = storage.get("currentAccount")
        if isinstance(raw, str) and raw.strip():
            return raw
    return ""


def _sohu_parent_hash_from_storage(raw: str) -> str:
    """Derive the domain-separated parent subject hash when currentAccount is present."""
    if not raw:
        return ""
    try:
        subject = json.loads(raw)
        subject_id = subject.get("id")
        parent_name = subject.get("name") or subject.get("nickName")
        if (
            isinstance(subject_id, bool)
            or not re.fullmatch(r"[1-9][0-9]{0,19}", str(subject_id or ""))
            or not isinstance(parent_name, str) or not parent_name.strip()
        ):
            return ""
        return hashlib.sha256(
            b"sohu\0" + str(subject_id).encode("ascii")
        ).hexdigest()
    except (ValueError, TypeError, AttributeError):
        return ""


def _online_target_sub_account(
    account: Account, *, allow_runtime_single_child: bool = False,
) -> str:
    """Use the captured child label; currentAccount names the parent subject."""
    def reject(reason: str) -> None:
        bk.mark_failure_substage(reason)
        raise PlatformDownError("搜狐账号目标未确认，已停止")

    def valid_target(value: object) -> str:
        if not isinstance(value, str):
            reject("sohu_identity_target_invalid")
        target = value.strip()
        if not target or len(target) > 240 or any(ch in target for ch in "\r\n\t"):
            reject("sohu_identity_target_invalid")
        return target

    extra = account.cookies.extra or {}
    saved = extra.get(SUB_ACCOUNT_EXTRA_KEY)
    public = (account.extra_config or {}).get(SUB_ACCOUNT_EXTRA_KEY)
    if saved is None or saved == "":
        if not allow_runtime_single_child:
            reject("sohu_identity_target_missing")
        if public is not None and (not isinstance(public, str) or public.strip()):
            reject("sohu_identity_target_conflict")
        if extra.get("sohu_target_account_id"):
            reject("sohu_identity_target_invalid")
        target = ""
    else:
        target = valid_target(saved)
        if public is not None and valid_target(public) != target:
            reject("sohu_identity_target_conflict")

    # Sohu stores the selected parent in sessionStorage; it is not a child name.
    # Reject malformed or contradictory snapshots, but never use the parent
    # display name to choose a child account.
    seen_ids: set[str] = set()
    snapshots = _sohu_mp_storage_snapshots(account.cookies)
    for storage in snapshots:
        raw = storage.get("currentAccount")
        if not raw:
            continue
        try:
            subject = json.loads(raw)
            subject_id = subject.get("id")
            parent_name = subject.get("name") or subject.get("nickName")
            if (
                isinstance(subject_id, bool)
                or not re.fullmatch(r"[1-9][0-9]{0,19}", str(subject_id or ""))
                or not isinstance(parent_name, str) or not parent_name.strip()
            ):
                raise ValueError("subject invalid")
            seen_ids.add(str(subject_id))
        except (ValueError, TypeError, AttributeError):
            reject("sohu_identity_target_invalid")
    if len(seen_ids) > 1:
        reject("sohu_identity_target_conflict")
    if account.platform_subject_hash and seen_ids:
        captured_hash = hashlib.sha256(
            b"sohu\0" + next(iter(seen_ids)).encode("ascii")
        ).hexdigest()
        if captured_hash != account.platform_subject_hash:
            reject("sohu_identity_target_conflict")
    return target


def _explicit_sub_account(account: Account) -> str:
    """Return only an explicitly saved matrix target, never the parent login name."""
    if account is None:
        return ""
    ec = account.extra_config or {}
    v = str(ec.get(SUB_ACCOUNT_EXTRA_KEY, "") or "").strip()
    if v:
        return v
    extra = account.cookies.extra or {}
    v = str(extra.get(SUB_ACCOUNT_EXTRA_KEY, "") or "").strip()
    return v


def _target_sub_account(account: Account) -> str:
    """Use an explicit child target, otherwise the saved parent for legacy flow."""
    if account is None:
        return ""
    explicit = _explicit_sub_account(account)
    if explicit:
        return explicit
    # Legacy flow only: reuse Sohu-origin parent storage when no child was bound.
    ls = {}
    for origin in account.cookies.origins:
        parsed = urlsplit(origin.origin)
        if parsed.scheme == "https" and parsed.netloc == "mp.sohu.com":
            ls = origin.localStorage or {}
            break
    if not ls and (
        not account.cookies.primaryOrigin
        or account.cookies.primaryOrigin.rstrip("/") == "https://mp.sohu.com"
    ):
        ls = account.cookies.localStorage or {}
    raw = str(ls.get("currentAccount", "") or "").strip()
    if raw:
        try:
            ca = json.loads(raw)
            if isinstance(ca, dict):
                n = str(ca.get("name", "") or "").strip()
                if n:
                    return n
                n = str(ca.get("nickName", "") or "").strip()
                if n:
                    return n
        except (json.JSONDecodeError, TypeError):
            pass
    return ""


def _resolve_inline_local(src: str, inline: dict) -> str:
    """把正文里的 img src 映射到本地文件:先精确匹配 inline_images 的 key,再按文件名匹配。
    对齐 Go resolveInlineLocal。"""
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
    """对齐 Go baseName:截掉 ?# 之后,取最后一个 / 之后的文件名。"""
    for i, ch in enumerate(u):
        if ch in "?#":
            u = u[:i]
            break
    idx = u.rfind("/")
    if idx >= 0:
        u = u[idx + 1:]
    return u


def _mime_from_ext(path: str) -> str:
    """对齐 Go mimeFromExt。"""
    ext = PurePath(path).suffix.lower()
    return {
        ".png": "image/png",
        ".gif": "image/gif",
        ".webp": "image/webp",
    }.get(ext, "image/jpeg")


def _escape_html(s: str) -> str:
    """对齐 Go escapeHTML(顺序:& < > " '),防 URL 里特殊字符破坏拼出的 <img> 串。"""
    return (
        s.replace("&", "&amp;")
        .replace("<", "&lt;")
        .replace(">", "&gt;")
        .replace('"', "&quot;")
        .replace("'", "&#39;")
    )


async def _async_sub(pattern: re.Pattern, repl, text: str) -> str:
    """re.sub 的 async 版(每张图要 await 上传);对齐 cnblogs._async_sub。"""
    out: list = []
    last = 0
    for m in pattern.finditer(text):
        out.append(text[last:m.start()])
        out.append(await repl(m))
        last = m.end()
    out.append(text[last:])
    return "".join(out)


def _new() -> SohuPublisher:
    return SohuPublisher()


# 模块底部自注册(被 registry.autodiscover() import 时触发)。
registry.register(CODE, _new)
