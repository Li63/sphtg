"""知乎专栏(zhuanlan.zhihu.com)自媒体浏览器发文 publisher(逐字节移植自 Go
internal/domain/platform/zhihu/publisher.go)。

编辑器形态(与百家号/CSDN/头条差异很大,务必先理解):
  - 后台:zhuanlan.zhihu.com/write(SPA;登录态强信号 = cookie 里的 z_c0)。
  - 标题:原生 textarea.Input(placeholder「请输入标题（最多 100 个字）」),≤100 字硬限。
  - 正文:**Draft.js**(.public-DraftEditor-content)。命门:Draft.js 的内容在 EditorState
    model 里,直接改 DOM innerHTML 不认。必须走 Draft.js 自己的 paste pipeline:默认用
    「合成 paste(text/html)」把渲染好的 HTML 喂进去(editOnPaste → convertFromHTML → 真
    h2/strong/ul 块,不漏 ## / **)。BodyMode="plain" 时退化为真键盘 insert_text 纯文本。
  - 插图:正文工具栏 [aria-label="图片"] → 知乎页内 JS 建隐藏 input[type=file] 并 click()
    → 我们直接对该隐藏 input set_input_files(CDP DOM.setFileInputFiles,绕系统文件框;并预先
    把 HTMLInputElement.prototype.click 对 file 类型置空防有头弹原生框卡死)。知乎页内自己算
    md5 → OSS 签名 → PUT 到 zhimg CDN → Draft.js 插 <figure><img>;我们**轮询编辑器里新出现
    的 figure 且 img.src 已是 http(zhimg CDN)**判完成(读 DOM 不嗅 CDP 网络包),失败整段跳过,
    绝不在正文留 ![]() 字面。
  - 封面:直接对常驻隐藏 input.UploadPicture-input set_input_files(不点 tile/不弹系统框/不裁剪/
    不污染正文);EnableCover 默认 true,受 `enable_cover && cover_local_path!=""` 双门禁,失败只记不挡发布。
  - 发布:button.Button--primary 文案「发布」(初始 disabled,填完启用);命门 ① 按钮文案带零宽空格
    前缀必须 charCodeAt 归一,否则 startsWith('发布') 全落空;② 底部栏同时有「发布设置」toggle 与
    「发布」主按钮,必须严格等于「发布」并优先 Button--primary;点之前先 remove .Modal-backdrop
    (透明遮罩拦 pointer),**别碰 .Modal-wrapper**(二次确认弹窗也用它);成功 = 跳转 /p/<id>。
  - settleBeforePublish 防丢图:知乎发的是「最近一次自动保存的草稿」,fillBody 上传完最后一张图
    立刻点发布,文末图的 Draft.js entity 可能还没 autosave 进草稿 → 服务端丢图(实测 3 张存 2 张)。

风控:z_c0 缺失 = LoginRequired;跳 signin = LoginRequired;captcha 三重信号(URL/text/DOM)=
Captcha(**绝不模拟拖拽滑块**);封禁文案 = AccountBanned。

注:cookies/UA/指纹已由常驻池在 context 级注入,localStorage/sessionStorage 由 api/publish 注入,
本 publisher **不重复注入** cookie/指纹,直接驱动页面。
"""

from __future__ import annotations

import asyncio
from collections import Counter
from dataclasses import dataclass, field, replace
from functools import lru_cache
from html.parser import HTMLParser
import re
from datetime import datetime, timezone
from typing import TYPE_CHECKING
from urllib.parse import urlsplit, urlunsplit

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
from ..publish_evidence import stable_success_evidence
from ..schemas import Account, Article, PublishOpts, PublishResult
from ..zhihu_subject import hash_zhihu_subject, read_zhihu_subject
from . import browserkit as bk
from . import formkit as fk
from . import registry
from .base import OnStep, Publisher
from .healthcheck import check_authenticated_shell
from .mdrender import render_markdown_to_html
from .zhihu_plaintext import normalize_zhihu_visible_text, render_zhihu_plain_text

if TYPE_CHECKING:
    from playwright.async_api import Page

_log = get_logger("publishers.zhihu")
_NATIVE_CLIPBOARD_LOCK = asyncio.Lock()
_SELECTOR_PROBE_BUDGET_S = 4.0
_SELECTOR_PROBE_CALL_TIMEOUT_S = 1.0
_SELECTOR_PROBE_MAX_FRAMES = 4
_CANDIDATE_FINAL_PUBLISH_TIMEOUT_S = 15.0

CODE = "zhihu"
DESKTOP_EDITOR_RULE = {
    "hosts": ("zhuanlan.zhihu.com",),
    "paths": ("/write",),
    "title": ("textarea.Input[placeholder*='标题']",),
    "body": (".public-DraftEditor-content",),
    "final": ("button.Button--primary",),
    "final_labels": ("发布",),
    "blocked_final_labels": ("确认发布", "确定发布"),
    "blocked_final": ("button:has-text('确认发布')", "button:has-text('确定发布')"),
}

# 默认线上 URL(测试可通过实例字段覆盖指向本地假编辑器)。
_DEFAULT_WRITE_URL = "https://zhuanlan.zhihu.com/write"
_DEFAULT_HOME_URL = "https://www.zhihu.com/"
# 文章公开链接前缀:发布成功后跳转 zhuanlan.zhihu.com/p/<id>。
_ARTICLE_URL_PREFIX = "https://zhuanlan.zhihu.com/p/"

_ZHIHU_PUBLIC_ARTICLE_SELECTOR = "article:visible"
_ZHIHU_PUBLIC_TITLE_SELECTOR = "h1.Post-Title:visible"
_ZHIHU_BLOCKED_ARTICLE_SELECTOR = (
    ".SignFlow:visible, [class*='SignFlow']:visible, "
    "form[action*='/signin']:visible, "
    "[class*='Captcha']:visible, [class*='captcha']:visible, "
    ".SecuritySlider:visible, [class*='SecurityCheck']:visible, "
    ".ErrorPage:visible, [class*='ErrorPage']:visible, "
    "[class*='NotFound']:visible"
)


def _article_id_from_url(url: str) -> str:
    """Accept only a public Zhihu article route as a final receipt."""
    try:
        parsed = urlsplit(url or "")
        if parsed.scheme != "https" or parsed.hostname != "zhuanlan.zhihu.com":
            return ""
        match = re.fullmatch(r"/p/(\d+)/?", parsed.path)
        return match.group(1) if match else ""
    except ValueError:
        return ""


def _post_submit_route_category(url: str) -> str:
    """Fixed diagnostic only; no verified Zhihu content-list route is known."""
    try:
        parsed = urlsplit(url or "")
        if parsed.hostname not in {"zhuanlan.zhihu.com", "www.zhihu.com"}:
            return "other"
        if re.fullmatch(r"/p/\d+/?", parsed.path):
            return "article"
        if parsed.path == "/write":
            return "editor"
        if parsed.path.startswith(("/signin", "/login")):
            return "login"
        return "other"
    except ValueError:
        return "probe_error"

_SCOPED_SUCCESS_UI_JS = r"""() => {
    const visible = el => el && el.getClientRects().length > 0;
    const selectors = '[role="alert"],[role="status"],.Toast,.Notification,.Modal-success';
    for (const el of document.querySelectorAll(selectors)) {
        if (!visible(el)) continue;
        const text = (el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim();
        if (text.length <= 80 && /^(发布成功|发表成功|提交成功|已提交审核|正在审核中)(?:[！!。.]|\s|$)/.test(text)) return text;
    }
    return '';
}"""

# 标题硬限(知乎:最多 100 个字)。
_TITLE_MAX_LEN = 100

# BodyMode 正文灌入方式。
_BODY_MODE_PASTE = "paste"  # 默认:合成 paste(text/html) 喂 Draft.js
_BODY_MODE_PLAIN = "plain"  # 退化:真键盘 insert_text 纯文本


def _configured_url(current: str, route: str) -> str:
    base = urlsplit(current)
    configured = urlsplit(route)
    return urlunsplit((base.scheme, base.netloc, configured.path, configured.query, ""))

_BODY_EDITOR_SELECTOR = ".public-DraftEditor-content"
_BODY_EDITOR_SELECTORS = (_BODY_EDITOR_SELECTOR,)
_BODY_EDITOR_MARKER = "data-geo-zhihu-body"
_MARKED_BODY_SELECTOR = f'[{_BODY_EDITOR_MARKER}="1"]'
_BODY_EMPTY_STATE_JS = r"""sel => {
    const matches=document.querySelectorAll(sel);
    if (matches.length!==1) return 'probe_error';
    const e=matches[0];
    if (!e.isConnected || !e.isContentEditable) return 'probe_error';
    const text=String(e.textContent||'').replace(/[\s\u200b\u200c\u200d\ufeff]/g,'');
    if (text || e.querySelector('img,figure,video,iframe,table')) return 'nonempty';
    // Draft.js renders a new, unstyled empty block with exactly one placeholder
    // <br data-text=true>. Zero visible text alone cannot prove a draft empty:
    // atomic blocks and custom embeds can also have no text. The outer block
    // may carry presentation classes, so its className is not an empty gate.
    if (e.children.length!==1) return 'nonempty';
    const contents=e.firstElementChild;
    if (contents.tagName!=='DIV' || contents.getAttribute('data-contents')!=='true'
        || contents.children.length!==1) return 'nonempty';
    const block=contents.firstElementChild;
    if (block.tagName!=='DIV' || block.getAttribute('data-block')!=='true'
        || !block.getAttribute('data-editor')
        || !block.getAttribute('data-offset-key') || block.children.length!==1)
        return 'nonempty';
    const wrapper=block.firstElementChild;
    if (wrapper.tagName!=='DIV'
        || !wrapper.classList.contains('public-DraftStyleDefault-block')
        || !wrapper.getAttribute('data-offset-key') || wrapper.children.length!==1)
        return 'nonempty';
    const span=wrapper.firstElementChild;
    if (span.tagName!=='SPAN' || !span.getAttribute('data-offset-key')
        || span.children.length!==1) return 'nonempty';
    const placeholder=span.firstElementChild;
    return placeholder.tagName==='BR' && placeholder.getAttribute('data-text')==='true'
        ? 'empty' : 'nonempty';
}"""
_CANDIDATE_COVER_PREVIEW_JS = """imgs => imgs.filter(i => i.complete && i.naturalWidth > 0)
    .map(i => i.currentSrc || i.src || '')
    .filter(s => { try { const u = new URL(s); return u.protocol === 'https:' &&
        (u.hostname === 'zhimg.com' || u.hostname.endsWith('.zhimg.com')); }
        catch (_) { return false; } })"""
_CANDIDATE_COVER_PRESENT_JS = """imgs => imgs.map(i => i.currentSrc || i.src || '')
    .filter(s => { try { const u = new URL(s); return u.protocol === 'https:' &&
        (u.hostname === 'zhimg.com' || u.hostname.endsWith('.zhimg.com')); }
        catch (_) { return false; } })"""
_CANDIDATE_COVER_PLACEHOLDER_JS = """imgs => imgs.filter(i => {
    try {
        const u = new URL(i.currentSrc || i.src || '');
        return (u.protocol === 'https:' || u.protocol === 'http:') &&
            !!u.hostname && u.hostname !== 'zhimg.com' &&
            !u.hostname.endsWith('.zhimg.com');
    } catch (_) { return false; }
}).length"""
_CANDIDATE_COVER_PROBE_START_JS = """() => {
    const key = '__geoZhihuCoverProbe';
    if (window[key]) return false;
    const counts = {input: 0, change: 0};
    const note = event => {
        const inputs = document.querySelectorAll('input.UploadPicture-input');
        if (inputs.length !== 1 || event.target !== inputs[0]) return;
        if (event.type === 'input') counts.input = Math.min(9, counts.input + 1);
        if (event.type === 'change') counts.change = Math.min(9, counts.change + 1);
    };
    document.addEventListener('input', note, true);
    document.addEventListener('change', note, true);
    const inputs = document.querySelectorAll('input.UploadPicture-input');
    window[key] = {counts, note, input: inputs.length === 1 ? inputs[0] : null};
    return true;
}"""
_CANDIDATE_COVER_PROBE_FINISH_JS = """() => {
    const key = '__geoZhihuCoverProbe';
    const probe = window[key];
    if (probe) {
        document.removeEventListener('input', probe.note, true);
        document.removeEventListener('change', probe.note, true);
        delete window[key];
    }
    const inputs = document.querySelectorAll('input.UploadPicture-input');
    let input_after = 'unavailable';
    let input_node = 'unavailable';
    let parent = null;
    if (inputs.length > 1) {
        input_after = 'ambiguous';
        input_node = 'ambiguous';
    } else if (inputs.length === 0) {
        input_after = 'missing';
        input_node = 'missing';
    }
    else {
        const input = inputs[0];
        input_node = probe && probe.input
            ? (input === probe.input ? 'same' : 'replaced') : 'unavailable';
        if (!input.isConnected) input_after = 'disconnected';
        else if (input.files.length === 0) input_after = 'one_zero';
        else if (input.files.length === 1) input_after = 'one_one';
        else input_after = 'one_many';
        const owner = input.closest('label.UploadPicture-wrapper');
        parent = owner && owner.parentElement;
    }
    const isZhimg = img => {
        try {
            const url = new URL(img.currentSrc || img.src || '');
            return url.protocol === 'https:' &&
                (url.hostname === 'zhimg.com' || url.hostname.endsWith('.zhimg.com'));
        } catch (_) { return false; }
    };
    const bucket = images => {
        const matches = images.filter(isZhimg);
        if (!matches.length) return 'none';
        if (matches.length > 1) return 'multiple';
        return matches[0].complete && matches[0].naturalWidth > 0
            ? 'one_loaded' : 'one_unloaded';
    };
    const global = [...document.querySelectorAll('img')].filter(img =>
        !img.closest('.public-DraftEditor-content') &&
        !img.closest('[class*="Avatar"],[class*="avatar"],header'));
    return {
        probe_present: !!probe,
        input_events: probe ? probe.counts.input : 0,
        change_events: probe ? probe.counts.change : 0,
        input_after,
        input_node,
        parent_preview: parent ? bucket([...parent.querySelectorAll('img')]) : 'unavailable',
        global_non_avatar_preview: bucket(global),
    };
}"""

_CANDIDATE_COVER_PROBE_HOSTS = ("zhihu", "zhimg", "other")
_CANDIDATE_COVER_PROBE_STATUSES = (
    "2xx", "3xx", "4xx", "5xx", "other", "interrupted", "timeout",
)
_CANDIDATE_COVER_PROBE_INPUT_STATES = {
    "unavailable", "ambiguous", "missing", "disconnected",
    "one_zero", "one_one", "one_many",
}
_CANDIDATE_COVER_PROBE_PREVIEW_STATES = {
    "unavailable", "none", "one_loaded", "one_unloaded", "multiple",
}
_CANDIDATE_COVER_PROBE_NODE_STATES = {
    "unavailable", "same", "replaced", "missing", "ambiguous",
}


class _CandidateCoverProbe:
    """Ephemeral local-only cover telemetry with a fixed, bounded output."""

    def __init__(self, page: "Page") -> None:
        self.page = page
        self.pending: dict[int, tuple[str, str]] = {}
        self.outcomes = {
            f"{host}_{status}": 0
            for host in _CANDIDATE_COVER_PROBE_HOSTS
            for status in _CANDIDATE_COVER_PROBE_STATUSES
        }
        self.listeners: list[tuple[str, object]] = []
        self.dom_armed = False
        self.network_armed = False

    @staticmethod
    def _host_class(url: str) -> str:
        try:
            host = (urlsplit(url).hostname or "").lower()
        except ValueError:
            return "other"
        if host == "zhihu.com" or host.endswith(".zhihu.com"):
            return "zhihu"
        if host == "zhimg.com" or host.endswith(".zhimg.com"):
            return "zhimg"
        return "other"

    def _increment(self, key: str) -> None:
        self.outcomes[key] = min(9, self.outcomes[key] + 1)

    def _request(self, request) -> None:
        try:
            if request.method not in {"POST", "PUT", "PATCH"}:
                return
            if len(self.pending) >= 30:
                return
            host = self._host_class(request.url)
            self.pending[id(request)] = (host, "other")
        except Exception:  # noqa: BLE001 - diagnostics never change the publish result
            return

    def _response(self, response) -> None:
        try:
            pending = self.pending.get(id(response.request))
            if pending is None:
                return
            status = response.status
            bucket = (
                f"{status // 100}xx"
                if type(status) is int and status // 100 in {2, 3, 4, 5}
                else "other"
            )
            self.pending[id(response.request)] = (pending[0], bucket)
        except Exception:  # noqa: BLE001
            return

    def _request_finished(self, request) -> None:
        try:
            pending = self.pending.pop(id(request), None)
            if pending is not None:
                self._increment(f"{pending[0]}_{pending[1]}")
        except Exception:  # noqa: BLE001 - diagnostics never change the publish result
            return

    def _request_failed(self, request) -> None:
        try:
            pending = self.pending.pop(id(request), None)
            if pending is not None:
                self._increment(f"{pending[0]}_interrupted")
        except Exception:  # noqa: BLE001 - diagnostics never change the publish result
            return

    async def start(self) -> None:
        try:
            self.dom_armed = bool(
                await asyncio.wait_for(
                    self.page.evaluate(_CANDIDATE_COVER_PROBE_START_JS),
                    timeout=2.0,
                )
            )
        except Exception:  # noqa: BLE001
            pass
        for event, handler in (
            ("request", self._request),
            ("response", self._response),
            ("requestfinished", self._request_finished),
            ("requestfailed", self._request_failed),
        ):
            try:
                self.page.on(event, handler)
                self.listeners.append((event, handler))
            except Exception:  # noqa: BLE001
                break
        self.network_armed = len(self.listeners) == 4

    async def finish(self) -> dict:
        for event, handler in self.listeners:
            try:
                self.page.remove_listener(event, handler)
            except Exception:  # noqa: BLE001
                pass
        for host, _status in self.pending.values():
            self._increment(f"{host}_timeout")
        self.pending.clear()
        observed = {}
        try:
            observed = await asyncio.wait_for(
                self.page.evaluate(_CANDIDATE_COVER_PROBE_FINISH_JS),
                timeout=2.0,
            )
        except Exception:  # noqa: BLE001
            pass
        if not isinstance(observed, dict):
            observed = {}
        dom_complete = self.dom_armed and observed.get("probe_present") is True
        def bounded(key: str) -> int:
            value = observed.get(key)
            return min(9, max(0, value)) if type(value) is int else 0
        def fixed(key: str, allowed: set[str]) -> str:
            value = observed.get(key)
            return value if isinstance(value, str) and value in allowed else "unavailable"
        return {
            "capture": (
                "complete" if dom_complete and self.network_armed else
                "partial" if dom_complete or self.network_armed else "unavailable"
            ),
            "input_events": bounded("input_events"),
            "change_events": bounded("change_events"),
            "input_after": fixed("input_after", _CANDIDATE_COVER_PROBE_INPUT_STATES),
            "input_node": fixed("input_node", _CANDIDATE_COVER_PROBE_NODE_STATES),
            "parent_preview": fixed("parent_preview", _CANDIDATE_COVER_PROBE_PREVIEW_STATES),
            "global_non_avatar_preview": fixed(
                "global_non_avatar_preview", _CANDIDATE_COVER_PROBE_PREVIEW_STATES,
            ),
            "candidate_request_outcomes": dict(self.outcomes),
        }

