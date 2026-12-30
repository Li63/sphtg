from __future__ import annotations

import asyncio
import json
import re
from unittest.mock import AsyncMock, Mock

import pytest

from app.errors import ContentRejectedError, FormatRepairExhaustedError, PlatformDownError, UnknownError
from app.publishers import browserkit as bk
from app.publishers import netease
from app.publishers.netease import NeteasePublisher, _netease_compatible_html
from app.schemas import Account, Article, PublishOpts


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("in_page", "frame_present", "want"),
    [
        (".ql-editor", False, "netease_editor_resolve_page"),
        ("", True, "netease_editor_resolve_frame"),
        ("", False, "netease_editor_absent"),
    ],
)
async def test_netease_unresolved_editor_records_bounded_shape(
    monkeypatch, in_page: str, frame_present: bool, want: str,
) -> None:
    publisher = NeteasePublisher()
    monkeypatch.setattr(publisher, "_in_page_editor", AsyncMock(return_value=in_page))
    monkeypatch.setattr(publisher, "_iframe_editor", AsyncMock(return_value=object() if frame_present else None))
    monkeypatch.setattr(netease.fk, "resolve_body_editor", AsyncMock(return_value=None))
    trace = bk.start_pre_submit_trace()
    try:
        assert await publisher._resolve_body_editor(object(), timeout=0.1) is None
        assert trace.failure_substage == want
        assert trace.frame_count_bucket == "unobserved"
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.parametrize(
    ("child_frames", "want"),
    [(0, "0"), (1, "1"), (2, "2_plus"), (8, "2_plus")],
)
def test_netease_frame_count_is_bounded_without_frame_identity(child_frames: int, want: str) -> None:
    page = type("Page", (), {"frames": [object() for _ in range(child_frames + 1)]})()
    trace = bk.start_pre_submit_trace()
    try:
        NeteasePublisher._mark_frame_count(page)
        assert trace.frame_count_bucket == want
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.parametrize(
    ("method", "url", "expected"),
    [
        ("POST", "https://mp.163.com/article/publish", True),
        ("POST", "https://mp.163.com.evil.example/article/publish", False),
        ("POST", "http://mp.163.com/article/publish", False),
        ("GET", "https://mp.163.com/article/publish", False),
        ("POST", "https://mp.163.com/article/publishImage", False),
        ("POST", "https://mp.163.com/content/draft", False),
    ],
)
def test_submit_request_requires_exact_platform_origin_and_path(method, url, expected):
    request = type("Request", (), {"method": method, "url": url})()
    assert netease._is_final_submit_request(request) is expected


@pytest.mark.parametrize(
    ("post_data", "expected"),
    [
        ("operation=publish", True),
        ("articleId=42&operation=saveDraft", False),
        ("operation=publish&operation=save%44raft", False),
        ("content=operation%3DsaveDraft", True),
        (None, True),
    ],
)
def test_netease_publish_v2_excludes_only_explicit_draft_operations(post_data, expected):
    request = Mock(
        method="POST", url="https://mp.163.com/article/status/api/publishV2.do", post_data=post_data,
    )
    assert netease._is_final_submit_request(request) is expected


@pytest.mark.parametrize(
    ("method", "url", "expected"),
    [
        ("POST", "https://mp.163.com/article/status/api/pay/publish", True),
        ("POST", "https://mp.163.com/article/status/api/publishV2.do?source=editor", True),
        ("GET", "https://mp.163.com/article/status/api/publishV2.do", False),
        ("POST", "https://mp.163.com.evil.example/article/status/api/publishV2.do", False),
        ("POST", "https://mp.163.com/article/status/api/publishV2.do.bak", False),
    ],
)
def test_netease_status_submit_request_without_post_data(method, url, expected):
    request = type("Request", (), {"method": method, "url": url})()
    assert netease._is_final_submit_request(request) is expected


@pytest.mark.asyncio
async def test_netease_offline_dry_run_control_matches_actual_primary_click():
    """A save/menu label must not masquerade as the primary 发布 control."""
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
            await page.goto("https://mp.163.com/subscribe_v4/index.html#/article-publish")

            async def has_primary(html: str) -> bool:
                await page.locator("body").evaluate("(body, html) => body.innerHTML = html", html)
                return await page.evaluate(netease._HAS_PUBLISH_JS)  # noqa: SLF001

            assert not await has_primary("<a>发布</a><button>保存草稿</button>")
            assert not await has_primary("<button>发布文章</button><button>提交审核</button>")
            assert not await has_primary("<button disabled>发布</button>")
            assert await has_primary("<button>发布</button><span>提交</span>")
        finally:
            await browser.close()


_DRAFT_RELOAD_MARKDOWN = """## 保存后的结构标题

这是用于验证网易号草稿重载 DOM 回读的完整正文内容。

**必须保留的重点**

- 列表一
- 列表二

> 引用内容

```python
answer = 42
```

[必须保留的链接](https://fixture.invalid/detail)

不可丢失的尾段内容。
"""






def _degrade_persisted_netease_html(html: str, loss: str) -> str:
    """Keep visible text while simulating server-side structure loss."""
    replacements = {
        "bold": (
            (r"<strong\b[^>]*>", "<span>"),
            (r"</strong>", "</span>"),
        ),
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
        "link": (
            (r"<a\b[^>]*>", "<span>"),
            (r"</a>", "</span>"),
        ),
        "partial": (
            (r"<p\b[^>]*>\s*不可丢失的尾段内容。\s*</p>", ""),
        ),
    }
    for pattern, replacement in replacements.get(loss, ()):
        html = re.sub(pattern, replacement, html, flags=re.IGNORECASE)
    return html


def _editor(
    root: object,
    *,
    priority: str = "dedicated",
    kind: str = "contenteditable",
    frame_scope: str = "main",
) -> netease.fk.DetectedEditor:
    return netease.fk.DetectedEditor(
        kind=kind,
        selector='[data-geo-netease-body="1"]',
        priority=priority,
        frame_scope=frame_scope,
        tag_name="div",
        locator=object(),
        root=root,
    )


@pytest.fixture
def no_sleep(monkeypatch):
    async def _noop(_seconds: float) -> None:
        return None

    monkeypatch.setattr(netease.asyncio, "sleep", _noop)


@pytest.fixture
def draft_semantic_dom() -> str:
    """Representative direct children emitted by Draft.js blockRenderMap."""
    return """
    <div class="public-DraftEditor-content" contenteditable="true">
      <div data-contents="true">
        <div data-block="true"><div><span>普通段落</span></div></div>
        <blockquote data-block="true"><div><span>引用内容</span></div></blockquote>
        <pre data-block="true"><code>const answer = 42;</code></pre>
        <ul>
          <li data-block="true"><div><span>无序项目</span></div></li>
        </ul>
        <ol>
          <li data-block="true"><div><span>有序项目</span></div></li>
        </ol>
      </div>
    </div>
    """




@pytest.mark.asyncio
async def test_netease_network_alert_dismissal_is_modal_scoped() -> None:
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
                "<p>网络异常</p>"
                "<button id=publish>确定</button>"
                "<div role=dialog><p>网络连接失败</p><button id=modal>重试</button></div>"
                "<script>window.clicked=[];document.querySelectorAll('button').forEach(b=>"
                "b.onclick=()=>window.clicked.push(b.id));</script>"
            )
            dismissed = await page.evaluate(netease._DISMISS_ALERT_JS)  # noqa: SLF001
            clicked = await page.evaluate("() => window.clicked")
        finally:
            await browser.close()

    assert dismissed is True
    assert clicked == ["modal"]


async def _run_real_netease_draft_reload(
    monkeypatch: pytest.MonkeyPatch, persisted_loss: str
) -> tuple[NeteasePublisher, list[tuple[str, object]]]:
    """Exercise production repair/save/reload/readback against Chromium DOM."""
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            raw_page = await browser.new_page(viewport={"width": 900, "height": 700})
            events: list[tuple[str, object]] = []

            async def install_editor(html: str = "") -> None:
                await raw_page.set_content(
                    """
                    <main>
                      <textarea placeholder="请输入标题"></textarea>
                      <div class="DraftEditor-root">
                        <div class="public-DraftEditor-content"
                             contenteditable="true"
                             style="display:block;min-height:360px">"""
                    + html
                    + """</div>
                      </div>
                      <button id="save-draft" type="button">保存草稿</button>
                      <p id="save-status"></p>
                    </main>
                    <script>
                      document.querySelector('#save-draft').addEventListener('click', () => {
                        window.__persistedDraft = document.querySelector(
                          '.public-DraftEditor-content'
                        ).innerHTML;
                        window.__saveCount = (window.__saveCount || 0) + 1;
                        document.querySelector('#save-status').textContent = '草稿保存成功';
                      });
                    </script>
                    """
                )

            await install_editor()

            class ReloadingFixturePage:
                def __init__(self, actual) -> None:
                    self.actual = actual
                    self.reloads = 0

                @property
                def frames(self):
                    return self.actual.frames

                def __getattr__(self, name):
                    return getattr(self.actual, name)

                async def reload(self, **kwargs) -> None:
                    assert kwargs == {"wait_until": "commit", "timeout": 30000}
                    saved = str(
                        await self.actual.evaluate(
                            "() => window.__persistedDraft || ''"
                        )
                        or ""
                    )
                    save_count = int(
                        await self.actual.evaluate("() => window.__saveCount || 0")
                    )
                    assert save_count == 1
                    assert saved
                    restored = _degrade_persisted_netease_html(
                        saved, persisted_loss
                    )
                    self.reloads += 1
                    events.append(("save-dom", saved))
                    events.append(("reload-dom", restored))
                    await install_editor(restored)

            page = ReloadingFixturePage(raw_page)
            publisher = NeteasePublisher()
            # Keep the test fast while retaining the production resolver,
            # writer, save button, reload, and structural readback paths.
            monkeypatch.setattr(netease.asyncio, "sleep", AsyncMock())

            failure = None
            try:
                await publisher._fill_body(
                    page,
                    Article(title="缺少 Draft API 测试", content=_DRAFT_RELOAD_MARKDOWN),
                )
            except FormatRepairExhaustedError as exc:
                failure = exc
            save_count = int(await raw_page.evaluate("() => window.__saveCount || 0"))
        finally:
            await browser.close()
    return publisher, events, failure, save_count


@pytest.mark.asyncio
async def test_netease_real_draft_without_state_api_falls_back_to_clipboard_html(
    monkeypatch,
) -> None:
    publisher, events, failure, save_count = await _run_real_netease_draft_reload(
        monkeypatch, ""
    )
    assert failure is None
    assert publisher._body_write_result.strategy == "clipboard_html"  # noqa: SLF001
    assert publisher._body_write_result.dispatched is True  # noqa: SLF001
    assert events == []
    assert save_count == 0


def test_netease_heading_degrades_to_bold_without_flattening_lists() -> None:
    html = _netease_compatible_html(
        "<h2>标题</h2><p>正文 <strong>重点</strong></p>"
        "<ul><li>项目一</li><li>项目二</li></ul>"
    )

    summary = bk.summarize_html_structure(html)
    assert "<h2>" not in html
    assert summary.heading == 0
    assert summary.bold == 2
    assert summary.list_item == 2


