"""Render Markdown with the portal preview's pinned browser libraries.

This is an internal, isolated renderer. It does not visit a platform page, load
remote images, or use the portal's authenticated browser context. Callers still
own image localization, platform upload, and final-submit safety checks.
"""

from __future__ import annotations

import re
from pathlib import Path
from typing import TYPE_CHECKING

from .errors import ContentRejectedError, PlatformDownError

if TYPE_CHECKING:
    from playwright.async_api import Browser, Page


_ASSETS = Path(__file__).resolve().parent / "portal_markdown_assets"
_SCRIPT_NAMES = ("marked.umd.js", "purify.min.js")
_RENDER_JS = """(args) => {
    const [source, markedBundle, purifyBundle] = args;
    // Patchright evaluates in an isolated world; script tags run in the main world.
    // Execute pinned local bundles in this same isolated world before rendering.
    (0, eval)(markedBundle);
    (0, eval)(purifyBundle);
    if (!globalThis.marked || !globalThis.DOMPurify) {
        throw new Error('portal Markdown renderer assets are unavailable');
    }
    const escapeHtml = (value) => value
        .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
    const prepared = source.replace(
        /!\\[([^\\]]*)\\]\\(inline:\\/\\/(\\d+)\\)/g,
        (_full, alt, seq) => {
            const safeAlt = escapeHtml(alt || '');
            const safeSeq = escapeHtml(seq);
            return `<div class="inline-img-pending" data-seq="${safeSeq}">`
                + '<div class="inline-img-pending__spinner"></div>'
                + `<div class="inline-img-pending__text">AI 正在生成插图${safeAlt ? ' · ' + safeAlt : ''}</div>`
                + '<div class="inline-img-pending__hint">完成后会自动替换,无需手动刷新</div>'
                + '</div>';
        },
    );
    globalThis.marked.setOptions({gfm: true, breaks: true});
    const html = globalThis.marked.parse(prepared);
    if (typeof html !== 'string') {
        throw new Error('portal Markdown renderer returned a non-string');
    }
    return globalThis.DOMPurify.sanitize(html, {ADD_ATTR: ['target']});
}"""


async def render_portal_markdown(browser: "Browser", source: str) -> str:
    """Return sanitized HTML matching ArticleDetailView's marked configuration.

    A fresh browser context and its about:blank page isolate the libraries from
    platform CSP, global variables, cookies, and service workers. Browser and
    asset errors propagate so a caller cannot silently publish unrendered text.
    """
    if not isinstance(source, str):
        raise TypeError("Markdown source must be a string")
    scripts = [(_ASSETS / name).read_text(encoding="utf-8") for name in _SCRIPT_NAMES]
    context = await browser.new_context(service_workers="block")
    try:
        await context.route("**/*", lambda route: route.abort())
        page = await context.new_page()
        if page.url != "about:blank":
            raise RuntimeError("Markdown renderer page is not isolated")
        result = await page.evaluate(_RENDER_JS, [source, *scripts])
        if not isinstance(result, str):
            raise RuntimeError("Markdown renderer returned a non-string")
        return result
    finally:
        await context.close()


async def render_publish_body_html(page: "Page", source: str) -> str:
    """Render the portal's sanitized body once before platform adaptation.

    ``inline://`` references are pending portal image cards, not uploadable
    images. Reject them before rendering so no publisher silently drops one.
    """
    reject_pending_inline_images(source)
    browser = getattr(getattr(page, "context", None), "browser", None)
    if browser is None:
        raise PlatformDownError("无法获取隔离浏览器以渲染企业端正文")
    html = await render_portal_markdown(browser, source)
    if not html.strip():
        raise ContentRejectedError("企业端正文渲染结果为空")
    return html


def reject_pending_inline_images(source: str) -> None:
    """Check original Markdown before platform-specific image removal."""
    if re.search(r"inline://\d+", source or ""):
        raise ContentRejectedError("正文仍有未完成的插图占位符")