_BODY_EMPTY_REJECTION_JS = r"""sel => {
    const matches=document.querySelectorAll(sel);
    if (matches.length!==1) return 'nonunique';
    const e=matches[0];
    if (!e.isConnected || !e.isContentEditable) return 'unavailable';
    const text=String(e.textContent||'').replace(/[\s\u200b\u200c\u200d\ufeff]/g,'');
    if (text) return 'text';
    if (e.querySelector('img,figure,video,iframe,table')) return 'media';
    if (e.children.length!==1) return 'children';
    const contents=e.firstElementChild;
    if (contents.tagName!=='DIV' || contents.getAttribute('data-contents')!=='true'
        || contents.children.length!==1) return 'contents';
    const block=contents.firstElementChild;
    if (block.tagName!=='DIV' || block.getAttribute('data-block')!=='true')
        return 'block';
    if (!block.getAttribute('data-editor')) return 'data_editor';
    if (!block.getAttribute('data-offset-key')) return 'block_offset';
    if (block.children.length!==1) return 'block_children';
    const wrapper=block.firstElementChild;
    if (wrapper.tagName!=='DIV') return 'wrapper';
    if (!wrapper.classList.contains('public-DraftStyleDefault-block'))
        return 'wrapper_class';
    if (!wrapper.getAttribute('data-offset-key')) return 'wrapper_offset';
    if (wrapper.children.length!==1) return 'wrapper_children';
    const span=wrapper.firstElementChild;
    if (span.tagName!=='SPAN') return 'span';
    if (!span.getAttribute('data-offset-key')) return 'span_offset';
    if (span.children.length!==1) return 'span_children';
    const placeholder=span.firstElementChild;
    return placeholder.tagName==='BR' && placeholder.getAttribute('data-text')==='true'
        ? 'empty' : 'placeholder';
}"""
_BODY_EMPTY_REJECTIONS = frozenset({
    "nonunique", "unavailable", "text", "media", "children", "contents",
    "block", "data_editor", "block_offset", "block_children",
    "wrapper", "wrapper_class", "wrapper_offset", "wrapper_children",
    "span", "span_offset", "span_children", "placeholder", "empty",
})

_BODY_CLEAR_SHAPE_JS = r"""sel => {
    const matches=document.querySelectorAll(sel);
    if (matches.length!==1) return 'probe_error';
    const e=matches[0];
    if (!e.isConnected || !e.isContentEditable) return 'probe_error';
    const contents=e.querySelector(':scope > [data-contents="true"]');
    if (!contents) return 'probe_error';
    const blocks=contents.querySelectorAll('[data-block="true"]');
    if (!blocks.length) return 'probe_error';
    // Report only first block type, whole-editor content class, and block count.
    const tag=blocks[0].tagName;
    const block=/^H[1-6]$/.test(tag) ? 'heading'
        : tag==='DIV' ? 'unstyled'
        : /^(UL|OL|LI)$/.test(tag) ? 'list'
        : tag==='FIGURE' ? 'atomic' : 'other';
    const text=String(e.textContent||'').replace(/[\s\u200b\u200c\u200d\ufeff]/g,'');
    const content=text ? 'text'
        : e.querySelector('img,figure,video,iframe,table,[data-embed]')
            ? 'media' : 'blank';
    return [block,content,blocks.length===1 ? 'single' : 'multi'].join('_');
}"""
_BODY_CLEAR_SHAPE_PATTERN = re.compile(
    r"(?:heading|unstyled|list|atomic|other)_(?:text|media|blank)_(?:single|multi)"
)


def _safe_body_clear_shape(value: object) -> str:
    if isinstance(value, str) and _BODY_CLEAR_SHAPE_PATTERN.fullmatch(value):
        return value
    return "probe_error"


async def _log_failed_draft_clear(editor: fk.DetectedEditor, before: str, phase: str) -> dict[str, str]:
    """Record only bounded DOM categories after a failed clear operation."""
    after = _safe_body_clear_shape(await bk.eval_script(
        editor.root, None, default="probe_error",
        _func=_BODY_CLEAR_SHAPE_JS, _arg=editor.selector,
    ))
    _log.warning(
        "zhihu draft clear failed",
        extra={"fields": {"strategy": f"zhihu_clear_{phase}_{before}_{after}"}},
    )
    diagnostic = {"phase": phase, "before": before, "after": after}
    if phase == "verify":
        rejection = await bk.eval_script(
            editor.root, None, default="probe_error",
            _func=_BODY_EMPTY_REJECTION_JS, _arg=editor.selector,
        )
        if not isinstance(rejection, str) or rejection not in _BODY_EMPTY_REJECTIONS:
            rejection = "probe_error"
        _log.warning(
            "zhihu draft empty probe rejected",
            extra={"fields": {"strategy": f"zhihu_empty_probe_{rejection}"}},
        )
        diagnostic["rejection"] = rejection
    return diagnostic


_BODY_INSPECT_REJECTION_JS = r"""el => {
    if (!el || !el.isConnected) return 'detached';
    const style = getComputedStyle(el);
    const rect = el.getBoundingClientRect();
    if (style.display === 'none' || style.visibility === 'hidden' ||
        style.pointerEvents === 'none' || Number(style.opacity || 1) === 0)
        return 'css_hidden';
    if (rect.width < 100 || rect.height < 8) return 'undersized';
    if (/(^|[-_\s])(disabled|readonly)([-_\s]|$)/i.test(String(el.className || '')))
        return 'disabled_class';
    if (el.parentElement && el.parentElement.closest('[contenteditable="true"]'))
        return 'nested_editable';
    const reject = /(标题|题目|搜索|评论|回复|标签|话题|headline|title|search|comment|reply|tag)/i;
    const attrs = [el.id, el.getAttribute('name'), el.getAttribute('data-testid'),
        el.getAttribute('data-test'), el.getAttribute('data-qa'),
        el.getAttribute('data-cy'), el.getAttribute('data-placeholder'),
        el.getAttribute('placeholder'), el.getAttribute('aria-label')].filter(Boolean).join(' ');
    const ancestor = el.closest('[data-testid],[data-test],[data-qa],[data-cy],[aria-label]');
    const ancestorAttrs = ancestor && ancestor !== el ? [
        ancestor.getAttribute('data-testid'), ancestor.getAttribute('data-test'),
        ancestor.getAttribute('data-qa'), ancestor.getAttribute('data-cy'),
        ancestor.getAttribute('aria-label')].filter(Boolean).join(' ') : '';
    if (reject.test(attrs + ' ' + ancestorAttrs)) return 'rejected_metadata';
    return 'other';
}"""
_BODY_INSPECT_REJECTION_GATES = frozenset({
    "detached", "css_hidden", "undersized", "disabled_class",
    "nested_editable", "rejected_metadata", "other",
})
_VISIBLE_SELECTOR_COUNT_JS = """selector => {
    try {
        return [...document.querySelectorAll(selector)].filter(el => {
            const style = getComputedStyle(el);
            return el.getClientRects().length > 0 &&
                style.visibility !== 'hidden' && style.visibility !== 'collapse';
        }).length;
    } catch (_) { return null; }
}"""


async def _body_resolution_state(frame, frame_index: int, deadline: float) -> tuple[str, int | None]:
    """Recheck the exact resolver gates after failure without reading content."""
    async def bounded(call):
        remaining = deadline - asyncio.get_running_loop().time()
        if remaining <= 0:
            raise asyncio.TimeoutError
        return await asyncio.wait_for(
            call(), timeout=min(remaining, _SELECTOR_PROBE_CALL_TIMEOUT_S),
        )

    try:
        matches = frame.locator(_BODY_EDITOR_SELECTOR)
        if await bounded(matches.count) != 1:
            return "raw_nonunique", None
        candidate = matches.first
        if await bounded(candidate.is_visible) is not True:
            return "playwright_hidden", None
        inspected = await bounded(lambda: candidate.evaluate(
            fk._INSPECT_EDITOR_JS,
            {"tier": "dedicated_compact", "child_frame": frame_index > 0},
        ))
        if not isinstance(inspected, dict) or type(inspected.get("eligible")) is not bool:
            return "probe_error", None
        if inspected["eligible"]:
            marker_count = await bounded(
                frame.locator(f'[{_BODY_EDITOR_MARKER}="1"]').count,
            )
            if type(marker_count) is not int or not 0 <= marker_count <= 1000:
                return "probe_error", None
            return "inspector_eligible_after_failure", min(marker_count, 3)
        gate = await bounded(lambda: candidate.evaluate(_BODY_INSPECT_REJECTION_JS))
        if gate not in _BODY_INSPECT_REJECTION_GATES:
            return "probe_error", None
        return f"inspector_rejected_{gate}", None
    except Exception:  # noqa: BLE001 - diagnostic must preserve original failure
        return "probe_error", None


async def _log_body_selector_failure(page: "Page", target: str) -> None:
    """Count only visible Draft.js targets after safe editor resolution failed."""
    if target not in {"initial", "reacquire"}:
        raise ValueError("invalid body diagnostic target")
    frame_probe_error = False
    try:
        frames = list(page.frames)
    except Exception:  # noqa: BLE001 - a navigation can detach frames
        frames = []
        frame_probe_error = True
    if not frames and not frame_probe_error:
        frames = [page]
    visible = 0
    unique_frame = None
    valid = not frame_probe_error and len(frames) <= _SELECTOR_PROBE_MAX_FRAMES
    deadline = asyncio.get_running_loop().time() + _SELECTOR_PROBE_BUDGET_S
    for frame_index, frame in enumerate(frames[:_SELECTOR_PROBE_MAX_FRAMES] if valid else ()):
        try:
            remaining = deadline - asyncio.get_running_loop().time()
            if remaining <= 0:
                raise asyncio.TimeoutError
            count = await asyncio.wait_for(
                bk.eval_script(
                    frame, None, default=None, _func=_VISIBLE_SELECTOR_COUNT_JS,
                    _arg=_BODY_EDITOR_SELECTOR,
                ),
                timeout=min(remaining, _SELECTOR_PROBE_CALL_TIMEOUT_S),
            )
        except Exception:  # noqa: BLE001 - diagnostic must not change failure
            count = None
        if not isinstance(count, int) or isinstance(count, bool) or not 0 <= count <= 1000:
            valid = False
            break
        visible += count
        if count == 1 and visible == 1:
            unique_frame = (frame, frame_index)
    outcome = "probe_error" if not valid else (
        "absent" if visible == 0 else "unique" if visible == 1 else "ambiguous"
    )
    fields: dict[str, str | int] = {
        "strategy": f"zhihu_body_{target}_{outcome}",
        "frame_count": min(len(frames), 1000),
    }
    if valid:
        fields["count"] = min(visible, 1000)
    _log.warning("body editor resolution failed", extra={"fields": fields})
    if valid and visible == 1 and unique_frame is not None:
        state, marker_count = await _body_resolution_state(
            unique_frame[0], unique_frame[1], deadline,
        )
        detail_fields: dict[str, str | int] = {
            "strategy": f"zhihu_body_resolution_{target}_{state}",
            "frame_count": min(len(frames), 1000),
        }
        if marker_count is not None:
            detail_fields["count"] = marker_count
        try:
            _log.info("body editor resolver gate after failure", extra={"fields": detail_fields})
        except Exception:  # noqa: BLE001 - diagnostic must preserve original failure
            pass

# Install before writing. A pre-existing "已保存" label cannot prove that the
# current body reached the server; only a subsequent UI transition may do so.

# Draft.js 把普通段落渲染为 data-contents 下的 div[data-block]，引用内容也是
# blockquote > div；权威 Markdown 渲染则是 <p> 和 <blockquote><p>。回读时只规范这两种
# Draft.js 实际块形态，保留 heading/list/pre/figure 等语义标签供严格门禁比对。

# ── 风控正则(对齐 Go captchaURLRE / captchaTextRE / banTextRE)──────────────
_CAPTCHA_URL_RE = re.compile(r"(?i)captcha|unhuman|/account/unhuman|challenge")
_CAPTCHA_TEXT_RE = re.compile(
    r"环境异常|完成验证|请完成下方验证|拖动滑块|向右滑动完成验证|您当前的网络存在异常|系统检测到当前"
)
_BAN_TEXT_RE = re.compile(
    r"账号已被封禁|账号被冻结|你的账号已停用|因违反知乎社区规范|禁止登录|账号异常"
)

# 整行只有一张 markdown 图片 ![alt](url)(允许前后空白)。
_IMAGE_LINE_RE = re.compile(r"^\s*!\[[^\]]*\]\(([^)\s]+)\)\s*$")


def _now_iso() -> str:
    return datetime.now(timezone.utc).isoformat()


