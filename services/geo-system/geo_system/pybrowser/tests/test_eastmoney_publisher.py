import asyncio
import json
import os
import re
from pathlib import Path
from unittest.mock import AsyncMock
from types import SimpleNamespace

import pytest
from PIL import Image

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.errors import (  # noqa: E402
    ContentRejectedError,
    FormatRepairExhaustedError,
    PlatformDownError,
    UnknownError,
)
from app.publishers import browserkit as bk  # noqa: E402
from app.publishers import eastmoney as eastmoney_mod  # noqa: E402
from app.publishers.eastmoney import (  # noqa: E402
    _BODY,
    _BODY_MARKER,
    _EDITOR,
    _HOME,
    _MANAGE,
    _SOURCE_LABELS,
    _SUBMIT_SELECTORS,
    EastmoneyPublisher,
    _exact_text,
)
from app.publishers import formkit  # noqa: E402
from app.publishers.formkit import without_external_links, without_images  # noqa: E402
from app.progress import SUBMIT_STATE_FINAL_STARTED  # noqa: E402
from app.schemas import Account, Article, PublishOpts, PublishResult  # noqa: E402
from app.logging import safe_publish_fields  # noqa: E402


@pytest.mark.asyncio
async def test_desktop_title_uses_visible_browser_input_and_readback(monkeypatch) -> None:
    value = {"title": ""}

    class Field:
        first = None

        def __init__(self):
            self.first = self

        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def fill(self, title):
            value["title"] = title

        async def input_value(self):
            return value["title"]

    class Page:
        def locator(self, selector):
            assert "input[placeholder" in selector
            return Field()

    monkeypatch.setattr(
        formkit, "fill_control",
        AsyncMock(side_effect=AssertionError("desktop must not use shared setter")),
    )
    await EastmoneyPublisher()._fill_desktop_title(Page(), "真实输入标题")
    assert value["title"] == "真实输入标题"


@pytest.mark.asyncio
async def test_desktop_title_stops_when_platform_value_differs() -> None:
    class Field:
        first = None

        def __init__(self):
            self.first = self

        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def fill(self, _title):
            pass

        async def input_value(self):
            return ""

    page = SimpleNamespace(locator=lambda _selector: Field())
    with pytest.raises(PlatformDownError, match="真实输入未生效"):
        await EastmoneyPublisher()._fill_desktop_title(page, "真实输入标题")


@pytest.mark.asyncio
async def test_desktop_publish_dispatches_native_title_before_body(monkeypatch) -> None:
    publisher = EastmoneyPublisher()
    events = []

    async def native_title(_page, title):
        assert title == "真实输入标题"
        events.append("native_title")

    async def stop_at_body(_page, _markdown, *, desktop_execution):
        assert desktop_execution is True
        events.append("body")
        raise RuntimeError("stop before body input")

    monkeypatch.setattr(publisher, "_fill_desktop_title", native_title)
    monkeypatch.setattr(publisher, "_fill_body", stop_at_body)
    monkeypatch.setattr(
        formkit, "fill_control",
        AsyncMock(side_effect=AssertionError("desktop must not use shared setter")),
    )
    with pytest.raises(RuntimeError, match="stop before body"):
        await publisher.do_publish(
            object(), Account(id=1, platform_code="eastmoney"),
            Article(title="真实输入标题", content="正文"),
            PublishOpts(desktop_execution=True, dry_run=True), None,
        )
    assert events == ["native_title", "body"]


@pytest.mark.asyncio
async def test_desktop_body_selects_only_trusted_browser_paste(monkeypatch) -> None:
    publisher = EastmoneyPublisher()
    selected: list[str] = []

    async def resolve(*_args, **_kwargs):
        return SimpleNamespace(root=object(), selector="[contenteditable]")

    async def render(*_args, **_kwargs):
        return "<p>正文</p>"

    async def capture(*, strategies, **_kwargs):
        selected.extend(strategy.strategy for strategy in strategies)
        raise RuntimeError("captured before browser mutation")

    monkeypatch.setattr(formkit, "resolve_body_editor", resolve)
    monkeypatch.setattr(eastmoney_mod, "render_publish_body_html", render)
    monkeypatch.setattr(bk, "execute_body_write_repair", capture)

    with pytest.raises(RuntimeError, match="captured"):
        await publisher._fill_body(object(), "正文", desktop_execution=True)
    assert selected == ["trusted_html_paste"]


@pytest.mark.asyncio
async def test_eastmoney_post_submit_list_probe_is_diagnostic_only(monkeypatch):
    """The known hash route has no calibrated loaded-list marker yet."""
    labels = []
    page = SimpleNamespace(url="https://mp.eastmoney.com/collect/pc_writer/index.html#/content/articlelist")

    async def evaluate(_page, _script, *, default, _func, _arg):
        assert _func == eastmoney_mod._LIST_LINK_COUNT_JS
        return 99

    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(eastmoney_mod._log, "warning", lambda _msg, *, extra: labels.append(extra["fields"]))
    await EastmoneyPublisher()._log_post_submit_list_probe(page)
    assert labels == [{"strategy": "eastmoney_post_submit_route_content_list", "count": 3}]
    assert eastmoney_mod._post_submit_route_category(_EDITOR) == "editor"
    assert eastmoney_mod._post_submit_route_category("https://mp.eastmoney.com/usercenter.html") == "login"


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("probe", "outcome", "count"),
    [
        (0, "absent", 0),
        (2, "ambiguous", 2),
        (RuntimeError("https://private.invalid/token"), "probe_error", None),
    ],
)
async def test_eastmoney_selector_failure_logs_only_safe_counts(
    monkeypatch, probe, outcome, count
):
    fields = []
    monkeypatch.setattr(eastmoney_mod._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    evaluate = AsyncMock(
        side_effect=probe if isinstance(probe, Exception) else None,
        return_value=probe if not isinstance(probe, Exception) else None,
    )
    monkeypatch.setattr(bk, "eval_script", evaluate)
    page = SimpleNamespace(frames=[object()])

    await eastmoney_mod._log_editor_selector_failure(page, eastmoney_mod._TITLE, "title")

    assert len(fields) == len(eastmoney_mod._TITLE)
    for index, entry in enumerate(fields):
        assert entry["strategy"] == f"eastmoney_title_{index}_{outcome}"
        assert entry["frame_count"] == 1
        assert entry.get("count") == count
        assert safe_publish_fields(entry) == entry
    assert evaluate.await_count == len(eastmoney_mod._TITLE)


@pytest.mark.asyncio
async def test_eastmoney_missing_title_probes_after_resolver_and_stops(monkeypatch):
    fields = []
    monkeypatch.setattr(eastmoney_mod._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    monkeypatch.setattr(eastmoney_mod.fk, "classify_page_block", AsyncMock())
    first = AsyncMock(return_value=None)
    body = AsyncMock(side_effect=AssertionError("body must not start"))
    monkeypatch.setattr(eastmoney_mod.fk, "first_locator", first)
    monkeypatch.setattr(eastmoney_mod.fk, "resolve_body_editor", body)
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=0))
    page = SimpleNamespace(
        _geo_desktop_editor_prepared=True,
        url=eastmoney_mod._EDITOR,
        frames=[object()],
    )

    with pytest.raises(PlatformDownError, match="标题框未出现"):
        await EastmoneyPublisher().open_editor(page, None, None)

    first.assert_awaited_once()
    body.assert_not_awaited()
    assert [entry["strategy"] for entry in fields] == [
        "eastmoney_title_0_absent", "eastmoney_title_1_absent"
    ]


