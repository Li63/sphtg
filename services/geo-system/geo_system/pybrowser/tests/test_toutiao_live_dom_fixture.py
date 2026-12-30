"""Offline DOM fixture for the observed Toutiao management-page selectors."""

from __future__ import annotations

import pytest

from app import toutiao_list_preflight as probe


@pytest.mark.asyncio
async def test_current_content_and_empty_draft_selectors_read_scoped_structure() -> None:
    try:
        from playwright.async_api import async_playwright
        async with async_playwright() as playwright:
            browser = await playwright.chromium.launch(channel="chrome", headless=True)
            try:
                page = await browser.new_page()
                await page.set_content("""
                    <div class="information"><a href="https://www.toutiao.com/c/user/123456/">
                      author</a></div>
                    <div class="byte-tabs-header-title active">全部</div>
                    <div class="filter-field status-filter-list">
                      <span class="filter-item selected">全部</span></div>
                    <div class="all-content-list">
                      <div class="search-result">共 1 条内容</div>
                      <div><div class="genre-item genre-item-in-all-tab"><div class="article-card-wrap">
                        <div class="title-wrap"><a class="title"
                          href="https://www.toutiao.com/item/987654/">fixture title</a></div>
                        <span class="label create-time">11-23 09:00</span>
                        <div class="abstruct"><span class="byte-tag">已发布</span></div>
                      </div></div></div>
                    </div>
                    <ul class="fake-pagination-list">
                      <li class="fake-pagination-item-icon disabled">‹</li>
                      <li class="fake-pagination-item active">1</li>
                      <li class="fake-pagination-item-icon disabled">›</li>
                    </ul>
                """)
                assert await page.evaluate(probe._SUBJECT_JS) == "/c/user/123456/"
                content = await page.evaluate(probe._CONTENT_JS)
                assert content["filter_verified"] is True
                assert content["total"] == "共 1 条内容"
                assert content["active"] == "1"
                assert content["rows"][0]["path"] == "/item/987654/"
                assert content["rows"][0]["time_count"] == 1
                assert content["rows"][0]["state"] == "已发布"
                await page.eval_on_selector(
                    ".information a",
                    "a => a.href = 'https://toutiao.com/c/user/123456/'",
                )
                await page.eval_on_selector(
                    ".article-card-wrap a.title",
                    "a => a.href = 'https://toutiao.com/item/987654/'",
                )
                assert await page.evaluate(probe._SUBJECT_JS) == "/c/user/123456/"
                assert (await page.evaluate(probe._CONTENT_JS))["rows"][0]["path"] == "/item/987654/"
                await page.eval_on_selector(
                    ".information a",
                    "a => a.href = 'https://toutiao.com.example.invalid/c/user/123456/'",
                )
                assert await page.evaluate(probe._SUBJECT_JS) == ""
                await page.set_content("""
                    <div class="information"><a href="https://www.toutiao.com/c/user/123456/">
                      author</a></div>
                    <div class="draft-page">
                      <div class="list-count">共 0 条内容</div>
                      <div>暂无草稿</div>
                    </div>
                """)
                draft = await page.evaluate(probe._DRAFT_JS)
                assert draft == {
                    "total": "共 0 条内容", "empty_count": 1, "card_count": 0,
                }
            finally:
                await browser.close()
    except Exception as exc:
        if "Executable doesn't exist" in str(exc):
            pytest.skip("local Chrome unavailable")
        raise


@pytest.mark.asyncio
async def test_mixed_all_content_dom_counts_articles_and_micro_items() -> None:
    from playwright.async_api import async_playwright
    async with async_playwright() as playwright:
        browser = await playwright.chromium.launch(channel="chrome", headless=True)
        try:
            page = await browser.new_page()
            article = """<div><div class="genre-item genre-item-in-all-tab"><div class="article-card-wrap">
                <a class="title" href="https://www.toutiao.com/item/{id}/">article {id}</a>
                <span class="label create-time">12-05 09:00</span>
                <div class="abstruct"><span class="byte-tag">已发布</span></div>
                </div></div></div>"""
            micro = """<div><div class="genre-item genre-item-in-all-tab"><div class="post-item"></div></div></div>"""
            body = ''.join(article.format(id=1000 + i) for i in range(8)) + micro + micro
            await page.set_content('<div class="byte-tabs-header-title active">全部</div>'
                '<div class="filter-field status-filter-list"><span class="filter-item selected">全部</span></div>'
                '<div class="all-content-list"><div class="search-result">共 10 条内容</div>' + body + '</div>'
                '<ul class="fake-pagination-list"><li class="fake-pagination-item-icon disabled"><svg class="byte-icon-left"></svg></li>'
                '<li class="fake-pagination-item active">1</li>'
                '<li class="fake-pagination-item-icon disabled"><svg class="byte-icon-right"></svg></li></ul>')
            await page.evaluate("""() => document.querySelectorAll('.post-item').forEach((el, i) => {
                el['__reactInternalInstance$fixture'] = {return: {memoizedProps: {item: {
                    itemId: String(1234567890123456 + i), gid: String(1234567890123456 + i),
                    threadId: String(1234567890123456 + i), title: 'micro ' + i,
                    createTime: 1796434020, status: 2}}}};
            })""")
            content = await page.evaluate(probe._CONTENT_JS)
            assert len(content['rows']) == 10
            assert [row['kind'] for row in content['rows']].count('weitoutiao') == 2
            assert all(probe._row_evidence(row) for row in content['rows'])
            await page.evaluate("""() => document.querySelector('.post-item')
                ['__reactInternalInstance$fixture'].return.memoizedProps.item.gid = 'different'""")
            malformed = await page.evaluate(probe._CONTENT_JS)
            with pytest.raises(probe._Reject) as raised:
                probe._row_evidence(malformed['rows'][8])
            assert raised.value.code == 'row_unverified'
            await page.eval_on_selector('.all-content-list',
                "el => el.insertAdjacentHTML('beforeend', '<div class=\"unknown-item\"></div>')")
            assert (await page.evaluate(probe._CONTENT_JS))['unclassified'] is True
        finally:
            await browser.close()
