import asyncio
import os
from pathlib import Path

import pytest

try:
    from playwright import async_api as playwright
except ImportError:  # read-only rule tests still run without a browser dependency
    playwright = None

from app.prober import detect_logged_in_by_rule
from app.prober import common
from app.prober.login_detector import has_explicit_logged_out_evidence
from app.prober.rule import parse_rule


def test_read_only_login_detector_is_available_without_rule_prober():
    class Page:
        async def evaluate(self, script):
            return ".account-avatar" in script

    rule = parse_rule(
        {
            "platform_code": "desktop-safe",
            "login_check": {
                "any_of": [
                    {"kind": "has_visible", "selectors": [".account-avatar"]}
                ]
            },
        }
    )

    assert asyncio.run(detect_logged_in_by_rule(Page(), rule))


def test_read_only_login_detector_fails_closed_without_a_rule():
    class Page:
        async def evaluate(self, _script):
            raise AssertionError("empty rules must not inspect the page")

    assert not asyncio.run(detect_logged_in_by_rule(Page(), parse_rule({})))


def test_hidden_login_text_does_not_block_logged_in_no_text_rule():
    class Page:
        script = ""

        async def evaluate(self, script):
            self.script = script
            # The matching text is below a visible container, but effectiveText
            # excludes the hidden descendant rather than leaking textContent.
            return "effectiveText(n)" not in script

    page = Page()
    rule = parse_rule(
        {
            "platform_code": "hidden-login-text",
            "login_check": {
                "all_of": [{"kind": "no_text", "texts": ["登录"]}]
            },
        }
    )

    assert asyncio.run(detect_logged_in_by_rule(page, rule))
    assert "effectiveVisible(n)" in page.script
    assert "effectiveText(n)" in page.script
    assert "innerText" not in page.script
    assert "textContent" not in page.script


def test_hidden_authenticated_selector_is_not_accepted():
    class Page:
        script = ""

        async def evaluate(self, script):
            self.script = script
            # Selector matches a hidden/pre-mounted authenticated shell node.
            return "effectiveVisible(list[j])" not in script

    page = Page()
    rule = parse_rule(
        {
            "platform_code": "hidden-auth-shell",
            "login_check": {
                "any_of": [
                    {"kind": "has_visible", "selectors": [".account-avatar"]}
                ]
            },
        }
    )

    assert not asyncio.run(detect_logged_in_by_rule(page, rule))
    assert "effectiveVisible(list[j])" in page.script


def test_visible_authenticated_selector_is_accepted():
    class Page:
        script = ""

        async def evaluate(self, script):
            self.script = script
            return True

    page = Page()
    rule = parse_rule(
        {
            "platform_code": "visible-auth-shell",
            "login_check": {
                "any_of": [
                    {"kind": "has_visible", "selectors": [".account-avatar"]}
                ]
            },
        }
    )

    assert asyncio.run(detect_logged_in_by_rule(page, rule))
    assert "effectiveVisible(list[j])" in page.script


def test_effective_visibility_helper_covers_css_semantics_and_ancestors():
    script = common._EFFECTIVE_VISIBILITY_HELPER_JS

    assert "checkVisibility" in script
    assert "opacityProperty:true" in script
    assert "visibilityProperty:true" in script
    assert "checkOpacity:true" in script
    assert "checkVisibilityCSS:true" in script
    assert "contentVisibilityAuto:true" in script
    assert "n=n.parentElement" in script
    assert "cs.display==='none'" in script
    assert "cs.visibility==='hidden'" in script
    assert "opacity<=0.01" in script
    assert "n.hidden" in script
    assert "aria-hidden" in script
    assert "n.hasAttribute('inert')" in script


def test_not_on_url_login_rule_uses_pathname_only():
    class Page:
        def __init__(self, url):
            self.url = url

        async def evaluate(self, script):
            assert script == "location.href"
            return self.url

    rule = parse_rule(
        {
            "platform_code": "same-url",
            "login_check": {
                "all_of": [
                    {
                        "kind": "not_on_url",
                        "url_prefix": "https://chat.example/login",
                    }
                ]
            },
        }
    )

    query_only = Page(
        "https://chat.example/app?redirect=https%3A%2F%2Fchat.example%2Flogin#/login"
    )
    real_login_path = Page("https://chat.example/login?redirect=/app")

    assert asyncio.run(detect_logged_in_by_rule(query_only, rule))
    assert not asyncio.run(has_explicit_logged_out_evidence(query_only, rule))
    assert not asyncio.run(detect_logged_in_by_rule(real_login_path, rule))
    assert asyncio.run(has_explicit_logged_out_evidence(real_login_path, rule))


_MISSING_BROWSER_ERRORS = (
    "executable doesn't exist at",
    "browser executable not found",
    "could not find browser executable",
)


