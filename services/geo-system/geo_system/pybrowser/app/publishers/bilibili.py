"""B站专栏(创作中心 → 专栏投稿)自媒体浏览器发文 publisher
(逐字移植自 Go internal/domain/platform/bilibili/publisher.go)。

真站架构(实测,与一般富文本平台差异很大):
  - 入口 .../upload/text/new-article 是**专栏投稿落地页**(不是编辑器本身),里面嵌
    iframe `member.bilibili.com/york/read-draft`(草稿箱 + "新的创作"按钮)。
  - 点"新的创作"→ 顶层页导航到 .../upload/text/new-edit,编辑器整体在 iframe
    `member.bilibili.com/york/read-editor` 里(同源可访问)。**所有操作都在这个 frame 内**。
  - 标题:`textarea.title-input__inner`(普通 textarea,原生 value setter + input 事件)。
  - 正文:**TipTap/ProseMirror**(`.ProseMirror`)。优先编辑器事务，否则使用浏览器双格式粘贴，
    无剪贴板能力时合成 paste；提交前两次回读同一编辑器。
  - 文章公开链接:https://www.bilibili.com/opus/<id>(老 read/cv<id> 兼容)。

命门(逐条对齐 Go):
  - "新的创作"按钮**只认 isTrusted 真实点击**(路由导航);真实点击与合成点击跨重试轮流单发。
  - 落地页可能整体**卡加载**(debug-4665:主文档正常渲染,但 read-draft iframe 的 document
    请求挂起 39s+ 无响应,iframe 恒空壳,「新的创作」永不出现)→ 重新导航冷加载自救最多 2 次
    (sohu/baijiahao 同款),仍挂死才定性节点网络给确切文案,不误报「选择器漂移」。
  - 内联图走工具栏 web component `<eva3-toolbar-image>`(shadow 内 eva3-dropdown 含「上传图片」
    「上传图片并添加水印」两 `.item`):合成 pointer 事件开 shadow dropdown → arm 原生文件框拦截 →
    **真实点击**「上传图片」(isTrusted user-gesture 才弹原生文件框)→ 塞图 → 轮询 ProseMirror 新 <img>。
  - 发布触发**字符验证码(.bili-img-verify)**:ddddocr 自动 OCR 过码;滑块/极验非字符形态绝不模拟拖拽,
    直接回落人工(Captcha)。clickConfirm 绝不点验证码弹窗里的「确定」(会用空答案提交毁掉过码)。
  - 只识别本次提交的正式接口回执或新成功提示；列表及旧链接不能证明收稿。线上仍需验证目标页。
  - 图片上传只确认文件选择和编辑器新增图片；临时预览来源不再阻止后续流程。
    平台仍可能拒绝未完成处理的图片，最终发布结果需由提交回执判定。

注:cookies/UA/14 段指纹/Client Hints 已由常驻池在 context 级注入,本 publisher **不重复注入**,直接驱动页面。
ddddocr 仅本平台触发字符验证码时**局部 import**(顶层不 import,保 import 安全)。

与 Go 的不可避免差异:
  - go-rod 的 frame(`*rod.Page`)→ Playwright `Frame`;扫 iframe 改 `page.frames` 按 frame.url 子串匹配。
  - rod `host.ShadowRoot()` 取 shadow → Playwright CSS 自动穿透开放 shadow root(`eva3-toolbar-image .item`)。
  - rod `frame.HandleFileDialog()` arm+塞图 → Playwright `page.expect_file_chooser()` + `FileChooser.set_files`。
  - 原生文件框拦截在 page 层(Playwright file chooser 事件冒泡到 page),点击在 frame 内,二者协同。
  - Go goldmark(GFM)渲染 markdown → 本文件内置轻量 markdown→HTML(h1-6/p/strong/em/ul/ol/a/img/code/
    blockquote);表格/删除线/嵌套等高级语法可能与 goldmark 有细微差异(真站正文以标题/段落/列表/加粗为主)。
  - 字符验证码识别器 Go 走 deps.Captcha(captchaocr/onnxruntime)→ 本文件 ddddocr.classification。
"""

from __future__ import annotations

import asyncio
import base64
import json

from ..intervention import same_target
from collections import Counter
from contextlib import suppress
from dataclasses import replace
import re
import time
from datetime import datetime, timezone
from html.parser import HTMLParser
from math import isfinite
from typing import TYPE_CHECKING
from urllib.parse import parse_qs, urlsplit, urlunsplit

from ..errors import (
    CaptchaError,
    ContentRejectedError,
    FormatRepairExhaustedError,
    LoginRequiredError,
    PlatformDownError,
    PyBrowserError,
    RateLimitError,
    UnknownError,
)
from ..logging import get_logger
from ..publish_protocol import SUBMIT_STATE_FINAL_STARTED
from ..schemas import Account, Article, PublishOpts, PublishResult
from . import browserkit as bk
from . import formkit as fk
from . import registry
from .base import OnStep, Publisher, desktop_editor_prepared
from .healthcheck import check_authenticated_shell

if TYPE_CHECKING:
    from playwright.async_api import Frame, Page

_log = get_logger("publishers.bilibili")
_NATIVE_CLIPBOARD_LOCK = asyncio.Lock()

CODE = "bilibili"

# 默认线上 URL / 选择器 / iframe 提示(都做成实例字段便于测试覆盖 + 真站漂移校准)。
_DEFAULT_LAUNCH_URL = "https://member.bilibili.com/platform/upload/text/new-article"
_DEFAULT_HOME_URL = "https://member.bilibili.com/platform/home"
# 图文/专栏管理页(专栏列表在其内嵌 opus/management iframe)。
_DEFAULT_CONTENT_URL = "https://member.bilibili.com/platform/upload-manager/opus"
# 文章公开链接前缀:opus 新格式 / read/cv 老格式(都接)。
_OPUS_URL_PREFIX = "https://www.bilibili.com/opus/"
_READ_URL_PREFIX = "https://www.bilibili.com/read/cv"

_DEFAULT_DRAFT_FRAME_HINT = "york/read-draft"   # 落地页里草稿箱/"新的创作" iframe 的 src 特征
_DEFAULT_EDITOR_FRAME_HINT = "york/read-editor"  # 真编辑器 iframe 的 src 特征
_DEFAULT_APP_MOUNT_SELECTOR = "#creativecenter-v3"  # 创作中心 SPA 挂载点(恒空=主文档 JS chunk 挂起未渲染)
_DEFAULT_TITLE_SELECTOR = "textarea.title-input__inner"
_DEFAULT_BODY_SELECTOR = ".ProseMirror"
_BODY_MARKER = "data-geo-bilibili-body"

DESKTOP_EDITOR_RULE = {
    "hosts": ("member.bilibili.com",),
    "paths": ("/platform/upload/text/new-edit",),
    "title": (f"iframe[src*='york/read-editor'] >>> {_DEFAULT_TITLE_SELECTOR}",),
    "body": (f"iframe[src*='york/read-editor'] >>> {_DEFAULT_BODY_SELECTOR}",),
    "final": (
        "iframe[src*='york/read-editor'] >>> button:text-is('发布')",
        "iframe[src*='york/read-editor'] >>> [role='button']:text-is('发布')",
    ),
    "final_labels": ("发布",),
}

# 独立成行的图片(整行只有一个 ![alt](url)),按图片块单独走工具栏上传保序。
_STANDALONE_IMG_RE = re.compile(r"^\s*!\[[^\]]*\]\(\s*([^)\s]+)[^)]*\)\s*$")
# HTML 里的 <img> 标签(剥掉文字块里残留的内联图,绝不让外链/语法漏进正文)。
_HTML_IMG_TAG_RE = re.compile(r"(?i)<img\b[^>]*>")

# ── 编辑器内 JS(逐字对齐 Go;多实参的 Go eval 改成接收数组并解构)─────────────

# fillTitle:Vue 受控组件直改 .value 不触发更新 → 原生 value setter + 派发 input/change。
_FILL_TITLE_JS = """(args) => {
    const sel = args[0], title = args[1];
    const el = document.querySelector(sel);
    if (!el) return 'no';
    el.focus();
    const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    const setter = Object.getOwnPropertyDescriptor(proto, 'value').set;
    setter.call(el, title);
    el.dispatchEvent(new Event('input', {bubbles:true}));
    el.dispatchEvent(new Event('change', {bubbles:true}));
    return 'val=' + el.value;
}"""

# focusEditor:聚焦 ProseMirror 并把光标折到正文末尾。
_FOCUS_EDITOR_JS = """(sel) => {
    const pm = document.querySelector(sel);
    if (!pm) return false;
    pm.focus();
    const s = window.getSelection();
    const r = document.createRange();
    r.selectNodeContents(pm); r.collapse(false);
    s.removeAllRanges(); s.addRange(r);
    return true;
}"""

# pasteHTML:合成 ClipboardEvent('paste')(text/html)灌进 ProseMirror 当前光标。
# 命门:部分 Chromium 不让 ClipboardEvent 构造器传 clipboardData,用 defineProperty 强覆盖。
_PASTE_HTML_JS = """(args) => {
    const [sel, html, plain] = args;
    const ed = document.querySelector(sel);
    if (!ed) return false;
    ed.focus();
    const s = window.getSelection();
    const r = document.createRange();
    r.selectNodeContents(ed); r.collapse(false);
    s.removeAllRanges(); s.addRange(r);
    const dt = new DataTransfer();
    dt.setData('text/html', html);
    dt.setData('text/plain', plain);
    const evt = new ClipboardEvent('paste', {bubbles: true, cancelable: true, clipboardData: dt});
    if (evt.clipboardData !== dt) Object.defineProperty(evt, 'clipboardData', {value: dt});
    ed.dispatchEvent(evt);
    return true;
}"""

_WRITE_CLIPBOARD_JS = """async ([html, plain]) => {
    if (!navigator.clipboard?.write || !navigator.clipboard.writeText || !window.ClipboardItem) return false;
    try {
        await navigator.clipboard.write([new ClipboardItem({
            'text/html': new Blob([html], {type:'text/html'}),
            'text/plain': new Blob([plain], {type:'text/plain'})
        })]);
        return true;
    } catch (_) { return false; }
}"""
_CLEAR_CLIPBOARD_JS = "async () => { await navigator.clipboard.writeText(''); return true; }"
_FRAME_VISIBLE_JS = """element => {
    for (let node = element; node; node = node.parentElement || node.getRootNode().host) {
        const style = getComputedStyle(node);
        const rect = node.getBoundingClientRect();
        if (!node.isConnected || style.display === 'none' || style.visibility !== 'visible' ||
            !(parseFloat(style.opacity) > 0 && rect.width > 0 && rect.height > 0)) return false;
        if (node === element && !(node.clientWidth > 0 && node.clientHeight > 0)) return false;
    }
    return true;
}"""

_BODY_READBACK_JS = """sel => {
    const targets = document.querySelectorAll(sel);
    if (targets.length !== 1 || !targets[0].isConnected || !targets[0].isContentEditable) return null;
    const editor = targets[0];
    const hidden = node => {
        const style = getComputedStyle(node);
        return node.hidden || node.getAttribute('aria-hidden') === 'true' ||
            style.display === 'none' || style.visibility !== 'visible' ||
            style.contentVisibility === 'hidden' || Number(style.opacity) === 0;
    };
    if (!editor.getClientRects().length) return {html: '', text: '', hiddenText: true};
    for (let parent = editor; parent; parent = parent.parentElement) {
        if (hidden(parent))
            return {html: '', text: '', hiddenText: true};
    }
    const copy = editor.cloneNode(true);
    const nodes = editor.querySelectorAll('*');
    const copies = copy.querySelectorAll('*');
    let hiddenText = false;
    nodes.forEach((node, index) => {
        if (hidden(node)) {
            if (node.textContent.trim()) hiddenText = true;
            copies[index].remove();
        }
    });
    return {html: copy.innerHTML, text: editor.innerText, hiddenText};
}"""

# ProseMirror <img> 节点数(无编辑器返回 -1)。
_PM_IMG_COUNT_JS = "(sel) => { const pm = document.querySelector(sel); return pm ? pm.querySelectorAll('img').length : -1; }"

_CLEAR_PM_JS = """(sel) => {
    const pm=document.querySelector(sel); if(!pm) return false;
    pm.focus();
    const s=getSelection(),r=document.createRange();r.selectNodeContents(pm);
    s.removeAllRanges();s.addRange(r);
    let ok=false;
    try { ok=document.execCommand('delete',false,null); } catch(_) {}
    pm.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'deleteContent'}));
    return ok || !(pm.innerText||'').trim();
}"""

# 优先走编辑器暴露的 ProseMirror EditorView/state transaction，不直接篡改 innerHTML。
_STATE_INSERT_HTML_JS = """(args) => {
    const [sel,html]=args,pm=document.querySelector(sel); if(!pm)return false;
    const seen=new Set(),candidates=[];
    const add=v=>{if(v&&typeof v==='object'&&!seen.has(v)){seen.add(v);candidates.push(v)}};
    add(pm.editorView);add(pm._tiptapEditor&&pm._tiptapEditor.view);add(pm.__editor&&pm.__editor.view);
    for(const k of Object.getOwnPropertyNames(pm)){try{add(pm[k]);add(pm[k]&&pm[k].view)}catch(_){}}
    const view=candidates.find(v=>v&&v.state&&v.dispatch&&v.state.tr);
    if(!view)return false;
    let parser=null;
    try { view.someProp('clipboardParser',p=>{parser=p;return true}); } catch(_) {}
    if(!parser||typeof parser.parseSlice!=='function')return false;
    const box=document.createElement('div');box.innerHTML=html;
    try {
        const slice=parser.parseSlice(box,{preserveWhitespace:true});
        const end=view.state.doc.content.size;
        view.dispatch(view.state.tr.insert(end,slice.content).scrollIntoView());
        return true;
    } catch(_) { return false; }
}"""

