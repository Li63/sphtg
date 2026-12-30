"""网易号(mp.163.com)自媒体浏览器发文 publisher(逐字移植自 Go
internal/domain/platform/netease/publisher.go)。

平台命门(高;真站尚未完全定型):
  - 后台是 SPA `mp.163.com/subscribe_v4/index.html`(hash 路由)。图文编辑器 = `#/article-publish`
    (真站确认:标题 textarea.netease-textarea + Draft.js 正文 div.public-DraftEditor-content +
    ne-button「发布」)。未入驻账号会停在 `#/layout/register`,无法发文。
  - 登录态由 reg.163.com 颁发;cookie 失效会被重定向到 dl.reg.163.com / reg.163.com。
  - 验证码 = **网易盾**(class 含 yidun / slide-verify);命中即 Captcha,**绝不模拟拖拽滑块**(风控关键)。
  - 正文编辑器形态运行时**自适应**探测(Draft.js → Quill/ProseMirror/裸 contenteditable → iframe)。
  - 正文插图 / 封面(headless 出路 A,真站校准):工具栏「图片」按钮与封面上传槽在 headless 下点击全 inert,
    故正文插图改走平台自有图床 API 直传(picupload)+ 经 React fiber 注入 Draft 原生原子图块
    (见 _upload_pic_via_api / _insert_atomic_images);封面走「自动」(平台从正文配图生成)——网易号架构
    不支持上传任意独立封面图(封面单选只能从正文已有图选),故封面必出自正文图。
  - 审核态命门(hint-card-first):发布后文章处于审核中,公开直链 /dy/article/<docId>.html 审核通过前
    打不开;到内容管理页**先按标题 hint 定位对应卡片**再取该卡片内 docId(全页抓第一个会拿到旧文章的链接)。

与 Go 的不可避免差异:
  - Go 用 goldmark(GFM)服务端渲染 markdown→HTML;本环境 pybrowser 无 markdown 依赖(import 安全铁律),
    故内置一个最小 GFM 子集渲染器 render_markdown_to_html(标题/加粗/斜体/列表/引用/代码/图片/链接/段落),
    覆盖发文所需,但不等价 goldmark 全特性(见返回说明)。
  - go-rod page.Eval(js, args...) → Playwright page.evaluate(js, 单实参);多实参 JS 改为接收数组并解构。
  - PublishOpts 无 OnStep 回调,步骤改用日志记录(_log.info)。

注:cookies/UA/指纹/localStorage 已由常驻池在 context 级注入,本 publisher **不重复注入**,直接驱动页面。
"""

from __future__ import annotations

import asyncio
import base64
import inspect
import json
import re
import time
from datetime import datetime, timezone
from pathlib import PurePath
from typing import TYPE_CHECKING, Any
from urllib.parse import parse_qs, urlsplit

from ..errors import (
    AccountBannedError,
    CaptchaError,
    ContentRejectedError,
    FormatRepairExhaustedError,
    LoginRequiredError,
    PlatformDownError,
    UnknownError,
)
from ..logging import get_logger
from ..publish_protocol import SUBMIT_STATE_FINAL_STARTED
from ..schemas import Account, Article, PublishOpts, PublishResult
from ..portal_markdown import render_publish_body_html
from . import browserkit as bk
from . import formkit as fk
from . import registry
from .base import OnStep, Publisher, desktop_editor_prepared
from .healthcheck import check_authenticated_shell

if TYPE_CHECKING:
    from playwright.async_api import Frame, Page

_log = get_logger("publishers.netease")
_NATIVE_CLIPBOARD_LOCK = asyncio.Lock()
_DEFAULT_BK_EVAL_SCRIPT = bk.eval_script


async def _eval_main_world_script(
    page: "Page | Frame",
    script: str | None,
    default: Any = None,
    *,
    _func: str | None = None,
    _arg: Any = None,
    timeout: float | None = None,
    raise_on_error: bool = False,
) -> Any:
    """Run editor JS in the main world, preserving direct evaluate errors when requested."""
    extra_kw = {} if timeout is None else {"timeout": timeout}
    if bk.eval_script is not _DEFAULT_BK_EVAL_SCRIPT:
        return await bk.eval_script(
            page, script, default=default, _func=_func, _arg=_arg, **extra_kw,
        )
    evaluate = getattr(page, "evaluate", None)
    try:
        supports_isolated_kw = "isolated_context" in inspect.signature(evaluate).parameters
    except (TypeError, ValueError):
        supports_isolated_kw = False
    if not supports_isolated_kw and not raise_on_error:
        return await bk.eval_script(
            page, script, default=default, _func=_func, _arg=_arg, **extra_kw,
        )
    kwargs = {"isolated_context": False} if supports_isolated_kw else {}
    try:
        if _func is not None:
            pending = evaluate(_func, _arg, **kwargs)
        elif script is not None:
            pending = evaluate(bk._strip_iife(script), **kwargs)
        else:
            return default
        if raise_on_error and timeout is None:
            return await pending
        return await asyncio.wait_for(pending, timeout=30.0 if timeout is None else timeout)
    except Exception as exc:  # noqa: BLE001
        if raise_on_error:
            raise
        _log.debug("eval_main_world_script failed", extra={"fields": {"err": str(exc)}})
        return default


CODE = "netease"

# ── 默认线上 URL(测试可覆盖实例字段指向本地假编辑器)─────────────────────────
SPA_BASE = "https://mp.163.com/subscribe_v4/index.html"
DEFAULT_HOME_URL = SPA_BASE
DEFAULT_EDITOR_URL = SPA_BASE + "#/article-publish"
DEFAULT_CONTENT_URL = SPA_BASE + "#/content-manage"
_UNCERTAIN_CLICK_OBSERVE_SECONDS = 90.0
_SECOND_PHASE_WAIT_SECONDS = 5.0
_SECOND_PHASE_POLL_INTERVAL_SECONDS = 0.4
_SECOND_PHASE_MAX_POLLS = 13

_MARK_SECOND_PHASE_PUBLISH_JS = r"""() => {
    document.querySelectorAll('[data-geo-final-pub="1"]').forEach(e=>e.removeAttribute('data-geo-final-pub'));
    const visible = (e) => {
        if (!e || e.offsetParent === null) return false;
        const st = getComputedStyle(e);
        if (st.display === 'none' || st.visibility === 'hidden' || Number(st.opacity || 1) === 0) return false;
        const r = e.getBoundingClientRect ? e.getBoundingClientRect() : {width: 1, height: 1};
        return r.width > 0 && r.height > 0;
    };
    const isDisabled = (x) => !!(x.disabled || x.getAttribute('aria-disabled') === 'true' || /(^|\s)disabled(\s|$)/i.test(String(x.className || '')));
    const isBodyEditor = (p) => {
        if (p.matches && p.matches('.public-DraftEditor-content,[data-geo-netease-body="1"]')) return true;
        if (p.getAttribute && p.getAttribute('data-geo-netease-body') === '1') return true;
        return !!p.querySelector('.public-DraftEditor-content,[data-geo-netease-body="1"]');
    };
    const panels = [...document.querySelectorAll(
        '[role=dialog],.ant-modal,.ne-modal,[class*=modal],[class*=dialog],[class*=publish-check],[class*=drawer],[class*=popover],section,main'
    )].filter(p => visible(p) && !isBodyEditor(p));
    let matchedPanels = 0;
    const buttons = new Set();
    for (const p of panels) {
        const text = (p.innerText || p.textContent || '').replace(/\s+/g, '');
        if (!/(发文前检测|添加视频|发布设置|确认发布|发布确认|发文检测)/.test(text)) continue;
        matchedPanels++;
        for (const x of p.querySelectorAll('button,[role=button]')) {
            if (!visible(x) || isDisabled(x)) continue;
            if (x.getAttribute('data-geo-pub') === '1') continue;
            const label = (x.textContent || '').trim();
            if (/^(发布|立即发布|确认发布|确定发布|继续发布)$/.test(label)) {
                buttons.add(x);
            }
        }
    }
    if (buttons.size === 1) {
        const target = [...buttons][0];
        target.setAttribute('data-geo-final-pub', '1');
        return 'marked';
    }
    if (buttons.size > 1) return 'button_ambiguous';
    const validationRe = /(选择封面图|该模式封面图|请选择封面|正文中至少上传一张图片|请输入标题|正文不能为空|请选择分类|至少选择.{0,4}封面)/;
    const noticeEls = [...document.querySelectorAll(
        '[role=alert],[role=dialog],.ant-message,.ant-notification,.ant-modal,.ne-modal,.ne-message,[class*=toast],[class*=message],[class*=modal],[class*=dialog],[class*=error],[class*=tip]'
    )].filter(visible);
    for (const el of noticeEls) {
        const t = (el.innerText || el.textContent || '').replace(/\s+/g, '');
        if (t && t.length <= 300 && validationRe.test(t)) return 'validation_blocked';
    }
    if (matchedPanels > 0) return 'panel_no_button';
    const boards = [...document.querySelectorAll('.assistent-board')].filter(visible);
    if (!boards.length) return 'no_panel';
    const loading = '.loading, .loading-icon';
    for (const board of boards) {
        const area = board.closest?.('.assistent-area') || board;
        if (area.matches?.(loading) && visible(area)) return 'no_panel';
        if ([...area.querySelectorAll(loading)].some(visible)) return 'no_panel';
        const titles = area.querySelectorAll(
            '.title, [class*="title"], .assistent-header, header, [role=heading], h1, h2, h3, h4, h5, h6'
        );
        if ([...titles].some(title => visible(title) && (title.innerText || title.textContent || '').includes('检测中'))) {
            return 'no_panel';
        }
    }
    if (boards.some(board => [...board.querySelectorAll('section.hard-rule, .hard-rule')].some(visible))) {
        return 'validation_blocked';
    }
    const available = button => visible(button) && !isDisabled(button);
    const markedPrimary = [...document.querySelectorAll('[data-geo-pub="1"]')];
    let candidates = markedPrimary.filter(available);
    if (!markedPrimary.length) {
        candidates = [...document.querySelectorAll('button,[role=button]')]
            .filter(button => available(button) && (button.textContent || '').trim() === '发布');
    }
    if (!candidates.length) return 'panel_no_button';
    if (candidates.length > 1) return 'button_ambiguous';
    const target = candidates[0];
    target.scrollIntoView?.({block: 'center'});
    target.setAttribute('data-geo-final-pub', '1');
    return 'marked';
}"""


def _is_final_submit_request(request: object) -> bool:
    """Only this platform's submit endpoint can arm the one-click latch."""
    try:
        url = urlsplit(str(getattr(request, "url", "")))
        if (
            str(getattr(request, "method", "")).upper() != "POST"
            or url.scheme != "https"
            or url.netloc != "mp.163.com"
        ):
            return False
        if url.path == "/article/status/api/publishV2.do":
            post_data = getattr(request, "post_data", None)
            if not isinstance(post_data, str):
                return True
            return "saveDraft" not in parse_qs(post_data).get("operation", [])
        return bool(re.search(
            r"/(?:article/(?:post|submit|publish)|publish|content/(?:post|publish)|submit)(?:/|$)",
            url.path,
            re.I,
        ))
    except (TypeError, ValueError):
        return False

# A hash change alone can be a client-side redirect.  Require the known
# management cards to have rendered after this attempt's final action.
_CONTENT_LIST_READY_JS = """() => [...document.querySelectorAll('[class*="ContentManage-Card"]')]
    .some(el => el.getClientRects().length > 0 &&
        [...el.querySelectorAll('a[href]')].some(a => {
            const href = a.getAttribute('href') || '';
            return /\\/dy\\/article\\/[A-Za-z0-9]{8,}\\.html/.test(href) ||
                /article-preview\\?articleId=[A-Za-z0-9]+/.test(href);
        }))"""
_SCOPED_SUBMIT_ERROR_JS = r"""() => {
    const visible = el => el && el.getClientRects().length > 0;
    const scopes = '.ant-message-error,.ant-notification-notice-error,[role="alert"],.ne-modal';
    return [...document.querySelectorAll(scopes)].some(el => {
        if (!visible(el)) return false;
        const text = (el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim();
        return text.length <= 160 &&
            /(发布失败|提交失败|不能发布|内容质量不足|存在违规|网络未连接|安全验证|验证码)/.test(text);
    });
}"""


def _is_content_list_route(url: str) -> bool:
    try:
        parsed = urlsplit(url or "")
        return (
            parsed.hostname == "mp.163.com"
            and parsed.path == "/subscribe_v4/index.html"
            and parsed.fragment.split("?", 1)[0] == "/content-manage"
        )
    except ValueError:
        return False


def _is_article_editor_route(url: str) -> bool:
    try:
        parsed = urlsplit(url or "")
        return (
            parsed.hostname == "mp.163.com"
            and parsed.path == "/subscribe_v4/index.html"
            and parsed.fragment.split("?", 1)[0] == "/article-publish"
        )
    except ValueError:
        return False

