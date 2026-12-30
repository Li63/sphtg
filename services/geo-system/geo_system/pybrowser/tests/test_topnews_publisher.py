import asyncio
import json
import os
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.errors import (  # noqa: E402
    ContentRejectedError,
    FormatRepairExhaustedError,
    PlatformDownError,
    UnknownError,
)
from app.progress import SUBMIT_STATE_FINAL_STARTED  # noqa: E402
from app.publishers import browserkit as bk  # noqa: E402
from app.publishers import topnews  # noqa: E402
from app.publishers.topnews import (  # noqa: E402
    _EDITOR,
    _SUBMIT,
    _SUBMIT_SELECTOR,
    _accepted_response,
    _declaration_icon_selected,
    _submit_control,
    TopnewsPublisher,
    declaration_label,
)
from app.schemas import Account, Article, PublishOpts  # noqa: E402


def test_topnews_uses_current_hash_editor_and_submit_text():
    assert _EDITOR == "https://mp.topnews.cn/#/scriptWrite"
    assert _SUBMIT == ("提交",)
    assert _SUBMIT_SELECTOR == ".rightPart .submitBtn[type='primary']"


def test_topnews_submit_control_requires_exact_enabled_primary_control():
    class FakeControl:
        def __init__(self, *, visible=True, aria_disabled="", classes="submitBtn"):
            self.visible = visible
            self.aria_disabled = aria_disabled
            self.classes = classes

        @property
        def first(self):
            return self

        def filter(self, *, has_text):
            assert has_text.fullmatch("提交")
            return self

        async def count(self):
            return 1

        async def is_visible(self):
            return self.visible

        async def get_attribute(self, name):
            if name == "aria-disabled":
                return self.aria_disabled
            if name == "class":
                return self.classes
            raise AssertionError(name)

    class FakePage:
        def __init__(self, control):
            self.control = control

        def locator(self, selector):
            assert selector == _SUBMIT_SELECTOR
            return self.control

    enabled = FakeControl()
    assert asyncio.run(_submit_control(FakePage(enabled))) is enabled
    assert asyncio.run(_submit_control(FakePage(FakeControl(aria_disabled="true")))) is None
    assert asyncio.run(_submit_control(FakePage(FakeControl(classes="submitBtn is-disabled")))) is None


def test_topnews_declaration_mapping_only_uses_publish_option():
    assert declaration_label(False) == "内容无需标注"
    assert declaration_label(True) == "含AI生成内容"


def test_topnews_acceptance_extracts_global_id():
    accepted, post_id, _ = _accepted_response(
        '{"code":0,"msg":"Success","data":{"global_id":"news-123"}}'
    )
    assert accepted is True
    assert post_id == "news-123"

    rejected, rejected_id, message = _accepted_response(
        '{"code":1001,"msg":"内容不符合规范","data":[]}'
    )
    assert rejected is False
    assert rejected_id == ""
    assert message == "内容不符合规范"

    accepted_without_id, missing_id, _ = _accepted_response(
        '{"code":0,"msg":"Success","data":{}}'
    )
    assert accepted_without_id is True
    assert missing_id == ""






def test_topnews_declaration_detects_selected_embedded_icon():
    unchecked = "data:image/png;base64,unchecked"
    checked = "data:image/png;base64,checked"
    sources = [unchecked, checked, unchecked, unchecked]

    assert _declaration_icon_selected(checked, sources)
    assert not _declaration_icon_selected(unchecked, sources)
    assert not _declaration_icon_selected(unchecked, [unchecked] * 4)


def test_topnews_choose_declaration_accepts_icon_change_after_one_click():
    class FakeImage:
        @property
        def first(self):
            return self

        async def get_attribute(self, name):
            assert name == "src"
            return "checked-data-uri" if target.selected else "unchecked-data-uri"

    class FakeTarget:
        selected = False
        clicks = 0

        @property
        def first(self):
            return self

        def filter(self, *, has_text):
            assert has_text.fullmatch("含AI生成内容")
            return self

        async def count(self):
            return 1

        async def is_visible(self):
            return True

        def locator(self, selector):
            assert selector == "img.originalIcon"
            return image

        async def click(self):
            self.clicks += 1
            self.selected = True

    class FakeAllIcons:
        async def evaluate_all(self, _script):
            selected = "checked-data-uri" if target.selected else "unchecked-data-uri"
            return ["unchecked-data-uri", selected, "unchecked-data-uri", "unchecked-data-uri"]

    class FakePage:
        def locator(self, selector):
            if selector == ".originalRadio":
                return target
            if selector == ".originalRadio img.originalIcon":
                return all_icons
            raise AssertionError(selector)

    target = FakeTarget()
    image = FakeImage()
    all_icons = FakeAllIcons()

    asyncio.run(TopnewsPublisher()._choose_declaration(FakePage(), "含AI生成内容"))

    assert target.clicks == 1


