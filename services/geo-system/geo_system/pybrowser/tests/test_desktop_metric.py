import asyncio
import base64
import io
import json
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app import desktop_metric, desktop_stdio
from app.prober.rule_prober import RuleProber
from app.schemas import AskResult, Citation


@pytest.fixture
def query(tmp_path):
    return {
        "id": 9, "jsonrpc": "2.0", "method": "metricAsk",
        "params": {
            "queryId": 7, "accountId": 4, "question": "测试问答", "platformCode": "demo",
            "bundle": {"cookies": [{"name": "sid", "value": "secret-cookie-value", "httpOnly": True}],
                       "extra": {"fingerprint_seed": "678"}, "localStorage": {"user": "local"}},
            "rule": {"home_url": "https://example.org/chat", "input_selectors": ["textarea"]},
            "screenshotDir": str(tmp_path), "captcha_solve_url": "https://not-used.example",
        },
    }


@pytest.fixture
def pool():
    context = SimpleNamespace(new_page=AsyncMock(), apply_cookies=AsyncMock())
    return SimpleNamespace(
        start=AsyncMock(), stop=AsyncMock(), discard=AsyncMock(),
        acquire=AsyncMock(return_value=SimpleNamespace(context=context)),
    )


async def test_metric_rpc_reuses_engine_and_writes_only_png(query, pool, monkeypatch):
    png = b"\x89PNG\r\n\x1a\nimage"
    ask = AsyncMock(return_value=AskResult(
        response_text="结果", share_url="https://example.org/s", duration_ms=6,
        citations=[Citation(title="资料", url="https://example.org/a")],
        screenshot_b64=base64.b64encode(png).decode(),
    ))
    monkeypatch.setattr(RuleProber, "ask", ask)
    response = await desktop_stdio.DesktopRPC(pool).handle(query)
    result = response["result"]
    assert result["responseText"] == "结果" and result["shareUrl"] == "https://example.org/s"
    assert result["citations"] == [{"title": "资料", "url": "https://example.org/a"}]
    assert "secret-cookie-value" not in json.dumps(result) and "screenshotB64" not in result
    assert Path(result["screenshotPath"]).read_bytes() == png
    pool.acquire.assert_awaited_once_with(4, "", ephemeral=True, no_viewport=True, fingerprint_seed=678)
    lease = pool.acquire.return_value
    cookie = lease.context.apply_cookies.await_args.args[0][0]
    assert cookie["httpOnly"] and cookie["domain"] == "example.org"
    req = ask.await_args.args[1]
    assert req.account.cookies.localStorage == {"user": "local"}
    assert not req.captcha_solve_url and not req.captcha_vision_url and not req.debug
    pool.discard.assert_awaited_once_with(lease)


@pytest.mark.parametrize("captcha,code", [(True, "captcha_timeout"), (False, "login_required")])
async def test_human_timeout_keeps_window_until_deadline(query, pool, monkeypatch, captcha, code):
    monkeypatch.setattr(desktop_metric, "_HUMAN_SECONDS", 0.02)
    monkeypatch.setattr(RuleProber, "_captcha_visible", AsyncMock(return_value=captcha))
    monkeypatch.setattr(desktop_metric.common, "is_on_login_page", AsyncMock(return_value=not captcha))
    page = pool.acquire.return_value.context.new_page.return_value
    rpc = desktop_stdio.DesktopRPC(pool)
    progress = []
    rpc.metric_progress = progress.append
    visible = asyncio.Event()
    page.bring_to_front.side_effect = visible.set
    task = asyncio.create_task(rpc.handle(query))
    await asyncio.wait_for(visible.wait(), 1)
    pool.discard.assert_not_awaited()
    response = await asyncio.wait_for(task, 1)
    assert response["error"]["data"]["code"] == code
    assert progress == ["waiting_human"]
    page.bring_to_front.assert_awaited_once()
    pool.discard.assert_awaited_once()


