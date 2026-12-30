"""The Baijiahao page probe returns bounded evidence without copying content."""

from __future__ import annotations

from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.publishers.baijiahao_page_probe import probe_baijiahao_fe_page


@pytest.mark.asyncio
async def test_probe_reads_current_fe_fields_without_returning_text() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            async def fixture(route) -> None:
                await route.fulfill(status=200, headers={"content-type": "text/html; charset=utf-8"}, body=(
                    '<textarea id="inputTextArea">AI 助手输入框</textarea>'
                    '<div data-testid="news-title-input"><div contenteditable="true">样例标题</div></div>'
                    '<iframe id="ueditor_0" srcdoc="&lt;body class=&quot;view&quot; '
                    'contenteditable=&quot;true&quot;&gt;&lt;p&gt;完整正文&lt;/p&gt;'
                    '&lt;p&gt;&lt;br&gt;&lt;/p&gt;&lt;/body&gt;"></iframe>'
                    '<div id="bjhNewsCover"><img src="data:image/gif;base64,R0lGODlhAQABAAD/ACwAAAAAAQABAAACADs=" /></div>'
                    '<button>存草稿</button><button data-testid="publish-btn">发布</button>'
                ))

            await page.route("**/*", fixture)
            await page.goto("https://example.test/builder/rc/edit?type=news")
            result = await probe_baijiahao_fe_page(
                page, expected_title="样例标题", expected_body="完整正文"
            )
            assert result["route"] == "editor"
            assert result["title_count"] == result["body_count"] == 1
            assert result["title_match"] == result["body_match"] == "match"
            body = page.frame_locator("iframe#ueditor_0").locator(
                "body.view[contenteditable='true']"
            )
            assert await body.evaluate("el => el.innerText !== el.textContent")
            assert result["publish_count"] == result["publish_actionable_count"] == 1
            assert result["legacy_frame_count"] == 1
            assert "样例标题" not in str(result)
            assert "完整正文" not in str(result)
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_probe_marks_ambiguous_controls_without_choosing_first() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<textarea id="inputTextArea">AI 助手输入框</textarea>'
                '<div data-testid="news-title-input"><div contenteditable="true">标题</div></div>'
                '<iframe id="ueditor_0" srcdoc="&lt;body class=&quot;view&quot; '
                'contenteditable=&quot;true&quot;&gt;正文&lt;/body&gt;"></iframe>'
                '<button data-testid="publish-btn">发布</button>'
                '<button data-testid="publish-btn">发布</button>'
            )
            result = await probe_baijiahao_fe_page(
                page, expected_title="AI 助手输入框", expected_body="正文"
            )
            assert result["title_count"] == 1
            assert result["title_match"] == "mismatch"
            assert result["body_count"] == 1
            assert result["body_match"] == "match"
            assert result["publish_count"] == 2
            assert result["route"] == "other"
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_probe_rejects_hidden_duplicates_and_hidden_editor() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<div data-testid="news-title-input">'
                '<div contenteditable="true">标题</div>'
                '<div contenteditable="true" style="display:none">旧标题</div></div>'
                '<iframe id="ueditor_0" style="display:none" '
                'srcdoc="&lt;body class=&quot;view&quot; '
                'contenteditable=&quot;true&quot;&gt;正文&lt;/body&gt;"></iframe>'
                '<button data-testid="publish-btn">发布</button>'
                '<button data-testid="publish-btn" style="display:none">发布</button>'
            )
            result = await probe_baijiahao_fe_page(
                page, expected_title="标题", expected_body="正文"
            )
            assert result["title_count"] == 2
            assert result["title_match"] == "unconfirmed"
            assert result["body_count"] == 1
            assert result["body_match"] == "unconfirmed"
            assert result["publish_count"] == 2
            assert result["publish_actionable_count"] == 1
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_probe_exception_is_bounded_and_redacted() -> None:
    page = SimpleNamespace(evaluate=AsyncMock(side_effect=RuntimeError("private page content")))
    result = await probe_baijiahao_fe_page(page, expected_body="secret body")
    assert result["route"] == "unavailable"
    assert result["body_match"] == "unconfirmed"
    assert "private" not in str(result)
    assert "secret" not in str(result)
