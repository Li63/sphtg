"""Candidate page rules are inert data until a unique local pre-submit probe passes."""

from __future__ import annotations

from copy import deepcopy
import json
from pathlib import Path

import pytest

from app.publishers.page_rules import load_toutiao_page_rules

_RULES = Path(__file__).parents[1] / "app" / "publishers" / "platform_rules" / "toutiao.json"
_FIXTURE = Path(__file__).parent / "fixtures" / "toutiao_editor_candidate.html"


def _rules() -> dict:
    return json.loads(_RULES.read_text(encoding="utf-8"))


def test_toutiao_rule_file_has_bounded_candidate_contract() -> None:
    rules = _rules()
    assert rules["schema_version"] == 1
    assert rules["platform"] == "toutiao"
    assert rules["rules_version"] == "2026-12-06.1"
    assert rules["post_submit_observation"] == {
        "timeout_seconds": 150,
        "evidence": "loaded_destination_after_final_click",
    }
    assert rules["status"] == "candidate"
    assert rules["routes"] == {"editor_path": "/profile_v4/graphic/publish"}
    assert rules["identity"]["readback"] == "unique_official_subject_hash_durable_prewrite"
    assert rules["fields"]["title"]["count"] == 1
    assert rules["fields"]["title"]["readback"] == "exact_value"
    assert rules["fields"]["body"]["count"] == 1
    assert rules["fields"]["body"]["readback"] == "ordered_text_images_nonheading_table_cell_kind"
    assert rules["fields"]["body"]["quote_wrapper_policy"] == "single_direct_paragraph_strict"
    assert rules["fields"]["title"]["locator_evidence"] == "current_editor_dom"
    assert rules["fields"]["body"]["locator_evidence"] == "current_editor_dom"
    assert rules["submit_boundary"]["kind"] == "potential_final_submit"
    assert rules["submit_boundary"]["role"] == "button"
    assert rules["submit_boundary"]["name_match"] == "exact"
    assert rules["submit_boundary"]["coordinate_allowed"] is False
    assert rules["confirmation_boundary"]["context_css"] == ".publish-footer.inline-editor"
    assert rules["confirmation_boundary"]["confirm_labels"] == ["确认发布", "立即发布"]
    assert rules["confirmation_boundary"]["unverified_generic_ok"] == "disallowed"

    serialized = json.dumps(rules, ensure_ascii=False).lower()
    for forbidden in (
        "http://", "https://", "cookie", "password", "credential",
        "javascript:", "<script", "article_content", "content_html",
    ):
        assert forbidden not in serialized


@pytest.mark.asyncio
async def test_toutiao_candidate_selectors_are_unique_only_in_blank_fixture() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(_FIXTURE.read_text(encoding="utf-8"))
            rules = _rules()
            title = rules["fields"]["title"]["locator"]
            body = rules["fields"]["body"]["locator"]
            assert await page.locator(title).count() == 1
            assert await page.locator(body).count() == 1
            boundary = rules["submit_boundary"]
            assert await page.get_by_role(
                boundary["role"], name=boundary["label"], exact=True,
            ).count() == boundary["count"]
            assert await page.locator(".syl-toolbar-button").count() == 1
            for label in rules["fields"]["cover"]["visible_labels"]:
                assert await page.get_by_text(label, exact=True).count() == 1
            for label in (
                rules["fields"]["declarations"]["personal_opinion_label"],
                rules["fields"]["declarations"]["ai_label"],
            ):
                assert await page.get_by_text(label, exact=True).count() == 1

            # A platform re-render can leave an old visible editor mounted.
            # The candidate must then fail its exact-one precondition.
            await page.locator(".editor").evaluate(
                "el => el.insertAdjacentHTML('beforeend', "
                "'<textarea placeholder=\"请输入文章标题\"></textarea>' + "
                "'<div class=\"ProseMirror\" contenteditable=\"true\"></div>')"
            )
            assert await page.locator(title).count() == 2
            assert await page.locator(body).count() == 2
        finally:
            await browser.close()


