"""SMZDM desktop preparation uses browser controls and cannot reach final submit."""

from __future__ import annotations

from unittest.mock import AsyncMock

import pytest

from app.errors import PlatformDownError
from app.publishers import smzdm
from app.schemas import Article, PublishOpts


class _Page:
    def __init__(self, field) -> None:
        self.field = field

    def locator(self, _selector):
        return self.field


@pytest.mark.asyncio
async def test_body_uses_trusted_paste_and_editor_model_readback(monkeypatch):
    monkeypatch.setattr(
        smzdm, "render_publish_body_html",
        AsyncMock(return_value="<p>测试正文</p>"),
    )
    monkeypatch.setattr(
        smzdm.mdrender, "apply_inline_style", lambda html: html
    )
    field = AsyncMock()
    field.count.return_value = 1
    field.is_visible.return_value = True
    field.evaluate.return_value = "测试正文"
    field.inner_html.return_value = "<p>测试正文</p>"
    field.inner_text.return_value = "测试正文"
    page = _Page(field)
    page.context = type("Context", (), {"grant_permissions": AsyncMock()})()
    page.evaluate = AsyncMock()
    publisher = smzdm.SmzdmPublisher()
    await publisher._fill_body_desktop(
        page, Article(title="正文验证", content="测试正文")
    )
    assert [call.args[0] for call in field.press.await_args_list] == [
        "ControlOrMeta+a", "Backspace", "ControlOrMeta+v"
    ]
    assert page.evaluate.await_count == 2  # clipboard write, then clear
    assert publisher._body_write_result.strategy == "trusted_html_paste"


@pytest.mark.asyncio
async def test_title_uses_real_field_fill_and_readback():
    field = AsyncMock()
    field.count.return_value = 1
    field.is_visible.return_value = True
    field.input_value.return_value = "真实输入的标题"
    publisher = smzdm.SmzdmPublisher()
    await publisher._fill_title_desktop(_Page(field), "真实输入的标题")
    field.fill.assert_awaited_once_with("真实输入的标题", timeout=5000)


@pytest.mark.asyncio
async def test_inline_image_stops_before_legacy_synthetic_paste(monkeypatch):
    monkeypatch.setattr(
        smzdm, "render_publish_body_html",
        AsyncMock(return_value='<p>正文</p><img src="local.png">'),
    )
    publisher = smzdm.SmzdmPublisher()
    with pytest.raises(PlatformDownError, match="正文图片"):
        await publisher._fill_body_desktop(
            object(), Article(title="图片验证", content="正文")
        )


@pytest.mark.asyncio
async def test_prepared_fields_still_stop_without_saved_draft_readback():
    publisher = smzdm.SmzdmPublisher()
    publisher._dismiss_guide_desktop = AsyncMock()
    publisher._step = AsyncMock()
    publisher._fill_title_desktop = AsyncMock()
    publisher._fill_body_desktop = AsyncMock()
    publisher._desktop_publish_button = AsyncMock(return_value=object())
    article = Article(title="测试标题", content="测试正文")
    with pytest.raises(PlatformDownError, match="草稿保存与重开回读"):
        await publisher._do_publish_desktop_input(
            object(), article, PublishOpts(desktop_execution=True), None
        )
    publisher._desktop_publish_button.assert_awaited_once()


@pytest.mark.asyncio
async def test_uncalibrated_category_stops_before_final_control():
    publisher = smzdm.SmzdmPublisher()
    publisher._dismiss_guide_desktop = AsyncMock()
    publisher._step = AsyncMock()
    publisher._fill_title_desktop = AsyncMock()
    publisher._fill_body_desktop = AsyncMock()
    publisher._desktop_publish_button = AsyncMock()
    article = Article(title="测试标题", content="测试正文")
    with pytest.raises(PlatformDownError, match="分类/标签"):
        await publisher._do_publish_desktop_input(
            object(), article,
            PublishOpts(desktop_execution=True, category="数码"), None,
        )
    publisher._desktop_publish_button.assert_not_awaited()
