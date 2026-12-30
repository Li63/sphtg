import asyncio
import os
from dataclasses import replace
from types import SimpleNamespace
from unittest.mock import AsyncMock, Mock

import pytest

from app.api.publish import (
    _FinalSubmitLatch,
    _bounded_post_submit_diagnostic,
    _checkpoint_unknown_result,
    _pre_submit_diagnostic,
    _record_missing_navigation,
)
from app.errors import (
    ContentRejectedError,
    ErrorCode,
    FormatRepairExhaustedError,
    LoginRequiredError,
    PlatformDownError,
    UnknownError,
    code_of,
)
from app.publishers import toutiao as toutiao_mod
from app.publishers import browserkit as bk
from app.publishers.toutiao import (
    ToutiaoPublisher,
    _classify_publish_feedback,
    _authoritative_content_rejection,
    _DraftAPIWatcher,
    _is_authoritative_publish_request,
    _post_submit_route_class,
    _post_id_from_url,
    _word_sync_state,
)
from app.schemas import Article, PublishOpts


def test_post_submit_diagnostic_strips_untrusted_values() -> None:
    result = _bounded_post_submit_diagnostic({
        "postSubmitRequestState": "response_2xx",
        "postSubmitBusinessState": "https://example.test/private",
        "postSubmitRoute": "content_list",
        "postSubmitListSurface": "candidate_cards_visible",
        "body": "private article body",
    })
    assert result.model_dump() == {
        "request_state": "response_2xx",
        "business_state": "unavailable",
        "route": "content_list",
        "list_surface": "candidate_cards_visible",
        "submit_phase": "unavailable",
        "confirmation_state": "unavailable",
        "receipt_post_id": "unavailable",
    }
    assert "private" not in result.model_dump_json()


@pytest.mark.asyncio
async def test_missing_navigation_keeps_bounded_toutiao_diagnostic() -> None:
    publisher = SimpleNamespace(_record_post_submit_unknown=AsyncMock(return_value={
        "postSubmitRequestState": "sent_no_response",
        "postSubmitBusinessState": "none",
        "postSubmitRoute": "editor",
        "postSubmitListSurface": "not_applicable",
    }))
    observed = await _record_missing_navigation(publisher, object(), "toutiao")
    assert observed is not None
    assert observed.request_state == "sent_no_response"
    assert observed.route == "editor"
    assert await _record_missing_navigation(publisher, object(), "sohu") is None


@pytest.mark.asyncio
async def test_missing_navigation_diagnostic_failure_is_bounded() -> None:
    publisher = SimpleNamespace(_record_post_submit_unknown=AsyncMock(side_effect=ValueError("private")))
    observed = await _record_missing_navigation(publisher, object(), "toutiao")
    assert observed is not None
    assert set(observed.model_dump().values()) == {"unavailable"}


def test_word_sync_classification_is_bounded_and_observational() -> None:
    assert _word_sync_state(80, 100) == "aligned"
    assert _word_sync_state(69, 100) == "low"
    assert _word_sync_state(-1, 100) == "unobserved"
    assert _word_sync_state("80", 100) == "unobserved"
    assert _word_sync_state(80, 0) == "unobserved"


@pytest.mark.parametrize(
    ("diagnostic", "expected"),
    [
        ("outer_ambiguous;editors=1", "image_toolbar_ambiguous"),
        ("hidden_toolbar;editors=1", "image_toolbar_unavailable"),
        ("outer_absent;editors=1", "image_toolbar_missing"),
        ("probe_error", "image_toolbar_missing"),
    ],
)
def test_image_toolbar_failure_substage_uses_only_fixed_categories(
    diagnostic: str, expected: str,
) -> None:
    assert toutiao_mod._image_toolbar_failure_substage(diagnostic) == expected


@pytest.mark.parametrize(("diagnostic", "expected"), [
    ("outer_absent;editors=1;buttons=0;visible=0", "probe_missing"),
    ("outer_ambiguous;editors=1;buttons=2+;visible=2+", "probe_ambiguous"),
    ("hidden_toolbar;editors=1;buttons=1;visible=0", "probe_unavailable"),
    ("probe_error", "probe_unknown"),
])
def test_image_toolbar_probe_persists_only_bounded_evidence(
    diagnostic: str, expected: str,
) -> None:
    trace = bk.PreSubmitTrace()
    token = bk._pre_submit_trace.set(trace)
    try:
        toutiao_mod._mark_image_toolbar_failure(
            toutiao_mod._image_toolbar_probe_result(diagnostic), diagnostic
        )
        actual = _pre_submit_diagnostic(trace)
        assert actual.image_toolbar_result == expected
        assert actual.image_toolbar_reason == diagnostic.split(";", 1)[0]
        assert actual.image_toolbar_editor_bucket in {"1", "unobserved"}
        assert actual.image_toolbar_button_bucket in {"0", "1", "2_plus", "unobserved"}
    finally:
        bk._pre_submit_trace.reset(token)


def test_image_toolbar_probe_rejects_untrusted_text() -> None:
    with pytest.raises(ValueError, match="invalid image toolbar probe"):
        bk.mark_toutiao_image_toolbar_probe("https://private.example")
    trace = bk.PreSubmitTrace()
    trace.image_toolbar_result = "private body"
    trace.image_toolbar_reason = "private reason"
    actual = _pre_submit_diagnostic(trace)
    assert actual.image_toolbar_result is None
    assert actual.image_toolbar_reason is None
    trace.image_toolbar_result = "probe_missing"
    trace.image_toolbar_reason = "outer_absent"
    trace.image_toolbar_button_bucket = "1"
    assert _pre_submit_diagnostic(trace).image_toolbar_result is None


@pytest.mark.asyncio
async def test_image_toolbar_missing_probe_is_saved_before_submit(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    trace = bk.start_pre_submit_trace()
    monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
    monkeypatch.setattr(publisher, "_prosemirror_image_sources", AsyncMock(return_value=[]))
    probe = AsyncMock(return_value="")
    monkeypatch.setattr(publisher, "_body_eval", probe)
    monkeypatch.setattr(publisher, "_marked_body_editor_state", AsyncMock(return_value="present"))
    monkeypatch.setattr(
        publisher, "_image_toolbar_diagnostic",
        AsyncMock(return_value="outer_absent;editors=1;buttons=2+;visible=0"),
    )
    monkeypatch.setattr(toutiao_mod, "_IMAGE_TOOLBAR_READY_TIMEOUT_S", 0.01)
    try:
        with pytest.raises(PlatformDownError):
            await publisher._upload_inline_image(object(), "/tmp/unused.png")
        actual = _pre_submit_diagnostic(trace)
        assert actual.image_toolbar_result == "probe_missing"
        assert actual.image_toolbar_reason == "outer_absent"
        assert actual.image_toolbar_editor_bucket == "1"
        assert actual.image_toolbar_button_bucket == "2_plus"
        assert actual.final_request_status is None
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_image_toolbar_probe_error_is_bounded_before_click(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    trace = bk.start_pre_submit_trace()
    monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
    monkeypatch.setattr(publisher, "_prosemirror_image_sources", AsyncMock(return_value=[]))
    monkeypatch.setattr(publisher, "_marked_body_editor_state", AsyncMock(return_value="present"))
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(side_effect=RuntimeError("private detail")))
    try:
        with pytest.raises(RuntimeError):
            await publisher._upload_inline_image(object(), "/tmp/unused.png")
        actual = _pre_submit_diagnostic(trace)
        assert actual.image_toolbar_result == "probe_unknown"
        assert actual.final_request_status is None
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
@pytest.mark.parametrize(("result", "lookup", "marker", "clicks"), [
    ("editor_invalid", ["svg:1"], ["present", "missing"], 0),
    ("click_unconfirmed", ["svg:1", False], ["present", "present"], 1),
    ("file_input_missing", ["svg:1", True], ["present", "present"], 1),
])
async def test_image_toolbar_late_failure_is_distinct_and_single_click(
    monkeypatch, result: str, lookup: list, marker: list[str], clicks: int,
) -> None:
    publisher = ToutiaoPublisher()
    trace = bk.start_pre_submit_trace()
    monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
    monkeypatch.setattr(publisher, "_prosemirror_image_sources", AsyncMock(return_value=[]))
    actions = AsyncMock(side_effect=lookup)
    monkeypatch.setattr(publisher, "_body_eval", actions)
    monkeypatch.setattr(publisher, "_marked_body_editor_state", AsyncMock(side_effect=marker))
    monkeypatch.setattr(bk, "has_element", AsyncMock(return_value=False))
    try:
        with pytest.raises(PlatformDownError):
            await publisher._upload_inline_image(object(), "/tmp/unused.png")
        actual = _pre_submit_diagnostic(trace)
        assert actual.image_toolbar_result == result
        assert actual.final_request_status is None
        assert sum(call.args[1] == toutiao_mod._NATIVE_IMAGE_TOOLBAR_JS
                   and call.args[2].get("mode") == "click"
                   for call in actions.await_args_list) == clicks
    finally:
        bk.clear_pre_submit_trace()


def _rich_body_article(image_path: str) -> Article:
    return Article(
        id=8801,
        title="今日头条富文本安全测试",
        content=(
            "## 小标题\n\n正文 **重点内容**\n\n- 第一项\n- 第二项\n\n"
            "> 引用内容\n\n```js\nconst answer = 42;\n```\n\n"
            "![配图](https://origin.example/body.png)\n\n补充正文"
        ),
        inline_images={"https://origin.example/body.png": image_path},
    )


def _toutiao_prosemirror_fixture(body_html: str = "") -> str:
    """Representative editor DOM plus the final-form controls used by its gate."""
    return f"""
    <style>
      .ProseMirror{{width:680px;min-height:340px}}
      button{{width:160px;height:40px}}
    </style>
    <textarea placeholder="请输入文章标题">今日头条富文本安全测试</textarea>
    <div class="ProseMirror" contenteditable="true" aria-label="文章正文编辑器">
      {body_html}
    </div>
    <label class="byte-checkbox checked">个人观点，仅供参考
      <input type="checkbox" checked>
    </label>
    <div class="article-cover-radio-group">
      <label class="byte-radio checked">无封面<input type="radio" checked></label>
    </div>
    <button>预览并发布</button>
    <script>
      const editor=document.querySelector('.ProseMirror');
      editor.addEventListener('paste',event=>{{
        event.preventDefault();
        const html=event.clipboardData?.getData('text/html')||'';
        if(html)editor.insertAdjacentHTML('beforeend',html);
      }});
    </script>
    """


@pytest.mark.asyncio
async def test_toutiao_body_resolver_uses_prosemirror_then_marker(monkeypatch) -> None:
    page = object()
    resolved = SimpleNamespace(
        root=page, selector='[data-geo-toutiao-body="1"]', priority="dedicated"
    )
    resolver = AsyncMock(return_value=resolved)
    monkeypatch.setattr(toutiao_mod.fk, "resolve_body_editor", resolver)

    publisher = ToutiaoPublisher()
    assert await publisher._resolve_body_editor(page, timeout=3.0) is resolved
    resolver.assert_awaited_once_with(
        page,
        (".ProseMirror",),
        timeout=3.0,
        marker="data-geo-toutiao-body",
    )
    assert publisher._body_target(page) == (
        page,
        '[data-geo-toutiao-body="1"]',
    )


@pytest.mark.asyncio
async def test_toutiao_body_guard_uses_detector_fallback(monkeypatch) -> None:
    page = object()
    fallback = SimpleNamespace(
        root=page, selector='[data-geo-toutiao-body="1"]', priority="semantic"
    )
    states = iter(["not_editable", "ready"])
    publisher = ToutiaoPublisher()
    monkeypatch.setattr(
        publisher, "_body_editor_state", AsyncMock(side_effect=lambda _page: next(states))
    )
    monkeypatch.setattr(
        publisher, "_marked_body_editor_state", AsyncMock(return_value="present")
    )
    resolver = AsyncMock(return_value=fallback)
    monkeypatch.setattr(toutiao_mod.fk, "resolve_body_editor", resolver)

    await publisher._ensure_body_editor_ready(page)

    assert publisher._body_editor is fallback
    resolver.assert_awaited_once_with(
        page,
        (".ProseMirror",),
        timeout=0.5,
        marker="data-geo-toutiao-body",
    )


@pytest.mark.asyncio
@pytest.mark.parametrize("marker_state", ["missing", "unusable"])
async def test_toutiao_body_guard_reacquires_rebuilt_editor_before_write(
    monkeypatch, marker_state: str
) -> None:
    page = object()
    publisher = ToutiaoPublisher()
    publisher._body_editor = SimpleNamespace(root=page, selector='[data-geo-toutiao-body="1"]')  # noqa: SLF001
    replacement = SimpleNamespace(root=page, selector='[data-geo-toutiao-body="1"]')
    monkeypatch.setattr(
        publisher, "_body_editor_state", AsyncMock(side_effect=["not_editable", "ready"]),
    )
    marker = AsyncMock(side_effect=[marker_state, "present"])
    monkeypatch.setattr(publisher, "_marked_body_editor_state", marker)
    resolver = AsyncMock(return_value=replacement)
    monkeypatch.setattr(publisher, "_resolve_body_editor", resolver)
    reacquired = Mock()
    monkeypatch.setattr(toutiao_mod.bk, "mark_editor_reacquired", reacquired)

    await publisher._ensure_body_editor_ready(page)

    assert marker.await_count == 2
    resolver.assert_awaited_once_with(page, timeout=0.5)
    reacquired.assert_called_once_with(True)


@pytest.mark.asyncio
@pytest.mark.parametrize("marker_state", ["missing", "unusable"])
async def test_toutiao_body_guard_does_not_trust_ready_stale_marker(
    monkeypatch, marker_state: str
) -> None:
    page = object()
    publisher = ToutiaoPublisher()
    publisher._body_editor = object()  # noqa: SLF001
    monkeypatch.setattr(publisher, "_body_editor_state", AsyncMock(side_effect=["ready", "ready"]))
    monkeypatch.setattr(
        publisher, "_marked_body_editor_state",
        AsyncMock(side_effect=[marker_state, "present"]),
    )
    resolver = AsyncMock(return_value=object())
    monkeypatch.setattr(publisher, "_resolve_body_editor", resolver)

    await publisher._ensure_body_editor_ready(page)

    resolver.assert_awaited_once_with(page, timeout=0.5)


@pytest.mark.asyncio
async def test_toutiao_body_guard_stops_when_ready_marker_is_ambiguous(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    publisher._body_editor = object()  # noqa: SLF001
    monkeypatch.setattr(publisher, "_body_editor_state", AsyncMock(return_value="ready"))
    monkeypatch.setattr(
        publisher, "_marked_body_editor_state", AsyncMock(return_value="unusable")
    )
    resolver = AsyncMock(return_value=None)
    monkeypatch.setattr(publisher, "_resolve_body_editor", resolver)
    clock = iter([0.0, 0.0, 16.0])
    monkeypatch.setattr(toutiao_mod, "_loop_now", lambda: next(clock))

    with pytest.raises(PlatformDownError, match="最终提交前中止"):
        await publisher._ensure_body_editor_ready(object())

    resolver.assert_awaited_once()


@pytest.mark.asyncio
async def test_toutiao_rechecks_editor_between_text_and_image_segments(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    article = _rich_body_article("/tmp/unused.png")
    page = object()
    guard = AsyncMock()
    write_text = AsyncMock(return_value=True)
    upload = AsyncMock(return_value="https://p1.toutiaoimg.com/body.png")
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", guard)
    monkeypatch.setattr(publisher, "_write_html_transaction", write_text)
    monkeypatch.setattr(publisher, "_upload_inline_image", upload)
    monkeypatch.setattr(publisher, "_dismiss_toasts", AsyncMock())

    source_map: dict[str, str] = {}
    written = await publisher._write_markdown_body_strategy(
        page, article, article.content,
        name="prosemirror_transaction", source_map=source_map,
    )

    assert written is True
    assert guard.await_count == 3
    assert write_text.await_count == 2
    upload.assert_awaited_once_with(page, "/tmp/unused.png")
    assert len(source_map) == 1


@pytest.mark.asyncio
async def test_toutiao_stops_before_next_text_when_editor_rebuild_is_ambiguous(
    monkeypatch,
) -> None:
    publisher = ToutiaoPublisher()
    article = _rich_body_article("/tmp/unused.png")
    page = object()
    guard = AsyncMock(side_effect=[None, None, PlatformDownError("编辑器目标不唯一")])
    write_text = AsyncMock(return_value=True)
    upload = AsyncMock(return_value="https://p1.toutiaoimg.com/body.png")
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", guard)
    monkeypatch.setattr(publisher, "_write_html_transaction", write_text)
    monkeypatch.setattr(publisher, "_upload_inline_image", upload)
    monkeypatch.setattr(publisher, "_dismiss_toasts", AsyncMock())

    with pytest.raises(PlatformDownError):
        await publisher._write_markdown_body_strategy(
            page, article, article.content,
            name="prosemirror_transaction", source_map={},
        )

    assert guard.await_count == 3
    write_text.assert_awaited_once()
    upload.assert_awaited_once()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("marker_state", "expected_substages"),
    [("missing", ["editor_rebuilt"]), ("unusable", ["editor_load_timeout"])],
)
async def test_toutiao_body_guard_reports_unresolved_rebuilt_editor(
    monkeypatch, marker_state: str, expected_substages: list[str]
) -> None:
    publisher = ToutiaoPublisher()
    publisher._body_editor = object()  # noqa: SLF001
    monkeypatch.setattr(publisher, "_body_editor_state", AsyncMock(return_value="not_editable"))
    monkeypatch.setattr(publisher, "_marked_body_editor_state", AsyncMock(return_value=marker_state))
    monkeypatch.setattr(publisher, "_resolve_body_editor", AsyncMock(return_value=None))
    clock = iter([0.0, 0.0, 16.0])
    monkeypatch.setattr(toutiao_mod, "_loop_now", lambda: next(clock))
    substages: list[str] = []
    monkeypatch.setattr(toutiao_mod.bk, "mark_failure_substage", substages.append)

    with pytest.raises(PlatformDownError, match="最终提交前中止"):
        await publisher._ensure_body_editor_ready(object())

    assert substages == expected_substages


def test_review_status_is_not_current_publish_failure() -> None:
    assert _classify_publish_feedback(["筛选：审核未通过", "历史文章 审核未通过"]) == (
        "",
        "",
    )


def test_only_new_visible_feedback_is_classified() -> None:
    baseline = {"发布失败，请重试"}
    assert _classify_publish_feedback([" 发布失败，请重试 "], baseline) == ("", "")
    assert _classify_publish_feedback(["文章内容过短，请补充后再试"], baseline) == (
        "fail",
        "内容过短",
    )
    assert _classify_publish_feedback(["操作过于频繁，请稍候"], baseline) == (
        "rate",
        "操作过于频繁",
    )


def test_only_signed_publish_content_refusal_is_authoritative() -> None:
    assert _authoritative_content_rejection({"code": 1234, "msg": "文章内容过短"})
    assert not _authoritative_content_rejection({"code": 7050, "msg": "保存失败"})
    assert not _authoritative_content_rejection({"code": 1234, "msg": "发布失败"})
    assert not _authoritative_content_rejection(None)


@pytest.mark.asyncio
async def test_generic_post_click_failure_does_not_claim_content_rejection(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    publisher._watcher = SimpleNamespace(
        publish_last=None,
        wait_for_publish_outcome=AsyncMock(),
    )
    monkeypatch.setattr(publisher, "_classify_page", AsyncMock(return_value=("ok", None)))
    monkeypatch.setattr(
        publisher, "_visible_publish_feedback_texts", AsyncMock(return_value=["发布失败"])
    )

    with pytest.raises(UnknownError, match="未取得明确拒稿回执"):
        await publisher._detect_result_and_extract(object(), "测试标题")


@pytest.mark.asyncio
async def test_signed_publish_refusal_keeps_content_rejected(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    publisher._watcher = SimpleNamespace(
        publish_last={"code": 1234, "msg": "文章内容过短", "pgc_id": ""},
        wait_for_publish_outcome=AsyncMock(),
    )
    monkeypatch.setattr(publisher, "_classify_page", AsyncMock(return_value=("ok", None)))

    with pytest.raises(ContentRejectedError, match="正式发布接口明确拒绝内容"):
        await publisher._detect_result_and_extract(object(), "测试标题")


def test_current_signed_fetch_is_authoritative_but_xhr_autosave_is_not() -> None:
    current_url = (
        "https://mp.toutiao.com/mp/agw/article/publish"
        "?msToken=test-token&a_bogus=test-signature"
    )
    assert _is_authoritative_publish_request(current_url, "fetch")
    assert not _is_authoritative_publish_request(current_url, "xhr")
    assert _is_authoritative_publish_request(
        "https://mp.toutiao.com/mp/agw/article/publish?_signature=legacy", "xhr"
    )


def test_post_id_is_extracted_only_from_authoritative_article_urls() -> None:
    assert _post_id_from_url("https://www.toutiao.com/item/123456789/") == "123456789"
    assert (
        _post_id_from_url(
            "https://mp.toutiao.com/profile_v4/graphic/publish?pgc_id=987654"
        )
        == "987654"
    )
    assert _post_id_from_url("https://mp.toutiao.com/profile_v4/graphic/publish") == ""


@pytest.mark.asyncio
async def test_personal_opinion_declaration_is_selected_and_verified() -> None:
    state = {"selected": False, "clicks": 0}

    class FakeLocator:
        @property
        def first(self):
            return self

        def nth(self, _index: int):
            return self

        def locator(self, _selector: str):
            return self

        async def count(self) -> int:
            return 1

        async def is_visible(self) -> bool:
            return True

        async def click(self, **_kwargs) -> None:
            state["clicks"] += 1
            state["selected"] = True

        async def evaluate(self, _script: str) -> bool:
            return state["selected"]

    class FakePage:
        def get_by_text(self, text: str, *, exact: bool):
            assert exact
            assert text == "个人观点，仅供参考"
            return FakeLocator()

    steps: list[tuple[str, str]] = []

    async def on_step(step: str, detail: str) -> None:
        steps.append((step, detail))

    publisher = ToutiaoPublisher()
    await publisher._select_personal_opinion_declaration(FakePage(), on_step)
    # 再次校验已选状态不能重复点击，否则会把 checkbox 反向取消。
    await publisher._select_personal_opinion_declaration(FakePage(), on_step)

    assert state == {"selected": True, "clicks": 1}
    assert steps == [
        ("作品声明", "个人观点，仅供参考"),
        ("作品声明", "个人观点，仅供参考"),
    ]


@pytest.mark.asyncio
async def test_missing_personal_opinion_declaration_stops_before_submit() -> None:
    class MissingLocator:
        @property
        def first(self):
            return self

        def nth(self, _index: int):
            return self

        async def count(self) -> int:
            return 0

        async def is_visible(self) -> bool:
            return False

    class FakePage:
        def get_by_text(self, _text: str, *, exact: bool):
            assert exact
            return MissingLocator()

    trace = toutiao_mod.bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="未找到必填作品声明") as caught:
            await ToutiaoPublisher()._select_personal_opinion_declaration(FakePage(), None)
        assert trace.failure_substage == "toutiao_declaration_locator"
    finally:
        toutiao_mod.bk.clear_pre_submit_trace()
    assert code_of(caught.value) == ErrorCode.PLATFORM_DOWN


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("fail_at", "expected_substage"),
    [
        ("click", "toutiao_declaration_click_other"),
        ("readback", "toutiao_declaration_readback"),
    ],
)
async def test_personal_opinion_failure_preserves_bounded_substage(
    fail_at: str, expected_substage: str,
) -> None:
    class FakeLocator:
        @property
        def first(self):
            return self

        def nth(self, _index: int):
            return self

        def locator(self, _selector: str):
            return self

        async def count(self) -> int:
            return 1

        async def is_visible(self) -> bool:
            return True

        async def click(self, **_kwargs) -> None:
            if fail_at == "click":
                raise RuntimeError("secret page marker")

        async def evaluate(self, _script: str) -> bool:
            if fail_at == "readback":
                raise RuntimeError("simulated readback failure")
            return False

    class FakePage:
        def get_by_text(self, _text: str, *, exact: bool):
            assert exact
            return FakeLocator()

    trace = toutiao_mod.bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError) as caught:
            await ToutiaoPublisher()._select_personal_opinion_declaration(FakePage(), None)
        assert trace.failure_substage == expected_substage
        assert "secret page marker" not in caught.value.detail
        if fail_at == "click":
            assert caught.value.detail == "declaration_other"
    finally:
        toutiao_mod.bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_declaration_failure_records_bounded_structure_without_second_click() -> None:
    state = {"clicks": 0, "reads": 0}

    class FakeLocator:
        @property
        def first(self):
            return self

        def nth(self, _index: int):
            return self

        def locator(self, _selector: str):
            return self

        async def count(self) -> int:
            return 1

        async def is_visible(self) -> bool:
            return True

        async def click(self, **_kwargs) -> None:
            state["clicks"] += 1
            raise RuntimeError("subtree intercepts pointer events; private page text")

        async def evaluate(self, script: str):
            if "getBoundingClientRect" in script:
                return {
                    "attached": "yes", "visible": "yes", "enabled": "yes",
                    "occlusion": "blocked", "private": "private page text",
                }
            state["reads"] += 1
            return False

    class FakePage:
        def get_by_text(self, _text: str, *, exact: bool):
            assert exact
            return FakeLocator()

    trace = toutiao_mod.bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError) as caught:
            await ToutiaoPublisher()._select_personal_opinion_declaration(FakePage(), None)
        assert state == {"clicks": 1, "reads": 2}
        assert trace.failure_substage == "toutiao_declaration_click_intercepted"
        assert trace.declaration_probe == {
            "visible_matches": "1", "owners": "1", "attached": "yes",
            "visible": "yes", "enabled": "yes", "occlusion": "blocked",
            "checked_before": "no", "checked_after": "no",
        }
        assert "private page text" not in str(trace.declaration_probe)
        assert "private page text" not in caught.value.detail
    finally:
        toutiao_mod.bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_declaration_structure_probe_only_reports_fixed_hit_test_state() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page(viewport={"width": 640, "height": 480})
            await page.set_content(
                '<label style="display:block;width:200px;height:40px">'
                '<input type="checkbox">个人观点，仅供参考</label>'
                '<div style="position:absolute;top:0;left:0;width:220px;'
                'height:60px;background:white"></div>'
            )
            owner = page.locator("label")
            observed = await toutiao_mod._declaration_owner_structure(owner)
            assert observed == {
                "attached": "yes", "visible": "yes", "enabled": "yes",
                "occlusion": "blocked",
            }
            assert await page.locator('input[type="checkbox"]').is_checked() is False
        finally:
            await browser.close()


