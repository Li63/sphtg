from __future__ import annotations

from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.errors import FormatRepairExhaustedError, PlatformDownError, UnknownError
from app.publishers import browserkit as bk
from app.publishers import douyin
from app.publishers.douyin import DouyinPublisher
from app.schemas import Account, Article, PublishOpts


ARTICLE = Article(
    title="抖音文章安全测试",
    content="## 主标题\n\n正文 **重点内容**\n\n- 第一项\n- 第二项",
)


class _NavigationPage:
    def __init__(
        self,
        url: str = "https://creator.douyin.com/creator-micro/content/manage",
    ) -> None:
        self.url = url


def _arm_manage_receipt(
    publisher: DouyinPublisher, page: _NavigationPage, *, title: str = ARTICLE.title
) -> None:
    publisher._final_submit_source_page = page
    publisher._final_submit_source_was_editor = True
    publisher._submitted_title = title
    publisher._post_submit_api_accepted = True
    publisher._post_submit_item_id = "76543210"


@pytest.mark.asyncio
async def test_article_manage_navigation_is_accepted_after_same_tab_api_receipt(
    monkeypatch,
) -> None:
    publisher = DouyinPublisher("article")
    page = _NavigationPage(
        "https://creator.douyin.com/creator-micro/content/manage/?tab=all"
    )
    _arm_manage_receipt(publisher, page, title="抖音  文章安全测试")
    monkeypatch.setattr(bk, "classify_loaded_article_page", AsyncMock(return_value=None))

    async def probe(_page, _script, **kwargs):
        assert kwargs["_func"] == douyin._DOUYIN_MANAGE_SUBMISSION_STATE_JS
        assert kwargs["_arg"] == "抖音 文章安全测试"
        return {"ready": True, "blocked": False, "matched": True}

    monkeypatch.setattr(bk, "eval_script", probe)

    assert (
        await publisher.classify_post_submit_navigation(page, ARTICLE)
        == "submitted_list"
    )


@pytest.mark.asyncio
async def test_article_direct_destination_keeps_priority(monkeypatch) -> None:
    publisher = DouyinPublisher("article")
    page = _NavigationPage("https://www.douyin.com/note/76543210")
    monkeypatch.setattr(bk, "classify_loaded_article_page", AsyncMock(return_value="article"))
    monkeypatch.setattr(
        bk, "eval_script", AsyncMock(side_effect=AssertionError("list probe must not run"))
    )

    assert await publisher.classify_post_submit_navigation(page, ARTICLE) == "article"


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "blocked_case",
    (
        "other-tab",
        "editor-url",
        "unverified-editor",
        "api-not-accepted",
        "missing-item-id",
        "loading",
        "login-prompt",
        "slider-prompt",
        "title-missing",
        "empty-title",
    ),
)
async def test_article_manage_navigation_fails_closed(
    monkeypatch, blocked_case: str
) -> None:
    publisher = DouyinPublisher("article")
    source_page = _NavigationPage()
    page = source_page
    _arm_manage_receipt(publisher, source_page)
    article = ARTICLE
    state = {"ready": True, "blocked": False, "matched": True}

    if blocked_case == "other-tab":
        page = _NavigationPage()
    elif blocked_case == "editor-url":
        page.url = "https://creator.douyin.com/creator-micro/content/post/article"
    elif blocked_case == "unverified-editor":
        publisher._final_submit_source_was_editor = False
    elif blocked_case == "api-not-accepted":
        publisher._post_submit_api_accepted = False
    elif blocked_case == "missing-item-id":
        publisher._post_submit_item_id = ""
    elif blocked_case == "loading":
        state["ready"] = False
    elif blocked_case in {"login-prompt", "slider-prompt"}:
        state["blocked"] = True
    elif blocked_case == "title-missing":
        state["matched"] = False
    elif blocked_case == "empty-title":
        publisher._submitted_title = ""
        article = Article(title="", content="正文")

    monkeypatch.setattr(bk, "classify_loaded_article_page", AsyncMock(return_value=None))
    probe = AsyncMock(return_value=state)
    monkeypatch.setattr(bk, "eval_script", probe)

    assert await publisher.classify_post_submit_navigation(page, article) is None


