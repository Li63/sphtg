"""简书 rich-degraded 正文格式门禁回归测试。"""

from __future__ import annotations

import asyncio
from itertools import chain, cycle, repeat
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.desktop_agents import GatedBrowserObject
from app.errors import (
    AccountBannedError, CaptchaError, LoginRequiredError, PlatformDownError,
    UnknownError,
)
from app.logging import safe_publish_fields
from app.publishers import jianshu as jianshu_mod
from app.publishers import browserkit as bk
from app.publishers import formkit as fk
from app.publishers.jianshu import JianshuPublisher
from app.schemas import Account, Article, PublishOpts


def _primary_locator(page, *, counter: str = "clicks", events=None, error=None):
    async def click(**_kwargs):
        setattr(page, counter, getattr(page, counter) + 1)
        if events is not None:
            events.append("primary-click")
        if error is not None:
            raise error

    return SimpleNamespace(first=SimpleNamespace(click=click))


def test_new_note_diagnostics_bind_receipt_route_and_editor_shape() -> None:
    trace = bk.start_pre_submit_trace()
    try:
        jianshu_mod._log_new_note_failure("receipt_missing")
        assert trace.failure_substage == "jianshu_receipt_unbound"
        jianshu_mod._log_new_note_failure("route_mismatch", route_state="other_note")
        assert trace.failure_substage == "jianshu_route_mismatch"
        jianshu_mod._log_new_note_failure("editor_not_ready", route_state="receipt_note",
                                          state={"editor_shape": "not_ready"})
        assert trace.failure_substage == "jianshu_editor_unready"
        jianshu_mod._log_new_note_failure("editor_not_blank", route_state="receipt_note",
                                          state={"editor_shape": "title_nonempty"})
        assert trace.failure_substage == "new_note_nonempty"
        JianshuPublisher._log_initial_draft_failure("identity_unstable", 2)
        assert trace.failure_substage == "jianshu_initial_identity"
    finally:
        bk.clear_pre_submit_trace()


@pytest.mark.parametrize(
    ("route", "note_id"),
    [
        ("/writer", ""),
        ("/writer#/notebooks/book", ""),
        ("/writer#/notebooks/book/notes/old", "old"),
        ("/writer?note_id=old", "old"),
    ],
)
def test_draft_identity_requires_note_id(route: str, note_id: str) -> None:
    assert jianshu_mod._draft_note_id(route) == note_id


@pytest.mark.asyncio
async def test_desktop_prepares_one_new_note_before_fill(monkeypatch) -> None:
    publisher = JianshuPublisher()
    account = Account(id=468, platform_code="jianshu")
    article = Article(id=3204, title="简书新账号填表验证", content="正文" * 30)
    steps: list[str] = []

    class Page:
        url = "https://www.jianshu.com/writer"

        def on(self, *_args) -> None:
            pass

        def remove_listener(self, *_args) -> None:
            pass

        async def goto(self, *_args, **_kwargs) -> None:
            steps.append("navigate")

        async def wait_for_load_state(self, *_args, **_kwargs) -> None:
            steps.append("load")

    page = Page()

    async def new_note(_page) -> None:
        assert _page is page
        page.url = "https://www.jianshu.com/writer#/notebooks/12/notes/34"
        steps.append("new_note")

    monkeypatch.setattr(publisher, "_maybe_new_article", new_note)
    monkeypatch.setattr(publisher, "_guard_login_captcha_ban", AsyncMock())
    await publisher.desktop_prepare_editor(page, account, article)
    assert steps == ["navigate", "load", "new_note"]

    monkeypatch.setattr(jianshu_mod, "desktop_editor_prepared", lambda _page: True)
    monkeypatch.setattr(publisher, "_dismiss_overlays", AsyncMock())
    monkeypatch.setattr(publisher, "_suppress_file_dialog", AsyncMock())
    monkeypatch.setattr(publisher, "_fill_title", AsyncMock())
    monkeypatch.setattr(publisher, "_fill_body", AsyncMock())
    monkeypatch.setattr(publisher, "desktop_validate_saved_body", AsyncMock())
    monkeypatch.setattr(publisher, "_find_publish_button", AsyncMock(return_value=True))
    result = await publisher.publish(page, account, article, PublishOpts(dry_run=True))

    assert result.platform_post_id == "dry-run"
    assert steps.count("new_note") == 1


@pytest.mark.asyncio
async def test_desktop_rejects_unconfirmed_new_note(monkeypatch) -> None:
    publisher = JianshuPublisher()
    account = Account(id=468, platform_code="jianshu")
    article = Article(id=3204, title="简书新账号填表验证", content="正文" * 30)

    class Page:
        url = "https://www.jianshu.com/writer"

        async def goto(self, *_args, **_kwargs) -> None:
            return None

        async def wait_for_load_state(self, *_args, **_kwargs) -> None:
            return None

    monkeypatch.setattr(publisher, "_guard_login_captcha_ban", AsyncMock())
    monkeypatch.setattr(
        publisher, "_maybe_new_article",
        AsyncMock(side_effect=PlatformDownError("新稿身份未确认")),
    )
    with pytest.raises(PlatformDownError, match="新稿身份未确认"):
        await publisher.desktop_prepare_editor(Page(), account, article)
    assert publisher._desktop_new_note_prepared is False


@pytest.fixture
def note_receipt(monkeypatch):
    class Capture:
        def __init__(self, _page):
            self.armed = False

        def arm(self):
            self.armed = True

        def close(self):
            self.armed = False

        def assert_unique(self):
            assert self.armed

        async def wait_receipt(self, notebook_id):
            assert self.armed and notebook_id == "7"
            return "22"

    monkeypatch.setattr(jianshu_mod, "_NewNoteCapture", Capture)


@pytest.mark.asyncio
async def test_new_article_waits_for_delayed_navigation_after_one_click(monkeypatch, note_receipt) -> None:
    publisher = JianshuPublisher()
    page = object()
    old = {"identity": "/writer#/notebooks/7/notes/11", "ready": True, "blank": False}
    old_cleared = {"identity": "/writer#/notebooks/7/notes/11", "ready": True, "blank": True}
    new = {"identity": "/writer#/notebooks/7/notes/22", "ready": True, "blank": True}
    # 点击后旧编辑器先清空两轮，路由稍后才切到新稿。
    state = AsyncMock(side_effect=[old] * 3 + [old_cleared] * 3 + [new] * 2)
    click = AsyncMock(return_value=True)
    no_notebook = AsyncMock(side_effect=AssertionError("existing editor needs no new notebook"))

    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(publisher, "_draft_state", state)
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(publisher, "_create_notebook", no_notebook)
    monkeypatch.setattr(jianshu_mod.bk, "has_element", AsyncMock(return_value=True))
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)

    await publisher._maybe_new_article(page)

    click.assert_awaited_once_with(page, "新建文章")
    assert state.await_count == 8
    no_notebook.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize("stalled_editor", [
    {"ready": True, "blank": False, "editor_shape": "title_nonempty"},
    {"ready": False, "blank": False, "document_state": "loading"},
])
async def test_new_article_reloads_verified_note_once_when_editor_stalls(
    monkeypatch, note_receipt, stalled_editor,
) -> None:
    publisher = JianshuPublisher()

    class Page:
        def __init__(self) -> None:
            self.reloads = 0

        async def reload(self, **_kwargs) -> None:
            self.reloads += 1

    page = Page()
    old = {"identity": "/writer#/notebooks/7/notes/11", "ready": True, "blank": False}
    stale = {"identity": "/writer#/notebooks/7/notes/22", **stalled_editor}
    blank = {"identity": "/writer#/notebooks/7/notes/22", "ready": True, "blank": True}
    samples = 0

    async def state(_page):
        nonlocal samples
        samples += 1
        if samples <= 3:
            return old
        return blank if page.reloads else stale

    async def no_sleep(_seconds: float) -> None:
        return None

    click = AsyncMock(return_value=True)
    monkeypatch.setattr(publisher, "_draft_state", state)
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(jianshu_mod, "_NEW_DRAFT_WAIT_TIMEOUT_S", 0.01)
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)

    await publisher._maybe_new_article(page)

    assert page.reloads == 1
    click.assert_awaited_once_with(page, "新建文章")


