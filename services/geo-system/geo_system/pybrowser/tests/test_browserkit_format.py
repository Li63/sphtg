from __future__ import annotations

from dataclasses import replace

import pytest

from app.publishers import browserkit as bk
from app.publishers import registry


def test_markdown_structure_summary_covers_publish_format_contract() -> None:
    summary = bk.summarize_markdown_structure(
        """## 标题

正文 **加粗**。

- 项目一
- 项目二

> 引用

| 名称 | 值 |
| --- | --- |
| A | B |
"""
    )

    assert summary.text_length > 0
    assert summary.heading == 1
    assert summary.bold == 1
    assert summary.list_item == 2
    assert summary.blockquote == 1
    assert summary.table == 1


def test_html_structure_summary_recognizes_inline_bold_style() -> None:
    summary = bk.summarize_html_structure(
        '<h3>标题</h3><p><span style="font-weight: 700">重点</span></p>'
    )

    assert summary.heading == 1
    assert summary.bold == 1
    assert summary.text_length == 4


def test_structure_summary_tracks_non_text_rich_semantics() -> None:
    summary = bk.summarize_html_structure(
        '<p><em>斜体</em><a href="https://example.test">链接</a>'
        '<code>code</code><img src="https://example.test/a.png"></p>'
    )

    assert summary.italic == 1
    assert summary.link == 1
    assert summary.code == 1
    assert summary.image == 1


def test_single_prosemirror_paragraph_wrappers_preserve_strict_structure() -> None:
    expected_html = (
        '<p>正文</p><ul><li>甲</li><li>乙</li></ul>'
        '<table><tr><th>项目</th><th>值</th></tr>'
        '<tr><td>价格</td><td>三</td></tr></table>'
    )
    editor_html = (
        '<p>正文</p><ul><li><p>甲</p></li><li><p>乙</p></li></ul>'
        '<table><tr><th><p>项目</p></th><th><p>值</p></th></tr>'
        '<tr><td><p>价格</p></td><td><p>三</p></td></tr></table>'
    )
    expected = bk.summarize_html_structure(
        expected_html, normalize_single_container_paragraphs=True,
    )
    actual = bk.summarize_html_structure(
        editor_html, normalize_single_container_paragraphs=True,
    )

    assert expected.paragraph == actual.paragraph == 1
    assert expected.list_item == actual.list_item == 2
    assert expected.table == actual.table == 1
    assert bk.format_structure_preserved(expected, actual, "rich")
    assert not bk.format_structure_preserved(
        bk.summarize_html_structure(expected_html),
        bk.summarize_html_structure(editor_html), "rich",
    )


@pytest.mark.parametrize(
    "changed",
    [
        '<ul><li><p>甲</p><p>乙</p></li></ul>',
        '<ul><li>甲<p>乙</p></li></ul>',
        '<ul><li><div><p>甲乙</p></div></li></ul>',
        '<ul><li><p>乙甲</p></li></ul>',
    ],
)
def test_prosemirror_wrapper_normalization_rejects_changed_list(changed: str) -> None:
    expected = bk.summarize_html_structure(
        '<ul><li>甲乙</li></ul>', normalize_single_container_paragraphs=True,
    )
    actual = bk.summarize_html_structure(
        changed, normalize_single_container_paragraphs=True,
    )
    assert not bk.format_structure_preserved(expected, actual, "rich")


@pytest.mark.parametrize("lost_field", ["italic", "link", "code", "image"])
def test_rich_gate_rejects_loss_of_non_text_semantics(lost_field: str) -> None:
    expected = bk.StructureSummary(
        text_length=20, italic=1, link=1, code=1, image=1
    )
    values = {
        "text_length": 20,
        "italic": 1,
        "link": 1,
        "code": 1,
        "image": 1,
    }
    values[lost_field] = 0

    assert not bk.format_structure_preserved(
        expected, bk.StructureSummary(**values), "rich"
    )