def _rich_html() -> str:
    return (
        "<h2>标题</h2><p><strong>重点正文</strong></p>"
        "<ul><li>事项一</li><li>事项二</li></ul>"
        "<blockquote>引用内容</blockquote>"
        "<table><tr><td>表格内容与完整正文</td></tr></table>"
    )


def _rich_markdown() -> str:
    return (
        "## 标题\n\n**重点正文**\n\n- 事项一\n- 事项二\n\n"
        "> 引用内容\n\n| 表头 | 值 |\n| --- | --- |\n| 表格内容 | 完整正文 |"
    )


def test_topnews_body_resolver_prefers_dedicated_selectors(monkeypatch):
    class Candidate:
        async def evaluate(self, _script, arg):
            if isinstance(arg, dict):
                return {"eligible": True, "kind": "tinymce", "tag_name": "body"}
            assert arg == "data-geo-topnews-body"
            return True

    page = object()
    candidate = Candidate()

    async def dedicated_body_editor(root, selectors, **kwargs):
        assert root is page
        assert selectors == topnews._BODY
        assert kwargs == {"timeout": 0}
        return candidate, page, 0, {
            "eligible": True,
            "kind": "tinymce",
            "tag_name": "body",
        }

    detector = AsyncMock(side_effect=AssertionError("detector must not run"))
    monkeypatch.setattr(topnews.fk, "_dedicated_body_editor", dedicated_body_editor)
    monkeypatch.setattr(topnews.fk, "detect_body_editor", detector)
    monkeypatch.setattr(topnews.fk, "_replace_editor_marker", AsyncMock(return_value=True))

    resolved = asyncio.run(
        topnews.fk.resolve_body_editor(
            page, topnews._BODY, timeout=0, marker="data-geo-topnews-body"
        )
    )

    assert resolved is not None
    assert resolved.priority == "dedicated"
    assert resolved.root is page
    assert resolved.selector == '[data-geo-topnews-body="1"]'
    detector.assert_not_awaited()


def test_topnews_body_resolver_invokes_detector_fallback(monkeypatch):
    page = object()
    locator = AsyncMock()
    locator.evaluate.return_value = True
    fallback = topnews.fk.DetectedEditor(
        kind="contenteditable",
        selector=".article-body",
        priority="semantic",
        frame_scope="main",
        tag_name="div",
        locator=locator,
        root=page,
    )
    monkeypatch.setattr(
        topnews.fk, "_dedicated_body_editor", AsyncMock(return_value=None)
    )
    detector = AsyncMock(return_value=fallback)
    monkeypatch.setattr(topnews.fk, "detect_body_editor", detector)
    monkeypatch.setattr(topnews.fk, "_replace_editor_marker", AsyncMock(return_value=True))

    resolved = asyncio.run(
        topnews.fk.resolve_body_editor(
            page, topnews._BODY, timeout=0, marker="data-geo-topnews-body"
        )
    )

    assert resolved is not None
    assert resolved.priority == "semantic"
    assert resolved.selector == '[data-geo-topnews-body="1"]'
    detector.assert_awaited_once_with(page, timeout=0)


def test_topnews_unsafe_or_missing_body_fails_closed_before_write(monkeypatch):
    page = SimpleNamespace(evaluate=AsyncMock())
    resolver = AsyncMock(return_value=None)
    executor = AsyncMock(side_effect=AssertionError("write executor must not run"))
    monkeypatch.setattr(topnews.fk, "resolve_body_editor", resolver)
    monkeypatch.setattr(topnews.bk, "execute_body_write_repair", executor)

    with pytest.raises(PlatformDownError, match="正文编辑器未找到"):
        asyncio.run(TopnewsPublisher()._fill_body(page, "safe body"))

    resolver.assert_awaited_once_with(
        page,
        topnews._BODY,
        timeout=30.0,
        marker="data-geo-topnews-body",
    )
    page.evaluate.assert_not_awaited()
    executor.assert_not_awaited()




