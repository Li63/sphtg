from __future__ import annotations

import asyncio
from unittest.mock import AsyncMock

import pytest

from app.errors import (
    FormatRepairExhaustedError,
    LoginRequiredError,
    PlatformDownError,
    UnknownError,
)
from app.publish_protocol import (
    SUBMIT_STATE_FINAL_CONTINUATION,
    SUBMIT_STATE_FINAL_STARTED,
)
from app.publishers import qiehao
from app.publishers.qiehao import QiehaoPublisher
from app.schemas import Article, PublishOpts


def _editor(root: object, *, priority: str = "dedicated") -> qiehao.fk.DetectedEditor:
    return qiehao.fk.DetectedEditor(
        kind="contenteditable",
        selector=qiehao._MARKED_BODY_SEL,
        priority=priority,
        frame_scope="main",
        tag_name="div",
        locator=object(),
        root=root,
    )


def _rich_article(image_path: str) -> Article:
    return Article(
        title="企鹅号富文本安全测试",
        content=(
            "## 小标题\n\n正文 **重点内容**\n\n- 第一项\n- 第二项\n\n"
            "> 引用内容\n\n```js\nconst answer = 42;\n```\n\n"
            "![配图](https://origin.example/body.png)\n\n补充正文"
        ),
        inline_images={"https://origin.example/body.png": image_path},
    )


def _prosemirror_fixture(body_html: str = "") -> str:
    """Representative ExEditor ProseMirror with HTML and file paste handlers."""
    return f"""
    <style>.ProseMirror{{width:680px;min-height:340px}}</style>
    <div class="ProseMirror ExEditor-basic" contenteditable="true"
         aria-label="文章正文编辑器">{body_html}</div>
    <script>
      const editor=document.querySelector('.ProseMirror');
      editor.addEventListener('paste',event=>{{
        event.preventDefault();
        const files=[...(event.clipboardData?.files||[])];
        if(files.length){{
          const image=document.createElement('img');
          image.src='https://inews.gtimg.com/fixture-body.png';
          editor.appendChild(image);
          return;
        }}
        const html=event.clipboardData?.getData('text/html')||'';
        if(html)editor.insertAdjacentHTML('beforeend',html);
      }});
    </script>
    """


@pytest.mark.parametrize(
    ("body", "state"),
    [
        ('{"response":{"code":0},"data":{"articleId":"12345678"}}', "success"),
        ('{"response":{"code":401,"msg":"rejected"}}', "rejected"),
        ('{"data":{}}', "unknown"),
        ("<html>gateway</html>", "unknown"),
    ],
)
def test_submit_response_state_does_not_treat_schema_drift_as_rejection(
    body: str, state: str
) -> None:
    assert qiehao._submit_response_state(body) == state


@pytest.mark.asyncio
async def test_fill_body_dispatches_without_draft_or_readback(monkeypatch):
    publisher = QiehaoPublisher()
    page = object()
    captured = {}
    monkeypatch.setattr(qiehao.fk, "resolve_body_editor", AsyncMock(return_value=_editor(page)))
    monkeypatch.setattr(qiehao.bk, "eval_script", AsyncMock(return_value=True))
    publisher._upload_and_rewrite_images = AsyncMock(side_effect=lambda _root, _selector, html, _images: html)

    async def execute(**kwargs):
        captured.update(kwargs)
        assert set(kwargs) == {"authoritative_source", "capability", "strategies"}
        assert all(not hasattr(path, "readback") for path in kwargs["strategies"])
        return qiehao.bk.BodyWriteResult(
            strategy="prosemirror_model", capability="rich", dispatched=True,
            format_preserved=False, draft_reloaded=False, reason="write_dispatched",
        )

    monkeypatch.setattr(qiehao.bk, "execute_body_write_repair", execute)
    await publisher._fill_body(page, Article(title="文章", content="## 标题\n\n**正文**"))
    assert captured["capability"] == "rich"
    assert [path.strategy for path in captured["strategies"]] == [
        "prosemirror_model", "html_only_paste", "insert_html",
    ]
    assert publisher._body_write_result.dispatched is True
    assert publisher._body_write_result.draft_reloaded is False


@pytest.mark.asyncio
async def test_successful_model_write_is_dispatched_once_without_readback(monkeypatch):
    publisher = QiehaoPublisher()
    page = object()
    calls = []
    monkeypatch.setattr(qiehao.fk, "resolve_body_editor", AsyncMock(return_value=_editor(page)))
    async def evaluate(_root, _selector, *, default=None, _arg=None, _func=None):
        if _func == qiehao._SET_BODY_MODEL_JS:
            calls.append("model")
            return True
        if _func == qiehao._CLEAR_BODY_JS:
            calls.append("clear")
            return True
        raise AssertionError("unexpected readback or fallback")
    monkeypatch.setattr(qiehao.bk, "eval_script", evaluate)
    monkeypatch.setattr(qiehao.asyncio, "sleep", AsyncMock())
    publisher._upload_and_rewrite_images = AsyncMock(side_effect=lambda _root, _selector, html, _images: html)
    await publisher._fill_body(page, Article(title="文章", content="## 标题\n\n正文"))
    assert publisher._body_write_result.strategy == "prosemirror_model"
    assert publisher._body_write_result.reason == "write_dispatched"
    assert calls == ["clear", "model"]




