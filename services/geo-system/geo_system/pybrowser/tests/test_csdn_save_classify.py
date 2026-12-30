"""CSDN saveArticle 发布结果分诊的纯函数单测(不需真浏览器)。

背景(线上 record 385 故障根因):CSDN 发布是纯 XHR(bizapi.csdn.net/.../saveArticle),
发布失败时业务错误只落在该 XHR 响应体 JSON {code,msg} 里、前端只弹转瞬即逝 toast;旧代码只
轮询 body 文案判定,抓不到响应体,60s 后吐无用的 UnknownError("未检测到成功信号")。修复=点
发布前用 browserkit.wait_response 订阅 saveArticle,拿 {code,msg} 即精确分诊、回传 CSDN 原话。

本测用 debug-385 的【真实响应体】作核心回归护栏:code=400 / msg="请使用已绑定的微信扫码"
(CSDN 账号安全风控,要求已绑定微信扫码二次验证)必须被判为 Captcha 并把原话回传。
"""

import asyncio
import os
from unittest.mock import AsyncMock

import pytest

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.errors import (  # noqa: E402
    AccountBannedError,
    CaptchaError,
    ContentRejectedError,
    PlatformDownError,
    RateLimitError,
    UnknownError,
)
from app.publishers import csdn as csdn_mod  # noqa: E402
from app.publishers.csdn import (  # noqa: E402
    CsdnPublisher,
    _EXTRACT_FROM_MANAGE_JS,
    _MARK_EDITABLE_TAG_INPUT_JS,
    _body_structure_preserved,
    _classify_save_error,
    _is_final_publish_save_request,
    _parse_save_result,
    _save_error_if_any,
    _save_succeeded,
    _wait_final_publish_save_response,
)

# debug-385 seq 233 saveArticle 的真实响应体(逐字节)。
REAL_BODY = (
    '{"code":400,"traceId":"854421a2-3267-4d5f-8e74-320a9b06f7f7",'
    '"data":null,"msg":"请使用已绑定的微信扫码"}'
)


@pytest.mark.parametrize(
    ("method", "url", "body", "accepted"),
    [
        ("POST", "https://bizapi.csdn.net/blog-console-api/v1/postedit/saveArticle", '{"status":0}', True),
        ("POST", "https://bizapi.csdn.net/blog-console-api/v1/postedit/saveArticle", '{"status":2}', False),
        ("POST", "https://bizapi.csdn.net/blog-console-api/v3/mdeditor/saveArticle", '{"pubStatus":"publish"}', True),
        ("POST", "https://bizapi.csdn.net/blog-console-api/v3/mdeditor/saveArticle", '{"pubStatus":"draft"}', False),
        ("POST", "https://bizapi.csdn.net/blog-console-api/v1/postedit/saveArticle", '{"status":0,"pubStatus":"draft"}', False),
        ("GET", "https://bizapi.csdn.net/blog-console-api/v3/mdeditor/saveArticle", '{"pubStatus":"publish"}', False),
        ("POST", "https://example.com/saveArticle", '{"pubStatus":"publish"}', False),
        ("POST", "https://bizapi.csdn.net/blog-console-api/v3/mdeditor/saveArticle", "not-json", False),
    ],
)
def test_final_save_request_requires_publish_intent(method, url, body, accepted):
    request = type("Request", (), {"method": method, "url": url, "post_data": body})()
    assert _is_final_publish_save_request(request) is accepted


