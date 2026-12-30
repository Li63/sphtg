import asyncio
import os
import re
from unittest.mock import AsyncMock

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

import pytest  # noqa: E402

from app.errors import (  # noqa: E402
    ContentRejectedError,
    FormatRepairExhaustedError,
    LoginRequiredError,
    PlatformDownError,
    UnknownError,
)
from app.progress import SUBMIT_STATE_FINAL_STARTED  # noqa: E402
from app.publishers import browserkit as bk  # noqa: E402
from app.publishers import formkit as fk  # noqa: E402
from app.publishers import weixin_mp as weixin_mod  # noqa: E402
from app.publishers.weixin_mp import (  # noqa: E402
    WeixinMpPublisher,
    _looks_like_publish_submit,
    _published_post_id,
)


_DRAFT_RELOAD_MARKDOWN = """## 保存后的结构标题

这是用于验证微信公众号草稿重载 DOM 回读的完整正文内容。

- 列表一
- 列表二

> 引用内容

```python
answer = 42
```

![结构图片](https://fixture.invalid/structure.png)

不可丢失的尾段内容。
"""


def _degrade_persisted_html(html: str, loss: str) -> str:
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


def test_image_library_cover_waits_for_real_crop_confirmation(monkeypatch):
    publisher = WeixinMpPublisher()
    events: list[object] = []

    async def no_sleep(_seconds):
        return None

    async def open_cover(_page):
        events.append("open")
        return True

    async def click_library(_page, text):
        assert text == "从图片库选择"
        events.append("library")
        return True

    async def has_input(*_args, **_kwargs):
        events.append("input")
        return True

    async def set_files(*_args, **_kwargs):
        events.append("upload")

    async def click_next(_page, timeout):
        events.append(("next", timeout))

    async def wait_confirm(_page, timeout):
        events.append(("confirm", timeout))
        return True

    async def reject_single_probe(_page):
        raise AssertionError("图片库裁剪不得退回单次确认探测")

    monkeypatch.setattr("app.publishers.weixin_mp.asyncio.sleep", no_sleep)
    monkeypatch.setattr("app.publishers.weixin_mp.bk.has_element", has_input)
    monkeypatch.setattr("app.publishers.weixin_mp.bk.set_files_on_input", set_files)
    monkeypatch.setattr(publisher, "_open_cover_panel", open_cover)
    monkeypatch.setattr(publisher, "_real_click_text", click_library)
    monkeypatch.setattr(publisher, "_wait_and_click_next", click_next)
    monkeypatch.setattr(publisher, "_wait_and_click_cover_confirm", wait_confirm)
    monkeypatch.setattr(publisher, "_mark_click_cover_confirm", reject_single_probe)

    asyncio.run(publisher._run_cover_flow(object(), "/tmp/cover.png"))

    assert events == [
        "open",
        "library",
        "input",
        "upload",
        ("next", 25.0),
        ("confirm", 25.0),
    ]
    assert publisher._cover_stage == "已点「确认」(封面流程走完)"


def test_editor_blank_shell_reloads_once_before_continuing(monkeypatch):
    publisher = WeixinMpPublisher()
    ready = iter([False, True])

    class Page:
        def __init__(self):
            self.gotos: list[str] = []
            self.reloads = 0

        async def goto(self, url, **_kwargs):
            self.gotos.append(url)

        async def wait_for_load_state(self, *_args, **_kwargs):
            return None

        async def reload(self, **_kwargs):
            self.reloads += 1

    async def token(_page):
        return "12345"

    async def body_ready(_page, _timeout):
        return next(ready)

    page = Page()
    monkeypatch.setattr(publisher, "_extract_token", token)
    monkeypatch.setattr(publisher, "_wait_for_editor_body", body_ready)

    asyncio.run(publisher.open_editor(page, object(), object()))

    assert page.reloads == 1
    assert page.gotos[-1].endswith("token=12345&lang=zh_CN")


def _detected(root, selector='[data-geo-weixin-body="1"]', locator=None):
    return fk.DetectedEditor(
        kind="contenteditable",
        selector=selector,
        priority="dedicated",
        frame_scope="main",
        tag_name="div",
        locator=locator,
        root=root,
    )


def test_body_resolution_prefers_platform_prosemirror_path(monkeypatch):
    publisher = WeixinMpPublisher()
    page = object()

    async def platform_found(*_args, **_kwargs):
        return True

    async def unexpected_resolver(*_args, **_kwargs):
        raise AssertionError("safe resolver must run only after platform path fails")

    monkeypatch.setattr(weixin_mod.bk, "eval_script", platform_found)
    monkeypatch.setattr(weixin_mod.fk, "resolve_body_editor", unexpected_resolver)

    assert asyncio.run(publisher._wait_for_editor_body(page, 3.0)) is True
    assert publisher._body_target(page) == (
        page,
        '[data-geo-weixin-body="1"]',
    )


def test_body_resolution_uses_safe_fallback_root_and_marker(monkeypatch):
    publisher = WeixinMpPublisher()
    page, iframe = object(), object()
    calls = []

    async def platform_missing(*_args, **_kwargs):
        return False

    async def resolver(got_page, selectors, *, timeout, marker):
        calls.append((got_page, selectors, timeout, marker))
        return _detected(iframe)

    monkeypatch.setattr(weixin_mod.bk, "eval_script", platform_missing)
    monkeypatch.setattr(weixin_mod.fk, "resolve_body_editor", resolver)

    assert asyncio.run(publisher._wait_for_editor_body(page, 7.0)) is True
    assert publisher._body_target(page) == (
        iframe,
        '[data-geo-weixin-body="1"]',
    )
    assert calls == [
        (page, weixin_mod._BODY_FALLBACK_SELECTORS, 7.0, "data-geo-weixin-body")
    ]


