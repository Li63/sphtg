"""Read-only, bounded shape probe for the observed Baijiahao editor.

This probe cannot authorize a rule version or perform an editor write. It
returns no page text, account data, image URL, or raw exception.
"""

from __future__ import annotations

import asyncio
from typing import Any


_SHAPE_JS = r"""expected => {
  const cap = value => Math.max(0, Math.min(40, value));
  const visible = el => {
    const style = getComputedStyle(el);
    return style.visibility !== 'hidden' && style.display !== 'none' &&
      el.getClientRects().length > 0;
  };
  const text = el => {
    const value = ('value' in el && typeof el.value === 'string')
      ? el.value : (el.innerText || '');
    return value.replace(/\r\n?/g, '\n');
  };
  const title = Array.from(document.querySelectorAll(
    '[data-testid="news-title-input"] [contenteditable="true"]'));
  const cover = Array.from(document.querySelectorAll('#bjhNewsCover'));
  const publish = Array.from(document.querySelectorAll('button[data-testid="publish-btn"]'));
  const expectedTitle = typeof expected.title === 'string'
    ? expected.title.replace(/\r\n?/g, '\n') : null;
  const exact = (nodes, value) => value === null ? 'not_provided' :
    nodes.length !== 1 || !visible(nodes[0]) || !nodes[0].isContentEditable
      ? 'unconfirmed' : text(nodes[0]) === value ? 'match' : 'mismatch';
  const coverImages = cover.length === 1 && visible(cover[0])
    ? Array.from(cover[0].querySelectorAll('img')).filter(el =>
        visible(el) && el.complete && el.naturalWidth > 0).length : 0;
  return {
    route: location.pathname === '/builder/rc/edit' &&
      new URLSearchParams(location.search).get('type') === 'news' ? 'editor' : 'other',
    title_count: cap(title.length),
    title_match: exact(title, expectedTitle),
    body_count: 0,
    body_match: 'unconfirmed',
    body_image_count: 0,
    legacy_frame_count: cap(document.querySelectorAll('iframe#ueditor_0').length),
    cover_count: cap(cover.length),
    cover_loaded_image_count: cap(coverImages),
    publish_count: cap(publish.length),
    publish_actionable_count: cap(publish.filter(el =>
      visible(el) && (el.innerText || '').trim() === '发布' &&
      !el.disabled && el.getAttribute('aria-disabled') !== 'true').length),
  };
}"""

_BODY_SHAPE_JS = r"""(el, expected) => {
  // UEditor appends empty visual paragraphs; innerText adds line feeds that
  // were never dispatched. textContent preserves the actual text node stream.
  const text = (el.textContent || '').replace(/\r\n?/g, '\n');
  const normalized = typeof expected === 'string'
    ? expected.replace(/\r\n?/g, '\n') : null;
  return {
    match: normalized === null ? 'not_provided' :
      text === normalized ? 'match' : 'mismatch',
    image_count: Math.max(0, Math.min(40, el.querySelectorAll('img').length)),
  };
}"""

_MATCH = frozenset({"not_provided", "unconfirmed", "match", "mismatch"})
_COUNT_KEYS = (
    "title_count", "body_count", "body_image_count", "legacy_frame_count",
    "cover_count", "cover_loaded_image_count", "publish_count",
    "publish_actionable_count",
)


async def probe_baijiahao_fe_page(
    page: Any, *, expected_title: str | None = None, expected_body: str | None = None
) -> dict[str, str | int]:
    """Inspect only current-page structure and exact text equality.

    An absent result remains unavailable; callers must not infer a publishable
    editor from a successful probe or treat visual evidence as DOM proof.
    """
    unavailable: dict[str, str | int] = {
        "route": "unavailable", "title_match": "unconfirmed",
        "body_match": "unconfirmed", **{key: 0 for key in _COUNT_KEYS},
    }
    try:
        result = await asyncio.wait_for(
            page.evaluate(_SHAPE_JS, {"title": expected_title}),
            timeout=3.0,
        )
    except Exception:  # noqa: BLE001 no raw page exception in diagnostics
        return unavailable
    if not isinstance(result, dict) or set(result) != set(unavailable):
        return unavailable
    if result.get("route") not in {"editor", "other"}:
        return unavailable
    if result.get("title_match") not in _MATCH or result.get("body_match") not in _MATCH:
        return unavailable
    if any(type(result.get(key)) is not int or not 0 <= result[key] <= 40 for key in _COUNT_KEYS):
        return unavailable
    if result["legacy_frame_count"] == 1:
        try:
            body = page.frame_locator("iframe#ueditor_0").locator(
                "body.view[contenteditable='true']"
            )
            result["body_count"] = min(40, await asyncio.wait_for(body.count(), timeout=3.0))
            if (result["body_count"] == 1
                    and await asyncio.wait_for(page.locator("iframe#ueditor_0").is_visible(), timeout=3.0)
                    and await asyncio.wait_for(body.is_visible(), timeout=3.0)
                    and await asyncio.wait_for(body.is_editable(), timeout=3.0)):
                observed = await asyncio.wait_for(
                    body.evaluate(_BODY_SHAPE_JS, expected_body), timeout=3.0
                )
                if (isinstance(observed, dict)
                        and observed.get("match") in _MATCH
                        and type(observed.get("image_count")) is int
                        and 0 <= observed["image_count"] <= 40):
                    result["body_match"] = observed["match"]
                    result["body_image_count"] = observed["image_count"]
        except Exception:  # noqa: BLE001 frame readback remains unconfirmed
            pass
    return result