@pytest.mark.asyncio
@pytest.mark.parametrize("after_reload_identity", ["22", "33"])
async def test_new_article_reload_never_accepts_populated_or_different_note(
    monkeypatch, note_receipt, after_reload_identity,
) -> None:
    publisher = JianshuPublisher()

    class Page:
        def __init__(self) -> None:
            self.reloads = 0

        async def reload(self, **_kwargs) -> None:
            self.reloads += 1

    page = Page()
    old = {"identity": "/writer#/notebooks/7/notes/11", "ready": True, "blank": False}
    created_nonblank = {
        "identity": "/writer#/notebooks/7/notes/22", "ready": True,
        "blank": False, "editor_shape": "title_nonempty",
    }
    after_reload = {
        "identity": f"/writer#/notebooks/7/notes/{after_reload_identity}",
        "ready": True, "blank": after_reload_identity != "22",
        "editor_shape": "title_nonempty" if after_reload_identity == "22" else "blank",
    }
    samples = 0

    async def state(_page):
        nonlocal samples
        samples += 1
        if samples <= 3:
            return old
        return after_reload if page.reloads else created_nonblank

    async def no_sleep(_seconds: float) -> None:
        return None

    click = AsyncMock(return_value=True)
    monkeypatch.setattr(publisher, "_draft_state", state)
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(jianshu_mod, "_NEW_DRAFT_WAIT_TIMEOUT_S", 0.01)
    monkeypatch.setattr(jianshu_mod, "_NEW_DRAFT_RELOAD_WAIT_TIMEOUT_S", 0.01)
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)

    with pytest.raises(PlatformDownError, match="阻止写入旧稿"):
        await publisher._maybe_new_article(page)

    assert page.reloads == 1
    click.assert_awaited_once_with(page, "新建文章")


@pytest.mark.asyncio
async def test_new_article_timeout_stops_before_writing_old_post(monkeypatch, note_receipt) -> None:
    publisher = JianshuPublisher()
    click = AsyncMock(return_value=False)  # click may still have reached the page
    # 自动恢复的旧未发布草稿同样有标题框和「发布文章」，不能直接复用。
    old = {"identity": "/writer#/notebooks/7/notes/11", "ready": True, "blank": False}

    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(publisher, "_draft_state", AsyncMock(return_value=old))
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(jianshu_mod.bk, "has_element", AsyncMock(return_value=True))
    monkeypatch.setattr(jianshu_mod, "_NEW_DRAFT_WAIT_TIMEOUT_S", 0.01)
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)

    with pytest.raises(PlatformDownError, match="阻止写入旧稿"):
        await publisher._maybe_new_article(object())

    assert click.await_count == 1


@pytest.mark.asyncio
async def test_auto_restored_empty_draft_is_not_assumed_new(monkeypatch, note_receipt) -> None:
    publisher = JianshuPublisher()
    click = AsyncMock(return_value=False)
    old_empty = {"identity": "/writer#/notebooks/7/notes/11", "ready": True, "blank": True}

    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(publisher, "_draft_state", AsyncMock(return_value=old_empty))
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(jianshu_mod.bk, "has_element", AsyncMock(return_value=True))
    monkeypatch.setattr(jianshu_mod, "_NEW_DRAFT_WAIT_TIMEOUT_S", 0.01)
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)

    with pytest.raises(PlatformDownError, match="阻止写入旧稿"):
        await publisher._maybe_new_article(object())

    click.assert_awaited_once()


@pytest.mark.asyncio
async def test_unconfirmed_click_cannot_claim_later_auto_restored_draft(monkeypatch, note_receipt) -> None:
    publisher = JianshuPublisher()
    page = object()
    old = {"identity": "/writer#/notebooks/7/notes/11", "ready": True, "blank": False}
    restored = {"identity": "/writer#/notebooks/7/notes/33", "ready": True, "blank": True}
    state = AsyncMock(side_effect=chain([old] * 3, repeat(restored)))
    click = AsyncMock(return_value=False)

    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(publisher, "_draft_state", state)
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)

    with pytest.raises(PlatformDownError, match="点击结果未确认"):
        await publisher._maybe_new_article(page)

    click.assert_awaited_once_with(page, "新建文章")
    assert state.await_count == 3  # 不读取之后自动恢复的旧草稿并误认为本次新建


@pytest.mark.asyncio
async def test_empty_writer_page_stops_even_if_click_would_succeed(monkeypatch) -> None:
    publisher = JianshuPublisher()
    page = object()
    empty = {
        "identity": "/writer", "editor_present": False,
        "empty_page": True, "ready": False, "blank": False,
    }
    restored_old = {
        "identity": "/writer#/notes/old", "editor_present": True,
        "empty_page": False, "ready": True, "blank": True,
    }
    state = AsyncMock(side_effect=chain([empty] * 6, repeat(restored_old)))
    click = AsyncMock(return_value=True)
    create_notebook = AsyncMock(return_value=None)

    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(publisher, "_draft_state", state)
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(publisher, "_create_notebook", create_notebook)
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)

    with pytest.raises(PlatformDownError, match="当前稿件身份未确认"):
        await publisher._maybe_new_article(page)

    create_notebook.assert_awaited_once_with(page)
    click.assert_not_awaited()
    assert state.await_count == 6  # 不能把晚到的旧空白草稿当作新稿


@pytest.mark.asyncio
async def test_new_account_empty_page_uses_created_note_receipt(monkeypatch, note_receipt) -> None:
    publisher = JianshuPublisher()
    page = object()
    empty = {
        "identity": "/writer", "editor_present": False,
        "empty_page": True, "ready": False, "blank": False,
    }
    notebook = {
        "identity": "/writer#/notebooks/7", "editor_present": False,
        "empty_page": True, "ready": False, "blank": False,
    }
    created = {
        "identity": "/writer#/notebooks/7/notes/22", "editor_present": True,
        "empty_page": False, "ready": True, "blank": True,
    }
    state = AsyncMock(side_effect=[empty] * 3 + [notebook] * 3 + [created] * 2)
    click = AsyncMock(return_value=True)
    create_notebook = AsyncMock(return_value=None)

    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(publisher, "_draft_state", state)
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(publisher, "_create_notebook", create_notebook)
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)

    await publisher._maybe_new_article(page)

    create_notebook.assert_awaited_once_with(page)
    click.assert_awaited_once_with(page, "新建文章")
    assert state.await_count == 8


