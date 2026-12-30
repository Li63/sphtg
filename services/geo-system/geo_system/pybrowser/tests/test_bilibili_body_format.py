from __future__ import annotations

import re
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.errors import (
    ContentRejectedError,
    FormatRepairExhaustedError,
    PlatformDownError,
    RateLimitError,
    UnknownError,
)
from app.api.publish import (
    _bilibili_verified_editor_evidence,
    _format_validation_from_failure,
    _format_validation_from_success,
    _pre_submit_diagnostic,
    _record_missing_navigation,
)
from app.publishers import bilibili, browserkit as bk
from app.publishers import formkit as fk
from app.publishers.bilibili import (
    BilibiliPublisher,
    _article_body_signature,
    _html_format_signature,
    _summarize_mapped_body,
)
from app.schemas import Account, Article, PublishOpts


_DRAFT_RELOAD_MARKDOWN = """## 保存后的结构标题

这是用于验证 B站专栏草稿重载 DOM 回读的完整正文内容。

- 列表一
- 列表二

> 引用内容

```python
answer = 42
```

![结构图片](https://fixture.invalid/structure.png)

不可丢失的尾段内容。
"""


def _degrade_persisted_html(html: str, loss: str) -> str:
    replacements = {
        "heading": ((r"<h2\b[^>]*>", "<p>"), (r"</h2>", "</p>")),
        "list": (
            (r"<ul\b[^>]*>", "<div>"),
            (r"</ul>", "</div>"),
            (r"<li\b[^>]*>", "<span>"),
            (r"</li>", "</span>"),
        ),
        "blockquote": (
            (r"<blockquote\b[^>]*>", "<div>"),
            (r"</blockquote>", "</div>"),
        ),
        "code": (
            (r"<pre\b[^>]*>", "<div>"),
            (r"</pre>", "</div>"),
            (r"<code\b[^>]*>", "<span>"),
            (r"</code>", "</span>"),
        ),
        "image": ((r"<img\b[^>]*>", ""),),
        "partial": ((r"<p\b[^>]*>不可丢失的尾段内容。</p>", ""),),
    }
    for pattern, replacement in replacements.get(loss, ()):
        html = re.sub(pattern, replacement, html, flags=re.IGNORECASE)
    return html


def _state(text: str, *, headings: int = 0, bold: int = 0, list_items: int = 0):
    return {
        "text": text,
        "headings": headings,
        "bold": bold,
        "listItems": list_items,
    }


def _editor_frame():
    return SimpleNamespace(url="https://member.bilibili.com/york/read-editor")


def _snapshot(html):
    if html is None:
        return None
    return {"html": html, "text": bk.normalized_html_visible_text(html), "hiddenText": False}


def _editor(root: object, *, priority: str = "dedicated") -> fk.DetectedEditor:
    return fk.DetectedEditor(
        kind="contenteditable",
        selector='[data-geo-bilibili-body="1"]',
        priority=priority,
        frame_scope="main" if priority == "dedicated" else "iframe",
        tag_name="div",
        locator=object(),
        root=root,
    )


@pytest.mark.asyncio
@pytest.mark.parametrize("priority", ["dedicated", "framework"])
async def test_bilibili_resolver_uses_configured_selector_then_detector_fallback(
    monkeypatch, priority: str
):
    publisher = BilibiliPublisher()
    publisher.body_selector = ".configured-tiptap"
    root = object()
    resolver = AsyncMock(return_value=_editor(root, priority=priority))
    monkeypatch.setattr(bilibili.fk, "resolve_body_editor", resolver)

    assert await publisher._find_editor_frame(object()) is root
    assert resolver.await_args.args[1] == (".configured-tiptap",)
    assert resolver.await_args.kwargs == {
        "timeout": 0.0,
        "marker": "data-geo-bilibili-body",
    }


def test_bilibili_paste_payload_includes_both_formats():
    assert "dt.setData('text/html', html)" in bilibili._PASTE_HTML_JS
    assert "dt.setData('text/plain', plain)" in bilibili._PASTE_HTML_JS
    assert "clipboardData: dt" in bilibili._PASTE_HTML_JS
    assert "Object.defineProperty" in bilibili._PASTE_HTML_JS
    assert "new Blob([plain]" in bilibili._WRITE_CLIPBOARD_JS


def test_html_format_signature_tracks_text_and_required_structure():
    signature = _html_format_signature(
        "<h2>标题</h2><p><strong>重点</strong></p><ul><li>甲</li><li>乙</li></ul>"
    )

    assert signature == {
        "text": "标题重点甲乙",
        "headings": 1,
        "bold": 1,
        "listItems": 2,
    }


def test_article_body_signature_aggregates_text_format_and_images():
    signature = _article_body_signature(
        Article(
            title="标题",
            content="## 小节\n\n**重点**\n\n![图](https://img.test/a.png)\n\n- 甲\n- 乙",
            inline_images={"https://img.test/a.png": "/tmp/a.png"},
        )
    )

    assert signature == {
        "text": "小节重点甲乙",
        "headings": 1,
        "bold": 1,
        "listItems": 2,
        "images": 1,
    }


def test_mapped_body_accepts_measured_cdn_rewrite():
    expected = bk.summarize_html_structure(
        '<p>前</p><img src="https://origin.test/a.png"><p>后</p>'
    )
    actual = _summarize_mapped_body(
        '<p>前</p><img src="https://cdn.bili.test/hash-a.webp?x=1"><p>后</p>',
        {"https://cdn.bili.test/hash-a.webp": "https://origin.test/a.png"},
    )

    assert bk.format_structure_preserved(expected, actual, "rich") is True


def test_mapped_body_uses_sources_not_repeated_alt_text():
    expected = bk.summarize_html_structure(
        '<p>正文</p><img src="https://origin.test/a.png">'
        '<img src="https://origin.test/b.png">'
    )
    actual = _summarize_mapped_body(
        '<p>正文</p><img src="https://cdn.bili.test/a.webp" alt="同名">'
        '<img src="https://cdn.bili.test/b.webp" alt="同名">',
        {
            "https://cdn.bili.test/a.webp": "https://origin.test/a.png",
            "https://cdn.bili.test/b.webp": "https://origin.test/b.png",
        },
    )

    assert bk.format_structure_preserved(expected, actual, "rich") is True


def test_mapped_body_rejects_reordered_images_with_repeated_alt():
    expected = bk.summarize_html_structure(
        '<p>正文</p><img src="https://origin.test/a.png">'
        '<img src="https://origin.test/b.png">'
    )
    actual = _summarize_mapped_body(
        '<p>正文</p><img src="https://cdn.bili.test/b.webp" alt="同名">'
        '<img src="https://cdn.bili.test/a.webp" alt="同名">',
        {
            "https://cdn.bili.test/a.webp": "https://origin.test/a.png",
            "https://cdn.bili.test/b.webp": "https://origin.test/b.png",
        },
    )

    assert bk.format_structure_preserved(expected, actual, "rich") is False


def test_mapped_body_rejects_unknown_cdn_source():
    expected = bk.summarize_html_structure(
        '<p>正文</p><img src="https://origin.test/a.png">'
    )
    actual = _summarize_mapped_body(
        '<p>正文</p><img src="https://cdn.bili.test/unknown.webp">', {}
    )

    assert actual.image_order_fingerprint == ""
    assert bk.format_structure_preserved(expected, actual, "rich") is False


@pytest.mark.asyncio
async def test_upload_mapping_accepts_one_uniquely_added_cdn_source():
    publisher = BilibiliPublisher()
    publisher._uploaded_image_sources = AsyncMock(
        return_value=[
            "https://cdn.bili.test/existing.webp",
            "https://cdn.bili.test/new.webp?token=temporary",
        ]
    )

    assert await publisher._wait_unique_uploaded_image(
        object(), ["https://cdn.bili.test/existing.webp"], 0.1
    ) == "https://cdn.bili.test/new.webp?token=temporary"


@pytest.mark.asyncio
async def test_bilibili_image_identity_uses_cdn_attribute_after_data_preview():
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<div class="ProseMirror">'
                '<img src="data:image/png;base64,AA" '
                'data-original="https://i0.hdslb.com/bfs/article/one.jpg">'
                '<img src="data:image/png;base64,BB" '
                'data-original="https://i0.hdslb.com/bfs/article/two.jpg" '
                'data-actual-src="https://i1.hdslb.com/bfs/article/other.jpg">'
                '</div>'
            )
            publisher = BilibiliPublisher()
            assert await publisher._uploaded_image_sources(page) == [  # noqa: SLF001
                "https://i0.hdslb.com/bfs/article/one.jpg"
            ]
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_upload_mapping_rejects_ambiguous_new_sources():
    publisher = BilibiliPublisher()
    publisher._uploaded_image_sources = AsyncMock(
        return_value=[
            "https://cdn.bili.test/a.webp",
            "https://cdn.bili.test/b.webp",
        ]
    )

    with pytest.raises(PlatformDownError, match="结果不唯一"):
        await publisher._wait_unique_uploaded_image(object(), [], 0.1)


@pytest.mark.asyncio
async def test_upload_timeout_classifies_source_without_url_or_retry(monkeypatch):
    publisher = BilibiliPublisher()
    publisher._uploaded_image_sources = AsyncMock(return_value=[])
    publisher._image_source_category = AsyncMock(return_value="protocol_relative")
    substages = []
    monkeypatch.setattr(bilibili.bk, "mark_failure_substage", substages.append)

    with pytest.raises(PlatformDownError, match="没出现新的 CDN 图"):
        await publisher._wait_unique_uploaded_image(object(), [], 0)

    publisher._image_source_category.assert_awaited_once()
    assert publisher._image_source_state == "protocol_relative"
    assert substages == ["image_source_temporary"]


@pytest.mark.asyncio
async def test_fill_body_exhaustion_has_complete_safe_summary(monkeypatch):
    publisher = BilibiliPublisher()
    monkeypatch.setattr(bilibili.bk, "wait_visible", AsyncMock())
    monkeypatch.setattr(bilibili.bk, "eval_script", AsyncMock(return_value="ready"))
    root = _editor_frame()
    monkeypatch.setattr(
        bilibili.fk, "resolve_body_editor", AsyncMock(return_value=_editor(root))
    )
    expected = bk.summarize_html_structure("<h2>小标题</h2><p><strong>正文</strong></p>")

    async def exhausted(**_kwargs):
        return bk.BodyWriteResult(
            strategy="insert_html",
            capability="rich",
            expected_structure=expected,
            actual_structure=bk.StructureSummary(text_length=2),
            reason="format_repair_exhausted",
        )

    monkeypatch.setattr(bilibili.bk, "execute_body_write_repair", exhausted)

    with pytest.raises(FormatRepairExhaustedError) as raised:
        await publisher._fill_body(
            root, object(), Article(title="标题", content="## 小标题\n\n**正文**")
        )

    summary = raised.value.format_validation
    assert summary["reason"] == "format_repair_exhausted"
    assert summary["expected_structure"]["heading"] == 1
    assert summary["actual_structure"]["heading"] == 0


