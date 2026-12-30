from __future__ import annotations

import re
from unittest.mock import AsyncMock

import pytest

from app.errors import FormatRepairExhaustedError, PlatformDownError, UnknownError
from app.publishers import browserkit as bk
from app.publishers import smzdm
from app.publishers.smzdm import SmzdmPublisher
from app.schemas import Account, Article, PublishOpts


_DRAFT_RELOAD_MARKDOWN = """## 保存后的结构标题

这是用于验证什么值得买草稿重载 DOM 回读的完整正文内容。

- 列表一
- 列表二

> 引用内容

```python
answer = 42
```

![结构图片](https://fixture.invalid/structure.png)

不可丢失的尾段内容。
"""


def test_submit_receipt_requires_explicit_business_success_code() -> None:
    assert smzdm._submit_ok('{"error_code":0,"data":{"article_id":"42"}}')  # noqa: SLF001
    assert not smzdm._submit_ok('{"data":{"article_id":"42"}}')  # noqa: SLF001
    assert not smzdm._submit_ok('{"error_code":1001}')  # noqa: SLF001
    assert smzdm._submit_outcome(200, '{"error_code":0}') is True  # noqa: SLF001
    assert smzdm._submit_outcome(200, '{"error_code":1001}') is False  # noqa: SLF001
    assert smzdm._submit_outcome(200, '{"error_code":0,"success":false}') is None  # noqa: SLF001
    assert smzdm._submit_outcome(200, '{"data":{"article_id":"42"}}') is None  # noqa: SLF001
    assert smzdm._submit_outcome(200, "") is None  # noqa: SLF001
    assert smzdm._submit_outcome(503, '{"error_code":1001}') is None  # noqa: SLF001
    assert smzdm._submit_outcome(400, '{"error_code":1001}') is None  # noqa: SLF001


@pytest.mark.parametrize(
    ("method", "url", "accepted"),
    [
        ("POST", "https://post.smzdm.com/api/editor/article/submit", True),
        ("GET", "https://post.smzdm.com/api/editor/article/submit", False),
        ("POST", "https://post.smzdm.com/api/editor/article/submit-old", False),
        ("POST", "https://example.com/api/editor/article/submit", False),
    ],
)
def test_final_submit_request_requires_exact_post(method, url, accepted) -> None:
    request = type("Request", (), {"method": method, "url": url})()
    assert smzdm._is_final_submit_request(request) is accepted  # noqa: SLF001


def _degrade_persisted_html(html: str, loss: str) -> str:
    """Keep the saved text while flattening one persisted semantic structure."""
    replacements = {
        "heading": ((r"<h2\b[^>]*>", "<p>"), (r"</h2>", "</p>")),
        "list": (
            (r"<ul\b[^>]*>", "<div>"),
            (r"</ul>", "</div>"),
            (r"<li\b[^>]*>", "<span>"),
            (r"</li>", "</span>"),
        ),
        "blockquote": (
            (r"<blockquote\b[^>]*>", "<div>"),
            (r"</blockquote>", "</div>"),
        ),
        "code": (
            (r"<pre\b[^>]*>", "<div>"),
            (r"</pre>", "</div>"),
            (r"<code\b[^>]*>", "<span>"),
            (r"</code>", "</span>"),
        ),
        "image": ((r"<img\b[^>]*>", ""),),
        "partial": ((r"<p\b[^>]*>不可丢失的尾段内容。</p>", ""),),
    }
    for pattern, replacement in replacements.get(loss, ()):
        html = re.sub(pattern, replacement, html, flags=re.IGNORECASE)
    return html


def _editor(root: object, *, priority: str = "dedicated") -> smzdm.fk.DetectedEditor:
    return smzdm.fk.DetectedEditor(
        kind="prosemirror",
        selector=smzdm._BODY_MARKED_SELECTOR,  # noqa: SLF001
        priority=priority,
        frame_scope="main",
        tag_name="div",
        locator=object(),
        root=root,
    )