@pytest.mark.asyncio
async def test_eastmoney_slow_probe_keeps_original_title_error(monkeypatch):
    fields = []
    monkeypatch.setattr(eastmoney_mod._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    monkeypatch.setattr(eastmoney_mod, "_SELECTOR_PROBE_BUDGET_S", 0.02)
    monkeypatch.setattr(eastmoney_mod.fk, "classify_page_block", AsyncMock())
    monkeypatch.setattr(eastmoney_mod.fk, "first_locator", AsyncMock(return_value=None))
    monkeypatch.setattr(eastmoney_mod.fk, "resolve_body_editor", AsyncMock(side_effect=AssertionError("body must not start")))

    async def slow_probe(*_args, **_kwargs):
        await asyncio.sleep(1)

    evaluate = AsyncMock(side_effect=slow_probe)
    monkeypatch.setattr(bk, "eval_script", evaluate)
    page = SimpleNamespace(
        _geo_desktop_editor_prepared=True, url=eastmoney_mod._EDITOR, frames=[object()],
    )

    with pytest.raises(PlatformDownError, match="标题框未出现"):
        await asyncio.wait_for(EastmoneyPublisher().open_editor(page, None, None), timeout=0.2)

    assert evaluate.await_count == 1
    assert fields == [
        {"strategy": "eastmoney_title_0_probe_error", "frame_count": 1},
        {"strategy": "eastmoney_title_1_probe_error", "frame_count": 1},
    ]


@pytest.mark.asyncio
async def test_eastmoney_excess_frames_do_not_probe_partial_page(monkeypatch):
    fields = []
    monkeypatch.setattr(eastmoney_mod._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    evaluate = AsyncMock(side_effect=AssertionError("frame scan must be skipped"))
    monkeypatch.setattr(bk, "eval_script", evaluate)
    frames = [object()] * (eastmoney_mod._SELECTOR_PROBE_MAX_FRAMES + 1)

    await eastmoney_mod._log_editor_selector_failure(
        SimpleNamespace(frames=frames), eastmoney_mod._TITLE, "title",
    )

    evaluate.assert_not_awaited()
    assert fields == [
        {"strategy": f"eastmoney_title_{index}_probe_error", "frame_count": len(frames)}
        for index in range(len(eastmoney_mod._TITLE))
    ]


@pytest.mark.asyncio
async def test_eastmoney_visible_body_still_stops_when_resolver_rejects(monkeypatch):
    fields = []
    monkeypatch.setattr(eastmoney_mod._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    monkeypatch.setattr(eastmoney_mod.fk, "classify_page_block", AsyncMock())
    monkeypatch.setattr(eastmoney_mod.fk, "first_locator", AsyncMock(return_value=object()))
    resolve = AsyncMock(return_value=None)
    monkeypatch.setattr(eastmoney_mod.fk, "resolve_body_editor", resolve)
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=1))
    page = SimpleNamespace(
        _geo_desktop_editor_prepared=True,
        url=eastmoney_mod._EDITOR,
        frames=[object()],
    )

    with pytest.raises(PlatformDownError, match="正文编辑器未出现"):
        await EastmoneyPublisher().open_editor(page, None, None)

    resolve.assert_awaited_once()
    assert [entry["strategy"] for entry in fields] == [
        "eastmoney_body_0_unique", "eastmoney_body_1_unique",
        "eastmoney_body_2_unique",
    ]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("disabled", "writable", "eligible", "marker_count", "expected_state"),
    [
        (True, True, True, 0, "prefilter_disabled"),
        (False, False, True, 0, "prefilter_unwritable"),
        (False, True, False, 0, "inspector_rejected_undersized"),
        (False, True, True, 0, "inspector_eligible_after_failure"),
        (False, True, True, 2, "inspector_eligible_after_failure"),
    ],
)
async def test_eastmoney_body_failure_distinguishes_resolver_gate_and_marker(
    monkeypatch, disabled, writable, eligible, marker_count, expected_state,
):
    info_fields = []
    monkeypatch.setattr(
        eastmoney_mod._log, "info",
        lambda *_a, **kw: info_fields.append(kw["extra"]["fields"]),
    )
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=1))

    class Candidate:
        is_visible = AsyncMock(return_value=True)

        async def evaluate(self, script, _options=None):
            if script == eastmoney_mod.fk._INSPECT_EDITOR_JS:
                assert _options == {"tier": "dedicated", "child_frame": False}
                return {"eligible": eligible}
            if script == eastmoney_mod._BODY_INSPECT_REJECTION_JS:
                return "undersized"
            return {"disabled": disabled, "writable": writable}

    candidate = Candidate()

    class Frame:
        def locator(self, selector):
            if selector == f'[{_BODY_MARKER}="1"]':
                return SimpleNamespace(count=AsyncMock(return_value=marker_count))
            return SimpleNamespace(count=AsyncMock(return_value=1), first=candidate)

    await eastmoney_mod._log_editor_selector_failure(
        SimpleNamespace(frames=[Frame()]), _BODY, "body",
    )

    assert [fields["strategy"] for fields in info_fields] == [
        f"eastmoney_body_resolution_{index}_{expected_state}" for index in range(len(_BODY))
    ] + ["eastmoney_body_marker_absent" if marker_count == 0 else "eastmoney_body_marker_multiple"]
    assert all(safe_publish_fields(fields) == fields for fields in info_fields)
    assert info_fields[-1]["count"] == marker_count


@pytest.mark.asyncio
async def test_eastmoney_rejection_gate_reads_geometry_without_body_text():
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
                '<div class="cfh_editor_area" contenteditable="true" '
                'style="width:820px;height:30px">private body</div>'
            )
            result = await page.locator(".cfh_editor_area").evaluate(
                eastmoney_mod._BODY_INSPECT_REJECTION_JS
            )
        finally:
            await browser.close()
    assert result == "undersized"


@pytest.mark.asyncio
async def test_eastmoney_body_resolver_probe_timeout_preserves_original_failure(monkeypatch):
    info_fields = []
    monkeypatch.setattr(
        eastmoney_mod._log, "info",
        lambda *_a, **kw: info_fields.append(kw["extra"]["fields"]),
    )
    monkeypatch.setattr(eastmoney_mod, "_SELECTOR_PROBE_BUDGET_S", 0.02)
    monkeypatch.setattr(eastmoney_mod.fk, "classify_page_block", AsyncMock())
    monkeypatch.setattr(eastmoney_mod.fk, "first_locator", AsyncMock(return_value=object()))
    monkeypatch.setattr(eastmoney_mod.fk, "resolve_body_editor", AsyncMock(return_value=None))
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=1))

    async def slow_count():
        await asyncio.sleep(1)

    class Frame:
        def locator(self, _selector):
            return SimpleNamespace(count=slow_count)

    page = SimpleNamespace(
        _geo_desktop_editor_prepared=True, url=_EDITOR, frames=[Frame()],
    )
    with pytest.raises(PlatformDownError, match="正文编辑器未出现"):
        await asyncio.wait_for(EastmoneyPublisher().open_editor(page, None, None), timeout=0.2)

    assert info_fields[0]["strategy"] == "eastmoney_body_resolution_0_probe_error"
    assert info_fields[-1]["strategy"] == "eastmoney_body_marker_probe_error"


def test_eastmoney_uses_current_collect_apps():
    publisher = EastmoneyPublisher()

    assert publisher.editor_url == _EDITOR
    assert _EDITOR == "https://mp.eastmoney.com/collect/pc_article/index.html#/"
    assert _HOME == "https://mp.eastmoney.com/collect/pc_writer/index.html#/"


def test_eastmoney_information_source_mapping_matches_current_editor():
    assert {_SOURCE_LABELS[key] for key in ("none", "personal", "onsite", "network", "ai")} == {
        "无需标注",
        "个人观点",
        "站内引用",
        "网络来源",
        "AI生成",
    }


def test_eastmoney_exact_text_pattern_accepts_real_label_whitespace():
    pattern = _exact_text("网络来源")

    assert pattern.fullmatch(" 网络来源 ")
    assert pattern.fullmatch("\n网络来源\t")
    assert not pattern.fullmatch("网络来源说明")


def test_eastmoney_strips_external_links_and_remote_image_markup():
    source = (
        "阅读[官方说明](https://example.com/doc)，"
        "以及<a href='https://x.test'>风险提示</a>，裸链 https://x.test/a。"
    )

    got = without_external_links(without_images(source + "![图](https://x.test/a.jpg)"))

    assert "https://" not in got
    assert "官方说明" in got
    assert "风险提示" in got
    assert "![" not in got


def test_eastmoney_rejects_unknown_information_source_before_page_access():
    publisher = EastmoneyPublisher()

    with pytest.raises(ContentRejectedError, match="未知的东方财富信息来源"):
        asyncio.run(publisher._set_information_source(None, "finance_news"))


def test_eastmoney_missing_original_entitlement_uses_normal_article():
    class MissingGroup:
        @property
        def first(self):
            return self

        def filter(self, **_kwargs):
            return self

        async def count(self):
            return 0

        async def is_visible(self):
            raise AssertionError("不存在的原创控件不应继续访问")

    class Page:
        @staticmethod
        def locator(selector):
            assert selector == ".footer_group"
            return MissingGroup()

    assert asyncio.run(EastmoneyPublisher()._set_original(Page(), enabled=True)) is False


