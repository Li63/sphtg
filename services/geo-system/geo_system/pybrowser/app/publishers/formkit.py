"""表单型文章/论坛发布器的共享低层原语。

这里只封装查找控件、受控输入、上传、严格的一次性提交与结果取证；平台字段和流程仍在各自
publisher 中显式编排。提交成功必须至少命中业务响应、成功文案或 URL 跳转之一，不把“点到按钮”
当成功，避免平台改版时产生假阳性或重复发文。
"""

from __future__ import annotations

import asyncio
import json
import os
import re
from dataclasses import dataclass, field
from datetime import datetime, timezone
from html import unescape
from typing import TYPE_CHECKING, Any
from urllib.parse import quote, urlparse

from ..errors import (
    AccountBannedError,
    CaptchaError,
    ContentRejectedError,
    LoginRequiredError,
    PlatformDownError,
    RateLimitError,
    UnknownError,
)
from ..publish_protocol import (
    SUBMIT_STATE_FINAL_CONTINUATION,
    SUBMIT_STATE_FINAL_CONTINUATION_END,
)
from ..schemas import Account, Article, PublishResult
from ..intervention import same_target
from . import browserkit as bk
from . import mdrender

if TYPE_CHECKING:
    from playwright.async_api import Frame, Locator, Page, Response


_TAG_RE = re.compile(r"(?s)<[^>]+>")
_MD_IMAGE_RE = re.compile(r"!\[[^\]]*\]\([^)]+\)")
_HTML_IMAGE_RE = re.compile(r"(?is)<img\b[^>]*>")
_MD_LINK_RE = re.compile(r"\[([^\]]+)\]\((?:https?://|//)[^)]+\)")
_HTML_LINK_RE = re.compile(r"(?is)<a\b[^>]*>(.*?)</a>")
_BARE_URL_RE = re.compile(r"(?i)https?://[^\s<>'\"）)]+")
_ID_KEYS = (
    # 东方财富 GetData 外层返回 main_post_id，但公开页面使用嵌套
    # extend.ArtCode。按 key 全树优先级查找，避免先命中外层的内部 ID。
    "ArtCode",
    "artCode",
    "article_id",
    "articleId",
    "post_id",
    "postId",
    "content_id",
    "contentId",
    # 一点号文章保存/发布响应常用稿件键。
    "docid",
    "docId",
    "doc_id",
    "main_post_id",
    "id",
)


@dataclass(frozen=True)
class DetectedEditor:
    """A writable body editor plus diagnostics that are safe to persist.

    ``locator`` and its owning ``root`` are deliberately excluded from
    repr/comparison, and :meth:`safe_metadata` never reads the editor body.
    Callers can therefore log metadata without copying draft content into logs.
    """

    kind: str
    selector: str
    priority: str
    frame_scope: str
    tag_name: str
    locator: Any = field(repr=False, compare=False)
    root: "Page | Frame" = field(repr=False, compare=False)

    def safe_metadata(self) -> dict[str, str]:
        return {
            "kind": self.kind,
            "selector": self.selector,
            "priority": self.priority,
            "frame_scope": self.frame_scope,
            "tag_name": self.tag_name,
        }


# Candidate order is part of the contract: stable business hooks win over
# framework implementation details, followed by accessibility semantics, then
# the deliberately strict DOM fallback.
_EDITOR_CANDIDATE_TIERS: tuple[tuple[str, tuple[str, ...]], ...] = (
    (
        "business_attribute",
        (
            '[data-testid*="editor" i]',
            '[data-testid*="content" i]',
            '[data-testid*="article" i]',
            '[data-testid*="body" i]',
            '[data-test*="editor" i]',
            '[data-test*="content" i]',
            '[data-qa*="editor" i]',
            '[data-qa*="content" i]',
            '[data-cy*="editor" i]',
            '[data-cy*="content" i]',
            '[id*="article-editor" i]',
            '[id*="content-editor" i]',
            '[id*="article-body" i]',
            '[id*="content-body" i]',
            '[data-placeholder*="正文"]',
            '[data-placeholder*="内容"]',
        ),
    ),
    (
        "framework",
        (
            '.tiptap.ProseMirror[contenteditable="true"]',
            '.ProseMirror[contenteditable="true"]',
            '.public-DraftEditor-content[contenteditable="true"]',
            '.mce-content-body[contenteditable="true"]',
            'body#tinymce[contenteditable="true"]',
            'body.view[contenteditable="true"]',
            '.tox-edit-area [contenteditable="true"]',
            '.ql-editor[contenteditable="true"]',
            'body.cke_editable[contenteditable="true"]',
        ),
    ),
    (
        "accessible_semantics",
        (
            '[role="textbox"]',
            '[contenteditable="true"]',
            "textarea",
        ),
    ),
    (
        "dom_fallback",
        (
            '[contenteditable="true"]',
            "textarea",
        ),
    ),
)