@pytest.mark.asyncio
@pytest.mark.parametrize("final_body", ['{"code":200,"msg":"ok"}', '{"code":400,"msg":"请使用已绑定的微信扫码"}'])
async def test_final_save_listener_ignores_preclick_and_draft_responses(final_body):
    class Page:
        def __init__(self):
            self.listeners = {}

        def on(self, event, handler):
            self.listeners[event] = handler

        def remove_listener(self, event, handler):
            if self.listeners.get(event) is handler:
                del self.listeners[event]

    class Response:
        status = 200

        def __init__(self, request, body):
            self.request = request
            self.body = body

        async def text(self):
            return self.body

    page = Page()
    armed = False
    requests_seen: list[str] = []
    listener = asyncio.create_task(
        _wait_final_publish_save_response(
            page, lambda: armed, 2.0, lambda: requests_seen.append("publish")
        )
    )
    await asyncio.sleep(0)

    def emit(pub_status, body):
        request = type("Request", (), {
            "method": "POST",
            "url": "https://bizapi.csdn.net/blog-console-api/v1/postedit/saveArticle",
            "post_data": '{"status":' + ('0' if pub_status == 'publish' else '2') + '}',
        })()
        page.listeners["request"](request)
        page.listeners["response"](Response(request, body))

    emit("publish", '{"code":200}')
    old_request = type("Request", (), {
        "method": "POST",
        "url": "https://bizapi.csdn.net/blog-console-api/v1/postedit/saveArticle",
        "post_data": '{"status":0}',
    })()
    page.listeners["request"](old_request)
    armed = True
    page.listeners["response"](Response(old_request, '{"code":200}'))
    emit("draft", '{"code":200}')
    await asyncio.sleep(0)
    assert not listener.done()
    assert requests_seen == []
    emit("publish", final_body)
    assert await listener == (200, final_body)
    assert requests_seen == ["publish"]
    assert _save_succeeded(listener) is ('"code":200' in final_body)
    if '"code":400' in final_body:
        assert isinstance(_save_error_if_any(listener), CaptchaError)
    assert page.listeners == {}


# ── _parse_save_result:解析 {code,msg} ────────────────────────────────────────
def test_parse_real_body():
    assert _parse_save_result(REAL_BODY) == (400, "请使用已绑定的微信扫码")


def test_parse_success_200():
    assert _parse_save_result('{"code":200,"msg":"success","data":{"id":1}}') == (200, "success")


def test_parse_message_fallback_key():
    # 无 msg 时回落 message 键。
    assert _parse_save_result('{"code":400,"message":"x"}') == (400, "x")


def test_parse_non_json_and_empty_are_safe():
    assert _parse_save_result("") == (None, "")
    assert _parse_save_result("<html>502 Bad Gateway</html>") == (None, "")
    assert _parse_save_result("[1,2,3]") == (None, "")   # JSON 数组(非对象)
    assert _parse_save_result('{"msg":"x"}') == (None, "x")  # 无 code


# ── _classify_save_error:业务失败 → 精确 ErrorCode + 回传原话 ────────────────────
def test_classify_real_case_is_captcha_with_original_message():
    err = _classify_save_error(400, "请使用已绑定的微信扫码")
    assert isinstance(err, CaptchaError)
    assert err.code.value == "captcha"
    assert err.message == "CSDN:请使用已绑定的微信扫码"  # 回传 CSDN 原话


def test_classify_branches():
    cases = [
        ("内容含有敏感词,请修改后重试", ContentRejectedError, "content_rejected"),
        ("操作过于频繁,请稍后再试", RateLimitError, "rate_limit"),
        ("账号存在违规行为已被冻结", AccountBannedError, "account_banned"),
        ("实名认证后才能发布", CaptchaError, "captcha"),
        ("系统繁忙", UnknownError, "unknown"),
    ]
    for msg, exp_type, exp_code in cases:
        err = _classify_save_error(400, msg)
        assert isinstance(err, exp_type), f"{msg!r} -> {type(err).__name__}"
        assert err.code.value == exp_code


def test_classify_empty_msg_still_carries_code():
    err = _classify_save_error(500, "")
    assert isinstance(err, UnknownError)
    assert "code=500" in err.message


# ── _save_error_if_any:轮询期间的 future 状态机 ──────────────────────────────────
def _done_future(result):
    loop = asyncio.new_event_loop()
    try:
        fut = loop.create_future()
        fut.set_result(result)
        return fut
    finally:
        loop.close()


def test_save_error_if_any_real_400_is_captcha():
    err = _save_error_if_any(_done_future((400, REAL_BODY)))
    assert isinstance(err, CaptchaError)
    assert err.message == "CSDN:请使用已绑定的微信扫码"


