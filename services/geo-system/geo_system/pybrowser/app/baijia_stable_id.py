"""Read the Baijiahao stable account number from the same-context settings page.

The publisher brackets this DOM read with authenticated editor-author
responses. This never submits content. Raw identity remains in memory;
diagnostics and the Go callback receive only its scoped hash.
"""

from __future__ import annotations

import asyncio
import re
import unicodedata
from typing import Any
from urllib.parse import urlsplit

_SETTINGS_URL = "https://baijiahao.baidu.com/builder/rc/settings/accountSet"
_DOM_WAIT_SECONDS = 8.0
_ID = re.compile(r"百家号ID\s*[：:]\s*([0-9]{16})\Z")
_READ_SETTINGS_JS = r"""(anchors) => {
  if (location.origin !== 'https://baijiahao.baidu.com' ||
      location.pathname !== '/builder/rc/settings/accountSet')
    return {state: 'route_changed'};
  const boxes = [...document.querySelectorAll(anchors.container)]
    .filter(el => el.getClientRects().length && getComputedStyle(el).visibility !== 'hidden');
  if (boxes.length !== 1) return {state: 'box_ambiguous'};
  const ids = [...boxes[0].querySelectorAll(anchors.id)]
    .filter(el => el.getClientRects().length);
  const names = [...boxes[0].querySelectorAll(anchors.name)]
    .filter(el => el.getClientRects().length);
  if (ids.length !== 1 || names.length !== 1)
    return {state: 'field_ambiguous'};
  return {state: 'ok', id: ids[0].textContent.trim(),
          name: names[0].textContent.trim()};
}"""


def _settings_url(value: Any) -> bool:
    if not isinstance(value, str):
        return False
    try:
        parsed = urlsplit(value)
        return (parsed.scheme == "https" and parsed.netloc == "baijiahao.baidu.com"
                and parsed.path == "/builder/rc/settings/accountSet"
                and not parsed.fragment)
    except ValueError:
        return False


async def read_stable_subject(editor_page: Any, proof: dict[str, Any]) -> tuple[str, str, str]:
    """Return (v2 subject, author name, fixed failure category).

    The visible unique account card supplies the stable ID. The editor caller
    brackets this read with two fresh, authenticated author responses in the
    same browser context and requires their names to match the card.
    """
    settings_page = None
    try:
        if "https://baijiahao.baidu.com" + proof["settings_path"] != _SETTINGS_URL:
            return "", "", "settings_route_unconfirmed"
        anchors = {
            "container": proof["container_locator"],
            "id": proof["id_locator"],
            "name": proof["name_locator"],
        }
        context = editor_page.context
        settings_page = await context.new_page()
        await settings_page.goto(_SETTINGS_URL, wait_until="domcontentloaded", timeout=15000)
        if not _settings_url(settings_page.url):
            return "", "", "settings_route_changed"
        loop = asyncio.get_running_loop()
        deadline = loop.time() + _DOM_WAIT_SECONDS
        while True:
            dom = await asyncio.wait_for(settings_page.evaluate(_READ_SETTINGS_JS, anchors), timeout=4.0)
            state = dom.get("state") if isinstance(dom, dict) else ""
            if state == "ok" or state == "route_changed" or loop.time() >= deadline:
                break
            await asyncio.sleep(min(0.2, deadline - loop.time()))
        if not isinstance(dom, dict) or dom.get("state") != "ok":
            return "", "", "settings_dom_unconfirmed"
        identity = dom.get("id")
        match = _ID.fullmatch(identity) if isinstance(identity, str) else None
        name = dom.get("name")
        if not match or not isinstance(name, str):
            return "", "", "settings_dom_unconfirmed"
        name = unicodedata.normalize("NFC", name).strip()
        if not name or len(name) > 120 or any(ord(ch) < 32 for ch in name):
            return "", "", "settings_dom_unconfirmed"
        if not _settings_url(settings_page.url):
            return "", "", "settings_route_changed"
        return f"bjh2.{match.group(1)}", name, ""
    except Exception:
        return "", "", "settings_unavailable"
    finally:
        if settings_page is not None:
            try:
                await settings_page.close()
            except Exception:
                pass