@pytest.mark.asyncio
async def test_fill_body_no_safe_candidate_fails_before_any_write(monkeypatch):
    publisher = QiehaoPublisher()
    execute = AsyncMock()
    upload = AsyncMock()
    monkeypatch.setattr(
        qiehao.fk, "resolve_body_editor", AsyncMock(return_value=None)
    )
    monkeypatch.setattr(qiehao.bk, "execute_body_write_repair", execute)
    publisher._upload_and_rewrite_images = upload

    with pytest.raises(PlatformDownError, match="未找到或不安全"):
        await publisher._fill_body(
            object(), Article(title="文章", content="## 标题\n\n正文")
        )

    execute.assert_not_awaited()
    upload.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize("priority", ["dedicated", "detected"])
async def test_fill_body_accepts_dedicated_then_detector_resolution(
    monkeypatch, priority: str
):
    publisher = QiehaoPublisher()
    root = object()
    resolver = AsyncMock(return_value=_editor(root, priority=priority))

    async def execute(**kwargs):
        strategy = kwargs["strategies"][0]
        await strategy.clear()
        assert await strategy.write("<p>正文</p>") is True
        assert not hasattr(strategy, "readback")
        summary = qiehao.bk.summarize_html_structure("<p>正文</p>")
        return qiehao.bk.BodyWriteResult(
            strategy="prosemirror_model",
            capability="rich",
            expected_structure=summary,
            actual_structure=summary,
            text_coverage=1.0,
            format_preserved=True,
            dispatched=True,
            draft_reloaded=True,
        )

    publisher._upload_and_rewrite_images = AsyncMock(return_value="<p>正文</p>")
    evaluate = AsyncMock(return_value=True)
    monkeypatch.setattr(qiehao.fk, "resolve_body_editor", resolver)
    monkeypatch.setattr(qiehao.bk, "eval_script", evaluate)
    monkeypatch.setattr(qiehao.bk, "execute_body_write_repair", execute)
    monkeypatch.setattr(qiehao.asyncio, "sleep", AsyncMock())

    await publisher._fill_body(object(), Article(title="文章", content="正文"))

    assert resolver.await_args.args[1] == qiehao._BODY_SELECTORS
    assert resolver.await_args.kwargs["marker"] == "data-geo-qiehao-body"
    assert all(call.args[0] is root for call in evaluate.await_args_list)
    assert publisher._body_editor_root is root


@pytest.mark.asyncio
async def test_inline_image_upload_uses_resolved_root_and_marker(
    monkeypatch, tmp_path
):
    publisher = QiehaoPublisher()
    image = tmp_path / "inline.png"
    image.write_bytes(b"png")

    class Root:
        evaluate = AsyncMock(return_value=True)

    root = Root()
    evaluate = AsyncMock(
        side_effect=[True, "https://inews.gtimg.com/uploaded.png"]
    )
    monkeypatch.setattr(qiehao.bk, "eval_script", evaluate)

    url = await publisher._upload_inline(
        root, qiehao._MARKED_BODY_SEL, str(image)
    )

    assert url == "https://inews.gtimg.com/uploaded.png"
    assert evaluate.await_args_list[0].args[0] is root
    assert evaluate.await_args_list[0].kwargs["_arg"] == qiehao._MARKED_BODY_SEL
    assert evaluate.await_args_list[1].args[0] is root
    assert evaluate.await_args_list[1].kwargs["_arg"] == qiehao._MARKED_BODY_SEL
    root.evaluate.assert_awaited_once()
    assert root.evaluate.await_args.args[1][0] == qiehao._MARKED_BODY_SEL


@pytest.mark.asyncio
async def test_inline_image_is_uploaded_once_when_first_clear_fails(monkeypatch, tmp_path):
    publisher = QiehaoPublisher()
    image = tmp_path / "body.png"
    image.write_bytes(b"png")
    page = object()
    monkeypatch.setattr(qiehao.fk, "resolve_body_editor", AsyncMock(return_value=_editor(page)))
    monkeypatch.setattr(qiehao.asyncio, "sleep", AsyncMock())
    publisher._upload_inline = AsyncMock(return_value="https://inews.gtimg.com/body.png")
    publisher._clear_body = AsyncMock(side_effect=[PlatformDownError("clear"), None])
    paste = AsyncMock(return_value=True)
    monkeypatch.setattr(qiehao.bk, "synthetic_paste_html", paste)

    await publisher._fill_body(page, _rich_article(str(image)))

    publisher._upload_inline.assert_awaited_once()
    assert publisher._clear_body.await_count == 2
    paste.assert_awaited_once()
    assert publisher._body_write_result.strategy == "html_only_paste"


