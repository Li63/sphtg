from __future__ import annotations

import asyncio
import ast
import hashlib
import json
import os
from pathlib import Path
import shutil
import sys
import time
from types import SimpleNamespace
from unittest.mock import AsyncMock
from urllib.parse import quote

import pytest

import app.desktop_agents as desktop_agents
from app.toutiao_list_preflight import ToutiaoListCheck
from app.desktop_agents import (
    AssetAgent,
    BrowserActionGate,
    DesktopPublishFailure,
    EastmoneyInlineImagesUnsupported,
    DesktopPublishAgents,
    GatedBrowserObject,
    PlatformPublisherAgent,
    PreflightAgent,
    PublishSession,
    ResultVerifierAgent,
    _EDITOR_RULES,
    _HUMAN_SCRIPT,
    _FIXED_PLATFORM_AGENTS,
    _HUMAN_EVENT_SYNC_INTERVAL_S,
    _SUPPORTED,
    _agent_event_budget,
    _content_fingerprint,
    _dom_final_selector_rules,
    _editor_url_matches,
    _fixed_author_state,
    _final_validation_failure,
    _final_validation_payload,
    _hold_for_manual_recovery,
    _preflight_request,
    _post_submit_diagnostic_payload,
    _register_supported_publishers,
    _safe_status_message,
    _storage_init_script,
    _validate_final_submit_ready,
    _validate_local_assets,
    _wrap_browser_value,
)
from app.desktop_stdio import desktop_config
from app.drivers import load_async_playwright
from app.errors import FormatRepairExhaustedError, LoginRequiredError, PlatformDownError
from app.logging import get_logger
from app.publishers import browserkit as bk, registry
from app.publishers.jianshu import JianshuPublisher, _desktop_writer_route_class
from app.schemas import Account, Article, Cookie, CookieBundle, OriginStorage, PublishRequest, PublishResult
from app.storage_bootstrap import desktop_storage_seed_script
from app.toutiao_subject import hash_toutiao_subject
from app.zhihu_subject import _READ_ME_ID_JS, hash_zhihu_subject


@pytest.fixture(autouse=True)
def _mock_reviewed_toutiao_lists_for_downstream_agent_tests(monkeypatch):
    # These tests exercise desktop stages after the read-only list gate.
    async def clear(_page, _subject_hash, _title):
        return ToutiaoListCheck("clear")

    monkeypatch.setattr(desktop_agents, "inspect_toutiao_no_duplicate", clear)


async def _ack_reviewed_toutiao_recheck(agents: DesktopPublishAgents) -> None:
    for _ in range(1000):
        if agents.session is not None and agents.session.toutiao_recheck_requested:
            await agents.toutiao_preflight_ack(agents.session.session_id)
            return
        await asyncio.sleep(0)
    raise AssertionError("Toutiao system recheck was not requested")


@pytest.mark.parametrize(
    ("check", "message", "reason"),
    [
        ("page", "人工已关闭发布页面", "closed_page"),
        ("page", "无法确认额外浏览器标签页状态，Agent 已保持暂停", "extra_tab"),
        ("page", "人工导航到非目标平台页面，Agent 已保持暂停", "origin_changed"),
        ("page", "人工改变了发布页地址，Agent 已保持暂停", "path_changed"),
        ("page", "检测到平台账号登录态变化，Agent 已保持暂停", "cookies_changed"),
        ("page", "检测到平台账号本地登录态缺失（local:1/session:0）", "storage_missing"),
        ("page", "发布页关键结构已变化，Agent 已保持暂停", "structure_changed"),
        ("page", "发布页标题或正文编辑器不可用，Agent 已保持暂停", "editor_missing"),
        ("page", "检测到平台账号身份信号变化，Agent 已保持暂停", "identity_changed"),
        ("fingerprint", "最终提交前页面缺少标题或正文，Agent 已停止 (secret)", "content_changed"),
        ("fingerprint", "最终提交控件不可用，Agent 已停止", "target_changed"),
        ("manual_target", "target changed at https://secret.example", "target_changed"),
    ],
)
def test_final_validation_diagnostic_uses_only_fixed_enums(
    check: str, message: str, reason: str
) -> None:
    failure = _final_validation_failure(check, RuntimeError(message))
    assert _final_validation_payload(failure) == {
        "finalValidationCheck": check,
        "finalValidationReason": reason,
    }
    assert str(failure) == "最终提交前校验未通过"
    assert message not in str(failure)


def test_final_validation_diagnostic_handles_assets_and_unknown_failures() -> None:
    assert _final_validation_payload(
        _final_validation_failure("assets", ValueError("/secret/path changed"))
    ) == {
        "finalValidationCheck": "assets",
        "finalValidationReason": "asset_changed",
    }
    assert _final_validation_payload(
        _final_validation_failure("page", RuntimeError("secret Cookie value"))
    ) == {
        "finalValidationCheck": "page",
        "finalValidationReason": "probe_error",
    }
    arbitrary = DesktopPublishFailure(
        "desktop_pre_submit_validation_failed", "fixed", "final_validation",
        final_validation_check="https://secret.example",
        final_validation_reason="secret Cookie value",
    )
    assert _final_validation_payload(arbitrary) == {
        "finalValidationCheck": "unknown",
        "finalValidationReason": "unknown",
    }
    assert _final_validation_payload(DesktopPublishFailure(
        "manual_submit_target_changed", "fixed", "final_validation"
    )) == {}


@pytest.mark.asyncio
async def test_final_validation_failure_event_stays_before_checkpoint(monkeypatch) -> None:
    class Page:
        context = None

        async def add_init_script(self, _script: str) -> None:
            pass

        async def close(self) -> None:
            pass

    class Context:
        async def apply_cookies(self, _cookies) -> None:
            pass

        async def new_page(self) -> Page:
            return Page()

    class Pool:
        async def acquire(self, *_args, **_kwargs):
            return type("Lease", (), {"context": Context()})()

        async def discard(self, _lease) -> None:
            pass

    class Publisher:
        async def publish(self, _page, _account, _article, _opts, on_step=None):
            await on_step("最终提交", "final_submit_started")
            raise AssertionError("final submit must stay blocked")

    async def no_op(*_args, **_kwargs) -> None:
        pass

    async def baseline_ready(_self, gate) -> None:
        gate._baseline_ready = True

    async def fingerprint_fails(*_args) -> tuple[str, str]:
        raise RuntimeError("最终提交前页面缺少标题或正文，Agent 已停止 (secret body)")

    monkeypatch.setattr(desktop_agents, "_register_supported_publishers", lambda: None)
    monkeypatch.setattr(registry, "get", lambda _code: Publisher())
    monkeypatch.setattr(BrowserActionGate, "install", no_op)
    monkeypatch.setattr(BrowserActionGate, "wait_for_final_quiet_window", no_op)
    monkeypatch.setattr(BrowserActionGate, "validate_page", no_op)
    monkeypatch.setattr(BrowserActionGate, "final_countdown", lambda _self: asyncio.sleep(0, result=0))
    monkeypatch.setattr(PlatformPublisherAgent, "bootstrap_editor", no_op)
    monkeypatch.setattr(PreflightAgent, "establish_baseline", baseline_ready)
    monkeypatch.setattr(PreflightAgent, "fingerprint", fingerprint_fails)

    agents = DesktopPublishAgents(pool=Pool())  # type: ignore[arg-type]
    request = publish_request()
    await agents.start({
        "sessionId": "final-validation-diagnostic",
        "platformCode": "toutiao",
        "humanControlMode": "parallel",
        "taskChallenge": "opaque-challenge",
        "account": request.account.model_dump(mode="json"),
        "article": request.article.model_dump(mode="json"),
        "assets": [],
    })
    assert agents.session is not None and agents.session.task is not None
    await agents.session.task
    failures = [e for e in agents.session.events if e.event_type == "publish_failed"]
    assert len(failures) == 1
    assert failures[0].payload == {
        "code": "desktop_pre_submit_validation_failed",
        "message": "最终提交前校验未通过",
        "failureStage": "final_validation",
        "finalValidationCheck": "fingerprint",
        "finalValidationReason": "content_changed",
    }
    assert not any(e.event_type == "checkpoint_request" for e in agents.session.events)
    assert agents.session.final_submit_dispatched is False


@pytest.mark.asyncio
@pytest.mark.parametrize("platform_code", ("toutiao", "jianshu"))
async def test_post_submit_diagnostic_payload_is_fixed_for_supported_platforms(
    platform_code: str,
) -> None:
    class Publisher:
        async def post_submit_diagnostic(self, _page):
            return {
                "postSubmitRequestState": "none",
                "postSubmitBusinessState": "accepted",
                "postSubmitRoute": "https://secret.example/token",
                "postSubmitListSurface": "candidate_cards_visible",
                "secret": "must not cross boundary",
            }

    payload = await _post_submit_diagnostic_payload(
        Publisher(), object(), "publisher_unconfirmed", platform_code
    )
    assert payload == {
        "postSubmitCause": "publisher_unconfirmed",
        "postSubmitRequestState": "none",
        "postSubmitBusinessState": "accepted",
        "postSubmitRoute": "unavailable",
        "postSubmitListSurface": "candidate_cards_visible",
        "postSubmitPhase": "unavailable",
        "postSubmitConfirmationState": "unavailable",
        "postSubmitReceiptPostID": "unavailable",
    }


@pytest.mark.asyncio
async def test_post_submit_diagnostic_payload_is_unavailable_for_other_platforms() -> None:
    class Publisher:
        async def post_submit_diagnostic(self, _page):
            raise AssertionError("other platform diagnostic must not run")

    assert await _post_submit_diagnostic_payload(
        Publisher(), object(), "unexpected_exception", "csdn"
    ) == {
        "postSubmitCause": "unexpected_exception",
        "postSubmitRequestState": "unavailable",
        "postSubmitBusinessState": "unavailable",
        "postSubmitRoute": "unavailable",
        "postSubmitListSurface": "unavailable",
        "postSubmitPhase": "unavailable",
        "postSubmitConfirmationState": "unavailable",
        "postSubmitReceiptPostID": "unavailable",
    }

@pytest.mark.asyncio
@pytest.mark.parametrize("platform_code", ("toutiao", "jianshu"))
async def test_post_submit_diagnostic_failure_keeps_unavailable(
    platform_code: str,
) -> None:
    class BrokenPublisher:
        async def post_submit_diagnostic(self, _page):
            raise RuntimeError("secret URL in diagnostic failure")

    assert await _post_submit_diagnostic_payload(
        BrokenPublisher(), object(), "unexpected_exception", platform_code
    ) == {
        "postSubmitCause": "unexpected_exception",
        "postSubmitRequestState": "unavailable",
        "postSubmitBusinessState": "unavailable",
        "postSubmitRoute": "unavailable",
        "postSubmitListSurface": "unavailable",
        "postSubmitPhase": "unavailable",
        "postSubmitConfirmationState": "unavailable",
        "postSubmitReceiptPostID": "unavailable",
    }


@pytest.mark.asyncio
async def test_jianshu_post_submit_diagnostic_without_method_keeps_unavailable() -> None:
    assert await _post_submit_diagnostic_payload(
        object(), object(), "publisher_unconfirmed", "jianshu"
    ) == {
        "postSubmitCause": "publisher_unconfirmed",
        "postSubmitRequestState": "unavailable",
        "postSubmitBusinessState": "unavailable",
        "postSubmitRoute": "unavailable",
        "postSubmitListSurface": "unavailable",
        "postSubmitPhase": "unavailable",
        "postSubmitConfirmationState": "unavailable",
        "postSubmitReceiptPostID": "unavailable",
    }


@pytest.mark.asyncio
async def test_jianshu_post_submit_diagnostic_timeout_keeps_unavailable(monkeypatch) -> None:
    class Publisher:
        async def post_submit_diagnostic(self, _page):
            raise AssertionError("timed-out diagnostic must not finish")

    async def timeout_diagnostic(awaitable, *, timeout: float):
        assert timeout == 2.0
        awaitable.close()
        raise asyncio.TimeoutError

    monkeypatch.setattr(desktop_agents.asyncio, "wait_for", timeout_diagnostic)
    assert await _post_submit_diagnostic_payload(
        Publisher(), object(), "publisher_unconfirmed", "jianshu"
    ) == {
        "postSubmitCause": "publisher_unconfirmed",
        "postSubmitRequestState": "unavailable",
        "postSubmitBusinessState": "unavailable",
        "postSubmitRoute": "unavailable",
        "postSubmitListSurface": "unavailable",
        "postSubmitPhase": "unavailable",
        "postSubmitConfirmationState": "unavailable",
        "postSubmitReceiptPostID": "unavailable",
    }


class FakeLocator:
    def __init__(
        self,
        value: str = "",
        tag: str = "div",
        count: int = 1,
        visible: bool = True,
        disabled: bool = False,
        html: str | None = None,
    ) -> None:
        self.value = value
        self.tag = tag
        self._count = count
        self.visible = visible
        self.disabled = disabled
        self.html = value if html is None else html
        self.first = self

    async def count(self) -> int:
        return self._count

    async def evaluate(self, _script: str) -> str:
        return self.tag

    async def input_value(self, timeout: int = 0) -> str:
        return self.value

    async def inner_text(self, timeout: int = 0) -> str:
        return self.value

    async def inner_html(self, timeout: int = 0) -> str:
        return self.html

    async def is_visible(self) -> bool:
        return self.visible and self._count > 0

    async def is_enabled(self) -> bool:
        return not self.disabled and self._count > 0

    async def is_editable(self) -> bool:
        return not self.disabled and self._count > 0

    async def get_attribute(self, name: str) -> str | None:
        if name == "disabled" and self.disabled:
            return ""
        if name == "aria-disabled" and self.disabled:
            return "true"
        return None

    async def bounding_box(self) -> dict[str, float] | None:
        if not self.visible or self._count == 0:
            return None
        return {"x": 0, "y": 0, "width": 100, "height": 30}


@pytest.mark.asyncio
async def test_preflight_fingerprint_uses_actual_editor_readback(monkeypatch) -> None:
    checked: list[str] = []

    async def final_ready(_page, platform_code: str) -> None:
        checked.append(platform_code)

    monkeypatch.setattr(desktop_agents, "_validate_final_submit_ready", final_ready)
    async def actual_snapshot(
        _page, platform_code, _article_id, _assets, *, eastmoney_session=None
    ):
        assert (eastmoney_session is not None) is (platform_code == "eastmoney")
        return ("a" * 64, f"{platform_code} 已显示标题")

    async def valid_auto(_page, _session, _title):
        return None

    monkeypatch.setattr(desktop_agents, "_content_snapshot", actual_snapshot)
    monkeypatch.setattr(desktop_agents, "_validate_auto_editor_content", valid_auto)
    class ZhihuValidator:
        async def desktop_validate_editor_content(self, _page, _article, _title):
            return None

        async def desktop_validate_saved_body(self, _page, _article):
            return None

    page = object()
    for platform_code in _SUPPORTED:
        request = PublishRequest(
            platform_code=platform_code,
            account=Account(id=7, platform_code=platform_code),
            article=Article(id=9, title="测试 标题", content="正文"),
        )
        session = PublishSession("test", request, task_challenge="a" * 64)
        digest, title = await PreflightAgent().fingerprint(
            page, session, ZhihuValidator() if platform_code in {"zhihu", "jianshu"} else None
        )
        if platform_code in {"csdn", "baijiahao", "sohu", "toutiao", "jianshu", "eastmoney", "zhihu"}:
            assert digest == "a" * 64
            assert title == f"{platform_code} 已显示标题"
            assert session.editor_snapshot_digest == digest
        else:
            assert len(digest) == 64 and title == "测试 标题"
            session.request.article.content = "正文已改变"
            changed, _ = await PreflightAgent().fingerprint(page, session)
            assert changed != digest
    assert sorted(checked) == sorted(
        [*_SUPPORTED, *(code for code in _SUPPORTED if code not in {"csdn", "baijiahao", "sohu", "toutiao", "jianshu", "eastmoney", "zhihu"})]
    )


@pytest.mark.asyncio
async def test_eastmoney_identity_requires_exact_fixed_author_name() -> None:
    class IdentityPage:
        context = FakeContext([])

        def __init__(self, rows: list[dict[str, object]]) -> None:
            self.rows = rows

        async def evaluate(self, _script: str, selectors: list[str]) -> object:
            assert selectors == [".user-info .nick-name", ".avator-wrap .nick-name"]
            return self.rows

    account = Account(id=298, platform_code="eastmoney", account_name="科技指南")
    request = PublishRequest(
        platform_code="eastmoney", account=account,
        article=Article(id=5913, title="测试文章", content="测试正文"),
    )
    for rows in (
        [{"text": "科技指南", "fixed": False}],
        [{"text": "其他作者", "fixed": True}],
        [{"text": "科技指南", "fixed": True}, {"text": "其他作者", "fixed": True}],
        [],
    ):
        gate = BrowserActionGate(PublishSession("test", request), IdentityPage(rows), account)
        with pytest.raises(DesktopPublishFailure, match="目标账号作者名"):
            await gate._account_identity_signature(enforce=True)

    gate = BrowserActionGate(
        PublishSession("test", request),
        IdentityPage([{"text": "科技指南", "fixed": True}]), account,
    )
    assert await gate._account_identity_signature(enforce=True)

    generic = Account(id=298, platform_code="eastmoney", account_name="东方财富")
    generic_request = request.model_copy(update={"account": generic})
    gate = BrowserActionGate(
        PublishSession("test", generic_request),
        IdentityPage([{"text": "东方财富", "fixed": True}]), generic,
    )
    with pytest.raises(DesktopPublishFailure, match="目标账号作者名"):
        await gate._account_identity_signature(enforce=True)


@pytest.mark.asyncio
async def test_jianshu_identity_uses_first_party_profile_name() -> None:
    class ProfilePage:
        context = FakeContext([])

        def __init__(self, name: str | Exception) -> None:
            self.name = name
            self.calls = 0

        async def evaluate(self, script: str) -> object:
            assert script == desktop_agents._JIANSHU_PROFILE_NAME_JS
            self.calls += 1
            if isinstance(self.name, Exception):
                raise self.name
            return self.name

    account = Account(
        id=468, platform_code="jianshu", account_name="目标简书作者",
    )
    request = PublishRequest(
        platform_code="jianshu", account=account,
        article=Article(id=3204, title="测试文章", content="测试正文"),
    )
    matching = ProfilePage("目标简书作者")
    gate = BrowserActionGate(PublishSession("jianshu-identity", request), matching, account)
    signature = await gate._account_identity_signature(enforce=True)
    assert signature == (hashlib.sha256("目标简书作者".encode()).hexdigest(),)
    assert matching.calls == 1

    for observed, state in (
        ("其他简书作者", "different"),
        ("", "unavailable"),
        ("简书", "unavailable"),
        (RuntimeError("private cookie value"), "unavailable"),
    ):
        page = ProfilePage(observed)
        gate = BrowserActionGate(PublishSession("jianshu-identity", request), page, account)
        with pytest.raises(DesktopPublishFailure) as raised:
            await gate._account_identity_signature(enforce=True)
        assert raised.value.code == "desktop_account_validation_failed"
        assert f"state={state}" in raised.value.safe_message
        assert "目标简书作者" not in raised.value.safe_message
        assert "其他简书作者" not in raised.value.safe_message
        assert "private cookie value" not in raised.value.safe_message
        assert page.calls == 1

    script = desktop_agents._JIANSHU_PROFILE_NAME_JS
    assert "location.origin !== 'https://www.jianshu.com'" in script
    assert "fetch('/settings/basic.json'" in script
    assert "credentials: 'include'" in script
    assert ".click(" not in script


@pytest.mark.asyncio
async def test_baijiahao_identity_uses_selected_credentials_not_display_name() -> None:
    class ProfilePage:
        context = FakeContext([])

        def __init__(self, name: str | Exception) -> None:
            self.name = name
            self.calls = 0

        async def evaluate(self, script: str) -> object:
            assert script == desktop_agents._BAIJIA_PROFILE_NAME_JS
            self.calls += 1
            if isinstance(self.name, Exception):
                raise self.name
            return self.name

    account = Account(
        id=287, platform_code="baijiahao",
        account_name="平台备注", login_name="真实作者",
    )
    request = PublishRequest(
        platform_code="baijiahao", account=account,
        article=Article(id=5567, title="测试文章", content="测试正文"),
    )
    matching = ProfilePage("真实作者")
    gate = BrowserActionGate(PublishSession("baijiahao-identity", request), matching, account)
    signature = await gate._account_identity_signature(enforce=True)
    assert len(signature) == 1 and len(signature[0]) == 64
    assert "真实作者" not in signature[0]
    assert matching.calls == 1
    assert await gate._account_identity_signature(enforce=False) == signature
    assert matching.calls == 1
    gate._navigation_revision += 1
    assert await gate._account_identity_signature(enforce=False) == signature
    assert matching.calls == 2
    assert await gate._account_identity_signature(enforce=True) == signature
    assert matching.calls == 3
    matching.name = "其他作者"
    assert await gate._account_identity_signature(enforce=True) != signature
    assert matching.calls == 4

    for observed, state in (
        ("其他作者", "different"),
        ("百家号", "unavailable"),
        ("", "unavailable"),
        (RuntimeError("network detail"), "unavailable"),
    ):
        page = ProfilePage(observed)
        gate = BrowserActionGate(PublishSession("baijiahao-identity", request), page, account)
        observed_signature = await gate._account_identity_signature(enforce=True)
        assert len(observed_signature) == (1 if state == "different" else 0)
        assert page.calls == 1


@pytest.mark.asyncio
async def test_baijiahao_identity_prefers_page_profile_response_and_rejects_conflicts() -> None:
    class ProfilePage:
        context = FakeContext([])

        async def evaluate(self, _script: str) -> object:
            raise AssertionError("bare profile fetch must not replace observed identity")

    class Observer:
        def __init__(self, name: str, state: str) -> None:
            self.name = name
            self.state = state

        async def result(self) -> tuple[str, str]:
            return self.name, self.state

    account = Account(id=287, platform_code="baijiahao", account_name="目标作者")
    request = PublishRequest(
        platform_code="baijiahao", account=account,
        article=Article(id=5567, title="测试文章", content="测试正文"),
    )
    gate = BrowserActionGate(PublishSession("baijiahao-observed", request), ProfilePage(), account)
    gate._baijia_author_observer = Observer("目标作者", "found")
    assert len((await gate._account_identity_signature(enforce=True))[0]) == 64

    gate._baijia_author_observer = Observer("", "ambiguous")
    assert await gate._account_identity_signature(enforce=True) == ()


@pytest.mark.asyncio
async def test_sohu_uses_selected_account_credential_not_editable_label() -> None:
    class AuthorPage:
        def __init__(self) -> None:
            self.author = "平台实际作者"
            self.url = "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
            self.context = FakeContext([])
            self.context.pages = [self]

        def is_closed(self) -> bool:
            return False

        async def evaluate(self, _script: str, _selectors: object) -> object:
            return [{"text": self.author, "accountId": "", "userId": "", "fixed": False}]

    account = Account(
        id=469, platform_code="sohu", account_name="sohu 桌面登录账号",
        cookies=CookieBundle(domain="mp.sohu.com"),
    )
    request = PublishRequest(
        platform_code="sohu", account=account,
        article=Article(id=7656, title="测试文章", content="测试正文"),
    )
    page = AuthorPage()
    gate = BrowserActionGate(PublishSession("sohu-selected-account", request), page, account)
    initial = await gate._account_identity_signature(enforce=True)
    assert len(initial) == 1
    gate._baseline_ready = True
    gate._baseline_url = page.url
    gate._baseline_structure = (True, True)
    gate._baseline_account_identity = initial
    gate._cookie_signature = AsyncMock(return_value=())
    gate._storage_signature = AsyncMock(return_value=())
    gate._editor_structure = AsyncMock(return_value=(True, True))
    await gate._validate_page_impl()
    page.author = "另一个平台作者"
    assert await gate._account_identity_signature(enforce=True) != initial
    with pytest.raises(RuntimeError, match="身份信号变化"):
        await gate._validate_page_impl()


@pytest.mark.asyncio
async def test_eastmoney_fingerprint_reads_editor_and_checks_no_link_payload(monkeypatch) -> None:
    from app.publishers.eastmoney import DESKTOP_EDITOR_RULE

    monkeypatch.setitem(_EDITOR_RULES, "eastmoney", DESKTOP_EDITOR_RULE)
    async def final_ready(_page, _platform_code: str) -> None:
        return None

    monkeypatch.setattr(desktop_agents, "_validate_final_submit_ready", final_ready)
    title_selector = "input[placeholder='标题(1-64字)']"
    body_selector = ".cfh_editor_area[contenteditable='true']"
    marked_body = '[data-geo-eastmoney-body="1"]'
    page = FakePage(
        {
            title_selector: ("目标标题", "input"),
            body_selector: ("错误区域", "div"),
            marked_body: ("正文链接结尾", "div"),
        },
        html_values={marked_body: "<p>正文链接结尾</p>"},
    )
    request = PublishRequest(
        platform_code="eastmoney",
        account=Account(id=298, platform_code="eastmoney", account_name="科技指南"),
        article=Article(id=5913, title="目标标题", content="正文[链接](https://example.com)结尾"),
    )
    session = PublishSession("test", request, task_challenge="test-challenge")
    digest, title = await PreflightAgent().fingerprint(page, session)
    assert len(digest) == 64 and digest == session.editor_snapshot_digest
    assert title == "目标标题"

    page.html_values[marked_body] = "<p>正文已被替换</p>"
    with pytest.raises(RuntimeError, match="正文"):
        await PreflightAgent().fingerprint(page, session)
    page.html_values[marked_body] = "<p>正文<a href='https://example.com'>链接</a>结尾</p>"
    with pytest.raises(RuntimeError, match="外链"):
        await PreflightAgent().fingerprint(page, session)
    page.html_values[marked_body] = "<p>正文链接结尾</p>"
    page.values[title_selector] = ("错误标题", "input")
    with pytest.raises(RuntimeError, match="标题"):
        await PreflightAgent().fingerprint(page, session)


@pytest.mark.asyncio
async def test_eastmoney_missing_staged_inline_image_fails_before_submit(monkeypatch) -> None:
    from app.publishers.eastmoney import DESKTOP_EDITOR_RULE

    monkeypatch.setitem(_EDITOR_RULES, "eastmoney", DESKTOP_EDITOR_RULE)
    monkeypatch.setattr(
        desktop_agents, "_validate_final_submit_ready", lambda *_args: asyncio.sleep(0)
    )
    title_selector = "input[placeholder='标题(1-64字)']"
    marked_body = '[data-geo-eastmoney-body="1"]'
    page = FakePage(
        {title_selector: ("目标标题", "input"), marked_body: ("正文", "div")},
        html_values={marked_body: "<p>正文</p>"},
    )
    request = PublishRequest(
        platform_code="eastmoney",
        account=Account(id=298, platform_code="eastmoney", account_name="科技指南"),
        article=Article(id=5913, title="目标标题", content="正文 ![图](https://example.com/a.png)"),
    )
    with pytest.raises(RuntimeError, match="图片"):
        await PreflightAgent().fingerprint(page, PublishSession("test", request))


@pytest.mark.asyncio
async def test_eastmoney_same_image_count_wrong_image_fails_closed(monkeypatch) -> None:
    from app.publishers.eastmoney import DESKTOP_EDITOR_RULE

    monkeypatch.setitem(_EDITOR_RULES, "eastmoney", DESKTOP_EDITOR_RULE)
    monkeypatch.setattr(
        desktop_agents, "_validate_final_submit_ready", lambda *_args: asyncio.sleep(0)
    )
    marked_body = '[data-geo-eastmoney-body="1"]'
    page = FakePage(
        {
            "input[placeholder='标题(1-64字)']": ("目标标题", "input"),
            marked_body: ("正文", "div"),
        },
        html_values={marked_body: "<p>正文</p><img src='https://wrong.example/image.png'>"},
    )
    request = PublishRequest(
        platform_code="eastmoney",
        account=Account(id=298, platform_code="eastmoney", account_name="科技指南"),
        article=Article(
            id=9001, title="目标标题", content="正文 ![图](https://source.example/image.png)",
            inline_images={"https://source.example/image.png": "/tmp/assigned-image.png"},
        ),
    )
    with pytest.raises(RuntimeError, match="逐张核验"):
        await PreflightAgent().fingerprint(page, PublishSession("test", request))


def test_eastmoney_inline_image_task_stops_before_browser_write() -> None:
    request = publish_request()
    request.platform_code = "eastmoney"
    request.account.platform_code = "eastmoney"
    request.article.content = "正文 ![图](https://source.example/image.png)"
    with pytest.raises(EastmoneyInlineImagesUnsupported, match="浏览器填写前停止"):
        _preflight_request(request)


@pytest.mark.asyncio
async def test_eastmoney_reads_only_unique_marked_iframe_body(monkeypatch) -> None:
    from app.publishers.eastmoney import DESKTOP_EDITOR_RULE

    monkeypatch.setitem(_EDITOR_RULES, "eastmoney", DESKTOP_EDITOR_RULE)
    monkeypatch.setattr(
        desktop_agents, "_validate_final_submit_ready", lambda *_args: asyncio.sleep(0)
    )
    marked_body = '[data-geo-eastmoney-body="1"]'
    page = FakePage({"input[placeholder='标题(1-64字)']": ("目标标题", "input")})
    iframe = FakePage(
        {marked_body: ("目标正文", "div")},
        html_values={marked_body: "<p>目标正文</p>"},
    )
    page.frames = [page, iframe]
    request = PublishRequest(
        platform_code="eastmoney",
        account=Account(id=298, platform_code="eastmoney", account_name="科技指南"),
        article=Article(id=9001, title="目标标题", content="目标正文"),
    )
    session = PublishSession("test", request)
    digest, _ = await PreflightAgent().fingerprint(page, session)
    assert digest == session.editor_snapshot_digest
    page.values[marked_body] = ("另一编辑器", "div")
    with pytest.raises(RuntimeError, match="不唯一"):
        await PreflightAgent().fingerprint(page, session)


@pytest.mark.asyncio
async def test_eastmoney_final_ready_rejects_unmarked_other_body(monkeypatch) -> None:
    from app.publishers.eastmoney import DESKTOP_EDITOR_RULE

    monkeypatch.setitem(_EDITOR_RULES, "eastmoney", DESKTOP_EDITOR_RULE)
    page = FakePage({
        "input[placeholder='标题(1-64字)']": ("目标标题", "input"),
        ".cfh_editor_area[contenteditable='true']": ("其他正文", "div"),
        "div.button_publish.item.editor-btn.editor-main-btn": ("发布", "div"),
    })
    with pytest.raises(RuntimeError, match="正文编辑器不可用"):
        await _validate_final_submit_ready(page, "eastmoney")
    page.values['[data-geo-eastmoney-body="1"]'] = ("已填写正文", "div")
    await _validate_final_submit_ready(page, "eastmoney")


class FakePage:
    def __init__(
        self,
        values: dict[str, tuple[str, str]],
        image_count: int = 0,
        html_values: dict[str, str] | None = None,
    ) -> None:
        self.values = values
        self.image_count = image_count
        self.html_values = html_values or {}
        self.form_state: list[dict[str, object]] = []
        self.frames = [self]

    def locator(self, selector: str) -> FakeLocator:
        if selector == "img":
            return FakeLocator(count=self.image_count)
        value, tag = self.values.get(selector, ("", "div"))
        return FakeLocator(
            value=value,
            tag=tag,
            count=1 if value else 0,
            html=self.html_values.get(selector, value),
        )

    def frame_locator(self, frame_selector: str):
        page = self

        class Frame:
            def locator(self, inner_selector: str) -> FakeLocator:
                return page.locator(f"{frame_selector} >>> {inner_selector}")

        return Frame()

    async def evaluate(self, script: str, *args: object) -> object:
        if "data-geo-content-state" in script:
            return self.form_state
        if "document.querySelectorAll('img,[role=\"img\"]" in script:
            return []
        return None


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("values", "expected"),
    [
        (
            {'[data-geo-zhihu-body="1"]': ("PRIVATE BODY", "div")},
            "zhihu_snapshot:title=missing;body=present;editor=not_checked",
        ),
        (
            {
                "textarea.Input[placeholder*='标题']": ("PRIVATE TITLE", "textarea"),
                ".public-DraftEditor-content": ("PRIVATE BODY", "div"),
            },
            "zhihu_snapshot:title=present;body=missing;editor=unique",
        ),
    ],
)
async def test_zhihu_missing_snapshot_reports_only_fixed_states(values, expected) -> None:
    page = FakePage(values)
    with pytest.raises(RuntimeError, match="最终提交前页面缺少标题或正文") as failure:
        await desktop_agents._content_snapshot(page, "zhihu", 3295)
    assert expected in str(failure.value)
    assert "PRIVATE TITLE" not in str(failure.value)
    assert "PRIVATE BODY" not in str(failure.value)


@pytest.mark.asyncio
async def test_zhihu_missing_snapshot_read_error_still_fails_closed() -> None:
    class BrokenBody(FakeLocator):
        async def inner_text(self, timeout: int = 0) -> str:
            raise RuntimeError("PRIVATE BODY")

    class BrokenPage(FakePage):
        def locator(self, selector: str) -> FakeLocator:
            if selector == '[data-geo-zhihu-body="1"]':
                return BrokenBody(count=1)
            return super().locator(selector)

    page = BrokenPage({"textarea.Input[placeholder*='标题']": ("PRIVATE TITLE", "textarea")})
    with pytest.raises(RuntimeError, match="zhihu_snapshot:title=present;body=read_error") as failure:
        await desktop_agents._content_snapshot(page, "zhihu", 3295)
    assert "PRIVATE TITLE" not in str(failure.value)
    assert "PRIVATE BODY" not in str(failure.value)


