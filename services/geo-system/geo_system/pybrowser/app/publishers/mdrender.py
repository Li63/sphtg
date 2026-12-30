"""共享 markdown→干净 HTML 渲染 + 行内样式注入(框架模块,不自注册,不归属任何平台)。

来历与隔离原则:这套渲染器最早内嵌在 baijiahao.py(逐字节移植 Go goldmark + inlinestyle)。
新接入平台(微信公众号/小红书/什么值得买)也需要把文章 markdown 渲染成干净 HTML 喂富文本编辑器,
但**为保平台规则隔离(改一处不波及其它平台)**,这里独立成一份共享实现:
  - 本模块不归属任何单一平台,改它需对所有调用方负责;
  - baijiahao.py **保留自己那份内嵌副本、一字不动**(它已真站验证过 2×),不改它=零回归风险。
宁可少量重复,也不让某平台的渲染微调悄悄改变其它平台的产物。

公开 API:
  - render_markdown_to_html(md) -> str:GFM 子集 → 干净 HTML(标题/段落/强调/列表/引用/代码/表格/图片)。
  - apply_inline_style(html) -> str:在干净 HTML 上注入中性灰阶行内样式(对齐 goldmark+inlinestyle 产物)。
  - escape_html(s) -> str:极简 HTML 转义。
两者都 try/except 兜底:渲染/注入异常时退化或原样返回,**绝不让排版美化挡住发文主流程**。
"""

from __future__ import annotations

import re

from ..logging import get_logger

_log = get_logger("publishers.mdrender")

_HTML_TAG_RE = re.compile(r"(?s)<[^>]*>")


def escape_html(s: str) -> str:
    """极简转义,防正文纯文本里的 < & " 破坏 insertHTML/paste 字符串。"""
    return (
        s.replace("&", "&amp;")
        .replace("<", "&lt;")
        .replace(">", "&gt;")
        .replace('"', "&quot;")
        .replace("'", "&#39;")
    )


def visible_rune_len(html: str) -> int:
    """粗估 HTML 去标签、去空白后的可见正文字数(校验注入是否真生效)。"""
    t = _HTML_TAG_RE.sub("", html)
    return len("".join(t.split()))


# ── markdown → 干净 HTML(纯 Python GFM 子集)────────────────────────────────────
_FENCE_RE = re.compile(r"^(\s*)(`{3,}|~{3,})(.*)$")
_FENCE_CLOSE_RE = re.compile(r"^(`{3,}|~{3,})\s*$")
_HEADING_RE = re.compile(r"^(#{1,6})\s+(.*)$")
_HR_RE = re.compile(r"^\s*([-*_])(\s*\1){2,}\s*$")
_UL_RE = re.compile(r"^(\s*)([-*+])\s+(.*)$")
_OL_RE = re.compile(r"^(\s*)(\d+)[.)]\s+(.*)$")
_TABLE_SEP_RE = re.compile(r"^\s*\|?\s*:?-{1,}:?\s*(\|\s*:?-{1,}:?\s*)*\|?\s*$")

_MD_IMAGE_RE = re.compile(r"!\[([^\]]*)\]\(([^)]+)\)")
_MD_LINK_RE = re.compile(r"\[([^\]]+)\]\(([^)]+)\)")
_INLINE_CODE_SPLIT_RE = re.compile(r"(`[^`]+`)")


def render_markdown_to_html(md: str) -> str:
    if not md or not md.strip():
        return ""
    text = md.replace("\r\n", "\n").replace("\r", "\n")
    lines = text.split("\n")
    try:
        return _render_blocks(lines, 0, len(lines))
    except Exception as exc:  # noqa: BLE001 渲染异常不丢正文:退化为逐行转义段落
        _log.debug("markdown 渲染异常,退化为段落", extra={"fields": {"err": str(exc)}})
        return "".join("<p>" + escape_html(ln.strip()) + "</p>" for ln in lines if ln.strip())