@pytest.mark.asyncio
async def test_netease_draft_clear_uses_editor_state_not_dom_only(
    monkeypatch, no_sleep
) -> None:
    publisher = NeteasePublisher()
    calls: list[str] = []

    class Page:
        async def evaluate(self, script: str, _arg):
            calls.append(script)
            if script == netease._CLEAR_DRAFT_FIBER_JS:
                return "ok"
            raise AssertionError("generic DOM clear must not run after state clear")

    page = Page()
    monkeypatch.setattr(publisher, "_is_draft_editor", AsyncMock(return_value=True))

    await publisher._clear_body_editor(_editor(page, kind="draft"))

    assert calls == [netease._CLEAR_DRAFT_FIBER_JS]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("kind", "is_draft", "state_result"),
    [("draft", True, "ok"), ("quill", False, "quill")],
)
async def test_netease_editor_state_main_path_persists_and_returns_result(
    monkeypatch, no_sleep, kind: str, is_draft: bool, state_result: str
) -> None:
    publisher = NeteasePublisher()
    state = {"html": "", "clears": 0, "saves": 0, "reloads": 0}

    class Page:
        async def evaluate(self, script: str, arg):
            if script == netease._CLEAR_EDITOR_JS:
                state["clears"] += 1
                state["html"] = ""
                return True
            if script in (netease._SET_DRAFT_FIBER_JS, netease._SET_EDITOR_HTML_JS):
                state["html"] = arg[1]
                return state_result
            raise AssertionError("unexpected script")

        async def reload(self, **kwargs) -> None:
            assert kwargs == {"wait_until": "commit", "timeout": 30000}
            state["reloads"] += 1

    async def save(_page) -> bool:
        state["saves"] += 1
        return True

    page = Page()
    editor = _editor(page, kind=kind)
    monkeypatch.setattr(
        publisher, "_resolve_body_editor", AsyncMock(return_value=editor)
    )
    monkeypatch.setattr(
        publisher, "_is_draft_editor", AsyncMock(return_value=is_draft)
    )
    monkeypatch.setattr(publisher, "_wait_spa_rendered", AsyncMock())

    result = await publisher._fill_body(
        page,
        Article(title="标题", content="## 章节\n\n**重点**\n\n- 第一项\n- 第二项"),
    )

    assert state == {"html": state["html"], "clears": 1, "saves": 0, "reloads": 0}
    assert publisher._body_write_result.strategy == "state_api"
    assert result is publisher._body_write_result
    assert publisher._body_write_result.format_preserved is False
    assert publisher._body_write_result.draft_reloaded is False


@pytest.mark.asyncio
async def test_netease_draft_image_write_uses_one_body_state_write(
    monkeypatch, no_sleep
) -> None:
    publisher = NeteasePublisher()
    calls: list[tuple[str, object]] = []

    class Page:
        async def evaluate(self, script: str, arg):
            calls.append((script, arg))
            if script == netease._CAN_INSERT_ATOMIC_IMAGES_JS:
                return True
            if script == netease._CLEAR_DRAFT_FIBER_JS:
                return "ok"
            if script == netease._SET_DRAFT_FIBER_JS:
                return "ok"
            if script == netease._INSERT_ATOMIC_IMAGES_JS:
                return "ok:1:placed1"
            raise AssertionError("unexpected editor readback or second write")

    page = Page()
    monkeypatch.setattr(publisher, "_is_draft_editor", AsyncMock(return_value=True))
    monkeypatch.setattr(
        publisher, "_upload_pic_via_api", AsyncMock(return_value="https://cdn.example/a.png")
    )

    result = await publisher._fill_draft_body(  # noqa: SLF001
        page,
        _editor(page, kind="draft"),
        Article(
            title="标题",
            content="正文\n\n![配图](https://origin.example/a.png)",
            inline_images={"https://origin.example/a.png": "/tmp/a.png"},
        ),
        "正文\n\n![配图](https://origin.example/a.png)",
    )

    assert result.dispatched is True
    assert [script for script, _ in calls].count(netease._SET_DRAFT_FIBER_JS) == 1
    assert [script for script, _ in calls].count(netease._INSERT_ATOMIC_IMAGES_JS) == 1
    state_payload = next(arg[1] for script, arg in calls if script == netease._SET_DRAFT_FIBER_JS)
    assert "img0" in state_payload
    assert "<img" not in state_payload


@pytest.mark.asyncio
async def test_netease_patchright_cover_uses_main_world_for_draft(monkeypatch, no_sleep) -> None:
    publisher = NeteasePublisher()
    calls = []
    responses = {
        netease._CAN_INSERT_ATOMIC_IMAGES_JS: True,
        netease._CAN_SET_DRAFT_FIBER_JS: "ok",
        netease._CLEAR_DRAFT_FIBER_JS: "ok",
        netease._SET_DRAFT_FIBER_JS: "ok",
        netease._INSERT_ATOMIC_IMAGES_JS: "ok:1:placed1",
    }

    class Page:
        async def evaluate(self, script, arg, *, isolated_context=True):
            calls.append((script, isolated_context))
            return responses[script] if isolated_context is False else False

    page = Page()
    upload = AsyncMock(return_value="https://cdn.example/cover.png")
    monkeypatch.setattr(publisher, "_is_draft_editor", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_upload_pic_via_api", upload)
    article = Article(title="标题", content="正文", cover_local_path="/tmp/cover.png")
    result = await publisher._fill_draft_body(page, _editor(page, kind="draft"), article, "正文")

    assert result.dispatched and result.strategy == "state_api"
    assert calls == [(script, False) for script in responses]
    upload.assert_awaited_once_with(page, "/tmp/cover.png")


@pytest.mark.asyncio
@pytest.mark.parametrize("strategy", ["state_api", "insert_html"])
async def test_netease_patchright_html_strategies_use_main_world(monkeypatch, no_sleep, strategy) -> None:
    publisher = NeteasePublisher()
    calls = []

    class Frame:
        async def evaluate(self, script, arg, *, isolated_context=True):
            calls.append((script, isolated_context))
            return "quill" if strategy == "state_api" else "insertHTML"

    clear = AsyncMock()
    if strategy == "insert_html":
        clear.side_effect = [PlatformDownError("clear failed"), PlatformDownError("clear failed"), None]
    monkeypatch.setattr(publisher, "_is_draft_editor", AsyncMock(return_value=False))
    monkeypatch.setattr(publisher, "_clear_body_editor", clear)
    result = await publisher._fill_draft_body(
        object(), _editor(Frame(), kind="iframe", frame_scope="iframe"),
        Article(title="标题", content="正文"), "正文",
    )

    assert result.dispatched and result.strategy == strategy
    assert calls == [(netease._SET_EDITOR_HTML_JS, False)]


@pytest.mark.asyncio
@pytest.mark.parametrize("patchright", [False, True])
async def test_netease_set_editor_html_preserves_errors(patchright) -> None:
    publisher = NeteasePublisher()
    evaluate = AsyncMock(side_effect=[RuntimeError("context lost"), "no-editor"])

    class Page:
        async def evaluate(self, script, arg):
            return await evaluate(script, arg)

    class PatchrightPage:
        async def evaluate(self, script, arg, *, isolated_context=True):
            assert isolated_context is False
            return await evaluate(script, arg)

    page = PatchrightPage() if patchright else Page()
    with pytest.raises(UnknownError, match="灌正文 HTML") as failure:
        await publisher._set_editor_html(page, "body", "<p>正文</p>")
    assert failure.value.detail == "context lost"
    with pytest.raises(PlatformDownError, match=r"正文编辑器消失\(DOM 漂移\)"):
        await publisher._set_editor_html(page, "body", "<p>正文</p>")
    assert evaluate.await_count == 2
    evaluate.assert_awaited_with(netease._SET_EDITOR_HTML_JS, ["body", "<p>正文</p>"])


@pytest.mark.asyncio
async def test_netease_main_world_respects_monkeypatched_eval_script(monkeypatch, no_sleep) -> None:
    class Page:
        async def evaluate(self, script, arg, *, isolated_context=True):
            raise AssertionError("must delegate to the patched browserkit hook")

    page = Page()
    hook = AsyncMock(side_effect=[True, "ok:1:placed1"])
    monkeypatch.setattr(bk, "eval_script", hook)
    assert await netease._eval_main_world_script(
        page, None, default=False, _func=netease._CAN_INSERT_ATOMIC_IMAGES_JS, _arg=None,
    )
    hook.assert_awaited_once_with(
        page, None, default=False, _func=netease._CAN_INSERT_ATOMIC_IMAGES_JS, _arg=None,
    )
    items = [{"url": "https://cdn.example/a.png", "marker": "image"}]
    assert await NeteasePublisher()._insert_atomic_images(page, ".ed", items)
    hook.assert_awaited_with(
        page, None, default=None, _func=netease._INSERT_ATOMIC_IMAGES_JS, _arg=[".ed", items], timeout=15.0,
    )


@pytest.mark.asyncio
@pytest.mark.parametrize("response", [RuntimeError("context lost"), "ok:1:placed0"])
async def test_netease_atomic_insert_failure_logs_without_retry(monkeypatch, no_sleep, response) -> None:
    warning = Mock()
    monkeypatch.setattr(netease._log, "warning", warning)
    evaluate = AsyncMock(side_effect=[response])

    class Page:
        async def evaluate(self, script, arg, *, isolated_context=True):
            return await evaluate(script, arg, isolated_context=isolated_context)

    items = [{"url": "https://cdn.example/a.png", "marker": "image"}]
    assert await NeteasePublisher()._insert_atomic_images(Page(), ".ed", items) is False
    evaluate.assert_awaited_once_with(netease._INSERT_ATOMIC_IMAGES_JS, [".ed", items], isolated_context=False)
    expected = "evaluate-exc:context lost" if isinstance(response, RuntimeError) else response
    warning.assert_called_once_with("netease 原子图块注入未成功", extra={"fields": {"res": expected, "n": 1}})


@pytest.mark.asyncio
async def test_netease_missing_atomic_image_api_stops_before_body_clear(
    monkeypatch, no_sleep
) -> None:
    publisher = NeteasePublisher()
    calls: list[str] = []

    class Page:
        async def evaluate(self, script: str, _arg):
            calls.append(script)
            if script == netease._CAN_INSERT_ATOMIC_IMAGES_JS:
                return False
            raise AssertionError("body must remain untouched")

    page = Page()
    monkeypatch.setattr(publisher, "_is_draft_editor", AsyncMock(return_value=True))
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="写入前已停止"):
            await publisher._fill_draft_body(  # noqa: SLF001
                page,
                _editor(page, kind="draft"),
                Article(title="标题", content="正文\n\n![配图](https://origin.example/a.png)"),
                "正文\n\n![配图](https://origin.example/a.png)",
            )
        assert trace.failure_substage == "netease_prewrite_check"
        assert trace.frame_count_bucket == "unobserved"
    finally:
        bk.clear_pre_submit_trace()
    assert calls == [netease._CAN_INSERT_ATOMIC_IMAGES_JS]


