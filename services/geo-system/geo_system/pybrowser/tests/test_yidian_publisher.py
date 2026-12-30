import asyncio
import os
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.errors import (  # noqa: E402
    ContentRejectedError,
    FormatRepairExhaustedError,
    LoginRequiredError,
    PlatformDownError,
    UnknownError,
)
from app.publishers import browserkit as bk  # noqa: E402
from app.publishers import formkit as fk  # noqa: E402
from app.publishers.yidian import (  # noqa: E402
    _AI_LABELS,
    _BODY,
    _BODY_MARKER,
    _BODY_IMAGE_FALLBACK_INPUTS,
    _BODY_IMAGE_INSERT,
    _BODY_IMAGE_MODAL,
    _BODY_IMAGE_TRIGGER,
    _CHANNEL,
    _COVER_CANDIDATE,
    _COVER_TARGET,
    _COVER_UPLOAD_INPUT,
    _CONFIRM_BUTTON,
    _CONFIRM_DIALOG,
    _CONFIRM_TEXT,
    _CONFIRM_TITLE,
    _EDITOR,
    _EDITOR_LINKS,
    _LOGIN_CONTROLS,
    _MANAGE_URL,
    _NEW_FUNCTION_DIALOG,
    _NEW_FUNCTION_ACK,
    _NEW_FUNCTION_CLOSE,
    _NEW_FUNCTION_OVERLAY,
    _SUBMIT_CONTROLS,
    _TITLE,
    YidianPublisher,
    _response_kind,
    declaration_labels,
    image_upload_paths,
)
from app.schemas import Account, Article, PublishOpts  # noqa: E402


def test_yidian_uses_official_pc_editor_route_and_dom_contract():
    assert _EDITOR == "https://mp.yidianzixun.com/#/Writing/articleEditor"
    assert "a[href*='/Writing/articleEditor']" in _EDITOR_LINKS
    assert _NEW_FUNCTION_DIALOG == (_NEW_FUNCTION_ACK, _NEW_FUNCTION_CLOSE)
    assert _NEW_FUNCTION_DIALOG[0] == ".newFuncDialog .btn-wrap button"
    assert _NEW_FUNCTION_OVERLAY == (".newFuncDialog > .bg",)
    assert ".main-writing .post-title" in _TITLE
    assert "#imedia-article.edui-body-container[contenteditable='true']" in _BODY
    assert _BODY_MARKER == "data-geo-yidian-body"
    assert ".toolbar-item.uploader-btn.multiple-image.can-show-title" in _BODY_IMAGE_TRIGGER
    assert ".mp-dialog .image-uploader-container.local" in _BODY_IMAGE_MODAL
    assert "input#male[type='file'][multiple][accept*='image']" in _BODY_IMAGE_FALLBACK_INPUTS[0]
    assert ".mp-dialog .btn-wrap button.mp-btn-primary.mp-btn-imageupload" in _BODY_IMAGE_INSERT
    assert all("video" not in selector for selector in _BODY_IMAGE_FALLBACK_INPUTS)
    assert ".cover-container > .cover-setter:first-child .cover-item" in _COVER_TARGET[0]
    assert ".cover-selector .upload-img-container input[type='file']" in _COVER_UPLOAD_INPUT[0]
    assert ".cover-selector .pre-img-item" in _COVER_CANDIDATE[0]
    assert ".toolbar-item.select-btn input[name='cate']" in _CHANNEL
    assert _SUBMIT_CONTROLS == (
        ".publish-footer button.mp-btn-primary.mp-btn-large-article",
    )
    assert _CONFIRM_DIALOG == (
        "#dialog.dialog-msg.modal > .dialog.warning.showDialogBody",
    )
    assert _CONFIRM_BUTTON == (
        ".relative-container .btn-container > button.mp-btn.mp-btn-primary.mp-btn-large",
    )


def test_yidian_declaration_mapping_is_strict_and_ai_is_single_select():
    assert declaration_labels("original") == ("无需声明",)
    assert declaration_labels("reprint") == ("内容取材网络",)
    assert declaration_labels("web_source") == ("内容取材网络",)
    assert declaration_labels("original", declare_ai_generated=True) == _AI_LABELS
    assert declaration_labels("reprint", declare_ai_generated=True) == _AI_LABELS
    with pytest.raises(ContentRejectedError, match="不支持的一点号内容声明"):
        declaration_labels("guess")


def test_yidian_submission_endpoints_are_exact():
    assert _response_kind("POST", "https://mp.yidianzixun.com/model/Article") == "save"
    assert _response_kind("POST", "https://mp.yidianzixun.com/model/Article/123") == "save"
    assert (
        _response_kind(
            "GET", "https://mp.yidianzixun.com/api/post/publish?post_id=123"
        )
        == "publish"
    )
    assert _response_kind("GET", "https://mp.yidianzixun.com/model/Article") == ""
    assert _response_kind("POST", "https://example.com/api/post/publish") == ""


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("matches", "expected"),
    [([], False), (["stable-id"], True), (["stable-id", "stable-id"], False)],
    ids=["missing", "unique", "duplicate"],
)
async def test_yidian_manage_page_requires_unique_stable_id(
    monkeypatch, matches, expected
):
    class Page:
        def __init__(self):
            self.gotos = []

        async def goto(self, url, **kwargs):
            self.gotos.append((url, kwargs))

    page = Page()
    monkeypatch.setattr("app.publishers.yidian.asyncio.sleep", AsyncMock())
    monkeypatch.setattr(
        "app.publishers.yidian.bk.eval_script", AsyncMock(return_value=matches)
    )

    got = await YidianPublisher()._verify_managed_article_id(page, "stable-id")

    assert got is expected
    assert page.gotos == [
        (_MANAGE_URL, {"wait_until": "commit", "timeout": 20000})
    ]


