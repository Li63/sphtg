"""Focused Zhihu schema-v2 publisher behavior."""

from __future__ import annotations

from copy import deepcopy
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.errors import PlatformDownError, UnknownError
from app.publishers import platform_rules_v2, zhihu as zhihu_mod
from app.publishers.platform_rules_v2 import load_platform_rules_v2
from app.publishers.zhihu import ZhihuPublisher
from app.schemas import Account, Article, PublishOpts
from app.zhihu_subject import hash_zhihu_subject


PERSON_A = "0123456789abcdef0123456789abcdef"
PERSON_B = "fedcba9876543210fedcba9876543210"


def _account() -> Account:
    return Account(
        id=1,
        platform_code="zhihu",
        platform_subject_hash=hash_zhihu_subject(PERSON_A),
    )


def _article(**kwargs) -> Article:
    values = {"title": "知乎 v2 测试", "content": "完整正文"}
    values.update(kwargs)
    return Article(**values)


@pytest.mark.asyncio
async def test_v2_defaults_to_rich_body_mode() -> None:
    publisher = ZhihuPublisher()
    page = SimpleNamespace(
        goto=AsyncMock(side_effect=AssertionError("editor entered"))
    )

    with pytest.raises(PlatformDownError, match="打开编辑器失败"):
        await publisher.publish(
            page, _account(), _article(),
            PublishOpts(page_rules_version="v2.20261209.1"),
        )

    assert publisher._v2_rules_enabled
    assert publisher._online_rules_enabled
    assert publisher._candidate_page_rules["schema_version"] == 2
    assert publisher._plain_text_mode is False


@pytest.mark.asyncio
async def test_v2_body_mode_plain_switches_flow(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    rules = deepcopy(load_platform_rules_v2("zhihu"))
    rules["platform_specific"]["body_mode"] = "plain"
    monkeypatch.setattr(
        platform_rules_v2, "load_platform_rules_v2", lambda *_args, **_kwargs: rules
    )
    monkeypatch.setattr(
        zhihu_mod, "render_zhihu_plain_text", AsyncMock(return_value="完整正文")
    )
    publisher = ZhihuPublisher()
    page = SimpleNamespace(
        goto=AsyncMock(side_effect=AssertionError("editor entered"))
    )

    with pytest.raises(PlatformDownError, match="打开编辑器失败"):
        await publisher.publish(
            page, _account(), _article(),
            PublishOpts(page_rules_version="v2.20261209.1"),
        )

    assert publisher._plain_text_mode is True


@pytest.mark.asyncio
async def test_v2_subject_is_checked_only_initially_and_before_submit(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ZhihuPublisher()
    publisher._v2_rules_enabled = True
    publisher._online_rules_enabled = True
    publisher._candidate_page_rules = load_platform_rules_v2("zhihu")
    publisher._candidate_subject_hash = hash_zhihu_subject(PERSON_A)
    read_subject = AsyncMock(side_effect=[PERSON_A, PERSON_B])
    monkeypatch.setattr(zhihu_mod, "read_zhihu_subject", read_subject)
    page = SimpleNamespace(url="https://zhuanlan.zhihu.com/write?source=creator")

    await publisher._assert_candidate_subject(page)
    await publisher._assert_candidate_subject(page)
    await publisher._assert_candidate_subject(page, recheck_system=False)
    with pytest.raises(PlatformDownError, match="登录主体已变化"):
        await publisher._assert_candidate_subject(page, final=True)

    assert read_subject.await_count == 2


@pytest.mark.asyncio
async def test_v2_cover_failure_is_optional(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ZhihuPublisher()
    page = SimpleNamespace(
        goto=AsyncMock(), wait_for_load_state=AsyncMock(),
    )
    for name in (
        "_guard_login_and_risk", "_guard_candidate_editor",
        "_assert_candidate_subject", "_bind_candidate_editor_route",
        "_fill_title", "_fill_body", "_declare_ai", "_suppress_file_dialog",
    ):
        monkeypatch.setattr(publisher, name, AsyncMock())
    monkeypatch.setattr(
        publisher, "_upload_cover",
        AsyncMock(side_effect=PlatformDownError("optional cover failed")),
    )
    monkeypatch.setattr(
        publisher, "_click_publish_and_extract",
        AsyncMock(return_value=(
            "https://zhuanlan.zhihu.com/p/123", "123", "post_submit_navigation"
        )),
    )

    result = await publisher.publish(
        page,
        _account(),
        _article(cover_local_path="/tmp/optional-cover.png"),
        PublishOpts(page_rules_version="v2.20261209.1"),
    )

    assert result.platform_post_id == "123"
    publisher._fill_body.assert_awaited_once()
    publisher._click_publish_and_extract.assert_awaited_once()


class _SubmitPage:
    def __init__(self, *, emit_navigation: bool) -> None:
        self.url = "https://zhuanlan.zhihu.com/write"
        self.emit_navigation = emit_navigation
        self.listener = None

    def on(self, event: str, callback) -> None:
        assert event == "framenavigated"
        self.listener = callback

    def remove_listener(self, event: str, callback) -> None:
        assert event == "framenavigated"
        assert callback is self.listener


@pytest.mark.asyncio
@pytest.mark.parametrize("emit_navigation", [True, False])
async def test_v2_submit_still_requires_main_frame_navigation(
    emit_navigation: bool,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ZhihuPublisher()
    publisher._v2_rules_enabled = True
    publisher._online_rules_enabled = True
    publisher._candidate_page_rules = load_platform_rules_v2("zhihu")
    publisher._guard_candidate_final_state = AsyncMock()
    publisher._body_target = AsyncMock(return_value=SimpleNamespace())
    page = _SubmitPage(emit_navigation=emit_navigation)

    async def click(**_kwargs) -> None:
        page.url = "https://zhuanlan.zhihu.com/p/123"
        if page.emit_navigation:
            page.listener(SimpleNamespace(parent_frame=None, url=page.url))

    button = SimpleNamespace(click=AsyncMock(side_effect=click))
    publisher._guard_candidate_final_state.return_value = button
    monkeypatch.setattr(zhihu_mod.bk, "eval_script", AsyncMock(return_value=""))

    if emit_navigation:
        result = await publisher._click_publish_and_extract(
            page, AsyncMock(), article=_article()
        )
        assert result == (
            "https://zhuanlan.zhihu.com/p/123", "123", "post_submit_navigation"
        )
    else:
        with pytest.raises(UnknownError, match="缺少本次主帧导航凭证"):
            await publisher._click_publish_and_extract(
                page, AsyncMock(), article=_article()
            )


@pytest.mark.asyncio
async def test_v1_plain_version_remains_frozen(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(
        zhihu_mod, "render_zhihu_plain_text", AsyncMock(return_value="完整正文")
    )
    publisher = ZhihuPublisher()
    page = SimpleNamespace(
        goto=AsyncMock(side_effect=AssertionError("v1 editor entered"))
    )
    with pytest.raises(PlatformDownError, match="打开编辑器失败"):
        await publisher.publish(
            page, _account(), _article(),
            PublishOpts(page_rules_version="2026-11-26.3"),
        )
    assert publisher._plain_text_mode is True
    assert publisher._online_rules_enabled
    assert not publisher._v2_rules_enabled
    assert publisher._candidate_page_rules["schema_version"] == 1
