"""Offline tests for final-click navigation evidence; no platform submit occurs."""

from __future__ import annotations

import asyncio
import time
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.api import publish as publish_api
from app.debugdump import _diagnostic_control_class, _diagnostic_phase
from app.errors import (
    AccountBannedError, CaptchaError, ContentRejectedError, ErrorCode,
    FormatRepairExhaustedError, LoginRequiredError, PlatformDownError,
    RateLimitError, UnknownError, UnsupportedError,
)
from app.api.publish import (
    _capture_error_detail,
    _publisher_exception_code,
    _record_missing_navigation,
    _reviewed_observation_timeout,
)
from app.post_submit_navigation import (
    NavigationEvidence,
    PostSubmitNavigationObserver,
    classify_loaded_article_page,
    install_observer,
    note_final_publish_click,
    reset_observer,
)
from app.publishers import browserkit as bk
from app.publishers.weixin_mp import WeixinMpPublisher
from app.publishers.zhihu import ZhihuPublisher
from app.schemas import Account, Article, PublishOpts, PublishRequest, PublishResult


def test_pre_submit_title_failure_keeps_control_class_and_retryable_code() -> None:
    detail = _capture_error_detail(ErrorCode.PLATFORM_DOWN, "title_input")

    assert _publisher_exception_code(
        RuntimeError("private"), checkpointed=False, stage="title_input",
    ) == (
        ErrorCode.PLATFORM_DOWN
    )
    assert _publisher_exception_code(
        PlatformDownError("private"), checkpointed=False, stage="title_input",
    ) == ErrorCode.PLATFORM_DOWN
    assert _diagnostic_phase(detail, ErrorCode.PLATFORM_DOWN.value) == "title"
    assert _diagnostic_control_class(
        detail, ErrorCode.PLATFORM_DOWN.value,
    ) == "title_control"


def test_untyped_exception_after_final_checkpoint_remains_unknown() -> None:
    assert _publisher_exception_code(
        RuntimeError("private"), checkpointed=True, stage="title_input",
    ) == (
        ErrorCode.UNKNOWN
    )
    assert _publisher_exception_code(
        RuntimeError("private"), checkpointed=False, stage="publish_control",
    ) == ErrorCode.UNKNOWN


@pytest.mark.asyncio
async def test_publish_api_maps_untyped_title_control_failure_before_checkpoint(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    class Publisher:
        async def publish(self, *_args, **_kwargs):
            bk.mark_pre_submit_stage("title_input")
            raise RuntimeError("private driver detail")

    class Page:
        url = "https://zhuanlan.zhihu.com/write"

        def on(self, *_args) -> None:
            return None

        def remove_listener(self, *_args) -> None:
            return None

        async def close(self) -> None:
            return None

    page = Page()
    context = SimpleNamespace(
        apply_cookies=AsyncMock(), new_page=AsyncMock(return_value=page),
    )
    lease = SimpleNamespace(context=context)
    pool = SimpleNamespace(
        acquire=AsyncMock(return_value=lease), release=AsyncMock(),
    )
    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=pool)))
    capture = AsyncMock(return_value=None)
    monkeypatch.setattr(publish_api.registry, "autodiscover", lambda: None)
    monkeypatch.setattr(publish_api.registry, "get", lambda _code: Publisher())
    monkeypatch.setattr(publish_api.FailureRecorder, "capture", capture)

    result = await publish_api.publish(
        PublishRequest(
            platform_code="zhihu",
            account=Account(id=1, platform_code="zhihu"),
            article=Article(title="完整标题", content="正文" * 30),
        ),
        request,
    )

    assert result.error_code == ErrorCode.PLATFORM_DOWN
    assert result.pre_submit_diagnostic is not None
    assert result.pre_submit_diagnostic.stage == "title_input"
    assert capture.await_args.args[:2] == (
        ErrorCode.PLATFORM_DOWN.value, "标题控件写入未确认",
    )
    pool.release.assert_awaited_once_with(lease)


