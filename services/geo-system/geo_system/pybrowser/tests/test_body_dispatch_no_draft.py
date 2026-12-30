"""Platform body writes stop after one dispatched write without draft actions."""

from types import SimpleNamespace
from unittest.mock import AsyncMock, call

import pytest

from app.api.publish import _format_validation_from_failure
from app.errors import (
    ContentRejectedError, ErrorCode, FormatRepairExhaustedError,
    PlatformDownError, code_of,
)
from app.publishers import browserkit as bk
from app.publishers import bilibili, jianshu, smzdm, toutiao
from app.schemas import Article


ARTICLE = Article(title="正文写入测试", content="## 小标题\n\n足够长的 **正文**。")


def _dispatched(
    strategy: str,
    capability: str = "rich",
    expected_structure: bk.StructureSummary | None = None,
) -> bk.BodyWriteResult:
    return bk.BodyWriteResult(
        strategy=strategy,
        capability=capability,
        expected_structure=expected_structure or bk.StructureSummary(),
        dispatched=True,
        format_preserved=False,
        reason="write_dispatched",
        draft_reloaded=False,
    )


def _capture_dispatch(monkeypatch, result: bk.BodyWriteResult):
    calls = []

    async def execute(**kwargs):
        calls.append(kwargs)
        assert set(kwargs) == {"authoritative_source", "capability", "strategies"}
        assert len(kwargs["strategies"]) == 1
        assert all(not hasattr(path, "readback") for path in kwargs["strategies"])
        first = kwargs["strategies"][0]
        payload = first.render(kwargs["authoritative_source"])
        if hasattr(payload, "__await__"):
            payload = await payload
        assert await first.write(payload) is True
        return result

    monkeypatch.setattr(bk, "execute_body_write_repair", execute)
    return calls


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("state_capability", "expected_strategy"),
    (("ready", "editor_state"), ("unsupported", "clipboard_html")),
)
async def test_bilibili_preflight_selects_one_write_then_two_readbacks_without_draft_action(
    monkeypatch, state_capability: str, expected_strategy: str
) -> None:
    publisher = bilibili.BilibiliPublisher()
    frame = SimpleNamespace(url=publisher.launch_url)
    publisher._body_editor = SimpleNamespace(root=frame, selector=".ProseMirror")
    monkeypatch.setattr(bk, "wait_visible", AsyncMock())
    html = bilibili._render_markdown_to_html(ARTICLE.content)
    expected = bk.summarize_html_structure(html)
    snapshot = {"html": html, "text": bk.normalized_html_visible_text(html), "hiddenText": False}
    preflight = AsyncMock(side_effect=[state_capability, snapshot, snapshot])
    monkeypatch.setattr(bilibili.asyncio, "sleep", AsyncMock())
    monkeypatch.setattr(bk, "eval_script", preflight)
    write = AsyncMock(return_value=True)
    monkeypatch.setattr(publisher, "_write_authoritative_body", write)
    calls = _capture_dispatch(monkeypatch, _dispatched(expected_strategy, expected_structure=expected))

    assert await publisher._fill_body(frame, object(), ARTICLE) is frame
    assert len(calls) == 1
    assert calls[0]["strategies"][0].strategy == expected_strategy
    assert publisher._body_write_result.dispatched is True
    write.assert_awaited_once()
    assert write.await_args.args[4] == ("state" if state_capability == "ready" else "paste")
    assert publisher._body_write_result.actual_structure == expected
    assert publisher._body_write_result.draft_reloaded is False
    read = call(frame, None, default=None, _func=bilibili._BODY_READBACK_JS, _arg=".ProseMirror")
    assert preflight.await_args_list == [
        call(frame, None, default="unknown", _func=bilibili._STATE_WRITER_CAPABILITY_JS, _arg=".ProseMirror"),
        read, read,
    ]


