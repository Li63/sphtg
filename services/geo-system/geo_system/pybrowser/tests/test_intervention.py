from __future__ import annotations

import asyncio
from types import SimpleNamespace
from unittest.mock import AsyncMock, Mock

import httpx
import pytest
from fastapi import FastAPI

from app.api import publish as publish_api
from app.errors import ErrorCode, UnknownError
from app.intervention import (
    InterventionError,
    InterventionGate,
    InterventionTimeoutError,
    get_current_gate,
    intervention_registry,
    reset_current_gate,
    set_current_gate,
    wait_if_paused,
)
from app.progress import SUBMIT_STATE_FINAL_STARTED
from app.publishers import browserkit as bk
from app.schemas import Account, Article, PublishOpts, PublishRequest, PublishResult
from app.viewer import ViewerSession, registry as viewer_registry


@pytest.fixture
def session():
    viewer = ViewerSession("publish:manual-test", Mock(), readonly=True)
    viewer_registry.put(viewer)
    try:
        yield viewer
    finally:
        viewer_registry.drop(viewer.session_id)
        intervention_registry.drop("manual-test")
        intervention_registry.drop(viewer.session_id)


async def test_pause_resume_accumulates_until_permanent_lock(session):
    now = 0.0
    gate = InterventionGate(session.session_id, allow_manual_intervention=True, clock=lambda: now)
    assert gate.state == "running" and gate.remaining_intervention_seconds == 600
    gate.resume()
    gate.pause()
    assert gate.state == "paused" and not session.readonly
    now = 3.5
    gate.pause()
    waiter = asyncio.create_task(gate.wait_if_paused())
    await asyncio.sleep(0)
    assert not waiter.done()
    now = 5.0
    assert gate.paused_seconds == 5 and gate.remaining_intervention_seconds == 595
    gate.resume()
    gate.resume()
    await asyncio.wait_for(waiter, 1)
    assert gate.state == "running" and session.readonly
    now = 50.0
    gate.pause()
    waiter = asyncio.create_task(gate.wait_if_paused())
    await asyncio.sleep(0)
    now = 60.0
    gate.lock()
    await asyncio.wait_for(waiter, 1)
    now = 70.0
    assert gate.paused_seconds == 15 and gate.remaining_intervention_seconds == 585
    assert gate.state == "locked" and session.readonly
    for action in (gate.pause, gate.resume):
        with pytest.raises(InterventionError, match="final_submit_locked"):
            action()


@pytest.mark.parametrize("expire_by", ["pause", "resume", "wait"])
async def test_cumulative_timeout_is_terminal_and_wakes_waiters(session, expire_by):
    now = 0.0
    gate = InterventionGate(
        session.session_id, allow_manual_intervention=True,
        max_intervention_seconds=5, clock=lambda: now,
    )
    gate.pause()
    now = 2.0
    gate.resume()
    now = 10.0
    gate.pause()
    waiter = asyncio.create_task(gate.wait_if_paused())
    await asyncio.sleep(0)
    now = 13.0
    if expire_by == "wait":
        with pytest.raises(InterventionTimeoutError):
            await gate.wait_if_paused()
    else:
        with pytest.raises(InterventionError, match="intervention_timeout"):
            getattr(gate, expire_by)()
    with pytest.raises(InterventionTimeoutError, match="人工介入超时，已中止发布") as caught:
        await asyncio.wait_for(waiter, 1)
    assert isinstance(caught.value, UnknownError) and caught.value.code == ErrorCode.UNKNOWN
    now = 99.0
    assert session.readonly and gate.paused_seconds == 5 and gate.remaining_intervention_seconds == 0
    for action in (gate.pause, gate.resume):
        with pytest.raises(InterventionError, match="intervention_timeout"):
            action()
    with pytest.raises(InterventionTimeoutError):
        await gate.wait_if_paused()


async def test_browserkit_respects_context_and_propagates_timeout(session):
    assert get_current_gate() is None
    await wait_if_paused()
    gate = InterventionGate(
        session.session_id, allow_manual_intervention=True, max_intervention_seconds=0.02,
    )
    token = set_current_gate(gate)
    try:
        gate.pause()
        for operation, args in [
            (bk.eval_script, ("() => 1",)),
            (bk.has_element, ("css", "", "", 1)),
            (bk.wait_visible, ("css", "", "", 1)),
            (bk.set_files_on_input, ("input",)),
            (bk.synthetic_paste_html, ("textarea", "text")),
        ]:
            with pytest.raises(InterventionTimeoutError):
                await operation(session.page, *args)
        assert not session.page.mock_calls and session.readonly
    finally:
        reset_current_gate(token)
    assert get_current_gate() is None


