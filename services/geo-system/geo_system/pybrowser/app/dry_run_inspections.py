"""Bounded local inspection of a completed Douyin dry-run editor.

The viewer stays read-only. Closing the inspection destroys its browser context
before the Go account-operation lease may be released.
"""

from __future__ import annotations

import asyncio
from dataclasses import dataclass
from typing import Any

from .viewer import registry as viewer_registry

_MAX_AGE_SECONDS = 20 * 60  # Go closes at 15 minutes; this covers Go failure.


@dataclass
class _Inspection:
    page: Any
    pool: Any
    lease: Any
    expiry: asyncio.Task[None] | None = None
    closing: bool = False


class InspectionRegistry:
    def __init__(self) -> None:
        self._lock = asyncio.Lock()
        self._items: dict[str, _Inspection] = {}

    async def retain(self, inspection_id: str, page: Any, pool: Any, lease: Any) -> None:
        async with self._lock:
            if inspection_id in self._items:
                raise ValueError("inspection already exists")
            item = _Inspection(page=page, pool=pool, lease=lease)
            self._items[inspection_id] = item
            item.expiry = asyncio.create_task(self._expire(inspection_id))

    async def _expire(self, inspection_id: str) -> None:
        await asyncio.sleep(_MAX_AGE_SECONDS)
        while True:
            try:
                if await self.close(inspection_id):
                    return
            except Exception:
                # Keep the lease registered so a failed context teardown can
                # be retried rather than exposing the account to another job.
                pass
            await asyncio.sleep(30)

    async def close(self, inspection_id: str) -> bool:
        async with self._lock:
            item = self._items.get(inspection_id)
            if item is None or item.closing:
                return False
            item.closing = True
        viewer_registry.drop(inspection_id)
        try:
            try:
                await item.page.close()
            except Exception:
                # Context destruction below is the authoritative cleanup.
                pass
            # discard closes the context; release would leave its draft state in
            # the warm pool and could attach it to a later account operation.
            await item.pool.discard(item.lease)
        except BaseException:
            async with self._lock:
                item.closing = False
            raise
        async with self._lock:
            self._items.pop(inspection_id, None)
        if item.expiry is not None and item.expiry is not asyncio.current_task():
            item.expiry.cancel()
        return True

    async def close_all(self) -> None:
        async with self._lock:
            ids = list(self._items)
        for inspection_id in ids:
            await self.close(inspection_id)


registry = InspectionRegistry()