# 仅检查 iframe 内的 EditorView 和剪贴板解析器，不读取正文或触发事务。
# state 写入一旦返回 false，共用执行器不会切换策略（可能已部分写入）；
# 因此必须在任何清空/写入动作前排除明确不支持该路径的编辑器。
_STATE_WRITER_CAPABILITY_JS = """(sel) => {
    const targets=document.querySelectorAll(sel);
    if(targets.length!==1 || !targets[0].isContentEditable)return 'missing';
    const pm=targets[0];
    const seen=new Set(),candidates=[];
    const add=v=>{if(v&&typeof v==='object'&&!seen.has(v)){seen.add(v);candidates.push(v)}};
    add(pm.editorView);add(pm._tiptapEditor&&pm._tiptapEditor.view);add(pm.__editor&&pm.__editor.view);
    for(const descriptor of Object.values(Object.getOwnPropertyDescriptors(pm))){
        const value=descriptor.value;
        try{add(value);add(value&&value.view)}catch(_){}
    }
    const view=candidates.find(v=>v&&v.state&&v.dispatch&&v.state.tr);
    if(!view||typeof view.someProp!=='function')return 'unsupported';
    let parser=null;
    try{view.someProp('clipboardParser',p=>{parser=p;return true})}catch(_){return 'unsupported'}
    return parser&&typeof parser.parseSlice==='function'?'ready':'unsupported';
}"""

_INSERT_HTML_JS = """(args) => {
    const [sel,html]=args,ed=document.querySelector(sel);if(!ed)return false;
    ed.focus();const s=getSelection(),r=document.createRange();r.selectNodeContents(ed);r.collapse(false);
    s.removeAllRanges();s.addRange(r);
    const ok=document.execCommand('insertHTML',false,html);
    ed.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'insertFromPaste'}));
    return !!ok;
}"""

# 图片按钮存在性 + 禁用检查。
_IMG_BTN_STATE_JS = "() => { const h=document.querySelector('eva3-toolbar-image'); if(!h) return 'none'; return h.hasAttribute('disabled') ? 'disabled' : 'ok'; }"

# 合成 pointer 事件(带元素中心坐标)打开 eva3-dropdown。
_OPEN_DROPDOWN_JS = """() => {
    const h = document.querySelector('eva3-toolbar-image');
    if (!h) return;
    const sr = h.shadowRoot;
    const ic = sr && sr.querySelector('eva3-icon');
    for (const el of [h, ic]) {
        if (!el) continue;
        const r = el.getBoundingClientRect();
        const opts = {bubbles:true, clientX:r.left + r.width/2, clientY:r.top + r.height/2};
        for (const t of ['pointerenter','pointerover','pointermove','mouseenter','mouseover','mousemove']) {
            try { el.dispatchEvent(new MouseEvent(t, opts)); } catch(e){}
        }
    }
}"""

# 关掉 eva3-dropdown 菜单(防残留浮层挡住发布按钮)。
_CLOSE_DROPDOWN_JS = """() => {
    const h = document.querySelector('eva3-toolbar-image');
    if (!h) return;
    const sr = h.shadowRoot;
    const ic = sr && sr.querySelector('eva3-icon');
    for (const el of [ic, h]) {
        if (!el) continue;
        const r = el.getBoundingClientRect();
        const opts = {bubbles:true, clientX:r.left + r.width/2, clientY:r.top + r.height/2};
        for (const t of ['pointerleave','pointerout','mouseleave','mouseout']) {
            try { el.dispatchEvent(new MouseEvent(t, opts)); } catch(e){}
        }
    }
}"""

# 「上传图片」菜单项是否可见(= eva3-dropdown 已真打开)。
_UPLOAD_ITEM_VISIBLE_JS = "() => { const h=document.querySelector('eva3-toolbar-image'); const sr=h&&h.shadowRoot; if(!sr) return false; const it=[...sr.querySelectorAll('.item')].find(e=>(e.textContent||'').trim()==='上传图片'); return !!(it && it.offsetParent!==null); }"

# dismissPopups:只点引导类按钮,绝不点取消/关闭。
_DISMISS_POPUPS_JS = """() => {
    document.querySelectorAll('button,[class*="btn"],[role="button"],span,a').forEach(el => {
        const t = (el.textContent||'').trim();
        if (t==='我知道了'||t==='知道了'||t==='知道啦'||t==='跳过'||t==='不再提示'||t==='以后再说'||t==='下次再说') {
            try { el.click(); } catch(e){}
        }
    });
    document.querySelectorAll('[class*="guide"],[class*="tour"],[class*="driver-overlay"],[class*="newbie"]').forEach(el => {
        try { const cs=getComputedStyle(el); if(cs.position==='fixed'||cs.position==='absolute') el.remove(); } catch(e){}
    });
    return true;
}"""

# 当日投稿上限弹窗探测:B站专栏 LV1-3 每天 1 篇、LV4-6 每天 5 篇,超额点"新的创作"会弹
# "达到当日投稿上限,只能保存草稿"遮罩(编辑器不开)。命中任一文案即判为额度耗尽(非代码bug)。
_DAILY_LIMIT_JS = r"""() => { const t = (document.body && document.body.innerText) || '';
    return /达到当日投稿上限|已达.{0,2}当日投稿上限|当日投稿上限|今日.{0,4}投稿.{0,4}上限/.test(t); }"""

# 落地页挂死探测(debug-4665):SPA 挂载点是否恒空壳 + 是否已渲染出 read-draft iframe 标签。
# hint 用 includes 匹配(含斜杠,不走 CSS attr 选择器省转义)。
_LANDING_STATE_JS = """(args) => {
    const mountSel = args[0], hint = args[1];
    const m = document.querySelector(mountSel);
    let hasDraftTag = false;
    for (const f of document.querySelectorAll('iframe')) {
        if ((f.getAttribute('src') || '').includes(hint)) { hasDraftTag = true; break; }
    }
    return { mountEmpty: !m || m.childElementCount === 0, hasDraftTag: hasDraftTag };
}"""
# iframe 文档空壳(document 请求挂起未返回时恒为 <html><head></head><body></body></html>)。
_FRAME_BLANK_JS = "() => !document.body || (document.body.childElementCount === 0 && !(document.body.innerText || '').trim())"

# "新的创作"匹配器(textContent==='新的创作' 或 包含且长度<=10)。
_NEW_CREATE_FIND = "e=>{const t=(e.textContent||'').trim(); return t==='新的创作'||(t.includes('新的创作')&&t.length<=10);}"
_MARK_NEW_JS = "() => { const el=[...document.querySelectorAll('button,a,div,span')].find(" + _NEW_CREATE_FIND + "); if(el){ el.setAttribute('data-geo-new','1'); return true;} return false; }"
_UNMARK_NEW_JS = "() => { const el=document.querySelector('[data-geo-new=\"1\"]'); if(el) el.removeAttribute('data-geo-new'); }"
_SYNTH_CLICK_NEW_JS = "() => { const el=[...document.querySelectorAll('button,a,div,span')].find(" + _NEW_CREATE_FIND + "); if(el){ try{el.click();}catch(_){return false;} return true;} return false; }"

# hasPublishButton:精确文案"发布"(避开"发布设置")。
_HAS_PUBLISH_JS = "() => [...document.querySelectorAll('button,[role=button],[class*=button]')].some(b => b.offsetParent!==null && (b.textContent||'').trim()==='发布')"
# 点"发布"(合成 click)。
_CLICK_PUBLISH_JS = "() => { const b=[...document.querySelectorAll('button,[role=button],[class*=button]')].find(e=>e.offsetParent!==null && (e.textContent||'').trim()==='发布'); if(!b) return false; try{b.click();}catch(_){return false;} return true; }"
_MARK_EXISTING_SUCCESS_UI_JS = r"""() => {
    document.querySelectorAll('[class*="bili-message"]').forEach(el =>
        el.setAttribute('data-geo-bili-old-message', '1'));
    document.querySelectorAll(
        '[class*="bili-message"],[role="alert"],[class*="toast"],[class*="Toast"]'
    ).forEach(el => el.setAttribute('data-geo-bili-old-error', '1'));
    return true;
}"""
_NEW_SUCCESS_UI_JS = r"""() => {
    const visible = el => {
        const r = el.getBoundingClientRect();
        const s = getComputedStyle(el);
        return r.width > 1 && r.height > 1 && s.display !== 'none' &&
            s.visibility !== 'hidden';
    };
    const nodes = [...document.querySelectorAll('[class*="bili-message"]')]
        .filter(el => !el.hasAttribute('data-geo-bili-old-message') && visible(el) &&
            /发布成功|投稿成功|发表成功|稿件提交成功|提交审核成功/.test(el.innerText || '') &&
            !/发布失败|投稿失败|审核未通过/.test(el.innerText || ''));
    const top = nodes.filter(el => !nodes.some(other => other !== el && other.contains(el)));
    return top.length === 1;
}"""
_NEW_PUBLISH_ERROR_UI_JS = r"""() => {
    const nodes = [...document.querySelectorAll(
        '[class*="bili-message"],[role="alert"],[class*="toast"],[class*="Toast"]')];
    return nodes.some(el => {
        const r = el.getBoundingClientRect(), s = getComputedStyle(el);
        return !el.hasAttribute('data-geo-bili-old-error') &&
            r.width > 1 && r.height > 1 && s.display !== 'none' &&
            s.visibility !== 'hidden' &&
            /发布失败|投稿失败|操作过于频繁|请勿频繁|存在违规|内容不合规|包含敏感|标题不能为空|内容不能为空/.test(el.innerText || '');
    });
}"""
# Only a unique explicit publish action inside a visible confirmation panel may
# continue final submission. Generic page buttons and verification dialogs are out.
_HAS_CONFIRM_JS = r"""() => {
    document.querySelectorAll('[data-geo-bili-publish-confirm="1"]').forEach(el =>
        el.removeAttribute('data-geo-bili-publish-confirm'));
    const panelSelector = '[role="dialog"],[aria-modal="true"],[class*="modal"],[class*="dialog"]';
    const visible = el => {
        const r = el.getBoundingClientRect();
        const s = getComputedStyle(el);
        return r.width > 1 && r.height > 1 && s.display !== 'none' && s.visibility !== 'hidden';
    };
    const inVerify = el => !!el.closest('.bili-img-verify,.base-verify-wrapper,.base-verify-container,.base-verify-content,[class*="verify"],[class*="geetest"],[class*="gaia"]');
    const labels = ['确认发布','确定发布','继续发布','确认投稿','确定投稿'];
    const candidates = new Set();
    for (const panel of document.querySelectorAll(panelSelector)) {
        if (!visible(panel) || inVerify(panel)) continue;
        const panelText = (panel.innerText || '').replace(/\s+/g, '');
        if (!/(发布|投稿)/.test(panelText) || !/(确认|确定|继续)/.test(panelText)) continue;
        for (const button of panel.querySelectorAll('button,[role="button"]')) {
            if (!visible(button) || inVerify(button) || button.disabled ||
                /\bdisabled\b/i.test(String(button.className))) continue;
            if (labels.includes((button.textContent || '').trim())) candidates.add(button);
        }
    }
    if (candidates.size > 1) return 'ambiguous';
    if (candidates.size === 0) return 'none';
    [...candidates][0].setAttribute('data-geo-bili-publish-confirm', '1');
    return 'ready';
}"""
_CLICK_CONFIRM_JS = r"""() => {
    const success = [...document.querySelectorAll('[class*="bili-message"]')].filter(el => {
        const r = el.getBoundingClientRect();
        const style = getComputedStyle(el);
        const text = el.innerText || '';
        return !el.hasAttribute('data-geo-bili-old-message') && r.width > 1 && r.height > 1 &&
            style.display !== 'none' && style.visibility !== 'hidden' &&
            /发布成功|投稿成功|发表成功|稿件提交成功|提交审核成功/.test(text) &&
            !/发布失败|投稿失败|审核未通过/.test(text);
    });
    const top = success.filter(el => !success.some(other => other !== el && other.contains(el)));
    if (top.length === 1) return 'success';
    const marked = [...document.querySelectorAll('[data-geo-bili-publish-confirm="1"]')];
    if (marked.length !== 1) return false;
    const button = marked[0];
    const panel = button.closest('[role="dialog"],[aria-modal="true"],[class*="modal"],[class*="dialog"]');
    if (!panel || !['确认发布','确定发布','继续发布','确认投稿','确定投稿'].includes((button.textContent || '').trim())) return false;
    if (button.disabled || /\bdisabled\b/i.test(String(button.className))) return false;
    const r = button.getBoundingClientRect();
    if (r.width <= 1 || r.height <= 1) return false;
    try { button.click(); return true; } catch (_) { return false; }
}"""

# 成功弹窗里直接给的文章链接(href 含 /opus/ 或 read/cv)。
_FIND_READ_CV_JS = "() => { for (const a of document.querySelectorAll('a[href]')) { const h=a.href||''; if(/\\/opus\\/\\d+|read\\/cv\\d+/.test(h)) return h; } return ''; }"
# body innerText 正则命中。
_BODY_REGEX_TEST_JS = "(p) => { try { const re=new RegExp(p); const t=(document.body && document.body.innerText)||''; return re.test(t); } catch(e){ return false; } }"
# 滑块/极验元素特征。
_SLIDER_ELEM_JS = "() => { for (const s of ['.geetest_box','.geetest_slider','.geetest_radar_tip','.gt_slider_knob','.gt_holder','[class*=\"geetest\"]','[class*=\"gaia-vgate\"]']) { try { const e=document.querySelector(s); if (e && e.offsetParent!==null) return true; } catch(_){} } return false; }"