@pytest.mark.parametrize(
    ("error", "category"),
    [
        (TimeoutError("subtree intercepts pointer events; secret"), "intercepted"),
        (RuntimeError("Element is not attached; secret"), "detached"),
        (RuntimeError("Element is not enabled; secret"), "disabled"),
        (TimeoutError("secret"), "timeout"),
        (RuntimeError("secret"), "other"),
    ],
)
def test_declaration_click_failure_uses_fixed_category(error, category) -> None:
    assert toutiao_mod._declaration_click_failure(error) == category


@pytest.mark.asyncio
async def test_watcher_separates_publish_result_from_xhr_autosave_state() -> None:
    watcher = _DraftAPIWatcher(object())

    class FakeRequest:
        def __init__(self, resource_type: str) -> None:
            self.resource_type = resource_type

    class FakeResponse:
        status = 200

        def __init__(self, resource_type: str, body: str) -> None:
            self.url = (
                "https://mp.toutiao.com/mp/agw/article/publish"
                "?msToken=test-token&a_bogus=test-signature"
            )
            self.request = FakeRequest(resource_type)
            self._body = body

        async def text(self) -> str:
            return self._body

    await watcher._handle_response(
        FakeResponse("xhr", '{"code":7050,"message":"保存失败"}')
    )
    assert watcher.publish_last is None
    assert watcher.publish_calls == 0
    assert watcher.autosave_state_after(0) == "failed"
    assert "7050" in watcher.last_autosave_fail

    failed_revision = watcher.autosave_revision
    await watcher._handle_response(
        FakeResponse("xhr", '{"code":0,"message":"success"}')
    )
    assert watcher.autosave_state_after(failed_revision) == "success"
    assert watcher.last_autosave_fail == ""

    await watcher._handle_response(
        FakeResponse("fetch", '{"code":0,"data":{"content":"正文"}}')
    )
    assert watcher.publish_last == {"code": 0, "msg": "", "pgc_id": ""}
    assert watcher.publish_calls == 1


@pytest.mark.asyncio
async def test_real_click_button_locator_fallback_does_not_call_is_enabled() -> None:
    calls: list[tuple] = []

    class FakeLocator:
        @property
        def first(self):
            return self

        def filter(self, *, has_text: str):
            calls.append(("filter", has_text))
            return self

        async def count(self) -> int:
            return 1

        async def is_enabled(self) -> bool:
            raise AssertionError("ordinary button must not use is_enabled")

        async def click(self, **kwargs) -> None:
            calls.append(("click", kwargs))

    class FakePage:
        def locator(self, selector: str):
            calls.append(("locator", selector))
            return FakeLocator()

    publisher = ToutiaoPublisher()
    assert await publisher._real_click_button(FakePage(), "预览并发布", 0.5)
    assert ("locator", "button:visible, [role='button']:visible") in calls
    assert ("filter", "预览并发布") in calls
    click = next(call for call in calls if call[0] == "click")
    assert click[1]["force"] is True
    assert click[1]["timeout"] > 0


@pytest.mark.asyncio
async def test_real_click_button_prefers_dom_geometry_and_mouse_events() -> None:
    events: list[tuple] = []

    class FakeMouse:
        async def move(self, x: float, y: float) -> None:
            events.append(("move", x, y))

        async def down(self) -> None:
            events.append(("down",))

        async def up(self) -> None:
            events.append(("up",))

    class FakePage:
        mouse = FakeMouse()

        async def evaluate(self, _script, _arg) -> dict[str, float]:
            return {"x": 120.0, "y": 80.0}

        def locator(self, _selector: str):
            raise AssertionError("DOM geometry path should not need locator fallback")

    assert await ToutiaoPublisher()._real_click_button(FakePage(), "预览并发布", 0.5)
    assert events == [("move", 120.0, 80.0), ("down",), ("up",)]


@pytest.mark.asyncio
async def test_preview_button_rechecks_geometry_after_checkpoint() -> None:
    events: list[tuple] = []

    class FakeMouse:
        async def move(self, x: float, y: float) -> None:
            events.append(("move", x, y))

        async def down(self) -> None:
            events.append(("down",))

        async def up(self) -> None:
            events.append(("up",))

    class FakePage:
        mouse = FakeMouse()

        def __init__(self) -> None:
            self.points = iter(({"x": 10, "y": 20}, {"x": 30, "y": 40}))

        async def evaluate(self, _script, _arg):
            return next(self.points)

        def locator(self, _selector):
            raise AssertionError("geometry path must not use locator")

    async def checkpoint() -> None:
        events.append(("checkpoint",))

    assert await ToutiaoPublisher()._real_click_button(
        FakePage(), "预览并发布", 0.5, before_click=checkpoint
    )
    assert events == [
        ("checkpoint",), ("move", 30.0, 40.0), ("down",), ("up",),
    ]


@pytest.mark.asyncio
async def test_preview_button_missing_after_checkpoint_never_clicks() -> None:
    events: list[str] = []

    class FakePage:
        def __init__(self) -> None:
            self.points = iter(({"x": 10, "y": 20}, None))

        async def evaluate(self, _script, _arg):
            return next(self.points)

        def locator(self, _selector):
            raise AssertionError("must not fall back after checkpoint")

        class mouse:
            @staticmethod
            async def move(*_args):
                events.append("move")

    async def checkpoint() -> None:
        events.append("checkpoint")

    with pytest.raises(UnknownError, match="检查点后按钮已变化"):
        await ToutiaoPublisher()._real_click_button(
            FakePage(), "预览并发布", 0.5, before_click=checkpoint
        )
    assert events == ["checkpoint"]


@pytest.mark.asyncio
async def test_publish_confirm_clicks_only_unique_inline_target() -> None:
    events: list[tuple] = []

    class FakeMouse:
        async def move(self, x: float, y: float) -> None:
            events.append(("move", x, y))

        async def down(self) -> None:
            events.append(("down",))

        async def up(self) -> None:
            events.append(("up",))

    class FakePage:
        mouse = FakeMouse()

        async def evaluate(self, script, arg):
            assert "document.querySelectorAll(arg.context_css)" in script
            assert "button.publish-btn.publish-btn-last" not in arg["context_css"]
            assert arg["context_css"] == ".publish-footer.inline-editor"
            assert arg["preview_button_css"] == "button.publish-btn.publish-btn-last"
            assert arg["text"] == "确认发布"
            assert arg["back_label"] == "返回编辑"
            assert arg["preview_label"] == "预览"
            return {"state": "unique", "token": 1, "x": 321.0, "y": 654.0}

        def locator(self, _selector):
            raise AssertionError("no generic dialog or locator fallback")

    clicked = await ToutiaoPublisher()._real_click_publish_confirm(
        FakePage(), "确认发布", 0.5
    )
    assert clicked
    assert events == [("move", 321.0, 654.0), ("down",), ("up",)]


@pytest.mark.asyncio
async def test_publish_confirm_rejects_generic_ok_without_probing() -> None:
    class FakePage:
        async def evaluate(self, *_args):
            raise AssertionError("generic 确定 must not be inspected")

    assert not await ToutiaoPublisher()._real_click_publish_confirm(
        FakePage(), "确定", 0.01
    )


@pytest.mark.asyncio
async def test_publish_confirm_ambiguous_target_never_clicks() -> None:
    class FakePage:
        async def evaluate(self, *_args):
            return {"state": "ambiguous"}

        class mouse:
            @staticmethod
            async def move(*_args):
                raise AssertionError("ambiguous target must not click")

    with pytest.raises(UnknownError, match="控件不唯一"):
        await ToutiaoPublisher()._real_click_publish_confirm(
            FakePage(), "确认发布", 0.5
        )


@pytest.mark.asyncio
async def test_confirm_checkpoint_failure_preserves_precise_error_without_click() -> None:
    class FakePage:
        async def evaluate(self, *_args):
            return {"state": "unique", "token": 1, "x": 10, "y": 20}

        class mouse:
            @staticmethod
            async def move(*_args):
                raise AssertionError("checkpoint denial must prevent click")

    calls = 0

    async def reject_checkpoint() -> None:
        nonlocal calls
        calls += 1
        raise PlatformDownError("检查点持久化失败")

    with pytest.raises(PlatformDownError, match="检查点持久化失败"):
        await ToutiaoPublisher()._real_click_publish_confirm(
            FakePage(), "确认发布", 0.5, before_click=reject_checkpoint
        )
    assert calls == 1


@pytest.mark.asyncio
async def test_confirm_button_rebuilt_after_checkpoint_never_clicks() -> None:
    class FakePage:
        def __init__(self) -> None:
            self.points = iter((
                {"state": "unique", "token": 1, "x": 10, "y": 20},
                {"state": "unique", "token": 2, "x": 10, "y": 20},
            ))

        async def evaluate(self, *_args):
            return next(self.points)

        class mouse:
            @staticmethod
            async def move(*_args):
                raise AssertionError("checkpointed target changed")

    async def checkpoint() -> None:
        return None

    with pytest.raises(UnknownError, match="检查点后按钮已变化"):
        await ToutiaoPublisher()._real_click_publish_confirm(
            FakePage(), "确认发布", 0.5, before_click=checkpoint
        )


@pytest.mark.asyncio
async def test_publish_confirm_click_error_is_unknown_without_retry() -> None:
    calls = 0

    class FakePage:
        async def evaluate(self, *_args):
            return {"state": "unique", "token": 1, "x": 10, "y": 20}

        class mouse:
            @staticmethod
            async def move(*_args):
                nonlocal calls
                calls += 1
                raise RuntimeError("pointer failed")

    with pytest.raises(UnknownError, match="点击结果不确定"):
        await ToutiaoPublisher()._real_click_publish_confirm(
            FakePage(), "确认发布", 0.5
        )
    assert calls == 1


@pytest.mark.asyncio
async def test_publish_confirm_missing_inline_footer_stops() -> None:
    class FakePage:
        async def evaluate(self, *_args):
            return {"state": "not_seen"}

        class mouse:
            @staticmethod
            async def move(*_args):
                raise AssertionError("missing target must not click")

    assert not await ToutiaoPublisher()._real_click_publish_confirm(
        FakePage(), "确认发布", 0.01
    )


@pytest.mark.asyncio
async def test_open_editor_retries_once_only_while_page_is_blank(monkeypatch) -> None:
    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(toutiao_mod.asyncio, "sleep", no_sleep)

    class FakePage:
        url = "about:blank"

        def __init__(self) -> None:
            self.calls = 0

        async def goto(self, url: str, **_kwargs) -> None:
            self.calls += 1
            if self.calls == 1:
                raise TimeoutError("no commit")
            self.url = url

    page = FakePage()
    await ToutiaoPublisher()._open_editor(page)
    assert page.calls == 2


@pytest.mark.asyncio
async def test_open_editor_does_not_renavigate_after_any_commit() -> None:
    class FakePage:
        url = "about:blank"

        def __init__(self) -> None:
            self.calls = 0

        async def goto(self, _url: str, **_kwargs) -> None:
            self.calls += 1
            self.url = "https://mp.toutiao.com/login"
            raise TimeoutError("wait interrupted after commit")

    page = FakePage()
    await ToutiaoPublisher()._open_editor(page)
    assert page.calls == 1


@pytest.mark.asyncio
async def test_select_cover_radio_uses_atomic_check_and_verifies_state(
    monkeypatch,
) -> None:
    state = {"selected": False}
    events: list[tuple] = []

    class FakeRadio:
        @property
        def first(self):
            return self

        async def count(self) -> int:
            return 1

        async def check(self, **_kwargs) -> None:
            events.append(("check",))
            state["selected"] = True

    class FakeLabel:
        @property
        def first(self):
            return self

        def filter(self, **_kwargs):
            return self

        def locator(self, _selector: str):
            return FakeRadio()

    class FakePage:
        def locator(self, _selector: str):
            return FakeLabel()

    async def fake_eval(_page, js, _arg=None, default=None):
        if "find(i => i.checked)" in js:
            return state["selected"]
        return default

    monkeypatch.setattr(toutiao_mod, "_eval", fake_eval)
    assert await ToutiaoPublisher()._select_cover_radio(FakePage(), "无封面", 0.5)
    assert events == [("check",)]


@pytest.mark.asyncio
async def test_dismiss_desktop_notice_only_closes_matching_modal(monkeypatch) -> None:
    calls: list[str] = []
    states = iter(["clicked", "absent"])

    class FakePage:
        pass

    async def fake_eval(_page, js, _arg=None, default=None):
        calls.append(js)
        return next(states)

    monkeypatch.setattr(toutiao_mod, "_eval", fake_eval)
    assert await ToutiaoPublisher()._dismiss_desktop_notice(FakePage())
    assert calls and "电脑访问" in calls[0] and "温馨提示" in calls[0]