@pytest.mark.asyncio
async def test_inline_images_preflight_all_mappings_before_upload(tmp_path):
    publisher = QiehaoPublisher()
    image = tmp_path / "first.png"
    image.write_bytes(b"png")
    publisher._upload_inline = AsyncMock(return_value="https://inews.gtimg.com/first.png")
    html = '<p><img src="first.png"><img src="missing.png"></p>'

    with pytest.raises(PlatformDownError, match="缺少可上传的本地文件"):
        await publisher._upload_and_rewrite_images(
            object(), "body", html, {"first.png": str(image)}
        )

    publisher._upload_inline.assert_not_awaited()


@pytest.mark.asyncio
async def test_inline_image_unknown_paste_stops_without_retry(monkeypatch, tmp_path):
    publisher = QiehaoPublisher()
    image = tmp_path / "body.png"
    image.write_bytes(b"png")

    class Root:
        evaluate = AsyncMock(side_effect=RuntimeError("context destroyed"))

    root = Root()
    monkeypatch.setattr(qiehao.bk, "eval_script", AsyncMock(return_value=True))
    with pytest.raises(UnknownError, match="结果不明"):
        await publisher._upload_and_rewrite_images(
            root, "body", '<img src="body.png"><img src="body.png">',
            {"body.png": str(image)},
        )
    root.evaluate.assert_awaited_once()


@pytest.mark.asyncio
async def test_fill_body_repair_exhaustion_has_complete_summary(monkeypatch):
    publisher = QiehaoPublisher()
    expected = qiehao.bk.StructureSummary(
        text_length=120, heading=1, bold=1, list_item=2, blockquote=1, table=1
    )
    actual = qiehao.bk.StructureSummary(text_length=70)

    async def exhausted(**_kwargs):
        return qiehao.bk.BodyWriteResult(
            strategy="insert_html",
            capability="rich",
            expected_structure=expected,
            actual_structure=actual,
            text_coverage=7 / 12,
            format_preserved=False,
            dispatched=False,
            draft_reloaded=False,
            reason="write_failed",
        )

    page = object()
    monkeypatch.setattr(
        qiehao.fk, "resolve_body_editor", AsyncMock(return_value=_editor(page))
    )
    monkeypatch.setattr(qiehao.bk, "eval_script", AsyncMock(return_value=True))
    monkeypatch.setattr(qiehao.bk, "execute_body_write_repair", exhausted)

    with pytest.raises(FormatRepairExhaustedError) as caught:
        await publisher._fill_body(
            page, Article(title="文章", content="## 标题\n\n**正文**")
        )

    validation = caught.value.format_validation
    assert validation["strategy"] == "insert_html"
    assert validation["expected_structure"] == expected
    assert validation["actual_structure"] == actual
    assert validation["text_coverage"] == pytest.approx(7 / 12)
    assert validation["draft_reloaded"] is False
    assert "正文" not in caught.value.detail












@pytest.mark.asyncio
async def test_dry_run_rechecks_body_after_publish_button_is_ready(monkeypatch):
    publisher = QiehaoPublisher()
    events: list[str] = []

    async def fill_title(*_args) -> None:
        events.append("title")

    async def fill_body(*_args) -> None:
        events.append("body")

    async def verify(*_args) -> None:
        events.append()

    publisher._fill_title = fill_title
    publisher._fill_body = fill_body
    publisher._real_publish = AsyncMock(
        side_effect=AssertionError("dry-run must not enter real publish")
    )
    page = _DryRunPage(events)

    result = await publisher.do_publish(
        page,
        object(),
        Article(title="文章", content="正文"),
        PublishOpts(dry_run=True),
        None,
    )

    assert result.platform_post_id == "dry-run"
    assert events == ["title", "body", "button-count", "button-visible", ]
    publisher._real_publish.assert_not_awaited()


@pytest.mark.asyncio
async def test_settings_rechecks_body_after_declaration_before_final_click(monkeypatch):
    publisher = QiehaoPublisher()
    events: list[str] = []
    monkeypatch.setattr(qiehao.asyncio, "sleep", AsyncMock())

    async def declaration(*_args) -> None:
        events.append("declaration")

    async def verify(*_args) -> None:
        events.append()

    async def checkpoint(*_args) -> None:
        events.append("checkpoint")

    publisher._select_content_declaration = declaration
    page = _SettingsPage(events)
    publisher._settings_container = AsyncMock(return_value=page.container)

    await publisher._handle_publish_settings(page, {}, False, checkpoint, "inline")

    assert events == [
        "declaration",
        "button-wait",

        "checkpoint",
        "button-click",
    ]


