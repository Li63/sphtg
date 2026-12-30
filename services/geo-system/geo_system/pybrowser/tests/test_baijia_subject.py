"""Baijiahao author binding uses only one authenticated page response."""

from __future__ import annotations

import asyncio
import hashlib
import json
import shutil
import subprocess
from types import SimpleNamespace
from unittest.mock import AsyncMock, Mock

import pytest

from app.baijia_subject import (
    BaijiaSubjectObserver,
    hash_baijiahao_subject,
    unique_baijiahao_editor_page,
)
from app import baijia_subject as baijia_subject_mod
from app.errors import PlatformDownError
from app.login_service import (
    LoginOpenParams, LoginPhase, LoginService, LoginSession, LoginStatus,
)
from app.publishers.baijiahao import BaijiahaoPublisher
from app.schemas import Cookie, CookieBundle


_EDITOR = "https://baijiahao.baidu.com/builder/rc/edit?type=news"
_PROFILE = "https://baijiahao.baidu.com/user-ui/cms/settingInfo"
_UID = "a" * 32


class _Context:
    def __init__(self) -> None:
        self.pages = []
        self.listeners = {}
        self.callback = None

    def on(self, event, callback):
        self.listeners.setdefault(event, []).append(callback)
        if event == "response":
            self.callback = self.dispatch

    def remove_listener(self, event, callback):
        self.listeners[event].remove(callback)
        if event == "response" and not self.listeners[event]:
            self.callback = None

    def emit(self, event, value):
        for callback in tuple(self.listeners.get(event, [])):
            callback(value)

    def begin(self, page, url=_PROFILE):
        request = SimpleNamespace(url=url, frame=page.main_frame)
        self.emit("request", request)
        return request

    def deliver(self, page, request, response):
        response.request = request
        response.frame = page.main_frame
        self.emit("response", response)

    def dispatch(self, response):
        page = self.pages[-1]
        request = self.begin(page, response.url)
        self.deliver(page, request, response)


class _Page:
    def __init__(self, context: _Context, url: str = _EDITOR, uid: str = _UID):
        self.context = context
        self.url = url
        self.uid = uid
        self.profile_result = None
        self.profile_results = None
        self.profile_reads = 0
        self.probe_result = ""
        self.uid_category = "response_uid_shape"
        self.settled_refresh_calls = 0
        self.settled_refresh_hook = None
        self.listeners = {}
        self.main_frame = SimpleNamespace(page=self)
        context.pages.append(self)

    def on(self, event, callback):
        self.listeners.setdefault(event, []).append(callback)

    def remove_listener(self, event, callback):
        self.listeners[event].remove(callback)

    def navigate(self, url):
        self.url = url
        for callback in tuple(self.listeners.get("framenavigated", [])):
            callback(self.main_frame)

    def is_closed(self):
        return False

    async def evaluate(self, script, *args):
        if script == baijia_subject_mod._PROBE_MISSING_UID_JS:
            assert len(args) == 1
            return self.probe_result
        if script == baijia_subject_mod._READ_EDITOR_UID_CATEGORY_JS:
            return self.uid_category
        if script == baijia_subject_mod._REFRESH_SETTLED_EDITOR_AUTHOR_JS:
            self.settled_refresh_calls += 1
            if callable(self.settled_refresh_hook):
                return self.settled_refresh_hook(self)
            return False
        assert "window.user_id" in script
        if "fetch('/user-ui/cms/settingInfo'" in script:
            self.profile_reads += 1
            if self.profile_results is not None:
                return self.profile_results.pop(0)
            return self.profile_result
        return self.uid


class _Response:
    def __init__(self, payload, *, url: str = _PROFILE, status: int = 200):
        self.url = url
        self.status = status
        self.payload = payload

    async def json(self):
        return self.payload


def _profile(name: str = "已核验作者", **overrides):
    data = {"name": name, "proxy_list": [], "proxy_info": [], "new_uc_id": 0}
    data.update(overrides)
    return {"errno": 0, "data": data}



def _recovered(name: str = "已核验作者", uid: str = _UID, **overrides):
    return {
        "state": "ok", "uidBefore": uid, "uidAfter": uid,
        "payload": _profile(name, **overrides),
    }


def test_prewrite_profile_read_requires_exact_author_and_stable_uid():
    async def scenario():
        context = _Context()
        page = _Page(context)
        observer = BaijiaSubjectObserver(page)
        page.profile_result = _recovered()
        subject, name = await observer.recover_authenticated_subject(
            page, "已核验作者"
        )
        assert name == "已核验作者"
        assert subject == _UID + "." + hashlib.sha256(name.encode()).hexdigest()
        assert await observer.result(page) == (subject, name)
        observer.close()

    asyncio.run(scenario())


@pytest.mark.parametrize(
    ("evidence", "expected_reason"),
    [
        (_recovered("错误账号"), "name_mismatch"),
        (_recovered(proxy_list=[{"name": "矩阵账号"}]), "payload_invalid"),
        (_recovered(proxy_info=[{"name": "代理账号"}]), "payload_invalid"),
        (_recovered(new_uc_id=1), "payload_invalid"),
        (_recovered(uid=None), "uid_missing"),
        (_recovered(uid=123), "uid_type"),
        (_recovered(uid="bad"), "uid_shape"),
        ({**_recovered(), "uidAfter": None}, "uid_missing"),
        ({**_recovered(), "uidAfter": 123}, "uid_type"),
        ({**_recovered(), "uidAfter": "bad"}, "uid_shape"),
        ({**_recovered(), "uidAfter": "b" * 32}, "uid_changed"),
        ({"state": "response_invalid"}, "response_invalid"),
        ({"state": "route_unconfirmed"}, "route_unconfirmed"),
        ({"state": "account_mode_corp"}, "account_mode_corp"),
        ({"state": "account_mode_missing"}, "account_mode_missing"),
        ({"state": "account_mode_other"}, "account_mode_other"),
        ({"state": "uid_missing"}, "uid_missing"),
        ({"state": "uid_type"}, "uid_type"),
        ({"state": "uid_shape"}, "uid_shape"),
        ({"state": "uid_unconfirmed"}, "uid_unconfirmed"),
    ],
)
def test_prewrite_profile_read_rejects_unsafe_evidence(
    monkeypatch, evidence, expected_reason,
):
    async def scenario():
        monkeypatch.setattr(baijia_subject_mod, "_UID_READY_WAIT_SECONDS", 0.0)
        context = _Context()
        page = _Page(context)
        page.profile_result = evidence
        observer = BaijiaSubjectObserver(page)
        assert await observer.recover_authenticated_subject(
            page, "已核验作者"
        ) == ("", "")
        assert observer.failure_reason(page) == expected_reason
        observer.close()

    asyncio.run(scenario())


def test_prewrite_profile_read_waits_for_account_mode_initialization():
    async def scenario():
        context = _Context()
        page = _Page(context)
        page.profile_results = [
            {"state": "account_mode_missing"},
            _recovered(),
        ]
        observer = BaijiaSubjectObserver(page)
        subject, name = await observer.recover_authenticated_subject(
            page, "已核验作者"
        )
        assert subject.startswith(_UID + ".")
        assert name == "已核验作者"
        assert page.profile_reads == 2
        observer.close()

    asyncio.run(scenario())


def test_prewrite_profile_read_waits_for_delayed_editor_uid(monkeypatch):
    async def scenario():
        context = _Context()
        page = _Page(context)
        page.profile_results = [
            {"state": "uid_unconfirmed"},
            _recovered(),
        ]
        observer = BaijiaSubjectObserver(page)
        monkeypatch.setattr(baijia_subject_mod, "_UID_READY_WAIT_SECONDS", 0.1)
        subject, name = await observer.recover_authenticated_subject(
            page, "已核验作者"
        )
        assert subject.startswith(_UID + ".")
        assert name == "已核验作者"
        assert page.profile_reads == 2
        assert await observer.result(page) == (subject, name)
        observer.close()

    asyncio.run(scenario())


def test_missing_mode_recovery_waits_for_delayed_editor_uid(monkeypatch):
    async def scenario():
        context = _Context()
        page = _Page(context)
        page.profile_results = [
            {"state": "account_mode_missing"},
            {"state": "uid_unconfirmed"},
            _recovered(),
        ]
        observer = BaijiaSubjectObserver(page)
        monkeypatch.setattr(baijia_subject_mod, "_MODE_READY_WAIT_SECONDS", 0.0)
        monkeypatch.setattr(baijia_subject_mod, "_UID_READY_WAIT_SECONDS", 0.1)
        subject, name = await observer.recover_authenticated_subject(
            page, "已核验作者"
        )
        assert subject.startswith(_UID + ".")
        assert name == "已核验作者"
        assert page.profile_reads == 3
        assert await observer.result(page) == (subject, name)
        observer.close()

    asyncio.run(scenario())