@pytest.mark.parametrize(
    "mutate",
    [
        lambda rules: rules.update(platform="other"),
        lambda rules: rules.update(status="verified"),
        lambda rules: rules.update(unexpected="ignored"),
        lambda rules: rules["fields"]["title"].update(count=2),
        lambda rules: rules["fields"]["title"].update(unsafe_step="click"),
        lambda rules: rules["fields"]["body"].update(locator="javascript:alert(1)"),
        lambda rules: rules["fields"]["body"].update(quote_wrapper_policy="ignore_all_quote_paragraphs"),
        lambda rules: rules["identity"].update(
            account_link_css="a[href*='https://example.invalid/secret']"
        ),
        lambda rules: rules["fields"]["image_toolbar"].update(
            svg_path_prefix='x"] button:has-text("发布")'
        ),
        lambda rules: rules["fields"]["image_toolbar"].update(
            file_input_locator="input[type='file'][accept*='image']"
        ),
        lambda rules: rules["fields"]["cover"].update(
            file_input_locator=".byte-modal:visible input[type='file'][accept*='image']"
        ),
        lambda rules: rules["submit_boundary"].update(coordinate_allowed=True),
        lambda rules: rules["submit_boundary"].update(role="link"),
        lambda rules: rules["submit_boundary"].update(name_match="contains"),
        lambda rules: rules["submit_boundary"].update(x=700, y=900),
    ],
)
def test_toutiao_rule_loader_rejects_unapproved_or_ambiguous_data(
    tmp_path: Path, mutate,
) -> None:
    rules = deepcopy(_rules())
    mutate(rules)
    candidate = tmp_path / "bad.json"
    candidate.write_text(json.dumps(rules, ensure_ascii=False), encoding="utf-8")
    with pytest.raises(ValueError):
        load_toutiao_page_rules(path=candidate)


def test_stable_cover_rule_is_versioned_and_fail_closed(tmp_path: Path) -> None:
    rules = load_toutiao_page_rules(version="2026-12-06.2")
    assert rules["fields"]["cover"]["readback_stability"] == {
        "timeout_seconds": 15,
        "required_consecutive_matches": 2,
        "on_unstable": "stop_before_submit",
    }
    assert "readback_stability" not in load_toutiao_page_rules()["fields"]["cover"]
    rules["fields"]["cover"]["readback_stability"]["on_unstable"] = "continue"
    path = tmp_path / "unsafe.json"
    path.write_text(json.dumps(rules, ensure_ascii=False), encoding="utf-8")
    with pytest.raises(ValueError):
        load_toutiao_page_rules(path=path)


def test_toutiao_rule_loader_uses_frozen_package_path(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch,
) -> None:
    destination = tmp_path / "app" / "publishers" / "platform_rules"
    destination.mkdir(parents=True)
    (destination / "toutiao.json").write_text(
        _RULES.read_text(encoding="utf-8"), encoding="utf-8"
    )
    intermediate = _RULES.with_name("toutiao-2026-12-05.1.json")
    (destination / intermediate.name).write_text(
        intermediate.read_text(encoding="utf-8"), encoding="utf-8"
    )
    prior = _RULES.with_name("toutiao-2026-12-05.2.json")
    (destination / prior.name).write_text(
        prior.read_text(encoding="utf-8"), encoding="utf-8"
    )
    last = _RULES.with_name("toutiao-2026-12-05.3.json")
    (destination / last.name).write_text(
        last.read_text(encoding="utf-8"), encoding="utf-8"
    )
    four = _RULES.with_name("toutiao-2026-12-05.4.json")
    (destination / four.name).write_text(
        four.read_text(encoding="utf-8"), encoding="utf-8"
    )
    five = _RULES.with_name("toutiao-2026-12-05.5.json")
    (destination / five.name).write_text(
        five.read_text(encoding="utf-8"), encoding="utf-8"
    )
    monkeypatch.setattr("app.publishers.page_rules.sys._MEIPASS", str(tmp_path), raising=False)
    assert load_toutiao_page_rules()["rules_version"] == "2026-12-06.1"
    assert "quote_wrapper_policy" not in load_toutiao_page_rules(version="2026-12-05.5")["fields"]["body"]
    assert "post_submit_observation" not in load_toutiao_page_rules(version="2026-12-05.3")
    assert load_toutiao_page_rules(version="2026-12-05.2")["fields"]["body"]["readback"] == "ordered_text_images_nonheading_table_cell_kind"
    assert load_toutiao_page_rules(version="2026-12-05.1")["fields"]["body"]["readback"] == "ordered_text_images_nonheading_format"


def test_previous_toutiao_attempt_keeps_pinned_rule_version() -> None:
    rules = load_toutiao_page_rules(version="2026-11-27.2")
    assert rules["rules_version"] == "2026-11-27.2"
    assert rules["fields"]["body"]["readback"] == "ordered_text_and_images"