@pytest.mark.asyncio
async def test_fill_body_rejects_missing_inline_image_instead_of_partial_publish(monkeypatch):
    publisher = BilibiliPublisher()
    monkeypatch.setattr(bilibili.bk, "wait_visible", AsyncMock())
    root = _editor_frame()
    monkeypatch.setattr(
        bilibili.fk, "resolve_body_editor", AsyncMock(return_value=_editor(root))
    )
    publisher._focus_editor = AsyncMock()

    with pytest.raises(PlatformDownError, match="内联图片缺少.*不完整发布"):
        await publisher._fill_body(
            root, object(), Article(title="标题", content="![配图](https://img.test/a.jpg)")
        )


@pytest.mark.asyncio
async def test_fill_body_rejects_unsafe_or_missing_candidate_before_write(monkeypatch):
    publisher = BilibiliPublisher()
    execute = AsyncMock(side_effect=AssertionError("must fail before body write"))
    monkeypatch.setattr(bilibili.fk, "resolve_body_editor", AsyncMock(return_value=None))
    monkeypatch.setattr(bilibili.bk, "execute_body_write_repair", execute)

    with pytest.raises(FormatRepairExhaustedError, match="唯一安全.*阻止写入"):
        await publisher._fill_body(object(), object(), Article(title="标题", content="正文"))

    execute.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize("capability,trusted", [("ready", False), ("unsupported", False), ("ready", True)])
@pytest.mark.parametrize("url", ["https://other.invalid/", "https://member.bilibili.com.invalid/", "", "http://member.bilibili.com/"])
async def test_untrusted_origin_blocks_editor_state_and_paste_before_clear(monkeypatch, capability, trusted, url):
    publisher = BilibiliPublisher()
    frame = SimpleNamespace(url=url)
    publisher._body_editor = _editor(frame)
    evaluate = AsyncMock(return_value=capability)
    dispatch = AsyncMock()
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bk, "execute_body_write_repair", dispatch)
    with pytest.raises(PlatformDownError, match="来源不可信"):
        await publisher._fill_body(frame, object(), Article(title="标题", content="正文"), trusted_input=trusted)
    evaluate.assert_not_awaited()
    dispatch.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize("mode", ["state", "paste", "insert_html"])
async def test_authoritative_writer_rechecks_origin_after_focus(monkeypatch, mode):
    publisher = BilibiliPublisher()
    publisher.launch_url = "http://127.0.0.1:8123/editor"
    frame = SimpleNamespace(url="http://127.0.0.1:8123/iframe")
    publisher._focus_editor = AsyncMock(side_effect=lambda root: setattr(root, "url", "http://127.0.0.1:8124/"))
    evaluate = AsyncMock()
    monkeypatch.setattr(bk, "eval_script", evaluate)
    with pytest.raises(PlatformDownError, match="来源不可信"):
        await publisher._write_authoritative_body(frame, object(), Article(title="标题"), "正文", mode)
    publisher._focus_editor.assert_awaited_once()
    evaluate.assert_not_awaited()


@pytest.mark.asyncio
async def test_fill_body_unsupported_state_uses_one_clipboard_write(monkeypatch):
    publisher = BilibiliPublisher()
    root = _editor_frame()
    publisher._body_editor = _editor(root)
    monkeypatch.setattr(bilibili.bk, "wait_visible", AsyncMock())

    async def evaluate(_root, _handle, *, default, _func, _arg):
        if _func == bilibili._STATE_WRITER_CAPABILITY_JS:
            return "unsupported"
        if _func == bilibili._BODY_READBACK_JS:
            return _snapshot("<h2>小标题</h2><p><strong>正文</strong></p>")
        return True

    monkeypatch.setattr(bilibili.bk, "eval_script", evaluate)
    write = AsyncMock(return_value=True)
    monkeypatch.setattr(publisher, "_write_authoritative_body", write)

    await publisher._fill_body(
        root, object(), Article(title="标题", content="## 小标题\n\n**正文**")
    )

    assert publisher._body_write_result.strategy == "clipboard_html"
    assert publisher._body_write_result.dispatched is True
    write.assert_awaited_once()
    assert write.await_args.args[4] == "paste"


@pytest.mark.asyncio
@pytest.mark.parametrize("capability", ["native", "unsupported", "no_context", "denied", "key_error"])
async def test_clipboard_paste_keeps_segment_order_and_clears_after_dispatch(monkeypatch, capability):
    events = []
    target = SimpleNamespace(count=AsyncMock(return_value=1), click=AsyncMock(), press=AsyncMock())
    frame = SimpleNamespace(url="https://member.bilibili.com/york/read-editor?token=private", locator=lambda _: target)
    page = SimpleNamespace(keyboard=SimpleNamespace(press=AsyncMock()))
    if capability != "no_context":
        page.context = SimpleNamespace(grant_permissions=AsyncMock())
    if capability == "denied":
        page.context.grant_permissions.side_effect = RuntimeError("permission denied")
    if capability == "key_error":
        page.keyboard.press.side_effect = TimeoutError("secret")
    publisher = BilibiliPublisher()
    publisher._body_editor = _editor(frame)
    publisher._pm_img_count = AsyncMock(return_value=1)
    publisher._upload_inline_image = AsyncMock(side_effect=lambda *_: events.append("image"))
    monkeypatch.setattr(bk, "wait_visible", AsyncMock())
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())

    async def evaluate(root, _, *, default, _func, _arg):
        assert root is frame
        if _func == bilibili._STATE_WRITER_CAPABILITY_JS:
            return "unsupported"
        if _func == bilibili._WRITE_CLIPBOARD_JS:
            if capability == "unsupported":
                return False
            assert "<p>" in _arg[0]
            events.append(_arg[1])
        if _func == bilibili._CLEAR_CLIPBOARD_JS:
            events.append("clear")
        if _func == bilibili._PASTE_HTML_JS:
            assert capability in {"unsupported", "no_context", "denied"}
            events.append(_arg[2])
        if _func == bilibili._BODY_READBACK_JS:
            return _snapshot('<p><strong>甲 &amp; 乙</strong></p><img src="blob:private"><p>尾段</p>')
        return True

    monkeypatch.setattr(bk, "eval_script", evaluate)
    article = Article(title="标题", content="**甲 & 乙**\n\n![图](image.jpg)\n\n尾段",
                      inline_images={"image.jpg": "/tmp/image.jpg"})
    trace = bk.start_pre_submit_trace()
    try:
        if capability == "key_error":
            with pytest.raises(FormatRepairExhaustedError):
                await publisher._fill_body(frame, page, article)
            assert events == ["甲 & 乙", "clear"]
            page.keyboard.press.assert_awaited_once_with("ControlOrMeta+v")
            return
        await publisher._fill_body(frame, page, article)
        assert len(trace.attempts) == 1
        assert trace.attempts[0].actual_structure == publisher._body_write_result.actual_structure
        assert trace.attempts[0].actual_structure.image == 1
        assert _bilibili_verified_editor_evidence(_format_validation_from_success(publisher, "bilibili"))
        if capability == "native":
            assert events == ["甲 & 乙", "clear", "image", "尾段", "clear"]
            page.context.grant_permissions.assert_awaited_with(["clipboard-write"], origin="https://member.bilibili.com")
            assert target.click.await_count == target.press.await_count == page.keyboard.press.await_count == 2
            target.press.assert_awaited_with("ControlOrMeta+End")
            page.keyboard.press.assert_awaited_with("ControlOrMeta+v")
        else:
            assert events == ["甲 & 乙", "image", "尾段"]
            page.keyboard.press.assert_not_awaited()
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
@pytest.mark.parametrize("loss", ["missing", "empty", "unstable", "short", "heading", "bold", "list", "image"])
async def test_body_gate_aborts_before_checkpoint_with_counts_only(monkeypatch, loss):
    publisher = BilibiliPublisher()
    frame = _editor_frame()
    publisher._body_editor = _editor(frame)
    publisher._enter_editor = AsyncMock(return_value=frame)
    publisher._fill_title = AsyncMock(return_value=frame)
    publisher._dismiss_popups = AsyncMock()
    publisher._write_authoritative_body = AsyncMock(return_value=True)
    publisher._click_publish_and_extract = AsyncMock()
    page = SimpleNamespace(goto=AsyncMock(), wait_for_load_state=AsyncMock())
    on_step = AsyncMock()
    article = Article(title="private-title", content="## 章节\n\n**private-text**\n\n- 内容\n\n![图](image.jpg)",
                      inline_images={"image.jpg": "/tmp/image.jpg"})
    original = '<h2>章节</h2><p><strong>private-text</strong></p><ul><li>内容</li></ul><img src="https://private.invalid">'
    actual = {"missing": None, "empty": "<p><br></p>", "short": "<p>短</p>",
              "bold": original.replace("strong", "span")}.get(loss, _degrade_persisted_html(original, loss))
    reads = [original.replace("private-text", "changed-text") if loss == "unstable" else actual, actual]

    async def evaluate(root, _, *, default, _func=None, _arg=None):
        if _func == bilibili._STATE_WRITER_CAPABILITY_JS:
            return "unsupported"
        if _func == bilibili._BODY_READBACK_JS:
            assert root is frame and _arg == publisher._body_editor.selector
            return _snapshot(reads.pop(0))
        return True if _func == bilibili._CLEAR_PM_JS else default

    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bk, "wait_visible", AsyncMock())
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(FormatRepairExhaustedError) as raised:
            await publisher.publish(page, Account(id=1, platform_code="bilibili"), article, PublishOpts(), on_step)
        assert not reads
        publisher._write_authoritative_body.assert_awaited_once()
        publisher._click_publish_and_extract.assert_not_awaited()
        on_step.assert_not_awaited()
        diagnostic = _pre_submit_diagnostic(trace)
        assert diagnostic.failure_substage == {
            "missing": "bilibili_editor_target_mismatch", "empty": "bilibili_paste_unaccepted",
        }.get(loss, "bilibili_body_readback")
        assert diagnostic.attempts[-1].actual_structure == raised.value.format_validation["actual_structure"]
        assert publisher._body_write_result.actual_structure == bk.summarize_html_structure(actual or "")
        assert "private" not in diagnostic.model_dump_json() + str(raised.value.format_validation)
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
@pytest.mark.parametrize("snapshot", [
    _snapshot("<p>12345678</p>"),
    _snapshot("<p>1234567890</p>"),
    {"html": "<p>abcdefgh</p>", "text": "abcdefgh", "hiddenText": True},
    {"html": "<p>abcdefgh<span hidden>ij</span></p>", "text": "abcdefgh", "hiddenText": False},
    {"html": "", "text": "", "hiddenText": True},
], ids=["unrelated-80-percent", "unrelated-same-length", "hidden-suffix", "hidden-node", "hidden-editor"])
async def test_body_gate_rejects_unrelated_or_hidden_text(monkeypatch, snapshot):
    publisher, frame = BilibiliPublisher(), _editor_frame()
    publisher._body_editor = _editor(frame)
    publisher._write_authoritative_body = AsyncMock(return_value=True)
    monkeypatch.setattr(bk, "wait_visible", AsyncMock())
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())
    evaluate = AsyncMock(side_effect=["ready", True, snapshot, snapshot])
    monkeypatch.setattr(bk, "eval_script", evaluate)
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(FormatRepairExhaustedError):
            await publisher._fill_body(frame, object(), Article(title="标题", content="abcdefghij"))
        assert trace.failure_substage == "bilibili_body_readback"
        assert evaluate.await_count == 4
        assert "abcdefgh" not in _pre_submit_diagnostic(trace).model_dump_json()
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_visible_prefix_preserves_coverage_contract(monkeypatch):
    publisher, frame = BilibiliPublisher(), _editor_frame()
    publisher._body_editor = _editor(frame)
    publisher._write_authoritative_body = AsyncMock(return_value=True)
    monkeypatch.setattr(bk, "wait_visible", AsyncMock())
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())
    snapshot = _snapshot("<p>abcd efgh</p>")
    monkeypatch.setattr(bk, "eval_script", AsyncMock(side_effect=["ready", True, snapshot, snapshot]))
    await publisher._fill_body(frame, object(), Article(title="标题", content="abcdefghij"))
    validation = _format_validation_from_success(publisher, "bilibili")
    assert validation.text_coverage == 0.8
    assert _bilibili_verified_editor_evidence(validation)