@pytest.mark.asyncio
@pytest.mark.parametrize("state_capability", ("missing", "unknown"))
async def test_bilibili_preflight_rejects_stale_iframe_before_write(
    monkeypatch, state_capability: str
) -> None:
    publisher = bilibili.BilibiliPublisher()
    frame = SimpleNamespace(url=publisher.launch_url)
    publisher._body_editor = SimpleNamespace(root=frame, selector=".ProseMirror")
    monkeypatch.setattr(bk, "wait_visible", AsyncMock())
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=state_capability))
    write = AsyncMock(side_effect=AssertionError("body write must not start"))
    execute = AsyncMock(side_effect=AssertionError("repair must not start"))
    monkeypatch.setattr(publisher, "_write_authoritative_body", write)
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)

    with pytest.raises(FormatRepairExhaustedError, match="iframe 已失效"):
        await publisher._fill_body(frame, object(), ARTICLE)

    execute.assert_not_awaited()
    write.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("capability", "expected_strategy"),
    (("ready", "prosemirror_transaction"), ("unsupported", "html_only_paste")),
)
async def test_toutiao_preflight_selects_one_write_without_draft_action(
    monkeypatch, capability: str, expected_strategy: str
) -> None:
    publisher = toutiao.ToutiaoPublisher()
    page = object()
    monkeypatch.setattr(publisher, "_wait_for_editor_ready", AsyncMock())
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", AsyncMock())
    # The first evaluation probes transaction support. After dispatch, the
    # publisher reads the editor HTML twice to prove it remained stable.
    rendered_body = toutiao._render_markdown_to_html(ARTICLE.content)
    preflight = AsyncMock(side_effect=[capability, rendered_body, rendered_body])
    monkeypatch.setattr(publisher, "_body_eval", preflight)
    write = AsyncMock(return_value=True)
    monkeypatch.setattr(publisher, "_write_markdown_body_strategy", write)
    calls = _capture_dispatch(
        monkeypatch,
        _dispatched(
            expected_strategy,
            expected_structure=toutiao._summarize_authoritative_body(ARTICLE.content),
        ),
    )

    await publisher._fill_body(page, ARTICLE)
    assert len(calls) == 1
    assert calls[0]["strategies"][0].strategy == expected_strategy
    assert publisher._body_write_result.dispatched is True
    write.assert_awaited_once()
    assert write.await_args.kwargs["name"] == expected_strategy
    assert preflight.await_args_list[0].kwargs["default"] == "unknown"


@pytest.mark.asyncio
@pytest.mark.parametrize("capability", ("missing", "unknown"))
async def test_toutiao_preflight_rejects_stale_editor_before_write(
    monkeypatch, capability: str
) -> None:
    publisher = toutiao.ToutiaoPublisher()
    monkeypatch.setattr(publisher, "_wait_for_editor_ready", AsyncMock())
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", AsyncMock())
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value=capability))
    write = AsyncMock(side_effect=AssertionError("body write must not start"))
    execute = AsyncMock(side_effect=AssertionError("repair must not start"))
    monkeypatch.setattr(publisher, "_write_markdown_body_strategy", write)
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)

    with pytest.raises(PlatformDownError, match="编辑器已失效"):
        await publisher._fill_body(object(), ARTICLE)

    execute.assert_not_awaited()
    write.assert_not_awaited()


@pytest.mark.asyncio
async def test_toutiao_failed_transaction_never_starts_second_write(monkeypatch) -> None:
    publisher = toutiao.ToutiaoPublisher()
    monkeypatch.setattr(publisher, "_wait_for_editor_ready", AsyncMock())
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", AsyncMock())
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value="ready"))
    monkeypatch.setattr(publisher, "_clear_editor_draft", AsyncMock())
    write = AsyncMock(return_value=False)
    monkeypatch.setattr(publisher, "_write_markdown_body_strategy", write)

    with pytest.raises(FormatRepairExhaustedError):
        await publisher._fill_body(object(), ARTICLE)

    write.assert_awaited_once()
    assert write.await_args.kwargs["name"] == "prosemirror_transaction"