class FakeContext:
    def __init__(self, cookies: list[dict[str, str]]) -> None:
        self.cookie_rows = cookies
        self.pages: list[object] = []
        self.bindings: dict[str, object] = {}
        self.init_scripts: list[str] = []
        self.listeners: dict[str, list[object]] = {}

    async def cookies(self) -> list[dict[str, str]]:
        return self.cookie_rows

    async def expose_binding(self, name: str, callback: object) -> None:
        self.bindings[name] = callback

    async def add_init_script(self, script: str) -> None:
        self.init_scripts.append(script)

    def on(self, event: str, callback: object) -> None:
        self.listeners.setdefault(event, []).append(callback)


class GatePage(FakePage):
    def __init__(self) -> None:
        super().__init__(
            {
                'textarea[placeholder*="标题"]': ("标题", "textarea"),
                '.ProseMirror[contenteditable="true"]': ("正文", "div"),
            }
        )
        self.url = "https://mp.toutiao.com/profile_v4/graphic/publish?article=123"
        self.context = FakeContext(
            [{"name": "sessionid", "value": "account-a", "domain": ".toutiao.com", "path": "/"}]
        )
        self.context.pages.append(self)
        self.evaluate_args: list[tuple[object, ...]] = []
        self.final_consumed = False
        self.storage_values: dict[str, dict[str, str | None]] = {"local": {}, "session": {}}
        self.listeners: dict[str, list[object]] = {}

    def is_closed(self) -> bool:
        return False

    async def add_init_script(self, _script: str) -> None:
        return None

    def on(self, event: str, callback: object) -> None:
        self.listeners.setdefault(event, []).append(callback)

    async def evaluate(self, script: str, *args: object) -> object:
        self.evaluate_args.append(args)
        if "localStorage.getItem" in script:
            return self.storage_values
        if "const consumed" in script:
            consumed = self.final_consumed
            self.final_consumed = False
            return consumed
        return None


def publish_request() -> PublishRequest:
    return PublishRequest(
        platform_code="toutiao",
        account=Account(
            id=7,
            platform_code="toutiao",
            cookies=CookieBundle(
                domain="toutiao.com",
                primaryOrigin="https://mp.toutiao.com",
                cookies=[Cookie(name="sessionid", value="account-a", domain=".toutiao.com")],
            ),
        ),
        article=Article(id=9, title="标题", content="正文"),
    )


@pytest.mark.asyncio
async def test_toutiao_dry_run_without_reviewed_list_extractor_stops_before_editor(
    monkeypatch,
) -> None:
    class Page:
        context = FakeContext([])

        async def add_init_script(self, _script: str) -> None:
            return None

        def is_closed(self) -> bool:
            return False

        async def close(self) -> None:
            return None

    class Identity:
        async def apply_cookies(self, _cookies) -> None:
            return None

        async def new_page(self) -> Page:
            return Page()

    class Pool:
        async def acquire(self, *_args, **_kwargs):
            return type("Lease", (), {"context": Identity()})()

        async def discard(self, _lease) -> None:
            return None

    calls: list[str] = []

    async def no_install(_self) -> None:
        return None

    async def forbidden_bootstrap(*_args) -> None:
        calls.append("editor_bootstrap")

    async def unavailable(_page, _subject_hash, _title):
        return ToutiaoListCheck("extractor_unavailable")

    monkeypatch.setattr(desktop_agents, "inspect_toutiao_no_duplicate", unavailable)
    monkeypatch.setattr(desktop_agents, "_register_supported_publishers", lambda: None)
    monkeypatch.setattr(desktop_agents.registry, "get", lambda _code: object())
    monkeypatch.setattr(BrowserActionGate, "install", no_install)
    monkeypatch.setattr(PlatformPublisherAgent, "bootstrap_editor", forbidden_bootstrap)
    request = publish_request()
    agents = DesktopPublishAgents(pool=Pool())  # type: ignore[arg-type]
    await agents.start({
        "sessionId": "toutiao-list-unavailable",
        "platformCode": "toutiao",
        "dryRun": True,
        "account": request.account.model_dump(mode="json"),
        "article": request.article.model_dump(mode="json"),
        "assets": [],
    })
    assert agents.session is not None and agents.session.task is not None
    await agents.session.task
    assert calls == []
    assert agents.session.status == "failed"
    assert agents.session.result is not None
    assert agents.session.result.error_code == "desktop_pre_submit_validation_failed"
    assert [event.event_type for event in agents.session.events] == [
        "agent_started", "toutiao_list_preflight", "publish_failed",
    ]


@pytest.mark.asyncio
@pytest.mark.parametrize("platform_code", ("csdn", "baijiahao", "sohu", "toutiao", "jianshu"))
async def test_five_platform_auto_checkpoint_reads_matching_editor_content(
    monkeypatch, platform_code: str,
) -> None:
    title = "目标文章标题"
    body = "这是目标文章的完整正文，核对后才允许自动提交。"
    title_selector = _EDITOR_RULES[platform_code]["title"][0]
    body_selector = _EDITOR_RULES[platform_code]["body"][0]
    page = FakePage(
        {title_selector: (title, "input"), body_selector: (body, "div")},
        html_values={body_selector: f"<p>{body}</p>"},
    )
    request = PublishRequest(
        platform_code=platform_code,
        account=Account(id=7, platform_code=platform_code),
        article=Article(id=9, title=title, content=body),
    )
    session = PublishSession("auto-five", request, human_control_mode="parallel")

    async def final_ready(_page, _code):
        return None

    monkeypatch.setattr(desktop_agents, "_validate_final_submit_ready", final_ready)
    publisher = (
        SimpleNamespace(desktop_validate_saved_body=AsyncMock())
        if platform_code == "jianshu" else None
    )
    digest, submitted_title = await PreflightAgent().fingerprint(page, session, publisher)
    assert len(digest) == 64
    assert submitted_title == title
    assert session.editor_snapshot_digest == digest

    page.values[title_selector] = ("别的文章标题", "input")
    with pytest.raises(RuntimeError, match="页面标题与派发文章不一致"):
        await PreflightAgent().fingerprint(page, session, publisher)

    page.values[title_selector] = (title, "input")
    page.values[body_selector] = ("正文被替换", "div")
    page.html_values[body_selector] = "<p>正文被替换</p>"
    with pytest.raises(RuntimeError, match="页面正文与派发文章不一致"):
        await PreflightAgent().fingerprint(page, session, publisher)


@pytest.mark.asyncio
async def test_auto_checkpoint_rejects_missing_inline_image_but_manual_keeps_actual_snapshot(monkeypatch) -> None:
    title = "核验插图标题"
    body = "完整正文段落"
    title_selector = _EDITOR_RULES["sohu"]["title"][0]
    body_selector = _EDITOR_RULES["sohu"]["body"][0]
    page = FakePage(
        {title_selector: (title, "input"), body_selector: (body, "div")},
        html_values={body_selector: f"<p>{body}</p>"},
    )
    request = PublishRequest(
        platform_code="sohu",
        account=Account(id=7, platform_code="sohu"),
        article=Article(id=9, title=title, content=body + "\n\n![配图](https://example.test/a.png)"),
    )

    async def final_ready(_page, _code):
        return None

    monkeypatch.setattr(desktop_agents, "_validate_final_submit_ready", final_ready)
    auto = PublishSession("auto-media", request, human_control_mode="parallel")
    with pytest.raises(RuntimeError, match="正文插图数量不一致"):
        await PreflightAgent().fingerprint(page, auto)

    page.html_values[body_selector] = f"<p>{body}</p><p><img alt='配图'></p>"
    with pytest.raises(RuntimeError, match="正文插图位置或来源不可核验"):
        await PreflightAgent().fingerprint(page, auto)

    page.html_values[body_selector] = (
        f"<p>{body}</p><p><img alt='配图' src='https://cdn.example.test/a.png'></p>"
    )
    digest, _ = await PreflightAgent().fingerprint(page, auto)
    assert len(digest) == 64

    manual = PublishSession("manual-media", request, human_control_mode="manual_final")
    digest, submitted_title = await PreflightAgent().fingerprint(page, manual)
    assert len(digest) == 64 and submitted_title == title
    assert digest == manual.editor_snapshot_digest


@pytest.mark.asyncio
@pytest.mark.parametrize("actual_body", ("正" * 99, "正" * 99 + "改"))
async def test_auto_checkpoint_rejects_one_percent_truncation_and_same_length_rewrite(
    monkeypatch, actual_body: str,
) -> None:
    title = "严格正文核验"
    title_selector = _EDITOR_RULES["sohu"]["title"][0]
    body_selector = _EDITOR_RULES["sohu"]["body"][0]
    page = FakePage(
        {title_selector: (title, "input"), body_selector: (actual_body, "div")},
        html_values={body_selector: f"<p>{actual_body}</p>"},
    )
    request = PublishRequest(
        platform_code="sohu",
        account=Account(id=7, platform_code="sohu"),
        article=Article(id=9, title=title, content="正" * 100),
    )

    async def final_ready(_page, _code):
        return None

    monkeypatch.setattr(desktop_agents, "_validate_final_submit_ready", final_ready)
    with pytest.raises(RuntimeError, match="页面正文与派发文章不一致"):
        await PreflightAgent().fingerprint(
            page, PublishSession("strict-text", request, human_control_mode="parallel")
        )


@pytest.mark.asyncio
async def test_auto_checkpoint_rejects_rewritten_link_target(monkeypatch) -> None:
    title = "链接目标核验"
    title_selector = _EDITOR_RULES["sohu"]["title"][0]
    body_selector = _EDITOR_RULES["sohu"]["body"][0]
    page = FakePage(
        {title_selector: (title, "input"), body_selector: ("阅读点此", "div")},
        html_values={body_selector: '<p>阅读<a href="https://other.test/path">点此</a></p>'},
    )
    request = PublishRequest(
        platform_code="sohu",
        account=Account(id=7, platform_code="sohu"),
        article=Article(id=9, title=title, content="阅读[点此](https://example.test/path)"),
    )

    async def final_ready(_page, _code):
        return None

    monkeypatch.setattr(desktop_agents, "_validate_final_submit_ready", final_ready)
    with pytest.raises(RuntimeError, match="页面正文链接与派发文章不一致"):
        await PreflightAgent().fingerprint(
            page, PublishSession("strict-link", request, human_control_mode="parallel")
        )


@pytest.mark.parametrize("bundle_domain", ("https://mp.csdn.net/", ".csdn.net"))
def test_csdn_editor_origin_accepts_captured_home_url_or_cookie_domain(
    bundle_domain: str,
) -> None:
    account = Account(
        id=7,
        platform_code="csdn",
        cookies=CookieBundle(
            domain=bundle_domain,
            primaryOrigin="https://mp.csdn.net",
            cookies=[Cookie(name="UserToken", value="local-test", domain=".csdn.net")],
        ),
    )
    request = PublishRequest(
        platform_code="csdn",
        account=account,
        article=Article(id=9, title="测试文章", content="本地测试正文"),
    )
    gate = BrowserActionGate(PublishSession("csdn-origin", request), GatePage(), account)

    assert gate._is_allowed_platform_origin("https://mp.csdn.net/mp_blog/creation/editor")
    assert not gate._is_allowed_platform_origin("https://passport.csdn.net/login")
    assert not gate._is_allowed_platform_origin(
        "https://mp.csdn.net.evil.example/mp_blog/creation/editor"
    )


def test_csdn_editor_origin_rejects_malformed_bundle_domain() -> None:
    account = Account(
        id=7,
        platform_code="csdn",
        cookies=CookieBundle(
            domain="https://mp.csdn.net@evil.example/",
            primaryOrigin="https://mp.csdn.net",
            cookies=[Cookie(name="UserToken", value="local-test", domain=".csdn.net")],
        ),
    )
    request = PublishRequest(
        platform_code="csdn",
        account=account,
        article=Article(id=9, title="测试文章", content="本地测试正文"),
    )
    gate = BrowserActionGate(PublishSession("csdn-invalid-domain", request), GatePage(), account)

    assert not gate._is_allowed_platform_origin(
        "https://mp.csdn.net/mp_blog/creation/editor"
    )


@pytest.mark.asyncio
async def test_human_guard_is_context_wide_and_new_pages_are_observed() -> None:
    request = publish_request()
    page = GatePage()
    session = PublishSession("context-wide-guard", request)
    gate = BrowserActionGate(session, page, request.account)

    await gate.install()

    context = page.context
    assert "__geoHumanActivity" in context.bindings
    assert any("window.__geoHumanGuardInstalled" in script for script in context.init_scripts)
    assert any("预览并发布" in script for script in context.init_scripts)
    assert any("window.addEventListener" in script for script in context.init_scripts)
    assert any("'pointerup'" in script and "'keypress'" in script for script in context.init_scripts)
    assert any(
        "hasAttribute('data-geo-agent-final-phase')" in script
        for script in context.init_scripts
    )
    human_script = next(
        script
        for script in context.init_scripts
        if "window.__geoHumanGuardInstalled" in script
    )
    assert (
        "if (!stateRoot()?.hasAttribute('data-geo-agent-final-phase')) {\n"
        "    writeState('data-geo-agent-final-phase', '0');\n"
        "  }"
    ) in human_script
    assert "page" in context.listeners

    popup = GatePage()
    context.pages.append(popup)
    for callback in context.listeners["page"]:
        callback(popup)  # type: ignore[operator]
    assert "framenavigated" in popup.listeners
    assert "close" in popup.listeners

    # A trusted event delivered by the context binding from any document must
    # revoke writes for the primary publishing page as well.
    binding = context.bindings["__geoHumanActivity"]
    await binding(  # type: ignore[operator]
        {"page": popup},
        {"type": "keydown", "generation": 1},
    )
    assert session.control_mode == "human_active"
    assert gate.last_human_at > 0
    with pytest.raises(RuntimeError, match="额外浏览器标签页"):
        await gate.validate_page()

    await gate.close()


async def _baijia_bootstrap_gate():
    class CDPSession:
        def __init__(self) -> None:
            self.listeners: dict[str, object] = {}
            self.detached = False

        async def send(self, method: str, _params=None):
            if method == "Page.getFrameTree":
                return {"frameTree": {"frame": {"id": "main-frame"}}}
            return {}

        def on(self, name: str, callback: object) -> None:
            self.listeners[name] = callback

        async def detach(self) -> None:
            self.detached = True

    class CDPContext(FakeContext):
        def __init__(self) -> None:
            super().__init__([])
            self.cdp = CDPSession()

        async def new_cdp_session(self, _page):
            return self.cdp

    account = Account(id=287, platform_code="baijiahao")
    request = PublishRequest(
        platform_code="baijiahao", account=account,
        article=Article(id=5567, title="测试", content="正文"),
    )
    page = GatePage()
    page.url = "https://baijiahao.baidu.com/builder/rc/edit?type=news"
    page.main_frame = type("Frame", (), {"url": page.url})()
    page.context = CDPContext()
    page.context.pages.append(page)
    session = PublishSession("baijia-bootstrap-nav", request)
    gate = BrowserActionGate(session, page, account)
    await gate.install()
    gate.begin_bootstrap_navigation()
    gate.last_agent_write_at = time.monotonic() - 5
    return gate, page, page.context.cdp, session


@pytest.mark.asyncio
async def test_baijia_denied_navigation_interrupts_load_wait_and_trace_is_classified() -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    session.request.opts.dry_run = True
    load_started = asyncio.Event()
    load_cancelled = asyncio.Event()

    async def blocked_load(_state: str, **_kwargs) -> None:
        load_started.set()
        try:
            await asyncio.Future()
        except asyncio.CancelledError:
            load_cancelled.set()
            raise

    page.wait_for_load_state = blocked_load
    waiter = asyncio.create_task(gate.desktop_baijia_wait_for_load_or_rejection())
    await asyncio.wait_for(load_started.wait(), 1)
    cdp.listeners["Page.frameRequestedNavigation"]({
        "frameId": "main-frame", "reason": "scriptInitiated",
        "disposition": "currentTab", "url": page.url,
        "cookie": "must-never-log",
    })
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "loaderId": "private-loader",
        "navigationType": "reload", "url": page.url,
    })
    cdp.listeners["Network.requestWillBeSent"]({
        "frameId": "main-frame", "type": "Document", "requestId": "private-request",
        "loaderId": "private-loader", "request": {"url": page.url},
        "initiator": {"type": "script"}, "redirectResponse": {"status": 302},
    })
    cdp.listeners["Network.responseReceived"]({
        "frameId": "main-frame", "type": "Document", "response": {"status": 200},
    })
    cdp.listeners["Network.loadingFailed"]({
        "requestId": "private-request", "canceled": True, "errorText": "secret",
    })
    gate._finish_baijia_bootstrap_navigation(page.url, gate._baijia_bootstrap_revision + 1)
    with pytest.raises(DesktopPublishFailure) as failure:
        await asyncio.wait_for(waiter, 1)
    assert failure.value.code == "desktop_baseline_not_ready"
    assert load_cancelled.is_set()
    gate.emit_baijia_navigation_trace()
    trace = [event.payload for event in session.events if event.event_type == "bootstrap_navigation_trace"]
    assert len(trace) == 1
    assert [item["kind"] for item in trace[0]["events"]] == [
        "requested", "started", "document_request", "document_redirect",
        "document_response", "document_failed",
    ]
    assert "secret" not in json.dumps(trace)
    assert "private" not in json.dumps(trace)
    await gate.close()


@pytest.mark.asyncio
async def test_baijia_trace_bounds_unknown_cdp_values() -> None:
    gate, _page, cdp, session = await _baijia_bootstrap_gate()
    session.request.opts.dry_run = True
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "navigationType": "sameDocument",
        "url": "https://secret.invalid/same-document",
    })
    cdp.listeners["Page.navigatedWithinDocument"]({
        "frameId": "main-frame", "url": "https://secret.invalid/history",
    })
    for _ in range(40):
        cdp.listeners["Page.frameRequestedNavigation"]({
            "frameId": "main-frame", "reason": "https://secret.invalid/token",
            "disposition": "currentTab", "url": "https://secret.invalid/path",
        })
    gate.emit_baijia_navigation_trace()
    payload = [event.payload for event in session.events if event.event_type == "bootstrap_navigation_trace"][0]
    assert len(payload["events"]) == desktop_agents._BAIJIA_TRACE_MAX_EVENTS
    assert payload["truncated"] is True
    assert payload["events"][:2] == [
        {"kind": "started", "detail": "sameDocument"},
        {"kind": "within_document", "detail": "same_document"},
    ]
    assert {item["detail"] for item in payload["events"][2:]} == {"other"}
    assert "secret" not in json.dumps(payload)
    await gate.close()


@pytest.mark.parametrize(("url", "expected"), (
    ("https://baijiahao.baidu.com/builder/static/editor.js?secret=1", "baidu_first_party"),
    ("https://now.bdstatic.com/static/editor.js", "baidu_static"),
    ("chrome-extension://private-id/main.js", "browser_extension"),
    ("https://other.invalid/reload.js", "other_http"),
    ("data:text/javascript,secret", "other_scheme"),
    ("", "inline_or_unknown"),
))
def test_baijia_reload_script_source_is_fixed_category(url: str, expected: str) -> None:
    assert desktop_agents._baijia_script_source({
        "stack": {"callFrames": [{"url": url, "functionName": "private"}]},
    }) == expected


@pytest.mark.asyncio
async def test_baijia_trace_records_bounded_api_auth_errors_without_url() -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    session.request.opts.dry_run = True
    for status in (200, 401, 403, 429, 500, 401):
        cdp.listeners["Network.responseReceived"]({
            "frameId": "main-frame", "type": "Fetch",
            "response": {"status": status, "url": "https://private.invalid/?token=secret"},
        })
    gate._baijia_bootstrap_redirects = 1
    cdp.listeners["Network.requestWillBeSent"]({
        "frameId": "main-frame", "type": "Document",
        "requestId": "private-request", "loaderId": "private-loader",
        "request": {"url": page.url},
        "initiator": {"type": "script", "stack": {"callFrames": [
            {"url": "https://baijiahao.baidu.com/private.js?secret=1"},
        ]}},
    })
    gate.emit_baijia_navigation_trace()
    trace = next(e.payload for e in session.events if e.event_type == "bootstrap_navigation_trace")
    assert [e["detail"] for e in trace["events"] if e["kind"] == "api_error"] == [
        "401", "403", "429", "5xx",
    ]
    assert [e["detail"] for e in trace["events"] if e["kind"] == "reload_script_source"] == [
        "baidu_first_party",
    ]
    assert "private" not in repr(trace) and "secret" not in repr(trace)
    await gate.close()


def _emit_baijia_agent_document(cdp, page, *, loader: str = "agent-loader") -> None:
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "loaderId": loader,
        "navigationType": "differentDocument", "url": page.url,
    })
    cdp.listeners["Network.requestWillBeSent"]({
        "frameId": "main-frame", "type": "Document", "requestId": "request-1",
        "loaderId": loader, "request": {"url": page.url},
        "initiator": {"type": "other"},
    })
    cdp.listeners["Page.frameNavigated"]({
        "frame": {"id": "main-frame", "loaderId": loader, "url": page.url},
    })
    page.listeners["framenavigated"][0](page.main_frame)


@pytest.mark.asyncio
@pytest.mark.parametrize(("events_before_response", "subframe_request"), (
    (True, False), (False, False), (True, True),
))
async def test_baijia_agent_navigation_needs_exact_cdp_loader_and_playwright_commit(
    monkeypatch, events_before_response: bool, subframe_request: bool,
) -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()

    async def skip_baseline(*_args, **_kwargs):
        return False

    monkeypatch.setattr(gate, "_capture_stable_baseline", skip_baseline)

    async def send(method: str, params=None):
        if method == "Page.getFrameTree":
            return {"frameTree": {"frame": {
                "id": "main-frame", "loaderId": "agent-loader", "url": page.url,
            }}}
        assert method == "Page.navigate"
        assert params == {"url": desktop_agents._BAIJIA_FIXED_EDITOR_URL}
        if subframe_request:
            cdp.listeners["Page.frameRequestedNavigation"]({
                "frameId": "sub-frame", "reason": "scriptInitiated",
                "disposition": "currentTab", "url": page.url,
            })
        if events_before_response:
            _emit_baijia_agent_document(cdp, page)
        else:
            asyncio.get_running_loop().call_soon(_emit_baijia_agent_document, cdp, page)
        return {"frameId": "main-frame", "loaderId": "agent-loader"}

    cdp.send = send
    await gate.desktop_baijia_navigate_editor(page.url)
    diagnostic = next(
        event.payload for event in session.events
        if event.event_type == "bootstrap_agent_navigation_diagnostic"
    )
    assert diagnostic["allowed"] is True
    assert diagnostic["failureGate"] == "none"
    assert gate._baijia_bootstrap_redirects == 1
    assert not gate.agent_writing
    assert not session.checkpoint_requested
    assert page.url not in repr(diagnostic)
    await gate.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("cdp_event_first", (False, True))
async def test_baijia_same_document_editor_route_does_not_look_like_reload(
    monkeypatch, cdp_event_first: bool,
) -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()

    async def no_capture(*_args):
        return None

    monkeypatch.setattr(gate, "_capture_navigation_baseline", no_capture)

    async def send(method: str, _params=None):
        if method == "Page.getFrameTree":
            return {"frameTree": {"frame": {
                "id": "main-frame", "loaderId": "agent-loader", "url": page.url,
            }}}
        assert method == "Page.navigate"
        _emit_baijia_agent_document(cdp, page)
        return {"frameId": "main-frame", "loaderId": "agent-loader"}

    cdp.send = send
    await gate.desktop_baijia_navigate_editor(page.url)
    within_event = {"frameId": "main-frame", "url": page.url}
    if cdp_event_first:
        cdp.listeners["Page.navigatedWithinDocument"](within_event)
    page.listeners["framenavigated"][0](page.main_frame)
    if not cdp_event_first:
        cdp.listeners["Page.navigatedWithinDocument"](within_event)
    await gate.wait_for_baijia_navigation_resolution()

    assert gate._baijia_bootstrap_redirects == 2
    assert gate._baijia_first_rejected_gate == "none"
    assert session.control_mode != "human_active"
    assert not session.checkpoint_requested
    await gate.close()


@pytest.mark.asyncio
async def test_baijia_same_document_route_requires_original_loader(monkeypatch) -> None:
    monkeypatch.setattr(desktop_agents, "_BAIJIA_BOOTSTRAP_EVIDENCE_WAIT_S", 0.02)
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    frame_loader = "agent-loader"

    async def send(method: str, _params=None):
        if method == "Page.getFrameTree":
            return {"frameTree": {"frame": {
                "id": "main-frame", "loaderId": frame_loader, "url": page.url,
            }}}
        assert method == "Page.navigate"
        _emit_baijia_agent_document(cdp, page)
        return {"frameId": "main-frame", "loaderId": "agent-loader"}

    cdp.send = send
    await gate.desktop_baijia_navigate_editor(page.url)
    frame_loader = "new-document-loader"
    page.listeners["framenavigated"][0](page.main_frame)
    cdp.listeners["Page.navigatedWithinDocument"]({
        "frameId": "main-frame", "url": page.url,
    })
    await gate.wait_for_baijia_navigation_resolution()

    assert gate._baijia_bootstrap_redirects == 1
    assert gate._baijia_first_rejected_gate == "requestPresent"
    assert session.control_mode == "human_active"
    await gate.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("case", (
    "missing_loader", "wrong_loader", "browser_refresh", "human_input", "missing_commit",
    "overlapping_commit", "browser_refresh_takeover", "address_bar_navigation",
    "wrong_frame", "empty_start_then_valid", "empty_document_then_valid",
    "empty_commit_then_valid", "malformed_document_then_valid",
))
async def test_baijia_agent_navigation_fails_closed_on_incomplete_or_human_evidence(
    monkeypatch, case: str,
) -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    monkeypatch.setattr(desktop_agents, "_BAIJIA_AGENT_NAVIGATION_WAIT_S", 0.05)

    async def skip_baseline(*_args, **_kwargs):
        return False

    monkeypatch.setattr(gate, "_capture_stable_baseline", skip_baseline)

    async def send(method: str, params=None):
        if method == "Page.getFrameTree":
            return {"frameTree": {"frame": {
                "id": "main-frame",
                "loaderId": "browser-loader" if case == "browser_refresh_takeover" else "agent-loader",
                "url": page.url,
            }}}
        assert method == "Page.navigate"
        assert params == {"url": page.url}
        if case == "human_input":
            gate.note_human_activity({"type": "pointerdown", "page": "primary"})
        if case == "empty_start_then_valid":
            cdp.listeners["Page.frameStartedNavigating"]({
                "frameId": "main-frame", "loaderId": "",
                "navigationType": "differentDocument", "url": page.url,
            })
        if case == "empty_document_then_valid":
            cdp.listeners["Network.requestWillBeSent"]({
                "frameId": "main-frame", "type": "Document", "requestId": "request-0",
                "loaderId": "", "request": {"url": page.url},
            })
        if case == "empty_commit_then_valid":
            cdp.listeners["Page.frameNavigated"]({
                "frame": {"id": "main-frame", "loaderId": "", "url": page.url},
            })
        if case == "malformed_document_then_valid":
            cdp.listeners["Network.requestWillBeSent"]({
                "frameId": "main-frame", "type": "Document", "loaderId": "",
            })
        if case in {"browser_refresh", "address_bar_navigation"}:
            cdp.listeners["Page.frameStartedNavigating"]({
                "frameId": "main-frame", "loaderId": "browser-loader",
                "navigationType": "reload" if case == "browser_refresh" else "differentDocument",
                "url": page.url,
            })
        elif case != "missing_commit":
            _emit_baijia_agent_document(
                cdp, page, loader="wrong-loader" if case == "wrong_loader" else "agent-loader",
            )
        if case == "overlapping_commit":
            page.listeners["framenavigated"][0](page.main_frame)
        return {
            "frameId": "other-frame" if case == "wrong_frame" else "main-frame",
            "loaderId": "" if case == "missing_loader" else "agent-loader",
        }

    cdp.send = send
    with pytest.raises(DesktopPublishFailure, match="导航凭证不完整"):
        await gate.desktop_baijia_navigate_editor(page.url)
    diagnostic = next(
        event.payload for event in session.events
        if event.event_type == "bootstrap_agent_navigation_diagnostic"
    )
    assert diagnostic["allowed"] is False
    assert diagnostic["failureGate"] != "none"
    if case.startswith("empty_") or case == "malformed_document_then_valid":
        assert diagnostic["conflictClear"] is False
    assert not session.checkpoint_requested
    assert page.url not in repr(diagnostic)
    await gate.close()


@pytest.mark.asyncio
async def test_baijia_agent_navigation_has_three_attempt_bootstrap_ceiling(monkeypatch) -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()

    async def skip_baseline(*_args, **_kwargs):
        return False

    monkeypatch.setattr(gate, "_capture_stable_baseline", skip_baseline)

    async def send(method: str, params=None):
        if method == "Page.getFrameTree":
            return {"frameTree": {"frame": {
                "id": "main-frame", "loaderId": "agent-loader", "url": page.url,
            }}}
        assert method == "Page.navigate"
        _emit_baijia_agent_document(cdp, page)
        return {"frameId": "main-frame", "loaderId": "agent-loader"}

    cdp.send = send
    for _ in range(3):
        await gate.desktop_baijia_navigate_editor(page.url)
    assert gate._baijia_bootstrap_redirects == 3
    with pytest.raises(DesktopPublishFailure, match="导航凭证不可用"):
        await gate.desktop_baijia_navigate_editor(page.url)
    assert sum(
        event.event_type == "bootstrap_agent_navigation_diagnostic"
        for event in session.events
    ) == 3
    assert not session.checkpoint_requested
    await gate.close()


@pytest.mark.asyncio
async def test_baijia_navigation_after_agent_permit_is_consumed_is_human() -> None:
    gate, page, _cdp, session = await _baijia_bootstrap_gate()
    gate.agent_writing = True
    gate._current_action_name = "goto"
    gate._baijia_agent_navigation = None
    page.listeners["framenavigated"][0](page.main_frame)
    assert session.control_mode == "human_active"
    assert gate._baijia_first_human_event_type == "navigation"
    await gate.close()


async def _eastmoney_post_submit_gate():
    _register_supported_publishers()
    class CDPSession:
        def __init__(self) -> None:
            self.listeners: dict[str, object] = {}
            self.detached = False

        async def send(self, method: str):
            if method == "Page.getFrameTree":
                return {"frameTree": {"frame": {"id": "main-frame"}}}
            return {}

        def on(self, name: str, callback: object) -> None:
            self.listeners[name] = callback

        async def detach(self) -> None:
            self.detached = True

    class CDPContext(FakeContext):
        def __init__(self) -> None:
            super().__init__([])
            self.cdp = CDPSession()

        async def new_cdp_session(self, _page):
            return self.cdp

    account = Account(id=298, platform_code="eastmoney")
    request = PublishRequest(
        platform_code="eastmoney", account=account,
        article=Article(id=3931, title="测试", content="正文"),
    )
    page = GatePage()
    page.url = "https://mp.eastmoney.com/collect/pc_article/index.html#/"
    page.main_frame = type("Frame", (), {"url": page.url})()
    page.context = CDPContext()
    page.context.pages.append(page)
    session = PublishSession("eastmoney-post-submit-nav", request, human_control_mode="manual_final")
    gate = BrowserActionGate(session, page, account)
    await gate.install()
    session.checkpoint_confirmed = True
    session.final_submit_dispatched = True
    session.control_mode = "final_submitting"
    gate.final_phase_started = True
    gate.last_agent_write_at = time.monotonic() - 5
    return gate, page, page.context.cdp, session


@pytest.mark.asyncio
async def test_eastmoney_delayed_renderer_navigation_keeps_post_submit_observation() -> None:
    gate, page, cdp, session = await _eastmoney_post_submit_gate()
    target = "https://mp.eastmoney.com/collect/pc_writer/index.html#/content/articlelist"
    cdp.listeners["Page.frameRequestedNavigation"]({
        "frameId": "main-frame", "reason": "scriptInitiated",
        "disposition": "currentTab", "url": target,
    })
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "navigationType": "differentDocument", "url": target,
    })
    page.main_frame.url = target
    page.listeners["framenavigated"][0](page.main_frame)

    assert gate.last_human_at == 0
    assert session.control_mode == "final_submitting"
    assert not any(event.event_type == "human_activity" for event in session.events)
    await gate.close()
    assert cdp.detached


@pytest.mark.asyncio
async def test_eastmoney_renderer_permit_is_consumed_during_guarded_click() -> None:
    gate, page, cdp, session = await _eastmoney_post_submit_gate()
    target = "https://mp.eastmoney.com/collect/pc_writer/index.html#/content/articlelist"
    gate.agent_writing = True
    cdp.listeners["Page.frameRequestedNavigation"]({
        "frameId": "main-frame", "reason": "scriptInitiated",
        "disposition": "currentTab", "url": target,
    })
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "navigationType": "differentDocument", "url": target,
    })
    page.main_frame.url = target
    page.listeners["framenavigated"][0](page.main_frame)
    assert gate._eastmoney_post_submit_navigation is None
    assert session.control_mode == "final_submitting"

    gate.agent_writing = False
    page.listeners["framenavigated"][0](page.main_frame)
    assert session.control_mode == "human_active"
    await gate.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("interruption", ("browser_navigation", "human_input", "extra_tab"))
async def test_eastmoney_unbound_post_submit_navigation_still_pauses(interruption: str) -> None:
    gate, page, cdp, session = await _eastmoney_post_submit_gate()
    target = "https://mp.eastmoney.com/collect/pc_writer/index.html#/content/articlelist"
    if interruption != "browser_navigation":
        cdp.listeners["Page.frameRequestedNavigation"]({
            "frameId": "main-frame", "reason": "scriptInitiated",
            "disposition": "currentTab", "url": target,
        })
        cdp.listeners["Page.frameStartedNavigating"]({
            "frameId": "main-frame", "navigationType": "differentDocument", "url": target,
        })
    if interruption == "human_input":
        gate.note_human_activity({"type": "keydown"})
    elif interruption == "extra_tab":
        page.context.listeners["page"][0](GatePage())
    page.main_frame.url = target
    gate.last_agent_write_at = time.monotonic()  # no generic grace after final click
    page.listeners["framenavigated"][0](page.main_frame)

    assert session.control_mode == "human_active"
    assert gate.last_human_at > 0
    await gate.close()