class _PlainTextOnlyPage:
    """模拟拒绝 text/html、只消费 text/plain 的富文本编辑器。"""

    def __init__(self) -> None:
        self.inner_html = ""
        self.paste_script = ""

    async def evaluate(self, script: str, arg):
        if isinstance(arg, list):
            self.paste_script = script
            # HTML-only 的 text/plain 为空，因此该编辑器不会产生任何正文。
            if "setData('text/plain', '')" not in script:
                self.inner_html = "普通纯文本"
            return True
        return self.inner_html


@pytest.mark.asyncio
async def test_rich_paste_is_not_success_when_editor_only_accepts_plain_text() -> None:
    page = _PlainTextOnlyPage()

    result = await bk.synthetic_paste_html_checked(
        page,
        ".editor",
        "<h2>标题</h2><p><strong>正文</strong></p>",
        platform="toutiao",
        settle_seconds=0,
    )

    assert result.dispatched is True
    assert result.format_preserved is False
    assert result.reason == "format_structure_mismatch"
    assert "setData('text/html', html)" in page.paste_script
    assert "setData('text/plain', '')" in page.paste_script


class _RichTextPage:
    def __init__(self) -> None:
        self.inner_html = ""

    async def evaluate(self, script: str, arg):
        if isinstance(arg, list):
            self.inner_html = arg[1]
            return True
        return self.inner_html


@pytest.mark.asyncio
async def test_checked_rich_paste_reports_preserved_structure() -> None:
    page = _RichTextPage()
    html = "<h2>标题</h2><ul><li><strong>正文</strong></li></ul>"

    result = await bk.synthetic_paste_html_checked(
        page, ".editor", html, platform="toutiao", settle_seconds=0
    )

    assert result.format_preserved is True
    assert result.expected_structure == result.actual_structure


class _AppendingRichTextPage:
    def __init__(self) -> None:
        self.inner_html = "<p>第一段</p><figure><img src='a.png'></figure>"

    async def evaluate(self, _script: str, arg):
        if isinstance(arg, list):
            self.inner_html += arg[1]
            return True
        return self.inner_html


@pytest.mark.asyncio
async def test_checked_append_validates_only_new_segment() -> None:
    page = _AppendingRichTextPage()
    html = "<h2>第二段</h2><p><strong>重点</strong></p>"

    result = await bk.synthetic_paste_html_checked(
        page,
        ".editor",
        html,
        platform="zhihu",
        settle_seconds=0,
        append=True,
    )

    assert result.format_preserved is True
    assert result.expected_structure == result.actual_structure


def test_platform_capabilities_cover_all_supported_publishers() -> None:
    assert len(bk.PLATFORM_FORMAT_CAPABILITIES) == 20
    assert bk.PLATFORM_FORMAT_CAPABILITIES["toutiao"] == "rich"
    assert bk.PLATFORM_FORMAT_CAPABILITIES["netease"] == "rich_degraded"
    assert bk.PLATFORM_FORMAT_CAPABILITIES["xiaohongshu"] == "plain"


def test_platform_capabilities_exactly_match_runtime_registry() -> None:
    registry.autodiscover()

    assert set(bk.PLATFORM_FORMAT_CAPABILITIES) == set(registry.known())


def test_empty_or_unknown_platform_never_bypasses_format_gate() -> None:
    empty = bk.StructureSummary()
    content = bk.StructureSummary(text_length=2)

    assert bk.format_structure_preserved(empty, empty, "rich") is False
    assert bk.format_structure_preserved(content, empty, "plain") is False


@pytest.mark.parametrize("capability", ["plain", "rich", "rich_degraded"])
def test_format_gate_rejects_same_length_wrong_article(capability: str) -> None:
    expected = bk.summarize_plain_text_structure("这是一篇正确正文")
    actual = bk.summarize_plain_text_structure("这是一篇错误正文")

    assert expected.text_length == actual.text_length
    assert expected.text_fingerprint != actual.text_fingerprint
    assert not bk.format_structure_preserved(expected, actual, capability)


def test_normalized_fingerprint_is_composable_for_segmented_editors() -> None:
    first = bk.summarize_plain_text_structure("第一段")
    second = bk.summarize_plain_text_structure("第二段")
    whole = bk.summarize_plain_text_structure("第一段\n第二段")

    assert bk.combine_text_fingerprints([first, second]) == whole.text_fingerprint


