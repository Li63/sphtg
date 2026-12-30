"""微信公众号(mp.weixin.qq.com)图文发文 publisher。

平台形态(待 devtest 真站确认):
  - 登录:扫码登录 mp.weixin.qq.com,登录态 cookie 含 slave_sid/slave_user(待校准回填 spec)。
  - 编辑器:图文消息编辑在 cgi-bin/appmsg?action=edit&type=10&token=<token>&lang=zh_CN;
    token 须登录后从首页 URL/接口取(open_editor 覆盖:先到首页取 token 再进编辑器)。
  - 正文:UEditor 系富文本(iframe);封面=「封面和摘要」区上传(图文必须封面)。
  - 内嵌图:走素材库上传 API,得 mmbiz.qpic.cn URL。
  - AI 声明:发布/群发前的「原创/声明」勾选区(若有 AI 声明项,按 opts.declare_ai_generated 勾)。

真发采用持久化单次提交闩锁；本次发表接口业务成功回执可确认收稿，永久链可选。
"""

from __future__ import annotations

import asyncio
import base64
import json
import re
from datetime import datetime, timezone
from pathlib import PurePath
from typing import TYPE_CHECKING, Callable
from urllib.parse import parse_qs, urlparse

from ..errors import (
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
from .healthcheck import check_authenticated_shell
from . import mdrender
from . import registry
from .base import OnStep
from .scaffold import ScaffoldPublisher

if TYPE_CHECKING:
    from playwright.async_api import Page

_log = get_logger("publishers.weixin_mp")
_NATIVE_CLIPBOARD_LOCK = asyncio.Lock()

CODE = "weixin_mp"
_HOME_URL = "https://mp.weixin.qq.com/"
DESKTOP_EDITOR_RULE = {
    "hosts": ("mp.weixin.qq.com",),
    "paths": ("/cgi-bin/appmsg",),
    "title": ("textarea#title",),
    "body": ('.ProseMirror[contenteditable="true"]',),
    "final": (".weui-desktop-btn:has-text('发表')", "button:has-text('发表')"),
    "final_labels": ("发表",),
    # A mass-send must be intercepted, never authorized as the intended
    # publish control (which is "发表" without subscriber notification).
    "blocked_final_labels": ("群发", "确认群发", "立即群发"),
    "blocked_final": (
        "button[aria-label='群发']",
        "[role='button'][aria-label='群发']",
        "button:has-text('群发')",
        ".weui-desktop-btn:has-text('群发')",
    ),
}
_AUTH_COOKIE_NAMES = {"slave_sid", "slave_user"}
# 图文编辑器(token 占位,open_editor 拿到真实 token 后拼)。
_APPMSG_EDIT_TMPL = (
    "https://mp.weixin.qq.com/cgi-bin/appmsg?t=media/appmsg_edit_v2&action=edit&isNew=1&type=77&token={token}&lang=zh_CN"
)
_TOKEN_RE = re.compile(r"[?&]token=(\d+)")


def _looks_like_publish_submit(url: str, post_data: str = "") -> bool:
    """只接受真发表请求，排除同端点的自动保存草稿请求。"""
    raw = f"{url}&{post_data}".lower()
    if not re.search(r"(?:appmsgpublish|publishmsg|operate_appmsg)", raw):
        return False
    if re.search(r"/publishmsg(?:[/?]|$)", (url or "").lower()):
        return True
    return bool(
        re.search(
            r"(?:action|sub|op|type)=(?:publish|appmsgpublish|publishmsg)|(?:^|[&?])publish=1(?:&|$)",
            raw,
        )
    )


def _published_post_id(raw_url: str) -> str:
    """从公众号永久链接提取稳定稿件标识；非永久链接返回空。"""
    try:
        parsed = urlparse((raw_url or "").strip())
    except ValueError:
        return ""
    if parsed.scheme not in ("http", "https") or parsed.hostname != "mp.weixin.qq.com":
        return ""
    if parsed.path == "/s":
        query = parse_qs(parsed.query)
        sn = (query.get("sn") or [""])[0].strip()
        mid = (query.get("mid") or [""])[0].strip()
        idx = (query.get("idx") or [""])[0].strip()
        if sn:
            return sn[:110]
        if mid and idx:
            return f"{mid}:{idx}"[:110]
        return ""
    if parsed.path.startswith("/s/"):
        return parsed.path.removeprefix("/s/").strip("/")[:110]
    return ""

# ── 编辑器选择器(真站校准 account 24:type=77 图文,编辑器为 ProseMirror)──────────
_TITLE_SEL = "textarea#title"  # 标题(textarea,max 64)
_AUTHOR_SEL = "input#author"  # 作者(max 8,可选)
_DIGEST_SEL = "textarea#js_description"  # 摘要(max 120,可选)
_PUBLISH_BTN_TEXTS = ("发表", "群发")  # 真发按钮文案
_SAVE_DRAFT_TEXTS = ("保存为草稿", "保存草稿", "保存")

# 发表确认弹窗:点底部「发表」后弹出,内含「发表」+「取消」。定位**与「取消」同框(同 y、相邻 x)的「发表」**
# 并打标,避免误标底部那个「发表」(会再开一次弹窗)。⚠用 getBoundingClientRect 判可见——确认弹窗常 position:
# fixed,offsetParent 为 null,不能用 offsetParent 判可见(实测会漏掉弹窗里的「发表」误报「弹窗未出现」)。
# 标记发表弹窗「群发通知」weui 开关并返回当前态('on'/'off'/'none')。供 Playwright 真实 click 关掉。
_MARK_MASS_SWITCH_JS = r"""() => {
    const labels = [...document.querySelectorAll('*')].filter(e => {
        const t = (e.textContent || '').trim();
        return /^群发通知/.test(t) && t.length < 30 && e.getBoundingClientRect().width > 2;
    });
    if (!labels.length) return 'none';
    labels.sort((a, b) => a.querySelectorAll('*').length - b.querySelectorAll('*').length);
    let row = labels[0];
    for (let i = 0; i < 6 && row; i++) {
        const sw = row.querySelector('.weui-desktop-switch,[class*=switch],[role=switch]');
        if (sw) {
            const on = /_checked|\bchecked\b|_on\b|\bactive\b/i.test(String(sw.className)) || sw.getAttribute('aria-checked') === 'true';
            sw.setAttribute('data-geo-mass', '1');
            return on ? 'on' : 'off';
        }
        row = row.parentElement;
    }
    return 'none';
}"""

_MARK_DIALOG_PUBLISH_JS = r"""() => {
    const rectVis = (e) => { const r = e.getBoundingClientRect(); return r.width > 2 && r.height > 2; };
    document.querySelectorAll('[data-geo-dlgpub="1"]').forEach(e => e.removeAttribute('data-geo-dlgpub'));
    const raw=[...document.querySelectorAll('.weui-desktop-dialog,[role="dialog"],[aria-modal="true"],[class*="modal-dialog"]')].filter(rectVis);
    const dialogs=raw.filter(d => !raw.some(child => child !== d && d.contains(child)));
    const matches=[];
    for (const d of dialogs) {
        const buttons=[...d.querySelectorAll('button,a,[role=button],.weui-desktop-btn')].filter(rectVis);
        const pubs=buttons.filter(e => (e.textContent || '').trim() === '发表');
        const cancels=buttons.filter(e => (e.textContent || '').trim() === '取消');
        if (pubs.length === 1 && cancels.length === 1) matches.push(pubs[0]);
    }
    if (matches.length !== 1) return false;
    matches[0].setAttribute('data-geo-dlgpub', '1');
    return true;
}"""

# 首次发表的《使用声明》是最终提交后的不可逆 continuation。只在唯一、可见、
# 同时包含声明语义和“取消”的明确弹窗内标记唯一按钮，禁止页面级文本点击。
_MARK_USAGE_DECLARATION_JS = r"""() => {
    const visible = (e) => { const r=e.getBoundingClientRect(); return r.width>2 && r.height>2; };
    document.querySelectorAll('[data-geo-usage-declaration="1"]').forEach(e => e.removeAttribute('data-geo-usage-declaration'));
    const raw=[...document.querySelectorAll('.weui-desktop-dialog,[role="dialog"],[aria-modal="true"],[class*="modal-dialog"]')].filter(visible);
    const dialogs=raw.filter(d => !raw.some(child => child !== d && d.contains(child)));
    const declarationDialogs=dialogs.filter(d => /使用声明|同意本声明|请阅读并同意.{0,8}声明/.test((d.innerText||'').replace(/\s+/g,'')));
    if (!declarationDialogs.length) return 'none';
    if (declarationDialogs.length !== 1) return 'blocked';
    const d=declarationDialogs[0];
    const buttons=[...d.querySelectorAll('button,a,[role=button],.weui-desktop-btn')].filter(visible);
    const actions=buttons.filter(e => (e.textContent||'').trim() === '同意以上声明');
    const cancels=buttons.filter(e => (e.textContent||'').trim() === '取消');
    if (actions.length !== 1 || cancels.length !== 1) return 'blocked';
    actions[0].setAttribute('data-geo-usage-declaration','1');
    return 'ready';
}"""

# 发文前校验拦截信号:点底部「发表」后,若封面未设/字段不合规,微信**不弹确认弹窗**,只在表单内红字提示
# (.js_cover_error / .js_error_msg / .frm_msg.fail,display:block)。读其可见文案做诚实拦截判定。
# 真站实证(account 81 失败包):封面未设 = 「必须插入一张图片」(class js_cover_error)。
_READ_PUBLISH_GATE_ERR_JS = r"""() => {
    const els = [...document.querySelectorAll('.js_cover_error,.js_error_msg,.frm_msg.fail')];
    for (const e of els) {
        if (e.offsetParent === null) continue;   // 跳过 display:none 的占位错误位
        const t = (e.innerText || '').trim();
        if (t) return t.slice(0, 80);
    }
    return '';
}"""

# 标记底部「发表」并回报就绪态:'ready'(可点)/'disabled'(置灰,自动保存/校验未完成)/
# 'covered'(被遗留弹层/遮罩盖住,命中点不是按钮自身)/'none'(没找到)。
# ⭐命门:Playwright .click() 的 actionability(enabled + 未被遮挡 + stable)远严于"offsetParent!==null",
# 仅靠 offsetParent 标记再硬点 6s,遇置灰/遮挡必超时报"点击失败"。这里先探就绪再点,并据状态选择降级策略。
_MARK_PUBLISH_BTN_JS = r"""() => {
    document.querySelectorAll('[data-geo-pub="1"]').forEach(e => e.removeAttribute('data-geo-pub'));
    const cands = [...document.querySelectorAll('button,a,[role=button],.weui-desktop-btn')]
        .filter(e => e.offsetParent !== null && (e.textContent || '').trim() === '发表');
    if (!cands.length) return 'none';
    if (cands.length !== 1) return 'ambiguous';
    const b = cands[0];
    try { b.scrollIntoView({block:'center'}); } catch(e){}
    b.setAttribute('data-geo-pub','1');
    const dis = b.disabled || /disabled/i.test(String(b.className)) || b.getAttribute('aria-disabled') === 'true';
    if (dis) return 'disabled';
    const r = b.getBoundingClientRect();
    const top = document.elementFromPoint(r.left + r.width/2, r.top + r.height/2);
    const covered = top && top !== b && !b.contains(top) && !top.contains(b);
    return covered ? 'covered' : 'ready';
}"""

# 找正文主编辑区(.ProseMirror 可能有多个:正文 + 原创推荐语;取可见且最高的那个=正文)。
_FIND_BODY_JS = r"""() => {
    const isSecondary = (e) => {
        let n = e;
        for (let i = 0; i < 5 && n; i++, n = n.parentElement) {
            const hints = [n.id, n.className, n.getAttribute('aria-label'), n.getAttribute('data-placeholder')]
                .filter(Boolean).join(' ');
            if (/推荐语|原创推荐|recommend/i.test(hints)) return true;
        }
        return false;
    };
    const eds = [...document.querySelectorAll('.ProseMirror[contenteditable="true"]')]
        .filter(e => e.offsetParent !== null && !isSecondary(e));
    if (!eds.length) return false;
    eds.sort((a, b) => b.clientHeight - a.clientHeight);
    const el = eds[0];
    document.querySelectorAll('[data-geo-weixin-body="1"]').forEach(e => e.removeAttribute('data-geo-weixin-body'));
    el.setAttribute('data-geo-weixin-body', '1');
    try { el.focus(); } catch (e) {}
    return true;
}"""
_BODY_MARKER = "data-geo-weixin-body"
_BODY_SEL = f'[{_BODY_MARKER}="1"]'
_BODY_FALLBACK_SELECTORS = (
    '.js_editor_area [contenteditable="true"]',
    '[data-placeholder*="正文"][contenteditable="true"]',
    '[aria-label*="正文"][contenteditable="true"]',
)
_IS_SECONDARY_BODY_JS = r"""(el) => {
    let n = el;
    for (let i = 0; i < 5 && n; i++, n = n.parentElement) {
        const hints = [n.id, n.className, n.getAttribute('aria-label'), n.getAttribute('data-placeholder')]
            .filter(Boolean).join(' ');
        if (/推荐语|原创推荐|recommend/i.test(hints)) return true;
    }
    const label = el.getAttribute('aria-labelledby');
    const labelEl = label && document.getElementById(label);
    return !!(labelEl && /推荐语|原创推荐|recommend/i.test(labelEl.textContent || ''));
}"""

# 标题:原生 setter 写 textarea + 派发 input/change(适配 jQuery/受控组件计数器同步)。
_SET_TITLE_JS = r"""(args) => {
    const sel = args[0], val = args[1];
    const el = document.querySelector(sel);
    if (!el) return '__noel__';
    const proto = Object.getPrototypeOf(el);
    const setter = Object.getOwnPropertyDescriptor(proto, 'value') && Object.getOwnPropertyDescriptor(proto, 'value').set;
    try { el.focus(); } catch(e){}
    if (setter) setter.call(el, val); else el.value = val;
    el.dispatchEvent(new Event('input', {bubbles: true}));
    el.dispatchEvent(new Event('change', {bubbles: true}));
    el.dispatchEvent(new Event('blur', {bubbles: true}));
    return el.value || '';
}"""

_LOGIN_SCREEN_JS = r"""() => {
    if (/login|passport|signin/i.test(location.pathname || '')) return true;
    const hasEditor = !!document.querySelector('textarea#title,.js_editor_area [contenteditable="true"]');
    if (hasEditor) return false;
    return [...document.querySelectorAll('iframe')].some(frame => {
        try { return new URL(frame.src).hostname === 'open.weixin.qq.com'; }
        catch (_) { return false; }
    });
}"""

# 内嵌图:把 File 合成 paste 进正文编辑器(微信拦截图片 paste → 上传 mmbiz 图床 → 插 <img>)。
_PASTE_IMAGE_JS = r"""(args) => {
    const sel = args[0], b64 = args[1], mime = args[2], name = args[3];
    const el = document.querySelector(sel);
    if (!el) return false;
    const arr = Uint8Array.from(atob(b64), c => c.charCodeAt(0));
    const file = new File([arr], name, {type: mime});
    const dt = new DataTransfer();
    dt.items.add(file);
    const evt = new ClipboardEvent('paste', {clipboardData: dt, bubbles: true, cancelable: true});
    try { Object.defineProperty(evt, 'clipboardData', {value: dt}); } catch (e) {}
    try { el.focus(); } catch (e) {}
    el.dispatchEvent(evt);
    return true;
}"""
# 多图命门:paste 前给正文已有 <img> 打标 data-geo-seen,paste 后只认「新出现」的那张(否则多图时
# 上一张已是图床 URL 仍留在正文,「读最后一张图」会把上一张的 URL 误当当前图返回 → 第2张起被前图覆盖)。
_MARK_SEEN_IMG_JS = r"""(sel) => {
    const e = document.querySelector(sel);
    if (!e) return false;
    e.querySelectorAll('img').forEach(im => im.setAttribute('data-geo-seen','1'));
    return true;
}"""
# 读「新出现」且 src 已是微信图床的那张图(上传完成信号)。
# ⭐真站校准:微信 paste-file 上传后 src 是 **mmecoa.qpic.cn**(不是 mmbiz.qpic.cn!),
# 故按 qpic.cn / qlogo.cn 通配识别(含 mmbiz/mmecoa 等所有微信图床子域),漏 mmecoa 会误判上传失败丢图。
_READ_NEW_MMBIZ_JS = r"""(sel) => {
    const e = document.querySelector(sel);
    if (!e) return '';
    const im = [...e.querySelectorAll('img:not([data-geo-seen])')].find(x => /\.qpic\.cn|\.qlogo\.cn/.test(x.src||''));
    return im ? (im.src || '') : '';
}"""

_OVERALL_BODY_TIMEOUT_S = 60.0


class WeixinMpPublisher(ScaffoldPublisher):
    code = CODE
    name = "微信公众号"
    editor_url = _HOME_URL


    async def classify_post_submit_navigation(
        self, page: "Page", article: Article
    ) -> str | None:
        """Read-only check of a newly reached, fully loaded public article."""
        return await bk.classify_loaded_article_page(page, article.title, CODE)
    def desktop_editor_url(self, account: Account) -> str:
        # The authenticated console supplies a session-bound editor token.
        return _HOME_URL

    async def publish(
        self, page: "Page", account: Account, article: Article,
        opts: PublishOpts, on_step: "OnStep | None" = None,
    ) -> PublishResult:
        if opts.desktop_execution:
            raise PlatformDownError("桌面真实浏览器输入尚未完成，已在打开编辑器前停止")
        return await super().publish(page, account, article, opts, on_step)

    async def desktop_prepare_editor(self, page: "Page", account: Account) -> None:
        raise PlatformDownError("桌面真实浏览器输入尚未完成，已在打开编辑器前停止")

    async def check_health(self, page: "Page", account: Account) -> bool:
        """Verify the public-account console without opening a new article."""
        return await check_authenticated_shell(
            page,
            url=_HOME_URL,
            platform_name=self.name,
            auth_cookie_names=_AUTH_COOKIE_NAMES,
            login_url_markers=("/cgi-bin/login", "passport", "signin"),
            login_texts=("使用微信扫一扫", "扫码登录", "账号登录", "请重新登录"),
            shell_selectors=(
                "#js_side_menu",
                ".weui-desktop-layout__main",
                ".weui-desktop-menu",
            ),
            shell_texts=("新的创作", "内容与互动", "数据与增长", "公众号设置"),
            challenge_texts=("请完成安全验证", "验证后继续"),
        )

    async def open_editor(self, page: "Page", account: Account, article: Article | None) -> None:
        """先到首页拿登录态 token,再进图文编辑器;取不到 token 则停在首页供 devtest 留档。"""
        if getattr(page, "_geo_desktop_editor_prepared", False):
            if not await self._wait_for_editor_body(page, 10.0):
                raise PlatformDownError("公众号已准备的编辑器正文不可用")
            if article is not None and (
                article.cover_local_path or article.inline_images
            ) and not await self._wait_for_cover_control(page, 10.0):
                raise PlatformDownError("公众号已准备的编辑器封面控件不可用")
            return
        try:
            await page.goto(_HOME_URL, wait_until="commit", timeout=30000)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("打开公众号首页失败", detail=str(exc)) from exc
        try:
            await page.wait_for_load_state("load", timeout=20000)
        except Exception:  # noqa: BLE001
            pass
        token = await self._extract_token(page)
        if token:
            edit_url = _APPMSG_EDIT_TMPL.format(token=token)
            _log.info("公众号取到 token,进入图文编辑器")
            try:
                await page.goto(edit_url, wait_until="commit", timeout=30000)
                await page.wait_for_load_state("load", timeout=20000)
            except Exception:  # noqa: BLE001 编辑器加载慢不阻断,停当前页供留档
                pass
            # 微信编辑器由多个异步 chunk 挂载：正文 ProseMirror 与封面控件可能只成功一半。
            # 只等正文会让后续填表看似成功、封面按钮却永远不存在。首次填值前同时等待两者；
            # 任一未就绪只做一次受控 reload，再完整等待一轮。此时尚未填表/提交，可安全刷新。
            needs_cover = bool(
                getattr(article, "cover_local_path", "")
                or getattr(article, "inline_images", {})
            )
            body_ready = await self._wait_for_editor_body(page, 30.0)
            if not body_ready and await self._is_login_screen(page):
                raise LoginRequiredError("公众号登录已失效,请重新扫码登录")
            cover_ready = (
                not needs_cover
                or (body_ready and await self._wait_for_cover_control(page, 20.0))
            )
            if not body_ready or not cover_ready:
                _log.warning(
                    "公众号编辑器控件未完整挂载,受控刷新一次",
                    extra={"fields": {"body": body_ready, "cover": cover_ready}},
                )
                try:
                    await page.reload(wait_until="commit", timeout=30000)
                    try:
                        await page.wait_for_load_state("load", timeout=20000)
                    except Exception:  # noqa: BLE001 SPA load 不结束不阻断正文就绪轮询
                        pass
                except Exception as exc:  # noqa: BLE001 下方正文就绪门禁给出统一错误
                    _log.warning("公众号编辑器受控刷新失败", extra={"fields": {"error_type": type(exc).__name__}})
                if not await self._wait_for_editor_body(page, 45.0):
                    if await self._is_login_screen(page):
                        raise LoginRequiredError("公众号登录已失效,请重新扫码登录")
                    raise PlatformDownError("公众号编辑器白屏,刷新后正文仍未加载")
                if needs_cover and not await self._wait_for_cover_control(page, 30.0):
                    raise PlatformDownError("公众号编辑器刷新后封面控件仍未加载")
        else:
            if await self._is_login_screen(page):
                raise LoginRequiredError("公众号登录已失效,请重新扫码登录")
            raise PlatformDownError("公众号后台未提供编辑器 token")

    async def _wait_for_editor_body(self, page: "Page", timeout: float) -> bool:
        """Prefer Weixin's calibrated body, then use the shared safe detector."""
        if await bk.eval_script(
            page, None, default=False, _func=_FIND_BODY_JS, _arg=None
        ):
            self._body_editor = fk.DetectedEditor(
                kind="contenteditable",
                selector=_BODY_SEL,
                priority="platform_dedicated",
                frame_scope="main",
                tag_name="div",
                locator=None,
                root=page,
            )
            return True
        editor = await fk.resolve_body_editor(
            page,
            _BODY_FALLBACK_SELECTORS,
            timeout=max(0.0, timeout),
            marker=_BODY_MARKER,
        )
        if editor is None:
            self._body_editor = None
            return False
        try:
            secondary = bool(
                editor.locator is not None
                and await editor.locator.evaluate(_IS_SECONDARY_BODY_JS)
            )
        except Exception:  # noqa: BLE001 candidate detached while being safety-checked
            secondary = True
        if secondary:
            self._body_editor = None
            return False
        self._body_editor = editor
        return True

    def _body_target(self, page: "Page") -> tuple[object, str]:
        editor = getattr(self, "_body_editor", None)
        if isinstance(editor, fk.DetectedEditor):
            return editor.root, editor.selector
        return page, _BODY_SEL

    async def _wait_for_cover_control(self, page: "Page", timeout: float) -> bool:
        """等待封面入口挂载；正文与封面由不同异步模块渲染，必须分别门禁。"""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + max(0.0, timeout)
        while True:
            if await bk.eval_script(
                page,
                None,
                default=False,
                _func=r"""() => !!document.querySelector('.js_cover_btn,.select-cover__btn')""",
                _arg=None,
            ):
                return True
            if loop.time() >= deadline:
                return False
            await asyncio.sleep(0.8)

    async def _extract_token(self, page: "Page") -> str:
        """从当前 URL 或页面链接里抽登录态 token。"""
        cur = await bk.eval_script(page, "location.href", default="") or ""
        m = _TOKEN_RE.search(cur)
        if m:
            return m.group(1)
        href = await bk.eval_script(
            page,
            None,
            default="",
            _func=r"""() => { for (const a of document.querySelectorAll('a[href*="token="]')) { const m=(a.href||'').match(/[?&]token=(\d+)/); if(m) return m[1]; } return ''; }""",
            _arg=None,
        )
        return href if isinstance(href, str) else ""

    async def _is_login_screen(self, page: "Page") -> bool:
        """Detect the QR-login shell without retaining URL, DOM text or cookies."""
        path = str(getattr(page, "url", "") or "").split("?", 1)[0]
        if re.search(r"/login(?:/|$)|/passport(?:/|$)|/signin(?:/|$)", path, re.I):
            return True
        return bool(await bk.eval_script(page, None, default=False, _func=_LOGIN_SCREEN_JS, _arg=None, timeout=3.0))

    async def do_publish(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None",
    ) -> PublishResult:
        if getattr(opts, "desktop_execution", False):
            raise PlatformDownError("微信公众号封面与提交回读尚未完成原生迁移，已停止填写")
        # 1) 标题(textarea#title)。
        await self._step(on_step, "填标题")
        if getattr(opts, "desktop_execution", False):
            await self._fill_title(page, article.title or "", desktop_execution=True)
        else:
            await self._fill_title(page, article.title or "")

        # 2) 正文 + 内嵌图(ProseMirror 合成 paste;内嵌图先走 mmbiz 图床再原位换 URL)。
        await self._step(on_step, "填正文+内嵌图")
        if getattr(opts, "desktop_execution", False):
            await self._fill_body(page, article, on_step, desktop_execution=True)
        else:
            await self._fill_body(page, article, on_step)

        # 3) 封面(图文需封面;best-effort,失败不阻断 dry_run 主流程验证)。有指定封面、或正文有图(可走
        # 「从正文选择」)时都尝试设封面。整体套时间盒:封面在慢代理下最坏会两路径反复试,不限时会吃满外层 300s
        # 总超时致报「发文超时」,盖过更有用的诚实信号;超时即放弃封面(best-effort),让发表门禁红字诚实归类。
        if article.cover_local_path or (article.inline_images or {}):
            await self._step(on_step, "传封面")
            try:
                await asyncio.wait_for(self._upload_cover(page, article.cover_local_path), timeout=120.0)
            except asyncio.TimeoutError:
                _log.warning("封面流程整体超时(>120s)放弃,交发表门禁诚实归类", extra={"fields": {"stage": getattr(self, "_cover_stage", "")}})

        # 4) AI 生成声明(opts.declare_ai_generated 时勾选;通用兜底,绝不抛错挡发文)。
        await self.maybe_declare_ai(page, opts, on_step)

        # 4.5) 标题重断言:微信打开编辑器后会异步恢复上一篇草稿,可能在首次填标题之后把标题冲回空;
        # 正文/封面操作耗时给了恢复时机,故在发布前再断言一次标题(空了就重填)。
        if getattr(opts, "desktop_execution", False):
            await self._reassert_title(page, article.title or "", desktop_execution=True)
        else:
            await self._reassert_title(page, article.title or "")

        # 5) 发布 / dry_run:停在最后点发布前,只校验发布按钮在。
        if opts.dry_run:
            await self._step(on_step, "dry-run:校验发布按钮")
            if (
                (article.cover_local_path or (article.inline_images or {}))
                and not await self._cover_is_set(page)
            ):
                stage = getattr(self, "_cover_stage", "")
                crumb = f":{stage}" if stage else ""
                raise ContentRejectedError(f"dry-run 封面未设置成功{crumb}")
            if not await self._has_action_button(page, ("发表",)):
                raise PlatformDownError("dry-run 未找到发表按钮")
            return PublishResult(platform_post_id="dry-run")

        # 真发=「发表」(发表设置页确认弹窗的「发表」按钮,非群发,生成 mp.weixin.qq.com/s/ 永久链)。
        await self._step(on_step, "发表")
        return await self._real_publish(page, on_step, article.title)

    # ── 标题 ────────────────────────────────────────────────────────────────
    async def _fill_title(
        self, page: "Page", raw_title: str, *, desktop_execution: bool = False
    ) -> None:
        title = (raw_title or "").strip()[:64]
        if desktop_execution:
            field = page.locator(_TITLE_SEL)
            if await field.count() != 1 or not await field.is_visible():
                raise PlatformDownError("微信公众号标题框不唯一或不可见")
            await field.click()
            await page.keyboard.press("ControlOrMeta+a")
            await page.keyboard.insert_text(title)
            if (await field.input_value()).strip() != title:
                raise PlatformDownError("微信公众号标题原生输入未被编辑器接收")
            return
        # 用存在性判定(非可见性):微信标题 textarea 存在但可能被样式层覆盖/0 高,
        # wait_visible 会误判超时;JS 设值不依赖可见性。
        if not await bk.has_element(page, "css", _TITLE_SEL, "", 20.0):
            if await self._is_login_screen(page):
                raise LoginRequiredError("公众号登录已失效,请重新扫码登录")
            raise PlatformDownError("标题框(textarea#title)未出现")
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 12.0
        while True:
            res = await bk.eval_script(page, None, default="", _func=_SET_TITLE_JS, _arg=[_TITLE_SEL, title])
            if isinstance(res, str) and res.strip() == title:
                return
            if loop.time() > deadline:
                raise PlatformDownError(f"标题填充未达预期:实得 {res!r} 期望 {title!r}")
            await asyncio.sleep(0.5)

    async def _reassert_title(
        self, page: "Page", raw_title: str, *, desktop_execution: bool = False
    ) -> None:
        """发布前确认标题仍在(被草稿恢复冲空则重填);best-effort,不抛错。"""
        title = (raw_title or "").strip()[:64]
        if not title:
            return
        if desktop_execution:
            field = page.locator(_TITLE_SEL)
            if await field.count() != 1:
                raise PlatformDownError("微信公众号标题框已失效")
            if (await field.input_value()).strip() != title:
                await self._fill_title(page, title, desktop_execution=True)
            return
        cur = await bk.eval_script(
            page, None, default="", _arg=_TITLE_SEL,
            _func=r"""(sel) => { const e=document.querySelector(sel); return e ? (e.value||'') : ''; }""",
        )
        if isinstance(cur, str) and cur.strip() == title:
            return
        await bk.eval_script(page, None, default="", _func=_SET_TITLE_JS, _arg=[_TITLE_SEL, title])

    # ── 正文 ────────────────────────────────────────────────────────────────
    async def _fill_body(
        self, page: "Page", article: Article, on_step: "OnStep | None",
        *, desktop_execution: bool = False,
    ) -> None:
        """Prepare inline images once, then dispatch the body once before publish."""
        if desktop_execution:
            await self._fill_body_native(page, article)
            return
        if not await self._wait_for_editor_body(page, 12.0):
            raise PlatformDownError("正文编辑区(ProseMirror)未找到")
        authoritative_markdown = bk.strip_leading_title(article.content or "")
        html = await render_publish_body_html(page, authoritative_markdown)
        html = mdrender.apply_inline_style(
            await self._upload_and_rewrite_images(
                page, html, article.inline_images or {}, on_step
            )
        )

        async def render_from_authoritative(_source: str) -> str:
            return html

        async def clear() -> None:
            if not await self._wait_for_editor_body(page, 5.0):
                raise PlatformDownError("正文编辑区在自动修复期间丢失")
            await self._clear_body(page)


        async def clipboard_write(html: str) -> bool:
            root, selector = self._body_target(page)
            dispatched = await bk.synthetic_paste_html(root, selector, html)
            await asyncio.sleep(0.8)
            return dispatched

        async def exec_command_write(html: str) -> bool:
            root, selector = self._body_target(page)
            written = bool(
                await bk.eval_script(
                    root,
                    None,
                    default=False,
                    _arg=[selector, html],
                    _func=r"""(args) => {
                        const [sel, html] = args;
                        const e = document.querySelector(sel);
                        if (!e) return false;
                        e.focus();
                        const ok = document.execCommand('insertHTML', false, html);
                        e.dispatchEvent(new InputEvent('input', {bubbles:true, inputType:'insertFromPaste'}));
                        return !!ok;
                    }""",
                )
            )
            await asyncio.sleep(0.8)
            return written

        async def dom_input_write(html: str) -> bool:
            root, selector = self._body_target(page)
            written = bool(
                await bk.eval_script(
                    root,
                    None,
                    default=False,
                    _arg=[selector, html],
                    _func=r"""(args) => {
                        const [sel, html] = args;
                        const e = document.querySelector(sel);
                        if (!e) return false;
                        e.focus();
                        const range = document.createRange();
                        range.selectNodeContents(e);
                        range.deleteContents();
                        range.insertNode(range.createContextualFragment(html));
                        e.dispatchEvent(new InputEvent('input', {bubbles:true, inputType:'insertFromPaste'}));
                        e.dispatchEvent(new Event('change', {bubbles:true}));
                        return true;
                    }""",
                )
            )
            await asyncio.sleep(0.8)
            return written

        result = await bk.execute_body_write_repair(
            authoritative_source=authoritative_markdown,
            capability="rich",
            strategies=(
                bk.BodyWriteStrategy(
                    "clipboard_html",
                    render_from_authoritative,
                    clear,
                    clipboard_write,
                ),
                bk.BodyWriteStrategy(
                    "insert_html",
                    render_from_authoritative,
                    clear,
                    exec_command_write,
                ),
                bk.BodyWriteStrategy(
                    "dom_input_html",
                    render_from_authoritative,
                    clear,
                    dom_input_write,
                ),
            ),
        )
        if not result.dispatched:
            raise FormatRepairExhaustedError(
                "微信公众号三条安全正文写入路径均失败",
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
        self._expected_body_structure = result.expected_structure
        self._body_write_result = result

    async def _fill_body_native(self, page: "Page", article: Article) -> None:
        """Paste through Chrome's clipboard and keyboard; inspect the editor read-only."""
        if article.inline_images:
            raise PlatformDownError("微信公众号正文图片原生上传尚未完成，已停止填写")
        source = bk.strip_leading_title(article.content or "")
        html = mdrender.apply_inline_style(await render_publish_body_html(page, source))
        if re.search(r"<img\b", html, re.I):
            raise PlatformDownError("微信公众号正文图片原生上传尚未完成，已停止填写")
        candidates = []
        for frame in page.frames:
            fields = frame.locator('.ProseMirror[contenteditable="true"]')
            for index in range(await fields.count()):
                field = fields.nth(index)
                if await field.is_visible() and not await field.evaluate(_IS_SECONDARY_BODY_JS):
                    candidates.append(field)
        if len(candidates) != 1:
            raise PlatformDownError("微信公众号正文编辑区不唯一或不可见，已停止填写")
        field = candidates[0]
        parsed = urlparse(page.url)
        if parsed.scheme not in {"http", "https"} or not parsed.netloc:
            raise PlatformDownError("微信公众号编辑器来源不可验证")
        async with _NATIVE_CLIPBOARD_LOCK:
            await page.context.grant_permissions(
                ["clipboard-write"],
                origin=f"{parsed.scheme}://{parsed.netloc}",
            )
            try:
                ready = await page.evaluate(
                    """async html => {
                      if (!navigator.clipboard?.write || !window.ClipboardItem) return false;
                      try {
                        await navigator.clipboard.write([new ClipboardItem({
                          'text/html': new Blob([html], {type: 'text/html'}),
                          'text/plain': new Blob([new DOMParser().parseFromString(html,'text/html').body.textContent || ''], {type: 'text/plain'})
                        })]);
                        return true;
                      } catch (_) { return false; }
                    }""",
                    html,
                )
                if not ready:
                    raise PlatformDownError("微信公众号真实剪贴板不可用，已停止填写")
                await field.click()
                await page.keyboard.press("ControlOrMeta+a")
                await page.keyboard.press("Backspace")
                await page.keyboard.press("ControlOrMeta+v")
                actual = bk.summarize_html_structure(await field.inner_html())
                expected = bk.summarize_html_structure(html)
                if not bk.format_structure_preserved(expected, actual, "rich"):
                    raise FormatRepairExhaustedError("微信公众号正文真实粘贴未被编辑器接收")
            finally:
                await page.evaluate(
                    "async () => { try { await navigator.clipboard.writeText(''); } catch (_) {} }"
                )




    async def _clear_body(self, page: "Page") -> None:
        root, selector = self._body_target(page)
        cleared = await bk.eval_script(
            root, None, default=None, _arg=selector,
            # ProseMirror 删除全文后会留下 <p><br></p> 占位。共享修复器会把该段落视为
            # 非空结构并拒绝 fallback；在模型事件前归一成真正空 DOM。
            _func=r"""(sel) => {
                const e=document.querySelector(sel); if(!e) return false;
                try {
                    e.focus();
                    document.execCommand('selectAll',false,null);
                    document.execCommand('delete',false,null);
                    e.innerHTML='';
                    e.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'deleteContentBackward'}));
                    e.dispatchEvent(new Event('change',{bubbles:true}));
                    return true;
                } catch(x) { return false; }
            }""",
        )
        if not cleared:
            raise PlatformDownError("微信公众号正文编辑器无法清空")
        await asyncio.sleep(0.3)

    async def _upload_and_rewrite_images(
        self, page: "Page", html: str, inline: dict[str, str], on_step: "OnStep | None"
    ) -> str:
        """逐张内嵌图:paste File 进编辑器 → 微信上传 mmbiz → 读回 URL → 原位换 <img src=mmbiz>。"""
        local_by_src: dict[str, str] = {}
        for match in _HTML_IMG_TAG_RE.finditer(html):
            src_match = _IMG_SRC_RE.search(match.group(0))
            if not src_match or not src_match.group(1):
                raise PlatformDownError("微信公众号正文图片缺少 src")
            src = src_match.group(1)
            local = _resolve_inline_local(src, inline)
            if not local:
                raise PlatformDownError("微信公众号正文图片缺少可上传的本地文件")
            try:
                with open(local, "rb") as image:
                    image.read(1)
            except OSError as exc:
                raise PlatformDownError("微信公众号正文图片本地文件不可读") from exc
            local_by_src[src] = local

        uploaded: dict[str, str] = {}

        async def _repl(m: "re.Match") -> str:
            sm = _IMG_SRC_RE.search(m.group(0))
            local = local_by_src[sm.group(1)]
            url = uploaded.get(local)
            if url is None:
                url = await self._upload_inline(page, local)
                uploaded[local] = url
            if not url:
                raise PlatformDownError("微信公众号正文图片上传失败")
            return '<img src="' + mdrender.escape_html(url) + '" />'

        return await _async_sub(_HTML_IMG_TAG_RE, _repl, html)

    async def _upload_inline(self, page: "Page", local_path: str) -> str:
        try:
            with open(local_path, "rb") as f:
                data = f.read()
        except OSError as exc:
            _log.debug("读内嵌图失败", extra={"fields": {"path": local_path, "err": str(exc)}})
            return ""
        b64 = base64.b64encode(data).decode("ascii")
        mime = _mime_from_ext(local_path)
        name = PurePath(local_path).name
        # paste 前给已有图打标 → 之后只认新出现的那张(多图时防读回上一张 URL)。
        root, selector = self._body_target(page)
        await bk.eval_script(root, None, default=False, _func=_MARK_SEEN_IMG_JS, _arg=selector)
        try:
            await root.evaluate(_PASTE_IMAGE_JS, [selector, b64, mime, name])
        except Exception as exc:  # noqa: BLE001
            raise UnknownError("微信公众号正文图片 paste 结果不明，禁止再次派发") from exc
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 30.0  # 微信图床上传可能略慢
        while loop.time() < deadline:
            url = await bk.eval_script(root, None, default="", _func=_READ_NEW_MMBIZ_JS, _arg=selector)
            if isinstance(url, str) and (".qpic.cn" in url or ".qlogo.cn" in url):
                return url
            await asyncio.sleep(0.6)
        raise UnknownError("微信公众号正文图片上传结果不明，禁止再次派发")

    # ── 封面 ────────────────────────────────────────────────────────────────
    # 真站校准(account 24):封面无直接本地上传,流程为
    #   点封面按钮(.js_cover_btn)→「从图片库选择」→ 图片库弹窗(上传 input,accept 含 image/bmp,
    #   区别于正文图床 input)SetFiles → 等上传 →「下一步」裁剪 →「完成/确定」收尾。
    # 封面图床 input 用 accept 含 bmp 与正文 input(tpl_dropdown_menu_item,无 bmp)区分,绝不误传正文。
    _COVER_LIB_INPUT_SEL = "input[type='file'][accept*='bmp']"

    # 「从正文选择」弹窗里的正文图缩略图:ul.appmsg_content_img_list > li.appmsg_content_img_item
    # (缩略图是 span.appmsg_content_img 的 background-image,非 <img>;点 li 选中后「下一步」立即可点)。
    _CONTENT_IMG_ITEM_SEL = "li.appmsg_content_img_item"
    _MARK_FIRST_CONTENT_IMG_JS = r"""() => {
        const its = [...document.querySelectorAll('li.appmsg_content_img_item')]
            .filter(e => { const r = e.getBoundingClientRect(); return r.width > 20 && r.height > 20; });
        if (!its.length) return false;
        const t = its[0];
        try { t.scrollIntoView({block: 'center'}); } catch (e) {}
        t.setAttribute('data-geo-contentimg', '1');
        return true;
    }"""

    async def _upload_cover(self, page: "Page", cover_path: str) -> None:
        """封面(公众号发表强制要):**优先「从正文选择」**(正文图已上传 mmbiz CDN,代理下也快,点它当封面
        「下一步」立即可点,绕开「上传新封面图→等服务端慢慢生成缩略图」的代理瓶颈)→ 回退「从图片库选择」上传。

        ⭐根因(线上 4299 卡死):封面图经 filetransfer 上传成功(ret:0)进库,但代理慢时图片库弹窗里那张图
        **服务端缩略图迟迟没就绪→无法被选中→「下一步」永久置灰**→封面没设上→发表被「必须插入一张图片」拦。
        本机直连缩略图秒级就绪故能成、生产代理不成 = 时序。改走「从正文选择」用已就绪的正文图,彻底规避。
        （live 实证:从正文选择点第一张正文图→下一步 t=0 即可点→确认→.js_cover_preview_new 背景图为 mmbiz url。）

        命门:① popover 入口「从正文选择/从图片库选择」有多份(首图/方图卡),挑**可见**那个;且文案被隐藏
        span 污染不能用文本精确匹配,按稳定 class 点;② 全程 weui 按钮走真实 click(合成 .click() 落空);
        ③ 裁剪页「确认」在视口外,靠 Playwright locator.click 滚入点击;④ 跑完用**可靠信号** _cover_is_set
        验证(.js_cover_preview_new 可见且背景图是 http url),没设上换路径/重试。self._cover_stage 留痕便于排障。"""
        self._cover_stage = "进入封面流程"
        for attempt in range(2):
            # 路径A(主力):从正文选择——正文图已就绪,代理下也鲁棒。
            try:
                await self._cover_from_content(page)
            except Exception as exc:  # noqa: BLE001 best-effort,失败换路径
                self._cover_stage = f"{self._cover_stage} → 从正文选择异常:{exc}"
                _log.warning("封面·从正文选择异常", extra={"fields": {"err": str(exc), "stage": self._cover_stage, "attempt": attempt}})
            if await self._cover_is_set(page):
                # ⚠注意:路径A 用的是「正文首图」当封面,非调用方指定的 cover_local_path —— 这是为在慢代理下稳定
                # 出文而做的有意取舍(图片库上传封面在代理下缩略图不就绪会卡死);健康环境亦走此路径。
                _log.info("封面已设上(用正文首图,代理鲁棒路径;非指定封面图)", extra={"fields": {"attempt": attempt}})
                return
            # 路径A 没设上 → 进路径B 前无条件关掉残留的封面 popover /「选择图片」对话框,否则 _open_cover_panel
            # 再点封面按钮会把 popover toggle 关掉、或被残留遮罩拦住命中测试致路径B 立即失败(浪费本轮)。
            await self._dismiss_leftover_overlays(page)
            # 路径B(回退):正文无图/从正文选择失败时,从图片库上传指定封面图。
            if cover_path:
                try:
                    await self._run_cover_flow(page, cover_path)
                except Exception as exc:  # noqa: BLE001
                    self._cover_stage = f"{self._cover_stage} → 图片库异常:{exc}"
                    _log.warning("封面·图片库流程异常", extra={"fields": {"err": str(exc), "stage": self._cover_stage, "attempt": attempt}})
                if await self._cover_is_set(page):
                    _log.info("封面已设上(图片库,已验证 .js_cover_preview_new 背景图)", extra={"fields": {"attempt": attempt}})
                    return
            self._cover_stage = f"封面未设上(第{attempt + 1}次):{self._cover_stage}"
            _log.warning("封面流程走完但未设上", extra={"fields": {"stage": self._cover_stage, "attempt": attempt}})
            await self._dismiss_leftover_overlays(page)  # 关残留封面/裁剪弹层,准备重试
            await asyncio.sleep(1.2)
        _log.warning("封面最终未设上(发表时微信会以「必须插入一张图片」拦下)", extra={"fields": {"stage": self._cover_stage}})

    async def _cover_from_content(self, page: "Page") -> bool:
        """从正文已插入的图片里选第一张当封面(主力路径,代理下鲁棒)。返回是否走完一趟(真设上由 _cover_is_set 判)。

        流程(live 实证):开封面面板 → 点可见「从正文选择」(js_selectCoverFromContent)→ 弹「选择图片」
        (请从正文插入的图片…中选择封面)→ 点第一张 li.appmsg_content_img_item 选中 → 「下一步」(正文图已就绪
        立即可点)→ 裁剪页「确认」。正文无图时入口不可见/弹窗无缩略图,返回 False 交回退路径。"""
        if not await self._open_cover_panel(page):
            self._cover_stage = "封面按钮(.js_cover_btn/.select-cover__btn)未找到"
            return False
        self._cover_stage = "已开封面面板,待点「从正文选择」"
        if not await self._click_visible_class(page, "js_selectCoverFromContent"):
            self._cover_stage = "「从正文选择」入口不可见(正文可能无图)"
            return False
        self._cover_stage = "已点「从正文选择」,待「选择图片」弹窗出正文图缩略图"
        if not await bk.has_element(page, "css", self._CONTENT_IMG_ITEM_SEL, "", 8.0):
            self._cover_stage = "从正文选择弹窗无正文图缩略图(正文图未就绪?)"
            await self._dismiss_leftover_overlays(page)  # 关空弹窗,避免遮挡回退路径(从图片库选择)
            return False
        if not await bk.eval_script(page, None, default=False, _func=self._MARK_FIRST_CONTENT_IMG_JS, _arg=None):
            self._cover_stage = "未标到正文图缩略图"
            return False
        try:
            await page.locator('[data-geo-contentimg="1"]').first.click(timeout=6000)
        except Exception as exc:  # noqa: BLE001
            self._cover_stage = f"点正文图缩略图失败:{exc}"
            return False
        self._cover_stage = "已选正文图,待「下一步」"
        await asyncio.sleep(0.8)
        await self._wait_and_click_next(page, 15.0)  # 正文图已就绪,「下一步」立即可点
        self._cover_stage = "已点「下一步」,进裁剪页"
        await asyncio.sleep(2.0)  # 等裁剪器把图渲染就绪
        await self._wait_and_click_cover_confirm(page, 15.0)  # 等「确认」出现再点(裁剪页就绪)
        self._cover_stage = "已点「确认」(从正文选择走完)"
        await asyncio.sleep(1.5)
        return True

    async def _click_visible_class(self, page: "Page", cls: str) -> bool:
        """按 class 点**可见**元素(同名 class 可能有多份隐藏副本,getBoundingClientRect 判可见挑出真元素;
        offsetParent 对 position:fixed 元素为 null 不可用)+ Playwright 真实 click(weui 合成 click 落空)。"""
        # 打标前先清旧标(上轮失败可能残留 data-geo-vc),保证 locator(...).first 唯一命中本次元素。
        marked = await bk.eval_script(
            page, None, default=False, _arg=cls,
            _func=r"""(cls) => { document.querySelectorAll('[data-geo-vc]').forEach(e=>e.removeAttribute('data-geo-vc')); const el=[...document.getElementsByClassName(cls)].find(e=>{const r=e.getBoundingClientRect();return r.width>2&&r.height>2;}); if(!el) return false; try{el.scrollIntoView({block:'center'});}catch(e){} el.setAttribute('data-geo-vc','1'); return true; }""",
        )
        if not marked:
            return False
        try:
            await page.locator('[data-geo-vc="1"]').first.click(timeout=6000)
            return True
        except Exception:  # noqa: BLE001
            return False
        finally:
            # 成功/失败都清标,避免残留干扰下一轮(失败残留会让下轮 .first 命中失效旧元素致点击超时)。
            await bk.eval_script(page, None, _arg=None, _func=r"""()=>{document.querySelectorAll('[data-geo-vc]').forEach(e=>e.removeAttribute('data-geo-vc'));}""")

    async def _wait_and_click_cover_confirm(self, page: "Page", timeout: float) -> bool:
        """轮询等裁剪页「确认」出现再点(裁剪器渲染需时间;过早点会落空)。返回是否点到。"""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            if await self._mark_click_cover_confirm(page):
                return True
            await asyncio.sleep(0.6)
        return False

    async def _run_cover_flow(self, page: "Page", cover_path: str) -> None:
        """单趟封面流程(真站 live 实证):开面板 →「从图片库选择」→ 图片库弹窗 bmp input 塞图 → 下一步 → 确认。

        每步失败 raise(由 _upload_cover 捕获并据 _cover_is_set 决定是否重试);self._cover_stage 标止步点。"""
        if not await self._open_cover_panel(page):
            self._cover_stage = "封面按钮(.js_cover_btn/.select-cover__btn)未找到"
            raise RuntimeError(self._cover_stage)
        self._cover_stage = "已开封面面板,待点「从图片库选择」"
        if not await self._real_click_text(page, "从图片库选择"):
            self._cover_stage = "「从图片库选择」未点到(文案/入口漂移)"
            raise RuntimeError(self._cover_stage)
        self._cover_stage = "已点「从图片库选择」,待图片库弹窗(mp-image-dialog)出上传 input"
        await asyncio.sleep(2.0)
        if not await bk.has_element(page, "css", self._COVER_LIB_INPUT_SEL, "", 8.0):
            self._cover_stage = f"图片库上传 input 未出现(选择器 {self._COVER_LIB_INPUT_SEL})"
            raise RuntimeError(self._cover_stage)
        await bk.set_files_on_input(page, self._COVER_LIB_INPUT_SEL, cover_path)
        self._cover_stage = "已塞图,等上传+自动选中"
        await asyncio.sleep(3.5)  # 等上传完成(图入库 + 自动选中 →「下一步」变可点)
        await self._wait_and_click_next(page, 25.0)  # 下一步进「编辑封面」裁剪页
        self._cover_stage = "已点「下一步」,进裁剪页"
        await asyncio.sleep(2.5)  # 给裁剪器首屏加载时间；慢线路下仍需继续轮询按钮
        # 图片库上传后的裁剪器会先显示白屏/加载圈。旧实现仅查一次「确认」且忽略
        # False，导致按钮尚未出现时也误记为“已点击”，随后关闭弹层并留下空封面。
        # 必须等到真实按钮出现且 Playwright 点击成功，才能宣称流程完成。
        if not await self._wait_and_click_cover_confirm(page, 25.0):
            self._cover_stage = "编辑封面加载完成前未找到/未点到「确认」"
            raise RuntimeError(self._cover_stage)
        self._cover_stage = "已点「确认」(封面流程走完)"
        await asyncio.sleep(2.0)

    async def _cover_is_set(self, page: "Page") -> bool:
        """可靠判定封面是否真设上:.js_cover_preview_new 可见且背景图是真实 http url(mmbiz)。

        真站 live 实证:未设=display:none + 空 bg;设上=display:block + background-image: url(https://mmbiz…)。
        ⚠占位 span「拖拽或选择封面」即便封面已设仍 display:block,不可作判据(旧注释教训);本信号才可靠。"""
        return bool(await bk.eval_script(
            page, None, default=False, _arg=None,
            _func=r"""() => { const p=document.querySelector('.js_cover_preview_new'); if(!p) return false; const bg=(p.style.backgroundImage||'')+' '+((window.getComputedStyle&&getComputedStyle(p).backgroundImage)||''); return p.offsetParent!==null && /https?:\/\//.test(bg); }""",
        ))

    async def _open_cover_panel(self, page: "Page") -> bool:
        # ⚠合成 .click() 对 weui 封面按钮常落空 → JS 标记 + Playwright 真实 click。
        marked = await bk.eval_script(
            page, None, default=False, _arg=None,
            _func=r"""() => { const b=document.querySelector('.js_cover_btn,.select-cover__btn'); if(!b) return false; try{b.scrollIntoView({block:'center'});}catch(e){} b.setAttribute('data-geo-coverbtn','1'); return true; }""",
        )
        if not marked:
            return False
        try:
            await page.locator('[data-geo-coverbtn="1"]').first.click(timeout=6000)
        except Exception:  # noqa: BLE001
            return False
        await asyncio.sleep(1.8)
        return True

    # 定位「群发通知」weui 开关:真态在隐藏 input[type=checkbox].checked 里(label 的 _loading/_checked class 不可靠);
    # 打标 label(供 Playwright 点击切换)。返回 'on'/'off'/'disabled'/'none'。
    _MASS_SWITCH_STATE_JS = r"""() => {
        const sws = [...document.querySelectorAll('.weui-desktop-switch')];
        const sw = sws.find(s => {
            let r = s.closest('[class*=item],[class*=setting],[class*=row],div');
            for (let i = 0; i < 4 && r; i++) { if (/群发通知/.test(r.innerText || '')) return true; r = r.parentElement; }
            return false;
        });
        if (!sw) return 'none';
        sw.setAttribute('data-geo-mass', '1');
        const inp = sw.querySelector('input[type=checkbox]');
        if (inp && inp.disabled) return 'disabled';
        if (inp) return inp.checked ? 'on' : 'off';
        return /_checked/i.test(String(sw.className)) ? 'on' : 'off';
    }"""

    async def _ensure_mass_send_off(self, page: "Page") -> bool:
        """关闭发表弹窗「群发通知」开关(真态读隐藏 input.checked)。等开关从 disabled(拉额度中)恢复,
        若 on 则真实点 label 切到 off,校验 input.checked=false。关成功/本就 off→True;关不掉→False(防误群发)。"""
        state = "disabled"
        for _ in range(30):  # 等 ~18s 额度拉完(input 从 disabled 恢复;容器拉群发额度较慢)
            state = await bk.eval_script(page, None, default="none", _arg=None, _func=self._MASS_SWITCH_STATE_JS)
            if state not in ("disabled", "loading"):
                break
            await asyncio.sleep(0.6)
        if state == "off":
            return True
        if state != "on":
            return False  # disabled/none → 关不掉,防误群发
        for _ in range(3):
            try:
                await page.locator('[data-geo-mass="1"]').first.click(timeout=4000)
            except Exception:  # noqa: BLE001
                pass
            await asyncio.sleep(1.0)
            if (await bk.eval_script(page, None, default="none", _arg=None, _func=self._MASS_SWITCH_STATE_JS)) == "off":
                return True
        return False

    async def _real_click_text(self, page: "Page", text: str) -> bool:
        """JS 标记可点元素(trim 文本==text,允许有 icon 子元素,取最小者)+ Playwright 真实 click。
        ⚠不能要求叶子(childElementCount===0):如 <a><i>icon</i>从正文选择</a> 文本是直接文本节点、非叶子元素。"""
        marked = await bk.eval_script(
            page, None, default=False, _arg=text,
            _func=r"""(t) => { const cands=[...document.querySelectorAll('button,a,li,label,[role=button],span,div')].filter(e=>e.offsetParent!==null && (e.textContent||'').trim()===t); if(!cands.length) return false; cands.sort((a,b)=>a.querySelectorAll('*').length-b.querySelectorAll('*').length); const b=cands[0]; const tgt=b.closest('button,a,li,label,[role=button]')||b; try{tgt.scrollIntoView({block:'center'});}catch(e){} tgt.setAttribute('data-geo-rct','1'); return true; }""",
        )
        if not marked:
            return False
        try:
            await page.locator('[data-geo-rct="1"]').first.click(timeout=6000)
            await bk.eval_script(page, None, _arg=None, _func=r"""()=>{const e=document.querySelector('[data-geo-rct]');if(e)e.removeAttribute('data-geo-rct');}""")
            return True
        except Exception:  # noqa: BLE001
            return False

    async def _mark_click_cover_confirm(self, page: "Page") -> bool:
        """裁剪页「确认」:JS 标记可见叶子「确认」按钮 → Playwright 真实 click。返回是否点击成功。"""
        marked = await bk.eval_script(
            page, None, default=False, _arg=None,
            _func=r"""() => { const b=[...document.querySelectorAll('button,a,[role=button]')].find(e=>e.offsetParent!==null && (e.textContent||'').trim()==='确认'); if(!b) return false; try{b.scrollIntoView({block:'center'});}catch(e){} b.setAttribute('data-geo-cover-ok','1'); return true; }""",
        )
        if not marked:
            return False
        try:
            await page.locator('[data-geo-cover-ok="1"]').first.click(timeout=6000)
            return True
        except Exception:  # noqa: BLE001
            return False

    async def _wait_and_click_next(self, page: "Page", timeout: float) -> None:
        """轮询「下一步」可点并点击(上传完成后才可点)。"""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            res = await bk.eval_script(
                page, None, default="", _arg=None,
                _func=r"""() => { const b=[...document.querySelectorAll('button,a,[role=button]')].find(e=>e.offsetParent!==null && (e.textContent||'').trim()==='下一步'); if(!b) return 'none'; const dis=b.disabled||/disabled/i.test(String(b.className))||b.getAttribute('aria-disabled')==='true'; if(dis) return 'disabled'; b.click(); return 'clicked'; }""",
            )
            if res == "clicked":
                return
            await asyncio.sleep(0.8)

    async def _click_text(self, page: "Page", texts: list[str]) -> bool:
        return bool(await bk.eval_script(
            page, None, default=False, _arg=texts,
            _func=r"""(texts) => { const b=[...document.querySelectorAll('*')].find(e=>e.childElementCount===0 && e.offsetParent!==null && texts.includes((e.textContent||'').trim())); if(!b) return false; b.click(); return true; }""",
        ))

    async def _dismiss_leftover_overlays(self, page: "Page") -> None:
        """best-effort 关掉残留的封面/裁剪类弹层(图片库/编辑封面),避免其遮挡底部「发表」按钮。
        只针对含"封面/裁剪/图片库"字样的弹层点其「取消/关闭/×」,绝不动正文编辑器或发表确认弹窗。绝不抛错。"""
        try:
            for _ in range(3):
                closed = await bk.eval_script(
                    page, None, default=False, _arg=None,
                    _func=r"""() => {
                        const masks=[...document.querySelectorAll('.weui-desktop-dialog,.weui-desktop-mask,[class*=dialog],[class*=modal]')]
                            .filter(m=>m.offsetParent!==null);
                        for (const m of masks) {
                            const txt=(m.innerText||'');
                            if (!/封面|裁剪|图片库|编辑封面/.test(txt)) continue;        // 只关封面/裁剪类
                            if (/^[\s\S]{0,400}$/.test(txt) && /发表确认|群发通知/.test(txt)) continue; // 别误关发表确认弹窗
                            const btn=[...m.querySelectorAll('button,a,[role=button],i,.weui-desktop-dialog__close,[class*=close]')]
                                .find(e=>{const t=(e.textContent||'').trim();return e.offsetParent!==null && (t==='取消'||t==='关闭'||/close/i.test(String(e.className)));});
                            if (btn){ try{btn.click();}catch(e){} return true; }
                        }
                        return false;
                    }""",
                )
                if not closed:
                    break
                await asyncio.sleep(0.6)
        except Exception:  # noqa: BLE001 清理是 best-effort,绝不挡发表
            pass

    # ── 真发(发表,非群发)────────────────────────────────────────────────────
    async def _click_initial_publish(
        self, page: "Page", on_step: "OnStep | None",
        arm_receipt_watch: "Callable[[], None] | None" = None,
    ) -> None:
        """Persist the single-submit latch before the first publish-labelled click."""
        if getattr(self, "_initial_publish_attempted", False):
            raise UnknownError("底部「发表」已尝试，禁止再次点击")
        # Set the in-memory latch before persistence or click.  Either operation
        # may time out after taking effect, so this invocation must never retry.
        self._initial_publish_attempted = True
        if on_step is None:
            raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
        try:
            await on_step("提交微信公众号最终发表", SUBMIT_STATE_FINAL_STARTED)
        except Exception as exc:  # noqa: BLE001 严格检查点失败必须阻止点击
            raise PlatformDownError(
                "最终提交检查点未能持久化，已阻止真实发布", detail=str(exc)
            ) from exc
        if arm_receipt_watch is not None:
            arm_receipt_watch()
        try:
            # Exactly one Playwright click.  A timeout may mean the browser delivered
            # the event, so normal→force→JS fallbacks would risk duplicate submission.
            bk.note_final_publish_click(page)
            await page.locator('[data-geo-pub="1"]').first.click(timeout=10000)
            bk.note_final_publish_click_completed(page)
        except Exception as exc:  # noqa: BLE001
            raise UnknownError("底部「发表」点击结果不明", detail=str(exc)) from exc

    async def _click_dialog_publish(
        self, page: "Page", on_step: "OnStep | None",
        publish_started: "Callable[[], bool] | None" = None,
    ) -> bool:
        """Click one dialog continuation after the durable final-submit latch."""
        if publish_started is not None and publish_started():
            return False
        if getattr(self, "_dialog_publish_attempted", False):
            raise UnknownError("发表确认 continuation 已尝试，禁止再次点击")
        self._dialog_publish_attempted = True
        if on_step is None:
            raise UnknownError("最终提交后缺少确认 continuation 回调")
        try:
            await on_step("确认微信公众号发表", "final_submit_continuation")
        except Exception as exc:  # noqa: BLE001 最终检查点已持久化，后续不确定性必须 unknown
            raise UnknownError(
                "发表确认 continuation 未能持久化", detail=str(exc)
            ) from exc
        if publish_started is not None and publish_started():
            return False
        try:
            bk.note_final_publish_click(page)
            await page.locator('[data-geo-dlgpub="1"]').first.click(timeout=6000)
            bk.note_final_publish_click_completed(page)
        except Exception as exc:  # noqa: BLE001 最终检查点后严禁再次点击
            raise UnknownError("发表确认弹窗「发表」点击结果不明", detail=str(exc)) from exc
        return True

    async def _click_usage_declaration(
        self, page: "Page", on_step: "OnStep | None",
        publish_started: "Callable[[], bool] | None" = None,
    ) -> str:
        """只在唯一的《使用声明》弹窗内点一次；点击前持久化 continuation。"""
        if publish_started is not None and publish_started():
            return "submitted"
        state = await bk.eval_script(
            page,
            None,
            default="none",
            _arg=None,
            _func=_MARK_USAGE_DECLARATION_JS,
        )
        if publish_started is not None and publish_started():
            return "submitted"
        if state == "none":
            return "none"
        bk.require_publish_confirmation()
        if state != "ready":
            raise UnknownError("《使用声明》弹窗定位不唯一，已禁止点击")
        if getattr(self, "_usage_declaration_attempted", False):
            raise UnknownError("《使用声明》 continuation 已尝试，禁止再次点击")
        # 先置位：即使持久化回调或 Playwright click 超时，同一流程也不会再点。
        self._usage_declaration_attempted = True
        if on_step is None:
            raise UnknownError("最终提交后缺少《使用声明》 continuation 回调")
        try:
            await on_step("同意微信公众号使用声明", "final_submit_continuation")
        except Exception as exc:  # noqa: BLE001 检查点不确定时严禁点击
            raise UnknownError(
                "《使用声明》 continuation 未能持久化", detail=str(exc)
            ) from exc
        if publish_started is not None and publish_started():
            return "submitted"
        try:
            await page.locator('[data-geo-usage-declaration="1"]').first.click(
                timeout=6000
            )
        except Exception as exc:  # noqa: BLE001 点击可能已送达，禁止再试
            raise UnknownError(
                "《使用声明》「同意以上声明」点击结果不明", detail=str(exc)
            ) from exc
        return "clicked"

    async def _click_secondary_publish_confirmation(
        self,
        page: "Page",
        on_step: "OnStep | None",
        timeout: float = 6.0,
        publish_started: "Callable[[], bool] | None" = None,
    ) -> str:
        """只在可见弹窗内点一次二次确认；点击前持久化 continuation。"""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + max(0.0, timeout)
        while True:
            if publish_started is not None and publish_started():
                return "submitted"
            state = await bk.eval_script(
                page,
                None,
                default="none",
                _arg=None,
                _func=r"""() => {
                    const visible = (e) => { const r=e.getBoundingClientRect(); return r.width>2 && r.height>2; };
                    document.querySelectorAll('[data-geo-secondary-publish="1"]').forEach(e => e.removeAttribute('data-geo-secondary-publish'));
                    const raw=[...document.querySelectorAll('.weui-desktop-dialog,[role="dialog"],[aria-modal="true"],[class*="modal-dialog"]')].filter(visible);
                    const dialogs=raw.filter(d => !raw.some(child => child !== d && d.contains(child)));
                    const candidates=[];
                    let blocked=false;
                    for (const d of dialogs) {
                        const txt=(d.innerText||'').replace(/\s+/g,'');
                        if (/已开启群发通知|确认群发|群发给.{0,6}粉丝/.test(txt)) return 'mass';
                        if (/微信验证|扫码后.{0,6}管理员|管理员.{0,4}验证|扫码验证/.test(txt)) return 'security';
                        if (!/发表|发布|服务号主页/.test(txt)) continue;
                        const buttons=[...d.querySelectorAll('button,a,[role=button],.weui-desktop-btn')].filter(visible);
                        const actions=buttons.filter(e=>['继续发表','确定发表','确认'].includes((e.textContent||'').trim()));
                        if (actions.length === 1) candidates.push(actions[0]);
                        else if (actions.length > 1 || /继续发表|确定发表|发表后.{0,12}服务号主页/.test(txt)) blocked=true;
                    }
                    if (candidates.length === 1 && !blocked) {
                        candidates[0].setAttribute('data-geo-secondary-publish','1');
                        return 'ready';
                    }
                    return (blocked || candidates.length > 1) ? 'blocked' : 'none';
                }""",
            )
            if publish_started is not None and publish_started():
                return "submitted"
            if state == "mass":
                raise ContentRejectedError(
                    "「群发通知」未能关闭,为防误群发已中止发表(请人工核对开关)"
                )
            if state == "security":
                raise LoginRequiredError(
                    "公众号发表需管理员微信扫码验证(微信安全策略,新设备/IP 触发的外部人工步骤),自动化无法完成"
                )
            if state == "blocked":
                bk.require_publish_confirmation()
                raise UnknownError("公众号二次发表确认已出现,但未找到可点击的确认按钮")
            if state == "ready":
                bk.require_publish_confirmation()
                if getattr(self, "_secondary_publish_attempted", False):
                    raise UnknownError("二次发表确认 continuation 已尝试，禁止再次点击")
                self._secondary_publish_attempted = True
                if on_step is None:
                    raise UnknownError("最终提交后缺少二次确认 continuation 回调")
                try:
                    await on_step(
                        "确认微信公众号二次发表", "final_submit_continuation"
                    )
                except Exception as exc:  # noqa: BLE001 continuation 不确定时严禁点击
                    raise UnknownError(
                        "二次确认 continuation 未能持久化", detail=str(exc)
                    ) from exc
                if publish_started is not None and publish_started():
                    return "submitted"
                try:
                    bk.note_final_publish_click(page)
                    await page.locator('[data-geo-secondary-publish="1"]').first.click(timeout=6000)
                    bk.note_final_publish_click_completed(page)
                except Exception as exc:  # noqa: BLE001 已进入最终流程,失败必须 unknown 且禁重试
                    raise UnknownError("公众号二次发表确认点击失败", detail=str(exc)) from exc
                return "clicked"
            if loop.time() >= deadline:
                return "none"
            await asyncio.sleep(0.5)

    async def _wait_for_publish_receipt(
        self, page: "Page", captured: dict[str, object], timeout: float = 45.0
    ) -> None:
        """只认本次发表接口业务码；页面导航/全局文案永远不能作为成功信号。"""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + max(0.0, timeout)
        while True:
            ret = captured.get("ret")
            if ret == 0:
                return
            if ret is not None:
                raise ContentRejectedError(
                    f"公众号发表被拒(base_resp.ret={ret} {captured.get('err') or ''})"
                )
            if await bk.eval_script(
                page,
                None,
                default=False,
                _arg=None,
                _func=r"""()=>/微信验证|扫码后.{0,6}管理员|管理员.{0,4}验证|扫码验证/.test(document.body?document.body.innerText:'')""",
            ):
                raise LoginRequiredError(
                    "公众号发表需管理员微信扫码验证(微信安全策略,新设备/IP 触发的外部人工步骤),自动化无法完成"
                )
            if await bk.eval_script(
                page,
                None,
                default=False,
                _arg=None,
                _func=r"""()=>/请.{0,4}选择封面|请上传封面|封面图.{0,4}不能为空|请先选择封面|请添加封面/.test(document.body?document.body.innerText:'')""",
            ):
                raise ContentRejectedError("发表被拦:未设封面图(公众号要求封面),不重试")
            if await bk.eval_script(
                page,
                None,
                default=False,
                _arg=None,
                _func=r"""()=>/内容含有.{0,8}违规|存在敏感|不能发表|发表失败|超过.{0,6}上限|今日.{0,6}次数/.test(document.body?document.body.innerText:'')""",
            ):
                raise ContentRejectedError("发表被平台拒(违规/敏感/次数上限),不重试")
            if loop.time() >= deadline:
                raise UnknownError("最终发表后未取得本次发表接口回执,禁止自动重试")
            await asyncio.sleep(1.0)

    async def _verify_published_entry(
        self, page: "Page", title: str, token: str, timeout: float = 45.0
    ) -> tuple[str, str]:
        """Deprecated: management/history pages are never submit evidence."""
        del page, title, token, timeout
        raise UnknownError("禁止通过微信公众号已发表列表推断本次成功")
        """Legacy unreachable implementation kept for patch compatibility."""
        """在已发表列表按当前标题取得永久链和稳定标识；缺一律 unknown。"""
        clean_title = (title or "").strip()
        if not clean_title:
            raise UnknownError("文章标题为空,无法核对微信公众号已发表列表")
        loop = asyncio.get_event_loop()
        deadline = loop.time() + max(0.0, timeout)
        while True:
            link = await self._extract_published_link(page, clean_title, token)
            post_id = _published_post_id(link)
            if link and post_id:
                return link, post_id
            if loop.time() >= deadline:
                raise UnknownError(
                    "发表接口返回成功,但微信公众号已发表列表未找到当前文章永久链接;可能仅保存为草稿,禁止自动重试"
                )
            await asyncio.sleep(3.0)

    async def _real_publish(
        self, page: "Page", on_step: "OnStep | None", title: str
    ) -> PublishResult:
        """公众号真发=「发表」(生成 mp.weixin.qq.com/s/ 永久链,不群发推送给粉丝)。

        流程(account 24 真站):点底部「发表」→ 弹确认弹窗(内含「发表」+「取消」)→ 点弹窗「发表」真提交。
        ⭐单发安全(铁律:绝不重发):订阅发表 API,见到提交即绝不再点;弹窗「发表」只点一次。
        未设封面/校验不过 → 公众号拦；成功后仅从本次导航获取可选永久链。
        """
        # 本次真发流程的不可逆 continuation 闩锁。
        self._initial_publish_attempted = False
        self._usage_declaration_attempted = False
        self._dialog_publish_attempted = False
        self._secondary_publish_attempted = False
        # ⭐防遮挡:封面/裁剪流程是 best-effort,若中途异常退出可能残留图片库/裁剪弹层盖住底部「发表」,
        # 致点击命中测试失败(实测 "底部「发表」点击失败" 的高频诱因)。发表前先收掉非发表确认的遗留弹层。
        await self._dismiss_leftover_overlays(page)

        # ⭐诚实成败:绝不靠"提交请求发出"判成功(腾讯系业务失败常 HTTP200+base_resp.ret!=0)。
        # 监听发表提交 API,异步读响应体解析 base_resp.ret:ret==0=权威成功;ret!=0=业务失败(诚实归 content_rejected)。
        captured: dict[str, object] = {
            "ret": None, "err": "", "raw": "", "url": "",
            "armed": False, "request_seen": False,
        }
        publish_requests: dict[int, object] = {}
        token = await self._extract_token(page)

        def _publish_started() -> bool:
            return captured["request_seen"] is True

        def _arm_receipt_watch() -> None:
            captured["armed"] = True

        def _watch_request(req) -> None:
            if captured["armed"] is not True:
                return
            try:
                u = req.url or ""
                method = req.method
                post_data = req.post_data or ""
            except Exception:  # noqa: BLE001
                return
            if urlparse(u).hostname != "mp.weixin.qq.com" or method != "POST":
                return
            if _looks_like_publish_submit(u, post_data):
                publish_requests[id(req)] = req
                captured["request_seen"] = True

        async def _read_submit_result(resp) -> None:
            try:
                body = await resp.text()
            except Exception:  # noqa: BLE001 导航/释放后取不到 body
                return
            captured["raw"] = (body or "")[:300]
            try:
                j = json.loads(body)
            except (json.JSONDecodeError, TypeError):
                return
            br = j.get("base_resp") if isinstance(j, dict) else None
            ret = (br or {}).get("ret") if isinstance(br, dict) else None
            if ret is None and isinstance(j, dict):
                ret = j.get("ret")
            if ret is not None:
                try:
                    captured["ret"] = int(ret)
                except (TypeError, ValueError):
                    return
                captured["err"] = str((br or {}).get("err_msg") or (j.get("err_msg") if isinstance(j, dict) else "") or "")

        def _watch(resp) -> None:
            try:
                u = resp.url or ""
                req = resp.request
                m = req.method
                post_data = req.post_data or ""
            except Exception:  # noqa: BLE001
                return
            if urlparse(u).hostname != "mp.weixin.qq.com" or m != "POST":
                return
            # Only the matching request observed after the durable checkpoint is
            # this attempt's receipt; a delayed old response cannot count.
            if publish_requests.get(id(req)) is req and _looks_like_publish_submit(u, post_data):
                captured["url"] = u
                asyncio.ensure_future(_read_submit_result(resp))

        request_listening = False
        response_listening = False
        try:
            # 1) 解析底部「发表」按钮。此阶段只标记、滚动和检查可操作性，不点击。
            state = "none"
            for _ in range(30):
                state = await bk.eval_script(
                    page, None, default="none", _arg=None, _func=_MARK_PUBLISH_BTN_JS,
                )
                if state == "ready":
                    break
                await asyncio.sleep(0.8)
            if state != "ready":
                raise PlatformDownError(
                    f"底部「发表」按钮未就绪(state={state}),未进入最终提交"
                )
            _log.info("底部发表按钮就绪态", extra={"fields": {"state": state}})


            # 首次带「发表」语义的动作前监听请求与响应；该动作可能直接提交。
            page.on("request", _watch_request)
            request_listening = True
            page.on("response", _watch)
            response_listening = True
            # 最终检查点先持久化；首次「发表」只允许一次 Playwright click。
            try:
                await self._click_initial_publish(page, on_step, _arm_receipt_watch)
            except UnknownError:
                if not _publish_started():
                    raise
                # A lost click acknowledgement does not erase an observed final
                # request. Wait for its business result without another click.
            # 2) 点底部「发表」后先跑发文前检测(checkaipic/check_music,按钮转圈),检测过弹「发表」确认弹窗
            # (内含「群发通知」开关 + 发表/取消)。轮询最多 ~24s 等弹窗(检测较慢)。
            dlg_marked = False
            for _ in range(30):
                if _publish_started():
                    break
                await asyncio.sleep(0.8)
                if _publish_started():
                    break
                # ⭐首次发布拦路弹窗:微信《使用声明》"温馨提示"(点「发表」后先弹这个,挡在发表确认弹窗之前;
                #   一次性法律声明,同意后该账号不再出现)。不点掉则发表确认弹窗永不出现 → 误报"未找到发表确认
                #   弹窗"(真站实证:调试包 4677,account 295「牛潮观市」首次发文;截图为"腾讯提醒你…请阅读并
                #   同意本声明"+「同意以上声明/取消」)。_real_click_text 精确匹配按钮文本,找不到即 no-op
                #   (已同意过声明的账号无此弹窗,零影响);同意后给微信一拍走发文前检测再进入下轮找确认弹窗。
                #   声明弹窗只有「同意以上声明/取消」、无「发表」按钮,故 _MARK_DIALOG_PUBLISH_JS 此刻恒 false,
                #   不会把它误标成发表确认弹窗。
                try:
                    declaration_state = await self._click_usage_declaration(
                        page, on_step, _publish_started
                    )
                except UnknownError:
                    if not _publish_started():
                        raise
                    break
                if declaration_state == "submitted":
                    break
                if declaration_state == "clicked":
                    _log.info("发表:已同意《使用声明》弹窗(首次发布一次性声明)", extra={"fields": {"stage": "declaration"}})
                    if _publish_started():
                        break
                    await asyncio.sleep(0.8)
                    continue
                dlg_marked = bool(await bk.eval_script(
                    page, None, default=False, _arg=None, _func=_MARK_DIALOG_PUBLISH_JS,
                ))
                if _publish_started():
                    break
                if dlg_marked:
                    break
                # ⚠校验不过(最常见=封面未设,公众号图文强制封面)→ 微信**不弹确认弹窗**,只在表单内红字提示
                #   js_cover_error(实测「必须插入一张图片」)→ 诚实归类为内容被拦,并带上封面流程止步点(便于
                #   定位封面上传到底卡在哪一步),不再误报"弹窗未出现"。
                gate = await bk.eval_script(
                    page, None, default="", _arg=None, _func=_READ_PUBLISH_GATE_ERR_JS,
                )
                if _publish_started():
                    break
                if isinstance(gate, str) and gate.strip():
                    stage = getattr(self, "_cover_stage", "")
                    crumb = f";封面流程止步于:{stage}" if (stage and re.search(r"封面|图片|插入", gate)) else ""
                    raise ContentRejectedError(f"发表被拦(发文前校验未过):{gate.strip()}{crumb}")
            if not _publish_started():
                bk.require_publish_confirmation()
                if not dlg_marked:
                    raise UnknownError("未找到发表确认弹窗(发文前检测未过/弹窗未出现?)")
                # ⭐铁律:关「群发通知」开关，避免推送全部粉丝。
                mass_off = await self._ensure_mass_send_off(page)
                if not _publish_started():
                    _log.info("发表:群发通知已关", extra={"fields": {"off": mass_off}})
                    if not mass_off:
                        raise ContentRejectedError(
                            "无法确认「群发通知」已关闭,为防误群发已中止发表(请人工核对开关)"
                        )
                    # 弹窗「发表」和可选二次确认各自只允许一次点击。
                    try:
                        await self._click_dialog_publish(page, on_step, _publish_started)
                    except UnknownError:
                        if not _publish_started():
                            raise
                    if not _publish_started():
                        await asyncio.sleep(2.5)
                        try:
                            await self._click_secondary_publish_confirmation(
                                page, on_step, publish_started=_publish_started
                            )
                        except UnknownError:
                            if not _publish_started():
                                raise
            # 3) 只认本次真发表接口业务码；页面出现「已发表」导航不再构成成功证据。
            await self._wait_for_publish_receipt(page, captured)
        finally:
            if request_listening:
                try:
                    page.remove_listener("request", _watch_request)
                except Exception:  # noqa: BLE001
                    pass
            if response_listening:
                try:
                    page.remove_listener("response", _watch)
                except Exception:  # noqa: BLE001
                    pass
        # 接口 ret=0 后只接受本次提交造成的文章页导航；已发表历史列表
        # 即使标题唯一也不能证明该行由本次提交产生。
        current = str(getattr(page, "url", "") or "")
        post_id = _published_post_id(current)
        if current.startswith("https://mp.weixin.qq.com/s") and post_id:
            return PublishResult(url=current, platform_post_id=post_id, published_at=_now_iso())
        return PublishResult(submission_receipt="publish_api_accepted", published_at=_now_iso())

    async def _extract_published_link(self, page: "Page", title: str, token: str = "") -> str:
        """Deprecated: management/history pages are never submit evidence."""
        del page, title, token
        return ""
        """Legacy unreachable implementation kept for patch compatibility."""
        """到内容管理已发表列表,只返回与当前标题同卡片的公众号永久链。"""
        url = "https://mp.weixin.qq.com/cgi-bin/appmsgpublish?action=list_card&begin=0&count=10"
        if token:
            url += "&token=" + token
        try:
            await asyncio.wait_for(page.goto(url, wait_until="domcontentloaded", timeout=15000), timeout=18.0)
        except Exception:  # noqa: BLE001
            return ""
        await asyncio.sleep(2.0)
        link = await bk.eval_script(
            page,
            None,
            default="",
            _arg=title,
            _func=r"""(wanted) => {
                const norm=(s)=>(s||'').replace(/\s+/g,'').trim();
                const target=norm(wanted);
                const linkOK=(a)=>/^https?:\/\/mp\.weixin\.qq\.com\/s(?:\/|\?)/.test(a.href||'');
                const labels=[...document.querySelectorAll('a,[title],h1,h2,h3,h4,.weui-desktop-mass-media__title,[class*=title]')]
                    .filter(e=>norm(e.textContent)===target || norm(e.getAttribute('title'))===target);
                for (const label of labels) {
                    if (label.matches('a[href]') && linkOK(label)) return label.href;
                    let node=label;
                    for (let i=0; i<7 && node && node!==document.body; i++,node=node.parentElement) {
                        const link=[...node.querySelectorAll('a[href]')].find(linkOK);
                        if (link) return link.href;
                    }
                }
                return '';
            }""",
        )
        return link if isinstance(link, str) else ""

    # ── 发布按钮 ────────────────────────────────────────────────────────────
    async def _has_action_button(self, page: "Page", texts: tuple[str, ...]) -> bool:
        # ⚠用 textContent 非 innerText:发表/保存草稿按钮在长页底部(视口外),innerText 对视口外
        # 元素返回空串会漏判;textContent 不受渲染视口影响。
        return bool(await bk.eval_script(
            page, None, default=False, _arg=list(texts),
            _func=r"""(texts) => [...document.querySelectorAll('button,a,[role=button]')].some(b=>{const t=(b.textContent||'').trim(); return b.offsetParent!==null && texts.some(x=>t===x||t.startsWith(x));})""",
        ))



# ── 纯逻辑辅助 ────────────────────────────────────────────────────────────────
_HTML_IMG_TAG_RE = re.compile(r"(?i)<img\b[^>]*>")
_IMG_SRC_RE = re.compile(r"""(?i)\bsrc\s*=\s*["']([^"']*)["']""")


def _now_iso() -> str:
    return datetime.now(timezone.utc).isoformat()


async def _async_sub(pattern: "re.Pattern", repl, text: str) -> str:
    out: list[str] = []
    last = 0
    for m in pattern.finditer(text):
        out.append(text[last:m.start()])
        out.append(await repl(m))
        last = m.end()
    out.append(text[last:])
    return "".join(out)


def _resolve_inline_local(src: str, inline: dict[str, str]) -> str:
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
    return u[idx + 1:] if idx >= 0 else u


def _mime_from_ext(path: str) -> str:
    return {".png": "image/png", ".gif": "image/gif", ".webp": "image/webp"}.get(
        PurePath(path).suffix.lower(), "image/jpeg"
    )


registry.register(CODE, lambda: WeixinMpPublisher())