def test_eastmoney_submit_uses_calibrated_div_once_and_keeps_response_evidence(monkeypatch):
    class FakeRequest:
        method = "POST"

    class FakeResponse:
        request = FakeRequest()
        status = 200
        url = "https://mp.eastmoney.com/apistock/Tran/GetData"

        async def text(self):
            return (
                '{"RCode":200,"RRquestSuccess":true,'
                '"RData":"{\\"main_post_id\\":1767227638,'
                '\\"extend\\":{\\"ArtCode\\":\\"20260901141122932186870\\"}}"}'
            )

    class FakeSubmit:
        clicks = 0

        async def scroll_into_view_if_needed(self, *, timeout):
            assert timeout == 8000

        async def click(self, *, timeout):
            assert timeout == 8000
            self.clicks += 1
            page.response_listener(FakeResponse())

    class FakePage:
        url = "https://mp.eastmoney.com/collect/pc_article/index.html#/"
        response_listener = None

        def on(self, event, listener):
            assert event == "response"
            self.response_listener = listener

        def remove_listener(self, event, listener):
            assert event == "response"
            assert listener is self.response_listener

    page = FakePage()
    submit = FakeSubmit()

    async def fake_first_locator(_page, selectors, *, timeout):
        assert _page is page
        assert selectors == _SUBMIT_SELECTORS
        assert timeout == 8.0
        return submit

    async def reject_text_fallback(*_args, **_kwargs):
        raise AssertionError("精确 selector 路径不应回落文案点击")

    monkeypatch.setattr(formkit, "first_locator", fake_first_locator)
    monkeypatch.setattr(formkit, "click_text", reject_text_fallback)

    result = asyncio.run(
        formkit.submit_once(
            page,
            submit_texts=("发布",),
            submit_selectors=_SUBMIT_SELECTORS,
            confirm_texts=(),
            api_hints=("apistock/tran/getdata",),
            post_url_template="https://caifuhao.eastmoney.com/news/{post_id}",
            timeout=2.0,
        )
    )

    assert submit.clicks == 1
    assert result.platform_post_id == "20260901141122932186870"
    assert result.url == "https://caifuhao.eastmoney.com/news/20260901141122932186870"
    assert result.preview_url == result.url


def test_eastmoney_getdata_prefers_nested_art_code_over_main_post_id():
    ok, post_id = formkit._json_success_and_id(
        '{"RCode":200,"RRquestSuccess":true,'
        '"RData":"{\\"main_post_id\\":1767227638,'
        '\\"extend\\":{\\"ArtCode\\":\\"20260901141122932186870\\"}}"}'
    )

    assert ok is True
    assert post_id == "20260901141122932186870"


@pytest.mark.parametrize(
    "body",
    [
        '{"RRquestSuccess":false,"RCode":200,"ArtCode":"20260901141122932186870"}',
        '{"RCode":1001,"status":"pending","ArtCode":"20260901141122932186870"}',
        '{"success":true,"status":"rejected","ArtCode":"20260901141122932186870"}',
    ],
)
def test_eastmoney_explicit_business_rejection_overrides_id_and_success_hints(body):
    accepted, post_id = formkit._json_success_and_id(body)

    assert accepted is False
    assert post_id == "20260901141122932186870"


def test_shared_final_click_exception_is_unknown_and_never_retried(monkeypatch):
    class Submit:
        clicks = 0

        async def scroll_into_view_if_needed(self, *, timeout):
            assert timeout == 8000

        async def click(self, *, timeout):
            assert timeout == 8000
            self.clicks += 1
            raise RuntimeError("navigation destroyed execution context")

    class Page:
        url = "https://example.test/editor"

        def on(self, _event, _listener):
            return None

        def remove_listener(self, _event, _listener):
            return None

    submit = Submit()

    async def first_locator(*_args, **_kwargs):
        return submit

    monkeypatch.setattr(formkit, "first_locator", first_locator)

    with pytest.raises(UnknownError, match="禁止再次点击"):
        asyncio.run(
            formkit.submit_once(
                Page(),
                submit_texts=("发布",),
                submit_selectors=("button.publish",),
                confirm_texts=(),
                timeout=0.01,
            )
        )
    assert submit.clicks == 1


def _successful_body_result(html="<p>body</p>"):
    summary = bk.summarize_html_structure(html)
    return bk.BodyWriteResult(
        strategy="clipboard_html",
        capability="rich",
        expected_structure=summary,
        actual_structure=summary,
        format_preserved=True,
        dispatched=True,
        text_coverage=1.0,
        draft_reloaded=True,
    )


def _detected_editor(root, *, priority="dedicated", locator=None):
    return formkit.DetectedEditor(
        kind="contenteditable",
        selector=f'[{_BODY_MARKER}="1"]',
        priority=priority,
        frame_scope="main" if priority == "dedicated" else "iframe",
        tag_name="div",
        locator=locator or object(),
        root=root,
    )


@pytest.mark.asyncio
async def test_eastmoney_body_prefers_dedicated_editor_without_detector(monkeypatch):
    class Candidate:
        markers = []

        async def evaluate(self, _script, arg):
            if isinstance(arg, dict):
                return {"eligible": True, "kind": "contenteditable", "tag_name": "div"}
            self.markers.append(arg)
            return None

    page = object()
    candidate = Candidate()

    async def dedicated(root, selectors, **kwargs):
        assert root is page
        assert selectors == _BODY
        assert kwargs == {
            "timeout": 25.0,
            "compact_selectors": frozenset(_BODY[:2]),
        }
        return candidate, page, 0, {
            "eligible": True,
            "kind": "contenteditable",
            "tag_name": "div",
        }

    async def detector_must_not_run(*_args, **_kwargs):
        raise AssertionError("dedicated editor must prevent generic detection")

    async def replace_marker(root, locator, marker):
        assert root is page
        assert locator is candidate
        await locator.evaluate("set-marker", marker)
        return True

    monkeypatch.setattr(formkit, "_dedicated_body_editor", dedicated)
    monkeypatch.setattr(formkit, "detect_body_editor", detector_must_not_run)
    monkeypatch.setattr(formkit, "_replace_editor_marker", replace_marker)
    monkeypatch.setattr(
        bk, "execute_body_write_repair", AsyncMock(return_value=_successful_body_result())
    )

    await EastmoneyPublisher()._fill_body(page, "body")

    assert candidate.markers == [_BODY_MARKER]


@pytest.mark.asyncio
async def test_eastmoney_body_uses_generic_detector_fallback(monkeypatch):
    class Candidate:
        markers = []

        async def evaluate(self, _script, marker):
            self.markers.append(marker)

    page = object()
    candidate = Candidate()
    fallback = formkit.DetectedEditor(
        kind="prosemirror",
        selector='.ProseMirror[contenteditable="true"]',
        priority="framework",
        frame_scope="main",
        tag_name="div",
        locator=candidate,
        root=page,
    )
    detector = AsyncMock(return_value=fallback)

    async def replace_marker(root, locator, marker):
        assert root is page
        assert locator is candidate
        await locator.evaluate("set-marker", marker)
        return True

    monkeypatch.setattr(
        formkit, "_dedicated_body_editor", AsyncMock(return_value=None)
    )
    monkeypatch.setattr(formkit, "detect_body_editor", detector)
    monkeypatch.setattr(formkit, "_replace_editor_marker", replace_marker)
    monkeypatch.setattr(
        bk, "execute_body_write_repair", AsyncMock(return_value=_successful_body_result())
    )

    await EastmoneyPublisher()._fill_body(page, "body")

    detector.assert_awaited_once_with(page, timeout=25.0)
    assert candidate.markers == [_BODY_MARKER]


@pytest.mark.asyncio
async def test_eastmoney_body_rejects_unsafe_or_missing_editor_before_write(monkeypatch):
    execute = AsyncMock()
    monkeypatch.setattr(
        formkit, "_dedicated_body_editor", AsyncMock(return_value=None)
    )
    monkeypatch.setattr(formkit, "detect_body_editor", AsyncMock(return_value=None))
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)

    with pytest.raises(PlatformDownError, match="正文编辑器未找到"):
        await EastmoneyPublisher()._fill_body(object(), "body")

    execute.assert_not_awaited()




