from __future__ import annotations

import asyncio
from unittest.mock import AsyncMock

import pytest

from app.errors import UnknownError
from app.publishers import douyin
from app.publishers.douyin import DouyinPublisher
from app.schemas import Account, Article, PublishOpts


ARTICLE = Article(
    title="抖音图文发布安全测试",
    content="图文正文必须完整写入并在最终提交前回读。",
    cover_local_path="/tmp/douyin-imagetext-cover.jpg",
)
EXPECTED_TEXT = "图文正文必须完整写入并在最终提交前回读。"
DESCRIPTION_SELECTOR = "#douyin-imagetext-description"


class _NavigationPage:
    url = "https://creator.douyin.com/creator-micro/content/manage"


@pytest.mark.asyncio
async def test_imagetext_manage_navigation_is_accepted_with_status_text(
    monkeypatch,
) -> None:
    publisher = DouyinPublisher("imagetext")
    page = _NavigationPage()
    publisher._final_submit_source_page = page
    publisher._final_submit_source_was_editor = True
    publisher._submitted_title = ARTICLE.title
    publisher._post_submit_api_accepted = True
    publisher._post_submit_item_id = "76543210"
    monkeypatch.setattr(
        douyin.bk, "classify_loaded_article_page", AsyncMock(return_value=None)
    )
    monkeypatch.setattr(
        douyin.bk,
        "eval_script",
        AsyncMock(
            return_value={
                "ready": True,
                "blocked": False,
                "matched": True,
                "visible_card_text": f"{ARTICLE.title} 未通过",
            }
        ),
    )

    assert (
        await publisher.classify_post_submit_navigation(page, ARTICLE)
        == "submitted_list"
    )


class _Response:
    url = "https://creator.douyin.com/web/api/media/aweme/create_v2/"
    status = 200

    class Request:
        method = "POST"
        post_data = 'action=publish'

    request = Request()

    async def text(self) -> str:
        return '{"status_code":0,"data":{"item_id":"76543210"}}'


def test_final_publish_response_rejects_foreign_host() -> None:
    response = _Response()
    response.url = "https://other.example/web/api/media/aweme/create_v2/"
    assert not douyin._is_final_publish_response(response)


class _PublishButton:
    def __init__(self, page: "_SubmitPage") -> None:
        self.page = page

    @property
    def first(self) -> "_PublishButton":
        return self

    async def count(self) -> int:
        return 1

    async def wait_for(self, **_kwargs) -> None:
        self.page.events.append("button-visible")

    async def click(self, **_kwargs) -> None:
        self.page.clicks += 1
        self.page.events.append("click")
        if self.page.click_error is not None:
            raise self.page.click_error
        if self.page.response is not None:
            self.page.request_listener(self.page.response.request)
            self.page.response_listener(self.page.response)
            await asyncio.sleep(0)


class _SubmitPage:
    def __init__(
        self,
        *,
        response: _Response | None = None,
        click_error: Exception | None = None,
    ) -> None:
        self.response = response
        self.click_error = click_error
        self.response_listener = None
        self.request_listener = None
        self.events: list[str] = []
        self.clicks = 0
        self.role_lookups = 0
        self.removed_listeners = 0

    def on(self, event: str, callback) -> None:
        assert event in {"request", "response"}
        if event == "request":
            self.request_listener = callback
        else:
            self.response_listener = callback

    def remove_listener(self, event: str, callback) -> None:
        assert event in {"request", "response"}
        assert callback is (self.request_listener if event == "request" else self.response_listener)
        self.removed_listeners += 1

    def get_by_role(self, role: str, *, name: str, exact: bool) -> _PublishButton:
        assert (role, name, exact) == ("button", "发布", True)
        self.role_lookups += 1
        return _PublishButton(self)


def _prepare_real_imagetext_branch(monkeypatch, publisher: DouyinPublisher) -> None:
    monkeypatch.setattr(
        publisher,
        "_gather_images",
        lambda _article: [ARTICLE.cover_local_path],
    )
    monkeypatch.setattr(publisher, "_open_imagetext_editor", AsyncMock())
    monkeypatch.setattr(publisher, "_upload_imagetext_images", AsyncMock())
    monkeypatch.setattr(
        publisher,
        "_fill_imagetext_text",
        AsyncMock(return_value=(EXPECTED_TEXT, DESCRIPTION_SELECTOR)),
    )
    monkeypatch.setattr(publisher, "maybe_declare_ai", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())


