from __future__ import annotations

import pytest

from app.errors import PlatformDownError
from app.publishers import baijiahao
from app.publishers.baijiahao_format import compare_format, format_preserved
from app.publishers.mdrender import render_markdown_to_html


_EXPECTED = (
    "<h2>结构标题</h2><p>正文<strong>重点</strong></p>"
    "<ul><li>清单甲</li><li>清单乙</li></ul>"
    "<blockquote><p>引用句</p></blockquote>"
    "<table><tbody><tr><th>列名</th><td>数据</td></tr></tbody></table>"
    "<pre><code>代码甲</code></pre>"
)
_OBSERVED_UEDITOR_V2 = (
    "<h3>结构标题</h3><p>正文<strong>重点</strong></p>"
    "<ul><li><p>清单甲</p></li><li><p>清单乙</p></li></ul>"
    "<blockquote><p>引用句</p></blockquote>"
    "<table><tbody><tr><th>列名</th><td>数据</td></tr></tbody></table>"
    "<pre>代码甲</pre><p><br></p>"
)


def test_observed_ueditor_v2_normalization_preserves_markdown_semantics() -> None:
    preserved, expected, actual = compare_format(_EXPECTED, _OBSERVED_UEDITOR_V2)
    assert preserved
    assert expected == actual


def test_large_mixed_article_accepts_ueditor_v2_semantic_normalization() -> None:
    """Regression shape for #8173 without retaining any article text."""
    headings = ['<h2 style="font-weight:700">题</h2>' for _ in range(16)]
    paragraphs = [
        f"<p>{'<strong>段</strong>' if index < 8 else '段'}</p>"
        for index in range(21)
    ]
    list_items = ["<li>项</li>" for _ in range(13)]
    table = (
        '<table><thead><tr><th style="font-weight:600">列</th></tr></thead>'
        '<tbody><tr><td>值</td></tr></tbody></table>'
    )
    base = (
        "".join(headings + paragraphs)
        + "<ul>" + "".join(list_items) + "</ul>"
        + table
    )
    expected = base.replace(
        "<p>段</p>", "<p>" + "文" * (4825 - 52) + "段</p>", 1,
    )

    actual = expected.replace("<h2 ", "<h3 ").replace("</h2>", "</h3>")
    actual = actual.replace(
        "<strong>", '<span style="font-weight:700">',
    ).replace("</strong>", "</span>")
    actual = actual.replace("<li>", "<li><p>").replace(
        "</li>", "</p></li>",
    )
    actual = actual.replace(
        '<thead><tr><th style="font-weight:600">列</th></tr></thead>',
        '<tbody><tr><td style="font-weight:600"><p>列</p></td></tr></tbody>',
    ).replace("<td>值</td>", "<td><p>值</p></td>")

    preserved, expected_structure, actual_structure = compare_format(expected, actual)

    assert preserved
    assert expected_structure == actual_structure
    assert expected_structure.text_length == 4825
    assert expected_structure.heading == 16
    assert expected_structure.paragraph == 21
    assert expected_structure.bold == 8
    assert expected_structure.list_item == 13
    assert expected_structure.table == 1


def test_table_header_stripped_inline_font_weight_preserves_semantics() -> None:
    """Regression for #8369: UEditor V2 keeps <th> and strips inline font-weight."""
    header_cells = "".join(
        f'<th style="padding:6px; font-weight:600">列{i}</th>' for i in range(7)
    )
    body_cells = "".join(f"<td>值{i}</td>" for i in range(7))
    expected = (
        "<p><strong>甲</strong></p><p><strong>乙</strong></p><p><strong>丙</strong></p>"
        f"<table><thead><tr>{header_cells}</tr></thead>"
        f"<tbody><tr>{body_cells}</tr></tbody></table>"
    )
    actual = (
        "<p><strong>甲</strong></p><p><strong>乙</strong></p><p><strong>丙</strong></p>"
        "<table><thead><tr>"
        + "".join(f"<th><p>列{i}</p></th>" for i in range(7))
        + "</tr></thead><tbody><tr>"
        + "".join(f"<td><p>值{i}</p></td>" for i in range(7))
        + "</tr></tbody></table>"
    )
    preserved, expected_structure, actual_structure = compare_format(expected, actual)
    assert preserved
    assert expected_structure == actual_structure
    assert expected_structure.bold == 3
    assert expected_structure.table == 1
    # Dropping a real body <strong> still fails closed.
    lost_body_bold = actual.replace("<strong>甲</strong>", "甲", 1)
    assert not format_preserved(expected, lost_body_bold)


