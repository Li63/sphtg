"""Offline post-click target checks for the six group B publishers."""

from __future__ import annotations

import hashlib
import inspect
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.publishers import jianshu, lieju, netease, qiehao, smzdm, sohu
from app.schemas import Article


_PUBLISHERS = (
    (jianshu.JianshuPublisher, "jianshu"),
    (lieju.LiejuPublisher, "lieju"),
    (netease.NeteasePublisher, "netease"),
    (qiehao.QiehaoPublisher, "qiehao"),
    (smzdm.SmzdmPublisher, "smzdm"),
    (sohu.SohuPublisher, "sohu"),
)


@pytest.mark.asyncio
@pytest.mark.parametrize("publisher_type,code", _PUBLISHERS)
async def test_public_article_classifier_is_read_only_and_scoped(
    monkeypatch, publisher_type, code,
):
    page = SimpleNamespace(url="https://example.invalid/no-article")
    article = Article(title="脱敏测试标题", content="脱敏测试正文")
    classify = AsyncMock(side_effect=[None, "article"])
    monkeypatch.setattr(jianshu.bk, "classify_loaded_article_page", classify, raising=False)
    publisher = publisher_type()
    if code == "netease":
        publisher._classify_gate = AsyncMock(return_value=("ok", ""))
    if code == "sohu":
        publisher._guard_after_publish = AsyncMock()

    assert await publisher.classify_post_submit_navigation(page, article) is None
    expected = None if code == "sohu" else "article"
    assert await publisher.classify_post_submit_navigation(page, article) == expected
    assert classify.await_args_list[0].args == (page, article.title, code)
    assert classify.await_args_list[1].args == (page, article.title, code)


@pytest.mark.asyncio
async def test_sohu_article_requires_receipt_and_matching_child_author(monkeypatch):
    article = Article(title="脱敏测试标题", content="脱敏测试正文")
    page = SimpleNamespace(url="https://www.sohu.com/a/123_456")
    classify = AsyncMock(return_value="article")
    monkeypatch.setattr(sohu.bk, "classify_loaded_article_page", classify)
    publisher = sohu.SohuPublisher()
    publisher._submission_receipt = "publish_api_accepted"
    publisher._accepted_post_id = "123"
    publisher._accepted_account_id = "456"
    publisher._online_subject_hash = hashlib.sha256(b"sohu\0" + b"789").hexdigest()
    assert await publisher.classify_post_submit_navigation(page, article) == "article"
    classify.assert_awaited_once_with(page, article.title, "sohu")

    page.url = "https://www.sohu.com/a/123_999"
    assert await publisher.classify_post_submit_navigation(page, article) is None
    page.url = "https://www.sohu.com/a/123_456"
    publisher._submission_receipt = None
    assert await publisher.classify_post_submit_navigation(page, article) is None


@pytest.mark.asyncio
@pytest.mark.parametrize("publisher_type,_code", _PUBLISHERS)
async def test_public_article_probe_error_fails_closed(monkeypatch, publisher_type, _code):
    monkeypatch.setattr(
        jianshu.bk,
        "classify_loaded_article_page",
        AsyncMock(side_effect=RuntimeError("page closed")),
        raising=False,
    )
    publisher = publisher_type()
    page = SimpleNamespace(url="https://example.invalid/no-article")
    assert await publisher.classify_post_submit_navigation(
        page, Article(title="脱敏测试标题")
    ) is None


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "url,gate,error,ready,expected",
    [
        (netease.DEFAULT_CONTENT_URL, "ok", False, True, None),
        (netease.DEFAULT_CONTENT_URL, "login", False, True, None),
        (netease.DEFAULT_CONTENT_URL, "ok", True, True, None),
        (netease.DEFAULT_CONTENT_URL, "ok", None, True, None),
        (netease.DEFAULT_CONTENT_URL, "ok", False, False, None),
        (netease.DEFAULT_EDITOR_URL, "ok", False, True, None),
    ],
)
async def test_netease_list_requires_loaded_creator_route_without_blocker(
    monkeypatch, url, gate, error, ready, expected,
):
    page = SimpleNamespace(url=url)
    publisher = netease.NeteasePublisher()
    publisher._classify_gate = AsyncMock(return_value=(gate, ""))
    monkeypatch.setattr(netease.bk, "classify_loaded_article_page", AsyncMock(return_value=None), raising=False)

    async def evaluate(_page, _script, *, default, _func, _arg):
        if _func == netease._SCOPED_SUBMIT_ERROR_JS:
            return error
        if _func == netease._CONTENT_LIST_READY_JS:
            return ready
        return default

    monkeypatch.setattr(netease.bk, "eval_script", evaluate)
    assert await publisher.classify_post_submit_navigation(
        page, Article(title="脱敏标题")
    ) == expected