_INSPECT_EDITOR_JS = r"""(el, options) => {
  const empty = {eligible:false, kind:'', tag_name:''};
  if (!el || el.nodeType !== Node.ELEMENT_NODE) return empty;
  const tag = String(el.tagName || '').toLowerCase();
  const style = getComputedStyle(el);
  const rect = el.getBoundingClientRect();
  const visible = !!(rect.width > 2 && rect.height > 2 &&
    style.display !== 'none' && style.visibility !== 'hidden' &&
    style.pointerEvents !== 'none' && Number(style.opacity || 1) !== 0);
  const classes = String(el.className || '');
  const disabled = !!(el.disabled || el.readOnly ||
    el.getAttribute('aria-disabled') === 'true' ||
    el.getAttribute('aria-readonly') === 'true' || el.closest('[inert]') ||
    el.closest('fieldset[disabled],[aria-disabled="true"],[aria-readonly="true"]') ||
    /(^|[-_\s])(disabled|readonly)([-_\s]|$)/i.test(classes));
  const nativeText = tag === 'textarea';
  const editable = nativeText || el.isContentEditable ||
    el.getAttribute('contenteditable') === 'true';
  if (!visible || disabled || !editable) return empty;

  // Nested editable descendants are usually toolbar labels, captions, or
  // editor internals.  Only the editable root is a safe body target.
  const parentEditable = el.parentElement && el.parentElement.closest('[contenteditable="true"]');
  if (parentEditable) return empty;

  const semantic = /(正文|内容|文章|描述|详情|富文本|编辑器|body|content|article|editor|description)/i;
  const reject = /(标题|题目|搜索|评论|回复|标签|话题|headline|title|search|comment|reply|tag)/i;
  const attrs = [
    el.id, el.getAttribute('name'), el.getAttribute('data-testid'),
    el.getAttribute('data-test'), el.getAttribute('data-qa'),
    el.getAttribute('data-cy'), el.getAttribute('data-placeholder'),
    el.getAttribute('placeholder'), el.getAttribute('aria-label')
  ].filter(Boolean).join(' ');
  const ancestor = el.closest('[data-testid],[data-test],[data-qa],[data-cy],[aria-label]');
  const ancestorAttrs = ancestor && ancestor !== el ? [
    ancestor.getAttribute('data-testid'), ancestor.getAttribute('data-test'),
    ancestor.getAttribute('data-qa'), ancestor.getAttribute('data-cy'),
    ancestor.getAttribute('aria-label')
  ].filter(Boolean).join(' ') : '';
  let labelSignal = '';
  const labelledBy = String(el.getAttribute('aria-labelledby') || '').split(/\s+/).filter(Boolean);
  for (const id of labelledBy.slice(0, 3)) {
    const label = document.getElementById(id);
    if (label) labelSignal += ' ' + String(label.innerText || label.textContent || '').slice(0, 80);
  }
  if (el.labels) {
    for (const label of [...el.labels].slice(0, 3))
      labelSignal += ' ' + String(label.innerText || label.textContent || '').slice(0, 80);
  }
  const nearbyLabel = el.closest('label') || (el.parentElement && el.parentElement.querySelector(':scope > label'));
  if (nearbyLabel && !nearbyLabel.contains(el))
    labelSignal += ' ' + String(nearbyLabel.innerText || nearbyLabel.textContent || '').slice(0, 80);

  const childFrame = !!options.child_frame || window !== window.top;
  const framework = el.matches('.tiptap.ProseMirror') ? 'tiptap' :
    el.matches('.ProseMirror') ? 'prosemirror' :
    el.matches('.public-DraftEditor-content') || !!el.closest('.DraftEditor-root') ? 'draftjs' :
    el.matches('.mce-content-body,body#tinymce') || !!el.closest('.tox-edit-area') ? 'tinymce' :
    childFrame && el.matches('body.view') ? 'ueditor' :
    el.matches('.ql-editor') ? 'quill' :
    el.matches('body.cke_editable') ? 'ckeditor' : '';
  const allSemantic = `${attrs} ${ancestorAttrs} ${labelSignal}`;
  const bodySemantic = semantic.test(allSemantic) && !reject.test(allSemantic);
  const businessSemantic = semantic.test(`${attrs} ${ancestorAttrs}`) &&
    !reject.test(`${attrs} ${ancestorAttrs}`);
  const ariaSemantic = semantic.test(`${attrs} ${labelSignal}`) &&
    !reject.test(`${attrs} ${labelSignal}`);
  const largeEnough = rect.width >= 240 && rect.height >= 80;
  // Some dedicated article editors start as a single short empty line.  A
  // compact candidate still needs a body/editor class and all safety gates.
  const compactEnough = rect.width >= 100 && rect.height >= 8;
  const compactBodyClass = semantic.test(classes) && !reject.test(classes);
  const viewportArea = Math.max(1, innerWidth * innerHeight);
  const pageWide = rect.width * rect.height >= viewportArea * 0.92;
  const childFrameBody = childFrame && tag === 'body';

  let eligible = false;
  if (options.tier === 'dedicated') eligible = largeEnough &&
    !reject.test(allSemantic) && (tag !== 'body' || childFrameBody);
  else if (options.tier === 'dedicated_compact') eligible = compactEnough &&
    compactBodyClass && !reject.test(allSemantic) &&
    (tag !== 'body' || childFrameBody);
  else if (options.tier === 'business_attribute') eligible = businessSemantic && largeEnough;
  else if (options.tier === 'framework') eligible = !!framework && bodySemantic &&
    rect.width >= 160 && rect.height >= 60;
  else if (options.tier === 'accessible_semantics') eligible = ariaSemantic && largeEnough;
  else eligible = bodySemantic && largeEnough && !pageWide && tag !== 'body';
  if (childFrameBody && (framework || bodySemantic))
    eligible = largeEnough && !reject.test(allSemantic);
  if (tag === 'body' && !childFrameBody && framework !== 'tinymce') eligible = false;

  return {
    eligible,
    kind: framework || (childFrameBody ? 'iframe_contenteditable' :
      nativeText ? 'textarea' : 'contenteditable'),
    tag_name: tag
  };
}"""


