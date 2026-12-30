"""The candidate pre-submit form check receives versioned page labels."""

from __future__ import annotations

from copy import deepcopy
from unittest.mock import AsyncMock

import pytest

from app.publishers import toutiao as module
from app.publishers.page_rules import load_toutiao_page_rules
from app.publishers.toutiao import ToutiaoPublisher


def _candidate_form_html(cover_markup: str) -> str:
    return f"""<!doctype html><html><body>
      <textarea placeholder="请输入文章标题">示例标题</textarea>
      <div class="ProseMirror" data-geo-toutiao-body="1"
           contenteditable="true">示例正文</div>
      {cover_markup}
      <label>个人观点，仅供参考<input type="checkbox" checked></label>
      <button>预览并发布</button>
    </body></html>"""


def _candidate_publisher() -> ToutiaoPublisher:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = deepcopy(load_toutiao_page_rules())  # noqa: SLF001
    publisher._final_expected_title = "示例标题"  # noqa: SLF001
    return publisher


@pytest.mark.asyncio
async def test_pre_submit_form_uses_candidate_cover_and_declaration_labels(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    rules = deepcopy(load_toutiao_page_rules())
    rules["rules_version"] = "2026-11-23.2"
    rules["fields"]["cover"]["group_locator"] = ".candidate-cover-group"
    rules["fields"]["cover"]["visible_labels"][2] = "不展示封面"
    rules["fields"]["declarations"]["personal_opinion_label"] = "个人观点声明"
    publisher._candidate_page_rules = rules
    publisher._final_expected_title = "示例标题"
    publisher._dismiss_desktop_notice = AsyncMock()
    observed = []

    async def fake_eval(_page, js, arg=None, *, default=None):
        if "strictCandidate" in js:
            observed.append(arg)
            return "ok"
        return "clear"

    monkeypatch.setattr(module, "_eval", fake_eval)
    await publisher._validate_pre_submit(object())
    assert observed == [{
        "declarationText": "个人观点声明",
        "noCoverText": "不展示封面",
        "publishText": "预览并发布",
        "coverGroupSelector": ".candidate-cover-group",
        "coverVisibleLabels": ["单图", "三图", "不展示封面"],
        "strictCandidate": True,
        "optionalDeclarations": False,
        "expectedTitle": "示例标题",
        "titleSelector": "textarea[placeholder*='标题']:visible",
    }]

@pytest.mark.asyncio
async def test_candidate_form_checks_renamed_labels_and_duplicate_cover() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    from app.errors import PlatformDownError

    html = """<!doctype html><html><body>
      <textarea placeholder="请输入文章标题">示例标题</textarea>
      <div class="ProseMirror" data-geo-toutiao-body="1" contenteditable="true">示例正文</div>
      <div class="candidate-cover-group">
        <label>单张封面<input type="radio" name="cover"></label>
        <label>三张封面<input type="radio" name="cover"></label>
        <label>不展示封面<input type="radio" name="cover" checked></label>
      </div>
      <label>个人观点声明<input type="checkbox" checked></label>
      <button>预览并发布</button>
    </body></html>"""
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page(viewport={"width": 1280, "height": 1000})
            await page.set_content(html)
            publisher = ToutiaoPublisher()
            rules = deepcopy(load_toutiao_page_rules())
            rules["rules_version"] = "2026-11-23.2"
            rules["fields"]["cover"]["group_locator"] = ".candidate-cover-group"
            rules["fields"]["cover"]["visible_labels"] = [
                "单张封面", "三张封面", "不展示封面",
            ]
            rules["fields"]["declarations"]["personal_opinion_label"] = "个人观点声明"
            publisher._candidate_page_rules = rules
            publisher._final_expected_title = "示例标题"
            await publisher._validate_pre_submit(page)
            await page.locator('textarea[placeholder*="标题"]').fill("错误标题")
            with pytest.raises(PlatformDownError, match="标题未正确写入"):
                await publisher._validate_pre_submit(page)
            await page.locator('textarea[placeholder*="标题"]').fill("示例标题")
            await page.locator('textarea[placeholder*="标题"]').first.evaluate(
                "el => el.insertAdjacentHTML('beforebegin', "
                "'<textarea placeholder=\"请输入文章标题\" style=\"display:none\">示例标题</textarea>')"
            )
            await page.locator('textarea[placeholder*="标题"]:visible').fill("错误标题")
            with pytest.raises(PlatformDownError, match="标题未正确写入"):
                await publisher._validate_pre_submit(page)
            await page.locator('textarea[placeholder*="标题"]:visible').fill("示例标题")
            await page.locator(".candidate-cover-group").evaluate(
                "el => el.insertAdjacentHTML('beforeend', "
                "'<label>不展示封面<input type=\"radio\" name=\"cover\"></label>')"
            )
            with pytest.raises(PlatformDownError):
                await publisher._validate_pre_submit(page)
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_cover_waits_for_delayed_primary_group() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content("<main id='editor'></main>")
            await page.evaluate("""() => setTimeout(() => {
                document.querySelector('#editor').insertAdjacentHTML('beforeend', `
                  <div class="article-cover-radio-group">
                    <label>单图<input type="radio" name="cover"></label>
                    <label>三图<input type="radio" name="cover"></label>
                    <label>无封面<input type="radio" name="cover"></label>
                  </div>`);
            }, 100)""")
            publisher = _candidate_publisher()

            assert await publisher._select_cover_radio(page, "无封面", 1.0)  # noqa: SLF001
            assert await page.get_by_label("无封面", exact=True).is_checked()
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("group_attributes", [
    'class="byte-radio-group"',
    'role="radiogroup"',
])
async def test_candidate_cover_strict_fallback_selects_and_validates(
    group_attributes: str,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    cover = f"""
      <div {group_attributes}>
        <label>单图<input type="radio" name="cover"></label>
        <label>三图<input type="radio" name="cover"></label>
        <label>无封面<input type="radio" name="cover"></label>
      </div>"""
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page(viewport={"width": 1280, "height": 1000})
            await page.set_content(_candidate_form_html(cover))
            publisher = _candidate_publisher()

            assert await publisher._select_cover_radio(page, "无封面", 1.0)  # noqa: SLF001
            await publisher._validate_pre_submit(page)  # noqa: SLF001
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_cover_multiple_strict_fallbacks_fail_closed() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    from app.errors import PlatformDownError

    group = """<div class="byte-radio-group" role="radiogroup">
      <label>单图<input type="radio" name="cover"></label>
      <label>三图<input type="radio" name="cover"></label>
      <label>无封面<input type="radio" name="cover" checked></label>
    </div>"""
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page(viewport={"width": 1280, "height": 1000})
            await page.set_content(_candidate_form_html(group + group))
            publisher = _candidate_publisher()

            with pytest.raises(PlatformDownError):
                await publisher._select_cover_radio(page, "无封面", 0.2)  # noqa: SLF001
            assert publisher._cover_radio_failure_category == "group_multiple"  # noqa: SLF001
            with pytest.raises(PlatformDownError, match="封面未设置"):
                await publisher._validate_pre_submit(page)  # noqa: SLF001
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_form_rejects_multiple_primary_cover_groups() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    from app.errors import PlatformDownError

    group = """<div class="article-cover-radio-group">
      <label>单图<input type="radio" name="cover"></label>
      <label>三图<input type="radio" name="cover"></label>
      <label>无封面<input type="radio" name="cover" checked></label>
    </div>"""
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page(viewport={"width": 1280, "height": 1000})
            await page.set_content(_candidate_form_html(group + group))
            publisher = _candidate_publisher()

            with pytest.raises(PlatformDownError, match="封面未设置"):
                await publisher._validate_pre_submit(page)  # noqa: SLF001
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("cover", [
    """<div class="byte-radio-group" role="radiogroup">
      <label>单图<input type="radio" name="cover"></label>
      <label>三图<input type="radio" name="cover"></label>
    </div>""",
    """<div class="byte-radio-group" role="radiogroup">
      <label>立即发布<input type="radio" name="schedule"></label>
      <label>定时发布<input type="radio" name="schedule"></label>
    </div>""",
])
async def test_candidate_cover_incomplete_or_unrelated_fallback_fails_closed(
    cover: str,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    from app.errors import PlatformDownError

    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page(viewport={"width": 1280, "height": 1000})
            await page.set_content(_candidate_form_html(cover))
            publisher = _candidate_publisher()

            with pytest.raises(PlatformDownError):
                await publisher._select_cover_radio(page, "无封面", 0.2)  # noqa: SLF001
            assert publisher._cover_radio_failure_category == "group_missing"  # noqa: SLF001
            with pytest.raises(PlatformDownError, match="封面未设置"):
                await publisher._validate_pre_submit(page)  # noqa: SLF001
        finally:
            await browser.close()

@pytest.mark.asyncio
async def test_candidate_cover_rejects_substring_label_before_click() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    from app.errors import PlatformDownError

    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<div class="article-cover-radio-group">'
                '<label>无封面推荐<input type="radio" name="cover"></label>'
                '</div>'
            )
            publisher = ToutiaoPublisher()
            publisher._candidate_page_rules = load_toutiao_page_rules()
            with pytest.raises(PlatformDownError, match="不精确"):
                await publisher._select_cover_radio(page, "无封面", 0.2)
            assert not await page.locator('input[type="radio"]').is_checked()
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_cover_accepts_framework_selected_label_without_native_checked() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<div class="article-cover-radio-group">'
                '<label class="byte-radio" '
                'onclick="event.preventDefault();this.classList.add(\'byte-radio-checked\')">'
                '无封面<input type="radio" name="cover"></label>'
                '</div>'
            )
            publisher = ToutiaoPublisher()
            publisher._candidate_page_rules = load_toutiao_page_rules()  # noqa: SLF001

            assert await publisher._select_cover_radio(page, "无封面", 0.5)  # noqa: SLF001
            assert not await page.locator('input[type="radio"]').is_checked()
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_candidate_title_write_ignores_hidden_old_textarea() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<textarea placeholder="请输入标题" style="display:none">旧稿标题</textarea>'
                '<textarea placeholder="请输入标题"></textarea>'
            )
            publisher = ToutiaoPublisher()
            publisher._candidate_page_rules = load_toutiao_page_rules()
            await publisher._fill_title(page, "新稿标题")
            values = await page.locator('textarea[placeholder*="标题"]').evaluate_all(
                "nodes => nodes.map(node => node.value)"
            )
            assert values == ["旧稿标题", "新稿标题"]
        finally:
            await browser.close()