async def test_intervention_endpoint(session, monkeypatch):
    app = FastAPI()
    app.include_router(publish_api.router)
    monkeypatch.setattr("app.auth.get_config", lambda: SimpleNamespace(token="local-test"))
    path = f"/v1/publish/{session.session_id}/intervention"
    async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as client:
        async def post(action, status, detail=None, **fields):
            response = await client.post(path, json={"action": action, **fields})
            assert response.status_code == status
            if detail:
                assert response.json() == {"detail": detail}
            return response.json()

        await post("pause", 401)
        client.headers["Authorization"] = "Bearer local-test"
        await post("other", 422)
        await post("pause", 404, "publish_session_not_found")
        gate = InterventionGate(session.session_id, clock=lambda: 0.0)
        intervention_registry.put(gate)
        assert not PublishOpts().allow_manual_intervention
        for action in (gate.pause, gate.resume):
            with pytest.raises(InterventionError, match="intervention_not_allowed"):
                action()
            await post(action.__name__, 409, "intervention_not_allowed", attempt_id="wrong")
        gate.allow_manual_intervention = True
        await post("pause", 409, "attempt_mismatch", attempt_id="unexpected")
        assert await post("pause", 200) == {
            "ok": True, "control_mode": "manual", "readonly": False,
            "remaining_intervention_seconds": 600,
        }
        gate.attempt_id = "current"
        await post("resume", 409, "attempt_mismatch")
        await post("resume", 409, "attempt_mismatch", attempt_id="old")
        assert not session.readonly
        assert await post("resume", 200, attempt_id="current") == {
            "ok": True, "control_mode": "agent", "readonly": True,
            "remaining_intervention_seconds": 600,
        }
        gate.max_intervention_seconds = 0
        for action in ("pause", "resume"):
            await post(action, 409, "intervention_timeout", attempt_id="current")
        gate.lock()
        for action in ("pause", "resume"):
            await post(action, 409, "final_submit_locked", attempt_id="current")


@pytest.fixture
def run_publish(monkeypatch):
    page = Mock(url="https://zhuanlan.zhihu.com/write", close=AsyncMock())
    page.is_closed.return_value = False
    context = SimpleNamespace(apply_cookies=AsyncMock(), new_page=AsyncMock(return_value=page))
    lease = SimpleNamespace(context=context)
    pool = SimpleNamespace(acquire=AsyncMock(return_value=lease), release=AsyncMock())
    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=pool)))
    monkeypatch.setattr(publish_api.registry, "autodiscover", lambda: None)
    monkeypatch.setattr(publish_api, "make_on_step", lambda **kwargs: AsyncMock())
    monkeypatch.setattr(publish_api.FailureRecorder, "capture", AsyncMock())

    async def run(operation):
        monkeypatch.setattr(publish_api.registry, "get", lambda code: SimpleNamespace(publish=operation))
        opts = PublishOpts(viewer_session_id="online", attempt_id="active", allow_manual_intervention=True)
        req = PublishRequest(
            platform_code="zhihu", account=Account(id=1, platform_code="zhihu"),
            article=Article(title="完整标题", content="正文" * 30), opts=opts,
        )
        try:
            return await publish_api.publish(req, request)
        finally:
            assert get_current_gate() is None
            assert intervention_registry.get("online") is None and viewer_registry.get("online") is None
            pool.release.assert_awaited_once_with(lease)
            page.close.assert_awaited_once()

    return run


async def test_pause_preserves_publisher_and_observer_budget(run_publish, monkeypatch):
    monkeypatch.setattr(publish_api, "_PUBLISH_TIMEOUT_S", 0.15)
    observe = AsyncMock(return_value=None)
    monkeypatch.setattr(publish_api.PostSubmitNavigationObserver, "wait", observe)
    paused = asyncio.Event()
    continued = asyncio.Event()

    async def publisher(page, account, article, opts, on_step):
        await asyncio.sleep(0.01)
        gate = get_current_gate()
        assert gate is intervention_registry.get("online") and gate.attempt_id == "active"
        gate.pause()
        paused.set()
        await on_step("继续编辑")
        continued.set()
        await on_step("提交", SUBMIT_STATE_FINAL_STARTED)
        assert gate.state == "locked"
        bk.note_final_publish_click(page)
        bk.note_final_publish_click_completed(page)
        return PublishResult()

    task = asyncio.create_task(run_publish(publisher))
    try:
        await asyncio.wait_for(paused.wait(), 1)
        await asyncio.sleep(0.22)
        assert not continued.is_set() and not task.done()
        assert not viewer_registry.get("publish:online").readonly and get_current_gate() is None
        intervention_registry.get("online").resume()
        result = await asyncio.wait_for(task, 1)
        assert continued.is_set() and result.error_code is None
        assert 0 < observe.await_args.args[0] <= 0.15
    finally:
        task.cancel()
        await asyncio.gather(task, return_exceptions=True)