def test_eastmoney_body_uses_three_strategies_without_draft_save(monkeypatch):
    class Page:
        async def reload(self, **kwargs):
            assert kwargs == {"wait_until": "commit", "timeout": 30000}

        async def wait_for_load_state(self, state, **kwargs):
            assert state == "domcontentloaded"
            assert kwargs == {"timeout": 20000}

    async def fake_resolve(_page, selectors, *, timeout, marker, compact_dedicated_selectors):
        assert selectors == _BODY
        assert timeout == 25.0
        assert marker == _BODY_MARKER
        assert compact_dedicated_selectors == _BODY[:2]
        return formkit.DetectedEditor(
            kind="contenteditable",
            selector='[data-geo-eastmoney-body="1"]',
            priority="dedicated",
            frame_scope="main",
            tag_name="div",
            locator=object(),
            root=_page,
        )

    captured = {}
    markdown = "## 标题\n\n**重点**\n\n- 一\n- 二"
    html = "<h2>标题</h2><p><strong>重点</strong></p><ul><li>一</li><li>二</li></ul>"

    async def execute(**kwargs):
        captured.update(kwargs)
        assert "save_draft" not in kwargs
        assert "reload_draft" not in kwargs
        expected = bk.summarize_html_structure(html)
        return bk.BodyWriteResult(
            strategy="clipboard_html",
            capability="rich",
            expected_structure=expected,
            actual_structure=expected,
            format_preserved=True,
            dispatched=True,
            text_coverage=1.0,
            draft_reloaded=False,
        )

    monkeypatch.setattr(formkit, "resolve_body_editor", fake_resolve)
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=html))
    publisher = EastmoneyPublisher()

    result = asyncio.run(publisher._fill_body(Page(), markdown))

    assert result.draft_reloaded is False
    assert captured["authoritative_source"] == markdown
    assert [item.strategy for item in captured["strategies"]] == [
        "clipboard_html",
        "insert_html",
        "dom_range",
    ]


def test_eastmoney_body_repair_exhaustion_has_complete_summary(monkeypatch):
    async def fake_resolve(page, *_args, **_kwargs):
        return formkit.DetectedEditor(
            kind="contenteditable",
            selector='[data-geo-eastmoney-body="1"]',
            priority="dedicated",
            frame_scope="main",
            tag_name="div",
            locator=object(),
            root=page,
        )

    expected = bk.summarize_html_structure("<h2>标题</h2><p><strong>重点</strong></p>")

    async def exhausted(**_kwargs):
        return bk.BodyWriteResult(
            strategy="dom_range",
            capability="rich",
            expected_structure=expected,
            actual_structure=bk.StructureSummary(text_length=2),
            reason="format_repair_exhausted",
        )

    monkeypatch.setattr(formkit, "resolve_body_editor", fake_resolve)
    monkeypatch.setattr(bk, "execute_body_write_repair", exhausted)

    with pytest.raises(FormatRepairExhaustedError) as raised:
        asyncio.run(EastmoneyPublisher()._fill_body(object(), "## 标题\n\n**重点**"))

    summary = raised.value.format_validation
    assert summary["reason"] == "format_repair_exhausted"
    assert summary["expected_structure"]["heading"] == 1
    assert summary["actual_structure"]["heading"] == 0


_EASTMONEY_DOM_FIXTURE_MARKDOWN = """## 富文本标题

正文 **重点**。

- 列表一
- 列表二

> 引用内容

```python
print("ok")
```

![示例图](fixture-image.png)

收尾段落。
"""

_EASTMONEY_CHROMIUM_MARKDOWN = """## 持久化结构标题

这是 **必须保留的重点** 正文。

- 列表一
- 列表二

> 引用内容

```python
answer = 42
```

[内部说明](https://fixture.invalid/detail)

不可丢失的尾段内容。
"""


def _eastmoney_chromium_fixture(strategy: str, damage: str) -> str:
    """Return a local rich-editor page with durable draft hydration."""
    return """
<!doctype html>
<html><head><meta charset="utf-8"></head><body>
  <div class="cfh_editor_area" contenteditable="true"
       style="display:block;min-height:480px;width:820px"></div>
  <button id="save-draft" type="button">保存草稿</button>
  <script>
    (() => {
      const strategy = %s;
      const damage = %s;
      const editor = document.querySelector('.cfh_editor_area');
      let restored = localStorage.getItem('eastmoney_fixture_draft') || '';
      const replace = (pattern, value) => { restored = restored.replace(pattern, value); };
      if (restored && damage === 'heading') {
        replace(/<h2\\b[^>]*>/i, '<p>'); replace(/<\\/h2>/i, '</p>');
      } else if (restored && damage === 'bold') {
        restored = restored.replace(/<strong\\b[^>]*>/gi, '<span>')
          .replace(/<\\/strong>/gi, '</span>')
          .replace(/<b\\b[^>]*>/gi, '<span>').replace(/<\\/b>/gi, '</span>')
          .replace(/font-weight\\s*:\\s*[^;"']+;?/gi, '');
      } else if (restored && damage === 'list') {
        replace(/<ul\\b[^>]*>/i, '<div>'); replace(/<\\/ul>/i, '</div>');
        restored = restored.replace(/<li\\b[^>]*>/gi, '<span>')
          .replace(/<\\/li>/gi, '</span>');
      } else if (restored && damage === 'blockquote') {
        replace(/<blockquote\\b[^>]*>/i, '<div>'); replace(/<\\/blockquote>/i, '</div>');
      } else if (restored && damage === 'code') {
        replace(/<pre\\b[^>]*>/i, '<div>'); replace(/<\\/pre>/i, '</div>');
        replace(/<code\\b[^>]*>/i, '<span>'); replace(/<\\/code>/i, '</span>');
      } else if (restored && damage === 'link') {
        replace(/<a\\b[^>]*>/i, '<span>'); replace(/<\\/a>/i, '</span>');
      } else if (restored && damage === 'partial') {
        replace(/<p\\b[^>]*>\\s*不可丢失的尾段内容。\\s*<\\/p>/i, '');
      }
      editor.innerHTML = restored;

      if (strategy === 'clipboard_html') {
        editor.addEventListener('paste', event => {
          const html = event.clipboardData && event.clipboardData.getData('text/html');
          if (!html) return;
          event.preventDefault();
          editor.innerHTML = html;
          editor.dispatchEvent(new InputEvent('input', {
            bubbles:true, inputType:'insertFromPaste'
          }));
        });
      }
      const originalExecCommand = document.execCommand.bind(document);
      document.execCommand = (command, showUi, value) => {
        if (strategy === 'dom_range' && String(command).toLowerCase() === 'inserthtml') {
          return false;
        }
        return originalExecCommand(command, showUi, value);
      };

      document.querySelector('#save-draft').addEventListener('click', async () => {
        localStorage.setItem('eastmoney_fixture_draft', editor.innerHTML);
        const count = Number(localStorage.getItem('eastmoney_fixture_saves') || '0') + 1;
        localStorage.setItem('eastmoney_fixture_saves', String(count));
        await fetch('/apistock/Tran/GetData?draft=1', {
          method:'POST',
          headers:{'Content-Type':'application/x-www-form-urlencoded'},
          body:'action=article_save_draft'
        });
      });
    })();
  </script>
</body></html>
""" % (json.dumps(strategy), json.dumps(damage))


def _damage_eastmoney_draft_html(html: str, damage: str | None) -> str:
    if damage == "title":
        return re.sub(r"<h2\b[^>]*>(.*?)</h2>", r"<p>\1</p>", html, count=1)
    if damage == "list":
        return re.sub(
            r"<ul\b[^>]*>.*?</ul>",
            "<p>列表一列表二</p>",
            html,
            count=1,
            flags=re.S,
        )
    if damage == "blockquote":
        return re.sub(
            r"<blockquote\b[^>]*>(.*?)</blockquote>",
            r"\1",
            html,
            count=1,
            flags=re.S,
        )
    if damage == "code":
        return re.sub(
            r"<pre\b[^>]*><code\b[^>]*>(.*?)</code></pre>",
            r"<p>\1</p>",
            html,
            count=1,
            flags=re.S,
        )
    if damage == "image":
        return re.sub(r"<img\b[^>]*>", "", html, count=1, flags=re.I)
    if damage == "partial":
        return re.sub(
            r"<p\b[^>]*>收尾段落。</p>", "", html, count=1, flags=re.S
        )
    if damage == "external_link":
        return html.replace(
            "正文", '<a href="https://outside.example/risk">正文</a>', 1
        )
    return html