@pytest.mark.asyncio
async def test_existing_notebook_empty_page_does_not_create_another(monkeypatch, note_receipt) -> None:
    publisher = JianshuPublisher()
    notebook = {
        "identity": "/writer#/notebooks/7", "editor_present": False,
        "empty_page": True, "ready": False, "blank": False,
    }
    created = {
        "identity": "/writer#/notebooks/7/notes/22", "editor_present": True,
        "empty_page": False, "ready": True, "blank": True,
    }
    state = AsyncMock(side_effect=[notebook] * 3 + [created] * 2)
    click = AsyncMock(return_value=True)
    create_notebook = AsyncMock(side_effect=AssertionError("notebook already exists"))

    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(publisher, "_draft_state", state)
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(publisher, "_create_notebook", create_notebook)
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)

    await publisher._maybe_new_article(object())

    create_notebook.assert_not_awaited()
    click.assert_awaited_once()


@pytest.mark.asyncio
async def test_initial_writer_transition_stops_before_new_article_click(monkeypatch) -> None:
    publisher = JianshuPublisher()
    transient = {
        "identity": "/writer", "editor_present": False,
        "empty_page": False, "ready": False, "blank": False,
    }
    click = AsyncMock(return_value=True)

    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(publisher, "_draft_state", AsyncMock(return_value=transient))
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(jianshu_mod, "_INITIAL_DRAFT_WAIT_TIMEOUT_S", 0.01)
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)

    with pytest.raises(PlatformDownError, match="初始稿件身份未稳定"):
        await publisher._maybe_new_article(object())

    click.assert_not_awaited()


@pytest.mark.asyncio
async def test_initial_writer_waits_for_editor_render_after_eight_seconds(monkeypatch) -> None:
    publisher = JianshuPublisher()
    started = asyncio.get_running_loop().time()
    shell = {
        "identity": "/writer", "editor_present": False,
        "empty_page": False, "ready": False, "blank": False,
    }
    old = {
        "identity": "/writer#/notebooks/7/notes/11", "editor_present": True,
        "empty_page": False, "ready": True, "blank": False,
    }

    async def late_state(_page):
        return old if asyncio.get_running_loop().time() - started >= 8.1 else shell

    monkeypatch.setattr(publisher, "_draft_state", late_state)
    result = await publisher._wait_stable_initial_draft(object())

    assert result is old
    assert asyncio.get_running_loop().time() - started >= 8.1


@pytest.mark.asyncio
async def test_draft_shape_diagnostic_accepts_only_fixed_categories(monkeypatch) -> None:
    publisher = JianshuPublisher()
    monkeypatch.setattr(jianshu_mod.bk, "eval_script", AsyncMock(return_value={
        "identity": "/writer#/notebooks/7/notes/secret",
        "editor_present": True, "ready": True, "blank": False,
        "editor_shape": "body=private article", "document_state": "private URL",
        "resource_count": 999,
    }))

    state = await publisher._draft_state(object())
    diagnostic = jianshu_mod._bounded_draft_diagnostic(state)

    assert diagnostic == {
        "jianshu_document": "unknown", "jianshu_editor": "unknown",
        "jianshu_resource_count": 3,
    }
    assert "secret" not in str(diagnostic)


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("error_type", "label"),
    [
        (LoginRequiredError, "login_redirect"),
        (CaptchaError, "captcha"),
        (AccountBannedError, "account_banned"),
    ],
)
async def test_initial_writer_late_block_is_reclassified_without_click(
    monkeypatch, error_type, label
) -> None:
    publisher = JianshuPublisher()
    shell = {
        "identity": "/writer", "editor_present": False,
        "empty_page": False, "ready": False, "blank": False,
    }
    fields = []
    monkeypatch.setattr(jianshu_mod._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    monkeypatch.setattr(publisher, "_draft_state", AsyncMock(return_value=shell))
    monkeypatch.setattr(publisher, "_guard_login_captcha_ban", AsyncMock(side_effect=error_type("late block")))
    click = AsyncMock(side_effect=AssertionError("must not click"))
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(jianshu_mod, "_INITIAL_DRAFT_WAIT_TIMEOUT_S", 0.01)

    with pytest.raises(error_type):
        await publisher._maybe_new_article(object())

    click.assert_not_awaited()
    assert fields == [{"strategy": f"jianshu_initial_{label}", "count": 0}]
    assert safe_publish_fields(fields[0]) == fields[0]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("document_state", "resource_count", "bounded_count"),
    [("loading", 0, 0), ("complete", 9, 3)],
)
async def test_initial_writer_empty_shell_stops_with_safe_diagnostic(
    monkeypatch, document_state, resource_count, bounded_count
) -> None:
    publisher = JianshuPublisher()
    shell = {
        "identity": "/writer", "editor_present": False,
        "empty_page": False, "ready": False, "blank": False,
        "document_state": document_state, "resource_count": resource_count,
    }
    fields = []
    monkeypatch.setattr(jianshu_mod._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    monkeypatch.setattr(publisher, "_draft_state", AsyncMock(return_value=shell))
    monkeypatch.setattr(publisher, "_guard_login_captcha_ban", AsyncMock())
    click = AsyncMock(side_effect=AssertionError("must not click"))
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(jianshu_mod, "_INITIAL_DRAFT_WAIT_TIMEOUT_S", 0.01)

    with pytest.raises(PlatformDownError, match="初始稿件身份未稳定"):
        await publisher._maybe_new_article(object())

    click.assert_not_awaited()
    assert fields == [{
        "strategy": "jianshu_initial_writer_shell_empty", "count": 0,
        "jianshu_initial_pattern": "writer_shell_only",
        "jianshu_document": document_state, "jianshu_resource_count": bounded_count,
        "jianshu_route_changes": 0,
    }]


@pytest.mark.asyncio
async def test_initial_writer_probe_timeout_stops_without_click(monkeypatch) -> None:
    publisher = JianshuPublisher()
    fields = []
    monkeypatch.setattr(jianshu_mod._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))

    async def stalled_probe(_page):
        await asyncio.sleep(1)

    monkeypatch.setattr(publisher, "_draft_state", stalled_probe)
    monkeypatch.setattr(publisher, "_guard_login_captcha_ban", AsyncMock())
    click = AsyncMock(side_effect=AssertionError("must not click"))
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(jianshu_mod, "_INITIAL_DRAFT_WAIT_TIMEOUT_S", 0.03)

    with pytest.raises(PlatformDownError, match="初始稿件身份未稳定"):
        await asyncio.wait_for(publisher._maybe_new_article(object()), timeout=0.2)

    click.assert_not_awaited()
    assert fields == [{
        "strategy": "jianshu_initial_probe_error", "count": 0,
        "jianshu_initial_pattern": "unobserved",
        "jianshu_document": "unknown", "jianshu_resource_count": 0,
        "jianshu_route_changes": 0,
    }]


