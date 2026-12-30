"""发文进度回调(app/progress.py)+ on_step 契约单测(不需真浏览器)。

覆盖:
  - make_on_step 无 callback_url 且 config 兜底为空 → None(no-op)。
  - 普通步骤只发 viewer_session_id/current_step；最终提交额外发 submit_state。
  - 普通步骤 fire-and-forget 且吞错；最终确认检查点同步等待并传播失败。
  - callback_url 空时回落 config.callback_base_url。
  - base.Publisher.publish / ToutiaoPublisher.publish 形参声明了 on_step(增量接入探测锚点)。
"""

import asyncio
import inspect
import os

import pytest

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

import app.progress as progress  # noqa: E402


class _FakeClient:
    """记录 POST 调用的假 httpx.AsyncClient(async context manager)。"""

    captured: list = []

    def __init__(self, timeout=None):
        self.timeout = timeout

    async def __aenter__(self):
        return self

    async def __aexit__(self, *exc):
        return False

    async def post(self, url, json=None, headers=None):
        _FakeClient.captured.append({"url": url, "json": json, "headers": headers})
        return _AckResponse()


class _AckResponse:
    def raise_for_status(self):
        return None


class _BoomClient:
    def __init__(self, timeout=None):
        pass

    async def __aenter__(self):
        return self

    async def __aexit__(self, *exc):
        return False

    async def post(self, *a, **k):
        raise RuntimeError("callback endpoint down")


class _Cfg:
    callback_base_url = "http://fallback.local/cb"
    token = "testtoken"


class _CfgEmpty:
    callback_base_url = ""
    token = ""


async def _drain_pending() -> None:
    """跑完所有在途 fire-and-forget 回调任务。"""
    await asyncio.gather(*list(progress._pending), return_exceptions=True)


# ── make_on_step 基本行为 ─────────────────────────────────────────────────────


def test_make_on_step_none_when_no_url(monkeypatch):
    monkeypatch.setattr(progress, "get_config", lambda: _CfgEmpty())
    assert (
        progress.make_on_step(callback_url="", record_id=0, viewer_session_id="") is None
    )


def test_make_on_step_falls_back_to_config_base(monkeypatch):
    monkeypatch.setattr(progress, "get_config", lambda: _Cfg())
    on_step = progress.make_on_step(callback_url="", record_id=1, viewer_session_id="s")
    assert on_step is not None


async def test_make_on_step_posts_exact_payload(monkeypatch):
    _FakeClient.captured.clear()
    monkeypatch.setattr(progress.httpx, "AsyncClient", _FakeClient)
    on_step = progress.make_on_step(
        callback_url="http://127.0.0.1:9/cb", record_id=7, viewer_session_id="sid-1"
    )
    assert on_step is not None
    await on_step("打开编辑器")
    await _drain_pending()
    assert len(_FakeClient.captured) == 1
    call = _FakeClient.captured[0]
    assert call["url"] == "http://127.0.0.1:9/cb"
    # 钉死契约:Go handler 只读这两个字段,不带 record_id/detail/ts。
    assert call["json"] == {"viewer_session_id": "sid-1", "current_step": "打开编辑器"}
    assert call["headers"]["Authorization"] == "Bearer testtoken"


async def test_online_attempt_is_returned_in_every_callback(monkeypatch):
    from app.schemas import PublishOpts

    attempt = "12345678-1234-1234-1234-123456789abc"
    assert PublishOpts(attempt_id=attempt).attempt_id == attempt
    _FakeClient.captured.clear()
    monkeypatch.setattr(progress.httpx, "AsyncClient", _FakeClient)
    on_step = progress.make_on_step(
        callback_url="http://127.0.0.1:9/cb", record_id=7,
        viewer_session_id="sid-1", attempt_id=attempt,
    )
    assert on_step is not None
    await on_step("打开编辑器")
    await _drain_pending()
    await on_step("提交最终发布", progress.SUBMIT_STATE_FINAL_STARTED)
    assert [call["json"]["attempt_id"] for call in _FakeClient.captured] == [
        attempt, attempt,
    ]
    assert _FakeClient.captured[-1]["json"]["submit_state"] == "final_submit_started"


