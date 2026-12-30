from __future__ import annotations

import asyncio
from pathlib import Path
from unittest.mock import ANY, AsyncMock
from types import SimpleNamespace

import pytest

from app.errors import FormatRepairExhaustedError, PlatformDownError, UnknownError
from app.api.publish import _format_validation_from_failure
from app.publishers import browserkit as bk
from app.publishers import formkit as fk
from app.publishers import zhihu
from app.publishers.zhihu import ZhihuPublisher
from app.publishers.zhihu_page_rules import load_zhihu_page_rules
from app.schemas import Account, Article, PublishOpts
from app.logging import safe_publish_fields


@pytest.mark.asyncio
async def test_online_title_uses_locator_for_frozen_visible_selector() -> None:
    publisher = ZhihuPublisher()
    publisher._candidate_page_rules = load_zhihu_page_rules()  # noqa: SLF001
    selector = publisher._candidate_page_rules["fields"]["title"]["locator"]  # noqa: SLF001
    assert selector.endswith(":visible")

    class Title:
        value = ""
        evaluations = 0

        async def count(self) -> int:
            return 1

        async def is_visible(self) -> bool:
            return True

        async def evaluate(self, script: str, value: str) -> str:
            assert "document.querySelector" not in script
            self.evaluations += 1
            self.value = value
            return self.value

    title = Title()

    class Page:
        def locator(self, actual: str):
            assert actual == selector
            return title

        async def evaluate(self, *_args, **_kwargs):
            raise AssertionError("Playwright-only selector reached document.querySelector")

    await publisher._fill_title(Page(), "完整标题")  # noqa: SLF001

    assert title.value == "完整标题"
    assert title.evaluations == 1


@pytest.mark.asyncio
@pytest.mark.parametrize("failure", [RuntimeError("driver failure"), "mismatch"])
async def test_online_title_control_failure_is_pre_submit_platform_down(
    monkeypatch: pytest.MonkeyPatch, failure: Exception | str,
) -> None:
    publisher = ZhihuPublisher()
    publisher._candidate_page_rules = load_zhihu_page_rules()  # noqa: SLF001
    substages: list[str] = []
    monkeypatch.setattr(bk, "mark_failure_substage", substages.append)

    class Title:
        async def count(self) -> int:
            return 1

        async def is_visible(self) -> bool:
            return True

        async def evaluate(self, _script: str, _value: str) -> str:
            if isinstance(failure, Exception):
                raise failure
            return failure

    page = SimpleNamespace(locator=lambda _selector: Title())

    with pytest.raises(PlatformDownError):
        await publisher._fill_title(page, "完整标题")  # noqa: SLF001

    assert substages == ["title_input_unconfirmed"]


@pytest.mark.asyncio
async def test_desktop_body_uses_trusted_paste_and_clears_clipboard(monkeypatch) -> None:
    publisher = ZhihuPublisher()
    publisher._desktop_execution = True
    operations: list[str] = []

    async def noop(*_args, **_kwargs):
        return None

    class Target:
        async def click(self):
            operations.append("editor_click")

    class Editor:
        locator = Target()

    class Page:
        url = "https://zhuanlan.zhihu.com/write"
        context = SimpleNamespace(grant_permissions=noop)

        class keyboard:
            @staticmethod
            async def press(key):
                operations.append(key)

    async def clipboard(_page, _selector, *, _func=None, _arg=None, **_kwargs):
        operations.append("clipboard_clear" if "writeText('')" in str(_func or _selector) else "clipboard_write")
        return True

    async def forbidden_synthetic(*_args, **_kwargs):
        raise AssertionError("desktop must not dispatch a synthetic paste")

    monkeypatch.setattr(publisher, "_focus_editor", noop)
    monkeypatch.setattr(publisher, "_body_target", lambda _page: asyncio.sleep(0, result=Editor()))
    monkeypatch.setattr(zhihu.bk, "eval_script", clipboard)
    monkeypatch.setattr(zhihu.bk, "synthetic_paste_html", forbidden_synthetic)

    assert await publisher._write_html_only_paste(Page(), "<p>正文</p>")
    assert operations == [
        "clipboard_write", "editor_click", "ControlOrMeta+End",
        "ControlOrMeta+v", "clipboard_clear",
    ]


class FakeZhihuNavigationPage:
    def __init__(self) -> None:
        self.url = "https://zhuanlan.zhihu.com/write"
        self._navigation_handler = None

    def on(self, event, handler):
        assert event == "framenavigated"
        self._navigation_handler = handler

    def remove_listener(self, event, handler):
        assert event == "framenavigated"
        assert self._navigation_handler is handler
        self._navigation_handler = None

    def navigate(self, url, *, main=True):
        if main:
            self.url = url
        if self._navigation_handler:
            self._navigation_handler(SimpleNamespace(
                url=url, parent_frame=None if main else object()
            ))


@pytest.mark.parametrize(
    ("url", "category"),
    [
        ("https://zhuanlan.zhihu.com/write", "editor"),
        ("https://zhuanlan.zhihu.com/p/12345", "article"),
        ("https://www.zhihu.com/signin", "login"),
        ("https://example.invalid/private?token=secret", "other"),
    ],
)
def test_zhihu_post_submit_route_category_is_fixed_enum(url, category):
    assert zhihu._post_submit_route_category(url) == category


@pytest.mark.parametrize(
    ("url", "article_id"),
    [
        ("https://zhuanlan.zhihu.com/p/12345?utm_source=write", "12345"),
        ("https://zhuanlan.zhihu.com/p/12345/", "12345"),
        ("https://example.invalid/p/12345", ""),
        ("https://zhuanlan.zhihu.com/write/p/12345", ""),
        ("https://zhuanlan.zhihu.com/p/12345/other", ""),
    ],
)
def test_zhihu_final_article_receipt_requires_exact_public_route(url, article_id):
    assert zhihu._article_id_from_url(url) == article_id


@pytest.mark.asyncio
async def test_zhihu_desktop_editor_readback_rejects_changed_title_body_and_images() -> None:
    publisher = ZhihuPublisher()
    publisher._body_write_result = SimpleNamespace(dispatched=True)  # noqa: SLF001
    publisher._body_image_source_map = {  # noqa: SLF001
        "https://pic.zhimg.com/uploaded.jpg": "https://source.test/a.jpg"
    }
    article = Article(
        title="测试标题", content="正文 **重点**\n\n![图](https://source.test/a.jpg)",
        inline_images={"https://source.test/a.jpg": "/tmp/a.jpg"},
    )

    class Body:
        html = '<p>正文 <strong>重点</strong></p><img src="https://pic.zhimg.com/uploaded.jpg">'

        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def inner_html(self, **_kwargs):
            return self.html

    body = Body()
    page = SimpleNamespace(locator=lambda selector: body if selector == zhihu._MARKED_BODY_SELECTOR else None)
    await publisher.desktop_validate_editor_content(page, article, "测试标题")
    with pytest.raises(RuntimeError, match="标题"):
        await publisher.desktop_validate_editor_content(page, article, "其他标题")
    body.html = '<p>正文 <strong>替换</strong></p><img src="https://pic.zhimg.com/uploaded.jpg">'
    with pytest.raises(RuntimeError, match="正文或图片"):
        await publisher.desktop_validate_editor_content(page, article, "测试标题")
    body.html = '<p>正文 <strong>重点</strong></p><img src="https://pic.zhimg.com/unmapped.jpg">'
    with pytest.raises(RuntimeError, match="正文或图片"):
        await publisher.desktop_validate_editor_content(page, article, "测试标题")


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("probe", "outcome", "count"),
    [
        (0, "absent", 0),
        (2, "ambiguous", 2),
        (RuntimeError("https://private.invalid/token"), "probe_error", None),
    ],
)
async def test_zhihu_body_selector_failure_logs_safe_visibility(
    monkeypatch, probe, outcome, count
):
    fields = []
    monkeypatch.setattr(zhihu._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    evaluate = AsyncMock(
        side_effect=probe if isinstance(probe, Exception) else None,
        return_value=probe if not isinstance(probe, Exception) else None,
    )
    monkeypatch.setattr(bk, "eval_script", evaluate)
    page = SimpleNamespace(frames=[object()])

    await zhihu._log_body_selector_failure(page, "initial")

    assert fields == [{
        "strategy": f"zhihu_body_initial_{outcome}",
        "frame_count": 1,
        **({"count": count} if count is not None else {}),
    }]
    assert safe_publish_fields(fields[0]) == fields[0]
    evaluate.assert_awaited_once()
    assert evaluate.await_args.kwargs["_arg"] == zhihu._BODY_EDITOR_SELECTOR


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("eligible", "expected", "marker_count"),
    [
        (False, "inspector_rejected_undersized", None),
        (True, "inspector_eligible_after_failure", 0),
    ],
)
async def test_zhihu_unique_body_logs_bounded_resolver_gate(
    monkeypatch, eligible, expected, marker_count,
):
    warning_fields = []
    info_fields = []
    monkeypatch.setattr(
        zhihu._log, "warning",
        lambda *_a, **kw: warning_fields.append(kw["extra"]["fields"]),
    )
    monkeypatch.setattr(
        zhihu._log, "info",
        lambda *_a, **kw: info_fields.append(kw["extra"]["fields"]),
    )
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=1))

    class Candidate:
        is_visible = AsyncMock(return_value=True)

        async def evaluate(self, script, options=None):
            if script == fk._INSPECT_EDITOR_JS:
                assert options == {"tier": "dedicated_compact", "child_frame": False}
                return {"eligible": eligible}
            assert script == zhihu._BODY_INSPECT_REJECTION_JS
            return "undersized"

    class Frame:
        def locator(self, selector):
            if selector == zhihu._BODY_EDITOR_SELECTOR:
                return SimpleNamespace(count=AsyncMock(return_value=1), first=Candidate())
            assert selector == f'[{zhihu._BODY_EDITOR_MARKER}="1"]'
            return SimpleNamespace(count=AsyncMock(return_value=marker_count))

    await zhihu._log_body_selector_failure(SimpleNamespace(frames=[Frame()]), "initial")

    assert warning_fields == [{
        "strategy": "zhihu_body_initial_unique", "frame_count": 1, "count": 1,
    }]
    assert info_fields == [{
        "strategy": f"zhihu_body_resolution_initial_{expected}", "frame_count": 1,
        **({"count": marker_count} if marker_count is not None else {}),
    }]
    assert all(safe_publish_fields(item) == item for item in info_fields)