@pytest.mark.asyncio
async def test_missing_navigation_diagnostic_cannot_change_outcome() -> None:
    recorder = AsyncMock(side_effect=RuntimeError("probe failed"))
    publisher = SimpleNamespace(_record_post_submit_unknown=recorder)
    page = object()
    await _record_missing_navigation(publisher, page, "toutiao")
    recorder.assert_awaited_once_with(page)
    recorder.reset_mock()
    await _record_missing_navigation(publisher, page, "zhihu")
    recorder.assert_not_awaited()


@pytest.mark.asyncio
async def test_sohu_missing_navigation_persists_only_fixed_result() -> None:
    publisher = SimpleNamespace(
        _online_page_rules={"rules_version": "2026-12-06.2"},
        _record_post_submit_unknown=AsyncMock(return_value={
            "sohuResult": "review_pending", "body": "private content",
        }),
    )
    diagnostic = await _record_missing_navigation(publisher, object(), "sohu")
    assert diagnostic is not None
    assert diagnostic.model_dump() == {"sohu_result": "review_pending"}
    assert PublishResult(post_submit_diagnostic=diagnostic).model_dump()[
        "post_submit_diagnostic"
    ] == {"sohu_result": "review_pending"}
    assert "private" not in diagnostic.model_dump_json()

    publisher._record_post_submit_unknown.return_value = {"sohuResult": "raw page data"}
    diagnostic = await _record_missing_navigation(publisher, object(), "sohu")
    assert diagnostic is not None
    assert diagnostic.model_dump() == {"sohu_result": "unavailable"}

    publisher._record_post_submit_unknown.side_effect = RuntimeError("private")
    diagnostic = await _record_missing_navigation(publisher, object(), "sohu")
    assert diagnostic is not None
    assert diagnostic.model_dump() == {"sohu_result": "unavailable"}


@pytest.mark.asyncio
@pytest.mark.parametrize("online_rules_enabled", [False, True])
async def test_baijiahao_missing_navigation_persists_only_fixed_categories(
    online_rules_enabled: bool,
) -> None:
    publisher = SimpleNamespace(
        _online_rules_enabled=online_rules_enabled,
        _record_post_submit_unknown=AsyncMock(return_value={
            "baijiaRoute": "clue",
            "baijiaRequestState": "response_2xx",
            "baijiaBusinessState": "accepted",
            "baijiaArticleLink": "matched",
            "baijiaStatusMarker": "reviewing",
            "rawBody": "secret article body",
        }),
    )
    diagnostic = await _record_missing_navigation(publisher, object(), "baijiahao")
    assert diagnostic is not None
    expected = {
        "baijia_route": "clue",
        "baijia_request_state": "response_2xx",
        "baijia_business_state": "accepted",
        "baijia_article_link": "matched",
        "baijia_status_marker": "reviewing",
    }
    assert diagnostic.model_dump() == expected
    assert PublishResult(post_submit_diagnostic=diagnostic).model_dump()[
        "post_submit_diagnostic"
    ] == expected
    assert "secret" not in diagnostic.model_dump_json()

    publisher._record_post_submit_unknown.return_value = {
        "baijiaRoute": "https://baijiahao.baidu.com/builder/rc/clue",
        "baijiaRequestState": "raw",
        "baijiaBusinessState": 123,
        "baijiaArticleLink": "1880725322464123451",
        "baijiaStatusMarker": "正在审核原文",
    }
    diagnostic = await _record_missing_navigation(publisher, object(), "baijiahao")
    assert diagnostic is not None
    assert diagnostic.model_dump() == {
        "baijia_route": "unavailable",
        "baijia_request_state": "unavailable",
        "baijia_business_state": "unavailable",
        "baijia_article_link": "unavailable",
        "baijia_status_marker": "unavailable",
    }

    publisher._record_post_submit_unknown.side_effect = RuntimeError("secret")
    diagnostic = await _record_missing_navigation(publisher, object(), "baijiahao")
    assert diagnostic is not None
    assert diagnostic.model_dump() == {
        "baijia_route": "unavailable",
        "baijia_request_state": "unavailable",
        "baijia_business_state": "unavailable",
        "baijia_article_link": "unavailable",
        "baijia_status_marker": "unavailable",
    }