def test_topnews_strategies_reuse_one_authoritative_render(monkeypatch):
    markdown = "## 标题\n\n**重点正文**\n\n- 事项一\n- 事项二\n\n> 引用内容"
    expected_html = topnews.mdrender.apply_inline_style(
        topnews.mdrender.render_markdown_to_html(topnews.fk.without_images(markdown))
    )

    async def resolve_body_editor(_page, selectors, *, timeout, marker):
        assert selectors == topnews._BODY
        assert timeout == 30.0
        assert marker == "data-geo-topnews-body"
        return SimpleNamespace(root=object(), selector='[data-geo-topnews-body="1"]')

    async def execute(**kwargs):
        assert kwargs["authoritative_source"] == markdown
        assert kwargs["capability"] == "rich"
        strategies = kwargs["strategies"]
        assert [item.strategy for item in strategies] == ["tinymce_set_content"]
        for item in strategies:
            assert not hasattr(item, "readback")
            assert item.render(markdown) == expected_html
        expected = bk.summarize_html_structure(expected_html)
        return bk.BodyWriteResult(
            strategy="tinymce_set_content",
            capability="rich",
            expected_structure=expected,
            format_preserved=False,
            dispatched=True,
            draft_reloaded=False,
            reason="write_dispatched",
        )

    publisher = TopnewsPublisher()
    monkeypatch.setattr(topnews.fk, "resolve_body_editor", resolve_body_editor)
    monkeypatch.setattr(topnews.bk, "execute_body_write_repair", execute)
    monkeypatch.setattr(topnews.bk, "eval_script", AsyncMock(return_value=True))

    result = asyncio.run(publisher._fill_body(object(), markdown))

    assert result.mode == "tinymce_set_content"
    assert result.format_preserved is False
    assert result.draft_reloaded is False
    assert result.expected_structure == bk.summarize_html_structure(expected_html)


