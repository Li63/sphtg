"""Native browser input helpers for four still gated desktop publishers."""

from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.errors import PlatformDownError
from app.publishers import lieju, taojianghu, topnews, yidian
from app.schemas import Account, Article, PublishOpts


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "module,publisher_type,code",
    (
        (topnews, topnews.TopnewsPublisher, "topnews"),
        (yidian, yidian.YidianPublisher, "yidian"),
        (lieju, lieju.LiejuPublisher, "lieju"),
        (taojianghu, taojianghu.TaojianghuPublisher, "taojianghu"),
    ),
)
async def test_unmigrated_four_stop_before_do_publish(
    module, publisher_type, code
):
    publisher = publisher_type()
    publisher._step = AsyncMock(side_effect=AssertionError("must not fill"))
    with pytest.raises(PlatformDownError, match="原生迁移"):
        await publisher.do_publish(
            SimpleNamespace(),
            Account(id=1, platform_code=code),
            Article(title="标题", content="正文"),
            PublishOpts(desktop_execution=True, dry_run=True),
            None,
        )
    publisher._step.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "module,publisher_type",
    (
        (topnews, topnews.TopnewsPublisher),
        (yidian, yidian.YidianPublisher),
        (taojianghu, taojianghu.TaojianghuPublisher),
    ),
)
async def test_native_rich_body_uses_clipboard_shortcut(
    monkeypatch, module, publisher_type
):
    field = SimpleNamespace(
        is_visible=AsyncMock(return_value=True),
        click=AsyncMock(),
        inner_html=AsyncMock(return_value="<p>正文</p>"),
    )
    frame = SimpleNamespace(
        locator=lambda _: SimpleNamespace(count=AsyncMock(return_value=1), first=field)
    )
    page = SimpleNamespace(
        url="https://example.com/editor",
        frames=[frame],
        context=SimpleNamespace(grant_permissions=AsyncMock()),
        evaluate=AsyncMock(side_effect=[True, None]),
        keyboard=SimpleNamespace(press=AsyncMock()),
    )
    monkeypatch.setattr(module, "render_publish_body_html", AsyncMock(return_value="<p>正文</p>"))
    monkeypatch.setattr(module.mdrender, "apply_inline_style", lambda html: html)
    monkeypatch.setattr(
        module.bk, "eval_script",
        AsyncMock(side_effect=AssertionError("DOM writer must not run")),
    )

    await publisher_type()._native_fill_body(page, "正文")

    assert page.keyboard.press.await_args_list[-1].args == ("ControlOrMeta+v",)
    field.click.assert_awaited_once()
    page.context.grant_permissions.assert_awaited_once()


@pytest.mark.asyncio
async def test_lieju_native_plain_field_uses_keyboard(monkeypatch):
    field = SimpleNamespace(
        is_visible=AsyncMock(return_value=True),
        click=AsyncMock(),
        input_value=AsyncMock(return_value="标题"),
    )
    page = SimpleNamespace(
        locator=lambda _: SimpleNamespace(count=AsyncMock(return_value=1), first=field),
        keyboard=SimpleNamespace(press=AsyncMock(), insert_text=AsyncMock()),
    )
    monkeypatch.setattr(
        lieju.bk, "eval_script",
        AsyncMock(side_effect=AssertionError("DOM writer must not run")),
    )

    await lieju.LiejuPublisher()._native_fill_plain(
        page, lieju._TITLE, "标题", label="标题"
    )

    page.keyboard.insert_text.assert_awaited_once_with("标题")
    field.click.assert_awaited_once()