@pytest.mark.parametrize(
    "platform,receipt",
    (
        ("csdn", "publish_api_accepted"),
        ("baijiahao", "scoped_success_ui"),
        ("toutiao", "publish_api_accepted"),
        ("eastmoney", "publish_api_accepted"),
    ),
)
def test_idless_acceptance_receipt_requires_checkpoint_and_dispatch(
    platform: str, receipt: str,
) -> None:
    request = PublishRequest(
        platform_code=platform,
        account=Account(id=298, platform_code=platform),
        article=Article(id=3931, title="测试", content="正文"),
    )
    session = PublishSession("idless-receipt", request)
    result = PublishResult(submission_receipt=receipt)
    verifier = ResultVerifierAgent()
    with pytest.raises(RuntimeError, match="检查点"):
        verifier.verify(session, result)
    session.checkpoint_confirmed = True
    with pytest.raises(RuntimeError, match="稳定文章 ID"):
        verifier.verify(session, result)
    session.final_submit_dispatched = True
    verifier.verify(session, result)
    assert result.platform_post_id == "" and result.url == ""
    for weak_receipt in (None, "post_submit_content_list", "post_submit_navigation"):
        with pytest.raises(RuntimeError, match="稳定文章 ID"):
            verifier.verify(session, PublishResult(submission_receipt=weak_receipt))
    wrong_receipt = (
        "scoped_success_ui" if receipt == "publish_api_accepted"
        else "publish_api_accepted"
    )
    with pytest.raises(RuntimeError, match="稳定文章 ID"):
        verifier.verify(session, PublishResult(submission_receipt=wrong_receipt))
    with pytest.raises(RuntimeError, match="稳定文章 ID"):
        verifier.verify(session, PublishResult(
            submission_receipt=receipt, error_code="unknown",
        ))


@pytest.mark.parametrize("platform", ("zhihu", "sohu", "jianshu", "netease"))
def test_idless_acceptance_receipt_is_not_generic_success(platform: str) -> None:
    session = PublishSession(
        "unlisted-receipt",
        PublishRequest(
            platform_code=platform,
            account=Account(id=298, platform_code=platform),
            article=Article(id=3931, title="测试", content="正文"),
        ),
    )
    session.checkpoint_confirmed = True
    session.final_submit_dispatched = True
    verifier = ResultVerifierAgent()
    for receipt in (None, "publish_api_accepted", "scoped_success_ui"):
        with pytest.raises(RuntimeError, match="稳定文章 ID"):
            verifier.verify(session, PublishResult(submission_receipt=receipt))


@pytest.mark.asyncio
async def test_baijia_bootstrap_accepts_only_proven_script_redirect() -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    cdp.listeners["Page.frameRequestedNavigation"]({
        "frameId": "main-frame", "reason": "scriptInitiated",
        "disposition": "currentTab", "url": page.url,
    })
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "navigationType": "differentDocument",
        "url": page.url,
    })
    page.listeners["framenavigated"][0](page.main_frame)
    await gate.wait_for_baijia_navigation_resolution()

    assert gate._baijia_bootstrap_redirects == 1
    assert gate.last_human_at == 0
    assert session.control_mode != "human_active"
    await gate.close()
    assert cdp.detached


@pytest.mark.asyncio
@pytest.mark.parametrize("initiator,allowed", (("script", True), ("other", False)))
async def test_baijia_bootstrap_script_reload_needs_matching_document_provenance(
    initiator: str, allowed: bool,
) -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    cdp.listeners["Page.frameRequestedNavigation"]({
        "frameId": "main-frame", "reason": "reload",
        "disposition": "currentTab", "url": page.url,
    })
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "navigationType": "reload",
        "loaderId": "script-loader", "url": page.url,
    })
    cdp.listeners["Network.requestWillBeSent"]({
        "frameId": "main-frame", "type": "Document",
        "requestId": "script-loader", "loaderId": "script-loader",
        "request": {"url": page.url}, "initiator": {"type": initiator},
    })
    page.listeners["framenavigated"][0](page.main_frame)
    await gate.wait_for_baijia_navigation_resolution()

    assert gate._baijia_bootstrap_redirects == int(allowed)
    assert (session.control_mode != "human_active") == allowed
    diagnostic = next(
        event.payload for event in session.events
        if event.event_type == "bootstrap_navigation_diagnostic"
    )
    assert diagnostic["requestReason"] == "reload"
    assert diagnostic["navigationType"] == "reload"
    assert diagnostic["networkInitiator"] == initiator
    assert diagnostic["allowed"] is allowed
    assert page.url not in repr(diagnostic)
    await gate.close()


@pytest.mark.asyncio
async def test_baijia_bootstrap_waits_for_late_cdp_evidence_before_write(monkeypatch) -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    cdp.listeners["Page.frameRequestedNavigation"]({
        "frameId": "main-frame", "reason": "reload",
        "disposition": "currentTab", "url": page.url,
    })
    page.listeners["framenavigated"][0](page.main_frame)
    writer = asyncio.create_task(gate.before_write("fill"))
    await asyncio.sleep(0.02)
    assert not writer.done()
    assert gate._write_lock.locked()
    assert not gate.agent_writing
    assert session.control_mode != "human_active"

    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "navigationType": "reload",
        "loaderId": "late-loader", "url": page.url,
    })
    cdp.listeners["Network.requestWillBeSent"]({
        "frameId": "main-frame", "type": "Document",
        "requestId": "late-request", "loaderId": "late-loader",
        "request": {"url": page.url}, "initiator": {"type": "script"},
    })
    await writer
    assert gate.agent_writing
    assert gate._baijia_bootstrap_redirects == 1
    assert gate._baijia_first_human_event_type == "none"
    async def no_capture(*_args):
        return None
    monkeypatch.setattr(gate, "_capture_stable_baseline", no_capture)
    await gate.after_write()
    await gate.close()


@pytest.mark.asyncio
async def test_baijia_bootstrap_dom_event_wins_over_late_cdp_evidence() -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    cdp.listeners["Page.frameRequestedNavigation"]({
        "frameId": "main-frame", "reason": "reload",
        "disposition": "currentTab", "url": page.url,
    })
    page.listeners["framenavigated"][0](page.main_frame)
    await asyncio.sleep(0)
    gate.note_human_activity({"type": "pointerdown", "page": "primary"})
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "navigationType": "reload",
        "loaderId": "late-loader", "url": page.url,
    })
    cdp.listeners["Network.requestWillBeSent"]({
        "frameId": "main-frame", "type": "Document",
        "requestId": "late-request", "loaderId": "late-loader",
        "request": {"url": page.url}, "initiator": {"type": "script"},
    })
    await gate.wait_for_baijia_navigation_resolution()
    assert gate._baijia_bootstrap_redirects == 0
    assert session.control_mode == "human_active"
    assert gate._baijia_first_human_event_type == "pointerdown"
    assert gate._baijia_first_rejected_gate == "humanClear"
    first = [e for e in session.events if e.event_type == "bootstrap_first_human_activity"]
    assert len(first) == 1
    assert first[0].payload["eventType"] == "pointerdown"
    assert page.url not in repr(first[0].payload)
    await gate.close()


@pytest.mark.asyncio
async def test_baijia_bootstrap_missing_evidence_records_first_rejection(monkeypatch) -> None:
    monkeypatch.setattr(desktop_agents, "_BAIJIA_BOOTSTRAP_EVIDENCE_WAIT_S", 0.03)
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    # A callback just after an Agent goto still needs explicit provenance;
    # the old 1.5-second write tail must not cover a browser refresh.
    gate.last_agent_write_at = time.monotonic()
    page.listeners["framenavigated"][0](page.main_frame)
    await gate.wait_for_baijia_navigation_resolution()
    assert session.control_mode == "human_active"
    assert gate._baijia_first_rejected_gate == "requestPresent"
    assert gate._baijia_first_human_event_type == "navigation"
    first_rejections = [e for e in session.events
                        if e.event_type == "bootstrap_first_rejected_navigation"]
    assert len(first_rejections) == 1
    assert first_rejections[0].payload["requestPresent"] is False
    assert first_rejections[0].payload["firstRejectedGate"] == "requestPresent"
    assert first_rejections[0].payload["navigationOrdinal"] == "first"
    assert first_rejections[0].payload["agentNavigationOutcome"] == "not_started"
    assert first_rejections[0].payload["rendererRequestGate"] == "none"
    assert first_rejections[0].payload["unboundStartSeen"] is False
    assert first_rejections[0].payload["unboundDocumentSeen"] is False
    assert first_rejections[0].payload["unboundCommitSeen"] is False
    assert page.url not in repr(first_rejections[0].payload)

    # Later complete evidence cannot erase the first denial or human marker.
    cdp.listeners["Page.frameRequestedNavigation"]({
        "frameId": "main-frame", "reason": "reload",
        "disposition": "currentTab", "url": page.url,
    })
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "navigationType": "reload",
        "loaderId": "later-loader", "url": page.url,
    })
    cdp.listeners["Network.requestWillBeSent"]({
        "frameId": "main-frame", "type": "Document",
        "requestId": "later-request", "loaderId": "later-loader",
        "request": {"url": page.url}, "initiator": {"type": "script"},
    })
    page.listeners["framenavigated"][0](page.main_frame)
    await gate.wait_for_baijia_navigation_resolution()
    assert gate._baijia_bootstrap_redirects == 0
    assert len([e for e in session.events
                if e.event_type == "bootstrap_first_rejected_navigation"]) == 1
    assert gate._baijia_first_rejected_gate == "requestPresent"
    assert len([e for e in session.events
                if e.event_type == "bootstrap_first_human_activity"]) == 1
    last_diagnostic = [e.payload for e in session.events
                       if e.event_type == "bootstrap_navigation_diagnostic"][-1]
    assert last_diagnostic["firstRejectedGate"] == "requestPresent"
    assert last_diagnostic["firstHumanEventType"] == "navigation"
    await gate.close()


@pytest.mark.asyncio
async def test_baijia_preflight_stops_after_first_unproven_navigation(monkeypatch) -> None:
    monkeypatch.setattr(desktop_agents, "_BAIJIA_BOOTSTRAP_EVIDENCE_WAIT_S", 0.01)
    gate, page, _cdp, session = await _baijia_bootstrap_gate()
    page.listeners["framenavigated"][0](page.main_frame)
    with pytest.raises(DesktopPublishFailure) as failure:
        await PreflightAgent().establish_baseline(gate, timeout_s=1.0)
    assert failure.value.stage == "navigation_bootstrap"
    assert gate._baijia_first_rejected_gate == "requestPresent"
    assert session.checkpoint_requested is False
    assert session.checkpoint_confirmed is False
    await gate.close()


@pytest.mark.asyncio
@pytest.mark.parametrize(("request_reason", "expected_gate"), (
    (None, "none"), ("anchorClick", "reason"),
))
async def test_baijia_first_rejection_distinguishes_late_unpermitted_refresh(
    monkeypatch, request_reason, expected_gate,
) -> None:
    monkeypatch.setattr(desktop_agents, "_BAIJIA_BOOTSTRAP_EVIDENCE_WAIT_S", 0.03)
    gate, page, cdp, session = await _baijia_bootstrap_gate()

    async def skip_baseline(*_args, **_kwargs):
        return False

    monkeypatch.setattr(gate, "_capture_stable_baseline", skip_baseline)

    async def send(method: str, params=None):
        if method == "Page.getFrameTree":
            return {"frameTree": {"frame": {
                "id": "main-frame", "loaderId": "agent-loader", "url": page.url,
            }}}
        assert method == "Page.navigate"
        assert params == {"url": page.url}
        _emit_baijia_agent_document(cdp, page)
        return {"frameId": "main-frame", "loaderId": "agent-loader"}

    cdp.send = send
    await gate.desktop_baijia_navigate_editor(page.url)
    assert gate._baijia_agent_navigation_outcome == "allowed"

    # A second document has complete CDP lifecycle evidence but no renderer
    # request. This could be browser chrome refresh; it must remain paused.
    if request_reason is not None:
        cdp.listeners["Page.frameRequestedNavigation"]({
            "frameId": "main-frame", "reason": request_reason,
            "disposition": "currentTab", "url": page.url,
        })
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "loaderId": "later-loader",
        "navigationType": "reload", "url": page.url,
    })
    cdp.listeners["Network.requestWillBeSent"]({
        "frameId": "main-frame", "type": "Document", "requestId": "later-request",
        "loaderId": "later-loader", "request": {"url": page.url},
        "initiator": {"type": "script"},
    })
    cdp.listeners["Page.frameNavigated"]({
        "frame": {"id": "main-frame", "loaderId": "later-loader", "url": page.url},
    })
    page.listeners["framenavigated"][0](page.main_frame)
    await gate.wait_for_baijia_navigation_resolution()

    assert session.control_mode == "human_active"
    first = next(event.payload for event in session.events
                 if event.event_type == "bootstrap_first_rejected_navigation")
    assert first["firstRejectedGate"] == "requestPresent"
    assert first["navigationOrdinal"] == "second"
    assert first["agentNavigationOutcome"] == "allowed"
    assert first["rendererRequestGate"] == expected_gate
    assert first["unboundStartSeen"] is True
    assert first["unboundDocumentSeen"] is True
    assert first["unboundCommitSeen"] is True
    assert page.url not in repr(first)
    assert "agent-loader" not in repr(first)
    assert "later-loader" not in repr(first)
    await gate.close()


@pytest.mark.asyncio
async def test_baijia_bootstrap_overlapping_navigation_fails_closed() -> None:
    gate, page, _cdp, session = await _baijia_bootstrap_gate()
    page.listeners["framenavigated"][0](page.main_frame)
    await asyncio.sleep(0)
    page.listeners["framenavigated"][0](page.main_frame)
    assert session.control_mode == "human_active"
    assert gate._baijia_first_rejected_gate == "navigationOverlap"
    assert gate._baijia_bootstrap_redirects == 0
    await gate.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("overlap", ("renderer_request", "frame_loader", "document_loader"))
async def test_baijia_bootstrap_overlapping_cdp_navigation_fails_closed(
    overlap: str,
) -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    request = {
        "frameId": "main-frame", "reason": "reload",
        "disposition": "currentTab", "url": page.url,
    }
    start = {
        "frameId": "main-frame", "navigationType": "reload",
        "loaderId": "first-loader", "url": page.url,
    }
    document = {
        "frameId": "main-frame", "type": "Document",
        "requestId": "first-request", "loaderId": "first-loader",
        "request": {"url": page.url}, "initiator": {"type": "script"},
    }
    cdp.listeners["Page.frameRequestedNavigation"](request)
    cdp.listeners["Page.frameStartedNavigating"](start)
    cdp.listeners["Network.requestWillBeSent"](document)
    if overlap == "renderer_request":
        cdp.listeners["Page.frameRequestedNavigation"](request)
    elif overlap == "frame_loader":
        cdp.listeners["Page.frameStartedNavigating"]({**start, "loaderId": "second-loader"})
    else:
        cdp.listeners["Network.requestWillBeSent"]({
            **document, "requestId": "second-request", "loaderId": "second-loader",
        })
    page.listeners["framenavigated"][0](page.main_frame)
    await gate.wait_for_baijia_navigation_resolution()
    assert gate._baijia_bootstrap_redirects == 0
    assert session.control_mode == "human_active"
    assert gate._baijia_first_rejected_gate == "navigationOverlap"
    await gate.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("network_first", (False, True))
@pytest.mark.parametrize("request_id", ("loader-one", "separate-request"))
async def test_baijia_bootstrap_matches_loader_across_cdp_event_order(
    network_first: bool, request_id: str,
) -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    cdp.listeners["Page.frameRequestedNavigation"]({
        "frameId": "main-frame", "reason": "reload",
        "disposition": "currentTab", "url": page.url,
    })
    started = {
        "frameId": "main-frame", "navigationType": "reload",
        "loaderId": "loader-one", "url": page.url,
    }
    document = {
        "frameId": "main-frame", "type": "Document",
        "requestId": request_id, "loaderId": "loader-one",
        "request": {"url": page.url}, "initiator": {"type": "script"},
    }
    if network_first:
        cdp.listeners["Network.requestWillBeSent"](document)
        cdp.listeners["Page.frameStartedNavigating"](started)
    else:
        cdp.listeners["Page.frameStartedNavigating"](started)
        cdp.listeners["Network.requestWillBeSent"](document)
    page.listeners["framenavigated"][0](page.main_frame)
    await gate.wait_for_baijia_navigation_resolution()

    assert gate._baijia_bootstrap_redirects == 1
    assert session.control_mode != "human_active"
    diagnostic = next(
        event.payload for event in session.events
        if event.event_type == "bootstrap_navigation_diagnostic"
    )
    assert diagnostic["documentBeforeStart"] is network_first
    assert diagnostic["documentLoaderMatch"] is True
    assert diagnostic["documentRequestIdPresent"] is True
    assert diagnostic["requestIdEqualsLoader"] is (request_id == "loader-one")
    assert diagnostic["allowed"] is True
    assert page.url not in repr(diagnostic)
    assert "loader-one" not in repr(diagnostic)
    assert "separate-request" not in repr(diagnostic)
    non_boolean = {
        "requestReason", "navigationType", "networkInitiator", "redirectCount",
        "firstRejectedGate", "firstHumanEventType", "navigationOrdinal",
        "agentNavigationOutcome", "rendererRequestGate",
    }
    assert all(type(value) is bool for key, value in diagnostic.items() if key not in non_boolean)
    await gate.close()


@pytest.mark.asyncio
async def test_baijia_bootstrap_browser_refresh_has_no_renderer_permit() -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    # A local Playwright page.reload() emits this CDP sequence without
    # Page.frameRequestedNavigation; Chromium labels its initiator "other".
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "navigationType": "reload",
        "loaderId": "browser-loader", "url": page.url,
    })
    cdp.listeners["Network.requestWillBeSent"]({
        "frameId": "main-frame", "type": "Document",
        "requestId": "browser-loader", "loaderId": "browser-loader",
        "request": {"url": page.url}, "initiator": {"type": "other"},
    })
    page.listeners["framenavigated"][0](page.main_frame)
    await gate.wait_for_baijia_navigation_resolution()
    assert gate._baijia_bootstrap_redirects == 0
    assert session.control_mode == "human_active"
    diagnostic = next(event.payload for event in session.events
                      if event.event_type == "bootstrap_navigation_diagnostic")
    assert diagnostic["requestPresent"] is False
    assert diagnostic["documentLoaderMatch"] is False
    await gate.close()


@pytest.mark.asyncio
async def test_baijia_bootstrap_script_reload_with_other_loader_still_pauses() -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    cdp.listeners["Page.frameRequestedNavigation"]({
        "frameId": "main-frame", "reason": "reload",
        "disposition": "currentTab", "url": page.url,
    })
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "navigationType": "reload",
        "loaderId": "expected-loader", "url": page.url,
    })
    cdp.listeners["Network.requestWillBeSent"]({
        "frameId": "main-frame", "type": "Document",
        "requestId": "other-loader", "loaderId": "other-loader",
        "request": {"url": page.url}, "initiator": {"type": "script"},
    })
    page.listeners["framenavigated"][0](page.main_frame)
    await gate.wait_for_baijia_navigation_resolution()
    assert gate._baijia_bootstrap_redirects == 0
    assert session.control_mode == "human_active"
    diagnostic = next(event.payload for event in session.events
                      if event.event_type == "bootstrap_navigation_diagnostic")
    assert diagnostic["requestPresent"] is True
    assert diagnostic["documentLoaderMatch"] is False
    assert diagnostic["documentScriptInitiated"] is True
    await gate.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("reason", (None, "reload", "anchorClick", "scriptInitiated"))
async def test_baijia_bootstrap_manual_refresh_still_pauses(reason: str | None) -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    if reason is not None:
        cdp.listeners["Page.frameRequestedNavigation"]({
            "frameId": "main-frame", "reason": reason,
            "disposition": "currentTab", "url": page.url,
        })
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "navigationType": "reload",
        "url": page.url,
    })
    page.listeners["framenavigated"][0](page.main_frame)
    await gate.wait_for_baijia_navigation_resolution()

    assert gate._baijia_bootstrap_redirects == 0
    assert gate.last_human_at > 0
    assert session.control_mode == "human_active"
    await gate.close()


@pytest.mark.asyncio
async def test_baijia_bootstrap_human_input_or_wrong_path_revokes_redirect() -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    gate.note_human_activity({"type": "pointerdown"})
    cdp.listeners["Page.frameRequestedNavigation"]({
        "frameId": "main-frame", "reason": "scriptInitiated",
        "disposition": "currentTab", "url": page.url,
    })
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "navigationType": "differentDocument",
        "url": page.url,
    })
    page.listeners["framenavigated"][0](page.main_frame)
    await gate.wait_for_baijia_navigation_resolution()
    assert session.control_mode == "human_active"
    await gate.close()

    gate, page, cdp, session = await _baijia_bootstrap_gate()
    page.main_frame.url = "https://baijiahao.baidu.com/builder/rc/home"
    cdp.listeners["Page.frameRequestedNavigation"]({
        "frameId": "main-frame", "reason": "scriptInitiated",
        "disposition": "currentTab", "url": page.main_frame.url,
    })
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "navigationType": "differentDocument",
        "url": page.main_frame.url,
    })
    page.listeners["framenavigated"][0](page.main_frame)
    await gate.wait_for_baijia_navigation_resolution()
    assert session.control_mode == "human_active"
    await gate.close()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "destination",
    (
        "https://baijiahao.baidu.com/builder/rc/home",
        "https://example.com/builder/rc/edit?type=news",
    ),
)
async def test_baijia_bootstrap_other_path_or_origin_still_pauses(destination: str) -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    page.main_frame.url = destination
    cdp.listeners["Page.frameRequestedNavigation"]({
        "frameId": "main-frame", "reason": "scriptInitiated",
        "disposition": "currentTab", "url": destination,
    })
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "navigationType": "differentDocument",
        "url": destination,
    })
    page.listeners["framenavigated"][0](page.main_frame)
    await gate.wait_for_baijia_navigation_resolution()
    assert gate._baijia_bootstrap_redirects == 0
    assert session.control_mode == "human_active"
    await gate.close()


@pytest.mark.asyncio
async def test_baijia_navigation_after_baseline_still_pauses() -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    gate._baseline_ready = True
    cdp.listeners["Page.frameRequestedNavigation"]({
        "frameId": "main-frame", "reason": "scriptInitiated",
        "disposition": "currentTab", "url": page.url,
    })
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "navigationType": "differentDocument",
        "url": page.url,
    })
    page.listeners["framenavigated"][0](page.main_frame)
    await gate.wait_for_baijia_navigation_resolution()
    assert gate._baijia_bootstrap_redirects == 0
    assert session.control_mode == "human_active"
    await gate.close()


@pytest.mark.asyncio
async def test_baijia_bootstrap_redirect_limit_fails_before_form_writes() -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    for _ in range(desktop_agents._BAIJIA_BOOTSTRAP_REDIRECT_MAX + 1):
        cdp.listeners["Page.frameRequestedNavigation"]({
            "frameId": "main-frame", "reason": "scriptInitiated",
            "disposition": "currentTab", "url": page.url,
        })
        cdp.listeners["Page.frameStartedNavigating"]({
            "frameId": "main-frame", "navigationType": "differentDocument",
            "url": page.url,
        })
        page.listeners["framenavigated"][0](page.main_frame)
        await gate.wait_for_baijia_navigation_resolution()
    assert gate._baijia_bootstrap_limit_hit
    assert gate.last_human_at == 0
    with pytest.raises(DesktopPublishFailure, match="bootstrap_redirect_limit"):
        await gate.validate_page()
    assert session.checkpoint_requested is False
    await gate.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("boundary", ("expired", "checkpoint"))
async def test_baijia_bootstrap_redirect_rejects_expired_or_checkpointed_session(
    boundary: str,
) -> None:
    gate, page, cdp, session = await _baijia_bootstrap_gate()
    if boundary == "expired":
        gate._baijia_bootstrap_started_at -= (
            desktop_agents._BAIJIA_BOOTSTRAP_REDIRECT_WINDOW_S + 1
        )
    else:
        session.checkpoint_requested = True
    cdp.listeners["Page.frameRequestedNavigation"]({
        "frameId": "main-frame", "reason": "scriptInitiated",
        "disposition": "currentTab", "url": page.url,
    })
    cdp.listeners["Page.frameStartedNavigating"]({
        "frameId": "main-frame", "navigationType": "differentDocument",
        "url": page.url,
    })
    page.listeners["framenavigated"][0](page.main_frame)
    await gate.wait_for_baijia_navigation_resolution()
    assert gate._baijia_bootstrap_redirects == 0
    if boundary == "expired":
        assert gate._baijia_bootstrap_limit_hit
        with pytest.raises(DesktopPublishFailure, match="bootstrap_redirect_limit"):
            await gate.validate_page()
    else:
        assert session.control_mode == "human_active"
    await gate.close()


@pytest.mark.asyncio
async def test_gate_fails_closed_when_context_has_a_preexisting_extra_page() -> None:
    request = publish_request()
    page = GatePage()
    extra = GatePage()
    page.context.pages.append(extra)
    gate = BrowserActionGate(
        PublishSession("preexisting-extra-page", request),
        page,
        request.account,
    )

    with pytest.raises(RuntimeError, match="额外浏览器标签页"):
        await gate.install()

    # The already-loaded document is guarded immediately before the task is
    # rejected; BrowserContext.add_init_script alone is not retroactive.
    assert extra.evaluate_args
    assert gate.last_human_at > 0
    await gate.close()