# 打不开 DEFAULT_EDITOR_URL 时按序回退尝试(目前只有确认的图文路由)。
EDITOR_URL_CANDIDATES = [SPA_BASE + "#/article-publish"]

# 标题输入框候选(CSS 逗号组,querySelector 取首个命中)。
TITLE_SELECTOR = (
    'input[placeholder*="标题"],textarea[placeholder*="标题"],'
    'input[placeholder*="请输入标题"],input.title,'
    '[contenteditable="true"][data-placeholder*="标题"]'
)

# 正文编辑器专用候选。通用 contenteditable 由 formkit 的安全检测器兜底，
# 避免把标题、评论或其它可编辑控件当成正文。
IN_PAGE_EDITOR_CANDIDATES = [
    ".public-DraftEditor-content",  # 网易号 Draft.js 正文(确认)
    ".ql-editor",                   # Quill
    ".ProseMirror",                 # ProseMirror
]

BODY_EDITOR_MARKER = "data-geo-netease-body"

# iframe 形态编辑器候选(少数老编辑器把正文放 iframe,如 UEditor)。
IFRAME_EDITOR_CANDIDATES = [
    "iframe[id*=editor]",
    "iframe.editor-iframe",
    "iframe#ueditor_0",
]

# 存草稿按钮文案。主发布按钮只接受真站已确认的精确「发布」。
SAVE_DRAFT_TEXT_HINTS = ["保存草稿", "存草稿"]

DESKTOP_EDITOR_RULE = {
    "hosts": ("mp.163.com",),
    "paths": ("/subscribe_v4/index.html",),
    "fragments": ("/article-publish",),
    "title": ("textarea.netease-textarea",),
    "body": (".public-DraftEditor-content",),
    "final": ("ne-button:text-is('发布')", "button:text-is('发布')"),
    "final_labels": ("发布",),
}

# ── 风控检测关键词(逐条移植旧 Python netease.py,Phase 2 已验证)─────────────
LOGIN_REDIRECT_HINTS = ["dl.reg.163.com", "reg.163.com"]
CAPTCHA_URL_HINTS = ["captcha", "verify", "safecheck"]
CAPTCHA_TEXT_HINTS = [
    "安全验证", "请完成验证", "请按住滑块", "拖动滑块", "向右滑动",
    "为了您的账号安全", "异常登录", "环境异常",
]
CAPTCHA_DOM_SELECTORS = [
    "[class*=captcha]", "[class*=Captcha]", "#captcha",
    "[class*=slide-verify]", "[class*=yidun]",
]
BAN_TEXT_HINTS = [
    "账号已封禁", "账号被封", "账号已被封禁", "暂停使用",
    "账号异常", "申诉解封", "禁止登录", "账号已被冻结",
]
LOGGED_IN_KEYWORDS = ["创作中心", "内容管理", "发布文章", "我的稿件", "媒体号", "网易号"]
# 入驻(注册)页特征文案:命中即判账号未入驻、无法发文。
NOT_REGISTERED_HINTS = ["选择账号类别", "填写账号信息", "适用自媒体个人创作者", "申请入驻", "立即入驻", "去入驻"]


# ── 模块级 JS 片段(与 Go page.Eval 字符串逐字对应;含正则的用 raw 串)─────────

_SPA_RENDER_JS = r"""(titleSel) => {
    const len = (document.body && document.body.innerText || '').replace(/\s+/g,'').length;
    return len > 60 || !!document.querySelector(titleSel);
}"""

_BODY_TEXT_JS = "() => (document.body && document.body.innerText || '').slice(0, 5000)"

_DISMISS_TOUR_JS = r"""() => {
    document.querySelectorAll('button,[class*="btn"],[role="button"]').forEach(el => {
        const t = (el.textContent||'').trim();
        if (t==='我知道了'||t==='知道了'||t==='跳过'||t==='不再提示'||t==='完成'||t==='知道啦'||t==='下一步'||t==='开始使用') {
            try { el.click(); } catch(e){}
        }
    });
    document.querySelectorAll('[class*="guide"],[class*="tour"],[class*="newbie"],[class*="driver-overlay"],[class*="mask"]').forEach(el => {
        try {
            const cs=getComputedStyle(el); const z=parseInt(cs.zIndex)||0; const r=el.getBoundingClientRect();
            if (z>=1000 && (cs.position==='fixed'||cs.position==='absolute') && r.width>400 && r.height>400) { el.remove(); }
        } catch(e){}
    });
    return true;
}"""

_SET_TITLE_JS = r"""(args) => {
    const sel=args[0], title=args[1];
    const el = document.querySelector(sel);
    if (!el) return 'no';
    const tag = el.tagName;
    if (tag === 'INPUT' || tag === 'TEXTAREA') {
        const proto = tag === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
        const setter = Object.getOwnPropertyDescriptor(proto, 'value').set;
        setter.call(el, '');
        el.dispatchEvent(new Event('input', {bubbles:true}));
        setter.call(el, title);
        el.dispatchEvent(new Event('input', {bubbles:true}));
        el.dispatchEvent(new Event('change', {bubbles:true}));
        return 'input';
    }
    el.focus();
    try { document.execCommand('selectAll', false, null); document.execCommand('insertText', false, title); } catch(e){ el.textContent = title; }
    el.dispatchEvent(new Event('input', {bubbles:true}));
    return 'ce';
}"""

# 读标题区「N/M」字数计数器,返回超出字数 max(0, N-M);只认 M<=60(标题限 30,排除正文大计数器),
# 取文本最短的(最贴近计数器)。
_TITLE_OVER_JS = r"""() => {
    let best = null;
    for (const e of document.querySelectorAll('span,div,em,i,p,small,label')) {
        const t = (e.textContent||'').replace(/\s+/g,'');
        const m = t.match(/^(\d+)\/(\d+)$/);
        if (!m) continue;
        const mx = +m[2];
        if (mx<=0 || mx>60) continue;
        if (!best || t.length < best.len) best = {over:(+m[1])-mx, len:t.length};
    }
    return best ? best.over : 0;
}"""

_IN_PAGE_EDITOR_JS = """(cands) => {
    for (const s of cands) {
        const e = document.querySelector(s);
        if (e && e.offsetParent !== null) return s;
    }
    return '';
}"""

_IS_DRAFT_JS = r"""(sel) => {
    if (/DraftEditor/i.test(sel)) return true;
    const ed = document.querySelector(sel);
    if (!ed) return false;
    return /DraftEditor/i.test(String(ed.className)) || !!ed.closest('.DraftEditor-root') || !!document.querySelector('.public-DraftEditor-content');
}"""

_FIND_WEBPACK_DRAFT_REQ_SNIPPET = r"""
        const _probeWebpackGlobals = () => {
            const globals = [];
            for (const key of Object.getOwnPropertyNames(window)) {
                const match = /^webpack(Jsonp|Chunk)/i.exec(key);
                if (!match) continue;
                const g = window[key];
                if (!g || typeof g.push !== 'function') continue;
                globals.push({kind: match[1].toLowerCase(), g});
            }
            return globals;
        };
        const _findDraftExport = (matches) => {
            for (const item of _probeWebpackGlobals()) {
                let req = null;
                const chunkId = '__geo_draft_' + Math.random().toString(36).slice(2);
                try {
                    if (item.kind === 'chunk') {
                        item.g.push([[chunkId], {}, function(r){req=r;}]);
                    } else {
                        item.g.push([[chunkId], {[chunkId]: function(m,e,r){req=r;}}, [[chunkId]]]);
                    }
                } catch (e) {}
                if (!req || !req.c) continue;
                for (const id in req.c) {
                    const raw = req.c[id] && req.c[id].exports;
                    const candidates = [raw, raw && raw.default];
                    for (const ex of candidates) {
                        if (ex && matches(ex)) return ex;
                    }
                }
            }
            return null;
        };
        const _findConvertFromHTML = () => {
            const draft = _findDraftExport(ex => typeof ex.convertFromHTML === 'function');
            return draft && draft.convertFromHTML;
        };
        const _findAtomicDraftModule = () => _findDraftExport(ex =>
            ex.AtomicBlockUtils && ex.EditorState && ex.SelectionState && ex.Modifier &&
            typeof ex.AtomicBlockUtils.insertAtomicBlock === 'function'
        );
"""

_CAN_SET_DRAFT_FIBER_JS = r"""(sel) => {
    const ce = document.querySelector(sel);
    if (!ce) return 'no-ce';
    const fk = (n) => Object.keys(n).find(k => k.startsWith('__reactFiber$') || k.startsWith('__reactInternalInstance$'));
    let host = ce, start = null;
    for (let i = 0; i < 4 && host; i++) { const k = fk(host); if (k) { start = host[k]; break; } host = host.parentElement; }
    if (!start) return 'no-fiber';
    let node = start, props = null, depth = 0;
    while (node && depth < 40) {
        const p = node.memoizedProps;
        if (p && p.editorState && typeof p.onChange === 'function') { props = p; break; }
        node = node.return; depth++;
    }
    if (!props) return 'no-comp';
    try {""" + _FIND_WEBPACK_DRAFT_REQ_SNIPPET + r"""
        return _findConvertFromHTML() ? 'ok' : 'no-convertFromHTML';
    } catch (e) { return 'probe-error'; }
}"""

# Draft.js 富文本 API 作为主路径。重要：此路径不得是成功的唯一条件，
# contenteditable 的 HTML-only paste / insertHTML 在没有 React fiber 时也必须可以独立成功。
_SET_DRAFT_FIBER_JS = r"""(args) => {
    const sel = args[0], html = args[1];
    const ce = document.querySelector(sel);
    if (!ce) return 'no-ce';
    const fk = (n) => Object.keys(n).find(k => k.startsWith('__reactFiber$') || k.startsWith('__reactInternalInstance$'));
    let host = ce, start = null;
    for (let i = 0; i < 4 && host; i++) { const k = fk(host); if (k) { start = host[k]; break; } host = host.parentElement; }
    if (!start) return 'no-fiber';
    let node = start, props = null, depth = 0;
    while (node && depth < 40) {
        const p = node.memoizedProps;
        if (p && p.editorState && typeof p.onChange === 'function') { props = p; break; }
        node = node.return; depth++;
    }
    if (!props) return 'no-comp';
    try {
        const es = props.editorState;
        const EditorState = es.constructor;
        const ContentState = es.getCurrentContent().constructor;""" + _FIND_WEBPACK_DRAFT_REQ_SNIPPET + r"""
        const convertFromHTML = _findConvertFromHTML();
        if (!convertFromHTML) return 'no-convertFromHTML';
        const blocks = convertFromHTML(String(html));
        const content = ContentState.createFromBlockArray(blocks.contentBlocks, blocks.entityMap);
        let ns = EditorState.createWithContent(content);
        if (typeof EditorState.moveSelectionToEnd === 'function') { try { ns = EditorState.moveSelectionToEnd(ns); } catch (e) {} }
        if (typeof EditorState.moveFocusToEnd === 'function') { try { ns = EditorState.moveFocusToEnd(ns); } catch (e) {} }
        props.onChange(ns);
        return 'ok';
    } catch (e) { return 'err:' + (e && e.message ? e.message : e); }
}"""

_CAN_INSERT_ATOMIC_IMAGES_JS = r"""() => {
    try {""" + _FIND_WEBPACK_DRAFT_REQ_SNIPPET + r"""
        return !!_findAtomicDraftModule();
    } catch (e) { return false; }
}"""

_CLEAR_EDITOR_JS = r"""(sel) => {
    const ed = document.querySelector(sel);
    if (!ed) return false;
    ed.focus();
    const r = document.createRange(); r.selectNodeContents(ed);
    const s = window.getSelection(); s.removeAllRanges(); s.addRange(r);
    try { document.execCommand('delete', false, null); } catch (e) { ed.innerHTML = '<div><br></div>'; }
    ed.dispatchEvent(new InputEvent('input', {bubbles:true, inputType:'deleteContentBackward'}));
    return true;
}"""

_CLEAR_DRAFT_FIBER_JS = r"""(sel) => {
    const ce = document.querySelector(sel);
    if (!ce) return 'no-ce';
    const fk = (n) => Object.keys(n).find(k => k.startsWith('__reactFiber$') || k.startsWith('__reactInternalInstance$'));
    let host = ce, start = null;
    for (let i = 0; i < 4 && host; i++) { const k = fk(host); if (k) { start = host[k]; break; } host = host.parentElement; }
    if (!start) return 'no-fiber';
    let node = start, props = null, depth = 0;
    while (node && depth < 40) {
        const p = node.memoizedProps;
        if (p && p.editorState && typeof p.onChange === 'function') { props = p; break; }
        node = node.return; depth++;
    }
    if (!props) return 'no-comp';
    try {
        const EditorState = props.editorState.constructor;
        const ContentState = props.editorState.getCurrentContent().constructor;
        props.onChange(EditorState.createWithContent(ContentState.createFromText('')));
        return 'ok';
    } catch (e) { return 'err'; }
}"""