def test_rich_gate_rejects_merged_bold_ranges() -> None:
    expected = bk.summarize_html_structure(
        "<p><strong>甲</strong>乙<strong>丙</strong></p>"
    )
    actual = bk.summarize_html_structure("<p><strong>甲乙丙</strong></p>")

    assert expected.text_fingerprint == actual.text_fingerprint
    assert not bk.format_structure_preserved(expected, actual, "rich")


@pytest.mark.parametrize(
    ("expected_html", "actual_html"),
    [
        ("<h2>标题</h2><p>正文</p>", "<h6>标题</h6><p>正文</p>"),
        ("<p>第一段</p><p>第二段</p>", "<p>第一段第二段</p>"),
        (
            '<p><img alt="甲" src="a.png"><img alt="乙" src="b.png"></p>',
            '<p><img alt="乙" src="b.png"><img alt="甲" src="a.png"></p>',
        ),
        (
            '<p><img alt="配图" src="a.png"><img alt="配图" src="b.png"></p>',
            '<p><img alt="配图" src="b.png"><img alt="配图" src="a.png"></p>',
        ),
        (
            '<p><a href="https://example.test/right">链接</a></p>',
            '<p><a href="https://example.test/wrong">链接</a></p>',
        ),
    ],
)
def test_rich_gate_rejects_semantic_structure_damage(
    expected_html: str, actual_html: str
) -> None:
    expected = bk.summarize_html_structure(expected_html)
    actual = bk.summarize_html_structure(actual_html)

    assert expected.text_fingerprint == actual.text_fingerprint
    assert not bk.format_structure_preserved(expected, actual, "rich")


@pytest.mark.parametrize("capability", ["rich", "rich_degraded"])
@pytest.mark.parametrize(
    ("expected_html", "actual_html"),
    [
        ("<h2>甲</h2>乙", "甲<h2>乙</h2>"),
        (
            '<p><img src="https://x.test/a.png">甲</p>',
            '<p>甲<img src="https://x.test/a.png"></p>',
        ),
        ("<ol><li>甲</li><li>乙</li></ol>", "<ul><li>甲</li><li>乙</li></ul>"),
        (
            "<ul><li>甲<ul><li>乙</li></ul></li></ul>",
            "<ul><li>甲</li><li>乙</li></ul>",
        ),
        (
            "<ul><li>甲乙</li><li>丙</li></ul>",
            "<ul><li>甲</li><li>乙丙</li></ul>",
        ),
        (
            "<table><tr><td>甲</td><td>乙</td></tr>"
            "<tr><td>丙</td><td>丁</td></tr></table>",
            "<table><tr><td>甲</td><td>乙</td><td>丙</td><td>丁</td></tr></table>",
        ),
        (
            "<table><tr><td>甲乙</td><td>丙</td></tr></table>",
            "<table><tr><td>甲</td><td>乙丙</td></tr></table>",
        ),
        ("<blockquote>甲</blockquote><p>乙</p>", "<p>甲</p><blockquote>乙</blockquote>"),
        ("<p><em>甲</em>乙</p>", "<p>甲<em>乙</em></p>"),
        ("<p><code>甲</code>乙</p>", "<p>甲<code>乙</code></p>"),
        (
            '<p><a href="https://example.test/path">甲</a>乙</p>',
            '<p>甲<a href="https://example.test/path">乙</a></p>',
        ),
    ],
)
def test_rich_gates_reject_same_text_and_counts_with_damaged_topology(
    capability: str, expected_html: str, actual_html: str
) -> None:
    expected = bk.summarize_html_structure(expected_html)
    actual = bk.summarize_html_structure(actual_html)

    assert expected.text_fingerprint == actual.text_fingerprint
    assert (
        expected.heading,
        expected.paragraph,
        expected.bold,
        expected.list_item,
        expected.blockquote,
        expected.table,
        expected.image,
        expected.link,
        expected.code,
        expected.italic,
    ) == (
        actual.heading,
        actual.paragraph,
        actual.bold,
        actual.list_item,
        actual.blockquote,
        actual.table,
        actual.image,
        actual.link,
        actual.code,
        actual.italic,
    )
    assert not bk.format_structure_preserved(expected, actual, capability)