@pytest.mark.asyncio
async def test_blank_page_guard_defers_storage_baseline_until_platform_navigation(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(desktop_agents, "_BASELINE_STABILITY_WINDOW_S", 0.01)
    request = publish_request()
    request.account.cookies.localStorage = {"account-token": "account-a"}

    class OpaquePage(GatePage):
        def __init__(self) -> None:
            super().__init__()
            self.url = "about:blank"
            self.storage_reads = 0

        async def evaluate(self, script: str, *args: object) -> object:
            if "localStorage.getItem" in script:
                self.storage_reads += 1
                if self.url == "about:blank":
                    raise RuntimeError("SecurityError: opaque origin")
            return await super().evaluate(script, *args)

    page = OpaquePage()
    page.storage_values["local"]["account-token"] = "account-a"
    gate = BrowserActionGate(PublishSession("blank-baseline", request), page, request.account)

    await gate.install()
    assert gate._baseline_ready is False
    assert page.storage_reads == 0

    # This models GatedBrowserObject.goto(): before_write arms the guard,
    # navigation changes the page, and after_write captures the platform state.
    await gate.before_write("goto", ("https://mp.toutiao.com/profile_v4/graphic/publish",))
    page.url = "https://mp.toutiao.com/profile_v4/graphic/publish"
    await gate.after_write()

    assert gate._baseline_ready is True
    assert gate._baseline_url == page.url
    assert page.storage_reads == 2
    await gate.close()


@pytest.mark.asyncio
async def test_initial_navigation_baseline_rejects_rotating_storage(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(desktop_agents, "_BASELINE_STABILITY_WINDOW_S", 0.01)
    request = publish_request()
    request.account.cookies.localStorage = {"account-token": "account-a"}

    class RotatingStoragePage(GatePage):
        storage_reads = 0

        async def evaluate(self, script: str, *args: object) -> object:
            if "localStorage.getItem" in script:
                self.storage_reads += 1
                self.storage_values["local"]["account-token"] = (
                    "account-a" if self.storage_reads == 1 else "account-b"
                )
            return await super().evaluate(script, *args)

    page = RotatingStoragePage()
    gate = BrowserActionGate(
        PublishSession("rotating-initial-baseline", request), page, request.account
    )

    await gate._capture_navigation_baseline(0)

    assert page.storage_reads == 2
    assert gate._baseline_ready is False
    assert gate._baseline_url == ""


@pytest.mark.asyncio
async def test_old_stable_capture_cannot_overwrite_newer_baseline(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(desktop_agents, "_BASELINE_STABILITY_WINDOW_S", 0.05)
    request = publish_request()
    request.account.cookies.localStorage = {"account-token": "account-a"}
    page = GatePage()
    page.storage_values["local"]["account-token"] = "account-a"
    gate = BrowserActionGate(
        PublishSession("baseline-capture-epoch", request), page, request.account
    )

    old_epoch = gate._next_baseline_capture_epoch()
    old_capture = asyncio.create_task(gate._capture_stable_baseline(0, old_epoch))
    await asyncio.sleep(0.01)

    page.storage_values["local"]["account-token"] = "account-b"
    assert await gate._capture_baseline(0) is True
    assert await old_capture is False
    assert ("local", "account-token", "account-b") in gate._baseline_storage


def test_storage_change_counts_never_expose_keys_or_values() -> None:
    baseline = (
        ("local", "private-key", "secret-a"),
        ("session", "session-key", "secret-b"),
    )
    current = (
        ("local", "private-key", "secret-c"),
        ("session", "session-key", "secret-b"),
    )
    assert BrowserActionGate._storage_change_counts(baseline, current) == (1, 0)


@pytest.mark.asyncio
async def test_platform_shell_cannot_become_recovery_baseline_before_editor_is_ready() -> None:
    request = publish_request()
    request.account.cookies.localStorage = {"account-token": "account-a"}

    class LoadingEditorPage(GatePage):
        def __init__(self) -> None:
            super().__init__()
            self.storage_reads = 0
            self.values.pop('.ProseMirror[contenteditable="true"]')

        async def evaluate(self, script: str, *args: object) -> object:
            if "localStorage.getItem" in script:
                self.storage_reads += 1
            return await super().evaluate(script, *args)

    page = LoadingEditorPage()
    gate = BrowserActionGate(
        PublishSession("editor-shell-baseline", request),
        page,
        request.account,
    )

    assert await gate._capture_baseline() is False
    assert gate._baseline_ready is False
    assert page.storage_reads == 0

    page.values['.ProseMirror[contenteditable="true"]'] = ("正文", "div")
    page.storage_values["local"]["account-token"] = "account-a"
    assert await gate._capture_baseline() is True
    assert gate._baseline_ready is True
    assert page.storage_reads == 1


@pytest.mark.asyncio
async def test_resume_validation_fails_closed_before_platform_baseline_exists() -> None:
    request = publish_request()
    page = GatePage()
    page.url = "about:blank"
    gate = BrowserActionGate(PublishSession("baseline-not-ready", request), page, request.account)

    await gate.install()
    with pytest.raises(DesktopPublishFailure) as raised:
        await gate.validate_page()
    assert raised.value.code == "desktop_baseline_not_ready"
    assert raised.value.stage == "resume_validation"
    await gate.close()


@pytest.mark.asyncio
async def test_baijiahao_missing_title_reports_only_bounded_presence_bits() -> None:
    account = Account(id=287, platform_code="baijiahao")
    request = PublishRequest(
        platform_code="baijiahao",
        account=account,
        article=Article(id=5567, title="测试", content="正文"),
    )
    page = GatePage()
    page.url = "https://baijiahao.baidu.com/builder/rc/edit?type=news&private=secret"
    page.values = {
        "#root > *": ("rendered", "div"),
        '[contenteditable="true"]': ("private article text", "div"),
        "iframe#ueditor_0": ("frame", "iframe"),
    }
    gate = BrowserActionGate(PublishSession("baijia-title-missing", request), page, account)
    gate._baseline_reason = "title_missing"

    with pytest.raises(DesktopPublishFailure) as raised:
        await gate.validate_page()

    assert raised.value.code == "desktop_baseline_not_ready"
    assert "[baijia_editor:root=1,wrapper=0,editable=1,title_input=0,body_frame=1,body_view=0,submit=0,probe_error=0]" in str(raised.value)
    assert "private article text" not in str(raised.value)
    assert "secret" not in str(raised.value)


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "unsafe_url",
    [
        "about:blank",
        "file:///tmp/desktop-publish.html",
        "data:text/html,desktop-publish",
        "https://evil.example/publish",
    ],
)
async def test_opaque_and_non_platform_origins_never_read_storage(unsafe_url: str) -> None:
    request = publish_request()
    request.account.cookies.localStorage = {"account-token": "account-a"}

    class UnsafeOriginPage(GatePage):
        storage_reads = 0

        async def evaluate(self, script: str, *args: object) -> object:
            if "localStorage.getItem" in script:
                self.storage_reads += 1
                raise AssertionError("unsafe origin storage must not be read")
            return await super().evaluate(script, *args)

    page = UnsafeOriginPage()
    page.url = unsafe_url
    gate = BrowserActionGate(PublishSession("unsafe-origin", request), page, request.account)

    assert await gate._capture_baseline() is False
    assert gate._baseline_ready is False
    assert page.storage_reads == 0


@pytest.mark.asyncio
async def test_human_input_before_baseline_cannot_auto_resume() -> None:
    request = publish_request()
    page = GatePage()
    page.url = "about:blank"
    session = PublishSession("human-before-baseline", request, human_control_mode="pause")
    gate = BrowserActionGate(session, page, request.account)
    await gate.install()

    gate.note_human_activity({"type": "keydown"})
    gate.last_human_at = time.monotonic() - 15.1
    pending_write = asyncio.create_task(gate.before_write("goto"))
    await asyncio.sleep(0)
    await asyncio.sleep(0)

    assert pending_write.done() is False
    assert gate._baseline_ready is False
    assert session.control_mode == "paused"
    assert session.events[-1].event_type == "resume_blocked"
    assert "安全基线尚未建立" in session.events[-1].current_step

    pending_write.cancel()
    with pytest.raises(asyncio.CancelledError):
        await pending_write
    assert gate._write_lock.locked() is False
    await gate.close()


@pytest.mark.asyncio
async def test_storage_baseline_failure_has_stable_sanitized_classification() -> None:
    request = publish_request()
    request.account.cookies.localStorage = {"account-token": "account-a"}

    class BrokenStoragePage(GatePage):
        async def evaluate(self, script: str, *args: object) -> object:
            if "localStorage.getItem" in script:
                raise RuntimeError("SecurityError: secret browser detail")
            return await super().evaluate(script, *args)

    gate = BrowserActionGate(
        PublishSession("storage-baseline-failed", request),
        BrokenStoragePage(),
        request.account,
    )
    with pytest.raises(DesktopPublishFailure) as raised:
        await gate._capture_baseline()
    assert raised.value.code == "desktop_storage_baseline_failed"
    assert raised.value.stage == "baseline_capture"
    assert "secret browser detail" not in raised.value.safe_message


@pytest.mark.asyncio
async def test_stale_navigation_baseline_cannot_overwrite_newer_page() -> None:
    request = publish_request()
    page = GatePage()
    gate = BrowserActionGate(PublishSession("stale-baseline", request), page, request.account)
    storage_started = asyncio.Event()
    release_storage = asyncio.Event()

    async def delayed_storage() -> tuple[tuple[str, str, str | None], ...]:
        storage_started.set()
        await release_storage.wait()
        return ()

    gate._storage_signature = delayed_storage  # type: ignore[method-assign]
    capture = asyncio.create_task(gate._capture_baseline(0))
    await storage_started.wait()
    gate._navigation_revision = 1
    page.url = "https://mp.toutiao.com/profile_v4/graphic/publish?article=new"
    release_storage.set()

    assert await capture is False
    assert gate._baseline_ready is False
    assert gate._baseline_url == ""


@pytest.mark.asyncio
async def test_content_fingerprint_uses_actual_editor_state() -> None:
    page = FakePage(
        {
            'textarea[placeholder*="标题"]': (" 实际标题 ", "textarea"),
            '.ProseMirror[contenteditable="true"]': ("人工 修改后的正文", "div"),
        },
        image_count=2,
    )
    first = await _content_fingerprint(page, "toutiao")
    second = await _content_fingerprint(page, "toutiao")
    assert first == second
    assert len(first) == 64

    changed_image = FakePage(
        {
            'textarea[placeholder*="标题"]': (" 实际标题 ", "textarea"),
            '.ProseMirror[contenteditable="true"]': ("人工 修改后的正文", "div"),
        },
        image_count=2,
        html_values={
            '.ProseMirror[contenteditable="true"]': '人工 修改后的正文<img src="https://example.test/changed.png">'
        },
    )
    assert await _content_fingerprint(changed_image, "toutiao") != first

    changed_declaration = FakePage(
        {
            'textarea[placeholder*="标题"]': (" 实际标题 ", "textarea"),
            '.ProseMirror[contenteditable="true"]': ("人工 修改后的正文", "div"),
        },
        image_count=2,
    )
    changed_declaration.form_state = [
        {"kind": "checkbox", "name": "原创声明", "checked": True}
    ]
    assert await _content_fingerprint(changed_declaration, "toutiao") != first
    assert await _content_fingerprint(page, "toutiao", 9) != await _content_fingerprint(
        page, "toutiao", 10
    )


@pytest.mark.asyncio
async def test_content_fingerprint_fails_closed_when_body_missing() -> None:
    page = FakePage({'textarea[placeholder*="标题"]': ("标题", "textarea")})
    with pytest.raises(RuntimeError, match="缺少标题或正文"):
        await _content_fingerprint(page, "toutiao")


@pytest.mark.asyncio
async def test_csdn_fingerprint_accepts_plain_iframe_body_without_legacy_class() -> None:
    class Frame:
        def locator(self, selector: str) -> FakeLocator:
            assert selector == "body"
            return FakeLocator("CSDN 正文", "body", html="<p>CSDN 正文</p>")

    class CSDNPage(FakePage):
        def __init__(self) -> None:
            super().__init__({"#txtTitle": ("CSDN 标题", "input")})

        def frame_locator(self, selector: str) -> Frame:
            assert selector == "iframe.cke_wysiwyg_frame"
            return Frame()

    digest = await _content_fingerprint(CSDNPage(), "csdn", 18)
    assert len(digest) == 64


@pytest.mark.asyncio
async def test_csdn_baseline_accepts_plain_readable_iframe_body() -> None:
    class Frame:
        def locator(self, selector: str) -> FakeLocator:
            return FakeLocator("正文", "body") if selector == "body" else FakeLocator(count=0)

    class Page(GatePage):
        def __init__(self) -> None:
            super().__init__()
            self.values = {
                "#txtTitle": ("标题", "input"),
                "iframe.cke_wysiwyg_frame": ("frame", "iframe"),
            }
            self.url = "https://mp.csdn.net/mp_blog/creation/editor"
            self.context = FakeContext(
                [{"name": "sessionid", "value": "account-a", "domain": ".csdn.net", "path": "/"}]
            )
            self.context.pages.append(self)

        def frame_locator(self, selector: str) -> Frame:
            assert selector == "iframe.cke_wysiwyg_frame"
            return Frame()

    request = publish_request()
    request.platform_code = "csdn"
    request.account.platform_code = "csdn"
    request.account.cookies.domain = "csdn.net"
    request.account.cookies.primaryOrigin = "https://mp.csdn.net"
    request.account.cookies.cookies[0].domain = ".csdn.net"
    gate = BrowserActionGate(PublishSession("csdn-baseline", request), Page(), request.account)

    assert await gate._capture_baseline() is True
    assert gate._baseline_reason == "ready"


@pytest.mark.asyncio
async def test_final_submit_requires_visible_enabled_fixed_control() -> None:
    editor = {
        'textarea[placeholder*="标题"]': ("测试标题", "textarea"),
        '.ProseMirror[contenteditable="true"]': ("测试正文", "div"),
    }
    page = FakePage({**editor, 'button:has-text("预览并发布")': ("预览并发布", "button")})
    await _validate_final_submit_ready(page, "toutiao")

    page = FakePage(editor)
    with pytest.raises(RuntimeError, match="最终提交控件不可用"):
        await _validate_final_submit_ready(page, "toutiao")


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("label", "accepted"),
    [
        ("\u200b发布", True),
        ("\u200c发\u200d布\ufeff", True),
        ("发布设置", False),
        ("确认发布", False),
    ],
)
async def test_zhihu_final_submit_label_handles_zero_width_without_accepting_other_controls(
    label: str, accepted: bool,
) -> None:
    _register_supported_publishers()
    rule = _EDITOR_RULES["zhihu"]
    page = FakePage({
        rule["title"][0]: ("测试标题", "textarea"),
        rule["body"][0]: ("测试正文", "div"),
        rule["final"][0]: (label, "button"),
    })
    if accepted:
        await _validate_final_submit_ready(page, "zhihu")
    else:
        with pytest.raises(RuntimeError, match="最终提交控件不可用"):
            await _validate_final_submit_ready(page, "zhihu")


@pytest.mark.asyncio
async def test_lieju_submit_input_reads_value_not_inner_text() -> None:
    _register_supported_publishers()

    class SubmitInput(FakeLocator):
        async def inner_text(self, timeout: int = 0) -> str:
            return ""

        async def get_attribute(self, name: str) -> str | None:
            if name == "value":
                return self.value
            return await super().get_attribute(name)

    class LiejuPage(FakePage):
        def locator(self, selector: str) -> FakeLocator:
            if selector == rule["final"][0]:
                return SubmitInput("发布", "input")
            return super().locator(selector)

    rule = _EDITOR_RULES["lieju"]
    page = LiejuPage(
        {
            rule["title"][0]: ("测试标题", "input"),
            rule["body"][0]: ("测试正文", "textarea"),
        }
    )
    await _validate_final_submit_ready(page, "lieju")


def test_final_guard_uses_dom_safe_platform_selectors() -> None:
    _register_supported_publishers()
    for platform_code in _SUPPORTED:
        rules = _dom_final_selector_rules(platform_code)
        assert rules
        assert all(":has-text(" not in rule["selector"] for rule in rules)
        assert all(":text-is(" not in rule["selector"] for rule in rules)
    assert {"selector": "button", "label": "提交审核", "blocked": False} in _dom_final_selector_rules("smzdm")
    assert {"selector": "button", "label": "发布帖子", "blocked": False} in _dom_final_selector_rules("taojianghu")
    assert {"selector": "button", "label": "发布", "blocked": False} in _dom_final_selector_rules("tonghuashun")


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("platform_code", "control"),
    [
        ("lieju", '<input id="target" type="submit" name="sub" value="发布">'),
        ("eastmoney", '<div id="target" class="button_publish item editor-btn editor-main-btn">发布</div>'),
        ("zhihu", '<button id="target" class="Button--primary">&#8203;发布</button>'),
        ("topnews", '<div class="rightPart"><div id="target" class="submitBtn" type="primary">提交</div></div>'),
        ("xiaohongshu", '<xhs-publish-btn id="target" submit-text="发布" style="display:inline-block;width:100px;height:40px"></xhs-publish-btn>'),
        ("smzdm", '<button id="target">提交审核</button>'),
        ("smzdm", '<button id="target">发布文章</button>'),
        ("smzdm", '<button id="target">提交</button>'),
        ("weixin_mp", '<button id="target">群发</button>'),
        ("xiaohongshu", '<xhs-publish-btn id="target" submit-text="发布笔记" style="display:inline-block;width:100px;height:40px"></xhs-publish-btn>'),
        ("taojianghu", '<button id="target">发布帖子</button>'),
    ],
)
async def test_human_final_click_is_blocked_in_isolated_chrome(
    platform_code: str, control: str
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    chrome = Path("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
    if not chrome.is_file():
        pytest.skip("Chrome is not installed")
    _register_supported_publishers()
    script = (
        _HUMAN_SCRIPT.replace(
            "__FINAL_SELECTORS__", json.dumps(_dom_final_selector_rules(platform_code))
        )
        .replace("__DRY_RUN__", "true")
        .replace("__GESTURE_MAX_MS__", "1000")
        .replace("__POINT_TOLERANCE__", "8")
        .replace("__HUMAN_CONTROL_MODE__", "pause")
    )
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(
            executable_path=str(chrome), headless=True, args=["--no-sandbox"]
        )
        try:
            context = await browser.new_context()
            await context.add_init_script(script)
            page = await context.new_page()
            html = (
                '<form onsubmit="event.preventDefault();window.__submitted++">'
                f"{control}</form>"
                '<script>window.__submitted=0;document.getElementById("target")'
                '.addEventListener("click",()=>window.__submitted++);</script>'
            )
            await page.goto("data:text/html;charset=utf-8," + quote(html))
            assert await page.evaluate("window.__geoHumanGuardInstalled") is True
            await page.locator("#target").click()
            assert await page.evaluate("window.__submitted") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("platform_code", "button"),
    (
        ("csdn", '<button id="target" data-geo-publish="1">发布博客</button>'),
        ("toutiao", '<button id="target">预览并发布</button>'),
        ("zhihu", '<button id="target" class="Button--primary">&#8203;发布</button>'),
    ),
)
async def test_manual_final_guard_reports_only_trusted_blocked_final_click(
    platform_code: str, button: str
) -> None:
    playwright = pytest.importorskip("playwright.async_api")
    chrome = Path("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
    if not chrome.is_file():
        pytest.skip("Chrome is not installed")
    _register_supported_publishers()
    script = (
        _HUMAN_SCRIPT.replace(
            "__FINAL_SELECTORS__", json.dumps(_dom_final_selector_rules(platform_code))
        )
        .replace("__DRY_RUN__", "false")
        .replace("__GESTURE_MAX_MS__", "1000")
        .replace("__POINT_TOLERANCE__", "8")
        .replace("__HUMAN_CONTROL_MODE__", "manual_final")
        .replace("__HUMAN_GUARD_NONCE__", "local-test-nonce")
    )
    signals: list[dict[str, object]] = []

    async def activity(_source: object, payload: dict[str, object]) -> None:
        signals.append(payload)

    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(
            executable_path=str(chrome), headless=True, args=["--no-sandbox"]
        )
        try:
            context = await browser.new_context()
            await context.add_init_script(script)
            await context.expose_binding("__geoHumanActivity", activity)
            page = await context.new_page()
            await page.goto(
                "data:text/html;charset=utf-8,"
                + quote(
                    f'{button}<script>window.__clicks=0;document.querySelector("#target")'
                    '.addEventListener("click",()=>window.__clicks++);</script>'
                )
            )
            await page.evaluate('document.querySelector("#target").click()')
            assert not [row for row in signals if row.get("type") == "manual_submit_requested"]
            assert await page.evaluate("window.__clicks") == 0

            await page.locator("#target").click()
            for _ in range(100):
                if any(row.get("type") == "manual_submit_requested" for row in signals):
                    break
                await asyncio.sleep(0.01)
            manual = [row for row in signals if row.get("type") == "manual_submit_requested"]
            assert len(manual) == 1
            assert manual[0]["guardNonce"] == "local-test-nonce"
            assert manual[0]["sourceEvent"] == "pointerdown"
            assert await page.evaluate("window.__clicks") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_blocked_only_rules_do_not_block_normal_mode_dialogs_in_chrome() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    chrome = Path("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
    if not chrome.is_file():
        pytest.skip("Chrome is not installed")
    _register_supported_publishers()
    script = (
        _HUMAN_SCRIPT.replace(
            "__FINAL_SELECTORS__", json.dumps(_dom_final_selector_rules("smzdm"))
        )
        .replace("__DRY_RUN__", "false")
        .replace("__GESTURE_MAX_MS__", "1000")
        .replace("__POINT_TOLERANCE__", "8")
        .replace("__HUMAN_CONTROL_MODE__", "pause")
    )
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(
            executable_path=str(chrome), headless=True, args=["--no-sandbox"]
        )
        try:
            context = await browser.new_context()
            await context.add_init_script(script)
            page = await context.new_page()
            await page.goto(
                "data:text/html;charset=utf-8,"
                + quote('<button id="dialog">提交</button><script>window.__clicks=0;'
                        'document.querySelector("#dialog").onclick=()=>window.__clicks++;</script>')
            )
            await page.locator("#dialog").click()
            assert await page.evaluate("window.__clicks") == 1
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_xiaohongshu_normal_final_control_keeps_one_shot_permit_in_chrome() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    chrome = Path("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
    if not chrome.is_file():
        pytest.skip("Chrome is not installed")
    _register_supported_publishers()
    script = (
        _HUMAN_SCRIPT.replace(
            "__FINAL_SELECTORS__", json.dumps(_dom_final_selector_rules("xiaohongshu"))
        )
        .replace("__DRY_RUN__", "false")
        .replace("__GESTURE_MAX_MS__", "1000")
        .replace("__POINT_TOLERANCE__", "8")
        .replace("__HUMAN_CONTROL_MODE__", "pause")
    )
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(
            executable_path=str(chrome), headless=True, args=["--no-sandbox"]
        )
        try:
            context = await browser.new_context()
            await context.add_init_script(script)
            page = await context.new_page()
            await page.goto(
                "data:text/html;charset=utf-8," + quote(
                    '<xhs-publish-btn id="target" submit-text="发布" '
                    'style="display:inline-block;width:100px;height:40px">发布</xhs-publish-btn>'
                    '<script>window.__clicks=0;document.querySelector("#target")'
                    '.onclick=()=>window.__clicks++;</script>'
                )
            )
            await page.locator("#target").click()
            assert await page.evaluate("window.__clicks") == 0
            await page.evaluate(
                """() => {
                    const root = document.documentElement;
                    root.setAttribute('data-geo-agent-writing', '1');
                    root.setAttribute('data-geo-agent-final-permit', '1');
                    root.setAttribute('data-geo-agent-expected-events', JSON.stringify({
                        pointerdown: 1, mousedown: 1, pointerup: 1,
                        mouseup: 1, click: 1, submit: 1
                    }));
                    root.setAttribute('data-geo-agent-expected-target', '#target');
                    root.setAttribute('data-geo-agent-expected-origin', 'trusted');
                    root.setAttribute('data-geo-agent-permit-epoch', '1');
                }"""
            )
            await page.locator("#target").click()
            await page.locator("#target").click()
            assert await page.evaluate("window.__clicks") == 1
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_toutiao_final_submit_does_not_depend_on_autosave_warning() -> None:
    class SaveFailedPage(FakePage):
        async def evaluate(self, script: str, *args: object) -> object:
            if "includes('保存失败')" in script:
                raise AssertionError("autosave warning must not be read")
            return await super().evaluate(script, *args)

    page = SaveFailedPage(
        {
            'textarea[placeholder*="标题"]': ("测试标题", "textarea"),
            '.ProseMirror[contenteditable="true"]': ("测试正文", "div"),
            'button:has-text("预览并发布")': ("预览并发布", "button"),
        }
    )
    await _validate_final_submit_ready(page, "toutiao")


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("platform_code", "title_selector", "body_selector", "final_selector"),
    [
        (
            "toutiao",
            'textarea[placeholder*="标题"]',
            '.ProseMirror[contenteditable="true"]',
            'button:has-text("预览并发布")',
        ),
        ("csdn", "#txtTitle", "body.cke_editable", '[data-geo-publish="1"]'),
        (
            "baijiahao",
            '[data-testid="news-title-input"] [contenteditable="true"]',
            "body.view",
            'button[data-testid="publish-btn"]',
        ),
        (
            "jianshu",
            'input[type="text"]:not([placeholder]):not([name])',
            'div.kalamu-area[contenteditable="true"]',
            '[data-action="publicize"]',
        ),
        (
            "sohu",
            'input[placeholder*="请输入标题"]',
            '.ql-editor[contenteditable="true"]',
            'li[report-attr*="content-button-commit"]:not([report-attr*="commitdraft"])',
        ),
    ],
)
async def test_every_desktop_platform_has_a_fail_closed_editor_contract(
    platform_code: str,
    title_selector: str,
    body_selector: str,
    final_selector: str,
) -> None:
    page = FakePage(
        {
            title_selector: (f"{platform_code} 标题", "input"),
            body_selector: (f"{platform_code} 正文", "div"),
            final_selector: ("发布", "button"),
        }
    )
    fingerprint = await _content_fingerprint(page, platform_code)
    assert len(fingerprint) == 64
    await _validate_final_submit_ready(page, platform_code)

    page.values.pop(body_selector)
    with pytest.raises(RuntimeError, match="缺少标题或正文"):
        await _content_fingerprint(page, platform_code)


@pytest.mark.asyncio
async def test_desktop_agents_reject_unapproved_platform() -> None:
    agents = DesktopPublishAgents(pool=object())
    with pytest.raises(ValueError, match="平台无效"):
        await agents.start({"sessionId": "attempt-1", "platformCode": "unknown"})


@pytest.mark.asyncio
async def test_desktop_agents_reject_unknown_human_control_mode() -> None:
    request = publish_request()
    agents = DesktopPublishAgents(pool=object())
    with pytest.raises(ValueError, match="人工协作模式无效"):
        await agents.start(
            {
                "sessionId": "attempt-invalid-control",
                "platformCode": "toutiao",
                "taskChallenge": "challenge",
                "humanControlMode": "unbounded",
                "account": request.account.model_dump(mode="json"),
                "article": request.article.model_dump(mode="json"),
            }
        )


@pytest.mark.asyncio
async def test_formal_task_without_control_mode_defaults_to_manual_final() -> None:
    request = publish_request()
    agents = DesktopPublishAgents(pool=object())
    await agents.start(
        {
            "sessionId": "formal-safe-default",
            "platformCode": "toutiao",
            "taskChallenge": "challenge",
            "account": request.account.model_dump(mode="json"),
            "article": request.article.model_dump(mode="json"),
        }
    )
    assert agents.session is not None
    assert agents.session.human_control_mode == "manual_final"
    await agents.cancel("formal-safe-default")
    assert agents.session.task is not None
    with pytest.raises(asyncio.CancelledError):
        await agents.session.task


def test_sidecar_status_exposes_structured_submission_receipt() -> None:
    agents = DesktopPublishAgents(pool=object())
    session = PublishSession("receipt", publish_request())
    session.result = PublishResult(
        platform_post_id="123456",
        url="https://www.toutiao.com/article/123456",
        submission_receipt="post_submit_navigation",
    )
    status = agents._status(session, 0)
    assert status["result"]["submissionReceipt"] == "post_submit_navigation"


def test_every_desktop_platform_has_one_fixed_publisher_and_editor_rule() -> None:
    _register_supported_publishers()
    assert set(_EDITOR_RULES) == set(_SUPPORTED)
    for code in _SUPPORTED:
        publisher = registry.get(code)
        assert publisher.code == code
        assert _EDITOR_RULES[code]["paths"]
        assert _EDITOR_RULES[code]["title"]
        assert _EDITOR_RULES[code]["body"]
        assert _EDITOR_RULES[code]["final"]


def test_editor_url_matcher_rejects_cross_platform_and_spa_lookalikes() -> None:
    _register_supported_publishers()
    account = publish_request().account
    assert _editor_url_matches(
        "toutiao", "https://mp.toutiao.com/profile_v4/graphic/publish", account
    )
    assert not _editor_url_matches(
        "toutiao", "https://mp.toutiao.com.evil.test/profile_v4/graphic/publish", account
    )
    assert not _editor_url_matches(
        "toutiao", "https://mp.toutiao.com/profile_v4/graphic/publish-copy", account
    )
    assert _editor_url_matches("topnews", "https://mp.topnews.cn/#/scriptWrite", account)
    assert not _editor_url_matches("topnews", "https://mp.topnews.cn/#/scriptWriteEvil", account)
    assert not _editor_url_matches("yidian", "https://mp.yidianzixun.com/", account)
    assert _editor_url_matches("tonghuashun", "https://t.10jqka.com.cn/newcircle/creation/", account)
    assert not _editor_url_matches("tonghuashun", "https://upass.10jqka.com.cn/login", account)
    assert not _editor_url_matches("tonghuashun", "https://t.10jqka.com.cn/pid_123.shtml", account)


def test_lieju_editor_path_is_bound_to_account_numeric_configuration() -> None:
    _register_supported_publishers()
    account = publish_request().account
    account.platform_code = "lieju"
    account.extra_config = {"city_code": "123", "category_code": "456"}
    assert _editor_url_matches("lieju", "https://post.lieju.com/123/456/", account)
    assert not _editor_url_matches("lieju", "https://post.lieju.com/123/457/", account)
    assert not _editor_url_matches("lieju", "https://post.lieju.com/123/456/extra", account)


def test_desktop_runtime_owns_fixed_auditable_child_agents() -> None:
    agents = DesktopPublishAgents(pool=object())  # type: ignore[arg-type]

    assert isinstance(agents.preflight_agent, PreflightAgent)
    assert isinstance(agents.asset_agent, AssetAgent)
    assert isinstance(agents.result_verifier_agent, ResultVerifierAgent)
    assert agents.platform_agents is _FIXED_PLATFORM_AGENTS
    assert set(agents.platform_agents) == set(_SUPPORTED)
    assert all(
        isinstance(agent, PlatformPublisherAgent)
        and agent.platform_code == platform_code
        for platform_code, agent in agents.platform_agents.items()
    )
    assert len({id(agent) for agent in agents.platform_agents.values()}) == len(_SUPPORTED)


@pytest.mark.parametrize(
    ("post_id", "published_url"),
    [
        ("", ""),
        ("", "https://evil.test/article/details/234567"),
        ("", "https://blog.csdn.net/manage/article"),
    ],
)
def test_result_verifier_rejects_success_without_stable_id_or_article_url(
    post_id: str,
    published_url: str,
) -> None:
    request = publish_request()
    request.platform_code = "csdn"
    session = PublishSession(
        session_id="evidence-test",
        request=request,
        task_challenge="challenge",
    )
    session.checkpoint_confirmed = True
    result = PublishResult(platform_post_id=post_id, url=published_url)

    with pytest.raises(RuntimeError, match="稳定文章 ID"):
        ResultVerifierAgent().verify(session, result)


def test_result_verifier_accepts_stable_id_without_article_url() -> None:
    request = publish_request()
    request.platform_code = "csdn"
    session = PublishSession(session_id="evidence-test", request=request, task_challenge="challenge")
    session.checkpoint_confirmed = True
    result = PublishResult(platform_post_id="234567", url="https://evil.test/article/details/234567")

    ResultVerifierAgent().verify(session, result)

    assert result.platform_post_id == "234567"
    assert result.url == ""


def test_result_verifier_canonicalizes_bound_platform_article_url() -> None:
    request = publish_request()
    request.platform_code = "csdn"
    session = PublishSession(
        session_id="evidence-test",
        request=request,
        task_challenge="challenge",
    )
    session.checkpoint_confirmed = True
    result = PublishResult(
        platform_post_id="",
        url="https://BLOG.CSDN.NET/example/article/details/234567",
    )

    ResultVerifierAgent().verify(session, result)

    assert result.platform_post_id == "234567"
    assert result.url == "https://blog.csdn.net/example/article/details/234567"


def test_result_verifier_uses_canonical_direct_url_for_opaque_article_id() -> None:
    request = publish_request()
    request.platform_code = "csdn"
    session = PublishSession(
        session_id="evidence-test",
        request=request,
        task_challenge="challenge",
    )
    session.checkpoint_confirmed = True
    url = "https://blog.csdn.net/example/article/details/review-token"
    result = PublishResult(platform_post_id="", url=url)

    ResultVerifierAgent().verify(session, result)

    assert result.platform_post_id == "url:" + url
    assert result.url == url


@pytest.mark.asyncio
async def test_platform_bootstrap_only_navigates_and_waits_for_load() -> None:
    calls: list[tuple[str, object]] = []

    class Page:
        url = "about:blank"

        async def goto(self, url: str, **kwargs) -> None:
            calls.append(("goto", (url, kwargs)))
            self.url = url

        async def wait_for_load_state(self, state: str, **kwargs) -> None:
            calls.append(("wait_for_load_state", (state, kwargs)))

    publisher = type(
        "Publisher",
        (),
        {"editor_url": "https://mp.toutiao.com/profile_v4/graphic/publish"},
    )()
    await _FIXED_PLATFORM_AGENTS["toutiao"].bootstrap_editor(Page(), publisher)

    assert [name for name, _payload in calls] == ["goto", "wait_for_load_state"]


@pytest.mark.asyncio
async def test_zhihu_bootstrap_rejection_reports_only_fixed_redirect_categories() -> None:
    _register_supported_publishers()

    class Page:
        url = "about:blank"

        async def goto(self, _url: str, **_kwargs) -> None:
            self.url = "https://www.zhihu.com/signin?token=never-log"

        async def wait_for_load_state(self, _state: str, **_kwargs) -> None:
            return None

    account = Account(
        id=357, platform_code="zhihu",
        cookies=CookieBundle(domain="https://www.zhihu.com/"),
    )
    publisher = type("Publisher", (), {"editor_url": "https://zhuanlan.zhihu.com/write"})()
    with pytest.raises(DesktopPublishFailure) as failure:
        await _FIXED_PLATFORM_AGENTS["zhihu"].bootstrap_editor(
            Page(), publisher, account,
            Article(id=3295, title="测试标题", content="测试正文"),
        )

    message = failure.value.safe_message
    assert failure.value.code == "desktop_baseline_not_ready"
    assert "pageHostClass=www" in message
    assert "pagePathClass=login" in message
    assert "loginRedirect=1" in message
    assert "never-log" not in message
    assert "zhihu.com" not in message


@pytest.mark.asyncio
async def test_jianshu_desktop_bootstrap_reports_login_redirect() -> None:
    class Page:
        url = "about:blank"

        async def goto(self, _url: str, **_kwargs) -> None:
            self.url = "https://www.jianshu.com/sign_in?source=writer"

        async def wait_for_load_state(self, _state: str, **_kwargs) -> None:
            return None

        async def evaluate(self, script: str, _arg=None) -> str:
            if script == "location.href":
                return self.url
            return ""

    with pytest.raises(LoginRequiredError):
        await _FIXED_PLATFORM_AGENTS["jianshu"].bootstrap_editor(
            Page(), JianshuPublisher(),
            Account(id=302, platform_code="jianshu"),
            Article(id=5760, title="测试标题", content="测试正文"),
        )


@pytest.mark.asyncio
async def test_jianshu_desktop_bootstrap_keeps_editor_path_gate() -> None:
    class Page:
        url = "about:blank"

        async def goto(self, _url: str, **_kwargs) -> None:
            self.url = "https://www.jianshu.com/"

        async def wait_for_load_state(self, _state: str, **_kwargs) -> None:
            return None

        async def evaluate(self, script: str, _arg=None) -> str:
            if script == "location.href":
                return self.url
            return ""

    with pytest.raises(PlatformDownError) as failure:
        await _FIXED_PLATFORM_AGENTS["jianshu"].bootstrap_editor(
            Page(), JianshuPublisher(),
            Account(id=302, platform_code="jianshu"),
            Article(id=5760, title="测试标题", content="测试正文"),
        )
    assert failure.value.code.value == "platform_down"


@pytest.mark.parametrize(
    ("url", "expected"),
    [
        ("https://www.jianshu.com/writer#/notebooks/123/notes/456", "writer"),
        ("https://www.jianshu.com/writer/notebooks/123", "writer"),
        ("https://www.jianshu.com/sign_in?next=/writer", "login"),
        ("https://www.jianshu.com/", "public_home"),
        ("https://www.jianshu.com/p/slug", "other_page"),
        ("https://example.com/writer", "other_origin"),
    ],
)
def test_jianshu_desktop_route_class_omits_sensitive_url_parts(
    url: str, expected: str
) -> None:
    assert _desktop_writer_route_class(url) == expected


@pytest.mark.asyncio
async def test_baijiahao_bootstrap_uses_publisher_prebaseline_recovery() -> None:
    calls: list[int] = []

    class Page:
        url = "https://baijiahao.baidu.com/builder/rc/edit?type=news"
        _geo_desktop_account = Account(id=287, platform_code="baijiahao")
        _geo_desktop_article = Article(id=5567, title="测试", content="正文")

        async def goto(self, _url: str, **_kwargs) -> None:
            raise AssertionError("generic navigation must not bypass publisher recovery")

    class Publisher:
        async def desktop_prepare_editor(self, page: Page, account: Account) -> None:
            assert page.url.endswith("/edit?type=news")
            calls.append(account.id)

    await _FIXED_PLATFORM_AGENTS["baijiahao"].bootstrap_editor(Page(), Publisher())
    assert calls == [287]


def test_desktop_child_agent_modules_have_no_cloud_http_dependency() -> None:
    app_dir = Path(desktop_agents.__file__).resolve().parent
    sources = [app_dir / "desktop_agents.py"] + [
        app_dir / "publishers" / f"{platform_code}.py"
        for platform_code in sorted(_SUPPORTED - {"douyin_article"})
    ]
    forbidden_roots = {"httpx", "requests", "urllib3", "aiohttp"}

    for source in sources:
        tree = ast.parse(source.read_text(encoding="utf-8"), filename=str(source))
        imports: set[str] = set()
        for node in ast.walk(tree):
            if isinstance(node, ast.Import):
                imports.update(alias.name for alias in node.names)
            elif isinstance(node, ast.ImportFrom):
                imports.add(node.module or "")

        assert not {
            name for name in imports if name.split(".", 1)[0] in forbidden_roots
        }, f"{source.name} must not make HTTP calls"
        assert not {
            name
            for name in imports
            if name == "progress"
            or name.endswith(".progress")
            or name == "api"
            or name.startswith("api.")
            or ".api." in name
        }, f"{source.name} must not import cloud progress/API modules"


def test_fixed_publishers_skip_initial_navigation_after_verified_bootstrap() -> None:
    publishers_dir = Path(desktop_agents.__file__).resolve().parent / "publishers"
    for platform_code in sorted(_SUPPORTED - {"douyin_article"}):
        source = publishers_dir / f"{platform_code}.py"
        tree = ast.parse(source.read_text(encoding="utf-8"), filename=str(source))
        prepared_checks = [
            node
            for node in ast.walk(tree)
            if isinstance(node, ast.Call)
            and isinstance(node.func, ast.Name)
            and node.func.id == "desktop_editor_prepared"
            and len(node.args) == 1
            and isinstance(node.args[0], ast.Name)
            and node.args[0].id == "page"
        ]
        assert prepared_checks or "_geo_desktop_editor_prepared" in source.read_text(encoding="utf-8"), (
            f"{platform_code} must preserve the coordinator-verified editor "
            "instead of repeating its initial goto"
        )


@pytest.mark.asyncio
async def test_desktop_child_pipeline_has_strict_bootstrap_baseline_asset_publish_order(
    monkeypatch,
) -> None:
    calls: list[str] = []

    class Page:
        context = FakeContext([])
        closed = False

        async def add_init_script(self, _script: str) -> None:
            return None

        def is_closed(self) -> bool:
            return self.closed

        async def close(self) -> None:
            self.closed = True

    class Identity:
        page = Page()

        async def apply_cookies(self, _cookies) -> None:
            return None

        async def new_page(self) -> Page:
            return self.page

    class Pool:
        def __init__(self) -> None:
            self.lease = type("Lease", (), {"context": Identity()})()

        async def acquire(self, *_args, **_kwargs):
            return self.lease

        async def discard(self, _lease) -> None:
            return None

    class Publisher:
        editor_url = "https://mp.toutiao.com/profile_v4/graphic/publish"

    async def no_install(_self) -> None:
        return None

    async def bootstrap(_self, _page, _publisher) -> None:
        calls.append("navigation_bootstrap")

    async def establish(_self, gate) -> None:
        calls.append("preflight_baseline")
        gate._baseline_ready = True

    def validate_assets(_self, _raw, _article):
        assert _raw == []
        calls.append("asset_validation")
        return ()

    async def publish(_self, page, _request, _on_step, publisher=None):
        assert publisher is not None
        assert getattr(page, "_geo_desktop_editor_prepared") is True
        calls.append("platform_form_writes")
        return PublishResult(platform_post_id="dry-run")

    monkeypatch.setattr("app.desktop_agents._register_supported_publishers", lambda: None)
    monkeypatch.setattr("app.desktop_agents.registry.get", lambda _code: Publisher())
    monkeypatch.setattr(BrowserActionGate, "install", no_install)
    monkeypatch.setattr(PlatformPublisherAgent, "bootstrap_editor", bootstrap)
    monkeypatch.setattr(PreflightAgent, "establish_baseline", establish)
    monkeypatch.setattr(AssetAgent, "validate", validate_assets)
    monkeypatch.setattr(PlatformPublisherAgent, "publish", publish)
    async def complete_editor(_self: BrowserActionGate) -> tuple[bool, bool]:
        return True, True
    monkeypatch.setattr(BrowserActionGate, "_strict_editor_structure", complete_editor)
    monkeypatch.setattr("app.desktop_agents._validate_final_submit_ready", lambda *_args: asyncio.sleep(0))

    request = publish_request()
    agents = DesktopPublishAgents(pool=Pool())  # type: ignore[arg-type]
    await agents.start(
        {
            "sessionId": "strict-child-order",
            "platformCode": "toutiao",
            "dryRun": True,
            "account": request.account.model_dump(mode="json"),
            "article": request.article.model_dump(mode="json"),
            "assets": [],
        }
    )
    assert agents.session is not None and agents.session.task is not None
    await _ack_reviewed_toutiao_recheck(agents)
    await agents.session.task

    assert calls == [
        "navigation_bootstrap",
        "preflight_baseline",
        "asset_validation",
        "platform_form_writes",
    ]
    assert agents.session.status == "success"
    event_types = [event.event_type for event in agents.session.events]
    assert event_types.index("baseline_established") < event_types.index("publish_complete")


@pytest.mark.asyncio
@pytest.mark.parametrize("failed_phase", ["assets", "form_fill"])
async def test_generic_value_error_reports_fixed_desktop_phase(
    monkeypatch, failed_phase: str
) -> None:
    class Page:
        context = FakeContext([])

        async def add_init_script(self, _script: str) -> None:
            return None

        def is_closed(self) -> bool:
            return False

        async def close(self) -> None:
            return None

    class Identity:
        async def apply_cookies(self, _cookies) -> None:
            return None

        async def new_page(self) -> Page:
            return Page()

    class Pool:
        async def acquire(self, *_args, **_kwargs):
            return type("Lease", (), {"context": Identity()})()

        async def discard(self, _lease) -> None:
            return None

    class Publisher:
        editor_url = "https://mp.toutiao.com/profile_v4/graphic/publish"

    async def no_install(_self) -> None:
        return None

    async def bootstrap(_self, _page, _publisher) -> None:
        return None

    async def establish(_self, gate) -> None:
        gate._baseline_ready = True

    def validate_assets(_self, _raw, _article):
        if failed_phase == "assets":
            raise ValueError("sensitive asset path")
        return ()

    async def publish(_self, _page, _request, _on_step, publisher=None):
        raise ValueError("sensitive editor content")

    monkeypatch.setattr("app.desktop_agents._register_supported_publishers", lambda: None)
    monkeypatch.setattr("app.desktop_agents.registry.get", lambda _code: Publisher())
    monkeypatch.setattr(BrowserActionGate, "install", no_install)
    monkeypatch.setattr(PlatformPublisherAgent, "bootstrap_editor", bootstrap)
    monkeypatch.setattr(PreflightAgent, "establish_baseline", establish)
    monkeypatch.setattr(AssetAgent, "validate", validate_assets)
    monkeypatch.setattr(PlatformPublisherAgent, "publish", publish)

    request = publish_request()
    agents = DesktopPublishAgents(pool=Pool())  # type: ignore[arg-type]
    await agents.start({
        "sessionId": f"generic-{failed_phase}",
        "platformCode": "toutiao",
        "dryRun": True,
        "account": request.account.model_dump(mode="json"),
        "article": request.article.model_dump(mode="json"),
        "assets": [],
    })
    assert agents.session is not None and agents.session.task is not None
    await _ack_reviewed_toutiao_recheck(agents)
    await agents.session.task
    assert agents.session.status == "failed"
    assert agents.session.result is not None
    assert agents.session.result.error_code == "desktop_publish_failed"
    expected = (
        "桌面发布执行失败（ValueError；阶段：assets；原因：asset_error_unclassified）"
        if failed_phase == "assets"
        else "桌面发布执行失败（ValueError；阶段：form_fill）"
    )
    assert agents.session.result.error_detail == expected
    assert "sensitive" not in agents.session.result.error_detail


@pytest.mark.asyncio
async def test_baseline_failure_performs_zero_asset_or_form_writes(monkeypatch) -> None:
    calls: list[str] = []

    class Page:
        context = FakeContext([])
        closed = False

        async def add_init_script(self, _script: str) -> None:
            return None

        def is_closed(self) -> bool:
            return self.closed

        async def close(self) -> None:
            self.closed = True

    class Identity:
        page = Page()

        async def apply_cookies(self, _cookies) -> None:
            return None

        async def new_page(self) -> Page:
            return self.page

    class Pool:
        def __init__(self) -> None:
            self.lease = type("Lease", (), {"context": Identity()})()

        async def acquire(self, *_args, **_kwargs):
            return self.lease

        async def discard(self, _lease) -> None:
            return None

    class Publisher:
        editor_url = "https://mp.toutiao.com/profile_v4/graphic/publish"

    async def no_install(_self) -> None:
        return None

    async def bootstrap(_self, _page, _publisher) -> None:
        calls.append("navigation_bootstrap")

    async def reject_baseline(_self, _gate) -> None:
        calls.append("preflight_baseline")
        raise DesktopPublishFailure(
            "desktop_baseline_not_ready",
            "发布页正文不可读取，Agent 已保持暂停",
            "baseline_capture",
        )

    def forbidden_assets(*_args):
        calls.append("asset_validation")
        raise AssertionError("assets must not run before a valid baseline")

    async def forbidden_publish(*_args, **_kwargs):
        calls.append("platform_form_writes")
        raise AssertionError("form writes must not run before a valid baseline")

    monkeypatch.setattr("app.desktop_agents._register_supported_publishers", lambda: None)
    monkeypatch.setattr("app.desktop_agents.registry.get", lambda _code: Publisher())
    monkeypatch.setattr(BrowserActionGate, "install", no_install)
    monkeypatch.setattr(PlatformPublisherAgent, "bootstrap_editor", bootstrap)
    monkeypatch.setattr(PreflightAgent, "establish_baseline", reject_baseline)
    monkeypatch.setattr(AssetAgent, "validate", forbidden_assets)
    monkeypatch.setattr(PlatformPublisherAgent, "publish", forbidden_publish)

    request = publish_request()
    agents = DesktopPublishAgents(pool=Pool())  # type: ignore[arg-type]
    await agents.start(
        {
            "sessionId": "baseline-zero-writes",
            "platformCode": "toutiao",
            "dryRun": True,
            "account": request.account.model_dump(mode="json"),
            "article": request.article.model_dump(mode="json"),
            "assets": [],
        }
    )
    assert agents.session is not None and agents.session.task is not None
    await _ack_reviewed_toutiao_recheck(agents)
    await agents.session.task

    assert calls == ["navigation_bootstrap", "preflight_baseline"]
    assert agents.session.status == "failed"
    assert agents.session.result is not None
    assert agents.session.result.error_code == "desktop_baseline_not_ready"


@pytest.mark.asyncio
async def test_desktop_agents_allow_only_one_active_task() -> None:
    agents = DesktopPublishAgents(pool=object())
    agents.session = PublishSession("active-attempt", publish_request())
    with pytest.raises(ValueError, match="已有桌面发布任务"):
        await agents.start({"sessionId": "second-attempt", "platformCode": "toutiao"})


@pytest.mark.asyncio
@pytest.mark.parametrize("platform_code", ["toutiao", "eastmoney"])
async def test_agents_dry_run_flows_to_publish_opts_without_final_checkpoint(
    monkeypatch, platform_code: str
) -> None:
    observed: dict[str, object] = {}

    class Page:
        context = FakeContext([])
        closed = False

        async def add_init_script(self, _script: str) -> None:
            return None

        def is_closed(self) -> bool:
            return self.closed

        async def close(self) -> None:
            self.closed = True

    class Identity:
        def __init__(self) -> None:
            self.page = Page()

        async def apply_cookies(self, _cookies) -> None:
            return None

        async def new_page(self) -> Page:
            return self.page

    class Pool:
        def __init__(self) -> None:
            self.identity = Identity()

            class Slot:
                async def adapt_native_window(_self, page, *, strict=False) -> None:
                    assert strict is True
                    observed["adapted_page"] = page

            self.lease = type(
                "Lease", (), {"context": self.identity, "slot": Slot()}
            )()
            self.discarded = []

        async def acquire(self, *_args, **kwargs):
            observed["acquire_kwargs"] = kwargs
            return self.lease

        async def discard(self, lease) -> None:
            self.discarded.append(lease)

    class DryPublisher:
        async def publish(self, _page, _account, _article, opts, **_kwargs):
            observed["dry_run"] = opts.dry_run
            observed["desktop_execution"] = opts.desktop_execution
            observed["checkpoint_called"] = False
            return PublishResult(platform_post_id="dry-run")

    async def no_install(_self) -> None:
        return None

    async def no_bootstrap(*_args) -> None:
        return None

    async def baseline_ready(_self, gate) -> None:
        gate._baseline_ready = True

    monkeypatch.setattr("app.desktop_agents._register_supported_publishers", lambda: None)
    monkeypatch.setattr("app.desktop_agents.registry.get", lambda _code: DryPublisher())
    monkeypatch.setattr(BrowserActionGate, "install", no_install)
    monkeypatch.setattr(PlatformPublisherAgent, "bootstrap_editor", no_bootstrap)
    monkeypatch.setattr(PreflightAgent, "establish_baseline", baseline_ready)
    async def complete_editor(_self: BrowserActionGate) -> tuple[bool, bool]:
        return True, True
    monkeypatch.setattr(BrowserActionGate, "_strict_editor_structure", complete_editor)
    monkeypatch.setattr("app.desktop_agents._validate_final_submit_ready", lambda *_args: asyncio.sleep(0))
    async def fingerprint(_self, _page, _session) -> tuple[str, str]:
        observed["fingerprint_called"] = True
        return "f" * 64, "标题"
    monkeypatch.setattr(PreflightAgent, "fingerprint", fingerprint)
    pool = Pool()
    agents = DesktopPublishAgents(pool=pool)  # type: ignore[arg-type]
    request = publish_request()
    request.platform_code = platform_code
    request.account.platform_code = platform_code
    params = {
        "sessionId": "dry-run-e2e",
        "platformCode": platform_code,
        "dryRun": True,
        "account": request.account.model_dump(mode="json"),
        "article": request.article.model_dump(mode="json"),
        "assets": [],
    }
    await agents.start(params)
    assert agents.session is not None and agents.session.task is not None
    assert agents.session.human_control_mode == "parallel"
    if platform_code == "toutiao":
        await _ack_reviewed_toutiao_recheck(agents)
    await agents.session.task
    assert observed["dry_run"] is True
    assert observed["desktop_execution"] is True
    assert observed["acquire_kwargs"] == {"no_viewport": True}
    assert observed["adapted_page"] is pool.identity.page
    assert agents.session.status == "success"
    assert agents.session.checkpoint_requested is False
    assert observed.get("fingerprint_called", False) is (platform_code == "eastmoney")
    assert pool.discarded == [pool.lease]


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("platform_code", "raised_error", "expected_code", "expected_stage", "expected_detail", "expected_substage"),
    [
        ("toutiao", RuntimeError("selector changed"), "desktop_publish_failed", "platform_execution", "", ""),
        ("toutiao", PlatformDownError("private title detail"), "platform_down", "platform_execution", "", "title_input_unconfirmed"),
        (
            "toutiao",
            DesktopPublishFailure(
                "desktop_storage_baseline_failed",
                "无法校验平台账号本地登录态，Agent 已保持暂停",
                "baseline_capture",
            ),
            "desktop_storage_baseline_failed",
            "baseline_capture",
            "",
            "",
        ),
        (
            "zhihu",
            FormatRepairExhaustedError(
                "private page text https://secret.example",
                format_validation={"failure_stage": "readback.zhihu.text_mismatch"},
            ),
            "format_repair_exhausted",
            "readback.zhihu.text_mismatch",
            "知乎正文写入未完成，未点击发布（诊断：readback.zhihu.text_mismatch）",
            "",
        ),
        (
            "zhihu",
            FormatRepairExhaustedError(
                "private page text https://secret.example",
                format_validation={"failure_stage": "readback.zhihu.secret_account"},
            ),
            "format_repair_exhausted",
            "platform_execution",
            "知乎正文写入未完成，未点击发布",
            "",
        ),
    ],
)
async def test_desktop_runtime_failure_uses_retryable_local_code(
    monkeypatch,
    platform_code: str,
    raised_error: Exception,
    expected_code: str,
    expected_stage: str,
    expected_detail: str,
    expected_substage: str,
) -> None:
    class Page:
        context = FakeContext([])
        closed = False

        async def add_init_script(self, _script: str) -> None:
            return None

        def is_closed(self) -> bool:
            return self.closed

        async def close(self) -> None:
            self.closed = True

    class Identity:
        def __init__(self) -> None:
            self.page = Page()

        async def apply_cookies(self, _cookies) -> None:
            return None

        async def new_page(self) -> Page:
            return self.page

    class Pool:
        def __init__(self) -> None:
            self.identity = Identity()
            self.lease = type("Lease", (), {"context": self.identity})()

        async def acquire(self, *_args, **_kwargs):
            return self.lease

        async def discard(self, _lease) -> None:
            return None

    class FailingPublisher:
        async def publish(self, *_args, **_kwargs):
            if expected_substage:
                bk.mark_failure_substage(expected_substage)
            raise raised_error

    async def no_install(_self) -> None:
        return None

    async def no_bootstrap(*_args) -> None:
        return None

    async def baseline_ready(_self, gate) -> None:
        gate._baseline_ready = True

    monkeypatch.setattr("app.desktop_agents._register_supported_publishers", lambda: None)
    monkeypatch.setattr("app.desktop_agents.registry.get", lambda _code: FailingPublisher())
    monkeypatch.setattr(BrowserActionGate, "install", no_install)
    monkeypatch.setattr(PlatformPublisherAgent, "bootstrap_editor", no_bootstrap)
    monkeypatch.setattr(PreflightAgent, "establish_baseline", baseline_ready)

    request = publish_request()
    request.platform_code = platform_code
    request.account.platform_code = platform_code
    agents = DesktopPublishAgents(pool=Pool())  # type: ignore[arg-type]
    await agents.start(
        {
            "sessionId": "generic-pre-submit-failure",
            "platformCode": platform_code,
            "dryRun": True,
            "account": request.account.model_dump(mode="json"),
            "article": request.article.model_dump(mode="json"),
            "assets": [],
        }
    )
    assert agents.session is not None and agents.session.task is not None
    if platform_code == "toutiao":
        await _ack_reviewed_toutiao_recheck(agents)
    await agents.session.task

    assert agents.session.status == "failed"
    assert agents.session.checkpoint_confirmed is False
    assert agents.session.result is not None
    assert agents.session.result.error_code == expected_code
    if expected_detail:
        assert agents.session.result.error_detail == expected_detail
        assert "private" not in agents.session.result.error_detail
        assert "secret.example" not in agents.session.result.error_detail
        assert agents._status(agents.session, 0)["result"]["errorDetail"] == expected_detail
    failure_event = agents.session.events[-1]
    assert failure_event.event_type == "publish_failed"
    assert failure_event.payload["failureStage"] == expected_stage
    assert failure_event.payload["code"] == expected_code
    assert failure_event.payload.get("failureSubstage", "") == expected_substage
    if platform_code == "toutiao":
        assert bk.current_pre_submit_trace() is None


@pytest.mark.asyncio
async def test_checkpoint_payload_echoes_task_challenge(monkeypatch) -> None:
    class Page:
        context = FakeContext([])
        closed = False

        async def add_init_script(self, _script: str) -> None:
            return None

        def is_closed(self) -> bool:
            return self.closed

        async def close(self) -> None:
            self.closed = True

    class Identity:
        def __init__(self) -> None:
            self.page = Page()

        async def apply_cookies(self, _cookies) -> None:
            return None

        async def new_page(self) -> Page:
            return self.page

    class Pool:
        def __init__(self) -> None:
            self.identity = Identity()
            self.lease = type("Lease", (), {"context": self.identity})()

        async def acquire(self, *_args, **_kwargs):
            return self.lease

        async def discard(self, _lease) -> None:
            return None

    class Publisher:
        async def publish(self, _page, _account, _article, _opts, on_step=None):
            await on_step("最终提交", "final_submit_started")
            return PublishResult(
                platform_post_id="900009",
                url="https://www.toutiao.com/article/900009",
            )

    async def no_op(_self) -> None:
        return None

    async def token_zero(_self) -> int:
        return 0

    async def no_bootstrap(*_args) -> None:
        return None

    async def baseline_ready(_self, gate) -> None:
        gate._baseline_ready = True

    monkeypatch.setattr("app.desktop_agents._register_supported_publishers", lambda: None)
    monkeypatch.setattr("app.desktop_agents.registry.get", lambda _code: Publisher())
    monkeypatch.setattr(BrowserActionGate, "install", no_op)
    monkeypatch.setattr(BrowserActionGate, "wait_for_final_quiet_window", no_op)
    monkeypatch.setattr(BrowserActionGate, "validate_page", no_op)
    monkeypatch.setattr(BrowserActionGate, "final_countdown", token_zero)
    monkeypatch.setattr(PlatformPublisherAgent, "bootstrap_editor", no_bootstrap)
    monkeypatch.setattr(PreflightAgent, "establish_baseline", baseline_ready)
    monkeypatch.setattr("app.desktop_agents._validate_final_submit_ready", lambda *_args: asyncio.sleep(0))
    monkeypatch.setattr(
        "app.desktop_agents._content_snapshot",
        lambda *_args: asyncio.sleep(0, result=("f" * 64, "标题")),
    )
    monkeypatch.setattr(
        "app.desktop_agents._validate_auto_editor_content",
        lambda *_args: asyncio.sleep(0),
    )

    agents = DesktopPublishAgents(pool=Pool())  # type: ignore[arg-type]
    request = publish_request()
    await agents.start(
        {
            "sessionId": "checkpoint-challenge",
            "platformCode": "toutiao",
            "humanControlMode": "parallel",
            "taskChallenge": "opaque-challenge-9",
            "account": request.account.model_dump(mode="json"),
            "article": request.article.model_dump(mode="json"),
            "assets": [],
        }
    )
    assert agents.session is not None and agents.session.task is not None
    for _ in range(50):
        if agents.session.checkpoint_requested:
            break
        await asyncio.sleep(0)
    event = next(e for e in agents.session.events if e.event_type == "checkpoint_request")
    assert event.payload["taskChallenge"] == "opaque-challenge-9"
    assert event.payload["articleId"] == 9
    assert event.payload["contentFingerprint"] == "f" * 64
    assert event.payload["submittedTitle"] == "标题"
    assert event.payload["submitInitiator"] == "agent"
    await agents.checkpoint_ack("checkpoint-challenge")
    await agents.session.task
    assert agents.session.status == "success"


@pytest.mark.asyncio
@pytest.mark.parametrize("change_after_checkpoint", [False, True])
async def test_manual_final_intent_skips_countdown_and_labels_single_checkpoint(
    monkeypatch,
    change_after_checkpoint: bool,
) -> None:
    publisher_ready = asyncio.Event()
    publisher_continue = asyncio.Event()

    class Page:
        context = FakeContext([])
        closed = False

        async def add_init_script(self, _script: str) -> None:
            return None

        def is_closed(self) -> bool:
            return self.closed

        async def close(self) -> None:
            self.closed = True

    class Identity:
        page = Page()

        async def apply_cookies(self, _cookies) -> None:
            return None

        async def new_page(self) -> Page:
            return self.page

    class Pool:
        def __init__(self) -> None:
            self.identity = Identity()
            self.lease = type("Lease", (), {"context": self.identity})()

        async def acquire(self, *_args, **_kwargs):
            return self.lease

        async def discard(self, _lease) -> None:
            return None

    class Publisher:
        async def publish(self, _page, _account, _article, _opts, on_step=None):
            publisher_ready.set()
            await publisher_continue.wait()
            await on_step("最终提交", "final_submit_started")
            return PublishResult(
                platform_post_id="900010",
                url="https://www.toutiao.com/article/900010",
            )

    async def no_op(_self) -> None:
        return None

    async def countdown_must_not_run(_self) -> int:
        raise AssertionError("manual final intent must skip automatic countdown")

    async def validate_manual_target(_self, token: str) -> str:
        assert token == "a" * 32
        return f'[data-geo-manual-submit-target="{token}"]'

    async def no_bootstrap(*_args) -> None:
        return None

    async def baseline_ready(_self, gate) -> None:
        gate._baseline_ready = True

    monkeypatch.setattr("app.desktop_agents._register_supported_publishers", lambda: None)
    monkeypatch.setattr("app.desktop_agents.registry.get", lambda _code: Publisher())
    monkeypatch.setattr(BrowserActionGate, "install", no_op)
    monkeypatch.setattr(BrowserActionGate, "validate_page", no_op)
    monkeypatch.setattr(BrowserActionGate, "final_countdown", countdown_must_not_run)
    monkeypatch.setattr(
        BrowserActionGate,
        "validate_manual_submit_target",
        validate_manual_target,
    )
    monkeypatch.setattr(PlatformPublisherAgent, "bootstrap_editor", no_bootstrap)
    monkeypatch.setattr(PreflightAgent, "establish_baseline", baseline_ready)
    monkeypatch.setattr(
        "app.desktop_agents._content_snapshot",
        lambda *_args: asyncio.sleep(0, result=("m" * 64, "人工修改后的标题")),
    )
    monkeypatch.setattr(
        "app.desktop_agents._validate_final_submit_ready", lambda *_args: asyncio.sleep(0)
    )

    agents = DesktopPublishAgents(pool=Pool())  # type: ignore[arg-type]
    request = publish_request()
    await agents.start(
        {
            "sessionId": "manual-checkpoint",
            "platformCode": "toutiao",
            "taskChallenge": "manual-challenge",
            "account": request.account.model_dump(mode="json"),
            "article": request.article.model_dump(mode="json"),
            "assets": [],
        }
    )
    await publisher_ready.wait()
    assert agents.session is not None and agents.session.gate is not None
    publisher_continue.set()
    for _ in range(100):
        if any(e.event_type == "manual_submit_waiting" for e in agents.session.events):
            break
        await asyncio.sleep(0)
    assert any(e.event_type == "manual_submit_waiting" for e in agents.session.events)
    agents.session.gate.note_human_activity(
        {
            "type": "manual_submit_requested",
            "sourceEvent": "pointerdown",
            "targetToken": "a" * 32,
            "generation": 1,
        }
    )
    for _ in range(50):
        if agents.session.checkpoint_requested:
            break
        await asyncio.sleep(0)
    checkpoints = [e for e in agents.session.events if e.event_type == "checkpoint_request"]
    assert len(checkpoints) == 1
    assert checkpoints[0].payload["submitInitiator"] == "human"
    await agents.checkpoint_ack("manual-checkpoint")
    if change_after_checkpoint:
        agents.session.gate.note_human_activity(
            {"type": "keydown", "generation": 2}
        )
    assert agents.session.task is not None
    await agents.session.task
    assert agents.session.status == ("unknown" if change_after_checkpoint else "success")
    assert len(
        [e for e in agents.session.events if e.event_type == "checkpoint_request"]
    ) == 1
    if change_after_checkpoint:
        assert agents.session.result is not None
        assert agents.session.result.error_code == "submit_result_unknown"
        assert agents.session.events[-1].event_type == "publish_failed"
        assert agents.session.events[-1].payload["code"] == "submit_result_unknown"
        assert agents.session.events[-1].payload["postSubmitCause"] == "authorization_invalidated"
        assert agents.session.events[-1].payload["postSubmitRequestState"] == "unavailable"


@pytest.mark.asyncio
@pytest.mark.parametrize("platform_code", ("csdn", "toutiao"))
async def test_manual_final_mode_waits_for_fresh_human_intent_before_one_checkpoint(
    monkeypatch, platform_code: str
) -> None:
    final_clicks = 0

    class Page:
        context = FakeContext([])
        closed = False

        async def add_init_script(self, _script: str) -> None:
            return None

        def is_closed(self) -> bool:
            return self.closed

        async def close(self) -> None:
            self.closed = True

    class Identity:
        page = Page()

        async def apply_cookies(self, _cookies) -> None:
            return None

        async def new_page(self) -> Page:
            return self.page

    class Pool:
        def __init__(self) -> None:
            self.identity = Identity()
            self.lease = type("Lease", (), {"context": self.identity})()

        async def acquire(self, *_args, **_kwargs):
            return self.lease

        async def discard(self, _lease) -> None:
            return None

    class Publisher:
        async def publish(self, _page, _account, _article, _opts, on_step=None):
            nonlocal final_clicks
            await on_step("最终提交", "final_submit_started")
            final_clicks += 1
            return PublishResult(
                platform_post_id="900010",
                url=(
                    "https://blog.csdn.net/local/article/details/900010"
                    if platform_code == "csdn"
                    else "https://www.toutiao.com/article/900010"
                ),
            )

    async def no_op(*_args, **_kwargs) -> None:
        return None

    async def auto_path_forbidden(_self) -> None:
        raise AssertionError("manual_final must not use the automatic final path")

    async def baseline_ready(_self, gate) -> None:
        gate._baseline_ready = True

    async def validate_manual_target(_self, token: str) -> str:
        assert token == "a" * 32
        return f'[data-geo-manual-submit-target="{token}"]'

    monkeypatch.setattr("app.desktop_agents._register_supported_publishers", lambda: None)
    monkeypatch.setattr("app.desktop_agents.registry.get", lambda _code: Publisher())
    monkeypatch.setattr(BrowserActionGate, "install", no_op)
    monkeypatch.setattr(BrowserActionGate, "validate_page", no_op)
    monkeypatch.setattr(BrowserActionGate, "wait_for_final_quiet_window", auto_path_forbidden)
    monkeypatch.setattr(BrowserActionGate, "final_countdown", auto_path_forbidden)
    monkeypatch.setattr(BrowserActionGate, "validate_manual_submit_target", validate_manual_target)
    monkeypatch.setattr(PlatformPublisherAgent, "bootstrap_editor", no_op)
    monkeypatch.setattr(PreflightAgent, "establish_baseline", baseline_ready)
    monkeypatch.setattr(
        "app.desktop_agents._content_snapshot",
        lambda *_args: asyncio.sleep(0, result=("m" * 64, "人工确认的标题")),
    )
    monkeypatch.setattr("app.desktop_agents._validate_final_submit_ready", no_op)

    agents = DesktopPublishAgents(pool=Pool())  # type: ignore[arg-type]
    request = publish_request()
    request.platform_code = platform_code
    request.account.platform_code = platform_code
    await agents.start(
        {
            "sessionId": f"manual-final-{platform_code}",
            "platformCode": platform_code,
            "humanControlMode": "manual_final",
            "taskChallenge": "manual-final-challenge",
            "account": request.account.model_dump(mode="json"),
            "article": request.article.model_dump(mode="json"),
            "assets": [],
        }
    )
    assert agents.session is not None
    for _ in range(100):
        if any(e.event_type == "manual_submit_waiting" for e in agents.session.events):
            break
        await asyncio.sleep(0)
    waiting_status = await agents.status(f"manual-final-{platform_code}")
    assert waiting_status["status"] == "running"
    assert waiting_status["controlMode"] == "manual_final_waiting"
    assert waiting_status["currentStep"] == "等待人工点击平台最终发布按钮"
    assert [e.event_type for e in agents.session.events].count("manual_submit_waiting") == 1
    assert waiting_status["checkpointRequested"] is False
    assert final_clicks == 0
    await asyncio.sleep(0.02)
    assert not agents.session.checkpoint_requested
    assert final_clicks == 0
    with pytest.raises(ValueError, match="未请求最终提交检查点"):
        await agents.checkpoint_ack(f"manual-final-{platform_code}")

    assert agents.session.gate is not None
    agents.session.gate.note_human_activity(
        {"type": "manual_submit_requested", "sourceEvent": "click", "generation": 1}
    )
    assert not agents.session.manual_submit_event.is_set()
    assert not agents.session.checkpoint_requested
    agents.session.gate.note_human_activity(
        {
            "type": "manual_submit_requested",
            "sourceEvent": "pointerdown",
            "targetToken": "a" * 32,
            "generation": 2,
        }
    )
    for _ in range(100):
        if agents.session.checkpoint_requested:
            break
        await asyncio.sleep(0)
    checkpoints = [e for e in agents.session.events if e.event_type == "checkpoint_request"]
    assert len(checkpoints) == 1
    assert checkpoints[0].payload["submitInitiator"] == "human"
    waiting = next(e for e in agents.session.events if e.event_type == "manual_submit_waiting")
    intent = next(e for e in agents.session.events if e.event_type == "manual_submit_requested")
    assert waiting.sequence < intent.sequence < checkpoints[0].sequence
    assert final_clicks == 0
    await agents.checkpoint_ack(f"manual-final-{platform_code}")
    assert agents.session.task is not None
    await agents.session.task
    assert agents.session.status == "success"
    assert final_clicks == 1
    assert [e.event_type for e in agents.session.events].count("checkpoint_request") == 1


@pytest.mark.asyncio
async def test_zhihu_route_change_before_manual_wait_fails_without_final_click(
    monkeypatch,
) -> None:
    final_clicks = 0

    class Page:
        context = FakeContext([])
        url = "https://zhuanlan.zhihu.com/write"
        closed = False

        async def add_init_script(self, _script: str) -> None:
            return None

        def is_closed(self) -> bool:
            return self.closed

        async def close(self) -> None:
            self.closed = True

    class Identity:
        page = Page()

        async def apply_cookies(self, _cookies) -> None:
            return None

        async def new_page(self) -> Page:
            return self.page

    class Pool:
        def __init__(self) -> None:
            self.identity = Identity()
            self.lease = type("Lease", (), {"context": self.identity})()

        async def acquire(self, *_args, **_kwargs):
            return self.lease

        async def discard(self, _lease) -> None:
            return None

    class Publisher:
        async def publish(self, page, _account, _article, _opts, on_step=None):
            nonlocal final_clicks
            assert agents.session is not None and agents.session.page is not None
            agents.session.page.url = "https://zhuanlan.zhihu.com/p/12345?private=never-log"
            await on_step("提交知乎最终发布", "final_submit_started")
            final_clicks += 1
            return PublishResult(platform_post_id="12345")

    async def no_op(*_args, **_kwargs) -> None:
        return None

    def no_op_sync(*_args, **_kwargs) -> None:
        return None

    async def baseline_ready(_self, gate) -> None:
        gate._baseline_ready = True
        gate._baseline_reason = "ready"
        gate._baseline_url = "https://zhuanlan.zhihu.com/write"

    monkeypatch.setattr("app.desktop_agents.registry.get", lambda _code: Publisher())
    monkeypatch.setattr(BrowserActionGate, "install", no_op)
    monkeypatch.setattr(PlatformPublisherAgent, "bootstrap_editor", no_op)
    monkeypatch.setattr(PreflightAgent, "validate_request", no_op_sync)
    monkeypatch.setattr(PreflightAgent, "establish_baseline", baseline_ready)

    agents = DesktopPublishAgents(pool=Pool())  # type: ignore[arg-type]
    request = publish_request()
    request.platform_code = "zhihu"
    request.account.platform_code = "zhihu"
    request.account.cookies.domain = "https://www.zhihu.com/"
    await agents.start({
        "sessionId": "zhihu-pre-wait-route",
        "platformCode": "zhihu",
        "humanControlMode": "manual_final",
        "taskChallenge": "zhihu-pre-wait-challenge",
        "account": request.account.model_dump(mode="json"),
        "article": request.article.model_dump(mode="json"),
        "assets": [],
    })
    assert agents.session is not None and agents.session.task is not None
    await agents.session.task
    assert agents.session.status == "failed"
    assert agents.session.result is not None
    assert agents.session.result.error_code == "desktop_baseline_not_ready"
    assert final_clicks == 0
    assert not agents.session.checkpoint_requested
    assert not agents.session.final_submit_dispatched
    assert not any(e.event_type == "manual_submit_waiting" for e in agents.session.events)
    diagnostic = next(
        e.payload for e in agents.session.events if e.event_type == "baseline_diagnostic"
    )
    assert diagnostic == {
        "reasonCode": "wrong_path",
        "zhihuWrongPath": {
            "routeClass": "article_public", "capturePhase": "before_manual_wait",
        },
    }
    assert "never-log" not in repr(diagnostic)


@pytest.mark.asyncio
async def test_manual_final_ignores_stale_or_unverified_submit_intent() -> None:
    request = publish_request()
    session = PublishSession(
        "manual-intent-boundary", request, human_control_mode="manual_final"
    )
    page = GatePage()
    gate = BrowserActionGate(session, page, request.account)
    await gate.install()

    payload = {
        "type": "manual_submit_requested",
        "sourceEvent": "pointerdown",
        "targetToken": "a" * 32,
        "generation": 1,
    }
    gate.note_human_activity(payload)
    assert not session.manual_submit_event.is_set()
    assert not any(e.event_type == "manual_submit_requested" for e in session.events)

    session.emit(
        "PublishCoordinator",
        "manual_submit_waiting",
        "manual_final_waiting",
        "等待人工点击平台最终发布按钮",
        88,
    )
    binding = page.context.bindings["__geoHumanActivity"]
    await binding({"page": page}, payload)
    await binding({"page": object()}, {**payload, "guardNonce": gate._human_guard_nonce})
    assert not session.manual_submit_event.is_set()

    await binding({"page": page}, {**payload, "guardNonce": gate._human_guard_nonce})
    assert session.manual_submit_event.is_set()
    assert [e.event_type for e in session.events].count("manual_submit_requested") == 1


@pytest.mark.asyncio
async def test_manual_final_intent_can_be_requested_again_after_precheckpoint_invalidation() -> None:
    request = publish_request()
    page = GatePage()
    session = PublishSession("post-checkpoint-change", request)
    gate = BrowserActionGate(session, page, request.account)
    session.gate = gate
    gate.note_human_activity(
        {
            "type": "manual_submit_requested",
            "sourceEvent": "click",
            "targetToken": "a" * 32,
            "generation": 1,
        }
    )

    # A fresh manual request remains observable after a pre-checkpoint one is
    # invalidated; JS only deduplicates events in one short pointer gesture.
    session.manual_submit_requested = False
    session.manual_submit_event.clear()
    gate.note_human_activity(
        {
            "type": "manual_submit_requested",
            "sourceEvent": "click",
            "targetToken": "b" * 32,
            "generation": 2,
        }
    )
    assert session.manual_submit_requested is True
    assert session.manual_submit_event.is_set()
    assert len([e for e in session.events if e.event_type == "manual_submit_requested"]) == 2


@pytest.mark.asyncio
async def test_manual_submit_authorization_is_bound_to_the_exact_clicked_button() -> None:
    token = "c" * 32
    selector = f'[data-geo-manual-submit-target="{token}"]'

    class TwoButtonPage(GatePage):
        def locator(self, requested: str) -> FakeLocator:
            if requested == selector:
                # Only the button clicked by the person receives this token;
                # another visible final-looking button remains unmarked.
                return FakeLocator("人工选择的发布按钮", "button")
            return super().locator(requested)

    class FinalButton:
        def __init__(self, css_selector: str, is_manual_target: bool) -> None:
            self._selector = css_selector
            self.is_manual_target = is_manual_target

        async def evaluate(self, _script: str, expected_selector: str) -> bool:
            assert expected_selector == selector
            return self.is_manual_target

    page = TwoButtonPage()
    session = PublishSession("two-final-buttons", publish_request())
    gate = BrowserActionGate(session, page, session.request.account)
    session.gate = gate

    assert await gate.validate_manual_submit_target(token) == selector

    # A platform publisher resolving a different final-looking button cannot
    # consume the human checkpoint authorization.
    gate.arm_final_submit(gate.human_generation, manual_target_selector=selector)
    with pytest.raises(RuntimeError, match="人工选择不一致"):
        await gate.before_write("click", (), FinalButton("#secondary-publish", False))

    # Resolving the exact element selected by the person is permitted once.
    gate.arm_final_submit(gate.human_generation, manual_target_selector=selector)
    await gate.before_write("click", (), FinalButton("#primary-publish", True))
    page.final_consumed = True

    async def no_capture(*_args: object, **_kwargs: object) -> bool:
        return True

    gate._baseline_ready = True
    gate._capture_baseline = no_capture  # type: ignore[method-assign]
    await gate.after_write()
    assert gate._manual_final_target_selector == ""


@pytest.mark.asyncio
async def test_human_invalidated_publisher_stack_stays_paused_until_cancelled() -> None:
    session = PublishSession("manual-invalidated", publish_request())
    blocked = asyncio.create_task(_hold_for_manual_recovery(session))
    await asyncio.sleep(0)
    assert session.status == "paused"
    assert session.control_mode == "paused"
    assert session.events[-1].event_type == "resume_blocked"
    assert session.events[-1].payload == {"reasonCode": "manual_page_invalidated"}
    assert not blocked.done()

    blocked.cancel()
    await blocked
    assert session.status == "cancelled"
    assert session.events[-1].event_type == "publish_cancelled"


def test_human_activity_runs_in_parallel_and_coalesces_cloud_events() -> None:
    request = publish_request()
    session = PublishSession("manual-coalesce", request)
    session.emit("toutiaoPublisherAgent", "agent_step", "agent", "填写正文", 44)
    gate = BrowserActionGate(session, GatePage(), request.account)

    gate.note_human_activity({"type": "keydown"})
    gate.note_human_activity({"type": "input"})

    assert gate.human_generation == 2
    assert gate.last_human_at == 0.0
    assert session.human_intervened is True
    assert session.control_mode == "agent"
    assert session.current_agent == "toutiaoPublisherAgent"
    assert session.current_step == "填写正文"
    assert session.progress_percent == 44
    assert [event.event_type for event in session.events] == ["agent_step", "human_activity"]
    assert session.events[-1].agent_name == "toutiaoPublisherAgent"

    gate.last_human_event_at -= _HUMAN_EVENT_SYNC_INTERVAL_S + 0.1
    gate.note_human_activity({"type": "wheel"})
    assert gate.human_generation == 3
    assert [event.event_type for event in session.events] == [
        "agent_step",
        "human_activity",
        "human_activity",
    ]


@pytest.mark.asyncio
async def test_parallel_human_input_does_not_delay_next_agent_write() -> None:
    request = publish_request()
    session = PublishSession("manual-parallel-write", request)
    gate = BrowserActionGate(session, GatePage(), request.account)

    gate.note_human_activity({"type": "click"})
    await asyncio.wait_for(gate.before_write("fill"), timeout=0.1)
    await gate.after_write()

    assert gate.last_human_at == 0.0
    assert session.control_mode == "agent"


def test_agent_atomic_event_spillover_is_not_reported_as_human() -> None:
    request = publish_request()
    session = PublishSession("agent-event-spillover", request)
    gate = BrowserActionGate(session, GatePage(), request.account)

    gate.agent_writing = True
    gate._current_action_name = "click"
    gate.note_human_activity({"type": "click"})
    gate.note_human_activity({"type": "change"})

    assert gate.human_generation == 0
    assert session.human_intervened is False
    assert session.events == []

    gate.agent_writing = False
    gate._current_action_name = ""
    gate._last_agent_action_name = "click"
    gate._last_agent_action_final = False
    gate.last_agent_write_at = time.monotonic()
    gate.note_human_activity({"type": "click"})
    assert gate.human_generation == 0

    gate.last_agent_write_at -= 0.06
    gate.note_human_activity({"type": "click"})
    assert gate.human_generation == 1
    assert session.human_intervened is True


def test_final_agent_write_never_uses_event_spillover_grace() -> None:
    request = publish_request()
    session = PublishSession("final-event-spillover", request)
    gate = BrowserActionGate(session, GatePage(), request.account)
    gate.agent_writing = True
    gate._current_action_name = "click"
    gate._current_final_write = True

    gate.note_human_activity({"type": "click"})

    assert gate.human_generation == 1
    assert session.human_intervened is True


def test_legacy_pause_mode_still_revokes_agent_writes() -> None:
    request = publish_request()
    session = PublishSession("manual-pause-mode", request, human_control_mode="pause")
    gate = BrowserActionGate(session, GatePage(), request.account)

    gate.note_human_activity({"type": "keydown"})

    assert gate.last_human_at > 0
    assert session.control_mode == "human_active"


@pytest.mark.asyncio
async def test_human_idle_recovers_during_read_only_publisher_wait() -> None:
    request = publish_request()
    session = PublishSession("manual-read-only-recovery", request, human_control_mode="pause")
    gate = BrowserActionGate(session, GatePage(), request.account)
    baseline_captured = asyncio.Event()

    async def validate_page() -> None:
        return None

    async def capture_baseline(*_args: object, **_kwargs: object) -> bool:
        baseline_captured.set()
        return True

    gate.validate_page = validate_page  # type: ignore[method-assign]
    gate._capture_baseline = capture_baseline  # type: ignore[method-assign]
    gate.note_human_activity({"type": "keydown"})
    # Avoid a real 15-second wait while exercising the independent watcher.
    gate.last_human_at = time.monotonic() - 15.1

    await asyncio.wait_for(baseline_captured.wait(), timeout=1.0)

    assert gate.last_human_at == 0.0
    assert session.control_mode == "agent"
    assert [event.event_type for event in session.events] == [
        "human_activity",
        "resume_validating",
        "agent_resumed",
    ]
    await gate.close()


@pytest.mark.asyncio
async def test_failed_idle_recovery_waits_for_new_human_correction() -> None:
    request = publish_request()
    session = PublishSession("manual-blocked-recovery", request, human_control_mode="pause")
    gate = BrowserActionGate(session, GatePage(), request.account)
    blocked = asyncio.Event()
    resumed = asyncio.Event()
    validation_attempts = 0
    allow_recovery = False

    async def validate_page() -> None:
        nonlocal validation_attempts
        validation_attempts += 1
        if not allow_recovery:
            blocked.set()
            raise RuntimeError("页面仍需人工处理")

    async def capture_baseline(*_args: object, **_kwargs: object) -> bool:
        resumed.set()
        return True

    gate.validate_page = validate_page  # type: ignore[method-assign]
    gate._capture_baseline = capture_baseline  # type: ignore[method-assign]
    gate.note_human_activity({"type": "keydown"})
    gate.last_human_at = time.monotonic() - 15.1

    await asyncio.wait_for(blocked.wait(), timeout=1.0)
    await asyncio.sleep(0.05)
    assert validation_attempts == 1
    assert session.control_mode == "paused"
    assert gate.last_human_at > 0

    # A new trusted action represents the person's correction and starts one
    # fresh quiet window; the watcher must not poll invalid state on its own.
    allow_recovery = True
    gate.note_human_activity({"type": "input"})
    gate.last_human_at = time.monotonic() - 15.1
    await asyncio.wait_for(resumed.wait(), timeout=1.0)

    assert validation_attempts == 2
    assert gate.last_human_at == 0.0
    assert session.control_mode == "agent"
    assert session.events[-1].event_type == "agent_resumed"
    await gate.close()


@pytest.mark.asyncio
async def test_publish_status_uses_explicit_camel_case_event_protocol() -> None:
    request = publish_request()
    session = PublishSession("attempt-protocol", request)
    session.emit("PreflightAgent", "agent_step", "agent", "检查账号", 7, {"ok": True})
    session.result = PublishResult(
        url="https://example.test/post/7",
        preview_url="https://example.test/preview/7",
        platform_post_id="post-7",
        published_at="2026-10-08T10:20:30Z",
        error_detail="",
    )
    agents = DesktopPublishAgents(pool=object())
    agents.session = session
    status = await agents.status("attempt-protocol")
    event = status["events"][0]
    assert event["agentName"] == "PreflightAgent"
    assert event["eventType"] == "agent_step"
    assert event["controlMode"] == "agent"
    assert event["currentStep"] == "检查账号"
    assert event["progressPercent"] == 7
    assert event["payload"] == {"ok": True}
    assert event["occurredAt"].endswith("Z")
    assert "agent_name" not in event
    assert status["result"] == {
        "url": "https://example.test/post/7",
        "previewUrl": "https://example.test/preview/7",
        "platformPostId": "post-7",
        "submissionReceipt": "",
        "publishedAt": "2026-10-08T10:20:30Z",
        "errorCode": "",
        "errorDetail": "",
    }
    assert "platform_post_id" not in status["result"]


def test_preflight_rejects_account_platform_mismatch() -> None:
    request = publish_request()
    request.account.platform_code = "csdn"
    with pytest.raises(ValueError, match="平台与账号平台不一致"):
        _preflight_request(request)


def test_preflight_rejects_scheduled_desktop_task_before_any_browser_action() -> None:
    request = publish_request()
    request.opts.schedule_at = "2026-10-14T10:00:00+08:00"
    with pytest.raises(ValueError, match="不支持预约排期"):
        _preflight_request(request)


def test_desktop_status_message_redacts_urls_and_credentials() -> None:
    message = _safe_status_message(
        "打开 https://user:pass@proxy.example/path?token=secret 失败；cookie=session-value",
        "fallback",
    )
    assert "proxy.example" not in message
    assert "secret" not in message
    assert "session-value" not in message
    assert "<redacted-url>" in message


def test_generic_desktop_error_type_uses_static_allowlist() -> None:
    class SensitiveAccountException(Exception):
        pass

    assert desktop_agents._generic_failure_message(  # noqa: SLF001
        SensitiveAccountException("secret"), "bootstrap"
    ) == "桌面发布执行失败（OtherError；阶段：bootstrap）"
    assert desktop_agents._generic_failure_message(  # noqa: SLF001
        ValueError("secret"), "sensitive-account-name"
    ) == "桌面发布执行失败（ValueError；阶段：unknown）"


def test_asset_agent_verifies_manifest_sha_and_isolated_files(tmp_path) -> None:
    image = tmp_path / "cover.png"
    image.write_bytes(b"valid-image-placeholder")
    digest = hashlib.sha256(image.read_bytes()).hexdigest()
    article = Article(id=9, title="标题", content="正文", cover_local_path=str(image))
    manifest = [{"id": "cover", "path": str(image), "sha256": digest, "size": image.stat().st_size}]
    _validate_local_assets(manifest, article)

    manifest[0]["sha256"] = "0" * 64
    with pytest.raises(ValueError, match="SHA-256"):
        _validate_local_assets(manifest, article)


@pytest.mark.parametrize(
    ("raw_error", "reason"),
    list(desktop_agents._ASSET_FAILURE_REASONS.items()),  # noqa: SLF001
)
def test_asset_failure_reason_is_fixed_and_redacted(raw_error: str, reason: str) -> None:
    message = desktop_agents._generic_failure_message(  # noqa: SLF001
        ValueError(raw_error), "assets"
    )
    assert message == f"桌面发布执行失败（ValueError；阶段：assets；原因：{reason}）"
    assert desktop_agents._generic_failure_message(  # noqa: SLF001
        ValueError("/private/secret/file.png cookie=value"), "assets"
    ) == "桌面发布执行失败（ValueError；阶段：assets；原因：asset_error_unclassified）"


def test_asset_agent_invalid_size_field_uses_fixed_reason(tmp_path) -> None:
    image = tmp_path / "cover.png"
    image.write_bytes(b"valid-image-placeholder")
    article = Article(id=9, title="标题", content="正文", cover_local_path=str(image))
    manifest = [{"id": "cover", "path": str(image), "size": "secret-size", "sha256": "0" * 64}]
    with pytest.raises(ValueError, match="素材文件大小字段无效") as failure:
        _validate_local_assets(manifest, article)
    assert "asset_size_field_invalid" in desktop_agents._generic_failure_message(  # noqa: SLF001
        failure.value, "assets"
    )


def test_asset_agent_reports_removed_staged_cover_without_path(tmp_path) -> None:
    image = tmp_path / "sensitive-cover.png"
    image.write_bytes(b"valid-image-placeholder")
    article = Article(id=9, title="标题", content="正文", cover_local_path=str(image))
    manifest = [{
        "id": "cover", "path": str(image), "size": image.stat().st_size,
        "sha256": hashlib.sha256(image.read_bytes()).hexdigest(),
    }]
    image.unlink()
    with pytest.raises(ValueError, match="素材文件不存在") as failure:
        _validate_local_assets(manifest, article)
    message = desktop_agents._generic_failure_message(failure.value, "assets")  # noqa: SLF001
    assert message.endswith("原因：asset_missing）")
    assert str(tmp_path) not in message


def test_asset_agent_rejects_symlink(tmp_path) -> None:
    image = tmp_path / "cover.png"
    image.write_bytes(b"valid-image-placeholder")
    link = tmp_path / "linked.png"
    try:
        os.symlink(image, link)
    except (OSError, NotImplementedError):
        pytest.skip("当前平台不支持测试符号链接")
    article = Article(id=9, title="标题", content="正文", cover_local_path=str(link))
    manifest = [{
        "id": "cover",
        "path": str(link),
        "sha256": hashlib.sha256(image.read_bytes()).hexdigest(),
        "size": image.stat().st_size,
    }]
    with pytest.raises(ValueError, match="符号链接"):
        _validate_local_assets(manifest, article)


@pytest.mark.asyncio
async def test_asset_sha_is_rechecked_immediately_before_upload(tmp_path) -> None:
    image = tmp_path / "cover.png"
    image.write_bytes(b"first-version")
    article = Article(id=9, title="标题", content="正文", cover_local_path=str(image))
    manifest = [{
        "id": "cover",
        "path": str(image),
        "sha256": hashlib.sha256(image.read_bytes()).hexdigest(),
        "size": image.stat().st_size,
    }]
    request = publish_request()
    request.article = article
    session = PublishSession(
        "asset-toctou", request, asset_manifest=_validate_local_assets(manifest, article)
    )
    gate = BrowserActionGate(session, GatePage(), request.account)
    image.write_bytes(b"other-version")

    with pytest.raises(ValueError, match="SHA-256"):
        await gate.before_write("set_input_files", (str(image),))
    assert not gate._write_lock.locked()


@pytest.mark.asyncio
async def test_content_fingerprint_binds_verified_manifest_and_visible_media() -> None:
    page = FakePage(
        {
            'textarea[placeholder*="标题"]': ("标题", "textarea"),
            '.ProseMirror[contenteditable="true"]': ("正文", "div"),
        }
    )
    original_evaluate = page.evaluate

    async def evaluate(script: str, *args: object) -> object:
        if "document.querySelectorAll('img,[role=\"img\"]" in script:
            return [{"index": 0, "tag": "img", "src": "blob:cover-a", "width": 100, "height": 80}]
        return await original_evaluate(script, *args)

    page.evaluate = evaluate  # type: ignore[method-assign]
    manifest = ({"id": "cover", "sha256": "a" * 64, "size": 12, "path": "/hidden/a"},)
    first = await _content_fingerprint(page, "toutiao", 9, manifest)
    changed = ({"id": "cover", "sha256": "b" * 64, "size": 12, "path": "/hidden/a"},)
    assert await _content_fingerprint(page, "toutiao", 9, changed) != first


@pytest.mark.asyncio
async def test_resume_validation_rejects_url_cookie_and_structure_changes() -> None:
    request = publish_request()

    page = GatePage()
    gate = BrowserActionGate(PublishSession("attempt-url", request), page, request.account)
    await gate._capture_baseline()
    page.url = "https://mp.toutiao.com/profile_v4/graphic/publish?article=other"
    with pytest.raises(RuntimeError, match="发布页地址"):
        await gate.validate_page()

    page = GatePage()
    gate = BrowserActionGate(PublishSession("attempt-cookie", request), page, request.account)
    await gate._capture_baseline()
    page.context.cookie_rows[0]["value"] = "account-b"
    with pytest.raises(RuntimeError, match="账号登录态"):
        await gate.validate_page()

    page = GatePage()
    gate = BrowserActionGate(PublishSession("attempt-structure", request), page, request.account)
    await gate._capture_baseline()
    page.values.pop('.ProseMirror[contenteditable="true"]')
    with pytest.raises(RuntimeError, match="关键结构"):
        await gate.validate_page()

    request = publish_request()
    request.account.cookies.localStorage = {"account-token": "account-a"}
    page = GatePage()
    page.storage_values["local"]["account-token"] = "account-a"
    gate = BrowserActionGate(PublishSession("attempt-storage", request), page, request.account)
    await gate._capture_baseline()
    page.storage_values["local"]["account-token"] = None
    with pytest.raises(RuntimeError, match="本地登录态缺失"):
        await gate.validate_page()


@pytest.mark.asyncio
async def test_resume_allows_platform_storage_rotation_with_stable_cookie_identity() -> None:
    request = publish_request()
    request.account.cookies.localStorage = {
        "account-token": "account-a",
        "draft-state": "before",
    }
    page = GatePage()
    page.storage_values["local"] = {
        "account-token": "account-a",
        "draft-state": "before",
    }
    session = PublishSession("attempt-storage-rotation", request, human_control_mode="pause")
    gate = BrowserActionGate(session, page, request.account)
    await gate._capture_baseline()

    gate.note_human_activity({"type": "keydown"})
    page.storage_values["local"]["account-token"] = "account-b"
    page.storage_values["local"]["draft-state"] = "after"
    gate.last_human_at = time.monotonic() - 15.1

    await asyncio.wait_for(gate.before_write("fill"), timeout=0.2)
    await gate.after_write()

    assert session.control_mode == "agent"
    assert session.events[-1].event_type == "agent_resumed"
    assert ("local", "account-token", "account-b") in gate._baseline_storage


@pytest.mark.asyncio
async def test_resume_rejects_storage_rotation_without_independent_identity_signal() -> None:
    request = publish_request()
    request.account.cookies.cookies = []
    request.account.cookies.localStorage = {"account-token": "account-a"}
    page = GatePage()
    page.context.cookie_rows = []
    page.storage_values["local"]["account-token"] = "account-a"
    session = PublishSession("attempt-storage-unproven", request)
    gate = BrowserActionGate(session, page, request.account)
    await gate._capture_baseline()

    page.storage_values["local"]["account-token"] = "account-b"
    with pytest.raises(RuntimeError, match="无法确认平台账号本地登录态连续性"):
        await gate.validate_page()


@pytest.mark.asyncio
async def test_account_identity_signal_requires_target_and_stays_stable() -> None:
    request = publish_request()
    request.account.account_name = "目标作者"

    class IdentityPage(GatePage):
        identity = "目标作者"

        async def evaluate(self, script: str, *args: object) -> object:
            if "[data-account-id]" in script:
                return [{"text": self.identity, "accountId": "", "userId": ""}]
            return await super().evaluate(script, *args)

    page = IdentityPage()
    gate = BrowserActionGate(PublishSession("account-identity", request), page, request.account)
    await gate._capture_baseline()
    await gate.validate_page()
    page.identity = "另一个作者"
    with pytest.raises(RuntimeError, match="目标平台账号身份"):
        await gate.validate_page()


@pytest.mark.asyncio
async def test_zhihu_identity_uses_bound_subject_with_unique_fixed_avatar() -> None:
    request = publish_request()
    request.platform_code = "zhihu"
    request.account.platform_code = "zhihu"
    request.account.account_name = "大模型测评官"
    request.account.platform_subject_hash = hash_zhihu_subject("a" * 32)

    class IdentityPage(GatePage):
        fixed_name = "大模型测评官"
        current_id = "a" * 32
        selectors = None

        async def evaluate(self, script: str, *args: object) -> object:
            if "[data-account-id]" in script:
                self.selectors = args[0]
                return [{
                    "text": "大模型测评官", "alt": self.fixed_name,
                    "accountId": "", "userId": "", "fixed": bool(self.fixed_name),
                }]
            if script == desktop_agents._ZHIHU_IDENTITY_SHAPE_JS:
                return {
                    "fixed": 1, "visible": 1,
                    "nonemptyAlt": int(bool(self.fixed_name)),
                }
            if script == _READ_ME_ID_JS:
                return self.current_id
            return await super().evaluate(script, *args)

    page = IdentityPage()
    gate = BrowserActionGate(PublishSession("zhihu-identity", request), page, request.account)
    assert await gate._account_identity_signature(enforce=True)
    assert ".AppHeader-profile img.Avatar[alt]" in page.selectors
    page.fixed_name = "另一个作者"
    assert await gate._account_identity_signature(enforce=True)
    page.current_id = "b" * 32
    with pytest.raises(DesktopPublishFailure, match="zhihu_subject:state=different") as raised:
        await gate._account_identity_signature(enforce=True)
    assert "另一个作者" not in raised.value.safe_message
    page.current_id = "a" * 32
    page.fixed_name = ""
    with pytest.raises(DesktopPublishFailure, match="state=empty"):
        await gate._account_identity_signature(enforce=True)
    page.fixed_name = "另一个作者"
    request.account.account_name = "知乎"
    assert await gate._account_identity_signature(enforce=True)


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("subject_hash", "current_id", "state"),
    (
        ("", "a" * 32, "unbound"),
        (hash_zhihu_subject("a" * 32), "", "unavailable"),
        (hash_zhihu_subject("a" * 32), "raise", "unavailable"),
        (hash_zhihu_subject("a" * 32), "b" * 32, "different"),
    ),
)
async def test_zhihu_identity_fails_closed_without_bound_matching_id(
    subject_hash: str, current_id: str, state: str
) -> None:
    request = publish_request()
    request.platform_code = "zhihu"
    request.account.platform_code = "zhihu"
    request.account.account_name = "目标作者私密昵称"
    request.account.platform_subject_hash = subject_hash

    class IdentityPage(GatePage):
        async def evaluate(self, script: str, *args: object) -> object:
            if "[data-account-id]" in script:
                return [{
                    "text": "目标作者私密昵称", "alt": "头像私密标签",
                    "accountId": "", "userId": "", "fixed": True,
                }]
            if script == desktop_agents._ZHIHU_IDENTITY_SHAPE_JS:
                return {"fixed": 1, "visible": 1, "nonemptyAlt": 1}
            if script == _READ_ME_ID_JS:
                if current_id == "raise":
                    raise RuntimeError("private-id=" + "a" * 32)
                return current_id
            return await super().evaluate(script, *args)

    gate = BrowserActionGate(
        PublishSession("zhihu-api-name-relation", request), IdentityPage(), request.account
    )
    with pytest.raises(DesktopPublishFailure) as raised:
        await gate._account_identity_signature(enforce=True)
    assert raised.value.code == "desktop_account_validation_failed"
    assert f"zhihu_subject:state={state}" in raised.value.safe_message
    assert "目标作者私密昵称" not in raised.value.safe_message
    assert "头像私密标签" not in raised.value.safe_message
    assert "a" * 32 not in raised.value.safe_message
    assert "b" * 32 not in raised.value.safe_message


@pytest.mark.asyncio
async def test_zhihu_api_name_relation_error_and_unexpected_value_are_redacted() -> None:
    class ApiPage:
        async def evaluate(self, _script: str, _selectors: list[str]) -> object:
            raise RuntimeError("私密昵称 cookie=https://secret.example/")

    selectors = list(desktop_agents._ACCOUNT_IDENTITY_SELECTORS["zhihu"])
    assert await desktop_agents._zhihu_avatar_api_name_relation(ApiPage(), selectors) == "unavailable"

    class UnexpectedPage:
        async def evaluate(self, _script: str, _selectors: list[str]) -> object:
            return "私密昵称 cookie=https://secret.example/"

    assert await desktop_agents._zhihu_avatar_api_name_relation(UnexpectedPage(), selectors) == "unavailable"
    script = desktop_agents._ZHIHU_AVATAR_API_NAME_RELATION_JS
    assert "https://www.zhihu.com/api/v4/me?include=name" in script
    assert "credentials: 'include'" in script
    assert "return labels.has(name) ? 'equal' : 'different'" in script
    assert ".click(" not in script


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("shape", "fixed_names", "targets", "generic", "state", "counts"),
    (
        ({"fixed": 0, "visible": 0, "nonemptyAlt": 0}, set(), {"目标作者"}, set(), "absent", "0,visible=0,nonempty_alt=0"),
        ({"fixed": 1, "visible": 0, "nonemptyAlt": 0}, set(), {"目标作者"}, set(), "hidden", "1,visible=0,nonempty_alt=0"),
        ({"fixed": 1, "visible": 1, "nonemptyAlt": 0}, set(), {"目标作者"}, set(), "empty", "1,visible=1,nonempty_alt=0"),
        ({"fixed": 2, "visible": 2, "nonemptyAlt": 2}, {"作者甲", "作者乙"}, {"目标作者"}, set(), "ambiguous", "2+,visible=2+,nonempty_alt=2+"),
        ({"fixed": 1, "visible": 1, "nonemptyAlt": 1}, {"其他作者"}, {"目标作者"}, set(), "different", "1,visible=1,nonempty_alt=1"),
        ({"fixed": 1, "visible": 1, "nonemptyAlt": 1}, {"目标作者"}, {"目标作者"}, set(), "match", "1,visible=1,nonempty_alt=1"),
        # Two fixed elements with the same author label are still one identity.
        ({"fixed": 2, "visible": 2, "nonemptyAlt": 1}, {"目标作者"}, {"目标作者"}, set(), "match", "2+,visible=2+,nonempty_alt=1"),
        ({"fixed": 1, "visible": 1, "nonemptyAlt": 1}, set(), {"目标作者"}, {"知乎"}, "empty", "1,visible=1,nonempty_alt=1"),
        ({"fixed": 1, "visible": 1, "nonemptyAlt": 1}, {"目标作者"}, set(), set(), "different", "1,visible=1,nonempty_alt=1"),
    ),
)
async def test_zhihu_identity_diagnostic_is_fixed_and_redacted(
    shape, fixed_names, targets, generic, state, counts,
) -> None:
    class ShapePage:
        async def evaluate(self, script: str, selectors: list[str]) -> object:
            assert script == desktop_agents._ZHIHU_IDENTITY_SHAPE_JS
            assert selectors == list(desktop_agents._ACCOUNT_IDENTITY_SELECTORS["zhihu"])
            return shape

    detail = await desktop_agents._zhihu_identity_diagnostic(
        ShapePage(), list(desktop_agents._ACCOUNT_IDENTITY_SELECTORS["zhihu"]),
        targets, fixed_names, generic,
    )
    assert detail == (
        f"zhihu_identity:target_present={int(bool(targets))},fixed_dom={counts},state={state}"
    )
    assert all(name not in detail for name in ("目标作者", "其他作者", "作者甲", "作者乙", "知乎"))


