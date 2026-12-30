"""Focused Sohu schema-v2 publisher behavior."""

from __future__ import annotations

import hashlib
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.errors import UnknownError
from app.publishers import sohu as sohu_mod
from app.publishers.platform_rules_v2 import load_platform_rules_v2
from app.publishers.sohu import SUB_ACCOUNT_EXTRA_KEY, SohuPublisher
from app.schemas import Account, Article, CookieBundle, PublishOpts


def _article() -> Article:
    return Article(title="搜狐 v2 完整测试", content="完整正文")


def _account() -> Account:
    return Account(
        id=1,
        platform_code="sohu",
        platform_subject_hash=hashlib.sha256(b"sohu\0" + b"1234").hexdigest(),
        cookies=CookieBundle(extra={SUB_ACCOUNT_EXTRA_KEY: "矩阵账号"}),
    )


@pytest.mark.asyncio
async def test_v2_rules_activate_before_editor_access() -> None:
    publisher = SohuPublisher()
    publisher._open_editor = AsyncMock(side_effect=AssertionError("editor entered"))

    with pytest.raises(AssertionError, match="editor entered"):
        await publisher.publish(
            SimpleNamespace(url="https://mp.sohu.com/"),
            _account(),
            _article(),
            PublishOpts(page_rules_version="v2.20261209.1"),
        )

    assert publisher._v2_rules_enabled
    assert publisher._online_rules_enabled
    assert publisher._online_page_rules["schema_version"] == 2
    assert publisher.editor_url.endswith(
        "/mpfe/v4/contentManagement/news/addarticle?contentStatus=1"
    )


@pytest.mark.asyncio
async def test_v2_review_pending_row_is_submitted_list(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = SohuPublisher()
    publisher._v2_rules_enabled = True
    publisher._online_rules_enabled = True
    publisher._online_page_rules = load_platform_rules_v2("sohu")
    publisher._submission_receipt = "publish_api_accepted"
    publisher._accepted_post_id = "9876"
    publisher._accepted_account_id = "4321"
    publisher._online_matrix_name = "矩阵账号"
    publisher._online_matrix_child_id = "4321"
    publisher._online_child_binding_persisted = True
    publisher._online_subject_hash = hashlib.sha256(
        b"sohu\0" + b"1234"
    ).hexdigest()
    monkeypatch.setattr(
        sohu_mod.bk, "classify_loaded_article_page", AsyncMock(return_value=None)
    )
    monkeypatch.setattr(
        sohu_mod.bk,
        "eval_script",
        AsyncMock(side_effect=[
            {
                "state": "ready",
                "id": "1234",
                "name": "母账号",
                "names": ["矩阵账号", "矩阵账号"],
            },
            "review_pending:4321",
        ]),
    )

    result = await publisher.classify_post_submit_navigation(
        SimpleNamespace(
            url="https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
        ),
        _article(),
    )

    assert result == "submitted_list"
    assert publisher._post_submit_classification == "review_pending"


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("names", "failure"),
    [(["矩阵账号", "矩阵账号"], ""), (["矩阵账号", "其他账号"], "sohu_identity_visible")],
)
async def test_v2_visible_account_names_dedupe_only_equal_values(
    names: list[str], failure: str,
) -> None:
    publisher = SohuPublisher()
    publisher._v2_rules_enabled = True
    publisher._online_rules_enabled = True
    publisher._online_page_rules = load_platform_rules_v2("sohu")
    publisher._online_matrix_name = "矩阵账号"
    publisher._online_subject_hash = hashlib.sha256(
        b"sohu\0" + b"1234"
    ).hexdigest()
    publisher._online_child_scope_ok = AsyncMock(return_value=True)
    page = SimpleNamespace(
        url="https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle",
        evaluate=AsyncMock(side_effect=[
            names, {"state": "ready", "id": "1234", "name": "母账号"}
        ]),
    )

    assert await publisher._online_identity_failure(page) == failure


@pytest.mark.asyncio
async def test_v2_title_uses_configured_fallback_and_timeout(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    rules = load_platform_rules_v2("sohu")
    rules["selectors"]["title"] = [".missing-title", ".configured-title"]
    rules["timeouts"]["field_s"] = 7
    publisher = SohuPublisher()
    publisher._v2_rules_enabled = True
    publisher._online_rules_enabled = True
    publisher._online_page_rules = rules
    monkeypatch.setattr(sohu_mod, "_wait_visible_ok", AsyncMock(return_value=True))
    missing = SimpleNamespace(count=AsyncMock(return_value=0))
    field = SimpleNamespace(
        count=AsyncMock(return_value=1),
        is_visible=AsyncMock(return_value=True),
        fill=AsyncMock(),
        evaluate=AsyncMock(return_value=True),
        input_value=AsyncMock(return_value="配置标题"),
    )
    page = SimpleNamespace(
        locator=lambda selector: {
            ".missing-title": missing,
            ".configured-title": field,
        }[selector]
    )

    await publisher._fill_title(page, "配置标题")

    field.fill.assert_awaited_once_with("配置标题", timeout=7000)


@pytest.mark.asyncio
async def test_v2_submit_latch_blocks_a_second_attempt() -> None:
    publisher = SohuPublisher()
    publisher._v2_rules_enabled = True
    publisher._online_rules_enabled = True
    publisher._online_page_rules = load_platform_rules_v2("sohu")
    publisher._final_submit_attempted = True
    publisher._online_submit_button = AsyncMock(return_value=SimpleNamespace())
    publisher._dismiss_overlays = AsyncMock()

    with pytest.raises(UnknownError, match="禁止再次点击"):
        await publisher._click_publish_and_extract(
            SimpleNamespace(url="https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"),
            AsyncMock(),
            article=_article(),
        )


@pytest.mark.asyncio
async def test_v1_version_stays_on_frozen_loader() -> None:
    publisher = SohuPublisher()
    publisher._open_editor = AsyncMock(side_effect=AssertionError("v1 editor entered"))
    with pytest.raises(AssertionError, match="v1 editor entered"):
        await publisher.publish(
            SimpleNamespace(url="https://mp.sohu.com/"),
            _account(),
            _article(),
            PublishOpts(page_rules_version="2026-12-06.2"),
        )
    assert publisher._online_rules_enabled
    assert not publisher._v2_rules_enabled
    assert publisher._online_page_rules["schema_version"] == 1