# captchaSurface / captchaGone / 验证码 OCR 回填。
_HAS_CAPTCHA_JS = "() => !!document.querySelector('.bili-img-verify')"
_CAPTCHA_GONE_JS = "() => { const v=document.querySelector('.bili-img-verify'); return !v || v.offsetParent===null; }"
_CAPTCHA_IMG_SRC_JS = "() => { const i=document.querySelector('.bili-img-verify img'); return i ? (i.getAttribute('src')||i.src||'') : ''; }"
_CAPTCHA_FILL_JS = "(code) => { const el=document.querySelector('.bili-img-verify input.code-input, .bili-img-verify input[type=text]'); if(!el) return; el.focus(); const s=Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set; s.call(el, code); el.dispatchEvent(new Event('input',{bubbles:true})); el.dispatchEvent(new Event('change',{bubbles:true})); }"
_CAPTCHA_CONFIRM_JS = "() => { const b=document.querySelector('.bili-img-verify .confirm'); if(b) b.click(); }"
_CAPTCHA_RESET_JS = "() => { const r=document.querySelector('.bili-img-verify .img-reset'); if(r) r.click(); }"

# 专栏管理页:切「专栏」子 tab / 只标记唯一匹配本次标题的文章。
_CLICK_COLUMN_TAB_JS = "() => { const el=[...document.querySelectorAll('*')].find(e=>(e.textContent||'').trim()==='专栏' && e.offsetParent!==null); if(el){ try{el.click();}catch(_){} } return true; }"
_MARK_UNIQUE_TITLE_JS = r"""(want) => {
    document.querySelectorAll('[data-geo-art="1"]').forEach(e=>e.removeAttribute('data-geo-art'));
    const norm=s=>(s||'').replace(/[\s\u00a0\u3000]/g,'');
    const match=(got,wanted)=>{
        const g=norm(got), w=norm(wanted);
        if (!g || !w) return false;
        if (g===w) return true;
        if (g.length<6 || w.length<6) return false;
        const shorter=g.length<=w.length?g:w, longer=g.length<=w.length?w:g;
        return longer.startsWith(shorter) && /^[…‥.·。•]*$/.test(longer.slice(shorter.length));
    };
    const headings=[...document.querySelectorAll('.opus-card-meta__title h3, [class*=card] h3, h3')]
        .filter(h=>h.offsetParent!==null && match(h.textContent,want));
    if (headings.length!==1) return {count:headings.length,title:'',href:''};
    const h=headings[0], target=h.closest('a')||h;
    target.setAttribute('data-geo-art','1');
    const a=h.closest('a[href]') || h.querySelector('a[href]');
    return {count:1,title:(h.textContent||'').trim(),href:a?(a.href||''):''};
}"""


def _now_iso() -> str:
    return datetime.now(timezone.utc).isoformat()


_PUBLISH_PATHS = {
    "/x/article/creative/article/addup", "/x/dynamic/feed/create/dyn",
    "/x/opus/publish", "/x/opus/create", "/x/opus/submit", "/x/opus/creative/publish",
}


def _formal_publish_params(query: dict, fields: dict, payload_key: str) -> bool:
    payload = fields.get(payload_key)
    confirmed = bool(payload) and (not isinstance(payload, (list, tuple)) or all(payload))
    pending = [(query, 0), (fields, 0)]
    remaining = 4096
    while pending:
        params, depth = pending.pop()
        if depth > 32:
            return False
        if isinstance(params, str):
            encoded = params.strip()
            if encoded.startswith(("{", "[")):
                try:
                    decoded = json.loads(encoded, object_pairs_hook=_unique_fields)
                except (ValueError, RecursionError):
                    return False
                pending.append((decoded, depth + 1))
            elif len(encoded) >= 2 and encoded[0] == '"' and encoded[-1] == '"':
                try:
                    decoded = json.loads(encoded)
                except (ValueError, RecursionError):
                    pass
                else:
                    if isinstance(decoded, str) and decoded != params:
                        pending.append((decoded, depth + 1))
            continue
        if not isinstance(params, (list, tuple, dict)):
            continue
        remaining -= len(params)
        if remaining < 0:
            return False
        if isinstance(params, (list, tuple)):
            pending.extend((item, depth + 1) for item in params)
            continue
        for key, value in params.items():
            name = re.sub(r"[\s_-]", "", key).casefold()
            if "draft" in name or "autosave" in name or "草稿" in name:
                if name not in {"draft", "isdraft", "savedraft", "autosave"}:
                    return False
                allowed = {"0", "false"}
            elif name in {"publish", "ispublish", "submit", "issubmit"}:
                allowed = {"1", "true"}
            elif name == "type" and params is not fields and type(value) is int:
                continue
            elif name.endswith(("action", "action]", "operation", "mode")) or name in {
                "op", "submittype", "publishtype", "type", "status", "state",
            }:
                allowed = {"publish", "submit", "post", "create", "addup"}
            elif name in {"save", "preview"}:
                return False
            else:
                pending.append((value, depth + 1))
                continue
            values = value if isinstance(value, (list, tuple)) else [value]
            remaining -= len(values)
            if remaining < 0 or not values or any(
                not isinstance(item, (str, int)) or str(item).casefold() not in allowed for item in values
            ):
                return False
            if (params is fields or params is query) and name != "autosave":
                confirmed = True
    return confirmed


def _unique_fields(pairs: list) -> dict:
    fields = dict(pairs)
    if len(fields) != len(pairs):
        raise ValueError("ambiguous_publish_fields")
    return fields


def _is_publish_request(request, url: str) -> bool:
    route = urlsplit(url)
    if (
        url != request.url or route.scheme != "https" or route.netloc != "api.bilibili.com"
        or route.path.rstrip("/") not in _PUBLISH_PATHS
        or request.method != "POST" or getattr(request, "resource_type", "") not in {"xhr", "fetch"}
    ):
        return False
    try:
        query = parse_qs(route.query, keep_blank_values=True, strict_parsing=True)
        raw = getattr(request, "post_data", None)
        if raw is None:
            fields = getattr(request, "post_data_json", None)
        elif raw.lstrip().startswith("{"):
            fields = json.loads(raw, object_pairs_hook=_unique_fields)
        else:
            fields = parse_qs(raw, keep_blank_values=True, strict_parsing=True)
    except (ValueError, RecursionError):
        return False
    payload_key = "dyn_req" if route.path.rstrip("/") == "/x/dynamic/feed/create/dyn" else "content"
    return isinstance(fields, dict) and bool(fields) and _formal_publish_params(query, fields, payload_key)


class _PublishWatcher:
    """Observe one final click, retaining only fixed labels after cleanup."""

    def __init__(self) -> None:
        self.started_ms = 0.0
        self._listeners = {}
        self._prior_requests = []
        self.unproven_freshness = False
        self.request = None
        self.response = None
        self.request_state = "unavailable"
        self.business_state = "unavailable"
        self.receipt_id = "unavailable"
        self.phase = "none"
        self.confirmation = "not_attempted"

    def start(self, page: "Page") -> None:
        for event, callback in (("response", self.on_response), ("request", self.on_request)):
            try:
                page.on(event, callback)
            except Exception:
                return
            self._listeners[event] = callback
            self.request_state = self.business_state = self.receipt_id = "none"

    def stop(self, page: "Page") -> None:
        self.started_ms = 0.0
        for event, callback in self._listeners.items():
            with suppress(Exception):
                page.remove_listener(event, callback)
        self._listeners.clear()
        self._prior_requests.clear()
        self.request = self.response = None

    def _track(self, request, url: str) -> bool:
        if not self._listeners or self.request_state == "multiple_requests":
            return False
        try:
            if self.request is request and request is not None:
                return url == request.url
            if not _is_publish_request(request, url):
                return False
            if not self.started_ms:
                self._prior_requests.append(request)
                return False
            if any(previous is request for previous in self._prior_requests):
                return False
            start = self._request_start(request)
            if 0 < start < self.started_ms:
                self._prior_requests.append(request)
                return False
        except Exception:
            return False
        if self.request is not None:
            self.request_state = self.business_state = "multiple_requests"
            self.receipt_id = "unavailable"
            return False
        self.request = request
        self.request_state = "sent_no_response"
        return True

    def on_request(self, request) -> None:
        self._track(request, getattr(request, "url", ""))

    @staticmethod
    def _request_start(request) -> float:
        try:
            start = request.timing.get("startTime", 0)
            return start if type(start) in (int, float) and isfinite(start) else 0
        except Exception:
            return 0

    def _observe_freshness(self, request) -> None:
        if not 0 < self.started_ms < self._request_start(request):
            self.unproven_freshness = True
            self.request_state, self.business_state, self.receipt_id = "unavailable", "unrecognized", "unavailable"

    def check_freshness(self) -> None:
        if self.response is not None:
            self._observe_freshness(self.response.request)
        if self.unproven_freshness:
            raise UnknownError("B站发布请求时间无法确认，禁止重试")

    def on_response(self, response) -> None:
        request = getattr(response, "request", None)
        url = getattr(response, "url", "") or getattr(request, "url", "")
        if not self._track(request, url):
            return
        self._observe_freshness(request)
        if self.unproven_freshness:
            return
        if self.response is not None and self.response is not response:
            self.request_state = self.business_state = "multiple_requests"
            self.receipt_id = "unavailable"
            return
        self.response = response

    async def receipt(self) -> str:
        self.check_freshness()
        if self.request_state == "multiple_requests":
            raise UnknownError("B站检测到多次提交请求，无法确认唯一回执，禁止重试")
        if self.response is None:
            return ""
        if not 200 <= self.response.status < 300:
            self.request_state, self.business_state = "response_non2xx", "http_failure"
            bk.mark_final_request_status("failed")
            raise UnknownError("B站发布接口未返回成功状态，请人工核验，禁止重试")
        self.request_state, self.business_state = "response_2xx", "read_failed"
        bk.mark_final_request_status("response_observed")
        try:
            body = await asyncio.wait_for(self.response.json(), timeout=5.0)
        except Exception:
            raise UnknownError("B站发布回执无法读取，禁止重试") from None
        if self.request_state == "multiple_requests":
            raise UnknownError("B站发布回执不唯一，禁止重试")
        self.business_state = "unrecognized"
        self.check_freshness()
        payload = body if isinstance(body, dict) else {}
        code = payload.get("code")
        if type(code) not in (int, str) or not re.fullmatch(r"-?[0-9]+", str(code)):
            raise UnknownError("B站发布回执缺少明确业务码，禁止重试")
        if str(code) != "0":
            message = str(payload.get("message") or payload.get("msg") or "")
            limited = str(code) in {"-509", "429", "-429"} or re.search(
                r"频繁|频率|限频|限流|投稿上限|发布上限|次数已达|稍后再发|(?:操作|发布|投稿)(?:过快|太快)", message,
            )
            rejected = re.search(
                r"违规|不合规|敏感|违禁|审核未通过|(?:标题|正文|内容).{0,8}(?:为空|必填|缺失|过短)"
                r"|(?:缺少|请填写|请输入|请添加)(?:文章)?(?:标题|正文|内容)", message,
            )
            if limited or rejected:
                self.business_state = "rejected"
                bk.mark_final_receipt_status("business_rejected")
                if limited:
                    raise RateLimitError("B站发布频率受限")
                raise ContentRejectedError("B站拒绝提交的标题或正文")
            raise UnknownError("B站发布业务结果无法确认，禁止重试")
        data = payload.get("data")
        data = data if isinstance(data, dict) else {}
        ids = [(key, data[key]) for key in ("opus_id", "dyn_id", "aid") if data.get(key) not in (None, "")]
        self.receipt_id = "invalid" if ids else "missing"
        if len({str(value) for _, value in ids}) != 1 or any(
            type(value) not in (str, int) or not re.fullmatch(r"[1-9][0-9]{0,31}", str(value))
            for _, value in ids
        ):
            raise UnknownError("B站发布回执缺少唯一有效稿件编号，禁止重试")
        self.business_state, self.receipt_id = "accepted", "present"
        bk.mark_final_receipt_status("business_accepted")
        key, post_id = ids[0]
        return (_READ_URL_PREFIX if key == "aid" else _OPUS_URL_PREFIX) + str(post_id)