def test_table_header_demotion_requires_retained_bold_header_semantics() -> None:
    expected = (
        '<table><thead><tr><th style="font-weight:600">列名</th></tr></thead>'
        '<tbody><tr><td>数据</td></tr></tbody></table>'
    )
    actual = (
        "<table><tbody><tr><td><p>列名</p></td></tr>"
        "<tr><td><p>数据</p></td></tr></tbody></table>"
    )

    assert not format_preserved(expected, actual)


def test_multiple_table_cell_paragraphs_are_not_treated_as_one_wrapper() -> None:
    expected = "<table><tbody><tr><td>甲乙</td></tr></tbody></table>"
    actual = "<table><tbody><tr><td><p>甲</p><p>乙</p></td></tr></tbody></table>"

    assert not format_preserved(expected, actual)


def test_rendered_geo_markdown_matches_saved_ueditor_structure() -> None:
    markdown = "## 结构标题\n\n正文**重点**\n\n- 清单甲\n- 清单乙\n\n> 引用句\n"
    rendered = render_markdown_to_html(markdown)
    saved = (
        "<h3>结构标题</h3><p>正文<strong>重点</strong></p>"
        "<ul><li><p>清单甲</p></li><li><p>清单乙</p></li></ul>"
        "<blockquote><p>引用句</p></blockquote><p><br></p>"
    )
    assert format_preserved(rendered, saved)


@pytest.mark.parametrize(
    "changed",
    [
        _OBSERVED_UEDITOR_V2.replace("<h3>结构标题</h3>", "<p>结构标题</p>"),
        _OBSERVED_UEDITOR_V2.replace(
            "<ul><li><p>清单甲</p></li><li><p>清单乙</p></li></ul>",
            "<p>清单甲</p><p>清单乙</p>",
        ),
        _OBSERVED_UEDITOR_V2.replace("<blockquote><p>引用句</p></blockquote>", "<p>引用句</p>"),
        _OBSERVED_UEDITOR_V2.replace("<strong>重点</strong>", "重点"),
        _OBSERVED_UEDITOR_V2.replace(
            "<table><tbody><tr><th>列名</th><td>数据</td></tr></tbody></table>",
            "<p>列名数据</p>",
        ),
        _OBSERVED_UEDITOR_V2.replace("<pre>代码甲</pre>", "<p>代码甲</p>"),
        _OBSERVED_UEDITOR_V2.replace("<p>正文<strong>重点</strong></p>", "正文<strong>重点</strong>"),
    ],
)
def test_same_text_with_lost_markdown_structure_is_rejected(changed: str) -> None:
    assert not format_preserved(_EXPECTED, changed)


def test_image_order_remains_strict_after_ueditor_normalization() -> None:
    expected = '<h2>图文</h2><p><img src="https://img.example/a.png"><img src="https://img.example/b.png"></p>'
    actual = '<h3>图文</h3><p><img src="https://img.example/b.png"><img src="https://img.example/a.png"></p>'
    assert not format_preserved(expected, actual)