@pytest.mark.asyncio
async def test_baijiahao_missing_navigation_uses_public_diagnostic_fallback() -> None:
    publisher = SimpleNamespace(
        _online_rules_enabled=False,
        post_submit_diagnostic=AsyncMock(return_value={
            "baijiaRoute": "clue",
            "baijiaRequestState": "response_2xx",
            "baijiaBusinessState": "accepted",
            "baijiaArticleLink": "absent",
            "baijiaStatusMarker": "reviewing",
        }),
    )

    diagnostic = await _record_missing_navigation(publisher, object(), "baijiahao")

    assert diagnostic is not None
    assert diagnostic.model_dump() == {
        "baijia_route": "clue",
        "baijia_request_state": "response_2xx",
        "baijia_business_state": "accepted",
        "baijia_article_link": "absent",
        "baijia_status_marker": "reviewing",
    }


class _Heading:
    def __init__(self, text: str, visible: bool = True) -> None:
        self.text = text
        self.visible = visible

    async def is_visible(self) -> bool:
        return self.visible

    async def inner_text(self) -> str:
        return self.text


class _Headings:
    def __init__(self, headings: list[_Heading]) -> None:
        self.headings = headings

    async def count(self) -> int:
        return len(self.headings)

    def nth(self, index: int) -> _Heading:
        return self.headings[index]


class _Page:
    def __init__(self, url: str, headings: list[_Heading] | None = None, ready: str = "complete") -> None:
        self.url = url
        self.headings = headings or []
        self.ready = ready
        self.listeners: dict[str, list] = {}

    def on(self, name: str, callback) -> None:
        self.listeners.setdefault(name, []).append(callback)

    def remove_listener(self, name: str, callback) -> None:
        self.listeners[name].remove(callback)

    def popup(self, page: "_Page") -> None:
        for callback in self.listeners.get("popup", []):
            callback(page)

    def is_closed(self) -> bool:
        return False

    async def evaluate(self, _expression: str) -> str:
        return self.ready

    def locator(self, _selector: str) -> _Headings:
        return _Headings(self.headings)


class _Publisher:
    async def classify_post_submit_navigation(self, page: _Page, article: Article) -> str | None:
        return await classify_loaded_article_page(page, article.title, "zhihu")


class _ZhihuLocator:
    def __init__(self, *, count: int = 0, text: str = "", visible: bool = True) -> None:
        self._count = count
        self._text = text
        self._visible = visible

    async def count(self) -> int:
        return self._count

    async def is_visible(self) -> bool:
        return self._visible

    async def inner_text(self) -> str:
        return self._text


class _ZhihuArticlePage:
    def __init__(
        self, url: str, *, title: str = "本次标题", ready: str = "interactive",
        article_count: int = 1, title_count: int = 1, blocked: bool = False,
    ) -> None:
        self.url = url
        self.ready = ready
        self.title = title
        self.article_count = article_count
        self.title_count = title_count
        self.blocked = blocked
        self.listeners: dict[str, list] = {}

    def on(self, name: str, callback) -> None:
        self.listeners.setdefault(name, []).append(callback)

    def remove_listener(self, name: str, callback) -> None:
        self.listeners[name].remove(callback)

    def is_closed(self) -> bool:
        return False

    async def evaluate(self, expression: str) -> str:
        assert expression == "document.readyState"
        return self.ready

    def locator(self, selector: str) -> _ZhihuLocator:
        if selector == "article:visible":
            return _ZhihuLocator(count=self.article_count)
        if selector == "h1.Post-Title:visible":
            return _ZhihuLocator(count=self.title_count, text=self.title)
        return _ZhihuLocator(count=1 if self.blocked else 0)


def test_pinned_observation_windows_preserve_legacy_attempts() -> None:
    assert _reviewed_observation_timeout("toutiao", "2026-12-05.4") == 150
    assert _reviewed_observation_timeout("toutiao", "2026-12-05.3") == 30
    assert _reviewed_observation_timeout("sohu", "2026-12-05.2") == 120
    assert _reviewed_observation_timeout("sohu", "2026-12-05.1") == 30
    assert _reviewed_observation_timeout("zhihu", "2026-11-26.3") == 30
    assert _reviewed_observation_timeout("toutiao", "invalid") == 30


