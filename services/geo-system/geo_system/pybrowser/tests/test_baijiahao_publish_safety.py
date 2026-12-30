from __future__ import annotations

import asyncio
from dataclasses import replace
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest
from PIL import Image

from app.api.publish import _format_validation_from_failure
from app.errors import (
    ContentRejectedError,
    FormatRepairExhaustedError,
    LoginRequiredError,
    PlatformDownError,
    UnknownError,
)
from app.logging import safe_publish_fields
from app.publishers import baijiahao
from app.publishers.baijiahao import BaijiahaoPublisher
from app.publishers.baijiahao_page_rules import load_baijiahao_page_rules
from app.schemas import Account, Article, PublishOpts


_RICH_BODY = (
    "<h2>格式标题</h2>"
    "<p><strong>重点正文内容</strong></p>"
    "<ul><li>列表一</li><li>列表二</li></ul>"
    "<blockquote><p>引用内容</p></blockquote>"
    "<table><tbody><tr><td>表格内容</td></tr></tbody></table>"
)

_DRAFT_RELOAD_MARKDOWN = """## 保存后的结构标题

这是用于验证百家号草稿重载 DOM 回读的完整正文内容。

- 列表一
- 列表二

> 引用内容

```python
answer = 42
```
"""


def _ready_primary_publish_page(label: str = "发布") -> SimpleNamespace:
    """A single visible, enabled final control for successful submit fixtures."""
    button = SimpleNamespace(
        count=AsyncMock(return_value=1),
        is_visible=AsyncMock(return_value=True),
        is_enabled=AsyncMock(return_value=True),
        inner_text=AsyncMock(return_value=label),
    )
    return SimpleNamespace(locator=lambda _selector: button)


@pytest.mark.asyncio
async def test_desktop_manual_final_has_time_to_confirm_without_online_watchdog(
    monkeypatch,
) -> None:
    publisher = BaijiahaoPublisher()
    monkeypatch.setattr(baijiahao, "_OVERALL_TIMEOUT_S", 0.005)
    monkeypatch.setattr(baijiahao, "_DESKTOP_MANUAL_OVERALL_TIMEOUT_S", 0.1)
    result = object()

    async def delayed_run(*_args):
        await asyncio.sleep(0.02)
        return result

    monkeypatch.setattr(publisher, "_run", delayed_run)
    manual_page = SimpleNamespace(_geo_desktop_manual_final=True)
    assert await publisher.publish(manual_page, None, None, PublishOpts()) is result

    with pytest.raises(PlatformDownError, match="百家号发文超时"):
        await publisher.publish(SimpleNamespace(), None, None, PublishOpts())


@pytest.mark.asyncio
async def test_missing_title_after_redirect_stops_with_bounded_navigation_reason(
    monkeypatch,
) -> None:
    publisher = BaijiahaoPublisher()
    monkeypatch.setattr(baijiahao.bk, "wait_visible", AsyncMock(side_effect=TimeoutError("secret URL")))
    classify = AsyncMock(return_value=("noeditor", None))
    monkeypatch.setattr(publisher, "_classify_page", classify)
    stages: list[str] = []
    outcomes: list[str] = []
    monkeypatch.setattr(baijiahao.bk, "mark_pre_submit_stage", stages.append)
    monkeypatch.setattr(baijiahao.bk, "mark_editor_navigation_result", outcomes.append)
    page = object()

    with pytest.raises(PlatformDownError, match="未进入百家号发文编辑器") as caught:
        await publisher._fill_title(page, "标题")

    assert "secret URL" not in str(caught.value)
    assert stages == ["editor_navigation"]
    assert outcomes == ["navigation_error"]
    classify.assert_awaited_once_with(page, strict=False)


