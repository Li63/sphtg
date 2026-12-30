from __future__ import annotations

from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.errors import PlatformDownError
from app.publishers import browserkit as bk
from app.publishers import douyin
from app.publishers import formkit as fk
from app.publishers.douyin import DouyinPublisher
from app.schemas import Account, Article, PublishOpts


def _article(content: str = "## 标题\n\n正文 **重点**\n\n- 一\n- 二") -> Article:
    return Article(title="测试", content=content)


def _editor(
    root: object, *, priority: str = "dedicated", selector: str = "[data-body='1']"
) -> fk.DetectedEditor:
    return fk.DetectedEditor(
        kind="prosemirror",
        selector=selector,
        priority=priority,
        frame_scope="main",
        tag_name="div",
        locator=object(),
        root=root,
    )


@pytest.mark.parametrize(
    ("mode", "expected_mode", "expected_code"),
    [
        ("douyin", "imagetext", "douyin"),
        ("imagetext", "imagetext", "douyin"),
        ("douyin_article", "article", "douyin_article"),
        ("article", "article", "douyin_article"),
    ],
)
def test_explicit_platform_modes_are_normalized_without_ambiguity(
    mode: str, expected_mode: str, expected_code: str
) -> None:
    publisher = DouyinPublisher(mode)

    assert publisher._mode == expected_mode  # noqa: SLF001
    assert publisher.code == expected_code


def test_unknown_publish_mode_fails_closed() -> None:
    with pytest.raises(ValueError, match="unsupported Douyin publish mode"):
        DouyinPublisher("video")