@pytest.mark.asyncio
async def test_netease_missing_image_marker_fails_closed_after_single_write(
    monkeypatch, no_sleep
) -> None:
    publisher = NeteasePublisher()
    calls: list[str] = []

    class Page:
        async def evaluate(self, script: str, _arg):
            calls.append(script)
            if script == netease._CAN_INSERT_ATOMIC_IMAGES_JS:
                return True
            if script == netease._CLEAR_DRAFT_FIBER_JS:
                return "ok"
            if script == netease._SET_DRAFT_FIBER_JS:
                return "ok"
            if script == netease._INSERT_ATOMIC_IMAGES_JS:
                return "ok:1:placed0"
            raise AssertionError("unexpected editor operation")

    page = Page()
    monkeypatch.setattr(publisher, "_is_draft_editor", AsyncMock(return_value=True))
    monkeypatch.setattr(
        publisher, "_upload_pic_via_api", AsyncMock(return_value="https://cdn.example/a.png")
    )
    with pytest.raises(FormatRepairExhaustedError):
        await publisher._fill_draft_body(  # noqa: SLF001
            page,
            _editor(page, kind="draft"),
            Article(
                title="标题",
                content="正文\n\n![配图](https://origin.example/a.png)",
                inline_images={"https://origin.example/a.png": "/tmp/a.png"},
            ),
            "正文\n\n![配图](https://origin.example/a.png)",
        )
    assert calls.count(netease._SET_DRAFT_FIBER_JS) == 1
    assert calls.count(netease._INSERT_ATOMIC_IMAGES_JS) == 1


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "failure",
    [asyncio.TimeoutError("upload timed out"), RuntimeError("execution context destroyed")],
)
async def test_netease_uncertain_picupload_never_retries(
    tmp_path, failure: Exception
) -> None:
    image = tmp_path / "body.png"
    image.write_bytes(b"image bytes")
    page = type("Page", (), {"evaluate": AsyncMock(side_effect=failure)})()

    with pytest.raises(PlatformDownError, match="结果不确定"):
        await NeteasePublisher()._upload_pic_via_api(page, str(image))  # noqa: SLF001

    page.evaluate.assert_awaited_once()


@pytest.mark.asyncio
@pytest.mark.parametrize("receipt", ["", "not-json", '{"http_status":0,"code":null,"url":""}'])
async def test_netease_unusable_picupload_receipt_never_retries(
    tmp_path, receipt: str
) -> None:
    image = tmp_path / "body.png"
    image.write_bytes(b"image bytes")
    page = type("Page", (), {"evaluate": AsyncMock(return_value=receipt)})()

    with pytest.raises(PlatformDownError, match="回执"):
        await NeteasePublisher()._upload_pic_via_api(page, str(image))  # noqa: SLF001

    page.evaluate.assert_awaited_once()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "receipt",
    [
        '{"http_status":500,"code":200,"url":"http://dingyue.ws.126.net/a.png"}',
        '{"http_status":200,"code":403,"url":"http://dingyue.ws.126.net/a.png"}',
        '{"http_status":200,"code":200,"url":"https://evil.example/a.png"}',
    ],
)
async def test_netease_picupload_rejects_false_success_with_url(
    tmp_path, receipt: str
) -> None:
    image = tmp_path / "body.png"
    image.write_bytes(b"image bytes")
    page = type("Page", (), {"evaluate": AsyncMock(return_value=receipt)})()

    with pytest.raises(PlatformDownError, match="成功回执|地址无效"):
        await NeteasePublisher()._upload_pic_via_api(page, str(image))  # noqa: SLF001

    page.evaluate.assert_awaited_once()


@pytest.mark.asyncio
async def test_netease_picupload_accepts_platform_success_receipt(tmp_path) -> None:
    image = tmp_path / "body.png"
    image.write_bytes(b"image bytes")
    page = type(
        "Page",
        (),
        {"evaluate": AsyncMock(return_value=(
            '{"http_status":200,"code":200,'
            '"url":"http://dingyue.ws.126.net/a.png"}'
        ))},
    )()

    url = await NeteasePublisher()._upload_pic_via_api(page, str(image))  # noqa: SLF001

    assert url == "http://dingyue.ws.126.net/a.png"
    page.evaluate.assert_awaited_once()


@pytest.mark.asyncio
async def test_netease_picupload_js_only_extracts_data_url() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content("<html><body></body></html>")
            await page.evaluate(
                """() => {
                    window.fetch = async () => ({
                        status: 403,
                        text: async () => JSON.stringify({
                            code: 403,
                            msg: 'http://dingyue.ws.126.net/misleading.png'
                        })
                    });
                }"""
            )
            raw = await page.evaluate(
                netease._PICUPLOAD_JS,  # noqa: SLF001
                ["aW1hZ2U=", "image/png", "body.png"],
            )
            assert json.loads(raw) == {"http_status": 403, "code": 403, "url": ""}

            await page.evaluate(
                """() => {
                    window.fetch = async () => ({
                        status: 200,
                        text: async () => JSON.stringify({
                            code: 200,
                            msg: 'succ',
                            data: {url: 'http://dingyue.ws.126.net/body.png'}
                        })
                    });
                }"""
            )
            raw = await page.evaluate(
                netease._PICUPLOAD_JS,  # noqa: SLF001
                ["aW1hZ2U=", "image/png", "body.png"],
            )
            assert json.loads(raw) == {
                "http_status": 200,
                "code": 200,
                "url": "http://dingyue.ws.126.net/body.png",
            }
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_netease_clear_fallback_reuses_uploaded_image(monkeypatch, no_sleep) -> None:
    publisher = NeteasePublisher()

    class Page:
        async def evaluate(self, script: str, _arg):
            if script == netease._CAN_INSERT_ATOMIC_IMAGES_JS:
                return True
            raise AssertionError("unexpected editor operation")

    page = Page()
    upload = AsyncMock(return_value="https://cdn.example/a.png")
    clear = AsyncMock(side_effect=[PlatformDownError("clear failed"), None])
    paste = AsyncMock(return_value=True)
    monkeypatch.setattr(publisher, "_is_draft_editor", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_upload_pic_via_api", upload)
    monkeypatch.setattr(publisher, "_clear_body_editor", clear)
    monkeypatch.setattr(bk, "synthetic_paste_html", paste)

    result = await publisher._fill_draft_body(  # noqa: SLF001
        page,
        _editor(page, kind="draft"),
        Article(
            title="标题",
            content="正文\n\n![配图](https://origin.example/a.png)",
            inline_images={"https://origin.example/a.png": "/tmp/a.png"},
        ),
        "正文\n\n![配图](https://origin.example/a.png)",
    )

    assert result.strategy == "clipboard_html"
    assert result.dispatched is True
    assert clear.await_count == 2
    upload.assert_awaited_once()
    paste.assert_awaited_once()
    assert "https://cdn.example/a.png" in paste.await_args.args[2]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("kind", "frame_scope"),
    [
        ("draft", "main"),
        ("quill", "main"),
        ("prosemirror", "main"),
        ("contenteditable", "main"),
        ("iframe", "iframe"),
    ],
)
async def test_netease_every_detected_editor_enters_shared_repair(
    monkeypatch, kind: str, frame_scope: str
) -> None:
    publisher = NeteasePublisher()
    root = object()
    page = object()
    editor = _editor(root, kind=kind, frame_scope=frame_scope)
    observed: dict[str, object] = {}

    async def execute(**kwargs):
        observed.update(kwargs)
        expected = bk.summarize_html_structure(
            _netease_compatible_html(netease.render_markdown_to_html("正文"))
        )
        return bk.BodyWriteResult(
            strategy="state_api",
            capability="rich_degraded",
            expected_structure=expected,
            actual_structure=expected,
            format_preserved=True,
            dispatched=True,
            draft_reloaded=False,
        )

    monkeypatch.setattr(
        publisher, "_resolve_body_editor", AsyncMock(return_value=editor)
    )
    monkeypatch.setattr(
        publisher, "_is_draft_editor", AsyncMock(return_value=kind == "draft")
    )
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)

    result = await publisher._fill_body(
        page, Article(title="标题", content="正文")
    )

    assert observed["authoritative_source"] == "正文"
    assert observed["capability"] == "rich_degraded"
    assert [path.strategy for path in observed["strategies"]] == [
        "state_api",
        "clipboard_html",
        "insert_html",
    ]
    assert "save_draft" not in observed
    assert "reload_draft" not in observed
    assert result is publisher._body_write_result
    assert publisher._body_write_result.draft_reloaded is False


