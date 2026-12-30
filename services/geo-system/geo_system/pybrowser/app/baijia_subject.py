"""Bind a Baijiahao editor to one observed, authenticated author.

The page's own authenticated response is preferred. If absent, one same-origin
read may recover identity before writing only when the page UID, strict author
payload, and system account name agree. Raw values never enter diagnostics.
"""

from __future__ import annotations

import asyncio
import hashlib
import hmac
import inspect
import secrets
import re
import unicodedata
from typing import Any
from urllib.parse import parse_qs, urlsplit


_UID = re.compile(r"[0-9a-f]{32}\Z")
_SUBJECT = re.compile(r"(?:[0-9a-f]{32}\.[0-9a-f]{64}|bjh2\.[0-9]{16})\Z")
_EDITOR_PATH = "/builder/rc/edit"
_MODE_READY_WAIT_SECONDS = 3.0
_UID_READY_WAIT_SECONDS = 8.0
_AUTHOR_READY_WAIT_SECONDS = 8.0
_READ_EDITOR_UID_JS = r"""() => {
  if (location.protocol !== 'https:' || location.hostname !== 'baijiahao.baidu.com' ||
      location.pathname !== '/builder/rc/edit' ||
      new URLSearchParams(location.search).get('type') !== 'news' ||
      location.hash || window.isCorpAccount !== false) return '';
  const id = window.user_id;
  return typeof id === 'string' && /^[0-9a-f]{32}$/i.test(id)
    ? id.toLowerCase() : '';
}"""

# The editor may omit isCorpAccount entirely. This read is used only after the
# same-origin author profile has proven that no proxy or matrix account exists.
_READ_EDITOR_UID_UNSET_MODE_JS = _READ_EDITOR_UID_JS.replace(
    "window.isCorpAccount !== false",
    "(window.isCorpAccount !== false && window.isCorpAccount !== undefined && window.isCorpAccount !== null)",
)

_READ_EDITOR_UID_CATEGORY_JS = r"""() => {
  if (location.protocol !== 'https:' || location.hostname !== 'baijiahao.baidu.com' ||
      location.pathname !== '/builder/rc/edit' ||
      new URLSearchParams(location.search).get('type') !== 'news' || location.hash)
    return 'response_uid_route_changed';
  if (window.isCorpAccount === true) return 'response_uid_corp_mode';
  if (window.isCorpAccount !== false && window.isCorpAccount != null)
    return 'response_uid_mode_other';
  const id = window.user_id;
  if (id === undefined || id === null || id === '') return 'response_uid_missing';
  if (typeof id !== 'string') return 'response_uid_type';
  if (!/^[0-9a-f]{32}$/i.test(id)) return 'response_uid_shape';
  return 'response_uid_unconfirmed';
}"""


_FETCH_EDITOR_PROFILE_JS = r"""async () => {
  const route = location.href;
  const routeUrl = new URL(route);
  if (routeUrl.protocol !== 'https:' ||
      routeUrl.hostname !== 'baijiahao.baidu.com' ||
      routeUrl.pathname !== '/builder/rc/edit' ||
      routeUrl.searchParams.get('type') !== 'news' || routeUrl.hash) {
    return {state: 'route_unconfirmed'};
  }
  const accountMode = window.isCorpAccount;
  if (accountMode === true) return {state: 'account_mode_corp'};
  if (accountMode === undefined || accountMode === null) {
    return {state: 'account_mode_missing'};
  }
  if (accountMode !== false) return {state: 'account_mode_other'};
  const uidBefore = window.user_id;
  if (uidBefore === undefined || uidBefore === null || uidBefore === '')
    return {state: 'uid_missing'};
  if (typeof uidBefore !== 'string') return {state: 'uid_type'};
  if (!/^[0-9a-f]{32}$/i.test(uidBefore)) return {state: 'uid_shape'};
  // The editor's own profile request uses this page-generated token header.
  // A cookie-only fetch returns a business rejection even on a valid account.
  const auth = window.__BJH__INIT__AUTH__;
  if (typeof auth !== 'string' || auth.length < 10 || auth.length > 4096)
    return {state: 'response_invalid'};
  try {
    const response = await fetch('/user-ui/cms/settingInfo', {
      method: 'GET', credentials: 'include', cache: 'no-store',
      redirect: 'error', headers: {token: auth}
    });
    const responseUrl = new URL(response.url);
    if (!response.ok || response.redirected ||
        responseUrl.protocol !== 'https:' ||
        responseUrl.hostname !== 'baijiahao.baidu.com' ||
        responseUrl.pathname !== '/user-ui/cms/settingInfo') {
      return {state: 'response_invalid'};
    }
    const payload = await response.json();
    if (location.href !== route) return {state: 'page_changed'};
    const data = payload && typeof payload.data === 'object' ? payload.data : {};
    return {
      state: 'ok', uidBefore, uidAfter: window.user_id,
      payload: {
        errno: payload && payload.errno,
        data: {
          name: data.name,
          proxy_list: Array.isArray(data.proxy_list) &&
            data.proxy_list.length === 0 ? [] : null,
          proxy_info: Array.isArray(data.proxy_info) &&
            data.proxy_info.length === 0 ? [] : null,
          new_uc_id: data.new_uc_id
        }
      }
    };
  } catch (_) {
    return {state: 'response_invalid'};
  }
}"""

