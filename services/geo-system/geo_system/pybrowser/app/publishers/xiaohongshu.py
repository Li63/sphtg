"""小红书创作者(creator.xiaohongshu.com)图文笔记 publisher(真站校准 account 25)。

平台形态(真站实测):
  - 登录态 cookie:access-token-creator.xiaohongshu.com / galaxy_creator_session_id。
  - 发布页 publish/publish 是 React SPA,顶部 tab「上传视频 / 上传图文 / 写长文 / 发播客」,默认上传视频;
    需 JS 合成鼠标事件切到「上传图文」(Playwright click 被覆盖层拦截),才出图片上传区。
  - 图片优先:图文笔记的图片就是笔记主体(第一张=封面);上传 input.upload-input(accept .jpg/.png/.webp)。
  - 传图后出标题(≤20)/正文(话题)编辑器 + 发布按钮。
  - AI 标明:发布设置区的「声明 AI 创作」(opts.declare_ai_generated 时勾)。

铁律:dry_run 把图传完、标题正文填好,但**停在「发布」前绝不真发**。
"""

from __future__ import annotations

import asyncio
import contextlib
import json
import re
from dataclasses import replace
from datetime import datetime, timezone
from html import unescape
from typing import TYPE_CHECKING
from urllib.parse import unquote_plus

from ..errors import (
    ContentRejectedError,
    FormatRepairExhaustedError,
    PlatformDownError,
    UnknownError,
)
from ..logging import get_logger
from ..publish_protocol import SUBMIT_STATE_FINAL_STARTED
from ..schemas import Account, Article, PublishOpts, PublishResult
from . import browserkit as bk
from . import formkit as fk
from . import registry
from .base import OnStep
from .scaffold import ScaffoldPublisher

if TYPE_CHECKING:
    from playwright.async_api import Page

_log = get_logger("publishers.xiaohongshu")