async def _launch_chromium_or_skip(runtime):
    if playwright is None:
        pytest.skip("Playwright is not installed")
    launch_options = {"headless": True, "args": ["--no-sandbox"]}
    chromium_path = os.getenv("GEO_PYBROWSER_CHROMIUM_PATH", "").strip()
    if chromium_path:
        if not Path(chromium_path).is_file():
            pytest.skip(f"Chromium executable is not installed: {chromium_path}")
        launch_options["executable_path"] = chromium_path
    try:
        return await runtime.chromium.launch(**launch_options)
    except playwright.Error as exc:
        if any(marker in str(exc).lower() for marker in _MISSING_BROWSER_ERRORS):
            pytest.skip("Playwright is installed but its Chromium executable is missing")
        raise


async def test_login_detector_uses_effective_visibility_in_real_chromium_dom():
    if playwright is None:
        pytest.skip("Playwright is not installed")

    no_login_text_and_auth = parse_rule(
        {
            "platform_code": "effective-dom-login",
            "login_check": {
                "all_of": [
                    {"kind": "no_text", "texts": ["登录"]},
                    {"kind": "has_visible", "selectors": [".account-avatar"]},
                ]
            },
        }
    )
    auth_only = parse_rule(
        {
            "platform_code": "effective-dom-auth",
            "login_check": {
                "any_of": [
                    {"kind": "has_visible", "selectors": [".account-avatar"]}
                ]
            },
        }
    )
    invalid_then_valid = parse_rule(
        {
            "platform_code": "invalid-selector-isolated",
            "login_check": {
                "any_of": [
                    {
                        "kind": "has_visible",
                        "selectors": ["[broken", ".account-avatar"],
                    }
                ]
            },
        }
    )

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})

            # A visible button containing only invisible login text must not leak
            # that descendant through a textContent fallback.
            await page.set_content(
                """
                <button style="width:120px;height:40px">
                  <span style="opacity:0">登录</span>
                  <span hidden>登录</span>
                </button>
                <div class="account-avatar" style="width:24px;height:24px">A</div>
                """
            )
            assert await detect_logged_in_by_rule(page, no_login_text_and_auth)

            # Ordinary page/history copy is not explicit guest/login UI evidence.
            await page.set_content(
                """
                <span>登录</span>
                <div class="account-avatar" style="width:24px;height:24px">A</div>
                """
            )
            assert await detect_logged_in_by_rule(page, no_login_text_and_auth)
            assert not await has_explicit_logged_out_evidence(
                page, no_login_text_and_auth
            )

            await page.set_content(
                """
                <button style="width:120px;height:40px">登录</button>
                <div class="account-avatar" style="width:24px;height:24px">A</div>
                """
            )
            assert not await detect_logged_in_by_rule(page, no_login_text_and_auth)
            assert await has_explicit_logged_out_evidence(
                page, no_login_text_and_auth
            )

            await page.set_content(
                '<div class="account-avatar" style="display:none;width:24px;height:24px">A</div>'
            )
            assert not await detect_logged_in_by_rule(page, auth_only)

            await page.set_content(
                """
                <section inert>
                  <div class="account-avatar" style="width:24px;height:24px">A</div>
                </section>
                """
            )
            assert not await detect_logged_in_by_rule(page, auth_only)

            await page.set_content(
                """
                <section aria-hidden="true">
                  <div class="account-avatar" style="width:24px;height:24px">A</div>
                </section>
                """
            )
            assert not await detect_logged_in_by_rule(page, auth_only)

            await page.set_content(
                '<div class="account-avatar" style="width:24px;height:24px">A</div>'
            )
            assert await detect_logged_in_by_rule(page, auth_only)
            assert await detect_logged_in_by_rule(page, invalid_then_valid)
        finally:
            await browser.close()


async def test_login_dsl_combines_all_of_and_any_of_like_go_contract():
    if playwright is None:
        pytest.skip("Playwright is not installed")
    rule = parse_rule(
        {
            "platform_code": "combined-login-dsl",
            "login_check": {
                "all_of": [
                    {"kind": "has_visible", "selectors": [".shell"]}
                ],
                "any_of": [
                    {"kind": "has_visible", "selectors": [".avatar"]},
                    {"kind": "has_text", "texts": ["个人中心"]},
                ],
            },
        }
    )
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})
            await page.set_content(
                '<main class="shell" style="width:200px;height:100px"></main>'
                '<button class="avatar">A</button>'
            )
            assert await detect_logged_in_by_rule(page, rule)

            await page.set_content(
                '<main class="shell" style="width:200px;height:100px"></main>'
            )
            assert not await detect_logged_in_by_rule(page, rule)

            await page.set_content('<button class="avatar">A</button>')
            assert not await detect_logged_in_by_rule(page, rule)
        finally:
            await browser.close()