@pytest.mark.asyncio
@pytest.mark.parametrize("visibility", [[False], [True, False]])
async def test_body_readback_blocks_hidden_outer_frame_on_either_read(monkeypatch, visibility):
    publisher, frame = BilibiliPublisher(), _editor_frame()
    element = SimpleNamespace(evaluate=AsyncMock(side_effect=visibility), dispose=AsyncMock())
    frame.frame_element = AsyncMock(return_value=element)
    publisher._body_editor = _editor(frame)
    publisher._write_authoritative_body = AsyncMock(return_value=True)
    monkeypatch.setattr(bk, "wait_visible", AsyncMock())
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())
    monkeypatch.setattr(bk, "eval_script", AsyncMock(side_effect=["ready", True, _snapshot("<p>正文</p>")]))
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(FormatRepairExhaustedError):
            await publisher._fill_body(frame, object(), Article(title="标题", content="正文"))
        assert trace.failure_substage == "bilibili_body_readback"
        assert element.evaluate.await_count == element.dispose.await_count == len(visibility)
        assert not publisher._body_write_result.format_preserved
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_chromium_body_gate_rejects_transparent_iframe_and_hidden_ancestor(monkeypatch):
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error:
            pytest.skip("Chromium unavailable")
        try:
            page = await browser.new_page()
            publisher = BilibiliPublisher()
            publisher.launch_url = "http://127.0.0.1/editor"

            async def serve_editor(route):
                await route.fulfill(
                    content_type="text/html", body='<div class="ProseMirror" contenteditable="true" '
                    'data-geo-bilibili-body="1"><p>abcdefghij</p></div>',
                )

            await page.route("**/*", serve_editor)
            await page.set_content('<section><iframe src="http://127.0.0.1/editor"></iframe></section>')
            frame = page.frames[1]
            publisher._body_editor = _editor(frame)
            monkeypatch.setattr(bk, "wait_visible", AsyncMock())
            publisher._write_authoritative_body = AsyncMock(return_value=True)
            evaluate = bk.eval_script

            async def preserve_fixture(root, script, **kwargs):
                if kwargs.get("_func") == bilibili._CLEAR_PM_JS:
                    return True
                return await evaluate(root, script, **kwargs)

            monkeypatch.setattr(bk, "eval_script", preserve_fixture)
            article = Article(title="test", content="abcdefghij")
            await publisher._fill_body(frame, page, article)
            assert publisher._body_write_result.format_preserved
            for selector, style in (("iframe", "opacity:0"), ("section", "display:none"),
                                    ("section", "visibility:hidden"), ("iframe", "width:0;border:0")):
                await page.locator(selector).evaluate("(node, style) => node.style.cssText = style", style)
                trace = bk.start_pre_submit_trace()
                try:
                    with pytest.raises(FormatRepairExhaustedError):
                        await publisher._fill_body(frame, page, article)
                    assert trace.failure_substage == "bilibili_body_readback"
                finally:
                    bk.clear_pre_submit_trace()
                    await page.locator(selector).evaluate("node => node.removeAttribute('style')")
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_dom_readback_excludes_hidden_descendants():
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error:
            pytest.skip("Chromium unavailable")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<style>.secret {display:none}</style><div contenteditable="true">abcdefgh'
                '<span class="secret">ij</span><span hidden>k</span><span style="opacity:0">l</span></div>'
            )
            snapshot = await page.evaluate(bilibili._BODY_READBACK_JS, "div")
            assert snapshot["hiddenText"] is True and snapshot["html"] == "abcdefgh"
            assert await page.locator("div").text_content() == "abcdefghijkl"
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_fill_body_failed_state_write_never_attempts_second_strategy(monkeypatch):
    publisher = BilibiliPublisher()
    root = _editor_frame()
    publisher._body_editor = _editor(root)
    monkeypatch.setattr(bilibili.bk, "wait_visible", AsyncMock())

    async def evaluate(_root, _handle, *, default, _func, _arg):
        if _func == bilibili._STATE_WRITER_CAPABILITY_JS:
            return "ready"
        return True

    monkeypatch.setattr(bilibili.bk, "eval_script", evaluate)
    write = AsyncMock(return_value=False)
    monkeypatch.setattr(publisher, "_write_authoritative_body", write)

    with pytest.raises(FormatRepairExhaustedError):
        await publisher._fill_body(
            root, object(), Article(title="标题", content="## 小标题\n\n**正文**")
        )

    write.assert_awaited_once()
    assert write.await_args.args[4] == "state"


@pytest.mark.asyncio
async def test_image_write_failure_persists_only_fixed_stage_and_error_category(monkeypatch):
    publisher = BilibiliPublisher()
    root = _editor_frame()
    publisher._body_editor = _editor(root)
    monkeypatch.setattr(bilibili.bk, "wait_visible", AsyncMock())

    async def evaluate(_root, _handle, *, default, _func, _arg):
        return "unsupported" if _func == bilibili._STATE_WRITER_CAPABILITY_JS else True

    monkeypatch.setattr(bilibili.bk, "eval_script", evaluate)

    async def failed_write(*_args):
        publisher._image_write_stage = "file_dispatch"
        raise PlatformDownError("unsafe article text", detail="https://secret.invalid/token")

    write = AsyncMock(side_effect=failed_write)
    monkeypatch.setattr(publisher, "_write_authoritative_body", write)

    with pytest.raises(FormatRepairExhaustedError) as raised:
        await publisher._fill_body(root, object(), Article(title="标题", content="正文"))

    write.assert_awaited_once()
    persisted = _format_validation_from_failure(raised.value, publisher, "bilibili")
    assert persisted is not None
    assert persisted.failure_stage == "write.image.file_dispatch.platform_down"
    assert "unsafe" not in persisted.model_dump_json()
    assert "secret.invalid" not in persisted.model_dump_json()


@pytest.mark.asyncio
async def test_cdn_identity_failure_preserves_only_source_category(monkeypatch):
    publisher = BilibiliPublisher()
    root = _editor_frame()
    publisher._body_editor = _editor(root)
    monkeypatch.setattr(bilibili.bk, "wait_visible", AsyncMock())

    async def evaluate(_root, _handle, *, default, _func, _arg):
        return "unsupported" if _func == bilibili._STATE_WRITER_CAPABILITY_JS else True

    monkeypatch.setattr(bilibili.bk, "eval_script", evaluate)

    async def failed_write(*_args):
        publisher._image_write_stage = "cdn_identity"
        publisher._image_source_state = "protocol_relative"
        raise PlatformDownError("private image URL", detail="https://secret.invalid/token")

    monkeypatch.setattr(publisher, "_write_authoritative_body", AsyncMock(side_effect=failed_write))

    with pytest.raises(FormatRepairExhaustedError) as raised:
        await publisher._fill_body(root, object(), Article(title="标题", content="正文"))

    persisted = _format_validation_from_failure(raised.value, publisher, "bilibili")
    assert persisted.failure_stage == "write.image.cdn_identity_protocol_relative.platform_down"
    assert "secret.invalid" not in persisted.model_dump_json()


@pytest.mark.asyncio
async def test_non_image_write_failure_keeps_original_stage(monkeypatch):
    publisher = BilibiliPublisher()
    root = _editor_frame()
    publisher._body_editor = _editor(root)
    monkeypatch.setattr(bilibili.bk, "wait_visible", AsyncMock())

    async def evaluate(_root, _handle, *, default, _func, _arg):
        return "unsupported" if _func == bilibili._STATE_WRITER_CAPABILITY_JS else True

    monkeypatch.setattr(bilibili.bk, "eval_script", evaluate)
    monkeypatch.setattr(publisher, "_write_authoritative_body", AsyncMock(return_value=False))

    with pytest.raises(FormatRepairExhaustedError) as raised:
        await publisher._fill_body(root, object(), Article(title="标题", content="正文"))

    assert raised.value.format_validation["failure_stage"] == "write"


@pytest.mark.asyncio
async def test_image_measurement_uses_resolved_root_and_marker(monkeypatch):
    publisher = BilibiliPublisher()
    root = object()
    publisher._body_editor = _editor(root)
    calls = []

    async def evaluate(surface, _handle, *, default, _func, _arg):
        calls.append((surface, _func, _arg))
        if default == []:
            return ["https://cdn.bili.test/a.webp"]
        return True

    monkeypatch.setattr(bilibili.bk, "eval_script", evaluate)

    assert await publisher._uploaded_image_sources(root) == [
        "https://cdn.bili.test/a.webp"
    ]
    assert not hasattr(publisher, "_wait_inline_images_uploaded")
    assert all(call[0] is root for call in calls)
    assert all(call[2] == '[data-geo-bilibili-body="1"]' for call in calls)