def test_observation_window_is_bounded() -> None:
    for invalid in (-1, 0, 181, True, "150"):
        with pytest.raises(ValueError):
            PostSubmitNavigationObserver(
                platform_code="toutiao", article=Article(title="本次标题"),
                publisher=_Publisher(), checkpointed=lambda: True,
                timeout_s=invalid,
            )


def test_observer_uses_pinned_window_after_final_click() -> None:
    async def scenario() -> None:
        source = _Page("https://mp.toutiao.com/profile_v4/graphic/publish")
        observer = PostSubmitNavigationObserver(
            platform_code="toutiao", article=Article(title="本次标题"),
            publisher=_Publisher(), checkpointed=lambda: True, timeout_s=150,
        )
        token = install_observer(observer)
        try:
            before = time.monotonic()
            note_final_publish_click(source)
            assert 149 <= observer._deadline - before <= 151
            assert await observer.wait(0) is None
        finally:
            reset_observer(token)
            await observer.close()

    asyncio.run(scenario())


def test_final_click_requires_durable_checkpoint() -> None:
    async def scenario() -> None:
        observer = PostSubmitNavigationObserver(
            platform_code="zhihu", article=Article(title="本次标题"),
            publisher=_Publisher(), checkpointed=lambda: False,
        )
        token = install_observer(observer)
        try:
            with pytest.raises(UnknownError):
                note_final_publish_click(_Page("https://zhuanlan.zhihu.com/write"))
            assert not observer.armed
        finally:
            reset_observer(token)
            await observer.close()

    asyncio.run(scenario())


def test_same_tab_navigation_needs_loaded_matching_article() -> None:
    async def scenario() -> None:
        source = _Page("https://zhuanlan.zhihu.com/write")
        observer = PostSubmitNavigationObserver(
            platform_code="zhihu", article=Article(title="本次标题"),
            publisher=_Publisher(), checkpointed=lambda: True,
        )
        token = install_observer(observer)
        try:
            note_final_publish_click(source)
            assert await observer.wait(0.01) is None  # editor or old page is not evidence
            source.url = "https://zhuanlan.zhihu.com/p/123456"
            source.headings = [_Heading("旧标题")]
            assert await observer.wait(0.05) is None
            source.headings = [_Heading("本次标题")]
            found = await observer.wait(1)
            assert found is not None
            assert found.kind == "article"
            assert found.page_source == "same_tab"
            assert found.article_url == source.url
        finally:
            reset_observer(token)
            await observer.close()

    asyncio.run(scenario())


def test_popup_must_be_created_after_click_and_loaded() -> None:
    async def scenario() -> None:
        source = _Page("https://zhuanlan.zhihu.com/write")
        old_tab = _Page("https://zhuanlan.zhihu.com/p/111111", [_Heading("本次标题")])
        observer = PostSubmitNavigationObserver(
            platform_code="zhihu", article=Article(title="本次标题"),
            publisher=_Publisher(), checkpointed=lambda: True,
        )
        token = install_observer(observer)
        try:
            note_final_publish_click(source)
            assert old_tab not in observer._popups
            popup = _Page("about:blank", [_Heading("本次标题")], ready="loading")
            source.popup(popup)
            popup.url = "https://zhuanlan.zhihu.com/p/222222"
            assert await observer.wait(0.05) is None
            popup.ready = "complete"
            found = await observer.wait(1)
            assert found is not None
            assert found.page_source == "new_tab"
            assert found.article_url == popup.url
        finally:
            reset_observer(token)
            await observer.close()

    asyncio.run(scenario())


def test_article_helper_rejects_login_wrong_title_and_unloaded_page() -> None:
    async def scenario() -> None:
        page = _Page("https://zhuanlan.zhihu.com/p/123456", [_Heading("本次标题")])
        assert await classify_loaded_article_page(page, "本次标题", "zhihu") == "article"
        page.ready = "loading"
        assert await classify_loaded_article_page(page, "本次标题", "zhihu") is None
        page.ready = "complete"
        page.url = "https://www.zhihu.com/signin"
        assert await classify_loaded_article_page(page, "本次标题", "zhihu") is None
        page.url = "https://zhuanlan.zhihu.com/p/123456"
        assert await classify_loaded_article_page(page, "另一标题", "zhihu") is None

    asyncio.run(scenario())