_FETCH_EDITOR_PROFILE_UNSET_MODE_JS = _FETCH_EDITOR_PROFILE_JS.replace(
    """if (accountMode === undefined || accountMode === null) {
    return {state: 'account_mode_missing'};
  }
  if (accountMode !== false) return {state: 'account_mode_other'};""",
    """if (accountMode !== undefined && accountMode !== null)
    return {state: 'account_mode_other'};""",
)
assert _FETCH_EDITOR_PROFILE_UNSET_MODE_JS != _FETCH_EDITOR_PROFILE_JS


# This probe is diagnostic only. It never returns an identifier or an author name
# and cannot produce a subject accepted by the publishing gate.
_PROBE_MISSING_UID_JS = r"""async (expectedName) => {
  const start = location.href;
  const route = new URL(start);
  if (route.protocol !== 'https:' || route.hostname !== 'baijiahao.baidu.com' ||
      route.pathname !== '/builder/rc/edit' ||
      route.searchParams.get('type') !== 'news' || route.hash)
    return 'baijia_subject_route_unconfirmed';
  if (window.isCorpAccount === true) return 'baijia_subject_account_mode_corp';
  if (window.isCorpAccount !== false && window.isCorpAccount != null)
    return 'baijia_subject_account_mode_other';
  const auth = window.__BJH__INIT__AUTH__;
  if (typeof auth !== 'string' || auth.length < 10 || auth.length > 4096)
    return 'baijia_subject_uid_missing_auth_absent';
  const read = async () => {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 3000);
    try {
      const response = await fetch('/user-ui/cms/settingInfo', {
        method: 'GET', credentials: 'include', cache: 'no-store',
        redirect: 'error', signal: controller.signal,
        headers: {token: auth}
      });
      const endpoint = new URL(response.url);
      if (!response.ok || response.redirected || endpoint.protocol !== 'https:' ||
          endpoint.hostname !== 'baijiahao.baidu.com' ||
          endpoint.pathname !== '/user-ui/cms/settingInfo')
        return {state: 'unavailable'};
      try { return {state: 'ok', payload: await response.json()}; }
      catch (_) { return {state: 'invalid'}; }
    } catch (_) { return {state: 'unavailable'}; }
    finally { clearTimeout(timer); }
  };
  const first = await read();
  const second = await read();
  if (location.href !== start) return 'baijia_subject_page_changed';
  if (first.state === 'unavailable' || second.state === 'unavailable')
    return 'baijia_subject_uid_missing_probe_unavailable';
  if (first.state !== 'ok' || second.state !== 'ok')
    return 'baijia_subject_uid_missing_probe_invalid';
  if (!first.payload || !second.payload ||
      typeof first.payload !== 'object' || typeof second.payload !== 'object')
    return 'baijia_subject_uid_missing_probe_invalid';
  if (![0, '0'].includes(first.payload.errno) ||
      ![0, '0'].includes(second.payload.errno))
    return 'baijia_subject_uid_missing_probe_rejected';
  const a = first.payload.data, b = second.payload.data;
  if (!a || !b || typeof a !== 'object' || typeof b !== 'object')
    return 'baijia_subject_payload_invalid';
  const proxy = (d) => Array.isArray(d.proxy_list) && Array.isArray(d.proxy_info) &&
      typeof d.new_uc_id === 'number';
  if (!proxy(a) || !proxy(b)) return 'baijia_subject_profile_proxy_unconfirmed';
  if (a.proxy_list.length || a.proxy_info.length ||
      b.proxy_list.length || b.proxy_info.length ||
      a.new_uc_id !== 0 || b.new_uc_id !== 0)
    return 'baijia_subject_profile_proxy_present';
  const norm = (v) => typeof v === 'string' ? v.normalize('NFC').trim() : '';
  if (!norm(a.name) || !norm(b.name)) return 'baijia_subject_payload_invalid';
  if (norm(a.name) !== norm(expectedName) || norm(b.name) !== norm(expectedName))
    return 'baijia_subject_name_mismatch';
  const values = (d) => {
    const user = d.user && typeof d.user === 'object' ? d.user : {};
    return [
      ['user_id', d.user_id], ['uid', d.uid], ['id', d.id],
      ['nested_user_id', user.user_id], ['nested_uid', user.uid], ['nested_id', user.id]
    ].filter(([, v]) => v !== undefined && v !== null && v !== '');
  };
  const va = values(a), vb = values(b);
  if (!va.length || !vb.length) return 'baijia_subject_profile_candidate_missing';
  if (va.length !== 1 || vb.length !== 1) return 'baijia_subject_profile_candidate_ambiguous';
  if (typeof va[0][1] !== 'string' || typeof vb[0][1] !== 'string')
    return 'baijia_subject_profile_candidate_type';
  if (!/^[0-9a-f]{32}$/i.test(va[0][1]) || !/^[0-9a-f]{32}$/i.test(vb[0][1]))
    return 'baijia_subject_profile_candidate_shape';
  if (va[0][0] !== vb[0][0] || va[0][1] !== vb[0][1])
    return 'baijia_subject_profile_candidate_changed';
  return 'baijia_subject_profile_candidate_stable_' + va[0][0];
}"""