_EDITOR_MARKER_RE = re.compile(r"^data-geo-[a-z0-9]+(?:-[a-z0-9]+)*$")
_SET_EDITOR_MARKER_JS = "(el, attribute) => el.setAttribute(attribute, '1')"
_CLEAR_EDITOR_MARKER_JS = (
    "(elements, attribute) => elements.forEach(el => el.removeAttribute(attribute))"
)


def config(account: Account, key: str, *, required: bool = False, default: str = "") -> str:
    value = str((account.extra_config or {}).get(key, default) or "").strip()
    if required and not value:
        raise ContentRejectedError(f"账号发布参数缺失:{key}")
    return value


def split_tags(value: str, *, limit: int = 5) -> list[str]:
    out: list[str] = []
    seen: set[str] = set()
    for part in re.split(r"[,，;；\n]+", value or ""):
        tag = part.strip().lstrip("#")
        if not tag or tag in seen:
            continue
        seen.add(tag)
        out.append(tag)
        if len(out) >= limit:
            break
    return out


def without_external_links(markdown: str) -> str:
    """东方财富正文禁外链：保留锚文本，移除 Markdown/HTML 外链地址。"""
    text = _MD_LINK_RE.sub(r"\1", markdown or "")
    text = _HTML_LINK_RE.sub(r"\1", text)
    return _BARE_URL_RE.sub("", text)


def without_images(markdown: str) -> str:
    """正文图片由本地文件上传控件处理，先移除 Markdown/HTML 远程图片占位。"""
    text = _MD_IMAGE_RE.sub("", markdown or "")
    return _HTML_IMAGE_RE.sub("", text)


def markdown_plain(markdown: str) -> str:
    html = mdrender.render_markdown_to_html(markdown or "")
    text = _TAG_RE.sub("\n", html)
    text = unescape(text)
    text = re.sub(r"[ \t]+", " ", text)
    text = re.sub(r"\n{3,}", "\n\n", text)
    return text.strip()


def local_image_paths(article: Article, *, limit: int, include_cover: bool = True) -> list[str]:
    paths: list[str] = []
    if include_cover and article.cover_local_path:
        paths.append(article.cover_local_path)
    paths.extend((article.inline_images or {}).values())
    out: list[str] = []
    seen: set[str] = set()
    for path in paths:
        path = str(path or "")
        if not path or path in seen or not os.path.isfile(path):
            continue
        seen.add(path)
        out.append(path)
        if len(out) >= limit:
            break
    return out


def _is_browser_error_frame(frame: "Frame") -> bool:
    url = str(getattr(frame, "url", "") or "").strip().lower()
    return url.startswith("chrome-error://")


async def _frames(page: "Page") -> list["Frame"]:
    # page.frames 已含 main_frame；复制一份避免遍历期间 iframe 改动。
    # 跳过加载失败的浏览器内置错误子帧（如 chrome-error://chromewebdata），
    # 避免无关失败子帧阻断主文档编辑器探测或标记唯一性校验。
    frames = list(page.frames)
    if len(frames) <= 1:
        return frames
    return [frames[0], *(f for f in frames[1:] if not _is_browser_error_frame(f))]


async def detect_body_editor(
    page: "Page", *, timeout: float = 8.0
) -> DetectedEditor | None:
    """Find a body editor without reading or mutating its draft content.

    Detection is fail-closed.  A candidate must be visible, genuinely
    writable, enabled, large enough for article content, and carry either a
    known editor-framework marker or explicit body/content semantics.  A bare
    page-wide ``contenteditable`` therefore cannot be mistaken for the body.
    """

    loop = asyncio.get_event_loop()
    deadline = loop.time() + max(0.0, timeout)
    while True:
        frames = await _frames(page)
        for priority, selectors in _EDITOR_CANDIDATE_TIERS:
            for selector in selectors:
                eligible: list[tuple[Locator, Page | Frame, int, str, str]] = []
                for frame_index, frame in enumerate(frames):
                    try:
                        candidates = frame.locator(selector)
                        count = min(await candidates.count(), 40)
                    except Exception:  # noqa: BLE001 frame 正在导航/销毁
                        continue
                    for index in range(count):
                        loc = candidates.nth(index)
                        try:
                            if not await loc.is_visible():
                                continue
                            result = await loc.evaluate(
                                _INSPECT_EDITOR_JS,
                                {
                                    "tier": priority,
                                    "child_frame": frame_index > 0,
                                },
                            )
                        except Exception:  # noqa: BLE001 候选在探测期间卸载
                            continue
                        if not isinstance(result, dict) or not result.get("eligible"):
                            continue
                        kind = str(result.get("kind") or "")
                        tag_name = str(result.get("tag_name") or "")
                        if not kind or tag_name not in {
                            "body",
                            "div",
                            "section",
                            "article",
                            "main",
                            "textarea",
                        }:
                            continue
                        eligible.append(
                            (
                                loc,
                                page if frame_index == 0 else frame,
                                frame_index,
                                kind,
                                tag_name,
                            )
                        )
                # A broad selector matching more than one plausible editor is
                # not enough evidence to distinguish body from title/comment.
                # Continue to a narrower tier/selector instead of choosing by
                # DOM order.
                if len(eligible) == 1:
                    loc, root, frame_index, kind, tag_name = eligible[0]
                    return DetectedEditor(
                        kind=kind,
                        selector=selector,
                        priority=priority,
                        frame_scope="iframe" if frame_index > 0 else "main",
                        tag_name=tag_name,
                        locator=loc,
                        root=root,
                    )
        if loop.time() >= deadline:
            return None
        await asyncio.sleep(0.25)