@pytest.mark.asyncio
async def test_zhihu_rejection_gate_detects_nested_editable_without_body_text():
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
                '<div contenteditable="true"><div class="public-DraftEditor-content" '
                'contenteditable="true" style="width:640px;height:320px">private body</div></div>'
            )
            result = await page.locator(".public-DraftEditor-content").evaluate(
                zhihu._BODY_INSPECT_REJECTION_JS
            )
        finally:
            await browser.close()
    assert result == "nested_editable"


@pytest.mark.asyncio
async def test_zhihu_slow_unique_gate_preserves_original_editor_error(monkeypatch):
    fields = []
    monkeypatch.setattr(zhihu._log, "info", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    monkeypatch.setattr(zhihu._log, "warning", lambda *_a, **_kw: None)
    monkeypatch.setattr(zhihu, "_SELECTOR_PROBE_BUDGET_S", 0.02)
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=1))
    publisher = ZhihuPublisher()
    publisher._resolve_body_editor = AsyncMock(return_value=False)

    async def slow_count():
        await asyncio.sleep(1)

    class Frame:
        def locator(self, _selector):
            return SimpleNamespace(count=slow_count)

    with pytest.raises(PlatformDownError, match="Draft.js 编辑器未出现"):
        await asyncio.wait_for(
            publisher._fill_body(
                SimpleNamespace(frames=[Frame()]), Article(title="标题", content="正文")
            ),
            timeout=0.2,
        )
    assert fields == [{
        "strategy": "zhihu_body_resolution_initial_probe_error", "frame_count": 1,
    }]


@pytest.mark.asyncio
async def test_zhihu_missing_body_probes_before_write_and_stops(monkeypatch):
    fields = []
    monkeypatch.setattr(zhihu._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    publisher = ZhihuPublisher()
    publisher._resolve_body_editor = AsyncMock(return_value=False)
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=0))
    page = SimpleNamespace(frames=[object()])

    with pytest.raises(PlatformDownError, match="Draft.js 编辑器未出现"):
        await publisher._fill_body(page, Article(title="标题", content="正文"))

    publisher._resolve_body_editor.assert_awaited_once_with(page, timeout=20.0)
    assert fields == [{
        "strategy": "zhihu_body_initial_absent", "frame_count": 1, "count": 0,
    }]


@pytest.mark.asyncio
async def test_zhihu_slow_probe_keeps_original_editor_error(monkeypatch):
    fields = []
    monkeypatch.setattr(zhihu._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    monkeypatch.setattr(zhihu, "_SELECTOR_PROBE_BUDGET_S", 0.02)
    publisher = ZhihuPublisher()
    publisher._resolve_body_editor = AsyncMock(return_value=False)

    async def slow_probe(*_args, **_kwargs):
        await asyncio.sleep(1)

    evaluate = AsyncMock(side_effect=slow_probe)
    monkeypatch.setattr(bk, "eval_script", evaluate)
    page = SimpleNamespace(frames=[object()])

    with pytest.raises(PlatformDownError, match="Draft.js 编辑器未出现"):
        await asyncio.wait_for(
            publisher._fill_body(page, Article(title="标题", content="正文")), timeout=0.2,
        )

    evaluate.assert_awaited_once()
    assert fields == [{"strategy": "zhihu_body_initial_probe_error", "frame_count": 1}]


@pytest.mark.asyncio
async def test_zhihu_excess_frames_do_not_probe_partial_page(monkeypatch):
    fields = []
    monkeypatch.setattr(zhihu._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    evaluate = AsyncMock(side_effect=AssertionError("frame scan must be skipped"))
    monkeypatch.setattr(bk, "eval_script", evaluate)
    frames = [object()] * (zhihu._SELECTOR_PROBE_MAX_FRAMES + 1)

    await zhihu._log_body_selector_failure(SimpleNamespace(frames=frames), "initial")

    evaluate.assert_not_awaited()
    assert fields == [{"strategy": "zhihu_body_initial_probe_error", "frame_count": len(frames)}]


def _write_result(html: str, *, preserved: bool = True) -> bk.BodyWriteResult:
    expected = bk.summarize_html_structure(html)
    actual = expected if preserved else bk.StructureSummary(text_length=expected.text_length)
    return bk.BodyWriteResult(
        mode="synthetic_html_paste",
        capability="rich",
        expected_structure=expected,
        actual_structure=actual,
        format_preserved=preserved,
        dispatched=True,
        reason="" if preserved else "format_structure_mismatch",
    )


def _editor(
    root: object, *, priority: str = "dedicated", locator: object | None = None,
) -> fk.DetectedEditor:
    return fk.DetectedEditor(
        kind="contenteditable",
        selector=zhihu._MARKED_BODY_SELECTOR,  # noqa: SLF001
        priority=priority,
        frame_scope="main",
        tag_name="div",
        locator=locator if locator is not None else object(),
        root=root,
    )


_RICH_MARKDOWN = (
    "## 小标题\n\n正文 **重点**\n\n- 甲\n- 乙\n\n> 引用\n\n"
    "```js\nconst answer = 42;\n```"
)
_ORIGIN_IMAGE = "https://origin.example/body.jpg"
_CDN_IMAGE = "https://pic1.zhimg.com/body.jpg"


def _draft_fixture(contents: str) -> str:
    """Representative DOM emitted by Zhihu's Draft.js editor after reload."""
    return f"""
    <style>.public-DraftEditor-content{{width:640px;min-height:320px}}</style>
    <div class="DraftEditor-root" aria-label="文章正文编辑器">
      <div class="public-DraftEditor-content" contenteditable="true" role="textbox">
        <div data-contents="true">{contents}</div>
      </div>
    </div>
    """


_COMPLETE_DRAFT_CONTENTS = f"""
  <h2 data-block="true"><div><span>小标题</span></div></h2>
  <div data-block="true"><div><span>正文 </span><span style="font-weight:700">重点</span></div></div>
  <ul><li data-block="true"><div><span>甲</span></div></li>
      <li data-block="true"><div><span>乙</span></div></li></ul>
  <blockquote data-block="true"><div><span>引用</span></div></blockquote>
  <pre data-block="true"><code>const answer = 42;</code></pre>
  <figure data-block="true"><img src="{_CDN_IMAGE}" alt="配图"></figure>
"""


@pytest.mark.asyncio
async def test_zhihu_multiple_quote_blocks_match_draftjs_without_losing_structure() -> None:
    article = Article(
        title="测试", content="普通甲\n\n普通乙\n\n> 引用甲\n\n> 引用乙\n\n> 引用丙"
    )
    markup = (
        '<div data-block="true"><span>普通甲</span></div>'
        '<div data-block="true"><span>普通乙</span></div>'
        '<blockquote data-block="true"><span>引用甲</span></blockquote>'
        '<blockquote data-block="true"><span>引用乙</span></blockquote>'
        '<blockquote data-block="true"><span>引用丙</span></blockquote>'
    )

    class Body:
        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def inner_html(self, **_kwargs):
            return markup

    page = SimpleNamespace(locator=lambda _selector: Body())
    state, actual = await ZhihuPublisher()._body_readback_state(page, article)
    expected = zhihu._expected_desktop_body_structure(article.content, {})
    assert state == "matched"
    assert (expected.paragraph, actual.paragraph) == (2, 2)
    assert (expected.blockquote, actual.blockquote) == (3, 3)
    assert bk.format_structure_preserved(expected, actual, "rich")


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("image_markup", "expected_state", "actual_images"),
    [
        ("", "structure_mismatch", 0),
        ('<figure data-block="true"><img src="https://pic1.zhimg.com/body.jpg"></figure>',
         "matched", 1),
    ],
)
async def test_zhihu_two_quotes_and_one_body_image_readback(
    image_markup: str, expected_state: str, actual_images: int,
) -> None:
    source = "https://fixture.invalid/body.jpg"
    article = Article(
        title="Fixture", content=(
            "## H\n\nP\n\n> Q1\n\n> Q2\n\n![image](" + source + ")"
        ),
        inline_images={source: "/tmp/body.jpg"},
    )
    markup = (
        '<h2 data-block="true">H</h2>'
        '<div data-block="true">P</div>'
        '<blockquote data-block="true">Q1</blockquote>'
        '<blockquote data-block="true">Q2</blockquote>' + image_markup
    )

    class Body:
        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def inner_html(self, **_kwargs):
            return markup

    publisher = ZhihuPublisher()
    publisher._body_image_source_map = {  # noqa: SLF001
        "https://pic1.zhimg.com/body.jpg": source,
    }
    state, actual = await publisher._body_readback_state(  # noqa: SLF001
        SimpleNamespace(locator=lambda _selector: Body()), article,
    )
    expected = zhihu._expected_desktop_body_structure(  # noqa: SLF001
        article.content, article.inline_images,
    )

    assert state == expected_state
    assert bk.text_coverage(expected, actual) == 1.0
    assert (expected.heading, expected.paragraph, expected.blockquote, expected.image) == (
        1, 1, 2, 1,
    )
    assert (actual.heading, actual.paragraph, actual.blockquote, actual.image) == (
        1, 1, 2, actual_images,
    )
    assert bk.format_structure_preserved(expected, actual, "rich") is (actual_images == 1)


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("quote_markup", "state"),
    [
        ('<blockquote data-block="true">甲乙</blockquote>', "quote_mismatch"),
        (
            '<blockquote data-block="true"><p>甲</p><p>乙</p></blockquote>',
            "matched",
        ),
        (
            '<blockquote><div data-block="true">甲</div>'
            '<div data-block="true">乙</div></blockquote>',
            "matched",
        ),
    ],
)
async def test_zhihu_quote_internal_paragraph_boundaries_are_preserved(
    quote_markup: str, state: str,
) -> None:
    article = Article(title="测试", content="> 甲\n>\n> 乙")

    class Body:
        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def inner_html(self, **_kwargs):
            return quote_markup

    page = SimpleNamespace(locator=lambda _selector: Body())
    observed, _actual = await ZhihuPublisher()._body_readback_state(page, article)
    assert observed == state


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("markup", "state"),
    [
        (
            '<div data-block="true">普通甲普通乙</div>'
            '<blockquote data-block="true">引用甲</blockquote>'
            '<blockquote data-block="true">引用乙</blockquote>',
            "paragraph_mismatch",
        ),
        (
            '<div data-block="true">普通甲</div>'
            '<div data-block="true">普通乙</div>'
            '<div data-block="true">引用甲</div>'
            '<div data-block="true">引用乙</div>',
            "quote_mismatch",
        ),
        (
            '<div data-block="true">普通甲</div>'
            '<div data-block="true">普通乙</div>'
            '<blockquote data-block="true">引用甲</blockquote>',
            "text_mismatch",
        ),
        (
            '<div data-block="true">普通乙</div>'
            '<div data-block="true">普通甲</div>'
            '<blockquote data-block="true">引用甲</blockquote>'
            '<blockquote data-block="true">引用乙</blockquote>',
            "text_mismatch",
        ),
    ],
)
async def test_zhihu_quote_readback_still_rejects_real_content_or_structure_changes(
    markup: str, state: str,
) -> None:
    article = Article(
        title="测试", content="普通甲\n\n普通乙\n\n> 引用甲\n\n> 引用乙"
    )

    class Body:
        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def inner_html(self, **_kwargs):
            return markup

    page = SimpleNamespace(locator=lambda _selector: Body())
    observed, _actual = await ZhihuPublisher()._body_readback_state(page, article)
    assert observed == state


