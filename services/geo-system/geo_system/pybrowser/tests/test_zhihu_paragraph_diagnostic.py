from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.errors import FormatRepairExhaustedError
from app.api.publish import _pre_submit_diagnostic
from app.publishers import browserkit as bk
from app.publishers import zhihu
from app.schemas import Article


def _category(expected_html: str, actual_html: str) -> str:
    expected = bk.summarize_html_structure(
        expected_html, normalize_quote_paragraphs=True,
    )
    actual = bk.summarize_html_structure(
        actual_html, draft_js_unstyled=True, normalize_quote_paragraphs=True,
    )
    assert expected.paragraph == 31
    assert actual.paragraph == 27
    assert bk.text_coverage(expected, actual) == 1.0
    assert not bk.format_structure_preserved(expected, actual, "rich")
    return zhihu._classify_paragraph_difference(  # noqa: SLF001
        expected_html, actual_html, expected, actual,
    )


def _draft(blocks: list[tuple[str, bool]]) -> str:
    def block(text: str, marked: bool) -> str:
        attrs = ' data-block="true"' if marked else ""
        return f"<div{attrs}>{text}</div>"

    return '<div data-contents="true">' + "".join(
        block(text, marked) for text, marked in blocks
    ) + "</div>"


def test_zhihu_diagnostic_distinguishes_four_merged_paragraphs() -> None:
    paragraphs = [f"段{index:02d}" for index in range(31)]
    expected = "".join(f"<p>{text}</p>" for text in paragraphs)
    merged = [paragraphs[2 * i] + paragraphs[2 * i + 1] for i in range(4)]
    actual = _draft([(text, True) for text in merged + paragraphs[8:]])
    assert _category(expected, actual) == "merged"
    nested_editor = actual.replace(
        f'<div data-block="true">{merged[0]}</div>',
        f'<div data-block="true"><div data-contents="true">{merged[0]}</div></div>',
        1,
    )
    assert _category(expected, nested_editor) == "other"


def test_zhihu_diagnostic_distinguishes_four_unmarked_draft_blocks() -> None:
    paragraphs = [f"段{index:02d}" for index in range(31)]
    expected = "".join(f"<p>{text}</p>" for text in paragraphs)
    actual = _draft([(text, index >= 4) for index, text in enumerate(paragraphs)])
    assert _category(expected, actual) == "unmarked"


def test_zhihu_diagnostic_distinguishes_four_omitted_empty_paragraphs() -> None:
    paragraphs = [f"段{index:02d}" for index in range(27)]
    expected = "<p></p>" * 4 + "".join(f"<p>{text}</p>" for text in paragraphs)
    actual = _draft([(text, True) for text in paragraphs])
    assert _category(expected, actual) == "empty_omitted"


def test_zhihu_diagnostic_keeps_quote_anchors_and_rejects_other_changes() -> None:
    paragraphs = [f"段{index:02d}" for index in range(31)]
    expected = (
        "".join(f"<p>{text}</p>" for text in paragraphs[:10])
        + "<blockquote><p>引用</p></blockquote>"
        + "".join(f"<p>{text}</p>" for text in paragraphs[10:])
    )
    merged = [paragraphs[2 * i] + paragraphs[2 * i + 1] for i in range(4)]
    actual_blocks = "".join(
        f'<div data-block="true">{text}</div>' for text in merged + paragraphs[8:10]
    )
    actual_blocks += '<blockquote data-block="true">引用</blockquote>'
    actual_blocks += "".join(
        f'<div data-block="true">{text}</div>' for text in paragraphs[10:]
    )
    actual = f'<div data-contents="true">{actual_blocks}</div>'
    assert _category(expected, actual) == "merged"
    changed_quote = actual.replace(
        '<blockquote data-block="true">引用</blockquote>',
        '<blockquote data-block="true"><p>引</p><p>用</p></blockquote>',
    )
    assert _category(expected, changed_quote) == "other"


@pytest.mark.asyncio
async def test_zhihu_paragraph_diagnostic_uses_only_first_editor_readback() -> None:
    paragraphs = [f"段{index:02d}" for index in range(31)]
    merged = [paragraphs[2 * i] + paragraphs[2 * i + 1] for i in range(4)]
    markup = _draft([(text, True) for text in merged + paragraphs[8:]])
    reads = 0

    class Body:
        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def inner_html(self, **_kwargs):
            nonlocal reads
            reads += 1
            return markup

    class Page:
        def locator(self, _selector):
            return Body()

    publisher = zhihu.ZhihuPublisher()
    state, _actual = await publisher._body_readback_state(  # noqa: SLF001
        Page(), Article(title="测试", content="\n\n".join(paragraphs)),
    )
    assert state == "paragraph_mismatch"
    assert publisher._paragraph_diagnostic == "merged"  # noqa: SLF001
    assert reads == 1


@pytest.mark.asyncio
async def test_zhihu_paragraph_failure_persists_fixed_category_before_submit() -> None:
    paragraphs = [f"私密段{index:02d}" for index in range(31)]
    merged = [paragraphs[2 * i] + paragraphs[2 * i + 1] for i in range(4)]
    markup = _draft([(text, True) for text in merged + paragraphs[8:]])
    publisher = zhihu.ZhihuPublisher()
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
            return markup

    page = SimpleNamespace(locator=lambda _selector: Body())
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(FormatRepairExhaustedError) as raised:
            await publisher._fill_body(  # noqa: SLF001
                page, Article(title="测试", content="\n\n".join(paragraphs)),
            )
        assert trace.failure_substage == "zhihu_readback_paragraph_merged"
        assert raised.value.format_validation["failure_stage"] == (
            "readback.zhihu.paragraph_mismatch"
        )
        persisted = _pre_submit_diagnostic(trace).model_dump()
        assert persisted["failure_substage"] == "zhihu_readback_paragraph_merged"
        assert "私密段" not in str(persisted)
        assert "私密段" not in str(raised.value)
    finally:
        bk.clear_pre_submit_trace()
    paste.assert_awaited_once()