@pytest.mark.asyncio
async def test_disabled_image_toolbar_preserves_daily_rate_limit(monkeypatch):
    publisher = BilibiliPublisher()
    publisher._focus_editor = AsyncMock()
    monkeypatch.setattr(bilibili.bk, "eval_script", AsyncMock(return_value="disabled"))

    with pytest.raises(RateLimitError, match="当日专栏投稿上限"):
        await publisher._upload_inline_image(object(), object(), "/tmp/not-read.jpg")
    assert publisher._image_write_stage == "toolbar_state"


@pytest.mark.asyncio
async def test_image_menu_failure_records_only_fixed_substage(monkeypatch):
    publisher = BilibiliPublisher()
    publisher._focus_editor = AsyncMock()
    publisher._pm_img_count = AsyncMock(return_value=0)
    publisher._uploaded_image_sources = AsyncMock(return_value=[])
    publisher._ensure_upload_menu_open = AsyncMock(return_value=False)
    monkeypatch.setattr(bilibili.bk, "eval_script", AsyncMock(return_value="ok"))
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())

    with pytest.raises(PlatformDownError, match="菜单未弹出"):
        await publisher._upload_inline_image(object(), object(), "/tmp/not-read.jpg")

    assert publisher._image_write_stage == "menu_open"
    publisher._ensure_upload_menu_open.assert_awaited_once()


@pytest.mark.asyncio
@pytest.mark.parametrize("fault", ["redirect", "owner", "page", "detached", "owner_error", "during_lookup"])
async def test_image_chooser_rechecks_origin_before_file_dispatch(fault):
    publisher, frame = BilibiliPublisher(), _editor_frame()
    publisher._ensure_upload_menu_open = AsyncMock(return_value=True)
    publisher._wait_img_count_grew = AsyncMock(return_value=True)
    owner = _editor_frame()

    async def lookup():
        if fault == "owner_error":
            raise RuntimeError("private-token")
        if fault == "during_lookup":
            frame.url = "https://other.invalid/"
        return None if fault == "detached" else owner

    async def trigger(_frame):
        if fault == "redirect":
            frame.url = "https://other.invalid/"
        if fault == "owner":
            owner.url = "https://other.invalid/"

    class FileChooserContext:
        async def __aenter__(self):
            return SimpleNamespace(value=AsyncMock(return_value=chooser)())

        async def __aexit__(self, *_args):
            return False

    page = SimpleNamespace(expect_file_chooser=lambda **_kwargs: FileChooserContext())
    chooser = SimpleNamespace(page=object() if fault == "page" else page,
                              element=SimpleNamespace(owner_frame=lookup), set_files=AsyncMock())
    publisher._click_shadow_upload = trigger
    with pytest.raises(PlatformDownError) as raised:
        await publisher._upload_inline_image_once(frame, page, "/tmp/private.jpg", 0)
    assert "private" not in str(raised.value)
    chooser.set_files.assert_not_awaited()
    publisher._wait_img_count_grew.assert_not_awaited()


@pytest.mark.asyncio
async def test_image_upload_does_not_retry_after_set_files_result_is_uncertain(monkeypatch):
    publisher = BilibiliPublisher()
    publisher._focus_editor = AsyncMock()
    publisher._pm_img_count = AsyncMock(return_value=0)
    publisher._uploaded_image_sources = AsyncMock(return_value=[])
    publisher._ensure_upload_menu_open = AsyncMock(return_value=True)
    publisher._click_shadow_upload = AsyncMock()
    monkeypatch.setattr(bilibili.bk, "eval_script", AsyncMock(return_value="ok"))
    chooser = SimpleNamespace(set_files=AsyncMock(side_effect=TimeoutError("lost response")))

    class FileChooserContext:
        async def __aenter__(self):
            return SimpleNamespace(value=AsyncMock(return_value=chooser)())

        async def __aexit__(self, *_args):
            return False

    page = SimpleNamespace(expect_file_chooser=lambda **_kwargs: FileChooserContext())

    with pytest.raises(PlatformDownError, match="文件框塞图失败"):
        await publisher._upload_inline_image(_editor_frame(), page, "/tmp/image.jpg")

    chooser.set_files.assert_awaited_once_with("/tmp/image.jpg")
    publisher._ensure_upload_menu_open.assert_awaited_once()
    assert publisher._image_write_stage == "file_dispatch"


@pytest.mark.asyncio
async def test_image_upload_does_not_retry_before_file_dispatch(monkeypatch):
    publisher = BilibiliPublisher()
    publisher._focus_editor = AsyncMock()
    publisher._pm_img_count = AsyncMock(return_value=0)
    publisher._uploaded_image_sources = AsyncMock(return_value=[])
    publisher._ensure_upload_menu_open = AsyncMock(side_effect=[False, True])
    publisher._click_shadow_upload = AsyncMock()
    publisher._wait_img_count_grew = AsyncMock(return_value=True)
    publisher._wait_unique_uploaded_image = AsyncMock(
        return_value="https://cdn.bili.test/image.webp"
    )
    monkeypatch.setattr(bilibili.bk, "eval_script", AsyncMock(return_value="ok"))
    chooser = SimpleNamespace(set_files=AsyncMock())

    class FileChooserContext:
        async def __aenter__(self):
            return SimpleNamespace(value=AsyncMock(return_value=chooser)())

        async def __aexit__(self, *_args):
            return False

    page = SimpleNamespace(expect_file_chooser=lambda **_kwargs: FileChooserContext())

    with pytest.raises(PlatformDownError, match="菜单未弹出"):
        await publisher._upload_inline_image(object(), page, "/tmp/image.jpg")
    publisher._ensure_upload_menu_open.assert_awaited_once()
    publisher._click_shadow_upload.assert_not_awaited()
    chooser.set_files.assert_not_awaited()


@pytest.mark.asyncio
async def test_image_upload_accepts_editor_insert_without_cdn_identity(monkeypatch):
    publisher = BilibiliPublisher()
    publisher._focus_editor = AsyncMock()
    publisher._pm_img_count = AsyncMock(return_value=0)
    publisher._upload_inline_image_once = AsyncMock()
    publisher._uploaded_image_sources = AsyncMock(
        side_effect=AssertionError("CDN identity must not be required")
    )
    monkeypatch.setattr(bilibili.bk, "eval_script", AsyncMock(return_value="ok"))

    await publisher._upload_inline_image(object(), object(), "/tmp/image.jpg")

    publisher._upload_inline_image_once.assert_awaited_once()
    assert publisher._upload_inline_image_once.await_args.args[-1] == 0
    publisher._uploaded_image_sources.assert_not_awaited()


@pytest.mark.asyncio
async def test_image_upload_stops_when_editor_count_is_unavailable(monkeypatch):
    publisher = BilibiliPublisher()
    publisher._focus_editor = AsyncMock()
    publisher._pm_img_count = AsyncMock(return_value=-1)
    publisher._upload_inline_image_once = AsyncMock()
    monkeypatch.setattr(bilibili.bk, "eval_script", AsyncMock(return_value="ok"))

    with pytest.raises(PlatformDownError, match="图片数量"):
        await publisher._upload_inline_image(object(), object(), "/tmp/image.jpg")

    publisher._upload_inline_image_once.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize("final_image_count,accepted", [(1, True), (0, False)])
async def test_body_requires_image_to_remain_in_editor(
    monkeypatch, final_image_count: int, accepted: bool
):
    publisher = BilibiliPublisher()
    publisher._focus_editor = AsyncMock()
    publisher._upload_inline_image = AsyncMock()
    publisher._close_image_dropdown = AsyncMock()
    publisher._pm_img_count = AsyncMock(return_value=final_image_count)
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())
    article = Article(
        title="标题",
        content="![图](https://fixture.invalid/image.jpg)",
        inline_images={"https://fixture.invalid/image.jpg": "/tmp/image.jpg"},
    )

    write = publisher._write_authoritative_body(
        _editor_frame(), object(), article, article.content, "paste"
    )
    if accepted:
        assert await write is True
    else:
        with pytest.raises(PlatformDownError, match="图片数量与正文不符"):
            await write

    publisher._upload_inline_image.assert_awaited_once()


class _ReceiptPage:
    url = "https://member.bilibili.com/platform/upload/text/new-edit?token=private"

    def __init__(self):
        self.listeners = {}
        self.clicks = 0
        self.goto = AsyncMock()
        self.wait_for_load_state = AsyncMock()

    def on(self, event, callback):
        self.listeners[event] = callback

    def remove_listener(self, event, callback):
        assert self.listeners.pop(event) == callback


def _response(body, path="/x/article/creative/article/addup", *, status=200, **kwargs):
    url = "https://api.bilibili.com" + path
    kwargs.setdefault("timing", {"startTime": 1001})
    kwargs.setdefault("post_data_json", {"action": "publish"})
    request = SimpleNamespace(url=url, method="POST", resource_type="xhr", **kwargs)
    return SimpleNamespace(url=url, request=request, status=status, json=AsyncMock(return_value=body))


async def _publish_with_responses(monkeypatch, publisher, page, responses):
    monkeypatch.setattr(bilibili, "time", SimpleNamespace(time=lambda: 1.0))
    publisher.publish_receipt_timeout_s = 0
    publisher._dismiss_popups = AsyncMock()
    publisher._enter_editor = AsyncMock(return_value=object())
    publisher._fill_title = AsyncMock(return_value=object())
    publisher._fill_body = AsyncMock(return_value=object())
    publisher._click_confirmation_once = AsyncMock(return_value=False)
    stale = _response({"code": 0, "data": {"aid": 123}})
    inflight = _response({"code": 0, "data": {"aid": 456}})

    async def checkpoint(_, state):
        assert state == bilibili.SUBMIT_STATE_FINAL_STARTED
        assert page.clicks == 0
        page.listeners["response"](stale)
        page.listeners["request"](inflight.request)

    async def evaluate(surface, _, *, default, _func=None, _arg=None):
        if _func == bilibili._MARK_EXISTING_SUCCESS_UI_JS:
            return True
        if _func == bilibili._CLICK_PUBLISH_JS:
            page.clicks += 1
            page.listeners["response"](inflight)
            for response in responses:
                page.listeners["request"](response.request)
                if hasattr(response, "response_timing"):
                    response.request.timing = response.response_timing
                page.listeners["response"](response)
            return True
        return default

    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())
    try:
        return await publisher.publish(
            page, Account(id=1, platform_code="bilibili"),
            Article(title="private-title", content="private-body"), PublishOpts(), checkpoint,
        )
    finally:
        assert page.clicks == 1 and not page.listeners
        stale.json.assert_not_awaited()
        inflight.json.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize("timing", [
    {"startTime": 999}, {"startTime": 1000}, {"startTime": 0}, {}, None,
    {"startTime": float("inf")}, {"startTime": "1001"},
])
async def test_publish_watcher_rechecks_start_time_on_response(monkeypatch, timing):
    publisher, page = BilibiliPublisher(), _ReceiptPage()
    response = _response({"code": 0, "data": {"aid": 123}}, timing={"startTime": 0})
    response.response_timing = timing
    with pytest.raises(UnknownError):
        await _publish_with_responses(monkeypatch, publisher, page, [response])
    response.json.assert_not_awaited()
    publisher._click_confirmation_once.assert_not_awaited()
    assert publisher._watcher.business_state != "accepted"