@pytest.mark.parametrize(
    ("publish_body", "rejected"),
    [
        ('{"code":0}', False),
        ('{"code":1001,"status":"pending"}', True),
        ('{"ok":false,"code":0}', True),
    ],
)
def test_yidian_submit_clicks_once_and_requires_real_id_plus_publish(
    monkeypatch, publish_body, rejected
):
    class FakeRequest:
        def __init__(self, method, url):
            self.method = method
            self.url = url

    class FakeResponse:
        def __init__(self, method, url, body):
            self.request = FakeRequest(method, url)
            self.url = url
            self.status = 200
            self.body = body

        async def text(self):
            return self.body

    class FakeSubmit:
        def __init__(self, page):
            self.page = page
            self.clicks = 0

        async def inner_text(self):
            return "发布"

        async def is_disabled(self):
            return False

        async def scroll_into_view_if_needed(self, **_kwargs):
            return None

        async def click(self, **_kwargs):
            self.clicks += 1
            self.page.dialog_visible = True

    class FakeText:
        def __init__(self, text):
            self.text = text

        async def inner_text(self):
            return self.text

    class FakeConfirm:
        def __init__(self, page):
            self.page = page
            self.clicks = 0
            self.first = self

        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def inner_text(self):
            return "确定"

        async def is_disabled(self):
            return False

        async def click(self, **_kwargs):
            self.clicks += 1
            responses = (
                FakeResponse(
                    "POST",
                    "https://mp.yidianzixun.com/model/Article",
                    '{"docId":"yd-real-49"}',
                ),
                FakeResponse(
                    "GET",
                    "https://mp.yidianzixun.com/api/post/publish?post_id=yd-real-49",
                    publish_body,
                ),
            )
            for response in responses:
                for handler in tuple(self.page.handlers["request"]):
                    handler(response.request)
                for handler in tuple(self.page.handlers["response"]):
                    handler(response)

    class FakeDialog:
        def __init__(self, page):
            self.page = page

        def locator(self, selector):
            if selector == ":scope > .body > .title":
                return FakeText(_CONFIRM_TITLE)
            if selector == ":scope > .body > .text":
                return FakeText(_CONFIRM_TEXT)
            if selector == _CONFIRM_BUTTON[0]:
                return self.page.confirm
            raise AssertionError(selector)

    class FakePage:
        def __init__(self):
            self.handlers = {"response": [], "request": []}
            self.dialog_visible = False
            self.submit = FakeSubmit(self)
            self.dialog = FakeDialog(self)
            self.confirm = FakeConfirm(self)

        def on(self, event, handler):
            self.handlers[event].append(handler)

        def remove_listener(self, event, handler):
            self.handlers[event].remove(handler)

    page = FakePage()

    async def first_locator(root, selectors, **_kwargs):
        if root is page and selectors is _SUBMIT_CONTROLS:
            return page.submit
        if root is page and selectors is _CONFIRM_DIALOG:
            return page.dialog if page.dialog_visible else None
        raise AssertionError((root, selectors))

    async def classify_page_block(_page):
        return None

    monkeypatch.setattr("app.publishers.yidian.fk.first_locator", first_locator)
    monkeypatch.setattr("app.publishers.yidian.fk.classify_page_block", classify_page_block)

    async def validate_body(_self, _page):
        return None

    monkeypatch.setattr(
        YidianPublisher,
        "_verify_managed_article_id",
        AsyncMock(return_value=True),
    )

    steps = []

    async def on_step(step, _detail):
        steps.append(step)

    if rejected:
        with pytest.raises(ContentRejectedError, match="拒绝本次发布"):
            asyncio.run(YidianPublisher()._submit_article_once(page, on_step=on_step, timeout=1.0))
    else:
        result = asyncio.run(
            YidianPublisher()._submit_article_once(page, on_step=on_step, timeout=1.0)
        )

    assert page.submit.clicks == 1
    assert page.confirm.clicks == 1
    assert steps == ["进入一点号最终发布流程", "确认提交一点号审核"]
    if not rejected:
        assert result.platform_post_id == "yd-real-49"
        assert result.preview_url == ""


@pytest.mark.parametrize("response_arrives", [True, False])
def test_yidian_first_click_publish_request_never_clicks_confirmation(
    monkeypatch, response_arrives
):
    class Request:
        method = "GET"
        url = "https://mp.yidianzixun.com/api/post/publish?post_id=direct-1"

    class Response:
        request = Request()
        url = Request.url
        status = 200

        async def text(self):
            return '{"code":0}'

    class Submit:
        def __init__(self, page):
            self.page = page
            self.clicks = 0

        async def inner_text(self):
            return "发布"

        async def is_disabled(self):
            return False

        async def scroll_into_view_if_needed(self, **_kwargs):
            return None

        async def click(self, **_kwargs):
            self.clicks += 1
            request = Request()
            for handler in tuple(self.page.handlers["request"]):
                handler(request)
            if response_arrives:
                response = Response()
                response.request = request
                for handler in tuple(self.page.handlers["response"]):
                    handler(response)
            else:
                # A pre-click request may finish after the current click.
                # The matching endpoint alone cannot authenticate that response.
                for handler in tuple(self.page.handlers["response"]):
                    handler(Response())

    class Page:
        def __init__(self):
            self.handlers = {"request": [], "response": []}
            self.submit = Submit(self)

        def on(self, event, handler):
            self.handlers[event].append(handler)

        def remove_listener(self, event, handler):
            self.handlers[event].remove(handler)

    page = Page()
    steps = []

    async def first_locator(_page, selectors, **_kwargs):
        if selectors is _SUBMIT_CONTROLS:
            return page.submit
        if selectors is _CONFIRM_DIALOG:
            raise AssertionError("发布请求已经派发，不得探测或点击确认弹窗")
        raise AssertionError(selectors)

    async def on_step(step, _detail):
        steps.append(step)

    async def classify_page_block(_page):
        return None

    monkeypatch.setattr("app.publishers.yidian.fk.first_locator", first_locator)
    monkeypatch.setattr("app.publishers.yidian.fk.classify_page_block", classify_page_block)
    if response_arrives:
        result = asyncio.run(
            YidianPublisher()._submit_article_once(page, on_step=on_step, timeout=0.05)
        )
        assert result.submission_receipt == "publish_api_accepted"
    else:
        with pytest.raises(UnknownError, match="明确成功证据"):
            asyncio.run(
                YidianPublisher()._submit_article_once(
                    page, on_step=on_step, timeout=0.05
                )
            )
    assert page.submit.clicks == 1
    assert steps == ["进入一点号最终发布流程"]


@pytest.mark.asyncio
async def test_yidian_body_resolver_prefers_dedicated_editor(monkeypatch):
    class Candidate:
        pass

    page = object()
    candidate = Candidate()

    async def dedicated_body_editor(root, selectors, **kwargs):
        assert root is page
        assert selectors is _BODY
        assert kwargs == {"timeout": 25.0}
        return candidate, page, 0, {
            "eligible": True,
            "kind": "contenteditable",
            "tag_name": "div",
        }

    detector = AsyncMock(side_effect=AssertionError("detector must not run"))
    monkeypatch.setattr(fk, "_dedicated_body_editor", dedicated_body_editor)
    monkeypatch.setattr(fk, "_replace_editor_marker", AsyncMock(return_value=True))
    monkeypatch.setattr(fk, "detect_body_editor", detector)

    resolved = await fk.resolve_body_editor(
        page, _BODY, timeout=25.0, marker=_BODY_MARKER
    )

    assert resolved is not None
    assert resolved.locator is candidate
    assert resolved.priority == "dedicated"
    assert resolved.selector == '[data-geo-yidian-body="1"]'
    detector.assert_not_awaited()


@pytest.mark.asyncio
async def test_yidian_body_resolver_invokes_detector_fallback(monkeypatch):
    page = object()
    candidate = object()
    fallback = fk.DetectedEditor(
        kind="prosemirror",
        selector='.ProseMirror[contenteditable="true"]',
        priority="framework",
        frame_scope="main",
        tag_name="div",
        locator=candidate,
        root=page,
    )
    detector = AsyncMock(return_value=fallback)
    monkeypatch.setattr(fk, "_dedicated_body_editor", AsyncMock(return_value=None))
    monkeypatch.setattr(fk, "detect_body_editor", detector)
    monkeypatch.setattr(fk, "_replace_editor_marker", AsyncMock(return_value=True))

    resolved = await fk.resolve_body_editor(
        page, _BODY, timeout=25.0, marker=_BODY_MARKER
    )

    assert resolved is not None
    assert resolved.locator is candidate
    assert resolved.selector == '[data-geo-yidian-body="1"]'
    detector.assert_awaited_once_with(page, timeout=25.0)


@pytest.mark.asyncio
async def test_yidian_body_rejects_missing_or_unsafe_editor_before_write(monkeypatch):
    execute = AsyncMock()
    monkeypatch.setattr(fk, "resolve_body_editor", AsyncMock(return_value=None))
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)

    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="正文编辑器未找到"):
            await YidianPublisher()._fill_body(object(), "body")
        assert trace.failure_substage == "yidian_editor_unresolved"
    finally:
        bk.clear_pre_submit_trace()

    execute.assert_not_awaited()