class BilibiliPublisher(Publisher):
    """B站专栏适配器。"""

    code = CODE

    async def classify_post_submit_navigation(
        self, page: "Page", article: Article
    ) -> str | None:
        # An editor toast is diagnostic only; require a loaded destination.
        return await bk.classify_loaded_article_page(page, article.title or "", CODE)

    def desktop_editor_url(self, account: Account) -> str:
        return "https://member.bilibili.com/platform/upload/text/new-edit"

    async def desktop_prepare_editor(
        self, page: "Page", account: Account, article: Article
    ) -> None:
        raise PlatformDownError("B站专栏桌面草稿保存回读尚未验证，已在打开编辑器前停止")

    def __init__(self) -> None:
        # 默认线上;测试覆盖成本地假编辑器服务地址。
        self.launch_url = _DEFAULT_LAUNCH_URL
        self.home_url = _DEFAULT_HOME_URL
        self.content_url = _DEFAULT_CONTENT_URL
        self.draft_frame_hint = _DEFAULT_DRAFT_FRAME_HINT
        self.editor_frame_hint = _DEFAULT_EDITOR_FRAME_HINT
        self.title_selector = _DEFAULT_TITLE_SELECTOR
        self.body_selector = _DEFAULT_BODY_SELECTOR
        self.app_mount_selector = _DEFAULT_APP_MOUNT_SELECTOR
        # 进编辑器时长预算(实例字段便于单测缩短):总等待 / 挂死首探延迟 / 每次重载自救后追加等待。
        self.enter_editor_wait_s = 50.0
        self.stall_probe_after_s = 15.0
        self.stall_reload_wait_s = 40.0
        self._ocr = None  # ddddocr 实例(首次触发字符验证码时局部 import 懒加载)
        self._ocr_reason = ""  # OCR 不可用的具体原因(import 缺依赖 / init 失败 / 模型缺失),透传进报错 detail
        self._body_editor: fk.DetectedEditor | None = None
        # 最终动作后只等待回执，超时必须 unknown，绝不重试。实例字段便于单测缩短。
        self.publish_receipt_timeout_s = 60.0
        self._watcher = _PublishWatcher()

    # ── 保活检测 ────────────────────────────────────────────────────────────
    async def check_health(self, page: "Page", account: Account) -> bool:
        return await check_authenticated_shell(
            page, url=self.home_url, platform_name="B站创作中心",
            auth_cookie_names=("SESSDATA",),
            login_url_markers=("passport.bilibili.com", "/login"),
            login_texts=("扫码登录", "密码登录", "请先登录"),
            shell_selectors=("a[href*='/platform/upload/text']", "[class*='user-name']", "[class*='userName']"),
            shell_texts=(),
            challenge_texts=("安全验证", "拖动滑块", "人机验证"),
        )

    # ── 发布主流程 ──────────────────────────────────────────────────────────
    async def publish(
        self, page: "Page", account: Account, article: Article, opts: PublishOpts,
        on_step: "OnStep | None" = None,
    ) -> PublishResult:
        """流程:开落地页 → 进编辑器 frame(york/read-editor)→ 填标题 → 填正文(ProseMirror
        粘 HTML + 工具栏内联图)→ (dry-run 停 | 点发布 + 自动过字符验证码 + 抓链接)。"""
        # Native title/body helpers are staged; platform draft readback and
        # remaining popup/captcha controls still need verification.
        if opts.desktop_execution:
            raise PlatformDownError("B站专栏桌面草稿保存回读尚未验证，已在打开编辑器前停止")
        if opts.desktop_execution and opts.schedule_at:
            raise ContentRejectedError("B站专栏桌面端尚不支持预约发布，已阻止即时提交")
        # 1) 打开专栏投稿落地页(cookie 已 context 级注入,不重复注入)。
        if not desktop_editor_prepared(page):
            try:
                await page.goto(self.launch_url, wait_until="commit", timeout=30000)
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError("打开落地页失败", detail=str(exc)) from exc
            try:
                await page.wait_for_load_state("load", timeout=25000)
            except Exception:  # noqa: BLE001
                pass
        cur = await bk.eval_script(page, "location.href", default="") or ""
        if "passport.bilibili.com" in cur or "/login" in cur:
            raise LoginRequiredError("被重定向到 passport,cookie 失效")
        await self._dismiss_popups(page)

        # 2) 进真编辑器 frame(点"新的创作"→ york/read-editor iframe)。
        if desktop_editor_prepared(page):
            frame = await self._find_editor_frame(page)
            if frame is None:
                raise PlatformDownError("B站专栏已验证编辑器 iframe 不可用，已停止填写")
        else:
            frame = await self._enter_editor(page)

        # 3) 标题(返回重挂后最终生效的编辑器 frame,供填正文复用)。
        if opts.desktop_execution:
            frame = await self._fill_title(frame, page, article.title or "", trusted_input=True)
        else:
            frame = await self._fill_title(frame, page, article.title or "")

        # 4) 正文(ProseMirror 粘 HTML;文字+排版+内联图)。
        if opts.desktop_execution:
            frame = await self._fill_body(frame, page, article, trusted_input=True)
        else:
            frame = await self._fill_body(frame, page, article)

        # 5) 发布。dry-run 到此为止:只验证"发布"按钮还在,不真发。
        if opts.dry_run:
            if not await self._has_publish_button(frame, 15.0):
                raise PlatformDownError("dry-run 未找到「发布」按钮")
            return PublishResult(platform_post_id="dry-run")

        url = await self._click_publish_and_extract(page, frame, article, on_step)
        return PublishResult(
            url=url, published_at=_now_iso(),
            platform_post_id=url.removeprefix(_OPUS_URL_PREFIX).removeprefix(_READ_URL_PREFIX),
            submission_receipt=getattr(self, "_submission_receipt", None),
        )

    # ── 进编辑器 ───────────────────────────────────────────────────────────
    async def _enter_editor(self, page: "Page") -> "Frame":
        """从落地页进真编辑器 frame:在 read-draft iframe 内点"新的创作",等编辑器 iframe
        (.ProseMirror)就绪返回该 frame。

        命门:点击要**周期性重试**(落地页 iframe 的 handler 刚加载可能还没挂);编辑器按
        .ProseMirror **存在性**检测(不死磕 iframe src hint);真实点击/合成点击跨重试轮流单发。
        「新的创作」迟迟点不到时先探**落地页挂死**(debug-4665:read-draft iframe 的 document
        请求挂起无响应,iframe 恒空壳)—— 重新导航冷加载自救(掐掉挂死的 pending 请求换新连接
        重拉,最多 2 次,sohu/baijiahao 同款先例),仍挂死才定性节点网络给确切文案。
        """
        loop = asyncio.get_event_loop()
        deadline = loop.time() + self.enter_editor_wait_s
        stall_probe_at = loop.time() + self.stall_probe_after_s
        last_click = 0.0
        clicked_once = False
        attempt = 0
        reloads = 0
        while loop.time() < deadline:
            fr = await self._find_editor_frame(page)
            if fr is not None:
                return fr
            # 当日投稿上限:点"新的创作"会弹"达到当日投稿上限"遮罩、编辑器永不开 —— 早判早退,
            # 别傻等 50s 再误报"编辑器未就绪"(这是平台每日配额,非选择器/平台故障)。
            if clicked_once and await self._daily_limit_hit(page):
                raise RateLimitError(
                    "B站已达当日专栏投稿上限(LV1-3 每天 1 篇 / LV4-6 每天 5 篇),请明日再发或改用更高等级账号"
                )
            # 落地页挂死自救:一直没点到过按钮 + 已过首探时点 + 判定挂死 → 重新导航冷加载。
            # 只在 clicked_once=False 时触发(点到过按钮说明落地页是活的,慢在编辑器,别推倒重来)。
            if (
                not clicked_once
                and reloads < 2
                and loop.time() >= stall_probe_at
                and await self._draft_frame_stalled(page)
            ):
                reloads += 1
                _log.warning(
                    "B站专栏落地页挂死(read-draft iframe 空壳/SPA 未渲染),重新导航自救",
                    extra={"fields": {"attempt": reloads}},
                )
                try:
                    await page.goto(self.launch_url, wait_until="commit", timeout=20000)
                except Exception as exc:  # noqa: BLE001
                    raise PlatformDownError("落地页挂死后重载失败", detail=str(exc)) from exc
                try:
                    await page.wait_for_load_state("load", timeout=15000)
                except Exception:  # noqa: BLE001
                    pass
                # 重载后可能这次被踢 passport(cookie 边缘态)→ 给确切的登录报错,别再空等。
                cur = await bk.eval_script(page, "location.href", default="") or ""
                if "passport.bilibili.com" in cur or "/login" in cur:
                    raise LoginRequiredError("被重定向到 passport,cookie 失效")
                await self._dismiss_popups(page)
                deadline = loop.time() + self.stall_reload_wait_s
                stall_probe_at = loop.time() + self.stall_probe_after_s
                last_click = 0.0
                continue
            if loop.time() - last_click > 4.0:
                if await self._click_new_create(page, use_real=(attempt % 2 == 1)):
                    clicked_once = True
                attempt += 1
                last_click = loop.time()
            await asyncio.sleep(1.0)
        if not clicked_once:
            if await self._draft_frame_stalled(page):
                extra = f"已自动重载 {reloads} 次仍未恢复," if reloads else ""
                raise PlatformDownError(
                    "B站专栏落地页内容区一直空白(york/read-draft iframe 文档请求挂起,"
                    f"「新的创作」未渲染)——{extra}多为节点网络/代理对 B站的连接异常,"
                    "请检查节点网络后重试"
                )
            raise PlatformDownError("落地页未找到「新的创作」(选择器/iframe 漂移?)")
        # 收尾再判一次当日上限(遮罩可能在最后一次点击后才出现)。
        if await self._daily_limit_hit(page):
            raise RateLimitError(
                "B站已达当日专栏投稿上限(LV1-3 每天 1 篇 / LV4-6 每天 5 篇),请明日再发或改用更高等级账号"
            )
        raise PlatformDownError(f"点「新的创作」后编辑器({self.body_selector})未就绪")

    async def _daily_limit_hit(self, page: "Page") -> bool:
        """探测"达到当日投稿上限"遮罩(扫顶层 + 各 frame 的可见文本)。命中返回 True。"""
        for fr in [page, *list(page.frames)]:
            try:
                if await bk.eval_script(fr, None, default=False, _func=_DAILY_LIMIT_JS, _arg=None):
                    return True
            except Exception:  # noqa: BLE001 frame 释放瞬间可能抛,容忍
                continue
        return False

    async def _draft_frame_stalled(self, page: "Page") -> bool:
        """判定「落地页挂死」(debug-4665 病根,与 sohu-4629/baijiahao-4630 同源=取流链路挂起):
        ① SPA 挂载点恒空壳 → 主文档 JS chunk 挂起未渲染;
        ② 挂载点渲染出了 read-draft iframe 标签,但其文档恒空壳 → iframe 的 document 请求
           挂起未返回。此时 frame.url 常为**空串**(文档从未 commit),按 hint 扫不到 frame
           同样计入挂死。
        页面已渲染且 iframe 有内容(按钮没找到是别的问题)/ 无 read-draft iframe(改版漂移)
        → False,交既有报错路径。误判成本低:多做一次无害重载。"""
        top = await bk.eval_script(
            page,
            None,
            default=None,
            _func=_LANDING_STATE_JS,
            _arg=[self.app_mount_selector, self.draft_frame_hint],
        )
        if not isinstance(top, dict):
            return False  # 顶层探测失败(页面已死/导航中):保守不自救,交既有报错路径
        if top.get("mountEmpty"):
            return True
        if not top.get("hasDraftTag"):
            return False
        for fr in list(page.frames):
            if self.draft_frame_hint not in (fr.url or ""):
                continue
            # 已 commit 的 read-draft frame:body 空壳=挂死;eval 异常(导航竞态)也按挂死。
            return bool(await bk.eval_script(fr, _FRAME_BLANK_JS, default=True))
        return True  # iframe 标签在,但 frame 文档从未 commit(url 空)= document 请求挂起

    async def _find_editor_frame(self, page: "Page") -> "Frame | None":
        """按平台专用选择器优先解析安全正文编辑器，再允许检测器回退。"""
        editor = await self._resolve_body_editor(page, timeout=0.0)
        return editor.root if editor is not None else None

    async def _resolve_body_editor(
        self, page: "Page", *, timeout: float
    ) -> fk.DetectedEditor | None:
        editor = await fk.resolve_body_editor(
            page, (self.body_selector,), timeout=timeout, marker=_BODY_MARKER
        )
        self._body_editor = editor
        return editor

    def _body_selector_for(self, root: "Frame") -> str:
        editor = self._body_editor
        if editor is not None and editor.root is root:
            return editor.selector
        return self.body_selector

    async def _click_new_create(self, page: "Page", use_real: bool) -> bool:
        """在草稿落地 iframe(找不到则所有 frame + 顶层)里点"新的创作"。
        use_real=True 用 Playwright 真实点击(isTrusted,真站导航需要);False 用合成 click。命中返回 True。"""
        frames = [fr for fr in page.frames if self.draft_frame_hint in (fr.url or "")]
        if not frames:
            # 没按 hint 命中,退化扫所有 frame(含主 frame=顶层页)。
            frames = list(page.frames)
        hit = False
        for fr in frames:
            if use_real:
                marked = await bk.eval_script(fr, None, default=False, _func=_MARK_NEW_JS, _arg=None)
                if not marked:
                    continue
                hit = True
                loc = fr.locator('[data-geo-new="1"]').first
                # ScrollIntoView/Click 必须带超时:弹窗(如"达到当日投稿上限")挡住时绝不无限挂起。
                try:
                    await loc.scroll_into_view_if_needed(timeout=4000)
                except Exception:  # noqa: BLE001
                    pass
                try:
                    await loc.click(timeout=4000)
                except Exception:  # noqa: BLE001
                    pass
                await bk.eval_script(fr, None, default=None, _func=_UNMARK_NEW_JS, _arg=None)
            else:
                # 合成 click:一次 eval 内 find+click。
                res = await bk.eval_script(fr, None, default=False, _func=_SYNTH_CLICK_NEW_JS, _arg=None)
                if res:
                    hit = True
        return hit

    async def _dismiss_popups(self, page: "Page") -> None:
        """关掉新手引导/活动浮层(best-effort,只点引导类,绝不点取消/关闭)。"""
        await bk.eval_script(page, None, default=None, _func=_DISMISS_POPUPS_JS, _arg=None)

    # ── 标题 ────────────────────────────────────────────────────────────────
    async def _fill_title(
        self, frame: "Frame", page: "Page", title: str,
        *, trusted_input: bool = False,
    ) -> "Frame":
        """填标题,返回最终生效的编辑器 frame(重挂可能换了引用,供后续填正文复用)。

        命门(4357 故障根因):B站编辑器 iframe 先渲染骨架屏、再客户端重挂真编辑器(skeleton→real)。
        wait_visible 命中的标题 textarea 会在重挂瞬间被移除再重建 → 单发 setter 撞到 querySelector
        为 null(返回 'no')误报「标题框选择器未命中」。故轮询重试:每轮灌值并校验 el.value==title,
        frame 失效时重取含 .ProseMirror 的编辑器 frame,deadline 内骑过重挂空窗。
        """
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 25.0
        want = "val=" + title
        last = ""
        while True:
            try:
                await bk.wait_visible(frame, "css", self.title_selector, "", 3.0)
                if trusted_input:
                    fields = frame.locator(self.title_selector)
                    if await fields.count() != 1:
                        res = "no"
                    else:
                        field = fields.first
                        await field.fill(title)
                        res = "val=" + str(await field.input_value())
                else:
                    res = await bk.eval_script(
                        frame, None, default="no", _func=_FILL_TITLE_JS,
                        _arg=[self.title_selector, title]
                    )
            except Exception:  # noqa: BLE001 frame 重挂失效/元素未现 → 下方重取 frame 再试
                res = "no"
            if res == want:
                return frame
            if isinstance(res, str) and res.startswith("val="):
                last = res[4:]
            if loop.time() > deadline:
                raise PlatformDownError(
                    f"标题框灌值失败 {self.title_selector!r}(编辑器重渲染未稳定;实得 {last!r})"
                )
            # frame 可能已被 skeleton→real 重挂替换,重取含 .ProseMirror 的编辑器 frame。
            fr2 = await self._find_editor_frame(page)
            if fr2 is not None:
                frame = fr2
            await asyncio.sleep(0.5)

    # ── 正文 ────────────────────────────────────────────────────────────────
    def _require_editor_origin(self, frame: "Frame") -> str:
        try:
            route = urlsplit(frame.url)
            launch = urlsplit(self.launch_url)
            same_origin = (
                route.scheme == launch.scheme and route.hostname == launch.hostname
                and route.port == launch.port
            )
            if (
                route.scheme in {"https", "http"} and route.hostname and route.username is None
                and (same_origin or (route.scheme == "https" and route.hostname.endswith(".bilibili.com")))
            ):
                return f"{route.scheme}://{route.netloc}"
        except (AttributeError, TypeError, ValueError):
            pass
        bk.mark_failure_substage("bilibili_editor_target_mismatch")
        raise PlatformDownError("B站专栏编辑器来源不可信，已阻止写入")

    async def _fill_body(
        self, frame: "Frame", page: "Page", article: Article,
        *, trusted_input: bool = False,
    ) -> "Frame":
        """从权威 Markdown 向 B站编辑器写入正文。"""
        # Fixed labels only. A failed image segment is reported through the
        # existing, persisted failure_stage field without browser error text.
        self._image_write_stage = ""
        self._image_source_state = "unobserved"
        editor = self._body_editor
        if editor is None or not same_target(editor.root, frame):
            editor = await self._resolve_body_editor(page, timeout=15.0)
        if editor is None:
            bk.mark_failure_substage("bilibili_editor_target_mismatch")
            raise FormatRepairExhaustedError("未找到唯一安全的 B站正文编辑器，已阻止写入")
        frame = editor.root
        self._require_editor_origin(frame)
        try:
            await bk.wait_visible(frame, "css", editor.selector, "", 15.0)
        except Exception:
            bk.mark_failure_substage("bilibili_editor_target_mismatch")
            raise FormatRepairExhaustedError("B站正文编辑器未出现，已阻止写入") from None

        authoritative_markdown = bk.strip_leading_title(article.content or "")
        if trusted_input and any(
            is_image for is_image, _ in _split_body_segments(authoritative_markdown)
        ):
            raise PlatformDownError("B站桌面正文图片尚无真实浏览器上传验证，已停止")
        for is_image, source in _split_body_segments(authoritative_markdown):
            if is_image and not _resolve_inline_local(source, article.inline_images or {}):
                raise PlatformDownError("正文内联图片缺少可上传的本地文件，已阻止不完整发布")
        state_capability = await bk.eval_script(
            frame, None, default="unknown", _func=_STATE_WRITER_CAPABILITY_JS,
            _arg=editor.selector,
        )
        if state_capability not in {"ready", "unsupported"}:
            bk.mark_failure_substage("bilibili_editor_target_mismatch")
            raise FormatRepairExhaustedError("B站正文编辑器 iframe 已失效，已阻止写入")
        fatal: dict[str, PyBrowserError] = {}
        expected_text = ""

        async def render(source: str) -> str:
            nonlocal expected_text
            # Shared repair passes this rendered payload to summarize_expected.
            # Build the same segmented shape that the writer produces: text blocks
            # plus standalone uploaded images (not Markdown re-rendered a second time).
            html_parts: list[str] = []
            for is_image, value in _split_body_segments(source):
                if is_image:
                    if _resolve_inline_local(value, article.inline_images or {}):
                        # Bilibili may strip alt text, so authoritative image
                        # identity is the Markdown source proven by upload.
                        html_parts.append(f'<img src="{_esc(value)}">')
                    continue
                html = _HTML_IMG_TAG_RE.sub("", _render_markdown_to_html(value))
                if html.strip():
                    html_parts.append(html)
            rendered = "".join(html_parts) or "<p></p>"
            expected_text = bk.normalized_html_visible_text(rendered)
            return rendered

        def summarize_expected(rendered_html: str) -> bk.StructureSummary:
            return bk.summarize_html_structure(rendered_html)

        async def clear() -> None:
            self._require_editor_origin(frame)
            if trusted_input:
                target = frame.locator(editor.selector)
                if await target.count() != 1:
                    bk.mark_failure_substage("bilibili_editor_target_mismatch")
                    raise PlatformDownError("B站正文编辑器不唯一，已停止")
                if (await target.inner_text()).strip():
                    await target.click()
                    await target.press("ControlOrMeta+A")
                    await target.press("Backspace")
                    if (await target.inner_text()).strip():
                        raise PlatformDownError("B站正文真实清空未生效，已停止")
                return
            cleared = await bk.eval_script(
                frame, None, default=False, _func=_CLEAR_PM_JS, _arg=editor.selector,
            )
            if not cleared:
                raise PlatformDownError("B站正文编辑器无法清空")
            await asyncio.sleep(0.2)

        def writer(mode: str):
            async def write(_payload: str) -> bool:
                if fatal:
                    return False
                try:
                    return await self._write_authoritative_body(
                        frame, page, article, authoritative_markdown, mode,
                    )
                except RateLimitError as exc:
                    fatal["error"] = exc
                    return False
            return write

        async def trusted_paste(payload: str) -> bool:
            return await self._paste_html(frame, page, payload, native_only=True)

        def path(name: str, mode: str) -> bk.BodyWriteStrategy:
            return bk.BodyWriteStrategy(
                name,
                render,
                clear,
                writer(mode),
                summarize_expected=summarize_expected,
            )

        selected = (
            bk.BodyWriteStrategy(
                "trusted_browser_paste", render, clear, trusted_paste,
                summarize_expected=summarize_expected,
            )
            if trusted_input else
            (path("editor_state", "state") if state_capability == "ready" else
             path("clipboard_html", "paste"))
        )
        result = await bk.execute_body_write_repair(
            authoritative_source=authoritative_markdown,
            capability="rich",
            strategies=(selected,),
        )
        if fatal:
            raise fatal["error"]
        if result.dispatched:
            result = await self._verify_body_readback(frame, editor.selector, result, expected_text)
        self._body_write_result = result
        if not result.dispatched or result.failure_stage:
            failure_stage = result.failure_stage
            if failure_stage == "write" and self._image_write_stage in {
                "image_mapping", "editor_focus", "toolbar_state",
                "baseline_snapshot", "menu_open", "file_chooser",
                "file_dispatch", "editor_commit", "cdn_identity",
                "source_identity",
            }:
                error_type = result.attempts[-1].error_type if result.attempts else ""
                error_category = {
                    "PlatformDownError": "platform_down",
                    "RateLimitError": "rate_limit",
                    "TimeoutError": "timeout",
                    "OtherError": "other",
                }.get(error_type, "other")
                image_stage = self._image_write_stage
                if image_stage == "cdn_identity" and self._image_source_state in {
                    "editor_missing", "no_image", "protocol_relative", "blob_source",
                    "data_source", "relative_source", "http_only", "empty_source",
                    "probe_error",
                }:
                    image_stage = f"cdn_identity_{self._image_source_state}"
                failure_stage = f"write.image.{image_stage}.{error_category}"
            raise FormatRepairExhaustedError(
                "B站专栏正文写入未确认，已在最终提交前中止",
                detail=result.reason,
                format_validation={
                    "strategy": result.strategy,
                    "capability": result.capability,
                    "text_coverage": result.text_coverage,
                    "format_preserved": result.format_preserved,
                    "draft_reloaded": result.draft_reloaded,
                    "reason": result.reason,
                    "failure_stage": failure_stage,
                    "expected_structure": _structure_counts(result.expected_structure),
                    "actual_structure": _structure_counts(result.actual_structure),
                },
            )
        return frame

    async def _editor_frame_visible(self, frame: "Frame") -> bool:
        while frame is not None and callable(getattr(frame, "frame_element", None)):
            if frame is getattr(getattr(frame, "page", None), "main_frame", None):
                break
            element = await frame.frame_element()
            if element is None:
                break
            try:
                if await element.evaluate(_FRAME_VISIBLE_JS) is not True:
                    return False
            finally:
                if callable(getattr(element, "dispose", None)):
                    await element.dispose()
            frame = getattr(frame, "parent_frame", None)
        return True

    async def _verify_body_readback(
        self, frame: "Frame", selector: str, result: bk.BodyWriteResult, expected_text: str,
    ) -> bk.BodyWriteResult:
        async def read() -> tuple[bk.StructureSummary | None, bool]:
            snapshot = await bk.eval_script(
                frame, None, default=None, _func=_BODY_READBACK_JS, _arg=selector,
            )
            if not isinstance(snapshot, dict) or not isinstance(snapshot.get("html"), str):
                return None, False
            html = snapshot["html"]
            if not isinstance(snapshot.get("text"), str):
                return bk.summarize_html_structure(html), False
            text = bk.normalize_visible_text(snapshot["text"])
            matches = (
                snapshot.get("hiddenText") is False
                and text == bk.normalized_html_visible_text(html)
                and expected_text.startswith(text)
            )
            return bk.summarize_html_structure(html), matches

        reads = []
        for attempt in range(2):
            if attempt:
                await asyncio.sleep(0.35)
            try:
                visible = await asyncio.wait_for(self._editor_frame_visible(frame), timeout=5.0)
            except Exception:
                reads.append((None, False))
                break
            if not visible:
                reads.append((bk.StructureSummary(), False))
                break
            reads.append(await read())
        actual = reads[-1][0] or bk.StructureSummary()
        expected = result.expected_structure
        coverage = bk.text_coverage(expected, actual)
        substage = ""
        if any(summary is None for summary, _ in reads):
            substage = "bilibili_editor_target_mismatch"
        elif not all(matches for _, matches in reads):
            substage = "bilibili_body_readback"
        elif not actual.text_length:
            substage = "bilibili_paste_unaccepted"
        elif (
            reads[0][0] != actual or coverage < 0.8 or actual.image != expected.image
            or (expected.heading and not actual.heading)
            or (expected.list_item and not actual.list_item)
            or (expected.bold and not actual.bold)
        ):
            substage = "bilibili_body_readback"
        trace = bk.current_pre_submit_trace()
        if trace and trace.attempts:
            trace.attempts[-1].actual_structure = actual
            if substage:
                trace.attempts[-1].terminal_stage = "local_readback"
        if substage:
            bk.mark_failure_substage(substage)
        return replace(
            result, actual_structure=actual, text_coverage=coverage,
            format_preserved=not substage, failure_stage="local_readback" if substage else "",
            reason="body_readback_failed" if substage else result.reason,
        )

    async def _paste_html(
        self, frame: "Frame", page: "Page", html: str, *, native_only: bool = False,
    ) -> bool:
        origin = self._require_editor_origin(frame)
        parser = _HTMLFormatSignatureParser()
        parser.feed(html)
        parser.close()
        plain = "".join(parser.text_parts).strip()
        selector = self._body_selector_for(frame)
        grant = getattr(getattr(page, "context", None), "grant_permissions", None)
        if callable(grant):
            try:
                await grant(["clipboard-write"], origin=origin)
            except Exception:
                pass
            else:
                if await self._native_paste_html(frame, page, selector, html, plain):
                    return True
        if native_only:
            return False
        self._require_editor_origin(frame)
        return await bk.eval_script(
            frame, None, default=False, _func=_PASTE_HTML_JS, _arg=[selector, html, plain],
        )

    async def _native_paste_html(
        self, frame: "Frame", page: "Page", selector: str, html: str, plain: str,
    ) -> bool:
        async with _NATIVE_CLIPBOARD_LOCK:
            self._require_editor_origin(frame)
            prepared = None
            try:
                prepared = await bk.eval_script(
                    frame, None, default=None, _func=_WRITE_CLIPBOARD_JS, _arg=[html, plain],
                )
                if prepared is not True:
                    return False
                target = frame.locator(selector)
                if await target.count() != 1:
                    bk.mark_failure_substage("bilibili_editor_target_mismatch")
                    raise PlatformDownError("B站正文编辑器不唯一，已停止")
                await target.click()
                await target.press("ControlOrMeta+End")
                self._require_editor_origin(frame)
                await page.keyboard.press("ControlOrMeta+v")
                await asyncio.sleep(0.4)
                return True
            finally:
                if prepared is not False and not await bk.eval_script(
                    frame, None, default=False, _func=_CLEAR_CLIPBOARD_JS, _arg=None,
                ):
                    raise PlatformDownError("B站专栏剪贴板清理失败，已停止")

    async def _write_authoritative_body(
        self, frame: "Frame", page: "Page", article: Article, markdown: str, mode: str,
    ) -> bool:
        """按原始段落/图片顺序写入；任何路径都不从失败后的编辑器内容派生。"""
        segments = _split_body_segments(markdown) or [(False, markdown)]
        for is_image, value in segments:
            self._require_editor_origin(frame)
            if is_image:
                self._image_write_stage = "image_mapping"
                local = _resolve_inline_local(value, article.inline_images or {})
                if not local:
                    raise PlatformDownError("正文内联图片缺少可上传的本地文件，已阻止不完整发布")
                self._image_write_stage = "editor_focus"
                await self._focus_editor(frame)
                self._require_editor_origin(frame)
                await self._upload_inline_image(frame, page, local)
                self._image_write_stage = ""
                continue
            self._image_write_stage = ""
            html = _HTML_IMG_TAG_RE.sub("", _render_markdown_to_html(value))
            if not html.strip():
                continue
            await self._focus_editor(frame)
            if mode == "paste":
                if not await self._paste_html(frame, page, html):
                    return False
                await asyncio.sleep(0.3)
                continue
            script = {
                "state": _STATE_INSERT_HTML_JS,
                "insert_html": _INSERT_HTML_JS,
            }[mode]
            self._require_editor_origin(frame)
            if not await bk.eval_script(
                frame, None, default=False, _func=script,
                _arg=[self._body_selector_for(frame), html],
            ):
                return False
            await asyncio.sleep(0.3)
        await self._close_image_dropdown(frame)
        await asyncio.sleep(0.5)
        expected_images = sum(1 for is_image, _ in segments if is_image)
        if expected_images:
            self._image_write_stage = "editor_commit"
            if await self._pm_img_count(frame) != expected_images:
                raise PlatformDownError("编辑器图片数量与正文不符，已阻止不完整发布")
            self._image_write_stage = ""
        return True

    async def _focus_editor(self, frame: "Frame") -> None:
        await bk.eval_script(
            frame, None, default=False, _func=_FOCUS_EDITOR_JS,
            _arg=self._body_selector_for(frame),
        )






    async def _pm_img_count(self, frame: "Frame") -> int:
        v = await bk.eval_script(
            frame, None, default=-1, _func=_PM_IMG_COUNT_JS,
            _arg=self._body_selector_for(frame),
        )
        return int(v) if isinstance(v, (int, float)) else -1

    async def _wait_img_count_grew(self, frame: "Frame", before: int, timeout: float) -> bool:
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            if await self._pm_img_count(frame) > before:
                return True
            await asyncio.sleep(0.3)
        return False

    # ── 内联图上传(工具栏 web component shadow dropdown)──────────────────────
    async def _upload_inline_image(self, frame: "Frame", page: "Page", local_path: str) -> None:
        """Dispatch one image and require a new editor image before continuing."""
        self._image_write_stage = "editor_focus"
        await self._focus_editor(frame)
        self._image_write_stage = "toolbar_state"
        st = await bk.eval_script(frame, None, default=None, _func=_IMG_BTN_STATE_JS, _arg=None)
        if st is None:
            bk.mark_failure_substage("image_toolbar_missing")
            raise PlatformDownError("查图片按钮(eva3-toolbar-image)失败")
        if st == "none":
            bk.mark_failure_substage("image_toolbar_missing")
            raise PlatformDownError("工具栏图片按钮(eva3-toolbar-image)未出现")
        if st == "disabled":
            raise RateLimitError("B站已达当日专栏投稿上限，图片按钮禁用且只能保存草稿")

        self._image_write_stage = "baseline_snapshot"
        imgs_before = await self._pm_img_count(frame)
        if imgs_before < 0:
            raise PlatformDownError("无法读取编辑器图片数量，已阻止不完整发布")
        await self._upload_inline_image_once(frame, page, local_path, imgs_before)

    async def _uploaded_image_sources(self, frame: "Frame") -> list[str]:
        values = await bk.eval_script(
            frame,
            None,
            default=[],
            _func="""(sel) => {
                const pm=document.querySelector(sel); if(!pm)return [];
                const source=im=>{
                    const candidates=['data-original','data-actual-src','data-src','src']
                        .map(name=>im.getAttribute(name)||'');
                    const valid=candidates.filter(value=>{
                        try {
                            const url=new URL(value, location.href);
                            return url.protocol==='https:' &&
                                /(^|\\.)(hdslb|biliimg)\\.com$/i.test(url.hostname);
                        } catch (_) { return false; }
                    });
                    const identities=[...new Set(valid.map(value=>{
                        const url=new URL(value, location.href);
                        return url.origin+url.pathname;
                    }))];
                    return identities.length===1 ? new URL(valid[0], location.href).href : '';
                };
                return [...pm.querySelectorAll('img')].map(source).filter(Boolean);
            }""",
            _arg=self._body_selector_for(frame),
        )
        if not isinstance(values, list):
            return []
        return [str(value) for value in values if isinstance(value, str) and value]

    async def _wait_unique_uploaded_image(
        self, frame: "Frame", before_sources: list[str], timeout: float
    ) -> str:
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while True:
            current = await self._uploaded_image_sources(frame)
            if len(current) > len(before_sources):
                remaining = Counter(
                    _canonical_image_src(source) for source in before_sources
                )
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
                self._image_source_state = await self._image_source_category(frame)
                bk.mark_failure_substage(
                    "image_source_temporary" if self._image_source_state in {
                        "data_source", "blob_source", "protocol_relative",
                    } else "image_upload_timeout" if self._image_source_state == "no_image"
                    else "image_identity_unconfirmed"
                )
                raise PlatformDownError("插图上传超时(没出现新的 CDN 图)")
            await asyncio.sleep(0.5)

    async def _image_source_category(self, frame: "Frame") -> str:
        """Classify editor image sources without recording any URL or body text."""
        state = await bk.eval_script(
            frame,
            None,
            default="probe_error",
            _func="""sel => {
              const root=document.querySelector(sel);
              if (!root) return 'editor_missing';
              const images=[...root.querySelectorAll('img')];
              if (!images.length) return 'no_image';
              const sources=images.map(im=>im.getAttribute('src')||
                im.getAttribute('data-original')||im.getAttribute('data-actual-src')||'');
              if (sources.some(s=>s.startsWith('//'))) return 'protocol_relative';
              if (sources.some(s=>s.startsWith('blob:'))) return 'blob_source';
              if (sources.some(s=>s.startsWith('data:'))) return 'data_source';
              if (sources.some(s=>s && !s.startsWith('http'))) return 'relative_source';
              if (sources.some(s=>s.startsWith('http'))) return 'http_only';
              return 'empty_source';
            }""",
            _arg=self._body_selector_for(frame),
            timeout=5.0,
        )
        return state if state in {
            "editor_missing", "no_image", "protocol_relative", "blob_source",
            "data_source", "relative_source", "http_only", "empty_source",
        } else "probe_error"

    async def _upload_inline_image_once(
        self, frame: "Frame", page: "Page", local_path: str, imgs_before: int,
    ) -> None:
        """单次上传:开菜单 → arm 文件框拦截 → 真实点「上传图片」→ 塞图 → 等新 <img>。"""
        # 1) 打开 eva3-dropdown 菜单并等「上传图片」可见。
        self._image_write_stage = "menu_open"
        if not await self._ensure_upload_menu_open(frame, 8.0):
            bk.mark_failure_substage("image_toolbar_missing")
            raise PlatformDownError("「上传图片」菜单未弹出(eva3-dropdown 没打开)")

        editor_origin = self._require_editor_origin(frame)
        # 2) arm 原生文件框拦截**紧邻**触发真实点击「上传图片」(isTrusted user-gesture 才弹原生文件框)。
        #    B站无持久 input[type=file],点击瞬时创建 input 即移除,故用 Playwright file chooser 拦截。
        self._image_write_stage = "file_chooser"
        try:
            async with page.expect_file_chooser(timeout=20000) as fc_info:
                # 3) 真实点击「上传图片」(避开「上传图片并添加水印」)。
                await self._click_shadow_upload(frame)
            chooser = await fc_info.value
        except PyBrowserError:
            raise
        except Exception as exc:  # noqa: BLE001 文件框未弹/超时
            raise PlatformDownError("开文件框/点上传失败", detail=str(exc)) from exc
        # 4) 拦截到文件框 → 直接塞图(无需真选文件)。
        self._image_write_stage = "file_dispatch"
        try:
            if not same_target(getattr(chooser, "page", page), page):
                raise PlatformDownError("B站文件选择器页面不匹配，已阻止上传")
            if hasattr(chooser, "element"):
                owner_frame = getattr(chooser.element, "owner_frame", None)
                if not callable(owner_frame):
                    raise PlatformDownError("B站文件选择器缺少所属 frame，已阻止上传")
                owner = await owner_frame()
                if not same_target(owner, frame) or not same_target(getattr(owner, "page", page), page):
                    raise PlatformDownError("B站文件选择器不属于当前编辑器 frame，已阻止上传")
                self._require_editor_origin(owner)
            if self._require_editor_origin(frame) != editor_origin:
                raise PlatformDownError("B站编辑器来源已变化，已阻止上传")
        except PlatformDownError:
            raise
        except Exception:
            raise PlatformDownError("B站文件选择器来源无法确认，已阻止上传") from None
        try:
            await chooser.set_files(local_path)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("文件框塞图失败", detail=str(exc)) from exc
        # 5) 轮询 ProseMirror 新增 <img>(= 上传完成,编辑器在光标处插入图)。
        self._image_write_stage = "editor_commit"
        if not await self._wait_img_count_grew(frame, imgs_before, 30.0):
            bk.mark_failure_substage("image_upload_timeout")
            raise PlatformDownError("插图上传超时(ProseMirror 未出现新图)")

    async def _ensure_upload_menu_open(self, frame: "Frame", timeout: float) -> bool:
        """打开 eva3-dropdown 直到「上传图片」可见或超时。先真实 hover 把指针落到按钮,再轮询合成 pointer 事件。"""
        try:
            host = frame.locator("eva3-toolbar-image").first
            await host.scroll_into_view_if_needed(timeout=3000)
            await host.hover(timeout=3000)
        except Exception:  # noqa: BLE001
            pass
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            await bk.eval_script(frame, None, default=None, _func=_OPEN_DROPDOWN_JS, _arg=None)
            if await bk.eval_script(frame, None, default=False, _func=_UPLOAD_ITEM_VISIBLE_JS, _arg=None):
                return True
            await asyncio.sleep(0.25)
        return False

    async def _click_shadow_upload(self, frame: "Frame") -> None:
        """真实点击 shadow dropdown 里「上传图片」菜单项(避开「上传图片并添加水印」)。
        Playwright CSS 自动穿透开放 shadow root;.click() 是 isTrusted 真实点击(user-gesture 弹文件框)。"""
        items = frame.locator("eva3-toolbar-image .item")
        try:
            n = await items.count()
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("取 eva3-toolbar-image .item 失败", detail=str(exc)) from exc
        for i in range(n):
            it = items.nth(i)
            try:
                txt = (await it.inner_text()).strip()
            except Exception:  # noqa: BLE001
                continue
            if txt == "上传图片":
                try:
                    await it.click(timeout=5000)
                except Exception as exc:  # noqa: BLE001
                    raise PlatformDownError("真实点击「上传图片」失败", detail=str(exc)) from exc
                return
        raise PlatformDownError("shadow 里没找到「上传图片」菜单项")

    async def _close_image_dropdown(self, frame: "Frame") -> None:
        await bk.eval_script(frame, None, default=None, _func=_CLOSE_DROPDOWN_JS, _arg=None)
        await asyncio.sleep(0.2)

    # ── 发布 + 抓链接 ─────────────────────────────────────────────────────────
    async def _has_publish_button(self, frame: "Frame", timeout: float) -> bool:
        """精确文案"发布"的按钮是否存在(dry-run 校验用;别用 startsWith 撞"发布设置")。"""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            if await bk.eval_script(frame, None, default=False, _func=_HAS_PUBLISH_JS, _arg=None):
                return True
            await asyncio.sleep(0.4)
        return False

    async def _click_publish_and_extract(
        self, page: "Page", frame: "Frame", article: Article, on_step: "OnStep | None" = None
    ) -> str:
        """点"发布"→ 自动过字符验证码 → 检测成功/被拒 → 抓 opus/read.cv 链接。

        只接受本次最终点击的正式接口回执或新成功消息；旧列表和旧链接不是收稿回执。
        """
        self._submission_receipt = None
        await self._dismiss_popups(page)
        before_url = page.url

        if on_step is None:
            raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
        for surface in (page, frame):
            marked = await bk.eval_script(
                surface, None, default=False, _func=_MARK_EXISTING_SUCCESS_UI_JS, _arg=None
            )
            if marked is not True:
                raise PlatformDownError("无法建立 B 站本次提交反馈基线，已阻止最终发布")
        watcher = self._watcher = _PublishWatcher()
        watcher.start(page)
        try:
            await on_step("提交 B 站专栏最终发布", SUBMIT_STATE_FINAL_STARTED)
            bk.note_final_publish_click(page)
            watcher.phase = "preview"
            watcher.started_ms = time.time() * 1000
            try:
                clicked = await bk.eval_script(
                    frame, None, default=False, _func=_CLICK_PUBLISH_JS, _arg=None
                )
            except Exception:
                clicked = False
            if clicked is True:
                bk.note_final_publish_click_completed(page)
            return await self._wait_for_publish_receipt(
                page, frame, before_url, on_step, click_uncertain=clicked is not True,
            )
        finally:
            watcher.stop(page)

    async def _api_receipt(self) -> str:
        url = await self._watcher.receipt()
        if url:
            self._submission_receipt = "publish_api_accepted"
        return url

    def _accept_scoped_success(self, observed: bool) -> bool:
        self._watcher.check_freshness()
        if not observed or self._watcher.request is not None:
            return False
        self._submission_receipt = "scoped_success_ui"
        return True

    async def _wait_for_publish_receipt(
        self, page: "Page", frame: "Frame", before_url: str, on_step: "OnStep",
        *, click_uncertain: bool,
    ) -> str:
        if not click_uncertain and self._watcher.response is None:
            await asyncio.sleep(1.5)
        # A completed automatic navigation may detach the editor frame before
        # the confirmation probe. Never probe that stale frame or click again.
        if not click_uncertain and self._watcher.request is None and not self._is_post_submit_content_list_route(
            page, before_url
        ):
            try:
                await self._click_confirmation_once(page, frame, on_step)
            except ContentRejectedError:
                raise
            except UnknownError:  # 确认是否送达不明，继续只读观察
                click_uncertain = True
        if url := await self._api_receipt():
            return url
        if self._submission_receipt == "scoped_success_ui" and self._watcher.request is None:
            return ""

        # 轮询发布结果(60s)。
        loop = asyncio.get_event_loop()
        deadline = loop.time() + self.publish_receipt_timeout_s
        captcha_tried = False
        list_route_seen = False
        while loop.time() < deadline:
            if url := await self._api_receipt():
                return url
            on_content_list = self._is_post_submit_content_list_route(page, before_url)
            list_route_seen = list_route_seen or on_content_list
            if await self._has_new_publish_error_ui(page, None if on_content_list else frame):
                if url := await self._api_receipt():
                    return url
                raise ContentRejectedError("B站本次发布后出现明确失败提示")
            # A submit can navigate before the fresh success toast is rendered.
            # Observe the destination page, but never reuse the detached editor
            # frame or infer acceptance from the management list itself.
            if self._accept_scoped_success(await self._has_new_success_ui(page, None if on_content_list else frame)):
                return ""
            # 被平台拒(频率/违规/不合规/缺字段)→ 不重试。
            if not on_content_list and self._watcher.request is None and await self._any_has_r(page, frame, "操作过于频繁|存在违规|内容不合规|包含敏感|发布失败|投稿失败|请勿频繁|标题不能为空|内容不能为空"):
                raise ContentRejectedError("平台拒绝发布(频率/违规/不合规/缺字段)")
            # 字符图片验证码(.bili-img-verify):ddddocr 自动过码;无/失败→ Captcha(人工)。
            surface = await self._captcha_surface(page, None if on_content_list else frame)
            if surface is not None:
                captcha_tried = True
                if self._get_ocr() is None:
                    # detail 带上具体原因(import/init/模型),便于从调试包/报错一眼判断是"该重建发布包"还是"缺 libgomp"。
                    raise CaptchaError(
                        "发布触发字符验证码但未配识别器(人工兜底)",
                        detail=self._ocr_reason or "ddddocr 不可用(原因未知)",
                    )
                if not await self._solve_char_captcha(surface):
                    raise CaptchaError("字符验证码自动识别多次失败(人工兜底)")
                continue  # 过码成功,继续轮询发布结果
            # 滑块/极验/gaia 非字符形态:绝不模拟拖拽,直接回落人工。
            slider_present = (
                await bk.eval_script(
                    page, None, default=False, _func=_SLIDER_ELEM_JS, _arg=None
                ) if on_content_list else await self._slider_captcha_present(page, frame)
            )
            if slider_present:
                raise CaptchaError("发布触发滑块/极验验证(非字符码,无法自动过),需人工介入")
            if on_content_list:
                # A management route/card may include drafts or historical posts.
                # Navigation alone cannot prove this submission was accepted.
                await asyncio.sleep(1.0)
                continue
            # 导航只说明页面离开编辑器，不是本次收稿回执。
            if self._watcher.request is None and self._url_left_editor(page, before_url):
                break
            await asyncio.sleep(1.0)
        if url := await self._api_receipt():
            return url
        _ = captcha_tried  # 与 Go 对齐保留(step 提示位);此处无 OnStep 回调
        if list_route_seen:
            _log.warning(
                "B站最终提交后列表收稿状态未确认",
                extra={"fields": {"strategy": "bilibili_post_submit_list_status_unverified"}},
            )
            raise UnknownError("B站最终提交后进入内容管理页，但无法区分已收稿与草稿；请人工核验，禁止自动重试")
        if click_uncertain:
            raise UnknownError("B站最终发布点击或确认结果不明，已等待本次页面反馈；禁止再次点击或自动重试")
        raise UnknownError("B站发布后未确认到本次提交的明确成功回执，请人工核验，禁止自动重试")

    async def _record_post_submit_unknown(self, page: "Page") -> dict[str, str]:
        watcher = self._watcher
        route = "unavailable"
        surface = "not_applicable" if page is not None else "unavailable"
        try:
            location = urlsplit(getattr(page, "url", ""))
            if location.netloc:
                route = "other"
            if location.scheme == "https" and location.netloc == "member.bilibili.com":
                path = location.path.rstrip("/")
                if path in {"/platform/upload/text/new-edit", "/platform/upload/text/new-article", "/york/read-editor"}:
                    route = "editor"
                elif path == urlsplit(self.content_url).path.rstrip("/"):
                    route = "content_list"
        except Exception:
            route = "probe_error"
        if route == "content_list":
            surface = await bk.eval_script(
                page, None, default="probe_error", _arg=None,
                _func="""() => {
                    if (document.readyState === 'loading') return 'loading';
                    return [...document.querySelectorAll('.opus-card-meta__title, [class*=card] h3')]
                        .some(el => el.getClientRects().length > 0)
                        ? 'candidate_cards_visible' : 'no_candidate_cards';
                }""",
            )
            if surface not in ("loading", "candidate_cards_visible", "no_candidate_cards"):
                surface = "probe_error"
        return {
            "postSubmitRequestState": watcher.request_state,
            "postSubmitBusinessState": watcher.business_state,
            "postSubmitRoute": route,
            "postSubmitListSurface": surface,
            "postSubmitPhase": watcher.phase,
            "postSubmitConfirmationState": watcher.confirmation,
            "postSubmitReceiptPostID": watcher.receipt_id,
        }

    async def _click_confirmation_once(
        self, page: "Page", frame: "Frame", on_step: "OnStep"
    ) -> bool:
        """Only continue from one explicit publish dialog if no receipt has arrived."""
        self._watcher.check_freshness()
        if await self._has_new_publish_error_ui(page, frame):
            raise ContentRejectedError("B站本次发布后出现明确失败提示")
        if self._accept_scoped_success(await self._has_new_success_ui(page, frame)):
            return False
        ready = []
        ambiguous = False
        for surface in (frame, page):
            state = await bk.eval_script(
                surface, None, default="none", _func=_HAS_CONFIRM_JS, _arg=None
            )
            if state == "ambiguous":
                ambiguous = True
            if state == "ready":
                ready.append(surface)
        if await self._has_new_publish_error_ui(page, frame):
            raise ContentRejectedError("B站本次发布后出现明确失败提示")
        if self._accept_scoped_success(await self._has_new_success_ui(page, frame)):
            return False
        if ambiguous or len(ready) > 1:
            bk.require_publish_confirmation()
        if ambiguous:
            self._watcher.confirmation = "ambiguous"
            raise UnknownError("B站发布确认面板内存在多个操作，禁止猜测点击")
        if len(ready) > 1:
            self._watcher.confirmation = "ambiguous"
            raise UnknownError("B站多个页面区域同时存在发布确认，禁止猜测点击")
        if not ready:
            self._watcher.confirmation = "not_seen"
            return False
        if self._watcher.request is not None:
            return False
        self._watcher.confirmation = "unique"
        surface = ready[0]
        await on_step("确认 B 站专栏最终发布", "final_submit_continuation")
        if await self._has_new_publish_error_ui(page, frame):
            raise ContentRejectedError("B站本次发布后出现明确失败提示")
        if self._accept_scoped_success(await self._has_new_success_ui(page, frame)):
            return False
        # Re-mark after the checkpoint because a SPA render can replace the node.
        state = await bk.eval_script(
            surface, None, default="none", _func=_HAS_CONFIRM_JS, _arg=None
        )
        if await self._has_new_publish_error_ui(page, frame):
            raise ContentRejectedError("B站本次发布后出现明确失败提示")
        if self._accept_scoped_success(await self._has_new_success_ui(page, frame)):
            return False
        if state != "ready":
            self._watcher.confirmation = "changed_after_checkpoint"
            raise UnknownError("B站发布确认面板已变化，禁止猜测点击")
        if self._watcher.request is not None:
            return False
        try:
            self._watcher.phase = "confirmation"
            self._watcher.confirmation = "click_unknown"
            bk.note_final_publish_click(page)
            clicked = await bk.eval_script(
                surface, None, default=False, _func=_CLICK_CONFIRM_JS, _arg=None
            )
        except Exception as exc:  # noqa: BLE001 点击是否送达不可证明，禁止扫描其他 surface
            raise UnknownError("B站二次确认点击结果无法确认，禁止再次点击") from exc
        if clicked == "success":
            self._watcher.confirmation = "unique"
            self._accept_scoped_success(True)
            return False
        if clicked is not True:
            raise UnknownError("B站二次确认点击结果无法确认，禁止再次点击")
        bk.note_final_publish_click_completed(page)
        self._watcher.confirmation = "clicked"
        return True

    async def _has_new_success_ui(self, page: "Page", frame: "Frame | None") -> bool:
        for surface in (page, frame):
            if surface is None:
                continue
            if await bk.eval_script(
                surface, None, default=False, _func=_NEW_SUCCESS_UI_JS, _arg=None
            ):
                return True
        return False

    def _url_left_editor(self, page: "Page", before_url: str) -> bool:
        u = page.url
        if not u or u == before_url:
            return False
        if "passport.bilibili.com" in u or "/login" in u:
            return False
        return "member.bilibili.com" in u and "new-edit" not in u and "new-article" not in u

    def _is_post_submit_content_list_route(self, page: "Page", before_url: str) -> bool:
        """Only an automatic editor-to-management navigation can be a receipt."""
        try:
            before, current, target = (urlsplit(value) for value in (
                before_url, getattr(page, "url", ""), self.content_url
            ))
        except (TypeError, ValueError):
            return False
        return (
            before.scheme == current.scheme == target.scheme == "https"
            and before.netloc == current.netloc == target.netloc
            and before.path != current.path
            and before.path.rstrip("/") in {
                "/platform/upload/text/new-edit", "/platform/upload/text/new-article"
            }
            and current.path.rstrip("/") == target.path.rstrip("/")
        )

    async def _has_new_publish_error_ui(self, page: "Page", frame: "Frame | None" = None) -> bool:
        surfaces = (page, frame) if frame is not None else (page, *getattr(page, "frames", ()))
        for surface in surfaces:
            if not same_target(surface, page):
                try:
                    route = urlsplit(surface.url)
                except (TypeError, ValueError, AttributeError):
                    continue
                if route.scheme != "https" or route.netloc != "member.bilibili.com":
                    continue
            if await bk.eval_script(
                surface, None, default=False, _func=_NEW_PUBLISH_ERROR_UI_JS, _arg=None
            ) is True:
                return True
        return False

    async def _find_read_cv_link(self, page: "Page", frame: "Frame") -> str:
        for pg in (frame, page):
            if pg is None:
                continue
            raw = await bk.eval_script(pg, None, default="", _func=_FIND_READ_CV_JS, _arg=None)
            if isinstance(raw, str) and raw:
                u = _article_url_from_tab_url(raw)
                if u:
                    return u
        return ""

    async def _any_has_r(self, page: "Page", frame: "Frame", pattern: str) -> bool:
        for pg in (page, frame):
            if pg is None:
                continue
            if await bk.eval_script(pg, None, default=False, _func=_BODY_REGEX_TEST_JS, _arg=pattern):
                return True
        return False

    async def _slider_captcha_present(self, page: "Page", frame: "Frame") -> bool:
        if await self._any_has_r(page, frame, "请按住滑块|拖动滑块|向右滑动|向右拖动|滑动验证|滑动完成验证|安全验证|请完成验证|完成下方验证|拖动下方滑块"):
            return True
        for pg in (page, frame):
            if pg is None:
                continue
            if await bk.eval_script(pg, None, default=False, _func=_SLIDER_ELEM_JS, _arg=None):
                return True
        return False

    async def _captcha_surface(self, page: "Page", frame: "Frame") -> "Page | Frame | None":
        """返回承载字符验证码弹窗(.bili-img-verify)的 surface:编辑器 frame 优先,其次顶层页。"""
        if frame is not None:
            if await bk.eval_script(frame, None, default=False, _func=_HAS_CAPTCHA_JS, _arg=None):
                return frame
        if await bk.eval_script(page, None, default=False, _func=_HAS_CAPTCHA_JS, _arg=None):
            return page
        return None

    # ── 字符验证码自动过码(ddddocr)──────────────────────────────────────────
    def _get_ocr(self):
        """懒加载 ddddocr 识别器(仅本平台触发字符验证码时局部 import,保顶层 import 安全)。"""
        if self._ocr is not None:
            return self._ocr
        try:
            import ddddocr  # noqa: PLC0415 局部 import,缺依赖时不拖垮模块加载
        except Exception as exc:  # noqa: BLE001
            # 缺依赖最常见于「冻结发布包没把 ddddocr/onnxruntime 收进 _internal」或「纯净生产机缺 libgomp.so.1」。
            self._ocr_reason = f"ddddocr/onnxruntime 未就绪(import 失败): {exc}"
            _log.warning("ddddocr 不可用,字符验证码无法自动过码", extra={"fields": {"err": str(exc)}})
            return None
        try:
            self._ocr = ddddocr.DdddOcr(show_ad=False)
        except Exception as exc:  # noqa: BLE001
            self._ocr_reason = f"ddddocr 初始化失败(模型/运行时缺失): {exc}"
            _log.warning("ddddocr 初始化失败", extra={"fields": {"err": str(exc)}})
            return None
        self._ocr_reason = ""
        return self._ocr

    def _recognize(self, data: bytes) -> str:
        ocr = self._get_ocr()
        if ocr is None:
            return ""
        try:
            code = ocr.classification(data)
        except Exception as exc:  # noqa: BLE001
            _log.debug("ddddocr 识别异常", extra={"fields": {"err": str(exc)}})
            return ""
        return code if isinstance(code, str) else ""

    async def _solve_char_captcha(self, surface) -> bool:
        """自动求解 B站发布弹的扭曲字符验证码:读 .bili-img-verify 图(data:base64)→ ddddocr →
        原生 setter 回填 input → 点 a.confirm → 弹窗消失即过;未过点「换一张」刷新重试,最多 6 次。"""
        for _attempt in range(6):
            if await bk.eval_script(surface, None, default=False, _func=_CAPTCHA_GONE_JS, _arg=None):
                return True
            src = await bk.eval_script(surface, None, default="", _func=_CAPTCHA_IMG_SRC_JS, _arg=None)
            if not isinstance(src, str) or not src:
                return False
            if not src.startswith("data:image"):
                await asyncio.sleep(0.5)  # 图还没渲染好,等一下再读
                continue
            comma = src.find(",")
            if comma < 0:
                return False
            try:
                data = base64.b64decode(src[comma + 1:])
            except Exception:  # noqa: BLE001
                return False
            if not data:
                return False
            code = self._recognize(data).strip()
            if not code:
                await self._refresh_captcha(surface)
                continue
            # 回填(原生 value setter + input/change)。
            await bk.eval_script(surface, None, default=None, _func=_CAPTCHA_FILL_JS, _arg=code)
            # 点"确定"(a.confirm)。
            await bk.eval_script(surface, None, default=None, _func=_CAPTCHA_CONFIRM_JS, _arg=None)
            await asyncio.sleep(2.5)
            if await bk.eval_script(surface, None, default=False, _func=_CAPTCHA_GONE_JS, _arg=None):
                return True
            await self._refresh_captcha(surface)  # 未过:换一张再来
        return False

    async def _refresh_captcha(self, surface) -> None:
        await bk.eval_script(surface, None, default=None, _func=_CAPTCHA_RESET_JS, _arg=None)
        await asyncio.sleep(1.3)

    # ── 管理页权威取链 ────────────────────────────────────────────────────────
    async def _extract_article_url(self, page: "Page", expect_title: str) -> str:
        """到图文管理页取最新一篇专栏文章公开链接。列表在 opus/management iframe;点标题新标签打开
        公开页 https://www.bilibili.com/opus/<id> → 捕获该标签 URL。

        expect_title 非空时作为**权威成功判定**:最新一篇标题必须 titleLooseMatch 才认是本次结果。
        """
        try:
            await page.goto(self.content_url, wait_until="commit", timeout=20000)
        except Exception:  # noqa: BLE001
            return ""
        try:
            await page.wait_for_load_state("load", timeout=20000)
        except Exception:  # noqa: BLE001
            pass
        await asyncio.sleep(3.0)

        loop = asyncio.get_event_loop()
        mfr: "Frame | None" = None
        deadline = loop.time() + 15.0
        while loop.time() < deadline and mfr is None:
            for fr in list(page.frames):
                if "opus/management" in (fr.url or ""):
                    mfr = fr
                    break
            if mfr is None:
                await asyncio.sleep(1.0)
        if mfr is None:
            return ""

        # 切到「专栏」子 tab(合成 click,免疫前台抢焦点)。
        await bk.eval_script(mfr, None, default=None, _func=_CLICK_COLUMN_TAB_JS, _arg=None)
        await asyncio.sleep(3.0)
        # 同名候选必须恰好一个；无命中或多命中均不冒认成功。
        selected = await bk.eval_script(
            mfr, None, default=None, _func=_MARK_UNIQUE_TITLE_JS, _arg=expect_title
        )
        if not isinstance(selected, dict) or selected.get("count") != 1:
            return ""
        title = selected.get("title")
        if not isinstance(title, str) or not _title_loose_match(title, expect_title):
            return ""
        direct = _article_url_from_tab_url(str(selected.get("href") or ""))
        if direct:
            return direct

        known_pages = {id(pg): (pg.url or "") for pg in list(page.context.pages)}
        loc = mfr.locator('[data-geo-art="1"]').first
        try:
            await loc.scroll_into_view_if_needed(timeout=4000)
        except Exception:  # noqa: BLE001
            pass
        try:
            await loc.click(timeout=4000)  # 点标题 → 新标签打开公开页
        except Exception:  # noqa: BLE001
            pass
        # 捕获新标签 URL,解析 opus/read.cv 链接。
        cap_deadline = loop.time() + 12.0
        while loop.time() < cap_deadline:
            for pg in list(page.context.pages):
                if id(pg) in known_pages and (pg.url or "") == known_pages[id(pg)]:
                    continue
                u = _article_url_from_tab_url(pg.url or "")
                if u:
                    return u
            await asyncio.sleep(0.5)
        return ""