async def test_on_step_swallows_post_errors(monkeypatch):
    monkeypatch.setattr(progress.httpx, "AsyncClient", _BoomClient)
    on_step = progress.make_on_step(
        callback_url="http://x/cb", record_id=0, viewer_session_id="s"
    )
    assert on_step is not None
    # 调用方 await 不应抛(fire-and-forget);后台任务内部亦吞掉异常。
    await on_step("step")
    await _drain_pending()


async def test_yidian_final_checkpoint_is_awaited_and_errors_propagate(monkeypatch):
    _FakeClient.captured.clear()
    monkeypatch.setattr(progress.httpx, "AsyncClient", _FakeClient)
    on_step = progress.make_on_step(
        callback_url="http://127.0.0.1:9/cb", record_id=7, viewer_session_id="7"
    )
    assert on_step is not None
    await on_step("确认提交一点号审核")
    assert _FakeClient.captured[-1]["json"]["current_step"] == "确认提交一点号审核"

    monkeypatch.setattr(progress.httpx, "AsyncClient", _BoomClient)
    with pytest.raises(RuntimeError, match="callback endpoint down"):
        await on_step("确认提交一点号审核")


async def test_toutiao_final_checkpoint_persists_submit_state(monkeypatch):
    _FakeClient.captured.clear()
    monkeypatch.setattr(progress.httpx, "AsyncClient", _FakeClient)
    on_step = progress.make_on_step(
        callback_url="http://127.0.0.1:9/cb", record_id=11, viewer_session_id="11"
    )
    assert on_step is not None
    await on_step("提交今日头条最终发布", progress.SUBMIT_STATE_FINAL_STARTED)
    assert _FakeClient.captured[-1]["json"] == {
        "viewer_session_id": "11",
        "current_step": "提交今日头条最终发布",
        "submit_state": "final_submit_started",
    }

    monkeypatch.setattr(progress.httpx, "AsyncClient", _BoomClient)
    with pytest.raises(RuntimeError, match="callback endpoint down"):
        await on_step("提交今日头条最终发布", progress.SUBMIT_STATE_FINAL_STARTED)


async def test_final_confirmation_continuation_is_strict_and_preserved(monkeypatch):
    _FakeClient.captured.clear()
    monkeypatch.setattr(progress.httpx, "AsyncClient", _FakeClient)
    on_step = progress.make_on_step(
        callback_url="http://127.0.0.1:9/cb", record_id=11, viewer_session_id="11"
    )
    assert on_step is not None
    await on_step("确认最终发布", progress.SUBMIT_STATE_FINAL_CONTINUATION)
    assert _FakeClient.captured[-1]["json"] == {
        "viewer_session_id": "11",
        "current_step": "确认最终发布",
        "submit_state": "final_submit_continuation",
    }

    monkeypatch.setattr(progress.httpx, "AsyncClient", _BoomClient)
    with pytest.raises(RuntimeError, match="callback endpoint down"):
        await on_step("确认最终发布", progress.SUBMIT_STATE_FINAL_CONTINUATION)


async def test_final_confirmation_end_is_strict_and_preserved(monkeypatch):
    _FakeClient.captured.clear()
    monkeypatch.setattr(progress.httpx, "AsyncClient", _FakeClient)
    on_step = progress.make_on_step(
        callback_url="http://127.0.0.1:9/cb", record_id=11, viewer_session_id="11"
    )
    assert on_step is not None
    await on_step("最终确认阶段结束", progress.SUBMIT_STATE_FINAL_CONTINUATION_END)
    assert _FakeClient.captured[-1]["json"] == {
        "viewer_session_id": "11",
        "current_step": "最终确认阶段结束",
        "submit_state": "final_submit_continuation_end",
    }

    monkeypatch.setattr(progress.httpx, "AsyncClient", _BoomClient)
    with pytest.raises(RuntimeError, match="callback endpoint down"):
        await on_step(
            "最终确认阶段结束", progress.SUBMIT_STATE_FINAL_CONTINUATION_END
        )


# ── on_step 形参契约(增量接入探测锚点)──────────────────────────────────────


def test_base_publish_declares_on_step():
    from app.publishers.base import OnStep, Publisher

    params = inspect.signature(Publisher.publish).parameters
    assert "on_step" in params
    assert OnStep is not None


def test_toutiao_publish_declares_on_step():
    from app.publishers.toutiao import ToutiaoPublisher

    assert "on_step" in inspect.signature(ToutiaoPublisher.publish).parameters
