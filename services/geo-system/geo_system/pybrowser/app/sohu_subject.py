"""Bind a Sohu login subject and its visibly selected publishing target."""

from __future__ import annotations

import asyncio
import json
import re
from urllib.parse import urlsplit

from .schemas import CookieBundle

_EDITOR_PATH = "/mpfe/v4/contentManagement/news/addarticle"
_SUBJECT_ID = re.compile(r"[1-9][0-9]{0,19}\Z")
_NAME_SELECTOR = "#header-user .user-name,.user-info-wrap .user-name,span.user-name"


def unique_sohu_editor_page(current_page):
    """Use the one editor tab opened by Sohu's manager, if there is one."""
    try:
        pages = list(getattr(current_page.context, "pages", []) or [])
    except Exception:
        pages = []
    if current_page not in pages:
        pages.append(current_page)
    editors = []
    for page in pages:
        try:
            route = urlsplit(str(page.url))
            if (not page.is_closed() and
                    (route.scheme, route.hostname, route.path, route.fragment) ==
                    ("https", "mp.sohu.com", _EDITOR_PATH, "")):
                editors.append(page)
        except Exception:
            continue
    return editors[0] if len(editors) == 1 else None


async def read_sohu_editor_subject(page, bundle: CookieBundle) -> tuple[str, str]:
    """Return stable ID and matrix name only when page and collected storage agree."""
    try:
        route = urlsplit(str(page.url))
        if (route.scheme, route.hostname, route.path, route.fragment) != (
            "https", "mp.sohu.com", _EDITOR_PATH, "",
        ):
            return "", ""
        evidence = await asyncio.wait_for(page.evaluate(
            """selector => {
              const isVisible = el => {
                const r = el.getBoundingClientRect();
                const s = getComputedStyle(el);
                return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' &&
                       s.display !== 'none';
              };
              const visible = [...document.querySelectorAll(selector)].filter(isVisible);
              const title = [...document.querySelectorAll('input[placeholder*="请输入标题"]')].filter(isVisible);
              const body = [...document.querySelectorAll('.ql-editor[contenteditable="true"]')].filter(isVisible);
              return {count: visible.length,
                      editorReady: title.length === 1 && body.length === 1,
                      name: visible.length === 1 ? visible[0].textContent.trim() : '',
                      currentAccount: sessionStorage.getItem('currentAccount') || ''};
            }""",
            _NAME_SELECTOR,
        ), timeout=5)
        if (not isinstance(evidence, dict) or type(evidence.get("count")) is not int
                or evidence.get("count") != 1 or evidence.get("editorReady") is not True):
            return "", ""
        raw = evidence.get("currentAccount")
        if not isinstance(raw, str) or not raw or len(raw) > 8192:
            return "", ""
        if bundle.primaryOrigin != "https://mp.sohu.com":
            return "", ""
        if bundle.sessionStorage.get("currentAccount") != raw:
            return "", ""
        identity = json.loads(raw)
        if not isinstance(identity, dict):
            return "", ""
        subject = str(identity.get("id", ""))
        name = identity.get("name") or identity.get("nickName")
        visible_name = evidence.get("name")
        if not _SUBJECT_ID.fullmatch(subject):
            return "", ""
        # Matrix publishing shows the selected child account in the editor
        # header, while currentAccount names the authenticated parent. The
        # two names legitimately differ; bind the parent ID and child label
        # separately to the same captured browser storage and editor page.
        if (not isinstance(name, str) or not isinstance(visible_name, str)
                or not name or not visible_name or len(name) > 240
                or len(visible_name) > 240
                or any(ch in name + visible_name for ch in "\r\n\t")):
            return "", ""
        return subject, visible_name
    except Exception:  # Browser and storage evidence is optional until verified.
        return "", ""