# ── 纯逻辑辅助(单测覆盖,无浏览器依赖)──────────────────────────────────────


def _structure_counts(summary: bk.StructureSummary) -> dict[str, int]:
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


def _article_body_signature(article: Article) -> dict[str, str | int]:
    """按实际写入路径汇总整篇正文的最终文本、关键格式和独立图片数。"""
    md = bk.strip_leading_title(article.content or "")
    segments = _split_body_segments(md) or [(False, md)]
    result: dict[str, str | int] = {
        "text": "",
        "headings": 0,
        "bold": 0,
        "listItems": 0,
        "images": 0,
    }
    for is_image, value in segments:
        if is_image:
            result["images"] = int(result["images"]) + 1
            continue
        html = _HTML_IMG_TAG_RE.sub("", _render_markdown_to_html(value))
        signature = _html_format_signature(html)
        result["text"] = str(result["text"]) + str(signature["text"])
        for key in ("headings", "bold", "listItems"):
            result[key] = int(result[key]) + int(signature[key])
    return result


def _split_body_segments(md: str) -> list[tuple[bool, str]]:
    """把正文 markdown 按「独立图片行」切成有序段:连续文字合并成一个文字块(is_image=False),
    每个独立图片行单独成一个图片块(is_image=True,text=图片 URL)。对齐 Go splitBodySegments。"""
    segs: list[tuple[bool, str]] = []
    buf: list[str] = []

    def flush() -> None:
        if buf:
            segs.append((False, "\n".join(buf)))
            buf.clear()

    for line in (md or "").split("\n"):
        m = _STANDALONE_IMG_RE.match(line)
        if m:
            flush()
            segs.append((True, m.group(1)))
            continue
        buf.append(line)
    flush()
    return segs