@pytest.mark.parametrize("state", ["uid_missing", "uid_type", "uid_shape", "uid_unconfirmed"])
def test_delayed_editor_uid_timeout_still_blocks_writing(monkeypatch, state):
    async def scenario():
        context = _Context()
        page = _Page(context)
        page.profile_results = [{"state": state}] * 20
        observer = BaijiaSubjectObserver(page)
        monkeypatch.setattr(baijia_subject_mod, "_UID_READY_WAIT_SECONDS", 0.05)
        assert await observer.recover_authenticated_subject(
            page, "已核验作者"
        ) == ("", "")
        assert observer.failure_reason(page) == state
        assert page.profile_reads >= 2
        assert await observer.result(page) == ("", "")
        observer.close()

    asyncio.run(scenario())


@pytest.mark.parametrize(
    ("profile", "allowed"),
    [
        (_recovered(), True),
        (_recovered("错误作者"), False),
        (_recovered(proxy_list=[{"name": "代理"}]), False),
        (_recovered(proxy_info=[{"name": "矩阵"}]), False),
        (_recovered(new_uc_id=1), False),
        (_recovered(uid="bad"), False),
        ({"state": "account_mode_corp"}, False),
    ],
)
def test_missing_account_mode_requires_strict_first_party_author(
    monkeypatch, profile, allowed,
):
    async def scenario():
        context = _Context()
        page = _Page(context)
        page.profile_results = [{"state": "account_mode_missing"}, profile]
        observer = BaijiaSubjectObserver(page)
        monkeypatch.setattr(baijia_subject_mod, "_MODE_READY_WAIT_SECONDS", 0.0)
        subject, name = await observer.recover_authenticated_subject(
            page, "已核验作者"
        )
        assert bool(subject) is allowed
        if allowed:
            assert name == "已核验作者"
            assert await observer.result(page) == (subject, name)
        else:
            assert await observer.result(page) == ("", "")
        observer.close()

    asyncio.run(scenario())


def test_missing_mode_recovery_rejects_concurrent_conflicting_author(monkeypatch):
    async def scenario():
        context = _Context()
        page = _Page(context)
        page.profile_results = [
            {"state": "account_mode_missing"}, _recovered(),
        ]
        observer = BaijiaSubjectObserver(page)
        monkeypatch.setattr(baijia_subject_mod, "_MODE_READY_WAIT_SECONDS", 0.0)
        original_evaluate = page.evaluate

        async def with_concurrent_response(script):
            if script == baijia_subject_mod._FETCH_EDITOR_PROFILE_UNSET_MODE_JS:
                context.callback(_Response(_profile("另一个作者")))
            return await original_evaluate(script)

        page.evaluate = with_concurrent_response
        assert await observer.recover_authenticated_subject(
            page, "已核验作者"
        ) == ("", "")
        assert await observer.result(page) == ("", "")
        observer.close()

    asyncio.run(scenario())


def test_prewrite_profile_read_never_falls_through_corporate_mode():
    async def scenario():
        context = _Context()
        page = _Page(context)
        page.profile_results = [
            {"state": "account_mode_corp"},
            _recovered(),
        ]
        observer = BaijiaSubjectObserver(page)
        assert await observer.recover_authenticated_subject(
            page, "已核验作者"
        ) == ("", "")
        assert observer.failure_reason(page) == "account_mode_corp"
        assert page.profile_reads == 1
        observer.close()

    asyncio.run(scenario())


def test_prewrite_profile_read_rejects_old_generation_and_invalid_site_response():
    async def scenario():
        context = _Context()
        page = _Page(context)
        observer = BaijiaSubjectObserver(page)
        page.profile_result = _recovered()
        original_evaluate = page.evaluate

        async def changed_page(script):
            value = await original_evaluate(script)
            page.navigate(_EDITOR)
            return value

        page.evaluate = changed_page
        assert await observer.recover_authenticated_subject(
            page, "已核验作者"
        ) == ("", "")
        assert observer.failure_reason(page) == "page_changed"
        page.evaluate = original_evaluate
        context.callback(_Response(_profile(proxy_list=[{"name": "矩阵账号"}])))
        assert await observer.result(page) == ("", "")
        assert await observer.recover_authenticated_subject(
            page, "已核验作者"
        ) == ("", "")
        observer.close()

    asyncio.run(scenario())


def test_prewrite_profile_read_requires_unique_editor_tab():
    async def scenario():
        context = _Context()
        page = _Page(context)
        page.profile_result = _recovered()
        _Page(context)
        observer = BaijiaSubjectObserver(page)
        assert await observer.recover_authenticated_subject(
            page, "已核验作者"
        ) == ("", "")
        observer.close()

    asyncio.run(scenario())


def test_subject_requires_one_simple_authenticated_author():
    async def scenario():
        context = _Context()
        page = _Page(context)
        observer = BaijiaSubjectObserver(page)
        context.callback(_Response(_profile()))
        subject, name = await observer.result(page)
        assert name == "已核验作者"
        assert subject == _UID + "." + hashlib.sha256(name.encode()).hexdigest()
        assert hash_baijiahao_subject(subject) == hashlib.sha256(
            b"baijiahao\0" + subject.encode("ascii")
        ).hexdigest()
        observer.close()
        assert context.callback is None

    asyncio.run(scenario())


def test_wait_result_accepts_delayed_first_party_editor_response():
    async def scenario():
        context = _Context()
        page = _Page(context)
        observer = BaijiaSubjectObserver(page)

        async def deliver_later():
            await asyncio.sleep(0.01)
            context.callback(_Response(_profile()))

        delivery = asyncio.create_task(deliver_later())
        subject, name = await observer.wait_result(page, timeout=0.5)
        await delivery
        assert subject == _UID + "." + hashlib.sha256(name.encode()).hexdigest()
        observer.close()

    asyncio.run(scenario())


def test_wait_result_does_not_reuse_old_page_generation():
    async def scenario():
        context = _Context()
        page = _Page(context)
        observer = BaijiaSubjectObserver(page)
        context.callback(_Response(_profile()))
        assert (await observer.wait_result(page, timeout=0.01))[0]
        page.navigate(_EDITOR)
        assert await observer.wait_result(page, timeout=0.01) == ("", "")
        observer.close()

    asyncio.run(scenario())


@pytest.mark.parametrize(
    "payload",
    [
        {"errno": 401, "data": {"name": "伪造作者", "proxy_list": [], "proxy_info": []}},
        _profile(name=""),
        _profile(proxy_list=[{"name": "另一个作者"}]),
        _profile(proxy_info=[{"name": "另一个作者"}]),
        _profile(new_uc_id=1),
        _profile(new_uc_id=None),
        _profile(new_uc_id="0"),
        _profile(new_uc_id=False),
        {"errno": 0, "data": {"name": "作者", "proxy_list": []}},
        {"errno": False, "data": {"name": "作者", "proxy_list": [], "proxy_info": []}},
    ],
)
def test_subject_rejects_unbound_or_ambiguous_profile(payload):
    async def scenario():
        context = _Context()
        page = _Page(context)
        observer = BaijiaSubjectObserver(page)
        context.callback(_Response(payload))
        assert await observer.result(page) == ("", "")
        observer.close()

    asyncio.run(scenario())


def test_subject_rejects_foreign_response_changed_author_and_wrong_editor():
    async def scenario():
        context = _Context()
        page = _Page(context)
        observer = BaijiaSubjectObserver(page)
        context.callback(_Response(_profile("作者甲"), url="https://other.example/user-ui/cms/settingInfo"))
        assert await observer.result(page) == ("", "")
        context.callback(_Response(_profile("作者甲")))
        context.callback(_Response(_profile("作者乙")))
        assert await observer.result(page) == ("", "")
        page.url = "https://baijiahao.baidu.com/builder/rc/home"
        assert await observer.result(page) == ("", "")
        observer.close()

    asyncio.run(scenario())


def test_subject_rejects_bad_page_uid_and_duplicate_editor_tabs():
    async def scenario():
        context = _Context()
        page = _Page(context, uid="bad")
        observer = BaijiaSubjectObserver(page)
        context.callback(_Response(_profile()))
        assert await observer.result(page) == ("", "")
        assert unique_baijiahao_editor_page(page) is page
        _Page(context)
        assert unique_baijiahao_editor_page(page) is None
        observer.close()

    asyncio.run(scenario())


@pytest.mark.parametrize(("payload", "status", "uid", "category"), [
    (_profile(), 503, _UID, "response_http_invalid"),
    ({"errno": 1}, 200, _UID, "response_author_missing"),
    (_profile(), 200, "", "response_uid_missing"),
])
def test_passive_subject_response_records_precise_prewrite_stop(
    monkeypatch: pytest.MonkeyPatch, payload, status: int, uid: str, category: str,
) -> None:
    async def scenario():
        monkeypatch.setattr(baijia_subject_mod, "_UID_READY_WAIT_SECONDS", 0.0)
        context = _Context()
        page = _Page(context, uid=uid)
        if not uid:
            page.uid_category = "response_uid_missing"
        observer = BaijiaSubjectObserver(page)
        context.callback(_Response(payload, status=status))
        assert await observer.result(page) == ("", "")
        assert observer.failure_reason(page) == category
        observer.close()

    asyncio.run(scenario())