@pytest.mark.asyncio
async def test_zhihu_identity_diagnostic_probe_error_cannot_leak_page_data() -> None:
    class BrokenPage:
        async def evaluate(self, _script: str, _selectors: list[str]) -> object:
            raise RuntimeError("私密昵称 cookie=https://secret.example/")

    detail = await desktop_agents._zhihu_identity_diagnostic(
        BrokenPage(), list(desktop_agents._ACCOUNT_IDENTITY_SELECTORS["zhihu"]),
        {"目标作者"}, set(), set(),
    )
    assert detail == (
        "zhihu_identity:target_present=1,fixed_dom=u,visible=u,"
        "nonempty_alt=u,state=probe_error"
    )


@pytest.mark.asyncio
async def test_zhihu_identity_dom_read_error_keeps_gate_closed_and_redacted() -> None:
    request = publish_request()
    request.platform_code = "zhihu"
    request.account.platform_code = "zhihu"
    request.account.account_name = "私密昵称"

    class BrokenPage(GatePage):
        async def evaluate(self, _script: str, *_args: object) -> object:
            raise RuntimeError("私密昵称 cookie=https://secret.example/")

    gate = BrowserActionGate(
        PublishSession("zhihu-dom-error", request), BrokenPage(), request.account
    )
    with pytest.raises(DesktopPublishFailure, match="state=probe_error") as raised:
        await gate._account_identity_signature(enforce=True)
    assert raised.value.code == "desktop_account_validation_failed"
    assert "私密昵称" not in raised.value.safe_message
    assert "secret.example" not in raised.value.safe_message