@pytest.mark.asyncio
async def test_netease_failed_first_write_stops_without_fallback(
    monkeypatch, no_sleep
) -> None:
    publisher = NeteasePublisher()
    state = {"html": "", "clears": 0, "reloads": 0, "paste": 0, "insert": 0}

    class Page:
        async def evaluate(self, script: str, arg):
            if script == netease._CLEAR_EDITOR_JS:
                state["clears"] += 1
                state["html"] = ""
                return True
            if script == netease._SET_EDITOR_HTML_JS:
                state["insert"] += 1
                state["html"] = arg[1]
                return "insertHTML"
            raise AssertionError("unexpected script")

        async def reload(self, **_kwargs) -> None:
            state["reloads"] += 1

    async def paste(_page, _selector: str, _html: str) -> bool:
        state["paste"] += 1
        state["html"] = "<p>partial</p>"
        return True

    async def saved(_page) -> bool:
        return True

    async def noop(*_args, **_kwargs):
        return None

    async def selector(*_args, **_kwargs) -> str:
        return ".public-DraftEditor-content"

    async def yes(*_args, **_kwargs) -> bool:
        return True

    monkeypatch.setattr(bk, "synthetic_paste_html", paste)
    monkeypatch.setattr(publisher, "_wait_spa_rendered", noop)
    page = Page()
    monkeypatch.setattr(
        publisher,
        "_resolve_body_editor",
        AsyncMock(return_value=_editor(page, kind="draft")),
    )
    monkeypatch.setattr(publisher, "_is_draft_editor", yes)

    with pytest.raises(FormatRepairExhaustedError):
        await publisher._fill_draft_body(
            page,
            ".public-DraftEditor-content",
            Article(title="标题", content="## 章节\n\n**重点**\n\n- 第一项\n- 第二项"),
            "## 章节\n\n**重点**\n\n- 第一项\n- 第二项",
        )
    assert state["clears"] == 1
    assert state["paste"] == 0
    assert state["insert"] == 0
    assert state["reloads"] == 0


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "main_failure",
    ["dispatch-failed", "partial-write"],
)
async def test_netease_first_write_result_does_not_dispatch_again(
    monkeypatch, no_sleep, main_failure: str
) -> None:
    """Exercise the real NetEase callbacks, not a mocked repair result."""
    publisher = NeteasePublisher()
    state = {"html": "", "main": 0, "paste": 0, "insert": 0, "reload": 0}

    class Page:
        async def evaluate(self, script: str, arg):
            if script == netease._CLEAR_DRAFT_FIBER_JS:
                state["html"] = ""
                return "ok"
            if script == netease._SET_DRAFT_FIBER_JS:
                state["main"] += 1
                if main_failure == "partial-write":
                    state["html"] = "<p>只有局部正文</p>"
                    return "ok"
                return "no-fiber"
            if script == netease._SET_EDITOR_HTML_JS:
                state["insert"] += 1
                state["html"] = arg[1]
                return "insertHTML"
            raise AssertionError("unexpected script")

        async def reload(self, **_kwargs) -> None:
            state["reload"] += 1

    page = Page()
    editor = _editor(page, kind="draft")

    async def paste(_root, _selector: str, html: str) -> bool:
        state["paste"] += 1
        state["html"] = html
        return True

    monkeypatch.setattr(bk, "synthetic_paste_html", paste)
    monkeypatch.setattr(publisher, "_is_draft_editor", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_wait_spa_rendered", AsyncMock())
    monkeypatch.setattr(
        publisher, "_resolve_body_editor", AsyncMock(return_value=editor)
    )

    if main_failure == "dispatch-failed":
        with pytest.raises(FormatRepairExhaustedError):
            await publisher._fill_draft_body(
                page, editor,
                Article(title="标题", content="## 章节\n\n**完整正文**\n\n- 第一项\n- 第二项"),
                "## 章节\n\n**完整正文**\n\n- 第一项\n- 第二项",
            )
    else:
        result = await publisher._fill_draft_body(
            page, editor,
            Article(title="标题", content="## 章节\n\n**完整正文**\n\n- 第一项\n- 第二项"),
            "## 章节\n\n**完整正文**\n\n- 第一项\n- 第二项",
        )
        assert result.strategy == "state_api"
        assert result.dispatched is True
        assert result.format_preserved is False
    assert state["main"] == 1
    assert state["paste"] == state["insert"] == state["reload"] == 0




@pytest.mark.asyncio
async def test_netease_repair_exhaustion_has_safe_structure_summary(
    monkeypatch, no_sleep
) -> None:
    publisher = NeteasePublisher()
    state = {"html": "", "clears": 0, "saves": 0, "reloads": 0}

    class Page:
        async def evaluate(self, script: str, _arg):
            if script == netease._CLEAR_EDITOR_JS:
                state["clears"] += 1
                state["html"] = ""
                return True
            if script in (netease._SET_EDITOR_HTML_JS, netease._SET_DRAFT_FIBER_JS):
                return "failed"
            raise AssertionError("unexpected script")

        async def reload(self, **_kwargs) -> None:
            state["reloads"] += 1

    async def failed(*_args, **_kwargs) -> bool:
        return False

    async def save(_page) -> bool:
        state["saves"] += 1
        return True

    monkeypatch.setattr(bk, "synthetic_paste_html", failed)

    with pytest.raises(FormatRepairExhaustedError) as caught:
        await publisher._fill_draft_body(
            Page(),
            ".public-DraftEditor-content",
            Article(title="标题", content="## 章节\n\n**重点正文**"),
            "## 章节\n\n**重点正文**",
        )

    assert state == {"html": "", "clears": 1, "saves": 0, "reloads": 0}
    validation = caught.value.format_validation
    assert validation["reason"] == "format_repair_exhausted"
    assert validation["expected_structure"].bold >= 1
    assert validation["actual_structure"].heading == 0










@pytest.mark.asyncio
async def test_netease_two_stage_final_submit_clicks_each_control_once(
    monkeypatch, no_sleep
) -> None:
    publisher = NeteasePublisher()
    events: list[tuple[str, str]] = []
    first_clicks = 0

    class FinalButton:
        first = None

        def __init__(self) -> None:
            self.first = self
            self.clicks = 0

        async def click(self, **kwargs) -> None:
            assert kwargs == {"force": True, "timeout": 6000}
            self.clicks += 1

    class Page:
        def __init__(self) -> None:
            self.url = netease.DEFAULT_EDITOR_URL
            self.final_button = FinalButton()
            self.listeners: dict[str, list[object]] = {}

        def on(self, event: str, callback) -> None:
            self.listeners.setdefault(event, []).append(callback)

        def remove_listener(self, event: str, callback) -> None:
            self.listeners[event].remove(callback)

        def locator(self, selector: str) -> FinalButton:
            assert selector == '[data-geo-final-pub="1"]'
            return self.final_button

    page = Page()

    async def _noop(*_args, **_kwargs):
        return None

    async def _ready(*_args, **_kwargs) -> bool:
        return True

    async def _first_click(_page) -> bool:
        nonlocal first_clicks
        first_clicks += 1
        return True

    success_checks = 0

    async def _eval(_page, _script, *, default, _func, _arg):
        nonlocal success_checks
        if _func == netease._SUCCESS_MODAL_JS:
            success_checks += 1
            return "" if success_checks == 1 else "https://example.invalid/published"
        if _func == netease._SCOPED_SUCCESS_UI_JS:
            return ""
        if _func == netease._SCOPED_SUBMIT_ERROR_JS:
            return False
        return True

    async def _checkpoint(message: str, state: str) -> None:
        events.append((message, state))

    monkeypatch.setattr(publisher, "_wait_publish_button_clearing_alerts", _ready)
    monkeypatch.setattr(publisher, "_dismiss_tour", _noop)
    monkeypatch.setattr(publisher, "_dismiss_blocking_alert", _noop)
    monkeypatch.setattr(publisher, "_click_publish_button", _first_click)
    monkeypatch.setattr(bk, "eval_script", _eval)

    result = await publisher._click_publish_and_extract(
        page, Article(title="标题", content="正文"), _checkpoint
    )

    assert result == ("https://example.invalid/published", "", False, "scoped_success_ui")
    assert first_clicks == 1
    assert page.final_button.clicks == 1
    assert events == [
        ("提交网易号发布流程", "final_submit_started"),
        ("确认网易号二阶段最终发布", "final_submit_continuation"),
    ]
    assert page.listeners == {"request": [], "requestfinished": [], "response": []}


@pytest.mark.asyncio
async def test_netease_post_checkpoint_ambiguous_click_is_unknown_without_retry(
    monkeypatch,
) -> None:
    publisher = NeteasePublisher()
    page_events: list[str] = []
    checkpoints: list[tuple[str, str]] = []

    class Page:
        def on(self, event: str, _callback) -> None:
            page_events.append(f"on:{event}")

        def remove_listener(self, event: str, _callback) -> None:
            page_events.append(f"off:{event}")

    async def _noop(*_args, **_kwargs):
        return None

    async def _ready(*_args, **_kwargs) -> bool:
        return True

    click = AsyncMock(return_value=False)

    async def _checkpoint(message: str, state: str) -> None:
        checkpoints.append((message, state))

    monkeypatch.setattr(publisher, "_wait_publish_button_clearing_alerts", _ready)
    monkeypatch.setattr(publisher, "_dismiss_tour", _noop)
    monkeypatch.setattr(publisher, "_click_publish_button", click)
    monkeypatch.setattr(publisher, "_dismiss_blocking_alert", _noop)
    monkeypatch.setattr(publisher, "_classify_gate", AsyncMock(return_value=("", "")))
    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=False))
    monkeypatch.setattr(netease.asyncio, "sleep", AsyncMock())
    monkeypatch.setattr(netease, "_UNCERTAIN_CLICK_OBSERVE_SECONDS", 0.0)

    with pytest.raises(UnknownError, match="首个发布点击结果无法确认") as caught:
        await publisher._click_publish_and_extract(
            Page(), Article(title="标题", content="正文"), _checkpoint
        )

    assert caught.value.code.value == "unknown"
    click.assert_awaited_once()
    assert checkpoints == [("提交网易号发布流程", "final_submit_started")]
    assert page_events == [
        "on:request",
        "on:response",
            "on:requestfinished",
        "off:request",
        "off:response",
            "off:requestfinished",
    ]


@pytest.mark.asyncio
async def test_netease_new_scoped_success_ui_accepts_without_public_url(monkeypatch) -> None:
    publisher = NeteasePublisher()
    checkpoints: list[str] = []
    clicks = 0

    class Request:
        url = "https://mp.163.com/article/publish"
        method = "POST"

    class Page:
        def __init__(self) -> None:
            self.listeners: dict[str, list[object]] = {}

        def on(self, event, callback):
            self.listeners.setdefault(event, []).append(callback)

        def remove_listener(self, event, callback):
            self.listeners[event].remove(callback)

    page = Page()
    success_checks = 0

    async def evaluate(_page, _script, *, default, _func, _arg):
        nonlocal success_checks
        if _func == netease._SCOPED_SUCCESS_UI_JS:
            success_checks += 1
            return "" if success_checks == 1 else "已提交审核"
        return ""

    async def first_click(_page):
        nonlocal clicks
        clicks += 1
        for callback in page.listeners["request"]:
            callback(Request())
        return True

    async def checkpoint(_message, state):
        checkpoints.append(state)

    publisher._wait_publish_button_clearing_alerts = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._dismiss_tour = AsyncMock()  # noqa: SLF001
    publisher._dismiss_blocking_alert = AsyncMock()  # noqa: SLF001
    publisher._click_publish_button = first_click  # noqa: SLF001
    publisher._classify_gate = AsyncMock(return_value=("", ""))  # noqa: SLF001
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=False))
    monkeypatch.setattr(netease.asyncio, "sleep", AsyncMock())

    result = await publisher._click_publish_and_extract(
        page, Article(title="标题", content="正文"), checkpoint
    )

    assert result == ("", "", True, "scoped_success_ui")
    assert clicks == 1
    assert checkpoints == ["final_submit_started"]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("request_finished", "request_count", "accepted"),
    [(False, 1, False), (True, 1, True), (True, 2, False)],
)
async def test_netease_uncertain_first_click_accepts_loaded_content_list_without_second_click(
    monkeypatch, request_finished, request_count, accepted,
):
    publisher = NeteasePublisher()
    clicks = 0
    checkpoints = []
    monkeypatch.setattr(netease, "_UNCERTAIN_CLICK_OBSERVE_SECONDS", 0.5)

    class Page:
        def __init__(self):
            self.url = netease.DEFAULT_EDITOR_URL
            self.listeners = {}

        def on(self, event, callback):
            self.listeners[event] = callback

        def remove_listener(self, event, callback):
            if self.listeners.get(event) is callback:
                del self.listeners[event]

    page = Page()

    async def first_click(_page):
        nonlocal clicks
        clicks += 1
        for _ in range(request_count):
            request = type("Request", (), {
                "method": "POST",
                "url": "https://mp.163.com/article/publish",
            })()
            page.listeners["request"](request)
            page.listeners["response"](type("Response", (), {
                "request": request, "status": 200,
            })())
            if request_finished:
                page.listeners["requestfinished"](request)
        page.url = netease.DEFAULT_CONTENT_URL
        return False

    async def evaluate(_page, _script, *, default, _func, _arg):
        if _func == netease._CONTENT_LIST_READY_JS:
            return True
        return default

    async def checkpoint(message, state):
        checkpoints.append((message, state))

    publisher._wait_publish_button_clearing_alerts = AsyncMock(return_value=True)
    publisher._dismiss_tour = AsyncMock()
    publisher._dismiss_blocking_alert = AsyncMock()
    publisher._click_publish_button = first_click
    publisher._classify_gate = AsyncMock(return_value=("ok", ""))
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=False))

    if accepted:
        result = await publisher._click_publish_and_extract(
            page, Article(title="标题", content="正文"), checkpoint
        )
        assert result == ("", "", False, "post_submit_content_list")
    else:
        with pytest.raises(UnknownError, match="首个发布点击结果无法确认"):
            await publisher._click_publish_and_extract(
                page, Article(title="标题", content="正文"), checkpoint
            )
    assert clicks == 1
    assert checkpoints == [("提交网易号发布流程", "final_submit_started")]
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_netease_uncertain_click_keeps_observing_for_delayed_success(monkeypatch):
    publisher = NeteasePublisher()
    page = type("Page", (), {"url": netease.DEFAULT_EDITOR_URL})()
    listeners = {}
    page.on = lambda event, callback: listeners.__setitem__(event, callback)
    page.remove_listener = lambda event, callback: listeners.pop(event, None)
    clicks = 0
    success_checks = 0

    async def first_click(_page):
        nonlocal clicks
        clicks += 1
        return False  # 导航可能已收到点击，但浏览器没有返回确定结果。

    async def evaluate(_page, _script, *, default, _func, _arg):
        nonlocal success_checks
        if _func == netease._SCOPED_SUCCESS_UI_JS:
            success_checks += 1
            return "已提交审核" if success_checks == 3 else ""
        return default

    publisher._wait_publish_button_clearing_alerts = AsyncMock(return_value=True)
    publisher._dismiss_tour = AsyncMock()
    publisher._dismiss_blocking_alert = AsyncMock()
    publisher._click_publish_button = first_click
    publisher._classify_gate = AsyncMock(return_value=("ok", ""))
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=False))
    monkeypatch.setattr(netease.asyncio, "sleep", AsyncMock())
    monkeypatch.setattr(netease, "_UNCERTAIN_CLICK_OBSERVE_SECONDS", 0.2)

    result = await publisher._click_publish_and_extract(
        page, Article(title="标题", content="正文"), AsyncMock()
    )

    assert result == ("", "", True, "scoped_success_ui")
    assert success_checks == 3
    assert clicks == 1
    assert listeners == {}