@pytest.mark.asyncio
async def test_article_dom_normalization_excludes_editor_controls_but_preserves_content() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except Exception as exc:  # noqa: BLE001
            pytest.skip(f"Chromium unavailable: {type(exc).__name__}")
        try:
            page = await browser.new_page()
            expected = '<p>正文</p><ul><li>列表</li></ul><p><img src="https://cdn.test/a.jpg"></p>'
            await page.set_content('''<div id="editor"><p>正文</p><ul><li><p>列表</p></li></ul>
                <p><span class="imageContainer-test"><img src="https://cdn.test/a.jpg"><button>编辑图片</button></span></p>
                <p><br class="ProseMirror-trailingBreak"></p>
                <p class="is-empty"><br class="ProseMirror-trailingBreak"></p></div>''')
            actual = await page.evaluate(douyin._DOUYIN_ARTICLE_CANONICAL_HTML_JS, "#editor")
            assert bk.format_structure_preserved(
                bk.summarize_html_structure(expected), bk.summarize_html_structure(actual), "rich",
            )
            await page.evaluate("()=>document.querySelector('#editor p').textContent='正文缺失'")
            changed = await page.evaluate(douyin._DOUYIN_ARTICLE_CANONICAL_HTML_JS, "#editor")
            assert not bk.format_structure_preserved(
                bk.summarize_html_structure(expected), bk.summarize_html_structure(changed), "rich",
            )
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_article_clear_removes_real_prosemirror_image_atoms_and_widgets() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except Exception as exc:  # noqa: BLE001
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Chromium binary not installed")
            raise
        try:
            page = await browser.new_page()
            await page.set_content('''
                <div id="editor" class="tiptap ProseMirror" contenteditable="true">
                  <p>上传前残留文本</p>
                  <div class="react-renderer node-image" contenteditable="false">
                    <div class="imageWrapper-a"><div class="imageContainer-a">
                      <img src="https://cdn.test/a.jpg">
                    </div><div class="imageDescriptionWrapper-a">
                      <textarea>图注 A</textarea>
                    </div></div>
                  </div>
                  <p contenteditable="false" data-type="image-widget" class="ProseMirror-widget">​</p>
                  <div class="react-renderer node-image" contenteditable="false">
                    <div class="imageWrapper-b"><div class="imageContainer-b">
                      <img src="https://cdn.test/b.jpg">
                    </div><div class="imageDescriptionWrapper-b">
                      <textarea>图注 B</textarea>
                    </div></div>
                  </div>
                  <p contenteditable="false" data-type="image-widget" class="ProseMirror-widget">​</p>
                </div>
            ''')
            await page.locator("#editor textarea").first.focus()
            editor = fk.DetectedEditor(
                kind="prosemirror",
                selector="#editor",
                priority="framework",
                frame_scope="main",
                tag_name="div",
                locator=page.locator("#editor"),
                root=page,
            )

            await DouyinPublisher("article")._clear_body(editor)

            state = await page.evaluate(douyin._BODY_CLEAR_STATE_JS, "#editor")
            assert douyin._body_clear_state_is_empty(state)
            assert await page.locator(
                "#editor img, #editor .node-image, "
                "#editor [data-type='image-widget'], #editor textarea"
            ).count() == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_manage_receipt_matches_real_douyin_work_card_heading() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except Exception as exc:  # noqa: BLE001
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Chromium binary not installed")
            raise
        context = await browser.new_context()

        async def serve_manage(route) -> None:
            await route.fulfill(
                status=200,
                content_type="text/html",
                body="<main></main>",
            )

        await context.route("https://creator.douyin.com/**", serve_manage)
        try:
            page = await context.new_page()
            await page.goto(
                "https://creator.douyin.com/creator-micro/content/manage/?tab=all",
                wait_until="load",
            )
            for mode, status_text in (("article", "审核中"), ("imagetext", "未通过")):
                await page.set_content(
                    '<main><div class="creator-work-card__card-a1">'
                    '<div class="creator-work-card__heading-Q3lDeQ">本次　作品标题</div>'
                    f'<span class="creator-work-card__status-a1">{status_text}</span>'
                    "</div></main>"
                )
                publisher = DouyinPublisher(mode)
                publisher._final_submit_source_page = page
                publisher._final_submit_source_was_editor = True
                publisher._submitted_title = "本次  作品标题"
                publisher._post_submit_api_accepted = True
                publisher._post_submit_item_id = "76543210"

                assert (
                    await publisher.classify_post_submit_navigation(
                        page, Article(title="兜底标题", content="正文")
                    )
                    == "submitted_list"
                )
            # 同前缀长标题与分段 DOM 标题均不得被误判为本次标题
            for html in (
                '<main><div class="creator-work-card__card-a1">'
                '<div class="creator-work-card__heading-Q3lDeQ">本次 作品标题（续集）'
                '<button>设置权限</button></div></div></main>',
                '<main><div class="creator-work-card__card-a1">'
                '<div class="creator-work-card__heading-Q3lDeQ">'
                '<span>本次 作品标题</span><span>（续集）</span>'
                '<button>设置权限</button></div></div></main>',
            ):
                await page.set_content(html)
                prefix_pub = DouyinPublisher("article")
                prefix_pub._final_submit_source_page = page
                prefix_pub._final_submit_source_was_editor = True
                prefix_pub._submitted_title = "本次 作品标题"
                prefix_pub._post_submit_api_accepted = True
                prefix_pub._post_submit_item_id = "76543210"
                assert (
                    await prefix_pub.classify_post_submit_navigation(
                        page, Article(title="本次 作品标题", content="正文")
                    )
                    is None
                )
        finally:
            await context.close()
            await browser.close()


@pytest.mark.asyncio
async def test_article_cover_probe_requires_loaded_image_in_cover_section() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except Exception as exc:  # noqa: BLE001
            pytest.skip(f"Chromium unavailable: {type(exc).__name__}")
        try:
            page = await browser.new_page()
            await page.set_content('''<div id="cover"><div><div><span class="title-content-test">封面设置</span></div></div>
                <img src="https://p0-creator-media-private.douyin.com/tos/image-a.jpg"></div>
                <div><img src="https://p0-creator-media-private.douyin.com/tos/other.jpg"></div>''')
            await page.evaluate("()=>Object.defineProperty(document.querySelector('#cover img'),'naturalWidth',{value:100})")
            probe = await page.evaluate(douyin._ARTICLE_COVER_STATE_JS)
            assert probe["ok"] is True
            assert "image-a.jpg" in probe["url"]
            await page.evaluate("()=>document.querySelector('#cover img').remove()")
            assert (await page.evaluate(douyin._ARTICLE_COVER_STATE_JS))["ok"] is False
        finally:
            await browser.close()


