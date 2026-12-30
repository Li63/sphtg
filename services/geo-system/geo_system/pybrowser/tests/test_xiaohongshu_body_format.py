from __future__ import annotations

import asyncio
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.errors import PlatformDownError, UnknownError
from app.publishers import browserkit as bk
from app.publishers import formkit as fk
from app.publishers import xiaohongshu
from app.publishers.xiaohongshu import XiaohongshuPublisher
from app.schemas import Account, Article, PublishOpts


def _editor(root: object, *, priority: str = "dedicated") -> fk.DetectedEditor:
    return fk.DetectedEditor(
        kind="quill",
        selector='[data-geo-xhs-body="1"]',
        priority=priority,
        frame_scope="main",
        tag_name="div",
        locator=object(),
        root=root,
    )


def _arm_media(publisher: XiaohongshuPublisher, *paths: str) -> tuple[str, ...]:
    identities = tuple(f"url:https://ci.xiaohongshu.com/{index}.jpg" for index, _ in enumerate(paths))
    publisher._uploaded_media_sources = tuple(paths)  # noqa: SLF001
    publisher._uploaded_media_identities = identities  # noqa: SLF001
    return identities


@pytest.mark.parametrize(
    ("body", "state"),
    [
        ('{"data":{"note_id":"0123456789abcdef01234567"}}', "unknown"),
        ('{"code":1002,"message":"rejected"}', "rejected"),
        ('{"code":0,"data":{}}', "success"),
        ('{"code":1002,"data":{"note_id":"0123456789abcdef01234567"}}', "rejected"),
        ('{"success":false,"code":0,"data":{"note_id":"0123456789abcdef01234567"}}', "rejected"),
        ("<html>gateway</html>", "unknown"),
    ],
)
def test_note_response_state_accepts_explicit_success_without_id(
    body: str, state: str
) -> None:
    assert xiaohongshu._note_response_state(body) == state


def test_note_id_ignores_nested_error_payload() -> None:
    assert xiaohongshu._extract_note_id(  # noqa: SLF001
        '{"code":1002,"error":{"previous":{"note_id":"0123456789abcdef01234567"}}}'
    ) == ""


@pytest.mark.parametrize(
    ("method", "url", "payload", "accepted"),
    [
        ("GET", "https://edith.xiaohongshu.com/web_api/sns/v2/note", "", False),
        (
            "POST",
            "https://edith.xiaohongshu.com/web_api/sns/v2/note",
            '{"action":"autosave","image_list":["cover"]}',
            False,
        ),
        (
            "POST",
            "https://edith.xiaohongshu.com/web_api/sns/v2/note/upload",
            '{"action":"upload"}',
            False,
        ),
        (
            "POST",
            "https://edith.xiaohongshu.com/web_api/sns/v2/note",
            '{"title":"note","image_list":["cover"]}',
            True,
        ),
        (
            "POST",
            "https://edith.xiaohongshu.com/web_api/sns/v2/note/action",
            '{"action":"publish"}',
            True,
        ),
    ],
)
def test_final_note_response_requires_write_and_submit_semantics(
    method: str, url: str, payload: str, accepted: bool
) -> None:
    request = SimpleNamespace(method=method, post_data=payload)
    response = SimpleNamespace(url=url, request=request)
    assert xiaohongshu._is_final_note_response(response) is accepted  # noqa: SLF001




