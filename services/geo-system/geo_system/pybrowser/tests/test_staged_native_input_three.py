"""Desktop input branches staged behind the platform save-evidence gates."""

from __future__ import annotations

from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.publishers import bilibili, netease, qiehao
from app.schemas import Article


@pytest.mark.asyncio
async def test_qiehao_desktop_title_uses_browser_keyboard(monkeypatch) -> None:
    state = {"title": ""}

    class Title:
        first = None

        def __init__(self):
            self.first = self

        async def count(self):
            return 1

        async def click(self):
            pass

        async def press(self, key):
            assert key == "ControlOrMeta+A"
            state["title"] = ""

        async def inner_text(self):
            return state["title"]

    class Page:
        keyboard = SimpleNamespace(insert_text=lambda text: insert_text(text))

        def locator(self, selector):
            assert selector == qiehao._TITLE_SEL
            return Title()

    async def insert_text(text):
        state["title"] = text

    monkeypatch.setattr(qiehao.bk, "has_element", AsyncMock(return_value=True))
    monkeypatch.setattr(
        qiehao.bk, "eval_script",
        AsyncMock(side_effect=AssertionError("DOM setter forbidden")),
    )
    await qiehao.QiehaoPublisher()._fill_title(
        Page(), "真实输入标题", trusted_input=True
    )
    assert state["title"] == "真实输入标题"


@pytest.mark.asyncio
async def test_netease_desktop_title_uses_locator_fill() -> None:
    state = {"title": ""}

    class Title:
        first = None

        def __init__(self):
            self.first = self

        async def count(self):
            return 1

        async def evaluate(self, script):
            assert script == "el => el.tagName"
            return "INPUT"

        async def fill(self, title):
            state["title"] = title

        async def input_value(self):
            return state["title"]

    class Page:
        def locator(self, selector):
            assert selector == netease.TITLE_SELECTOR
            return Title()

        async def evaluate(self, *_args):
            raise AssertionError("DOM setter forbidden")

    await netease.NeteasePublisher()._set_title_value(
        Page(), "真实输入标题", trusted_input=True
    )
    assert state["title"] == "真实输入标题"


@pytest.mark.asyncio
async def test_bilibili_desktop_title_uses_locator_fill(monkeypatch) -> None:
    state = {"title": ""}

    class Title:
        first = None

        def __init__(self):
            self.first = self

        async def count(self):
            return 1

        async def fill(self, title):
            state["title"] = title

        async def input_value(self):
            return state["title"]

    class Frame:
        def locator(self, selector):
            assert selector == bilibili._DEFAULT_TITLE_SELECTOR
            return Title()

    async def noop(*_args, **_kwargs):
        pass

    monkeypatch.setattr(bilibili.bk, "wait_visible", noop)
    monkeypatch.setattr(
        bilibili.bk, "eval_script",
        AsyncMock(side_effect=AssertionError("DOM setter forbidden")),
    )
    frame = Frame()
    result = await bilibili.BilibiliPublisher()._fill_title(
        frame, object(), "真实输入标题", trusted_input=True
    )
    assert result is frame
    assert state["title"] == "真实输入标题"


@pytest.mark.asyncio
async def test_qiehao_desktop_body_excludes_model_and_synthetic_paths(monkeypatch) -> None:
    selected = []
    editor = SimpleNamespace(root=object(), selector="[contenteditable]")

    async def render(*_args):
        return "<p>正文</p>"

    async def capture(*, strategies, **_kwargs):
        selected.extend(path.strategy for path in strategies)
        raise RuntimeError("captured before browser input")

    monkeypatch.setattr(qiehao.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(qiehao, "render_publish_body_html", render)
    monkeypatch.setattr(qiehao.bk, "execute_body_write_repair", capture)
    with pytest.raises(RuntimeError, match="captured"):
        await qiehao.QiehaoPublisher()._fill_body(
            object(), Article(title="标题", content="正文"), trusted_input=True
        )
    assert selected == ["trusted_browser_paste"]


@pytest.mark.asyncio
async def test_netease_desktop_body_excludes_state_api_and_synthetic_paths(monkeypatch) -> None:
    selected = []
    editor = SimpleNamespace(root=object(), selector="[contenteditable]")

    async def render(*_args):
        return "<p>正文</p>"

    async def capture(*, strategies, **_kwargs):
        selected.extend(path.strategy for path in strategies)
        raise RuntimeError("captured before browser input")

    publisher = netease.NeteasePublisher()
    monkeypatch.setattr(publisher, "_is_draft_editor", AsyncMock(return_value=False))
    monkeypatch.setattr(netease, "render_publish_body_html", render)
    monkeypatch.setattr(netease.bk, "execute_body_write_repair", capture)
    with pytest.raises(RuntimeError, match="captured"):
        await publisher._fill_draft_body(
            object(), editor, Article(title="标题", content="正文"), "正文", trusted_input=True
        )
    assert selected == ["trusted_browser_paste"]


@pytest.mark.asyncio
async def test_bilibili_desktop_body_excludes_editor_transaction(monkeypatch) -> None:
    selected = []

    class Frame:
        url = "https://member.bilibili.com/york/read-editor"

    frame = Frame()
    publisher = bilibili.BilibiliPublisher()
    publisher._body_editor = SimpleNamespace(root=frame, selector=".ProseMirror")

    async def noop(*_args, **_kwargs):
        pass

    async def capture(*, strategies, **_kwargs):
        selected.extend(path.strategy for path in strategies)
        raise RuntimeError("captured before browser input")

    monkeypatch.setattr(bilibili.bk, "wait_visible", noop)
    monkeypatch.setattr(bilibili.bk, "eval_script", AsyncMock(return_value="unsupported"))
    monkeypatch.setattr(bilibili.bk, "execute_body_write_repair", capture)
    with pytest.raises(RuntimeError, match="captured"):
        await publisher._fill_body(
            frame, object(), Article(title="标题", content="正文"), trusted_input=True
        )
    assert selected == ["trusted_browser_paste"]