@pytest.mark.asyncio
async def test_netease_failed_submit_response_vetoes_list_navigation(monkeypatch):
    publisher = NeteasePublisher()
    page = type("Page", (), {"url": netease.DEFAULT_EDITOR_URL})()
    listeners = {}
    page.on = lambda event, callback: listeners.__setitem__(event, callback)
    page.remove_listener = lambda event, callback: listeners.pop(event, None)
    request = type("Request", (), {
        "method": "POST", "url": "https://mp.163.com/article/publish",
    })()

    async def first_click(_page):
        listeners["request"](request)
        listeners["response"](type("Response", (), {"request": request, "status": 400})())
        page.url = netease.DEFAULT_CONTENT_URL
        return False

    async def evaluate(_page, _script, *, default, _func, _arg):
        if _func == netease._CONTENT_LIST_READY_JS:
            return True
        return default

    publisher._wait_publish_button_clearing_alerts = AsyncMock(return_value=True)
    publisher._dismiss_tour = AsyncMock()
    publisher._dismiss_blocking_alert = AsyncMock()
    publisher._click_publish_button = first_click
    monkeypatch.setattr(bk, "eval_script", evaluate)

    with pytest.raises(UnknownError, match="请求返回错误"):
        await publisher._click_publish_and_extract(
            page, Article(title="标题", content="正文"), AsyncMock()
        )


@pytest.mark.asyncio
async def test_netease_delayed_failed_response_vetoes_loaded_list(monkeypatch):
    publisher = NeteasePublisher()
    page = type("Page", (), {"url": netease.DEFAULT_EDITOR_URL})()
    listeners = {}
    page.on = lambda event, callback: listeners.__setitem__(event, callback)
    page.remove_listener = lambda event, callback: listeners.pop(event, None)
    request = type("Request", (), {
        "method": "POST", "url": "https://mp.163.com/article/publish",
    })()
    delayed_response = False

    async def first_click(_page):
        listeners["request"](request)
        page.url = netease.DEFAULT_CONTENT_URL
        return False

    async def evaluate(_page, _script, *, default, _func, _arg):
        nonlocal delayed_response
        if (_func == netease._SCOPED_SUCCESS_UI_JS and
                page.url == netease.DEFAULT_CONTENT_URL and not delayed_response):
            # The 4xx arrives only after the click has returned and the list
            # route is already visible. The response listener must still run.
            assert "response" in listeners
            listeners["response"](type("Response", (), {
                "request": request, "status": 400,
            })())
            delayed_response = True
        if _func == netease._CONTENT_LIST_READY_JS:
            return True
        return default

    publisher._wait_publish_button_clearing_alerts = AsyncMock(return_value=True)
    publisher._dismiss_tour = AsyncMock()
    publisher._dismiss_blocking_alert = AsyncMock()
    publisher._click_publish_button = first_click
    publisher._classify_gate = AsyncMock(return_value=("ok", ""))
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=False))

    with pytest.raises(UnknownError, match="请求返回错误"):
        await publisher._click_publish_and_extract(
            page, Article(title="标题", content="正文"), AsyncMock()
        )
    assert delayed_response
    assert listeners == {}


@pytest.mark.asyncio
@pytest.mark.parametrize("arrival", ["probe", "checkpoint"])
async def test_netease_first_click_submit_arrival_blocks_second_click(monkeypatch, arrival):
    publisher = NeteasePublisher()
    listeners = {}
    events = []
    request = type("Request", (), {
        "method": "POST", "url": "https://mp.163.com/article/publish",
    })()

    class Page:
        url = netease.DEFAULT_EDITOR_URL

        def on(self, event, callback):
            listeners[event] = callback

        def remove_listener(self, event, callback):
            listeners.pop(event, None)

        def locator(self, _selector):
            raise AssertionError("二阶段发布控件绝不能点击")

    page = Page()

    def arrive():
        listeners["request"](request)
        listeners["response"](type("Response", (), {
            "request": request, "status": 200,
        })())
        listeners["requestfinished"](request)
        page.url = netease.DEFAULT_CONTENT_URL

    async def evaluate(_page, _script, *, default, _func, _arg):
        if _func == netease._SCOPED_SUBMIT_ERROR_JS:
            return False
        if _func == netease._CONTENT_LIST_READY_JS:
            return True
        if isinstance(_func, str) and 'data-geo-final-pub' in _func:
            if arrival == "probe":
                arrive()
            return True
        return default

    async def checkpoint(message, state):
        events.append(state)
        if state == "final_submit_continuation" and arrival == "checkpoint":
            arrive()

    publisher._wait_publish_button_clearing_alerts = AsyncMock(return_value=True)
    publisher._dismiss_tour = AsyncMock()
    publisher._dismiss_blocking_alert = AsyncMock()
    publisher._click_publish_button = AsyncMock(return_value=True)
    publisher._classify_gate = AsyncMock(return_value=("ok", ""))
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=False))
    monkeypatch.setattr(netease.asyncio, "sleep", AsyncMock())

    assert await publisher._click_publish_and_extract(
        page, Article(title="标题", content="正文"), checkpoint
    ) == ("", "", False, "post_submit_content_list")
    assert events == (["final_submit_started"] if arrival == "probe" else
                      ["final_submit_started", "final_submit_continuation"])
    assert listeners == {}


@pytest.mark.asyncio
@pytest.mark.parametrize("receipt", [True, False])
async def test_netease_uncertain_second_click_requires_current_submit(monkeypatch, receipt):
    publisher = NeteasePublisher()
    listeners = {}
    events = []
    clicks = 0
    request = type("Request", (), {
        "method": "POST", "url": "https://mp.163.com/article/publish",
    })()

    class Page:
        url = netease.DEFAULT_EDITOR_URL

        def on(self, event, callback):
            listeners[event] = callback

        def remove_listener(self, event, callback):
            listeners.pop(event, None)

        def locator(self, _selector):
            return self

        @property
        def first(self):
            return self

        async def click(self, **_kwargs):
            nonlocal clicks
            clicks += 1
            if receipt:
                listeners["request"](request)
                listeners["response"](type("Response", (), {
                    "request": request, "status": 200,
                })())
                listeners["requestfinished"](request)
            self.url = netease.DEFAULT_CONTENT_URL
            raise RuntimeError("navigation destroyed click context")

    page = Page()

    async def evaluate(_page, _script, *, default, _func, _arg):
        if _func == netease._SCOPED_SUBMIT_ERROR_JS:
            return False
        if _func == netease._CONTENT_LIST_READY_JS:
            return True
        if isinstance(_func, str) and 'data-geo-final-pub' in _func:
            return True
        return default

    async def checkpoint(_message, state):
        events.append(state)

    publisher._wait_publish_button_clearing_alerts = AsyncMock(return_value=True)
    publisher._dismiss_tour = AsyncMock()
    publisher._dismiss_blocking_alert = AsyncMock()
    publisher._click_publish_button = AsyncMock(return_value=True)
    publisher._classify_gate = AsyncMock(return_value=("ok", ""))
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=False))
    monkeypatch.setattr(netease.asyncio, "sleep", AsyncMock())
    if not receipt:
        monkeypatch.setattr(netease, "_UNCERTAIN_CLICK_OBSERVE_SECONDS", 0.02)

    if receipt:
        assert await publisher._click_publish_and_extract(
            page, Article(title="标题", content="正文"), checkpoint
        ) == ("", "", False, "post_submit_content_list")
    else:
        with pytest.raises(UnknownError, match="确认发布点击结果无法确认"):
            await publisher._click_publish_and_extract(
                page, Article(title="标题", content="正文"), checkpoint
            )
    assert clicks == 1
    assert events == ["final_submit_started", "final_submit_continuation"]
    assert listeners == {}


@pytest.mark.asyncio
async def test_netease_content_list_without_fresh_submit_request_stays_unknown(monkeypatch):
    publisher = NeteasePublisher()
    page = type("Page", (), {"url": netease.DEFAULT_EDITOR_URL})()
    page.on = lambda _event, _callback: None
    page.remove_listener = lambda _event, _callback: None

    async def first_click(_page):
        page.url = netease.DEFAULT_CONTENT_URL
        return False

    async def evaluate(_page, _script, *, default, _func, _arg):
        if _func == netease._CONTENT_LIST_READY_JS:
            return True
        return default

    publisher._wait_publish_button_clearing_alerts = AsyncMock(return_value=True)
    publisher._dismiss_tour = AsyncMock()
    publisher._dismiss_blocking_alert = AsyncMock()
    publisher._click_publish_button = first_click
    publisher._classify_gate = AsyncMock(return_value=("ok", ""))
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=False))
    monkeypatch.setattr(netease, "_UNCERTAIN_CLICK_OBSERVE_SECONDS", 0.0)

    with pytest.raises(UnknownError, match="禁止再次点击"):
        await publisher._click_publish_and_extract(
            page, Article(title="标题", content="正文"), AsyncMock()
        )


@pytest.mark.asyncio
async def test_netease_unsettled_submit_request_does_not_promote_old_list(monkeypatch):
    publisher = NeteasePublisher()
    page = type("Page", (), {"url": netease.DEFAULT_EDITOR_URL})()
    listeners = {}
    page.on = lambda event, callback: listeners.__setitem__(event, callback)
    page.remove_listener = lambda event, callback: listeners.pop(event, None)

    async def first_click(_page):
        listeners["request"](type("Request", (), {
            "method": "POST", "url": "https://mp.163.com/article/publish",
        })())
        page.url = netease.DEFAULT_CONTENT_URL
        return False

    async def evaluate(_page, _script, *, default, _func, _arg):
        if _func == netease._CONTENT_LIST_READY_JS:
            return True
        return default

    publisher._wait_publish_button_clearing_alerts = AsyncMock(return_value=True)
    publisher._dismiss_tour = AsyncMock()
    publisher._dismiss_blocking_alert = AsyncMock()
    publisher._click_publish_button = first_click
    publisher._classify_gate = AsyncMock(return_value=("ok", ""))
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=False))
    monkeypatch.setattr(netease, "_UNCERTAIN_CLICK_OBSERVE_SECONDS", 0.03)
    monkeypatch.setattr(netease.asyncio, "sleep", AsyncMock())

    with pytest.raises(UnknownError, match="禁止再次点击"):
        await publisher._click_publish_and_extract(
            page, Article(title="标题", content="正文"), AsyncMock()
        )
    assert listeners == {}


