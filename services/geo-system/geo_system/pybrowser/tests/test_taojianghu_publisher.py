import asyncio
import json
import os
import re
from unittest.mock import AsyncMock

import pytest

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.errors import (  # noqa: E402
    FormatRepairExhaustedError,
    PlatformDownError,
    UnknownError,
)
from app.publishers import browserkit as bk, formkit as fk, mdrender  # noqa: E402
from app.publishers import taojianghu as taojianghu_mod  # noqa: E402
from app.publishers.taojianghu import (  # noqa: E402
    _BODY,
    _BODY_MARKER,
    _CATEGORY_LABEL_SELECTOR,
    _is_content_post_request,
    _safe_cookie_inventory,
    TaojianghuPublisher,
    clean_category_options,
)
from app.schemas import Account, Article, PublishOpts, PublishResult  # noqa: E402


class _PostListPage:
    def __init__(self, rows):
        self.rows = rows
        self.titles = []

    async def evaluate(self, _script, title):
        self.titles.append(title)
        return self.rows


@pytest.mark.asyncio
async def test_resolve_submitted_post_never_uses_history_list():
    page = _PostListPage(
        [{"appId": "47301", "postId": "92763263", "versionStatus": "2"}]
    )

    result = await TaojianghuPublisher()._resolve_submitted_post(page, "完整标题")

    assert result is None
    assert page.titles == []


@pytest.mark.asyncio
async def test_resolve_submitted_post_rejects_ambiguous_title():
    page = _PostListPage(
        [
            {"appId": "47301", "postId": "1", "versionStatus": "2"},
            {"appId": "47301", "postId": "2", "versionStatus": "1"},
        ]
    )

    assert await TaojianghuPublisher()._resolve_submitted_post(page, "重复标题") is None


class _HealthContext:
    def __init__(self, names):
        self.names = names

    async def cookies(self, urls):
        assert urls == ["https://jianghu.taobao.com/"]
        return [
            {"name": name, "domain": ".taobao.com", "value": "must-not-log"}
            for name in self.names
        ]


class _HealthPage:
    def __init__(self, names, state):
        self.context = _HealthContext(names)
        self.state = state
        self.calls = 0
        self.url = "https://jianghu.taobao.com/?one_time_code=must-not-log"

    async def goto(self, url, **kwargs):
        assert url == "https://jianghu.taobao.com/"
        assert kwargs["wait_until"] == "commit"

    async def wait_for_load_state(self, state, **_kwargs):
        assert state == "domcontentloaded"

    async def evaluate(self, _script):
        self.calls += 1
        return {"state": self.state}


@pytest.mark.asyncio
async def test_taojianghu_health_requires_origin_applicable_auth_and_read_only_api(monkeypatch):
    publisher = TaojianghuPublisher()
    diagnostics = []

    async def classify(_page):
        return None

    async def no_sleep(_seconds):
        return None

    monkeypatch.setattr("app.publishers.taojianghu.fk.classify_page_block", classify)
    monkeypatch.setattr("app.publishers.taojianghu.asyncio.sleep", no_sleep)
    monkeypatch.setattr(
        "app.publishers.taojianghu._log.info",
        lambda _message, *, extra: diagnostics.append(extra["fields"]),
    )

    authenticated = _HealthPage({"unb", "cookie2"}, "authenticated")
    assert await publisher.check_health(
        authenticated, Account(id=1, platform_code="taojianghu")
    )
    assert authenticated.calls == 1

    public_page = _HealthPage({"_tb_token_", "cna"}, "authenticated")
    assert not await publisher.check_health(
        public_page, Account(id=1, platform_code="taojianghu")
    )
    assert public_page.calls == 0
    assert diagnostics[-1]["reason"] == "missing_identity_and_session_cookies"

    rejected_api = _HealthPage({"tracknick", "sgcookie"}, "guest")
    assert not await publisher.check_health(
        rejected_api, Account(id=1, platform_code="taojianghu")
    )
    assert rejected_api.calls == 1
    assert diagnostics[-1]["reason"] == "guest_user_marker"
    assert diagnostics[-1]["page_host"] == "jianghu.taobao.com"
    assert "must-not-log" not in str(diagnostics)


def test_taojianghu_health_cookie_inventory_never_keeps_values_or_storage():
    got = _safe_cookie_inventory(
        [
            {
                "name": "cookie2",
                "domain": ".taobao.com",
                "value": "secret-cookie",
                "localStorage": {"token": "secret-storage"},
            },
            {"name": "bad\nname", "domain": ".taobao.com", "value": "secret"},
        ]
    )
    assert got == [{"name": "cookie2", "domain": ".taobao.com"}]
    assert "secret" not in str(got)


def test_category_options_use_live_labels_and_stable_codes():
    rows = [
        {"label": "综合", "value": ""},
        {"label": "家装", "value": "fitment"},
        {"label": "已下线", "value": "../bad"},
        {"label": "综合", "value": "synthesis"},
    ]
    assert clean_category_options(rows) == [
        {"label": "综合", "value": "synthesis"},
        {"label": "家装", "value": "fitment"},
    ]


def test_taojianghu_category_locator_covers_current_topic_title_markup():
    assert ".topic-title" in _CATEGORY_LABEL_SELECTOR


_FULL_STRUCTURE_MARKDOWN = """## 结构标题

这是 **加粗内容**。

- 第一项
- 第二项

> 引用内容

| 列一 | 列二 |
| --- | --- |
| 值一 | 值二 |
"""


class _FinalGatePage:
    def __init__(self, state):
        self.state = state

    async def evaluate(self, _script):
        return self.state