@pytest.mark.asyncio
async def test_transient_restored_old_draft_does_not_allow_new_note_click(monkeypatch) -> None:
    publisher = JianshuPublisher()
    fields = []
    monkeypatch.setattr(jianshu_mod._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    shell = {
        "identity": "/writer", "editor_present": False,
        "empty_page": False, "ready": False, "blank": False,
    }
    old = {
        "identity": "/writer#/notebooks/7/notes/11", "editor_present": True,
        "empty_page": False, "ready": True, "blank": False,
    }
    states = chain([shell, old], repeat(shell))
    monkeypatch.setattr(publisher, "_draft_state", AsyncMock(side_effect=states))
    monkeypatch.setattr(publisher, "_guard_login_captcha_ban", AsyncMock())
    click = AsyncMock(side_effect=AssertionError("must not click"))
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(jianshu_mod, "_INITIAL_DRAFT_WAIT_TIMEOUT_S", 0.85)

    with pytest.raises(PlatformDownError, match="初始稿件身份未稳定"):
        await publisher._maybe_new_article(object())

    click.assert_not_awaited()
    assert fields[0]["jianshu_initial_pattern"] == "old_note_after_shell"
    assert 1 <= fields[0]["jianshu_route_changes"] <= 3


@pytest.mark.asyncio
async def test_initial_note_identity_churn_stops_without_click(monkeypatch) -> None:
    publisher = JianshuPublisher()
    fields = []
    monkeypatch.setattr(
        jianshu_mod._log, "warning",
        lambda *_a, **kw: fields.append(kw["extra"]["fields"]),
    )
    first = {
        "identity": "/writer#/notebooks/7/notes/11", "editor_present": True,
        "empty_page": False, "ready": True, "blank": False,
    }
    second = {**first, "identity": "/writer#/notebooks/7/notes/12"}
    states = cycle([first, second])
    monkeypatch.setattr(publisher, "_draft_state", AsyncMock(side_effect=states))
    monkeypatch.setattr(publisher, "_guard_login_captcha_ban", AsyncMock())
    click = AsyncMock(side_effect=AssertionError("must not click"))
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(jianshu_mod, "_INITIAL_DRAFT_WAIT_TIMEOUT_S", 0.85)

    with pytest.raises(PlatformDownError, match="初始稿件身份未稳定"):
        await publisher._maybe_new_article(object())

    click.assert_not_awaited()
    assert fields[0]["jianshu_initial_pattern"] == "note_identity_changed"
    assert 1 <= fields[0]["jianshu_route_changes"] <= 3


@pytest.mark.asyncio
async def test_cleared_old_editor_without_identity_change_stops(monkeypatch, note_receipt) -> None:
    publisher = JianshuPublisher()
    click = AsyncMock(return_value=True)
    old = {"identity": "/writer#/notebooks/7/notes/11", "ready": True, "blank": False}
    old_cleared = {"identity": "/writer#/notebooks/7/notes/11", "ready": True, "blank": True}

    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(
        publisher, "_draft_state", AsyncMock(side_effect=chain([old], repeat(old_cleared)))
    )
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(jianshu_mod.bk, "has_element", AsyncMock(return_value=True))
    monkeypatch.setattr(jianshu_mod, "_NEW_DRAFT_WAIT_TIMEOUT_S", 0.01)
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)

    with pytest.raises(PlatformDownError, match="阻止写入旧稿"):
        await publisher._maybe_new_article(object())

    click.assert_awaited_once()


@pytest.mark.asyncio
@pytest.mark.parametrize("editor_shape", ["placeholder_candidate", "body_nonempty"])
async def test_new_article_requires_blank_editor_even_after_identity_change(
    monkeypatch, note_receipt, editor_shape
) -> None:
    publisher = JianshuPublisher()
    fields = []
    monkeypatch.setattr(jianshu_mod._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    click = AsyncMock(return_value=True)
    old = {"identity": "/writer#/notebooks/7/notes/11", "ready": True, "blank": False}
    another_old = {
        "identity": "/writer#/notebooks/7/notes/22", "ready": True,
        "blank": False, "editor_shape": editor_shape,
        "document_state": "complete", "resource_count": 9,
    }

    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(publisher, "_draft_state", AsyncMock(side_effect=chain([old] * 3, repeat(another_old))))
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(jianshu_mod.bk, "has_element", AsyncMock(return_value=True))
    monkeypatch.setattr(jianshu_mod, "_NEW_DRAFT_WAIT_TIMEOUT_S", 0.01)
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)

    with pytest.raises(PlatformDownError, match="阻止写入旧稿"):
        await publisher._maybe_new_article(object())

    click.assert_awaited_once()
    assert fields == [{
        "strategy": "jianshu_new_note_editor_not_blank",
        "jianshu_document": "complete", "jianshu_editor": editor_shape,
        "jianshu_resource_count": 3, "jianshu_route": "receipt_note",
        "jianshu_route_changes": 0,
        "jianshu_reload": "not_attempted",
    }]


@pytest.mark.asyncio
async def test_old_blank_note_route_cannot_replace_receipt_note(monkeypatch, note_receipt) -> None:
    publisher = JianshuPublisher()
    fields = []
    monkeypatch.setattr(jianshu_mod._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    old = {"identity": "/writer#/notebooks/7/notes/11", "ready": True, "blank": False}
    restored_old = {"identity": "/writer#/notebooks/7/notes/33", "ready": True, "blank": True}
    click = AsyncMock(return_value=True)

    async def no_sleep(_seconds: float) -> None:
        return None

    monkeypatch.setattr(
        publisher, "_draft_state", AsyncMock(side_effect=chain([old] * 3, repeat(restored_old)))
    )
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)
    monkeypatch.setattr(jianshu_mod, "_NEW_DRAFT_WAIT_TIMEOUT_S", 0.01)
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", no_sleep)

    with pytest.raises(PlatformDownError, match="回执与空白编辑器未匹配"):
        await publisher._maybe_new_article(object())

    click.assert_awaited_once()
    assert fields == [{
        "strategy": "jianshu_new_note_route_mismatch",
        "jianshu_document": "unknown", "jianshu_editor": "unknown",
        "jianshu_resource_count": 0, "jianshu_route": "other_note",
        "jianshu_route_changes": 0,
        "jianshu_reload": "not_attempted",
    }]


@pytest.mark.asyncio
async def test_unconfirmed_new_note_click_emits_stage_without_retry(monkeypatch) -> None:
    publisher = JianshuPublisher()
    page = type("Page", (), {"url": "https://www.jianshu.com/writer#/notebooks/7/notes/11",
                             "on": lambda *_: None, "remove_listener": lambda *_: None})()
    old = {"identity": "/writer#/notebooks/7/notes/11", "ready": True, "blank": False}
    fields = []
    click = AsyncMock(return_value=False)
    monkeypatch.setattr(jianshu_mod._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    monkeypatch.setattr(publisher, "_draft_state", AsyncMock(return_value=old))
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)

    with pytest.raises(PlatformDownError, match="点击结果未确认"):
        await publisher._maybe_new_article(page)

    click.assert_awaited_once()
    assert fields == [{"strategy": "jianshu_new_note_click_unconfirmed"}]


