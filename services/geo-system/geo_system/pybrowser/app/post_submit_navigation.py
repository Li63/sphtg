"""Passive evidence from a final publish click and its resulting page transition.

The observer never navigates or submits. Platform publishers mark their existing
final click, then classify only pages that changed because of that click.
"""

from __future__ import annotations

import asyncio
import contextlib
import re
import time
import unicodedata
from contextvars import ContextVar, Token
from dataclasses import dataclass
from typing import TYPE_CHECKING, Callable
from urllib.parse import urlsplit

from .errors import UnknownError
from .publish_evidence import stable_success_evidence

if TYPE_CHECKING:
    from playwright.async_api import Page
    from .schemas import Article


POST_CLICK_NAVIGATION_TIMEOUT_S = 30.0
_POLL_INTERVAL_S = 0.25
_CLASSIFY_TIMEOUT_S = 2.0
_TARGET_KINDS = frozenset({"article", "submitted_list", "success_page"})
_VISIBLE_ARTICLE_HEADINGS = "h1, h2, [role='heading'][aria-level='1']"


def _normalized_heading(value: str) -> str:
    return re.sub(r"\s+", " ", unicodedata.normalize("NFKC", value or "")).strip()


async def classify_loaded_article_page(page: "Page", article_title: str, platform_code: str) -> str | None:
    """Shared conservative article-page probe for platform classifiers.

    A canonical URL alone could be a 404 or a stale article. Require the
    clicked page to finish loading and show this article's exact headline.
    """
    if not _normalized_heading(article_title):
        return None
    _, canonical = stable_success_evidence(platform_code, "", page.url)
    if not canonical:
        return None
    try:
        if await page.evaluate("document.readyState") != "complete":
            return None
        headings = page.locator(_VISIBLE_ARTICLE_HEADINGS)
        for index in range(min(await headings.count(), 12)):
            heading = headings.nth(index)
            if await heading.is_visible() and _normalized_heading(await heading.inner_text()) == _normalized_heading(article_title):
                return "article"
    except Exception:
        return None
    return None


@dataclass(frozen=True, slots=True)
class NavigationEvidence:
    kind: str
    article_url: str = ""
    page_source: str = ""