@pytest.mark.asyncio
async def test_zhihu_post_submit_accepts_interactive_public_post_title() -> None:
    page = _ZhihuArticlePage(
        "https://zhuanlan.zhihu.com/p/123456", title=" 本次\n标题\u200b ",
    )

    assert await ZhihuPublisher().classify_post_submit_navigation(
        page, Article(title="本次 标题"),
    ) == "article"


@pytest.mark.asyncio
async def test_zhihu_observer_accepts_causal_interactive_article_navigation() -> None:
    source = _ZhihuArticlePage("https://zhuanlan.zhihu.com/write")
    observer = PostSubmitNavigationObserver(
        platform_code="zhihu", article=Article(title="本次标题"),
        publisher=ZhihuPublisher(), checkpointed=lambda: True,
    )
    token = install_observer(observer)
    try:
        note_final_publish_click(source)
        source.url = "https://zhuanlan.zhihu.com/p/123456"
        found = await observer.wait(1)
        assert found == NavigationEvidence(
            kind="article", article_url=source.url, page_source="same_tab",
        )
    finally:
        reset_observer(token)
        await observer.close()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("url", "title", "ready", "article_count", "blocked"),
    [
        ("https://zhuanlan.zhihu.com/p/123456", "另一标题", "complete", 1, False),
        ("https://zhuanlan.zhihu.com/p/123456", "本次标题", "loading", 1, False),
        ("https://zhuanlan.zhihu.com/p/123456", "本次标题", "complete", 0, False),
        ("https://zhuanlan.zhihu.com/p/123456", "本次标题", "complete", 1, True),
        ("https://www.zhihu.com/signin", "本次标题", "complete", 1, False),
        ("https://zhuanlan.zhihu.com/p/123456/edit", "本次标题", "complete", 1, False),
        ("https://zhuanlan.zhihu.com/p/123456?source=write", "本次标题", "complete", 1, False),
        ("https://zhuanlan.zhihu.com/p/123456#review", "本次标题", "complete", 1, False),
    ],
    ids=[
        "wrong-title", "loading", "missing-article", "404-or-blocked",
        "login", "editor", "query-not-canonical", "fragment-not-canonical",
    ],
)
async def test_zhihu_post_submit_rejects_unverified_article_surfaces(
    url: str, title: str, ready: str, article_count: int, blocked: bool,
) -> None:
    page = _ZhihuArticlePage(
        url, title=title, ready=ready, article_count=article_count, blocked=blocked,
    )

    assert await ZhihuPublisher().classify_post_submit_navigation(
        page, Article(title="本次标题"),
    ) is None


@pytest.mark.asyncio
async def test_confirmation_resets_completion_and_previous_navigation() -> None:
    page = _Page("https://zhuanlan.zhihu.com/write")
    observer = PostSubmitNavigationObserver(
        platform_code="zhihu", article=Article(title="本次标题"),
        publisher=_Publisher(), checkpointed=lambda: True,
    )
    token = install_observer(observer)
    try:
        with pytest.raises(UnknownError):
            bk.note_final_publish_click_completed(page)
        bk.note_final_publish_click(page)
        assert observer.armed and not observer.final_click_completed
        bk.note_final_publish_click_completed(page)
        assert observer.final_click_completed
        page.popup(_Page("https://zhuanlan.zhihu.com/p/111111", [_Heading("本次标题")]))
        assert await observer.wait(1) is not None
        bk.note_final_publish_click(page)
        assert not observer.final_click_completed and observer.evidence is None
        with pytest.raises(UnknownError):
            bk.note_final_publish_click_completed(_Page(page.url))
        assert not observer.final_click_completed
        bk.note_final_publish_click_completed(page)
        assert observer.final_click_completed
    finally:
        reset_observer(token)
        await observer.close()