@pytest.mark.asyncio
async def test_new_note_click_exception_keeps_single_attempt_and_safe_stage(monkeypatch) -> None:
    publisher = JianshuPublisher()
    page = type("Page", (), {"url": "https://www.jianshu.com/writer#/notebooks/7/notes/11",
                             "on": lambda *_: None, "remove_listener": lambda *_: None})()
    old = {"identity": "/writer#/notebooks/7/notes/11", "ready": True, "blank": False}
    fields = []
    click = AsyncMock(side_effect=RuntimeError("sensitive clicked URL"))
    monkeypatch.setattr(jianshu_mod._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    monkeypatch.setattr(publisher, "_draft_state", AsyncMock(return_value=old))
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)

    with pytest.raises(RuntimeError, match="sensitive clicked URL"):
        await publisher._maybe_new_article(page)

    click.assert_awaited_once()
    assert fields == [{"strategy": "jianshu_new_note_click_unconfirmed"}]


@pytest.mark.asyncio
async def test_new_note_route_probe_error_emits_only_safe_stage(monkeypatch, note_receipt) -> None:
    publisher = JianshuPublisher()
    old = {"identity": "/writer#/notebooks/7/notes/11", "ready": True, "blank": False}
    fields = []
    click = AsyncMock(return_value=True)
    monkeypatch.setattr(jianshu_mod._log, "warning", lambda *_a, **kw: fields.append(kw["extra"]["fields"]))
    monkeypatch.setattr(publisher, "_draft_state", AsyncMock(side_effect=[old] * 3 + [RuntimeError("private route")]))
    monkeypatch.setattr(publisher, "_click_clickable_by_text", click)

    with pytest.raises(RuntimeError, match="private route"):
        await publisher._maybe_new_article(object())

    click.assert_awaited_once()
    assert fields == [{"strategy": "jianshu_new_note_route_probe_error"}]


def _article() -> Article:
    return Article(
        title="用于测试的简书文章",
        content=(
            "# 用于测试的简书文章\n"
            "## 加粗小标题\n"
            "正文里有 **重点内容**，用于验证正文完整性。\n"
            "- 无序项目\n"
            "1. 有序项目\n"
            "补充正文，确保测试样例长度足够。"
        ),
    )


def _editor(root: object, *, priority: str = "dedicated") -> fk.DetectedEditor:
    return fk.DetectedEditor(
        kind="contenteditable",
        selector='[data-geo-jianshu-body="1"]',
        priority=priority,
        frame_scope="main",
        tag_name="div",
        locator=object(),
        root=root,
    )


def _rich_degraded_article() -> Article:
    return Article(
        title="用于真实 DOM 回读的简书文章",
        content=(
            "# 用于真实 DOM 回读的简书文章\n"
            "## 加粗小标题\n"
            "正文里有 **重点内容**，用于验证正文完整性。\n"
            "- 无序项目\n"
            "1. 有序项目\n"
            "> 引用内容\n"
            "```js\nconst answer = 42;\n```\n"
            "补充正文，确保测试样例长度足够。"
        ),
    )


def _rich_degraded_image_article() -> Article:
    article = _rich_degraded_article()
    article.content += (
        "\n![图一](https://assets.example/one.png)\n"
        "图片之间正文。\n"
        "![图二](https://assets.example/two.png)\n"
        "图片之后正文。"
    )
    article.inline_images = {
        "https://assets.example/one.png": "/tmp/one.png",
        "https://assets.example/two.png": "/tmp/two.png",
    }
    return article


def _kalamu_fixture(body_html: str = "") -> str:
    """Representative Kalamu DOM with a real observable autosave transition."""
    return f"""
    <style>.kalamu-area{{width:640px;min-height:320px}}</style>
    <div id="save-state">已保存</div>
    <div class="kalamu-area" contenteditable="true" aria-label="文章正文编辑器">
      {body_html}
    </div>
    <script>
      const editor=document.querySelector('.kalamu-area');
      const state=document.querySelector('#save-state');
      editor.addEventListener('input',()=>{{
        state.textContent='保存中';
        setTimeout(()=>{{state.textContent='已保存';}},10);
      }});
    </script>
    """


def test_jianshu_degraded_html_preserves_heading_bold_and_list_meaning() -> None:
    rendered = jianshu_mod._build_expected_body_html(_article().content)
    summary = jianshu_mod._summarize_jianshu_degraded_html(rendered)

    assert "##" not in rendered
    assert "**" not in rendered
    assert "<strong>加粗小标题</strong>" in rendered
    assert "<p>• 无序项目</p>" in rendered
    assert "<p>1. 有序项目</p>" in rendered
    assert summary.bold == 2
    assert summary.list_item == 2


def test_jianshu_parseable_images_enter_expected_structure_in_order() -> None:
    rendered = jianshu_mod._build_expected_body_html(
        _rich_degraded_image_article().content
    )
    summary = jianshu_mod._summarize_jianshu_degraded_html(rendered)

    assert summary.image == 2
    assert summary.image_order_fingerprint
    assert rendered.index("geo-jianshu-image://0") < rendered.index(
        "geo-jianshu-image://1"
    )


@pytest.mark.asyncio
async def test_jianshu_missing_image_mapping_fails_before_repair(monkeypatch) -> None:
    article = _rich_degraded_image_article()
    article.inline_images.pop("https://assets.example/two.png")
    execute = AsyncMock(side_effect=AssertionError("repair must not start"))
    monkeypatch.setattr(
        jianshu_mod.fk,
        "resolve_body_editor",
        AsyncMock(return_value=_editor(object())),
    )
    monkeypatch.setattr(jianshu_mod.bk, "execute_body_write_repair", execute)

    with pytest.raises(PlatformDownError, match="缺少本地文件映射"):
        await JianshuPublisher()._fill_body(object(), article)  # noqa: SLF001

    execute.assert_not_awaited()


@pytest.mark.asyncio
async def test_jianshu_image_upload_exception_cannot_degrade_to_text_only(
    monkeypatch,
) -> None:
    publisher = JianshuPublisher()
    article = Article(
        title="图片上传异常测试",
        content=(
            "# 图片上传异常测试\n"
            "![图一](https://assets.example/one.png)\n"
            "上传失败后不得继续纯文字发布。"
        ),
        inline_images={"https://assets.example/one.png": "/tmp/one.png"},
    )
    upload = AsyncMock(side_effect=UnknownError("fixture upload failure"))
    monkeypatch.setattr(
        jianshu_mod.fk,
        "resolve_body_editor",
        AsyncMock(return_value=_editor(object())),
    )
    monkeypatch.setattr(publisher, "_upload_inline_image", upload)
    monkeypatch.setattr(publisher, "_clear_editor", AsyncMock())
    monkeypatch.setattr(
        jianshu_mod.bk,
        "eval_script",
        AsyncMock(return_value=""),
    )

    with pytest.raises(PlatformDownError, match="正文写入未确认") as caught:
        await publisher._fill_body(object(), article)  # noqa: SLF001

    assert type(caught.value) is PlatformDownError
    assert not hasattr(caught.value, "format_validation")
    assert upload.await_count == 1