@pytest.mark.asyncio
async def test_upload_calibrates_ordered_media_identity_to_authoritative_files(
    monkeypatch,
) -> None:
    publisher = XiaohongshuPublisher()
    page = object()
    files = ("/tmp/cover.jpg", "/tmp/inline.jpg")
    identities = (
        "url:https://ci.xiaohongshu.com/new-cover.jpg",
        "id:new-inline-resource",
    )
    calibration_calls = 0

    async def evaluate(*_args, **kwargs):
        nonlocal calibration_calls
        if kwargs.get("_func") == xiaohongshu._PREPARE_MEDIA_UPLOAD_JS:
            return ["url:https://ci.xiaohongshu.com/avatar.jpg"]
        if kwargs.get("_func") == xiaohongshu._CALIBRATE_MEDIA_CONTAINER_JS:
            prior = kwargs["_arg"][1]
            assert prior == list(identities[:calibration_calls])
            calibration_calls += 1
            return {
                "status": "ok",
                "identities": list(identities[:calibration_calls]),
            }
        raise AssertionError("unexpected script")

    set_files = AsyncMock()
    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=True))
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bk, "set_files_on_input", set_files)

    await publisher._upload_images(page, list(files))  # noqa: SLF001

    assert [call.args for call in set_files.await_args_list] == [
        (page, '[data-geo-xhsimg="1"]', files[0]),
        (page, '[data-geo-xhsimg="1"]', files[1]),
    ]
    assert publisher._uploaded_media_sources == files  # noqa: SLF001
    assert publisher._uploaded_media_identities == identities  # noqa: SLF001


@pytest.mark.asyncio
async def test_upload_rejects_media_container_contaminated_by_old_draft(
    monkeypatch,
) -> None:
    publisher = XiaohongshuPublisher()

    async def evaluate(*_args, **kwargs):
        if kwargs.get("_func") == xiaohongshu._PREPARE_MEDIA_UPLOAD_JS:
            return ["url:https://ci.xiaohongshu.com/avatar.jpg"]
        if kwargs.get("_func") == xiaohongshu._CALIBRATE_MEDIA_CONTAINER_JS:
            return {
                "status": "contaminated",
                "identities": [
                    "url:https://ci.xiaohongshu.com/old-draft.jpg",
                    "url:https://ci.xiaohongshu.com/new-cover.jpg",
                ],
            }
        raise AssertionError("unexpected script")

    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=True))
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bk, "set_files_on_input", AsyncMock())

    with pytest.raises(PlatformDownError, match="无法将本次上传图片唯一映射"):
        await publisher._upload_images(object(), ["/tmp/cover.jpg"])  # noqa: SLF001


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("status", "identities"),
    [
        (
            "concurrent",
            [
                "url:https://ci.xiaohongshu.com/new-cover.jpg",
                "url:https://ci.xiaohongshu.com/unknown.jpg",
            ],
        ),
        (
            "reordered",
            [
                "url:https://ci.xiaohongshu.com/new-inline.jpg",
                "url:https://ci.xiaohongshu.com/new-cover.jpg",
            ],
        ),
        (
            "duplicate",
            [
                "url:https://ci.xiaohongshu.com/new-cover.jpg",
                "url:https://ci.xiaohongshu.com/new-cover.jpg",
            ],
        ),
        ("missing_prior", []),
    ],
)
async def test_upload_rejects_non_sequential_media_append(
    monkeypatch, status: str, identities: list[str]
) -> None:
    publisher = XiaohongshuPublisher()
    stable_cover = "url:https://ci.xiaohongshu.com/new-cover.jpg"
    calibration_calls = 0

    async def evaluate(*_args, **kwargs):
        nonlocal calibration_calls
        if kwargs.get("_func") == xiaohongshu._PREPARE_MEDIA_UPLOAD_JS:
            return ["url:https://ci.xiaohongshu.com/avatar.jpg"]
        if kwargs.get("_func") == xiaohongshu._CALIBRATE_MEDIA_CONTAINER_JS:
            calibration_calls += 1
            if calibration_calls == 1:
                return {"status": "ok", "identities": [stable_cover]}
            return {"status": status, "identities": identities}
        raise AssertionError("unexpected script")

    set_files = AsyncMock()
    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=True))
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bk, "set_files_on_input", set_files)

    with pytest.raises(PlatformDownError, match="无法将本次上传图片唯一映射"):
        await publisher._upload_images(  # noqa: SLF001
            object(), ["/tmp/cover.jpg", "/tmp/inline.jpg"]
        )

    assert [call.args[-1] for call in set_files.await_args_list] == [
        "/tmp/cover.jpg",
        "/tmp/inline.jpg",
    ]
    assert publisher._uploaded_media_sources == ()  # noqa: SLF001
    assert publisher._uploaded_media_identities == ()  # noqa: SLF001