def _resolve_inline_local(src: str, inline: dict[str, str]) -> str:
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
    for i, ch in enumerate(u):
        if ch in "?#":
            u = u[:i]
            break
    idx = u.rfind("/")
    if idx >= 0:
        u = u[idx + 1:]
    return u


def _title_loose_match(got: str, want: str) -> bool:
    """判断管理页最新一篇标题 got 是否就是本次发布的 want。对齐 Go titleLooseMatch。
    只认:① 去空白后完全相等;② 短的是长的前缀且长的多出尾巴全是省略号/点。
    **绝不双向 substring 互含**(否则前缀关系的旧文会被误当本文 → 把失败判成功 → 内容真丢失)。"""

    def norm(s: str) -> str:
        return "".join(c for c in s if c not in (" ", "\t", "\n", "\r", " ", "　"))

    g, w = norm(got), norm(want)
    if g == w:
        return True
    if len(g) < 6 or len(w) < 6:
        return False  # 极短标题只认完全相等
    shorter, longer = (g, w) if len(g) <= len(w) else (w, g)
    if longer.startswith(shorter):
        rest = longer[len(shorter):]
        if rest.strip("….·。•") == "":
            return True
    return False


def _article_url_from_tab_url(u: str) -> str:
    """从浏览器标签 URL 解析出文章公开链接(opus 新格式 / read/cv 老格式)。对齐 Go articleURLFromTabURL。"""
    u = u or ""
    for marker, prefix in (("/opus/", _OPUS_URL_PREFIX), ("/read/cv", _READ_URL_PREFIX)):
        i = u.find(marker)
        if i < 0:
            continue
        rest = u[i + len(marker):]
        j = 0
        while j < len(rest) and rest[j].isdigit():
            j += 1
        if j > 0:
            return prefix + rest[:j]
    return ""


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