CODE = "xiaohongshu"
_PUBLISH_URL = "https://creator.xiaohongshu.com/publish/publish?source=official&from=menu"
_HEALTH_URL = "https://creator.xiaohongshu.com/new/home"
_AUTH_COOKIE_NAMES = {
    "access-token-creator.xiaohongshu.com",
    "galaxy_creator_session_id",
}
_IMAGE_INPUT_SEL = "input.upload-input[accept*='jpg'], input.upload-input[accept*='png'], input[type='file'][accept*='webp']"
_TITLE_SEL = "input[placeholder*='标题'], input.title-input, .titleInput input, .d-text input[placeholder*='标题']"
# 正文是富文本(contenteditable);兜底也含 textarea。
_BODY_SELECTORS = (
    ".ql-editor[contenteditable='true']",
    "textarea[placeholder*='正文']",
    "textarea[placeholder*='描述']",
    "[contenteditable='true'][placeholder*='正文']",
    "[contenteditable='true'][placeholder*='描述']",
    "[contenteditable='true'][data-placeholder*='正文']",
    "[contenteditable='true'][data-placeholder*='描述']",
    "[contenteditable='true'][aria-label*='正文']",
    "[contenteditable='true'][aria-label*='描述']",
)
DESKTOP_EDITOR_RULE = {
    "hosts": ("creator.xiaohongshu.com",),
    "paths": ("/publish/publish",),
    "title": ("input[placeholder*='标题']", "input.title-input", ".titleInput input"),
    "body": _BODY_SELECTORS,
    "entry": ("input.upload-input[accept*='jpg']", "input.upload-input[accept*='png']"),
    # The platform uses a closed shadow tree. The host's submit-text attribute
    # is the observable exact-label proof; textContent is not authoritative.
    "final": ("xhs-publish-btn[submit-text='发布']",),
    "final_labels": (),
    "final_attributes": {"submit-text": "发布"},
    # Closed-shadow controls expose submit-text on the host, not innerText.
    # The top-left "发布笔记" menu is blocked but never an approved final target.
    "blocked_final_labels": ("发布笔记", "发布笔记▲", "确认发布"),
    "blocked_final": (
        "xhs-publish-btn[submit-text='发布']",
        "xhs-publish-btn[submit-text='发布笔记']",
        "button:has-text('发布笔记')",
    ),
}
_BODY_MARKER = "data-geo-xhs-body"
_MARKED_BODY_SEL = '[data-geo-xhs-body="1"]'
_MEDIA_MARKER = "data-geo-xhs-media"
_CLEAR_BODY_JS = r"""(sel)=>{const e=document.querySelector(sel);if(!e)return false;e.focus();if(e.tagName==='TEXTAREA'){const p=Object.getPrototypeOf(e),d=Object.getOwnPropertyDescriptor(p,'value');if(d&&d.set)d.set.call(e,'');else e.value='';}else{try{document.execCommand('selectAll',false,null);document.execCommand('delete',false,null);}catch(x){e.textContent='';}}e.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'deleteContentBackward'}));e.dispatchEvent(new Event('change',{bubbles:true}));return true;}"""
_SET_BODY_JS = r"""(args)=>{const e=document.querySelector(args[0]);if(!e)return false;e.focus();if(e.tagName==='TEXTAREA'){const p=Object.getPrototypeOf(e),d=Object.getOwnPropertyDescriptor(p,'value');if(d&&d.set)d.set.call(e,args[1]);else e.value=args[1];}else{e.textContent=args[1];}e.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'insertText',data:args[1]}));e.dispatchEvent(new Event('change',{bubbles:true}));return true;}"""
_PASTE_BODY_JS = r"""(args)=>{const e=document.querySelector(args[0]);if(!e)return false;e.focus();const dt=new DataTransfer();dt.setData('text/plain',args[1]);const ev=new ClipboardEvent('paste',{bubbles:true,cancelable:true,clipboardData:dt});try{Object.defineProperty(ev,'clipboardData',{value:dt});}catch(x){}e.dispatchEvent(ev);return true;}"""
_INSERT_BODY_JS = r"""(args)=>{const e=document.querySelector(args[0]);if(!e)return false;e.focus();try{return document.execCommand('insertText',false,args[1])===true;}catch(x){return false;}}"""
_PREPARE_MEDIA_UPLOAD_JS = r"""(sel)=>{
  const input=document.querySelector(sel);if(!input)return null;
  document.querySelectorAll('[data-geo-xhs-upload-scope]').forEach(e=>e.removeAttribute('data-geo-xhs-upload-scope'));
  input.setAttribute('data-geo-xhsimg','1');
  let n=input;for(let depth=0;n&&depth<7;depth++,n=n.parentElement)n.setAttribute('data-geo-xhs-upload-scope',String(depth));
  const ident=im=>{
    const attrs=['data-file-id','data-image-id','data-material-id','data-resource-id','data-key'];
    let n=im;for(let hop=0;n&&hop<4;hop++,n=n.parentElement){for(const a of attrs){const v=(n.getAttribute(a)||'').trim();if(v)return 'id:'+v;}}
    const raw=(im.currentSrc||im.getAttribute('src')||'').trim();
    if(!/^https?:\/\//i.test(raw)||!/(xhscdn|xiaohongshu|sns-webpic|ci\.xiaohongshu)/i.test(raw))return '';
    try{const u=new URL(raw,location.href);return 'url:'+u.origin+u.pathname;}catch(e){return '';}
  };
  const baseline=[];document.querySelectorAll('img').forEach(im=>{const id=ident(im);if(id&&!baseline.includes(id))baseline.push(id);});
  return baseline;
}"""
_CALIBRATE_MEDIA_CONTAINER_JS = r"""(args)=>{
  const baseline=new Set(args[0]||[]), prior=(args[1]||[]).map(String), marker=args[2];
  const expected=prior.length+1;
  const attrs=['data-file-id','data-image-id','data-material-id','data-resource-id','data-key'];
  const ident=im=>{
    let n=im;for(let hop=0;n&&hop<4;hop++,n=n.parentElement){for(const a of attrs){const v=(n.getAttribute(a)||'').trim();if(v)return 'id:'+v;}}
    const raw=(im.currentSrc||im.getAttribute('src')||'').trim();
    if(!/^https?:\/\//i.test(raw)||!/(xhscdn|xiaohongshu|sns-webpic|ci\.xiaohongshu)/i.test(raw))return '';
    try{const u=new URL(raw,location.href);return 'url:'+u.origin+u.pathname;}catch(e){return '';}
  };
  const records=[];document.querySelectorAll('img').forEach(im=>{const id=ident(im);if(id&&!baseline.has(id))records.push({id,node:im});});
  const ids=records.map(r=>r.id), unique=[...new Set(ids)];
  if(unique.length!==ids.length)return {status:'duplicate',identities:ids};
  if(unique.length<prior.length)return {status:'missing_prior',identities:unique};
  if(prior.some((id,i)=>unique[i]!==id))return {status:'reordered',identities:unique};
  if(unique.length===prior.length)return {status:'pending',identities:unique};
  if(unique.length>expected)return {status:'concurrent',identities:unique};
  let scope=document.querySelector('['+marker+'="1"]');
  const scopes=[...document.querySelectorAll('[data-geo-xhs-upload-scope]')].filter(s=>records.every(r=>s.contains(r.node)));
  if(!scope)scope=scopes.sort((a,b)=>Number(a.getAttribute('data-geo-xhs-upload-scope'))-Number(b.getAttribute('data-geo-xhs-upload-scope')))[0]||null;
  if(!scope){
    let n=records[0]&&records[0].node.parentElement;
    while(n&&n!==document.body){
      if(records.every(r=>n.contains(r.node))&&/(upload|image|img|media|preview|picture)/i.test(String(n.className||'')+' '+String(n.id||''))){scope=n;break;}
      n=n.parentElement;
    }
  }
  if(!scope)return {status:'unscoped',identities:records.map(r=>r.id)};
  const full=[];scope.querySelectorAll('img').forEach(im=>{const id=ident(im);if(id&&!full.includes(id))full.push(id);});
  if(full.length!==expected||full.some((id,i)=>id!==unique[i]))return {status:'contaminated',identities:full};
  document.querySelectorAll('['+marker+']').forEach(e=>e.removeAttribute(marker));scope.setAttribute(marker,'1');
  return {status:'ok',identities:full};
}"""
_READ_MEDIA_STATE_JS = r"""(args)=>{
  const expected=args[0]||[], marker=args[1];
  const attrs=['data-file-id','data-image-id','data-material-id','data-resource-id','data-key'];
  const ident=im=>{
    let n=im;for(let hop=0;n&&hop<4;hop++,n=n.parentElement){for(const a of attrs){const v=(n.getAttribute(a)||'').trim();if(v)return 'id:'+v;}}
    const raw=(im.currentSrc||im.getAttribute('src')||'').trim();
    if(!/^https?:\/\//i.test(raw)||!/(xhscdn|xiaohongshu|sns-webpic|ci\.xiaohongshu)/i.test(raw))return '';
    try{const u=new URL(raw,location.href);return 'url:'+u.origin+u.pathname;}catch(e){return '';}
  };
  const seq=scope=>{const out=[];scope.querySelectorAll('img').forEach(im=>{const id=ident(im);if(id&&!out.includes(id))out.push(id);});return out;};
  let scope=document.querySelector('['+marker+'="1"]');
  if(scope){const ids=seq(scope);return {status:'ok',identities:ids};}
  const candidates=[...document.querySelectorAll('[class*="upload" i],[class*="image" i],[class*="img" i],[class*="media" i],[class*="preview" i],[class*="picture" i]')];
  const matches=candidates.filter(c=>{const ids=seq(c);return ids.length===expected.length&&ids.every((id,i)=>id===expected[i]);});
  if(!matches.length)return {status:'missing',identities:[]};
  const identityNodes=[];for(const id of expected){const nodes=[...document.querySelectorAll('img')].filter(im=>ident(im)===id);if(nodes.length!==1)return {status:'ambiguous',identities:expected};identityNodes.push(nodes[0]);}
  const canonical=matches.filter(c=>identityNodes.every(n=>c.contains(n))).sort((a,b)=>a.querySelectorAll('*').length-b.querySelectorAll('*').length)[0];
  if(!canonical)return {status:'ambiguous',identities:expected};
  canonical.setAttribute(marker,'1');return {status:'ok',identities:seq(canonical)};
}"""
_ARM_AUTOSAVE_RECEIPT_JS = r"""()=>{try{if(window.__geoXhsSaveObserver)window.__geoXhsSaveObserver.disconnect();}catch(e){}window.__geoXhsSaveReceipt=false;const root=document.body||document.documentElement;if(!root)return false;const re=/草稿已保存|保存草稿成功|自动保存成功|已保存/;const ob=new MutationObserver(rs=>{for(const r of rs){const ns=[...r.addedNodes];if(r.type==='characterData'&&r.target)ns.push(r.target);if(ns.some(n=>re.test((n.textContent||'').replace(/\s+/g,'')))){window.__geoXhsSaveReceipt=true;ob.disconnect();break;}}});ob.observe(root,{subtree:true,childList:true,characterData:true});window.__geoXhsSaveObserver=ob;return true;}"""
_AUTOSAVE_RECEIPT_JS = r"""()=>window.__geoXhsSaveReceipt===true"""
_PUBLISH_BTN_TEXTS = ("发布", "发布笔记")
# 小红书图文笔记正文硬限 1000 字(含话题标签)。超限时编辑器给 .editor-length-wrapper.length-error
# 并拦截「发布」提交 → 点击落空、note API 零响应 → 误报「发布 API 无响应」(线上 4359 故障根因)。
# 权威正文不得静默截断：导航发布页前先用平台实际载荷（含话题）校验长度，
# 超限直接归类 content_rejected，不启动任何页面填写或图片上传。
_XHS_BODY_LIMIT = 1000

# JS 合成鼠标事件点 tab(Playwright click 被覆盖层拦截)。
_CLICK_TAB_JS = r"""(label) => {
    const el=[...document.querySelectorAll('*')].find(e=>e.childElementCount===0 && (e.textContent||'').trim()===label && e.offsetParent!==null);
    if(!el) return false;
    let n=el;
    for(let i=0;i<4&&n;i++,n=n.parentElement){
        const r=n.getBoundingClientRect();
        const o={bubbles:true,cancelable:true,view:window,clientX:r.left+r.width/2,clientY:r.top+r.height/2};
        for(const t of ['pointerdown','mousedown','pointerup','mouseup','click']){ try{n.dispatchEvent(new MouseEvent(t,o));}catch(e){} }
    }
    return true;
}"""


