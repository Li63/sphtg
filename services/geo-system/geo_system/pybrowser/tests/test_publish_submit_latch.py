import pytest

from app.api.publish import (
    _FINAL_SUBMIT_CONTINUATION,
    _FINAL_SUBMIT_CONTINUATION_END,
    _FinalSubmitLatch,
    _checkpoint_unknown_result,
    _format_validation_from_failure,
    _public_format_error_detail,
)
from app.errors import ErrorCode, FormatRepairExhaustedError, PlatformDownError, UnknownError
from app.progress import SUBMIT_STATE_FINAL_STARTED
from app.desktop_agents import _zhihu_clear_failure_payload


@pytest.mark.asyncio
async def test_online_final_submit_latch_allows_one_primary_and_confirmation() -> None:
    emitted: list[tuple[str, str]] = []

    async def sink(step: str, detail: str = "") -> None:
        emitted.append((step, detail))

    latch = _FinalSubmitLatch(sink)
    await latch.emit("primary", SUBMIT_STATE_FINAL_STARTED)
    await latch.emit("confirm", _FINAL_SUBMIT_CONTINUATION)
    await latch.emit("confirm done", _FINAL_SUBMIT_CONTINUATION_END)

    assert latch.checkpointed
    assert emitted == [
        ("primary", SUBMIT_STATE_FINAL_STARTED),
        ("confirm", _FINAL_SUBMIT_CONTINUATION),
        ("confirm done", _FINAL_SUBMIT_CONTINUATION_END),
    ]


@pytest.mark.asyncio
async def test_online_final_submit_latch_allows_distinct_multistage_confirmations() -> None:
    emitted: list[tuple[str, str]] = []

    async def sink(step: str, detail: str = "") -> None:
        emitted.append((step, detail))

    latch = _FinalSubmitLatch(sink)
    await latch.emit("primary", SUBMIT_STATE_FINAL_STARTED)
    await latch.emit("usage declaration", _FINAL_SUBMIT_CONTINUATION)
    await latch.emit("publish dialog", _FINAL_SUBMIT_CONTINUATION)
    await latch.emit("secondary dialog", _FINAL_SUBMIT_CONTINUATION)

    assert [step for step, _ in emitted] == [
        "primary", "usage declaration", "publish dialog", "secondary dialog",
    ]
    with pytest.raises(UnknownError, match="禁止再次触发"):
        await latch.emit("publish dialog", _FINAL_SUBMIT_CONTINUATION)


@pytest.mark.asyncio
async def test_online_final_submit_latch_rejects_every_second_attempt() -> None:
    async def sink(_step: str, _detail: str = "") -> None:
        return None

    latch = _FinalSubmitLatch(sink)
    with pytest.raises(UnknownError, match="不能早于"):
        await latch.emit("confirm too early", _FINAL_SUBMIT_CONTINUATION)

    await latch.emit("primary", SUBMIT_STATE_FINAL_STARTED)
    with pytest.raises(UnknownError, match="禁止再次触发"):
        await latch.emit("primary fallback", SUBMIT_STATE_FINAL_STARTED)

    await latch.emit("confirm", _FINAL_SUBMIT_CONTINUATION)
    with pytest.raises(UnknownError, match="禁止再次触发"):
        await latch.emit("confirm", _FINAL_SUBMIT_CONTINUATION)


@pytest.mark.asyncio
async def test_online_final_submit_latch_bounds_distinct_continuations() -> None:
    async def sink(_step: str, _detail: str = "") -> None:
        return None

    latch = _FinalSubmitLatch(sink)
    await latch.emit("primary", SUBMIT_STATE_FINAL_STARTED)
    for index in range(4):
        await latch.emit(f"continuation-{index}", _FINAL_SUBMIT_CONTINUATION)
    with pytest.raises(UnknownError, match="安全上限"):
        await latch.emit("continuation-4", _FINAL_SUBMIT_CONTINUATION)


@pytest.mark.asyncio
async def test_online_continuation_persistence_failure_can_retry_before_click() -> None:
    failed = True

    async def sink(_step: str, detail: str = "") -> None:
        nonlocal failed
        if detail == _FINAL_SUBMIT_CONTINUATION and failed:
            failed = False
            raise RuntimeError("database unavailable")

    latch = _FinalSubmitLatch(sink)
    await latch.emit("primary", SUBMIT_STATE_FINAL_STARTED)
    with pytest.raises(RuntimeError, match="database unavailable"):
        await latch.emit("confirm", _FINAL_SUBMIT_CONTINUATION)
    await latch.emit("confirm", _FINAL_SUBMIT_CONTINUATION)


@pytest.mark.asyncio
async def test_online_continuation_end_requires_a_started_continuation() -> None:
    async def sink(_step: str, _detail: str = "") -> None:
        return None

    latch = _FinalSubmitLatch(sink)
    await latch.emit("primary", SUBMIT_STATE_FINAL_STARTED)
    with pytest.raises(UnknownError, match="阶段状态无效"):
        await latch.emit("confirm done", _FINAL_SUBMIT_CONTINUATION_END)


@pytest.mark.asyncio
async def test_online_final_submit_latch_requires_durable_sink() -> None:
    latch = _FinalSubmitLatch(None)
    with pytest.raises(UnknownError, match="检查点不可用"):
        await latch.emit("primary", SUBMIT_STATE_FINAL_STARTED)
    assert not latch.checkpointed