def _indent(line: str) -> int:
    return len(line) - len(line.lstrip(" "))


def _render_blocks(lines: list[str], start: int, end: int) -> str:
    out: list[str] = []
    i = start
    while i < end:
        line = lines[i]
        if line.strip() == "":
            i += 1
            continue
        fm = _FENCE_RE.match(line)
        if fm:
            fence_char = fm.group(2)[0]
            i += 1
            buf: list[str] = []
            while i < end:
                cl = lines[i].strip()
                if _FENCE_CLOSE_RE.match(cl) and cl[0] == fence_char:
                    i += 1
                    break
                buf.append(lines[i])
                i += 1
            out.append("<pre><code>" + escape_html("\n".join(buf)) + "</code></pre>")
            continue
        hm = _HEADING_RE.match(line)
        if hm:
            level = len(hm.group(1))
            txt = hm.group(2).strip().rstrip("#").strip()
            out.append(f'<h{level} id="{_slug(txt)}">' + _inline(txt) + f"</h{level}>")
            i += 1
            continue
        if _HR_RE.match(line):
            out.append("<hr>")
            i += 1
            continue
        if line.lstrip().startswith(">"):
            qbuf: list[str] = []
            while i < end and lines[i].lstrip().startswith(">"):
                s = lines[i].lstrip()[1:]
                if s.startswith(" "):
                    s = s[1:]
                qbuf.append(s)
                i += 1
            out.append("<blockquote>" + _render_blocks(qbuf, 0, len(qbuf)) + "</blockquote>")
            continue
        if _UL_RE.match(line) or _OL_RE.match(line):
            html, i = _parse_list(lines, i, end)
            out.append(html)
            continue
        if "|" in line and i + 1 < end and _TABLE_SEP_RE.match(lines[i + 1]):
            html, i = _parse_table(lines, i, end)
            out.append(html)
            continue
        pbuf = [line]
        i += 1
        while i < end:
            ln = lines[i]
            if ln.strip() == "" or _is_block_start(ln):
                break
            pbuf.append(ln)
            i += 1
        out.append("<p>" + _inline(" ".join(x.strip() for x in pbuf)) + "</p>")
    return "".join(out)


def _is_block_start(line: str) -> bool:
    return bool(
        _HEADING_RE.match(line)
        or _HR_RE.match(line)
        or _FENCE_RE.match(line)
        or line.lstrip().startswith(">")
        or _UL_RE.match(line)
        or _OL_RE.match(line)
    )


def _parse_list(lines: list[str], i: int, end: int) -> tuple[str, int]:
    first = lines[i]
    ordered = bool(_OL_RE.match(first))
    tag = "ol" if ordered else "ul"
    item_re = _OL_RE if ordered else _UL_RE
    base = _indent(first)
    items: list[tuple[str, list[str]]] = []
    while i < end:
        line = lines[i]
        if line.strip() == "":
            j = i + 1
            while j < end and lines[j].strip() == "":
                j += 1
            if j < end and item_re.match(lines[j]) and _indent(lines[j]) >= base:
                i = j
                continue
            break
        m = item_re.match(line)
        if not (m and _indent(line) == base):
            break
        content = m.group(3)
        i += 1
        sub: list[str] = []
        while i < end:
            l2 = lines[i]
            if l2.strip() == "":
                j = i + 1
                while j < end and lines[j].strip() == "":
                    j += 1
                if j < end and _indent(lines[j]) > base:
                    sub.append("")
                    i += 1
                    continue
                break
            if (_UL_RE.match(l2) or _OL_RE.match(l2)) and _indent(l2) == base:
                break
            if _indent(l2) > base or not _is_block_start(l2):
                sub.append(l2)
                i += 1
                continue
            break
        items.append((content, sub))
    parts = ["<" + tag + ">"]
    for content, sub in items:
        inner = _inline(content.strip())
        if any(s.strip() for s in sub):
            inner += _render_blocks(sub, 0, len(sub))
        parts.append("<li>" + inner + "</li>")
    parts.append("</" + tag + ">")
    return "".join(parts), i


