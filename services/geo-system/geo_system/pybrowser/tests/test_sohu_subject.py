"""Sohu login binds the visible editor matrix account to collected storage."""

import asyncio
import json
import shutil
import subprocess

import pytest

from app.schemas import CookieBundle, Cookie, OriginStorage
from app.login_service import LoginOpenParams, LoginService, LoginSession
from app.login_service import CollectResult
from app.api.login import LoginOpenRequest, _collect_response
from app.sohu_subject import read_sohu_editor_subject, unique_sohu_editor_page


_URL = "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"
_RAW = json.dumps({"id": 12345, "name": "Test Matrix"})


class Page:
    def __init__(self, *, url=_URL, count=1, editor_ready=True, name="Test Matrix", raw=_RAW):
        self.url = url
        self.count = count
        self.editor_ready = editor_ready
        self.name = name
        self.raw = raw
        self.calls = 0

    async def evaluate(self, script, selector):
        assert "querySelectorAll" in script
        assert "user-name" in selector
        self.calls += 1
        return {"count": self.count, "editorReady": self.editor_ready,
                "name": self.name, "currentAccount": self.raw}

    def is_closed(self):
        return False


def bundle(raw=_RAW):
    return CookieBundle(primaryOrigin="https://mp.sohu.com", sessionStorage={"currentAccount": raw})


@pytest.mark.parametrize(
    ("page", "credentials", "expected"),
    [
        (Page(), bundle(), ("12345", "Test Matrix")),
        (Page(), CookieBundle(primaryOrigin="https://mp.sohu.com",
                              localStorage={"currentAccount": _RAW}), ("", "")),
        (Page(url="https://evil.example" + _URL[20:]), bundle(), ("", "")),
        (Page(url="http://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle"), bundle(), ("", "")),
        (Page(url="https://mp.sohu.com/mpfe/v4/contentManagement/news"), bundle(), ("", "")),
        (Page(count=2), bundle(), ("", "")),
        (Page(count=0), bundle(), ("", "")),
        (Page(editor_ready=False), bundle(), ("", "")),
        (Page(name="Other Matrix"), bundle(), ("12345", "Other Matrix")),
        (Page(name=""), bundle(), ("", "")),
        (Page(), bundle("tampered"), ("", "")),
        (Page(raw=json.dumps({"id": 0, "name": "Test Matrix"})), bundle(json.dumps({"id": 0, "name": "Test Matrix"})), ("", "")),
        (Page(raw=json.dumps({"id": 12345, "nickName": "Test Matrix"})), bundle(json.dumps({"id": 12345, "nickName": "Test Matrix"})), ("12345", "Test Matrix")),
    ],
)
def test_subject_requires_editor_identity_and_collected_storage(page, credentials, expected):
    assert asyncio.run(read_sohu_editor_subject(page, credentials)) == expected


def test_page_exception_does_not_expose_details():
    class Broken(Page):
        async def evaluate(self, *_args):
            raise RuntimeError("private account data")

    assert asyncio.run(read_sohu_editor_subject(Broken(), bundle())) == ("", "")


def test_editor_identity_javascript_reads_unique_visible_controls():
    if shutil.which("node") is None:
        pytest.skip("Node.js unavailable")

    class ScriptPage(Page):
        async def evaluate(self, script, selector):
            harness = """
const script = process.argv[1], selector = process.argv[2], raw = process.argv[3];
const make = textContent => ({textContent,
  getBoundingClientRect: () => ({width: 100, height: 30})});
globalThis.document = {querySelectorAll: s => s === selector ? [make('Test Matrix')] :
  s.startsWith('input[') ? [make('')] :
  s.startsWith('.ql-editor') ? [make('')] : []};
globalThis.getComputedStyle = () => ({visibility: 'visible', display: 'block'});
globalThis.sessionStorage = {getItem: key => key === 'currentAccount' ? raw : null};
process.stdout.write(JSON.stringify(eval('(' + script + ')')(selector)));
"""
            result = subprocess.run(
                ["node", "-e", harness, script, selector, _RAW],
                check=True, capture_output=True, text=True, timeout=5,
            )
            return json.loads(result.stdout)

    assert asyncio.run(read_sohu_editor_subject(ScriptPage(), bundle())) == (
        "12345", "Test Matrix",
    )


def test_new_editor_tab_must_be_unique_before_collector_switches_to_it():
    manager = Page(url="https://mp.sohu.com/mpfe/v4/contentManagement/first/page")
    editor = Page()
    context = type("Context", (), {"pages": [manager, editor]})()
    manager.context = context
    editor.context = context
    assert unique_sohu_editor_page(manager) is editor
    context.pages.append(Page())
    assert unique_sohu_editor_page(manager) is None