_SET_EDITOR_HTML_JS = """(args) => {
    const sel=args[0], html=args[1];
    const ed = sel === 'body' ? document.body : document.querySelector(sel);
    if (!ed) return 'no-editor';
    ed.focus();
    const r = document.createRange(); r.selectNodeContents(ed);
    const s = window.getSelection(); s.removeAllRanges(); s.addRange(r);
    try {
        if (window.Quill && typeof window.Quill.find === 'function') {
            const q = window.Quill.find(ed) || window.Quill.find(ed.closest('.ql-container')||ed);
            if (q && q.clipboard && typeof q.clipboard.dangerouslyPasteHTML === 'function') {
                q.setContents([]);
                q.clipboard.dangerouslyPasteHTML(0, html);
                return 'quill';
            }
        }
    } catch(e){}
    const ok = document.execCommand('insertHTML', false, html);
    if (ok) {
        try { ed.dispatchEvent(new InputEvent('input', {bubbles:true, inputType:'insertFromPaste', data:null})); }
        catch (e) { ed.dispatchEvent(new Event('input', {bubbles:true})); }
    }
    return ok ? 'insertHTML' : 'insertHTML-false';
}"""

_MARK_SEEN_JS = """(sel) => {
    const ed = sel === 'body' ? document.body : document.querySelector(sel);
    if (ed) ed.querySelectorAll('img').forEach(i => i.setAttribute('data-geo-seen','1'));
    return true;
}"""

_PASTE_FILE_JS = """(args) => {
    const sel=args[0], b64=args[1], mime=args[2], name=args[3];
    const ed = sel === 'body' ? document.body : document.querySelector(sel);
    if (!ed) return false;
    const arr = Uint8Array.from(atob(b64), c => c.charCodeAt(0));
    const file = new File([arr], name, {type: mime});
    const dt = new DataTransfer();
    dt.items.add(file);
    const evt = new ClipboardEvent('paste', {clipboardData: dt, bubbles: true, cancelable: true});
    try { if (!evt.clipboardData) Object.defineProperty(evt, 'clipboardData', {value: dt}); } catch(e){}
    ed.focus();
    ed.dispatchEvent(evt);
    return true;
}"""

_READ_NEW_IMG_JS = """(sel) => {
    const ed = sel === 'body' ? document.body : document.querySelector(sel);
    if (!ed) return '';
    const im = ed.querySelector('img:not([data-geo-seen])');
    if (!im) return '';
    const s = im.getAttribute('src') || im.src || '';
    return (s.startsWith('http://') || s.startsWith('https://')) ? s : '';
}"""

_REMOVE_NEW_IMG_JS = """(sel) => {
    const ed = sel === 'body' ? document.body : document.querySelector(sel);
    if (!ed) return;
    const im = ed.querySelector('img:not([data-geo-seen])');
    if (!im) return;
    const p = im.closest('p');
    im.remove();
    if (p && !p.textContent.trim() && !p.querySelector('img')) p.remove();
}"""

# ── 网易号自有图床直传 + Draft 原子图块注入(headless 出路;均经真站校准)──────────
# 真站命门:headless 下工具栏图片按钮/封面上传槽对自动化点击全 inert(交互层未激活+疑反 headless),
# SetFiles 隐藏 input 也因 modal 未打开而无 input 可喂。故绕开 UI,直接复刻编辑器自身的两段逻辑:
#   1) 上传:编辑器在已登录页面上下文用 fetch+FormData 打自有图床端点
#      POST //{host}/api/v3/upload/picupload,字段 file=<File> + from="neteasecode_mp"(逐字取自
#      bundle 内 O.FROM/UPLOAD_TYPE=cms/bucket=dingyue),credentials:include 复用 cookie/代理。
#      返回 {code:200,msg:"succ",data:{url:"http://dingyue.ws.126.net/...",pid,width,height}}。
#   2) 插入:经 React fiber 拿 Draft Editor 的 editorState+onChange,用编辑器原生配方构造原子 IMAGE 块
#      —— 扫描 webpack 模块缓存，找出导出 AtomicBlockUtils 的 Draft 模块,
#      createEntity('IMAGE','IMMUTABLE',{type:'image',src,origin,state:1,id}) + mergeEntityData(entityKey)
#      + EditorState.set(...,'create-entity') + AtomicBlockUtils.insertAtomicBlock(es,key,' ') + onChange。
#      与编辑器点工具栏插图逐字同源,渲染出带「编辑/图片描述」的原生原子图块。

# picupload 直传:在页面上下文 fetch+FormData(对齐博客园 CorsUpload 范式)。绝不手动设 Content-Type
# (让浏览器为 FormData 自动补 multipart boundary)。仅返回 HTTP 状态、业务码和 data.url。
_PICUPLOAD_JS = r"""async (args) => {
    const b64 = args[0], mime = args[1], name = args[2];
    try {
        const arr = Uint8Array.from(atob(b64), c => c.charCodeAt(0));
        const file = new File([arr], name, { type: mime });
        const fd = new FormData();
        fd.append('file', file, name);
        fd.append('from', 'neteasecode_mp');
        const url = location.protocol + '//' + location.host + '/api/v3/upload/picupload';
        // ⭐硬超时:fetch 无超时,生产曾因该连接 stall 把 page.evaluate 永久挂住 → AbortController 25s 兜底。
        const ctrl = new AbortController();
        const tid = setTimeout(function () { ctrl.abort(); }, 25000);
        let resp;
        try {
            resp = await fetch(url, { method: 'POST', body: fd, credentials: 'include', signal: ctrl.signal });
        } finally { clearTimeout(tid); }
        const text = await resp.text();
        let parsed = null;
        try { parsed = JSON.parse(text); } catch (e) {}
        return JSON.stringify({
            http_status: resp.status,
            code: parsed && parsed.code,
            url: parsed && parsed.data && parsed.data.url || ''
        });
    } catch (e) {
        return JSON.stringify({ http_status: 0, code: null, url: '' });
    }
}"""

# 原子图块注入:webpack 取 Draft 模块(扫含 AtomicBlockUtils+EditorState 的导出,id 随构建变故不硬编码)
# → fiber 取 editorState+onChange → 逐张走原生配方累积 EditorState → onChange 一次落定。返回 'ok:N:placedM'/错因。
# items=[{url,marker}]:marker 非空时把选区移到正文里该占位标记块(整块选中),insertAtomicBlock 自带 removeRange
# 会删掉标记文字并在原位插图(实现图文按文档位置穿插);定位失败/无 marker 则回退文末插入(最坏=聚末尾,绝不丢图)。
_INSERT_ATOMIC_IMAGES_JS = r"""(args) => {
    const sel = args[0], items = args[1];
    if (!items || !items.length) return 'no-urls';
    let Draft = null;
    try {""" + _FIND_WEBPACK_DRAFT_REQ_SNIPPET + r"""
        Draft = _findAtomicDraftModule();
    } catch (e) { return 'req-err:' + (e && e.message || e); }
    if (!Draft) return 'no-draft-module';
    const ce = document.querySelector(sel);
    if (!ce) return 'no-ce';
    const fk = (n) => Object.keys(n).find(k => k.startsWith('__reactFiber$') || k.startsWith('__reactInternalInstance$'));
    let host = ce, start = null;
    for (let i = 0; i < 4 && host; i++) { const k = fk(host); if (k) { start = host[k]; break; } host = host.parentElement; }
    if (!start) return 'no-fiber';
    let node = start, props = null, depth = 0;
    while (node && depth < 60) {
        const p = node.memoizedProps;
        if (p && p.editorState && typeof p.onChange === 'function') { props = p; break; }
        node = node.return; depth++;
    }
    if (!props) return 'no-comp';
    try {
        let r = props.editorState;
        let placed = 0;
        for (const it of items) {
            const u = it.url, marker = it.marker;
            // 优先把选区定位到该图的占位标记块(整块选中);失败回退文末。
            let targeted = false;
            if (marker && Draft.SelectionState && typeof Draft.EditorState.forceSelection === 'function') {
                try {
                    let tgt = null;
                    r.getCurrentContent().getBlockMap().forEach(function (b) { if (!tgt && b.getText() === marker) tgt = b; });
                    if (tgt) {
                        const ss = Draft.SelectionState.createEmpty(tgt.getKey()).merge({
                            anchorKey: tgt.getKey(), anchorOffset: 0, focusKey: tgt.getKey(), focusOffset: tgt.getLength(),
                        });
                        r = Draft.EditorState.forceSelection(r, ss);
                        targeted = true; placed++;
                    }
                } catch (e) { targeted = false; }
            }
            if (!targeted) { try { r = Draft.EditorState.moveSelectionToEnd(r); } catch (e) {} }
            const content = r.getCurrentContent();
            const withEnt = content.createEntity('IMAGE', 'IMMUTABLE', { type: 'image', src: u, origin: u, state: 1, id: 'netease' + (new Date).getTime() });
            const key = withEnt.getLastCreatedEntityKey();
            try { withEnt.mergeEntityData(key, { entityKey: key }); } catch (e) {}
            const es2 = Draft.EditorState.set(r, { currentContent: withEnt }, 'create-entity');
            r = Draft.AtomicBlockUtils.insertAtomicBlock(es2, key, ' ');
        }
        // 清理:成功定位替换的 marker 已被 insertAtomicBlock 的 removeRange 删除;回退文末插入的图其 marker 仍残留,
        // 在此把任何残留  标记块的文字清空,绝不把占位符当垃圾发布出去。
        try {
            if (Draft.Modifier) {
                const keys = [];
                r.getCurrentContent().getBlockMap().forEach(function (b) { if (//.test(b.getText())) keys.push(b.getKey()); });
                if (keys.length) {
                    let cc = r.getCurrentContent();
                    keys.forEach(function (k) {
                        const b = cc.getBlockForKey(k); if (!b) return;
                        const ss = Draft.SelectionState.createEmpty(k).merge({ anchorKey: k, anchorOffset: 0, focusKey: k, focusOffset: b.getLength() });
                        cc = Draft.Modifier.replaceText(cc, ss, '');
                    });
                    r = Draft.EditorState.push(r, cc, 'remove-range');
                }
            }
        } catch (e) {}
        props.onChange(r);
        return 'ok:' + items.length + ':placed' + placed;
    } catch (e) { return 'err:' + (e && e.message || e); }
}"""

_CLICK_PUBLISH_JS = r"""() => {
    const b = [...document.querySelectorAll('button,[role=button]')].find(e => (e.textContent||'').trim()==='发布' && e.offsetParent!==null && !e.disabled && !/disabled/i.test(String(e.className)));
    if (!b) return false;
    b.click(); return true;
}"""

# 定位「发布」按钮、滚入视野并打标(供 Playwright 真实 click)。⭐subscribe_v4 新版发布按钮是框架
# 绑定元素,合成 .click() 不触发提交(实测 0 个发布 API);须 Playwright 真实 click。
_MARK_PUBLISH_JS = r"""() => {
    const b = [...document.querySelectorAll('button,[role=button]')].find(e => (e.textContent||'').trim()==='发布' && e.offsetParent!==null && !e.disabled && !/disabled/i.test(String(e.className)));
    if (!b) return false;
    try { b.scrollIntoView({block:'center'}); } catch(e){}
    b.setAttribute('data-geo-pub', '1');
    return true;
}"""

_HAS_PUBLISH_JS = """() => {
    const btns = [...document.querySelectorAll('button,[role=button]')];
    return btns.some(b => (b.textContent||'').trim()==='发布' &&
        b.offsetParent!==null && !b.disabled && !/disabled/i.test(String(b.className)));
}"""

_DISMISS_ALERT_JS = r"""() => {
    const roots=[...document.querySelectorAll('[role=dialog],.ant-modal,.ne-modal,[class*=dialog],[class*=modal]')]
      .filter(e=>e.offsetParent!==null && /网络未连接|请检查网络|网络异常|网络连接失败|网络开了小差|系统繁忙/.test(e.innerText||''));
    if (!roots.length) return false;
    const b = roots.flatMap(root=>[...root.querySelectorAll('button')]).find(e => { const t=(e.textContent||'').trim(); return (t==='确认'||t==='知道了'||t==='我知道了'||t==='重试'||t==='确定') && e.offsetParent!==null; });
    if (b) { try { b.click(); } catch(e){} return true; }
    return false;
}"""

_CLICK_BTN_BY_TEXTS_JS = r"""(texts) => {
    const btns = [...document.querySelectorAll('button')];
    for (const b of btns) {
        if (b.offsetParent === null) continue;
        const t = (b.textContent||'').trim();
        if (b.disabled || /\bdisabled\b/i.test(String(b.className))) continue;
        if (texts.some(x => t.startsWith(x))) { b.click(); return t; }
    }
    return '';
}"""

_SUCCESS_MODAL_JS = """() => { const el=document.querySelector('.publish-success-modal a.view-article'); if(el){ return el.getAttribute('href')||''; } return ''; }"""

