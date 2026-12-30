"""Offline contracts for the seven additional desktop article publishers.

These tests use no browser profile, account credentials, network, or final submit.
"""

from __future__ import annotations

import os
from unittest.mock import AsyncMock
from urllib.parse import urlsplit

import pytest

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.errors import ContentRejectedError, PlatformDownError  # noqa: E402
from app.publishers import (  # noqa: E402
    bilibili,
    eastmoney,
    lieju,
    netease,
    taojianghu,
    topnews,
    yidian,
)
from app.schemas import Account, Article, PublishOpts  # noqa: E402


CASES = (
    (netease, netease.NeteasePublisher, {}),
    (bilibili, bilibili.BilibiliPublisher, {}),
    (taojianghu, taojianghu.TaojianghuPublisher, {"topic_id": "122601"}),
    (eastmoney, eastmoney.EastmoneyPublisher, {}),
    (topnews, topnews.TopnewsPublisher, {}),
    (lieju, lieju.LiejuPublisher, {"city_code": "108", "category_code": "103"}),
    (yidian, yidian.YidianPublisher, {}),
)


def _account(module, config: dict) -> Account:
    return Account(id=42, platform_code=module.CODE, extra_config=config)


def _allowed(url: str, rule: dict, *, account_url: str = "") -> bool:
    """Independent contract oracle; the coordinator owns runtime enforcement."""
    parsed = urlsplit(url)
    if parsed.scheme != "https" or parsed.username or parsed.password or parsed.port:
        return False
    if parsed.hostname not in rule["hosts"]:
        return False
    if account_url:
        return parsed.path == urlsplit(account_url).path
    if rule["paths"] == ("/",) and parsed.path != "/":
        return False
    if not any(parsed.path.startswith(prefix) for prefix in rule["paths"]):
        return False
    fragments = rule.get("fragments", ())
    return not fragments or any(parsed.fragment.startswith(prefix) for prefix in fragments)


@pytest.mark.parametrize("module,publisher_type,config", CASES)
def test_desktop_editor_rule_is_specific_and_account_url_is_https(
    module, publisher_type, config
):
    publisher = publisher_type()
    url = publisher.desktop_editor_url(_account(module, config))
    rule = module.DESKTOP_EDITOR_RULE
    assert set(rule) >= {"hosts", "paths", "title", "body", "final", "final_labels"}
    for key in ("hosts", "paths", "title", "body", "final", "final_labels"):
        assert isinstance(rule[key], tuple) and rule[key]
        assert all(isinstance(value, str) and value for value in rule[key])
    parsed = urlsplit(url)
    assert parsed.scheme == "https"
    assert parsed.hostname in rule["hosts"]
    assert not parsed.username and not parsed.password and not parsed.query
    assert _allowed(
        url, rule, account_url=url if module is lieju else ""
    )
    assert not _allowed(url.replace(parsed.hostname, f"evil-{parsed.hostname}"), rule)
    assert not _allowed(url.replace("https://", "http://", 1), rule)
    if rule.get("fragments"):
        assert not _allowed(url.split("#", 1)[0] + "#/unrelated", rule)
        assert not _allowed(
            f"https://{parsed.hostname}/unrelated#{parsed.fragment}", rule
        )
    elif module is not lieju:
        assert not _allowed(f"https://{parsed.hostname}/unrelated", rule)


def test_account_scoped_editor_urls_reject_invalid_or_sensitive_configuration():
    with pytest.raises(ContentRejectedError, match="topic_id"):
        taojianghu.TaojianghuPublisher().desktop_editor_url(
            _account(taojianghu, {"topic_id": "../editor.html"})
        )
    publisher = lieju.LiejuPublisher()
    with pytest.raises(ContentRejectedError, match="city_code"):
        publisher.desktop_editor_url(
            _account(lieju, {"city_code": "../108", "category_code": "103"})
        )
    account = _account(lieju, {"city_code": "108", "category_code": "103"})
    expected = publisher.desktop_editor_url(account)
    assert expected == "https://post.lieju.com/108/103/"
    assert not _allowed("https://post.lieju.com/108/104/", lieju.DESKTOP_EDITOR_RULE, account_url=expected)


class _PreparedPage:
    _geo_desktop_editor_prepared = True
    url = "https://example.invalid/"

    async def goto(self, *_args, **_kwargs):
        raise AssertionError("prepared publisher must not navigate again")


@pytest.mark.asyncio
async def test_prepared_netease_dry_run_never_navigates_or_submits(monkeypatch):
    publisher = netease.NeteasePublisher()
    publisher._classify_gate = AsyncMock(return_value=("ok", ""))
    publisher._dismiss_tour = AsyncMock()
    publisher._fill_title = AsyncMock()
    publisher._fill_body = AsyncMock()
    publisher._maybe_upload_cover = AsyncMock()
    publisher._has_publish_button = AsyncMock(return_value=True)
    publisher._validate_final_body_structure = AsyncMock()
    publisher._click_publish_and_extract = AsyncMock(
        side_effect=AssertionError("dry-run reached final submit")
    )
    monkeypatch.setattr(netease.asyncio, "sleep", AsyncMock())
    result = await publisher.publish(
        _PreparedPage(), _account(netease, {}), Article(title="offline"), PublishOpts(dry_run=True)
    )
    assert result.platform_post_id == "dry-run"
    publisher._validate_final_body_structure.assert_not_awaited()
    publisher._click_publish_and_extract.assert_not_awaited()


