"""同顺号财经图文发布器。"""

from __future__ import annotations

import asyncio
from datetime import datetime, timezone
from typing import TYPE_CHECKING
from urllib.parse import urljoin, urlsplit

from ..errors import (
    ContentRejectedError, FormatRepairExhaustedError, LoginRequiredError, PlatformDownError, UnknownError,
)
from ..portal_markdown import reject_pending_inline_images, render_publish_body_html
from ..publish_evidence import stable_success_evidence
from ..publish_protocol import SUBMIT_STATE_FINAL_STARTED
from ..schemas import Account, Article, PublishOpts, PublishResult
from . import browserkit as bk
from . import formkit as fk
from . import registry
from .base import OnStep, desktop_editor_prepared
from .healthcheck import check_authenticated_shell
from .scaffold import ScaffoldPublisher

if TYPE_CHECKING:
    from playwright.async_api import Locator, Page


CODE = "tonghuashun"
_ORIGIN = "https://t.10jqka.com.cn"
_HOME = _ORIGIN + "/newcircle/creation/"
_CLIPBOARD_LOCK = asyncio.Lock()

# 同顺号编辑器选择器基于 Quill / 通用创作者后台初始适配，待真站 dry-run 校准。
_LOGIN = "input[type=password], .login-box, .login-dialog, iframe[src*='upass.10jqka.com.cn']"
_ENTRY = ("发文章", "写文章", "图文", "创作图文")
_TITLE = ("input[placeholder*='标题']", "textarea[placeholder*='标题']", "input[name='title']")
_BODY = (
    ".ql-editor[contenteditable='true']",
    "[contenteditable='true'][data-placeholder*='正文']",
    "[contenteditable='true']",
)
_COVER = ("[class*='cover'] input[type=file]", "input[type=file][data-type='cover']")
_INLINE = (".ql-toolbar input[type=file]", "input[type=file][data-type='image']")
_FINAL_LABELS = ("发布", "确认发布", "提交审核")
_FINAL = tuple(
    f"{control}:text-is('{label}')" for control in ("button", "[role=button]") for label in _FINAL_LABELS
)
DESKTOP_EDITOR_RULE = {
    "hosts": ("t.10jqka.com.cn",),
    "paths": ("/newcircle/creation/",),
    "title": _TITLE,
    "body": _BODY,
    "final": _FINAL,
    "final_labels": _FINAL_LABELS,
}


def _article_evidence(url: str) -> tuple[str, str]:
    post_id, canonical = stable_success_evidence(CODE, "", url)
    return (post_id, canonical) if post_id.isdecimal() and canonical else ("", "")


async def _check_editor_origin(page: Page) -> None:
    route = urlsplit(page.url)
    if route.hostname == "upass.10jqka.com.cn" or "/login" in page.url.lower():
        raise LoginRequiredError("同花顺登录态已失效")
    if route.scheme != "https" or route.netloc != "t.10jqka.com.cn":
        raise PlatformDownError("同花顺创作平台来源异常")
    if await page.locator(_LOGIN).filter(visible=True).count():
        raise LoginRequiredError("同花顺需要登录")
    if not route.path.startswith("/newcircle/creation/"):
        raise PlatformDownError("未进入同顺号创作平台")