def _validate_editor_marker(marker: str) -> str:
    if not isinstance(marker, str) or not _EDITOR_MARKER_RE.fullmatch(marker):
        raise ValueError("editor marker must be a data-geo-* attribute")
    return marker


async def _replace_editor_marker(
    page: "Page", locator: "Locator", marker: str
) -> bool:
    """Replace a marker across all frames and prove the result is unique."""

    marker_selector = f'[{marker}="1"]'
    frames = await _frames(page)
    try:
        for frame in frames:
            await frame.locator(marker_selector).evaluate_all(
                _CLEAR_EDITOR_MARKER_JS, marker
            )
        await locator.evaluate(_SET_EDITOR_MARKER_JS, marker)
        marked_count = 0
        for frame in await _frames(page):
            marked_count += await frame.locator(marker_selector).count()
    except Exception:  # noqa: BLE001 marker replacement must fail closed
        return False
    return marked_count == 1


async def _inspect_editor_candidate(
    locator: "Locator", *, child_frame: bool, compact: bool = False
) -> dict[str, Any] | None:
    try:
        result = await locator.evaluate(
            _INSPECT_EDITOR_JS,
            {"tier": "dedicated_compact" if compact else "dedicated", "child_frame": child_frame},
        )
    except Exception:  # noqa: BLE001 候选在探测期间卸载
        return None
    if not isinstance(result, dict) or not result.get("eligible"):
        return None
    if str(result.get("tag_name") or "") not in {
        "body",
        "div",
        "section",
        "article",
        "main",
        "textarea",
    }:
        return None
    return result


async def _dedicated_body_editor(
    page: "Page",
    selectors: tuple[str, ...] | list[str],
    *,
    timeout: float,
    compact_selectors: frozenset[str] = frozenset(),
) -> tuple["Locator", "Page | Frame", int, dict[str, Any]] | None:
    """Return the first safe body candidate, not merely the first DOM match."""

    loop = asyncio.get_event_loop()
    deadline = loop.time() + max(0.0, timeout)
    while True:
        frames = await _frames(page)
        for selector in selectors:
            compact = selector in compact_selectors
            raw_count = 0
            probe_failed = False
            eligible: list[tuple[Locator, Page | Frame, int, dict[str, Any]]] = []
            for frame_index, frame in enumerate(frames):
                try:
                    candidates = frame.locator(selector)
                    count = min(await candidates.count(), 40)
                    raw_count += count
                except Exception:  # noqa: BLE001 frame is navigating/detached
                    probe_failed = True
                    continue
                for index in range(count):
                    locator = candidates.nth(index)
                    try:
                        if not await locator.is_visible():
                            continue
                        disabled = await locator.evaluate(
                            """el => !!(el.disabled || el.readOnly ||
                              el.getAttribute('aria-disabled') === 'true' ||
                              el.getAttribute('aria-readonly') === 'true' ||
                              el.closest('[inert],fieldset[disabled],[aria-disabled="true"],[aria-readonly="true"]'))"""
                        )
                        writable = await locator.evaluate(
                            """el => el instanceof HTMLTextAreaElement ||
                              el.isContentEditable || el.getAttribute('contenteditable') === 'true' ||
                              el.getAttribute('role') === 'textbox'"""
                        )
                    except Exception:  # noqa: BLE001 candidate disappeared
                        continue
                    if disabled or not writable:
                        continue
                    inspected = await _inspect_editor_candidate(
                        locator, child_frame=frame_index > 0, compact=compact
                    )
                    if inspected is not None:
                        root: Page | Frame = page if frame_index == 0 else frame
                        eligible.append((locator, root, frame_index, inspected))
            # Platform selectors retain precedence, but a selector resolving
            # to multiple writable editors is ambiguous and must never pick
            # the first DOM node as the article body.
            # Compact opt-in requires one raw match across frames: a hidden
            # second editor could otherwise make a short control ambiguous.
            if len(eligible) == 1 and (
                not compact or (raw_count == 1 and not probe_failed)
            ):
                return eligible[0]
        if loop.time() >= deadline:
            return None
        await asyncio.sleep(0.25)