@pytest.mark.asyncio
async def test_toutiao_candidate_rejects_rehydrated_draft_before_any_write() -> None:
    """The local path skips draft clearing, so pre-existing content must stop it."""
    from unittest.mock import AsyncMock

    from app.errors import PlatformDownError
    from app.publishers.toutiao import ToutiaoPublisher
    from app.toutiao_subject import hash_toutiao_subject

    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            fixture = _FIXTURE.read_text(encoding="utf-8")

            async def serve(route):
                await route.fulfill(status=200, content_type="text/html", body=fixture)

            await page.route("https://mp.toutiao.com/**", serve)
            await page.goto("https://mp.toutiao.com/profile_v4/graphic/publish")
            publisher = ToutiaoPublisher()
            publisher._candidate_page_rules = _rules()  # noqa: SLF001
            publisher._expected_candidate_account = "示例账号"  # noqa: SLF001
            publisher._resolve_body_editor = AsyncMock(return_value=object())  # noqa: SLF001
            await publisher._check_candidate_editor_controls(page)  # noqa: SLF001
            publisher._expected_candidate_subject_hash = hash_toutiao_subject("123456")  # noqa: SLF001
            await page.eval_on_selector(
                "a[href*='/c/user/']",
                "a => { a.textContent = ''; const img = document.createElement('img'); "
                "img.width = 24; img.height = 24; a.append(img); }",
            )
            await publisher._check_candidate_editor_controls(page)  # noqa: SLF001
            await page.eval_on_selector(
                "a[href*='/c/user/']",
                "a => a.href = 'https://www.toutiao.com/c/user/654321/'",
            )
            with pytest.raises(PlatformDownError):
                await publisher._check_candidate_editor_controls(page)  # noqa: SLF001
            await page.eval_on_selector(
                "a[href*='/c/user/']",
                "a => a.href = 'https://www.toutiao.com/c/user/123456/'",
            )

            title = page.locator(_rules()["fields"]["title"]["locator"])
            body = page.locator(_rules()["fields"]["body"]["locator"])
            await title.fill("既有草稿标题")
            with pytest.raises(PlatformDownError):
                await publisher._check_candidate_editor_controls(page)  # noqa: SLF001
            await title.fill("")

            await body.fill("既有草稿正文")
            with pytest.raises(PlatformDownError):
                await publisher._check_candidate_editor_controls(page)  # noqa: SLF001
            await body.fill("")

            await body.evaluate("el => el.innerHTML = '<p><img src=\"data:image/png;base64,AA==\"></p>'")
            with pytest.raises(PlatformDownError):
                await publisher._check_candidate_editor_controls(page)  # noqa: SLF001
            await body.fill("")

            await page.evaluate(
                '''() => setTimeout(() => document.querySelector('textarea').value = '迟到旧稿', 600)'''
            )
            with pytest.raises(PlatformDownError):
                await publisher._check_candidate_editor_controls(page)  # noqa: SLF001
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_toutiao_editor_route_change_records_fixed_substage_before_write() -> None:
    from types import SimpleNamespace
    from app.errors import PlatformDownError
    from app.publishers import browserkit as bk
    from app.publishers.toutiao import ToutiaoPublisher

    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = load_toutiao_page_rules(version="2026-12-06.2")  # noqa: SLF001
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError):
            await publisher._check_candidate_editor_controls(  # noqa: SLF001
                SimpleNamespace(url="https://mp.toutiao.com/")
            )
        assert trace.stage == "editor_prepare"
        assert trace.failure_substage == "toutiao_editor_route_changed"
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_toutiao_prewrite_controls_splits_bounded_failure_substages() -> None:
    from unittest.mock import AsyncMock

    from app.errors import PlatformDownError
    from app.publishers import browserkit as bk
    from app.publishers.toutiao import ToutiaoPublisher
    from app.toutiao_subject import hash_toutiao_subject

    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            fixture = _FIXTURE.read_text(encoding="utf-8")

            async def serve(route):
                await route.fulfill(status=200, content_type="text/html", body=fixture)

            await page.route("https://mp.toutiao.com/**", serve)

            async def run_and_capture(publisher: ToutiaoPublisher) -> str:
                trace = bk.start_pre_submit_trace()
                try:
                    with pytest.raises(PlatformDownError):
                        await publisher._check_candidate_editor_controls(page)  # noqa: SLF001
                    return trace.failure_substage
                finally:
                    bk.clear_pre_submit_trace()

            # 1) account link missing / duplicate
            await page.goto("https://mp.toutiao.com/profile_v4/graphic/publish")
            await page.evaluate("() => document.querySelector(\"a[href*='/c/user/']\").remove()")
            pub = ToutiaoPublisher()
            pub._candidate_page_rules = load_toutiao_page_rules(version="2026-12-06.2")  # noqa: SLF001
            pub._resolve_body_editor = AsyncMock(return_value=object())  # noqa: SLF001
            assert await run_and_capture(pub) == "toutiao_prewrite_account_link"

            # 2) subject unverified (invalid href)
            await page.goto("https://mp.toutiao.com/profile_v4/graphic/publish")
            await page.eval_on_selector(
                "a[href*='/c/user/']",
                "a => a.href = 'https://evil.example/c/user/123456/'",
            )
            assert await run_and_capture(pub) == "toutiao_prewrite_subject_unverified"

            # 3) subject mismatch
            await page.goto("https://mp.toutiao.com/profile_v4/graphic/publish")
            pub._expected_candidate_subject_hash = hash_toutiao_subject("999999")  # noqa: SLF001
            assert await run_and_capture(pub) == "toutiao_prewrite_subject_mismatch"

            # 4) title control missing
            pub._expected_candidate_subject_hash = hash_toutiao_subject("123456")  # noqa: SLF001
            await page.evaluate("() => document.querySelector(\"textarea[placeholder*='标题']\").remove()")
            assert await run_and_capture(pub) == "toutiao_prewrite_title_control"

            # 5) body control missing / unresolved
            await page.goto("https://mp.toutiao.com/profile_v4/graphic/publish")
            pub._resolve_body_editor = AsyncMock(return_value=None)  # noqa: SLF001
            assert await run_and_capture(pub) == "toutiao_prewrite_body_control"

            # 6) non-empty draft title
            pub._resolve_body_editor = AsyncMock(return_value=object())  # noqa: SLF001
            await page.locator(_rules()["fields"]["title"]["locator"]).fill("旧标题")
            assert await run_and_capture(pub) == "toutiao_prewrite_draft_title"

            # 7) non-empty draft body
            await page.locator(_rules()["fields"]["title"]["locator"]).fill("")
            await page.locator(_rules()["fields"]["body"]["locator"]).fill("旧正文")
            assert await run_and_capture(pub) == "toutiao_prewrite_draft_body"
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_toutiao_title_control_disambiguates_summary_textarea() -> None:
    from unittest.mock import AsyncMock

    from app.errors import PlatformDownError
    from app.publishers import browserkit as bk
    from app.publishers.toutiao import ToutiaoPublisher
    from app.toutiao_subject import hash_toutiao_subject

    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            html = """<!doctype html><html><head><meta charset="utf-8"></head><body>
            <a href="https://www.toutiao.com/c/user/123456/">账号</a>
            <div class="editor-title autofit-textarea-wrapper">
              <textarea placeholder="请输入文章标题（2～30个字）"></textarea>
            </div>
            <div class="ProseMirror" contenteditable="true" data-geo-toutiao-body="1"></div>
            <div class="pgc-input-area-hint">
              <textarea placeholder="建议 25~40 字，好的摘要比标题更吸引读者"></textarea>
            </div>
            </body></html>"""

            async def serve(route):
                await route.fulfill(status=200, content_type="text/html", body=html)

            await page.route("https://mp.toutiao.com/**", serve)
            await page.goto("https://mp.toutiao.com/profile_v4/graphic/publish")

            pub = ToutiaoPublisher()
            pub._candidate_page_rules = load_toutiao_page_rules(version="2026-12-06.2")  # noqa: SLF001
            pub._expected_candidate_subject_hash = hash_toutiao_subject("123456")  # noqa: SLF001
            pub._resolve_body_editor = AsyncMock(return_value=object())  # noqa: SLF001

            # Prewrite check disambiguates the real title textarea from the summary textarea.
            await pub._check_candidate_editor_controls(page)  # noqa: SLF001

            # Filling title writes only into .editor-title textarea, leaving summary untouched.
            await pub._fill_title(page, "国内大板专用岩板瓷砖胶检测报告", trusted_input=False)  # noqa: SLF001
            assert await page.locator(".editor-title textarea").input_value() == "国内大板专用岩板瓷砖胶检测报告"
            assert await page.locator(".pgc-input-area-hint textarea").input_value() == ""

            # Genuine ambiguity (two visible textareas inside .editor-title) still fails safe.
            await page.evaluate("""() => {
                const ta = document.createElement('textarea');
                ta.placeholder = '请输入副标题';
                document.querySelector('.editor-title').appendChild(ta);
            }""")
            trace = bk.start_pre_submit_trace()
            try:
                with pytest.raises(PlatformDownError):
                    await pub._check_candidate_editor_controls(page)  # noqa: SLF001
                assert trace.failure_substage == "toutiao_prewrite_title_control"
            finally:
                bk.clear_pre_submit_trace()
        finally:
            await browser.close()