_SCOPED_SUCCESS_UI_JS = r"""() => {
    const visible = el => el && el.getClientRects().length > 0;
    const selectors = '[role="alert"],[role="status"],.ant-message-notice-content,.ant-notification-notice-message,.publish-success-modal';
    for (const el of document.querySelectorAll(selectors)) {
        if (!visible(el)) continue;
        const text = (el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim();
        if (text.length <= 80 && /^(提交成功|发布成功|发表成功|已提交审核|正在审核中)(?:[！!。.]|\s|$)/.test(text)) return text;
    }
    return '';
}"""

# 内容管理页:先按标题 hint 定位卡片,再取该卡片内 docId(已通过=pub:、审核中=rev:)。逐字移植 Go。
_EXTRACT_ARTICLE_JS = r"""(hint) => {
    const norm = s => (s || '').replace(/\s+/g, '');
    const idFromLink = a => {
        const h = a.href || '';
        let m = h.match(/\/dy\/article\/([A-Za-z0-9]{8,})\.html/);
        if (m) return { id: m[1], approved: true };
        m = h.match(/article-preview\?articleId=([A-Za-z0-9]+)/);
        return m ? { id: m[1], approved: false } : null;
    };
    const cardOf = a => { let c=a; for(let i=0;i<12&&c;i++){ if(c.className && /ContentManage-Card/.test(String(c.className))) return c; c=c.parentElement; } return c||a.parentElement||a; };
    const items = [];
    for (const a of document.querySelectorAll('a[href]')) {
        const info = idFromLink(a);
        if (info) items.push({ id: info.id, approved: info.approved, card: cardOf(a) });
    }
    if (!items.length) return '';
    const pick = it => (it.approved ? 'pub:' : 'rev:') + it.id;
    if (hint) {
        const key = norm(hint).slice(0, 16);
        if (key) { for (const it of items) { if (it.card && norm(it.card.textContent).includes(key)) return pick(it); } }
    }
    return pick(items[0]);
}"""


