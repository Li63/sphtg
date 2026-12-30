"""Fail-closed read-only list evidence contract for Toutiao dry runs.

The extractor is scoped to the management DOM observed on 2026-11-23. A URL,
visible total or first page alone must never clear a real editor write. Any
changed selector, account, filter, row or pager shape stops before the editor.
"""

from __future__ import annotations

import asyncio
import hashlib
import hmac
import json
import re
import sys
from pathlib import Path
from dataclasses import dataclass, field
from typing import Literal
from urllib.parse import urlsplit

ListingKind = Literal["draft", "content_all"]
CheckCode = Literal[
    "clear", "extractor_unavailable", "identity_unverified", "filter_unverified",
    "pagination_incomplete", "page_changed", "duplicate_row", "duplicate_title",
    "wrong_route", "page_unavailable", "row_unverified",
    "pagination_total_unverified", "pagination_window_unverified",
    "pagination_arrows_unverified", "pagination_rows_incomplete",
    "pagination_turn_unverified", "pagination_final_count_mismatch",
    "pagination_rows_initial_incomplete", "pagination_rows_recheck_changed",
    "same_title_micro_ambiguous", "same_title_reviewing_ambiguous",
    "same_title_non_success_ambiguous", "same_title_published_time_unverified",
]

_HASH = re.compile(r"[0-9a-f]{64}\Z")
_PAGE_SIZE = 10
_MAX_PAGES = 50
_MAX_ROWS = 500
_ROW_SETTLE_SECONDS = 5.0
_ROW_POLL_SECONDS = 0.25
_HOST = "mp.toutiao.com"
_DRAFT_PATH = "/profile_v4/manage/draft"
_CONTENT_PATH = "/profile_v4/manage/content/all"
_DRAFT_URL = f"https://{_HOST}{_DRAFT_PATH}"
_CONTENT_URL = f"https://{_HOST}{_CONTENT_PATH}"
_SUBJECT_PATH = re.compile(r"/c/user/([0-9]+)/?\Z")
_MICRO_ID = re.compile(r"[0-9]{16}\Z")
_LIST_RULES_PATH = Path(getattr(sys, "_MEIPASS", Path(__file__).resolve().parent.parent)) / "app/publishers/platform_rules/toutiao-list.json"
_LIST_RULES = {"route": _CONTENT_PATH, "root_css": ".all-content-list", "item_css": ":scope > div > .genre-item.genre-item-in-all-tab", "article_css": ".article-card-wrap", "weitoutiao_css": ".post-item", "pager_css": ".fake-pagination-list", "total_css": ".search-result", "page_size": _PAGE_SIZE, "weitoutiao_id_source": "react_component_props_item_id_gid_thread_id_equal"}
_POST_PATH = re.compile(r"/(?:item/([0-9]+)/?|i([0-9]+))\Z")
_TOTAL_TEXT = re.compile(r"共\s*([0-9]{1,4})\s*条内容\Z")
_STATUS = frozenset({"已发布", "审核中", "未通过", "仅我可见"})
_SAMPLE_FAMILIES = (
    "桌面发布安全联调（不会正式发布）",  # legacy fixed and oversized titles
    "头条预填-",  # session-bound titles that fit Toutiao's 30-character limit
)

_SUBJECT_JS = r"""() => {
  const anchors = [...document.querySelectorAll('.information a[href*="/c/user/"]')]
    .filter(el => el.getClientRects().length > 0);
  if (anchors.length !== 1) return '';
  try {
    const url = new URL(anchors[0].href);
    return ['https://www.toutiao.com', 'https://toutiao.com'].includes(url.origin)
      ? url.pathname : '';
  } catch (_) { return ''; }
}"""

_DRAFT_JS = r"""() => {
  const roots = document.querySelectorAll('.draft-page');
  if (roots.length !== 1) return null;
  const root = roots[0];
  const counts = root.querySelectorAll('.list-count');
  const empty = [...root.querySelectorAll('div,span,p')]
    .filter(el => el.children.length === 0 &&
      el.getClientRects().length > 0 && (el.textContent || '').trim() === '暂无草稿');
  return {
    total: counts.length === 1 ? (counts[0].textContent || '').trim().slice(0, 32) : '',
    empty_count: Math.min(empty.length, 2),
    card_count: Math.min(root.querySelectorAll('.article-card-wrap').length, 2)
  };
}"""

