"""Versioned Zhihu online claims use title plus complete visible text only."""

from __future__ import annotations

from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.errors import PlatformDownError, UnknownError
from app.publishers import browserkit as bk
from app.publishers import zhihu as zhihu_mod
from app.publishers.zhihu import ZhihuPublisher
from app.schemas import Account, Article, PublishOpts
from app.zhihu_subject import hash_zhihu_subject


class _CandidateButton:
    def __init__(self, label: str, enabled: bool | list[bool] = True) -> None:
        self.label = label
        self.enabled = list(enabled) if isinstance(enabled, list) else [enabled]
        self.is_visible = AsyncMock(return_value=True)
        self.inner_text = AsyncMock(side_effect=lambda: self.label)

    async def is_enabled(self) -> bool:
        if len(self.enabled) > 1:
            return self.enabled.pop(0)
        return self.enabled[0]


class _CandidateButtons:
    def __init__(self, buttons: list[_CandidateButton]) -> None:
        self.buttons = buttons

    def filter(self, *, has_text) -> "_CandidateButtons":
        return _CandidateButtons([
            button for button in self.buttons if has_text.search(button.label)
        ])

    async def count(self) -> int:
        return len(self.buttons)

    @property
    def first(self) -> _CandidateButton:
        return self.buttons[0]


def _candidate_final_page(rules: dict, buttons: list[_CandidateButton]):
    title = SimpleNamespace(
        count=AsyncMock(return_value=1), is_visible=AsyncMock(return_value=True),
        input_value=AsyncMock(return_value="测试标题"),
    )
    candidates = _CandidateButtons(buttons)
    return SimpleNamespace(locator=lambda selector: {
        rules["fields"]["title"]["locator"]: title,
        rules["submit_boundary"]["locator"]: candidates,
    }[selector])


@pytest.mark.asyncio
@pytest.mark.parametrize("version", ["unsupported", "2026-11-26.2"])
async def test_unknown_online_rule_version_stops_before_page_access(
    version: str,
) -> None:
    publisher = ZhihuPublisher()
    page = SimpleNamespace(goto=AsyncMock(side_effect=AssertionError("page touched")))
    with pytest.raises(PlatformDownError):
        await publisher.publish(
            page,
            Account(id=1, platform_code="zhihu", platform_subject_hash=hash_zhihu_subject("0123456789abcdef0123456789abcdef")),
            Article(title="测试标题", content="完整正文"),
            PublishOpts(page_rules_version=version),
        )
    page.goto.assert_not_awaited()


