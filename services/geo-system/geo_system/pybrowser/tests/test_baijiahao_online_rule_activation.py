"""Versioned Baijiahao rules verify the account on the editor before writes."""

from __future__ import annotations

import asyncio
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

from app.errors import PlatformDownError
from app.publishers.baijiahao import BaijiahaoPublisher
from app.schemas import Account, Article, PublishOpts


def _article() -> Article:
    return Article(title="百家号候选规则测试", content="完整正文", cover_local_path="/tmp/fixture.png")


@pytest.mark.asyncio
@pytest.mark.parametrize("version", ["unsupported", "2026-12-01.0"])
async def test_unknown_online_rule_version_stops_before_page_access(version: str) -> None:
    publisher = BaijiahaoPublisher()
    page = SimpleNamespace(goto=AsyncMock(side_effect=AssertionError("page touched")))
    with pytest.raises(PlatformDownError):
        await publisher.publish(
            page, Account(id=1, platform_code="baijiahao"),
            _article(), PublishOpts(page_rules_version=version),
        )
    page.goto.assert_not_awaited()


@pytest.mark.asyncio
async def test_ready_rule_without_stored_subject_enters_existing_publisher() -> None:
    publisher = BaijiahaoPublisher()
    publisher._run = AsyncMock(return_value="online adapter")
    listeners: dict[str, list] = {}
    page = SimpleNamespace(
        on=lambda name, callback: listeners.setdefault(name, []).append(callback),
        remove_listener=lambda name, callback: listeners[name].remove(callback),
        context=None,
    )
    result = await publisher.publish(
        page, Account(id=1, platform_code="baijiahao", platform_subject_hash=""),
        _article(), PublishOpts(page_rules_version="2026-12-05.4"),
    )
    assert result == "online adapter"
    assert publisher._online_rules_enabled
    publisher._run.assert_awaited_once()


@pytest.mark.asyncio
async def test_online_title_writer_uses_json_locator(monkeypatch: pytest.MonkeyPatch) -> None:
    from app.publishers import baijiahao as mod
    from app.publishers.baijiahao_page_rules import load_baijiahao_page_rules

    publisher = BaijiahaoPublisher()
    publisher._online_rules_enabled = True
    publisher._online_page_rules = load_baijiahao_page_rules()
    monkeypatch.setattr(mod.bk, "wait_visible", AsyncMock())
    page = SimpleNamespace(evaluate=AsyncMock(return_value="示例标题"))
    await publisher._fill_title(page, "示例标题")
    assert page.evaluate.await_args.args[1] == [
        publisher._online_page_rules["fields"]["title"]["locator"], "示例标题",
    ]


@pytest.mark.asyncio
async def test_unbound_baijiahao_subject_freezes_then_rejects_switch() -> None:
    from app.baijia_subject import hash_baijiahao_subject

    publisher = BaijiahaoPublisher()
    original = "1" * 32 + "." + "a" * 64
    changed = "2" * 32 + "." + "b" * 64
    publisher._online_account_name = "已核验作者"
    publisher._online_subject_observer = SimpleNamespace(
        result=AsyncMock(side_effect=[(original, "已核验作者"), (changed, "其他作者")])
    )
    await publisher._assert_online_subject(object())
    assert publisher._online_subject_hash == hash_baijiahao_subject(original)
    with pytest.raises(PlatformDownError, match="主体与认领账号不一致"):
        await publisher._assert_online_subject(object())


@pytest.mark.asyncio
async def test_empty_version_preserves_legacy_execution() -> None:
    publisher = BaijiahaoPublisher()
    publisher._run = AsyncMock(return_value="legacy")
    result = await publisher.publish(
        object(), Account(id=1, platform_code="baijiahao"),
        _article(), PublishOpts(page_rules_version=""),
    )
    assert result == "legacy"
    publisher._run.assert_awaited_once()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("count", "visible", "enabled", "label", "accepted"),
    [
        (1, True, True, "发布", True),
        (2, True, True, "发布", False),
        (1, False, True, "发布", False),
        (1, True, False, "发布", False),
        (1, True, True, "存草稿", False),
    ],
)
async def test_online_final_button_requires_unique_exact_actionable_control(
    count: int, visible: bool, enabled: bool, label: str, accepted: bool,
) -> None:
    publisher = BaijiahaoPublisher()
    publisher._online_rules_enabled = True
    publisher._online_page_rules = {
        "submit_boundary": {"locator": 'button[data-testid="publish-btn"]', "label": "发布"}
    }
    button = SimpleNamespace(
        count=AsyncMock(return_value=count),
        is_visible=AsyncMock(return_value=visible),
        is_enabled=AsyncMock(return_value=enabled),
        inner_text=AsyncMock(return_value=label),
        click=AsyncMock(),
    )
    page = SimpleNamespace(locator=lambda _selector: button)
    if accepted:
        assert await publisher._unique_publish_button(page) is button
    else:
        with pytest.raises(PlatformDownError):
            await publisher._unique_publish_button(page)
    button.click.assert_not_awaited()


