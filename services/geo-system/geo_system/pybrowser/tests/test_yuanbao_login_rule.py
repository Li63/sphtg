"""Yuanbao's navigation evidence preserves explicit guest classification."""

import pytest

from app.prober import detect_logged_in_by_rule
from app.prober.login_detector import has_explicit_logged_out_evidence
from app.prober.rule import parse_rule

try:
    from playwright import async_api as playwright
except ImportError:
    playwright = None


def _yuanbao_login_rule():
    return parse_rule(
        {
            "platform_code": "tencent_yuanbao",
            "login_check": {
                "all_of": [
                    {"kind": "no_text", "texts": ["未登录"]},
                    {"kind": "no_text", "texts": ["登录", "登入"]},
                    {"kind": "has_nav_text", "texts": ["新建对话", "新对话"]},
                ]
            },
        }
    )


def test_yuanbao_login_rule_keeps_negative_dsl_evidence():
    rule = _yuanbao_login_rule()
    assert [item.kind for item in rule.login_check.all_of] == [
        "no_text",
        "no_text",
        "has_nav_text",
    ]


@pytest.mark.asyncio
async def test_yuanbao_nav_text_and_guest_evidence_in_python_browser():
    if playwright is None:
        pytest.skip("Playwright is not installed")

    rule = _yuanbao_login_rule()
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True, args=["--no-sandbox"])
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium is not installed")
            raise
        try:
            page = await browser.new_page(viewport={"width": 1280, "height": 900})
            nav = '<div style="position:absolute;left:24px;top:44px;width:180px;height:40px"><span>新建对话</span></div>'
            await page.set_content(nav)
            assert await detect_logged_in_by_rule(page, rule)
            assert not await has_explicit_logged_out_evidence(page, rule)

            guest = '<button style="position:absolute;left:24px;bottom:20px;width:120px;height:32px">未登录</button>'
            await page.set_content(nav + guest)
            assert not await detect_logged_in_by_rule(page, rule)
            assert await has_explicit_logged_out_evidence(page, rule)

            guest_div = '<div style="position:absolute;left:24px;bottom:20px;width:120px;height:32px">未登录</div>'
            await page.set_content(nav + guest_div)
            assert not await detect_logged_in_by_rule(page, rule)
            assert not await has_explicit_logged_out_evidence(page, rule)

            history = '<div data-message-id="old" style="position:absolute;left:24px;top:44px;width:180px;height:40px"><span>新建对话</span></div>'
            await page.set_content(history)
            assert not await detect_logged_in_by_rule(page, rule)
        finally:
            await browser.close()