def _summarize_mapped_body(
    html: str, uploaded_source_map: dict[str, str]
) -> bk.StructureSummary:
    """Use measured CDN-to-origin mappings for strict image-order validation."""
    summary = bk.summarize_html_structure(html)
    if not summary.image:
        return summary

    parser = _BodyImageSourceParser()
    try:
        parser.feed(html or "")
        parser.close()
    except Exception:  # noqa: BLE001 malformed readback must fail closed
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


# ── 轻量 markdown → HTML(替代 Go goldmark/GFM;输出干净 HTML 供 ProseMirror paste 解析)──

_MD_IMG_RE = re.compile(r"!\[([^\]]*)\]\(\s*([^)\s]+)[^)]*\)")
_MD_LINK_RE = re.compile(r"\[([^\]]+)\]\(\s*([^)\s]+)[^)]*\)")
_MD_BOLD_RE = re.compile(r"\*\*(.+?)\*\*")
_MD_BOLD2_RE = re.compile(r"__(.+?)__")
_MD_ITALIC_RE = re.compile(r"(?<![\*\w])\*(?!\s)(.+?)(?<!\s)\*(?![\*])")
_MD_CODE_RE = re.compile(r"`([^`]+)`")
_MD_HEADING_RE = re.compile(r"^(#{1,6})\s+(.*)$")
_MD_UL_RE = re.compile(r"^[-*+]\s+")
_MD_OL_RE = re.compile(r"^\d+[.)]\s+")
_MD_HR_RE = re.compile(r"^(?:\*\s*){3,}$|^(?:-\s*){3,}$|^(?:_\s*){3,}$")