@pytest.mark.asyncio
async def test_imagetext_dry_run_has_no_checkpoint_and_never_enters_submit_path(
    monkeypatch,
) -> None:
    publisher = DouyinPublisher("imagetext")
    checkpoints: list[tuple[str, str]] = []
    _prepare_real_imagetext_branch(monkeypatch, publisher)
    monkeypatch.setattr(publisher, "_has_publish_btn", AsyncMock(return_value=True))
    submit = AsyncMock(side_effect=AssertionError("dry-run must not submit"))
    monkeypatch.setattr(publisher, "_click_publish_and_extract", submit)

    async def on_step(message: str, state: str = "") -> None:
        if state:
            checkpoints.append((message, state))

    result = await publisher.do_publish(
        object(),
        Account(id=1, platform_code="douyin"),
        ARTICLE,
        PublishOpts(dry_run=True),
        on_step,
    )

    assert result.platform_post_id == "dry-run"
    assert checkpoints == []
    submit.assert_not_awaited()


@pytest.mark.asyncio
async def test_imagetext_real_submit_checkpoints_then_clicks_exactly_once(
    monkeypatch,
) -> None:
    publisher = DouyinPublisher("imagetext")
    page = _SubmitPage(response=_Response())
    _prepare_real_imagetext_branch(monkeypatch, publisher)

    def note_final_click(clicked_page) -> None:
        assert clicked_page is page
        assert publisher._final_submit_source_page is page
        assert publisher._final_submit_source_was_editor is True
        assert publisher._post_submit_api_accepted is False

    monkeypatch.setattr(douyin.bk, "note_final_publish_click", note_final_click)

    async def checkpoint(_message: str, state: str = "") -> None:
        if state:
            page.events.append(f"checkpoint:{state}")

    result = await publisher.do_publish(
        page,
        Account(id=1, platform_code="douyin"),
        ARTICLE,
        PublishOpts(dry_run=False),
        checkpoint,
    )

    assert result.platform_post_id == "76543210"
    assert page.events == [
        "button-visible",
        f"checkpoint:{douyin.SUBMIT_STATE_FINAL_STARTED}",
        "click",
    ]
    assert page.role_lookups == 1
    assert page.clicks == 1
    assert page.removed_listeners == 2
    assert publisher._final_submit_source_page is page
    assert publisher._final_submit_source_was_editor is True
    assert publisher._post_submit_api_accepted is True
    assert publisher._post_submit_item_id == "76543210"


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "body",
    (
        '{"status_code":0,"data":{}}',
        '{"status_code":0,"data":{"item_id":"bad/item"}}',
    ),
)
async def test_imagetext_success_without_valid_item_id_cannot_arm_manage_receipt(
    monkeypatch, body: str
) -> None:
    publisher = DouyinPublisher("imagetext")

    class Response(_Response):
        async def text(self) -> str:
            return body

    page = _SubmitPage(response=Response())
    _prepare_real_imagetext_branch(monkeypatch, publisher)

    result = await publisher.do_publish(
        page,
        Account(id=1, platform_code="douyin"),
        ARTICLE,
        PublishOpts(dry_run=False),
        AsyncMock(),
    )

    assert result.submission_receipt == "publish_api_accepted"
    assert publisher._post_submit_api_accepted is False
    assert publisher._post_submit_item_id == ""


@pytest.mark.asyncio
async def test_imagetext_non_v2_success_cannot_arm_manage_receipt(monkeypatch) -> None:
    publisher = DouyinPublisher("imagetext")

    class Response(_Response):
        url = "https://creator.douyin.com/web/api/media/aweme/create_v3/"

    page = _SubmitPage(response=Response())
    _prepare_real_imagetext_branch(monkeypatch, publisher)

    result = await publisher.do_publish(
        page,
        Account(id=1, platform_code="douyin"),
        ARTICLE,
        PublishOpts(dry_run=False),
        AsyncMock(),
    )

    assert result.platform_post_id == "76543210"
    assert publisher._post_submit_api_accepted is False
    assert publisher._post_submit_item_id == ""