def _result(*, preserved: bool, actual: bk.StructureSummary) -> bk.BodyWriteResult:
    expected = bk.StructureSummary(
        text_length=10,
        heading=1,
        bold=1,
        list_item=1,
        blockquote=1,
        table=1,
    )
    return bk.BodyWriteResult(
        mode="synthetic_html_paste",
        capability="rich",
        expected_structure=expected,
        actual_structure=actual,
        format_preserved=preserved,
        dispatched=True,
        reason="" if preserved else "format_structure_mismatch",
    )


@pytest.mark.asyncio
async def test_body_resolver_prefers_smzdm_dedicated_editor(monkeypatch) -> None:
    page = object()
    candidate = object()

    async def dedicated_body_editor(root, selectors, **kwargs):
        assert root is page
        assert selectors is smzdm._BODY_SELECTORS  # noqa: SLF001
        assert kwargs == {"timeout": 25.0}
        return candidate, page, 0, {
            "eligible": True,
            "kind": "prosemirror",
            "tag_name": "div",
        }

    detector = AsyncMock(side_effect=AssertionError("fallback must not run"))
    monkeypatch.setattr(smzdm.fk, "_dedicated_body_editor", dedicated_body_editor)
    monkeypatch.setattr(
        smzdm.fk, "_replace_editor_marker", AsyncMock(return_value=True)
    )
    monkeypatch.setattr(smzdm.fk, "detect_body_editor", detector)

    resolved = await smzdm.fk.resolve_body_editor(
        page,
        smzdm._BODY_SELECTORS,  # noqa: SLF001
        timeout=25.0,
        marker=smzdm._BODY_MARKER,  # noqa: SLF001
    )

    assert resolved is not None
    assert resolved.locator is candidate
    assert resolved.priority == "dedicated"
    assert resolved.selector == smzdm._BODY_MARKED_SELECTOR  # noqa: SLF001
    detector.assert_not_awaited()


@pytest.mark.asyncio
async def test_body_resolver_uses_safe_detector_fallback(monkeypatch) -> None:
    page = object()
    candidate = object()
    fallback = smzdm.fk.DetectedEditor(
        kind="prosemirror",
        selector='.ProseMirror[contenteditable="true"]',
        priority="framework",
        frame_scope="main",
        tag_name="div",
        locator=candidate,
        root=page,
    )
    detector = AsyncMock(return_value=fallback)
    monkeypatch.setattr(
        smzdm.fk, "_dedicated_body_editor", AsyncMock(return_value=None)
    )
    monkeypatch.setattr(smzdm.fk, "detect_body_editor", detector)
    monkeypatch.setattr(
        smzdm.fk, "_replace_editor_marker", AsyncMock(return_value=True)
    )

    resolved = await smzdm.fk.resolve_body_editor(
        page,
        smzdm._BODY_SELECTORS,  # noqa: SLF001
        timeout=25.0,
        marker=smzdm._BODY_MARKER,  # noqa: SLF001
    )

    assert resolved is not None
    assert resolved.locator is candidate
    assert resolved.priority == "framework"
    assert resolved.selector == smzdm._BODY_MARKED_SELECTOR  # noqa: SLF001
    detector.assert_awaited_once_with(page, timeout=25.0)


@pytest.mark.asyncio
async def test_fill_body_rejects_unsafe_or_missing_editor_before_write(
    monkeypatch,
) -> None:
    execute = AsyncMock()
    monkeypatch.setattr(
        smzdm.fk, "resolve_body_editor", AsyncMock(return_value=None)
    )
    monkeypatch.setattr(smzdm.bk, "execute_body_write_repair", execute)

    with pytest.raises(PlatformDownError, match="正文编辑区.*未找到"):
        await SmzdmPublisher()._fill_body(  # noqa: SLF001
            object(), Article(title="文章", content="正文")
        )

    execute.assert_not_awaited()