class NeteasePublisher(Publisher):
    """网易号适配器。"""

    async def desktop_prepare_editor(self, page: "Page", account: Account) -> None:
        raise PlatformDownError("桌面真实浏览器输入尚未完成，已在打开编辑器前停止")

    code = CODE

    def desktop_editor_url(self, account: Account) -> str:
        return DEFAULT_EDITOR_URL

    def __init__(self) -> None:
        # 默认线上;测试可覆盖成本地假编辑器地址。
        self.home_url = DEFAULT_HOME_URL
        self.editor_url = DEFAULT_EDITOR_URL
        self.content_url = DEFAULT_CONTENT_URL
        # 网易号封面通常可选(常自动取正文图),默认不强制封面。
        self.require_cover = False

    async def classify_post_submit_navigation(
        self, page: "Page", article: Article
    ) -> str | None:
        """Recognize a loaded public article.

        The content-management route can include drafts; its existing
        request-bound receipt path remains separate until a submitted-only
        list marker is independently calibrated.
        """
        try:
            return await bk.classify_loaded_article_page(
                page, article.title, self.code
            )
        except Exception:  # noqa: BLE001 navigation evidence fails closed
            return None

    # ── 保活检测 ────────────────────────────────────────────────────────────
    async def check_health(self, page: "Page", account: Account) -> bool:
        """Require the private creator shell in addition to the route classifier."""
        try:
            await self._navigate_home(page)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("打开网易号后台失败", detail=str(exc)) from exc
        kind, _ = await self._classify_gate(page)
        if kind == "login":
            return False
        if kind in ("banned", "not_registered"):
            raise AccountBannedError("网易号账号未开通或已受限")
        if kind != "ok":
            raise PlatformDownError("网易号后台登录态暂无法确认")
        return await check_authenticated_shell(
            page, url=self.home_url, platform_name="网易号",
            auth_cookie_names=(),
            login_url_markers=("reg.163.com", "/login", "#/layout/register"),
            login_texts=("去登录", "请先登录", "立即登录"),
            shell_selectors=(".user-name", ".userInfo", ".header-user", "[class*='nickname']"),
            shell_texts=(),
            challenge_texts=("安全验证", "拖动滑块", "验证码"),
            navigate=False,
        )

    # ── 发布主流程 ──────────────────────────────────────────────────────────
    async def publish(
        self, page: "Page", account: Account, article: Article, opts: PublishOpts,
        on_step: "OnStep | None" = None,
    ) -> PublishResult:
        # Native title/body helpers are staged; draft save readback and the
        # remaining controls still need platform verification.
        if opts.desktop_execution:
            raise PlatformDownError("网易号桌面草稿保存回读尚未验证，已在打开编辑器前停止")
        if opts.desktop_execution and opts.schedule_at:
            raise ContentRejectedError("网易号桌面端尚不支持预约发布，已阻止即时提交")
        def step(s: str) -> None:
            _log.info("netease step", extra={"fields": {"step": s}})

        # 1) 先进后台首页做账号状态/风控闸:被踢登录 / 撞验证码 / 封号 / 未入驻 直接归类返回。
        #    subscribe_v4 是 SPA,未入驻账号导航任何路由都会被导回入驻页;在首页判最可靠。
        bk.mark_pre_submit_stage("editor_navigation")
        step("进入后台")
        if not desktop_editor_prepared(page):
            await self._navigate_home(page)
        kind, detail = await self._classify_gate(page)
        if kind == "login":
            raise LoginRequiredError("被踢到 reg.163.com(cookie 失效)")
        if kind == "captcha":
            raise CaptchaError(f"后台前置验证码(网易盾 {detail})")
        if kind == "banned":
            raise AccountBannedError(f"账号封禁({detail})")
        if kind == "not_registered":
            raise ContentRejectedError(
                f"账号未入驻网易号(停在入驻页 {detail}),新号禁止发布,需先完成网易号入驻并过审"
            )

        # 2) 进文章编辑器。
        step("打开编辑器")
        if not desktop_editor_prepared(page):
            await self._open_editor(page)
        await self._dismiss_tour(page)  # 关新手引导遮罩(best-effort)

        await asyncio.sleep(5.0)  # 等编辑器全初始化(网络通,API 全 200)

        # 3) 标题(input / contenteditable 自适应)。
        bk.mark_pre_submit_stage("title_input")
        step("填标题")
        if opts.desktop_execution:
            await self._fill_title(page, article.title, trusted_input=True)
        else:
            await self._fill_title(page, article.title)

        # 4) 正文 + 内嵌图(自适应编辑器)。**必须在封面之前** —— 网易号封面依赖正文已有配图。
        bk.mark_pre_submit_stage("body_editor")
        step("填正文与插图")
        if opts.desktop_execution:
            await self._fill_body(page, article, trusted_input=True)
        else:
            await self._fill_body(page, article)
        # ⭐正文落定后**重填标题**:网易号打开编辑器会异步恢复上一篇草稿,把标题冲空(实测发布前 titleVal="");
        # 而空标题会让点发布静默卡住(只冒「添加视频」建议、0 提交)。正文 fiber 注入耗时给了草稿恢复时机,
        # 故在此重断言标题(_set_title_value 先清空再赋值,幂等)。实测重填后 titleVal 粘住。
        bk.mark_pre_submit_stage("title_input")
        step("重填标题(防草稿恢复冲空)")
        if opts.desktop_execution:
            await self._fill_title(page, article.title, trusted_input=True)
        else:
            await self._fill_title(page, article.title)

        # 5) 封面(best-effort:默认走「自动」让平台从正文配图生成)。
        bk.mark_pre_submit_stage("post_body_fields")
        step("上传封面")
        await self._maybe_upload_cover(page, article.cover_local_path, step)

        # 6) 发布并抓链接。dry-run 到此为止:只验证发布按钮还在,不真发。
        bk.mark_pre_submit_stage("publish_control")
        if opts.dry_run:
            # Dry-run is observational at the final boundary: never click a
            # generic alert button while looking for the publish control.
            if not await self._has_publish_button(page, 20.0):
                raise PlatformDownError("dry-run 未找到发布按钮(网络弹窗或校验挡住)")
            step("dry-run:已到发布前(未点发布)")
            return PublishResult(platform_post_id="dry-run")

        step("发布")
        url, preview_url, reviewing, receipt = await self._click_publish_and_extract(page, article, on_step)
        if reviewing:
            step("平台提示审核中，等待导航核验")
        else:
            step("本地回执已处理，等待导航核验")
        return PublishResult(
            url=url,
            preview_url=preview_url,
            submission_receipt=receipt,
            published_at=_now_iso(),
        )

    # ── 导航 / SPA 渲染等待 ──────────────────────────────────────────────────
    async def _navigate_home(self, page: "Page") -> None:
        try:
            await page.goto(self.home_url, wait_until="commit", timeout=30000)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("打开后台首页失败", detail=str(exc)) from exc
        try:
            await page.wait_for_load_state("load", timeout=20000)
        except Exception:  # noqa: BLE001 容忍 load 不触发,以渲染/URL 为准
            pass
        await self._wait_spa_rendered(page, 8.0)

    async def _open_editor(self, page: "Page") -> None:
        """导航到文章编辑器并等 SPA 渲染。不在此硬报错(标题框缺失真因由 gate 分流 + fillTitle 报)。"""

        async def _try_open(u: str) -> bool:
            try:
                await page.goto(u, wait_until="commit", timeout=30000)
            except Exception:  # noqa: BLE001
                return False
            # ⭐命门(真站校准):从首页经 SPA hash 路由进编辑器(同文档不重载)时,正文图片直传端点
            # picupload 的 fetch 会被服务端永久挂起(实测请求发出但永无响应);唯有**编辑器路由整文档
            # 冷加载**才正常返回 200。故 goto(仅改 hash)后强制 reload,让编辑器从干净文档启动。
            try:
                await page.reload(wait_until="commit", timeout=30000)
            except Exception:  # noqa: BLE001
                pass
            try:
                await page.wait_for_load_state("load", timeout=20000)
            except Exception:  # noqa: BLE001
                pass
            await self._wait_spa_rendered(page, 6.0)
            return await bk.has_element(page, "css", TITLE_SELECTOR, "", 5.0)

        if await _try_open(self.editor_url):
            return
        if self.editor_url == DEFAULT_EDITOR_URL:
            for u in EDITOR_URL_CANDIDATES:
                if u == self.editor_url:
                    continue
                if await _try_open(u):
                    return
        # 没出标题框:不在此硬报错,交给 fillTitle 的明确错来报。

    async def _wait_spa_rendered(self, page: "Page", timeout: float) -> None:
        """轮询等 SPA 渲染出实质内容(body 文本 >60 字)或标题框已出现,任一即返回。"""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            res = await bk.eval_script(page, None, default=False, _func=_SPA_RENDER_JS, _arg=TITLE_SELECTOR)
            if res:
                return
            await asyncio.sleep(0.4)

    # ── 风控闸分类 ──────────────────────────────────────────────────────────
    async def _classify_gate(self, page: "Page") -> tuple[str, str]:
        """综合 URL + 正文文本 + DOM 判定页面状态。优先级:验证码 > 封号 > 被踢登录 > 未入驻 > 已登录 > 未知。

        返回 (kind, detail);kind ∈ ok/login/captcha/banned/not_registered/unknown。
        """
        url = await bk.eval_script(page, "location.href", default="") or ""
        url_lower = url.lower()
        body = await self._body_text(page)

        # 1) 验证码(URL / 文案 / DOM)。
        for h in CAPTCHA_URL_HINTS:
            if h in url_lower:
                return ("captcha", "url:" + h)
        for h in CAPTCHA_TEXT_HINTS:
            if h in body:
                return ("captcha", "text:" + h)
        for sel in CAPTCHA_DOM_SELECTORS:
            if await bk.has_element(page, "css", sel, "", 0.3):
                return ("captcha", "dom:" + sel)

        # 2) 封号。
        for h in BAN_TEXT_HINTS:
            if h in body:
                return ("banned", "text:" + h)

        # 3) 被踢登录(重定向到 reg.163.com 系)。
        for h in LOGIN_REDIRECT_HINTS:
            if h in url_lower:
                return ("login", "url:" + h)
        if "login" in url_lower and "163.com" in url_lower:
            return ("login", "url:login")
        if "去登录" in body or "请先登录" in body or "立即登录" in body:
            return ("login", "text:登录提示")

        # 4) 已登录但未入驻(停在 subscribe_v4 入驻页)。必须排在「已登录正向信号」之前。
        if "#/layout/register" in url_lower or "/register" in url_lower:
            return ("not_registered", "url:register")
        for h in NOT_REGISTERED_HINTS:
            if h in body:
                return ("not_registered", "text:" + h)

        # 5) 已登录正向信号:在 mp.163.com 域(非 /login)或后台关键词命中。
        if url_lower.startswith("https://mp.163.com") and "/login" not in url_lower:
            return ("ok", "in_mp_url")
        for k in LOGGED_IN_KEYWORDS:
            if k in body:
                return ("ok", "keyword:" + k)
        if await bk.has_element(
            page, "css", ".user-name,.userInfo,[class*=avatar],.header-user,[class*=nickname]", "", 0.3
        ):
            return ("ok", "user_element")

        return ("unknown", "no_signal url=" + truncate(url, 80))

    async def _body_text(self, page: "Page") -> str:
        res = await bk.eval_script(page, None, default="", _func=_BODY_TEXT_JS, _arg=None)
        return res if isinstance(res, str) else ""

    async def _dismiss_tour(self, page: "Page") -> None:
        """关掉编辑器新手引导/全屏遮罩(best-effort)。"""
        await bk.eval_script(page, None, _func=_DISMISS_TOUR_JS, _arg=None)

    # ── 标题 ────────────────────────────────────────────────────────────────
    async def _fill_title(
        self, page: "Page", title: str, *, trusted_input: bool = False
    ) -> None:
        """注入标题并按网易号「N/30」计数器自适应截断到限内(超限会致点发布静默卡住)。"""
        try:
            await bk.wait_visible(page, "css", TITLE_SELECTOR, "", 30.0)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("标题框未出现", detail=str(exc)) from exc
        chars = list((title or "").strip())
        for _ in range(8):
            if trusted_input:
                await self._set_title_value(page, "".join(chars), trusted_input=True)
            else:
                await self._set_title_value(page, "".join(chars))
            await asyncio.sleep(0.35)
            over = await self._title_over_by(page)  # >0=超出字数;0=限内或无计数器
            if over <= 0 or len(chars) == 0:
                return
            cut = over
            if cut >= len(chars):
                cut = len(chars) - 1
            chars = chars[: len(chars) - cut]  # 砍掉超出末尾,下一轮重填
        # best-effort:多轮后仍按当前长度提交。

    async def _set_title_value(
        self, page: "Page", title: str, *, trusted_input: bool = False
    ) -> None:
        """把标题灌进标题框(input/textarea 原型 setter + 事件;contenteditable 兜底)。先清空再赋值。"""
        if trusted_input:
            target = page.locator(TITLE_SELECTOR)
            if await target.count() != 1:
                raise PlatformDownError("网易号标题输入框不唯一，已停止")
            target = target.first
            tag = (await target.evaluate("el => el.tagName")).upper()
            if tag in {"INPUT", "TEXTAREA"}:
                await target.fill(title)
                actual = await target.input_value()
            else:
                await target.click()
                await target.press("ControlOrMeta+A")
                await page.keyboard.insert_text(title)
                actual = await target.inner_text()
            if actual.strip() != title:
                raise PlatformDownError("网易号标题真实输入未生效，已停止")
            return
        try:
            res = await page.evaluate(_SET_TITLE_JS, [TITLE_SELECTOR, title])
        except Exception as exc:  # noqa: BLE001
            raise UnknownError("注入标题", detail=str(exc)) from exc
        if res == "no":
            raise PlatformDownError("标题框消失(DOM 漂移)")

    async def _title_over_by(self, page: "Page") -> int:
        res = await bk.eval_script(page, None, default=0, _func=_TITLE_OVER_JS, _arg=None)
        try:
            return int(res)
        except (TypeError, ValueError):
            return 0

    # ── 正文 ────────────────────────────────────────────────────────────────
    async def _fill_body(
        self, page: "Page", article: Article, *, trusted_input: bool = False
    ) -> bk.BodyWriteResult:
        md = bk.strip_leading_title(article.content or "")
        editor = await self._resolve_body_editor(page, timeout=20.0)
        if editor is None:
            raise PlatformDownError(
                "未找到安全的正文编辑器(专用候选与检测器均未命中)"
            )

        # Draft.js / Quill / ProseMirror / contenteditable / iframe 共用
        # 一次写入协议；派发失败即在最终提交前停止。
        return await self._fill_draft_body(
            page, editor, article, md, trusted_input=trusted_input
        )

    async def _fill_draft_body(
        self,
        page: "Page",
        editor: "fk.DetectedEditor | str",
        article: Article,
        authoritative_markdown: str,
        *,
        trusted_input: bool = False,
    ) -> bk.BodyWriteResult:
        """Write every supported NetEase editor through the shared protocol.

        Rendering happens independently from authoritative Markdown. Once a
        write starts, no second body strategy or draft reload is attempted.
        """
        # Keep accepting a selector for the narrow unit-level helper contract;
        # production always passes a DetectedEditor so frame ownership is retained.
        if isinstance(editor, str):
            editor = fk.DetectedEditor(
                kind="draft",
                selector=editor,
                priority="legacy",
                frame_scope="main",
                tag_name="div",
                locator=None,
                root=page,
            )
        portal_html = await render_publish_body_html(page, authoritative_markdown)
        if trusted_input and (
            HTML_IMG_TAG_RE.search(portal_html) or (article.cover_local_path or "").strip()
        ):
            raise PlatformDownError("网易号桌面图片上传尚无真实浏览器验证，已停止")
        editor_state = {
            "editor": editor,
            "is_draft": await self._is_draft_editor(editor.root, editor.selector),
        }
        if editor_state["is_draft"] and (
            HTML_IMG_TAG_RE.search(portal_html)
            or (article.cover_local_path or "").strip()
        ):
            # Image posts require atomic Draft entities. Check availability
            # before clearing or writing the editor; there is no safe retry.
            if not await _eval_main_world_script(
                editor.root,
                None,
                default=False,
                _func=_CAN_INSERT_ATOMIC_IMAGES_JS,
                _arg=None,
            ):
                self._mark_frame_count(page)
                bk.mark_failure_substage("netease_prewrite_check")
                raise PlatformDownError("网易号 Draft 原子图片能力不可用，正文写入前已停止")

        async def render_from_authoritative(source: str) -> str:
            if source != authoritative_markdown:
                raise ValueError("网易号正文来源已变化")
            html = portal_html
            inline = article.inline_images or {}

            async def replace_image(match: "re.Match") -> str:
                src_match = IMG_SRC_RE.search(match.group(0))
                src = src_match.group(1) if src_match and src_match.group(1) else ""
                local = resolve_inline_local(src, inline) if src else ""
                if not local:
                    raise PlatformDownError("网易号正文图片缺少可上传的本地文件")
                cdn = await self._upload_pic_via_api(page, local)
                if not cdn:
                    raise PlatformDownError("网易号正文图片上传失败")
                return IMG_SRC_RE.sub(
                    'src="' + escape_html(cdn) + '"', match.group(0), count=1
                )

            rendered = await _async_sub(HTML_IMG_TAG_RE, replace_image, html)
            if not HTML_IMG_TAG_RE.search(rendered) and (article.cover_local_path or "").strip():
                cdn = await self._upload_pic_via_api(
                    page, article.cover_local_path.strip()
                )
                if not cdn:
                    raise PlatformDownError("网易号封面图片上传未返回地址")
                rendered += '<p><img src="' + escape_html(cdn) + '" /></p>'
            return _netease_compatible_html(rendered)

        # Upload each referenced image once before entering the shared body
        # strategy loop. A later clear failure may advance to another strategy,
        # but it must reuse the same CDN URLs instead of re-uploading images.
        bk.mark_pre_submit_stage("body_media")
        prepared_html = (
            _netease_compatible_html(portal_html)
            if trusted_input else await render_from_authoritative(authoritative_markdown)
        )

        def prepared_render(source: str) -> str:
            if source != authoritative_markdown:
                raise ValueError("authoritative body source changed")
            return prepared_html

        async def clear() -> None:
            if trusted_input:
                active = editor_state["editor"]
                target = active.root.locator(active.selector)
                if await target.count() != 1:
                    raise PlatformDownError("网易号正文编辑器不唯一，已停止")
                if (await target.inner_text()).strip():
                    await target.click()
                    await target.press("ControlOrMeta+A")
                    await target.press("Backspace")
                    if (await target.inner_text()).strip():
                        raise PlatformDownError("网易号正文真实清空未生效，已停止")
            else:
                await self._clear_body_editor(editor_state["editor"])

        async def trusted_paste(html: str) -> bool:
            route = urlsplit(str(page.url or ""))
            if (route.scheme, route.hostname) != ("https", "mp.163.com"):
                raise PlatformDownError("网易号编辑器域名变化，已停止")
            active = editor_state["editor"]
            target = active.root.locator(active.selector)
            if await target.count() != 1:
                return False
            async with _NATIVE_CLIPBOARD_LOCK:
                prepared = False
                try:
                    await page.context.grant_permissions(
                        ["clipboard-write"], origin="https://mp.163.com"
                    )
                    prepared = bool(await bk.eval_script(
                        page, None, default=False, _arg=html,
                        _func="""async html => {
                            if (!navigator.clipboard?.write || !window.ClipboardItem) return false;
                            await navigator.clipboard.write([new ClipboardItem({
                                'text/html': new Blob([html], {type:'text/html'}),
                                'text/plain': new Blob([''], {type:'text/plain'})
                            })]);
                            return true;
                        }""",
                    ))
                    if not prepared:
                        return False
                    await target.click()
                    await target.press("ControlOrMeta+End")
                    await page.keyboard.press("ControlOrMeta+v")
                    await asyncio.sleep(0.4)
                    return bool((await target.inner_text()).strip())
                finally:
                    cleared = await bk.eval_script(
                        page, None, default=False, _arg=None,
                        _func="async () => { await navigator.clipboard.writeText(''); return true; }",
                    )
                    if not cleared:
                        raise PlatformDownError("网易号剪贴板清理失败，已停止")

        async def paste_write(html: str) -> bool:
            return await bk.synthetic_paste_html(
                editor_state["editor"].root,
                editor_state["editor"].selector,
                html,
            )

        async def insert_html_write(html: str) -> bool:
            result = await _eval_main_world_script(
                editor_state["editor"].root,
                None,
                default="insertHTML-exception",
                _func=_SET_EDITOR_HTML_JS,
                _arg=[editor_state["editor"].selector, html],
            )
            await asyncio.sleep(0.35)
            return result in ("insertHTML", "quill")

        async def editor_state_write(html: str) -> bool:
            active = editor_state["editor"]
            selector = active.selector
            if not editor_state["is_draft"]:
                # Quill exposes an official clipboard/state path through
                # ``Quill.find``. ProseMirror/contenteditable/iframe have no
                # proven state API here and safely advance to HTML paste.
                result = await _eval_main_world_script(
                    active.root,
                    None,
                    default="state-api-exception",
                    _func=_SET_EDITOR_HTML_JS,
                    _arg=[selector, html],
                )
                await asyncio.sleep(0.35)
                return result == "quill"
            urls = [
                match.group(1)
                for tag in HTML_IMG_TAG_RE.findall(html)
                for match in [IMG_SRC_RE.search(tag)]
                if match and match.group(1)
            ]
            items: list[dict[str, str]] = []
            payload = html
            if urls:
                marker_index = 0

                def marker(_match: "re.Match") -> str:
                    nonlocal marker_index
                    value = "img%d" % marker_index
                    marker_index += 1
                    return "<p>" + value + "</p>"

                payload = HTML_IMG_TAG_RE.sub(marker, html)
                items = [
                    {"url": url, "marker": "img%d" % index}
                    for index, url in enumerate(urls)
                ]
            result = await _eval_main_world_script(
                active.root,
                None,
                default="fiber-exception",
                _func=_SET_DRAFT_FIBER_JS,
                _arg=[selector, payload],
            )
            await asyncio.sleep(0.35)
            if result != "ok":
                return False
            if items:
                return await self._insert_atomic_images(active.root, selector, items)
            return True

        use_state_api = True
        if (
            not trusted_input
            and editor_state["is_draft"]
            and hasattr(editor_state["editor"].root, "evaluate")
        ):
            state_probe = await _eval_main_world_script(
                editor_state["editor"].root,
                None,
                default="probe-error",
                _func=_CAN_SET_DRAFT_FIBER_JS,
                _arg=editor_state["editor"].selector,
            )
            if state_probe in {"no-fiber", "no-comp", "no-convertFromHTML"}:
                use_state_api = False
                _log.info(
                    "netease draft state_api unavailable before write; using clipboard_html",
                    extra={"fields": {"reason": state_probe}},
                )

        if trusted_input:
            strategies = (
                bk.BodyWriteStrategy(
                    "trusted_browser_paste", prepared_render, clear, trusted_paste
                ),
            )
        elif use_state_api:
            strategies = (
                bk.BodyWriteStrategy(
                    "state_api", prepared_render, clear, editor_state_write
                ),
                bk.BodyWriteStrategy(
                    "clipboard_html", prepared_render, clear, paste_write
                ),
                bk.BodyWriteStrategy(
                    "insert_html", prepared_render, clear, insert_html_write
                ),
            )
        else:
            strategies = (
                bk.BodyWriteStrategy(
                    "clipboard_html", prepared_render, clear, paste_write
                ),
                bk.BodyWriteStrategy(
                    "insert_html", prepared_render, clear, insert_html_write
                ),
            )
        result = await bk.execute_body_write_repair(
            authoritative_source=authoritative_markdown,
            capability="rich_degraded",
            strategies=strategies,
        )
        if not result.dispatched:
            raise FormatRepairExhaustedError(
                "网易号三条安全正文写入路径均失败",
                detail=result.reason,
                format_validation={
                    "strategy": result.strategy,
                    "capability": result.capability,
                    "expected_structure": result.expected_structure,
                    "actual_structure": result.actual_structure,
                    "text_coverage": result.text_coverage,
                    "format_preserved": result.format_preserved,
                    "draft_reloaded": result.draft_reloaded,
                    "reason": result.reason,
                    "failure_stage": result.failure_stage,
                },
            )
        self._body_write_result = result
        return result

    async def _upload_pic_via_api(self, page: "Page", local_path: str) -> str:
        """把本地图经网易号自有图床 API 直传，最多派发一次请求。
        在已登录页面上下文 fetch+FormData(credentials:include 复用 cookie/代理);端点与字段逐字取自
        网易号编辑器自身上传代码(from='neteasecode_mp',//{host}/api/v3/upload/picupload)。

        JS 内 AbortController 25s + asyncio.wait_for 30s 防止连接挂死；
        超时或上下文销毁后无法证明请求未送达，直接提交前停止。"""
        try:
            with open(local_path, "rb") as f:
                data = f.read()
        except OSError as exc:
            raise PlatformDownError("网易号本地图片无法读取") from exc
        b64 = base64.b64encode(data).decode("ascii")
        arg = [b64, mime_from_ext(local_path), PurePath(local_path).name]
        try:
            raw = await asyncio.wait_for(page.evaluate(_PICUPLOAD_JS, arg), timeout=30.0)
        except Exception as exc:  # noqa: BLE001 可能已送达，禁止再次上传
            raise PlatformDownError("网易号图片上传结果不确定，已停止以避免重复请求") from exc
        if not isinstance(raw, str) or not raw:
            raise PlatformDownError("网易号图片上传回执缺失，已停止以避免重复请求")
        try:
            out = json.loads(raw)
        except (json.JSONDecodeError, TypeError) as exc:
            raise PlatformDownError("网易号图片上传回执无法解析，已停止以避免重复请求") from exc
        if not isinstance(out, dict):
            raise PlatformDownError("网易号图片上传回执无效，已停止以避免重复请求")
        http_status = out.get("http_status")
        code = out.get("code")
        if (
            type(http_status) is not int
            or not 200 <= http_status < 300
            or type(code) is not int
            or code != 200
        ):
            raise PlatformDownError("网易号图片上传未获得成功回执，已停止以避免重复请求")
        url = str(out.get("url", "") or "")
        candidate = "https:" + url if url.startswith("//") else url
        try:
            parsed_url = urlsplit(candidate)
            hostname = (parsed_url.hostname or "").lower()
            port = parsed_url.port
        except ValueError as exc:
            raise PlatformDownError("网易号图片上传地址无效，已停止以避免重复请求") from exc
        trusted_host = hostname.endswith((".126.net", ".127.net"))
        if (
            parsed_url.scheme not in {"http", "https"}
            or not trusted_host
            or not parsed_url.path.strip("/")
            or port not in {None, 80, 443}
            or parsed_url.username is not None
            or parsed_url.password is not None
            or candidate != candidate.strip()
            or any(ord(char) < 32 for char in candidate)
        ):
            raise PlatformDownError("网易号图片上传地址无效，已停止以避免重复请求")
        return candidate

    async def _insert_atomic_images(
        self, page: "Page", editor_sel: str, urls: list[dict[str, str]]
    ) -> bool:
        """经 React fiber 把已上传的 CDN 图按顺序注入 Draft 为原生原子 IMAGE 块(编辑器原生配方:
        webpack 取 Draft 模块的 AtomicBlockUtils + createEntity('IMAGE')/insertAtomicBlock)。
        每个占位标记均须被精准定位；任一缺失即提交前失败。"""
        try:
            res = await _eval_main_world_script(
                page, None, _func=_INSERT_ATOMIC_IMAGES_JS, _arg=[editor_sel, list(urls)],
                timeout=15.0, raise_on_error=True,
            )
        except Exception as exc:  # noqa: BLE001
            res = "evaluate-exc:" + str(exc)[:120]
        expected = f"ok:{len(urls)}:placed{len(urls)}"
        if res != expected:
            _log.warning("netease 原子图块注入未成功", extra={"fields": {"res": res, "n": len(urls)}})
        await asyncio.sleep(1.0)
        return res == expected

    async def _clear_body_editor(self, editor: fk.DetectedEditor) -> None:
        if await self._is_draft_editor(editor.root, editor.selector):
            cleared_state = await _eval_main_world_script(
                editor.root,
                None,
                default="draft-clear-exception",
                _func=_CLEAR_DRAFT_FIBER_JS,
                _arg=editor.selector,
            )
            if cleared_state == "ok":
                await asyncio.sleep(0.2)
                return
        cleared = await bk.eval_script(
            editor.root,
            None,
            default=False,
            _func=_CLEAR_EDITOR_JS,
            _arg=editor.selector,
        )
        if not cleared:
            bk.mark_failure_substage("netease_editor_clear")
            raise PlatformDownError("网易号正文编辑器消失(DOM 漂移)")


    # ── 编辑器探测 / 灌入 ────────────────────────────────────────────────────
    async def _iframe_editor(self, page: "Page") -> "Frame | None":
        """探测 iframe 形态编辑器,命中返回其 Frame。"""
        for sel in IFRAME_EDITOR_CANDIDATES:
            try:
                loc = page.locator(sel).first
                await loc.wait_for(state="attached", timeout=2000)
            except Exception:  # noqa: BLE001
                continue
            try:
                el = await loc.element_handle()
                frame = await el.content_frame() if el is not None else None
            except Exception:  # noqa: BLE001
                continue
            if frame is not None:
                return frame
        return None

    async def _in_page_editor(self, page: "Page") -> str:
        """探测页面内专用框架编辑器；不接受通用 contenteditable。"""
        sel = await bk.eval_script(page, None, default="", _func=_IN_PAGE_EDITOR_JS, _arg=IN_PAGE_EDITOR_CANDIDATES)
        return sel if isinstance(sel, str) else ""

    @staticmethod
    def _mark_frame_count(page: "Page") -> None:
        """Count only child frames; page.frames includes the main frame."""
        try:
            frames = page.frames
            if not isinstance(frames, (list, tuple)) or not frames:
                bucket = "unobserved"
            elif len(frames) == 1:
                bucket = "0"
            elif len(frames) == 2:
                bucket = "1"
            else:
                bucket = "2_plus"
        except Exception:  # noqa: BLE001 diagnostic observation cannot affect writes
            bucket = "unobserved"
        bk.mark_frame_count_bucket(bucket)

    async def _resolve_body_editor(
        self, page: "Page", *, timeout: float
    ) -> "fk.DetectedEditor | None":
        """安全解析专用框架或 iframe 正文，再启用通用检测器兜底。

        ``resolve_body_editor`` 会在主文档及子 frame 内按专用选择器优先级
        探测，并在检测器兜底前排除标题/评论/过小控件。标记选择器
        只在所属 root 内使用，避免 iframe 写入落到主页。
        """
        self._mark_frame_count(page)
        dedicated = list(IN_PAGE_EDITOR_CANDIDATES)
        in_page = await self._in_page_editor(page)
        frame = None
        if in_page:
            # Preserve the observed platform editor as the first dedicated
            # candidate, while formkit still proves that it is safe/writable.
            dedicated = [in_page, *(s for s in dedicated if s != in_page)]
        else:
            # Legacy NetEase/UEditor variants expose a known iframe shell.
            # Only after proving that shell exists may iframe ``body`` become a
            # dedicated candidate; otherwise a top-level body must never be used.
            frame = await self._iframe_editor(page)
            if frame is not None:
                dedicated.append("body")
        editor = await fk.resolve_body_editor(
            page,
            dedicated,
            timeout=timeout,
            marker=BODY_EDITOR_MARKER,
            compact_dedicated_selectors=tuple(IN_PAGE_EDITOR_CANDIDATES),
        )
        if editor is None:
            bk.mark_failure_substage(
                "netease_editor_resolve_page" if in_page else
                "netease_editor_resolve_frame" if frame is not None else
                "netease_editor_absent"
            )
        return editor

    async def _is_draft_editor(self, page: "Page", editor_sel: str) -> bool:
        return bool(await bk.eval_script(page, None, default=False, _func=_IS_DRAFT_JS, _arg=editor_sel))

    async def _set_editor_html(self, ev: "Page | Frame", container_sel: str, html: str) -> None:
        """把结构化 HTML 整块灌入编辑器(containerSel 为 iframe 内 'body' 或页面内编辑器选择器)。"""
        try:
            res = await _eval_main_world_script(
                ev, None, _func=_SET_EDITOR_HTML_JS, _arg=[container_sel, html], raise_on_error=True,
            )
        except Exception as exc:  # noqa: BLE001
            raise UnknownError("灌正文 HTML", detail=str(exc)) from exc
        if res == "no-editor":
            raise PlatformDownError("正文编辑器消失(DOM 漂移)")

    async def _upload_and_rewrite_images(
        self, ev: "Page | Frame", container_sel: str, html: str, inline: dict[str, str]
    ) -> str:
        """把 HTML 里每个 <img> 上传到网易号图床、原位换成 CDN <img>;无本地文件/上传失败的整段删除。"""

        async def _repl(m: re.Match) -> str:
            sm = IMG_SRC_RE.search(m.group(0))
            if not sm or not sm.group(1):
                return ""
            local = resolve_inline_local(sm.group(1), inline)
            if not local:
                return ""
            try:
                cdn = await self._upload_inline_image(ev, container_sel, local)
            except Exception:  # noqa: BLE001
                cdn = ""
            if not cdn:
                return ""
            return '<img src="' + escape_html(cdn) + '" />'

        return await _async_sub(HTML_IMG_TAG_RE, _repl, html)

    async def _upload_inline_image(self, ev: "Page | Frame", container_sel: str, local_path: str) -> str:
        """合成 ClipboardEvent('paste') 喂编辑器 → 编辑器上传图床后插入 <img> → 读回新 CDN <img> 的 src → 删它。"""
        try:
            with open(local_path, "rb") as f:
                data = f.read()
        except OSError as exc:
            _log.debug("读图失败", extra={"fields": {"path": local_path, "err": str(exc)}})
            return ""
        b64 = base64.b64encode(data).decode("ascii")
        mime = mime_from_ext(local_path)
        name = PurePath(local_path).name

        # 先给已有 img 打标,便于之后只挑「新出现」的那张。
        await bk.eval_script(ev, None, _func=_MARK_SEEN_JS, _arg=container_sel)
        await bk.eval_script(ev, None, _func=_PASTE_FILE_JS, _arg=[container_sel, b64, mime, name])

        loop = asyncio.get_event_loop()
        deadline = loop.time() + 25.0
        cdn_url = ""
        while loop.time() < deadline:
            s = await bk.eval_script(ev, None, default="", _func=_READ_NEW_IMG_JS, _arg=container_sel)
            if isinstance(s, str) and s:
                cdn_url = s
                break
            await asyncio.sleep(0.5)
        if not cdn_url:
            # 上传超时 / 该编辑器 paste 不触发上传 → 等价 Go 返回 error,由 caller 剥除该图。
            return ""
        # 删掉粘贴产生的 img(连同只含它的空 <p>),避免与稍后整块插入的同一张图重复。
        await bk.eval_script(ev, None, _func=_REMOVE_NEW_IMG_JS, _arg=container_sel)
        return cdn_url

    # ── 封面 ────────────────────────────────────────────────────────────────
    async def _maybe_upload_cover(self, page: "Page", cover_path: str, step) -> None:
        """封面(best-effort):正文已注入图片后,选「自动」让平台从正文配图生成封面。
        网易号架构上不支持上传任意独立封面图(封面只能「三图/单图/大图」从正文已有图选,或「自动」),
        故统一走最稳的「自动」—— _fill_draft_body 已确保正文 ≥1 张图,自动封面必有图可用。
        cover_path 仅作签名兼容(无法作为独立封面直传,网易封面必出自正文图)。"""
        await self._select_auto_cover(page, step)

    async def _select_auto_cover(self, page: "Page", step) -> None:
        """选「自动」封面单选(真站校准):封面是 ne-radio(真站 label class 含 ne-switch-base 与 cover-pic__radio),
        真态在内部 <input type=radio>;合成 click / 坐标点击 / 对 label 的 force-click 均落空(实测「未点中」),
        唯有对该 <input> 做 Playwright 真实点击(trusted 事件 → 触发 React onChange)才生效。封面区在正文落定后
        才渲染,轮询最多 ~10s;点击与校验复用**同一** auto_input locator(读其 is_checked,避免点 A 校验 B 漂移)。"""
        auto_input = (
            page.locator("label.cover-pic__radio")
            .filter(has_text="自动")
            .first.locator('input[type="radio"]')
        )
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 10.0
        while loop.time() < deadline:
            try:
                if await auto_input.count() > 0:
                    await auto_input.click(timeout=4000)
                    await asyncio.sleep(0.6)
                    if await auto_input.is_checked():
                        step("封面已设为「自动」(平台从正文配图生成)")
                        return
            except Exception:  # noqa: BLE001 封面区重渲染/瞬时不可点 → 重试
                pass
            await asyncio.sleep(0.6)
        step("封面「自动」未点中/未生效,保留默认「三图」")

    # ── 发布 + 抓链接 ────────────────────────────────────────────────────────
    async def _click_publish_button(self, page: "Page") -> bool:
        """点底部「发布」按钮:JS 取按钮真实坐标(先滚入视野)→ page.mouse.click 坐标 **CDP 真实鼠标点击**。

        命门:subscribe_v4 新版发布按钮是框架绑定元素,**合成 .click() 不触发提交**(实测 0 个发布 API),
        且按钮常在长页视口外致 Playwright locator.click 报 actionability 超时。坐标真实鼠标点击两者都避开:
        既是真实输入(框架响应)、又不做 actionability 检查。返回是否拿到坐标并点击。"""
        marked = await bk.eval_script(page, None, default=False, _func=_MARK_PUBLISH_JS, _arg=None)  # 标记+滚入视野
        if not marked:
            return False
        await asyncio.sleep(0.4)
        # ⭐真站校准:坐标 mouse.click 只发 mousedown/mouseup,**不触发网易号 React 发布按钮的 onClick**;
        # locator.click 又常因按钮在长页视口外报 actionability 超时。**force=True**:发完整 pointer 序列(框架响应)
        # 且跳过 actionability 命中测试,两者都避开。
        try:
            await page.locator('[data-geo-pub="1"]').first.click(force=True, timeout=6000)
            return True
        except Exception:  # noqa: BLE001
            return False

    async def _has_publish_button(self, page: "Page", timeout: float) -> bool:
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            res = await bk.eval_script(page, None, default=False, _func=_HAS_PUBLISH_JS, _arg=None)
            if res:
                return True
            await asyncio.sleep(0.5)
        return False

    async def _dismiss_blocking_alert(self, page: "Page") -> None:
        """关掉网易号「网络未连接/请检查网络」等瞬断 alert(会盖住发布按钮 / 把列表卡空)。best-effort。"""
        await bk.eval_script(page, None, _func=_DISMISS_ALERT_JS, _arg=None)

    async def _wait_publish_button_clearing_alerts(self, page: "Page", timeout: float) -> bool:
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            await self._dismiss_blocking_alert(page)
            if await self._has_publish_button(page, 1.0):
                return True
            await asyncio.sleep(0.7)
        return False

    async def _click_button_by_texts(self, page: "Page", timeout: float, *texts: str) -> None:
        """在 timeout 内找首个可见、文本前缀命中 texts 之一的按钮并合成 click(best-effort)。"""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            res = await bk.eval_script(page, None, default="", _func=_CLICK_BTN_BY_TEXTS_JS, _arg=list(texts))
            if res:
                return
            await asyncio.sleep(0.4)

    async def _click_publish_and_extract(
        self, page: "Page", article: Article, on_step: "OnStep | None" = None
    ) -> tuple[str, str, bool, str]:
        """点发布(网易号两步:发布→发文前检测面板→再点发布)→ 检测成功/被拒 → 抓原文链接。

        返回 (公开直链, 登录态预览链, 是否审核中)。
        """
        # 网络瞬断/校验弹窗会盖住发布按钮;先尽力关掉再找。
        if not await self._wait_publish_button_clearing_alerts(page, 20.0):
            raise PlatformDownError("发布按钮未出现(可能网络弹窗或校验挡住,见截图)")
        await self._dismiss_tour(page)
        # A stale toast or success dialog from a previous action cannot prove
        # acceptance of this submit. Fail before any final click in that case.
        old_href = await bk.eval_script(page, None, default="", _func=_SUCCESS_MODAL_JS, _arg=None)
        old_success = await bk.eval_script(page, None, default="", _func=_SCOPED_SUCCESS_UI_JS, _arg=None)
        if old_href or old_success:
            raise PlatformDownError("发布前已有成功提示，无法归属本次提交")
        editor_url = getattr(page, "url", "") or ""
        if await bk.eval_script(page, None, default=False, _func=_SCOPED_SUBMIT_ERROR_JS, _arg=None):
            raise PlatformDownError("发布前已有平台错误提示")
        # ⭐单发安全闸(铁律:发布绝不可重发):订阅提交 API,一旦见到提交即**绝不再点发布**。网易号是两步式
        # (首点「发布」弹「发文前检测/添加视频」建议、非提交;次点「发布」才真提交),但若波动致首点已提交,
        # 第二点会重发——故第二点严格 gate 在「未见提交 且 仍在编辑页」。确认类弹窗(确认发布/继续发布)只点一次。
        submitted = {"hit": False}
        submit_failure = {"hit": False}
        submit_requests: set[object] = set()
        settled_requests: set[object] = set()
        completed_requests: set[object] = set()
        final_click_armed = False

        def _watch_submit_request(req):
            if final_click_armed and _is_final_submit_request(req):
                submitted["hit"] = True
                submit_requests.add(req)

        def _watch_submit(resp):
            try:
                req = resp.request
            except Exception:  # noqa: BLE001
                return
            if req in submit_requests:
                settled_requests.add(req)
                try:
                    submit_failure["hit"] |= int(resp.status) >= 400
                except Exception:  # noqa: BLE001
                    pass

        def _watch_submit_finished(req):
            if req in submit_requests:
                completed_requests.add(req)

        async def may_click_second_phase() -> bool:
            if (submitted["hit"] or submit_failure["hit"] or
                    not _is_article_editor_route(getattr(page, "url", "") or "")):
                return False
            has_error = await bk.eval_script(
                page, None, default=None, _func=_SCOPED_SUBMIT_ERROR_JS, _arg=None
            )
            if (submitted["hit"] or submit_failure["hit"] or
                    not _is_article_editor_route(getattr(page, "url", "") or "")):
                return False
            return has_error is False

        page.on("request", _watch_submit_request)
        page.on("response", _watch_submit)
        page.on("requestfinished", _watch_submit_finished)
        first_click_uncertain = False
        second_click_uncertain = False
        try:
            # 页面版本可能把首点从“打开检测面板”改为直接提交，因此任何主发布点击前都必须
            # 先持久化检查点。若确为两阶段，第二阶段只作为一次 continuation 点击。
            if on_step is None:
                raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
            await on_step("提交网易号发布流程", SUBMIT_STATE_FINAL_STARTED)
            final_click_armed = True
            bk.note_final_publish_click(page)
            second_deadline = 0.0
            if not await self._click_publish_button(page):
                # The click can have reached React before navigation destroyed
                # its context.  Observe passively and never try another click.
                first_click_uncertain = True
            else:
                bk.note_final_publish_click_completed(page)
                second_deadline = time.monotonic() + _SECOND_PHASE_WAIT_SECONDS
                await asyncio.sleep(1.0)
            if not first_click_uncertain and await may_click_second_phase():
                second_phase_state = "no_panel"
                marked = False
                for _ in range(_SECOND_PHASE_MAX_POLLS):
                    if time.monotonic() >= second_deadline:
                        break
                    if not await may_click_second_phase():
                        break
                    await self._dismiss_blocking_alert(page)
                    probe = await bk.eval_script(
                        page,
                        None,
                        default="no_panel",
                        _arg=None,
                        _func=_MARK_SECOND_PHASE_PUBLISH_JS,
                    )
                    if probe in (True, "marked"):
                        bk.require_publish_confirmation()
                        if time.monotonic() >= second_deadline:
                            break
                        marked = True
                        second_phase_state = "marked"
                        break
                    if isinstance(probe, str) and probe in {
                        "validation_blocked",
                        "button_ambiguous",
                        "panel_no_button",
                        "no_panel",
                    }:
                        second_phase_state = probe
                    else:
                        second_phase_state = "no_panel"
                    if second_phase_state != "no_panel":
                        bk.require_publish_confirmation()
                    if second_phase_state in {"validation_blocked", "button_ambiguous"}:
                        break
                    remaining = second_deadline - time.monotonic()
                    if remaining <= 0:
                        break
                    await asyncio.sleep(min(_SECOND_PHASE_POLL_INTERVAL_SECONDS, remaining))
                if await may_click_second_phase():
                    if not marked or time.monotonic() >= second_deadline:
                        bk.require_publish_confirmation()
                        substage_map = {
                            "validation_blocked": "netease_second_phase_validation_blocked",
                            "button_ambiguous": "netease_second_phase_button_ambiguous",
                            "panel_no_button": "netease_second_phase_panel_no_button",
                        }
                        bk.mark_failure_substage(
                            substage_map.get(second_phase_state, "netease_second_phase_no_panel")
                        )
                        raise UnknownError("网易号首点后未出现可确认的二阶段按钮，禁止再次点击")
                    await on_step("确认网易号二阶段最终发布", "final_submit_continuation")
                    if await may_click_second_phase() and time.monotonic() < second_deadline:
                        bk.note_final_publish_click(page)
                        try:
                            await page.locator('[data-geo-final-pub="1"]').first.click(force=True, timeout=6000)
                            bk.note_final_publish_click_completed(page)
                        except Exception:  # noqa: BLE001 点击送达不可证明，禁止再次点击
                            second_click_uncertain = True
                            _log.warning(
                                "网易号确认点击结果不明",
                                extra={"fields": {
                                    "platform": CODE,
                                    "strategy": "netease_confirmation_click_uncertain",
                                }},
                            )
                        await asyncio.sleep(1.0)
                        # 二阶段点击后只等网络结果，不再进行第三次确认或点击。
            # 首点即使因导航导致返回值不确定，也只读观察同样的 90 秒；
            # 不重新点击发布或扩大二阶段确认的点击窗口。
            loop = asyncio.get_event_loop()
            deadline = loop.time() + (
                _UNCERTAIN_CLICK_OBSERVE_SECONDS
                if first_click_uncertain or second_click_uncertain else 90.0
            )
            while True:
                if loop.time() >= deadline:
                    if first_click_uncertain:
                        raise UnknownError("网易号首个发布点击结果无法确认，禁止再次点击")
                    if second_click_uncertain:
                        raise UnknownError("网易号确认发布点击结果无法确认，禁止再次点击")
                    raise UnknownError("点发布后未检测到成功信号(可能仍在处理)")
                if submit_failure["hit"]:
                    raise UnknownError("网易号本次发布请求返回错误，结果待核验且禁止重试")
                if await bk.eval_script(page, None, default=False, _func=_SCOPED_SUBMIT_ERROR_JS, _arg=None):
                    raise ContentRejectedError("网易号本次提交出现平台错误提示")
                await self._dismiss_blocking_alert(page)  # 关发布过程中冒出的网络瞬断 alert
                # 兜底成功弹窗(假编辑器 + 部分真站):.publish-success-modal a.view-article。
                href = await bk.eval_script(page, None, default="", _func=_SUCCESS_MODAL_JS, _arg=None)
                if isinstance(href, str) and href:
                    return (href, "", False, "scoped_success_ui")
                # 中途撞验证码(发布触发风控)→ Captcha,绝不模拟拖拽。
                kind, detail = await self._classify_gate(page)
                if kind == "captcha":
                    raise CaptchaError(f"发布触发验证码(网易盾 {detail})")
                if kind == "login":
                    raise LoginRequiredError("网易号最终提交后登录态失效")
                if kind == "banned":
                    raise AccountBannedError("网易号最终提交后账号受限")
                if kind == "not_registered":
                    raise PlatformDownError("网易号最终提交后未进入已入驻后台")
                # A new scoped success UI or an editor-to-management transition is
                # evidence only for this final action; old list rows are not read.
                success = await bk.eval_script(
                    page, None, default="", _func=_SCOPED_SUCCESS_UI_JS, _arg=None
                )
                if success:
                    return ("", "", "审核" in success, "scoped_success_ui")
                if (len(submit_requests) == 1 and submit_requests <= settled_requests and
                        submit_requests <= completed_requests and
                        await self._post_submit_content_list(page, editor_url)):
                    if submit_failure["hit"]:
                        raise UnknownError("网易号本次发布请求返回错误，结果待核验且禁止重试")
                    return ("", "", False, "post_submit_content_list")
                # These broad editor-page checks must not scan old list cards after
                # a successful navigation; scoped errors above still veto success.
                if await bk.has_element(page, "regex", "*", "选择封面图|该模式封面图|请选择封面|正文中至少上传一张图片", 0.0):
                    raise ContentRejectedError("发布被校验挡住(封面/正文配图不合规)")
                if await bk.has_element(page, "regex", "*", r"今日.{0,6}0\s*篇|内容质量不足|存在违规|不能发布|发布失败|含有敏感", 0.0):
                    raise ContentRejectedError("平台拒绝发布(配额/质量/违规)")
                await asyncio.sleep(1.0)
        finally:
            try:
                page.remove_listener("request", _watch_submit_request)
            except Exception:  # noqa: BLE001
                pass
            try:
                page.remove_listener("response", _watch_submit)
            except Exception:  # noqa: BLE001
                pass
            try:
                page.remove_listener("requestfinished", _watch_submit_finished)
            except Exception:  # noqa: BLE001
                pass

    async def _post_submit_content_list(self, page: "Page", editor_url: str) -> bool:
        try:
            before = urlsplit(editor_url or "")
        except ValueError:
            return False
        if (before.hostname != "mp.163.com" or
                before.path != "/subscribe_v4/index.html" or
                before.fragment.split("?", 1)[0] != "/article-publish"):
            return False
        if not _is_content_list_route(getattr(page, "url", "") or ""):
            return False
        return bool(await bk.eval_script(
            page, None, default=False, _func=_CONTENT_LIST_READY_JS, _arg=None
        ))

    async def _extract_article_url(self, page: "Page", title_hint: str) -> tuple[str, str, bool]:
        """Deprecated: management/history pages are never submit evidence."""
        del page, title_hint
        return ("", "", False)
        """Legacy unreachable implementation kept for patch compatibility."""
        """发布成功后到内容管理页取刚发文章链接(hint-card-first:先按标题定位卡片再取 docId)。

        返回 (公开直链, 登录态预览链, 是否审核中)。审核中时预览链非空(账号登录浏览器可立即查看),
        公开直链审核通过后生效;已通过时预览链为空、公开直链可直接打开。抓不到返回 ("","",False)。
        """
        try:
            await page.goto(self.content_url, wait_until="commit", timeout=20000)
        except Exception:  # noqa: BLE001
            return ("", "", False)
        try:
            await page.wait_for_load_state("load", timeout=20000)
        except Exception:  # noqa: BLE001
            pass
        await self._wait_spa_rendered(page, 8.0)

        loop = asyncio.get_event_loop()
        deadline = loop.time() + 45.0
        reloads = 0
        last_reload = loop.time()
        while loop.time() < deadline:
            await self._dismiss_blocking_alert(page)  # 关「网络未连接」拦截弹窗,否则列表恒空
            s = await bk.eval_script(page, None, default="", _func=_EXTRACT_ARTICLE_JS, _arg=title_hint)
            if isinstance(s, str) and s:
                if s.startswith("rev:"):
                    doc_id = s[4:]
                    if doc_id:
                        # 审核中:公开直链(通过后生效)+ 登录态预览链(账号登录的浏览器可立即查看)。
                        return (
                            netease_public_url(doc_id),
                            SPA_BASE + "#/layout/article-preview?articleId=" + doc_id,
                            True,
                        )
                elif s.startswith("pub:"):
                    doc_id = s[4:]
                    if doc_id:
                        return (netease_public_url(doc_id), "", False)  # 已通过:公开直链可直接打开
            # 列表空(多因网络弹窗致数据没拉到)→ 重载内容页重试后端查询(最多 3 次)。
            if reloads < 3 and (loop.time() - last_reload) > 8.0:
                try:
                    await page.goto(self.content_url, wait_until="commit", timeout=15000)
                    try:
                        await page.wait_for_load_state("load", timeout=15000)
                    except Exception:  # noqa: BLE001
                        pass
                    await self._dismiss_blocking_alert(page)
                    await self._wait_spa_rendered(page, 6.0)
                except Exception:  # noqa: BLE001
                    pass
                reloads += 1
                last_reload = loop.time()
            await asyncio.sleep(1.0)
        return ("", "", False)