def test_secondary_editor_rejection_fails_before_any_body_write(monkeypatch):
    publisher = WeixinMpPublisher()

    class SecondaryLocator:
        async def evaluate(self, _script):
            return True

    class Article:
        content = "正文"
        inline_images = {}

    async def platform_missing(*_args, **_kwargs):
        return False

    async def rejects_secondary(*_args, **_kwargs):
        return _detected(object(), locator=SecondaryLocator())

    async def unexpected_write(**_kwargs):
        raise AssertionError("body write must not start without a safe editor")

    monkeypatch.setattr(weixin_mod.bk, "eval_script", platform_missing)
    monkeypatch.setattr(weixin_mod.fk, "resolve_body_editor", rejects_secondary)
    monkeypatch.setattr(weixin_mod.bk, "execute_body_write_repair", unexpected_write)

    with pytest.raises(PlatformDownError, match="正文编辑区"):
        asyncio.run(publisher._fill_body(object(), Article(), None))


def test_editor_blank_shell_fails_after_single_reload(monkeypatch):
    publisher = WeixinMpPublisher()

    class Page:
        def __init__(self):
            self.reloads = 0

        async def goto(self, *_args, **_kwargs):
            return None

        async def wait_for_load_state(self, *_args, **_kwargs):
            return None

        async def reload(self, **_kwargs):
            self.reloads += 1

    async def token(_page):
        return "12345"

    async def never_ready(_page, _timeout):
        return False

    page = Page()
    monkeypatch.setattr(publisher, "_extract_token", token)
    monkeypatch.setattr(publisher, "_wait_for_editor_body", never_ready)

    with pytest.raises(PlatformDownError, match="刷新后正文仍未加载"):
        asyncio.run(publisher.open_editor(page, object(), object()))

    assert page.reloads == 1


def test_editor_redirected_to_login_is_not_reported_as_blank_editor(monkeypatch):
    publisher = WeixinMpPublisher()

    class Page:
        def __init__(self):
            self.reloads = 0

        async def goto(self, *_args, **_kwargs):
            return None

        async def wait_for_load_state(self, *_args, **_kwargs):
            return None

        async def reload(self, **_kwargs):
            self.reloads += 1

    async def token(_page):
        return "12345"

    async def never_ready(_page, _timeout):
        return False

    async def login_screen(_page):
        return True

    page = Page()
    monkeypatch.setattr(publisher, "_extract_token", token)
    monkeypatch.setattr(publisher, "_wait_for_editor_body", never_ready)
    monkeypatch.setattr(publisher, "_is_login_screen", login_screen)

    with pytest.raises(LoginRequiredError, match="重新扫码登录"):
        asyncio.run(publisher.open_editor(page, object(), object()))

    assert page.reloads == 0


def test_editor_partial_shell_reloads_when_cover_control_is_missing(monkeypatch):
    publisher = WeixinMpPublisher()
    cover_ready = iter([False, True])

    class Article:
        cover_local_path = "/tmp/cover.png"
        inline_images = {}

    class Page:
        def __init__(self):
            self.reloads = 0

        async def goto(self, *_args, **_kwargs):
            return None

        async def wait_for_load_state(self, *_args, **_kwargs):
            return None

        async def reload(self, **_kwargs):
            self.reloads += 1

    async def token(_page):
        return "12345"

    async def body_ready(_page, _timeout):
        return True

    async def next_cover_state(_page, _timeout):
        return next(cover_ready)

    page = Page()
    monkeypatch.setattr(publisher, "_extract_token", token)
    monkeypatch.setattr(publisher, "_wait_for_editor_body", body_ready)
    monkeypatch.setattr(publisher, "_wait_for_cover_control", next_cover_state)

    asyncio.run(publisher.open_editor(page, object(), Article()))

    assert page.reloads == 1


def test_editor_partial_shell_fails_when_cover_is_still_missing_after_reload(monkeypatch):
    publisher = WeixinMpPublisher()

    class Article:
        cover_local_path = "/tmp/cover.png"
        inline_images = {}

    class Page:
        def __init__(self):
            self.reloads = 0

        async def goto(self, *_args, **_kwargs):
            return None

        async def wait_for_load_state(self, *_args, **_kwargs):
            return None

        async def reload(self, **_kwargs):
            self.reloads += 1

    async def token(_page):
        return "12345"

    async def body_ready(_page, _timeout):
        return True

    async def cover_missing(_page, _timeout):
        return False

    page = Page()
    monkeypatch.setattr(publisher, "_extract_token", token)
    monkeypatch.setattr(publisher, "_wait_for_editor_body", body_ready)
    monkeypatch.setattr(publisher, "_wait_for_cover_control", cover_missing)

    with pytest.raises(PlatformDownError, match="刷新后封面控件仍未加载"):
        asyncio.run(publisher.open_editor(page, object(), Article()))

    assert page.reloads == 1


def test_dry_run_fails_closed_when_cover_was_not_actually_set(monkeypatch):
    publisher = WeixinMpPublisher()

    class Article:
        title = "title"
        content = "body"
        cover_local_path = "/tmp/cover.png"
        inline_images = {}

    class Opts:
        dry_run = True
        declare_ai_generated = False

    async def noop(*_args, **_kwargs):
        return None

    async def cover_missing(_page):
        return False

    async def action_exists(*_args, **_kwargs):
        return True

    monkeypatch.setattr(publisher, "_fill_title", noop)
    monkeypatch.setattr(publisher, "_fill_body", noop)
    monkeypatch.setattr(publisher, "_upload_cover", noop)
    monkeypatch.setattr(publisher, "maybe_declare_ai", noop)
    monkeypatch.setattr(publisher, "_reassert_title", noop)
    monkeypatch.setattr(publisher, "_cover_is_set", cover_missing)
    monkeypatch.setattr(publisher, "_has_action_button", action_exists)

    with pytest.raises(ContentRejectedError, match="dry-run 封面未设置成功"):
        asyncio.run(
            publisher.do_publish(object(), object(), Article(), Opts(), None)
        )