def test_quote_paragraph_normalization_is_zhihu_opt_in() -> None:
    html = "<blockquote><p>引用</p></blockquote>"
    generic = bk.summarize_html_structure(html)
    normalized = bk.summarize_html_structure(html, normalize_quote_paragraphs=True)
    assert (generic.paragraph, normalized.paragraph) == (1, 0)
    assert generic.blockquote_fingerprint == normalized.blockquote_fingerprint


def test_zhihu_markdown_renderer_preserves_full_rich_contract() -> None:
    html = zhihu._render_markdown_to_html(  # noqa: SLF001 - focused adapter contract
        "## 标题\n\n正文 **重点**\n\n- 甲\n- 乙\n\n> 引用\n\n"
        "| 列一 | 列二 |\n| --- | --- |\n| A | B |"
    )

    summary = bk.summarize_html_structure(html)
    assert summary.heading == 1
    assert summary.bold == 1
    assert summary.list_item == 2
    assert summary.blockquote == 1
    assert summary.table == 1


def test_zhihu_fragment_summary_preserves_exact_rich_fingerprints() -> None:
    fragments = [
        '<h2>小标题</h2><p>普通段落</p>',
        '<p><strong>重点一</strong>和<strong>重点二</strong></p>',
        '<img alt="相同说明" src="https://img.example/first.jpg">',
        '<img alt="相同说明" src="https://img.example/second.jpg">',
        '<p><a href="https://example.com/target?a=1#ignored">链接</a></p>',
    ]

    expected = bk.summarize_html_structure("".join(fragments))
    actual = zhihu._sum_structures(fragments)  # noqa: SLF001

    assert actual == expected
    assert actual.paragraph == 3
    assert actual.heading_level_fingerprint
    assert actual.paragraph_fingerprint
    assert actual.bold_fingerprint
    assert actual.image_order_fingerprint
    assert actual.link_target_fingerprint
    assert bk.format_structure_preserved(expected, actual, "rich") is True


@pytest.mark.parametrize(
    "damaged_html",
    [
        # Heading level changed.
        '<h6>小标题</h6><p>普通段落</p>'
        '<p><strong>重点一</strong>和<strong>重点二</strong></p>'
        '<img alt="相同说明" src="https://img.example/first.jpg">'
        '<img alt="相同说明" src="https://img.example/second.jpg">'
        '<p><a href="https://example.com/target?a=1">链接</a></p>',
        # Paragraph boundary collapsed while visible text stays unchanged.
        '<h2>小标题</h2><p>普通段落重点一和重点二</p>'
        '<img alt="相同说明" src="https://img.example/first.jpg">'
        '<img alt="相同说明" src="https://img.example/second.jpg">'
        '<p><a href="https://example.com/target?a=1">链接</a></p>',
        # Bold ranges merged while the visible text stays unchanged.
        '<h2>小标题</h2><p>普通段落</p>'
        '<p><strong>重点一和重点二</strong></p>'
        '<img alt="相同说明" src="https://img.example/first.jpg">'
        '<img alt="相同说明" src="https://img.example/second.jpg">'
        '<p><a href="https://example.com/target?a=1">链接</a></p>',
        # Images with duplicate alt text were swapped.
        '<h2>小标题</h2><p>普通段落</p>'
        '<p><strong>重点一</strong>和<strong>重点二</strong></p>'
        '<img alt="相同说明" src="https://img.example/second.jpg">'
        '<img alt="相同说明" src="https://img.example/first.jpg">'
        '<p><a href="https://example.com/target?a=1">链接</a></p>',
        # Link label is unchanged but its target changed.
        '<h2>小标题</h2><p>普通段落</p>'
        '<p><strong>重点一</strong>和<strong>重点二</strong></p>'
        '<img alt="相同说明" src="https://img.example/first.jpg">'
        '<img alt="相同说明" src="https://img.example/second.jpg">'
        '<p><a href="https://evil.example/target?a=1">链接</a></p>',
    ],
)
def test_zhihu_fragment_summary_rejects_exact_rich_damage(
    damaged_html: str,
) -> None:
    expected = zhihu._sum_structures(  # noqa: SLF001
        [
            '<h2>小标题</h2><p>普通段落</p>',
            '<p><strong>重点一</strong>和<strong>重点二</strong></p>',
            '<img alt="相同说明" src="https://img.example/first.jpg">',
            '<img alt="相同说明" src="https://img.example/second.jpg">',
            '<p><a href="https://example.com/target?a=1">链接</a></p>',
        ]
    )
    actual = bk.summarize_html_structure(damaged_html)

    assert bk.format_structure_preserved(expected, actual, "rich") is False


def test_zhihu_cdn_mapping_preserves_authoritative_image_order() -> None:
    expected = zhihu._sum_structures(  # noqa: SLF001
        [
            '<p>正文</p>',
            '<img src="https://origin.example/first.jpg">',
            '<img src="https://origin.example/second.jpg">',
        ]
    )
    source_map = {
        "https://pic1.zhimg.com/first.jpg": "https://origin.example/first.jpg",
        "https://pic1.zhimg.com/second.jpg": "https://origin.example/second.jpg",
    }

    actual = zhihu._summarize_mapped_body(  # noqa: SLF001
        '<p>正文</p>'
        '<img alt="相同说明" src="https://pic1.zhimg.com/first.jpg?token=one">'
        '<img alt="相同说明" src="https://pic1.zhimg.com/second.jpg?token=two">',
        source_map,
    )

    assert actual.image_order_fingerprint == expected.image_order_fingerprint
    assert bk.format_structure_preserved(expected, actual, "rich") is True


def test_zhihu_cdn_mapping_rejects_reordered_or_unmapped_images() -> None:
    expected = zhihu._sum_structures(  # noqa: SLF001
        [
            '<p>正文</p>',
            '<img src="https://origin.example/first.jpg">',
            '<img src="https://origin.example/second.jpg">',
        ]
    )
    source_map = {
        "https://pic1.zhimg.com/first.jpg": "https://origin.example/first.jpg",
        "https://pic1.zhimg.com/second.jpg": "https://origin.example/second.jpg",
    }
    reordered = zhihu._summarize_mapped_body(  # noqa: SLF001
        '<p>正文</p>'
        '<img alt="相同说明" src="https://pic1.zhimg.com/second.jpg">'
        '<img alt="相同说明" src="https://pic1.zhimg.com/first.jpg">',
        source_map,
    )
    unmapped = zhihu._summarize_mapped_body(  # noqa: SLF001
        '<p>正文</p>'
        '<img alt="相同说明" src="https://pic1.zhimg.com/first.jpg">'
        '<img alt="相同说明" src="https://pic1.zhimg.com/unknown.jpg">',
        source_map,
    )

    assert bk.format_structure_preserved(expected, reordered, "rich") is False
    assert unmapped.image_order_fingerprint == ""
    assert bk.format_structure_preserved(expected, unmapped, "rich") is False