@pytest.mark.parametrize("manual", [False, True])
async def test_watchdog_cancels_uncooperative_await(run_publish, monkeypatch, manual):
    monkeypatch.setattr(publish_api, "_PUBLISH_TIMEOUT_S", 5 if manual else 0.04)
    cancelled = asyncio.Event()
    gates = []

    async def publisher(page, account, article, opts, on_step):
        gate = get_current_gate()
        gates.append(gate)
        await asyncio.sleep(0.005)
        if manual:
            gate.max_intervention_seconds = 0.03
            gate.pause()
        try:
            await asyncio.Event().wait()
        except asyncio.CancelledError:
            cancelled.set()
            raise

    result = await asyncio.wait_for(run_publish(publisher), 1)
    assert cancelled.is_set() and gates[0].state == "locked"
    if manual:
        assert result.error_code == ErrorCode.UNKNOWN
        assert result.error_detail == "人工介入超时，已中止发布"
    else:
        assert result.error_code == ErrorCode.PLATFORM_DOWN and "发布超时" in result.error_detail


async def test_pause_cannot_extend_already_exhausted_automatic_budget(run_publish, monkeypatch):
    now = 0.0
    monkeypatch.setattr(publish_api, "time", SimpleNamespace(monotonic=lambda: now))
    monkeypatch.setattr(publish_api, "_PUBLISH_TIMEOUT_S", 30.0)
    monkeypatch.setattr(publish_api, "InterventionGate", lambda **kwargs: InterventionGate(
        **kwargs, clock=lambda: now,
    ))

    async def publisher(page, account, article, opts, on_step):
        nonlocal now
        gate = get_current_gate()
        now += 20
        gate.pause()
        now += 120
        gate.resume()
        now += 10
        gate.pause()
        await asyncio.Event().wait()

    result = await asyncio.wait_for(run_publish(publisher), 1)
    assert result.error_code == ErrorCode.PLATFORM_DOWN and "发布超时" in result.error_detail


async def test_request_cancellation_stops_publisher_and_revokes_input(run_publish):
    ready = asyncio.Event()
    stopped = asyncio.Event()

    async def publisher(page, account, article, opts, on_step):
        get_current_gate().pause()
        ready.set()
        try:
            await asyncio.Event().wait()
        finally:
            stopped.set()

    task = asyncio.create_task(run_publish(publisher))
    await asyncio.wait_for(ready.wait(), 1)
    viewer = viewer_registry.get("publish:online")
    assert not viewer.readonly
    assert viewer_registry.get("online") is None
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task
    assert stopped.is_set() and viewer.readonly


@pytest.mark.parametrize("strict_step", [False, True])
async def test_checkpoint_waits_for_resume_then_locks_before_callback(run_publish, monkeypatch, strict_step):
    locked = []
    checkpoint_reached = asyncio.Event()

    async def sink(step, detail):
        if step in publish_api._STRICT_CHECKPOINT_STEPS or detail == SUBMIT_STATE_FINAL_STARTED:
            locked.append((get_current_gate().state, viewer_registry.get("publish:online").readonly))
            checkpoint_reached.set()

    monkeypatch.setattr(publish_api, "make_on_step", lambda **kwargs: sink)
    paused_before_checkpoint = asyncio.Event()

    async def publisher(page, account, article, opts, on_step):
        get_current_gate().pause()
        paused_before_checkpoint.set()
        if strict_step:
            await on_step("确认提交一点号审核")
        await on_step("提交", SUBMIT_STATE_FINAL_STARTED)
        bk.note_final_publish_click(page)
        bk.note_final_publish_click_completed(page)
        raise InterventionTimeoutError()

    task = asyncio.create_task(run_publish(publisher))
    await asyncio.wait_for(paused_before_checkpoint.wait(), 1)
    await asyncio.sleep(0.02)
    # 暂停期间绝对不能提前进入最终提交检查点
    assert not checkpoint_reached.is_set()
    assert locked == []
    # 恢复后立即原子锁死并进入检查点
    intervention_registry.get("online").resume()
    result = await asyncio.wait_for(task, 1)
    assert locked == [("locked", True)] * (2 if strict_step else 1)
    assert result.error_code == ErrorCode.UNKNOWN and "禁止自动重试" in result.error_detail