def test_imagetext_deduplicates_cover_rehydrated_as_inline_image(tmp_path) -> None:
    cover = tmp_path / "cover.png"
    inline_copy = tmp_path / "inline.png"
    other = tmp_path / "other.png"
    cover.write_bytes(b"same-image-bytes")
    inline_copy.write_bytes(b"same-image-bytes")
    other.write_bytes(b"different-image-bytes")

    images = DouyinPublisher("imagetext")._gather_images(
        Article(
            title="测试",
            content="正文",
            cover_local_path=str(cover),
            inline_images={"cover-reference": str(inline_copy), "other-reference": str(other)},
        )
    )

    assert images == [str(cover), str(other)]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("mode", "opposite_category", "expected_branch"),
    [
        ("douyin", "文章", "imagetext"),
        ("douyin_article", "图文", "article"),
    ],
)
async def test_content_category_cannot_switch_explicit_platform_mode(
    monkeypatch, mode: str, opposite_category: str, expected_branch: str
) -> None:
    publisher = DouyinPublisher(mode)
    publisher._final_submit_source_page = object()
    publisher._final_submit_source_was_editor = True
    publisher._submitted_title = "上一次标题"
    publisher._post_submit_api_accepted = True
    publisher._post_submit_item_id = "old-item"
    article_branch = AsyncMock(return_value="article-result")
    imagetext_branch = AsyncMock(return_value="imagetext-result")
    monkeypatch.setattr(publisher, "_publish_article", article_branch)
    monkeypatch.setattr(publisher, "_publish_imagetext", imagetext_branch)

    result = await publisher.do_publish(
        object(),
        Account(id=1, platform_code=publisher.code),
        _article(),
        PublishOpts(category=opposite_category),
        None,
    )

    assert result == f"{expected_branch}-result"
    assert publisher._final_submit_source_page is None
    assert publisher._final_submit_source_was_editor is False
    assert publisher._submitted_title == ""
    assert publisher._post_submit_api_accepted is False
    assert publisher._post_submit_item_id == ""
    if expected_branch == "article":
        article_branch.assert_awaited_once()
        imagetext_branch.assert_not_awaited()
    else:
        imagetext_branch.assert_awaited_once()
        article_branch.assert_not_awaited()


def test_imagetext_plain_conversion_removes_markdown_blocks_and_keeps_paragraphs() -> None:
    source = """## 格式标题

第一段 **重点内容**。

- 列表一
- 列表二

> 引用内容

| 列A | 列B |
| --- | --- |
| 值1 | 值2 |

最后一段 [链接文字](https://example.com) `代码`
"""

    plain = douyin._plain_text(source)

    for marker in (
        "## ",
        "**",
        "- 列表一",
        "> 引用内容",
        "| 列A |",
        "| --- |",
        "](",
        "`",
    ):
        assert marker not in plain
    for text in (
        "格式标题",
        "第一段",
        "重点内容",
        "列表一",
        "列表二",
        "引用内容",
        "列A",
        "值2",
        "链接文字",
        "代码",
    ):
        assert text in plain
    assert "\n\n" in plain


def test_imagetext_media_probe_never_counts_all_page_images() -> None:
    assert "root.querySelectorAll('img')" in douyin._IMG_UPLOAD_DONE_JS
    assert "document.querySelectorAll('img')" not in douyin._IMG_UPLOAD_DONE_JS
    assert "container.querySelectorAll('img')" in douyin._RESET_IMAGETEXT_IMAGES_JS