@pytest.mark.asyncio
async def test_netease_preclick_old_request_cannot_prove_new_submit(monkeypatch):
    publisher = NeteasePublisher()
    page = type("Page", (), {"url": netease.DEFAULT_EDITOR_URL})()
    listeners = {}
    page.on = lambda event, callback: listeners.__setitem__(event, callback)
    page.remove_listener = lambda event, callback: listeners.pop(event, None)
    old_request = type("Request", (), {
        "method": "POST", "url": "https://mp.163.com/article/publish",
    })()

    async def checkpoint(_message, _state):
        # This request predates the current final click.
        listeners["request"](old_request)
        listeners["response"](type("Response", (), {
            "request": old_request, "status": 200,
        })())

    async def first_click(_page):
        page.url = netease.DEFAULT_CONTENT_URL
        return False

    async def evaluate(_page, _script, *, default, _func, _arg):
        if _func == netease._CONTENT_LIST_READY_JS:
            return True
        return default

    publisher._wait_publish_button_clearing_alerts = AsyncMock(return_value=True)
    publisher._dismiss_tour = AsyncMock()
    publisher._dismiss_blocking_alert = AsyncMock()
    publisher._click_publish_button = first_click
    publisher._classify_gate = AsyncMock(return_value=("ok", ""))
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=False))
    monkeypatch.setattr(netease, "_UNCERTAIN_CLICK_OBSERVE_SECONDS", 0.03)
    monkeypatch.setattr(netease.asyncio, "sleep", AsyncMock())

    with pytest.raises(UnknownError, match="禁止再次点击"):
        await publisher._click_publish_and_extract(
            page, Article(title="标题", content="正文"), checkpoint
        )
    assert listeners == {}


@pytest.mark.asyncio
async def test_netease_navigation_before_list_render_never_clicks_second_phase(monkeypatch):
    publisher = NeteasePublisher()
    page = type("Page", (), {"url": netease.DEFAULT_EDITOR_URL})()
    page.on = lambda _event, _callback: None
    page.remove_listener = lambda _event, _callback: None

    async def first_click(_page):
        page.url = netease.DEFAULT_CONTENT_URL
        return True

    async def evaluate(_page, _script, *, default, _func, _arg):
        return default

    publisher._wait_publish_button_clearing_alerts = AsyncMock(return_value=True)
    publisher._dismiss_tour = AsyncMock()
    publisher._dismiss_blocking_alert = AsyncMock()
    publisher._click_publish_button = first_click
    publisher._classify_gate = AsyncMock(side_effect=PlatformDownError("stop"))
    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(netease.asyncio, "sleep", AsyncMock())
    checkpoint = AsyncMock()

    with pytest.raises(PlatformDownError, match="stop"):
        await publisher._click_publish_and_extract(
            page, Article(title="标题", content="正文"), checkpoint
        )
    assert [call.args[1] for call in checkpoint.await_args_list] == ["final_submit_started"]


@pytest.mark.asyncio
async def test_netease_content_list_navigation_is_vetoed_by_fresh_error(monkeypatch):
    publisher = NeteasePublisher()
    page = type("Page", (), {"url": netease.DEFAULT_EDITOR_URL})()
    clicks = 0

    async def first_click(_page):
        nonlocal clicks
        clicks += 1
        page.url = netease.DEFAULT_CONTENT_URL
        return False

    async def evaluate(_page, _script, *, default, _func, _arg):
        if _func == netease._SCOPED_SUBMIT_ERROR_JS:
            return clicks > 0
        if _func == netease._CONTENT_LIST_READY_JS:
            return True
        return default

    page.on = lambda _event, _callback: None
    page.remove_listener = lambda _event, _callback: None
    publisher._wait_publish_button_clearing_alerts = AsyncMock(return_value=True)
    publisher._dismiss_tour = AsyncMock()
    publisher._dismiss_blocking_alert = AsyncMock()
    publisher._click_publish_button = first_click
    monkeypatch.setattr(bk, "eval_script", evaluate)

    with pytest.raises(ContentRejectedError, match="平台错误提示"):
        await publisher._click_publish_and_extract(
            page, Article(title="标题", content="正文"), AsyncMock()
        )
    assert clicks == 1


@pytest.mark.asyncio
async def test_netease_stale_success_ui_blocks_before_submit(monkeypatch) -> None:
    publisher = NeteasePublisher()
    publisher._wait_publish_button_clearing_alerts = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._dismiss_tour = AsyncMock()  # noqa: SLF001
    publisher._click_publish_button = AsyncMock()  # noqa: SLF001

    async def evaluate(_page, _script, *, default, _func, _arg):
        return "发布成功" if _func == netease._SCOPED_SUCCESS_UI_JS else ""

    monkeypatch.setattr(bk, "eval_script", evaluate)
    checkpoint = AsyncMock()

    with pytest.raises(PlatformDownError, match="发布前已有成功提示"):
        await publisher._click_publish_and_extract(
            object(), Article(title="标题", content="正文"), checkpoint
        )
    checkpoint.assert_not_awaited()
    publisher._click_publish_button.assert_not_awaited()  # noqa: SLF001


@pytest.mark.asyncio
async def test_netease_post_checkpoint_result_timeout_is_unknown_without_retry(
    monkeypatch,
) -> None:
    publisher = NeteasePublisher()
    checkpoints: list[tuple[str, str]] = []
    first_clicks = 0

    class Request:
        url = "https://mp.163.com/article/publish"
        method = "POST"

    class Page:
        def __init__(self) -> None:
            self.listeners: dict[str, list[object]] = {}

        def on(self, event: str, callback) -> None:
            self.listeners.setdefault(event, []).append(callback)

        def remove_listener(self, event: str, callback) -> None:
            self.listeners[event].remove(callback)

        def emit(self, event: str, value: object) -> None:
            for callback in list(self.listeners.get(event, [])):
                callback(value)

    class Loop:
        def __init__(self) -> None:
            self.times = iter((0.0, 91.0))

        def time(self) -> float:
            return next(self.times)

    class AsyncioFacade:
        def __init__(self) -> None:
            self.loop = Loop()

        def get_event_loop(self) -> Loop:
            return self.loop

        async def sleep(self, _seconds: float) -> None:
            return None

    page = Page()

    async def _noop(*_args, **_kwargs):
        return None

    async def _ready(*_args, **_kwargs) -> bool:
        return True

    async def _first_click(_page) -> bool:
        nonlocal first_clicks
        first_clicks += 1
        page.emit("request", Request())
        return True

    async def _checkpoint(message: str, state: str) -> None:
        checkpoints.append((message, state))

    monkeypatch.setattr(publisher, "_wait_publish_button_clearing_alerts", _ready)
    monkeypatch.setattr(publisher, "_dismiss_tour", _noop)
    monkeypatch.setattr(publisher, "_dismiss_blocking_alert", _noop)
    monkeypatch.setattr(publisher, "_click_publish_button", _first_click)
    monkeypatch.setattr(netease, "asyncio", AsyncioFacade())

    with pytest.raises(UnknownError, match="点发布后未检测到成功信号") as caught:
        await publisher._click_publish_and_extract(
            page, Article(title="标题", content="正文"), _checkpoint
        )

    assert caught.value.code.value == "unknown"
    assert first_clicks == 1
    assert checkpoints == [("提交网易号发布流程", "final_submit_started")]
    assert page.listeners == {"request": [], "requestfinished": [], "response": []}


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("priority", "frame_scope"),
    [("dedicated", "main"), ("framework", "iframe")],
)
async def test_netease_resolver_preserves_dedicated_precedence_and_detector_iframe(
    monkeypatch, priority: str, frame_scope: str
) -> None:
    page = object()
    root = object()
    resolved = _editor(root, priority=priority, frame_scope=frame_scope)
    resolver = AsyncMock(return_value=resolved)
    monkeypatch.setattr(netease.fk, "resolve_body_editor", resolver)

    actual = await NeteasePublisher()._resolve_body_editor(page, timeout=7.5)

    assert actual is resolved
    assert actual.root is root
    assert resolver.await_args.args == (page, netease.IN_PAGE_EDITOR_CANDIDATES)
    assert resolver.await_args.kwargs == {
        "timeout": 7.5,
        "marker": "data-geo-netease-body",
        "compact_dedicated_selectors": tuple(netease.IN_PAGE_EDITOR_CANDIDATES),
    }
    assert netease.IN_PAGE_EDITOR_CANDIDATES == [
        ".public-DraftEditor-content",
        ".ql-editor",
        ".ProseMirror",
    ]


@pytest.mark.asyncio
async def test_netease_resolver_accepts_compact_draft_editor_with_chrome_error_child_frame(
    monkeypatch,
) -> None:
    class CompactDraftCandidate:
        def __init__(self) -> None:
            self.markers: set[str] = set()

        async def is_visible(self) -> bool:
            return True

        async def evaluate(self, script: str, options=None):
            if script == netease.fk._INSPECT_EDITOR_JS:  # noqa: SLF001
                return {
                    "eligible": options["tier"] == "dedicated_compact",
                    "kind": "draftjs",
                    "tag_name": "div",
                }
            if script == netease.fk._SET_EDITOR_MARKER_JS:  # noqa: SLF001
                self.markers.add(str(options))
                return None
            if "el.disabled || el.readOnly" in script:
                return False
            if "el.isContentEditable" in script:
                return True
            raise AssertionError(f"unexpected script: {script}")

    class CandidateList:
        def __init__(self, items: list[CompactDraftCandidate]) -> None:
            self.items = items

        async def count(self) -> int:
            return len(self.items)

        def nth(self, index: int) -> CompactDraftCandidate:
            return self.items[index]

        async def evaluate_all(self, _script: str, marker: str) -> None:
            for item in self.items:
                item.markers.discard(marker)

    candidate = CompactDraftCandidate()

    class MainFrame:
        url = "https://mp.163.com/subscribe_v4/index.html#/article-publish"

        def locator(self, selector: str) -> CandidateList:
            if selector == ".public-DraftEditor-content":
                return CandidateList([candidate])
            if selector == '[data-geo-netease-body="1"]':
                return CandidateList([candidate] if "data-geo-netease-body" in candidate.markers else [])
            return CandidateList([])

    class ErrorChildFrame:
        url = "chrome-error://chromewebdata"

        def locator(self, _selector: str):
            raise RuntimeError("error child frame should not be probed")

    page = type("Page", (), {"frames": [MainFrame(), ErrorChildFrame()]})()
    publisher = NeteasePublisher()
    monkeypatch.setattr(publisher, "_in_page_editor", AsyncMock(return_value=".public-DraftEditor-content"))

    resolved = await publisher._resolve_body_editor(page, timeout=0)

    assert resolved is not None
    assert resolved.priority == "dedicated"
    assert resolved.frame_scope == "main"
    assert resolved.selector == '[data-geo-netease-body="1"]'
    assert resolved.root is page
    assert candidate.markers == {"data-geo-netease-body"}