async def test_wrapped_page_blocks_direct_playwright_writes_while_paused(run_publish, monkeypatch):
    monkeypatch.setattr(publish_api.PostSubmitNavigationObserver, "wait", AsyncMock(return_value=None))
    paused_event = asyncio.Event()
    writes = []

    class FakeLocator:
        async def click(self):
            writes.append("locator.click")

    class FakeKeyboard:
        async def type(self, text):
            writes.append(f"keyboard.type:{text}")

    async def publisher(page, account, article, opts, on_step):
        # 挂接模拟 Playwright 原生写方法，验证绕过 browserkit 的直接写操作也会被暂停拦截
        raw = object.__getattribute__(page, "_target")
        raw.fill = lambda sel, val: _async_write(f"fill:{sel}={val}")
        raw.locator = lambda sel: FakeLocator()
        raw.keyboard = FakeKeyboard()

        async def _async_write(tag):
            writes.append(tag)

        get_current_gate().pause()
        paused_event.set()
        await page.locator("#title").click()
        await page.keyboard.type("hello")
        await on_step("提交", SUBMIT_STATE_FINAL_STARTED)
        bk.note_final_publish_click(page)
        bk.note_final_publish_click_completed(page)
        return PublishResult(submission_receipt="final_click_submitted")

    task = asyncio.create_task(run_publish(publisher))
    await asyncio.wait_for(paused_event.wait(), 1)
    await asyncio.sleep(0.02)
    assert writes == []
    intervention_registry.get("online").resume()
    result = await asyncio.wait_for(task, 1)
    assert writes == ["locator.click", "keyboard.type:hello"]
    assert result.error_code is None


async def test_local_wait_image_preview_excludes_pause_duration(monkeypatch):
    now = 100.0
    gate = InterventionGate("img-wait", allow_manual_intervention=True, clock=lambda: now)
    token = set_current_gate(gate)
    calls = 0

    async def fake_eval(page, *args, **kwargs):
        nonlocal calls, now
        calls += 1
        if calls == 1:
            # 第一次轮询时暂停 50 秒（远超 timeout=1.0s）
            gate.pause()
            now += 50.0
            gate.resume()
            return ""
        now += 0.2
        return "https://cdn.example.com/ok.png"

    monkeypatch.setattr(bk, "eval_script", fake_eval)
    try:
        src = await bk.wait_image_preview(object(), "img", 10, timeout=1.0)
        assert src == "https://cdn.example.com/ok.png"
    finally:
        reset_current_gate(token)


async def test_proxy_identity_and_async_element_handle_blocking():
    from app.intervention import same_target, wrap_page_for_intervention

    writes = []

    class FakeElement:
        async def click(self):
            writes.append("el.click")

        async def set_input_files(self, path):
            writes.append(f"el.upload:{path}")

    class FakeFrame:
        def __init__(self, page):
            self.page = page

    class FakePage:
        def __init__(self):
            self.main_frame = FakeFrame(self)

        async def query_selector(self, sel):
            return FakeElement()

        async def query_selector_all(self, sel):
            return [FakeElement()]

    raw_page = FakePage()
    gate = InterventionGate("proxy-id", allow_manual_intervention=True)
    wrapped = wrap_page_for_intervention(raw_page, gate)

    # 1. 对象身份对比（B站/头条/formkit）与 == 均与原始对象兼容
    assert same_target(wrapped, raw_page)
    assert same_target(wrapped.main_frame, raw_page.main_frame)
    assert wrapped == raw_page
    assert wrapped.main_frame == raw_page.main_frame

    # 2. query_selector / query_selector_all 返回的句柄在暂停期间同样被阻塞
    el = await wrapped.query_selector("input")
    els = await wrapped.query_selector_all("button")
    gate.pause()
    t1 = asyncio.create_task(el.set_input_files("/tmp/a.png"))
    t2 = asyncio.create_task(els[0].click())
    await asyncio.sleep(0.02)
    assert writes == []
    gate.resume()
    await asyncio.wait_for(asyncio.gather(t1, t2), 1)
    assert writes == ["el.upload:/tmp/a.png", "el.click"]


async def test_intervention_status_action(session, monkeypatch):
    app = FastAPI()
    app.include_router(publish_api.router)
    monkeypatch.setattr("app.auth.get_config", lambda: SimpleNamespace(token="local-test"))
    gate = InterventionGate("manual-test", attempt_id="a1", allow_manual_intervention=True, clock=lambda: 0.0)
    intervention_registry.put(gate)
    async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as client:
        client.headers["Authorization"] = "Bearer local-test"
        r1 = await client.post("/v1/publish/manual-test/intervention", json={"action": "status", "attempt_id": "a1"})
        assert r1.status_code == 200 and r1.json()["control_mode"] == "agent" and r1.json()["readonly"] is True
        gate.pause()
        r2 = await client.post("/v1/publish/manual-test/intervention", json={"action": "status", "attempt_id": "a1"})
        assert r2.status_code == 200 and r2.json()["control_mode"] == "manual" and r2.json()["readonly"] is False