@pytest.mark.asyncio
async def test_pre_submit_recheck_rejects_same_text_with_lost_list(monkeypatch) -> None:
    publisher = baijiahao.BaijiahaoPublisher()
    publisher._online_expected_body_html = _EXPECTED
    publisher._body_write_result = baijiahao.bk.BodyWriteResult(
        strategy="ueditor_official", capability="rich", dispatched=True,
    )
    flattened = _OBSERVED_UEDITOR_V2.replace(
        "<ul><li><p>清单甲</p></li><li><p>清单乙</p></li></ul>",
        "<p>清单甲</p><p>清单乙</p>",
    )

    async def read_model(_page, _expr, *, default, _func, _arg):
        assert _func == baijiahao._READ_UEDITOR_MODEL_HTML_JS
        return flattened

    monkeypatch.setattr(baijiahao.bk, "eval_script", read_model)
    with pytest.raises(PlatformDownError, match="正文格式回读不一致"):
        await publisher._recheck_online_body_before_submit(object())


@pytest.mark.asyncio
async def test_ueditor_v2_scripts_bind_only_current_iframe() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page()
            await page.set_content(
                '<div id="edui1"><iframe id="ueditor_0" srcdoc="<body class=view contenteditable=true></body>"></iframe></div>'
                '<script>'
                'const frame=document.querySelector("iframe#ueditor_0");'
                'const instance={iframe:frame,container:document.querySelector("#edui1"),'
                'getContent(){return frame.contentDocument.body.innerHTML;},'
                'setContent(html){frame.contentDocument.body.innerHTML=html;}};'
                'window.UE_V2={instants:{ueditorInstant0:instance}};'
                '</script>'
            )
            await page.wait_for_function(
                '() => !!document.querySelector("iframe#ueditor_0")?.contentDocument?.body'
            )
            assert await page.evaluate(baijiahao._UE_WRITE_CAPABILITY_JS) == [  # noqa: SLF001
                "v2_bound_write_ready", 1, 1,
            ]
            assert await page.evaluate(baijiahao._UEDITOR_OFFICIAL_WRITE_JS, _EXPECTED)  # noqa: SLF001
            actual = await page.evaluate(baijiahao._READ_UEDITOR_MODEL_HTML_JS)  # noqa: SLF001
            assert format_preserved(_EXPECTED, actual)
            await page.evaluate(
                '() => { window.UE_V2.instants.duplicate = window.UE_V2.instants.ueditorInstant0; }'
            )
            assert (await page.evaluate(baijiahao._UE_WRITE_CAPABILITY_JS))[0] == "api_missing"  # noqa: SLF001
            assert not await page.evaluate(baijiahao._UEDITOR_OFFICIAL_WRITE_JS, "<p>bad</p>")  # noqa: SLF001
            assert await page.evaluate(baijiahao._READ_UEDITOR_MODEL_HTML_JS) is None  # noqa: SLF001
            await page.evaluate(
                '() => { delete window.UE_V2.instants.duplicate; '
                'document.body.appendChild(document.createElement("iframe")).id="ueditor_0"; }'
            )
            assert (await page.evaluate(baijiahao._UE_WRITE_CAPABILITY_JS))[0] == "v2_unbound"  # noqa: SLF001
            assert not await page.evaluate(baijiahao._UEDITOR_OFFICIAL_WRITE_JS, "<p>bad</p>")  # noqa: SLF001
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_editor_shape_probe_returns_bounded_categories_without_content() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page()
            async def fixture(route):
                await route.fulfill(
                    status=200, content_type="text/html",
                    body=(
                        '<div id="edui1"><iframe id="ueditor_0" '
                        'srcdoc="<body class=view contenteditable=true>private body</body>"></iframe></div>'
                        '<div data-testid="news-title-input"><div contenteditable=true>private title</div></div>'
                    ),
                )
            await page.route("**/*", fixture)
            await page.goto("http://127.0.0.1:41235/builder/rc/edit?type=news")
            await page.wait_for_function(
                '() => !!document.querySelector("iframe#ueditor_0")?.contentDocument?.body'
            )
            shape = await page.evaluate(baijiahao._BAIJIA_EDITOR_SHAPE_JS)
            assert shape["route_query"] == "type_news"
            assert shape["edui_count"] == shape["iframe_count"] == shape["body_count"] == "1"
            assert shape["parent_v2"] == shape["child_v2"] == "absent"
            assert shape["bound_instances"] == "0"
            assert "private" not in str(shape)
            assert set(shape) == set(baijiahao.bk.BAIJIA_EDITOR_SHAPE_FIELDS) - {"page_errors"}
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_binding_snapshot_requires_editor_route_and_unique_bound_model() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page()
            async def fixture(route):
                await route.fulfill(
                    status=200, content_type="text/html",
                    body=(
                        '<iframe id="ueditor_0" srcdoc="<body class=view contenteditable=true></body>"></iframe>'
                        '<script>'
                        'const f=document.querySelector("iframe#ueditor_0");'
                        'window.UE_V2={instants:{only:{iframe:f,container:document.body,'
                        'setContent(){},getContent(){return "";}}}};'
                        '</script>'
                    ),
                )
            await page.route("**/*", fixture)
            await page.goto("http://127.0.0.1:41235/builder/rc/edit?type=news")
            await page.wait_for_function(
                '() => !!document.querySelector("iframe#ueditor_0")?.contentDocument?.body'
            )
            assert await page.evaluate(baijiahao._UE_BINDING_SNAPSHOT_JS) == "ready"
            await page.evaluate("() => { delete window.UE_V2; }")
            assert await page.evaluate(baijiahao._UE_BINDING_SNAPSHOT_JS) == "missing"
            await page.evaluate("() => history.replaceState(null,'','/builder/rc/home')")
            assert await page.evaluate(baijiahao._UE_BINDING_SNAPSHOT_JS) == "unobserved"
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_ueditor_window_origin_probe_only_classifies_model_location() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page()
            await page.set_content(
                '<iframe id="ueditor_0" srcdoc="<body class=view contenteditable=true></body>"></iframe>'
            )
            await page.wait_for_function(
                '() => !!document.querySelector("iframe#ueditor_0")?.contentDocument?.body'
            )
            assert await page.evaluate(baijiahao._UE_MODEL_WINDOW_JS) == "both_missing"
            await page.evaluate(
                '() => { document.querySelector("iframe#ueditor_0").contentWindow.UE_V2={instants:{}}; }'
            )
            assert await page.evaluate(baijiahao._UE_MODEL_WINDOW_JS) == "child_v2_only"
            assert (await page.evaluate(baijiahao._UE_WRITE_CAPABILITY_JS))[0] == "ue_missing"
            await page.evaluate('() => { window.UE_V2={instants:{}}; }')
            assert await page.evaluate(baijiahao._UE_MODEL_WINDOW_JS) == "parent_v2_late"
            await page.evaluate(
                '() => { document.body.appendChild(document.createElement("iframe")).id="ueditor_0"; }'
            )
            assert await page.evaluate(baijiahao._UE_MODEL_WINDOW_JS) == "target_ambiguous"
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "save_cycle,old_draft,overlap,tamper_cover",
    [(True, False, False, False), (False, False, False, False),
     (True, True, False, False), (True, False, True, False),
     (True, False, False, True)],
)
async def test_model_free_native_paste_requires_new_save_and_reload(
    save_cycle: bool, old_draft: bool, overlap: bool, tamper_cover: bool,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            stored = {"body": "已有旧稿" if old_draft else "", "cover": "cover"}
            page = await browser.new_page()

            async def fixture(route):
                if route.request.url.endswith("/persist"):
                    stored["body"] = route.request.post_data or ""
                    if tamper_cover:
                        stored["cover"] = "other"
                    await route.fulfill(status=200, body="ok")
                    return
                if route.request.resource_type == "image":
                    await route.fulfill(status=200, content_type="image/png", body=b"")
                    return
                await route.fulfill(
                    status=200, content_type="text/html; charset=utf-8",
                    body=(
                        "<span id=save>已保存</span>"
                        "<div data-testid=news-title-input><div contenteditable=true>测试标题</div></div>"
                        "<div id=bjhNewsCover><img src=https://img.example/picproxy/"
                        + stored["cover"] + "></div>"
                        "<div id=edui1><iframe id=ueditor_0 "
                        "srcdoc=\"<body class='view' contenteditable='true'>"
                        + stored["body"] + "</body>\"></iframe></div>"
                    ),
                )

            await page.route("**/*", fixture)
            await page.goto("https://baijiahao.baidu.com/builder/rc/edit?type=news")
            await page.wait_for_function(
                '() => !!document.querySelector("iframe#ueditor_0")?.contentDocument?.body'
            )
            await page.evaluate(
                """(mode) => {
                    const body = document.querySelector('#ueditor_0').contentDocument.body;
                    body.addEventListener('input', () => {
                        if (!mode.save_cycle) return;
                        const status = document.querySelector('#save');
                        if (mode.overlap) {
                            const busy = document.createElement('span');
                            busy.textContent = '保存中';
                            document.body.appendChild(busy);
                            setTimeout(() => busy.remove(), 100);
                        } else {
                            status.textContent = '保存中';
                        }
                        if (!mode.overlap) {
                            fetch('/persist', {method:'POST', body:body.innerHTML}).then(() => {
                                status.textContent = '已保存';
                            });
                        }
                    });
                }""",
                {"save_cycle": save_cycle, "overlap": overlap},
            )
            async def current_editor(*_a, **_kw):
                frame = await (await page.query_selector("iframe#ueditor_0")).content_frame()
                return type("Editor", (), {
                    "root": frame, "selector": "body.view[contenteditable='true']",
                })()

            publisher = baijiahao.BaijiahaoPublisher()
            assert await page.locator(baijiahao._TITLE_SEL).count() == 1
            publisher._expected_submit_title = "测试标题"
            publisher._resolve_ueditor_frame = current_editor
            async def no_op(*_a, **_kw):
                return None
            async def title_ready(*_a, **_kw):
                return True
            publisher._wait_title_ok = title_ready
            publisher._require_legacy_editor_layout = no_op
            publisher._assert_online_subject = no_op
            editor = await current_editor()
            html = "<h2>结构标题</h2><p>完整的测试正文，包括<strong>强调文字</strong>。</p>"
            if old_draft:
                with pytest.raises(baijiahao.PlatformDownError, match="正文区域非空"):
                    await publisher._fill_body_trusted_paste(page, editor, html)
                assert publisher._body_write_result is None
            elif save_cycle and not overlap and not tamper_cover:
                await publisher._fill_body_trusted_paste(page, editor, html)
                assert publisher._body_write_result.strategy == "trusted_html_paste"
                assert publisher._body_write_result.format_preserved
                assert publisher._body_write_result.draft_reloaded
                await publisher._recheck_online_body_before_submit(page)
            elif tamper_cover:
                with pytest.raises(baijiahao.PlatformDownError, match="标题或封面未持久化"):
                    await publisher._fill_body_trusted_paste(page, editor, html)
                assert publisher._body_write_result is None
            else:
                with pytest.raises(baijiahao.PlatformDownError, match="重载后正文未完整恢复"):
                    await publisher._fill_body_trusted_paste(page, editor, html)
                assert publisher._body_write_result is None
        finally:
            await browser.close()


def test_native_paste_shape_rejects_model_present_or_ambiguous_body() -> None:
    shape = {
        "route_query": "type_news", "edui_count": "1", "iframe_count": "1",
        "body_count": "1", "body_writable": "yes", "top_other_editables": "0",
        "parent_ue": "absent", "parent_v2": "absent", "child_ue": "absent",
        "child_v2": "absent", "bound_instances": "0",
    }
    assert baijiahao._native_paste_shape_ready(shape)
    for change in (
        {"parent_v2": "present"}, {"body_count": "2_plus"},
        {"top_other_editables": "1"}, {"route_query": "other_route"},
        {"body_writable": "no"},
    ):
        assert not baijiahao._native_paste_shape_ready(dict(shape, **change))