# ── 纯逻辑辅助(单测覆盖,无浏览器依赖)──────────────────────────────────────

HTML_IMG_TAG_RE = re.compile(r"(?i)<img\b[^>]*>")
IMG_SRC_RE = re.compile(r'(?i)\bsrc\s*=\s*"([^"]*)"')
MD_IMG_RE = re.compile(r"!\[[^\]]*\]\(([^)\s]+)")


def _now_iso() -> str:
    return datetime.now(timezone.utc).isoformat()


_HEADING_HTML_RE = re.compile(r"(?is)<h([1-6])(?:\s[^>]*)?>(.*?)</h\1\s*>")


def _netease_compatible_html(html: str) -> str:
    """将网易号 Draft.js 不稳定的 heading block 明确降级为加粗段落。

    其余富文本标签保持不变，尤其不得拍平列表、引用或行内加粗。
    """
    return _HEADING_HTML_RE.sub(lambda m: "<p><strong>" + m.group(2) + "</strong></p>", html or "")


def netease_public_url(doc_id: str) -> str:
    """由 docId 拼网易号公开直链(审核通过后生效)。"""
    return "https://www.163.com/dy/article/" + doc_id + ".html"


def body_image_srcs(md: str) -> list[str]:
    """按出现顺序返回正文 markdown 里的图片 src(供逐张定位本地文件)。"""
    return [m.group(1) for m in MD_IMG_RE.finditer(md) if m.group(1)]


