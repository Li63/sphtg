"""Read-only Toutiao post-submit proof from the loaded *first* content page.

The shared observer supplies the durable checkpoint and changed-page boundary.
This probe never navigates, pages forward, clicks, or treats a title alone as a
post. The accepted publish response must supply the post ID for this attempt.
"""

from __future__ import annotations

import hmac
import json
import re
import sys
from pathlib import Path
from urllib.parse import urlsplit

from .toutiao_subject import hash_toutiao_subject

_RULES_PATH = Path(getattr(sys, "_MEIPASS", Path(__file__).resolve().parent.parent)) / "app/publishers/platform_rules/toutiao-postsubmit.json"
_RULES = {
    "schema_version": 1,
    "platform": "toutiao",
    "rules_version": "2026-12-06.postsubmit1",
    "route": "/profile_v4/graphic/articles",
    "account_css": ".information a[href*='/c/user/']",
    "root_css": ".garr-container",
    "list_css": ".articles-contents .article-list",
    "row_css": ".article-card-wrap",
    "title_css": "a.title",
    "time_css": "span.label.create-time",
    "state_css": ".abstruct .byte-tag",
    "pager_css": ".byte-pagination",
    "active_page_css": ".byte-pagination-item.byte-pagination-item-active",
    "published_state": "已发布",
    "maximum_visible_rows": 10,
}
_ID = re.compile(r"[1-9][0-9]{0,31}\Z")
_HASH = re.compile(r"[0-9a-f]{64}\Z")
_ACCOUNT_PATH = re.compile(r"/c/user/([1-9][0-9]{0,31})/?\Z")
_POST_PATH = re.compile(r"/item/([1-9][0-9]{0,31})/?\Z")
_PREVIEW_POST_PATH = re.compile(r"/profile_v4/graphic/preview\?pgc_id=([1-9][0-9]{0,31})\Z")

# Selectors are substituted only after the exact pinned JSON contract is read.
# The script returns bounded in-memory fields and never retains a page capture.
_PROBE_JS = r"""() => {
  const visible = el => !!el && el.getClientRects().length > 0;
  const one = (root, css) => [...root.querySelectorAll(css)].filter(visible);
  const accounts = one(document, __ACCOUNT__);
  const roots = one(document, __ROOT__);
  const lists = roots.length === 1 ? one(roots[0], __LIST__) : [];
  const pagers = roots.length === 1 ? one(roots[0], __PAGER__) : [];
  const active = pagers.length === 1 ? one(pagers[0], __ACTIVE__) : [];
  const cards = lists.length === 1 ? one(lists[0], __ROW__) : [];
  const profile = accounts.length === 1 ? accounts[0].getAttribute('href') : '';
  let profilePath = '';
  try {
    const u = new URL(profile, location.href);
    if (u.protocol === 'https:' && ['toutiao.com', 'www.toutiao.com'].includes(u.host))
      profilePath = u.pathname;
  } catch (_) {}
  return {
    ready: document.readyState === 'complete',
    accounts: accounts.length, profile_path: profilePath,
    roots: roots.length, lists: lists.length, pagers: pagers.length,
    active: active.length, active_text: active.length === 1 ? (active[0].textContent || '').trim().slice(0, 4) : '',
    card_count: cards.length,
    rows: cards.slice(0, 11).map(card => {
      const titles = one(card, __TITLE__);
      const times = one(card, __TIME__);
      const states = one(card, __STATE__).filter(el =>
        ['已发布', '审核中', '未通过', '仅我可见'].includes((el.textContent || '').trim()));
      let postPath = '';
      if (titles.length === 1) {
        try {
          const u = new URL(titles[0].getAttribute('href') || '', location.href);
          if (u.protocol === 'https:' && ['toutiao.com', 'www.toutiao.com'].includes(u.host)) {
            postPath = u.pathname;
          } else if (
            u.protocol === 'https:'
            && u.host === 'mp.toutiao.com'
            && u.pathname.replace(/\/+$/, '') === '/profile_v4/graphic/preview'
          ) {
            const pgcIds = u.searchParams.getAll('pgc_id');
            if (pgcIds.length === 1 && /^[1-9][0-9]{0,31}$/.test(pgcIds[0]))
              postPath = `/profile_v4/graphic/preview?pgc_id=${pgcIds[0]}`;
          }
        } catch (_) {}
      }
      return {
        title_count: titles.length,
        title: titles.length === 1 ? (titles[0].textContent || '').trim().slice(0, 301) : '',
        time_count: times.length,
        time: times.length === 1 ? (times[0].textContent || '').trim().slice(0, 41) : '',
        state_count: states.length,
        state: states.length === 1 ? (states[0].textContent || '').trim().slice(0, 21) : '',
        post_path: postPath
      };
    })
  };
}"""
_REPLACEMENTS = {
    "__ACCOUNT__": "account_css", "__ROOT__": "root_css", "__LIST__": "list_css",
    "__PAGER__": "pager_css", "__ACTIVE__": "active_page_css", "__ROW__": "row_css",
    "__TITLE__": "title_css", "__TIME__": "time_css", "__STATE__": "state_css",
}