@pytest.mark.asyncio
async def test_article_images_upload_once_before_pure_strategy_render(monkeypatch) -> None:
    publisher = DouyinPublisher("article")
    editor = SimpleNamespace(root=object(), selector=".ProseMirror")
    upload = AsyncMock(return_value="https://p3.douyinpic.com/image.jpg")
    clear = AsyncMock()
    monkeypatch.setattr(douyin.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(publisher, "_upload_inline", upload)
    monkeypatch.setattr(publisher, "_clear_body", clear)

    async def execute(**kwargs):
        assert upload.await_count == 1
        clear.assert_not_awaited()
        rendered = [path.render(kwargs["authoritative_source"]) for path in kwargs["strategies"]]
        assert len(set(rendered)) == 1
        assert "https://p3.douyinpic.com/image.jpg" in rendered[0]
        assert upload.await_count == 1
        await kwargs["strategies"][0].clear()
        clear.assert_awaited_once_with(editor)
        return bk.BodyWriteResult(
            strategy="prosemirror_transaction", capability="rich", dispatched=True,
            reason="write_dispatched",
        )

    monkeypatch.setattr(bk, "execute_body_write_repair", execute)
    await publisher._fill_body(
        object(),
        Article(
            title="抖音文章图片测试", content="正文\n\n![图](https://origin.example/image.jpg)",
            inline_images={"https://origin.example/image.jpg": "/tmp/image.jpg"},
        ),
    )
    upload.assert_awaited_once_with(editor, "/tmp/image.jpg")


@pytest.mark.asyncio
async def test_article_clear_failure_stops_before_paste_without_reupload(monkeypatch) -> None:
    publisher = DouyinPublisher("article")
    editor = SimpleNamespace(root=object(), selector=".ProseMirror")
    upload = AsyncMock(return_value="https://p3.douyinpic.com/image.jpg")
    clear = AsyncMock(side_effect=PlatformDownError("clear failed"))
    paste = AsyncMock(return_value=True)
    monkeypatch.setattr(douyin.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(publisher, "_upload_inline", upload)
    monkeypatch.setattr(publisher, "_clear_body", clear)
    monkeypatch.setattr(bk, "synthetic_paste_html", paste)
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=True))
    monkeypatch.setattr(bk, "format_structure_preserved", lambda *_args: True)

    with pytest.raises(PlatformDownError, match="clear failed"):
        await publisher._fill_body(
            object(),
            Article(
                title="抖音文章图片测试",
                content="正文\n\n![图](https://origin.example/image.jpg)",
                inline_images={"https://origin.example/image.jpg": "/tmp/image.jpg"},
            ),
        )

    clear.assert_awaited_once_with(editor)
    upload.assert_awaited_once_with(editor, "/tmp/image.jpg")
    paste.assert_not_awaited()
    assert publisher._body_write_result is None


@pytest.mark.asyncio
async def test_article_without_tiptap_instance_uses_html_paste(monkeypatch) -> None:
    publisher = DouyinPublisher("article")
    editor = SimpleNamespace(root=object(), selector=".ProseMirror")
    clear = AsyncMock()
    paste = AsyncMock(return_value=True)
    monkeypatch.setattr(douyin.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(publisher, "_clear_body", clear)
    monkeypatch.setattr(bk, "synthetic_paste_html", paste)
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=False))
    monkeypatch.setattr(bk, "format_structure_preserved", lambda *_args: True)

    await publisher._fill_body(object(), Article(title="测试", content="完整文章正文"))

    clear.assert_awaited_once_with(editor)
    paste.assert_awaited_once()
    assert publisher._body_write_result.strategy == "html_only_paste"


