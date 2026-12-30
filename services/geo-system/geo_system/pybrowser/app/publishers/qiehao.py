"""企鹅号(om.qq.com / 腾讯内容开放平台)图文发文 publisher(真站校准)。

平台形态(真站实测 2026-06-28):
  - 登录态:omtoken/omaccesstoken/srcaccessToken/userid(.om.qq.com)+ QQ 体系 ptcz/RK 等。
    已登录控制台 = om.qq.com/main/home(/main/index 会被踢回登录页 userAuth/index)。
  - 图文编辑器入口 = om.qq.com/main/creation/article(旧 /article/articleEdit 已 404)。
  - 编辑器:腾讯 ExEditor(ProseMirror)。标题是 contenteditable div.omui-inputautogrowing__inner
    (主标题「请输入标题（5-64个字）」+ 可选副标题「标题2」6-35);正文 div.ProseMirror.ExEditor-basic
    (合成 paste 注入,同 smzdm/weixin);插图走 paste-file 进 ProseMirror,ExEditor 自动上传腾讯图床。
    底部:发布 / 定时发布 / 存草稿 / 预览;封面/分类/标签/声明在点「发布」后的设置弹窗里。
  - ⚠ 账号需「实名认证」才可发文(编辑器底部红字提示);未实名账号 dry_run 可完整校准编辑器,
    但 --real 真发会被平台拦(本 publisher 诚实上报,不幻觉成功)。
  - AI/内容声明 = 编辑器或发布弹窗内「添加内容自主声明」。

铁律:dry_run 把标题/正文/插图填好,可打开发布设置弹窗,但**停在「确定发布」前绝不真发**。
"""

from __future__ import annotations

import asyncio
import base64
import json
import re
from datetime import datetime, timezone
from pathlib import PurePath
from typing import TYPE_CHECKING
from urllib.parse import urlsplit

from ..errors import (
    AccountBannedError,
    ContentRejectedError,
    FormatRepairExhaustedError,
    LoginRequiredError,
    PlatformDownError,
    UnknownError,
)
from ..logging import get_logger
from ..publish_protocol import (
    SUBMIT_STATE_FINAL_CONTINUATION,
    SUBMIT_STATE_FINAL_STARTED,
)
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

_log = get_logger("publishers.qiehao")
_NATIVE_CLIPBOARD_LOCK = asyncio.Lock()

CODE = "qiehao"
DESKTOP_EDITOR_RULE = {
    "hosts": ("om.qq.com",),
    "paths": ("/main/creation/article",),
    "title": (".omui-inputautogrowing__inner[contenteditable='true']",),
    "body": (".ProseMirror.ExEditor-basic[contenteditable='true']",),
    "final": ("button:has-text('发布')",),
    "final_labels": ("发布",),
    "blocked_final_labels": ("确定发布", "确认发布"),
    "blocked_final": ("button:has-text('确定发布')", "button:has-text('确认发布')"),
}
_HOME_URL = "https://om.qq.com/main/home"
_AUTH_COOKIE_NAMES = {"omtoken", "omaccesstoken", "srcaccessToken"}
_EDITOR_URL = "https://om.qq.com/main/creation/article"
# 标题:contenteditable div.omui-inputautogrowing__inner(取第一个=主标题)。
_TITLE_SEL = ".omui-inputautogrowing__inner[contenteditable='true']"
# 正文:腾讯 ExEditor 的 ProseMirror。
_BODY_SELECTORS = (
    ".ProseMirror.ExEditor-basic[contenteditable='true']",
    ".ProseMirror.ExEditor-basic",
)
_BODY_MARKER = "data-geo-qiehao-body"
_MARKED_BODY_SEL = f'[{_BODY_MARKER}="1"]'
_SUBMIT_RESPONSE_TIMEOUT_SECONDS = 30.0

# 标题:聚焦第一个标题 contenteditable → selectAll → execCommand insertText(ExEditor/omui 受控,
# execCommand 会派发 beforeinput/input 让框架 model 同步)。返回回读文本供校验。
_FILL_TITLE_JS = r"""(t)=>{
    const els=[...document.querySelectorAll(".omui-inputautogrowing__inner[contenteditable='true']")].filter(e=>e.offsetParent!==null);
    if(!els.length) return '__noel__';
    const el=els[0]; el.focus();
    try{ document.execCommand('selectAll',false,null); document.execCommand('delete',false,null); }catch(e){}
    try{ document.execCommand('insertText',false,t); }catch(e){}
    return (el.innerText||el.textContent||'').trim();
}"""
# 正文:所有操作只针对 resolver 标记的唯一安全编辑器。
_CLEAR_BODY_JS = r"""(sel)=>{const e=document.querySelector(sel); if(!e)return false; try{e.focus(); document.execCommand('selectAll',false,null); document.execCommand('delete',false,null); e.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'deleteContentBackward'})); return true;}catch(x){return false;}}"""
_SET_BODY_MODEL_JS = r"""(args)=>{
    const [sel,html]=args,el=document.querySelector(sel);
    if(!el)return false;
    const desc=el.pmViewDesc;
    const view=el.editorView||el.__editorView||(desc&&(desc.view||(desc.root&&desc.root.view)));
    if(!view||!view.state||typeof view.dispatch!=='function')return false;
    const parser=view.someProp&&(view.someProp('clipboardParser')||view.someProp('domParser'));
    if(!parser||(!parser.parseSlice&&!parser.parse))return false;
    try{
        const box=document.createElement('div');box.innerHTML=html;
        const slice=parser.parseSlice?parser.parseSlice(box):parser.parse(box).slice(0);
        const tr=view.state.tr.replaceSelection(slice).scrollIntoView();
        view.dispatch(tr);return true;
    }catch(e){return false;}
}"""
_INSERT_BODY_HTML_JS = r"""(args)=>{
    const [sel,html]=args,el=document.querySelector(sel);
    if(!el)return false;
    el.focus();
    const selection=window.getSelection(),range=document.createRange();
    range.selectNodeContents(el);range.collapse(false);selection.removeAllRanges();selection.addRange(range);
    try{
        const ok=document.execCommand('insertHTML',false,html)===true;
        if(ok)el.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'insertFromPaste'}));
        return ok;
    }catch(e){return false;}
}"""
# 插图:paste File 进 ProseMirror(ExEditor 拦截 → 上传腾讯图床 → 插 <img>)。
_PASTE_IMG_JS = r"""(args)=>{
    const sel=args[0],b64=args[1],mime=args[2],name=args[3];
    const el=document.querySelector(sel); if(!el)return false;
    const arr=Uint8Array.from(atob(b64),c=>c.charCodeAt(0));
    const f=new File([arr],name,{type:mime}); const dt=new DataTransfer(); dt.items.add(f);
    const ev=new ClipboardEvent('paste',{clipboardData:dt,bubbles:true,cancelable:true});
    try{Object.defineProperty(ev,'clipboardData',{value:dt});}catch(e){}
    el.focus(); el.dispatchEvent(ev); return true;
}"""
# 多图命门(同 smzdm):paste 前给已有 <img> 打标,读回只认新出现且 src 已是真实图床 http 的那张。
_MARK_SEEN_JS = r"""(sel)=>{const e=document.querySelector(sel); if(!e)return false; e.querySelectorAll('img').forEach(im=>im.setAttribute('data-geo-seen','1')); return true;}"""
_READ_NEW_IMG_JS = r"""(sel)=>{const e=document.querySelector(sel); if(!e)return ''; const im=[...e.querySelectorAll('img:not([data-geo-seen])')].find(x=>{const s=x.src||''; return /^https?:/.test(s)&&!s.startsWith('blob:')&&!s.startsWith('data:');}); return im?(im.src||''):'';}"""

