"""Current Zhihu candidate writes only title and complete visible body text."""

from __future__ import annotations

from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.errors import FormatRepairExhaustedError, PlatformDownError
from app.publishers import zhihu
from app.publishers.zhihu import ZhihuPublisher
from app.schemas import Account, Article, PublishOpts


class _TextLocator:
    def __init__(self, text: str = "", *, images: int = 0) -> None:
        self.text = text
        self.images = images

    async def count(self) -> int:
        return 1

    async def is_visible(self) -> bool:
        return True

    async def inner_text(self, **_kwargs) -> str:
        return self.text

    def locator(self, selector: str):
        assert selector == "img"
        return SimpleNamespace(count=AsyncMock(return_value=self.images))


@pytest.mark.asyncio
async def test_current_candidate_stops_before_publish_and_never_dispatches_media(monkeypatch) -> None:
    page = SimpleNamespace(_geo_desktop_editor_prepared=True, wait_for_load_state=AsyncMock())
    publisher = ZhihuPublisher()
    steps: list[str] = []
    monkeypatch.setattr(zhihu, "render_zhihu_plain_text", AsyncMock(return_value="heading text quote"))
    publisher._guard_login_and_risk = AsyncMock()  # noqa: SLF001
    publisher._guard_candidate_editor = AsyncMock()  # noqa: SLF001
    publisher._assert_candidate_subject = AsyncMock()  # noqa: SLF001
    publisher._bind_candidate_editor_route = AsyncMock()  # noqa: SLF001
    publisher._guard_candidate_final_state = AsyncMock()  # noqa: SLF001
    publisher._fill_title = AsyncMock(side_effect=lambda *_: steps.append("title"))  # noqa: SLF001
    publisher._fill_body_plain = AsyncMock(side_effect=lambda *_: steps.append("body"))  # noqa: SLF001
    publisher._upload_cover = AsyncMock()  # noqa: SLF001
    publisher._upload_inline_image = AsyncMock()  # noqa: SLF001
    publisher._declare_ai = AsyncMock()  # noqa: SLF001
    publisher._wait_publish_button = AsyncMock(return_value=object())  # noqa: SLF001
    publisher._click_publish_and_extract = AsyncMock()  # noqa: SLF001

    result = await publisher.publish(
        page,
        Account(id=1, platform_code="zhihu"),
        Article(
            title="sample title", content="## heading\ntext\n> quote\n![ignored](local.png)",
            cover_local_path="/tmp/unused-cover.png",
            inline_images={"local.png": "/tmp/unused-inline.png"},
        ),
        PublishOpts(desktop_execution=True, dry_run=True),
    )

    assert result.platform_post_id == "dry-run"
    assert steps == ["title", "body"]
    publisher._upload_cover.assert_not_awaited()  # noqa: SLF001
    publisher._upload_inline_image.assert_not_awaited()  # noqa: SLF001
    publisher._click_publish_and_extract.assert_not_awaited()  # noqa: SLF001


@pytest.mark.asyncio
@pytest.mark.parametrize("readback", [
    "heading text quot",  # missing word character
    "heading quote text",  # same words, wrong order
    "heading textquote",  # whitespace is meaningful
    "",  # empty readback
])
async def test_plain_body_readback_requires_complete_ordered_text(readback: str) -> None:
    publisher = ZhihuPublisher()
    publisher._plain_expected_text = "heading text quote"  # noqa: SLF001
    publisher._plain_body_dispatched = True  # noqa: SLF001
    publisher._body_target = AsyncMock()  # noqa: SLF001
    body = _TextLocator(readback)
    page = SimpleNamespace(locator=lambda _selector: body)

    with pytest.raises(FormatRepairExhaustedError) as exc:
        await publisher._verify_plain_body(page)  # noqa: SLF001
    assert exc.value.format_validation["failure_stage"] == "readback.zhihu.plain_text_mismatch"