def _split_table_row(line: str) -> list[str]:
    s = line.strip()
    if s.startswith("|"):
        s = s[1:]
    if s.endswith("|"):
        s = s[:-1]
    return [c.strip() for c in s.split("|")]


def _parse_aligns(sep: str) -> list[str]:
    aligns: list[str] = []
    for c in _split_table_row(sep):
        c = c.strip()
        left = c.startswith(":")
        right = c.endswith(":")
        if left and right:
            aligns.append("center")
        elif right:
            aligns.append("right")
        elif left:
            aligns.append("left")
        else:
            aligns.append("")
    return aligns


def _parse_table(lines: list[str], i: int, end: int) -> tuple[str, int]:
    headers = _split_table_row(lines[i])
    aligns = _parse_aligns(lines[i + 1])
    i += 2
    rows: list[list[str]] = []
    while i < end:
        ln = lines[i]
        if ln.strip() == "" or "|" not in ln:
            break
        rows.append(_split_table_row(ln))
        i += 1

    def _cell(tag: str, idx: int, txt: str) -> str:
        a = aligns[idx] if idx < len(aligns) else ""
        st = f' style="text-align:{a}"' if a else ""
        return f"<{tag}{st}>" + _inline(txt) + f"</{tag}>"

    parts = ["<table><thead><tr>"]
    for idx, h in enumerate(headers):
        parts.append(_cell("th", idx, h))
    parts.append("</tr></thead><tbody>")
    for row in rows:
        parts.append("<tr>")
        for idx, c in enumerate(row):
            parts.append(_cell("td", idx, c))
        parts.append("</tr>")
    parts.append("</tbody></table>")
    return "".join(parts), i


def _slug(text: str) -> str:
    s = re.sub(r"<[^>]+>", "", text).strip().lower()
    s = re.sub(r"[*_`]", "", s)
    s = re.sub(r"[^\w一-鿿]+", "-", s).strip("-")
    return s


def _inline(text: str) -> str:
    res: list[str] = []
    for part in _INLINE_CODE_SPLIT_RE.split(text):
        if len(part) >= 2 and part.startswith("`") and part.endswith("`"):
            res.append("<code>" + escape_html(part[1:-1]) + "</code>")
        else:
            res.append(_inline_emphasis(escape_html(part)))
    return "".join(res)


def _first_url(raw: str) -> str:
    raw = raw.strip()
    for i, ch in enumerate(raw):
        if ch in " \t":
            return raw[:i].strip()
    return raw


def _inline_emphasis(s: str) -> str:
    s = _MD_IMAGE_RE.sub(lambda m: f'<img src="{_first_url(m.group(2))}" alt="{m.group(1)}">', s)
    s = _MD_LINK_RE.sub(lambda m: f'<a href="{_first_url(m.group(2))}">{m.group(1)}</a>', s)
    s = re.sub(r"\*\*([^*]+)\*\*", r"<strong>\1</strong>", s)
    s = re.sub(r"__([^_]+)__", r"<strong>\1</strong>", s)
    s = re.sub(r"\*([^*\n]+)\*", r"<em>\1</em>", s)
    s = re.sub(r"(?<!\w)_([^_\n]+)_(?!\w)", r"<em>\1</em>", s)
    return s


# ── 行内样式注入(对齐 inlinestyle.DefaultProfile 产物)──────────────────────────
_FULL_PAGE_RE = re.compile(r"(?i)<!doctype\s|<html[\s>]")
_TAG_SCAN_RE = re.compile(r"""<(/?)([a-zA-Z][\w-]*)((?:"[^"]*"|'[^']*'|[^>])*?)(/?)>""")
_STYLE_ATTR_RE = re.compile(r"""(?i)(\bstyle\s*=\s*)("|')(.*?)\2""")
_ALIGN_ONLY_RE = re.compile(r"(?i)^\s*text-align:\s*(left|right|center)\s*;?\s*$")

