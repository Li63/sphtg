from __future__ import annotations

from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.errors import PlatformDownError
from app.publishers import baijiahao
from app.publishers import browserkit as bk
from app.schemas import PreSubmitDiagnostic


HTML = "<h2>结构标题</h2><p>完整正文<strong>重点</strong></p>"


@pytest.mark.parametrize("stage", [
    "baijia_body_clipboard_focus_unconfirmed",
    "baijia_body_clipboard_permission_unconfirmed",
    "baijia_body_clipboard_write_unconfirmed",
    "baijia_body_clipboard_key_unconfirmed",
    "baijia_body_clipboard_event_unconfirmed",
])
def test_native_paste_failure_stages_are_fixed_contracts(stage: str) -> None:
    assert stage in bk.FAILURE_SUBSTAGES
    assert PreSubmitDiagnostic(stage="body_editor", failure_substage=stage).failure_substage == stage


class _Body:
    def __init__(self, root: "_Root", *, delivered: bool, press_raises: bool = False) -> None:
        self.root = root
        self.delivered = delivered
        self.press_raises = press_raises
        self.clicks = 0
        self.presses = 0

    async def click(self, *, timeout: int) -> None:
        self.clicks += 1

    async def press(self, key: str) -> None:
        assert key == "ControlOrMeta+v"
        self.presses += 1
        if self.delivered:
            self.root.html = HTML
        if self.press_raises:
            raise TimeoutError("press may have reached the page")


class _Root:
    def __init__(self, *, delivered: bool, trusted_events: bool, press_raises: bool = False) -> None:
        self.html = ""
        self.trusted_events = trusted_events
        self.body = _Body(self, delivered=delivered, press_raises=press_raises)

    def locator(self, selector: str) -> _Body:
        assert selector == "body.view"
        return self.body

    async def evaluate(self, script: str, selector: str) -> str | bool:
        assert selector == "body.view"
        if script == baijiahao._READ_BODY_HTML_JS:
            return self.html
        if script == baijiahao._ARM_NATIVE_BODY_PROOF_JS:
            return True
        if script == baijiahao._READ_NATIVE_BODY_PROOF_JS:
            return self.trusted_events
        raise AssertionError("unexpected editor probe")


class _Page:
    def __init__(self, *, clipboard_fails: bool = False) -> None:
        self.context = SimpleNamespace(grant_permissions=AsyncMock())
        self.clipboard_fails = clipboard_fails
        self.clear_count = 0

    async def evaluate(self, script: str, *args: object) -> bool:
        if script == baijiahao._ARM_NATIVE_SAVE_PROOF_JS:
            return True
        if "navigator.clipboard.writeText('')" in script:
            self.clear_count += 1
            return True
        if "navigator.clipboard.write([" in script:
            if self.clipboard_fails:
                raise RuntimeError("clipboard unavailable")
            return True
        raise AssertionError("unexpected page action")


class _Probe:
    def __init__(self) -> None:
        self.contract = "unconfirmed"
        self.save_once = AsyncMock()


@pytest.fixture
def fast_readback(monkeypatch: pytest.MonkeyPatch) -> None:
    original = bk.wait_full_editor_text

    async def fast(read_html, expected_html, *, timeout_s):
        return await original(read_html, expected_html, timeout_s=min(timeout_s, 0.05))

    monkeypatch.setattr(bk, "wait_full_editor_text", fast)
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=True))


async def _run(
    monkeypatch: pytest.MonkeyPatch,
    root: _Root,
    *,
    probe: _Probe | None,
    page: _Page | None = None,
) -> tuple[baijiahao.BaijiahaoPublisher, _Page, AsyncMock]:
    publisher = baijiahao.BaijiahaoPublisher()
    publisher._online_page_rules = {"actions": {"draft_save": {"label": "存草稿"}}}
    current_page = page or _Page()

    async def verified(*_args: object) -> None:
        assert probe is not None
        assert probe.save_once.await_count == 1
        probe.contract = "confirmed"

    reload_check = AsyncMock(side_effect=verified)
    monkeypatch.setattr(publisher, "_verify_native_body_after_reload", reload_check)
    await publisher._fill_body_trusted_paste_work(
        current_page, SimpleNamespace(root=root, selector="body.view"), HTML, probe,
    )
    return publisher, current_page, reload_check