class _EastmoneyDomLocator:
    def __init__(self, page: "_EastmoneyDraftDomPage", selector: str) -> None:
        self.page = page
        self.selector = selector

    def nth(self, index: int):
        assert index == 0
        return self

    async def count(self) -> int:
        if self.selector == _BODY[0]:
            return 1
        if self.selector == f'[{_BODY_MARKER}="1"]':
            return int(self.page.marker_set)
        return 0

    async def is_visible(self) -> bool:
        return True

    async def evaluate(self, script: str, arg=None):
        if isinstance(arg, dict):
            return {
                "eligible": True,
                "kind": "contenteditable",
                "tag_name": "div",
            }
        if arg == _BODY_MARKER:
            self.page.marker_set = True
            self.page.marker_sets += 1
            return True
        if "disabled || el.readOnly" in script:
            return False
        if "HTMLTextAreaElement" in script and "isContentEditable" in script:
            return True
        raise AssertionError("unexpected locator evaluation")

    async def evaluate_all(self, _script: str, marker: str) -> None:
        assert marker == _BODY_MARKER
        self.page.marker_set = False


class _EastmoneyDraftDomPage:
    """Stateful contenteditable fixture with durable save and DOM remount."""

    def __init__(self, damage: str | None = None) -> None:
        self.frames = [self]
        self.damage = damage
        self.current_html = ""
        self.saved_html = ""
        self.marker_set = False
        self.marker_sets = 0
        self.saves = 0
        self.reloads = 0
        self.writes = 0

    def locator(self, selector: str) -> _EastmoneyDomLocator:
        return _EastmoneyDomLocator(self, selector)

    async def evaluate(self, script: str, arg=None):
        if "inputType:'deleteContent'" in script:
            self.current_html = ""
            return True
        if "e.innerHTML||''" in script or "e.innerHTML || ''" in script:
            return self.current_html
        if "dt.setData('text/html', html)" in script:
            self.current_html = arg[1]
            self.writes += 1
            return True
        if "document.execCommand('insertHTML'" in script:
            self.current_html = arg[1]
            self.writes += 1
            return True
        if "createContextualFragment(html)" in script:
            self.current_html = arg[1]
            self.writes += 1
            return True
        raise AssertionError("unexpected page evaluation")

    async def save_draft(self, _page) -> bool:
        self.saves += 1
        self.saved_html = _damage_eastmoney_draft_html(
            self.current_html, self.damage
        )
        return True

    async def reload(self, **kwargs) -> None:
        assert kwargs == {"wait_until": "commit", "timeout": 30000}
        self.reloads += 1
        self.marker_set = False
        self.current_html = self.saved_html

    async def wait_for_load_state(self, state: str, **kwargs) -> None:
        assert state == "domcontentloaded"
        assert kwargs == {"timeout": 20000}


def _wire_eastmoney_dom_fixture(
    monkeypatch, publisher: EastmoneyPublisher, page: _EastmoneyDraftDomPage
) -> None:
    monkeypatch.setattr(asyncio, "sleep", AsyncMock())


@pytest.mark.asyncio
async def test_eastmoney_real_resolver_dispatches_rich_dom_without_save(
    monkeypatch,
):
    publisher = EastmoneyPublisher()
    page = _EastmoneyDraftDomPage()
    _wire_eastmoney_dom_fixture(monkeypatch, publisher, page)

    result = await publisher._fill_body(page, _EASTMONEY_DOM_FIXTURE_MARKDOWN)

    assert result.strategy == "clipboard_html"
    assert result.capability == "rich"
    assert result.dispatched is True
    assert result.format_preserved is False
    assert result.draft_reloaded is False
    assert result.actual_structure == bk.StructureSummary()
    assert result.expected_structure.heading == 1
    assert result.expected_structure.bold == 1
    assert result.expected_structure.list_item == 2
    assert result.expected_structure.blockquote == 1
    assert result.expected_structure.code == 1
    assert result.expected_structure.image == 1
    assert page.saves == 0
    assert page.reloads == 0
    assert page.writes == 1
    assert page.marker_sets == 1
    assert publisher._body_editor_root is page






async def _run_real_eastmoney_chromium_reload(
    *,
    strategy: str,
    markdown: str = _EASTMONEY_CHROMIUM_MARKDOWN,
) -> tuple[EastmoneyPublisher, int, str]:
    """Drive production body dispatch without draft save or reload."""
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page(viewport={"width": 1000, "height": 760})
            fixture_url = "http://127.0.0.1/eastmoney-editor"

            async def serve_fixture(route) -> None:
                if route.request.method == "POST":
                    await route.fulfill(
                        status=200,
                        content_type="application/json",
                        body='{"RCode":200,"RRquestSuccess":true,"RData":"SUCCESS"}',
                    )
                    return
                await route.fulfill(
                    status=200,
                    content_type="text/html; charset=utf-8",
                    body=_eastmoney_chromium_fixture(strategy, ""),
                )

            await page.route("http://127.0.0.1/**", serve_fixture)
            await page.goto(fixture_url, wait_until="domcontentloaded")
            await page.locator(".cfh_editor_area[contenteditable='true']").wait_for(
                state="visible"
            )

            publisher = EastmoneyPublisher()
            result = await publisher._fill_body(page, markdown)
            save_count = int(
                await page.evaluate(
                    "() => Number(localStorage.getItem('eastmoney_fixture_saves') || '0')"
                )
            )
            final_html = str(
                await page.locator(f'[{_BODY_MARKER}="1"]').inner_html()
            )
            assert result is publisher._body_write_result
        finally:
            await browser.close()
    return publisher, save_count, final_html


@pytest.mark.asyncio
async def test_eastmoney_real_chromium_dispatches_once_without_save() -> None:
    publisher, save_count, html = await _run_real_eastmoney_chromium_reload(
        strategy="clipboard_html"
    )
    result = publisher._body_write_result
    assert result.strategy == "clipboard_html"
    assert result.dispatched is True
    assert result.reason == "write_dispatched"
    assert result.format_preserved is False
    assert result.draft_reloaded is False
    assert save_count == 0
    assert "不可丢失的尾段内容" in html


@pytest.mark.asyncio
async def test_eastmoney_real_chromium_applies_external_link_rule_before_write() -> None:
    source = (
        "## 外链规则\n\n"
        "阅读[外部说明](https://outside.example/risk)并保留锚文本。\n\n"
        "![远程图片](https://outside.example/image.png)\n\n"
        "不可丢失的尾段内容。"
    )
    sanitized = without_external_links(without_images(source))
    assert "https://" not in sanitized

    publisher, save_count, final_html = await _run_real_eastmoney_chromium_reload(
        strategy="clipboard_html", markdown=sanitized
    )

    result = publisher._body_write_result
    assert result.actual_structure.link == 0
    assert result.actual_structure.image == 0
    assert "外部说明" in final_html
    assert "https://outside.example" not in final_html
    assert "<a" not in final_html.lower()
    assert "<img" not in final_html.lower()
    assert save_count == 0