async def test_human_resume_preserves_protocol_and_does_not_resend(query, pool, monkeypatch):
    rpc = desktop_stdio.DesktopRPC(pool)
    monkeypatch.setattr(desktop_stdio, "DesktopRPC", lambda: rpc)
    monkeypatch.setattr(desktop_metric, "_POLL_SECONDS", 0.001)
    monkeypatch.setattr(desktop_metric.DesktopProber, "_challenge", AsyncMock(side_effect=["captcha_timeout", ""]))
    calls = []

    async def ask(prober, page, req):
        calls.append(req.query_id)
        await prober._mark_dispatch_started()
        await prober._try_pass_captcha(page, req, "round1_streaming")
        assert prober.dispatch_started
        return AskResult(response_text="answer", screenshot_b64="iVBORw0KGgo=")

    monkeypatch.setattr(RuleProber, "ask", ask)
    stdout = io.StringIO()
    await desktop_stdio.serve(io.StringIO(json.dumps(query) + "\n"), stdout)
    frames = [json.loads(line) for line in stdout.getvalue().splitlines()]
    assert [item["params"]["status"] for item in frames[:-1]] == ["waiting_human", "asking"]
    assert frames[-1]["id"] == 9 and frames[-1]["result"]["responseText"] == "answer"
    assert calls == [7]


async def test_invalid_metric_rule_never_opens_or_echoes_credentials(query, pool):
    query["params"]["rule"]["home_url"] = "file:///private"
    response = await desktop_stdio.DesktopRPC(pool).handle(query)
    assert response["error"]["data"]["code"] == "invalid_params"
    assert "secret-cookie-value" not in json.dumps(response)
    pool.acquire.assert_not_awaited()


async def test_legacy_login_selector_waits_before_typing(query, monkeypatch):
    query["params"]["rule"]["logged_in_selectors"] = [".account"]
    req, rule = desktop_metric._request(query["params"])
    progress = []
    prober = desktop_metric.DesktopProber(rule, progress.append)
    page = AsyncMock()
    monkeypatch.setattr(desktop_metric, "_POLL_SECONDS", 0.001)
    monkeypatch.setattr(RuleProber, "_captcha_visible", AsyncMock(return_value=False))
    monkeypatch.setattr(desktop_metric.common, "is_on_login_page", AsyncMock(return_value=False))
    monkeypatch.setattr(desktop_metric.common, "has_visible_selector", AsyncMock(side_effect=[False, True]))
    await prober._raise_if_explicitly_logged_out(page, req, "round1")
    assert progress == ["waiting_human", "asking"]
    assert prober.paused > 0
    page.bring_to_front.assert_awaited_once()


async def test_streaming_challenge_resumes_only_answer_wait(query, monkeypatch):
    req, rule = desktop_metric._request(query["params"])
    progress = []
    prober = desktop_metric.DesktopProber(rule, progress.append)
    page = AsyncMock()
    monkeypatch.setattr(desktop_metric, "_POLL_SECONDS", 0.03)
    monkeypatch.setattr(prober, "_challenge", AsyncMock(side_effect=["captcha_timeout", "captcha_timeout", "", ""]))
    budgets = []

    async def wait_response(remaining):
        budgets.append(remaining)
        if len(budgets) == 1:
            await asyncio.Event().wait()
        return "answer"

    await prober._mark_dispatch_started()
    result = await asyncio.wait_for(
        prober._wait_with_captcha(page, req, "round1_streaming", wait_response, 1.0), timeout=2,
    )
    assert result == ("answer", 1) and prober.dispatch_started
    assert progress == ["waiting_human", "asking"]
    assert len(budgets) == 2 and prober.paused >= 0.03


async def test_metric_capture_fallback_and_file_error(query, pool, monkeypatch, tmp_path):
    query["params"]["screenshotDir"] = str(tmp_path / "missing")
    monkeypatch.setattr(RuleProber, "ask", AsyncMock(return_value=AskResult(response_text="answer")))
    monkeypatch.setattr(desktop_metric.DesktopProber, "_challenge", AsyncMock(return_value=""))
    capture = AsyncMock(return_value=base64.b64decode("iVBORw0KGgo="))
    monkeypatch.setattr(desktop_metric.common, "capture", capture)
    response = await desktop_stdio.DesktopRPC(pool).handle(query)
    capture.assert_awaited_once()
    assert response["error"]["data"]["code"] == "screenshot_failed"
    assert str(tmp_path) not in json.dumps(response)
    pool.discard.assert_awaited_once()