# One bounded, read-only same-origin refresh for a settled editor whose initial
# profile response became unbound during SPA redirects or history.replaceState.
# The response body is drained and discarded in JS; author proof still flows
# exclusively through Playwright _on_request -> _on_response -> _capture.
_REFRESH_SETTLED_EDITOR_AUTHOR_JS = r"""async () => {
  const route = location.href;
  const routeUrl = new URL(route);
  const types = routeUrl.searchParams.getAll('type');
  if (routeUrl.protocol !== 'https:' ||
      routeUrl.hostname !== 'baijiahao.baidu.com' ||
      routeUrl.pathname !== '/builder/rc/edit' ||
      types.length !== 1 || types[0] !== 'news' ||
      routeUrl.hash) {
    return false;
  }
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 5000);
  const options = {
    method: 'GET',
    credentials: 'include',
    cache: 'no-store',
    redirect: 'error',
    signal: controller.signal,
  };
  const auth = window.__BJH__INIT__AUTH__;
  if (typeof auth === 'string' && auth.trim().length > 0 && auth.length <= 4096) {
    options.headers = {token: auth};
  }
  try {
    const response = await fetch('https://baijiahao.baidu.com/user-ui/cms/settingInfo', options);
    // Drain and discard the body in JS so Chromium finishes buffering the
    // response for Playwright's passive observer without exposing any data.
    if (response && typeof response.arrayBuffer === 'function') {
      await response.arrayBuffer();
    } else if (response && typeof response.text === 'function') {
      await response.text();
    }
    return location.href === route && Boolean(response && response.ok && !response.redirected);
  } catch (_) {
    return false;
  } finally {
    clearTimeout(timer);
  }
}"""


async def _evaluate_main_world(page: Any, script: str) -> Any:
    """Evaluate in the page's main world when Patchright's isolated_context exists."""
    evaluate = page.evaluate
    try:
        params = inspect.signature(evaluate).parameters
    except (TypeError, ValueError):
        params = {}
    if "isolated_context" in params:
        return await evaluate(script, isolated_context=False)
    return await evaluate(script)


def _editor_url(value: Any) -> bool:
    if not isinstance(value, str):
        return False
    try:
        parsed = urlsplit(value)
        return (
            parsed.scheme == "https"
            and parsed.netloc == "baijiahao.baidu.com"
            and parsed.path == _EDITOR_PATH
            and not parsed.fragment
            and parse_qs(parsed.query).get("type") == ["news"]
        )
    except ValueError:
        return False


def _profile_url(value: Any) -> bool:
    if not isinstance(value, str):
        return False
    try:
        parsed = urlsplit(value)
        return (
            parsed.scheme == "https"
            and parsed.netloc == "baijiahao.baidu.com"
            and parsed.path == "/user-ui/cms/settingInfo"
        )
    except ValueError:
        return False


def unique_baijiahao_editor_page(page: Any) -> Any | None:
    """Select exactly one editor tab in this isolated browser context."""
    try:
        context = page.context
        pages = context.pages if context is not None else [page]
        matching = [
            candidate for candidate in pages
            if not candidate.is_closed() and _editor_url(candidate.url)
        ]
        return matching[0] if len(matching) == 1 else None
    except Exception:  # noqa: BLE001 changed browser state cannot bind an author
        return None


def _author_name(payload: Any) -> str:
    if not isinstance(payload, dict):
        return ""
    errno = payload.get("errno")
    if type(errno) not in (int, str) or errno not in (0, "0"):
        return ""
    data = payload.get("data")
    if not isinstance(data, dict):
        return ""
    # Matrix/proxy accounts need a separately reviewed active-author signal.
    if data.get("proxy_list") != [] or data.get("proxy_info") != []:
        return ""
    new_uc_id = data.get("new_uc_id")
    if type(new_uc_id) is not int or new_uc_id != 0:
        return ""
    name = data.get("name")
    if not isinstance(name, str):
        return ""
    name = unicodedata.normalize("NFC", name).strip()
    if not 1 <= len(name) <= 120 or any(ord(ch) < 32 for ch in name):
        return ""
    return name


def _uid_failure_reason(value: Any) -> str:
    """Describe an invalid UID without retaining or exposing its value."""
    if value is None or value == "":
        return "uid_missing"
    if not isinstance(value, str):
        return "uid_type"
    if not _UID.fullmatch(value.lower()):
        return "uid_shape"
    return ""