@pytest.mark.asyncio
@pytest.mark.parametrize("mapped", (False, True))
async def test_article_missing_or_failed_image_stops_before_body_write(
    monkeypatch, mapped: bool
) -> None:
    publisher = DouyinPublisher("article")
    editor = SimpleNamespace(root=object(), selector=".ProseMirror")
    upload = AsyncMock(return_value="")
    clear = AsyncMock()
    execute = AsyncMock(side_effect=AssertionError("body write must not start"))
    monkeypatch.setattr(douyin.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(publisher, "_upload_inline", upload)
    monkeypatch.setattr(publisher, "_clear_body", clear)
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)
    article = Article(
        title="抖音文章图片测试", content="正文\n\n![图](https://origin.example/image.jpg)",
        inline_images={"https://origin.example/image.jpg": "/tmp/image.jpg"} if mapped else {},
    )

    with pytest.raises(UnknownError if mapped else PlatformDownError):
        await publisher._fill_body(object(), article)

    assert upload.await_count == int(mapped)
    clear.assert_not_awaited()
    execute.assert_not_awaited()


@pytest.mark.asyncio
async def test_article_validates_all_image_mappings_before_first_upload(monkeypatch) -> None:
    publisher = DouyinPublisher("article")
    upload = AsyncMock(side_effect=AssertionError("no upload may begin"))
    monkeypatch.setattr(publisher, "_upload_inline", upload)
    html = '<p>正文</p><img src="https://origin.example/a.jpg"><img src="https://origin.example/b.jpg">'

    with pytest.raises(PlatformDownError, match="缺少本地文件映射"):
        await publisher._upload_and_rewrite_images(
            object(), html, {"https://origin.example/a.jpg": "/tmp/a.jpg"}
        )

    upload.assert_not_awaited()


@pytest.mark.asyncio
async def test_article_clear_false_fails_before_body_write(monkeypatch) -> None:
    publisher = DouyinPublisher("article")
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=False))
    monkeypatch.setattr(douyin.asyncio, "sleep", AsyncMock())

    with pytest.raises(PlatformDownError, match="无法清空"):
        await publisher._clear_body(SimpleNamespace(root=object(), selector=".ProseMirror"))


def _clear_state(**overrides) -> dict[str, object]:
    state: dict[str, object] = {
        "found": True,
        "text_length": 0,
        "image_count": 0,
        "node_image_count": 0,
        "image_widget_count": 0,
        "caption_count": 0,
    }
    state.update(overrides)
    return state


@pytest.mark.asyncio
async def test_article_clear_retries_until_text_and_image_atoms_are_gone(
    monkeypatch,
) -> None:
    publisher = DouyinPublisher("article")
    probes = iter(
        (
            _clear_state(image_count=1, node_image_count=1, image_widget_count=1),
            _clear_state(),
        )
    )
    clear_calls = 0

    async def evaluate(*_args, **kwargs):
        nonlocal clear_calls
        if kwargs.get("_func") == douyin._CLEAR_BODY_JS:
            clear_calls += 1
            return True
        if kwargs.get("_func") == douyin._BODY_CLEAR_STATE_JS:
            return next(probes)
        raise AssertionError("unexpected body-clear script")

    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(douyin.asyncio, "sleep", AsyncMock())

    await publisher._clear_body(
        SimpleNamespace(root=object(), locator=object(), selector=".ProseMirror")
    )

    assert clear_calls == 2


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "residue",
    (
        _clear_state(image_count=1, node_image_count=1),
        _clear_state(text_length=4),
    ),
)
async def test_article_clear_fails_closed_after_bounded_retries(
    monkeypatch, residue: dict[str, object]
) -> None:
    publisher = DouyinPublisher("article")
    clear_calls = 0

    async def evaluate(*_args, **kwargs):
        nonlocal clear_calls
        if kwargs.get("_func") == douyin._CLEAR_BODY_JS:
            clear_calls += 1
            return True
        if kwargs.get("_func") == douyin._BODY_CLEAR_STATE_JS:
            return residue
        raise AssertionError("unexpected body-clear script")

    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(douyin.asyncio, "sleep", AsyncMock())

    with pytest.raises(PlatformDownError, match="无法清空"):
        await publisher._clear_body(
            SimpleNamespace(root=object(), locator=object(), selector=".ProseMirror")
        )

    assert clear_calls == 5


