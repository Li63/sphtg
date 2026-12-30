"""顶端新闻创作平台图文发布器(TinyMCE/摘要/分类/作品声明/封面模式)。"""

from __future__ import annotations

import asyncio
import json
import re
from datetime import datetime, timezone
from typing import TYPE_CHECKING, Any
from urllib.parse import urlsplit

from ..errors import (
    ContentRejectedError,
    FormatRepairExhaustedError,
    PlatformDownError,
    UnknownError,
)
from ..publish_protocol import SUBMIT_STATE_FINAL_STARTED
from ..publish_evidence import stable_success_evidence
from ..schemas import Account, Article, PublishOpts, PublishResult
from ..portal_markdown import render_publish_body_html, reject_pending_inline_images
from . import browserkit as bk
from . import formkit as fk
from . import mdrender, registry
from .base import OnStep, desktop_editor_prepared
from .scaffold import ScaffoldPublisher

if TYPE_CHECKING:
    from playwright.async_api import Locator, Page, Response


CODE = "topnews"
_HOME = "https://mp.topnews.cn/"
_EDITOR = "https://mp.topnews.cn/#/scriptWrite"
_TITLE = ("input[placeholder*='2-35']", "input[placeholder*='标题']", "textarea[placeholder*='标题']")
_BODY = (
    ".mce-content-body[contenteditable='true']",
    "body#tinymce",
    "body.mce-content-body",
    ".tox-edit-area [contenteditable='true']",
    ".ProseMirror[contenteditable='true']",
)
_SUMMARY = ("textarea[placeholder*='摘要']", "textarea[maxlength='200']", "textarea[name='abstract']")
_CATEGORY = (
    ".selecttree .main-select-tree input.el-input__inner",
    ".selecttree input.el-input__inner",
)
_COVER_INPUT = (
    "#upload",
    "[class*='cover'] input[type='file'][accept*='image']",
    "input[type='file'][accept*='image'][multiple]",
)
_BODY_IMAGES = (
    "#uploadImg",
    "[class*='editor'] input[type='file'][accept*='image']",
    "input[type='file'][multiple][accept*='image']",
)
_SUBMIT = ("提交",)
_SUBMIT_SELECTOR = ".rightPart .submitBtn[type='primary']"
_BODY_MARKER = "data-geo-topnews-body"
_FINAL_OBSERVATION_TIMEOUT_S = 60.0

DESKTOP_EDITOR_RULE = {
    "hosts": ("mp.topnews.cn",),
    "paths": ("/",),
    "fragments": ("/scriptWrite",),
    "title": _TITLE,
    "body": _BODY,
    "final": (_SUBMIT_SELECTOR,),
    "final_labels": _SUBMIT,
}
_DRAFT_TEXT = re.compile(r"^\s*(?:保存草稿|存草稿|暂存)\s*$")
_DRAFT_API_RE = re.compile(
    r"/(?:api/)?[^?#]*(?:draft(?:[/_.-]|$)|save(?:draft)?(?:[/_.-]|$)|autosave(?:[/_.-]|$))",
    re.I,
)
_FINAL_ACTION_RE = re.compile(r"publish|submit|release|send|article/add", re.I)


def _is_article_add_request(request: object) -> bool:
    """Recognize only this editor's final article-create API request."""
    try:
        if str(getattr(request, "method", "")).upper() != "POST":
            return False
        parsed = urlsplit(str(getattr(request, "url", "")))
        return (
            parsed.scheme == "https"
            and parsed.hostname == "mp.topnews.cn"
            and parsed.path == "/api/article/add"
        )
    except Exception:  # noqa: BLE001 - incomplete browser request is not evidence
        return False


def _is_draft_request(url: str, post_data: str = "") -> bool:
    """Allow only draft-like requests and reject every final-action signal."""
    target = (url or "").lower()
    payload = (post_data or "").lower()
    if _FINAL_ACTION_RE.search(target) or _FINAL_ACTION_RE.search(payload):
        return False
    return bool(_DRAFT_API_RE.search(target))

_COVER_LABELS = {"none": "无封面", "small": "小封面", "large": "大封面", "three": "三封面"}
_CATEGORY_MARKER = "data-geo-topnews-category"
_NATIVE_CLIPBOARD_LOCK = asyncio.Lock()