def _response_candidate_signature(payload: Any, salt: bytes) -> tuple[str, str, str]:
    """Classify a profile candidate without retaining an ID or response body."""
    data = payload.get("data") if isinstance(payload, dict) else None
    if not isinstance(data, dict):
        return "missing", "", ""
    user = data.get("user") if isinstance(data.get("user"), dict) else {}
    fields = (
        ("user_id", data.get("user_id")), ("uid", data.get("uid")),
        ("id", data.get("id")),
        ("nested_user_id", user.get("user_id")),
        ("nested_uid", user.get("uid")), ("nested_id", user.get("id")),
    )
    candidates = [(key, value) for key, value in fields
                  if value is not None and value != ""]
    if not candidates:
        return "missing", "", ""
    if len(candidates) != 1:
        return "ambiguous", "", ""
    key, value = candidates[0]
    if not isinstance(value, str):
        return "type", "", ""
    if not _UID.fullmatch(value.lower()):
        return "shape", "", ""
    return "valid", key, hmac.new(salt, value.lower().encode("ascii"), hashlib.sha256).hexdigest()


class BaijiaSubjectObserver:
    """Bind only a first-party response requested by the current editor generation.

    A Page object survives full navigations and SPA route changes. Request
    initiation, response delivery, and the final read must all belong to the
    same main-frame generation and route; old responses never revive evidence.
    """

    def __init__(self, page: Any) -> None:
        self.page = page
        context = getattr(page, "context", None)
        self._emitter = context if callable(getattr(context, "on", None)) else page
        self._epoch = 0
        self._requests: dict[int, tuple[Any, int, str]] = {}
        self._names: set[str] = set()
        self._observed: set[tuple[int, int, str, str, str]] = set()
        self._invalid = False
        self._seen_request = False
        self._seen_response = False
        self._last_failure_reason = ""
        self._response_uid_missing_epoch = -1
        self._response_uid_missing_route = ""
        self._recovered_unset_mode = False
        self._response_profile_salt = secrets.token_bytes(32)
        self._response_profile_first: tuple[str, str, str, str] | None = None
        self._response_profile_count = 0
        self._response_profile_author_changed = False
        self._response_profile_candidate_changed = False
        self._settled_author_refresh_epoch = -1
        self._changed = asyncio.Event()
        self._tasks: set[asyncio.Task[None]] = set()
        self._watched_pages: dict[int, Any] = {}
        self._watch_page(page)
        for candidate in getattr(context, "pages", ()) if context is not None else ():
            self._watch_page(candidate)
        if self._emitter is not page:
            self._emitter.on("page", self._watch_page)
        self._emitter.on("request", self._on_request)
        self._emitter.on("response", self._on_response)

    def _watch_page(self, page: Any) -> None:
        if id(page) in self._watched_pages:
            return
        page.on("framenavigated", self._on_frame_navigated)
        self._watched_pages[id(page)] = page

    def _on_frame_navigated(self, frame: Any) -> None:
        try:
            page = frame.page
            if page is not self.page or frame is not page.main_frame:
                return
        except Exception:  # noqa: BLE001 uncertain frame must invalidate evidence
            pass
        self._epoch += 1
        self._requests.clear()
        self._names.clear()
        self._observed.clear()
        self._invalid = False
        self._seen_request = False
        self._seen_response = False
        self._last_failure_reason = ""
        self._response_uid_missing_epoch = -1
        self._response_uid_missing_route = ""
        self._recovered_unset_mode = False
        self._response_profile_salt = secrets.token_bytes(32)
        self._response_profile_first = None
        self._response_profile_count = 0
        self._response_profile_author_changed = False
        self._response_profile_candidate_changed = False
        self._changed.clear()

    def _on_request(self, request: Any) -> None:
        if not _profile_url(getattr(request, "url", "")):
            return
        try:
            page = request.frame.page
            self._watch_page(page)
            route = page.url
            if _editor_url(route):
                self._seen_request = True
                self._requests[id(request)] = (page, self._epoch, route)
        except Exception:  # noqa: BLE001 unbound request cannot authorize an author
            return

    def _on_response(self, response: Any) -> None:
        if not _profile_url(getattr(response, "url", "")):
            return
        self._seen_response = True
        ticket = self._requests.pop(id(getattr(response, "request", None)), None)
        if ticket is None:
            return
        task = asyncio.create_task(self._capture(response, ticket))
        self._tasks.add(task)
        task.add_done_callback(self._tasks.discard)

    async def _capture(self, response: Any, ticket: tuple[Any, int, str]) -> None:
        page, epoch, route = ticket
        if epoch != self._epoch or page.url != route:
            return
        try:
            if response.frame.page is not page or not 200 <= int(response.status) < 300:
                self._invalid = True
                self._last_failure_reason = "response_http_invalid"
                self._changed.set()
                return
            try:
                payload = await response.json()
            except Exception:
                self._invalid = True
                self._last_failure_reason = "response_unreadable"
                self._changed.set()
                return
            name = _author_name(payload)
            if epoch != self._epoch or page.url != route:
                return
            if not name:
                self._invalid = True
                self._last_failure_reason = "response_author_missing"
                self._changed.set()
                return
            self._record_response_profile(page, name, payload)
            # The author's authenticated response can arrive before the SPA
            # initializes window.user_id. Wait only for this loading state in
            # the same editor generation; every other UID failure stops now.
            loop = asyncio.get_running_loop()
            deadline = loop.time() + _UID_READY_WAIT_SECONDS
            while True:
                uid = await asyncio.wait_for(page.evaluate(
                    _READ_EDITOR_UID_UNSET_MODE_JS
                    if self._recovered_unset_mode else _READ_EDITOR_UID_JS
                ), timeout=3.0)
                if isinstance(uid, str) and _UID.fullmatch(uid):
                    break
                if epoch != self._epoch or page.url != route:
                    return
                category = await page.evaluate(_READ_EDITOR_UID_CATEGORY_JS)
                if category != "response_uid_missing" or loop.time() >= deadline:
                    break
                await asyncio.sleep(min(0.25, deadline - loop.time()))
            if epoch != self._epoch or page.url != route:
                return
            if not isinstance(uid, str) or not _UID.fullmatch(uid):
                self._invalid = True
                category = await page.evaluate(_READ_EDITOR_UID_CATEGORY_JS)
                self._last_failure_reason = (
                    category if category in {
                        "response_uid_route_changed", "response_uid_corp_mode",
                        "response_uid_mode_other", "response_uid_missing",
                        "response_uid_type", "response_uid_shape",
                        "response_uid_unconfirmed",
                    } else "response_uid_unconfirmed"
                )
                if self._last_failure_reason == "response_uid_missing":
                    self._response_uid_missing_epoch = epoch
                    self._response_uid_missing_route = route
                self._changed.set()
                return
            self._names.add(name)
            self._observed.add((epoch, id(page), route, uid, name))
            self._changed.set()
        except Exception:  # noqa: BLE001 no raw response reaches diagnostics
            if epoch == self._epoch and page.url == route:
                self._invalid = True
                self._last_failure_reason = "response_unreadable"
                self._changed.set()

    def _record_response_profile(self, page: Any, name: str, payload: Any) -> None:
        if page is not self.page:
            return
        # _author_name has already proved errno, name, and empty proxy/matrix
        # state. Keep only digests and fixed field categories for diagnostics.
        profile = (
            hmac.new(self._response_profile_salt, name.encode("utf-8"), hashlib.sha256).hexdigest(),
            *_response_candidate_signature(payload, self._response_profile_salt),
        )
        if self._response_profile_first is None:
            self._response_profile_first = profile
        else:
            self._response_profile_author_changed |= (
                profile[0] != self._response_profile_first[0]
            )
            self._response_profile_candidate_changed |= (
                profile[1:] != self._response_profile_first[1:]
            )
        self._response_profile_count = min(2, self._response_profile_count + 1)

    def captured_response_profile_category(
        self, page: Any, expected_name: str,
    ) -> str:
        """Classify same-generation passive responses; never authorize writing."""
        if self._last_failure_reason not in {"uid_missing", "response_uid_missing"}:
            return ""
        prefix = "baijia_subject_response_profile_"
        if not _editor_url(getattr(page, "url", "")):
            return prefix + "route_changed"
        if unique_baijiahao_editor_page(page) is not page:
            return prefix + "editor_ambiguous"
        if page is not self.page:
            return prefix + "page_mismatch"
        if self._response_profile_first is None:
            return prefix + "missing"
        author_hash, kind, key, _ = self._response_profile_first
        if self._response_profile_author_changed:
            return prefix + "author_changed"
        expected = unicodedata.normalize("NFC", expected_name or "").strip()
        author_mismatch = not expected or author_hash != hmac.new(
            self._response_profile_salt, expected.encode("utf-8"), hashlib.sha256
        ).hexdigest()
        if author_mismatch:
            # This remains diagnostic only. A renamed account may expose a
            # stable first-party candidate even though the stored label differs.
            # Never let the category alone authorize an editor write.
            suffix = (
                "changed" if self._response_profile_candidate_changed else
                kind if kind != "valid" else
                "stable" if self._response_profile_count >= 2 else "single"
            )
            return prefix + "author_mismatch_candidate_" + suffix
        # All captured profiles passed _author_name, which requires no proxy or
        # matrix account. One response cannot prove a stable candidate ID.
        if self._response_profile_candidate_changed:
            return prefix + "candidate_changed"
        if kind != "valid":
            return prefix + "candidate_" + kind
        count = "stable" if self._response_profile_count >= 2 else "single"
        return prefix + "candidate_" + count + "_" + key

    def authenticated_author_matches(self, page: Any, name: str) -> bool:
        """Match a current editor-owned response without requiring the missing UID."""
        if (page is not self.page or unique_baijiahao_editor_page(page) is not page
                or not _editor_url(getattr(page, "url", ""))
                or self._last_failure_reason not in {"", "response_uid_missing"}
                or (self._invalid and self._last_failure_reason != "response_uid_missing")
                or self._response_profile_first is None
                or self._response_profile_author_changed):
            return False
        normalized = unicodedata.normalize("NFC", name or "").strip()
        if not normalized:
            return False
        digest = hmac.new(
            self._response_profile_salt, normalized.encode("utf-8"), hashlib.sha256
        ).hexdigest()
        return hmac.compare_digest(self._response_profile_first[0], digest)

    async def wait_authenticated_author_present(
        self, page: Any, timeout: float | None = None,
    ) -> bool:
        """Require an editor-owned author response before opening settings."""
        wait_s = _AUTHOR_READY_WAIT_SECONDS if timeout is None else timeout
        loop = asyncio.get_running_loop()
        deadline = loop.time() + max(0.0, wait_s)
        while True:
            if (page is self.page and unique_baijiahao_editor_page(page) is page
                    and _editor_url(getattr(page, "url", ""))
                    and self._response_profile_first is not None
                    and not self._response_profile_author_changed
                    and self._last_failure_reason in {"", "response_uid_missing"}):
                return True
            if loop.time() >= deadline or not _editor_url(getattr(page, "url", "")):
                return False
            await asyncio.sleep(min(0.1, deadline - loop.time()))

    async def wait_authenticated_author(
        self, page: Any, name: str, timeout: float | None = None,
    ) -> bool:
        # The existing wait_result must not wake before UID validation. Poll
        # this v2-only author proof independently while _capture waits for UID.
        wait_s = _AUTHOR_READY_WAIT_SECONDS if timeout is None else timeout
        loop = asyncio.get_running_loop()
        deadline = loop.time() + max(0.0, wait_s)
        while True:
            if self.authenticated_author_matches(page, name):
                return True
            if loop.time() >= deadline or not _editor_url(getattr(page, "url", "")):
                return False
            await asyncio.sleep(min(0.1, deadline - loop.time()))

    async def refresh_settled_editor_author(self, page: Any) -> bool:
        """Trigger at most one read-only author fetch for a settled editor generation.

        Eligible only when SPA redirects or history.replaceState left this
        unique editor tab without a bound author response (``response_unbound``
        or ``request_missing``). Never manufactures author evidence; proof must
        still flow through Playwright ``_on_request`` -> ``_on_response`` ->
        ``_capture`` -> ``_author_name``.
        """
        if (
            page is not self.page
            or unique_baijiahao_editor_page(page) is not page
            or not _editor_url(getattr(page, "url", ""))
            or self._response_profile_first is not None
            or self._invalid
            or self._settled_author_refresh_epoch == self._epoch
            or self.stable_author_failure_reason(page) not in {"response_unbound", "request_missing"}
        ):
            return False
        epoch, route = self._epoch, page.url
        self._settled_author_refresh_epoch = epoch
        try:
            ok = await asyncio.wait_for(
                _evaluate_main_world(page, _REFRESH_SETTLED_EDITOR_AUTHOR_JS),
                timeout=8.0,
            )
        except Exception:  # noqa: BLE001 passive observer remains sole authority
            return False
        if epoch != self._epoch or getattr(page, "url", "") != route:
            return False
        if not ok:
            # Yield once so any already-queued non-2xx passive _capture task
            # records response_http_invalid before diagnostics classify failure.
            await asyncio.sleep(0)
            return False
        return True

    def stable_author_failure_reason(self, page: Any, expected_name: str = "") -> str:
        """Classify why editor-side authenticated author evidence was not confirmed.

        Returns only a fixed, content-free category; never exposes raw author
        names, IDs, or response payloads.
        """
        if not _editor_url(getattr(page, "url", "")):
            return "route_changed"
        if page is not self.page or unique_baijiahao_editor_page(page) is not page:
            return "page_ambiguous"
        if self._response_profile_author_changed:
            return "author_changed"
        if (self._last_failure_reason not in {"", "response_uid_missing"}
                or (self._invalid and self._last_failure_reason != "response_uid_missing")):
            return "response_rejected"
        if self._response_profile_first is None:
            if self._seen_response:
                return "response_unbound"
            if self._seen_request:
                return "response_missing"
            return "request_missing"
        if expected_name:
            normalized = unicodedata.normalize("NFC", expected_name).strip()
            if not normalized:
                return "name_mismatch"
            digest = hmac.new(
                self._response_profile_salt, normalized.encode("utf-8"), hashlib.sha256
            ).hexdigest()
            if not hmac.compare_digest(self._response_profile_first[0], digest):
                return "name_mismatch"
        return "unconfirmed"

    async def result(self, page: Any | None = None) -> tuple[str, str]:
        """Return (opaque subject, verified author name), or empty evidence."""
        if self._tasks:
            await asyncio.gather(*tuple(self._tasks), return_exceptions=True)
        current = page or self.page
        epoch = self._epoch
        route = getattr(current, "url", "")
        if self._invalid or len(self._names) != 1 or not _editor_url(route):
            return "", ""
        try:
            uid = await asyncio.wait_for(
                current.evaluate(
                    _READ_EDITOR_UID_UNSET_MODE_JS
                    if self._recovered_unset_mode else _READ_EDITOR_UID_JS
                ), timeout=3.0,
            )
        except Exception:  # noqa: BLE001 browser errors cannot authorize a subject
            return "", ""
        if epoch != self._epoch or getattr(current, "url", "") != route:
            return "", ""
        if not isinstance(uid, str) or not _UID.fullmatch(uid):
            return "", ""
        name = next(iter(self._names))
        if (epoch, id(current), route, uid, name) not in self._observed:
            return "", ""
        name_hash = hashlib.sha256(name.encode("utf-8")).hexdigest()
        return f"{uid}.{name_hash}", name

    async def wait_result(self, page: Any, timeout: float = 4.0) -> tuple[str, str]:
        """Wait once for the editor's own in-flight author response."""
        result = await self.result(page)
        if result[0] or self._invalid or not _editor_url(getattr(page, "url", "")):
            return result
        try:
            await asyncio.wait_for(self._changed.wait(), timeout=max(0.0, timeout))
        except asyncio.TimeoutError:
            return "", ""
        return await self.result(page)

    def failure_reason(self, page: Any) -> str:
        """Return one bounded category; never expose an author or response."""
        if self._last_failure_reason:
            return self._last_failure_reason
        if not _editor_url(getattr(page, "url", "")):
            return "page_changed"
        if self._invalid:
            return "response_invalid"
        if len(self._names) > 1:
            return "author_ambiguous"
        if self._seen_request and not self._seen_response:
            return "response_missing"
        if self._seen_response:
            return "evidence_unbound"
        return "request_missing"

    def can_prewrite_uid_refresh(self, page: Any) -> bool:
        """Permit only the page generation with its own missing-UID response."""
        return (
            page is self.page
            and self._last_failure_reason == "response_uid_missing"
            and self._response_uid_missing_epoch == self._epoch
            and self._response_uid_missing_route == getattr(page, "url", "")
            and unique_baijiahao_editor_page(page) is page
        )

    async def probe_missing_uid(self, page: Any, expected_name: str) -> str:
        """Read only fixed profile categories; never turn a probe into authority."""
        if (
            unique_baijiahao_editor_page(page) is not page
            or not _editor_url(getattr(page, "url", ""))
        ):
            return ""
        epoch, route = self._epoch, page.url
        try:
            result = await asyncio.wait_for(
                page.evaluate(_PROBE_MISSING_UID_JS, expected_name), timeout=8.0
            )
        except Exception:  # noqa: BLE001 diagnostics cannot affect the gate
            return ""
        if epoch != self._epoch or page.url != route:
            return "baijia_subject_page_changed"
        return result if result in {
            "baijia_subject_route_unconfirmed",
            "baijia_subject_account_mode_corp",
            "baijia_subject_account_mode_other",
            "baijia_subject_uid_missing_probe_unavailable",
            "baijia_subject_uid_missing_auth_absent",
            "baijia_subject_uid_missing_probe_invalid",
            "baijia_subject_uid_missing_probe_rejected",
            "baijia_subject_payload_invalid",
            "baijia_subject_page_changed",
            "baijia_subject_name_mismatch",
            "baijia_subject_profile_proxy_present",
            "baijia_subject_profile_proxy_unconfirmed",
            "baijia_subject_profile_candidate_missing",
            "baijia_subject_profile_candidate_ambiguous",
            "baijia_subject_profile_candidate_type",
            "baijia_subject_profile_candidate_shape",
            "baijia_subject_profile_candidate_changed",
            "baijia_subject_profile_candidate_stable_user_id",
            "baijia_subject_profile_candidate_stable_uid",
            "baijia_subject_profile_candidate_stable_id",
            "baijia_subject_profile_candidate_stable_nested_user_id",
            "baijia_subject_profile_candidate_stable_nested_uid",
            "baijia_subject_profile_candidate_stable_nested_id",
        } else ""

    async def recover_authenticated_subject(
        self, page: Any, expected_name: str
    ) -> tuple[str, str]:
        """One strict same-origin read before any field write.

        The page UID, first-party author response and system account name must
        agree in one editor generation. A prior invalid response cannot be
        bypassed by this read.
        """
        if self._invalid or self._names or unique_baijiahao_editor_page(page) is not page:
            return "", ""
        expected = unicodedata.normalize("NFC", expected_name).strip()
        if not expected or not _editor_url(getattr(page, "url", "")):
            self._last_failure_reason = "page_changed"
            return "", ""
        epoch, route = self._epoch, page.url
        # The editor can expose the account mode before its UID. Poll only
        # these two loading states; a confirmed corporate/matrix mode or any
        # other response remains a terminal identity failure.
        loop = asyncio.get_running_loop()
        mode_deadline = loop.time() + _MODE_READY_WAIT_SECONDS
        uid_deadline = loop.time() + _UID_READY_WAIT_SECONDS
        while True:
            try:
                evidence = await asyncio.wait_for(
                    page.evaluate(_FETCH_EDITOR_PROFILE_JS), timeout=8.0
                )
            except Exception:  # noqa: BLE001 no raw response reaches diagnostics
                self._last_failure_reason = "response_invalid"
                return "", ""
            if epoch != self._epoch or page.url != route:
                self._last_failure_reason = "page_changed"
                return "", ""
            state = evidence.get("state") if isinstance(evidence, dict) else ""
            if state in {"uid_missing", "uid_type", "uid_shape", "uid_unconfirmed"} and loop.time() < uid_deadline:
                await asyncio.sleep(min(0.25, uid_deadline - loop.time()))
                continue
            if state != "account_mode_missing":
                break
            remaining = mode_deadline - loop.time()
            if remaining <= 0:
                break
            await asyncio.sleep(min(0.25, remaining))
        recovered_unset_mode = bool(
            isinstance(evidence, dict)
            and evidence.get("state") == "account_mode_missing"
        )
        if recovered_unset_mode:
            # A missing mode flag is not an author identity. The alternate
            # read still requires a stable editor UID and the exact first-
            # party profile with empty proxy lists and the configured name.
            try:
                self._recovered_unset_mode = True
                while True:
                    evidence = await asyncio.wait_for(
                        page.evaluate(_FETCH_EDITOR_PROFILE_UNSET_MODE_JS), timeout=8.0
                    )
                    if epoch != self._epoch or page.url != route:
                        self._recovered_unset_mode = False
                        self._last_failure_reason = "page_changed"
                        return "", ""
                    if (not isinstance(evidence, dict)
                            or evidence.get("state") not in {
                                "uid_missing", "uid_type", "uid_shape", "uid_unconfirmed"
                            }
                            or loop.time() >= uid_deadline):
                        break
                    await asyncio.sleep(min(0.25, uid_deadline - loop.time()))
            except Exception:  # noqa: BLE001 unbound profile cannot authorize writing
                self._recovered_unset_mode = False
                self._last_failure_reason = "response_invalid"
                return "", ""
            if epoch != self._epoch or page.url != route:
                self._recovered_unset_mode = False
                self._last_failure_reason = "page_changed"
                return "", ""
            # The active fetch and any concurrent page request both go through
            # the passive observer. A conflicting author must not be hidden.
            if self._tasks:
                await asyncio.gather(*tuple(self._tasks), return_exceptions=True)
        if not isinstance(evidence, dict) or evidence.get("state") != "ok":
            state = evidence.get("state") if isinstance(evidence, dict) else ""
            self._last_failure_reason = (
                state if state in {
                    "page_changed", "route_unconfirmed",
                    "account_mode_corp", "account_mode_missing",
                    "account_mode_other", "uid_missing", "uid_type",
                    "uid_shape", "uid_unconfirmed",
                } else "response_invalid"
            )
            return "", ""
        uid_before, uid_after = evidence.get("uidBefore"), evidence.get("uidAfter")
        uid_failure = _uid_failure_reason(uid_before) or _uid_failure_reason(uid_after)
        if uid_failure:
            self._last_failure_reason = uid_failure
            return "", ""
        if uid_before.lower() != uid_after.lower():
            self._last_failure_reason = "uid_changed"
            return "", ""
        name = _author_name(evidence.get("payload"))
        if not name:
            self._last_failure_reason = "payload_invalid"
            return "", ""
        if name != expected:
            self._last_failure_reason = "name_mismatch"
            return "", ""
        uid = uid_before.lower()
        if self._invalid or self._names.difference({name}) or any(
            observed != (epoch, id(page), route, uid, name)
            for observed in self._observed
        ):
            self._invalid = True
            self._last_failure_reason = "response_invalid"
            return "", ""
        self._recovered_unset_mode = recovered_unset_mode
        self._names.add(name)
        self._observed.add((epoch, id(page), route, uid, name))
        self._last_failure_reason = ""
        self._changed.set()
        return f"{uid}.{hashlib.sha256(name.encode('utf-8')).hexdigest()}", name

    def close(self) -> None:
        for event, listener in (
            ("request", self._on_request),
            ("response", self._on_response),
            ("page", self._watch_page),
        ):
            if event == "page" and self._emitter is self.page:
                continue
            try:
                self._emitter.remove_listener(event, listener)
            except Exception:  # noqa: BLE001 cleanup cannot affect credential state
                pass
        for page in self._watched_pages.values():
            try:
                page.remove_listener("framenavigated", self._on_frame_navigated)
            except Exception:  # noqa: BLE001 page may already be closed
                pass
        self._requests.clear()
        self._observed.clear()
        self._names.clear()
        self._changed.set()


def hash_baijiahao_subject(subject: str) -> str:
    """Match Go's platform-scoped digest; v2 omits mutable author names."""
    if not isinstance(subject, str) or not _SUBJECT.fullmatch(subject):
        return ""
    return hashlib.sha256(b"baijiahao\x00" + subject.encode("ascii")).hexdigest()
