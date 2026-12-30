"""Small offline fixtures for Baijiahao's editor and final-control boundary."""

from __future__ import annotations

from types import SimpleNamespace
from unittest.mock import AsyncMock, Mock

import pytest

from app.publishers import baijiahao
from app.publishers.baijiahao import BaijiahaoPublisher
from app.schemas import Account, Article, PublishOpts
from app.errors import PlatformDownError


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("path", "body", "blank"),
    [
        ("/builder/rc/edit?type=news", "<div id='root'></div>", True),
        ("/builder/rc/edit?type=news", "<div id='root'><main></main></div>", False),
        ("/builder/rc/edit?type=news", "<main></main>", True),
        ("/builder/rc/home", "<div id='root'></div>", False),
    ],
)
async def test_blank_root_classifier_uses_editor_route_and_rendered_children(
    path: str, body: str, blank: bool,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()

            async def fixture(route) -> None:
                await route.fulfill(
                    status=200,
                    content_type="text/html",
                    body="<!doctype html><html><body>" + body + "</body></html>",
                )

            await page.route("**/*", fixture)
            await page.goto("http://127.0.0.1:41235" + path)
            assert await BaijiahaoPublisher()._editor_blank(page) is blank
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_duplicate_publish_controls_stop_before_checkpoint_or_click(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = BaijiahaoPublisher()
    button = SimpleNamespace(count=AsyncMock(return_value=2))
    page = SimpleNamespace(locator=lambda _selector: button)
    checkpoint = AsyncMock()
    click_marker = Mock(side_effect=AssertionError("final click must not occur"))

    monkeypatch.setattr(baijiahao.bk, "wait_visible", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(baijiahao.bk, "eval_script", AsyncMock(return_value=True))
    monkeypatch.setattr(baijiahao.bk, "note_final_publish_click", click_marker)

    with pytest.raises(PlatformDownError):
        await publisher._click_publish_and_extract(page, checkpoint)
    checkpoint.assert_not_awaited()
    click_marker.assert_not_called()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("visible", "enabled"), [(False, True), (True, False)],
)
async def test_hidden_or_disabled_publish_control_stops_before_checkpoint(
    monkeypatch: pytest.MonkeyPatch, visible: bool, enabled: bool,
) -> None:
    publisher = BaijiahaoPublisher()
    button = SimpleNamespace(
        count=AsyncMock(return_value=1),
        is_visible=AsyncMock(return_value=visible),
        is_enabled=AsyncMock(return_value=enabled),
    )
    page = SimpleNamespace(locator=lambda _selector: button)
    checkpoint = AsyncMock()
    click_marker = Mock(side_effect=AssertionError("final click must not occur"))

    monkeypatch.setattr(baijiahao.bk, "wait_visible", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(baijiahao.bk, "eval_script", AsyncMock(return_value=True))
    monkeypatch.setattr(baijiahao.bk, "note_final_publish_click", click_marker)

    with pytest.raises(PlatformDownError):
        await publisher._click_publish_and_extract(page, checkpoint)
    checkpoint.assert_not_awaited()
    click_marker.assert_not_called()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("route_state", "navigation_result"),
    [("public_home", "public_home"), ("noeditor", "navigation_error")],
)
async def test_title_timeout_classifies_route_before_any_write(
    monkeypatch: pytest.MonkeyPatch, route_state: str, navigation_result: str,
) -> None:
    publisher = BaijiahaoPublisher()
    outcomes: list[str] = []
    substages: list[str] = []
    writes = Mock(side_effect=AssertionError("no title write after route failure"))
    monkeypatch.setattr(baijiahao.bk, "wait_visible", AsyncMock(side_effect=TimeoutError()))
    monkeypatch.setattr(
        publisher, "_classify_page", AsyncMock(return_value=(route_state, None)),
    )
    monkeypatch.setattr(baijiahao.bk, "mark_pre_submit_stage", Mock())
    monkeypatch.setattr(baijiahao.bk, "mark_editor_navigation_result", outcomes.append)
    monkeypatch.setattr(baijiahao.bk, "mark_failure_substage", substages.append)
    page = SimpleNamespace(evaluate=writes)

    with pytest.raises(PlatformDownError):
        await publisher._fill_title(page, "离线标题")
    writes.assert_not_called()
    assert outcomes == [navigation_result]
    assert substages == ["baijia_route_unconfirmed"]


@pytest.mark.asyncio
async def test_login_route_is_classified_before_editor_write(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = BaijiahaoPublisher()
    outcomes: list[str] = []
    monkeypatch.setattr(baijiahao.bk, "eval_script", AsyncMock(return_value="login"))
    monkeypatch.setattr(baijiahao.bk, "mark_editor_navigation_result", outcomes.append)
    signal, fatal = await publisher._classify_page(object())
    assert signal == "login"
    assert fatal is not None
    assert outcomes == ["login_page"]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("count", "visible", "enabled"),
    [(2, True, True), (1, True, False)],
)
async def test_dry_run_rejects_ambiguous_or_disabled_submit_control(
    monkeypatch: pytest.MonkeyPatch, count: int, visible: bool, enabled: bool,
) -> None:
    publisher = BaijiahaoPublisher()
    button = SimpleNamespace(
        count=AsyncMock(return_value=count),
        is_visible=AsyncMock(return_value=visible),
        is_enabled=AsyncMock(return_value=enabled),
    )
    page = SimpleNamespace(locator=lambda _selector: button)
    monkeypatch.setattr(baijiahao, "desktop_editor_prepared", lambda _page: True)
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(publisher, "_classify_page", AsyncMock(return_value=("ok", None)))
    monkeypatch.setattr(publisher, "_ensure_editor_ready", AsyncMock())
    monkeypatch.setattr(publisher, "_require_legacy_editor_layout", AsyncMock())
    monkeypatch.setattr(publisher, "_fill_title", AsyncMock())
    monkeypatch.setattr(publisher, "_upload_cover", AsyncMock())
    monkeypatch.setattr(publisher, "_fill_body", AsyncMock())
    monkeypatch.setattr(publisher, "_declare_ai", AsyncMock())
    monkeypatch.setattr(
        publisher, "_click_publish_and_extract",
        AsyncMock(side_effect=AssertionError("dry run must not submit")),
    )
    monkeypatch.setattr(baijiahao.bk, "wait_visible", AsyncMock())

    with pytest.raises(PlatformDownError):
        await publisher._run(
            page,
            Account(id=1, platform_code="baijiahao"),
            Article(title="离线样例", content="离线正文", cover_local_path="/tmp/offline.png"),
            PublishOpts(dry_run=True),
        )
    publisher._click_publish_and_extract.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("iframe_count", "body_count", "editable", "accepted"),
    [
        (0, 0, False, False),  # Current FeEditorApp has no proved UEditor iframe.
        (2, 1, True, False),
        (1, 0, False, False),
        (1, 2, True, False),
        (1, 1, False, False),
        (1, 1, True, True),
    ],
)
async def test_legacy_layout_requires_unique_editable_ueditor_before_write(
    monkeypatch: pytest.MonkeyPatch,
    iframe_count: int,
    body_count: int,
    editable: bool,
    accepted: bool,
) -> None:
    substages: list[str] = []
    monkeypatch.setattr(baijiahao.bk, "mark_failure_substage", substages.append)
    body = SimpleNamespace(
        count=AsyncMock(return_value=body_count),
        is_editable=AsyncMock(return_value=editable),
    )
    frame = SimpleNamespace(
        wait_for_selector=AsyncMock(return_value=object()),
        locator=lambda _selector: body,
    )
    iframe = SimpleNamespace(content_frame=AsyncMock(return_value=frame))
    page = SimpleNamespace(
        wait_for_selector=AsyncMock(return_value=iframe if iframe_count else None),
        locator=lambda _selector: SimpleNamespace(count=AsyncMock(return_value=iframe_count)),
    )

    check = BaijiahaoPublisher()._require_legacy_editor_layout(page, timeout=0.01)
    if accepted:
        await check
        assert substages == []
    else:
        with pytest.raises(PlatformDownError, match="写入前停止"):
            await check
        assert substages == ["baijia_editor_layout_unconfirmed"]


@pytest.mark.asyncio
async def test_real_page_distinguishes_ueditor_from_fe_editor() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            publisher = BaijiahaoPublisher()
            await page.set_content(
                '<textarea id="inputTextArea"></textarea>'
                '<div class="FeEditorApp-editor" contenteditable="true"></div>'
            )
            with pytest.raises(PlatformDownError, match="写入前停止"):
                await publisher._require_legacy_editor_layout(page, timeout=0.1)

            await page.set_content(
                '<iframe id="ueditor_0" srcdoc="'
                '<body class=\'view\' contenteditable=\'true\'>旧编辑器</body>'
                '"></iframe>'
            )
            await publisher._require_legacy_editor_layout(page, timeout=1.0)
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_fe_layout_stops_before_title_cover_body_or_submit(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = BaijiahaoPublisher()
    page = SimpleNamespace(
        wait_for_selector=AsyncMock(return_value=None),
        locator=lambda _selector: SimpleNamespace(count=AsyncMock(return_value=0)),
    )
    monkeypatch.setattr(baijiahao, "desktop_editor_prepared", lambda _page: True)
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(publisher, "_classify_page", AsyncMock(return_value=("ok", None)))
    monkeypatch.setattr(publisher, "_ensure_editor_ready", AsyncMock())
    for name in ("_fill_title", "_upload_cover", "_fill_body", "_click_publish_and_extract"):
        monkeypatch.setattr(
            publisher, name,
            AsyncMock(side_effect=AssertionError(f"{name} must not run")),
        )

    with pytest.raises(PlatformDownError, match="写入前停止"):
        await publisher._run(
            page,
            Account(id=1, platform_code="baijiahao"),
            Article(title="离线样例", content="离线正文", cover_local_path="/tmp/offline.png"),
            PublishOpts(dry_run=True),
        )
    publisher._fill_title.assert_not_awaited()
    publisher._upload_cover.assert_not_awaited()
    publisher._fill_body.assert_not_awaited()
    publisher._click_publish_and_extract.assert_not_awaited()


@pytest.mark.asyncio
async def test_confirmed_legacy_layout_never_falls_back_to_fe_editor(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = BaijiahaoPublisher()
    substages: list[str] = []
    resolver = AsyncMock(side_effect=AssertionError("generic editor must not be probed"))
    monkeypatch.setattr(baijiahao.bk, "mark_failure_substage", substages.append)
    monkeypatch.setattr(baijiahao.fk, "resolve_body_editor", resolver)
    page = SimpleNamespace(
        wait_for_selector=AsyncMock(side_effect=TimeoutError("iframe detached")),
    )

    with pytest.raises(PlatformDownError, match="布局已变化"):
        await publisher._resolve_ueditor_frame(
            page, timeout=0.01, canonical_required=True
        )
    resolver.assert_not_awaited()
    assert substages == ["baijia_editor_layout_unconfirmed"]


@pytest.mark.asyncio
async def test_confirmed_legacy_layout_requires_dedicated_body_in_its_iframe(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = BaijiahaoPublisher()
    frame = object()
    iframe = SimpleNamespace(content_frame=AsyncMock(return_value=frame))
    page = SimpleNamespace(wait_for_selector=AsyncMock(return_value=iframe))
    resolver = AsyncMock(return_value=SimpleNamespace(root=frame, priority="generic"))
    substages: list[str] = []
    monkeypatch.setattr(baijiahao.fk, "resolve_body_editor", resolver)
    monkeypatch.setattr(baijiahao.bk, "mark_failure_substage", substages.append)

    with pytest.raises(PlatformDownError, match="布局已变化"):
        await publisher._resolve_ueditor_frame(
            page, timeout=0.01, canonical_required=True
        )
    resolver.assert_awaited_once()
    assert substages == ["baijia_editor_layout_unconfirmed"]
