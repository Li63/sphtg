"""Isolated desktop auto-final protocol tests for the two new priority platforms.

The publisher is a fake final control. Platform-specific click and receipt tests
remain in test_zhihu_body_format.py and test_eastmoney_publisher.py.
"""

from __future__ import annotations

import asyncio

import pytest

import app.desktop_agents as desktop_agents
from app.desktop_agents import BrowserActionGate, DesktopPublishAgents, PlatformPublisherAgent, PreflightAgent
from app.schemas import Account, Article, Cookie, CookieBundle, PublishResult


class _Page:
    def __init__(self) -> None:
        self.context = type("Context", (), {"pages": [self]})()
        self.closed = False

    async def add_init_script(self, _script: str) -> None:
        pass

    def is_closed(self) -> bool:
        return self.closed

    async def close(self) -> None:
        self.closed = True


class _Pool:
    def __init__(self) -> None:
        self.page = _Page()
        self.identity = type(
            "Identity", (),
            {
                "apply_cookies": self._apply_cookies,
                "new_page": self._new_page,
            },
        )()
        self.lease = type("Lease", (), {"context": self.identity})()
        self.discarded = False

    async def _apply_cookies(self, _cookies) -> None:
        pass

    async def _new_page(self) -> _Page:
        return self.page

    async def acquire(self, *_args, **_kwargs):
        return self.lease

    async def discard(self, _lease) -> None:
        self.discarded = True


def _start_params(platform: str) -> dict:
    domain = "zhihu.com" if platform == "zhihu" else "eastmoney.com"
    return {
        "sessionId": f"auto-{platform}",
        "platformCode": platform,
        "humanControlMode": "parallel",
        "taskChallenge": f"challenge-{platform}",
        "account": Account(
            id=7,
            platform_code=platform,
            cookies=CookieBundle(
                domain=domain,
                primaryOrigin=f"https://www.{domain}",
                cookies=[Cookie(name="session", value="mock", domain=f".{domain}")],
            ),
        ).model_dump(mode="json"),
        "article": Article(id=9, title="目标标题", content="目标正文").model_dump(mode="json"),
        "assets": [],
    }


def _stub_safe_preflight(monkeypatch, publisher) -> None:
    monkeypatch.setattr(desktop_agents, "_register_supported_publishers", lambda: None)
    monkeypatch.setattr(desktop_agents.registry, "get", lambda _code: publisher)

    async def no_op(*_args, **_kwargs) -> None:
        pass

    async def baseline(_self, gate) -> None:
        gate._baseline_ready = True

    async def editor_structure(_self) -> tuple[bool, bool]:
        return True, True

    async def fingerprint(_self, _page, _session, _publisher=None):
        return "a" * 64, "目标标题"

    monkeypatch.setattr(BrowserActionGate, "install", no_op)
    monkeypatch.setattr(BrowserActionGate, "close", no_op)
    monkeypatch.setattr(BrowserActionGate, "validate_page", no_op)
    monkeypatch.setattr(BrowserActionGate, "_strict_editor_structure", editor_structure)
    monkeypatch.setattr(PlatformPublisherAgent, "bootstrap_editor", no_op)
    monkeypatch.setattr(PreflightAgent, "establish_baseline", baseline)
    monkeypatch.setattr(PreflightAgent, "validate_page", no_op)
    monkeypatch.setattr(PreflightAgent, "fingerprint", fingerprint)


async def _wait_until(predicate, *, attempts: int = 100) -> None:
    for _ in range(attempts):
        if predicate():
            return
        await asyncio.sleep(0)
    raise AssertionError("coordinator did not reach expected phase")