@pytest.mark.asyncio
@pytest.mark.parametrize("probe_reason", ["no-fiber", "no-comp", "no-convertFromHTML"])
async def test_netease_draft_skips_unavailable_state_api_and_uses_clipboard_html(
    monkeypatch, no_sleep, probe_reason: str
) -> None:
    publisher = NeteasePublisher()
    evaluated: list[str] = []

    class Page:
        async def evaluate(self, script: str, _arg=None):
            evaluated.append(script)
            if script == netease._CAN_SET_DRAFT_FIBER_JS:  # noqa: SLF001
                return probe_reason
            if script == netease._SET_DRAFT_FIBER_JS:  # noqa: SLF001
                raise AssertionError("state_api must not be dispatched when pre-write probe fails")
            if script == netease._CLEAR_EDITOR_JS:  # noqa: SLF001
                return True
            if script == netease._CLEAR_DRAFT_FIBER_JS:  # noqa: SLF001
                return "no-fiber"
            return None

    page = Page()
    paste = AsyncMock(return_value=True)
    monkeypatch.setattr(publisher, "_is_draft_editor", AsyncMock(return_value=True))
    monkeypatch.setattr(bk, "synthetic_paste_html", paste)

    result = await publisher._fill_draft_body(  # noqa: SLF001
        page,
        _editor(page, kind="draft"),
        Article(title="标题", content="第一段正文内容。\n\n第二段正文内容。"),
        "第一段正文内容。\n\n第二段正文内容。",
    )

    assert result.strategy == "clipboard_html"
    assert result.dispatched is True
    paste.assert_awaited_once()
    assert netease._CAN_SET_DRAFT_FIBER_JS in evaluated  # noqa: SLF001
    assert netease._SET_DRAFT_FIBER_JS not in evaluated  # noqa: SLF001


@pytest.mark.parametrize("global_name", ["webpackJsonpCustom", "webpackChunkEditor"])
@pytest.mark.parametrize("export_kind", ["raw", "default"])
def test_netease_atomic_images_scan_dynamic_webpack_repeatedly(global_name, export_kind) -> None:
    import shutil
    import subprocess

    node = shutil.which("node")
    if not node:
        pytest.skip("node runtime unavailable")

    runner = f"""
    const probe = {netease._CAN_INSERT_ATOMIC_IMAGES_JS};
    const insert = {netease._INSERT_ATOMIC_IMAGES_JS};
    const globalName = {global_name!r}, exportKind = {export_kind!r};
    """ + r"""
    const assert = require('node:assert/strict');
    const seen = new Set();
    const cache = {};
    const req = {c: cache};
    globalThis.window = {
        webpackJsonpUnrelated: {push() { throw Error('unavailable runtime'); }},
        [globalName]: {push([[chunkId], modules, runtime]) {
            if (seen.has(chunkId)) return;
            seen.add(chunkId);
            if (globalName.startsWith('webpackChunk')) runtime(req);
            else modules[runtime[0][0]]({}, {}, req);
        }},
    };
    const block = {getText: () => 'marker', getKey: () => 'block', getLength: () => 6};
    const content = {
        getBlockMap: () => [block], createEntity: () => content,
        getLastCreatedEntityKey: () => 'entity', mergeEntityData() {},
    };
    let changes = 0, inserts = 0;
    const props = {editorState: {getCurrentContent: () => content}, onChange() { changes++; }};
    globalThis.document = {querySelector: () => ({__reactFiber$test: {memoizedProps: props}})};
    const draft = {
        AtomicBlockUtils: {insertAtomicBlock(state) { inserts++; return state; }},
        EditorState: {forceSelection: state => state, set: state => state},
        SelectionState: {createEmpty: () => ({merge: selection => selection})},
        Modifier: {},
    };
    const args = ['.ed', [{marker: 'marker', url: 'https://cdn.example/a.png'}]];
    for (const key of Object.keys(draft)) {
        cache.partial = {exports: {...draft, [key]: null}};
        assert.equal(probe(), false);
        assert.equal(insert(args), 'no-draft-module');
    }
    cache.partial = {exports: {...draft, AtomicBlockUtils: {insertAtomicBlock: true}}};
    assert.equal(probe(), false);
    assert.equal(insert(args), 'no-draft-module');
    cache.editor = {exports: exportKind === 'raw' ? draft : {default: draft}};
    for (let attempt = 0; attempt < 2; attempt++) {
        assert.equal(probe(), true);
        assert.equal(insert(args), 'ok:1:placed1');
    }
    assert.equal(inserts, 2);
    assert.equal(changes, 2);
    """
    subprocess.run([node, "-e", runner], check=True)


@pytest.mark.parametrize("global_kind", ["webpackJsonp", "webpackChunk"])
def test_netease_can_set_draft_fiber_js_supports_webpack4_and_webpack5(global_kind: str) -> None:
    import shutil
    import subprocess

    node = shutil.which("node")
    if not node:
        pytest.skip("node runtime unavailable")

    js_probe = netease._CAN_SET_DRAFT_FIBER_JS  # noqa: SLF001
    runner = f"""
    const fn = {js_probe};
    const convertFromHTML = (html) => ({{ contentBlocks: [], entityMap: {{}} }});
    const fakeReq = {{ c: {{ m1: {{ exports: {{ convertFromHTML }} }} }} }};
    const fakeEl = {{
        __reactFiber$1: {{
            memoizedProps: {{
                editorState: {{ constructor: {{}}, getCurrentContent: () => ({{ constructor: {{}} }}) }},
                onChange: () => {{}},
            }},
            return: null,
        }},
    }};
    globalThis.document = {{ querySelector: (sel) => (sel === '.ed' ? fakeEl : null) }};
    globalThis.window = {{}};
    if ({global_kind!r} === 'webpackJsonp') {{
        globalThis.window.webpackJsonpCustom = {{
            push(entry) {{
                const [ids, modules, exec] = entry;
                if (!Array.isArray(exec)) throw new TypeError('webpack4 expects array 3rd arg');
                const id = exec[0][0];
                modules[id]({{}}, {{}}, fakeReq);
            }},
        }};
    }} else {{
        globalThis.window.webpackChunkCustom = {{
            push(entry) {{
                const [ids, modules, runtime] = entry;
                if (typeof runtime !== 'function') throw new TypeError('webpack5 expects function 3rd arg');
                runtime(fakeReq);
            }},
        }};
    }}
    process.stdout.write(String(fn('.ed')));
    """
    proc = subprocess.run([node, "-e", runner], capture_output=True, text=True, check=True)
    assert proc.stdout == "ok"