_CONTENT_JS = r"""() => {
  const roots = document.querySelectorAll('.all-content-list');
  const pagers = document.querySelectorAll('.fake-pagination-list');
  if (roots.length !== 1 || pagers.length !== 1) return null;
  const root = roots[0], pager = pagers[0];
  const total = root.querySelectorAll('.search-result');
  const tabs = [...document.querySelectorAll('div.byte-tabs-header-title.active')]
    .filter(el => el.getClientRects().length > 0);
  const states = [...document.querySelectorAll(
    '.filter-field.status-filter-list > span.filter-item.selected'
  )].filter(el => el.getClientRects().length > 0);
  const active = pager.querySelectorAll(':scope > li.fake-pagination-item.active');
  const icons = [...pager.querySelectorAll(':scope > li.fake-pagination-item-icon')];
  const arrows = icons.filter(el => !el.classList.contains('fake-pagination-item-icon-more'));
  const more = icons.filter(el => el.classList.contains('fake-pagination-item-icon-more'));
  const iconsClassified = arrows.length === 2 &&
    arrows[0].querySelectorAll('svg.byte-icon-left').length === 1 &&
    arrows[1].querySelectorAll('svg.byte-icon-right').length === 1 &&
    more.every(el => el.querySelectorAll('svg.byte-icon-more').length === 1);
  const numbers = [...pager.querySelectorAll(':scope > li.fake-pagination-item')]
    .map(el => (el.textContent || '').trim()).filter(text => /^[0-9]{1,2}$/.test(text));
  const classified = [...root.children].every(child =>
    child.classList.contains('search-result') ||
    child.classList.contains('fake-pagination') ||
    child.classList.contains('fake-pagination-list') ||
    (child.tagName === 'DIV' && child.children.length === 1 &&
      child.firstElementChild.matches('.genre-item.genre-item-in-all-tab')));
  if (!classified) return {unclassified: true};
  const items = [...root.querySelectorAll(':scope > div > .genre-item.genre-item-in-all-tab')];
  if (items.length > 10 || numbers.length > 50) return {too_many: true};
  const rows = items.map(item => {
    const cards = item.querySelectorAll('.article-card-wrap');
    const micros = item.querySelectorAll('.post-item');
    if (cards.length + micros.length === 0) {
      if (!item.children.length && !(item.textContent || '').trim())
        return {kind: 'unverified', reason: 'missing_empty'};
      if (item.querySelector('[class*="skeleton"],[class*="Skeleton"],[class*="spin"],[class*="loading"]'))
        return {kind: 'unverified', reason: 'missing_loading'};
      const hasItemLink = [...item.querySelectorAll('a[href]')].some(a => {
        const href = a.getAttribute('href') || '';
        return /\/item\/[0-9]+|\/i[0-9]+|[?&]pgc_id=[0-9]+/.test(href);
      });
      if (hasItemLink)
        return {kind: 'unverified', reason: 'missing_item_link'};
      if (item.querySelector('[class*="video"],[class*="Video"],[class*="xigua"],a[href*="/video/"]'))
        return {kind: 'unverified', reason: 'missing_video'};
      return {kind: 'unverified', reason: 'missing_other'};
    }
    if (cards.length + micros.length !== 1)
      return {kind: 'unverified', reason: 'multiple'};
    if (micros.length === 1) {
      const element = micros[0];
      const keys = Object.keys(element).filter(key => key.startsWith('__reactInternalInstance$'));
      const props = keys.length === 1 ? element[keys[0]]?.return?.memoizedProps?.item : null;
      if (!props)
        return {kind: 'unverified', reason: 'micro_props_missing'};
      const id = props.itemId;
      if (typeof id !== 'string' || !/^[0-9]{16}$/.test(id))
        return {kind: 'unverified', reason: 'micro_props_id_format'};
      if (id !== props.gid || id !== props.threadId)
        return {kind: 'unverified', reason: 'micro_props_id_mismatch'};
      if (typeof props.title !== 'string' || !props.title.trim())
        return {kind: 'unverified', reason: 'micro_props_title_empty'};
      if (props.title.length > 300)
        return {kind: 'unverified', reason: 'micro_props_title_long'};
      if (typeof props.createTime !== 'number' || !Number.isFinite(props.createTime) ||
          !Number.isInteger(props.createTime))
        return {kind: 'unverified', reason: 'micro_props_time_invalid'};
      if (typeof props.status !== 'number' || !Number.isInteger(props.status))
        return {kind: 'unverified', reason: 'micro_props_status_invalid'};
      return {kind: 'weitoutiao', micro_id: id, title: props.title,
        time: String(props.createTime), state: String(props.status)};
    }
    const card = cards[0];
    const titles = card.querySelectorAll('a.title,a.article-title');
    let path = '', title = '', time = '';
    if (titles.length === 1) {
      title = (titles[0].textContent || '').trim().slice(0, 301);
      try {
        const url = new URL(titles[0].href);
        if (['https://www.toutiao.com', 'https://toutiao.com'].includes(url.origin))
          path = url.pathname;
      } catch (_) {}
    }
    const video = /^\/i[0-9]+$/.test(path);
    const times = card.querySelectorAll(video ? '.create-time > span' : 'span.label.create-time');
    if (times.length === 1) time = (times[0].textContent || '').trim().slice(0, 41);
    const rawStates = [...card.querySelectorAll('.abstruct .byte-tag')]
      .map(el => (el.textContent || '').trim().slice(0, 21));
    const lifecycleStates = rawStates.filter(text =>
      ['已发布', '审核中', '未通过', '仅我可见'].includes(text));
    const stateCount = rawStates.length === 0 ? 0 :
      (lifecycleStates.length === 0 ? 1 : lifecycleStates.length);
    const stateText = lifecycleStates.length === 1 ? lifecycleStates[0] :
      (lifecycleStates.length === 0 && rawStates.length > 0 ? rawStates[0] : '');
    return {kind: 'article', title_count: titles.length, title, path,
      time_count: times.length, time, state_count: stateCount,
      state: stateText};
  });
  return {
    total: total.length === 1 ? (total[0].textContent || '').trim().slice(0, 33) : '',
    filter_verified: tabs.length === 1 && (tabs[0].textContent || '').trim() === '全部' &&
      states.length === 1 && (states[0].textContent || '').trim() === '全部',
    active: active.length === 1 ? (active[0].textContent || '').trim() : '',
    numbers, icons_count: arrows.length, more_count: more.length,
    icons_classified: iconsClassified && icons.length === arrows.length + more.length,
    previous_disabled: arrows.length === 2 && arrows[0].classList.contains('disabled'),
    next_disabled: arrows.length === 2 && arrows[1].classList.contains('disabled'),
    rows
  };
}"""