@pytest.mark.asyncio
@pytest.mark.parametrize("priority", ["dedicated", "dom_fallback"])
async def test_zhihu_resolver_accepts_dedicated_then_detector_fallback(
    monkeypatch, priority: str
) -> None:
    publisher = ZhihuPublisher()
    resolved = _editor(object(), priority=priority)
    resolver = AsyncMock(return_value=resolved)
    monkeypatch.setattr(fk, "resolve_body_editor", resolver)

    assert await publisher._resolve_body_editor(object(), timeout=7.0) is True  # noqa: SLF001
    assert publisher._body_editor is resolved  # noqa: SLF001
    resolver.assert_awaited_once_with(
        ANY,
        (zhihu._BODY_EDITOR_SELECTOR,),  # noqa: SLF001
        timeout=7.0,
        marker="data-geo-zhihu-body",
        compact_dedicated_selectors=zhihu._BODY_EDITOR_SELECTORS,  # noqa: SLF001
    )


@pytest.mark.asyncio
async def test_zhihu_body_target_keeps_live_marker_without_reacquiring(monkeypatch) -> None:
    publisher = ZhihuPublisher()
    original = _editor(object())
    publisher._body_editor = original  # noqa: SLF001
    resolver = AsyncMock()
    publisher._resolve_body_editor = resolver  # noqa: SLF001
    probe = AsyncMock(return_value=True)
    monkeypatch.setattr(bk, "eval_script", probe)

    assert await publisher._body_target(object()) is original  # noqa: SLF001
    resolver.assert_not_awaited()
    assert probe.await_args.kwargs["_arg"] == zhihu._MARKED_BODY_SELECTOR  # noqa: SLF001


@pytest.mark.asyncio
async def test_zhihu_body_target_reacquires_replaced_spa_node_once(monkeypatch) -> None:
    publisher = ZhihuPublisher()
    publisher._body_editor = _editor(object())  # noqa: SLF001
    replacement = _editor(object())
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=False))

    async def resolve(_page, *, timeout: float) -> bool:
        assert timeout == 0.0
        publisher._body_editor = replacement  # noqa: SLF001
        return True

    resolver = AsyncMock(side_effect=resolve)
    publisher._resolve_body_editor = resolver  # noqa: SLF001

    assert await publisher._body_target(object()) is replacement  # noqa: SLF001
    resolver.assert_awaited_once()


@pytest.mark.asyncio
async def test_zhihu_body_target_fails_when_reacquire_is_ambiguous(monkeypatch) -> None:
    publisher = ZhihuPublisher()
    publisher._body_editor = _editor(object())  # noqa: SLF001
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=False))
    resolver = AsyncMock(return_value=False)
    publisher._resolve_body_editor = resolver  # noqa: SLF001

    with pytest.raises(PlatformDownError, match="无法安全重新定位"):
        await publisher._body_target(object())  # noqa: SLF001
    resolver.assert_awaited_once()


@pytest.mark.asyncio
async def test_zhihu_body_target_reacquires_replaced_dom_without_reading_body() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(_draft_fixture("<div data-block='true'>正文</div>"))
            publisher = ZhihuPublisher()
            assert await publisher._resolve_body_editor(page, timeout=0.0)  # noqa: SLF001
            original = publisher._body_editor  # noqa: SLF001

            await page.locator(".DraftEditor-root").evaluate(
                """el => {
                    const replacement = el.cloneNode(true);
                    replacement.querySelector('[data-geo-zhihu-body]')
                        .removeAttribute('data-geo-zhihu-body');
                    el.replaceWith(replacement);
                }"""
            )
            replacement = await publisher._body_target(page)  # noqa: SLF001
            assert replacement is not original
            assert await page.locator(zhihu._MARKED_BODY_SELECTOR).count() == 1  # noqa: SLF001

            await page.locator(".DraftEditor-root").evaluate("el => el.remove()")
            with pytest.raises(PlatformDownError, match="无法安全重新定位"):
                await publisher._body_target(page)  # noqa: SLF001
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_zhihu_image_identity_uses_body_cdn_attribute_after_data_preview() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(_draft_fixture(
                '<figure><img src="data:image/png;base64,AA" '
                'data-original="https://pic1.zhimg.com/body.jpg"></figure>'
                '<figure><img src="data:image/png;base64,BB" '
                'data-original="https://pic1.zhimg.com/other.jpg" '
                'data-actual-src="https://pic2.zhimg.com/ambiguous.jpg"></figure>'
            ))
            publisher = ZhihuPublisher()
            assert await publisher._resolve_body_editor(page, timeout=0.0)  # noqa: SLF001
            assert await publisher._uploaded_image_sources(page) == [  # noqa: SLF001
                "https://pic1.zhimg.com/body.jpg"
            ]
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_zhihu_temporary_image_timeout_stops_before_final(monkeypatch) -> None:
    publisher = ZhihuPublisher()
    publisher._uploaded_image_sources = AsyncMock(return_value=[])  # noqa: SLF001
    publisher._body_target = AsyncMock(return_value=_editor(object()))  # noqa: SLF001
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=True))
    substages = []
    monkeypatch.setattr(bk, "mark_failure_substage", substages.append)

    with pytest.raises(PlatformDownError, match="没出现新的 CDN 图"):
        await publisher._wait_image_uploaded(object(), [], 0)  # noqa: SLF001

    assert substages == ["image_source_temporary"]




@pytest.mark.asyncio
async def test_zhihu_unsafe_or_missing_editor_fails_before_body_write(
    monkeypatch,
) -> None:
    publisher = ZhihuPublisher()
    monkeypatch.setattr(fk, "resolve_body_editor", AsyncMock(return_value=None))
    execute = AsyncMock()
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)

    with pytest.raises(PlatformDownError, match="编辑器未出现"):
        await publisher._fill_body(  # noqa: SLF001
            object(), Article(title="标题", content="正文")
        )

    execute.assert_not_awaited()






@pytest.mark.asyncio
async def test_zhihu_plain_body_mode_fails_closed_without_typing() -> None:
    publisher = ZhihuPublisher()
    publisher.body_mode = zhihu._BODY_MODE_PLAIN  # noqa: SLF001
    publisher._type_plain = AsyncMock()  # noqa: SLF001

    with pytest.raises(PlatformDownError, match="禁止使用纯文本模式"):
        await publisher._fill_body(  # noqa: SLF001
            object(), Article(title="标题", content="## 小标题\n\n正文")
        )

    publisher._type_plain.assert_not_awaited()  # noqa: SLF001


@pytest.mark.asyncio
async def test_zhihu_whole_body_gate_rejects_partial_or_structure_loss(monkeypatch) -> None:
    publisher = ZhihuPublisher()
    monkeypatch.setattr(
        fk, "resolve_body_editor", AsyncMock(return_value=_editor(object()))
    )
    expected = bk.summarize_html_structure("<h2>标题</h2><p><strong>正文</strong></p>")
    actual = bk.summarize_html_structure("<p>标题正文</p>")

    async def exhausted(**kwargs):
        assert [path.strategy for path in kwargs["strategies"]] == [
            "clipboard_html",
        ]
        return bk.BodyWriteResult(
            strategy="clipboard_html",
            capability="rich",
            expected_structure=expected,
            actual_structure=actual,
            format_preserved=False,
            reason="format_repair_exhausted",
        )

    monkeypatch.setattr(bk, "execute_body_write_repair", exhausted)

    with pytest.raises(
        FormatRepairExhaustedError, match="正文粘贴未确认"
    ) as raised:
        await publisher._fill_body(  # noqa: SLF001
            object(),
            Article(
                title="测试",
                content=(
                    "## 标题\n\n正文 **重点**\n\n- 甲\n- 乙\n\n> 引用\n\n"
                    "| 列一 | 列二 |\n| --- | --- |\n| A | B |"
                ),
            ),
        )
    assert raised.value.format_validation["expected_structure"]["heading"] == 1
    assert raised.value.format_validation["actual_structure"]["heading"] == 0


