"""An online claim must choose one frozen rule version before browser navigation."""

from __future__ import annotations

from unittest.mock import AsyncMock

import pytest

from app.errors import PlatformDownError
from app.publishers.toutiao import ToutiaoPublisher
from app.schemas import Article, PublishOpts


@pytest.mark.asyncio
async def test_unknown_online_rule_version_stops_before_browser_access(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ToutiaoPublisher()
    browser_guard = AsyncMock(side_effect=AssertionError("browser must stay untouched"))
    monkeypatch.setattr(publisher, "_install_editor_optional_config_guard", browser_guard)

    with pytest.raises(PlatformDownError):
        await publisher._run(  # noqa: SLF001
            object(), Article(title="测试标题", content="完整正文"),
            PublishOpts(page_rules_version="unknown-version"),
        )
    browser_guard.assert_not_awaited()


@pytest.mark.asyncio
async def test_empty_online_rule_version_keeps_legacy_path(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ToutiaoPublisher()
    browser_guard = AsyncMock(side_effect=RuntimeError("legacy path entered"))
    monkeypatch.setattr(publisher, "_install_editor_optional_config_guard", browser_guard)

    with pytest.raises(RuntimeError, match="legacy path entered"):
        await publisher._run(  # noqa: SLF001
            object(), Article(title="测试标题", content="完整正文"),
            PublishOpts(page_rules_version=""),
        )
    assert publisher._candidate_page_rules is None  # noqa: SLF001
    browser_guard.assert_awaited_once()


@pytest.mark.asyncio
async def test_online_optional_ai_failure_does_not_abort_required_form(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = {  # noqa: SLF001
        "fields": {"declarations": {"ai_label": "引用AI"}}
    }
    publisher._desktop_execution = False  # noqa: SLF001
    publisher._online_rules_enabled = True  # noqa: SLF001
    optional_click = AsyncMock(side_effect=PlatformDownError("optional control moved"))
    monkeypatch.setattr(publisher, "_select_candidate_declaration", optional_click)
    emitted = AsyncMock()
    monkeypatch.setattr(publisher, "_emit", emitted)

    await publisher._declare_ai(  # noqa: SLF001
        object(), PublishOpts(declare_ai_generated=True), None,
    )
    optional_click.assert_awaited_once()
    emitted.assert_awaited_once_with(None, "AI生成声明", "unverified")


def test_online_rule_version_survives_request_model_validation() -> None:
    opts = PublishOpts.model_validate({"page_rules_version": "2026-11-27.2"})
    assert opts.page_rules_version == "2026-11-27.2"
    assert opts.model_dump()["page_rules_version"] == "2026-11-27.2"


@pytest.mark.asyncio
async def test_online_optional_personal_declaration_failure_continues(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = {  # noqa: SLF001
        "fields": {"declarations": {"personal_opinion_label": "个人观点，仅供参考"}}
    }
    publisher._online_rules_enabled = True  # noqa: SLF001
    optional_click = AsyncMock(side_effect=PlatformDownError("optional control moved"))
    monkeypatch.setattr(publisher, "_select_candidate_declaration", optional_click)
    emitted = AsyncMock()
    monkeypatch.setattr(publisher, "_emit", emitted)

    await publisher._select_personal_opinion_declaration(object(), None)  # noqa: SLF001
    optional_click.assert_awaited_once()
    emitted.assert_awaited_once_with(None, "作品声明", "unverified")


@pytest.mark.asyncio
@pytest.mark.parametrize(("cover_stage", "substage"), [
    ("single_file_dispatch", "toutiao_cover_file_dispatch"),
    ("single_upload_ack", "toutiao_cover_upload_ack"),
    ("single_commit_thumbnail", "toutiao_cover_commit"),
])
async def test_terminal_cover_failure_persists_bounded_substage(
    monkeypatch: pytest.MonkeyPatch, cover_stage: str, substage: str,
) -> None:
    from app.publishers import toutiao as toutiao_mod

    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = {"fields": {}}  # noqa: SLF001
    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_toasts", AsyncMock())
    monkeypatch.setattr(publisher, "_cover_account_signal", AsyncMock(return_value="no_strong_signal"))

    async def upload(*_args, **_kwargs) -> bool:
        publisher._cover_upload_stage = cover_stage  # noqa: SLF001
        raise PlatformDownError("cover probe failed")

    monkeypatch.setattr(publisher, "_upload_cover", upload)
    marked: list[str] = []
    monkeypatch.setattr(toutiao_mod.bk, "mark_failure_substage", marked.append)
    with pytest.raises(PlatformDownError):
        await publisher._setup_cover(object(), "sample.png")  # noqa: SLF001
    assert marked == [substage]


@pytest.mark.asyncio
@pytest.mark.parametrize("cleanup", ["_dismiss_desktop_notice", "_dismiss_toasts"])
async def test_cover_entry_cleanup_failure_stops_before_upload(
    monkeypatch: pytest.MonkeyPatch, cleanup: str,
) -> None:
    from app.publishers import toutiao as toutiao_mod

    publisher = ToutiaoPublisher()
    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_toasts", AsyncMock())
    getattr(publisher, cleanup).side_effect = PlatformDownError("cleanup failed")
    upload = AsyncMock()
    monkeypatch.setattr(publisher, "_upload_cover", upload)
    marked: list[str] = []
    monkeypatch.setattr(toutiao_mod.bk, "mark_failure_substage", marked.append)

    with pytest.raises(PlatformDownError):
        await publisher._setup_cover(object(), "sample.png")  # noqa: SLF001

    upload.assert_not_awaited()
    assert marked == ["toutiao_cover_entry_cleanup"]


@pytest.mark.asyncio
@pytest.mark.parametrize(("thumbnail", "expected"), [
    (True, "toutiao_cover_existing_thumbnail"),
    (False, "toutiao_cover_overlay_present"),
])
async def test_cover_precheck_failure_has_distinct_terminal_substage(
    monkeypatch: pytest.MonkeyPatch, thumbnail: bool, expected: str,
) -> None:
    from app.publishers import toutiao as toutiao_mod

    class Overlay:
        async def count(self) -> int:
            return 1

    class Page:
        def locator(self, _selector: str) -> Overlay:
            return Overlay()

    publisher = ToutiaoPublisher()
    publisher._candidate_page_rules = {"fields": {"cover": {  # noqa: SLF001
        "overlay_locator": ".byte-drawer:visible",
        "file_input_locator": "input[type=file]",
    }}}
    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_toasts", AsyncMock())
    monkeypatch.setattr(publisher, "_cover_thumbnail_present", AsyncMock(return_value=thumbnail))
    monkeypatch.setattr(publisher, "_cover_account_signal", AsyncMock(return_value="no_strong_signal"))
    select_radio = AsyncMock()
    monkeypatch.setattr(publisher, "_select_cover_radio", select_radio)
    marked: list[str] = []
    monkeypatch.setattr(toutiao_mod.bk, "mark_failure_substage", marked.append)

    with pytest.raises(PlatformDownError):
        await publisher._setup_cover(Page(), "sample.png")  # noqa: SLF001

    select_radio.assert_not_awaited()
    assert marked == [expected]


@pytest.mark.asyncio
async def test_cover_fallback_that_succeeds_does_not_mark_terminal_failure(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from app.publishers import toutiao as toutiao_mod

    publisher = ToutiaoPublisher()
    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_toasts", AsyncMock())

    async def no_uploaded_cover(*_args, **_kwargs) -> bool:
        publisher._cover_upload_stage = "single_upload_ack"  # noqa: SLF001
        return False

    monkeypatch.setattr(publisher, "_upload_cover", no_uploaded_cover)
    monkeypatch.setattr(publisher, "_select_cover_radio", AsyncMock(return_value=True))
    monkeypatch.setattr(toutiao_mod.asyncio, "sleep", AsyncMock())
    marked: list[str] = []
    monkeypatch.setattr(toutiao_mod.bk, "mark_failure_substage", marked.append)

    await publisher._setup_cover(object(), "sample.png")  # noqa: SLF001
    assert marked == []


@pytest.mark.asyncio
@pytest.mark.parametrize("selection_raises", [False, True])
async def test_online_no_cover_choice_defers_until_after_body(
    monkeypatch: pytest.MonkeyPatch, selection_raises: bool,
) -> None:
    from app.publishers import toutiao as toutiao_mod

    publisher = ToutiaoPublisher()
    publisher._online_rules_enabled = True  # noqa: SLF001
    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_toasts", AsyncMock())
    monkeypatch.setattr(
        publisher, "_cover_account_state",
        AsyncMock(return_value=("no_strong_signal", None)),
    )
    selection = AsyncMock(
        side_effect=PlatformDownError("selector moved")
        if selection_raises else None,
        return_value=False,
    )
    monkeypatch.setattr(publisher, "_select_cover_radio", selection)
    emitted = AsyncMock()
    monkeypatch.setattr(publisher, "_emit", emitted)
    marked: list[str] = []
    monkeypatch.setattr(toutiao_mod.bk, "mark_failure_substage", marked.append)

    await publisher._setup_cover(object(), "")  # noqa: SLF001

    selection.assert_awaited_once()
    emitted.assert_awaited_once_with(None, "封面复核", "deferred")
    assert marked == []


@pytest.mark.asyncio
async def test_online_no_cover_choice_keeps_account_failure_terminal(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = ToutiaoPublisher()
    publisher._online_rules_enabled = True  # noqa: SLF001
    monkeypatch.setattr(publisher, "_dismiss_desktop_notice", AsyncMock())
    monkeypatch.setattr(publisher, "_dismiss_toasts", AsyncMock())
    monkeypatch.setattr(publisher, "_select_cover_radio", AsyncMock(return_value=False))
    monkeypatch.setattr(
        publisher, "_cover_account_state",
        AsyncMock(return_value=("login_page", PlatformDownError("account changed"))),
    )

    with pytest.raises(PlatformDownError, match="account changed"):
        await publisher._setup_cover(object(), "")  # noqa: SLF001


@pytest.mark.asyncio
@pytest.mark.parametrize("existing_cover", [True, False])
@pytest.mark.parametrize("category", ["", "group", "label", "click", "readback"])
async def test_online_no_cover_recheck_uses_viable_existing_cover_only(
    monkeypatch: pytest.MonkeyPatch, existing_cover: bool, category: str,
) -> None:
    from app.publishers import toutiao as module

    publisher = ToutiaoPublisher()
    publisher._cover_radio_failure_category = category  # noqa: SLF001
    marked: list[str] = []
    monkeypatch.setattr(module.bk, "mark_failure_substage", marked.append)
    publisher._expected_candidate_account = "fixture-account"  # noqa: SLF001
    publisher._expected_candidate_subject_hash = "a" * 64  # noqa: SLF001

    class Page:
        async def wait_for_load_state(self, *_args, **_kwargs) -> None:
            return None

    async def noop(*_args, **_kwargs):
        return None

    async def classify(_page):
        return "ok", None

    monkeypatch.setattr(
        publisher, "_install_editor_optional_config_guard", AsyncMock(return_value=object())
    )
    for name in (
        "_remove_editor_optional_config_guard", "_open_editor", "_warmup_real_input",
        "_wait_for_editor_ready", "_dismiss_desktop_notice_and_recover_editor",
        "_dismiss_draft_recovery", "_dismiss_toasts", "_ensure_body_editor_ready",
        "_clear_editor_draft", "_check_candidate_editor_controls", "_fill_title",
        "_setup_cover", "_fill_body", "_declare_ai",
        "_select_personal_opinion_declaration", "_validate_pre_submit",
    ):
        monkeypatch.setattr(publisher, name, AsyncMock(side_effect=noop))
    monkeypatch.setattr(publisher, "_classify_page", classify)
    monkeypatch.setattr(publisher, "_select_cover_radio", AsyncMock(return_value=False))
    monkeypatch.setattr(
        publisher, "_cover_account_state", AsyncMock(return_value=("account_ok", None))
    )
    monkeypatch.setattr(
        publisher, "_cover_thumbnail_present", AsyncMock(return_value=existing_cover)
    )
    submit = AsyncMock(return_value="https://www.toutiao.com/article/123456/")
    monkeypatch.setattr(publisher, "_click_publish_and_extract", submit)

    opts = PublishOpts(page_rules_version="2026-11-27.2")
    article = Article(title="测试标题", content="完整正文")
    if existing_cover:
        await publisher._run(Page(), article, opts)  # noqa: SLF001
        submit.assert_awaited_once()
        assert marked == []
    else:
        with pytest.raises(PlatformDownError):
            await publisher._run(Page(), article, opts)  # noqa: SLF001
        submit.assert_not_awaited()
        assert marked == [
            "toutiao_cover_recheck" if not category
            else f"toutiao_cover_recheck_{category}"
        ]