@pytest.mark.asyncio
@pytest.mark.parametrize("press_raises", [False, True])
async def test_v10_uses_bound_save_when_events_are_missing_but_body_is_complete(
    monkeypatch: pytest.MonkeyPatch, fast_readback: None, press_raises: bool,
) -> None:
    root = _Root(delivered=True, trusted_events=False, press_raises=press_raises)
    probe = _Probe()
    publisher, page, reload_check = await _run(monkeypatch, root, probe=probe)
    assert root.body.presses == 1
    assert page.clear_count == 1
    probe.save_once.assert_awaited_once()
    reload_check.assert_awaited_once()
    assert publisher._body_write_result.dispatched
    assert publisher._body_write_result.draft_reloaded


@pytest.mark.asyncio
@pytest.mark.parametrize(("press_raises", "stage"), [
    (False, "baijia_body_clipboard_event_unconfirmed"),
    (True, "baijia_body_clipboard_key_unconfirmed"),
])
async def test_missing_body_stops_without_save_or_second_paste(
    monkeypatch: pytest.MonkeyPatch, fast_readback: None,
    press_raises: bool, stage: str,
) -> None:
    root = _Root(delivered=False, trusted_events=False, press_raises=press_raises)
    probe = _Probe()
    publisher = baijiahao.BaijiahaoPublisher()
    publisher._online_page_rules = {"actions": {"draft_save": {}}}
    page = _Page()
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="正文未完整进入"):
            await publisher._fill_body_trusted_paste_work(
                page, SimpleNamespace(root=root, selector="body.view"), HTML, probe,
            )
        assert trace.failure_substage == stage
        assert root.body.presses == 1
        assert page.clear_count == 1
        probe.save_once.assert_not_awaited()
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_clipboard_write_failure_never_presses_and_clears(
    monkeypatch: pytest.MonkeyPatch, fast_readback: None,
) -> None:
    root = _Root(delivered=False, trusted_events=False)
    page = _Page(clipboard_fails=True)
    publisher = baijiahao.BaijiahaoPublisher()
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="剪贴板准备未确认"):
            await publisher._fill_body_trusted_paste_work(
                page, SimpleNamespace(root=root, selector="body.view"), HTML, _Probe(),
            )
        assert trace.failure_substage == "baijia_body_clipboard_write_unconfirmed"
        assert root.body.presses == 0
        assert page.clear_count == 1
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_focus_failure_never_prepares_clipboard_or_presses(
    monkeypatch: pytest.MonkeyPatch, fast_readback: None,
) -> None:
    root = _Root(delivered=False, trusted_events=False)
    root.body.click = AsyncMock(side_effect=TimeoutError("editor detached"))
    page = _Page()
    publisher = baijiahao.BaijiahaoPublisher()
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="聚焦未确认"):
            await publisher._fill_body_trusted_paste_work(
                page, SimpleNamespace(root=root, selector="body.view"), HTML, _Probe(),
            )
        assert trace.failure_substage == "baijia_body_clipboard_focus_unconfirmed"
        page.context.grant_permissions.assert_not_awaited()
        assert root.body.presses == 0
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_permission_failure_never_writes_clipboard_or_presses(
    monkeypatch: pytest.MonkeyPatch, fast_readback: None,
) -> None:
    root = _Root(delivered=False, trusted_events=False)
    page = _Page()
    page.context.grant_permissions.side_effect = RuntimeError("permission denied")
    publisher = baijiahao.BaijiahaoPublisher()
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="权限未确认"):
            await publisher._fill_body_trusted_paste_work(
                page, SimpleNamespace(root=root, selector="body.view"), HTML, _Probe(),
            )
        assert trace.failure_substage == "baijia_body_clipboard_permission_unconfirmed"
        assert root.body.presses == 0
        assert page.clear_count == 0
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_older_rule_still_requires_trusted_event(
    monkeypatch: pytest.MonkeyPatch, fast_readback: None,
) -> None:
    root = _Root(delivered=True, trusted_events=False)
    publisher = baijiahao.BaijiahaoPublisher()
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="可信输入事件未确认"):
            await publisher._fill_body_trusted_paste_work(
                _Page(), SimpleNamespace(root=root, selector="body.view"), HTML, None,
            )
        assert trace.failure_substage == "baijia_body_clipboard_event_unconfirmed"
        assert root.body.presses == 1
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_v10_does_not_accept_complete_dom_without_server_contract(
    monkeypatch: pytest.MonkeyPatch, fast_readback: None,
) -> None:
    root = _Root(delivered=True, trusted_events=False)
    probe = _Probe()
    publisher = baijiahao.BaijiahaoPublisher()
    publisher._online_page_rules = {"actions": {"draft_save": {}}}
    monkeypatch.setattr(publisher, "_verify_native_body_after_reload", AsyncMock())
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="服务端保存未确认"):
            await publisher._fill_body_trusted_paste_work(
                _Page(), SimpleNamespace(root=root, selector="body.view"), HTML, probe,
            )
        assert root.body.presses == 1
        probe.save_once.assert_awaited_once()
        assert trace.failure_substage == "baijia_body_server_save_contract_unconfirmed"
        assert publisher._body_write_result is None
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_v10_server_save_failure_stops_after_one_paste(
    monkeypatch: pytest.MonkeyPatch, fast_readback: None,
) -> None:
    root = _Root(delivered=True, trusted_events=False)
    probe = _Probe()
    probe.save_once.side_effect = PlatformDownError("server did not bind the draft")
    publisher = baijiahao.BaijiahaoPublisher()
    publisher._online_page_rules = {"actions": {"draft_save": {}}}
    reload_check = AsyncMock()
    monkeypatch.setattr(publisher, "_verify_native_body_after_reload", reload_check)
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="server did not bind"):
            await publisher._fill_body_trusted_paste_work(
                _Page(), SimpleNamespace(root=root, selector="body.view"), HTML, probe,
            )
        assert root.body.presses == 1
        probe.save_once.assert_awaited_once()
        reload_check.assert_not_awaited()
        assert trace.failure_substage == "baijia_body_server_save_contract_unconfirmed"
        assert publisher._body_write_result is None
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_v10_format_mismatch_never_saves_or_retries_paste(
    monkeypatch: pytest.MonkeyPatch, fast_readback: None,
) -> None:
    root = _Root(delivered=False, trusted_events=False)

    async def wrong_format(_key: str) -> None:
        root.body.presses += 1
        root.html = "<h2>结构标题</h2><p>完整正文重点</p>"

    root.body.press = wrong_format
    probe = _Probe()
    publisher = baijiahao.BaijiahaoPublisher()
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="结构或图片顺序"):
            await publisher._fill_body_trusted_paste_work(
                _Page(), SimpleNamespace(root=root, selector="body.view"), HTML, probe,
            )
        assert root.body.presses == 1
        probe.save_once.assert_not_awaited()
        assert trace.failure_substage == "baijia_body_format"
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_clipboard_grants_read_and_delays_clear_until_after_async_readback(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """Regression for #8333: grant clipboard-read and keep clipboard alive through async paste readback."""
    events: list[str] = []
    root = _Root(delivered=False, trusted_events=False)

    class _TrackingPage(_Page):
        def __init__(self) -> None:
            super().__init__()
            self.clipboard_html = ""
            self.brought_to_front = 0

        async def bring_to_front(self) -> None:
            self.brought_to_front += 1
            events.append("bring_to_front")

        async def evaluate(self, script: str, *args: object) -> bool:
            if script == baijiahao._ARM_NATIVE_SAVE_PROOF_JS:
                return True
            if "navigator.clipboard.writeText('')" in script:
                self.clear_count += 1
                self.clipboard_html = ""
                events.append("clipboard_clear")
                return True
            if "navigator.clipboard.write([" in script:
                self.clipboard_html = str(args[0])
                events.append("clipboard_write")
                return True
            raise AssertionError("unexpected page action")

    page = _TrackingPage()

    async def tracked_click(*, timeout: int) -> None:
        assert timeout == 5000
        root.body.clicks += 1
        events.append(f"click_{root.body.clicks}")

    async def async_clipboard_paste(key: str) -> None:
        assert key == "ControlOrMeta+v"
        root.body.presses += 1
        events.append("press")

    root.body.click = tracked_click

    read_polls = 0
    orig_root_eval = root.evaluate

    async def delayed_root_eval(script: str, selector: str) -> str | bool:
        nonlocal read_polls
        if script == baijiahao._READ_BODY_HTML_JS:
            read_polls += 1
            # Poll 1 is the pre-write emptiness check; poll 2 simulates async
            # UEditor clipboard.read() completing after keyup, which would read
            # empty text if writeText('') had already fired in press's finally.
            if read_polls == 3:
                assert page.clear_count == 0
                assert page.clipboard_html == HTML
                root.html = page.clipboard_html
                root.trusted_events = True
                events.append("async_paste_applied")
        return await orig_root_eval(script, selector)

    root.body.press = async_clipboard_paste
    root.evaluate = delayed_root_eval  # type: ignore[method-assign]
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=True))

    probe = _Probe()
    _, _, reload_check = await _run(monkeypatch, root, probe=probe, page=page)
    page.context.grant_permissions.assert_awaited_once_with(
        ["clipboard-read", "clipboard-write"],
        origin="https://baijiahao.baidu.com",
    )
    assert page.brought_to_front == 1
    assert root.body.clicks == 2
    assert root.body.presses == 1
    assert page.clear_count == 1
    assert events == [
        "click_1",
        "clipboard_write",
        "bring_to_front",
        "click_2",
        "press",
        "async_paste_applied",
        "clipboard_clear",
    ]
    probe.save_once.assert_awaited_once()
    reload_check.assert_awaited_once()


