"""简书新稿创建回执必须属于本次单次点击。"""

from __future__ import annotations

from dataclasses import dataclass
from unittest.mock import AsyncMock

import pytest

from app.errors import PlatformDownError
from app.logging import safe_publish_fields
from app.publishers import jianshu as jianshu_mod


@dataclass
class Request:
    url: str = "https://www.jianshu.com/author/notes"
    method: str = "POST"
    post_data_json: object = None


class Response:
    def __init__(self, request: Request, data: object, status: int = 200) -> None:
        self.request = request
        self.data = data
        self.status = status

    async def json(self) -> object:
        return self.data


class Page:
    url = "https://www.jianshu.com/writer#/notebooks/7/notes/11"

    def __init__(self) -> None:
        self.handlers: dict[str, list] = {"request": [], "response": []}

    def on(self, event: str, callback) -> None:
        self.handlers[event].append(callback)

    def remove_listener(self, event: str, callback) -> None:
        self.handlers[event].remove(callback)

    def emit(self, event: str, value) -> None:
        for callback in list(self.handlers[event]):
            callback(value)


def test_partial_listener_arm_failure_rolls_back_both_handlers() -> None:
    class FailingPage(Page):
        def on(self, event: str, callback) -> None:
            super().on(event, callback)
            if event == "response":
                raise RuntimeError("registration failed after adding handler")

    page = FailingPage()
    capture = jianshu_mod._NewNoteCapture(page)

    with pytest.raises(PlatformDownError, match="监听未就绪"):
        capture.arm()

    assert page.handlers == {"request": [], "response": []}


def test_listener_arm_failure_emits_only_fixed_stage(monkeypatch) -> None:
    page = Page()
    page.url = ""
    fields = []
    monkeypatch.setattr(jianshu_mod._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))

    with pytest.raises(PlatformDownError):
        jianshu_mod._NewNoteCapture(page).arm()

    assert fields == [{"strategy": "jianshu_new_note_listener_arm"}]
    assert safe_publish_fields(fields[0]) == fields[0]


def test_close_attempts_both_handlers_without_masking_original_error() -> None:
    class FailingPage(Page):
        def remove_listener(self, event: str, callback) -> None:
            if event == "request":
                raise RuntimeError("request listener removal failed")
            super().remove_listener(event, callback)

    page = FailingPage()
    capture = jianshu_mod._NewNoteCapture(page)
    capture.arm()

    with pytest.raises(PlatformDownError, match="original failure"):
        try:
            raise PlatformDownError("original failure")
        finally:
            capture.close()

    assert len(page.handlers["request"]) == 1  # remove itself failed
    assert page.handlers["response"] == []  # second cleanup still ran


@pytest.mark.asyncio
async def test_new_article_arms_receipt_before_single_click(monkeypatch) -> None:
    page = Page()
    publisher = jianshu_mod.JianshuPublisher()
    old = {"identity": "/writer#/notebooks/7/notes/11", "ready": True, "blank": False}
    created = {"identity": "/writer#/notebooks/7/notes/22", "ready": True, "blank": True}
    state = AsyncMock(side_effect=[old] * 3 + [created] * 2)
    clicks = 0

    async def click(_page, _text):
        nonlocal clicks
        clicks += 1
        assert len(page.handlers["request"]) == 1
        assert len(page.handlers["response"]) == 1
        request = Request(post_data_json={"notebook_id": 7})
        page.emit("request", request)
        page.emit("response", Response(request, {"id": 22}))
        return True

    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(publisher, "_draft_state", state)
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)

    await publisher._maybe_new_article(page)

    assert clicks == 1
    assert state.await_count == 5
    assert page.handlers == {"request": [], "response": []}


