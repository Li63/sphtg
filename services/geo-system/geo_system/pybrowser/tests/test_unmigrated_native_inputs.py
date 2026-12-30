"""Native input building blocks stay isolated behind desktop fail-closed gates."""

from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.publishers import weixin_mp, xiaohongshu
from app.errors import PlatformDownError
from app.schemas import Account, Article, PublishOpts


@pytest.mark.asyncio
async def test_xiaohongshu_native_title_and_body_use_keyboard(monkeypatch):
    publisher = xiaohongshu.XiaohongshuPublisher()
    title = SimpleNamespace(
        is_visible=AsyncMock(return_value=True),
        click=AsyncMock(),
        input_value=AsyncMock(return_value="标题"),
    )
    body = SimpleNamespace(
        count=AsyncMock(return_value=1),
        is_visible=AsyncMock(return_value=True),
        click=AsyncMock(),
        evaluate=AsyncMock(return_value="正文"),
    )
    page = SimpleNamespace(
        locator=lambda selector: (
            SimpleNamespace(count=AsyncMock(return_value=1), first=title)
            if selector == xiaohongshu._TITLE_SEL
            else SimpleNamespace(count=body.count, first=body)
        ),
        keyboard=SimpleNamespace(press=AsyncMock(), insert_text=AsyncMock()),
    )
    monkeypatch.setattr(
        xiaohongshu.bk, "eval_script",
        AsyncMock(side_effect=AssertionError("DOM writer must not run")),
    )

    await publisher._fill_title(page, "标题", desktop_execution=True)
    payload = await publisher._fill_body(
        page, Article(title="标题", content="正文"), desktop_execution=True
    )

    assert payload == "正文"
    assert page.keyboard.insert_text.await_count == 2
    title.click.assert_awaited_once()
    body.click.assert_awaited_once()


@pytest.mark.asyncio
async def test_weixin_native_title_and_body_use_clipboard_and_keyboard(monkeypatch):
    publisher = weixin_mp.WeixinMpPublisher()
    title = SimpleNamespace(
        count=AsyncMock(return_value=1),
        is_visible=AsyncMock(return_value=True),
        click=AsyncMock(),
        input_value=AsyncMock(return_value="标题"),
    )
    body = SimpleNamespace(
        is_visible=AsyncMock(return_value=True),
        evaluate=AsyncMock(return_value=False),
        click=AsyncMock(),
        inner_html=AsyncMock(return_value="<p>正文</p>"),
    )
    body_list = SimpleNamespace(count=AsyncMock(return_value=1), nth=lambda _: body)
    frame = SimpleNamespace(locator=lambda _: body_list)
    page = SimpleNamespace(
        url="https://mp.weixin.qq.com/cgi-bin/appmsg",
        frames=[frame],
        locator=lambda _: title,
        context=SimpleNamespace(grant_permissions=AsyncMock()),
        evaluate=AsyncMock(side_effect=[True, None]),
        keyboard=SimpleNamespace(press=AsyncMock(), insert_text=AsyncMock()),
    )
    monkeypatch.setattr(
        weixin_mp, "render_publish_body_html", AsyncMock(return_value="<p>正文</p>")
    )
    monkeypatch.setattr(weixin_mp.mdrender, "apply_inline_style", lambda html: html)
    monkeypatch.setattr(
        weixin_mp.bk, "eval_script",
        AsyncMock(side_effect=AssertionError("DOM writer must not run")),
    )

    await publisher._fill_title(page, "标题", desktop_execution=True)
    await publisher._fill_body_native(page, Article(title="标题", content="正文"))

    page.context.grant_permissions.assert_awaited_once()
    assert page.keyboard.press.await_args_list[-1].args == ("ControlOrMeta+v",)
    assert page.evaluate.await_count == 2  # clipboard write, then clear
    body.click.assert_awaited_once()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "publisher,code",
    (
        (weixin_mp.WeixinMpPublisher, "weixin_mp"),
        (xiaohongshu.XiaohongshuPublisher, "xiaohongshu"),
    ),
)
async def test_unfinished_native_paths_stop_even_if_do_publish_called(
    publisher, code
):
    instance = publisher()
    instance._fill_title = AsyncMock(side_effect=AssertionError("must not fill"))
    with pytest.raises(PlatformDownError, match="原生迁移"):
        await instance.do_publish(
            SimpleNamespace(),
            Account(id=1, platform_code=code),
            Article(title="标题", content="正文"),
            PublishOpts(desktop_execution=True, dry_run=True),
            None,
        )
    instance._fill_title.assert_not_awaited()