@pytest.mark.asyncio
@pytest.mark.parametrize("priority", ["dedicated", "framework"])
async def test_jianshu_resolver_accepts_dedicated_then_detector_fallback(
    monkeypatch, priority: str
) -> None:
    page = object()
    resolver = AsyncMock(return_value=_editor(page, priority=priority))
    publisher = JianshuPublisher()
    trusted_paste = AsyncMock(return_value=True)
    monkeypatch.setattr(publisher, "_trusted_paste_html", trusted_paste)

    async def execute(**kwargs):
        assert kwargs["strategies"][0].strategy == "trusted_html_paste"
        assert await kwargs["strategies"][0].write("<p>正文</p>")
        expected = kwargs["strategies"][0].summarize_expected(
            await kwargs["strategies"][0].render(kwargs["authoritative_source"])
        )
        return jianshu_mod.bk.BodyWriteResult(
            strategy="trusted_html_paste",
            capability="rich_degraded",
            expected_structure=expected,
            actual_structure=expected,
            format_preserved=True,
            dispatched=True,
            draft_reloaded=True,
        )

    monkeypatch.setattr(jianshu_mod.fk, "resolve_body_editor", resolver)
    monkeypatch.setattr(jianshu_mod.bk, "execute_body_write_repair", execute)

    await publisher._fill_body(page, _article(), desktop_execution=True)  # noqa: SLF001

    trusted_paste.assert_awaited()
    assert resolver.await_args.args[1] == (jianshu_mod._EDITOR_SELECTOR,)
    assert resolver.await_args.kwargs == {
        "timeout": 20.0,
        "marker": "data-geo-jianshu-body",
    }


@pytest.mark.asyncio
async def test_jianshu_title_or_comment_only_fails_before_body_write(
    monkeypatch,
) -> None:
    resolver = AsyncMock(return_value=None)
    execute = AsyncMock(side_effect=AssertionError("must fail before body write"))
    monkeypatch.setattr(jianshu_mod.fk, "resolve_body_editor", resolver)
    monkeypatch.setattr(jianshu_mod.bk, "execute_body_write_repair", execute)

    with pytest.raises(PlatformDownError, match="Kalamu 编辑器未出现"):
        await JianshuPublisher()._fill_body(object(), _article())  # noqa: SLF001

    execute.assert_not_awaited()
    assert jianshu_mod._TITLE_SELECTOR not in jianshu_mod._EDITOR_SELECTORS
    assert all("comment" not in selector.lower() for selector in jianshu_mod._EDITOR_SELECTORS)
    assert all(
        selector != '[contenteditable="true"]'
        for selector in jianshu_mod._EDITOR_SELECTORS
    )


@pytest.mark.asyncio
async def test_jianshu_main_publish_click_exception_never_falls_back(monkeypatch) -> None:
    publisher = JianshuPublisher()
    locator_click = AsyncMock(side_effect=RuntimeError("click may already have happened"))
    checkpoints: list[str] = []

    class Locator:
        first = type("Target", (), {"click": locator_click})()

    class Page:
        def locator(self, _selector: str):
            return Locator()

    publisher._find_publish_button = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._dismiss_overlays = AsyncMock()  # noqa: SLF001
    monkeypatch.setattr(jianshu_mod.bk, "eval_script", AsyncMock(return_value=True))

    async def on_step(_message: str, state: str) -> None:
        checkpoints.append(state)

    with pytest.raises(UnknownError, match="禁止再次点击"):
        await publisher._click_publish_and_extract(Page(), _article(), on_step)  # noqa: SLF001

    locator_click.assert_awaited_once()
    assert checkpoints == ["final_submit_started"]


@pytest.mark.asyncio
async def test_jianshu_confirmation_click_exception_is_single_attempt(monkeypatch) -> None:
    publisher = JianshuPublisher()
    events: list[str] = []

    class Target:
        async def click(self, **_kwargs) -> None:
            events.append("click")
            raise RuntimeError("click may already have been delivered")

    class Locator:
        first = Target()

        async def count(self) -> int:
            return 1

    class Page:
        def locator(self, _selector: str):
            return Locator()

    monkeypatch.setattr(jianshu_mod.bk, "eval_script", AsyncMock(return_value=True))

    async def continuation() -> None:
        events.append("continuation")

    with pytest.raises(UnknownError, match="禁止再次点击"):
        await publisher._click_by_texts(  # noqa: SLF001
            Page(), 6.0, "直接发布", before_click=continuation
        )

    assert events == ["continuation", "click"]


@pytest.mark.asyncio
async def test_jianshu_confirmation_continuation_runs_once_before_single_click(monkeypatch) -> None:
    publisher = JianshuPublisher()
    events: list[str] = []

    class Target:
        async def click(self, **_kwargs) -> None:
            events.append("click")

    class Locator:
        first = Target()

        async def count(self) -> int:
            return 1

    class Page:
        def locator(self, _selector: str):
            return Locator()

    monkeypatch.setattr(jianshu_mod.bk, "eval_script", AsyncMock(return_value=True))

    async def continuation() -> None:
        events.append("continuation")

    clicked = await publisher._click_by_texts(  # noqa: SLF001
        Page(), 6.0, "直接发布", before_click=continuation
    )

    assert clicked is True
    assert events == ["continuation", "click"]


@pytest.mark.asyncio
async def test_jianshu_missing_confirmation_returns_without_continuation(monkeypatch) -> None:
    publisher = JianshuPublisher()
    clock = iter((0.0, 0.0, 1.0))
    no_target = AsyncMock(return_value=False)
    continuation = AsyncMock()
    monkeypatch.setattr(jianshu_mod.bk, "eval_script", no_target)
    monkeypatch.setattr(
        jianshu_mod, "asyncio",
        SimpleNamespace(
            get_event_loop=lambda: SimpleNamespace(time=lambda: next(clock)),
            sleep=AsyncMock(),
        ),
    )

    clicked = await publisher._click_by_texts(  # noqa: SLF001
        object(), 0.5, "直接发布", before_click=continuation
    )

    assert clicked is False
    no_target.assert_awaited_once()
    continuation.assert_not_awaited()


