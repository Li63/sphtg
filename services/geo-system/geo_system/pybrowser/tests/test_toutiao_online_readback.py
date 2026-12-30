"""The online editor must not submit a partly pasted long article."""

from __future__ import annotations

from unittest.mock import AsyncMock

import pytest

from app.errors import FormatRepairExhaustedError
from app.publishers import toutiao as toutiao_mod
from app.publishers.page_rules import load_toutiao_page_rules
from app.publishers.toutiao import ToutiaoPublisher
from app.schemas import Article


def test_heading_level_rewrite_keeps_every_other_body_guard() -> None:
    expected = toutiao_mod.bk.summarize_html_structure(
        "<h2>甲标题</h2><p>第一段</p><h2>乙标题</h2><p>第二段</p>"
    )
    level_rewritten = toutiao_mod.bk.summarize_html_structure(
        "<h3>甲标题</h3><p>第一段</p><h3>乙标题</h3><p>第二段</p>"
    )
    assert not toutiao_mod.bk.format_structure_preserved(expected, level_rewritten, "rich")
    assert toutiao_mod._toutiao_structure_preserved(expected, level_rewritten)

    for html in (
        "<h3>甲标题乙标题</h3><p>第一段</p><h3></h3><p>第二段</p>",
        "<h3>乙标题</h3><p>第一段</p><h3>甲标题</h3><p>第二段</p>",
        "<h3>甲标题</h3><p>第一段第二段</p><h3>乙标题</h3>",
        "<h3>甲标题</h3><p>第一段</p><h3>乙标题</h3><p>第二段<img src='x'></p>",
    ):
        actual = toutiao_mod.bk.summarize_html_structure(html)
        assert not toutiao_mod._toutiao_structure_preserved(expected, actual)


def test_reviewed_heading_scope_variation_keeps_full_text_and_other_format_strict() -> None:
    expected = toutiao_mod.bk.summarize_html_structure(
        "<h2>甲标题</h2><h2>乙标题</h2><p><strong>正文</strong></p>"
    )
    scope_changed = toutiao_mod.bk.summarize_html_structure(
        "<h3>甲标题乙</h3><h3>标题</h3><p><strong>正文</strong></p>"
    )
    assert not toutiao_mod._toutiao_structure_preserved(expected, scope_changed)
    assert toutiao_mod._toutiao_structure_preserved(
        expected, scope_changed, relax_heading_scope=True
    )
    for html in (
        "<h3>甲标题乙</h3><h3>标题</h3><p>正文</p>",
        "<h3>乙标题甲</h3><h3>标题</h3><p><strong>正文</strong></p>",
        "<h3>甲标题乙</h3><h3>标题</h3><p><strong>正</strong></p>",
    ):
        actual = toutiao_mod.bk.summarize_html_structure(html)
        assert not toutiao_mod._toutiao_structure_preserved(
            expected, actual, relax_heading_scope=True
        )


def test_heading_text_fingerprint_does_not_expose_article_text() -> None:
    secret = "不可持久化的标题文字"
    summary = toutiao_mod.bk.summarize_html_structure(f"<h2>{secret}</h2>")
    assert summary.heading_text_fingerprint
    assert secret not in repr(summary)


def test_table_readback_reports_bounded_difference_without_relaxing_guard() -> None:
    expected = toutiao_mod.bk.summarize_html_structure(
        "<table><tr><th>列甲</th><th>列乙</th></tr><tr><td>值一</td><td>值二</td></tr></table>"
    )
    variants = (
        ("<table><tr><td>列甲</td><td>列乙</td></tr><tr><td>值一</td><td>值二</td></tr></table>",
         "readback.toutiao.table_cell_kind_mismatch"),
        ("<table><tr><th>列甲</th><th>列乙</th><td>值一</td><td>值二</td></tr></table>",
         "readback.toutiao.table_shape_mismatch"),
        ("<table><tr><th>列甲</th><th>列乙</th></tr><tr><td>值一值二</td><td></td></tr></table>",
         "readback.toutiao.table_cell_text_mismatch"),
    )
    for html, reason in variants:
        actual = toutiao_mod.bk.summarize_html_structure(html)
        assert expected.text_fingerprint == actual.text_fingerprint
        assert not toutiao_mod._toutiao_structure_preserved(
            expected, actual, relax_heading_scope=True
        )
        assert toutiao_mod._toutiao_structure_mismatch_stage(
            expected, actual, relax_heading_scope=True
        ) == reason


