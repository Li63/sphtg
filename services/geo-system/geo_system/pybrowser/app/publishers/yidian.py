"""一点号图文发布器(封面/默认内容声明/AI 声明)。"""

from __future__ import annotations

import asyncio
import json
import re
from datetime import datetime, timezone
from typing import TYPE_CHECKING
from urllib.parse import urlparse

from ..errors import (
    ContentRejectedError,
    FormatRepairExhaustedError,
    LoginRequiredError,
    PlatformDownError,
    UnknownError,
)
from ..publish_protocol import (
    SUBMIT_STATE_FINAL_CONTINUATION,
    SUBMIT_STATE_FINAL_STARTED,
)
from ..schemas import Account, Article, PublishOpts, PublishResult
from ..portal_markdown import render_publish_body_html, reject_pending_inline_images
from . import formkit as fk
from . import browserkit as bk
from . import mdrender, registry
from .base import OnStep, desktop_editor_prepared
from .scaffold import ScaffoldPublisher

if TYPE_CHECKING:
    from playwright.async_api import Locator, Page


CODE = "yidian"
_HOME = "https://mp.yidianzixun.com/"
_EDITOR = "https://mp.yidianzixun.com/#/Writing/articleEditor"
_EDITOR_LINKS = (
    "a[href*='/Writing/articleEditor']",
    "a[href*='Writing/articleEditor']",
)
_TITLE = (
    ".main-writing .post-title",
    "input.post-title",
    "input[placeholder*='标题']",
    "textarea[placeholder*='标题']",
    "input[name='title']",
)
_BODY = (
    "#imedia-article.edui-body-container[contenteditable='true']",
    "#imedia-article[contenteditable='true']",
    ".editor-content.edui-body-container[contenteditable='true']",
    ".ProseMirror[contenteditable='true']",
    ".ql-editor[contenteditable='true']",
    "[contenteditable='true'][data-placeholder*='正文']",
    "body.mce-content-body",
)
_BODY_MARKER = "data-geo-yidian-body"
_NATIVE_CLIPBOARD_LOCK = asyncio.Lock()
_CHANNEL = (
    ".toolbar-item.select-btn input[name='cate']",
    "input[name='cate'].value",
    "select[name='cate']",
    "select[name*='channel']",
    "select[name*='category']",
    "[class*='channel'] select",
)
_BODY_IMAGE_TRIGGER = (
    ".toolbar-item.uploader-btn.multiple-image.can-show-title",
    ".toolbar-item.uploader-btn.multiple-image",
)
_BODY_IMAGE_MODAL = (
    ".mp-dialog .image-uploader-container.local",
)
_BODY_IMAGE_FALLBACK_INPUTS = (
    ".mp-dialog .image-uploader-container.local input#male[type='file'][multiple][accept*='image']",
)
_BODY_IMAGE_PICKER = (
    ".mp-dialog .image-uploader-container.local label.img-upload-btn[for='male']",
    ".mp-dialog .image-uploader-container.local .webuploader-pick",
)
_BODY_IMAGE_INSERT = (
    ".mp-dialog .btn-wrap button.mp-btn-primary.mp-btn-imageupload",
)
_COVER = (
    "[class*='cover'] input[type='file'][accept*='image']",
    "input[type='file'][accept*='image'][data-type*='cover']",
)
_COVER_TARGET = (
    ".article-cover-container .cover-container > .cover-setter:first-child .cover-item",
)
_COVER_UPLOAD_INPUT = (
    ".article-cover-container .cover-selector .upload-img-container input[type='file'][accept*='image']",
)
_COVER_CANDIDATE = (
    ".article-cover-container .cover-selector .pre-img-item",
)
_SUBMIT = ("发布", "提交审核", "立即发布")
_SUBMIT_CONTROLS = (
    ".publish-footer button.mp-btn-primary.mp-btn-large-article",
)
_CONFIRM_DIALOG = (
    "#dialog.dialog-msg.modal > .dialog.warning.showDialogBody",
)
_CONFIRM_TITLE = "你确定要发布吗？"
_CONFIRM_TEXT = "审核通过前你将无法继续编辑。"
_CONFIRM_BUTTON = (
    ".relative-container .btn-container > button.mp-btn.mp-btn-primary.mp-btn-large",
)
_MANAGE_URL = "https://mp.yidianzixun.com/#/ArticleManual/original/publish"
_LOGIN_CONTROLS = (
    "form.status-panel.login input[name='username']",
    "input[name='password']",
    "input[placeholder='邮箱 / 手机']",
)
_NEW_FUNCTION_ACK = ".newFuncDialog .btn-wrap button"
_NEW_FUNCTION_CLOSE = ".newFuncDialog .dialog-container .close"
_NEW_FUNCTION_DIALOG = (_NEW_FUNCTION_ACK, _NEW_FUNCTION_CLOSE)
_NEW_FUNCTION_OVERLAY = (".newFuncDialog > .bg",)

DESKTOP_EDITOR_RULE = {
    "hosts": ("mp.yidianzixun.com",),
    "paths": ("/",),
    "fragments": ("/Writing/articleEditor",),
    "title": _TITLE,
    "body": _BODY,
    "final": _SUBMIT_CONTROLS,
    "final_labels": _SUBMIT,
}

_ORIGIN_LABELS = {
    # 未开通“一点号原创”功能的账号没有原创选项。原创文章使用“无需声明”，
    # 不能错误标成“内容取材网络”；平台开通原创功能后再根据真站 DOM 单独扩展。
    "original": ("无需声明",),
    "reprint": ("内容取材网络",),
    "web_source": ("内容取材网络",),
}
_AI_LABELS = ("内容由AI生成",)


def declaration_labels(origin: str, *, declare_ai_generated: bool = False) -> tuple[str, ...]:
    """返回一点号当前内容声明文案；未知枚举必须在触碰页面前失败。"""

    labels = _ORIGIN_LABELS.get((origin or "").strip().lower())
    if not labels:
        raise ContentRejectedError(f"不支持的一点号内容声明:{origin}")
    # 新版一点号的内容声明是同一组单选项，不允许同时保留“来源”与“AI”。
    # AI 内容必须只选择“内容由AI生成”，否则第二次点击会清掉第一次选择。
    if declare_ai_generated:
        return _AI_LABELS
    return labels


