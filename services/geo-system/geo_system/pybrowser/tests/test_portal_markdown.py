from __future__ import annotations

import pytest
from types import SimpleNamespace
from unittest.mock import AsyncMock

from app.publishers import sohu as sohu_mod
from app.publishers import eastmoney, topnews, yidian
from app.publishers.sohu import SohuPublisher
from app.schemas import Account, Article, PublishOpts

from app.portal_markdown import render_portal_markdown, render_publish_body_html
from app.errors import ContentRejectedError, PlatformDownError


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("publisher_class", "platform_code"),
    [
        (eastmoney.EastmoneyPublisher, "eastmoney"),
        (topnews.TopnewsPublisher, "topnews"),
        (yidian.YidianPublisher, "yidian"),
    ],
)
async def test_pending_inline_image_is_rejected_before_platform_removes_images(
    publisher_class, platform_code
) -> None:
    publisher = publisher_class()
    article = Article(title="测试标题", content="正文内容\n![待生成](inline://7)")
    account = Account(id=1, platform_code=platform_code)
    with pytest.raises(ContentRejectedError, match="未完成的插图占位符"):
        await publisher.do_publish(object(), account, article, PublishOpts(), None)


@pytest.fixture
async def browser():
    from playwright.async_api import async_playwright

    async with async_playwright() as playwright:
        browser = await playwright.chromium.launch(headless=True)
        try:
            yield browser
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_portal_gfm_table_task_list_and_single_line_break(browser) -> None:
    html = await render_portal_markdown(
        browser,
        "| 名称 | 数量 |\n| --- | ---: |\n| 苹果 | 2 |\n\n"
        "- [x] 已完成\n- [ ] 待办\n\n第一行\n第二行",
    )

    assert "<table>" in html
    assert "<th" in html and "<td" in html
    assert 'align="right"' in html
    assert html.count('type="checkbox"') == 2
    assert "第一行<br>第二行" in html


@pytest.mark.asyncio
async def test_portal_sanitizes_dangerous_links_and_preserves_image_refs(browser) -> None:
    html = await render_portal_markdown(
        browser,
        "[危险](javascript:alert%281%29) [安全](https://example.com/path)\n\n"
        "![插图](/uploads/tenant/image.png)\n\n"
        '<img src="x" onerror="alert(1)"><script>alert(2)</script>',
    )

    assert "javascript:" not in html
    assert "onerror" not in html
    assert "<script" not in html
    assert 'href="https://example.com/path"' in html
    assert 'src="/uploads/tenant/image.png"' in html


@pytest.mark.asyncio
async def test_portal_pending_image_matches_preview_card(browser) -> None:
    html = await render_portal_markdown(browser, "![图](inline://7)")

    assert 'data-seq="7"' in html
    assert "AI 正在生成插图" in html
    assert "<img" not in html


@pytest.mark.asyncio
async def test_portal_renderer_uses_fresh_context(browser) -> None:
    before = len(browser.contexts)
    await render_portal_markdown(browser, "正文")
    assert len(browser.contexts) == before


@pytest.mark.asyncio
async def test_publish_body_uses_portal_gfm_and_keeps_uploadable_image_ref(browser) -> None:
    page = await browser.new_page()
    try:
        html = await render_publish_body_html(
            page,
            "| 列 | 值 |\n| --- | --- |\n| 甲 | 1 |\n\n"
            "第一行\n第二行\n\n![插图](/uploads/tenant/body.png)",
        )
        assert "<table>" in html
        assert "第一行<br>第二行" in html
        assert 'src="/uploads/tenant/body.png"' in html
    finally:
        await page.close()


@pytest.mark.asyncio
async def test_publish_body_rejects_pending_image_and_missing_browser() -> None:
    with pytest.raises(ContentRejectedError):
        await render_publish_body_html(object(), "![待生成](inline://7)")
    with pytest.raises(PlatformDownError):
        await render_publish_body_html(object(), "正文")


@pytest.mark.asyncio
async def test_sohu_pastes_portal_rendered_html_once(browser, monkeypatch) -> None:
    context = await browser.new_context()
    try:
        page = await context.new_page()
        editor = SimpleNamespace(
            root=page, selector='[data-geo-sohu-body="1"]', priority="dedicated"
        )
        monkeypatch.setattr(
            sohu_mod.fk, "resolve_body_editor", AsyncMock(return_value=editor)
        )
        pasted: list[str] = []

        async def eval_editor(_root, _script, *, default, _func, _arg):
            if _func == sohu_mod._CLEAR_QUILL_JS:
                return True
            if _func == sohu_mod._PASTE_QUILL_HTML_JS:
                pasted.append(_arg[1])
                return True
            if _func == sohu_mod._READ_QUILL_MODEL_HTML_JS:
                return pasted[-1] if pasted else None
            raise AssertionError("unexpected editor operation")

        monkeypatch.setattr(sohu_mod.bk, "eval_script", eval_editor)
        async def no_sleep(_seconds):
            return None
        monkeypatch.setattr(sohu_mod.asyncio, "sleep", no_sleep)
        result = await SohuPublisher()._fill_body(
            page,
            Article(
                title="标题长度合格",
                content="# 标题长度合格\n\n| 名称 | 数量 |\n| --- | ---: |\n| 苹果 | 2 |\n\n第一行\n第二行",
            ),
        )

        assert result.strategy == "html_only_paste"
        assert result.dispatched is True
        assert result.format_preserved is False
        assert len(pasted) == 1
        assert "<h1>标题长度合格</h1>" in pasted[0]
        assert "<table>" in pasted[0]
        assert "第一行<br>第二行" in pasted[0]
    finally:
        await context.close()


@pytest.fixture
async def patchright_browser():
    from patchright.async_api import async_playwright

    async with async_playwright() as playwright:
        browser = await playwright.chromium.launch(headless=True)
        try:
            yield browser
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_portal_renderer_runs_in_patchright_world(patchright_browser) -> None:
    html = await render_portal_markdown(
        patchright_browser,
        "| 名称 | 数量 |\n| --- | ---: |\n| 苹果 | 2 |\n\n**正文**",
    )

    assert "<table>" in html
    assert "<strong>正文</strong>" in html