@pytest.mark.asyncio
async def test_weixin_confirmation_timeout_invalidates_completed_first_click(monkeypatch):
    page = _Page("https://mp.weixin.qq.com/editor")
    publisher = WeixinMpPublisher()
    observer = PostSubmitNavigationObserver(
        platform_code="weixin_mp", article=Article(title="本次标题"),
        publisher=publisher, checkpointed=lambda: True,
    )
    click = AsyncMock(side_effect=[None, TimeoutError()])
    monkeypatch.setattr(page, "locator", lambda selector: SimpleNamespace(first=SimpleNamespace(click=click)))
    token = install_observer(observer)
    try:
        await publisher._click_initial_publish(page, AsyncMock())
        assert observer.final_click_completed
        with pytest.raises(UnknownError):
            await publisher._click_dialog_publish(page, AsyncMock())
        assert observer.armed and not observer.final_click_completed
        assert click.await_count == 2
    finally:
        reset_observer(token)
        await observer.close()


@pytest.fixture
def run_publish(monkeypatch):
    page = _Page("https://zhuanlan.zhihu.com/write")
    page.close = AsyncMock()
    lease = SimpleNamespace(context=SimpleNamespace(
        apply_cookies=AsyncMock(), new_page=AsyncMock(return_value=page),
    ))
    pool = SimpleNamespace(acquire=AsyncMock(return_value=lease), release=AsyncMock())
    request = SimpleNamespace(app=SimpleNamespace(state=SimpleNamespace(pool=pool)))
    monkeypatch.setattr(publish_api.registry, "autodiscover", lambda: None)
    monkeypatch.setattr(publish_api, "make_on_step", lambda **kwargs: AsyncMock())
    monkeypatch.setattr(publish_api.FailureRecorder, "capture", AsyncMock())
    monkeypatch.setattr("app.post_submit_navigation._POLL_INTERVAL_S", 0.001)
    original_wait = PostSubmitNavigationObserver.wait

    async def short_wait(observer, max_wait_s):
        assert 0 < max_wait_s <= 5
        return await original_wait(observer, min(0.1, max_wait_s))

    monkeypatch.setattr(PostSubmitNavigationObserver, "wait", short_wait)

    async def run(*, stage="completed", navigate=False, error=None, returned=None, body=None, dry_run=False):
        class Publisher(_Publisher):
            _body_write_result = body

            async def publish(self, page, account, article, opts, on_step):
                if stage != "no_checkpoint":
                    await on_step("提交", "final_submit_started")
                if stage not in {"no_checkpoint", "checkpoint"}:
                    bk.note_final_publish_click(page)
                    if stage != "click":
                        bk.note_final_publish_click_completed(page)
                    if stage.startswith("confirm"):
                        await on_step("确认", "final_submit_continuation")
                        if stage != "confirm_changed":
                            bk.note_final_publish_click(page)
                        if stage == "confirmed":
                            bk.note_final_publish_click_completed(page)
                if navigate:
                    page.url = "https://zhuanlan.zhihu.com/p/222222"
                    page.headings = [_Heading(article.title)]
                    await asyncio.sleep(0.02)
                if stage == "rejected_after_click":
                    bk.reject_final_click_success()
                if error is not None:
                    raise error
                return returned or PublishResult()

        monkeypatch.setattr(publish_api.registry, "get", lambda code: Publisher())
        result = await publish_api.publish(PublishRequest(
            platform_code="zhihu", account=Account(id=1, platform_code="zhihu"),
            article=Article(title="本次标题", content="正文" * 30),
            opts=PublishOpts(dry_run=dry_run),
        ), request)
        pool.release.assert_awaited_once_with(lease)
        page.close.assert_awaited_once()
        return result

    return run


@pytest.mark.asyncio
async def test_dry_run_still_requires_body_write_evidence(run_publish):
    result = await run_publish(stage="no_checkpoint", dry_run=True)
    assert result.error_code == ErrorCode.FORMAT_REPAIR_EXHAUSTED
    assert result.submission_receipt is None


@pytest.mark.asyncio
@pytest.mark.parametrize("stage", ["click", "completed"])
async def test_browser_timeout_requires_completed_click(run_publish, stage):
    playwright = pytest.importorskip("playwright.async_api")
    result = await run_publish(stage=stage, error=playwright.TimeoutError("timeout"))
    if stage == "click":
        assert result.error_code == ErrorCode.UNKNOWN
        assert result.submission_receipt is None
    else:
        assert result.error_code is None
        assert result.submission_receipt == "final_click_submitted"