def test_reviewed_table_header_rendering_only_allows_same_cells_and_shape() -> None:
    expected = toutiao_mod.bk.summarize_html_structure(
        "<h2>小节</h2><table><tr><th>列甲</th><th>列乙</th></tr>"
        "<tr><td>值一</td><td>值二</td></tr></table>"
    )
    rendered = toutiao_mod.bk.summarize_html_structure(
        "<h3>小节</h3><table><tr><td>列甲</td><td>列乙</td></tr>"
        "<tr><td>值一</td><td>值二</td></tr></table>"
    )
    assert not toutiao_mod._toutiao_structure_preserved(
        expected, rendered, relax_heading_scope=True
    )
    assert toutiao_mod._toutiao_structure_preserved(
        expected, rendered, relax_heading_scope=True, relax_table_cell_kind=True
    )
    for html in (
        "<h3>小节</h3><table><tr><td>列甲</td><td>列乙</td><td>值一</td><td>值二</td></tr></table>",
        "<h3>小节</h3><table><tr><td>列甲</td><td>列乙</td></tr>"
        "<tr><td>值一值二</td><td></td></tr></table>",
    ):
        actual = toutiao_mod.bk.summarize_html_structure(html)
        assert not toutiao_mod._toutiao_structure_preserved(
            expected, actual, relax_heading_scope=True, relax_table_cell_kind=True
        )


def test_toutiao_stripped_italic_accepted_only_with_exact_text_and_structure() -> None:
    expected = toutiao_mod.bk.summarize_html_structure(
        "<h2>小节</h2><p><strong>重点</strong>与<em>说明</em>正文</p>"
    )
    stripped_italic = toutiao_mod.bk.summarize_html_structure(
        "<h1>小节</h1><p><strong>重点</strong>与说明正文</p>"
    )
    assert not toutiao_mod._toutiao_structure_preserved(
        expected, stripped_italic, relax_heading_scope=True
    )
    assert toutiao_mod._toutiao_structure_preserved(
        expected, stripped_italic, relax_heading_scope=True, relax_table_cell_kind=True
    )
    for bad_html in (
        "<h1>小节</h1><p>重点与说明正文</p>",  # bold dropped
        "<h1>小节</h1><p><strong>重点</strong>与正文</p>",  # italic text dropped
    ):
        actual = toutiao_mod.bk.summarize_html_structure(bad_html)
        assert not toutiao_mod._toutiao_structure_preserved(
            expected, actual, relax_heading_scope=True, relax_table_cell_kind=True
        )


@pytest.mark.asyncio
async def test_online_body_readback_uses_candidate_rules_for_ordinary_title(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    body = "正文完整内容"
    expected = toutiao_mod._summarize_authoritative_body(body)
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = load_toutiao_page_rules()  # noqa: SLF001
    monkeypatch.setattr(publisher, "_wait_for_editor_ready", AsyncMock())
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", AsyncMock())
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value="unsupported"))
    readback = AsyncMock(return_value=(f"<p>{body}</p>", "present"))
    monkeypatch.setattr(publisher, "_read_candidate_body_after_write", readback)
    monkeypatch.setattr(toutiao_mod, "_eval", AsyncMock(return_value=-1))
    monkeypatch.setattr(
        toutiao_mod.bk, "execute_body_write_repair",
        AsyncMock(return_value=toutiao_mod.bk.BodyWriteResult(
            strategy="html_only_paste", expected_structure=expected, dispatched=True,
        )),
    )

    await publisher._fill_body(  # noqa: SLF001
        object(), Article(id=8101, title="普通线上文章标题", content=body),
    )

    assert readback.await_count == 2
    assert publisher._body_write_result.text_coverage == 1.0  # noqa: SLF001