@pytest.mark.asyncio
async def test_plain_body_readback_accepts_exact_text_and_rejects_images() -> None:
    publisher = ZhihuPublisher()
    publisher._plain_expected_text = "heading text quote"  # noqa: SLF001
    publisher._plain_body_dispatched = True  # noqa: SLF001
    publisher._body_target = AsyncMock()  # noqa: SLF001
    body = _TextLocator("heading  text\nquote")
    page = SimpleNamespace(locator=lambda _selector: body)

    await publisher._verify_plain_body(page)  # noqa: SLF001
    body.images = 1
    with pytest.raises(FormatRepairExhaustedError) as exc:
        await publisher._verify_plain_body(page)  # noqa: SLF001
    assert exc.value.format_validation["failure_stage"] == "readback.zhihu.plain_image_present"


@pytest.mark.asyncio
async def test_plain_body_keyboard_failure_stops_without_second_dispatch(monkeypatch) -> None:
    publisher = ZhihuPublisher()
    publisher._plain_expected_text = "heading text"  # noqa: SLF001
    publisher._resolve_body_editor = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._candidate_page_rules = {"rules_version": "2026-11-26.3"}  # noqa: SLF001
    publisher._body_target = AsyncMock(return_value=SimpleNamespace(root=None, selector=".public-DraftEditor-content"))  # noqa: SLF001
    monkeypatch.setattr(zhihu.bk, "eval_script", AsyncMock(return_value="empty"))
    monkeypatch.setattr(zhihu.asyncio, "sleep", AsyncMock())
    publisher._type_plain = AsyncMock(side_effect=RuntimeError("unsafe page detail"))  # noqa: SLF001
    publisher._verify_plain_body = AsyncMock()  # noqa: SLF001

    with pytest.raises(FormatRepairExhaustedError) as exc:
        await publisher._fill_body_plain(SimpleNamespace())  # noqa: SLF001
    assert exc.value.format_validation["failure_stage"] == "write.zhihu.plain_keyboard"
    assert "unsafe page detail" not in str(exc.value)
    publisher._type_plain.assert_awaited_once()  # noqa: SLF001
    publisher._verify_plain_body.assert_not_awaited()  # noqa: SLF001
    with pytest.raises(PlatformDownError):
        await publisher._fill_body_plain(SimpleNamespace())  # noqa: SLF001
    publisher._type_plain.assert_awaited_once()  # noqa: SLF001


@pytest.mark.asyncio
async def test_plain_body_types_once_and_reads_back_without_image_or_quote_tools(monkeypatch) -> None:
    publisher = ZhihuPublisher()
    publisher._plain_expected_text = "heading quoted words body"  # noqa: SLF001
    publisher._resolve_body_editor = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._candidate_page_rules = {"rules_version": "2026-11-26.3"}  # noqa: SLF001
    monkeypatch.setattr(zhihu.bk, "eval_script", AsyncMock(return_value="empty"))
    monkeypatch.setattr(zhihu.asyncio, "sleep", AsyncMock())
    publisher._body_target = AsyncMock(return_value=SimpleNamespace(root=None, selector=".public-DraftEditor-content"))  # noqa: SLF001
    publisher._upload_cover = AsyncMock()  # noqa: SLF001
    publisher._upload_inline_image = AsyncMock()  # noqa: SLF001
    body = _TextLocator()
    page = SimpleNamespace(locator=lambda _selector: body)

    async def write_once(_page, text: str) -> None:
        body.text = text

    publisher._type_plain = AsyncMock(side_effect=write_once)  # noqa: SLF001
    count = await publisher._fill_body_plain(page)  # noqa: SLF001

    assert count == 0
    publisher._type_plain.assert_awaited_once_with(page, "heading quoted words body")  # noqa: SLF001
    publisher._upload_cover.assert_not_awaited()  # noqa: SLF001
    publisher._upload_inline_image.assert_not_awaited()  # noqa: SLF001


