"""Direct publisher dry-runs stop after fields and publish-button detection."""

from __future__ import annotations

import pytest

from app.publishers import baijiahao as baijiahao_module
from app.publishers import sohu as sohu_module
from app.publishers.baijiahao import BaijiahaoPublisher
from app.publishers.csdn import CsdnPublisher
from app.publishers.jianshu import JianshuPublisher
from app.publishers.sohu import SohuPublisher
from app.schemas import Account, Article, PublishOpts


class _PublishButton:
    async def count(self) -> int:
        return 1

    async def is_visible(self) -> bool:
        return True

    async def is_enabled(self) -> bool:
        return True

    async def inner_text(self) -> str:
        return "发布"

    async def click(self, *_args, **_kwargs) -> None:
        raise AssertionError("dry-run reached the final publish click")


class FakePage:
    async def goto(self, *_args, **_kwargs) -> None:
        return None

    async def wait_for_load_state(self, *_args, **_kwargs) -> None:
        return None

    def locator(self, _selector: str) -> _PublishButton:
        return _PublishButton()


async def noop(*_args, **_kwargs) -> None:
    return None


async def forbidden_final_click(*_args, **_kwargs):
    raise AssertionError("dry-run reached the final publish click")


def article(*, cover: bool = False) -> Article:
    return Article(
        id=91,
        title="桌面发布安全灰度测试文章",
        content="这是一段只用于本地模拟编辑器的测试正文。" * 20,
        summary="本地 dry-run 测试摘要",
        cover_local_path="/isolated/task/cover.png" if cover else "",
        keywords=["桌面发布", "安全测试"],
    )


@pytest.mark.asyncio
async def test_baijiahao_runtime_dry_run_stops_before_final_click(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    events: list[str] = []

    async def classify(_page):
        return "ok", None

    async def visible(*_args, **_kwargs):
        events.append("publish_button_visible")
        return object()

    async def dismiss(_page) -> None:
        events.append("dismiss_tour")

    monkeypatch.setattr(publisher, "_dismiss_tour", dismiss)
    monkeypatch.setattr(publisher, "_classify_page", classify)
    for name in (
        "_ensure_editor_ready", "_require_legacy_editor_layout", "_fill_title",
        "_upload_cover", "_fill_body", "_declare_ai",
    ):
        monkeypatch.setattr(publisher, name, noop)
    monkeypatch.setattr(publisher, "_click_publish_and_extract", forbidden_final_click)
    monkeypatch.setattr(baijiahao_module.bk, "wait_visible", visible)

    result = await publisher._run(
        FakePage(),
        Account(id=7, platform_code="baijiahao"),
        article(cover=True),
        PublishOpts(dry_run=True),
    )
    assert result.platform_post_id == "dry-run"
    assert events == ["dismiss_tour", "publish_button_visible", "dismiss_tour"]


@pytest.mark.asyncio
async def test_csdn_runtime_dry_run_stops_before_final_click(monkeypatch) -> None:
    publisher = CsdnPublisher()

    async def publish_button(*_args, **_kwargs):
        return object()

    for name in (
        "_dismiss_overlays", "_guard_login_captcha_ban", "_fill_title",
        "_fill_body", "_fill_summary", "_fill_tags",
    ):
        monkeypatch.setattr(publisher, name, noop)
    monkeypatch.setattr(publisher, "_find_publish_button", publish_button)
    monkeypatch.setattr(publisher, "_click_publish_and_extract", forbidden_final_click)

    result = await publisher.publish(
        FakePage(),
        Account(id=7, platform_code="csdn"),
        article(),
        PublishOpts(dry_run=True),
    )
    assert result.platform_post_id == "dry-run"


@pytest.mark.asyncio
async def test_jianshu_runtime_dry_run_stops_before_final_click(monkeypatch) -> None:
    publisher = JianshuPublisher()

    async def publish_button(*_args, **_kwargs):
        return object()

    for name in (
        "_dismiss_overlays", "_guard_login_captcha_ban", "_suppress_file_dialog",
        "_maybe_new_article", "_fill_title", "_fill_body",
    ):
        monkeypatch.setattr(publisher, name, noop)
    monkeypatch.setattr(publisher, "_find_publish_button", publish_button)
    monkeypatch.setattr(publisher, "_click_publish_and_extract", forbidden_final_click)

    result = await publisher.publish(
        FakePage(),
        Account(id=7, platform_code="jianshu"),
        article(),
        PublishOpts(dry_run=True),
    )
    assert result.platform_post_id == "dry-run"


@pytest.mark.asyncio
async def test_sohu_runtime_dry_run_stops_before_final_click(monkeypatch) -> None:
    publisher = SohuPublisher()

    async def declaration(*_args, **_kwargs):
        return "无需声明"

    async def visible(*_args, **_kwargs):
        return True

    for name in ("_open_editor", "_fill_title", "_fill_body", "_fill_summary", "_upload_cover"):
        monkeypatch.setattr(publisher, name, noop)
    monkeypatch.setattr(publisher, "_select_creation_declaration", declaration)
    monkeypatch.setattr(publisher, "_click_publish_and_extract", forbidden_final_click)
    monkeypatch.setattr(sohu_module, "_wait_visible_ok", visible)

    result = await publisher.publish(
        FakePage(),
        Account(id=7, platform_code="sohu"),
        article(),
        PublishOpts(dry_run=True),
    )
    assert result.platform_post_id == "dry-run"