class _HTMLFormatSignatureParser(HTMLParser):
    """提取即将粘贴的可见文本及 B站编辑器必须保留的结构。"""

    _BLOCK_TAGS = {
        "p", "div", "br", "blockquote", "pre", "h1", "h2", "h3", "h4", "h5", "h6", "li"
    }

    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.text_parts: list[str] = []
        self.headings = 0
        self.bold = 0
        self.list_items = 0

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        _ = attrs
        tag = tag.lower()
        if tag in self._BLOCK_TAGS:
            self.text_parts.append(" ")
        if re.fullmatch(r"h[1-6]", tag):
            self.headings += 1
        elif tag in {"strong", "b"}:
            self.bold += 1
        elif tag == "li":
            self.list_items += 1

    def handle_endtag(self, tag: str) -> None:
        if tag.lower() in self._BLOCK_TAGS:
            self.text_parts.append(" ")

    def handle_data(self, data: str) -> None:
        self.text_parts.append(data)


def _html_format_signature(html: str) -> dict[str, str | int]:
    parser = _HTMLFormatSignatureParser()
    parser.feed(html)
    parser.close()
    return {
        "text": re.sub(r"\s+", "", "".join(parser.text_parts)),
        "headings": parser.headings,
        "bold": parser.bold,
        "listItems": parser.list_items,
    }


def _esc(s: str) -> str:
    return s.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def _inline_md(s: str) -> str:
    """行内 markdown → HTML:先 HTML 转义(markdown 定界符非 HTML 特殊字符,不受影响),再替换
    图片/链接/行内代码/加粗/斜体。加粗先于斜体以免 * 冲突;图片先于链接(共享 [..](..) 语法)。"""
    s = _esc(s)
    s = _MD_IMG_RE.sub(lambda m: f'<img src="{m.group(2)}" alt="{m.group(1)}">', s)
    s = _MD_LINK_RE.sub(lambda m: f'<a href="{m.group(2)}">{m.group(1)}</a>', s)
    s = _MD_CODE_RE.sub(lambda m: f"<code>{m.group(1)}</code>", s)
    s = _MD_BOLD_RE.sub(lambda m: f"<strong>{m.group(1)}</strong>", s)
    s = _MD_BOLD2_RE.sub(lambda m: f"<strong>{m.group(1)}</strong>", s)
    s = _MD_ITALIC_RE.sub(lambda m: f"<em>{m.group(1)}</em>", s)
    return s


def _render_markdown_to_html(md: str) -> str:
    """把(GFM 子集)markdown 渲染成干净 HTML(h1-6/p/strong/em/ul/ol/blockquote/pre/code/a/img/hr)。

    对齐 Go browserkit.RenderMarkdownToHTML 的**目的**(绝不让 ## / ** / ![]() 字面漏进富文本);
    实现为轻量解析器(无 goldmark 依赖),表格/删除线/嵌套列表等高级语法可能与 goldmark 略有差异。
    空串或全空白返回空串。
    """
    if not md or not md.strip():
        return ""
    lines = md.replace("\r\n", "\n").replace("\r", "\n").split("\n")
    out: list[str] = []
    para: list[str] = []
    n = len(lines)
    i = 0

    def flush_para() -> None:
        if para:
            text = " ".join(x.strip() for x in para).strip()
            if text:
                out.append("<p>" + _inline_md(text) + "</p>")
            para.clear()

    while i < n:
        raw = lines[i]
        stripped = raw.strip()
        if stripped == "":
            flush_para()
            i += 1
            continue
        # 围栏代码块。
        if stripped.startswith("```"):
            flush_para()
            i += 1
            code: list[str] = []
            while i < n and not lines[i].strip().startswith("```"):
                code.append(lines[i])
                i += 1
            i += 1  # 跳过结尾 ```
            out.append("<pre><code>" + _esc("\n".join(code)) + "</code></pre>")
            continue
        # 标题。
        mh = _MD_HEADING_RE.match(stripped)
        if mh:
            flush_para()
            lvl = len(mh.group(1))
            out.append(f"<h{lvl}>" + _inline_md(mh.group(2).strip()) + f"</h{lvl}>")
            i += 1
            continue
        # 分隔线。
        if _MD_HR_RE.match(stripped):
            flush_para()
            out.append("<hr>")
            i += 1
            continue
        # 引用。
        if stripped.startswith(">"):
            flush_para()
            quote: list[str] = []
            while i < n and lines[i].strip().startswith(">"):
                quote.append(re.sub(r"^\s*>\s?", "", lines[i]))
                i += 1
            out.append("<blockquote><p>" + _inline_md(" ".join(q.strip() for q in quote).strip()) + "</p></blockquote>")
            continue
        # 无序列表。
        if _MD_UL_RE.match(stripped):
            flush_para()
            items: list[str] = []
            while i < n and _MD_UL_RE.match(lines[i].strip()):
                items.append(_MD_UL_RE.sub("", lines[i].strip()))
                i += 1
            out.append("<ul>" + "".join("<li>" + _inline_md(it) + "</li>" for it in items) + "</ul>")
            continue
        # 有序列表。
        if _MD_OL_RE.match(stripped):
            flush_para()
            oitems: list[str] = []
            while i < n and _MD_OL_RE.match(lines[i].strip()):
                oitems.append(_MD_OL_RE.sub("", lines[i].strip()))
                i += 1
            out.append("<ol>" + "".join("<li>" + _inline_md(it) + "</li>" for it in oitems) + "</ol>")
            continue
        # 普通段落行。
        para.append(raw)
        i += 1
    flush_para()
    return "".join(out)


def _new() -> BilibiliPublisher:
    return BilibiliPublisher()


# 模块底部自注册(被 registry.autodiscover() import 时触发)。
registry.register(CODE, _new)