class TonghuashunPublisher(ScaffoldPublisher):
    code = CODE
    name = "同花顺"
    editor_url = _HOME

    async def check_health(self, page: Page, account: Account) -> bool:
        return await check_authenticated_shell(
            page, url=_HOME, platform_name=self.name, auth_cookie_names=(),
            login_url_markers=("upass.10jqka.com.cn", "/login"),
            login_texts=("扫码登录", "密码登录", "请先登录"),
            shell_selectors=(
                ".creator-nav", ".creation-nav", "nav a[href*='/newcircle/creation/']",
                ".user-info", ".user-name", "[class*=nickname]", "a[href*=logout]",
            ),
            shell_texts=(),
        )

    async def desktop_prepare_editor(self, page: Page, account: Account, article: Article) -> None:
        await self.open_editor(page, account, article)

    async def open_editor(self, page: Page, account: Account, article: Article) -> None:
        prepared = desktop_editor_prepared(page)
        if not prepared:
            await super().open_editor(page, account, article)
        entered = prepared
        deadline = asyncio.get_running_loop().time() + 20
        while True:
            await _check_editor_origin(page)
            if await page.locator(",".join(_TITLE)).filter(visible=True).count():
                if await page.locator(",".join(_BODY)).filter(visible=True).count():
                    return
            elif not entered:
                for label in _ENTRY:
                    entry = page.get_by_text(label, exact=True).filter(visible=True)
                    if await entry.count() == 1:
                        await entry.click(timeout=5000)
                        entered = True
                        break
            if asyncio.get_running_loop().time() >= deadline:
                raise PlatformDownError("同顺号图文编辑器未就绪")
            await asyncio.sleep(0.3)

    async def _fill_body(self, page: Page, markdown: str, *, desktop: bool) -> Locator:
        for selector in _BODY:
            editor = page.locator(selector).filter(visible=True)
            if await editor.count():
                break
        if await editor.count() != 1:
            raise PlatformDownError("同花顺正文编辑器缺失或不唯一")

        async def render(source: str) -> str:
            return await render_publish_body_html(page, source)

        async def clear() -> None:
            await editor.click()
            await editor.press("ControlOrMeta+a")
            await editor.press("Backspace")
            if (await editor.inner_text()).strip() or await editor.locator("img").count():
                raise PlatformDownError("同花顺正文未清空")

        async def insert_html(html: str) -> bool:
            return await editor.evaluate(
                "(el, html) => { el.focus(); return document.execCommand('insertHTML', false, html); }", html
            )

        async def dom_range(html: str) -> bool:
            return await editor.evaluate("""(el, html) => {
                el.focus();
                const range = document.createRange();
                range.selectNodeContents(el);
                range.deleteContents();
                range.insertNode(range.createContextualFragment(html));
                el.dispatchEvent(new InputEvent('input', {bubbles:true, inputType:'insertFromPaste'}));
                return true;
            }""", html)

        async def paste(html: str) -> None:
            async with _CLIPBOARD_LOCK:
                await _check_editor_origin(page)
                await page.context.grant_permissions(["clipboard-write"], origin=_ORIGIN)
                try:
                    await page.evaluate("""async html => navigator.clipboard.write([new ClipboardItem({
                        'text/html': new Blob([html], {type:'text/html'})
                    })])""", html)
                    await editor.press("ControlOrMeta+v")
                finally:
                    await page.evaluate("async () => navigator.clipboard.writeText('')")

        if desktop:
            strategy = bk.BodyWriteStrategy("clipboard_html", render, clear, paste)
        elif await editor.evaluate("() => !!document.queryCommandSupported?.('insertHTML')"):
            strategy = bk.BodyWriteStrategy("insert_html", render, clear, insert_html)
        else:
            strategy = bk.BodyWriteStrategy("dom_range", render, clear, dom_range)
        result = await bk.execute_body_write_repair(
            authoritative_source=markdown, capability="rich", strategies=(strategy,),
        )
        if not result.dispatched:
            raise FormatRepairExhaustedError("同花顺正文写入失败", detail=result.reason)
        self._body_write_result = result
        return editor

    async def do_publish(
        self, page: Page, account: Account, article: Article, opts: PublishOpts,
        on_step: OnStep | None = None,
    ) -> PublishResult:
        if opts.schedule_at:
            raise ContentRejectedError("同花顺尚不支持预约发布，已阻止即时提交")
        reject_pending_inline_images(article.content)
        await _check_editor_origin(page)
        await self._step(on_step, "填写标题")
        title = page.locator(",".join(_TITLE)).filter(visible=True)
        if await title.count() != 1:
            raise PlatformDownError("同花顺标题控件缺失或不唯一")
        await title.fill(article.title.strip())
        await self._step(on_step, "填写正文")
        images = list(article.inline_images.values())
        markdown = fk.without_images(article.content) if images else article.content
        editor = await self._fill_body(page, markdown, desktop=opts.desktop_execution)
        expected = self._body_write_result.expected_structure
        if not bk.format_structure_preserved(expected, bk.summarize_html_structure(await editor.inner_html()), "rich"):
            raise FormatRepairExhaustedError("同花顺正文回读不一致")
        for index, path in enumerate(images, start=1):
            await self._step(on_step, "上传正文插图")
            await editor.press("ControlOrMeta+End")
            await fk.upload_files(page, _INLINE, [path], label="正文插图", required=True)
            await editor.locator("img[src^='https://']").nth(index - 1).wait_for(state="visible", timeout=15000)
        if article.cover_local_path:
            await self._step(on_step, "上传封面")
            await fk.upload_files(page, _COVER, [article.cover_local_path], label="封面", required=True)
            await bk.wait_image_preview(page, "[class*='cover'] img", 1, 15)
        await self.maybe_declare_ai(page, opts, on_step)
        await _check_editor_origin(page)
        if (await title.input_value()).strip() != article.title.strip():
            raise PlatformDownError("同花顺标题回读不一致")
        actual = bk.summarize_html_structure(await editor.inner_html())
        if actual.text_fingerprint != expected.text_fingerprint or actual.image != expected.image + len(images):
            raise FormatRepairExhaustedError("同花顺正文或图片回读不一致")
        submit = page.locator(",".join(_FINAL)).filter(visible=True)
        if (
            await submit.count() != 1 or not await submit.is_enabled()
            or (await submit.inner_text()).strip() not in _FINAL_LABELS
        ):
            raise PlatformDownError("同花顺最终发布按钮缺失、不可用或不唯一")
        if opts.dry_run:
            await self._step(on_step, "dry-run:停在最终发布前")
            return PublishResult(platform_post_id="dry-run")
        return await self._submit_article_once(page, submit, article, on_step)

    async def classify_post_submit_navigation(self, page: Page, article: Article) -> str | None:
        return await bk.classify_loaded_article_page(page, article.title, CODE)

    async def _result_links(self, page: Page, title: str | None = None) -> dict[str, str]:
        if not page.url.startswith(_ORIGIN + "/"):
            return {}
        links = page.locator("a[href*='pid_'], a[href*='pid=']").filter(visible=True)
        matches = {}
        for link in await links.all():
            post_id, url = _article_evidence(urljoin(page.url, await link.get_attribute("href") or ""))
            if not post_id:
                continue
            if title is not None:
                label = (await link.inner_text()).strip()
                if label != title.strip() and not (
                    label in ("查看文章", "查看原文") and await link.locator(
                        "xpath=ancestor::*[@role='dialog' or contains(@class,'publish-success') "
                        "or contains(@class,'publish-result')]"
                    ).count()
                ):
                    continue
            matches[post_id] = url
        return matches

    async def _submit_article_once(
        self, page: Page, submit: Locator, article: Article, on_step: OnStep | None, *, timeout: float = 15,
    ) -> PublishResult:
        if getattr(self, "_submit_attempted", False):
            raise UnknownError("同花顺已尝试提交，禁止再次点击", detail=SUBMIT_STATE_FINAL_STARTED)
        if on_step is None:
            raise PlatformDownError("同花顺真实提交缺少检查点回调")
        self._submit_attempted = True
        await _check_editor_origin(page)
        try:
            await on_step("同花顺最终提交", SUBMIT_STATE_FINAL_STARTED)
        except Exception as exc:
            raise PlatformDownError("同花顺最终提交检查点未能保存") from exc
        try:
            existing = await self._result_links(page)
            bk.note_final_publish_click(page)
            await submit.click(timeout=8000)
            bk.note_final_publish_click_completed(page)
            deadline = asyncio.get_running_loop().time() + timeout
            while True:
                post_id, url = _article_evidence(page.url)
                if not post_id:
                    links = await self._result_links(page, article.title)
                    fresh = links.keys() - existing.keys()
                    if len(fresh) == 1:
                        post_id = fresh.pop()
                        url = links[post_id]
                if post_id and post_id not in existing:
                    return PublishResult(
                        platform_post_id=post_id, url=url, published_at=datetime.now(timezone.utc).isoformat(),
                    )
                if asyncio.get_running_loop().time() >= deadline:
                    break
                await asyncio.sleep(0.4)
        except Exception as exc:
            raise UnknownError("同花顺提交后结果未知，禁止重试", detail=SUBMIT_STATE_FINAL_STARTED) from exc
        raise UnknownError("同花顺已提交，未取得有效文章链接，禁止重试", detail=SUBMIT_STATE_FINAL_STARTED)


registry.register("tonghuashun", TonghuashunPublisher)