@pytest.mark.asyncio
async def test_taojianghu_renders_original_markdown_with_rich_structure(monkeypatch):
    publisher = TaojianghuPublisher()
    captured: list[str] = []

    async def noop(*_args, **_kwargs):
        return None

    async def capture_body(_page, markdown):
        captured.append(markdown)

    monkeypatch.setattr(publisher, "_step", noop)
    monkeypatch.setattr(publisher, "_repair_tinymce_body", capture_body)
    monkeypatch.setattr(publisher, "_choose_required_category", noop)
    monkeypatch.setattr(publisher, "_validate_ready_for_submit", noop)
    monkeypatch.setattr(publisher, "_dismiss_notification_prompt", noop)
    monkeypatch.setattr("app.publishers.taojianghu.fk.fill_control", noop)
    monkeypatch.setattr("app.publishers.taojianghu.fk.local_image_paths", lambda *_a, **_k: [])
    monkeypatch.setattr("app.publishers.taojianghu.fk.split_tags", lambda *_a, **_k: [])

    await publisher.do_publish(
        object(),
        Account(id=1, platform_code="taojianghu"),
        Article(title="格式验收", content="## 二级标题\n\n这是 **重点**。\n\n- 第一项\n- 第二项"),
        PublishOpts(dry_run=True),
        None,
    )

    assert len(captured) == 1
    structure = bk.summarize_html_structure(
        mdrender.apply_inline_style(mdrender.render_markdown_to_html(captured[0]))
    )
    assert structure.heading == 1
    assert structure.bold == 1
    assert structure.list_item == 2


@pytest.mark.asyncio
@pytest.mark.parametrize("manager_ready", [True, False], ids=["manager", "dedicated_iframe"])
async def test_taojianghu_dedicated_tinymce_paths_precede_detector(
    monkeypatch, manager_ready
):
    publisher = TaojianghuPublisher()
    resolver = AsyncMock(side_effect=AssertionError("detector must remain a fallback"))

    class Page:
        async def evaluate(self, _script, *_args):
            if not manager_ready and "iframe#bbsEditor_ifr" in _script:
                return True
            return manager_ready

    async def execute(**kwargs):
        assert len(kwargs["strategies"]) == 1
        strategy = kwargs["strategies"][0]
        assert strategy.strategy == ("tinymce_api" if manager_ready else "iframe_compat")
        assert await strategy.write("<p>body</p>") is True
        summary = bk.summarize_html_structure("<p>body</p>")
        return bk.BodyWriteResult(
            strategy=strategy.strategy,
            capability="rich",
            expected_structure=summary,
            actual_structure=summary,
            format_preserved=False,
            dispatched=True,
            reason="write_dispatched",
        )

    monkeypatch.setattr("app.publishers.taojianghu.fk.resolve_body_editor", resolver)
    monkeypatch.setattr(publisher, "_init_tinymce_fallback", AsyncMock(side_effect=PlatformDownError("unavailable")))
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)

    await publisher._repair_tinymce_body(Page(), "body")

    resolver.assert_not_awaited()


@pytest.mark.asyncio
async def test_taojianghu_iframe_write_false_never_falls_back_to_second_editor(monkeypatch):
    publisher = TaojianghuPublisher()
    resolver = AsyncMock(side_effect=AssertionError("second editor write forbidden"))
    writes = []

    class Page:
        async def evaluate(self, script, *args):
            if args:
                writes.append(args[0])
                return False  # The iframe body may already contain this HTML.
            return "iframe#bbsEditor_ifr" in script

    async def execute(**kwargs):
        path = kwargs["strategies"][0]
        assert path.strategy == "iframe_compat"
        assert await path.write("<p>body</p>") is False
        summary = bk.summarize_html_structure("<p>body</p>")
        return bk.BodyWriteResult(
            strategy=path.strategy, capability="rich", expected_structure=summary,
            dispatched=True, reason="write_dispatched",
        )

    monkeypatch.setattr("app.publishers.taojianghu.fk.resolve_body_editor", resolver)
    monkeypatch.setattr(publisher, "_init_tinymce_fallback", AsyncMock(side_effect=PlatformDownError("unavailable")))
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)
    await publisher._repair_tinymce_body(Page(), "body")

    assert writes == ["<p>body</p>"]
    resolver.assert_not_awaited()


def _detected_editor(root):
    return fk.DetectedEditor(
        kind="contenteditable",
        selector=f'[{_BODY_MARKER}="1"]',
        priority="framework",
        frame_scope="iframe",
        tag_name="body",
        locator=object(),
        root=root,
    )


@pytest.mark.asyncio
async def test_taojianghu_detector_fallback_uses_editor_root_and_marker(monkeypatch):
    publisher = TaojianghuPublisher()
    root = object()
    editor = _detected_editor(root)
    resolver = AsyncMock(return_value=editor)
    calls = []

    class Page:
        async def evaluate(self, _script, *_args):
            return False

    async def eval_script(actual_root, _script, *, default, _func, _arg, **_kwargs):
        calls.append((actual_root, _arg))
        if isinstance(_arg, str):
            return "<p>detected body</p>" if default == "" else True
        return True

    async def execute(**kwargs):
        fallback = kwargs["strategies"][0]
        await fallback.clear()
        assert await fallback.write("<p>detected body</p>") is True
        assert not hasattr(fallback, "readback")
        summary = bk.summarize_html_structure("<p>detected body</p>")
        return bk.BodyWriteResult(
            strategy=fallback.strategy,
            capability="rich",
            expected_structure=summary,
            actual_structure=summary,
            format_preserved=False,
            dispatched=True,
            reason="write_dispatched",
        )

    monkeypatch.setattr("app.publishers.taojianghu.fk.resolve_body_editor", resolver)
    monkeypatch.setattr(publisher, "_init_tinymce_fallback", AsyncMock(side_effect=PlatformDownError("unavailable")))
    monkeypatch.setattr(bk, "eval_script", eval_script)
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)

    await publisher._repair_tinymce_body(Page(), "detected body")

    assert resolver.await_args.args[1] is _BODY
    assert resolver.await_args.kwargs == {"timeout": 8.0, "marker": _BODY_MARKER}
    assert all(actual_root is root for actual_root, _arg in calls)
    assert all(_BODY_MARKER in str(_arg) for _root, _arg in calls)


