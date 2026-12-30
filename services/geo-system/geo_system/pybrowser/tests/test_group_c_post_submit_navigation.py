"""Offline checks for group C's post-click destination integration."""

from __future__ import annotations

import ast
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.publishers import browserkit as bk
from app.publishers.taojianghu import TaojianghuPublisher
from app.publishers.tonghuashun import TonghuashunPublisher
from app.publishers.topnews import TopnewsPublisher
from app.publishers.toutiao import ToutiaoPublisher
from app.publishers.weixin_mp import WeixinMpPublisher
from app.publishers.xiaohongshu import XiaohongshuPublisher
from app.publishers.yidian import YidianPublisher
from app.publishers.zhihu import ZhihuPublisher
from app.schemas import Article


_PUBLISHERS = (
    ("taojianghu", TaojianghuPublisher),
    ("tonghuashun", TonghuashunPublisher),
    ("topnews", TopnewsPublisher),
    ("toutiao", ToutiaoPublisher),
    ("weixin_mp", WeixinMpPublisher),
    ("xiaohongshu", XiaohongshuPublisher),
    ("yidian", YidianPublisher),
    ("zhihu", ZhihuPublisher),
)
_CLICK_METHODS = {
    "taojianghu": {"do_publish": 0},
    "tonghuashun": {"_submit_article_once": 1},
    "topnews": {"_submit": 1},
    "toutiao": {"_real_click_button": 4, "_real_click_publish_confirm": 1},
    "weixin_mp": {
        "_click_initial_publish": 1,
        "_click_dialog_publish": 1,
        "_click_secondary_publish_confirmation": 1,
    },
    "xiaohongshu": {"_click_final_publish_once": 2},
    "yidian": {"_submit_article_once": 2},
    "zhihu": {"_click_publish_and_extract": 2},
}


@pytest.mark.asyncio
@pytest.mark.parametrize("code,publisher_type", _PUBLISHERS)
async def test_group_c_navigation_classification_is_read_only_and_fail_closed(
    monkeypatch, code, publisher_type
):
    page = object()
    article = Article(title="这是一个超过二十字并且达到三十字以上的文章标题用于离线核验")
    classifier = AsyncMock(return_value="article")
    monkeypatch.setattr(bk, "classify_loaded_article_page", classifier, raising=False)
    publisher = publisher_type()
    written_title = article.title
    if code == "zhihu":
        heading = SimpleNamespace(
            count=AsyncMock(return_value=1), is_visible=AsyncMock(return_value=True),
            inner_text=AsyncMock(return_value=written_title),
        )
        blocked = SimpleNamespace(count=AsyncMock(return_value=0))
        page = SimpleNamespace(
            url="https://zhuanlan.zhihu.com/p/123456",
            evaluate=AsyncMock(return_value="interactive"),
            locator=lambda selector: heading if selector in {"article:visible", "h1.Post-Title:visible"} else blocked,
        )
        assert await publisher.classify_post_submit_navigation(page, article) == "article"
        heading.inner_text.return_value = "另一篇文章"
        assert await publisher.classify_post_submit_navigation(page, article) is None
        classifier.assert_not_awaited()
        return
    if code == "toutiao":
        from app.publishers.toutiao import _truncate_toutiao_title
        written_title = _truncate_toutiao_title(written_title)
    elif code == "xiaohongshu":
        written_title = written_title[:20]

    assert await publisher.classify_post_submit_navigation(page, article) == "article"
    classifier.assert_awaited_once_with(page, written_title, code)

    classifier.reset_mock(return_value=True)
    classifier.return_value = None
    assert await publisher.classify_post_submit_navigation(page, article) is None
    classifier.assert_awaited_once_with(page, written_title, code)


@pytest.mark.parametrize("code,publisher_type", _PUBLISHERS)
def test_group_c_final_click_sites_are_marked(code, publisher_type):
    """Every selected group-C publisher marks a post-checkpoint final click."""
    source = (
        Path(__file__).resolve().parents[1] / "app" / "publishers" / f"{code}.py"
    ).read_text(encoding="utf-8")
    tree = ast.parse(source)
    def markers_in(method):
        return [
            node for node in ast.walk(method)
            if isinstance(node, ast.Call)
            and isinstance(node.func, ast.Attribute)
            and isinstance(node.func.value, ast.Name)
            and node.func.value.id == "bk"
            and node.func.attr == "note_final_publish_click"
        ]

    publisher_class = next(
        node for node in tree.body
        if isinstance(node, ast.ClassDef) and node.name == publisher_type.__name__
    )
    methods = {
        node.name: node for node in publisher_class.body
        if isinstance(node, ast.AsyncFunctionDef)
    }
    for name, expected_count in _CLICK_METHODS[code].items():
        assert len(markers_in(methods[name])) == expected_count
    if code == "taojianghu":
        assert "before_final_click=bk.note_final_publish_click" in source
    assert sum(len(markers_in(method)) for method in methods.values()) == sum(
        _CLICK_METHODS[code].values()
    )


def test_group_c_classifier_never_navigates_or_submits():
    for code, _ in _PUBLISHERS:
        tree = ast.parse((
            Path(__file__).resolve().parents[1] / "app" / "publishers" / f"{code}.py"
        ).read_text(encoding="utf-8"))
        methods = [
            node for node in ast.walk(tree)
            if isinstance(node, ast.AsyncFunctionDef)
            and node.name == "classify_post_submit_navigation"
        ]
        assert len(methods) == 1
        assert not any(
            isinstance(node, ast.Call)
            and isinstance(node.func, ast.Attribute)
            and node.func.attr in {"goto", "click", "submit_once", "do_publish"}
            for node in ast.walk(methods[0])
        )