@pytest.mark.asyncio
async def test_zhihu_wrong_origin_exposes_only_fixed_diagnostic() -> None:
    _register_supported_publishers()
    request = publish_request()
    request.platform_code = "zhihu"
    request.account.platform_code = "zhihu"
    request.account.cookies.domain = "https://outside.example/"
    page = GatePage()
    page.url = "https://zhuanlan.zhihu.com/write?private=never-log"
    session = PublishSession("zhihu-origin", request)
    gate = BrowserActionGate(session, page, request.account)

    assert await gate._capture_baseline() is False
    with pytest.raises(DesktopPublishFailure, match="zhihu_origin") as raised:
        await gate.validate_page()
    flags = session.events[-1].payload["zhihuOrigin"]
    assert flags == {
        "pageHostClass": "editor",
        "pagePathClass": "write",
        "bundleScopeClass": "external",
        "bundleDomainParsed": True,
        "editorRuleMatch": True,
        "pageWithinAllowedScope": False,
        "loginRedirect": False,
    }
    assert "private=never-log" not in raised.value.safe_message
    assert "www.zhihu.com" not in raised.value.safe_message
    assert "zhuanlan.zhihu.com" not in raised.value.safe_message


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("route", "route_class"),
    (
        ("/p/12345?private=never-log", "article_public"),
        ("/p/12345/edit?private=never-log", "article_edit"),
        ("/p/12345/other?private=never-log", "article_subpath"),
        ("/draft/12345?private=never-log", "draft_tree"),
        ("/unrecognized/12345?private=never-log", "other"),
    ),
)
async def test_zhihu_manual_wait_wrong_path_reports_only_capture_categories(
    route: str, route_class: str,
) -> None:
    _register_supported_publishers()
    request = publish_request()
    request.platform_code = "zhihu"
    request.account.platform_code = "zhihu"
    request.account.cookies.domain = "https://www.zhihu.com/"
    page = GatePage()
    page.url = "https://zhuanlan.zhihu.com/write"
    session = PublishSession("zhihu-manual-wrong-path", request, human_control_mode="manual_final")
    gate = BrowserActionGate(session, page, request.account)
    gate._editor_structure = AsyncMock(return_value=(True, True))  # type: ignore[method-assign]
    gate._cookie_signature = AsyncMock(return_value={})  # type: ignore[method-assign]
    gate._storage_signature = AsyncMock(return_value=())  # type: ignore[method-assign]
    gate._account_identity_signature = AsyncMock(return_value=())  # type: ignore[method-assign]
    assert await gate._capture_baseline(capture_phase="bootstrap")
    session.emit(
        "PublishCoordinator", "manual_submit_waiting", "manual_final_waiting",
        "等待人工点击平台最终发布按钮", 88,
    )

    page.url = "https://zhuanlan.zhihu.com" + route
    assert not await gate._capture_baseline(capture_phase="after_write")
    gate.note_human_activity({
        "type": "manual_submit_requested", "sourceEvent": "pointerdown",
        "targetToken": "a" * 32, "generation": 1,
    })
    assert session.manual_submit_event.is_set()
    with pytest.raises(DesktopPublishFailure) as failure:
        await gate.validate_page()
    assert failure.value.code == "desktop_baseline_not_ready"
    assert failure.value.stage == "resume_validation"
    diagnostic = session.events[-1].payload
    assert diagnostic == {
        "reasonCode": "wrong_path",
        "zhihuWrongPath": {
            "routeClass": route_class, "capturePhase": "after_write",
        },
    }
    assert "never-log" not in repr(diagnostic)
    assert "12345" not in repr(diagnostic)
    assert not session.checkpoint_requested
    assert not session.final_submit_dispatched


