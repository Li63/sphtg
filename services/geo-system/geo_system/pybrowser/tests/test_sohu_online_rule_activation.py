"""Versioned Sohu online publishing must bind account and page rules before writes."""

from __future__ import annotations

import hashlib

from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.errors import PlatformDownError
from app.publishers import sohu as sohu_mod
from app.publishers.sohu import SUB_ACCOUNT_EXTRA_KEY, SohuPublisher
from app.publishers.sohu_page_rules import load_sohu_page_rules
from app.schemas import Account, Article, CookieBundle, OriginStorage, PublishOpts


def _article() -> Article:
    return Article(title="搜狐完整正文测试", content="完整正文内容")


@pytest.mark.asyncio
async def test_online_cover_opens_local_tab_before_unique_file_dispatch() -> None:
    rules = load_sohu_page_rules()
    cover = rules["fields"]["cover"]
    events: list[str] = []

    def control(name: str, *, count: int = 1):
        return SimpleNamespace(
            count=AsyncMock(return_value=count),
            is_visible=AsyncMock(return_value=True),
            wait_for=AsyncMock(),
            click=AsyncMock(side_effect=lambda **_: events.append(name)),
            set_input_files=AsyncMock(side_effect=lambda _: events.append(name)),
        )

    opener, dialog, local_tab, file_input = (
        control("open"), control("dialog"), control("local_tab"), control("file"),
    )
    dialog.get_by_text = lambda label, exact: local_tab if (
        label == "本地上传" and exact
    ) else None
    page = SimpleNamespace(locator=lambda sel: {
        cover["locator"]: opener,
        ".el-dialog[role='dialog']:visible": dialog,
        cover["file_input_locator"]: file_input,
    }[sel])
    publisher = SohuPublisher()
    publisher._online_page_rules = rules

    await publisher._set_candidate_cover_file(page, "/tmp/cover.png")

    assert events == ["open", "local_tab", "file"]
    file_input.set_input_files.assert_awaited_once_with("/tmp/cover.png")


@pytest.mark.asyncio
async def test_online_cover_rejects_ambiguous_input_before_file_dispatch() -> None:
    rules = load_sohu_page_rules()
    cover = rules["fields"]["cover"]
    opener = SimpleNamespace(
        count=AsyncMock(return_value=1), is_visible=AsyncMock(return_value=True),
        click=AsyncMock(),
    )
    local_tab = SimpleNamespace(count=AsyncMock(return_value=1), click=AsyncMock())
    dialog = SimpleNamespace(
        wait_for=AsyncMock(), count=AsyncMock(return_value=1),
        get_by_text=lambda *_args, **_kwargs: local_tab,
    )
    file_input = SimpleNamespace(
        wait_for=AsyncMock(), count=AsyncMock(return_value=2),
        set_input_files=AsyncMock(),
    )
    page = SimpleNamespace(locator=lambda sel: {
        cover["locator"]: opener,
        ".el-dialog[role='dialog']:visible": dialog,
        cover["file_input_locator"]: file_input,
    }[sel])
    publisher = SohuPublisher()
    publisher._online_page_rules = rules

    with pytest.raises(PlatformDownError, match="文件输入未唯一"):
        await publisher._set_candidate_cover_file(page, "/tmp/cover.png")
    file_input.set_input_files.assert_not_awaited()


@pytest.mark.asyncio
async def test_online_optional_cover_error_closes_overlay_before_continuing() -> None:
    publisher = SohuPublisher()
    publisher._online_rules_enabled = True
    publisher._set_candidate_cover_file = AsyncMock(
        side_effect=PlatformDownError("ambiguous cover input"),
    )
    publisher._dismiss_cover_dialog = AsyncMock()
    page = SimpleNamespace()

    with pytest.raises(PlatformDownError, match="ambiguous cover input"):
        await publisher._upload_cover(page, "/tmp/cover.png", lambda _step: None)
    publisher._dismiss_cover_dialog.assert_awaited_once_with(page)