@pytest.mark.asyncio
@pytest.mark.parametrize("blank_after_reload", [True, False])
async def test_receipt_route_with_stale_title_reloads_once_and_requires_blank(
    monkeypatch, blank_after_reload: bool,
) -> None:
    class ReloadPage(Page):
        reloads = 0

        async def reload(self, **_kwargs) -> None:
            self.reloads += 1

    page = ReloadPage()
    publisher = jianshu_mod.JianshuPublisher()
    old = {"identity": "/writer#/notebooks/7/notes/11", "ready": True, "blank": False}
    nonblank = {
        "identity": "/writer#/notebooks/7/notes/22", "ready": True, "blank": False,
        "editor_shape": "title_nonempty", "document_state": "loading",
    }
    blank = {
        "identity": "/writer#/notebooks/7/notes/22", "ready": True, "blank": True,
        "editor_shape": "blank", "document_state": "complete",
    }
    samples = 0
    clicks = 0
    fields = []

    async def draft_state(_page):
        nonlocal samples
        samples += 1
        if samples <= 3:
            return old
        return blank if page.reloads and blank_after_reload else nonblank

    async def click(_page, _text):
        nonlocal clicks
        clicks += 1
        request = Request(post_data_json={"notebook_id": 7})
        page.emit("request", request)
        page.emit("response", Response(request, {"id": 22}))
        return True

    async def no_sleep(_seconds):
        return None

    monkeypatch.setattr(publisher, "_draft_state", draft_state)
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(jianshu_mod, "_NEW_DRAFT_WAIT_TIMEOUT_S", 0.002)
    monkeypatch.setattr(jianshu_mod, "_NEW_DRAFT_RELOAD_WAIT_TIMEOUT_S", 0.002)
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)
    monkeypatch.setattr(
        jianshu_mod._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"])
    )

    if blank_after_reload:
        await publisher._maybe_new_article(page)
    else:
        with pytest.raises(PlatformDownError, match="空白编辑器未匹配") as exc:
            await publisher._maybe_new_article(page)
        assert fields[-1]["jianshu_editor"] == "title_nonempty"
        assert fields[-1]["jianshu_reload"] == "attempted"
        assert "stage=editor_not_blank,route=receipt_note,editor=title_nonempty" in str(exc.value)
        assert "present=0,reload=yes" in str(exc.value)
    assert clicks == 1
    assert page.reloads == 1
    assert page.handlers == {"request": [], "response": []}


@pytest.mark.asyncio
async def test_receipt_date_title_requires_reload_and_empty_body(monkeypatch) -> None:
    page = Page()
    publisher = jianshu_mod.JianshuPublisher()
    date_title = {
        "identity": "/writer#/notebooks/7/notes/22", "ready": True,
        "blank": False, "date_title_empty_body": True,
        "editor_shape": "title_nonempty",
    }
    publisher._draft_state = AsyncMock(return_value=date_title)

    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)
    capture = jianshu_mod._NewNoteCapture(page)
    capture.assert_unique = lambda: None

    before_reload = await publisher._wait_for_created_blank_editor(
        page, capture, "22", "11", 0.002,
    )
    after_reload = await publisher._wait_for_created_blank_editor(
        page, capture, "22", "11", 0.002, allow_date_title=True,
    )

    assert before_reload[0] is False
    assert before_reload[1] == "editor_not_blank"
    assert after_reload[0] is True
    assert after_reload[2] == "receipt_note"


@pytest.mark.asyncio
@pytest.mark.parametrize("date_title_empty_body", [False, None])
async def test_receipt_date_title_rejects_nonempty_or_unverified_body(
    monkeypatch, date_title_empty_body,
) -> None:
    page = Page()
    publisher = jianshu_mod.JianshuPublisher()
    publisher._draft_state = AsyncMock(return_value={
        "identity": "/writer#/notebooks/7/notes/22", "ready": True,
        "blank": False, "date_title_empty_body": date_title_empty_body,
        "editor_shape": "title_nonempty",
    })

    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)
    capture = jianshu_mod._NewNoteCapture(page)
    capture.assert_unique = lambda: None

    confirmed, stage, *_ = await publisher._wait_for_created_blank_editor(
        page, capture, "22", "11", 0.002, allow_date_title=True,
    )

    assert confirmed is False
    assert stage == "editor_not_blank"


@pytest.mark.asyncio
async def test_receipt_route_change_before_reload_stops_without_reloading(monkeypatch) -> None:
    class ReloadPage(Page):
        reloads = 0

        async def reload(self, **_kwargs) -> None:
            self.reloads += 1

    page = ReloadPage()
    publisher = jianshu_mod.JianshuPublisher()
    publisher._wait_stable_initial_draft = AsyncMock(return_value={
        "identity": "/writer#/notebooks/7/notes/11", "ready": True,
    })
    publisher._wait_for_created_blank_editor = AsyncMock(return_value=(
        False, "editor_not_blank", "receipt_note", 0,
        {"editor_shape": "title_nonempty", "document_state": "loading"},
    ))
    publisher._draft_state = AsyncMock(return_value={
        "identity": "/writer#/notebooks/7/notes/33", "ready": True,
    })

    async def click(_page, _text):
        request = Request(post_data_json={"notebook_id": 7})
        page.emit("request", request)
        page.emit("response", Response(request, {"id": 22}))
        return True

    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)

    with pytest.raises(PlatformDownError, match="路由已变化"):
        await publisher._maybe_new_article(page)
    assert page.reloads == 0
    assert page.handlers == {"request": [], "response": []}