def test_topnews_missing_tinymce_selects_one_html_paste(monkeypatch):
    root = SimpleNamespace(evaluate=AsyncMock(return_value=False))
    editor = SimpleNamespace(root=root, selector='[data-geo-topnews-body="1"]')
    pasted = AsyncMock(return_value=False)

    async def execute(**kwargs):
        assert len(kwargs["strategies"]) == 1
        path = kwargs["strategies"][0]
        assert path.strategy == "clipboard_html"
        assert await path.write("<p>body</p>") is False
        return bk.BodyWriteResult(strategy=path.strategy, capability="rich", dispatched=True)

    monkeypatch.setattr(topnews.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(topnews.bk, "eval_script", AsyncMock(return_value=False))
    monkeypatch.setattr(topnews.bk, "synthetic_paste_html", pasted)
    monkeypatch.setattr(topnews.bk, "execute_body_write_repair", execute)
    asyncio.run(TopnewsPublisher()._fill_body(object(), "body"))

    pasted.assert_awaited_once_with(root, editor.selector, "<p>body</p>")


def test_topnews_paste_fallback_dispatches_once_after_safe_clear(monkeypatch):
    root = SimpleNamespace(evaluate=AsyncMock(side_effect=[False, True]))
    editor = SimpleNamespace(root=root, selector='[data-geo-topnews-body="1"]')
    pasted = AsyncMock(return_value=True)
    monkeypatch.setattr(topnews.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(topnews.bk, "synthetic_paste_html", pasted)

    result = asyncio.run(TopnewsPublisher()._fill_body(object(), "body"))

    assert result.strategy == "clipboard_html"
    assert result.dispatched is True
    pasted.assert_awaited_once()
    assert pasted.await_args.args[:2] == (root, editor.selector)
    assert ">body</p>" in pasted.await_args.args[2]
    assert root.evaluate.await_count == 2


def test_topnews_paste_fallback_stops_when_editor_cannot_clear(monkeypatch):
    root = SimpleNamespace(evaluate=AsyncMock(return_value=False))
    editor = SimpleNamespace(root=root, selector='[data-geo-topnews-body="1"]')
    pasted = AsyncMock(return_value=True)
    monkeypatch.setattr(topnews.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    monkeypatch.setattr(topnews.bk, "synthetic_paste_html", pasted)

    with pytest.raises(FormatRepairExhaustedError):
        asyncio.run(TopnewsPublisher()._fill_body(object(), "body"))

    pasted.assert_not_awaited()


def test_topnews_exhaustion_raises_structured_format_error(monkeypatch):
    markdown = "## 标题\n\n**重点正文**"
    async def resolve_body_editor(_page, _selectors, *, timeout, marker):
        assert timeout == 30.0
        assert marker == "data-geo-topnews-body"
        return SimpleNamespace(root=object(), selector='[data-geo-topnews-body="1"]')

    expected = bk.summarize_html_structure(_rich_html())
    actual = bk.summarize_html_structure("<p>标题重点正文</p>")

    async def execute(**kwargs):
        assert kwargs["authoritative_source"] == markdown
        return bk.BodyWriteResult(
            strategy="clipboard_html",
            capability="rich",
            expected_structure=expected,
            actual_structure=actual,
            format_preserved=False,
            dispatched=False,
            reason="write_failed",
            draft_reloaded=False,
        )

    publisher = TopnewsPublisher()
    monkeypatch.setattr(topnews.fk, "resolve_body_editor", resolve_body_editor)
    monkeypatch.setattr(topnews.bk, "execute_body_write_repair", execute)

    with pytest.raises(FormatRepairExhaustedError) as raised:
        asyncio.run(publisher._fill_body(object(), markdown))

    validation = raised.value.format_validation
    assert validation["strategy"] == "clipboard_html"
    assert validation["capability"] == "rich"
    assert validation["expected_structure"] == expected
    assert validation["actual_structure"] == actual
    assert validation["format_preserved"] is False
    assert validation["draft_reloaded"] is False
    assert validation["reason"] == "write_failed"






def test_topnews_cover_none_dry_run_checks_submit_without_final_action(
    monkeypatch,
):
    publisher = TopnewsPublisher()
    events: list[str] = []
    final_states: list[str] = []

    async def fill_control(_page, selectors, _value, *, label):
        events.append(f"fill-{label}")

    async def fill_body(_page, html):
        assert bk.summarize_html_structure(html).text_length > 0
        events.append("body-write")
        return object()

    async def choose_category(_page):
        events.append("category")

    async def choose_declaration(_page, value):
        assert value == "内容无需标注"
        events.append("declaration")

    async def choose_cover(_page, value):
        assert value == "none"
        events.append("cover-none")
        return "无封面"

    async def submit_control(_page):
        events.append("submit-control")
        return object()

    async def on_step(_step, state=""):
        if state:
            final_states.append(state)

    monkeypatch.setattr(topnews.fk, "fill_control", fill_control)
    monkeypatch.setattr(topnews.fk, "local_image_paths", lambda *_a, **_k: [])
    monkeypatch.setattr(topnews, "_submit_control", submit_control)
    publisher._fill_body = fill_body
    publisher._choose_category = choose_category
    publisher._choose_declaration = choose_declaration
    publisher._choose_cover_mode = choose_cover
    publisher._upload_covers = AsyncMock(
        side_effect=AssertionError("cover_mode=none must not upload covers")
    )
    publisher._submit = AsyncMock(
        side_effect=AssertionError("dry-run must not enter final submit")
    )

    result = asyncio.run(
        publisher.do_publish(
            object(),
            Account(
                id=1,
                platform_code="topnews",
                extra_config={
                    "channel_id": "news.local-42",
                    "work_declaration": "original",
                    "cover_mode": "none",
                },
            ),
            Article(
                title="顶端新闻无封面格式验收",
                content=(
                    "## 标题\n\n**重点正文**\n\n- 事项一\n- 事项二\n\n"
                    "> 引用内容\n\n| 表头 | 值 |\n| --- | --- |\n| 内容 | 完整正文 |"
                ),
            ),
            PublishOpts(dry_run=True),
            on_step,
        )
    )

    assert result.platform_post_id == "dry-run"
    assert events.index("cover-none") < events.index("submit-control")
    assert "body-readback" not in events
    assert final_states == []
    publisher._upload_covers.assert_not_awaited()
    publisher._submit.assert_not_awaited()


async def _async(value):
    return value


class _StatefulTopnewsEditorPage:
    """Minimal TinyMCE model that exercises Topnews' real write strategies."""

    def __init__(self, writes, *, reload_transform=None):
        self.html = ""
        self.writes = list(writes)
        self.reload_transform = reload_transform or (lambda value: value)
        self.write_attempts = []
        self.reload_count = 0
        self.reload = AsyncMock(side_effect=self._reload)
        self.wait_for_load_state = AsyncMock()

    async def _reload(self, **_kwargs):
        self.reload_count += 1
        self.html = self.reload_transform(self.html)

    async def evaluate(self, script, *args):
        if "getContent" in script:
            raise AssertionError("body readback is forbidden")
        if "return Boolean(e&&e.getBody()===document.querySelector(sel))" in script:
            return True
        if "setContent('')" in script:
            self.html = ""
            return True
        if args and "e.setContent(html)" in script and "execCommand" not in script:
            strategy = "tinymce_set_content"
        else:
            raise AssertionError(f"unexpected editor script: {script}")
        payload = args[0]["html"] if isinstance(args[0], dict) else args[0]
        transform = self.writes.pop(0)
        self.html = transform(payload)
        self.write_attempts.append(strategy)
        return True


def _run_real_topnews_body_repair(monkeypatch, page):
    publisher = TopnewsPublisher()
    editor = SimpleNamespace(root=page, selector='[data-geo-topnews-body="1"]')
    monkeypatch.setattr(topnews.fk, "resolve_body_editor", AsyncMock(return_value=editor))
    return publisher, asyncio.run(publisher._fill_body(page, _rich_markdown()))


def test_topnews_body_write_dispatches_once_without_draft_or_readback(monkeypatch):
    page = _StatefulTopnewsEditorPage([lambda html: html])
    publisher, result = _run_real_topnews_body_repair(monkeypatch, page)
    assert result.strategy == "tinymce_set_content"
    assert result.dispatched is True
    assert result.format_preserved is False
    assert result.draft_reloaded is False
    assert page.write_attempts == ["tinymce_set_content"]
    assert page.reload_count == 0
    assert publisher._body_write_result is result


def test_topnews_write_returning_true_never_retries(monkeypatch):
    page = _StatefulTopnewsEditorPage([lambda _html: "<p>partial</p>"])
    _publisher, result = _run_real_topnews_body_repair(monkeypatch, page)
    assert result.strategy == "tinymce_set_content"
    assert page.write_attempts == ["tinymce_set_content"]
    assert page.reload_count == 0


def test_topnews_write_returning_false_stops_before_second_strategy(monkeypatch):
    page = _StatefulTopnewsEditorPage([lambda html: html])
    original_evaluate = page.evaluate
    async def evaluate(script, *args):
        if args and "e.setContent(html)" in script and "execCommand" not in script:
            page.write_attempts.append("tinymce_set_content")
            return False
        return await original_evaluate(script, *args)
    page.evaluate = evaluate
    with pytest.raises(FormatRepairExhaustedError):
        _run_real_topnews_body_repair(monkeypatch, page)
    assert page.write_attempts == ["tinymce_set_content"]
    assert page.reload_count == 0






_TOPNEWS_IFRAME_MARKDOWN = (
    "## 重载标题\n\n正文 **重点内容**\n\n- 列表甲\n- 列表乙\n\n"
    "> 引用内容\n\n```python\nprint('topnews')\n```\n\n完整性尾段"
)


def _topnews_tinymce_shell() -> str:
    return """
    <!doctype html><html><body>
      <script>
        (() => {
        const frame = document.createElement('iframe');
        frame.id = 'editor-frame';
        frame.title = 'TinyMCE editor';
        frame.style.cssText = 'width:760px;height:420px';
        document.body.appendChild(frame);
        frame.contentDocument.open();
        frame.contentDocument.write('<!doctype html><html><body></body></html>');
        frame.contentDocument.close();
        const body = frame.contentDocument.body;
        frame.contentDocument.documentElement.style.minHeight = '360px';
        body.id = 'tinymce';
        body.className = 'mce-content-body';
        body.contentEditable = 'true';
        body.setAttribute('aria-label', '文章正文');
        body.style.cssText = 'width:100%;min-height:360px;margin:0';
        window.tinymce = {activeEditor: {
            getBody: () => frame.contentDocument.body,
            getContent: () => frame.contentDocument.body.innerHTML,
            setContent: html => { frame.contentDocument.body.innerHTML = html; },
            execCommand: (name, _ui, html) => {
              if (name !== 'mceInsertContent') return false;
              frame.contentDocument.body.insertAdjacentHTML('beforeend', html); return true;
            },
            fire: () => true,
            focus: () => frame.contentDocument.body.focus()
        }};
        })();
      </script>
    </body></html>
    """


class _ReloadingTopnewsTinyMcePage:
    """Real iframe DOM that persists and remounts TinyMCE draft content."""

    def __init__(self, actual, *, reload_damage: str | None = None) -> None:
        self.actual = actual
        self.reload_damage = reload_damage
        self.saved_html = ""
        self.reloads = 0
        self.saves = 0

    @property
    def frames(self):
        return self.actual.frames

    def __getattr__(self, name):
        return getattr(self.actual, name)

    async def mount(self, html: str = "") -> None:
        await self.actual.set_content(_topnews_tinymce_shell())
        await self.actual.wait_for_function(
            "() => { try { return !!(window.tinymce && window.tinymce.activeEditor.getBody()); } catch (_) { return false; } }"
        )
        frame = self.actual.frames[1]
        await frame.locator("body#tinymce").evaluate(
            "(el, value) => { el.innerHTML = value; }", html
        )

    async def save_draft(self, _page) -> bool:
        self.saves += 1
        self.saved_html = await self.actual.frames[1].locator(
            "body#tinymce"
        ).inner_html()
        return True

    async def reload(self, **kwargs) -> None:
        assert kwargs == {"wait_until": "commit", "timeout": 30000}
        self.reloads += 1
        await self.mount(self.saved_html)
        if self.reload_damage:
            await self.damage(self.reload_damage)

    async def wait_for_load_state(self, state: str, **kwargs) -> None:
        assert state == "domcontentloaded"
        assert kwargs == {"timeout": 15000}

    async def damage(self, kind: str) -> None:
        scripts = {
            "title": """() => { const e=document.querySelector('h2'); const p=document.createElement('p'); p.textContent=e.textContent; e.replaceWith(p); }""",
            "list": """() => { const e=document.querySelector('ul'); const p=document.createElement('p'); p.textContent=e.textContent; e.replaceWith(p); }""",
            "blockquote": """() => { const e=document.querySelector('blockquote'); const p=document.createElement('p'); p.textContent=e.textContent; e.replaceWith(p); }""",
            "code": """() => { const e=document.querySelector('pre'); const p=document.createElement('p'); p.textContent=e.textContent; e.replaceWith(p); }""",
            "image": """() => document.querySelector('img').remove()""",
            "partial": """() => document.querySelector('p:last-child').remove()""",
        }
        await self.actual.frames[1].evaluate(scripts[kind])




def _configure_topnews_final_submit_pipeline(monkeypatch, publisher, html):
    structure = bk.summarize_html_structure(html)

    async def fill_body(_page, _markdown):
        publisher._expected_body_structure = structure
        publisher._body_write_result = bk.BodyWriteResult(
            strategy="tinymce_set_content",
            capability="rich",
            expected_structure=structure,
            actual_structure=structure,
            text_coverage=1.0,
            format_preserved=True,
            dispatched=True,
            draft_reloaded=False,
        )
        return publisher._body_write_result

    monkeypatch.setattr(topnews.fk, "fill_control", AsyncMock())
    monkeypatch.setattr(topnews.fk, "local_image_paths", lambda *_a, **_k: [])
    monkeypatch.setattr(publisher, "_fill_body", fill_body)
    monkeypatch.setattr(publisher, "_choose_category", AsyncMock())
    monkeypatch.setattr(publisher, "_choose_declaration", AsyncMock())
    monkeypatch.setattr(publisher, "_choose_cover_mode", AsyncMock(return_value="无封面"))


def _topnews_publish_inputs():
    return (
        Account(
            id=1,
            platform_code="topnews",
            extra_config={
                "channel_id": "news.local-42",
                "work_declaration": "original",
                "cover_mode": "none",
            },
        ),
        Article(title="local-only", content=_rich_html()),
        PublishOpts(dry_run=False),
    )


def test_topnews_final_submit_clicks_once_after_checkpoint(monkeypatch):
    class Request:
        method = "POST"
        url = "https://mp.topnews.cn/api/article/add"

    class Response:
        status = 200
        url = "https://mp.topnews.cn/api/article/add"
        request = Request()

        async def text(self):
            return '{"code":0,"data":{"global_id":"local-accepted-1"}}'

    class Submit:
        clicks = 0

        async def scroll_into_view_if_needed(self, **_kwargs):
            return None

        async def click(self, **_kwargs):
            self.clicks += 1
            response = Response()
            for handler in list(page.handlers["request"]):
                handler(response.request)
            for handler in list(page.handlers["response"]):
                handler(response)

    class Page:
        url = "https://mp.topnews.cn/#/scriptWrite"

        def __init__(self):
            self.handlers = {"request": [], "response": []}

        def on(self, event, handler):
            self.handlers[event].append(handler)

        def remove_listener(self, event, handler):
            self.handlers[event].remove(handler)

    publisher = TopnewsPublisher()
    page = Page()
    submit = Submit()
    html = _rich_html()
    states = []
    _configure_topnews_final_submit_pipeline(monkeypatch, publisher, html)
    monkeypatch.setattr(topnews, "_submit_control", AsyncMock(return_value=submit))

    async def on_step(message, state=""):
        states.append((message, state))

    result = asyncio.run(
        publisher.do_publish(page, *_topnews_publish_inputs(), on_step)
    )

    assert result.platform_post_id == "local-accepted-1"
    assert submit.clicks == 1
    assert [state for _, state in states if state] == [SUBMIT_STATE_FINAL_STARTED]
    assert page.handlers == {"request": [], "response": []}

    with pytest.raises(UnknownError, match="检查点已尝试"):
        asyncio.run(publisher.do_publish(page, *_topnews_publish_inputs(), on_step))
    assert submit.clicks == 1
    assert [state for _, state in states if state] == [SUBMIT_STATE_FINAL_STARTED]




def test_topnews_missing_final_control_is_pre_checkpoint_platform_down(monkeypatch):
    publisher = TopnewsPublisher()
    states = []
    _configure_topnews_final_submit_pipeline(monkeypatch, publisher, _rich_html())
    monkeypatch.setattr(topnews, "_submit_control", AsyncMock(return_value=None))
    submit = AsyncMock(side_effect=AssertionError("missing control reached submit"))
    monkeypatch.setattr(publisher, "_submit", submit)

    async def on_step(message, state=""):
        states.append((message, state))

    with pytest.raises(PlatformDownError, match="最终提交按钮未找到"):
        asyncio.run(publisher.do_publish(object(), *_topnews_publish_inputs(), on_step))

    assert [state for _, state in states if state] == []
    submit.assert_not_awaited()


def test_topnews_success_code_without_stable_id_is_unknown_and_not_retried(
    monkeypatch,
):
    class Request:
        method = "POST"
        url = "https://mp.topnews.cn/api/article/add"

    class Response:
        status = 200
        url = "https://mp.topnews.cn/api/article/add"
        request = Request()

        async def text(self):
            return '{"code":0,"msg":"Success","data":{}}'

    class Submit:
        clicks = 0

        async def scroll_into_view_if_needed(self, **_kwargs):
            return None

        async def click(self, **_kwargs):
            self.clicks += 1
            response = Response()
            for handler in list(page.handlers["request"]):
                handler(response.request)
            for handler in list(page.handlers["response"]):
                handler(response)

    class Page:
        url = "https://mp.topnews.cn/#/scriptWrite"

        def __init__(self):
            self.handlers = {"request": [], "response": []}

        def on(self, event, handler):
            self.handlers[event].append(handler)

        def remove_listener(self, event, handler):
            self.handlers[event].remove(handler)

    publisher = TopnewsPublisher()
    page = Page()
    submit = Submit()
    states = []
    _configure_topnews_final_submit_pipeline(monkeypatch, publisher, _rich_html())
    monkeypatch.setattr(topnews, "_submit_control", AsyncMock(return_value=submit))

    async def on_step(message, state=""):
        states.append((message, state))

    result = asyncio.run(
        publisher.do_publish(page, *_topnews_publish_inputs(), on_step)
    )
    assert result.submission_receipt == "publish_api_accepted"

    assert submit.clicks == 1
    assert [state for _, state in states if state] == [SUBMIT_STATE_FINAL_STARTED]
    assert page.handlers == {"request": [], "response": []}


def test_topnews_checkpoint_then_uncertain_click_is_unknown_and_never_retried(monkeypatch):
    monkeypatch.setattr(topnews, "_FINAL_OBSERVATION_TIMEOUT_S", 0.05)

    class Submit:
        clicks = 0

        async def scroll_into_view_if_needed(self, **_kwargs):
            return None

        async def click(self, **_kwargs):
            self.clicks += 1
            raise RuntimeError("local simulated lost browser response")

    class Page:
        url = "https://mp.topnews.cn/#/scriptWrite"

        def __init__(self):
            self.handlers = {"request": [], "response": []}

        def on(self, _event, handler):
            self.handlers[_event].append(handler)

        def remove_listener(self, _event, handler):
            self.handlers[_event].remove(handler)

    publisher = TopnewsPublisher()
    page = Page()
    submit = Submit()
    states = []
    _configure_topnews_final_submit_pipeline(monkeypatch, publisher, _rich_html())
    submit_control = AsyncMock(return_value=submit)
    monkeypatch.setattr(topnews, "_submit_control", submit_control)

    async def on_step(message, state=""):
        states.append((message, state))

    with pytest.raises(UnknownError, match="禁止再次点击"):
        asyncio.run(
            publisher.do_publish(page, *_topnews_publish_inputs(), on_step)
        )

    assert submit.clicks == 1
    assert submit_control.await_count == 1
    assert [state for _, state in states if state] == [SUBMIT_STATE_FINAL_STARTED]
    assert page.handlers == {"request": [], "response": []}


def test_topnews_article_add_requires_exact_post_route():
    from types import SimpleNamespace

    valid = SimpleNamespace(method="POST", url="https://mp.topnews.cn/api/article/add?source=editor")
    assert topnews._is_article_add_request(valid)
    for method, url in (
        ("GET", valid.url),
        ("POST", "https://mp.topnews.cn/api/article/additional"),
        ("POST", "https://other.example/api/article/add"),
        ("POST", "http://mp.topnews.cn/api/article/add"),
    ):
        assert not topnews._is_article_add_request(SimpleNamespace(method=method, url=url))


@pytest.mark.parametrize(
    ("old_body", "current_body", "accepted"),
    (
        ('{"code":400,"msg":"old failure"}', '{"code":0,"data":{"global_id":"current-1"}}', True),
        ('{"code":0,"data":{"global_id":"old-1"}}', '{"code":400,"msg":"current failure"}', False),
    ),
)
def test_topnews_old_article_add_response_cannot_decide_current_click(
    monkeypatch, old_body, current_body, accepted
):
    class Request:
        method = "POST"
        url = "https://mp.topnews.cn/api/article/add"

    class Response:
        status = 200
        url = Request.url

        def __init__(self, request, body):
            self.request = request
            self.body = body

        async def text(self):
            return self.body

    class Page:
        url = "https://mp.topnews.cn/#/scriptWrite"

        def __init__(self):
            self.handlers = {"request": [], "response": []}

        def on(self, event, handler):
            self.handlers[event].append(handler)

        def remove_listener(self, event, handler):
            self.handlers[event].remove(handler)

    page = Page()
    old_request = Request()
    current_request = Request()

    class Submit:
        clicks = 0

        async def scroll_into_view_if_needed(self, **_kwargs):
            for handler in list(page.handlers["request"]):
                handler(old_request)  # dispatched before the final click was armed
            return None

        async def click(self, **_kwargs):
            self.clicks += 1
            old_failure = Response(old_request, old_body)
            for handler in list(page.handlers["response"]):
                handler(old_failure)
            for handler in list(page.handlers["request"]):
                handler(current_request)
            current_success = Response(current_request, current_body)
            for handler in list(page.handlers["response"]):
                handler(current_success)

    submit = Submit()
    if accepted:
        result = asyncio.run(TopnewsPublisher()._submit(page, submit))
        assert result.platform_post_id == "current-1"
    else:
        with pytest.raises(ContentRejectedError, match="拒绝发布"):
            asyncio.run(TopnewsPublisher()._submit(page, submit))
    assert submit.clicks == 1
    assert page.handlers == {"request": [], "response": []}


@pytest.mark.asyncio
async def test_topnews_duplicate_current_submit_requests_remain_unknown():
    class Request:
        method = "POST"
        url = "https://mp.topnews.cn/api/article/add"

    class Response:
        status = 200

        def __init__(self, request):
            self.request = request

        async def text(self):
            return '{"code":0,"data":{"global_id":"accepted-1"}}'

    class Page:
        url = "https://mp.topnews.cn/#/scriptWrite"

        def __init__(self):
            self.handlers = {"request": [], "response": []}

        def on(self, event, handler):
            self.handlers[event].append(handler)

        def remove_listener(self, event, handler):
            self.handlers[event].remove(handler)

    page = Page()

    class Submit:
        async def scroll_into_view_if_needed(self, **_kwargs):
            pass

        async def click(self, **_kwargs):
            for request in (Request(), Request()):
                for handler in list(page.handlers["request"]):
                    handler(request)
                for handler in list(page.handlers["response"]):
                    handler(Response(request))

    with pytest.raises(UnknownError, match="请求数量无法唯一确认"):
        await TopnewsPublisher()._submit(page, Submit(), timeout=1.0)
    assert page.handlers == {"request": [], "response": []}


@pytest.mark.asyncio
@pytest.mark.parametrize("accepted", [True, False])
async def test_topnews_uncertain_final_click_keeps_receipt_listener(
    monkeypatch, accepted
):
    class Request:
        method = "POST"
        url = "https://mp.topnews.cn/api/article/add"

    class Response:
        status = 200

        def __init__(self, request):
            self.request = request

        async def text(self):
            return '{"code":0,"msg":"Success","data":{}}'

    class Page:
        url = "https://mp.topnews.cn/#/scriptWrite"

        def __init__(self):
            self.handlers = {"request": [], "response": []}

        def on(self, event, handler):
            self.handlers[event].append(handler)

        def remove_listener(self, event, handler):
            self.handlers[event].remove(handler)

    page = Page()

    class Submit:
        clicks = 0

        async def scroll_into_view_if_needed(self, **_kwargs):
            pass

        async def click(self, **_kwargs):
            self.clicks += 1
            if accepted:
                request = Request()
                for handler in page.handlers["request"]:
                    handler(request)
                response = Response(request)
                asyncio.get_running_loop().call_later(
                    0.45,
                    lambda: [handler(response) for handler in page.handlers["response"]],
                )
            raise TimeoutError("sensitive browser detail")

    monkeypatch.setattr(
        topnews.fk,
        "classify_page_block",
        AsyncMock(side_effect=RuntimeError("page redirected after click")),
    )
    submit = Submit()
    if accepted:
        result = await TopnewsPublisher()._submit(page, submit, timeout=1.2)
        assert result.submission_receipt == "publish_api_accepted"
    else:
        with pytest.raises(UnknownError, match="观察期内未取得本次回执") as caught:
            await TopnewsPublisher()._submit(page, submit, timeout=0.05)
        assert "sensitive browser detail" not in str(caught.value)
    assert submit.clicks == 1
    assert page.handlers == {"request": [], "response": []}


@pytest.mark.asyncio
async def test_topnews_body_image_modal_confirms_once_without_body_readback(monkeypatch):
    events = []

    class Control:
        first = None
        def __init__(self, name):
            self.name = name
            self.first = self
        async def count(self):
            return 1
        async def is_visible(self):
            return True
        async def click(self):
            events.append(self.name)
        async def set_input_files(self, paths):
            assert paths == ["/tmp/body.jpg"]
            events.append("upload")
        def filter(self, *, has_text):
            assert has_text.fullmatch("确定")
            return self

    class Modal:
        first = None
        def __init__(self):
            self.first = self
        async def wait_for(self, *, state, timeout):
            assert timeout == 10000
            events.append(state)
        def locator(self, selector):
            if selector == ".uploadedImg":
                return Control("uploaded")
            assert selector == ".submitBtn[type='primary']"
            return Control("confirm")

    class Page:
        def locator(self, selector):
            if selector == ".insertImgContainer":
                return Modal()
            assert "插入图片" in selector
            return Control("trigger")
        async def evaluate(self, *_args):
            raise AssertionError("body readback is forbidden")

    monkeypatch.setattr(topnews.fk, "first_locator", AsyncMock(return_value=Control("upload")))
    await TopnewsPublisher()._upload_body_images(Page(), ["/tmp/body.jpg"])
    assert events == ["trigger", "visible", "upload", "confirm", "hidden"]


pytestmark = pytest.mark.usefixtures("legacy_portal_body_renderer")
