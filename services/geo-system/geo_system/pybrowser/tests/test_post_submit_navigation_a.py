"""Offline navigation and final-click gates for group A publishers."""

from __future__ import annotations

import inspect
from unittest.mock import AsyncMock

import pytest

from app.publishers import baijiahao, bilibili, browserkit as bk, csdn, douyin, eastmoney
from app.schemas import Article


ARTICLE = Article(title="脱敏测试标题", content="脱敏正文")


class Page:
    def __init__(self, url: str) -> None:
        self.url = url


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("publisher", "code"),
    [
        (baijiahao.BaijiahaoPublisher(), "baijiahao"),
        (bilibili.BilibiliPublisher(), "bilibili"),
        (csdn.CsdnPublisher(), "csdn"),
        (douyin.DouyinPublisher("imagetext"), "douyin"),
        (douyin.DouyinPublisher("article"), "douyin_article"),
        (eastmoney.EastmoneyPublisher(), "eastmoney"),
    ],
)
async def test_direct_article_navigation_uses_shared_loaded_page_proof(
    monkeypatch, publisher, code,
) -> None:
    loaded = AsyncMock(return_value="article")
    monkeypatch.setattr(bk, "classify_loaded_article_page", loaded, raising=False)
    page = Page("https://example.invalid/article")

    assert await publisher.classify_post_submit_navigation(page, ARTICLE) == "article"
    loaded.assert_awaited_once_with(page, ARTICLE.title, code)


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "publisher",
    [csdn.CsdnPublisher(), douyin.DouyinPublisher("imagetext"),
     douyin.DouyinPublisher("article"), eastmoney.EastmoneyPublisher()],
)
async def test_unproved_list_or_error_destination_stays_unknown(
    monkeypatch, publisher,
) -> None:
    monkeypatch.setattr(
        bk, "classify_loaded_article_page", AsyncMock(return_value=None), raising=False
    )
    assert await publisher.classify_post_submit_navigation(
        Page("https://example.invalid/manage"), ARTICLE
    ) is None


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("publisher", "url", "success_func", "success_value"),
    [
        (baijiahao.BaijiahaoPublisher(),
         "https://baijiahao.baidu.com/builder/rc/edit?type=news",
         baijiahao._NEW_SUCCESS_MODAL_JS, {"ok": True}),
        (bilibili.BilibiliPublisher(),
         "https://member.bilibili.com/platform/upload-manager/opus",
         bilibili._NEW_SUCCESS_UI_JS, True),
    ],
)
async def test_fresh_success_ui_requires_official_destination(
    monkeypatch, publisher, url, success_func, success_value,
) -> None:
    monkeypatch.setattr(
        bk, "classify_loaded_article_page", AsyncMock(return_value=None), raising=False
    )
    signal = {"fresh": True}

    async def eval_script(_page, _script, *, default, _func, _arg):
        assert _func == success_func
        return success_value if signal["fresh"] else default

    monkeypatch.setattr(bk, "eval_script", eval_script)
    assert await publisher.classify_post_submit_navigation(Page(url), ARTICLE) is None
    assert await publisher.classify_post_submit_navigation(
        Page("https://passport.example.invalid/login"), ARTICLE
    ) is None
    signal["fresh"] = False
    assert await publisher.classify_post_submit_navigation(Page(url), ARTICLE) is None


@pytest.mark.parametrize(
    ("method", "checkpoint", "marker", "click"),
    [
        (baijiahao.BaijiahaoPublisher._click_publish_and_extract,
         'await on_step("提交百家号最终发布"', "bk.note_final_publish_click(page)",
         "_PUBLISH_CLICK_JS"),
        (baijiahao.BaijiahaoPublisher._click_publish_confirmation_once,
         'await on_step("确认百家号最终发布"', "bk.note_final_publish_click(page)",
         ".first.click("),
        (bilibili.BilibiliPublisher._click_publish_and_extract,
         'await on_step("提交 B 站专栏最终发布"', "bk.note_final_publish_click(page)",
         "_CLICK_PUBLISH_JS"),
        (bilibili.BilibiliPublisher._click_confirmation_once,
         'await on_step("确认 B 站专栏最终发布"', "bk.note_final_publish_click(page)",
         "_CLICK_CONFIRM_JS"),
        (csdn.CsdnPublisher._click_publish_and_extract,
         'await on_step("提交 CSDN 最终发布"', "bk.note_final_publish_click(page)",
         "await btn.click("),
        (douyin.DouyinPublisher._click_publish_and_extract,
         'await on_step("提交抖音最终发布"', "bk.note_final_publish_click(page)",
         "await publish_button.click("),
        (eastmoney.EastmoneyPublisher._submit_final_once,
         "armed = True", "bk.note_final_publish_click(page)",
         "await submit.click("),
    ],
)
def test_final_click_marker_follows_checkpoint_and_precedes_dispatch(
    method, checkpoint, marker, click,
) -> None:
    source = inspect.getsource(method)
    marker_at = source.index(marker)
    click_at = source.index(click, marker_at)
    assert source.index(checkpoint) < marker_at < click_at
    assert source.index("bk.note_final_publish_click_completed(page)", click_at) > click_at


def test_csdn_confirmation_marker_only_after_final_stop_gate() -> None:
    source = inspect.getsource(csdn.CsdnPublisher._click_by_texts)
    final_flow = inspect.getsource(csdn.CsdnPublisher._click_publish_and_extract)
    assert final_flow.count("final_confirmation=True") == 2
    assert source.index("if stop_if is not None and stop_if():", source.index("await before_click()")) \
        < source.index("bk.note_final_publish_click(page)") \
        < source.index("await loc.first.click(")
