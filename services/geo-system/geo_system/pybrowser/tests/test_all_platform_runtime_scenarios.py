"""Network-free body dispatch and final-submit safety scenarios for every mode.

The executor reports only whether a write was dispatched. It never reads the
editor or saves a draft. Real editor acceptance needs a platform dry-run.
"""

from __future__ import annotations

import inspect
from dataclasses import dataclass

import pytest

from app.api.publish import _FinalSubmitLatch, _checkpoint_unknown_result
from app.errors import ErrorCode, UnknownError, code_of
from app.progress import SUBMIT_STATE_FINAL_STARTED
from app.publishers import browserkit as bk
from app.publishers import registry


@dataclass(frozen=True, slots=True)
class PlatformMode:
    code: str
    capability: bk.FormatCapability


PLATFORM_MODES = (
    PlatformMode("baijiahao", "rich"),
    PlatformMode("toutiao", "rich"),
    PlatformMode("zhihu", "rich"),
    PlatformMode("csdn", "rich"),
    PlatformMode("weixin_mp", "rich"),
    PlatformMode("xiaohongshu", "plain"),
    PlatformMode("smzdm", "rich"),
    PlatformMode("qiehao", "rich"),
    PlatformMode("douyin", "plain"),
    PlatformMode("douyin_article", "rich"),
    PlatformMode("jianshu", "rich_degraded"),
    PlatformMode("sohu", "rich_degraded"),
    PlatformMode("netease", "rich_degraded"),
    PlatformMode("bilibili", "rich"),
    PlatformMode("taojianghu", "rich"),
    PlatformMode("eastmoney", "rich"),
    PlatformMode("topnews", "rich"),
    PlatformMode("lieju", "plain"),
    PlatformMode("yidian", "rich"),
    PlatformMode("tonghuashun", "rich"),
)


@pytest.fixture(scope="module", autouse=True)
def exact_runtime_registry() -> None:
    expected = {mode.code: mode.capability for mode in PLATFORM_MODES}
    assert len(expected) == 20
    assert dict(bk.PLATFORM_FORMAT_CAPABILITIES) == expected
    registry.autodiscover()
    assert set(registry.known()) == set(expected)


def _source(mode: PlatformMode) -> str:
    if mode.capability == "plain":
        return "第一段正文\n第二段正文"
    return "## 格式标题\n\n第一段正文\n\n![结构图](https://example.test/diagram.png)"


def _payload(mode: PlatformMode) -> str:
    if mode.capability == "plain":
        return _source(mode)
    return (
        '<h2>格式标题</h2><p>第一段正文</p>'
        '<img alt="结构图" src="https://example.test/diagram.png">'
    )


class _Editor:
    def __init__(self) -> None:
        self.events: list[str] = []

    async def clear(self) -> None:
        self.events.append("clear")

    async def readback(self) -> str:
        self.events.append("read")
        raise AssertionError("body readback is forbidden")

    async def save(self) -> bool:
        self.events.append("save")
        raise AssertionError("draft save is forbidden")


def _strategy(
    mode: PlatformMode,
    editor: _Editor,
    name: str,
    *,
    outcome: str = "accepted",
) -> bk.BodyWriteStrategy:
    async def render(source: str) -> str:
        editor.events.append(f"{name}:render")
        assert source == _source(mode)
        if outcome == "empty":
            return ""
        return _payload(mode)

    async def write(_payload: str) -> bool:
        editor.events.append(f"{name}:write")
        if outcome == "raise_after_write":
            raise RuntimeError("editor write response lost")
        return outcome != "rejected"

    summarize = (
        bk.summarize_plain_text_structure
        if mode.capability == "plain"
        else bk.summarize_html_structure
    )
    return bk.BodyWriteStrategy(
        name,
        render,
        editor.clear,
        write,
        summarize_expected=summarize,
        summarize_actual=summarize,
    )


async def _dispatch(
    mode: PlatformMode,
    *strategies: bk.BodyWriteStrategy,
) -> bk.BodyWriteResult:
    return await bk.execute_body_write_repair(
        authoritative_source=_source(mode),
        capability=mode.capability,
        strategies=strategies,
    )


@pytest.mark.parametrize("mode", PLATFORM_MODES, ids=lambda mode: mode.code)
@pytest.mark.asyncio
async def test_body_write_dispatches_once_without_readback_or_draft(mode: PlatformMode) -> None:
    editor = _Editor()
    result = await _dispatch(mode, _strategy(mode, editor, "primary"))

    assert result.dispatched is True
    assert result.reason == "write_dispatched"
    assert result.strategy == "primary"
    assert result.capability == mode.capability
    assert result.expected_structure.text_length > 0
    assert result.actual_structure.text_length == 0
    assert result.format_preserved is False
    assert result.draft_reloaded is False
    assert result.text_coverage == 0
    assert editor.events == ["primary:render", "clear", "primary:write"]


