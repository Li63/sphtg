"""什么值得买(post.smzdm.com)原创文章 publisher(真站校准 account 26)。

平台形态(真站实测):
  - 整站套腾讯云 WAF + 防水墙滑块;登录时手动过一次滑块后,清算 cookie(w_tsfp)随登录态落库,
    之后带 cookie 无头访问零挑战放行(已验)。
  - 发文入口链:zhiyou.smzdm.com/user(个人中心)→「打开编辑器写作」→ post.smzdm.com/tougao/(投稿引导页)
    →「发布新文章」(动态创建草稿)→ post.smzdm.com/edit/<draft-id>(真编辑器)。
  - 编辑器:标题 input[placeholder=请输入文章标题];正文 .ProseMirror.z-editor--em(ProseMirror,合成 paste);
    内嵌图走工具栏/粘贴上传 smzdm 图床;封面单独设。

铁律:dry_run 把标题/正文/插图/封面填好,但**停在「发布/提交」前绝不真发**。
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
    ContentRejectedError,
    FormatRepairExhaustedError,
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

_log = get_logger("publishers.smzdm")

CODE = "smzdm"
_TOUGAO_URL = "https://post.smzdm.com/tougao/"
DESKTOP_EDITOR_RULE = {
    "hosts": ("post.smzdm.com",),
    "paths": ("/edit/",),
    "title": ("input[placeholder*='标题']", "textarea[placeholder*='标题']"),
    "body": (".ProseMirror.z-editor--em[contenteditable='true']",),
    "final": (
        "button:text-is('发布')",
        "button:text-is('提交审核')",
        "button:text-is('发布文章')",
    ),
    "final_labels": ("发布", "提交审核", "发布文章"),
    "blocked_final_labels": ("提交", "提交审核", "发布文章", "确认发布", "确定发布"),
    "blocked_final": (
        "button:has-text('提交审核')",
        "button:has-text('发布文章')",
        "button:has-text('提交')",
    ),
}
_AUTH_COOKIE_NAMES = {"sess"}
_TITLE_SEL = "input[placeholder*='标题'], textarea[placeholder*='标题']"
_BODY_SELECTORS = (
    ".ProseMirror.z-editor--em[contenteditable='true']",
    ".ProseMirror.z-editor--em",
    ".ProseMirror[contenteditable='true']",
)
_BODY_MARKER = "data-geo-smzdm-body"
_BODY_MARKED_SELECTOR = f'[{_BODY_MARKER}="1"]'
# Bare "提交" is blocked by the desktop gate but is not an authorized
# publisher target until a real final-area selector has been verified.
_PUBLISH_BTN_TEXTS = ("发布", "提交审核", "发布文章")
# Keep the interactive confirmation window unchanged. A slow submit response
# can still arrive after it closes; the remainder is passive observation only.
_CONFIRM_OBSERVATION_S = 30.0
_RECEIPT_OBSERVATION_S = 90.0

# Only semantic controls on the article editor can be considered a final
# action. An unrelated span/div saying "提交" must not satisfy dry-run or be
# clicked after a durable checkpoint. A missing or ambiguous control fails
# closed until the live editor's exact final area has been verified.
_MARK_PUBLISH_CONTROL_JS = r"""(texts) => {
    document.querySelectorAll('[data-geo-smzdm-publish="1"]').forEach(
        e => e.removeAttribute('data-geo-smzdm-publish'));
    if (location.protocol !== 'https:' || location.hostname !== 'post.smzdm.com' ||
        !/^\/edit\/[a-z0-9]+\/?$/i.test(location.pathname)) return 'wrong-editor';
    const label = e => (e.tagName === 'INPUT' ? e.value : e.textContent || '').replace(/\s+/g, '').trim();
    const visible = e => {
        const style = getComputedStyle(e), rect = e.getBoundingClientRect();
        return rect.width > 0 && rect.height > 0 && style.display !== 'none' &&
          style.visibility !== 'hidden' && style.pointerEvents !== 'none';
    };
    const controls = [...document.querySelectorAll('button,[role="button"],input[type="submit"]')]
      .filter(e => texts.includes(label(e)) && visible(e) && !e.disabled &&
        e.getAttribute('aria-disabled') !== 'true' &&
        !/(?:^|\s)(?:disabled|is-disabled)(?:\s|$)/i.test(String(e.className)) &&
        !e.closest('dialog,[role="dialog"],.el-dialog'));
    if (controls.length !== 1) return controls.length ? 'ambiguous' : 'missing';
    controls[0].setAttribute('data-geo-smzdm-publish', '1');
    return 'ready';
}"""

_CLICK_MARKED_PUBLISH_JS = r"""(texts) => {
    const marked = [...document.querySelectorAll('[data-geo-smzdm-publish="1"]')];
    if (marked.length !== 1) return false;
    const e = marked[0];
    if (!e.matches('button,[role="button"],input[type="submit"]')) return false;
    const label = (e.tagName === 'INPUT' ? e.value : e.textContent || '').replace(/\s+/g, '').trim();
    const style = getComputedStyle(e), rect = e.getBoundingClientRect();
    if (!texts.includes(label) || !rect.width || !rect.height || e.disabled ||
        style.display === 'none' || style.visibility === 'hidden' ||
        style.pointerEvents === 'none' || e.getAttribute('aria-disabled') === 'true') return false;
    e.click();
    return true;
}"""

_FIND_NEW_ARTICLE_HREF_JS = r"""() => { for(const a of document.querySelectorAll('a[href]')){ const t=(a.textContent||'').trim(); if(/发布新文章|发布文章|写文章/.test(t) && /\/edit\//.test(a.href)) return a.href; } return ''; }"""
# ProseMirror 删除全文后通常会留下 <p><br></p> 占位；共享修复器会正确地把这个段落视为
# 非空结构并拒绝下一条策略。派发模型事件前先归一为真正空 DOM，确保 fallback 可继续。
_CLEAR_BODY_JS = r"""sel => {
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
}"""
# 内嵌图 paste File(smzdm ProseMirror 同微信:拦截图片 paste → 上传图床 → 插 <img>)。
_PASTE_IMG_JS = r"""(args) => {
    const sel=args[0],b64=args[1],mime=args[2],name=args[3];
    const el=document.querySelector(sel);
    if(!el) return false;
    const arr=Uint8Array.from(atob(b64),c=>c.charCodeAt(0));
    const f=new File([arr],name,{type:mime}); const dt=new DataTransfer(); dt.items.add(f);
    const ev=new ClipboardEvent('paste',{clipboardData:dt,bubbles:true,cancelable:true});
    try{Object.defineProperty(ev,'clipboardData',{value:dt});}catch(e){}
    el.focus(); el.dispatchEvent(ev); return true;
}"""
# 多图命门:paste 前给正文已有 <img> 打标 data-geo-seen,paste 后只认「新出现」的那张(否则多图时
# 上一张已是图床 http URL 仍留在正文,「读最后一张图」会把上一张的 URL 误当当前图返回 → 第2张起被前图覆盖)。
_MARK_SEEN_JS = r"""sel => {
    const e=document.querySelector(sel); if(!e) return false;
    e.querySelectorAll('img').forEach(im=>im.setAttribute('data-geo-seen','1')); return true;
}"""
# 读「新出现」且 src 已是真实图床 http(非 blob/data)的那张图(图床上传完成的信号)。
_READ_NEW_IMG_JS = r"""sel => {
    const e=document.querySelector(sel); if(!e) return '';
    const im=[...e.querySelectorAll('img:not([data-geo-seen])')].find(x=>{const s=x.src||''; return /^https?:/.test(s) && !s.startsWith('blob:') && !s.startsWith('data:');});
    return im ? (im.src||'') : '';
}"""


class SmzdmPublisher(ScaffoldPublisher):
    code = CODE
    name = "什么值得买"
    editor_url = _TOUGAO_URL

    async def classify_post_submit_navigation(
        self, page: "Page", article: Article
    ) -> str | None:
        """No submitted-list marker exists; a loaded public post may qualify."""
        try:
            return await bk.classify_loaded_article_page(page, article.title, self.code)
        except Exception:  # noqa: BLE001 navigation evidence fails closed
            return None

    def desktop_editor_url(self, account: Account) -> str:
        # A fresh /edit/<id> is created by the authenticated submission page.
        return _TOUGAO_URL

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
        """Verify the read-only submission landing page without creating a draft."""
        return await check_authenticated_shell(
            page,
            url=_TOUGAO_URL,
            platform_name=self.name,
            auth_cookie_names=_AUTH_COOKIE_NAMES,
            login_url_markers=("/user/login", "passport", "signin"),
            login_texts=("账号登录", "短信登录", "扫码登录", "登录后继续"),
            shell_selectors=(
                "[class*='user-info']",
                "[class*='tougao']",
                "[class*='contribute']",
            ),
            shell_texts=("发布新文章", "打开编辑器写作", "我的原创", "投稿"),
            challenge_texts=("拖动滑块完成拼图", "请完成安全验证", "防水墙"),
        )

    async def open_editor(self, page: "Page", account: Account, article: Article | None) -> None:
        """tougao 引导页 →「发布新文章」(动态 edit/<id>)→ 进编辑器,等标题框出现。"""
        if getattr(page, "_geo_desktop_editor_prepared", False):
            return
        try:
            await page.goto(_TOUGAO_URL, wait_until="commit", timeout=30000)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("打开 smzdm 投稿页失败", detail=str(exc)) from exc
        try:
            await page.wait_for_load_state("load", timeout=20000)
        except Exception:  # noqa: BLE001
            pass
        await asyncio.sleep(3)
        href = await bk.eval_script(page, None, default="", _func=_FIND_NEW_ARTICLE_HREF_JS, _arg=None)
        if not href:
            raise PlatformDownError("smzdm「发布新文章」入口未找到(投稿页结构变化?)")
        target = urlsplit(href)
        if (
            target.scheme != "https"
            or target.netloc != "post.smzdm.com"
            or not re.fullmatch(r"/edit/[a-z0-9]+/?", target.path, re.I)
            or target.query
            or target.fragment
        ):
            raise PlatformDownError("smzdm 投稿入口不是受限编辑器 URL，已停止导航")
        try:
            await page.goto(href, wait_until="commit", timeout=30000)
            await page.wait_for_load_state("load", timeout=20000)
        except Exception:  # noqa: BLE001
            pass
        await asyncio.sleep(3)

    async def do_publish(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None",
    ) -> PublishResult:
        # Publisher 实例可能被常驻 worker 复用；每次发布都必须重新取得本篇正文的格式门禁，
        # 不能沿用上一篇文章的预期结构。
        if opts.desktop_execution:
            return await self._do_publish_desktop_input(page, article, opts, on_step)

        # 0) 关新手引导浮层(「产品全新升级」会盖住封面区,导致封面点不到)。
        await self._dismiss_guide(page)

        # 1) 标题。
        await self._step(on_step, "填标题")
        await self._fill_title(page, (article.title or "").strip())

        # 2) 正文 + 内嵌图(ProseMirror)。
        await self._step(on_step, "填正文+内嵌图")
        await self._fill_body(page, article)

        # 3) 封面(best-effort,真站细节待 dry_run 校准)。
        if article.cover_local_path:
            await self._step(on_step, "传封面")
            await self._upload_cover(page, article.cover_local_path)

        # 4) AI 声明(opts.declare_ai_generated 时)。
        await self.maybe_declare_ai(page, opts, on_step)


        # 5) dry_run:停在发布前。
        if opts.dry_run:
            await self._step(on_step, "dry-run:校验发布按钮")
            if not await self._has_publish_btn(page):
                raise PlatformDownError("dry-run 未找到发布/提交按钮")
            return PublishResult(platform_post_id="dry-run")

        # 真发:订阅发布提交 API 响应作为**权威成败信号**(绝不靠"点了发布按钮"幻觉判成功)。
        # 真站校准:POST /api/editor/article/submit 返 {error_code:0} = 提交成功(文章转审核中)。
        submit_box: dict = {}
        final_click_armed = False
        eligible_requests: set[int] = set()

        def _on_request(request) -> None:
            if final_click_armed and _is_final_submit_request(request):
                eligible_requests.add(id(request))
                submit_box["request_count"] = int(submit_box.get("request_count") or 0) + 1
                if submit_box["request_count"] > 1:
                    submit_box["request_ambiguous"] = True

        async def _capture(resp) -> None:
            if submit_box.get("done"):
                return
            submit_box["status"] = resp.status
            try:
                submit_box["body"] = await resp.text()
            except Exception:  # noqa: BLE001
                submit_box["body"] = ""
            submit_box["done"] = True

        def _on_resp(resp) -> None:
            request = getattr(resp, "request", None)
            if id(request) in eligible_requests and not submit_box.get("done"):
                eligible_requests.discard(id(request))
                asyncio.ensure_future(_capture(resp))

        page.on("request", _on_request)
        page.on("response", _on_resp)
        try:
            await self._dismiss_guide(page)  # 引导浮层可能盖住发布按钮
            if not await self._has_publish_btn(page):
                raise PlatformDownError("smzdm 最终发布控件缺失或不唯一，已在检查点前中止")
            if on_step is None:
                raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
            await on_step("提交什么值得买最终发布", SUBMIT_STATE_FINAL_STARTED)
            click_uncertain = False
            click_exception = False
            try:
                final_click_armed = True
                bk.note_final_publish_click(page)
                clicked = await bk.eval_script(
                    page, None, default=False, _arg=list(_PUBLISH_BTN_TEXTS),
                    _func=_CLICK_MARKED_PUBLISH_JS,
                )
            except Exception:  # noqa: BLE001 click may have been dispatched before navigation
                clicked = False
                click_uncertain = True
                click_exception = True
                _log.warning("smzdm 最终点击异常", extra={"fields": {"strategy": "smzdm_primary_click_exception"}})
            if not clicked:
                # checkpoint 已持久化；即使脚本返回 false，也不能证明平台没有收到
                # 委托事件或发生同步导航。保留监听，只等本次提交业务回执。
                click_uncertain = True
                if not click_exception:
                    _log.warning("smzdm 最终点击结果不明", extra={"fields": {"strategy": "smzdm_primary_click_false"}})
            elif clicked is True:
                bk.note_final_publish_click_completed(page)
            # ⭐防双发铁律:点发布**只一次**;之后只在「尚未收到提交响应」且「出现明确的确认发布弹窗」时,
            # 点**一次**「确认发布/确定发布」(具体文案,绝不裸点确定/确认/提交——没弹窗时裸点会误命中别处
            # 再触发一次提交=重复发文)。一旦 submit API 响应到达立即停止任何点击。
            loop = asyncio.get_event_loop()
            started_at = loop.time()
            confirm_deadline = started_at + _CONFIRM_OBSERVATION_S
            receipt_deadline = started_at + _RECEIPT_OBSERVATION_S
            confirm_attempted = click_uncertain
            while loop.time() < receipt_deadline and not submit_box.get("done"):
                confirmation_ready = False
                if not confirm_attempted and loop.time() < confirm_deadline:
                    try:
                        confirmation_ready = await self._mark_unique_publish_confirmation(page)
                    except Exception:  # noqa: BLE001 - keep observing after page navigation
                        confirm_attempted = True
                        _log.warning(
                            "smzdm 确认控件探测异常",
                            extra={"fields": {"strategy": "smzdm_confirmation_probe_exception"}},
                        )
                if confirmation_ready:
                    bk.require_publish_confirmation()
                if confirmation_ready and loop.time() < confirm_deadline:
                    # 从这一刻起无论检查点或点击如何结束，都禁止再次扫描/点击确认控件。
                    # 检查点持久化失败会直接抛出且尚未点击；点击结果不明则按 unknown 结束。
                    confirm_attempted = True
                    try:
                        await self._click_publish_confirmation_once(page, on_step)
                    except UnknownError:
                        # The confirmation click may have reached the platform.
                        # Keep the response listener; no further UI action.
                        _log.warning("smzdm 确认点击结果不明", extra={"fields": {"strategy": "smzdm_confirmation_click_uncertain"}})
                await asyncio.sleep(min(0.5, max(0.0, receipt_deadline - loop.time())))
        finally:
            try:
                page.remove_listener("request", _on_request)
            except Exception:  # noqa: BLE001
                pass
            try:
                page.remove_listener("response", _on_resp)
            except Exception:  # noqa: BLE001
                pass

        _log.info("smzdm 发布提交响应", extra={"fields": {"status": submit_box.get("status")}})
        if submit_box.get("request_ambiguous"):
            _log.warning("smzdm 提交请求不唯一", extra={"fields": {"strategy": "smzdm_api_request_nonunique"}})
            raise UnknownError("smzdm 本次提交请求不唯一，请人工核验，禁止自动重试")
        if not submit_box.get("done"):
            _log.warning("smzdm 提交回执超时", extra={"fields": {"strategy": "smzdm_api_response_timeout"}})
            raise UnknownError("smzdm 最终提交后未收到 API 回执，点击结果可能不明；请人工核验，禁止自动重试")
        outcome = _submit_outcome(submit_box.get("status"), submit_box.get("body") or "")
        if outcome is None:
            _log.warning("smzdm 提交回执不可判定", extra={"fields": {"strategy": "smzdm_api_response_unrecognized"}})
            raise UnknownError("smzdm 发布接口回执不明确，请人工核验，禁止自动重试")
        if outcome is False:
            raise ContentRejectedError("smzdm 发布接口明确拒绝，请登录平台查看具体原因")
        # API 回执仅供诊断；公开 URL 留待独立核验，不从此前编辑器 URL 推断。
        return PublishResult(
            url="",
            platform_post_id="",
            published_at=_now_iso(),
            submission_receipt="publish_api_accepted",
        )

    async def _do_publish_desktop_input(
        self, page: "Page", article: Article, opts: PublishOpts,
        on_step: "OnStep | None",
    ) -> PublishResult:
        """Prepare a desktop draft with browser actions, without enabling submission.

        The outer desktop gate intentionally remains closed until the platform's
        saved draft can be reopened and independently read back.
        """
        if opts.category or article.keywords:
            raise PlatformDownError("什么值得买桌面分类/标签控件尚未校准，已停止")
        await self._dismiss_guide_desktop(page)
        await self._step(on_step, "填标题")
        await self._fill_title_desktop(page, (article.title or "").strip())
        await self._step(on_step, "填正文")
        await self._fill_body_desktop(page, article)
        if article.cover_local_path:
            await self._step(on_step, "传封面")
            await self._upload_cover_desktop(page, article.cover_local_path)
        if opts.declare_ai_generated:
            await self._declare_ai_desktop(page)
        button = await self._desktop_publish_button(page)
        if button is None:
            raise PlatformDownError("什么值得买桌面最终控件未唯一出现")
        # A visible editor is not a saved platform draft. No final click until
        # this exact draft has a save receipt and survives reopen/readback.
        raise PlatformDownError("什么值得买平台草稿保存与重开回读尚未校准，禁止最终提交")

    async def _dismiss_guide_desktop(self, page: "Page") -> None:
        for label in ("立即体验", "我知道了", "知道了", "跳过"):
            button = page.get_by_role("button", name=label, exact=True)
            if await button.count() == 1 and await button.is_visible():
                await button.click(timeout=3000)

    async def _fill_title_desktop(self, page: "Page", title: str) -> None:
        if not title:
            raise ContentRejectedError("什么值得买标题为空")
        field = page.locator(_TITLE_SEL)
        if await field.count() != 1 or not await field.is_visible():
            raise PlatformDownError("什么值得买标题控件未唯一出现")
        await field.fill(title, timeout=5000)
        if (await field.input_value()).strip() != title:
            raise PlatformDownError("什么值得买标题真实输入后回读不符")

    async def _fill_body_desktop(self, page: "Page", article: Article) -> None:
        """Use a trusted Chromium paste; verify ProseMirror and DOM agree."""
        self._body_write_result = None
        source = bk.strip_leading_title(article.content or "")
        if not source.strip():
            raise ContentRejectedError("什么值得买正文为空")
        html = mdrender.apply_inline_style(await render_publish_body_html(page, source))
        if _HTML_IMG_TAG_RE.search(html):
            raise PlatformDownError("什么值得买桌面正文图片缺少真实浏览器上传及媒体回读")
        editor = page.locator(_BODY_SELECTORS[0])
        if await editor.count() != 1 or not await editor.is_visible():
            raise PlatformDownError("什么值得买 ProseMirror 控件未唯一出现")
        await editor.click(timeout=5000)
        await editor.press("ControlOrMeta+a")
        await editor.press("Backspace")
        await page.context.grant_permissions(
            ["clipboard-write"], origin="https://post.smzdm.com"
        )
        try:
            await page.evaluate(
                "async (html) => { await navigator.clipboard.write([new ClipboardItem({'text/html': new Blob([html], {type:'text/html'}), 'text/plain': new Blob([''], {type:'text/plain'})})]); }",
                html,
            )
            await editor.click(timeout=5000)
            await editor.press("ControlOrMeta+v")
        finally:
            await page.evaluate("async () => { await navigator.clipboard.writeText(''); }")
        await asyncio.sleep(0.8)
        model_text = await editor.evaluate(
            "el => { const view=el.pmView || el.__view; const doc=view?.state?.doc; return doc && typeof doc.textContent==='string' ? doc.textContent : null; }"
        )
        if not isinstance(model_text, str) or not model_text.strip():
            raise PlatformDownError("什么值得买 ProseMirror 模型正文未确认")
        actual_html = await editor.inner_html()
        expected = bk.summarize_html_structure(html)
        actual = bk.summarize_html_structure(actual_html)
        preserved = bk.format_structure_preserved(expected, actual, "rich")
        if not preserved:
            raise PlatformDownError("什么值得买真实粘贴后正文结构与原文不符")
        if re.sub(r"\s+", "", model_text) != re.sub(
            r"\s+", "", await editor.inner_text()
        ):
            raise PlatformDownError("什么值得买编辑器模型与可见正文不符")
        self._body_write_result = bk.BodyWriteResult(
            strategy="trusted_html_paste", capability="rich",
            expected_structure=expected, actual_structure=actual,
            format_preserved=True, dispatched=True,
            reason="prosemirror_model_verified",
        )

    async def _upload_cover_desktop(self, page: "Page", cover_path: str) -> None:
        cover = page.locator(".el-form-item").filter(has_text="封面图")
        if await cover.count() != 1:
            raise PlatformDownError("什么值得买封面区域未唯一出现")
        opener = cover.locator(".img-upload-btn")
        if await opener.count() != 1:
            raise PlatformDownError("什么值得买封面入口未唯一出现")
        await opener.click(timeout=5000)
        file_input = page.locator("input[type='file'][accept*='image']")
        if await file_input.count() != 1:
            raise PlatformDownError("什么值得买封面文件输入未唯一出现")
        await file_input.set_input_files(cover_path)
        choose = page.locator(".pic-item .upload-cover")
        if await choose.count() != 1:
            raise PlatformDownError("什么值得买封面图片未唯一回显")
        await choose.click(timeout=8000)
        warning = page.get_by_role("dialog").get_by_role("button", name="确定此图")
        if await warning.count() == 1 and await warning.is_visible():
            await warning.click(timeout=5000)
        if await cover.locator("img[src^='http']").count() != 1:
            raise PlatformDownError("什么值得买封面未回显")

    async def _declare_ai_desktop(self, page: "Page") -> None:
        form = page.locator(".el-form-item").filter(has_text="AI生成内容")
        if await form.count() != 1:
            raise PlatformDownError("什么值得买 AI 声明区域未唯一出现")
        yes = form.get_by_role("radio", name="是", exact=True)
        if await yes.count() != 1:
            raise PlatformDownError("什么值得买 AI 声明选项未唯一出现")
        await yes.check(timeout=5000)
        if not await yes.is_checked():
            raise PlatformDownError("什么值得买 AI 声明未选中")

    async def _desktop_publish_button(self, page: "Page"):
        buttons = page.get_by_role(
            "button", name=re.compile(r"^(发布|提交审核|发布文章)$")
        )
        if await buttons.count() != 1 or not await buttons.is_visible():
            return None
        await buttons.click(timeout=5000, trial=True)
        return buttons

    # ── helpers ──────────────────────────────────────────────────────────────
    async def _fill_title(self, page: "Page", title: str) -> None:
        if not await bk.has_element(page, "css", _TITLE_SEL, "", 20.0):
            raise PlatformDownError("smzdm 标题框未出现")
        ok = await bk.eval_script(
            page, None, default="", _arg=[_TITLE_SEL, title],
            _func=r"""(args)=>{const el=document.querySelector(args[0]); if(!el)return '__noel__'; const proto=Object.getPrototypeOf(el);const set=Object.getOwnPropertyDescriptor(proto,'value')&&Object.getOwnPropertyDescriptor(proto,'value').set; el.focus(); if(set)set.call(el,args[1]); else el.value=args[1]; el.dispatchEvent(new Event('input',{bubbles:true})); el.dispatchEvent(new Event('change',{bubbles:true})); return el.value||'';}""",
        )
        if ok == "__noel__":
            raise PlatformDownError("smzdm 标题框 setValue 失败")

    async def _fill_body(self, page: "Page", article: Article) -> None:
        editor = await fk.resolve_body_editor(
            page, _BODY_SELECTORS, timeout=25.0, marker=_BODY_MARKER
        )
        if editor is None:
            raise PlatformDownError("smzdm 正文编辑区(ProseMirror)未找到")
        authoritative_markdown = bk.strip_leading_title(article.content or "")

        # Upload images once before any text strategy. render must be pure so a
        # pre-write fallback cannot upload or clear the editor a second time.
        html = await render_publish_body_html(page, authoritative_markdown)
        html = await self._upload_and_rewrite_images(
            editor, html, article.inline_images or {}
        )
        prepared_html = mdrender.apply_inline_style(html)

        def render(source: str) -> str:
            if source != authoritative_markdown:
                raise ValueError("什么值得买正文来源已变化")
            return prepared_html

        async def clear() -> None:
            if not await self._clear_body(editor):
                raise PlatformDownError("smzdm 正文编辑区在写入前丢失")

        async def clipboard_write(html: str) -> bool:
            written = await bk.synthetic_paste_html(
                editor.root, editor.selector, html
            )
            await asyncio.sleep(0.8)
            return written

        result = await bk.execute_body_write_repair(
            authoritative_source=authoritative_markdown,
            capability="rich",
            strategies=(
                bk.BodyWriteStrategy("clipboard_html", render, clear, clipboard_write),
            ),
        )
        if not result.dispatched:
            raise FormatRepairExhaustedError(
                "什么值得买正文写入未确认，已在最终提交前中止",
                detail=result.reason,
                format_validation={
                    "strategy": result.strategy,
                    "capability": result.capability,
                    "text_coverage": result.text_coverage,
                    "format_preserved": result.format_preserved,
                    "draft_reloaded": result.draft_reloaded,
                    "reason": result.reason,
                    "failure_stage": result.failure_stage,
                    "expected_structure": _structure_counts(result.expected_structure),
                    "actual_structure": _structure_counts(result.actual_structure),
                },
            )
        self._body_write_result = result


    async def _clear_body(self, editor: fk.DetectedEditor) -> bool:
        cleared = bool(await bk.eval_script(
            editor.root,
            None,
            default=False,
            _func=_CLEAR_BODY_JS,
            _arg=editor.selector,
        ))
        await asyncio.sleep(0.3)
        return cleared

    async def _upload_and_rewrite_images(
        self, editor: fk.DetectedEditor, html: str, inline: dict[str, str]
    ) -> str:
        def local_for(m: "re.Match") -> str:
            sm = _IMG_SRC_RE.search(m.group(0))
            if not sm or not sm.group(1):
                raise PlatformDownError("smzdm 正文图片缺少有效来源，已阻止不完整发布")
            local = _resolve_inline_local(sm.group(1), inline)
            if not local:
                raise PlatformDownError("smzdm 正文图片缺少本地文件映射，已阻止不完整发布")
            return local

        for image_tag in _HTML_IMG_TAG_RE.finditer(html):
            local_for(image_tag)

        async def _repl(m: "re.Match") -> str:
            local = local_for(m)
            url = await self._upload_inline(editor, local)
            if not url:
                raise UnknownError("smzdm 正文图片上传结果不明，已阻止不完整发布")
            return '<img src="' + mdrender.escape_html(url) + '" />'

        return await _async_sub(_HTML_IMG_TAG_RE, _repl, html)

    async def _upload_inline(
        self, editor: fk.DetectedEditor, local_path: str
    ) -> str:
        try:
            data = open(local_path, "rb").read()
        except OSError:
            return ""
        b64 = base64.b64encode(data).decode("ascii")
        mime = _mime_from_ext(local_path)
        name = PurePath(local_path).name
        # paste 前给已有图打标 → 之后只认新出现的那张(多图时防读回上一张 URL)。
        await bk.eval_script(
            editor.root,
            None,
            default=False,
            _func=_MARK_SEEN_JS,
            _arg=editor.selector,
        )
        try:
            pasted = await bk.eval_script(
                editor.root,
                None,
                default=False,
                _func=_PASTE_IMG_JS,
                _arg=[editor.selector, b64, mime, name],
            )
        except Exception:  # noqa: BLE001
            return ""
        if not pasted:
            return ""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 30.0
        while loop.time() < deadline:
            url = await bk.eval_script(
                editor.root,
                None,
                default="",
                _func=_READ_NEW_IMG_JS,
                _arg=editor.selector,
            )
            if isinstance(url, str) and url.startswith("http"):
                return url
            await asyncio.sleep(0.6)
        return ""

    async def _upload_cover(self, page: "Page", cover_path: str) -> None:
        """封面:点封面图 el-form-item 内的 .img-upload-btn 弹上传面板 → 隐藏 image input SetFiles。

        真站校准:封面区 .img-upload-btn 点击后才注入 file input(accept image/gif,png,jpeg);
        之前直接找 input 失败正因没先点这个按钮。失败不阻断主流程。"""
        try:
            clicked = await bk.eval_script(
                page, None, default=False, _arg=None,
                _func=r"""()=>{const f=[...document.querySelectorAll('.el-form-item')].find(x=>/封面图/.test(x.textContent||'')); const b=f&&f.querySelector('.img-upload-btn'); if(!b)return false; b.scrollIntoView({block:'center'}); b.click(); return true;}""",
            )
            if not clicked:
                _log.warning("smzdm 封面 .img-upload-btn 未找到")
                return
            await asyncio.sleep(1.5)
            sel = "input[type='file'][accept*='image']"
            if not await bk.has_element(page, "css", sel, "", 6.0):
                _log.warning("smzdm 封面上传 input 未出现")
                return
            await bk.set_files_on_input(page, sel, cover_path)
            await asyncio.sleep(2.5)  # 等图床上传完成,「设为封面图」(.upload-cover)出现
            # 「设为封面图」= DIV.upload-cover,是框架绑定元素,合成事件不触发,须 Playwright 真实 click
            # (带真实 hover + actionability);真站校准:这一步才把已上传图设为封面。
            try:
                await page.locator(".pic-item .upload-cover, .upload-cover").first.click(timeout=8000, force=True)
            except Exception as exc:  # noqa: BLE001
                _log.warning("smzdm「设为封面图」点击失败", extra={"fields": {"err": str(exc)}})
            await asyncio.sleep(1.5)
            # 封面尺寸偏小时弹「上传图片太小」确认框 → 点「确定此图」沿用(真站校准:建议>1484×628,小图仅警告非拦截)。
            await self._click_text(page, ["确定此图", "确定", "确认"])
            await asyncio.sleep(1.0)
        except Exception as exc:  # noqa: BLE001
            _log.warning("smzdm 封面 best-effort 失败", extra={"fields": {"err": str(exc)}})

    async def _click_text(self, page: "Page", texts: list[str]) -> bool:
        return bool(await bk.eval_script(
            page, None, default=False, _arg=texts,
            _func=r"""(texts)=>{const b=[...document.querySelectorAll('button,a,span,div')].find(e=>e.childElementCount<=1&&e.offsetParent!==null&&texts.includes((e.textContent||'').trim())); if(!b)return false; b.click(); return true;}""",
        ))

    async def _mark_unique_publish_confirmation(self, page: "Page") -> bool:
        """只标记唯一可见的发布确认控件，不执行点击。"""
        return bool(await bk.eval_script(
            page,
            None,
            default=False,
            _arg=["确认发布", "确定发布"],
            _func=r"""(texts)=>{
                document.querySelectorAll('[data-geo-smzdm-confirm="1"]').forEach(
                    e=>e.removeAttribute('data-geo-smzdm-confirm')
                );
                const matches=[...document.querySelectorAll('button,[role="button"],a')].filter(e=>
                    e.offsetParent!==null && !e.disabled && e.getAttribute('aria-disabled')!=='true' &&
                    texts.includes((e.textContent||'').trim())
                );
                if(matches.length!==1)return false;
                matches[0].setAttribute('data-geo-smzdm-confirm','1');
                return true;
            }""",
        ))

    async def _click_publish_confirmation_once(
        self, page: "Page", on_step: "OnStep"
    ) -> None:
        """持久化二阶段检查点后点击已标记控件一次；结果不明时绝不重试。"""
        await on_step("确认什么值得买最终发布", "final_submit_continuation")
        bk.note_final_publish_click(page)
        try:
            clicked = await bk.eval_script(
                page,
                None,
                default=False,
                _arg=None,
                _func=r"""()=>{const b=document.querySelector('[data-geo-smzdm-confirm="1"]'); if(!b)return false; b.click(); return true;}""",
            )
        except Exception as exc:  # noqa: BLE001 点击是否送达不可证明，禁止重试
            raise UnknownError("smzdm 二次确认点击结果无法确认，禁止再次点击") from exc
        if not clicked:
            raise UnknownError("smzdm 二次确认点击结果无法确认，禁止再次点击")
        bk.note_final_publish_click_completed(page)

    async def _dismiss_guide(self, page: "Page") -> None:
        """关「产品全新升级」新手引导浮层(会盖住封面区);找不到就直接隐藏其 fixed 高 z 容器。"""
        await bk.eval_script(
            page, None, default=None, _arg=None,
            _func=r"""()=>{const leaf=[...document.querySelectorAll('*')].find(x=>/产品全新升级|立即体验/.test((x.textContent||'').trim())&&x.childElementCount<=2&&x.offsetParent!==null); let n=leaf; for(let i=0;i<8&&n;i++,n=n.parentElement){const cs=getComputedStyle(n); if((cs.position==='fixed'||cs.position==='absolute')&&(parseInt(cs.zIndex)||0)>=1000){n.style.display='none';n.style.pointerEvents='none';return;}}}""",
        )

    # 平台专属覆盖:smzdm AI 声明 = 创作声明 radio「作者提示含AI生成内容」(opts.declare_ai_generated 时选)。
    async def maybe_declare_ai(self, page: "Page", opts: PublishOpts, on_step: "OnStep | None" = None) -> None:  # type: ignore[override]
        if not opts.declare_ai_generated:
            return
        # smzdm AI 声明真实结构:独立 el-form-item「作者提示含AI生成内容?」+ radio 组(是/否/暂不表态,
        # 默认暂不表态)。声明 AI = 在该 form-item 内点「是」。注意区别于另一个「创作声明=利益相关性」form-item。
        res = await bk.eval_script(
            page, None, default="none", _arg=None,
            _func=r"""()=>{const f=[...document.querySelectorAll('.el-form-item')].find(x=>/AI生成内容/.test(x.textContent||'')); if(!f)return 'no-form-item'; const yes=[...f.querySelectorAll('.el-radio,label.el-radio')].find(r=>(r.textContent||'').trim()==='是'); if(!yes)return 'no-yes-radio'; yes.scrollIntoView({block:'center'}); const inp=yes.querySelector('input'); if(inp)inp.click(); else yes.click(); return 'clicked-是@AI-form';}""",
        )
        self._log.info("smzdm AI 声明", extra={"fields": {"result": res}})
        await self._step(on_step, f"AI声明:{res}")

    async def _has_publish_btn(self, page: "Page") -> bool:
        return (await bk.eval_script(
            page, None, default=False, _arg=list(_PUBLISH_BTN_TEXTS),
            _func=_MARK_PUBLISH_CONTROL_JS,
        )) == "ready"


# ── 纯逻辑辅助 ────────────────────────────────────────────────────────────────
_HTML_IMG_TAG_RE = re.compile(r"(?i)<img\b[^>]*>")
_IMG_SRC_RE = re.compile(r"""(?i)\bsrc\s*=\s*["']([^"']*)["']""")

# 发布提交 API(真发权威成败信号源)。
_SUBMIT_API = "/api/editor/article/submit"


def _is_final_submit_request(request: object) -> bool:
    """Bind a response to a POST dispatched after this attempt's final click."""
    try:
        url = urlsplit(str(getattr(request, "url", "")))
        return (
            getattr(request, "method", "") == "POST"
            and url.scheme == "https"
            and url.netloc == "post.smzdm.com"
            and url.path == _SUBMIT_API
        )
    except (TypeError, ValueError):
        return False


def _now_iso() -> str:
    return datetime.now(timezone.utc).isoformat()


def _submit_ok(body: str) -> bool:
    """仅在 200 回执包含明确成功业务码时返回 True。"""
    return _submit_outcome(200, body) is True


def _submit_outcome(status: int | None, body: str) -> bool | None:
    """区分明确收稿、明确拒绝和最终提交后的不确定结果。"""
    if status != 200:
        return None
    if not body:
        return None
    try:
        d = json.loads(body)
    except (json.JSONDecodeError, TypeError):
        return None
    if not isinstance(d, dict):
        return None
    for key in ("error_code", "errorCode", "errorcode", "code"):
        if key in d:
            try:
                code_ok = int(d[key]) == 0
            except (TypeError, ValueError):
                code_ok = str(d[key]) in ("0", "success", "ok")
            if code_ok:
                return True if d.get("success") is not False else None
            return False
    # 不从 data 或文章标识猜测业务结果；仅明确成功业务码可作收稿回执。
    return None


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


registry.register(CODE, lambda: SmzdmPublisher())