@pytest.mark.asyncio
async def test_netease_second_phase_polls_delayed_panel_and_clicks_once(
    monkeypatch, no_sleep
) -> None:
    publisher = NeteasePublisher()
    events: list[tuple[str, str]] = []
    probes = 0

    class FinalButton:
        def __init__(self) -> None:
            self.first = self
            self.clicks = 0

        async def click(self, **kwargs) -> None:
            assert kwargs == {"force": True, "timeout": 6000}
            self.clicks += 1

    class Page:
        def __init__(self) -> None:
            self.url = netease.DEFAULT_EDITOR_URL
            self.final_button = FinalButton()
            self.listeners: dict[str, list[object]] = {}

        def on(self, event: str, callback) -> None:
            self.listeners.setdefault(event, []).append(callback)

        def remove_listener(self, event: str, callback) -> None:
            self.listeners[event].remove(callback)

        def locator(self, selector: str) -> FinalButton:
            assert selector == '[data-geo-final-pub="1"]'
            return self.final_button

    page = Page()
    success_checks = 0

    async def _eval(_page, _script, *, default, _func, _arg):
        nonlocal probes, success_checks
        if _func == netease._SUCCESS_MODAL_JS:
            success_checks += 1
            return "" if success_checks == 1 else "https://example.invalid/published"
        if _func == netease._SCOPED_SUCCESS_UI_JS:
            return ""
        if _func == netease._SCOPED_SUBMIT_ERROR_JS:
            return False
        if _func == netease._MARK_SECOND_PHASE_PUBLISH_JS:
            probes += 1
            return "no_panel" if probes < 3 else "marked"
        return default

    async def _checkpoint(message: str, state: str) -> None:
        events.append((message, state))

    monkeypatch.setattr(publisher, "_wait_publish_button_clearing_alerts", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_blocking_alert", AsyncMock())
    monkeypatch.setattr(publisher, "_click_publish_button", AsyncMock(return_value=True))
    monkeypatch.setattr(bk, "eval_script", _eval)

    result = await publisher._click_publish_and_extract(
        page, Article(title="标题", content="正文"), _checkpoint
    )

    assert result == ("https://example.invalid/published", "", False, "scoped_success_ui")
    assert probes == 3
    assert page.final_button.clicks == 1
    assert events == [
        ("提交网易号发布流程", "final_submit_started"),
        ("确认网易号二阶段最终发布", "final_submit_continuation"),
    ]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("probe_state", "want_substage"),
    [
        ("validation_blocked", "netease_second_phase_validation_blocked"),
        ("button_ambiguous", "netease_second_phase_button_ambiguous"),
        ("panel_no_button", "netease_second_phase_panel_no_button"),
        ("no_panel", "netease_second_phase_no_panel"),
    ],
)
async def test_netease_second_phase_records_bounded_failure_substage(
    monkeypatch, no_sleep, probe_state: str, want_substage: str
) -> None:
    publisher = NeteasePublisher()
    events: list[tuple[str, str]] = []

    class Page:
        def __init__(self) -> None:
            self.url = netease.DEFAULT_EDITOR_URL
            self.listeners: dict[str, list[object]] = {}

        def on(self, event: str, callback) -> None:
            self.listeners.setdefault(event, []).append(callback)

        def remove_listener(self, event: str, callback) -> None:
            self.listeners[event].remove(callback)

    page = Page()

    async def _eval(_page, _script, *, default, _func, _arg):
        if _func in (netease._SUCCESS_MODAL_JS, netease._SCOPED_SUCCESS_UI_JS):
            return ""
        if _func == netease._SCOPED_SUBMIT_ERROR_JS:
            return False
        if _func == netease._MARK_SECOND_PHASE_PUBLISH_JS:
            return probe_state
        return default

    async def _checkpoint(message: str, state: str) -> None:
        events.append((message, state))

    monkeypatch.setattr(publisher, "_wait_publish_button_clearing_alerts", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_blocking_alert", AsyncMock())
    monkeypatch.setattr(publisher, "_click_publish_button", AsyncMock(return_value=True))
    monkeypatch.setattr(bk, "eval_script", _eval)

    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(UnknownError):
            await publisher._click_publish_and_extract(
                page, Article(title="标题", content="正文"), _checkpoint
            )
        assert trace.failure_substage == want_substage
        assert events == [("提交网易号发布流程", "final_submit_started")]
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.parametrize(
    ("scenario", "want"),
    [
        ("section_confirm", "marked"),
        ("ignore_first_button", "panel_no_button"),
        ("ignore_self_editor_panel", "no_panel"),
        ("validation_cover", "validation_blocked"),
        ("ambiguous_buttons", "button_ambiguous"),
    ],
)
def test_netease_mark_second_phase_js_scenarios(scenario: str, want: str) -> None:
    import shutil
    import subprocess

    node = shutil.which("node")
    if not node:
        pytest.skip("node runtime unavailable")

    js_fn = netease._MARK_SECOND_PHASE_PUBLISH_JS  # noqa: SLF001
    runner = f"""
    const fn = {js_fn};
    globalThis.getComputedStyle = () => ({{ display: 'block', visibility: 'visible', opacity: '1' }});
    const mkBtn = (text, attrs={{}}) => ({{
        offsetParent: {{}},
        disabled: false,
        className: '',
        textContent: text,
        attrs: {{ ...attrs }},
        getAttribute(k) {{ return this.attrs[k] ?? null; }},
        setAttribute(k, v) {{ this.attrs[k] = String(v); }},
        removeAttribute(k) {{ delete this.attrs[k]; }},
        getBoundingClientRect() {{ return {{ width: 80, height: 32 }}; }},
    }});
    const mkPanel = (text, btns, hasEditor=false, selfAttrs={{}}) => ({{
        offsetParent: {{}},
        innerText: text,
        textContent: text,
        attrs: {{ ...selfAttrs }},
        getAttribute(k) {{ return this.attrs[k] ?? null; }},
        matches(sel) {{ return sel.includes('data-geo-netease-body') && this.attrs['data-geo-netease-body'] === '1'; }},
        getBoundingClientRect() {{ return {{ width: 400, height: 300 }}; }},
        querySelector(sel) {{ return hasEditor && sel.includes('DraftEditor') ? {{}} : null; }},
        querySelectorAll(sel) {{ return sel.includes('button') ? btns : []; }},
    }});
    let panels = [], notices = [];
    if ({scenario!r} === 'section_confirm') {{
        panels = [mkPanel('发文前检测 确认信息', [mkBtn('发布', {{'data-geo-pub':'1'}}), mkBtn('确认发布')])];
    }} else if ({scenario!r} === 'ignore_first_button') {{
        panels = [mkPanel('发文前检测', [mkBtn('发布', {{'data-geo-pub':'1'}})])];
    }} else if ({scenario!r} === 'ignore_self_editor_panel') {{
        panels = [mkPanel('发文前检测', [mkBtn('确认发布')], false, {{'data-geo-netease-body': '1'}})];
    }} else if ({scenario!r} === 'validation_cover') {{
        notices = [mkPanel('请选择封面图后再发布', [])];
    }} else if ({scenario!r} === 'ambiguous_buttons') {{
        panels = [mkPanel('发布设置', [mkBtn('发布'), mkBtn('立即发布')])];
    }}
    globalThis.document = {{
        querySelectorAll(sel) {{
            if (sel.includes('data-geo-final-pub')) return [];
            if (sel.includes('publish-check')) return panels;
            if (sel.includes('role=alert')) return notices;
            return [];
        }},
    }};
    process.stdout.write(String(fn()));
    """
    proc = subprocess.run([node, "-e", runner], capture_output=True, text=True, check=True)
    assert proc.stdout == want


@pytest.mark.parametrize(
    ("scenario", "want", "target"),
    [
        ("primary", "marked", "primary"),
        ("replaced", "marked", "replacement"),
        ("board_hidden", "no_panel", None),
        ("board_loading", "no_panel", None),
        ("area_loading", "no_panel", None),
        ("title_loading", "no_panel", None),
        ("loading_with_error", "no_panel", None),
        ("hard_rule", "validation_blocked", None),
        ("ambiguous", "button_ambiguous", None),
        ("duplicate_marker", "button_ambiguous", None),
        ("disabled", "panel_no_button", None),
        ("primary_disabled_no_fallback", "panel_no_button", None),
    ],
)
def test_netease_second_phase_assistant_board(scenario, want, target) -> None:
    import shutil
    import subprocess

    node = shutil.which("node")
    if not node:
        pytest.skip("node runtime unavailable")

    runner = f"""
    const probe = {netease._MARK_SECOND_PHASE_PUBLISH_JS};
    const scenario = {scenario!r};
    """ + """
    globalThis.getComputedStyle = () => ({display: 'block', visibility: 'visible', opacity: '1'});
    const scrolled = [];
    const element = (selector, textContent, shown = true) => ({
        selector, textContent, offsetParent: shown ? {} : null, children: [], attrs: {},
        getAttribute(key) { return this.attrs[key] ?? null; },
        setAttribute(key, value) { this.attrs[key] = value; },
        scrollIntoView() { scrolled.push(this.id); },
        querySelectorAll(query) {
            return this.children.filter(child => query.split(',').some(part => part.trim() === child.selector));
        },
    });
    const area = element('.assistent-area', '发文助手小易');
    const board = element('.assistent-board', '重新检测', scenario !== 'board_hidden');
    board.closest = selector => selector === '.assistent-area' ? area : null;
    board.children = [element('.loading', '', ['board_loading', 'loading_with_error'].includes(scenario)),
                      element('.hard-rule', '规则错误', ['hard_rule', 'loading_with_error'].includes(scenario))];
    area.children = [board, ...board.children, element('.loading-icon', '', scenario === 'area_loading'),
                     element('.title', '发文助手小易 检测中', scenario === 'title_loading')];
    const primary = element('button', '发布', scenario !== 'replaced');
    primary.id = 'primary';
    if (!['ambiguous', 'replaced'].includes(scenario)) primary.attrs['data-geo-pub'] = '1';
    primary.disabled = ['disabled', 'primary_disabled_no_fallback'].includes(scenario);
    const replacement = element('[role=button]', ' 发布 ');
    replacement.id = 'replacement';
    if (scenario === 'duplicate_marker') replacement.attrs['data-geo-pub'] = '1';
    if (scenario === 'disabled') replacement.attrs['aria-disabled'] = 'true';
    const buttons = [primary, replacement, element('button', '立即发布')];
    globalThis.document = {
        querySelectorAll(selector) {
            if (selector === '.assistent-board') return [board];
            if (selector === '[data-geo-pub="1"]') return buttons.filter(button => button.attrs['data-geo-pub'] === '1');
            if (selector === 'button,[role=button]') return buttons;
            return [];
        },
    };
    const result = probe();
    const marked = buttons.filter(button => button.attrs['data-geo-final-pub'] === '1').map(button => button.id);
    process.stdout.write(JSON.stringify({result, marked, scrolled}));
    """
    proc = subprocess.run([node, "-e", runner], capture_output=True, text=True, check=True)
    targets = [target] if target else []
    assert json.loads(proc.stdout) == {"result": want, "marked": targets, "scrolled": targets}


@pytest.mark.asyncio
async def test_netease_second_phase_blocks_click_when_publish_v2_arrives_during_error_check(
    monkeypatch,
) -> None:
    publisher = NeteasePublisher()
    listeners: dict[str, object] = {}
    events: list[str] = []
    second_clicks = 0

    class Locator:
        @property
        def first(self):
            return self

        async def click(self, **kwargs):
            nonlocal second_clicks
            second_clicks += 1

    class Page:
        url = netease.DEFAULT_EDITOR_URL

        def on(self, event, callback):
            listeners[event] = callback

        def remove_listener(self, event, callback):
            listeners.pop(event, None)

        def locator(self, selector):
            return Locator()

    monkeypatch.setattr(publisher, "_wait_publish_button_clearing_alerts", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_dismiss_tour", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_blocking_alert", AsyncMock())
    monkeypatch.setattr(publisher, "_click_publish_button", AsyncMock(return_value=True))
    monkeypatch.setattr(netease.asyncio, "sleep", AsyncMock())

    submit_req = type(
        "Request",
        (),
        {
            "method": "POST",
            "url": "https://mp.163.com/article/status/api/publishV2.do",
            "post_data": "operation=publish",
        },
    )()

    async def fake_eval(_page, _script, *, default=None, _func=None, _arg=None):
        if _func == netease._MARK_SECOND_PHASE_PUBLISH_JS:
            return "marked"
        if _func == netease._SCOPED_SUBMIT_ERROR_JS:
            if events[-1:] == ["final_submit_continuation"]:
                listeners["request"](submit_req)
                events.append("publishV2_observed")
            return False
        if _func == netease._SUCCESS_MODAL_JS and "publishV2_observed" in events:
            return "https://dy.163.com/article/RACE123456.html"
        return default

    monkeypatch.setattr(bk, "eval_script", fake_eval)

    async def on_step(_msg, state=None):
        if state:
            events.append(state)

    url, _preview, _reviewing, _receipt = await publisher._click_publish_and_extract(
        Page(), Article(title="竞态验证"), on_step
    )
    assert url == "https://dy.163.com/article/RACE123456.html"
    assert second_clicks == 0


@pytest.mark.asyncio
async def test_netease_iframe_failed_state_write_does_not_paste_again(monkeypatch) -> None:
    publisher = NeteasePublisher()
    state = {"html": "", "reloads": 0, "paste_roots": []}

    class Frame:
        async def evaluate(self, script: str, arg):
            if script == netease._CLEAR_EDITOR_JS:
                state["html"] = ""
                return True
            if script == netease._SET_EDITOR_HTML_JS:
                # An iframe contenteditable has no Quill state API.  Returning
                # insertHTML here makes the state strategy decline success;
                # the shared pipeline must clear it before clipboard fallback.
                state["html"] = arg[1]
                return "insertHTML"
            raise AssertionError("unexpected iframe script")

    class Page:
        async def reload(self, **kwargs) -> None:
            assert kwargs == {"wait_until": "commit", "timeout": 30000}
            state["reloads"] += 1

    page = Page()
    frame = Frame()
    editor = _editor(frame, priority="framework", frame_scope="iframe")

    monkeypatch.setattr(
        publisher, "_resolve_body_editor", AsyncMock(return_value=editor)
    )
    monkeypatch.setattr(publisher, "_is_draft_editor", AsyncMock(return_value=False))

    async def paste(root, _selector: str, html: str) -> bool:
        state["paste_roots"].append(root)
        state["html"] = html
        return True

    monkeypatch.setattr(bk, "synthetic_paste_html", paste)
    monkeypatch.setattr(publisher, "_wait_spa_rendered", AsyncMock())

    with pytest.raises(FormatRepairExhaustedError):
        await publisher._fill_body(page, Article(title="标题", content="iframe body"))
    assert state["paste_roots"] == []
    assert state["reloads"] == 0


@pytest.mark.asyncio
async def test_netease_title_comment_or_no_candidate_fails_before_write(
    monkeypatch,
) -> None:
    publisher = NeteasePublisher()
    monkeypatch.setattr(
        publisher, "_resolve_body_editor", AsyncMock(return_value=None)
    )
    write = AsyncMock(side_effect=AssertionError("must fail before body write"))
    monkeypatch.setattr(publisher, "_set_editor_html", write)
    monkeypatch.setattr(publisher, "_fill_draft_body", write)

    with pytest.raises(PlatformDownError, match="安全的正文编辑器"):
        await publisher._fill_body(
            object(), Article(title="标题", content="这是一段正文内容")
        )

    write.assert_not_awaited()
    assert all("title" not in selector.lower() for selector in netease.IN_PAGE_EDITOR_CANDIDATES)
    assert all("comment" not in selector.lower() for selector in netease.IN_PAGE_EDITOR_CANDIDATES)
    assert all("contenteditable" not in selector.lower() for selector in netease.IN_PAGE_EDITOR_CANDIDATES)


@pytest.mark.asyncio
async def test_netease_repair_contract_has_no_readback_or_reload(monkeypatch) -> None:
    publisher = NeteasePublisher()
    root = object()
    editor = _editor(root, kind="draft")
    expected = bk.summarize_html_structure("<p><strong>章节</strong></p>")
    roots: list[object] = []

    async def evaluate(active_root, _handle, *, default, _func, _arg):
        roots.append(active_root)
        return True

    async def execute(**kwargs):
        assert "save_draft" not in kwargs
        assert "reload_draft" not in kwargs
        assert all(not hasattr(path, "readback") for path in kwargs["strategies"])
        return bk.BodyWriteResult(
            strategy="clipboard_html", capability="rich_degraded",
            expected_structure=expected, actual_structure=expected,
            format_preserved=True, dispatched=True, draft_reloaded=False,
        )

    monkeypatch.setattr(bk, "eval_script", evaluate)
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)
    monkeypatch.setattr(publisher, "_is_draft_editor", AsyncMock(return_value=True))
    await publisher._fill_draft_body(  # noqa: SLF001
        object(), editor, Article(title="标题", content="## 章节"), "## 章节"
    )
    assert roots == []


pytestmark = pytest.mark.usefixtures("legacy_portal_body_renderer")