def declaration_label(declare_ai_generated: bool) -> str:
    """顶端声明只由本次稿件选项决定，不接受账号级配置。"""
    return "含AI生成内容" if declare_ai_generated else "内容无需标注"


def _declaration_icon_selected(target_source: str, all_sources: list[str]) -> bool:
    """判断顶端作品声明的选中图标。

    真站把 checked/unchecked 图标都内联成 data URI，``src`` 不再包含
    ``originalchecked`` 文件名。单选后只有目标项的图标与其余未选项不同；
    使用这一 DOM 事实判断，不依赖易变的 base64 具体内容。
    """
    source = (target_source or "").strip()
    sources = [(item or "").strip() for item in all_sources if (item or "").strip()]
    if not source or len(sources) < 3 or sources.count(source) != 1:
        return False
    return max((sources.count(item) for item in set(sources) if item != source), default=0) >= 2


def _accepted_response(body: str) -> tuple[bool | None, str, str]:
    """解析顶端 /api/article/add 响应，优先保存平台返回的 global_id。"""

    try:
        data: Any = json.loads(body or "")
    except Exception:  # noqa: BLE001
        return None, "", ""
    if not isinstance(data, dict):
        return None, "", ""
    code = data.get("code")
    message = str(data.get("msg") or data.get("message") or data.get("data") or "")
    if code is None:
        return None, "", message
    if code not in (0, "0", 200, "200"):
        return False, "", message
    nested = data.get("data") if isinstance(data.get("data"), dict) else {}
    raw_post_id = next(
        (
            nested[key]
            for key in ("global_id", "n_id", "article_id", "articleId", "id")
            if nested.get(key) not in (None, "", 0, "0")
        ),
        "",
    )
    post_id, _ = stable_success_evidence("topnews", raw_post_id, "")
    return True, post_id, message


async def _submit_control(page: "Page") -> "Locator | None":
    """Return the exact final-submit control used by the current Topnews editor.

    The control is a ``div.submitBtn`` rather than a button.  Keep this selector
    platform-specific so a preview, draft, or scheduled-publish control can never
    be mistaken for the final submission action.
    """

    exact = re.compile(r"^\s*提交\s*$")
    control = page.locator(_SUBMIT_SELECTOR).filter(has_text=exact).first
    if not await control.count() or not await control.is_visible():
        return None
    aria_disabled = (await control.get_attribute("aria-disabled") or "").lower()
    classes = (await control.get_attribute("class") or "").lower()
    if aria_disabled == "true" or "is-disabled" in classes or " disabled" in f" {classes}":
        return None
    return control


