"""CSDN(mp.csdn.net)自媒体浏览器发文 publisher(逐字节移植自 Go
internal/domain/platform/csdn/publisher.go)。

编辑器形态(Go 头注释 / 2026-05~06 真站实测搬运):
  - 标题:`<textarea id="txtTitle">`,长度 5~100 字。
  - 正文:CKEditor 4 —— `<iframe class="cke_wysiwyg_frame">` 里
    `<body class="cke_editable" contenteditable="true">`;灌正文走 CKEditor 官方
    API `CKEDITOR.instances[k].setData(html)`(挂在**父页面** window 上,不是 iframe 内),
    setData 失败兜底直接写 iframe body.innerHTML + 派发 input/change。
  - 标签:**必填(至少 1 个)**。先点「添加文章标签」(button.tag__btn-tag,**必须真实点击**)
    触发,出来 `input[placeholder*="标签"]`,逐个 focus + 清空 + 输入 + Enter 添加。
  - 摘要:可选 `textarea[placeholder*="摘要"]`(注意隐藏的旧 #txtSammary 同类名,靠 placeholder
    + 用命中的可见元素自身求值区分);不填会自动取正文前 256 字。
  - 发布:右上橙色按钮 `<button><span>发布博客</span></button>`;点后可能直接发,也可能弹二次
    确认(确认发布/立即发布/确定发布),成功后跳到
    `https://blog.csdn.net/<user>/article/details/<id>`。新号首篇一律先进审核。

命门(对齐 Go + MEMORY):CKEditor4 setData;auth cookie 判登录(被踢 passport 即失效,非 URL/DOM);
标签须真实点击触发输入框;插图丢图智能重试(合成 paste 喂 CKEditor,3s 内无新 img = 没接住→重试);
发布判定三套(URL 跳 article/details / 成功文案 / 当前页直链)。

与 Go 的不可避免差异:
  - Go 复用 server 包 browserkit.RenderMarkdownToHTML(goldmark GFM)+ render/inlinestyle.Apply
    (golang.org/x/net/html parser)。pybrowser 侧这两者尚未在 browserkit 落地、且 requirements.txt
    无 markdown 依赖,故在本文件内自带**零依赖**实现:`_render_markdown_to_html`(纯 Python 渲染,
    覆盖标题/加粗/斜体/行内代码/链接/图片/列表/引用/代码块/分隔线/GFM 表格,保证 ## / ** / ![]()
    字面绝不漏进富文本)与 `_apply_inline_style`(stdlib html.parser 建轻量树后按 Go DefaultProfile
    注入行内样式,失败原样返回,import 安全)。常见正文渲染等价;goldmark 的少数 GFM 边角
    (自动 heading id、嵌套列表、删除线/任务列表等)未逐一覆盖,详见交付说明。

注:cookies 已由 api/publish 在 context 级注入,本 publisher **不重复注入** cookie/指纹,直接驱动页面。
"""

from __future__ import annotations

import asyncio
import base64
import html as _htmlmod
import json
import re
from collections.abc import Awaitable, Callable
from datetime import datetime, timezone
from html.parser import HTMLParser
from pathlib import PurePath
from typing import TYPE_CHECKING, Any
from urllib.parse import urlsplit