@pytest.mark.asyncio
@pytest.mark.parametrize("platform", ["zhihu", "eastmoney"])
async def test_auto_final_waits_for_quiet_countdown_and_durable_ack_before_one_submit(
    monkeypatch, platform: str,
) -> None:
    order: list[str] = []
    quiet_release = asyncio.Event()
    countdown_release = asyncio.Event()

    async def quiet(_self) -> None:
        order.append("quiet")
        await quiet_release.wait()

    async def countdown(self) -> int:
        order.append("countdown")
        await countdown_release.wait()
        return self.human_generation

    class Publisher:
        async def publish(self, _page, _account, _article, _opts, on_step):
            await on_step("最终提交", "final_submit_started")
            assert agents.session is not None
            assert agents.session.checkpoint_confirmed
            assert agents.session.final_submit_dispatched
            assert agents.session.gate.final_submit_armed
            order.append("submit")
            if platform == "eastmoney":
                return PublishResult(submission_receipt="publish_api_accepted")
            return PublishResult(platform_post_id="123456", url="https://zhuanlan.zhihu.com/p/123456")

    _stub_safe_preflight(monkeypatch, Publisher())
    monkeypatch.setattr(BrowserActionGate, "wait_for_final_quiet_window", quiet)
    monkeypatch.setattr(BrowserActionGate, "final_countdown", countdown)
    agents = DesktopPublishAgents(pool=_Pool())  # type: ignore[arg-type]
    await agents.start(_start_params(platform))
    session = agents.session
    assert session is not None and session.task is not None
    await _wait_until(lambda: "quiet" in order)
    assert not session.checkpoint_requested and "submit" not in order
    quiet_release.set()
    await _wait_until(lambda: "countdown" in order)
    assert not session.checkpoint_requested and "submit" not in order
    countdown_release.set()
    await _wait_until(lambda: session.checkpoint_requested)
    assert order == ["quiet", "countdown"]
    assert [event.event_type for event in session.events].count("checkpoint_request") == 1
    assert session.events[-1].payload["submitInitiator"] == "agent"
    assert "submit" not in order
    await agents.checkpoint_ack(session.session_id)
    await session.task
    assert session.status == "success"
    assert order == ["quiet", "countdown", "submit"]
    assert session.final_submit_dispatched


@pytest.mark.asyncio
@pytest.mark.parametrize("platform", ["zhihu", "eastmoney"])
async def test_auto_final_post_checkpoint_uncertainty_is_unknown_without_retry(
    monkeypatch, platform: str,
) -> None:
    submits = 0

    async def no_op(_self) -> None:
        pass

    async def countdown(self) -> int:
        return self.human_generation

    class Publisher:
        async def publish(self, _page, _account, _article, _opts, on_step):
            nonlocal submits
            await on_step("最终提交", "final_submit_started")
            submits += 1
            raise RuntimeError("lost platform response after click")

    _stub_safe_preflight(monkeypatch, Publisher())
    monkeypatch.setattr(BrowserActionGate, "wait_for_final_quiet_window", no_op)
    monkeypatch.setattr(BrowserActionGate, "final_countdown", countdown)
    agents = DesktopPublishAgents(pool=_Pool())  # type: ignore[arg-type]
    await agents.start(_start_params(platform))
    session = agents.session
    assert session is not None and session.task is not None
    await _wait_until(lambda: session.checkpoint_requested)
    assert submits == 0
    await agents.checkpoint_ack(session.session_id)
    await session.task
    assert submits == 1
    assert session.status == "unknown"
    assert session.result is not None and session.result.error_code == "submit_result_unknown"
    assert [event.event_type for event in session.events].count("checkpoint_request") == 1
    assert session.events[-1].payload["failureStage"] == "post_checkpoint"


@pytest.mark.asyncio
@pytest.mark.parametrize("platform", ["zhihu", "eastmoney"])
@pytest.mark.parametrize("phase", ["quiet", "countdown"])
async def test_auto_final_human_interruption_before_checkpoint_never_submits(
    monkeypatch, platform: str, phase: str,
) -> None:
    phase_started = asyncio.Event()
    release_phase = asyncio.Event()
    waiter_finished = asyncio.Event()
    submit_calls = 0

    async def quiet(self) -> None:
        if phase == "quiet":
            phase_started.set()
            try:
                await release_phase.wait()
                # A trusted edit advances the generation even in parallel mode.
                if self.human_generation:
                    await asyncio.Event().wait()
            finally:
                waiter_finished.set()

    async def countdown(self) -> int:
        if phase == "countdown":
            phase_started.set()
            try:
                await release_phase.wait()
                if self.human_generation:
                    await asyncio.Event().wait()
            finally:
                waiter_finished.set()
        return self.human_generation

    class Publisher:
        async def publish(self, _page, _account, _article, _opts, on_step):
            nonlocal submit_calls
            await on_step("最终提交", "final_submit_started")
            submit_calls += 1
            return PublishResult(platform_post_id="never")

    _stub_safe_preflight(monkeypatch, Publisher())
    monkeypatch.setattr(BrowserActionGate, "wait_for_final_quiet_window", quiet)
    monkeypatch.setattr(BrowserActionGate, "final_countdown", countdown)
    agents = DesktopPublishAgents(pool=_Pool())  # type: ignore[arg-type]
    await agents.start(_start_params(platform))
    session = agents.session
    assert session is not None and session.task is not None
    await phase_started.wait()
    assert session.gate is not None
    session.gate.note_human_activity({"type": "pointerdown"})
    release_phase.set()
    await asyncio.sleep(0)
    assert submit_calls == 0
    assert not session.checkpoint_requested
    await agents.cancel(session.session_id)
    await session.task
    assert session.status == "cancelled"
    assert waiter_finished.is_set()
    assert submit_calls == 0
    assert not any(event.event_type == "checkpoint_request" for event in session.events)