@pytest.mark.asyncio
async def test_page_owned_author_response_waits_for_late_editor_uid(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(baijia_subject_mod, "_UID_READY_WAIT_SECONDS", 0.2)
    context = _Context()
    page = _Page(context, uid="")
    page.uid_category = "response_uid_missing"
    observer = BaijiaSubjectObserver(page)
    context.callback(_Response(_profile()))

    async def initialize_uid() -> None:
        await asyncio.sleep(0.02)
        page.uid = _UID

    asyncio.create_task(initialize_uid())
    subject, name = await observer.result(page)
    assert subject.startswith(_UID + ".")
    assert name == "已核验作者"
    observer.close()


def test_same_page_same_uid_navigation_invalidates_prior_author():
    async def scenario():
        context = _Context()
        page = _Page(context)
        observer = BaijiaSubjectObserver(page)
        context.callback(_Response(_profile()))
        original, _ = await observer.result(page)
        assert original
        page.navigate(_EDITOR)
        assert await observer.result(page) == ("", "")
        context.callback(_Response(_profile()))
        assert await observer.result(page) == (original, "已核验作者")
        observer.close()

    asyncio.run(scenario())


def test_spa_route_switch_back_same_page_same_uid_requires_fresh_response():
    async def scenario():
        context = _Context()
        page = _Page(context)
        observer = BaijiaSubjectObserver(page)
        context.callback(_Response(_profile()))
        assert (await observer.result(page))[0]
        page.navigate("https://baijiahao.baidu.com/builder/rc/home")
        page.navigate(_EDITOR)
        assert await observer.result(page) == ("", "")
        observer.close()

    asyncio.run(scenario())


def test_delayed_prior_document_response_cannot_rebind_same_uid():
    async def scenario():
        context = _Context()
        page = _Page(context)
        observer = BaijiaSubjectObserver(page)
        old_request = context.begin(page)
        page.navigate(_EDITOR)
        context.deliver(page, old_request, _Response(_profile()))
        assert await observer.result(page) == ("", "")
        context.callback(_Response(_profile()))
        assert (await observer.result(page))[0]
        observer.close()

    asyncio.run(scenario())


def test_subject_change_after_binding_is_rejected_before_write():
    async def scenario():
        context = _Context()
        page = _Page(context)
        observer = BaijiaSubjectObserver(page)
        context.callback(_Response(_profile()))
        original, _name = await observer.result(page)
        publisher = BaijiahaoPublisher()
        publisher._online_subject_observer = observer
        publisher._online_subject_hash = hash_baijiahao_subject(original)
        await publisher._assert_online_subject(page)
        page.uid = "b" * 32
        with pytest.raises(PlatformDownError, match="账号主体与认领账号不一致"):
            await publisher._assert_online_subject(page)
        observer.close()

    asyncio.run(scenario())


def test_login_collect_returns_subject_only_after_complete_authenticated_bundle():
    async def scenario():
        context = _Context()
        page = _Page(context)
        observer = BaijiaSubjectObserver(page)
        context.callback(_Response(_profile()))

        async def collect_bundle(_page, _home_url):
            return CookieBundle(
                domain="baijiahao.baidu.com",
                primaryOrigin="https://baijiahao.baidu.com",
                cookies=[Cookie(name="BDUSS", value="authenticated", domain=".baidu.com")],
            )

        service = LoginService(
            bundle_collector=collect_bundle,
            collect_account_name=False,
            collect_platform_subject=True,
        )
        session = LoginSession(
            session_id="baijia-subject",
            req=LoginOpenParams(
                platform_code="baijiahao",
                login_url=_EDITOR,
                home_url=_EDITOR,
                allowed_origins=["https://baijiahao.baidu.com"],
                auth_cookie_names=["BDUSS"],
                collect_platform_subject=True,
            ),
            account_id=-1,
            page=page,
            capture_baijia_subject=True,
            baijia_subject_observer=observer,
        )
        service.sessions[session.session_id] = session
        result = await service.collect(session.session_id)
        assert result.complete
        assert result.platform_subject.startswith(_UID + ".")
        assert result.account_name == "已核验作者"
        observer.close()

    asyncio.run(scenario())


def test_logged_in_baijia_home_waits_for_editor_subject_before_saving():
    async def scenario():
        context = _Context()
        home = _Page(context, url="https://baijiahao.baidu.com/builder/rc/home")
        observer = BaijiaSubjectObserver(home)

        async def collect_bundle(_page, _home_url):
            return CookieBundle(
                domain="baijiahao.baidu.com",
                primaryOrigin="https://baijiahao.baidu.com",
                cookies=[Cookie(name="BDUSS", value="authenticated", domain=".baidu.com")],
            )

        service = LoginService(
            bundle_collector=collect_bundle, collect_account_name=False,
            collect_platform_subject=True,
        )
        session = LoginSession(
            session_id="baijia-home", account_id=-1, page=home,
            req=LoginOpenParams(
                platform_code="baijiahao", login_url=home.url,
                home_url=home.url, allowed_origins=["https://baijiahao.baidu.com"],
                auth_cookie_names=["BDUSS"],
            ),
            capture_baijia_subject=True, baijia_subject_observer=observer,
        )
        service.sessions[session.session_id] = session
        result = await service.collect(session.session_id)
        assert not result.complete and result.logged_in
        assert result.missing == ["platform_subject"]
        assert result.platform_subject == ""
        assert session.status == LoginStatus.WAITING
        assert session.phase == LoginPhase.INTERACTIVE_LOGIN
        assert session.page_ready()
        assert session.note == "百家号编辑页账号身份待确认"

        home.navigate(_EDITOR)
        context.callback(_Response(_profile()))
        ready = await service.collect(session.session_id)
        assert ready.complete and ready.platform_subject.startswith(_UID + ".")
        assert ready.account_name == "已核验作者"
        assert session.status == LoginStatus.SUCCESS
        assert session.note == ""
        observer.close()

    asyncio.run(scenario())


def test_baijia_editor_with_unverified_author_stays_pending():
    async def scenario():
        context = _Context()
        page = _Page(context)
        observer = BaijiaSubjectObserver(page)
        context.callback(_Response(_profile(proxy_list=[{"id": "other"}])))

        async def collect_bundle(_page, _home_url):
            return CookieBundle(
                domain="baijiahao.baidu.com",
                primaryOrigin="https://baijiahao.baidu.com",
                cookies=[Cookie(name="BDUSS", value="authenticated", domain=".baidu.com")],
            )

        service = LoginService(
            bundle_collector=collect_bundle, collect_account_name=False,
            collect_platform_subject=True,
        )
        session = LoginSession(
            session_id="baijia-unverified", account_id=-2, page=page,
            req=LoginOpenParams(
                platform_code="baijiahao", login_url=_EDITOR,
                home_url=_EDITOR, allowed_origins=["https://baijiahao.baidu.com"],
                auth_cookie_names=["BDUSS"],
            ),
            capture_baijia_subject=True, baijia_subject_observer=observer,
        )
        service.sessions[session.session_id] = session
        result = await service.collect(session.session_id)
        assert not result.complete and result.missing == ["platform_subject"]
        assert result.logged_in and session.status == LoginStatus.WAITING
        assert session.page_ready()
        observer.close()

    asyncio.run(scenario())


def test_legacy_baijia_login_without_subject_request_keeps_existing_behavior():
    async def scenario():
        context = _Context()
        page = _Page(context, url="https://baijiahao.baidu.com/builder/rc/home")

        async def collect_bundle(_page, _home_url):
            return CookieBundle(
                domain="baijiahao.baidu.com",
                primaryOrigin="https://baijiahao.baidu.com",
                cookies=[Cookie(name="BDUSS", value="authenticated", domain=".baidu.com")],
            )

        service = LoginService(
            bundle_collector=collect_bundle, collect_account_name=False,
        )
        session = LoginSession(
            session_id="baijia-legacy", account_id=-3, page=page,
            req=LoginOpenParams(
                platform_code="baijiahao", login_url=page.url,
                home_url=page.url, allowed_origins=["https://baijiahao.baidu.com"],
                auth_cookie_names=["BDUSS"],
            ),
        )
        service.sessions[session.session_id] = session
        result = await service.collect(session.session_id)
        assert result.complete and result.platform_subject == ""
        assert session.status == LoginStatus.SUCCESS

    asyncio.run(scenario())


def test_login_opener_attaches_subject_observer_before_editor_navigation():
    async def scenario():
        context = _Context()
        page = _Page(context, url="about:blank")

        async def goto(url, *, wait_until):
            assert wait_until == "commit"
            page.navigate(url)
            assert context.callback is not None
            context.callback(_Response(_profile()))
            return SimpleNamespace(status=200)

        page.goto = goto
        page.close = AsyncMock()
        lease = SimpleNamespace(context=context, slot=SimpleNamespace())
        context.new_page = AsyncMock(return_value=page)
        pool = SimpleNamespace(
            available=True,
            acquire=AsyncMock(return_value=lease),
            release=AsyncMock(),
        )

        async def collect_bundle(_page, _home_url):
            return CookieBundle(
                domain="baijiahao.baidu.com",
                primaryOrigin="https://baijiahao.baidu.com",
                cookies=[Cookie(name="BDUSS", value="authenticated", domain=".baidu.com")],
            )

        service = LoginService(
            pool=pool,
            enable_viewer=False,
            bundle_collector=collect_bundle,
            collect_account_name=False,
        )
        await service.open(LoginOpenParams(
            platform_code="baijiahao",
            login_url=_EDITOR,
            home_url=_EDITOR,
            required_cookie_names=["BDUSS"],
            collect_platform_subject=True,
        ))
        session = next(iter(service.sessions.values()))
        await session.opener_task
        result = await service.collect(session.session_id)
        assert result.complete
        assert result.platform_subject.startswith(_UID + ".")
        await service.shutdown()

    asyncio.run(scenario())


@pytest.mark.asyncio
async def test_publish_bound_subject_mismatch_stops_before_editor_write():
    publisher = BaijiahaoPublisher()
    publisher._online_subject_hash = "f" * 64
    publisher._online_subject_observer = SimpleNamespace(
        result=AsyncMock(return_value=(_UID + "." + "b" * 64, "作者"))
    )
    with pytest.raises(PlatformDownError, match="账号主体与认领账号不一致"):
        await publisher._assert_online_subject(object())



def test_publisher_recovers_once_then_reuses_bound_subject():
    async def scenario():
        context = _Context()
        page = _Page(context)
        page.profile_result = _recovered()
        observer = BaijiaSubjectObserver(page)
        publisher = BaijiahaoPublisher()
        publisher._online_subject_observer = observer
        publisher._online_account_name = "已核验作者"
        await publisher._assert_online_subject(page)
        assert publisher._online_subject_hash
        await publisher._assert_online_subject(page)
        assert page.profile_reads == 1
        observer.close()

    asyncio.run(scenario())


def test_publisher_rejects_wrong_system_account_before_writing():
    async def scenario():
        context = _Context()
        page = _Page(context)
        page.profile_result = _recovered()
        observer = BaijiaSubjectObserver(page)
        publisher = BaijiahaoPublisher()
        publisher._online_subject_observer = observer
        publisher._online_account_name = "错误账号"
        with pytest.raises(PlatformDownError, match="当前页面账号主体无法确认"):
            await publisher._assert_online_subject(page)
        assert publisher._online_subject_hash == ""
        assert page.profile_reads == 1
        observer.close()

    asyncio.run(scenario())

@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("reason", "substage"),
    [
        ("route_unconfirmed", "baijia_subject_route_unconfirmed"),
        ("account_mode_corp", "baijia_subject_account_mode_corp"),
        ("account_mode_missing", "baijia_subject_account_mode_missing"),
        ("account_mode_other", "baijia_subject_account_mode_other"),
        ("uid_missing", "baijia_subject_uid_missing"),
        ("uid_type", "baijia_subject_uid_type"),
        ("uid_shape", "baijia_subject_uid_shape"),
        ("uid_unconfirmed", "baijia_subject_uid_unconfirmed"),
        ("uid_changed", "baijia_subject_uid_changed"),
        ("name_mismatch", "baijia_subject_name_mismatch"),
        ("payload_invalid", "baijia_subject_payload_invalid"),
        ("page_changed", "baijia_subject_page_changed"),
    ],
)
async def test_publisher_records_bounded_prewrite_subject_failure(
    monkeypatch: pytest.MonkeyPatch, reason: str, substage: str,
) -> None:
    from app.publishers import baijiahao as mod

    publisher = BaijiahaoPublisher()
    publisher._online_subject_observer = SimpleNamespace(
        wait_result=AsyncMock(return_value=("", "")),
        failure_reason=lambda _page: reason,
        can_prewrite_uid_refresh=lambda _page: True,
    )
    stages: list[str] = []
    monkeypatch.setattr(mod.bk, "mark_failure_substage", stages.append)
    with pytest.raises(PlatformDownError, match="无法确认"):
        await publisher._assert_online_subject(object())
    assert stages == [substage]
    assert publisher._online_subject_hash == ""