@pytest.mark.asyncio
async def test_toutiao_platform_failure_in_one_body_write_keeps_original_category(
    monkeypatch,
) -> None:
    publisher = toutiao.ToutiaoPublisher()
    monkeypatch.setattr(publisher, "_wait_for_editor_ready", AsyncMock())
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", AsyncMock())
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value="unsupported"))
    monkeypatch.setattr(publisher, "_clear_editor_draft", AsyncMock())
    original = PlatformDownError("正文图片上传不可用")
    write = AsyncMock(side_effect=original)
    final_submit = AsyncMock(side_effect=AssertionError("不得点击最终发布"))
    monkeypatch.setattr(publisher, "_write_markdown_body_strategy", write)
    monkeypatch.setattr(publisher, "_click_publish_and_extract", final_submit)
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError) as caught:
            await publisher._fill_body(object(), ARTICLE)
        assert caught.value is original
        assert code_of(caught.value) is ErrorCode.PLATFORM_DOWN
        assert _format_validation_from_failure(caught.value, publisher, "toutiao") is None
        assert original.body_write_substage == "body_write"
        assert [(a.strategy, a.terminal_stage, a.error_type) for a in trace.attempts] == [
            ("html_only_paste", "write", "PlatformDownError")
        ]
        write.assert_awaited_once()
        final_submit.assert_not_awaited()
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_toutiao_empty_body_fails_validation_before_any_write(monkeypatch) -> None:
    publisher = toutiao.ToutiaoPublisher()
    monkeypatch.setattr(publisher, "_wait_for_editor_ready", AsyncMock())
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", AsyncMock())
    execute = AsyncMock(side_effect=AssertionError("不得写正文"))
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)

    with pytest.raises((ContentRejectedError, FormatRepairExhaustedError), match="提交前校验失败"):
        await publisher._fill_body(object(), Article(title="标题", content="  "))
    execute.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("failure_point", "expected_stage"),
    (
        ("mapping", "image_mapping"),
        ("upload", "image_upload"),
        ("commit", "image_commit"),
        ("paste_prepare", "html_paste_prepare"),
        ("paste_dispatch", "html_paste_dispatch"),
    ),
)
async def test_toutiao_body_failure_records_only_safe_substage(
    monkeypatch, failure_point: str, expected_stage: str
) -> None:
    publisher = toutiao.ToutiaoPublisher()
    original = PlatformDownError("unsafe body and URL must not enter diagnostic")
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", AsyncMock())
    records = []
    monkeypatch.setattr(
        toutiao._log, "warning", lambda _message, *, extra: records.append(extra["fields"])
    )
    if failure_point in {"mapping", "upload", "commit"}:
        url = "https://example.invalid/inline.png"
        inline = {} if failure_point == "mapping" else {url: "/tmp/inline.png"}
        article = Article(title="标题", content=f"![图片]({url})", inline_images=inline)
        if failure_point == "upload":
            monkeypatch.setattr(publisher, "_upload_inline_image", AsyncMock(side_effect=original))
        elif failure_point == "commit":
            monkeypatch.setattr(
                publisher, "_upload_inline_image", AsyncMock(return_value="https://cdn.invalid/inline.png")
            )
            monkeypatch.setattr(publisher, "_dismiss_toasts", AsyncMock(side_effect=original))
    else:
        article = ARTICLE
        if failure_point == "paste_prepare":
            monkeypatch.setattr(toutiao, "_render_markdown_to_html", lambda _text: (_ for _ in ()).throw(original))
        else:
            monkeypatch.setattr(publisher, "_write_html_native_paste", AsyncMock(side_effect=original))

    with pytest.raises(PlatformDownError) as caught:
        await publisher._write_markdown_body_strategy(
            object(), article, article.content, name="html_only_paste", source_map={}
        )
    assert caught.value.body_write_substage == expected_stage
    assert records == [{
        "platform": "toutiao",
        "body_write_substage": expected_stage,
        "exception_type": "PlatformDownError",
    }]