@pytest.mark.asyncio
async def test_plain_candidate_rechecks_identity_before_each_keyboard_action() -> None:
    publisher = ZhihuPublisher()
    publisher._plain_text_mode = True  # noqa: SLF001
    publisher._candidate_page_rules = {"rules_version": "2026-11-26.3"}  # noqa: SLF001
    publisher._focus_editor = AsyncMock()  # noqa: SLF001
    publisher._assert_candidate_subject = AsyncMock(  # noqa: SLF001
        side_effect=[None, None, PlatformDownError("identity changed")],
    )
    keyboard = SimpleNamespace(insert_text=AsyncMock(), press=AsyncMock())
    page = SimpleNamespace(keyboard=keyboard)

    with pytest.raises(PlatformDownError):
        await publisher._type_plain(page, "first line\nsecond line")  # noqa: SLF001
    keyboard.insert_text.assert_awaited_once_with("first line")
    keyboard.press.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize("second_state", ["nonempty", "probe_error"])
async def test_plain_candidate_stops_on_delayed_refill_without_clearing(
    monkeypatch, second_state: str,
) -> None:
    publisher = ZhihuPublisher()
    publisher._plain_expected_text = "safe body"  # noqa: SLF001
    publisher._candidate_page_rules = {"rules_version": "2026-11-26.3"}  # noqa: SLF001
    publisher._resolve_body_editor = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._body_target = AsyncMock(  # noqa: SLF001
        return_value=SimpleNamespace(root=None, selector=".public-DraftEditor-content"),
    )
    probe = AsyncMock(side_effect=["empty", second_state])
    monkeypatch.setattr(zhihu.bk, "eval_script", probe)
    monkeypatch.setattr(zhihu.asyncio, "sleep", AsyncMock())
    publisher._type_plain = AsyncMock()  # noqa: SLF001
    publisher._clear_body_for_repair = AsyncMock()  # noqa: SLF001
    keyboard = SimpleNamespace(insert_text=AsyncMock(), press=AsyncMock())
    page = SimpleNamespace(keyboard=keyboard)

    with pytest.raises(FormatRepairExhaustedError) as exc:
        await publisher._fill_body_plain(page)  # noqa: SLF001
    assert exc.value.format_validation["failure_stage"] == "clear.zhihu.plain_body"
    assert probe.await_count == 2
    publisher._clear_body_for_repair.assert_not_awaited()  # noqa: SLF001
    publisher._type_plain.assert_not_awaited()  # noqa: SLF001
    keyboard.insert_text.assert_not_awaited()
    keyboard.press.assert_not_awaited()


@pytest.mark.asyncio
async def test_plain_writer_without_frozen_candidate_rules_cannot_touch_body() -> None:
    publisher = ZhihuPublisher()
    publisher._plain_expected_text = "safe body"  # noqa: SLF001
    publisher._resolve_body_editor = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._type_plain = AsyncMock()  # noqa: SLF001
    with pytest.raises(PlatformDownError):
        await publisher._fill_body_plain(SimpleNamespace())  # noqa: SLF001
    publisher._type_plain.assert_not_awaited()  # noqa: SLF001


@pytest.mark.asyncio
@pytest.mark.parametrize("readback", ["complete", "truncated", "reordered"])
async def test_long_plain_body_requires_full_ordered_readback(readback: str) -> None:
    expected = "甲乙丙丁" * 1024 + "知乎全文末尾"
    actual = {
        "complete": expected,
        "truncated": expected[:-6],
        "reordered": expected[-6:] + expected[:-6],
    }[readback]
    publisher = ZhihuPublisher()
    publisher._plain_expected_text = expected  # noqa: SLF001
    publisher._plain_body_dispatched = True  # noqa: SLF001
    publisher._body_target = AsyncMock()  # noqa: SLF001
    page = SimpleNamespace(locator=lambda _selector: _TextLocator(actual))

    if readback == "complete":
        await publisher._verify_plain_body(page)  # noqa: SLF001
    else:
        with pytest.raises(FormatRepairExhaustedError) as exc:
            await publisher._verify_plain_body(page)  # noqa: SLF001
        assert exc.value.format_validation["failure_stage"] == "readback.zhihu.plain_text_mismatch"