@pytest.mark.asyncio
async def test_jianshu_no_confirmation_observes_success_without_second_click(monkeypatch) -> None:
    publisher = JianshuPublisher()
    steps: list[str] = []

    class Page:
        clicks = 0

        async def evaluate(self, _script: str) -> bool:
            self.clicks += 1
            return True

    page = Page()
    page.locator = lambda _selector: _primary_locator(page)
    publisher._find_publish_button = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._dismiss_overlays = AsyncMock()  # noqa: SLF001
    publisher._bind_phone_gate = AsyncMock(return_value=False)  # noqa: SLF001
    publisher._image_upload_fail_gate = AsyncMock(return_value=False)  # noqa: SLF001
    publisher._click_by_texts = AsyncMock(return_value=False)  # noqa: SLF001
    publisher._article_url_from_current_receipt = AsyncMock(  # noqa: SLF001
        return_value=("https://www.jianshu.com/p/new123", "new123")
    )

    async def scoped_eval(_page, _expr, *, default, _func=None, _arg=None):
        assert _func == jianshu_mod._SUCCESS_SCOPE_JS  # noqa: SLF001
        return True

    monkeypatch.setattr(jianshu_mod.bk, "eval_script", scoped_eval)
    monkeypatch.setattr(jianshu_mod.bk, "has_element", AsyncMock(side_effect=[False, False, False, True]))
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", AsyncMock())

    async def on_step(_message: str, state: str) -> None:
        steps.append(state)

    result = await publisher._click_publish_and_extract(page, _article(), on_step)  # noqa: SLF001

    assert result == ("https://www.jianshu.com/p/new123", "new123")
    assert page.clicks == 1
    assert steps == ["final_submit_started", "final_submit_continuation_end"]
    assert publisher._submission_receipt == "scoped_success_ui"


@pytest.mark.asyncio
async def test_jianshu_unreadable_red_notice_without_receipt_stays_unknown(monkeypatch) -> None:
    publisher = JianshuPublisher()
    steps: list[str] = []

    class Page:
        clicks = 0

        async def evaluate(self, _script: str) -> bool:
            self.clicks += 1
            return True

    page = Page()
    page.locator = lambda _selector: _primary_locator(page)
    publisher._find_publish_button = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._dismiss_overlays = AsyncMock()  # noqa: SLF001
    publisher._bind_phone_gate = AsyncMock(return_value=False)  # noqa: SLF001
    publisher._image_upload_fail_gate = AsyncMock(return_value=False)  # noqa: SLF001
    publisher._click_by_texts = AsyncMock(return_value=False)  # noqa: SLF001
    publisher._article_url_from_current_receipt = AsyncMock()  # noqa: SLF001
    clock = iter((0.0, 61.0))
    monkeypatch.setattr(
        jianshu_mod, "asyncio",
        SimpleNamespace(
            get_event_loop=lambda: SimpleNamespace(time=lambda: next(clock)),
            sleep=AsyncMock(),
        ),
    )
    monkeypatch.setattr(jianshu_mod.bk, "eval_script", AsyncMock(return_value=True))
    monkeypatch.setattr(jianshu_mod.bk, "has_element", AsyncMock(return_value=False))

    async def on_step(_message: str, state: str) -> None:
        steps.append(state)

    with pytest.raises(UnknownError, match="未检测到可核验的成功回执"):
        await publisher._click_publish_and_extract(page, _article(), on_step)  # noqa: SLF001

    assert page.clicks == 1
    assert steps == ["final_submit_started", "final_submit_continuation_end"]
    assert publisher._submission_receipt is None
    publisher._article_url_from_current_receipt.assert_not_awaited()  # noqa: SLF001


@pytest.mark.asyncio
async def test_jianshu_primary_click_exception_stays_unknown_without_retry(monkeypatch) -> None:
    publisher = JianshuPublisher()
    steps: list[str] = []

    class Page:
        clicks = 0

        async def evaluate(self, _script: str) -> bool:
            self.clicks += 1
            raise RuntimeError("dispatch may already have happened")

    page = Page()
    page.locator = lambda _selector: _primary_locator(
        page, error=RuntimeError("dispatch may already have happened")
    )
    publisher._find_publish_button = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._dismiss_overlays = AsyncMock()  # noqa: SLF001
    publisher._click_by_texts = AsyncMock()  # noqa: SLF001
    monkeypatch.setattr(jianshu_mod.bk, "eval_script", AsyncMock(return_value=True))

    async def on_step(_message: str, state: str) -> None:
        steps.append(state)

    with pytest.raises(UnknownError, match="点击结果无法确认"):
        await publisher._click_publish_and_extract(page, _article(), on_step)  # noqa: SLF001

    assert page.clicks == 1
    assert steps == ["final_submit_started"]
    publisher._click_by_texts.assert_not_awaited()  # noqa: SLF001


@pytest.mark.asyncio
async def test_jianshu_post_submit_image_failure_never_reclicks_or_mutates_body(
    monkeypatch,
) -> None:
    publisher = JianshuPublisher()
    article = _rich_degraded_image_article()
    events: list[str] = []

    class Page:
        primary_clicks = 0

        async def evaluate(self, _script: str) -> bool:
            self.primary_clicks += 1
            events.append("primary-click")
            return True

    page = Page()
    page.locator = lambda _selector: _primary_locator(
        page, counter="primary_clicks", events=events
    )
    publisher._find_publish_button = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._dismiss_overlays = AsyncMock()  # noqa: SLF001
    publisher._bind_phone_gate = AsyncMock(return_value=False)  # noqa: SLF001
    monkeypatch.setattr(jianshu_mod.bk, "eval_script", AsyncMock(return_value=True))
    publisher._image_upload_fail_gate = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._remove_broken_images = AsyncMock(  # noqa: SLF001
        side_effect=AssertionError("post-submit body mutation is forbidden")
    )
    publisher._fill_body = AsyncMock(  # noqa: SLF001
        side_effect=AssertionError("post-submit body rewrite is forbidden")
    )

    async def confirm_once(_page, _timeout, *_texts, before_click=None) -> None:
        assert before_click is not None
        await before_click()
        events.append("confirm-click")

    publisher._click_by_texts = confirm_once  # type: ignore[method-assign]  # noqa: SLF001
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", AsyncMock())

    async def on_step(_message: str, state: str) -> None:
        events.append(state)

    with pytest.raises(UnknownError, match="图片上传失败"):
        await publisher._click_publish_and_extract(page, article, on_step)  # noqa: SLF001

    assert page.primary_clicks == 1
    assert events == [
        "final_submit_started",
        "primary-click",
        "final_submit_continuation",
        "confirm-click",
        "final_submit_continuation_end",
    ]
    publisher._image_upload_fail_gate.assert_awaited_once()  # noqa: SLF001
    publisher._remove_broken_images.assert_not_awaited()  # noqa: SLF001
    publisher._fill_body.assert_not_awaited()  # noqa: SLF001


def test_jianshu_receipt_zero_match_has_no_stable_article_id() -> None:
    assert JianshuPublisher._unique_article_url([]) == ("", "")  # noqa: SLF001


def test_jianshu_receipt_multiple_matches_are_ambiguous() -> None:
    assert JianshuPublisher._unique_article_url(  # noqa: SLF001
        ["https://www.jianshu.com/p/newone", "/p/newtwo"]
    ) == ("", "")