@pytest.mark.asyncio
async def test_post_write_refocus_failure_clears_clipboard_without_pressing(
    monkeypatch: pytest.MonkeyPatch, fast_readback: None,
) -> None:
    root = _Root(delivered=False, trusted_events=False)
    calls = 0

    async def fail_second_click(*, timeout: int) -> None:
        nonlocal calls
        assert timeout == 5000
        calls += 1
        if calls == 2:
            raise TimeoutError("iframe lost focus after clipboard write")

    root.body.click = fail_second_click
    page = _Page()
    publisher = baijiahao.BaijiahaoPublisher()
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="聚焦未确认"):
            await publisher._fill_body_trusted_paste_work(
                page, SimpleNamespace(root=root, selector="body.view"), HTML, _Probe(),
            )
        assert trace.failure_substage == "baijia_body_clipboard_focus_unconfirmed"
        assert calls == 2
        assert root.body.presses == 0
        assert page.clear_count == 1
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_eval_main_world_script_passes_isolated_context_false_for_patchright() -> None:
    seen: list[tuple[str, object, bool]] = []

    class _PatchrightPage:
        async def evaluate(
            self,
            expression: str,
            arg: object = None,
            *,
            isolated_context: bool | None = True,
        ) -> object:
            seen.append((expression, arg, bool(isolated_context)))
            return ["v2_bound_write_ready", 1, 1]

    page = _PatchrightPage()
    editor = SimpleNamespace(
        root=SimpleNamespace(evaluate=AsyncMock(return_value=1)),
        selector="body.view[contenteditable='true']",
    )
    state = await baijiahao._probe_ueditor_write_state(page, editor)
    assert state == {
        "editor_capability": "v2_bound_write_ready",
        "frame_count": 1,
        "editor_instance_count": 1,
        "editor_body_candidate_count": 1,
    }
    assert len(seen) == 1
    assert seen[0][0] == baijiahao._UE_WRITE_CAPABILITY_JS
    assert seen[0][2] is False