def resolve_inline_local(src: str, inline: dict[str, str]) -> str:
    """把正文里的 img src 映射到本地文件:先精确匹配 inline_images 的 key,再按文件名匹配。"""
    if src in inline:
        return inline[src]
    want = base_name(src)
    if not want:
        return ""
    for k, lp in inline.items():
        if base_name(k) == want:
            return lp
    return ""


def base_name(u: str) -> str:
    for i, ch in enumerate(u):
        if ch in "?#":
            u = u[:i]
            break
    idx = max(u.rfind("/"), u.rfind("\\"))
    if idx >= 0:
        u = u[idx + 1:]
    return u


def mime_from_ext(path: str) -> str:
    ext = PurePath(path).suffix.lower()
    return {
        ".png": "image/png",
        ".gif": "image/gif",
        ".webp": "image/webp",
    }.get(ext, "image/jpeg")


def escape_html(s: str) -> str:
    """极简转义,防正文纯文本里的 < & " 破坏 insertHTML 字符串(对齐 Go escapeHTML)。"""
    return (
        s.replace("&", "&amp;")
        .replace("<", "&lt;")
        .replace(">", "&gt;")
        .replace('"', "&quot;")
        .replace("'", "&#39;")
    )


def truncate(s: str, n: int) -> str:
    """截断字符串(诊断信息用)。"""
    if len(s) <= n:
        return s
    return s[:n] + "…"