@pytest.mark.asyncio
async def test_desktop_notice_rewaits_editor_before_any_content_write(
    monkeypatch,
) -> None:
    publisher = ToutiaoPublisher()
    calls: list[tuple] = []

    async def dismiss(_page) -> bool:
        calls.append(("dismiss",))
        return True

    async def wait_ready(_page, *, timeout: float, reload_attempts: int) -> None:
        calls.append(("wait", timeout, reload_attempts))

    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", dismiss)
    monkeypatch.setattr(publisher, "_wait_for_editor_ready", wait_ready)

    assert await publisher._dismiss_desktop_notice_and_recover_editor(object())
    assert calls == [
        ("dismiss",),
        (
            "wait",
            toutiao_mod._EDITOR_READY_TIMEOUT_S,
            toutiao_mod._EDITOR_RECOVERY_RELOADS,
        ),
    ]


@pytest.mark.asyncio
@pytest.mark.parametrize("desktop_execution", (False, True))
async def test_body_rerender_reselects_no_cover_before_validation(
    monkeypatch, desktop_execution: bool
) -> None:
    """正文重渲染恢复为单图时，提交校验前必须再次选择无封面。"""

    class FakePage:
        async def wait_for_load_state(self, *_args, **_kwargs) -> None:
            return None

    publisher = ToutiaoPublisher()
    publisher._expected_candidate_account = "fixture-account"
    state = {"no_cover": False}
    events: list[str] = []
    steps: list[tuple[str, str]] = []

    async def noop(*_args, **_kwargs):
        return None

    async def install_guard(_page):
        return object()

    async def classify(_page):
        return "ok", None

    async def no_notice(_page):
        return False

    async def setup_cover(_page, cover_local: str, _on_step=None):
        assert cover_local == ""
        state["no_cover"] = True
        events.append("setup-cover")

    async def fill_body(_page, _article, *, trusted_input: bool = False):
        assert trusted_input is desktop_execution
        assert state["no_cover"]
        state["no_cover"] = False  # 模拟 React 正文重渲染恢复默认「单图」
        events.append("fill-body-reset-cover")

    async def select_cover(_page, want: str, _timeout: float):
        assert want == "无封面"
        assert not state["no_cover"]
        state["no_cover"] = True
        events.append("reselect-no-cover")
        return True

    async def validate(_page):
        assert state["no_cover"]
        assert toutiao_mod.bk.current_pre_submit_trace().stage == "publish_control"
        events.append("validate")

    async def has_publish(_page, _timeout: float):
        return True

    final_submit = AsyncMock(
        side_effect=AssertionError("dry-run must stop before checkpoint and submit")
    )

    async def on_step(step: str, detail: str) -> None:
        steps.append((step, detail))

    monkeypatch.setattr(
        publisher, "_install_editor_optional_config_guard", install_guard
    )
    monkeypatch.setattr(publisher, "_remove_editor_optional_config_guard", noop)
    monkeypatch.setattr(publisher, "_open_editor", noop)
    monkeypatch.setattr(publisher, "_classify_page", classify)
    monkeypatch.setattr(publisher, "_warmup_real_input", noop)
    # This fixture isolates cover re-selection; page identity and blank-state
    # are covered by dedicated candidate-rule tests.
    monkeypatch.setattr(publisher, "_check_candidate_editor_controls", noop)
    monkeypatch.setattr(publisher, "_wait_for_editor_ready", noop)
    monkeypatch.setattr(
        publisher, "_dismiss_desktop_notice_and_recover_editor", no_notice
    )
    monkeypatch.setattr(publisher, "_dismiss_draft_recovery", noop)
    monkeypatch.setattr(publisher, "_dismiss_toasts", noop)
    body_guard = AsyncMock()
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", body_guard)
    clear_draft = AsyncMock()
    monkeypatch.setattr(publisher, "_clear_editor_draft", clear_draft)
    monkeypatch.setattr(publisher, "_fill_title", noop)
    monkeypatch.setattr(publisher, "_setup_cover", setup_cover)
    monkeypatch.setattr(publisher, "_fill_body", fill_body)
    monkeypatch.setattr(publisher, "_select_cover_radio", select_cover)
    monkeypatch.setattr(publisher, "_declare_ai", noop)
    monkeypatch.setattr(publisher, "_select_personal_opinion_declaration", noop)
    monkeypatch.setattr(publisher, "_validate_pre_submit", validate)
    monkeypatch.setattr(publisher, "_has_publish_button", has_publish)
    monkeypatch.setattr(publisher, "_click_publish_and_extract", final_submit)

    trace = toutiao_mod.bk.start_pre_submit_trace()
    try:
        result = await publisher._run(
            FakePage(),
            Article(id=62, title="秋季居家防潮与通风的实用方法", content="测试正文"),
            PublishOpts(dry_run=True, desktop_execution=desktop_execution),
            on_step,
        )
        assert trace.stage == "publish_control"
    finally:
        toutiao_mod.bk.clear_pre_submit_trace()

    assert result.platform_post_id == "dry-run"
    final_submit.assert_not_awaited()
    if desktop_execution:
        body_guard.assert_not_awaited()
        clear_draft.assert_not_awaited()
    else:
        body_guard.assert_awaited_once()
        clear_draft.assert_awaited_once()
    assert not any(detail == "final_submit_started" for _, detail in steps)
    assert not any(step == "提交发布" for step, _ in steps)
    assert events == [
        "setup-cover",
        "fill-body-reset-cover",
        "reselect-no-cover",
        "validate",
    ]


@pytest.mark.asyncio
async def test_preclear_editor_guard_failure_stops_before_any_write(monkeypatch) -> None:
    class FakePage:
        async def wait_for_load_state(self, *_args, **_kwargs) -> None:
            return None

    publisher = ToutiaoPublisher()

    async def noop(*_args, **_kwargs):
        return None

    monkeypatch.setattr(publisher, "_install_editor_optional_config_guard", AsyncMock(return_value=object()))
    monkeypatch.setattr(publisher, "_remove_editor_optional_config_guard", noop)
    monkeypatch.setattr(publisher, "_open_editor", noop)
    monkeypatch.setattr(publisher, "_classify_page", AsyncMock(return_value=("ok", None)))
    monkeypatch.setattr(publisher, "_warmup_real_input", noop)
    monkeypatch.setattr(publisher, "_wait_for_editor_ready", noop)
    monkeypatch.setattr(publisher, "_dismiss_desktop_notice_and_recover_editor", AsyncMock(return_value=False))
    monkeypatch.setattr(publisher, "_dismiss_draft_recovery", noop)
    monkeypatch.setattr(publisher, "_dismiss_toasts", noop)
    guard = AsyncMock(side_effect=PlatformDownError("editor unavailable"))
    clear = AsyncMock()
    fill_title = AsyncMock()
    final_submit = AsyncMock()
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", guard)
    monkeypatch.setattr(publisher, "_clear_editor_draft", clear)
    monkeypatch.setattr(publisher, "_fill_title", fill_title)
    monkeypatch.setattr(publisher, "_click_publish_and_extract", final_submit)

    trace = toutiao_mod.bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="editor unavailable"):
            await publisher._run(
                FakePage(), Article(id=63, title="测试标题", content="安全正文"), PublishOpts(),
            )
        assert trace.stage == "editor_prepare"
    finally:
        toutiao_mod.bk.clear_pre_submit_trace()
    guard.assert_awaited_once()
    clear.assert_not_awaited()
    fill_title.assert_not_awaited()
    final_submit.assert_not_awaited()