def test_desktop_subject_collector_switches_to_unique_editor_tab(monkeypatch):
    manager = Page(url="https://mp.sohu.com/mpfe/v4/contentManagement/first/page")
    editor = Page()
    context = type("Context", (), {"pages": [manager, editor]})()
    manager.context = context
    editor.context = context
    watched = []
    monkeypatch.setattr("app.login_service._watch_page_close", lambda sess, page: watched.append(page))

    async def collect_bundle(page, _home):
        assert page in (manager, editor)
        credentials = bundle()
        credentials.origins = [OriginStorage(
            origin="https://mp.sohu.com", sessionStorage={"currentAccount": _RAW},
        )]
        credentials.cookies = [Cookie(name="session", value="present", domain="mp.sohu.com")]
        return credentials

    async def scenario():
        service = LoginService(bundle_collector=collect_bundle,
                               collect_account_name=False, collect_platform_subject=True)
        request = LoginOpenParams(
            platform_code="sohu", login_url=manager.url, kind="selfmedia",
            allowed_origins=["https://mp.sohu.com"],
        )
        session = LoginSession(session_id="desktop-sohu", req=request, account_id=-1, page=manager)
        service.sessions[session.session_id] = session
        ambiguous = Page()
        context.pages.append(ambiguous)
        blocked = await service.collect(session.session_id)
        assert blocked.complete and blocked.platform_subject == ""
        assert session.page is manager and watched == []
        context.pages.remove(ambiguous)
        result = await service.collect(session.session_id)
        assert result.complete
        assert result.platform_subject == "12345"
        assert result.bundle.extra["sohu_target_account_name"] == "Test Matrix"
        assert session.page is editor
        assert watched == [editor]

    asyncio.run(scenario())


def test_cloud_opt_in_binds_subject_and_encrypted_target_only_after_auth():
    async def scenario(authenticated):
        page = Page()

        async def collect_bundle(_page, _home):
            credentials = bundle()
            if authenticated:
                credentials.cookies = [Cookie(name="auth", value="ok", domain=".sohu.com")]
            return credentials

        service = LoginService(bundle_collector=collect_bundle, collect_account_name=True)
        request = LoginOpenParams(
            platform_code="sohu", login_url=_URL, home_url="https://mp.sohu.com/",
            required_cookie_names=["auth"], collect_platform_subject=True,
        )
        session = LoginSession(session_id="sohu-login", req=request, account_id=-1, page=page)
        service.sessions[session.session_id] = session
        result = await service.collect(session.session_id)
        if authenticated:
            assert result.complete
            assert result.platform_subject == "12345"
            assert result.bundle.extra["sohu_target_account_name"] == "Test Matrix"
            assert result.account_name == "Test Matrix"
            assert page.calls == 1
        else:
            assert not result.complete
            assert result.platform_subject == ""
            assert page.calls == 0

    asyncio.run(scenario(True))
    asyncio.run(scenario(False))


def test_sohu_missing_editor_identity_still_saves_logged_in_credentials():
    async def collect_bundle(_page, _home):
        credentials = bundle()
        credentials.cookies = [Cookie(name="auth", value="ok", domain=".sohu.com")]
        return credentials

    async def scenario():
        service = LoginService(bundle_collector=collect_bundle, collect_account_name=False)
        request = LoginOpenParams(
            platform_code="sohu", login_url=_URL, home_url="https://mp.sohu.com/",
            auth_cookie_names=["auth"], collect_platform_subject=True,
        )
        session = LoginSession(session_id="sohu-login", req=request, account_id=-1, page=Page(count=0))
        service.sessions[session.session_id] = session
        result = await service.collect(session.session_id)
        assert result.complete
        assert result.missing == []
        assert result.platform_subject == ""

    asyncio.run(scenario())


def test_production_sohu_without_named_auth_cookie_does_not_require_editor():
    async def collect_bundle(_page, _home):
        credentials = bundle()
        credentials.cookies = [Cookie(name="sohu_session", value="present", domain=".sohu.com")]
        return credentials

    async def scenario():
        service = LoginService(bundle_collector=collect_bundle, collect_account_name=True)
        request = LoginOpenParams(
            platform_code="sohu", login_url=_URL, home_url="https://mp.sohu.com/",
            collect_platform_subject=True,  # production spec has no stable auth cookie name
        )
        session = LoginSession(session_id="sohu", req=request, account_id=-1,
                               page=Page(editor_ready=False))
        service.sessions[session.session_id] = session
        first = await service.collect(session.session_id)
        assert first.complete and first.platform_subject == ""
        session.page = Page()
        assert (await service.collect(session.session_id)).platform_subject == "12345"

    asyncio.run(scenario())


def test_cloud_login_contract_carries_sohu_subject_without_exposing_it_as_account_name():
    opened = LoginOpenRequest(platform_code="sohu", login_url=_URL, collect_platform_subject=True)
    assert opened.collect_platform_subject
    response = _collect_response(CollectResult(
        session_id="login", complete=True, bundle=bundle(), platform_subject="12345",
    ))
    assert response.platform_subject == "12345"
    assert response.account_name == ""
