"""Social publishers dispatch one body write without draft or readback actions."""

from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.publishers import browserkit as bk
from app.publishers import douyin, xiaohongshu
from app.schemas import Article


ARTICLE = Article(title="正文派发测试", content="## 标题\n\n这是正文内容。")


def _capture_first_write(monkeypatch, strategy: str, capability: str):
    calls = []

    async def execute(**kwargs):
        calls.append(kwargs)
        assert set(kwargs) == {"authoritative_source", "capability", "strategies"}
        assert kwargs["capability"] == capability
        assert all(not hasattr(path, "readback") for path in kwargs["strategies"])
        first = kwargs["strategies"][0]
        payload = first.render(kwargs["authoritative_source"])
        if hasattr(payload, "__await__"):
            payload = await payload
        assert await first.write(payload) is True
        return bk.BodyWriteResult(
            strategy=strategy,
            capability=capability,
            dispatched=True,
            format_preserved=False,
            draft_reloaded=False,
            reason="write_dispatched",
        )

    monkeypatch.setattr(bk, "execute_body_write_repair", execute)
    return calls


@pytest.mark.asyncio
async def test_douyin_article_writes_once_without_draft_or_readback(monkeypatch) -> None:
    publisher = douyin.DouyinPublisher()
    editor = SimpleNamespace(root=object(), selector=".ProseMirror")
    monkeypatch.setattr(douyin.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    write = AsyncMock(return_value=True)
    monkeypatch.setattr(bk, "eval_script", write)
    calls = _capture_first_write(monkeypatch, "prosemirror_transaction", "rich")

    await publisher._fill_body(object(), ARTICLE)
    assert len(calls) == 1
    body_writes = [
        call for call in write.await_args_list
        if call.kwargs.get("_func") == douyin._PROSEMIRROR_MODEL_WRITE_JS
    ]
    assert len(body_writes) == 1


@pytest.mark.asyncio
async def test_douyin_imagetext_writes_once_without_draft_or_readback(monkeypatch) -> None:
    publisher = douyin.DouyinPublisher()
    editor = SimpleNamespace(root=object(), selector="textarea")
    monkeypatch.setattr(douyin.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=False))
    write = AsyncMock(return_value=True)
    monkeypatch.setattr(bk, "eval_script", write)
    calls = _capture_first_write(monkeypatch, "native_setter", "plain")

    text, _selector = await publisher._fill_imagetext_text(object(), ARTICLE)
    assert text
    assert len(calls) == 1
    write.assert_awaited_once()


@pytest.mark.asyncio
async def test_xiaohongshu_writes_once_without_draft_or_readback(monkeypatch) -> None:
    publisher = xiaohongshu.XiaohongshuPublisher()
    editor = SimpleNamespace(root=object(), selector="textarea")
    monkeypatch.setattr(xiaohongshu.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    write = AsyncMock(return_value=True)
    monkeypatch.setattr(bk, "eval_script", write)
    calls = _capture_first_write(monkeypatch, "native_setter", "plain")

    text = await publisher._fill_body(object(), ARTICLE)
    assert text
    assert len(calls) == 1
    write.assert_awaited_once()


pytestmark = pytest.mark.usefixtures("legacy_portal_body_renderer")