class PostSubmitNavigationObserver:
    """Watch the clicked editor page and popups opened by that page only."""

    def __init__(
        self,
        *,
        platform_code: str,
        article: "Article",
        publisher: object,
        checkpointed: Callable[[], bool],
        timeout_s: float = POST_CLICK_NAVIGATION_TIMEOUT_S,
    ) -> None:
        if isinstance(timeout_s, bool) or not isinstance(timeout_s, (int, float)) or not 0 < timeout_s <= 180:
            raise ValueError("invalid post-click observation window")
        self.platform_code = platform_code
        self.article = article
        self.publisher = publisher
        self.checkpointed = checkpointed
        self._timeout_s = float(timeout_s)
        self._source: Page | None = None
        self.final_click_completed = False
        self._click_number = 0
        self._source_url = ""
        self._popups: set[Page] = set()
        self._evidence: NavigationEvidence | None = None
        self._found = asyncio.Event()
        self._task: asyncio.Task[None] | None = None
        self._deadline = 0.0

    @property
    def armed(self) -> bool:
        return self._source is not None

    @property
    def evidence(self) -> NavigationEvidence | None:
        return self._evidence

    def mark_final_click(self, page: "Page") -> None:
        """Call immediately before the existing irreversible click.

        Each confirmation needs its own completed click and navigation evidence.
        """
        self.final_click_completed = False
        if not self.checkpointed():
            raise UnknownError("最终发布按钮前缺少持久化提交检查点，已阻止点击")
        if self._source is None:
            self._source = page
            page.on("popup", self._on_popup)
        elif page is not self._source:
            raise UnknownError("最终提交页面发生变化，不能复用原点击证据")
        self._click_number += 1
        self._popups.clear()
        self._evidence = None
        self._found.clear()
        self._source_url = page.url
        self._deadline = time.monotonic() + self._timeout_s
        if self._task is None or self._task.done():
            self._task = asyncio.create_task(self._watch())

    def mark_final_click_completed(self, page: "Page") -> None:
        if not self.armed or page is not self._source:
            raise UnknownError("最终点击完成标记与提交页面不匹配")
        self.final_click_completed = True

    def _on_popup(self, page: "Page") -> None:
        self._popups.add(page)

    async def _watch(self) -> None:
        try:
            while time.monotonic() < self._deadline and self._evidence is None:
                source = self._source
                if source is None:
                    return
                click_number = self._click_number
                for page in (source, *tuple(self._popups)):
                    if page.is_closed():
                        continue
                    url = page.url
                    if page is source and url == self._source_url:
                        continue
                    if not self._valid_http_url(url):
                        continue
                    evidence = await self._classify(page, url, "same_tab" if page is source else "new_tab")
                    if click_number != self._click_number:
                        break
                    if evidence is not None:
                        self._evidence = evidence
                        self._found.set()
                        return
                await asyncio.sleep(_POLL_INTERVAL_S)
        except asyncio.CancelledError:
            raise
        except Exception:
            # Observation is best effort. It must never change the publisher's
            # existing result when a target cannot be inspected.
            return

    async def _classify(self, page: "Page", url: str, page_source: str) -> NavigationEvidence | None:
        classify = getattr(self.publisher, "classify_post_submit_navigation", None)
        if classify is None:
            return None
        try:
            kind = await asyncio.wait_for(classify(page, self.article), timeout=_CLASSIFY_TIMEOUT_S)
        except Exception:
            return None
        if kind not in _TARGET_KINDS:
            return None
        if kind == "article":
            _, canonical = stable_success_evidence(self.platform_code, "", url)
            if not canonical:
                return None
            return NavigationEvidence(kind=kind, article_url=canonical, page_source=page_source)
        return NavigationEvidence(kind=kind, page_source=page_source)

    @staticmethod
    def _valid_http_url(url: str) -> bool:
        try:
            parsed = urlsplit(url)
        except ValueError:
            return False
        return parsed.scheme == "https" and bool(parsed.hostname) and not parsed.username and not parsed.password

    async def wait(self, max_wait_s: float | None = None) -> NavigationEvidence | None:
        if self._evidence is not None or not self.armed:
            return self._evidence
        if max_wait_s is None:
            max_wait_s = self._timeout_s
        remaining = min(max(0.0, max_wait_s), max(0.0, self._deadline - time.monotonic()))
        if remaining > 0:
            with contextlib.suppress(asyncio.TimeoutError):
                await asyncio.wait_for(self._found.wait(), timeout=remaining)
        return self._evidence

    async def close(self) -> None:
        if self._source is not None:
            with contextlib.suppress(Exception):
                self._source.remove_listener("popup", self._on_popup)
        if self._task is not None and not self._task.done():
            self._task.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await self._task


_current_observer: ContextVar[PostSubmitNavigationObserver | None] = ContextVar(
    "post_submit_navigation_observer", default=None
)


def install_observer(observer: PostSubmitNavigationObserver) -> Token:
    return _current_observer.set(observer)


def reset_observer(token: Token) -> None:
    _current_observer.reset(token)


def note_final_publish_click(page: "Page") -> None:
    """Platform-facing hook; devtest calls outside the API remain a no-op."""
    observer = _current_observer.get()
    if observer is not None:
        observer.mark_final_click(page)


def note_final_publish_click_completed(page: "Page") -> None:
    observer = _current_observer.get()
    if observer is not None:
        observer.mark_final_click_completed(page)


def require_publish_confirmation() -> None:
    """Invalidate the first click even if confirmation fails before dispatch."""
    observer = _current_observer.get()
    if observer is not None:
        observer.final_click_completed = False


def reject_final_click_success() -> None:
    """Block final-click success fallback when the platform reported an explicit post-submit failure."""
    observer = _current_observer.get()
    if observer is not None:
        observer.final_click_completed = False