_V2_PROBE_JS = r"""() => {
  const visible = el => !!el && el.getClientRects().length > 0 &&
    getComputedStyle(el).display !== 'none' && getComputedStyle(el).visibility !== 'hidden';
  const accounts = [...document.querySelectorAll(__ACCOUNT__)].filter(visible);
  const cards = [...document.querySelectorAll(__ROW__)].filter(visible);
  const profilePaths = accounts.map(link => {
    try {
      const u = new URL(link.getAttribute('href') || '', location.href);
      return u.protocol === 'https:' && ['toutiao.com','www.toutiao.com'].includes(u.host)
        ? u.pathname : '';
    } catch (_) { return ''; }
  }).filter(Boolean);
  return {
    ready: document.readyState === 'complete', profile_paths: profilePaths,
    rows: cards.slice(0, 50).map(card => {
      const titles = [...card.querySelectorAll(__TITLE__)].filter(visible);
      const states = [...card.querySelectorAll(__STATE__)].filter(el => visible(el)
        && ['已发布','审核中','未通过','仅我可见'].includes((el.textContent || '').trim()));
      let postId = '';
      for (const link of card.querySelectorAll('a[href]')) {
        try {
          const u = new URL(link.getAttribute('href') || '', location.href);
          const item = u.pathname.match(/^\/item\/([1-9][0-9]{0,31})\/?$/);
          const pgc = u.pathname.replace(/\/+$/, '') === '/profile_v4/graphic/preview'
            ? u.searchParams.getAll('pgc_id') : [];
          const candidate = item ? item[1]
            : (pgc.length === 1 && /^[1-9][0-9]{0,31}$/.test(pgc[0]) ? pgc[0] : '');
          if (candidate) { postId = candidate; break; }
        } catch (_) {}
      }
      return {
        title_count: titles.length,
        title: titles.length === 1 ? (titles[0].textContent || '').trim().slice(0, 301) : '',
        state_count: states.length,
        state: states.length === 1 ? (states[0].textContent || '').trim().slice(0, 21) : '',
        post_id: postId,
      };
    })
  };
}"""


def _script() -> str:
    rules = json.loads(_RULES_PATH.read_text(encoding="utf-8"))
    if rules != _RULES or type(rules) is not dict:
        raise ValueError("Toutiao post-submit page rules unavailable")
    script = _PROBE_JS
    for token, key in _REPLACEMENTS.items():
        script = script.replace(token, json.dumps(rules[key]))
    return script


def _v2_script(rules: dict) -> str:
    specific = rules.get("platform_specific", {}) if isinstance(rules, dict) else {}
    replacements = {
        "__ACCOUNT__": specific.get("postsubmit_account_css"),
        "__ROW__": specific.get("postsubmit_row_css"),
        "__TITLE__": specific.get("postsubmit_title_css"),
        "__STATE__": specific.get("postsubmit_state_css"),
    }
    if any(not isinstance(value, str) or not value for value in replacements.values()):
        raise ValueError("Toutiao v2 post-submit page rules unavailable")
    script = _V2_PROBE_JS
    for token, value in replacements.items():
        script = script.replace(token, json.dumps(value))
    return script


def _route(url: object, v2_rules: dict | None = None) -> bool:
    if type(url) is not str:
        return False
    try:
        parsed = urlsplit(url)
    except ValueError:
        return False
    route = (
        v2_rules.get("routes", {}).get("articles_path")
        if isinstance(v2_rules, dict) else _RULES["route"]
    )
    return (isinstance(route, str) and parsed.scheme == "https"
            and parsed.netloc == "mp.toutiao.com"
            and parsed.path.rstrip("/") == route.rstrip("/") and not parsed.fragment)