def test_imagetext_media_identity_rejects_ambiguous_duplicate_resources() -> None:
    state = {
        "state": "done",
        "sequence": [
            {"stable_id": "same-id", "url": "https://cdn.test/a.jpg"},
            {"stable_id": "same-id", "url": "https://cdn.test/b.jpg"},
        ],
    }

    assert DouyinPublisher._media_identity_sequence(state) is None


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("mode", "priority", "selectors", "marker"),
    [
        (
            "article",
            "dedicated",
            douyin._ARTICLE_BODY_SELECTORS,
            "data-geo-douyin-article-body",
        ),
        (
            "article",
            "framework",
            douyin._ARTICLE_BODY_SELECTORS,
            "data-geo-douyin-article-body",
        ),
        (
            "imagetext",
            "dedicated",
            douyin._IMAGETEXT_BODY_SELECTORS,
            "data-geo-douyin-imagetext-body",
        ),
        (
            "imagetext",
            "accessible_semantics",
            douyin._IMAGETEXT_BODY_SELECTORS,
            "data-geo-douyin-imagetext-body",
        ),
    ],
)
async def test_body_modes_use_dedicated_first_resolver_and_accept_safe_fallback(
    monkeypatch, mode: str, priority: str, selectors: tuple[str, ...], marker: str
) -> None:
    publisher = DouyinPublisher(mode)
    calls: list[tuple[tuple[str, ...], float, str]] = []

    async def _resolve(_page, dedicated, *, timeout, marker):
        calls.append((tuple(dedicated), timeout, marker))
        return _editor(object(), priority=priority)

    async def _execute(**kwargs):
        summary = bk.StructureSummary(text_length=20, image=0)
        return bk.BodyWriteResult(
            strategy=kwargs["strategies"][0].strategy,
            capability=kwargs["capability"],
            expected_structure=summary,
            actual_structure=bk.StructureSummary(),
            format_preserved=False,
            dispatched=True,
            draft_reloaded=False,
        )

    monkeypatch.setattr(fk, "resolve_body_editor", _resolve)
    monkeypatch.setattr(bk, "execute_body_write_repair", _execute)
    monkeypatch.setattr(bk, "has_element", lambda *_a, **_k: _async_value(False))
    monkeypatch.setattr(
        publisher,
        "_upload_and_rewrite_images",
        lambda _editor, html, _inline: _async_value(html),
    )

    if mode == "article":
        await publisher._fill_body(object(), _article())
    else:
        await publisher._fill_imagetext_text(
            object(), Article(title="测试", content="完整图文描述正文")
        )

    assert calls == [(selectors, 20.0 if mode == "article" else 8.0, marker)]
    if mode == "imagetext":
        assert "div[contenteditable='true']" not in selectors


@pytest.mark.asyncio
@pytest.mark.parametrize("mode", ["article", "imagetext"])
async def test_body_modes_reject_when_resolver_finds_no_safe_editor(
    monkeypatch, mode: str
) -> None:
    publisher = DouyinPublisher(mode)
    monkeypatch.setattr(fk, "resolve_body_editor", AsyncMock(return_value=None))
    monkeypatch.setattr(bk, "has_element", lambda *_a, **_k: _async_value(False))

    with pytest.raises(PlatformDownError, match="编辑器未找到|TipTap.*未找到"):
        if mode == "article":
            await publisher._fill_body(object(), _article())
        else:
            await publisher._fill_imagetext_text(
                object(), Article(title="测试", content="完整图文描述正文")
            )


@pytest.mark.asyncio
async def test_imagetext_records_actual_filled_title(monkeypatch) -> None:
    publisher = DouyinPublisher("imagetext")
    editor = _editor(object())
    monkeypatch.setattr(fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=True))
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value="实际填入标题"))
    monkeypatch.setattr(
        bk,
        "execute_body_write_repair",
        AsyncMock(
            return_value=bk.BodyWriteResult(
                strategy="native_setter",
                capability="plain",
                dispatched=True,
                reason="write_dispatched",
            )
        ),
    )

    await publisher._fill_imagetext_text(
        object(), Article(title="原始标题", content="完整图文描述正文")
    )

    assert publisher._submitted_title == "实际填入标题"