@pytest.mark.asyncio
async def test_prepared_bilibili_uses_existing_frame_and_stops_before_submit(monkeypatch):
    publisher = bilibili.BilibiliPublisher()
    frame = object()
    monkeypatch.setattr(bilibili.bk, "eval_script", AsyncMock(return_value=""))
    publisher._dismiss_popups = AsyncMock()
    publisher._find_editor_frame = AsyncMock(return_value=frame)
    publisher._enter_editor = AsyncMock(side_effect=AssertionError("second editor navigation"))
    publisher._fill_title = AsyncMock(return_value=frame)
    publisher._fill_body = AsyncMock(return_value=frame)
    publisher._has_publish_button = AsyncMock(return_value=True)
    publisher._validate_final_body_structure = AsyncMock()
    publisher._click_publish_and_extract = AsyncMock(
        side_effect=AssertionError("dry-run reached final submit")
    )
    result = await publisher.publish(
        _PreparedPage(), _account(bilibili, {}), Article(title="offline"), PublishOpts(dry_run=True)
    )
    assert result.platform_post_id == "dry-run"
    publisher._validate_final_body_structure.assert_not_awaited()
    publisher._click_publish_and_extract.assert_not_awaited()


@pytest.mark.asyncio
async def test_prepared_scaffold_editors_do_not_navigate(monkeypatch):
    page = _PreparedPage()
    article = Article(title="offline")
    monkeypatch.setattr(eastmoney.fk, "classify_page_block", AsyncMock())
    monkeypatch.setattr(eastmoney.fk, "first_locator", AsyncMock(return_value=object()))
    monkeypatch.setattr(eastmoney.fk, "resolve_body_editor", AsyncMock(return_value=object()))
    await eastmoney.EastmoneyPublisher().open_editor(page, _account(eastmoney, {}), article)

    monkeypatch.setattr(topnews.fk, "first_locator", AsyncMock(return_value=object()))
    await topnews.TopnewsPublisher().open_editor(page, _account(topnews, {}), article)

    async def yidian_locator(_page, selectors, **_kwargs):
        return None if selectors == yidian._LOGIN_CONTROLS else object()

    monkeypatch.setattr(yidian.fk, "first_locator", yidian_locator)
    yidian_publisher = yidian.YidianPublisher()
    yidian_publisher._dismiss_new_function_dialog = AsyncMock()
    await yidian_publisher.open_editor(page, _account(yidian, {}), article)

    monkeypatch.setattr(lieju.fk, "first_locator", AsyncMock(return_value=object()))
    await lieju.LiejuPublisher().open_editor(
        page, _account(lieju, {"city_code": "108", "category_code": "103"}), article
    )

    tao = taojianghu.TaojianghuPublisher()
    tao._find_title_control = AsyncMock(return_value=object())
    await tao.open_editor(page, _account(taojianghu, {"topic_id": "122601"}), article)


@pytest.mark.asyncio
async def test_bilibili_preparation_stops_before_editor_frame(monkeypatch):
    publisher = bilibili.BilibiliPublisher()
    page = _PreparedPage()
    page.goto = AsyncMock()
    page.wait_for_load_state = AsyncMock()
    monkeypatch.setattr(bilibili.bk, "eval_script", AsyncMock(return_value=""))
    publisher._dismiss_popups = AsyncMock()
    publisher._enter_editor = AsyncMock(return_value=None)
    with pytest.raises(PlatformDownError, match="草稿保存回读尚未验证"):
        await publisher.desktop_prepare_editor(page, _account(bilibili, {}), Article(title="offline"))
    page.goto.assert_not_awaited()
    publisher._enter_editor.assert_not_awaited()


@pytest.mark.asyncio
async def test_multistep_preparation_stops_before_editor(monkeypatch):
    page = _PreparedPage()
    page.goto = AsyncMock()
    page.wait_for_load_state = AsyncMock()
    bili = bilibili.BilibiliPublisher()
    monkeypatch.setattr(bilibili.bk, "eval_script", AsyncMock(return_value=""))
    bili._dismiss_popups = AsyncMock()
    bili._enter_editor = AsyncMock(return_value=object())
    bili._fill_title = AsyncMock(side_effect=AssertionError("prepare must not fill"))
    with pytest.raises(PlatformDownError, match="草稿保存回读尚未验证"):
        await bili.desktop_prepare_editor(page, _account(bilibili, {}), Article(title="offline"))
    page.goto.assert_not_awaited()
    bili._enter_editor.assert_not_awaited()
    bili._fill_title.assert_not_awaited()

    tao = taojianghu.TaojianghuPublisher()
    tao.open_editor = AsyncMock()
    tao.do_publish = AsyncMock(side_effect=AssertionError("prepare must not submit"))
    account = _account(taojianghu, {"topic_id": "122601"})
    article = Article(title="offline")
    with pytest.raises(PlatformDownError, match="桌面真实浏览器输入尚未完成"):
        await tao.desktop_prepare_editor(page, account, article)
    tao.open_editor.assert_not_awaited()
    tao.do_publish.assert_not_awaited()


@pytest.mark.parametrize("module,publisher_type,config", CASES)
@pytest.mark.asyncio
async def test_desktop_scheduled_request_is_rejected_before_page_interaction(
    module, publisher_type, config
):
    publisher = publisher_type()
    account = _account(module, config)
    opts = PublishOpts(
        dry_run=True,
        desktop_execution=True,
        schedule_at="2030-01-01T12:00:00+08:00",
    )
    article = Article(title="offline")
    page = _PreparedPage()
    if module in (netease, bilibili):
        with pytest.raises(PlatformDownError, match="草稿保存回读尚未验证"):
            await publisher.publish(page, account, article, opts)
    elif module in (taojianghu, topnews, yidian, lieju):
        with pytest.raises(PlatformDownError, match="尚未完成原生迁移"):
            await publisher.do_publish(page, account, article, opts, None)
    else:
        with pytest.raises(ContentRejectedError, match="预约发布"):
            await publisher.do_publish(page, account, article, opts, None)
