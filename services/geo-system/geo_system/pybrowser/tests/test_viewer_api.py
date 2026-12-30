"""Viewer WebSocket ready 握手回归测试（不启动真实浏览器）。"""

import asyncio

from starlette.websockets import WebSocketState

from app.api import viewer as viewer_api


class FakeWebSocket:
    def __init__(self) -> None:
        self.headers = {"authorization": "Bearer test-token"}
        self.query_params = {}
        self.client_state = WebSocketState.CONNECTED
        self.events: list[tuple[str, object]] = []

    async def accept(self) -> None:
        self.events.append(("accept", None))

    async def send_json(self, payload: object) -> None:
        self.events.append(("json", payload))

    async def close(self, code: int = 1000) -> None:
        self.events.append(("close", code))
        self.client_state = WebSocketState.DISCONNECTED


class FakeSession:
    readonly = False
    page = object()

    @staticmethod
    def viewable() -> bool:
        return True


def test_viewer_sends_ready_before_bridge(monkeypatch):
    ws = FakeWebSocket()
    session = FakeSession()
    bridge_started_after: list[list[tuple[str, object]]] = []

    class FakeBridge:
        def __init__(self, *_args, **_kwargs) -> None:
            assert _kwargs["session"] is session

        async def run(self) -> str:
            bridge_started_after.append(list(ws.events))
            return "client_closed"

    monkeypatch.setattr(viewer_api, "token_ok", lambda _token: True)
    monkeypatch.setattr(viewer_api.registry, "get", lambda _session_id: session)
    monkeypatch.setattr(viewer_api, "ScreencastBridge", FakeBridge)

    asyncio.run(viewer_api.viewer_ws(ws, "42"))

    assert ws.events[0] == ("accept", None)
    assert ws.events[1] == ("json", {"type": "status", "status": "viewer_ready"})
    assert bridge_started_after[0][1] == ws.events[1]


def test_viewer_not_ready_closes_with_1013(monkeypatch):
    ws = FakeWebSocket()
    monkeypatch.setattr(viewer_api, "token_ok", lambda _token: True)
    monkeypatch.setattr(viewer_api.registry, "get", lambda _session_id: None)

    asyncio.run(viewer_api.viewer_ws(ws, "missing"))

    assert ws.events == [("accept", None), ("close", 1013)]
