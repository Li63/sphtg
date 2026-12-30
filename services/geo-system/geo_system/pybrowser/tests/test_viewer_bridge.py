"""ScreencastBridge 0712 改造的控制流单测(不需真浏览器)。

覆盖三块(见 screencast.py 头注释「0712 性能改造 + popup 跟随」):
  A. 帧发送 latest-wins 单槽:WS 慢时新帧覆盖未发出的旧帧,绝不无界积压;
  B. 输入队列合并保序:连续 move 只留最新、连续 wheel 累加 delta,down/up/key 绝不丢且保序;
  C. _frame_json 手拼与 json.dumps 协议等价;
  D. popup 跟随:context 新页出现整桥切换,popup 关闭切回存活页,主页面关闭停桥,
     readonly 旁观不启用跟随。

真实 CDP/chromium 时序无法在单测环境验证,与 test_editor_stall_reload 同立场:
stub 掉浏览器依赖,只作控制流回归护栏。
"""

import asyncio
import json
import os

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.viewer.screencast import ScreencastBridge, ViewerOpts  # noqa: E402
from app.viewer.sessions import ViewerSession  # noqa: E402


class FakeCDPSession:
    def __init__(self) -> None:
        self.calls: list[tuple[str, dict]] = []
        self.handlers: dict[str, object] = {}
        self.detached = False

    async def send(self, method: str, params: dict | None = None):
        self.calls.append((method, params or {}))
        return {}

    def on(self, event: str, cb) -> None:
        self.handlers[event] = cb

    async def detach(self) -> None:
        self.detached = True

    def sent(self, method: str) -> bool:
        return any(m == method for m, _ in self.calls)


class FakeContext:
    def __init__(self) -> None:
        self.pages: list["FakePage"] = []
        self.handlers: dict[str, object] = {}
        self.cdp_sessions: list[FakeCDPSession] = []

    async def new_cdp_session(self, page: "FakePage") -> FakeCDPSession:
        s = FakeCDPSession()
        self.cdp_sessions.append(s)
        return s

    def on(self, event: str, cb) -> None:
        self.handlers[event] = cb


class FakePage:
    def __init__(self, ctx: FakeContext, url: str = "https://om.qq.com/main") -> None:
        self.context = ctx
        self.url = url
        self.closed = False
        self.handlers: dict[str, object] = {}
        ctx.pages.append(self)

    def is_closed(self) -> bool:
        return self.closed

    def on(self, event: str, cb) -> None:
        self.handlers[event] = cb

    async def evaluate(self, *_a, **_k):
        return {}


class FakeWS:
    """send_text 记录 + 可注入延迟;receive_text 永久挂起(输入用 _enqueue_input 直灌)。"""

    def __init__(self, send_delay: float = 0.0) -> None:
        self.sent: list[str] = []
        self.send_delay = send_delay
        self.closed = False

    async def send_text(self, text: str) -> None:
        if self.send_delay:
            await asyncio.sleep(self.send_delay)
        self.sent.append(text)

    async def receive_text(self) -> str:
        await asyncio.Event().wait()  # 测试里不走 WS 输入路径
        return ""

    async def close(self) -> None:
        self.closed = True


def _mk_bridge(readonly: bool = False, send_delay: float = 0.0):
    ctx = FakeContext()
    page = FakePage(ctx)
    ws = FakeWS(send_delay=send_delay)
    bridge = ScreencastBridge(page, ws, ViewerOpts(), readonly=readonly)
    return bridge, page, ctx, ws


def _frame(msg_data: str) -> dict:
    return {"type": "frame", "data": msg_data, "device_width": 1280, "device_height": 1000,
            "scale": 1.0, "offset_top": 0.0}


# ── C. _frame_json 协议等价 ────────────────────────────────────────────────────


def test_frame_json_equals_dumps():
    msg = {"type": "frame", "data": "aGVsbG8+Lw==", "device_width": 1280,
           "device_height": 1000, "scale": 1.5, "offset_top": 0.0}
    hand = json.loads(ScreencastBridge._frame_json(msg))
    ref = json.loads(json.dumps({"type": "frame", **{k: msg[k] for k in
                                 ("data", "device_width", "device_height", "scale", "offset_top")}}))
    assert hand == ref


# ── A. 帧 latest-wins ─────────────────────────────────────────────────────────