@pytest.mark.asyncio
@pytest.mark.parametrize("category", [
    "baijia_subject_uid_missing_probe_unavailable",
    "baijia_subject_uid_missing_auth_absent",
    "baijia_subject_uid_missing_probe_invalid",
    "baijia_subject_uid_missing_probe_rejected",
])
async def test_uid_probe_preserves_missing_uid_provenance(
    category: str,
) -> None:
    context = _Context()
    page = _Page(context)
    observer = BaijiaSubjectObserver(page)
    page.probe_result = category
    assert await observer.probe_missing_uid(page, "已核验作者") == category
    assert await observer.result(page) == ("", "")
    observer.close()


@pytest.mark.parametrize(("response_kind", "expected"), [
    ("unavailable", "baijia_subject_uid_missing_probe_unavailable"),
    ("missing_auth", "baijia_subject_uid_missing_auth_absent"),
    ("invalid_json", "baijia_subject_uid_missing_probe_invalid"),
    ("rejected", "baijia_subject_uid_missing_probe_rejected"),
])
def test_missing_uid_browser_probe_separates_response_failures(
    response_kind: str, expected: str,
) -> None:
    if shutil.which("node") is None:
        pytest.skip("Node.js is needed to execute the browser probe")
    script = """
      globalThis.location = {href:'https://baijiahao.baidu.com/builder/rc/edit?type=news'};
      globalThis.window = {isCorpAccount:false,
        __BJH__INIT__AUTH__: KIND === 'missing_auth' ? '' : 'x'.repeat(64)};
      globalThis.fetch = async (_url, options) => ({
        ok: KIND !== 'unavailable', redirected:false,
        url:'https://baijiahao.baidu.com/user-ui/cms/settingInfo',
        json: async () => {
          if (KIND === 'invalid_json') throw Error('invalid');
          return {errno: KIND === 'rejected' ||
            options.headers.token !== window.__BJH__INIT__AUTH__ ? 1 : 0, data:{}};
        }
      });
      const probe = eval('(' + SOURCE + ')');
      probe('已核验作者').then(result => console.log(JSON.stringify(result)));
    """.replace("KIND", json.dumps(response_kind)).replace(
        "SOURCE", json.dumps(baijia_subject_mod._PROBE_MISSING_UID_JS),
    )
    result = subprocess.run(
        ["node", "-e", script], capture_output=True, text=True, check=True,
    )
    assert json.loads(result.stdout) == expected


@pytest.mark.asyncio
@pytest.mark.parametrize("reason", ["uid_missing", "response_uid_missing"])
async def test_uid_probe_reports_only_fixed_category_and_never_authorizes_write(
    monkeypatch: pytest.MonkeyPatch, reason: str,
) -> None:
    from app.publishers import baijiahao as mod

    context = _Context()
    page = _Page(context)
    observer = BaijiaSubjectObserver(page)
    page.probe_result = "baijia_subject_profile_candidate_stable_user_id"
    assert await observer.probe_missing_uid(page, "已核验作者") == page.probe_result
    assert await observer.result(page) == ("", "")

    publisher = BaijiahaoPublisher()
    publisher._online_account_name = "已核验作者"
    publisher._online_subject_observer = SimpleNamespace(
        wait_result=AsyncMock(return_value=("", "")),
        failure_reason=lambda _page: reason,
        can_prewrite_uid_refresh=lambda _page: True,
        probe_missing_uid=AsyncMock(return_value=page.probe_result),
    )
    stages: list[str] = []
    monkeypatch.setattr(mod.bk, "mark_failure_substage", stages.append)
    with pytest.raises(PlatformDownError, match="无法确认"):
        await publisher._assert_online_subject(page)
    assert stages == ["baijia_subject_profile_candidate_stable_user_id"]
    assert publisher._online_subject_hash == ""
    observer.close()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "reason,expected_stage,refresh_count",
    [
        ("uid_missing", "baijia_subject_uid_missing_auth_absent", 1),
        ("response_uid_missing", "baijia_subject_response_uid_missing_auth_absent", 1),
    ],
)
async def test_missing_uid_auth_absent_preserves_observer_route(
    monkeypatch: pytest.MonkeyPatch, reason: str, expected_stage: str,
    refresh_count: int,
) -> None:
    from app.publishers import baijiahao as mod

    publisher = BaijiahaoPublisher()
    publisher._online_account_name = "已核验作者"
    publisher._online_subject_observer = SimpleNamespace(
        wait_result=AsyncMock(side_effect=[("", "")] * (refresh_count + 1)),
        failure_reason=lambda _page: reason,
        can_prewrite_uid_refresh=lambda _page: True,
        probe_missing_uid=AsyncMock(
            return_value="baijia_subject_uid_missing_auth_absent"
        ),
    )
    publisher._ensure_editor_ready = AsyncMock()
    publisher._require_legacy_editor_layout = AsyncMock()
    page = SimpleNamespace(reload=AsyncMock())
    stages: list[str] = []
    monkeypatch.setattr(mod.bk, "mark_failure_substage", stages.append)

    with pytest.raises(PlatformDownError, match="无法确认"):
        await publisher._assert_online_subject(page, allow_prewrite_refresh=True)

    assert stages == [expected_stage]
    assert page.reload.await_count == refresh_count
    assert publisher._online_subject_hash == ""