class _PatchrightRecheckPage:
    def __init__(self, *, main_world_model: str | None) -> None:
        self.url = "https://baijiahao.baidu.com/builder/rc/edit?type=news&article_id=123"
        self.main_world_model = main_world_model
        self.model_calls: list[bool | None] = []

    def locator(self, selector: str) -> SimpleNamespace:
        assert selector == baijiahao._TITLE_SEL
        return SimpleNamespace(
            count=AsyncMock(return_value=1),
            inner_text=AsyncMock(return_value="测试标题"),
        )

    async def evaluate(
        self,
        expression: str,
        arg: object = None,
        *,
        isolated_context: bool | None = True,
    ) -> object:
        if "#bjhNewsCover" in expression:
            return "https://img.example/picproxy/cover"
        if expression == baijiahao._READ_UEDITOR_MODEL_HTML_JS:
            self.model_calls.append(isolated_context)
            if isolated_context is not False:
                return None
            return self.main_world_model
        raise AssertionError("unexpected evaluate script")


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("main_world_model", "expected_substage", "expected_msg"),
    [
        (HTML, None, None),
        (None, "baijia_body_readback", "百家号提交前正文回读不一致"),
        ("<h2>结构标题</h2><p>完整正文重点</p>", "baijia_body_format", "百家号提交前正文格式回读不一致"),
    ],
)
async def test_recheck_ueditor_official_reads_main_world_and_fails_closed(
    monkeypatch: pytest.MonkeyPatch,
    main_world_model: str | None,
    expected_substage: str | None,
    expected_msg: str | None,
) -> None:
    original_wait = bk.wait_full_editor_text

    async def fast_wait(read_html, expected_html, *, timeout_s):
        return await original_wait(read_html, expected_html, timeout_s=min(timeout_s, 0.05))

    monkeypatch.setattr(bk, "wait_full_editor_text", fast_wait)
    publisher = baijiahao.BaijiahaoPublisher()
    publisher._online_expected_body_html = HTML
    publisher._body_write_result = bk.BodyWriteResult(
        strategy="ueditor_official", capability="rich", dispatched=True,
    )
    page = _PatchrightRecheckPage(main_world_model=main_world_model)
    trace = bk.start_pre_submit_trace()
    try:
        if expected_substage is None:
            await publisher._recheck_online_body_before_submit(page)
            assert trace.failure_substage == ""
        else:
            with pytest.raises(PlatformDownError, match=expected_msg):
                await publisher._recheck_online_body_before_submit(page)
            assert trace.failure_substage == expected_substage
        assert page.model_calls
        assert all(ctx is False for ctx in page.model_calls)
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("main_world_model", "expected_substage"),
    [
        (HTML, None),
        ("<h2>结构标题</h2><p>完整正文重点</p>", "baijia_body_format"),
    ],
)
async def test_recheck_trusted_html_paste_reads_main_world_and_fails_closed(
    monkeypatch: pytest.MonkeyPatch,
    main_world_model: str,
    expected_substage: str | None,
) -> None:
    root = _Root(delivered=True, trusted_events=True)
    root.html = HTML
    page = _PatchrightRecheckPage(main_world_model=main_world_model)
    publisher = baijiahao.BaijiahaoPublisher()
    publisher._online_expected_body_html = HTML
    publisher._expected_submit_title = "测试标题"
    publisher._online_native_body_route = page.url
    publisher._online_native_cover_token = "https://img.example/picproxy/cover"
    publisher._body_write_result = bk.BodyWriteResult(
        strategy="trusted_html_paste", capability="rich",
        dispatched=True, draft_reloaded=True,
    )
    monkeypatch.setattr(
        publisher,
        "_resolve_ueditor_frame",
        AsyncMock(return_value=SimpleNamespace(root=root, selector="body.view")),
    )
    trace = bk.start_pre_submit_trace()
    try:
        if expected_substage is None:
            await publisher._recheck_online_body_before_submit(page)
            assert trace.failure_substage == ""
        else:
            with pytest.raises(PlatformDownError, match="百家号提交前编辑器模型与正文不一致"):
                await publisher._recheck_online_body_before_submit(page)
            assert trace.failure_substage == expected_substage
        assert page.model_calls == [False]
    finally:
        bk.clear_pre_submit_trace()