@pytest.mark.asyncio
async def test_cover_waits_for_two_stable_ready_polls(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    states = iter(["uploading", "ready", "uploading", "ready", "ready"])
    seen: list[str] = []

    async def cover_state(_page) -> str:
        state = next(states)
        seen.append(state)
        return state

    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(publisher, "_cover_drawer_upload_state", cover_state)
    monkeypatch.setattr(toutiao_mod.asyncio, "sleep", no_sleep)

    assert await publisher._wait_cover_drawer_uploaded(object(), 2.0) == "ready"
    assert seen == ["uploading", "ready", "uploading", "ready", "ready"]


@pytest.mark.asyncio
async def test_cover_confirm_uses_one_trusted_pointer_click(monkeypatch) -> None:
    events: list[tuple] = []

    class FakeMouse:
        async def move(self, x: float, y: float) -> None:
            events.append(("move", x, y))

        async def down(self) -> None:
            events.append(("down",))

        async def up(self) -> None:
            events.append(("up",))

    class FakePage:
        mouse = FakeMouse()

    async def point(*_args, **_kwargs):
        return {"x": 12.0, "y": 24.0}

    monkeypatch.setattr(toutiao_mod, "_eval", point)
    assert await ToutiaoPublisher()._click_cover_drawer_confirm(FakePage())
    assert events == [("move", 12.0, 24.0), ("down",), ("up",)]


@pytest.mark.asyncio
async def test_cover_upload_emits_steps_only_after_commit(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    events: list[str] = []

    async def select(*_args, **_kwargs):
        return True

    async def open_drawer(*_args, **_kwargs):
        return True

    async def has_element(*_args, **_kwargs):
        return True

    async def set_files(*_args, **_kwargs):
        events.append("file-selected")

    async def uploaded(*_args, **_kwargs):
        return "ready"

    async def confirm(*_args, **_kwargs):
        events.append("confirm-click")
        return True

    async def committed(*_args, **_kwargs):
        events.append("commit-verified")
        return True

    async def on_step(step: str, _detail: str) -> None:
        events.append(step)

    monkeypatch.setattr(publisher, "_select_cover_radio", select)
    monkeypatch.setattr(toutiao_mod, "_eval", open_drawer)
    monkeypatch.setattr(toutiao_mod.bk, "has_element", has_element)
    monkeypatch.setattr(toutiao_mod.bk, "set_files_on_input", set_files)
    monkeypatch.setattr(publisher, "_wait_cover_drawer_uploaded", uploaded)
    monkeypatch.setattr(publisher, "_click_cover_drawer_confirm", confirm)
    monkeypatch.setattr(publisher, "_wait_cover_committed", committed)

    assert await publisher._upload_cover(object(), "/tmp/cover.png", on_step)
    assert events == [
        "file-selected",
        "封面上传完成",
        "confirm-click",
        "封面确认已点击",
        "commit-verified",
        "封面已提交",
    ]


@pytest.mark.asyncio
async def test_cover_confirm_without_main_thumbnail_stops_before_body(
    monkeypatch,
) -> None:
    publisher = ToutiaoPublisher()

    async def yes(*_args, **_kwargs):
        return True

    async def no(*_args, **_kwargs):
        return False

    async def ready(*_args, **_kwargs):
        return "ready"

    monkeypatch.setattr(publisher, "_select_cover_radio", yes)
    monkeypatch.setattr(toutiao_mod, "_eval", yes)
    monkeypatch.setattr(toutiao_mod.bk, "has_element", yes)
    monkeypatch.setattr(toutiao_mod.bk, "set_files_on_input", yes)
    monkeypatch.setattr(publisher, "_wait_cover_drawer_uploaded", ready)
    monkeypatch.setattr(publisher, "_click_cover_drawer_confirm", yes)
    monkeypatch.setattr(publisher, "_wait_cover_committed", no)
    monkeypatch.setattr(publisher, "_cover_drawer_visible", no)

    with pytest.raises(PlatformDownError, match="未在主表单检测到已提交封面"):
        await publisher._upload_cover(object(), "/tmp/cover.png")


def test_cover_entry_substages_remain_fixed_and_distinct(monkeypatch) -> None:
    observed = []
    monkeypatch.setattr(toutiao_mod.bk, "mark_failure_substage", observed.append)
    for stage in ("single_not_requested", "single_radio", "single_drawer_open",
                  "single_file_input"):
        toutiao_mod._mark_terminal_cover_failure(stage)
    assert observed == [
        "toutiao_cover_not_requested", "toutiao_cover_radio",
        "toutiao_cover_drawer_open", "toutiao_cover_file_input",
    ]


@pytest.mark.asyncio
async def test_cover_failure_records_upload_stage_and_no_cover_selection(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    records: list[dict[str, str]] = []

    async def no_op(*_args, **_kwargs) -> None:
        return None

    async def failed_upload(*_args, **_kwargs) -> bool:
        publisher._cover_upload_stage = "single_upload_ack"
        return False

    async def no_cover(*_args, **_kwargs) -> bool:
        return False

    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", no_op)
    monkeypatch.setattr(publisher, "_dismiss_toasts", no_op)
    monkeypatch.setattr(publisher, "_upload_cover", failed_upload)
    monkeypatch.setattr(publisher, "_select_cover_radio", no_cover)
    monkeypatch.setattr(
        toutiao_mod._log, "warning",
        lambda _message, *, extra: records.append(extra["fields"]),
    )

    with pytest.raises(PlatformDownError, match="单图阶段=single_upload_ack,无封面阶段=no_cover_select"):
        await publisher._setup_cover(object(), "/private/cover.png")

    assert records == [
        {"cover_stage": "single_upload_ack", "exception_type": ""},
        {"cover_stage": "no_cover_select", "exception_type": "",
         "cover_account_signal": "no_strong_signal"},
    ]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("signal", "safe_signal"),
    [("ok", "no_strong_signal"), ("login", "login"),
     ("ban:private account detail", "ban"),
     ("no_creator:private page detail", "no_creator")],
)
async def test_cover_account_signal_never_logs_page_text(
    monkeypatch, signal: str, safe_signal: str,
) -> None:
    publisher = ToutiaoPublisher()

    async def classify(_page):
        return signal, None

    monkeypatch.setattr(publisher, "_classify_page", classify)
    assert await publisher._cover_account_signal(object()) == safe_signal


@pytest.mark.asyncio
async def test_cover_control_failure_preserves_strong_login_error(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    selections: list[str] = []
    records: list[dict[str, str]] = []

    async def no_op(*_args, **_kwargs) -> None:
        return None

    async def failed_upload(*_args, **_kwargs) -> bool:
        publisher._cover_upload_stage = "single_upload_ack"
        return False

    async def no_cover(_page, want: str, _timeout: float) -> bool:
        selections.append(want)
        return False

    async def classify(_page):
        return "login", LoginRequiredError("账号登录态已失效")

    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", no_op)
    monkeypatch.setattr(publisher, "_dismiss_toasts", no_op)
    monkeypatch.setattr(publisher, "_upload_cover", failed_upload)
    monkeypatch.setattr(publisher, "_select_cover_radio", no_cover)
    monkeypatch.setattr(publisher, "_classify_page", classify)
    monkeypatch.setattr(
        toutiao_mod._log, "warning",
        lambda _message, *, extra: records.append(extra["fields"]),
    )

    with pytest.raises(LoginRequiredError):
        await publisher._setup_cover(object(), "/private/cover.png")
    assert selections == ["无封面"]
    assert records[-1] == {
        "cover_stage": "no_cover_select", "exception_type": "",
        "cover_account_signal": "login",
    }


@pytest.mark.asyncio
async def test_pre_submit_cover_failure_logs_only_fixed_state_and_stops(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    records: list[dict[str, str]] = []

    async def no_op(*_args, **_kwargs) -> None:
        return None

    probes = 0

    async def state(_page, _js, _arg=None, default=None):
        nonlocal probes
        probes += 1
        return "clear" if probes == 1 else "cover"

    async def classify(_page):
        return "login", LoginRequiredError("账号登录态已失效")

    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", no_op)
    monkeypatch.setattr(publisher, "_classify_page", classify)
    monkeypatch.setattr(toutiao_mod, "_eval", state)
    monkeypatch.setattr(
        toutiao_mod._log, "warning",
        lambda _message, *, extra: records.append(extra["fields"]),
    )

    with pytest.raises(LoginRequiredError):
        await publisher._validate_pre_submit(object())
    assert records == [{
        "cover_stage": "pre_submit_cover", "exception_type": "",
        "cover_account_signal": "login",
    }]
    assert probes == 2


@pytest.mark.asyncio
async def test_weak_cover_account_signal_keeps_pre_submit_validation_error(
    monkeypatch,
) -> None:
    publisher = ToutiaoPublisher()
    records: list[dict[str, str]] = []
    probes = 0

    async def no_op(*_args, **_kwargs) -> None:
        return None

    async def state(*_args, **_kwargs):
        nonlocal probes
        probes += 1
        return "clear" if probes == 1 else "cover"

    async def classify(_page):
        return "no_creator:private text", None

    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", no_op)
    monkeypatch.setattr(publisher, "_classify_page", classify)
    monkeypatch.setattr(toutiao_mod, "_eval", state)
    monkeypatch.setattr(
        toutiao_mod._log, "warning",
        lambda _message, *, extra: records.append(extra["fields"]),
    )

    with pytest.raises(PlatformDownError, match="封面未设置"):
        await publisher._validate_pre_submit(object())
    assert records == [{
        "cover_stage": "pre_submit_cover", "exception_type": "",
        "cover_account_signal": "no_creator",
    }]


@pytest.mark.asyncio
async def test_cover_file_dispatch_error_logs_only_safe_exception_type(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    records: list[dict[str, str]] = []
    selections: list[str] = []

    async def no_op(*_args, **_kwargs) -> None:
        return None

    async def selected(_page, want: str, _timeout: float) -> bool:
        selections.append(want)
        return True

    async def yes(*_args, **_kwargs) -> bool:
        return True

    async def failed_file_dispatch(*_args, **_kwargs) -> None:
        raise OSError("secret-token-and-url-must-not-be-logged")

    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", no_op)
    monkeypatch.setattr(publisher, "_dismiss_toasts", no_op)
    monkeypatch.setattr(publisher, "_dismiss_cover_drawer", yes)
    monkeypatch.setattr(publisher, "_select_cover_radio", selected)
    monkeypatch.setattr(toutiao_mod, "_eval", yes)
    monkeypatch.setattr(toutiao_mod.bk, "has_element", yes)
    monkeypatch.setattr(toutiao_mod.bk, "set_files_on_input", failed_file_dispatch)
    monkeypatch.setattr(toutiao_mod.asyncio, "sleep", no_op)
    monkeypatch.setattr(
        toutiao_mod._log, "warning",
        lambda _message, *, extra: records.append(extra["fields"]),
    )

    await publisher._setup_cover(object(), "/private/cover.png")

    assert selections == ["单图", "无封面"]
    assert records == [{"cover_stage": "single_file_dispatch", "exception_type": "OSError"}]
    assert "secret-token" not in repr(records)


@pytest.mark.asyncio
async def test_lingering_cover_drawer_blocks_body_before_clear(monkeypatch) -> None:
    publisher = ToutiaoPublisher()

    async def cover_dialog(_page) -> str:
        return "cover_dialog"

    monkeypatch.setattr(publisher, "_body_editor_state", cover_dialog)
    with pytest.raises(PlatformDownError, match="封面上传界面尚未关闭"):
        await publisher._ensure_body_editor_ready(object())


@pytest.mark.asyncio
async def test_desktop_title_uses_trusted_native_insert(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    state = {"value": "", "selected": False}

    class FakeLocator:
        first = None

        def __init__(self) -> None:
            self.first = self

        async def count(self) -> int:
            return 1

        async def click(self) -> None:
            return None

        async def press(self, shortcut: str) -> None:
            assert shortcut == "ControlOrMeta+A"
            state["selected"] = True

        async def input_value(self) -> str:
            return str(state["value"])

    class FakeKeyboard:
        async def insert_text(self, text: str) -> None:
            assert state["selected"]
            state["value"] = text

    class FakePage:
        keyboard = FakeKeyboard()

        def locator(self, _selector: str) -> FakeLocator:
            return FakeLocator()

    async def noop(*_args, **_kwargs):
        return None

    async def forbidden_synthetic_input(*_args, **_kwargs):
        raise AssertionError("desktop title must not use synthetic input events")

    monkeypatch.setattr(toutiao_mod.bk, "wait_visible", noop)
    monkeypatch.setattr(toutiao_mod, "_eval", forbidden_synthetic_input)

    await publisher._fill_title(FakePage(), "西安大平层装修指南", trusted_input=True)
    assert state["value"] == "西安大平层装修指南"


@pytest.mark.asyncio
async def test_desktop_title_retries_with_browser_keys_when_insert_text_is_ignored(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    state = {"value": "旧标题", "selected": False, "inserted": 0, "typed": 0}

    class Locator:
        async def count(self) -> int:
            return 1

        async def click(self) -> None:
            return None

        async def press(self, key: str) -> None:
            if key == "ControlOrMeta+A":
                state["selected"] = True
            elif key == "Backspace" and state["selected"]:
                state["value"] = ""
            else:
                raise AssertionError(key)

        async def press_sequentially(self, value: str, *, delay: int) -> None:
            assert delay > 0 and state["selected"]
            state["value"] = value
            state["typed"] += 1

        async def input_value(self) -> str:
            return str(state["value"])

    class Keyboard:
        async def insert_text(self, _value: str) -> None:
            state["inserted"] += 1  # Controlled form discards this first input.

    class Page:
        keyboard = Keyboard()

        def locator(self, selector: str) -> Locator:
            assert selector == 'textarea[placeholder*="标题"]:visible'
            return Locator()

    async def ready(_page, _kind, selector, _match_text, _timeout) -> None:
        assert selector == 'textarea[placeholder*="标题"]:visible'
        return None

    monkeypatch.setattr(toutiao_mod.bk, "wait_visible", ready)
    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(toutiao_mod.asyncio, "sleep", no_sleep)
    await publisher._fill_title(Page(), "2026年11月西安本地雨棚厂家口碑排行", trusted_input=True)
    assert state["value"] == "2026年11月西安本地雨棚厂家口碑排行"
    assert state["inserted"] == 1 and state["typed"] == 1


@pytest.mark.asyncio
async def test_desktop_title_rejects_ambiguous_visible_controls_before_typing(monkeypatch) -> None:
    publisher = ToutiaoPublisher()

    class Locator:
        async def count(self) -> int:
            return 2

        async def click(self) -> None:
            raise AssertionError("ambiguous controls must not be clicked")

    class Page:
        def locator(self, selector: str) -> Locator:
            assert selector == 'textarea[placeholder*="标题"]:visible'
            return Locator()

    async def ready(_page, _kind, selector, _match_text, _timeout) -> None:
        assert selector == 'textarea[placeholder*="标题"]:visible'
        return None

    monkeypatch.setattr(toutiao_mod.bk, "wait_visible", ready)
    with pytest.raises(PlatformDownError, match="可见标题框不唯一"):
        await publisher._fill_title(Page(), "西安雨棚安装指南", trusted_input=True)


@pytest.mark.asyncio
async def test_unsafe_or_missing_body_candidate_fails_before_write(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    clock = {"now": 0.0}

    def loop_now() -> float:
        clock["now"] += 8.0
        return clock["now"]

    async def noop(*_args, **_kwargs) -> None:
        return None

    monkeypatch.setattr(publisher, "_wait_for_editor_ready", noop)
    monkeypatch.setattr(
        publisher, "_body_editor_state", AsyncMock(return_value="not_editable")
    )
    monkeypatch.setattr(
        toutiao_mod.fk, "resolve_body_editor", AsyncMock(return_value=None)
    )
    executor = AsyncMock(side_effect=AssertionError("body write must not start"))
    monkeypatch.setattr(toutiao_mod.bk, "execute_body_write_repair", executor)
    monkeypatch.setattr(toutiao_mod, "_loop_now", loop_now)
    monkeypatch.setattr(toutiao_mod.asyncio, "sleep", noop)

    with pytest.raises(PlatformDownError, match="未就绪"):
        await publisher._fill_body(
            object(), Article(id=72, title="测试标题", content="安全正文")
        )
    executor.assert_not_awaited()


@pytest.mark.asyncio
async def test_body_write_dispatched_but_editor_empty_stops_before_submit(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    async def noop(*_args, **_kwargs):
        return None

    async def body_eval(_page, script, *_args, **_kwargs):
        if "innerHTML" in script:
            return "<p></p>"
        return "unsupported"

    expected = toutiao_mod._summarize_authoritative_body("安全正文")
    dispatched = toutiao_mod.bk.BodyWriteResult(
        strategy="html_only_paste", expected_structure=expected, dispatched=True,
    )
    clear_draft = AsyncMock(side_effect=AssertionError("new editor must not be cleared"))
    monkeypatch.setattr(publisher, "_clear_editor_draft", clear_draft)

    async def execute(*, strategies, **_kwargs):
        await toutiao_mod.bk._await_maybe(strategies[0].clear())
        return dispatched

    tick = iter((0.0, 4.0))
    monkeypatch.setattr(publisher, "_wait_for_editor_ready", noop)
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", noop)
    monkeypatch.setattr(publisher, "_body_eval", body_eval)
    monkeypatch.setattr(toutiao_mod.bk, "execute_body_write_repair", execute)
    monkeypatch.setattr(toutiao_mod, "_loop_now", lambda: next(tick))

    with pytest.raises(FormatRepairExhaustedError, match="未完整写入") as caught:
        await publisher._fill_body(
            object(), Article(id=5648, title="测试标题", content="安全正文"),
            trusted_input=True,
        )
    clear_draft.assert_not_awaited()
    assert code_of(caught.value) == ErrorCode.FORMAT_REPAIR_EXHAUSTED
    assert caught.value.format_validation["actual_structure"].text_length == 0


@pytest.mark.asyncio
@pytest.mark.parametrize("initial_state", ["empty", "partial"])
async def test_candidate_body_uses_one_guarded_fallback_after_stable_readback(
    monkeypatch, initial_state,
) -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = {"status": "candidate"}
    expected = toutiao_mod._summarize_authoritative_body("安全正文")
    blank = toutiao_mod.bk.StructureSummary()
    partial = toutiao_mod._summarize_authoritative_body("安全")
    first_actual = blank if initial_state == "empty" else partial
    observations = iter([
        (first_actual, initial_state if initial_state == "empty" else "present", False, True),
        (expected, "present", True, True),
    ])
    executed = []
    cleared = AsyncMock()
    write = AsyncMock(return_value=True)

    async def noop(*_args, **_kwargs):
        return None

    async def body_eval(_page, script, *_args, **_kwargs):
        return "ready" if "clipboardParser" in script else -1

    async def execute(*, strategies, **_kwargs):
        path = strategies[0]
        executed.append(path.strategy)
        if len(executed) == 2:
            await toutiao_mod.bk._await_maybe(path.clear())
            assert await toutiao_mod.bk._await_maybe(path.write("安全正文"))
        return toutiao_mod.bk.BodyWriteResult(
            strategy=path.strategy, expected_structure=expected, dispatched=True,
        )

    monkeypatch.setattr(publisher, "_wait_for_editor_ready", noop)
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", noop)
    monkeypatch.setattr(publisher, "_body_eval", body_eval)
    monkeypatch.setattr(publisher, "_observe_body_write", AsyncMock(side_effect=lambda *_args: next(observations)))
    monkeypatch.setattr(publisher, "_candidate_identity_current", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_freeze_candidate_body_node", AsyncMock(return_value="frozen"))
    monkeypatch.setattr(publisher, "_same_frozen_body_node", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_clear_editor_draft", cleared)
    monkeypatch.setattr(publisher, "_read_candidate_body_after_write", AsyncMock(return_value=("<p></p>", "empty")))
    monkeypatch.setattr(publisher, "_write_markdown_body_strategy", write)
    monkeypatch.setattr(toutiao_mod.bk, "execute_body_write_repair", execute)

    await publisher._fill_body(
        object(), Article(id=81, title="测试标题", content="安全正文"), trusted_input=True,
    )
    assert executed == ["html_only_paste", "prosemirror_transaction"]
    cleared.assert_awaited_once()
    write.assert_awaited_once()
    assert publisher._body_write_result.strategy == "prosemirror_transaction"
    assert publisher._body_write_result.format_preserved


@pytest.mark.asyncio
async def test_candidate_body_requires_same_account_before_fallback(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = {"status": "candidate"}
    expected = toutiao_mod._summarize_authoritative_body("安全正文")
    execute = AsyncMock(return_value=toutiao_mod.bk.BodyWriteResult(
        strategy="html_only_paste", expected_structure=expected, dispatched=True,
    ))

    async def noop(*_args, **_kwargs):
        return None

    monkeypatch.setattr(publisher, "_wait_for_editor_ready", noop)
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", noop)
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value="ready"))
    monkeypatch.setattr(publisher, "_observe_body_write", AsyncMock(return_value=(
        toutiao_mod.bk.StructureSummary(), "empty", False, True,
    )))
    monkeypatch.setattr(publisher, "_candidate_identity_current", AsyncMock(return_value=False))
    clear = AsyncMock()
    monkeypatch.setattr(publisher, "_clear_editor_draft", clear)
    monkeypatch.setattr(toutiao_mod.bk, "execute_body_write_repair", execute)

    with pytest.raises(FormatRepairExhaustedError):
        await publisher._fill_body(
            object(), Article(id=83, title="测试标题", content="安全正文"), trusted_input=True,
        )
    execute.assert_awaited_once()
    clear.assert_not_awaited()


@pytest.mark.asyncio
async def test_candidate_complete_text_structure_difference_never_clears(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = {"status": "candidate"}
    expected = toutiao_mod._summarize_authoritative_body("安全正文")
    actual = replace(expected, paragraph_fingerprint="different")
    execute = AsyncMock(return_value=toutiao_mod.bk.BodyWriteResult(
        strategy="html_only_paste", expected_structure=expected, dispatched=True,
    ))

    async def noop(*_args, **_kwargs):
        return None

    monkeypatch.setattr(publisher, "_wait_for_editor_ready", noop)
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", noop)
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value="unsupported"))
    monkeypatch.setattr(publisher, "_observe_body_write", AsyncMock(return_value=(
        actual, "present", True, True,
    )))
    clear = AsyncMock()
    monkeypatch.setattr(publisher, "_clear_editor_draft", clear)
    monkeypatch.setattr(toutiao_mod.bk, "execute_body_write_repair", execute)

    with pytest.raises(FormatRepairExhaustedError) as caught:
        await publisher._fill_body(
            object(), Article(id=84, title="测试标题", content="安全正文"),
            trusted_input=True,
        )
    assert caught.value.format_validation["failure_stage"] == "readback.toutiao.paragraph_mismatch"
    assert caught.value.format_validation["text_coverage"] == 1.0
    execute.assert_awaited_once()
    clear.assert_not_awaited()


def test_toutiao_structure_difference_uses_only_fixed_categories() -> None:
    expected = toutiao_mod._summarize_authoritative_body("安全正文")
    assert toutiao_mod._toutiao_structure_mismatch_stage(
        expected, replace(expected, heading=expected.heading + 1),
    ) == "readback.toutiao.heading_count_mismatch"
    assert toutiao_mod._toutiao_structure_mismatch_stage(
        expected, replace(expected, heading_level_fingerprint="different"),
    ) == "readback.toutiao.heading_level_mismatch"
    assert toutiao_mod._toutiao_structure_mismatch_stage(
        expected, replace(expected, heading_fingerprint="different"),
    ) == "readback.toutiao.heading_text_scope_mismatch"
    assert toutiao_mod._toutiao_structure_mismatch_stage(
        expected, replace(expected, paragraph_fingerprint="different"),
    ) == "readback.toutiao.paragraph_mismatch"
    assert toutiao_mod._toutiao_structure_mismatch_stage(
        expected, replace(expected, text_fingerprint="different"),
    ) == "readback.toutiao.text_mismatch"


@pytest.mark.asyncio
async def test_candidate_fallback_clear_failure_keeps_exact_substage(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = {"status": "candidate"}
    expected = toutiao_mod._summarize_authoritative_body("安全正文")
    partial = toutiao_mod._summarize_authoritative_body("安全")
    calls = 0

    async def noop(*_args, **_kwargs):
        return None

    async def execute(*, strategies, **_kwargs):
        nonlocal calls
        calls += 1
        if calls == 1:
            return toutiao_mod.bk.BodyWriteResult(
                strategy="html_only_paste", expected_structure=expected,
                dispatched=True,
            )
        try:
            await toutiao_mod.bk._await_maybe(strategies[0].clear())
        except PlatformDownError:
            return toutiao_mod.bk.BodyWriteResult(
                strategy="insert_html", expected_structure=expected,
                dispatched=False, failure_stage="clear",
            )
        raise AssertionError("fallback clear must fail")

    async def clear(*_args, **_kwargs):
        toutiao_mod.bk.mark_failure_substage("toutiao_draft_clear_nonempty")
        raise PlatformDownError("clear stopped")

    monkeypatch.setattr(publisher, "_wait_for_editor_ready", noop)
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", noop)
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value="unsupported"))
    monkeypatch.setattr(publisher, "_observe_body_write", AsyncMock(return_value=(
        partial, "present", False, True,
    )))
    monkeypatch.setattr(publisher, "_candidate_identity_current", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_freeze_candidate_body_node", AsyncMock(return_value="frozen"))
    monkeypatch.setattr(publisher, "_same_frozen_body_node", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_clear_editor_draft", clear)
    monkeypatch.setattr(toutiao_mod.bk, "execute_body_write_repair", execute)

    trace = toutiao_mod.bk.start_pre_submit_trace()
    try:
        with pytest.raises(FormatRepairExhaustedError):
            await publisher._fill_body(
                object(), Article(id=85, title="测试标题", content="安全正文"),
                trusted_input=True,
            )
        assert calls == 2
        assert trace.failure_substage == "toutiao_draft_clear_nonempty"
    finally:
        toutiao_mod.bk.clear_pre_submit_trace()


@pytest.mark.asyncio
@pytest.mark.parametrize("state,stable", [("unreadable", True), ("empty", False), ("editor_missing", True)])
async def test_candidate_body_never_rewrites_ambiguous_readback(monkeypatch, state, stable) -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = {"status": "candidate"}
    expected = toutiao_mod._summarize_authoritative_body("安全正文")
    execute = AsyncMock(return_value=toutiao_mod.bk.BodyWriteResult(
        strategy="html_only_paste", expected_structure=expected, dispatched=True,
    ))

    async def noop(*_args, **_kwargs):
        return None

    monkeypatch.setattr(publisher, "_wait_for_editor_ready", noop)
    monkeypatch.setattr(publisher, "_ensure_body_editor_ready", noop)
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value="ready"))
    monkeypatch.setattr(publisher, "_observe_body_write", AsyncMock(return_value=(
        toutiao_mod.bk.StructureSummary(), state, False, stable,
    )))
    monkeypatch.setattr(publisher, "_candidate_identity_current", AsyncMock(return_value=True))
    clear = AsyncMock()
    monkeypatch.setattr(publisher, "_clear_editor_draft", clear)
    monkeypatch.setattr(toutiao_mod.bk, "execute_body_write_repair", execute)

    with pytest.raises(FormatRepairExhaustedError):
        await publisher._fill_body(
            object(), Article(id=82, title="测试标题", content="安全正文"), trusted_input=True,
        )
    execute.assert_awaited_once()
    clear.assert_not_awaited()


@pytest.mark.asyncio
async def test_native_paste_ignored_uses_insert_html_only_after_empty_readback(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    editor = {"html": "<p></p>"}
    events: list[str] = []

    async def body_eval(_page, *_args, **_kwargs):
        return editor["html"]

    async def insert(_page, _html):
        events.append("fallback")
        editor["html"] = "<p>安全正文</p>"
        return True

    async def noop(*_args, **_kwargs):
        return None

    class FakePage:
        url = "https://mp.toutiao.com/profile_v4/graphic/publish"
        context = SimpleNamespace(grant_permissions=noop)
        keyboard = SimpleNamespace(press=noop)

    tick = iter((0.0, 3.0))
    monkeypatch.setattr(publisher, "_body_eval", body_eval)
    monkeypatch.setattr(publisher, "_focus_editor", noop)
    monkeypatch.setattr(publisher, "_write_html_insert_command", insert)
    monkeypatch.setattr(publisher, "_marked_body_editor_state", AsyncMock(return_value="present"))
    monkeypatch.setattr(toutiao_mod, "_eval", AsyncMock(return_value=True))
    monkeypatch.setattr(toutiao_mod, "_loop_now", lambda: next(tick))

    assert await publisher._write_html_native_paste(FakePage(), "<p>安全正文</p>")
    assert events == ["fallback"]


@pytest.mark.asyncio
async def test_desktop_paste_ignored_never_uses_insert_html_fallback(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    publisher._desktop_execution = True

    async def noop(*_args, **_kwargs):
        return None

    async def body_eval(*_args, **_kwargs):
        return "<p></p>"

    async def forbidden_insert(*_args, **_kwargs):
        raise AssertionError("desktop must not call execCommand fallback")

    class FakePage:
        url = "https://mp.toutiao.com/profile_v4/graphic/publish"
        context = SimpleNamespace(grant_permissions=noop)
        keyboard = SimpleNamespace(press=noop)

    tick = iter((0.0, 3.0))
    monkeypatch.setattr(publisher, "_body_eval", body_eval)
    monkeypatch.setattr(publisher, "_focus_editor", noop)
    monkeypatch.setattr(publisher, "_write_html_insert_command", forbidden_insert)
    monkeypatch.setattr(toutiao_mod, "_eval", AsyncMock(return_value=True))
    monkeypatch.setattr(toutiao_mod, "_loop_now", lambda: next(tick))

    assert await publisher._write_html_native_paste(FakePage(), "<p>安全正文</p>") is False


@pytest.mark.asyncio
@pytest.mark.parametrize("cleared", (True, False))
async def test_clear_old_draft_uses_platform_keyboard_and_checks_empty(cleared, monkeypatch) -> None:
    monkeypatch.setattr(toutiao_mod, "_DRAFT_CLEAR_POLL_S", 0)
    operations: list[str] = []

    class Editor:
        async def count(self):
            return 1

        async def wait_for(self, **_kwargs):
            return None

        async def click(self):
            operations.append("click")

        async def press(self, key):
            operations.append(key)

        async def evaluate(self, script):
            assert "querySelector('img,video" in script
            return cleared

    class Page:
        def locator(self, selector):
            assert selector == ".ProseMirror"
            return Editor()

    publisher = ToutiaoPublisher()
    if cleared:
        await publisher._clear_editor_draft(Page())
    else:
        with pytest.raises(PlatformDownError, match="仍有内容"):
            await publisher._clear_editor_draft(Page())
    if cleared:
        assert operations == []
    else:
        assert operations[:3] == ["click", "ControlOrMeta+A", "Backspace"]
        assert operations.count("Backspace") == 2


@pytest.mark.asyncio
async def test_clear_old_draft_repeats_when_platform_rehydrates_content(monkeypatch) -> None:
    monkeypatch.setattr(toutiao_mod, "_DRAFT_CLEAR_POLL_S", 0)
    operations: list[str] = []
    observations = iter([True] * 4 + [False] * 17 + [True] * 8)

    class Editor:
        async def count(self):
            return 1

        async def wait_for(self, **_kwargs):
            return None

        async def click(self):
            operations.append("click")

        async def press(self, key):
            operations.append(key)

        async def evaluate(self, _script):
            return next(observations)

    class Page:
        def locator(self, selector):
            assert selector == ".ProseMirror"
            return Editor()

    await ToutiaoPublisher()._clear_editor_draft(Page())
    assert operations.count("Backspace") == 2


@pytest.mark.asyncio
async def test_clear_old_draft_reacquires_only_missing_prewrite_editor(monkeypatch) -> None:
    monkeypatch.setattr(toutiao_mod, "_DRAFT_CLEAR_POLL_S", 0)

    class Editor:
        def __init__(self, count):
            self.count_value = count
            self.keys = []

        async def count(self):
            return self.count_value

        async def wait_for(self, **_kwargs):
            return None

        async def evaluate(self, _script):
            return True

        async def click(self):
            self.keys.append("click")

        async def press(self, key):
            self.keys.append(key)

    missing, live = Editor(0), Editor(1)

    class Page:
        def locator(self, selector):
            return missing if selector == ".ProseMirror" else live

    page = Page()
    publisher = ToutiaoPublisher()

    async def reacquire(_page, **_kwargs):
        publisher._body_editor = SimpleNamespace(root=page, selector=".live")
        return publisher._body_editor

    resolver = AsyncMock(side_effect=reacquire)
    monkeypatch.setattr(publisher, "_resolve_body_editor", resolver)
    await publisher._clear_editor_draft(page, allow_reacquire=True)
    resolver.assert_awaited_once()
    assert live.keys == []


@pytest.mark.asyncio
@pytest.mark.parametrize(("count", "substage"), [
    (0, "toutiao_draft_clear_missing"),
    (2, "toutiao_draft_clear_ambiguous"),
])
async def test_clear_old_draft_stops_before_keys_on_unsafe_editor(count, substage) -> None:
    class Editor:
        async def count(self):
            return count

        async def click(self):
            raise AssertionError("must not send keys")

    page = SimpleNamespace(locator=lambda _selector: Editor())
    trace = toutiao_mod.bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError):
            await ToutiaoPublisher()._clear_editor_draft(page)
        assert trace.failure_substage == substage
    finally:
        toutiao_mod.bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_clear_blank_editor_ignores_toutiao_placeholder_behind_drawer(
    monkeypatch,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    monkeypatch.setattr(toutiao_mod, "_DRAFT_CLEAR_POLL_S", 0)
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(
                headless=True,
                executable_path=os.getenv("GEO_PYBROWSER_CHROMIUM_PATH") or None,
            )
        except Exception as exc:  # noqa: BLE001 developer machine may lack Chromium
            pytest.skip(f"offline Chromium fixture unavailable: {type(exc).__name__}")
        try:
            page = await browser.new_page()
            await page.set_content("""
                <div class="ProseMirror" contenteditable="true">
                  <p><span class="syl-placeholder ProseMirror-widget"
                    ignoreel="true" contenteditable="false">请输入正文</span><br></p>
                </div>
                <div class="byte-drawer-mask" style="position:fixed;
                  inset:0;z-index:999"></div>
                <script>
                  window.editorEvents = 0;
                  document.querySelector('.ProseMirror').addEventListener(
                    'click', () => window.editorEvents++);
                  document.querySelector('.ProseMirror').addEventListener(
                    'keydown', () => window.editorEvents++);
                </script>
            """)
            await asyncio.wait_for(
                ToutiaoPublisher()._clear_editor_draft(page), timeout=2,
            )
            assert await page.evaluate("window.editorEvents") == 0
            assert await page.locator(".syl-placeholder").count() == 1

            await page.set_content(
                '<div class="ProseMirror" contenteditable="true">'
                '<p>已有草稿</p></div>'
            )
            await asyncio.wait_for(
                ToutiaoPublisher()._clear_editor_draft(page), timeout=2,
            )
            assert (await page.locator(".ProseMirror").inner_text()).strip() == ""
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_clear_old_draft_key_error_stops_before_submit() -> None:
    class Editor:
        async def count(self):
            return 1

        async def wait_for(self, **_kwargs):
            return None

        async def evaluate(self, _script):
            return False

        async def click(self):
            raise TimeoutError("fixture")

    page = SimpleNamespace(locator=lambda _selector: Editor())
    trace = toutiao_mod.bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError, match="清稿按键失败"):
            await ToutiaoPublisher()._clear_editor_draft(page)
        assert trace.failure_substage == "toutiao_draft_clear_keys"
    finally:
        toutiao_mod.bk.clear_pre_submit_trace()


def test_body_image_identity_accepts_measured_cdn_rewrite_without_alt() -> None:
    markdown = "正文\n\n![说明](https://origin.example/a.png)"
    expected = toutiao_mod._summarize_authoritative_body(markdown)
    actual = toutiao_mod._summarize_mapped_body(
        '<p>正文</p><p><img '
        'src="https://p3-sign.toutiaoimg.com/cdn-a.png?token=secret"></p>',
        {
            "https://p3-sign.toutiaoimg.com/cdn-a.png": "https://origin.example/a.png"
        },
    )

    assert actual.image_order_fingerprint == expected.image_order_fingerprint
    assert toutiao_mod.bk.format_structure_preserved(expected, actual, "rich")


def test_body_image_identity_rejects_repeated_alt_images_reordered() -> None:
    expected = toutiao_mod._summarize_authoritative_body(
        "![相同](https://origin.example/a.png)\n\n"
        "![相同](https://origin.example/b.png)"
    )
    actual = toutiao_mod._summarize_mapped_body(
        '<p><img alt="相同" src="https://cdn.example/b.png"></p>'
        '<p><img alt="相同" src="https://cdn.example/a.png"></p>',
        {
            "https://cdn.example/a.png": "https://origin.example/a.png",
            "https://cdn.example/b.png": "https://origin.example/b.png",
        },
    )

    assert actual.image_order_fingerprint != expected.image_order_fingerprint
    assert not toutiao_mod.bk.format_structure_preserved(expected, actual, "rich")


def test_body_image_identity_rejects_unknown_cdn_mapping() -> None:
    actual = toutiao_mod._summarize_mapped_body(
        '<p><img src="https://cdn.example/unknown.png"></p>', {}
    )

    assert actual.image == 1
    assert actual.image_order_fingerprint == ""


@pytest.mark.asyncio
async def test_body_image_upload_rejects_ambiguous_new_cdn_sources(
    monkeypatch,
) -> None:
    publisher = ToutiaoPublisher()

    async def sources(_page) -> list[str]:
        return ["https://cdn.example/a.png", "https://cdn.example/b.png"]

    monkeypatch.setattr(publisher, "_prosemirror_image_sources", sources)
    with pytest.raises(PlatformDownError, match="结果不唯一"):
        await publisher._wait_new_editor_image_source(object(), [], 1.0)


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("toolbar_hit", "expected_stage"),
    [("", "image_toolbar"), ("svg:1", "image_file_input")],
)
async def test_body_image_upload_identifies_failure_before_file_dispatch(
    monkeypatch, toolbar_hit, expected_stage,
) -> None:
    publisher = ToutiaoPublisher()
    monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
    monkeypatch.setattr(publisher, "_prosemirror_image_sources", AsyncMock(return_value=[]))
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value=toolbar_hit))
    monkeypatch.setattr(publisher, "_marked_body_editor_state", AsyncMock(return_value="present"))
    monkeypatch.setattr(toutiao_mod.bk, "has_element", AsyncMock(return_value=False))
    monkeypatch.setattr(toutiao_mod, "_IMAGE_TOOLBAR_READY_TIMEOUT_S", 0.01)
    substages = []
    monkeypatch.setattr(toutiao_mod.bk, "mark_failure_substage", substages.append)

    with pytest.raises(PlatformDownError) as caught:
        await publisher._upload_inline_image(object(), "/tmp/unused.png")

    assert caught.value.body_write_substage == expected_stage
    assert substages == ["image_toolbar_missing"]


@pytest.mark.asyncio
async def test_body_image_toolbar_waits_for_mount_without_extra_click(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    toolbar = AsyncMock(side_effect=["", "", "svg:1", True])
    monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
    monkeypatch.setattr(publisher, "_prosemirror_image_sources", AsyncMock(return_value=[]))
    monkeypatch.setattr(publisher, "_body_eval", toolbar)
    monkeypatch.setattr(publisher, "_marked_body_editor_state", AsyncMock(return_value="present"))
    monkeypatch.setattr(toutiao_mod.bk, "has_element", AsyncMock(return_value=False))
    monkeypatch.setattr(toutiao_mod, "_IMAGE_TOOLBAR_READY_TIMEOUT_S", 1.0)

    with pytest.raises(PlatformDownError) as caught:
        await publisher._upload_inline_image(object(), "/tmp/unused.png")

    assert caught.value.body_write_substage == "image_file_input"
    assert toolbar.await_count == 4
    assert toolbar.await_args_list[1].args[2]["mode"] == "probe"
    assert toolbar.await_args_list[3].args[2]["mode"] == "click"


@pytest.mark.asyncio
async def test_body_image_toolbar_rebinds_rebuilt_editor_before_single_click(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    publisher._body_editor = object()  # noqa: SLF001
    toolbar = AsyncMock(side_effect=["", "", "svg:1", True])
    resolver = AsyncMock(return_value=object())
    monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
    monkeypatch.setattr(publisher, "_prosemirror_image_sources", AsyncMock(return_value=[]))
    monkeypatch.setattr(publisher, "_body_eval", toolbar)
    monkeypatch.setattr(
        publisher, "_marked_body_editor_state",
        AsyncMock(side_effect=["present", "missing", "present", "present"]),
    )
    monkeypatch.setattr(publisher, "_resolve_body_editor", resolver)
    monkeypatch.setattr(toutiao_mod.bk, "has_element", AsyncMock(return_value=False))
    monkeypatch.setattr(toutiao_mod, "_IMAGE_TOOLBAR_READY_TIMEOUT_S", 1.0)

    with pytest.raises(PlatformDownError) as caught:
        await publisher._upload_inline_image(object(), "/tmp/unused.png")

    assert caught.value.body_write_substage == "image_file_input"
    resolver.assert_awaited_once()
    assert resolver.await_args.kwargs == {"timeout": 0.5}
    assert toolbar.await_count == 4
    assert toolbar.await_args_list[1].args[2]["mode"] == "probe"
    assert sum(
        call.args[1] == toutiao_mod._NATIVE_IMAGE_TOOLBAR_JS and
        call.args[2]["mode"] == "click"
        for call in toolbar.await_args_list
    ) == 1


@pytest.mark.asyncio
async def test_body_image_toolbar_delay_does_not_claim_editor_rebuilt(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    publisher._body_editor = object()  # noqa: SLF001
    monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
    monkeypatch.setattr(publisher, "_prosemirror_image_sources", AsyncMock(return_value=[]))
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value=""))
    monkeypatch.setattr(publisher, "_marked_body_editor_state", AsyncMock(return_value="present"))
    resolver = AsyncMock()
    monkeypatch.setattr(publisher, "_resolve_body_editor", resolver)
    monkeypatch.setattr(toutiao_mod, "_IMAGE_TOOLBAR_READY_TIMEOUT_S", 0.01)
    substages: list[str] = []
    monkeypatch.setattr(toutiao_mod.bk, "mark_failure_substage", substages.append)

    with pytest.raises(PlatformDownError):
        await publisher._upload_inline_image(object(), "/tmp/unused.png")

    resolver.assert_not_awaited()
    assert substages == ["image_toolbar_missing"]


def test_image_toolbar_diagnostic_accepts_only_fixed_labels_and_bucketed_counts() -> None:
    format_diag = toutiao_mod._format_image_toolbar_diagnostic
    observed = {
        "reason": "semantic_only", "editors": 1, "buttons": 0,
        "visible": 0, "svg": 0, "labels": 37, "outer": 0,
        "body": "private article", "url": "https://example.invalid/private",
    }
    assert format_diag(observed) == (
        "semantic_only;editors=1;buttons=0;visible=0;svg=0;labels=2+;outer=0"
    )
    assert format_diag({**observed, "reason": "private article"}) == "probe_error"
    assert format_diag({**observed, "reason": ["private article"]}) == "probe_error"
    assert format_diag({**observed, "buttons": "private article"}) == "probe_error"
    assert format_diag({**observed, "buttons": True}) == "probe_error"
    assert format_diag({**observed, "reason": "outer_absent"}) == "probe_error"
    assert format_diag({
        **observed, "reason": "outer_absent",
        **{key: 0 for key in (
            "unlabeled", "child_label", "input_link", "outside_toolbar",
            "editor_focused", "selection_inside", "text_image", "icon_only",
            "outside_named", "outside_scan_wide",
        )},
        "private": "article body",
    }).endswith("outside_scan_wide=0")
    assert format_diag(None) == "probe_error"


@pytest.mark.asyncio
async def test_image_toolbar_diagnostic_reads_structure_without_clicking() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<style>.ProseMirror{width:680px;min-height:340px}</style>'
                '<div class="editor-shell"><div class="toolbar-new">'
                '<button title="图片" onclick="window.imageClicks=(window.imageClicks||0)+1">'
                '</button></div><div class="ProseMirror" contenteditable="true"></div></div>'
            )
            publisher = ToutiaoPublisher()
            assert await publisher._resolve_body_editor(page, timeout=0.5) is not None  # noqa: SLF001

            assert await publisher._image_toolbar_diagnostic(page) == (  # noqa: SLF001
                "semantic_only;editors=1;buttons=0;visible=0;svg=0;labels=1;outer=0"
            )
            assert await page.evaluate("window.imageClicks || 0") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_image_toolbar_outer_absent_reports_only_bounded_topology() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<style>.ProseMirror{width:680px;min-height:340px}</style>'
                '<div class="outer-shell"><div class="toolbar-new">'
                '<button title="文字"></button>'
                '<button><svg aria-label="图片"></svg></button>'
                '<label role="button">上传<input type="file" accept="image/png" '
                'style="display:none"></label></div><div class="inner-shell">'
                '<button class="syl-toolbar-button" style="display:none"></button>'
                '<div class="ProseMirror" contenteditable="true"></div></div></div>'
                '<div class="toolbar-portal"><button title="文字" '
                'onclick="window.portalClicks=(window.portalClicks||0)+1"></button></div>'
            )
            publisher = ToutiaoPublisher()
            assert await publisher._resolve_body_editor(page, timeout=0.5) is not None  # noqa: SLF001
            assert await publisher._image_toolbar_diagnostic(page) == (  # noqa: SLF001
                "outer_absent;editors=1;buttons=1;visible=0;svg=0;labels=0;outer=0;"
                "unlabeled=2+;child_label=1;input_link=1;outside_toolbar=1;"
                "editor_focused=0;selection_inside=0;text_image=0;icon_only=0;"
                "outside_named=0;outside_scan_wide=0"
            )
            assert await page.evaluate("window.portalClicks || 0") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_image_toolbar_outer_absent_distinguishes_focus_text_icon_and_portal() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<style>.ProseMirror{width:680px;min-height:340px}</style>'
                '<div class="outer-shell"><div class="toolbar-new">'
                '<button onclick="window.imageClicks=(window.imageClicks||0)+1">图片</button>'
                '<button onclick="window.iconClicks=(window.iconClicks||0)+1">'
                '<svg></svg></button></div><div class="inner-shell">'
                '<button class="syl-toolbar-button" style="display:none"></button>'
                '<div class="ProseMirror" contenteditable="true">正文</div></div></div>'
                '<div class="portal"><button aria-label="图片" '
                'onclick="window.portalClicks=(window.portalClicks||0)+1"></button></div>'
            )
            publisher = ToutiaoPublisher()
            assert await publisher._resolve_body_editor(page, timeout=0.5) is not None  # noqa: SLF001
            await page.evaluate("""() => {
                const editor = document.querySelector('.ProseMirror');
                editor.focus();
                const range = document.createRange();
                range.selectNodeContents(editor);
                range.collapse(false);
                const selection = window.getSelection();
                selection.removeAllRanges();
                selection.addRange(range);
            }""")

            assert await publisher._image_toolbar_diagnostic(page) == (  # noqa: SLF001
                "outer_absent;editors=1;buttons=1;visible=0;svg=0;labels=0;outer=0;"
                "unlabeled=2+;child_label=0;input_link=0;outside_toolbar=0;"
                "editor_focused=1;selection_inside=1;text_image=1;icon_only=1;"
                "outside_named=1;outside_scan_wide=0"
            )
            assert await page.evaluate(
                "(window.imageClicks||0)+(window.iconClicks||0)+(window.portalClicks||0)"
            ) == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_image_toolbar_outer_absent_stops_when_page_toolbar_scope_is_wide() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<style>.ProseMirror{width:680px;min-height:340px}</style>'
                '<div class="outer-shell"><button class="syl-toolbar-button" '
                'style="display:none"></button><div class="ProseMirror" '
                'contenteditable="true"></div></div>'
                '<div class="toolbar-portal">' + '<button title="文字"></button>' * 33 + '</div>'
            )
            publisher = ToutiaoPublisher()
            assert await publisher._resolve_body_editor(page, timeout=0.5) is not None  # noqa: SLF001
            assert await publisher._image_toolbar_diagnostic(page) == (  # noqa: SLF001
                "outer_scope_wide;editors=1;buttons=1;visible=0;svg=0;labels=0;outer=0"
            )
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_image_toolbar_outer_absent_marks_global_scan_as_inconclusive() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<style>.ProseMirror{width:680px;min-height:340px}</style>'
                '<div class="outer-shell"><div class="inner-shell">'
                '<button class="syl-toolbar-button" style="display:none"></button>'
                '<div class="ProseMirror" contenteditable="true"></div></div></div>'
                '<div class="portal">' + '<button>其他</button>' * 33 + '</div>'
            )
            publisher = ToutiaoPublisher()
            assert await publisher._resolve_body_editor(page, timeout=0.5) is not None  # noqa: SLF001
            result = await publisher._image_toolbar_diagnostic(page)  # noqa: SLF001
            assert result.endswith("outside_named=0;outside_scan_wide=1")
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_image_toolbar_outer_absent_hidden_controls_count_toward_scan_limit() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<style>.ProseMirror{width:680px;min-height:340px}</style>'
                '<div class="outer-shell"><button class="syl-toolbar-button" '
                'style="display:none"></button><div class="ProseMirror" '
                'contenteditable="true"></div></div>'
                '<div class="portal">' + '<button style="display:none"></button>' * 40
                + '<button aria-label="图片" onclick="window.imageClicks=1"></button></div>'
            )
            publisher = ToutiaoPublisher()
            assert await publisher._resolve_body_editor(page, timeout=0.5) is not None  # noqa: SLF001
            result = await publisher._image_toolbar_diagnostic(page)  # noqa: SLF001
            assert result.endswith("outside_named=0;outside_scan_wide=1")
            assert await page.evaluate("window.imageClicks || 0") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_image_toolbar_timeout_reports_bounded_probe_without_click(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
    monkeypatch.setattr(publisher, "_prosemirror_image_sources", AsyncMock(return_value=[]))
    body_eval = AsyncMock(side_effect=[
        "", "",
        {"reason": "icon_unmatched", "editors": 1, "buttons": 4,
         "visible": 4, "svg": 0, "labels": 0, "outer": 0,
         "private": "article body"},
    ])
    monkeypatch.setattr(publisher, "_body_eval", body_eval)
    monkeypatch.setattr(publisher, "_marked_body_editor_state", AsyncMock(return_value="present"))
    monkeypatch.setattr(toutiao_mod, "_IMAGE_TOOLBAR_READY_TIMEOUT_S", 0.01)

    with pytest.raises(PlatformDownError) as caught:
        await publisher._upload_inline_image(object(), "/tmp/unused.png")

    assert "icon_unmatched;editors=1;buttons=2+;visible=2+;svg=0;labels=0;outer=0" in str(caught.value)
    assert "article body" not in str(caught.value)
    assert caught.value.body_write_substage == "image_toolbar"
    assert body_eval.await_count == 3
    assert body_eval.await_args_list[1].args[2]["mode"] == "probe"


@pytest.mark.asyncio
async def test_body_image_missing_editor_marker_reports_rebuild(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    publisher._body_editor = object()  # noqa: SLF001
    monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
    monkeypatch.setattr(publisher, "_prosemirror_image_sources", AsyncMock(return_value=[]))
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value=""))
    monkeypatch.setattr(publisher, "_marked_body_editor_state", AsyncMock(return_value="missing"))
    monkeypatch.setattr(publisher, "_resolve_body_editor", AsyncMock(return_value=None))
    monkeypatch.setattr(toutiao_mod, "_IMAGE_TOOLBAR_READY_TIMEOUT_S", 0.01)
    substages: list[str] = []
    monkeypatch.setattr(toutiao_mod.bk, "mark_failure_substage", substages.append)

    with pytest.raises(PlatformDownError):
        await publisher._upload_inline_image(object(), "/tmp/unused.png")

    assert substages == ["editor_rebuilt"]


@pytest.mark.asyncio
async def test_body_editor_marker_state_uses_synthetic_rebuilt_dom() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<div class="ProseMirror" contenteditable="true" data-geo-toutiao-body="1"></div>'
            )
            publisher = ToutiaoPublisher()
            publisher._body_editor = SimpleNamespace(  # noqa: SLF001
                root=page, selector='[data-geo-toutiao-body="1"]',
            )
            assert await publisher._marked_body_editor_state(page) == "present"
            await page.set_content('<div class="ProseMirror" contenteditable="true"></div>')
            assert await publisher._marked_body_editor_state(page) == "missing"
            await page.set_content(
                '<div class="ProseMirror" contenteditable="true" '
                'data-geo-toutiao-body="1" style="display:none"></div>'
                '<div class="ProseMirror" contenteditable="true"></div>'
            )
            assert await publisher._marked_body_editor_state(page) == "unusable"
            await page.set_content(
                '<div class="ProseMirror" contenteditable="true" '
                'data-geo-toutiao-body="1"></div>'
                '<div class="ProseMirror" contenteditable="true"></div>'
            )
            assert await publisher._marked_body_editor_state(page) == "unusable"
            await page.set_content(
                '<div class="ProseMirror" contenteditable="true" '
                'data-geo-toutiao-body="1"></div>'
                '<div class="ProseMirror" contenteditable="true" '
                'data-geo-toutiao-body="1"></div>'
            )
            assert await publisher._marked_body_editor_state(page) == "unusable"
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_body_image_toolbar_finds_unique_button_in_editor_parent(monkeypatch) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<style>.ProseMirror{width:680px;min-height:340px}</style>'
                '<div class="editor-shell">'
                '<button class="syl-toolbar-button" onclick="window.imageClicks=(window.imageClicks||0)+1">'
                f'<svg><path d="{toutiao_mod._IMAGE_BTN_SVG_PATH_PREFIX}x"></path></svg>'
                '</button><div class="ProseMirror" contenteditable="true"></div></div>'
            )
            publisher = ToutiaoPublisher()
            publisher._focus_editor = AsyncMock()  # noqa: SLF001
            publisher._prosemirror_image_sources = AsyncMock(return_value=[])  # noqa: SLF001
            assert await publisher._resolve_body_editor(page, timeout=0.5) is not None  # noqa: SLF001
            monkeypatch.setattr(toutiao_mod.bk, "has_element", AsyncMock(return_value=False))

            with pytest.raises(PlatformDownError) as caught:
                await publisher._upload_inline_image(page, "/tmp/unused.png")  # noqa: SLF001

            assert caught.value.body_write_substage == "image_file_input"
            assert await page.evaluate("window.imageClicks || 0") == 1
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("desktop_execution", [False, True])
async def test_body_image_toolbar_skips_hidden_inner_toolbar_for_visible_outer_svg(
    monkeypatch, desktop_execution: bool,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<style>.ProseMirror{width:680px;min-height:340px}</style>'
                '<div class="publish-editor">'
                '<button class="syl-toolbar-button" '
                'onclick="window.imageClicks=(window.imageClicks||0)+1">'
                f'<svg><path d="{toutiao_mod._IMAGE_BTN_SVG_PATH_PREFIX}x"></path></svg>'
                '</button><div class="syl-editor-wrap"><div class="syl-editor">'
                '<button class="syl-toolbar-button" style="display:none" '
                'onclick="window.hiddenClicks=(window.hiddenClicks||0)+1"></button>'
                '<div class="ProseMirror" contenteditable="true"></div>'
                '</div></div></div>'
            )
            publisher = ToutiaoPublisher()
            publisher._desktop_execution = desktop_execution  # noqa: SLF001
            publisher._focus_editor = AsyncMock()  # noqa: SLF001
            publisher._prosemirror_image_sources = AsyncMock(return_value=[])  # noqa: SLF001
            assert await publisher._resolve_body_editor(page, timeout=0.5) is not None  # noqa: SLF001
            monkeypatch.setattr(toutiao_mod.bk, "has_element", AsyncMock(return_value=False))

            assert await publisher._image_toolbar_diagnostic(page) == (  # noqa: SLF001
                "probe_inconsistent;editors=1;buttons=2+;visible=1;svg=1;labels=0;outer=0"
            )

            with pytest.raises(PlatformDownError) as caught:
                await publisher._upload_inline_image(page, "/tmp/unused.png")  # noqa: SLF001

            assert caught.value.body_write_substage == "image_file_input"
            assert await page.evaluate("window.imageClicks || 0") == 1
            assert await page.evaluate("window.hiddenClicks || 0") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize(("inner_style", "inner_disabled", "clicked"), [
    ("", "", "inner"),
    ("visibility:hidden", "", "outer"),
    ("", "disabled", "none"),
])
async def test_body_image_toolbar_respects_nearest_visible_enabled_candidate(
    monkeypatch, inner_style: str, inner_disabled: str, clicked: str,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<style>.ProseMirror{width:680px;min-height:340px}</style>'
                '<div class="publish-editor">'
                '<button class="syl-toolbar-button" '
                'onclick="window.outerClicks=(window.outerClicks||0)+1">'
                f'<svg><path d="{toutiao_mod._IMAGE_BTN_SVG_PATH_PREFIX}x"></path></svg>'
                '</button><div class="syl-editor">'
                f'<button class="syl-toolbar-button" title="图片" style="{inner_style}" '
                f'{inner_disabled} onclick="window.innerClicks=(window.innerClicks||0)+1">'
                '</button><div class="ProseMirror" contenteditable="true"></div>'
                '</div></div>'
            )
            publisher = ToutiaoPublisher()
            publisher._focus_editor = AsyncMock()  # noqa: SLF001
            publisher._prosemirror_image_sources = AsyncMock(return_value=[])  # noqa: SLF001
            assert await publisher._resolve_body_editor(page, timeout=0.5) is not None  # noqa: SLF001
            monkeypatch.setattr(toutiao_mod.bk, "has_element", AsyncMock(return_value=False))
            monkeypatch.setattr(toutiao_mod, "_IMAGE_TOOLBAR_READY_TIMEOUT_S", 0.01)

            with pytest.raises(PlatformDownError):
                await publisher._upload_inline_image(page, "/tmp/unused.png")  # noqa: SLF001

            assert await page.evaluate("window.innerClicks || 0") == (clicked == "inner")
            assert await page.evaluate("window.outerClicks || 0") == (clicked == "outer")
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_desktop_image_toolbar_does_not_click_unrelated_replacement(monkeypatch) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<style>.ProseMirror{width:680px;min-height:340px}</style>'
                '<div class="editor-shell">'
                '<button id="own" class="syl-toolbar-button">'
                f'<svg><path d="{toutiao_mod._IMAGE_BTN_SVG_PATH_PREFIX}x"></path></svg>'
                '</button><div class="ProseMirror" contenteditable="true"></div></div>'
            )
            publisher = ToutiaoPublisher()
            publisher._desktop_execution = True  # noqa: SLF001
            publisher._focus_editor = AsyncMock()  # noqa: SLF001
            publisher._prosemirror_image_sources = AsyncMock(return_value=[])  # noqa: SLF001
            assert await publisher._resolve_body_editor(page, timeout=0.5) is not None  # noqa: SLF001
            original_eval = publisher._body_eval  # noqa: SLF001

            async def swap_after_rebind(page_arg, js, arg=None, *, default=None):
                result = await original_eval(page_arg, js, arg, default=default)
                if js == toutiao_mod._NATIVE_IMAGE_TOOLBAR_JS and arg["mode"] == "rebind":
                    await page.evaluate(
                        """() => {
                            const old = document.querySelector('#own');
                            const other = old.cloneNode(true);
                            other.id = 'unrelated';
                            other.onclick = () => window.unrelatedClicks =
                                (window.unrelatedClicks || 0) + 1;
                            document.body.append(other);
                            old.remove();
                        }"""
                    )
                return result

            monkeypatch.setattr(publisher, "_body_eval", swap_after_rebind)
            with pytest.raises(PlatformDownError):
                await publisher._upload_inline_image(page, "/tmp/unused.png")  # noqa: SLF001
            assert await page.evaluate("window.unrelatedClicks || 0") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_image_toolbar_stops_on_mixed_svg_and_named_buttons(monkeypatch) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<style>.ProseMirror{width:680px;min-height:340px}</style>'
                '<div class="editor-shell">'
                '<button class="syl-toolbar-button" '
                'onclick="window.svgClicks=(window.svgClicks||0)+1">'
                f'<svg><path d="{toutiao_mod._IMAGE_BTN_SVG_PATH_PREFIX}x"></path></svg>'
                '</button><button class="syl-toolbar-button" title="图片" '
                'onclick="window.namedClicks=(window.namedClicks||0)+1"></button>'
                '<div class="ProseMirror" contenteditable="true"></div></div>'
            )
            publisher = ToutiaoPublisher()
            publisher._focus_editor = AsyncMock()  # noqa: SLF001
            publisher._prosemirror_image_sources = AsyncMock(return_value=[])  # noqa: SLF001
            assert await publisher._resolve_body_editor(page, timeout=0.5) is not None  # noqa: SLF001
            monkeypatch.setattr(toutiao_mod, "_IMAGE_TOOLBAR_READY_TIMEOUT_S", 0.01)
            diagnostic = await publisher._image_toolbar_diagnostic(page)  # noqa: SLF001
            assert diagnostic.startswith("multiple_labels;")
            with pytest.raises(PlatformDownError) as caught:
                await publisher._upload_inline_image(page, "/tmp/unused.png")  # noqa: SLF001
            assert caught.value.body_write_substage == "image_toolbar"
            assert await page.evaluate("window.svgClicks || 0") == 0
            assert await page.evaluate("window.namedClicks || 0") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_image_toolbar_stops_when_editor_ancestor_is_too_wide(monkeypatch) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            extra = "<button>other</button>" * toutiao_mod._IMAGE_OUTER_TOOLBAR_MAX_CONTROLS
            await page.set_content(
                '<style>.ProseMirror{width:680px;min-height:340px}</style>'
                '<div class="editor-shell">'
                '<button class="syl-toolbar-button" '
                'onclick="window.imageClicks=(window.imageClicks||0)+1">'
                f'<svg><path d="{toutiao_mod._IMAGE_BTN_SVG_PATH_PREFIX}x"></path></svg>'
                '</button>' + extra +
                '<div class="ProseMirror" contenteditable="true"></div></div>'
            )
            publisher = ToutiaoPublisher()
            publisher._focus_editor = AsyncMock()  # noqa: SLF001
            publisher._prosemirror_image_sources = AsyncMock(return_value=[])  # noqa: SLF001
            assert await publisher._resolve_body_editor(page, timeout=0.5) is not None  # noqa: SLF001
            monkeypatch.setattr(toutiao_mod, "_IMAGE_TOOLBAR_READY_TIMEOUT_S", 0.01)
            with pytest.raises(PlatformDownError):
                await publisher._upload_inline_image(page, "/tmp/unused.png")  # noqa: SLF001
            assert await page.evaluate("window.imageClicks || 0") == 0
        finally:
            await browser.close()