@pytest.mark.asyncio
async def test_jianshu_success_toast_ignores_old_sidebar_article_link() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page(viewport={"width": 900, "height": 700})
            await page.set_content(
                '<aside><a href="/p/oldsidebar">旧文章</a></aside>'
                '<div class="toast">发布成功</div>'
            )
            assert await JianshuPublisher()._article_url_from_current_receipt(  # noqa: SLF001
                page
            ) == ("", "")
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_jianshu_desktop_paste_is_trusted_browser_input() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    async with playwright.async_playwright() as runtime:
        try:
            browser = await runtime.chromium.launch(headless=True)
        except playwright.Error as exc:
            if "executable doesn't exist" in str(exc).lower():
                pytest.skip("Playwright Chromium executable is not installed")
            raise
        try:
            page = await browser.new_page(viewport={"width": 900, "height": 700})
            await page.route(
                "https://www.jianshu.com/writer",
                lambda route: route.fulfill(status=200, content_type="text/html", body="<html></html>"),
            )
            await page.goto("https://www.jianshu.com/writer")
            await page.set_content(
                '<input type="text" value="旧标题">'
                '<div class="kalamu-area" contenteditable="true" '
                'style="width:600px;min-height:200px"></div>'
                '<script>document.querySelector("input").addEventListener('
                '"input", e => { window.titleTrusted=e.isTrusted; });'
                'document.querySelector(".kalamu-area").addEventListener('
                '"paste", e => { window.pasteTrusted=e.isTrusted; '
                'window.savedHtml=e.clipboardData.getData("text/html"); '
                'window.savedPlain=e.clipboardData.getData("text/plain"); });</script>'
            )
            html = "<p><strong>可信输入</strong></p>"
            class WriteGate:
                writes = 0

                def set_expected_target(self, _target):
                    pass

                async def before_write(self, *_args):
                    self.writes += 1

                async def after_write(self):
                    pass

            gate = WriteGate()
            guarded_page = GatedBrowserObject(page, gate)
            editor = SimpleNamespace(root=guarded_page, selector=".kalamu-area")
            publisher = JianshuPublisher()

            await publisher._fill_title(guarded_page, "目标标题")  # noqa: SLF001
            assert await page.evaluate("window.titleTrusted") is True
            assert await page.locator("input").input_value() == "目标标题"
            assert await publisher._trusted_paste_html(guarded_page, editor, html)  # noqa: SLF001
            assert await page.evaluate("window.pasteTrusted") is True
            assert html in await page.evaluate("window.savedHtml")
            assert "可信输入" in await page.evaluate("window.savedPlain")
            assert "可信输入" in await page.locator(".kalamu-area").inner_text()
            await page.context.grant_permissions(
                ["clipboard-read"], origin="https://www.jianshu.com"
            )
            assert await page.evaluate("navigator.clipboard.readText()") == ""
            assert gate.writes >= 5
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_jianshu_manage_page_unique_title_time_and_id_match(monkeypatch) -> None:
    publisher = JianshuPublisher()
    goto = AsyncMock()

    class Page:
        url = "https://www.jianshu.com/writer"

    page = Page()
    page.goto = goto

    async def fake_eval(_page, _handle, *, default, _func, _arg):
        assert _arg["title"] == _article().title
        assert _arg["dateMarkers"]
        return ["https://www.jianshu.com/p/unique123"]

    monkeypatch.setattr(jianshu_mod.bk, "eval_script", fake_eval)
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", AsyncMock())

    assert await publisher._article_url_from_manage(  # noqa: SLF001
        page, _article().title
    ) == ("https://www.jianshu.com/p/unique123", "unique123")
    goto.assert_awaited_once_with(
        publisher.home_url, wait_until="commit", timeout=25000
    )


@pytest.mark.asyncio
async def test_jianshu_success_without_unique_id_is_unknown_and_never_reclicked(
    monkeypatch,
) -> None:
    publisher = JianshuPublisher()
    events: list[str] = []

    class Page:
        primary_clicks = 0

        async def evaluate(self, _script: str) -> bool:
            self.primary_clicks += 1
            events.append("primary-click")
            return True

    page = Page()
    page.locator = lambda _selector: _primary_locator(
        page, counter="primary_clicks", events=events
    )
    publisher._find_publish_button = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._dismiss_overlays = AsyncMock()  # noqa: SLF001
    publisher._bind_phone_gate = AsyncMock(return_value=False)  # noqa: SLF001
    publisher._image_upload_fail_gate = AsyncMock(return_value=False)  # noqa: SLF001
    publisher._article_url_from_current_receipt = AsyncMock(return_value=("", ""))  # noqa: SLF001

    async def success_scope(_page, _expr, *, default, _func=None, _arg=None):
        if _func == jianshu_mod._SUCCESS_SCOPE_JS:  # noqa: SLF001
            return bool(_arg)
        return default

    monkeypatch.setattr(jianshu_mod.bk, "eval_script", success_scope)

    async def confirm_once(_page, _timeout, *_texts, before_click=None) -> None:
        await before_click()
        events.append("confirm-click")

    publisher._click_by_texts = confirm_once  # type: ignore[method-assign]  # noqa: SLF001
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", AsyncMock())
    monkeypatch.setattr(
        jianshu_mod.bk,
        "has_element",
        AsyncMock(side_effect=[False, False, False, True]),
    )

    async def on_step(_message: str, state: str) -> None:
        events.append(state)

    with pytest.raises(UnknownError, match="无法确认属于本次提交"):
        await publisher._click_publish_and_extract(page, _article(), on_step)  # noqa: SLF001

    assert page.primary_clicks == 1
    assert events == [
        "final_submit_started",
        "primary-click",
        "final_submit_continuation",
        "confirm-click",
        "final_submit_continuation_end",
    ]
    publisher._article_url_from_current_receipt.assert_not_awaited()  # noqa: SLF001


@pytest.mark.asyncio
async def test_jianshu_fresh_scoped_success_without_link_is_receipt(monkeypatch) -> None:
    publisher = JianshuPublisher()
    steps: list[str] = []

    class Page:
        clicks = 0

        async def evaluate(self, _script: str) -> bool:
            self.clicks += 1
            return True

    page = Page()
    page.locator = lambda _selector: _primary_locator(page)
    publisher._find_publish_button = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._dismiss_overlays = AsyncMock()  # noqa: SLF001
    publisher._bind_phone_gate = AsyncMock(return_value=False)  # noqa: SLF001
    publisher._image_upload_fail_gate = AsyncMock(return_value=False)  # noqa: SLF001
    publisher._article_url_from_current_receipt = AsyncMock(return_value=("", ""))  # noqa: SLF001

    async def confirm_once(_page, _timeout, *_texts, before_click=None) -> None:
        await before_click()

    async def scoped_eval(_page, _expr, *, default, _func=None, _arg=None):
        assert _func == jianshu_mod._SUCCESS_SCOPE_JS  # noqa: SLF001
        return True

    publisher._click_by_texts = confirm_once  # type: ignore[method-assign]  # noqa: SLF001
    monkeypatch.setattr(jianshu_mod.asyncio, "sleep", AsyncMock())
    monkeypatch.setattr(jianshu_mod.bk, "eval_script", scoped_eval)
    monkeypatch.setattr(
        jianshu_mod.bk, "has_element", AsyncMock(side_effect=[False, False, False, True])
    )

    async def on_step(_message: str, state: str) -> None:
        steps.append(state)

    assert await publisher._click_publish_and_extract(page, _article(), on_step) == ("", "")  # noqa: SLF001
    assert publisher._submission_receipt == "scoped_success_ui"
    assert page.clicks == 1
    assert steps == [
        "final_submit_started", "final_submit_continuation", "final_submit_continuation_end"
    ]