def test_fill_body_configures_direct_write_without_draft_or_readback(monkeypatch):
    publisher = WeixinMpPublisher()
    captured: dict[str, object] = {}
    events: list[str] = []
    write_roots: list[object] = []
    initial_root = object()

    class Page:
        async def reload(self, **kwargs):
            assert kwargs == {"wait_until": "domcontentloaded", "timeout": 30000}
            events.append("reload")

    class Article:
        content = "正文内容"
        inline_images = {}

    async def body_ready(_page, _timeout):
        events.append(f"locate:{_timeout}")
        publisher._body_editor = _detected(initial_root)
        return True

    async def rewrite(_page, html, _images, _on_step):
        return html

    async def execute(**kwargs):
        captured.update(kwargs)
        assert await kwargs["strategies"][0].write("<p>before</p>") is True
        assert "save_draft" not in kwargs and "reload_draft" not in kwargs
        structure = bk.summarize_html_structure("<p>正文内容</p>")
        return bk.BodyWriteResult(
            strategy="clipboard_html",
            capability="rich",
            expected_structure=structure,
            actual_structure=bk.StructureSummary(),
            text_coverage=0.0,
            format_preserved=False,
            dispatched=True,
            reason="write_dispatched",
        )

    async def save_draft(_page):
        events.append("save")
        return object()

    async def paste(root, selector, _html):
        assert selector == '[data-geo-weixin-body="1"]'
        write_roots.append(root)
        return True

    monkeypatch.setattr(publisher, "_wait_for_editor_body", body_ready)
    monkeypatch.setattr(publisher, "_upload_and_rewrite_images", rewrite)
    monkeypatch.setattr("app.publishers.weixin_mp.bk.synthetic_paste_html", paste)
    monkeypatch.setattr(
        "app.publishers.weixin_mp.bk.execute_body_write_repair", execute
    )

    asyncio.run(publisher._fill_body(Page(), Article(), None))

    strategies = captured["strategies"]
    assert [path.strategy for path in strategies] == [
        "clipboard_html",
        "insert_html",
        "dom_input_html",
    ]
    assert captured["authoritative_source"] == "正文内容"
    assert captured["capability"] == "rich"
    assert publisher._body_write_result.dispatched is True
    assert events == ["locate:12.0"]
    assert write_roots == [initial_root]


def test_inline_image_is_uploaded_once_when_first_clear_fails(monkeypatch, tmp_path):
    publisher = WeixinMpPublisher()
    image = tmp_path / "body.png"
    image.write_bytes(b"png")

    class Article:
        content = "正文 ![图](body.png)"
        inline_images = {"body.png": str(image)}

    async def ready(_page, _timeout):
        return True

    async def clear(_page):
        clear.calls += 1
        if clear.calls == 1:
            raise PlatformDownError("clear")

    clear.calls = 0
    monkeypatch.setattr(publisher, "_wait_for_editor_body", ready)
    monkeypatch.setattr(publisher, "_clear_body", clear)
    monkeypatch.setattr(publisher, "_body_target", lambda page: (page, "body"))
    publisher._upload_inline = AsyncMock(
        return_value="https://mmbiz.qpic.cn/body.png"
    )
    paste = AsyncMock(return_value=True)
    monkeypatch.setattr(weixin_mod.bk, "synthetic_paste_html", paste)
    monkeypatch.setattr(weixin_mod.bk, "eval_script", AsyncMock(return_value=True))
    monkeypatch.setattr(weixin_mod.asyncio, "sleep", AsyncMock())

    asyncio.run(publisher._fill_body(object(), Article(), None))

    publisher._upload_inline.assert_awaited_once()
    assert clear.calls == 2
    paste.assert_not_awaited()
    assert publisher._body_write_result.strategy == "insert_html"


def test_inline_images_preflight_all_mappings_before_upload(tmp_path):
    publisher = WeixinMpPublisher()
    image = tmp_path / "first.png"
    image.write_bytes(b"png")
    publisher._upload_inline = AsyncMock()
    html = '<p><img src="first.png"><img src="missing.png"></p>'

    with pytest.raises(PlatformDownError, match="缺少可上传的本地文件"):
        asyncio.run(publisher._upload_and_rewrite_images(
            object(), html, {"first.png": str(image)}, None
        ))

    publisher._upload_inline.assert_not_awaited()


def test_inline_image_unknown_paste_stops_without_retry(monkeypatch, tmp_path):
    publisher = WeixinMpPublisher()
    image = tmp_path / "body.png"
    image.write_bytes(b"png")

    class Root:
        async def evaluate(self, *_args):
            self.calls += 1
            raise RuntimeError("context destroyed")

        calls = 0

    root = Root()
    monkeypatch.setattr(publisher, "_body_target", lambda _page: (root, "body"))
    monkeypatch.setattr(weixin_mod.bk, "eval_script", AsyncMock(return_value=True))
    with pytest.raises(UnknownError, match="结果不明"):
        asyncio.run(publisher._upload_and_rewrite_images(
            object(), '<img src="body.png"><img src="body.png">',
            {"body.png": str(image)}, None,
        ))
    assert root.calls == 1














def test_fill_body_fails_before_submit_when_structure_never_matches(monkeypatch):
    publisher = WeixinMpPublisher()

    class Article:
        content = "## 标题\n\n正文 **重点**\n\n- 一\n- 二"
        inline_images = {}

    async def body_ready(_page, _timeout):
        return True

    async def rewrite(_page, html, _images, _on_step):
        return html

    async def exhausted(**_kwargs):
        return bk.BodyWriteResult(
            strategy="dom_input_html",
            capability="rich",
            format_preserved=False,
            draft_reloaded=False,
            reason="format_repair_exhausted",
        )

    monkeypatch.setattr(publisher, "_wait_for_editor_body", body_ready)
    monkeypatch.setattr(publisher, "_upload_and_rewrite_images", rewrite)
    monkeypatch.setattr(
        "app.publishers.weixin_mp.bk.execute_body_write_repair", exhausted
    )

    with pytest.raises(
        FormatRepairExhaustedError, match="三条安全正文写入路径均失败"
    ):
        asyncio.run(publisher._fill_body(object(), Article(), None))