def test_save_error_if_any_success_200_is_none():
    assert _save_error_if_any(_done_future((200, '{"code":200,"msg":"ok"}'))) is None


def test_save_error_if_any_pending_is_none():
    loop = asyncio.new_event_loop()
    try:
        fut = loop.create_future()  # 未完成
        assert _save_error_if_any(fut) is None
    finally:
        fut.cancel()
        loop.close()


def test_save_error_if_any_http_status_fallback():
    # 响应体无业务 code,但 HTTP status>=400 → 兜底判失败(非 None)。
    assert _save_error_if_any(_done_future((400, "<html>bad</html>"))) is not None
    # HTTP 200 + 无 code → None(交回既有判定)。
    assert _save_error_if_any(_done_future((200, "<html>ok</html>"))) is None


def test_save_succeeded_requires_authoritative_success_response():
    assert _save_succeeded(_done_future((200, '{"code":200,"msg":"ok"}'))) is True
    assert _save_succeeded(_done_future((200, '{"code":400,"msg":"bad"}'))) is False
    assert _save_succeeded(_done_future((200, "<html>ok</html>"))) is False
    assert _save_succeeded(_done_future((503, "<html>bad</html>"))) is False


def test_csdn_body_structure_gate_rejects_plain_text_degradation():
    expected = "<h2>标题</h2><ul><li><strong>加粗列表</strong></li></ul>"
    assert _body_structure_preserved(expected, expected) is True
    assert _body_structure_preserved(expected, "<p>标题 加粗列表</p>") is False


class _ConfirmLocator:
    first: "_ConfirmLocator"

    def __init__(self, events: list[str]) -> None:
        self.first = self
        self.events = events

    async def count(self) -> int:
        return 1

    async def click(self, timeout: int = 0) -> None:
        del timeout
        self.events.append("click")


class _ConfirmPage:
    def __init__(self, events: list[str]) -> None:
        self.loc = _ConfirmLocator(events)

    def locator(self, selector: str) -> _ConfirmLocator:
        assert selector == '[data-geo-click="1"]'
        return self.loc


@pytest.mark.asyncio
async def test_confirmation_continuation_runs_only_immediately_before_click(monkeypatch) -> None:
    events: list[str] = []
    page = _ConfirmPage(events)

    async def _eval(_page, _script, default=None, _func=None, _arg=None):
        del _page, _script, default, _arg
        return "确认发布"

    async def _checkpoint() -> None:
        events.append("continuation")

    monkeypatch.setattr("app.publishers.csdn.bk.eval_script", _eval)
    clicked = await CsdnPublisher()._click_by_texts(
        page, 1.0, ["确认发布"], before_click=_checkpoint
    )

    assert clicked is True
    assert events == ["continuation", "click"]