class ZhihuPublisher(Publisher):
    """知乎适配器。"""

    code = CODE


    async def classify_post_submit_navigation(
        self, page: "Page", article: Article
    ) -> str | None:
        """Read-only check of a newly rendered public Zhihu article.

        The observer supplies the causal same-tab/new-tab transition.  Zhihu's
        public article DOM can already be complete while ``readyState`` remains
        ``interactive``, so use its stable ``Post-Title`` anchor without
        weakening the URL, blocked-page, article, or exact-title gates.
        """
        article_id = _article_id_from_url(page.url)
        evidence_id, canonical_url = stable_success_evidence(CODE, "", page.url)
        if not article_id or evidence_id != article_id or not canonical_url:
            return None
        expected_title = normalize_zhihu_visible_text(article.title)
        if not expected_title:
            return None
        try:
            if await page.evaluate("document.readyState") not in {
                "interactive", "complete",
            }:
                return None
            if await page.locator(_ZHIHU_BLOCKED_ARTICLE_SELECTOR).count():
                return None
            articles = page.locator(_ZHIHU_PUBLIC_ARTICLE_SELECTOR)
            if await articles.count() != 1 or not await articles.is_visible():
                return None
            headings = page.locator(_ZHIHU_PUBLIC_TITLE_SELECTOR)
            if await headings.count() != 1 or not await headings.is_visible():
                return None
            actual_title = normalize_zhihu_visible_text(await headings.inner_text())
            if actual_title != expected_title:
                return None
            return "article"
        except Exception:  # noqa: BLE001 - passive evidence remains fail-closed
            return None

    def __init__(self) -> None:
        # 默认线上;测试覆盖成本地假编辑器服务地址。
        self.write_url = _DEFAULT_WRITE_URL
        self.home_url = _DEFAULT_HOME_URL
        # 正文灌入方式(paste/plain),默认 paste。
        self.body_mode = _BODY_MODE_PASTE
        # The frozen plain-text flow is selected by a claim-bound rule version
        # online, or by an explicitly local desktop dry-run.
        self._plain_text_mode = False
        self._plain_expected_text = ""
        self._plain_body_dispatched = False
        self._online_rules_enabled = False
        self._v2_rules_enabled = False
        self._v2_identity_initial_verified = False
        self._v2_identity_final_verified = False
        self._body_editor: fk.DetectedEditor | None = None
        self._body_image_source_map: dict[str, str] = {}
        self._body_write_result: bk.BodyWriteResult | None = None
        self._paragraph_diagnostic = "other"
        self._candidate_page_rules: dict | None = None
        self._candidate_subject_hash = ""
        self._candidate_cover_source = ""
        self._candidate_editor_path = ""
        self._candidate_cover_layout = ""
        self._candidate_expected_title = ""
        self._candidate_system_recheck = None
        self._candidate_cover_probe_enabled = False
        self._candidate_cover_probe: dict | None = None
        # 是否尝试上传文章封面(默认 true;受 enable_cover && cover_local_path!="" 双门禁)。
        self.enable_cover = True

    def _v2_selectors(self, name: str) -> tuple[str, ...]:
        if not self._v2_rules_enabled or self._candidate_page_rules is None:
            return ()
        values = self._candidate_page_rules.get("selectors", {}).get(name, [])
        return tuple(value for value in values if isinstance(value, str) and value)

    def _v2_labels(self, name: str) -> tuple[str, ...]:
        if not self._v2_rules_enabled or self._candidate_page_rules is None:
            return ()
        values = self._candidate_page_rules.get("labels", {}).get(name, [])
        return tuple(value for value in values if isinstance(value, str) and value)

    def _v2_timeout(self, name: str, default: float) -> float:
        if not self._v2_rules_enabled or self._candidate_page_rules is None:
            return default
        value = self._candidate_page_rules.get("timeouts", {}).get(name, default)
        return float(value) if isinstance(value, (int, float)) else default

    async def _first_visible_configured(
        self, page: "Page", selectors: tuple[str, ...],
        *, labels: tuple[str, ...] = (), enabled: bool = False,
    ):
        normalized = {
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
                    if normalized:
                        actual = re.sub(
                            r"[\s\u200b\u200c\u200d\ufeff]+", "",
                            await candidate.inner_text(),
                        )
                        if actual not in normalized:
                            continue
                    visible_matches.append(candidate)
                if len(visible_matches) == 1:
                    return visible_matches[0]
                if len(visible_matches) > 1:
                    return None
            except Exception:  # noqa: BLE001 ordered fallbacks are independent
                continue
        return None

    def desktop_editor_url(self, account: Account) -> str:
        return self.write_url

    async def _assert_candidate_subject(
        self, page: "Page", *, recheck_system: bool = True,
        final: bool = False,
    ) -> None:
        """Keep the same verified account through every local page write."""
        if self._v2_rules_enabled:
            if final and self._v2_identity_final_verified:
                return
            if not final and self._v2_identity_initial_verified:
                return
        if recheck_system and self._candidate_system_recheck is not None:
            await self._candidate_system_recheck()
        try:
            current = urlsplit(page.url)
        except ValueError as exc:
            raise PlatformDownError("知乎本地编辑路由无法确认，已停止") from exc
        expected_path = self._candidate_editor_path or self._candidate_page_rules["routes"]["editor_path"]
        saved_pattern = (
            self._candidate_page_rules.get("routes", {}).get("saved_editor_path_pattern")
            if self._v2_rules_enabled else None
        )
        path_matches = current.path == expected_path
        if self._v2_rules_enabled and saved_pattern:
            path_matches = path_matches or re.fullmatch(saved_pattern, current.path) is not None
        if (
            current.scheme != "https"
            or current.hostname != "zhuanlan.zhihu.com"
            or not path_matches
            or (not self._v2_rules_enabled and (current.query or current.fragment))
        ):
            raise PlatformDownError("知乎本地编辑路由已变化，已停止")
        subject = hash_zhihu_subject(await read_zhihu_subject(page))
        if not subject:
            raise LoginRequiredError("知乎本地登录主体无法确认，已停止")
        if self._candidate_subject_hash and subject != self._candidate_subject_hash:
            raise PlatformDownError("知乎本地登录主体已变化，已停止")
        self._candidate_subject_hash = subject
        if self._v2_rules_enabled:
            if final:
                self._v2_identity_final_verified = True
            else:
                self._v2_identity_initial_verified = True

    def _candidate_cover_first(self) -> bool:
        rules = self._candidate_page_rules
        return bool(
            rules is not None
            and not self._v2_rules_enabled
            and rules["fields"].get("cover", {}).get("fill_order") == "before_title"
        )

    def _candidate_cover_autosave(self) -> bool:
        rules = self._candidate_page_rules
        return bool(
            self._candidate_cover_first()
            and not self._v2_rules_enabled
            and rules["fields"].get("cover", {}).get("route_after_file_before_title")
            == "may_autosave_to_saved_editor"
        )

    async def _assert_candidate_cover_route_after_file(
        self, page: "Page", *, recheck_system: bool,
        allow_transient: bool = False,
    ) -> bool:
        """Bind at most one cover-triggered /write to saved-editor transition."""
        rules = self._candidate_page_rules
        assert rules is not None
        if recheck_system and self._candidate_system_recheck is not None:
            await self._candidate_system_recheck()
        self._candidate_cover_phase = "after_file_route"
        try:
            current = urlsplit(page.url)
        except ValueError as exc:
            raise PlatformDownError("知乎本地封面后路由无法确认，已停止") from exc
        initial_path = rules["routes"]["editor_path"]
        new_saved_path = ""
        if (
            current.scheme != "https"
            or current.hostname != "zhuanlan.zhihu.com"
            or current.query or current.fragment
        ):
            raise PlatformDownError("知乎本地封面后路由已变化，已停止")
        if self._candidate_editor_path:
            if current.path != self._candidate_editor_path:
                raise PlatformDownError("知乎本地封面后草稿路由已变化，已停止")
        elif current.path != initial_path:
            if (
                rules["routes"]["saved_editor_path_shape"] != "/p/<opaque>/edit"
                or not re.fullmatch(r"/p/[A-Za-z0-9_-]{6,64}/edit", current.path)
            ):
                raise PlatformDownError("知乎本地封面后草稿路由不匹配，已停止")
            new_saved_path = current.path
        self._candidate_cover_phase = "after_file_subject"
        subject = hash_zhihu_subject(await read_zhihu_subject(page))
        if not subject and allow_transient:
            return False
        if not subject or subject != self._candidate_subject_hash:
            raise PlatformDownError("知乎本地封面后登录主体已变化，已停止")
        if new_saved_path:
            self._candidate_editor_path = new_saved_path
        return True

    async def _assert_candidate_initial_blank_fields(
        self, page: "Page", *, recheck_system: bool = False,
        after_file: bool = False, allow_transient: bool = False,
    ) -> bool:
        """Keep title/body blank across the one allowed cover autosave."""
        rules = self._candidate_page_rules
        assert rules is not None
        transient = False
        if after_file and self._candidate_cover_autosave():
            ready = await self._assert_candidate_cover_route_after_file(
                page, recheck_system=recheck_system,
                allow_transient=allow_transient,
            )
            if not ready:
                transient = True
        else:
            await self._assert_candidate_subject(page, recheck_system=recheck_system)
        if after_file:
            self._candidate_cover_phase = "after_file_title"
        title = page.locator(rules["fields"]["title"]["locator"])
        try:
            title_count = await title.count()
            title_visible = title_count == 1 and await title.is_visible()
            title_value = await title.input_value() if title_visible else None
        except Exception:  # noqa: BLE001 - detached SPA node may settle in next poll
            if not allow_transient:
                raise
            title_count, title_visible, title_value = 0, False, None
        if title_count > 1 or (
            title_count == 1 and title_visible and title_value != ""
        ):
            raise PlatformDownError("知乎本地新稿标题或正文已变化，已停止")
        if title_count == 0 or (title_count == 1 and not title_visible):
            if not allow_transient:
                raise PlatformDownError("知乎本地新稿标题或正文已变化，已停止")
            transient = True
        elif title_count != 1:
            raise PlatformDownError("知乎本地新稿标题或正文已变化，已停止")
        if after_file:
            self._candidate_cover_phase = "after_file_body"
        body = page.locator(rules["fields"]["body"]["locator"])
        try:
            body_count = await body.count()
            body_visible = body_count == 1 and await body.is_visible()
        except Exception:  # noqa: BLE001
            if not allow_transient:
                raise
            body_count, body_visible = 0, False
        if body_count == 0 or (body_count == 1 and not body_visible):
            if not allow_transient:
                raise PlatformDownError("知乎本地新稿标题或正文已变化，已停止")
            transient = True
        elif body_count != 1:
            raise PlatformDownError("知乎本地新稿标题或正文已变化，已停止")
        if body_count == 1 and body_visible:
            try:
                body_state = await bk.eval_script(
                    page, None, default="probe_error",
                    _func=_BODY_EMPTY_STATE_JS, _arg=_BODY_EDITOR_SELECTOR,
                )
            except Exception:  # noqa: BLE001
                if not allow_transient:
                    raise
                body_state = "probe_error"
            if body_state == "probe_error" and allow_transient:
                transient = True
            elif body_state != "empty":
                raise PlatformDownError("知乎本地新稿正文已变化，已停止")
        return not transient

    async def _assert_candidate_initial_cover(self, page: "Page") -> None:
        """Read back the exact cover before writing the title."""
        rules = self._candidate_page_rules
        assert rules is not None
        await self._assert_candidate_initial_blank_fields(
            page, recheck_system=True, after_file=True,
        )
        cover = rules["fields"]["cover"]
        saved = bool(self._candidate_editor_path)
        _owner, scope, file_input = await self._candidate_cover_targets(
            page, cover, saved=saved,
        )
        if (
            await file_input.get_attribute("type") != "file"
            or not await file_input.is_enabled()
        ):
            raise PlatformDownError("知乎本地新稿封面输入不可用，已停止")
        images = scope.locator("img")
        loaded = await images.evaluate_all(_CANDIDATE_COVER_PREVIEW_JS)
        present = await images.evaluate_all(_CANDIDATE_COVER_PRESENT_JS)
        if (
            not self._candidate_cover_source
            or loaded != [self._candidate_cover_source]
            or present != [self._candidate_cover_source]
            or await images.count() != 1
        ):
            raise PlatformDownError("知乎本地新稿封面回读不符，已停止")

    async def _bind_candidate_editor_route(self, page: "Page", title: str) -> None:
        """Bind this draft's editor route after title write and blank-state readback."""
        rules = self._candidate_page_rules
        assert rules is not None
        if self._v2_rules_enabled:
            loop = asyncio.get_running_loop()
            deadline = loop.time() + 10.0
            saved_pattern = rules["routes"].get("saved_editor_path_pattern", "")
            current = urlsplit(page.url)
            while (
                current.path == rules["routes"]["editor_path"]
                and loop.time() < deadline
            ):
                await asyncio.sleep(min(0.4, deadline - loop.time()))
                current = urlsplit(page.url)
            if (
                current.scheme != "https"
                or current.hostname != "zhuanlan.zhihu.com"
            ):
                raise PlatformDownError("知乎草稿编辑路由不匹配，已停止")
            if saved_pattern and re.fullmatch(saved_pattern, current.path):
                self._candidate_editor_path = current.path
            elif current.path == rules["routes"]["editor_path"]:
                _log.info("zhihu draft route pending", extra={"fields": {
                    "result": "saved_editor_route_not_observed",
                }})
            else:
                raise PlatformDownError("知乎草稿编辑路由不匹配，已停止")
            title_target = await self._first_visible_configured(
                page, self._v2_selectors("title")
            )
            if title_target is None or await title_target.input_value() != title:
                raise PlatformDownError("知乎草稿标题回读不符，已停止")
            self._candidate_expected_title = title
            return
        if self._candidate_system_recheck is not None:
            await self._candidate_system_recheck()
        initial_path = rules["routes"]["editor_path"]
        for attempt in range(25):
            try:
                current = urlsplit(page.url)
            except ValueError as exc:
                raise PlatformDownError("知乎本地草稿编辑路由无法确认，已停止") from exc
            if current.path != initial_path:
                break
            if attempt < 24:
                await asyncio.sleep(0.4)
        if (
            current.scheme != "https"
            or current.hostname != "zhuanlan.zhihu.com"
            or current.query or current.fragment
        ):
            raise PlatformDownError("知乎本地草稿编辑路由不匹配，已停止")
        if (
            self._candidate_cover_autosave()
            and self._candidate_editor_path
            and current.path != self._candidate_editor_path
        ):
            raise PlatformDownError("知乎本地封面草稿路由已变化，已停止")
        if current.path != initial_path:
            if rules["routes"]["saved_editor_path_shape"] != "/p/<opaque>/edit":
                raise PlatformDownError("知乎本地草稿编辑规则不匹配，已停止")
            if not re.fullmatch(r"/p/[A-Za-z0-9_-]{6,64}/edit", current.path):
                raise PlatformDownError("知乎本地草稿编辑路由不匹配，已停止")
        subject = hash_zhihu_subject(await read_zhihu_subject(page))
        if not subject or subject != self._candidate_subject_hash:
            raise PlatformDownError("知乎本地登录主体已变化，已停止")
        title_target = page.locator(rules["fields"]["title"]["locator"])
        if (
            await title_target.count() != 1
            or not await title_target.is_visible()
            or await title_target.input_value() != title
        ):
            raise PlatformDownError("知乎本地草稿标题回读不符，已停止")
        body = page.locator(rules["fields"]["body"]["locator"])
        if await body.count() != 1 or not await body.is_visible():
            raise PlatformDownError("知乎本地草稿正文锚点不唯一，已停止")
        body_state = await bk.eval_script(
            page, None, default="probe_error",
            _func=_BODY_EMPTY_STATE_JS, _arg=_BODY_EDITOR_SELECTOR,
        )
        if body_state != "empty":
            raise PlatformDownError("知乎本地草稿正文已回填，已停止")
        if self._plain_text_mode:
            if current.path == initial_path:
                raise PlatformDownError("知乎本地草稿路由未生成，已停止")
            self._candidate_editor_path = current.path
            self._candidate_expected_title = title
            return
        cover = rules["fields"]["cover"]
        cover_first = self._candidate_cover_first()
        saved = current.path != initial_path
        if cover_first and not saved:
            raise PlatformDownError("知乎本地草稿路由未生成，已停止")
        owner, scope, _file_input = await self._candidate_cover_targets(
            page, cover, saved=saved, allow_unbound=saved,
        )
        if saved:
            images = scope.locator("img")
            present = await images.evaluate_all(_CANDIDATE_COVER_PRESENT_JS)
            if cover_first:
                loaded = await images.evaluate_all(_CANDIDATE_COVER_PREVIEW_JS)
                if (
                    not self._candidate_cover_source
                    or loaded != [self._candidate_cover_source]
                    or present != [self._candidate_cover_source]
                ):
                    raise PlatformDownError("知乎本地草稿封面来源已变化，已停止")
            elif present:
                raise PlatformDownError("知乎本地草稿封面已有内容，已停止")
            if await owner.is_visible():
                variant = cover.get("saved_visible_variant")
                if (
                    not isinstance(variant, dict)
                    or variant.get("container_relation") != "parent"
                    or variant.get("preview_scope") != "parent_loaded_zhimg"
                    or variant.get("placeholder_icon_count") != 0
                    or await page.locator(variant["owner_locator"]).count() != 1
                    or await images.count() != (1 if cover_first else 0)
                ):
                    raise PlatformDownError("知乎本地草稿可见封面布局不匹配，已停止")
                self._candidate_cover_layout = "visible_empty"
            else:
                icon_count = await self._candidate_saved_cover_icon_count(
                    scope, cover, layout="hidden_icon",
                )
                expected_icons = (
                    0 if self._candidate_cover_autosave() else 1
                )
                expected_images = (
                    1 if self._candidate_cover_autosave()
                    else 2 if cover_first else 1
                )
                if (
                    icon_count != expected_icons
                    or await images.count() != expected_images
                ):
                    raise PlatformDownError("知乎本地草稿隐藏封面布局不匹配，已停止")
                self._candidate_cover_layout = "hidden_icon"
            await self._candidate_cover_targets(page, cover, saved=True)
        elif await owner.locator("img").count() != 0:
            raise PlatformDownError("知乎本地草稿封面状态不明，已停止")
        self._candidate_editor_path = current.path
        self._candidate_expected_title = title

    async def _candidate_cover_targets(
        self, page: "Page", cover: dict, *, saved: bool, allow_unbound: bool = False,
        probe_layout: bool = False,
    ):
        """Resolve one file input and its cover-local preview scope."""
        if saved:
            layout = self._candidate_cover_layout
            if not layout and not allow_unbound:
                raise PlatformDownError("知乎本地草稿封面布局未绑定，已停止")
            if layout not in {"", "visible_empty", "hidden_icon"}:
                raise PlatformDownError("知乎本地草稿封面布局不匹配，已停止")
            variant = cover.get(
                "saved_variant" if probe_layout or layout != "visible_empty"
                else "saved_visible_variant"
            )
            if not isinstance(variant, dict):
                raise PlatformDownError("知乎本地草稿封面规则不匹配，已停止")
            if (
                variant["container_relation"] != "parent"
                or variant["preview_scope"] != "parent_loaded_zhimg"
            ):
                raise PlatformDownError("知乎本地草稿封面规则不匹配，已停止")
            owner = page.locator(variant["owner_locator"])
            scope = owner.locator("xpath=..")
        else:
            owner = page.locator(cover["owner_locator"])
            scope = owner
        file_input = page.locator(cover["input_locator"])
        if (
            await owner.count() != 1
            or await scope.count() != 1
            or not await scope.is_visible()
            or await file_input.count() != 1
            or await owner.locator(cover["input_locator"]).count() != 1
            or (saved and await file_input.get_attribute("type") != "file")
            or (saved and not await file_input.is_enabled())
        ):
            raise PlatformDownError("知乎本地封面输入归属不唯一，已停止")
        if saved and self._candidate_cover_layout and not probe_layout:
            visible = await owner.is_visible()
            if visible != (self._candidate_cover_layout == "visible_empty"):
                raise PlatformDownError("知乎本地草稿封面布局已变化，已停止")
        return owner, scope, file_input

    async def _candidate_cover_targets_after_file(
        self, page: "Page", cover: dict, *, saved: bool,
    ):
        """Wait only for absent SPA nodes; reject ambiguous or wrong ownership."""
        if saved:
            variant = cover.get("saved_variant")
            if (
                not isinstance(variant, dict)
                or variant.get("container_relation") != "parent"
                or variant.get("preview_scope") != "parent_loaded_zhimg"
            ):
                raise PlatformDownError("知乎本地草稿封面规则不匹配，已停止")
            owner = page.locator(variant["owner_locator"])
            scope = owner.locator("xpath=..")
        else:
            owner = page.locator(cover["owner_locator"])
            scope = owner
        file_input = page.locator(cover["input_locator"])
        try:
            owner_count = await owner.count()
            scope_count = await scope.count()
            input_count = await file_input.count()
        except Exception:  # noqa: BLE001 - SPA nodes may briefly detach
            return None
        if owner_count > 1 or scope_count > 1 or input_count > 1:
            raise PlatformDownError("知乎本地封面输入归属不唯一，已停止")
        if not owner_count or not scope_count or not input_count:
            return None
        try:
            scope_visible = await scope.is_visible()
            owned_count = await owner.locator(cover["input_locator"]).count()
            input_type = await file_input.get_attribute("type")
            enabled = await file_input.is_enabled()
        except Exception:  # noqa: BLE001
            return None
        if owned_count > 1 or input_type not in (None, "file") or not enabled:
            raise PlatformDownError("知乎本地封面输入归属不唯一，已停止")
        if owned_count == 0 or input_type is None:
            return None
        if not scope_visible:
            return None
        return owner, scope, file_input

    async def _assert_candidate_cover_identity(
        self, page: "Page", *, recheck_system: bool = False,
    ) -> None:
        """Keep a saved draft's identity and blank body fixed around upload."""
        rules = self._candidate_page_rules
        if (
            rules is None or not self._candidate_editor_path
            or self._candidate_editor_path == rules["routes"]["editor_path"]
            or not self._candidate_expected_title
        ):
            raise PlatformDownError("知乎本地草稿身份未绑定，已停止")
        await self._assert_candidate_subject(page, recheck_system=recheck_system)
        title = page.locator(rules["fields"]["title"]["locator"])
        if (
            await title.count() != 1 or not await title.is_visible()
            or await title.input_value() != self._candidate_expected_title
        ):
            raise PlatformDownError("知乎本地草稿标题已变化，已停止")
        body = page.locator(rules["fields"]["body"]["locator"])
        if await body.count() != 1 or not await body.is_visible():
            raise PlatformDownError("知乎本地草稿正文锚点不唯一，已停止")
        state = await bk.eval_script(
            page, None, default="probe_error",
            _func=_BODY_EMPTY_STATE_JS, _arg=_BODY_EDITOR_SELECTOR,
        )
        if state != "empty":
            raise PlatformDownError("知乎本地草稿正文已变化，已停止")

    async def _observe_candidate_saved_cover(
        self, page: "Page", cover: dict, *, uploaded: bool,
    ):
        """Observe either saved layout without changing its bound locator."""
        owner, scope, file_input = await self._candidate_cover_targets(
            page, cover, saved=True, probe_layout=True,
        )
        visible = await owner.is_visible()
        layout = "visible_empty" if visible else "hidden_icon"
        images = scope.locator("img")
        icon_count = await self._candidate_saved_cover_icon_count(
            scope, cover, layout=layout,
        )
        expected_icons = 0 if visible else 1
        if icon_count != expected_icons:
            raise PlatformDownError("知乎本地草稿封面图标不匹配，已停止")
        if visible:
            variant = cover.get("saved_visible_variant")
            if (
                not isinstance(variant, dict)
                or variant.get("owner_locator") != "label.UploadPicture-wrapper:visible"
                or await page.locator(variant["owner_locator"]).count() != 1
            ):
                raise PlatformDownError("知乎本地草稿可见封面布局不匹配，已停止")
        present = await images.evaluate_all(_CANDIDATE_COVER_PRESENT_JS)
        count = await images.count()
        if len(present) > 1 or count != icon_count + len(present):
            if uploaded:
                self._candidate_cover_phase = "preview_ambiguous"
            raise PlatformDownError("知乎本地草稿封面图片不唯一，已停止")
        if not uploaded and present:
            raise PlatformDownError("知乎本地草稿已有封面，已停止")
        return layout, scope, file_input, present

    async def _stabilize_candidate_cover_layout(
        self, page: "Page", cover: dict,
    ) -> None:
        """Require two identical saved layouts at least 400 ms apart."""
        start = asyncio.get_event_loop().time()
        previous = ""
        for attempt in range(7):
            await self._assert_candidate_cover_identity(
                page, recheck_system=(attempt == 0),
            )
            layout, _scope, _input, _present = (
                await self._observe_candidate_saved_cover(
                    page, cover, uploaded=False,
                )
            )
            if layout == previous:
                await self._assert_candidate_cover_identity(
                    page, recheck_system=True,
                )
                final, _scope, _input, _present = (
                    await self._observe_candidate_saved_cover(
                        page, cover, uploaded=False,
                    )
                )
                if (
                    final == layout
                    and asyncio.get_event_loop().time() - start <= 3.0
                ):
                    self._candidate_cover_layout = layout
                    return
            previous = layout
            if attempt == 6 or asyncio.get_event_loop().time() - start >= 2.6:
                break
            await asyncio.sleep(0.4)
        raise PlatformDownError("知乎本地草稿封面布局未稳定，已停止")

    async def _candidate_saved_cover_icon_count(
        self, scope, cover: dict, *, layout: str | None = None,
    ) -> int:
        current_layout = layout or self._candidate_cover_layout
        if current_layout == "visible_empty":
            variant = cover.get("saved_visible_variant")
            if (
                not isinstance(variant, dict)
                or variant.get("placeholder_icon_count") != 0
            ):
                raise PlatformDownError("知乎本地草稿可见封面规则不匹配，已停止")
            return 0
        if current_layout != "hidden_icon":
            raise PlatformDownError("知乎本地草稿封面布局未绑定，已停止")
        variant = cover.get("saved_variant")
        selector = variant.get("placeholder_icon_locator") if isinstance(variant, dict) else None
        if selector != "img.css-1n3bltk":
            raise PlatformDownError("知乎本地草稿封面图标规则不匹配，已停止")
        icon = scope.locator(selector)
        count = await icon.count()
        if count > 1 or (count == 1 and not await icon.is_visible()):
            raise PlatformDownError("知乎本地草稿封面图标不唯一，已停止")
        if self._candidate_cover_autosave():
            if variant.get("placeholder_image_evidence") != "non_zhimg_host":
                raise PlatformDownError("知乎本地草稿占位图规则不匹配，已停止")
            return await icon.evaluate_all(_CANDIDATE_COVER_PLACEHOLDER_JS)
        return count

    async def _guard_candidate_editor(self, page: "Page") -> None:
        """Verify a unique blank editor before the first local dry-run write."""
        rules = self._candidate_page_rules
        if rules is None:
            return
        if self._v2_rules_enabled:
            try:
                current = urlsplit(page.url)
            except ValueError as exc:
                raise PlatformDownError("知乎编辑路由无法确认，已停止") from exc
            if (
                current.scheme != "https"
                or current.hostname != "zhuanlan.zhihu.com"
                or current.path != rules["routes"]["editor_path"]
            ):
                raise PlatformDownError("知乎编辑路由不匹配，已停止")
            title = await self._first_visible_configured(
                page, self._v2_selectors("title")
            )
            body = await self._first_visible_configured(
                page, self._v2_selectors("body")
            )
            publish = await self._first_visible_configured(
                page, self._v2_selectors("submit"),
                labels=self._v2_labels("submit"),
            )
            if title is None or body is None or publish is None:
                raise PlatformDownError("知乎编辑器必需控件未出现，已停止")
            if await body.get_attribute("contenteditable") != "true":
                raise PlatformDownError("知乎正文不可写，已停止")
            await self._assert_candidate_subject(page)
            if not rules.get("policies", {}).get("allow_draft_clear", False):
                body_state = await bk.eval_script(
                    page, None, default="probe_error",
                    _func=_BODY_EMPTY_STATE_JS, _arg=_BODY_EDITOR_SELECTOR,
                )
                if (await title.input_value()).strip() or body_state != "empty":
                    raise PlatformDownError("知乎编辑器已有内容，已停止")
            return
        try:
            current = urlsplit(page.url)
        except ValueError as exc:
            raise PlatformDownError("知乎本地编辑路由无法确认，已停止") from exc
        if (
            current.scheme != "https"
            or current.hostname != "zhuanlan.zhihu.com"
            or current.path != rules["routes"]["editor_path"]
            or current.query
            or current.fragment
        ):
            raise PlatformDownError("知乎本地编辑路由不匹配，已停止")
        fields = rules["fields"]
        selectors = {
            "title": fields["title"]["locator"],
            "body": fields["body"]["locator"],
            "publish": rules["submit_boundary"]["locator"],
        }
        if not self._plain_text_mode:
            selectors.update({
                "quote_toolbar": fields["quote_toolbar"]["locator"],
                "image_toolbar": fields["image_toolbar"]["locator"],
                "cover_input": fields["cover"]["input_locator"],
                "cover_owner": fields["cover"]["owner_locator"],
            })
        targets = {name: page.locator(selector) for name, selector in selectors.items()}
        for name, target in targets.items():
            if await target.count() != 1:
                raise PlatformDownError(f"知乎本地{name}锚点不唯一，已停止")
        title = targets["title"]
        body = targets["body"]
        if not await title.is_visible() or not await body.is_visible():
            raise PlatformDownError("知乎本地编辑器不可见，已停止")
        if await body.get_attribute("contenteditable") != "true":
            raise PlatformDownError("知乎本地正文不可写，已停止")
        if not self._plain_text_mode:
            for name in ("quote_toolbar", "image_toolbar", "cover_owner"):
                if not await targets[name].is_visible():
                    raise PlatformDownError(f"知乎本地{name}不可见，已停止")
            for name in ("quote_toolbar", "image_toolbar"):
                if not await targets[name].is_enabled():
                    raise PlatformDownError(f"知乎本地{name}不可用，已停止")
            if await targets["cover_owner"].locator(
                fields["cover"]["input_locator"]
            ).count() != 1:
                raise PlatformDownError("知乎本地封面输入归属不唯一，已停止")
            if await targets["cover_owner"].locator("img").count():
                raise PlatformDownError("知乎本地编辑器已有封面，已停止")
        publish = targets["publish"]
        if not await publish.is_visible():
            raise PlatformDownError("知乎本地发布边界不可见，已停止")
        label = re.sub(r"[\s\u200b\u200c\u200d\ufeff]+", "", await publish.inner_text())
        if label != rules["submit_boundary"]["label"]:
            raise PlatformDownError("知乎本地发布边界不匹配，已停止")
        await self._assert_candidate_subject(page)
        for sample in range(2):
            body_state = await bk.eval_script(
                page, None, default="probe_error",
                _func=_BODY_EMPTY_STATE_JS, _arg=_BODY_EDITOR_SELECTOR,
            )
            if (await title.input_value()).strip() or body_state != "empty":
                raise PlatformDownError("知乎本地编辑器已有内容，已停止")
            if sample == 0:
                await asyncio.sleep(0.8)

    async def _guard_candidate_final_state(
        self,
        page: "Page",
        article: Article,
        *,
        wait_timeout_s: float | None = None,
    ):
        """Recheck the editor and exact local content before reporting ready."""
        rules = self._candidate_page_rules
        assert rules is not None
        if self._v2_rules_enabled:
            await self._assert_candidate_subject(page, final=True)
            title = await self._first_visible_configured(
                page, self._v2_selectors("title")
            )
            if title is None or await title.input_value() != article.title.strip():
                raise PlatformDownError("知乎最终标题回读不符，已停止")
            if self._plain_text_mode:
                await self._verify_plain_body(page)
            else:
                try:
                    await self.desktop_validate_editor_content(
                        page, article, article.title.strip()
                    )
                except Exception as exc:
                    raise PlatformDownError("知乎最终正文回读未确认，已停止") from exc
            publish = await self._wait_publish_button(
                page,
                self._v2_timeout("field_s", 20.0)
                if wait_timeout_s is None else wait_timeout_s,
            )
            if publish is None:
                raise PlatformDownError("知乎最终发布边界不可用，已停止")
            return publish

        label = rules["submit_boundary"]["label"]
        label_pattern = re.compile(
            rf"^[\s\u200b\u200c\u200d\ufeff]*{re.escape(label)}"
            r"[\s\u200b\u200c\u200d\ufeff]*$"
        )
        publish = page.locator(rules["submit_boundary"]["locator"]).filter(
            has_text=label_pattern
        )
        timeout_s = (
            _CANDIDATE_FINAL_PUBLISH_TIMEOUT_S
            if wait_timeout_s is None
            else wait_timeout_s
        )
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout_s

        async def _wait_enabled_publish() -> None:
            while True:
                if await publish.count() != 1:
                    raise PlatformDownError("知乎本地最终发布边界不唯一，已停止")
                candidate = publish.first
                if not await candidate.is_visible():
                    raise PlatformDownError("知乎本地最终发布边界不唯一，已停止")
                actual_label = re.sub(
                    r"[\s\u200b\u200c\u200d\ufeff]+", "", await candidate.inner_text()
                )
                if actual_label != label:
                    raise PlatformDownError("知乎本地最终发布边界不匹配，已停止")
                if await candidate.is_enabled():
                    return
                remaining = deadline - loop.time()
                if remaining <= 0:
                    raise PlatformDownError("知乎本地最终发布边界不可用，已停止")
                await asyncio.sleep(min(0.3, remaining))

        try:
            await asyncio.wait_for(_wait_enabled_publish(), timeout=max(timeout_s, 0.001))
        except asyncio.TimeoutError as exc:
            raise PlatformDownError("知乎本地最终发布边界不可用，已停止") from exc

        # Wait only for the transient autosave-disabled control.  All mutable
        # editor evidence is checked afterwards so the wait cannot stale the
        # subject, route, title, body, or cover readback.
        await self._assert_candidate_subject(page)
        title = page.locator(rules["fields"]["title"]["locator"])
        if await title.count() != 1 or not await title.is_visible():
            raise PlatformDownError("知乎本地最终标题锚点不唯一，已停止")
        actual_title = await title.input_value()
        if actual_title != article.title.strip():
            raise PlatformDownError("知乎本地最终标题回读不符，已停止")
        if self._plain_text_mode:
            await self._verify_plain_body(page)
        else:
            try:
                await self.desktop_validate_editor_content(page, article, actual_title)
            except Exception as exc:  # never forward page text or markup
                raise PlatformDownError("知乎本地最终正文回读未确认，已停止") from exc
        if not self._plain_text_mode:
            cover = rules["fields"]["cover"]
            saved = bool(self._candidate_editor_path) and (
                self._candidate_editor_path != rules["routes"]["editor_path"]
            )
            _owner, scope, _file_input = await self._candidate_cover_targets(
                page, cover, saved=saved,
            )
            images = scope.locator("img")
            covers = await images.evaluate_all(_CANDIDATE_COVER_PREVIEW_JS)
            present = await images.evaluate_all(_CANDIDATE_COVER_PRESENT_JS)
            icon_count = (
                await self._candidate_saved_cover_icon_count(scope, cover) if saved else 0
            )
            if (
                not self._candidate_cover_source
                or covers != [self._candidate_cover_source]
                or present != [self._candidate_cover_source]
                or await images.count() != icon_count + 1
            ):
                raise PlatformDownError("知乎本地最终封面回读未确认，已停止")
        # Re-resolve after the content checks: a React replacement, duplicate,
        # hide, relabel, or disable at the final boundary remains fail-closed.
        publish = page.locator(rules["submit_boundary"]["locator"]).filter(
            has_text=label_pattern
        )
        if await publish.count() != 1:
            raise PlatformDownError("知乎本地最终发布边界不唯一，已停止")
        candidate = publish.first
        if not await candidate.is_visible():
            raise PlatformDownError("知乎本地最终发布边界不唯一，已停止")
        actual_label = re.sub(
            r"[\s\u200b\u200c\u200d\ufeff]+", "", await candidate.inner_text()
        )
        if actual_label != label or not await candidate.is_enabled():
            raise PlatformDownError("知乎本地最终发布边界不可用，已停止")
        return candidate

    # ── 保活检测 ────────────────────────────────────────────────────────────
    async def check_health(self, page: "Page", account: Account) -> bool:
        try:
            response = await page.goto(self.home_url, wait_until="commit", timeout=30000)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("打开知乎首页失败", detail=str(exc)) from exc
        if response is not None and response.status >= 400:
            raise PlatformDownError("知乎首页暂不可用", detail=f"status={response.status}")
        if await self._ban_hit(page):
            raise AccountBannedError("知乎账号已被限制")
        return await check_authenticated_shell(
            page, url=self.home_url, platform_name="知乎",
            auth_cookie_names=("z_c0",),
            login_url_markers=("/signin", "/sign_in"),
            login_texts=("登录知乎", "扫码登录", "请先登录"),
            shell_selectors=(".AppHeader-profile", "[class*='AppHeader-profile']", "[class*='ProfileHeader-user']"),
            shell_texts=(),
            challenge_texts=("安全验证", "拖动滑块", "人机验证"),
            navigate=False,
        )

    # ── 发布主流程 ──────────────────────────────────────────────────────────
    async def publish(
        self, page: "Page", account: Account, article: Article, opts: PublishOpts,
        on_step: "OnStep | None" = None,
    ) -> PublishResult:
        self._desktop_execution = opts.desktop_execution
        self._candidate_page_rules = None
        self._candidate_subject_hash = ""
        self._candidate_cover_source = ""
        self._candidate_editor_path = ""
        self._candidate_cover_layout = ""
        self._candidate_expected_title = ""
        self._candidate_cover_probe = None
        self._plain_text_mode = False
        self._plain_expected_text = ""
        self._plain_body_dispatched = False
        self._v2_rules_enabled = False
        self._v2_identity_initial_verified = False
        self._v2_identity_final_verified = False
        self._final_submit_attempted = False
        self._online_rules_enabled = (
            bool(opts.page_rules_version) and not opts.desktop_execution
        )
        if opts.page_rules_version and not self._online_rules_enabled:
            raise PlatformDownError("知乎页面规则与执行模式不匹配，已停止")
        if self._online_rules_enabled:
            from .platform_rules_v2 import is_v2_rules_version
            self._v2_rules_enabled = is_v2_rules_version(opts.page_rules_version)
        if self._v2_rules_enabled:
            from .platform_rules_v2 import load_platform_rules_v2
            try:
                self._candidate_page_rules = load_platform_rules_v2(
                    "zhihu", version=opts.page_rules_version
                )
            except ValueError as exc:
                raise PlatformDownError("知乎页面规则不可用，已停止") from exc
            self.write_url = _configured_url(
                self.write_url,
                self._candidate_page_rules["routes"]["editor_path"],
            )
            bound_subject = account.platform_subject_hash.strip()
            if bound_subject and not re.fullmatch(r"[0-9a-f]{64}", bound_subject):
                raise PlatformDownError("知乎规则版本或账号主体证据无效，已停止")
            self._candidate_subject_hash = bound_subject
            body_mode = self._candidate_page_rules.get(
                "platform_specific", {}
            ).get("body_mode", "rich")
            self._plain_text_mode = body_mode == "plain"
        elif self._online_rules_enabled or (opts.desktop_execution and opts.dry_run):
            # Online rules are selected only by the claim-bound exact version.
            # Local dry-runs continue to exercise the same frozen page contract.
            from .zhihu_page_rules import load_zhihu_page_rules

            try:
                self._candidate_page_rules = load_zhihu_page_rules()
            except ValueError as exc:
                raise PlatformDownError("知乎本地页面规则不可用，已停止") from exc
            if self._online_rules_enabled:
                bound_subject = account.platform_subject_hash.strip()
                if (
                    opts.page_rules_version != self._candidate_page_rules["rules_version"]
                    or (bound_subject and not re.fullmatch(r"[0-9a-f]{64}", bound_subject))
                ):
                    raise PlatformDownError("知乎规则版本或账号主体证据无效，已停止")
                self._candidate_subject_hash = bound_subject
            self._plain_text_mode = (
                self._candidate_page_rules["rules_version"] == "2026-11-26.3"
            )
        # 0) 标题硬限预检(知乎服务端也会拒,提前 fail-fast;按 rune/码点计数,中文一字一计)。
        n = len((article.title or "").strip())
        title_max = (
            self._candidate_page_rules.get("platform_specific", {}).get(
                "title_max_len", _TITLE_MAX_LEN
            )
            if self._v2_rules_enabled and self._candidate_page_rules else _TITLE_MAX_LEN
        )
        if n == 0 or n > title_max:
            raise ContentRejectedError(
                f"知乎标题长度 {n} 不合法(1~{title_max} 字)"
            )
        if (
            self._candidate_page_rules is not None
            and not self._online_rules_enabled
            and opts.declare_ai_generated
        ):
            raise ContentRejectedError("知乎本地流程未核验 AI 声明入口，已停止")
        if self._plain_text_mode:
            # Convert before touching the editor. Media are deliberately omitted;
            # all visible words remain authoritative and are read back exactly.
            self._plain_expected_text = await render_zhihu_plain_text(
                page, article.content or "", article.title or "",
            )
        elif self._candidate_page_rules is not None and not self._v2_rules_enabled:
            if not self.enable_cover or not article.cover_local_path:
                raise ContentRejectedError("知乎本地样例缺少待核验封面，已停止")
            source = bk.strip_leading_title(article.content or "")
            standalone_images = sum(
                1 for is_image, _text, _url in _split_body_segments(source) if is_image
            )
            if (
                source.count("![") != standalone_images
                or len(_MD_INLINE_IMAGE_RE.findall(source)) != standalone_images
                or re.search(r"<\s*img\b", source, re.IGNORECASE)
            ):
                raise ContentRejectedError(
                    "知乎本地正文含无法逐张核验的图片写法，已停止"
                )
        # 0b) 有传 cookie 时强制校验 z_c0(知乎登录令牌);交互式登录场景 account 不带 cookie
        # (登录态已在浏览器上下文),此时跳过预检。
        if len(account.cookies.cookies) > 0 and not _has_zc0(account):
            raise LoginRequiredError("cookie 缺 z_c0(没在登录态导出或没勾全)")

        # 1) 打开编辑器(cookie 已由 api/publish 注入,不重复注入)。
        bk.mark_pre_submit_stage("editor_navigation")
        _log.info("打开编辑器")
        if not getattr(page, "_geo_desktop_editor_prepared", False):
            try:
                await page.goto(
                    self.write_url, wait_until="commit",
                    timeout=int(self._v2_timeout("navigation_s", 30.0) * 1000),
                )
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError("打开编辑器失败", detail=str(exc)) from exc
        # 知乎 /write 是 SPA,导航后可能再客户端跳转;容忍 load 报错,以关键元素出现为准。
        try:
            await page.wait_for_load_state("load", timeout=25000)
        except Exception:  # noqa: BLE001
            pass

        # 2) 早期风控判定(cookie 不认会跳 signin;环境异常会出验证码;封号有文案)。
        await self._guard_login_and_risk(page)
        if self._candidate_page_rules is not None:
            await self._guard_candidate_editor(page)
        # 预防有头模式下工具栏上传弹原生文件框卡死:屏蔽 file input 的程序化 .click()。
        if not opts.desktop_execution:
            await self._suppress_file_dialog(page)

        cover_first = self._candidate_cover_first() and not self._plain_text_mode
        if cover_first:
            bk.mark_pre_submit_stage("cover_media")
            _log.info("本地候选先上传封面")
            await self._assert_candidate_initial_blank_fields(
                page, recheck_system=True,
            )
            try:
                await self._upload_cover(page, article.cover_local_path)
            except Exception as exc:  # noqa: BLE001 - candidate must stop before submit
                raise PlatformDownError("知乎本地封面写后回读未确认，已停止") from exc
            await self._assert_candidate_initial_cover(page)

        # 3) 标题(原生 textarea)。
        bk.mark_pre_submit_stage("title_input")
        _log.info("填标题")
        if self._candidate_page_rules is not None:
            if cover_first:
                await self._assert_candidate_initial_cover(page)
            else:
                await self._assert_candidate_subject(page)
        await self._fill_title(page, (article.title or "").strip())
        if self._candidate_page_rules is not None:
            await self._bind_candidate_editor_route(page, (article.title or "").strip())

        # 4) 封面(可选,默认开;受 cover_local_path 与 v2 steps 门禁)。
        cover_mode = self._v2_step_mode("cover") if self._v2_rules_enabled else "default"
        if (not self._plain_text_mode and self.enable_cover
                and article.cover_local_path and not cover_first
                and cover_mode != "skip"):
            bk.mark_pre_submit_stage("post_body_fields")
            _log.info("上传封面")
            if self._candidate_page_rules is not None:
                bk.mark_pre_submit_stage("cover_media")
                await self._assert_candidate_subject(page)
            try:
                await self._upload_cover(page, article.cover_local_path)
            except Exception as exc:  # noqa: BLE001 知乎封面非强制,失败只记不中断
                if (
                    (self._candidate_page_rules is not None and not self._v2_rules_enabled)
                    or (self._v2_rules_enabled and (
                        cover_mode == "required"
                        or self._v2_optional_failure_action() == "fail"
                    ))
                ):
                    raise PlatformDownError("知乎本地封面写后回读未确认，已停止") from exc
                _log.info("封面上传失败(跳过)", extra={"fields": {"err": str(exc)}})

        # 5) 正文 + 内嵌图(Draft.js)。
        bk.mark_pre_submit_stage("body_editor")
        _log.info("填纯文字正文" if self._plain_text_mode else "填正文与插图")
        if self._candidate_page_rules is not None:
            await self._assert_candidate_subject(page)
        await self._fill_body(page, article)

        # AI 生成声明(opts.declare_ai_generated 时:创作声明→「包含 AI 辅助创作」)。隔离 + 非阻断。
        decl_mode = self._v2_step_mode("declaration") if self._v2_rules_enabled else "optional"
        if decl_mode != "skip":
            bk.mark_pre_submit_stage("post_body_fields")
            await self._declare_ai(page, opts)
        # dry-run 到此为止:只验证发布按钮还在,不真发。
        bk.mark_pre_submit_stage("publish_control")
        if opts.dry_run:
            if self._candidate_page_rules is not None:
                await self._assert_candidate_subject(page)
            btn = await self._wait_publish_button(page, 15.0)
            if btn is None:
                raise PlatformDownError("dry-run 未找到可用的发布按钮")
            if self._candidate_page_rules is not None:
                await self._guard_candidate_final_state(page, article)
            _log.info("dry-run:已到发布前(未点发布)")
            return PublishResult(platform_post_id="dry-run")

        _log.info("发布")
        url, post_id, receipt = await self._click_publish_and_extract(
            page, on_step, article=article,
        )
        _log.info("完成")
        return PublishResult(
            url=url,
            platform_post_id=post_id,
            submission_receipt=receipt,
            published_at=_now_iso(),
        )

    def _v2_step_mode(self, step: str) -> str:
        if not self._v2_rules_enabled or not isinstance(self._candidate_page_rules, dict):
            return "required"
        steps = self._candidate_page_rules.get("steps") or {}
        if step in (steps.get("required_steps") or []):
            return "required"
        if step in (steps.get("optional_steps") or []):
            return "optional"
        return "skip"

    def _v2_optional_failure_action(self) -> str:
        if not self._v2_rules_enabled or not isinstance(self._candidate_page_rules, dict):
            return "log_diagnostic"
        return str((self._candidate_page_rules.get("steps") or {}).get("on_optional_failure", "log_diagnostic"))

    # ── AI 生成内容声明(创作声明→包含 AI 辅助创作)──────────────────────────────
    async def _declare_ai(self, page: "Page", opts: "PublishOpts") -> None:
        """opts.declare_ai_generated 时把「创作声明」选为「包含 AI 辅助创作」。真站校准:创作声明是弹层选择
        (无声明/虚构创作/包含 AI 辅助创作),点开后选 AI 项,均用 Playwright 真实 click。best-effort:找不到/
        点不上只记日志,绝不抛错挡发文(对齐 AI 声明 opt-in 语义)。"""
        if not opts.declare_ai_generated:
            return
        if opts.desktop_execution:
            trigger = page.get_by_text("创作声明", exact=True)
            if await trigger.count() != 1:
                raise PlatformDownError("知乎创作声明入口不唯一，已停止")
            await trigger.click(timeout=4000)
            option = page.get_by_text(re.compile(r"^包含\s*AI\s*辅助创作$"))
            if await option.count() != 1:
                raise PlatformDownError("知乎 AI 声明选项不唯一，已停止")
            await option.click(timeout=4000)
            return
        try:
            # 1) 点开「创作声明」弹层。
            m = await bk.eval_script(
                page, None, default=False, _arg=None,
                _func=r"""()=>{const lab=[...document.querySelectorAll('label,div,span,button')].find(e=>/创作声明/.test((e.textContent||'').trim())&&(e.textContent||'').trim().length<14&&e.getBoundingClientRect().width>2);if(!lab)return false;const tgt=lab.closest('button,[role=button],div')||lab;tgt.setAttribute('data-geo-aitrigger','1');return true;}""",
            )
            if not m:
                _log.info("知乎 AI 声明", extra={"fields": {"result": "no-trigger"}})
                return
            try:
                await page.locator('[data-geo-aitrigger="1"]').first.click(timeout=4000)
                await asyncio.sleep(1.2)
            except Exception:  # noqa: BLE001
                pass
            # 2) 点「包含 AI 辅助创作」选项。
            m2 = await bk.eval_script(
                page, None, default=False, _arg=None,
                _func=r"""()=>{const o=[...document.querySelectorAll('*')].find(e=>e.children.length<=1&&/包含\s*AI\s*辅助创作/.test((e.textContent||'').trim())&&(e.textContent||'').trim().length<24&&e.getBoundingClientRect().width>2);if(!o)return false;const tgt=o.closest('[role=menuitem],[role=option],li,button,[class*=item],div')||o;tgt.setAttribute('data-geo-aiopt','1');return true;}""",
            )
            if m2:
                try:
                    await page.locator('[data-geo-aiopt="1"]').first.click(timeout=4000)
                    await asyncio.sleep(0.8)
                except Exception:  # noqa: BLE001
                    pass
            # 3) 校验创作声明已变(不再「无声明」)。
            declared = await bk.eval_script(
                page, None, default=False, _arg=None,
                _func=r"""()=>{const lab=[...document.querySelectorAll('label,div')].find(e=>/创作声明/.test((e.textContent||'').trim())&&(e.textContent||'').trim().length<24);return !!lab && /AI\s*辅助|包含\s*AI/.test((lab.textContent||''));}""",
            )
            _log.info("知乎 AI 声明", extra={"fields": {"result": "declared" if declared else ("clicked" if m2 else "no-option")}})
        except Exception:  # noqa: BLE001 AI 声明失败绝不挡发文
            _log.warning("知乎 AI 声明失败", extra={"fields": {"result": "unverified"}})

    # ── 风控 ────────────────────────────────────────────────────────────────
    async def _guard_login_and_risk(self, page: "Page") -> None:
        """打开 /write 后做登录态 + 风控判定:跳 signin → LoginRequired;captcha 三重信号 →
        Captcha;封禁文案 → AccountBanned。"""
        u = page.url or ""
        if "/signin" in u or "/login" in u:
            raise LoginRequiredError("被重定向到登录页(cookie 不被认)")
        if _CAPTCHA_URL_RE.search(u):
            raise CaptchaError(f"URL 命中验证码({u}),需人工介入,绝不自动拖滑块")
        hit = await self._captcha_hit(page)
        if hit:
            raise CaptchaError(f"命中验证码信号({hit}),需人工介入")
        if await self._ban_hit(page):
            raise AccountBannedError("命中封禁信号")

    async def _captcha_hit(self, page: "Page") -> str:
        """检测验证码 DOM/文本信号,命中返回信号描述,否则空串(对齐 Go captchaHit)。"""
        dom = await bk.eval_script(
            page,
            None,
            default="",
            _func=r"""() => {
                const sels = ["[class*='Captcha']","[class*='captcha']",".SecuritySlider","[class*='SecurityCheck']"];
                for (const s of sels) { if (document.querySelector(s)) return 'dom:'+s; }
                return '';
            }""",
            _arg=None,
        )
        if isinstance(dom, str) and dom:
            return dom
        body = await self._body_text(page)
        if _CAPTCHA_TEXT_RE.search(body):
            return "text"
        return ""

    async def _ban_hit(self, page: "Page") -> bool:
        """检测封禁文案(对齐 Go banHit)。"""
        body = await self._body_text(page)
        return bool(_BAN_TEXT_RE.search(body))

    async def _body_text(self, page: "Page") -> str:
        v = await bk.eval_script(
            page,
            "() => (document.body && document.body.innerText) || ''",
            default="",
        )
        return v if isinstance(v, str) else ""

    # ── 标题(原生 textarea)─────────────────────────────────────────────────
    async def _fill_title(self, page: "Page", title: str) -> None:
        """把标题注入原生 textarea(textarea.Input,回退 placeholder 含「标题」)。

        与 Go 差异:Go 用 Focus+SelectAllText+InsertText(CDP Input 域,依赖前台焦点);此处改
        原生 value setter + 派发 input/change(走 Runtime.evaluate 在页面上下文同步执行,与前台/
        焦点无关 —— 无头共享多 tab + viewer 抢前台时不会静默落空),且整体覆盖等价 select-all+insert。

        冻结页面规则使用 Playwright 的 ``:visible`` 扩展。它不能交给原生
        ``document.querySelector``；规则路径必须先由 Locator 解析出唯一元素，再在该元素上执行
        同一套原生 setter。普通标题控件故障发生在最终提交检查点前，统一归为 platform_down。
        """
        rules = self._candidate_page_rules
        sel = (
            self._v2_selectors("title")[0]
            if self._v2_rules_enabled
            else rules["fields"]["title"]["locator"]
            if rules is not None else await self._title_selector(page)
        )
        if sel is None:
            bk.mark_failure_substage("title_control_missing")
            raise PlatformDownError("标题框未出现(textarea.Input)")
        if rules is not None or getattr(self, "_desktop_execution", False):
            try:
                target = (
                    await self._first_visible_configured(
                        page, self._v2_selectors("title")
                    )
                    if self._v2_rules_enabled else page.locator(sel)
                )
                if target is None or (
                    not self._v2_rules_enabled
                    and (await target.count() != 1 or not await target.is_visible())
                ):
                    bk.mark_failure_substage("title_control_missing")
                    raise PlatformDownError("知乎标题输入框不唯一，已停止")
                if getattr(self, "_desktop_execution", False):
                    await target.fill(title)
                    got = await target.input_value()
                else:
                    got = await self._native_set_locator_value(target, title)
                    if got != title:
                        got = await self._native_set_locator_value(target, title)
            except PlatformDownError:
                raise
            except Exception as exc:  # noqa: BLE001 - never expose page/driver detail
                bk.mark_failure_substage("title_input_unconfirmed")
                raise PlatformDownError("知乎标题控件写入失败，已停止") from exc
            if got != title:
                bk.mark_failure_substage("title_input_unconfirmed")
                raise PlatformDownError("知乎标题真实输入未生效，已停止")
            return
        got = await self._native_set_value(page, sel, title)
        if got != title:
            # 个别受控实现首次 input 派发被 debounce 吃掉,再设一次。
            got = await self._native_set_value(page, sel, title)
        if got != title:
            bk.mark_failure_substage("title_input_unconfirmed")
            raise PlatformDownError("知乎标题真实输入未生效，已停止")

    async def _title_selector(self, page: "Page") -> str | None:
        """定位标题输入框:优先 textarea.Input,回退 placeholder 含「标题」的 textarea。"""
        if await bk.has_element(page, "css", "textarea.Input", "", 30.0):
            return "textarea.Input"
        if await bk.has_element(page, "css", 'textarea[placeholder*="标题"]', "", 3.0):
            return 'textarea[placeholder*="标题"]'
        return None

    async def _native_set_value(self, page: "Page", sel: str, val: str) -> str:
        """用原型上的原生 value setter 赋值 + 派发 input/change(绕过 React 受控 .value 拦截),
        返回赋值后的 value(对齐 cnblogs 的 _NATIVE_SETTER_JS 取向)。"""
        js = """(args) => {
            const sel = args[0], val = args[1];
            const el = document.querySelector(sel);
            if (!el) return null;
            try { el.focus(); } catch (e) {}
            const proto = Object.getPrototypeOf(el);
            const desc = Object.getOwnPropertyDescriptor(proto, 'value');
            if (desc && desc.set) { desc.set.call(el, val); } else { el.value = val; }
            el.dispatchEvent(new Event('input', {bubbles: true}));
            el.dispatchEvent(new Event('change', {bubbles: true}));
            return el.value || '';
        }"""
        v = await bk.eval_script(page, None, default=None, _func=js, _arg=[sel, val])
        return v if isinstance(v, str) else ""

    async def _native_set_locator_value(self, target, val: str) -> str:
        """Set a value on an already resolved Playwright locator.

        Keeping selector resolution outside page JavaScript is required for frozen rules that
        intentionally contain Playwright-only pseudo classes such as ``:visible``.
        """
        js = """(el, val) => {
            try { el.focus(); } catch (e) {}
            const proto = Object.getPrototypeOf(el);
            const desc = Object.getOwnPropertyDescriptor(proto, 'value');
            if (desc && desc.set) { desc.set.call(el, val); } else { el.value = val; }
            el.dispatchEvent(new Event('input', {bubbles: true}));
            el.dispatchEvent(new Event('change', {bubbles: true}));
            return el.value || '';
        }"""
        value = await target.evaluate(js, val)
        return value if isinstance(value, str) else ""

    # ── 正文(Draft.js)──────────────────────────────────────────────────────
    async def _verify_plain_body(self, page: "Page") -> None:
        """Compare all rendered words in order; never log either string."""
        self._body_write_result = None
        if not self._plain_body_dispatched or not self._plain_expected_text:
            raise PlatformDownError("知乎纯文字正文派发证据缺失，已停止")
        await self._body_target(page)
        body = page.locator(_MARKED_BODY_SELECTOR)
        try:
            if await body.count() != 1 or not await body.is_visible():
                raise PlatformDownError("知乎纯文字正文锚点不唯一，已停止")
            if await body.locator("img").count():
                raise FormatRepairExhaustedError(
                    "知乎纯文字正文出现图片，已停止",
                    format_validation={"failure_stage": "readback.zhihu.plain_image_present"},
                )
            actual = normalize_zhihu_visible_text(await body.inner_text(timeout=1500))
        except (PlatformDownError, FormatRepairExhaustedError):
            raise
        except Exception:  # noqa: BLE001 page errors can contain text or URLs
            raise FormatRepairExhaustedError(
                "知乎纯文字正文无法回读，已停止",
                format_validation={"failure_stage": "readback.zhihu.plain_read_error"},
            ) from None
        expected = normalize_zhihu_visible_text(self._plain_expected_text)
        if not actual or actual != expected:
            raise FormatRepairExhaustedError(
                "知乎纯文字正文不匹配，已停止",
                format_validation={
                    "failure_stage": "readback.zhihu.plain_text_mismatch",
                    "expected_length": min(len(expected), 65535),
                    "actual_length": min(len(actual), 65535),
                },
            )
        summary = bk.StructureSummary(text_length=min(len(expected), 65535))
        self._body_write_result = bk.BodyWriteResult(
            strategy="insert_text",
            capability="plain",
            expected_structure=summary,
            actual_structure=summary,
            text_coverage=1.0,
            format_preserved=False,
            draft_reloaded=False,
            reason="editor_text_verified",
        )

    async def _fill_body_plain(self, page: "Page") -> int:
        """Dispatch visible text once, then require exact ordered readback."""
        bk.mark_pre_submit_stage("body_write")
        self._body_write_result = None
        if not self._plain_expected_text or self._plain_body_dispatched:
            raise PlatformDownError("知乎纯文字正文状态无效，已停止")
        self._body_editor = None
        if not await self._resolve_body_editor(
            page, timeout=self._v2_timeout("field_s", 20.0)
        ):
            raise PlatformDownError("知乎纯文字编辑器未出现，已停止")
        if self._candidate_page_rules is None:
            raise PlatformDownError("知乎纯文字正式路由尚未启用，已停止")
        if (
            self._v2_rules_enabled
            and self._candidate_page_rules.get("policies", {}).get(
                "allow_draft_clear"
            ) is True
        ):
            await self._clear_body_for_repair(page)
        else:
            # v1 candidates retain the frozen blank-draft requirement.
            for sample in range(2):
                editor = await self._body_target(page)
                state = await bk.eval_script(
                    editor.root, None, default="probe_error",
                    _func=_BODY_EMPTY_STATE_JS, _arg=editor.selector,
                )
                if state != "empty":
                    raise FormatRepairExhaustedError(
                        "知乎本地正文出现回填或状态不明，已停止",
                        format_validation={"failure_stage": "clear.zhihu.plain_body"},
                    )
                if sample == 0:
                    await asyncio.sleep(0.8)
        self._plain_body_dispatched = True
        try:
            await self._type_plain(page, self._plain_expected_text)
        except Exception:  # noqa: BLE001 partial writes must never retry
            raise FormatRepairExhaustedError(
                "知乎纯文字正文写入未确认，已停止",
                format_validation={"failure_stage": "write.zhihu.plain_keyboard"},
            ) from None
        await self._verify_plain_body(page)
        return 0

    async def _fill_body(self, page: "Page", article: Article) -> int:
        """Write the selected Zhihu body policy once, before final submission."""
        if self._plain_text_mode:
            return await self._fill_body_plain(page)
        self._body_editor = None
        self._body_image_source_map = {}
        self._body_write_result = None
        self._body_write_substage = ""
        self._body_clear_diagnostic: dict[str, str] = {}
        if self.body_mode != _BODY_MODE_PASTE:
            raise PlatformDownError("知乎富文本正文禁止使用纯文本模式")
        if not await self._resolve_body_editor(
            page, timeout=self._v2_timeout("field_s", 20.0)
        ):
            await _log_body_selector_failure(page, "initial")
            raise PlatformDownError("Draft.js 编辑器未出现(.public-DraftEditor-content)")
        authoritative_markdown = bk.strip_leading_title(article.content or "")
        inline = article.inline_images or {}
        uploaded_by_strategy: dict[str, int] = {}
        # Each write path owns a fresh, observed source mapping.  We never infer
        # image identity from its final DOM position: doing so would make a
        # reordered body look valid.
        uploaded_image_sources: dict[str, dict[str, str]] = {}

        async def render(source: str) -> str:
            # The payload remains authoritative Markdown.  Each strategy parses
            # it independently; no fallback consumes a prior write result.
            return source

        def summarize_expected(source: str) -> bk.StructureSummary:
            return _expected_desktop_body_structure(source, inline)

        async def clear() -> None:
            await self._clear_body_for_repair(page)

        async def write_segmented(source: str, strategy: str) -> bool:
            uploaded = 0
            written_text = False
            source_map: dict[str, str] = {}
            uploaded_image_sources[strategy] = source_map
            for is_image, seg_md, img_url in _split_body_segments(source):
                if is_image:
                    self._body_write_substage = "image_mapping"
                    local = _resolve_inline_local(img_url, inline)
                    if not local:
                        continue
                    self._body_write_substage = "image_upload"
                    cdn_src = await self._upload_inline_image(page, local)
                    self._body_write_substage = "source_identity"
                    cdn_key = _canonical_image_src(cdn_src)
                    source_identity = _canonical_image_src(img_url)
                    if not cdn_key or not source_identity:
                        return False
                    previous = source_map.get(cdn_key)
                    if previous is not None and previous != source_identity:
                        # CDN deduplication made two distinct authoritative
                        # images indistinguishable; fail closed rather than
                        # fabricate order evidence.
                        return False
                    source_map[cdn_key] = source_identity
                    uploaded += 1
                    self._body_write_substage = ""
                    continue
                if not seg_md.strip():
                    continue
                html = _render_markdown_to_html(_strip_markdown_images(seg_md))
                if not html.strip():
                    continue
                self._body_write_substage = "paste_dispatch"
                ok = await self._write_html_only_paste(page, html)
                if not ok:
                    return False
                written_text = True
                self._body_write_substage = ""
            uploaded_by_strategy[strategy] = uploaded
            return written_text or uploaded > 0

        def path(name: str) -> bk.BodyWriteStrategy:
            async def write(source: str) -> bool:
                return await write_segmented(source, name)

            def summarize_actual(html: str) -> bk.StructureSummary:
                return _summarize_mapped_body(
                    html,
                    uploaded_image_sources.get(name, {}),
                )

            return bk.BodyWriteStrategy(
                name,
                render,
                clear,
                write,
                summarize_expected=summarize_expected,
                summarize_actual=summarize_actual,
            )

        result = await bk.execute_body_write_repair(
            authoritative_source=authoritative_markdown,
            capability="rich",
            # The first write may already have reached Draft.js even when its
            # return value is uncertain. Use the requested rendered-body paste
            # directly, once, instead of starting with an internal state API.
            strategies=(path("clipboard_html"),),
        )
        if not result.dispatched:
            failure_stage = result.failure_stage
            if failure_stage == "clear" and self._body_write_substage in {
                "blank_probe", "draft_clear",
            }:
                failure_stage = f"clear.zhihu.{self._body_write_substage}"
            if failure_stage == "write" and self._body_write_substage in {
                "paste_dispatch", "image_mapping", "image_upload",
                "image_toolbar", "image_file_input", "image_file_dispatch",
                "image_cdn_identity", "source_identity",
            }:
                error_type = result.attempts[-1].error_type if result.attempts else ""
                error_category = {
                    "PlatformDownError": "platform_down",
                    "TimeoutError": "timeout",
                    "OtherError": "other",
                }.get(error_type, "other")
                failure_stage = f"write.zhihu.{self._body_write_substage}.{error_category}"
            raise FormatRepairExhaustedError(
                "知乎正文粘贴未确认，已在最终提交前中止",
                detail=result.reason,
                format_validation={
                    "strategy": result.strategy,
                    "capability": result.capability,
                    "text_coverage": result.text_coverage,
                    "format_preserved": result.format_preserved,
                    "draft_reloaded": result.draft_reloaded,
                    "reason": result.reason,
                    "failure_stage": failure_stage,
                    "clear_diagnostic": self._body_clear_diagnostic,
                    "expected_structure": _structure_counts(result.expected_structure),
                    "actual_structure": _structure_counts(result.actual_structure),
                },
            )
        self._body_image_source_map = dict(
            uploaded_image_sources.get(result.strategy, {})
        )
        self._body_write_result = result
        # dispatchEvent(paste) only proves that the event was sent. Draft.js
        # may ignore it while leaving the editor and publish button in place.
        # Read the marked editor once before treating the body as filled;
        # never dispatch another paste when this readback is inconclusive.
        state, actual = await self._body_readback_state(page, article)
        if state != "matched" and len(authoritative_markdown) > 2000:
            # Draft.js may still be reconciling a long paste. Observe the same
            # editor longer without dispatching a second paste or final click.
            deadline = asyncio.get_running_loop().time() + min(
                20.0, max(3.0, len(authoritative_markdown) / 400),
            )
            while state != "matched" and asyncio.get_running_loop().time() < deadline:
                await asyncio.sleep(0.25)
                state, actual = await self._body_readback_state(page, article)
        if state != "matched":
            expected = _expected_desktop_body_structure(authoritative_markdown, inline)
            substage = {
                "marker_unavailable": "zhihu_readback_marker_unavailable",
                "read_error": "zhihu_readback_error",
                "empty": "zhihu_readback_empty",
                "text_mismatch": "zhihu_readback_text_mismatch",
                "quote_mismatch": "zhihu_readback_quote_mismatch",
                "paragraph_mismatch": "zhihu_readback_paragraph_mismatch",
                "structure_mismatch": "zhihu_readback_structure_mismatch",
            }[state]
            if state == "paragraph_mismatch" and self._paragraph_diagnostic in {
                "merged", "unmarked", "empty_omitted",
            }:
                substage = f"zhihu_readback_paragraph_{self._paragraph_diagnostic}"
            bk.mark_failure_substage(substage)
            raise FormatRepairExhaustedError(
                "知乎正文写入未确认，已在最终提交前中止",
                detail="body_readback_failed",
                format_validation={
                    "strategy": result.strategy,
                    "capability": result.capability,
                    "reason": "body_readback_failed",
                    "failure_stage": f"readback.zhihu.{state}",
                    "text_coverage": bk.text_coverage(expected, actual),
                    "expected_structure": _structure_counts(expected),
                    "actual_structure": _structure_counts(actual),
                },
            )
        return uploaded_by_strategy.get(result.strategy, 0)

    async def _body_readback_state(
        self, page: "Page", article: Article
    ) -> tuple[str, bk.StructureSummary]:
        """Compare one live marked editor with the assigned body, without text output."""
        self._paragraph_diagnostic = "other"
        empty = bk.StructureSummary()
        try:
            body = page.locator(_MARKED_BODY_SELECTOR)
            if await body.count() != 1 or not await body.is_visible():
                return "marker_unavailable", empty
            markup = await body.inner_html(timeout=1500)
        except Exception:  # noqa: BLE001 browser errors can contain private data
            return "read_error", empty
        actual = _summarize_mapped_body(markup, self._body_image_source_map)
        if actual.text_length == 0:
            return "empty", actual
        expected_html = _expected_desktop_body_html(
            bk.strip_leading_title(article.content or ""), article.inline_images or {}
        )
        expected = bk.summarize_html_structure(
            expected_html, normalize_quote_paragraphs=True,
        )
        if bk.text_coverage(expected, actual) != 1.0:
            return "text_mismatch", actual
        if not bk.format_structure_preserved(expected, actual, "rich"):
            if (actual.blockquote != expected.blockquote
                    or actual.blockquote_fingerprint != expected.blockquote_fingerprint):
                return "quote_mismatch", actual
            if (actual.paragraph != expected.paragraph
                    or actual.paragraph_fingerprint != expected.paragraph_fingerprint):
                try:
                    self._paragraph_diagnostic = _classify_paragraph_difference(
                        expected_html, markup, expected, actual,
                    )
                except Exception:  # noqa: BLE001 diagnostic failure must not mask stop
                    self._paragraph_diagnostic = "other"
                return "paragraph_mismatch", actual
            return "structure_mismatch", actual
        # A one-paragraph Markdown quote and one Draft.js quote block are
        # equivalent. Multiple paragraphs inside one quote must remain
        # separate; the shared quote-text fingerprint alone cannot prove it.
        if _quote_paragraph_shape(expected_html) != _quote_paragraph_shape(markup):
            return "quote_mismatch", actual
        return "matched", actual

    async def desktop_validate_editor_content(
        self, page: "Page", article: Article, submitted_title: str
    ) -> None:
        """Compare the live Draft.js body with this publisher's exact transform."""
        if submitted_title != " ".join((article.title or "").strip().split()):
            raise RuntimeError("知乎页面标题与派发文章不一致，Agent 已停止")
        if self._body_write_result is None or not self._body_write_result.dispatched:
            raise RuntimeError("知乎正文写入证据缺失，Agent 已停止")
        state, _actual = await self._body_readback_state(page, article)
        if state == "marker_unavailable":
            raise RuntimeError("知乎正文编辑器无法唯一回读，Agent 已停止")
        if state != "matched":
            raise RuntimeError("知乎页面正文或图片与派发文章不一致，Agent 已停止")

    async def _resolve_body_editor(self, page: "Page", *, timeout: float) -> bool:
        """Resolve one safe Draft.js body and replace the marker atomically."""
        selectors = (
            self._v2_selectors("body")
            if self._v2_rules_enabled else _BODY_EDITOR_SELECTORS
        )
        self._body_editor = await fk.resolve_body_editor(
            page,
            selectors,
            timeout=timeout,
            marker=_BODY_EDITOR_MARKER,
            compact_dedicated_selectors=selectors,
        )
        return self._body_editor is not None

    async def _body_target(self, page: "Page") -> fk.DetectedEditor:
        if self._body_editor is not None:
            # Draft.js may replace its contenteditable node during an SPA update.
            # A cached marker on a detached or hidden node must not be used for
            # later segments or treated as proof that the editor still exists.
            current = await bk.eval_script(
                self._body_editor.root,
                None,
                default=False,
                _func="""sel => {
                    const matches = document.querySelectorAll(sel);
                    if (matches.length !== 1) return false;
                    const el = matches[0];
                    return el.isConnected && el.getClientRects().length > 0 &&
                        (el.isContentEditable || el.getAttribute('contenteditable') === 'true');
                }""",
                _arg=self._body_editor.selector,
            )
            if current:
                return self._body_editor
        # One immediate, read-only resolution re-marks a unique safe candidate.
        # Do not write or save a draft while recovering from a replaced node.
        if not await self._resolve_body_editor(page, timeout=0.0):
            await _log_body_selector_failure(page, "reacquire")
            raise PlatformDownError("知乎正文编辑器已失效且无法安全重新定位")
        assert self._body_editor is not None
        return self._body_editor

    async def _clear_body_for_repair(self, page: "Page") -> None:
        if self._candidate_page_rules is not None:
            await self._assert_candidate_subject(page)
        # A fresh Draft.js editor already has an empty model. Browser-level
        # selectAll/delete on that empty contenteditable can corrupt its DOM
        # reconciliation: the paste reaches EditorState while the visible
        # editor remains empty. Only skip the destructive clear when a unique
        # marked editor is provably empty; otherwise use Draft.js keyboard
        # events and require a second empty-state check before any paste.
        self._body_write_substage = "blank_probe"
        editor = await self._body_target(page)
        state = await bk.eval_script(
            editor.root,
            None,
            default="probe_error",
            _func=_BODY_EMPTY_STATE_JS,
            _arg=editor.selector,
        )
        if state == "empty":
            return
        allow_v2_clear = bool(
            self._v2_rules_enabled
            and self._candidate_page_rules
            and self._candidate_page_rules.get("policies", {}).get(
                "allow_draft_clear"
            ) is True
        )
        if self._candidate_page_rules is not None and not allow_v2_clear:
            raise PlatformDownError("知乎本地正文已回填或状态不明，已停止")
        if state != "nonempty":
            bk.mark_failure_substage("zhihu_blank_probe")
            raise PlatformDownError("知乎旧草稿状态无法确认，已停止")
        self._body_write_substage = "draft_clear"
        before = _safe_body_clear_shape(await bk.eval_script(
            editor.root, None, default="probe_error",
            _func=_BODY_CLEAR_SHAPE_JS, _arg=editor.selector,
        ))
        # execCommand can remove rendered text without updating EditorState
        # (especially with a heading), or leave a bare <br> instead of the
        # Draft.js empty placeholder. A real key event goes through Draft.js.
        try:
            await editor.locator.press("ControlOrMeta+A")
        except Exception:
            bk.mark_failure_substage("zhihu_draft_clear_select")
            self._body_clear_diagnostic = await _log_failed_draft_clear(editor, before, "select")
            raise
        try:
            await editor.locator.press("Backspace")
        except Exception:
            bk.mark_failure_substage("zhihu_draft_clear_delete")
            self._body_clear_diagnostic = await _log_failed_draft_clear(editor, before, "delete")
            raise
        after = await bk.eval_script(
            editor.root, None, default="probe_error",
            _func=_BODY_EMPTY_STATE_JS, _arg=editor.selector,
        )
        if after != "empty":
            bk.mark_failure_substage("zhihu_draft_clear_verify")
            self._body_clear_diagnostic = await _log_failed_draft_clear(editor, before, "verify")
            raise PlatformDownError("知乎旧草稿清空后无法核验，已停止")


    async def _write_html_only_paste(self, page: "Page", html: str) -> bool:
        if self._candidate_page_rules is not None:
            await self._assert_candidate_subject(page)
        await self._focus_editor(page)
        editor = await self._body_target(page)
        if getattr(self, "_desktop_execution", False):
            async with _NATIVE_CLIPBOARD_LOCK:
                parsed = urlsplit(page.url)
                if parsed.scheme != "https" or parsed.hostname != "zhuanlan.zhihu.com":
                    return False
                await page.context.grant_permissions(
                    ["clipboard-write"],
                    origin=f"{parsed.scheme}://{parsed.netloc}",
                )
                try:
                    prepared = await bk.eval_script(
                        page, None, default=False,
                        _func="""async html => {
                            if (!navigator.clipboard?.write || !window.ClipboardItem) return false;
                            await navigator.clipboard.write([new ClipboardItem({
                                'text/html': new Blob([html], {type: 'text/html'}),
                                'text/plain': new Blob([new DOMParser().parseFromString(html,'text/html').body.textContent || ''], {type: 'text/plain'})
                            })]);
                            return true;
                        }""",
                        _arg=html,
                    )
                    if not prepared:
                        return False
                    await editor.locator.click()
                    await page.keyboard.press("ControlOrMeta+End")
                    await page.keyboard.press("ControlOrMeta+v")
                    await asyncio.sleep(0.2)
                    return True
                finally:
                    cleared = await bk.eval_script(
                        page, "async () => { await navigator.clipboard.writeText(''); return true; }",
                        default=False,
                    )
                    if not cleared:
                        raise PlatformDownError("知乎隔离会话剪贴板清理失败，已停止")
        written = await bk.synthetic_paste_html(editor.root, editor.selector, html)
        await asyncio.sleep(0.2)
        return written

    async def _focus_editor(self, page: "Page") -> None:
        """点击并 focus Draft.js 编辑器,确保 caret 落在里面(对齐 Go focusEditor)。"""
        editor = await self._body_target(page)
        if getattr(self, "_desktop_execution", False):
            await editor.locator.click()
            await page.keyboard.press("ControlOrMeta+End")
            return
        await bk.eval_script(
            editor.root,
            None,
            default=False,
            _func="""(sel) => {
                const e = document.querySelector(sel);
                if (!e) return false;
                try { e.scrollIntoView(); } catch (x) {}
                try { e.focus(); } catch (x) {}
                return true;
            }""",
            _arg=editor.selector,
        )


    async def _type_plain(self, page: "Page", text: str) -> None:
        """真键盘 insert_text 把纯文本逐段灌进 Draft.js,段间 Enter(body_mode=plain 用)。"""
        if self._plain_text_mode and self._candidate_page_rules is not None:
            await self._assert_candidate_subject(page)
        await self._focus_editor(page)
        lines = text.split("\n")
        for i, ln in enumerate(lines):
            if ln:
                if self._plain_text_mode and self._candidate_page_rules is not None:
                    await self._assert_candidate_subject(page, recheck_system=False)
                try:
                    await page.keyboard.insert_text(ln)
                except Exception:  # noqa: BLE001 browser details can contain draft text
                    raise UnknownError("输入正文失败") from None
            if i < len(lines) - 1:
                if self._plain_text_mode and self._candidate_page_rules is not None:
                    await self._assert_candidate_subject(page, recheck_system=False)
                await page.keyboard.press("Enter")

    # ── 插图(工具栏上传)─────────────────────────────────────────────────────
    async def _upload_inline_image(self, page: "Page", local_path: str) -> str:
        """走知乎正文工具栏图片上传:点 [aria-label="图片"] → 知乎页内 attach 隐藏 input[type=file]
        → 直接 set_input_files(绕系统文件框)→ 轮询编辑器里新出现的 figure 且 img.src 已是 http
        (zhimg CDN)判完成。失败 raise(由 _fill_body 跳过该图)。"""
        if self._candidate_page_rules is not None:
            await self._assert_candidate_subject(page)
        self._body_write_substage = "image_toolbar"
        await self._focus_editor(page)
        editor = await self._body_target(page)
        before_sources = await self._uploaded_image_sources(page)

        # 点工具栏「图片」按钮(合成 click,React 委托能收到;file dialog 已被 suppress)。
        if getattr(self, "_desktop_execution", False):
            rules = self._candidate_page_rules
            image_selector = (
                rules["fields"]["image_toolbar"]["locator"]
                if rules is not None else '[aria-label="图片"]:visible'
            )
            image_button = page.locator(image_selector)
            if await image_button.count() != 1:
                raise PlatformDownError("知乎图片按钮不唯一，已停止")
            await image_button.click(timeout=5000)
            clicked = True
        else:
            clicked = await bk.eval_script(
            editor.root,
            None,
            default=False,
            _func="""() => {
                const b = document.querySelector('[aria-label="图片"]') ||
                    [...document.querySelectorAll('button,[role="button"],span,div')].find(e => (e.getAttribute && e.getAttribute('aria-label'))==='图片');
                if (!b) return false;
                b.click();
                return true;
            }""",
            _arg=None,
            )
        if not clicked:
            bk.mark_failure_substage("image_toolbar_missing")
            raise PlatformDownError("找不到工具栏「图片」按钮")

        # 等知乎 attach 出 image 文件输入,直接 set_input_files。
        self._body_write_substage = "image_file_input"
        file_sel = 'input[type="file"][accept*="image"]'
        v2_file_input = None
        if self._v2_rules_enabled:
            modal_selector = self._candidate_page_rules.get(
                "platform_specific", {}
            ).get("body_image_modal_selector", ".Modal-content:visible")
            modal = page.locator(modal_selector)
            try:
                await modal.wait_for(
                    state="visible",
                    timeout=int(self._v2_timeout("field_s", 20.0) * 1000),
                )
                if await modal.count() >= 1:
                    modal_input = modal.first.locator(file_sel)
                    if await modal_input.count() >= 1:
                        v2_file_input = modal_input.first
            except Exception:  # noqa: BLE001 fall back to the editor-owned input
                v2_file_input = None
            if v2_file_input is None:
                editor_input = editor.root.locator(file_sel)
                try:
                    if await editor_input.count() >= 1:
                        v2_file_input = editor_input.first
                except Exception:  # noqa: BLE001 handled by the fixed failure below
                    v2_file_input = None
            if v2_file_input is None:
                raise PlatformDownError("知乎图片文件输入未出现，已停止")
        elif self._candidate_page_rules is not None:
            # The PostEditor input remains attached while the current dialog
            # owns a second input. Never choose one by document order.
            upload_rules = self._candidate_page_rules["fields"]["body_image_upload"]
            modal = page.locator(upload_rules["modal_locator"])
            try:
                await modal.wait_for(state="visible", timeout=8000)
            except Exception as exc:  # noqa: BLE001 browser details can contain URLs
                raise PlatformDownError("知乎本地图片弹窗未出现，已停止") from exc
            if await modal.count() != upload_rules["count"]:
                raise PlatformDownError("知乎本地图片弹窗不唯一，已停止")
            modal_input = modal.locator(upload_rules["input_locator"])
            if (await modal_input.count() != upload_rules["count"]
                    or await modal_input.get_attribute("type") != "file"
                    or not await modal_input.is_enabled()):
                raise PlatformDownError("知乎本地图片弹窗输入不唯一或不可用，已停止")
            await self._assert_candidate_subject(page)
        elif not await bk.has_element(editor.root, "css", file_sel, "", 8.0):
            raise PlatformDownError("图片文件输入未 attach")
        try:
            self._body_write_substage = "image_file_dispatch"
            if self._v2_rules_enabled:
                await v2_file_input.set_input_files(local_path)
            elif self._candidate_page_rules is not None:
                await modal_input.set_input_files(local_path)
            else:
                await bk.set_files_on_input(editor.root, file_sel, local_path)
        except Exception as exc:  # noqa: BLE001
            raise UnknownError("插图 set_input_files 失败", detail=str(exc)) from exc

        # 轮询:编辑器里「已落定 CDN 图」数量比上传前多 1。知乎自动化场景 CDN 同步偶发要 60-90s。
        self._body_write_substage = "image_cdn_identity"
        uploaded_src = await self._wait_image_uploaded(
            page, before_sources, self._v2_timeout("upload_s", 90.0)
        )
        await self._focus_editor(page)  # 上传后焦点会跑到工具栏,重新 focus 编辑器
        return uploaded_src

    async def _uploaded_image_sources(self, page: "Page") -> list[str]:
        """Return unambiguous Zhihu CDN identities inside the body editor."""
        editor = await self._body_target(page)
        values = await bk.eval_script(
            editor.root,
            None,
            default=[],
            _func="""(sel) => {
                const root = document.querySelector(sel);
                if (!root) return [];
                const source = im => {
                    const candidates = ['data-original','data-actual-src','data-src','src']
                        .map(name => im.getAttribute(name) || '');
                    const valid = candidates.filter(value => {
                        try {
                            const url = new URL(value, location.href);
                            return url.protocol === 'https:' &&
                                /(^|\\.)zhimg\\.com$/i.test(url.hostname);
                        } catch (_) { return false; }
                    });
                    const identities = [...new Set(valid.map(value => {
                        const url = new URL(value, location.href);
                        return url.origin + url.pathname;
                    }))];
                    return identities.length === 1 ? new URL(valid[0], location.href).href : '';
                };
                return [...root.querySelectorAll('img')].map(source).filter(Boolean);
            }""",
            _arg=editor.selector,
        )
        if not isinstance(values, list):
            return []
        return [str(value) for value in values if isinstance(value, str) and value]

    async def _wait_image_uploaded(
        self, page: "Page", before_sources: list[str], timeout: float
    ) -> str:
        """Wait for exactly one newly settled CDN image and return its source."""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while True:
            current = await self._uploaded_image_sources(page)
            if len(current) > len(before_sources):
                remaining = Counter(_canonical_image_src(src) for src in before_sources)
                additions: list[str] = []
                for source in current:
                    key = _canonical_image_src(source)
                    if remaining[key] > 0:
                        remaining[key] -= 1
                    else:
                        additions.append(source)
                if len(additions) == 1:
                    return additions[0]
                bk.mark_failure_substage("image_identity_unconfirmed")
                raise PlatformDownError("插图上传结果不唯一，无法证明图片身份和顺序")
            if loop.time() >= deadline:
                editor = await self._body_target(page)
                temporary = await bk.eval_script(
                    editor.root, None, default=False,
                    _func="""sel => {
                        const root = document.querySelector(sel);
                        return !!root && [...root.querySelectorAll('img')].some(im =>
                            ['src','data-original','data-actual-src','data-src'].some(name =>
                                /^(data:|blob:)/.test(im.getAttribute(name) || '')));
                    }""",
                    _arg=editor.selector,
                )
                bk.mark_failure_substage(
                    "image_source_temporary" if temporary else "image_upload_timeout"
                )
                raise PlatformDownError("插图上传超时(没出现新的 CDN 图)")
            await asyncio.sleep(0.8)

    async def _suppress_file_dialog(self, page: "Page") -> None:
        """屏蔽 file input 的程序化 .click()(知乎工具栏会 input.click() 拉系统文件框,有头会卡)。
        我们一律 set_input_files 灌文件,不需要真打开系统框(对齐 Go suppressFileDialog)。"""
        await bk.eval_script(
            page,
            None,
            default=True,
            _func="""() => {
                if (window.__geoNoFileDialog) return true;
                window.__geoNoFileDialog = 1;
                const orig = HTMLInputElement.prototype.click;
                HTMLInputElement.prototype.click = function () {
                    try { if ((this.type||'').toLowerCase()==='file') return; } catch(e){}
                    return orig.apply(this, arguments);
                };
                return true;
            }""",
            _arg=None,
        )

    # ── 封面(可选,best-effort)─────────────────────────────────────────────
    async def _upload_cover(self, page: "Page", cover_path: str) -> None:
        """知乎文章封面:直接对常驻隐藏 input.UploadPicture-input set_input_files(不点 tile/不弹系统
        框/不裁剪/不污染正文)。完成信号=DraftEditor 之外出现 zhimg CDN 预览图。本步在 _fill_body 之前
        跑,故此刻正文还没图,DraftEditor 外的 zhimg 图=封面(对齐 Go uploadCover)。"""
        if self._v2_rules_enabled:
            for selector in self._v2_selectors("cover"):
                try:
                    candidates = page.locator(selector)
                    count = await candidates.count()
                    for index in range(count):
                        candidate = candidates.nth(index) if count > 1 else candidates
                        if (
                            await candidate.get_attribute("type") == "file"
                            and await candidate.is_enabled()
                        ):
                            await candidate.set_input_files(cover_path)
                            return
                except Exception:  # noqa: BLE001 optional ordered fallbacks
                    continue
            raise PlatformDownError("知乎封面文件输入未出现")
        if self._candidate_page_rules is not None:
            await self._upload_candidate_cover(page, cover_path)
            return
        # 滚到底让「发布设置」(含封面框)渲染。
        if getattr(self, "_desktop_execution", False):
            await page.mouse.wheel(0, 1600)
        else:
            await bk.eval_script(page, "() => window.scrollTo(0, document.body.scrollHeight)")
        await asyncio.sleep(0.6)
        cover_sel = "input.UploadPicture-input"
        if not await bk.has_element(page, "css", cover_sel, "", 8.0):
            raise PlatformDownError("封面专用输入框(input.UploadPicture-input)未出现")
        await bk.set_files_on_input(page, cover_sel, cover_path)
        # 等封面上传完成:DraftEditor 之外出现 zhimg CDN 预览图(本步在 _fill_body 前,正文尚无图)。
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 20.0
        while loop.time() < deadline:
            r = await bk.eval_script(
                page,
                None,
                default=False,
                _func="""() => [...document.querySelectorAll('img')].some(i => { const s=i.src||i.getAttribute('src')||''; return /zhimg\\.com/.test(s) && !i.closest('.public-DraftEditor-content'); })""",
                _arg=None,
            )
            if r:
                return
            await asyncio.sleep(0.5)
        # 超时也不报错:封面非强制,可能 CDN 预览延迟(服务端已收到 set_input_files 的图)。

    async def _upload_candidate_cover(self, page: "Page", cover_path: str) -> None:
        """Local-only cover upload: one owned input and one loaded CDN preview."""
        assert self._candidate_page_rules is not None
        cover = self._candidate_page_rules["fields"]["cover"]
        saved = bool(self._candidate_editor_path) and (
            self._candidate_editor_path
            != self._candidate_page_rules["routes"]["editor_path"]
        )
        self._candidate_cover_phase = "stabilize_before_file"
        if saved:
            await self._stabilize_candidate_cover_layout(page, cover)
        self._candidate_cover_phase = "target_before_file"
        _owner, scope, file_input = await self._candidate_cover_targets(
            page, cover, saved=saved,
        )
        images = scope.locator("img")
        icon_count = (
            await self._candidate_saved_cover_icon_count(scope, cover) if saved else 0
        )
        if (
            await images.evaluate_all(_CANDIDATE_COVER_PRESENT_JS)
            or await images.count() != icon_count
            or (
                saved and icon_count != (
                    0 if self._candidate_cover_layout == "visible_empty" else 1
                )
            )
        ):
            self._candidate_cover_phase = "preexisting_content"
            raise PlatformDownError("知乎本地封面已有预览，已停止")
        if saved:
            await self._assert_candidate_cover_identity(page, recheck_system=True)
            observed, _scope, file_input, _present = (
                await self._observe_candidate_saved_cover(
                    page, cover, uploaded=False,
                )
            )
            if observed != self._candidate_cover_layout:
                raise PlatformDownError("知乎本地草稿封面布局已变化，已停止")
        else:
            if self._candidate_cover_first():
                await self._assert_candidate_initial_blank_fields(
                    page, recheck_system=True,
                )
                if (
                    await file_input.get_attribute("type") != "file"
                    or not await file_input.is_enabled()
                ):
                    raise PlatformDownError("知乎本地新稿封面输入不可用，已停止")
            else:
                await self._assert_candidate_subject(page)
        probe = (
            _CandidateCoverProbe(page)
            if self._candidate_cover_probe_enabled else None
        )
        if probe is not None:
            await probe.start()
        try:
            self._candidate_cover_phase = "file_dispatch"
            await file_input.set_input_files(cover_path)
            deadline = asyncio.get_event_loop().time() + 20.0
            transitioned = False
            transient_after_file = False
            while asyncio.get_event_loop().time() < deadline:
                transient_after_file = False
                self._candidate_cover_phase = "target_after_file"
                if saved:
                    await self._assert_candidate_cover_identity(page)
                    observed, scope, _file_input, present = (
                        await self._observe_candidate_saved_cover(
                            page, cover, uploaded=True,
                        )
                    )
                    if observed != self._candidate_cover_layout:
                        if (
                            transitioned
                            or self._candidate_cover_layout != "visible_empty"
                            or observed != "hidden_icon"
                        ):
                            raise PlatformDownError(
                                "知乎本地草稿封面布局已变化，已停止"
                            )
                        self._candidate_cover_layout = observed
                        transitioned = True
                else:
                    if self._candidate_cover_first():
                        ready = await self._assert_candidate_initial_blank_fields(
                            page, after_file=True,
                            allow_transient=self._candidate_cover_autosave(),
                        )
                        if not ready:
                            transient_after_file = True
                            await asyncio.sleep(0.5)
                            continue
                    saved_after_file = bool(
                        self._candidate_cover_autosave()
                        and self._candidate_editor_path
                    )
                    if self._candidate_cover_first():
                        self._candidate_cover_phase = "after_file_target"
                    if self._candidate_cover_autosave():
                        target = await self._candidate_cover_targets_after_file(
                            page, cover, saved=saved_after_file,
                        )
                        if target is None:
                            transient_after_file = True
                            await asyncio.sleep(0.5)
                            continue
                        _owner, scope, _file_input = target
                    else:
                        _owner, scope, _file_input = await self._candidate_cover_targets(
                            page, cover, saved=saved_after_file,
                            allow_unbound=saved_after_file,
                            probe_layout=saved_after_file,
                        )
                    if self._candidate_cover_first():
                        self._candidate_cover_phase = "after_file_present"
                    try:
                        present = await scope.locator("img").evaluate_all(
                            _CANDIDATE_COVER_PRESENT_JS
                        )
                    except Exception:  # noqa: BLE001 - a detached SPA scope may settle
                        if not self._candidate_cover_autosave():
                            raise
                        transient_after_file = True
                        await asyncio.sleep(0.5)
                        continue
                images = scope.locator("img")
                self._candidate_cover_phase = "preview_readback"
                current = await images.evaluate_all(_CANDIDATE_COVER_PREVIEW_JS)
                icon_count = (
                    await self._candidate_saved_cover_icon_count(scope, cover)
                    if saved else 0
                )
                if not saved and saved_after_file:
                    if await _owner.is_visible():
                        variant = cover.get("saved_visible_variant")
                        if (
                            not isinstance(variant, dict)
                            or variant.get("container_relation") != "parent"
                            or variant.get("preview_scope") != "parent_loaded_zhimg"
                            or variant.get("placeholder_icon_count") != 0
                            or await page.locator(variant["owner_locator"]).count() != 1
                        ):
                            raise PlatformDownError(
                                "知乎本地封面后可见布局不匹配，已停止"
                            )
                        layout = "visible_empty"
                    else:
                        layout = "hidden_icon"
                    if len(present) > 1 or await images.count() > 1:
                        self._candidate_cover_phase = "preview_ambiguous"
                        raise PlatformDownError("知乎本地封面预览不唯一，已停止")
                    if (
                        len(current) == 1
                        and present == current
                        and await images.count() == 1
                    ):
                        if layout == "hidden_icon" and (
                            await self._candidate_saved_cover_icon_count(
                                scope, cover, layout=layout,
                            ) != 0
                        ):
                            raise PlatformDownError(
                                "知乎本地草稿占位图未消失，已停止"
                            )
                        self._candidate_cover_layout = layout
                        self._candidate_cover_source = current[0]
                        return
                    await asyncio.sleep(0.5)
                    continue
                if (
                    len(current) == 1
                    and present == current
                    and await images.count() == icon_count + 1
                ):
                    self._candidate_cover_source = current[0]
                    return
                if len(present) > 1 or (not saved and await images.count() > 1):
                    self._candidate_cover_phase = "preview_ambiguous"
                    raise PlatformDownError("知乎本地封面预览不唯一，已停止")
                await asyncio.sleep(0.5)
            self._candidate_cover_phase = (
                "after_file_stability_timeout"
                if transient_after_file else "preview_timeout"
            )
            raise PlatformDownError("知乎本地封面预览未确认，已停止")
        finally:
            if probe is not None:
                self._candidate_cover_probe = await probe.finish()

    # ── 发布 ────────────────────────────────────────────────────────────────
    async def _wait_publish_button(self, page: "Page", timeout: float):
        """Return one exact actionable main publish control, if available."""
        if self._v2_rules_enabled:
            deadline = asyncio.get_event_loop().time() + timeout
            while asyncio.get_event_loop().time() < deadline:
                control = await self._first_visible_configured(
                    page, self._v2_selectors("submit"),
                    labels=self._v2_labels("submit"), enabled=True,
                )
                if control is not None:
                    return control
                await asyncio.sleep(0.3)
            return None
        if getattr(self, "_desktop_execution", False) or self._online_rules_enabled:
            rules = self._candidate_page_rules
            selector = (
                rules["submit_boundary"]["locator"]
                if rules is not None else "button.Button--primary:visible"
            )
            control = page.locator(selector).filter(
                has_text=re.compile(r"^[\s\u200b\u200c\u200d\ufeff]*发布[\s\u200b\u200c\u200d\ufeff]*$")
            )
            deadline = asyncio.get_event_loop().time() + timeout
            while asyncio.get_event_loop().time() < deadline:
                if await control.count() == 1:
                    candidate = control.first
                    if await candidate.is_enabled():
                        return candidate
                await asyncio.sleep(0.3)
            return None
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        find_js = r"""() => {
            const norm = s => (s||'').split('').filter(c=>{const x=c.charCodeAt(0);return x!==0x200B&&x!==0x200C&&x!==0x200D&&x!==0xFEFF;}).join('').trim();
            const enabled = e => !(e.disabled || e.getAttribute('aria-disabled')==='true' || /\bis-disabled\b/i.test(String(e.className)));
            const cands = [...document.querySelectorAll('button,[role="button"]')]
                .filter(e => e.offsetParent!==null && norm(e.textContent)==='发布' && enabled(e));
            const b = cands.find(e => /Button--primary/.test(String(e.className))) || cands[0];
            if (!b) return false;
            b.setAttribute('data-geo-publish','1');
            return true;
        }"""
        while loop.time() < deadline:
            ok = await bk.eval_script(page, None, default=False, _func=find_js, _arg=None)
            if ok:
                loc = page.locator('[data-geo-publish="1"]')
                try:
                    if await loc.count() > 0:
                        return loc.first
                except Exception:  # noqa: BLE001
                    pass
            await asyncio.sleep(0.6)
        return None

    async def _remove_modal_backdrop(self, page: "Page") -> None:
        """移除知乎透明遮罩 .Modal-backdrop(它浮在发布按钮上拦 pointer)。
        命门:只删 .Modal-backdrop,别碰 .Modal-wrapper(二次确认弹窗也用它)。"""
        selector = ".Modal-backdrop"
        if self._v2_rules_enabled and self._candidate_page_rules is not None:
            selector = self._candidate_page_rules.get(
                "platform_specific", {}
            ).get("backdrop_selector", selector)
        await bk.eval_script(
            page,
            None,
            default=True,
            _func="""selector => {
                document.querySelectorAll(selector).forEach(el => { try { el.remove(); } catch(e){} });
                return true;
            }""",
            _arg=selector,
        )

    async def _click_publish_and_extract(
        self,
        page: "Page",
        on_step: "OnStep | None" = None,
        *,
        article: Article | None = None,
    ) -> tuple[str, str, str]:
        """Single submit; accept only a new main-frame public article route."""
        dismiss_v2 = bool(
            self._v2_rules_enabled
            and self._candidate_page_rules
            and self._candidate_page_rules.get("policies", {}).get(
                "dismiss_overlays_before_submit"
            ) is True
        )
        if (
            not getattr(self, "_desktop_execution", False)
            and (not self._online_rules_enabled or dismiss_v2)
        ):
            await self._remove_modal_backdrop(page)
        if (
            (self._plain_text_mode or self._v2_rules_enabled)
            and self._candidate_page_rules is not None
            and article is not None
        ):
            btn = await self._guard_candidate_final_state(page, article)
        else:
            btn = await self._wait_publish_button(
                page, self._v2_timeout("field_s", 15.0)
            )
            if btn is None:
                raise PlatformDownError("发布按钮一直不可用(没填够内容?)")
        # The editor may have been replaced while the upload/AI controls settled.
        # Check only the control identity; never read body content or save a draft.
        await self._body_target(page)
        if await bk.eval_script(page, None, default="", _func=_SCOPED_SUCCESS_UI_JS, _arg=None):
            raise PlatformDownError("发布前已有成功提示，无法归属本次提交")
        if on_step is None:
            raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
        if getattr(self, "_final_submit_attempted", False):
            raise UnknownError("知乎最终提交已尝试，禁止再次点击")
        self._final_submit_attempted = True
        await on_step("提交知乎最终发布", SUBMIT_STATE_FINAL_STARTED)
        if (
            (self._plain_text_mode or self._v2_rules_enabled)
            and self._candidate_page_rules is not None
            and article is not None
        ):
            # Persistence may wait through a React render or SPA update.
            # Re-verify subject, route, title, body, and the exact publish
            # button after the checkpoint, and click that verified control.
            try:
                btn = await self._guard_candidate_final_state(
                    page, article, wait_timeout_s=0.5,
                )
            except Exception as exc:  # noqa: BLE001 post-checkpoint must stay unknown
                raise UnknownError("检查点后知乎发布状态已变化，未点击，禁止再次尝试") from exc
        elif self._online_rules_enabled:
            # Persistence may wait through a React render. Resolve the exact
            # button again before the only pointer event; never use first-match.
            btn = await self._wait_publish_button(page, 0.5)
            if btn is None:
                raise UnknownError("检查点后知乎发布按钮已变化，未点击，禁止再次尝试")

        observed_navigation: set[str] = set()
        submit_dispatched = False

        def on_navigation(frame: object) -> None:
            if not submit_dispatched or getattr(frame, "parent_frame", object()) is not None:
                return
            article_id = _article_id_from_url(str(getattr(frame, "url", "") or ""))
            if article_id:
                observed_navigation.add(article_id)

        if _article_id_from_url(str(getattr(page, "url", "") or "")):
            raise UnknownError("知乎提交前已在文章页，无法归属本次收稿")
        try:
            page.on("framenavigated", on_navigation)
        except Exception as exc:
            raise UnknownError("知乎无法监听本次提交导航，禁止点击") from exc

        try:
            # 主发布只允许向已解析的精确元素派发一次。evaluate 异常可能是
            # click 已送达后导航销毁上下文，因此必须直接收敛为 unknown，严禁换路径补点。
            try:
                bk.note_final_publish_click(page)
                submit_dispatched = True
                if getattr(self, "_desktop_execution", False) or self._online_rules_enabled:
                    await btn.click(timeout=6000)
                else:
                    await btn.evaluate("el => el.click()")
                bk.note_final_publish_click_completed(page)
            except Exception as exc:  # noqa: BLE001 点击是否送达不可证明
                raise UnknownError("知乎最终发布点击结果无法确认，禁止再次点击") from exc

            # 点发布后:可能直接跳转,也可能延迟弹确认框。确认按钮最多点击一次，并作为
            # final_submit_continuation 在点击前持久化；之后绝不重复扫描点击。
            confirm_clicked = False
            confirm_mode = self._v2_step_mode("confirm") if self._v2_rules_enabled else "optional"
            if confirm_mode == "required":
                bk.require_publish_confirmation()
            loop = asyncio.get_event_loop()
            deadline = loop.time() + self._v2_timeout(
                "post_submit_observation_s", 60.0
            )
            while True:
                u = page.url or ""
                if _CAPTCHA_URL_RE.search(u):
                    raise CaptchaError("发布时弹验证码")
                article_id = _article_id_from_url(u)
                if article_id:
                    if article_id in observed_navigation:
                        return _ARTICLE_URL_PREFIX + article_id, article_id, "post_submit_navigation"
                    raise UnknownError("知乎文章页缺少本次主帧导航凭证，结果未知")
                if await self._captcha_hit(page):
                    raise CaptchaError("发布时命中验证码")
                if await bk.eval_script(page, None, default="", _func=_SCOPED_SUCCESS_UI_JS, _arg=None):
                    raise UnknownError("知乎只出现成功提示，缺少本次文章导航凭证")
                if loop.time() >= deadline:
                    try:
                        _log.warning("Zhihu post-submit route unverified", extra={"fields": {
                            "strategy": "zhihu_post_submit_route_" +
                                _post_submit_route_category(getattr(page, "url", "") or ""),
                        }})
                    except Exception:  # noqa: BLE001 - diagnostic must not alter result
                        pass
                    raise UnknownError("点发布后未跳转到 /p/<id>(可能要选专栏/加来源,或仍在处理)")
                if not confirm_clicked and confirm_mode != "skip":
                    if (
                        not getattr(self, "_desktop_execution", False)
                        and (not self._online_rules_enabled or dismiss_v2)
                    ):
                        await self._remove_modal_backdrop(page)
                    strict_confirm = (
                        getattr(self, "_desktop_execution", False)
                        or self._online_rules_enabled
                    )
                    confirm = (
                        await self._desktop_confirm_in_dialog(page)
                        if strict_confirm else None
                    )
                    if confirm is not None or (
                        not strict_confirm and await self._mark_confirm_in_dialog(page)
                    ):
                        await on_step("确认知乎最终发布", "final_submit_continuation")
                        confirm_clicked = True
                        try:
                            bk.note_final_publish_click(page)
                            if confirm is not None:
                                await confirm.click(timeout=6000)
                            else:
                                await page.locator('[data-geo-confirm-publish="1"]').first.click(timeout=6000)
                            bk.note_final_publish_click_completed(page)
                        except Exception as exc:  # noqa: BLE001 点击是否送达不可证明，禁止再次点击
                            raise UnknownError("知乎最终确认点击结果无法确认，禁止再次点击") from exc
                await asyncio.sleep(1.0)

        finally:
            page.remove_listener("framenavigated", on_navigation)

    async def _desktop_confirm_in_dialog(self, page: "Page"):
        """Locate one visible modal confirmation without mutating page markup."""
        if self._v2_rules_enabled:
            return await self._first_visible_configured(
                page, self._v2_selectors("confirm"),
                labels=self._v2_labels("confirm"), enabled=True,
            )
        labels = re.compile(
            r"^[\s\u200b\u200c\u200d\ufeff]*(确认发布|确定发布|继续发布|立即发布|仍然发布|直接发布)[\s\u200b\u200c\u200d\ufeff]*$"
        )
        buttons = page.locator(
            '[role="dialog"]:visible button:visible, '
            '.Modal-content:visible button:visible, '
            '.Confirm:visible button:visible'
        ).filter(has_text=labels)
        count = await buttons.count()
        if count > 1:
            bk.require_publish_confirmation()
        if count != 1:
            return None
        return buttons.first

    async def _mark_confirm_in_dialog(self, page: "Page") -> bool:
        """只定位并标记弹窗内的最终确认按钮，不执行点击。

        命门:严格限定在 [role=dialog]/.Modal/.Confirm 里找,绝不扫底部发布栏(否则会把底部「发布」
        或「发布设置」当确认重复点);oks 不含裸「发布」(对齐 Go clickConfirmInDialog)。"""
        r = await bk.eval_script(
            page,
            None,
            default="",
            _func="""() => {
                document.querySelectorAll('[data-geo-confirm-publish="1"]').forEach(e=>e.removeAttribute('data-geo-confirm-publish'));
                const norm = s => (s||'').split('').filter(c=>{const x=c.charCodeAt(0);return x!==0x200B&&x!==0x200C&&x!==0x200D&&x!==0xFEFF;}).join('').trim();
                const oks = ['确认发布','确定发布','继续发布','立即发布','仍然发布','直接发布'];
                const scopes = [...document.querySelectorAll('[role="dialog"],.Modal,.Modal-content,[class*="Modal"],[class*="Confirm"],[class*="confirm"]')]
                    .filter(c => c.offsetParent!==null && !/DraftEditor/.test(String(c.className)));
                const innermost = scopes.filter(c => !scopes.some(other => other!==c && c.contains(other)));
                const candidates = [];
                for (const c of innermost) {
                    for (const e of c.querySelectorAll('button,[role="button"]')) {
                        if (e.offsetParent===null) continue;
                        if (e.disabled || e.getAttribute('aria-disabled')==='true') continue;
                        if (oks.includes(norm(e.textContent)) && !candidates.includes(e)) candidates.push(e);
                    }
                }
                if (candidates.length > 1) return '__ambiguous__';
                if (candidates.length !== 1) return '';
                candidates[0].setAttribute('data-geo-confirm-publish','1');
                return norm(candidates[0].textContent);
            }""",
            _arg=None,
        )
        if r == "__ambiguous__":
            bk.require_publish_confirmation()
            raise UnknownError("知乎最终确认弹窗存在多个发布候选，禁止点击")
        return bool(isinstance(r, str) and r)


# ── 纯逻辑辅助(单测覆盖,无浏览器依赖)──────────────────────────────────────


def _has_zc0(account: Account) -> bool:
    """判断 account.cookies 里是否有非空 z_c0(知乎登录令牌)。对齐 Go hasZC0。"""
    for c in account.cookies.cookies:
        if c.name == "z_c0" and (c.value or "").strip():
            return True
    return False


def _structure_counts(summary: bk.StructureSummary) -> dict[str, int]:
    """Return log-safe structure counts for format-repair diagnostics."""
    return {
        "text_length": summary.text_length,
        "paragraph": summary.paragraph,
        "heading": summary.heading,
        "bold": summary.bold,
        "list_item": summary.list_item,
        "blockquote": summary.blockquote,
        "table": summary.table,
        "image": summary.image,
        "link": summary.link,
        "code": summary.code,
        "italic": summary.italic,
    }


def _split_body_segments(md: str) -> list[tuple[bool, str, str]]:
    """按出现顺序把正文拆成「文本段 / 图片段」:整行单图拆成图片段,其余连续文本行并成一个文本段
    (保留行内换行)。返回 (is_image, text_md, img_url) 列表。对齐 Go splitBodySegments。"""
    segs: list[tuple[bool, str, str]] = []
    buf: list[str] = []

    def flush() -> None:
        if buf:
            segs.append((False, "\n".join(buf), ""))
            buf.clear()

    for ln in (md or "").split("\n"):
        m = _IMAGE_LINE_RE.match(ln)
        if m:
            flush()
            segs.append((True, "", m.group(1)))
            continue
        buf.append(ln)
    flush()
    return segs


# markdown 标记剥成纯文本用的正则(对齐 Go markdownToPlainText 的各 RE)。
_MD_INLINE_IMAGE_RE = re.compile(r"!\[[^\]]*\]\([^)]*\)")
_MD_LINK_RE = re.compile(r"\[([^\]]*)\]\([^)]*\)")
_MD_HEADING_RE = re.compile(r"^\s{0,3}#{1,6}\s*")
_MD_LIST_BULLET_RE = re.compile(r"^\s*(?:[-*+]|\d+\.)\s+")
_MD_QUOTE_RE = re.compile(r"^\s*>+\s*")
_MD_EMPHASIS_RE = re.compile(r"\*\*([^*]+)\*\*|\*([^*]+)\*|~~([^~]+)~~")
_MD_INLINE_CODE_RE = re.compile(r"`([^`]+)`")


def _markdown_to_plain_text(md: str) -> str:
    """把 markdown 标记剥成可读纯文本(body_mode=plain 用),保证零 markdown 字面泄漏。
    对齐 Go markdownToPlainText。"""
    out: list[str] = []
    for ln in (md or "").split("\n"):
        ln = _IMAGE_LINE_RE.sub("", ln)          # 整行图片 → 删(match 整行,用 sub 等价)
        ln = _MD_INLINE_IMAGE_RE.sub("", ln)     # 行内图片 → 删
        ln = _MD_LINK_RE.sub(r"\1", ln)          # [文字](url) → 文字
        ln = _MD_HEADING_RE.sub("", ln)          # 行首 #..# → 删
        ln = _MD_LIST_BULLET_RE.sub("", ln)      # 行首 - / * / + / 1. → 删
        ln = _MD_QUOTE_RE.sub("", ln)            # 行首 > → 删
        ln = _MD_EMPHASIS_RE.sub(lambda m: m.group(1) or m.group(2) or m.group(3) or "", ln)  # **x**/*x*/~~x~~ → x
        ln = _MD_INLINE_CODE_RE.sub(r"\1", ln)   # `x` → x
        out.append(ln.rstrip(" \t"))
    return "\n".join(out)


def _resolve_inline_local(src: str, inline: dict[str, str]) -> str:
    """把正文里的 img src 映射到本地文件:先精确匹配 inline_images 的 key,再按文件名匹配
    (content 里多为 /uploads 相对路径,inline_images key 可能是绝对 URL)。对齐 Go resolveInlineLocal。"""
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
    idx = u.rfind("/")
    if idx >= 0:
        u = u[idx + 1:]
    return u


# ── markdown → HTML 渲染(自含,纯 stdlib)─────────────────────────────────────
#
# 与 Go 的不可避免差异:Go 用 goldmark(GFM)渲染;本进程 requirements.txt 未锁定任何 markdown 库
# (markdown/mistune 虽在开发机但不在打包依赖),为保证「顶层不 import 缺失依赖 + 打包后可用」,这里
# 自写一个覆盖 Draft.js convertFromHTML 所需块/行内元素(h1~h6 / p / ul·ol·li / blockquote /
# strong / em / code / a)的最小渲染器。语义足够让知乎 Draft.js 还原 h2/strong/ul,绝不漏 markdown 字面。

_H_RE = re.compile(r"^(#{1,6})\s+(.*)$")
_UL_RE = re.compile(r"^\s*[-*+]\s+(.*)$")
_OL_RE = re.compile(r"^\s*\d+\.\s+(.*)$")
_BQ_RE = re.compile(r"^\s*>\s?(.*)$")
_INLINE_CODE_RE = re.compile(r"`([^`]+)`")
_LINK_RE = re.compile(r"\[([^\]]*)\]\(([^)\s]+)(?:\s+\"[^\"]*\")?\)")
_BOLD_RE = re.compile(r"\*\*([^*]+)\*\*|__([^_]+)__")
_ITALIC_RE = re.compile(r"\*([^*]+)\*|_([^_]+)_")


def _esc(s: str) -> str:
    return (
        s.replace("&", "&amp;")
        .replace("<", "&lt;")
        .replace(">", "&gt;")
        .replace('"', "&quot;")
    )


def _render_inline(s: str) -> str:
    """行内 markdown → HTML:先抽出 `code` 占位防其内被二次解析,再转义,再 link/bold/italic,最后回填 code。"""
    codes: list[str] = []

    def _code_sub(m: re.Match) -> str:
        codes.append(m.group(1))
        return f"\x00CODE{len(codes) - 1}\x00"

    s = _INLINE_CODE_RE.sub(_code_sub, s)
    s = _esc(s)
    s = _LINK_RE.sub(
        lambda m: f'<a href="{_esc(m.group(2))}">{m.group(1)}</a>', s
    )
    s = _BOLD_RE.sub(lambda m: f"<strong>{m.group(1) or m.group(2)}</strong>", s)
    s = _ITALIC_RE.sub(lambda m: f"<em>{m.group(1) or m.group(2)}</em>", s)
    for i, c in enumerate(codes):
        s = s.replace(f"\x00CODE{i}\x00", f"<code>{_esc(c)}</code>")
    return s


def _render_markdown_to_html(md: str) -> str:
    """使用共享 GFM 渲染器，保留标题、强调、列表、引用及表格语义。"""
    return render_markdown_to_html(md)


def _sum_structures(
    html_parts: list[str], *, normalize_quote_paragraphs: bool = False,
) -> bk.StructureSummary:
    """Summarize ordered fragments without discarding exact-rich evidence.

    Sequence fingerprints cannot be reconstructed from per-fragment hashes:
    paragraph boundaries, heading levels, bold ranges and image/link order all
    need the original ordered markup.  Summarizing the concatenated canonical
    HTML provides the ordered structure summary for the rendered payload.
    """
    return bk.summarize_html_structure(
        "".join(html_parts), normalize_quote_paragraphs=normalize_quote_paragraphs,
    )


class _BodyImageSourceParser(HTMLParser):
    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.sources: list[str] = []

    def handle_starttag(
        self, tag: str, attrs: list[tuple[str, str | None]]
    ) -> None:
        if tag.lower() != "img":
            return
        values = {key.lower(): value or "" for key, value in attrs}
        self.sources.append(
            values.get("src")
            or values.get("data-original")
            or values.get("data-actual-src")
            or ""
        )

    def handle_startendtag(
        self, tag: str, attrs: list[tuple[str, str | None]]
    ) -> None:
        self.handle_starttag(tag, attrs)


def _canonical_image_src(value: str) -> str:
    value = (value or "").strip()
    if not value:
        return ""
    try:
        parsed = urlsplit(value)
        return urlunsplit(
            (parsed.scheme.lower(), parsed.netloc.lower(), parsed.path, "", "")
        )
    except ValueError:
        return value


def _expected_desktop_body_html(source: str, inline: dict[str, str]) -> str:
    """Render the assigned body for transient structure comparison."""
    html_parts: list[str] = []
    for is_image, segment, image_url in _split_body_segments(source):
        if is_image:
            if not _resolve_inline_local(image_url, inline):
                raise RuntimeError("知乎派发文章内嵌图片无法核验，Agent 已停止")
            html_parts.append(f'<img src="{_esc(image_url)}">')
            continue
        html = _render_markdown_to_html(_strip_markdown_images(segment))
        if html.strip():
            html_parts.append(html)
    return "".join(html_parts)


def _expected_desktop_body_structure(
    source: str, inline: dict[str, str]
) -> bk.StructureSummary:
    """Use the same Markdown transform for writing and pre-submit readback."""
    return bk.summarize_html_structure(
        _expected_desktop_body_html(source, inline),
        normalize_quote_paragraphs=True,
    )


class _QuoteParagraphShapeParser(HTMLParser):
    """Count paragraph boundaries within each quote without retaining text."""

    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.shape: list[int] = []
        self._quote_stack: list[int] = []

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        tag = tag.lower()
        if tag == "blockquote":
            self._quote_stack.append(len(self.shape))
            self.shape.append(0)
        elif self._quote_stack and (
            tag == "p" or
            (tag == "div" and dict(attrs).get("data-block") == "true")
        ):
            self.shape[self._quote_stack[-1]] += 1

    def handle_endtag(self, tag: str) -> None:
        if tag.lower() == "blockquote" and self._quote_stack:
            index = self._quote_stack.pop()
            self.shape[index] = max(1, self.shape[index])


def _quote_paragraph_shape(html: str) -> tuple[int, ...]:
    parser = _QuoteParagraphShapeParser()
    parser.feed(html)
    parser.close()
    return tuple(parser.shape)


@dataclass
class _ReadbackBlockNode:
    tag: str
    attrs: dict[str, str | None] = field(default_factory=dict)
    parts: list[str | _ReadbackBlockNode] = field(default_factory=list)


class _ReadbackBlockParser(HTMLParser):
    """Parse only a bounded, transient block shape for failure classification."""

    _VOID = frozenset({"br", "hr", "img", "input", "link", "meta", "source", "wbr"})

    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.root = _ReadbackBlockNode("root")
        self.stack = [self.root]
        self.valid = True
        self.nodes = 0

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        self.nodes += 1
        if self.nodes > 3000 or len(self.stack) > 48:
            self.valid = False
            return
        node = _ReadbackBlockNode(tag.lower(), dict(attrs))
        self.stack[-1].parts.append(node)
        if tag.lower() not in self._VOID:
            self.stack.append(node)

    def handle_startendtag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        self.nodes += 1
        if self.nodes > 3000:
            self.valid = False
            return
        self.stack[-1].parts.append(_ReadbackBlockNode(tag.lower(), dict(attrs)))

    def handle_endtag(self, tag: str) -> None:
        if len(self.stack) < 2 or self.stack[-1].tag != tag.lower():
            self.valid = False
            return
        self.stack.pop()

    def handle_data(self, data: str) -> None:
        self.stack[-1].parts.append(data)


def _readback_block_tree(html: str) -> _ReadbackBlockNode | None:
    if len(html) > 1_048_576:
        return None
    parser = _ReadbackBlockParser()
    parser.feed(html)
    parser.close()
    return parser.root if parser.valid and len(parser.stack) == 1 else None


def _readback_node_text(node: _ReadbackBlockNode) -> str:
    parts: list[str] = []

    def visit(current: _ReadbackBlockNode) -> None:
        for part in current.parts:
            if isinstance(part, str):
                parts.append(part)
            else:
                visit(part)

    visit(node)
    return bk.normalize_visible_text("".join(parts))


def _readback_contains(node: _ReadbackBlockNode, tags: frozenset[str]) -> bool:
    return any(
        part.tag in tags or _readback_contains(part, tags)
        for part in node.parts if isinstance(part, _ReadbackBlockNode)
    )


def _readback_contains_editor_container(node: _ReadbackBlockNode) -> bool:
    return any(
        part.attrs.get("data-contents") == "true"
        or "contenteditable" in part.attrs
        or _readback_contains_editor_container(part)
        for part in node.parts if isinstance(part, _ReadbackBlockNode)
    )


def _readback_block_units(
    node: _ReadbackBlockNode, *, expected: bool,
) -> list[tuple[str, str, bool]] | None:
    units: list[tuple[str, str, bool]] = []
    anchors = frozenset({
        "h1", "h2", "h3", "h4", "h5", "h6", "blockquote", "ul", "ol", "figure",
    })
    for part in node.parts:
        if isinstance(part, str):
            if bk.normalize_visible_text(part):
                return None
            continue
        if part.tag == ("p" if expected else "div"):
            if _readback_contains_editor_container(part) or _readback_contains(
                part, frozenset({"p", "blockquote", "ul", "ol", "figure", "img"}),
            ):
                return None
            marked = expected or part.attrs.get("data-block") == "true"
            units.append(("paragraph", _readback_node_text(part), marked))
        elif part.tag in anchors:
            units.append((part.tag, _readback_node_text(part), True))
        else:
            return None
    return units


def _unique_paragraph_partition(expected: list[str], actual: list[str]) -> bool:
    if not expected or not actual or len(expected) <= len(actual):
        return False

    @lru_cache(maxsize=None)
    def ways(start: int, block: int) -> int:
        if block == len(actual):
            return int(start == len(expected))
        count = 0
        merged = ""
        last = len(expected) - (len(actual) - block - 1)
        for end in range(start + 1, last + 1):
            merged += expected[end - 1]
            if len(merged) > len(actual[block]):
                break
            if merged == actual[block]:
                count += ways(end, block + 1)
                if count > 1:
                    return 2
        return count

    return ways(0, 0) == 1


def _classify_paragraph_run(
    expected: list[str], actual: list[tuple[str, bool]],
) -> str:
    actual_text = [text for text, _ in actual]
    marked = [flag for _, flag in actual]
    if expected == actual_text and all(marked):
        return "same"
    empty_count = sum(not text for text in expected)
    if (empty_count and len(expected) - len(actual) == empty_count
            and all(marked)
            and [text for text in expected if text] == actual_text):
        return "empty_omitted"
    if (not empty_count and len(expected) == len(actual)
            and expected == actual_text and not all(marked)):
        return "unmarked"
    if (not empty_count and all(marked)
            and _unique_paragraph_partition(expected, actual_text)):
        return "merged"
    return "other"


def _classify_paragraph_difference(
    expected_html: str, actual_html: str,
    expected: bk.StructureSummary, actual: bk.StructureSummary,
) -> str:
    """Explain a strict paragraph stop without weakening the publish gate."""
    if (expected.paragraph <= actual.paragraph or expected.paragraph > 99
            or actual.paragraph > 99
            or _quote_paragraph_shape(expected_html) != _quote_paragraph_shape(actual_html)):
        return "other"
    paragraph_aligned = replace(
        actual, paragraph=expected.paragraph,
        paragraph_fingerprint=expected.paragraph_fingerprint,
    )
    if not bk.format_structure_preserved(expected, paragraph_aligned, "rich"):
        return "other"
    expected_root = _readback_block_tree(expected_html)
    actual_root = _readback_block_tree(actual_html)
    if expected_root is None or actual_root is None:
        return "other"
    wrappers = [
        part for part in actual_root.parts
        if isinstance(part, _ReadbackBlockNode)
        and part.tag == "div" and part.attrs.get("data-contents") == "true"
    ]
    if len(wrappers) != 1 or any(
        isinstance(part, _ReadbackBlockNode) and part is not wrappers[0]
        or isinstance(part, str) and bk.normalize_visible_text(part)
        for part in actual_root.parts
    ):
        return "other"
    expected_units = _readback_block_units(expected_root, expected=True)
    actual_units = _readback_block_units(wrappers[0], expected=False)
    if expected_units is None or actual_units is None:
        return "other"
    if (sum(kind == "paragraph" for kind, _, _ in expected_units) != expected.paragraph
            or sum(kind == "paragraph" and marked for kind, _, marked in actual_units)
            != actual.paragraph):
        return "other"

    def split(units: list[tuple[str, str, bool]]):
        anchors: list[tuple[str, str]] = []
        runs: list[list[tuple[str, bool]]] = [[]]
        for kind, content, marked in units:
            if kind == "paragraph":
                runs[-1].append((content, marked))
            else:
                anchors.append((kind, content))
                runs.append([])
        return anchors, runs

    expected_anchors, expected_runs = split(expected_units)
    actual_anchors, actual_runs = split(actual_units)
    if expected_anchors != actual_anchors or len(expected_runs) != len(actual_runs):
        return "other"
    categories = {
        _classify_paragraph_run([text for text, _ in before], after)
        for before, after in zip(expected_runs, actual_runs)
    }
    categories.discard("same")
    return next(iter(categories)) if len(categories) == 1 and "other" not in categories else "other"


def _summarize_mapped_body(
    html: str, uploaded_source_map: dict[str, str]
) -> bk.StructureSummary:
    """Normalize observed CDN URLs back to authoritative image identities.

    All non-image evidence comes directly from the shared parser.  Image order
    is accepted only when every observed CDN source has a mapping captured from
    the corresponding upload operation.  Missing or ambiguous evidence leaves
    the fingerprint empty, which the shared exact-rich gate rejects.
    """
    summary = bk.summarize_html_structure(
        html, draft_js_unstyled=True, normalize_quote_paragraphs=True,
    )
    if not summary.image:
        return summary

    parser = _BodyImageSourceParser()
    try:
        parser.feed(html or "")
        parser.close()
    except Exception:  # noqa: BLE001 - malformed HTML has no reliable image order
        return replace(summary, image_order_fingerprint="")
    if len(parser.sources) != summary.image:
        return replace(summary, image_order_fingerprint="")

    authoritative_sources: list[str] = []
    for source in parser.sources:
        authoritative = uploaded_source_map.get(_canonical_image_src(source), "")
        if not authoritative:
            return replace(summary, image_order_fingerprint="")
        authoritative_sources.append(authoritative)

    identity_summary = bk.summarize_html_structure(
        "".join(f'<img src="{_esc(source)}">' for source in authoritative_sources)
    )
    return replace(
        summary,
        image_order_fingerprint=identity_summary.image_order_fingerprint,
    )


def _strip_markdown_images(content: str) -> str:
    """把 markdown ![alt](url) 与 html <img> 整段从正文里删掉(对齐 Go StripMarkdownImages)。"""
    if not content:
        return content
    out = re.sub(r"!\[[^\]]*\]\(([^)]+)\)", "", content)
    out = re.sub(r"""(?i)<img[^>]+src=["']([^"']+)["'][^>]*>""", "", out)
    return out


def _new() -> ZhihuPublisher:
    return ZhihuPublisher()


# 模块底部自注册(被 registry.autodiscover() import 时触发)。
registry.register(CODE, _new)