@pytest.mark.asyncio
async def test_zhihu_pastes_once_without_draft_action(monkeypatch) -> None:
    publisher = ZhihuPublisher()
    root = object()
    resolver = AsyncMock(return_value=_editor(root))

    async def execute(**kwargs):
        assert "save_draft" not in kwargs
        assert "reload_draft" not in kwargs
        paths = kwargs["strategies"]
        assert [path.strategy for path in paths] == ["clipboard_html"]
        expected = paths[0].summarize_expected(kwargs["authoritative_source"])
        return bk.BodyWriteResult(
            strategy="clipboard_html", capability="rich",
            expected_structure=expected, actual_structure=expected,
            text_coverage=1.0, format_preserved=True, dispatched=True,
            draft_reloaded=False,
        )

    monkeypatch.setattr(fk, "resolve_body_editor", resolver)
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)
    publisher._body_readback_state = AsyncMock(  # noqa: SLF001
        return_value=("matched", bk.summarize_html_structure("<p>正文</p>"))
    )
    uploaded = await publisher._fill_body(  # noqa: SLF001
        object(), Article(title="测试", content="## 小标题\n\n正文 **重点**")
    )
    assert uploaded == 0
    assert publisher._body_write_result.draft_reloaded is False  # noqa: SLF001
    assert publisher._body_editor.root is root  # noqa: SLF001
    resolver.assert_awaited_once()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("markup", "failure_stage", "failure_substage", "coverage"),
    [
        ('<div data-block="true"><span></span></div>', "readback.zhihu.empty", "zhihu_readback_empty", 0.0),
        ("<p>含敏感</p>", "readback.zhihu.text_mismatch", "zhihu_readback_text_mismatch", 3 / 8),
        ("<div>含敏感原文的正文</div>", "readback.zhihu.paragraph_mismatch", "zhihu_readback_paragraph_mismatch", 1.0),
        ("<p><strong>含敏感原文的正文</strong></p>", "readback.zhihu.structure_mismatch", "zhihu_readback_structure_mismatch", 1.0),
    ],
)
async def test_zhihu_dispatched_paste_with_failed_readback_stops_without_retry(
    monkeypatch, markup: str, failure_stage: str, failure_substage: str,
    coverage: float,
) -> None:
    publisher = ZhihuPublisher()
    publisher._resolve_body_editor = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._clear_body_for_repair = AsyncMock()  # noqa: SLF001
    paste = AsyncMock(return_value=True)
    publisher._write_html_only_paste = paste  # noqa: SLF001

    class EmptyBody:
        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def inner_html(self, **_kwargs):
            return markup

    page = SimpleNamespace(locator=lambda selector: EmptyBody())
    article = Article(title="标题", content="含敏感原文的正文")
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(FormatRepairExhaustedError) as raised:
            await publisher._fill_body(page, article)  # noqa: SLF001
        assert trace.failure_substage == failure_substage
    finally:
        bk.clear_pre_submit_trace()

    paste.assert_awaited_once()
    assert raised.value.format_validation["failure_stage"] == failure_stage
    assert raised.value.format_validation["text_coverage"] == pytest.approx(coverage)
    persisted = _format_validation_from_failure(raised.value, publisher, "zhihu")
    assert persisted is not None
    assert persisted.text_coverage == pytest.approx(coverage)
    assert "含敏感原文" not in str(raised.value)
    assert "含敏感原文" not in str(raised.value.format_validation)


@pytest.mark.asyncio
async def test_zhihu_lost_quote_format_emits_fixed_diagnostic_without_retry() -> None:
    publisher = ZhihuPublisher()
    publisher._resolve_body_editor = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._clear_body_for_repair = AsyncMock()  # noqa: SLF001
    paste = AsyncMock(return_value=True)
    publisher._write_html_only_paste = paste  # noqa: SLF001

    class Body:
        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def inner_html(self, **_kwargs):
            return '<div data-block="true">普通</div><div data-block="true">引用</div>'

    page = SimpleNamespace(locator=lambda _selector: Body())
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(FormatRepairExhaustedError) as raised:
            await publisher._fill_body(  # noqa: SLF001
                page, Article(title="测试", content="普通\n\n> 引用")
            )
        assert trace.failure_substage == "zhihu_readback_quote_mismatch"
    finally:
        bk.clear_pre_submit_trace()

    paste.assert_awaited_once()
    assert raised.value.format_validation["failure_stage"] == "readback.zhihu.quote_mismatch"
    assert raised.value.format_validation["text_coverage"] == 1.0
    persisted = _format_validation_from_failure(raised.value, publisher, "zhihu")
    assert persisted is not None and persisted.text_coverage == 1.0


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("readback_state", "failure_substage"),
    [
        ("marker_unavailable", "zhihu_readback_marker_unavailable"),
        ("read_error", "zhihu_readback_error"),
    ],
)
async def test_zhihu_readback_unavailable_stops_after_single_paste(
    monkeypatch, readback_state: str, failure_substage: str,
) -> None:
    publisher = ZhihuPublisher()
    publisher._resolve_body_editor = AsyncMock(return_value=True)
    publisher._clear_body_for_repair = AsyncMock()
    paste = AsyncMock(return_value=True)
    publisher._write_html_only_paste = paste
    publisher._body_readback_state = AsyncMock(
        return_value=(readback_state, bk.StructureSummary())
    )
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(FormatRepairExhaustedError):
            await publisher._fill_body(object(), Article(title="测试", content="正文"))
        assert trace.failure_substage == failure_substage
        paste.assert_awaited_once()
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("html", "expected"),
    [
        ("<p>正文</p>", "matched"),
        ("<p>替换内容</p>", "text_mismatch"),
        ("<p>正文</p><p>额外段落</p>", "text_mismatch"),
        ("<div>正文</div>", "paragraph_mismatch"),
        ("<p></p>", "empty"),
    ],
)
async def test_zhihu_marked_body_readback_requires_exact_structure(
    html: str, expected: str,
) -> None:
    class Body:
        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def inner_html(self, **_kwargs):
            return html

    publisher = ZhihuPublisher()
    state, _actual = await publisher._body_readback_state(  # noqa: SLF001
        SimpleNamespace(locator=lambda selector: Body()),
        Article(title="标题", content="正文"),
    )
    assert state == expected


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("content", "markup", "expected_state", "expected_paragraphs", "actual_paragraphs"),
    [
        (
            "甲\n\n乙",
            '<div data-block="true">甲</div><div data-block="true">乙</div>',
            "matched", 2, 2,
        ),
        (
            "甲\n\n乙",
            '<div data-block="true">甲</div><div data-block="true"></div>'
            '<div data-block="true">乙</div>',
            "paragraph_mismatch", 2, 3,
        ),
        (
            "甲\n\n乙",
            '<div data-block="true">甲乙</div>',
            "paragraph_mismatch", 2, 1,
        ),
        (
            "甲\n\n![图](/synthetic/a.png)\n\n乙",
            '<div data-block="true">甲</div>'
            '<figure><img src="https://cdn.example.invalid/a.png"></figure>'
            '<div data-block="true">乙</div>',
            "matched", 2, 2,
        ),
        (
            "甲\n\n![图](/synthetic/a.png)\n\n乙",
            '<div data-block="true">甲</div><div data-block="true"></div>'
            '<figure><img src="https://cdn.example.invalid/a.png"></figure>'
            '<div data-block="true">乙</div>',
            "paragraph_mismatch", 2, 3,
        ),
    ],
)
async def test_zhihu_synthetic_draft_blocks_keep_paragraph_boundary_gate(
    content: str, markup: str, expected_state: str,
    expected_paragraphs: int, actual_paragraphs: int,
) -> None:
    class Body:
        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def inner_html(self, **_kwargs):
            return markup

    publisher = ZhihuPublisher()
    publisher._body_image_source_map = {  # noqa: SLF001
        "https://cdn.example.invalid/a.png": "/synthetic/a.png",
    }
    article = Article(
        title="合成标题", content=content,
        inline_images={"/synthetic/a.png": "/synthetic/local-a.png"},
    )
    state, actual = await publisher._body_readback_state(  # noqa: SLF001
        SimpleNamespace(locator=lambda _selector: Body()), article,
    )
    expected = zhihu._expected_desktop_body_structure(  # noqa: SLF001
        content, article.inline_images,
    )
    assert bk.text_coverage(expected, actual) == 1.0
    assert (expected.paragraph, actual.paragraph) == (
        expected_paragraphs, actual_paragraphs,
    )
    assert state == expected_state


@pytest.mark.asyncio
async def test_zhihu_failed_first_write_stops_without_second_dispatch(monkeypatch) -> None:
    publisher = ZhihuPublisher()
    publisher._resolve_body_editor = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._clear_body_for_repair = AsyncMock()  # noqa: SLF001
    publisher._write_html_only_paste = AsyncMock(return_value=False)  # noqa: SLF001
    with pytest.raises(FormatRepairExhaustedError) as raised:
        await publisher._fill_body(  # noqa: SLF001
            object(), Article(title="测试", content="## 小标题\n\n正文 **重点**")
        )
    assert raised.value.format_validation["failure_stage"] == "write.zhihu.paste_dispatch.other"
    publisher._write_html_only_paste.assert_awaited_once()  # noqa: SLF001


@pytest.mark.asyncio
async def test_zhihu_blank_probe_failure_reports_fixed_stage_without_paste(monkeypatch) -> None:
    publisher = ZhihuPublisher()

    async def resolve(_page, **_kwargs):
        publisher._body_editor = _editor(object())  # noqa: SLF001
        return True

    publisher._resolve_body_editor = resolve  # noqa: SLF001
    publisher._write_html_only_paste = AsyncMock()  # noqa: SLF001
    monkeypatch.setattr(bk, "eval_script", AsyncMock(side_effect=[True, "probe_error"]))

    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(FormatRepairExhaustedError) as raised:
            await publisher._fill_body(  # noqa: SLF001
                object(), Article(title="测试", content="## 小标题\n\n正文 **重点**")
            )
        assert trace.failure_substage == "zhihu_blank_probe"
    finally:
        bk.clear_pre_submit_trace()

    assert raised.value.format_validation["failure_stage"] == "clear.zhihu.blank_probe"
    publisher._write_html_only_paste.assert_not_awaited()  # noqa: SLF001