class _PublishPage:
    def __init__(self) -> None:
        self.url = "https://baijiahao.baidu.com/builder/rc/edit?type=news"
        self.listeners: dict[str, object] = {}

    def on(self, event: str, callback: object) -> None:
        self.listeners[event] = callback

    def remove_listener(self, event: str, callback: object) -> None:
        if self.listeners.get(event) is callback:
            del self.listeners[event]


@pytest.mark.asyncio
async def test_online_subject_change_after_continuation_checkpoint_never_clicks() -> None:
    from app.errors import UnknownError

    publisher = BaijiahaoPublisher()
    publisher._online_rules_enabled = True
    publisher._assert_online_subject = AsyncMock(
        side_effect=PlatformDownError("identity changed")
    )
    click = AsyncMock()
    button = SimpleNamespace(count=AsyncMock(return_value=1), click=click)
    panel = SimpleNamespace(
        is_visible=AsyncMock(return_value=True),
        get_by_role=lambda *_args, **_kwargs: button,
    )
    page = SimpleNamespace(
        locator=lambda _selector: SimpleNamespace(all=AsyncMock(return_value=[panel]))
    )
    checkpoint = AsyncMock()

    with pytest.raises(UnknownError, match="账号主体无法确认"):
        await publisher._click_publish_confirmation_once(
            page, checkpoint, timeout=1.0, desktop_execution=True,
            submit_request_seen=asyncio.Event(),
        )

    checkpoint.assert_awaited_once_with(
        "确认百家号最终发布", "final_submit_continuation"
    )
    click.assert_not_awaited()