@pytest.mark.asyncio
@pytest.mark.parametrize("error,ready,expected", [
    (False, True, None),
    (True, True, None),
    (None, True, None),
    (False, False, None),
])
async def test_sohu_list_requires_loaded_management_route_without_error(
    monkeypatch, error, ready, expected,
):
    page = SimpleNamespace(url=sohu._DEFAULT_MANAGE_URL)
    publisher = sohu.SohuPublisher()
    publisher._guard_after_publish = AsyncMock()
    monkeypatch.setattr(sohu.bk, "classify_loaded_article_page", AsyncMock(return_value=None), raising=False)

    async def evaluate(_page, _script, *, default, _func, _arg):
        if _func == sohu._SCOPED_SUBMIT_ERROR_JS:
            return error
        if _func == sohu._MANAGEMENT_LIST_READY_JS:
            return ready
        return default

    monkeypatch.setattr(sohu.bk, "eval_script", evaluate)
    assert await publisher.classify_post_submit_navigation(
        page, Article(title="脱敏标题")
    ) == expected


@pytest.mark.asyncio
async def test_sohu_rejects_public_home_and_challenge(monkeypatch):
    publisher = sohu.SohuPublisher()
    article = Article(title="脱敏标题")
    monkeypatch.setattr(sohu.bk, "classify_loaded_article_page", AsyncMock(return_value=None), raising=False)
    assert await publisher.classify_post_submit_navigation(
        SimpleNamespace(url="https://mp.sohu.com/"), article
    ) is None
    publisher._guard_after_publish = AsyncMock(side_effect=RuntimeError("challenge"))
    assert await publisher.classify_post_submit_navigation(
        SimpleNamespace(url=sohu._DEFAULT_MANAGE_URL), article
    ) is None


@pytest.mark.parametrize("source,checkpoint,mark,click", [
    (jianshu.JianshuPublisher._click_publish_and_extract,
     'await on_step("提交简书最终发布"', "bk.note_final_publish_click(page)",
     "await page.locator('[data-geo-publish=\"1\"]').first.click("),
    (lieju.LiejuPublisher._submit_once,
     "self._submit_started = True", "bk.note_final_publish_click(page)",
     "await submit.click("),
    (netease.NeteasePublisher._click_publish_and_extract,
     "await on_step(\"提交网易号发布流程\"", "bk.note_final_publish_click(page)",
     "if not await self._click_publish_button(page)"),
    (qiehao.QiehaoPublisher._handle_publish_settings,
     "await on_step(\"确认企鹅号最终发布\"", "bk.note_final_publish_click(page)",
     "await publish_button.click("),
    (smzdm.SmzdmPublisher._click_publish_confirmation_once,
     "await on_step(\"确认什么值得买最终发布\"", "bk.note_final_publish_click(page)",
     "clicked = await bk.eval_script("),
    (sohu.SohuPublisher._click_publish_confirmation_once,
     "await on_step(\"确认搜狐最终发布\"", "bk.note_final_publish_click(page)",
     "clicked = await bk.eval_script("),
])
def test_final_click_marker_follows_checkpoint_and_precedes_dispatch(
    source, checkpoint, mark, click,
):
    body = inspect.getsource(source)
    assert body.index(checkpoint) < body.index(mark) < body.index(click)


@pytest.mark.parametrize("source,mark,click", [
    (qiehao.QiehaoPublisher._open_publish_dialog,
     "bk.note_final_publish_click(page)", "await publish_button.click("),
    (smzdm.SmzdmPublisher.do_publish,
     "bk.note_final_publish_click(page)", "clicked = await bk.eval_script("),
    (sohu.SohuPublisher._click_publish_and_extract,
     "bk.note_final_publish_click(page)", "clicked = await bk.eval_script("),
])
def test_primary_publish_click_is_marked_before_dispatch(source, mark, click):
    body = inspect.getsource(source)
    assert body.index(mark) < body.index(click)


def test_jianshu_confirmation_callback_marks_after_checkpoint():
    body = inspect.getsource(jianshu.JianshuPublisher._click_publish_and_extract)
    callback = body.split("async def checkpoint_confirmation()", 1)[1]
    assert callback.index('await on_step("确认简书最终发布"') < callback.index(
        "bk.note_final_publish_click(page)"
    ) < callback.index("await self._click_by_texts(")


def test_qiehao_primary_publish_entry_follows_durable_checkpoint():
    body = inspect.getsource(qiehao.QiehaoPublisher._real_publish)
    assert body.index('await on_step(') < body.index(
        'entry_state = await self._open_publish_dialog(page, box)'
    )


def test_netease_second_phase_marks_after_continuation_checkpoint():
    body = inspect.getsource(netease.NeteasePublisher._click_publish_and_extract)
    phase = body.split('await on_step("确认网易号二阶段最终发布"', 1)[1]
    assert phase.index("bk.note_final_publish_click(page)") < phase.index(
        "await page.locator('[data-geo-final-pub=\"1\"]')"
    )
