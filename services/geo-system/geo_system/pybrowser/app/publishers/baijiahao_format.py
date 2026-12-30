"""Compare Baijiahao UEditor content after its observed HTML normalization.

The current editor maps every heading level to ``h3``, wraps a list item or
table cell's single paragraph in ``p``, unwraps ``pre > code``, and adds empty
paragraphs. It can also serialize a styled ``th`` as an equivalently styled
``td``. These changes were observed on the authenticated editor and after
draft reload. All other semantic structure and ordered visible text remain
strict.
"""

from __future__ import annotations

import re
from dataclasses import dataclass, field
from html import escape
from html.parser import HTMLParser

from . import browserkit as bk


_VOID = frozenset({
    "area", "base", "br", "col", "embed", "hr", "img", "input", "link",
    "meta", "param", "source", "track", "wbr",
})
_HEADINGS = frozenset({"h1", "h2", "h3", "h4", "h5", "h6"})
_SINGLE_PARAGRAPH_CONTAINERS = frozenset({"li", "th", "td"})
_TABLE_CELLS = frozenset({"th", "td"})


@dataclass(slots=True)
class _Node:
    tag: str
    attrs: list[tuple[str, str | None]] = field(default_factory=list)
    children: list[_Node | str] = field(default_factory=list)


class _FragmentParser(HTMLParser):
    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.root = _Node("root")
        self.stack = [self.root]

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        node = _Node(tag, attrs)
        self.stack[-1].children.append(node)
        if tag not in _VOID:
            self.stack.append(node)

    def handle_startendtag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        self.stack[-1].children.append(_Node(tag, attrs))

    def handle_endtag(self, tag: str) -> None:
        for index in range(len(self.stack) - 1, 0, -1):
            if self.stack[index].tag == tag:
                del self.stack[index:]
                return

    def handle_data(self, data: str) -> None:
        self.stack[-1].children.append(data)


def _has_content(node: _Node | str) -> bool:
    if isinstance(node, str):
        return bool(node.strip())
    if node.tag in {"img", "hr", "video", "audio", "iframe"}:
        return True
    return any(_has_content(child) for child in node.children)


def _has_bold_style(node: _Node) -> bool:
    style = next(
        (value or "" for key, value in node.attrs if key.lower() == "style"), "",
    )
    match = re.search(r"font-weight\s*:\s*([^;]+)", style, flags=re.I)
    if not match:
        return False
    weight = match.group(1).strip().lower()
    if weight in {"bold", "bolder"}:
        return True
    number = re.match(r"\d+", weight)
    return bool(number and int(number.group(0)) >= 600)


def _strip_font_weight_style(node: _Node) -> None:
    cleaned: list[tuple[str, str | None]] = []
    for key, value in node.attrs:
        if key.lower() != "style" or not value:
            cleaned.append((key, value))
            continue
        decls = [
            part.strip() for part in value.split(";")
            if part.strip() and not re.match(r"font-weight\s*:", part.strip(), flags=re.I)
        ]
        if decls:
            cleaned.append((key, "; ".join(decls)))
    node.attrs = cleaned


def _normalize(node: _Node, *, in_table: bool = False) -> None:
    table_scope = in_table or node.tag == "table"
    for child in node.children:
        if isinstance(child, _Node):
            _normalize(child, in_table=table_scope)
    if node.tag in _HEADINGS:
        node.tag = "h3"
    if node.tag in _SINGLE_PARAGRAPH_CONTAINERS | {"pre"}:
        content = [child for child in node.children if _has_content(child)]
        wrapper = "p" if node.tag in _SINGLE_PARAGRAPH_CONTAINERS else "code"
        if len(content) == 1 and isinstance(content[0], _Node) and content[0].tag == wrapper:
            node.children = content[0].children
    # UEditor V2 may strip inline ``font-weight`` from ``th`` (since ``th`` is
    # natively bold) or demote a styled ``th`` to an equivalently bold ``td``.
    # ``_table_header_signature`` already verifies cell-by-cell header presence,
    # so normalize both reviewed header forms to plain ``th`` without redundant
    # ``font-weight`` styling. Plain ``th`` -> plain ``td`` still fails closed.
    if table_scope and (node.tag == "th" or (node.tag == "td" and _has_bold_style(node))):
        node.tag = "th"
        _strip_font_weight_style(node)
    node.children = [
        child for child in node.children
        if not (isinstance(child, _Node) and child.tag == "p" and not _has_content(child))
    ]


def _serialize(node: _Node | str) -> str:
    if isinstance(node, str):
        return escape(node, quote=False)
    children = "".join(_serialize(child) for child in node.children)
    if node.tag == "root":
        return children
    attrs = "".join(
        f" {key}" if value is None else f' {key}="{escape(value, quote=True)}"'
        for key, value in node.attrs
    )
    if node.tag in _VOID:
        return f"<{node.tag}{attrs}>"
    return f"<{node.tag}{attrs}>{children}</{node.tag}>"


def _walk(node: _Node):
    yield node
    for child in node.children:
        if isinstance(child, _Node):
            yield from _walk(child)


def _table_header_signature(root: _Node) -> tuple[str, ...]:
    """Identify reviewed table-header representations without retaining text."""
    signature: list[str] = []
    cell_index = 0

    def visit(node: _Node, in_table: bool = False) -> None:
        nonlocal cell_index
        table_scope = in_table or node.tag == "table"
        if table_scope and node.tag in _TABLE_CELLS:
            summary = bk.summarize_html_structure(_serialize(node))
            if node.tag == "th" or (node.tag == "td" and _has_bold_style(node)):
                signature.append(
                    f"{cell_index}:{summary.text_length}:{summary.text_fingerprint}"
                )
            cell_index += 1
        for child in node.children:
            if isinstance(child, _Node):
                visit(child, table_scope)

    visit(root)
    return tuple(signature)


def _canonical(html: str) -> tuple[bk.StructureSummary, int, tuple[str, ...]]:
    parser = _FragmentParser()
    parser.feed(html)
    parser.close()
    table_headers = _table_header_signature(parser.root)
    _normalize(parser.root)
    pre_count = sum(1 for node in _walk(parser.root) if node.tag == "pre")
    return (
        bk.summarize_html_structure(_serialize(parser.root)),
        pre_count,
        table_headers,
    )


def compare_format(
    expected_html: str, actual_html: str,
) -> tuple[bool, bk.StructureSummary, bk.StructureSummary]:
    """Require complete text, media identities, and supported semantic layout."""
    expected, expected_pre, expected_table_headers = _canonical(expected_html)
    actual, actual_pre, actual_table_headers = _canonical(actual_html)
    preserved = (
        expected_pre == actual_pre
        and expected_table_headers == actual_table_headers
        and bk.format_structure_preserved(expected, actual, "rich")
    )
    return preserved, expected, actual


def format_preserved(expected_html: str, actual_html: str) -> bool:
    return compare_format(expected_html, actual_html)[0]