@pytest.mark.asyncio
async def test_zhihu_rejects_restored_draft_that_cannot_be_cleared(monkeypatch) -> None:
    publisher = ZhihuPublisher()
    press = AsyncMock()
    publisher._body_editor = _editor(  # noqa: SLF001
        object(), locator=SimpleNamespace(press=press),
    )
    monkeypatch.setattr(
        bk, "eval_script", AsyncMock(side_effect=[
            True, "nonempty", "heading_text_multi", "nonempty",
            "heading_blank_single", "block",
        ])
    )
    fields = []
    monkeypatch.setattr(
        zhihu._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]),
    )

    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="清空后无法核验"):
            await publisher._clear_body_for_repair(object())  # noqa: SLF001
        assert trace.failure_substage == "zhihu_draft_clear_verify"
    finally:
        bk.clear_pre_submit_trace()
    assert [call.args[0] for call in press.await_args_list] == [
        "ControlOrMeta+A", "Backspace",
    ]
    assert fields == [
        {"strategy": "zhihu_clear_verify_heading_text_multi_heading_blank_single"},
        {"strategy": "zhihu_empty_probe_block"},
    ]
    assert publisher._body_clear_diagnostic == {  # noqa: SLF001
        "phase": "verify",
        "before": "heading_text_multi",
        "after": "heading_blank_single",
        "rejection": "block",
    }
    assert all(safe_publish_fields(item) == item for item in fields)


@pytest.mark.asyncio
async def test_zhihu_provably_empty_editor_skips_destructive_clear(monkeypatch) -> None:
    publisher = ZhihuPublisher()
    publisher._body_editor = _editor(object())  # noqa: SLF001
    evaluate = AsyncMock(side_effect=[True, "empty"])
    monkeypatch.setattr(bk, "eval_script", evaluate)

    await publisher._clear_body_for_repair(object())  # noqa: SLF001

    assert evaluate.await_count == 2
    assert evaluate.await_args.kwargs["_func"] == zhihu._BODY_EMPTY_STATE_JS  # noqa: SLF001
    assert "execCommand" not in evaluate.await_args.kwargs["_func"]


@pytest.mark.asyncio
async def test_zhihu_nonempty_draft_requires_clear_and_empty_readback(monkeypatch) -> None:
    publisher = ZhihuPublisher()
    press = AsyncMock()
    publisher._body_editor = _editor(  # noqa: SLF001
        object(), locator=SimpleNamespace(press=press),
    )
    evaluate = AsyncMock(side_effect=[
        True, "nonempty", "unstyled_text_single", "empty",
    ])
    monkeypatch.setattr(bk, "eval_script", evaluate)

    await publisher._clear_body_for_repair(object())  # noqa: SLF001

    assert evaluate.await_count == 4
    assert [call.args[0] for call in press.await_args_list] == [
        "ControlOrMeta+A", "Backspace",
    ]
    assert evaluate.await_args.kwargs["_func"] == zhihu._BODY_EMPTY_STATE_JS  # noqa: SLF001


@pytest.mark.asyncio
@pytest.mark.parametrize("phase", ["select", "delete"])
async def test_zhihu_clear_key_error_logs_only_fixed_categories(
    monkeypatch, phase: str,
) -> None:
    publisher = ZhihuPublisher()
    press = AsyncMock(side_effect=(
        [RuntimeError("private title")]
        if phase == "select" else [None, RuntimeError("private title")]
    ))
    publisher._body_editor = _editor(  # noqa: SLF001
        object(), locator=SimpleNamespace(press=press),
    )
    monkeypatch.setattr(bk, "eval_script", AsyncMock(side_effect=[
        True, "nonempty", "heading_text_multi", "heading_text_multi",
    ]))
    fields = []
    monkeypatch.setattr(
        zhihu._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]),
    )

    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(RuntimeError, match="private title"):
            await publisher._clear_body_for_repair(object())  # noqa: SLF001
        assert trace.failure_substage == f"zhihu_draft_clear_{phase}"
    finally:
        bk.clear_pre_submit_trace()

    assert fields == [{
        "strategy": f"zhihu_clear_{phase}_heading_text_multi_heading_text_multi",
    }]
    assert safe_publish_fields(fields[0]) == fields[0]
    assert "private title" not in str(fields)


def test_zhihu_clear_shape_rejects_unreviewed_diagnostic_values() -> None:
    shape = zhihu._safe_body_clear_shape  # noqa: SLF001
    assert shape("heading_text_multi") == "heading_text_multi"
    assert shape("heading_private title") == "probe_error"
    assert shape({"body": "private title"}) == "probe_error"


@pytest.mark.asyncio
async def test_zhihu_empty_probe_rejects_unreviewed_values(monkeypatch) -> None:
    monkeypatch.setattr(bk, "eval_script", AsyncMock(side_effect=[
        "heading_blank_single", {"body": "private title"},
    ]))
    fields = []
    monkeypatch.setattr(
        zhihu._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]),
    )

    diagnostic = await zhihu._log_failed_draft_clear(  # noqa: SLF001
        _editor(object()), "heading_text_multi", "verify",
    )

    assert fields == [
        {"strategy": "zhihu_clear_verify_heading_text_multi_heading_blank_single"},
        {"strategy": "zhihu_empty_probe_probe_error"},
    ]
    assert all(safe_publish_fields(item) == item for item in fields)
    assert diagnostic == {
        "phase": "verify", "before": "heading_text_multi",
        "after": "heading_blank_single", "rejection": "probe_error",
    }
    assert "private title" not in str(fields)


def test_zhihu_draftjs_unstyled_block_matches_exact_markdown_paragraph() -> None:
    # Real Draft.js renders an unstyled block as a data-block div containing
    # nested data-offset-key wrappers, while Markdown renders the same block
    # as <p>. Only the outer data-block div may count as one paragraph.
    markup = (
        '<div data-contents="true"><h2 data-block="true"><div '
        'data-offset-key="a"><span data-text="true">Section</span></div></h2>'
        '<div data-block="true"><div data-offset-key="b"><span '
        'data-text="true">Paragraph </span><span style="font-weight: bold;">'
        '<span data-text="true">emphasis</span></span></div></div></div>'
    )
    expected = bk.summarize_markdown_structure(
        "## Section\n\nParagraph **emphasis**"
    )
    actual = bk.summarize_html_structure(markup, draft_js_unstyled=True)
    generic = bk.summarize_html_structure(markup)

    assert actual.paragraph == 1
    assert generic.paragraph == 0
    assert bk.text_coverage(expected, actual) == 1.0
    assert bk.format_structure_preserved(expected, actual, "rich") is True
    changed = bk.summarize_html_structure(
        markup.replace("emphasis", "replacement"), draft_js_unstyled=True
    )
    assert bk.format_structure_preserved(expected, changed, "rich") is False


