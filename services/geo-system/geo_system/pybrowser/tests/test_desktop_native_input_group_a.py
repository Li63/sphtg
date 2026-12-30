"""Desktop input must reach the browser controls and stop before legacy image paste."""

from __future__ import annotations

from unittest.mock import AsyncMock

import pytest

from app.errors import PlatformDownError
from app.publishers import baijiahao, csdn, sohu
from app.schemas import Article


class _Page:
    def __init__(self, locator) -> None:
        self.field = locator

    def locator(self, _selector):
        return self.field


@pytest.mark.asyncio
async def test_csdn_desktop_title_uses_locator_fill(monkeypatch):
    field = AsyncMock()
    page = _Page(field)
    monkeypatch.setattr(csdn.bk, "wait_visible", AsyncMock())
    publisher = csdn.CsdnPublisher()
    publisher._read_title = AsyncMock(return_value="真实输入的 CSDN 标题")
    await publisher._fill_title(page, "真实输入的 CSDN 标题", desktop_execution=True)
    field.fill.assert_awaited_once_with("真实输入的 CSDN 标题", timeout=5000)


@pytest.mark.asyncio
async def test_baijiahao_desktop_title_uses_keyboard_and_fill(monkeypatch):
    field = AsyncMock()
    field.count.return_value = 1
    field.inner_text.return_value = "真实输入的百家号标题"
    page = _Page(field)
    monkeypatch.setattr(baijiahao.bk, "wait_visible", AsyncMock())
    publisher = baijiahao.BaijiahaoPublisher()
    await publisher._fill_title(page, "真实输入的百家号标题", desktop_execution=True)
    field.press.assert_awaited_once_with("ControlOrMeta+a")
    field.fill.assert_awaited_once_with("真实输入的百家号标题", timeout=5000)


@pytest.mark.asyncio
async def test_sohu_desktop_title_uses_locator_fill(monkeypatch):
    field = AsyncMock()
    field.count.return_value = 1
    field.evaluate.return_value = True
    field.input_value.return_value = "真实输入的搜狐标题"
    page = _Page(field)
    monkeypatch.setattr(sohu, "_wait_visible_ok", AsyncMock(return_value=True))
    publisher = sohu.SohuPublisher()
    await publisher._fill_title(page, "真实输入的搜狐标题", desktop_execution=True)
    field.fill.assert_awaited_once_with("真实输入的搜狐标题", timeout=5000)


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "module,publisher",
    [
        (csdn, csdn.CsdnPublisher),
        (baijiahao, baijiahao.BaijiahaoPublisher),
        (sohu, sohu.SohuPublisher),
    ],
)
async def test_desktop_inline_images_stop_before_synthetic_paste(
    monkeypatch, module, publisher
):
    monkeypatch.setattr(
        module, "render_publish_body_html",
        AsyncMock(return_value='<p>测试正文</p><img src="local.png">'),
    )
    instance = publisher()
    with pytest.raises(PlatformDownError):
        await instance._fill_body_desktop(
            object(), Article(
                title="本地图片验证",
                content="测试正文",
                inline_images={"local.png": "/tmp/local.png"},
            )
        )