@pytest.mark.asyncio
@pytest.mark.parametrize(("mode", "limit"), (("article", 30), ("imagetext", 55)))
async def test_manage_receipt_falls_back_to_mode_limited_article_title(
    monkeypatch, mode: str, limit: int
) -> None:
    publisher = DouyinPublisher(mode)
    page = SimpleNamespace(
        url="https://creator.douyin.com/creator-micro/content/manage"
    )
    publisher._final_submit_source_page = page
    publisher._final_submit_source_was_editor = True
    publisher._post_submit_api_accepted = True
    publisher._post_submit_item_id = "76543210"
    raw_title = "Ｆｕｌｌ  Ｗｉｄｔｈ　" + ("长" * 80)
    expected = douyin._normalized_submission_title(raw_title.strip()[:limit])
    monkeypatch.setattr(
        bk, "classify_loaded_article_page", AsyncMock(return_value=None)
    )

    async def probe(_page, _script, **kwargs):
        assert kwargs["_arg"] == expected
        return {"ready": True, "blocked": False, "matched": True}

    monkeypatch.setattr(bk, "eval_script", probe)

    assert (
        await publisher.classify_post_submit_navigation(
            page, Article(title=raw_title, content="正文")
        )
        == "submitted_list"
    )




@pytest.mark.parametrize(
    ("body", "state"),
    [
        ('{"status_code":0,"item_id":"12345678"}', "success"),
        ('{"status_code":1001,"message":"内容违规"}', "rejected"),
        ('{"data":{"item_id":"12345678"}}', "success"),
        ('{"data":{}}', "unknown"),
        ("<html>gateway</html>", "unknown"),
        ("", "unknown"),
    ],
)
def test_publish_response_state_only_calls_explicit_business_code_rejected(
    body: str, state: str
) -> None:
    assert douyin._publish_response_state(body) == state












@pytest.mark.asyncio
async def test_imagetext_entry_uses_existing_file_input_without_opening_chooser(monkeypatch) -> None:
    publisher = DouyinPublisher("imagetext")
    page = AsyncMock()
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(douyin.asyncio, "sleep", AsyncMock())
    eval_script = AsyncMock(return_value={"ok": True, "multiple": True, "score": 100})
    monkeypatch.setattr(bk, "eval_script", eval_script)

    await publisher._open_imagetext_editor(page)

    page.get_by_role.assert_not_called()
    page.get_by_text.assert_not_called()
    eval_script.assert_awaited_once()


@pytest.mark.asyncio
async def test_imagetext_upload_uses_only_probed_image_input(monkeypatch) -> None:
    publisher = DouyinPublisher("imagetext")
    used: list[tuple[str, tuple[str, ...]]] = []
    uploaded = 0

    async def _eval(*_args, **kwargs):
        if kwargs.get("_func") == douyin._MARK_IMAGETEXT_UPLOAD_JS:
            return {"ok": True, "multiple": True, "score": 100}
        if kwargs.get("_func") == douyin._CALIBRATE_IMAGETEXT_MEDIA_JS:
            return {"ok": True}
        if kwargs.get("_func") == douyin._RESET_IMAGETEXT_IMAGES_JS:
            return {"ok": True, "before": 0, "clicked": 0}
        if kwargs.get("_func") == douyin._IMG_UPLOAD_DONE_JS:
            sequence = [
                {
                    "stable_id": f"https://cdn.test/{name}.jpg",
                    "url": f"https://cdn.test/{name}.jpg?x=1",
                }
                for name in ("a", "b")[:uploaded]
            ]
            return {"state": "done", "resolved": len(sequence), "sequence": sequence}
        return None

    async def _set_files(_page, selector, *paths):
        nonlocal uploaded
        uploaded += 1
        used.append((selector, paths))

    monkeypatch.setattr(bk, "eval_script", _eval)
    monkeypatch.setattr(bk, "set_files_on_input", _set_files)
    monkeypatch.setattr(publisher, "_has_publish_btn", lambda _p: _async_value(True))
    monkeypatch.setattr(douyin.imageutil, "compress_for_upload", lambda p: _async_value(p))

    await publisher._upload_imagetext_images(object(), ["/tmp/a.jpg", "/tmp/b.jpg"])

    assert used == [
        (douyin._IMAGETEXT_UPLOAD_SEL, ("/tmp/a.jpg",)),
        (douyin._IMAGETEXT_UPLOAD_SEL, ("/tmp/b.jpg",)),
    ]
    assert publisher._imagetext_media_mapping == (
        ("/tmp/a.jpg", "https://cdn.test/a.jpg"),
        ("/tmp/b.jpg", "https://cdn.test/b.jpg"),
    )