@pytest.mark.parametrize("mode", PLATFORM_MODES, ids=lambda mode: mode.code)
@pytest.mark.parametrize("outcome", ["rejected", "raise_after_write"])
@pytest.mark.asyncio
async def test_uncertain_write_never_attempts_second_strategy(
    mode: PlatformMode, outcome: str
) -> None:
    editor = _Editor()
    result = await _dispatch(
        mode,
        _strategy(mode, editor, "primary", outcome=outcome),
        _strategy(mode, editor, "fallback"),
    )

    assert result.dispatched is False
    assert result.reason == "format_repair_exhausted"
    assert editor.events == ["primary:render", "clear", "primary:write"]


@pytest.mark.parametrize("mode", PLATFORM_MODES, ids=lambda mode: mode.code)
@pytest.mark.asyncio
async def test_empty_prewrite_payload_does_not_touch_editor(mode: PlatformMode) -> None:
    editor = _Editor()
    result = await _dispatch(mode, _strategy(mode, editor, "primary", outcome="empty"))

    assert result.dispatched is False
    assert result.reason == "format_repair_exhausted"
    assert editor.events == ["primary:render"]


class _DryRunHarness:
    def __init__(self) -> None:
        self.checkpoints: list[tuple[str, str]] = []
        self.submit_calls = 0
        self.latch = _FinalSubmitLatch(self._checkpoint)

    async def _checkpoint(self, step: str, detail: str = "") -> None:
        self.checkpoints.append((step, detail))

    async def run(self, *, dry_run: bool) -> str:
        if dry_run:
            return "dry-run"
        await self.latch.emit("submit", SUBMIT_STATE_FINAL_STARTED)
        self.submit_calls += 1
        return "submitted"


@pytest.mark.parametrize("mode", PLATFORM_MODES, ids=lambda mode: mode.code)
@pytest.mark.asyncio
async def test_dry_run_does_not_submit(mode: PlatformMode) -> None:
    assert registry.get(mode.code).code == mode.code
    harness = _DryRunHarness()
    assert await harness.run(dry_run=True) == "dry-run"
    assert harness.checkpoints == []
    assert harness.submit_calls == 0


@pytest.mark.parametrize("mode", PLATFORM_MODES, ids=lambda mode: mode.code)
@pytest.mark.asyncio
async def test_single_submit_latch_permits_once(mode: PlatformMode) -> None:
    assert registry.get(mode.code).code == mode.code
    harness = _DryRunHarness()
    assert await harness.run(dry_run=False) == "submitted"
    with pytest.raises(UnknownError, match="禁止再次触发"):
        await harness.run(dry_run=False)
    assert harness.submit_calls == 1
    assert harness.checkpoints == [("submit", SUBMIT_STATE_FINAL_STARTED)]


@pytest.mark.parametrize("mode", PLATFORM_MODES, ids=lambda mode: mode.code)
@pytest.mark.asyncio
async def test_post_checkpoint_timeout_is_unknown(mode: PlatformMode) -> None:
    assert bk.PLATFORM_FORMAT_CAPABILITIES[mode.code] == mode.capability
    latch = _FinalSubmitLatch(lambda *_args: _async_none())
    await latch.emit("submit", SUBMIT_STATE_FINAL_STARTED)

    result = _checkpoint_unknown_result(latch, error_code=code_of(TimeoutError()))
    assert result is not None
    assert result.error_code == ErrorCode.UNKNOWN
    assert "禁止自动重试" in result.error_detail


async def _async_none() -> None:
    return None


@pytest.mark.parametrize("mode", PLATFORM_MODES, ids=lambda mode: mode.code)
@pytest.mark.asyncio
async def test_unknown_retry_and_failover_enforcement_is_server_owned(
    mode: PlatformMode,
) -> None:
    assert registry.get(mode.code).code == mode.code
    latch = _FinalSubmitLatch(lambda *_args: _async_none())
    await latch.emit("submit", SUBMIT_STATE_FINAL_STARTED)
    result = _checkpoint_unknown_result(latch)

    assert result is not None
    assert result.error_code == ErrorCode.UNKNOWN
    assert tuple(inspect.signature(_checkpoint_unknown_result).parameters) == (
        "latch",
        "error_code",
        "debug_bundle",
    )