def test_dry_run_stops_after_declaration_and_publish_gate(monkeypatch):
    publisher = WeixinMpPublisher()
    events: list[str] = []

    class Article:
        title = "标题"
        content = "正文"
        inline_images = {}
        cover_local_path = ""

    class Opts:
        dry_run = True

    async def fill_title(*_args):
        events.append("title")

    async def fill_body(*_args):
        events.append("body")

    async def declare(*_args):
        events.append("declaration")

    async def reassert(*_args):
        events.append("reassert")

    async def verify(*_args):
        raise AssertionError("正文回读不应执行")

    async def action_button(*_args):
        events.append("publish-gate")
        return True

    monkeypatch.setattr(publisher, "_fill_title", fill_title)
    monkeypatch.setattr(publisher, "_fill_body", fill_body)
    monkeypatch.setattr(publisher, "maybe_declare_ai", declare)
    monkeypatch.setattr(publisher, "_reassert_title", reassert)
    monkeypatch.setattr(publisher, "_has_action_button", action_button)

    result = asyncio.run(
        publisher.do_publish(object(), object(), Article(), Opts(), None)
    )

    assert result.platform_post_id == "dry-run"
    assert events == [
        "title",
        "body",
        "declaration",
        "reassert",
        "publish-gate",
    ]


def test_dry_run_never_enters_real_publish(monkeypatch):
    publisher = WeixinMpPublisher()

    class Article:
        title = "标题"
        content = "正文"
        inline_images = {}
        cover_local_path = ""

    class Opts:
        dry_run = True

    async def noop(*_args, **_kwargs):
        return None

    async def action_button(*_args, **_kwargs):
        return True

    async def forbidden_submit(*_args, **_kwargs):
        raise AssertionError("dry-run must not enter the final-submit helper")

    monkeypatch.setattr(publisher, "_fill_title", noop)
    monkeypatch.setattr(publisher, "_fill_body", noop)
    monkeypatch.setattr(publisher, "maybe_declare_ai", noop)
    monkeypatch.setattr(publisher, "_reassert_title", noop)
    monkeypatch.setattr(publisher, "_has_action_button", action_button)
    monkeypatch.setattr(publisher, "_real_publish", forbidden_submit)

    result = asyncio.run(
        publisher.do_publish(object(), object(), Article(), Opts(), None)
    )

    assert result.platform_post_id == "dry-run"


def test_real_publish_checkpoints_after_button_resolution_without_body_readback(monkeypatch):
    publisher = WeixinMpPublisher()
    events: list[str] = []

    class Page:
        url = "https://mp.weixin.qq.com/"

        def on(self, event, _callback):
            assert event in ("request", "response")
            events.append(f"listen-{event}")

        def remove_listener(self, event, _callback):
            assert event in ("request", "response")

    async def no_sleep(_seconds):
        return None

    async def eval_script(_page, _selector, *, default=None, _arg=None, _func=None):
        if _func == weixin_mod._MARK_PUBLISH_BTN_JS:
            events.append("button-resolved")
            return "ready"
        if _func == weixin_mod._MARK_DIALOG_PUBLISH_JS:
            return True
        return default

    async def dismiss(_page):
        events.append("overlays-dismissed")

    async def token(_page):
        return "123"

    async def verify(_page):
        raise AssertionError("正文回读不应执行")

    async def initial(_page, _on_step, arm):
        arm()
        events.append("checkpoint-and-first-click")

    async def no_declaration(*_args, **_kwargs):
        return False

    async def mass_off(_page):
        return True

    async def dialog(_page, _on_step, _publish_started):
        events.append("dialog-continuation")
        _page.url = "https://mp.weixin.qq.com/s/post"

    async def secondary(*_args, **_kwargs):
        return "none"

    async def receipt(*_args, **_kwargs):
        return None

    async def published(*_args, **_kwargs):
        return "https://mp.weixin.qq.com/s/post", "post"

    monkeypatch.setattr(weixin_mod.asyncio, "sleep", no_sleep)
    monkeypatch.setattr(weixin_mod.bk, "eval_script", eval_script)
    monkeypatch.setattr(publisher, "_dismiss_leftover_overlays", dismiss)
    monkeypatch.setattr(publisher, "_extract_token", token)
    monkeypatch.setattr(publisher, "_click_initial_publish", initial)
    monkeypatch.setattr(publisher, "_real_click_text", no_declaration)
    monkeypatch.setattr(publisher, "_ensure_mass_send_off", mass_off)
    monkeypatch.setattr(publisher, "_click_dialog_publish", dialog)
    monkeypatch.setattr(publisher, "_click_secondary_publish_confirmation", secondary)
    monkeypatch.setattr(publisher, "_wait_for_publish_receipt", receipt)
    monkeypatch.setattr(publisher, "_verify_published_entry", published)

    result = asyncio.run(publisher._real_publish(Page(), object(), "标题"))

    assert result.platform_post_id == "post"
    assert events[:5] == [
        "overlays-dismissed",
        "button-resolved",
        "listen-request",
        "listen-response",
        "checkpoint-and-first-click",
    ]


def test_final_submit_checkpoint_is_persisted_before_first_publish_click():
    publisher = WeixinMpPublisher()
    events: list[object] = []

    class ClickTarget:
        async def click(self, **_kwargs):
            events.append("click")

    class Locator:
        first = ClickTarget()

    class Page:
        def locator(self, selector):
            assert selector == '[data-geo-pub="1"]'
            return Locator()

    async def on_step(step, detail):
        events.append((step, detail))

    asyncio.run(publisher._click_initial_publish(Page(), on_step))

    assert events == [
        ("提交微信公众号最终发表", SUBMIT_STATE_FINAL_STARTED),
        "click",
    ]


def test_first_publish_success_cannot_be_clicked_twice():
    publisher = WeixinMpPublisher()
    clicks = 0

    class ClickTarget:
        async def click(self, **_kwargs):
            nonlocal clicks
            clicks += 1

    class Locator:
        first = ClickTarget()

    class Page:
        def locator(self, selector):
            assert selector == '[data-geo-pub="1"]'
            return Locator()

    async def on_step(_step, _detail):
        return None

    asyncio.run(publisher._click_initial_publish(Page(), on_step))
    with pytest.raises(UnknownError, match="已尝试"):
        asyncio.run(publisher._click_initial_publish(Page(), on_step))

    assert clicks == 1


def test_first_publish_without_checkpoint_callback_never_clicks():
    publisher = WeixinMpPublisher()

    class Page:
        def locator(self, _selector):
            raise AssertionError("缺少持久化回调时不得定位或点击最终发表按钮")

    with pytest.raises(PlatformDownError, match="缺少最终提交检查点回调"):
        asyncio.run(publisher._click_initial_publish(Page(), None))