@pytest.mark.asyncio
async def test_plain_body_fails_before_write_when_only_generic_title_or_comment_exists(
    monkeypatch,
) -> None:
    resolver = AsyncMock(return_value=None)
    execute = AsyncMock(side_effect=AssertionError("must fail before body write"))
    monkeypatch.setattr(fk, "resolve_body_editor", resolver)
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)

    with pytest.raises(PlatformDownError, match="未命中编辑区"):
        await XiaohongshuPublisher()._fill_body(  # noqa: SLF001
            object(),
            Article(title="测试", content="正文", cover_local_path="/tmp/a.jpg"),
        )

    execute.assert_not_awaited()
    assert all("标题" not in selector and "评论" not in selector for selector in xiaohongshu._BODY_SELECTORS)


@pytest.mark.asyncio
async def test_plain_body_accepts_detector_fallback_after_dedicated_miss(
    monkeypatch,
) -> None:
    page = object()
    resolver = AsyncMock(return_value=_editor(page, priority="framework"))

    async def execute(**kwargs):
        expected = kwargs["strategies"][0].summarize_expected("正文")
        return bk.BodyWriteResult(
            strategy="native_setter",
            capability="plain",
            expected_structure=expected,
            actual_structure=bk.StructureSummary(),
            format_preserved=False,
            dispatched=True,
            draft_reloaded=False,
        )

    monkeypatch.setattr(fk, "resolve_body_editor", resolver)
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)

    publisher = XiaohongshuPublisher()
    _arm_media(publisher, "/tmp/a.jpg")
    assert await publisher._fill_body(  # noqa: SLF001
        page, Article(title="测试", content="正文", cover_local_path="/tmp/a.jpg")
    ) == "正文"
    assert resolver.await_args.args[1] == xiaohongshu._BODY_SELECTORS
















_XHS_DOM_FIXTURE_MARKDOWN = """## 可读标题

第一段 **重点内容**。

1. 步骤一
2. 步骤二

> 引用说明

`print("ok")`

收尾段落。
"""


















_XHS_CHROMIUM_MEDIA = ("id:fixture-cover", "id:fixture-inline")










class _Keyboard:
    async def press(self, _key: str) -> None:
        return None


class _Locator:
    def __init__(self, events: list[str]) -> None:
        self.events = events

    @property
    def first(self):
        return self

    @property
    def last(self):
        return self

    def get_by_text(self, _text: str, *, exact: bool):
        assert exact is True
        return self

    async def click(self, **_kwargs) -> None:
        self.events.append("click")

    async def count(self) -> int:
        self.events.append("control-count")
        return 1

    async def is_visible(self) -> bool:
        self.events.append("control-visible")
        return True


class _Page:
    def __init__(self, events: list[str]) -> None:
        self.events = events
        self.keyboard = _Keyboard()

    def locator(self, _selector: str) -> _Locator:
        return _Locator(self.events)

    async def evaluate(self, _script: str) -> None:
        self.events.append("scroll")

    def on(self, _event: str, _callback) -> None:
        return None

    def remove_listener(self, _event: str, _callback) -> None:
        return None






class _SubmitLocator(_Locator):
    def __init__(self, events: list[str], *, click_error: Exception | None = None) -> None:
        super().__init__(events)
        self.click_error = click_error

    async def click(self, **_kwargs) -> None:
        self.events.append("submit-click")
        if self.click_error is not None:
            raise self.click_error


class _SubmitPage(_Page):
    def __init__(
        self, events: list[str], *, click_error: Exception | None = None
    ) -> None:
        super().__init__(events)
        self.submit_locator = _SubmitLocator(events, click_error=click_error)

    def locator(self, selector: str) -> _Locator:
        if selector == "xhs-publish-btn":
            return self.submit_locator
        return _Locator(self.events)


