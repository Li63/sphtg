"""CSDN desktop clearing waits for the editor model without a second write."""

from __future__ import annotations

import asyncio
import json
from unittest.mock import AsyncMock, Mock, call

import pytest

from app.errors import FormatRepairExhaustedError
from app.publishers import csdn
from app.schemas import Article


def _page():
    body = AsyncMock()
    body.count.return_value = 1
    body.is_visible.return_value = True
    page = Mock()
    page.frame_locator.return_value.locator.return_value = body
    page.context.grant_permissions = AsyncMock()
    page.evaluate = AsyncMock(side_effect=[True, True])
    return page, body


@pytest.mark.asyncio
async def test_clear_waits_for_ckeditor_model_after_single_key_sequence(monkeypatch):
    page, body = _page()
    html = "<p><strong>真实浏览器输入</strong></p>"
    monkeypatch.setattr(csdn, "render_publish_body_html", AsyncMock(return_value=html))
    monkeypatch.setattr(csdn, "_apply_inline_style", lambda value: value)
    monkeypatch.setattr(csdn.asyncio, "sleep", AsyncMock())
    monkeypatch.setattr(
        csdn.bk, "eval_script", AsyncMock(side_effect=[
            {"state": "ok", "instances": 1, "matched": 1, "html": "<p>旧内容</p>"},
            {"state": "ok", "instances": 1, "matched": 1, "html": "<p>旧内容</p>"},
            {"state": "ok", "instances": 1, "matched": 1, "html": "<p><br></p>"},
            {"state": "ok", "instances": 1, "matched": 1, "html": html},
        ]),
    )

    publisher = csdn.CsdnPublisher()
    await publisher._fill_body_desktop(page, Article(title="联调标题", content="正文"))

    assert body.press.await_args_list == [
        call("ControlOrMeta+a"), call("Backspace"), call("ControlOrMeta+v")
    ]
    page.context.grant_permissions.assert_awaited_once_with(
        ["clipboard-write"], origin="https://mp.csdn.net"
    )
    assert publisher._body_write_result is not None
    assert publisher._body_write_result.format_preserved


@pytest.mark.asyncio
async def test_uncleared_model_stops_before_clipboard_write(monkeypatch):
    page, body = _page()
    monkeypatch.setattr(
        csdn, "render_publish_body_html", AsyncMock(return_value="<p>目标正文</p>")
    )
    monkeypatch.setattr(csdn, "_apply_inline_style", lambda value: value)
    monkeypatch.setattr(csdn.asyncio, "sleep", AsyncMock())
    monkeypatch.setattr(
        csdn.bk, "eval_script", AsyncMock(return_value={
            "state": "ok", "instances": 1, "matched": 1, "html": "<p>仍有旧内容</p>"
        }),
    )

    with pytest.raises(FormatRepairExhaustedError) as caught:
        await csdn.CsdnPublisher()._fill_body_desktop(
            page, Article(title="联调标题", content="正文")
        )

    assert caught.value.format_validation["failure_stage"] == "model_text_remaining"
    assert body.press.await_args_list == [call("ControlOrMeta+a"), call("Backspace")]
    page.context.grant_permissions.assert_not_awaited()
    page.evaluate.assert_not_awaited()


@pytest.mark.asyncio
async def test_unavailable_model_stops_before_editor_keypress(monkeypatch):
    page, body = _page()
    monkeypatch.setattr(
        csdn, "render_publish_body_html", AsyncMock(return_value="<p>目标正文</p>")
    )
    monkeypatch.setattr(csdn, "_apply_inline_style", lambda value: value)
    monkeypatch.setattr(csdn.asyncio, "sleep", AsyncMock())
    monkeypatch.setattr(
        csdn.bk, "eval_script", AsyncMock(return_value={
            "state": "unmatched", "instances": 1, "matched": 0, "html": None,
        }),
    )

    with pytest.raises(FormatRepairExhaustedError) as caught:
        await csdn.CsdnPublisher()._fill_body_desktop(
            page, Article(title="联调标题", content="正文")
        )

    assert caught.value.format_validation["failure_stage"] == "model_preflight"
    body.click.assert_not_awaited()
    body.press.assert_not_awaited()
    page.context.grant_permissions.assert_not_awaited()
    page.evaluate.assert_not_awaited()


@pytest.mark.asyncio
async def test_missing_registry_uses_real_keys_and_requires_draft_receipt(monkeypatch):
    page, body = _page()
    html = "<p><strong>浏览器真实输入并保存这篇文章的正文</strong></p>"
    monkeypatch.setattr(csdn, "render_publish_body_html", AsyncMock(return_value=html))
    monkeypatch.setattr(csdn, "_apply_inline_style", lambda value: value)
    monkeypatch.setattr(csdn.asyncio, "sleep", AsyncMock())
    monkeypatch.setattr(csdn.bk, "eval_script", AsyncMock(return_value={
        "state": "missing", "instances": 0, "matched": 0, "html": None,
    }))
    body.get_attribute.return_value = "true"
    body.inner_html.side_effect = ["<p><br></p>", html]
    page.locator.return_value.click = AsyncMock()
    response = Mock(status=200, text=AsyncMock(return_value='{"code":200}'))

    receipt_value = asyncio.get_running_loop().create_future()
    receipt_value.set_result(response)

    class Receipt:
        value = receipt_value

        async def __aenter__(self):
            return self

        async def __aexit__(self, _type, _value, _traceback):
            return False

    page.expect_response = Mock(return_value=Receipt())
    publisher = csdn.CsdnPublisher()
    await publisher._fill_body_desktop(
        page, Article(title="本次草稿标题", content="正文")
    )

    assert body.press.await_args_list == [
        call("ControlOrMeta+a"), call("Backspace"), call("ControlOrMeta+v")
    ]
    page.context.grant_permissions.assert_awaited_once()
    assert publisher._body_write_result is not None
    assert publisher._body_write_result.reason == "draft_api_accepted"
    assert publisher._body_write_result.format_preserved