def test_yidian_body_dispatches_without_save_or_readback(monkeypatch):
    markdown = "## 小标题\n\n**重点**正文\n\n- 列表项\n\n> 引用"
    rich_html = (
        "<h2>小标题</h2><p><strong>重点</strong>正文</p>"
        "<ul><li>列表项</li></ul><blockquote>引用</blockquote>"
    )

    class FakeBody:
        async def evaluate(self, _script):
            return None

    body = FakeBody()
    captured = {}

    async def resolve_body_editor(_root, selectors, *, timeout, marker):
        assert selectors is _BODY
        assert timeout == 25.0
        assert marker == _BODY_MARKER
        return fk.DetectedEditor(
            kind="contenteditable",
            selector='[data-geo-yidian-body="1"]',
            priority="dedicated",
            frame_scope="main",
            tag_name="div",
            locator=body,
            root=_root,
        )

    async def execute(**kwargs):
        captured.update(kwargs)
        assert set(kwargs) == {"authoritative_source", "capability", "strategies"}
        assert all(not hasattr(item, "readback") for item in kwargs["strategies"])
        summary = bk.summarize_html_structure(rich_html)
        return bk.BodyWriteResult(
            strategy="official_model",
            capability="rich",
            expected_structure=summary,
            format_preserved=False,
            dispatched=True,
            text_coverage=0.0,
            draft_reloaded=False,
            reason="write_dispatched",
        )

    class Page:
        async def wait_for_load_state(self, state, **kwargs):
            assert state == "domcontentloaded"
            assert kwargs == {"timeout": 20000}

    monkeypatch.setattr(
        "app.publishers.yidian.fk.resolve_body_editor", resolve_body_editor
    )
    publisher = YidianPublisher()
    publisher._dismiss_new_function_dialog = AsyncMock()
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=rich_html))
    asyncio.run(publisher._fill_body(Page(), markdown))

    assert captured["authoritative_source"] == markdown
    assert [item.strategy for item in captured["strategies"]] == [
        "official_model",
        "insert_html",
        "dom_range",
    ]
    assert publisher._body_write_result.dispatched is True