def test_first_publish_checkpoint_failure_never_clicks():
    publisher = WeixinMpPublisher()

    class Page:
        def locator(self, _selector):
            raise AssertionError("检查点落库失败时不得定位或点击最终发表按钮")

    async def failing_on_step(_step, _detail):
        raise RuntimeError("database unavailable")

    with pytest.raises(PlatformDownError, match="检查点未能持久化"):
        asyncio.run(publisher._click_initial_publish(Page(), failing_on_step))


def test_first_publish_click_exception_is_unknown_and_never_retried():
    publisher = WeixinMpPublisher()
    clicks = 0

    class ClickTarget:
        async def click(self, **_kwargs):
            nonlocal clicks
            clicks += 1
            raise TimeoutError("browser did not acknowledge click")

    class Locator:
        first = ClickTarget()

    class Page:
        def locator(self, selector):
            assert selector == '[data-geo-pub="1"]'
            return Locator()

    async def on_step(_step, _detail):
        return None

    with pytest.raises(UnknownError, match="点击结果不明"):
        asyncio.run(publisher._click_initial_publish(Page(), on_step))

    assert clicks == 1


def test_dialog_publish_is_continuation_and_clicks_once():
    publisher = WeixinMpPublisher()
    events: list[object] = []

    class ClickTarget:
        async def click(self, **_kwargs):
            events.append("click")

    class Locator:
        first = ClickTarget()

    class Page:
        def locator(self, selector):
            assert selector == '[data-geo-dlgpub="1"]'
            return Locator()

    async def on_step(step, detail):
        events.append((step, detail))

    asyncio.run(publisher._click_dialog_publish(Page(), on_step))

    assert events == [
        ("确认微信公众号发表", "final_submit_continuation"),
        "click",
    ]


def test_dialog_continuation_failure_is_unknown_and_never_clicks():
    publisher = WeixinMpPublisher()

    class Page:
        def locator(self, _selector):
            raise AssertionError("continuation 失败时不得点击确认按钮")

    async def failing_on_step(_step, _detail):
        raise RuntimeError("database unavailable")

    with pytest.raises(UnknownError, match="continuation 未能持久化"):
        asyncio.run(publisher._click_dialog_publish(Page(), failing_on_step))


def test_dialog_click_timeout_is_unknown_and_cannot_click_twice():
    publisher = WeixinMpPublisher()
    clicks = 0

    class ClickTarget:
        async def click(self, **_kwargs):
            nonlocal clicks
            clicks += 1
            raise TimeoutError("browser did not acknowledge click")

    class Locator:
        first = ClickTarget()

    class Page:
        def locator(self, selector):
            assert selector == '[data-geo-dlgpub="1"]'
            return Locator()

    async def on_step(_step, _detail):
        return None

    with pytest.raises(UnknownError, match="点击结果不明"):
        asyncio.run(publisher._click_dialog_publish(Page(), on_step))
    with pytest.raises(UnknownError, match="已尝试"):
        asyncio.run(publisher._click_dialog_publish(Page(), on_step))

    assert clicks == 1


def test_usage_declaration_persists_continuation_before_single_click(monkeypatch):
    publisher = WeixinMpPublisher()
    events: list[object] = []

    async def ready(*_args, **_kwargs):
        return "ready"

    class ClickTarget:
        async def click(self, **_kwargs):
            events.append("click")

    class Locator:
        first = ClickTarget()

    class Page:
        def locator(self, selector):
            assert selector == '[data-geo-usage-declaration="1"]'
            return Locator()

    async def on_step(step, detail):
        # attempted 必须在任何持久化/点击尝试之前置位。
        assert publisher._usage_declaration_attempted is True
        events.append((step, detail))

    monkeypatch.setattr(weixin_mod.bk, "eval_script", ready)

    got = asyncio.run(publisher._click_usage_declaration(Page(), on_step))

    assert got == "clicked"
    assert events == [
        ("同意微信公众号使用声明", "final_submit_continuation"),
        "click",
    ]


def test_usage_declaration_checkpoint_failure_never_clicks_and_cannot_retry(monkeypatch):
    publisher = WeixinMpPublisher()
    calls = 0

    async def ready(*_args, **_kwargs):
        return "ready"

    class Page:
        def locator(self, _selector):
            raise AssertionError("continuation 持久化失败时不得点声明按钮")

    async def failing_on_step(_step, _detail):
        nonlocal calls
        calls += 1
        raise RuntimeError("database unavailable")

    monkeypatch.setattr(weixin_mod.bk, "eval_script", ready)

    with pytest.raises(UnknownError, match="声明》 continuation 未能持久化"):
        asyncio.run(publisher._click_usage_declaration(Page(), failing_on_step))
    with pytest.raises(UnknownError, match="已尝试"):
        asyncio.run(publisher._click_usage_declaration(Page(), failing_on_step))

    assert calls == 1


def test_usage_declaration_click_timeout_is_unknown_and_never_retried(monkeypatch):
    publisher = WeixinMpPublisher()
    clicks = 0

    async def ready(*_args, **_kwargs):
        return "ready"

    class ClickTarget:
        async def click(self, **_kwargs):
            nonlocal clicks
            clicks += 1
            raise TimeoutError("browser did not acknowledge click")

    class Locator:
        first = ClickTarget()

    class Page:
        def locator(self, selector):
            assert selector == '[data-geo-usage-declaration="1"]'
            return Locator()

    async def on_step(_step, _detail):
        return None

    monkeypatch.setattr(weixin_mod.bk, "eval_script", ready)

    with pytest.raises(UnknownError, match="点击结果不明"):
        asyncio.run(publisher._click_usage_declaration(Page(), on_step))
    with pytest.raises(UnknownError, match="已尝试"):
        asyncio.run(publisher._click_usage_declaration(Page(), on_step))

    assert clicks == 1