@pytest.mark.asyncio
async def test_short_publish_label_requires_dialog_scope_and_checkpoint(monkeypatch) -> None:
    events: list[str] = []
    page = _ConfirmPage(events)

    async def _eval(_page, _script, default=None, _func=None, _arg=None):
        del _page, _script, default, _func
        if _arg is None:
            return None
        assert _arg == {"texts": ["发布"], "dialogOnly": True}
        return "发布"

    async def _checkpoint() -> None:
        events.append("continuation")

    monkeypatch.setattr("app.publishers.csdn.bk.eval_script", _eval)
    assert await CsdnPublisher()._click_by_texts(
        page, 1.0, ["发布"], before_click=_checkpoint, dialog_only=True
    )
    assert events == ["continuation", "click"]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("body", "expected_error"),
    [
        ('{"code":200,"msg":"success"}', None),
        ('{"code":400,"msg":"请使用已绑定的微信扫码"}', CaptchaError),
    ],
)
async def test_final_save_response_before_confirmation_probe_skips_second_click(
    monkeypatch, body: str, expected_error: type[Exception] | None
) -> None:
    events: list[str] = []
    clicked = asyncio.Event()
    receipt_ready = asyncio.Event()
    real_sleep = asyncio.sleep

    class _PublishButton:
        async def click(self, timeout: int = 0, trial: bool = False) -> None:
            del timeout
            if trial:
                events.append("trial")
                return
            events.append("publish")
            clicked.set()

    async def _wait_save(_page, _armed, _timeout, _on_request_seen):
        await clicked.wait()
        receipt_ready.set()
        return (200, body)

    async def _sleep(delay: float) -> None:
        if delay == 1.5:
            await receipt_ready.wait()
        await real_sleep(0)

    async def _step(_message: str, state: str) -> None:
        events.append(state)

    publisher = CsdnPublisher()
    monkeypatch.setattr(publisher, "_find_publish_button", AsyncMock(return_value=_PublishButton()))
    monkeypatch.setattr(publisher, "_dismiss_overlays", AsyncMock())
    monkeypatch.setattr(publisher, "_click_by_texts", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_grab_article_url", AsyncMock(return_value=""))
    monkeypatch.setattr("app.publishers.csdn._wait_final_publish_save_response", _wait_save)
    monkeypatch.setattr("app.publishers.csdn.asyncio.sleep", _sleep)

    if expected_error is None:
        assert await publisher._click_publish_and_extract(object(), "title", _step) == ""
    else:
        with pytest.raises(expected_error):
            await publisher._click_publish_and_extract(object(), "title", _step)
    publisher._click_by_texts.assert_not_awaited()
    assert events == ["trial", "final_submit_started", "publish"]


@pytest.mark.asyncio
async def test_short_dialog_confirmation_can_complete_one_final_request(monkeypatch) -> None:
    events: list[str] = []
    request_sent = asyncio.Event()

    class PublishButton:
        async def click(self, timeout: int = 0, trial: bool = False) -> None:
            del timeout
            if not trial:
                events.append("initial_click")

    async def confirm(
        _page, _timeout, _texts, *, before_click, stop_if,
        dialog_only=False, final_confirmation=False, desktop_execution=False,
    ):
        assert desktop_execution is False
        assert not stop_if()
        if not dialog_only:
            return False
        await before_click()
        events.append("dialog_click")
        request_sent.set()
        return True

    async def wait_save(_page, _armed, _timeout, on_request_seen):
        await request_sent.wait()
        on_request_seen()
        return (200, '{"code":200,"msg":"ok"}')

    async def step(_message: str, state: str) -> None:
        events.append(state)

    publisher = CsdnPublisher()
    monkeypatch.setattr(publisher, "_find_publish_button", AsyncMock(return_value=PublishButton()))
    monkeypatch.setattr(publisher, "_dismiss_overlays", AsyncMock())
    monkeypatch.setattr(publisher, "_click_by_texts", confirm)
    monkeypatch.setattr(publisher, "_grab_article_url", AsyncMock(return_value=""))
    monkeypatch.setattr("app.publishers.csdn._wait_final_publish_save_response", wait_save)

    assert await publisher._click_publish_and_extract(object(), "title", step) == ""
    assert events == [
        "final_submit_started", "initial_click", "final_submit_continuation",
        "dialog_click", "final_submit_continuation_end",
    ]


@pytest.mark.asyncio
async def test_blocked_publish_button_stops_before_final_checkpoint(monkeypatch) -> None:
    calls: list[str] = []

    class BlockedButton:
        async def click(self, timeout: int = 0, trial: bool = False) -> None:
            del timeout
            calls.append("trial" if trial else "publish")
            if trial:
                raise TimeoutError("button covered")

    publisher = CsdnPublisher()
    monkeypatch.setattr(publisher, "_find_publish_button", AsyncMock(return_value=BlockedButton()))
    monkeypatch.setattr(publisher, "_dismiss_overlays", AsyncMock())
    monkeypatch.setattr(publisher, "_guard_login_captcha_ban", AsyncMock())
    checkpoint = AsyncMock()

    with pytest.raises(PlatformDownError, match="最终提交前中止"):
        await publisher._click_publish_and_extract(object(), "title", checkpoint)

    assert calls == ["trial"]
    checkpoint.assert_not_awaited()
    publisher._guard_login_captcha_ban.assert_awaited_once()


@pytest.mark.asyncio
async def test_csdn_receipt_listener_starts_after_manual_wait_before_single_click(monkeypatch) -> None:
    events: list[str] = []
    waiting = asyncio.Event()
    release = asyncio.Event()
    clicked = asyncio.Event()

    class Button:
        async def click(self, timeout: int = 0, trial: bool = False) -> None:
            del timeout
            if trial:
                events.append("trial")
                return
            events.append("click")
            clicked.set()
            raise RuntimeError("ambiguous delivery")

    async def checkpoint(_step: str, _detail: str) -> None:
        events.append("checkpoint")
        waiting.set()
        await release.wait()

    async def wait_save(_page, _armed, _timeout, _request_seen):
        events.append("listener")
        await clicked.wait()
        return (200, '{"code":200,"msg":"ok"}')

    publisher = CsdnPublisher()
    monkeypatch.setattr(publisher, "_find_publish_button", AsyncMock(return_value=Button()))
    monkeypatch.setattr(publisher, "_dismiss_overlays", AsyncMock())
    monkeypatch.setattr("app.publishers.csdn._wait_final_publish_save_response", wait_save)

    task = asyncio.create_task(publisher._click_publish_and_extract(object(), "title", checkpoint))
    await waiting.wait()
    await asyncio.sleep(0)
    assert events == ["trial", "checkpoint"]
    assert not clicked.is_set()

    release.set()
    assert await task == ""
    assert events == ["trial", "checkpoint", "listener", "click"]


@pytest.mark.asyncio
async def test_final_save_request_without_response_skips_confirmation(monkeypatch) -> None:
    events: list[str] = []
    clicked = asyncio.Event()
    request_seen = asyncio.Event()
    real_sleep = asyncio.sleep

    class PublishButton:
        async def click(self, timeout: int = 0, trial: bool = False) -> None:
            del timeout
            if trial:
                return
            events.append("publish")
            clicked.set()

    async def wait_save(_page, _armed, _timeout, on_request_seen):
        await clicked.wait()
        on_request_seen()
        request_seen.set()
        await asyncio.Event().wait()

    async def sleep(delay: float) -> None:
        if delay == 1.5:
            await request_seen.wait()
        await real_sleep(0)

    async def step(_message: str, state: str) -> None:
        events.append(state)

    publisher = CsdnPublisher()
    monkeypatch.setattr(publisher, "_find_publish_button", AsyncMock(return_value=PublishButton()))
    monkeypatch.setattr(publisher, "_dismiss_overlays", AsyncMock())
    monkeypatch.setattr(publisher, "_click_by_texts", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_body_matches", AsyncMock(return_value=True))
    monkeypatch.setattr("app.publishers.csdn._wait_final_publish_save_response", wait_save)
    monkeypatch.setattr("app.publishers.csdn.asyncio.sleep", sleep)

    with pytest.raises(CaptchaError):
        await publisher._click_publish_and_extract(object(), "title", step)
    publisher._click_by_texts.assert_not_awaited()
    assert events == ["final_submit_started", "publish"]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("body", "error_type"),
    [('{"code":200,"msg":"ok"}', None), ('{"code":400,"msg":"请使用已绑定的微信扫码"}', CaptchaError)],
)
async def test_ambiguous_primary_click_passively_waits_for_bound_save_receipt(
    monkeypatch, body: str, error_type
) -> None:
    clicked = asyncio.Event()
    click_count = 0

    class Button:
        async def click(self, timeout: int = 0, trial: bool = False) -> None:
            nonlocal click_count
            del timeout
            if trial:
                return
            click_count += 1
            clicked.set()
            raise RuntimeError("execution context destroyed")

    async def wait_save(_page, _armed, _timeout, _request_seen):
        await clicked.wait()
        return (200, body)

    publisher = CsdnPublisher()
    monkeypatch.setattr(publisher, "_find_publish_button", AsyncMock(return_value=Button()))
    monkeypatch.setattr(publisher, "_dismiss_overlays", AsyncMock())
    publisher._click_by_texts = AsyncMock(side_effect=AssertionError("no second click"))
    publisher._body_matches = AsyncMock(side_effect=AssertionError("no DOM polling"))
    publisher._grab_article_url = AsyncMock(side_effect=AssertionError("no manual navigation"))
    monkeypatch.setattr("app.publishers.csdn._wait_final_publish_save_response", wait_save)
    checkpoint = AsyncMock()

    if error_type is None:
        assert await publisher._click_publish_and_extract(object(), "title", checkpoint) == ""
    else:
        with pytest.raises(error_type):
            await publisher._click_publish_and_extract(object(), "title", checkpoint)
    assert click_count == 1
    checkpoint.assert_awaited_once_with("提交 CSDN 最终发布", "final_submit_started")
    publisher._click_by_texts.assert_not_awaited()
    publisher._body_matches.assert_not_awaited()
    publisher._grab_article_url.assert_not_awaited()


@pytest.mark.asyncio
async def test_ambiguous_primary_click_without_bound_receipt_stays_unknown(monkeypatch) -> None:
    diagnostics: list[dict] = []

    class Button:
        async def click(self, timeout: int = 0, trial: bool = False) -> None:
            del timeout
            if trial:
                return
            raise RuntimeError("execution context destroyed")

    async def wait_save(_page, _armed, _timeout, _request_seen):
        await asyncio.Event().wait()

    publisher = CsdnPublisher()
    monkeypatch.setattr(publisher, "_find_publish_button", AsyncMock(return_value=Button()))
    monkeypatch.setattr(publisher, "_dismiss_overlays", AsyncMock())
    publisher._click_by_texts = AsyncMock(side_effect=AssertionError("no second click"))
    monkeypatch.setattr("app.publishers.csdn._wait_final_publish_save_response", wait_save)
    monkeypatch.setattr("app.publishers.csdn._AMBIGUOUS_CLICK_OBSERVATION_S", 0.01)
    monkeypatch.setattr(
        csdn_mod._log,
        "warning",
        lambda _message, **kwargs: diagnostics.append(kwargs["extra"]["fields"]),
    )

    with pytest.raises(UnknownError, match="未取得本次业务回执"):
        await publisher._click_publish_and_extract(object(), "title", AsyncMock())
    publisher._click_by_texts.assert_not_awaited()
    assert diagnostics == [
        {"platform": "csdn", "strategy": "csdn_primary_click_exception"},
        {"platform": "csdn", "strategy": "csdn_api_response_timeout"},
    ]


@pytest.mark.asyncio
async def test_ambiguous_confirmation_click_waits_for_save_receipt(monkeypatch) -> None:
    continuation = asyncio.Event()
    clicks = 0

    class Button:
        async def click(self, timeout: int = 0, trial: bool = False) -> None:
            nonlocal clicks
            del timeout
            if trial:
                return
            clicks += 1

    async def wait_save(_page, _armed, _timeout, _request_seen):
        await continuation.wait()
        return (200, '{"code":200,"msg":"ok"}')

    async def ambiguous_confirmation(
        _page, _timeout, _texts, *, before_click, stop_if,
        final_confirmation=False, desktop_execution=False, dialog_only=False,
    ):
        assert desktop_execution is False
        assert not stop_if()
        await before_click()
        continuation.set()
        raise UnknownError("confirmation delivery unknown")

    publisher = CsdnPublisher()
    monkeypatch.setattr(publisher, "_find_publish_button", AsyncMock(return_value=Button()))
    monkeypatch.setattr(publisher, "_dismiss_overlays", AsyncMock())
    publisher._click_by_texts = AsyncMock(side_effect=ambiguous_confirmation)
    publisher._body_matches = AsyncMock(side_effect=AssertionError("no DOM polling"))
    publisher._grab_article_url = AsyncMock(side_effect=AssertionError("no manual navigation"))
    monkeypatch.setattr("app.publishers.csdn._wait_final_publish_save_response", wait_save)
    checkpoint = AsyncMock()

    assert await publisher._click_publish_and_extract(object(), "title", checkpoint) == ""
    assert clicks == 1
    publisher._click_by_texts.assert_awaited_once()
    assert [call.args[1] for call in checkpoint.await_args_list] == [
        "final_submit_started", "final_submit_continuation"
    ]
    publisher._body_matches.assert_not_awaited()
    publisher._grab_article_url.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize("failure", ["confirmation_probe", "post_click_page_probe"])
async def test_post_click_probe_failure_keeps_bound_receipt_listener(
    monkeypatch, failure: str
) -> None:
    probe_failed = asyncio.Event()
    clicks = 0

    class Button:
        async def click(self, timeout: int = 0, trial: bool = False) -> None:
            nonlocal clicks
            del timeout
            if trial:
                return
            clicks += 1

    async def wait_save(_page, _armed, _timeout, _request_seen):
        await probe_failed.wait()
        return (200, '{"code":200,"msg":"ok"}')

    async def confirmation_probe(*_args, **_kwargs):
        probe_failed.set()
        raise RuntimeError("page context changed")

    async def page_probe(*_args, **_kwargs):
        probe_failed.set()
        raise RuntimeError("page context changed")

    publisher = CsdnPublisher()
    monkeypatch.setattr(publisher, "_find_publish_button", AsyncMock(return_value=Button()))
    monkeypatch.setattr(publisher, "_dismiss_overlays", AsyncMock())
    publisher._click_by_texts = AsyncMock(
        side_effect=confirmation_probe if failure == "confirmation_probe" else None,
        return_value=False,
    )
    publisher._body_matches = AsyncMock(
        side_effect=page_probe if failure == "post_click_page_probe" else None,
        return_value=False,
    )
    publisher._grab_article_url = AsyncMock(side_effect=AssertionError("no link required"))
    monkeypatch.setattr("app.publishers.csdn._wait_final_publish_save_response", wait_save)

    assert await publisher._click_publish_and_extract(object(), "title", AsyncMock()) == ""
    assert clicks == 1
    publisher._grab_article_url.assert_not_awaited()
    if failure == "confirmation_probe":
        publisher._body_matches.assert_not_awaited()
    else:
        assert publisher._click_by_texts.await_count == 2
        assert publisher._click_by_texts.await_args_list[1].kwargs["dialog_only"] is True


@pytest.mark.asyncio
async def test_business_accepted_stays_success_when_link_probe_fails(monkeypatch) -> None:
    class Button:
        async def click(self, timeout: int = 0, trial: bool = False) -> None:
            del timeout
            if trial:
                return

    async def wait_save(_page, _armed, _timeout, _request_seen):
        return (200, '{"code":200,"msg":"ok"}')

    publisher = CsdnPublisher()
    monkeypatch.setattr(publisher, "_find_publish_button", AsyncMock(return_value=Button()))
    monkeypatch.setattr(publisher, "_dismiss_overlays", AsyncMock())
    publisher._click_by_texts = AsyncMock(side_effect=AssertionError("no second click"))
    publisher._grab_article_url = AsyncMock(side_effect=RuntimeError("page closed"))
    monkeypatch.setattr("app.publishers.csdn._wait_final_publish_save_response", wait_save)

    assert await publisher._click_publish_and_extract(object(), "title", AsyncMock()) == ""
    publisher._click_by_texts.assert_not_awaited()
    publisher._grab_article_url.assert_awaited_once()


@pytest.mark.asyncio
@pytest.mark.parametrize("receipt_during", ["probe", "checkpoint"])
async def test_confirmation_stops_when_save_arrives_during_probe_or_checkpoint(
    monkeypatch, receipt_during: str
) -> None:
    events: list[str] = []
    page = _ConfirmPage(events)
    response_done = False

    async def _eval(_page, _script, default=None, _func=None, _arg=None):
        nonlocal response_done
        del _page, _script, default, _arg
        if receipt_during == "probe":
            response_done = True
        return "确认发布"

    async def _checkpoint() -> None:
        nonlocal response_done
        events.append("continuation")
        response_done = True

    monkeypatch.setattr("app.publishers.csdn.bk.eval_script", _eval)
    clicked = await CsdnPublisher()._click_by_texts(
        page,
        1.0,
        ["确认发布"],
        before_click=_checkpoint,
        stop_if=lambda: response_done,
    )

    assert clicked is False
    assert events == ([] if receipt_during == "probe" else ["continuation"])


@pytest.mark.asyncio
async def test_confirmation_click_failure_after_checkpoint_is_unknown(monkeypatch) -> None:
    events: list[str] = []
    page = _ConfirmPage(events)

    async def _fail_click(timeout: int = 0) -> None:
        del timeout
        events.append("click")
        raise RuntimeError("execution context destroyed")

    page.loc.click = _fail_click

    async def _eval(_page, _script, default=None, _func=None, _arg=None):
        del _page, _script, default, _arg
        return "确认发布"

    async def _checkpoint() -> None:
        events.append("continuation")

    monkeypatch.setattr("app.publishers.csdn.bk.eval_script", _eval)
    with pytest.raises(UnknownError, match="最终确认点击结果未知.*禁止自动重试"):
        await CsdnPublisher()._click_by_texts(
            page, 1.0, ["确认发布"], before_click=_checkpoint
        )

    assert events == ["continuation", "click"]


@pytest.mark.asyncio
async def test_absent_confirmation_emits_no_continuation(monkeypatch) -> None:
    events: list[str] = []

    async def _eval(*_args, **_kwargs):
        return ""

    class _Clock:
        value = 0.0

        def time(self) -> float:
            self.value += 1.0
            return self.value

    async def _no_sleep(_delay: float) -> None:
        return None

    async def _checkpoint() -> None:
        events.append("continuation")

    monkeypatch.setattr("app.publishers.csdn.bk.eval_script", _eval)
    monkeypatch.setattr(asyncio, "get_running_loop", lambda: _Clock())
    monkeypatch.setattr(asyncio, "sleep", _no_sleep)

    clicked = await CsdnPublisher()._click_by_texts(
        object(), 2.0, ["确认发布"], before_click=_checkpoint
    )

    assert clicked is False
    assert events == []


def test_tag_input_selector_contract_ignores_hidden_or_readonly_legacy_nodes():
    assert "el.disabled || el.readOnly || el.type === 'hidden'" in _MARK_EDITABLE_TAG_INPUT_JS
    assert "el.getClientRects().length === 0" in _MARK_EDITABLE_TAG_INPUT_JS
    assert "getBoundingClientRect" in _MARK_EDITABLE_TAG_INPUT_JS
    assert "data-geo-csdn-tag-input" in _MARK_EDITABLE_TAG_INPUT_JS


@pytest.mark.asyncio
async def test_tag_input_marker_selects_only_visible_editable_control() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        page = await browser.new_page()
        try:
            await page.set_content(
                '<input id="hidden-old" placeholder="文章标签" type="hidden">'
                '<input id="readonly-old" placeholder="文章标签" readonly>'
                '<input id="display-none-old" placeholder="文章标签" style="display:none">'
                '<input id="visible-current" role="combobox" placeholder="添加文章标签" '
                'style="display:block;width:180px;height:28px">'
            )

            locator = await CsdnPublisher()._find_editable_tag_input(  # noqa: SLF001
                page, 1.0
            )

            assert locator is not None
            assert await locator.get_attribute("id") == "visible-current"
            assert await page.locator(
                '[data-geo-csdn-tag-input="1"]'
            ).count() == 1
        finally:
            await browser.close()


def test_manage_verification_requires_one_title_match_and_never_falls_back_to_first():
    assert "unique.length === 1" in _EXTRACT_FROM_MANAGE_JS
    assert "return links[0].href" not in _EXTRACT_FROM_MANAGE_JS


def test_save_success_requires_transport_and_business_code():
    loop = asyncio.new_event_loop()
    try:
        accepted = loop.create_future()
        accepted.set_result((200, '{"code":200,"msg":"success"}'))
        gateway_error = loop.create_future()
        gateway_error.set_result((502, '{"code":200,"msg":"success"}'))
        assert _save_succeeded(accepted)
        assert not _save_succeeded(gateway_error)
    finally:
        loop.close()