@pytest.mark.asyncio
async def test_zhihu_autosaved_draft_edit_requires_write_baseline_and_exact_path() -> None:
    _register_supported_publishers()
    request = publish_request()
    request.platform_code = "zhihu"
    request.account.platform_code = "zhihu"
    request.account.cookies.domain = "https://www.zhihu.com/"
    page = GatePage()
    page.url = "https://zhuanlan.zhihu.com/p/12345/edit"
    session = PublishSession("zhihu-draft-edit-bound", request)
    gate = BrowserActionGate(session, page, request.account)
    gate._editor_structure = AsyncMock(return_value=(True, True))  # type: ignore[method-assign]
    gate._cookie_signature = AsyncMock(return_value={})  # type: ignore[method-assign]
    gate._storage_signature = AsyncMock(return_value=())  # type: ignore[method-assign]
    gate._account_identity_signature = AsyncMock(return_value=())  # type: ignore[method-assign]

    # Direct navigation to a draft edit page cannot establish the first baseline.
    assert not await gate._capture_baseline(capture_phase="bootstrap")
    assert gate._zhihu_bound_edit_path == ""

    page.url = "https://zhuanlan.zhihu.com/write"
    assert await gate._capture_baseline(capture_phase="bootstrap")
    page.url = "https://zhuanlan.zhihu.com/p/12345/edit?draft=1"
    assert await gate._capture_baseline(capture_phase="after_write")
    assert gate._zhihu_bound_edit_path == "/p/12345/edit"
    await gate.validate_page()

    # The permit is bound to this one draft; another draft and a public page fail.
    page.url = "https://zhuanlan.zhihu.com/p/67890/edit"
    assert not await gate._capture_baseline(capture_phase="after_write")
    assert gate._zhihu_bound_edit_path == "/p/12345/edit"
    page.url = "https://zhuanlan.zhihu.com/p/12345"
    assert not await gate._capture_baseline(capture_phase="after_write")
    assert not session.checkpoint_requested
    assert not session.final_submit_dispatched


@pytest.mark.asyncio
async def test_zhihu_draft_edit_not_bound_after_final_phase() -> None:
    _register_supported_publishers()
    request = publish_request()
    request.platform_code = "zhihu"
    request.account.platform_code = "zhihu"
    request.account.cookies.domain = "https://www.zhihu.com/"
    page = GatePage()
    page.url = "https://zhuanlan.zhihu.com/write"
    session = PublishSession("zhihu-draft-edit-final", request)
    gate = BrowserActionGate(session, page, request.account)
    gate._editor_structure = AsyncMock(return_value=(True, True))  # type: ignore[method-assign]
    gate._cookie_signature = AsyncMock(return_value={})  # type: ignore[method-assign]
    gate._storage_signature = AsyncMock(return_value=())  # type: ignore[method-assign]
    gate._account_identity_signature = AsyncMock(return_value=())  # type: ignore[method-assign]
    assert await gate._capture_baseline(capture_phase="bootstrap")
    gate.final_phase_started = True
    page.url = "https://zhuanlan.zhihu.com/p/12345/edit"
    assert not await gate._capture_baseline(capture_phase="after_write")
    assert gate._zhihu_bound_edit_path == ""


@pytest.mark.asyncio
async def test_zhihu_wrong_path_diagnostic_keeps_navigation_capture_snapshot() -> None:
    _register_supported_publishers()
    request = publish_request()
    request.platform_code = "zhihu"
    request.account.platform_code = "zhihu"
    request.account.cookies.domain = "https://www.zhihu.com/"
    page = GatePage()
    page.url = "https://zhuanlan.zhihu.com/p/98765/edit?private=never-log"
    session = PublishSession("zhihu-route-snapshot", request)
    gate = BrowserActionGate(session, page, request.account)

    assert await gate._read_baseline_snapshot(  # noqa: SLF001
        gate._navigation_revision, gate.human_generation,
        gate._baseline_capture_epoch, "navigation",
    ) is None
    page.url = "https://zhuanlan.zhihu.com/write?private=later-secret"
    with pytest.raises(DesktopPublishFailure) as failure:
        await gate.validate_page()
    assert failure.value.code == "desktop_baseline_not_ready"
    assert session.events[-1].payload == {
        "reasonCode": "wrong_path",
        "zhihuWrongPath": {
            "routeClass": "article_edit", "capturePhase": "navigation",
        },
    }
    assert "never-log" not in repr(session.events[-1].payload)
    assert "later-secret" not in repr(session.events[-1].payload)
    assert "98765" not in repr(session.events[-1].payload)


@pytest.mark.asyncio
async def test_zhihu_pre_manual_wait_rejects_already_invalidated_editor() -> None:
    _register_supported_publishers()
    request = publish_request()
    request.platform_code = "zhihu"
    request.account.platform_code = "zhihu"
    request.account.cookies.domain = "https://www.zhihu.com/"
    page = GatePage()
    page.url = "https://zhuanlan.zhihu.com/write"
    session = PublishSession("zhihu-pre-wait-stale", request, human_control_mode="manual_final")
    gate = BrowserActionGate(session, page, request.account)
    gate._baseline_ready = True
    gate._baseline_reason = "ready"
    page.url = "https://zhuanlan.zhihu.com/p/12345?private=never-log"
    assert not await gate._capture_baseline(capture_phase="after_write")

    with pytest.raises(DesktopPublishFailure) as failure:
        await gate.confirm_stable_manual_wait_baseline()
    assert failure.value.code == "desktop_baseline_not_ready"
    assert session.events[-1].payload == {
        "reasonCode": "wrong_path",
        "zhihuWrongPath": {
            "routeClass": "article_public", "capturePhase": "after_write",
        },
    }
    assert not session.checkpoint_requested
    assert not session.final_submit_dispatched
    assert not any(e.event_type == "manual_submit_waiting" for e in session.events)


@pytest.mark.asyncio
async def test_zhihu_pre_manual_wait_accepts_stable_editor(monkeypatch) -> None:
    _register_supported_publishers()
    request = publish_request()
    request.platform_code = "zhihu"
    request.account.platform_code = "zhihu"
    request.account.cookies.domain = "https://www.zhihu.com/"
    page = GatePage()
    page.url = "https://zhuanlan.zhihu.com/write"
    session = PublishSession("zhihu-pre-wait-ready", request, human_control_mode="manual_final")
    gate = BrowserActionGate(session, page, request.account)
    gate._baseline_ready = True
    gate._baseline_reason = "ready"
    gate._baseline_url = page.url

    async def structure() -> tuple[bool, bool]:
        return True, True

    async def cookies() -> dict:
        return {}

    async def storage() -> tuple:
        return ()

    async def identity(*, enforce=False) -> tuple:
        return ()

    monkeypatch.setattr(gate, "_editor_structure", structure)
    monkeypatch.setattr(gate, "_cookie_signature", cookies)
    monkeypatch.setattr(gate, "_storage_signature", storage)
    monkeypatch.setattr(gate, "_account_identity_signature", identity)

    await gate.confirm_stable_manual_wait_baseline()
    assert gate._baseline_ready
    assert gate._baseline_reason == "ready"
    assert not any(e.event_type == "baseline_diagnostic" for e in session.events)


@pytest.mark.asyncio
async def test_zhihu_www_bundle_allows_only_fixed_editor_origin() -> None:
    _register_supported_publishers()
    request = publish_request()
    request.platform_code = "zhihu"
    request.account.platform_code = "zhihu"
    request.account.account_name = "目标知乎作者"
    request.account.cookies.domain = "https://www.zhihu.com/"
    request.account.cookies.cookies = [Cookie(name="z_c0", value="account-a", domain=".zhihu.com")]
    page = GatePage()
    page.url = "https://zhuanlan.zhihu.com/write"
    page.context.cookie_rows = [
        {"name": "z_c0", "value": "account-a", "domain": ".zhihu.com", "path": "/"}
    ]
    page.values = {
        "textarea.Input[placeholder*='标题']": ("标题", "textarea"),
        ".public-DraftEditor-content": ("正文", "div"),
    }
    gate = BrowserActionGate(PublishSession("zhihu-www-scope", request), page, request.account)

    assert gate._is_allowed_platform_origin("https://zhuanlan.zhihu.com/write")
    assert await gate._capture_baseline() is True
    with pytest.raises(DesktopPublishFailure, match="稳定主体绑定"):
        await gate.validate_page()
    assert not gate._is_allowed_platform_origin("http://zhuanlan.zhihu.com/write")
    assert not gate._is_allowed_platform_origin("https://www.zhihu.com/write")
    assert not gate._is_allowed_platform_origin("https://zhuanlan.zhihu.com.evil.example/write")
    assert not gate._within_allowed_domain("other.zhihu.com")


@pytest.mark.parametrize(
    ("page_url", "bundle_domain", "allowed_domain", "expected"),
    [
        (
            "https://www.zhihu.com/signin?token=never-log",
            "zhihu.com", "zhihu.com",
            ("www", "login", "root", True, False, True, True),
        ),
        (
            "https://zhuanlan.zhihu.com/write",
            "invalid/path", "",
            ("editor", "write", "invalid", False, True, False, False),
        ),
        (
            "https://external.test/login?token=never-log",
            "", "zhihu.com",
            ("external", "login", "empty", False, False, False, False),
        ),
        (
            "https://zhuanlan.zhihu.com/write",
            "https://www.zhihu.com/", "www.zhihu.com",
            ("editor", "write", "www", True, True, True, False),
        ),
    ],
)
def test_zhihu_origin_diagnostic_categories_never_echo_inputs(
    page_url, bundle_domain, allowed_domain, expected
) -> None:
    flags = desktop_agents._zhihu_origin_diagnostic(
        page_url, bundle_domain, allowed_domain
    )
    assert tuple(flags.values()) == expected
    formatted = desktop_agents._format_zhihu_origin_diagnostic(flags)
    assert "never-log" not in formatted
    assert "zhihu.com" not in formatted
    assert "external.test" not in formatted


class CSDNIdentityPage(GatePage):
    def __init__(self, *, nickname: str = "", cookie_nick: str = "") -> None:
        super().__init__()
        self.values = {
            "#txtTitle": ("标题", "input"),
            "iframe.cke_wysiwyg_frame": ("frame", "iframe"),
        }
        self.url = "https://mp.csdn.net/mp_blog/creation/editor"
        self.nickname = nickname
        self.platform_selectors: list[str] = []
        self.context = FakeContext(
            [
                {"name": "UserToken", "value": "local-token", "domain": ".csdn.net", "path": "/"},
                *(
                    [{"name": "UserNick", "value": cookie_nick, "domain": ".csdn.net", "path": "/"}]
                    if cookie_nick
                    else []
                ),
            ]
        )
        self.context.pages.append(self)

    def frame_locator(self, selector: str) -> object:
        assert selector == "iframe.cke_wysiwyg_frame"

        class Frame:
            def locator(self, inner_selector: str) -> FakeLocator:
                return FakeLocator("正文", "body") if inner_selector == "body" else FakeLocator(count=0)

        return Frame()

    async def evaluate(self, script: str, *args: object) -> object:
        if "[data-account-id]" in script:
            self.platform_selectors = list(args[0])
            return [
                {"text": self.nickname, "accountId": "", "userId": "", "fixed": True}
            ] if self.nickname else []
        return await super().evaluate(script, *args)


def csdn_identity_request(*, cookie_nick: str = "") -> PublishRequest:
    request = publish_request()
    request.platform_code = "csdn"
    request.account.platform_code = "csdn"
    request.account.account_name = "测试作者Alice"
    request.account.cookies = CookieBundle(
        domain="https://mp.csdn.net/",
        primaryOrigin="https://mp.csdn.net",
        cookies=[
            Cookie(name="UserToken", value="local-token", domain=".csdn.net"),
            *(
                [Cookie(name="UserNick", value=cookie_nick, domain=".csdn.net")]
                if cookie_nick
                else []
            ),
        ],
    )
    return request


@pytest.mark.asyncio
async def test_csdn_identity_accepts_only_visible_account_region_nickname() -> None:
    request = csdn_identity_request()
    page = CSDNIdentityPage(nickname="测试作者Alice")
    gate = BrowserActionGate(PublishSession("csdn-dom-identity", request), page, request.account)

    assert await gate._capture_baseline()
    assert ".user-info-box .name" in page.platform_selectors
    assert ".name-box .name" in page.platform_selectors
    assert "p.name" not in page.platform_selectors
    await gate.validate_page()

    page.nickname = "测试作者Alice 的文章"
    with pytest.raises(DesktopPublishFailure, match="目标平台账号身份") as failure:
        await gate.validate_page()
    assert "fixed_selector=1" in failure.value.safe_message
    assert "dom_nickname=0" in failure.value.safe_message
    assert "测试作者Alice" not in failure.value.safe_message


@pytest.mark.asyncio
async def test_csdn_identity_accepts_url_encoded_cookie_bound_to_task_snapshot() -> None:
    encoded_nick = quote("测试作者Alice")
    request = csdn_identity_request(cookie_nick=encoded_nick)
    page = CSDNIdentityPage(cookie_nick=encoded_nick)
    gate = BrowserActionGate(PublishSession("csdn-cookie-identity", request), page, request.account)

    assert await gate._capture_baseline()
    await gate.validate_page()

    page.context.cookie_rows[-1]["value"] = quote("其他作者")
    with pytest.raises(RuntimeError, match="登录态变化"):
        await gate.validate_page()


@pytest.mark.asyncio
async def test_csdn_continuity_ignores_non_identity_cookie_rotation() -> None:
    encoded_nick = quote("测试作者Alice")
    request = csdn_identity_request(cookie_nick=encoded_nick)
    request.account.cookies.cookies.append(
        Cookie(name="draft_nonce", value="before", domain=".csdn.net")
    )
    page = CSDNIdentityPage(cookie_nick=encoded_nick)
    page.context.cookie_rows.append(
        {"name": "draft_nonce", "value": "before", "domain": ".csdn.net", "path": "/"}
    )
    gate = BrowserActionGate(PublishSession("csdn-cookie-rotation", request), page, request.account)

    assert await gate._capture_baseline()
    page.context.cookie_rows[-1]["value"] = "after"
    page.context.cookie_rows.append(
        {"name": "UserToken", "value": "unrelated", "domain": ".example.com", "path": "/"}
    )
    await gate.validate_page()
    diagnostic = gate.session.events[-1]
    assert diagnostic.event_type == "csdn_continuity_diagnostic"
    assert diagnostic.payload == {
        "credentialPairComplete": True,
        "comparisonMode": "identity_pair",
        "failureClass": "none",
    }
    assert "local-token" not in repr(diagnostic.payload)
    assert "draft_nonce" not in repr(diagnostic.payload)


@pytest.mark.asyncio
@pytest.mark.parametrize("missing_names", [{"UserToken"}, {"UserNick"}, {"UserToken", "UserNick"}])
async def test_csdn_continuity_keeps_full_cookie_check_without_identity_pair(
    missing_names: set[str],
) -> None:
    encoded_nick = quote("测试作者Alice")
    request = csdn_identity_request(cookie_nick=encoded_nick)
    request.account.cookies.cookies = [
        cookie for cookie in request.account.cookies.cookies
        if cookie.name not in missing_names
    ]
    request.account.cookies.cookies.append(
        Cookie(name="draft_nonce", value="before", domain=".csdn.net")
    )
    page = CSDNIdentityPage(nickname="测试作者Alice", cookie_nick=encoded_nick)
    page.context.cookie_rows.append(
        {"name": "draft_nonce", "value": "before", "domain": ".csdn.net", "path": "/"}
    )
    gate = BrowserActionGate(PublishSession("csdn-incomplete-identity", request), page, request.account)

    assert not gate._csdn_narrow_cookie_continuity
    assert await gate._capture_baseline()
    page.context.cookie_rows[-1]["value"] = "after"
    with pytest.raises(RuntimeError, match="登录态变化"):
        await gate.validate_page()
    diagnostic = gate.session.events[-1]
    assert diagnostic.event_type == "csdn_continuity_diagnostic"
    assert diagnostic.payload == {
        "credentialPairComplete": False,
        "comparisonMode": "full_snapshot",
        "failureClass": "cookie",
    }
    assert "before" not in repr(diagnostic.payload)
    assert "after" not in repr(diagnostic.payload)


@pytest.mark.asyncio
@pytest.mark.parametrize("cookie_name", ["UserToken", "UserNick"])
@pytest.mark.parametrize("change", ["value", "missing", "domain", "path"])
async def test_csdn_continuity_rejects_identity_cookie_changes(
    cookie_name: str, change: str
) -> None:
    encoded_nick = quote("测试作者Alice")
    request = csdn_identity_request(cookie_nick=encoded_nick)
    page = CSDNIdentityPage(cookie_nick=encoded_nick)
    gate = BrowserActionGate(PublishSession("csdn-cookie-change", request), page, request.account)

    assert await gate._capture_baseline()
    row = next(row for row in page.context.cookie_rows if row["name"] == cookie_name)
    if change == "value":
        row["value"] = "different"
    elif change == "missing":
        page.context.cookie_rows.remove(row)
    elif change == "domain":
        row["domain"] = ".blog.csdn.net"
    else:
        row["path"] = "/different"
    with pytest.raises(RuntimeError, match="登录态变化"):
        await gate.validate_page()


@pytest.mark.asyncio
async def test_csdn_continuity_rejects_missing_identity_cookie_at_baseline() -> None:
    encoded_nick = quote("测试作者Alice")
    request = csdn_identity_request(cookie_nick=encoded_nick)
    page = CSDNIdentityPage(nickname="测试作者Alice", cookie_nick=encoded_nick)
    page.context.cookie_rows = [
        row for row in page.context.cookie_rows if row["name"] != "UserToken"
    ]
    gate = BrowserActionGate(PublishSession("csdn-missing-token", request), page, request.account)

    assert await gate._capture_baseline()
    with pytest.raises(RuntimeError, match="登录态变化"):
        await gate.validate_page()


@pytest.mark.asyncio
async def test_csdn_identity_accepts_different_account_label_only_with_both_bound_cookies() -> None:
    encoded_nick = quote("平台昵称与 GEO 名称不同")
    request = csdn_identity_request(cookie_nick=encoded_nick)
    page = CSDNIdentityPage(cookie_nick=encoded_nick)
    gate = BrowserActionGate(PublishSession("csdn-account-alias", request), page, request.account)

    assert await gate._capture_baseline()
    await gate.validate_page()

    # The nickname alone cannot authenticate an account.  A captured token
    # from another account, or another domain, must not unlock this alias.
    request.account.cookies.cookies[0].value = "other-account-token"
    with pytest.raises(DesktopPublishFailure, match="目标平台账号身份") as failure:
        await gate.validate_page()
    assert "cookie_nickname=0,auth_cookie=0" in failure.value.safe_message
    assert "other-account-token" not in failure.value.safe_message
    diagnostic = gate.session.events[-1]
    assert diagnostic.payload == {
        "credentialPairComplete": True,
        "comparisonMode": "identity_pair",
        "failureClass": "identity",
    }
    assert "other-account-token" not in repr(diagnostic.payload)


@pytest.mark.asyncio
async def test_csdn_identity_alias_rejects_auth_cookie_from_unrelated_domain() -> None:
    encoded_nick = quote("平台昵称与 GEO 名称不同")
    request = csdn_identity_request(cookie_nick=encoded_nick)
    request.account.cookies.cookies[0].domain = ".csdn.net.evil.example"
    page = CSDNIdentityPage(cookie_nick=encoded_nick)
    gate = BrowserActionGate(PublishSession("csdn-token-host", request), page, request.account)

    assert await gate._capture_baseline()
    with pytest.raises(DesktopPublishFailure, match="目标平台账号身份") as failure:
        await gate.validate_page()
    assert "cookie_value=1,cookie_nickname=0,auth_cookie=0" in failure.value.safe_message


@pytest.mark.asyncio
async def test_csdn_identity_alias_does_not_override_conflicting_fixed_header() -> None:
    encoded_nick = quote("平台作者昵称")
    request = csdn_identity_request(cookie_nick=encoded_nick)
    page = CSDNIdentityPage(nickname="另一个作者", cookie_nick=encoded_nick)
    gate = BrowserActionGate(PublishSession("csdn-header-conflict", request), page, request.account)

    assert await gate._capture_baseline()
    with pytest.raises(DesktopPublishFailure, match="目标平台账号身份") as failure:
        await gate.validate_page()
    assert "auth_cookie=1,fixed_selector=1,dom_nickname=0" in failure.value.safe_message


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("expected_nick", "current_nick", "expected_diagnostic"),
    [
        ("", "", "snapshot_usernick=0,current_usernick=0,cookie_key=0,cookie_value=0"),
        (
            quote("测试作者Alice"),
            "",
            "snapshot_usernick=1,current_usernick=0,cookie_key=0,cookie_value=0",
        ),
        (
            quote("测试作者Alice"),
            quote("其他作者"),
            "snapshot_usernick=1,current_usernick=1,cookie_key=1,cookie_value=0",
        ),
    ],
)
async def test_csdn_identity_rejects_missing_or_changed_cookie_nickname(
    expected_nick: str, current_nick: str, expected_diagnostic: str
) -> None:
    request = csdn_identity_request(cookie_nick=expected_nick)
    page = CSDNIdentityPage(cookie_nick=current_nick)
    gate = BrowserActionGate(PublishSession("csdn-wrong-identity", request), page, request.account)

    assert await gate._capture_baseline()
    with pytest.raises(DesktopPublishFailure, match="目标平台账号身份") as failure:
        await gate.validate_page()
    detail = failure.value.safe_message
    assert expected_diagnostic in detail
    assert "account_name=1,login_name=0,target=1" in detail
    assert "fixed_selector=0,dom_nickname=0" in detail
    assert "测试作者Alice" not in detail
    assert "其他作者" not in detail
    assert "local-token" not in detail
    assert "mp.csdn.net" not in detail
    assert quote("测试作者Alice") not in detail


@pytest.mark.asyncio
async def test_csdn_identity_rejects_usernick_cookie_from_unrelated_host() -> None:
    encoded_nick = quote("测试作者Alice")
    request = csdn_identity_request(cookie_nick=encoded_nick)
    request.account.cookies.cookies[-1].domain = ".csdn.net.evil.example"
    page = CSDNIdentityPage(cookie_nick=encoded_nick)
    page.context.cookie_rows[-1]["domain"] = ".csdn.net.evil.example"
    gate = BrowserActionGate(PublishSession("csdn-cookie-host", request), page, request.account)

    assert await gate._capture_baseline()
    with pytest.raises(DesktopPublishFailure, match="目标平台账号身份") as failure:
        await gate.validate_page()
    assert "snapshot_usernick=0,current_usernick=1,cookie_key=0" in failure.value.safe_message


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("cookie_field", "changed_value"),
    (("domain", ".blog.csdn.net"), ("path", "/different")),
)
async def test_csdn_identity_reports_cookie_domain_or_path_mismatch(
    cookie_field: str, changed_value: str
) -> None:
    encoded_nick = quote("测试作者Alice")
    request = csdn_identity_request(cookie_nick=encoded_nick)
    page = CSDNIdentityPage(cookie_nick=encoded_nick)
    page.context.cookie_rows[-1][cookie_field] = changed_value
    gate = BrowserActionGate(PublishSession("csdn-cookie-key", request), page, request.account)

    assert await gate._capture_baseline()
    with pytest.raises(DesktopPublishFailure, match="目标平台账号身份") as failure:
        await gate.validate_page()
    assert "snapshot_usernick=1,current_usernick=1,cookie_key=0,cookie_value=0" in failure.value.safe_message


@pytest.mark.asyncio
async def test_csdn_identity_dom_read_error_does_not_expose_exception_values() -> None:
    class BrokenPage(CSDNIdentityPage):
        async def evaluate(self, script: str, *args: object) -> object:
            if "[data-account-id]" in script:
                raise RuntimeError("测试作者Alice local-token https://mp.csdn.net/private")
            return await super().evaluate(script, *args)

    request = csdn_identity_request()
    page = BrokenPage()
    gate = BrowserActionGate(PublishSession("csdn-dom-read-error", request), page, request.account)

    assert await gate._capture_baseline()
    with pytest.raises(DesktopPublishFailure) as failure:
        await gate.validate_page()
    assert "[csdn_identity:dom_read_error]" in failure.value.safe_message
    assert "测试作者Alice" not in failure.value.safe_message
    assert "local-token" not in failure.value.safe_message
    assert "mp.csdn.net" not in failure.value.safe_message


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "editor_url",
    (
        "https://mp.csdn.net.evil.example/mp_blog/creation/editor",
        "https://passport.csdn.net/login",
    ),
)
async def test_csdn_identity_cookie_cannot_bypass_editor_origin_or_login_redirect(
    editor_url: str,
) -> None:
    encoded_nick = quote("测试作者Alice")
    request = csdn_identity_request(cookie_nick=encoded_nick)
    page = CSDNIdentityPage(cookie_nick=encoded_nick)
    page.url = editor_url
    gate = BrowserActionGate(PublishSession("csdn-wrong-editor", request), page, request.account)

    assert not await gate._capture_baseline()
    with pytest.raises(DesktopPublishFailure) as failure:
        await gate.validate_page()
    assert failure.value.code == "desktop_baseline_not_ready"


@pytest.mark.asyncio
async def test_generic_platform_account_label_uses_stable_page_identity_signal() -> None:
    request = publish_request()
    request.account.account_name = "今日头条"

    class ToutiaoIdentityPage(GatePage):
        identity = "真实作者昵称"
        received_platform_selectors: list[str] = []

        async def evaluate(self, script: str, *args: object) -> object:
            if "[data-account-id]" in script:
                self.received_platform_selectors = list(args[0])
                return [{"text": self.identity, "accountId": "", "userId": ""}]
            return await super().evaluate(script, *args)

    page = ToutiaoIdentityPage()
    gate = BrowserActionGate(
        PublishSession("generic-account-label", request), page, request.account
    )
    await gate._capture_baseline()

    assert ".auth-avator-name" in page.received_platform_selectors
    await gate.validate_page()

    # The generic cloud label is not required in the DOM, but the actual
    # author signal captured from the fixed Toutiao header must remain stable.
    page.identity = "另一个作者"
    with pytest.raises(RuntimeError, match="账号身份信号变化"):
        await gate.validate_page()


class ToutiaoAccountAliasPage(GatePage):
    def __init__(
        self, *, uid: str = "subject-a", session: str = "account-a",
        fixed: bool = False, author: str = "示例用户甲"
    ) -> None:
        super().__init__()
        self.fixed = fixed
        self.author = author
        self.context.cookie_rows = [
            {"name": "uid_tt", "value": uid, "domain": ".toutiao.com", "path": "/"},
            {"name": "sessionid", "value": session, "domain": ".toutiao.com", "path": "/"},
        ]

    async def evaluate(self, script: str, *args: object) -> object:
        if "[data-account-id]" in script:
            return [{"text": self.author, "accountId": "", "userId": "", "fixed": self.fixed}]
        return await super().evaluate(script, *args)


@pytest.mark.asyncio
async def test_toutiao_local_prefill_rechecks_editor_subject_before_each_write(
    monkeypatch,
) -> None:
    request = publish_request()
    request.opts.dry_run = True
    request.account.account_name = "企来客科技"
    request.account.platform_subject_hash = hash_toutiao_subject("1234567890123456")
    request.account.cookies.cookies.append(
        Cookie(name="uid_tt", value="subject-a", domain=".toutiao.com")
    )
    page = ToutiaoAccountAliasPage()
    observed = {"subject": "1234567890123456"}

    async def read_editor_subject(_page):
        return observed["subject"]

    monkeypatch.setattr(desktop_agents, "read_toutiao_editor_subject", read_editor_subject)
    gate = BrowserActionGate(PublishSession("toutiao-editor-subject", request), page, request.account)
    assert await gate._capture_baseline()
    await gate.validate_page()

    # A matrix-author change may retain the exact login Cookie pair.
    observed["subject"] = "9876543210987654"
    with pytest.raises(DesktopPublishFailure) as failure:
        await gate.validate_page()
    assert "[toutiao_subject:state=different]" in failure.value.safe_message
    assert observed["subject"] not in failure.value.safe_message

    observed["subject"] = ""
    with pytest.raises(DesktopPublishFailure) as failure:
        await gate.validate_page()
    assert "[toutiao_subject:state=unavailable]" in failure.value.safe_message


@pytest.mark.asyncio
async def test_toutiao_account_alias_requires_bound_subject_and_auth_cookies() -> None:
    request = publish_request()
    request.account.account_name = "企来客科技"
    request.account.cookies.cookies.append(
        Cookie(name="uid_tt", value="subject-a", domain=".toutiao.com")
    )
    page = ToutiaoAccountAliasPage()
    gate = BrowserActionGate(PublishSession("toutiao-account-alias", request), page, request.account)

    assert await gate._capture_baseline()
    await gate.validate_page()

    page.context.cookie_rows[0]["value"] = "subject-b"
    with pytest.raises(RuntimeError, match="登录态变化"):
        await gate.validate_page()


@pytest.mark.asyncio
async def test_toutiao_account_alias_does_not_override_conflicting_fixed_header() -> None:
    request = publish_request()
    request.account.account_name = "企来客科技"
    request.account.cookies.cookies.append(
        Cookie(name="uid_tt", value="subject-a", domain=".toutiao.com")
    )
    page = ToutiaoAccountAliasPage(fixed=True)
    gate = BrowserActionGate(PublishSession("toutiao-header-conflict", request), page, request.account)

    assert await gate._capture_baseline()
    with pytest.raises(DesktopPublishFailure, match="目标平台账号身份") as failure:
        await gate.validate_page()
    assert "fixed_selector=1" in failure.value.safe_message
    assert "fixed_author_state=different" in failure.value.safe_message
    assert "uid_match=1" in failure.value.safe_message
    assert "auth_match=1" in failure.value.safe_message
    assert "示例用户甲" not in failure.value.safe_message


@pytest.mark.asyncio
async def test_toutiao_empty_fixed_author_requires_bound_cookies() -> None:
    request = publish_request()
    request.account.account_name = "草莓南下"
    request.account.cookies.cookies.append(
        Cookie(name="uid_tt", value="subject-a", domain=".toutiao.com")
    )
    page = ToutiaoAccountAliasPage(fixed=True, author="")
    gate = BrowserActionGate(PublishSession("toutiao-empty-author", request), page, request.account)

    assert await gate._capture_baseline()
    await gate.validate_page()

    page.context.cookie_rows[0]["value"] = "other-subject"
    with pytest.raises(RuntimeError, match="登录态变化"):
        await gate.validate_page()


@pytest.mark.asyncio
async def test_toutiao_empty_fixed_author_rejects_unbound_session() -> None:
    request = publish_request()
    request.account.account_name = "草莓南下"
    request.account.cookies.cookies.append(
        Cookie(name="uid_tt", value="subject-a", domain=".toutiao.com")
    )
    page = ToutiaoAccountAliasPage(fixed=True, author="")
    page.context.cookie_rows[1]["value"] = "other-session"
    gate = BrowserActionGate(PublishSession("toutiao-empty-author-unbound", request), page, request.account)

    assert await gate._capture_baseline()
    with pytest.raises(DesktopPublishFailure, match="目标平台账号身份") as failure:
        await gate.validate_page()
    assert "fixed_author_state=empty" in failure.value.safe_message
    assert "auth_match=0" in failure.value.safe_message


@pytest.mark.asyncio
@pytest.mark.parametrize("initial_author", ("", "别的作者"))
async def test_toutiao_conflicting_fixed_author_overrides_matching_generic_row(
    initial_author: str,
) -> None:
    request = publish_request()
    request.account.account_name = "草莓南下"
    request.account.cookies.cookies.append(
        Cookie(name="uid_tt", value="subject-a", domain=".toutiao.com")
    )

    class HeaderPage(ToutiaoAccountAliasPage):
        author = initial_author

        async def evaluate(self, script: str, *args: object) -> object:
            if "[data-account-id]" in script:
                return [
                    {"text": "草莓南下", "accountId": "", "userId": "", "fixed": False},
                    {"text": self.author, "accountId": "", "userId": "", "fixed": True},
                ]
            return await super().evaluate(script, *args)

    page = HeaderPage(fixed=True)
    page.author = initial_author
    gate = BrowserActionGate(PublishSession("toutiao-conflicting-author", request), page, request.account)

    assert await gate._capture_baseline()
    if not initial_author:
        await gate.validate_page()
        page.author = "别的作者"
    with pytest.raises(DesktopPublishFailure, match="固定作者名与目标账号名称不一致") as failure:
        await gate.validate_page()
    assert "fixed_author_state=different" in failure.value.safe_message
    assert "别的作者" not in failure.value.safe_message


@pytest.mark.parametrize(
    ("rows", "expected"),
    [
        ([], "absent"),
        ([{"text": "", "fixed": True}], "empty"),
        ([{"text": "今日头条", "fixed": True}], "generic"),
        ([{"text": "企来客科技", "fixed": True}], "target"),
        ([{"text": "平台作者昵称", "fixed": True}], "different"),
        (
            [
                {"text": "企来客科技", "fixed": True},
                {"text": "另一个作者", "fixed": True},
            ],
            "ambiguous",
        ),
    ],
)
def test_toutiao_fixed_author_diagnostic_has_only_stable_enum(
    rows: list[dict[str, object]], expected: str
) -> None:
    state = _fixed_author_state(rows, {"企来客科技"}, {"今日头条"})
    assert state == expected
    assert state in {"absent", "empty", "generic", "target", "different", "ambiguous"}