@pytest.mark.asyncio
async def test_unique_scoped_create_receipt_returns_new_note_id() -> None:
    page = Page()
    capture = jianshu_mod._NewNoteCapture(page)
    capture.arm()
    unrelated = Request(url="https://elsewhere.example/author/notes", post_data_json={"notebook_id": 7})
    page.emit("request", unrelated)
    page.emit("response", Response(unrelated, {"id": 999}))
    request = Request(post_data_json={"notebook_id": 7, "title": ""})
    page.emit("request", request)
    page.emit("response", Response(request, {"id": 22}))

    assert await capture.wait_receipt("7") == "22"
    capture.assert_unique()
    capture.close()
    assert page.handlers == {"request": [], "response": []}


@pytest.mark.asyncio
async def test_duplicate_create_requests_fail_closed() -> None:
    page = Page()
    capture = jianshu_mod._NewNoteCapture(page)
    capture.arm()
    for note_id in (22, 23):
        request = Request(post_data_json={"notebook_id": 7})
        page.emit("request", request)
        page.emit("response", Response(request, {"id": note_id}))

    with pytest.raises(PlatformDownError, match="不唯一"):
        await capture.wait_receipt("7")
    capture.close()


@pytest.mark.parametrize(
    ("body", "data", "status"),
    [
        ({"notebook_id": 8}, {"id": 22}, 200),
        ({"notebook_id": 7}, {"id": 0}, 200),
        ({"notebook_id": 7}, {"id": "22"}, 200),
        ({"notebook_id": 7}, {"id": 22, "success": False}, 200),
        ({"notebook_id": 7}, {"id": 22}, 500),
    ],
)
@pytest.mark.asyncio
async def test_invalid_or_failed_create_receipt_stops(body, data, status) -> None:
    page = Page()
    capture = jianshu_mod._NewNoteCapture(page)
    capture.arm()
    request = Request(post_data_json=body)
    page.emit("request", request)
    page.emit("response", Response(request, data, status))

    with pytest.raises(PlatformDownError, match="阻止写入旧稿"):
        await capture.wait_receipt("7")
    capture.close()


@pytest.mark.asyncio
async def test_missing_create_response_stops(monkeypatch) -> None:
    page = Page()
    capture = jianshu_mod._NewNoteCapture(page)
    capture.arm()
    page.emit("request", Request(post_data_json={"notebook_id": 7}))

    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(jianshu_mod, "_NEW_NOTE_RESPONSE_TIMEOUT_S", 0.01)
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)
    with pytest.raises(PlatformDownError, match="回执缺失"):
        await capture.wait_receipt("7")
    capture.close()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("requests", "response_data", "status", "expected"),
    [
        (0, None, 200, "receipt_missing"),
        (2, {"id": 22}, 200, "receipt_nonunique"),
        (1, {"id": 22}, 500, "receipt_http_not_accepted"),
        (1, {"id": 0}, 200, "receipt_invalid"),
    ],
)
async def test_receipt_failures_emit_only_fixed_stage(
    monkeypatch, requests, response_data, status, expected
) -> None:
    page = Page()
    fields = []
    monkeypatch.setattr(jianshu_mod._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    monkeypatch.setattr(jianshu_mod, "_NEW_NOTE_RESPONSE_TIMEOUT_S", 0.01)
    capture = jianshu_mod._NewNoteCapture(page)
    capture.arm()
    for _ in range(requests):
        request = Request(post_data_json={"notebook_id": 7})
        page.emit("request", request)
        if response_data is not None:
            page.emit("response", Response(request, response_data, status))

    with pytest.raises(PlatformDownError):
        await capture.wait_receipt("7")

    assert fields == [{"strategy": f"jianshu_new_note_{expected}"}]
    assert safe_publish_fields(fields[0]) == fields[0]
    capture.close()