def test_usage_declaration_ambiguous_dialog_never_persists_or_clicks(monkeypatch):
    publisher = WeixinMpPublisher()

    async def blocked(*_args, **_kwargs):
        return "blocked"

    class Page:
        def locator(self, _selector):
            raise AssertionError("弹窗不唯一时不得点击")

    async def on_step(_step, _detail):
        raise AssertionError("弹窗不唯一时不得写 continuation")

    monkeypatch.setattr(weixin_mod.bk, "eval_script", blocked)

    with pytest.raises(UnknownError, match="定位不唯一"):
        asyncio.run(publisher._click_usage_declaration(Page(), on_step))


def test_usage_declaration_locator_is_scoped_to_explicit_unique_dialog():
    script = weixin_mod._MARK_USAGE_DECLARATION_JS

    assert ".weui-desktop-dialog" in script
    assert "[role=\"dialog\"]" in script
    assert "使用声明|同意本声明|请阅读并同意" in script
    assert "declarationDialogs.length !== 1" in script
    assert "actions.length !== 1" in script
    assert "cancels.length !== 1" in script


def test_mass_send_switch_missing_fails_closed(monkeypatch):
    publisher = WeixinMpPublisher()

    async def missing(*_args, **_kwargs):
        return "none"

    class Page:
        def locator(self, _selector):
            raise AssertionError("找不到群发通知开关时不得点击任何开关")

    monkeypatch.setattr("app.publishers.weixin_mp.bk.eval_script", missing)

    assert asyncio.run(publisher._ensure_mass_send_off(Page())) is False


def test_publish_request_filter_excludes_draft_autosave():
    assert not _looks_like_publish_submit(
        "https://mp.weixin.qq.com/cgi-bin/operate_appmsg?t=ajax-response&sub=edit",
        "action=save&isnew=1",
    )
    assert not _looks_like_publish_submit(
        "https://mp.weixin.qq.com/cgi-bin/appmsgpublish?action=save",
        "type=draft",
    )
    assert not _looks_like_publish_submit(
        "https://mp.weixin.qq.com/cgi-bin/getpublishmsg?action=get",
        "",
    )
    assert _looks_like_publish_submit(
        "https://mp.weixin.qq.com/cgi-bin/operate_appmsg?t=ajax-response&sub=publish",
        "action=publish",
    )
    assert _looks_like_publish_submit(
        "https://mp.weixin.qq.com/cgi-bin/appmsgpublish?action=publish",
    )


@pytest.mark.parametrize(
    ("url", "want"),
    [
        ("https://mp.weixin.qq.com/s/opaque-slug", "opaque-slug"),
        ("https://mp.weixin.qq.com/s?__biz=x&mid=123&idx=1&sn=abc", "abc"),
        ("https://example.com/s/not-wechat", ""),
        ("https://mp.weixin.qq.com/cgi-bin/appmsgpublish?action=list", ""),
    ],
)
def test_published_post_id_only_accepts_wechat_permanent_links(url, want):
    assert _published_post_id(url) == want


def test_secondary_confirmation_missing_button_is_unknown(monkeypatch):
    publisher = WeixinMpPublisher()

    async def blocked(*_args, **_kwargs):
        return "blocked"

    class Page:
        def locator(self, _selector):
            raise AssertionError("未找到确认按钮时不得发起点击")

    monkeypatch.setattr("app.publishers.weixin_mp.bk.eval_script", blocked)

    with pytest.raises(UnknownError, match="未找到可点击"):
        asyncio.run(
            publisher._click_secondary_publish_confirmation(Page(), None, timeout=0)
        )


def test_secondary_confirmation_click_is_scoped_to_dialog(monkeypatch):
    publisher = WeixinMpPublisher()
    events: list[object] = []

    async def ready(*_args, **_kwargs):
        return "ready"

    class ClickTarget:
        async def click(self, **_kwargs):
            events.append("clicked")

    class Locator:
        first = ClickTarget()

    class Page:
        def locator(self, selector):
            assert selector == '[data-geo-secondary-publish="1"]'
            return Locator()

    monkeypatch.setattr("app.publishers.weixin_mp.bk.eval_script", ready)

    async def on_step(step, detail):
        events.append((step, detail))

    got = asyncio.run(
        publisher._click_secondary_publish_confirmation(Page(), on_step, timeout=0)
    )
    assert got == "clicked"
    assert events == [
        ("确认微信公众号二次发表", "final_submit_continuation"),
        "clicked",
    ]


def test_secondary_confirmation_checkpoint_failure_never_clicks(monkeypatch):
    publisher = WeixinMpPublisher()

    async def ready(*_args, **_kwargs):
        return "ready"

    class Page:
        def locator(self, _selector):
            raise AssertionError("continuation 持久化失败时不得点击二次确认")

    async def failing_on_step(_step, _detail):
        raise RuntimeError("database unavailable")

    monkeypatch.setattr("app.publishers.weixin_mp.bk.eval_script", ready)

    with pytest.raises(UnknownError, match="二次确认 continuation 未能持久化"):
        asyncio.run(
            publisher._click_secondary_publish_confirmation(
                Page(), failing_on_step, timeout=0
            )
        )


def test_secondary_confirmation_click_timeout_is_unknown_and_cannot_retry(monkeypatch):
    publisher = WeixinMpPublisher()
    clicks = 0

    async def ready(*_args, **_kwargs):
        return "ready"

    class ClickTarget:
        async def click(self, **_kwargs):
            nonlocal clicks
            clicks += 1
            raise TimeoutError("browser did not acknowledge click")

    class Locator:
        first = ClickTarget()

    class Page:
        def locator(self, selector):
            assert selector == '[data-geo-secondary-publish="1"]'
            return Locator()

    async def on_step(_step, _detail):
        return None

    monkeypatch.setattr(weixin_mod.bk, "eval_script", ready)

    with pytest.raises(UnknownError, match="点击失败"):
        asyncio.run(
            publisher._click_secondary_publish_confirmation(Page(), on_step, timeout=0)
        )
    with pytest.raises(UnknownError, match="已尝试"):
        asyncio.run(
            publisher._click_secondary_publish_confirmation(Page(), on_step, timeout=0)
        )

    assert clicks == 1


