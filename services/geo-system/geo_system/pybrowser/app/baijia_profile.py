"""Read-only Baijiahao author probe with a bounded, non-sensitive result."""

from __future__ import annotations

import asyncio
from typing import Any
from urllib.parse import urlsplit


_PROFILE_JS = r"""async () => {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 2500);
  try {
    const response = await fetch('/user-ui/cms/settingInfo', {
      credentials: 'include', cache: 'no-store', signal: controller.signal,
      headers: {'Accept': 'application/json'}
    });
    if (!response.ok) return {state: 'http_rejected'};
    let result;
    try { result = await response.json(); }
    catch (_) { return {state: 'invalid_response'}; }
    if (!result || typeof result !== 'object' || Array.isArray(result)) {
      return {state: 'invalid_response'};
    }
    const error = result.errno ?? result.code;
    if (error !== undefined && error !== null && ![0, '0', 200, '200'].includes(error)) {
      return {state: [10001401, '10001401', 401, '401'].includes(error)
        ? 'login_rejected' : 'business_rejected'};
    }
    const data = result.data && typeof result.data === 'object' ? result.data : result;
    const user = data.user && typeof data.user === 'object' ? data.user : {};
    const name = data.name || user.name || '';
    return typeof name === 'string' && name.trim()
      ? {state: 'found', name: name.trim().slice(0, 120)}
      : {state: 'missing_name'};
  } catch (_) {
    return {state: 'request_error'};
  } finally {
    clearTimeout(timer);
  }
}"""

_STATES = frozenset({
    "found", "http_rejected", "invalid_response", "login_rejected",
    "business_rejected", "missing_name", "request_error", "page_error",
    "ambiguous",
})


def _profile_name(value: Any) -> str:
    if not isinstance(value, dict):
        return ""
    error = value.get("errno", value.get("code"))
    if error is not None and error not in (0, "0", 200, "200"):
        return ""
    data = value.get("data") if isinstance(value.get("data"), dict) else value
    user = data.get("user") if isinstance(data.get("user"), dict) else {}
    name = data.get("name") or user.get("name") or ""
    return name.strip()[:120] if isinstance(name, str) else ""


class BaijiaAuthorObserver:
    """Capture the creator page's own authenticated profile response.

    Baijiahao can reject a new bare fetch while its own request succeeds with
    page-generated headers. Only one exact first-party endpoint is observed;
    response bodies are parsed in memory and never written to diagnostics.
    """

    def __init__(self, page: Any) -> None:
        self.page = page
        self.names: set[str] = set()
        self.tasks: set[asyncio.Task[None]] = set()
        self.page.on("response", self._on_response)

    def _on_response(self, response: Any) -> None:
        parsed = urlsplit(str(getattr(response, "url", "") or ""))
        if parsed.scheme != "https" or parsed.hostname != "baijiahao.baidu.com":
            return
        if parsed.path != "/user-ui/cms/settingInfo":
            return
        task = asyncio.create_task(self._capture(response))
        self.tasks.add(task)
        task.add_done_callback(self.tasks.discard)

    async def _capture(self, response: Any) -> None:
        try:
            if not 200 <= int(response.status) < 300:
                return
            name = _profile_name(await response.json())
            if name:
                self.names.add(name)
        except Exception:  # noqa: BLE001 - page may close or replace a request
            return

    async def result(self) -> tuple[str, str]:
        if self.tasks:
            await asyncio.gather(*tuple(self.tasks), return_exceptions=True)
        if len(self.names) > 1:
            return "", "ambiguous"
        if self.names:
            return next(iter(self.names)), "found"
        return "", "missing_name"

    def close(self) -> None:
        self.page.remove_listener("response", self._on_response)


async def probe_baijiahao_author(
    page: Any, observer: BaijiaAuthorObserver | None = None
) -> tuple[str, str]:
    """Return (nickname, fixed state); never return raw platform responses."""
    if observer is not None:
        name, state = await observer.result()
        if state in {"found", "ambiguous"}:
            return name, state
    try:
        value = await asyncio.wait_for(page.evaluate(_PROFILE_JS), timeout=4.0)
    except Exception:  # noqa: BLE001 - page may navigate during the read
        return "", "page_error"
    if not isinstance(value, dict):
        return "", "invalid_response"
    state = value.get("state")
    if state not in _STATES:
        return "", "invalid_response"
    if state != "found":
        return "", state
    name = value.get("name")
    if not isinstance(name, str) or not name.strip():
        return "", "invalid_response"
    return name.strip()[:120], "found"