def test_rich_degraded_gate_compares_the_platform_mapped_structure() -> None:
    mapped = bk.summarize_html_structure(
        "<p><strong>降级标题</strong></p><p>• 降级列表项</p>"
    )

    assert bk.format_structure_preserved(mapped, mapped, "rich_degraded")


def test_structure_summary_exposes_hashes_not_body_or_link_text() -> None:
    secret = "不可进入跨服务evidence的正文"
    target = "https://private.example.test/secret-target"
    summary = bk.summarize_html_structure(
        f'<blockquote><em><code><a href="{target}">{secret}</a></code></em></blockquote>'
    )

    serialized = repr(summary)
    assert secret not in serialized
    assert target not in serialized
    assert summary.blockquote_fingerprint
    assert summary.heading_fingerprint == ""
    assert summary.italic_fingerprint
    assert summary.code_fingerprint
    assert summary.link_fingerprint
    assert summary.link_target_fingerprint


def test_heading_and_image_anchor_summaries_do_not_expose_scoped_text() -> None:
    secret = "标题与图片锚点正文不可进入evidence"
    summary = bk.summarize_html_structure(
        f'<h2>{secret}</h2><p><img src="https://x.test/a.png">尾文</p>'
    )

    assert secret not in repr(summary)
    assert summary.heading_fingerprint
    assert summary.image_anchor_fingerprint


def test_rich_gate_rejects_unmapped_cdn_rewrite_even_for_unique_image_alt() -> None:
    expected = bk.summarize_html_structure(
        '<p>第一段<img alt="第一张配图" src="https://origin.test/a.png"></p>'
        '<p>第二段<img alt="第二张配图" src="https://origin.test/b.png"></p>'
    )
    actual = bk.summarize_html_structure(
        '<p>第一段<img alt="第一张配图" src="https://cdn.test/x/123"></p>'
        '<p>第二段<img alt="第二张配图" src="https://cdn.test/x/456"></p>'
    )

    assert not bk.format_structure_preserved(expected, actual, "rich")


def test_rich_gate_fails_closed_for_repeated_alt_after_unmapped_cdn_rewrite() -> None:
    expected = bk.summarize_html_structure(
        '<p><img alt="配图" src="https://origin.test/a.png">'
        '<img alt="配图" src="https://origin.test/b.png"></p>'
    )
    actual = bk.summarize_html_structure(
        '<p><img alt="配图" src="https://cdn.test/x/123">'
        '<img alt="配图" src="https://cdn.test/x/456"></p>'
    )

    assert not bk.format_structure_preserved(expected, actual, "rich")


def test_plain_gate_rejects_collapsed_line_boundaries() -> None:
    expected = bk.summarize_plain_text_structure("第一段\n第二段")
    actual = bk.summarize_plain_text_structure("第一段第二段")

    assert expected.text_fingerprint == actual.text_fingerprint
    assert not bk.format_structure_preserved(expected, actual, "plain")


def test_plain_gate_requires_exact_image_count() -> None:
    text = bk.summarize_plain_text_structure("第一段\n第二段")
    expected = replace(text, image=2)

    assert bk.format_structure_preserved(expected, replace(text, image=2), "plain")
    assert not bk.format_structure_preserved(expected, replace(text, image=1), "plain")
    assert not bk.format_structure_preserved(expected, replace(text, image=3), "plain")


def test_body_write_result_keeps_mode_alias_and_reports_coverage() -> None:
    expected = bk.StructureSummary(text_length=200)
    actual = bk.StructureSummary(text_length=199)

    legacy = bk.BodyWriteResult(
        mode="clipboard_html",
        capability="rich",
        expected_structure=expected,
        actual_structure=actual,
        format_preserved=True,
    )
    modern = bk.BodyWriteResult(
        strategy="editor_api",
        capability="rich",
        expected_structure=expected,
        actual_structure=actual,
        format_preserved=True,
    )

    assert legacy.strategy == legacy.mode == "clipboard_html"
    assert modern.strategy == modern.mode == "editor_api"
    assert legacy.text_coverage == pytest.approx(0.995)
    assert legacy.draft_reloaded is False
    assert bk.format_structure_preserved(expected, actual, "rich") is True
    assert not bk.format_structure_preserved(
        expected, bk.StructureSummary(text_length=198), "rich"
    )