# 实名未认证提示(--real 真发会被拦)。
_REALNAME_BLOCK_JS = r"""()=>[...document.querySelectorAll('*')].some(e=>{if(e.offsetParent===null||e.childElementCount>2)return false;const t=(e.textContent||'').trim();return t.length<=24&&/实名认证才可发文|需实名认证/.test(t);})"""


class QiehaoPublisher(ScaffoldPublisher):
    async def publish(
        self, page: "Page", account: Account, article: Article,
        opts: PublishOpts, on_step: "OnStep | None" = None,
    ) -> PublishResult:
        # Native title/body helpers are staged below. Keep the entry closed
        # until a real platform draft readback and all controls are verified.
        if opts.desktop_execution:
            raise PlatformDownError("企鹅号桌面草稿保存回读尚未验证，已在打开编辑器前停止")
        return await super().publish(page, account, article, opts, on_step)

    async def desktop_prepare_editor(self, page: "Page", account: Account) -> None:
        raise PlatformDownError("企鹅号桌面草稿保存回读尚未验证，已在打开编辑器前停止")

    code = CODE
    name = "企鹅号"
    editor_url = _EDITOR_URL

    async def classify_post_submit_navigation(
        self, page: "Page", article: Article
    ) -> str | None:
        """Management lacks a submitted-only marker; public article may qualify."""
        try:
            return await bk.classify_loaded_article_page(page, article.title, self.code)
        except Exception:  # noqa: BLE001 navigation evidence fails closed
            return None

    def desktop_editor_url(self, account: Account) -> str:
        return _EDITOR_URL

    async def check_health(self, page: "Page", account: Account) -> bool:
        """Verify the om.qq.com console without entering the article editor."""
        return await check_authenticated_shell(
            page,
            url=_HOME_URL,
            platform_name=self.name,
            auth_cookie_names=_AUTH_COOKIE_NAMES,
            login_url_markers=("userauth", "/login", "passport"),
            login_texts=("账号密码登录", "扫码登录", "手机验证码登录", "请先登录"),
            shell_selectors=(
                "[class*='omui-layout']",
                "[class*='side-menu']",
                "[class*='user-info']",
            ),
            shell_texts=("内容管理", "发布内容", "数据分析", "创作中心"),
            challenge_texts=("安全验证", "拖动滑块", "验证后继续"),
            max_wait_seconds=12.0,
        )

    async def open_editor(self, page: "Page", account: Account, article: Article) -> None:
        """直接进图文编辑器;若被踢回登录页则报 login_required。等正文 ProseMirror 出现。"""
        if not getattr(page, "_geo_desktop_editor_prepared", False):
            try:
                await page.goto(_EDITOR_URL, wait_until="commit", timeout=30000)
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError("打开企鹅号编辑器失败", detail=str(exc)) from exc
        try:
            await page.wait_for_load_state("load", timeout=20000)
        except Exception:  # noqa: BLE001
            pass
        await asyncio.sleep(4)
        url = (page.url or "")
        if "userAuth" in url or "/login" in url:
            raise LoginRequiredError("企鹅号登录态失效(被重定向到登录页)")
        # 顶部公告 banner 关掉(可能盖工具栏)。
        await self._dismiss_banner(page)
        # 等正文编辑器就绪；专用选择器失效时才启用安全检测器。
        editor = await fk.resolve_body_editor(
            page, _BODY_SELECTORS, timeout=20.0, marker=_BODY_MARKER
        )
        if editor is None:
            raise PlatformDownError("企鹅号正文编辑器(ProseMirror)未就绪或不安全")
        self._body_editor_root = editor.root
        self._body_editor_selector = editor.selector

    async def do_publish(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None",
    ) -> PublishResult:
        # Defence in depth for direct do_publish callers bypassing publish().
        if opts.desktop_execution:
            raise PlatformDownError("企鹅号桌面草稿保存回读尚未验证，已在填写前停止")
        # 1) 标题(主标题 contenteditable)。
        await self._step(on_step, "填标题")
        if opts.desktop_execution:
            await self._fill_title(page, (article.title or "").strip(), trusted_input=True)
        else:
            await self._fill_title(page, (article.title or "").strip())

        # 2) 正文 + 内嵌图(ProseMirror 合成 paste)。
        await self._step(on_step, "填正文+内嵌图")
        if opts.desktop_execution:
            await self._fill_body(page, article, trusted_input=True)
        else:
            await self._fill_body(page, article)

        # 3) dry_run 不点击任何文案为“发布”的控件；只验证唯一可见候选存在。
        if opts.dry_run:
            candidates = page.get_by_role("button", name="发布", exact=True)
            try:
                if await candidates.count() != 1 or not await candidates.first.is_visible():
                    raise PlatformDownError("dry-run 未找到唯一可见的企鹅号发布按钮")
            except PlatformDownError:
                raise
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError("dry-run 无法验证企鹅号发布按钮") from exc
            await self._step(on_step, "dry-run:已填充，停在发布按钮前")
            return PublishResult(platform_post_id="dry-run")

        # 真发:未实名账号会被平台拦,先诚实判定。归一 account_banned(而非 login_required)——
        # 账号其实已登录(cookie 有效),问题是未实名;若报 login_required 会触发 Go 徒劳重扫(重登成功
        # →再发又撞实名→死循环),account_banned 让 Go 冻结并把"需实名"真因呈现给用户(对齐 sohu/jianshu)。
        if await bk.eval_script(page, None, default=False, _func=_REALNAME_BLOCK_JS, _arg=None):
            raise AccountBannedError("企鹅号账号未实名认证,无法发文(需在 om.qq.com 完成实名认证后再发)")
        if on_step is None:
            raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
        await self._step(on_step, "打开发布设置")
        # 页面改版可能让首个“发布”直接提交；因此点击前先持久化主检查点。
        try:
            await on_step("进入企鹅号最终发布流程", SUBMIT_STATE_FINAL_STARTED)
        except Exception as exc:  # noqa: BLE001 no irreversible click has happened
            raise PlatformDownError(
                "企鹅号最终提交检查点未能持久化，已阻止真实发布",
                detail=str(exc),
            ) from exc
        return await self._real_publish(page, opts, on_step, article.title, checkpointed=True)

    async def _real_publish(
        self,
        page: "Page",
        opts: PublishOpts,
        on_step: "OnStep | None",
        article_title: str,
        checkpointed: bool = False,
    ) -> PublishResult:
        """真发链路:AI生成声明确认框 →(可选勾AI素材)→ 提交 →(若弹分类/封面设置)选分类+封面 → 最终提交。
        订阅提交 API 响应作权威成败信号;发布按钮/提交只点一次(防双发)。"""
        self._publish_entry_attempted = False
        self._ai_material_declaration_attempted = False
        self._declaration_advance_attempted = False
        self._content_declaration_attempted = False
        self._final_publish_attempted = False
        box: dict = {}
        submit_requests: set[object] = set()

        async def _capture(resp) -> None:
            if (
                box.get("done")
                or resp.request not in submit_requests
                or not _SUBMIT_API_RE.search(resp.url or "")
            ):
                return
            box["url_api"] = resp.url
            box["status"] = resp.status
            try:
                box["body"] = await resp.text()
            except Exception:  # noqa: BLE001
                box["body"] = ""
            box["done"] = True

        def _on_resp(resp) -> None:
            try:
                method = str(resp.request.method or "").upper()
            except Exception:  # noqa: BLE001
                return
            if (
                method == "POST"
                and resp.request in submit_requests
                and not box.get("done")
                and _SUBMIT_API_RE.search(resp.url or "")
            ):
                box["responded"] = True
                asyncio.ensure_future(_capture(resp))

        def _on_request(req) -> None:
            try:
                if (self._publish_entry_attempted or self._declaration_advance_attempted
                        or self._final_publish_attempted) and (
                    (req.method or "").upper() == "POST"
                    and _SUBMIT_API_RE.search(req.url or "")
                ):
                    submit_requests.add(req)
                    box["requested"] = True
                    if len(submit_requests) > 1:
                        box["request_ambiguous"] = True
            except Exception:  # noqa: BLE001
                return

        page.on("request", _on_request)
        page.on("response", _on_resp)
        final_started = checkpointed
        try:
            # 登录重定向发生在任何最终提交动作之前，仍属于可恢复的登录态失效。
            if _is_login_url(page.url or "") and not final_started:
                raise LoginRequiredError("企鹅号登录态失效(最终提交前被重定向到登录页)")
            if _is_login_url(page.url or ""):
                raise UnknownError(
                    "企鹅号最终检查点后被重定向到登录页，提交结果无法确认"
                )
            if on_step is None:
                raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
            if not final_started:
                try:
                    await on_step(
                        "进入企鹅号最终发布流程",
                        SUBMIT_STATE_FINAL_STARTED,
                    )
                except Exception as exc:  # noqa: BLE001 no publish click yet
                    raise PlatformDownError(
                        "企鹅号最终提交检查点未能持久化，已阻止真实发布",
                        detail=str(exc),
                    ) from exc
                final_started = True
            # The first publish control is ambiguous across platform versions:
            # it may open settings or submit immediately. Install request and
            # response listeners above before this one-shot click, and never
            # switch selectors after an exception because delivery is unknown.
            entry_state = await self._open_publish_dialog(page, box)
            if not _submission_observed(box):
                bk.require_publish_confirmation()
            # 1) 旧形态:点「发布」弹独立「AI生成声明」确认框 → 点其「提交」推进到发布设置。
            #    新形态(2026-07 真站改版 debug-4548):发布设置(封面/分类/自主声明)直接内联在编辑页,
            #    点「发布」不再弹此确认框——点不到「提交」不代表失败,直接进内联发布设置处理
            #    (自主声明/分类必选 + 底部「发布」真提交),故此步改 best-effort 不再硬抛。
            await self._step(on_step, "AI声明确认框:提交(若有)")
            async def _checkpoint(step: str, state: str = "") -> None:
                nonlocal final_started
                await on_step(step, state)
                if state == SUBMIT_STATE_FINAL_STARTED:
                    final_started = True
            try:
                # 旧版声明框“提交”只推进到发布设置；它不消耗真正底部发布所需的
                # continuation。监听仍覆盖此动作，以防平台版本漂移时意外产生提交请求。
                if not _submission_observed(box) and entry_state == "declaration":
                    if opts.declare_ai_generated:
                        await self._declare_ai_materials_in_dialog(page, box)
                    advanced = await self._advance_to_publish_settings_once(page, box)
                    if not advanced and not _submission_observed(box):
                        raise UnknownError("企鹅号声明弹窗状态与只读 DOM 不一致，禁止再次点击")
                    if advanced:
                        await asyncio.sleep(2.5)
                    if advanced and not _submission_observed(box):
                        entry_state = await self._read_publish_entry_state(page)
                if (
                    not _submission_observed(box)
                    and entry_state not in ("dialog", "inline")
                ):
                    raise UnknownError(
                        f"企鹅号首击后未明确进入发布设置(state={entry_state!r})，禁止再次点击"
                    )
                # 2) 处理发布设置(分类/自主声明);内联与弹层皆适用。旧版“提交”
                # 只负责推进到该设置页，不消耗 continuation；真正底部发布才是
                # 唯一的 continuation。首击若已产生权威提交请求则绝不再点底部。
                await self._step(on_step, "处理发布设置(分类/自主声明)")
                if not _submission_observed(box):
                    await self._handle_publish_settings(
                        page,
                        box,
                        opts.declare_ai_generated,
                        _checkpoint,
                        entry_state,
                    )
                # 3) 等提交 API 响应(权威成败)。
                loop = asyncio.get_event_loop()
                deadline = loop.time() + _SUBMIT_RESPONSE_TIMEOUT_SECONDS
                while loop.time() < deadline and not box.get("done"):
                    await asyncio.sleep(0.5)
            except UnknownError:
                raise
            except Exception as exc:  # noqa: BLE001 最终检查点之后结果一律不可安全重试
                if not final_started:
                    raise
                raise UnknownError(
                    "企鹅号最终提交已开始，但提交结果无法确认",
                    detail=f"exception_type={type(exc).__name__}",
                ) from exc
        finally:
            try:
                page.remove_listener("request", _on_request)
            except Exception:  # noqa: BLE001
                pass
            try:
                page.remove_listener("response", _on_resp)
            except Exception:  # noqa: BLE001
                pass

        _log.info("企鹅号发布提交响应", extra={"fields": {"status": box.get("status")}})
        if box.get("request_ambiguous"):
            raise UnknownError("企鹅号本次提交请求不唯一，结果待核验且禁止重试")
        if not box.get("done"):
            raise UnknownError("企鹅号最终提交后未收到本次提交 API 回执，禁止自动重试")
        if int(box.get("status") or 0) >= 500:
            raise UnknownError("企鹅号提交接口服务异常，结果无法确认，禁止自动重试")
        submit_state = _submit_response_state(box.get("body") or "")
        if submit_state == "rejected":
            raise ContentRejectedError("企鹅号发布接口明确拒绝，请登录平台查看具体原因")
        if box.get("status") != 200 or submit_state != "success":
            raise UnknownError("企鹅号提交响应无法解析，结果无法确认，禁止自动重试")
        # API 回执和 ID 仅供诊断与链接提取；最终状态由主流程导航门槛判定。
        aid = _extract_article_id(box.get("body") or "")
        if not aid:
            return PublishResult(submission_receipt="publish_api_accepted", published_at=_now_iso())
        return PublishResult(
            url=f"https://new.qq.com/rain/a/{aid}",
            platform_post_id=aid,
            published_at=_now_iso(),
        )

    async def _article_id_from_manage(self, page: "Page", article_title: str) -> str:
        """从内容管理页按精确标题核验；只有唯一匹配的 articleId 才可确认为成功。"""
        try:
            await page.goto("https://om.qq.com/main/management/articleManage", wait_until="commit", timeout=20000)
            await asyncio.sleep(3)
            if _is_login_url(page.url or ""):
                return ""
            ids = await bk.eval_script(
                page,
                None,
                default=[],
                _arg=(article_title or "").strip(),
                _func=r"""(title)=>{
                    const norm=(s)=>String(s||'').replace(/\s+/g,' ').trim();
                    const wanted=norm(title);
                    if(!wanted)return [];
                    const ids=[];
                    const nodes=[...document.querySelectorAll('a,[class*=title],[class*=Title]')]
                        .filter(e=>e.offsetParent!==null&&norm(e.textContent)===wanted);
                    for(const node of nodes){
                        const scope=node.closest('tr,li,[class*=item],[class*=Item],[class*=card],[class*=Card]')||node.parentElement;
                        const links=[node,...((scope&&scope.querySelectorAll)?scope.querySelectorAll('a[href]'):[])];
                        for(const link of links){
                            const href=link.href||link.getAttribute&&link.getAttribute('href')||'';
                            const m=href.match(/[?&]articleId=([0-9A-Za-z]+)/i)||href.match(/\/rain\/a\/([0-9A-Za-z]+)/i);
                            if(m)ids.push(m[1]);
                        }
                    }
                    return [...new Set(ids)];
                }""",
            )
            if isinstance(ids, list):
                unique = {str(value) for value in ids if value}
                if len(unique) == 1:
                    return unique.pop()
            return ""
        except Exception:  # noqa: BLE001
            return ""

    async def _declare_ai_materials_in_dialog(self, page: "Page", box: dict) -> None:
        """Select the unique AI-material declaration once inside its dialog."""
        if getattr(self, "_ai_material_declaration_attempted", False):
            raise UnknownError("企鹅号AI素材声明已尝试，禁止再次点击")
        declaration = await self._unique_visible(
            page.locator(
                ".omui-dialog-wrapper.open, [class*=aidialog], [role=dialog]"
            ).filter(has_text=re.compile(r"AI生成声明|图片素材由AI生成")),
            "AI声明弹窗",
        )
        option = await self._unique_visible(
            declaration.get_by_text("图片素材由AI生成", exact=True),
            "AI素材声明选项",
        )
        if await _submission_observed_after_settle(box):
            return
        self._ai_material_declaration_attempted = True
        try:
            await option.click(timeout=4000)
        except Exception as exc:  # noqa: BLE001
            raise UnknownError("企鹅号AI素材声明点击结果无法确认，禁止再次点击") from exc

    async def _visible_locator_items(self, locator) -> list:
        """Return every visible match without choosing ``first`` implicitly."""
        try:
            count = await locator.count()
            items = [locator.nth(index) for index in range(count)]
            return [item for item in items if await item.is_visible()]
        except Exception as exc:  # noqa: BLE001 read-only locator inspection
            raise UnknownError("企鹅号无法唯一解析发布控件，禁止点击") from exc

    async def _unique_visible(self, locator, description: str):
        visible = await self._visible_locator_items(locator)
        if len(visible) != 1:
            raise UnknownError(
                f"企鹅号{description}可见精确候选数为 {len(visible)}，禁止点击"
            )
        return visible[0]

    async def _settings_container(self, page: "Page", settings_state: str):
        if settings_state == "dialog":
            selector = (
                ".omui-dialog-wrapper.open, [class*=publishDialog], "
                "[class*=PublishDialog], [role=dialog]"
            )
        elif settings_state == "inline":
            selector = (
                "[class*=publishSetting], [class*=PublishSetting], "
                "[class*=publish-setting], [class*=publish_setting], "
                "[class*=article-publish], [class*=creation-footer]"
            )
        else:
            raise UnknownError("企鹅号未处于明确发布设置态，禁止解析最终发布按钮")
        return await self._unique_visible(page.locator(selector), "发布设置容器")

    async def _advance_to_publish_settings_once(self, page: "Page", box: dict) -> bool:
        """Advance the old declaration dialog to publish settings once.

        This legacy ``提交`` control is not the irreversible publish action and
        therefore must not consume the single continuation reserved for the
        bottom final-publish button. Locator discovery and clicking deliberately
        have no selector fallback.
        """
        declaration = await self._unique_visible(
            page.locator(
                ".omui-dialog-wrapper.open, [class*=aidialog], [role=dialog]"
            ).filter(has_text=re.compile(r"AI生成声明|图片素材由AI生成|无AI素材")),
            "AI声明弹窗",
        )
        button = await self._unique_visible(
            declaration.get_by_role("button", name="提交", exact=True),
            "AI声明推进按钮",
        )
        if await _submission_observed_after_settle(box):
            return False
        if getattr(self, "_declaration_advance_attempted", False):
            raise UnknownError("企鹅号AI声明推进已尝试，禁止再次点击")
        self._declaration_advance_attempted = True
        try:
            await button.click(timeout=4000)
        except Exception as exc:  # noqa: BLE001 delivery is ambiguous; never retry
            raise UnknownError("企鹅号AI声明推进点击结果无法确认，禁止再次点击") from exc
        return True

    async def _handle_publish_settings(
        self,
        page: "Page",
        box: dict,
        declare_ai: bool = False,
        on_step: "OnStep | None" = None,
        settings_state: str | None = None,
    ) -> None:
        """AI 声明确认框「提交」后,编辑器内联出现发布设置:分类(常自动默认如「财经」)、标签(可选)、
        **自主声明(必选,红字「请选择自主声明」)**。须:确保分类已选 + 选自主声明 + 点底部「发布」真提交。
        仅在尚未收到提交响应时操作。declare_ai=True 时自主声明选「该文章由AI生成」。"""
        await asyncio.sleep(1.5)
        if await _submission_observed_after_settle(box):
            return
        # 1) 分类(必选):若仍显示"请选择分类"红字则点开下拉选第一个;已自动默认(如财经)则跳过。
        try:
            if await page.get_by_text("请选择分类", exact=True).count() > 0:
                await page.locator(".omui-select,[class*=select],[class*=category]").first.click(timeout=3000)
                await asyncio.sleep(0.8)
                await page.locator(".omui-select-dropdown li, [class*=option], [class*=dropdown] li").first.click(timeout=3000)
                await asyncio.sleep(0.6)
        except Exception as exc:  # noqa: BLE001
            _log.info("企鹅号分类 best-effort", extra={"fields": {"err": str(exc)}})
        # 2) 自主声明(必选):点「添加内容自主声明」打开选项 → 选项 → 确定。
        settings = await self._settings_container(page, settings_state)
        await self._select_content_declaration(page, settings, box, declare_ai)
        if await _submission_observed_after_settle(box):
            return
        # 3) 只在已经确认的设置容器内枚举全部可见精确候选并要求唯一。
        publish_button = await self._unique_visible(
            settings.get_by_role("button", name="发布", exact=True),
            "最终发布按钮",
        )
        if on_step is None:
            raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
        if getattr(self, "_final_publish_attempted", False):
            raise UnknownError("企鹅号最终发布 continuation 已尝试，禁止再次点击")
        # Persisting the continuation or clicking may time out after taking
        # effect, so latch before either operation and never retry in-process.
        self._final_publish_attempted = True
        await on_step("确认企鹅号最终发布", SUBMIT_STATE_FINAL_CONTINUATION)
        # continuation 可能让并发响应监听获得权威信号；真正 click 前最后一刻复核。
        if await _submission_observed_after_settle(box):
            return
        bk.note_final_publish_click(page)
        try:
            await publish_button.click(timeout=5000)
            bk.note_final_publish_click_completed(page)
        except Exception as exc:  # noqa: BLE001 点击送达不可证明，禁止切换选择器再次点击
            raise UnknownError("企鹅号最终发布点击结果无法确认，禁止再次点击") from exc
        await asyncio.sleep(2.0)

    async def _select_content_declaration(
        self,
        page: "Page",
        settings,
        box: dict,
        declare_ai: bool = False,
    ) -> None:
        """选「内容自主声明」(必选):点「添加内容自主声明」→ 弹层选项 → 确定。

        企鹅号要求声明作品来源(真站选项:暂无声明/该文章由AI生成/该文章由AI辅助创作/取材网络/内容包含营销广告…)。
        declare_ai=True → 选「该文章由AI生成」(满足 AI 标识);否则选「暂无声明」(满足必填)。
        every action is scoped, unique and clicked at most once."""
        if getattr(self, "_content_declaration_attempted", False):
            raise UnknownError("企鹅号自主声明流程已尝试，禁止再次点击")
        trigger = await self._unique_visible(
            settings.get_by_text(
                re.compile(r"^(添加内容自主声明|请选择自主声明)$")
            ),
            "自主声明入口",
        )
        if await _submission_observed_after_settle(box):
            return
        self._content_declaration_attempted = True
        try:
            await trigger.click(timeout=4000)
        except Exception as exc:  # noqa: BLE001
            raise UnknownError("企鹅号自主声明入口点击结果无法确认，禁止再次点击") from exc
        await asyncio.sleep(1.2)

        option_text = "该文章由AI生成" if declare_ai else "暂无声明"
        overlays = page.locator(
            ".omui-dialog-wrapper.open, [class*=dialog], [role=dialog], "
            "[class*=popover], [class*=dropdown]"
        ).filter(has=page.get_by_text(option_text, exact=True))
        overlay = await self._unique_visible(overlays, "自主声明选项容器")
        option = await self._unique_visible(
            overlay.get_by_text(option_text, exact=True),
            "自主声明选项",
        )
        if await _submission_observed_after_settle(box):
            return
        try:
            await option.click(timeout=4000)
        except Exception as exc:  # noqa: BLE001
            raise UnknownError("企鹅号自主声明选项点击结果无法确认，禁止再次点击") from exc

        confirm = await self._unique_visible(
            overlay.get_by_role("button", name="确定", exact=True),
            "自主声明确定按钮",
        )
        if await _submission_observed_after_settle(box):
            return
        try:
            await confirm.click(timeout=4000)
        except Exception as exc:  # noqa: BLE001
            raise UnknownError("企鹅号自主声明确定点击结果无法确认，禁止再次点击") from exc
        await asyncio.sleep(0.8)

    # ── helpers ──────────────────────────────────────────────────────────────
    async def _fill_title(
        self, page: "Page", title: str, *, trusted_input: bool = False
    ) -> None:
        if not await bk.has_element(page, "css", _TITLE_SEL, "", 15.0):
            raise PlatformDownError("企鹅号标题框未出现")
        if trusted_input:
            titles = page.locator(_TITLE_SEL)
            if await titles.count() != 1:
                raise PlatformDownError("企鹅号主标题输入框不唯一，已停止")
            target = titles.first
            await target.click()
            await target.press("ControlOrMeta+A")
            await page.keyboard.insert_text(title)
            if (await target.inner_text()).strip() != title:
                raise PlatformDownError("企鹅号标题真实输入未生效，已停止")
            return
        got = await bk.eval_script(page, None, default="", _func=_FILL_TITLE_JS, _arg=title)
        if got == "__noel__":
            raise PlatformDownError("企鹅号标题 contenteditable 未找到")
        _log.info("企鹅号标题回读", extra={"fields": {"length": len(str(got or ""))}})

    async def _fill_body(
        self, page: "Page", article: Article, *, trusted_input: bool = False
    ) -> None:
        active: dict[str, fk.DetectedEditor | None] = {
            "editor": await fk.resolve_body_editor(
                page, _BODY_SELECTORS, timeout=20.0, marker=_BODY_MARKER
            )
        }
        if active["editor"] is None:
            raise PlatformDownError("企鹅号正文 ProseMirror 未找到或不安全")
        md = bk.strip_leading_title(article.content or "")
        if not md.strip():
            raise FormatRepairExhaustedError("企鹅号正文为空，无法执行格式修复")
        html = await render_publish_body_html(page, md)
        editor = active["editor"]
        if editor is None:
            raise PlatformDownError("企鹅号正文编辑器已失效")
        if trusted_input and _HTML_IMG_TAG_RE.search(html):
            raise PlatformDownError("企鹅号桌面正文图片尚无真实浏览器上传验证，已停止")
        html = mdrender.apply_inline_style(
            html if trusted_input else await self._upload_and_rewrite_images(
                editor.root, editor.selector, html, article.inline_images or {}
            )
        )

        async def render(_source: str) -> str:
            return html

        async def clear() -> None:
            editor = active["editor"]
            if editor is None:
                raise PlatformDownError("企鹅号正文编辑器在自动修复期间丢失")
            if trusted_input:
                target = editor.root.locator(editor.selector)
                if await target.count() != 1:
                    raise PlatformDownError("企鹅号正文编辑器不唯一，已停止")
                if (await target.inner_text()).strip():
                    await target.click()
                    await target.press("ControlOrMeta+A")
                    await target.press("Backspace")
                    if (await target.inner_text()).strip():
                        raise PlatformDownError("企鹅号正文真实清空未生效，已停止")
            else:
                await self._clear_body(editor.root, editor.selector)

        async def trusted_paste(html: str) -> bool:
            route = urlsplit(str(page.url or ""))
            if (route.scheme, route.hostname) != ("https", "om.qq.com"):
                raise PlatformDownError("企鹅号编辑器域名变化，已停止")
            editor = active["editor"]
            if editor is None:
                return False
            target = editor.root.locator(editor.selector)
            if await target.count() != 1:
                return False
            async with _NATIVE_CLIPBOARD_LOCK:
                prepared = False
                try:
                    await page.context.grant_permissions(
                        ["clipboard-write"], origin="https://om.qq.com"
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
                        page, None, default=False,
                        _func="async () => { await navigator.clipboard.writeText(''); return true; }",
                        _arg=None,
                    )
                    if not cleared:
                        raise PlatformDownError("企鹅号剪贴板清理失败，已停止")

        async def model_write(html: str) -> bool:
            editor = active["editor"]
            if editor is None:
                return False
            written = bool(
                await bk.eval_script(
                    editor.root,
                    None,
                    default=False,
                    _func=_SET_BODY_MODEL_JS,
                    _arg=[editor.selector, html],
                )
            )
            await asyncio.sleep(0.8)
            return written

        async def paste_write(html: str) -> bool:
            editor = active["editor"]
            if editor is None:
                return False
            written = await bk.synthetic_paste_html(
                editor.root, editor.selector, html
            )
            await asyncio.sleep(0.8)
            return written

        async def insert_html_write(html: str) -> bool:
            editor = active["editor"]
            if editor is None:
                return False
            written = bool(
                await bk.eval_script(
                    editor.root,
                    None,
                    default=False,
                    _func=_INSERT_BODY_HTML_JS,
                    _arg=[editor.selector, html],
                )
            )
            await asyncio.sleep(0.8)
            return written

        strategies = (
                (bk.BodyWriteStrategy("trusted_browser_paste", render, clear, trusted_paste),)
                if trusted_input else (
                bk.BodyWriteStrategy(
                    "prosemirror_model", render, clear, model_write
                ),
                bk.BodyWriteStrategy(
                    "html_only_paste", render, clear, paste_write
                ),
                bk.BodyWriteStrategy(
                    "insert_html", render, clear, insert_html_write
                ),
                )
            )
        result = await bk.execute_body_write_repair(
            authoritative_source=md,
            capability="rich",
            strategies=strategies,
        )
        if not result.dispatched:
            raise FormatRepairExhaustedError(
                "企鹅号真实输入或格式核验失败，已在最终提交前中止" if trusted_input else
                "企鹅号三条安全正文写入路径均失败，已在最终提交前中止",
                detail=f"reason={result.reason};strategy={result.strategy}",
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
        editor = active["editor"]
        if editor is not None:
            self._body_editor_root = editor.root
            self._body_editor_selector = editor.selector


    async def _clear_body(self, root: object, selector: str) -> None:
        cleared = await bk.eval_script(
            root, None, default=False, _func=_CLEAR_BODY_JS, _arg=selector
        )
        if not cleared:
            raise PlatformDownError("企鹅号正文编辑器无法清空")
        await asyncio.sleep(0.3)

    async def _upload_and_rewrite_images(
        self, root: object, selector: str, html: str, inline: dict[str, str]
    ) -> str:
        # Validate every source before the first paste. A later missing image must
        # never leave an earlier image uploaded and invite another strategy to retry.
        local_by_src: dict[str, str] = {}
        for match in _HTML_IMG_TAG_RE.finditer(html):
            src_match = _IMG_SRC_RE.search(match.group(0))
            if not src_match or not src_match.group(1):
                raise PlatformDownError("企鹅号正文图片缺少 src")
            src = src_match.group(1)
            local = _resolve_inline_local(src, inline)
            if not local:
                raise PlatformDownError("企鹅号正文图片缺少可上传的本地文件")
            try:
                with open(local, "rb") as image:
                    image.read(1)
            except OSError as exc:
                raise PlatformDownError("企鹅号正文图片本地文件不可读") from exc
            local_by_src[src] = local

        uploaded: dict[str, str] = {}

        async def _repl(m: "re.Match") -> str:
            sm = _IMG_SRC_RE.search(m.group(0))
            local = local_by_src[sm.group(1)]
            url = uploaded.get(local)
            if url is None:
                url = await self._upload_inline(root, selector, local)
                uploaded[local] = url
            if not url:
                raise PlatformDownError("企鹅号正文图片上传失败")
            return '<img src="' + mdrender.escape_html(url) + '" />'

        return await _async_sub(_HTML_IMG_TAG_RE, _repl, html)


    async def _upload_inline(
        self, root: object, selector: str, local_path: str
    ) -> str:
        try:
            data = open(local_path, "rb").read()
        except OSError:
            return ""
        b64 = base64.b64encode(data).decode("ascii")
        mime = _mime_from_ext(local_path)
        name = PurePath(local_path).name
        await bk.eval_script(
            root, None, default=False, _func=_MARK_SEEN_JS, _arg=selector
        )
        try:
            await root.evaluate(_PASTE_IMG_JS, [selector, b64, mime, name])
        except Exception as exc:  # noqa: BLE001
            raise UnknownError("企鹅号正文图片 paste 结果不明，禁止再次派发") from exc
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 30.0
        while loop.time() < deadline:
            url = await bk.eval_script(
                root,
                None,
                default="",
                _func=_READ_NEW_IMG_JS,
                _arg=selector,
            )
            if isinstance(url, str) and url.startswith("http"):
                return url
            await asyncio.sleep(0.6)
        raise UnknownError("企鹅号正文图片上传结果不明，禁止再次派发")

    async def _open_publish_dialog(self, page: "Page", box: dict) -> str:
        """单击首个「发布」入口；它可能打开设置，也可能因版本漂移直接提交。

        ⭐omui/ExEditor 是框架绑定元素,合成 .click() 落空 → 必须 Playwright 真实 click
        (同 smzdm「设为封面图」/xhs d-select 教训)。返回只读 DOM 状态。"""
        publish_button = page.get_by_role("button", name="发布", exact=True).first
        try:
            await publish_button.wait_for(state="visible", timeout=5000)
        except Exception as exc:  # noqa: BLE001 no click has been attempted
            raise PlatformDownError("企鹅号未找到首个发布按钮") from exc
        if await _submission_observed_after_settle(box):
            return "none"
        if getattr(self, "_publish_entry_attempted", False):
            raise UnknownError("企鹅号首个发布已尝试，禁止再次点击")
        self._publish_entry_attempted = True
        bk.note_final_publish_click(page)
        try:
            await publish_button.click(timeout=5000)
            bk.note_final_publish_click_completed(page)
        except Exception as exc:  # noqa: BLE001 the click may have reached the platform
            raise UnknownError("企鹅号首个发布点击结果无法确认，禁止更换选择器再次点击") from exc
        await asyncio.sleep(3.0)
        state = await self._read_publish_entry_state(page)
        _log.info("企鹅号 点发布后状态", extra={"fields": {"opened_click": True, "state": state}})
        return state

    async def _read_publish_entry_state(self, page: "Page") -> str:
        """Read the post-click DOM without interaction and return a closed state set."""
        state = await bk.eval_script(
            page, None, default="none", _arg=None,
            _func=r"""()=>{
                const txt=(document.body.innerText||'');
                const visibleDialogs=[...document.querySelectorAll('[class*=dialog],[class*=modal],[class*=Dialog],[class*=Modal],[role=dialog]')]
                    .filter(e=>e.offsetParent!==null);
                const declaration=visibleDialogs.find(e=>/AI生成声明|图片素材由AI生成|无AI素材/.test(e.textContent||'') && /提交/.test(e.textContent||''));
                if(declaration) return 'declaration';
                if(/请选择分类|选择封面|添加封面|确定发布|发布设置|单图|三图/.test(txt) && /确定发布|请选择分类|封面/.test(txt)){
                    // 进一步确认是可见的弹窗层
                    const dlg=visibleDialogs.find(e=>/确定发布|请选择分类|封面/.test(e.textContent||''));
                    if(dlg) return 'dialog';
                }
                if(/实名认证|去认证|完成实名|身份认证/.test(txt)){
                    const m=[...document.querySelectorAll('[class*=dialog],[class*=modal],[role=dialog]')].find(e=>e.offsetParent!==null && /实名/.test(e.textContent||''));
                    if(m) return 'realname';
                }
                // 新形态:发布设置(自主声明/分类/封面)直接内联在编辑页(非弹层)。
                if(/请选择自主声明|添加内容自主声明/.test(txt) && /请选择分类|单图|三图|封面/.test(txt)){
                    return 'inline';
                }
                return 'none';
            }""",
        )
        return state if state in ("declaration", "dialog", "inline", "realname", "none") else "none"

    async def _dismiss_banner(self, page: "Page") -> None:
        """关顶部「全平台共享」公告 banner(best-effort:点其关闭按钮,点不到就隐藏容器,避免遮挡工具栏)。"""
        await bk.eval_script(
            page, None, default=None, _arg=None,
            _func=r"""()=>{const host=[...document.querySelectorAll('div,section')].find(e=>e.offsetParent!==null&&/全平台共享|腾讯系全平台/.test(e.textContent||'')&&(e.textContent||'').length<120); if(!host)return; const btn=host.querySelector('[class*=close],.omui-icon-close,[aria-label*=关闭]'); if(btn){try{btn.click();return;}catch(e){}} host.style.display='none';}""",
        )


# ── 纯逻辑辅助 ────────────────────────────────────────────────────────────────
_HTML_IMG_TAG_RE = re.compile(r"(?i)<img\b[^>]*>")
_IMG_SRC_RE = re.compile(r"""(?i)\bsrc\s*=\s*["']([^"']*)["']""")

# 发布提交 API(真发权威成败信号源)。真站校准(2026-06-28):发布走 POST om.qq.com/marticlepublish/omPublish。
# ⚠ 绝不能宽匹配 "marticlepublish"(其下 rainbow/getSelfDeclareLocation 是自主声明省市数据,会误命中→
# box.done 提前置位致流程早退不点发布)。只认精确的 omPublish 端点。
_SUBMIT_API_RE = re.compile(r"om\.qq\.com/marticlepublish/omPublish", re.I)


# 文章 id(omPublish 后从响应或内容管理取);企鹅号文章公开 URL = new.qq.com/rain/a/<articleId>。
_ARTICLE_ID_RE = re.compile(r'"(?:article_id|articleId|aid|id)"\s*:\s*"([0-9A-Za-z]{8,})"')


def _submission_observed(box: dict) -> bool:
    """True as soon as an authoritative submit request or response is observed."""
    return bool(box.get("requested") or box.get("responded") or box.get("done"))


async def _submission_observed_after_settle(box: dict) -> bool:
    """Give queued listeners two bounded turns, then read the authoritative latch."""
    await asyncio.sleep(0)
    await asyncio.sleep(0)
    return _submission_observed(box)


def _is_login_url(url: str) -> bool:
    lowered = (url or "").lower()
    return "userauth" in lowered or "/login" in lowered or "passport" in lowered


def _now_iso() -> str:
    return datetime.now(timezone.utc).isoformat()


def _extract_article_id(body: str) -> str:
    """从 omPublish 响应抽 articleId(response.data.article_id 优先,正则兜底)。"""
    if not body:
        return ""
    try:
        d = json.loads(body)
        if isinstance(d, dict):
            for container in (d.get("data"), d.get("response"), d):
                if isinstance(container, dict):
                    for k in ("article_id", "articleId", "aid", "id"):
                        v = container.get(k)
                        if v and isinstance(v, (str, int)) and len(str(v)) >= 8:
                            return str(v)
    except (json.JSONDecodeError, TypeError):
        pass
    m = _ARTICLE_ID_RE.search(body)
    return m.group(1) if m else ""


def _submit_ok(body: str) -> bool:
    """解析企鹅号发布提交响应判成功。企鹅号格式:{"response":{"code":0,"msg":"success"},"data":{...}};
    也兼容顶层 ret/code/errcode==0。无法解析=判失败(绝不幻觉成功)。"""
    if not body:
        return False
    try:
        d = json.loads(body)
    except (json.JSONDecodeError, TypeError):
        return False
    if not isinstance(d, dict):
        return False
    # 企鹅号嵌套 response.code。
    resp = d.get("response")
    if isinstance(resp, dict) and "code" in resp:
        try:
            return int(resp["code"]) == 0
        except (TypeError, ValueError):
            return str(resp["code"]) in ("0", "success", "ok")
    # 顶层错误码。
    for key in ("ret", "code", "errcode", "error_code", "retcode"):
        if key in d:
            try:
                return int(d[key]) == 0
            except (TypeError, ValueError):
                return str(d[key]) in ("0", "success", "ok")
    data = d.get("data")
    if isinstance(data, dict):
        return bool(data.get("article_id") or data.get("id") or data.get("aid") or data.get("articleId"))
    return False


def _submit_response_state(body: str) -> str:
    if not body:
        return "unknown"
    try:
        data = json.loads(body)
    except (json.JSONDecodeError, TypeError):
        return "unknown"
    if not isinstance(data, dict):
        return "unknown"
    response = data.get("response")
    containers = (response, data)
    for container in containers:
        if not isinstance(container, dict):
            continue
        for key in ("code", "ret", "errcode", "error_code", "retcode"):
            if key not in container:
                continue
            value = container[key]
            try:
                return "success" if int(value) == 0 else "rejected"
            except (TypeError, ValueError):
                normalized = str(value).strip().lower()
                if normalized in ("0", "success", "ok"):
                    return "success"
                return "rejected" if normalized else "unknown"
    return "success" if _extract_article_id(body) else "unknown"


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


registry.register(CODE, lambda: QiehaoPublisher())
