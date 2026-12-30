"""小红书纯文本渲染与发布前字数门禁。"""

from __future__ import annotations

import os

import pytest

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.errors import ContentRejectedError  # noqa: E402
from app.publishers.xiaohongshu import (  # noqa: E402
    _XHS_BODY_LIMIT,
    XiaohongshuPublisher,
    _plain_text,
    _render_plain_body,
    _render_plain_body_source,
)
from app.schemas import Account, Article, PublishOpts  # noqa: E402


def test_body_limit_is_1000() -> None:
    assert _XHS_BODY_LIMIT == 1000


def test_plain_text_removes_markdown_literals_and_preserves_paragraphs() -> None:
    rendered = _plain_text(
        "## 标题\n\n"
        "第一段包含 **重点** 和 [链接](https://example.test)。\n\n"
        "- 列表一\n- 列表二\n\n"
        "> 引用段\n\n"
        "| 名称 | 值 |\n| --- | --- |\n| A | B |"
    )

    for marker in ("##", "**", "](", "- 列表", "> 引用", "|"):
        assert marker not in rendered
    assert "标题" in rendered
    assert "重点" in rendered
    assert "链接" in rendered
    assert "列表一" in rendered and "列表二" in rendered
    assert "引用段" in rendered
    assert "名称" in rendered and "A" in rendered
    assert "标题\n\n第一段" in rendered


def test_plain_text_removes_extended_markdown_and_raw_html_literals() -> None:
    rendered = _plain_text(
        "~~已删除但仍需可读~~\n\n"
        "- [x] 已完成\n- [ ] 待办\n\n"
        "<p>原始 <strong>HTML</strong> 段落</p>"
    )

    for marker in ("~~", "[x]", "[ ]", "<p>", "<strong>"):
        assert marker not in rendered
    assert "已删除但仍需可读" in rendered
    assert "已完成" in rendered and "待办" in rendered
    assert "原始 HTML 段落" in rendered


def test_plain_body_at_limit_is_kept_exactly() -> None:
    text = "字" * _XHS_BODY_LIMIT

    assert _render_plain_body_source(text, ()) == text


def test_plain_body_over_limit_is_rejected_instead_of_truncated() -> None:
    text = "字" * (_XHS_BODY_LIMIT + 1)

    with pytest.raises(ContentRejectedError, match="1001 字.*1000 字上限"):
        _render_plain_body_source(text, ())


def test_topics_are_included_in_preflight_limit() -> None:
    article = Article(
        title="标题",
        content="字" * 995,
        keywords=["超长话题"],
    )

    with pytest.raises(ContentRejectedError, match="正文含话题"):
        _render_plain_body(article)


@pytest.mark.asyncio
async def test_open_editor_rejects_over_limit_before_page_interaction() -> None:
    class NoBrowserInteraction:
        def __getattr__(self, name: str):
            raise AssertionError(f"超限预检后不得访问 page.{name}")

    article = Article(title="标题", content="字" * (_XHS_BODY_LIMIT + 1))

    with pytest.raises(ContentRejectedError, match="进入编辑器前中止"):
        await XiaohongshuPublisher().open_editor(
            NoBrowserInteraction(),
            Account(id=7, platform_code="xiaohongshu"),
            article,
        )


@pytest.mark.asyncio
async def test_direct_publish_rejects_over_limit_before_upload_or_form_write(
    monkeypatch,
) -> None:
    publisher = XiaohongshuPublisher()

    def forbidden_images(_article: Article) -> list[str]:
        raise AssertionError("超限预检后不得开始图片上传")

    monkeypatch.setattr(publisher, "_gather_images", forbidden_images)
    article = Article(
        title="标题",
        content="字" * (_XHS_BODY_LIMIT + 1),
        cover_local_path="/tmp/never-uploaded.png",
    )

    with pytest.raises(ContentRejectedError, match="进入编辑器前中止"):
        await publisher.do_publish(
            object(),
            Account(id=7, platform_code="xiaohongshu"),
            article,
            PublishOpts(),
            None,
        )