async def _async_sub(pattern: re.Pattern, repl, text: str) -> str:
    """re.sub 的 async 版:逐个匹配调用 async repl(返回替换串),拼回字符串(每张图要 await 上传)。"""
    out: list[str] = []
    last = 0
    for m in pattern.finditer(text):
        out.append(text[last:m.start()])
        out.append(await repl(m))
        last = m.end()
    out.append(text[last:])
    return "".join(out)


# ── 内置 markdown→HTML 渲染器(GFM 子集)─────────────────────────────────────
#
# 与 Go 的不可避免差异:Go 用 goldmark(GFM 全特性)服务端渲染;本环境无 markdown 依赖
# (import 安全铁律,requirements 无 markdown/mistune),故内置覆盖发文所需的最小子集:
# ATX 标题 / 加粗 / 斜体 / 行内代码 / 围栏代码块 / 有序/无序列表 / 引用 / 水平线 / 图片 / 链接 /
# 段落,并 HTML 转义裸文本。不支持的 GFM 高级特性(表格、任务列表、嵌套列表、脚注等)会退化为
# 段落文本——发文场景文章正文极少用到,真站若需再扩展。

_INLINE_CODE_RE = re.compile(r"`([^`]+)`")
_INLINE_IMG_RE = re.compile(r"!\[([^\]]*)\]\(([^)\s]+)(?:\s+[^)]*)?\)")
_INLINE_LINK_RE = re.compile(r"\[([^\]]+)\]\(([^)\s]+)(?:\s+[^)]*)?\)")
_INLINE_BOLD_STAR_RE = re.compile(r"\*\*([^*]+)\*\*")
_INLINE_BOLD_US_RE = re.compile(r"__([^_]+)__")
_INLINE_ITALIC_STAR_RE = re.compile(r"\*([^*]+)\*")
_INLINE_ITALIC_US_RE = re.compile(r"(?<!\w)_([^_]+)_(?!\w)")
_PLACEHOLDER_RE = re.compile(r"\x00(\d+)\x00")
_HR_RE = re.compile(r"^(?:\*\s*){3,}$|^(?:-\s*){3,}$|^(?:_\s*){3,}$")
_HEADING_RE = re.compile(r"^(#{1,6})\s+(.*)$")
_ULIST_RE = re.compile(r"^[-*+]\s+")
_OLIST_RE = re.compile(r"^\d+\.\s+")


def _inline_md(text: str) -> str:
    """行内 markdown → HTML:先整体 HTML 转义裸文本,再处理 图片/链接/代码(占位避免二次格式化)/加粗/斜体。"""
    text = escape_html(text)
    stash: list[str] = []

    def _stash(html: str) -> str:
        stash.append(html)
        return f"\x00{len(stash) - 1}\x00"

    text = _INLINE_IMG_RE.sub(lambda m: _stash(f'<img src="{m.group(2)}" alt="{m.group(1)}">'), text)
    text = _INLINE_LINK_RE.sub(lambda m: _stash(f'<a href="{m.group(2)}">{m.group(1)}</a>'), text)
    text = _INLINE_CODE_RE.sub(lambda m: _stash(f"<code>{m.group(1)}</code>"), text)
    text = _INLINE_BOLD_STAR_RE.sub(r"<strong>\1</strong>", text)
    text = _INLINE_BOLD_US_RE.sub(r"<strong>\1</strong>", text)
    text = _INLINE_ITALIC_STAR_RE.sub(r"<em>\1</em>", text)
    text = _INLINE_ITALIC_US_RE.sub(r"<em>\1</em>", text)
    text = _PLACEHOLDER_RE.sub(lambda m: stash[int(m.group(1))], text)
    return text


def render_markdown_to_html(md: str) -> str:
    """把 GFM markdown 子集渲染成干净 HTML(空串/全空白返回空串)。见上方差异说明。"""
    if not md or not md.strip():
        return ""
    lines = md.replace("\r\n", "\n").replace("\r", "\n").split("\n")
    out: list[str] = []
    para: list[str] = []
    n = len(lines)
    i = 0

    def flush_para() -> None:
        if para:
            text = " ".join(p.strip() for p in para).strip()
            if text:
                out.append("<p>" + _inline_md(text) + "</p>")
            para.clear()

    while i < n:
        line = lines[i]
        stripped = line.strip()

        # 围栏代码块。
        if stripped.startswith("```"):
            flush_para()
            i += 1
            code: list[str] = []
            while i < n and not lines[i].strip().startswith("```"):
                code.append(lines[i])
                i += 1
            i += 1  # 跳过收尾围栏
            out.append("<pre><code>" + escape_html("\n".join(code)) + "</code></pre>")
            continue

        if not stripped:
            flush_para()
            i += 1
            continue

        m = _HEADING_RE.match(stripped)
        if m:
            flush_para()
            level = len(m.group(1))
            out.append(f"<h{level}>" + _inline_md(m.group(2).strip()) + f"</h{level}>")
            i += 1
            continue

        if _HR_RE.match(stripped):
            flush_para()
            out.append("<hr>")
            i += 1
            continue

        if stripped.startswith(">"):
            flush_para()
            quote: list[str] = []
            while i < n and lines[i].strip().startswith(">"):
                quote.append(re.sub(r"^\s*>\s?", "", lines[i]))
                i += 1
            out.append("<blockquote>" + render_markdown_to_html("\n".join(quote)) + "</blockquote>")
            continue

        if _ULIST_RE.match(stripped):
            flush_para()
            items: list[str] = []
            while i < n and _ULIST_RE.match(lines[i].strip()):
                items.append(_ULIST_RE.sub("", lines[i].strip()))
                i += 1
            out.append("<ul>" + "".join("<li>" + _inline_md(it) + "</li>" for it in items) + "</ul>")
            continue

        if _OLIST_RE.match(stripped):
            flush_para()
            oitems: list[str] = []
            while i < n and _OLIST_RE.match(lines[i].strip()):
                oitems.append(_OLIST_RE.sub("", lines[i].strip()))
                i += 1
            out.append("<ol>" + "".join("<li>" + _inline_md(it) + "</li>" for it in oitems) + "</ol>")
            continue

        para.append(line)
        i += 1

    flush_para()
    return "".join(out)


def _new() -> NeteasePublisher:
    return NeteasePublisher()


# 模块底部自注册(被 registry.autodiscover() import 时触发)。
registry.register(CODE, _new)