@pytest.mark.asyncio
@pytest.mark.parametrize("reason", ["uid_missing", "response_uid_missing"])
async def test_missing_uid_refreshes_editor_once_before_any_write(reason: str) -> None:
    publisher = BaijiahaoPublisher()
    publisher._online_account_name = "已核验作者"
    subject = "1" * 32 + "." + "a" * 64
    publisher._online_subject_observer = SimpleNamespace(
        wait_result=AsyncMock(side_effect=[("", ""), (subject, "已核验作者")]),
        failure_reason=lambda _page: reason,
        can_prewrite_uid_refresh=lambda _page: True,
    )
    publisher._ensure_editor_ready = AsyncMock()
    publisher._require_legacy_editor_layout = AsyncMock()
    page = SimpleNamespace(reload=AsyncMock())

    await publisher._assert_online_subject(page, allow_prewrite_refresh=True)

    page.reload.assert_awaited_once_with(wait_until="commit", timeout=30000)
    publisher._ensure_editor_ready.assert_awaited_once_with(page)
    publisher._require_legacy_editor_layout.assert_awaited_once_with(page)
    assert publisher._online_subject_hash == hash_baijiahao_subject(subject)
    assert publisher._online_prewrite_refresh_used


@pytest.mark.asyncio
@pytest.mark.parametrize("reason", ["uid_missing", "response_uid_missing"])
async def test_missing_uid_after_refresh_still_stops_before_writing(
    monkeypatch: pytest.MonkeyPatch, reason: str,
) -> None:
    from app.publishers import baijiahao as mod

    publisher = BaijiahaoPublisher()
    publisher._online_account_name = "已核验作者"
    publisher._online_subject_observer = SimpleNamespace(
        wait_result=AsyncMock(side_effect=[("", ""), ("", "")]),
        failure_reason=lambda _page: reason,
        can_prewrite_uid_refresh=lambda _page: True,
        probe_missing_uid=AsyncMock(
            return_value="baijia_subject_uid_missing_probe_rejected"
        ),
    )
    publisher._ensure_editor_ready = AsyncMock()
    publisher._require_legacy_editor_layout = AsyncMock()
    page = SimpleNamespace(reload=AsyncMock())
    stages: list[str] = []
    monkeypatch.setattr(mod.bk, "mark_failure_substage", stages.append)

    with pytest.raises(PlatformDownError, match="无法确认"):
        await publisher._assert_online_subject(page, allow_prewrite_refresh=True)

    page.reload.assert_awaited_once()
    assert stages == ["baijia_subject_uid_missing_probe_rejected"]
    assert publisher._online_prewrite_refresh_used
    assert publisher._online_subject_hash == ""


@pytest.mark.asyncio
@pytest.mark.parametrize("reason", ["uid_missing", "response_uid_missing"])
async def test_missing_uid_never_refreshes_after_submit_checkpoint(reason: str) -> None:
    publisher = BaijiahaoPublisher()
    publisher._online_submit_checkpoint_started = True
    publisher._online_subject_observer = SimpleNamespace(
        wait_result=AsyncMock(return_value=("", "")),
        failure_reason=lambda _page: reason,
        can_prewrite_uid_refresh=lambda _page: True,
    )
    page = SimpleNamespace(reload=AsyncMock())

    with pytest.raises(PlatformDownError, match="无法确认"):
        await publisher._assert_online_subject(page, allow_prewrite_refresh=True)

    page.reload.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "profiles,expected_name,category",
    [
        ([_profile(user_id=_UID)], "已核验作者", "candidate_single_user_id"),
        ([_profile(user={"uid": _UID})], "已核验作者", "candidate_single_nested_uid"),
        ([_profile()], "已核验作者", "candidate_missing"),
        ([_profile(uid=_UID, id=_UID)], "已核验作者", "candidate_ambiguous"),
        ([_profile(uid=123)], "已核验作者", "candidate_type"),
        ([_profile(uid="bad")], "已核验作者", "candidate_shape"),
        ([_profile(uid=_UID)], "其他作者", "author_mismatch_candidate_single"),
        ([_profile()], "其他作者", "author_mismatch_candidate_missing"),
        ([_profile(uid=_UID), _profile(uid=_UID)], "其他作者", "author_mismatch_candidate_stable"),
        ([_profile(uid=_UID), _profile(uid="b" * 32)], "其他作者", "author_mismatch_candidate_changed"),
        ([_profile(uid=_UID), _profile(uid=_UID)], "已核验作者", "candidate_stable_uid"),
        ([_profile(uid=_UID), _profile(uid="b" * 32)], "已核验作者", "candidate_changed"),
        ([_profile("已核验作者", uid=_UID), _profile("其他作者", uid=_UID)],
         "已核验作者", "author_changed"),
    ],
)
async def test_missing_uid_classifies_passive_response_without_new_request(
    monkeypatch: pytest.MonkeyPatch, profiles, expected_name: str, category: str,
) -> None:
    monkeypatch.setattr(baijia_subject_mod, "_UID_READY_WAIT_SECONDS", 0.0)
    context = _Context()
    page = _Page(context, uid="")
    page.uid_category = "response_uid_missing"
    observer = BaijiaSubjectObserver(page)
    for payload in profiles:
        context.callback(_Response(payload))
    assert await observer.result(page) == ("", "")
    assert observer.failure_reason(page) == "response_uid_missing"
    result = observer.captured_response_profile_category(page, expected_name)
    assert result == "baijia_subject_response_profile_" + category
    observer._last_failure_reason = "uid_missing"
    assert observer.captured_response_profile_category(page, expected_name) == result
    assert page.profile_reads == 0
    # New diagnostic state contains digests and fixed field names, never values.
    assert _UID not in repr(observer._response_profile_first)
    page.navigate(_EDITOR)
    assert observer.captured_response_profile_category(page, expected_name) == ""
    observer.close()


@pytest.mark.parametrize(("condition", "expected"), [
    ("route_changed", "route_changed"),
    ("editor_ambiguous", "editor_ambiguous"),
    ("page_mismatch", "page_mismatch"),
    ("profile_missing", "missing"),
])
def test_missing_uid_classifies_unbound_passive_profile(
    condition: str, expected: str,
) -> None:
    context = _Context()
    home = _Page(context, url="https://baijiahao.baidu.com/builder/rc/home", uid="")
    editor = home if condition != "page_mismatch" else _Page(context, uid="")
    if condition != "page_mismatch":
        editor.url = _EDITOR
    observer = BaijiaSubjectObserver(home)
    observer._last_failure_reason = "response_uid_missing"
    if condition == "route_changed":
        editor.url = "https://baijiahao.baidu.com/builder/rc/home"
    elif condition == "editor_ambiguous":
        _Page(context, uid="")
    assert observer.captured_response_profile_category(
        editor, "已核验作者",
    ) == "baijia_subject_response_profile_" + expected
    observer.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("reason", ["uid_missing", "response_uid_missing"])
async def test_missing_uid_profile_diagnostic_cannot_authorize_write(
    monkeypatch: pytest.MonkeyPatch, reason: str,
) -> None:
    from app.publishers import baijiahao as mod

    publisher = BaijiahaoPublisher()
    publisher._online_account_name = "已核验作者"
    publisher._online_subject_observer = SimpleNamespace(
        wait_result=AsyncMock(return_value=("", "")),
        failure_reason=lambda _page: reason,
        can_prewrite_uid_refresh=lambda _page: True,
        probe_missing_uid=AsyncMock(return_value="baijia_subject_uid_missing_auth_absent"),
        captured_response_profile_category=lambda _page, _name:
            "baijia_subject_response_profile_candidate_single_uid",
    )
    page = SimpleNamespace(reload=AsyncMock())
    stages: list[str] = []
    monkeypatch.setattr(mod.bk, "mark_failure_substage", stages.append)
    with pytest.raises(PlatformDownError, match="无法确认"):
        await publisher._assert_online_subject(page, allow_prewrite_refresh=False)
    assert stages == ["baijia_subject_response_profile_candidate_single_uid"]
    page.reload.assert_not_awaited()
    assert publisher._online_subject_hash == ""