@pytest.mark.asyncio
async def test_online_rule_without_stored_subject_enters_existing_editor_flow(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ZhihuPublisher()
    monkeypatch.setattr(
        zhihu_mod, "render_zhihu_plain_text", AsyncMock(return_value="完整正文")
    )
    page = SimpleNamespace(goto=AsyncMock(side_effect=AssertionError("page touched")))
    with pytest.raises(PlatformDownError, match="打开编辑器失败"):
        await publisher.publish(
            page,
            Account(id=1, platform_code="zhihu", platform_subject_hash=""),
            Article(title="测试标题", content="完整正文"),
            PublishOpts(page_rules_version="2026-11-26.3"),
        )
    page.goto.assert_awaited_once()
    assert publisher._plain_text_mode


@pytest.mark.asyncio
async def test_online_plain_route_skips_cover_and_inline_images(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ZhihuPublisher()
    page = SimpleNamespace(
        goto=AsyncMock(), wait_for_load_state=AsyncMock(),
    )
    expected_text = "小节 引用文字 第一项 第二项 链接文字 正文末尾"
    monkeypatch.setattr(
        zhihu_mod, "render_zhihu_plain_text", AsyncMock(return_value=expected_text)
    )
    for method in (
        "_guard_login_and_risk", "_guard_candidate_editor", "_assert_candidate_subject",
        "_bind_candidate_editor_route", "_guard_candidate_final_state", "_fill_title",
        "_suppress_file_dialog", "_declare_ai", "_verify_plain_body",
    ):
        monkeypatch.setattr(publisher, method, AsyncMock())
    async def fill_body(_page, _article):
        assert publisher._plain_text_mode  # noqa: SLF001
        assert publisher._plain_expected_text == expected_text  # noqa: SLF001
    monkeypatch.setattr(publisher, "_fill_body", AsyncMock(side_effect=fill_body))
    upload_cover = AsyncMock()
    upload_image = AsyncMock()
    monkeypatch.setattr(publisher, "_upload_cover", upload_cover)
    monkeypatch.setattr(publisher, "_upload_inline_image", upload_image)
    submit = AsyncMock(return_value=("https://zhuanlan.zhihu.com/p/123", "123", "post_submit_navigation"))
    monkeypatch.setattr(publisher, "_click_publish_and_extract", submit)

    result = await publisher.publish(
        page,
        Account(id=1, platform_code="zhihu", platform_subject_hash=hash_zhihu_subject("0123456789abcdef0123456789abcdef")),
        Article(
            title="测试标题",
            content="## 小节\n> 引用文字\n- 第一项\n- 第二项\n[链接文字](https://example.test)\n正文末尾\n![忽略图片](sample.png)",
            cover_local_path="/tmp/unused-cover.png",
            inline_images={"sample.png": "/tmp/unused-inline.png"},
        ),
        PublishOpts(page_rules_version="2026-11-26.3"),
    )
    assert result.platform_post_id == "123"
    assert publisher._plain_text_mode  # noqa: SLF001
    upload_cover.assert_not_awaited()
    upload_image.assert_not_awaited()
    submit.assert_awaited_once()


@pytest.mark.asyncio
async def test_plain_final_boundary_requires_one_exact_actionable_publish_button() -> None:
    from app.publishers.zhihu_page_rules import load_zhihu_page_rules

    publisher = ZhihuPublisher()
    publisher._candidate_page_rules = load_zhihu_page_rules()  # noqa: SLF001
    publisher._plain_text_mode = True  # noqa: SLF001
    publisher._assert_candidate_subject = AsyncMock()  # noqa: SLF001
    publisher._verify_plain_body = AsyncMock()  # noqa: SLF001
    rules = publisher._candidate_page_rules  # noqa: SLF001
    buttons = [_CandidateButton("发布"), _CandidateButton("发布")]
    page = _candidate_final_page(rules, buttons)

    with pytest.raises(PlatformDownError):
        await publisher._guard_candidate_final_state(  # noqa: SLF001
            page, Article(title="测试标题", content="完整正文")
        )
    publisher._verify_plain_body.assert_not_awaited()  # noqa: SLF001
    for button in buttons:
        button.inner_text.assert_not_awaited()


@pytest.mark.asyncio
async def test_plain_final_boundary_filters_unrelated_primary_button() -> None:
    from app.publishers.zhihu_page_rules import load_zhihu_page_rules

    publisher = ZhihuPublisher()
    publisher._candidate_page_rules = load_zhihu_page_rules()  # noqa: SLF001
    publisher._plain_text_mode = True  # noqa: SLF001
    publisher._assert_candidate_subject = AsyncMock()  # noqa: SLF001
    publisher._verify_plain_body = AsyncMock()  # noqa: SLF001
    rules = publisher._candidate_page_rules  # noqa: SLF001
    unrelated = _CandidateButton("发布设置")
    publish = _CandidateButton("\u200b发布 ")

    await publisher._guard_candidate_final_state(  # noqa: SLF001
        _candidate_final_page(rules, [unrelated, publish]),
        Article(title="测试标题", content="完整正文"),
    )

    publisher._assert_candidate_subject.assert_awaited_once()  # noqa: SLF001
    publisher._verify_plain_body.assert_awaited_once()  # noqa: SLF001
    unrelated.inner_text.assert_not_awaited()
    assert publish.inner_text.await_count == 2


@pytest.mark.asyncio
async def test_plain_final_boundary_waits_for_transient_autosave_disable(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from app.publishers.zhihu_page_rules import load_zhihu_page_rules

    publisher = ZhihuPublisher()
    publisher._candidate_page_rules = load_zhihu_page_rules()  # noqa: SLF001
    publisher._plain_text_mode = True  # noqa: SLF001
    publisher._assert_candidate_subject = AsyncMock()  # noqa: SLF001
    publisher._verify_plain_body = AsyncMock()  # noqa: SLF001
    rules = publisher._candidate_page_rules  # noqa: SLF001
    publish = _CandidateButton("发布", [False, True, True])
    sleep = AsyncMock()
    monkeypatch.setattr(zhihu_mod.asyncio, "sleep", sleep)

    await publisher._guard_candidate_final_state(  # noqa: SLF001
        _candidate_final_page(rules, [publish]),
        Article(title="测试标题", content="完整正文"),
    )

    sleep.assert_awaited_once()
    publisher._verify_plain_body.assert_awaited_once()  # noqa: SLF001


@pytest.mark.asyncio
async def test_plain_final_boundary_persistently_disabled_times_out_fail_closed(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from app.publishers.zhihu_page_rules import load_zhihu_page_rules

    publisher = ZhihuPublisher()
    publisher._candidate_page_rules = load_zhihu_page_rules()  # noqa: SLF001
    publisher._plain_text_mode = True  # noqa: SLF001
    publisher._assert_candidate_subject = AsyncMock()  # noqa: SLF001
    publisher._verify_plain_body = AsyncMock()  # noqa: SLF001
    rules = publisher._candidate_page_rules  # noqa: SLF001
    publish = _CandidateButton("发布", False)
    monkeypatch.setattr(zhihu_mod, "_CANDIDATE_FINAL_PUBLISH_TIMEOUT_S", 0.001)

    with pytest.raises(PlatformDownError, match="最终发布边界不可用"):
        await publisher._guard_candidate_final_state(  # noqa: SLF001
            _candidate_final_page(rules, [publish]),
            Article(title="测试标题", content="完整正文"),
        )

    publisher._assert_candidate_subject.assert_not_awaited()  # noqa: SLF001
    publisher._verify_plain_body.assert_not_awaited()  # noqa: SLF001


@pytest.mark.asyncio
async def test_online_duplicate_visible_primary_publish_buttons_never_select_one() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(headless=True)
        try:
            page = await browser.new_page()
            await page.set_content(
                '<button class="Button--primary" onclick="window.clicks=(window.clicks||0)+1">发布</button>'
                '<button class="Button--primary" onclick="window.clicks=(window.clicks||0)+1">发布</button>'
            )
            publisher = ZhihuPublisher()
            publisher._online_rules_enabled = True  # noqa: SLF001
            assert await publisher._wait_publish_button(page, 0.01) is None  # noqa: SLF001
            assert await page.evaluate("window.clicks || 0") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_online_main_publish_checkpoint_precedes_single_click(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ZhihuPublisher()
    publisher._online_rules_enabled = True  # noqa: SLF001
    events: list[str] = []

    class Page:
        url = "https://zhuanlan.zhihu.com/write"
        navigation_handler = None

        def on(self, event, handler):
            assert event == "framenavigated"
            self.navigation_handler = handler

        def remove_listener(self, event, handler):
            assert event == "framenavigated"
            assert self.navigation_handler is handler
            self.navigation_handler = None

    page = Page()

    class Button:
        async def click(self, **_kwargs):
            events.append("click")
            page.url = "https://zhuanlan.zhihu.com/p/123456"
            page.navigation_handler(SimpleNamespace(url=page.url, parent_frame=None))

    button = Button()
    publisher._wait_publish_button = AsyncMock(side_effect=[button, button])  # noqa: SLF001
    publisher._body_target = AsyncMock()  # noqa: SLF001
    publisher._captcha_hit = AsyncMock(return_value=False)  # noqa: SLF001
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=""))
    monkeypatch.setattr(bk, "note_final_publish_click", lambda _page: None)

    async def checkpoint(_message: str, stage: str) -> None:
        events.append(stage)

    url, post_id, receipt = await publisher._click_publish_and_extract(page, checkpoint)  # noqa: SLF001
    assert (url, post_id, receipt) == (
        "https://zhuanlan.zhihu.com/p/123456", "123456", "post_submit_navigation"
    )
    assert events == ["final_submit_started", "click"]
    assert publisher._wait_publish_button.await_count == 2  # noqa: SLF001


@pytest.mark.asyncio
async def test_online_button_change_after_checkpoint_is_unknown_without_click(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ZhihuPublisher()
    publisher._online_rules_enabled = True  # noqa: SLF001
    button = SimpleNamespace(click=AsyncMock())
    publisher._wait_publish_button = AsyncMock(side_effect=[button, None, button])  # noqa: SLF001
    publisher._body_target = AsyncMock()  # noqa: SLF001
    monkeypatch.setattr(bk, "eval_script", AsyncMock(return_value=""))
    events: list[str] = []

    async def checkpoint(_message: str, stage: str) -> None:
        events.append(stage)

    page = SimpleNamespace(url="https://zhuanlan.zhihu.com/write")
    with pytest.raises(UnknownError):
        await publisher._click_publish_and_extract(page, checkpoint)  # noqa: SLF001
    button.click.assert_not_awaited()
    assert events == ["final_submit_started"]
    with pytest.raises(UnknownError):
        await publisher._click_publish_and_extract(page, checkpoint)  # noqa: SLF001
    button.click.assert_not_awaited()
    assert events == ["final_submit_started"]