_WAIT_PAGE_JS = r"""([expected, previousKey]) => {
  const active = document.querySelectorAll('.fake-pagination-list > li.fake-pagination-item.active');
  const first = document.querySelector('.all-content-list > div > .genre-item.genre-item-in-all-tab');
  if (active.length !== 1 || !first || (active[0].textContent || '').trim() !== String(expected))
    return false;
  const article = first.querySelector('.article-card-wrap a.title,.article-card-wrap a.article-title');
  if (article) {
    try {
      const key = 'article:' + new URL(article.href).pathname;
      return key !== previousKey ? key : false;
    } catch (_) { return false; }
  }
  const micro = first.querySelector('.post-item');
  if (!micro) return false;
  const keys = Object.keys(micro).filter(key => key.startsWith('__reactInternalInstance$'));
  const props = keys.length === 1 ? micro[keys[0]]?.return?.memoizedProps?.item : null;
  const id = props?.itemId;
  if (typeof id === 'string' && /^[0-9]{16}$/.test(id) &&
      id === props.gid && id === props.threadId) {
    const key = 'weitoutiao:' + id;
    return key !== previousKey ? key : false;
  }
  return false;
}"""


def title_digest(title: str) -> str:
    """Hash the v1 title form; normalize whitespace only, never content."""
    def title_space(char: str) -> bool:
        code = ord(char)
        return (0x09 <= code <= 0x0D or 0x1C <= code <= 0x1F
                or code in (0x20, 0x85, 0xA0, 0x1680, 0x2028, 0x2029,
                            0x202F, 0x205F, 0x3000)
                or 0x2000 <= code <= 0x200A)

    spaced = "".join(" " if title_space(char) else char for char in title)
    canonical = " ".join(part for part in spaced.split(" ") if part)
    return hashlib.sha256(canonical.encode("utf-8")).hexdigest()


@dataclass(frozen=True)
class ListingPage:
    """One extractor observation; no title, account ID or URL is retained."""

    kind: ListingKind
    subject_hash: str = field(repr=False)
    page_number: int = 0
    total_pages: int = 0
    total_items: int = 0
    loaded: bool = False
    filter_verified: bool = False
    active_page_verified: bool = False
    next_page_available: bool = False
    row_hashes: tuple[str, ...] = field(default=(), repr=False)
    title_hashes: tuple[str, ...] = field(default=(), repr=False)
    row_states: tuple[str, ...] = field(default=(), repr=False)
    row_times: tuple[str, ...] = field(default=(), repr=False)
    sample_family_present: bool = False


@dataclass(frozen=True)
class ToutiaoListCheck:
    code: CheckCode
    pages_checked: int = 0
    rows_seen: int = 0