@pytest.mark.asyncio
async def test_final_publish_success_cannot_repeat_continuation_or_click(monkeypatch):
    publisher = QiehaoPublisher()
    events: list[str] = []
    monkeypatch.setattr(qiehao.asyncio, "sleep", AsyncMock())
    publisher._select_content_declaration = AsyncMock()
    page = _SettingsPage(events)
    publisher._settings_container = AsyncMock(return_value=page.container)

    async def checkpoint(*_args) -> None:
        events.append("checkpoint")

    await publisher._handle_publish_settings(page, {}, False, checkpoint, "inline")
    with pytest.raises(UnknownError, match="continuation 已尝试"):
        await publisher._handle_publish_settings(
            page, {}, False, checkpoint, "inline"
        )

    assert events.count("checkpoint") == 1
    assert events.count("button-click") == 1




@pytest.mark.asyncio
async def test_continuation_request_race_skips_final_click(monkeypatch):
    publisher = QiehaoPublisher()
    events: list[str] = []
    box: dict = {}
    real_sleep = asyncio.sleep

    async def bounded_sleep(delay: float) -> None:
        if delay == 0:
            await real_sleep(0)

    monkeypatch.setattr(qiehao.asyncio, "sleep", bounded_sleep)
    page = _SettingsPage(events)
    publisher._settings_container = AsyncMock(return_value=page.container)
    publisher._select_content_declaration = AsyncMock()

    async def checkpoint(*_args) -> None:
        asyncio.get_running_loop().call_soon(box.__setitem__, "requested", True)

    await publisher._handle_publish_settings(page, box, False, checkpoint, "inline")

    assert "button-click" not in events


@pytest.mark.asyncio
async def test_two_visible_final_publish_candidates_are_unknown(monkeypatch):
    publisher = QiehaoPublisher()
    events: list[str] = []
    buttons = _MultiButtonLocator(events, 2)
    container = _SettingsContainer(buttons)
    publisher._settings_container = AsyncMock(return_value=container)
    publisher._select_content_declaration = AsyncMock()
    page = _SettingsPage(events)

    with pytest.raises(UnknownError, match="最终发布按钮可见精确候选数为 2"):
        await publisher._handle_publish_settings(
            page, {}, False, AsyncMock(), "inline"
        )

    assert "button-click" not in events


@pytest.mark.asyncio
async def test_declaration_entry_click_failure_is_unknown_without_fallback():
    publisher = QiehaoPublisher()
    events: list[str] = []
    trigger = _MultiButtonLocator(events, 1, RuntimeError("ambiguous delivery"))
    settings = _DeclarationSettings(trigger)

    with pytest.raises(UnknownError, match="自主声明入口点击结果无法确认"):
        await publisher._select_content_declaration(object(), settings, {}, False)

    assert events.count("button-click") == 1


@pytest.mark.asyncio
async def test_content_declaration_cannot_restart_after_ambiguous_click():
    publisher = QiehaoPublisher()
    events: list[str] = []
    trigger = _MultiButtonLocator(events, 1, RuntimeError("ambiguous delivery"))
    settings = _DeclarationSettings(trigger)

    with pytest.raises(UnknownError, match="自主声明入口点击结果无法确认"):
        await publisher._select_content_declaration(object(), settings, {}, False)
    with pytest.raises(UnknownError, match="自主声明流程已尝试"):
        await publisher._select_content_declaration(object(), settings, {}, False)

    assert events.count("button-click") == 1


@pytest.mark.asyncio
async def test_real_publish_checkpoints_before_any_irreversible_click(monkeypatch):
    publisher = QiehaoPublisher()
    events: list[str] = []
    monkeypatch.setattr(qiehao, "_SUBMIT_RESPONSE_TIMEOUT_SECONDS", 0.0)

    async def on_step(message: str, state: str = "") -> None:
        if state == SUBMIT_STATE_FINAL_STARTED:
            events.append("checkpoint")

    async def open_publish(page, _box) -> str:
        assert "request" in page._handlers
        assert "response" in page._handlers
        events.append("primary_click")
        return "inline"

    async def advance_settings(*_args, **_kwargs) -> bool:
        return False

    async def handle_settings(_page, _box, _declare_ai, callback, _state) -> None:
        await callback("确认企鹅号最终发布", SUBMIT_STATE_FINAL_CONTINUATION)
        events.append("publish_click")

    publisher._open_publish_dialog = open_publish
    publisher._advance_to_publish_settings_once = advance_settings
    publisher._handle_publish_settings = handle_settings
    publisher._article_id_from_manage = AsyncMock(return_value="")
    page = _EventPage(url="https://om.qq.com/main/creation/article")

    with pytest.raises(UnknownError, match="未收到本次提交 API 回执"):
        await publisher._real_publish(
            page, PublishOpts(), on_step, "精确标题"
        )

    assert events == ["checkpoint", "primary_click", "publish_click"]