@pytest.mark.asyncio
@pytest.mark.parametrize("arrival,timing", [
    ("primary", {"startTime": 0}), ("primary", {}), ("primary", None),
    ("primary", {"startTime": float("nan")}), ("primary", {"startTime": float("inf")}),
    ("confirmation", {"startTime": 0}), ("poll", {"startTime": 0}),
])
async def test_response_only_unproven_freshness_blocks_scoped_success(monkeypatch, arrival, timing):
    publisher, page = BilibiliPublisher(), _ReceiptPage()
    publisher._dismiss_popups = AsyncMock()
    publisher.publish_receipt_timeout_s = 1
    frame = object()
    response = _response({"code": 0, "data": {"aid": 123}}, timing=timing)
    checkpoints = []

    def on(event, callback):
        if event != "response":
            raise NotImplementedError
        page.listeners[event] = callback

    async def checkpoint(_, state):
        checkpoints.append(state)
        if state == "final_submit_continuation":
            page.listeners["response"](response)

    async def evaluate(surface, _, *, default, _func, _arg):
        if _func == bilibili._MARK_EXISTING_SUCCESS_UI_JS:
            return True
        if _func == bilibili._CLICK_PUBLISH_JS:
            page.clicks += 1
            if arrival == "primary":
                page.listeners["response"](response)
            return arrival != "poll"
        if _func == bilibili._NEW_PUBLISH_ERROR_UI_JS:
            return False
        if _func == bilibili._NEW_SUCCESS_UI_JS:
            if arrival == "poll":
                page.listeners["response"](response)
            return arrival != "confirmation" or len(checkpoints) > 1
        if _func == bilibili._HAS_CONFIRM_JS:
            return "ready" if surface is frame else "none"
        raise AssertionError("unexpected confirmation click or probe")

    page.on = on
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())
    with pytest.raises(UnknownError, match="时间无法确认"):
        await publisher._click_publish_and_extract(page, frame, Article(title="test"), checkpoint)
    assert page.clicks == 1 and not page.listeners and not publisher._submission_receipt
    assert len(checkpoints) == (2 if arrival == "confirmation" else 1)
    response.json.assert_not_awaited()
    diagnostic = await _record_missing_navigation(publisher, page, "bilibili")
    assert diagnostic.request_state == "unavailable" and diagnostic.business_state == "unrecognized"
    assert diagnostic.receipt_post_id == "unavailable" and "private" not in diagnostic.model_dump_json()


@pytest.mark.asyncio
async def test_pre_checkpoint_request_with_missing_time_does_not_taint_fresh_receipt():
    watcher, page = bilibili._PublishWatcher(), _ReceiptPage()
    watcher.start(page)
    prior = _response({"code": 0, "data": {"aid": 123}}, timing={})
    watcher.on_request(prior.request)
    watcher.started_ms = 1000
    watcher.on_response(prior)
    watcher.on_response(_response({"code": 0, "data": {"aid": 456}}))
    assert await watcher.receipt() == "https://www.bilibili.com/read/cv456"
    prior.json.assert_not_awaited()
    watcher.stop(page)


@pytest.mark.asyncio
@pytest.mark.parametrize("during_json", [False, True])
async def test_publish_watcher_rechecks_start_time_before_acceptance(during_json):
    watcher, page = bilibili._PublishWatcher(), _ReceiptPage()
    watcher.start(page)
    watcher.started_ms = 1000
    response = _response({"code": 0, "data": {"aid": 123}})
    watcher.on_response(response)

    async def read_body():
        response.request.timing["startTime"] = 999
        return {"code": 0, "data": {"aid": 123}}

    if during_json:
        response.json.side_effect = read_body
    else:
        response.request.timing.clear()
    with pytest.raises(UnknownError):
        await watcher.receipt()
    assert watcher.business_state != "accepted"
    assert response.json.await_count == int(during_json)
    watcher.stop(page)


@pytest.mark.asyncio
@pytest.mark.parametrize("query,params", [
    ("?action=saveDraft", {}), ("?isDraft=true", {}), ("?action=publish&action=saveDraft", {}),
    ("", {"post_data_json": {"action": "saveDraft"}}),
    ("", {"post_data_json": {"isDraft": True}}),
    ("", {"post_data_json": {"saveDraft": 1}}),
    ("", {"post_data_json": {"options": {"is_draft": "true"}}}),
    ("", {"post_data_json": {"action": "unknown"}}),
    ("", {"post_data_json": {"csrf": "private"}}),
    ("", {"post_data_json": {"content": "private", "isPublish": False}}),
    ("", {"post_data_json": {"content": "private", "status": "draft"}}),
    ("", {"post_data": "content=&csrf=private"}),
    ("", {"post_data_json": {"action": "publish", "submitAction": "保存草稿"}}),
    ("", {"post_data": '{"action":"saveDraft","action":"publish"}'}),
    ("", {"post_data": '{"action":"publish","isDraft":true}'}),
    ("", {"post_data_json": None}), ("", {"post_data_json": {}}),
    ("", {"post_data": "action=saveDraft&action=publish"}),
    ("", {"post_data": "isDraft=true"}), ("", {"post_data": "unreadable"}),
])
async def test_draft_or_ambiguous_request_never_accepts_valid_aid(monkeypatch, query, params):
    publisher, page = BilibiliPublisher(), _ReceiptPage()
    response = _response({"code": 0, "data": {"aid": 123}}, "/x/article/creative/article/addup" + query, **params)
    with pytest.raises(UnknownError):
        await _publish_with_responses(monkeypatch, publisher, page, [response])
    response.json.assert_not_awaited()
    assert publisher._watcher.business_state != "accepted" and not publisher._submission_receipt


@pytest.mark.asyncio
@pytest.mark.parametrize("params", [
    {"post_data_json": {"action": "publish", "extra": [[[{"action": "saveDraft"}]]]}},
    {"post_data_json": {"content": "private", "extra": ([{"nested": ({"isDraft": True},)}],)}},
    {"post_data": "action=publish&extra=%7B%22isDraft%22%3Atrue%7D"},
    {"post_data_json": {"action": "publish", "extra": ['  [[{"saveDraft":1}]]  ']}},
    {"post_data_json": {"action": "publish", "extra": '{"nested":"[{\\"isDraft\\":true}]"}'}},
    {"post_data_json": {"action": "publish", "extra": '{"isDraft":true,"isDraft":false}'}},
    {"post_data_json": {"action": "publish", "extra": "[" * 40 + "0" + "]" * 40}},
    {"post_data_json": {"action": "publish", "extra": [0] * 4097}},
], ids=["arrays", "tuple", "form-json", "json-string-array", "reencoded", "duplicate", "depth", "nodes"])
async def test_nested_draft_or_over_budget_never_accepts_valid_aid(monkeypatch, params):
    publisher, page = BilibiliPublisher(), _ReceiptPage()
    response = _response({"code": 0, "data": {"aid": 123}}, **params)
    with pytest.raises(UnknownError):
        await _publish_with_responses(monkeypatch, publisher, page, [response])
    response.json.assert_not_awaited()
    assert not publisher._submission_receipt


@pytest.mark.asyncio
async def test_nested_form_json_without_draft_preserves_formal_receipt(monkeypatch):
    publisher, page = BilibiliPublisher(), _ReceiptPage()
    response = _response({"code": 0, "data": {"aid": 123}},
                         post_data="action=publish&extra=%5B%5B%7B%22isDraft%22%3Afalse%7D%5D%5D")
    result = await _publish_with_responses(monkeypatch, publisher, page, [response])
    assert result.submission_receipt == "publish_api_accepted"


@pytest.mark.asyncio
@pytest.mark.parametrize("path,raw", [
    ("/x/article/creative/article/addup", "action=publish&isDraft=false"),
    ("/x/dynamic/feed/create/dyn", '{"dyn_req":{"content":{"contents":[{"type":1}]}}}'),
])
async def test_formal_request_accepts_late_proven_start_time(monkeypatch, path, raw):
    publisher, page = BilibiliPublisher(), _ReceiptPage()
    response = _response({"code": 0, "data": {"aid": 123}}, path, timing={"startTime": 0}, post_data=raw)
    response.response_timing = {"startTime": 1001}
    result = await _publish_with_responses(monkeypatch, publisher, page, [response])
    assert result.submission_receipt == "publish_api_accepted"


@pytest.mark.asyncio
async def test_response_only_listener_does_not_require_request_hook_or_removal():
    listeners = {}

    def on(event, callback):
        if event != "response":
            raise NotImplementedError
        listeners[event] = callback

    page = SimpleNamespace(on=on)
    watcher = bilibili._PublishWatcher()
    watcher.start(page)
    watcher.started_ms = 100
    listeners["response"](_response({"code": 0, "data": {"aid": 123}}, timing={"startTime": 101}))
    assert await watcher.receipt() == "https://www.bilibili.com/read/cv123"
    watcher.stop(page)
    listeners["response"](_response({"code": 0, "data": {"aid": 456}}))
    assert watcher.request is watcher.response is None
    assert watcher.business_state == "accepted"


@pytest.mark.asyncio
@pytest.mark.parametrize("path,key,prefix", [
    ("/x/article/creative/article/addup?csrf=private", "aid", "read/cv"),
    ("/x/dynamic/feed/create/dyn", "dyn_id", "opus/"),
    ("/x/opus/publish", "opus_id", "opus/"),
])
async def test_publish_api_accepted_only_for_fresh_formal_request(monkeypatch, path, key, prefix):
    page = _ReceiptPage()
    publisher = BilibiliPublisher()
    body = {"code": 0, "data": {key: 1234567890123456789}}
    ignored = [
        _response(body, "/x/article/creative/article/draft/save"),
        _response(body, "/x/opus/query"), _response(body, "/x/opus/report"),
        _response(body, "/x/opus/publish?is_draft=1"),
        _response(body, post_data="draft=1", post_data_json={"draft": 1}),
        _response(body, timing={"startTime": 1}), _response(body), _response(body),
    ]
    ignored[-2].request.method = "GET"
    ignored[-1].url = ignored[-1].request.url = "https://api.bilibili.com.invalid/x/opus/publish"
    result = await _publish_with_responses(monkeypatch, publisher, page, [*ignored, _response(body, path)])
    assert result.url == f"https://www.bilibili.com/{prefix}1234567890123456789"
    assert result.platform_post_id == "1234567890123456789"
    assert result.submission_receipt == "publish_api_accepted"
    for response in ignored:
        response.json.assert_not_awaited()
    publisher._click_confirmation_once.assert_not_awaited()
    diagnostic = await _record_missing_navigation(publisher, page, "bilibili")
    assert diagnostic.model_dump() == {
        "request_state": "response_2xx", "business_state": "accepted", "route": "editor",
        "list_surface": "not_applicable", "submit_phase": "preview",
        "confirmation_state": "not_attempted", "receipt_post_id": "present",
    }
    assert await _record_missing_navigation(publisher, page, "zhihu") is None


