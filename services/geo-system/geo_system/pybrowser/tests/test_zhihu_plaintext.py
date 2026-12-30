"""Zhihu's title/body-only text contract, without a platform submission."""

from __future__ import annotations

import pytest

from app.errors import ContentRejectedError, PlatformDownError
from app.publishers.zhihu_plaintext import (
    normalize_zhihu_visible_text,
    render_zhihu_plain_text,
)


@pytest.fixture
async def page():
    from playwright.async_api import async_playwright

    async with async_playwright() as playwright:
        browser = await playwright.chromium.launch(headless=True)
        try:
            page = await browser.new_page()
            yield page
        finally:
            await browser.close()


def test_zhihu_normalization_preserves_word_boundaries() -> None:
    assert normalize_zhihu_visible_text("Ａ\u200b  B\n C") == "A B C"
    assert normalize_zhihu_visible_text("a b") != normalize_zhihu_visible_text("ab")


@pytest.mark.asyncio
async def test_zhihu_removes_only_matching_leading_h1(page) -> None:
    same = await render_zhihu_plain_text(page, "# 文章标题\n\n正文", "文章标题")
    different = await render_zhihu_plain_text(page, "# 章节标题\n\n正文", "文章标题")
    assert normalize_zhihu_visible_text(same) == "正文"
    assert normalize_zhihu_visible_text(different) == "章节标题 正文"


@pytest.mark.asyncio
async def test_zhihu_preserves_gfm_visible_text_in_order(page) -> None:
    source = (
        "## 小节\n\n"
        "> 引用文字\n\n"
        "- 第一项\n- 第二项\n\n"
        "| 列 | 值 |\n| --- | --- |\n| 甲 | 1 |\n\n"
        "正文含[链接文字](https://example.test/path)与`代码`。\n\n"
        "```text\n代码行\n```"
    )
    value = normalize_zhihu_visible_text(
        await render_zhihu_plain_text(page, source, "独立标题")
    )
    tokens = ("小节", "引用文字", "第一项", "第二项", "列", "值", "甲", "1",
              "正文含", "链接文字", "代码", "代码行")
    positions = [value.index(token) for token in tokens]
    assert positions == sorted(positions)
    assert "example.test" not in value
    assert "```" not in value


@pytest.mark.asyncio
async def test_zhihu_ignores_images_but_keeps_captions_and_visible_html(page) -> None:
    source = (
        '前文 <span style="display:none">隐藏文字</span> 后文\n\n'
        '![图片描述](/uploads/sample.png)\n\n'
        '图注文字\n\n'
        '<figure><img src="/uploads/other.png" alt="第二张图"><figcaption>第二条图注</figcaption></figure>'
    )
    value = normalize_zhihu_visible_text(
        await render_zhihu_plain_text(page, source, "独立标题")
    )
    for expected in ("前文", "后文", "图注文字", "第二条图注"):
        assert expected in value
    for missing in ("隐藏文字", "图片描述", "第二张图", "uploads"):
        assert missing not in value


@pytest.mark.asyncio
async def test_zhihu_rejects_image_only_or_pending_inline_content(page) -> None:
    with pytest.raises(ContentRejectedError):
        await render_zhihu_plain_text(page, "![配图](/uploads/sample.png)", "标题")
    with pytest.raises(ContentRejectedError):
        await render_zhihu_plain_text(page, "正文 ![待生成](inline://7)", "标题")


@pytest.mark.asyncio
async def test_zhihu_renderer_failure_uses_fixed_error(monkeypatch) -> None:
    from app.publishers import zhihu_plaintext

    async def broken_renderer(_page, _source):
        raise RuntimeError("private source and URL")

    monkeypatch.setattr(zhihu_plaintext, "render_publish_body_html", broken_renderer)
    with pytest.raises(PlatformDownError) as error:
        await render_zhihu_plain_text(object(), "正文", "标题")
    assert "private source" not in str(error.value)


@pytest.mark.asyncio
async def test_zhihu_keeps_matching_h1_after_visible_raw_html(page) -> None:
    source = "<div>前文</div>\n<h1>标题</h1>\n<p>正文</p>"
    value = await render_zhihu_plain_text(page, source, "标题")
    assert normalize_zhihu_visible_text(value) == "前文 标题 正文"


@pytest.mark.asyncio
async def test_zhihu_ignores_hidden_and_empty_blocks_before_matching_h1(page) -> None:
    source = (
        '<div style="display:none">隐藏</div>\n'
        '<div style="visibility:hidden">不可见</div>\n'
        '<div style="opacity:0">透明文字</div>\n'
        '<p></p><h1>标题</h1><p>正文</p>'
    )
    value = await render_zhihu_plain_text(page, source, "标题")
    assert normalize_zhihu_visible_text(value) == "正文"


@pytest.mark.asyncio
async def test_zhihu_keeps_task_text_soft_break_and_word_space(page) -> None:
    source = (
        "- [x] 第一任务\n- [ ] 第二任务\n\n"
        "前一行\n后一行\n\n"
        "英文 a b 与 ab 有区别"
    )
    value = normalize_zhihu_visible_text(
        await render_zhihu_plain_text(page, source, "独立标题")
    )
    tokens = ("第一任务", "第二任务", "前一行", "后一行", "a b", "ab")
    positions = [value.index(token) for token in tokens]
    assert positions == sorted(positions)
    assert "第一任务" in value and "第二任务" in value
    assert "a b" in value and "ab" in value