@pytest.mark.asyncio
@pytest.mark.parametrize("with_large_image", [False, True])
async def test_eastmoney_body_images_use_detector_fallback_iframe(monkeypatch, tmp_path, with_large_image):
    paths = ["/tmp/body.png"]
    uploaded = []
    if with_large_image:
        source = tmp_path / "body.png"
        Image.new("RGB", (2048, 1024)).save(source)
        paths.append(str(source))

    class Images:
        async def count(self):
            image_counts.append(0 if len(image_counts) == 0 else 1)
            return image_counts[-1]

    class Body:
        @property
        def first(self):
            return self

        def locator(self, selector):
            assert selector == "img"
            return Images()

        async def click(self):
            events.append("body-focus")

    class Insert:
        @property
        def first(self):
            return self

        def filter(self, *, has_text):
            assert has_text.pattern == r"^\s*插入\s*$"
            return self

        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def get_attribute(self, name):
            assert name == "class"
            # A distinct class containing the word must not disable insertion.
            return "not-disabled"

        async def click(self):
            events.append("insert")

    class Frame:
        def locator(self, selector):
            locator_selectors.append(selector)
            if selector == f'[{_BODY_MARKER}="1"]':
                return Body()
            assert selector == ".btn_confirm"
            return Insert()

    class Control:
        def __init__(self, event):
            self.event = event

        async def click(self):
            events.append(self.event)

        async def set_input_files(self, paths):
            assert paths[0] == "/tmp/body.png"
            if with_large_image:
                with Image.open(paths[1]) as image:
                    assert image.format == "JPEG" and image.size == (1600, 800)
            uploaded.extend(paths)
            events.append(self.event)

    page = object()
    frame = Frame()
    editor = _detected_editor(frame, priority="framework")
    resolver = AsyncMock(return_value=editor)
    events = []
    image_counts = []
    locator_selectors = []
    lookup_roots = []

    async def first_locator(root, selectors, **kwargs):
        lookup_roots.append(root)
        assert root is frame
        if selectors == (
            "[title='图片']",
            "[aria-label='图片']",
            "[data-title='图片']",
        ):
            assert kwargs == {"timeout": 2.0}
            return Control("image-tool")
        assert selectors == (
            "input#upload_input[multiple]",
            ".dialog_wrapper input[type='file'][multiple]",
        )
        assert kwargs == {"visible": False, "timeout": 8.0}
        return Control("upload")

    monkeypatch.setattr(formkit, "resolve_body_editor", resolver)
    monkeypatch.setattr(formkit, "first_locator", first_locator)
    monkeypatch.setattr(asyncio, "sleep", AsyncMock())

    await EastmoneyPublisher()._upload_body_images(page, paths)

    assert len(uploaded) == len(paths)
    if with_large_image:
        assert not os.path.exists(uploaded[1])
        assert list(tmp_path.iterdir()) == [source]
    assert resolver.await_count == 3
    assert all(
        call.args[0] is page and call.args[1] == _BODY
        for call in resolver.await_args_list
    )
    assert lookup_roots == [frame, frame]
    assert locator_selectors == [
        editor.selector,
        editor.selector,
        ".btn_confirm",
        editor.selector,
    ]
    assert image_counts == [0, 1]
    assert events == ["body-focus", "image-tool", "upload", "insert"]


@pytest.mark.asyncio
async def test_eastmoney_missing_media_editor_records_fixed_failure_substage(monkeypatch):
    stages = []
    monkeypatch.setattr(formkit, "resolve_body_editor", AsyncMock(return_value=None))
    monkeypatch.setattr(bk, "mark_failure_substage", stages.append, raising=False)

    with pytest.raises(PlatformDownError, match="正文编辑器未找到"):
        await EastmoneyPublisher()._upload_body_images(object(), ["/tmp/body.png"])

    assert stages == ["media_write_unconfirmed"]


@pytest.mark.asyncio
async def test_eastmoney_cover_compressed_before_injection_and_cleaned_on_error(monkeypatch, tmp_path):
    source = tmp_path / "cover.png"
    Image.new("RGB", (2048, 1024)).save(source)
    compress = AsyncMock(wraps=eastmoney_mod.imageutil.compress_for_upload)
    monkeypatch.setattr(eastmoney_mod.imageutil, "compress_for_upload", compress)
    trigger = SimpleNamespace(count=AsyncMock(return_value=1), is_visible=AsyncMock(return_value=True),
                              click=AsyncMock())
    page = SimpleNamespace(locator=lambda _: SimpleNamespace(first=trigger))

    async def dispatch(path):
        with Image.open(path) as image:
            assert image.format == "JPEG" and image.size == (1600, 800)
        raise TimeoutError()

    upload = SimpleNamespace(set_input_files=AsyncMock(side_effect=dispatch))
    monkeypatch.setattr(formkit, "first_locator", AsyncMock(return_value=upload))
    with pytest.raises(TimeoutError):
        await EastmoneyPublisher()._upload_cover(page, str(source))

    compress.assert_awaited_once()
    assert compress.await_args.args == (str(source),)
    upload.set_input_files.assert_awaited_once()
    assert not Path(upload.set_input_files.await_args.args[0]).exists()
    assert list(tmp_path.iterdir()) == [source]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("failed_operation", "expected_substage"),
    [
        ("trigger_click", "media_write_unconfirmed"),
        ("set_input_files", "image_upload_timeout"),
    ],
)
async def test_eastmoney_cover_operation_timeout_records_safe_substage_once(
    monkeypatch, failed_operation, expected_substage,
):
    class TimeoutError(Exception):
        pass

    calls = []
    substages = []
    monkeypatch.setattr(bk, "mark_failure_substage", substages.append)

    class Trigger:
        first = None

        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def click(self):
            calls.append("trigger_click")
            if failed_operation == "trigger_click":
                raise TimeoutError()

    trigger = Trigger()
    trigger.first = trigger

    class Upload:
        async def set_input_files(self, _path):
            calls.append("set_input_files")
            raise TimeoutError()

    class Page:
        def locator(self, selector):
            assert selector == ".select-cover-img"
            return trigger

    lookup = AsyncMock(return_value=Upload())
    monkeypatch.setattr(formkit, "first_locator", lookup)

    with pytest.raises(TimeoutError):
        await EastmoneyPublisher()._upload_cover(Page(), "/tmp/cover.png")

    assert calls == (["trigger_click"] if failed_operation == "trigger_click"
                     else ["trigger_click", "set_input_files"])
    assert lookup.await_count == (0 if failed_operation == "trigger_click" else 1)
    assert substages == [expected_substage]


@pytest.mark.parametrize("entrypoint", ["publish", "do_publish"])
def test_eastmoney_dry_run_orders_body_dispatch_and_control_preflight(
    monkeypatch, entrypoint
):
    publisher = EastmoneyPublisher()
    page = object()
    events: list[str] = []
    checkpoint_states: list[str] = []
    submit_calls = 0

    async def open_editor(_page, _account, _article):
        assert _page is page
        events.append("open-editor")

    async def fill_control(_page, selectors, value, *, label):
        assert _page is page
        assert selectors
        assert value == "东方财富 dry-run 顺序验收"
        assert label == "标题"
        events.append("title-write")

    async def fill_body(_page, markdown):
        assert _page is page
        assert "## 格式标题" in markdown
        assert "**重点正文**" in markdown
        assert "<h2" not in markdown
        events.append("markdown-body-repair")

    async def set_original(_page, *, enabled):
        assert _page is page
        assert enabled is True
        events.append("original-setting")
        return True

    async def set_information_source(_page, source):
        assert _page is page
        assert source == "none"
        events.append("source-setting")

    async def ensure_rules_checked(_page):
        assert _page is page
        events.append("rules-checked")

    async def has_submit(_page, texts):
        assert _page is page
        assert texts == ("发布",)
        events.append("publish-control-preflight")
        return True

    async def submit_once(*_args, **_kwargs):
        nonlocal submit_calls
        submit_calls += 1
        raise AssertionError("dry-run must not call the final submit path")

    async def on_step(message, state=""):
        if state:
            checkpoint_states.append(state)
        if message == "dry-run:停在提交审核前":
            events.append("dry-run-return")

    monkeypatch.setattr(publisher, "open_editor", open_editor)
    monkeypatch.setattr(formkit, "fill_control", fill_control)
    monkeypatch.setattr(formkit, "local_image_paths", lambda *_args, **_kwargs: [])
    monkeypatch.setattr(formkit, "has_submit", has_submit)
    monkeypatch.setattr(formkit, "submit_once", submit_once)
    monkeypatch.setattr(publisher, "_fill_body", fill_body)
    monkeypatch.setattr(publisher, "_set_original", set_original)
    monkeypatch.setattr(publisher, "_set_information_source", set_information_source)
    monkeypatch.setattr(publisher, "_ensure_rules_checked", ensure_rules_checked)

    account = Account(id=1, platform_code="eastmoney")
    article = Article(
        title="东方财富 dry-run 顺序验收",
        content="## 格式标题\n\n**重点正文**",
    )
    opts = PublishOpts(dry_run=True)
    call = getattr(publisher, entrypoint)
    result = asyncio.run(call(page, account, article, opts, on_step))

    assert result.platform_post_id == "dry-run"
    assert events.index("markdown-body-repair") < events.index(
        "publish-control-preflight"
    )
    assert events.index("publish-control-preflight") < events.index("dry-run-return")
    assert checkpoint_states == []
    assert submit_calls == 0