@pytest.mark.asyncio
@pytest.mark.parametrize("platform", ["zhihu", "eastmoney"])
@pytest.mark.parametrize("phase", ["quiet", "countdown", "validation"])
async def test_auto_final_human_final_click_stops_once_before_checkpoint(
    monkeypatch, platform: str, phase: str,
) -> None:
    phase_started = asyncio.Event()
    final_clicks = 0

    async def quiet(_self) -> None:
        if phase == "quiet":
            phase_started.set()
            await asyncio.Event().wait()

    async def countdown(self) -> int:
        if phase == "countdown":
            phase_started.set()
            await asyncio.Event().wait()
        return self.human_generation

    class Publisher:
        async def publish(self, _page, _account, _article, _opts, on_step):
            nonlocal final_clicks
            await on_step("最终提交", "final_submit_started")
            final_clicks += 1
            return PublishResult(platform_post_id="never")

    _stub_safe_preflight(monkeypatch, Publisher())
    monkeypatch.setattr(BrowserActionGate, "wait_for_final_quiet_window", quiet)
    monkeypatch.setattr(BrowserActionGate, "final_countdown", countdown)
    if phase == "validation":
        validation_release = asyncio.Event()

        async def fingerprint_during_validation(_self, _page, _session, _publisher=None):
            phase_started.set()
            await validation_release.wait()
            return "a" * 64, "目标标题"

        monkeypatch.setattr(PreflightAgent, "fingerprint", fingerprint_during_validation)
    agents = DesktopPublishAgents(pool=_Pool())  # type: ignore[arg-type]
    await agents.start(_start_params(platform))
    session = agents.session
    assert session is not None and session.task is not None
    await asyncio.wait_for(phase_started.wait(), timeout=2)
    assert session.gate is not None
    session.gate.note_human_activity({
        "type": "manual_submit_requested",
        "sourceEvent": "pointerdown",
        "targetToken": "a" * 32,
        "generation": 1,
    })
    if phase == "validation":
        validation_release.set()
    await asyncio.wait_for(session.task, timeout=2)
    assert session.status == "failed"
    assert session.result is not None
    assert session.result.error_code == "desktop_pre_submit_validation_failed"
    assert session.result.error_detail == "人工点击最终发布按钮，自动提交已安全停止"
    assert final_clicks == 0
    assert not session.checkpoint_requested
    assert [event.event_type for event in session.events].count("checkpoint_request") == 0
    failures = [event for event in session.events if event.event_type == "publish_failed"]
    assert len(failures) == 1
    assert failures[0].payload["failureStage"] == "human_interrupted"


@pytest.mark.asyncio
@pytest.mark.parametrize("platform", ["zhihu", "eastmoney"])
async def test_auto_final_human_click_after_checkpoint_stays_unknown_without_retry(
    monkeypatch, platform: str,
) -> None:
    final_clicks = 0

    async def no_op(_self) -> None:
        pass

    async def countdown(self) -> int:
        return self.human_generation

    class Publisher:
        async def publish(self, _page, _account, _article, _opts, on_step):
            nonlocal final_clicks
            await on_step("最终提交", "final_submit_started")
            final_clicks += 1
            return PublishResult(platform_post_id="never")

    _stub_safe_preflight(monkeypatch, Publisher())
    monkeypatch.setattr(BrowserActionGate, "wait_for_final_quiet_window", no_op)
    monkeypatch.setattr(BrowserActionGate, "final_countdown", countdown)
    agents = DesktopPublishAgents(pool=_Pool())  # type: ignore[arg-type]
    await agents.start(_start_params(platform))
    session = agents.session
    assert session is not None and session.task is not None
    await _wait_until(lambda: session.checkpoint_requested)
    assert session.gate is not None
    session.gate.note_human_activity({
        "type": "manual_submit_requested",
        "sourceEvent": "pointerdown",
        "targetToken": "a" * 32,
        "generation": 1,
    })
    await agents.checkpoint_ack(session.session_id)
    await asyncio.wait_for(session.task, timeout=2)
    assert final_clicks == 0
    assert session.status == "unknown"
    assert session.result is not None
    assert session.result.error_code == "submit_result_unknown"
    assert [event.event_type for event in session.events].count("checkpoint_request") == 1