def test_frame_sender_latest_wins():
    async def main():
        bridge, _page, _ctx, ws = _mk_bridge(send_delay=0.05)
        # 三帧连续入槽:发送协程只应发出最新一帧(f3)。
        bridge._enqueue_frame(_frame("f1"))
        bridge._enqueue_frame(_frame("f2"))
        bridge._enqueue_frame(_frame("f3"))
        task = asyncio.create_task(bridge._frame_sender_loop())
        await asyncio.sleep(0.08)  # > 一次发送耗时
        # 慢发送期间又来两帧:f4 被 f5 覆盖。
        bridge._enqueue_frame(_frame("f4"))
        bridge._enqueue_frame(_frame("f5"))
        await asyncio.sleep(0.12)
        bridge._stop.set()
        task.cancel()
        datas = [json.loads(t)["data"] for t in ws.sent]
        assert datas == ["f3", "f5"], datas

    asyncio.run(main())


# ── B. 输入合并 + 保序 ─────────────────────────────────────────────────────────


def test_mode_listeners_only_receive_changes_and_isolate_failures():
    session = ViewerSession("watch", FakePage(FakeContext()), readonly=True)
    modes = []

    def broken(readonly):
        raise RuntimeError("disconnected")

    session.add_mode_listener(broken)
    session.add_mode_listener(modes.append)
    assert not session.set_readonly(True)
    assert session.set_readonly(False)
    assert not session.set_readonly(False)
    session.remove_mode_listener(modes.append)
    assert session.set_readonly(True)
    assert modes == [False]


async def test_live_mode_switch_notifies_and_revokes_pending_input():
    page = FakePage(FakeContext())
    session = ViewerSession("watch", page, readonly=True)
    ws = FakeWS()
    incoming = asyncio.Queue()
    statuses = asyncio.Queue()
    receiving = asyncio.Event()
    dispatched = asyncio.Queue()

    async def receive():
        receiving.set()
        message = await incoming.get()
        if message is None:
            raise ConnectionError
        return json.dumps(message)

    async def send(raw):
        message = json.loads(raw)
        if message["type"] == "status":
            statuses.put_nowait(message)

    async def input_text(text):
        receiving.clear()
        incoming.put_nowait({"type": "text", "text": text})
        await asyncio.wait_for(receiving.wait(), 1)

    async def dispatch(message):
        dispatched.put_nowait(message["text"])

    ws.receive_text = receive
    ws.send_text = send
    bridge = ScreencastBridge(page, ws, session=session)
    bridge._dispatch_text = dispatch
    task = asyncio.create_task(bridge.run())
    try:
        await asyncio.wait_for(receiving.wait(), 1)
        await input_text("blocked")
        assert not bridge._input_q and dispatched.empty()
        session.set_readonly(False)
        assert await asyncio.wait_for(statuses.get(), 1) == {
            "type": "status", "status": "mode_changed", "readonly": False,
        }
        await input_text("manual")
        assert await asyncio.wait_for(dispatched.get(), 1) == "manual"
        bridge._enqueue_input({"type": "text", "text": "stale"})
        session.set_readonly(True)
        assert not bridge._input_q
        assert await asyncio.wait_for(statuses.get(), 1) == {
            "type": "status", "status": "mode_changed", "readonly": True,
        }
        await bridge._handle_input({"type": "text", "text": "direct"})
        bridge._enqueue_input({"type": "text", "text": "queued"})
        await input_text("blocked again")
        assert not bridge._input_q and dispatched.empty()
        incoming.put_nowait(None)
        assert await asyncio.wait_for(task, 1) == "client_closed"
        session.set_readonly(False)
        await asyncio.sleep(0)
        assert statuses.empty()
    finally:
        task.cancel()
        await asyncio.gather(task, return_exceptions=True)


def test_input_coalesce_moves_and_wheel():
    async def main():
        bridge, _page, _ctx, _ws = _mk_bridge()
        mv = lambda x: {"type": "mouse", "action": "move", "x": x, "y": 1}  # noqa: E731
        bridge._enqueue_input(mv(1))
        bridge._enqueue_input(mv(2))
        bridge._enqueue_input(mv(3))
        assert len(bridge._input_q) == 1 and bridge._input_q[0]["x"] == 3
        bridge._enqueue_input({"type": "mouse", "action": "down", "x": 3, "y": 1})
        bridge._enqueue_input(mv(4))
        bridge._enqueue_input(mv(5))
        assert [m.get("action") for m in bridge._input_q] == ["move", "down", "move"]
        assert bridge._input_q[-1]["x"] == 5
        # wheel 合并:delta 累加,坐标取最新。
        bridge._input_q.clear()
        bridge._enqueue_input({"type": "wheel", "x": 1, "y": 1, "delta_x": 0, "delta_y": 100})
        bridge._enqueue_input({"type": "wheel", "x": 2, "y": 2, "delta_x": 0, "delta_y": 150})
        assert len(bridge._input_q) == 1
        assert bridge._input_q[0]["delta_y"] == 250 and bridge._input_q[0]["x"] == 2
        # down/up/key 绝不合并。
        bridge._input_q.clear()
        bridge._enqueue_input({"type": "key", "action": "down", "key": "a"})
        bridge._enqueue_input({"type": "key", "action": "down", "key": "b"})
        assert len(bridge._input_q) == 2

    asyncio.run(main())