@pytest.mark.asyncio
@pytest.mark.parametrize("body_mode", ["article", "imagetext"])
async def test_final_response_is_armed_and_ignores_mixed_background_traffic(
    monkeypatch, body_mode: str
) -> None:
    publisher = DouyinPublisher(body_mode)

    class Request:
        def __init__(self, method: str, post_data: str = "") -> None:
            self.method = method
            self.post_data = post_data

    class Response:
        status = 200

        def __init__(self, url: str, method: str, post_data: str, item_id: str):
            self.url = url
            self.request = Request(method, post_data)
            self.item_id = item_id

        async def text(self) -> str:
            return f'{{"status_code":0,"data":{{"item_id":"{self.item_id}"}}}}'

    create_url = "https://creator.douyin.com/web/api/media/aweme/create_v2/"

    class Button:
        @property
        def first(self):
            return self

        async def count(self) -> int:
            return 1

        async def wait_for(self, **_kwargs) -> None:
            return None

        async def click(self, **_kwargs) -> None:
            page.clicks += 1
            # This request started before the checkpoint but responded after
            # arming. Its success body must not be attributed to this click.
            page.listener(page.inflight)
            mixed = (
                Response(create_url, "GET", "", "GET-WRONG"),
                Response(create_url, "POST", "action=autosave", "SAVE-WRONG"),
                Response(
                    "https://creator.douyin.com/web/api/media/aweme/draft/",
                    "POST",
                    "action=draft",
                    "DRAFT-WRONG",
                ),
                Response(
                    "https://creator.douyin.com/web/api/media/upload/",
                    "POST",
                    "action=upload",
                    "UPLOAD-WRONG",
                ),
                Response(create_url, "POST", "action=publish", "FINAL-RIGHT"),
            )
            for response in mixed:
                page.request_listener(response.request)
                page.listener(response)
            await asyncio.sleep(0)

    class Page:
        listener = None
        request_listener = None
        inflight = None
        clicks = 0

        def on(self, event, listener):
            assert event in {"request", "response"}
            if event == "request":
                self.request_listener = listener
            else:
                self.listener = listener

        def remove_listener(self, event, listener):
            assert event in {"request", "response"}
            assert listener is (self.request_listener if event == "request" else self.listener)

        def get_by_role(self, role, *, name, exact):
            assert (role, name, exact) == ("button", "发布", True)
            return Button()

    page = Page()
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(publisher, "_is_article_editor", AsyncMock(return_value=True))

    async def checkpoint(_message: str, _state: str = "") -> None:
        # 监听器已经安装，但 checkpoint 返回前尚未 armed；这条旧响应必须忽略。
        page.listener(Response(create_url, "POST", "action=publish", "STALE-WRONG"))
        page.inflight = Response(create_url, "POST", "action=publish", "INFLIGHT-WRONG")
        page.request_listener(page.inflight.request)
        await asyncio.sleep(0)

    kwargs = {"body_mode": body_mode}
    if body_mode == "imagetext":
        kwargs.update(
            imagetext_selector=DESCRIPTION_SELECTOR,
            imagetext_expected=EXPECTED_TEXT,
        )
    result = await publisher._click_publish_and_extract(  # noqa: SLF001
        page, checkpoint, **kwargs
    )

    assert page.clicks == 1
    assert result.platform_post_id == "FINAL-RIGHT"


@pytest.mark.asyncio
async def test_imagetext_click_exception_after_checkpoint_is_unknown_without_fallback(
    monkeypatch,
) -> None:
    publisher = DouyinPublisher("imagetext")
    page = _SubmitPage(click_error=TimeoutError("delivery is ambiguous"))
    _prepare_real_imagetext_branch(monkeypatch, publisher)

    async def checkpoint(_message: str, state: str = "") -> None:
        if state:
            page.events.append(f"checkpoint:{state}")

    with pytest.raises(UnknownError, match="禁止再次点击"):
        await publisher.do_publish(
            page,
            Account(id=1, platform_code="douyin"),
            ARTICLE,
            PublishOpts(dry_run=False),
            checkpoint,
        )

    assert page.events == [
        "button-visible",
        f"checkpoint:{douyin.SUBMIT_STATE_FINAL_STARTED}",
        "click",
    ]
    assert page.role_lookups == 1
    assert page.clicks == 1


@pytest.mark.asyncio
async def test_imagetext_missing_receipt_after_checkpoint_is_unknown_without_retry(
    monkeypatch,
) -> None:
    publisher = DouyinPublisher("imagetext")
    page = _SubmitPage()
    _prepare_real_imagetext_branch(monkeypatch, publisher)

    class _Clock:
        value = 0.0

        def time(self) -> float:
            self.value += 10.0
            return self.value

    loop = asyncio.get_running_loop()
    monkeypatch.setattr(loop, "time", _Clock().time)
    monkeypatch.setattr(douyin.asyncio, "sleep", AsyncMock())

    async def checkpoint(_message: str, state: str = "") -> None:
        if state:
            page.events.append(f"checkpoint:{state}")

    with pytest.raises(UnknownError, match="未收到 API 回执"):
        await publisher.do_publish(
            page,
            Account(id=1, platform_code="douyin"),
            ARTICLE,
            PublishOpts(dry_run=False),
            checkpoint,
        )

    assert page.events == [
        "button-visible",
        f"checkpoint:{douyin.SUBMIT_STATE_FINAL_STARTED}",
        "click",
    ]
    assert page.role_lookups == 1
    assert page.clicks == 1
    assert page.removed_listeners == 2


_CHROMIUM_MARKDOWN = """## 可读标题

第一段包含 **重点内容** 和 [链接](https://example.test)。

- 步骤一
- 步骤二

> 引用说明

`print("ok")`

收尾段落。
"""
_CHROMIUM_MEDIA = ("fixture-cover", "fixture-inline")