class XiaohongshuPublisher(ScaffoldPublisher):
    code = CODE
    name = "小红书"
    editor_url = _PUBLISH_URL


    async def classify_post_submit_navigation(
        self, page: "Page", article: Article
    ) -> str | None:
        """Read-only check of a newly reached, fully loaded public article."""
        return await bk.classify_loaded_article_page(
            page, (article.title or "").strip()[:20], CODE
        )
    def desktop_editor_url(self, account: Account) -> str:
        return _PUBLISH_URL

    async def publish(
        self, page: "Page", account: Account, article: Article,
        opts: PublishOpts, on_step: "OnStep | None" = None,
    ) -> PublishResult:
        if opts.desktop_execution:
            raise PlatformDownError("桌面真实浏览器输入尚未完成，已在打开编辑器前停止")
        return await super().publish(page, account, article, opts, on_step)

    async def desktop_prepare_editor(self, page: "Page", account: Account) -> None:
        raise PlatformDownError("桌面真实浏览器输入尚未完成，已在打开编辑器前停止")

    def __init__(self) -> None:
        super().__init__()
        self._body_write_result: bk.BodyWriteResult | None = None
        self._uploaded_media_sources: tuple[str, ...] = ()
        self._uploaded_media_identities: tuple[str, ...] = ()

    async def check_health(self, page: "Page", account: Account) -> bool:
        """Read-only validation against the creator home page.

        The public login shell can return HTTP 200 with a non-empty body, so the
        generic fallback is not sufficient.  Require an injected XHS auth cookie,
        no login redirect/prompt, and an authenticated creator-shell signal.  This
        method never enters the editor and never clicks or submits anything.
        """
        try:
            response = await page.goto(_HEALTH_URL, wait_until="commit", timeout=30000)
            try:
                await page.wait_for_load_state("domcontentloaded", timeout=15000)
            except Exception:  # noqa: BLE001
                pass
            await asyncio.sleep(2)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("打开小红书创作者首页失败", detail=str(exc)) from exc

        status = (response.status if response else 0) or 0
        if status >= 400 or await self._is_gateway_error(page):
            raise PlatformDownError("小红书创作者首页或代理出口不可用", detail=f"status={status}")

        current_url = str(page.url or "").lower()
        if any(marker in current_url for marker in ("/login", "passport", "signin")):
            return False

        try:
            cookies = await page.context.cookies([_HEALTH_URL])
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("小红书登录凭据无法读取", detail=type(exc).__name__) from exc
        cookie_names = {
            str(cookie.get("name", ""))
            for cookie in cookies
            if isinstance(cookie, dict) and str(cookie.get("value", "")).strip()
        }
        try:
            signal = await page.evaluate(
                r"""() => {
                  const body = (document.body && document.body.innerText || '').trim();
                  const loginPrompt = /扫码登录|手机号登录|验证码登录|登录后继续|请先登录/.test(body);
                  const identity = !!document.querySelector(
                    '.name-box,.account-name,[class*="user-name" i],[class*="creator-menu" i],[class*="side-menu" i]'
                  );
                  const creatorText = /发布笔记|内容管理|数据看板|创作中心/.test(body);
                  const challenge = /安全验证|拖动滑块|人机验证|验证码校验/.test(body);
                  return {loginPrompt, challenge, creatorShell: identity || creatorText, hasBody: !!body};
                }"""
            )
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("小红书创作者页面无法读取", detail=type(exc).__name__) from exc
        if isinstance(signal, dict) and signal.get("challenge"):
            raise PlatformDownError("小红书创作者页面需要安全验证")
        if isinstance(signal, dict) and signal.get("loginPrompt"):
            return False
        if not (cookie_names & _AUTH_COOKIE_NAMES):
            return False
        if isinstance(signal, dict) and signal.get("hasBody") and signal.get("creatorShell"):
            return True
        raise PlatformDownError("小红书创作者后台缺少已登录标记")

    async def open_editor(
        self, page: "Page", account: Account, article: Article | None,
        *, desktop_execution: bool = False,
    ) -> None:
        """导航发布页 → 切「上传图文」tab → 等图片上传 input 出现。

        ⭐发布页常因**代理/网关瞬时不可用**返回 502(线上 4304:代理回「502 Bad Gateway / Host Not Found
        or connection failed」,页面压根没加载)→ 退避重试导航数次;持续失败诚实报 platform_down 提示代理侧。"""
        # ScaffoldPublisher 在任何 page.goto/控件操作前调用 open_editor。
        # 先校验平台最终纯文本载荷，不让超长内容启动页面交互。
        if article is not None:
            _render_plain_body(article)

        # The desktop agent has already verified the platform/editor identity.
        # Returning before navigation also avoids discarding an open draft.
        if getattr(page, "_geo_desktop_editor_prepared", False):
            return

        last = ""
        loaded = False
        attempts = 4
        for attempt in range(attempts):
            try:
                # 单轮 goto 收紧到 15s:重试 4 轮 + 退避不挤占外层 300s 总超时,保证「代理不可用」诚实报出而非被总超时截断。
                resp = await page.goto(_PUBLISH_URL, wait_until="commit", timeout=15000)
            except Exception as exc:  # noqa: BLE001 导航异常 → 退避重试
                last = str(exc)
                if attempt < attempts - 1:
                    await asyncio.sleep(2.0 * (attempt + 1))
                continue
            try:
                await page.wait_for_load_state("load", timeout=15000)
            except Exception:  # noqa: BLE001
                pass
            status = (resp.status if resp else 0) or 0
            if status < 500 and not await self._is_gateway_error(page):
                loaded = True
                break  # 页面正常,继续后续切 tab
            last = f"status={status} 网关/代理错误页(Bad Gateway/Host Not Found)"
            _log.warning("小红书发布页 5xx/代理错误,退避重试导航", extra={"fields": {"attempt": attempt, "status": status}})
            if attempt < attempts - 1:  # 末轮失败不再空等,直接诚实报错
                await asyncio.sleep(2.0 * (attempt + 1))
        if not loaded:
            raise PlatformDownError("小红书发布页持续 5xx/代理不可用(请检查该平台代理或稍后重试)", detail=last)
        await asyncio.sleep(4)  # 等 React SPA 渲染出 tab
        # 切到「上传图文」(轮询重试:tab 渲染可能略晚)。
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 20.0
        while loop.time() < deadline:
            if desktop_execution:
                await page.get_by_text("上传图文", exact=True).first.click(timeout=5000)
            else:
                await bk.eval_script(page, None, default=False, _func=_CLICK_TAB_JS, _arg="上传图文")
            if await bk.has_element(page, "css", _IMAGE_INPUT_SEL, "", 2.0):
                return
            await asyncio.sleep(1.0)
        # 即便没确认到 input 也返回:do_publish 再判定(便于 devtest 留档诊断)。

    async def do_publish(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None",
    ) -> PublishResult:
        if opts.desktop_execution:
            raise PlatformDownError("小红书图片与草稿回读尚未完成原生迁移，已停止填写")
        self._body_write_result = None
        self._uploaded_media_sources = ()
        self._uploaded_media_identities = ()
        self._final_publish_attempted = False
        # 防御内部调用绕过 open_editor：上传图片和填写任何控件前再次纯函数预检。
        _render_plain_body(article)
        # 1) 上传图片(图文笔记主体;第一张=封面)。cover_local_path 优先,其后正文插图。
        imgs = self._gather_images(article)
        if not imgs:
            raise PlatformDownError("小红书图文笔记必须至少一张图片(封面或正文插图)")
        await self._step(on_step, f"上传{len(imgs)}张图片")
        await self._upload_images(page, imgs)
        if opts.desktop_execution:
            if not await bk.has_element(page, "css", _TITLE_SEL, "", 5.0):
                raise PlatformDownError("小红书上传后标题控件仍未出现")
            if not await bk.has_element(
                page, "css", ", ".join(_BODY_SELECTORS), "", 5.0
            ):
                raise PlatformDownError("小红书上传后正文控件仍未出现")

        # 2) 标题(≤20)。
        await self._step(on_step, "填标题")
        await self._fill_title(
            page, (article.title or "").strip()[:20],
            desktop_execution=opts.desktop_execution,
        )

        # 3) 正文(笔记描述)。
        await self._step(on_step, "填正文")
        expected_body = await self._fill_body(
            page, article, desktop_execution=opts.desktop_execution
        )

        # 4) AI 创作声明(opts.declare_ai_generated 时)。
        await self.maybe_declare_ai(page, opts, on_step)

        # 5) dry_run:停在发布前,校验发布按钮在。
        if opts.dry_run:
            await self._step(on_step, "dry-run:校验发布按钮")
            if not await self._has_publish_btn(page):
                raise PlatformDownError("dry-run 未找到「发布」按钮")
            return PublishResult(platform_post_id="dry-run")

        async def _persist_final_checkpoint(_message: str, _state: str) -> None:
            if on_step is None:
                raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
            # Keep the durable boundary explicit in the top-level flow so the
            # dry-run contract can be proven statically as well as at runtime.
            await on_step("提交小红书最终发布", SUBMIT_STATE_FINAL_STARTED)

        # 真发:① 关话题自动补全下拉(填话题时弹出会盖住「发布」按钮致点击落空)② 真实 Playwright
        # click「发布」(红色 div 框架元素,合成/JS click 无效)③ 订阅笔记创建 API 响应作权威成败信号。
        # 关话题自动补全下拉:点标题框(让 body 失焦 + 关 dropdown)+ Escape,否则下拉盖住「发布」按钮致点击落空。
        try:
            await page.locator(_TITLE_SEL).first.click(timeout=3000)
        except Exception:  # noqa: BLE001
            pass
        try:
            await page.keyboard.press("Escape")
        except Exception:  # noqa: BLE001
            pass
        await asyncio.sleep(0.8)

        note_box: dict = {}
        receipt_gate = {"armed": False}
        armed_requests: set[int] = set()

        async def _capture(resp) -> None:
            url = resp.url or ""
            if (
                receipt_gate["armed"]
                and id(getattr(resp, "request", None)) in armed_requests
                and _is_final_note_response(resp)
                and not note_box.get("done")
            ):
                note_box["url_api"] = url
                note_box["status"] = resp.status
                try:
                    note_box["body"] = await resp.text()
                except Exception:  # noqa: BLE001
                    note_box["body"] = ""
                note_box["done"] = True

        def _on_resp(resp) -> None:
            if (
                receipt_gate["armed"]
                and id(getattr(resp, "request", None)) in armed_requests
                and _is_final_note_response(resp)
                and not note_box.get("done")
            ):
                asyncio.ensure_future(_capture(resp))

        def _on_request(request) -> None:
            if receipt_gate["armed"]:
                armed_requests.add(id(request))

        try:
            # ⭐真站校准(2026-06-28):底部提交按钮是自定义 web 组件 <xhs-publish-btn
            # submit-text="发布" save-text="暂存离开" submit-disabled=...>,"发布"文字在组件内(shadow/
            # 渲染),文本/get_by_text 查不到;且左上角另有"发布笔记▲"导航下拉(点它会弃稿跳走存草稿,实测踩过)。
            # 解法:定位该组件 → 读 submit-disabled 闸 → 算"发布"(右侧提交,非左侧"暂存离开")的点击坐标
            # (优先组件内提交元素 rect;兜底组件 bbox 右侧 80%)→ 真实鼠标单击。组件缺失才回退页面相对坐标。
            # ⭐防双发铁律:**只点一次,绝不重试**。
            # ⭐先关遮挡发布的弹层(真站实证:填话题后常弹「活动详情/活动话题」推广弹窗,居中遮罩会拦截
            # 发布点击致 0 个 create 请求→误报「API 无响应」)。Escape + 关 × + 点空白多管齐下。
            await self._dismiss_overlays(page)
            await page.evaluate("() => window.scrollTo(0, document.body.scrollHeight)")
            await asyncio.sleep(1.0)
            # 正文超 1000 字上限 → 前端拦截发布(点击落空会误报「API 无响应」);发布前给确切原因,不当成功。
            over = await self._body_over_limit(page)
            if over:
                raise ContentRejectedError(
                    f"小红书正文超出 {_XHS_BODY_LIMIT} 字上限(编辑器实测 {over} 字),发布被平台前端拦截,请缩短内容后重试"
                )
            # disabled 闸:必填项未完成时组件 submit-disabled=true,直接拒绝(绝不当成功)。
            if bool(await bk.eval_script(
                page, None, default=False, _arg=None,
                _func=r"""()=>{const h=document.querySelector('xhs-publish-btn');return !!(h&&h.getAttribute('submit-disabled')==='true');}""",
            )):
                raise ContentRejectedError("小红书「发布」按钮置灰(必填项未完成?),拒绝当成功上报")
            # 检查点前决定唯一点击路径。检查点后 locator 抛错也不能改走坐标兜底再次点击。
            publish_locator = page.locator("xhs-publish-btn").get_by_text("发布", exact=True).last
            click_mode = "text"
            click_point = None
            try:
                if await publish_locator.count() == 0 or not await publish_locator.is_visible():
                    click_mode = "point"
            except Exception:  # noqa: BLE001 closed shadow 无法解析文本时使用红点路径
                click_mode = "point"
            if click_mode == "point":
                click_point = await self._locate_publish_by_red(page)
                if click_point is None:
                    raise PlatformDownError("小红书未定位到唯一可点的「发布」按钮")

            def _arm_final_receipt() -> None:
                # Must happen after the durable checkpoint and immediately before
                # the sole click. Responses observed during editor preparation,
                # autosave or upload therefore cannot satisfy final submission.
                page.on("request", _on_request)
                page.on("response", _on_resp)
                receipt_gate["armed"] = True

            await self._click_final_publish_once(
                page,
                publish_locator,
                click_mode,
                click_point,
                _persist_final_checkpoint,
                arm_final_receipt=_arm_final_receipt,
            )
            # 等 note API 响应(权威成败)或撞验证码;最多 20s。**期间绝不再点击**(防双发)。
            loop = asyncio.get_event_loop()
            deadline = loop.time() + 20.0
            while loop.time() < deadline and not note_box.get("done"):
                if await self._captcha_present(page):
                    # 最终点击已经发生，验证码可能在服务端接收提交前或后弹出。
                    # 此时不能再把它当成可安全重试的提交前 CaptchaError；必须
                    # 按未知结果处理，阻止调度器重试或换路径再发。
                    raise UnknownError(
                        "小红书最终提交后触发人机验证，结果无法确认，禁止自动重试"
                    )
                await asyncio.sleep(0.5)
        finally:
            with contextlib.suppress(Exception):
                page.remove_listener("response", _on_resp)
            with contextlib.suppress(Exception):
                page.remove_listener("request", _on_request)

        _log.info("小红书 发布 API 响应", extra={"fields": {"status": note_box.get("status")}})
        if not note_box.get("done"):
            raise UnknownError("小红书最终提交后未收到 API 回执，请人工核验，禁止自动重试")
        body = note_box.get("body") or ""
        if int(note_box.get("status") or 0) >= 500:
            raise UnknownError("小红书发布接口服务异常，提交结果无法确认，禁止自动重试")
        response_state = _note_response_state(body)
        if response_state == "rejected":
            raise ContentRejectedError("小红书发布接口明确拒绝，请登录平台查看具体原因")
        if note_box.get("status") != 200 or response_state != "success":
            raise UnknownError("小红书发布响应无法解析，禁止自动重试")
        nid = _extract_note_id(body)
        if not nid:
            return PublishResult(submission_receipt="publish_api_accepted", published_at=_now_iso())
        return PublishResult(
            url=f"https://www.xiaohongshu.com/explore/{nid}",
            platform_post_id=nid, published_at=_now_iso(),
        )

    async def _click_final_publish_once(
        self,
        page: "Page",
        publish_locator,
        click_mode: str,
        click_point: "tuple[float, float, str] | None",
        on_step: "OnStep | None",
        *,
        arm_final_receipt=None,
    ) -> None:
        """Persist the final checkpoint and deliver exactly one publish click."""
        if getattr(self, "_final_publish_attempted", False):
            raise UnknownError("小红书最终发布已尝试，禁止再次点击")
        # Both persistence and browser delivery can time out after taking
        # effect.  Latch before either operation so this invocation never
        # switches selectors or clicks again.
        self._final_publish_attempted = True
        if on_step is None:
            raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
        try:
            await on_step("提交小红书最终发布", SUBMIT_STATE_FINAL_STARTED)
        except Exception as exc:  # noqa: BLE001 no publish click has happened
            raise PlatformDownError(
                "小红书最终提交检查点未能持久化，已阻止真实发布",
                detail=str(exc),
            ) from exc
        if arm_final_receipt is not None:
            try:
                arm_final_receipt()
            except Exception as exc:  # noqa: BLE001 durable checkpoint already exists
                raise UnknownError(
                    "小红书最终提交响应监听无法建立，已停止且禁止自动重试"
                ) from exc
        try:
            if click_mode == "text":
                bk.note_final_publish_click(page)
                await publish_locator.click(timeout=8000)
                bk.note_final_publish_click_completed(page)
            else:
                pt = click_point
                assert pt is not None
                _log.info(
                    "小红书点击发布(红点质心 locator.position,单次)",
                    extra={
                        "fields": {
                            "rx": round(pt[0]),
                            "ry": round(pt[1]),
                            "via": pt[2],
                        }
                    },
                )
                bk.note_final_publish_click(page)
                await page.locator("xhs-publish-btn").first.click(
                    position={"x": pt[0], "y": pt[1]},
                    force=True,
                    timeout=8000,
                )
                bk.note_final_publish_click_completed(page)
        except Exception as exc:  # noqa: BLE001 delivery unknown; never retry
            raise UnknownError("小红书最终发布点击结果无法确认，禁止再次点击") from exc

    async def _is_gateway_error(self, page: "Page") -> bool:
        """检测代理/网关错误页(502/503/504 Bad Gateway、Host Not Found、connection failed)。"""
        txt = await bk.eval_script(
            page, None, default="", _arg=None,
            _func=r"""()=>((document.title||'')+' '+((document.body&&document.body.innerText)||'').slice(0,200))""",
        )
        if not isinstance(txt, str):
            return False
        return bool(re.search(r"50[234]\s|Bad Gateway|Gateway Time-?out|Host Not Found|connection failed|Service (Temporarily )?Unavailable", txt, re.I))

    async def _captcha_present(self, page: "Page") -> bool:
        # ⚠只认「可见」的人机验证(redcaptcha 的 getconfig 会预加载隐藏文本,查 body.innerText 含「验证」
        # 会误报、在 note API 还没响应就提前 raise)。须有可见元素带明确验证码提示文案才算。
        return bool(await bk.eval_script(
            page, None, default=False, _arg=None,
            _func=r"""()=>[...document.querySelectorAll('*')].some(e=>{if(e.offsetParent===null||e.childElementCount>3)return false;const t=(e.textContent||'').trim();return t.length<=24 && /拖动.{0,4}滑块|向右滑动|完成下方|完成拼图|请完成.{0,6}验证|滑动验证/.test(t);})""",
        ))

    async def _body_over_limit(self, page: "Page") -> int:
        """正文是否超字数上限:小红书超限时 .editor-length-wrapper 加 length-error 类,内含「实测字数/1000」。
        返回当前字数(超限时)或 0(未超/读不到)。"""
        n = await bk.eval_script(
            page, None, default=0, _arg=None,
            _func=r"""()=>{const w=document.querySelector('.editor-length-wrapper');if(!w)return 0;if(!/length-error/.test(String(w.className)))return 0;const m=(w.textContent||'').match(/(\d+)\s*\/\s*\d+/);return m?parseInt(m[1],10):-1;}""",
        )
        try:
            return int(n)
        except (TypeError, ValueError):
            return 0

    async def _dismiss_overlays(self, page: "Page") -> None:
        """关掉遮挡发布的推广弹层(活动详情/活动话题等):Escape + 点弹层关闭叉 + 点空白。best-effort,绝不抛错。

        真站实证:填话题后小红书常弹「活动详情(世界杯聊个球等)」居中弹窗,其遮罩会拦截底部「发布」点击。"""
        with contextlib.suppress(Exception):
            await page.keyboard.press("Escape")
        await bk.eval_script(
            page, None, default=None, _arg=None,
            _func=r"""()=>{
                // 关可见弹层的关闭按钮(叉/关闭/取消),只针对带 dialog/modal/mask/活动 语义的容器,绝不误关编辑器。
                const sels=['[class*="close"]','[class*="Close"]','[aria-label="关闭"]','[aria-label="close"]','.d-modal-close','.icon-close'];
                let closed=0;
                document.querySelectorAll(sels.join(',')).forEach(b=>{
                    if(b.offsetParent===null) return;
                    const box=b.closest('[class*="dialog"],[class*="Dialog"],[class*="modal"],[class*="Modal"],[class*="mask"],[class*="popup"],[class*="活动"]');
                    if(box){ try{b.click(); closed++;}catch(e){} }
                });
                // 点遮罩空白处兜底关弹层。
                const mask=[...document.querySelectorAll('[class*="mask"],[class*="overlay"],[class*="Mask"]')].find(e=>e.offsetParent!==null);
                if(mask){ try{mask.click();}catch(e){} }
                return closed;
            }""",
        )
        await asyncio.sleep(0.6)

    async def _locate_publish_by_red(self, page: "Page") -> "tuple[float, float, str] | None":
        """定位「发布」键在 xhs-publish-btn host 内的【相对坐标】(布局无关):截 host 元素图找小红书品牌红
        #FF2442 像素质心 = 按钮真中心。返回 (相对x, 相对y, via)(相对 host 左上,供 locator.click(position=));
        host 缺失/置灰/无红 → None。

        命门:① host bbox 宽度随侧边栏/版本从 268~680 漂移,固定比例(0.58/0.78)都会在某布局落空;红点质心
        两布局都精确命中。② 返回【相对】坐标而非绝对——截 host 图会触发 Playwright 自动滚动使绝对坐标失效。"""
        host = await bk.eval_script(
            page, None, default=None, _arg=None,
            _func=r"""()=>{const h=document.querySelector('xhs-publish-btn'); if(!h)return null; if(h.getAttribute('submit-disabled')==='true')return {disabled:true}; try{h.scrollIntoView({block:'center'});}catch(e){} const r=h.getBoundingClientRect(); return {w:r.width,h:r.height};}""",
        )
        if not isinstance(host, dict) or host.get("disabled") or "w" not in host:
            return None
        png = None
        try:
            png = await page.locator("xhs-publish-btn").first.screenshot(timeout=5000)
        except Exception:  # noqa: BLE001 截图失败 → 回退 host 偏右中心
            png = None
        if png:
            loop = asyncio.get_event_loop()
            res = await loop.run_in_executor(None, _red_centroid, png, float(host["w"]), float(host["h"]))
            if res is not None:
                return (res[0], res[1], "red-centroid")  # 相对 host 左上
        # 无红/截图失败:host 偏右中心兜底(相对坐标;比 0.78 保守,落在按钮带内概率更高)。
        return (host["w"] * 0.62, host["h"] / 2, "host-fallback")

    # 平台专属覆盖:小红书 AI 声明 = 「内容设置 → 添加内容类型声明」d-select 下拉,选项「笔记含AI合成内容」。
    # ⭐真站校准:d-select 是框架绑定元素,合成 MouseEvent 打不开下拉,**必须 Playwright 真实 click**
    # (同 smzdm「设为封面图」教训);打开后选「笔记含AI合成内容」。best-effort,绝不抛错挡发文。
    async def maybe_declare_ai(self, page: "Page", opts: PublishOpts, on_step: "OnStep | None" = None) -> None:  # type: ignore[override]
        if not opts.declare_ai_generated:
            return
        res = "none"
        try:
            await page.get_by_text("添加内容类型声明", exact=True).first.click(timeout=6000)
            await asyncio.sleep(1.5)
            # 下拉项「笔记含AI合成内容」(真站实测的 AI 选项文案)。
            opt = page.get_by_text(re.compile(r"含AI.*内容|AI合成|AI生成")).first
            await opt.click(timeout=5000)
            res = "clicked:笔记含AI合成内容"
            await asyncio.sleep(0.8)
            # 下拉可能有「确定」收尾。
            await self._click_text_pw(page, ["确定", "确认", "完成"])
        except Exception as exc:  # noqa: BLE001 AI 声明失败绝不挡发文
            res = f"err:{type(exc).__name__}"
            self._log.warning("小红书 AI 声明失败", extra={"fields": {"err": str(exc)}})
        self._log.info("小红书 AI 声明", extra={"fields": {"result": res}})
        await self._step(on_step, f"AI声明:{res}")

    async def _click_text_pw(self, page: "Page", texts: list[str]) -> bool:
        """Playwright 真实 click 首个命中精确文案的元素;成功返回 True(供防双发的"只点一次"守卫)。"""
        for t in texts:
            try:
                await page.get_by_text(t, exact=True).first.click(timeout=1500)
                return True
            except Exception:  # noqa: BLE001
                continue
        return False

    # ── helpers ──────────────────────────────────────────────────────────────
    def _gather_images(self, article: Article) -> list[str]:
        out: list[str] = []
        if article.cover_local_path:
            out.append(article.cover_local_path)
        for v in (article.inline_images or {}).values():
            if v and v not in out:
                out.append(v)
        return out

    async def _upload_images(self, page: "Page", imgs: list[str]) -> None:
        if not await bk.has_element(page, "css", _IMAGE_INPUT_SEL, "", 15.0):
            raise PlatformDownError("小红书图片上传 input 未出现(上传图文 tab 未切换?)")
        # 用并集选择器判定存在、却只对并集里**首个**选择器 set_files,会在「真实 input 命中的是并集第2/3个」时
        # query 到 None → 误报 SetFiles 失败。故标记并集里**实际命中**的那个 input(querySelector 取首个匹配,
        # 无论命中哪个子选择器)再喂文件,使判定与喂文件口径一致。
        baseline = await bk.eval_script(
            page,
            None,
            default=None,
            _arg=_IMAGE_INPUT_SEL,
            _func=_PREPARE_MEDIA_UPLOAD_JS,
        )
        if not isinstance(baseline, list):
            raise PlatformDownError("小红书图片上传 input 未出现(上传图文 tab 未切换?)")
        # 必须逐图上传并逐次证明媒体容器只在尾部追加一个稳定身份；批量 set_files
        # 的 FileList 顺序不能作为 DOM 展示顺序的证据。
        loop = asyncio.get_event_loop()
        identities: tuple[str, ...] = ()
        sources: tuple[str, ...] = ()
        last_media_state: object = None
        terminal_states = {
            "concurrent",
            "contaminated",
            "duplicate",
            "missing_prior",
            "reordered",
            "unscoped",
        }
        for index, image_path in enumerate(imgs):
            try:
                await bk.set_files_on_input(
                    page, '[data-geo-xhsimg="1"]', image_path
                )
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError(
                    "小红书图片 SetFiles 失败", detail=str(exc)
                ) from exc
            deadline = loop.time() + 45.0
            while loop.time() < deadline:
                last_media_state = await bk.eval_script(
                    page,
                    None,
                    default=None,
                    _func=_CALIBRATE_MEDIA_CONTAINER_JS,
                    _arg=[baseline, list(identities), _MEDIA_MARKER],
                )
                if (
                    isinstance(last_media_state, dict)
                    and last_media_state.get("status") == "ok"
                ):
                    observed = tuple(
                        str(value)
                        for value in last_media_state.get("identities", ())
                    )
                    if (
                        len(observed) != len(identities) + 1
                        or observed[:-1] != identities
                        or len(set(observed)) != len(observed)
                    ):
                        last_media_state = {
                            "status": "invalid_append",
                            "identities": observed,
                        }
                        break
                    if index == len(imgs) - 1 and not await bk.has_element(
                        page, "css", _TITLE_SEL, "", 2.0
                    ):
                        # 最后一张已完成但编辑器尚未出现，保持旧前缀并继续
                        # 校验同一个“仅追加一项”候选，不能重复绑定。
                        await asyncio.sleep(1.0)
                        continue
                    identities = observed
                    sources += (image_path,)
                    break
                elif (
                    isinstance(last_media_state, dict)
                    and last_media_state.get("status") in terminal_states
                ):
                    break
                await asyncio.sleep(1.0)
            if (
                not isinstance(last_media_state, dict)
                or last_media_state.get("status") != "ok"
                or len(identities) != index + 1
                or len(sources) != index + 1
            ):
                break
        if len(identities) == len(imgs) and len(sources) == len(imgs):
            self._uploaded_media_sources = sources
            self._uploaded_media_identities = identities
            return
        detail = (
            str(last_media_state.get("status"))
            if isinstance(last_media_state, dict)
            else "unreadable"
        )
        raise PlatformDownError(
            "小红书无法将本次上传图片唯一映射到媒体容器，已阻止发布",
            detail=detail,
        )


    async def _fill_title(
        self, page: "Page", title: str, *, desktop_execution: bool = False
    ) -> None:
        if not title:
            return
        if desktop_execution:
            fields = page.locator(_TITLE_SEL)
            if await fields.count() != 1:
                raise PlatformDownError("小红书标题框不唯一，已停止填写")
            field = fields.first
            if not await field.is_visible():
                raise PlatformDownError("小红书标题框不可见，已停止填写")
            await field.click()
            await page.keyboard.press("ControlOrMeta+a")
            await page.keyboard.insert_text(title)
            if (await field.input_value()).strip() != title:
                raise PlatformDownError("小红书标题原生输入未被编辑器接收")
            return
        ok = await bk.eval_script(
            page, None, default="", _arg=[_TITLE_SEL, title],
            _func=r"""(args)=>{const el=document.querySelector(args[0]); if(!el)return '__noel__'; const proto=Object.getPrototypeOf(el); const set=Object.getOwnPropertyDescriptor(proto,'value')&&Object.getOwnPropertyDescriptor(proto,'value').set; el.focus(); if(set)set.call(el,args[1]); else el.value=args[1]; el.dispatchEvent(new Event('input',{bubbles:true})); el.dispatchEvent(new Event('change',{bubbles:true})); return el.value||'';}""",
        )
        if ok == "__noel__":
            raise PlatformDownError("小红书标题框未找到")

    async def _fill_body(
        self, page: "Page", article: Article, *, desktop_execution: bool = False
    ) -> str:
        md = bk.strip_leading_title(article.content or "")
        if not md.strip():
            raise FormatRepairExhaustedError("小红书正文为空，无法执行格式修复")
        tags = _topic_tags(article)
        image_count = len(self._gather_images(article))
        if desktop_execution:
            payload = _render_plain_body_source(md, tags)
            for selector in _BODY_SELECTORS:
                fields = page.locator(selector)
                if await fields.count() != 1:
                    continue
                field = fields.first
                if not await field.is_visible():
                    continue
                await field.click()
                await page.keyboard.press("ControlOrMeta+a")
                await page.keyboard.insert_text(payload)
                observed = await field.evaluate(
                    "el => el instanceof HTMLTextAreaElement ? el.value : el.innerText"
                )
                if isinstance(observed, str) and observed.strip() == payload.strip():
                    return payload
                raise FormatRepairExhaustedError(
                    "小红书正文原生输入未被编辑器接收，已停止发布"
                )
            raise PlatformDownError("小红书正文编辑区不唯一或不可见，已停止填写")
        editor: fk.DetectedEditor | None = None

        async def locate(*, timeout: float = 25.0) -> bool:
            nonlocal editor
            editor = await fk.resolve_body_editor(
                page,
                _BODY_SELECTORS,
                timeout=timeout,
                marker=_BODY_MARKER,
            )
            return editor is not None

        if not await locate():
            raise PlatformDownError("小红书正文填充未命中编辑区")

        def render(source: str) -> str:
            return _render_plain_body_source(source, tags)

        def summarize_expected(payload: str) -> bk.StructureSummary:
            return replace(
                bk.summarize_plain_text_structure(payload), image=image_count
            )

        async def clear() -> None:
            if editor is None:
                raise PlatformDownError("小红书正文编辑器已失效")
            await bk.eval_script(
                editor.root,
                None,
                default=False,
                _func=_CLEAR_BODY_JS,
                _arg=editor.selector,
            )

        async def write(func: str, payload: str) -> bool:
            if editor is None:
                return False
            return bool(
                await bk.eval_script(
                    editor.root,
                    None,
                    default=False,
                    _func=func,
                    _arg=[editor.selector, payload],
                )
            )

        def strategy(name: str, func: str) -> bk.BodyWriteStrategy:
            return bk.BodyWriteStrategy(
                name,
                render,
                clear,
                lambda payload: write(func, payload),
                summarize_expected=summarize_expected,
            )

        result = await bk.execute_body_write_repair(
            authoritative_source=md,
            capability="plain",
            strategies=(
                strategy("native_setter", _SET_BODY_JS),
                strategy("plain_text_paste", _PASTE_BODY_JS),
                strategy("insert_text", _INSERT_BODY_JS),
            ),
        )
        if not result.dispatched:
            raise FormatRepairExhaustedError(
                "小红书正文写入未确认，已在最终提交前中止",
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
        return render(md)



    async def _has_publish_btn(self, page: "Page") -> bool:
        # dry_run 校验须与真发点击路径对齐:真发提交是 <xhs-publish-btn> 自定义组件(closed shadow,文本查不到),
        # 故优先校验**该组件存在且未置灰**(submit-disabled!=true,与真发 do_publish 同一探测),而非宽文本扫描——
        # 文本扫描极易误命中左上角「发布笔记▲」导航下拉(点它会弃稿),让 dry_run 在错元素上虚假亮绿灯。
        host = await bk.eval_script(
            page, None, default="", _arg=None,
            _func=r"""()=>{const h=document.querySelector('xhs-publish-btn'); if(!h) return 'none'; return h.getAttribute('submit-disabled')==='true' ? 'disabled' : 'ready';}""",
        )
        if host == "ready":
            return True
        if host == "disabled":
            return False  # 必填项未完成,诚实判失败(dry_run 报「未找到发布按钮」)
        # 组件缺失(版本/布局差异)→ 回退宽文本扫描(「发布」是红色 div 非 <button>,限叶子级避免匹配大容器)。
        return bool(await bk.eval_script(
            page, None, default=False, _arg=list(_PUBLISH_BTN_TEXTS),
            _func=r"""(texts)=>[...document.querySelectorAll('button,[role=button],div,span,a')].some(e=>e.childElementCount<=1&&e.offsetParent!==null&&texts.includes((e.textContent||'').trim()))""",
        ))


# 笔记创建 API(真发权威信号源)。真站校准:点「发布」触发 POST edith.xiaohongshu.com/web_api/sns/v2/note。
_NOTE_API_RE = re.compile(r"web_api/sns/v\d+/note", re.I)
# 草稿/自动保存端点；明确排除最终 note 创建端点。
_XHS_DRAFT_API_RE = re.compile(
    r"(?:/draft(?:[/_?]|$)|auto[-_]?save|save[-_/]?draft)", re.I
)
# xiaohongshu 笔记 id(24 位 hex)。
_NOTE_ID_RE = re.compile(r'"(?:note_id|noteId|id)"\s*:\s*"([0-9a-f]{20,32})"')


def _is_final_note_response(response) -> bool:
    """只接收最终发布写请求，排除同路径读取、草稿、自动保存和上传流量。"""
    request = getattr(response, "request", None)
    method = str(getattr(request, "method", "") or "").upper()
    url = str(getattr(response, "url", "") or "").lower()
    payload = unquote_plus(str(getattr(request, "post_data", "") or "")).lower()
    if method not in {"POST", "PUT", "PATCH"} or not _NOTE_API_RE.search(url):
        return False

    if re.search(r"draft|auto[-_]?save|save[-_]?draft|upload|material", url):
        return False

    action_key = r"(?:action|method|operation|op|command|cmd|type)"
    assignment = rf"{action_key}[\"']?\s*[:=]\s*[\"']?"
    if re.search(
        assignment + r"(?:draft|auto[-_]?save|save[-_]?draft|upload|material)\b",
        payload,
    ):
        return False

    # Calibrated creator endpoint: POST /web_api/sns/vN/note is the note-create
    # action itself. Versioned sub-actions must explicitly say create/publish.
    if re.search(r"/web_api/sns/v\d+/note(?:[?#]|$)", url):
        return True
    return bool(
        re.search(assignment + r"(?:create|publish|release|submit)\b", payload)
        or re.search(r"/note/(?:create|publish|release|submit)(?:[/?#]|$)", url)
    )


def _red_centroid(png: bytes, host_w: float, host_h: float) -> "tuple[float, float] | None":
    """在 host 元素截图里找小红书红(#FF2442 附近)像素质心,换算回相对 host 的 CSS 坐标(处理 DPR)。

    返回 (cx, cy)(相对 host 左上,CSS px);红像素太少/Pillow 不可用 → None。同步函数,放 run_in_executor。"""
    try:
        import io  # noqa: PLC0415

        from PIL import Image  # noqa: PLC0415 懒 import,缺 Pillow 回退
    except Exception:  # noqa: BLE001
        return None
    try:
        im = Image.open(io.BytesIO(png)).convert("RGB")
    except Exception:  # noqa: BLE001
        return None
    pw, ph = im.size
    px = im.load()
    step = 2 if pw * ph > 200000 else 1  # 大图降采样提速
    sx = sy = n = 0
    for y in range(0, ph, step):
        for x in range(0, pw, step):
            r, g, b = px[x, y]
            if r > 200 and g < 110 and b < 130:  # 小红书红 #FF2442 附近
                sx += x
                sy += y
                n += 1
    if n < 30:
        return None
    # 截图像素 → host CSS 坐标(DPR = 截图宽 / host CSS 宽;device_scale_factor=1 时为 1)。
    sxr = (pw / host_w) if host_w else 1.0
    syr = (ph / host_h) if host_h else 1.0
    return ((sx / n) / (sxr or 1.0), (sy / n) / (syr or 1.0))


def _now_iso() -> str:
    return datetime.now(timezone.utc).isoformat()


def _extract_note_id(body: str) -> str:
    """Read a post ID only from the final response's direct result fields."""
    if not body:
        return ""
    try:
        data = json.loads(body)
    except (json.JSONDecodeError, TypeError):
        return ""
    if not isinstance(data, dict):
        return ""
    for container in (data.get("data"), data):
        if not isinstance(container, dict):
            continue
        for key in ("note_id", "noteId", "id"):
            value = container.get(key)
            if isinstance(value, str) and re.fullmatch(r"[0-9a-f]{20,32}", value):
                return value
    return ""


def _note_response_state(body: str) -> str:
    if not body:
        return "unknown"
    try:
        data = json.loads(body)
    except (json.JSONDecodeError, TypeError):
        return "unknown"
    if not isinstance(data, dict):
        return "unknown"
    outcomes: list[str] = []
    for container in (data, data.get("data")):
        if not isinstance(container, dict):
            continue
        if isinstance(container.get("success"), bool):
            outcomes.append("success" if container["success"] else "rejected")
        for key in ("code", "status_code", "error_code", "errcode"):
            if key not in container:
                continue
            value = container[key]
            if isinstance(value, bool):
                outcomes.append("success" if value else "rejected")
                continue
            try:
                outcomes.append("success" if int(value) == 0 else "rejected")
            except (TypeError, ValueError):
                normalized = str(value).strip().lower()
                if normalized in ("0", "success", "ok"):
                    outcomes.append("success")
                elif normalized:
                    outcomes.append("rejected")
    if "rejected" in outcomes:
        return "rejected"
    return "success" if "success" in outcomes else "unknown"




def _plain_text(md: str) -> str:
    """Markdown → 平台可读纯文本，同时保留段落分隔。

    先用共享 Markdown 渲染器解析语义，再提取可见文本，避免只删
    ``#``/``**`` 却遗留列表 ``-``、引用 ``>`` 和表格 ``|`` 等 Markdown 字面。
    """
    source = md or ""
    # The shared renderer intentionally supports a conservative Markdown
    # subset.  Normalize common authoring extensions locally so XHS receives
    # readable text rather than literal ``~~``/task boxes/raw HTML.
    source = re.sub(r"(?s)~~(?=\S)(.*?\S)~~", r"\1", source)
    source = re.sub(
        r"(?m)^(\s*(?:[-*+]\s+)?)\[[ xX]\]\s+",
        r"\1",
        source,
    )
    source = re.sub(r"(?i)<br\s*/?>", "\n", source)
    source = re.sub(r"(?i)</(?:p|div|section|article|li|h[1-6])\s*>", "\n", source)
    source = re.sub(r"(?is)<[a-z][^>]*>", "", source)
    source = re.sub(r"(?is)</[a-z][^>]*>", "", source)
    source = unescape(source)
    text = fk.markdown_plain(source)
    # Fail closed against renderer-extension drift: these constructs have
    # unambiguous Markdown-only meaning at line starts or in balanced pairs.
    text = re.sub(r"(?s)~~(?=\S)(.*?\S)~~", r"\1", text)
    text = re.sub(r"(?m)^\s*\[[ xX]\]\s+", "", text)
    return text.strip()


def _topic_tags(article: Article) -> tuple[str, ...]:
    return tuple("#" + key.strip() for key in article.keywords[:5] if key.strip())


def _render_plain_body_source(markdown: str, tags: tuple[str, ...]) -> str:
    body = _plain_text(markdown)
    suffix = ("\n" + " ".join(tags)) if tags else ""
    payload = body + suffix
    if len(payload) > _XHS_BODY_LIMIT:
        raise ContentRejectedError(
            f"小红书正文含话题共 {len(payload)} 字，超出 {_XHS_BODY_LIMIT} 字上限，"
            "已在进入编辑器前中止，请缩短内容后重试"
        )
    return payload


def _render_plain_body(article: Article) -> str:
    source = bk.strip_leading_title(article.content or "")
    return _render_plain_body_source(source, _topic_tags(article))


registry.register(CODE, lambda: XiaohongshuPublisher())
