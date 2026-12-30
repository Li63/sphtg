"""Extract the text Zhihu should receive from an article's Markdown body.

The portal's pinned Markdown renderer defines which words are visible. This
module only reads that rendering in an isolated, network-blocked browser page;
it never operates the Zhihu editor or a publish control.
"""

from __future__ import annotations

import re
import unicodedata

from ..errors import ContentRejectedError, PlatformDownError
from ..portal_markdown import render_publish_body_html


_ZERO_WIDTH = frozenset("\u200b\u200c\u200d\u2060\ufeff")
_WHITESPACE = re.compile(r"\s+")


def normalize_zhihu_visible_text(value: str) -> str:
    """Normalize layout whitespace while preserving boundaries between words."""
    normalized = unicodedata.normalize("NFKC", value or "")
    without_zero_width = "".join(char for char in normalized if char not in _ZERO_WIDTH)
    return _WHITESPACE.sub(" ", without_zero_width).strip()


_EXTRACT_VISIBLE_TEXT = r"""(articleTitle) => {
    const normalize = value => (value || '').normalize('NFKC')
        .replace(/[\u200b\u200c\u200d\u2060\ufeff]/g, '')
        .replace(/\s+/g, ' ').trim();
    const body = document.body;
    if (!body) return null;
    // An image's alt is image metadata, while a separate caption remains text.
    for (const image of body.querySelectorAll('img,picture,svg,video,audio,canvas'))
        image.remove();
    // innerText excludes display:none, but opacity:0 may still contribute text.
    // Remove visually hidden subtrees in this disposable copy before extraction.
    for (const element of [...body.querySelectorAll('*')]) {
        if (!element.isConnected) continue;
        const style = getComputedStyle(element);
        if (element.hidden || style.display === 'none'
            || style.visibility !== 'visible' || Number(style.opacity) === 0)
            element.remove();
    }
    const walker = document.createTreeWalker(body, NodeFilter.SHOW_TEXT);
    let firstVisibleText = null;
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
        if (!normalize(node.nodeValue)) continue;
        let visible = true;
        for (let element = node.parentElement; element && element !== body;
             element = element.parentElement) {
            const style = getComputedStyle(element);
            if (element.hidden || style.display === 'none'
                || style.visibility !== 'visible'
                || Number(style.opacity) === 0) {
                visible = false;
                break;
            }
        }
        if (visible && node.parentElement?.getClientRects().length) {
            firstVisibleText = node;
            break;
        }
    }
    const leadingH1 = firstVisibleText?.parentElement?.closest('h1');
    if (leadingH1 && !leadingH1.closest('blockquote,li,td,th')
        && normalize(leadingH1.innerText) === normalize(articleTitle)) {
        leadingH1.remove();
    }
    return body.innerText;
}"""


async def render_zhihu_plain_text(page, source: str, article_title: str) -> str:
    """Return the complete visible body text, or fail before editor mutation.

    Rendering and extraction use fresh browser contexts with all requests
    aborted. Neither the source nor the resulting text is logged.
    """
    if not isinstance(source, str) or not isinstance(article_title, str):
        raise ContentRejectedError("知乎正文或标题类型无效，已停止")
    if not source.strip() or not article_title.strip():
        raise ContentRejectedError("知乎正文或标题为空，已停止")

    try:
        html = await render_publish_body_html(page, source)
    except ContentRejectedError:
        raise
    except Exception:  # noqa: BLE001 renderer details can include source URLs
        raise PlatformDownError("知乎纯文字渲染未确认，已停止") from None
    browser = getattr(getattr(page, "context", None), "browser", None)
    if browser is None:
        raise PlatformDownError("知乎纯文字渲染环境不可用，已停止")

    context = None
    try:
        context = await browser.new_context(service_workers="block")
        await context.route("**/*", lambda route: route.abort())
        isolated = await context.new_page()
        if isolated.url != "about:blank":
            raise RuntimeError("isolated page changed")
        await isolated.set_content(html, wait_until="domcontentloaded")
        if isolated.url != "about:blank":
            raise RuntimeError("isolated page navigated")
        value = await isolated.evaluate(_EXTRACT_VISIBLE_TEXT, article_title)
    except Exception:  # noqa: BLE001 browser errors can include source URLs
        raise PlatformDownError("知乎纯文字提取未确认，已停止") from None
    finally:
        if context is not None:
            try:
                await context.close()
            except Exception:  # noqa: BLE001 do not leak browser details
                pass

    if not isinstance(value, str) or not normalize_zhihu_visible_text(value):
        raise ContentRejectedError("知乎可见正文为空，已停止")
    return value.strip()