@pytest.mark.asyncio
async def test_article_paste_poll_accepts_later_matching_readback(monkeypatch) -> None:
    publisher = DouyinPublisher("article")
    editor = SimpleNamespace(root=object(), selector=".ProseMirror")
    expected_html = "<p>完整文章正文</p>"
    readbacks = iter(("<p>完整</p>", expected_html))
    canonical_reads = 0

    async def evaluate(*_args, **kwargs):
        nonlocal canonical_reads
        if kwargs.get("_func") == douyin._DOUYIN_ARTICLE_CANONICAL_HTML_JS:
            canonical_reads += 1
            return next(readbacks)
        return False

    monkeypatch.setattr(douyin.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(
        douyin, "render_publish_body_html", AsyncMock(return_value=expected_html)
    )
    monkeypatch.setattr(
        publisher, "_upload_and_rewrite_images", AsyncMock(return_value=expected_html)
    )
    monkeypatch.setattr(publisher, "_clear_body", AsyncMock())
    monkeypatch.setattr(bk, "synthetic_paste_html", AsyncMock(return_value=True))
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(douyin.asyncio, "sleep", AsyncMock())

    await publisher._fill_body(
        object(), Article(title="测试", content="完整文章正文")
    )

    assert canonical_reads == 2
    assert publisher._body_write_result.dispatched is True
    assert publisher._body_write_result.strategy == "html_only_paste"


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("expected_html", "actual_html", "reason", "actual_images"),
    (
        (
            '<p>敏感测试正文</p><p><img src="https://cdn.test/a.jpg"></p>',
            '<p>敏感测试正文</p><p><img src="https://cdn.test/a.jpg"><img src="https://cdn.test/b.jpg"></p>',
            "image_mismatch",
            2,
        ),
        (
            '<p>敏感测试正文</p><p><img src="https://cdn.test/a.jpg"><img src="https://cdn.test/b.jpg"></p>',
            '<p>敏感测试正文</p><p><img src="https://cdn.test/a.jpg"></p>',
            "image_mismatch",
            1,
        ),
        (
            "<p>敏感测试正文不可泄露</p>",
            "<p>敏感测试正文</p>",
            "text_mismatch",
            0,
        ),
    ),
)
async def test_article_paste_failure_reports_real_content_free_diagnostic(
    monkeypatch,
    expected_html: str,
    actual_html: str,
    reason: str,
    actual_images: int,
) -> None:
    publisher = DouyinPublisher("article")
    editor = SimpleNamespace(root=object(), selector=".ProseMirror")

    async def evaluate(*_args, **kwargs):
        if kwargs.get("_func") == douyin._DOUYIN_ARTICLE_CANONICAL_HTML_JS:
            return actual_html
        return False

    monkeypatch.setattr(douyin.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(
        douyin, "render_publish_body_html", AsyncMock(return_value=expected_html)
    )
    monkeypatch.setattr(
        publisher, "_upload_and_rewrite_images", AsyncMock(return_value=expected_html)
    )
    monkeypatch.setattr(publisher, "_clear_body", AsyncMock())
    monkeypatch.setattr(bk, "synthetic_paste_html", AsyncMock(return_value=True))
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(douyin, "_ARTICLE_PASTE_VERIFY_TIMEOUT", 0.0)

    with pytest.raises(FormatRepairExhaustedError) as caught:
        await publisher._fill_body(
            object(), Article(title="测试", content="敏感测试正文不可泄露")
        )

    validation = caught.value.format_validation
    expected_stage = f"readback.douyin_article.{reason}"
    assert validation["actual_structure"].text_length > 0
    assert validation["actual_structure"].image == actual_images
    assert validation["text_coverage"] == bk.text_coverage(
        validation["expected_structure"], validation["actual_structure"]
    )
    assert validation["failure_stage"] == expected_stage
    assert expected_stage in caught.value.detail
    assert "敏感测试正文" not in caught.value.detail

    from app.api.publish import _format_validation_from_failure

    serialized = _format_validation_from_failure(caught.value, publisher, "douyin_article")
    assert serialized is not None
    assert serialized.failure_stage == expected_stage
    assert serialized.actual_structure["image"] == actual_images
    assert serialized.actual_structure["text_length"] > 0



























@pytest.mark.asyncio
async def test_article_dry_run_uses_real_branch_without_checkpoint_or_submit(
    monkeypatch,
) -> None:
    publisher = DouyinPublisher("article")
    checkpoints: list[tuple[str, str]] = []

    monkeypatch.setattr(publisher, "_open_article_editor", AsyncMock())
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=ARTICLE.title))
    monkeypatch.setattr(publisher, "_fill_body", AsyncMock())
    monkeypatch.setattr(publisher, "maybe_declare_ai", AsyncMock())
    monkeypatch.setattr(publisher, "_is_article_editor", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_has_publish_btn", AsyncMock(return_value=True))
    submit = AsyncMock(side_effect=AssertionError("dry-run must not submit"))
    monkeypatch.setattr(publisher, "_click_publish_and_extract", submit)

    async def on_step(message: str, state: str = "") -> None:
        if state:
            checkpoints.append((message, state))

    result = await publisher.do_publish(
        object(),
        Account(id=1, platform_code="douyin_article"),
        ARTICLE,
        PublishOpts(dry_run=True),
        on_step,
    )

    assert result.platform_post_id == "dry-run"
    assert checkpoints == []
    assert publisher._submitted_title == ARTICLE.title
    submit.assert_not_awaited()


class _AmbiguousButton:
    def __init__(self, page: "_AmbiguousPage") -> None:
        self.page = page

    @property
    def first(self):
        return self

    async def count(self) -> int:
        return 1

    async def wait_for(self, **_kwargs) -> None:
        self.page.events.append("button-visible")

    async def click(self, **_kwargs) -> None:
        self.page.clicks += 1
        self.page.events.append("click")
        raise TimeoutError("delivery cannot be proven")


class _AmbiguousPage:
    def __init__(self) -> None:
        self.events: list[str] = []
        self.clicks = 0
        self.role_lookups = 0

    def on(self, *_args) -> None:
        return None

    def remove_listener(self, *_args) -> None:
        return None

    def get_by_role(self, *_args, **_kwargs) -> _AmbiguousButton:
        self.role_lookups += 1
        return _AmbiguousButton(self)


@pytest.mark.asyncio
async def test_article_final_submit_is_single_shot_and_ambiguous_after_checkpoint(
    monkeypatch,
) -> None:
    publisher = DouyinPublisher("article")
    page = _AmbiguousPage()

    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(publisher, "_is_article_editor", AsyncMock(return_value=True))

    async def checkpoint(_message: str, state: str = "") -> None:
        page.events.append(f"checkpoint:{state}")

    with pytest.raises(UnknownError, match="禁止再次点击"):
        await publisher._click_publish_and_extract(
            page, checkpoint, body_mode="article"
        )

    assert page.events == [
        "button-visible",
        f"checkpoint:{douyin.SUBMIT_STATE_FINAL_STARTED}",
        "click",
    ]
    assert page.role_lookups == 1
    assert page.clicks == 1


@pytest.mark.asyncio
async def test_article_duplicate_publish_buttons_stop_before_checkpoint(monkeypatch) -> None:
    publisher = DouyinPublisher("article")
    page = _AmbiguousPage()
    button = _AmbiguousButton(page)
    button.count = AsyncMock(return_value=2)
    page.get_by_role = lambda *_args, **_kwargs: button
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    checkpoint = AsyncMock()

    with pytest.raises(PlatformDownError, match="唯一"):
        await publisher._click_publish_and_extract(page, checkpoint, body_mode="article")

    checkpoint.assert_not_awaited()
    assert page.clicks == 0


@pytest.mark.asyncio
async def test_article_cover_upload_polls_for_delayed_confirm_button_and_marks_stage(
    monkeypatch,
) -> None:
    publisher = DouyinPublisher("article")
    probe_calls = 0
    confirm_calls = 0
    confirmed = False

    async def evaluate(_page, *_args, **kwargs):
        nonlocal probe_calls
        if kwargs.get("_func") == douyin._ARTICLE_COVER_STATE_JS:
            probe_calls += 1
            if confirmed:
                return {"ok": True, "url": "https://p0-creator-media-private.douyin.com/tos/new-cover.jpg"}
            return {"ok": False, "reason": "cover-image-count", "count": 0}
        return False

    async def click_confirm(_page) -> bool:
        nonlocal confirm_calls, confirmed
        confirm_calls += 1
        if confirm_calls >= 3:
            confirmed = True
            return True
        return False

    class _CoverPage:
        def get_by_text(self, *_args, **_kwargs):
            return SimpleNamespace(first=SimpleNamespace(scroll_into_view_if_needed=AsyncMock()))

        def expect_file_chooser(self, **_kwargs):
            raise RuntimeError("fallback to hidden input")

    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(publisher, "_click_cover_confirm_button", click_confirm)
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=True))
    monkeypatch.setattr(bk, "set_files_on_input", AsyncMock())
    monkeypatch.setattr(douyin.asyncio, "sleep", AsyncMock())

    trace = bk.PreSubmitTrace()
    token = bk._pre_submit_trace.set(trace)
    try:
        await publisher._upload_cover(_CoverPage(), "/tmp/cover.png")
    finally:
        bk._pre_submit_trace.reset(token)

    assert trace.stage == "cover_media"
    assert confirm_calls == 3
    assert probe_calls >= 4