@pytest.mark.asyncio
@pytest.mark.parametrize("error", [None, UnknownError(), TimeoutError()])
async def test_completed_click_without_navigation_is_submitted(run_publish, error):
    result = await run_publish(error=error)
    assert result.error_code is None
    assert result.submission_receipt == "final_click_submitted"
    assert result.url == result.platform_post_id == result.preview_url == ""
    assert result.format_validation is None


@pytest.mark.asyncio
@pytest.mark.parametrize("url, expected_id", [
    ("https://zhuanlan.zhihu.com/p/123456", "123456"),
    ("https://example.invalid/p/123456", ""),
])
async def test_click_only_sanitizes_metadata_and_keeps_format_diagnostic(run_publish, url, expected_id):
    result = await run_publish(
        returned=PublishResult(url=url, preview_url=url, platform_post_id="accepted",
                               submission_receipt="scoped_success_ui"),
        body=bk.BodyWriteResult(reason="missing_body_write_evidence"),
    )
    assert result.error_code is None
    assert result.submission_receipt == "final_click_submitted"
    assert result.platform_post_id == expected_id
    assert result.url == (url if expected_id else "")
    assert result.preview_url == ""
    assert result.format_validation.reason == "missing_body_write_evidence"


@pytest.mark.asyncio
@pytest.mark.parametrize("error_type", [
    ContentRejectedError, RateLimitError, CaptchaError, AccountBannedError,
    LoginRequiredError, PlatformDownError, FormatRepairExhaustedError, UnsupportedError,
])
async def test_explicit_error_wins_even_with_navigation(run_publish, error_type):
    result = await run_publish(navigate=True, error=error_type())
    assert result.error_code == error_type.code
    assert result.submission_receipt is None


@pytest.mark.asyncio
async def test_returned_failure_wins_even_with_navigation(run_publish):
    result = await run_publish(navigate=True, returned=PublishResult(error_code=ErrorCode.RATE_LIMIT))
    assert result.error_code == ErrorCode.RATE_LIMIT
    assert result.submission_receipt is None


@pytest.mark.asyncio
@pytest.mark.parametrize("stage, error", [
    ("no_checkpoint", None), ("checkpoint", None), ("checkpoint", UnknownError()),
    ("click", None), ("click", UnknownError()), ("click", TimeoutError()),
    ("confirm_changed", UnknownError()), ("confirm", TimeoutError()), ("confirm", None),
    ("completed", RuntimeError()),
])
async def test_no_completed_final_click_or_untyped_failure_cannot_succeed(run_publish, stage, error):
    result = await run_publish(
        stage=stage, navigate=True, error=error,
        returned=PublishResult(submission_receipt="publish_api_accepted", platform_post_id="123456"),
    )
    assert result.error_code == ErrorCode.UNKNOWN
    assert result.submission_receipt is None


@pytest.mark.asyncio
async def test_completed_confirmation_prefers_loaded_article(run_publish):
    result = await run_publish(
        stage="confirmed", navigate=True,
        returned=PublishResult(platform_post_id="111111", url="https://zhuanlan.zhihu.com/p/111111"),
    )
    assert result.error_code is None
    assert result.submission_receipt == "post_submit_navigation"
    assert result.navigation_target_kind == "article"
    assert result.navigation_page_source == "same_tab"
    assert result.platform_post_id == "222222"
    assert result.url == "https://zhuanlan.zhihu.com/p/222222"


@pytest.mark.asyncio
async def test_receipt_timeout_preserves_already_observed_navigation(run_publish):
    result = await run_publish(
        stage="completed", navigate=True, error=UnknownError("receipt timeout"),
    )
    assert result.error_code is None
    assert result.submission_receipt == "post_submit_navigation"
    assert result.navigation_target_kind == "article"
    assert result.platform_post_id == "222222"
    assert result.url == "https://zhuanlan.zhihu.com/p/222222"


@pytest.mark.asyncio
async def test_explicit_post_submit_failure_blocks_final_click_fallback(run_publish):
    result = await run_publish(
        stage="rejected_after_click", navigate=False, error=UnknownError("platform submit failed"),
    )
    assert result.error_code == ErrorCode.UNKNOWN
    assert result.submission_receipt is None