@pytest.mark.asyncio
async def test_checkpointed_unclassified_failure_is_unknown() -> None:
    async def sink(_step: str, _detail: str = "") -> None:
        return None

    latch = _FinalSubmitLatch(sink)
    assert _checkpoint_unknown_result(latch) is None
    await latch.emit("primary", SUBMIT_STATE_FINAL_STARTED)

    result = _checkpoint_unknown_result(latch, debug_bundle="debug/example")
    assert result is not None
    assert result.error_code == ErrorCode.UNKNOWN
    assert "禁止自动重试" in result.error_detail
    assert result.debug_bundle == "debug/example"


@pytest.mark.asyncio
async def test_checkpointed_authoritative_rejection_keeps_error_classification() -> None:
    async def sink(_step: str, _detail: str = "") -> None:
        return None

    latch = _FinalSubmitLatch(sink)
    await latch.emit("primary", SUBMIT_STATE_FINAL_STARTED)

    assert (
        _checkpoint_unknown_result(latch, error_code=ErrorCode.CONTENT_REJECTED)
        is None
    )
    assert _checkpoint_unknown_result(latch, error_code=ErrorCode.RATE_LIMIT) is None
    assert _checkpoint_unknown_result(latch, error_code=ErrorCode.ACCOUNT_BANNED) is None
    assert _checkpoint_unknown_result(latch, error_code=ErrorCode.PLATFORM_DOWN) is None


def test_format_repair_exhausted_validation_is_structure_only() -> None:
    exc = FormatRepairExhaustedError(
        format_validation={
            "strategy": "clipboard_html",
            "capability": "rich",
            "expected_structure": {"heading": 2, "text_fingerprint": "do-not-copy"},
            "actual_structure": {"heading": 0},
            "text_coverage": 0.71,
            "format_preserved": False,
            "draft_reloaded": False,
            "reason": "raw reason must not escape",
        }
    )
    validation = _format_validation_from_failure(exc, None, "toutiao")
    assert validation is not None
    assert validation.strategy == "clipboard_html"
    assert validation.expected_structure == {"heading": 2}
    assert validation.actual_structure == {"heading": 0}
    assert validation.text_coverage == 0.71
    assert validation.format_preserved is False
    assert validation.draft_reloaded is False
    assert validation.reason == "format_repair_exhausted"


@pytest.mark.parametrize(
    "stage",
    [
        "clear.zhihu.blank_probe",
        "clear.zhihu.draft_clear",
        "write.zhihu.paste_dispatch.other",
        "readback.zhihu.empty",
        "readback.zhihu.text_mismatch",
        "readback.zhihu.quote_mismatch",
        "readback.zhihu.paragraph_mismatch",
        "readback.zhihu.structure_mismatch",
    ],
)
def test_zhihu_body_failure_stage_reaches_safe_error_detail(stage: str) -> None:
    exc = FormatRepairExhaustedError(format_validation={"failure_stage": stage})
    validation = _format_validation_from_failure(exc, None, "zhihu")
    assert validation is not None
    detail = _public_format_error_detail(
        ErrorCode.FORMAT_REPAIR_EXHAUSTED, "zhihu", validation
    )
    assert detail.endswith(f"（诊断：{stage}）")


def test_zhihu_body_failure_detail_rejects_unknown_or_other_platform_stage() -> None:
    exc = FormatRepairExhaustedError(
        format_validation={"failure_stage": "write.zhihu.secret123"}
    )
    validation = _format_validation_from_failure(exc, None, "zhihu")
    assert validation is not None
    base = _public_format_error_detail(ErrorCode.FORMAT_REPAIR_EXHAUSTED, "csdn", validation)
    assert _public_format_error_detail(
        ErrorCode.FORMAT_REPAIR_EXHAUSTED, "zhihu", validation
    ) == base
    assert "secret123" not in base


def test_zhihu_clear_diagnostic_crosses_boundary_only_as_fixed_categories() -> None:
    diagnostic = {
        "phase": "verify", "before": "heading_text_multi",
        "after": "heading_blank_single", "rejection": "block",
    }
    exc = FormatRepairExhaustedError(format_validation={
        "failure_stage": "clear.zhihu.draft_clear",
        "clear_diagnostic": diagnostic,
    })
    assert _zhihu_clear_failure_payload(exc, "zhihu", "clear.zhihu.draft_clear") == {
        "zhihuClearPhase": "verify",
        "zhihuClearBefore": "heading_text_multi",
        "zhihuClearAfter": "heading_blank_single",
        "zhihuEmptyReject": "block",
    }
    assert _zhihu_clear_failure_payload(exc, "csdn", "clear.zhihu.draft_clear") == {}
    assert _zhihu_clear_failure_payload(exc, "zhihu", "readback.zhihu.empty") == {}
    diagnostic["rejection"] = "private article body"
    assert _zhihu_clear_failure_payload(exc, "zhihu", "clear.zhihu.draft_clear") == {}


def test_legacy_format_platform_down_is_promoted_before_checkpoint() -> None:
    exc = PlatformDownError("正文格式或文本完整性校验失败")
    validation = _format_validation_from_failure(exc, None, "jianshu")
    assert validation is not None
    assert validation.capability == "rich_degraded"
    assert validation.reason == "format_repair_exhausted"


@pytest.mark.asyncio
async def test_checkpointed_format_repair_failure_keeps_its_code() -> None:
    async def sink(_step: str, _detail: str = "") -> None:
        return None

    latch = _FinalSubmitLatch(sink)
    await latch.emit("primary", SUBMIT_STATE_FINAL_STARTED)
    result = _checkpoint_unknown_result(
        latch, error_code=ErrorCode.FORMAT_REPAIR_EXHAUSTED
    )
    assert result is None
