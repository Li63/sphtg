"""A ProseMirror quote wrapper is acceptable only with complete readback."""

from __future__ import annotations

from unittest.mock import AsyncMock

import pytest

from app.publishers import toutiao as tt
from app.publishers.page_rules import load_toutiao_page_rules
from app.publishers.toutiao import ToutiaoPublisher


def _preserved(markdown: str, html: str) -> bool:
    expected = tt._summarize_authoritative_body(markdown)
    actual = tt._summarize_mapped_body(
        html, {}, normalize_single_container_paragraphs=True,
    )
    return tt._toutiao_single_quote_wrapper_preserved(
        expected, actual, html, {},
        relax_heading_scope=True, relax_table_cell_kind=True,
    )


def test_exactly_one_direct_paragraph_per_quote_preserves_complete_body() -> None:
    markdown = "前段\n\n> 引用甲\n\n中段\n\n> 引用乙\n\n后段"
    actual = (
        "<p>前段</p><blockquote><p>引用甲</p></blockquote>"
        "<p>中段</p><blockquote><p>引用乙</p></blockquote><p>后段</p>"
    )
    assert _preserved(markdown, actual)
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = load_toutiao_page_rules()
    assert publisher._strict_quote_wrapper_enabled()
    publisher._candidate_page_rules = load_toutiao_page_rules(version="2026-12-05.5")
    assert not publisher._strict_quote_wrapper_enabled()


@pytest.mark.parametrize("actual", [
    "<p>前段</p><blockquote><p>引用甲</p><p>引用乙</p></blockquote><p>后段</p>",
    "<p>前段</p><blockquote><p>引用甲</p></blockquote><p>后段</p><p></p>",
    "<p>前段后段</p><blockquote><p>引用甲</p></blockquote><p>引用乙</p>",
    "<p>前段</p><blockquote><p>引用乙</p></blockquote><p>引用甲</p><p>后段</p>",
    "<p>前段</p><blockquote><p>引用甲</p><blockquote>引用乙</blockquote></blockquote><p>后段</p>",
    "<p>前段</p><blockquote>引用甲<p>引用乙</p></blockquote><p>后段</p>",
    "<p>前段</p><blockquote><p>引用甲</p></blockquote><p>后段</p>",
])
def test_quote_wrapper_never_masks_missing_or_changed_structure(actual: str) -> None:
    assert not _preserved("前段\n\n> 引用甲\n\n> 引用乙\n\n后段", actual)


def test_quote_wrapper_preserves_other_format_constraints() -> None:
    markdown = "前段\n\n> 引用甲\n\n**加粗**后段"
    assert not _preserved(
        markdown,
        "<p>前段</p><blockquote><p>引用甲</p></blockquote><p>加粗后段</p>",
    )


@pytest.mark.asyncio
async def test_candidate_observation_binds_quote_proof_to_current_readback(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    markdown = "前段\n\n> 引用甲\n\n后段"
    html = "<p>前段</p><blockquote><p>引用甲</p></blockquote><p>后段</p>"
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = load_toutiao_page_rules()
    publisher._body_source_map = {}
    readback = AsyncMock(return_value=(html, "present"))
    monkeypatch.setattr(publisher, "_read_candidate_body_after_write", readback)

    expected = tt._summarize_authoritative_body(markdown)
    actual, state, complete, stable = await publisher._observe_body_write(
        object(), expected,
    )
    assert state == "present"
    assert complete and stable
    assert actual.paragraph == expected.paragraph + expected.blockquote
    assert publisher._quote_wrapper_preserved
    assert readback.await_count == 2

    publisher._candidate_page_rules = load_toutiao_page_rules(version="2026-12-05.5")
    await publisher._observe_body_write(object(), expected)
    assert not publisher._quote_wrapper_preserved