@pytest.mark.asyncio
@pytest.mark.parametrize("body,error,business,receipt", [
    ({"code": -509}, RateLimitError, "rejected", "none"),
    ({"code": 1, "message": "操作过于频繁"}, RateLimitError, "rejected", "none"),
    ({"code": -400, "msg": "标题不能为空"}, ContentRejectedError, "rejected", "none"),
    ({"code": 1, "message": "正文不能为空"}, ContentRejectedError, "rejected", "none"),
    ({"code": 2, "message": "包含敏感词 private-body"}, ContentRejectedError, "rejected", "none"),
    ({"code": -1, "message": "private-body"}, UnknownError, "unrecognized", "none"),
    ({"code": False, "data": {"aid": 999}}, UnknownError, "unrecognized", "none"),
    ({"code": 0}, UnknownError, "unrecognized", "missing"),
    ({"code": 0, "data": {"aid": "private-id"}}, UnknownError, "unrecognized", "invalid"),
    ({"code": 0, "data": {"aid": 123, "dyn_id": 456}}, UnknownError, "unrecognized", "invalid"),
])
async def test_publish_response_rejection_or_inconclusive_never_reclicks(monkeypatch, body, error, business, receipt):
    publisher, page = BilibiliPublisher(), _ReceiptPage()
    with pytest.raises(error) as raised:
        await _publish_with_responses(monkeypatch, publisher, page, [_response(body)])
    publisher._click_confirmation_once.assert_not_awaited()
    diagnostic = await _record_missing_navigation(publisher, page, "bilibili")
    assert diagnostic.business_state == business and diagnostic.receipt_post_id == receipt
    assert "private" not in diagnostic.model_dump_json() + str(raised.value)


@pytest.mark.asyncio
@pytest.mark.parametrize("state,business", [
    ("multiple_requests", "multiple_requests"), ("response_non2xx", "http_failure"),
    ("response_2xx", "read_failed"), ("none", "none"),
])
async def test_publish_inconclusive_response_labels_are_bounded(monkeypatch, state, business):
    publisher, page = BilibiliPublisher(), _ReceiptPage()
    body = {"code": 0, "data": {"aid": 123}}
    responses = [_response(body)]
    if state == "multiple_requests":
        responses.append(_response(body))
    elif state == "response_non2xx":
        responses[0].status = 503
    elif state == "none":
        responses.clear()
    else:
        responses[0].json.side_effect = RuntimeError("private-token")
    with pytest.raises(UnknownError):
        await _publish_with_responses(monkeypatch, publisher, page, responses)
    page.url = publisher.content_url + "?token=private"
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value="private-title"))
    diagnostic = await _record_missing_navigation(publisher, page, "bilibili")
    assert diagnostic.request_state == state and diagnostic.business_state == business
    assert diagnostic.route == "content_list" and diagnostic.list_surface == "probe_error"
    assert "private" not in diagnostic.model_dump_json()


@pytest.mark.asyncio
async def test_real_publish_requires_checkpoint_callback_before_any_click(monkeypatch):
    publisher = BilibiliPublisher()
    publisher._dismiss_popups = AsyncMock()
    eval_script = AsyncMock(side_effect=AssertionError("final click must stay blocked"))
    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)

    class Page:
        url = "https://member.bilibili.com/platform/upload/text/new-edit"

    with pytest.raises(PlatformDownError, match="缺少最终提交检查点回调"):
        await publisher._click_publish_and_extract(
            Page(), object(), Article(title="标题", content="正文"), None
        )

    eval_script.assert_not_awaited()


@pytest.mark.asyncio
async def test_primary_checkpoint_failure_blocks_final_click(monkeypatch):
    publisher = BilibiliPublisher()
    page = _ReceiptPage()
    publisher._dismiss_popups = AsyncMock()
    async def eval_script(_surface, _script, *, default, _func, _arg):
        assert _func == bilibili._MARK_EXISTING_SUCCESS_UI_JS
        return True
    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)

    async def on_step(_message, _state):
        assert "response" in page.listeners
        raise RuntimeError("checkpoint unavailable")

    with pytest.raises(RuntimeError, match="checkpoint unavailable"):
        await publisher._click_publish_and_extract(
            page, object(), Article(title="标题", content="正文"), on_step
        )
    assert not page.listeners



@pytest.mark.asyncio
@pytest.mark.parametrize("click_result", [False, RuntimeError("browser channel closed")])
async def test_final_publish_click_uncertain_is_unknown_and_never_retried(
    monkeypatch, click_result
):
    publisher = BilibiliPublisher()
    publisher.publish_receipt_timeout_s = 0.01
    publisher._dismiss_popups = AsyncMock()
    publisher._click_confirmation_once = AsyncMock()
    publisher._has_new_publish_error_ui = AsyncMock(return_value=False)
    publisher._has_new_success_ui = AsyncMock(return_value=False)
    publisher._any_has_r = AsyncMock(return_value=False)
    publisher._captcha_surface = AsyncMock(return_value=None)
    publisher._slider_captcha_present = AsyncMock(return_value=False)
    on_step = AsyncMock()
    clicks = 0

    async def eval_script(_surface, _script, *, default, _func, _arg):
        nonlocal clicks
        if _func == bilibili._MARK_EXISTING_SUCCESS_UI_JS:
            return True
        if _func == bilibili._CLICK_PUBLISH_JS:
            clicks += 1
            if isinstance(click_result, Exception):
                raise click_result
            return click_result
        return default

    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())

    class Page:
        url = "https://member.bilibili.com/platform/upload/text/new-edit"

    with pytest.raises(UnknownError, match="已等待本次页面反馈"):
        await publisher._click_publish_and_extract(
            Page(), object(), Article(title="标题", content="正文"), on_step
        )

    assert clicks == 1
    on_step.assert_awaited_once_with(
        "提交 B 站专栏最终发布", bilibili.SUBMIT_STATE_FINAL_STARTED
    )
    publisher._click_confirmation_once.assert_not_awaited()
    assert publisher._has_new_success_ui.await_count > 0


@pytest.mark.asyncio
@pytest.mark.parametrize("click_result", [False, RuntimeError("browser channel closed")])
async def test_final_publish_click_uncertain_can_observe_fresh_success(
    monkeypatch, click_result
):
    publisher = BilibiliPublisher()
    publisher._dismiss_popups = AsyncMock()
    publisher._click_confirmation_once = AsyncMock()
    publisher._has_new_publish_error_ui = AsyncMock(return_value=False)
    publisher._has_new_success_ui = AsyncMock(return_value=True)
    on_step = AsyncMock()
    clicks = 0

    async def eval_script(_surface, _script, *, default, _func, _arg):
        nonlocal clicks
        if _func == bilibili._MARK_EXISTING_SUCCESS_UI_JS:
            return True
        if _func == bilibili._CLICK_PUBLISH_JS:
            clicks += 1
            if isinstance(click_result, Exception):
                raise click_result
            return click_result
        return default

    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)

    class Page:
        url = "https://member.bilibili.com/platform/upload/text/new-edit"

    assert await publisher._click_publish_and_extract(
        Page(), object(), Article(title="标题", content="正文"), on_step
    ) == ""
    assert publisher._submission_receipt == "scoped_success_ui"
    assert clicks == 1
    publisher._click_confirmation_once.assert_not_awaited()


@pytest.mark.asyncio
async def test_confirmation_uncertain_observes_late_success_without_reclick(monkeypatch):
    publisher = BilibiliPublisher()
    publisher._dismiss_popups = AsyncMock()
    publisher._click_confirmation_once = AsyncMock(
        side_effect=UnknownError("确认点击结果不明")
    )
    publisher._has_new_publish_error_ui = AsyncMock(return_value=False)
    publisher._has_new_success_ui = AsyncMock(return_value=True)
    on_step = AsyncMock()
    clicks = 0

    async def eval_script(_surface, _script, *, default, _func, _arg):
        nonlocal clicks
        if _func == bilibili._MARK_EXISTING_SUCCESS_UI_JS:
            return True
        if _func == bilibili._CLICK_PUBLISH_JS:
            clicks += 1
            return True
        return default

    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())

    class Page:
        url = "https://member.bilibili.com/platform/upload/text/new-edit"

    assert await publisher._click_publish_and_extract(
        Page(), object(), Article(title="标题", content="正文"), on_step
    ) == ""
    assert publisher._submission_receipt == "scoped_success_ui"
    assert clicks == 1
    publisher._click_confirmation_once.assert_awaited_once()


@pytest.mark.asyncio
async def test_confirmation_checkpoint_error_is_not_hidden_by_observation(monkeypatch):
    publisher = BilibiliPublisher()
    publisher._dismiss_popups = AsyncMock()
    publisher._click_confirmation_once = AsyncMock(
        side_effect=RuntimeError("checkpoint unavailable")
    )
    publisher._has_new_success_ui = AsyncMock()
    on_step = AsyncMock()

    async def eval_script(_surface, _script, *, default, _func, _arg):
        if _func == bilibili._MARK_EXISTING_SUCCESS_UI_JS:
            return True
        if _func == bilibili._CLICK_PUBLISH_JS:
            return True
        return default

    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())

    class Page:
        url = "https://member.bilibili.com/platform/upload/text/new-edit"

    with pytest.raises(RuntimeError, match="checkpoint unavailable"):
        await publisher._click_publish_and_extract(
            Page(), object(), Article(title="标题", content="正文"), on_step
        )
    publisher._has_new_success_ui.assert_not_awaited()