_BODY_FS = 16
_LINE_H = "1.8"
_LETTER = "0.5px"
_PARA_SP = 18
_INDENT = "2em"
_TEXT_C = "#333333"
_HEAD_C = "#1f1f1f"
_QUOTE_C = "#595959"
_BORDER_C = "#e0e3e8"
_QBAR_C = "#d9d9d9"
_QBG_C = "#f7f8fa"
_CODE_BG = "#f6f8fa"
_IMG_SP = 24
_IMG_RADIUS = 6

_S_IMG_PARA = f"margin:{_IMG_SP}px 0;text-indent:0;text-align:center;line-height:1"
_S_BLOCKQUOTE = (
    f"margin:{_PARA_SP + 6}px 0;padding:12px 20px;border-left:4px solid {_QBAR_C};"
    f"background:{_QBG_C};color:{_QUOTE_C};font-size:{_BODY_FS - 1}px"
)
_S_TABLE = f"border-collapse:collapse;margin:{_IMG_SP}px auto;max-width:100%;font-size:{_BODY_FS - 1}px"
_S_PRE = (
    f"background:{_CODE_BG};padding:14px 16px;border-radius:6px;overflow-x:auto;"
    f"line-height:1.6;font-size:{_BODY_FS - 2}px;margin:0 0 {_PARA_SP}px"
)
_S_INLINE_CODE = f"background:{_CODE_BG};padding:2px 6px;border-radius:4px;font-size:{_BODY_FS - 2}px"
_S_HR = f"border:none;border-top:1px solid {_BORDER_C};margin:{_PARA_SP * 2}px 0"


def _style_paragraph(in_table: bool, in_bq: bool, in_list: bool) -> str:
    parts = [f"line-height:{_LINE_H}", f"letter-spacing:{_LETTER}", "word-break:break-word"]
    if in_table:
        parts.append("margin:0")
    elif in_bq or in_list:
        parts.append(f"margin:0 0 {_PARA_SP // 2}px")
    else:
        parts += [
            f"margin:0 0 {_PARA_SP}px",
            f"font-size:{_BODY_FS}px",
            f"color:{_TEXT_C}",
            f"text-indent:{_INDENT}",
            "text-align:justify",
        ]
    return ";".join(parts)


def _style_heading(level: int) -> str:
    deltas = (8, 5, 3, 1)
    d = deltas[min(level, 4) - 1]
    top = max(40 - 4 * level, 24)
    return (
        f"font-size:{_BODY_FS + d}px;font-weight:700;line-height:1.5;"
        f"margin:{top}px 0 {_PARA_SP - 2}px;color:{_HEAD_C};letter-spacing:{_LETTER}"
    )


def _style_list(in_list: bool) -> str:
    m = f"margin:{_PARA_SP // 3}px 0" if in_list else f"margin:0 0 {_PARA_SP}px"
    return m + ";padding-left:2em"


def _style_listitem() -> str:
    return (
        f"line-height:{_LINE_H};letter-spacing:{_LETTER};margin:{_PARA_SP // 3}px 0;"
        f"font-size:{_BODY_FS}px;color:{_TEXT_C};text-align:justify"
    )


def _style_image(image_block: bool) -> str:
    if image_block:
        return f"max-width:100%;height:auto;display:block;margin:0 auto;border-radius:{_IMG_RADIUS}px"
    return "max-width:100%;height:auto;display:inline-block;margin:0;vertical-align:middle"


def _style_cell(header: bool) -> str:
    base = f"border:1px solid {_BORDER_C};padding:8px 14px;line-height:1.7"
    return base + (f";background:{_QBG_C};font-weight:600" if header else "")


