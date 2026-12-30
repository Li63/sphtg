"""东方财富财富号图文发布器。

2026-09 真站已从 ``mycaifuhao.eastmoney.com/usercenter`` 迁移到
``mp.eastmoney.com/collect``。正文在进入编辑器前移除所有外部链接。账号级配置已取消：
默认尝试声明原创；账号没有原创权益时按普通文章继续。信息来源默认无需标注，AI 声明
由本次发文选项覆盖，并且绝不自动关联股票。
"""

from __future__ import annotations

import asyncio
import json
import re
from contextlib import closing
from datetime import datetime, timezone
from typing import TYPE_CHECKING
from urllib.parse import unquote_plus, urlsplit

from .. import imageutil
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
from ..portal_markdown import render_publish_body_html, reject_pending_inline_images
from . import browserkit as bk
from . import formkit as fk
from . import mdrender, registry
from .base import OnStep, desktop_editor_prepared
from .scaffold import ScaffoldPublisher

if TYPE_CHECKING:
    from playwright.async_api import Page


CODE = "eastmoney"
_log = get_logger("publishers.eastmoney")
_TRUSTED_PASTE_LOCK = asyncio.Lock()
_SELECTOR_PROBE_BUDGET_S = 4.0
_SELECTOR_PROBE_CALL_TIMEOUT_S = 1.0
_SELECTOR_PROBE_MAX_FRAMES = 4
_VISIBLE_SELECTOR_COUNT_JS = """selector => {
    try {
        return [...document.querySelectorAll(selector)].filter(el => {
            const style = getComputedStyle(el);
            return el.getClientRects().length > 0 &&
                style.visibility !== 'hidden' && style.visibility !== 'collapse';
        }).length;
    } catch (_) { return null; }
}"""
_HOME = "https://mp.eastmoney.com/collect/pc_writer/index.html#/"
_EDITOR = "https://mp.eastmoney.com/collect/pc_article/index.html#/"
_MANAGE = "https://mp.eastmoney.com/collect/pc_writer/index.html#/content/articlelist"
_LIST_LINK_COUNT_JS = """() => [...document.querySelectorAll('a[href*="caifuhao.eastmoney.com/news/"]')]
    .filter(el => el.getClientRects().length > 0).length"""


def _post_submit_route_category(url: str) -> str:
    """Fixed diagnostic only: the list's loaded DOM is not yet calibrated."""
    try:
        parsed = urlsplit(url or "")
        if parsed.hostname != "mp.eastmoney.com":
            return "login" if parsed.hostname and "eastmoney.com" in parsed.hostname else "other"
        if parsed.path == "/collect/pc_writer/index.html" and parsed.fragment.split("?", 1)[0] == "/content/articlelist":
            return "content_list"
        if parsed.path == "/collect/pc_article/index.html":
            return "editor"
        if "usercenter" in parsed.path.lower():
            return "login"
        return "other"
    except ValueError:
        return "probe_error"