def _prepare_real_submit_test(
    monkeypatch, publisher: XiaohongshuPublisher, events: list[str]
):
    async def _noop(*_args, **_kwargs) -> None:
        return None

    async def _fill_body(*_args, **_kwargs) -> str:
        return "已校验的小红书正文"

    async def _validate(*_args, **_kwargs) -> None:
        events.append("validate")

    async def _checkpoint(_message: str, state: str) -> None:
        events.append(f"checkpoint:{state}")

    monkeypatch.setattr(publisher, "_upload_images", _noop)
    monkeypatch.setattr(publisher, "_fill_title", _noop)
    monkeypatch.setattr(publisher, "_fill_body", _fill_body)
    monkeypatch.setattr(publisher, "maybe_declare_ai", _noop)
    monkeypatch.setattr(publisher, "_dismiss_overlays", _noop)
    monkeypatch.setattr(publisher, "_body_over_limit", AsyncMock(return_value=0))
    monkeypatch.setattr(xiaohongshu.bk, "eval_script", AsyncMock(return_value=False))
    return _checkpoint


def _real_submit_args(page: object, checkpoint):
    return (
        page,
        Account(id=7, platform_code="xiaohongshu"),
        Article(
            id=9,
            title="小红书最终提交",
            content="已校验的小红书正文",
            cover_local_path="/tmp/xhs-cover.png",
        ),
        PublishOpts(),
        checkpoint,
    )


@pytest.mark.asyncio
async def test_final_click_exception_is_unknown_without_fallback_or_retry(
    monkeypatch,
) -> None:
    publisher = XiaohongshuPublisher()
    events: list[str] = []
    checkpoint = _prepare_real_submit_test(monkeypatch, publisher, events)
    fallback = AsyncMock(
        side_effect=AssertionError("checkpoint 后不得改走坐标或其他选择器")
    )
    monkeypatch.setattr(publisher, "_locate_publish_by_red", fallback)

    with pytest.raises(UnknownError, match="点击结果无法确认"):
        await publisher.do_publish(
            *_real_submit_args(
                _SubmitPage(events, click_error=RuntimeError("browser disconnected")),
                checkpoint,
            )
        )

    assert events.count("submit-click") == 1
    assert events.index("checkpoint:final_submit_started") < events.index("submit-click")
    fallback.assert_not_awaited()


@pytest.mark.asyncio
async def test_final_publish_helper_success_cannot_click_twice() -> None:
    publisher = XiaohongshuPublisher()
    events: list[str] = []
    page = _SubmitPage(events)

    async def checkpoint(_message: str, state: str) -> None:
        events.append(f"checkpoint:{state}")

    await publisher._click_final_publish_once(  # noqa: SLF001
        page, page.submit_locator, "text", None, checkpoint
    )
    with pytest.raises(UnknownError, match="最终发布已尝试"):
        await publisher._click_final_publish_once(  # noqa: SLF001
            page, page.submit_locator, "text", None, checkpoint
        )

    assert events.count("checkpoint:final_submit_started") == 1
    assert events.count("submit-click") == 1


@pytest.mark.asyncio
async def test_final_checkpoint_failure_never_clicks() -> None:
    publisher = XiaohongshuPublisher()
    events: list[str] = []
    page = _SubmitPage(events)

    async def checkpoint(_message: str, _state: str) -> None:
        raise RuntimeError("database unavailable")

    with pytest.raises(PlatformDownError, match="检查点未能持久化"):
        await publisher._click_final_publish_once(  # noqa: SLF001
            page, page.submit_locator, "text", None, checkpoint
        )

    assert "submit-click" not in events


@pytest.mark.asyncio
async def test_final_receipt_timeout_is_unknown_after_exactly_one_click(
    monkeypatch,
) -> None:
    publisher = XiaohongshuPublisher()
    events: list[str] = []
    checkpoint = _prepare_real_submit_test(monkeypatch, publisher, events)
    monkeypatch.setattr(publisher, "_captcha_present", AsyncMock(return_value=False))

    class _ExpiredLoop:
        def __init__(self) -> None:
            self.calls = 0

        def time(self) -> float:
            self.calls += 1
            return 0.0 if self.calls == 1 else 21.0

    fake_asyncio = SimpleNamespace(
        sleep=AsyncMock(),
        get_event_loop=lambda: _ExpiredLoop(),
        ensure_future=asyncio.ensure_future,
    )
    monkeypatch.setattr(xiaohongshu, "asyncio", fake_asyncio)

    with pytest.raises(UnknownError, match="未收到 API 回执"):
        await publisher.do_publish(
            *_real_submit_args(_SubmitPage(events), checkpoint)
        )

    assert events.count("submit-click") == 1
    assert events.index("checkpoint:final_submit_started") < events.index("submit-click")