@pytest.mark.asyncio
async def test_final_publish_fresh_success_ui_uses_one_primary_click(monkeypatch):
    publisher = BilibiliPublisher()
    publisher.publish_receipt_timeout_s = 1.0
    publisher._dismiss_popups = AsyncMock()
    publisher._click_confirmation_once = AsyncMock(return_value=False)
    publisher._any_has_r = AsyncMock(side_effect=AssertionError("success receipt must win"))
    publisher._captcha_surface = AsyncMock(return_value=None)
    publisher._slider_captcha_present = AsyncMock(return_value=False)
    publisher._extract_article_url = AsyncMock(
        return_value="https://www.bilibili.com/opus/987654321"
    )
    on_step = AsyncMock()
    clicks = 0

    async def eval_script(_surface, _script, *, default, _func, _arg):
        nonlocal clicks
        if _func == bilibili._MARK_EXISTING_SUCCESS_UI_JS:
            return True
        if _func == bilibili._NEW_PUBLISH_ERROR_UI_JS:
            return False
        if _func == bilibili._NEW_SUCCESS_UI_JS:
            return True
        assert _func == bilibili._CLICK_PUBLISH_JS
        clicks += 1
        return True

    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())

    class Page:
        url = "https://member.bilibili.com/platform/upload/text/new-edit"

    result = await publisher._click_publish_and_extract(
        Page(), object(), Article(title="标题", content="正文"), on_step
    )

    assert result == ""
    assert publisher._submission_receipt == "scoped_success_ui"
    assert clicks == 1
    on_step.assert_awaited_once_with(
        "提交 B 站专栏最终发布", bilibili.SUBMIT_STATE_FINAL_STARTED
    )
    publisher._extract_article_url.assert_not_awaited()
    publisher._any_has_r.assert_not_awaited()


@pytest.mark.asyncio
async def test_final_publish_receipt_timeout_is_unknown_without_second_submit(monkeypatch):
    publisher = BilibiliPublisher()
    publisher.publish_receipt_timeout_s = 0.0
    publisher._dismiss_popups = AsyncMock()
    publisher._click_confirmation_once = AsyncMock(return_value=False)
    publisher._extract_article_url = AsyncMock(return_value="")
    on_step = AsyncMock()
    clicks = 0

    async def eval_script(_surface, _script, *, default, _func, _arg):
        nonlocal clicks
        if _func == bilibili._MARK_EXISTING_SUCCESS_UI_JS:
            return True
        if _func == bilibili._CLICK_PUBLISH_JS:
            clicks += 1
            return True
        return ""  # 最终现场文案摘要

    async def no_sleep(_seconds):
        return None

    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)
    monkeypatch.setattr(bilibili.asyncio, "sleep", no_sleep)

    class Page:
        url = "https://member.bilibili.com/platform/upload/text/new-edit"

    with pytest.raises(UnknownError, match="本次提交的明确成功回执"):
        await publisher._click_publish_and_extract(
            Page(), object(), Article(title="标题", content="正文"), on_step
        )

    assert clicks == 1
    publisher._click_confirmation_once.assert_awaited_once()
    publisher._extract_article_url.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("management_match_count", "case_name"),
    [(0, "no-current-article"), (2, "ambiguous-same-title")],
)
async def test_success_toast_without_unique_management_receipt_is_unknown_and_never_retries_submit(
    monkeypatch, management_match_count, case_name
):
    publisher = BilibiliPublisher()
    publisher.publish_receipt_timeout_s = 0.01
    publisher._dismiss_popups = AsyncMock()
    publisher._click_confirmation_once = AsyncMock(return_value=False)
    publisher._captcha_surface = AsyncMock(return_value=None)
    publisher._slider_captcha_present = AsyncMock(return_value=False)
    on_step = AsyncMock()
    publish_clicks = 0
    management_reads = 0

    class ForbiddenLocator:
        @property
        def first(self):
            raise AssertionError(f"{case_name}: ambiguous/missing result must not be clicked")

    class ManagementFrame:
        url = "https://member.bilibili.com/platform/opus/management"

        def locator(self, _selector):
            return ForbiddenLocator()

    management_frame = ManagementFrame()

    class Context:
        pages = []

    class Page:
        url = "https://member.bilibili.com/platform/upload/text/new-edit"
        frames = [management_frame]
        context = Context()

        async def goto(self, *_args, **_kwargs):
            return None

        async def wait_for_load_state(self, *_args, **_kwargs):
            return None

    page = Page()
    page.context.pages = [page]

    async def eval_script(surface, _script, *, default, _func, _arg):
        nonlocal publish_clicks, management_reads
        if _func == bilibili._MARK_EXISTING_SUCCESS_UI_JS:
            return True
        if _func == bilibili._NEW_PUBLISH_ERROR_UI_JS:
            return False
        if _func == bilibili._NEW_SUCCESS_UI_JS:
            return False
        if _func == bilibili._CLICK_PUBLISH_JS:
            publish_clicks += 1
            return True
        if _func == bilibili._FIND_READ_CV_JS:
            return ""
        if _func == bilibili._BODY_REGEX_TEST_JS:
            return "发布成功" in str(_arg)
        if _func == bilibili._CLICK_COLUMN_TAB_JS:
            assert surface is management_frame
            return True
        if _func == bilibili._MARK_UNIQUE_TITLE_JS:
            assert surface is management_frame
            assert _arg == "唯一回执测试标题"
            management_reads += 1
            return {"count": management_match_count, "title": "", "href": ""}
        if "document.body?document.body.innerText" in _func:
            return "发布成功"
        raise AssertionError(f"unexpected script for {case_name}")

    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())

    with pytest.raises(UnknownError, match="本次提交的明确成功回执"):
        await publisher._click_publish_and_extract(
            page,
            object(),
            Article(title="唯一回执测试标题", content="正文"),
            on_step,
        )

    assert publish_clicks == 1
    assert management_reads == 0
    on_step.assert_awaited_once_with(
        "提交 B 站专栏最终发布", bilibili.SUBMIT_STATE_FINAL_STARTED
    )
    publisher._click_confirmation_once.assert_awaited_once()


@pytest.mark.asyncio
@pytest.mark.parametrize("fresh_error", [False, True])
async def test_auto_content_list_navigation_stays_unknown_without_receipt(
    monkeypatch, fresh_error
) -> None:
    publisher = BilibiliPublisher()
    publisher._dismiss_popups = AsyncMock()
    publisher._click_confirmation_once = AsyncMock(return_value=False)
    publisher._has_new_success_ui = AsyncMock(return_value=False)
    publisher._has_new_publish_error_ui = AsyncMock(return_value=fresh_error)
    publisher._captcha_surface = AsyncMock(return_value=None)
    publisher._slider_captcha_present = AsyncMock(return_value=False)
    publisher._any_has_r = AsyncMock(return_value=False)
    publisher.publish_receipt_timeout_s = 0.01
    clicks = 0

    class Page:
        url = "https://member.bilibili.com/platform/upload/text/new-edit"

    page = Page()

    async def eval_script(_surface, _script, *, default, _func, _arg):
        nonlocal clicks
        if _func == bilibili._MARK_EXISTING_SUCCESS_UI_JS:
            return True
        if _func == bilibili._CLICK_PUBLISH_JS:
            clicks += 1
            page.url = "https://member.bilibili.com/platform/upload-manager/opus"
            return True
        return default

    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())
    on_step = AsyncMock()
    if fresh_error:
        with pytest.raises(ContentRejectedError):
            await publisher._click_publish_and_extract(
                page, object(), Article(title="标题", content="正文"), on_step
            )
        assert publisher._submission_receipt is None
    else:
        with pytest.raises(UnknownError, match="无法区分已收稿与草稿"):
            await publisher._click_publish_and_extract(
                page, object(), Article(title="标题", content="正文"), on_step
            )
        assert publisher._submission_receipt is None
    assert clicks == 1
    on_step.assert_awaited_once_with(
        "提交 B 站专栏最终发布", bilibili.SUBMIT_STATE_FINAL_STARTED
    )
    publisher._click_confirmation_once.assert_not_awaited()
    if not fresh_error:
        publisher._has_new_success_ui.assert_awaited_with(page, None)
    else:
        publisher._has_new_success_ui.assert_not_awaited()
    publisher._any_has_r.assert_not_awaited()


@pytest.mark.asyncio
async def test_auto_content_list_accepts_only_fresh_success_ui(monkeypatch) -> None:
    publisher = BilibiliPublisher()
    publisher._dismiss_popups = AsyncMock()
    publisher._click_confirmation_once = AsyncMock(return_value=False)
    publisher._has_new_publish_error_ui = AsyncMock(return_value=False)
    publisher._has_new_success_ui = AsyncMock(return_value=True)
    publisher._captcha_surface = AsyncMock(return_value=None)

    class Page:
        url = "https://member.bilibili.com/platform/upload/text/new-edit"

    page = Page()
    clicks = 0

    async def eval_script(_surface, _script, *, default, _func, _arg):
        nonlocal clicks
        if _func == bilibili._MARK_EXISTING_SUCCESS_UI_JS:
            return True
        if _func == bilibili._CLICK_PUBLISH_JS:
            clicks += 1
            page.url = "https://member.bilibili.com/platform/upload-manager/opus"
            return True
        return default

    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())
    result = await publisher._click_publish_and_extract(
        page, object(), Article(title="标题", content="正文"), AsyncMock()
    )
    assert result == ""
    assert publisher._submission_receipt == "scoped_success_ui"
    publisher._has_new_success_ui.assert_awaited_once_with(page, None)
    publisher._click_confirmation_once.assert_not_awaited()
    assert clicks == 1


@pytest.mark.asyncio
async def test_content_list_requires_exact_auto_route() -> None:
    publisher = BilibiliPublisher()
    before = "https://member.bilibili.com/platform/upload/text/new-edit"

    class Page:
        url = publisher.content_url

    page = Page()
    assert publisher._is_post_submit_content_list_route(page, before)

    page.url = before
    assert not publisher._is_post_submit_content_list_route(page, before)
    page.url = "https://member.bilibili.com/platform/home"
    assert not publisher._is_post_submit_content_list_route(page, before)


@pytest.mark.asyncio
async def test_management_receipt_requires_unique_title_and_stable_id(monkeypatch):
    publisher = BilibiliPublisher()

    class ManagementFrame:
        url = "https://member.bilibili.com/platform/opus/management"

        def locator(self, _selector):
            raise AssertionError("stable href should not require an extra click")

    management_frame = ManagementFrame()

    class Page:
        frames = [management_frame]

        async def goto(self, *_args, **_kwargs):
            return None

        async def wait_for_load_state(self, *_args, **_kwargs):
            return None

    async def eval_script(surface, _script, *, default, _func, _arg):
        assert surface is management_frame
        if _func == bilibili._CLICK_COLUMN_TAB_JS:
            return True
        if _func == bilibili._MARK_UNIQUE_TITLE_JS:
            assert _arg == "唯一回执测试标题"
            return {
                "count": 1,
                "title": "唯一回执测试标题",
                "href": "https://www.bilibili.com/opus/987654321?from=manager",
            }
        raise AssertionError("unexpected management script")

    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())

    assert await publisher._extract_article_url(Page(), "唯一回执测试标题") == (
        "https://www.bilibili.com/opus/987654321"
    )