def _validate_list_rules() -> None:
    """Require the reviewed read-only selectors; JSON cannot supply actions."""
    try:
        value = json.loads(_LIST_RULES_PATH.read_text())
    except (OSError, ValueError) as exc:
        raise _Reject("extractor_unavailable") from exc
    if (type(value) is not dict
            or set(value) != {"schema_version", "platform", "rules_version", "management_list"}
            or value.get("schema_version") != 1 or value.get("platform") != "toutiao"
            or value.get("rules_version") != "2026-12-05.list1"
            or type(value.get("management_list")) is not dict
            or value["management_list"] != _LIST_RULES):
        raise _Reject("extractor_unavailable")


def _row_evidence(row: object) -> tuple[str, str, str, str, str, str]:
    """Validate one article or micro item without persisting raw identifiers."""
    if type(row) is not dict:
        raise _Reject("row_unverified", detail="row_kind_unverified")
    kind = row.get("kind")
    unverified_detail = {
        "missing": "row_kind_missing",
        "missing_empty": "row_kind_missing_empty",
        "missing_loading": "row_kind_missing_loading",
        "missing_item_link": "row_kind_missing_item_link",
        "missing_video": "row_kind_missing_video",
        "missing_other": "row_kind_missing_other",
        "multiple": "row_kind_multiple",
        "micro_props": "micro_props_unverified",
        "micro_props_missing": "micro_props_missing",
        "micro_props_id_format": "micro_props_id_format",
        "micro_props_id_mismatch": "micro_props_id_mismatch",
        "micro_props_title_empty": "micro_props_title_empty",
        "micro_props_title_long": "micro_props_title_long",
        "micro_props_time_invalid": "micro_props_time_invalid",
        "micro_props_status_invalid": "micro_props_status_invalid",
    }
    if kind == "article":
        detail = "article_row_unverified"
    elif kind == "weitoutiao":
        detail = "micro_row_unverified"
    else:
        reason = row.get("reason")
        detail = unverified_detail.get(reason, "row_kind_unverified") if type(reason) is str else "row_kind_unverified"
    title, time_text, state = row.get("title"), row.get("time"), row.get("state")
    if kind == "article":
        if (type(title) is not str or not title.strip() or len(title) > 300
                or type(row.get("title_count")) is not int or row["title_count"] != 1):
            raise _Reject("row_unverified", detail="article_title_unverified")
        if (type(time_text) is not str or not time_text.strip() or len(time_text) > 40
                or type(row.get("time_count")) is not int or row["time_count"] != 1):
            raise _Reject("row_unverified", detail="article_time_unverified")
        state_count = row.get("state_count")
        if type(state_count) is not int or state_count < 0:
            raise _Reject("row_unverified", detail="article_state_unverified")
        if state_count == 0:
            raise _Reject("row_unverified", detail="article_state_missing")
        if state_count > 1:
            raise _Reject("row_unverified", detail="article_state_multiple")
        if type(state) is not str or state not in _STATUS:
            raise _Reject("row_unverified", detail="article_state_unknown")
        path = row.get("path")
        match = _POST_PATH.fullmatch(path) if type(path) is str else None
        if not match:
            raise _Reject("row_unverified", detail="article_link_unverified")
        item_id = match.group(1) or match.group(2)
        key = "article:" + path
        identity = "toutiao:post:" + item_id
    elif kind == "weitoutiao":
        item_id = row.get("micro_id")
        if (type(title) is not str or not title.strip() or len(title) > 300
                or type(time_text) is not str or not time_text.strip() or len(time_text) > 40
                or type(state) is not str
                or type(item_id) is not str or not _MICRO_ID.fullmatch(item_id)
                or not re.fullmatch(r"[0-9]{10}|[0-9]{13}", time_text)
                or not re.fullmatch(r"[0-9]{1,3}", state)):
            raise _Reject("row_unverified", detail=detail)
        key = "weitoutiao:" + item_id
        identity = "toutiao:weitoutiao:" + item_id
    else:
        raise _Reject("row_unverified", detail=detail)
    return (hashlib.sha256(identity.encode()).hexdigest(), title_digest(title),
            state, time_text, key, kind)


def _valid_hash(value: object) -> bool:
    return type(value) is str and _HASH.fullmatch(value) is not None


