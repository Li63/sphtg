"""Local candidate rules must drive real pre-submit controls, never the final click."""

from __future__ import annotations

from contextlib import asynccontextmanager
from copy import deepcopy
import json
from pathlib import Path
from unittest.mock import AsyncMock

import pytest

from app.errors import PlatformDownError
from app.publishers import browserkit as bk
from app.publishers import toutiao as toutiao_mod
from app.publishers.toutiao import ToutiaoPublisher
from app.schemas import PublishOpts


_RULES = Path(__file__).parents[1] / "app" / "publishers" / "platform_rules" / "toutiao.json"
_FIXTURE = Path(__file__).parent / "fixtures" / "toutiao_editor_candidate.html"


def _rules() -> dict:
    return deepcopy(json.loads(_RULES.read_text(encoding="utf-8")))


@asynccontextmanager
async def _page(html: str | None = None):
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(html or _FIXTURE.read_text(encoding="utf-8"))
            yield page
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_image_probe_uses_rule_svg_within_editor(monkeypatch) -> None:
    async with _page() as page:
        publisher = ToutiaoPublisher()
        publisher._candidate_page_rules = _rules()  # noqa: SLF001
        publisher._desktop_execution = True  # noqa: SLF001
        monkeypatch.setattr(toutiao_mod, "_IMAGE_BTN_SVG_PATH_PREFIX", "Mlegacy-mismatch")
        monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
        monkeypatch.setattr(publisher, "_prosemirror_image_sources", AsyncMock(return_value=[]))
        monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=False))
        await page.locator(".syl-toolbar-button").evaluate(
            "el => el.addEventListener('click', () => window.imageClicks = (window.imageClicks || 0) + 1)"
        )
        assert await publisher._resolve_body_editor(page, timeout=0.5) is not None  # noqa: SLF001
        with pytest.raises(PlatformDownError) as caught:
            await publisher._upload_inline_image(page, "/tmp/fixture-only.png")  # noqa: SLF001
        assert caught.value.body_write_substage == "image_file_input"
        assert await page.evaluate("window.imageClicks || 0") == 1


@pytest.mark.asyncio
async def test_candidate_cover_uses_rule_group_and_selected_readback() -> None:
    html = _FIXTURE.read_text(encoding="utf-8").replace(
        "article-cover-radio-group", "candidate-cover-group"
    ).replace("无封面", "模拟无封面")
    async with _page(html) as page:
        publisher = ToutiaoPublisher()
        publisher._candidate_page_rules = _rules()  # noqa: SLF001
        publisher._candidate_page_rules["fields"]["cover"]["group_locator"] = ".candidate-cover-group"  # noqa: SLF001
        publisher._candidate_page_rules["fields"]["cover"]["visible_labels"][2] = "模拟无封面"  # noqa: SLF001
        want = publisher._candidate_cover_label("none")  # noqa: SLF001
        assert want == "模拟无封面"
        assert await publisher._select_cover_radio(page, want, 1.0)  # noqa: SLF001
        assert await page.get_by_label(want, exact=True).is_checked()

        # A second matching owner must stop before changing selection again.
        await page.locator(".candidate-cover-group").evaluate(
            "el => el.insertAdjacentHTML('beforeend', "
            "'<label>模拟无封面<input type=radio name=cover></label>')"
        )
        with pytest.raises(PlatformDownError):
            await publisher._select_cover_radio(page, want, 1.0)  # noqa: SLF001
        assert await page.get_by_label(want, exact=True).count() == 2


@pytest.mark.asyncio
async def test_candidate_declarations_use_rule_labels_and_checked_readback() -> None:
    async with _page() as page:
        publisher = ToutiaoPublisher()
        publisher._candidate_page_rules = _rules()  # noqa: SLF001
        publisher._candidate_page_rules["fields"]["declarations"].update(  # noqa: SLF001
            personal_opinion_label="模拟观点", ai_label="模拟AI标识"
        )
        await page.locator(".declarations label").nth(0).evaluate(
            "el => el.firstChild.textContent = '模拟观点'"
        )
        await page.locator(".declarations label").nth(1).evaluate(
            "el => el.firstChild.textContent = '模拟AI标识'"
        )
        await publisher._select_personal_opinion_declaration(page, None)  # noqa: SLF001
        assert await page.get_by_label("模拟观点", exact=True).is_checked()
        await publisher._select_personal_opinion_declaration(page, None)  # noqa: SLF001
        assert await page.get_by_label("模拟观点", exact=True).is_checked()

        await publisher._declare_ai(page, PublishOpts(declare_ai_generated=True), None)  # noqa: SLF001
        assert await page.get_by_label("模拟AI标识", exact=True).is_checked()


@pytest.mark.asyncio
async def test_candidate_ai_declaration_failure_stops_before_submit() -> None:
    async with _page() as page:
        publisher = ToutiaoPublisher()
        publisher._candidate_page_rules = _rules()  # noqa: SLF001
        await page.locator(".declarations").evaluate(
            "el => el.insertAdjacentHTML('beforeend', "
            "'<label>引用AI<input type=checkbox></label>')"
        )
        final_submit = AsyncMock()
        publisher._click_publish_and_extract = final_submit  # noqa: SLF001
        with pytest.raises(PlatformDownError):
            await publisher._declare_ai(page, PublishOpts(declare_ai_generated=True), None)  # noqa: SLF001
        final_submit.assert_not_awaited()
        assert await page.get_by_label("引用AI", exact=True).count() == 2


@pytest.mark.asyncio
async def test_candidate_personal_declaration_readback_failure_stops() -> None:
    async with _page() as page:
        publisher = ToutiaoPublisher()
        publisher._candidate_page_rules = _rules()  # noqa: SLF001
        await page.get_by_label("个人观点，仅供参考", exact=True).evaluate(
            "el => el.disabled = true"
        )
        with pytest.raises(PlatformDownError):
            await publisher._select_personal_opinion_declaration(page, None)  # noqa: SLF001
        assert not await page.get_by_label("个人观点，仅供参考", exact=True).is_checked()


def test_online_path_keeps_existing_rule_constants() -> None:
    publisher = ToutiaoPublisher()
    assert publisher._candidate_page_rules is None  # noqa: SLF001
    assert publisher._candidate_image_svg_prefix() == toutiao_mod._IMAGE_BTN_SVG_PATH_PREFIX  # noqa: SLF001
    assert publisher._candidate_cover_label("none") == "无封面"  # noqa: SLF001
    assert publisher._candidate_cover_label("single") == "单图"  # noqa: SLF001


@pytest.mark.asyncio
async def test_candidate_required_ai_readback_failure_stops() -> None:
    async with _page() as page:
        publisher = ToutiaoPublisher()
        publisher._candidate_page_rules = _rules()  # noqa: SLF001
        await page.get_by_label("引用AI", exact=True).evaluate(
            "el => el.disabled = true"
        )
        with pytest.raises(PlatformDownError):
            await publisher._declare_ai(  # noqa: SLF001
                page, PublishOpts(declare_ai_generated=True), None
            )
        assert not await page.get_by_label("引用AI", exact=True).is_checked()


@pytest.mark.asyncio
async def test_candidate_cover_readback_failure_stops() -> None:
    async with _page() as page:
        publisher = ToutiaoPublisher()
        publisher._candidate_page_rules = _rules()  # noqa: SLF001
        await page.get_by_label("无封面", exact=True).evaluate(
            "el => el.disabled = true"
        )
        with pytest.raises(PlatformDownError):
            await publisher._select_cover_radio(page, "无封面", 0.5)  # noqa: SLF001
        assert not await page.get_by_label("无封面", exact=True).is_checked()
