"""Unmigrated desktop publishers stop before editor navigation or input."""

from unittest.mock import AsyncMock

import pytest

from app.desktop_agents import PlatformPublisherAgent
from app.errors import PlatformDownError
from app.publishers import registry
from app.schemas import Account, Article, PublishOpts


CODES = (
    "weixin_mp", "xiaohongshu", "smzdm", "qiehao", "douyin",
    "douyin_article", "netease", "bilibili", "taojianghu",
    "topnews", "lieju", "yidian",
)


@pytest.mark.asyncio
@pytest.mark.parametrize("code", CODES)
async def test_desktop_bootstrap_stops_before_navigation(code):
    registry.autodiscover()
    page = type("Page", (), {"url": "about:blank", "goto": AsyncMock()})()
    account = Account(id=1, platform_code=code)
    article = Article(id=1, title="test", content="body")

    reason = (
        "桌面草稿保存回读尚未验证" if code in {"qiehao", "bilibili"}
        else "桌面真实浏览器输入尚未完成"
    )
    with pytest.raises(PlatformDownError, match=reason):
        await PlatformPublisherAgent(code).bootstrap_editor(
            page, registry.get(code), account, article
        )

    page.goto.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize("code", CODES)
@pytest.mark.parametrize("dry_run", (True, False))
async def test_direct_desktop_publish_stops_before_navigation(code, dry_run):
    registry.autodiscover()
    page = type("Page", (), {"url": "about:blank", "goto": AsyncMock()})()
    account = Account(id=1, platform_code=code)
    article = Article(id=1, title="test", content="body")

    reason = (
        "桌面草稿保存回读尚未验证"
        if code in {"qiehao", "netease", "bilibili"}
        else "桌面真实浏览器输入尚未完成"
    )
    with pytest.raises(PlatformDownError, match=reason):
        await registry.get(code).publish(
            page, account, article,
            PublishOpts(desktop_execution=True, dry_run=dry_run),
        )

    page.goto.assert_not_awaited()