@pytest.mark.asyncio
async def test_taojianghu_title_comment_or_no_candidate_fails_before_write(monkeypatch):
    publisher = TaojianghuPublisher()
    resolver = AsyncMock(return_value=None)
    dom_write = AsyncMock(side_effect=AssertionError("must fail before DOM write"))

    class Page:
        async def evaluate(self, _script, *_args):
            return False

    async def execute(**kwargs):
        fallback = kwargs["strategies"][0]
        await fallback.clear()
        await fallback.write("<p>must not write</p>")

    monkeypatch.setattr("app.publishers.taojianghu.fk.resolve_body_editor", resolver)
    monkeypatch.setattr(publisher, "_init_tinymce_fallback", AsyncMock(side_effect=PlatformDownError("unavailable")))
    monkeypatch.setattr(bk, "eval_script", dom_write)
    monkeypatch.setattr(bk, "execute_body_write_repair", execute)

    with pytest.raises(PlatformDownError, match="无法清空"):
        await publisher._repair_tinymce_body(Page(), "body")

    dom_write.assert_not_awaited()
    assert all("title" not in selector.lower() for selector in _BODY)
    assert all("comment" not in selector.lower() for selector in _BODY)




@pytest.mark.asyncio
async def test_taojianghu_body_repair_exhaustion_has_complete_summary(monkeypatch):
    publisher = TaojianghuPublisher()
    expected = bk.summarize_html_structure("<h2>标题</h2><p><strong>正文</strong></p>")

    async def exhausted(**_kwargs):
        return bk.BodyWriteResult(
            strategy="iframe_compat",
            capability="rich",
            expected_structure=expected,
            actual_structure=bk.StructureSummary(text_length=2),
            reason="format_repair_exhausted",
        )

    monkeypatch.setattr(bk, "execute_body_write_repair", exhausted)
    class Page:
        async def evaluate(self, _script, *_args):
            return False
    monkeypatch.setattr(publisher, "_init_tinymce_fallback", AsyncMock(side_effect=PlatformDownError("unavailable")))
    with pytest.raises(FormatRepairExhaustedError) as raised:
        await publisher._repair_tinymce_body(Page(), "## 标题\n\n**正文**")

    summary = raised.value.format_validation
    assert summary["reason"] == "format_repair_exhausted"
    assert summary["expected_structure"]["heading"] == 1
    assert summary["actual_structure"]["heading"] == 0


_TAOJIANGHU_DOM_FIXTURE_MARKDOWN = """## 富文本标题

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

_TAOJIANGHU_CHROMIUM_MARKDOWN = """## 持久化结构标题

这是 **必须保留的重点** 正文。

- 列表一
- 列表二

> 引用内容

```python
answer = 42
```

| 列一 | 列二 |
| --- | --- |
| 值一 | 值二 |

不可丢失的尾段内容。
"""


def _taojianghu_chromium_fixture(mode: str, damage: str) -> str:
    """Return a same-origin TinyMCE/iframe fixture backed by localStorage."""
    return """
