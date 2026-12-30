"""Read-only authenticated-shell checks shared by desktop credential validation.

The desktop handoff must prove that an injected bundle works from the real cloud
egress without entering an editor or performing a write.  A cookie-name check by
itself is insufficient because expired cookies remain present, while a DOM check
by itself can mistake a public/login shell for an authenticated console.
"""

from __future__ import annotations

import asyncio
import math
from collections.abc import Collection
from typing import TYPE_CHECKING
from urllib.parse import urlsplit

from ..errors import PlatformDownError

if TYPE_CHECKING:
    from playwright.async_api import Page


async def check_authenticated_shell(
    page: "Page",
    *,
    url: str,
    platform_name: str,
    auth_cookie_names: Collection[str],
    login_url_markers: Collection[str],
    login_texts: Collection[str],
    shell_selectors: Collection[str],
    shell_texts: Collection[str],
    challenge_texts: Collection[str] = (),
    settle_seconds: float = 2.0,
    max_wait_seconds: float = 12.0,
    poll_seconds: float = 1.0,
    navigate: bool = True,
    stable_shell_polls: int = 1,
) -> bool:
    """Return true only when cookie, route and authenticated UI all agree.

    The helper performs navigation and DOM reads only.  It never clicks, opens a
    publishing editor, submits content or sends a platform/API request itself.
    """
    response = None
    if navigate:
        try:
            response = await page.goto(url, wait_until="commit", timeout=30000)
            try:
                await page.wait_for_load_state("domcontentloaded", timeout=15000)
            except Exception:  # noqa: BLE001 - SPA load events are best effort
                pass
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError(f"打开{platform_name}验活页面失败", detail=str(exc)) from exc
    await asyncio.sleep(max(0.0, settle_seconds))

    status = (response.status if response else 0) or 0
    if status >= 400:
        raise PlatformDownError(f"{platform_name}验活页面或代理出口不可用", detail=f"status={status}")

    # Creator consoles are SPAs. A valid credential can reach the authenticated
    # route before its shell is rendered, especially through an enterprise
    # proxy. A one-shot DOM read used to turn that normal loading window into an
    # `expired` result. Poll for a bounded period and keep authentication
    # failures (redirect/login prompt/missing cookie) distinct from an
    # inconclusive shell timeout.
    interval = max(0.1, float(poll_seconds))
    attempts = max(1, int(math.ceil(max(0.0, float(max_wait_seconds)) / interval)))
    last_signal: dict | None = None
    credential_present = False
    stable_shell_count = 0
    stable_document_start: float | None = None
    expected_host = (urlsplit(url).hostname or "").lower()
    for attempt in range(attempts):
        current_url = str(page.url or "").lower()
        if any(str(marker).lower() in current_url for marker in login_url_markers):
            return False
        if (urlsplit(current_url).hostname or "").lower() != expected_host:
            raise PlatformDownError(f"{platform_name}后台跳转到未知页面")

        try:
            cookies = await page.context.cookies([url]) if auth_cookie_names else []
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError(f"{platform_name}登录凭据无法读取", detail=type(exc).__name__) from exc
        present_names = {
            str(cookie.get("name", ""))
            for cookie in cookies
            if isinstance(cookie, dict) and str(cookie.get("value", "")).strip()
        }
        credential_present = not auth_cookie_names or bool(present_names.intersection(auth_cookie_names))

        try:
            signal = await page.evaluate(
                r"""(args) => {
                  const body = (document.body && document.body.innerText || '').trim();
                  const hasText = (values) => values.some((value) => body.includes(value));
                  const hasSelector = args.shellSelectors.some((selector) => {
                    try {
                      const node = document.querySelector(selector);
                      if (!node) return false;
                      const rect = node.getBoundingClientRect();
                      return rect.width > 0 && rect.height > 0;
                    } catch (_) { return false; }
                  });
                  return {
                    hasBody: !!body,
                    loginPrompt: hasText(args.loginTexts),
                    challenge: hasText(args.challengeTexts),
                    creatorShell: hasSelector || hasText(args.shellTexts),
                    documentStart: performance.timeOrigin,
                  };
                }""",
                {
                    "loginTexts": list(login_texts),
                    "challengeTexts": list(challenge_texts),
                    "shellSelectors": list(shell_selectors),
                    "shellTexts": list(shell_texts),
                },
            )
        except Exception:  # noqa: BLE001 - renderer may still be replacing the document
            signal = None

        if isinstance(signal, dict):
            last_signal = signal
            if signal.get("challenge"):
                raise PlatformDownError(f"{platform_name}云端出口触发安全验证")
            if signal.get("loginPrompt"):
                return False
            if credential_present and signal.get("hasBody") and signal.get("creatorShell"):
                if stable_shell_polls <= 1:
                    return True
                document_start = signal.get("documentStart")
                if isinstance(document_start, (int, float)) and math.isfinite(document_start):
                    if stable_document_start == float(document_start):
                        stable_shell_count += 1
                    else:
                        stable_document_start = float(document_start)
                        stable_shell_count = 1
                    if stable_shell_count >= stable_shell_polls:
                        return True
                else:
                    stable_shell_count = 0
                    stable_document_start = None
            else:
                stable_shell_count = 0
                stable_document_start = None
        else:
            stable_shell_count = 0
            stable_document_start = None

        if attempt + 1 < attempts:
            await asyncio.sleep(interval)

    if not credential_present:
        return False
    if isinstance(last_signal, dict) and last_signal.get("loginPrompt"):
        return False
    raise PlatformDownError(f"{platform_name}后台页面未完成加载")