@pytest.mark.asyncio
async def test_main_checkpoint_failure_blocks_real_publish(monkeypatch):
    publisher = QiehaoPublisher()
    publisher._fill_title = AsyncMock()
    publisher._fill_body = AsyncMock()
    publisher._real_publish = AsyncMock()
    monkeypatch.setattr(qiehao.bk, "eval_script", AsyncMock(return_value=False))

    async def checkpoint(_message: str, state: str = "") -> None:
        if state == SUBMIT_STATE_FINAL_STARTED:
            raise RuntimeError("database unavailable")

    with pytest.raises(PlatformDownError, match="检查点未能持久化"):
        await publisher.do_publish(
            object(),
            object(),
            Article(title="文章", content="正文"),
            PublishOpts(),
            checkpoint,
        )

    publisher._real_publish.assert_not_awaited()


@pytest.mark.asyncio
async def test_real_publish_without_api_cannot_use_old_manage_list(monkeypatch):
    publisher = QiehaoPublisher()
    monkeypatch.setattr(qiehao, "_SUBMIT_RESPONSE_TIMEOUT_SECONDS", 0.0)
    publisher._open_publish_dialog = AsyncMock(return_value="inline")
    publisher._advance_to_publish_settings_once = AsyncMock(return_value=False)
    publisher._handle_publish_settings = AsyncMock()
    publisher._article_id_from_manage = AsyncMock(return_value="ARTICLE123")
    page = _EventPage(url="https://om.qq.com/main/creation/article")

    with pytest.raises(UnknownError, match="未收到本次提交 API 回执"):
        await publisher._real_publish(page, PublishOpts(), AsyncMock(), "精确标题")

    publisher._article_id_from_manage.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize("current_response", [False, True])
async def test_submit_receipt_must_match_post_click_request(monkeypatch, current_response):
    publisher = QiehaoPublisher()
    monkeypatch.setattr(qiehao, "_SUBMIT_RESPONSE_TIMEOUT_SECONDS", 0.6)
    page = _EventPage(url="https://om.qq.com/main/creation/article")
    endpoint = "https://om.qq.com/marticlepublish/omPublish"
    class Request:
        method = "POST"
        url = endpoint

    old = Request()
    current = Request()

    class Response:
        def __init__(self, request):
            self.request = request
            self.url = endpoint
            self.status = 200

        async def text(self):
            return '{"response":{"code":0},"data":{"articleId":"12345678"}}'

    async def open_publish(_page, _box):
        # The old request was sent before the final click but resolves after it.
        page._handlers["request"](old)
        publisher._publish_entry_attempted = True
        page._handlers["request"](current)
        page._handlers["response"](Response(old))
        if current_response:
            page._handlers["response"](Response(current))
        return "inline"

    publisher._open_publish_dialog = open_publish
    publisher._handle_publish_settings = AsyncMock()
    publisher._article_id_from_manage = AsyncMock(return_value="")

    if current_response:
        result = await publisher._real_publish(page, PublishOpts(), AsyncMock(), "标题")
        assert result.submission_receipt == "publish_api_accepted" or result.platform_post_id == "12345678"
    else:
        with pytest.raises(UnknownError, match="未收到本次提交 API 回执"):
            await publisher._real_publish(page, PublishOpts(), AsyncMock(), "标题")
    publisher._handle_publish_settings.assert_not_awaited()


@pytest.mark.asyncio
async def test_multiple_current_submit_requests_cannot_use_first_success(monkeypatch):
    publisher = QiehaoPublisher()
    monkeypatch.setattr(qiehao, "_SUBMIT_RESPONSE_TIMEOUT_SECONDS", 0.02)
    page = _EventPage(url="https://om.qq.com/main/creation/article")

    class Request:
        method = "POST"
        url = "https://om.qq.com/marticlepublish/omPublish"

    async def open_publish(_page, _box):
        publisher._publish_entry_attempted = True
        page._handlers["request"](Request())
        page._handlers["request"](Request())
        return "inline"

    publisher._open_publish_dialog = open_publish
    publisher._handle_publish_settings = AsyncMock()
    with pytest.raises(UnknownError, match="提交请求不唯一"):
        await publisher._real_publish(page, PublishOpts(), AsyncMock(), "标题")
    publisher._handle_publish_settings.assert_not_awaited()


@pytest.mark.asyncio
async def test_manage_lookup_rejects_zero_or_multiple_exact_title_matches(monkeypatch):
    publisher = QiehaoPublisher()
    page = _EventPage(url="https://om.qq.com/main/management/articleManage")
    evaluate = AsyncMock(side_effect=[["A12345678", "B12345678"], []])
    monkeypatch.setattr(qiehao.bk, "eval_script", evaluate)
    monkeypatch.setattr(qiehao.asyncio, "sleep", AsyncMock())

    assert await publisher._article_id_from_manage(page, "同名标题") == ""
    assert await publisher._article_id_from_manage(page, "不存在") == ""