def test_text_coverage_rejects_reordered_or_duplicated_text() -> None:
    expected = bk.summarize_plain_text_structure("甲乙丙丁")
    reordered = bk.summarize_plain_text_structure("丁丙乙甲")
    duplicated = bk.summarize_plain_text_structure("甲乙丙丁甲乙丙丁")

    assert bk.text_coverage(expected, reordered) == 0.0
    assert bk.text_coverage(expected, duplicated) == 0.0


@pytest.mark.asyncio
async def test_body_write_dispatches_once_without_readback_or_draft() -> None:
    events: list[str] = []

    async def render(source: str) -> str:
        events.append("render")
        assert source == "## 正文"
        return "<h2>正文</h2><p>内容</p>"

    async def clear() -> None:
        events.append("clear")

    async def write(payload: str) -> bool:
        events.append("write")
        assert payload == "<h2>正文</h2><p>内容</p>"
        return True

    first = bk.BodyWriteStrategy("editor_api", render, clear, write)
    second = bk.BodyWriteStrategy("fallback", render, clear, write)
    result = await bk.execute_body_write_repair(
        authoritative_source="## 正文", capability="rich", strategies=(first, second),
    )
    assert result.dispatched is True
    assert result.strategy == "editor_api"
    assert result.reason == "write_dispatched"
    assert result.format_preserved is False
    assert result.text_coverage == 0
    assert result.actual_structure == bk.StructureSummary()
    assert result.draft_reloaded is False
    assert events == ["render", "clear", "write"]


@pytest.mark.asyncio
@pytest.mark.parametrize("failure", ("false", "exception"))
async def test_body_write_never_retries_after_ambiguous_write(failure: str) -> None:
    calls = {"write": 0}

    async def render(_source: str) -> str:
        return "<p>正文</p>"

    async def clear() -> None:
        return None

    async def write(_payload: str) -> bool:
        calls["write"] += 1
        if failure == "exception":
            raise RuntimeError("result unknown")
        return False

    path = bk.BodyWriteStrategy("first", render, clear, write)
    result = await bk.execute_body_write_repair(
        authoritative_source="正文", capability="rich", strategies=(path, path),
    )
    assert result.dispatched is False
    assert result.reason == "format_repair_exhausted"
    assert calls["write"] == 1
    assert len(result.attempts) == 1


@pytest.mark.asyncio
async def test_body_write_rejects_empty_render_before_touching_editor() -> None:
    calls = {"clear": 0, "write": 0}

    async def render(_source: str) -> str:
        return ""

    async def clear() -> None:
        calls["clear"] += 1

    async def write(_payload: str) -> bool:
        calls["write"] += 1
        return True

    result = await bk.execute_body_write_repair(
        authoritative_source="正文", capability="plain",
        strategies=(bk.BodyWriteStrategy("native_setter", render, clear, write),),
    )
    assert not result.dispatched
    assert calls == {"clear": 0, "write": 0}


@pytest.mark.asyncio
async def test_body_write_rejects_more_than_three_strategies() -> None:
    async def noop(*_args):
        return ""

    path = bk.BodyWriteStrategy("noop", noop, noop, noop)
    with pytest.raises(ValueError, match="at most 3"):
        await bk.execute_body_write_repair(
            authoritative_source="正文", capability="rich",
            strategies=(path, path, path, path),
        )


@pytest.mark.asyncio
async def test_body_write_trace_records_completed_action_only() -> None:
    async def render(_source: str) -> str:
        return "<p>正文</p>"

    async def clear() -> None:
        return None

    async def write(_payload: str) -> bool:
        return True

    trace = bk.start_pre_submit_trace()
    try:
        result = await bk.execute_body_write_repair(
            authoritative_source="正文", capability="rich",
            strategies=(bk.BodyWriteStrategy("first", render, clear, write),),
        )
        assert result.dispatched
        assert trace.stage == "body_write"
        assert trace.attempts[0].terminal_stage == "complete"
    finally:
        bk.clear_pre_submit_trace()