@pytest.mark.asyncio
async def test_smzdm_images_upload_once_and_clear_only_inside_strategy(monkeypatch) -> None:
    publisher = SmzdmPublisher()
    editor = smzdm.fk.DetectedEditor(
        kind="prosemirror", selector=".ProseMirror", priority="dedicated",
        frame_scope="main", tag_name="div", locator=object(), root=object(),
    )
    upload = AsyncMock(return_value="https://res.smzdm.com/image.jpg")
    clear = AsyncMock(return_value=True)
    monkeypatch.setattr(smzdm.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(publisher, "_upload_inline", upload)
    monkeypatch.setattr(publisher, "_clear_body", clear)

    async def execute(**kwargs):
        assert upload.await_count == 1
        clear.assert_not_awaited()
        rendered = [path.render(kwargs["authoritative_source"]) for path in kwargs["strategies"]]
        assert len(set(rendered)) == 1
        assert "https://res.smzdm.com/image.jpg" in rendered[0]
        assert upload.await_count == 1
        await kwargs["strategies"][0].clear()
        clear.assert_awaited_once_with(editor)
        return bk.BodyWriteResult(
            strategy="clipboard_html", capability="rich", dispatched=True,
            reason="write_dispatched",
        )

    monkeypatch.setattr(smzdm.bk, "execute_body_write_repair", execute)
    await publisher._fill_body(
        object(),
        Article(
            title="图片安全测试", content="正文\n\n![图](https://origin.example/image.jpg)",
            inline_images={"https://origin.example/image.jpg": "/tmp/image.jpg"},
        ),
    )
    upload.assert_awaited_once_with(editor, "/tmp/image.jpg")


@pytest.mark.asyncio
async def test_smzdm_clear_failure_stops_without_second_write_or_upload(monkeypatch) -> None:
    publisher = SmzdmPublisher()
    editor = smzdm.fk.DetectedEditor(
        kind="prosemirror", selector=".ProseMirror", priority="dedicated",
        frame_scope="main", tag_name="div", locator=object(), root=object(),
    )
    upload = AsyncMock(return_value="https://res.smzdm.com/image.jpg")
    clear = AsyncMock(side_effect=[False, True])
    insert = AsyncMock(return_value=True)
    monkeypatch.setattr(smzdm.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(publisher, "_upload_inline", upload)
    monkeypatch.setattr(publisher, "_clear_body", clear)
    monkeypatch.setattr(smzdm.bk, "eval_script", insert)

    with pytest.raises(FormatRepairExhaustedError):
        await publisher._fill_body(
            object(),
            Article(
                title="图片安全测试", content="正文\n\n![图](https://origin.example/image.jpg)",
                inline_images={"https://origin.example/image.jpg": "/tmp/image.jpg"},
            ),
        )

    assert clear.await_count == 1
    upload.assert_awaited_once_with(editor, "/tmp/image.jpg")
    insert.assert_not_awaited()
    assert getattr(publisher, "_body_write_result", None) is None


@pytest.mark.asyncio
@pytest.mark.parametrize("mapped", (False, True))
async def test_smzdm_missing_or_failed_image_never_reaches_body_write(
    monkeypatch, mapped: bool
) -> None:
    publisher = SmzdmPublisher()
    editor = smzdm.fk.DetectedEditor(
        kind="prosemirror", selector=".ProseMirror", priority="dedicated",
        frame_scope="main", tag_name="div", locator=object(), root=object(),
    )
    upload = AsyncMock(return_value="")
    clear = AsyncMock(return_value=True)
    execute = AsyncMock(side_effect=AssertionError("body write must not start"))
    monkeypatch.setattr(smzdm.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(publisher, "_upload_inline", upload)
    monkeypatch.setattr(publisher, "_clear_body", clear)
    monkeypatch.setattr(smzdm.bk, "execute_body_write_repair", execute)
    article = Article(
        title="图片安全测试", content="正文\n\n![图](https://origin.example/image.jpg)",
        inline_images={"https://origin.example/image.jpg": "/tmp/image.jpg"} if mapped else {},
    )

    with pytest.raises(UnknownError if mapped else PlatformDownError):
        await publisher._fill_body(object(), article)

    assert upload.await_count == int(mapped)
    clear.assert_not_awaited()
    execute.assert_not_awaited()


@pytest.mark.asyncio
async def test_smzdm_validates_all_image_mappings_before_first_upload(monkeypatch) -> None:
    publisher = SmzdmPublisher()
    upload = AsyncMock(side_effect=AssertionError("no image upload may begin"))
    monkeypatch.setattr(publisher, "_upload_inline", upload)
    html = '<p>正文</p><img src="https://origin.example/a.jpg"><img src="https://origin.example/b.jpg">'

    with pytest.raises(PlatformDownError, match="缺少本地文件映射"):
        await publisher._upload_and_rewrite_images(
            object(), html, {"https://origin.example/a.jpg": "/tmp/a.jpg"}
        )

    upload.assert_not_awaited()


@pytest.mark.asyncio
async def test_confirmation_checkpoint_precedes_single_click(monkeypatch) -> None:
    publisher = SmzdmPublisher()
    events: list[tuple[str, str] | str] = []

    async def on_step(step: str, state: str) -> None:
        events.append((state, step))

    async def eval_script(*_args, **_kwargs) -> bool:
        events.append("click")
        return True

    monkeypatch.setattr(smzdm.bk, "eval_script", AsyncMock(side_effect=eval_script))
    await publisher._click_publish_confirmation_once(object(), on_step)
    assert events == [
        ("final_submit_continuation", "确认什么值得买最终发布"),
        "click",
    ]


@pytest.mark.asyncio
async def test_confirmation_persistence_failure_prevents_click(monkeypatch) -> None:
    publisher = SmzdmPublisher()
    click = AsyncMock(return_value=True)
    monkeypatch.setattr(smzdm.bk, "eval_script", click)

    async def failed_checkpoint(_step: str, _state: str) -> None:
        raise RuntimeError("checkpoint persistence failed")

    with pytest.raises(RuntimeError, match="persistence failed"):
        await publisher._click_publish_confirmation_once(object(), failed_checkpoint)

    click.assert_not_awaited()


@pytest.mark.asyncio
async def test_confirmation_unknown_click_is_not_retried(monkeypatch) -> None:
    publisher = SmzdmPublisher()
    click = AsyncMock(return_value=False)
    monkeypatch.setattr(smzdm.bk, "eval_script", click)

    async def on_step(_step: str, _state: str) -> None:
        return None

    with pytest.raises(UnknownError, match="禁止再次点击"):
        await publisher._click_publish_confirmation_once(object(), on_step)

    click.assert_awaited_once()


@pytest.mark.asyncio
async def test_confirmation_click_exception_is_not_retried(monkeypatch) -> None:
    publisher = SmzdmPublisher()
    click = AsyncMock(side_effect=RuntimeError("browser transport lost"))
    monkeypatch.setattr(smzdm.bk, "eval_script", click)

    async def on_step(_step: str, _state: str) -> None:
        return None

    with pytest.raises(UnknownError, match="禁止再次点击"):
        await publisher._click_publish_confirmation_once(object(), on_step)

    click.assert_awaited_once()


@pytest.mark.asyncio
async def test_primary_checkpoint_failure_prevents_publish_click(monkeypatch) -> None:
    publisher = SmzdmPublisher()
    observed: list[str] = []

    async def eval_script(*_args, **kwargs):
        func = kwargs.get("_func")
        observed.append(func)
        if func == smzdm._MARK_PUBLISH_CONTROL_JS:  # noqa: SLF001
            return "ready"
        raise AssertionError("checkpoint failed before click")

    monkeypatch.setattr(smzdm.bk, "eval_script", eval_script)
    publisher._dismiss_guide = AsyncMock()  # noqa: SLF001
    publisher._fill_title = AsyncMock()  # noqa: SLF001
    publisher._fill_body = AsyncMock()  # noqa: SLF001
    publisher.maybe_declare_ai = AsyncMock()

    class Page:
        url = "https://post.smzdm.com/edit/example"

        def on(self, _event, _callback) -> None:
            return None

        def remove_listener(self, _event, _callback) -> None:
            return None

    async def failed_checkpoint(_step: str, state: str) -> None:
        if state == smzdm.SUBMIT_STATE_FINAL_STARTED:
            raise RuntimeError("checkpoint unavailable")

    with pytest.raises(RuntimeError, match="checkpoint unavailable"):
        await publisher.do_publish(
            Page(),
            Account(id=7, platform_code="smzdm"),
            Article(title="标题", content="正文"),
            PublishOpts(dry_run=False),
            failed_checkpoint,
        )

    assert observed == [smzdm._MARK_PUBLISH_CONTROL_JS]  # noqa: SLF001


@pytest.mark.asyncio
@pytest.mark.parametrize("click_result", [False, RuntimeError("transport lost")])
async def test_primary_publish_uncertain_is_unknown_and_never_retried(
    monkeypatch, click_result
) -> None:
    publisher = SmzdmPublisher()
    publisher._dismiss_guide = AsyncMock()  # noqa: SLF001
    publisher._fill_title = AsyncMock()  # noqa: SLF001
    publisher._fill_body = AsyncMock()  # noqa: SLF001
    publisher.maybe_declare_ai = AsyncMock()
    publisher._mark_unique_publish_confirmation = AsyncMock(  # noqa: SLF001
        side_effect=AssertionError("uncertain click must not probe confirmation")
    )
    clicks = 0

    async def eval_script(*_args, **kwargs):
        nonlocal clicks
        func = kwargs.get("_func")
        if func == smzdm._MARK_PUBLISH_CONTROL_JS:  # noqa: SLF001
            return "ready"
        assert func == smzdm._CLICK_MARKED_PUBLISH_JS  # noqa: SLF001
        clicks += 1
        if isinstance(click_result, Exception):
            raise click_result
        return click_result

    monkeypatch.setattr(smzdm.bk, "eval_script", eval_script)
    checkpoint = AsyncMock()

    class Page:
        url = "https://post.smzdm.com/edit/example"

        def on(self, _event, _callback) -> None:
            return None

        def remove_listener(self, _event, _callback) -> None:
            return None

    class Clock:
        calls = 0

        def time(self) -> float:
            self.calls += 1
            return 0.0 if self.calls == 1 else 91.0

    with monkeypatch.context() as scoped:
        scoped.setattr(smzdm.asyncio, "get_event_loop", lambda: Clock())
        with pytest.raises(UnknownError, match="禁止自动重试"):
            await publisher.do_publish(
                Page(),
                Account(id=7, platform_code="smzdm"),
                Article(title="标题", content="正文"),
                PublishOpts(dry_run=False),
                checkpoint,
            )

    assert clicks == 1
    final_checkpoints = [
        call
        for call in checkpoint.await_args_list
        if call.args == (
            "提交什么值得买最终发布",
            smzdm.SUBMIT_STATE_FINAL_STARTED,
        )
    ]
    assert len(final_checkpoints) == 1
    publisher._mark_unique_publish_confirmation.assert_not_awaited()  # noqa: SLF001


@pytest.mark.asyncio
async def test_post_checkpoint_receipt_timeout_is_unknown_without_retry(
    monkeypatch,
) -> None:
    publisher = SmzdmPublisher()
    publisher._dismiss_guide = AsyncMock()  # noqa: SLF001
    publisher._fill_title = AsyncMock()  # noqa: SLF001
    publisher._fill_body = AsyncMock()  # noqa: SLF001
    publisher.maybe_declare_ai = AsyncMock()
    publisher._mark_unique_publish_confirmation = AsyncMock(return_value=False)  # noqa: SLF001
    publisher._click_publish_confirmation_once = AsyncMock()  # noqa: SLF001
    async def eval_script(*_args, **kwargs):
        func = kwargs.get("_func")
        if func == smzdm._MARK_PUBLISH_CONTROL_JS:  # noqa: SLF001
            return "ready"
        assert func == smzdm._CLICK_MARKED_PUBLISH_JS  # noqa: SLF001
        return True

    click = AsyncMock(side_effect=eval_script)
    monkeypatch.setattr(smzdm.bk, "eval_script", click)

    class Clock:
        calls = 0

        def time(self) -> float:
            self.calls += 1
            return 0.0 if self.calls == 1 else 91.0

    checkpoint = AsyncMock()

    class Page:
        url = "https://post.smzdm.com/edit/example"

        def on(self, _event, _callback) -> None:
            return None

        def remove_listener(self, _event, _callback) -> None:
            return None

    # smzdm.asyncio is the process-wide asyncio module. Restore the temporary
    # clock before pytest-asyncio tears down its event-loop fixture.
    with monkeypatch.context() as scoped:
        scoped.setattr(smzdm.asyncio, "get_event_loop", lambda: Clock())
        with pytest.raises(UnknownError, match="禁止自动重试"):
            await publisher.do_publish(
                Page(),
                Account(id=7, platform_code="smzdm"),
                Article(title="标题", content="正文"),
                PublishOpts(dry_run=False),
                checkpoint,
            )

    assert sum(
        1 for call in click.await_args_list
        if call.kwargs.get("_func") == smzdm._CLICK_MARKED_PUBLISH_JS  # noqa: SLF001
    ) == 1
    publisher._click_publish_confirmation_once.assert_not_awaited()  # noqa: SLF001


@pytest.mark.asyncio
@pytest.mark.parametrize("click_mode", ["ok", "false", "exception", "confirmation_exception", "probe_exception"])
async def test_late_submit_receipt_is_observed_after_confirmation_window(
    monkeypatch, click_mode: str
) -> None:
    publisher = SmzdmPublisher()
    publisher._dismiss_guide = AsyncMock()  # noqa: SLF001
    publisher._fill_title = AsyncMock()  # noqa: SLF001
    publisher._fill_body = AsyncMock()  # noqa: SLF001
    publisher.maybe_declare_ai = AsyncMock()
    publisher._mark_unique_publish_confirmation = AsyncMock(  # noqa: SLF001
        return_value=click_mode == "confirmation_exception",
        side_effect=RuntimeError("page context changed") if click_mode == "probe_exception" else None,
    )
    publisher._click_publish_confirmation_once = AsyncMock(  # noqa: SLF001
        side_effect=(UnknownError("confirmation delivery unknown")
                     if click_mode == "confirmation_exception" else None)
    )
    clicks = 0

    async def eval_script(*_args, **kwargs):
        nonlocal clicks
        if kwargs.get("_func") == smzdm._MARK_PUBLISH_CONTROL_JS:  # noqa: SLF001
            return "ready"
        assert kwargs.get("_func") == smzdm._CLICK_MARKED_PUBLISH_JS  # noqa: SLF001
        clicks += 1
        if click_mode == "exception":
            raise RuntimeError("context destroyed")
        return click_mode in {"ok", "confirmation_exception", "probe_exception"}

    monkeypatch.setattr(smzdm.bk, "eval_script", eval_script)

    class Clock:
        now = 0.0

        def time(self) -> float:
            return self.now

    class Request:
        url = "https://post.smzdm.com/api/editor/article/submit"
        method = "POST"

    class Response:
        status = 200

        def __init__(self, request) -> None:
            self.request = request

        async def text(self) -> str:
            return '{"error_code":0}'

    class Page:
        url = "https://post.smzdm.com/edit/example"
        callbacks = None

        def on(self, event, callback) -> None:
            if self.callbacks is None:
                self.callbacks = {}
            self.callbacks[event] = callback

        def remove_listener(self, event, callback) -> None:
            assert self.callbacks[event] is callback
            del self.callbacks[event]

    page = Page()
    clock = Clock()
    old_request = Request()
    dismiss_calls = 0

    async def dismiss_guide(_page) -> None:
        nonlocal dismiss_calls
        dismiss_calls += 1
        if dismiss_calls == 2:
            # This request started before the final click and is ineligible,
            # even if its success response arrives afterwards.
            page.callbacks["request"](old_request)

    publisher._dismiss_guide = AsyncMock(side_effect=dismiss_guide)  # noqa: SLF001
    original_sleep = smzdm.asyncio.sleep
    emitted = False

    async def advance_time(_seconds: float) -> None:
        nonlocal emitted
        clock.now += 15.0
        if clock.now == 15.0:
            page.callbacks["response"](Response(old_request))
        if clock.now >= 45.0 and not emitted:
            emitted = True
            request = Request()
            page.callbacks["request"](request)
            page.callbacks["response"](Response(request))
        await original_sleep(0)

    checkpoint = AsyncMock()
    with monkeypatch.context() as scoped:
        scoped.setattr(smzdm.asyncio, "get_event_loop", lambda: clock)
        scoped.setattr(smzdm.asyncio, "sleep", advance_time)
        result = await publisher.do_publish(
            page,
            Account(id=7, platform_code="smzdm"),
            Article(title="标题", content="正文"),
            PublishOpts(dry_run=False),
            checkpoint,
        )

    assert result.submission_receipt == "publish_api_accepted"
    assert clock.now >= 45.0
    assert clicks == 1
    expected_probes = 2 if click_mode == "ok" else (
        1 if click_mode in {"confirmation_exception", "probe_exception"} else 0
    )
    assert publisher._mark_unique_publish_confirmation.await_count == expected_probes  # noqa: SLF001
    if click_mode == "confirmation_exception":
        publisher._click_publish_confirmation_once.assert_awaited_once()  # noqa: SLF001
    else:
        publisher._click_publish_confirmation_once.assert_not_awaited()  # noqa: SLF001
    assert sum(
        call.args == ("提交什么值得买最终发布", smzdm.SUBMIT_STATE_FINAL_STARTED)
        for call in checkpoint.await_args_list
    ) == 1


@pytest.mark.asyncio
async def test_slow_confirmation_probe_cannot_extend_click_window(monkeypatch) -> None:
    publisher = SmzdmPublisher()
    publisher._dismiss_guide = AsyncMock()  # noqa: SLF001
    publisher._fill_title = AsyncMock()  # noqa: SLF001
    publisher._fill_body = AsyncMock()  # noqa: SLF001
    publisher.maybe_declare_ai = AsyncMock()
    publisher._click_publish_confirmation_once = AsyncMock()  # noqa: SLF001
    clicks = 0

    async def eval_script(*_args, **kwargs):
        nonlocal clicks
        if kwargs.get("_func") == smzdm._MARK_PUBLISH_CONTROL_JS:  # noqa: SLF001
            return "ready"
        assert kwargs.get("_func") == smzdm._CLICK_MARKED_PUBLISH_JS  # noqa: SLF001
        clicks += 1
        return True

    monkeypatch.setattr(smzdm.bk, "eval_script", eval_script)

    class Clock:
        now = 0.0

        def time(self) -> float:
            return self.now

    clock = Clock()

    async def slow_probe(_page) -> bool:
        clock.now = smzdm._CONFIRM_OBSERVATION_S + 1.0  # noqa: SLF001
        return True

    publisher._mark_unique_publish_confirmation = AsyncMock(side_effect=slow_probe)  # noqa: SLF001
    original_sleep = smzdm.asyncio.sleep

    async def advance_time(_seconds: float) -> None:
        clock.now = smzdm._RECEIPT_OBSERVATION_S + 1.0  # noqa: SLF001
        await original_sleep(0)

    class Page:
        url = "https://post.smzdm.com/edit/example"

        def on(self, _event, _callback) -> None:
            return None

        def remove_listener(self, _event, _callback) -> None:
            return None

    with monkeypatch.context() as scoped:
        scoped.setattr(smzdm.asyncio, "get_event_loop", lambda: clock)
        scoped.setattr(smzdm.asyncio, "sleep", advance_time)
        with pytest.raises(UnknownError, match="禁止自动重试"):
            await publisher.do_publish(
                Page(),
                Account(id=7, platform_code="smzdm"),
                Article(title="标题", content="正文"),
                PublishOpts(dry_run=False),
                AsyncMock(),
            )

    assert clicks == 1
    publisher._mark_unique_publish_confirmation.assert_awaited_once()  # noqa: SLF001
    publisher._click_publish_confirmation_once.assert_not_awaited()  # noqa: SLF001


@pytest.mark.asyncio
async def test_smzdm_offline_final_control_fixture_never_uses_unrelated_submit_text():
    """Exercise the actual selector scripts against a local, intercepted page."""
    async_playwright = pytest.importorskip("playwright.async_api").async_playwright

    async with async_playwright() as playwright:
        try:
            browser = await playwright.chromium.launch(headless=True)
        except Exception as exc:  # noqa: BLE001 developer machine may lack Chromium
            pytest.skip(f"offline Chromium fixture unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.route(
                "**/*",
                lambda route: route.fulfill(
                    status=200,
                    content_type="text/html",
                    body="<!doctype html><html><body></body></html>",
                ),
            )
            await page.goto("https://post.smzdm.com/edit/offline")
            labels = list(smzdm._PUBLISH_BTN_TEXTS)  # noqa: SLF001

            async def mark(html: str) -> str:
                await page.locator("body").evaluate("(body, html) => body.innerHTML = html", html)
                return await page.evaluate(smzdm._MARK_PUBLISH_CONTROL_JS, labels)  # noqa: SLF001

            assert await mark("<span>提交</span>") == "missing"
            assert await mark("<div role='dialog'><button>提交</button></div>") == "missing"
            assert await mark("<button disabled>提交</button>") == "missing"
            assert await mark("<button>提交</button>") == "missing"
            assert await mark("<button>发布</button><button>提交审核</button>") == "ambiguous"
            assert await mark("<span>提交</span><button>发布</button>") == "ready"
            await page.evaluate(
                "() => {window.__smzdmClicks = 0; document.querySelector('button').addEventListener('click', () => window.__smzdmClicks++);}"  # noqa: E501
            )
            assert await page.evaluate(smzdm._CLICK_MARKED_PUBLISH_JS, labels) is True  # noqa: SLF001
            assert await page.evaluate("() => window.__smzdmClicks") == 1

            assert await mark("<button>发布</button>") == "ready"
            await page.locator("body").evaluate("body => body.innerHTML = '<button>发布</button>'")
            assert await page.evaluate(smzdm._CLICK_MARKED_PUBLISH_JS, labels) is False  # noqa: SLF001
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("state", ["missing", "ambiguous", "wrong-editor"])
async def test_smzdm_dry_run_fails_closed_before_checkpoint(monkeypatch, state):
    publisher = SmzdmPublisher()
    publisher._dismiss_guide = AsyncMock()  # noqa: SLF001
    publisher._fill_title = AsyncMock()  # noqa: SLF001
    publisher._fill_body = AsyncMock()  # noqa: SLF001
    publisher.maybe_declare_ai = AsyncMock()
    publisher._validate_body_structure = AsyncMock()  # noqa: SLF001
    async def checkpoint(_step: str, state: str = ""):
        if state:
            raise AssertionError("dry-run checkpoint")

    async def eval_script(*_args, **kwargs):
        assert kwargs.get("_func") == smzdm._MARK_PUBLISH_CONTROL_JS  # noqa: SLF001
        return state

    monkeypatch.setattr(smzdm.bk, "eval_script", eval_script)
    with pytest.raises(PlatformDownError, match="发布/提交按钮"):
        await publisher.do_publish(
            object(),
            Account(id=7, platform_code="smzdm"),
            Article(title="离线标题", content="离线正文"),
            PublishOpts(dry_run=True),
            checkpoint,
        )


pytestmark = pytest.mark.usefixtures("legacy_portal_body_renderer")