async def test_any_of_alternative_prevents_false_logged_out_classification():
    if playwright is None:
        pytest.skip("Playwright is not installed")
    rule = parse_rule(
        {
            "platform_code": "alternative-login-evidence",
            "login_check": {
                "any_of": [
                    {"kind": "no_text", "texts": ["登录"]},
                    {"kind": "has_visible", "selectors": [".avatar"]},
                ]
            },
        }
    )
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})
            await page.set_content(
                '<button style="width:100px;height:36px">登录</button>'
                '<div class="avatar" style="width:24px;height:24px">A</div>'
            )
            assert await detect_logged_in_by_rule(page, rule)
            assert not await has_explicit_logged_out_evidence(page, rule)

            await page.set_content(
                '<button style="width:100px;height:36px">登录</button>'
            )
            assert not await detect_logged_in_by_rule(page, rule)
            assert await has_explicit_logged_out_evidence(page, rule)
        finally:
            await browser.close()


async def test_login_text_requires_actionable_uncovered_control():
    if playwright is None:
        pytest.skip("Playwright is not installed")
    rule = parse_rule(
        {
            "platform_code": "strict-login-control",
            "login_check": {
                "all_of": [
                    {"kind": "no_text", "texts": ["登录"]},
                    {"kind": "has_visible", "selectors": [".avatar"]},
                ]
            },
        }
    )
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})
            blocked_controls = (
                '<button disabled style="width:100px;height:36px">登录</button>',
                '<button aria-disabled="true" style="width:100px;height:36px">登录</button>',
                '<button style="pointer-events:none;width:100px;height:36px">登录</button>',
                '<section inert><button style="width:100px;height:36px">登录</button></section>',
                (
                    '<button style="position:absolute;left:20px;top:20px;width:100px;height:36px">登录</button>'
                    '<div style="position:absolute;z-index:2;left:0;top:0;width:180px;height:100px;background:white"></div>'
                ),
            )
            for control in blocked_controls:
                await page.set_content(
                    control
                    + '<div class="avatar" style="position:absolute;left:220px;top:20px;width:24px;height:24px">A</div>'
                )
                assert await detect_logged_in_by_rule(page, rule)
                assert not await has_explicit_logged_out_evidence(page, rule)

            await page.set_content(
                '<button style="width:100px;height:36px">登录</button>'
                '<div class="avatar" style="width:24px;height:24px">A</div>'
            )
            assert not await detect_logged_in_by_rule(page, rule)
            assert await has_explicit_logged_out_evidence(page, rule)
        finally:
            await browser.close()


async def test_metric_login_waits_for_uncovered_composer_and_modal_to_clear(
    monkeypatch,
):
    if playwright is None:
        pytest.skip("Playwright is not installed")
    from app import login_service as login_service_module
    from app.login_service import LoginOpenParams, LoginSession, _run_metric_login

    monkeypatch.setattr(login_service_module, "_METRIC_LOGIN_SETTLE_S", 0.0)
    monkeypatch.setattr(
        login_service_module, "_METRIC_LOGIN_SAMPLE_INTERVAL_S", 0.03
    )
    rule = parse_rule(
        {
            "platform_code": "modal-gated-login",
            "input_selectors": ["#composer"],
            "qrcode_selectors": [".login-qr"],
            "login_check": {
                "all_of": [
                    {"kind": "no_text", "texts": ["登录"]},
                    {"kind": "has_visible", "selectors": [".avatar"]},
                ]
            },
        }
    )
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})
            await page.set_content(
                """
                <div class="avatar" style="width:24px;height:24px">A</div>
                <div id="composer" contenteditable="true"
                     style="position:absolute;left:40px;top:100px;width:400px;height:80px"></div>
                <div id="login-modal" role="dialog" aria-modal="true"
                     style="position:fixed;inset:0;z-index:5;pointer-events:none;background:rgba(0,0,0,.2)">
                  <div style="width:160px;height:160px">登录流程</div>
                </div>
                """
            )
            session = LoginSession(
                session_id="modal-gated-login",
                req=LoginOpenParams(
                    platform_code="modal-gated-login",
                    login_url="https://example.com/",
                ),
                account_id=-1,
                page=page,
                rule=rule,
            )
            worker = asyncio.create_task(_run_metric_login(session))

            await asyncio.sleep(0.11)
            assert not session.probe_done
            assert session.login_detection_streak == 0

            await page.locator("#login-modal").evaluate(
                """el => {
                  el.outerHTML = '<div class="login-qr" style="position:absolute;left:600px;top:20px;width:160px;height:160px">QR</div>';
                }"""
            )
            await asyncio.sleep(0.08)
            assert not session.probe_done
            assert session.login_detection_streak == 0

            await page.locator(".login-qr").evaluate("el => el.remove()")
            await asyncio.wait_for(worker, timeout=1)
            assert session.probe_done
            assert session.login_detection_streak == 3
        finally:
            await browser.close()