@pytest.mark.asyncio
async def test_toutiao_image_commit_failure_is_not_labeled_as_upload(monkeypatch) -> None:
    publisher = toutiao.ToutiaoPublisher()
    page = object()
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", AsyncMock())
    monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
    monkeypatch.setattr(publisher, "_prosemirror_image_sources", AsyncMock(return_value=[]))
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value="svg:1"))
    monkeypatch.setattr(
        publisher, "_marked_body_editor_state", AsyncMock(return_value="present"), raising=False
    )
    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=True))
    set_files = AsyncMock()
    monkeypatch.setattr(bk, "set_files_on_input", set_files)
    monkeypatch.setattr(publisher, "_wait_image_uploaded", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_prosemirror_img_count", AsyncMock(return_value=0))
    monkeypatch.setattr(publisher, "_click_primary_by_text", AsyncMock(return_value=(None, False)))
    monkeypatch.setattr(publisher, "_dismiss_image_modal", AsyncMock())

    with pytest.raises(PlatformDownError) as caught:
        await publisher._upload_inline_image(page, "/tmp/inline.png")
    assert caught.value.body_write_substage == "image_commit"
    set_files.assert_awaited_once()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("url", "dispatch_fails", "expected_stage"),
    (
        ("about:blank", False, "html_paste_prepare"),
        ("https://example.invalid/editor", True, "html_paste_dispatch"),
    ),
)
async def test_toutiao_native_paste_false_result_keeps_safe_stage(
    monkeypatch, url: str, dispatch_fails: bool, expected_stage: str
) -> None:
    publisher = toutiao.ToutiaoPublisher()
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", AsyncMock())
    keyboard = SimpleNamespace(
        press=AsyncMock(side_effect=RuntimeError("paste failed") if dispatch_fails else None)
    )
    page = SimpleNamespace(
        url=url,
        context=SimpleNamespace(grant_permissions=AsyncMock()),
        keyboard=keyboard,
    )
    monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value="<p>existing editor text</p>"))
    monkeypatch.setattr(toutiao, "_eval", AsyncMock(return_value=True))
    records = []
    monkeypatch.setattr(
        toutiao._log, "warning", lambda _message, *, extra: records.append(extra["fields"])
    )

    result = await publisher._write_markdown_body_strategy(
        page, ARTICLE, ARTICLE.content, name="html_only_paste", source_map={}
    )
    assert result is False
    assert records == [{
        "platform": "toutiao",
        "body_write_substage": expected_stage,
        "exception_type": "OtherError",
    }]
    if dispatch_fails:
        keyboard.press.assert_awaited_once_with("ControlOrMeta+v")
    else:
        keyboard.press.assert_not_awaited()


@pytest.mark.asyncio
async def test_toutiao_blank_editor_skips_clear_after_stable_probe(monkeypatch) -> None:
    monkeypatch.setattr(toutiao, "_DRAFT_CLEAR_POLL_S", 0)
    publisher = toutiao.ToutiaoPublisher()
    target = SimpleNamespace(
        count=AsyncMock(return_value=1),
        wait_for=AsyncMock(),
        click=AsyncMock(),
        press=AsyncMock(),
        evaluate=AsyncMock(return_value=True),
    )

    class Root:
        def locator(self, _selector):
            return target

    page = SimpleNamespace()
    publisher._body_editor = SimpleNamespace(root=Root(), selector=".ProseMirror")
    assert not hasattr(publisher, "_prosemirror_text_len")
    assert not hasattr(publisher, "_wait_counter_stable")

    await publisher._clear_editor_draft(page)
    target.click.assert_not_awaited()
    target.press.assert_not_awaited()
    target.wait_for.assert_awaited_once()
    assert target.evaluate.await_count == toutiao._DRAFT_CLEAR_STABLE_POLLS


@pytest.mark.asyncio
async def test_jianshu_dispatch_needs_no_readback_or_draft_action(monkeypatch) -> None:
    publisher = jianshu.JianshuPublisher()
    editor = SimpleNamespace(root=object(), selector=".kalamu-area")
    monkeypatch.setattr(jianshu.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    write = AsyncMock(return_value=True)
    monkeypatch.setattr(publisher, "_trusted_paste_html", write)
    calls = _capture_dispatch(
        monkeypatch, _dispatched("trusted_html_paste", "rich_degraded")
    )

    await publisher._fill_body(object(), ARTICLE, desktop_execution=True)
    assert len(calls) == 1
    assert calls[0]["strategies"][0].strategy == "trusted_html_paste"
    assert publisher._body_write_result.dispatched is True
    write.assert_awaited_once()


@pytest.mark.asyncio
async def test_smzdm_dispatch_needs_no_readback_or_draft_action(monkeypatch) -> None:
    publisher = smzdm.SmzdmPublisher()
    editor = SimpleNamespace(root=object(), selector=".ProseMirror")
    monkeypatch.setattr(smzdm.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    write = AsyncMock(return_value=True)
    monkeypatch.setattr(bk, "synthetic_paste_html", write)
    calls = _capture_dispatch(monkeypatch, _dispatched("clipboard_html"))

    await publisher._fill_body(object(), ARTICLE)
    assert len(calls) == 1
    assert publisher._body_write_result.dispatched is True
    write.assert_awaited_once()


pytestmark = pytest.mark.usefixtures("legacy_portal_body_renderer")