@pytest.mark.asyncio
async def test_imagetext_upload_recalibrates_after_post_editor_transition(monkeypatch) -> None:
    publisher = DouyinPublisher("imagetext")
    uploaded = False
    post_marked = False
    post_probes = 0

    async def _eval(*_args, **kwargs):
        nonlocal post_marked, post_probes
        func = kwargs.get("_func")
        if func == douyin._CALIBRATE_POST_IMAGETEXT_MEDIA_JS:
            post_probes += 1
            if uploaded:
                post_marked = True
                return {"ok": True, "mode": "post-editor", "count": 1}
            return {"ok": False, "reason": "not-post-editor"}
        if func == douyin._MARK_IMAGETEXT_UPLOAD_JS:
            return {"ok": True, "multiple": True, "score": 100}
        if func == douyin._CALIBRATE_IMAGETEXT_MEDIA_JS:
            return {"ok": True}
        if func == douyin._RESET_IMAGETEXT_IMAGES_JS:
            return {"ok": True, "before": 0, "clicked": 0}
        if func == douyin._IMG_UPLOAD_DONE_JS:
            if uploaded and not post_marked:
                return {"state": "invalid", "reason": "media-container-missing", "sequence": []}
            sequence = [] if not uploaded else [
                {"stable_id": "https://cdn.test/new.jpg", "url": "https://cdn.test/new.jpg?x=1"},
            ]
            return {"state": "done", "resolved": len(sequence), "sequence": sequence}
        return None

    async def _set_files(*_args, **_kwargs):
        nonlocal uploaded
        uploaded = True

    monkeypatch.setattr(bk, "eval_script", _eval)
    monkeypatch.setattr(bk, "set_files_on_input", _set_files)
    monkeypatch.setattr(publisher, "_has_publish_btn", lambda _p: _async_value(True))
    monkeypatch.setattr(douyin.imageutil, "compress_for_upload", lambda p: _async_value(p))

    await publisher._upload_imagetext_images(object(), ["/tmp/new.jpg"])

    assert post_probes >= 2
    assert publisher._imagetext_media_mapping == (("/tmp/new.jpg", "https://cdn.test/new.jpg"),)