def test_navigation_text_cannot_be_publish_success(monkeypatch):
    publisher = WeixinMpPublisher()

    async def no_gate(_page, _selector, **kwargs):
        script = kwargs.get("_func", "")
        assert "发表成功|群发成功|已发表|提交成功" not in script
        return False

    monkeypatch.setattr("app.publishers.weixin_mp.bk.eval_script", no_gate)

    with pytest.raises(UnknownError, match="未取得本次发表接口回执"):
        asyncio.run(
            publisher._wait_for_publish_receipt(
                object(), {"ret": None, "err": ""}, timeout=0
            )
        )


def test_publish_receipt_rejection_is_not_success():
    publisher = WeixinMpPublisher()

    with pytest.raises(ContentRejectedError, match="base_resp.ret=200013"):
        asyncio.run(
            publisher._wait_for_publish_receipt(
                object(), {"ret": 200013, "err": "rejected"}, timeout=0
            )
        )


def test_publish_receipt_zero_is_accepted_without_page_text_probe(monkeypatch):
    publisher = WeixinMpPublisher()

    async def unexpected_probe(*_args, **_kwargs):
        raise AssertionError("ret=0 后不应再用页面文案判定成功")

    monkeypatch.setattr("app.publishers.weixin_mp.bk.eval_script", unexpected_probe)

    asyncio.run(
        publisher._wait_for_publish_receipt(
            object(), {"ret": 0, "err": ""}, timeout=0
        )
    )


def test_published_entry_history_lookup_is_always_rejected(monkeypatch):
    publisher = WeixinMpPublisher()
    seen: list[tuple[str, str]] = []

    async def exact_link(_page, title, token):
        seen.append((title, token))
        return "https://mp.weixin.qq.com/s/current-article"

    monkeypatch.setattr(publisher, "_extract_published_link", exact_link)

    with pytest.raises(UnknownError, match="禁止通过微信公众号已发表列表"):
        asyncio.run(
            publisher._verify_published_entry(
                object(), " 当前文章 ", "token-1", timeout=0
            )
        )
    assert seen == []


def test_published_entry_missing_link_is_unknown(monkeypatch):
    publisher = WeixinMpPublisher()

    async def missing(_page, _title, _token):
        return ""

    monkeypatch.setattr(publisher, "_extract_published_link", missing)

    with pytest.raises(UnknownError, match="禁止通过微信公众号已发表列表"):
        asyncio.run(
            publisher._verify_published_entry(object(), "当前文章", "token-1", timeout=0)
        )


class _PublishRequest:
    method = "POST"
    url = "https://mp.weixin.qq.com/cgi-bin/operate_appmsg?sub=publish"
    post_data = "action=publish"