from ..errors import (
    AccountBannedError,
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
from ..schemas import Account, Article, PublishOpts, PublishResult
from ..portal_markdown import render_publish_body_html
from ..publish_evidence import stable_post_id_from_url
from . import browserkit as bk
from . import formkit as fk
from . import registry
from .base import OnStep, Publisher, desktop_editor_prepared
from .healthcheck import check_authenticated_shell

if TYPE_CHECKING:
    from playwright.async_api import Frame, Locator, Page

_log = get_logger("publishers.csdn")

CODE = "csdn"

# 默认线上 URL(测试可通过实例字段覆盖指向本地假编辑器)。
_DEFAULT_EDITOR_URL = "https://mp.csdn.net/mp_blog/creation/editor"
_DEFAULT_HOME_URL = "https://mp.csdn.net/"
_DEFAULT_MANAGE_URL = "https://mp.csdn.net/mp_blog/manage/article"
# 文章公开链接根:blog.csdn.net/<user>/article/details/<id>。
_ARTICLE_URL_BASE = "https://blog.csdn.net"
# 登录失效时会被重定向到这个域。
_LOGIN_HOST = "passport.csdn.net"

# 标题/正文长度约束 + 标签上限 + 摘要上限(同 Go)。
_TITLE_MIN_LEN = 5
_TITLE_MAX_LEN = 100
_CONTENT_MIN_LEN = 50
_MAX_TAGS = 5
_SUMMARY_MAX_LEN = 256
_AMBIGUOUS_CLICK_OBSERVATION_S = 90.0

# 标签必填,调用方没给关键词时的兜底(同 Go defaultTags / 旧 csdn.py _DEFAULT_TAGS)。
_DEFAULT_TAGS = ("AI", "经验分享")

_TITLE_SELECTOR = "#txtTitle"
_BODY_IFRAME_SELECTOR = "iframe.cke_wysiwyg_frame"
_BODY_DEDICATED_SELECTORS = ("body.cke_editable", "body")
_BODY_MARKER = "data-geo-csdn-body"
_SUMMARY_SELECTOR = 'textarea[placeholder*="摘要"]'
_TAG_INPUT_SELECTOR = '[data-geo-csdn-tag-input="1"]'

# Read-only CKEditor selection: CSDN can mount more than one editor instance.
# The visible body iframe, rather than instance enumeration order, identifies
# the article body. This script never writes page state or returns diagnostics
# containing article text.
_DESKTOP_CKEDITOR_MODEL_JS = """() => {
    const iframe = document.querySelector('iframe.cke_wysiwyg_frame');
    if (!iframe || !iframe.contentDocument) {
        return {state: 'frame_unavailable', instances: 0, matched: 0, html: null};
    }
    const instances = [];
    const seen = new Set();
    for (const scope of [window, iframe.contentWindow]) {
        try {
            for (const editor of Object.values(scope?.CKEDITOR?.instances || {})) {
                if (typeof editor?.getData === 'function' && !seen.has(editor)) {
                    seen.add(editor);
                    instances.push(editor);
                }
            }
        } catch { /* an inaccessible scope cannot prove the body model */ }
    }
    const matched = instances.filter(e => {
        try { return e.editable?.().$?.ownerDocument === iframe?.contentDocument; }
        catch { return false; }
    });
    if (matched.length !== 1) {
        return {
            state: !instances.length ? 'missing' : matched.length ? 'ambiguous' : 'unmatched',
            instances: instances.length, matched: matched.length, html: null,
        };
    }
    try {
        const html = matched[0].getData();
        return {
            state: typeof html === 'string' ? 'ok' : 'nonstring',
            instances: instances.length, matched: 1,
            html: typeof html === 'string' ? html : null,
        };
    } catch {
        return {state: 'read_error', instances: instances.length, matched: 1, html: null};
    }
}"""

# captcha / 封号命中关键词(URL/正文文案),仿 Go。
_CAPTCHA_URL_HINTS = ("captcha", "verify", "safecheck")
_CAPTCHA_TEXT_HINTS = (
    "安全验证", "请完成验证", "请按住滑块", "拖动滑块", "向右滑动", "异常登录", "环境异常",
)
_BAN_TEXT_HINTS = (
    "账号已封禁", "账号被封", "账号已被封禁", "暂停使用", "账号异常", "申诉解封",
    "禁止登录", "账号已被冻结",
)

# 正文 <img> 抽取 / src 提取(同 Go htmlImgTagRE / imgSrcRE;src 仅认双引号,与渲染器输出一致)。
_HTML_IMG_TAG_RE = re.compile(r"(?i)<img\b[^>]*>")
_IMG_SRC_RE = re.compile(r'(?i)\bsrc\s*=\s*"([^"]*)"')
# article/details/<id>(同 Go articleIDRE)。
_ARTICLE_ID_RE = re.compile(r"article/details/(\d+)")

# 标题原生 value setter:focus + 原型 value setter + 派发 input/change(免疫共享浏览器抢焦点)。
_TITLE_SETTER_JS = """(args) => {
    const sel = args[0], val = args[1];
    const el = document.querySelector(sel);
    if (!el) return false;
    el.focus();
    const proto = Object.getPrototypeOf(el);
    const desc = Object.getOwnPropertyDescriptor(proto, 'value');
    if (desc && desc.set) { desc.set.call(el, val); } else { el.value = val; }
    el.dispatchEvent(new Event('input', {bubbles: true}));
    el.dispatchEvent(new Event('change', {bubbles: true}));
    return true;
}"""

_READ_TITLE_JS = (
    "() => { const el = document.querySelector('#txtTitle'); return el ? (el.value || '') : ''; }"
)

# 在命中的可见摘要框元素自身(this)上原位写值(避免 querySelector 抓到隐藏 #txtSammary)。
_SUMMARY_SETTER_JS = """(el, val) => {
    el.focus();
    const proto = Object.getPrototypeOf(el);
    const desc = Object.getOwnPropertyDescriptor(proto, 'value');
    if (desc && desc.set) { desc.set.call(el, val); } else { el.value = val; }
    el.dispatchEvent(new Event('input', {bubbles: true}));
    el.dispatchEvent(new Event('change', {bubbles: true}));
    return true;
}"""

# 关掉编辑器新手引导 / 活动浮层(吞点击的高 z 遮罩)。best-effort。
_DISMISS_OVERLAYS_JS = r"""() => {
    document.querySelectorAll('button,[class*="btn"],[role="button"]').forEach(el => {
        const t = (el.textContent || '').trim();
        if (t==='我知道了'||t==='知道了'||t==='跳过'||t==='不再提示'||t==='完成'||t==='知道啦'||t==='下次再说') {
            try { el.click(); } catch(e){}
        }
    });
    document.querySelectorAll('[class*="guide-mask"],[class*="driver-overlay"],[class*="newbie"],[class*="novice"],[class*="tour"]').forEach(el => {
        try { el.remove(); } catch(e){}
    });
    document.querySelectorAll('div,svg,section').forEach(el => {
        try {
            const cs = getComputedStyle(el);
            const z = parseInt(cs.zIndex)||0;
            const r = el.getBoundingClientRect();
            const cls = String(el.className);
            if (z >= 1000 && (cs.position==='fixed'||cs.position==='absolute') && r.width>500 && r.height>500
                && /mask|overlay|tour|guide|novice/i.test(cls)) {
                el.style.display='none'; el.style.pointerEvents='none';
            }
        } catch(e){}
    });
    return true;
}"""

# CKEditor 合成 paste 上传内嵌图相关 JS(逐字搬 Go)。
_MARK_SEEN_JS = "() => { document.querySelectorAll('img').forEach(im=>im.setAttribute('data-geo-seen','1')); return true; }"
_PASTE_JS = """(args) => {
    const b64 = args[0], mime = args[1], name = args[2];
    const arr = Uint8Array.from(atob(b64), c => c.charCodeAt(0));
    const file = new File([arr], name, {type: mime});
    const dt = new DataTransfer();
    dt.items.add(file);
    const evt = new ClipboardEvent('paste', {clipboardData: dt, bubbles: true, cancelable: true});
    try { Object.defineProperty(evt, 'clipboardData', {value: dt}); } catch(e) {}
    const body = document.body;
    body.focus();
    body.dispatchEvent(evt);
    return true;
}"""
# 读新 img 的 csdnimg.cn URL:优先 data-cke-saved-src(CKEditor 存真 URL 处),回退 src。
_READ_NEW_IMG_JS = r"""() => {
    const im=[...document.querySelectorAll('img:not([data-geo-seen])')].find(x=>/csdnimg\.cn/i.test((x.getAttribute('data-cke-saved-src')||'')+' '+(x.getAttribute('src')||x.src||'')));
    if(!im) return '';
    return im.getAttribute('data-cke-saved-src')||im.getAttribute('src')||im.src||'';
}"""
_MARK_ONE_SEEN_JS = r"""() => { const im=[...document.querySelectorAll('img:not([data-geo-seen])')].find(x=>/csdnimg\.cn/i.test((x.getAttribute('data-cke-saved-src')||'')+' '+(x.getAttribute('src')||x.src||''))); if(im) im.setAttribute('data-geo-seen','1'); }"""
_ANY_NEW_IMG_JS = "() => document.querySelectorAll('img:not([data-geo-seen])').length > 0"

# 父页面 CKEditor setData。
_SET_DATA_JS = """(html) => {
    if (!window.CKEDITOR || !window.CKEDITOR.instances) return false;
    const keys = Object.keys(window.CKEDITOR.instances);
    if (keys.length === 0) return false;
    try { window.CKEDITOR.instances[keys[0]].setData(html); return true; } catch(e) { return false; }
}"""
# 兜底:直接写 iframe body。
_SET_BODY_HTML_JS = """(args) => {
    const body = document.querySelector(args[0]);
    if (!body) return false;
    body.innerHTML = args[1];
    body.dispatchEvent(new Event('input', {bubbles:true}));
    body.dispatchEvent(new Event('change', {bubbles:true}));
    return true;
}"""

# CKEditor 模型写入。调用后返回 false 也可能已经修改编辑器，不再补写 iframe。
_SET_MODEL_HTML_JS = """(html) => {
    if (!window.CKEDITOR || !window.CKEDITOR.instances) return false;
    const keys = Object.keys(window.CKEDITOR.instances);
    if (keys.length === 0) return false;
    try {
        const editor = window.CKEDITOR.instances[keys[0]];
        const editable = editor.editable && editor.editable();
        if (!editable || !editable.setHtml) return false;
        editable.setHtml(html);
        editor.fire('change');
        return true;
    } catch(e) { return false; }
}"""

_INSERT_BODY_HTML_JS = """(args) => {
    const body = document.querySelector(args[0]);
    if (!body) return false;
    body.focus();
    const range = document.createRange();
    range.selectNodeContents(body);
    range.deleteContents();
    const selection = window.getSelection();
    selection.removeAllRanges();
    selection.addRange(range);
    let ok = false;
    try { ok = document.execCommand('insertHTML', false, args[1]) === true; } catch(e) {}
    if (!ok) return false;
    body.dispatchEvent(new InputEvent('input', {bubbles:true, inputType:'insertHTML'}));
    body.dispatchEvent(new Event('change', {bubbles:true}));
    return true;
}"""

# CSDN 会同时保留隐藏的旧标签 input，且新 input 的 id 每次打开都可能变化。只标记当前
# 真正可见、可聚焦、可输入的 combobox/input，后续 Playwright 操作始终使用稳定的 data 属性。
_MARK_EDITABLE_TAG_INPUT_JS = r"""() => {
    document.querySelectorAll('[data-geo-csdn-tag-input="1"]')
        .forEach(el => el.removeAttribute('data-geo-csdn-tag-input'));
    const candidates = [...document.querySelectorAll('input,[role="combobox"]')].filter(el => {
        if (!(el instanceof HTMLInputElement)) return false;
        const hint = [el.placeholder, el.getAttribute('aria-label'), el.getAttribute('role'), el.className]
            .filter(Boolean).join(' ');
        if (!/标签|tag/i.test(hint)) return false;
        if (el.disabled || el.readOnly || el.type === 'hidden') return false;
        const cs = getComputedStyle(el);
        const r = el.getBoundingClientRect();
        if (cs.display === 'none' || cs.visibility === 'hidden' || cs.pointerEvents === 'none') return false;
        if (!el.isConnected || el.getClientRects().length === 0 || r.width < 2 || r.height < 2) return false;
        return true;
    });
    const target = candidates.find(el => el.getAttribute('role') === 'combobox') || candidates[0];
    if (!target) return false;
    target.setAttribute('data-geo-csdn-tag-input', '1');
    return true;
}"""

# 找右上「发布博客」按钮(优先 span 文案精确匹配,避开顶部含「发布博客」字样的标题/toast)。
_FIND_PUBLISH_JS = """() => {
    const btns=[...document.querySelectorAll('button')];
    let b=btns.find(x=>{const s=x.querySelector('span'); return s && s.textContent.trim()==='发布博客' && x.offsetParent!==null;});
    if(!b) b=btns.find(x=>x.textContent.trim()==='发布博客' && x.offsetParent!==null);
    if(!b) return false;
    b.setAttribute('data-geo-publish','1');
    return true;
}"""

# 当前页是否有 article/details 直链(成功页「查看文章」)→ 规范成绝对 URL。
_ARTICLE_HREF_ON_PAGE_JS = r"""() => {
    const a=[...document.querySelectorAll('a[href]')].find(x=>/article\/details\/\d+/.test(x.href||''));
    return a ? a.href : '';
}"""

# 内容管理页按标题 hint 定位刚发文章卡片再取链接(回落列表首条)。
_EXTRACT_FROM_MANAGE_JS = r"""(hint) => {
    const norm = s => (s || '').replace(/\s+/g, '');
    const re = /\/article\/details\/\d+/;
    const rowOf = a => { let c=a; for(let i=0;i<8&&c&&c.parentElement;i++){ if((c.textContent||'').length>120) break; c=c.parentElement; } return c||a; };
    const links = [...document.querySelectorAll('a[href]')].filter(a => re.test(a.href||''));
    if (!links.length) return '';
    const title = norm(hint);
    if (!title) return '';
    const matches = links.filter(a => {
        const row = rowOf(a);
        return row && norm(row.textContent).includes(title);
    });
    const unique = [...new Map(matches.map(a => [a.href, a])).values()];
    return unique.length === 1 ? unique[0].href : '';
}"""

# 仅在可见文本匹配到唯一最内层按钮时打标。
_CLICK_BY_TEXTS_JS = r"""(arg) => {
    const texts = Array.isArray(arg) ? arg : arg.texts;
    const dialogOnly = !Array.isArray(arg) && arg.dialogOnly === true;
    document.querySelectorAll('[data-geo-click="1"]').forEach(e => e.removeAttribute('data-geo-click'));
    let root = document;
    if (dialogOnly) {
        const dialogs = [...document.querySelectorAll('[role="dialog"],[class*="modal"],[class*="Modal"],[class*="dialog"],[class*="Dialog"],[class*="drawer"]')]
            .filter(e => e.offsetParent !== null && e.getBoundingClientRect().width > 0)
            .filter(e => [...e.querySelectorAll('button,[role="button"]')]
                .some(b => texts.includes((b.textContent || '').trim())));
        const leaves = dialogs.filter(e => !dialogs.some(o => o !== e && e.contains(o)));
        if (leaves.length !== 1) return '';
        root = leaves[0];
    }
    const all=[...root.querySelectorAll('button,[role="button"],a,span,div')];
    const matches=all.filter(b=>{
        if(b.offsetParent===null) return false;
        if(b.disabled||/\bdisabled\b/i.test(String(b.className))) return false;
        const t=(b.textContent||'').trim();
        return t && t.length<=12 && texts.some(x=>dialogOnly ? t===x : t.startsWith(x));
    });
    const leaves=matches.filter(b=>!matches.some(o=>o!==b && b.contains(o)));
    if(leaves.length!==1) return '';
    const target=leaves[0];
    target.setAttribute('data-geo-click','1');
    return (target.textContent||'').trim();
}"""

# 发布超时只记录固定枚举，不读取正文或输出页面文案。
_PUBLISH_STUCK_HINT_JS = r"""() => {
    const dialogs = [...document.querySelectorAll('[role="dialog"],[class*="modal"],[class*="Modal"],[class*="dialog"],[class*="Dialog"],[class*="drawer"]')]
        .filter(e => e.offsetParent !== null && e.getBoundingClientRect().width > 0);
    const leaves = dialogs.filter(e => !dialogs.some(o => o !== e && e.contains(o)));
    const state = leaves.length === 0 ? 'none' : leaves.length === 1 ? 'one' : 'multiple';
    if (leaves.length !== 1) return 'dialog_' + state;
    const confirms = [...leaves[0].querySelectorAll('button,[role="button"]')]
        .filter(e => e.offsetParent !== null && ['发布','确认','确定','确认发布','立即发布','确定发布'].includes((e.textContent || '').trim()));
    return 'dialog_one_confirm_' + (confirms.length === 0 ? 'none' : confirms.length === 1 ? 'one' : 'multiple');
}"""

# 整页正文文本是否命中任一正则(等价 Go page.HasR("*", re) 的快速版:对 body.innerText 做正则)。
_BODY_MATCH_JS = """(p) => { try { const re = new RegExp(p); const t = (document.body && document.body.innerText) || ''; return re.test(t); } catch(e) { return false; } }"""


def _now_iso() -> str:
    return datetime.now(timezone.utc).isoformat()


class CsdnPublisher(Publisher):
    """CSDN 适配器。"""

    code = CODE

    async def classify_post_submit_navigation(
        self, page: "Page", article: Article
    ) -> str | None:
        # The historical manage page mixes statuses; only a loaded direct
        # article destination can establish a navigation receipt today.
        return await bk.classify_loaded_article_page(page, article.title or "", CODE)

    def __init__(self) -> None:
        # 默认线上;测试覆盖成本地假编辑器服务地址。
        self.editor_url = _DEFAULT_EDITOR_URL
        self.home_url = _DEFAULT_HOME_URL
        self.manage_url = _DEFAULT_MANAGE_URL
        self._body_write_result: bk.BodyWriteResult | None = None

    # ── 保活检测 ────────────────────────────────────────────────────────────
    async def check_health(self, page: "Page", account: Account) -> bool:
        return await check_authenticated_shell(
            page, url=self.home_url, platform_name="CSDN",
            auth_cookie_names=("UserToken", "UserName", "UserNick", "p-uid"),
            login_url_markers=(_LOGIN_HOST, "/login"),
            login_texts=("扫码登录", "密码登录", "请先登录"),
            shell_selectors=("a[href*='/mp_blog/manage/article']", "[class*='user-info']", "[class*='userInfo']"),
            shell_texts=(),
            challenge_texts=("安全验证", "拖动滑块", "人机验证"),
        )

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
                f"CSDN 标题长度 {n} 不在 [{_TITLE_MIN_LEN},{_TITLE_MAX_LEN}]"
            )
        body_len = len((article.content or "").strip())
        if body_len < _CONTENT_MIN_LEN:
            raise ContentRejectedError(f"CSDN 正文长度 {body_len} < {_CONTENT_MIN_LEN}")
        tags = _resolve_tags(article.keywords or [])

        # 1) 打开编辑器(cookie 已由 api/publish 注入,不重复注入)。
        if not desktop_editor_prepared(page):
            try:
                await page.goto(self.editor_url, wait_until="commit", timeout=30000)
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError("打开编辑器失败", detail=str(exc)) from exc
            # CSDN 编辑器是 SPA,导航后常再做客户端重定向;容忍 load 报错,真正"加载好"
            # 以标题框出现为准(见 _fill_title)。
            try:
                await page.wait_for_load_state("load", timeout=25000)
            except Exception:  # noqa: BLE001
                pass
        await self._dismiss_overlays(page, desktop_execution=opts.desktop_execution)

        # 2) 登录态/风控自检:被踢登录页 / 验证码 / 封号 立即按对应错误码中止。
        await self._guard_login_captcha_ban(page)

        # 3) 标题(textarea#txtTitle)。
        await self._fill_title(page, title, desktop_execution=opts.desktop_execution)

        # 4) 正文 + 内嵌图(CKEditor iframe)。
        await self._fill_body(page, article, desktop_execution=opts.desktop_execution)

        # 4b) 摘要(可选;不填会自动取正文前 256 字)。best-effort,不阻断发布。
        summary = (article.summary or "").strip()
        if summary:
            await self._fill_summary(page, summary, desktop_execution=opts.desktop_execution)

        # 5) 标签(必填)。
        await self._fill_tags(page, tags, desktop_execution=opts.desktop_execution)

        # 6) 发布并抓链接。dry-run 到此为止:只验证发布按钮还在,不真发。
        if opts.dry_run:
            btn = await self._find_publish_button(
                page, 15.0, desktop_execution=opts.desktop_execution
            )
            if btn is None:
                raise PlatformDownError("dry-run 未找到「发布博客」按钮")
            return PublishResult(platform_post_id="dry-run")

        url = await self._click_publish_and_extract(
            page, title, on_step, desktop_execution=opts.desktop_execution
        )
        # CSDN 新发文章一律先进「审核中」:此 article/details/<id> 链接审核通过前只有**登录 CSDN 的
        # 作者本人**能看,审核通过后才完全公开。返回该一链(作者登录可看 + 审核后公开)。
        if not url:
            return PublishResult(submission_receipt="publish_api_accepted", published_at=_now_iso())
        return PublishResult(
            url=url,
            platform_post_id=stable_post_id_from_url("csdn", url),
            published_at=_now_iso(),
        )

    # ── 自检 ────────────────────────────────────────────────────────────────
    async def _dismiss_overlays(
        self, page: "Page", *, desktop_execution: bool = False
    ) -> None:
        if desktop_execution:
            # A real click may dismiss a tour. Never hide/remove DOM nodes in
            # the desktop session: that can conceal an actionable challenge.
            for label in ("我知道了", "知道了", "跳过", "不再提示", "完成", "知道啦", "下次再说"):
                button = page.get_by_role("button", name=label, exact=True)
                try:
                    if await button.count() == 1 and await button.is_visible():
                        await button.click(timeout=2000)
                except Exception:  # noqa: BLE001 - best-effort tour dismissal
                    pass
            return
        await bk.eval_script(page, None, default=None, _func=_DISMISS_OVERLAYS_JS, _arg=None)

    async def _guard_login_captcha_ban(self, page: "Page") -> None:
        """编辑器打开后自检:被踢登录页→LoginRequired;验证码→Captcha(绝不模拟拖拽);封号→AccountBanned。"""
        url = await bk.eval_script(page, "location.href", default="") or ""
        if _LOGIN_HOST in url:
            raise LoginRequiredError("被重定向到 passport,cookie 已失效")
        low_url = url.lower()
        for h in _CAPTCHA_URL_HINTS:
            if h in low_url:
                raise CaptchaError(f"URL 命中验证码特征 {h!r}")
        body = await bk.eval_script(
            page,
            "() => (document.body && document.body.innerText || '').slice(0, 5000)",
            default="",
        ) or ""
        for h in _CAPTCHA_TEXT_HINTS:
            if h in body:
                raise CaptchaError(f"页面出现验证码文案 {h!r},需人工处理")
        for h in _BAN_TEXT_HINTS:
            if h in body:
                raise AccountBannedError(f"页面出现封号文案 {h!r}")

    # ── 标题 ────────────────────────────────────────────────────────────────
    async def _fill_title(
        self, page: "Page", title: str, *, desktop_execution: bool = False
    ) -> None:
        try:
            await bk.wait_visible(page, "css", _TITLE_SELECTOR, "", 30.0)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError(
                f"标题框 {_TITLE_SELECTOR} 未出现", detail=str(exc)
            ) from exc
        if desktop_execution:
            await page.locator(_TITLE_SELECTOR).fill(title, timeout=5000)
        else:
            ok = await bk.eval_script(
                page, None, default=False, _func=_TITLE_SETTER_JS, _arg=[_TITLE_SELECTOR, title]
            )
            if not ok:
                raise UnknownError("注入标题失败(标题框消失?)")
        got = (await self._read_title(page)).strip()
        if got != title:
            raise UnknownError(f"标题填入校验失败 got={got!r}")

    async def _read_title(self, page: "Page") -> str:
        v = await bk.eval_script(page, None, default="", _func=_READ_TITLE_JS, _arg=None)
        return v if isinstance(v, str) else ""

    # ── 正文 ────────────────────────────────────────────────────────────────
    async def _fill_body(
        self, page: "Page", article: Article, *, desktop_execution: bool = False
    ) -> None:
        if desktop_execution:
            await self._fill_body_desktop(page, article)
            return
        # Publisher 实例可能被复用；不能沿用上次正文写入结果。
        self._body_write_result = None
        active: dict[str, fk.DetectedEditor | None] = {
            "editor": await self._resolve_body_editor(page, timeout=20.0)
        }
        if active["editor"] is None:
            raise PlatformDownError("CKEditor 正文编辑器未出现或不安全")

        # ① 去掉正文开头一级标题(标题已单独填) → ② 渲染干净 HTML(绝不漏 markdown 字面)。
        md = bk.strip_leading_title(article.content or "")
        if not md.strip():
            raise FormatRepairExhaustedError("CSDN 正文为空，无法执行格式修复")

        # Image paste has an external side effect. Resolve every image once
        # before the strategy loop so a failed clear cannot upload it again.
        editor = active["editor"]
        if editor is None:
            raise PlatformDownError("CKEditor 正文编辑器已失效")
        prepared_html = await self._upload_and_rewrite_images(
            editor.root,
            await render_publish_body_html(page, md),
            article.inline_images or {},
        )
        prepared_html = _apply_inline_style(prepared_html)

        def render(source: str) -> str:
            if source != md:
                raise ValueError("authoritative body source changed")
            return prepared_html


        async def clear() -> None:
            await bk.eval_script(page, None, default=False, _func=_SET_DATA_JS, _arg="")
            await asyncio.sleep(0.2)

        async def official_set_data(html: str) -> bool:
            return bool(
                await bk.eval_script(
                    page, None, default=False, _func=_SET_DATA_JS, _arg=html
                )
            )

        async def iframe_model_html(html: str) -> bool:
            return bool(
                await bk.eval_script(page, None, default=False, _func=_SET_MODEL_HTML_JS, _arg=html)
            )

        async def iframe_body_html(html: str) -> bool:
            editor = active["editor"]
            if editor is None:
                return False
            return bool(
                await _frame_eval(
                    editor.root, _SET_BODY_HTML_JS, [editor.selector, html]
                )
            )

        async def insert_html(html: str) -> bool:
            editor = active["editor"]
            if editor is None:
                return False
            return bool(
                await _frame_eval(
                    editor.root, _INSERT_BODY_HTML_JS, [editor.selector, html]
                )
            )

        # Pick the available editor mechanism before the first write. A write
        # returning false may already have changed the editor, so the shared
        # executor deliberately does not retry another mechanism afterward.
        ckeditor_available = bool(await bk.eval_script(
            page, None, default=False,
            _func="() => Boolean(window.CKEDITOR && window.CKEDITOR.instances && Object.values(window.CKEDITOR.instances).some(e => typeof e.setData === 'function'))",
            _arg=None,
        ))
        model_available = bool(await bk.eval_script(
            page, None, default=False,
            _func="() => Boolean(window.CKEDITOR && window.CKEDITOR.instances && Object.values(window.CKEDITOR.instances).some(e => { const editable = e.editable && e.editable(); return editable && typeof editable.setHtml === 'function'; }))",
            _arg=None,
        ))
        official_path = bk.BodyWriteStrategy("ckeditor_set_data", render, clear, official_set_data)
        model_path = bk.BodyWriteStrategy("iframe_model_html", render, clear, iframe_model_html)
        iframe_path = bk.BodyWriteStrategy("iframe_body_html", render, clear, iframe_body_html)
        insert_path = bk.BodyWriteStrategy("insert_html", render, clear, insert_html)
        if ckeditor_available:
            strategies = (official_path, model_path if model_available else iframe_path, insert_path)
        elif model_available:
            strategies = (model_path, iframe_path, insert_path)
        else:
            strategies = (iframe_path, insert_path)
        result = await bk.execute_body_write_repair(
            authoritative_source=md,
            capability="rich",
            strategies=strategies,
        )
        if not result.dispatched:
            raise FormatRepairExhaustedError(
                "CSDN 正文写入未确认，已在最终提交前中止",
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

    async def _fill_body_desktop(self, page: "Page", article: Article) -> None:
        """Use Chromium's real paste path into CKEditor, then read its model."""
        self._body_write_result = None
        md = bk.strip_leading_title(article.content or "")
        if not md.strip():
            raise FormatRepairExhaustedError("CSDN 正文为空")
        html = _apply_inline_style(await render_publish_body_html(page, md))
        if _HTML_IMG_TAG_RE.search(html):
            # The legacy image path dispatches a synthetic ClipboardEvent.
            # Never use it for desktop tasks until a native file upload exists.
            raise FormatRepairExhaustedError("CSDN 桌面正文含图片，缺少真实浏览器上传路径")
        body = page.frame_locator(_BODY_IFRAME_SELECTOR).locator("body.cke_editable")
        if await body.count() != 1 or not await body.is_visible():
            raise PlatformDownError("CSDN CKEditor 正文编辑器未唯一出现")
        # A visible CKEditor iframe does not prove its article model is readable.
        # Check before any keypress so an unavailable model leaves no edited
        # draft behind. The fixed state/counts contain no title or body text.
        initial_state: dict[str, Any] | None = None
        for _ in range(5):
            initial_state = await bk.eval_script(
                page, None, default=None,
                _func=_DESKTOP_CKEDITOR_MODEL_JS, _arg=None,
            )
            if isinstance(initial_state, dict) and initial_state.get("state") == "ok":
                break
            await asyncio.sleep(0.25)
        else:
            state = initial_state if isinstance(initial_state, dict) else {}
            # CSDN currently exposes a CKEditor-shaped iframe without a
            # CKEDITOR registry. Only that exact missing-instance shape may
            # use the native DOM + draft-receipt path below. Ambiguous or
            # unreadable models still stop before a keypress.
            if state.get("state") != "missing" or state.get("instances") != 0:
                raise FormatRepairExhaustedError(
                    f"CSDN 正文模型不可用（{state.get('state', 'unreadable')}），未修改草稿",
                    format_validation={
                        "failure_stage": "model_preflight",
                        "model_state": state.get("state", "unreadable"),
                        "instance_count": state.get("instances", -1),
                        "matched_count": state.get("matched", -1),
                    },
                )
            if await body.get_attribute("contenteditable") != "true":
                raise FormatRepairExhaustedError(
                    "CSDN 正文框不可编辑，未修改草稿",
                    format_validation={"failure_stage": "body_not_editable"},
                )
        model_available = isinstance(initial_state, dict) and initial_state.get("state") == "ok"
        await body.click(timeout=5000)
        await body.press("ControlOrMeta+a")
        await body.press("Backspace")
        # CKEditor updates its model asynchronously after a real keypress.
        # Read the instance bound to the visible iframe, not an arbitrary
        # sibling editor (for example the summary editor). Never press delete
        # a second time: a failed clear is an ambiguous write.
        if model_available:
            empty_state: dict[str, Any] | None = None
            for _ in range(9):
                empty_state = await bk.eval_script(
                    page, None, default=None,
                    _func=_DESKTOP_CKEDITOR_MODEL_JS,
                    _arg=None,
                )
                if (
                    isinstance(empty_state, dict)
                    and empty_state.get("state") == "ok"
                    and isinstance(empty_state.get("html"), str)
                    and not bk.summarize_html_structure(empty_state["html"]).text_length
                ):
                    break
                await asyncio.sleep(0.25)
            else:
                state = empty_state if isinstance(empty_state, dict) else {}
                failure = (
                    "model_unavailable" if state.get("state") != "ok"
                    else "model_text_remaining"
                )
                raise FormatRepairExhaustedError(
                    f"CSDN 正文未能通过真实按键清空（{failure}）",
                    format_validation={
                        "failure_stage": failure,
                        "model_state": state.get("state", "unreadable"),
                        "instance_count": state.get("instances", -1),
                        "matched_count": state.get("matched", -1),
                    },
                )
        elif bk.summarize_html_structure(await body.inner_html()).text_length:
            raise FormatRepairExhaustedError(
                "CSDN 正文未能通过真实按键清空（dom_text_remaining）",
                format_validation={"failure_stage": "dom_text_remaining"},
            )

        async def native_paste() -> None:
            await page.context.grant_permissions(
                ["clipboard-write"], origin="https://mp.csdn.net"
            )
            try:
                wrote = await page.evaluate(
                    "async (html) => { const plain=new DOMParser().parseFromString(html,'text/html').body.textContent||''; await navigator.clipboard.write([new ClipboardItem({'text/html': new Blob([html], {type:'text/html'}), 'text/plain': new Blob([plain], {type:'text/plain'})})]); return true; }",
                    html,
                )
                if not wrote:
                    raise FormatRepairExhaustedError("CSDN 剪贴板写入失败")
                await body.click(timeout=5000)
                await body.press("ControlOrMeta+v")
            finally:
                cleared = await page.evaluate(
                    "async () => { await navigator.clipboard.writeText(''); return true; }"
                )
                if not cleared:
                    raise FormatRepairExhaustedError("CSDN 剪贴板清理失败")

        draft_accepted = False
        if model_available:
            await native_paste()
        else:
            anchor = _draft_body_anchor(html)
            if len(anchor) < 16:
                raise FormatRepairExhaustedError("CSDN 正文缺少可核验的草稿片段")
            try:
                async with page.expect_response(
                    lambda response: _is_matching_draft_save_request(
                        response.request, article.title or "", anchor
                    ),
                    timeout=20000,
                ) as draft_info:
                    await native_paste()
                    await page.locator(_TITLE_SELECTOR).click(timeout=5000)
                draft_response = await draft_info.value
                draft_code, _ = _parse_save_result(await draft_response.text())
                draft_accepted = draft_response.status == 200 and draft_code == 200
            except Exception as exc:  # noqa: BLE001 - no receipt means no submit
                if isinstance(exc, FormatRepairExhaustedError):
                    raise
                raise FormatRepairExhaustedError(
                    "CSDN 本次草稿保存回执未确认",
                    format_validation={"failure_stage": "draft_receipt_missing"},
                ) from exc
            if not draft_accepted:
                raise FormatRepairExhaustedError(
                    "CSDN 本次草稿保存未获平台成功回执",
                    format_validation={"failure_stage": "draft_receipt_rejected"},
                )
        await asyncio.sleep(0.5)
        if model_available:
            actual_state = await bk.eval_script(
                page, None, default=None,
                _func=_DESKTOP_CKEDITOR_MODEL_JS,
                _arg=None,
            )
            actual_html = actual_state.get("html") if isinstance(actual_state, dict) else None
        else:
            actual_html = await body.inner_html()
        if not isinstance(actual_html, str):
            raise FormatRepairExhaustedError("CSDN 无法读取编辑器模型")
        expected = bk.summarize_html_structure(html)
        actual = bk.summarize_html_structure(actual_html)
        preserved = bk.format_structure_preserved(expected, actual, "rich")
        self._body_write_result = bk.BodyWriteResult(
            strategy="trusted_html_paste_draft_receipt" if draft_accepted else "trusted_html_paste",
            expected_structure=expected, actual_structure=actual,
            format_preserved=preserved, dispatched=True,
            reason=("draft_api_accepted" if draft_accepted else "editor_model_verified")
            if preserved else "editor_model_mismatch",
        )
        if not preserved:
            raise FormatRepairExhaustedError("CSDN 粘贴后编辑器模型与原文不符")

    async def _resolve_body_editor(
        self, page: "Page", timeout: float
    ) -> fk.DetectedEditor | None:
        """Prefer CSDN's official CKEditor iframe, then a safe child-frame editor."""
        dedicated_frame = None
        try:
            iframe_el = await page.wait_for_selector(
                _BODY_IFRAME_SELECTOR, timeout=int(timeout * 1000)
            )
            if iframe_el is not None:
                dedicated_frame = await iframe_el.content_frame()
        except Exception:  # noqa: BLE001 detector fallback remains available
            pass

        if dedicated_frame is not None:
            editor = await fk.resolve_body_editor(
                page,
                _BODY_DEDICATED_SELECTORS,
                timeout=0,
                marker=_BODY_MARKER,
            )
            if editor is not None and editor.root is dedicated_frame:
                return editor

        editor = await fk.resolve_body_editor(
            page, (), timeout=timeout, marker=_BODY_MARKER
        )
        if editor is None or editor.frame_scope != "iframe":
            return None
        if editor.kind not in {"ckeditor", "iframe_contenteditable"}:
            return None
        return editor

    async def _resolve_body_frame(self, page: "Page", timeout: float) -> "Frame":
        """Compatibility shim for focused callers; new code retains selector too."""
        editor = await self._resolve_body_editor(page, timeout)
        if editor is None:
            raise PlatformDownError("CKEditor 正文编辑器未出现或不安全")
        return editor.root


    async def _upload_and_rewrite_images(
        self, frame: "Frame", html: str, inline: dict[str, str]
    ) -> str:
        """上传每张正文图片；缺少本地文件或上传回执时停止发文。"""

        async def _repl(m: re.Match) -> str:
            tag = m.group(0)
            sm = _IMG_SRC_RE.search(tag)
            if not sm or not sm.group(1):
                raise PlatformDownError("CSDN 正文图片缺少地址")
            local = _resolve_inline_local(sm.group(1), inline)
            if not local:
                raise PlatformDownError("CSDN 正文图片缺少可上传的本地文件")
            cdn = await self._upload_inline_image(frame, local)
            if not cdn:
                raise PlatformDownError("CSDN 正文图片上传结果不确定，已停止发文")
            return '<img src="' + _escape_html(cdn) + '" />'

        return await _async_sub(_HTML_IMG_TAG_RE, _repl, html)

    async def _upload_inline_image(self, frame: "Frame", local_path: str) -> str:
        """合成 ClipboardEvent('paste') 喂 CKEditor contenteditable body,让 CSDN 自己把图 POST
        到图床,再读回新 <img> 的 csdnimg.cn 公网 URL(优先 data-cke-saved-src)。

        命门(对齐 Go 真站实测):
          - 每张图片只派发一次 paste。即使没有看到 widget，事件也可能已送达，不能再次上传。
          - 不删捕获到的 img(删 widget DOM 会被模型回灌弄乱),改**标记 seen**;反正最终
            setData 会用干净 HTML 整体重灌正文。
        """
        try:
            with open(local_path, "rb") as f:
                data = f.read()
        except OSError as exc:
            _log.debug("CSDN 正文图片读取失败", extra={"fields": {"error_type": type(exc).__name__}})
            return ""
        b64 = base64.b64encode(data).decode("ascii")
        mime = _mime_from_ext(local_path)
        name = PurePath(local_path).name

        if not await _frame_eval(frame, _MARK_SEEN_JS, None):
            return ""

        loop = asyncio.get_running_loop()
        if await _frame_eval(frame, _PASTE_JS, [b64, mime, name]) is None:
            return ""
        up_deadline = loop.time() + 25.0
        while loop.time() < up_deadline:
            u = await _frame_eval(frame, _READ_NEW_IMG_JS, None)
            if isinstance(u, str) and u:
                # 标记 seen(不删 DOM,避免动 CKEditor widget),后续 setData 整体重灌。
                await _frame_eval(frame, _MARK_ONE_SEEN_JS, None)
                return u
            await asyncio.sleep(0.5)
        _log.debug("CSDN 正文图片未返回图床地址")
        return ""

    async def _set_ckeditor_body(
        self, page: "Page", editor: fk.DetectedEditor, html: str
    ) -> None:
        """CKEditor 官方 setData 一次性灌入(挂在父页面 window);失败兜底直接写 iframe body.innerHTML。"""
        ok = await bk.eval_script(page, None, default=False, _func=_SET_DATA_JS, _arg=html)
        if ok:
            return
        res = await _frame_eval(
            editor.root, _SET_BODY_HTML_JS, [editor.selector, html]
        )
        if res is None:
            raise UnknownError("灌正文 HTML(setData 与兜底均失败)")



    # ── 摘要 ────────────────────────────────────────────────────────────────
    async def _fill_summary(
        self, page: "Page", summary: str, *, desktop_execution: bool = False
    ) -> None:
        """填文章摘要(可选)。摘要超 256 字截断;找不到/填不进都不阻断发布。"""
        if len(summary) > _SUMMARY_MAX_LEN:
            summary = summary[:_SUMMARY_MAX_LEN]
        try:
            loc = await bk.wait_visible(page, "css", _SUMMARY_SELECTOR, "", 5.0)
        except Exception:  # noqa: BLE001
            return
        try:
            if desktop_execution:
                await loc.fill(summary, timeout=5000)
            else:
                await loc.evaluate(_SUMMARY_SETTER_JS, summary)
        except Exception as exc:  # noqa: BLE001 best-effort,不阻断
            _log.debug("填摘要失败", extra={"fields": {"err": str(exc)}})

    # ── 标签(必填)────────────────────────────────────────────────────────
    async def _fill_tags(
        self, page: "Page", tags: list[str], *, desktop_execution: bool = False
    ) -> None:
        if not tags:
            raise ContentRejectedError("CSDN 标签必填但解析为空")
        # 滚到底,让表单/标签区进入视口(否则点击可能被 viewport 截断)。
        if not desktop_execution:
            await bk.eval_script(
                page, None, default=None,
                _func="() => { window.scrollTo(0, document.body.scrollHeight); return true; }",
                _arg=None,
            )
            await asyncio.sleep(0.4)

        # 页面会保留隐藏旧 input，不能用宽泛 locator.first。先标记当前可见且可输入
        # 的节点，找不到才真实点击“添加文章标签”展开。
        finder = (
            self._find_editable_tag_input_desktop
            if desktop_execution else self._find_editable_tag_input
        )
        loc = await finder(page, 2.0)
        if loc is None:
            await self._reveal_tag_input(page, desktop_execution=desktop_execution)
            loc = await finder(page, 10.0)
        if loc is None:
            raise PlatformDownError("标签输入框未出现或当前不可输入")

        for t in tags:
            # Enter 后 React 可能重建并换 id，每个标签都重新解析当前节点。
            current = await finder(page, 2.0)
            if current is not None:
                loc = current
            if desktop_execution:
                await loc.click(timeout=3000)
            else:
                try:
                    await loc.focus()
                except Exception:  # noqa: BLE001 受控父节点可能拦 focus,JS 兜底聚焦
                    await bk.eval_script(
                        page, None, default=None,
                        _func="(sel) => { const el=document.querySelector(sel); if(el) el.focus(); }",
                        _arg=_TAG_INPUT_SELECTOR,
                    )
            try:
                await loc.fill("")        # 清掉残留(等价 SelectAllText 后覆盖)
                await loc.fill(t)         # 真实输入(派发 input,受控框可识别)
            except Exception as exc:  # noqa: BLE001
                raise UnknownError(f"输入标签 {t!r}: {exc}") from exc
            await asyncio.sleep(0.3)
            try:
                await loc.press("Enter")  # 回车提交该标签
            except Exception as exc:  # noqa: BLE001
                raise UnknownError(f"提交标签 {t!r}: {exc}") from exc
            await asyncio.sleep(0.5)

    async def _find_editable_tag_input_desktop(
        self, page: "Page", timeout: float
    ) -> "Locator | None":
        """Locate the live tag field without adding marker attributes."""
        deadline = asyncio.get_running_loop().time() + timeout
        while asyncio.get_running_loop().time() < deadline:
            for candidate in await page.locator('input,[role="combobox"]').all():
                try:
                    if not (await candidate.is_visible() and await candidate.is_editable()):
                        continue
                    hints = " ".join(str(await candidate.get_attribute(attr) or "") for attr in (
                        "placeholder", "aria-label", "role", "class",
                    ))
                    if re.search(r"标签|tag", hints, re.I):
                        return candidate
                except Exception:  # noqa: BLE001 React may replace a candidate
                    continue
            await asyncio.sleep(0.2)
        return None

    async def _find_editable_tag_input(self, page: "Page", timeout: float) -> "Locator | None":
        loop = asyncio.get_running_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            marked = await bk.eval_script(
                page, None, default=False, _func=_MARK_EDITABLE_TAG_INPUT_JS, _arg=None
            )
            if marked:
                loc = page.locator(_TAG_INPUT_SELECTOR)
                if await loc.count() > 0:
                    candidate = loc.first
                    try:
                        if await candidate.is_visible() and await candidate.is_editable():
                            return candidate
                    except Exception:  # noqa: BLE001 DOM 在 locator 解析后被 React 替换
                        pass
            await asyncio.sleep(0.2)
        return None

    async def _reveal_tag_input(
        self, page: "Page", *, desktop_execution: bool = False
    ) -> None:
        """点开标签输入框。真站实测:触发是 button.tag__btn-tag,**必须真实点击**才会显出输入框
        —— 点外层容器 div 或合成 .click() 都不生效。类名漂移时回退按文案点「添加文章标签」。"""
        try:
            btn = page.locator("button.tag__btn-tag").first
            if await btn.count() > 0:
                try:
                    await btn.scroll_into_view_if_needed(timeout=5000)
                except Exception:  # noqa: BLE001
                    pass
                await btn.click(timeout=5000)
                return
        except Exception:  # noqa: BLE001
            pass
        await self._click_by_texts(
            page, 6.0, ["添加文章标签", "添加标签"],
            desktop_execution=desktop_execution,
        )

    # ── 发布 ────────────────────────────────────────────────────────────────
    async def _find_publish_button(
        self, page: "Page", timeout: float, *, desktop_execution: bool = False
    ) -> "Locator | None":
        """找右上「发布博客」按钮,命中后打标 data-geo-publish 并返回 Locator。"""
        loop = asyncio.get_running_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            if desktop_execution:
                loc = page.get_by_role("button", name="发布博客", exact=True)
                if await loc.count() == 1 and await loc.is_visible():
                    return loc
                await asyncio.sleep(0.4)
                continue
            ok = await bk.eval_script(page, None, default=False, _func=_FIND_PUBLISH_JS, _arg=None)
            if ok:
                loc = page.locator('[data-geo-publish="1"]')
                if await loc.count() > 0:
                    return loc.first
            await asyncio.sleep(0.4)
        return None

    async def _click_publish_and_extract(
        self, page: "Page", title_hint: str, on_step: "OnStep | None" = None,
        *, desktop_execution: bool = False,
    ) -> str:
        """点「发布博客」→ 处理二次确认 → 检测成功/被拒 → 抓原文链接。"""
        btn = await self._find_publish_button(
            page, 15.0, desktop_execution=desktop_execution
        )
        if btn is None:
            raise PlatformDownError("发布按钮未出现")
        await self._dismiss_overlays(page, desktop_execution=desktop_execution)

        # Playwright's trial click checks visibility, stability and overlays
        # without dispatching a click.  Do this before the durable final-submit
        # checkpoint: a blocked button has not started a platform submission.
        # After the checkpoint we still make exactly one real click and treat
        # any delivery error as uncertain, never as permission to click again.
        try:
            await btn.click(timeout=5000, trial=True)
        except Exception as exc:  # noqa: BLE001 - no final click was dispatched
            await self._guard_login_captcha_ban(page)
            raise PlatformDownError("CSDN 发布按钮不可操作，已在最终提交前中止") from exc

        final_click_armed = False
        publish_request_seen = asyncio.Event()

        async def observe_uncertain_click(stage: str) -> str:
            # The checkpoint is durable, and the click may already be in flight.
            # Only the request-object-bound saveArticle listener may settle it.
            _log.warning(
                "CSDN 最终点击结果不明",
                extra={"fields": {"platform": CODE, "strategy": stage}},
            )
            try:
                await asyncio.wait_for(
                    asyncio.shield(save_task), timeout=_AMBIGUOUS_CLICK_OBSERVATION_S
                )
            except Exception:  # noqa: BLE001 timeout/response unavailable stays unknown
                pass
            err = _save_error_if_any(save_task)
            if err is not None:
                raise err
            if _save_succeeded(save_task):
                return ""  # explicit business receipt; no post-submit navigation
            label = (
                "csdn_api_response_unrecognized" if save_task.done()
                else "csdn_api_response_timeout"
            )
            _log.warning(
                "CSDN 提交回执未确认",
                extra={"fields": {"platform": CODE, "strategy": label}},
            )
            raise UnknownError("CSDN 最终点击后未取得本次业务回执，请人工核验，禁止自动重试") from None

        if on_step is None:
            raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
        await on_step("提交 CSDN 最终发布", "final_submit_started")
        # manual_final may wait for a person indefinitely. Subscribe only
        # after that wait and the durable checkpoint, while still registering
        # before the one actual click. Old editors use status=0/2; Markdown
        # editors use pubStatus=publish/draft on the same saveArticle endpoint.
        save_task = asyncio.ensure_future(
            _wait_final_publish_save_response(
                page, lambda: final_click_armed, 120.0, publish_request_seen.set
            )
        )
        try:
            await asyncio.sleep(0.3)  # 让 page.on 监听就绪再点发布
            # 最终提交只允许一种、一次点击路径。不能先合成 click 再以
            # locator.click 兜底：bk.eval_script 会把“事件已派发、随后页面跳转导致
            # execution context destroyed”吞成 false，兜底会发生第二次提交。
            # 如果本次点击抛错，由已持久化的 checkpoint 把结果收敛为 unknown。
            try:
                final_click_armed = True
                bk.note_final_publish_click(page)
                await btn.click(timeout=5000)
                bk.note_final_publish_click_completed(page)
            except Exception:  # noqa: BLE001 checkpoint means delivery is ambiguous
                return await observe_uncertain_click("csdn_primary_click_exception")

            # 点发布后可能弹二次确认;只在确实找到确认控件并即将点击时发 continuation。
            # 不点裸「确定」避免误命中。
            await asyncio.sleep(1.5)
            # saveArticle may have accepted (or rejected) the first click already.
            # Never continue a completed final request into another submit click.
            confirmation_clicked = False
            if not (save_task.done() or publish_request_seen.is_set()):
                try:
                    confirmation_clicked = await self._click_by_texts(
                        page,
                        5.0,
                        ["确认发布", "立即发布", "确定发布"],
                        before_click=lambda: on_step(
                            "确认 CSDN 最终发布", "final_submit_continuation"
                        ),
                        stop_if=lambda: save_task.done() or publish_request_seen.is_set(),
                        final_confirmation=True,
                        desktop_execution=desktop_execution,
                    )
                    if not confirmation_clicked and not (save_task.done() or publish_request_seen.is_set()):
                        # A short "发布" label is safe only inside one visible
                        # confirmation dialog, after the initial publish click.
                        confirmation_clicked = await self._click_by_texts(
                            page,
                            8.0,
                            ["确认发布", "立即发布", "确定发布", "发布"],
                            before_click=lambda: on_step(
                                "确认 CSDN 最终发布", "final_submit_continuation"
                            ),
                            stop_if=lambda: save_task.done() or publish_request_seen.is_set(),
                            dialog_only=True,
                            final_confirmation=True,
                            desktop_execution=desktop_execution,
                        )
                except Exception:  # noqa: BLE001 - page/confirmation may have navigated after dispatch
                    return await observe_uncertain_click("csdn_confirmation_click_exception")
            if confirmation_clicked:
                await on_step("CSDN 确认阶段结束", "final_submit_continuation_end")

            # 在同页被动观察本次发布请求；不补点、不用旧列表判断成功。
            loop = asyncio.get_running_loop()
            deadline = loop.time() + 90.0
            while loop.time() < deadline:
                # ⭐最先看 saveArticle 权威结果(比轮询 DOM 文案可靠、且几秒内即达):非 200 → 据 msg
                #    精确分诊并回传原话;200 → 保存成功,交给下面 URL 跳转/直链判定抓文章链接。
                err = _save_error_if_any(save_task)
                if err is not None:
                    raise err

                # saveArticle code=200 是权威成功回执。有回执后即使暂时拿不到
                # 公开链接，也不能将记录降成可重试失败。
                if _save_succeeded(save_task):
                    try:
                        return await self._grab_article_url(page, title_hint)
                    except Exception:  # noqa: BLE001 - accepted receipt does not require a link
                        return ""

                # 验证码冒出来(绝不模拟)。附账号「微信扫码」二次验证双保险(万一网络监听漏了、toast 尚在)。
                try:
                    captcha = await self._body_matches(
                        page, "安全验证|请完成验证|拖动滑块|微信扫码|请使用已绑定"
                    )
                except Exception:  # noqa: BLE001 - retain listener after page context changes
                    return await observe_uncertain_click("csdn_post_click_probe_exception")
                if captcha:
                    raise CaptchaError("发布前后需人机/身份验证,需人工处理")
                # 被平台拒(风控/限流/必填缺失)。
                try:
                    banned = await self._body_matches(page, "账号异常|账号违规|存在风险")
                except Exception:  # noqa: BLE001 - retain listener after page context changes
                    return await observe_uncertain_click("csdn_post_click_probe_exception")
                if banned:
                    raise AccountBannedError("CSDN 风控拦截")
                try:
                    limited = await self._body_matches(page, "操作过于频繁|请稍后再试")
                except Exception:  # noqa: BLE001 - retain listener after page context changes
                    return await observe_uncertain_click("csdn_post_click_probe_exception")
                if limited:
                    raise RateLimitError("CSDN 操作过于频繁(限流)")
                try:
                    rejected = await self._body_matches(
                        page, "标签不能为空|标题不能为空|正文不能为空|内容不能为空"
                    )
                except Exception:  # noqa: BLE001 - retain listener after page context changes
                    return await observe_uncertain_click("csdn_post_click_probe_exception")
                if rejected:
                    raise ContentRejectedError("CSDN 必填项缺失(标题/正文/标签)")

                # 导航、旧页面链接和全局成功文案不能替代本次 saveArticle 业务回执。
                await asyncio.sleep(1.0)

            # 超时兜底前再看一眼 saveArticle(响应可能在最后一轮之后才到)。
            err = _save_error_if_any(save_task)
            if err is not None:
                raise err
            if _save_succeeded(save_task):
                try:
                    return await self._grab_article_url(page, title_hint)
                except Exception:  # noqa: BLE001 - accepted receipt does not require a link
                    return ""
            try:
                hint = await self._publish_stuck_hint(page)
            except Exception:  # noqa: BLE001 - page may be gone after submit
                hint = ""
            raise UnknownError(
                "点发布后未取得本次 saveArticle 业务成功回执，"
                "发布结果未知，禁止自动重试"
                + hint
            )
        finally:
            # 收割 saveArticle 监听任务:未完成则取消并 await,避免 pending 任务告警 / 监听泄漏。
            if not save_task.done():
                save_task.cancel()
            try:
                await save_task
            except asyncio.CancelledError:
                pass
            except Exception:  # noqa: BLE001 wait_response 超时等,监听已在其内部 finally 摘除
                pass

    async def _body_matches(self, page: "Page", pattern: str) -> bool:
        return bool(await bk.eval_script(page, None, default=False, _func=_BODY_MATCH_JS, _arg=pattern))

    async def _article_href_on_page(self, page: "Page") -> str:
        """只在**当前页**找 article/details 直链(不导航),规范成绝对 URL;无则空。"""
        h = await bk.eval_script(page, None, default="", _func=_ARTICLE_HREF_ON_PAGE_JS, _arg=None)
        return _resolve_article_href(h if isinstance(h, str) else "")

    async def _grab_article_url(self, page: "Page", title_hint: str) -> str:
        """只读取本次成功页/导航直链；绝不查询历史管理列表。"""
        del title_hint
        # Do not inspect arbitrary links in the editor DOM: they may point to
        # historical posts.  Only the browser's post-submit navigation is
        # causally bound to this attempt when the response omitted an ID.
        current = await bk.eval_script(page, "location.href", default="") or ""
        return _resolve_article_href(current if isinstance(current, str) else "")

    async def _extract_article_url(self, page: "Page", title_hint: str) -> str:
        """发布成功但页面没直接给链接时,到内容管理页按标题 hint 定位刚发那篇的 article/details 链接
        。只有正规化标题唯一匹配才返回；零个或多个候选都返回空串。"""
        try:
            await page.goto(self.manage_url, wait_until="commit", timeout=20000)
        except Exception:  # noqa: BLE001
            return ""
        try:
            await page.wait_for_load_state("load", timeout=20000)
        except Exception:  # noqa: BLE001
            pass
        loop = asyncio.get_running_loop()
        deadline = loop.time() + 20.0
        while loop.time() < deadline:
            h = await bk.eval_script(
                page, None, default="", _func=_EXTRACT_FROM_MANAGE_JS, _arg=title_hint
            )
            if isinstance(h, str) and h:
                return _resolve_article_href(h)
            await asyncio.sleep(1.0)
        return ""
    async def _publish_stuck_hint(self, page: "Page") -> str:
        s = await bk.eval_script(page, None, default="", _func=_PUBLISH_STUCK_HINT_JS, _arg=None)
        allowed = {
            "dialog_none", "dialog_multiple", "dialog_one_confirm_none",
            "dialog_one_confirm_one", "dialog_one_confirm_multiple",
        }
        if isinstance(s, str) and s in allowed:
            return "(确认控件状态=" + s + ")"
        return ""

    async def _click_by_texts(
        self,
        page: "Page",
        timeout: float,
        texts: list[str],
        before_click: "Callable[[], Awaitable[None]] | None" = None,
        stop_if: "Callable[[], bool] | None" = None,
        dialog_only: bool = False,
        final_confirmation: bool = False,
        desktop_execution: bool = False,
    ) -> bool:
        """在 timeout 内找首个可见、文本前缀命中 texts 之一的最内层可点元素并点击(best-effort)。"""
        loop = asyncio.get_running_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            if stop_if is not None and stop_if():
                return False
            if desktop_execution:
                scope = page.get_by_role("dialog") if dialog_only else page
                for label in texts:
                    loc = scope.get_by_role("button", name=label, exact=True)
                    if await loc.count() != 1 or not await loc.is_visible():
                        continue
                    if stop_if is not None and stop_if():
                        return False
                    if before_click is not None:
                        await before_click()
                    if stop_if is not None and stop_if():
                        return False
                    try:
                        if final_confirmation:
                            bk.note_final_publish_click(page)
                        await loc.click(timeout=5000)
                        if final_confirmation:
                            bk.note_final_publish_click_completed(page)
                    except Exception as exc:  # noqa: BLE001 checkpointed click is uncertain
                        if before_click is not None:
                            raise UnknownError("CSDN 最终确认点击结果未知，禁止自动重试") from exc
                        raise
                    return True
                await asyncio.sleep(0.4)
                continue
            txt = await bk.eval_script(
                page, None, default="", _func=_CLICK_BY_TEXTS_JS,
                _arg={"texts": texts, "dialogOnly": True} if dialog_only else texts,
            )
            if stop_if is not None and stop_if():
                return False
            if isinstance(txt, str) and txt:
                loc = page.locator('[data-geo-click="1"]')
                if await loc.count() > 0:
                    if stop_if is not None and stop_if():
                        return False
                    # continuation/checkpoint 写入失败必须阻止确认点击，不能被 best-effort
                    # 点击异常处理吞掉。
                    if before_click is not None:
                        await before_click()
                    if stop_if is not None and stop_if():
                        return False
                    clicked = False
                    try:
                        if final_confirmation:
                            bk.note_final_publish_click(page)
                        await loc.first.click(timeout=5000)
                        if final_confirmation:
                            bk.note_final_publish_click_completed(page)
                        clicked = True
                    except Exception as exc:  # noqa: BLE001
                        if before_click is not None:
                            # The continuation checkpoint was already persisted.
                            # A failed/ambiguous confirmation click can therefore
                            # never be treated as "no confirmation present" or a
                            # retryable platform failure.
                            raise UnknownError(
                                "CSDN 最终确认点击结果未知，禁止自动重试",
                                detail=str(exc),
                            ) from exc
                    # 清掉标记,避免下次误点同一个。
                    await bk.eval_script(
                        page, None, default=None,
                        _func="""() => { const e=document.querySelector('[data-geo-click="1"]'); if(e) e.removeAttribute('data-geo-click'); }""",
                        _arg=None,
                    )
                    return clicked
            await asyncio.sleep(0.4)
        return False


# ── 纯逻辑辅助(可单测,无浏览器依赖)──────────────────────────────────────


def _body_structure_preserved(expected_html: str, actual_html: str) -> bool:
    return bk.format_structure_preserved(
        bk.summarize_html_structure(expected_html),
        bk.summarize_html_structure(actual_html),
        "rich",
    )


def _draft_body_anchor(body_html: str) -> str:
    """Return a content-only anchor for matching this run's draft request."""
    visible = _htmlmod.unescape(re.sub(r"<[^>]*>", "", body_html))
    return re.sub(r"\W+", "", visible, flags=re.UNICODE)[:32]


def _is_matching_draft_save_request(request: Any, title: str, anchor: str) -> bool:
    """Accept only a CSDN draft save containing this title and body fragment.

    Request content is inspected in memory and never returned or logged. An
    unrelated autosave or a final publish request cannot satisfy this proof.
    """
    if str(getattr(request, "method", "")).upper() != "POST":
        return False
    url = urlsplit(str(getattr(request, "url", "") or ""))
    if url.scheme != "https" or url.hostname != "bizapi.csdn.net":
        return False
    if not re.fullmatch(
        r"/blog-console-api/v(?:1/postedit|3/mdeditor)/saveArticle", url.path
    ):
        return False
    try:
        payload = json.loads(getattr(request, "post_data", "") or "")
    except (TypeError, ValueError):
        return False
    if not isinstance(payload, dict) or payload.get("pubStatus") != "draft":
        return False

    strings: list[str] = []

    def collect(value: Any) -> None:
        if isinstance(value, str):
            strings.append(value)
        elif isinstance(value, dict):
            for item in value.values():
                collect(item)
        elif isinstance(value, list):
            for item in value:
                collect(item)

    collect(payload)
    normalized = [
        re.sub(
            r"\W+", "",
            _htmlmod.unescape(re.sub(r"<[^>]*>", "", value)),
            flags=re.UNICODE,
        )
        for value in strings
    ]
    normalized_title = re.sub(r"\W+", "", title, flags=re.UNICODE)
    return bool(
        len(anchor) >= 16
        and normalized_title
        and any(normalized_title in value for value in normalized)
        and any(anchor in value for value in normalized)
    )


def _is_final_publish_save_request(request: Any) -> bool:
    """CSDN uses saveArticle for both drafts and final publication."""
    if str(getattr(request, "method", "")).upper() != "POST":
        return False
    url = urlsplit(str(getattr(request, "url", "") or ""))
    if url.scheme != "https" or url.hostname != "bizapi.csdn.net":
        return False
    if not re.fullmatch(
        r"/blog-console-api/v(?:1/postedit|3/mdeditor)/saveArticle", url.path
    ):
        return False
    try:
        payload = json.loads(getattr(request, "post_data", "") or "")
    except (TypeError, ValueError):
        return False
    if not isinstance(payload, dict):
        return False
    pub_status = payload.get("pubStatus")
    legacy_status = payload.get("status")
    if pub_status is not None and pub_status != "publish":
        return False
    if legacy_status is not None and str(legacy_status) != "0":
        return False
    return pub_status == "publish" or str(legacy_status) == "0"


async def _wait_final_publish_save_response(
    page: "Page",
    final_click_armed: Callable[[], bool],
    timeout: float,
    on_request_seen: Callable[[], None] | None = None,
) -> tuple[int, str]:
    """Capture the response to this attempt's final publish request only."""
    loop = asyncio.get_running_loop()
    result: asyncio.Future[tuple[int, str]] = loop.create_future()
    eligible_requests: set[int] = set()
    tasks: set[asyncio.Task] = set()

    def on_request(request: Any) -> None:
        if final_click_armed() and _is_final_publish_save_request(request):
            eligible_requests.add(id(request))
            if on_request_seen is not None:
                on_request_seen()

    async def capture(response: Any) -> None:
        try:
            body = await asyncio.wait_for(response.text(), 6.0)
        except Exception:  # noqa: BLE001 body unavailable; status alone is not success
            body = ""
        if not result.done():
            result.set_result((response.status, body))

    def on_response(response: Any) -> None:
        request = getattr(response, "request", None)
        if result.done() or id(request) not in eligible_requests:
            return
        eligible_requests.discard(id(request))
        task = asyncio.create_task(capture(response))
        tasks.add(task)
        task.add_done_callback(tasks.discard)

    page.on("request", on_request)
    page.on("response", on_response)
    try:
        return await asyncio.wait_for(result, timeout)
    finally:
        page.remove_listener("request", on_request)
        page.remove_listener("response", on_response)
        for task in tasks:
            task.cancel()
        if tasks:
            await asyncio.gather(*tasks, return_exceptions=True)


def _parse_save_result(body: str) -> tuple[int | None, str]:
    """解析 CSDN saveArticle 响应体的 {code,msg}(发布结果的权威来源)。

    非 JSON / 非对象 / 无 code 返回 (None, "");code 尽力转 int,msg 取 msg|message。
    """
    if not body:
        return None, ""
    try:
        obj = json.loads(body)
    except (ValueError, TypeError):
        return None, ""
    if not isinstance(obj, dict):
        return None, ""
    raw = obj.get("code")
    try:
        code: int | None = int(raw) if raw is not None else None
    except (ValueError, TypeError):
        code = None
    msg = str(obj.get("msg") or obj.get("message") or "").strip()
    return code, msg


def _classify_save_error(code: int | None, msg: str) -> PyBrowserError:
    """把 CSDN saveArticle 业务失败({code,msg})分诊到精确 ErrorCode,message 带 CSDN 原话回传给用户
    (对齐「账号明确问题 / 人机验证要给确切提示」的既定需求)。

      - 微信扫码/绑定/实名/身份或安全验证 → Captcha(账号需人工二次验证,如"请使用已绑定的微信扫码")。
      - 封禁/冻结/违规/风险/异常/禁止   → AccountBanned(账号被平台风控冻结)。
      - 频繁/稍后/过快                  → RateLimit(平台限流,Go 侧可退避重试)。
      - 敏感/审核/违禁/涉及/不合规/屏蔽 → ContentRejected(内容被拒,不重试)。
      - 其它                            → Unknown,但至少带上 CSDN 原文(不再是"未检测到成功信号"谜语)。
    """
    m = "CSDN:" + (msg or f"发布被拒(saveArticle code={code})")
    if any(k in msg for k in ("微信扫码", "扫码", "绑定微信", "绑定手机", "实名", "身份验证", "安全验证", "验证身份")):
        return CaptchaError(m)
    if any(k in msg for k in ("封禁", "封号", "冻结", "违规", "风险", "异常", "禁止")):
        return AccountBannedError(m)
    if any(k in msg for k in ("频繁", "稍后", "限流", "过快")):
        return RateLimitError(m)
    if any(k in msg for k in ("敏感", "审核", "违禁", "涉及", "不合规", "不通过", "屏蔽")):
        return ContentRejectedError(m)
    return UnknownError(m)


def _save_error_if_any(save_task: "asyncio.Future") -> "PyBrowserError | None":
    """轮询期间检查 saveArticle 监听任务:已拿到响应且判定为失败 → 返回精确分诊错误;否则 None。

    未完成 / 已取消 / 超时 / 成功(code==200)/ 无法判定 均返回 None,交回既有 URL 跳转 / 文案判定。
    """
    if not save_task.done() or save_task.cancelled():
        return None
    try:
        status, body = save_task.result()
    except Exception:  # noqa: BLE001 wait_response 超时或监听异常:不干预既有判定
        return None
    code, msg = _parse_save_result(body)
    if code is not None:
        return None if code == 200 else _classify_save_error(code, msg)
    # 无业务 code(响应非标准结构):用 HTTP status 兜底(>=400 判失败)。
    if isinstance(status, int) and status >= 400:
        return _classify_save_error(status, msg)
    return None


def _save_succeeded(save_task: "asyncio.Future") -> bool:
    """仅把明确的 saveArticle 成功响应视为权威成功；超时、异常和非标准响应均不猜测。"""
    if not save_task.done() or save_task.cancelled():
        return False
    try:
        status, body = save_task.result()
    except Exception:  # noqa: BLE001
        return False
    code, _msg = _parse_save_result(body)
    return 200 <= int(status or 0) < 300 and code == 200


def _resolve_tags(keywords: list[str]) -> list[str]:
    """把文章关键词规范成 CSDN 标签:去空、去重、封顶 _MAX_TAGS;空则用默认。对齐 Go resolveTags。"""
    out: list[str] = []
    seen: set[str] = set()
    for k in keywords:
        k = (k or "").strip()
        if not k or k in seen:
            continue
        seen.add(k)
        out.append(k)
        if len(out) >= _MAX_TAGS:
            break
    if not out:
        return list(_DEFAULT_TAGS)
    return out


def _resolve_inline_local(src: str, inline: dict[str, str]) -> str:
    """Resolve an image reference or desktop-rewritten local path.

    The native desktop coordinator replaces source references in article
    content with downloaded local paths while retaining the original
    source-ref -> path mapping.  Accept only paths present in that mapping;
    an arbitrary local file in the article body must never be uploaded.
    """
    if src in inline:
        return inline[src]
    if src in inline.values():
        return src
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
    ext = PurePath(path).suffix.lower()
    return {
        ".png": "image/png",
        ".gif": "image/gif",
        ".webp": "image/webp",
    }.get(ext, "image/jpeg")


def _escape_html(s: str) -> str:
    """极简转义,防 URL 里的 < & " 破坏 setData 字符串。对齐 Go escapeHTML。"""
    return (
        s.replace("&", "&amp;")
        .replace("<", "&lt;")
        .replace(">", "&gt;")
        .replace('"', "&quot;")
        .replace("'", "&#39;")
    )


def _resolve_article_href(href: str) -> str:
    """把「查看文章」链接 href 规范成绝对 URL。对齐 Go resolveArticleHref。
      - 绝对 http(s):原样。
      - 以 / 开头:拼 blog.csdn.net。
      - 仅含 article/details/<id>:拼 blog.csdn.net/article/details/<id>。
    """
    href = (href or "").strip()
    if not href:
        return ""
    if href.startswith("http://") or href.startswith("https://"):
        return href
    if href.startswith("/"):
        return _ARTICLE_URL_BASE + href
    m = _ARTICLE_ID_RE.search(href)
    if m:
        return _ARTICLE_URL_BASE + "/article/details/" + m.group(1)
    return ""


async def _async_sub(pattern: re.Pattern, repl, text: str) -> str:
    """re.sub 的 async 版:逐个匹配调用 async repl(返回替换串),拼回字符串
    (每张图要 await 上传,标准库 re.sub 不支持 async 替换函数)。对齐 cnblogs._async_sub。"""
    out: list[str] = []
    last = 0
    for m in pattern.finditer(text):
        out.append(text[last:m.start()])
        out.append(await repl(m))
        last = m.end()
    out.append(text[last:])
    return "".join(out)


async def _frame_eval(frame: "Frame", js: str, arg: Any) -> Any:
    """在 iframe Frame 上下文执行 JS;异常吞掉返回 None(等价 Go frame.Eval 的 `if err==nil`)。"""
    try:
        if arg is None:
            return await frame.evaluate(js)
        return await frame.evaluate(js, arg)
    except Exception as exc:  # noqa: BLE001
        _log.debug("frame eval failed", extra={"fields": {"err": str(exc)}})
        return None


# ── markdown → 干净 HTML(零依赖;goldmark 的 pybrowser 替身)──────────────────
#
# 命门:绝不能把 markdown 字面(## / ** / ![]())塞进富文本——发出去会是字面占位。
# 这里覆盖标题/粗斜体/行内代码/链接/图片/无序有序列表/引用/围栏代码/分隔线/GFM 表格;
# 行内输出 <h1..6>/<strong>/<em>/<code>/<a>/<img>/<ul>/<ol>/<li>/<blockquote>/<pre>/<hr>/<table>。

_MD_FENCE_RE = re.compile(r"^\s*(```|~~~)")
_MD_HEADING_RE = re.compile(r"^\s{0,3}(#{1,6})\s+(.*?)\s*#*\s*$")
_MD_HR_RE = re.compile(r"^\s{0,3}([-*_])(?:\s*\1){2,}\s*$")
_MD_UL_RE = re.compile(r"^\s*[-*+]\s+(.*)$")
_MD_OL_RE = re.compile(r"^\s*\d+[.)]\s+(.*)$")
_MD_BQ_RE = re.compile(r"^\s{0,3}>\s?(.*)$")
_MD_TABLE_SEP_RE = re.compile(r"^\s*\|?\s*:?-{1,}:?\s*(\|\s*:?-{1,}:?\s*)*\|?\s*$")

_MD_CODE_SPAN_RE = re.compile(r"`([^`]+)`")
_MD_IMAGE_RE = re.compile(r'!\[([^\]]*)\]\(\s*([^)\s]+)(?:\s+"[^"]*")?\s*\)')
_MD_LINK_RE = re.compile(r'\[([^\]]+)\]\(\s*([^)\s]+)(?:\s+"[^"]*")?\s*\)')
_MD_BOLD_RE = re.compile(r"\*\*([^*]+)\*\*|__([^_]+)__")
_MD_ITALIC_RE = re.compile(r"(?<![*\w])\*([^*\n]+)\*(?!\*)|(?<![_\w])_([^_\n]+)_(?!_)")


def _esc_text(s: str) -> str:
    return _htmlmod.escape(s, quote=False)


def _esc_attr(s: str) -> str:
    return _htmlmod.escape(s, quote=True)


def _render_inline(text: str) -> str:
    """行内 markdown → HTML。用占位符保护 code/图片/链接,避免被后续转义/强调误伤。"""
    stash: list[str] = []

    def _put(htmlstr: str) -> str:
        stash.append(htmlstr)
        return f"\x00{len(stash) - 1}\x00"

    text = _MD_CODE_SPAN_RE.sub(lambda m: _put("<code>" + _esc_text(m.group(1)) + "</code>"), text)
    text = _MD_IMAGE_RE.sub(
        lambda m: _put('<img src="' + _esc_attr(m.group(2)) + '" alt="' + _esc_attr(m.group(1)) + '">'),
        text,
    )
    text = _MD_LINK_RE.sub(
        lambda m: _put('<a href="' + _esc_attr(m.group(2)) + '">' + _esc_text(m.group(1)) + "</a>"),
        text,
    )
    text = _esc_text(text)
    text = _MD_BOLD_RE.sub(lambda m: "<strong>" + (m.group(1) or m.group(2)) + "</strong>", text)
    text = _MD_ITALIC_RE.sub(lambda m: "<em>" + (m.group(1) or m.group(2)) + "</em>", text)
    text = re.sub(r"\x00(\d+)\x00", lambda m: stash[int(m.group(1))], text)
    return text


def _split_table_row(line: str) -> list[str]:
    line = line.strip()
    if line.startswith("|"):
        line = line[1:]
    if line.endswith("|"):
        line = line[:-1]
    return [c.strip() for c in line.split("|")]


def _table_aligns(sep_line: str) -> list[str]:
    aligns: list[str] = []
    for c in _split_table_row(sep_line):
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


def _render_markdown_to_html(md: str) -> str:
    """GFM-ish markdown → 干净 HTML;空串返回空串。对齐 Go RenderMarkdownToHTML 的契约
    (产物不含 markdown 字面),实现为零依赖纯 Python(详见文件头差异说明)。"""
    if not md or not md.strip():
        return ""
    lines = md.replace("\r\n", "\n").replace("\r", "\n").split("\n")
    out: list[str] = []
    para: list[str] = []
    i = 0
    n = len(lines)

    def flush_para() -> None:
        if para:
            joined = "\n".join(s.strip() for s in para).strip()
            if joined:
                out.append("<p>" + _render_inline(joined) + "</p>")
            para.clear()

    while i < n:
        line = lines[i]
        stripped = line.strip()

        # 空行 → 段落分隔。
        if not stripped:
            flush_para()
            i += 1
            continue

        # 围栏代码块。
        if _MD_FENCE_RE.match(line):
            flush_para()
            fence = stripped[:3]
            i += 1
            code: list[str] = []
            while i < n and not lines[i].strip().startswith(fence):
                code.append(lines[i])
                i += 1
            i += 1  # 跳过收尾围栏
            out.append("<pre><code>" + _esc_text("\n".join(code)) + "</code></pre>")
            continue

        # 标题。
        m = _MD_HEADING_RE.match(line)
        if m:
            flush_para()
            level = len(m.group(1))
            out.append(f"<h{level}>" + _render_inline(m.group(2)) + f"</h{level}>")
            i += 1
            continue

        # 分隔线。
        if _MD_HR_RE.match(line):
            flush_para()
            out.append("<hr>")
            i += 1
            continue

        # GFM 表格:当前行含 |,下一行是分隔行。
        if "|" in line and i + 1 < n and _MD_TABLE_SEP_RE.match(lines[i + 1]) and "|" in lines[i + 1]:
            flush_para()
            header = _split_table_row(line)
            aligns = _table_aligns(lines[i + 1])
            i += 2
            body_rows: list[list[str]] = []
            while i < n and "|" in lines[i] and lines[i].strip():
                body_rows.append(_split_table_row(lines[i]))
                i += 1
            out.append(_render_table(header, aligns, body_rows))
            continue

        # 引用块(合并连续 > 行)。
        if _MD_BQ_RE.match(line):
            flush_para()
            quote: list[str] = []
            while i < n and _MD_BQ_RE.match(lines[i]):
                quote.append(_MD_BQ_RE.match(lines[i]).group(1))
                i += 1
            inner = "\n".join(quote).strip()
            out.append("<blockquote><p>" + _render_inline(inner) + "</p></blockquote>")
            continue

        # 列表(合并连续同类项;单层)。
        if _MD_UL_RE.match(line) or _MD_OL_RE.match(line):
            flush_para()
            ordered = bool(_MD_OL_RE.match(line)) and not _MD_UL_RE.match(line)
            items: list[str] = []
            while i < n:
                mu = _MD_UL_RE.match(lines[i])
                mo = _MD_OL_RE.match(lines[i])
                if ordered and mo:
                    items.append(mo.group(1))
                elif (not ordered) and mu:
                    items.append(mu.group(1))
                elif lines[i].strip() == "":
                    break
                else:
                    break
                i += 1
            tag = "ol" if ordered else "ul"
            lis = "".join("<li>" + _render_inline(it) + "</li>" for it in items)
            out.append(f"<{tag}>" + lis + f"</{tag}>")
            continue

        # 普通正文行 → 累积成段落。
        para.append(line)
        i += 1

    flush_para()
    return "".join(out)


def _render_table(header: list[str], aligns: list[str], body_rows: list[list[str]]) -> str:
    def cell(tag: str, text: str, idx: int) -> str:
        align = aligns[idx] if idx < len(aligns) else ""
        style = f' style="text-align:{align}"' if align else ""
        return f"<{tag}{style}>" + _render_inline(text) + f"</{tag}>"

    thead = "<tr>" + "".join(cell("th", c, j) for j, c in enumerate(header)) + "</tr>"
    tbody = "".join(
        "<tr>" + "".join(cell("td", c, j) for j, c in enumerate(row)) + "</tr>"
        for row in body_rows
    )
    return "<table><thead>" + thead + "</thead><tbody>" + tbody + "</tbody></table>"


# ── 行内样式注入(inlinestyle.Apply 的 pybrowser 替身;stdlib html.parser,import 安全)─────
#
# 对齐 Go internal/render/inlinestyle:用真 HTML parser 建轻量树后按上下文(blockquote/list/
# table/pre/纯图片段落)注入 Go DefaultProfile 的行内样式;已带非空 style 跳过(th/td 纯对齐声明
# 做合并);解析/序列化失败或整页文档时原样返回。样式值全部灰阶、不含 `>` 与 `src="`。

_FULLPAGE_RE = re.compile(r"(?i)<!doctype\s|<html[\s>]")
_VOID_TAGS = frozenset(
    {"img", "br", "hr", "input", "meta", "link", "col", "area", "base", "embed", "source", "track", "wbr"}
)
_ALIGN_ONLY_RE = re.compile(r"(?i)^\s*text-align:\s*(left|right|center)\s*;?\s*$")

# Go DefaultProfile 派生的固定样式串(BodyFontSize=16 / LineHeight=1.8 / 段距=18 / 缩进=2em / 两端对齐)。
_S_IMG_PARAGRAPH = "margin:24px 0;text-indent:0;text-align:center;line-height:1"
_S_LIST_ITEM = "line-height:1.8;letter-spacing:0.5px;margin:6px 0;font-size:16px;color:#333333;text-align:justify"
_S_BLOCKQUOTE = "margin:24px 0;padding:12px 20px;border-left:4px solid #d9d9d9;background:#f7f8fa;color:#595959;font-size:15px"
_S_IMG_BLOCK = "max-width:100%;height:auto;display:block;margin:0 auto;border-radius:6px"
_S_IMG_INLINE = "max-width:100%;height:auto;display:inline-block;margin:0;vertical-align:middle"
_S_TABLE = "border-collapse:collapse;margin:24px auto;max-width:100%;font-size:15px"
_S_TH = "border:1px solid #e0e3e8;padding:8px 14px;line-height:1.7;background:#f7f8fa;font-weight:600"
_S_TD = "border:1px solid #e0e3e8;padding:8px 14px;line-height:1.7"
_S_PRE = "background:#f6f8fa;padding:14px 16px;border-radius:6px;overflow-x:auto;line-height:1.6;font-size:14px;margin:0 0 18px"
_S_INLINE_CODE = "background:#f6f8fa;padding:2px 6px;border-radius:4px;font-size:14px"
_S_HR = "border:none;border-top:1px solid #e0e3e8;margin:36px 0"
# 标题字号 = 16 + (8,5,3,1)[h1..h4,h5/h6 同 h4];上边距 = max(40-4*level,24);下边距=16。
_S_HEADINGS = {
    1: "font-size:24px;font-weight:700;line-height:1.5;margin:36px 0 16px;color:#1f1f1f;letter-spacing:0.5px",
    2: "font-size:21px;font-weight:700;line-height:1.5;margin:32px 0 16px;color:#1f1f1f;letter-spacing:0.5px",
    3: "font-size:19px;font-weight:700;line-height:1.5;margin:28px 0 16px;color:#1f1f1f;letter-spacing:0.5px",
    4: "font-size:17px;font-weight:700;line-height:1.5;margin:24px 0 16px;color:#1f1f1f;letter-spacing:0.5px",
    5: "font-size:17px;font-weight:700;line-height:1.5;margin:24px 0 16px;color:#1f1f1f;letter-spacing:0.5px",
    6: "font-size:17px;font-weight:700;line-height:1.5;margin:24px 0 16px;color:#1f1f1f;letter-spacing:0.5px",
}


def _paragraph_style(ctx: dict) -> str:
    base = "line-height:1.8;letter-spacing:0.5px;word-break:break-word"
    if ctx.get("in_table"):
        return base + ";margin:0"
    if ctx.get("in_blockquote") or ctx.get("in_list"):
        return base + ";margin:0 0 9px"
    return base + ";margin:0 0 18px;font-size:16px;color:#333333;text-indent:2em;text-align:justify"


def _list_style(ctx: dict) -> str:
    if ctx.get("in_list"):
        return "margin:6px 0;padding-left:2em"
    return "margin:0 0 18px;padding-left:2em"


class _MDNode:
    __slots__ = ("kind", "tag", "attrs", "children", "data")

    def __init__(self, kind: str, tag: str = "", attrs=None, data: str = "") -> None:
        self.kind = kind  # "element" | "text" | "comment" | "root"
        self.tag = tag
        self.attrs: list[list[str]] = [[k, v if v is not None else ""] for k, v in (attrs or [])]
        self.children: list[_MDNode] = []
        self.data = data


class _TreeBuilder(HTMLParser):
    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.root = _MDNode("root")
        self.stack = [self.root]

    def handle_starttag(self, tag, attrs):
        el = _MDNode("element", tag, attrs)
        self.stack[-1].children.append(el)
        if tag not in _VOID_TAGS:
            self.stack.append(el)

    def handle_startendtag(self, tag, attrs):
        self.stack[-1].children.append(_MDNode("element", tag, attrs))

    def handle_endtag(self, tag):
        for idx in range(len(self.stack) - 1, 0, -1):
            if self.stack[idx].tag == tag:
                del self.stack[idx:]
                return

    def handle_data(self, data):
        self.stack[-1].children.append(_MDNode("text", data=data))

    def handle_comment(self, data):
        self.stack[-1].children.append(_MDNode("comment", data=data))


def _get_style(node: _MDNode) -> str | None:
    for kv in node.attrs:
        if kv[0].lower() == "style":
            return kv[1]
    return None


def _set_style(node: _MDNode, style: str) -> None:
    """已有非空 style 跳过;空 style 直接填(对齐 Go setStyle)。"""
    if not style:
        return
    for kv in node.attrs:
        if kv[0].lower() == "style":
            if kv[1].strip() == "":
                kv[1] = style
            return
    node.attrs.append(["style", style])


def _set_cell_style(node: _MDNode, style: str) -> None:
    """th/td 专用:纯对齐声明做合并(注入在前、对齐在后),其它手工样式跳过(对齐 Go setCellStyle)。"""
    for kv in node.attrs:
        if kv[0].lower() != "style":
            continue
        val = kv[1]
        if val.strip() == "":
            kv[1] = style
        elif _ALIGN_ONLY_RE.match(val):
            kv[1] = style + ";" + val.strip().rstrip(";")
        return
    _set_style(node, style)


def _is_image_only(node: _MDNode) -> bool:
    """<p>(或 a/span)是否纯图片:子节点只有 img/br/注释/空白文本,且至少一张图。对齐 Go isImageOnly。"""
    imgs = 0
    for c in node.children:
        if c.kind == "comment":
            continue
        if c.kind == "text":
            if c.data.strip() != "":
                return False
        elif c.kind == "element" and c.tag == "img":
            imgs += 1
        elif c.kind == "element" and c.tag == "br":
            continue
        elif c.kind == "element" and c.tag in ("a", "span"):
            if not _is_image_only(c):
                return False
            imgs += 1
        else:
            return False
    return imgs > 0


def _decorate(node: _MDNode, ctx: dict) -> None:
    child_ctx = ctx
    if node.kind == "element":
        tag = node.tag
        child_ctx = dict(ctx)
        if tag == "p":
            if _is_image_only(node):
                _set_style(node, _S_IMG_PARAGRAPH)
                child_ctx["image_block"] = True
            else:
                _set_style(node, _paragraph_style(ctx))
        elif tag in ("h1", "h2", "h3", "h4", "h5", "h6"):
            _set_style(node, _S_HEADINGS[int(tag[1])])
        elif tag in ("ul", "ol"):
            _set_style(node, _list_style(ctx))
            child_ctx["in_list"] = True
        elif tag == "li":
            _set_style(node, _S_LIST_ITEM)
            child_ctx["in_list"] = True
        elif tag == "blockquote":
            _set_style(node, _S_BLOCKQUOTE)
            child_ctx["in_blockquote"] = True
        elif tag == "img":
            _set_style(node, _S_IMG_BLOCK if ctx.get("image_block") else _S_IMG_INLINE)
        elif tag == "table":
            _set_style(node, _S_TABLE)
            child_ctx["in_table"] = True
        elif tag == "th":
            _set_cell_style(node, _S_TH)
        elif tag == "td":
            _set_cell_style(node, _S_TD)
        elif tag == "pre":
            _set_style(node, _S_PRE)
            child_ctx["in_pre"] = True
        elif tag == "code":
            if not ctx.get("in_pre"):
                _set_style(node, _S_INLINE_CODE)
        elif tag == "hr":
            _set_style(node, _S_HR)
    for c in node.children:
        _decorate(c, child_ctx)


def _serialize(node: _MDNode) -> str:
    if node.kind == "text":
        return _esc_text(node.data)
    if node.kind == "comment":
        return "<!--" + node.data + "-->"
    if node.kind in ("element", "root"):
        inner = "".join(_serialize(c) for c in node.children)
        if node.kind == "root":
            return inner
        attrs = "".join(f' {k}="{_esc_attr(v)}"' for k, v in node.attrs)
        if node.tag in _VOID_TAGS:
            return f"<{node.tag}{attrs}>"
        return f"<{node.tag}{attrs}>{inner}</{node.tag}>"
    return ""


def _apply_inline_style(fragment: str) -> str:
    """给干净 HTML 片段注入行内样式;整页文档或任何异常时原样返回(对齐 Go inlinestyle.Apply 契约)。"""
    if not fragment or not fragment.strip() or _FULLPAGE_RE.search(fragment):
        return fragment
    try:
        builder = _TreeBuilder()
        builder.feed(fragment)
        builder.close()
        for c in builder.root.children:
            _decorate(c, {})
        return _serialize(builder.root)
    except Exception as exc:  # noqa: BLE001 美化绝不挡发文主流程
        _log.debug("inline style apply failed", extra={"fields": {"err": str(exc)}})
        return fragment


def _new() -> CsdnPublisher:
    return CsdnPublisher()


# 模块底部自注册(被 registry.autodiscover() import 时触发)。
registry.register(CODE, _new)