@pytest.mark.asyncio
async def test_imagetext_second_image_uses_post_editor_file_chooser(monkeypatch) -> None:
    publisher = DouyinPublisher("imagetext")
    uploaded = 0
    direct_files = AsyncMock()
    chooser_files = AsyncMock()
    add_button = SimpleNamespace(click=AsyncMock())

    class ChooserContext:
        async def __aenter__(self):
            return SimpleNamespace(value=_async_value(SimpleNamespace(set_files=chooser_files)))

        async def __aexit__(self, *_args):
            return None

    page = SimpleNamespace(
        expect_file_chooser=lambda **_kwargs: ChooserContext(),
        get_by_role=lambda *_args, **_kwargs: add_button,
    )
    add_button.first = add_button

    async def _eval(*_args, **kwargs):
        func = kwargs.get("_func")
        if func == douyin._CALIBRATE_POST_IMAGETEXT_MEDIA_JS:
            return {"ok": True, "count": uploaded} if uploaded else {"ok": False, "reason": "not-post-editor"}
        if func == douyin._MARK_IMAGETEXT_UPLOAD_JS:
            return {"ok": True}
        if func == douyin._CALIBRATE_IMAGETEXT_MEDIA_JS:
            return {"ok": True}
        if func == douyin._RESET_IMAGETEXT_IMAGES_JS:
            return {"ok": True, "before": 0, "clicked": 0}
        if func == douyin._IMG_UPLOAD_DONE_JS:
            return {"state": "done", "sequence": [
                {"stable_id": f"https://cdn.test/{i}.jpg", "url": f"https://cdn.test/{i}.jpg"}
                for i in range(uploaded)
            ]}
        return None

    async def _direct(*_args):
        nonlocal uploaded
        await direct_files()
        uploaded += 1

    async def _chooser(_path):
        nonlocal uploaded
        uploaded += 1

    chooser_files.side_effect = _chooser
    monkeypatch.setattr(bk, "eval_script", _eval)
    monkeypatch.setattr(bk, "set_files_on_input", _direct)
    monkeypatch.setattr(publisher, "_has_publish_btn", lambda _p: _async_value(True))
    monkeypatch.setattr(douyin.imageutil, "compress_for_upload", lambda p: _async_value(p))

    await publisher._upload_imagetext_images(page, ["/tmp/a.jpg", "/tmp/b.jpg"])

    direct_files.assert_awaited_once()
    chooser_files.assert_awaited_once_with("/tmp/b.jpg")
    add_button.click.assert_awaited_once()
    assert len(publisher._imagetext_media_mapping) == 2


@pytest.mark.asyncio
async def test_imagetext_upload_remarks_repainted_input_before_file_delivery(monkeypatch) -> None:
    publisher = DouyinPublisher("imagetext")
    delivered = False
    set_attempts = 0

    async def _eval(*_args, **kwargs):
        func = kwargs.get("_func")
        if func == douyin._MARK_IMAGETEXT_UPLOAD_JS:
            return {"ok": True, "multiple": True, "score": 100}
        if func == douyin._CALIBRATE_IMAGETEXT_MEDIA_JS:
            return {"ok": True}
        if func == douyin._RESET_IMAGETEXT_IMAGES_JS:
            return {"ok": True, "before": 0, "clicked": 0}
        if func == douyin._IMG_UPLOAD_DONE_JS:
            sequence = [] if not delivered else [
                {"stable_id": "https://cdn.test/new.jpg", "url": "https://cdn.test/new.jpg"},
            ]
            return {"state": "done", "resolved": len(sequence), "sequence": sequence}
        return None

    async def _set_files(*_args, **_kwargs):
        nonlocal delivered, set_attempts
        set_attempts += 1
        if set_attempts == 1:
            raise RuntimeError('browserkit: file input "input[data-geo-imagetext-upload]" not found')
        delivered = True

    monkeypatch.setattr(bk, "eval_script", _eval)
    monkeypatch.setattr(bk, "set_files_on_input", _set_files)
    monkeypatch.setattr(publisher, "_has_publish_btn", lambda _p: _async_value(True))
    monkeypatch.setattr(douyin.imageutil, "compress_for_upload", lambda p: _async_value(p))

    await publisher._upload_imagetext_images(object(), ["/tmp/new.jpg"])

    assert set_attempts == 2
    assert publisher._imagetext_media_mapping == (("/tmp/new.jpg", "https://cdn.test/new.jpg"),)