@pytest.mark.asyncio
async def test_zhihu_blank_probe_rejects_zero_text_atomic_or_custom_block() -> None:
    bundle = Path(__file__).parent / "fixtures" / "zhihu_draftjs" / "bundle.js"
    if not bundle.is_file():
        pytest.skip("build optional local Draft.js fixture first")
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
            await page.set_content('<div id="root"></div>')
            await page.add_script_tag(path=str(bundle))
            await page.locator(".public-DraftEditor-content").evaluate(
                "el => el.setAttribute('data-geo-zhihu-body', '1')"
            )

            async def probe() -> str:
                return await page.evaluate(
                    zhihu._BODY_EMPTY_STATE_JS,  # noqa: SLF001
                    '[data-geo-zhihu-body="1"]',
                )

            assert await probe() == "empty"
            await page.locator("[data-contents=true]").evaluate(
                "el => el.insertAdjacentHTML('beforeend', "
                "'<div data-block=true data-editor=fixture data-offset-key=atomic>"
                "<div data-embed=custom></div></div>')"
            )
            assert await probe() == "nonempty"
            await page.locator("[data-contents=true]").evaluate(
                "el => el.lastElementChild.remove()"
            )
            assert await probe() == "empty"
            await page.locator("[data-contents=true]").evaluate(
                "el => el.firstElementChild.insertAdjacentHTML('beforeend', "
                "'<div data-embed=custom></div>')"
            )
            assert await probe() == "nonempty"
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_zhihu_real_draftjs_empty_probe_reports_fixed_rejection_gates() -> None:
    bundle = Path(__file__).parent / "fixtures" / "zhihu_draftjs" / "bundle.js"
    if not bundle.is_file():
        pytest.skip("build optional local Draft.js fixture first")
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
            await page.set_content('<div id="root"></div>')
            await page.add_script_tag(path=str(bundle))
            await page.locator(".public-DraftEditor-content").evaluate(
                "el => el.setAttribute('data-geo-zhihu-body', '1')"
            )

            async def gates() -> tuple[str, str]:
                selector = zhihu._MARKED_BODY_SELECTOR  # noqa: SLF001
                return (
                    await page.evaluate(zhihu._BODY_EMPTY_STATE_JS, selector),  # noqa: SLF001
                    await page.evaluate(zhihu._BODY_EMPTY_REJECTION_JS, selector),  # noqa: SLF001
                )

            assert await gates() == ("empty", "empty")
            block = page.locator("[data-block=true]")
            await block.evaluate("el => el.classList.add('unexpected')")
            # A CSS class on the outer Draft.js block is presentational. The
            # unique unstyled placeholder structure is the empty-state proof.
            assert await gates() == ("empty", "empty")
            await block.evaluate("el => el.classList.remove('unexpected')")
            editor_id = await block.get_attribute("data-editor")
            await block.evaluate("el => el.removeAttribute('data-editor')")
            assert await gates() == ("nonempty", "data_editor")
            await block.evaluate("(el, value) => el.setAttribute('data-editor', value)", editor_id)
            placeholder = page.locator("br[data-text=true]")
            await placeholder.evaluate("el => el.setAttribute('data-text', 'false')")
            assert await gates() == ("nonempty", "placeholder")
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("old_html", "clears"),
    [
        ("<p>Previous draft paragraph</p>", True),
        ("<h2>Previous heading</h2><p>Previous draft paragraph</p>", False),
    ],
)
async def test_zhihu_clear_restored_real_draftjs_model(
    old_html: str, clears: bool, monkeypatch,
) -> None:
    bundle = Path(__file__).parent / "fixtures" / "zhihu_draftjs" / "bundle.js"
    if not bundle.is_file():
        pytest.skip("build optional local Draft.js fixture first")
    playwright = pytest.importorskip("playwright.async_api")
    fields = []
    monkeypatch.setattr(
        zhihu._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]),
    )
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
                "<style>.DraftEditor-root{width:640px;min-height:320px}"
                ".public-DraftEditor-content{min-height:320px}</style>"
                '<div id="root"></div><button id="final">发布</button>'
            )
            await page.add_script_tag(path=str(bundle))
            await page.evaluate(
                """() => {
                    window.__pasteCount = 0;
                    window.__finalCount = 0;
                    document.addEventListener('paste', () => window.__pasteCount++, true);
                    document.querySelector('#final').addEventListener(
                        'click', () => window.__finalCount++);
                }"""
            )
            publisher = ZhihuPublisher()
            await page.evaluate(
                "(html) => window.__draftFixtureRestore(html)", old_html,
            )
            await page.wait_for_function(
                "() => window.__draftFixtureModel().blocks.some(block => block.text)"
            )
            assert await publisher._resolve_body_editor(page, timeout=5.0)  # noqa: SLF001
            if clears:
                await publisher._clear_body_for_repair(page)  # noqa: SLF001
                assert await page.evaluate(
                    zhihu._BODY_EMPTY_STATE_JS, zhihu._MARKED_BODY_SELECTOR  # noqa: SLF001
                ) == "empty"
                assert await publisher._write_html_only_paste(  # noqa: SLF001
                    page, "<p>Replacement body</p>",
                )
                state, _summary = await publisher._body_readback_state(  # noqa: SLF001
                    page, Article(title="Fixture", content="Replacement body"),
                )
                assert state == "matched"
                assert await page.evaluate(
                    "() => window.__draftFixtureModel().blocks.map(b => [b.type, b.text])"
                ) == [["unstyled", "Replacement body"]]
            else:
                with pytest.raises(FormatRepairExhaustedError) as raised:
                    await publisher._fill_body(  # noqa: SLF001
                        page, Article(title="Fixture", content="Replacement body"),
                    )
                assert raised.value.format_validation["failure_stage"] == (
                    "clear.zhihu.draft_clear"
                )
                assert raised.value.format_validation["clear_diagnostic"] == {
                    "phase": "verify",
                    "before": "heading_text_multi",
                    "after": "heading_blank_single",
                    "rejection": "block",
                }
                assert await page.evaluate(
                    "() => window.__draftFixtureModel().blocks.every(b => !b.text)"
                )
                assert fields == [
                    {"strategy": "zhihu_clear_verify_heading_text_multi_heading_blank_single"},
                    {"strategy": "zhihu_empty_probe_block"},
                ]
                assert all(safe_publish_fields(item) == item for item in fields)
            assert await page.evaluate(
                "() => [window.__pasteCount, window.__finalCount]"
            ) == [1 if clears else 0, 0]
            if clears:
                assert fields == []
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_zhihu_one_paste_preserves_real_draftjs_model_and_dom() -> None:
    bundle = Path(__file__).parent / "fixtures" / "zhihu_draftjs" / "bundle.js"
    if not bundle.is_file():
        pytest.skip("build optional local Draft.js fixture first")
    playwright = pytest.importorskip("playwright.async_api")
    article = Article(
        title="Fixture title",
        content="\n\n".join(
            f"## Section {index}\n\nParagraph {index} "
            + (f"**emphasis {index}**" if index <= 5 else "plain words")
            for index in range(1, 25)
        ),
    )
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page()
            page_errors = []
            page.on("pageerror", lambda exc: page_errors.append(type(exc).__name__))
            await page.set_content(
                "<style>.DraftEditor-root{width:640px;min-height:320px}"
                ".public-DraftEditor-content{min-height:320px}</style>"
                '<div id="root"></div><button id="final">发布</button>'
            )
            await page.add_script_tag(path=str(bundle))
            await page.evaluate(
                """() => {
                    window.__pasteCount = 0;
                    window.__finalCount = 0;
                    document.addEventListener('paste', () => window.__pasteCount++, true);
                    document.querySelector('#final').addEventListener(
                        'click', () => window.__finalCount++);
                }"""
            )
            publisher = ZhihuPublisher()
            assert await publisher._fill_body(page, article) == 0  # noqa: SLF001
            await publisher.desktop_validate_editor_content(page, article, article.title)
            state = await page.evaluate(
                """() => {
                    const blocks = window.__draftFixtureModel().blocks;
                    const editor = document.querySelector('.public-DraftEditor-content');
                    return {
                        modelHeaders: blocks.filter(block => block.type === 'header-two').length,
                        modelBold: blocks.reduce((count, block) => count +
                            block.inlineStyleRanges.filter(style => style.style === 'BOLD').length, 0),
                        domHeaders: editor.querySelectorAll('h2').length,
                        domBold: editor.querySelectorAll('[style*="font-weight"]').length,
                        domNonempty: !!editor.innerText.trim(),
                        pasteCount: window.__pasteCount,
                        finalCount: window.__finalCount,
                    };
                }"""
            )
            assert state == {
                "modelHeaders": 24,
                "modelBold": 5,
                "domHeaders": 24,
                "domBold": 5,
                "domNonempty": True,
                "pasteCount": 1,
                "finalCount": 0,
            }
            assert page_errors == []
        finally:
            await browser.close()








@pytest.mark.asyncio
async def test_zhihu_dry_run_finishes_after_declaration_and_button_resolution() -> None:
    publisher = ZhihuPublisher()
    publisher.enable_cover = False
    events: list[str] = []

    class Page:
        goto = AsyncMock()
        wait_for_load_state = AsyncMock()

    publisher._guard_login_and_risk = AsyncMock()  # noqa: SLF001
    publisher._suppress_file_dialog = AsyncMock()  # noqa: SLF001
    publisher._fill_title = AsyncMock()  # noqa: SLF001
    publisher._fill_body = AsyncMock(return_value=[])  # noqa: SLF001
    publisher._click_publish_and_extract = AsyncMock()  # noqa: SLF001
    on_step = AsyncMock()

    async def validate(_page) -> None:
        events.append("validate")

    async def declare(_page, _opts) -> None:
        events.append("declare")

    async def wait_button(_page, _timeout):
        events.append("button")
        return object()

    publisher._validate_body_structure = validate  # type: ignore[method-assign]  # noqa: SLF001
    publisher._declare_ai = declare  # type: ignore[method-assign]  # noqa: SLF001
    publisher._wait_publish_button = wait_button  # type: ignore[method-assign]  # noqa: SLF001

    result = await publisher.publish(
        Page(),
        Account(id=1, platform_code="zhihu"),
        Article(title="测试标题", content="## 正文"),
        PublishOpts(dry_run=True, declare_ai_generated=True),
        on_step,
    )

    assert result.platform_post_id == "dry-run"
    assert events == ["declare", "button"]
    publisher._click_publish_and_extract.assert_not_awaited()  # noqa: SLF001
    on_step.assert_not_awaited()


@pytest.mark.asyncio
async def test_zhihu_confirmation_is_checkpointed_and_clicked_once(monkeypatch) -> None:
    publisher = ZhihuPublisher()
    events: list[tuple[str, str]] = []
    page = FakeZhihuNavigationPage()

    class PublishButton:
        def __init__(self) -> None:
            self.clicks = 0

        async def evaluate(self, _script: str) -> None:
            self.clicks += 1

    publish_button = PublishButton()

    class Confirm:
        async def click(self, **_kwargs):
            events.append(("click", "confirm"))
            page.navigate("https://zhuanlan.zhihu.com/p/123456")

    class Locator:
        first = Confirm()

    page.locator = lambda _selector: Locator()

    publisher._remove_modal_backdrop = AsyncMock()  # noqa: SLF001
    publisher._wait_publish_button = AsyncMock(return_value=publish_button)  # noqa: SLF001
    publisher._body_target = AsyncMock()  # noqa: SLF001
    publisher._validate_body_structure = AsyncMock()  # noqa: SLF001
    publisher._mark_confirm_in_dialog = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._captcha_hit = AsyncMock(return_value=False)  # noqa: SLF001
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=""))
    monkeypatch.setattr(zhihu.asyncio, "sleep", AsyncMock())

    async def on_step(message: str, state: str) -> None:
        events.append((state, message))

    url, post_id, receipt = await publisher._click_publish_and_extract(page, on_step)  # noqa: SLF001

    assert (url, post_id) == ("https://zhuanlan.zhihu.com/p/123456", "123456")
    assert receipt == "post_submit_navigation"
    assert events == [
        ("final_submit_started", "提交知乎最终发布"),
        ("final_submit_continuation", "确认知乎最终发布"),
        ("click", "confirm"),
    ]
    assert publish_button.clicks == 1
    publisher._mark_confirm_in_dialog.assert_awaited_once()  # noqa: SLF001