@pytest.mark.asyncio
async def test_pre_submit_login_redirect_remains_login_required():
    publisher = QiehaoPublisher()
    page = _EventPage(url="https://om.qq.com/userAuth/index")
    states: list[str] = []

    async def checkpoint(_message: str, state: str = "") -> None:
        if state:
            states.append(state)

    with pytest.raises(LoginRequiredError, match="最终提交前"):
        await publisher._real_publish(page, PublishOpts(), checkpoint, "标题")

    assert SUBMIT_STATE_FINAL_STARTED not in states


@pytest.mark.asyncio
async def test_login_redirect_after_checkpoint_is_unknown():
    publisher = QiehaoPublisher()
    page = _EventPage(url="https://om.qq.com/userAuth/index")

    with pytest.raises(UnknownError, match="最终检查点后"):
        await publisher._real_publish(
            page, PublishOpts(), AsyncMock(), "标题", checkpointed=True
        )


@pytest.mark.asyncio
async def test_settings_failure_after_ambiguous_publish_entry_stays_unknown(monkeypatch):
    publisher = QiehaoPublisher()
    publisher._open_publish_dialog = AsyncMock(return_value="inline")
    publisher._advance_to_publish_settings_once = AsyncMock(return_value=False)
    publisher._handle_publish_settings = AsyncMock(
        side_effect=PlatformDownError("分类控件未出现")
    )
    states: list[str] = []

    async def checkpoint(_message: str, state: str = "") -> None:
        if state:
            states.append(state)
    page = _EventPage(url="https://om.qq.com/main/creation/article")

    with pytest.raises(UnknownError, match="结果无法确认"):
        await publisher._real_publish(page, PublishOpts(), checkpoint, "标题")

    assert SUBMIT_STATE_FINAL_STARTED in states


@pytest.mark.asyncio
async def test_primary_publish_click_exception_is_unknown_without_selector_fallback(monkeypatch):
    publisher = QiehaoPublisher()
    events: list[str] = []
    monkeypatch.setattr(qiehao.asyncio, "sleep", AsyncMock())
    page = _PrimaryClickPage(events, click_error=RuntimeError("ambiguous delivery"))

    with pytest.raises(UnknownError, match="禁止更换选择器再次点击"):
        await publisher._open_publish_dialog(page, {})

    assert events == ["role", "wait", "click"]


@pytest.mark.asyncio
async def test_primary_publish_success_cannot_be_clicked_twice(monkeypatch):
    publisher = QiehaoPublisher()
    events: list[str] = []
    monkeypatch.setattr(qiehao.asyncio, "sleep", AsyncMock())
    monkeypatch.setattr(qiehao.bk, "eval_script", AsyncMock(return_value="inline"))
    page = _PrimaryClickPage(events)

    assert await publisher._open_publish_dialog(page, {}) == "inline"
    with pytest.raises(UnknownError, match="首个发布已尝试"):
        await publisher._open_publish_dialog(page, {})

    assert events.count("click") == 1


@pytest.mark.asyncio
async def test_open_publish_dialog_returns_read_only_dom_state(monkeypatch):
    publisher = QiehaoPublisher()
    events: list[str] = []
    monkeypatch.setattr(qiehao.asyncio, "sleep", AsyncMock())
    monkeypatch.setattr(qiehao.bk, "eval_script", AsyncMock(return_value="inline"))
    page = _PrimaryClickPage(events)

    assert await publisher._open_publish_dialog(page, {}) == "inline"
    assert events == ["role", "wait", "click"]


@pytest.mark.asyncio
@pytest.mark.parametrize("entry_state", ["none", "unexpected"])
async def test_ambiguous_primary_dom_state_never_allows_second_click(
    monkeypatch, entry_state: str
):
    publisher = QiehaoPublisher()
    publisher._open_publish_dialog = AsyncMock(return_value=entry_state)
    publisher._advance_to_publish_settings_once = AsyncMock()
    publisher._handle_publish_settings = AsyncMock()
    page = _EventPage(url="https://om.qq.com/main/creation/article")

    with pytest.raises(UnknownError, match="未明确进入发布设置"):
        await publisher._real_publish(page, PublishOpts(), AsyncMock(), "精确标题")

    publisher._advance_to_publish_settings_once.assert_not_awaited()
    publisher._handle_publish_settings.assert_not_awaited()


@pytest.mark.asyncio
async def test_old_dialog_submit_only_advances_settings_without_continuation():
    publisher = QiehaoPublisher()
    events: list[str] = []
    page = _ConfirmationPage(events)

    assert await publisher._advance_to_publish_settings_once(page, {}) is True

    assert events[-1] == "click"
    assert events.count("click") == 1


@pytest.mark.asyncio
async def test_old_dialog_advance_success_cannot_be_clicked_twice():
    publisher = QiehaoPublisher()
    events: list[str] = []
    page = _ConfirmationPage(events)

    assert await publisher._advance_to_publish_settings_once(page, {}) is True
    with pytest.raises(UnknownError, match="AI声明推进已尝试"):
        await publisher._advance_to_publish_settings_once(page, {})

    assert events.count("click") == 1