@pytest.mark.asyncio
async def test_imagetext_upload_fails_closed_in_article_mode(monkeypatch) -> None:
    publisher = DouyinPublisher("imagetext")

    async def _eval(*_args, **kwargs):
        if kwargs.get("_func") == douyin._MARK_IMAGETEXT_UPLOAD_JS:
            return {"ok": False, "reason": "article-mode"}
        return None

    monkeypatch.setattr(bk, "eval_script", _eval)

    with pytest.raises(PlatformDownError, match="错误模式"):
        await publisher._upload_imagetext_images(object(), ["/tmp/a.jpg"])


@pytest.mark.asyncio
async def test_imagetext_upload_probe_selects_gallery_input_and_rejects_article_dom() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except Exception as exc:  # noqa: BLE001
            pytest.skip(f"Chromium unavailable: {type(exc).__name__}")
        page = await browser.new_page()
        try:
            await page.set_content(
                '<section>文章头图<input id="cover" type="file" accept="image/png"></section>'
                '<section>上传图文<input id="gallery" type="file" '
                'accept="image/jpeg,image/png" multiple></section>'
            )

            probe = await bk.eval_script(
                page,
                None,
                default=None,
                _func=douyin._MARK_IMAGETEXT_UPLOAD_JS,  # noqa: SLF001
                _arg=None,
            )

            assert probe["ok"] is True
            assert probe["multiple"] is True
            assert await page.locator(douyin._IMAGETEXT_UPLOAD_SEL).get_attribute(
                "id"
            ) == "gallery"

            await page.set_content(
                '<input class="semi-input" placeholder="请输入文章标题" '
                'style="display:block;width:200px;height:30px">'
                '<input type="file" accept="image/png" multiple>'
            )
            article_probe = await bk.eval_script(
                page,
                None,
                default=None,
                _func=douyin._MARK_IMAGETEXT_UPLOAD_JS,  # noqa: SLF001
                _arg=None,
            )

            assert article_probe == {"ok": False, "reason": "article-mode"}
            assert await page.locator(douyin._IMAGETEXT_UPLOAD_SEL).count() == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_imagetext_upload_rejects_unknown_or_stale_image(monkeypatch) -> None:
    publisher = DouyinPublisher("imagetext")
    uploaded = False

    async def _eval(*_args, **kwargs):
        func = kwargs.get("_func")
        if func == douyin._MARK_IMAGETEXT_UPLOAD_JS:
            return {"ok": True, "multiple": True, "score": 100}
        if func == douyin._CALIBRATE_IMAGETEXT_MEDIA_JS:
            return {"ok": True}
        if func == douyin._RESET_IMAGETEXT_IMAGES_JS:
            return {"ok": True, "before": 0, "clicked": 0}
        if func == douyin._IMG_UPLOAD_DONE_JS:
            sequence = [] if not uploaded else [
                {"stable_id": "https://cdn.test/stale.jpg", "url": "https://cdn.test/stale.jpg"},
                {"stable_id": "https://cdn.test/new.jpg", "url": "https://cdn.test/new.jpg"},
            ]
            return {"state": "done", "resolved": len(sequence), "sequence": sequence}
        return None

    async def _set_files(*_args, **_kwargs):
        nonlocal uploaded
        uploaded = True

    monkeypatch.setattr(bk, "eval_script", _eval)
    monkeypatch.setattr(bk, "set_files_on_input", _set_files)
    monkeypatch.setattr(publisher, "_has_publish_btn", lambda _p: _async_value(True))
    monkeypatch.setattr(douyin.imageutil, "compress_for_upload", lambda p: _async_value(p))

    with pytest.raises(PlatformDownError, match="未知资源|旧草稿"):
        await publisher._upload_imagetext_images(object(), ["/tmp/a.jpg"])








_DOUYIN_IMAGETEXT_DOM_MARKDOWN = """## 可读标题

第一段 **重点内容**。

- 步骤一
- 步骤二

> 引用说明

`print("ok")`

收尾段落。
"""




















async def _async_value(value):
    return value


pytestmark = pytest.mark.usefixtures("legacy_portal_body_renderer")