_TITLE = (
    "input[placeholder='标题(1-64字)']",
    "input[placeholder*='标题'][maxlength='64']",
)
_BODY = (
    ".cfh_editor_area[contenteditable='true']",
    ".cfh_editor_area",
    ".ProseMirror[contenteditable='true']",
)
_COMPACT_BODY = _BODY[:2]
_BODY_MARKER = "data-geo-eastmoney-body"
_BODY_INSPECT_REJECTION_JS = r"""el => {
    if (!el || !el.isConnected) return 'detached';
    const style = getComputedStyle(el);
    const rect = el.getBoundingClientRect();
    if (style.display === 'none' || style.visibility === 'hidden' ||
        style.pointerEvents === 'none' || Number(style.opacity || 1) === 0)
        return 'css_hidden';
    if (rect.width < 240 || rect.height < 80) return 'undersized';
    if (/(^|[-_\s])(disabled|readonly)([-_\s]|$)/i.test(String(el.className || '')))
        return 'disabled_class';
    if (el.parentElement && el.parentElement.closest('[contenteditable="true"]'))
        return 'nested_editable';
    if (el.tagName.toLowerCase() === 'body' && window === window.top)
        return 'main_body';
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
    "nested_editable", "main_body", "rejected_metadata", "other",
})
_BODY_UPLOAD = ("input#upload_input[multiple]", ".dialog_wrapper input[type='file'][multiple]")
_COVER_UPLOAD = (
    ".dialog_wrapper input#upload_input:not([multiple])",
    ".dialog_wrapper input[type='file']:not([multiple])",
)
_SUBMIT = ("发布",)
_SUBMIT_SELECTORS = ("div.button_publish.item.editor-btn.editor-main-btn",)

DESKTOP_EDITOR_RULE = {
    "hosts": ("mp.eastmoney.com",),
    "paths": ("/collect/pc_article/index.html",),
    "title": _TITLE,
    "body": _BODY,
    "body_marker": _BODY_MARKER,
    "final": _SUBMIT_SELECTORS,
    "final_labels": _SUBMIT,
}

_SOURCE_LABELS = {
    "0": "无需标注",
    "none": "无需标注",
    "unmarked": "无需标注",
    "3": "个人观点",
    "personal": "个人观点",
    "personal_opinion": "个人观点",
    "2": "站内引用",
    "onsite": "站内引用",
    "onsite_quote": "站内引用",
    "1": "网络来源",
    "network": "网络来源",
    "network_source": "网络来源",
    "4": "AI生成",
    "ai": "AI生成",
    "ai_generated": "AI生成",
}




def _is_final_publish_response(response) -> bool:
    """只接受本次最终提交动作对应的 GetData 写请求。

    东方财富把草稿、自动保存和最终发布复用在同一 URL 上，因此 URL 和成功
    JSON 都不足以建立因果关系；必须同时检查 method 与请求动作载荷。
    """

    request = getattr(response, "request", None)
    method = str(getattr(request, "method", "") or "").upper()
    url = str(getattr(response, "url", "") or "")
    try:
        parsed = urlsplit(url)
    except ValueError:
        return False
    payload = unquote_plus(str(getattr(request, "post_data", "") or "")).lower()
    if method not in {"POST", "PUT", "PATCH"}:
        return False
    if (
        parsed.scheme != "https"
        or parsed.hostname != "mp.eastmoney.com"
        or parsed.path.lower() != "/apistock/tran/getdata"
    ):
        return False
    action_key = r"(?:action|method|operation|op|command|cmd|func(?:tion)?|type|api)"
    assignment = rf"{action_key}[\"']?\s*[:=]\s*[\"']?"
    if re.search(
        assignment + r"(?:draft|save[_-]?draft|autosave|article[_-]?save)\b",
        payload,
    ):
        return False
    if re.search(
        assignment + r"(?:publish|release|content\.post|articleadd|submit)\b",
        payload,
    ):
        return True
    # 某些 GetData 包装器不用 action 字段，而把服务名作为唯一顶层 key。
    return bool(
        re.search(
            r"[\"'](?:content\.post|articleadd|publish|release|submit)[\"']\s*:",
            payload,
        )
    )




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


def _mark_media_failure(substage: str) -> None:
    """Persist a fixed diagnostic without exposing media paths or page content."""
    marker = getattr(bk, "mark_failure_substage", None)
    if marker is not None:
        marker(substage)


def _exact_text(text: str) -> re.Pattern[str]:
    """生成 Playwright ``has_text`` 用的精确文案正则。

    前后容忍页面换行/空格，但不能把 ``\\s`` 误写成匹配字面量反斜杠的
    ``\\\\s``，否则真站上所有信息来源选项都无法命中。
    """
    return re.compile(r"^\s*" + re.escape(text) + r"\s*$")


async def _bounded_selector_probe(call, deadline: float):
    remaining = deadline - asyncio.get_running_loop().time()
    if remaining <= 0:
        raise asyncio.TimeoutError
    return await asyncio.wait_for(
        call(), timeout=min(remaining, _SELECTOR_PROBE_CALL_TIMEOUT_S)
    )


async def _body_candidate_resolution_state(frames, selector: str, deadline: float) -> str:
    """Recheck resolver gates without changing the editor or reading its body."""
    try:
        total = 0
        candidate = None
        for frame_index, frame in enumerate(frames):
            locator = frame.locator(selector)
            count = await _bounded_selector_probe(locator.count, deadline)
            if type(count) is not int or not 0 <= count <= 1000:
                return "probe_error"
            total += count
            if count == 1 and total == 1:
                candidate = (locator.first, frame_index)
        if total == 0:
            return "raw_absent"
        if total != 1:
            return "raw_multiple"
        if candidate is None:
            return "probe_error"
        locator, frame_index = candidate
        visible = await _bounded_selector_probe(locator.is_visible, deadline)
        if visible is False:
            return "playwright_hidden"
        if visible is not True:
            return "probe_error"
        prefilter = await _bounded_selector_probe(
            lambda: locator.evaluate("""el => ({
              disabled: !!(el.disabled || el.readOnly ||
                el.getAttribute('aria-disabled') === 'true' ||
                el.getAttribute('aria-readonly') === 'true' ||
                el.closest('[inert],fieldset[disabled],[aria-disabled="true"],[aria-readonly="true"]')),
              writable: !!(el instanceof HTMLTextAreaElement ||
                el.isContentEditable || el.getAttribute('contenteditable') === 'true' ||
                el.getAttribute('role') === 'textbox')
            })"""),
            deadline,
        )
        if not isinstance(prefilter, dict) or any(
            type(prefilter.get(key)) is not bool for key in ("disabled", "writable")
        ):
            return "probe_error"
        if prefilter["disabled"]:
            return "prefilter_disabled"
        if not prefilter["writable"]:
            return "prefilter_unwritable"
        inspected = await _bounded_selector_probe(
            lambda: locator.evaluate(
                fk._INSPECT_EDITOR_JS,
                {"tier": "dedicated", "child_frame": frame_index > 0},
            ),
            deadline,
        )
        if not isinstance(inspected, dict) or type(inspected.get("eligible")) is not bool:
            return "probe_error"
        if inspected["eligible"]:
            return "inspector_eligible_after_failure"
        gate = await _bounded_selector_probe(
            lambda: locator.evaluate(_BODY_INSPECT_REJECTION_JS), deadline,
        )
        if gate not in _BODY_INSPECT_REJECTION_GATES:
            return "probe_error"
        return f"inspector_rejected_{gate}"
    except Exception:  # noqa: BLE001 - diagnostic must not alter original failure
        return "probe_error"


async def _body_marker_state(frames, deadline: float) -> tuple[str, int | None]:
    try:
        total = 0
        for frame in frames:
            count = await _bounded_selector_probe(
                frame.locator(f'[{_BODY_MARKER}="1"]').count, deadline
            )
            if type(count) is not int or not 0 <= count <= 1000:
                return "probe_error", None
            total += count
        return ("absent" if total == 0 else "unique" if total == 1 else "multiple"), min(total, 1000)
    except Exception:  # noqa: BLE001 - diagnostic must not alter original failure
        return "probe_error", None


async def _log_editor_selector_failure(page: "Page", selectors: tuple[str, ...], target: str) -> None:
    """Persist only fixed selector labels and visible counts after resolution failed."""
    if target not in {"title", "body"}:
        raise ValueError("invalid editor diagnostic target")
    frame_probe_error = False
    try:
        frames = list(page.frames)
    except Exception:  # noqa: BLE001 - a navigation can detach frames
        frames = []
        frame_probe_error = True
    if not frames and not frame_probe_error:
        frames = [page]
    deadline = asyncio.get_running_loop().time() + _SELECTOR_PROBE_BUDGET_S
    too_many_frames = len(frames) > _SELECTOR_PROBE_MAX_FRAMES
    timed_out = False
    for index, selector in enumerate(selectors):
        visible = 0
        valid = not (frame_probe_error or too_many_frames or timed_out)
        for frame in frames[:_SELECTOR_PROBE_MAX_FRAMES] if valid else ():
            try:
                remaining = deadline - asyncio.get_running_loop().time()
                if remaining <= 0:
                    raise asyncio.TimeoutError
                count = await asyncio.wait_for(
                    bk.eval_script(
                        frame, None, default=None, _func=_VISIBLE_SELECTOR_COUNT_JS,
                        _arg=selector,
                    ),
                    timeout=min(remaining, _SELECTOR_PROBE_CALL_TIMEOUT_S),
                )
            except asyncio.TimeoutError:
                timed_out = True
                count = None
            except Exception:  # noqa: BLE001 - diagnostic must not change failure
                count = None
            if not isinstance(count, int) or isinstance(count, bool) or not 0 <= count <= 1000:
                valid = False
                break
            visible += count
        outcome = "probe_error" if not valid else (
            "absent" if visible == 0 else "unique" if visible == 1 else "ambiguous"
        )
        fields: dict[str, str | int] = {
            "strategy": f"eastmoney_{target}_{index}_{outcome}",
            "frame_count": min(len(frames), 1000),
        }
        if valid:
            fields["count"] = min(visible, 1000)
        _log.warning("editor selector resolution failed", extra={"fields": fields})
        if target == "body" and valid and visible == 1:
            state = await _body_candidate_resolution_state(frames, selector, deadline)
            try:
                _log.info(
                    "body editor resolver gate after failure",
                    extra={"fields": {
                        "strategy": f"eastmoney_body_resolution_{index}_{state}",
                        "frame_count": min(len(frames), 1000),
                    }},
                )
            except Exception:  # noqa: BLE001 - retain the original page failure
                pass
    if target == "body":
        state, count = (
            ("probe_error", None) if frame_probe_error or too_many_frames or timed_out
            else await _body_marker_state(frames, deadline)
        )
        marker_fields: dict[str, str | int] = {
            "strategy": f"eastmoney_body_marker_{state}",
            "frame_count": min(len(frames), 1000),
        }
        if count is not None:
            marker_fields["count"] = count
        try:
            _log.info("body editor marker after failure", extra={"fields": marker_fields})
        except Exception:  # noqa: BLE001 - retain the original page failure
            pass


class EastmoneyPublisher(ScaffoldPublisher):
    code = CODE
    name = "东方财富"
    editor_url = _EDITOR

    async def classify_post_submit_navigation(
        self, page: "Page", article: Article
    ) -> str | None:
        # articlelist currently has no proved submitted filter or fresh load
        # marker. Its historical links cannot become this click's receipt.
        return await bk.classify_loaded_article_page(page, article.title or "", CODE)

    def desktop_editor_url(self, account: Account) -> str:
        return _EDITOR

    async def open_editor(self, page: "Page", account: Account, article: Article) -> None:
        if not desktop_editor_prepared(page):
            try:
                await page.goto(_EDITOR, wait_until="commit", timeout=30000)
                try:
                    await page.wait_for_load_state("domcontentloaded", timeout=15000)
                except Exception:  # noqa: BLE001
                    pass
                await asyncio.sleep(3)
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError("打开东方财富编辑器失败", detail=str(exc)) from exc

        # 未登录会跳到 pc_writer/usercenter.html，并以内嵌 iframe 承载统一登录页；这个 URL
        # 不含传统的 /login，通用 classify_page_block 无法单独识别。
        current_url = (page.url or "").lower()
        if any(x in current_url for x in ("/usercenter.html", "exaccount", "backurl=")):
            raise LoginRequiredError("东方财富登录态已失效")
        await fk.classify_page_block(page)
        if await fk.first_locator(page, _TITLE, timeout=20.0) is None:
            await _log_editor_selector_failure(page, _TITLE, "title")
            raise PlatformDownError("东方财富图文标题框未出现")
        if await fk.resolve_body_editor(
            page, _BODY, timeout=20.0, marker=_BODY_MARKER,
            compact_dedicated_selectors=_COMPACT_BODY,
        ) is None:
            await _log_editor_selector_failure(page, _BODY, "body")
            raise PlatformDownError("东方财富正文编辑器未出现")

    async def do_publish(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None",
    ) -> PublishResult:
        if opts.desktop_execution and opts.schedule_at:
            raise ContentRejectedError("东方财富桌面端尚不支持预约发布，已阻止即时提交")
        reject_pending_inline_images(article.content or "")
        origin = "original"
        bk.mark_pre_submit_stage("title_input")
        await self._step(on_step, "填标题")
        if opts.desktop_execution:
            await self._fill_desktop_title(page, article.title.strip())
        else:
            await fk.fill_control(page, _TITLE, article.title.strip(), label="标题")

        bk.mark_pre_submit_stage("body_editor")
        await self._step(on_step, "移除外链并填正文")
        markdown = fk.without_external_links(fk.without_images(article.content or ""))
        if opts.desktop_execution:
            await self._fill_body(page, markdown, desktop_execution=True)
        else:
            await self._fill_body(page, markdown)

        images = fk.local_image_paths(article, limit=32, include_cover=False)
        if images:
            bk.mark_pre_submit_stage("body_media")
            await self._step(on_step, f"上传正文图片({len(images)}张)")
            await self._upload_body_images(page, images)
        if article.cover_local_path:
            bk.mark_pre_submit_stage("cover_media")
            await self._step(on_step, "上传封面")
            await self._upload_cover(page, article.cover_local_path)

        bk.mark_pre_submit_stage("post_body_fields")
        await self._step(on_step, "设置内容属性与信息来源")
        await self._set_original(page, enabled=origin == "original")
        source = "ai" if opts.declare_ai_generated else "none"
        await self._set_information_source(page, source)

        await self._ensure_rules_checked(page)
        bk.mark_pre_submit_stage("publish_control")
        if opts.dry_run:
            if not await fk.has_submit(page, _SUBMIT):
                raise PlatformDownError("dry-run 未找到东方财富发布按钮")
            await self._step(on_step, "dry-run:停在提交审核前")
            return PublishResult(platform_post_id="dry-run")

        await self._step(on_step, "提交东方财富审核")
        # 所有可逆的控件解析都必须在 durable checkpoint 前完成。否则按钮缺失会
        # 留下一个“已开始最终提交”但实际零点击的永久阻断记录。
        submit = await self._resolve_final_submit(page)
        if submit is None:
            raise PlatformDownError("东方财富最终发布按钮未找到或不唯一")
        if on_step is None:
            raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
        await on_step("提交东方财富最终发布", SUBMIT_STATE_FINAL_STARTED)
        try:
            return await self._submit_final_once(page, submit, article.title)
        except (ContentRejectedError, UnknownError):
            raise
        except Exception as exc:  # noqa: BLE001 checkpoint 后一律 unknown
            raise UnknownError(
                "东方财富最终提交已开始，后续结果无法确认，禁止自动重试",
                detail=str(exc),
            ) from exc

    async def _fill_desktop_title(self, page: "Page", title: str) -> None:
        """Use the platform's visible input and verify the browser's value."""
        fields = page.locator(", ".join(_TITLE))
        if await fields.count() != 1:
            raise PlatformDownError("东方财富标题输入框不唯一，已停止真实输入")
        field = fields.first
        if not await field.is_visible():
            raise PlatformDownError("东方财富标题输入框不可见，已停止真实输入")
        await field.fill(title)
        if await field.input_value() != title:
            raise PlatformDownError("东方财富标题真实输入未生效，已停止")

    async def check_health(self, page: "Page", account: Account) -> bool:
        try:
            await page.goto(_HOME, wait_until="commit", timeout=30000)
            try:
                await page.wait_for_load_state("domcontentloaded", timeout=15000)
            except Exception:  # noqa: BLE001
                pass
            await asyncio.sleep(2)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("打开东方财富后台失败", detail=str(exc)) from exc
        current_url = (page.url or "").lower()
        if any(x in current_url for x in ("/usercenter.html", "exaccount", "backurl=")):
            return False
        try:
            await fk.classify_page_block(page)
        except LoginRequiredError:
            return False
        if await fk.first_locator(
            page,
            (".user-info", ".avator-wrap", ".nick-name", "a[href*='content/articlelist']"),
            timeout=8.0,
        ) is not None:
            return True
        raise PlatformDownError("东方财富后台缺少已登录账号标记")

    async def _resolve_final_submit(self, page: "Page"):
        """检查点前要求精确 selector 只命中一个可点击控件。"""

        try:
            matches = page.locator(_SUBMIT_SELECTORS[0])
            if await matches.count() != 1:
                return None
            submit = matches.first
            if not await submit.is_visible() or await submit.is_disabled():
                return None
            await submit.scroll_into_view_if_needed(timeout=8000)
            return submit
        except Exception:  # noqa: BLE001 可逆预检失败，保持 platform_down
            return None

    async def _submit_final_once(
        self, page: "Page", submit, title: str, *, timeout: float = 45.0
    ) -> PublishResult:
        """点击一次，并只消费 armed 后、动作载荷明确为最终发布的回执。"""

        captured: list[tuple[int, str]] = []
        tasks: set[asyncio.Task] = set()
        eligible_requests: set[int] = set()
        final_requests: set[int] = set()
        armed = False

        async def capture(response) -> None:
            try:
                body = await asyncio.wait_for(response.text(), 5.0)
            except Exception:  # noqa: BLE001 空响应仍须作为 unknown 证据处理
                body = ""
            captured.append((int(response.status), body))

        def watch_request(request) -> None:
            if armed:
                eligible_requests.add(id(request))

        def watch(response) -> None:
            request = getattr(response, "request", None)
            if (
                not armed
                or request is None
                or id(request) not in eligible_requests
                or not _is_final_publish_response(response)
            ):
                return
            final_requests.add(id(request))
            bk.mark_final_request_status("response_observed")
            task = asyncio.create_task(capture(response))
            tasks.add(task)
            task.add_done_callback(tasks.discard)

        def watch_finished(request) -> None:
            if id(request) in final_requests:
                bk.mark_final_request_status("completed")

        page.on("request", watch_request)
        page.on("response", watch)
        page.on("requestfinished", watch_finished)
        try:
            armed = True
            click_uncertain = False
            try:
                bk.note_final_publish_click(page)
                await submit.click(timeout=8000)
                bk.note_final_publish_click_completed(page)
            except Exception:  # noqa: BLE001 点击可能已送达，继续只读观察
                click_uncertain = True

            processed = 0
            deadline = asyncio.get_event_loop().time() + timeout
            while asyncio.get_event_loop().time() < deadline:
                await asyncio.sleep(0.2)
                while processed < len(captured):
                    status_code, body = captured[processed]
                    processed += 1
                    ok, response_id = fk._json_success_and_id(body)
                    if status_code >= 500:
                        bk.mark_final_request_status("failed")
                        raise UnknownError(
                            f"东方财富最终发布接口返回 HTTP {status_code}，结果不确定，禁止自动重试"
                        )
                    if status_code >= 400 or ok is False:
                        bk.mark_final_request_status("failed")
                        bk.mark_final_receipt_status("business_rejected")
                        raise ContentRejectedError("东方财富明确拒绝本次发布")
                    if ok is True and response_id:
                        bk.mark_final_receipt_status("business_accepted")
                        public_url = f"https://caifuhao.eastmoney.com/news/{response_id}"
                        return PublishResult(
                            url=public_url,
                            preview_url=public_url,
                            platform_post_id=response_id,
                            submission_receipt="publish_api_accepted",
                            published_at=datetime.now(timezone.utc).isoformat(),
                        )
                    if ok is True:
                        bk.mark_final_receipt_status("business_accepted")
                        # The final publish API accepted this request. Review and
                        # public URL discovery are separate from submission.
                        return PublishResult(
                            submission_receipt="publish_api_accepted",
                            published_at=datetime.now(timezone.utc).isoformat(),
                        )
            # An automatic management-page navigation and visible news links
            # can all belong to older posts. Until the submitted/reviewing
            # list and its fresh load are proven, an unparseable final API
            # response must remain unknown.
            await self._log_post_submit_list_probe(page)
            message = (
                "东方财富最终发布点击结果不确定，观察期内未取得本次回执，禁止自动重试"
                if click_uncertain
                else "东方财富最终提交后未取得因果绑定的发布回执，禁止自动重试"
            )
            raise UnknownError(message)
        finally:
            try:
                page.remove_listener("request", watch_request)
            except Exception:  # noqa: BLE001
                pass
            try:
                page.remove_listener("response", watch)
            except Exception:  # noqa: BLE001
                pass
            for event, listener in (("requestfinished", watch_finished),):
                try:
                    page.remove_listener(event, listener)
                except Exception:  # noqa: BLE001
                    pass

    async def _log_post_submit_list_probe(self, page: "Page") -> None:
        """Only fixed route/count diagnostics; never promote an old row to success."""
        try:
            category = _post_submit_route_category(getattr(page, "url", "") or "")
            fields: dict[str, str | int] = {
                "strategy": f"eastmoney_post_submit_route_{category}",
            }
            if category == "content_list":
                count = await asyncio.wait_for(
                    bk.eval_script(page, None, default=None, _func=_LIST_LINK_COUNT_JS, _arg=None),
                    timeout=2.0,
                )
                if type(count) is int and count >= 0:
                    fields["count"] = min(count, 3)
        except Exception:  # noqa: BLE001 - diagnostic must not alter result
            fields = {"strategy": "eastmoney_post_submit_route_probe_error"}
        try:
            _log.warning("Eastmoney post-submit route unverified", extra={"fields": fields})
        except Exception:  # noqa: BLE001 - diagnostic must not alter result
            pass

    async def _result_from_manage(self, page: "Page", title: str) -> PublishResult:
        post_id = await self._article_id_from_manage(page, title)
        if not post_id:
            raise UnknownError(
                "东方财富最终发布已接受但缺少稳定稿件 ID，管理页无法按精确标题唯一核验，禁止自动重试"
            )
        public_url = f"https://caifuhao.eastmoney.com/news/{post_id}"
        return PublishResult(
            url=public_url,
            preview_url=public_url,
            platform_post_id=post_id,
            published_at=datetime.now(timezone.utc).isoformat(),
        )

    async def _article_id_from_manage(self, page: "Page", title: str) -> str:
        """管理页只接受精确标题的唯一稳定文章 ID。"""
        wanted = (title or "").strip()
        if not wanted:
            return ""
        try:
            await page.goto(_MANAGE, wait_until="commit", timeout=20000)
            try:
                await page.wait_for_load_state("domcontentloaded", timeout=15000)
            except Exception:  # noqa: BLE001 - 列表 DOM 回读才是权威
                pass
            await asyncio.sleep(2)
            ids = await bk.eval_script(
                page,
                None,
                default=[],
                _arg=wanted,
                _func=r"""(title)=>{
                  const norm=s=>String(s||'').replace(/\s+/g,' ').trim();
                  const wanted=norm(title), ids=[];
                  if(!wanted)return ids;
                  const nodes=[...document.querySelectorAll('a,[class*=title],[class*=Title]')]
                    .filter(e=>e.offsetParent!==null&&norm(e.textContent)===wanted);
                  for(const node of nodes){
                    const scope=node.closest('tr,li,[class*=item],[class*=Item],[class*=card],[class*=Card]')||node.parentElement;
                    const links=[node,...((scope&&scope.querySelectorAll)?scope.querySelectorAll('a[href]'):[])];
                    for(const link of links){
                      const href=(link&&link.href)||(link&&link.getAttribute&&link.getAttribute('href'))||'';
                      const m=href.match(/caifuhao\.eastmoney\.com\/news\/([0-9A-Za-z]+)/i)
                        ||href.match(/[?&#](?:artcode|articleId)=([0-9A-Za-z]+)/i);
                      if(m)ids.push(m[1]);
                    }
                  }
                  return [...new Set(ids)];
                }""",
            )
            if isinstance(ids, list):
                unique = {str(value).strip() for value in ids if str(value).strip()}
                if len(unique) == 1:
                    return unique.pop()
            return ""
        except Exception:  # noqa: BLE001 - 提交已发生，核验失败保持 unknown
            return ""

    async def _fill_body(
        self, page: "Page", markdown: str, *, desktop_execution: bool = False
    ) -> bk.BodyWriteResult:
        """桌面用真实粘贴，线上保留既有三路径；结构校验由修复器执行。"""
        editor = await fk.resolve_body_editor(
            page, _BODY, timeout=25.0, marker=_BODY_MARKER,
            compact_dedicated_selectors=_COMPACT_BODY,
        )
        if editor is None:
            raise PlatformDownError("东方财富正文编辑器未找到")

        prepared_html = mdrender.apply_inline_style(
            await render_publish_body_html(page, markdown)
        )

        def render(source: str) -> str:
            if source != markdown:
                raise ValueError("东方财富正文来源已变化")
            return prepared_html

        async def clear() -> None:
            ok = await bk.eval_script(
                editor.root,
                None,
                default=False,
                _arg=editor.selector,
                _func=r"""sel=>{
                  const el=document.querySelector(sel);if(!el)return false;
                  el.focus();const s=getSelection(),r=document.createRange();r.selectNodeContents(el);
                  s.removeAllRanges();s.addRange(r);
                  try{document.execCommand('delete',false,null)}catch(_){}
                  el.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'deleteContent'}));
                  el.dispatchEvent(new Event('change',{bubbles:true}));
                  return true;
                }""",
            )
            if not ok:
                raise PlatformDownError("清空东方财富正文失败")
            await asyncio.sleep(0.2)

        async def paste_write(html: str) -> bool:
            written = await bk.synthetic_paste_html(editor.root, editor.selector, html)
            await asyncio.sleep(0.8)
            return written

        async def insert_html_write(html: str) -> bool:
            written = bool(await bk.eval_script(
                editor.root,
                None,
                default=False,
                _arg=[editor.selector, html],
                _func=r"""args=>{
                  const [sel,html]=args,e=document.querySelector(sel);if(!e)return false;
                  e.focus();const s=getSelection(),r=document.createRange();r.selectNodeContents(e);r.collapse(false);
                  s.removeAllRanges();s.addRange(r);
                  const ok=document.execCommand('insertHTML',false,html);
                  e.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'insertFromPaste'}));
                  return !!ok;
                }""",
            ))
            await asyncio.sleep(0.8)
            return written

        async def dom_range_write(html: str) -> bool:
            written = bool(await bk.eval_script(
                editor.root,
                None,
                default=False,
                _arg=[editor.selector, html],
                _func=r"""args=>{
                  const [sel,html]=args,e=document.querySelector(sel);if(!e)return false;
                  e.focus();const r=document.createRange();r.selectNodeContents(e);r.deleteContents();
                  r.insertNode(r.createContextualFragment(html));
                  e.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'insertFromPaste'}));
                  e.dispatchEvent(new Event('change',{bubbles:true}));return true;
                }""",
            ))
            await asyncio.sleep(0.8)
            return written

        async def clear_native() -> None:
            target = editor.root.locator(editor.selector).first
            if not (await target.inner_text()).strip():
                return
            await target.click()
            await target.press("ControlOrMeta+A")
            await target.press("Backspace")
            if (await target.inner_text()).strip():
                raise PlatformDownError("东方财富正文真实清空后仍有内容")

        async def paste_native(html: str) -> bool:
            route = urlsplit(str(page.url or ""))
            if (route.scheme, route.hostname) != ("https", "mp.eastmoney.com"):
                raise PlatformDownError("东方财富编辑器域名变化，已阻止正文输入")
            async with _TRUSTED_PASTE_LOCK:
                prepared = False
                try:
                    target = editor.root.locator(editor.selector).first
                    before = await target.inner_text()
                    await page.context.grant_permissions(
                        ["clipboard-write"],
                        origin="https://mp.eastmoney.com",
                    )
                    await target.click()
                    await target.press("ControlOrMeta+End")
                    prepared = bool(await bk.eval_script(
                        page, None, default=False, _arg=html,
                        _func="""async html => {
                          if (!navigator.clipboard?.write || !window.ClipboardItem) return false;
                          try {
                            await navigator.clipboard.write([new ClipboardItem({
                              'text/html': new Blob([html], {type:'text/html'}),
                              'text/plain': new Blob([new DOMParser().parseFromString(html,'text/html').body.textContent || ''], {type:'text/plain'})
                            })]);
                            return true;
                          } catch (_) { return false; }
                        }""",
                    ))
                    if not prepared:
                        return False
                    await page.keyboard.press("ControlOrMeta+v")
                    for _ in range(20):
                        if len((await target.inner_text()).strip()) > len(before.strip()):
                            return True
                        await asyncio.sleep(0.1)
                    return False
                finally:
                    cleared = await bk.eval_script(
                        page, None, default=False, _arg=None,
                        _func="""async () => {
                          try { await navigator.clipboard.writeText(''); return true; }
                          catch (_) { return false; }
                        }""",
                    )
                    if not cleared:
                        raise PlatformDownError("东方财富剪贴板清理失败，已停止")

        strategies = (
            (bk.BodyWriteStrategy("trusted_html_paste", render, clear_native, paste_native),)
            if desktop_execution else (
                bk.BodyWriteStrategy("clipboard_html", render, clear, paste_write),
                bk.BodyWriteStrategy("insert_html", render, clear, insert_html_write),
                bk.BodyWriteStrategy("dom_range", render, clear, dom_range_write),
            )
        )
        result = await bk.execute_body_write_repair(
            authoritative_source=markdown,
            capability="rich",
            strategies=strategies,
        )
        if not result.dispatched:
            raise FormatRepairExhaustedError(
                "东方财富正文真实输入或格式核验失败" if desktop_execution else
                "东方财富三条富文本正文修复路径均失败",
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
        self._body_editor_root = editor.root
        self._body_editor_selector = editor.selector
        return result


    async def _upload_body_images(self, page: "Page", paths: list[str]) -> None:
        with closing(imageutil.UploadImages()) as files:
            upload_paths = [await files.compress(path) for path in paths]
            await self._insert_body_images(page, upload_paths)

    async def _insert_body_images(self, page: "Page", paths: list[str]) -> None:
        editor = await fk.resolve_body_editor(
            page, _BODY, timeout=25.0, marker=_BODY_MARKER,
            compact_dedicated_selectors=_COMPACT_BODY,
        )
        if editor is None:
            _mark_media_failure("media_write_unconfirmed")
            raise PlatformDownError("东方财富正文编辑器未找到")
        body = editor.root.locator(editor.selector).first
        before = await body.locator("img").count()
        for start in range(0, len(paths), 10):
            batch = paths[start : start + 10]
            editor = await fk.resolve_body_editor(
                page, _BODY, timeout=25.0, marker=_BODY_MARKER,
                compact_dedicated_selectors=_COMPACT_BODY,
            )
            if editor is None:
                _mark_media_failure("media_write_unconfirmed")
                raise PlatformDownError("东方财富正文编辑器未找到")
            body = editor.root.locator(editor.selector).first
            await body.click()
            image_tool = await fk.first_locator(
                editor.root,
                ("[title='图片']", "[aria-label='图片']", "[data-title='图片']"),
                timeout=2.0,
            )
            if image_tool is not None:
                await image_tool.click()
            elif not await fk.click_text(editor.root, ["图片"], timeout=5.0):
                _mark_media_failure("media_write_unconfirmed")
                raise PlatformDownError("东方财富正文图片工具未找到")
            upload = await fk.first_locator(
                editor.root, _BODY_UPLOAD, visible=False, timeout=8.0
            )
            if upload is None:
                _mark_media_failure("media_write_unconfirmed")
                raise PlatformDownError("东方财富正文图片上传控件未出现")
            try:
                await upload.set_input_files(batch)
            except FileNotFoundError:
                _mark_media_failure("image_source_temporary")
                raise
            except Exception:  # noqa: BLE001 - preserve the original pre-submit failure
                _mark_media_failure("media_write_unconfirmed")
                raise

            insert = (
                editor.root.locator(".btn_confirm")
                .filter(has_text=_exact_text("插入"))
                .first
            )
            deadline = asyncio.get_event_loop().time() + 90.0
            while asyncio.get_event_loop().time() < deadline:
                if await insert.count() and await insert.is_visible():
                    classes = str(await insert.get_attribute("class") or "")
                    if not {"disabled", "is-disabled"}.intersection(classes.split()):
                        await insert.click()
                        break
                await asyncio.sleep(0.6)
            else:
                _mark_media_failure("image_upload_timeout")
                raise PlatformDownError("东方财富正文图片上传超时")
            await asyncio.sleep(1)

        editor = await fk.resolve_body_editor(
            page, _BODY, timeout=25.0, marker=_BODY_MARKER,
            compact_dedicated_selectors=_COMPACT_BODY,
        )
        if editor is None:
            _mark_media_failure("media_write_unconfirmed")
            raise PlatformDownError("东方财富正文编辑器未找到")
        after = await editor.root.locator(editor.selector).first.locator("img").count()
        if after <= before:
            _mark_media_failure("media_write_unconfirmed")
            raise PlatformDownError("东方财富正文图片上传后未插入编辑器")

    async def _upload_cover(self, page: "Page", path: str) -> None:
        operation = "trigger_probe"
        try:
            trigger = page.locator(".select-cover-img").first
            if not await trigger.count() or not await trigger.is_visible():
                _mark_media_failure("image_toolbar_missing")
                raise PlatformDownError("东方财富封面入口未找到")
            operation = "trigger_click"
            await trigger.click()
            operation = "upload_lookup"
            upload = await fk.first_locator(page, _COVER_UPLOAD, visible=False, timeout=8.0)
            if upload is None:
                _mark_media_failure("media_write_unconfirmed")
                raise PlatformDownError("东方财富封面上传控件未出现")
            with closing(imageutil.UploadImages()) as files:
                upload_path = await files.compress(path)
                operation = "set_input_files"
                await upload.set_input_files(upload_path)
                operation = "cover_readback"
                cover = page.locator(".cover_img_wrap").first
                deadline = asyncio.get_event_loop().time() + 90.0
                while asyncio.get_event_loop().time() < deadline:
                    if await cover.count() and await cover.is_visible():
                        style = str(await cover.get_attribute("style") or "")
                        if "url(" in style:
                            return
                    await asyncio.sleep(0.6)
            _mark_media_failure("image_identity_unconfirmed")
            raise PlatformDownError("东方财富封面上传后未回显")
        except PlatformDownError:
            raise
        except Exception as exc:  # noqa: BLE001 - preserve the original pre-submit error
            if operation == "set_input_files" and isinstance(exc, FileNotFoundError):
                substage = "image_source_temporary"
            elif operation == "set_input_files" and type(exc).__name__ == "TimeoutError":
                substage = "image_upload_timeout"
            else:
                substage = "media_write_unconfirmed"
            _mark_media_failure(substage)
            raise

    async def _set_original(self, page: "Page", *, enabled: bool) -> bool:
        """设置可选的原创权益，并返回页面最终是否声明原创。

        东方财富只向部分账号展示原创控件。控件缺失表示不能申领原创权益，并不表示
        普通文章不能发布；此时保持未声明状态，由“信息来源”继续完成必填合规选择。
        """

        group = page.locator(".footer_group").filter(has_text=re.compile(r"原创[：:]")).first
        if not await group.count() or not await group.is_visible():
            return False
        icon = group.locator(".radio-icon").first
        classes = str(await icon.get_attribute("class") or "")
        selected = "on" in classes.split()
        if selected != enabled:
            await icon.click()
            await asyncio.sleep(0.2)
            classes = str(await icon.get_attribute("class") or "")
            selected = "on" in classes.split()
        if selected != enabled:
            raise PlatformDownError("东方财富原创声明切换未生效")
        return selected

    async def _set_information_source(self, page: "Page", source: str) -> None:
        label = _SOURCE_LABELS.get(source, "")
        if not label:
            raise ContentRejectedError(f"未知的东方财富信息来源:{source}")
        group = page.locator(".footer_group").filter(has_text=re.compile(r"信息来源[：:]")).first
        if not await group.count() or not await group.is_visible():
            raise PlatformDownError("东方财富信息来源控件未找到")
        option = group.locator(".el-radio").filter(has_text=_exact_text(label)).first
        if not await option.count() or not await option.is_visible():
            raise PlatformDownError(f"东方财富信息来源选项未找到:{label}")
        await option.click()
        await asyncio.sleep(0.2)
        classes = str(await option.get_attribute("class") or "")
        if "is-checked" not in classes:
            checked = await option.locator("input[type='radio']").first.is_checked()
            if not checked:
                raise PlatformDownError(f"东方财富信息来源未选中:{label}")

    async def _ensure_rules_checked(self, page: "Page") -> None:
        item = page.locator(".read_item").first
        if not await item.count() or not await item.is_visible():
            raise PlatformDownError("东方财富发文规范确认控件未找到")
        icon = item.locator(".check-icon").first
        classes = str(await icon.get_attribute("class") or "")
        if "on" not in classes.split():
            await icon.click()


registry.register(CODE, EastmoneyPublisher)