@pytest.mark.asyncio
async def test_advance_request_race_skips_declaration_submit_click():
    publisher = QiehaoPublisher()
    events: list[str] = []
    page = _ConfirmationPage(events)
    box: dict = {}

    async def request_arrives() -> bool:
        asyncio.get_running_loop().call_soon(box.__setitem__, "responded", True)
        events.append("visible-race")
        return True

    page.button.is_visible = request_arrives

    assert await publisher._advance_to_publish_settings_once(page, box) is False
    assert "click" not in events


@pytest.mark.asyncio
async def test_old_dialog_advance_still_reaches_one_final_continuation(monkeypatch):
    publisher = QiehaoPublisher()
    states: list[str] = []
    monkeypatch.setattr(qiehao, "_SUBMIT_RESPONSE_TIMEOUT_SECONDS", 0.0)
    monkeypatch.setattr(qiehao.asyncio, "sleep", AsyncMock())
    publisher._open_publish_dialog = AsyncMock(return_value="declaration")
    publisher._advance_to_publish_settings_once = AsyncMock(return_value=True)
    publisher._read_publish_entry_state = AsyncMock(return_value="inline")

    async def handle_settings(_page, _box, _declare_ai, checkpoint, _state) -> None:
        await checkpoint("确认企鹅号最终发布", SUBMIT_STATE_FINAL_CONTINUATION)

    publisher._handle_publish_settings = AsyncMock(side_effect=handle_settings)
    publisher._article_id_from_manage = AsyncMock(return_value="")
    page = _EventPage(url="https://om.qq.com/main/creation/article")

    async def checkpoint(_message: str, state: str = "") -> None:
        if state:
            states.append(state)

    with pytest.raises(UnknownError, match="未收到本次提交 API 回执"):
        await publisher._real_publish(page, PublishOpts(), checkpoint, "精确标题")

    publisher._handle_publish_settings.assert_awaited_once()
    assert states == [SUBMIT_STATE_FINAL_STARTED, SUBMIT_STATE_FINAL_CONTINUATION]


@pytest.mark.asyncio
async def test_old_dialog_must_reach_explicit_settings_before_final_click(monkeypatch):
    publisher = QiehaoPublisher()
    monkeypatch.setattr(qiehao.asyncio, "sleep", AsyncMock())
    publisher._open_publish_dialog = AsyncMock(return_value="declaration")
    publisher._advance_to_publish_settings_once = AsyncMock(return_value=True)
    publisher._read_publish_entry_state = AsyncMock(return_value="none")
    publisher._handle_publish_settings = AsyncMock()
    page = _EventPage(url="https://om.qq.com/main/creation/article")

    with pytest.raises(UnknownError, match="未明确进入发布设置"):
        await publisher._real_publish(page, PublishOpts(), AsyncMock(), "精确标题")

    publisher._advance_to_publish_settings_once.assert_awaited_once()
    publisher._handle_publish_settings.assert_not_awaited()


@pytest.mark.asyncio
async def test_primary_authoritative_request_skips_settings_and_final_click(monkeypatch):
    publisher = QiehaoPublisher()
    monkeypatch.setattr(qiehao, "_SUBMIT_RESPONSE_TIMEOUT_SECONDS", 0.0)
    publisher._advance_to_publish_settings_once = AsyncMock()
    publisher._handle_publish_settings = AsyncMock()
    publisher._article_id_from_manage = AsyncMock(return_value="")
    page = _EventPage(url="https://om.qq.com/main/creation/article")

    async def open_and_submit(current_page, _box) -> str:
        publisher._publish_entry_attempted = True
        request = type(
            "Request",
            (),
            {"method": "POST", "url": "https://om.qq.com/marticlepublish/omPublish"},
        )()
        current_page._handlers["request"](request)
        return "none"

    publisher._open_publish_dialog = open_and_submit

    with pytest.raises(UnknownError, match="未收到本次提交 API 回执"):
        await publisher._real_publish(page, PublishOpts(), AsyncMock(), "精确标题")

    publisher._advance_to_publish_settings_once.assert_not_awaited()
    publisher._handle_publish_settings.assert_not_awaited()


class _EventPage:
    def __init__(self, *, url: str) -> None:
        self.url = url
        self._handlers: dict[str, object] = {}

    def on(self, event: str, handler) -> None:
        self._handlers[event] = handler

    def remove_listener(self, event: str, handler) -> None:
        if self._handlers.get(event) is handler:
            self._handlers.pop(event)

    async def goto(self, url: str, **_kwargs) -> None:
        self.url = url


