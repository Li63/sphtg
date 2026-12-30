from __future__ import annotations

from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.desktop_agents import GatedBrowserObject, PreflightAgent
from app.errors import PlatformDownError
from app.publishers import jianshu
from app.schemas import Article
from app.schemas import PublishOpts


URL = "https://www.jianshu.com/writer#/notebooks/12/notes/34"
TEXT = "正文内容足够长。" * 8
ARTICLE = Article(title="目标标题测试", content=f"# 目标标题测试\n{TEXT}")
BODY = f"<p>{TEXT}</p>"


@pytest.fixture(autouse=True)
def bounded_readback_attempts(monkeypatch) -> None:
    monkeypatch.setattr(jianshu, "_SAVED_READBACK_MAX_ATTEMPTS", 3)


class Page:
    url = URL

    def __init__(self) -> None:
        self.listeners: dict[str, list] = {}
        self.editor = SimpleNamespace(inner_html=AsyncMock(return_value=BODY))

    def on(self, event, listener) -> None:
        self.listeners.setdefault(event, []).append(listener)

    def remove_listener(self, event, listener) -> None:
        self.listeners[event].remove(listener)

    def locator(self, _selector):
        return SimpleNamespace(first=self.editor)


def receipt(content: str, *, note_id: str = "34", status: int = 200, fine: bool = True):
    request = SimpleNamespace(
        url=f"https://www.jianshu.com/author/notes/{note_id}",
        method="PUT",
        post_data_json={"content": content, "id": note_id, "autosave_control": 1},
    )
    return SimpleNamespace(
        request=request,
        status=status,
        json=AsyncMock(return_value={
            "id": int(note_id), "content_size_status": "fine" if fine else "empty"
        }),
    )


@pytest.mark.asyncio
async def test_only_platform_save_of_same_nonempty_note_is_proof() -> None:
    page = Page()
    capture = jianshu._DraftSaveCapture(page, "34")
    capture.arm()
    expected = jianshu._saved_body_text(BODY)
    page.listeners["response"][0](receipt(""))
    page.listeners["response"][0](receipt(BODY, note_id="35"))
    page.listeners["response"][0](receipt(BODY, fine=False))
    assert not await capture.matching_receipt(expected, 0)
    page.listeners["response"][0](receipt(BODY))
    assert await capture.matching_receipt(expected, 0)
    assert not await capture.matching_receipt(expected, 1)
    capture.close()


@pytest.mark.asyncio
async def test_saved_body_gate_rejects_empty_server_body_even_with_visible_dom(monkeypatch) -> None:
    page = Page()
    publisher = jianshu.JianshuPublisher()
    publisher._draft_save_capture = SimpleNamespace(matching_receipt=AsyncMock(return_value=True))
    publisher._draft_save_note_id = "34"
    publisher._draft_save_notebook_id = "12"
    monkeypatch.setattr(publisher, "_read_title", AsyncMock(return_value=ARTICLE.title))
    monkeypatch.setattr(publisher, "_read_saved_note", AsyncMock(return_value={
        "title": ARTICLE.title, "content": "",
    }))
    with pytest.raises(PlatformDownError, match="平台草稿内容未保存"):
        await publisher.desktop_validate_saved_body(page, ARTICLE)


@pytest.mark.asyncio
async def test_saved_body_gate_rejects_missing_save_and_empty_server_body(monkeypatch) -> None:
    page = Page()
    publisher = jianshu.JianshuPublisher()
    publisher._draft_save_capture = SimpleNamespace(matching_receipt=AsyncMock(return_value=False))
    publisher._draft_save_note_id = "34"
    publisher._draft_save_notebook_id = "12"
    monkeypatch.setattr(publisher, "_read_title", AsyncMock(return_value=ARTICLE.title))
    read = AsyncMock(return_value={"title": ARTICLE.title, "content": ""})
    monkeypatch.setattr(publisher, "_read_saved_note", read)
    monkeypatch.setattr(jianshu, "_SAVE_PROOF_TIMEOUT_S", 0.01)
    monkeypatch.setattr(jianshu, "_SAVED_READBACK_MAX_ATTEMPTS", 3)
    monkeypatch.setattr(jianshu.asyncio, "sleep", AsyncMock())
    with pytest.raises(PlatformDownError, match="保存回执与草稿正文均未确认"):
        await publisher.desktop_validate_saved_body(page, ARTICLE)
    assert read.await_count == 3


@pytest.mark.asyncio
async def test_saved_body_gate_accepts_exact_server_readback_without_put_receipt(monkeypatch) -> None:
    page = Page()
    publisher = jianshu.JianshuPublisher()
    publisher._draft_save_capture = SimpleNamespace(matching_receipt=AsyncMock(return_value=False))
    publisher._draft_save_note_id = "34"
    publisher._draft_save_notebook_id = "12"
    monkeypatch.setattr(publisher, "_read_title", AsyncMock(return_value=ARTICLE.title))
    monkeypatch.setattr(publisher, "_read_saved_note", AsyncMock(return_value={
        "title": ARTICLE.title, "content": BODY,
    }))
    monkeypatch.setattr(jianshu, "_SAVE_PROOF_TIMEOUT_S", 0.01)

    await publisher.desktop_validate_saved_body(page, ARTICLE)

    assert publisher._draft_save_proved is True


