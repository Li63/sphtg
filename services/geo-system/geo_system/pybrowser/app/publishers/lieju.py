"""列举网分类信息发布器。

固定城市+末级栏目，正文转纯文本，图片最多 2 张且压到 1MB 内。联系人/电话/地址只读取站内
账号资料自动填充值；若真站仍要求逐篇输入则明确失败，不把敏感字段写入 extra_config。
"""

from __future__ import annotations

import asyncio
import contextlib
import json
import os
import random
import re
import struct
from dataclasses import replace
from datetime import datetime, timezone
from html import unescape
from typing import TYPE_CHECKING
from urllib.parse import parse_qs, unquote_plus, urlencode, urljoin, urlparse, urlunparse

from .. import imageutil
from ..errors import (
    CaptchaError,
    ContentRejectedError,
    LoginRequiredError,
    PlatformDownError,
    RateLimitError,
    UnknownError,
)
from ..schemas import Account, Article, PublishOpts, PublishResult
from ..publish_protocol import SUBMIT_STATE_FINAL_STARTED
from . import browserkit as bk
from . import formkit as fk
from . import registry
from .base import OnStep, desktop_editor_prepared
from .scaffold import ScaffoldPublisher

if TYPE_CHECKING:
    from playwright.async_api import Page

    from ..captcha_client import CaptchaTrace, SolveCaptcha


CODE = "lieju"
_HOME = "https://www.lieju.com/member/"
_TITLE = ("#atc_title", "input[name='atc_title']")
_BODY = ("#atc_content", "textarea[name='atc_content']")
_ZONE = ("#atc_zone_id", "select[name='atc_zone_id']")
_STREET = ("#atc_street_id", "select[name='atc_street_id']")
_TYPE = (
    "#atc_leibie",
    "select[name='atc_leibie']",
    "select[name='postdb[leibie]']",
    "input[name='atc_leibie']",
    "input[name='postdb[leibie]']",
)
_IMAGES = ("#in_url1", "input[type='file'][name^='local_file']")
_SUBMIT_INPUT = ("#sub", "input[type='submit'][name='sub']")
_TICKET = ("#ticket", "input[name='postdb[ticket]']")
_CAPTCHA_IFRAME = (
    "iframe#tcaptcha_iframe_dy",
    "iframe[src*='captcha']",
    "iframe[name*='captcha']",
)
_CAPTCHA_BACKGROUND = ("#slideBg", ".tc-bg-img", ".slideBg")
# 真站 drag_ele 模板实际可拖元素位于拼图区域；底部 #verifyBtn/.tc-verify-button 是
# 隐藏的备用验证按钮，不能拿来做滑块几何。保留旧选择器只作模板兼容兜底。
_CAPTCHA_HANDLE = (".tc-fg-item.tc-slider-normal", "#verifyBtn", ".tc-verify-button")
_CAPTCHA_TRACK = ("#tcImgArea", ".tc-imgarea", ".tc-verify-button-wrap")
_CAPTCHA_REFRESH = (
    "#embedRefreshButton button",
    ".refreshButton button",
    "#embedRefreshButton",
    "#refreshButton",
    ".tc-embed-refresh-button",
)
_CAPTCHA_FOREGROUND = ".tc-fg-item"
_CAPTCHA_PIECE = ".tc-fg-item:not(.tc-slider-normal)"
_CAPTCHA_MAX_ATTEMPTS = 2
_SUCCESS_RE = re.compile(r"信息发布成功|发布信息成功|发布成功|提交成功|已提交审核|等待审核")
_CAPTCHA_ERROR_RE = re.compile(r"验证码.{0,8}(错误|失败|失效)|请.{0,6}(重新)?验证|滑块.{0,8}(失败|失效)")
_RATE_LIMIT_RE = re.compile(r"发布频繁|操作频繁|今日.{0,8}(上限|不能发布)|稍后再试")
_CONTENT_ERROR_RE = re.compile(
    r"发布失败|提交失败|内容.{0,8}(违规|不合规|重复)|标题.{0,8}(错误|不合规)|"
    r"请填写|不能为空|格式不正确|请选择"
)
_HTML_HREF_RE = re.compile(r"(?i)href\s*=\s*[\"']([^\"']+)[\"']")
_AUTOFILL = {
    "联系人": ("#atc_linkman", "input[name='atc_linkman']"),
}
_SENSITIVE_FIELDS = {
    "业务地址": ("business_address", ("#atc_dizhi", "input[name='atc_dizhi']")),
    "联系电话": ("contact_phone", ("#atc_mobphone", "input[name='atc_mobphone']")),
}
_PLAINTEXT_SENSITIVE_KEYS = {
    "address",
    "business_address",
    "contact",
    "contact_phone",
    "dizhi",
    "editpwd",
    "linkman",
    "mobphone",
    "password",
    "phone",
}
_TOPIC_TAG_RE = re.compile(
    r"(?<![\w#])#([^#\n]{1,40})#|(?<![\w#])#([\w\u4e00-\u9fff-]{1,40})"
)
_MAX_BODY_CHARS = 15_000
_MAX_IMAGES = 2

# The first two path segments are account city/category IDs. There is no safe
# common non-root path prefix; the desktop coordinator must compare the full
# path returned by desktop_editor_url(account), not this sentinel alone.
DESKTOP_EDITOR_RULE = {
    "hosts": ("post.lieju.com",),
    "paths": ("/__account_scoped__/",),
    "title": _TITLE,
    "body": _BODY,
    "final": _SUBMIT_INPUT,
    "final_labels": ("发布",),
}


def _markdown_plain_preserve_lines(value: str) -> str:
    """Remove Markdown syntax without collapsing the form's line boundaries."""
    lines = [fk.markdown_plain(line) for line in (value or "").splitlines()]
    return "\n".join(lines).strip()


def _extract_topic_tags(value: str) -> list[str]:
    tags: list[str] = []
    for match in _TOPIC_TAG_RE.finditer(value or ""):
        tag = (match.group(1) or match.group(2) or "").strip()
        if tag and tag not in tags:
            tags.append(tag)
    return tags


def _plain_body_payload(
    body: str,
    image_count: int,
    topics: list[str],
    *,
    markdown: str = "",
    image_ids: list[str] | None = None,
) -> str:
    payload: dict[str, object] = {
        "body": str(body or ""),
        "image_count": max(0, int(image_count or 0)),
        "topics": [str(tag) for tag in topics if str(tag)],
        "image_ids": [str(value) for value in (image_ids or []) if str(value)],
    }
    if markdown:
        payload["markdown"] = markdown
    return json.dumps(payload, ensure_ascii=False, sort_keys=True, separators=(",", ":"))


def _decode_plain_body_payload(value: str) -> dict:
    try:
        payload = json.loads(value or "{}")
    except (json.JSONDecodeError, TypeError):
        return {}
    return payload if isinstance(payload, dict) else {}


def _summarize_plain_body_payload(value: str) -> bk.StructureSummary:
    payload = _decode_plain_body_payload(value)
    body = str(payload.get("body") or "")
    try:
        image_count = max(0, int(payload.get("image_count") or 0))
    except (TypeError, ValueError):
        image_count = 0
    topics = payload.get("topics")
    if not isinstance(topics, list):
        topics = []
    canonical = body
    image_ids = payload.get("image_ids")
    if not isinstance(image_ids, list):
        image_ids = []
    if image_ids:
        canonical += "\n" + "\n".join(
            f"\u241eimage:{str(value)}\u241e" for value in image_ids
        )
    elif image_count:
        canonical += "\n" + "\n".join(
            f"\u241eimage:{index}\u241e" for index in range(image_count)
        )
    if topics:
        canonical += "\n" + "\n".join(
            f"\u241etopic:{str(tag)}\u241e" for tag in topics
        )
    return bk.summarize_plain_text_structure(canonical)


