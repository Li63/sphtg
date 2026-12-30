"""线上发布的人工介入控制，按会话注册、按执行上下文隔离。"""

from __future__ import annotations

import asyncio
import inspect
import math
import time
from collections.abc import Callable
from contextvars import ContextVar, Token
from typing import Any, Literal

from .errors import ErrorCode, UnknownError
from .viewer import registry as viewer_registry

PUBLISH_VIEWER_PREFIX = "publish:"


def publish_viewer_session_id(session_id: str) -> str:
    """Namespace publish viewer sessions so numeric login/manual IDs cannot collide."""
    sid = (session_id or "").strip()
    if not sid:
        return ""
    if sid.startswith(PUBLISH_VIEWER_PREFIX):
        return sid
    return f"{PUBLISH_VIEWER_PREFIX}{sid}"


class InterventionError(Exception):
    def __init__(self, detail: str) -> None:
        super().__init__(detail)
        self.detail = detail


class InterventionTimeoutError(UnknownError):
    code = ErrorCode.UNKNOWN

    def __init__(self, message: str = "人工介入超时，已中止发布") -> None:
        super().__init__(message)


class InterventionGate:
    def __init__(
        self,
        session_id: str,
        attempt_id: str = "",
        allow_manual_intervention: bool = False,
        max_intervention_seconds: float = 600.0,
        clock: Callable[[], float] = time.monotonic,
    ) -> None:
        self.session_id = session_id
        self.viewer_session_id = publish_viewer_session_id(session_id)
        self.attempt_id = attempt_id
        self.allow_manual_intervention = allow_manual_intervention
        self.max_intervention_seconds = max_intervention_seconds
        self.state: Literal["running", "paused", "locked"] = "running"
        self.changed = asyncio.Event()
        self._clock = clock
        self._paused_at: float | None = None
        self._paused_total = 0.0
        self._timed_out = False
        self._resume = asyncio.Event()
        self._resume.set()

    @property
    def paused_seconds(self) -> float:
        if self._paused_at is None:
            return self._paused_total
        return self._paused_total + (self._clock() - self._paused_at)

    def active_time(self) -> float:
        """Monotonic clock excluding accumulated manual-intervention pause time."""
        return self._clock() - self.paused_seconds

    @property
    def remaining_intervention_seconds(self) -> int:
        if self._timed_out:
            return 0
        return max(0, math.ceil(self.max_intervention_seconds - self.paused_seconds))

    def _set_readonly(self, readonly: bool) -> None:
        session = viewer_registry.get(self.viewer_session_id)
        if session is not None:
            session.set_readonly(readonly)

    def _check_control(self) -> None:
        if not self.allow_manual_intervention:
            raise InterventionError("intervention_not_allowed")
        if self.state == "locked":
            raise InterventionError("final_submit_locked")
        if self._timed_out:
            raise InterventionError("intervention_timeout")

    def _finish_pause(self, *, locked: bool = False, expired: bool = False) -> None:
        if self._paused_at is not None:
            self._paused_total = self.paused_seconds
            self._paused_at = None
            expired = expired or self._paused_total >= self.max_intervention_seconds
        self._timed_out = self._timed_out or expired
        self.state = "locked" if locked else "running"
        self._set_readonly(True)
        self._resume.set()
        self.changed.set()

    def pause(self) -> None:
        self._check_control()
        if self.paused_seconds >= self.max_intervention_seconds:
            self._finish_pause(expired=True)
            raise InterventionError("intervention_timeout")
        if self.state != "paused":
            self._paused_at = self._clock()
            self.state = "paused"
            self._resume = asyncio.Event()
            self.changed.set()
        self._set_readonly(False)

    def resume(self) -> None:
        self._check_control()
        if self.state == "running":
            self._set_readonly(True)
            return
        self._finish_pause()
        if self._timed_out:
            raise InterventionError("intervention_timeout")

    def lock(self) -> None:
        if self.state != "locked":
            self._finish_pause(locked=True)

    async def wait_if_paused(self) -> None:
        while self.state == "paused":
            remaining = self.max_intervention_seconds - self.paused_seconds
            resume = self._resume
            try:
                await asyncio.wait_for(resume.wait(), timeout=remaining)
            except asyncio.TimeoutError:
                if not resume.is_set():
                    self._finish_pause(expired=True)
        if self._timed_out:
            raise InterventionTimeoutError()


class _Registry:
    def __init__(self) -> None:
        self._gates: dict[str, InterventionGate] = {}

    def put(self, gate: InterventionGate) -> None:
        self._gates[gate.session_id] = gate

    def get(self, session_id: str) -> InterventionGate | None:
        return self._gates.get(session_id)

    def drop(self, session_id: str) -> None:
        self._gates.pop(session_id, None)


intervention_registry = _Registry()
_current_gate: ContextVar[InterventionGate | None] = ContextVar("intervention_gate", default=None)


def set_current_gate(gate: InterventionGate) -> Token:
    return _current_gate.set(gate)