@pytest.mark.asyncio
async def test_passive_profile_with_proxy_does_not_claim_clear_author(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(baijia_subject_mod, "_UID_READY_WAIT_SECONDS", 0.0)
    context = _Context()
    page = _Page(context, uid="")
    page.uid_category = "response_uid_missing"
    observer = BaijiaSubjectObserver(page)
    context.callback(_Response(_profile(uid=_UID, proxy_list=[{"id": "redacted"}])))
    assert await observer.result(page) == ("", "")
    assert observer.failure_reason(page) == "response_author_missing"
    assert observer.captured_response_profile_category(page, "已核验作者") == ""
    observer.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("barrier", ["title", "checkpoint", "refresh_used"])
async def test_response_uid_missing_never_reloads_after_write_or_once_used(
    barrier: str,
) -> None:
    publisher = BaijiahaoPublisher()
    publisher._online_title_write_started = barrier == "title"
    publisher._online_submit_checkpoint_started = barrier == "checkpoint"
    publisher._online_prewrite_refresh_used = barrier == "refresh_used"
    publisher._online_subject_observer = SimpleNamespace(
        wait_result=AsyncMock(return_value=("", "")),
        failure_reason=lambda _page: "response_uid_missing",
        can_prewrite_uid_refresh=lambda _page: True,
    )
    page = SimpleNamespace(reload=AsyncMock())
    with pytest.raises(PlatformDownError, match="无法确认"):
        await publisher._assert_online_subject(page, allow_prewrite_refresh=True)
    page.reload.assert_not_awaited()


@pytest.mark.asyncio
@pytest.mark.parametrize("after_reason", [
    "page_changed", "response_uid_corp_mode", "response_author_missing",
])
async def test_response_uid_missing_reload_rejects_changed_page_or_account_mode(
    monkeypatch: pytest.MonkeyPatch, after_reason: str,
) -> None:
    from app.publishers import baijiahao as mod

    publisher = BaijiahaoPublisher()
    publisher._online_account_name = "已核验作者"
    publisher._online_subject_observer = SimpleNamespace(
        wait_result=AsyncMock(side_effect=[("", ""), ("", "")]),
        failure_reason=Mock(side_effect=["response_uid_missing", after_reason]),
        can_prewrite_uid_refresh=lambda _page: True,
    )
    publisher._ensure_editor_ready = AsyncMock()
    publisher._require_legacy_editor_layout = AsyncMock()
    page = SimpleNamespace(reload=AsyncMock())
    stages: list[str] = []
    monkeypatch.setattr(mod.bk, "mark_failure_substage", stages.append)
    with pytest.raises(PlatformDownError, match="无法确认"):
        await publisher._assert_online_subject(page, allow_prewrite_refresh=True)
    page.reload.assert_awaited_once()
    assert stages == [{
        "page_changed": "baijia_subject_page_changed",
        "response_uid_corp_mode": "baijia_subject_response_uid_corp_mode",
        "response_author_missing": "baijia_subject_response_author_missing",
    }[after_reason]]
    assert publisher._online_subject_hash == ""


@pytest.mark.asyncio
async def test_response_uid_missing_reload_requires_same_account() -> None:
    publisher = BaijiahaoPublisher()
    publisher._online_account_name = "已核验作者"
    subject = "1" * 32 + "." + "a" * 64
    publisher._online_subject_observer = SimpleNamespace(
        wait_result=AsyncMock(side_effect=[("", ""), (subject, "其他作者")]),
        failure_reason=lambda _page: "response_uid_missing",
        can_prewrite_uid_refresh=lambda _page: True,
    )
    publisher._ensure_editor_ready = AsyncMock()
    publisher._require_legacy_editor_layout = AsyncMock()
    page = SimpleNamespace(reload=AsyncMock())
    with pytest.raises(PlatformDownError, match="不一致"):
        await publisher._assert_online_subject(page, allow_prewrite_refresh=True)
    page.reload.assert_awaited_once()
    assert publisher._online_subject_hash == ""


@pytest.mark.asyncio
async def test_response_uid_missing_reload_uses_new_editor_generation(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(baijia_subject_mod, "_UID_READY_WAIT_SECONDS", 0.0)
    context = _Context()
    page = _Page(context, uid="")
    page.uid_category = "response_uid_missing"
    observer = BaijiaSubjectObserver(page)
    context.callback(_Response(_profile()))
    publisher = BaijiahaoPublisher()
    publisher._online_account_name = "已核验作者"
    publisher._online_subject_observer = observer
    publisher._ensure_editor_ready = AsyncMock()
    publisher._require_legacy_editor_layout = AsyncMock()

    async def reload(**_kwargs):
        page.navigate(_EDITOR)  # invalidates all author evidence from old page
        page.uid = _UID
        context.callback(_Response(_profile()))  # fresh page-owned response

    page.reload = AsyncMock(side_effect=reload)
    await publisher._assert_online_subject(page, allow_prewrite_refresh=True)
    page.reload.assert_awaited_once()
    assert publisher._online_subject_hash == hash_baijiahao_subject(
        _UID + "." + hashlib.sha256("已核验作者".encode()).hexdigest()
    )
    observer.close()


@pytest.mark.asyncio
async def test_response_uid_missing_refresh_permit_expires_on_navigation(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(baijia_subject_mod, "_UID_READY_WAIT_SECONDS", 0.0)
    context = _Context()
    page = _Page(context, uid="")
    page.uid_category = "response_uid_missing"
    observer = BaijiaSubjectObserver(page)
    context.callback(_Response(_profile()))
    assert await observer.result(page) == ("", "")
    assert observer.can_prewrite_uid_refresh(page)
    page.url = "https://baijiahao.baidu.com/builder/rc/home"
    assert not observer.can_prewrite_uid_refresh(page)
    page.navigate(_EDITOR)
    assert not observer.can_prewrite_uid_refresh(page)
    observer.close()


@pytest.mark.asyncio
async def test_response_uid_missing_reload_latch_survives_failure() -> None:
    publisher = BaijiahaoPublisher()
    publisher._online_subject_observer = SimpleNamespace(
        wait_result=AsyncMock(return_value=("", "")),
        failure_reason=lambda _page: "response_uid_missing",
        can_prewrite_uid_refresh=lambda _page: True,
    )
    page = SimpleNamespace(reload=AsyncMock(side_effect=RuntimeError("reload failed")))
    for _ in range(2):
        with pytest.raises(PlatformDownError):
            await publisher._assert_online_subject(page, allow_prewrite_refresh=True)
    page.reload.assert_awaited_once()
    assert publisher._online_prewrite_refresh_used


@pytest.mark.asyncio
async def test_stable_author_proof_survives_only_settings_tab_navigation(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(baijia_subject_mod, "_UID_READY_WAIT_SECONDS", 0.0)
    context = _Context()
    editor = _Page(context, uid="")
    editor.uid_category = "response_uid_missing"
    observer = BaijiaSubjectObserver(editor)
    context.callback(_Response(_profile("platform author")))
    assert await observer.result(editor) == ("", "")
    assert await observer.wait_authenticated_author_present(editor)
    assert observer.authenticated_author_matches(editor, "platform author")
    assert not observer.authenticated_author_matches(editor, "other")
    settings = _Page(context, url="https://baijiahao.baidu.com/builder/rc/settings/accountSet")
    context.emit("page", settings)
    settings.navigate("https://baijiahao.baidu.com/builder/rc/settings/accountSet")
    assert observer.authenticated_author_matches(editor, "platform author")
    editor.navigate(_EDITOR)
    assert not await observer.wait_authenticated_author_present(editor, timeout=0.0)
    assert not observer.authenticated_author_matches(editor, "platform author")
    observer.close()


@pytest.mark.asyncio
async def test_stable_author_failure_reason_classifies_observer_states(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(baijia_subject_mod, "_UID_READY_WAIT_SECONDS", 0.0)
    context = _Context()
    editor = _Page(context, uid="")
    editor.uid_category = "response_uid_missing"
    observer = BaijiaSubjectObserver(editor)

    assert observer.stable_author_failure_reason(editor) == "request_missing"

    req = context.begin(editor)
    assert observer.stable_author_failure_reason(editor) == "response_missing"

    context.deliver(editor, req, _Response(_profile("平台作者")))
    assert await observer.wait_authenticated_author_present(editor, timeout=0.1)
    assert observer.stable_author_failure_reason(editor, "其他作者") == "name_mismatch"

    editor.url = "https://baijiahao.baidu.com/builder/rc/home"
    assert observer.stable_author_failure_reason(editor) == "route_changed"

    editor.navigate(_EDITOR)
    req2 = context.begin(editor)
    context.deliver(editor, req2, _Response({"errno": 1, "data": {}}))
    await asyncio.sleep(0)
    assert observer.stable_author_failure_reason(editor) == "response_rejected"
    observer.close()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("phase", "reason", "expected_substage"),
    [
        ("initial", "request_missing", "baijia_subject_editor_author_initial_request_missing"),
        ("initial", "response_missing", "baijia_subject_editor_author_initial_response_missing"),
        ("initial", "response_unbound", "baijia_subject_editor_author_initial_response_unbound"),
        ("initial", "response_rejected", "baijia_subject_editor_author_initial_response_rejected"),
        ("initial", "route_changed", "baijia_subject_editor_author_initial_route_changed"),
        ("settings", "name_mismatch", "baijia_subject_editor_author_settings_name_mismatch"),
        ("settings", "author_changed", "baijia_subject_editor_author_settings_author_changed"),
        ("settings", "request_missing", "baijia_subject_editor_author_settings_lost"),
        ("refresh", "request_missing", "baijia_subject_editor_author_refresh_request_missing"),
        ("refresh", "response_rejected", "baijia_subject_editor_author_refresh_response_rejected"),
        ("refresh", "name_mismatch", "baijia_subject_editor_author_refresh_name_mismatch"),
    ],
)
async def test_stable_subject_splits_editor_author_failure_branches(
    monkeypatch: pytest.MonkeyPatch, phase: str, reason: str, expected_substage: str,
) -> None:
    from app.publishers import baijiahao as mod

    publisher = BaijiahaoPublisher()
    publisher._online_page_rules = {
        "rules_version": "2026-12-06.10",
        "identity": {"stable_id_proof": {"settings_path": "/builder/rc/settings/accountSet"}},
    }
    publisher._ensure_editor_ready = AsyncMock()
    publisher._require_legacy_editor_layout = AsyncMock()
    publisher._observe_model_binding = AsyncMock()
    monkeypatch.setattr(
        mod, "read_stable_subject",
        AsyncMock(return_value=("bjh2.1234567890123456", "设置页作者", "")),
    )
    if phase == "initial":
        wait_present = AsyncMock(return_value=False)
        wait_author = AsyncMock(return_value=True)
    elif phase == "settings":
        wait_present = AsyncMock(return_value=True)
        wait_author = AsyncMock(return_value=False)
    else:
        wait_present = AsyncMock(return_value=True)
        wait_author = AsyncMock(side_effect=[True, False])
    publisher._online_subject_observer = SimpleNamespace(
        wait_authenticated_author_present=wait_present,
        wait_authenticated_author=wait_author,
        stable_author_failure_reason=lambda _page, _expected="": reason,
    )
    page = SimpleNamespace(reload=AsyncMock())
    stages: list[str] = []
    monkeypatch.setattr(mod.bk, "mark_failure_substage", stages.append)

    with pytest.raises(PlatformDownError, match="作者证据不足"):
        await publisher._assert_online_stable_subject(page, allow_prewrite_refresh=True)
    assert stages == [expected_substage]
    if phase == "refresh":
        page.reload.assert_awaited_once()
    else:
        page.reload.assert_not_awaited()


@pytest.mark.asyncio
async def test_settled_editor_author_refresh_recovers_unbound_response_and_rebinds_after_reload(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """Reproduce #8173: replaceState/redirect unbinds in-flight settingInfo."""
    from app.publishers import baijiahao as mod

    monkeypatch.setattr(baijia_subject_mod, "_UID_READY_WAIT_SECONDS", 0.0)
    monkeypatch.setattr(baijia_subject_mod, "_AUTHOR_READY_WAIT_SECONDS", 0.05)

    context = _Context()
    editor = _Page(context, uid="")
    editor.uid_category = "response_uid_missing"
    observer = BaijiaSubjectObserver(editor)

    # Initial SPA request starts, then client-side navigation/replaceState
    # clears _requests before the response returns (exact #8173 race).
    in_flight = context.begin(editor)
    editor.navigate(_EDITOR)
    context.deliver(editor, in_flight, _Response(_profile("设置页作者")))
    assert observer.stable_author_failure_reason(editor) == "response_unbound"

    def trigger_passive_fetch(page: _Page) -> bool:
        req = context.begin(page)
        context.deliver(page, req, _Response(_profile("设置页作者")))
        return True

    editor.settled_refresh_hook = trigger_passive_fetch

    async def reload_with_replace_state_race(**_kwargs) -> None:
        # Simulate the same SPA navigation race happening again after reload:
        # pre-reload evidence is cleared and post-reload request becomes unbound.
        editor.navigate(_EDITOR)
        post_reload_req = context.begin(editor)
        editor.navigate(_EDITOR)
        context.deliver(editor, post_reload_req, _Response(_profile("设置页作者")))

    editor.reload = AsyncMock(side_effect=reload_with_replace_state_race)

    publisher = BaijiahaoPublisher()
    publisher._online_page_rules = {
        "rules_version": "2026-12-06.10",
        "identity": {"stable_id_proof": {"settings_path": "/builder/rc/settings/accountSet"}},
    }
    publisher._online_subject_observer = observer
    publisher._online_stable_binding = AsyncMock()
    publisher._ensure_editor_ready = AsyncMock()
    publisher._require_legacy_editor_layout = AsyncMock()
    publisher._observe_model_binding = AsyncMock()
    monkeypatch.setattr(
        mod, "read_stable_subject",
        AsyncMock(return_value=("bjh2.1234567890123456", "设置页作者", "")),
    )

    await publisher._assert_online_stable_subject(editor, allow_prewrite_refresh=True)

    # One bounded refresh in initial generation + one in post-reload generation.
    assert editor.settled_refresh_calls == 2
    editor.reload.assert_awaited_once()
    expected_hash = hash_baijiahao_subject("bjh2.1234567890123456")
    assert publisher._online_stable_bound
    assert publisher._online_subject_hash == expected_hash
    publisher._online_stable_binding.assert_awaited_once_with(expected_hash)
    observer.close()


@pytest.mark.asyncio
async def test_settled_editor_author_refresh_recovers_request_missing_and_latches_once_per_epoch(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(baijia_subject_mod, "_UID_READY_WAIT_SECONDS", 0.0)
    context = _Context()
    editor = _Page(context, uid="")
    editor.uid_category = "response_uid_missing"
    observer = BaijiaSubjectObserver(editor)

    # Late navigation cleared earlier request/response leaving request_missing.
    context.callback(_Response(_profile("平台作者")))
    editor.navigate(_EDITOR)
    assert observer.stable_author_failure_reason(editor) == "request_missing"

    # First attempt fires but delivers nothing; second attempt in the same
    # epoch must NOT trigger another fetch.
    editor.settled_refresh_hook = lambda _page: True
    assert await observer.refresh_settled_editor_author(editor) is True
    assert editor.settled_refresh_calls == 1
    assert not await observer.wait_authenticated_author_present(editor, timeout=0.0)
    assert await observer.refresh_settled_editor_author(editor) is False
    assert editor.settled_refresh_calls == 1

    # A new editor generation (navigation) allows one fresh bounded attempt.
    editor.navigate(_EDITOR)
    def deliver_valid(page: _Page) -> bool:
        req = context.begin(page)
        context.deliver(page, req, _Response(_profile("平台作者")))
        return True

    editor.settled_refresh_hook = deliver_valid
    assert await observer.refresh_settled_editor_author(editor) is True
    assert editor.settled_refresh_calls == 2
    assert await observer.wait_authenticated_author_present(editor, timeout=0.1)
    assert observer.authenticated_author_matches(editor, "平台作者")
    observer.close()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    "case",
    [
        "wrong_page",
        "duplicate_editor_tab",
        "non_editor_url",
        "already_present",
        "invalid_rejected",
        "response_missing",
    ],
)
async def test_settled_editor_author_refresh_blocks_ineligible_states(
    monkeypatch: pytest.MonkeyPatch, case: str,
) -> None:
    monkeypatch.setattr(baijia_subject_mod, "_UID_READY_WAIT_SECONDS", 0.0)
    context = _Context()
    editor = _Page(context, uid="")
    editor.uid_category = "response_uid_missing"
    observer = BaijiaSubjectObserver(editor)
    editor.settled_refresh_hook = lambda _page: True
    target = editor

    if case == "wrong_page":
        target = _Page(context, url="https://baijiahao.baidu.com/builder/rc/home", uid="")
    elif case == "duplicate_editor_tab":
        _Page(context, uid="")
    elif case == "non_editor_url":
        editor.url = "https://baijiahao.baidu.com/builder/rc/home"
    elif case == "already_present":
        context.callback(_Response(_profile("平台作者")))
        assert await observer.wait_authenticated_author_present(editor, timeout=0.1)
    elif case == "invalid_rejected":
        req = context.begin(editor)
        context.deliver(editor, req, _Response({"errno": 1, "data": {}}))
        await asyncio.sleep(0)
        assert observer.stable_author_failure_reason(editor) == "response_rejected"
    elif case == "response_missing":
        context.begin(editor)
        assert observer.stable_author_failure_reason(editor) == "response_missing"

    assert await observer.refresh_settled_editor_author(target) is False
    assert editor.settled_refresh_calls == 0
    observer.close()


@pytest.mark.asyncio
@pytest.mark.parametrize("failure_mode", ["no_passive_event", "proxy_payload", "http_500", "nav_during_fetch"])
async def test_settled_editor_author_refresh_never_relaxes_playwright_proof(
    monkeypatch: pytest.MonkeyPatch, failure_mode: str,
) -> None:
    from app.publishers import baijiahao as mod

    monkeypatch.setattr(baijia_subject_mod, "_UID_READY_WAIT_SECONDS", 0.0)
    monkeypatch.setattr(baijia_subject_mod, "_AUTHOR_READY_WAIT_SECONDS", 0.05)

    context = _Context()
    editor = _Page(context, uid="")
    editor.uid_category = "response_uid_missing"
    observer = BaijiaSubjectObserver(editor)

    # Put observer into response_unbound state.
    in_flight = context.begin(editor)
    editor.navigate(_EDITOR)
    context.deliver(editor, in_flight, _Response(_profile("设置页作者")))

    if failure_mode == "no_passive_event":
        # JS returns True without Playwright observing a matching response.
        editor.settled_refresh_hook = lambda _page: True
        expected_stage = "baijia_subject_editor_author_initial_response_unbound"
    elif failure_mode == "proxy_payload":
        def deliver_proxy(page: _Page) -> bool:
            req = context.begin(page)
            context.deliver(page, req, _Response(_profile("设置页作者", proxy_list=[{"id": "m"}])))
            return True
        editor.settled_refresh_hook = deliver_proxy
        expected_stage = "baijia_subject_editor_author_initial_response_rejected"
    elif failure_mode == "http_500":
        def deliver_500(page: _Page) -> bool:
            req = context.begin(page)
            context.deliver(page, req, _Response(_profile("设置页作者"), status=500))
            return False
        editor.settled_refresh_hook = deliver_500
        expected_stage = "baijia_subject_editor_author_initial_response_rejected"
    else:
        def nav_during(page: _Page) -> bool:
            req = context.begin(page)
            page.navigate(_EDITOR)
            context.deliver(page, req, _Response(_profile("设置页作者")))
            return True
        editor.settled_refresh_hook = nav_during
        expected_stage = "baijia_subject_editor_author_initial_response_unbound"

    publisher = BaijiahaoPublisher()
    publisher._online_page_rules = {
        "rules_version": "2026-12-06.10",
        "identity": {"stable_id_proof": {"settings_path": "/builder/rc/settings/accountSet"}},
    }
    publisher._online_subject_observer = observer
    read_mock = AsyncMock(return_value=("bjh2.1234567890123456", "设置页作者", ""))
    monkeypatch.setattr(mod, "read_stable_subject", read_mock)
    stages: list[str] = []
    monkeypatch.setattr(mod.bk, "mark_failure_substage", stages.append)

    with pytest.raises(PlatformDownError, match="作者证据不足"):
        await publisher._assert_online_stable_subject(editor, allow_prewrite_refresh=True)

    assert editor.settled_refresh_calls == 1
    assert stages == [expected_stage]
    read_mock.assert_not_awaited()
    assert not publisher._online_stable_bound
    observer.close()


@pytest.mark.asyncio
async def test_settled_editor_author_refresh_in_reload_phase_rejects_mismatched_author(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from app.publishers import baijiahao as mod

    monkeypatch.setattr(baijia_subject_mod, "_UID_READY_WAIT_SECONDS", 0.0)
    monkeypatch.setattr(baijia_subject_mod, "_AUTHOR_READY_WAIT_SECONDS", 0.05)

    context = _Context()
    editor = _Page(context, uid="")
    editor.uid_category = "response_uid_missing"
    observer = BaijiaSubjectObserver(editor)
    context.callback(_Response(_profile("设置页作者")))

    def deliver_wrong_author(page: _Page) -> bool:
        req = context.begin(page)
        context.deliver(page, req, _Response(_profile("切换后的其他作者")))
        return True

    editor.settled_refresh_hook = deliver_wrong_author

    async def reload_loses_request(**_kwargs) -> None:
        editor.navigate(_EDITOR)

    editor.reload = AsyncMock(side_effect=reload_loses_request)

    publisher = BaijiahaoPublisher()
    publisher._online_page_rules = {
        "rules_version": "2026-12-06.10",
        "identity": {"stable_id_proof": {"settings_path": "/builder/rc/settings/accountSet"}},
    }
    publisher._online_subject_observer = observer
    publisher._online_stable_binding = AsyncMock()
    publisher._ensure_editor_ready = AsyncMock()
    publisher._require_legacy_editor_layout = AsyncMock()
    publisher._observe_model_binding = AsyncMock()
    monkeypatch.setattr(
        mod, "read_stable_subject",
        AsyncMock(return_value=("bjh2.1234567890123456", "设置页作者", "")),
    )
    stages: list[str] = []
    monkeypatch.setattr(mod.bk, "mark_failure_substage", stages.append)

    with pytest.raises(PlatformDownError, match="作者证据不足"):
        await publisher._assert_online_stable_subject(editor, allow_prewrite_refresh=True)

    assert editor.settled_refresh_calls == 1
    assert stages == ["baijia_subject_editor_author_refresh_name_mismatch"]
    publisher._online_stable_binding.assert_not_awaited()
    assert not publisher._online_stable_bound
    observer.close()


@pytest.mark.asyncio
async def test_settled_editor_author_refresh_never_runs_in_settings_phase_or_after_checkpoint(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    from app.publishers import baijiahao as mod

    # 1) settings phase must never refresh when editor author was lost.
    publisher = BaijiahaoPublisher()
    publisher._online_page_rules = {
        "rules_version": "2026-12-06.10",
        "identity": {"stable_id_proof": {"settings_path": "/builder/rc/settings/accountSet"}},
    }
    refresh_mock = AsyncMock(return_value=True)
    publisher._online_subject_observer = SimpleNamespace(
        wait_authenticated_author_present=AsyncMock(return_value=True),
        wait_authenticated_author=AsyncMock(return_value=False),
        refresh_settled_editor_author=refresh_mock,
        stable_author_failure_reason=lambda _page, _expected="": "request_missing",
    )
    monkeypatch.setattr(
        mod, "read_stable_subject",
        AsyncMock(return_value=("bjh2.1234567890123456", "设置页作者", "")),
    )
    with pytest.raises(PlatformDownError, match="作者证据不足"):
        await publisher._assert_online_stable_subject(SimpleNamespace(), allow_prewrite_refresh=True)
    refresh_mock.assert_not_awaited()

    # 2) post-checkpoint check must never trigger a recovery fetch.
    publisher2 = BaijiahaoPublisher()
    publisher2._online_page_rules = {
        "rules_version": "2026-12-06.10",
        "identity": {"stable_id_proof": {"settings_path": "/builder/rc/settings/accountSet"}},
    }
    publisher2._online_submit_checkpoint_started = True
    refresh_mock2 = AsyncMock(return_value=True)
    publisher2._online_subject_observer = SimpleNamespace(
        wait_authenticated_author_present=AsyncMock(return_value=False),
        refresh_settled_editor_author=refresh_mock2,
        stable_author_failure_reason=lambda _page, _expected="": "response_unbound",
    )
    with pytest.raises(PlatformDownError, match="作者证据不足"):
        await publisher2._assert_online_stable_subject(SimpleNamespace())
    refresh_mock2.assert_not_awaited()


@pytest.mark.asyncio
async def test_settled_editor_author_refresh_uses_main_world_on_patchright_pages() -> None:
    context = _Context()
    editor = _Page(context, uid="")
    seen_kwargs: list[dict] = []

    async def patchright_evaluate(expression, arg=None, *, isolated_context=True):
        seen_kwargs.append({"isolated_context": isolated_context, "script": expression})
        return True

    editor.evaluate = patchright_evaluate
    observer = BaijiaSubjectObserver(editor)
    assert await observer.refresh_settled_editor_author(editor) is True
    assert len(seen_kwargs) == 1
    assert seen_kwargs[0]["isolated_context"] is False
    assert seen_kwargs[0]["script"] == baijia_subject_mod._REFRESH_SETTLED_EDITOR_AUTHOR_JS
    observer.close()


@pytest.mark.parametrize(
    ("auth", "url", "ok", "redirected", "throw_err", "expected", "expect_token"),
    [
        ("tok_valid_123", _EDITOR, True, False, False, True, "tok_valid_123"),
        ("", _EDITOR, True, False, False, True, None),
        (None, _EDITOR, True, False, False, True, None),
        ("   ", _EDITOR, True, False, False, True, None),
        ("tok_valid_123", "https://baijiahao.baidu.com/builder/rc/home", True, False, False, False, None),
        ("tok_valid_123", _EDITOR, False, False, False, False, "tok_valid_123"),
        ("tok_valid_123", _EDITOR, True, True, False, False, "tok_valid_123"),
        ("tok_valid_123", _EDITOR, True, False, True, False, "tok_valid_123"),
    ],
)
def test_settled_editor_author_refresh_browser_js_contract(
    auth, url: str, ok: bool, redirected: bool, throw_err: bool,
    expected: bool, expect_token: str | None,
) -> None:
    if shutil.which("node") is None:
        pytest.skip("Node.js is needed to execute the browser refresh script")
    script = """
      const calls = [];
      let drained = false;
      globalThis.location = {href: URL_VAL};
      globalThis.window = {__BJH__INIT__AUTH__: AUTH_VAL};
      globalThis.fetch = async (target, options) => {
        calls.push({
          target,
          method: options.method,
          credentials: options.credentials,
          cache: options.cache,
          redirect: options.redirect,
          headers: options.headers || null,
        });
        if (THROW_ERR) throw new TypeError('redirect error');
        return {
          ok: OK_VAL,
          redirected: REDIRECTED_VAL,
          arrayBuffer: async () => { drained = true; return new ArrayBuffer(8); },
        };
      };
      const fn = eval('(' + SOURCE + ')');
      fn().then(result => console.log(JSON.stringify({result, calls, drained})));
    """.replace("URL_VAL", json.dumps(url)).replace(
        "AUTH_VAL", json.dumps(auth),
    ).replace("OK_VAL", json.dumps(ok)).replace(
        "REDIRECTED_VAL", json.dumps(redirected),
    ).replace("THROW_ERR", json.dumps(throw_err)).replace(
        "SOURCE", json.dumps(baijia_subject_mod._REFRESH_SETTLED_EDITOR_AUTHOR_JS),
    )
    proc = subprocess.run(["node", "-e", script], capture_output=True, text=True, check=True)
    data = json.loads(proc.stdout)
    assert data["result"] is expected
    if url != _EDITOR:
        assert data["calls"] == []
    else:
        assert len(data["calls"]) == 1
        call = data["calls"][0]
        assert call["target"] == _PROFILE
        assert call["method"] == "GET"
        assert call["credentials"] == "include"
        assert call["redirect"] == "error"
        assert call["headers"] == ({"token": expect_token} if expect_token is not None else None)
        assert data["drained"] is (not throw_err)