def _wire_eastmoney_submit_boundary(monkeypatch, publisher):
    monkeypatch.setattr(formkit, "fill_control", AsyncMock())
    monkeypatch.setattr(formkit, "local_image_paths", lambda *_args, **_kwargs: [])
    monkeypatch.setattr(publisher, "_fill_body", AsyncMock())
    monkeypatch.setattr(publisher, "_set_original", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_set_information_source", AsyncMock())
    monkeypatch.setattr(publisher, "_ensure_rules_checked", AsyncMock())
    monkeypatch.setattr(
        publisher, "_resolve_final_submit", AsyncMock(return_value=object())
    )


@pytest.mark.asyncio
async def test_eastmoney_primary_checkpoint_failure_prevents_submit(monkeypatch):
    publisher = EastmoneyPublisher()
    _wire_eastmoney_submit_boundary(monkeypatch, publisher)
    submit_once = AsyncMock(side_effect=AssertionError("checkpoint failed before submit"))
    monkeypatch.setattr(publisher, "_submit_final_once", submit_once)

    async def on_step(_message, state=""):
        if state == SUBMIT_STATE_FINAL_STARTED:
            raise RuntimeError("checkpoint unavailable")

    with pytest.raises(RuntimeError, match="checkpoint unavailable"):
        await publisher.do_publish(
            object(),
            Account(id=1, platform_code="eastmoney"),
            Article(title="东方财富检查点测试", content="正文"),
            PublishOpts(dry_run=False),
            on_step,
        )

    submit_once.assert_not_awaited()


@pytest.mark.asyncio
async def test_eastmoney_final_submit_called_once_and_stable_api_id_skips_manage(
    monkeypatch,
):
    publisher = EastmoneyPublisher()
    _wire_eastmoney_submit_boundary(monkeypatch, publisher)
    expected = PublishResult(
        url="https://caifuhao.eastmoney.com/news/20260901141122932186870",
        preview_url="https://caifuhao.eastmoney.com/news/20260901141122932186870",
        platform_post_id="20260901141122932186870",
        published_at="2026-10-11T00:00:00+00:00",
    )
    submit_once = AsyncMock(return_value=expected)
    monkeypatch.setattr(publisher, "_submit_final_once", submit_once)
    publisher._article_id_from_manage = AsyncMock(  # noqa: SLF001
        side_effect=AssertionError("stable API receipt must not need management fallback")
    )
    checkpoints = []

    async def on_step(message, state=""):
        if state:
            checkpoints.append((message, state))

    result = await publisher.do_publish(
        object(),
        Account(id=1, platform_code="eastmoney"),
        Article(title="东方财富单次提交测试", content="正文"),
        PublishOpts(dry_run=False),
        on_step,
    )

    assert result == expected
    submit_once.assert_awaited_once()
    publisher._article_id_from_manage.assert_not_awaited()  # noqa: SLF001
    assert checkpoints == [
        ("提交东方财富最终发布", SUBMIT_STATE_FINAL_STARTED)
    ]


@pytest.mark.asyncio
async def test_eastmoney_checkpointed_submit_exception_stays_unknown_and_single(
    monkeypatch,
):
    publisher = EastmoneyPublisher()
    _wire_eastmoney_submit_boundary(monkeypatch, publisher)
    submit_once = AsyncMock(
        side_effect=UnknownError("最终发布点击结果不确定，禁止再次点击")
    )
    monkeypatch.setattr(publisher, "_submit_final_once", submit_once)
    checkpoints = []

    async def on_step(message, state=""):
        if state:
            checkpoints.append((message, state))

    with pytest.raises(UnknownError, match="禁止再次点击"):
        await publisher.do_publish(
            object(),
            Account(id=1, platform_code="eastmoney"),
            Article(title="东方财富异常提交测试", content="正文"),
            PublishOpts(dry_run=False),
            on_step,
        )

    submit_once.assert_awaited_once()
    assert checkpoints == [
        ("提交东方财富最终发布", SUBMIT_STATE_FINAL_STARTED)
    ]


@pytest.mark.asyncio
async def test_eastmoney_accepted_without_id_requires_unique_management_match(
    monkeypatch,
):
    publisher = EastmoneyPublisher()
    page = object()
    _wire_eastmoney_submit_boundary(monkeypatch, publisher)
    async def accepted_without_id(actual_page, _submit, title):
        return await publisher._result_from_manage(actual_page, title)  # noqa: SLF001

    monkeypatch.setattr(
        publisher,
        "_submit_final_once",
        AsyncMock(side_effect=accepted_without_id),
    )
    publisher._article_id_from_manage = AsyncMock(  # noqa: SLF001
        return_value="20260901141122932186870"
    )

    result = await publisher.do_publish(
        page,
        Account(id=1, platform_code="eastmoney"),
        Article(title="东方财富管理页唯一核验", content="正文"),
        PublishOpts(dry_run=False),
        AsyncMock(),
    )

    assert result.platform_post_id == "20260901141122932186870"
    assert result.url == "https://caifuhao.eastmoney.com/news/20260901141122932186870"
    publisher._article_id_from_manage.assert_awaited_once_with(  # noqa: SLF001
        page, "东方财富管理页唯一核验"
    )


@pytest.mark.asyncio
async def test_eastmoney_accepted_without_unique_management_match_is_unknown(
    monkeypatch,
):
    publisher = EastmoneyPublisher()
    _wire_eastmoney_submit_boundary(monkeypatch, publisher)
    async def accepted_without_id(actual_page, _submit, title):
        return await publisher._result_from_manage(actual_page, title)  # noqa: SLF001

    monkeypatch.setattr(
        publisher,
        "_submit_final_once",
        AsyncMock(side_effect=accepted_without_id),
    )
    publisher._article_id_from_manage = AsyncMock(return_value="")  # noqa: SLF001

    with pytest.raises(UnknownError, match="无法按精确标题唯一核验"):
        await publisher.do_publish(
            object(),
            Account(id=1, platform_code="eastmoney"),
            Article(title="东方财富管理页歧义测试", content="正文"),
            PublishOpts(dry_run=False),
            AsyncMock(),
        )


@pytest.mark.asyncio
@pytest.mark.parametrize("ids", [[], ["one", "two"], ["same", "same", "other"]])
async def test_eastmoney_management_verification_rejects_missing_or_ambiguous_ids(
    monkeypatch, ids
):
    publisher = EastmoneyPublisher()

    class Page:
        url = _MANAGE

        async def goto(self, url, **kwargs):
            assert url == _MANAGE
            assert kwargs == {"wait_until": "commit", "timeout": 20000}

        async def wait_for_load_state(self, state, **kwargs):
            assert state == "domcontentloaded"
            assert kwargs == {"timeout": 15000}

    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=ids))
    monkeypatch.setattr(asyncio, "sleep", AsyncMock())

    assert await publisher._article_id_from_manage(  # noqa: SLF001
        Page(), "东方财富管理页唯一核验"
    ) == ""


@pytest.mark.asyncio
async def test_eastmoney_final_submit_ignores_autosave_and_accepts_publish_receipt_without_id(
    monkeypatch,
):
    publisher = EastmoneyPublisher()

    class Request:
        method = "POST"

        def __init__(self, post_data):
            self.post_data = post_data

    class Response:
        url = "https://mp.eastmoney.com/apistock/Tran/GetData"
        status = 200

        def __init__(self, post_data, body):
            self.request = Request(post_data)
            self._body = body

        async def text(self):
            return self._body

    class Page:
        listeners = None

        def on(self, event, listener):
            assert event in {"request", "response", "requestfinished", "framenavigated"}
            if self.listeners is None:
                self.listeners = {}
            self.listeners[event] = listener

        def remove_listener(self, event, listener):
            assert listener is self.listeners.pop(event)

    page = Page()

    class Submit:
        clicks = 0

        async def click(self, *, timeout):
            assert timeout == 8000
            self.clicks += 1
            # 同一 GetData URL 的自动保存即便带 ArtCode 也不能成为发布成功证据。
            autosave = Response(
                'action=autosave&article_save=1',
                '{"RCode":200,"RRquestSuccess":true,"ArtCode":"AUTOSAVE999"}',
            )
            page.listeners["request"](autosave.request)
            page.listeners["response"](autosave)
            publish = Response(
                'action=publish&submit=1',
                '{"RCode":200,"RRquestSuccess":true}',
            )
            page.listeners["request"](publish.request)
            page.listeners["response"](publish)

    submit = Submit()
    publisher._article_id_from_manage = AsyncMock()  # noqa: SLF001

    result = await publisher._submit_final_once(  # noqa: SLF001
        page, submit, "精确唯一标题", timeout=1.0
    )

    assert submit.clicks == 1
    assert result.platform_post_id == ""
    assert result.platform_post_id != "AUTOSAVE999"
    assert result.submission_receipt == "publish_api_accepted"
    publisher._article_id_from_manage.assert_not_awaited()  # noqa: SLF001