class _PublishResponse:
    def __init__(self, request, body: str):
        self.request = request
        self.url = request.url
        self.body = body

    async def text(self):
        return self.body


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("response_body", "click_raises"),
    [('{"base_resp":{"ret":0}}', False), ('{"base_resp":{"ret":0}}', True), (None, False)],
)
async def test_initial_publish_request_stops_all_later_confirmation_clicks(
    monkeypatch, response_body, click_raises
):
    publisher = WeixinMpPublisher()
    page_events: list[str] = []
    checkpoint = AsyncMock()

    class Page:
        url = "https://mp.weixin.qq.com/cgi-bin/appmsg?action=edit"

        def __init__(self):
            self.listeners = {}

        def on(self, event, callback):
            self.listeners[event] = callback

        def remove_listener(self, event, callback):
            if self.listeners.get(event) is callback:
                del self.listeners[event]

        def locator(self, selector):
            assert selector == '[data-geo-pub="1"]'
            return self

        @property
        def first(self):
            return self

        async def click(self, **_kwargs):
            page_events.append("initial-click")
            request = _PublishRequest()
            self.listeners["request"](request)
            if response_body is not None:
                self.listeners["response"](_PublishResponse(request, response_body))
                await asyncio.sleep(0)
            if click_raises:
                raise TimeoutError("click acknowledgement lost")

    async def eval_script(_page, _selector, *, default=None, _arg=None, _func=None):
        if _func == weixin_mod._MARK_PUBLISH_BTN_JS:
            return "ready"
        return default

    async def unexpected(*_args, **_kwargs):
        raise AssertionError("publish request already sent; no later UI click is allowed")

    original_wait = publisher._wait_for_publish_receipt

    async def bounded_wait(page, captured):
        assert captured["request_seen"] is True
        return await original_wait(page, captured, timeout=0)

    monkeypatch.setattr(weixin_mod.bk, "eval_script", eval_script)
    monkeypatch.setattr(publisher, "_dismiss_leftover_overlays", AsyncMock())
    monkeypatch.setattr(publisher, "_extract_token", AsyncMock(return_value="123"))
    monkeypatch.setattr(publisher, "_click_usage_declaration", unexpected)
    monkeypatch.setattr(publisher, "_ensure_mass_send_off", unexpected)
    monkeypatch.setattr(publisher, "_click_dialog_publish", unexpected)
    monkeypatch.setattr(publisher, "_click_secondary_publish_confirmation", unexpected)
    monkeypatch.setattr(publisher, "_wait_for_publish_receipt", bounded_wait)

    page = Page()
    if response_body is None:
        with pytest.raises(UnknownError, match="未取得本次发表接口回执"):
            await publisher._real_publish(page, checkpoint, "标题")
    else:
        result = await publisher._real_publish(page, checkpoint, "标题")
        assert result.submission_receipt == "publish_api_accepted"
    assert page_events == ["initial-click"]
    checkpoint.assert_awaited_once_with("提交微信公众号最终发表", SUBMIT_STATE_FINAL_STARTED)
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_draft_request_does_not_stop_dialog_publish(monkeypatch):
    publisher = WeixinMpPublisher()
    clicked: list[str] = []

    class Page:
        url = "https://mp.weixin.qq.com/cgi-bin/appmsg?action=edit"

        def __init__(self):
            self.listeners = {}

        def on(self, event, callback):
            self.listeners[event] = callback

        def remove_listener(self, event, callback):
            if self.listeners.get(event) is callback:
                del self.listeners[event]

        def locator(self, selector):
            assert selector in ('[data-geo-pub="1"]', '[data-geo-dlgpub="1"]')
            self.selector = selector
            return self

        @property
        def first(self):
            return self

        async def click(self, **_kwargs):
            if self.selector == '[data-geo-pub="1"]':
                clicked.append("initial")
                draft = _PublishRequest()
                draft.url = "https://mp.weixin.qq.com/cgi-bin/operate_appmsg?sub=edit"
                draft.post_data = "action=save"
                self.listeners["request"](draft)
                self.listeners["response"](_PublishResponse(draft, '{"base_resp":{"ret":0}}'))
            else:
                clicked.append("dialog")
                publish = _PublishRequest()
                self.listeners["request"](publish)
                self.listeners["response"](_PublishResponse(publish, '{"base_resp":{"ret":0}}'))
            await asyncio.sleep(0)

    async def eval_script(_page, _selector, *, default=None, _arg=None, _func=None):
        if _func == weixin_mod._MARK_PUBLISH_BTN_JS:
            return "ready"
        if _func == weixin_mod._MARK_DIALOG_PUBLISH_JS:
            return True
        return default

    async def no_declaration(*_args, **_kwargs):
        return "none"

    async def unexpected(*_args, **_kwargs):
        raise AssertionError("publish request was sent from dialog; no secondary click")

    async def no_sleep(_delay):
        await real_sleep(0)

    real_sleep = asyncio.sleep
    monkeypatch.setattr(weixin_mod.asyncio, "sleep", no_sleep)
    monkeypatch.setattr(weixin_mod.bk, "eval_script", eval_script)
    monkeypatch.setattr(publisher, "_dismiss_leftover_overlays", AsyncMock())
    monkeypatch.setattr(publisher, "_extract_token", AsyncMock(return_value="123"))
    monkeypatch.setattr(publisher, "_click_usage_declaration", no_declaration)
    monkeypatch.setattr(publisher, "_ensure_mass_send_off", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_click_secondary_publish_confirmation", unexpected)

    result = await publisher._real_publish(Page(), AsyncMock(), "标题")
    assert result.submission_receipt == "publish_api_accepted"
    assert clicked == ["initial", "dialog"]


@pytest.mark.asyncio
async def test_old_publish_response_cannot_override_current_rejection(monkeypatch):
    publisher = WeixinMpPublisher()
    clicked: list[str] = []

    class Page:
        url = "https://mp.weixin.qq.com/cgi-bin/appmsg?action=edit"

        def __init__(self):
            self.listeners = {}
            self.old_request = _PublishRequest()

        def on(self, event, callback):
            self.listeners[event] = callback
            if event == "response":
                # This request began before the final-submit checkpoint.
                self.listeners["request"](self.old_request)

        def remove_listener(self, event, callback):
            if self.listeners.get(event) is callback:
                del self.listeners[event]

        def locator(self, selector):
            self.selector = selector
            return self

        @property
        def first(self):
            return self

        async def click(self, **_kwargs):
            if self.selector == '[data-geo-pub="1"]':
                clicked.append("initial")
                self.listeners["response"](
                    _PublishResponse(self.old_request, '{"base_resp":{"ret":0}}')
                )
            elif self.selector == '[data-geo-dlgpub="1"]':
                clicked.append("dialog")
                current = _PublishRequest()
                self.listeners["request"](current)
                self.listeners["response"](
                    _PublishResponse(current, '{"base_resp":{"ret":200013}}')
                )
            else:
                raise AssertionError("unexpected submit control")
            await asyncio.sleep(0)

    async def eval_script(_page, _selector, *, default=None, _arg=None, _func=None):
        if _func == weixin_mod._MARK_PUBLISH_BTN_JS:
            return "ready"
        if _func == weixin_mod._MARK_DIALOG_PUBLISH_JS:
            return True
        return default

    real_sleep = asyncio.sleep

    async def no_sleep(_delay):
        await real_sleep(0)

    monkeypatch.setattr(weixin_mod.asyncio, "sleep", no_sleep)
    monkeypatch.setattr(weixin_mod.bk, "eval_script", eval_script)
    monkeypatch.setattr(publisher, "_dismiss_leftover_overlays", AsyncMock())
    monkeypatch.setattr(publisher, "_extract_token", AsyncMock(return_value="123"))
    monkeypatch.setattr(publisher, "_click_usage_declaration", AsyncMock(return_value="none"))
    monkeypatch.setattr(publisher, "_ensure_mass_send_off", AsyncMock(return_value=True))
    monkeypatch.setattr(
        publisher, "_click_secondary_publish_confirmation",
        AsyncMock(side_effect=AssertionError("current publish request already sent")),
    )

    with pytest.raises(ContentRejectedError, match="base_resp.ret=200013"):
        await publisher._real_publish(Page(), AsyncMock(), "标题")
    assert clicked == ["initial", "dialog"]


@pytest.mark.asyncio
@pytest.mark.parametrize("step", ["usage_probe", "usage_checkpoint", "dialog_checkpoint", "secondary_probe", "secondary_checkpoint"])
async def test_publish_request_during_confirmation_wait_blocks_click(monkeypatch, step):
    publisher = WeixinMpPublisher()
    started = False
    checkpoint = AsyncMock()

    class Page:
        def locator(self, _selector):
            raise AssertionError("request already sent; no confirmation may be clicked")

    async def eval_script(_page, _selector, *, default=None, _arg=None, _func=None):
        nonlocal started
        if step.endswith("probe"):
            started = True
        return "ready"

    async def on_step(*_args):
        nonlocal started
        await checkpoint(*_args)
        started = True

    monkeypatch.setattr(weixin_mod.bk, "eval_script", eval_script)
    if step.startswith("usage"):
        assert await publisher._click_usage_declaration(
            Page(), on_step, lambda: started
        ) == "submitted"
    elif step.startswith("dialog"):
        assert await publisher._click_dialog_publish(
            Page(), on_step, lambda: started
        ) is False
    else:
        assert await publisher._click_secondary_publish_confirmation(
            Page(), on_step, timeout=0, publish_started=lambda: started
        ) == "submitted"
    if step.endswith("probe"):
        checkpoint.assert_not_awaited()
    else:
        checkpoint.assert_awaited_once()
pytestmark = pytest.mark.usefixtures("legacy_portal_body_renderer")