def _response_kind(method: str, url: str) -> str:
    """识别一点号官方保存+发布两段式接口，拒绝宽泛 URL 命中。"""

    parsed = urlparse(url or "")
    if (parsed.hostname or "").lower() != "mp.yidianzixun.com":
        return ""
    path = parsed.path.rstrip("/").lower()
    method = (method or "").upper()
    if method == "POST" and (path == "/model/article" or path.startswith("/model/article/")):
        return "save"
    if method == "GET" and path == "/api/post/publish":
        return "publish"
    return ""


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


def image_upload_paths(article: Article, *, cover_uploaded: bool) -> list[str]:
    """生成正文上传队列，并保证封面兜底计入官方 80 张总上限。"""

    images = fk.local_image_paths(article, limit=80, include_cover=False)
    if article.cover_local_path and not cover_uploaded:
        images = [article.cover_local_path, *images]
    return list(dict.fromkeys(images))[:80]


class YidianPublisher(ScaffoldPublisher):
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
    name = "一点号"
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
            await asyncio.sleep(2)
        if await fk.first_locator(page, _LOGIN_CONTROLS, timeout=1.0) is not None:
            raise LoginRequiredError("一点号登录态已失效")
        await fk.classify_page_block(page)
        await self._dismiss_new_function_dialog(page)
        # 当前 PC 后台用 hash route；旧账号首页偶尔忽略首次 hash，优先点击真站可见
        # articleEditor 链接，再保留一次文案兜底。
        if await fk.first_locator(page, _TITLE, timeout=8.0) is None:
            entry = await fk.first_locator(page, _EDITOR_LINKS, timeout=3.0)
            clicked = False
            if entry is not None:
                try:
                    await entry.scroll_into_view_if_needed(timeout=3000)
                    await entry.click(timeout=5000)
                    clicked = True
                except Exception:  # noqa: BLE001 页面路由重绘时继续走文案兜底
                    clicked = False
            if not clicked:
                clicked = await fk.click_text(
                    page, ["发文章", "文章", "写文章", "发布文章", "发布图文", "新建文章"]
                )
            if not clicked:
                raise PlatformDownError("一点号未找到文章发布入口")
            await asyncio.sleep(2)
            await fk.classify_page_block(page)
            await self._dismiss_new_function_dialog(page)
        if await fk.first_locator(page, _TITLE, timeout=15.0) is None:
            raise PlatformDownError("一点号文章标题框未出现")

    async def _dismiss_new_function_dialog(self, page: "Page") -> None:
        """关闭首页/编辑页的“新功能上线”遮罩，选择器严格限定在该弹窗内。"""

        exact = re.compile(r"^\s*我知道了\s*$")
        # 真站弹窗可能在视口左上角部分露出，close 点击不会消失；优先精确点击
        # “我知道了”，若按钮仍可见再正常重试一次，绝不 force。
        for _attempt in range(2):
            button = page.locator(_NEW_FUNCTION_ACK).filter(has_text=exact).first
            try:
                visible = await button.count() > 0 and await button.is_visible()
            except Exception:  # noqa: BLE001 弹窗正在重绘
                visible = False
            if not visible:
                break
            try:
                await button.click(timeout=3000)
            except Exception:  # noqa: BLE001 后续仍以遮罩是否拦截为准
                pass
            if await self._wait_new_function_dialog_clear(page, timeout=2.6):
                return

        if not await self._new_function_dialog_intercepts(page):
            return

        # 关闭图标只作备选；它在第五轮真站偏移状态下可能无效。
        close = page.locator(_NEW_FUNCTION_CLOSE).first
        try:
            if await close.count() and await close.is_visible():
                await close.click(timeout=3000)
                if await self._wait_new_function_dialog_clear(page, timeout=2.6):
                    return
        except Exception:  # noqa: BLE001 最终统一按遮罩残留安全失败
            pass
        if await self._new_function_dialog_intercepts(page):
            raise PlatformDownError("一点号新功能弹窗遮罩未关闭")

    async def _wait_new_function_dialog_clear(
        self, page: "Page", *, timeout: float
    ) -> bool:
        deadline = asyncio.get_event_loop().time() + timeout
        exact = re.compile(r"^\s*我知道了\s*$")
        while asyncio.get_event_loop().time() < deadline:
            button = page.locator(_NEW_FUNCTION_ACK).filter(has_text=exact).first
            try:
                button_visible = await button.count() > 0 and await button.is_visible()
            except Exception:  # noqa: BLE001 弹窗正在移除
                button_visible = False
            if not button_visible and not await self._new_function_dialog_intercepts(page):
                return True
            await asyncio.sleep(0.15)
        return False

    async def _new_function_dialog_intercepts(self, page: "Page") -> bool:
        try:
            return bool(
                await page.evaluate(
                    """() => {
                      const bg = document.querySelector('.newFuncDialog > .bg');
                      if (!bg) return false;
                      const style = getComputedStyle(bg);
                      const rect = bg.getBoundingClientRect();
                      if (style.display === 'none' || style.visibility === 'hidden' ||
                          style.pointerEvents === 'none' || Number(style.opacity) === 0 ||
                          rect.width <= 0 || rect.height <= 0) return false;
                      const left = Math.max(0, rect.left), top = Math.max(0, rect.top);
                      const right = Math.min(innerWidth, rect.right), bottom = Math.min(innerHeight, rect.bottom);
                      if (right <= left || bottom <= top) return false;
                      const points = [
                        [(left + right) / 2, (top + bottom) / 2],
                        [left + 2, top + 2], [right - 2, bottom - 2]
                      ];
                      return points.some(([x, y]) => {
                        const hit = document.elementFromPoint(x, y);
                        return hit === bg || (hit && bg.contains(hit));
                      });
                    }"""
                )
            )
        except Exception:  # noqa: BLE001 无法确认时保守按仍拦截处理
            return True

    async def do_publish(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None",
    ) -> PublishResult:
        if opts.desktop_execution:
            raise PlatformDownError("一点号正文图片与草稿保存回读尚未完成原生迁移，已停止填写")
        if opts.desktop_execution and opts.schedule_at:
            raise ContentRejectedError("一点号桌面端尚不支持预约发布，已阻止即时提交")
        self._initial_submit_attempted = False
        self._confirm_submit_attempted = False
        # 新版编辑器(2026-09 真站)已移除频道控件。账号级发布参数不再暴露：
        # 普通稿默认选择“无需声明”，AI 稿由本次发文开关严格覆盖。
        reject_pending_inline_images(article.content or "")
        origin = "original"
        declaration = declaration_labels(
            origin, declare_ai_generated=opts.declare_ai_generated
        )

        await self._step(on_step, "填标题")
        await fk.fill_control(page, _TITLE, article.title.strip(), label="标题")

        markdown = fk.without_images(article.content or "")
        await self._step(on_step, "填正文")
        await self._fill_body(page, markdown)

        cover_uploaded = False
        if article.cover_local_path:
            await self._step(on_step, "上传封面")
            cover_uploaded = await fk.upload_files(
                page, _COVER, [article.cover_local_path], label="封面"
            )
        # 旧版 Pluto 编辑器的封面只能从正文图片中选择；没有独立封面控件时，把封面加入
        # 正文上传队列，使平台默认封面模式仍有可用图片。总数仍严格不超过
        # 官方 80 张上限。
        images = image_upload_paths(article, cover_uploaded=cover_uploaded)
        if images:
            await self._step(on_step, f"上传正文图片({len(images)}张)")
            await self._upload_body_images(page, images)
        if article.cover_local_path and not cover_uploaded:
            await self._step(on_step, "确认单图封面")
            await self._ensure_single_cover(page, article.cover_local_path)

        await self._step(on_step, "设置内容声明")
        await self._select_declaration(
            page,
            declaration,
            kind="AI 生成声明" if opts.declare_ai_generated else "内容声明",
        )
        if opts.declare_ai_generated:
            await self._step(on_step, "AI 生成声明:已选择")

        if opts.dry_run:
            submit = await fk.first_locator(page, _SUBMIT_CONTROLS, timeout=5.0)
            if submit is None:
                raise PlatformDownError("dry-run 未找到一点号最终发布按钮")
            try:
                submit_text = "".join(str(await submit.inner_text() or "").split())
                disabled = await submit.is_disabled()
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError(
                    "dry-run 读取一点号最终发布按钮失败", detail=str(exc)
                ) from exc
            if submit_text not in _SUBMIT:
                raise PlatformDownError(
                    f"dry-run 一点号最终按钮文案异常:{submit_text or '空'}"
                )
            if disabled:
                raise PlatformDownError("dry-run 一点号最终发布按钮不可用")
            await self._step(on_step, "dry-run:停在最终发布前")
            return PublishResult(platform_post_id="dry-run")

        await self._step(on_step, "打开一点号发布确认")
        return await self._submit_article_once(page, on_step=on_step)

    async def _submit_article_once(
        self,
        page: "Page",
        *,
        on_step: "OnStep | None" = None,
        timeout: float = 45.0,
    ) -> PublishResult:
        """严格点击一次，并等待官方“保存文章→发布文章”两段接口都成功。"""

        captured: list[tuple[str, int, str]] = []
        tasks: set[asyncio.Task] = set()
        submit_requests: set[object] = set()
        publish_request_seen = False
        submit_click_armed = False

        def on_request(request) -> None:
            nonlocal publish_request_seen
            try:
                kind = _response_kind(request.method, request.url or "")
            except Exception:  # noqa: BLE001 request inspection is not submission evidence
                return
            if not submit_click_armed or not kind:
                return
            submit_requests.add(request)
            if kind == "publish":
                publish_request_seen = True

        async def capture(resp) -> None:
            if resp.request not in submit_requests:
                return
            kind = _response_kind(resp.request.method, resp.url or "")
            if not kind:
                return
            try:
                body = await asyncio.wait_for(resp.text(), 5.0)
            except Exception:  # noqa: BLE001 响应体缺失仍保留 HTTP 状态证据
                body = ""
            captured.append((kind, int(resp.status), body))

        def on_response(resp) -> None:
            nonlocal publish_request_seen
            try:
                kind = _response_kind(resp.request.method, resp.url or "")
                if not kind or resp.request not in submit_requests:
                    return
                task = asyncio.ensure_future(capture(resp))
                tasks.add(task)
                task.add_done_callback(tasks.discard)
            except Exception:  # noqa: BLE001 最终由超时收敛为结果未知
                return

        page.on("response", on_response)
        page.on("request", on_request)
        final_started = False
        click_uncertain = False
        try:
            submit = await fk.first_locator(page, _SUBMIT_CONTROLS, timeout=8.0)
            if submit is None:
                raise PlatformDownError("一点号最终发布按钮未找到")
            try:
                text = "".join(str(await submit.inner_text() or "").split())
                if text not in _SUBMIT or await submit.is_disabled():
                    raise PlatformDownError("一点号最终发布按钮不可用")
                await submit.scroll_into_view_if_needed(timeout=8000)
                # 首个“发布”在平台改版后也可能直接提交；因此任何
                # publish-labelled click 前都必须持久化主检查点。
                if getattr(self, "_initial_submit_attempted", False):
                    raise UnknownError("一点号首个发布已尝试，禁止再次点击")
                self._initial_submit_attempted = True
                if on_step is None:
                    raise PlatformDownError("一点号真实提交缺少幂等检查点回调")
                try:
                    await on_step("进入一点号最终发布流程", SUBMIT_STATE_FINAL_STARTED)
                except Exception as exc:  # noqa: BLE001 检查点失败前零点击
                    raise PlatformDownError(
                        "一点号最终提交检查点未能保存", detail=str(exc)
                    ) from exc
                final_started = True
                # 点击超时也不允许重试；事件可能已经派发，避免重复提交。
                submit_click_armed = True
                try:
                    bk.note_final_publish_click(page)
                    await submit.click(timeout=8000)
                    bk.note_final_publish_click_completed(page)
                except Exception:  # noqa: BLE001 点击可能已送达，继续观察本次请求
                    click_uncertain = True
            except PlatformDownError:
                raise
            except UnknownError:
                raise
            except Exception as exc:  # noqa: BLE001
                raise UnknownError("一点号最终提交准备后结果不确定", detail=str(exc)) from exc

            # 新版编辑器的首个“发布”可能直接派发发布请求。此时不能再点击
            # 任何确认控件，即使页面随后出现了其它弹窗。
            if not click_uncertain and not publish_request_seen:
                try:
                    dialog = await fk.first_locator(page, _CONFIRM_DIALOG, timeout=8.0)
                except Exception:  # noqa: BLE001 弹窗读取失败后只观察，不补点
                    dialog = None
                if not publish_request_seen and dialog is not None:
                    bk.require_publish_confirmation()
                    try:
                        title = "".join(
                            str(
                                await dialog.locator(":scope > .body > .title").inner_text()
                                or ""
                            ).split()
                        )
                        detail = "".join(
                            str(
                                await dialog.locator(":scope > .body > .text").inner_text()
                                or ""
                            ).split()
                        )
                    except Exception as exc:  # noqa: BLE001
                        raise PlatformDownError("读取一点号发布确认弹窗失败", detail=str(exc)) from exc
                    if title != _CONFIRM_TITLE or detail != _CONFIRM_TEXT:
                        raise PlatformDownError("一点号发布确认弹窗文案异常")
                    confirm = dialog.locator(_CONFIRM_BUTTON[0]).first
                    try:
                        confirm_visible = await confirm.count() > 0 and await confirm.is_visible()
                    except Exception as exc:  # noqa: BLE001 弹窗可能正在重绘
                        raise PlatformDownError(
                            "读取一点号发布确认按钮失败", detail=str(exc)
                        ) from exc
                    if not confirm_visible:
                        raise PlatformDownError("一点号发布确认按钮未找到")
                    try:
                        confirm_text = "".join(str(await confirm.inner_text() or "").split())
                        if confirm_text != "确定" or await confirm.is_disabled():
                            raise PlatformDownError("一点号发布确认按钮不可用")
                        if getattr(self, "_confirm_submit_attempted", False):
                            raise UnknownError("一点号发布确认 continuation 已尝试，禁止再次点击")
                        if not publish_request_seen:
                            self._confirm_submit_attempted = True
                            await on_step("确认提交一点号审核", SUBMIT_STATE_FINAL_CONTINUATION)
                            if not publish_request_seen:
                                try:
                                    bk.note_final_publish_click(page)
                                    await confirm.click(timeout=8000)
                                    bk.note_final_publish_click_completed(page)
                                except Exception:  # noqa: BLE001 点击可能已送达，继续观察本次请求
                                    click_uncertain = True
                    except PlatformDownError:
                        raise
                    except Exception as exc:  # noqa: BLE001
                        raise UnknownError("一点号发布确认准备后结果不确定", detail=str(exc)) from exc

            post_id = ""
            publish_accepted = False
            processed = 0
            deadline = asyncio.get_event_loop().time() + timeout
            while asyncio.get_event_loop().time() < deadline:
                await asyncio.sleep(0.2)
                while processed < len(captured):
                    kind, status_code, body = captured[processed]
                    processed += 1
                    ok, response_id = fk._json_success_and_id(body)
                    if status_code >= 500:
                        raise UnknownError(
                            f"一点号已确认提交，{kind}接口异常 HTTP {status_code}"
                        )
                    if status_code >= 400 or ok is False:
                        raise ContentRejectedError("一点号拒绝本次发布")
                    if kind == "save" and response_id:
                        post_id = response_id
                    elif kind == "publish" and 200 <= status_code < 300 and ok is True:
                        publish_accepted = True
                if publish_accepted:
                    return PublishResult(
                        platform_post_id=post_id,
                        submission_receipt="publish_api_accepted",
                        published_at=datetime.now(timezone.utc).isoformat(),
                    )
                try:
                    await fk.classify_page_block(page)
                except Exception:  # noqa: BLE001 跳转或页面错误不能抹掉已在途的本次回执
                    pass
            if publish_accepted:
                return PublishResult(
                    submission_receipt="publish_api_accepted",
                    published_at=datetime.now(timezone.utc).isoformat(),
                )
            if post_id and not publish_accepted:
                raise UnknownError("一点号仅观测到保存稿件，未取得发布接口明确回执")
            raise UnknownError("一点号最终提交后未取得发布接口的明确成功证据")
        except (ContentRejectedError, UnknownError):
            raise
        except Exception as exc:  # noqa: BLE001
            if final_started:
                raise UnknownError(
                    "一点号最终提交已开始，后续结果无法确定",
                    detail=str(exc),
                ) from exc
            raise
        finally:
            try:
                page.remove_listener("response", on_response)
                page.remove_listener("request", on_request)
            except Exception:  # noqa: BLE001
                pass

    async def _verify_managed_article_id(self, page: "Page", post_id: str) -> bool:
        """Require exactly one management-page entry for the API article ID."""
        if not (post_id or "").strip():
            return False
        try:
            await page.goto(_MANAGE_URL, wait_until="commit", timeout=20000)
            await asyncio.sleep(2.0)
            ids = await bk.eval_script(
                page,
                None,
                default=[],
                _arg=post_id,
                _func=r"""wanted=>{
                  const out=[];
                  const attrs=['data-id','data-doc-id','data-article-id','data-post-id'];
                  for(const e of document.querySelectorAll('a[href],[data-id],[data-doc-id],[data-article-id],[data-post-id]')){
                    let matched=attrs.some(a=>(e.getAttribute(a)||'').trim()===wanted);
                    const href=e.getAttribute('href')||'';
                    try{const u=new URL(href,location.href);for(const k of ['id','docId','articleId','post_id'])if(u.searchParams.get(k)===wanted)matched=true;}catch(_){}
                    if(new RegExp('(?:^|/)'+wanted.replace(/[.*+?^${}()|[\]\\]/g,'\\$&')+'(?:$|[/?#])').test(href))matched=true;
                    if(matched)out.push(wanted);
                  }
                  return out;
                }""",
            )
            return isinstance(ids, list) and len(ids) == 1
        except Exception:  # noqa: BLE001 post-submit verification is fail-closed
            return False

    async def _native_fill_title(self, page: "Page", title: str) -> None:
        for selector in _TITLE:
            fields = page.locator(selector)
            if await fields.count() != 1 or not await fields.first.is_visible():
                continue
            field = fields.first
            await field.click()
            await page.keyboard.press("ControlOrMeta+a")
            await page.keyboard.insert_text(title)
            if (await field.input_value()).strip() != title.strip():
                raise PlatformDownError("一点号标题原生输入未被编辑器接收")
            return
        raise PlatformDownError("一点号标题控件不唯一或不可见")

    async def _native_fill_body(self, page: "Page", markdown: str) -> None:
        """Native rich paste with read-only editor inspection; save gate stays closed."""
        html = mdrender.apply_inline_style(await render_publish_body_html(page, markdown))
        candidates = []
        for frame in page.frames:
            for selector in _BODY:
                fields = frame.locator(selector)
                if await fields.count() == 1 and await fields.first.is_visible():
                    candidates.append(fields.first)
                    break
        if len(candidates) != 1:
            raise PlatformDownError("一点号正文编辑区不唯一或不可见")
        parsed = urlparse(page.url)
        if parsed.scheme not in {"http", "https"} or not parsed.netloc:
            raise PlatformDownError("一点号编辑器来源不可验证")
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
                    raise PlatformDownError("一点号真实剪贴板不可用")
                await field.click()
                await page.keyboard.press("ControlOrMeta+a")
                await page.keyboard.press("Backspace")
                await page.keyboard.press("ControlOrMeta+v")
                expected = bk.summarize_html_structure(html)
                actual = bk.summarize_html_structure(await field.inner_html())
                if not bk.format_structure_preserved(expected, actual, "rich"):
                    raise FormatRepairExhaustedError("一点号正文原生粘贴未被编辑器接收")
            finally:
                await page.evaluate(
                    "async () => { try { await navigator.clipboard.writeText(''); } catch (_) {} }"
                )

    async def _fill_body(self, page: "Page", markdown: str) -> None:
        """用官方 model API 优先的三条富文本路径写入，并验证持久化草稿。"""
        editor = await fk.resolve_body_editor(
            page, _BODY, timeout=25.0, marker=_BODY_MARKER
        )
        if editor is None:
            bk.mark_failure_substage("yidian_editor_unresolved")
            raise PlatformDownError("一点号正文编辑器未找到")

        prepared_html = mdrender.apply_inline_style(
            await render_publish_body_html(page, markdown)
        )

        def render(source: str) -> str:
            if source != markdown:
                raise ValueError("一点号正文来源已变化")
            return prepared_html

        async def clear() -> None:
            clear_state = await bk.eval_script(
                editor.root,
                None,
                default="unconfirmed",
                _arg=editor.selector,
                _func=r"""sel=>{
                  const el=document.querySelector(sel);if(!el)return 'editor_missing';
                  const editor=window.editor;
                  if(editor&&typeof editor.setContent==='function'){
                    editor.setContent('');
                    if(typeof editor.fireEvent==='function')editor.fireEvent('contentchange');
                  }else{
                    el.focus();const s=getSelection(),r=document.createRange();r.selectNodeContents(el);
                    s.removeAllRanges();s.addRange(r);try{document.execCommand('delete',false,null)}catch(_){}
                    el.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'deleteContent'}));
                  }
                  el.dispatchEvent(new Event('change',{bubbles:true}));return 'cleared';
                }""",
            )
            if clear_state not in ("cleared", True):
                bk.mark_failure_substage(
                    "yidian_editor_missing" if clear_state == "editor_missing"
                    else "yidian_clear_unconfirmed"
                )
                raise PlatformDownError("一点号正文无法清空")
            await asyncio.sleep(0.2)

        async def official_model_write(html: str) -> bool:
            write_state = await bk.eval_script(
                editor.root,
                None,
                default="unconfirmed",
                _arg=html,
                _func=r"""html=>{
                  const editor=window.editor;
                  if(!editor||typeof editor.setContent!=='function')return 'model_unavailable';
                  editor.setContent(html);
                  if(typeof editor.fireEvent==='function')editor.fireEvent('contentchange');
                  return 'dispatched';
                }""",
            )
            await asyncio.sleep(0.6)
            if write_state in ("dispatched", True):
                return True
            bk.mark_failure_substage(
                "yidian_official_model_unavailable" if write_state == "model_unavailable"
                else "yidian_write_unconfirmed"
            )
            return False

        async def insert_html_write(html: str) -> bool:
            written = bool(await bk.eval_script(
                editor.root,
                None,
                default=False,
                _arg=[editor.selector, html],
                _func=r"""args=>{
                  const [sel,html]=args,el=document.querySelector(sel);if(!el)return false;
                  el.focus();const s=getSelection(),r=document.createRange();r.selectNodeContents(el);r.collapse(false);
                  s.removeAllRanges();s.addRange(r);
                  const ok=document.execCommand('insertHTML',false,html);
                  el.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'insertFromPaste'}));
                  return !!ok;
                }""",
            ))
            await asyncio.sleep(0.6)
            if not written:
                bk.mark_failure_substage("yidian_write_unconfirmed")
            return written

        async def dom_range_write(html: str) -> bool:
            written = bool(await bk.eval_script(
                editor.root,
                None,
                default=False,
                _arg=[editor.selector, html],
                _func=r"""args=>{
                  const [sel,html]=args,el=document.querySelector(sel);if(!el)return false;
                  el.focus();const r=document.createRange();r.selectNodeContents(el);r.deleteContents();
                  r.insertNode(r.createContextualFragment(html));
                  for(const type of ['beforeinput','input','change','blur'])
                    el.dispatchEvent(new Event(type,{bubbles:true}));
                  return true;
                }""",
            ))
            await asyncio.sleep(0.6)
            if not written:
                bk.mark_failure_substage("yidian_write_unconfirmed")
            return written

        # An absent official model is a read-only preflight result. Skip that
        # path before any write is attempted so the DOM path can be tried once.
        model_state = await bk.eval_script(
            editor.root,
            None,
            default="unconfirmed",
            _func="""()=>window.editor&&typeof window.editor.setContent==='function'
              ? 'available' : 'unavailable'""",
            timeout=5.0,
        )
        strategies = (
            bk.BodyWriteStrategy(
                "official_model", render, clear, official_model_write
            ),
            bk.BodyWriteStrategy(
                "insert_html", render, clear, insert_html_write
            ),
            bk.BodyWriteStrategy(
                "dom_range", render, clear, dom_range_write
            ),
        )
        result = await bk.execute_body_write_repair(
            authoritative_source=markdown,
            capability="rich",
            strategies=strategies[1:] if model_state == "unavailable" else strategies,
        )
        if not result.dispatched:
            trace = bk.current_pre_submit_trace()
            if not trace or trace.failure_substage not in {
                "yidian_editor_missing", "yidian_clear_unconfirmed",
                "yidian_official_model_unavailable", "yidian_write_unconfirmed",
            }:
                bk.mark_failure_substage("yidian_write_unconfirmed")
            raise FormatRepairExhaustedError(
                "一点号三条富文本正文修复路径均失败",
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
        trace = bk.current_pre_submit_trace()
        if trace and trace.failure_substage in {
            "yidian_editor_missing", "yidian_clear_unconfirmed",
        }:
            # A later strategy dispatched successfully after a clear-only
            # failure. Attempts retain the earlier failure without claiming
            # that the final body write failed.
            trace.failure_substage = ""
        self._body_write_result = result
        self._body_editor_root = editor.root
        self._body_editor_selector = editor.selector


    async def _upload_body_images(self, page: "Page", paths: list[str]) -> None:
        """通过正文工具栏“多图”按钮上传，绝不使用相邻的视频上传 input。"""

        editor = await fk.resolve_body_editor(
            page, _BODY, timeout=5.0, marker=_BODY_MARKER
        )
        if editor is None:
            raise PlatformDownError("一点号正文编辑器未找到")
        try:
            before_state = await bk.eval_script(
                editor.root,
                None,
                default=None,
                _arg=editor.selector,
                _func=r"""sel=>{
                  const body=document.querySelector(sel);if(!body)return null;
                  body.focus();return {count:body.querySelectorAll('img').length};
                }""",
            )
            if not isinstance(before_state, dict):
                raise PlatformDownError("一点号正文编辑器在图片上传前已失效")
            before = int(before_state.get("count", 0))
        except PlatformDownError:
            raise
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError(
                "聚焦或读取一点号正文图片数量失败", detail=str(exc)
            ) from exc

        trigger = await fk.first_locator(page, _BODY_IMAGE_TRIGGER, timeout=8.0)
        if trigger is None:
            raise PlatformDownError("一点号正文图片按钮未找到")

        try:
            await trigger.scroll_into_view_if_needed(timeout=3000)
            await trigger.click(timeout=5000)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("打开一点号图片弹层失败", detail=str(exc)) from exc
        modal = await fk.first_locator(page, _BODY_IMAGE_MODAL, timeout=8.0)
        if modal is None:
            raise PlatformDownError("一点号图片弹层未出现")

        control = await fk.first_locator(
            page, _BODY_IMAGE_FALLBACK_INPUTS, visible=False, timeout=4.0
        )
        if control is not None:
            try:
                is_video = bool(
                    await control.evaluate(
                        "el => Boolean(el.closest('.video-insert,[class*=video],[id*=video]'))"
                    )
                )
                if is_video:
                    raise PlatformDownError("一点号图片上传回退控件误入视频容器")
                await control.set_input_files(paths)
            except PlatformDownError:
                raise
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError("上传一点号正文图片失败", detail=str(exc)) from exc
        else:
            # 少数账号的 WebUploader 会把 input 延迟创建；只允许点击当前图片弹层
            # 内的“点击选择图片”触发器，并用 chooser 接管，绝不回退到全页 file input。
            picker = await fk.first_locator(page, _BODY_IMAGE_PICKER, timeout=3.0)
            if picker is None:
                raise PlatformDownError("一点号图片弹层专属上传控件未找到")
            try:
                async with page.expect_file_chooser(timeout=10000) as chooser_info:
                    await picker.click(timeout=5000)
                chooser = await chooser_info.value
                await chooser.set_files(paths)
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError(
                    "一点号图片弹层文件选择器上传失败", detail=str(exc)
                ) from exc

        insert = await fk.first_locator(page, _BODY_IMAGE_INSERT, timeout=5.0)
        if insert is None:
            raise PlatformDownError("一点号“插入正文”按钮未找到")
        deadline = asyncio.get_event_loop().time() + 90.0
        while asyncio.get_event_loop().time() < deadline:
            try:
                klass = str(await insert.get_attribute("class") or "")
                disabled_attr = await insert.get_attribute("disabled")
                disabled = await insert.is_disabled()
                if (
                    disabled_attr is None
                    and not disabled
                    and "mp-btn-disabled" not in klass.split()
                ):
                    break
            except Exception:  # noqa: BLE001 上传期间按钮可能被重绘
                pass
            await asyncio.sleep(0.5)
        else:
            raise PlatformDownError("一点号图片上传超时(“插入正文”始终不可用)")
        try:
            await insert.click(timeout=5000)
            try:
                await modal.wait_for(state="hidden", timeout=10000)
            except Exception:  # noqa: BLE001 以正文图片增加作为最终成功判据
                pass
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("一点号图片未能插入正文", detail=str(exc)) from exc

        deadline = asyncio.get_event_loop().time() + 30.0
        expected = before + len(paths)
        editor = await fk.resolve_body_editor(
            page, _BODY, timeout=5.0, marker=_BODY_MARKER
        )
        if editor is None:
            raise PlatformDownError("一点号图片插入后正文编辑器不可读")
        while asyncio.get_event_loop().time() < deadline:
            try:
                state = await bk.eval_script(
                    editor.root,
                    None,
                    default=None,
                    _arg={
                        "selector": editor.selector,
                        "before": before,
                        "expected": expected,
                    },
                    _func="""bounds => {
                      const body=document.querySelector(bounds.selector);
                      if(!body)return null;
                      const els=[...body.querySelectorAll('img')];
                      return {count:els.length,
                      ready: els.length >= bounds.expected &&
                        els.slice(bounds.before, bounds.expected).every(el => {
                        const src = (el.currentSrc || el.getAttribute('src') || '').trim();
                        return src && !src.startsWith('blob:') && !src.startsWith('data:');
                      })};
                    }""",
                )
                if state and state.get("count", 0) >= expected and state.get("ready"):
                    return
            except Exception:  # noqa: BLE001 编辑器正在重绘，继续等待
                pass
            fresh = await fk.resolve_body_editor(
                page, _BODY, timeout=0.5, marker=_BODY_MARKER
            )
            if fresh is not None:
                editor = fresh
            await asyncio.sleep(0.5)
        raise PlatformDownError(
            f"一点号正文图片上传超时(期望新增 {len(paths)} 张)"
        )

    async def _ensure_single_cover(self, page: "Page", cover_path: str) -> None:
        # 图片插入后平台可能延迟再次弹出“新功能上线”，必须正常关闭并确认遮罩
        # 消失；绝不使用 force 绕过遮罩点击封面。
        await self._dismiss_new_function_dialog(page)
        group = page.locator(".article-cover-container .cover-type .radio-container").first
        item = group.locator(".item").filter(has_text=re.compile(r"^\s*单图\s*$")).first
        if await item.count() == 0 or not await item.is_visible():
            raise PlatformDownError("一点号单图封面模式未找到")
        klass = str(await item.get_attribute("class") or "")
        if "checked" not in klass.split():
            await item.click()
            await asyncio.sleep(0.3)
            klass = str(await item.get_attribute("class") or "")
        if "checked" not in klass.split():
            raise PlatformDownError("一点号单图封面模式选择未生效")
        target = await fk.first_locator(page, _COVER_TARGET, timeout=3.0)
        if target is None:
            raise PlatformDownError("一点号单图封面目标槽位未找到")
        if await self._cover_target_ready(target):
            return

        crop = page.locator(
            ".article-cover-container .mp-crop-container.large"
        ).first
        candidates = page.locator(_COVER_CANDIDATE[0])
        cover_input = await fk.first_locator(
            page, _COVER_UPLOAD_INPUT, visible=False, timeout=3.0
        )
        if cover_input is not None:
            try:
                candidates_before = await candidates.count()
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError("读取一点号封面候选数量失败", detail=str(exc)) from exc
            try:
                scoped = bool(
                    await cover_input.evaluate(
                        """el => Boolean(
                          el.closest('.article-cover-container .cover-selector .upload-img-container') &&
                          !el.closest('.video-insert,[class*=video],[id*=video]')
                        )"""
                    )
                )
                if not scoped:
                    raise PlatformDownError("一点号封面上传控件不在专属封面区域")
                await cover_input.set_input_files(cover_path)
            except PlatformDownError:
                raise
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError("上传一点号封面图失败", detail=str(exc)) from exc

            uploaded_candidate = None
            deadline = asyncio.get_event_loop().time() + 20.0
            while asyncio.get_event_loop().time() < deadline:
                try:
                    count = await candidates.count()
                    if count > candidates_before:
                        newest = candidates.nth(count - 1)
                        if await newest.is_visible() and await self._cover_candidate_ready(newest):
                            uploaded_candidate = newest
                            break
                except Exception:  # noqa: BLE001 新上传候选正在生成
                    pass
                await asyncio.sleep(0.2)
            if uploaded_candidate is None:
                raise PlatformDownError("一点号封面上传后未出现新的远程候选")
            await self._apply_cover_candidate(page, uploaded_candidate, target, crop)
            return

        # 旧账号没有专属封面上传 input 时，才回退到正文候选“设为封面图”。
        candidate = await fk.first_locator(page, _COVER_CANDIDATE, timeout=5.0)
        if candidate is None:
            raise PlatformDownError("一点号正文图片已上传，但封面候选未出现")
        if not await self._cover_candidate_ready(candidate):
            raise PlatformDownError("一点号封面候选未取得平台图片地址")
        await self._apply_cover_candidate(page, candidate, target, crop)

    async def _cover_candidate_ready(self, candidate: "Locator") -> bool:
        try:
            candidate_url = str(
                await candidate.evaluate(
                    "el => (el.style.backgroundImage || getComputedStyle(el).backgroundImage || '')"
                )
                or ""
            )
            return (
                "url(" in candidate_url
                and "blob:" not in candidate_url
                and "data:" not in candidate_url
            )
        except Exception:  # noqa: BLE001 候选正在重绘
            return False

    async def _apply_cover_candidate(
        self,
        page: "Page",
        candidate: "Locator",
        target: "Locator",
        crop: "Locator",
    ) -> None:
        try:
            await self._dismiss_new_function_dialog(page)
            await candidate.hover(timeout=3000)
            set_cover = candidate.locator(".setting-btn").filter(
                has_text=re.compile(r"^\s*设为封面图\s*$")
            ).first
            if await set_cover.count() == 0 or not await set_cover.is_visible():
                raise PlatformDownError("一点号“设为封面图”按钮未找到")
            await set_cover.click(timeout=5000)
        except PlatformDownError:
            raise
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("设置一点号单图封面失败", detail=str(exc)) from exc
        await self._finish_cover_crop(crop, target)

    async def _finish_cover_crop(self, crop: "Locator", target: "Locator") -> None:
        """只在已校准的一点号封面裁切器内完成裁切。"""

        deadline = asyncio.get_event_loop().time() + 8.0
        last_reason = "裁切器未出现"
        while asyncio.get_event_loop().time() < deadline:
            # 裁切按钮 click 会同步触发 Vue 重绘并隐藏/替换 crop，导致本次
            # evaluate 的返回值偶尔丢失。目标槽位已有远程图就是最终成功证据，
            # 必须优先返回，绝不能因下一轮 crop 不可见而重复点击或误报失败。
            if await self._cover_target_ready(target):
                return
            try:
                result = await crop.evaluate(
                    r"""el => {
                          const visible = node => {
                            const style = getComputedStyle(node), rect = node.getBoundingClientRect();
                            return style.display !== 'none' && style.visibility !== 'hidden' &&
                              rect.width > 0 && rect.height > 0;
                          };
                          if (!visible(el)) return {clicked:false, reason:'裁切器不可见'};
                          const nodes = [
                            el.querySelector('.pic > img.bg[src]'),
                            el.querySelector('.cropper .wrapper img[src]')
                          ];
                          const remote = img => {
                            if (!img) return false;
                            const src = (img.currentSrc || img.getAttribute('src') || '').trim();
                            return src && !src.startsWith('blob:') && !src.startsWith('data:');
                          };
                          if (!nodes.every(remote)) return {clicked:false, reason:'远程预览未就绪'};
                          const norm = value => (value || '').replace(/\s+/g, '').trim();
                          const button = [...el.querySelectorAll('button')].find(
                            node => norm(node.textContent) === '裁切'
                          );
                          if (!button || !visible(button)) return {clicked:false, reason:'裁切按钮不可见'};
                          if (button.disabled || button.classList.contains('mp-btn-disabled')) {
                            return {clicked:false, reason:'裁切按钮不可用'};
                          }
                          button.click();
                          return {clicked:true, reason:''};
                        }"""
                )
                if result and result.get("clicked"):
                    break
                if result:
                    last_reason = str(result.get("reason") or last_reason)
            except Exception as exc:  # noqa: BLE001 裁切器瞬态创建/移除
                last_reason = str(exc)
            if await self._cover_target_ready(target):
                return
            await asyncio.sleep(0.05)
        else:
            raise PlatformDownError(
                f"一点号封面裁切未能原子完成:{last_reason}"
            )

        deadline = asyncio.get_event_loop().time() + 10.0
        while asyncio.get_event_loop().time() < deadline:
            if await self._cover_target_ready(target):
                return
            await asyncio.sleep(0.1)
        raise PlatformDownError("一点号裁切后封面槽位未就绪")

    async def _cover_target_ready(self, target: "Locator") -> bool:
        try:
            return bool(
                await target.evaluate(
                    """el => {
                      const img = el.querySelector('img[src]');
                      const src = img ? (img.currentSrc || img.getAttribute('src') || '') : '';
                      const bg = el.style.backgroundImage || getComputedStyle(el).backgroundImage || '';
                      const remote = value => value && !value.includes('blob:') && !value.includes('data:') && value !== 'none';
                      return remote(src.trim()) || (bg.includes('url(') && remote(bg));
                    }"""
                )
            )
        except Exception:  # noqa: BLE001 槽位正在重绘
            return False

    async def _choose_channel(self, page: "Page", channel: str) -> bool:
        control = await fk.first_locator(page, _CHANNEL, timeout=8.0)
        if control is None:
            # 新版编辑页不再显示频道；旧版仍按下面的控件严格选择与回读。
            return False
        tag = str(await control.evaluate("el => el.tagName.toLowerCase()") or "")
        if tag == "select":
            try:
                await control.select_option(value=channel)
            except Exception:  # noqa: BLE001 ID 不匹配时按可见名称选择
                try:
                    await control.select_option(label=channel)
                except Exception as exc:  # noqa: BLE001
                    raise PlatformDownError(f"一点号频道选项未找到:{channel}", detail=str(exc)) from exc
            selected = await control.evaluate(
                "el => ({value:el.value || '', label:el.selectedOptions?.[0]?.textContent || ''})"
            )
            selected_value = str((selected or {}).get("value", "")).strip()
            selected_label = str((selected or {}).get("label", "")).strip()
            if channel not in (selected_value, selected_label):
                raise PlatformDownError(
                    "一点号频道选择后回读不一致:"
                    f"期望 {channel},实得 {selected_label or selected_value or '空'}"
                )
            return True

        try:
            await control.click()
            escaped = re.escape(channel)
            option = page.locator(".dropdown-menu .dropdown-item").filter(
                has_text=re.compile(rf"^\s*{escaped}\s*$")
            ).first
            if await option.count() == 0:
                for candidate in await page.locator(".dropdown-menu .dropdown-item").all():
                    if (await candidate.get_attribute("data-value") or "").strip() == channel:
                        option = candidate
                        break
            if await option.count() == 0 or not await option.is_visible():
                raise PlatformDownError(f"一点号频道选项未找到:{channel}")
            await option.click()
            selected = str(await control.evaluate("el => el.value || ''") or "").strip()
        except PlatformDownError:
            raise
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError(f"选择一点号频道失败:{channel}", detail=str(exc)) from exc
        if selected != channel:
            raise PlatformDownError(
                f"一点号频道选择后回读不一致:期望 {channel},实得 {selected or '空'}"
            )
        return True

    async def _select_declaration(
        self,
        page: "Page",
        labels: tuple[str, ...],
        *,
        kind: str,
        verify_only: bool = False,
    ) -> None:
        scope = page.locator(
            ".content-statement-container .content-statement-content .radio-container"
        ).first
        if await scope.count() == 0 or not await scope.is_visible():
            raise PlatformDownError("一点号内容声明区域未找到")
        target = None
        selected_text = ""
        items = scope.locator(".item")
        for label in labels:
            for index in range(await items.count()):
                candidate = items.nth(index)
                if not await candidate.is_visible():
                    continue
                text = candidate.locator(":scope > span > .text").first
                if await text.count() == 0:
                    continue
                try:
                    # AI 项的 .text 内还嵌有提示气泡；只读取 .text 的直接文本节点，
                    # 避免 tooltip 文字破坏严格匹配，也不退化为宽泛 contains。
                    direct_text = str(
                        await text.evaluate(
                            """el => Array.from(el.childNodes)
                              .filter(node => node.nodeType === Node.TEXT_NODE)
                              .map(node => node.textContent || '')
                              .join('').trim()"""
                        )
                        or ""
                    )
                except Exception:  # noqa: BLE001 当前项正在重绘，继续检查其它项
                    continue
                if direct_text == label:
                    target = candidate
                    selected_text = label
                    break
            if target is not None:
                break
        if target is None:
            raise PlatformDownError(f"一点号未找到{kind}:“{'/'.join(labels)}”")

        async def checked() -> bool:
            klass = str(await target.get_attribute("class") or "")
            return "checked" in klass.split()

        if not await checked() and not verify_only:
            icon = target.locator(":scope > span > i.icon").first
            if await icon.count() == 0 or not await icon.is_visible():
                raise PlatformDownError(f"一点号{kind}选项控件未找到:“{selected_text}”")
            await icon.click()
            deadline = asyncio.get_event_loop().time() + 3.0
            while asyncio.get_event_loop().time() < deadline:
                if await checked():
                    break
                await asyncio.sleep(0.15)
        if not await checked():
            action = "未保持选中" if verify_only else "点击后未确认选中"
            raise PlatformDownError(f"一点号{kind}{action}:“{selected_text}”")
        try:
            checked_count = await scope.locator(".item.checked").count()
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("一点号内容声明单选状态读取失败", detail=str(exc)) from exc
        if checked_count != 1:
            raise PlatformDownError(
                f"一点号内容声明不是单选状态(已选 {checked_count} 项)"
            )

    async def check_health(self, page: "Page", account: Account) -> bool:
        healthy = await fk.check_health_url(
            page,
            _HOME,
            healthy_selectors=("[class*='user-name']", "a[href*='logout']"),
        )
        if await fk.first_locator(page, _LOGIN_CONTROLS, timeout=1.0) is not None:
            return False
        return healthy


registry.register(CODE, YidianPublisher)
