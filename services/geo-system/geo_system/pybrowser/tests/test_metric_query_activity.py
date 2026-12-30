"""The account owner may be reclaimed only after PyBrowser released its page."""

from __future__ import annotations

import asyncio
from types import SimpleNamespace

import pytest

from app.api import metric as metric_api


@pytest.mark.asyncio
async def test_metric_query_activity_covers_handler_and_finally(monkeypatch: pytest.MonkeyPatch) -> None:
    activity = metric_api.MetricQueryActivity()
    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(metric_query_activity=activity)))
    query = SimpleNamespace(query_id=42, expected_executor_instance_id='', dispatch_owner='')
    started = asyncio.Event()
    finish = asyncio.Event()

    async def fake_ask(_query: object, _request: object) -> object:
        started.set()
        await finish.wait()
        return object()

    monkeypatch.setattr(metric_api, "_metric_ask_impl", fake_ask)
    task = asyncio.create_task(metric_api.metric_ask(query, request))
    await asyncio.wait_for(started.wait(), 1)
    assert await metric_api.metric_query_active(42, request) == {
        "query_id": 42, "active": True, "instance_id": activity.instance_id
    }
    finish.set()
    await task
    assert await metric_api.metric_query_active(42, request) == {
        "query_id": 42, "active": False, "instance_id": activity.instance_id
    }


@pytest.mark.asyncio
async def test_metric_query_activity_clears_after_error(monkeypatch: pytest.MonkeyPatch) -> None:
    activity = metric_api.MetricQueryActivity()
    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(metric_query_activity=activity)))
    query = SimpleNamespace(query_id=43, expected_executor_instance_id='', dispatch_owner='')

    async def failed_ask(_query: object, _request: object) -> object:
        raise RuntimeError("transport failed")

    monkeypatch.setattr(metric_api, "_metric_ask_impl", failed_ask)
    with pytest.raises(RuntimeError, match="transport failed"):
        await metric_api.metric_ask(query, request)
    assert not activity.active(43)


def test_metric_query_activity_keeps_uncertain_cleanup_blocked() -> None:
    activity = metric_api.MetricQueryActivity()
    activity.begin(44)
    activity.mark_uncertain(44)
    activity.end(44)
    assert activity.active(44)



@pytest.mark.asyncio
async def test_metric_query_rejects_changed_executor_before_ask(monkeypatch: pytest.MonkeyPatch) -> None:
    activity = metric_api.MetricQueryActivity()
    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(metric_query_activity=activity)))
    query = SimpleNamespace(query_id=45, expected_executor_instance_id="previous-process", dispatch_owner="worker-old")
    called = False

    async def fake_ask(_query: object, _request: object) -> object:
        nonlocal called
        called = True
        return object()

    monkeypatch.setattr(metric_api, "_metric_ask_impl", fake_ask)
    result = await metric_api.metric_ask(query, request)
    assert result.failure_reason == "executor_instance_changed"
    assert result.dispatch_state == "not_started"
    assert not called
    assert not activity.active(45)


@pytest.mark.asyncio
async def test_metric_instance_endpoint_matches_activity() -> None:
    activity = metric_api.MetricQueryActivity()
    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(metric_query_activity=activity)))
    assert await metric_api.metric_instance(request) == {"instance_id": activity.instance_id}



@pytest.mark.asyncio
async def test_metric_quiesce_blocks_late_ask_but_allows_new_owner(monkeypatch: pytest.MonkeyPatch) -> None:
    activity = metric_api.MetricQueryActivity()
    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(metric_query_activity=activity)))
    old = SimpleNamespace(query_id=46, dispatch_owner="old-owner", expected_executor_instance_id=activity.instance_id)
    new = SimpleNamespace(query_id=46, dispatch_owner="new-owner", expected_executor_instance_id=activity.instance_id)
    calls = 0

    async def fake_ask(_query: object, _request: object) -> object:
        nonlocal calls
        calls += 1
        return object()

    monkeypatch.setattr(metric_api, "_metric_ask_impl", fake_ask)
    quiesce = metric_api.MetricQueryQuiesceRequest(
        dispatch_owner="old-owner", expected_instance_id=activity.instance_id
    )
    result = await metric_api.metric_query_quiesce(46, quiesce, request)
    assert result["matched"] and not result["active"]
    rejected = await metric_api.metric_ask(old, request)
    assert rejected.failure_reason == "executor_quiesced"
    assert rejected.dispatch_state == "not_started"
    assert calls == 0
    await metric_api.metric_ask(new, request)
    assert calls == 1


@pytest.mark.asyncio
async def test_metric_quiesce_active_or_wrong_instance_fails_closed() -> None:
    activity = metric_api.MetricQueryActivity()
    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(metric_query_activity=activity)))
    assert activity.begin(47, "old-owner")
    req = metric_api.MetricQueryQuiesceRequest(
        dispatch_owner="old-owner", expected_instance_id=activity.instance_id
    )
    result = await metric_api.metric_query_quiesce(47, req, request)
    assert result["matched"] and result["active"]
    activity.end(47)
    result = await metric_api.metric_query_quiesce(47, req, request)
    assert result["matched"] and not result["active"]
    wrong = metric_api.MetricQueryQuiesceRequest(
        dispatch_owner="other-owner", expected_instance_id="other-process"
    )
    result = await metric_api.metric_query_quiesce(47, wrong, request)
    assert not result["matched"] and result["active"]