def _matched(observation: object, subject_hash: str, post_id: str, title: str) -> bool:
    if type(observation) is not dict or observation.get("ready") is not True:
        return False
    if any(type(observation.get(key)) is not int or observation[key] != 1
           for key in ("accounts", "roots", "lists", "pagers", "active")):
        return False
    if observation.get("active_text") != "1":
        return False
    account_path = observation.get("profile_path")
    account_match = _ACCOUNT_PATH.fullmatch(account_path) if type(account_path) is str else None
    if not account_match or not hmac.compare_digest(hash_toutiao_subject(account_match.group(1)), subject_hash):
        return False
    rows = observation.get("rows")
    count = observation.get("card_count")
    if (type(count) is not int or not 1 <= count <= _RULES["maximum_visible_rows"]
            or type(rows) is not list or len(rows) != count):
        return False
    ids: set[str] = set()
    matches = 0
    for row in rows:
        if type(row) is not dict or any(type(row.get(key)) is not int or row[key] != 1
                                        for key in ("title_count", "time_count", "state_count")):
            return False
        row_title, row_state, row_time, path = (row.get(key) for key in
                                               ("title", "state", "time", "post_path"))
        if (type(row_title) is not str or not row_title.strip() or len(row_title) > 300
                or type(row_state) is not str or not row_state.strip() or len(row_state) > 20
                or type(row_time) is not str or not row_time.strip() or len(row_time) > 40
                or type(path) is not str):
            return False
        item_match = _POST_PATH.fullmatch(path)
        preview_match = None if item_match else _PREVIEW_POST_PATH.fullmatch(path)
        post_match = item_match or preview_match
        if not post_match:
            return False
        row_id = post_match.group(1)
        if row_id in ids:
            return False
        ids.add(row_id)
        allowed_states = ("审核中",) if preview_match else (_RULES["published_state"], "审核中")
        if row_id == post_id and row_title == title and row_state in allowed_states:
            matches += 1
    return matches == 1


def _matched_v2(
    observation: object, subject_hash: str, post_id: str, title: str,
    *, accept_review_pending: bool = True,
) -> bool:
    """Match only this attempt's row; unrelated cards and pager state are irrelevant."""
    if type(observation) is not dict or observation.get("ready") is not True:
        return False
    profiles = observation.get("profile_paths")
    if not isinstance(profiles, list) or not profiles:
        return False
    subjects: set[str] = set()
    for path in profiles:
        match = _ACCOUNT_PATH.fullmatch(path) if type(path) is str else None
        if not match:
            return False
        subjects.add(hash_toutiao_subject(match.group(1)))
    if len(subjects) != 1 or not hmac.compare_digest(next(iter(subjects)), subject_hash):
        return False
    rows = observation.get("rows")
    if not isinstance(rows, list) or not rows:
        return False
    matches = 0
    for row in rows:
        if not isinstance(row, dict):
            continue
        row_title = row.get("title")
        row_state = row.get("state")
        row_id = row.get("post_id")
        if post_id:
            if row_id != post_id:
                continue
        elif row_title != title:
            continue
        if (
            row.get("title_count") == 1
            and row.get("state_count") == 1
            and isinstance(row_title, str)
            and bool(row_title.strip())
            and row_state in (
                {"已发布", "审核中"} if accept_review_pending else {"已发布"}
            )
            and (not row_id or _ID.fullmatch(row_id))
        ):
            matches += 1
    return matches == 1


async def classify_first_page(
    page: object, *, subject_hash: str, post_id: str, title: str,
    v2_rules: dict | None = None,
) -> bool:
    """Accept only an unchanged loaded first page with this attempt's exact post."""
    if (not _route(getattr(page, "url", None), v2_rules) or type(subject_hash) is not str
            or not _HASH.fullmatch(subject_hash) or type(post_id) is not str
            or not _ID.fullmatch(post_id) or type(title) is not str or not title.strip()):
        return False
    try:
        if v2_rules is not None:
            script = _v2_script(v2_rules)
            accept_review_pending = bool(
                v2_rules.get("policies", {}).get(
                    "accept_review_pending_as_success", False,
                )
            )
            first = await page.evaluate(script)
            if not _matched_v2(
                first, subject_hash, post_id, title,
                accept_review_pending=accept_review_pending,
            ) or not _route(
                getattr(page, "url", None), v2_rules,
            ):
                return False
            second = await page.evaluate(script)
            return _matched_v2(
                second, subject_hash, post_id, title,
                accept_review_pending=accept_review_pending,
            ) and _route(
                getattr(page, "url", None), v2_rules,
            )
        script = _script()
        first = await page.evaluate(script)
        if not _matched(first, subject_hash, post_id, title) or not _route(getattr(page, "url", None)):
            return False
        second = await page.evaluate(script)
        return first == second and _matched(second, subject_hash, post_id, title) and _route(getattr(page, "url", None))
    except Exception:
        return False