def _check_one(
    pages: tuple[ListingPage, ...], first_page_recheck: ListingPage | None,
    kind: ListingKind, subject_hash: str, sample_hash: str,
) -> ToutiaoListCheck:
    if (type(pages) is not tuple or not pages or len(pages) > _MAX_PAGES
            or type(first_page_recheck) is not ListingPage
            or type(pages[0]) is not ListingPage):
        return ToutiaoListCheck("pagination_incomplete")
    first = pages[0]
    total = first.total_items
    expected_pages = max(1, (total + _PAGE_SIZE - 1) // _PAGE_SIZE) if type(total) is int else 0
    if (type(total) is not int or total < 0 or total > _MAX_ROWS
            or expected_pages > _MAX_PAGES or len(pages) != expected_pages):
        return ToutiaoListCheck("pagination_incomplete")
    seen: set[str] = set()
    rows_seen = 0
    for index, page in enumerate(pages, start=1):
        if (type(page) is not ListingPage or page.loaded is not True
                or not _valid_hash(page.subject_hash)
                or not hmac.compare_digest(page.subject_hash, subject_hash)):
            return ToutiaoListCheck("identity_unverified", index - 1, rows_seen)
        if page.kind != kind or page.filter_verified is not True:
            return ToutiaoListCheck("filter_unverified", index - 1, rows_seen)
        if (page.active_page_verified is not True
                or type(page.page_number) is not int or page.page_number != index
                or type(page.total_pages) is not int or page.total_pages != expected_pages
                or type(page.total_items) is not int or page.total_items != total
                or page.next_page_available is not (index < expected_pages)):
            return ToutiaoListCheck("pagination_incomplete", index - 1, rows_seen)
        expected_rows = min(_PAGE_SIZE, total - (index - 1) * _PAGE_SIZE)
        if (type(page.row_hashes) is not tuple or type(page.title_hashes) is not tuple
                or type(page.sample_family_present) is not bool
                or len(page.row_hashes) != expected_rows
                or len(page.title_hashes) != expected_rows
                or any(not _valid_hash(value) for value in page.row_hashes)
                or any(not _valid_hash(value) for value in page.title_hashes)):
            return ToutiaoListCheck("pagination_incomplete", index - 1, rows_seen)
        if len(set(page.row_hashes)) != len(page.row_hashes) or any(
            value in seen for value in page.row_hashes
        ):
            return ToutiaoListCheck("duplicate_row", index - 1, rows_seen)
        if any(hmac.compare_digest(value, sample_hash) for value in page.title_hashes):
            return ToutiaoListCheck("duplicate_title", index, rows_seen + len(page.row_hashes))
        if page.sample_family_present is True:
            return ToutiaoListCheck("duplicate_title", index, rows_seen + len(page.row_hashes))
        seen.update(page.row_hashes)
        rows_seen += len(page.row_hashes)
    if rows_seen != total:
        return ToutiaoListCheck("pagination_incomplete", len(pages), rows_seen)
    if first_page_recheck != first:
        return ToutiaoListCheck("page_changed", len(pages), rows_seen)
    return ToutiaoListCheck("clear", len(pages), rows_seen)


def check_toutiao_list_pages(
    draft_pages: tuple[ListingPage, ...] | None,
    draft_first_page_recheck: ListingPage | None,
    content_pages: tuple[ListingPage, ...] | None,
    content_first_page_recheck: ListingPage | None,
    expected_subject_hash: str,
    sample_title: str,
) -> ToutiaoListCheck:
    """Clear only after both current-account lists are fully and stably read."""
    if draft_pages is None or content_pages is None:
        return ToutiaoListCheck("extractor_unavailable")
    if not _valid_hash(expected_subject_hash):
        return ToutiaoListCheck("identity_unverified")
    if type(sample_title) is not str or not sample_title.strip() or len(sample_title) > 30:
        return ToutiaoListCheck("filter_unverified")
    sample_hash = title_digest(sample_title)
    draft = _check_one(
        draft_pages, draft_first_page_recheck, "draft", expected_subject_hash, sample_hash,
    )
    if draft.code != "clear":
        return draft
    content = _check_one(
        content_pages, content_first_page_recheck, "content_all", expected_subject_hash,
        sample_hash,
    )
    return ToutiaoListCheck(
        content.code,
        min(_MAX_PAGES * 2, draft.pages_checked + content.pages_checked),
        min(_MAX_ROWS * 2, draft.rows_seen + content.rows_seen),
    )


class _Reject(Exception):
    def __init__(self, code: CheckCode, *, observed_rows: int = 0,
                 expected_rows: int = 0, detail: str = "") -> None:
        self.code = code
        # Only fixed diagnostic categories may leave the read-only verifier.
        self.detail = detail
        # 11 is an overflow bucket, not a platform row or a title.
        self.observed_rows = max(0, min(observed_rows, 11))
        self.expected_rows = max(0, min(expected_rows, _PAGE_SIZE))


def _single_page(page: object) -> None:
    try:
        pages = page.context.pages
        if (type(pages) is not list or len(pages) != 1 or pages[0] is not page
                or page.is_closed()):
            raise _Reject("page_unavailable")
    except _Reject:
        raise
    except Exception as exc:
        raise _Reject("page_unavailable") from exc


def _route(page: object, path: str) -> bool:
    try:
        url = urlsplit(getattr(page, "url", ""))
        return (url.scheme == "https" and url.hostname == _HOST
                and url.port is None and url.username is None and url.password is None
                and url.path == path and not url.fragment)
    except (TypeError, ValueError):
        return False


def _is_timeout_error(exc: BaseException) -> bool:
    return (
        isinstance(exc, (asyncio.TimeoutError, TimeoutError))
        or type(exc).__name__ == "TimeoutError"
    )


async def _navigate(page: object, url: str, path: str) -> None:
    for attempt in range(2):
        try:
            await asyncio.wait_for(
                page.goto(url, wait_until="domcontentloaded", timeout=25000), 26,
            )
            break
        except Exception as exc:
            if _route(page, path):
                break
            current_url = str(getattr(page, "url", "") or "").strip()
            if attempt == 0 and current_url in ("", "about:blank"):
                await asyncio.sleep(0.5)
                continue
            raise _Reject("page_unavailable") from exc
    if not _route(page, path):
        raise _Reject("wrong_route")
    # Toutiao renders management data after DOMContentLoaded. Wait for the
    # account and the relevant list root before evaluating their structure;
    # the bounded wait still fails closed if the page never becomes usable.
    required = ['.information a[href*="/c/user/"]']
    if path == _DRAFT_PATH:
        required.append(".draft-page .list-count")
    else:
        required.extend([".all-content-list .search-result", ".fake-pagination-list"])
    try:
        for selector in required:
            await asyncio.wait_for(
                page.locator(selector).wait_for(state="visible", timeout=20000), 21,
            )
    except Exception as exc:
        raise _Reject("page_unavailable") from exc
    if not _route(page, path):
        raise _Reject("wrong_route")


async def _subject_hash(page: object) -> str:
    try:
        path = await asyncio.wait_for(page.evaluate(_SUBJECT_JS), 10)
    except Exception as exc:
        raise _Reject("page_unavailable") from exc
    match = _SUBJECT_PATH.fullmatch(path) if type(path) is str else None
    if not match:
        raise _Reject("identity_unverified")
    return hashlib.sha256(("toutiao\x00" + match.group(1)).encode()).hexdigest()


async def _read_empty_draft(page: object) -> ListingPage:
    if not _route(page, _DRAFT_PATH):
        raise _Reject("wrong_route")
    subject = await _subject_hash(page)
    try:
        value = await asyncio.wait_for(page.evaluate(_DRAFT_JS), 10)
    except Exception as exc:
        raise _Reject("page_unavailable") from exc
    if type(value) is not dict:
        raise _Reject("page_unavailable")
    total = _TOTAL_TEXT.fullmatch(value.get("total", "")) if type(value.get("total")) is str else None
    # Only the observed empty-draft shape has a reviewed extractor. A nonzero
    # draft requires a separate reviewed row/pagination rule.
    if (not total or total.group(1) != "0"
            or value.get("empty_count") != 1 or value.get("card_count") != 0):
        raise _Reject("pagination_incomplete")
    return ListingPage(
        kind="draft", subject_hash=subject, page_number=1,
        total_pages=1, total_items=0, loaded=True, filter_verified=True,
        active_page_verified=True, next_page_available=False,
    )


async def _read_content_page(
    page: object, expected_page: int, expected_total: int | None,
) -> tuple[ListingPage, str]:
    # A pager can advance before the new ten rows finish rendering. Wait only
    # for that one incomplete page; never click the pager or infer missing rows
    # from the first partial frame.
    deadline = asyncio.get_running_loop().time() + _ROW_SETTLE_SECONDS
    while True:
        try:
            return await _read_content_page_once(page, expected_page, expected_total)
        except _Reject as exc:
            if (exc.code != "pagination_rows_initial_incomplete"
                    or asyncio.get_running_loop().time() >= deadline):
                raise
        await asyncio.sleep(_ROW_POLL_SECONDS)


async def _read_content_page_once(
    page: object, expected_page: int, expected_total: int | None,
) -> tuple[ListingPage, str]:
    if not _route(page, _CONTENT_PATH):
        raise _Reject("wrong_route")
    _validate_list_rules()
    subject = await _subject_hash(page)
    try:
        value = await asyncio.wait_for(page.evaluate(_CONTENT_JS), 10)
    except Exception as exc:
        raise _Reject("page_unavailable") from exc
    if type(value) is not dict:
        raise _Reject("page_unavailable")
    if value.get("too_many") is True:
        raise _Reject("pagination_total_unverified")
    if value.get("unclassified") is True:
        raise _Reject("row_unverified", detail="list_children_unclassified")
    if value.get("filter_verified") is not True:
        raise _Reject("filter_unverified")
    total_text = value.get("total")
    total_match = _TOTAL_TEXT.fullmatch(total_text) if type(total_text) is str else None
    if not total_match:
        raise _Reject("pagination_total_unverified")
    total = int(total_match.group(1))
    pages = max(1, (total + _PAGE_SIZE - 1) // _PAGE_SIZE)
    numbers = value.get("numbers")
    if (total > _MAX_ROWS or pages > _MAX_PAGES or total == 0
            or expected_total is not None and total != expected_total):
        raise _Reject("pagination_total_unverified")
    if (value.get("active") != str(expected_page)
            or type(numbers) is not list
            or not all(type(n) is str and re.fullmatch(r"[0-9]{1,2}", n) for n in numbers)):
        raise _Reject("pagination_window_unverified")
    numbered = [int(n) for n in numbers]
    if (not numbered or numbered != sorted(set(numbered))
            or any(n < 1 or n > pages for n in numbered)
            or expected_page not in numbered):
        raise _Reject("pagination_window_unverified")
    if (value.get("icons_count") != 2
            or value.get("more_count") not in (0, 1, 2)
            or value.get("icons_classified") is not True
            or value.get("previous_disabled") is not (expected_page == 1)
            or value.get("next_disabled") is not (expected_page == pages)):
        raise _Reject("pagination_arrows_unverified")
    raw_rows = value.get("rows")
    expected_rows = min(_PAGE_SIZE, total - (expected_page - 1) * _PAGE_SIZE)
    if type(raw_rows) is not list:
        raise _Reject("pagination_rows_incomplete", expected_rows=expected_rows)
    if len(raw_rows) < expected_rows:
        raise _Reject(
            "pagination_rows_initial_incomplete",
            observed_rows=len(raw_rows), expected_rows=expected_rows,
        )
    if len(raw_rows) > expected_rows:
        raise _Reject(
            "pagination_rows_incomplete",
            observed_rows=len(raw_rows), expected_rows=expected_rows,
        )
    row_hashes: list[str] = []
    title_hashes: list[str] = []
    row_states: list[str] = []
    row_times: list[str] = []
    sample_family_present = False
    first_path = ""
    for row in raw_rows:
        row_hash, title_hash, state, time_text, key, _kind = _row_evidence(row)
        if not first_path:
            first_path = key
        row_hashes.append(row_hash)
        title_hashes.append(title_hash)
        row_states.append(state)
        row_times.append(time_text)
        sample_family_present |= row["title"].startswith(_SAMPLE_FAMILIES)
    return ListingPage(
        kind="content_all", subject_hash=subject, page_number=expected_page,
        total_pages=pages, total_items=total, loaded=True, filter_verified=True,
        active_page_verified=True, next_page_available=expected_page < pages,
        row_hashes=tuple(row_hashes), title_hashes=tuple(title_hashes),
        row_states=tuple(row_states), row_times=tuple(row_times),
        sample_family_present=sample_family_present,
    ), first_path


async def _consume_wait_page_key(handle: object, fallback: str) -> str:
    if not hasattr(handle, "json_value"):
        return fallback
    try:
        observed = await asyncio.wait_for(handle.json_value(), 5)
        return observed if type(observed) is str and observed else fallback
    finally:
        if hasattr(handle, "dispose"):
            try:
                await asyncio.wait_for(handle.dispose(), 2)
            except Exception:
                pass


async def _next_page(page: object, expected: int, first_path: str) -> None:
    try:
        arrows = page.locator(
            ".fake-pagination-list > li.fake-pagination-item-icon"
            ":not(.fake-pagination-item-icon-more)"
        )
        if await asyncio.wait_for(arrows.count(), 5) != 2:
            raise _Reject("pagination_turn_unverified")
        await asyncio.wait_for(arrows.nth(1).click(timeout=8000), 9)
        handle = await asyncio.wait_for(
            page.wait_for_function(_WAIT_PAGE_JS, arg=[expected, first_path], timeout=10000),
            11,
        )
        await _consume_wait_page_key(handle, first_path)
    except _Reject:
        raise
    except Exception as exc:
        if _is_timeout_error(exc):
            raise _Reject("pagination_turn_unverified") from exc
        raise _Reject("page_unavailable") from exc


async def _first_page(page: object, first_path: str, total_pages: int) -> None:
    if type(total_pages) is not int or not 2 <= total_pages <= _MAX_PAGES:
        raise _Reject("pagination_turn_unverified")
    try:
        first = page.locator(".fake-pagination-list > li.fake-pagination-item").filter(
            has_text=re.compile(r"^1$")
        )
        count = await asyncio.wait_for(first.count(), 5)
        if count == 1:
            await asyncio.wait_for(first.click(timeout=8000), 9)
            handle = await asyncio.wait_for(
                page.wait_for_function(_WAIT_PAGE_JS, arg=[1, first_path], timeout=10000),
                11,
            )
            await _consume_wait_page_key(handle, first_path)
            return
        if count != 0:
            raise _Reject("pagination_turn_unverified")
        # Some pager windows hide page 1 near the end. Walk left by the
        # known page count, proving each active page in sequence, then re-read
        # the original first page. No skipped page can clear the list check.
        arrows = page.locator(
            ".fake-pagination-list > li.fake-pagination-item-icon"
            ":not(.fake-pagination-item-icon-more)"
        )
        current_path = first_path
        for expected in range(total_pages - 1, 0, -1):
            if await asyncio.wait_for(arrows.count(), 5) != 2:
                raise _Reject("pagination_turn_unverified")
            await asyncio.wait_for(arrows.nth(0).click(timeout=8000), 9)
            handle = await asyncio.wait_for(
                page.wait_for_function(_WAIT_PAGE_JS, arg=[expected, current_path], timeout=10000),
                11,
            )
            current_path = await _consume_wait_page_key(handle, current_path)
    except _Reject:
        raise
    except Exception as exc:
        if _is_timeout_error(exc):
            raise _Reject("pagination_turn_unverified") from exc
        raise _Reject("page_unavailable") from exc


async def inspect_toutiao_no_duplicate(
    page: object, expected_subject_hash: str, sample_title: str,
) -> ToutiaoListCheck:
    """Read both current-account lists in one sidecar page before editor write."""
    if not _valid_hash(expected_subject_hash):
        return ToutiaoListCheck("identity_unverified")
    if type(sample_title) is not str or not sample_title.strip() or len(sample_title) > 30:
        return ToutiaoListCheck("filter_unverified")
    pages_checked = 0
    rows_seen = 0
    try:
        _single_page(page)
        await _navigate(page, _DRAFT_URL, _DRAFT_PATH)
        draft = await _read_empty_draft(page)
        if not hmac.compare_digest(draft.subject_hash, expected_subject_hash):
            raise _Reject("identity_unverified")
        pages_checked += 1
        await _navigate(page, _CONTENT_URL, _CONTENT_PATH)
        first, first_path = await _read_content_page(page, 1, None)
        if not hmac.compare_digest(first.subject_hash, expected_subject_hash):
            raise _Reject("identity_unverified")
        content_pages = [first]
        pages_checked += 1
        rows_seen += len(first.row_hashes)
        for number in range(2, first.total_pages + 1):
            _single_page(page)
            await _next_page(page, number, first_path)
            observed, first_path = await _read_content_page(page, number, first.total_items)
            if not hmac.compare_digest(observed.subject_hash, expected_subject_hash):
                raise _Reject("identity_unverified")
            content_pages.append(observed)
            pages_checked += 1
            rows_seen += len(observed.row_hashes)
        if first.total_pages > 1:
            await _first_page(page, first_path, first.total_pages)
        first_recheck, _ = await _read_content_page(page, 1, first.total_items)
        if not hmac.compare_digest(first_recheck.subject_hash, expected_subject_hash):
            raise _Reject("identity_unverified")
        await _navigate(page, _DRAFT_URL, _DRAFT_PATH)
        draft_recheck = await _read_empty_draft(page)
        if not hmac.compare_digest(draft_recheck.subject_hash, expected_subject_hash):
            raise _Reject("identity_unverified")
        _single_page(page)
        return check_toutiao_list_pages(
            (draft,), draft_recheck, tuple(content_pages), first_recheck,
            expected_subject_hash, sample_title,
        )
    except _Reject as exc:
        return ToutiaoListCheck(exc.code, min(100, pages_checked), min(1000, rows_seen))
    except Exception:
        return ToutiaoListCheck("page_unavailable", min(100, pages_checked), min(1000, rows_seen))