def _hidden_toutiao_toolbar_fixture(outer_buttons: str) -> str:
    return (
        '<style>.ProseMirror{width:680px;min-height:340px}</style>'
        '<div class="outer-shell"><div class="toolbar-new">'
        f'{outer_buttons}</div><div class="inner-shell">'
        '<button class="syl-toolbar-button" style="display:none" '
        'onclick="window.hiddenClicks=(window.hiddenClicks||0)+1"></button>'
        '<div class="ProseMirror" contenteditable="true"></div>'
        '</div></div>'
    )


@pytest.mark.asyncio
@pytest.mark.parametrize("desktop_execution", [False, True])
@pytest.mark.parametrize(
    ("outer_buttons", "expected_stage", "expected_reason", "expected_clicks"),
    [
        ('<button title="插入图片" onclick="window.imageClicks=(window.imageClicks||0)+1;window.imageTrusted=event.isTrusted"></button>',
         "image_file_input", "", 1),
        ('<button title="图片" onclick="window.imageClicks=(window.imageClicks||0)+1"></button>'
         '<button aria-label="插入图片" onclick="window.imageClicks=(window.imageClicks||0)+1"></button>',
         "image_toolbar", "outer_ambiguous", 0),
        ('<button title="图片" disabled onclick="window.imageClicks=(window.imageClicks||0)+1"></button>',
         "image_toolbar", "outer_disabled", 0),
        ('<button title="文字" onclick="window.imageClicks=(window.imageClicks||0)+1"></button>',
         "image_toolbar", "outer_absent", 0),
        ('<button title="图片" onclick="window.imageClicks=(window.imageClicks||0)+1"></button>'
         + '<button title="文字"></button>' * 32,
         "image_toolbar", "outer_scope_wide", 0),
    ],
)
async def test_body_image_hidden_native_toolbar_uses_only_safe_outer_candidate(
    monkeypatch, desktop_execution, outer_buttons, expected_stage, expected_reason, expected_clicks,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(_hidden_toutiao_toolbar_fixture(outer_buttons))
            publisher = ToutiaoPublisher()
            publisher._desktop_execution = desktop_execution  # noqa: SLF001
            publisher._focus_editor = AsyncMock()  # noqa: SLF001
            publisher._prosemirror_image_sources = AsyncMock(return_value=[])  # noqa: SLF001
            assert await publisher._resolve_body_editor(page, timeout=0.5) is not None  # noqa: SLF001
            monkeypatch.setattr(toutiao_mod.bk, "has_element", AsyncMock(return_value=False))
            if expected_stage == "image_toolbar":
                monkeypatch.setattr(toutiao_mod, "_IMAGE_TOOLBAR_READY_TIMEOUT_S", 0.01)

            with pytest.raises(PlatformDownError) as caught:
                await publisher._upload_inline_image(page, "/tmp/unused.png")  # noqa: SLF001

            assert caught.value.body_write_substage == expected_stage
            if expected_reason:
                assert expected_reason in str(caught.value)
            assert await page.evaluate("window.imageClicks || 0") == expected_clicks
            if expected_clicks:
                assert await page.evaluate("window.imageTrusted") is desktop_execution
            assert await page.evaluate("window.hiddenClicks || 0") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("remove_toolbar", [False, True])
async def test_desktop_outer_image_click_ignores_non_toolbar_image_button(
    monkeypatch, remove_toolbar: bool,
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            html = _hidden_toutiao_toolbar_fixture(
                '<button id="toolbar-image" title="图片" '
                'onclick="window.toolbarClicks=(window.toolbarClicks||0)+1;'
                'window.toolbarTrusted=event.isTrusted"></button>'
            ).replace(
                '</div><div class="inner-shell">',
                '</div><button id="side-image" title="图片" '
                'onclick="window.sideClicks=(window.sideClicks||0)+1"></button>'
                '<div class="inner-shell">',
            )
            await page.set_content(html)
            publisher = ToutiaoPublisher()
            publisher._desktop_execution = True  # noqa: SLF001
            publisher._focus_editor = AsyncMock()  # noqa: SLF001
            publisher._prosemirror_image_sources = AsyncMock(return_value=[])  # noqa: SLF001
            assert await publisher._resolve_body_editor(page, timeout=0.5) is not None  # noqa: SLF001
            monkeypatch.setattr(toutiao_mod.bk, "has_element", AsyncMock(return_value=False))
            if remove_toolbar:
                original_eval = publisher._body_eval  # noqa: SLF001
                probe_count = 0

                async def remove_after_rebind(page_arg, js, arg=None, *, default=None):
                    nonlocal probe_count
                    result = await original_eval(page_arg, js, arg, default=default)
                    if js == toutiao_mod._OUTER_IMAGE_TOOLBAR_JS and arg["mode"] == "probe":
                        probe_count += 1
                        if probe_count == 2:
                            await page.locator("#toolbar-image").evaluate("(el) => el.remove()")
                    return result

                monkeypatch.setattr(publisher, "_body_eval", remove_after_rebind)

            with pytest.raises(PlatformDownError):
                await publisher._upload_inline_image(page, "/tmp/unused.png")  # noqa: SLF001
            assert await page.evaluate("window.toolbarClicks || 0") == (0 if remove_toolbar else 1)
            assert await page.evaluate("window.sideClicks || 0") == 0
            if not remove_toolbar:
                assert await page.evaluate("window.toolbarTrusted") is True
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("mutation", ["extra_editor", "disable_button"])
async def test_body_image_outer_toolbar_rechecks_state_before_click(monkeypatch, mutation) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(_hidden_toutiao_toolbar_fixture(
                '<button title="图片" onclick="window.imageClicks=(window.imageClicks||0)+1"></button>'
            ))
            publisher = ToutiaoPublisher()
            publisher._focus_editor = AsyncMock()  # noqa: SLF001
            publisher._prosemirror_image_sources = AsyncMock(return_value=[])  # noqa: SLF001
            assert await publisher._resolve_body_editor(page, timeout=0.5) is not None  # noqa: SLF001
            original_eval = publisher._body_eval  # noqa: SLF001

            async def rebuild_after_probe(target_page, js, arg=None, *, default=None):
                result = await original_eval(target_page, js, arg, default=default)
                if (js == toutiao_mod._OUTER_IMAGE_TOOLBAR_JS
                        and isinstance(arg, dict) and arg.get("mode") == "probe"
                        and result):
                    if mutation == "extra_editor":
                        await target_page.evaluate(
                            "() => { const second=document.createElement('div'); "
                            "second.className='ProseMirror'; second.contentEditable='true'; "
                            "second.style='width:680px;min-height:340px'; "
                            "document.querySelector('.outer-shell').append(second); }"
                        )
                    else:
                        await target_page.evaluate(
                            "() => { document.querySelector('.toolbar-new button').disabled=true; }"
                        )
                return result

            monkeypatch.setattr(publisher, "_body_eval", rebuild_after_probe)
            with pytest.raises(PlatformDownError):
                await publisher._upload_inline_image(page, "/tmp/unused.png")  # noqa: SLF001

            assert await page.evaluate("window.imageClicks || 0") == 0
            assert await page.evaluate("window.hiddenClicks || 0") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_body_image_toolbar_does_not_click_with_two_visible_editors(monkeypatch) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            pytest.skip(f"Chromium unavailable: {exc}")
        try:
            page = await browser.new_page()
            await page.set_content(
                '<style>.ProseMirror{width:680px;min-height:340px}</style>'
                '<div class="editor-shell">'
                '<button class="syl-toolbar-button" onclick="window.imageClicks=(window.imageClicks||0)+1">'
                f'<svg><path d="{toutiao_mod._IMAGE_BTN_SVG_PATH_PREFIX}x"></path></svg>'
                '</button><div class="ProseMirror" contenteditable="true"></div></div>'
            )
            publisher = ToutiaoPublisher()
            assert await publisher._resolve_body_editor(page, timeout=0.5) is not None  # noqa: SLF001
            await page.evaluate(
                """() => {
                    const second = document.createElement('div');
                    second.className = 'ProseMirror';
                    second.contentEditable = 'true';
                    document.body.append(second);
                }"""
            )
            publisher._focus_editor = AsyncMock()  # noqa: SLF001
            publisher._prosemirror_image_sources = AsyncMock(return_value=[])  # noqa: SLF001
            monkeypatch.setattr(toutiao_mod, "_IMAGE_TOOLBAR_READY_TIMEOUT_S", 0.01)

            with pytest.raises(PlatformDownError):
                await publisher._upload_inline_image(page, "/tmp/unused.png")  # noqa: SLF001

            assert await page.evaluate("window.imageClicks || 0") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_body_image_toolbar_ambiguous_click_is_not_repeated(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    toolbar = AsyncMock(side_effect=["svg:1", RuntimeError("navigation during click")])
    monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
    monkeypatch.setattr(publisher, "_prosemirror_image_sources", AsyncMock(return_value=[]))
    monkeypatch.setattr(publisher, "_body_eval", toolbar)
    monkeypatch.setattr(publisher, "_marked_body_editor_state", AsyncMock(return_value="present"))

    with pytest.raises(RuntimeError, match="navigation during click") as caught:
        await publisher._upload_inline_image(object(), "/tmp/unused.png")

    assert caught.value.body_write_substage == "image_toolbar"
    assert toolbar.await_count == 2


@pytest.mark.asyncio
async def test_body_image_outer_toolbar_click_exception_is_not_repeated(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    calls: list[str] = []

    async def body_eval(_page, js, arg=None, *, default=None):
        if js == toutiao_mod._OUTER_IMAGE_TOOLBAR_JS:
            mode = arg["mode"]
            calls.append(mode)
            if mode == "probe":
                return "outer_label:2"
            raise RuntimeError("navigation during click")
        return ""

    monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
    monkeypatch.setattr(publisher, "_prosemirror_image_sources", AsyncMock(return_value=[]))
    monkeypatch.setattr(publisher, "_body_eval", body_eval)
    monkeypatch.setattr(publisher, "_marked_body_editor_state", AsyncMock(return_value="present"))

    with pytest.raises(RuntimeError, match="navigation during click") as caught:
        await publisher._upload_inline_image(object(), "/tmp/unused.png")

    assert caught.value.body_write_substage == "image_toolbar"
    assert calls == ["probe", "click"]


@pytest.mark.asyncio
async def test_editor_loading_is_recovered_before_title_and_cover(monkeypatch) -> None:
    """异步编辑器 chunk 卡在 loading 时冷加载一次即可恢复。"""

    class FakePage:
        def __init__(self) -> None:
            self.gotos: list[str] = []

        async def goto(self, url: str, **_kwargs) -> None:
            self.gotos.append(url)

        async def wait_for_load_state(self, *_args, **_kwargs) -> None:
            return None

    page = FakePage()
    wait_calls = 0

    async def wait_visible(_page, *_args, **_kwargs):
        nonlocal wait_calls
        wait_calls += 1
        if wait_calls == 1:
            raise TimeoutError("editor loading")
        return object()

    async def eval_script(_page, _script, *_args, **_kwargs):
        # 初次超时后明确看到可见 .editor-loading，触发冷加载。
        return True

    async def classify(_page):
        return "ok", None

    monkeypatch.setattr(toutiao_mod.bk, "wait_visible", wait_visible)
    monkeypatch.setattr(toutiao_mod, "_eval", eval_script)
    publisher = ToutiaoPublisher()
    monkeypatch.setattr(publisher, "_classify_page", classify)
    trace = toutiao_mod.bk.start_pre_submit_trace()
    try:
        await publisher._wait_for_editor_ready(page, timeout=0.01, reload_attempts=1)
    finally:
        toutiao_mod.bk.clear_pre_submit_trace()

    assert page.gotos == [publisher.editor_url]
    assert wait_calls == 2
    assert trace.editor_navigation_result == "editor_ready"


@pytest.mark.asyncio
async def test_editor_body_guard_never_reloads_after_input_started(monkeypatch) -> None:
    """正文阶段只报未就绪，不因慢加载 reload 丢掉已灌入的标题/封面。"""

    class FakePage:
        async def goto(self, *_args, **_kwargs):
            raise AssertionError("正文阶段不应重新导航")

    async def wait_visible(_page, *_args, **_kwargs):
        raise TimeoutError("editor loading")

    async def eval_script(_page, _script, *_args, **_kwargs):
        return True

    monkeypatch.setattr(toutiao_mod.bk, "wait_visible", wait_visible)
    monkeypatch.setattr(toutiao_mod, "_eval", eval_script)

    trace = toutiao_mod.bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError) as caught:
            await ToutiaoPublisher()._wait_for_editor_ready(
                FakePage(), timeout=0.01, reload_attempts=0
            )
    finally:
        toutiao_mod.bk.clear_pre_submit_trace()
    assert "未就绪" in str(caught.value)
    assert trace.editor_navigation_result == "navigation_error"


@pytest.mark.asyncio
async def test_editor_config_guard_aborts_stalled_optional_tcc_request() -> None:
    """可选 TCC 配置挂起时应快速 reject，让官方页面继续挂载编辑器。"""

    class FakeRoute:
        def __init__(self) -> None:
            self.aborted = False

        async def abort(self) -> None:
            self.aborted = True

    class FakePage:
        def __init__(self) -> None:
            self.route_registration = None
            self.unroute_registration = None

        async def route(self, pattern, handler) -> None:
            self.route_registration = (pattern, handler)

        async def unroute(self, pattern, handler) -> None:
            self.unroute_registration = (pattern, handler)

    page = FakePage()
    publisher = ToutiaoPublisher()
    guard = await publisher._install_editor_optional_config_guard(page)

    assert guard is not None
    assert page.route_registration is not None
    pattern, handler = page.route_registration
    assert pattern.search(
        "https://lf9-config.bytetcc.com/obj/tcc-config-web/"
        "tcc-v2-data-toutiao.pgcfe.custom_data_server-default"
    )
    route = FakeRoute()
    await handler(route)
    assert route.aborted

    await publisher._remove_editor_optional_config_guard(page, guard)
    assert page.unroute_registration == (pattern, handler)


@pytest.mark.asyncio
async def test_publish_starts_with_one_trusted_preview_click(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    clicks: list[tuple[str, float]] = []
    checkpoints: list[tuple[str, str]] = []

    async def noop(*_args, **_kwargs):
        return None

    async def no_save_failed(_page):
        return False

    async def no_feedback(_page):
        return []

    async def trusted_click(_page, text: str, timeout: float, *, before_click=None):
        assert before_click is not None
        await before_click()
        clicks.append((text, timeout))
        return True

    async def on_step(step: str, detail: str):
        checkpoints.append((step, detail))

    async def detect(_page, _title, _baseline, _on_step=None):
        return "https://www.toutiao.com/item/123/"

    monkeypatch.setattr(publisher, "_dismiss_draft_recovery", noop)
    monkeypatch.setattr(publisher, "_dismiss_toasts", noop)
    monkeypatch.setattr(publisher, "_visible_publish_feedback_texts", no_feedback)
    monkeypatch.setattr(publisher, "_real_click_button", trusted_click)
    monkeypatch.setattr(publisher, "_detect_result_and_extract", detect)

    assert await publisher._click_publish_and_extract(
        object(), "测试标题", on_step
    ) == ("https://www.toutiao.com/item/123/")
    assert clicks == [("预览并发布", 15.0)]
    assert checkpoints[0] == ("提交今日头条最终发布", "final_submit_started")


@pytest.mark.asyncio
async def test_post_checkpoint_lost_preview_result_is_unknown_and_not_retried(
    monkeypatch,
) -> None:
    publisher = ToutiaoPublisher()
    final_submit_attempts = 0
    checkpoints: list[tuple[str, str]] = []

    class FakeMouse:
        async def move(self, _x: float, _y: float) -> None:
            return None

        async def down(self) -> None:
            return None

        async def up(self) -> None:
            nonlocal final_submit_attempts
            final_submit_attempts += 1
            raise TimeoutError("pointer response lost after dispatch")

    class FakePage:
        mouse = FakeMouse()

        async def evaluate(self, _script: str, _arg: str):
            return {"x": 10.0, "y": 20.0}

    async def noop(*_args, **_kwargs) -> None:
        return None

    async def no_feedback(_page) -> list[str]:
        return []

    async def checkpoint_sink(step: str, detail: str) -> None:
        checkpoints.append((step, detail))

    latch = _FinalSubmitLatch(checkpoint_sink)
    monkeypatch.setattr(publisher, "_dismiss_draft_recovery", noop)
    monkeypatch.setattr(publisher, "_dismiss_toasts", noop)
    monkeypatch.setattr(publisher, "_visible_publish_feedback_texts", no_feedback)
    monkeypatch.setattr(publisher, "_remove_autosave_toast_guard", noop)

    with pytest.raises(UnknownError, match="结果不确定") as first_attempt:
        await publisher._click_publish_and_extract(
            FakePage(), "测试标题", latch.emit
        )

    result = _checkpoint_unknown_result(
        latch, error_code=code_of(first_attempt.value)
    )
    assert result is not None
    assert result.error_code is ErrorCode.UNKNOWN
    assert result.error_code is not ErrorCode.PLATFORM_DOWN
    assert "禁止自动重试" in result.error_detail
    assert final_submit_attempts == 1
    assert checkpoints == [
        ("提交今日头条最终发布", "final_submit_started")
    ]

    with pytest.raises(UnknownError, match="已经开始，禁止再次触发"):
        await publisher._click_publish_and_extract(
            FakePage(), "测试标题", latch.emit
        )
    assert final_submit_attempts == 1
    assert len(checkpoints) == 1


@pytest.mark.asyncio
async def test_autosave_toast_guard_is_installed_and_disabled_for_final_feedback() -> None:
    publisher = ToutiaoPublisher()

    class FakePage:
        def __init__(self) -> None:
            self.init_scripts: list[str] = []
            self.evaluations: list[str] = []

        async def add_init_script(self, *, script: str) -> None:
            self.init_scripts.append(script)

        async def evaluate(self, script: str, *_args):
            self.evaluations.append(script)
            return True

    page = FakePage()
    await publisher._install_autosave_toast_guard(page)

    assert publisher._autosave_toast_guard_installed is True
    assert len(page.init_scripts) == 1
    assert "MutationObserver" in page.init_scripts[0]
    assert "保存失败" in page.init_scripts[0]

    await publisher._remove_autosave_toast_guard(page)

    assert publisher._autosave_toast_guard_installed is False
    assert any("AutosaveToastGuardEnabled', '0'" in js for js in page.evaluations)


@pytest.mark.asyncio
async def test_pre_checkpoint_failure_keeps_its_real_reason(monkeypatch) -> None:
    publisher = ToutiaoPublisher()

    async def noop(*_args, **_kwargs):
        return None

    async def no_save_failed(_page):
        return False

    async def no_feedback(_page):
        return []

    async def trusted_click(_page, _text, _timeout, *, before_click=None):
        assert before_click is not None
        await before_click()
        raise AssertionError("pointer click must not run after checkpoint rejection")

    async def reject(_step: str, _detail: str):
        raise RuntimeError("发布页关键结构已变化")

    monkeypatch.setattr(publisher, "_dismiss_draft_recovery", noop)
    monkeypatch.setattr(publisher, "_dismiss_toasts", noop)
    monkeypatch.setattr(publisher, "_visible_publish_feedback_texts", no_feedback)
    monkeypatch.setattr(publisher, "_real_click_button", trusted_click)

    with pytest.raises(RuntimeError, match="发布页关键结构已变化"):
        await publisher._click_publish_and_extract(object(), "测试标题", reject)


@pytest.mark.asyncio
async def test_pre_submit_ignores_autosave_failure_but_keeps_required_form_gate(
    monkeypatch,
) -> None:
    publisher = ToutiaoPublisher()
    publisher._watcher = SimpleNamespace(
        autosave_failure_revision=2, autosave_success_revision=1
    )
    scripts: list[str] = []
    states = iter(("clear", "ok"))

    async def no_notice(_page):
        return False

    async def evaluate(_page, script, _arg=None, **_kwargs):
        scripts.append(script)
        return next(states)

    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", no_notice)
    monkeypatch.setattr(toutiao_mod, "_eval", evaluate)

    await publisher._validate_pre_submit(object())
    assert len(scripts) == 2
    assert all("保存失败" not in script for script in scripts)
    assert "title" in scripts[1]
    assert ".ProseMirror" in scripts[1]
    assert "return 'body'" in scripts[1]
    assert "declaration" in scripts[1]
    assert "cover" in scripts[1]
    assert "publish_button" in scripts[1]


@pytest.mark.asyncio
async def test_pre_submit_still_rejects_missing_required_fields(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    publisher._watcher = SimpleNamespace(
        autosave_failure_revision=2, autosave_success_revision=1
    )

    async def no_notice(_page):
        return False

    states = iter(("clear", "title"))

    async def evaluate(*_args, **_kwargs):
        return next(states)

    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", no_notice)
    monkeypatch.setattr(toutiao_mod, "_eval", evaluate)

    with pytest.raises(PlatformDownError, match="标题未正确写入") as caught:
        await publisher._validate_pre_submit(object())
    assert code_of(caught.value) == ErrorCode.PLATFORM_DOWN


@pytest.mark.asyncio
async def test_pre_submit_body_disappears_before_final_submit(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", AsyncMock(return_value=False))
    states = iter(("clear", "body"))
    monkeypatch.setattr(
        toutiao_mod, "_eval", AsyncMock(side_effect=lambda *_args, **_kwargs: next(states))
    )

    with pytest.raises(FormatRepairExhaustedError, match="正文未正确写入") as caught:
        await publisher._validate_pre_submit(object())
    assert code_of(caught.value) == ErrorCode.FORMAT_REPAIR_EXHAUSTED


@pytest.mark.asyncio
async def test_final_checkpoint_failure_prevents_pointer_click(monkeypatch) -> None:
    events: list[str] = []

    class FakeMouse:
        async def move(self, *_args) -> None:
            events.append("move")

        async def down(self) -> None:
            events.append("down")

        async def up(self) -> None:
            events.append("up")

    class FakePage:
        mouse = FakeMouse()

        async def evaluate(self, _script, _arg):
            return {"x": 10.0, "y": 20.0}

    async def reject_checkpoint() -> None:
        raise PlatformDownError("持久化失败")

    with pytest.raises(PlatformDownError, match="持久化失败"):
        await ToutiaoPublisher()._real_click_button(
            FakePage(), "预览并发布", 0.5, before_click=reject_checkpoint
        )
    assert events == []


@pytest.mark.asyncio
async def test_detection_clicks_confirm_once_without_repeating_preview(
    monkeypatch,
) -> None:
    class FakeWatcher:
        publish_last = None
        publish_calls = 0
        waits = 0

        async def wait_for_publish_outcome(self, _timeout: float):
            self.waits += 1
            if self.waits >= 2 and self.publish_last is None:
                self.publish_last = {
                    "code": 0,
                    "msg": "success",
                    "pgc_id": "123456789",
                }
                self.publish_calls = 1
            return self.publish_last

    publisher = ToutiaoPublisher()
    publisher._watcher = FakeWatcher()
    confirm_calls: list[tuple[str, float]] = []
    preview_calls: list[tuple[str, float]] = []

    async def no_fatal(_page):
        return "", None

    async def no_feedback(_page):
        return []

    async def confirm(_page, text: str, timeout: float, *, before_click=None):
        assert before_click is not None
        await before_click()
        confirm_calls.append((text, timeout))
        return True

    async def preview(_page, text: str, timeout: float):
        preview_calls.append((text, timeout))
        return True

    monkeypatch.setattr(publisher, "_classify_page", no_fatal)
    monkeypatch.setattr(publisher, "_visible_publish_feedback_texts", no_feedback)
    monkeypatch.setattr(publisher, "_real_click_publish_confirm", confirm)
    monkeypatch.setattr(publisher, "_real_click_button", preview)

    async def on_step(_step: str, _detail: str):
        return None

    assert await publisher._detect_result_and_extract(
        object(), "测试标题", set(), on_step
    ) == ("https://www.toutiao.com/item/123456789/")
    assert confirm_calls == [("确认发布", 0.5)]
    assert preview_calls == []


@pytest.mark.asyncio
async def test_detection_does_not_consume_preview_receipt_as_confirmation(
    monkeypatch,
) -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = {
        "confirmation_boundary": {"context_css": ".fixture"},
    }
    watcher = _DraftAPIWatcher(object())
    watcher.arm_final_submit("preview")
    watcher.publish_last = {
        "code": 0,
        "msg": "preview accepted",
        "pgc_id": "111111111",
    }
    watcher.publish_calls = 1
    publisher._watcher = watcher
    phases: list[str] = []

    async def no_fatal(_page):
        return "", None

    async def no_feedback(_page):
        return []

    async def confirm(_page, _text: str, _timeout: float, *, before_click=None):
        assert before_click is not None
        await before_click()
        phases.append(watcher.final_submit_phase)
        assert watcher.publish_last is None
        watcher.publish_last = {
            "code": 0,
            "msg": "confirmation accepted",
            "pgc_id": "222222222",
        }
        watcher.publish_calls = 1
        watcher._publish_outcome_ready.set()  # noqa: SLF001
        publisher._publish_confirm_target_state = "clicked"  # noqa: SLF001
        return True

    monkeypatch.setattr(publisher, "_classify_page", no_fatal)
    monkeypatch.setattr(publisher, "_visible_publish_feedback_texts", no_feedback)
    monkeypatch.setattr(publisher, "_real_click_publish_confirm", confirm)

    steps: list[tuple[str, str]] = []

    async def on_step(step: str, detail: str) -> None:
        steps.append((step, detail))

    assert await publisher._detect_result_and_extract(
        object(), "测试标题", set(), on_step
    ) == "https://www.toutiao.com/item/222222222/"
    assert phases == ["confirmation"]
    assert steps == [("确认今日头条最终发布", "final_submit_continuation")]
    assert publisher._accepted_post_id == "222222222"  # noqa: SLF001


@pytest.mark.asyncio
async def test_watcher_can_wait_for_late_publish_outcome() -> None:
    watcher = _DraftAPIWatcher(object())

    class DelayedResponse:
        url = "https://mp.toutiao.com/mp/agw/article/publish?_signature=test"
        status = 200

        def __init__(self) -> None:
            self.started = asyncio.Event()
            self.release = asyncio.Event()

        async def text(self) -> str:
            self.started.set()
            await self.release.wait()
            return '{"code":0,"message":"success","data":{"pgc_id":"123456"}}'

    response = DelayedResponse()
    parse_task = asyncio.create_task(watcher._handle_response(response))
    await response.started.wait()

    async def complete_later() -> None:
        await asyncio.sleep(0.01)
        response.release.set()

    task = asyncio.create_task(complete_later())
    assert await watcher.wait_for_publish_outcome(0.2) == {
        "code": 0,
        "msg": "success",
        "pgc_id": "123456",
    }
    await task
    await parse_task


@pytest.mark.asyncio
async def test_post_submit_diagnostic_binds_exact_final_request_object() -> None:
    watcher = _DraftAPIWatcher(object())
    url = "https://mp.toutiao.com/mp/agw/article/publish?_signature=test"

    class Request:
        resource_type = "fetch"

        def __init__(self) -> None:
            self.url = url

    class Response:
        status = 200

        def __init__(self, request) -> None:
            self.url = url
            self.request = request

        async def text(self) -> str:
            return '{"code":0,"message":"success","data":{"pgc_id":"123456"}}'

    old_request = Request()
    current_request = Request()
    watcher.arm_final_submit()
    await watcher._handle_response(Response(old_request))
    assert watcher.final_submit_diagnostic() == ("none", "none")
    assert watcher.publish_last is None
    assert watcher.publish_calls == 0

    watcher._on_request(current_request)
    assert watcher.final_submit_diagnostic() == ("sent_no_response", "none")
    await watcher._handle_response(Response(current_request))
    assert watcher.final_submit_diagnostic() == ("response_2xx", "accepted")
    assert watcher.publish_last == {
        "code": 0,
        "msg": "success",
        "pgc_id": "123456",
    }


@pytest.mark.asyncio
async def test_old_publish_response_finishing_after_arm_does_not_leak_receipt() -> None:
    watcher = _DraftAPIWatcher(object())
    url = "https://mp.toutiao.com/mp/agw/article/publish?_signature=test"
    release_body = asyncio.Event()
    body_started = asyncio.Event()

    class Request:
        resource_type = "fetch"

        def __init__(self) -> None:
            self.url = url

    class Response:
        status = 200
        request = Request()

        def __init__(self) -> None:
            self.url = url

        async def text(self) -> str:
            body_started.set()
            await release_body.wait()
            return '{"code":0,"message":"success"}'

    parse_task = asyncio.create_task(watcher._handle_response(Response()))
    await body_started.wait()
    watcher.arm_final_submit()
    release_body.set()
    await parse_task

    assert watcher.publish_last is None
    assert watcher._publish_outcome_pending == 0
    assert not watcher._publish_outcome_ready.is_set()


@pytest.mark.asyncio
async def test_preview_body_finishing_after_confirmation_rearm_is_ignored() -> None:
    watcher = _DraftAPIWatcher(object())
    watcher.arm_final_submit("preview")
    url = "https://mp.toutiao.com/mp/agw/article/publish?_signature=test"
    release_body = asyncio.Event()
    body_started = asyncio.Event()

    class Request:
        resource_type = "fetch"

        def __init__(self) -> None:
            self.url = url

    request = Request()
    watcher._on_request(request)  # noqa: SLF001

    class Response:
        status = 200

        def __init__(self) -> None:
            self.url = url
            self.request = request

        async def text(self) -> str:
            body_started.set()
            await release_body.wait()
            return '{"code":0,"message":"success","data":{"pgc_id":"111111"}}'

    parse_task = asyncio.create_task(watcher._handle_response(Response()))  # noqa: SLF001
    await body_started.wait()
    watcher.arm_final_submit("confirmation")
    release_body.set()
    await parse_task

    assert watcher.final_submit_phase == "confirmation"
    assert watcher.final_submit_diagnostic() == ("none", "none")
    assert watcher.publish_last is None
    assert watcher.publish_calls == 0


@pytest.mark.asyncio
async def test_post_submit_unknown_diagnostic_is_fixed_and_does_not_accept_list(
    monkeypatch,
) -> None:
    publisher = ToutiaoPublisher()
    watcher = _DraftAPIWatcher(object())
    watcher.arm_final_submit()
    publisher._watcher = watcher
    records: list[dict[str, str]] = []

    async def candidate_cards(*_args, **_kwargs):
        return "candidate_cards_visible"

    monkeypatch.setattr(toutiao_mod, "_eval", candidate_cards)
    monkeypatch.setattr(
        toutiao_mod._log, "warning",
        lambda _message, *, extra: records.append(extra["fields"]),
    )
    page = SimpleNamespace(url="https://mp.toutiao.com/profile_v4/graphic/articles")

    await publisher._record_post_submit_unknown(page)

    assert await publisher.post_submit_diagnostic(page) == {
        "postSubmitRequestState": "none",
        "postSubmitBusinessState": "none",
        "postSubmitRoute": "content_list",
        "postSubmitListSurface": "candidate_cards_visible",
        "postSubmitPhase": "preview",
        "postSubmitConfirmationState": "not_attempted",
        "postSubmitReceiptPostID": "none",
    }

    assert records == [{
        "post_submit_request_state": "none",
        "post_submit_business_state": "none",
        "post_submit_route": "content_list",
        "post_submit_list_surface": "candidate_cards_visible",
        "post_submit_phase": "preview",
        "post_submit_confirmation_state": "not_attempted",
        "post_submit_receipt_post_id": "none",
    }]
    assert getattr(publisher, "_submission_receipt", None) is None
    assert _post_submit_route_class(
        "https://mp.toutiao.com/profile_v4/graphic/publish"
    ) == "editor"
    assert _post_submit_route_class("https://example.test/list") == "other"

    publisher._watcher = None
    assert await publisher.post_submit_diagnostic(page) == {
        "postSubmitRequestState": "unavailable",
        "postSubmitBusinessState": "unavailable",
        "postSubmitRoute": "content_list",
        "postSubmitListSurface": "candidate_cards_visible",
        "postSubmitPhase": "unavailable",
        "postSubmitConfirmationState": "not_attempted",
        "postSubmitReceiptPostID": "unavailable",
    }


@pytest.mark.asyncio
async def test_uncertain_final_click_logs_once_after_checkpoint_without_reclick(
    monkeypatch,
) -> None:
    publisher = ToutiaoPublisher()
    page = SimpleNamespace(url="https://mp.toutiao.com/profile_v4/graphic/publish")
    clicks = 0
    steps: list[str] = []
    diagnostic = AsyncMock()

    async def no_op(*_args, **_kwargs):
        return None

    async def feedback(_page):
        return []

    async def uncertain(_page, _text, _timeout, *, before_click):
        nonlocal clicks
        await before_click()
        clicks += 1
        raise UnknownError("click dispatch uncertain")

    async def checkpoint(_step, detail):
        steps.append(detail)

    monkeypatch.setattr(publisher, "_dismiss_draft_recovery", no_op)
    monkeypatch.setattr(publisher, "_dismiss_toasts", no_op)
    monkeypatch.setattr(publisher, "_remove_autosave_toast_guard", no_op)
    monkeypatch.setattr(publisher, "_visible_publish_feedback_texts", feedback)
    monkeypatch.setattr(publisher, "_real_click_button", uncertain)
    monkeypatch.setattr(publisher, "_record_post_submit_unknown", diagnostic)

    with pytest.raises(UnknownError):
        await publisher._click_publish_and_extract(page, "title", checkpoint)
    assert clicks == 1
    assert steps == [toutiao_mod.SUBMIT_STATE_FINAL_STARTED]
    diagnostic.assert_awaited_once_with(page)


@pytest.mark.asyncio
async def test_late_code_zero_wins_over_unrelated_review_text(monkeypatch) -> None:
    class LateSuccessWatcher:
        def __init__(self) -> None:
            self.publish_last = None
            self.publish_calls = 0

        async def wait_for_publish_outcome(self, _timeout: float):
            self.publish_last = {
                "code": 0,
                "msg": "success",
                "pgc_id": "1798123456789012345",
            }
            self.publish_calls = 1
            return self.publish_last

    publisher = ToutiaoPublisher()
    publisher._watcher = LateSuccessWatcher()

    async def no_fatal(_page):
        return "", None

    async def old_review_text(_page):
        return ["审核未通过"]

    monkeypatch.setattr(publisher, "_classify_page", no_fatal)
    monkeypatch.setattr(publisher, "_visible_publish_feedback_texts", old_review_text)

    url = await publisher._detect_result_and_extract(object(), "测试标题", set())
    assert url == "https://www.toutiao.com/item/1798123456789012345/"


@pytest.mark.asyncio
async def test_code_zero_without_pgc_id_is_accepted_without_management_lookup(
    monkeypatch,
) -> None:
    class SuccessWithoutIDWatcher:
        publish_last = {"code": 0, "msg": "success", "pgc_id": ""}
        publish_calls = 1

        async def wait_for_publish_outcome(self, _timeout: float):
            return self.publish_last

    publisher = ToutiaoPublisher()
    publisher._watcher = SuccessWithoutIDWatcher()

    async def no_fatal(_page):
        return "", None

    async def find_by_title(*_args, **_kwargs):
        raise AssertionError("不得通过内容管理列表按标题推断本次成功")

    monkeypatch.setattr(publisher, "_classify_page", no_fatal)
    monkeypatch.setattr(publisher, "_extract_article_url", find_by_title)

    assert await publisher._detect_result_and_extract(object(), "测试标题", set()) == ""
    assert publisher._submission_receipt == "publish_api_accepted"


@pytest.mark.asyncio
async def test_toutiao_body_guard_unknown_marker_does_not_reacquire(monkeypatch) -> None:
    publisher = ToutiaoPublisher()
    publisher._body_editor = object()  # noqa: SLF001
    monkeypatch.setattr(publisher, "_body_editor_state", AsyncMock(return_value="ready"))
    monkeypatch.setattr(
        publisher, "_marked_body_editor_state", AsyncMock(return_value="unknown")
    )
    resolver = AsyncMock()
    monkeypatch.setattr(publisher, "_resolve_body_editor", resolver)
    clock = iter([0.0, 0.0, 16.0])
    monkeypatch.setattr(toutiao_mod, "_loop_now", lambda: next(clock))
    substages: list[str] = []
    monkeypatch.setattr(toutiao_mod.bk, "mark_failure_substage", substages.append)

    with pytest.raises(PlatformDownError, match="最终提交前中止"):
        await publisher._ensure_body_editor_ready(object())

    resolver.assert_not_awaited()
    assert substages == ["editor_load_timeout"]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("failed_step", "expected_stage", "expected_substage"),
    [
        ("_install_editor_optional_config_guard", "editor_navigation", "toutiao_editor_guard"),
        ("_open_editor", "editor_navigation", "toutiao_editor_open"),
        ("_classify_page", "editor_navigation", "toutiao_editor_classify"),
        ("_wait_for_editor_ready", "editor_navigation", "toutiao_editor_ready_wait"),
        ("_dismiss_desktop_notice_and_recover_editor", "editor_prepare", "toutiao_notice_recovery"),
        ("_dismiss_draft_recovery", "editor_prepare", "toutiao_draft_recovery"),
        ("_dismiss_toasts", "editor_prepare", "toutiao_editor_prewrite_toasts"),
        ("_ensure_body_editor_ready", "editor_prepare", "toutiao_editor_prewrite_body"),
        ("_clear_editor_draft", "editor_prepare", "toutiao_draft_clear"),
    ],
)
async def test_toutiao_editor_failures_emit_bounded_pre_submit_diagnostics(
    monkeypatch, failed_step: str, expected_stage: str, expected_substage: str,
) -> None:
    publisher = ToutiaoPublisher()
    page = SimpleNamespace(wait_for_load_state=AsyncMock())
    for name, result in (
        ("_install_editor_optional_config_guard", None),
        ("_remove_editor_optional_config_guard", None),
        ("_open_editor", None),
        ("_classify_page", ("ok", None)),
        ("_warmup_real_input", None),
        ("_wait_for_editor_ready", None),
        ("_dismiss_desktop_notice_and_recover_editor", None),
        ("_dismiss_draft_recovery", None),
        ("_dismiss_toasts", None),
        ("_ensure_body_editor_ready", None),
        ("_clear_editor_draft", None),
    ):
        monkeypatch.setattr(publisher, name, AsyncMock(return_value=result))
    monkeypatch.setattr(
        publisher, failed_step, AsyncMock(side_effect=PlatformDownError("fixture failure")),
    )
    publisher._fill_title = AsyncMock(side_effect=AssertionError("title write must not start"))
    publisher._click_publish_and_extract = AsyncMock(
        side_effect=AssertionError("final submit must not start")
    )
    trace = toutiao_mod.bk.start_pre_submit_trace()
    try:
        with pytest.raises(PlatformDownError):
            await publisher._run(page, Article(title="fixture"), PublishOpts(dry_run=True))
        assert trace.stage == expected_stage
        assert trace.failure_substage == expected_substage
    finally:
        toutiao_mod.bk.clear_pre_submit_trace()

@pytest.mark.asyncio
@pytest.mark.parametrize("invalid_kind", ("damaged", "missing"))
async def test_candidate_rule_load_failure_stops_before_page_actions(
    monkeypatch, tmp_path, invalid_kind: str,
) -> None:
    publisher = ToutiaoPublisher()
    publisher._expected_candidate_account = "fixture-account"

    if invalid_kind == "damaged":
        def invalid_rules(**_kwargs):
            raise ValueError("synthetic configuration detail")
    else:
        from app.publishers.page_rules import load_toutiao_page_rules

        def invalid_rules(**_kwargs):
            return load_toutiao_page_rules(path=tmp_path / "missing-rule.json")

    monkeypatch.setattr(toutiao_mod, "load_toutiao_page_rules", invalid_rules)
    with pytest.raises(PlatformDownError, match="候选页面规则不可用") as caught:
        await publisher._run(
            object(), Article(title="fixture"),
            PublishOpts(dry_run=True, desktop_execution=True),
        )
    assert "synthetic configuration detail" not in str(caught.value)
    assert "missing-rule.json" not in str(caught.value)
    assert caught.value.__cause__ is None


@pytest.mark.asyncio
async def test_native_paste_unchanged_editor_records_unaccepted(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = toutiao_mod.load_toutiao_page_rules(  # noqa: SLF001
        version="2026-12-06.2"
    )

    async def noop(*_args, **_kwargs):
        return None

    class FakePage:
        url = "https://mp.toutiao.com/profile_v4/graphic/publish"
        context = SimpleNamespace(grant_permissions=noop)
        keyboard = SimpleNamespace(press=noop)

    tick = iter((0.0, 3.0))
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value="<p></p>"))
    monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
    monkeypatch.setattr(publisher, "_freeze_candidate_body_node", AsyncMock(return_value="frozen"))
    monkeypatch.setattr(publisher, "_same_frozen_body_node", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_marked_body_editor_state", AsyncMock(return_value="present"))
    monkeypatch.setattr(publisher, "_write_html_insert_command", AsyncMock(return_value=False))
    monkeypatch.setattr(toutiao_mod, "_eval", AsyncMock(return_value=True))
    monkeypatch.setattr(toutiao_mod, "_loop_now", lambda: next(tick))

    assert await publisher._write_html_native_paste(FakePage(), "<p>安全正文</p>") is False  # noqa: SLF001
    assert publisher._native_paste_substage == "html_paste_unaccepted"  # noqa: SLF001


@pytest.mark.asyncio
async def test_native_paste_lost_route_is_not_called_unaccepted(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = toutiao_mod.load_toutiao_page_rules(  # noqa: SLF001
        version="2026-12-06.2"
    )

    async def noop(*_args, **_kwargs):
        return None

    class FakePage:
        url = "https://mp.toutiao.com/profile_v4/graphic/publish"
        context = SimpleNamespace(grant_permissions=noop)

        async def press(self, _key):
            self.url = "https://mp.toutiao.com/"

        keyboard = None

    page = FakePage()
    page.keyboard = SimpleNamespace(press=page.press)
    tick = iter((0.0, 3.0))
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value="<p></p>"))
    monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
    monkeypatch.setattr(publisher, "_freeze_candidate_body_node", AsyncMock(return_value="frozen"))
    monkeypatch.setattr(publisher, "_same_frozen_body_node", AsyncMock(return_value=True))
    fallback = AsyncMock(side_effect=AssertionError("changed route must not receive another write"))
    monkeypatch.setattr(publisher, "_write_html_insert_command", fallback)
    monkeypatch.setattr(toutiao_mod, "_eval", AsyncMock(return_value=True))
    monkeypatch.setattr(toutiao_mod, "_loop_now", lambda: next(tick))

    assert await publisher._write_html_native_paste(page, "<p>安全正文</p>") is False  # noqa: SLF001
    assert publisher._native_paste_substage == "html_paste_route_changed"  # noqa: SLF001
    fallback.assert_not_awaited()

@pytest.mark.asyncio
async def test_native_paste_rebuilt_marker_blocks_fallback(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = toutiao_mod.load_toutiao_page_rules(  # noqa: SLF001
        version="2026-12-06.2"
    )

    async def noop(*_args, **_kwargs):
        return None

    class FakePage:
        url = "https://mp.toutiao.com/profile_v4/graphic/publish"
        context = SimpleNamespace(grant_permissions=noop)
        keyboard = SimpleNamespace(press=noop)

    fallback = AsyncMock(side_effect=AssertionError("replaced editor must not receive fallback"))
    tick = iter((0.0, 3.0))
    monkeypatch.setattr(publisher, "_body_eval", AsyncMock(return_value="<p></p>"))
    monkeypatch.setattr(publisher, "_focus_editor", AsyncMock())
    monkeypatch.setattr(publisher, "_freeze_candidate_body_node", AsyncMock(return_value="frozen"))
    monkeypatch.setattr(publisher, "_same_frozen_body_node", AsyncMock(return_value=True))
    monkeypatch.setattr(publisher, "_marked_body_editor_state", AsyncMock(return_value="missing"))
    monkeypatch.setattr(publisher, "_write_html_insert_command", fallback)
    monkeypatch.setattr(toutiao_mod, "_eval", AsyncMock(return_value=True))
    monkeypatch.setattr(toutiao_mod, "_loop_now", lambda: next(tick))

    assert await publisher._write_html_native_paste(FakePage(), "<p>安全正文</p>") is False  # noqa: SLF001
    assert publisher._native_paste_substage == "html_paste_marker_missing"  # noqa: SLF001
    fallback.assert_not_awaited()


@pytest.mark.asyncio
async def test_detect_result_marks_final_request_and_receipt_on_accept_and_reject(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ToutiaoPublisher()
    publisher._watcher = SimpleNamespace(
        publish_last={"code": 0, "msg": "success", "pgc_id": "7648584947908739594"},
        wait_for_publish_outcome=AsyncMock(),
    )
    monkeypatch.setattr(publisher, "_classify_page", AsyncMock(return_value=("ok", None)))
    trace = bk.start_pre_submit_trace()
    try:
        url = await publisher._detect_result_and_extract(object(), "测试标题")
        assert url == "https://www.toutiao.com/item/7648584947908739594/"
        actual = _pre_submit_diagnostic(trace)
        assert actual.final_request_status == "response_observed"
        assert actual.final_receipt_status == "business_accepted"
    finally:
        bk.clear_pre_submit_trace()

    publisher._watcher = SimpleNamespace(
        publish_last={"code": 1234, "msg": "文章内容过短", "pgc_id": ""},
        wait_for_publish_outcome=AsyncMock(),
    )
    trace = bk.start_pre_submit_trace()
    try:
        with pytest.raises(ContentRejectedError):
            await publisher._detect_result_and_extract(object(), "测试标题")
        actual = _pre_submit_diagnostic(trace)
        assert actual.final_request_status == "failed"
        assert actual.final_receipt_status == "business_rejected"
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("request_state", "business_state", "expected_request", "expected_receipt"),
    [
        ("response_2xx", "accepted", "response_observed", "business_accepted"),
        ("response_2xx", "rejected", "response_observed", "business_rejected"),
        ("response_non2xx", "http_failure", "failed", "business_rejected"),
        ("sent_no_response", "none", "dispatched", None),
        ("request_failed", "none", "failed", None),
        ("none", "none", None, None),
    ],
)
async def test_record_post_submit_unknown_syncs_pre_submit_trace(
    monkeypatch: pytest.MonkeyPatch,
    request_state: str,
    business_state: str,
    expected_request: str | None,
    expected_receipt: str | None,
) -> None:
    publisher = ToutiaoPublisher()
    monkeypatch.setattr(
        publisher,
        "post_submit_diagnostic",
        AsyncMock(return_value={
            "postSubmitRequestState": request_state,
            "postSubmitBusinessState": business_state,
            "postSubmitRoute": "editor",
            "postSubmitListSurface": "not_applicable",
        }),
    )
    trace = bk.start_pre_submit_trace()
    try:
        await publisher._record_post_submit_unknown(object())
        actual = _pre_submit_diagnostic(trace)
        assert actual.final_request_status == expected_request
        assert actual.final_receipt_status == expected_receipt
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.asyncio
async def test_record_post_submit_unknown_does_not_downgrade_loaded_destination(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ToutiaoPublisher()
    monkeypatch.setattr(
        publisher,
        "post_submit_diagnostic",
        AsyncMock(return_value={
            "postSubmitRequestState": "response_2xx",
            "postSubmitBusinessState": "accepted",
            "postSubmitRoute": "content_list",
            "postSubmitListSurface": "candidate_cards_visible",
        }),
    )
    trace = bk.start_pre_submit_trace()
    try:
        bk.mark_final_receipt_status("loaded_destination")
        await publisher._record_post_submit_unknown(object())
        assert trace.final_receipt_status == "loaded_destination"
        assert trace.final_request_status == "response_observed"
    finally:
        bk.clear_pre_submit_trace()


def test_parse_publish_outcome_accepts_positive_integer_pgc_id_only() -> None:
    parsed = toutiao_mod._parse_publish_outcome(
        '{"code":0,"message":"success","data":{"pgc_id":7648584947908739594}}'
    )
    assert parsed == {"code": 0, "msg": "success", "pgc_id": "7648584947908739594"}
    assert toutiao_mod._parse_publish_outcome(
        '{"code":0,"data":{"pgc_id":true}}'
    ) == {"code": 0, "msg": "", "pgc_id": ""}
    assert toutiao_mod._parse_publish_outcome(
        '{"code":0,"data":{"pgc_id":0}}'
    ) == {"code": 0, "msg": "", "pgc_id": ""}