<!doctype html>
<html><head><meta charset="utf-8"></head><body>
  <textarea id="bbsEditor"></textarea>
  <iframe id="bbsEditor_ifr" style="display:block;width:800px;height:500px"></iframe>
  <script>
    (() => {
      const mode = %s;
      const damage = %s;
      const iframe = document.querySelector('#bbsEditor_ifr');
      const body = iframe.contentDocument.body;
      body.id = 'tinymce';
      body.contentEditable = 'true';
      body.style.cssText = 'display:block;min-height:400px';

      let restored = '';
      try {
        restored = JSON.parse(localStorage.getItem('bbs_publish') || '{}').content || '';
      } catch (_) {}
      const replace = (pattern, value) => { restored = restored.replace(pattern, value); };
      if (restored && damage === 'heading') {
        replace(/<h2\\b[^>]*>/i, '<p>'); replace(/<\\/h2>/i, '</p>');
      } else if (restored && damage === 'bold') {
        restored = restored.replace(/<strong\\b[^>]*>/gi, '<span>')
          .replace(/<\\/strong>/gi, '</span>')
          .replace(/<b\\b[^>]*>/gi, '<span>').replace(/<\\/b>/gi, '</span>')
          .replace(/font-weight\\s*:\\s*[^;"']+;?/gi, '');
      } else if (restored && damage === 'list') {
        replace(/<ul\\b[^>]*>/i, '<div>'); replace(/<\\/ul>/i, '</div>');
        restored = restored.replace(/<li\\b[^>]*>/gi, '<span>')
          .replace(/<\\/li>/gi, '</span>');
      } else if (restored && damage === 'blockquote') {
        replace(/<blockquote\\b[^>]*>/i, '<div>'); replace(/<\\/blockquote>/i, '</div>');
      } else if (restored && damage === 'code') {
        replace(/<pre\\b[^>]*>/i, '<div>'); replace(/<\\/pre>/i, '</div>');
        replace(/<code\\b[^>]*>/i, '<span>'); replace(/<\\/code>/i, '</span>');
      } else if (restored && damage === 'table') {
        replace(/<table\\b[^>]*>/i, '<div>'); replace(/<\\/table>/i, '</div>');
      } else if (restored && damage === 'partial') {
        replace(/<p\\b[^>]*>\\s*不可丢失的尾段内容。\\s*<\\/p>/i, '');
      }
      body.innerHTML = restored;

      const persist = () => localStorage.setItem(
        'bbs_publish', JSON.stringify({content: body.innerHTML})
      );
      const editor = {
        initialized: mode === 'manager',
        getContent: () => body.innerHTML,
        setContent: html => { body.innerHTML = String(html || ''); },
        fire: type => {
          body.dispatchEvent(new Event(type === 'save_localstory' ? 'change' : type, {bubbles:true}));
          if (type === 'save_localstory') {
            const count = Number(localStorage.getItem('fixture_save_count') || '0') + 1;
            localStorage.setItem('fixture_save_count', String(count));
            persist();
          }
        },
        save: persist
      };
      const manager = {activeEditor: editor, get: id => id === 'bbsEditor' ? editor : null};
      window.tinymce = manager;
      window.tinyMCE = manager;
    })();
  </script>
</body></html>
""" % (json.dumps(mode), json.dumps(damage))


def _damage_taojianghu_draft_html(html: str, damage: str | None) -> str:
    if damage == "title":
        return re.sub(r"<h2\b[^>]*>(.*?)</h2>", r"<p>\1</p>", html, count=1)
    if damage == "list":
        return re.sub(
            r"<ul\b[^>]*>.*?</ul>",
            "<p>列表一列表二</p>",
            html,
            count=1,
            flags=re.S,
        )
    if damage == "blockquote":
        return re.sub(
            r"<blockquote\b[^>]*>(.*?)</blockquote>",
            r"\1",
            html,
            count=1,
            flags=re.S,
        )
    if damage == "code":
        return re.sub(
            r"<pre\b[^>]*><code\b[^>]*>(.*?)</code></pre>",
            r"<p>\1</p>",
            html,
            count=1,
            flags=re.S,
        )
    if damage == "image":
        return re.sub(r"<img\b[^>]*>", "", html, count=1, flags=re.I)
    if damage == "partial":
        return re.sub(
            r"<p\b[^>]*>收尾段落。</p>", "", html, count=1, flags=re.S
        )
    return html


class _TinyMceBodyLocator:
    def __init__(self, frame: "_TinyMceFrame", selector: str) -> None:
        self.frame = frame
        self.selector = selector

    def nth(self, index: int):
        assert index == 0
        return self

    async def count(self) -> int:
        if self.selector == "body#tinymce":
            return 1
        if self.selector == f'[{_BODY_MARKER}="1"]':
            return int(self.frame.marker_set)
        return 0

    async def is_visible(self) -> bool:
        return True

    async def evaluate(self, script: str, arg=None):
        if isinstance(arg, dict):
            return {
                "eligible": True,
                "kind": "tinymce",
                "tag_name": "body",
            }
        if arg == _BODY_MARKER:
            self.frame.marker_set = True
            self.frame.page.marker_sets += 1
            return True
        if "disabled || el.readOnly" in script:
            return False
        if "HTMLTextAreaElement" in script and "isContentEditable" in script:
            return True
        raise AssertionError("unexpected TinyMCE locator evaluation")

    async def evaluate_all(self, _script: str, marker: str) -> None:
        assert marker == _BODY_MARKER
        self.frame.marker_set = False


class _TinyMceFrame:
    def __init__(self, page: "_TaojianghuDraftDomPage", html: str = "") -> None:
        self.page = page
        self.html = html
        self.marker_set = False

    def locator(self, selector: str) -> _TinyMceBodyLocator:
        return _TinyMceBodyLocator(self, selector)

    async def evaluate(self, script: str, arg=None):
        if isinstance(arg, list) and "body.innerHTML=html" in script:
            self.html = arg[1]
            self.page.writes += 1
            return True
        if "body.innerHTML=''" in script:
            self.html = ""
            return True
        if "e.tagName==='TEXTAREA'" in script:
            return self.html
        raise AssertionError("unexpected TinyMCE frame evaluation")


class _MainEmptyLocator:
    def __init__(self, page: "_TaojianghuDraftDomPage") -> None:
        self.page = page

    def nth(self, index: int):
        assert index == 0
        return self

    async def count(self) -> int:
        return 0

    async def evaluate_all(self, _script: str, marker: str) -> None:
        assert marker == _BODY_MARKER


class _TaojianghuDraftDomPage:
    """TinyMCE iframe fixture that remounts its frame after draft reload."""

    def __init__(self, damage: str | None = None) -> None:
        self.damage = damage
        self.saved_html = ""
        self.marker_sets = 0
        self.saves = 0
        self.reloads = 0
        self.writes = 0
        self.frame = _TinyMceFrame(self)
        self.frames = [self, self.frame]

    def locator(self, _selector: str) -> _MainEmptyLocator:
        return _MainEmptyLocator(self)

    async def evaluate(self, _script: str, *_args):
        # The top-level manager and direct iframe bridge are unavailable in
        # this fixture, forcing the real safe resolver into the child frame.
        return False

    async def save_draft(self, _page) -> bool:
        self.saves += 1
        self.saved_html = _damage_taojianghu_draft_html(
            self.frame.html, self.damage
        )
        return True

    async def reload(self, **kwargs) -> None:
        assert kwargs == {"wait_until": "commit", "timeout": 30000}
        self.reloads += 1
        self.frame = _TinyMceFrame(self, self.saved_html)
        self.frames = [self, self.frame]

    async def wait_for_load_state(self, state: str, **kwargs) -> None:
        assert state == "domcontentloaded"
        assert kwargs == {"timeout": 20000}


def _wire_taojianghu_dom_fixture(
    monkeypatch,
    publisher: TaojianghuPublisher,
    page: _TaojianghuDraftDomPage,
) -> None:
    publisher._init_tinymce_fallback = AsyncMock(
        side_effect=PlatformDownError("fixture manager unavailable")
    )

    async def no_sleep(*_args, **_kwargs) -> None:
        return None

    monkeypatch.setattr(taojianghu_mod.asyncio, "sleep", no_sleep)






async def _run_real_taojianghu_chromium_reload(
    monkeypatch: pytest.MonkeyPatch,
    *,
    mode: str,
    damage: str = "",
) -> tuple[TaojianghuPublisher, int]:
    """Run production TinyMCE repair through a real iframe and browser reload."""
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page(viewport={"width": 1000, "height": 760})
            fixture_url = "http://127.0.0.1/taojianghu-editor"

            async def serve_fixture(route) -> None:
                await route.fulfill(
                    status=200,
                    content_type="text/html; charset=utf-8",
                    body=_taojianghu_chromium_fixture(mode, damage),
                )

            await page.route(fixture_url, serve_fixture)
            await page.goto(fixture_url, wait_until="domcontentloaded")
            await page.locator("iframe#bbsEditor_ifr").content_frame.locator(
                "body#tinymce"
            ).wait_for(state="visible")

            publisher = TaojianghuPublisher()
            if mode == "iframe":
                publisher._init_tinymce_fallback = AsyncMock(
                    side_effect=PlatformDownError(
                        "fixture intentionally keeps manager uninitialized"
                    )
                )

            await publisher._repair_tinymce_body(
                page, _TAOJIANGHU_CHROMIUM_MARKDOWN
            )
            save_count = int(
                await page.evaluate(
                    "() => Number(localStorage.getItem('fixture_save_count') || '0')"
                )
            )
        finally:
            await browser.close()
    return publisher, save_count








@pytest.mark.asyncio
async def test_taojianghu_init_handles_missing_tinymce_manager_without_typeerror():
    class Page:
        script = ""

        async def evaluate(self, script):
            self.script = script
            return {"ok": False, "detail": "TinyMCE manager 未加载"}

    page = Page()
    with pytest.raises(PlatformDownError, match="TinyMCE 兜底初始化失败") as caught:
        await TaojianghuPublisher()._init_tinymce_fallback(page)

    assert "initialManager && typeof initialManager.get" in page.script
    assert caught.value.detail == "TinyMCE manager 未加载"


@pytest.mark.asyncio
async def test_taojianghu_selects_category_after_images_and_tags(monkeypatch):
    publisher = TaojianghuPublisher()
    events: list[str] = []

    async def no_step(*_args, **_kwargs):
        return None

    async def fill_control(*_args, **_kwargs):
        events.append("title")

    async def fill_body(*_args, **_kwargs):
        events.append("body")

    async def upload(*_args, **_kwargs):
        events.append("images")

    async def fill_tags(*_args, **_kwargs):
        events.append("tags")

    async def choose_category(*_args, **_kwargs):
        events.append("category")

    async def validate(*_args, **_kwargs):
        events.append("validate")

    async def dismiss(*_args, **_kwargs):
        return None

    monkeypatch.setattr(publisher, "_step", no_step)
    monkeypatch.setattr(publisher, "_repair_tinymce_body", fill_body)
    monkeypatch.setattr(publisher, "_upload_images", upload)
    monkeypatch.setattr(publisher, "_fill_tags", fill_tags)
    monkeypatch.setattr(publisher, "_choose_required_category", choose_category)
    monkeypatch.setattr(publisher, "_validate_ready_for_submit", validate)
    monkeypatch.setattr(publisher, "_dismiss_notification_prompt", dismiss)
    monkeypatch.setattr("app.publishers.taojianghu.fk.fill_control", fill_control)
    monkeypatch.setattr(
        "app.publishers.taojianghu.fk.local_image_paths", lambda *_args, **_kwargs: ["cover.jpg"]
    )
    monkeypatch.setattr("app.publishers.taojianghu.fk.split_tags", lambda *_args, **_kwargs: ["标签"])

    result = await publisher.do_publish(
        object(),
        Account(id=1, platform_code="taojianghu"),
        Article(title="合格标题", content="足够长的正文", keywords=["标签"]),
        PublishOpts(dry_run=True),
        None,
    )

    assert result.platform_post_id == "dry-run"
    assert events.index("images") < events.index("tags") < events.index("category")
    assert events.index("category") < events.index("validate")


@pytest.mark.asyncio
async def test_taojianghu_persists_final_checkpoint_before_submit(monkeypatch):
    publisher = TaojianghuPublisher()
    events: list[tuple[str, str]] = []

    async def noop(*_args, **_kwargs):
        return None

    async def on_step(step, detail=""):
        events.append((step, detail))

    class Page:
        def __init__(self):
            self.listeners = {}

        def on(self, event, listener):
            assert event in {"request", "response"}
            self.listeners[event] = listener

        def remove_listener(self, event, listener):
            assert event in {"request", "response"}
            assert self.listeners.get(event) is listener
            del self.listeners[event]

    class Response:
        url = "https://h5api.m.taobao.com/h5/mtop.taobao.bbs.edit.content.post/1.0/"
        status = 200
        request = type("Request", (), {"method": "POST", "url": url})()

        async def text(self):
            return '{"ret":["SUCCESS::调用成功"]}'

    page = Page()

    async def submit_once(*_args, **kwargs):
        kwargs["before_final_click"](page)
        events.append(("clicked", ""))
        kwargs["after_final_click"](page)
        response = Response()
        kwargs["on_submit_request"](response.request)
        page.listeners["response"](response)
        return PublishResult(url="https://jianghu.taobao.com/detail/1_2", platform_post_id="2")

    monkeypatch.setattr(publisher, "_dismiss_notification_prompt", noop)
    monkeypatch.setattr(publisher, "_repair_tinymce_body", noop)
    monkeypatch.setattr(publisher, "_choose_required_category", noop)
    monkeypatch.setattr(publisher, "_validate_ready_for_submit", noop)
    monkeypatch.setattr("app.publishers.taojianghu.fk.fill_control", noop)
    monkeypatch.setattr("app.publishers.taojianghu.fk.local_image_paths", lambda *_a, **_k: [])
    monkeypatch.setattr("app.publishers.taojianghu.fk.split_tags", lambda *_a, **_k: [])
    monkeypatch.setattr("app.publishers.taojianghu.fk.submit_once", submit_once)
    monkeypatch.setattr("app.publishers.taojianghu.bk.note_final_publish_click", lambda _page: events.append(("marked", "")))
    monkeypatch.setattr("app.publishers.taojianghu.bk.note_final_publish_click_completed", lambda _page: events.append(("completed", "")))

    await publisher.do_publish(
        page, Account(id=1, platform_code="taojianghu"),
        Article(title="合格标题", content="足够长的正文"), PublishOpts(), on_step,
    )

    checkpoint = ("提交淘江湖最终发布", "final_submit_started")
    assert checkpoint in events
    assert events.index(checkpoint) < events.index(("marked", "")) < events.index(("clicked", ""))
    assert events.index(("clicked", "")) < events.index(("completed", ""))


@pytest.mark.asyncio
async def test_taojianghu_does_not_click_when_final_checkpoint_fails(monkeypatch):
    publisher = TaojianghuPublisher()
    clicked = False

    async def noop(*_args, **_kwargs):
        return None

    async def on_step(_step, detail=""):
        if detail == "final_submit_started":
            raise RuntimeError("checkpoint unavailable")

    async def submit_once(*_args, **_kwargs):
        nonlocal clicked
        clicked = True
        return PublishResult(platform_post_id="unexpected")

    monkeypatch.setattr(publisher, "_dismiss_notification_prompt", noop)
    monkeypatch.setattr(publisher, "_repair_tinymce_body", noop)
    monkeypatch.setattr(publisher, "_choose_required_category", noop)
    monkeypatch.setattr(publisher, "_validate_ready_for_submit", noop)
    monkeypatch.setattr("app.publishers.taojianghu.fk.fill_control", noop)
    monkeypatch.setattr("app.publishers.taojianghu.fk.local_image_paths", lambda *_a, **_k: [])
    monkeypatch.setattr("app.publishers.taojianghu.fk.split_tags", lambda *_a, **_k: [])
    monkeypatch.setattr("app.publishers.taojianghu.fk.submit_once", submit_once)

    with pytest.raises(RuntimeError, match="checkpoint unavailable"):
        await publisher.do_publish(
            object(), Account(id=1, platform_code="taojianghu"),
            Article(title="合格标题", content="足够长的正文"), PublishOpts(), on_step,
        )
    assert not clicked


@pytest.mark.asyncio
async def test_taojianghu_post_checkpoint_click_exception_is_unknown_and_never_retried(
    monkeypatch,
):
    publisher = TaojianghuPublisher()
    checkpoints: list[tuple[str, str]] = []
    selector_lookups = 0

    class Submit:
        clicks = 0

        async def scroll_into_view_if_needed(self, *, timeout):
            assert timeout == 8000

        async def click(self, *, timeout):
            assert timeout == 8000
            self.clicks += 1
            raise TimeoutError("browser did not acknowledge click")

    class Page:
        url = "https://jianghu.taobao.com/editor.html"

        def on(self, event, _listener):
            assert event in {"response", "request"}

        def remove_listener(self, event, _listener):
            assert event in {"response", "request"}

    submit = Submit()

    async def noop(*_args, **_kwargs):
        return None

    async def on_step(step, detail=""):
        checkpoints.append((step, detail))

    async def unique_action(_page, texts):
        nonlocal selector_lookups
        selector_lookups += 1
        assert texts == ("发布帖子", "立即发布", "发布")
        return submit

    resolve = AsyncMock(
        side_effect=AssertionError("unknown result must not be resolved or retried")
    )
    monkeypatch.setattr(publisher, "_dismiss_notification_prompt", noop)
    monkeypatch.setattr(publisher, "_repair_tinymce_body", noop)
    monkeypatch.setattr(publisher, "_choose_required_category", noop)
    monkeypatch.setattr(publisher, "_validate_ready_for_submit", noop)
    monkeypatch.setattr(publisher, "_resolve_submitted_post", resolve)
    monkeypatch.setattr("app.publishers.taojianghu.fk.fill_control", noop)
    monkeypatch.setattr(
        "app.publishers.taojianghu.fk.local_image_paths", lambda *_a, **_k: []
    )
    monkeypatch.setattr("app.publishers.taojianghu.fk.split_tags", lambda *_a, **_k: [])
    monkeypatch.setattr("app.publishers.taojianghu.fk.unique_action_by_text", unique_action)
    monkeypatch.setattr("app.publishers.taojianghu._SUBMIT_OBSERVATION_SECONDS", 0.01)

    with pytest.raises(UnknownError, match="禁止再次点击") as caught:
        await publisher.do_publish(
            Page(),
            Account(id=1, platform_code="taojianghu"),
            Article(title="合格标题", content="足够长的正文"),
            PublishOpts(),
            on_step,
        )

    assert caught.value.code.value == "unknown"
    assert [event for event in checkpoints if event[1]] == [
        ("提交淘江湖最终发布", "final_submit_started")
    ]
    assert selector_lookups == 1
    assert submit.clicks == 1
    resolve.assert_not_awaited()


@pytest.mark.asyncio
async def test_taojianghu_post_checkpoint_missing_receipt_is_unknown_without_retry_or_resolve(
    monkeypatch,
):
    publisher = TaojianghuPublisher()
    checkpoints: list[tuple[str, str]] = []
    selector_lookups = 0

    class Submit:
        clicks = 0

        async def scroll_into_view_if_needed(self, *, timeout):
            assert timeout == 8000

        async def click(self, *, timeout):
            assert timeout == 8000
            self.clicks += 1

    class Body:
        async def inner_text(self, *, timeout):
            assert timeout == 1500
            return "仍停留在编辑页"

    class Page:
        url = "https://jianghu.taobao.com/editor.html"

        def on(self, event, _listener):
            assert event in {"response", "request"}

        def remove_listener(self, event, _listener):
            assert event in {"response", "request"}

        def locator(self, selector):
            assert selector == "body"
            return Body()

    page = Page()
    submit = Submit()
    real_submit_once = fk.submit_once

    async def noop(*_args, **_kwargs):
        return None

    async def on_step(step, detail=""):
        checkpoints.append((step, detail))

    async def unique_action(actual_page, texts):
        nonlocal selector_lookups
        selector_lookups += 1
        assert actual_page is page
        assert texts == ("发布帖子", "立即发布", "发布")
        return submit

    async def submit_once(actual_page, **kwargs):
        assert actual_page is page
        kwargs["confirm_texts"] = ()
        kwargs["timeout"] = 0.01
        return await real_submit_once(actual_page, **kwargs)

    resolve = AsyncMock(
        side_effect=AssertionError("unknown result must not enter post lookup")
    )
    monkeypatch.setattr(publisher, "_dismiss_notification_prompt", noop)
    monkeypatch.setattr(publisher, "_repair_tinymce_body", noop)
    monkeypatch.setattr(publisher, "_choose_required_category", noop)
    monkeypatch.setattr(publisher, "_validate_ready_for_submit", noop)
    monkeypatch.setattr(publisher, "_resolve_submitted_post", resolve)
    monkeypatch.setattr("app.publishers.taojianghu.fk.fill_control", noop)
    monkeypatch.setattr(
        "app.publishers.taojianghu.fk.local_image_paths", lambda *_a, **_k: []
    )
    monkeypatch.setattr("app.publishers.taojianghu.fk.split_tags", lambda *_a, **_k: [])
    monkeypatch.setattr("app.publishers.taojianghu.fk.unique_action_by_text", unique_action)
    monkeypatch.setattr("app.publishers.taojianghu.fk.classify_page_block", noop)
    monkeypatch.setattr("app.publishers.taojianghu.fk.submit_once", submit_once)
    monkeypatch.setattr("app.publishers.taojianghu._SUBMIT_OBSERVATION_SECONDS", 0.01)

    with pytest.raises(UnknownError, match="结果保持 unknown") as caught:
        await publisher.do_publish(
            page,
            Account(id=1, platform_code="taojianghu"),
            Article(title="合格标题", content="足够长的正文"),
            PublishOpts(),
            on_step,
        )

    assert caught.value.code.value == "unknown"
    assert [event for event in checkpoints if event[1]] == [
        ("提交淘江湖最终发布", "final_submit_started")
    ]
    assert selector_lookups == 1
    assert submit.clicks == 1
    resolve.assert_not_awaited()

    with pytest.raises(UnknownError, match="已尝试"):
        await publisher.do_publish(
            page,
            Account(id=1, platform_code="taojianghu"),
            Article(title="合格标题", content="足够长的正文"),
            PublishOpts(),
            on_step,
        )
    assert submit.clicks == 1
    assert [event for event in checkpoints if event[1]] == [
        ("提交淘江湖最终发布", "final_submit_started")
    ]


@pytest.mark.asyncio
async def test_taojianghu_dry_run_has_no_checkpoint_submit_or_post_lookup(monkeypatch):
    publisher = TaojianghuPublisher()
    steps: list[tuple[str, str]] = []

    async def noop(*_args, **_kwargs):
        return None

    async def on_step(step, detail=""):
        steps.append((step, detail))

    submit_once = AsyncMock(side_effect=AssertionError("dry-run must not submit"))
    resolve = AsyncMock(side_effect=AssertionError("dry-run must not resolve a post"))
    monkeypatch.setattr(publisher, "_dismiss_notification_prompt", noop)
    monkeypatch.setattr(publisher, "_repair_tinymce_body", noop)
    monkeypatch.setattr(publisher, "_choose_required_category", noop)
    monkeypatch.setattr(publisher, "_validate_ready_for_submit", noop)
    monkeypatch.setattr(publisher, "_resolve_submitted_post", resolve)
    monkeypatch.setattr("app.publishers.taojianghu.fk.fill_control", noop)
    monkeypatch.setattr(
        "app.publishers.taojianghu.fk.local_image_paths", lambda *_a, **_k: []
    )
    monkeypatch.setattr("app.publishers.taojianghu.fk.split_tags", lambda *_a, **_k: [])
    monkeypatch.setattr("app.publishers.taojianghu.fk.submit_once", submit_once)

    result = await publisher.do_publish(
        object(),
        Account(id=1, platform_code="taojianghu"),
        Article(title="合格标题", content="足够长的正文"),
        PublishOpts(dry_run=True),
        on_step,
    )

    assert result.platform_post_id == "dry-run"
    assert ("dry-run:停在发布帖子前", "") in steps
    assert all(detail != "final_submit_started" for _step, detail in steps)
    submit_once.assert_not_awaited()
    resolve.assert_not_awaited()


@pytest.mark.asyncio
async def test_taojianghu_validates_the_target_category_control(monkeypatch):
    publisher = TaojianghuPublisher()

    class Current:
        @property
        def first(self):
            return self

        async def count(self):
            return 1

        async def inner_text(self):
            return "家装"

    class Control:
        def locator(self, selector):
            assert selector == ".ant-select-selection-item"
            return Current()

    class Page:
        async def evaluate(self, _script):
            assert "getContent" not in _script and "innerHTML" not in _script
            return False

    async def has_submit(*_args, **_kwargs):
        return True

    async def category_control(*_args, **_kwargs):
        return Control()

    monkeypatch.setattr("app.publishers.taojianghu.fk.has_submit", has_submit)
    monkeypatch.setattr(publisher, "_find_category_control", category_control)

    await publisher._validate_ready_for_submit(
        Page(),
        Account(
            id=1,
            platform_code="taojianghu",
            extra_config={"topic_id": "122601", "category_code": "fitment"},
        ),
        Article(title="合格标题", content="这是一段足够长的正文内容"),
    )


@pytest.mark.asyncio
async def test_taojianghu_rejects_missing_target_category(monkeypatch):
    publisher = TaojianghuPublisher()

    class Current:
        @property
        def first(self):
            return self

        async def count(self):
            return 0

    class Control:
        def locator(self, _selector):
            return Current()

    class Page:
        async def evaluate(self, _script):
            assert "getContent" not in _script and "innerHTML" not in _script
            return False

    async def has_submit(*_args, **_kwargs):
        return True

    async def category_control(*_args, **_kwargs):
        return Control()

    monkeypatch.setattr("app.publishers.taojianghu.fk.has_submit", has_submit)
    monkeypatch.setattr(publisher, "_find_category_control", category_control)

    with pytest.raises(PlatformDownError, match="商品分类未选中"):
        await publisher._validate_ready_for_submit(
            Page(),
            Account(
                id=1,
                platform_code="taojianghu",
                extra_config={"topic_id": "122601", "category_code": "fitment"},
            ),
            Article(title="合格标题", content="这是一段足够长的正文内容"),
        )


def test_taojianghu_post_receipt_requires_business_success():
    from app.publishers.taojianghu import _post_receipt_accepted

    assert _post_receipt_accepted('{"ret":["SUCCESS::调用成功"]}')
    assert not _post_receipt_accepted('{"ret":["FAIL::被拒"]}')
    assert not _post_receipt_accepted('{"data":{}}')
    assert not _post_receipt_accepted("")


@pytest.mark.parametrize(
    ("method", "url", "accepted"),
    [
        ("POST", "https://h5api.m.taobao.com/h5/mtop.taobao.bbs.edit.content.post/1.0/", True),
        ("GET", "https://h5api.m.taobao.com/h5/mtop.taobao.bbs.edit.content.post/1.0/", False),
        ("POST", "http://h5api.m.taobao.com/h5/mtop.taobao.bbs.edit.content.post/1.0/", False),
        ("POST", "https://other.test/h5/mtop.taobao.bbs.edit.content.post/1.0/", False),
        ("POST", "https://h5api.m.taobao.com/h5/mtop.taobao.bbs.edit.content.post.evil/1.0/", False),
    ],
)
def test_content_post_request_requires_official_host_and_exact_path(method, url, accepted):
    request = type("Request", (), {"method": method, "url": url})()
    assert _is_content_post_request(request) is accepted


@pytest.mark.asyncio
@pytest.mark.parametrize("primary_submits", [True, False])
async def test_submit_once_confirms_only_before_final_request_started(
    monkeypatch, primary_submits
):
    endpoint = "https://h5api.m.taobao.com/h5/mtop.taobao.bbs.edit.content.post/1.0/"
    request = type("Request", (), {"method": "POST", "url": endpoint})()
    confirmations = 0
    seen = []

    class Response:
        status = 200
        url = endpoint

        def __init__(self, sent):
            self.request = sent

        async def text(self):
            return '{"success":true}'

    class Body:
        async def inner_text(self, *, timeout):
            return "仍在编辑器"

    class Page:
        url = "https://jianghu.taobao.com/editor.html"

        def __init__(self):
            self.listeners = {}

        def on(self, event, listener):
            self.listeners[event] = listener

        def remove_listener(self, event, listener):
            assert self.listeners[event] is listener
            del self.listeners[event]

        def locator(self, selector):
            assert selector == "body"
            return Body()

    page = Page()

    def emit_final_request():
        page.listeners["request"](request)

        async def delayed_response():
            await asyncio.sleep(0.8)
            page.listeners["response"](Response(request))

        asyncio.create_task(delayed_response())

    class Primary:
        async def scroll_into_view_if_needed(self, *, timeout):
            pass

        async def click(self, *, timeout):
            if primary_submits:
                emit_final_request()

    class Confirmation:
        async def scroll_into_view_if_needed(self, *, timeout):
            pass

        async def click(self, *, timeout):
            nonlocal confirmations
            confirmations += 1
            if not primary_submits:
                emit_final_request()

    async def unique_action(actual_page, texts):
        assert actual_page is page
        return Primary() if texts == ("发布",) else Confirmation()

    async def noop(*_args, **_kwargs):
        pass

    monkeypatch.setattr(fk, "unique_action_by_text", unique_action)
    monkeypatch.setattr(fk, "classify_page_block", noop)
    result = await fk.submit_once(
        page,
        submit_texts=("发布",),
        confirm_texts=("确认发布",),
        api_hints=("mtop.taobao.bbs.edit.content.post",),
        request_guard_hints=("mtop.taobao.bbs.edit.content.post",),
        request_guard_matcher=_is_content_post_request,
        on_submit_request=seen.append,
        on_step=noop,
        timeout=2.0,
    )
    assert result.platform_post_id == "accepted"
    assert seen == [request]
    assert confirmations == (0 if primary_submits else 1)


@pytest.mark.asyncio
async def test_submit_once_ignores_old_response_before_final_click(monkeypatch):
    endpoint = "https://h5api.m.taobao.com/h5/mtop.taobao.bbs.edit.content.post/1.0/"
    old_request = type("Request", (), {"method": "POST", "url": endpoint})()

    class Response:
        status = 200
        url = endpoint
        request = old_request

        async def text(self):
            return '{"success":true}'

    class Primary:
        async def scroll_into_view_if_needed(self, *, timeout):
            pass

        async def click(self, *, timeout):
            pass

    class Body:
        async def inner_text(self, *, timeout):
            return "仍在编辑器"

    class Page:
        url = "https://jianghu.taobao.com/editor.html"

        def __init__(self):
            self.listeners = {}

        def on(self, event, listener):
            self.listeners[event] = listener

        def remove_listener(self, event, listener):
            assert self.listeners[event] is listener
            del self.listeners[event]

        def locator(self, selector):
            assert selector == "body"
            return Body()

    page = Page()

    async def unique_action(actual_page, texts):
        assert actual_page is page
        page.listeners["response"](Response())
        return Primary()

    async def noop(*_args, **_kwargs):
        pass

    monkeypatch.setattr(fk, "unique_action_by_text", unique_action)
    monkeypatch.setattr(fk, "classify_page_block", noop)
    with pytest.raises(UnknownError, match="结果保持 unknown"):
        await fk.submit_once(
            page,
            submit_texts=("发布",),
            confirm_texts=(),
            api_hints=("mtop.taobao.bbs.edit.content.post",),
            request_guard_hints=("mtop.taobao.bbs.edit.content.post",),
            request_guard_matcher=_is_content_post_request,
            timeout=0.01,
        )


pytestmark = pytest.mark.usefixtures("legacy_portal_body_renderer")