@pytest.mark.parametrize("bad_id", ("", "x", "ab", "true", "success", "0", "a" * 121))
def test_douyin_post_submit_item_id_enforces_success_evidence_contract(bad_id: str) -> None:
    assert douyin._valid_post_submit_item_id(bad_id, "douyin_article") == ""
    assert douyin._valid_post_submit_item_id(bad_id, "douyin") == ""
    assert douyin._valid_post_submit_item_id("76543210", "douyin_article") == "76543210"


@pytest.mark.asyncio
async def test_article_4xx_create_v2_response_never_activates_manage_receipt(
    monkeypatch,
) -> None:
    publisher = DouyinPublisher("article")
    listeners: dict[str, list] = {"request": [], "response": []}

    class _FakeBtn:
        async def count(self) -> int:
            return 1

        @property
        def first(self):
            return self

        async def wait_for(self, **_kwargs) -> None:
            return None

        async def click(self, **_kwargs) -> None:
            req = SimpleNamespace(
                method="POST",
                url="https://creator.douyin.com/web/api/media/aweme/create_v2/",
                post_data="",
            )
            for fn in listeners["request"]:
                fn(req)
            resp = SimpleNamespace(
                request=req,
                status=400,
                url=req.url,
                text=AsyncMock(return_value='{"status_code": 0, "item_id": "76543210"}'),
            )
            for fn in listeners["response"]:
                fn(resp)

    class _FakePage:
        url = "https://creator.douyin.com/creator-micro/content/post/article"

        def on(self, event: str, fn) -> None:
            listeners[event].append(fn)

        def remove_listener(self, event: str, fn) -> None:
            if fn in listeners[event]:
                listeners[event].remove(fn)

        def get_by_role(self, *_args, **_kwargs):
            return _FakeBtn()

    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(publisher, "_is_article_editor", AsyncMock(return_value=True))
    monkeypatch.setattr(bk, "note_final_publish_click", lambda _p: None)

    with pytest.raises(UnknownError, match="非 2xx"):
        await publisher._click_publish_and_extract(
            _FakePage(), AsyncMock(), body_mode="article"
        )
    assert publisher._post_submit_api_accepted is False
    assert publisher._post_submit_item_id == ""


pytestmark = pytest.mark.usefixtures("legacy_portal_body_renderer")