class _PrimaryButton:
    def __init__(self, events: list[str], click_error: Exception | None = None) -> None:
        self.events = events
        self.click_error = click_error

    @property
    def first(self):
        return self

    async def wait_for(self, **_kwargs) -> None:
        self.events.append("wait")

    async def click(self, **_kwargs) -> None:
        self.events.append("click")
        if self.click_error:
            raise self.click_error


class _PrimaryClickPage:
    def __init__(self, events: list[str], click_error: Exception | None = None) -> None:
        self.events = events
        self.button = _PrimaryButton(events, click_error)

    def get_by_role(self, *_args, **_kwargs):
        self.events.append("role")
        return self.button


class _ConfirmationButton(_PrimaryButton):
    def nth(self, _index: int):
        self.events.append("button-nth")
        return self

    async def count(self) -> int:
        self.events.append("button-count")
        return 1

    async def is_visible(self) -> bool:
        self.events.append("visible")
        return True


class _ConfirmationPage:
    def __init__(self, events: list[str], click_error: Exception | None = None) -> None:
        self.events = events
        self.button = _ConfirmationButton(events, click_error)

    def locator(self, *_args, **_kwargs):
        self.events.append("locator")
        return _DeclarationContainer(self.events, self.button)


class _DeclarationContainer:
    def __init__(self, events: list[str], button: _ConfirmationButton) -> None:
        self.events = events
        self.button = button

    def filter(self, **_kwargs):
        self.events.append("filter")
        return self

    async def count(self) -> int:
        self.events.append("container-count")
        return 1

    def nth(self, _index: int):
        self.events.append("container-nth")
        return self

    async def is_visible(self) -> bool:
        self.events.append("container-visible")
        return True

    def get_by_role(self, *_args, **_kwargs):
        self.events.append("role")
        return self.button


class _DryRunButton:
    def __init__(self, events: list[str]) -> None:
        self.events = events

    @property
    def first(self):
        return self

    async def count(self) -> int:
        self.events.append("button-count")
        return 1

    async def is_visible(self) -> bool:
        self.events.append("button-visible")
        return True


class _DryRunPage:
    def __init__(self, events: list[str]) -> None:
        self.button = _DryRunButton(events)

    def get_by_role(self, *_args, **_kwargs):
        return self.button


class _NoText:
    async def count(self) -> int:
        return 0


class _SettingsButton:
    def __init__(self, events: list[str]) -> None:
        self.events = events

    @property
    def first(self):
        return self

    async def count(self) -> int:
        return 1

    def nth(self, _index: int):
        return self

    async def is_visible(self) -> bool:
        self.events.append("button-wait")
        return True

    async def wait_for(self, **_kwargs) -> None:
        self.events.append("button-wait")

    async def click(self, **_kwargs) -> None:
        self.events.append("button-click")


class _SettingsPage:
    def __init__(self, events: list[str]) -> None:
        self.button = _SettingsButton(events)
        self.container = _SettingsContainer(self.button)

    def get_by_text(self, *_args, **_kwargs):
        return _NoText()

    def get_by_role(self, *_args, **_kwargs):
        return self.button


class _SettingsContainer:
    def __init__(self, button) -> None:
        self.button = button

    def get_by_role(self, *_args, **_kwargs):
        return self.button


class _DeclarationSettings:
    def __init__(self, trigger) -> None:
        self.trigger = trigger

    def get_by_text(self, *_args, **_kwargs):
        return self.trigger


class _MultiButtonLocator:
    def __init__(
        self,
        events: list[str],
        count: int,
        click_error: Exception | None = None,
    ) -> None:
        self.events = events
        self.items = [
            _MultiButtonCandidate(events, click_error) for _ in range(count)
        ]

    async def count(self) -> int:
        return len(self.items)

    def nth(self, index: int):
        return self.items[index]


class _MultiButtonCandidate:
    def __init__(self, events: list[str], click_error: Exception | None) -> None:
        self.events = events
        self.click_error = click_error

    async def is_visible(self) -> bool:
        return True

    async def click(self, **_kwargs) -> None:
        self.events.append("button-click")
        if self.click_error:
            raise self.click_error


@pytest.mark.asyncio
async def test_qiehao_business_acceptance_without_id_is_receipt_and_no_second_click():
    publisher = QiehaoPublisher()
    page = _EventPage(url="https://om.qq.com/main/creation/article")
    publisher._advance_to_publish_settings_once = AsyncMock()
    publisher._handle_publish_settings = AsyncMock()

    async def first_click(_page, box):
        box.update(requested=True, done=True, status=200, body='{"code":0,"data":{}}')
        return "none"

    publisher._open_publish_dialog = first_click
    result = await publisher._real_publish(page, PublishOpts(), AsyncMock(), "本次文章")
    assert result.submission_receipt == "publish_api_accepted"
    publisher._advance_to_publish_settings_once.assert_not_awaited()
    publisher._handle_publish_settings.assert_not_awaited()


pytestmark = pytest.mark.usefixtures("legacy_portal_body_renderer")