def reset_current_gate(token: Token) -> None:
    _current_gate.reset(token)


def get_current_gate() -> InterventionGate | None:
    return _current_gate.get()


async def wait_if_paused() -> None:
    gate = get_current_gate()
    if gate is not None:
        await gate.wait_if_paused()


def active_time() -> float:
    """Return monotonic time minus manual-intervention pause duration."""
    gate = get_current_gate()
    if gate is not None:
        return gate.active_time()
    return time.monotonic()


_PROXY_CHILD_ATTRS = frozenset({
    "keyboard", "mouse", "touchscreen", "main_frame", "first", "last",
})
_PROXY_CHILD_METHODS = frozenset({
    "locator", "frame_locator", "get_by_alt_text", "get_by_label",
    "get_by_placeholder", "get_by_role", "get_by_test_id", "get_by_text",
    "get_by_title", "nth", "filter", "and_", "or_", "frame",
})
_PROXY_ASYNC_CHILD_METHODS = frozenset({
    "query_selector", "query_selector_all", "element_handle",
    "all", "wait_for_selector", "content_frame",
})
_PROXY_PASSTHROUGH_COROS = frozenset({
    "close", "is_closed", "screenshot", "content", "title",
})


def unwrap_intervention_proxy(obj: Any) -> Any:
    """Return the underlying Playwright object if wrapped by _PauseAwareProxy."""
    while isinstance(obj, _PauseAwareProxy):
        obj = object.__getattribute__(obj, "_target")
    return obj


def same_target(a: Any, b: Any) -> bool:
    """Identity comparison safe across _PauseAwareProxy wrappers."""
    return unwrap_intervention_proxy(a) is unwrap_intervention_proxy(b)


def _wrap_child_result(res: Any, gate: InterventionGate) -> Any:
    if res is None or isinstance(res, _PauseAwareProxy):
        return res
    if isinstance(res, list):
        return [_wrap_child_result(item, gate) for item in res]
    return _PauseAwareProxy(res, gate)


class _PauseAwareProxy:
    """Lightweight proxy around Playwright Page/Locator/ElementHandle/Keyboard/Mouse.

    Before any automated async browser operation (click, fill, type, press,
    goto, evaluate, set_input_files, wait_for_*, etc.), waits on the active
    InterventionGate so publishers cannot fight the operator during pause.
    """

    def __init__(self, target: Any, gate: InterventionGate) -> None:
        object.__setattr__(self, "_target", target)
        object.__setattr__(self, "_gate", gate)

    def __eq__(self, other: Any) -> bool:
        return unwrap_intervention_proxy(self) == unwrap_intervention_proxy(other)

    def __hash__(self) -> int:
        return hash(unwrap_intervention_proxy(self))

    def __getattr__(self, name: str) -> Any:
        target = object.__getattribute__(self, "_target")
        gate = object.__getattribute__(self, "_gate")
        attr = getattr(target, name)

        if name in _PROXY_CHILD_ATTRS and attr is not None:
            return _PauseAwareProxy(attr, gate)

        if name in _PROXY_CHILD_METHODS and callable(attr):
            def _child_wrapper(*args: Any, **kwargs: Any) -> Any:
                res = attr(*args, **kwargs)
                return _wrap_child_result(res, gate)
            return _child_wrapper

        if name == "frames" and isinstance(attr, list):
            return [_PauseAwareProxy(f, gate) for f in attr]

        if callable(attr) and name not in _PROXY_PASSTHROUGH_COROS:
            wrap_result = name in _PROXY_ASYNC_CHILD_METHODS
            if inspect.iscoroutinefunction(attr):
                async def _async_wrapper(*args: Any, **kwargs: Any) -> Any:
                    await gate.wait_if_paused()
                    res = await attr(*args, **kwargs)
                    return _wrap_child_result(res, gate) if wrap_result else res
                return _async_wrapper

            def _maybe_async_wrapper(*args: Any, **kwargs: Any) -> Any:
                # Some Playwright/mock methods return an awaitable without being
                # declared `async def`. Wait before awaiting if the result is awaitable.
                async def _run() -> Any:
                    await gate.wait_if_paused()
                    res = attr(*args, **kwargs)
                    if inspect.isawaitable(res):
                        res = await res
                    return _wrap_child_result(res, gate) if wrap_result else res

                if gate.state == "paused" or wrap_result:
                    return _run()
                return attr(*args, **kwargs)

            # Only wrap sync-returning callables that might be Playwright async wrappers
            # (e.g. AsyncMock or bound C/generated coroutine methods); preserve plain sync helpers.
            if inspect.iscoroutinefunction(getattr(attr, "__call__", None)):
                return _maybe_async_wrapper

        return attr

    def __setattr__(self, name: str, value: Any) -> None:
        setattr(object.__getattribute__(self, "_target"), name, value)


def wrap_page_for_intervention(page: Any, gate: InterventionGate) -> Any:
    if not gate.allow_manual_intervention:
        return page
    return _PauseAwareProxy(page, gate)