def test_input_dispatch_preserves_order_and_drains_late_arrivals():
    async def main():
        bridge, _page, _ctx, _ws = _mk_bridge()
        seen: list[str] = []

        async def record(m):
            seen.append(f"{m.get('type')}:{m.get('action', '')}")

        bridge._handle_input = record
        task = asyncio.create_task(bridge._input_dispatch_loop())
        bridge._enqueue_input({"type": "mouse", "action": "down"})
        bridge._enqueue_input({"type": "mouse", "action": "up"})
        await asyncio.sleep(0.02)
        bridge._enqueue_input({"type": "key", "action": "down"})  # 消费后到达也不得丢
        await asyncio.sleep(0.02)
        bridge._stop.set()
        task.cancel()
        assert seen == ["mouse:down", "mouse:up", "key:down"], seen

    asyncio.run(main())


# ── D. popup 跟随 ─────────────────────────────────────────────────────────────


def test_popup_switch_then_close_switches_back():
    async def main():
        bridge, home, ctx, _ws = _mk_bridge()
        assert await bridge._attach(home)
        assert bridge._follow_popups
        cdp_home = bridge._cdp
        assert cdp_home.sent("Page.startScreencast")

        popup = FakePage(ctx, url="https://graph.qq.com/oauth2.0/show")
        await bridge._switch_to(popup)
        assert bridge._page is popup
        assert cdp_home.detached  # 旧 session 必须停掉
        assert bridge._cdp is not cdp_home and bridge._cdp.sent("Page.startScreencast")

        # popup 关闭(QQ 授权完成自动关窗)→ 自动切回主页面。
        popup.closed = True
        bridge._on_page_closed(popup)
        await asyncio.sleep(0.02)
        assert bridge._page is home
        assert not bridge._stop.is_set()

    asyncio.run(main())


def test_home_close_stops_bridge():
    async def main():
        bridge, home, _ctx, ws = _mk_bridge()
        assert await bridge._attach(home)
        home.closed = True
        bridge._on_page_closed(home)
        await asyncio.sleep(0.02)
        assert bridge._stop.is_set()
        assert ws.closed

    asyncio.run(main())


def test_popup_close_with_no_survivor_stops_bridge():
    async def main():
        bridge, home, ctx, ws = _mk_bridge()
        assert await bridge._attach(home)
        popup = FakePage(ctx, url="https://graph.qq.com/oauth2.0/show")
        await bridge._switch_to(popup)
        # 主页面与 popup 都关了 → 无处可切,停桥。
        home.closed = True
        popup.closed = True
        bridge._on_page_closed(popup)
        await asyncio.sleep(0.02)
        assert bridge._stop.is_set()
        assert ws.closed

    asyncio.run(main())


def test_readonly_does_not_follow_popups():
    async def main():
        bridge, page, _ctx, ws = _mk_bridge(readonly=True)
        assert not bridge._follow_popups
        assert await bridge._attach(page)
        # readonly 下当前页关闭 = 停桥(原语义,不切换)。
        page.closed = True
        bridge._on_page_closed(page)
        await asyncio.sleep(0.02)
        assert bridge._stop.is_set()
        assert ws.closed

    asyncio.run(main())


def test_stale_page_close_is_ignored():
    async def main():
        bridge, home, ctx, _ws = _mk_bridge()
        assert await bridge._attach(home)
        popup = FakePage(ctx, url="https://graph.qq.com/x")
        await bridge._switch_to(popup)
        # 已切到 popup 后,home(非当前页)关闭 → 无感,继续留在 popup。
        home.closed = True
        bridge._on_page_closed(home)
        await asyncio.sleep(0.02)
        assert bridge._page is popup
        assert not bridge._stop.is_set()

    asyncio.run(main())