@pytest.mark.asyncio
async def test_zhihu_scoped_success_ui_without_article_navigation_is_unknown(monkeypatch) -> None:
    publisher = ZhihuPublisher()
    button = AsyncMock()
    button.evaluate = AsyncMock()
    publisher._remove_modal_backdrop = AsyncMock()  # noqa: SLF001
    publisher._wait_publish_button = AsyncMock(return_value=button)  # noqa: SLF001
    publisher._body_target = AsyncMock()  # noqa: SLF001
    publisher._captcha_hit = AsyncMock(return_value=False)  # noqa: SLF001
    publisher._mark_confirm_in_dialog = AsyncMock(return_value=False)  # noqa: SLF001
    signals = iter(("", "发布成功"))

    async def evaluate(_page, _script, *, default, _func, _arg):
        assert _func == zhihu._SCOPED_SUCCESS_UI_JS
        return next(signals)

    monkeypatch.setattr(bk, "eval_script", evaluate)
    checkpoints: list[str] = []

    async def checkpoint(_message, state):
        checkpoints.append(state)

    page = FakeZhihuNavigationPage()
    with pytest.raises(UnknownError, match="缺少本次文章导航凭证"):
        await publisher._click_publish_and_extract(page, checkpoint)  # noqa: SLF001
    button.evaluate.assert_awaited_once()
    assert checkpoints == ["final_submit_started"]

    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=""))
    with pytest.raises(UnknownError, match="已尝试"):
        await publisher._click_publish_and_extract(page, checkpoint)  # noqa: SLF001
    button.evaluate.assert_awaited_once()
    assert checkpoints == ["final_submit_started"]


@pytest.mark.asyncio
@pytest.mark.parametrize("subframe", [False, True])
async def test_zhihu_article_url_without_new_main_frame_navigation_is_unknown(monkeypatch, subframe) -> None:
    publisher = ZhihuPublisher()
    page = FakeZhihuNavigationPage()

    class Button:
        async def evaluate(self, _script):
            if subframe:
                page.navigate("https://zhuanlan.zhihu.com/p/123456", main=False)
            page.url = "https://zhuanlan.zhihu.com/p/123456"

    publisher._remove_modal_backdrop = AsyncMock()  # noqa: SLF001
    publisher._wait_publish_button = AsyncMock(return_value=Button())  # noqa: SLF001
    publisher._body_target = AsyncMock()  # noqa: SLF001
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=""))
    with pytest.raises(UnknownError, match="缺少本次主帧导航凭证"):
        await publisher._click_publish_and_extract(page, AsyncMock())  # noqa: SLF001
    assert page._navigation_handler is None


@pytest.mark.asyncio
async def test_zhihu_stale_success_ui_blocks_before_final_click(monkeypatch) -> None:
    publisher = ZhihuPublisher()
    button = AsyncMock()
    publisher._remove_modal_backdrop = AsyncMock()  # noqa: SLF001
    publisher._wait_publish_button = AsyncMock(return_value=button)  # noqa: SLF001
    publisher._body_target = AsyncMock()  # noqa: SLF001
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value="发布成功"))
    checkpoint = AsyncMock()

    with pytest.raises(PlatformDownError, match="发布前已有成功提示"):
        await publisher._click_publish_and_extract(object(), checkpoint)  # noqa: SLF001
    checkpoint.assert_not_awaited()
    button.evaluate.assert_not_awaited()


@pytest.mark.asyncio
async def test_zhihu_confirmation_requires_one_innermost_publish_semantic_candidate() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            publisher = ZhihuPublisher()

            await page.set_content(
                '<div role="dialog"><button>确认发布</button></div>'
                '<div class="Modal"><button>继续发布</button></div>'
            )
            with pytest.raises(UnknownError, match="多个发布候选"):
                await publisher._mark_confirm_in_dialog(page)  # noqa: SLF001
            assert await page.locator('[data-geo-confirm-publish="1"]').count() == 0

            await page.set_content('<div role="dialog"><button>确定</button></div>')
            assert not await publisher._mark_confirm_in_dialog(page)  # noqa: SLF001
            assert await page.locator('[data-geo-confirm-publish="1"]').count() == 0

            await page.set_content(
                '<div role="dialog"><button>确认发布</button>'
                '<div class="Modal"><button>直接发布</button></div></div>'
            )
            assert await publisher._mark_confirm_in_dialog(page)  # noqa: SLF001
            marked = page.locator('[data-geo-confirm-publish="1"]')
            assert await marked.count() == 1
            assert await marked.inner_text() == "直接发布"
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_zhihu_main_publish_click_exception_never_falls_back(monkeypatch) -> None:
    publisher = ZhihuPublisher()

    class Button:
        def __init__(self) -> None:
            self.attempts = 0

        async def evaluate(self, _script: str) -> None:
            self.attempts += 1
            raise RuntimeError("execution context destroyed after click")

    button = Button()
    publisher._remove_modal_backdrop = AsyncMock()  # noqa: SLF001
    publisher._wait_publish_button = AsyncMock(return_value=button)  # noqa: SLF001
    publisher._body_target = AsyncMock()  # noqa: SLF001
    publisher._validate_body_structure = AsyncMock()  # noqa: SLF001
    eval_script = AsyncMock(return_value="")
    monkeypatch.setattr(bk, "eval_script", eval_script)
    checkpoints: list[str] = []

    async def on_step(_message: str, state: str) -> None:
        checkpoints.append(state)

    with pytest.raises(UnknownError, match="禁止再次点击"):
        await publisher._click_publish_and_extract(FakeZhihuNavigationPage(), on_step)  # noqa: SLF001

    assert button.attempts == 1
    assert checkpoints == ["final_submit_started"]
    # The only DOM query is the pre-click stale-success guard.
    assert eval_script.await_count == 1


@pytest.mark.asyncio
async def test_zhihu_lost_editor_blocks_final_checkpoint_and_click() -> None:
    publisher = ZhihuPublisher()

    class Button:
        evaluate = AsyncMock()

    button = Button()
    publisher._remove_modal_backdrop = AsyncMock()  # noqa: SLF001
    publisher._wait_publish_button = AsyncMock(return_value=button)  # noqa: SLF001
    publisher._body_target = AsyncMock(  # noqa: SLF001
        side_effect=PlatformDownError("知乎正文编辑器已失效且无法安全重新定位")
    )
    on_step = AsyncMock()

    with pytest.raises(PlatformDownError, match="无法安全重新定位"):
        await publisher._click_publish_and_extract(object(), on_step)  # noqa: SLF001

    on_step.assert_not_awaited()
    button.evaluate.assert_not_awaited()


@pytest.mark.asyncio
async def test_zhihu_primary_checkpoint_failure_blocks_click() -> None:
    publisher = ZhihuPublisher()

    class Button:
        attempts = 0

        async def evaluate(self, _script: str) -> None:
            self.attempts += 1

    button = Button()
    publisher._remove_modal_backdrop = AsyncMock()  # noqa: SLF001
    publisher._wait_publish_button = AsyncMock(return_value=button)  # noqa: SLF001
    publisher._body_target = AsyncMock()  # noqa: SLF001
    publisher._validate_body_structure = AsyncMock()  # noqa: SLF001

    async def on_step(_message: str, _state: str) -> None:
        raise RuntimeError("checkpoint unavailable")

    with pytest.raises(RuntimeError, match="checkpoint unavailable"):
        await publisher._click_publish_and_extract(object(), on_step)  # noqa: SLF001

    assert button.attempts == 0


@pytest.mark.asyncio
async def test_zhihu_post_checkpoint_timeout_is_unknown_without_retry(monkeypatch) -> None:
    publisher = ZhihuPublisher()

    class Button:
        attempts = 0

        async def evaluate(self, _script: str) -> None:
            self.attempts += 1

    class Clock:
        def __init__(self) -> None:
            self.calls = 0

        def time(self) -> float:
            self.calls += 1
            return 0.0 if self.calls == 1 else 61.0

    button = Button()
    publisher._remove_modal_backdrop = AsyncMock()  # noqa: SLF001
    publisher._wait_publish_button = AsyncMock(return_value=button)  # noqa: SLF001
    publisher._body_target = AsyncMock()  # noqa: SLF001
    publisher._validate_body_structure = AsyncMock()  # noqa: SLF001
    publisher._captcha_hit = AsyncMock(return_value=False)  # noqa: SLF001
    publisher._mark_confirm_in_dialog = AsyncMock(return_value=False)  # noqa: SLF001
    on_step = AsyncMock()

    # zhihu.asyncio is the process-wide asyncio module. Restore the temporary
    # clock before pytest-asyncio tears down its event-loop fixture.
    with monkeypatch.context() as scoped:
        scoped.setattr(zhihu.asyncio, "get_event_loop", lambda: Clock())
        with pytest.raises(UnknownError, match="未跳转"):
                await publisher._click_publish_and_extract(FakeZhihuNavigationPage(), on_step)  # noqa: SLF001

    assert button.attempts == 1
    on_step.assert_awaited_once_with(
        "提交知乎最终发布", zhihu.SUBMIT_STATE_FINAL_STARTED
    )