@pytest.mark.asyncio
@pytest.mark.parametrize("missing_proof", ("uid", "auth", "domain"))
async def test_toutiao_account_alias_rejects_missing_or_unbound_proof(
    missing_proof: str,
) -> None:
    request = publish_request()
    request.account.account_name = "企来客科技"
    request.account.cookies.cookies.append(
        Cookie(name="uid_tt", value="subject-a", domain=".toutiao.com")
    )
    page = ToutiaoAccountAliasPage()
    if missing_proof == "uid":
        request.account.cookies.cookies.pop()
    elif missing_proof == "auth":
        request.account.cookies.cookies[0].value = "different-session"
    else:
        request.account.cookies.cookies[-1].domain = ".toutiao.com.evil.example"
    gate = BrowserActionGate(PublishSession("toutiao-missing-proof", request), page, request.account)

    assert await gate._capture_baseline()
    with pytest.raises(DesktopPublishFailure, match="目标平台账号身份") as failure:
        await gate.validate_page()
    assert "[toutiao_identity:" in failure.value.safe_message
    assert "企来客科技" not in failure.value.safe_message
    assert "subject-a" not in failure.value.safe_message
    assert "account-a" not in failure.value.safe_message


@pytest.mark.asyncio
async def test_explicit_pause_requires_explicit_validated_resume() -> None:
    request = publish_request()
    session = PublishSession("attempt-pause", request)
    page = GatePage()
    gate = BrowserActionGate(session, page, request.account)
    await gate._capture_baseline()
    await gate.pause()

    pending_write = asyncio.create_task(gate.before_write())
    await asyncio.sleep(0)
    assert not pending_write.done()
    await gate.resume()
    await asyncio.wait_for(pending_write, timeout=0.2)
    await gate.after_write()


@pytest.mark.asyncio
async def test_cancelling_a_parked_write_releases_the_single_writer_token() -> None:
    request = publish_request()
    page = GatePage()
    gate = BrowserActionGate(PublishSession("attempt-cancel-parked", request), page, request.account)
    await gate.pause()

    parked = asyncio.create_task(gate.before_write())
    await asyncio.sleep(0)
    assert gate._write_lock.locked()
    parked.cancel()
    with pytest.raises(asyncio.CancelledError):
        await parked
    assert not gate._write_lock.locked()


@pytest.mark.asyncio
async def test_final_phase_always_requires_a_full_human_free_window() -> None:
    request = publish_request()
    page = GatePage()
    session = PublishSession("attempt-final-idle", request)
    gate = BrowserActionGate(session, page, request.account)
    await gate._capture_baseline()

    waiting = asyncio.create_task(gate.wait_for_final_quiet_window())
    await asyncio.sleep(0.05)
    assert not waiting.done()
    assert any(
        event.payload.get("autoSubmitPhase") == "quiet_wait"
        and event.payload.get("remainingSeconds") in {14, 15}
        for event in session.events
    )
    waiting.cancel()
    with pytest.raises(asyncio.CancelledError):
        await waiting

    gate.control_started_at = time.monotonic() - 15.1
    gate.last_human_observed_at = gate.control_started_at
    await asyncio.wait_for(gate.wait_for_final_quiet_window(), timeout=0.2)


@pytest.mark.asyncio
async def test_final_submit_permit_is_consumed_by_one_final_control_event() -> None:
    request = publish_request()
    page = GatePage()
    gate = BrowserActionGate(PublishSession("attempt-final", request), page, request.account)

    gate.arm_final_submit()
    gate.set_expected_target('button:has-text("预览并发布")')
    await gate.before_write("click")
    assert gate._current_final_write is True
    assert page.evaluate_args[-1][0]["permit"] is True
    assert page.evaluate_args[-1][0]["events"] == {
        "pointerdown": 1,
        "mousedown": 1,
        "pointerup": 1,
        "mouseup": 1,
        "click": 1,
        "submit": 1,
    }
    page.final_consumed = True
    await gate.after_write()
    assert gate._current_final_write is False

    await gate.before_write()
    assert gate._current_final_write is False
    assert page.evaluate_args[-1][0]["permit"] is False
    await gate.after_write()


@pytest.mark.asyncio
async def test_each_final_permit_has_fresh_epoch_and_bound_contract() -> None:
    request = publish_request()
    page = GatePage()
    gate = BrowserActionGate(PublishSession("attempt-final-epoch", request), page, request.account)

    gate.arm_final_submit()
    gate.set_expected_target("#publish")
    await gate.before_write("click")
    first = page.evaluate_args[-1][0]
    assert first["epoch"] == 1
    assert first["target"] == "#publish"
    assert first["origin"] == "trusted"
    page.final_consumed = True
    await gate.after_write()

    gate.arm_final_submit()
    await gate.before_write("evaluate")
    second = page.evaluate_args[-1][0]
    assert second["epoch"] == 2
    assert second["events"] == {"click": 1, "submit": 1}
    assert second["origin"] == "synthetic"
    page.final_consumed = True
    await gate.after_write()


@pytest.mark.asyncio
async def test_bilibili_final_permit_is_written_and_consumed_in_target_iframe() -> None:
    _register_supported_publishers()

    class FrameRoot:
        def __init__(self) -> None:
            self.states: list[dict[str, object]] = []
            self.consumed = False

        async def evaluate(self, script: str, *args: object, **_kwargs: object) -> object:
            if args and isinstance(args[0], dict):
                self.states.append(args[0])
            if "const consumed" in script:
                return self.consumed
            return None

    class Frame:
        def __init__(self, root: FrameRoot) -> None:
            self.root = root

        def locator(self, selector: str) -> FrameRoot:
            assert selector == "html"
            return self.root

    class Page(GatePage):
        def __init__(self) -> None:
            super().__init__()
            self.frame_root = FrameRoot()

        def frame_locator(self, selector: str) -> Frame:
            assert selector == "iframe[src*='york/read-editor']"
            return Frame(self.frame_root)

    request = publish_request()
    request.platform_code = "bilibili"
    request.account.platform_code = "bilibili"
    page = Page()
    gate = BrowserActionGate(PublishSession("attempt-bilibili-frame", request), page, request.account)
    gate.arm_final_submit()
    gate.set_expected_target("#final")
    await gate.before_write("click")
    assert page.frame_root.states[-1]["permit"] is True
    assert page.frame_root.states[-1]["target"] == "#final"
    page.frame_root.consumed = True
    await gate.after_write()
    assert gate.final_submit_armed is False


@pytest.mark.asyncio
async def test_bilibili_iframe_final_click_is_one_shot_in_isolated_chrome() -> None:
    playwright = pytest.importorskip("playwright.async_api")
    chrome = Path("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
    if not chrome.is_file():
        pytest.skip("Chrome is not installed")
    _register_supported_publishers()
    request = publish_request()
    request.platform_code = "bilibili"
    request.account.platform_code = "bilibili"
    session = PublishSession("bilibili-iframe-guard", request)
    async with playwright.async_playwright() as runtime:
        browser = await runtime.chromium.launch(
            executable_path=str(chrome), headless=True, args=["--no-sandbox"]
        )
        try:
            context = await browser.new_context()
            page = await context.new_page()
            gate = BrowserActionGate(session, page, request.account)
            await gate.install()
            frame_html = (
                '<button id="publish">发布</button>'
                '<script>window.__submitted=0;document.querySelector("#publish")'
                '.addEventListener("click",()=>window.__submitted++);</script>'
            )
            html = (
                '<iframe src="https://member.bilibili.com/york/read-editor" '
                f'srcdoc="{frame_html.replace(chr(34), "&quot;")}"></iframe>'
            )
            await page.goto("data:text/html;charset=utf-8," + quote(html))
            final = page.frame_locator("iframe[src*='york/read-editor']").locator("#publish")
            await final.click()
            assert await final.evaluate("element => element.ownerDocument.defaultView.__submitted") == 0

            gate.last_human_at = 0.0
            gate.arm_final_submit()
            await gate.before_write("click", (), final)
            try:
                await final.click()
                await final.click()
            finally:
                await gate.after_write()
            assert await final.evaluate("element => element.ownerDocument.defaultView.__submitted") == 1
            await gate.close()
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_bilibili_final_permit_fails_closed_without_iframe_guard() -> None:
    _register_supported_publishers()

    class Page(GatePage):
        def frame_locator(self, _selector: str) -> object:
            raise RuntimeError("iframe unavailable")

    request = publish_request()
    request.platform_code = "bilibili"
    request.account.platform_code = "bilibili"
    gate = BrowserActionGate(PublishSession("attempt-bilibili-missing", request), Page(), request.account)
    gate.arm_final_submit()
    gate.set_expected_target("#final")
    with pytest.raises(RuntimeError, match="iframe 启用提交守卫"):
        await gate.before_write("click")
    assert not gate._write_lock.locked()


@pytest.mark.asyncio
async def test_trusted_final_write_without_target_or_point_fails_closed() -> None:
    request = publish_request()
    page = GatePage()
    gate = BrowserActionGate(PublishSession("attempt-final-unbound", request), page, request.account)
    gate.arm_final_submit()

    with pytest.raises(RuntimeError, match="无法绑定最终提交控件"):
        await gate.before_write("click")
    assert not gate.agent_writing
    assert not gate._write_lock.locked()


@pytest.mark.asyncio
async def test_split_mouse_gesture_keeps_final_permit_until_up_click() -> None:
    request = publish_request()
    page = GatePage()
    gate = BrowserActionGate(PublishSession("attempt-split-final", request), page, request.account)
    gate.arm_final_submit()

    await gate.before_write("move", (120, 240))
    await gate.after_write()
    assert gate.final_submit_armed is True

    await gate.before_write("down")
    assert page.evaluate_args[-1][0]["point"] == {"x": 120.0, "y": 240.0}
    # pointerdown binds the gesture but must not consume its permit.
    page.final_consumed = False
    await gate.after_write()
    assert gate.final_submit_armed is True

    await gate.before_write("up")
    assert page.evaluate_args[-1][0]["permit"] is True
    assert page.evaluate_args[-1][0]["events"] == {
        "pointerup": 1,
        "mouseup": 1,
        "click": 1,
        "submit": 1,
    }
    assert page.evaluate_args[-1][0]["point"] == {"x": 120.0, "y": 240.0}
    page.final_consumed = True
    await gate.after_write()
    assert gate.final_submit_armed is False


@pytest.mark.asyncio
async def test_human_activity_generation_invalidates_armed_final_submit() -> None:
    request = publish_request()
    page = GatePage()
    gate = BrowserActionGate(PublishSession("attempt-race", request), page, request.account)
    gate.arm_final_submit()
    gate.human_generation += 1
    with pytest.raises(RuntimeError, match="检测到人工操作"):
        await gate.before_write("click")
    assert gate.final_submit_armed is False


@pytest.mark.asyncio
async def test_countdown_token_cannot_arm_after_later_human_input(monkeypatch) -> None:
    request = publish_request()
    page = GatePage()
    session = PublishSession("attempt-countdown-token", request)
    gate = BrowserActionGate(session, page, request.account)
    clock = [100.0]

    async def advance(_seconds: float) -> None:
        clock[0] += 1.0

    monkeypatch.setattr("app.desktop_agents.time.monotonic", lambda: clock[0])
    monkeypatch.setattr("app.desktop_agents.asyncio.sleep", advance)
    token = await gate.final_countdown()
    assert token == 0
    assert [
        event.payload.get("remainingSeconds") for event in session.events
        if event.payload.get("autoSubmitPhase") == "countdown"
    ] == [5, 4, 3, 2, 1]
    gate.note_human_activity({"type": "pointerdown"})
    with pytest.raises(RuntimeError, match="授权已失效"):
        gate.arm_final_submit(token)


@pytest.mark.asyncio
async def test_post_countdown_input_reauthorizes_before_browser_write() -> None:
    request = publish_request()
    page = GatePage()
    session = PublishSession("attempt-reauthorize", request)
    gate = BrowserActionGate(session, page, request.account)
    calls = 0

    async def reauthorize() -> None:
        nonlocal calls
        calls += 1
        gate.last_human_at = 0.0
        gate.arm_final_submit(gate.human_generation)

    session.final_reauthorize = reauthorize
    gate.arm_final_submit()
    gate.note_human_activity({"type": "keydown"})
    gate.set_expected_target('button:has-text("预览并发布")')
    await gate.before_write("click")
    assert calls == 1
    assert gate._current_final_write is True
    page.final_consumed = True
    await gate.after_write()


def test_agent_event_budget_only_allows_expected_atomic_events() -> None:
    assert _agent_event_budget("fill") == {"input": 1}
    assert _agent_event_budget("click") == {
        "pointerdown": 1,
        "mousedown": 1,
        "pointerup": 1,
        "mouseup": 1,
        "click": 1,
        "input": 1,
        "change": 1,
        "submit": 1,
    }
    assert _agent_event_budget("type", ("abc",)) == {
        "keydown": 3,
        "keypress": 3,
        "keyup": 3,
        "input": 3,
    }
    assert _agent_event_budget("press", ("Control+a",)) == {
        "keydown": 2,
        "keypress": 1,
        "keyup": 2,
        "input": 1,
        "change": 1,
        "submit": 1,
    }
    assert _agent_event_budget("press", ("Control+Shift+KeyA",))["keydown"] == 3
    assert _agent_event_budget("press", ("Escape",))["keydown"] == 1
    assert _agent_event_budget("insert_text", ("正文",)) == {"input": 1}
    assert _agent_event_budget("up") == {
        "pointerup": 1,
        "mouseup": 1,
        "click": 1,
        "submit": 1,
    }
    assert _agent_event_budget("evaluate") == {}


def test_browser_objects_nested_in_read_results_remain_gated() -> None:
    PlaywrightLocator = type("PlaywrightLocator", (), {"__module__": "playwright.async_api"})
    gate = object()
    wrapped = _wrap_browser_value(
        {"rows": [PlaywrightLocator()], "tuple": (PlaywrightLocator(),)}, gate  # type: ignore[arg-type]
    )
    assert type(wrapped["rows"][0]).__name__ == "GatedBrowserObject"
    assert type(wrapped["tuple"][0]).__name__ == "GatedBrowserObject"


@pytest.mark.asyncio
async def test_awaitable_returning_wrapper_cannot_bypass_write_gate() -> None:
    class Gate:
        def __init__(self) -> None:
            self.calls: list[str] = []

        async def before_write(
            self,
            name: str,
            _args: tuple[object, ...],
            _target: object = None,
        ) -> None:
            self.calls.append("before:" + name)

        async def after_write(self) -> None:
            self.calls.append("after")

    class WrappedAsyncAPI:
        # Deliberately not declared with ``async def``. Patchright has wrappers
        # with this shape, so inspect.iscoroutinefunction(write) is false.
        def write(self):
            async def operation() -> str:
                return "done"

            return operation()

    gate = Gate()
    target = GatedBrowserObject(WrappedAsyncAPI(), gate)  # type: ignore[arg-type]
    assert await target.write() == "done"
    assert gate.calls == ["before:write", "after"]


@pytest.mark.asyncio
@pytest.mark.skipif(
    os.getenv("GEO_DESKTOP_CHROME_TEST") != "1",
    reason="set GEO_DESKTOP_CHROME_TEST=1 to run the isolated system-Chrome gate test",
)
async def test_real_chrome_storage_snapshot_does_not_replace_rotated_values_on_reload() -> None:
    """A platform page may rotate its own session values before reloading."""
    config = desktop_config()
    starter, _ = load_async_playwright(config.driver, get_logger("desktop.storage.test"))
    if starter is None:
        pytest.skip("Patchright runtime unavailable")
    manager = starter()
    playwright = await manager.start()
    browser = None
    try:
        chrome_path = os.getenv("GEO_DESKTOP_CHROME_PATH", "").strip()
        if not chrome_path and sys.platform == "darwin":
            candidate = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
            if os.path.isfile(candidate):
                chrome_path = candidate
        launch: dict[str, object] = {"headless": True}
        if chrome_path:
            launch["executable_path"] = chrome_path
        else:
            launch["channel"] = "chrome"
        browser = await playwright.chromium.launch(**launch)
        context = await browser.new_context()
        try:
            account = Account(
                id=287,
                platform_code="baijiahao",
                cookies=CookieBundle(
                    domain="baijiahao.baidu.com",
                    primaryOrigin="https://baijiahao.baidu.com",
                    cookies=[Cookie(name="BDUSS", value="local-fixture", domain=".baidu.com")],
                    localStorage={"geo_test_local": "legacy"},
                    sessionStorage={"geo_test_session": "legacy"},
                    origins=[OriginStorage(
                        origin="https://baijiahao.baidu.com",
                        localStorage={"geo_test_local": "captured"},
                        sessionStorage={"geo_test_session": "captured"},
                    )],
                ),
            )
            page = await context.new_page()
            await page.add_init_script(_storage_init_script(account))

            async def local_page(route) -> None:
                if route.request.url.endswith("/user-ui/cms/settingInfo"):
                    await route.fulfill(
                        status=200, content_type="application/json",
                        body='{"data":{"name":"真实作者"}}',
                    )
                else:
                    await route.fulfill(status=200, content_type="text/html", body="<!doctype html><title>Local fixture</title>")

            await context.route("**/*", local_page)
            await page.goto("https://baijiahao.baidu.com/builder/rc/edit?type=news")
            assert await page.evaluate("localStorage.getItem('geo_test_local')") == "captured"
            assert await page.evaluate("sessionStorage.getItem('geo_test_session')") == "captured"
            await page.evaluate("""() => {
                localStorage.setItem('geo_test_local', 'rotated');
                sessionStorage.setItem('geo_test_session', 'rotated');
            }""")
            await page.reload()
            assert await page.evaluate("localStorage.getItem('geo_test_local')") == "rotated"
            assert await page.evaluate("sessionStorage.getItem('geo_test_session')") == "rotated"
            health_page = await context.new_page()
            await health_page.add_init_script(desktop_storage_seed_script(account))
            await health_page.goto("https://baijiahao.baidu.com/builder/rc/home")
            assert await health_page.evaluate("localStorage.getItem('geo_test_local')") == "rotated"
            assert await health_page.evaluate("sessionStorage.getItem('geo_test_session')") == "captured"
            await health_page.evaluate("sessionStorage.setItem('geo_test_session', 'rotated')")
            await health_page.reload()
            assert await health_page.evaluate("sessionStorage.getItem('geo_test_session')") == "rotated"
            assert await page.evaluate(desktop_agents._BAIJIA_PROFILE_NAME_JS) == "真实作者"
            from app.baijia_profile import probe_baijiahao_author

            assert await probe_baijiahao_author(page) == ("真实作者", "found")
        finally:
            await context.close()
    finally:
        if browser is not None:
            await browser.close()
        await playwright.stop()


@pytest.mark.asyncio
@pytest.mark.skipif(
    os.getenv("GEO_DESKTOP_CHROME_TEST") != "1",
    reason="set GEO_DESKTOP_CHROME_TEST=1 to run the isolated system-Chrome gate test",
)
async def test_real_chrome_parallel_human_input_and_final_button_guard(tmp_path) -> None:
    """Exercise the injected guard in system Chrome without any platform I/O."""
    chrome_path = os.getenv("GEO_DESKTOP_CHROME_PATH", "").strip()
    if not chrome_path and sys.platform == "darwin":
        candidate = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
        if os.path.isfile(candidate):
            chrome_path = candidate
    if not chrome_path:
        chrome_path = shutil.which("google-chrome") or shutil.which("google-chrome-stable") or ""

    config = desktop_config()
    starter, _ = load_async_playwright(config.driver, get_logger("desktop.publish.test"))
    if starter is None:
        pytest.skip("Patchright runtime unavailable")
    manager = starter()
    playwright = await manager.start()
    browser = None
    context = None
    page = None
    gate = None
    try:
        launch: dict[str, object] = {"headless": True}
        if chrome_path:
            launch["executable_path"] = chrome_path
        else:
            launch["channel"] = "chrome"
        browser = await playwright.chromium.launch(**launch)
        context = await browser.new_context()
        await context.add_cookies(
            [{"name": "sessionid", "value": "account-a", "url": "https://mp.toutiao.com/"}]
        )
        page = await context.new_page()

        async def local_editor(route) -> None:
            await route.fulfill(
                status=200,
                content_type="text/html; charset=utf-8",
                body="""<!doctype html><meta charset=utf-8>
                    <textarea placeholder="请输入标题">标题</textarea>
                    <div class="ProseMirror" contenteditable="true">正文</div>
                    <input id="asset" type="file" accept="image/*">
                    <input id="cover-radio" name="cover" type="radio"><label for="cover-radio">单图</label>
                    <button id="prefinal-submit">提交</button>
                    <form id="publish-form">
                      <button id="publish">预览并发布</button>
                    </form>
                    <button id="confirm">确定</button>""",
            )

        await context.route("https://mp.toutiao.com/**", local_editor)
        request = publish_request()
        request.account.cookies.domain = "mp.toutiao.com"
        request.account.cookies.primaryOrigin = "https://mp.toutiao.com"
        request.account.cookies.cookies[0].domain = "mp.toutiao.com"
        session = PublishSession("real-chrome-gate", request)
        gate = BrowserActionGate(session, page, request.account)
        await gate.install()
        gated_page = GatedBrowserObject(page, gate)
        await gated_page.goto(
            "https://mp.toutiao.com/profile_v4/graphic/publish?article=123",
            wait_until="load",
        )
        await gate.validate_page()
        await page.evaluate(
            """() => {
                window.__geoTestPublished = 0;
                window.__geoTestSubmitted = 0;
                window.__geoTestConfirmed = 0;
                window.__geoTestPrefinal = 0;
                window.__geoEarlyFinal = 0;
                window.addEventListener('click', event => {
                    if (event.target?.closest?.('#publish')) window.__geoEarlyFinal += 1;
                }, true);
                window.addEventListener('pointerup', event => {
                    if (event.target?.closest?.('#publish')) window.__geoEarlyFinal += 1;
                }, true);
                window.addEventListener('keydown', event => {
                    if (event.key === 'Enter' && (event.ctrlKey || event.metaKey)) {
                        window.__geoEarlyFinal += 1;
                    }
                }, true);
                document.querySelector('#prefinal-submit').addEventListener(
                    'click', () => window.__geoTestPrefinal += 1
                );
                document.querySelector('#publish').addEventListener(
                    'click', () => window.__geoTestPublished += 1
                );
                document.querySelector('#publish-form').addEventListener(
                    'submit', event => { event.preventDefault(); window.__geoTestSubmitted += 1; }
                );
                document.querySelector('#confirm').addEventListener(
                    'click', () => window.__geoTestConfirmed += 1
                );
            }"""
        )

        # Agent shortcut chords emit one trusted key pair per modifier plus
        # the base key. They must consume the exact atomic budget instead of
        # being mistaken for human input after the first keydown.
        await gated_page.locator('textarea[placeholder*="标题"]').focus()
        gate.last_human_at = 0.0
        human_generation_before_shortcut = gate.human_generation
        await gated_page.keyboard.press("Control+a")
        assert gate.last_human_at == 0.0
        assert gate.human_generation == human_generation_before_shortcut, [
            (
                event.event_type,
                event.payload,
                time.monotonic() - gate.last_agent_write_at,
                gate._last_agent_action_name,
                gate._last_agent_action_final,
            )
            for event in session.events
        ]

        await gated_page.keyboard.insert_text("Agent 原生输入")
        assert gate.last_human_at == 0.0
        assert gate.human_generation == human_generation_before_shortcut

        # Toutiao cover radios use an atomic check before a trusted label-click
        # fallback. Its click/input/change sequence is Agent activity.
        await gated_page.locator("#cover-radio").check(force=True)
        assert await page.locator("#cover-radio").is_checked()
        assert gate.last_human_at == 0.0
        assert gate.human_generation == human_generation_before_shortcut, [
            (
                event.event_type,
                event.payload,
                time.monotonic() - gate.last_agent_write_at,
                gate._last_agent_action_name,
                gate._last_agent_action_final,
            )
            for event in session.events
        ]

        # Context-level installation protects a newly opened page immediately.
        # The fixed publishers do not use popups, so its creation also revokes
        # primary-page writes until the page is closed.
        popup = await context.new_page()
        await popup.goto(
            "https://mp.toutiao.com/profile_v4/graphic/publish?article=popup",
            wait_until="load",
        )
        await popup.evaluate(
            """() => {
                window.__geoPopupPublished = 0;
                document.querySelector('#publish').addEventListener(
                    'click', () => window.__geoPopupPublished += 1
                );
            }"""
        )
        await popup.locator("#publish").click()
        assert await popup.evaluate("() => window.__geoPopupPublished") == 0
        assert gate.last_human_at > 0
        with pytest.raises(RuntimeError, match="额外浏览器标签页"):
            await gate.validate_page()
        await popup.close()
        await asyncio.sleep(0.05)
        gate.last_human_at = 0.0
        session.control_mode = "agent"
        await gate.validate_page()

        # Generic pre-final dialog controls remain available to a person; only
        # actual final publish controls are intercepted.
        await page.locator("#prefinal-submit").click()
        assert await page.evaluate("() => window.__geoTestPrefinal") == 1

        # A trusted input outside the gate represents a person editing the
        # visible page. The next Agent write continues immediately in parallel.
        await page.locator('textarea[placeholder*="标题"]').fill("人工修改标题")
        await page.wait_for_function(
            "() => Number(document.documentElement.getAttribute('data-geo-human-generation') || '0') > 0"
        )
        assert await page.locator("#__geo_agent_banner").count() == 0
        assert gate.last_human_at == 0.0
        assert session.control_mode == "agent"
        title_activity_generation = gate.human_generation
        await asyncio.wait_for(
            gated_page.locator('.ProseMirror[contenteditable="true"]').fill("Agent 下一步"),
            timeout=1.5,
        )
        assert await page.locator('.ProseMirror[contenteditable="true"]').inner_text() == "Agent 下一步"

        # File selection is also observed without stopping the Agent.
        upload = tmp_path / "manual-cover.png"
        upload.write_bytes(b"local-test-image")
        gate.last_human_at = 0.0
        before_upload_fingerprint = await _content_fingerprint(page, "toutiao", 9)
        await page.locator("#asset").set_input_files(str(upload))
        await page.wait_for_function(
            """before => Number(document.documentElement.getAttribute('data-geo-human-generation') || '0') > before""",
            arg=title_activity_generation,
        )
        assert await page.locator("#__geo_agent_banner").count() == 0
        assert gate.last_human_at == 0.0
        assert gate.human_generation > title_activity_generation
        assert await _content_fingerprint(page, "toutiao", 9) != before_upload_fingerprint
        await asyncio.wait_for(
            gated_page.locator('textarea[placeholder*="标题"]').fill("图片介入后的 Agent 写入"),
            timeout=1.5,
        )

        # Human activity during the countdown cancels that submission window.
        countdown = asyncio.create_task(gate.final_countdown())
        await asyncio.sleep(0.25)
        assert await page.locator("#__geo_agent_banner").count() == 0
        await page.locator('textarea[placeholder*="标题"]').click()
        assert await asyncio.wait_for(countdown, timeout=1.5) is None
        assert session.events[-1].payload["autoSubmitPhase"] == "interrupted"

        # A human/trusted click cannot trigger final submit. Exactly one gated
        # click armed by the coordinator can pass, and later clicks stay blocked.
        gate.last_human_at = 0.0
        await page.locator("#publish").click()
        assert await page.evaluate("() => window.__geoTestPublished") == 0

        assert await page.evaluate("() => window.__geoTestSubmitted") == 0
        await page.locator("#publish").press("Enter")
        assert await page.evaluate("() => window.__geoTestPublished") == 0
        assert await page.evaluate("() => window.__geoTestSubmitted") == 0
        await page.locator('.ProseMirror[contenteditable="true"]').press("Control+Enter")
        assert await page.evaluate("() => window.__geoEarlyFinal") == 0
        gate.last_human_at = 0.0
        gate.arm_final_submit()
        await gate.before_write("click", (), page.locator("#publish"))
        try:
            await page.locator("#publish").click()
            # Even while the atomic write token still exists, a second final
            # gesture cannot reuse the one-shot permit.
            await page.locator("#publish").click()
        finally:
            await gate.after_write()
        assert await page.evaluate("() => window.__geoTestPublished") == 1
        assert await page.evaluate("() => window.__geoTestSubmitted") == 1

        # New pages created after final phase starts inherit the generic
        # confirmation guard as well; bare 确定 cannot be used as a bypass.
        final_popup = await context.new_page()
        await final_popup.goto(
            "https://mp.toutiao.com/profile_v4/graphic/publish?article=final-popup",
            wait_until="load",
        )
        assert (
            await final_popup.locator("html").get_attribute("data-geo-agent-final-phase")
            == "1"
        )
        await final_popup.evaluate(
            """() => {
                window.__geoPopupConfirmed = 0;
                document.querySelector('#confirm').addEventListener(
                    'click', () => window.__geoPopupConfirmed += 1
                );
            }"""
        )
        await final_popup.locator("#confirm").click()
        assert await final_popup.evaluate("() => window.__geoPopupConfirmed") == 0
        await final_popup.close()
        gate.last_human_at = 0.0
        await gate.validate_page()

        # The protected final phase survives a navigation caused by primary
        # submit, so a bare 确定 confirmation cannot be raced by a person.
        await gated_page.goto(
            "https://mp.toutiao.com/profile_v4/graphic/publish?article=123&confirm=1",
            wait_until="load",
        )
        assert await page.locator("html").get_attribute("data-geo-agent-final-phase") == "1"
        await page.evaluate(
            """() => {
                window.__geoTestConfirmed = 0;
                window.__geoTestPublished = 0;
                document.querySelector('#confirm').addEventListener(
                    'click', () => window.__geoTestConfirmed += 1
                );
                document.querySelector('#publish').addEventListener(
                    'click', () => window.__geoTestPublished += 1
                );
            }"""
        )
        await page.locator("#confirm").click()
        assert await page.evaluate("() => window.__geoTestConfirmed") == 0
        gate.last_human_at = 0.0
        gate.arm_final_submit()
        await gated_page.locator("#confirm").click()
        assert await page.evaluate("() => window.__geoTestConfirmed") == 1
        await page.locator("#publish").click()
        assert await page.evaluate("() => window.__geoTestPublished") == 0
    finally:
        if gate is not None:
            await gate.close()
        if page is not None:
            await page.close()
        if context is not None:
            await context.close()
        if browser is not None:
            await browser.close()
        await playwright.stop()


@pytest.mark.asyncio
async def test_toutiao_second_system_preflight_needs_dedicated_one_time_ack() -> None:
    request = publish_request()
    request = request.model_copy(update={
        "opts": request.opts.model_copy(update={"dry_run": True})
    })
    session = PublishSession("toutiao-recheck", request)
    agents = DesktopPublishAgents(pool=object())
    agents.session = session

    with pytest.raises(ValueError, match="当前不可确认"):
        await agents.toutiao_preflight_ack(session.session_id)
    await agents.pause(session.session_id)
    await agents.resume(session.session_id)
    assert not session.toutiao_recheck_event.is_set()

    session.toutiao_recheck_requested = True
    await agents.pause(session.session_id)
    with pytest.raises(ValueError, match="当前不可确认"):
        await agents.toutiao_preflight_ack(session.session_id)
    await agents.resume(session.session_id)
    assert await agents.toutiao_preflight_ack(session.session_id) == {"ok": True}
    assert session.toutiao_recheck_event.is_set()
    with pytest.raises(ValueError, match="当前不可确认"):
        await agents.toutiao_preflight_ack(session.session_id)


@pytest.mark.asyncio
async def test_toutiao_list_clear_waits_for_system_recheck_before_editor(
    monkeypatch,
) -> None:
    class Page:
        context = object()

        async def add_init_script(self, _script: str) -> None:
            return None

        def is_closed(self) -> bool:
            return False

        async def close(self) -> None:
            return None

    class Identity:
        async def apply_cookies(self, _cookies) -> None:
            return None

        async def new_page(self) -> Page:
            return Page()

    class Pool:
        async def acquire(self, *_args, **_kwargs):
            return type("Lease", (), {"context": Identity()})()

        async def discard(self, _lease) -> None:
            return None

    async def clear(_page, _subject_hash, _title):
        return ToutiaoListCheck("clear")

    opened_editor: list[bool] = []

    async def forbidden_bootstrap(*_args):
        opened_editor.append(True)

    monkeypatch.setattr(desktop_agents, "inspect_toutiao_no_duplicate", clear)
    monkeypatch.setattr(desktop_agents, "_register_supported_publishers", lambda: None)
    monkeypatch.setattr(desktop_agents.registry, "get", lambda _code: object())
    monkeypatch.setattr(PlatformPublisherAgent, "bootstrap_editor", forbidden_bootstrap)
    request = publish_request()
    agents = DesktopPublishAgents(pool=Pool())  # type: ignore[arg-type]
    await agents.start({
        "sessionId": "toutiao-recheck-wait",
        "platformCode": "toutiao",
        "dryRun": True,
        "account": request.account.model_dump(mode="json"),
        "article": request.article.model_dump(mode="json"),
        "assets": [],
    })
    for _ in range(100):
        if agents.session is not None and agents.session.toutiao_recheck_requested:
            break
        await asyncio.sleep(0)
    assert agents.session is not None
    assert agents.session.toutiao_recheck_requested
    assert not agents.session.toutiao_recheck_event.is_set()
    assert opened_editor == []
    await agents.pause("toutiao-recheck-wait")
    with pytest.raises(DesktopPublishFailure, match="安全基线尚未建立"):
        await agents.resume("toutiao-recheck-wait")
    assert not agents.session.toutiao_recheck_event.is_set()
    assert opened_editor == []
    await agents.close("toutiao-recheck-wait")
