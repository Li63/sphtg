from __future__ import annotations

from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.publishers import baijiahao as mod
from app.publishers.baijiahao import (
    BaijiahaoPublisher,
    _is_possible_final_submit_request,
)
from app.publishers.platform_rules_v2 import load_platform_rules_v2
from app.schemas import Account, Article, PublishOpts


VERSION = "v2.20261209.1"


def _article() -> Article:
    return Article(title="百家号 v2 规则", content="完整正文", cover_local_path="/tmp/a.png")


@pytest.mark.asyncio
async def test_v2_rules_load_and_activate_without_entering_v1_loader() -> None:
    publisher = BaijiahaoPublisher()
    publisher._run = AsyncMock(return_value="v2")
    page = SimpleNamespace(
        on=lambda *_args: None, remove_listener=lambda *_args: None, context=None,
    )
    opts = PublishOpts(page_rules_version=VERSION)
    opts._baijia_subject_binding = AsyncMock()

    assert await publisher.publish(
        page, Account(id=1, platform_code="baijiahao"), _article(), opts,
    ) == "v2"
    assert publisher._v2_rules_enabled is True
    assert publisher._online_rules_enabled is True
    assert publisher._online_page_rules == load_platform_rules_v2("baijiahao")
    assert publisher.editor_url.endswith("/builder/rc/edit?type=news")


def test_v2_only_marks_configured_publish_paths_as_possible_final_submit() -> None:
    rules = load_platform_rules_v2("baijiahao")
    keywords = rules["platform_specific"]["publish_api_path_keywords"]
    autosave = SimpleNamespace(
        method="POST", url="https://baijiahao.baidu.com/pcui/article/autosave",
    )
    publish = SimpleNamespace(
        method="POST", url="https://baijiahao.baidu.com/pcui/article/submit",
    )
    assert _is_possible_final_submit_request(autosave)  # v1 remains fail-closed.
    assert not _is_possible_final_submit_request(autosave, keywords)
    assert _is_possible_final_submit_request(publish, keywords)


@pytest.mark.asyncio
async def test_v2_bound_subject_rechecks_editor_without_opening_settings_tab(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = BaijiahaoPublisher()
    publisher._v2_rules_enabled = publisher._online_rules_enabled = True
    publisher._online_page_rules = load_platform_rules_v2("baijiahao")
    publisher._online_stable_bound = True
    publisher._online_stable_name = "作者"
    publisher._online_subject_observer = SimpleNamespace(
        wait_authenticated_author=AsyncMock(return_value=True),
    )
    monkeypatch.setattr(
        mod, "read_stable_subject",
        AsyncMock(side_effect=AssertionError("must not open settings after binding")),
    )
    await publisher._assert_online_stable_subject(object())
    publisher._online_subject_observer.wait_authenticated_author.assert_awaited_once()


@pytest.mark.asyncio
async def test_v2_reviewing_target_row_is_success_after_accepted_receipt(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = BaijiahaoPublisher()
    publisher._v2_rules_enabled = publisher._online_rules_enabled = True
    publisher._online_page_rules = load_platform_rules_v2("baijiahao")
    publisher._expected_submit_title = "本次文章"
    publisher._submission_receipt = "publish_api_accepted"
    page = SimpleNamespace(
        url="https://baijiahao.baidu.com/builder/rc/content",
    )
    publisher._final_submit_source_page = page
    publisher._final_submit_source_was_editor = True
    publisher._publish_api_watcher = SimpleNamespace(
        business_state="accepted", accepted_article_id="123456789",
        flush=AsyncMock(),
    )
    page.evaluate = AsyncMock(side_effect=[
        {"ready": True, "login": False, "captcha": False},
        "",
        {"articleLink": "matched", "statusMarker": "reviewing"},
    ])
    monkeypatch.setattr(mod.bk, "classify_loaded_article_page", AsyncMock(return_value=None))

    assert await publisher.classify_post_submit_navigation(
        page, Article(title="本次文章", content="正文"),
    ) == "submitted_list"
    assert page.evaluate.await_args_list[-1].args[1] == {
        "article_id": "123456789", "title": "本次文章",
    }


@pytest.mark.asyncio
async def test_v1_and_empty_versions_keep_their_existing_activation_modes() -> None:
    publisher = BaijiahaoPublisher()
    publisher._run = AsyncMock(return_value="ok")
    page = SimpleNamespace(
        on=lambda *_args: None, remove_listener=lambda *_args: None, context=None,
    )
    await publisher.publish(
        page, Account(id=1, platform_code="baijiahao"), _article(),
        PublishOpts(page_rules_version=""),
    )
    assert not publisher._online_rules_enabled and not publisher._v2_rules_enabled