@pytest.mark.parametrize(
    "url,accepted",
    (
        ("https://mp.eastmoney.com/apistock/Tran/GetData", True),
        ("https://mp.eastmoney.com/apistock/Tran/GetData?nonce=1", True),
        ("https://other.example/apistock/Tran/GetData", False),
        ("https://mp.eastmoney.com.evil.example/apistock/Tran/GetData", False),
        ("http://mp.eastmoney.com/apistock/Tran/GetData", False),
        ("https://mp.eastmoney.com/other/apistock/Tran/GetData", False),
    ),
)
def test_eastmoney_final_api_receipt_requires_exact_platform_endpoint(url, accepted):
    request = SimpleNamespace(method="POST", post_data="action=publish&submit=1")
    response = SimpleNamespace(url=url, request=request)
    assert eastmoney_mod._is_final_publish_response(response) is accepted


@pytest.mark.asyncio
@pytest.mark.parametrize("accepted", [True, False])
async def test_eastmoney_uncertain_click_observes_once_without_retry(monkeypatch, accepted):
    publisher = EastmoneyPublisher()
    publisher._log_post_submit_list_probe = AsyncMock()  # noqa: SLF001

    class Response:
        url = "https://mp.eastmoney.com/apistock/Tran/GetData"
        status = 200

        class Request:
            method = "POST"
            post_data = "action=publish&submit=1"

        request = Request()

        async def text(self):
            return '{"RCode":200,"RRquestSuccess":true}'

    class Page:
        listeners = None

        def on(self, event, listener):
            assert event in {"request", "response", "requestfinished", "framenavigated"}
            if self.listeners is None:
                self.listeners = {}
            self.listeners[event] = listener

        def remove_listener(self, event, listener):
            assert listener is self.listeners.pop(event)

    page = Page()

    class Submit:
        clicks = 0

        async def click(self, *, timeout):
            assert timeout == 8000
            self.clicks += 1
            if accepted:
                response = Response()
                page.listeners["request"](response.request)
                asyncio.get_running_loop().call_later(
                    0.01, page.listeners["response"], response
                )
            raise TimeoutError("sensitive click detail")

    submit = Submit()
    if accepted:
        result = await publisher._submit_final_once(  # noqa: SLF001
            page, submit, "精确唯一标题", timeout=0.4
        )
        assert result.submission_receipt == "publish_api_accepted"
        publisher._log_post_submit_list_probe.assert_not_awaited()  # noqa: SLF001
    else:
        with pytest.raises(UnknownError, match="观察期内未取得本次回执") as caught:
            await publisher._submit_final_once(  # noqa: SLF001
                page, submit, "精确唯一标题", timeout=0.05
            )
        assert "sensitive click detail" not in str(caught.value)
        publisher._log_post_submit_list_probe.assert_awaited_once()  # noqa: SLF001
    assert submit.clicks == 1
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_eastmoney_ignores_publish_response_from_request_before_final_click():
    publisher = EastmoneyPublisher()

    class Request:
        method = "POST"
        post_data = "action=publish&submit=1"

    class Response:
        url = "https://mp.eastmoney.com/apistock/Tran/GetData"
        status = 200

        def __init__(self, request, body):
            self.request = request
            self.body = body

        async def text(self):
            return self.body

    class Page:
        def __init__(self):
            self.listeners = {}
            self.old_request = Request()

        def on(self, event, listener):
            self.listeners[event] = listener
            if event == "request":
                # A prior request is already in flight before the final click.
                listener(self.old_request)

        def remove_listener(self, event, listener):
            assert listener is self.listeners.pop(event)

    page = Page()

    class Submit:
        clicks = 0

        async def click(self, *, timeout):
            assert timeout == 8000
            self.clicks += 1
            page.listeners["response"](
                Response(page.old_request, '{"RCode":400,"RRquestSuccess":false}')
            )
            current_request = Request()
            page.listeners["request"](current_request)
            page.listeners["response"](
                Response(current_request, '{"RCode":200,"RRquestSuccess":true}')
            )

    submit = Submit()
    result = await publisher._submit_final_once(  # noqa: SLF001
        page, submit, "精确唯一标题", timeout=1.0
    )
    assert result.submission_receipt == "publish_api_accepted"
    assert submit.clicks == 1
    assert page.listeners == {}


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("loaded_count", "status"),
    [
        (2, 200),
        (0, 200),
        (2, 500),
    ],
)
async def test_eastmoney_old_manage_links_never_replace_final_business_receipt(
    monkeypatch, loaded_count, status,
):
    class Request:
        method = "POST"
        post_data = "action=publish&submit=1"

    class Response:
        url = "https://mp.eastmoney.com/apistock/Tran/GetData"

        def __init__(self, request):
            self.request = request
            self.status = status

        async def text(self):
            return "not a business receipt"

    class Page:
        url = _EDITOR

        def __init__(self):
            self.listeners = {}
            self.main_frame = SimpleNamespace(url=_MANAGE)

        def on(self, event, listener):
            self.listeners[event] = listener

        def remove_listener(self, event, listener):
            assert self.listeners.pop(event) is listener

    page = Page()
    probe = AsyncMock(return_value=loaded_count)
    monkeypatch.setattr(bk, "eval_script", probe)
    publisher = EastmoneyPublisher()

    class Submit:
        clicks = 0

        async def click(self, *, timeout):
            assert timeout == 8000
            self.clicks += 1
            request = Request()
            page.listeners["request"](request)
            page.listeners["response"](Response(request))
            page.listeners["requestfinished"](request)
            page.url = _MANAGE

    submit = Submit()
    with pytest.raises(UnknownError):
        await publisher._submit_final_once(page, submit, "title", timeout=0.05)
    if status == 200:
        probe.assert_awaited()
    assert submit.clicks == 1
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_eastmoney_missing_unique_button_records_no_checkpoint(monkeypatch):
    publisher = EastmoneyPublisher()
    _wire_eastmoney_submit_boundary(monkeypatch, publisher)
    publisher._resolve_final_submit = AsyncMock(return_value=None)  # noqa: SLF001
    publisher._submit_final_once = AsyncMock(  # noqa: SLF001
        side_effect=AssertionError("missing button must not enter submit")
    )
    checkpoints = []

    async def on_step(message, state=""):
        if state:
            checkpoints.append((message, state))

    with pytest.raises(PlatformDownError, match="未找到或不唯一"):
        await publisher.do_publish(
            object(),
            Account(id=1, platform_code="eastmoney"),
            Article(title="东方财富按钮缺失", content="正文"),
            PublishOpts(dry_run=False),
            on_step,
        )

    assert checkpoints == []
    publisher._submit_final_once.assert_not_awaited()  # noqa: SLF001


@pytest.mark.asyncio
async def test_eastmoney_exception_after_checkpoint_is_unknown(monkeypatch):
    publisher = EastmoneyPublisher()
    _wire_eastmoney_submit_boundary(monkeypatch, publisher)
    publisher._submit_final_once = AsyncMock(  # noqa: SLF001
        side_effect=RuntimeError("page context destroyed")
    )
    checkpoints = []

    async def on_step(message, state=""):
        if state:
            checkpoints.append((message, state))

    with pytest.raises(UnknownError, match="后续结果无法确认"):
        await publisher.do_publish(
            object(),
            Account(id=1, platform_code="eastmoney"),
            Article(title="东方财富检查点后异常", content="正文"),
            PublishOpts(dry_run=False),
            on_step,
        )

    assert checkpoints == [
        ("提交东方财富最终发布", SUBMIT_STATE_FINAL_STARTED)
    ]
    publisher._submit_final_once.assert_awaited_once()  # noqa: SLF001


pytestmark = pytest.mark.usefixtures("legacy_portal_body_renderer")
