"""viewer 会话注册表:session_id → page 句柄。

对应 Go selfmedia.Service.sessionPages(sessID → *rod.Page)+ GetSessionPage。
login.py(交互式登录)/ 未来的 metric、publish-watch 把就绪的 page 注册进来,
api/viewer.py 的 WS 端点按 session_id 取出 page 跑 ScreencastBridge。

命门(对齐 Go login.go 注释):page 必须在 Navigate 之前就注册(先暴露 about:blank),
否则 viewer WS 早连时取到 None → 前端无限重连黑屏。所以 register 与 page 创建同刻发生,
Navigate 慢/失败都不影响 viewer 可连。

单事件循环内访问,无需锁(asyncio 协作式调度);跨 task 的增删都在 await 点之间原子完成。
"""

from __future__ import annotations

from collections.abc import Callable
from dataclasses import dataclass, field
from typing import TYPE_CHECKING

from ..logging import get_logger

if TYPE_CHECKING:
    from playwright.async_api import Page

_log = get_logger("viewer.sessions")


@dataclass
class ViewerSession:
    """一个可被 viewer 连接的会话:持 page 句柄 + 只读标志。"""

    session_id: str
    page: "Page"
    readonly: bool = False  # True=发布旁观(只推帧不收输入);False=交互式登录
    _mode_listeners: set[Callable[[bool], None]] = field(
        default_factory=set, init=False, repr=False, compare=False,
    )

    def add_mode_listener(self, listener: Callable[[bool], None]) -> None:
        self._mode_listeners.add(listener)

    def remove_mode_listener(self, listener: Callable[[bool], None]) -> None:
        self._mode_listeners.discard(listener)

    def set_readonly(self, readonly: bool) -> bool:
        if self.readonly == readonly:
            return False
        self.readonly = readonly
        for listener in tuple(self._mode_listeners):
            try:
                listener(readonly)
            except Exception:
                _log.warning("viewer mode listener failed")
        return True

    def viewable(self) -> bool:
        """page 仍可用(未关闭)→ 允许 viewer 连接(对应 Go GetSessionPage != nil)。"""
        return self.page is not None and not self.page.is_closed()


class _Registry:
    def __init__(self) -> None:
        self._sessions: dict[str, ViewerSession] = {}

    def put(self, session: ViewerSession) -> None:
        self._sessions[session.session_id] = session

    def get(self, session_id: str) -> ViewerSession | None:
        return self._sessions.get(session_id)

    def drop(self, session_id: str) -> None:
        self._sessions.pop(session_id, None)

    def ids(self) -> list[str]:
        return list(self._sessions.keys())


# 进程级单例注册表。
registry = _Registry()