class LiejuPublisher(ScaffoldPublisher):
    code = CODE
    name = "列举网"

    async def desktop_prepare_editor(self, page: "Page", account: Account) -> None:
        raise PlatformDownError("桌面真实浏览器输入尚未完成，已在打开编辑器前停止")

    async def classify_post_submit_navigation(
        self, page: "Page", article: Article
    ) -> str | None:
        """Only a loaded public detail page is verifiable without a POST receipt."""
        try:
            return await bk.classify_loaded_article_page(page, article.title, self.code)
        except Exception:  # noqa: BLE001 navigation evidence fails closed
            return None

    def __init__(self) -> None:
        super().__init__()
        self._solve_captcha: "SolveCaptcha | None" = None
        self._captcha_trace: "CaptchaTrace | None" = None
        # 一次 publisher 实例只允许派发一次最终提交。点击状态未知时也不复位，绝不重发。
        self._submit_started = False

    def desktop_editor_url(self, account: Account) -> str:
        self._reject_plaintext_sensitive_config(account)
        city = self._numeric_config(account, "city_code")
        category = self._numeric_config(account, "category_code")
        return f"https://post.lieju.com/{city}/{category}/"

    async def publish(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None" = None,
        solve_captcha: "SolveCaptcha | None" = None,
        captcha_trace: "CaptchaTrace | None" = None,
    ) -> PublishResult:
        """显式声明验证码钩子，供 api/publish 的签名门控按需注入。"""
        if opts.desktop_execution:
            raise PlatformDownError("桌面真实浏览器输入尚未完成，已在打开编辑器前停止")
        if opts.desktop_execution and opts.schedule_at:
            raise ContentRejectedError("列举网桌面端尚不支持预约发布，已阻止即时提交")
        # 内容上限是静态平台约束，必须在导航、表单定位或任何其它浏览器交互前
        # 拒绝。过去在表单阶段截断正文/限制图片切片会把“少发了一部分”伪装成
        # 成功；现在保留权威原文并返回明确 content_rejected。
        self._preflight_article(article)
        self._solve_captcha = solve_captcha
        self._captcha_trace = captcha_trace
        try:
            return await super().publish(page, account, article, opts, on_step)
        finally:
            self._solve_captcha = None
            self._captcha_trace = None

    @staticmethod
    def _preflight_article(article: Article) -> None:
        body = _markdown_plain_preserve_lines(article.content or "")
        if not body.strip():
            raise ContentRejectedError("列举网纯文本描述为空")
        if len(body) > _MAX_BODY_CHARS:
            raise ContentRejectedError(
                f"列举网纯文本描述最多 {_MAX_BODY_CHARS} 个字符，当前 {len(body)} 个字符"
            )

        # 以实际待上传的本地路径去重计数；同一张封面同时出现在正文映射中只算一张。
        # 不调用 local_image_paths(limit=...)，因为该帮助函数会静默丢弃超限项。
        image_paths: list[str] = []
        if article.cover_local_path:
            image_paths.append(str(article.cover_local_path))
        image_paths.extend(
            str(path or "") for path in (article.inline_images or {}).values()
        )
        image_count = len({path for path in image_paths if path})
        if image_count > _MAX_IMAGES:
            raise ContentRejectedError(
                f"列举网最多上传 {_MAX_IMAGES} 张图片，当前 {image_count} 张"
            )

    async def open_editor(self, page: "Page", account: Account, article: Article) -> None:
        self.editor_url = self.desktop_editor_url(account)
        if not desktop_editor_prepared(page):
            try:
                await page.goto(self.editor_url, wait_until="commit", timeout=30000)
                try:
                    await page.wait_for_load_state("domcontentloaded", timeout=15000)
                except Exception:  # noqa: BLE001
                    pass
                await asyncio.sleep(1.5)
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError("打开列举网发布表单失败", detail=str(exc)) from exc
        if await fk.first_locator(page, _TITLE, timeout=12.0) is None:
            await fk.classify_page_block(page)
            raise PlatformDownError("列举网发布表单标题框未出现")
        # 游客也能看到近似发布表单，但会多出逐篇管理密码。必须以“安全退出”链接严格判定
        # 已登录，避免发布器误走游客发帖并诱导把密码放入明文 extra_config。
        if await fk.first_locator(page, ("a[href*='action=quit']",), timeout=3.0) is None:
            raise LoginRequiredError("列举网登录态已失效")

    async def do_publish(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None",
    ) -> PublishResult:
        if opts.desktop_execution:
            raise PlatformDownError("列举网图片入口与保存回读尚未完成原生迁移，已停止填写")
        # 列举网会从账号资料自动回填联系人/电话；无论在哪一步失败，都必须在 API 的
        # FailureRecorder 截图/保存 HTML 前清空这些字段，避免调试包留下个人信息。
        try:
            return await self._fill_and_validate(page, account, article, opts, on_step)
        finally:
            await self._clear_sensitive_fields(page)

    async def _native_fill_plain(
        self, page: "Page", selectors: tuple[str, ...], text: str, *, label: str
    ) -> None:
        """Write a plain field through Chrome input, never through a DOM setter."""
        for selector in selectors:
            fields = page.locator(selector)
            if await fields.count() != 1 or not await fields.first.is_visible():
                continue
            field = fields.first
            await field.click()
            await page.keyboard.press("ControlOrMeta+a")
            await page.keyboard.insert_text(text)
            if (await field.input_value()).strip() != text.strip():
                raise PlatformDownError(f"列举网{label}原生输入未被表单接收")
            return
        raise PlatformDownError(f"列举网{label}控件不唯一或不可见")

    async def _native_fill_body(self, page: "Page", payload: str) -> None:
        body = str(_decode_plain_body_payload(payload).get("body") or "")
        if not body:
            raise ContentRejectedError("列举网正文为空")
        await self._native_fill_plain(page, _BODY, body, label="描述")

    async def _native_clear_sensitive_fields(self, page: "Page") -> None:
        """Clear only visible sensitive controls via keyboard before diagnostics."""
        selectors_to_clear = list(_AUTOFILL.values()) + [
            selectors for _, selectors in _SENSITIVE_FIELDS.values()
        ]
        for selectors in selectors_to_clear:
            for selector in selectors:
                fields = page.locator(selector)
                if await fields.count() != 1 or not await fields.first.is_visible():
                    continue
                field = fields.first
                await field.click()
                await page.keyboard.press("ControlOrMeta+a")
                await page.keyboard.press("Backspace")
                if (await field.input_value()).strip():
                    raise PlatformDownError("列举网敏感字段原生清理未生效")
                break

    async def _fill_and_validate(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None",
    ) -> PublishResult:
        await self._step(on_step, "选择地区与分类")
        await fk.choose_value(page, _ZONE, fk.config(account, "zone_id", required=True), label="区域")
        street = fk.config(account, "street_id")
        if street:
            await fk.choose_value(page, _STREET, street, label="街道")
        await self._choose_category_type(page, account)

        await self._step(on_step, "填分类信息标题与纯文本描述")
        await fk.fill_control(page, _TITLE, article.title.strip(), label="标题")
        body = _markdown_plain_preserve_lines(article.content or "")

        image_limit = await self._image_upload_limit(page)
        raw_images = fk.local_image_paths(article, limit=_MAX_IMAGES + 1)
        if len(raw_images) > image_limit:
            raise ContentRejectedError(
                f"列举网当前账号最多上传 {image_limit} 张图片，当前 {len(raw_images)} 张"
            )
        images: list[str] = []
        with contextlib.closing(imageutil.UploadImages()) as files:
            for path in raw_images:
                compressed = await files.compress(
                    path, max_dim=1600, max_bytes=950_000, quality=80
                )
                if os.path.getsize(compressed) > 1_000_000:
                    raise ContentRejectedError(
                        "列举网图片压缩后仍超过 1MB，请更换或进一步压缩图片"
                    )
                images.append(compressed)

            image_ids = [os.path.basename(path) for path in images]
            expected_payload = _plain_body_payload(
                body, len(images), _extract_topic_tags(body), image_ids=image_ids
            )
            authoritative_payload = _plain_body_payload(
                body,
                len(images),
                _extract_topic_tags(body),
                markdown=article.content or "",
                image_ids=image_ids,
            )
            body_write = await self._repair_plain_body(
                page, authoritative_payload, images
            )

        # Complete the routing and title fields before final submission.
        await fk.choose_value(
            page, _ZONE, fk.config(account, "zone_id", required=True), label="区域"
        )
        if street:
            await fk.choose_value(page, _STREET, street, label="街道")
        await self._choose_category_type(page, account)
        await fk.fill_control(page, _TITLE, article.title.strip(), label="标题")

        autofill_values = await self._verify_sensitive_autofill(page)
        await self._validate_fresh_form_fields(
            page, account, article.title.strip(), autofill_values, include_sensitive=False
        )

        if images:
            await self._step(on_step, f"已验证分类信息图片({len(images)}张)")

        if not body_write.dispatched:
            raise PlatformDownError("列举网正文写入未完成，已在最终提交前中止")

        # 账号资料会自动回填联系人；验证码截图和 captcha_trace 只能包含验证码裁图，
        # 因此在任何截图/识别前先清空联系人、电话和地址。
        await self._clear_sensitive_fields(page)

        if opts.dry_run:
            await self._restore_autofill(page, autofill_values)
            await self._fill_sensitive_fields(page, account)
            await self._validate_fresh_form_fields(
                page, account, article.title.strip(), autofill_values, include_sensitive=True
            )
            submit = await fk.first_locator(page, _SUBMIT_INPUT, timeout=3.0)
            if submit is None or not await submit.is_enabled():
                raise PlatformDownError("dry-run 未找到列举网最终发布按钮")
            await self._step(on_step, "dry-run:已校验加密字段，未触发验证码并停在发布前")
            return PublishResult(platform_post_id="dry-run")

        if await self._captcha_pending(page):
            solved = await self._try_solve_tcaptcha(page)
            if not solved:
                raise CaptchaError("列举网发布需要完成腾讯滑块验证，请人工接管")

        await self._restore_autofill(page, autofill_values)
        await self._fill_sensitive_fields(page, account)
        await self._validate_fresh_form_fields(
            page, account, article.title.strip(), autofill_values, include_sensitive=True
        )

        await self._step(on_step, "提交列举网分类信息")
        if on_step is None:
            raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
        await on_step("提交列举网最终发布", SUBMIT_STATE_FINAL_STARTED)
        return await self._submit_once(
            page,
            expected_payload=expected_payload,
            body_write=body_write,
        )


    async def _repair_plain_body(
        self, page: "Page", authoritative_payload: str, images: list[str]
    ) -> bk.BodyWriteResult:
        """Dispatch one plain-text body write through a preselected form path."""

        async def render(source: str) -> str:
            decoded = _decode_plain_body_payload(source)
            body = _markdown_plain_preserve_lines(
                str(decoded.get("markdown") or "")
            )
            decoded_image_ids = decoded.get("image_ids")
            if not isinstance(decoded_image_ids, list):
                decoded_image_ids = []
            return _plain_body_payload(
                body,
                int(decoded.get("image_count") or 0),
                _extract_topic_tags(body),
                image_ids=[str(value) for value in decoded_image_ids],
            )

        async def clear() -> None:
            cleared = await bk.eval_script(
                page,
                None,
                default=False,
                _arg=list(_BODY),
                _func=r"""(sels)=>{
                    const el=sels.map(s=>document.querySelector(s)).find(Boolean);
                    if(!el)return false;
                    if('value' in el){
                        const proto=el instanceof HTMLTextAreaElement?HTMLTextAreaElement.prototype:HTMLInputElement.prototype;
                        const setter=Object.getOwnPropertyDescriptor(proto,'value');
                        if(setter&&setter.set)setter.set.call(el,'');else el.value='';
                    }else el.textContent='';
                    el.dispatchEvent(new Event('input',{bubbles:true}));
                    el.dispatchEvent(new Event('change',{bubbles:true}));
                    return true;
                }""",
            )
            if not cleared:
                raise PlatformDownError("列举网描述控件无法清空")
            controls = page.locator("input[type='file'][name^='local_file']")
            try:
                for index in range(await controls.count()):
                    await controls.nth(index).set_input_files([])
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError("列举网图片控件无法清空") from exc
            await asyncio.sleep(0.2)


        async def native_write(payload: str) -> bool:
            body = str(_decode_plain_body_payload(payload).get("body") or "")
            return bool(
                await bk.eval_script(
                    page,
                    None,
                    default=False,
                    _arg=[list(_BODY), body],
                    _func=r"""(args)=>{
                        const [sels,text]=args,el=sels.map(s=>document.querySelector(s)).find(Boolean);
                        if(!el)return false;
                        const proto=el instanceof HTMLTextAreaElement?HTMLTextAreaElement.prototype:HTMLInputElement.prototype;
                        const setter=Object.getOwnPropertyDescriptor(proto,'value');
                        if(setter&&setter.set)setter.set.call(el,text);else el.value=text;
                        el.dispatchEvent(new Event('input',{bubbles:true}));
                        el.dispatchEvent(new Event('change',{bubbles:true}));return true;
                    }""",
                )
            )

        async def paste_write(payload: str) -> bool:
            body = str(_decode_plain_body_payload(payload).get("body") or "")
            return bool(
                await bk.eval_script(
                    page,
                    None,
                    default=False,
                    _arg=[list(_BODY), body],
                    _func=r"""(args)=>{
                        const [sels,text]=args,el=sels.map(s=>document.querySelector(s)).find(Boolean);
                        if(!el)return false;el.focus();
                        try{
                            const dt=new DataTransfer();dt.setData('text/plain',text);
                            const ev=new ClipboardEvent('paste',{clipboardData:dt,bubbles:true,cancelable:true});
                            Object.defineProperty(ev,'clipboardData',{value:dt});el.dispatchEvent(ev);return true;
                        }catch(e){return false;}
                    }""",
                )
            )

        async def insert_write(payload: str) -> bool:
            body = str(_decode_plain_body_payload(payload).get("body") or "")
            return bool(
                await bk.eval_script(
                    page,
                    None,
                    default=False,
                    _arg=[list(_BODY), body],
                    _func=r"""(args)=>{
                        const [sels,text]=args,el=sels.map(s=>document.querySelector(s)).find(Boolean);
                        if(!el)return false;el.focus();
                        try{el.select&&el.select();return document.execCommand('insertText',false,text)===true;}
                        catch(e){return false;}
                    }""",
                )
            )

        async def with_images(writer, payload: str) -> bool:
            if not await writer(payload):
                return False
            if images:
                await self._upload_images(page, images)
            await asyncio.sleep(0.2)
            return True

        result = await bk.execute_body_write_repair(
            authoritative_source=authoritative_payload,
            capability="plain",
            strategies=(
                bk.BodyWriteStrategy(
                    "native_setter", render, clear,
                    lambda payload: with_images(native_write, payload),
                    summarize_expected=_summarize_plain_body_payload,
                    summarize_actual=_summarize_plain_body_payload,
                ),
                bk.BodyWriteStrategy(
                    "text_plain_paste", render, clear,
                    lambda payload: with_images(paste_write, payload),
                    summarize_expected=_summarize_plain_body_payload,
                    summarize_actual=_summarize_plain_body_payload,
                ),
                bk.BodyWriteStrategy(
                    "insert_text", render, clear,
                    lambda payload: with_images(insert_write, payload),
                    summarize_expected=_summarize_plain_body_payload,
                    summarize_actual=_summarize_plain_body_payload,
                ),
            ),
        )
        if not result.dispatched:
            raise PlatformDownError(
                "列举网纯文本正文写入未确认，已在最终提交前中止",
                detail=f"stage={result.failure_stage or 'unknown'};strategy={result.strategy or 'unknown'}",
            )
        self._body_write_result = result
        return result


    async def _submit_once(
        self,
        page: "Page",
        *,
        timeout: float = 45.0,
        expected_payload: str = "",
        body_write: bk.BodyWriteResult | None = None,
    ) -> PublishResult:
        """只点击一次 #sub；点击后的任何异常/未知状态均保持闩锁并拒绝重试。"""
        if self._submit_started:
            raise UnknownError("列举网本次发布已经尝试提交，状态未知时禁止再次点击")

        submit = await fk.first_locator(page, _SUBMIT_INPUT, timeout=5.0)
        if submit is None:
            raise PlatformDownError("列举网最终发布按钮未找到")
        try:
            if not await submit.is_visible() or not await submit.is_enabled():
                raise PlatformDownError("列举网最终发布按钮不可用")
            await submit.scroll_into_view_if_needed(timeout=5000)
        except PlatformDownError:
            raise
        except Exception as exc:  # noqa: BLE001 尚未点击，可明确报控件故障
            raise PlatformDownError("检查列举网最终发布按钮失败", detail=type(exc).__name__) from exc

        before_url = str(page.url or "")
        captured: list[tuple[int, str, str, bool]] = []
        tasks: set[asyncio.Task] = set()
        require_payload_evidence = bool(expected_payload)
        saw_verified_payload = False

        async def capture(response) -> None:
            nonlocal saw_verified_payload
            try:
                body = await asyncio.wait_for(response.text(), timeout=5.0)
            except Exception:  # noqa: BLE001 响应体不可读仍保留状态码/URL证据
                body = ""
            verified = True
            if require_payload_evidence:
                verified = await self._request_matches_plain_payload(
                    response.request, expected_payload
                )
                saw_verified_payload = saw_verified_payload or verified
            captured.append(
                (int(response.status or 0), str(response.url or ""), body[:131072], verified)
            )

        def on_response(response) -> None:
            try:
                method = str(response.request.method or "").upper()
                host = (urlparse(str(response.url or "")).hostname or "").lower()
                if method != "POST" or not (host == "lieju.com" or host.endswith(".lieju.com")):
                    return
                task = asyncio.ensure_future(capture(response))
                tasks.add(task)
                task.add_done_callback(tasks.discard)
            except Exception:  # noqa: BLE001 监听只作取证，不影响单击闩锁
                return

        page.on("response", on_response)
        try:
            # 闩锁必须在 click 前落下：Playwright 超时时 click 可能已派发，绝不能据异常再点。
            self._submit_started = True
            bk.note_final_publish_click(page)
            try:
                await submit.click(timeout=8000, no_wait_after=True)
                bk.note_final_publish_click_completed(page)
            except Exception as exc:  # noqa: BLE001 click 状态不可知，一律禁止重试
                raise UnknownError(
                    "列举网点击提交后状态未知，已禁止自动重试",
                    detail=type(exc).__name__,
                ) from exc

            loop = asyncio.get_event_loop()
            deadline = loop.time() + timeout
            while loop.time() < deadline:
                await asyncio.sleep(0.25)

                for status, response_url, body, payload_verified in list(captured):
                    self._raise_explicit_submit_error(body, status=status)
                    if require_payload_evidence and not payload_verified:
                        continue
                    result = await self._success_result(
                        page,
                        before_url=before_url,
                        response_url=response_url,
                        evidence_text=body,
                    )
                    if result is not None:
                        return result

                body_text = await self._page_body_text(page)
                self._raise_explicit_submit_error(body_text, status=0)

            raise UnknownError("列举网提交后未取得明确成功或失败证据，已禁止自动重试")
        finally:
            with contextlib.suppress(Exception):
                page.remove_listener("response", on_response)
            if tasks:
                with contextlib.suppress(Exception):
                    await asyncio.wait(tasks, timeout=1.0)

    @staticmethod
    async def _request_matches_plain_payload(request, expected_payload: str) -> bool:
        """Verify the actual browser POST contains the authoritative text/files.

        Lieju has no draft endpoint.  A same-page DOM readback therefore is only
        a pre-submit check; production success additionally requires evidence
        from the POST request that produced the response.  The payload itself is
        examined in memory and is never returned or logged.
        """

        expected = _decode_plain_body_payload(expected_payload)
        expected_body = str(expected.get("body") or "")
        expected_images = expected.get("image_ids")
        if not isinstance(expected_images, list):
            expected_images = []
        if not expected_body:
            return False

        try:
            raw = request.post_data_buffer
            if callable(raw):
                raw = raw()
            if hasattr(raw, "__await__"):
                raw = await raw
            if raw is None:
                text = request.post_data
                if callable(text):
                    text = text()
                if hasattr(text, "__await__"):
                    text = await text
                raw = str(text or "").encode("utf-8", errors="ignore")
        except Exception:  # noqa: BLE001 request bodies may be unavailable by driver
            return False

        if isinstance(raw, str):
            raw = raw.encode("utf-8", errors="ignore")
        if not isinstance(raw, (bytes, bytearray)) or not raw:
            return False
        data = bytes(raw)

        candidates: list[str] = []
        for encoding in ("utf-8", "gb18030", "latin1"):
            try:
                candidates.append(data.decode(encoding))
            except (UnicodeDecodeError, LookupError):
                continue
        candidates.extend(unquote_plus(value) for value in list(candidates))

        def normalized(value: str) -> str:
            return str(value or "").replace("\r\n", "\n").replace("\r", "\n")

        expected_text = normalized(expected_body)

        def body_field_matches(value: str) -> bool:
            value = normalized(value)
            # application/x-www-form-urlencoded after unquote_plus
            if re.search(r"(?:^|&)atc_content=", value):
                return any(
                    expected_text in part.split("=", 1)[1]
                    for part in value.split("&")
                    if part.startswith("atc_content=") and "=" in part
                )
            # multipart/form-data: bind the text to the exact field instead of
            # accepting an accidental match in another field or uploaded file.
            for marker in (
                'name="atc_content"',
                "name='atc_content'",
                "name=atc_content",
            ):
                if marker not in value:
                    continue
                tail = value.split(marker, 1)[1]
                if "\n\n" in tail and expected_text in tail.split("\n\n", 1)[1]:
                    return True
            return False

        body_present = any(body_field_matches(value) for value in candidates)
        if not body_present:
            return False
        return all(
            any(
                re.search(
                    r"filename\s*=\s*[\"']?" + re.escape(str(image_id)), value
                )
                for value in candidates
            )
            for image_id in expected_images
            if str(image_id)
        )

    @staticmethod
    def _raise_explicit_submit_error(text: str, *, status: int) -> None:
        if status >= 500:
            raise PlatformDownError(f"列举网提交接口异常 HTTP {status}")
        if status >= 400:
            raise ContentRejectedError(f"列举网提交请求被拒绝 HTTP {status}")
        sample = LiejuPublisher._visible_evidence_text(text)
        if _CAPTCHA_ERROR_RE.search(sample):
            raise CaptchaError("列举网提交时验证码校验失败")
        if _RATE_LIMIT_RE.search(sample):
            raise RateLimitError("列举网限制本次发布频率或达到当日上限")
        if _CONTENT_ERROR_RE.search(sample) and not _SUCCESS_RE.search(sample):
            raise ContentRejectedError("列举网明确拒绝本次发布，请检查页面校验提示")

    @staticmethod
    def _visible_evidence_text(text: str) -> str:
        sample = str(text or "")[:131072]
        sample = re.sub(r"(?is)<(?:script|style)\b[^>]*>.*?</(?:script|style)>", " ", sample)
        sample = re.sub(r"(?s)<[^>]+>", " ", sample)
        return unescape(sample)

    async def _success_result(
        self,
        page: "Page",
        *,
        before_url: str,
        response_url: str,
        evidence_text: str,
    ) -> PublishResult | None:
        current_url = str(page.url or "")
        # Only a response to this attempt's verified POST can acknowledge receipt.
        if not response_url:
            return None
        explicit_success = bool(_SUCCESS_RE.search(self._visible_evidence_text(evidence_text)))
        links = [current_url, response_url]
        links.extend(self._links_from_text(evidence_text, base=current_url or response_url or before_url))
        links.extend(await self._page_links(page))

        public_url = ""
        management_url = ""
        # 只接受本次响应正文、响应 URL 或本次导航 URL 给出的稳定 ID；页面上
        # 已存在的“查看信息/管理信息”历史链接只能补充同一 ID 的展示 URL，
        # 绝不能为本次提交提供 ID。权威表面彼此冲突时 fail closed。
        authoritative_ids = {
            value
            for value in (
                self._post_id_from_url(current_url) if current_url != before_url else "",
                self._post_id_from_url(response_url),
                self._post_id_from_text(evidence_text),
            )
            if value
        }
        if len(authoritative_ids) > 1:
            return None
        post_id = next(iter(authoritative_ids), "")
        for link in links:
            normalized = self._normalize_lieju_url(link, base=current_url or before_url)
            if not normalized:
                continue
            candidate_id = self._post_id_from_url(normalized)
            if post_id and candidate_id and candidate_id != post_id:
                continue
            path = (urlparse(normalized).path or "").lower()
            if candidate_id and path.endswith(".html") and "/member/" not in path:
                public_url = public_url or normalized
            elif candidate_id and re.search(r"/(member|manage|info|detail|view)", path):
                management_url = management_url or normalized

        if not explicit_success:
            return None
        if not post_id:
            return PublishResult(
                submission_receipt="publish_api_accepted",
                published_at=datetime.now(timezone.utc).isoformat(),
            )

        preview_url = management_url or public_url or (current_url if current_url != before_url else "")
        return PublishResult(
            url=public_url,
            preview_url=preview_url,
            platform_post_id=post_id,
            published_at=datetime.now(timezone.utc).isoformat(),
        )

    @staticmethod
    async def _page_body_text(page: "Page") -> str:
        try:
            return str(await page.locator("body").inner_text(timeout=1500) or "")[:131072]
        except Exception:  # noqa: BLE001 页面导航切换期间暂不可读
            return ""

    @staticmethod
    async def _page_links(page: "Page") -> list[str]:
        try:
            links = await page.locator("a[href]").evaluate_all(
                """els => els.filter(el => {
                  const text=(el.textContent||'').trim();
                  return /查看信息|查看详情|管理信息|编辑信息|立即查看|返回管理/.test(text);
                }).slice(0, 50).map(el => el.href || '')"""
            )
            return [str(link) for link in links if isinstance(link, str) and link]
        except Exception:  # noqa: BLE001 页面无链接/导航中
            return []

    @staticmethod
    def _links_from_text(text: str, *, base: str) -> list[str]:
        return [urljoin(base, unescape(href)) for href in _HTML_HREF_RE.findall(str(text or ""))]

    @staticmethod
    def _normalize_lieju_url(url: str, *, base: str) -> str:
        value = urljoin(base or "https://www.lieju.com/", str(url or "").strip())
        parsed = urlparse(value)
        host = (parsed.hostname or "").lower()
        if host != "lieju.com" and not host.endswith(".lieju.com"):
            return ""
        # 平台管理链接可能夹带会话/追踪参数。只保留公开数字 ID 和固定动作名，
        # 绝不把 token、手机号或任意 query 回传到 geo-server/publish_records。
        allowed: list[tuple[str, str]] = []
        for key, values in parse_qs(parsed.query).items():
            lowered = key.lower()
            for item in values:
                if lowered in {"id", "infoid", "info_id", "postid", "post_id", "aid"} and re.fullmatch(
                    r"\d{5,}", item
                ):
                    allowed.append((lowered, item))
                elif lowered == "action" and item.lower() in {"view", "detail", "manage", "edit"}:
                    allowed.append((lowered, item.lower()))
        return urlunparse((parsed.scheme, parsed.netloc, parsed.path, "", urlencode(allowed), ""))

    @staticmethod
    def _post_id_from_url(url: str) -> str:
        parsed = urlparse(str(url or ""))
        query = parse_qs(parsed.query)
        for key in ("id", "infoid", "info_id", "postid", "post_id", "aid"):
            value = str((query.get(key) or [""])[0])
            if re.fullmatch(r"\d{5,}", value):
                return value
        matches = re.findall(r"(?:^|/)(\d{5,})(?:\.html|/|$)", parsed.path or "", re.I)
        return matches[-1] if matches else ""

    @staticmethod
    def _post_id_from_text(text: str) -> str:
        sample = str(text or "")[:131072]
        try:
            data = json.loads(sample)
        except Exception:  # noqa: BLE001 非 JSON 的成功 HTML 继续正则提取
            data = None

        def find_id(value, depth: int = 0) -> str:
            if depth > 5:
                return ""
            if isinstance(value, dict):
                for key in ("id", "infoid", "info_id", "postid", "post_id", "aid"):
                    candidate = str(value.get(key, "") or "")
                    if re.fullmatch(r"\d{5,}", candidate):
                        return candidate
                for child in value.values():
                    found = find_id(child, depth + 1)
                    if found:
                        return found
            elif isinstance(value, list):
                for child in value:
                    found = find_id(child, depth + 1)
                    if found:
                        return found
            return ""

        found = find_id(data)
        if found:
            return found
        match = re.search(
            r"(?i)(?:info_?id|post_?id|\bid\b)[\"']?\s*[:=]\s*[\"']?(\d{5,})",
            sample,
        )
        return match.group(1) if match else ""

    async def _choose_category_type(self, page: "Page", account: Account) -> None:
        """仅真站存在子类别控件时才要求配置；无控件表示该末级栏目无需子类别。"""
        type_loc = await fk.first_locator(page, _TYPE, timeout=8.0)
        if type_loc is None:
            return
        category_type = fk.config(account, "leibie")
        if not category_type:
            raise ContentRejectedError("列举网当前栏目必须选择子类别，请重新配置账号发布参数")
        tag = (await type_loc.evaluate("el => el.tagName")).lower()
        if tag == "select":
            await fk.choose_value(page, _TYPE, category_type, label="栏目子类别", option_texts=[category_type])
        else:
            await fk.fill_control(page, _TYPE, category_type, label="栏目子类别")

    @staticmethod
    def _numeric_config(account: Account, key: str) -> str:
        value = fk.config(account, key, required=True)
        if re.fullmatch(r"[0-9]+", value) is None:
            raise ContentRejectedError(f"列举网账号发布参数 {key} 只能填写数字代码")
        return value

    @staticmethod
    def _reject_plaintext_sensitive_config(account: Account) -> None:
        keys = {
            str(key).strip().lower()
            for key, value in (account.extra_config or {}).items()
            if str(value or "").strip()
        }
        if keys & _PLAINTEXT_SENSITIVE_KEYS:
            raise ContentRejectedError("列举网联系人、电话、地址或管理密码不得写入明文 extra_config")

    async def _image_upload_limit(self, page: "Page") -> int:
        """读取真站当前账号图片额度，并把 GEO 上限收紧到最多 2 张。"""
        try:
            limit = int(
                await page.evaluate(
                    """() => {
                      const declared = Number(window.limitnum || 0);
                      const existing = document.querySelectorAll("input[type=file][name^='local_file']").length;
                      return declared > 0 ? declared : existing;
                    }"""
                )
                or 0
            )
        except Exception:  # noqa: BLE001
            limit = 0
        return max(0, min(2, limit))

    async def _upload_images(self, page: "Page", images: list[str]) -> None:
        limit = await self._image_upload_limit(page)
        if len(images) > limit:
            raise ContentRejectedError(
                f"列举网当前账号最多上传 {limit} 张图片，当前 {len(images)} 张"
            )
        target = len(images)
        if target <= 0:
            return
        controls = page.locator("input[type='file'][name^='local_file']")
        if await controls.count() < target:
            try:
                await page.evaluate("() => { if (typeof window.showinput === 'function') window.showinput(); }")
            except Exception:  # noqa: BLE001
                pass
        count = await controls.count()
        if count < target:
            raise PlatformDownError(f"列举网仅发现 {count} 个图片上传控件，账号额度为 {target} 张")
        for index, path in enumerate(images):
            try:
                await controls.nth(index).set_input_files(path)
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError(f"上传列举网第 {index + 1} 张图片失败", detail=str(exc)) from exc

    async def _captcha_pending(self, page: "Page") -> bool:
        ticket, ticket_present = await self._top_level_ticket(page)
        if ticket:
            return False
        # 真站默认只展示“点击显示验证码”，同时预加载一个隐藏 TencentCaptcha iframe。
        # 不能把“空 ticket + 隐藏 iframe”误报成已经弹出；先点击官方触发器，再只认可见挑战。
        trigger = await fk.first_locator(page, ("#TencentCaptcha",), timeout=1.0)
        if trigger is not None:
            try:
                await trigger.click(timeout=3000)
                await asyncio.sleep(1.2)
            except Exception:  # noqa: BLE001 点击失败仍按待人工验证码处理
                return True
        iframe = await fk.first_locator(
            page,
            _CAPTCHA_IFRAME,
            timeout=1.0,
        )
        if iframe is not None:
            return True
        return ticket_present

    async def _try_solve_tcaptcha(self, page: "Page") -> bool:
        """识别并拖动腾讯 TCaptcha；任何异常都安全回落人工，不触碰最终提交控件。"""
        if await self._ticket_ready(page):
            return True
        solve = self._solve_captcha
        if solve is None:
            self._trace_captcha({"kind": "slider", "platform": CODE, "outcome": "no_solver"}, {})
            return False
        frame = await self._visible_captcha_frame(page)
        if frame is None:
            self._trace_captcha({"kind": "slider", "platform": CODE, "outcome": "hidden"}, {})
            return False

        for attempt in range(1, _CAPTCHA_MAX_ATTEMPTS + 1):
            meta: dict = {"index": attempt, "kind": "slider", "platform": CODE}
            images: dict[str, bytes] = {}
            try:
                # 防止页面脚本在重试期间再次自动回填账号资料。这里只截验证码背景，不截整页。
                await self._clear_sensitive_fields(page)
                background = await self._first_visible_in_frame(frame, _CAPTCHA_BACKGROUND)
                handle = await self._first_visible_in_frame(frame, _CAPTCHA_HANDLE)
                if background is None or handle is None:
                    meta["outcome"] = "no_element"
                    self._trace_captcha(meta, images)
                    return False

                background_png = await background.screenshot(type="png")
                images["background.png"] = background_png
                background_box = await background.bounding_box()
                handle_box = await handle.bounding_box()
                if not background_box or not handle_box:
                    meta["outcome"] = "no_geometry"
                    self._trace_captcha(meta, images)
                    return False

                result = await solve(background_png, "slider", platform_code=CODE)
                distance = self._captcha_distance(result)
                if distance is None:
                    local = await self._local_slider_solution(frame, background, images)
                    if local is not None:
                        distance, background_png = local
                        meta["solver"] = "local_ddddocr"
                    else:
                        meta["outcome"] = "solve_failed"
                        self._trace_captcha(meta, images)
                        if attempt < _CAPTCHA_MAX_ATTEMPTS:
                            await self._refresh_tcaptcha(frame)
                            await asyncio.sleep(1.0)
                        continue
                else:
                    meta["solver"] = "remote"

                rendered_width = float(background_box.get("width") or 0)
                image_width = self._png_width(background_png)
                if rendered_width <= 0 or image_width <= 0:
                    meta["outcome"] = "bad_dimensions"
                    self._trace_captcha(meta, images)
                    return False
                drag_px = distance * rendered_width / image_width

                track = await self._first_visible_in_frame(frame, _CAPTCHA_TRACK)
                track_box = await track.bounding_box() if track is not None else None
                max_drag = max(
                    0.0,
                    float((track_box or background_box).get("width") or 0)
                    - float(handle_box.get("width") or 0),
                )
                if max_drag <= 0:
                    meta["outcome"] = "no_drag_space"
                    self._trace_captcha(meta, images)
                    return False
                drag_px = max(1.0, min(float(drag_px), max_drag))
                start_x = float(handle_box.get("x") or 0) + float(handle_box.get("width") or 0) / 2
                start_y = float(handle_box.get("y") or 0) + float(handle_box.get("height") or 0) / 2
                meta.update(
                    {
                        "distance": distance,
                        "image_width": image_width,
                        "rendered_width": round(rendered_width, 1),
                        "drag_px": round(drag_px, 1),
                        "max_drag": round(max_drag, 1),
                    }
                )
                meta["drag_track"] = await self._human_drag(page, start_x, start_y, drag_px)
                if await self._wait_for_ticket(page, timeout=3.0):
                    meta["outcome"] = "passed"
                    self._trace_captcha(meta, images)
                    return True

                meta["outcome"] = "ticket_empty"
                self._trace_captcha(meta, images)
                if attempt < _CAPTCHA_MAX_ATTEMPTS:
                    await self._refresh_tcaptcha(frame)
                    await asyncio.sleep(1.0)
            except Exception as exc:  # noqa: BLE001 验证码旁路失败不得掩盖主流程
                meta["outcome"] = "error"
                meta["error_type"] = type(exc).__name__
                self._trace_captcha(meta, images)
                return False
        return False

    async def _local_slider_solution(
        self, frame, background, images: dict[str, bytes]
    ) -> tuple[float, bytes] | None:
        """远端识别返回空时，本地 ddddocr 滑块兜底；依赖缺失/识别失败均返回 None。"""
        try:
            captured = await self._capture_local_slider_images(frame, background)
            if captured is None:
                return None
            target_png, clean_background_png, target_offset_x = captured
            images.clear()
            images["target.png"] = target_png
            images["background.png"] = clean_background_png
            result = await asyncio.to_thread(
                self._dddd_slide_match,
                target_png,
                clean_background_png,
            )
            match_x = self._local_match_distance(result)
            # ddddocr 返回缺口在背景图里的绝对 x；腾讯拼图块初始并不总在 x=0，
            # 真正拖动距离应扣除拼图块当前相对背景的起始偏移。
            distance = (match_x - target_offset_x) if match_x is not None else 0.0
            if distance <= 0:
                # drag_ele 的异形拼图（本次真站是三角形）会让 ddddocr 模板匹配落回
                # 拼图初始位置。用轮廓形状匹配定位背景缺口，只在结果明显位于初始
                # 位置右侧时采用；仍无法确认则安全失败，不做盲拖。
                shape_x = await asyncio.to_thread(
                    self._opencv_shape_match,
                    target_png,
                    clean_background_png,
                    target_offset_x,
                )
                distance = (shape_x - target_offset_x) if shape_x is not None else 0.0
            if distance <= 0:
                return None
            return distance, clean_background_png
        except Exception:  # noqa: BLE001 本地识别仅为旁路，任何失败都回落验证码错误
            return None

    async def _capture_local_slider_images(
        self, frame, background
    ) -> tuple[bytes, bytes, float] | None:
        """截小拼图块与隐藏全部 fg 后的纯背景；DOM 样式无论成败都原样恢复。"""
        target = await self._small_captcha_piece(frame)
        if target is None:
            return None
        target_box = await target.bounding_box()
        background_box = await background.bounding_box()
        if not target_box or not background_box:
            return None
        target_offset_x = max(
            0.0,
            float(target_box.get("x") or 0) - float(background_box.get("x") or 0),
        )
        target_png = await target.screenshot(type="png")

        foregrounds = frame.locator(_CAPTCHA_FOREGROUND)
        saved_styles: list[tuple[object, str | None]] = []
        try:
            for index in range(await foregrounds.count()):
                locator = foregrounds.nth(index)
                style = await locator.get_attribute("style")
                saved_styles.append((locator, style))
                await locator.evaluate("el => { el.style.visibility = 'hidden'; }")
            clean_background_png = await background.screenshot(
                type="png",
                animations="disabled",
                style=".tc-fg-item{visibility:hidden!important;opacity:0!important;transition:none!important}",
            )
            return target_png, clean_background_png, target_offset_x
        finally:
            for locator, style in saved_styles:
                with contextlib.suppress(Exception):
                    await locator.evaluate(
                        """(el, oldStyle) => {
                          if (oldStyle === null) el.removeAttribute('style');
                          else el.setAttribute('style', oldStyle);
                        }""",
                        style,
                    )

    @staticmethod
    async def _small_captcha_piece(frame):
        """从 fg 中选小尺寸拼图块，排除验证码底部横向长条。"""
        candidates = frame.locator(_CAPTCHA_PIECE)
        selected = None
        selected_area = float("inf")
        for index in range(await candidates.count()):
            locator = candidates.nth(index)
            try:
                if not await locator.is_visible():
                    continue
                box = await locator.bounding_box()
                if not box:
                    continue
                width = float(box.get("width") or 0)
                height = float(box.get("height") or 0)
                # 真拼图块约几十像素且接近方形；340px 底部长条与微小装饰节点均排除。
                if width < 20 or height < 20 or width > 160 or height > 160:
                    continue
                if max(width / height, height / width) > 2.5:
                    continue
                area = width * height
                if area < selected_area:
                    selected = locator
                    selected_area = area
            except Exception:  # noqa: BLE001 动态节点失效则尝试下一个
                continue
        return selected

    @staticmethod
    def _dddd_slide_match(target_png: bytes, background_png: bytes):
        import ddddocr  # noqa: PLC0415 已随正式镜像安装；懒加载避免拖垮模块导入

        ocr = ddddocr.DdddOcr(det=False, ocr=False, show_ad=False)
        return ocr.slide_match(target_png, background_png, simple_target=True)

    @staticmethod
    def _opencv_shape_match(
        target_png: bytes,
        background_png: bytes,
        target_offset_x: float,
    ) -> float | None:
        """异形拼图轮廓兜底：返回背景缺口的绝对 x，不输出图片或平台响应。"""
        import cv2  # noqa: PLC0415 ddddocr 已依赖 OpenCV；懒加载避免拖慢启动
        import numpy as np  # noqa: PLC0415

        target_image = cv2.imdecode(np.frombuffer(target_png, np.uint8), cv2.IMREAD_COLOR)
        background_image = cv2.imdecode(np.frombuffer(background_png, np.uint8), cv2.IMREAD_COLOR)
        if target_image is None or background_image is None:
            return None

        def contours(image):
            gray = cv2.cvtColor(image, cv2.COLOR_BGR2GRAY)
            edges = cv2.Canny(gray, 80, 160)
            found, _ = cv2.findContours(edges, cv2.RETR_LIST, cv2.CHAIN_APPROX_SIMPLE)
            return found

        target_h, target_w = target_image.shape[:2]
        target_candidates = []
        for contour in contours(target_image):
            x, y, width, height = cv2.boundingRect(contour)
            area = float(cv2.contourArea(contour))
            if area < 80 or width < 12 or height < 12 or width > 100 or height > 100:
                continue
            # 排除截图外框/整块矩形，只取拼图内部轮廓。
            if x <= 1 or y <= 1 or x + width >= target_w - 1 or y + height >= target_h - 1:
                continue
            target_candidates.append((area, contour, width, height))
        if not target_candidates:
            return None
        target_area, target_contour, target_shape_w, target_shape_h = max(target_candidates, key=lambda item: item[0])

        best: tuple[float, float] | None = None
        for contour in contours(background_image):
            x, _y, width, height = cv2.boundingRect(contour)
            area = float(cv2.contourArea(contour))
            if x <= target_offset_x + 5 or area < 60 or width < 12 or height < 12 or width > 120 or height > 120:
                continue
            width_ratio = width / max(1.0, float(target_shape_w))
            height_ratio = height / max(1.0, float(target_shape_h))
            area_ratio = area / max(1.0, target_area)
            if not (0.45 <= width_ratio <= 2.2 and 0.45 <= height_ratio <= 2.2 and 0.2 <= area_ratio <= 5.0):
                continue
            score = float(cv2.matchShapes(target_contour, contour, cv2.CONTOURS_MATCH_I1, 0.0))
            # 过松会把山脊/文字轮廓当缺口；真实三角形样本约 0.20。
            if score > 0.85:
                continue
            candidate = (score, float(x))
            if best is None or candidate < best:
                best = candidate
        return best[1] if best is not None else None

    @staticmethod
    def _local_match_distance(result: object) -> float | None:
        if not isinstance(result, dict):
            return None
        target = result.get("target")
        if not isinstance(target, (list, tuple)) or len(target) < 2:
            return None
        try:
            distance = float(target[0])
        except (TypeError, ValueError):
            return None
        return distance if distance > 0 else None

    @staticmethod
    async def _top_level_ticket(page: "Page") -> tuple[str, bool]:
        """只读顶层发布表单 ticket；iframe 内同名字段绝不能算过码。"""
        try:
            locator = page.locator(",".join(_TICKET)).first
            if await locator.count() == 0:
                return "", False
            return str(await locator.input_value() or "").strip(), True
        except Exception:  # noqa: BLE001 页面导航中按未就绪处理
            return "", False

    async def _ticket_ready(self, page: "Page") -> bool:
        value, _ = await self._top_level_ticket(page)
        return bool(value)

    async def _wait_for_ticket(self, page: "Page", *, timeout: float) -> bool:
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            if await self._ticket_ready(page):
                return True
            await asyncio.sleep(0.2)
        return await self._ticket_ready(page)

    @staticmethod
    async def _visible_captcha_frame(page: "Page"):
        iframe = await fk.first_locator(page, _CAPTCHA_IFRAME, timeout=1.0)
        if iframe is None:
            return None
        try:
            handle = await iframe.element_handle()
            frame = await handle.content_frame() if handle is not None else None
            if frame is not None:
                return frame
        except Exception:  # noqa: BLE001 iframe 正在重载时再按 URL 回退
            pass
        for frame in list(page.frames):
            if "captcha" in str(getattr(frame, "url", "")).lower():
                return frame
        return None

    @staticmethod
    async def _first_visible_in_frame(frame, selectors: tuple[str, ...]):
        for selector in selectors:
            try:
                locator = frame.locator(selector).first
                if await locator.count() > 0 and await locator.is_visible():
                    return locator
            except Exception:  # noqa: BLE001 frame 动态刷新，尝试下一个选择器
                continue
        return None

    @staticmethod
    def _captcha_distance(result: object) -> float | None:
        if not isinstance(result, dict):
            return None
        try:
            distance = float(result.get("distance") or 0)
        except (TypeError, ValueError):
            return None
        return distance if distance > 0 else None

    @staticmethod
    def _png_width(data: bytes) -> int:
        if len(data) < 24 or data[:8] != b"\x89PNG\r\n\x1a\n":
            return 0
        return int(struct.unpack(">I", data[16:20])[0])

    @staticmethod
    async def _human_drag(page: "Page", start_x: float, start_y: float, distance: float) -> list[list[float]]:
        """smoothstep 缓动加轻微抖动；只在验证码手柄上拖动，不点击页面其它控件。"""
        track: list[list[float]] = []
        await page.mouse.move(start_x, start_y)
        await page.mouse.down()
        try:
            steps = 28
            for index in range(1, steps + 1):
                progress = index / steps
                eased = progress * progress * (3 - 2 * progress)
                x = start_x + distance * eased + random.uniform(-0.5, 0.5)
                y = start_y + random.uniform(-1.0, 1.0)
                await page.mouse.move(x, y)
                track.append([round(x, 1), round(y, 1)])
                await asyncio.sleep(random.uniform(0.008, 0.02))
            await asyncio.sleep(0.12)
        finally:
            await page.mouse.up()
        return track

    @staticmethod
    async def _refresh_tcaptcha(frame) -> None:
        refresh = await LiejuPublisher._first_visible_in_frame(frame, _CAPTCHA_REFRESH)
        if refresh is not None:
            with contextlib.suppress(Exception):
                await refresh.click(timeout=3000)

    def _trace_captcha(self, meta: dict, images: dict[str, bytes]) -> None:
        trace = self._captcha_trace
        if trace is not None:
            trace.add_attempt(meta=meta, images=images)

    async def _verify_sensitive_autofill(self, page: "Page") -> dict[str, str]:
        missing: list[str] = []
        values: dict[str, str] = {}
        for label, selectors in _AUTOFILL.items():
            loc = await fk.first_locator(page, selectors, timeout=2.0)
            if loc is None:
                missing.append(label)
                continue
            value = str(await loc.evaluate("el => (el.value || '').trim()") or "")
            if not value:
                missing.append(label)
            else:
                values[label] = value
        if missing:
            raise ContentRejectedError(
                "列举网账号资料未自动填充:"
                + "、".join(missing)
                + "；请先在列举网账号资料中维护"
            )
        # 已登录账号不应依赖游客管理密码；若页面仍强制空密码，留给真站校准后走加密字段方案。
        pwd = await fk.first_locator(page, ("#atc_editpwd", "input[name='atc_editpwd']"), timeout=1.0)
        if pwd is not None:
            required = (
                await pwd.get_attribute("required") is not None
                or str(await pwd.get_attribute("datatype") or "").strip() not in ("", "0")
                or str(await pwd.get_attribute("ifmust") or "").strip() == "1"
            )
            visible = await pwd.is_visible()
            if required and visible and not str(await pwd.input_value() or "").strip():
                raise ContentRejectedError("列举网当前仍要求逐篇填写管理密码；需先增加加密配置，禁止写入明文 extra_config")
        return values

    async def _validate_fresh_form_fields(
        self,
        page: "Page",
        account: Account,
        title: str,
        autofill_values: dict[str, str],
        *,
        include_sensitive: bool,
    ) -> None:
        """Re-resolve exact form controls and reject stale or polluted values."""

        expected: list[tuple[str, tuple[str, ...], str]] = [
            ("标题", _TITLE, title),
            ("区域", _ZONE, fk.config(account, "zone_id", required=True)),
        ]
        street = fk.config(account, "street_id")
        if street:
            expected.append(("街道", _STREET, street))
        category_type = fk.config(account, "leibie")
        if category_type:
            expected.append(("栏目子类别", _TYPE, category_type))
        for label, selectors in _AUTOFILL.items():
            expected.append((label, selectors, str(autofill_values.get(label) or "")))
        if include_sensitive:
            sensitive = account.sensitive_config or {}
            for label, (key, selectors) in _SENSITIVE_FIELDS.items():
                expected.append((label, selectors, str(sensitive.get(key) or "")))

        for label, selectors, wanted in expected:
            control = await fk.first_locator(
                page, selectors, visible=False, timeout=2.0
            )
            if control is None:
                raise PlatformDownError(f"列举网{label}控件在提交前不可读")
            actual = str(
                await control.evaluate(
                    "el => String(el.value ?? el.textContent ?? '').trim()"
                )
                or ""
            )
            if actual != wanted.strip():
                raise PlatformDownError(f"列举网{label}回读不一致，已阻止发布")

    async def _restore_autofill(self, page: "Page", values: dict[str, str] | None) -> None:
        for label, selectors in _AUTOFILL.items():
            value = str((values or {}).get(label, "") or "").strip()
            if value:
                await fk.fill_control(page, selectors, value, label=label)

    async def _fill_sensitive_fields(self, page: "Page", account: Account) -> None:
        sensitive = account.sensitive_config or {}
        missing: list[str] = []
        try:
            for label, (key, selectors) in _SENSITIVE_FIELDS.items():
                loc = await fk.first_locator(page, selectors, timeout=2.0)
                if loc is None:
                    raise PlatformDownError(f"列举网{label}控件未找到")
                current = str(await loc.evaluate("el => (el.value || '').trim()") or "")
                value = str(sensitive.get(key, "") or "").strip()
                if not value:
                    missing.append(label)
                    continue
                if current != value:
                    await fk.fill_control(page, selectors, value, label=label)
            if missing:
                raise ContentRejectedError(
                    "列举网逐篇必填字段缺少加密配置:"
                    + "、".join(missing)
                    + "；请配置 contact_phone/business_address，禁止写入明文 extra_config"
                )
        except Exception:
            await self._clear_sensitive_fields(page)
            raise

    async def _clear_sensitive_fields(self, page: "Page") -> None:
        selectors_to_clear = list(_AUTOFILL.values()) + [
            selectors for _, selectors in _SENSITIVE_FIELDS.values()
        ]
        for selectors in selectors_to_clear:
            loc = await fk.first_locator(page, selectors, visible=False, timeout=0.5)
            if loc is None:
                continue
            try:
                await loc.evaluate(
                    """el => {
                      el.value = '';
                      el.defaultValue = '';
                      el.setAttribute('value', '');
                    }"""
                )
            except Exception:  # noqa: BLE001 敏感值清理 best-effort，不能掩盖原始发布错误
                pass

    async def check_health(self, page: "Page", account: Account) -> bool:
        try:
            await page.goto(_HOME, wait_until="commit", timeout=30000)
            try:
                await page.wait_for_load_state("domcontentloaded", timeout=15000)
            except Exception:  # noqa: BLE001
                pass
            await asyncio.sleep(1.5)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("打开列举网会员中心失败", detail=str(exc)) from exc
        # 未登录会员中心也是 HTTP 200“温馨提示”，不能沿用“body 非空即健康”的宽松兜底。
        if await fk.first_locator(page, ("a[href*='action=quit']",), timeout=5.0) is not None:
            return True
        try:
            await fk.classify_page_block(page)
        except LoginRequiredError:
            return False
        raise PlatformDownError("列举网会员中心缺少已登录退出入口")


registry.register(CODE, LiejuPublisher)