@pytest.mark.asyncio
async def test_online_account_change_before_checkpoint_never_dispatches_final_click(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from app.publishers import baijiahao as mod

    publisher = BaijiahaoPublisher()
    publisher._online_rules_enabled = True
    publisher._assert_online_subject = AsyncMock(
        side_effect=PlatformDownError("identity changed")
    )
    button = SimpleNamespace(click=AsyncMock())
    publisher._unique_publish_button = AsyncMock(return_value=button)
    publisher._dismiss_tour = AsyncMock()
    monkeypatch.setattr(mod.bk, "wait_visible", AsyncMock())
    page = _PublishPage()
    checkpoint = AsyncMock()

    with pytest.raises(PlatformDownError, match="identity changed"):
        await publisher._click_publish_and_extract(page, checkpoint)

    checkpoint.assert_not_awaited()
    button.click.assert_awaited_once_with(timeout=5000, trial=True)
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_online_account_change_after_checkpoint_is_unknown_without_click(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from app.publishers import baijiahao as mod
    from app.errors import UnknownError

    publisher = BaijiahaoPublisher()
    publisher._online_rules_enabled = True
    publisher._assert_online_subject = AsyncMock(
        side_effect=[None, PlatformDownError("identity changed")]
    )
    button = SimpleNamespace(click=AsyncMock())
    publisher._unique_publish_button = AsyncMock(return_value=button)
    publisher._dismiss_tour = AsyncMock()
    monkeypatch.setattr(mod.bk, "wait_visible", AsyncMock())
    page = _PublishPage()
    checkpoint = AsyncMock()

    with pytest.raises(UnknownError, match="按钮、账号或草稿已变化"):
        await publisher._click_publish_and_extract(page, checkpoint)

    checkpoint.assert_awaited_once_with("提交百家号最终发布", "final_submit_started")
    button.click.assert_awaited_once_with(timeout=5000, trial=True)
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_online_button_change_after_checkpoint_never_dispatches_final_click(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from app.publishers import baijiahao as mod
    from app.errors import UnknownError

    publisher = BaijiahaoPublisher()
    publisher._online_rules_enabled = True
    button = SimpleNamespace(click=AsyncMock())
    publisher._unique_publish_button = AsyncMock(
        side_effect=[button, PlatformDownError("changed")]
    )
    publisher._assert_online_subject = AsyncMock()
    publisher._dismiss_tour = AsyncMock()
    monkeypatch.setattr(mod.bk, "wait_visible", AsyncMock())
    monkeypatch.setattr(
        mod.bk, "note_final_publish_click",
        lambda _page: (_ for _ in ()).throw(AssertionError("no final click")),
    )
    page = _PublishPage()
    checkpoints: list[tuple[str, str]] = []

    async def checkpoint(step: str, state: str) -> None:
        checkpoints.append((step, state))

    with pytest.raises(UnknownError, match="检查点后百家号发布按钮、账号或草稿已变化"):
        await publisher._click_publish_and_extract(page, checkpoint)

    assert checkpoints == [("提交百家号最终发布", "final_submit_started")]
    button.click.assert_awaited_once_with(timeout=5000, trial=True)
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_online_final_click_is_dispatched_once_after_checkpoint(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from app.publishers import baijiahao as mod
    from app.errors import UnknownError

    publisher = BaijiahaoPublisher()
    publisher._online_rules_enabled = True
    checkpoints: list[tuple[str, str]] = []

    async def checkpoint(step: str, state: str) -> None:
        checkpoints.append((step, state))

    async def click(*, timeout: int, trial: bool = False) -> None:
        if trial:
            assert checkpoints == []
            return
        assert timeout == 5000
        assert checkpoints == [("提交百家号最终发布", "final_submit_started")]
        raise RuntimeError("lost click response")

    button = SimpleNamespace(click=AsyncMock(side_effect=click))
    publisher._unique_publish_button = AsyncMock(return_value=button)
    publisher._assert_online_subject = AsyncMock()
    publisher._dismiss_tour = AsyncMock()
    monkeypatch.setattr(mod.bk, "wait_visible", AsyncMock())
    monkeypatch.setattr(mod.bk, "note_final_publish_click", lambda _page: None)
    page = _PublishPage()

    with pytest.raises(UnknownError, match="点击结果无法确认"):
        await publisher._click_publish_and_extract(page, checkpoint)

    assert checkpoints == [("提交百家号最终发布", "final_submit_started")]
    assert publisher._unique_publish_button.await_count == 2
    assert button.click.await_count == 2  # one non-submitting trial, one final click
    assert page.listeners == {}


@pytest.mark.asyncio
async def test_missing_observed_subject_stops_before_editor_write(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from app.publishers import baijiahao as mod

    publisher = BaijiahaoPublisher()
    publisher._online_subject_observer = SimpleNamespace(
        result=AsyncMock(return_value=("", ""))
    )
    stages: list[str] = []
    monkeypatch.setattr(mod.bk, "mark_failure_substage", stages.append)
    with pytest.raises(PlatformDownError, match="无法确认"):
        await publisher._assert_online_subject(object())
    assert stages == ["baijia_subject_evidence_missing"]
    assert publisher._online_subject_hash == ""


@pytest.mark.asyncio
async def test_reviewed_rule_enters_bound_adapter_without_browser_writes() -> None:
    publisher = BaijiahaoPublisher()
    publisher._run = AsyncMock(return_value="bound adapter")  # noqa: SLF001
    listeners: dict[str, list] = {}
    page = SimpleNamespace(
        on=lambda name, callback: listeners.setdefault(name, []).append(callback),
        remove_listener=lambda name, callback: listeners[name].remove(callback),
        context=None,
    )
    result = await publisher.publish(
        page, Account(id=1, platform_code="baijiahao", platform_subject_hash="a" * 64),
        _article(), PublishOpts(page_rules_version="2026-12-05.4"),
    )
    assert result == "bound adapter"
    assert publisher._online_rules_enabled is True  # noqa: SLF001
    assert publisher._online_subject_hash == "a" * 64  # noqa: SLF001
    publisher._run.assert_awaited_once()  # noqa: SLF001
    assert all(not callbacks for callbacks in listeners.values())


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("actual_html", "passes"),
    [
        ('<p>first</p><p>second<img src="https://img.example/a.png"></p>', True),
        ('<p>first</p><p>sec</p>', False),
        ('<p>second</p><p>first<img src="https://img.example/a.png"></p>', False),
        ('<p>first</p><p>second</p>', False),
    ],
)
async def test_online_body_rechecked_after_form_before_submit(
    monkeypatch: pytest.MonkeyPatch, actual_html: str, passes: bool,
) -> None:
    from app.publishers import baijiahao as mod

    publisher = BaijiahaoPublisher()
    publisher._online_expected_body_html = (
        '<p>first</p><p>second<img src="https://img.example/a.png"></p>'
    )
    publisher._body_write_result = SimpleNamespace(strategy="ueditor_official")
    model_read = AsyncMock(return_value=actual_html)
    monkeypatch.setattr(mod.bk, "eval_script", model_read)
    page = object()

    if passes:
        await publisher._recheck_online_body_before_submit(page)
    else:
        with pytest.raises(PlatformDownError, match="提交前正文"):
            await publisher._recheck_online_body_before_submit(page)
    assert model_read.await_count >= 2


@pytest.mark.asyncio
async def test_online_body_recheck_requires_previous_full_write() -> None:
    publisher = BaijiahaoPublisher()
    publisher._online_expected_body_html = ""
    with pytest.raises(PlatformDownError, match="缺少已核验正文"):
        await publisher._recheck_online_body_before_submit(object())