@pytest.mark.asyncio
async def test_confirmation_continuation_runs_once_immediately_before_click(monkeypatch):
    publisher = BilibiliPublisher()
    frame = object()
    page = object()
    events: list[str] = []

    async def eval_script(surface, _script, *, default, _func, _arg):
        if _func == bilibili._NEW_PUBLISH_ERROR_UI_JS:
            return False
        if _func == bilibili._NEW_SUCCESS_UI_JS:
            return False
        if _func == bilibili._HAS_CONFIRM_JS:
            return "ready" if surface is frame else "none"
        if _func == bilibili._CLICK_CONFIRM_JS:
            events.append("click")
            return True
        raise AssertionError("unexpected script")

    async def on_step(_message, state):
        assert state == "final_submit_continuation"
        events.append("continuation")

    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)

    assert await publisher._click_confirmation_once(page, frame, on_step) is True
    assert events == ["continuation", "click"]


@pytest.mark.asyncio
async def test_fresh_failure_vetoes_old_confirmation_before_any_click(monkeypatch):
    publisher = BilibiliPublisher()
    publisher._has_new_publish_error_ui = AsyncMock(return_value=True)
    publisher._has_new_success_ui = AsyncMock(return_value=True)
    eval_script = AsyncMock(side_effect=AssertionError("old confirmation must not be probed"))
    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)
    on_step = AsyncMock()

    with pytest.raises(ContentRejectedError, match="明确失败"):
        await publisher._click_confirmation_once(object(), object(), on_step)

    on_step.assert_not_awaited()
    eval_script.assert_not_awaited()
    publisher._has_new_success_ui.assert_not_awaited()
    assert "请勿频繁" in bilibili._NEW_PUBLISH_ERROR_UI_JS
    assert "审核未通过" not in bilibili._NEW_PUBLISH_ERROR_UI_JS


@pytest.mark.asyncio
async def test_confirmation_checkpoint_failure_blocks_click(monkeypatch):
    publisher = BilibiliPublisher()
    clicks = 0
    frame = object()
    page = object()

    async def eval_script(surface, _script, *, default, _func, _arg):
        nonlocal clicks
        if _func == bilibili._NEW_PUBLISH_ERROR_UI_JS:
            return False
        if _func == bilibili._NEW_SUCCESS_UI_JS:
            return False
        if _func == bilibili._HAS_CONFIRM_JS:
            return "ready" if surface is frame else "none"
        if _func == bilibili._CLICK_CONFIRM_JS:
            clicks += 1
            return True
        raise AssertionError("unexpected script")

    async def on_step(_message, _state):
        raise RuntimeError("checkpoint failed")

    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)

    with pytest.raises(RuntimeError, match="checkpoint failed"):
        await publisher._click_confirmation_once(page, frame, on_step)
    assert clicks == 0


@pytest.mark.asyncio
async def test_confirmation_click_exception_is_unknown_without_scanning_next_surface(
    monkeypatch,
):
    publisher = BilibiliPublisher()
    frame = object()
    page = object()
    surfaces: list[object] = []

    async def eval_script(surface, _script, *, default, _func, _arg):
        if _func == bilibili._NEW_PUBLISH_ERROR_UI_JS:
            return False
        if _func == bilibili._NEW_SUCCESS_UI_JS:
            return False
        if _func == bilibili._HAS_CONFIRM_JS:
            surfaces.append(surface)
            return "ready" if surface is frame else "none"
        if _func == bilibili._CLICK_CONFIRM_JS:
            raise RuntimeError("browser channel closed")
        raise AssertionError("unexpected script")

    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)

    with pytest.raises(UnknownError, match="禁止再次点击"):
        await publisher._click_confirmation_once(frame=frame, page=page, on_step=AsyncMock())

    assert surfaces == [frame, page, frame]


@pytest.mark.asyncio
@pytest.mark.parametrize("receipt_at", ["before_probe", "during_checkpoint", "during_click"])
async def test_confirmation_stops_when_explicit_success_arrives(monkeypatch, receipt_at):
    publisher = BilibiliPublisher()
    frame = object()
    page = object()
    events: list[str] = []
    success = receipt_at == "before_probe"

    async def eval_script(surface, _script, *, default, _func, _arg):
        if _func == bilibili._NEW_PUBLISH_ERROR_UI_JS:
            return False
        if _func == bilibili._NEW_SUCCESS_UI_JS:
            return success
        if _func == bilibili._HAS_CONFIRM_JS:
            return "ready" if surface is frame else "none"
        if _func == bilibili._CLICK_CONFIRM_JS:
            assert receipt_at == "during_click"
            return "success"  # JS saw the receipt before dispatching a click.
        raise AssertionError("unexpected script")

    async def on_step(_message, state):
        nonlocal success
        events.append(state)
        if receipt_at == "during_checkpoint":
            success = True

    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)

    assert await publisher._click_confirmation_once(page, frame, on_step) is False
    assert publisher._submission_receipt == "scoped_success_ui"
    assert events == ([] if receipt_at == "before_probe" else ["final_submit_continuation"])


@pytest.mark.asyncio
async def test_ambiguous_confirmation_panels_fail_before_continuation(monkeypatch):
    publisher = BilibiliPublisher()
    on_step = AsyncMock()

    async def eval_script(_surface, _script, *, default, _func, _arg):
        if _func == bilibili._NEW_PUBLISH_ERROR_UI_JS:
            return False
        if _func == bilibili._NEW_SUCCESS_UI_JS:
            return False
        if _func == bilibili._HAS_CONFIRM_JS:
            return "ready"
        raise AssertionError("confirmation click must stay blocked")

    monkeypatch.setattr(bilibili.bk, "eval_script", eval_script)
    with pytest.raises(UnknownError, match="多个页面区域"):
        await publisher._click_confirmation_once(object(), object(), on_step)
    on_step.assert_not_awaited()


@pytest.mark.asyncio
async def test_confirmation_js_requires_unique_explicit_action_in_publish_dialog():
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        page = await browser.new_page()
        try:
            await page.set_content(
                '<button id="outside">确认发布</button>'
                '<div role="dialog" style="width:200px;height:100px">'
                '<span>确认发布这篇专栏？</span><button id="generic">确定</button></div>'
            )
            assert await page.evaluate(bilibili._HAS_CONFIRM_JS) == "none"
            assert await page.evaluate(bilibili._CLICK_CONFIRM_JS) is False

            await page.set_content(
                '<div role="dialog" style="width:200px;height:100px">'
                '<span>确认发布这篇专栏？</span>'
                '<button id="publish" onclick="window.publishClicks=(window.publishClicks||0)+1">'
                '确认发布</button></div>'
            )
            assert await page.evaluate(bilibili._HAS_CONFIRM_JS) == "ready"
            assert await page.evaluate(bilibili._CLICK_CONFIRM_JS) is True
            assert await page.evaluate("window.publishClicks") == 1

            await page.set_content(
                '<div role="dialog" style="width:200px;height:100px">'
                '<button id="publish" onclick="window.publishClicks=(window.publishClicks||0)+1">'
                '确认发布</button></div>'
                '<div class="bili-message" style="width:180px;height:40px">投稿成功</div>'
            )
            assert await page.evaluate(bilibili._HAS_CONFIRM_JS) == "ready"
            await page.evaluate("window.publishClicks=0")
            assert await page.evaluate(bilibili._CLICK_CONFIRM_JS) == "success"
            assert await page.evaluate("window.publishClicks") == 0

            await page.set_content(
                '<div role="dialog" style="width:200px;height:100px">'
                '<button>确认发布</button><button>确定发布</button></div>'
            )
            assert await page.evaluate(bilibili._HAS_CONFIRM_JS) == "ambiguous"
            assert await page.evaluate(bilibili._CLICK_CONFIRM_JS) is False

            await page.set_content(
                '<div role="dialog" class="bili-img-verify" style="width:200px;height:100px">'
                '<button>确认发布</button></div>'
            )
            assert await page.evaluate(bilibili._HAS_CONFIRM_JS) == "none"
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_ordinary_alert_and_generic_review_status_are_not_publish_receipts():
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        page = await browser.new_page()
        try:
            await page.set_content(
                '<div role="alert" style="width:180px;height:40px">发布成功</div>'
                '<div class="bili-message" style="width:180px;height:40px">审核中</div>'
            )
            assert await page.evaluate(bilibili._NEW_SUCCESS_UI_JS) is False
            await page.evaluate(
                "document.body.insertAdjacentHTML('beforeend',"
                "'<div class=\"bili-message\" style=\"width:180px;height:40px\">投稿成功</div>')"
            )
            assert await page.evaluate(bilibili._NEW_SUCCESS_UI_JS) is True
            assert await page.evaluate(bilibili._MARK_EXISTING_SUCCESS_UI_JS) is True
            assert await page.evaluate(bilibili._NEW_SUCCESS_UI_JS) is False
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_image_chooser_rejects_sibling_bilibili_frame_and_missing_owner(monkeypatch):
    publisher = BilibiliPublisher()
    monkeypatch.setattr(publisher, "_ensure_upload_menu_open", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_click_shadow_upload", AsyncMock())
    monkeypatch.setattr(publisher, "_wait_img_count_grew", AsyncMock(return_value=True))

    frame = SimpleNamespace(url="https://member.bilibili.com/york/read-editor")
    sibling = SimpleNamespace(url="https://member.bilibili.com/york/other-frame")

    for element in (
        SimpleNamespace(owner_frame=AsyncMock(return_value=sibling)),
        SimpleNamespace(),
        None,
    ):
        chooser = SimpleNamespace(element=element, set_files=AsyncMock())

        class _Ctx:
            async def __aenter__(self):
                return SimpleNamespace(value=AsyncMock(return_value=chooser)())

            async def __aexit__(self, *_args):
                return False

        page = SimpleNamespace(expect_file_chooser=lambda **_kwargs: _Ctx())
        chooser.page = page
        with pytest.raises(PlatformDownError):
            await publisher._upload_inline_image_once(frame, page, "/tmp/image.jpg", 0)
        chooser.set_files.assert_not_awaited()


def test_formal_publish_params_rejects_double_encoded_json_draft():
    import json
    double_encoded = json.dumps(json.dumps({"isDraft": True}))
    assert bilibili._formal_publish_params(
        {}, {"action": "publish", "content": "<p>正文</p>", "meta": double_encoded}, "content"
    ) is False


@pytest.mark.asyncio
async def test_frame_visible_js_rejects_zero_content_box_iframe_with_border():
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        page = await browser.new_page()
        try:
            await page.set_content(
                '<iframe id="zero" style="width:0;height:0;border:2px solid #000"></iframe>'
                '<iframe id="ok" style="width:200px;height:120px;border:1px solid #000"></iframe>'
            )
            assert await page.locator("#zero").evaluate(bilibili._FRAME_VISIBLE_JS) is False
            assert await page.locator("#ok").evaluate(bilibili._FRAME_VISIBLE_JS) is True
        finally:
            await browser.close()