@pytest.mark.asyncio
async def test_missing_title_on_editor_route_records_local_load_timeout(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    monkeypatch.setattr(baijiahao.bk, "wait_visible", AsyncMock(side_effect=TimeoutError()))
    monkeypatch.setattr(publisher, "_classify_page", AsyncMock(return_value=("ok", None)))
    outcomes: list[str] = []
    substages: list[str] = []
    monkeypatch.setattr(baijiahao.bk, "mark_editor_navigation_result", outcomes.append)
    monkeypatch.setattr(baijiahao.bk, "mark_failure_substage", substages.append)

    with pytest.raises(PlatformDownError, match="标题框未出现"):
        await publisher._fill_title(object(), "标题")

    assert outcomes == ["title_missing"]
    assert substages == ["baijia_title_missing"]


@pytest.mark.asyncio
async def test_blank_editor_after_bounded_reloads_records_resource_stall(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    monkeypatch.setattr(publisher, "_wait_title_ok", AsyncMock(return_value=False))
    monkeypatch.setattr(publisher, "_editor_blank", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(publisher, "_classify_page", AsyncMock(return_value=("ok", None)))
    page = SimpleNamespace(goto=AsyncMock(), wait_for_load_state=AsyncMock())
    outcomes: list[str] = []
    substages: list[str] = []
    monkeypatch.setattr(baijiahao.bk, "mark_editor_navigation_result", outcomes.append)
    monkeypatch.setattr(baijiahao.bk, "mark_failure_substage", substages.append)

    with pytest.raises(PlatformDownError, match="页面未渲染"):
        await publisher._ensure_editor_ready(page)

    assert page.goto.await_count == 2
    assert outcomes == ["resource_stalled"]
    assert substages == ["baijia_blank_root"]


@pytest.mark.asyncio
async def test_rendered_shell_without_title_gets_one_prewrite_recovery(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    monkeypatch.setattr(
        publisher, "_wait_title_ok", AsyncMock(side_effect=[False, True])
    )
    monkeypatch.setattr(publisher, "_editor_blank", AsyncMock(return_value=False))
    monkeypatch.setattr(publisher, "_classify_page", AsyncMock(return_value=("ok", None)))
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    page = SimpleNamespace(goto=AsyncMock(), wait_for_load_state=AsyncMock())

    await publisher._ensure_editor_ready(page)

    page.goto.assert_awaited_once()


@pytest.mark.asyncio
async def test_rendered_shell_still_missing_title_stops_before_write(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    monkeypatch.setattr(publisher, "_wait_title_ok", AsyncMock(return_value=False))
    monkeypatch.setattr(publisher, "_editor_blank", AsyncMock(return_value=False))
    monkeypatch.setattr(publisher, "_classify_page", AsyncMock(return_value=("ok", None)))
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    page = SimpleNamespace(goto=AsyncMock(), wait_for_load_state=AsyncMock())
    outcomes: list[str] = []
    substages: list[str] = []
    monkeypatch.setattr(baijiahao.bk, "mark_editor_navigation_result", outcomes.append)
    monkeypatch.setattr(baijiahao.bk, "mark_failure_substage", substages.append)

    with pytest.raises(PlatformDownError, match="标题框仍未就绪"):
        await publisher._ensure_editor_ready(page)

    page.goto.assert_awaited_once()
    assert outcomes == ["title_missing"]
    assert substages == ["baijia_title_missing"]


@pytest.mark.asyncio
async def test_ensure_editor_ready_allows_slow_proxy_ueditor_title_reveal(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    wait_calls: list[float] = []

    async def fake_wait_title_ok(_page, timeout: float) -> bool:
        wait_calls.append(timeout)
        return len(wait_calls) >= 2

    monkeypatch.setattr(publisher, "_wait_title_ok", fake_wait_title_ok)
    monkeypatch.setattr(publisher, "_editor_blank", AsyncMock(return_value=False))
    monkeypatch.setattr(publisher, "_classify_page", AsyncMock(return_value=("ok", None)))
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    page = SimpleNamespace(goto=AsyncMock(), wait_for_load_state=AsyncMock())

    await publisher._ensure_editor_ready(page)

    assert wait_calls == [
        baijiahao._EDITOR_INITIAL_TITLE_TIMEOUT_S,
        baijiahao._EDITOR_RELOAD_TITLE_TIMEOUT_S,
    ]
    assert baijiahao._EDITOR_INITIAL_TITLE_TIMEOUT_S >= 25.0
    assert baijiahao._EDITOR_RELOAD_TITLE_TIMEOUT_S >= 25.0
    page.wait_for_load_state.assert_awaited_once_with(
        "load", timeout=baijiahao._EDITOR_RELOAD_LOAD_TIMEOUT_MS
    )
    assert baijiahao._EDITOR_RELOAD_LOAD_TIMEOUT_MS >= 25000


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("target_count", "safe_count"), [(2, 2), (101, None), (-1, None), (True, None)],
)
async def test_cover_setfiles_exception_logs_bounded_safe_diagnostic(
    monkeypatch, target_count, safe_count
) -> None:
    publisher = BaijiahaoPublisher()
    fields = []
    monkeypatch.setattr(baijiahao._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    monkeypatch.setattr(publisher, "_open_cover_modal", AsyncMock(return_value=True))
    monkeypatch.setattr(baijiahao.bk, "has_element", AsyncMock(return_value=True))
    set_files = AsyncMock(side_effect=TimeoutError("/private/cover.png?token=secret"))
    monkeypatch.setattr(baijiahao.bk, "set_files_on_input", set_files)
    confirm = AsyncMock(side_effect=AssertionError("must not confirm after ambiguous upload"))
    monkeypatch.setattr(publisher, "_confirm_cover_modal", confirm)
    locator = SimpleNamespace(count=AsyncMock(return_value=target_count))
    page = SimpleNamespace(locator=lambda _selector: locator)

    with pytest.raises(UnknownError, match="封面 SetFiles 失败") as error:
        await publisher._upload_cover(page, "/private/cover.png")

    assert error.value.detail == ""
    set_files.assert_awaited_once_with(page, baijiahao._COVER_FILE_SEL, "/private/cover.png")
    confirm.assert_not_awaited()
    assert fields == [{
        "strategy": "baijiahao_cover_setfiles_exception",
        "exception_type": "TimeoutError",
        **({"count": safe_count} if safe_count is not None else {}),
    }]
    assert safe_publish_fields(fields[0]) == fields[0]
    assert "private" not in str(fields) and "secret" not in str(fields)


@pytest.mark.asyncio
async def test_cover_setfiles_probe_timeout_keeps_unknown_without_raw_exception(monkeypatch) -> None:
    class SensitiveUploadError(Exception):
        pass

    publisher = BaijiahaoPublisher()
    fields = []
    monkeypatch.setattr(baijiahao._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    monkeypatch.setattr(publisher, "_open_cover_modal", AsyncMock(return_value=True))
    monkeypatch.setattr(baijiahao.bk, "has_element", AsyncMock(return_value=True))
    monkeypatch.setattr(
        baijiahao.bk, "set_files_on_input",
        AsyncMock(side_effect=SensitiveUploadError("https://private.example/?token=secret")),
    )
    monkeypatch.setattr(baijiahao, "_COVER_SETFILES_DIAGNOSTIC_TIMEOUT_S", 0.01)

    async def slow_count():
        await asyncio.sleep(1)

    page = SimpleNamespace(locator=lambda _selector: SimpleNamespace(count=slow_count))

    with pytest.raises(UnknownError, match="封面 SetFiles 失败") as error:
        await asyncio.wait_for(publisher._upload_cover(page, "/private/cover.png"), timeout=0.2)

    assert error.value.detail == ""
    assert fields == [{
        "strategy": "baijiahao_cover_setfiles_exception", "exception_type": "Exception",
    }]
    assert safe_publish_fields(fields[0]) == fields[0]
    assert "private" not in str(fields) and "secret" not in str(fields)


@pytest.mark.asyncio
async def test_existing_cover_allows_submit_when_replacement_modal_is_unavailable(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    monkeypatch.setattr(publisher, "_cover_image_token", AsyncMock(return_value="old"))
    monkeypatch.setattr(
        publisher, "_open_cover_modal",
        AsyncMock(side_effect=PlatformDownError("封面弹层未打开")),
    )
    dispatch = AsyncMock()
    monkeypatch.setattr(baijiahao.bk, "set_files_on_input", dispatch)
    monkeypatch.setattr(baijiahao.bk, "has_element", AsyncMock(return_value=False))
    notices: list[dict] = []
    monkeypatch.setattr(
        baijiahao._log, "warning",
        lambda *_args, **kwargs: notices.append(kwargs["extra"]["fields"]),
    )

    await publisher._upload_cover(object(), "/tmp/cover.png")

    dispatch.assert_not_awaited()
    assert notices == [{"strategy": "baijiahao_cover_existing_retained"}]


@pytest.mark.asyncio
async def test_desktop_existing_cover_allows_submit_when_replacement_fails(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    monkeypatch.setattr(publisher, "_cover_image_token", AsyncMock(return_value="old"))
    monkeypatch.setattr(
        publisher, "_upload_cover_desktop",
        AsyncMock(side_effect=PlatformDownError("封面更换失败")),
    )
    file_input = SimpleNamespace(count=AsyncMock(return_value=0))
    page = SimpleNamespace(locator=lambda _selector: file_input)
    notices: list[dict] = []
    monkeypatch.setattr(
        baijiahao._log, "warning",
        lambda *_args, **kwargs: notices.append(kwargs["extra"]["fields"]),
    )

    await publisher._upload_cover(page, "/tmp/cover.png", desktop_execution=True)

    assert notices == [{"strategy": "baijiahao_cover_existing_retained"}]


@pytest.mark.asyncio
async def test_cover_modal_closure_requires_a_unique_cover_readback(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    monkeypatch.setattr(
        publisher, "_cover_image_token", AsyncMock(side_effect=["old", None]),
    )
    monkeypatch.setattr(publisher, "_open_cover_modal", AsyncMock())
    monkeypatch.setattr(baijiahao.bk, "has_element", AsyncMock(return_value=True))
    monkeypatch.setattr(baijiahao.bk, "set_files_on_input", AsyncMock())
    monkeypatch.setattr(publisher, "_confirm_cover_modal", AsyncMock())

    with pytest.raises(PlatformDownError, match="封面未确认回显"):
        await publisher._upload_cover(object(), "/tmp/cover.png")


@pytest.mark.asyncio
async def test_same_existing_cover_after_modal_allows_submit(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    monkeypatch.setattr(
        publisher, "_cover_image_token", AsyncMock(side_effect=["old", "old"]),
    )
    monkeypatch.setattr(publisher, "_open_cover_modal", AsyncMock())
    monkeypatch.setattr(baijiahao.bk, "has_element", AsyncMock(return_value=True))
    monkeypatch.setattr(baijiahao.bk, "set_files_on_input", AsyncMock())
    monkeypatch.setattr(publisher, "_confirm_cover_modal", AsyncMock())
    notices: list[dict] = []
    monkeypatch.setattr(
        baijiahao._log, "warning",
        lambda *_args, **kwargs: notices.append(kwargs["extra"]["fields"]),
    )

    await publisher._upload_cover(object(), "/tmp/cover.png")

    assert notices == [{"strategy": "baijiahao_cover_existing_retained"}]


@pytest.mark.asyncio
@pytest.mark.parametrize("desktop", [False, True])
async def test_cover_dispatch_uses_temporary_compressed_image(monkeypatch, tmp_path, desktop) -> None:
    source = tmp_path / "cover.png"
    Image.new("RGB", (2048, 1024)).save(source)
    publisher = BaijiahaoPublisher()
    compress = AsyncMock(wraps=baijiahao.imageutil.compress_for_upload)
    monkeypatch.setattr(baijiahao.imageutil, "compress_for_upload", compress)
    monkeypatch.setattr(publisher, "_cover_image_token", AsyncMock(side_effect=["old", "new"]))
    monkeypatch.setattr(publisher, "_cover_already_set", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_open_cover_modal", AsyncMock())
    monkeypatch.setattr(publisher, "_confirm_cover_modal", AsyncMock())
    monkeypatch.setattr(baijiahao.bk, "has_element", AsyncMock(return_value=True))
    uploaded = []

    async def dispatch(*args):
        path = Path(args[-1])
        with Image.open(path) as image:
            assert image.format == "JPEG" and image.size == (1600, 800)
        uploaded.append(path)

    monkeypatch.setattr(baijiahao.bk, "set_files_on_input", dispatch)
    control = SimpleNamespace(count=AsyncMock(return_value=1), set_input_files=dispatch,
                              click=AsyncMock(), wait_for=AsyncMock())
    page = SimpleNamespace(locator=lambda _: control, get_by_role=lambda *args, **kwargs: control)
    await publisher._upload_cover(page, str(source), desktop_execution=desktop)

    compress.assert_awaited_once()
    assert compress.await_args.args == (str(source),)
    assert len(uploaded) == 1 and not uploaded[0].exists()
    assert list(tmp_path.iterdir()) == [source]


@pytest.mark.asyncio
async def test_cover_upload_accepts_changed_unique_readback(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    monkeypatch.setattr(
        publisher, "_cover_image_token", AsyncMock(side_effect=["old", "new"]),
    )
    monkeypatch.setattr(publisher, "_open_cover_modal", AsyncMock())
    monkeypatch.setattr(baijiahao.bk, "has_element", AsyncMock(return_value=True))
    dispatch = AsyncMock()
    monkeypatch.setattr(baijiahao.bk, "set_files_on_input", dispatch)
    monkeypatch.setattr(publisher, "_confirm_cover_modal", AsyncMock())

    await publisher._upload_cover(object(), "/tmp/cover.png")

    dispatch.assert_awaited_once()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("state", "checked", "expected_clicks"),
    [("ready", True, 1), ("already", True, 0)],
)
async def test_requested_ai_declaration_requires_confirmed_checkbox(
    monkeypatch, state, checked, expected_clicks,
) -> None:
    publisher = BaijiahaoPublisher()
    monkeypatch.setattr(
        baijiahao.bk, "eval_script",
        AsyncMock(side_effect=[state, checked]),
    )
    monkeypatch.setattr(baijiahao.asyncio, "sleep", AsyncMock())
    target = SimpleNamespace(count=AsyncMock(return_value=1), click=AsyncMock())
    page = SimpleNamespace(locator=lambda _selector: target)

    await publisher._declare_ai(page, PublishOpts(declare_ai_generated=True))

    assert target.click.await_count == expected_clicks


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("state", "checked"),
    [("unconfirmed", False), ("ready", False)],
)
async def test_requested_ai_declaration_failure_is_bounded_and_nonblocking(
    monkeypatch, state, checked,
) -> None:
    publisher = BaijiahaoPublisher()
    monkeypatch.setattr(
        baijiahao.bk, "eval_script",
        AsyncMock(side_effect=[state, False] if state == "unconfirmed" else [state, checked]),
    )
    monkeypatch.setattr(baijiahao.asyncio, "sleep", AsyncMock())
    target = SimpleNamespace(count=AsyncMock(return_value=1), click=AsyncMock())
    page = SimpleNamespace(locator=lambda _selector: target)
    notices: list[dict] = []
    monkeypatch.setattr(
        baijiahao._log, "warning",
        lambda *_args, **kwargs: notices.append(kwargs["extra"]["fields"]),
    )

    await publisher._declare_ai(page, PublishOpts(declare_ai_generated=True))

    assert notices == [{"strategy": "baijiahao_ai_declaration_unconfirmed"}]
    assert safe_publish_fields(notices[0]) == notices[0]


@pytest.mark.asyncio
async def test_baijiahao_tour_dismissal_never_clicks_global_completion_button() -> None:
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
                "<button id=global>完成</button>"
                "<div class=cheetah-tour-popover><button id=tour>知道了</button></div>"
                "<script>window.clicked=[];document.querySelectorAll('button').forEach(b=>"
                "b.onclick=()=>window.clicked.push(b.id));</script>"
            )
            await page.evaluate(baijiahao._DISMISS_TOUR_JS)  # noqa: SLF001
            clicked = await page.evaluate("() => window.clicked")
        finally:
            await browser.close()

    assert clicked == ["tour"]


class _UEditorFrame:
    def __init__(self, actual_html: str) -> None:
        self.actual_html = actual_html
        self.calls: list[str] = []

    async def evaluate(self, script: str, arg=None):
        if script == baijiahao._CLEAR_BODY_JS:  # noqa: SLF001
            self.calls.append("clear")
            assert arg == "body"
            return None
        if script == baijiahao._INSERT_BODY_JS:  # noqa: SLF001
            self.calls.append("insert")
            assert arg == {"selector": "body", "html": _RICH_BODY}
            return baijiahao.bk.summarize_html_structure(self.actual_html).text_length
        if script == baijiahao._BODY_LEN_JS:  # noqa: SLF001
            self.calls.append("length")
            assert arg == "body"
            return baijiahao.bk.summarize_html_structure(self.actual_html).text_length
        if script == baijiahao._BODY_HTML_JS:  # noqa: SLF001
            self.calls.append("html")
            assert arg == "body"
            return self.actual_html
        raise AssertionError(f"unexpected UEditor script: {script[:40]}")


class _FrameElement:
    def __init__(self, frame: _UEditorFrame) -> None:
        self._frame = frame

    async def content_frame(self) -> _UEditorFrame:
        return self._frame


class _UEditorPage:
    def __init__(self, frame: _UEditorFrame) -> None:
        self._frame = frame

    async def wait_for_selector(self, selector: str, *, state: str, timeout: int):
        assert (selector, state, timeout) == ("iframe#ueditor_0", "attached", 10000)
        return _FrameElement(self._frame)


class _Target:
    def __init__(self, events: list[str], *, fail: bool = False) -> None:
        self._events = events
        self._fail = fail

    async def click(self, **_kwargs) -> None:
        self._events.append("click")
        if self._fail:
            raise RuntimeError("click may already have been delivered")


class _Locator:
    def __init__(self, target: _Target) -> None:
        self.first = target


class _Page:
    def __init__(self, target: _Target) -> None:
        self._target = target

    def locator(self, _selector: str) -> _Locator:
        return _Locator(self._target)


@pytest.mark.asyncio
async def test_baijiahao_confirmation_is_checkpointed_then_clicked_once(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    events: list[str] = []
    monkeypatch.setattr(baijiahao.bk, "eval_script", AsyncMock(return_value="ready"))

    async def on_step(_message: str, state: str) -> None:
        events.append(state)

    clicked = await publisher._click_publish_confirmation_once(  # noqa: SLF001
        _Page(_Target(events)), on_step, timeout=1.0
    )

    assert clicked is True
    assert events == ["final_submit_continuation", "click"]


@pytest.mark.asyncio
async def test_baijiahao_confirmation_click_exception_never_retries(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    events: list[str] = []
    eval_script = AsyncMock(return_value="ready")
    monkeypatch.setattr(baijiahao.bk, "eval_script", eval_script)

    async def on_step(_message: str, state: str) -> None:
        events.append(state)

    with pytest.raises(UnknownError, match="禁止再次点击"):
        await publisher._click_publish_confirmation_once(  # noqa: SLF001
            _Page(_Target(events, fail=True)), on_step, timeout=1.0
        )

    assert events == ["final_submit_continuation", "click"]
    assert eval_script.await_count == 1


@pytest.mark.asyncio
@pytest.mark.parametrize("state", ["ambiguous-panel", "ambiguous-button"])
async def test_baijiahao_ambiguous_confirmation_fails_without_click_or_continuation(
    monkeypatch, state: str
) -> None:
    publisher = BaijiahaoPublisher()
    events: list[str] = []
    monkeypatch.setattr(baijiahao.bk, "eval_script", AsyncMock(return_value=state))

    async def on_step(_message: str, phase: str) -> None:
        events.append(phase)

    with pytest.raises(UnknownError, match="不唯一"):
        await publisher._click_publish_confirmation_once(  # noqa: SLF001
            _Page(_Target(events)), on_step, timeout=1.0
        )

    assert events == []


@pytest.mark.asyncio
async def test_baijiahao_absent_confirmation_emits_no_continuation(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    events: list[str] = []
    monkeypatch.setattr(baijiahao.bk, "eval_script", AsyncMock(return_value="none"))

    async def on_step(_message: str, state: str) -> None:
        events.append(state)

    clicked = await publisher._click_publish_confirmation_once(  # noqa: SLF001
        _Page(_Target(events)), on_step, timeout=0.01
    )

    assert clicked is False
    assert events == []


@pytest.mark.parametrize(
    ("method", "url", "expected"), [
        ("POST", "https://xlab.baidu.com/collect", False),
        ("PUT", "https://xlab.baidu.com/collect", True),
        ("PATCH", "https://xlab.baidu.com/collect", True),
        ("DELETE", "https://xlab.baidu.com/collect", True),
        ("POST", "https://fclog.baidu.com/log", False),
        ("POST", "https://baijiahao.baidu.com/builder/rc/article/submit", True),
        ("POST", "https://api.baidu.com/unknown-write", True),
        ("POST", "https://other.example/article/publish", True),
        ("GET", "https://baijiahao.baidu.com/builder/rc/article/submit", False),
        ("POST", "https://baijiahao.baidu.com.evil.example/ping", False),
        ("POST", "https://metrics.example/ping", False),
    ],
)
def test_baijiahao_possible_submit_request_classifier(method, url, expected) -> None:
    request = SimpleNamespace(method=method, url=url)
    assert baijiahao._is_possible_final_submit_request(request) is expected  # noqa: SLF001


def _baijia_checkpoint_request_page(
    button: SimpleNamespace,
    bound_url: str,
) -> tuple[SimpleNamespace, dict[str, list[object]]]:
    listeners: dict[str, list[object]] = {}

    def on(event: str, callback: object) -> None:
        listeners.setdefault(event, []).append(callback)

    def remove_listener(event: str, callback: object) -> None:
        listeners[event].remove(callback)
        if not listeners[event]:
            del listeners[event]

    page = SimpleNamespace(
        url=bound_url,
        locator=lambda _selector: button,
        on=on,
        remove_listener=remove_listener,
    )
    return page, listeners


def _emit_baijia_request(
    listeners: dict[str, list[object]], url: str,
) -> None:
    request = SimpleNamespace(method="POST", url=url)
    for callback in tuple(listeners.get("request", ())):
        callback(request)


@pytest.mark.asyncio
async def test_baijia_telemetry_during_checkpoint_does_not_block_publish_click(
    monkeypatch,
) -> None:
    publisher = BaijiahaoPublisher()
    publisher._online_rules_enabled = True
    publisher._online_page_rules = load_baijiahao_page_rules(version="2026-12-06.10")
    publisher._body_write_result = SimpleNamespace(strategy="trusted_html_paste")
    bound_url = "https://baijiahao.baidu.com/builder/rc/edit?type=news&article_id=draft-1"
    article_url = "https://baijiahao.baidu.com/s?id=1880725322464123451"
    publisher._online_native_body_route = bound_url

    async def click(*, trial: bool = False, **_kwargs: object) -> None:
        if not trial:
            page.url = article_url

    button = SimpleNamespace(
        count=AsyncMock(return_value=1),
        is_visible=AsyncMock(return_value=True),
        is_enabled=AsyncMock(return_value=True),
        inner_text=AsyncMock(return_value="发布"),
        click=AsyncMock(side_effect=click),
    )
    page, listeners = _baijia_checkpoint_request_page(button, bound_url)

    async def recheck(_page: object) -> None:
        assert listeners == {}

    async def on_step(_message: str, _state: str) -> None:
        _emit_baijia_request(listeners, "https://xlab.baidu.com")

    monkeypatch.setattr(baijiahao.bk, "wait_visible", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(publisher, "_assert_online_subject", AsyncMock())
    monkeypatch.setattr(publisher, "_recheck_online_body_before_submit", recheck)
    monkeypatch.setattr(publisher, "_click_publish_confirmation_once", AsyncMock(return_value=False))
    monkeypatch.setattr(publisher, "classify_post_submit_navigation", AsyncMock(return_value="article"))
    monkeypatch.setattr(baijiahao.asyncio, "sleep", AsyncMock())

    result = await publisher._click_publish_and_extract(page, on_step)

    assert result == article_url
    assert publisher._publish_api_watcher is not None  # noqa: SLF001
    assert not publisher._publish_api_watcher.submit_request_seen.is_set()  # noqa: SLF001
    assert button.click.await_count == 2
    assert button.click.await_args_list[0].kwargs == {"timeout": 5000, "trial": True}
    assert button.click.await_args_list[1].kwargs == {"timeout": 5000}
    assert listeners == {}


@pytest.mark.asyncio
async def test_baijia_platform_write_during_checkpoint_blocks_final_click(
    monkeypatch,
) -> None:
    publisher = BaijiahaoPublisher()
    publisher._online_rules_enabled = True
    publisher._online_page_rules = load_baijiahao_page_rules(version="2026-12-06.10")
    publisher._body_write_result = SimpleNamespace(strategy="trusted_html_paste")
    bound_url = "https://baijiahao.baidu.com/builder/rc/edit?type=news&article_id=draft-1"
    publisher._online_native_body_route = bound_url
    button = SimpleNamespace(
        count=AsyncMock(return_value=1),
        is_visible=AsyncMock(return_value=True),
        is_enabled=AsyncMock(return_value=True),
        inner_text=AsyncMock(return_value="发布"),
        click=AsyncMock(),
    )
    page, listeners = _baijia_checkpoint_request_page(button, bound_url)

    async def on_step(_message: str, _state: str) -> None:
        _emit_baijia_request(
            listeners, "https://baijiahao.baidu.com/pcui/article/publish",
        )

    monkeypatch.setattr(baijiahao.bk, "wait_visible", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(publisher, "_assert_online_subject", AsyncMock())
    monkeypatch.setattr(publisher, "_recheck_online_body_before_submit", AsyncMock())

    with pytest.raises(
        UnknownError,
        match="百家号提交检查点期间已有平台写请求，已阻止最终点击",
    ):
        await publisher._click_publish_and_extract(page, on_step)

    assert publisher._publish_api_watcher is not None  # noqa: SLF001
    assert publisher._publish_api_watcher.submit_request_seen.is_set()  # noqa: SLF001
    button.click.assert_awaited_once_with(timeout=5000, trial=True)
    assert listeners == {}


@pytest.mark.asyncio
@pytest.mark.parametrize("loaded_kind", ["article", None])
async def test_baijiahao_desktop_first_submit_request_never_clicks_confirmation(
    monkeypatch, loaded_kind,
) -> None:
    publisher = BaijiahaoPublisher()
    publisher._expected_submit_title = "verified sample title"  # noqa: SLF001
    steps: list[str] = []
    click_count = 0
    listeners: list[object] = []

    async def on_step(_message: str, state: str) -> None:
        steps.append(state)

    async def click(*, trial: bool = False, **_kwargs) -> None:
        nonlocal click_count
        if trial:
            return
        click_count += 1
        for listener in listeners:
            listener(SimpleNamespace(
                method="POST", url="https://baijiahao.baidu.com/builder/rc/article/submit"
            ))

    button = SimpleNamespace(
        count=AsyncMock(return_value=1),
        is_visible=AsyncMock(return_value=True),
        is_enabled=AsyncMock(return_value=True),
        inner_text=AsyncMock(return_value="发布"),
        click=click,
    )
    page = SimpleNamespace(
        locator=lambda _selector: button,
        on=lambda _name, listener: listeners.append(listener),
        remove_listener=lambda _name, listener: listeners.remove(listener),
        url="https://baijiahao.baidu.com/s?id=1880725322464123451",
    )
    confirmation = AsyncMock(side_effect=AssertionError("must not click twice"))
    monkeypatch.setattr(publisher, "_click_publish_confirmation_once", confirmation)
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(publisher, "_captcha_present", AsyncMock(return_value=False))
    monkeypatch.setattr(baijiahao.bk, "wait_visible", AsyncMock())
    monkeypatch.setattr(baijiahao.bk, "eval_script", AsyncMock(return_value=""))
    loaded = AsyncMock(return_value=loaded_kind)
    monkeypatch.setattr(baijiahao.bk, "classify_loaded_article_page", loaded)
    monkeypatch.setattr(baijiahao.asyncio, "sleep", AsyncMock())
    ticks = iter((0.0, 1.0, 46.0))
    monkeypatch.setattr(
        baijiahao.asyncio, "get_event_loop",
        lambda: SimpleNamespace(time=lambda: next(ticks)),
    )

    if loaded_kind is None:
        with pytest.raises(UnknownError, match="结果未知"):
            await publisher._click_publish_and_extract(  # noqa: SLF001
                page, on_step, desktop_execution=True,
            )
    else:
        result = await publisher._click_publish_and_extract(  # noqa: SLF001
            page, on_step, desktop_execution=True,
        )
        assert result == page.url

    assert click_count == 1
    assert steps == ["final_submit_started"]
    assert listeners == []
    confirmation.assert_not_awaited()
    loaded.assert_awaited_once_with(page, "verified sample title", "baijiahao")


@pytest.mark.asyncio
@pytest.mark.parametrize("strict_submit", [False, True])
async def test_baijiahao_strict_submit_returns_on_accepted_review_page(
    monkeypatch, strict_submit: bool,
) -> None:
    publisher = BaijiahaoPublisher()
    publisher._expected_submit_title = "测试标题"
    listeners: dict[str, list[object]] = {}
    clicks = 0

    def on(event: str, callback: object) -> None:
        listeners.setdefault(event, []).append(callback)

    def remove_listener(event: str, callback: object) -> None:
        listeners[event].remove(callback)
        if not listeners[event]:
            del listeners[event]

    async def dispatch() -> None:
        nonlocal clicks
        clicks += 1
        request = SimpleNamespace(
            method="POST",
            url="https://baijiahao.baidu.com/pcui/article/publish",
            post_data=None,
        )
        for callback in tuple(listeners.get("request", ())):
            callback(request)
        page.url = "https://baijiahao.baidu.com/builder/rc/clue?type=news"
        response = SimpleNamespace(
            status=200,
            request=request,
            json=AsyncMock(return_value={"errno": 0}),
        )
        for callback in tuple(listeners.get("response", ())):
            callback(response)

    async def click(*, trial: bool = False, **_kwargs: object) -> None:
        if not trial:
            await dispatch()

    button = SimpleNamespace(
        count=AsyncMock(return_value=1),
        is_visible=AsyncMock(return_value=True),
        is_enabled=AsyncMock(return_value=True),
        inner_text=AsyncMock(return_value="发布"),
        click=click,
    )

    async def evaluate(script: str, *_args: object) -> object:
        if script == baijiahao._POST_SUBMIT_GUARD_JS:
            return {"ready": True, "login": False, "captcha": False}
        if script == baijiahao._REJECTION_JS:
            return ""
        if script == baijiahao._BAIJIA_POST_SUBMIT_SURFACE_JS:
            return {"articleLink": "absent", "statusMarker": "reviewing"}
        raise AssertionError("unexpected direct page evaluation")

    page = SimpleNamespace(
        url="https://baijiahao.baidu.com/builder/rc/edit?type=news",
        locator=lambda _selector: button,
        on=on,
        remove_listener=remove_listener,
        evaluate=evaluate,
    )

    async def eval_script(
        _page: object,
        _expr: str | None,
        *,
        default: object,
        _func: str | None = None,
        _arg: object = None,
    ) -> object:
        del _page, _expr, _arg
        if _func == baijiahao._MARK_EXISTING_SUCCESS_MODAL_JS:
            return True
        if _func == baijiahao._PUBLISH_CLICK_JS:
            await dispatch()
            return True
        if _func == baijiahao._REJECTION_JS:
            return ""
        if _func == baijiahao._NEW_SUCCESS_MODAL_JS:
            return {"ok": False, "href": ""}
        if _func == baijiahao._SUCCESS_TEXT_JS:
            return True
        return default

    monkeypatch.setattr(baijiahao.bk, "wait_visible", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(publisher, "_captcha_present", AsyncMock(return_value=False))
    monkeypatch.setattr(baijiahao.bk, "eval_script", eval_script)
    monkeypatch.setattr(baijiahao.asyncio, "sleep", AsyncMock())

    assert await publisher._click_publish_and_extract(  # noqa: SLF001
        page, AsyncMock(), desktop_execution=strict_submit,
    ) == ""
    assert publisher._submission_receipt == "publish_api_accepted"
    assert clicks == 1
    assert listeners == {}


@pytest.mark.asyncio
async def test_baijiahao_desktop_request_during_confirmation_checkpoint_stops_click() -> None:
    publisher = BaijiahaoPublisher()
    request_seen = asyncio.Event()
    clicked = AsyncMock()
    button = SimpleNamespace(count=AsyncMock(return_value=1), click=clicked)
    panel = SimpleNamespace(
        is_visible=AsyncMock(return_value=True),
        get_by_role=lambda *_args, **_kwargs: button,
    )
    page = SimpleNamespace(locator=lambda _selector: SimpleNamespace(all=AsyncMock(return_value=[panel])))
    steps: list[str] = []

    async def on_step(_message: str, state: str) -> None:
        steps.append(state)
        request_seen.set()

    result = await publisher._click_publish_confirmation_once(  # noqa: SLF001
        page, on_step, timeout=1.0, desktop_execution=True,
        submit_request_seen=request_seen,
    )

    assert result is False
    assert steps == ["final_submit_continuation"]
    clicked.assert_not_awaited()


@pytest.mark.asyncio
async def test_baijiahao_desktop_unique_confirmation_clicks_once() -> None:
    publisher = BaijiahaoPublisher()
    request_seen = asyncio.Event()
    click = AsyncMock()
    button = SimpleNamespace(count=AsyncMock(return_value=1), click=click)
    names: list[object] = []

    def get_button(role, *, name):
        assert role == "button"
        names.append(name)
        return button

    panel = SimpleNamespace(is_visible=AsyncMock(return_value=True), get_by_role=get_button)
    page = SimpleNamespace(locator=lambda _selector: SimpleNamespace(all=AsyncMock(return_value=[panel])))
    steps: list[str] = []

    async def on_step(_message: str, state: str) -> None:
        steps.append(state)

    result = await publisher._click_publish_confirmation_once(  # noqa: SLF001
        page, on_step, timeout=1.0, desktop_execution=True,
        submit_request_seen=request_seen,
    )

    assert result is True
    assert steps == ["final_submit_continuation"]
    click.assert_awaited_once_with(timeout=6000)
    assert len(names) == 1
    assert names[0].fullmatch("发布") is None
    assert names[0].fullmatch("确认发布") is not None


def test_baijiahao_confirmation_selector_excludes_bare_confirm_labels() -> None:
    source = baijiahao._MARK_PUBLISH_CONFIRM_JS  # noqa: SLF001

    assert "'确认发布'" in source
    assert "'继续发布'" in source
    assert "'确定发布'" in source
    assert "'确认'" not in source
    assert "'确定'" not in source


@pytest.mark.asyncio
async def test_baijiahao_body_uses_one_write_without_draft_action(
    monkeypatch,
) -> None:
    publisher = BaijiahaoPublisher()
    captured: dict[str, object] = {}
    rendered_html: dict[str, str] = {}
    editor = SimpleNamespace(root=object(), selector='[data-geo-baijiahao-body="1"]')

    async def resolve(_page: object, timeout: float) -> object:
        assert timeout == 15.0
        return editor

    async def execute(**kwargs: object) -> baijiahao.bk.BodyWriteResult:
        captured.update(kwargs)
        rendered_html["html"] = kwargs["strategies"][0].render(kwargs["authoritative_source"])
        structure = baijiahao.bk.summarize_html_structure(_RICH_BODY)
        return baijiahao.bk.BodyWriteResult(
            strategy="ueditor_official",
            capability="rich",
            expected_structure=structure,
            actual_structure=baijiahao.bk.StructureSummary(),
            text_coverage=0.0,
            format_preserved=False,
            dispatched=True,
            draft_reloaded=False,
            reason="write_dispatched",
        )

    monkeypatch.setattr(publisher, "_resolve_ueditor_frame", resolve)
    monkeypatch.setattr(baijiahao.bk, "execute_body_write_repair", execute)
    async def read_model(_page, _expr, *, default, _func, _arg):
        return rendered_html.get("html") if _func == baijiahao._READ_UEDITOR_MODEL_HTML_JS else default

    monkeypatch.setattr(baijiahao.bk, "eval_script", read_model)

    async def readback(read_html, expected_html, **_kwargs):
        assert await read_html() == rendered_html["html"]
        return baijiahao.bk.BodyTextReadback(
            True, True, baijiahao.bk.summarize_html_structure(expected_html),
        )

    monkeypatch.setattr(
        baijiahao.bk, "wait_full_editor_text",
        readback,
    )

    await publisher._fill_body(  # noqa: SLF001
        object(),
        Article(title="百家号格式修复测试", content="## 标题\n\n这是足够长的 **正文**。"),
    )

    assert set(captured) == {"authoritative_source", "capability", "strategies"}
    assert captured["capability"] == "rich"
    assert [path.strategy for path in captured["strategies"]] == [  # type: ignore[union-attr]
        "ueditor_official",
    ]
    assert publisher._body_write_result is not None  # noqa: SLF001
    assert publisher._body_write_result.draft_reloaded is False  # noqa: SLF001


@pytest.mark.asyncio
async def test_baijiahao_images_upload_once_before_pure_strategy_render(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    editor = SimpleNamespace(root=object(), selector=".view")
    upload = AsyncMock(return_value="https://picproxy.example/image.jpg")
    rendered_html: dict[str, str] = {}
    monkeypatch.setattr(publisher, "_resolve_ueditor_frame", AsyncMock(return_value=editor))
    monkeypatch.setattr(publisher, "_upload_inline_image", upload)

    async def execute(**kwargs):
        assert upload.await_count == 1
        candidates = [path.render(kwargs["authoritative_source"]) for path in kwargs["strategies"]]
        assert len(set(candidates)) == 1
        assert "https://picproxy.example/image.jpg" in candidates[0]
        rendered_html["html"] = candidates[0]
        assert upload.await_count == 1
        return baijiahao.bk.BodyWriteResult(
            strategy="ueditor_official", capability="rich", dispatched=True,
            reason="write_dispatched",
        )

    monkeypatch.setattr(baijiahao.bk, "execute_body_write_repair", execute)
    async def read_model(_page, _expr, *, default, _func, _arg):
        return rendered_html.get("html") if _func == baijiahao._READ_UEDITOR_MODEL_HTML_JS else default

    monkeypatch.setattr(baijiahao.bk, "eval_script", read_model)

    async def readback(read_html, html, **_kwargs):
        assert await read_html() == rendered_html["html"]
        return baijiahao.bk.BodyTextReadback(
            True, True, baijiahao.bk.summarize_html_structure(html),
        )

    monkeypatch.setattr(
        baijiahao.bk, "wait_full_editor_text",
        readback,
    )
    await publisher._fill_body(
        object(),
        Article(
            title="图片安全测试",
            content="正文\n\n![图](https://origin.example/image.jpg)",
            inline_images={"https://origin.example/image.jpg": "/tmp/image.jpg"},
        ),
    )
    upload.assert_awaited_once_with(editor.root, "/tmp/image.jpg")


@pytest.mark.asyncio
async def test_baijiahao_clear_failure_stops_without_rewriting_or_reupload(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    clear_attempts = 0
    writes = 0

    class Root:
        async def evaluate(self, script, _arg):
            nonlocal clear_attempts, writes
            if script == baijiahao._CLEAR_BODY_JS:
                clear_attempts += 1
                if clear_attempts == 1:
                    raise PlatformDownError("clear failed before text write")
                return True
            raise AssertionError("unexpected editor action")

    root = Root()
    editor = SimpleNamespace(root=root, selector=".view")
    upload = AsyncMock(return_value="https://picproxy.example/image.jpg")
    monkeypatch.setattr(publisher, "_resolve_ueditor_frame", AsyncMock(return_value=editor))
    monkeypatch.setattr(publisher, "_upload_inline_image", upload)
    monkeypatch.setattr(baijiahao.bk, "eval_script", AsyncMock(return_value=False))

    with pytest.raises(PlatformDownError, match="正文写入未确认"):
        await publisher._fill_body(
            object(),
            Article(
                title="图片安全测试", content="正文\n\n![图](https://origin.example/image.jpg)",
                inline_images={"https://origin.example/image.jpg": "/tmp/image.jpg"},
            ),
        )

    assert clear_attempts == 1
    assert writes == 0
    upload.assert_awaited_once_with(root, "/tmp/image.jpg")
    assert publisher._body_write_result is None


@pytest.mark.asyncio
@pytest.mark.parametrize("mapped", (False, True))
async def test_baijiahao_missing_or_failed_image_never_reaches_body_write(
    monkeypatch, mapped: bool
) -> None:
    publisher = BaijiahaoPublisher()
    editor = SimpleNamespace(root=object(), selector=".view")
    upload = AsyncMock(return_value="")
    execute = AsyncMock(side_effect=AssertionError("body write must not start"))
    monkeypatch.setattr(publisher, "_resolve_ueditor_frame", AsyncMock(return_value=editor))
    monkeypatch.setattr(publisher, "_upload_inline_image", upload)
    monkeypatch.setattr(baijiahao.bk, "execute_body_write_repair", execute)
    article = Article(
        title="图片安全测试",
        content="正文\n\n![图](https://origin.example/image.jpg)",
        inline_images={"https://origin.example/image.jpg": "/tmp/image.jpg"} if mapped else {},
    )

    with pytest.raises(UnknownError if mapped else PlatformDownError):
        await publisher._fill_body(object(), article)

    assert upload.await_count == int(mapped)
    execute.assert_not_awaited()


@pytest.mark.asyncio
async def test_baijiahao_validates_all_image_mappings_before_first_upload(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    upload = AsyncMock(side_effect=AssertionError("no image upload may begin"))
    monkeypatch.setattr(publisher, "_upload_inline_image", upload)
    html = '<p>正文</p><img src="https://origin.example/a.jpg"><img src="https://origin.example/b.jpg">'

    with pytest.raises(PlatformDownError, match="缺少本地文件映射"):
        await publisher._upload_and_rewrite_images(
            SimpleNamespace(root=object()), html,
            {"https://origin.example/a.jpg": "/tmp/a.jpg"},
        )

    upload.assert_not_awaited()


class _RepairRoot:
    def __init__(self, outcomes: dict[str, str]) -> None:
        self.outcomes = outcomes
        self.html = ""
        self.writes: list[str] = []

    async def evaluate(self, script: str, arg: object = None) -> object:
        if script == baijiahao._CLEAR_BODY_JS:  # noqa: SLF001
            self.html = ""
            return True
        if script == baijiahao._READ_BODY_HTML_JS:  # noqa: SLF001
            return self.html
        if script == baijiahao._PASTE_BODY_HTML_JS:  # noqa: SLF001
            strategy = "html_only_paste"
        elif script == baijiahao._DOM_INPUT_BODY_JS:  # noqa: SLF001
            strategy = "dom_input_html"
        else:
            raise AssertionError(f"unexpected repair script: {script[:40]}")
        self.writes.append(strategy)
        outcome = self.outcomes.get(strategy, "success")
        if outcome == "fail":
            return False
        payload = arg["html"]  # type: ignore[index]
        self.html = (
            "<p>只写入部分正文</p>" if outcome == "partial" else
            "<p>" + baijiahao.bk.normalized_html_visible_text(str(payload))[:8] + "</p>"
            if outcome == "prefix" else str(payload)
        )
        return True


async def _run_direct_body_repair(
    monkeypatch: pytest.MonkeyPatch,
    outcomes: dict[str, str],
    root: _RepairRoot | None = None,
    *,
    model_available: bool = True,
    content: str | None = None,
    rendered_html: str | None = None,
    readback_override: str | None = None,
    rules_version: str | None = None,
) -> tuple[BaijiahaoPublisher, _RepairRoot, list[str]]:
    publisher = BaijiahaoPublisher()
    if rules_version:
        publisher._online_page_rules = {"rules_version": rules_version}
    root = root or _RepairRoot(outcomes)
    editor = SimpleNamespace(
        root=root, selector='[data-geo-baijiahao-body="1"]'
    )
    if rendered_html is not None:
        monkeypatch.setattr(
            baijiahao, "render_publish_body_html",
            AsyncMock(return_value=rendered_html),
        )
        publisher._upload_and_rewrite_images = AsyncMock(
            side_effect=lambda _editor, html, _images: html,
        )
    events: list[str] = []

    class Page:
        async def reload(self, **kwargs: object) -> None:
            raise AssertionError("body repair must not reload a draft")

    async def resolve(*_args: object, **_kwargs: object) -> object:
        return editor

    async def eval_script(
        _page: object,
        _expr: str | None,
        *,
        default: object,
        _func: str | None = None,
        _arg: object = None,
    ) -> object:
        del default
        if _func == baijiahao._UEDITOR_OFFICIAL_CLEAR_JS:  # noqa: SLF001
            return False
        if _func == baijiahao._UEDITOR_OFFICIAL_WRITE_JS:  # noqa: SLF001
            root.writes.append("ueditor_official")
            outcome = outcomes.get("ueditor_official", "success")
            if outcome == "fail":
                return False
            if outcome == "raise":
                raise RuntimeError("simulated browser call failure")
            root.html = (
                "<p>只写入部分正文</p>"
                if outcome == "partial"
                else "<p>" + baijiahao.bk.normalized_html_visible_text(str(_arg))[:8] + "</p>"
                if outcome == "prefix"
                else str(_arg)
            )
            return True
        if _func == baijiahao._READ_UEDITOR_MODEL_HTML_JS:  # noqa: SLF001
            return (
                readback_override if readback_override is not None else root.html
            ) if model_available else None
        if _func == baijiahao._REPLACE_UEDITOR_MODEL_JS:  # noqa: SLF001
            root.writes.append("ueditor_model_replace")
            root.html = str(_arg)
            return True
        if _func and "location.href" in _func:
            return "ok"  # read-only session reclassification after a failed write
        raise AssertionError("unexpected page evaluation in body repair")

    monkeypatch.setattr(publisher, "_resolve_ueditor_frame", resolve)
    monkeypatch.setattr(baijiahao.bk, "eval_script", eval_script)
    wait_full = baijiahao.bk.wait_full_editor_text

    async def fast_wait(read_html, expected_html, *, timeout_s):
        return await wait_full(read_html, expected_html, timeout_s=min(timeout_s, 0.05))

    monkeypatch.setattr(baijiahao.bk, "wait_full_editor_text", fast_wait)
    await publisher._fill_body(  # noqa: SLF001
        Page(),
        Article(
            title="百家号直接修复路径",
            content=content or "## 结构标题\n\n这是足够长的 **完整正文**，用于验证 UEditor 主路径与 HTML 备用路径。",
        ),
    )
    return publisher, root, events


@pytest.mark.asyncio
async def test_baijiahao_official_failure_stops_without_second_write(
    monkeypatch,
) -> None:
    root = _RepairRoot({"ueditor_official": "fail"})
    with pytest.raises(PlatformDownError, match="正文写入未确认"):
        await _run_direct_body_repair(monkeypatch, root.outcomes, root)
    assert root.writes == ["ueditor_official"]


@pytest.mark.asyncio
async def test_baijiahao_v9_uses_one_native_paste_only_for_proven_shape(monkeypatch) -> None:
    missing = {
        "editor_capability": "ue_missing", "frame_count": 1,
        "editor_instance_count": 0, "editor_body_candidate_count": 1,
    }
    monkeypatch.setattr(baijiahao, "_wait_for_ueditor_write_state", AsyncMock(return_value=missing))
    monkeypatch.setattr(
        baijiahao, "_model_lifecycle_failure_substage",
        lambda _seen: "baijia_model_v2_absent_all_stages",
    )
    shape = {
        "route_query": "type_news", "edui_count": "1", "iframe_count": "1",
        "body_count": "1", "body_writable": "yes", "top_other_editables": "0",
        "parent_ue": "absent", "parent_v2": "absent",
        "child_ue": "absent", "child_v2": "absent", "bound_instances": "0",
    }
    monkeypatch.setattr(baijiahao, "_probe_baijia_editor_shape", AsyncMock(return_value=shape))
    paste = AsyncMock()
    monkeypatch.setattr(BaijiahaoPublisher, "_fill_body_trusted_paste", paste)
    root = _RepairRoot({})
    await _run_direct_body_repair(
        monkeypatch, {}, root, rules_version="2026-12-06.9",
    )
    paste.assert_awaited_once()
    assert root.writes == []


@pytest.mark.asyncio
async def test_baijiahao_missing_ue_stops_before_any_body_write(monkeypatch) -> None:
    monkeypatch.setattr(baijiahao, "_wait_for_ueditor_write_state", AsyncMock(return_value={
        "editor_capability": "ue_missing", "frame_count": 1,
        "editor_instance_count": 0, "editor_body_candidate_count": 1,
    }))
    root = _RepairRoot({})
    with pytest.raises(PlatformDownError, match="编辑器模型未就绪"):
        await _run_direct_body_repair(monkeypatch, {}, root)
    assert root.writes == []


@pytest.mark.asyncio
async def test_baijiahao_model_ready_after_one_bounded_recheck(monkeypatch) -> None:
    probe = AsyncMock(side_effect=[
        {"editor_capability": "ue_missing", "frame_count": 1,
         "editor_instance_count": 0, "editor_body_candidate_count": 1},
        {"editor_capability": "instance_write_ready", "frame_count": 1,
         "editor_instance_count": 1, "editor_body_candidate_count": 1},
    ])
    monkeypatch.setattr(baijiahao, "_probe_ueditor_write_state", probe)
    result = await baijiahao._wait_for_ueditor_write_state(
        object(), SimpleNamespace(root=object(), selector="body.view")
    )
    assert result["editor_capability"] == "instance_write_ready"
    assert probe.await_count == 2


@pytest.mark.asyncio
async def test_baijiahao_late_model_uses_one_official_write(monkeypatch) -> None:
    missing = {"editor_capability": "ue_missing", "frame_count": 1,
               "editor_instance_count": 0, "editor_body_candidate_count": 1}
    ready = {"editor_capability": "instance_write_ready", "frame_count": 1,
             "editor_instance_count": 1, "editor_body_candidate_count": 1}
    monkeypatch.setattr(
        baijiahao, "_probe_ueditor_write_state",
        AsyncMock(side_effect=[missing, ready, ready]),
    )
    publisher, root, _ = await _run_direct_body_repair(monkeypatch, {})
    assert root.writes == ["ueditor_official"]
    assert publisher._body_write_result.strategy == "ueditor_official"


@pytest.mark.asyncio
@pytest.mark.parametrize("version", ["2026-12-06.3", "2026-12-06.4"])
async def test_baijiahao_long_wait_rechecks_until_model_then_writes_once(monkeypatch, version) -> None:
    missing = {"editor_capability": "ue_missing", "frame_count": 1,
               "editor_instance_count": 0, "editor_body_candidate_count": 1}
    ready = {"editor_capability": "v2_bound_write_ready", "frame_count": 1,
             "editor_instance_count": 1, "editor_body_candidate_count": 1}
    probe = AsyncMock(side_effect=[missing, missing, ready, ready])
    monkeypatch.setattr(baijiahao, "_probe_ueditor_write_state", probe)
    publisher, root, _ = await _run_direct_body_repair(
        monkeypatch, {}, rules_version=version,
    )
    assert root.writes == ["ueditor_official"]
    assert publisher._body_write_result.strategy == "ueditor_official"
    assert probe.await_count == 4


@pytest.mark.asyncio
async def test_baijiahao_long_wait_keeps_probing_legacy_until_bound_v2(monkeypatch) -> None:
    legacy = {"editor_capability": "instance_write_ready", "frame_count": 1,
              "editor_instance_count": 1, "editor_body_candidate_count": 1}
    ready = {"editor_capability": "v2_bound_write_ready", "frame_count": 1,
             "editor_instance_count": 1, "editor_body_candidate_count": 1}
    probe = AsyncMock(side_effect=[legacy, ready])
    monkeypatch.setattr(baijiahao, "_probe_ueditor_write_state", probe)
    result = await baijiahao._wait_for_ueditor_write_state(
        object(), SimpleNamespace(root=object(), selector="body.view"),
        timeout_s=1.0, require_v2=True,
    )
    assert result == ready
    assert probe.await_count == 2


@pytest.mark.asyncio
@pytest.mark.parametrize("version", ["2026-12-06.3", "2026-12-06.4"])
async def test_baijiahao_long_wait_timeout_never_writes(monkeypatch, version) -> None:
    missing = {"editor_capability": "ue_missing", "frame_count": 1,
               "editor_instance_count": 0, "editor_body_candidate_count": 1}
    wait = AsyncMock(return_value=missing)
    monkeypatch.setattr(baijiahao, "_wait_for_ueditor_write_state", wait)
    diagnostics = []
    monkeypatch.setattr(
        baijiahao._log, "warning",
        lambda *_a, **kw: diagnostics.append(kw["extra"]["fields"]),
    )
    root = _RepairRoot({})
    trace = baijiahao.bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="编辑器模型未唯一就绪"):
            await _run_direct_body_repair(
                monkeypatch, {}, root, rules_version=version,
            )
        assert trace.failure_substage == "baijia_body_model_wait_timeout"
    finally:
        baijiahao.bk.clear_pre_submit_trace()
    assert wait.await_args.kwargs == {"timeout_s": 15.0, "require_v2": True}
    assert root.writes == []
    assert diagnostics == [{
        "platform": "baijiahao", "failure_phase": "body_write",
        "body_write_substage": "model_wait_unready", **missing,
    }]


@pytest.mark.asyncio
@pytest.mark.parametrize("version", ["2026-12-06.3", "2026-12-06.4"])
async def test_baijiahao_long_wait_rejects_unbound_legacy_model(monkeypatch, version) -> None:
    legacy = {"editor_capability": "instance_write_ready", "frame_count": 1,
              "editor_instance_count": 1, "editor_body_candidate_count": 1}
    monkeypatch.setattr(
        baijiahao, "_wait_for_ueditor_write_state", AsyncMock(return_value=legacy),
    )
    root = _RepairRoot({})
    with pytest.raises(PlatformDownError, match="编辑器模型未唯一就绪"):
        await _run_direct_body_repair(
            monkeypatch, {}, root, rules_version=version,
        )
    assert root.writes == []


@pytest.mark.asyncio
async def test_baijiahao_model_wait_is_bounded_without_write(monkeypatch) -> None:
    missing = {"editor_capability": "ue_missing", "frame_count": 1,
               "editor_instance_count": 0, "editor_body_candidate_count": 1}
    probe = AsyncMock(return_value=missing)
    monkeypatch.setattr(baijiahao, "_probe_ueditor_write_state", probe)
    result = await baijiahao._wait_for_ueditor_write_state(
        object(), SimpleNamespace(root=object(), selector="body.view"), timeout_s=0.05,
    )
    assert result == missing
    assert probe.await_count <= 2


@pytest.mark.asyncio
async def test_baijiahao_single_focus_reprobes_before_one_model_write(monkeypatch) -> None:
    missing = {"editor_capability": "ue_missing", "frame_count": 1,
               "editor_instance_count": 0, "editor_body_candidate_count": 1}
    ready = {"editor_capability": "v2_bound_write_ready", "frame_count": 1,
             "editor_instance_count": 1, "editor_body_candidate_count": 1}
    waiter = AsyncMock(side_effect=[missing, ready])
    monkeypatch.setattr(baijiahao, "_wait_for_ueditor_write_state", waiter)
    monkeypatch.setattr(baijiahao, "_probe_ueditor_write_state", AsyncMock(return_value=ready))
    root = _RepairRoot({})
    click = AsyncMock()
    root.locator = lambda _selector: SimpleNamespace(click=click)
    publisher, root, _ = await _run_direct_body_repair(
        monkeypatch, {}, root, rules_version="2026-12-06.5",
    )
    click.assert_awaited_once_with(timeout=5000)
    assert waiter.await_count == 2
    assert waiter.await_args_list[0].kwargs == {"timeout_s": 15.0, "require_v2": True}
    assert waiter.await_args_list[1].kwargs == {"timeout_s": 5.0, "require_v2": True}
    assert root.writes == ["ueditor_official"]
    assert publisher._body_write_result.strategy == "ueditor_official"


@pytest.mark.asyncio
async def test_baijiahao_single_focus_still_unbound_stops_before_body_write(monkeypatch) -> None:
    unbound = {"editor_capability": "v2_unbound", "frame_count": 1,
               "editor_instance_count": 0, "editor_body_candidate_count": 1}
    waiter = AsyncMock(return_value=unbound)
    monkeypatch.setattr(baijiahao, "_wait_for_ueditor_write_state", waiter)
    root = _RepairRoot({})
    click = AsyncMock()
    root.locator = lambda _selector: SimpleNamespace(click=click)
    trace = baijiahao.bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="编辑器模型未唯一就绪"):
            await _run_direct_body_repair(
                monkeypatch, {}, root, rules_version="2026-12-06.5",
            )
        assert trace.failure_substage == "baijia_model_v2_unbound"
    finally:
        baijiahao.bk.clear_pre_submit_trace()
    click.assert_awaited_once_with(timeout=5000)
    assert waiter.await_count == 2
    assert root.writes == []


@pytest.mark.asyncio
@pytest.mark.parametrize(("window_location", "expected_substage"), [
    ("child_v2_only", "baijia_model_child_v2_only"),
    ("parent_v2_late", "baijia_model_parent_v2_late"),
    ("child_probe_unavailable", "baijia_model_child_probe_unavailable"),
    ("both_missing", "baijia_model_ue_missing"),
])
async def test_baijiahao_window_origin_probe_never_writes(
    monkeypatch, window_location, expected_substage,
) -> None:
    missing = {"editor_capability": "ue_missing", "frame_count": 1,
               "editor_instance_count": 0, "editor_body_candidate_count": 1}
    monkeypatch.setattr(
        baijiahao, "_wait_for_ueditor_write_state", AsyncMock(return_value=missing),
    )
    probe = AsyncMock(return_value=window_location)
    monkeypatch.setattr(baijiahao, "_probe_ueditor_model_window", probe)
    root = _RepairRoot({})
    click = AsyncMock()
    root.locator = lambda _selector: SimpleNamespace(click=click)
    trace = baijiahao.bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="编辑器模型未唯一就绪"):
            await _run_direct_body_repair(
                monkeypatch, {}, root, rules_version="2026-12-06.6",
            )
        assert trace.failure_substage == expected_substage
    finally:
        baijiahao.bk.clear_pre_submit_trace()
    click.assert_awaited_once_with(timeout=5000)
    probe.assert_awaited_once()
    assert root.writes == []


@pytest.mark.parametrize(("samples", "expected"), [
    (("both_missing", "both_missing", "both_missing"), "baijia_model_lifecycle_unconfirmed"),
    (("parent_v2_late", "both_missing", "both_missing"), "baijia_model_v2_absent_after_title"),
    (("both_missing", "child_v2_only", "both_missing"), "baijia_model_v2_absent_after_cover"),
    (("both_missing", "both_missing", "parent_v2_late"), "baijia_model_v2_absent_before_body"),
    (("child_probe_unavailable", "both_missing", "both_missing"), "baijia_model_lifecycle_unconfirmed"),
])
def test_baijiahao_lifecycle_substage_is_fixed(samples, expected) -> None:
    observed = dict(zip(("before_title", "after_title", "after_cover"), samples))
    assert baijiahao._model_lifecycle_failure_substage(observed) == expected


@pytest.mark.parametrize(("before", "after", "expected"), [
    ("missing", "missing", "baijia_model_v2_absent_all_stages"),
    ("unobserved", "missing", "baijia_model_lifecycle_unconfirmed"),
    ("missing", "unobserved", "baijia_model_lifecycle_unconfirmed"),
    ("unobserved", "unobserved", "baijia_model_lifecycle_unconfirmed"),
])
def test_baijiahao_all_stages_requires_observed_pre_and_post_refresh(
    before, after, expected,
) -> None:
    observed = {
        "before_binding_refresh": before,
        "after_binding_refresh": after,
        "before_title": "both_missing",
        "after_title": "both_missing",
        "after_cover": "both_missing",
    }
    assert baijiahao._model_lifecycle_failure_substage(observed) == expected


def test_baijiahao_ready_before_refresh_missing_after_is_fixed() -> None:
    observed = {
        "before_binding_refresh": "ready",
        "after_binding_refresh": "missing",
        "before_title": "both_missing",
        "after_title": "both_missing",
        "after_cover": "both_missing",
    }
    assert baijiahao._model_lifecycle_failure_substage(observed) == (
        "baijia_model_v2_absent_after_refresh"
    )
    observed["before_binding_refresh"] = "unobserved"
    assert baijiahao._model_lifecycle_failure_substage(observed) == (
        "baijia_model_lifecycle_unconfirmed"
    )


@pytest.mark.asyncio
async def test_baijiahao_binding_snapshot_uses_only_fixed_states(monkeypatch) -> None:
    observer = AsyncMock(side_effect=["ready", "missing", "unknown", None])
    monkeypatch.setattr(baijiahao.bk, "eval_script", observer)
    states = [
        await baijiahao._probe_ueditor_binding_snapshot(object())
        for _ in range(4)
    ]
    assert states == ["ready", "missing", "unobserved", "unobserved"]


@pytest.mark.asyncio
async def test_baijiahao_lifecycle_probe_is_readonly_and_version_scoped(monkeypatch) -> None:
    probe = AsyncMock(side_effect=["both_missing", "child_v2_only", "both_missing"])
    monkeypatch.setattr(baijiahao, "_probe_ueditor_model_window", probe)
    publisher = BaijiahaoPublisher()
    publisher._online_page_rules = {"rules_version": "2026-12-06.6"}
    await publisher._observe_model_lifecycle(object(), "before_title")
    probe.assert_not_awaited()
    publisher._online_page_rules = {"rules_version": "2026-12-06.7"}
    for point in ("before_title", "after_title", "after_cover"):
        await publisher._observe_model_lifecycle(object(), point)
    assert publisher._model_lifecycle == {
        "before_title": "both_missing", "after_title": "child_v2_only",
        "after_cover": "both_missing",
    }
    assert probe.await_count == 3


@pytest.mark.asyncio
async def test_baijiahao_lifecycle_failure_stops_before_any_body_write(monkeypatch) -> None:
    missing = {"editor_capability": "ue_missing", "frame_count": 1,
               "editor_instance_count": 0, "editor_body_candidate_count": 1}
    monkeypatch.setattr(
        baijiahao, "_wait_for_ueditor_write_state", AsyncMock(return_value=missing)
    )
    monkeypatch.setattr(
        baijiahao, "_probe_ueditor_model_window", AsyncMock(return_value="both_missing")
    )
    root = _RepairRoot({})
    root.locator = lambda _selector: SimpleNamespace(click=AsyncMock())
    trace = baijiahao.bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="编辑器模型未唯一就绪"):
            await _run_direct_body_repair(
                monkeypatch, {}, root, rules_version="2026-12-06.7",
            )
        assert trace.failure_substage == "baijia_model_lifecycle_unconfirmed"
    finally:
        baijiahao.bk.clear_pre_submit_trace()
    assert root.writes == []


@pytest.mark.parametrize(("observation", "substage"), [
    ({"frame_count": 2, "editor_body_candidate_count": 1, "editor_capability": "api_missing"}, "baijia_model_frame_ambiguous"),
    ({"frame_count": 1, "editor_body_candidate_count": 2, "editor_capability": "api_missing"}, "baijia_model_body_ambiguous"),
    ({"frame_count": 1, "editor_body_candidate_count": 1, "editor_capability": "probe_unavailable"}, "baijia_model_probe_unavailable"),
    ({"frame_count": 1, "editor_body_candidate_count": 1, "editor_capability": "ue_missing"}, "baijia_model_ue_missing"),
    ({"frame_count": 1, "editor_body_candidate_count": 1, "editor_capability": "api_missing"}, "baijia_model_api_missing"),
    ({"frame_count": 1, "editor_body_candidate_count": 1, "editor_capability": "v2_unbound"}, "baijia_model_v2_unbound"),
    ({"frame_count": 1, "editor_body_candidate_count": 1, "editor_capability": "instance_write_ready"}, "baijia_model_legacy_only"),
])
def test_baijiahao_model_failure_is_fixed_substage(observation, substage) -> None:
    assert baijiahao._model_failure_substage(observation) == substage


@pytest.mark.asyncio
async def test_baijiahao_missing_model_never_tries_clipboard_or_official(monkeypatch) -> None:
    monkeypatch.setattr(baijiahao, "_wait_for_ueditor_write_state", AsyncMock(return_value={
        "editor_capability": "ue_missing", "frame_count": 1,
        "editor_instance_count": 0, "editor_body_candidate_count": 1,
    }))
    root = _RepairRoot({"html_only_paste": "fail"})
    with pytest.raises(PlatformDownError, match="编辑器模型未就绪"):
        await _run_direct_body_repair(monkeypatch, root.outcomes, root)
    assert root.writes == []


@pytest.mark.asyncio
async def test_baijiahao_ambiguous_body_target_keeps_official_path(
    monkeypatch,
) -> None:
    monkeypatch.setattr(
        baijiahao, "_probe_ueditor_write_state",
        AsyncMock(return_value={
            "editor_capability": "ue_missing", "frame_count": 1,
            "editor_instance_count": 0, "editor_body_candidate_count": 2,
        }),
    )
    root = _RepairRoot({"ueditor_official": "fail"})
    with pytest.raises(PlatformDownError, match="正文写入未确认"):
        await _run_direct_body_repair(monkeypatch, root.outcomes, root)

    assert root.writes == ["ueditor_official"]


@pytest.mark.asyncio
async def test_baijiahao_empty_body_is_pre_submit_validation_not_format_repair(
    monkeypatch,
) -> None:
    publisher = BaijiahaoPublisher()
    monkeypatch.setattr(
        publisher, "_resolve_ueditor_frame",
        AsyncMock(return_value=SimpleNamespace(root=object(), selector="body.view")),
    )
    renderer = AsyncMock(side_effect=AssertionError("empty body reached renderer"))
    monkeypatch.setattr(baijiahao, "render_publish_body_html", renderer)
    with pytest.raises(ContentRejectedError, match="正文为空"):
        await publisher._fill_body(object(), Article(title="标题", content="  "))
    renderer.assert_not_awaited()


@pytest.mark.asyncio
async def test_baijiahao_body_write_probe_reads_only_capabilities_and_bounded_counts(
    monkeypatch,
) -> None:
    class Root:
        async def evaluate(self, script, selector):
            assert script == "selector => document.querySelectorAll(selector).length"
            assert selector == "body.view"
            return 2

    async def evaluate(_page, _selector, *, default, _func, _arg):
        assert _func == baijiahao._UE_WRITE_CAPABILITY_JS
        assert "getEditor(" not in _func
        assert "textContent" not in _func
        return ["instance_write_ready", 99, 3]

    monkeypatch.setattr(baijiahao.bk, "eval_script", evaluate)
    observed = await baijiahao._probe_ueditor_write_state(
        object(), SimpleNamespace(root=Root(), selector="body.view")
    )
    assert observed == {
        "editor_capability": "instance_write_ready",
        "frame_count": 64,
        "editor_instance_count": 3,
        "editor_body_candidate_count": 2,
    }


@pytest.mark.asyncio
async def test_baijiahao_unconfirmed_write_logs_only_fixed_safe_diagnostics(
    monkeypatch,
) -> None:
    observed = {
        "editor_capability": "getter_only",
        "frame_count": 1,
        "editor_instance_count": 0,
        "editor_body_candidate_count": 1,
    }
    monkeypatch.setattr(
        baijiahao, "_probe_ueditor_write_state", AsyncMock(return_value=observed)
    )
    logs = []
    monkeypatch.setattr(baijiahao._log, "warning", lambda _message, *, extra: logs.append(extra["fields"]))
    root = _RepairRoot({"ueditor_official": "fail"})
    with pytest.raises(PlatformDownError, match="正文写入未确认"):
        await _run_direct_body_repair(monkeypatch, root.outcomes, root)
    assert root.writes == ["ueditor_official"]
    assert logs == [{
        "platform": "baijiahao", "failure_phase": "body_write",
        "body_write_substage": "ueditor_dispatch_unconfirmed", **observed,
    }]


@pytest.mark.asyncio
async def test_baijiahao_write_exception_logs_class_without_browser_text(
    monkeypatch,
) -> None:
    monkeypatch.setattr(
        baijiahao, "_probe_ueditor_write_state",
        AsyncMock(return_value={
            "editor_capability": "probe_unavailable", "frame_count": 0,
            "editor_instance_count": 0, "editor_body_candidate_count": 0,
        }),
    )
    logs = []
    monkeypatch.setattr(baijiahao._log, "warning", lambda _message, *, extra: logs.append(extra["fields"]))
    root = _RepairRoot({"ueditor_official": "raise"})
    with pytest.raises(PlatformDownError, match="正文写入未确认"):
        await _run_direct_body_repair(monkeypatch, root.outcomes, root)
    assert root.writes == ["ueditor_official"]
    assert logs[0]["body_write_substage"] == "ueditor_dispatch_exception"
    assert logs[0]["error_type"] == "RuntimeError"
    assert "simulated browser call failure" not in str(logs)


@pytest.mark.asyncio
async def test_baijiahao_expired_session_on_body_failure_is_not_platform_down(
    monkeypatch,
) -> None:
    monkeypatch.setattr(
        BaijiahaoPublisher, "_classify_page",
        AsyncMock(return_value=("login", LoginRequiredError("登录已失效"))),
    )
    root = _RepairRoot({"ueditor_official": "fail"})
    with pytest.raises(LoginRequiredError):
        await _run_direct_body_repair(monkeypatch, root.outcomes, root)
    assert root.writes == ["ueditor_official"]


@pytest.mark.asyncio
async def test_baijiahao_body_failure_does_not_call_weak_redirect_a_logout(
    monkeypatch,
) -> None:
    classify = AsyncMock(return_value=("noeditor:public_home", None))
    monkeypatch.setattr(BaijiahaoPublisher, "_classify_page", classify)
    root = _RepairRoot({"ueditor_official": "fail"})
    with pytest.raises(PlatformDownError, match="正文写入未确认"):
        await _run_direct_body_repair(monkeypatch, root.outcomes, root)
    assert root.writes == ["ueditor_official"]
    assert classify.await_args.kwargs == {"strict": False}


@pytest.mark.asyncio
async def test_baijiahao_partial_nonprefix_stops_before_publish(
    monkeypatch,
) -> None:
    outcomes = {
        "ueditor_official": "partial",
        "html_only_paste": "partial",
        "dom_input_html": "partial",
    }
    root = _RepairRoot(outcomes)
    with pytest.raises(PlatformDownError, match="正文未完整进入编辑器"):
        await _run_direct_body_repair(monkeypatch, outcomes, root)
    assert root.writes == ["ueditor_official"]


@pytest.mark.asyncio
async def test_baijiahao_prefix_replaces_model_once(monkeypatch) -> None:
    outcomes = {"ueditor_official": "prefix"}
    publisher, root, _events = await _run_direct_body_repair(monkeypatch, outcomes)
    assert root.writes == ["ueditor_official", "ueditor_model_replace"]
    assert publisher._body_write_result.reason == "editor_text_verified"  # noqa: SLF001
    assert publisher._body_write_result.text_coverage == 1.0  # noqa: SLF001


@pytest.mark.asyncio
async def test_baijiahao_official_write_needs_model_not_only_dom(monkeypatch) -> None:
    root = _RepairRoot({})
    with pytest.raises(PlatformDownError, match="正文未完整进入编辑器"):
        await _run_direct_body_repair(
            monkeypatch, {}, root, model_available=False,
        )
    assert root.writes == ["ueditor_official"]


@pytest.mark.asyncio
async def test_baijiahao_official_result_requires_exact_structure_counts(monkeypatch) -> None:
    original = baijiahao.baijiahao_format.compare_format

    def inexact(expected_html: str, actual_html: str):
        _preserved, expected, _actual = original(expected_html, actual_html)
        return True, expected, replace(expected, text_length=expected.text_length - 1)

    monkeypatch.setattr(baijiahao.baijiahao_format, "compare_format", inexact)
    root = _RepairRoot({})
    with pytest.raises(PlatformDownError, match="正文格式未完整"):
        await _run_direct_body_repair(monkeypatch, {}, root)
    assert root.writes == ["ueditor_official"]


@pytest.mark.asyncio
async def test_baijiahao_format_failure_persists_real_actual_structure(monkeypatch) -> None:
    original = baijiahao.baijiahao_format.compare_format

    def inexact(expected_html: str, actual_html: str):
        _preserved, expected, actual = original(expected_html, actual_html)
        return False, expected, replace(actual, bold=0)

    monkeypatch.setattr(baijiahao.baijiahao_format, "compare_format", inexact)
    trace = baijiahao.bk.start_pre_submit_trace()
    try:
        with pytest.raises(FormatRepairExhaustedError) as raised:
            await _run_direct_body_repair(monkeypatch, {})
        persisted = _format_validation_from_failure(
            raised.value, BaijiahaoPublisher(), "baijiahao",
        )
        assert persisted is not None
        assert persisted.expected_structure["text_length"] > 0
        assert persisted.actual_structure["text_length"] > 0
        assert persisted.actual_structure["heading"] > 0
        assert persisted.actual_structure["bold"] == 0
        assert trace.attempts[-1].actual_structure.text_length > 0
        assert trace.attempts[-1].terminal_stage == "local_validation"
    finally:
        baijiahao.bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_baijiahao_before_submit_recheck_requires_exact_structure(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    publisher._online_expected_body_html = "<p>完整正文</p>"
    monkeypatch.setattr(baijiahao.bk, "eval_script", AsyncMock(return_value="<p>完整正文</p>"))
    monkeypatch.setattr(
        baijiahao.bk, "wait_full_editor_text", AsyncMock(return_value=SimpleNamespace(complete=True))
    )
    expected = baijiahao.bk.StructureSummary(text_length=4)
    actual = baijiahao.bk.StructureSummary(text_length=3)
    monkeypatch.setattr(
        baijiahao.baijiahao_format, "compare_format",
        lambda *_args: (True, expected, actual),
    )
    with pytest.raises(PlatformDownError, match="提交前正文格式回读不一致"):
        await publisher._recheck_online_body_before_submit(object())


async def _run_real_body_write(
    monkeypatch: pytest.MonkeyPatch,
) -> tuple[BaijiahaoPublisher, list[tuple[str, object]]]:
    """Run body repair against a live Chromium editor DOM without saving."""
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        page = await browser.new_page()
        await page.set_content(
            '<iframe id="ueditor_0"></iframe>'
            '<div id="ueditor-body" class="view" contenteditable="true"></div>'
            '<script>const body=document.querySelector("#ueditor-body");'
            'window.UE={instants:{ueditor_0:{getContent(){return body.innerHTML;},'
            'setContent(html){body.innerHTML=html;}}}};</script>'
        )
        publisher = BaijiahaoPublisher()
        active = SimpleNamespace(root=page, selector="#ueditor-body")
        events: list[tuple[str, object]] = []

        async def resolve(_page: object, timeout: float) -> object:
            events.append(("resolve", timeout))
            return active

        class EditorPage:
            async def evaluate(self, script: str, arg: object = None) -> object:
                return await page.evaluate(script, arg)

            async def reload(self, **_kwargs: object) -> None:
                raise AssertionError("body repair must not reload")

        monkeypatch.setattr(publisher, "_resolve_ueditor_frame", resolve)
        async def write_script(_page, _expr, *, default, _func=None, _arg=None):
            if _func == baijiahao._UEDITOR_OFFICIAL_CLEAR_JS:  # noqa: SLF001
                return False
            if _func == baijiahao._UEDITOR_OFFICIAL_WRITE_JS:  # noqa: SLF001
                await page.evaluate(
                    "({selector, html}) => { document.querySelector(selector).innerHTML = html; }",
                    {"selector": "#ueditor-body", "html": _arg},
                )
                return True
            if _func in {
                baijiahao._READ_UEDITOR_MODEL_HTML_JS,  # noqa: SLF001
                baijiahao._REPLACE_UEDITOR_MODEL_JS,  # noqa: SLF001
            }:
                return await page.evaluate(_func, _arg)
            return default

        monkeypatch.setattr(baijiahao.bk, "eval_script", write_script)
        try:
            await publisher._fill_body(  # noqa: SLF001
                EditorPage(),
                Article(title="正文 DOM 测试", content=_DRAFT_RELOAD_MARKDOWN),
            )
        finally:
            await browser.close()
    return publisher, events


@pytest.mark.asyncio
async def test_baijiahao_real_dom_preserves_complete_structure_without_draft_action(
    monkeypatch,
) -> None:
    publisher, events = await _run_real_body_write(monkeypatch)

    result = publisher._body_write_result  # noqa: SLF001
    assert result is not None
    assert result.strategy == "ueditor_official"
    assert result.draft_reloaded is False
    assert result.dispatched is True
    assert result.format_preserved is True
    assert events == [("resolve", 15.0)]


@pytest.mark.asyncio
async def test_baijiahao_get_editor_only_variant_reads_and_replaces_body() -> None:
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
                '<div id="ueditor-body" contenteditable="true">前段</div>'
                '<script>const body=document.querySelector("#ueditor-body");'
                'window.UE={instants:{},getEditor(id){return id==="ueditor_0"?'
                '{getContent(){return body.innerHTML;},setContent(html){body.innerHTML=html;}}:'
                'null;}};</script>'
            )
            assert await page.evaluate(baijiahao._READ_UEDITOR_MODEL_HTML_JS) == "前段"  # noqa: SLF001
            assert await page.evaluate(baijiahao._REPLACE_UEDITOR_MODEL_JS, "<p>完整正文</p>")  # noqa: SLF001
            assert await page.evaluate(baijiahao._READ_UEDITOR_MODEL_HTML_JS) == "<p>完整正文</p>"  # noqa: SLF001
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_baijiahao_prefers_dedicated_ueditor_iframe_before_detector(
    monkeypatch,
) -> None:
    publisher = BaijiahaoPublisher()
    events: list[str] = []
    frame = object()
    editor = SimpleNamespace(root=frame, selector='[data-geo-baijiahao-body="1"]')

    class FrameElement:
        async def content_frame(self) -> object:
            events.append("content-frame")
            return frame

    class Page:
        async def wait_for_selector(self, selector: str, **kwargs: object) -> FrameElement:
            events.append(f"iframe:{selector}")
            return FrameElement()

    async def resolve(_page: object, selectors: object, **kwargs: object) -> object:
        events.append("detector")
        assert selectors == ("body.view",)
        assert kwargs == {"timeout": 0.0, "marker": "data-geo-baijiahao-body"}
        return editor

    monkeypatch.setattr(baijiahao.fk, "resolve_body_editor", resolve)

    assert await publisher._resolve_ueditor_frame(Page(), 3.0) is editor  # noqa: SLF001
    assert events == ["iframe:iframe#ueditor_0", "content-frame", "detector"]


@pytest.mark.asyncio
async def test_baijiahao_detects_ueditor_body_view_in_child_frame(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    child_frame = object()
    editor = SimpleNamespace(
        root=child_frame,
        selector='[data-geo-baijiahao-body="1"]',
        kind="ueditor",
        frame_scope="iframe",
    )

    class Page:
        async def wait_for_selector(self, *_args: object, **_kwargs: object) -> object:
            raise TimeoutError

    async def resolve(_page: object, selectors: object, **kwargs: object) -> object:
        assert selectors == ("body.view",)
        assert kwargs["marker"] == "data-geo-baijiahao-body"
        return editor

    monkeypatch.setattr(baijiahao.fk, "resolve_body_editor", resolve)

    detected = await publisher._resolve_ueditor_frame(Page(), 0.0)  # noqa: SLF001
    assert detected is editor
    assert detected.root is child_frame
    assert detected.kind == "ueditor"


@pytest.mark.asyncio
@pytest.mark.parametrize("unsafe_control", ["title", "comment"])
async def test_baijiahao_rejects_title_or_comment_as_body_candidate(
    monkeypatch, unsafe_control: str
) -> None:
    publisher = BaijiahaoPublisher()

    class Page:
        async def wait_for_selector(self, *_args: object, **_kwargs: object) -> object:
            raise TimeoutError

    async def resolve(_page: object, selectors: object, **kwargs: object) -> None:
        assert unsafe_control not in selectors
        assert selectors == ("body.view",)
        assert kwargs["marker"] == "data-geo-baijiahao-body"
        return None

    monkeypatch.setattr(baijiahao.fk, "resolve_body_editor", resolve)

    with pytest.raises(PlatformDownError, match="未找到或未通过安全校验"):
        await publisher._resolve_ueditor_frame(Page(), 0.0)  # noqa: SLF001


@pytest.mark.asyncio
async def test_baijiahao_no_safe_body_candidate_fails_before_write(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    resolver = AsyncMock(side_effect=PlatformDownError("no safe body"))
    executor = AsyncMock()
    monkeypatch.setattr(publisher, "_resolve_ueditor_frame", resolver)
    monkeypatch.setattr(baijiahao.bk, "execute_body_write_repair", executor)

    with pytest.raises(PlatformDownError, match="no safe body"):
        await publisher._fill_body(  # noqa: SLF001
            object(), Article(title="安全失败", content="足够长的正文内容")
        )

    executor.assert_not_awaited()


@pytest.mark.asyncio
async def test_baijiahao_body_write_failure_keeps_only_safe_stage_detail(
    monkeypatch,
) -> None:
    publisher = BaijiahaoPublisher()

    async def resolve(*_args: object, **_kwargs: object) -> _UEditorFrame:
        return _UEditorFrame("")

    async def exhausted(**_kwargs: object) -> baijiahao.bk.BodyWriteResult:
        return baijiahao.bk.BodyWriteResult(
            strategy="dom_input_html",
            capability="rich",
            expected_structure=baijiahao.bk.StructureSummary(
                text_length=120, heading=1, bold=1, list_item=2, blockquote=1, table=1
            ),
            actual_structure=baijiahao.bk.StructureSummary(text_length=80),
            text_coverage=2 / 3,
            format_preserved=False,
            draft_reloaded=False,
            reason="format_repair_exhausted",
        )

    monkeypatch.setattr(publisher, "_resolve_ueditor_frame", resolve)
    monkeypatch.setattr(baijiahao.bk, "execute_body_write_repair", exhausted)

    with pytest.raises(PlatformDownError, match="正文写入未确认") as caught:
        await publisher._fill_body(  # noqa: SLF001
            object(),
            Article(
                title="百家号正文写入失败",
                content="## 标题\n\n这是足够长的 **正文**，用于验证结构化失败诊断。",
            ),
        )

    assert "strategy=dom_input_html" in caught.value.detail
    assert "stage=not_attempted" in caught.value.detail
    assert "正文" not in caught.value.detail


@pytest.mark.asyncio
async def test_baijiahao_dry_run_checks_button_without_final_action(
    monkeypatch,
) -> None:
    publisher = BaijiahaoPublisher()
    events: list[str] = []

    async def noop(*_args, **_kwargs) -> None:
        return None

    async def classify(_page):
        return "ok", None

    async def wait_visible(*_args, **_kwargs) -> object:
        events.append("publish-button")
        return object()

    async def forbidden_final_action(*_args, **_kwargs):
        raise AssertionError("dry-run reached irreversible publish action")

    publish_eval = AsyncMock(
        side_effect=AssertionError("dry-run evaluated irreversible publish click")
    )

    monkeypatch.setattr(baijiahao, "desktop_editor_prepared", lambda _page: True)
    monkeypatch.setattr(publisher, "_dismiss_tour", noop)
    monkeypatch.setattr(publisher, "_classify_page", classify)
    monkeypatch.setattr(publisher, "_ensure_editor_ready", noop)
    monkeypatch.setattr(publisher, "_require_legacy_editor_layout", noop)
    monkeypatch.setattr(publisher, "_fill_title", noop)
    monkeypatch.setattr(publisher, "_upload_cover", noop)
    monkeypatch.setattr(publisher, "_fill_body", noop)
    monkeypatch.setattr(
        publisher, "_declare_ai_checked",
        AsyncMock(side_effect=RuntimeError("sensitive page detail")),
    )
    monkeypatch.setattr(publisher, "_click_publish_and_extract", forbidden_final_action)
    monkeypatch.setattr(baijiahao.bk, "mark_pre_submit_stage", lambda stage: events.append(stage))
    monkeypatch.setattr(baijiahao.bk, "wait_visible", wait_visible)
    monkeypatch.setattr(baijiahao.bk, "eval_script", publish_eval)

    result = await publisher._run(  # noqa: SLF001
        _ready_primary_publish_page(),
        Account(id=7, platform_code="baijiahao"),
        Article(title="离线测试", content="## 正文", cover_local_path="/tmp/offline-cover.jpg"),
        PublishOpts(dry_run=True, declare_ai_generated=True),
    )

    assert result.platform_post_id == "dry-run"
    assert events == [
        "editor_navigation", "title_input", "cover_media", "body_editor", "publish-button",
    ]
    publish_eval.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize("label", ["存草稿", "预览", "定时发布", ""])
async def test_baijiahao_rejects_non_publish_primary_button_before_checkpoint(
    monkeypatch, label: str,
) -> None:
    publisher = BaijiahaoPublisher()
    checkpoints: list[str] = []
    clicks = AsyncMock(side_effect=AssertionError("must not click"))
    monkeypatch.setattr(baijiahao.bk, "wait_visible", AsyncMock(return_value=object()))
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(baijiahao.bk, "eval_script", clicks)

    async def on_step(_message: str, state: str) -> None:
        checkpoints.append(state)

    with pytest.raises(PlatformDownError, match="发布按钮文案未确认"):
        await publisher._click_publish_and_extract(  # noqa: SLF001
            _ready_primary_publish_page(label), on_step,
        )
    assert checkpoints == []
    clicks.assert_not_awaited()


@pytest.mark.asyncio
async def test_baijiahao_main_publish_checkpoint_then_unknown_without_retry(
    monkeypatch,
) -> None:
    publisher = BaijiahaoPublisher()
    checkpoints: list[tuple[str, str]] = []
    publish_calls = 0

    async def noop(*_args: object, **_kwargs: object) -> None:
        return None

    async def on_step(message: str, state: str) -> None:
        checkpoints.append((message, state))

    async def eval_script(
        _page: object,
        _expr: str | None,
        *,
        default: object,
        _func: str | None = None,
        _arg: object = None,
    ) -> object:
        nonlocal publish_calls
        del default, _arg
        if _func == baijiahao._PUBLISH_CLICK_JS:  # noqa: SLF001
            publish_calls += 1
            # Models click delivery followed by execution-context destruction.
            return False
        if _func == baijiahao._MARK_EXISTING_SUCCESS_MODAL_JS:  # noqa: SLF001
            return True
        raise AssertionError("unexpected evaluation after ambiguous final click")

    monkeypatch.setattr(baijiahao.bk, "wait_visible", AsyncMock(return_value=object()))
    monkeypatch.setattr(baijiahao.bk, "eval_script", eval_script)
    monkeypatch.setattr(publisher, "_dismiss_tour", noop)

    with pytest.raises(UnknownError, match="禁止再次点击"):
        await publisher._click_publish_and_extract(  # noqa: SLF001
            _ready_primary_publish_page(), on_step
        )

    assert publish_calls == 1
    assert checkpoints == [("提交百家号最终发布", "final_submit_started")]


@pytest.mark.asyncio
async def test_baijiahao_fresh_success_modal_without_link_is_receipt(monkeypatch) -> None:
    publisher = BaijiahaoPublisher()
    steps: list[str] = []
    clicks = 0

    async def on_step(_message: str, state: str) -> None:
        steps.append(state)

    async def eval_script(_page, _expr, *, default, _func=None, _arg=None):
        nonlocal clicks
        if _func == baijiahao._MARK_EXISTING_SUCCESS_MODAL_JS:  # noqa: SLF001
            return True
        if _func == baijiahao._PUBLISH_CLICK_JS:  # noqa: SLF001
            clicks += 1
            return True
        if _func == baijiahao._NEW_SUCCESS_MODAL_JS:  # noqa: SLF001
            return {"ok": True, "href": ""}
        return default

    monkeypatch.setattr(baijiahao.bk, "wait_visible", AsyncMock(return_value=object()))
    monkeypatch.setattr(baijiahao.bk, "has_element", AsyncMock(return_value=False))
    monkeypatch.setattr(baijiahao.bk, "eval_script", eval_script)
    monkeypatch.setattr(baijiahao.asyncio, "sleep", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(publisher, "_click_publish_confirmation_once", AsyncMock(return_value=False))
    monkeypatch.setattr(publisher, "_captcha_present", AsyncMock(return_value=False))

    assert await publisher._click_publish_and_extract(_ready_primary_publish_page(), on_step) == ""  # noqa: SLF001
    assert publisher._submission_receipt == "scoped_success_ui"
    assert clicks == 1
    assert steps == ["final_submit_started"]


@pytest.mark.asyncio
@pytest.mark.parametrize("success_text", [False, True])
async def test_baijiahao_unverified_navigation_without_id_stays_unknown(
    monkeypatch, success_text
) -> None:
    publisher = BaijiahaoPublisher()
    clicks = 0
    steps: list[str] = []

    async def eval_script(_page, expr, *, default, _func=None, _arg=None):
        nonlocal clicks
        if _func == baijiahao._MARK_EXISTING_SUCCESS_MODAL_JS:
            return True
        if _func == baijiahao._PUBLISH_CLICK_JS:
            clicks += 1
            return True
        if _func == baijiahao._REJECTION_JS:
            return ""
        if _func == baijiahao._NEW_SUCCESS_MODAL_JS:
            return {"ok": False, "href": ""}
        if _func == baijiahao._SUCCESS_TEXT_JS:
            return success_text
        if expr == "location.href":
            return "https://baijiahao.baidu.com/builder/rc/clue"
        return default

    async def on_step(_message: str, state: str) -> None:
        steps.append(state)

    monkeypatch.setattr(baijiahao.bk, "wait_visible", AsyncMock(return_value=object()))
    monkeypatch.setattr(baijiahao.bk, "eval_script", eval_script)
    monkeypatch.setattr(baijiahao.asyncio, "sleep", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(publisher, "_click_publish_confirmation_once", AsyncMock(return_value=False))
    monkeypatch.setattr(publisher, "_captcha_present", AsyncMock(return_value=False))

    with pytest.raises(UnknownError, match="未携带本次响应或导航绑定的文章 ID"):
        await publisher._click_publish_and_extract(_ready_primary_publish_page(), on_step)

    assert clicks == 1
    assert steps == ["final_submit_started"]
    assert publisher._submission_receipt is None


pytestmark = pytest.mark.usefixtures("legacy_portal_body_renderer")


@pytest.mark.asyncio
@pytest.mark.parametrize("model_kind", ["complete", "missing", "reordered"])
async def test_baijiahao_ueditor_model_requires_both_images_in_order(
    monkeypatch, model_kind: str,
) -> None:
    image_a = '<img src="https://img.example/a.png" alt="甲">'
    image_b = '<img src="https://img.example/b.png" alt="乙">'
    expected = "<p>前段</p>" + image_a + "<p>中段</p>" + image_b + "<p>尾段</p>"
    actual = {
        "complete": expected,
        "missing": expected.replace(image_b, ""),
        "reordered": "<p>前段</p>" + image_b + "<p>中段</p>" + image_a + "<p>尾段</p>",
    }[model_kind]
    root = _RepairRoot({})
    if model_kind == "complete":
        publisher, _root, _events = await _run_direct_body_repair(
            monkeypatch, {}, root, content="图片顺序样例", rendered_html=expected,
            readback_override=actual,
        )
        assert publisher._body_write_result.text_coverage == 1.0  # noqa: SLF001
    else:
        with pytest.raises(PlatformDownError, match="正文|图片"):
            await _run_direct_body_repair(
                monkeypatch, {}, root, content="图片顺序样例", rendered_html=expected,
                readback_override=actual,
            )
    assert root.writes == ["ueditor_official"]


@pytest.mark.asyncio
async def test_baijiahao_long_prefix_is_replaced_once_and_verified(monkeypatch) -> None:
    long_content = "完整段落" * 1200 + "\n\n最后一句必须保留。"
    publisher, root, _events = await _run_direct_body_repair(
        monkeypatch, {"ueditor_official": "prefix"}, content=long_content,
    )
    assert root.writes == ["ueditor_official", "ueditor_model_replace"]
    assert publisher._body_write_result.text_coverage == 1.0  # noqa: SLF001
    assert "最后一句必须保留" in root.html
@pytest.mark.asyncio
@pytest.mark.parametrize("change_at", ["before_checkpoint", "after_checkpoint"])
async def test_baijia_server_draft_route_race_never_clicks(
    monkeypatch, change_at: str,
) -> None:
    publisher = BaijiahaoPublisher()
    publisher._online_rules_enabled = True
    publisher._online_page_rules = load_baijiahao_page_rules(
        version="2026-12-06.10",
    )
    publisher._body_write_result = SimpleNamespace(strategy="trusted_html_paste")
    bound_url = "https://baijiahao.baidu.com/builder/rc/edit?type=news&article_id=draft-1"
    publisher._online_native_body_route = bound_url
    button = SimpleNamespace(
        count=AsyncMock(return_value=1),
        is_visible=AsyncMock(return_value=True),
        is_enabled=AsyncMock(return_value=True),
        inner_text=AsyncMock(return_value="发布"),
        click=AsyncMock(),
    )
    page = SimpleNamespace(
        url=bound_url, locator=lambda _selector: button,
        on=lambda *_args: None, remove_listener=lambda *_args: None,
    )
    steps: list[str] = []

    async def recheck(_page):
        if change_at == "before_checkpoint":
            page.url = bound_url.replace("draft-1", "draft-2")

    async def on_step(_message: str, state: str) -> None:
        steps.append(state)
        if change_at == "after_checkpoint":
            page.url = bound_url.replace("draft-1", "draft-2")

    monkeypatch.setattr(baijiahao.bk, "wait_visible", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(publisher, "_assert_online_subject", AsyncMock())
    monkeypatch.setattr(publisher, "_recheck_online_body_before_submit", recheck)
    with pytest.raises(
        PlatformDownError if change_at == "before_checkpoint" else UnknownError
    ):
        await publisher._click_publish_and_extract(page, on_step)
    assert steps == ([] if change_at == "before_checkpoint" else ["final_submit_started"])
    button.click.assert_awaited_once_with(timeout=5000, trial=True)


@pytest.mark.asyncio
async def test_baijia_confirmation_draft_race_stops_continuation_click(
    monkeypatch,
) -> None:
    publisher = BaijiahaoPublisher()
    publisher._online_rules_enabled = True
    publisher._online_page_rules = load_baijiahao_page_rules(
        version="2026-12-06.10",
    )
    publisher._body_write_result = SimpleNamespace(strategy="trusted_html_paste")
    bound_url = "https://baijiahao.baidu.com/builder/rc/edit?type=news&article_id=draft-1"
    publisher._online_native_body_route = bound_url
    confirm = SimpleNamespace(count=AsyncMock(return_value=1), click=AsyncMock())
    panel = SimpleNamespace(
        is_visible=AsyncMock(return_value=True),
        get_by_role=lambda *_args, **_kwargs: confirm,
    )
    panels = SimpleNamespace(all=AsyncMock(return_value=[panel]))
    page = SimpleNamespace(url=bound_url, locator=lambda _selector: panels)
    steps: list[str] = []

    async def on_step(_message: str, state: str) -> None:
        steps.append(state)
        page.url = bound_url.replace("draft-1", "draft-2")

    monkeypatch.setattr(publisher, "_assert_online_subject_after_checkpoint", AsyncMock())
    monkeypatch.setattr(publisher, "_recheck_online_body_before_submit", AsyncMock())
    with pytest.raises(UnknownError):
        await publisher._click_publish_confirmation_once(
            page, on_step, timeout=1.0, desktop_execution=True,
            submit_request_seen=asyncio.Event(),
        )
    assert steps == ["final_submit_continuation"]
    confirm.click.assert_not_awaited()


@pytest.mark.asyncio
async def test_baijia_confirmation_button_rerender_stops_continuation_click(
    monkeypatch,
) -> None:
    publisher = BaijiahaoPublisher()
    publisher._online_rules_enabled = True
    publisher._online_page_rules = load_baijiahao_page_rules(
        version="2026-12-06.10",
    )
    publisher._body_write_result = SimpleNamespace(strategy="trusted_html_paste")
    bound_url = "https://baijiahao.baidu.com/builder/rc/edit?type=news&article_id=draft-1"
    publisher._online_native_body_route = bound_url
    confirm = SimpleNamespace(count=AsyncMock(return_value=1), click=AsyncMock())
    panel = SimpleNamespace(
        is_visible=AsyncMock(return_value=True),
        get_by_role=lambda *_args, **_kwargs: confirm,
    )
    panels = SimpleNamespace(all=AsyncMock(side_effect=[[panel], [panel, panel]]))
    page = SimpleNamespace(url=bound_url, locator=lambda _selector: panels)
    steps: list[str] = []

    async def on_step(_message: str, state: str) -> None:
        steps.append(state)

    monkeypatch.setattr(publisher, "_assert_online_subject_after_checkpoint", AsyncMock())
    monkeypatch.setattr(publisher, "_recheck_online_body_before_submit", AsyncMock())
    with pytest.raises(UnknownError):
        await publisher._click_publish_confirmation_once(
            page, on_step, timeout=1.0, desktop_execution=True,
            submit_request_seen=asyncio.Event(),
        )
    assert steps == ["final_submit_continuation"]
    confirm.click.assert_not_awaited()
