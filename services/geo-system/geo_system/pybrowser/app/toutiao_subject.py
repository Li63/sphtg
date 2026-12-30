"""Read a Toutiao creator's stable numeric ID from the logged-in manager."""

from __future__ import annotations

import hashlib
import re
from typing import Any
from urllib.parse import urljoin, urlsplit


_ACCOUNT_LINK = ".information a[href*='/c/user/']"
_EDITOR_ACCOUNT_LINK = "a[href*='/c/user/']"
_EDITOR_PATH = "/profile_v4/graphic/publish"
_MANAGEMENT_PATHS = frozenset({
    "/profile_v4/manage/content/all",
    "/profile_v4/manage/draft",
})
_PROFILE_HOSTS = frozenset({"toutiao.com", "www.toutiao.com"})
_PROFILE_PATH = re.compile(r"/c/user/([1-9][0-9]{0,31})/?\Z")


def _official_management_url(raw: Any) -> bool:
    if not isinstance(raw, str):
        return False
    try:
        url = urlsplit(raw)
    except ValueError:
        return False
    return (
        url.scheme == "https"
        and url.netloc == "mp.toutiao.com"
        and url.path.rstrip("/") in _MANAGEMENT_PATHS
        and not url.fragment
    )


def _subject_from_href(page_url: str, href: Any) -> str:
    if not isinstance(href, str) or not href or href != href.strip() or any(ord(ch) < 32 for ch in href):
        return ""
    try:
        url = urlsplit(urljoin(page_url, href))
    except ValueError:
        return ""
    if url.scheme != "https" or url.netloc not in _PROFILE_HOSTS:
        return ""
    match = _PROFILE_PATH.fullmatch(url.path)
    return match.group(1) if match else ""


async def _read_visible_subject(page: Any, selector: str) -> str:
    try:
        page_url = page.url
        links = page.locator(selector)
        count = await links.count()
        if count < 1 or count > 8:
            return ""
        visible = []
        for index in range(count):
            link = links.nth(index)
            if await link.is_visible():
                visible.append(link)
                if len(visible) > 1:
                    return ""
        if len(visible) != 1:
            return ""
        return _subject_from_href(page_url, await visible[0].get_attribute("href"))
    except Exception:  # noqa: BLE001: page errors and account data never leave this reader
        return ""


async def read_toutiao_subject(page: Any) -> str:
    """Read one official subject from a logged-in management page only."""
    try:
        page_url = page.url
    except Exception:
        return ""
    if not _official_management_url(page_url):
        return ""
    return await _read_visible_subject(page, _ACCOUNT_LINK)


async def read_toutiao_editor_subject(page: Any) -> str:
    """Read one official subject from the reviewed article editor only."""
    try:
        raw = page.url
    except Exception:
        return ""
    if not isinstance(raw, str):
        return ""
    try:
        url = urlsplit(raw)
    except ValueError:
        return ""
    if (url.scheme != "https" or url.netloc != "mp.toutiao.com"
            or url.path != _EDITOR_PATH or url.fragment):
        return ""
    return await _read_visible_subject(page, _EDITOR_ACCOUNT_LINK)


def hash_toutiao_subject(subject: str) -> str:
    """Match the server's platform-scoped stable subject digest."""
    if not isinstance(subject, str) or not re.fullmatch(r"[1-9][0-9]{0,31}", subject):
        return ""
    return hashlib.sha256(("toutiao\x00" + subject).encode("utf-8")).hexdigest()