async def resolve_body_editor(
    page: "Page",
    dedicated_selectors: tuple[str, ...] | list[str],
    *,
    timeout: float = 8.0,
    marker: str,
    compact_dedicated_selectors: tuple[str, ...] = (),
) -> DetectedEditor | None:
    """Resolve and mark one safe body editor without reading its contents.

    Platform-specific selectors retain precedence, but still have to resolve to
    a visible, writable, body-sized non-title control.  The generic detector is
    consulted only after that path fails.  ``marker`` is an attribute name,
    never executable selector/JavaScript input.
    """

    marker = _validate_editor_marker(marker)
    marker_selector = f'[{marker}="1"]'
    compact = frozenset(compact_dedicated_selectors)
    if not compact.issubset(set(dedicated_selectors)):
        raise ValueError("compact selectors must be dedicated selectors")
    if compact:
        resolved_dedicated = await _dedicated_body_editor(
            page, dedicated_selectors, timeout=timeout, compact_selectors=compact
        )
    else:
        resolved_dedicated = await _dedicated_body_editor(
            page, dedicated_selectors, timeout=timeout
        )
    if resolved_dedicated is not None:
        dedicated, root, _frame_index, inspected = resolved_dedicated
        if await _replace_editor_marker(page, dedicated, marker):
            frame_scope = "main" if same_target(root, page) else "iframe"
            return DetectedEditor(
                kind=str(inspected.get("kind") or "contenteditable"),
                selector=marker_selector,
                priority="dedicated",
                frame_scope=frame_scope,
                tag_name=str(inspected.get("tag_name") or ""),
                locator=dedicated,
                root=root,
            )

    detected = await detect_body_editor(page, timeout=timeout)
    if detected is None:
        return None
    if not await _replace_editor_marker(page, detected.locator, marker):
        return None
    return DetectedEditor(
        kind=detected.kind,
        selector=marker_selector,
        priority=detected.priority,
        frame_scope=detected.frame_scope,
        tag_name=detected.tag_name,
        locator=detected.locator,
        root=detected.root,
    )


async def first_locator(
    page: "Page",
    selectors: tuple[str, ...] | list[str],
    *,
    visible: bool = True,
    writable: bool = False,
    timeout: float = 20.0,
    with_root: bool = False,
) -> "Locator | tuple[Locator, Page | Frame, int] | None":
    loop = asyncio.get_event_loop()
    deadline = loop.time() + timeout
    while True:
        for frame_index, frame in enumerate(await _frames(page)):
            for selector in selectors:
                try:
                    loc = frame.locator(selector).first
                    if await loc.count() == 0:
                        continue
                    if visible and not await loc.is_visible():
                        continue
                    disabled = await loc.evaluate(
                        """el => !!(el.disabled || el.readOnly ||
                          el.getAttribute('aria-disabled') === 'true' ||
                          /(^|\\s)disabled(\\s|$)/.test(String(el.className || '')))"""
                    )
                    if disabled:
                        continue
                    if writable:
                        can_write = await loc.evaluate(
                            """el => el instanceof HTMLInputElement ||
                              el instanceof HTMLTextAreaElement ||
                              el.isContentEditable || el.getAttribute('role') === 'textbox'"""
                        )
                        if not can_write:
                            continue
                    if with_root:
                        root = page if frame_index == 0 else frame
                        return loc, root, frame_index
                    return loc
                except Exception:  # noqa: BLE001 frame 正在导航/销毁，下一轮重试
                    continue
        if loop.time() >= deadline:
            return None
        await asyncio.sleep(0.35)


async def fill_control(
    page: "Page", selectors: tuple[str, ...] | list[str], value: str, *, label: str, timeout: float = 20.0
) -> None:
    loc = await first_locator(page, selectors, writable=True, timeout=timeout)
    if loc is None:
        raise PlatformDownError(f"{label}控件未找到")
    try:
        await loc.evaluate(
            """(el, value) => {
              el.scrollIntoView({block:'center'}); el.focus();
              if (el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) {
                const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
                const setter = Object.getOwnPropertyDescriptor(proto, 'value')?.set;
                if (setter) setter.call(el, value); else el.value = value;
              } else {
                try { document.execCommand('selectAll', false, null); document.execCommand('delete', false, null); } catch(e) {}
                try { document.execCommand('insertText', false, value); } catch(e) { el.textContent = value; }
                if (!(el.innerText || el.textContent || '').trim()) el.textContent = value;
              }
              for (const type of ['beforeinput','input','change','blur']) el.dispatchEvent(new Event(type,{bubbles:true}));
            }""",
            value,
        )
        got = await loc.evaluate("el => (el.value ?? el.innerText ?? el.textContent ?? '').trim()")
    except Exception as exc:  # noqa: BLE001
        raise PlatformDownError(f"填写{label}失败", detail=str(exc)) from exc
    want = bk.normalize_visible_text(value)
    actual = bk.normalize_visible_text(str(got or ""))
    if want and actual != want:
        raise PlatformDownError(f"{label}填写后回读不一致")