def apply_inline_style(fragment: str) -> str:
    """整页文档或解析失败原样返回,否则注入灰阶行内样式(对齐 inlinestyle.Apply)。"""
    if not fragment.strip() or _FULL_PAGE_RE.search(fragment):
        return fragment
    try:
        return _decorate_html(fragment)
    except Exception as exc:  # noqa: BLE001 排版美化绝不挡发文主流程
        _log.debug("行内样式注入异常,原样返回", extra={"fields": {"err": str(exc)}})
        return fragment


def _p_image_only(fragment: str, start: int) -> bool:
    idx = fragment.find("</p>", start)
    inner = fragment[start:] if idx < 0 else fragment[start:idx]
    if "<img" not in inner.lower():
        return False
    t = re.sub(r"(?is)<img\b[^>]*>", "", inner)
    t = re.sub(r"(?is)</?(?:br|a|span)\b[^>]*>", "", t)
    t = re.sub(r"(?s)<!--.*?-->", "", t)
    return t.strip() == ""


def _inject_style(attrs: str, style: str, merge_align: bool) -> str:
    m = _STYLE_ATTR_RE.search(attrs)
    if m:
        val = m.group(3)
        if val.strip() == "":
            new_val = style
        elif merge_align and _ALIGN_ONLY_RE.match(val):
            new_val = style + ";" + val.strip().rstrip(";")
        else:
            return attrs
        return attrs[: m.start()] + m.group(1) + m.group(2) + new_val + m.group(2) + attrs[m.end():]
    if not style:
        return attrs
    return attrs + ' style="' + style + '"'


def _decorate_html(fragment: str) -> str:
    bq = lst = tbl = pre = 0
    image_block = False
    out: list[str] = []
    pos = 0
    for m in _TAG_SCAN_RE.finditer(fragment):
        out.append(fragment[pos:m.start()])
        pos = m.end()
        closing = m.group(1) == "/"
        name = m.group(2).lower()
        attrs = m.group(3)
        selfclose = m.group(4) == "/"
        if closing:
            if name == "blockquote":
                bq = max(0, bq - 1)
            elif name in ("ul", "ol", "li"):
                lst = max(0, lst - 1)
            elif name == "table":
                tbl = max(0, tbl - 1)
            elif name == "pre":
                pre = max(0, pre - 1)
            elif name == "p":
                image_block = False
            out.append(m.group(0))
            continue

        style: str | None = None
        merge = False
        p_is_img = False
        if name == "p":
            p_is_img = _p_image_only(fragment, m.end())
            style = _S_IMG_PARA if p_is_img else _style_paragraph(tbl > 0, bq > 0, lst > 0)
        elif name in ("h1", "h2", "h3", "h4", "h5", "h6"):
            style = _style_heading(int(name[1]))
        elif name in ("ul", "ol"):
            style = _style_list(lst > 0)
        elif name == "li":
            style = _style_listitem()
        elif name == "blockquote":
            style = _S_BLOCKQUOTE
        elif name == "img":
            style = _style_image(image_block)
        elif name == "table":
            style = _S_TABLE
        elif name == "th":
            style = _style_cell(True)
            merge = True
        elif name == "td":
            style = _style_cell(False)
            merge = True
        elif name == "pre":
            style = _S_PRE
        elif name == "code":
            if pre == 0:
                style = _S_INLINE_CODE
        elif name == "hr":
            style = _S_HR

        if style is not None:
            out.append("<" + name + _inject_style(attrs, style, merge) + ("/>" if selfclose else ">"))
        else:
            out.append(m.group(0))

        if not selfclose:
            if name == "blockquote":
                bq += 1
            elif name in ("ul", "ol", "li"):
                lst += 1
            elif name == "table":
                tbl += 1
            elif name == "pre":
                pre += 1
            elif name == "p" and p_is_img:
                image_block = True
    out.append(fragment[pos:])
    return "".join(out)