@pytest.mark.asyncio
async def test_saved_body_gate_accepts_late_receipt_and_same_note_readback(monkeypatch) -> None:
    page = Page()
    publisher = jianshu.JianshuPublisher()
    capture = SimpleNamespace(matching_receipt=AsyncMock(side_effect=[False, True]))
    publisher._draft_save_capture = capture
    publisher._draft_save_note_id = "34"
    publisher._draft_save_notebook_id = "12"
    monkeypatch.setattr(publisher, "_read_title", AsyncMock(return_value=ARTICLE.title))
    read = AsyncMock(return_value={"title": ARTICLE.title, "content": BODY})
    monkeypatch.setattr(publisher, "_read_saved_note", read)
    await publisher.desktop_validate_saved_body(page, ARTICLE)
    assert capture.matching_receipt.await_count == 2
    read.assert_awaited_once_with(page, "34", "12")


@pytest.mark.asyncio
async def test_saved_body_gate_waits_for_read_only_server_visibility(monkeypatch) -> None:
    page = Page()
    publisher = jianshu.JianshuPublisher()
    publisher._draft_save_capture = SimpleNamespace(matching_receipt=AsyncMock(return_value=True))
    publisher._draft_save_note_id = "34"
    publisher._draft_save_notebook_id = "12"
    monkeypatch.setattr(publisher, "_read_title", AsyncMock(return_value=ARTICLE.title))
    read = AsyncMock(side_effect=[
        {"title": ARTICLE.title, "content": ""},
        {"title": ARTICLE.title, "content": BODY},
    ])
    monkeypatch.setattr(publisher, "_read_saved_note", read)
    monkeypatch.setattr(jianshu.asyncio, "sleep", AsyncMock())
    await publisher.desktop_validate_saved_body(page, ARTICLE)
    assert read.await_count == 2


@pytest.mark.asyncio
async def test_saved_body_gate_accepts_delayed_same_note_readback(monkeypatch) -> None:
    page = Page()
    publisher = jianshu.JianshuPublisher()
    publisher._draft_save_capture = SimpleNamespace(matching_receipt=AsyncMock(return_value=True))
    publisher._draft_save_note_id = "34"
    publisher._draft_save_notebook_id = "12"
    monkeypatch.setattr(publisher, "_read_title", AsyncMock(return_value=ARTICLE.title))
    read = AsyncMock(side_effect=[
        {"title": ARTICLE.title, "content": ""},
        {"title": ARTICLE.title, "content": ""},
        {"title": ARTICLE.title, "content": ""},
        {"title": ARTICLE.title, "content": BODY},
    ])
    monkeypatch.setattr(publisher, "_read_saved_note", read)
    monkeypatch.setattr(jianshu, "_SAVED_READBACK_MAX_ATTEMPTS", 4)
    monkeypatch.setattr(jianshu.asyncio, "sleep", AsyncMock())
    await publisher.desktop_validate_saved_body(page, ARTICLE)
    assert read.await_count == 4


@pytest.mark.asyncio
async def test_saved_body_gate_waits_for_same_note_list_visibility(monkeypatch) -> None:
    page = Page()
    publisher = jianshu.JianshuPublisher()
    publisher._draft_save_capture = SimpleNamespace(matching_receipt=AsyncMock(return_value=True))
    publisher._draft_save_note_id = "34"
    publisher._draft_save_notebook_id = "12"
    monkeypatch.setattr(publisher, "_read_title", AsyncMock(return_value=ARTICLE.title))
    read = AsyncMock(side_effect=[
        ValueError("draft_identity_invalid"),
        {"title": ARTICLE.title, "content": BODY},
    ])
    monkeypatch.setattr(publisher, "_read_saved_note", read)
    monkeypatch.setattr(jianshu.asyncio, "sleep", AsyncMock())
    await publisher.desktop_validate_saved_body(page, ARTICLE)
    assert read.await_count == 2


@pytest.mark.asyncio
async def test_saved_body_gate_rejects_changed_title_and_note(monkeypatch) -> None:
    page = Page()
    publisher = jianshu.JianshuPublisher()
    publisher._draft_save_capture = SimpleNamespace(matching_receipt=AsyncMock(return_value=True))
    publisher._draft_save_note_id = "34"
    publisher._draft_save_notebook_id = "12"
    monkeypatch.setattr(publisher, "_read_title", AsyncMock(return_value="另一个标题"))
    read = AsyncMock(return_value={"title": "另一个标题", "content": BODY})
    monkeypatch.setattr(publisher, "_read_saved_note", read)
    with pytest.raises(PlatformDownError, match="页面内容与目标文章不一致"):
        await publisher.desktop_validate_saved_body(page, ARTICLE)
    read.assert_not_awaited()
    page.url = "https://www.jianshu.com/writer#/notebooks/12/notes/35"
    with pytest.raises(PlatformDownError, match="草稿身份已变化"):
        await publisher.desktop_validate_saved_body(page, ARTICLE)