def test_yidian_body_repair_exhaustion_has_complete_summary(monkeypatch):
    class FakeBody:
        async def evaluate(self, _script):
            return None

    async def resolve_body_editor(page, *_args, **_kwargs):
        return fk.DetectedEditor(
            kind="contenteditable",
            selector='[data-geo-yidian-body="1"]',
            priority="dedicated",
            frame_scope="main",
            tag_name="div",
            locator=FakeBody(),
            root=page,
        )

    expected = bk.summarize_html_structure("<h2>标题</h2><p><strong>正文</strong></p>")

    async def exhausted(**_kwargs):
        return bk.BodyWriteResult(
            strategy="dom_range",
            capability="rich",
            expected_structure=expected,
            actual_structure=bk.StructureSummary(text_length=2),
            reason="format_repair_exhausted",
        )

    monkeypatch.setattr(
        "app.publishers.yidian.fk.resolve_body_editor", resolve_body_editor
    )
    monkeypatch.setattr(bk, "execute_body_write_repair", exhausted)
    with pytest.raises(FormatRepairExhaustedError) as raised:
        asyncio.run(YidianPublisher()._fill_body(object(), "## 标题\n\n**正文**"))

    summary = raised.value.format_validation
    assert summary["reason"] == "format_repair_exhausted"
    assert summary["expected_structure"]["heading"] == 1
    assert summary["actual_structure"]["heading"] == 0


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("clear_state", "write_state", "want", "writes"),
    [
        ("editor_missing", "dispatched", "yidian_editor_missing", 0),
        ("unconfirmed", "dispatched", "yidian_clear_unconfirmed", 0),
        ("cleared", "unconfirmed", "yidian_write_unconfirmed", 1),
    ],
)
async def test_yidian_write_failure_categories_stop_before_final_submit(
    monkeypatch, clear_state: str, write_state: str, want: str, writes: int,
) -> None:
    page = object()
    editor = SimpleNamespace(root=page, selector="[data-geo-yidian-body='1']")
    monkeypatch.setattr(fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(
        "app.publishers.yidian.render_publish_body_html",
        AsyncMock(return_value="<p>正文</p>"),
    )
    monkeypatch.setattr("app.publishers.yidian.asyncio.sleep", AsyncMock())
    calls = {"clear": 0, "write": 0}

    async def evaluate(_root, _script, *, _func, **_kwargs):
        if "typeof window.editor.setContent" in _func:
            return "available"
        if "editor.setContent('')" in _func:
            calls["clear"] += 1
            return clear_state
        if "editor.setContent(html)" in _func:
            calls["write"] += 1
            return write_state
        raise AssertionError("a second write path must not start")

    monkeypatch.setattr(bk, "eval_script", evaluate)
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(FormatRepairExhaustedError):
            await YidianPublisher()._fill_body(page, "正文")
        assert trace.failure_substage == want
        assert calls["write"] == writes
        assert len(trace.attempts) == (1 if writes else 3)
        assert all(attempt.terminal_stage != "complete" for attempt in trace.attempts)
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
@pytest.mark.parametrize("fallback_dispatched", [False, True])
async def test_yidian_missing_model_preflight_uses_one_dom_write(
    monkeypatch, fallback_dispatched: bool,
) -> None:
    page = object()
    editor = SimpleNamespace(root=page, selector="[data-geo-yidian-body='1']")
    monkeypatch.setattr(fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(
        "app.publishers.yidian.render_publish_body_html",
        AsyncMock(return_value="<p>正文</p>"),
    )
    monkeypatch.setattr("app.publishers.yidian.asyncio.sleep", AsyncMock())
    calls = {"preflight": 0, "clear": 0, "dom_write": 0}

    async def evaluate(_root, _script, *, _func, **_kwargs):
        if "typeof window.editor.setContent" in _func:
            calls["preflight"] += 1
            return "unavailable"
        if "editor.setContent('')" in _func:
            calls["clear"] += 1
            return "cleared"
        if "document.execCommand('insertHTML'" in _func:
            calls["dom_write"] += 1
            return fallback_dispatched
        raise AssertionError("official model or second DOM write must not start")

    monkeypatch.setattr(bk, "eval_script", evaluate)
    trace = bk.start_pre_submit_trace()
    try:
        publisher = YidianPublisher()
        if fallback_dispatched:
            await publisher._fill_body(page, "正文")
            assert publisher._body_write_result.strategy == "insert_html"
            assert trace.failure_substage == ""
        else:
            with pytest.raises(FormatRepairExhaustedError):
                await publisher._fill_body(page, "正文")
            assert trace.failure_substage == "yidian_write_unconfirmed"
        assert calls == {"preflight": 1, "clear": 1, "dom_write": 1}
        assert [attempt.strategy for attempt in trace.attempts] == ["insert_html"]
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
@pytest.mark.parametrize("fallback_dispatched", [False, True])
async def test_yidian_clear_only_failure_then_backup_reflects_terminal_write(
    monkeypatch, fallback_dispatched: bool,
) -> None:
    page = object()
    editor = SimpleNamespace(root=page, selector="[data-geo-yidian-body='1']")
    monkeypatch.setattr(fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(
        "app.publishers.yidian.render_publish_body_html",
        AsyncMock(return_value="<p>正文</p>"),
    )
    monkeypatch.setattr("app.publishers.yidian.asyncio.sleep", AsyncMock())
    calls = {"clear": 0, "backup_write": 0}

    async def evaluate(_root, _script, *, _func, **_kwargs):
        if "typeof window.editor.setContent" in _func:
            return "available"
        if "editor.setContent('')" in _func:
            calls["clear"] += 1
            return "editor_missing" if calls["clear"] == 1 else "cleared"
        if "document.execCommand('insertHTML'" in _func:
            calls["backup_write"] += 1
            return fallback_dispatched
        raise AssertionError("unexpected official write or third strategy")

    monkeypatch.setattr(bk, "eval_script", evaluate)
    trace = bk.start_pre_submit_trace()
    try:
        publisher = YidianPublisher()
        if fallback_dispatched:
            await publisher._fill_body(page, "正文")
            assert publisher._body_write_result.strategy == "insert_html"
            assert trace.failure_substage == ""
        else:
            with pytest.raises(FormatRepairExhaustedError):
                await publisher._fill_body(page, "正文")
            assert trace.failure_substage == "yidian_write_unconfirmed"
        assert calls == {"clear": 2, "backup_write": 1}
        assert [attempt.strategy for attempt in trace.attempts] == [
            "official_model", "insert_html",
        ]
    finally:
        bk.clear_pre_submit_trace()


_YIDIAN_DOM_FIXTURE_MARKDOWN = """## 富文本标题

正文 **重点**。

- 列表一
- 列表二

> 引用内容

```python
print("ok")
```

![示例图](fixture-image.png)

收尾段落。
"""




class _YidianDomLocator:
    def __init__(self, page: "_YidianDomPage", selector: str) -> None:
        self.page = page
        self.selector = selector

    def nth(self, index: int):
        assert index == 0
        return self

    async def count(self) -> int:
        if self.selector == _BODY[0]:
            return 1
        if self.selector == f'[{_BODY_MARKER}="1"]':
            return int(self.page.marker_set)
        return 0

    async def is_visible(self) -> bool:
        return True

    async def evaluate(self, script: str, arg=None):
        if isinstance(arg, dict):
            return {
                "eligible": True,
                "kind": "contenteditable",
                "tag_name": "div",
            }
        if arg == _BODY_MARKER:
            self.page.marker_set = True
            self.page.marker_sets += 1
            return True
        if "disabled || el.readOnly" in script:
            return False
        if "HTMLTextAreaElement" in script and "isContentEditable" in script:
            return True
        raise AssertionError("unexpected locator evaluation")

    async def evaluate_all(self, _script: str, marker: str) -> None:
        assert marker == _BODY_MARKER
        self.page.marker_set = False


class _YidianDomPage:
    """Stateful official editor fixture that forbids draft persistence."""

    def __init__(self) -> None:
        self.frames = [self]
        self.current_html = ""
        self.marker_set = False
        self.marker_sets = 0
        self.saves = 0
        self.reloads = 0
        self.writes = 0

    def locator(self, selector: str) -> _YidianDomLocator:
        return _YidianDomLocator(self, selector)

    async def evaluate(self, script: str, arg=None):
        if "editor.setContent('')" in script:
            self.current_html = ""
            return True
        if "e.innerHTML||''" in script:
            raise AssertionError("body readback is forbidden")
        if "editor.setContent(html)" in script:
            self.current_html = arg
            self.writes += 1
            return True
        if "document.execCommand('insertHTML'" in script:
            self.current_html = arg[1]
            self.writes += 1
            return True
        if "createContextualFragment(html)" in script:
            self.current_html = arg[1]
            self.writes += 1
            return True
        raise AssertionError("unexpected page evaluation")

    async def reload(self, **_kwargs) -> None:
        raise AssertionError("draft reload is forbidden")

    async def wait_for_load_state(self, state: str, **kwargs) -> None:
        assert state == "domcontentloaded"
        assert kwargs == {"timeout": 20000}


def _wire_yidian_dom_fixture(
    monkeypatch, publisher: YidianPublisher, page: _YidianDomPage
) -> None:
    publisher._dismiss_new_function_dialog = AsyncMock()
    monkeypatch.setattr(asyncio, "sleep", AsyncMock())




@pytest.mark.asyncio
async def test_yidian_successful_write_does_not_retry_or_save(monkeypatch):
    class PartialOfficialPage(_YidianDomPage):
        async def evaluate(self, script: str, arg=None):
            if "editor.setContent(html)" in script:
                self.current_html = "<p>只写入部分正文</p>"
                self.writes += 1
                return True
            return await super().evaluate(script, arg)

    publisher = YidianPublisher()
    page = PartialOfficialPage()
    _wire_yidian_dom_fixture(monkeypatch, publisher, page)
    await publisher._fill_body(page, _YIDIAN_DOM_FIXTURE_MARKDOWN)

    result = publisher._body_write_result
    assert result.strategy == "official_model"
    assert result.dispatched is True
    assert result.format_preserved is False
    assert result.draft_reloaded is False
    assert page.writes == 1
    assert page.saves == 0
    assert page.reloads == 0




_YIDIAN_CHROMIUM_MARKDOWN = """## Chromium 富文本标题

正文包含 **重点内容** 和 [官方链接](https://example.test/guide)。

- 列表一
- 列表二

> 引用内容

```python
print("ok")
```

必须保留的收尾段落。
"""




def _yidian_chromium_fixture(*, official_model: bool, body_html: str = "") -> str:
    model = (
        """<script>
        window.editor={
          setContent(html){document.querySelector('#imedia-article').innerHTML=html;},
          fireEvent(_name){}
        };
        </script>"""
        if official_model
        else ""
    )
    return (
        "<!doctype html><html><head><meta charset='utf-8'>"
        "<style>#imedia-article{display:block;width:760px;min-height:420px}</style>"
        "</head><body><div id='imedia-article' class='edui-body-container' "
        f"contenteditable='true'>{body_html}</div>{model}</body></html>"
    )


async def _run_yidian_chromium_fixture(
    monkeypatch: pytest.MonkeyPatch,
    *,
    official_model: bool,
) -> tuple[YidianPublisher, int, int]:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page(viewport={"width": 960, "height": 720})

            class YidianFixture:
                def __init__(self) -> None:
                    self.saves = 0
                    self.reloads = 0

                @property
                def frames(self):
                    # Preserve this wrapper as the main-frame root while still
                    # exercising real Locator and JavaScript behavior.
                    return [self]

                def locator(self, selector: str):
                    return page.locator(selector)

                async def evaluate(self, script: str, arg=None):
                    return await page.evaluate(script, arg)

                async def reload(self, **_kwargs) -> None:
                    raise AssertionError("draft reload is forbidden")

                async def wait_for_load_state(self, state: str, **kwargs) -> None:
                    assert state == "domcontentloaded"
                    assert kwargs == {"timeout": 20000}

            fixture = YidianFixture()
            await page.set_content(
                _yidian_chromium_fixture(official_model=official_model)
            )
            publisher = YidianPublisher()
            monkeypatch.setattr(
                publisher, "_dismiss_new_function_dialog", AsyncMock()
            )
            await publisher._fill_body(  # noqa: SLF001
                fixture, _YIDIAN_CHROMIUM_MARKDOWN
            )
            return publisher, fixture.saves, fixture.reloads
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("official_model", [True, False])
async def test_yidian_chromium_dispatches_once_without_draft(monkeypatch, official_model):
    publisher, saves, reloads = await _run_yidian_chromium_fixture(
        monkeypatch, official_model=official_model
    )
    result = publisher._body_write_result
    assert result.strategy == ("official_model" if official_model else "insert_html")
    assert result.dispatched is True
    assert result.draft_reloaded is False
    assert saves == 0
    assert reloads == 0








def test_yidian_public_publish_dry_run_orders_write_and_preflight(
    monkeypatch,
):
    events = []

    class FakeSubmit:
        async def inner_text(self):
            events.append("preflight:read-text")
            return "发布"

        async def is_disabled(self):
            events.append("preflight:read-enabled")
            return False

        async def click(self, **_kwargs):
            raise AssertionError("dry-run 不得点击一点号最终发布控件")

    class FakePage:
        async def goto(self, url, **kwargs):
            assert url == _EDITOR
            assert kwargs == {"wait_until": "commit", "timeout": 30000}
            events.append("editor:official-route")

        async def wait_for_load_state(self, state, **kwargs):
            assert state == "domcontentloaded"
            assert kwargs == {"timeout": 15000}

    page = FakePage()
    submit = FakeSubmit()

    async def no_sleep(_delay):
        return None

    async def first_locator(_root, selectors, **_kwargs):
        if selectors is _LOGIN_CONTROLS:
            return None
        if selectors is _TITLE:
            return object()
        if selectors is _SUBMIT_CONTROLS:
            events.append("preflight:locate-submit")
            return submit
        raise AssertionError(selectors)

    async def classify_page_block(_page):
        return None

    async def dismiss_dialog(_self, _page):
        return None

    async def fill_control(_page, selectors, value, **kwargs):
        assert selectors is _TITLE
        assert value == "一点号 dry-run"
        assert kwargs == {"label": "标题"}
        events.append("write:title")

    async def fill_body(self, _page, html):
        assert "结构化正文" in html
        events.append("write:body")

    async def select_declaration(_self, _page, labels, **kwargs):
        assert labels == ("无需声明",)
        assert kwargs == {"kind": "内容声明"}
        events.append("write:declaration")

    async def forbidden_submit(*_args, **_kwargs):
        raise AssertionError("dry-run 不得进入一点号最终提交流程")

    checkpoints = []

    async def on_step(step, detail):
        checkpoints.append((step, detail))

    monkeypatch.setattr("app.publishers.yidian.asyncio.sleep", no_sleep)
    monkeypatch.setattr("app.publishers.yidian.fk.first_locator", first_locator)
    monkeypatch.setattr(
        "app.publishers.yidian.fk.classify_page_block", classify_page_block
    )
    monkeypatch.setattr("app.publishers.yidian.fk.fill_control", fill_control)
    monkeypatch.setattr(YidianPublisher, "_dismiss_new_function_dialog", dismiss_dialog)
    monkeypatch.setattr(YidianPublisher, "_fill_body", fill_body)
    monkeypatch.setattr(YidianPublisher, "_select_declaration", select_declaration)
    monkeypatch.setattr(YidianPublisher, "_submit_article_once", forbidden_submit)

    result = asyncio.run(
        YidianPublisher().publish(
            page,
            Account(id=7, platform_code="yidian"),
            Article(title="一点号 dry-run", content="## 结构化正文"),
            PublishOpts(dry_run=True),
            on_step=on_step,
        )
    )

    assert result.platform_post_id == "dry-run"
    assert events == [
        "editor:official-route",
        "write:title",
        "write:body",
        "write:declaration",
                "preflight:locate-submit",
        "preflight:read-text",
        "preflight:read-enabled",
    ]
    assert checkpoints[-1] == ("dry-run:停在最终发布前", "")
    assert all(step != "确认提交一点号审核" for step, _detail in checkpoints)




def test_yidian_main_checkpoint_failure_clicks_nothing(monkeypatch):
    class Submit:
        def __init__(self):
            self.clicks = 0

        async def inner_text(self):
            return "发布"

        async def is_disabled(self):
            return False

        async def scroll_into_view_if_needed(self, **_kwargs):
            return None

        async def click(self, **_kwargs):
            self.clicks += 1

    class Page:
        def __init__(self):
            self.submit = Submit()
            self.handlers = []

        def on(self, _event, handler):
            self.handlers.append(handler)

        def remove_listener(self, _event, handler):
            self.handlers.remove(handler)

    page = Page()

    async def first_locator(_root, selectors, **_kwargs):
        assert selectors is _SUBMIT_CONTROLS
        return page.submit

    async def failing_checkpoint(*_args):
        raise RuntimeError("database unavailable")

    monkeypatch.setattr("app.publishers.yidian.fk.first_locator", first_locator)

    with pytest.raises(PlatformDownError, match="检查点未能保存"):
        asyncio.run(
            YidianPublisher()._submit_article_once(
                page, on_step=failing_checkpoint, timeout=0.01
            )
        )

    assert page.submit.clicks == 0


def test_yidian_first_publish_click_unknown_cannot_retry(monkeypatch):
    class Submit:
        def __init__(self):
            self.clicks = 0

        async def inner_text(self):
            return "发布"

        async def is_disabled(self):
            return False

        async def scroll_into_view_if_needed(self, **_kwargs):
            return None

        async def click(self, **_kwargs):
            self.clicks += 1
            raise TimeoutError("delivery unknown")

    class Page:
        def __init__(self):
            self.submit = Submit()
            self.handlers = []

        def on(self, _event, handler):
            self.handlers.append(handler)

        def remove_listener(self, _event, handler):
            self.handlers.remove(handler)

    page = Page()
    publisher = YidianPublisher()
    checkpoints = 0

    async def first_locator(_root, selectors, **_kwargs):
        assert selectors is _SUBMIT_CONTROLS
        return page.submit

    async def checkpoint(*_args):
        nonlocal checkpoints
        checkpoints += 1

    monkeypatch.setattr("app.publishers.yidian.fk.first_locator", first_locator)

    with pytest.raises(UnknownError, match="未取得发布接口的明确成功证据"):
        asyncio.run(
            publisher._submit_article_once(page, on_step=checkpoint, timeout=0.01)
        )
    with pytest.raises(UnknownError, match="首个发布已尝试"):
        asyncio.run(
            publisher._submit_article_once(page, on_step=checkpoint, timeout=0.01)
        )

    assert checkpoints == 1
    assert page.submit.clicks == 1


def test_yidian_uncertain_first_click_keeps_current_request_listener(monkeypatch):
    class Request:
        method = "GET"
        url = "https://mp.yidianzixun.com/api/post/publish?post_id=current"

    class Response:
        status = 200
        url = Request.url

        def __init__(self, request):
            self.request = request

        async def text(self):
            return '{"code":0}'

    class Submit:
        def __init__(self, page):
            self.page = page
            self.clicks = 0

        async def inner_text(self):
            return "发布"

        async def is_disabled(self):
            return False

        async def scroll_into_view_if_needed(self, **_kwargs):
            return None

        async def click(self, **_kwargs):
            self.clicks += 1
            request = Request()
            for handler in tuple(self.page.handlers["request"]):
                handler(request)
            response = Response(request)
            asyncio.get_running_loop().call_later(
                0.02,
                lambda: [
                    handler(response)
                    for handler in tuple(self.page.handlers["response"])
                ],
            )
            raise TimeoutError("delivery unknown")

    class Page:
        def __init__(self):
            self.handlers = {"request": [], "response": []}
            self.submit = Submit(self)

        def on(self, event, handler):
            self.handlers[event].append(handler)

        def remove_listener(self, event, handler):
            self.handlers[event].remove(handler)

    page = Page()
    steps = []

    async def first_locator(_root, selectors, **_kwargs):
        assert selectors is _SUBMIT_CONTROLS
        return page.submit

    async def on_step(step, _state):
        steps.append(step)

    async def page_block(_page):
        raise RuntimeError("page navigated")

    monkeypatch.setattr("app.publishers.yidian.fk.first_locator", first_locator)
    monkeypatch.setattr("app.publishers.yidian.fk.classify_page_block", page_block)

    result = asyncio.run(
        YidianPublisher()._submit_article_once(page, on_step=on_step, timeout=0.05)
    )
    assert result.submission_receipt == "publish_api_accepted"
    assert page.submit.clicks == 1
    assert steps == ["进入一点号最终发布流程"]
    assert page.handlers == {"request": [], "response": []}


def test_yidian_uncertain_confirmation_keeps_current_request_listener(monkeypatch):
    class Request:
        method = "GET"
        url = "https://mp.yidianzixun.com/api/post/publish?post_id=current"

    class Response:
        status = 200
        url = Request.url

        def __init__(self, request):
            self.request = request

        async def text(self):
            return '{"code":0}'

    class Text:
        def __init__(self, value):
            self.value = value

        async def inner_text(self):
            return self.value

    class Confirm:
        def __init__(self, page):
            self.page = page
            self.first = self
            self.clicks = 0

        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def inner_text(self):
            return "确定"

        async def is_disabled(self):
            return False

        async def click(self, **_kwargs):
            self.clicks += 1
            request = Request()
            for handler in tuple(self.page.handlers["request"]):
                handler(request)
            response = Response(request)
            asyncio.get_running_loop().call_later(
                0.02,
                lambda: [
                    handler(response)
                    for handler in tuple(self.page.handlers["response"])
                ],
            )
            raise TimeoutError("delivery unknown")

    class Dialog:
        def __init__(self, confirm):
            self.confirm = confirm

        def locator(self, selector):
            if selector == ":scope > .body > .title":
                return Text(_CONFIRM_TITLE)
            if selector == ":scope > .body > .text":
                return Text(_CONFIRM_TEXT)
            if selector == _CONFIRM_BUTTON[0]:
                return self.confirm
            raise AssertionError(selector)

    class Submit:
        def __init__(self):
            self.clicks = 0

        async def inner_text(self):
            return "发布"

        async def is_disabled(self):
            return False

        async def scroll_into_view_if_needed(self, **_kwargs):
            return None

        async def click(self, **_kwargs):
            self.clicks += 1

    class Page:
        def __init__(self):
            self.handlers = {"request": [], "response": []}
            self.submit = Submit()
            self.confirm = Confirm(self)
            self.dialog = Dialog(self.confirm)

        def on(self, event, handler):
            self.handlers[event].append(handler)

        def remove_listener(self, event, handler):
            self.handlers[event].remove(handler)

    page = Page()
    steps = []

    async def first_locator(_root, selectors, **_kwargs):
        if selectors is _SUBMIT_CONTROLS:
            return page.submit
        if selectors is _CONFIRM_DIALOG:
            return page.dialog
        raise AssertionError(selectors)

    async def on_step(step, _state):
        steps.append(step)

    async def page_block(_page):
        raise RuntimeError("page navigated")

    monkeypatch.setattr("app.publishers.yidian.fk.first_locator", first_locator)
    monkeypatch.setattr("app.publishers.yidian.fk.classify_page_block", page_block)

    result = asyncio.run(
        YidianPublisher()._submit_article_once(page, on_step=on_step, timeout=0.05)
    )
    assert result.submission_receipt == "publish_api_accepted"
    assert page.submit.clicks == page.confirm.clicks == 1
    assert steps == ["进入一点号最终发布流程", "确认提交一点号审核"]
    assert page.handlers == {"request": [], "response": []}


def test_yidian_post_checkpoint_timeout_is_unknown(monkeypatch):
    class FakeSubmit:
        def __init__(self, page):
            self.page = page

        async def inner_text(self):
            return "发布"

        async def is_disabled(self):
            return False

        async def scroll_into_view_if_needed(self, **_kwargs):
            return None

        async def click(self, **_kwargs):
            self.page.dialog_visible = True

    class FakeText:
        def __init__(self, text):
            self.text = text

        async def inner_text(self):
            return self.text

    class FakeConfirm:
        def __init__(self):
            self.first = self

        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def inner_text(self):
            return "确定"

        async def is_disabled(self):
            return False

        async def click(self, **_kwargs):
            return None

    class FakeDialog:
        def __init__(self, confirm):
            self.confirm = confirm

        def locator(self, selector):
            if selector == ":scope > .body > .title":
                return FakeText(_CONFIRM_TITLE)
            if selector == ":scope > .body > .text":
                return FakeText(_CONFIRM_TEXT)
            if selector == _CONFIRM_BUTTON[0]:
                return self.confirm
            raise AssertionError(selector)

    class FakePage:
        def __init__(self):
            self.handlers = []
            self.dialog_visible = False
            self.confirm = FakeConfirm()
            self.submit = FakeSubmit(self)
            self.dialog = FakeDialog(self.confirm)

        def on(self, _event, handler):
            self.handlers.append(handler)

        def remove_listener(self, _event, handler):
            self.handlers.remove(handler)

    page = FakePage()

    async def first_locator(root, selectors, **_kwargs):
        if selectors is _SUBMIT_CONTROLS:
            return root.submit
        if selectors is _CONFIRM_DIALOG:
            return root.dialog if root.dialog_visible else None
        raise AssertionError(selectors)

    async def valid_format(_self, _page):
        return None

    async def classify_page_block(_page):
        return None

    async def on_step(*_args):
        return None

    monkeypatch.setattr("app.publishers.yidian.fk.first_locator", first_locator)
    monkeypatch.setattr("app.publishers.yidian.fk.classify_page_block", classify_page_block)
    with pytest.raises(UnknownError, match="最终提交后"):
        asyncio.run(
            YidianPublisher()._submit_article_once(
                page, on_step=on_step, timeout=0.01
            )
        )


def test_yidian_missing_channel_control_is_new_editor_noop(monkeypatch):
    async def no_control(*_args, **_kwargs):
        return None

    monkeypatch.setattr("app.publishers.yidian.fk.first_locator", no_control)
    assert asyncio.run(YidianPublisher()._choose_channel(object(), "家居")) is False


def test_yidian_late_new_function_overlay_is_closed_without_force(monkeypatch):
    class FakeButton:
        def __init__(self, page):
            self.page = page
            self.clicked = False
            self.first = self

        def filter(self, *, has_text):
            assert has_text.fullmatch("我知道了")
            return self

        async def count(self):
            return 1 if self.page.button_visible else 0

        async def is_visible(self):
            return self.page.button_visible

        async def click(self, **kwargs):
            assert "force" not in kwargs
            self.clicked = True
            self.page.button_visible = False
            self.page.intercepts = False

    class FakeClose:
        def __init__(self):
            self.first = self

        async def count(self):
            return 0

        async def is_visible(self):
            return False

    class FakePage:
        def __init__(self):
            self.button_visible = True
            self.intercepts = True
            self.button = FakeButton(self)
            self.close = FakeClose()

        def locator(self, selector):
            if selector == _NEW_FUNCTION_ACK:
                return self.button
            if selector == _NEW_FUNCTION_CLOSE:
                return self.close
            raise AssertionError(selector)

        async def evaluate(self, _script):
            return self.intercepts

    page = FakePage()
    asyncio.run(YidianPublisher()._dismiss_new_function_dialog(page))

    assert page.button.clicked
    assert not page.intercepts




def test_yidian_body_images_use_modal_input_then_insert(monkeypatch):
    class FakeTrigger:
        clicked = False

        async def scroll_into_view_if_needed(self, **_kwargs):
            return None

        async def click(self, **_kwargs):
            self.clicked = True

    class FakeModal:
        async def wait_for(self, **_kwargs):
            return None

    class FakeInput:
        def __init__(self):
            self.paths = []

        async def evaluate(self, _script):
            return False

        async def set_input_files(self, paths):
            self.paths = list(paths)

    class FakeInsert:
        def __init__(self, control):
            self.control = control
            self.clicked = False

        async def get_attribute(self, name):
            if name == "class":
                return "mp-btn mp-btn-primary mp-btn-imageupload"
            if name == "disabled":
                return None
            raise AssertionError(name)

        async def is_disabled(self):
            return False

        async def click(self, **_kwargs):
            self.clicked = True

    class FakePage:
        def expect_file_chooser(self, **_kwargs):
            raise AssertionError("专属 input 存在时不应等待第一层 file chooser")

    page = FakePage()
    stale_root = object()
    remounted_iframe = object()
    selector = f'[{_BODY_MARKER}="1"]'

    def detected(root, *, scope, priority):
        return fk.DetectedEditor(
            kind="contenteditable",
            selector=selector,
            priority=priority,
            frame_scope=scope,
            tag_name="div",
            locator=object(),
            root=root,
        )

    resolver = AsyncMock(
        side_effect=(
            detected(stale_root, scope="main", priority="dedicated"),
            detected(remounted_iframe, scope="iframe", priority="framework"),
        )
    )
    trigger = FakeTrigger()
    modal = FakeModal()
    control = FakeInput()
    insert = FakeInsert(control)

    async def first_locator(_page, selectors, **_kwargs):
        assert _page is page
        if selectors is _BODY_IMAGE_TRIGGER:
            return trigger
        if selectors is _BODY_IMAGE_MODAL:
            return modal
        if selectors is _BODY_IMAGE_FALLBACK_INPUTS:
            return control
        if selectors is _BODY_IMAGE_INSERT:
            return insert
        raise AssertionError("不应查询宽泛或视频上传 input")

    reads = []

    async def eval_script(root, _script, *, default, _arg, _func):
        reads.append((root, _arg, _func))
        if root is stale_root:
            assert _arg == selector
            assert "body.focus()" in _func
            return {"count": 0}
        assert root is remounted_iframe
        assert _arg == {"selector": selector, "before": 0, "expected": 2}
        return {"count": 2, "ready": True}

    monkeypatch.setattr("app.publishers.yidian.fk.first_locator", first_locator)
    monkeypatch.setattr("app.publishers.yidian.fk.resolve_body_editor", resolver)
    monkeypatch.setattr("app.publishers.yidian.bk.eval_script", eval_script)
    asyncio.run(
        YidianPublisher()._upload_body_images(
            page, ["/tmp/cover.jpg", "/tmp/body.jpg"]
        )
    )

    assert trigger.clicked
    assert insert.clicked
    assert control.paths == ["/tmp/cover.jpg", "/tmp/body.jpg"]
    assert [root for root, _arg, _func in reads] == [stale_root, remounted_iframe]
    assert resolver.await_args_list == [
        ((page, _BODY), {"timeout": 5.0, "marker": _BODY_MARKER}),
        ((page, _BODY), {"timeout": 5.0, "marker": _BODY_MARKER}),
    ]


def test_yidian_sets_first_remote_body_candidate_as_single_cover(monkeypatch):
    class FakeMode:
        first = None

        def __init__(self):
            self.first = self

        def locator(self, selector):
            assert selector == ".item"
            return self

        def filter(self, *, has_text):
            assert has_text.fullmatch("单图")
            return self

        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def get_attribute(self, name):
            assert name == "class"
            return "item checked"

    class FakeTarget:
        def __init__(self):
            self.ready = False

        async def evaluate(self, _script):
            return self.ready

    class FakeSetCover:
        def __init__(self, target):
            self.target = target
            self.first = self

        def filter(self, *, has_text):
            assert has_text.fullmatch("设为封面图")
            return self

        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def click(self, **_kwargs):
            self.target.ready = True

    class FakeCandidate:
        def __init__(self, target):
            self.set_cover = FakeSetCover(target)

        async def evaluate(self, _script):
            return 'url("https://i1.go2yd.com/image.php?url=test")'

        async def hover(self, **_kwargs):
            return None

        def locator(self, selector):
            assert selector == ".setting-btn"
            return self.set_cover

    class FakeCrop:
        def __init__(self, target):
            self.target = target
            self.first = self

        async def evaluate(self, script):
            assert "button.click()" in script
            self.target.ready = True
            return {"clicked": True, "reason": ""}

    class FakePage:
        def __init__(self, target):
            self.mode = FakeMode()
            self.crop = FakeCrop(target)

        def locator(self, selector):
            if selector == ".article-cover-container .cover-type .radio-container":
                return self.mode
            if selector == ".article-cover-container .mp-crop-container.large":
                return self.crop
            if selector == _COVER_CANDIDATE[0]:
                return object()
            raise AssertionError(selector)

    target = FakeTarget()
    candidate = FakeCandidate(target)

    async def no_dialog(_publisher, _page):
        return None

    async def first_locator(_page, selectors, **_kwargs):
        if selectors is _COVER_UPLOAD_INPUT:
            return None
        if selectors is _COVER_TARGET:
            return target
        if selectors is _COVER_CANDIDATE:
            return candidate
        raise AssertionError(selectors)

    monkeypatch.setattr("app.publishers.yidian.fk.first_locator", first_locator)
    monkeypatch.setattr(YidianPublisher, "_dismiss_new_function_dialog", no_dialog)
    asyncio.run(
        YidianPublisher()._ensure_single_cover(FakePage(target), "/tmp/cover.jpg")
    )

    assert target.ready


def test_yidian_crop_click_is_strictly_scoped_and_waits_for_target():
    class FakeTarget:
        def __init__(self):
            self.ready = False

        async def evaluate(self, _script):
            return self.ready

    class FakeCrop:
        def __init__(self, target):
            self.target = target
            self.clicked = False

        async def evaluate(self, script):
            assert "querySelectorAll('button')" in script
            assert "=== '裁切'" in script
            assert "button.click()" in script
            self.clicked = True
            self.target.ready = True
            return {"clicked": True, "reason": ""}

    target = FakeTarget()
    crop = FakeCrop(target)

    asyncio.run(YidianPublisher()._finish_cover_crop(crop, target))

    assert crop.clicked
    assert target.ready


def test_yidian_crop_rerender_with_ready_target_is_success_without_retry():
    class FakeTarget:
        def __init__(self):
            self.ready = False

        async def evaluate(self, _script):
            return self.ready

    class FakeCrop:
        def __init__(self, target):
            self.target = target
            self.calls = 0

        async def evaluate(self, script):
            assert "button.click()" in script
            self.calls += 1
            self.target.ready = True
            raise RuntimeError("crop DOM was replaced after click")

    target = FakeTarget()
    crop = FakeCrop(target)

    asyncio.run(YidianPublisher()._finish_cover_crop(crop, target))

    assert target.ready
    assert crop.calls == 1


def test_yidian_prefers_dedicated_cover_input_over_body_candidate(monkeypatch):
    class FakeMode:
        def __init__(self):
            self.first = self

        def locator(self, selector):
            assert selector == ".item"
            return self

        def filter(self, *, has_text):
            assert has_text.fullmatch("单图")
            return self

        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def get_attribute(self, _name):
            return "item checked"

    class FakeTarget:
        def __init__(self):
            self.ready = False

        async def evaluate(self, _script):
            return self.ready

    class FakeCrop:
        def __init__(self, target):
            self.target = target
            self.armed = False
            self.clicked = False
            self.first = self

        async def evaluate(self, script):
            assert "button.click()" in script
            if not self.armed:
                return {"clicked": False, "reason": "裁切器不可见"}
            self.clicked = True
            self.target.ready = True
            return {"clicked": True, "reason": ""}

    class FakeSetCover:
        def __init__(self, crop):
            self.crop = crop
            self.first = self

        def filter(self, *, has_text):
            assert has_text.fullmatch("设为封面图")
            return self

        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def click(self, **_kwargs):
            self.crop.armed = True

    class FakeCandidate:
        def __init__(self, crop, url):
            self.url = url
            self.set_cover = FakeSetCover(crop)

        async def is_visible(self):
            return True

        async def evaluate(self, _script):
            return f'url("{self.url}")'

        async def hover(self, **_kwargs):
            return None

        def locator(self, selector):
            assert selector == ".setting-btn"
            return self.set_cover

    class FakeCandidates:
        def __init__(self, crop):
            self.crop = crop
            self.items = [FakeCandidate(crop, "https://platform/body.jpg")]

        async def count(self):
            return len(self.items)

        def nth(self, index):
            return self.items[index]

        def add_uploaded(self):
            self.items.append(FakeCandidate(self.crop, "https://platform/cover.jpg"))

    class FakeCoverInput:
        def __init__(self, candidates):
            self.candidates = candidates
            self.path = ""

        async def evaluate(self, _script):
            return True

        async def set_input_files(self, path):
            self.path = path
            self.candidates.add_uploaded()

    class FakePage:
        def __init__(self, crop, candidates):
            self.mode = FakeMode()
            self.crop = crop
            self.candidates = candidates

        def locator(self, selector):
            if selector == ".article-cover-container .cover-type .radio-container":
                return self.mode
            if selector == ".article-cover-container .mp-crop-container.large":
                return self.crop
            if selector == _COVER_CANDIDATE[0]:
                return self.candidates
            raise AssertionError(selector)

    target = FakeTarget()
    crop = FakeCrop(target)
    candidates = FakeCandidates(crop)
    cover_input = FakeCoverInput(candidates)

    async def no_dialog(_publisher, _page):
        return None

    async def first_locator(_page, selectors, **_kwargs):
        if selectors is _COVER_TARGET:
            return target
        if selectors is _COVER_UPLOAD_INPUT:
            return cover_input
        if selectors is _COVER_CANDIDATE:
            raise AssertionError("专属封面 input 存在时不得走正文候选回退")
        raise AssertionError(selectors)

    monkeypatch.setattr(YidianPublisher, "_dismiss_new_function_dialog", no_dialog)
    monkeypatch.setattr("app.publishers.yidian.fk.first_locator", first_locator)
    asyncio.run(
        YidianPublisher()._ensure_single_cover(
            FakePage(crop, candidates), "/tmp/cover.jpg"
        )
    )

    assert cover_input.path == "/tmp/cover.jpg"
    assert len(candidates.items) == 2
    assert crop.armed and crop.clicked
    assert target.ready


def test_yidian_declaration_is_scoped_to_content_statement(monkeypatch):
    class FakeText:
        def __init__(self, direct_text, tooltip=""):
            self.direct_text = direct_text
            self.tooltip = tooltip
            self.first = self

        async def count(self):
            return 1

        async def evaluate(self, script):
            assert "childNodes" in script
            assert "Node.TEXT_NODE" in script
            return self.direct_text

    class FakeIcon:
        def __init__(self, item):
            self.item = item
            self.first = self

        async def count(self):
            return 1

        async def is_visible(self):
            return True

        async def click(self):
            self.item.checked = True

    class FakeItem:
        def __init__(self, text, tooltip=""):
            self.text = FakeText(text, tooltip)
            self.checked = False
            self.icon = FakeIcon(self)

        async def is_visible(self):
            return True

        async def get_attribute(self, name):
            assert name == "class"
            return "item checked" if self.checked else "item"

        def locator(self, selector):
            if selector == ":scope > span > .text":
                return self.text
            if selector == ":scope > span > i.icon":
                return self.icon
            raise AssertionError(selector)

    class FakeItems:
        def __init__(self, items):
            self.items = items

        async def count(self):
            return len(self.items)

        def nth(self, index):
            return self.items[index]

    class FakeCheckedItems:
        def __init__(self, items):
            self.items = items

        async def count(self):
            return sum(1 for item in self.items if item.checked)

    class FakeScope:
        def __init__(self, items):
            self.items = items
            self.first = self

        async def count(self):
            return 1

        async def is_visible(self):
            return True

        def locator(self, selector):
            if selector == ".item":
                return FakeItems(self.items)
            if selector == ".item.checked":
                return FakeCheckedItems(self.items)
            raise AssertionError(selector)

    class FakePage:
        def __init__(self, scope):
            self.scope = scope
            self.seen = []

        def locator(self, selector):
            self.seen.append(selector)
            return self.scope

    decoy = FakeItem("无需声明")
    item = FakeItem(
        "内容由AI生成",
        tooltip="使用技术生成的文字、图片、视频，请勾选“AI生成”",
    )
    page = FakePage(FakeScope([decoy, item]))

    async def immediate_sleep(_seconds):
        return None

    monkeypatch.setattr("app.publishers.yidian.asyncio.sleep", immediate_sleep)
    asyncio.run(
        YidianPublisher()._select_declaration(
            page, ("内容由AI生成",), kind="AI 生成声明"
        )
    )

    assert item.checked
    assert not decoy.checked
    assert page.seen == [
        ".content-statement-container .content-statement-content .radio-container"
    ]


def test_yidian_editor_login_form_is_classified_as_login_required(monkeypatch):
    class FakePage:
        def __init__(self):
            self.visited = ""

        async def goto(self, url, **_kwargs):
            self.visited = url

        async def wait_for_load_state(self, *_args, **_kwargs):
            return None

    async def immediate_sleep(_seconds):
        return None

    async def login_control(*_args, **_kwargs):
        return object()

    monkeypatch.setattr("app.publishers.yidian.asyncio.sleep", immediate_sleep)
    monkeypatch.setattr("app.publishers.yidian.fk.first_locator", login_control)
    page = FakePage()

    with pytest.raises(LoginRequiredError, match="登录态已失效"):
        asyncio.run(
            YidianPublisher().open_editor(
                page,
                Account(id=1, platform_code="yidian"),
                Article(title="符合长度的一点号测试标题"),
            )
        )
    assert page.visited == _EDITOR


def test_yidian_homepage_falls_back_to_visible_article_editor_link(monkeypatch):
    class FakeEntry:
        def __init__(self):
            self.clicked = False

        async def scroll_into_view_if_needed(self, **_kwargs):
            return None

        async def click(self, **_kwargs):
            self.clicked = True

    class FakePage:
        async def goto(self, *_args, **_kwargs):
            return None

        async def wait_for_load_state(self, *_args, **_kwargs):
            return None

    entry = FakeEntry()
    title = object()

    async def immediate_sleep(_seconds):
        return None

    async def first_locator(_page, selectors, **_kwargs):
        if selectors is _EDITOR_LINKS:
            return entry
        if selectors is _TITLE and entry.clicked:
            return title
        return None

    async def classify_page_block(_page):
        return None

    async def no_dialog(_publisher, _page):
        return None

    monkeypatch.setattr("app.publishers.yidian.asyncio.sleep", immediate_sleep)
    monkeypatch.setattr("app.publishers.yidian.fk.first_locator", first_locator)
    monkeypatch.setattr("app.publishers.yidian.fk.classify_page_block", classify_page_block)
    monkeypatch.setattr(YidianPublisher, "_dismiss_new_function_dialog", no_dialog)

    asyncio.run(
        YidianPublisher().open_editor(
            FakePage(),
            Account(id=1, platform_code="yidian"),
            Article(title="符合长度的一点号测试标题"),
        )
    )
    assert entry.clicked


def test_yidian_account_name_uses_platform_specific_selector(monkeypatch):
    from app.prober import common

    seen = []

    async def eval_str(_page, script):
        seen.append(script)
        if ".topbar .user-name,.user-name" in script:
            return "一点号测试昵称"
        return ""

    monkeypatch.setattr(common, "eval_str", eval_str)
    result = asyncio.run(common.extract_account_name_generic(object(), platform_code="yidian"))

    assert result == "一点号测试昵称"
    assert seen == [common._SELFMEDIA_NAME_JS["yidian"]]


def test_yidian_cover_falls_back_to_body_upload_and_total_is_limited(tmp_path):
    cover = tmp_path / "cover.jpg"
    cover.write_bytes(b"cover")
    inline = {}
    for index in range(85):
        path = tmp_path / f"body-{index}.jpg"
        path.write_bytes(b"image")
        inline[str(index)] = str(path)
    article = Article(
        title="符合长度的一点号测试标题",
        cover_local_path=str(cover),
        inline_images=inline,
    )

    fallback = image_upload_paths(article, cover_uploaded=False)
    assert fallback[0] == str(cover)
    assert len(fallback) == 80
    assert str(cover) not in image_upload_paths(article, cover_uploaded=True)


pytestmark = pytest.mark.usefixtures("legacy_portal_body_renderer")