@pytest.mark.asyncio
async def test_replaced_editor_marker_is_read_only_reacquired_once(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ToutiaoPublisher()
    readback = AsyncMock(side_effect=[None, "<p>正文完整内容</p>"])
    marker = AsyncMock(return_value="missing")
    identity = AsyncMock(return_value=True)
    resolve = AsyncMock(return_value=object())
    reacquired: list[bool] = []
    monkeypatch.setattr(publisher, "_candidate_readback_html", readback)
    monkeypatch.setattr(publisher, "_marked_body_editor_state", marker)
    monkeypatch.setattr(publisher, "_candidate_identity_current", identity)
    monkeypatch.setattr(publisher, "_resolve_body_editor", resolve)
    monkeypatch.setattr(toutiao_mod.bk, "mark_editor_reacquired", reacquired.append)

    assert await publisher._read_candidate_body_after_write(object()) == (  # noqa: SLF001
        "<p>正文完整内容</p>", "marker_replaced",
    )
    assert readback.await_count == 2
    resolve.assert_awaited_once()
    assert reacquired == [True]


@pytest.mark.asyncio
async def test_unreadable_live_editor_never_redispatches_content(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ToutiaoPublisher()
    monkeypatch.setattr(
        publisher, "_candidate_readback_html", AsyncMock(return_value=None),
    )
    monkeypatch.setattr(
        publisher, "_marked_body_editor_state", AsyncMock(return_value="present"),
    )
    resolve = AsyncMock(side_effect=AssertionError("must not reacquire live editor"))
    monkeypatch.setattr(publisher, "_resolve_body_editor", resolve)

    assert await publisher._read_candidate_body_after_write(object()) == (  # noqa: SLF001
        None, "unreadable",
    )
    resolve.assert_not_awaited()


@pytest.mark.parametrize(("state", "html", "stage"), [
    ("route_changed", None, "readback.toutiao.route_changed"),
    ("marker_replaced", "<p></p>", "readback.toutiao.marker_replaced"),
    ("editor_missing", None, "readback.toutiao.editor_missing"),
    ("unreadable", None, "readback.toutiao.unreadable"),
    ("present", "<p></p>", "readback.toutiao.empty"),
    ("present", "<p>部分文字</p>", "readback.toutiao.text_mismatch"),
])
def test_body_readback_failure_labels_are_fixed(
    state: str, html: str | None, stage: str,
) -> None:
    actual = (
        toutiao_mod.bk.summarize_html_structure(html)
        if html is not None else toutiao_mod.bk.StructureSummary()
    )
    assert toutiao_mod._toutiao_readback_failure_stage(state, actual) == stage


@pytest.mark.asyncio
@pytest.mark.parametrize("readback", ["complete", "truncated", "reordered"])
async def test_long_body_requires_full_ordered_editor_readback(
    monkeypatch: pytest.MonkeyPatch, readback: str,
) -> None:
    body = "甲乙丙丁" * 1024 + "全文末尾校验"
    observed = {
        "complete": body,
        "truncated": body[:-6],
        "reordered": body[-6:] + body[:-6],
    }[readback]
    expected = toutiao_mod._summarize_authoritative_body(body)
    dispatched = toutiao_mod.bk.BodyWriteResult(
        strategy="html_only_paste", expected_structure=expected, dispatched=True,
    )
    publisher = ToutiaoPublisher()

    async def noop(*_args, **_kwargs) -> None:
        return None

    async def body_eval(_page, script, *_args, **_kwargs):
        if "innerHTML" in script:
            return f"<p>{observed}</p>"
        return "unsupported"

    async def dispatch(*, strategies, **_kwargs):
        await toutiao_mod.bk._await_maybe(strategies[0].clear())
        return dispatched

    tick = iter((0.0, 0.0, 600.0))
    monkeypatch.setattr(publisher, "_wait_for_editor_ready", noop)
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", noop)
    monkeypatch.setattr(publisher, "_body_eval", body_eval)
    monkeypatch.setattr(publisher, "_clear_editor_draft", AsyncMock())
    monkeypatch.setattr(toutiao_mod.bk, "execute_body_write_repair", dispatch)
    monkeypatch.setattr(toutiao_mod, "_loop_now", lambda: next(tick))
    monkeypatch.setattr(toutiao_mod, "_eval", AsyncMock(return_value=-1))

    article = Article(id=7401, title="长文完整性测试", content=body)
    if readback == "complete":
        await publisher._fill_body(object(), article)  # noqa: SLF001
        assert publisher._body_write_result.text_coverage == 1.0  # noqa: SLF001
    else:
        with pytest.raises(FormatRepairExhaustedError) as caught:
            await publisher._fill_body(object(), article)  # noqa: SLF001
        assert caught.value.format_validation["text_coverage"] < 1.0
        assert getattr(publisher, "_body_write_result", None) is None


@pytest.mark.asyncio
@pytest.mark.parametrize("readback", ["complete", "truncated", "reordered"])
async def test_online_final_form_rechecks_full_body_after_optional_fields(
    monkeypatch: pytest.MonkeyPatch, readback: str,
) -> None:
    body = "甲乙丙丁" * 1024 + "全文末尾校验"
    observed = {
        "complete": body,
        "truncated": body[:-6],
        "reordered": body[-6:] + body[:-6],
    }[readback]
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = load_toutiao_page_rules()  # noqa: SLF001
    publisher._online_rules_enabled = True  # noqa: SLF001
    publisher._body_source_map = {}  # noqa: SLF001
    publisher._body_write_result = toutiao_mod.bk.BodyWriteResult(  # noqa: SLF001
        strategy="html_only_paste", dispatched=True,
        expected_structure=toutiao_mod._summarize_authoritative_body(body),
    )
    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", AsyncMock())
    monkeypatch.setattr(publisher, "_freeze_candidate_body_node", AsyncMock(return_value="frozen"))
    monkeypatch.setattr(publisher, "_same_frozen_body_node", AsyncMock(return_value=True))
    read_html = AsyncMock(return_value=f"<p>{observed}</p>")
    monkeypatch.setattr(publisher, "_candidate_readback_html", read_html)
    form = AsyncMock(side_effect=["clear", "ok"])
    monkeypatch.setattr(toutiao_mod, "_eval", form)
    ticks = iter((0.0, 0.0, 6.0))
    monkeypatch.setattr(toutiao_mod, "_loop_now", lambda: next(ticks))

    from types import SimpleNamespace
    page = SimpleNamespace(url="https://mp.toutiao.com/profile_v4/graphic/publish")
    monkeypatch.setattr(publisher, "_marked_body_editor_state", AsyncMock(return_value="present"))
    if readback == "complete":
        await publisher._validate_pre_submit(page)  # noqa: SLF001
        assert form.await_count == 2
    else:
        with pytest.raises(FormatRepairExhaustedError):
            await publisher._validate_pre_submit(page)  # noqa: SLF001
        # The final form and its publish button must not be reached.
        assert form.await_count == 1
    assert read_html.await_count == 2


@pytest.mark.asyncio
async def test_online_final_form_rejects_image_lost_after_cover_change(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    source = "https://source.example.test/inline.png"
    uploaded = "https://cdn.example.test/inline.png"
    expected_html = f"<p>开头</p><p><img src='{source}'></p><p>结尾</p>"
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = load_toutiao_page_rules()  # noqa: SLF001
    publisher._online_rules_enabled = True  # noqa: SLF001
    publisher._body_source_map = {uploaded: source}  # noqa: SLF001
    publisher._body_write_result = toutiao_mod.bk.BodyWriteResult(  # noqa: SLF001
        strategy="html_only_paste", dispatched=True,
        expected_structure=toutiao_mod._summarize_mapped_body(
            expected_html, {source: source},
        ),
    )
    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", AsyncMock())
    monkeypatch.setattr(publisher, "_freeze_candidate_body_node", AsyncMock(return_value="frozen"))
    monkeypatch.setattr(publisher, "_same_frozen_body_node", AsyncMock(return_value=True))
    monkeypatch.setattr(
        publisher, "_candidate_readback_html",
        AsyncMock(return_value="<p>开头</p><p>结尾</p>"),
    )
    form = AsyncMock(return_value="clear")
    monkeypatch.setattr(toutiao_mod, "_eval", form)
    ticks = iter((0.0, 0.0, 6.0))
    monkeypatch.setattr(toutiao_mod, "_loop_now", lambda: next(ticks))
    marked: list[str] = []
    monkeypatch.setattr(toutiao_mod.bk, "mark_failure_substage", marked.append)

    from types import SimpleNamespace
    page = SimpleNamespace(url="https://mp.toutiao.com/profile_v4/graphic/publish")
    monkeypatch.setattr(publisher, "_marked_body_editor_state", AsyncMock(return_value="present"))
    with pytest.raises(FormatRepairExhaustedError):
        await publisher._validate_pre_submit(page)  # noqa: SLF001
    assert marked == ["toutiao_image_readback"]
    assert form.await_count == 1


@pytest.mark.asyncio
async def test_online_body_readback_route_change_stops_before_dom_probe(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from types import SimpleNamespace

    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = load_toutiao_page_rules(version="2026-12-06.2")  # noqa: SLF001
    probe = AsyncMock(side_effect=AssertionError("wrong route must not be read"))
    monkeypatch.setattr(publisher, "_candidate_readback_html", probe)
    assert await publisher._read_candidate_body_after_write(  # noqa: SLF001
        SimpleNamespace(url="https://mp.toutiao.com/")
    ) == (None, "route_changed")
    probe.assert_not_awaited()

@pytest.mark.asyncio
@pytest.mark.parametrize(("paste_state", "failure_substage"), [
    ("html_paste_route_changed", "toutiao_body_route_changed"),
    ("html_paste_marker_missing", "toutiao_body_marker_missing"),
    ("html_paste_unaccepted", "toutiao_paste_unaccepted"),
])
async def test_failed_paste_category_is_persisted_before_submit(
    monkeypatch: pytest.MonkeyPatch, paste_state: str, failure_substage: str,
) -> None:
    publisher = ToutiaoPublisher()
    monkeypatch.setattr(publisher, "_wait_for_editor_ready", AsyncMock())
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", AsyncMock())
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value="unsupported"))

    async def rejected(*_args, **_kwargs):
        publisher._native_paste_substage = paste_state  # noqa: SLF001
        return toutiao_mod.bk.BodyWriteResult(
            strategy="html_only_paste", dispatched=False,
            expected_structure=toutiao_mod._summarize_authoritative_body("正文完整内容"),
            reason="format_repair_exhausted", failure_stage="write",
        )

    monkeypatch.setattr(toutiao_mod.bk, "execute_body_write_repair", rejected)
    trace = toutiao_mod.bk.start_pre_submit_trace()
    try:
        with pytest.raises(FormatRepairExhaustedError):
            await publisher._fill_body(  # noqa: SLF001
                object(), Article(id=8201, title="测试标题", content="正文完整内容"),
                trusted_input=True,
            )
        assert trace.failure_substage == failure_substage
    finally:
        toutiao_mod.bk.clear_pre_submit_trace()

@pytest.mark.asyncio
async def test_hidden_old_editor_cannot_supply_final_body_evidence(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from pathlib import Path
    from types import SimpleNamespace

    playwright = pytest.importorskip("playwright.async_api")
    fixture = Path(__file__).parent / "fixtures" / "toutiao_editor_candidate.html"
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            async def serve(route):
                await route.fulfill(status=200, content_type="text/html", body=fixture.read_text())
            await page.route("https://mp.toutiao.com/**", serve)
            await page.goto("https://mp.toutiao.com/profile_v4/graphic/publish")
            await page.locator(".ProseMirror").fill("完整正文")
            await page.locator(".ProseMirror").evaluate(
                "el => { el.setAttribute('data-geo-toutiao-body','1'); "
                "el.style.display='none'; "
                "el.insertAdjacentHTML('afterend', "
                "'<div class=\"ProseMirror\" contenteditable=\"true\"><p></p></div>'); }"
            )
            publisher = ToutiaoPublisher()
            publisher._candidate_page_rules = load_toutiao_page_rules(version="2026-12-06.2")  # noqa: SLF001
            publisher._body_editor = SimpleNamespace(  # noqa: SLF001
                root=page, selector='[data-geo-toutiao-body="1"]',
            )
            assert await publisher._read_candidate_body_after_write(page) == (None, "unreadable")  # noqa: SLF001
            publisher._online_rules_enabled = True  # noqa: SLF001
            publisher._body_write_result = toutiao_mod.bk.BodyWriteResult(  # noqa: SLF001
                strategy="html_only_paste", dispatched=True,
                expected_structure=toutiao_mod._summarize_authoritative_body("完整正文"),
            )
            monkeypatch.setattr(publisher, "_dismiss_desktop_notice", AsyncMock())
            await page.evaluate("window.__submitClicks=[]; "
                                "document.querySelector('#submit-boundary').addEventListener('click',"
                                "()=>window.__submitClicks.push(1))")
            with pytest.raises(FormatRepairExhaustedError):
                await publisher._validate_pre_submit(page)  # noqa: SLF001
            assert await page.evaluate("window.__submitClicks.length") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_insert_html_checks_frozen_node_inside_dispatch_callback(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from pathlib import Path
    from types import SimpleNamespace

    playwright = pytest.importorskip("playwright.async_api")
    fixture = Path(__file__).parent / "fixtures" / "toutiao_editor_candidate.html"
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            async def serve(route):
                await route.fulfill(status=200, content_type="text/html", body=fixture.read_text())
            await page.route("https://mp.toutiao.com/**", serve)
            await page.goto("https://mp.toutiao.com/profile_v4/graphic/publish")
            await page.locator(".ProseMirror").evaluate(
                "el => el.setAttribute('data-geo-toutiao-body','1')"
            )
            publisher = ToutiaoPublisher()
            publisher._candidate_page_rules = load_toutiao_page_rules(version="2026-12-06.2")  # noqa: SLF001
            publisher._body_editor = SimpleNamespace(  # noqa: SLF001
                root=page, selector='[data-geo-toutiao-body="1"]',
            )
            assert await publisher._freeze_candidate_body_node(page)  # noqa: SLF001

            async def replace_after_check(_page):
                await page.locator('[data-geo-toutiao-body="1"]').evaluate(
                    "el => el.replaceWith(el.cloneNode(true))"
                )

            monkeypatch.setattr(publisher, "_focus_editor", replace_after_check)
            assert await publisher._write_html_insert_command(page, "<p>安全正文</p>") is False  # noqa: SLF001
            assert await page.locator('[data-geo-toutiao-body="1"]').inner_text() == ""
        finally:
            await browser.close()

@pytest.mark.asyncio
async def test_fallback_clear_rebuild_stops_before_second_body_write(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from app.errors import PlatformDownError
    from types import SimpleNamespace

    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = load_toutiao_page_rules(version="2026-12-06.2")  # noqa: SLF001
    expected = toutiao_mod._summarize_authoritative_body("安全正文")
    partial = toutiao_mod._summarize_authoritative_body("安全")
    same_node = {"value": True}
    writes = AsyncMock(return_value=True)
    attempts = 0

    async def execute(*, strategies, **_kwargs):
        nonlocal attempts
        attempts += 1
        if attempts == 1:
            return toutiao_mod.bk.BodyWriteResult(
                strategy="html_only_paste", expected_structure=expected, dispatched=True,
            )
        try:
            await toutiao_mod.bk._await_maybe(strategies[0].clear())
        except PlatformDownError:
            return toutiao_mod.bk.BodyWriteResult(
                strategy="prosemirror_transaction", expected_structure=expected,
                dispatched=False, failure_stage="clear",
            )
        raise AssertionError("replacement must stop during clear")

    async def clear(*_args, **_kwargs):
        same_node["value"] = False

    async def unchanged(*_args, **_kwargs):
        return same_node["value"]

    monkeypatch.setattr(publisher, "_wait_for_editor_ready", AsyncMock())
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", AsyncMock())
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value="ready"))
    monkeypatch.setattr(publisher, "_observe_body_write", AsyncMock(return_value=(
        partial, "present", False, True,
    )))
    monkeypatch.setattr(publisher, "_candidate_identity_current", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_freeze_candidate_body_node", AsyncMock(return_value="frozen"))
    monkeypatch.setattr(publisher, "_same_frozen_body_node", unchanged)
    monkeypatch.setattr(publisher, "_clear_editor_draft", clear)
    monkeypatch.setattr(publisher, "_write_markdown_body_strategy", writes)
    monkeypatch.setattr(toutiao_mod.bk, "execute_body_write_repair", execute)

    page = SimpleNamespace(url="https://mp.toutiao.com/profile_v4/graphic/publish")
    trace = toutiao_mod.bk.start_pre_submit_trace()
    try:
        with pytest.raises(FormatRepairExhaustedError):
            await publisher._fill_body(  # noqa: SLF001
                page, Article(id=8202, title="测试标题", content="安全正文"),
                trusted_input=True,
            )
        assert trace.failure_substage == "toutiao_body_marker_missing"
        assert attempts == 2
        writes.assert_not_awaited()
    finally:
        toutiao_mod.bk.clear_pre_submit_trace()

@pytest.mark.asyncio
@pytest.mark.parametrize("change", ["node", "content"])
async def test_final_checkpoint_rechecks_same_live_body_before_persisting(
    monkeypatch: pytest.MonkeyPatch, change: str,
) -> None:
    publisher = ToutiaoPublisher()
    publisher._online_rules_enabled = True  # noqa: SLF001
    publisher._final_body_guard_token = "frozen"  # noqa: SLF001
    publisher._final_body_summary = toutiao_mod._summarize_mapped_body(  # noqa: SLF001
        "<p>完整正文</p>", {}, normalize_single_container_paragraphs=True,
    )
    monkeypatch.setattr(publisher, "_dismiss_draft_recovery", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_toasts", AsyncMock())
    monkeypatch.setattr(publisher, "_visible_publish_feedback_texts", AsyncMock(return_value=[]))
    monkeypatch.setattr(
        publisher, "_same_frozen_body_node", AsyncMock(return_value=change != "node"),
    )
    readback = AsyncMock(return_value=("<p>残缺</p>", "present"))
    monkeypatch.setattr(publisher, "_read_candidate_body_after_write", readback)

    async def button(_page, _text, _timeout, *, before_click):
        await before_click()
        raise AssertionError("the final click must never follow a failed guard")

    monkeypatch.setattr(publisher, "_real_click_button", button)
    checkpoint = AsyncMock()
    with pytest.raises(FormatRepairExhaustedError):
        await publisher._click_publish_and_extract(  # noqa: SLF001
            object(), "测试标题", checkpoint,
        )
    checkpoint.assert_not_awaited()
    if change == "node":
        readback.assert_not_awaited()
    else:
        readback.assert_awaited_once()

@pytest.mark.asyncio
async def test_final_body_guard_classifies_route_change_before_checkpoint(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from types import SimpleNamespace

    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = load_toutiao_page_rules(version="2026-12-06.2")  # noqa: SLF001
    monkeypatch.setattr(publisher, "_same_frozen_body_node", AsyncMock(return_value=False))
    trace = toutiao_mod.bk.start_pre_submit_trace()
    try:
        with pytest.raises(FormatRepairExhaustedError):
            await publisher._require_frozen_body_before_submit(  # noqa: SLF001
                SimpleNamespace(url="https://mp.toutiao.com/"), "frozen",
            )
        assert trace.failure_substage == "toutiao_body_route_changed"
    finally:
        toutiao_mod.bk.clear_pre_submit_trace()