@pytest.mark.asyncio
async def test_missing_registry_rejects_failed_draft_receipt(monkeypatch):
    page, body = _page()
    html = "<p>浏览器真实输入并保存这篇文章的正文内容</p>"
    monkeypatch.setattr(csdn, "render_publish_body_html", AsyncMock(return_value=html))
    monkeypatch.setattr(csdn, "_apply_inline_style", lambda value: value)
    monkeypatch.setattr(csdn.asyncio, "sleep", AsyncMock())
    monkeypatch.setattr(csdn.bk, "eval_script", AsyncMock(return_value={
        "state": "missing", "instances": 0, "matched": 0, "html": None,
    }))
    body.get_attribute.return_value = "true"
    body.inner_html.return_value = "<p><br></p>"
    page.locator.return_value.click = AsyncMock()
    response = Mock(status=200, text=AsyncMock(return_value='{"code":500}'))

    receipt_value = asyncio.get_running_loop().create_future()
    receipt_value.set_result(response)

    class Receipt:
        value = receipt_value

        async def __aenter__(self):
            return self

        async def __aexit__(self, _type, _value, _traceback):
            return False

    page.expect_response = Mock(return_value=Receipt())
    with pytest.raises(FormatRepairExhaustedError) as caught:
        await csdn.CsdnPublisher()._fill_body_desktop(
            page, Article(title="本次草稿标题", content="正文")
        )
    assert caught.value.format_validation["failure_stage"] == "draft_receipt_rejected"
    assert body.press.await_args_list == [
        call("ControlOrMeta+a"), call("Backspace"), call("ControlOrMeta+v")
    ]


@pytest.mark.parametrize(
    ("host", "status", "title", "body", "expected"),
    [
        ("bizapi.csdn.net", "draft", "目标标题", "浏览器真实输入并确认草稿保存正文内容", True),
        ("bizapi.csdn.net", "publish", "目标标题", "浏览器真实输入并确认草稿保存正文内容", False),
        ("bizapi.csdn.net", "draft", "其他标题", "浏览器真实输入并确认草稿保存正文内容", False),
        ("bizapi.csdn.net", "draft", "目标标题", "其他正文", False),
        ("example.com", "draft", "目标标题", "浏览器真实输入并确认草稿保存正文内容", False),
    ],
)
def test_draft_save_receipt_must_match_this_content(
    host, status, title, body, expected
):
    request = Mock(
        method="POST",
        url=f"https://{host}/blog-console-api/v3/mdeditor/saveArticle",
        post_data=json.dumps({
            "pubStatus": status,
            "title": title,
            "content": f"<p>{body}</p>",
        }),
    )
    anchor = csdn._draft_body_anchor("<p>浏览器真实输入并确认草稿保存正文内容</p>")
    assert csdn._is_matching_draft_save_request(request, "目标标题", anchor) is expected


@pytest.mark.asyncio
async def test_model_reader_selects_visible_iframe_over_sibling_editor():
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page()
            await page.set_content(
                '<iframe class="cke_wysiwyg_frame" '
                'srcdoc="<body class=cke_editable contenteditable=true><p>正文</p></body>"></iframe>'
            )
            await page.locator("iframe.cke_wysiwyg_frame").wait_for()
            await page.evaluate(
                """() => {
                    const frame = document.querySelector('iframe.cke_wysiwyg_frame');
                    window.CKEDITOR = {instances: {
                        summary: {
                            getData: () => '<p>摘要</p>',
                            editable: () => ({ $: document.body }),
                        },
                        article: {
                            getData: () => frame.contentDocument.body.innerHTML,
                            editable: () => ({ $: frame.contentDocument.body }),
                        },
                    }};
                }"""
            )

            result = await page.evaluate(csdn._DESKTOP_CKEDITOR_MODEL_JS)
            assert result == {
                "state": "ok", "instances": 2, "matched": 1,
                "html": "<p>正文</p>",
            }
            body = page.frame_locator("iframe.cke_wysiwyg_frame").locator(
                "body.cke_editable"
            )
            await body.click()
            await body.press("ControlOrMeta+a")
            await body.press("Backspace")
            cleared = await page.evaluate(csdn._DESKTOP_CKEDITOR_MODEL_JS)
            assert cleared["state"] == "ok"
            assert not csdn.bk.summarize_html_structure(cleared["html"]).text_length
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_model_reader_accepts_frame_local_registry():
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page()
            await page.set_content(
                '<iframe class="cke_wysiwyg_frame" '
                'srcdoc="<body class=cke_editable contenteditable=true><p>正文</p></body>"></iframe>'
            )
            await page.locator("iframe.cke_wysiwyg_frame").wait_for()
            await page.evaluate(
                """() => {
                    const frame = document.querySelector('iframe.cke_wysiwyg_frame');
                    frame.contentWindow.CKEDITOR = {instances: {
                        article: {
                            getData: () => frame.contentDocument.body.innerHTML,
                            editable: () => ({ $: frame.contentDocument.body }),
                        },
                    }};
                }"""
            )
            assert await page.evaluate(csdn._DESKTOP_CKEDITOR_MODEL_JS) == {
                "state": "ok", "instances": 1, "matched": 1,
                "html": "<p>正文</p>",
            }
        finally:
            await browser.close()