@pytest.mark.asyncio
async def test_saved_body_gate_rejects_missing_persisted_image(monkeypatch) -> None:
    page = Page()
    url = "https://upload-images.jianshu.io/upload_images/picture.png"
    page.editor.inner_html = AsyncMock(return_value=BODY + f'<img src="{url}">')
    article = Article(title=ARTICLE.title, content=ARTICLE.content + f"\n![图]({url})")
    publisher = jianshu.JianshuPublisher()
    publisher._draft_save_capture = SimpleNamespace(matching_receipt=AsyncMock(return_value=True))
    publisher._draft_save_note_id = "34"
    publisher._draft_save_notebook_id = "12"
    monkeypatch.setattr(publisher, "_read_title", AsyncMock(return_value=ARTICLE.title))
    monkeypatch.setattr(publisher, "_read_saved_note", AsyncMock(return_value={
        "title": ARTICLE.title, "content": BODY,
    }))
    with pytest.raises(PlatformDownError, match="平台草稿内容未保存"):
        await publisher.desktop_validate_saved_body(page, article)


@pytest.mark.asyncio
async def test_desktop_read_is_exact_note_and_get_only() -> None:
    page = Page()
    calls: list[dict[str, str]] = []

    async def evaluate(script, args):
        assert "method:'GET'" in script
        assert "/author/notebooks/${notebookId}/notes" in script
        assert "/author/notes/${noteId}/content" in script
        assert "method:'POST'" not in script and "method:'PUT'" not in script
        calls.append(args)
        return {
            "notes": {"status": 200, "body": [{"id": 34, "title": ARTICLE.title}]},
            "content": {"status": 200, "body": {"content": BODY}},
        }

    page.evaluate = evaluate
    proxy = GatedBrowserObject(page, SimpleNamespace(page=page))
    assert await proxy.desktop_jianshu_read_note("34", "12") == {
        "title": ARTICLE.title, "content": BODY,
    }
    assert calls == [{"noteId": "34", "notebookId": "12"}]
    with pytest.raises(RuntimeError, match="identity_invalid"):
        await proxy.desktop_jianshu_read_note("35", "12")
    assert len(calls) == 1


@pytest.mark.asyncio
async def test_final_fingerprint_checks_saved_note_before_checkpoint(monkeypatch) -> None:
    from app import desktop_agents as agents

    monkeypatch.setattr(agents, "_validate_final_submit_ready", AsyncMock())
    monkeypatch.setattr(agents, "_content_snapshot", AsyncMock(return_value=("digest", ARTICLE.title)))
    publisher = SimpleNamespace(desktop_validate_saved_body=AsyncMock(side_effect=PlatformDownError("unsaved")))
    session = SimpleNamespace(
        request=SimpleNamespace(platform_code="jianshu", article=ARTICLE),
        asset_manifest=(), human_control_mode="manual_final",
    )
    with pytest.raises(PlatformDownError, match="unsaved"):
        await PreflightAgent().fingerprint(Page(), session, publisher)
    agents._content_snapshot.assert_not_awaited()


@pytest.mark.asyncio
async def test_desktop_dry_run_needs_saved_body_before_success(monkeypatch) -> None:
    page = Page()
    publisher = jianshu.JianshuPublisher()
    publisher._desktop_new_note_prepared = True
    monkeypatch.setattr(jianshu, "desktop_editor_prepared", lambda _page: True)
    monkeypatch.setattr(publisher, "_dismiss_overlays", AsyncMock())
    monkeypatch.setattr(publisher, "_guard_login_captcha_ban", AsyncMock())
    monkeypatch.setattr(publisher, "_suppress_file_dialog", AsyncMock())
    monkeypatch.setattr(publisher, "_fill_title", AsyncMock())
    monkeypatch.setattr(publisher, "_fill_body", AsyncMock())
    monkeypatch.setattr(
        publisher, "desktop_validate_saved_body",
        AsyncMock(side_effect=PlatformDownError("unsaved")),
    )
    find_button = AsyncMock(return_value=True)
    monkeypatch.setattr(publisher, "_find_publish_button", find_button)
    with pytest.raises(PlatformDownError, match="unsaved"):
        await publisher.publish(
            page, SimpleNamespace(), ARTICLE,
            PublishOpts(dry_run=True, desktop_execution=True),
        )
    find_button.assert_not_awaited()