@pytest.mark.asyncio
async def test_final_receipt_ignores_prearm_get_autosave_and_upload_responses(
    monkeypatch,
) -> None:
    publisher = XiaohongshuPublisher()
    events: list[str] = []
    checkpoint = _prepare_real_submit_test(monkeypatch, publisher, events)
    monkeypatch.setattr(publisher, "_captcha_present", AsyncMock(return_value=False))
    note_id = "0123456789abcdef01234567"

    class Request:
        def __init__(self, method: str, post_data: str = "") -> None:
            self.method = method
            self.post_data = post_data

    class Response:
        status = 200

        def __init__(self, method: str, url: str, payload: str, body: str) -> None:
            self.request = Request(method, payload)
            self.url = url
            self._body = body

        async def text(self) -> str:
            return self._body

    endpoint = "https://edith.xiaohongshu.com/web_api/sns/v2/note"
    prearm = Response("POST", endpoint, '{"title":"stale"}', f'{{"note_id":"{note_id}"}}')
    mixed = [
        Response("GET", endpoint, "", f'{{"note_id":"{note_id}"}}'),
        Response("POST", endpoint, '{"action":"autosave"}', '{"draft_id":"d1"}'),
        Response("POST", endpoint + "/upload", '{"action":"upload"}', '{"id":"asset"}'),
        Response(
            "POST",
            endpoint,
            '{"title":"本次发布","image_list":["cover"]}',
            f'{{"code":0,"data":{{"note_id":"{note_id}"}}}}',
        ),
    ]

    class MixedLocator(_SubmitLocator):
        async def click(self, **_kwargs) -> None:
            await super().click(**_kwargs)
            assert page.response_listener is not None
            assert page.request_listener is not None
            for response in mixed:
                page.request_listener(response.request)
                page.response_listener(response)

    class MixedPage(_SubmitPage):
        response_listener = None
        request_listener = None

        def __init__(self) -> None:
            super().__init__(events)
            self.submit_locator = MixedLocator(events)

        def on(self, event: str, listener) -> None:
            if event == "request":
                self.request_listener = listener
                return
            assert event == "response"
            self.response_listener = listener
            # This response belongs to a request that began before the final
            # arm; no matching request event is delivered to the new listener.
            listener(prearm)

        def remove_listener(self, event: str, listener) -> None:
            if event == "request":
                assert listener is self.request_listener
            else:
                assert event == "response"
                assert listener is self.response_listener

    page = MixedPage()
    result = await publisher.do_publish(*_real_submit_args(page, checkpoint))

    assert result.platform_post_id == note_id
    assert events.count("submit-click") == 1
    assert events.index("checkpoint:final_submit_started") < events.index("submit-click")


@pytest.mark.asyncio
async def test_captcha_observed_after_final_click_is_unknown_not_retryable_captcha(
    monkeypatch,
) -> None:
    publisher = XiaohongshuPublisher()
    events: list[str] = []
    checkpoint = _prepare_real_submit_test(monkeypatch, publisher, events)
    monkeypatch.setattr(publisher, "_captcha_present", AsyncMock(return_value=True))
    fake_asyncio = SimpleNamespace(
        sleep=AsyncMock(),
        get_event_loop=asyncio.get_event_loop,
        ensure_future=asyncio.ensure_future,
    )
    monkeypatch.setattr(xiaohongshu, "asyncio", fake_asyncio)

    with pytest.raises(UnknownError, match="最终提交后触发人机验证"):
        await publisher.do_publish(
            *_real_submit_args(_SubmitPage(events), checkpoint)
        )

    assert events.count("submit-click") == 1
    assert events.index("checkpoint:final_submit_started") < events.index("submit-click")
