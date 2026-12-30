"""Read a Zhihu account's stable ID without exposing profile data in logs."""

from __future__ import annotations

import asyncio
import hashlib
import re
from typing import Any


# A normal Zhihu person's ``id`` is an opaque 32-character hexadecimal value.
# ``name`` and ``url_token`` are deliberately never accepted as substitutes.
_PERSON_ID = re.compile(r"[0-9a-f]{32}\Z")
_READ_ME_ID_JS = r"""async () => {
    if (location.protocol !== 'https:' ||
        !['www.zhihu.com', 'zhuanlan.zhihu.com'].includes(location.hostname)) return '';
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 8000);
    try {
        const response = await fetch('https://www.zhihu.com/api/v4/me', {
            credentials: 'include', cache: 'no-store', redirect: 'error',
            signal: controller.signal,
        });
        if (response.status !== 200 || !response.ok || response.redirected ||
            new URL(response.url).origin !== 'https://www.zhihu.com' ||
            new URL(response.url).pathname !== '/api/v4/me' ||
            !(response.headers.get('content-type') || '').toLowerCase().includes('application/json')) return '';
        const data = await response.json();
        return data && typeof data.id === 'string' ? data.id : '';
    } catch (_) {
        return '';
    } finally {
        clearTimeout(timer);
    }
}"""


async def read_zhihu_subject(page: Any) -> str:
    """Return only a validated raw person ID to the local caller, or empty."""
    for attempt in range(2):
        try:
            candidate = await page.evaluate(_READ_ME_ID_JS)
        except Exception:  # noqa: BLE001: never forward page/API errors or account data
            candidate = ""
        if isinstance(candidate, str) and _PERSON_ID.fullmatch(candidate):
            return candidate
        if attempt == 0:
            await asyncio.sleep(0.3)
    return ""


def hash_zhihu_subject(subject: str) -> str:
    """Match geo-server's platform-scoped subject hash for a verified ID."""
    if not isinstance(subject, str) or not _PERSON_ID.fullmatch(subject):
        return ""
    return hashlib.sha256(b"zhihu\x00" + subject.encode("ascii")).hexdigest()