async def fill_rich_html(
    page: "Page", selectors: tuple[str, ...] | list[str], html: str, *, label: str = "正文"
) -> None:
    loc = await first_locator(page, selectors, writable=True, timeout=25.0)
    if loc is None:
        raise PlatformDownError(f"{label}编辑器未找到")
    try:
        await loc.evaluate(
            """(el, html) => {
              el.scrollIntoView({block:'center'}); el.focus();
              try { document.execCommand('selectAll', false, null); document.execCommand('delete', false, null); } catch(e) {}
              let inserted = false;
              try { inserted = document.execCommand('insertHTML', false, html); } catch(e) {}
              if (!inserted || !(el.innerText || el.textContent || '').trim()) el.innerHTML = html;
              for (const type of ['beforeinput','input','change','blur']) el.dispatchEvent(new Event(type,{bubbles:true}));
            }""",
            html,
        )
        actual = int(await loc.evaluate("el => ((el.innerText || el.textContent || '').replace(/\\s+/g,'')).length") or 0)
    except Exception as exc:  # noqa: BLE001
        raise PlatformDownError(f"填写{label}失败", detail=str(exc)) from exc
    want = mdrender.visible_rune_len(html)
    if want and actual < max(1, want // 3):
        raise PlatformDownError(f"{label}填写后回读过短(实得 {actual} 字)")


async def upload_files(
    page: "Page", selectors: tuple[str, ...] | list[str], paths: list[str], *, label: str, required: bool = False
) -> bool:
    if not paths:
        if required:
            raise ContentRejectedError(f"{label}缺少可上传图片")
        return False
    loc = await first_locator(page, selectors, visible=False, timeout=8.0)
    if loc is None:
        if required:
            raise PlatformDownError(f"{label}上传控件未找到")
        return False
    try:
        multiple = await loc.get_attribute("multiple") is not None
        await loc.set_input_files(paths if multiple else paths[:1])
        return True
    except Exception as exc:  # noqa: BLE001
        if required:
            raise PlatformDownError(f"上传{label}失败", detail=str(exc)) from exc
        return False


async def click_text(page: "Page", texts: tuple[str, ...] | list[str], *, timeout: float = 8.0) -> bool:
    for text in texts:
        exact = re.compile(r"^\s*" + re.escape(text) + r"\s*$")
        for frame in await _frames(page):
            for selector in ("button", "[role=button]", "label", "a", "span", "div"):
                try:
                    loc = frame.locator(selector).filter(has_text=exact).first
                    if await loc.count() and await loc.is_visible() and await loc.is_enabled():
                        await loc.scroll_into_view_if_needed(timeout=timeout * 1000)
                        await loc.click(timeout=timeout * 1000)
                        return True
                except Exception:  # noqa: BLE001
                    continue
    return False


async def unique_action_by_text(
    page: "Page", texts: tuple[str, ...] | list[str]
) -> "Locator | None":
    """Resolve one semantic final-action control without clicking it."""
    matches: list["Locator"] = []
    selector = "button,[role=button],a,input[type=submit],input[type=button]"
    for text in texts:
        exact = re.compile(r"^\s*" + re.escape(text) + r"\s*$")
        for frame in await _frames(page):
            loc = frame.locator(selector).filter(has_text=exact)
            try:
                count = await loc.count()
            except Exception:  # noqa: BLE001
                continue
            for index in range(count):
                candidate = loc.nth(index)
                try:
                    if await candidate.is_visible() and await candidate.is_enabled():
                        matches.append(candidate)
                except Exception:  # noqa: BLE001
                    continue
    return matches[0] if len(matches) == 1 else None


async def choose_value(
    page: "Page",
    selectors: tuple[str, ...] | list[str],
    value: str,
    *,
    label: str,
    option_texts: tuple[str, ...] | list[str] = (),
) -> None:
    loc = await first_locator(page, selectors, timeout=5.0)
    if loc is not None:
        try:
            await loc.select_option(value=value)
            return
        except Exception:  # noqa: BLE001 自定义 select 继续走点击文案
            try:
                await loc.click()
            except Exception:  # noqa: BLE001
                pass
    if await click_text(page, list(option_texts) or [value]):
        return
    raise PlatformDownError(f"{label}选项未找到:{value}")


async def has_submit(page: "Page", texts: tuple[str, ...] | list[str]) -> bool:
    for text in texts:
        exact = re.compile(r"^\s*" + re.escape(text) + r"\s*$")
        for frame in await _frames(page):
            try:
                loc = frame.locator(
                    "button,[role=button],a,div[class*=btn],div[class*=button]"
                ).filter(has_text=exact).first
                if await loc.count() and await loc.is_visible():
                    tag = (await loc.evaluate("el => el.tagName.toLowerCase()")) or ""
                    if tag in ("button", "input", "select", "textarea"):
                        if await loc.is_enabled():
                            return True
                    else:
                        disabled = await loc.evaluate(
                            "el => el.getAttribute('aria-disabled') === 'true' || /(^|\\s)disabled(\\s|$)/.test(el.className || '')"
                        )
                        if not disabled:
                            return True
            except Exception:  # noqa: BLE001
                continue
    return False


async def classify_page_block(page: "Page") -> None:
    try:
        text = (await page.locator("body").inner_text(timeout=3000))[:12000]
    except Exception:  # noqa: BLE001
        text = ""
    url = (page.url or "").lower()
    if any(x in url for x in ("/login", "signin", "passport")) or re.search(
        r"请先登录|亲[，,]?请登录|登录后.*操作|重新登录", text
    ):
        raise LoginRequiredError("登录态已失效")
    if re.search(r"验证码|人机验证|安全验证|滑块|captcha", text, re.I):
        raise CaptchaError("平台要求完成人机验证")
    if re.search(r"账号.{0,8}(封禁|封停|冻结)|禁止发文|无发文权限", text):
        raise AccountBannedError("账号被限制发文")
    if re.search(r"发布频繁|操作频繁|今日.*上限|稍后再试", text):
        raise RateLimitError("平台限流或达到当日上限")


async def check_health_url(
    page: "Page", url: str, *, healthy_selectors: tuple[str, ...] | list[str] = ()
) -> bool:
    try:
        response = await page.goto(url, wait_until="commit", timeout=30000)
        try:
            await page.wait_for_load_state("domcontentloaded", timeout=15000)
        except Exception:  # noqa: BLE001
            pass
        await asyncio.sleep(2)
    except Exception as exc:  # noqa: BLE001
        raise PlatformDownError("打开平台后台失败", detail=str(exc)) from exc
    if response is not None and response.status >= 400:
        raise PlatformDownError("平台后台或代理出口暂不可用", detail=f"status={response.status}")
    try:
        await classify_page_block(page)
    except LoginRequiredError:
        return False
    if healthy_selectors:
        # An arbitrary non-empty public shell is not authentication evidence.
        # Callers that declare account-shell selectors must match one of them;
        # otherwise health remains unknown/unhealthy and cannot consume tasks.
        if await first_locator(page, healthy_selectors, timeout=5.0) is not None:
            return True
        raise PlatformDownError("平台后台缺少已登录账号标记")
    raise PlatformDownError("平台未配置已登录账号标记")


def _json_success_and_id(body: str) -> tuple[bool | None, str]:
    if not body:
        return None, ""
    try:
        data: Any = json.loads(body)
    except Exception:  # noqa: BLE001
        return None, ""
    status: bool | None = None
    if isinstance(data, dict):
        explicit_success = False
        explicit_failure = False
        for key in ("success", "ok", "RRquestSuccess"):
            if key in data and isinstance(data[key], bool):
                explicit_success |= data[key]
                explicit_failure |= not data[key]
        for key in ("code", "errno", "error_code", "RCode"):
            if key not in data:
                continue
            value = data[key]
            if value in (0, "0", 200, "200", "success", "ok"):
                explicit_success = True
            elif value not in (None, ""):
                explicit_failure = True
        state = str(data.get("status", "") or "").lower()
        if state in ("success", "ok", "pending", "audit", "auditing", "review", "reviewing", "submitted"):
            explicit_success = True
        elif state in ("failed", "error", "rejected", "denied"):
            explicit_failure = True
        # A rejected business response may still carry an HTTP-style 200 code,
        # review state or an existing article ID. Never let later fields turn
        # an explicit rejection into acceptance of this final submission.
        status = False if explicit_failure else (True if explicit_success else None)

        def decode_nested(obj: Any) -> Any:
            if not isinstance(obj, str) or not obj.lstrip().startswith(("{", "[")):
                return obj
            try:
                return json.loads(obj)
            except Exception:  # noqa: BLE001
                return obj

        def find_key(obj: Any, wanted: str, depth: int = 0) -> str:
            if depth > 6:
                return ""
            obj = decode_nested(obj)
            if isinstance(obj, dict):
                value = obj.get(wanted)
                if isinstance(value, (str, int)) and str(value).strip() not in ("", "0"):
                    return str(value)
                for value in obj.values():
                    found = find_key(value, wanted, depth + 1)
                    if found:
                        return found
            elif isinstance(obj, list):
                for value in obj:
                    found = find_key(value, wanted, depth + 1)
                    if found:
                        return found
            return ""

        for key in _ID_KEYS:
            found = find_key(data, key)
            if found:
                return status, found
        return status, ""
    return status, ""


def _id_from_url(url: str) -> str:
    path = urlparse(url or "").path
    candidates = re.findall(r"(?:article|post|content|detail|news|id)[/_-]([A-Za-z0-9_-]{4,})", path, re.I)
    if candidates:
        return candidates[-1]
    tail = path.rstrip("/").rsplit("/", 1)[-1]
    return tail if re.fullmatch(r"[A-Za-z0-9_-]{5,}", tail or "") else ""


async def submit_once(
    page: "Page",
    *,
    submit_texts: tuple[str, ...],
    submit_selectors: tuple[str, ...] = (),
    confirm_texts: tuple[str, ...] = ("确认发布", "确定发布"),
    api_hints: tuple[str, ...] = (),
    success_texts: tuple[str, ...] = ("发布成功", "提交成功", "投稿成功", "已提交审核"),
    success_url_parts: tuple[str, ...] = (),
    post_url_template: str = "",
    timeout: float = 45.0,
    on_step: Any = None,
    request_guard_hints: tuple[str, ...] = (),
    request_guard_matcher: Any = None,
    on_submit_request: Any = None,
    before_final_click: Any = None,
    after_final_click: Any = None,
) -> PublishResult:
    before_url = page.url or ""
    captured: list[tuple[int, str, str]] = []
    tasks: set[asyncio.Task] = set()
    submit_requests: list[Any] = []
    submit_click_armed = False

    def on_request(request: Any) -> None:
        if not submit_click_armed:
            return
        try:
            method = str(request.method or "").upper()
            url = str(request.url or "").lower()
            if method not in ("POST", "PUT", "PATCH") or not any(
                hint.lower() in url for hint in request_guard_hints
            ):
                return
            if request_guard_matcher is not None and not request_guard_matcher(request):
                return
            submit_requests.append(request)
            if on_submit_request is not None:
                on_submit_request(request)
        except Exception:  # noqa: BLE001 a missing signal must not authorize another click
            return

    async def capture(resp: "Response") -> None:
        try:
            body = await asyncio.wait_for(resp.text(), 5.0)
        except Exception:  # noqa: BLE001
            body = ""
        captured.append((resp.status, resp.url or "", body))

    def on_response(resp: "Response") -> None:
        try:
            if request_guard_hints and not any(
                resp.request is request for request in submit_requests
            ):
                return
            method = (resp.request.method or "").upper()
            url = (resp.url or "").lower()
            if method not in ("POST", "PUT", "PATCH"):
                return
            if api_hints and not any(h.lower() in url for h in api_hints):
                return
            task = asyncio.ensure_future(capture(resp))
            tasks.add(task)
            task.add_done_callback(tasks.discard)
        except Exception:  # noqa: BLE001
            return

    page.on("response", on_response)
    if request_guard_hints:
        page.on("request", on_request)
    try:
        if submit_selectors:
            # 已校准的平台提交控件必须精确点击且只尝试一次。点击超时时
            # 浏览器可能已经派发了 click，因此不能再回落到文案搜索，避免重复发文。
            submit = await first_locator(page, submit_selectors, timeout=8.0)
            if submit is None:
                raise PlatformDownError("最终发布按钮未找到")
            try:
                await submit.scroll_into_view_if_needed(timeout=8000)
                if before_final_click is not None:
                    before_final_click(page)
                submit_click_armed = True
                await submit.click(timeout=8000)
                if after_final_click is not None:
                    after_final_click(page)
            except Exception as exc:  # noqa: BLE001
                raise UnknownError("最终发布点击结果不确定，禁止再次点击") from exc
        else:
            submit = await unique_action_by_text(page, submit_texts)
            if submit is None:
                raise PlatformDownError("最终发布按钮未找到或不唯一")
            try:
                await submit.scroll_into_view_if_needed(timeout=8000)
                if before_final_click is not None:
                    before_final_click(page)
                submit_click_armed = True
                await submit.click(timeout=8000)
                if after_final_click is not None:
                    after_final_click(page)
            except Exception as exc:  # noqa: BLE001
                raise UnknownError("最终发布点击结果不确定，禁止再次点击") from exc
        confirmed = False
        loop = asyncio.get_event_loop()
        deadline = loop.time() + timeout
        while loop.time() < deadline:
            await asyncio.sleep(0.5)
            for status_code, response_url, body in list(captured):
                ok, post_id = _json_success_and_id(body)
                if status_code >= 500:
                    raise UnknownError(f"发布接口返回 HTTP {status_code}，结果不确定")
                if ok is False or status_code >= 400:
                    raise ContentRejectedError("平台拒绝发布:" + (body[:180] or f"HTTP {status_code}"))
                if ok is True:
                    final_url = page.url if page.url != before_url else ""
                    public_url = ""
                    if post_url_template and post_id:
                        public_url = post_url_template.format(post_id=quote(post_id, safe=""))
                    return PublishResult(
                        url=public_url or final_url,
                        preview_url=public_url or final_url,
                        platform_post_id=post_id or _id_from_url(final_url or response_url) or "accepted",
                        published_at=datetime.now(timezone.utc).isoformat(),
                    )
            # A final-submit request may already be in flight while the old
            # confirmation control remains visible. Never click it again.
            if not confirmed and not submit_requests and confirm_texts:
                confirm = await unique_action_by_text(page, confirm_texts)
                if confirm is not None:
                    if submit_requests:
                        continue
                    if on_step is None:
                        raise UnknownError("最终确认检查点不可用，禁止点击确认")
                    await on_step("确认最终发布", SUBMIT_STATE_FINAL_CONTINUATION)
                    if submit_requests:
                        continue
                    try:
                        await confirm.scroll_into_view_if_needed(timeout=2000)
                        if submit_requests:
                            continue
                        if before_final_click is not None:
                            before_final_click(page)
                        await confirm.click(timeout=2000)
                        if after_final_click is not None:
                            after_final_click(page)
                    except Exception as exc:  # noqa: BLE001
                        raise UnknownError("最终确认点击结果不确定，禁止再次点击") from exc
                    confirmed = True
                    await on_step("最终确认已尝试", SUBMIT_STATE_FINAL_CONTINUATION_END)
            current_url = page.url or ""
            if current_url != before_url and (
                not success_url_parts or any(part in current_url for part in success_url_parts)
            ):
                return PublishResult(
                    url=current_url,
                    preview_url=current_url,
                    platform_post_id=_id_from_url(current_url) or "accepted",
                    published_at=datetime.now(timezone.utc).isoformat(),
                )
            try:
                body_text = (await page.locator("body").inner_text(timeout=1500))[-8000:]
            except Exception:  # noqa: BLE001
                body_text = ""
            if any(text in body_text for text in success_texts):
                return PublishResult(
                    url=current_url if current_url != before_url else "",
                    preview_url=current_url,
                    platform_post_id=_id_from_url(current_url) or "accepted",
                    published_at=datetime.now(timezone.utc).isoformat(),
                )
            await classify_page_block(page)
        raise UnknownError("发布后未取得平台接受稿件的明确证据，结果保持 unknown")
    finally:
        try:
            page.remove_listener("response", on_response)
        except Exception:  # noqa: BLE001
            pass
        if request_guard_hints:
            try:
                page.remove_listener("request", on_request)
            except Exception:  # noqa: BLE001
                pass