class TopnewsPublisher(ScaffoldPublisher):
    async def publish(
        self, page: "Page", account: Account, article: Article,
        opts: PublishOpts, on_step: "OnStep | None" = None,
    ) -> PublishResult:
        if opts.desktop_execution:
            raise PlatformDownError("桌面真实浏览器输入尚未完成，已在打开编辑器前停止")
        return await super().publish(page, account, article, opts, on_step)

    async def desktop_prepare_editor(self, page: "Page", account: Account) -> None:
        raise PlatformDownError("桌面真实浏览器输入尚未完成，已在打开编辑器前停止")

    code = CODE
    name = "顶端新闻"
    editor_url = _EDITOR


    async def classify_post_submit_navigation(
        self, page: "Page", article: Article
    ) -> str | None:
        """Read-only check of a newly reached, fully loaded public article."""
        return await bk.classify_loaded_article_page(page, article.title, CODE)
    def desktop_editor_url(self, account: Account) -> str:
        return _EDITOR

    async def open_editor(self, page: "Page", account: Account, article: Article) -> None:
        if not desktop_editor_prepared(page):
            await page.goto(_EDITOR, wait_until="commit", timeout=30000)
            try:
                await page.wait_for_load_state("domcontentloaded", timeout=15000)
            except Exception:  # noqa: BLE001
                pass
            await asyncio.sleep(3)
        await fk.classify_page_block(page)
        title = await fk.first_locator(page, _TITLE, timeout=25.0)
        if title is None:
            await fk.classify_page_block(page)
            try:
                body_text = await page.locator("body").inner_text(timeout=3000)
            except Exception:  # noqa: BLE001
                body_text = ""
            if "请完成实名认证" in body_text:
                raise ContentRejectedError("顶端新闻账号未完成实名认证")
            raise PlatformDownError("顶端新闻标题框未出现")


    async def _native_fill_control(
        self, page: "Page", selectors: tuple[str, ...], value: str, *, label: str
    ) -> None:
        """Use Chrome keyboard input and inspect the field without DOM writes."""
        for selector in selectors:
            fields = page.locator(selector)
            if await fields.count() != 1:
                continue
            field = fields.first
            if not await field.is_visible():
                continue
            await field.click()
            await page.keyboard.press("ControlOrMeta+a")
            await page.keyboard.insert_text(value)
            if (await field.input_value()).strip() != value.strip():
                raise PlatformDownError(f"顶端新闻{label}原生输入未被编辑器接收")
            return
        raise PlatformDownError(f"顶端新闻{label}控件不唯一或不可见")

    async def _native_fill_body(self, page: "Page", markdown: str) -> None:
        """Paste rich text with a real keyboard shortcut, then inspect structure."""
        reject_pending_inline_images(markdown)
        html = mdrender.apply_inline_style(
            await render_publish_body_html(page, fk.without_images(markdown))
        )
        candidates = []
        for frame in page.frames:
            for selector in _BODY:
                fields = frame.locator(selector)
                if await fields.count() == 1 and await fields.first.is_visible():
                    candidates.append(fields.first)
                    break
        if len(candidates) != 1:
            raise PlatformDownError("顶端新闻正文编辑区不唯一或不可见")
        parsed = urlsplit(page.url)
        if parsed.scheme not in {"http", "https"} or not parsed.netloc:
            raise PlatformDownError("顶端新闻编辑器来源不可验证")
        field = candidates[0]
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
                          'text/html': new Blob([html], {type:'text/html'}),
                          'text/plain': new Blob([''], {type:'text/plain'})
                        })]);
                        return true;
                      } catch (_) { return false; }
                    }""",
                    html,
                )
                if not ready:
                    raise PlatformDownError("顶端新闻真实剪贴板不可用")
                await field.click()
                await page.keyboard.press("ControlOrMeta+a")
                await page.keyboard.press("Backspace")
                await page.keyboard.press("ControlOrMeta+v")
                expected = bk.summarize_html_structure(html)
                actual = bk.summarize_html_structure(await field.inner_html())
                if not bk.format_structure_preserved(expected, actual, "rich"):
                    raise FormatRepairExhaustedError("顶端新闻正文原生粘贴未被编辑器接收")
            finally:
                await page.evaluate(
                    "async () => { try { await navigator.clipboard.writeText(''); } catch (_) {} }"
                )

    async def _fill_body(self, page: "Page", authoritative_markdown: str) -> bk.BodyWriteResult:
        reject_pending_inline_images(authoritative_markdown)
        active: dict[str, Any | None] = {"editor": None}

        async def locate(*, timeout: float = 30.0) -> bool:
            active["editor"] = await fk.resolve_body_editor(
                page, _BODY, timeout=timeout, marker=_BODY_MARKER
            )
            return active["editor"] is not None

        if not await locate():
            raise PlatformDownError("顶端新闻正文编辑器未找到")

        prepared_html = mdrender.apply_inline_style(
            await render_publish_body_html(page, fk.without_images(authoritative_markdown))
        )

        def render(source: str) -> str:
            if source != authoritative_markdown:
                raise ValueError("顶端新闻正文来源已变化")
            return prepared_html

        editor = active["editor"]
        assert editor is not None
        tinymce_ready = bool(await bk.eval_script(
            editor.root,
            None,
            default=False,
            _func="""sel => {
              const e=window.tinymce&&window.tinymce.activeEditor;
              return Boolean(e&&e.getBody()===document.querySelector(sel));
            }""",
            _arg=editor.selector,
        ))

        async def no_clear() -> None:
            # TinyMCE setContent replaces the body atomically; clearing it
            # first would create a race with the editor's own rerender.
            return None

        async def clear_for_paste() -> None:
            cleared = await editor.root.evaluate(
                """selector => {
                  const el = document.querySelector(selector);
                  if (!el) return false;
                  el.innerHTML = ''; el.dispatchEvent(new InputEvent('input',{bubbles:true}));
                  el.dispatchEvent(new Event('change',{bubbles:true})); return true;
                }""",
                editor.selector,
            )
            if not cleared:
                raise PlatformDownError("顶端新闻正文编辑器无法清空")

        async def write_set_content(payload: str) -> bool:
            return bool(await editor.root.evaluate(
                """({selector,html}) => {const e=window.tinymce&&window.tinymce.activeEditor;if(!e||e.getBody()!==document.querySelector(selector))return false;e.setContent(html);e.fire('input');e.fire('change');e.fire('blur');return true;}""",
                {"selector": editor.selector, "html": payload},
            ))

        async def write_paste(payload: str) -> bool:
            return await bk.synthetic_paste_html(editor.root, editor.selector, payload)

        strategy = (
            bk.BodyWriteStrategy("tinymce_set_content", render, no_clear, write_set_content)
            if tinymce_ready else
            bk.BodyWriteStrategy("clipboard_html", render, clear_for_paste, write_paste)
        )

        result = await bk.execute_body_write_repair(
            authoritative_source=authoritative_markdown,
            capability="rich",
            strategies=(strategy,),
        )
        if not result.dispatched:
            raise FormatRepairExhaustedError(
                "顶端新闻正文写入未确认，已在最终提交前中止",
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


    async def _choose_category(self, page: "Page") -> None:
        """只接受平台已明确选中的唯一默认末级分类；绝不自行挑选。"""
        deadline = asyncio.get_event_loop().time() + 20.0
        result: dict[str, Any] = {}
        while asyncio.get_event_loop().time() < deadline:
            try:
                result = await page.evaluate(
                    """({selectors, marker}) => {
                      const visible = el => {
                        const style = getComputedStyle(el);
                        const rect = el.getBoundingClientRect();
                        return style.display !== 'none' && style.visibility !== 'hidden' &&
                          rect.width > 0 && rect.height > 0 && !el.disabled &&
                          el.getAttribute('aria-disabled') !== 'true';
                      };
                      const controls = Array.from(
                        document.querySelectorAll(selectors.join(','))
                      ).filter(visible);
                      if (controls.length > 1) {
                        return {ready:true, ambiguous:true, count:controls.length};
                      }
                      if (!controls.length) return {ready:false, controlCount:0};
                      const control = controls[0];
                      const root = control.closest('.selecttree');
                      const vm = root && root.__vue__;
                      if (!vm || !Array.isArray(vm.list) || !vm.list.length) {
                        return {ready:false, controlCount:1};
                      }
                      const valid = item => {
                        const id = String(item && item.id != null ? item.id : '').trim();
                        const name = String(item && item.name != null ? item.name : '').trim();
                        return item && (!Array.isArray(item.children) || !item.children.length) &&
                          id && id !== '0' && id !== '-1' && name &&
                          item.disabled !== true && item.isDisabled !== true;
                      };
                      const leaves = [];
                      const walk = list => {
                        for (const item of list || []) {
                          if (valid(item)) leaves.push(item);
                          walk(item && item.children || []);
                        }
                      };
                      walk(vm.list);
                      const selectedName = String(control.value || '').trim();
                      const selectedId = String(
                        vm.value != null ? vm.value :
                        vm.selectedValue != null ? vm.selectedValue :
                        vm.currentValue != null ? vm.currentValue : ''
                      ).trim();
                      const matches = leaves.filter(item =>
                        (selectedName && String(item.name || '').trim() === selectedName) ||
                        (selectedId && String(item.id || '').trim() === selectedId)
                      );
                      if (matches.length !== 1) {
                        return {ready:true, found:false, selectedName, selectedId,
                          matchCount:matches.length};
                      }
                      const item = matches[0];
                      document.querySelectorAll('[' + marker + ']')
                        .forEach(el => el.removeAttribute(marker));
                      control.setAttribute(marker, '1');
                      return {ready:true, found:true, name:String(item.name || ''), id:String(item.id || '')};
                    }""",
                    {"selectors": list(_CATEGORY), "marker": _CATEGORY_MARKER},
                )
            except Exception:  # noqa: BLE001
                result = {}
            if result.get("ambiguous"):
                raise PlatformDownError(
                    f"顶端新闻文章分类控件不唯一(命中 {result.get('count')} 个)"
                )
            if result.get("ready"):
                break
            await asyncio.sleep(0.4)
        if not result.get("found"):
            if result.get("ready"):
                raise ContentRejectedError(
                    "顶端新闻没有唯一且已选中的默认末级分类，已在提交前停止"
                )
            raise PlatformDownError("顶端新闻文章分类控件或选项未就绪")
        await asyncio.sleep(0.5)
        selector = page.locator(f'[{_CATEGORY_MARKER}="1"]')
        if await selector.count() != 1 or not await selector.is_visible():
            raise PlatformDownError("顶端新闻文章分类回读控件不唯一")
        selected = (await selector.input_value()).strip()
        expected = str(result.get("name") or "").strip()
        if not expected or selected != expected:
            raise PlatformDownError(
                f"顶端新闻默认文章分类回读不一致:{expected or result.get('id') or '未知'}"
            )

    async def _choose_declaration(self, page: "Page", text: str) -> None:
        exact = re.compile(r"^\s*" + re.escape(text) + r"\s*$")
        deadline = asyncio.get_event_loop().time() + 20.0
        target = None
        while asyncio.get_event_loop().time() < deadline:
            loc = page.locator(".originalRadio").filter(has_text=exact).first
            if await loc.count() and await loc.is_visible():
                target = loc
                break
            await asyncio.sleep(0.4)
        if target is None:
            raise PlatformDownError(f"顶端新闻未找到作品声明“{text}”")
        image = target.locator("img.originalIcon").first
        all_icons = page.locator(".originalRadio img.originalIcon")

        async def is_selected() -> bool:
            source = str(await image.get_attribute("src") or "")
            sources = await all_icons.evaluate_all("els => els.map(el => el.getAttribute('src') || '')")
            return _declaration_icon_selected(source, [str(item or "") for item in sources])

        if await is_selected():
            return
        await target.click()
        deadline = asyncio.get_event_loop().time() + 3.0
        while asyncio.get_event_loop().time() < deadline:
            if await is_selected():
                return
            await asyncio.sleep(0.15)
        raise PlatformDownError(f"顶端新闻作品声明选择未生效:{text}")

    async def _choose_cover_mode(self, page: "Page", cover_mode: str) -> str:
        cover_text = _COVER_LABELS.get(cover_mode)
        if not cover_text:
            raise ContentRejectedError(f"不支持的顶端封面模式:{cover_mode}")
        exact = re.compile(r"^\s*" + re.escape(cover_text) + r"\s*$")
        group = page.locator(".setContainer").filter(has_text=re.compile(r"展示封面")).first
        radio = group.locator(".el-radio").filter(has_text=exact).first
        if not await radio.count() or not await radio.is_visible():
            raise PlatformDownError(f"顶端新闻未找到封面模式“{cover_text}”")
        klass = await radio.get_attribute("class") or ""
        if "is-checked" not in klass:
            await radio.click()
            await asyncio.sleep(0.3)
            klass = await radio.get_attribute("class") or ""
        if "is-checked" not in klass:
            raise PlatformDownError(f"顶端新闻封面模式选择未生效:{cover_text}")
        return cover_text

    async def _upload_covers(self, page: "Page", paths: list[str], *, cover_text: str) -> None:
        cards = page.locator(".thumbContainer .thumbEditContainers")
        for index, path in enumerate(paths):
            card = cards.nth(index)
            trigger = card.locator("img").first
            try:
                async with page.expect_file_chooser(timeout=10000) as chooser_info:
                    await trigger.click()
                chooser = await chooser_info.value
                await chooser.set_files(path)
                uploaded = card.locator("img").nth(1)
                await uploaded.wait_for(state="visible", timeout=60000)
                if not (await uploaded.get_attribute("src") or "").strip():
                    raise PlatformDownError(f"{cover_text}上传后未取得图片地址")
            except PlatformDownError:
                raise
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError(f"上传{cover_text}失败", detail=str(exc)) from exc

    async def _upload_body_images(self, page: "Page", paths: list[str]) -> None:
        if not paths:
            return
        trigger = page.locator("button[title='插入图片'],button[aria-label='插入图片']").first
        if not await trigger.count() or not await trigger.is_visible():
            raise PlatformDownError("顶端新闻正文插图按钮未找到")
        await trigger.click()
        modal = page.locator(".insertImgContainer").first
        await modal.wait_for(state="visible", timeout=10000)
        upload = await fk.first_locator(page, _BODY_IMAGES, visible=False, timeout=8.0)
        if upload is None:
            raise PlatformDownError("顶端新闻正文图片上传控件未找到")
        try:
            await upload.set_input_files(paths)
            deadline = asyncio.get_event_loop().time() + 90.0
            while asyncio.get_event_loop().time() < deadline:
                if await modal.locator(".uploadedImg").count() >= len(paths):
                    break
                await asyncio.sleep(0.5)
            else:
                raise PlatformDownError("顶端新闻正文图片上传超时")
            confirm = modal.locator(".submitBtn[type='primary']").filter(
                has_text=re.compile(r"^\s*确定\s*$")
            ).first
            if not await confirm.count() or not await confirm.is_visible():
                raise PlatformDownError("顶端新闻正文图片确认按钮未找到")
            await confirm.click()
            await modal.wait_for(state="hidden", timeout=10000)
        except PlatformDownError:
            raise
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("上传顶端新闻正文图片失败", detail=str(exc)) from exc

    async def _submit(
        self, page: "Page", submit=None, *, timeout: float | None = None
    ) -> PublishResult:
        before_url = page.url or ""
        captured: list[tuple[int, str]] = []
        tasks: set[asyncio.Task] = set()
        submit_requests: set[object] = set()
        final_click_armed = False

        async def capture(response: "Response") -> None:
            try:
                body = await asyncio.wait_for(response.text(), 5.0)
            except Exception:  # noqa: BLE001
                body = ""
            captured.append((response.status, body))

        def on_request(request: object) -> None:
            if final_click_armed and _is_article_add_request(request):
                submit_requests.add(request)

        def on_response(response: "Response") -> None:
            try:
                request = response.request
                if request not in submit_requests:
                    return
                task = asyncio.ensure_future(capture(response))
                tasks.add(task)
                task.add_done_callback(tasks.discard)
            except Exception:  # noqa: BLE001
                return

        page.on("request", on_request)
        page.on("response", on_response)
        try:
            if submit is None:
                submit = await _submit_control(page)
            if submit is None:
                raise PlatformDownError("顶端新闻最终提交按钮未找到")
            if getattr(self, "_final_submit_attempted", False):
                raise UnknownError("顶端新闻最终提交已尝试，禁止再次点击")
            self._final_submit_attempted = True
            click_uncertain = False
            try:
                await submit.scroll_into_view_if_needed(timeout=8000)
                final_click_armed = True
                bk.note_final_publish_click(page)
                await submit.click(timeout=8000)
                bk.note_final_publish_click_completed(page)
            except Exception:  # noqa: BLE001 点击可能已送达，保留本次回执监听
                click_uncertain = True
            deadline = asyncio.get_event_loop().time() + (
                _FINAL_OBSERVATION_TIMEOUT_S if timeout is None else timeout
            )
            while asyncio.get_event_loop().time() < deadline:
                await asyncio.sleep(0.4)
                for status, body in list(captured):
                    if len(submit_requests) != 1:
                        raise UnknownError("顶端新闻最终提交请求数量无法唯一确认")
                    accepted, post_id, message = _accepted_response(body)
                    if status >= 500:
                        raise UnknownError(
                            f"顶端新闻发布接口返回 HTTP {status}，结果不确定，禁止自动重试"
                        )
                    if status >= 400 or accepted is False:
                        raise ContentRejectedError("顶端新闻拒绝发布:" + (message or f"HTTP {status}"))
                    if accepted is True:
                        if not post_id:
                            return PublishResult(
                                submission_receipt="publish_api_accepted",
                                published_at=datetime.now(timezone.utc).isoformat(),
                            )
                        for _ in range(12):
                            if (page.url or "") != before_url:
                                break
                            await asyncio.sleep(0.25)
                        result_url = page.url if (page.url or "") != before_url else ""
                        return PublishResult(
                            url="",
                            preview_url=result_url,
                            platform_post_id=post_id,
                            published_at=datetime.now(timezone.utc).isoformat(),
                        )
                try:
                    await fk.classify_page_block(page)
                except Exception:  # noqa: BLE001 本次请求仍可能在途，继续只读观察
                    pass
            message = (
                "顶端新闻最终点击结果不确定，观察期内未取得本次回执，禁止再次点击或自动重试"
                if click_uncertain
                else "顶端新闻提交后未取得明确接受响应，结果保持 unknown，禁止自动重试"
            )
            raise UnknownError(message)
        finally:
            try:
                page.remove_listener("request", on_request)
            except Exception:  # noqa: BLE001
                pass
            try:
                page.remove_listener("response", on_response)
            except Exception:  # noqa: BLE001
                pass

    async def do_publish(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None",
    ) -> PublishResult:
        if opts.desktop_execution:
            raise PlatformDownError("顶端新闻分类标记与保存回读尚未完成原生迁移，已停止填写")
        if opts.desktop_execution and opts.schedule_at:
            raise ContentRejectedError("顶端新闻桌面端尚不支持预约发布，已阻止即时提交")
        reject_pending_inline_images(article.content or "")
        await self._step(on_step, "填标题和摘要")
        await fk.fill_control(page, _TITLE, article.title.strip(), label="标题")
        summary = (article.summary or fk.markdown_plain(article.content or ""))[:200]
        await fk.fill_control(page, _SUMMARY, summary, label="摘要")

        await self._step(on_step, "填 TinyMCE 正文")
        await self._fill_body(page, article.content or "")

        body_images = fk.local_image_paths(article, limit=20, include_cover=False)
        if body_images:
            await self._step(on_step, f"上传正文图片({len(body_images)}张)")
            await self._upload_body_images(page, body_images)

        await self._step(on_step, "设置分类与作品声明")
        await self._choose_category(page)
        declaration_text = declaration_label(opts.declare_ai_generated)
        await self._choose_declaration(page, declaration_text)

        images = fk.local_image_paths(article, limit=1)
        cover_mode = "small" if images else "none"
        try:
            cover_text = await self._choose_cover_mode(page, cover_mode)
        except PlatformDownError as exc:
            if not images and "未找到封面模式" in str(exc):
                raise ContentRejectedError(
                    "顶端新闻无可用封面图，且当前页面不允许无封面"
                ) from exc
            raise
        if images:
            await self._step(on_step, f"上传{cover_text}")
            await self._upload_covers(page, images, cover_text=cover_text)

        if opts.dry_run:
            if await _submit_control(page) is None:
                raise PlatformDownError("dry-run 未找到顶端新闻最终发布按钮")
            await self._step(on_step, "dry-run:停在最终发布前")
            return PublishResult(platform_post_id="dry-run")

        await self._step(on_step, "提交顶端新闻审核")
        if on_step is None:
            raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
        # Resolve the unique final control before recording the irreversible
        # checkpoint.  A missing/ambiguous control is conclusive pre-submit
        # platform drift and must remain safely retryable after the adapter is
        # repaired; it must not manufacture a permanent "maybe clicked" row.
        submit = await _submit_control(page)
        if submit is None:
            raise PlatformDownError("顶端新闻最终提交按钮未找到")
        if getattr(self, "_final_checkpoint_attempted", False):
            raise UnknownError("顶端新闻最终提交检查点已尝试，禁止再次发布")
        self._final_checkpoint_attempted = True
        await on_step("提交顶端新闻最终发布", SUBMIT_STATE_FINAL_STARTED)
        return await self._submit(page, submit)

    async def check_health(self, page: "Page", account: Account) -> bool:
        return await fk.check_health_url(
            page,
            _HOME,
            healthy_selectors=("[class*='account-name']", "[class*='user-name']", "a[href*='logout']"),
        )


registry.register(CODE, TopnewsPublisher)