@pytest.mark.asyncio
async def test_online_cover_skips_ambiguous_existing_images(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = SohuPublisher()
    publisher._online_rules_enabled = True
    publisher._set_candidate_cover_file = AsyncMock()
    publisher._dismiss_cover_dialog = AsyncMock()
    page = SimpleNamespace()
    calls: list[str] = []

    async def eval_script(*_args, _func: str, **_kwargs):
        calls.append(_func)
        return "ambiguous"

    monkeypatch.setattr(sohu_mod.bk, "eval_script", eval_script)
    await publisher._upload_cover(page, "/tmp/cover.png", lambda _step: None)

    assert calls == [sohu_mod._COVER_SELECT_UNIQUE_JS]
    publisher._dismiss_cover_dialog.assert_awaited_once_with(page)


@pytest.mark.asyncio
@pytest.mark.parametrize("version", ["unsupported", "2026-11-27.2"])
async def test_unknown_online_rule_version_stops_before_page_access(
    version: str,
) -> None:
    publisher = SohuPublisher()
    page = SimpleNamespace(goto=AsyncMock(side_effect=AssertionError("page touched")))
    with pytest.raises(PlatformDownError):
        await publisher.publish(
            page,
            Account(id=1, platform_code="sohu", platform_subject_hash="a" * 64),
            _article(), PublishOpts(page_rules_version=version),
        )
    page.goto.assert_not_awaited()


@pytest.mark.asyncio
async def test_versioned_online_rule_without_stored_subject_stops_before_editor(
) -> None:
    publisher = SohuPublisher()
    publisher._open_editor = AsyncMock(side_effect=AssertionError("editor entered"))
    page = SimpleNamespace(url="https://mp.sohu.com/")
    with pytest.raises(PlatformDownError, match="账号主体证据无效"):
        await publisher.publish(
            page,
            Account(
                id=1, platform_code="sohu", platform_subject_hash="",
                extra_config={SUB_ACCOUNT_EXTRA_KEY: "fixture-matrix-account"},
                cookies=CookieBundle(extra={SUB_ACCOUNT_EXTRA_KEY: "fixture-matrix-account"}),
            ),
            _article(), PublishOpts(page_rules_version="2026-12-02.2"),
        )
    publisher._open_editor.assert_not_awaited()


@pytest.mark.asyncio
async def test_online_matrix_route_uses_captured_subject_not_generic_account_label() -> None:
    publisher = SohuPublisher()
    publisher._open_editor = AsyncMock(side_effect=AssertionError("editor entered"))
    account = Account(
        id=1, platform_code="sohu", account_name="child",
        platform_subject_hash=hashlib.sha256(b"sohu\x00123").hexdigest(),
        cookies=CookieBundle(
            primaryOrigin="https://mp.sohu.com",
            sessionStorage={"currentAccount": '{"id":123,"name":"parent"}'},
            extra={SUB_ACCOUNT_EXTRA_KEY: "child"},
        ),
    )

    with pytest.raises(AssertionError, match="editor entered"):
        await publisher.publish(
            SimpleNamespace(url="https://mp.sohu.com/"), account, _article(),
            PublishOpts(page_rules_version="2026-12-02.2"),
        )

    assert publisher._open_editor.await_args.args[1] == "child"


def test_existing_sohu_session_target_uses_only_sohu_origin() -> None:
    from app.publishers.sohu import _target_sub_account

    account = Account(
        id=1, platform_code="sohu",
        cookies=CookieBundle(
            primaryOrigin="https://other.example",
            localStorage={"currentAccount": '{"id":123,"name":"wrong"}'},
            origins=[OriginStorage(
                origin="https://mp.sohu.com",
                localStorage={"currentAccount": '{"id":456,"name":"target"}'},
            )],
        ),
    )
    assert _target_sub_account(account) == "target"
    account.cookies.origins = []
    assert _target_sub_account(account) == ""


@pytest.mark.asyncio
async def test_online_title_writer_uses_json_locator(monkeypatch: pytest.MonkeyPatch) -> None:
    publisher = SohuPublisher()
    publisher._online_rules_enabled = True
    publisher._online_page_rules = load_sohu_page_rules()
    monkeypatch.setattr(sohu_mod, "_wait_visible_ok", AsyncMock(return_value=True))
    title_field = SimpleNamespace(
        count=AsyncMock(return_value=1),
        fill=AsyncMock(), evaluate=AsyncMock(return_value=True),
        input_value=AsyncMock(return_value="示例标题"),
    )
    page = SimpleNamespace(
        locator=lambda _selector: title_field,
    )
    await publisher._fill_title(page, "示例标题")
    title_field.count.assert_awaited_once()
    title_field.fill.assert_awaited_once_with("示例标题", timeout=5000)
    title_field.input_value.assert_awaited_once()


@pytest.mark.asyncio
async def test_unbound_sohu_subject_freezes_then_rejects_switch() -> None:
    publisher = SohuPublisher()
    publisher._online_matrix_name = "fixture-matrix-account"
    publisher._online_subject_hash = ""
    page = SimpleNamespace(
        url="https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle",
        evaluate=AsyncMock(side_effect=[
            ["fixture-matrix-account"], {"id": "1234", "name": "fixture-matrix-account"},
            ["fixture-matrix-account"], {"id": "5678", "name": "fixture-matrix-account"},
        ]),
    )
    await publisher._assert_online_identity(page)
    assert publisher._online_subject_hash == hashlib.sha256(b"sohu\0" + b"1234").hexdigest()
    with pytest.raises(PlatformDownError, match="账号主体未确认"):
        await publisher._assert_online_identity(page)


@pytest.mark.asyncio
async def test_online_identity_without_saved_matrix_target_rejects_visible_subject() -> None:
    publisher = SohuPublisher()
    publisher._online_matrix_name = ""
    publisher._online_account_label = "single-account"
    publisher._online_subject_hash = ""
    page = SimpleNamespace(
        url="https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle",
        evaluate=AsyncMock(side_effect=[
            ["single-account"], {"id": "1234", "name": "single-account"},
            ["single-account"], {"id": "5678", "name": "single-account"},
        ]),
    )
    with pytest.raises(PlatformDownError, match="账号主体未确认"):
        await publisher._assert_online_identity(page)
    assert publisher._online_matrix_name == ""
    assert publisher._online_subject_hash == ""


@pytest.mark.asyncio
async def test_online_identity_never_uses_generic_account_label_as_target() -> None:
    publisher = SohuPublisher()
    publisher._online_matrix_name = ""  # noqa: SLF001
    publisher._online_account_label = "child"  # noqa: SLF001
    page = SimpleNamespace(
        url="https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle",
        evaluate=AsyncMock(side_effect=[
            ["child"], {"id": "1234", "name": "child"},
        ]),
    )

    with pytest.raises(PlatformDownError, match="账号主体未确认"):
        await publisher._assert_online_identity(page)  # noqa: SLF001
    assert publisher._online_matrix_name == ""  # noqa: SLF001
    assert publisher._online_subject_hash == ""  # noqa: SLF001


@pytest.mark.asyncio
async def test_online_identity_without_saved_target_rejects_name_mismatch() -> None:
    publisher = SohuPublisher()
    publisher._online_matrix_name = ""
    publisher._online_subject_hash = ""
    page = SimpleNamespace(
        url="https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle",
        evaluate=AsyncMock(side_effect=[
            ["visible-account"], {"id": "1234", "name": "different-account"},
        ]),
    )
    with pytest.raises(PlatformDownError, match="账号主体未确认"):
        await publisher._assert_online_identity(page)


@pytest.mark.asyncio
@pytest.mark.parametrize(("visible", "subject", "expected_stage"), [
    ([], {"id": "1234", "name": "parent"}, "sohu_identity_visible"),
    (["child"], None, "sohu_identity_subject_malformed"),
    (["child"], {"state": "missing"}, "sohu_identity_subject_missing"),
    (["child"], {"state": "malformed"}, "sohu_identity_subject_malformed"),
    (["child"], {"id": "0", "name": "child"}, "sohu_identity_subject_invalid_id"),
    (["child"], {"id": "1234", "name": ""}, "sohu_identity_subject_invalid_name"),
    (["other"], {"id": "1234", "name": "other"}, "sohu_identity_target"),
    (["child"], {"id": "1234", "name": "child"}, "sohu_identity_hash"),
])
async def test_online_identity_failure_exposes_only_fixed_substage(
    monkeypatch: pytest.MonkeyPatch,
    visible: list[str], subject: dict[str, str] | None, expected_stage: str,
) -> None:
    publisher = SohuPublisher()
    publisher._online_matrix_name = "child"  # noqa: SLF001
    publisher._online_subject_hash = "a" * 64  # noqa: SLF001
    stages: list[str] = []
    monkeypatch.setattr(sohu_mod.bk, "mark_failure_substage", stages.append)
    page = SimpleNamespace(
        url="https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle",
        evaluate=AsyncMock(side_effect=[visible, subject]),
    )

    with pytest.raises(PlatformDownError, match="账号主体未确认"):
        await publisher._assert_online_identity(page)  # noqa: SLF001
    assert stages == [expected_stage]


@pytest.mark.asyncio
async def test_missing_subject_recovers_once_via_exact_management_target(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = SohuPublisher()
    publisher._online_matrix_name = "child"  # noqa: SLF001
    page = SimpleNamespace(
        url="https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle",
        evaluate=AsyncMock(side_effect=[
            ["child"], {"state": "missing"},
            True,
            True,
            ["child"], {"state": "ready", "id": "1234", "name": "child"},
        ]),
    )
    publisher._open_editor_from_management = AsyncMock()  # noqa: SLF001
    stages: list[str] = []
    monkeypatch.setattr(sohu_mod.bk, "mark_failure_substage", stages.append)

    await publisher._assert_online_identity(page, recover_missing=True)  # noqa: SLF001

    publisher._open_editor_from_management.assert_awaited_once_with(  # noqa: SLF001
        page, "child", reloads=0,
    )
    assert publisher._online_subject_hash == hashlib.sha256(  # noqa: SLF001
        b"sohu\0" + b"1234"
    ).hexdigest()
    assert stages == []


@pytest.mark.asyncio
@pytest.mark.parametrize(("initial_blank", "returned_blank", "stage"), [
    (False, None, "sohu_identity_subject_missing"),
    (True, False, "sohu_identity_recovery_nonblank"),
])
async def test_missing_subject_never_navigates_away_from_nonblank_draft(
    monkeypatch: pytest.MonkeyPatch,
    initial_blank: bool, returned_blank: bool | None, stage: str,
) -> None:
    publisher = SohuPublisher()
    publisher._online_matrix_name = "child"  # noqa: SLF001
    publisher._online_identity_failure = AsyncMock(  # noqa: SLF001
        return_value="sohu_identity_subject_missing",
    )
    publisher._blank_for_identity_recovery = AsyncMock(  # noqa: SLF001
        side_effect=[initial_blank, returned_blank] if returned_blank is not None
        else [initial_blank],
    )
    publisher._open_editor_from_management = AsyncMock()  # noqa: SLF001
    stages: list[str] = []
    monkeypatch.setattr(sohu_mod.bk, "mark_failure_substage", stages.append)
    page = SimpleNamespace()

    with pytest.raises(PlatformDownError, match="账号主体未确认"):
        await publisher._assert_online_identity(page, recover_missing=True)  # noqa: SLF001

    assert stages == [stage]
    assert publisher._open_editor_from_management.await_count == int(  # noqa: SLF001
        initial_blank,
    )


@pytest.mark.asyncio
@pytest.mark.parametrize("choice_error", [
    "target_missing", "seen_ambiguous", "wrong_account",
])
async def test_identity_recovery_does_not_write_title_when_choice_unconfirmed(
    monkeypatch: pytest.MonkeyPatch, choice_error: str,
) -> None:
    publisher = SohuPublisher()
    publisher._online_matrix_name = "child"  # noqa: SLF001
    publisher._online_identity_failure = AsyncMock(  # noqa: SLF001
        return_value="sohu_identity_subject_missing",
    )
    publisher._blank_for_identity_recovery = AsyncMock(return_value=True)  # noqa: SLF001
    publisher._open_editor_from_management = AsyncMock(  # noqa: SLF001
        side_effect=PlatformDownError(choice_error),
    )
    publisher._fill_title = AsyncMock()  # noqa: SLF001
    page = SimpleNamespace()
    with pytest.raises(PlatformDownError):
        await publisher._assert_online_identity(page, recover_missing=True)  # noqa: SLF001
    publisher._fill_title.assert_not_awaited()  # noqa: SLF001
    publisher._open_editor_from_management.assert_awaited_once()  # noqa: SLF001


@pytest.mark.asyncio
async def test_online_title_locator_failure_has_fixed_substage(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    publisher = SohuPublisher()
    publisher._online_rules_enabled = True  # noqa: SLF001
    publisher._online_page_rules = load_sohu_page_rules()  # noqa: SLF001
    monkeypatch.setattr(sohu_mod, "_wait_visible_ok", AsyncMock(return_value=True))
    stages: list[str] = []
    monkeypatch.setattr(sohu_mod.bk, "mark_failure_substage", stages.append)
    page = SimpleNamespace(locator=lambda _selector: SimpleNamespace(
        count=AsyncMock(return_value=2),
    ))

    with pytest.raises(PlatformDownError, match="不唯一"):
        await publisher._fill_title(page, "示例标题")  # noqa: SLF001
    assert stages == ["sohu_title_locator"]


@pytest.mark.asyncio
@pytest.mark.parametrize(("count", "label", "enabled", "usable"), [
    (1, "发布", True, True),
    (2, "发布", True, False),
    (1, "发布草稿", True, False),
    (1, "发布", False, False),
])
async def test_online_final_control_requires_unique_exact_actionable_button(
    count: int, label: str, enabled: bool, usable: bool,
) -> None:
    publisher = SohuPublisher()
    publisher._online_rules_enabled = True  # noqa: SLF001
    publisher._online_page_rules = {  # noqa: SLF001
        "submit_boundary": {
            "locator": "li[report-attr*='content-button-commit']",
            "label": "发布", "count": 1,
        }
    }
    control = SimpleNamespace(
        count=AsyncMock(return_value=count),
        is_visible=AsyncMock(return_value=True),
        is_enabled=AsyncMock(return_value=enabled),
        inner_text=AsyncMock(return_value=label),
        click=AsyncMock(),
    )
    page = SimpleNamespace(locator=lambda _selector: control)
    result = await publisher._online_submit_button(page)  # noqa: SLF001
    assert (result is control) is usable
    if usable:
        control.click.assert_awaited_once_with(trial=True, timeout=1500)
    else:
        control.click.assert_not_awaited()


@pytest.mark.asyncio
async def test_online_final_control_clears_optional_panel_before_checkpoint() -> None:
    publisher = SohuPublisher()
    publisher._online_page_rules = load_sohu_page_rules()
    publisher._dismiss_cover_dialog = AsyncMock()
    control = SimpleNamespace(
        count=AsyncMock(return_value=1),
        is_visible=AsyncMock(return_value=True),
        is_enabled=AsyncMock(return_value=True),
        inner_text=AsyncMock(return_value="发布"),
        click=AsyncMock(side_effect=[TimeoutError("covered"), None]),
    )
    dialog = SimpleNamespace(
        count=AsyncMock(return_value=1),
        inner_text=AsyncMock(return_value="正文图片 本地上传"),
    )
    page = SimpleNamespace(locator=lambda selector: (
        dialog if selector == ".el-dialog[role='dialog']:visible" else control
    ))
    assert await publisher._online_submit_button(  # noqa: SLF001
        page, recover_cover=True,
    ) is control
    assert control.click.await_count == 2
    publisher._dismiss_cover_dialog.assert_awaited_once_with(page)


@pytest.mark.asyncio
async def test_online_final_control_never_clears_unknown_dialog() -> None:
    publisher = SohuPublisher()
    publisher._online_page_rules = load_sohu_page_rules()
    publisher._dismiss_cover_dialog = AsyncMock()
    control = SimpleNamespace(
        count=AsyncMock(return_value=1),
        is_visible=AsyncMock(return_value=True),
        is_enabled=AsyncMock(return_value=True),
        inner_text=AsyncMock(return_value="发布"),
        click=AsyncMock(side_effect=TimeoutError("covered")),
    )
    dialog = SimpleNamespace(
        count=AsyncMock(return_value=1),
        inner_text=AsyncMock(return_value="账号验证"),
    )
    page = SimpleNamespace(locator=lambda selector: (
        dialog if selector == ".el-dialog[role='dialog']:visible" else control
    ))
    assert await publisher._online_submit_button(page, recover_cover=True) is None  # noqa: SLF001
    publisher._dismiss_cover_dialog.assert_not_awaited()
    assert await publisher._online_submit_button(page) is None  # noqa: SLF001
    publisher._dismiss_cover_dialog.assert_not_awaited()


@pytest.mark.asyncio
async def test_online_form_rechecks_content_after_optional_panel_recovery(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    events: list[str] = []
    publisher = SohuPublisher()
    publisher._online_page_rules = load_sohu_page_rules()
    publisher._online_matrix_name = "fixture-matrix-account"
    publisher._online_expected_body_html = "<p>正文</p>"
    publisher._body_editor_root = object()
    publisher._body_editor_selector = ".ql-editor"
    publisher._assert_online_identity = AsyncMock()

    async def button(_page, *, recover_cover: bool = False):
        events.append("recover" if recover_cover else "final_button")
        return object()

    publisher._online_submit_button = AsyncMock(side_effect=button)

    async def title_value():
        events.append("title")
        return "标题"

    field = SimpleNamespace(
        count=AsyncMock(return_value=1),
        is_visible=AsyncMock(return_value=True),
        input_value=title_value,
    )
    page = SimpleNamespace(locator=lambda _selector: field)

    async def read_body(*_args, **_kwargs):
        events.append("body")
        return SimpleNamespace(
            complete=True,
            actual_structure=sohu_mod.bk.summarize_html_structure("<p>正文</p>"),
        )

    monkeypatch.setattr(sohu_mod.bk, "wait_full_editor_text", read_body)
    assert await publisher._online_form_ready(page, "标题")  # noqa: SLF001
    assert events == ["recover", "title", "body", "final_button"]


@pytest.mark.asyncio
@pytest.mark.parametrize(("failed_step", "substage"), [
    ("summary", "sohu_summary_unverified"),
    ("cover", "sohu_cover_replacement_unverified"),
    ("declaration", "sohu_declaration_unverified"),
])
@pytest.mark.parametrize("form_ready", [True, False])
async def test_online_optional_failure_continues_only_with_complete_actionable_form(
    monkeypatch: pytest.MonkeyPatch,
    failed_step: str,
    substage: str,
    form_ready: bool,
) -> None:
    stages: list[str] = []
    monkeypatch.setattr(sohu_mod.bk, "mark_failure_substage", stages.append)
    publisher = SohuPublisher()
    publisher._open_editor = AsyncMock()
    publisher._assert_online_identity = AsyncMock()
    publisher._fill_title = AsyncMock()
    publisher._fill_body = AsyncMock()
    publisher._fill_summary = AsyncMock(
        side_effect=RuntimeError("optional failure") if failed_step == "summary" else None,
    )
    publisher._upload_cover = AsyncMock(
        side_effect=RuntimeError("optional failure") if failed_step == "cover" else None,
    )
    publisher._select_creation_declaration = AsyncMock(
        side_effect=RuntimeError("optional failure") if failed_step == "declaration" else None,
        return_value="无需声明",
    )
    publisher._online_form_ready = AsyncMock(return_value=form_ready)
    publisher._click_publish_and_extract = AsyncMock(return_value="")
    page = SimpleNamespace(url="https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle")
    account = Account(
        id=1,
        platform_code="sohu",
        platform_subject_hash="a" * 64,
        extra_config={SUB_ACCOUNT_EXTRA_KEY: "fixture-matrix-account"},
        cookies=CookieBundle(extra={SUB_ACCOUNT_EXTRA_KEY: "fixture-matrix-account"}),
    )

    if form_ready:
        await publisher.publish(
            page, account, _article(), PublishOpts(page_rules_version="2026-12-02.2"),
            AsyncMock(),
        )
        publisher._click_publish_and_extract.assert_awaited_once()
    else:
        with pytest.raises(PlatformDownError):
            await publisher.publish(
                page, account, _article(), PublishOpts(page_rules_version="2026-12-02.2"),
                AsyncMock(),
            )
        publisher._click_publish_and_extract.assert_not_awaited()
    assert stages == [substage]


@pytest.mark.asyncio
@pytest.mark.parametrize(("names", "subject", "allowed"), [
    (["fixture-matrix-account"], {"id": "1234", "name": "fixture-matrix-account"}, True),
    (["fixture-matrix-account", "fixture-matrix-account"], {"id": "1234", "name": "fixture-matrix-account"}, False),
    (["fixture-matrix-account", "other"], {"id": "1234", "name": "fixture-matrix-account"}, False),
    (["fixture-matrix-account"], {"id": "5678", "name": "fixture-matrix-account"}, False),
    (["fixture-matrix-account"], {"id": "1234", "name": "other"}, True),
    (["fixture-matrix-account"], {"id": "1234", "name": ""}, False),
])
async def test_online_identity_requires_unique_visible_name_and_bound_subject(
    names: list[str], subject: dict[str, str], allowed: bool,
) -> None:
    publisher = SohuPublisher()
    publisher._online_matrix_name = "fixture-matrix-account"
    publisher._online_subject_hash = hashlib.sha256(b"sohu\0" + b"1234").hexdigest()
    page = SimpleNamespace(
        url="https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle",
        evaluate=AsyncMock(side_effect=[names, subject]),
    )
    if allowed:
        await publisher._assert_online_identity(page)
    else:
        with pytest.raises(PlatformDownError, match="账号主体未确认"):
            await publisher._assert_online_identity(page)
    assert page.evaluate.await_count == 2


@pytest.mark.asyncio
async def test_online_publish_identity_failure_stops_before_title_dispatch() -> None:
    publisher = SohuPublisher()
    publisher._open_editor = AsyncMock()  # noqa: SLF001
    publisher._fill_title = AsyncMock()  # noqa: SLF001
    publisher._open_editor_from_management = AsyncMock(  # noqa: SLF001
        side_effect=PlatformDownError("matrix target unavailable"),
    )
    publisher._blank_for_identity_recovery = AsyncMock(return_value=True)  # noqa: SLF001
    page = SimpleNamespace(
        url="https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle",
        evaluate=AsyncMock(side_effect=[
            ["child"], {"state": "missing"},
        ]),
    )
    account = Account(
        id=1, platform_code="sohu", account_name="child",
        platform_subject_hash="a" * 64,
        extra_config={SUB_ACCOUNT_EXTRA_KEY: "child"},
        cookies=CookieBundle(extra={SUB_ACCOUNT_EXTRA_KEY: "child"}),
    )

    with pytest.raises(PlatformDownError):
        await publisher.publish(
            page, account, _article(), PublishOpts(page_rules_version="2026-12-02.2"),
        )
    publisher._fill_title.assert_not_awaited()  # noqa: SLF001
    publisher._open_editor_from_management.assert_awaited_once_with(  # noqa: SLF001
        page, "child", reloads=0,
    )


@pytest.mark.parametrize(("bundle", "public_target", "expected"), [
    (CookieBundle(primaryOrigin="https://mp.sohu.com", sessionStorage={
        "currentAccount": '{"id":1234,"name":"target"}',
    }), "", None),
    (CookieBundle(primaryOrigin="https://other.example", sessionStorage={
        "currentAccount": '{"id":1234,"name":"wrong"}',
    }, origins=[OriginStorage(origin="https://mp.sohu.com", sessionStorage={
        "currentAccount": '{"id":4567,"name":"target"}',
    })]), "", None),
    (CookieBundle(extra={SUB_ACCOUNT_EXTRA_KEY: "target"}), "", "target"),
    (CookieBundle(primaryOrigin="https://other.example", sessionStorage={
        "currentAccount": '{"id":1234,"name":"wrong"}',
    }), "", None),
    (CookieBundle(primaryOrigin="https://mp.sohu.com", sessionStorage={
        "currentAccount": '{"name":"target"}',
    }), "", None),
    (CookieBundle(primaryOrigin="https://mp.sohu.com", sessionStorage={
        "currentAccount": '{"id":true,"name":"target"}',
    }), "", None),
    (CookieBundle(primaryOrigin="https://mp.sohu.com", sessionStorage={
        "currentAccount": '{bad-json',
    }), "", None),
    (CookieBundle(primaryOrigin="https://mp.sohu.com", sessionStorage={
        "currentAccount": '{"id":1234,"name":"target"}',
    }), "other", None),
    (CookieBundle(primaryOrigin="https://mp.sohu.com", sessionStorage={
        "currentAccount": '{"id":1234,"name":"target"}',
    }, extra={SUB_ACCOUNT_EXTRA_KEY: "other"}), "", "other"),
    (CookieBundle(), "public-only", None),
    (CookieBundle(), "", None),
])
def test_online_target_uses_only_bound_sohu_subject_and_rejects_conflict(
    bundle: CookieBundle, public_target: str, expected: str | None,
) -> None:
    account = Account(
        id=1, platform_code="sohu", account_name="generic desktop label",
        cookies=bundle,
        extra_config={SUB_ACCOUNT_EXTRA_KEY: public_target} if public_target else {},
    )
    if expected is None:
        with pytest.raises(PlatformDownError, match="目标未确认"):
            sohu_mod._online_target_sub_account(account)  # noqa: SLF001
    else:
        assert sohu_mod._online_target_sub_account(account) == expected  # noqa: SLF001


@pytest.mark.asyncio
async def test_online_missing_target_stops_before_editor_navigation() -> None:
    publisher = SohuPublisher()
    publisher._open_editor = AsyncMock()  # noqa: SLF001
    with pytest.raises(PlatformDownError, match="目标未确认"):
        await publisher.publish(
            SimpleNamespace(url="https://mp.sohu.com/"),
            Account(id=1, platform_code="sohu", account_name="generic desktop label"),
            _article(), PublishOpts(page_rules_version="2026-12-02.2"),
        )
    publisher._open_editor.assert_not_awaited()  # noqa: SLF001


@pytest.mark.parametrize(("bundle", "public", "stage"), [
    (CookieBundle(), {}, "sohu_identity_target_missing"),
    (CookieBundle(extra={SUB_ACCOUNT_EXTRA_KEY: "target"},
                  primaryOrigin="https://mp.sohu.com", sessionStorage={
        "currentAccount": '{"name":"target"}',
    }), {}, "sohu_identity_target_invalid"),
    (CookieBundle(extra={SUB_ACCOUNT_EXTRA_KEY: "target"}),
     {SUB_ACCOUNT_EXTRA_KEY: "other"}, "sohu_identity_target_conflict"),
])
def test_online_target_prewrite_failure_has_fixed_substage(
    monkeypatch: pytest.MonkeyPatch,
    bundle: CookieBundle,
    public: dict[str, str],
    stage: str,
) -> None:
    stages: list[str] = []
    monkeypatch.setattr(sohu_mod.bk, "mark_failure_substage", stages.append)
    account = Account(
        id=1, platform_code="sohu", account_name="generic desktop label",
        cookies=bundle, extra_config=public,
    )
    with pytest.raises(PlatformDownError, match="目标未确认"):
        sohu_mod._online_target_sub_account(account)  # noqa: SLF001
    assert stages == [stage]
