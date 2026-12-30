import asyncio
import json
import shutil
import subprocess
from types import SimpleNamespace

import pytest

import app.login_service as login_service_module
from app.api.login import LoginOpenRequest, _status_response

from app.login_service import (
    LoginOpenParams,
    LoginPhase,
    LoginService,
    LoginServiceError,
    LoginSession,
    LoginStatus,
    _SOHU_ACCOUNT_FEED_JS,
    _SOHU_CREATOR_HOME_JS,
    _SOHU_FEED_DIAG_JS,
    _sohu_feed_diagnostic,
    _sohu_login_failure_note,
)
from app.login_service import (
    _collect_bundle,
    _bundle_has_credentials,
    _compact_desktop_storage,
    _discard_closed_page,
    _canonical_origin,
    _finalize_bundle_v2,
    _navigate_with_gateway_retry,
    _release,
    _run_opener,
    _run_metric_login,
    _should_retry_account_name_on_home,
    _unique_storage_bytes,
    _url_origin,
    _validate_desktop_bundle_limits,
)
from app.schemas import Cookie, CookieBundle, OriginStorage
from app.desktop_stdio import _jsonable
from app.zhihu_subject import _READ_ME_ID_JS


def test_cloud_login_open_accepts_authenticated_bundle_for_manual_viewer():
    req = LoginOpenRequest.model_validate({
        "session_id": "42",
        "platform_code": "douyin",
        "login_url": "https://creator.douyin.com/",
        "home_url": "https://creator.douyin.com/creator-micro/home",
        "allowed_origins": ["https://creator.douyin.com", "https://douyin.com"],
        "initial_bundle": {
            "schemaVersion": 2,
            "domain": "https://creator.douyin.com",
            "primaryOrigin": "https://creator.douyin.com",
            "cookies": [
                {"name": "sessionid", "value": "test", "domain": ".douyin.com", "path": "/"},
            ],
        },
    })
    assert req.initial_bundle is not None
    assert req.initial_bundle.cookies[0].name == "sessionid"
    assert req.allowed_origins == ["https://creator.douyin.com", "https://douyin.com"]


@pytest.mark.parametrize(
    ("home_url", "origin", "expected"),
    [
        (
            "https://Example.COM:443/chat?tab=new#composer",
            "https://Example.COM:443/",
            "https://example.com",
        ),
        (
            "http://Example.COM:80/chat",
            "http://Example.COM:80",
            "http://example.com",
        ),
        (
            "https://BÜCHER.example:443/chat",
            "https://BÜCHER.example:443/",
            "https://xn--bcher-kva.example",
        ),
        (
            "https://[2001:0DB8:0:0:0:0:0:1]:443/chat",
            "https://[2001:0DB8:0:0:0:0:0:1]:443/",
            "https://[2001:db8::1]",
        ),
    ],
)
def test_login_origins_use_browser_canonicalization(home_url, origin, expected):
    assert _url_origin(home_url) == expected
    assert _canonical_origin(origin) == expected


class _Frame:
    def __init__(self, origin, local=None, session=None):
        self.origin = origin
        self.local = local or {}
        self.session = session or {}

    async def evaluate(self, _script):
        return {
            "origin": self.origin,
            "localStorage": self.local,
            "sessionStorage": self.session,
        }


class _CDP:
    async def send(self, _method):
        return {
            "cookies": [
                {
                    "name": "chip",
                    "value": "v2",
                    "domain": ".example.com",
                    "path": "/",
                    "expires": 2_000_000_000,
                    "sameSite": "None",
                    "secure": True,
                    "httpOnly": True,
                    "partitionKey": {"topLevelSite": "https://example.com"},
                }
            ]
        }

    async def detach(self):
        return None


class _Context:
    def __init__(self):
        self.pages = []

    async def cookies(self):
        return [
            {
                "name": "sid",
                "value": "secret",
                "domain": ".example.com",
                "path": "/",
                "expires": 1_900_000_000,
                "sameSite": "Lax",
            }
        ]

    async def new_cdp_session(self, _page):
        return _CDP()

    async def storage_state(self):
        return {
            "origins": [
                {
                    "origin": "https://example.com",
                    "localStorage": [{"name": "jwt", "value": "local-token"}],
                }
            ]
        }


class _Page:
    def __init__(self):
        self.context = _Context()
        self.frames = [
            _Frame("https://example.com", {"jwt": "local-token"}, {"tab": "one"}),
            _Frame("https://sso.example.net", {"sso": "yes"}, {"flow": "active"}),
        ]
        self.context.pages = [self]

    async def evaluate(self, script):
        if "location.origin" in script and "localStorage" not in script:
            return "https://example.com"
        raise AssertionError("unexpected page.evaluate")


def test_collect_bundle_v2_preserves_v1_and_origin_storage():
    bundle = asyncio.run(_collect_bundle(_Page(), "https://example.com/home"))

    assert bundle.schemaVersion == 2
    assert bundle.localStorage == {"jwt": "local-token"}
    assert bundle.sessionStorage == {"tab": "one"}
    assert {item.origin for item in bundle.origins} == {
        "https://example.com",
        "https://sso.example.net",
    }
    sid, chip = bundle.cookies
    assert sid.expires == 1_900_000_000
    assert sid.sameSite == "Lax"
    assert chip.partitionKey == {"topLevelSite": "https://example.com"}


def test_desktop_finalize_normalizes_cdp_partition_key_for_go_contract():
    bundle = asyncio.run(_collect_bundle(_Page(), "https://example.com/home"))
    session = LoginSession(
        session_id="desktop",
        req=LoginOpenParams(
            platform_code="test",
            login_url="https://example.com/login",
            home_url="https://example.com/home",
            allowed_origins=["https://example.com"],
        ),
        account_id=-1,
    )

    _finalize_bundle_v2(session, bundle)

    chip = next(cookie for cookie in bundle.cookies if cookie.name == "chip")
    assert chip.partitionKey == "https://example.com"
    assert chip.domain == ".example.com"
    assert next(cookie for cookie in bundle.cookies if cookie.name == "sid").domain == ".example.com"


def test_storage_only_bundle_is_complete_for_ai_login():
    bundle = CookieBundle(
        domain="app.example.com",
        localStorage={"access_token": "secret"},
    )

    assert _bundle_has_credentials(bundle)
    assert not _bundle_has_credentials(CookieBundle(domain="app.example.com"))


def test_desktop_manual_confirm_requires_any_configured_auth_cookie():
    class Page:
        closed = False

        def is_closed(self):
            return self.closed

        async def close(self):
            self.closed = True

    async def collect_bundle(_page, _home_url):
        return CookieBundle(
            domain="creator.example.com",
            primaryOrigin="https://creator.example.com",
            cookies=[Cookie(name="bootstrap", value="anonymous", domain=".example.com")],
        )

    async def scenario():
        service = LoginService(bundle_collector=collect_bundle)
        session = LoginSession(
            session_id="xiaohongshu",
            req=LoginOpenParams(
                platform_code="xiaohongshu",
                login_url="https://creator.example.com/login",
                allowed_origins=["https://creator.example.com"],
                auth_cookie_names=["access-token", "galaxy-session"],
            ),
            account_id=-1,
            page=Page(),
            require_manual_confirm=True,
        )
        service.sessions[session.session_id] = session

        confirmed = await service.confirm(session.session_id)
        assert not confirmed.logged_in
        result = await service.collect(session.session_id)

        assert not result.complete
        assert result.missing == ["access-token", "galaxy-session"]
        assert session.status == LoginStatus.WAITING
        assert session.phase == LoginPhase.INTERACTIVE_LOGIN

    asyncio.run(scenario())


def test_desktop_auth_cookie_candidates_use_or_semantics_and_mark_success():
    class Page:
        def is_closed(self):
            return False

    async def collect_bundle(_page, _home_url):
        return CookieBundle(
            domain="creator.example.com",
            primaryOrigin="https://creator.example.com",
            cookies=[Cookie(name="galaxy-session", value="authenticated", domain=".example.com")],
        )

    async def scenario():
        service = LoginService(bundle_collector=collect_bundle)
        session = LoginSession(
            session_id="xiaohongshu",
            req=LoginOpenParams(
                platform_code="xiaohongshu",
                login_url="https://creator.example.com/login",
                allowed_origins=["https://creator.example.com"],
                auth_cookie_names=["access-token", "galaxy-session"],
            ),
            account_id=-1,
            page=Page(),
        )
        service.sessions[session.session_id] = session

        result = await service.collect(session.session_id)

        assert result.complete
        assert result.missing == []
        assert session.status == LoginStatus.SUCCESS
        assert session.phase == LoginPhase.FINALIZING

    asyncio.run(scenario())


def test_desktop_collect_requires_stable_login_before_and_after(monkeypatch):
    class Page:
        def is_closed(self):
            return False

    collected = 0

    async def collect_bundle(_page, _home_url):
        nonlocal collected
        collected += 1
        return CookieBundle(
            domain="creator.example.com",
            primaryOrigin="https://creator.example.com",
            cookies=[Cookie(name="sid", value="authenticated", domain=".example.com")],
        )

    async def scenario():
        service = LoginService(bundle_collector=collect_bundle)
        session = LoginSession(
            session_id="stable-local",
            req=LoginOpenParams(
                platform_code="demo", login_url="https://creator.example.com/login",
                allowed_origins=["https://creator.example.com"], auth_cookie_names=["sid"],
            ),
            account_id=-1, page=Page(), stable_login_detection=True,
        )
        service.sessions[session.session_id] = session

        checks = iter([False])

        async def missing_before(_session):
            return next(checks)

        monkeypatch.setattr(login_service_module, "_detect_logged_in", missing_before)
        before = await service.collect(session.session_id)
        assert not before.complete
        assert before.missing == ["logged_in"]
        assert collected == 0

        checks_after = iter([True, False])

        async def lost_after(_session):
            return next(checks_after)

        monkeypatch.setattr(login_service_module, "_detect_logged_in", lost_after)
        after = await service.collect(session.session_id)
        assert not after.complete
        assert after.missing == ["logged_in_changed"]
        assert collected == 1
        assert session.status == LoginStatus.WAITING

    asyncio.run(scenario())


def test_authenticated_metric_open_requires_live_login_and_composer(monkeypatch):
    from app import prober
    from app.prober import common
    from app.prober import login_detector
    from app.prober.rule import Rule

    class Page:
        def is_closed(self):
            return False

    clock = {"now": 100.0}
    evidence = {"login": True, "composer": True, "challenge": False}

    async def detect(_page, _rule):
        return evidence["login"]

    async def composer(_page, selectors):
        assert selectors == ["textarea"]
        return evidence["composer"]

    async def challenge(_page, _rule):
        return evidence["challenge"]

    monkeypatch.setattr(login_service_module.time, "monotonic", lambda: clock["now"])
    monkeypatch.setattr(prober, "detect_logged_in_by_rule", detect)
    monkeypatch.setattr(common, "has_interactable_input", composer)
    monkeypatch.setattr(login_detector, "has_visible_login_challenge", challenge)

    async def scenario():
        service = LoginService(stable_login_detection=True)
        session = LoginSession(
            session_id="metric-open", account_id=-1, page=Page(),
            req=LoginOpenParams(
                kind="metric", platform_code="demo",
                login_url="https://example.com/login",
                allowed_origins=["https://example.com"],
            ),
            rule=Rule(
                input_selectors=["textarea"], logged_in_check_js="() => true",
            ),
            authenticated_open=True, stable_login_detection=True,
        )
        service.sessions[session.session_id] = session

        assert not (await service.status(session.session_id)).logged_in
        clock["now"] += 1.5
        assert not (await service.status(session.session_id)).logged_in
        clock["now"] += 1.5
        assert (await service.status(session.session_id)).logged_in
        evidence["challenge"] = True
        assert not (await service.status(session.session_id)).logged_in
        evidence["challenge"] = False
        assert not (await service.status(session.session_id)).logged_in
        evidence["composer"] = False
        assert not (await service.status(session.session_id)).logged_in
        assert session.login_detection_streak == 0

    asyncio.run(scenario())


def test_authenticated_open_creates_window_before_restoring_cookies(monkeypatch):
    events = []

    class Page:
        def is_closed(self):
            return False

        def on(self, *_args):
            pass

        async def close(self):
            events.append("close")

    class Context:
        async def new_page(self):
            events.append("page")
            return Page()

    class Slot:
        async def adapt_native_window(self, _page):
            events.append("window")

    lease = SimpleNamespace(context=Context(), slot=Slot())

    class Pool:
        async def acquire(self, *_args, **_kwargs):
            return lease

        async def discard(self, _lease):
            events.append("discard")

    async def restore(_session, _lease):
        events.append("restore")

    async def navigate(_page, _url):
        events.append("navigate")

    monkeypatch.setattr(login_service_module, "_install_authenticated_bundle", restore)
    monkeypatch.setattr(login_service_module, "_navigate_with_gateway_retry", navigate)

    async def scenario():
        session = LoginSession(
            session_id="open-order", account_id=-1,
            req=LoginOpenParams(
                kind="selfmedia", platform_code="zhihu",
                login_url="https://example.com/login",
                home_url="https://example.com",
            ),
            authenticated_open=True, enable_viewer=False, discard_on_release=True,
        )
        await _run_opener(Pool(), session)
        assert events == ["page", "window", "restore", "navigate"]
        assert session.page_ready() and session.phase == LoginPhase.PROBING
        assert _status_response(
            login_service_module._status_of(session, logged_in=False)
        ).authenticated_open
        await _release(session)
        assert events[-2:] == ["close", "discard"]

    asyncio.run(scenario())


def test_authenticated_open_restore_timeout_fails_without_exposing_credentials(monkeypatch):
    events = []

    class Page:
        def is_closed(self):
            return False

        def on(self, *_args):
            pass

    class Context:
        async def new_page(self):
            events.append("page")
            return Page()

    lease = SimpleNamespace(context=Context(), slot=SimpleNamespace())

    class Pool:
        async def acquire(self, *_args, **_kwargs):
            return lease

        async def discard(self, _lease):
            events.append("discard")

    async def blocked_restore(_session, _lease):
        await asyncio.Event().wait()

    monkeypatch.setattr(login_service_module, "_install_authenticated_bundle", blocked_restore)
    monkeypatch.setattr(login_service_module, "_OPEN_RESTORE_TIMEOUT_S", 0.01)

    async def scenario():
        session = LoginSession(
            session_id="open-timeout", account_id=-1,
            req=LoginOpenParams(
                kind="selfmedia", platform_code="zhihu",
                login_url="https://example.com/login",
                home_url="https://example.com",
            ),
            authenticated_open=True, enable_viewer=False, discard_on_release=True,
        )
        await _run_opener(Pool(), session)
        assert session.status == LoginStatus.FAILED
        assert session.note == "恢复平台登录态失败，请重新登录该账号"
        assert not session.page_ready()
        assert events == ["page", "discard"]

    asyncio.run(scenario())


def test_authenticated_open_skips_stalled_window_maximization(monkeypatch):
    events = []

    class Page:
        def is_closed(self):
            return False

        def on(self, *_args):
            pass

        async def close(self):
            pass

    class Context:
        async def new_page(self):
            return Page()

    class Slot:
        async def adapt_native_window(self, _page):
            await asyncio.Event().wait()

    lease = SimpleNamespace(context=Context(), slot=Slot())

    class Pool:
        async def acquire(self, *_args, **_kwargs):
            return lease

        async def discard(self, _lease):
            pass

    async def restore(_session, _lease):
        events.append("restore")

    async def navigate(_page, _url):
        events.append("navigate")

    monkeypatch.setattr(login_service_module, "_install_authenticated_bundle", restore)
    monkeypatch.setattr(login_service_module, "_navigate_with_gateway_retry", navigate)
    monkeypatch.setattr(login_service_module, "_OPEN_WINDOW_TIMEOUT_S", 0.01)

    async def scenario():
        session = LoginSession(
            session_id="open-window", account_id=-1,
            req=LoginOpenParams(
                kind="selfmedia", platform_code="zhihu",
                login_url="https://example.com/login",
                home_url="https://example.com",
            ),
            authenticated_open=True, enable_viewer=False, discard_on_release=True,
        )
        await _run_opener(Pool(), session)
        assert session.page_ready() and session.phase == LoginPhase.PROBING
        assert events == ["restore", "navigate"]
        await _release(session)

    asyncio.run(scenario())


def test_desktop_zhihu_collect_returns_stable_subject_only_with_complete_bundle():
    class Page:
        def is_closed(self):
            return False

        async def evaluate(self, script):
            assert script == _READ_ME_ID_JS
            return "a" * 32

    async def collect_bundle(_page, _home_url):
        return CookieBundle(
            domain="www.zhihu.com",
            primaryOrigin="https://www.zhihu.com",
            cookies=[Cookie(name="z_c0", value="authenticated", domain=".zhihu.com")],
        )

    async def scenario():
        service = LoginService(
            bundle_collector=collect_bundle, collect_account_name=False,
            collect_platform_subject=True,
        )
        session = LoginSession(
            session_id="zhihu-subject",
            req=LoginOpenParams(
                platform_code="zhihu", login_url="https://www.zhihu.com/signin",
                home_url="https://www.zhihu.com/",
                allowed_origins=["https://www.zhihu.com"],
                auth_cookie_names=["z_c0"],
            ),
            account_id=-1, page=Page(),
        )
        service.sessions[session.session_id] = session
        result = await service.collect(session.session_id)
        assert result.complete
        assert result.platform_subject == "a" * 32
        assert result.account_name == ""
        assert _jsonable(result)["platformSubject"] == "a" * 32

    asyncio.run(scenario())


def test_desktop_zhihu_collect_does_not_read_id_from_incomplete_login():
    class Page:
        def is_closed(self):
            return False

        async def evaluate(self, _script):
            raise AssertionError("identity API must not run before auth cookie exists")

    async def collect_bundle(_page, _home_url):
        return CookieBundle(
            domain="www.zhihu.com", primaryOrigin="https://www.zhihu.com",
            cookies=[Cookie(name="anonymous", value="bootstrap", domain=".zhihu.com")],
        )

    async def scenario():
        service = LoginService(bundle_collector=collect_bundle, collect_platform_subject=True)
        session = LoginSession(
            session_id="zhihu-incomplete",
            req=LoginOpenParams(
                platform_code="zhihu", login_url="https://www.zhihu.com/signin",
                allowed_origins=["https://www.zhihu.com"], auth_cookie_names=["z_c0"],
            ),
            account_id=-1, page=Page(),
        )
        service.sessions[session.session_id] = session
        result = await service.collect(session.session_id)
        assert not result.complete
        assert result.platform_subject == ""

    asyncio.run(scenario())


def test_desktop_auth_cookie_does_not_auto_login_before_manual_confirm():
    class Context:
        async def cookies(self):
            return [{"name": "galaxy-session", "value": "authenticated"}]

    class Page:
        context = Context()

        def is_closed(self):
            return False

    async def scenario():
        service = LoginService(require_manual_confirm=True)
        session = LoginSession(
            session_id="desktop-waits-for-confirm",
            req=LoginOpenParams(
                platform_code="xiaohongshu",
                login_url="https://creator.example.com/login",
                auth_cookie_names=["access-token", "galaxy-session"],
            ),
            account_id=-1,
            page=Page(),
            require_manual_confirm=True,
        )
        service.sessions[session.session_id] = session

        status = await service.status(session.session_id)

        assert not status.logged_in
        assert status.page_ready
        assert not session._released

    asyncio.run(scenario())


def test_cloud_manual_confirm_keeps_legacy_collect_fallback():
    async def scenario():
        service = LoginService()
        session = LoginSession(
            session_id="cloud-manual",
            req=LoginOpenParams(
                platform_code="cloud-platform",
                login_url="https://creator.example.com/login",
                auth_cookie_names=["auth-token"],
            ),
            account_id=-1,
            require_manual_confirm=False,
        )
        service.sessions[session.session_id] = session

        confirmed = await service.confirm(session.session_id)
        assert confirmed.logged_in

    asyncio.run(scenario())


def test_desktop_confirm_returns_detected_auth_cookie_state():
    class Context:
        async def cookies(self):
            return [{"name": "galaxy-session", "value": "authenticated"}]

    class Page:
        context = Context()

        def is_closed(self):
            return False

    async def scenario():
        service = LoginService(require_manual_confirm=True)
        session = LoginSession(
            session_id="desktop-confirmed",
            req=LoginOpenParams(
                platform_code="xiaohongshu",
                login_url="https://creator.example.com/login",
                auth_cookie_names=["access-token", "galaxy-session"],
            ),
            account_id=-1,
            page=Page(),
            require_manual_confirm=True,
        )
        service.sessions[session.session_id] = session

        confirmed = await service.confirm(session.session_id)

        assert confirmed.logged_in
        assert confirmed.manual_confirm
        assert confirmed.page_ready
        assert not session._released

    asyncio.run(scenario())


def test_desktop_early_confirm_without_auth_cookie_keeps_window_open():
    class Context:
        async def cookies(self):
            return [{"name": "bootstrap", "value": "anonymous"}]

    class Page:
        context = Context()
        closed = False

        def is_closed(self):
            return self.closed

        async def close(self):
            self.closed = True

    async def scenario():
        service = LoginService(require_manual_confirm=True)
        page = Page()
        session = LoginSession(
            session_id="desktop-too-early",
            req=LoginOpenParams(
                platform_code="xiaohongshu",
                login_url="https://creator.example.com/login",
                auth_cookie_names=["access-token", "galaxy-session"],
            ),
            account_id=-1,
            page=page,
            require_manual_confirm=True,
        )
        service.sessions[session.session_id] = session

        confirmed = await service.confirm(session.session_id)

        assert not confirmed.logged_in
        assert confirmed.manual_confirm
        assert confirmed.page_ready
        assert not page.closed
        assert not session._released
        assert session.status == LoginStatus.WAITING

    asyncio.run(scenario())


def test_desktop_storage_only_manifest_still_completes_without_auth_cookie_names():
    class Page:
        def is_closed(self):
            return False

    async def collect_bundle(_page, _home_url):
        return CookieBundle(
            domain="app.example.com",
            primaryOrigin="https://app.example.com",
            origins=[
                OriginStorage(
                    origin="https://app.example.com",
                    localStorage={"access_token": "storage-secret"},
                )
            ],
        )

    async def scenario():
        service = LoginService(
            bundle_collector=collect_bundle,
            require_manual_confirm=True,
        )
        session = LoginSession(
            session_id="storage-ai",
            req=LoginOpenParams(
                platform_code="storage-ai",
                login_url="https://app.example.com/login",
                allowed_origins=["https://app.example.com"],
                auth_cookie_names=[],
            ),
            account_id=-1,
            page=Page(),
            require_manual_confirm=True,
        )
        service.sessions[session.session_id] = session

        before = await service.status(session.session_id)
        assert not before.logged_in
        confirmed = await service.confirm(session.session_id)
        assert confirmed.logged_in
        result = await service.collect(session.session_id)

        assert result.complete
        assert result.bundle.localStorage == {"access_token": "storage-secret"}
        assert session.status == LoginStatus.SUCCESS

    asyncio.run(scenario())


def test_http_login_keeps_automatic_auth_cookie_detection():
    class Context:
        async def cookies(self):
            return [{"name": "sid", "value": "authenticated"}]

    class Page:
        context = Context()

        def is_closed(self):
            return False

    async def scenario():
        service = LoginService()
        session = LoginSession(
            session_id="cloud-auto-detect",
            req=LoginOpenParams(
                platform_code="legacy",
                login_url="https://example.com/login",
                auth_cookie_names=["sid"],
            ),
            account_id=-1,
            page=Page(),
        )
        service.sessions[session.session_id] = session

        status = await service.status(session.session_id)

        assert status.logged_in
        assert not status.manual_confirm

    asyncio.run(scenario())


def test_desktop_auto_detection_requires_three_stable_auth_cookie_polls():
    class Context:
        async def cookies(self):
            return [{"name": "sid", "value": "authenticated"}]

    class Page:
        context = Context()

        def is_closed(self):
            return False

    async def scenario():
        service = LoginService(stable_login_detection=True)
        session = LoginSession(
            session_id="desktop-auto-detect",
            req=LoginOpenParams(
                platform_code="desktop",
                login_url="https://example.com/login",
                auth_cookie_names=["sid"],
            ),
            account_id=-1,
            page=Page(),
            stable_login_detection=True,
        )
        service.sessions[session.session_id] = session

        first = await service.status(session.session_id)
        second = await service.status(session.session_id)
        third = await service.status(session.session_id)

        assert not first.logged_in
        assert not second.logged_in
        assert third.logged_in
        assert session.login_detection_streak == 3

    asyncio.run(scenario())


@pytest.mark.parametrize("platform_code", ["sohu", "netease", "eastmoney"])
def test_desktop_selfmedia_page_rule_does_not_require_metric_composer(
    monkeypatch, platform_code
):
    from app import prober
    from app.prober import login_detector
    from app.prober.rule import parse_rule

    class Page:
        def is_closed(self):
            return False

    async def logged_in(_page, _rule):
        return True

    async def no_challenge(_page, _rule):
        return False

    monkeypatch.setattr(prober, "detect_logged_in_by_rule", logged_in)
    monkeypatch.setattr(login_detector, "has_visible_login_challenge", no_challenge)

    async def scenario():
        service = LoginService(stable_login_detection=True)
        session = LoginSession(
            session_id=f"{platform_code}-selfmedia-rule",
            req=LoginOpenParams(
                kind="selfmedia",
                platform_code=platform_code,
                login_url="https://example.com/creator",
                rule={"login_check": {"js": "() => true"}},
            ),
            account_id=-1,
            page=Page(),
            rule=parse_rule({"login_check": {"js": "() => true"}}),
            stable_login_detection=True,
        )
        service.sessions[session.session_id] = session

        assert not session.is_metric()
        assert not (await service.status(session.session_id)).logged_in
        assert not (await service.status(session.session_id)).logged_in
        assert (await service.status(session.session_id)).logged_in

    asyncio.run(scenario())


@pytest.mark.parametrize(
    ("url", "body", "account", "expected"),
    [
        ("https://mp.sohu.com/home?from=passport", "我的内容 发布内容", "财源广进客满满", True),
        ("https://mp.sohu.com/", "我的内容 发布内容", "财源广进客满满", False),
        ("https://mp.sohu.com/login", "我的内容 发布内容", "财源广进客满满", False),
        ("https://passport.sohu.com/home", "我的内容 发布内容", "财源广进客满满", False),
        ("https://mp.sohu.com/home", "登录 注册", "财源广进客满满", False),
        ("https://mp.sohu.com/home", "我的内容 发布内容", "", False),
        ("https://mp.sohu.com/home", "我的内容 发布内容", "登录", False),
    ],
)
def test_sohu_creator_home_js_requires_logged_in_shell(url, body, account, expected):
    node = shutil.which("node")
    if node is None:
        pytest.skip("Node.js is needed to evaluate the packaged login predicate")
    harness = """
const input = JSON.parse(process.argv[1]);
const url = new URL(input.url);
global.location = { hostname: url.hostname, pathname: url.pathname };
global.window = { innerWidth: 1280 };
const rect = (left, top, width, height) => ({ left, top, width, height });
const parent = {
  innerText: input.account,
  parentElement: null,
  getBoundingClientRect: () => rect(900, 30, 140, 44),
};
const image = {
  parentElement: parent,
  getBoundingClientRect: () => rect(900, 35, 32, 32),
};
global.document = {
  body: { innerText: input.body },
  documentElement: { clientWidth: 1280 },
  images: input.account ? [image] : [],
};
global.getComputedStyle = () => ({ display: 'block', visibility: 'visible', opacity: '1' });
console.log(JSON.stringify((RULE)()));
""".replace("RULE", _SOHU_CREATOR_HOME_JS)
    completed = subprocess.run(
        [node, "-e", harness, json.dumps({"url": url, "body": body, "account": account})],
        check=True,
        capture_output=True,
        text=True,
        timeout=5,
    )
    assert json.loads(completed.stdout) is expected


@pytest.mark.parametrize(
    ("url", "authenticated", "switch", "counters", "visible", "left", "expected"),
    [
        ("https://mp.sohu.com/?spm=passport", True, True, "none", True, 900, True),
        ("https://mp.sohu.com/", True, False, "number", True, 900, True),
        ("https://mp.sohu.com/", True, False, "placeholder", True, 900, True),
        ("https://mp.sohu.com/", True, False, "none", True, 900, False),
        ("https://mp.sohu.com/", False, False, "none", True, 900, False),
        ("https://mp.sohu.com/", True, False, "placeholder", False, 900, False),
        ("https://mp.sohu.com/", True, False, "placeholder", True, 100, False),
        ("https://mp.sohu.com/login", True, False, "placeholder", True, 900, False),
        ("https://passport.sohu.com/", True, False, "placeholder", True, 900, False),
    ],
)
def test_sohu_feed_js_requires_visible_authenticated_account_card(
    url, authenticated, switch, counters, visible, left, expected,
):
    node = shutil.which("node")
    if node is None:
        pytest.skip("Node.js is needed to evaluate the packaged login predicate")
    harness = """
const input = JSON.parse(process.argv[1]);
const url = new URL(input.url);
global.location = { hostname: url.hostname, pathname: url.pathname };
global.window = { innerWidth: 1280 };
const card = {
  innerText: input.authenticated
    ? [...(input.switch ? ['切换账号'] : []), '求真商评',
       ...(input.counters === 'number' ? ['160文章', '1.2万阅读'] :
           input.counters === 'placeholder' ? ['-文章', '-阅读'] : []),
       '发布内容', '任务中心', '互动管理', '数据分析', '创作中心'].join('\\n')
    : ['登录', '注册', '搜狐号精选', '发布内容', '任务中心', '创作中心'].join('\\n'),
  getBoundingClientRect: () => ({ left: input.left, top: 95, width: 260, height: 190 }),
};
global.document = {
  documentElement: { clientWidth: 1280 },
  querySelectorAll: () => [card],
};
global.getComputedStyle = () => ({ display: input.visible ? 'block' : 'none',
                                    visibility: 'visible', opacity: '1' });
console.log(JSON.stringify((RULE)()));
""".replace("RULE", _SOHU_ACCOUNT_FEED_JS)
    completed = subprocess.run(
        [node, "-e", harness, json.dumps({"url": url, "authenticated": authenticated,
                                         "switch": switch, "counters": counters,
                                         "visible": visible, "left": left})],
        check=True,
        capture_output=True,
        text=True,
        timeout=5,
    )
    assert json.loads(completed.stdout) is expected


def test_sohu_manual_failure_reports_tab_stage_without_sensitive_url():
    home = SimpleNamespace(url="https://mp.sohu.com/home?spm=private-value")
    feed = SimpleNamespace(url="https://mp.sohu.com/?session=private-value")
    assert "创作中心标签页" in _sohu_login_failure_note([home, feed], False)
    assert "账号卡片未匹配" in _sohu_login_failure_note([feed], False)
    assert "登录或验证弹窗" in _sohu_login_failure_note([home], True)
    assert "未找到" in _sohu_login_failure_note([], False)
    assert "private-value" not in _sohu_login_failure_note([home, feed], False)


def test_sohu_feed_diagnostic_returns_only_fixed_control_flags(monkeypatch):
    from app.prober import common

    page = SimpleNamespace(url="https://mp.sohu.com/?session=secret")

    async def evidence(_page, script, default=None):
        assert script == _SOHU_FEED_DIAG_JS
        return {"switch": True, "publish": True, "task": False,
                "creator": True, "account": "求真商评", "cookie": "secret"}

    monkeypatch.setattr(common, "eval_js", evidence)
    note = asyncio.run(_sohu_feed_diagnostic([page]))
    assert "110100" in note
    assert "求真商评" not in note
    assert "secret" not in note


def test_desktop_sohu_detects_creator_tab_and_collects_from_that_tab(monkeypatch):
    from app import prober
    from app.prober import common, login_detector
    from app.prober.rule import parse_rule

    class Context:
        pages = []

    class Page:
        def __init__(self, url, context):
            self.url = url
            self.context = context
            self.closed = False
            self.close_callbacks = []

        def is_closed(self):
            return self.closed

        def on(self, event, callback):
            assert event == "close"
            self.close_callbacks.append(callback)

    context = Context()
    feed = Page("https://mp.sohu.com/", context)
    creator = Page("https://mp.sohu.com/home?from=feed", context)
    context.pages = [feed, creator]

    async def old_rule_does_not_match(_page, _rule):
        return False

    async def page_evidence(page, script):
        if script == _SOHU_CREATOR_HOME_JS:
            return page is creator
        if script == _SOHU_ACCOUNT_FEED_JS:
            return False
        raise AssertionError("unexpected predicate")

    async def no_challenge(_page, _rule):
        return False

    monkeypatch.setattr(prober, "detect_logged_in_by_rule", old_rule_does_not_match)
    monkeypatch.setattr(common, "eval_bool", page_evidence)
    monkeypatch.setattr(login_detector, "has_visible_login_challenge", no_challenge)

    async def scenario():
        service = LoginService(stable_login_detection=True)
        session = LoginSession(
            session_id="sohu-second-tab",
            req=LoginOpenParams(
                kind="selfmedia",
                platform_code="sohu",
                login_url="https://mp.sohu.com/",
                allowed_origins=["https://mp.sohu.com"],
            ),
            account_id=-1,
            page=feed,
            rule=parse_rule({"login_check": {"js": "() => false"}}),
            stable_login_detection=True,
        )
        service.sessions[session.session_id] = session
        assert not (await service.status(session.session_id)).logged_in
        assert not (await service.status(session.session_id)).logged_in
        assert (await service.status(session.session_id)).logged_in
        assert session.page is creator
        assert len(creator.close_callbacks) == 1

        # The initial feed tab can close without discarding the live creator tab.
        feed.closed = True
        await _discard_closed_page(session, feed)
        assert session.status == LoginStatus.WAITING
        assert not session._released

        # Closing the last tab discards the session; never save implicitly.
        creator.closed = True
        await _discard_closed_page(session, creator)
        assert session.status == LoginStatus.CANCELLED
        assert session._released

    asyncio.run(scenario())


def test_desktop_sohu_default_feed_auto_and_manual_require_account_card(monkeypatch):
    from app import prober
    from app.prober import common, login_detector
    from app.prober.rule import parse_rule

    class Context:
        pages = []

    class Page:
        url = "https://mp.sohu.com/?from=passport"

        def __init__(self, context):
            self.context = context

        def is_closed(self):
            return False

    context = Context()
    page = Page(context)
    context.pages = [page]
    evidence = {"account_card": True}

    async def old_rule_does_not_match(_page, _rule):
        return False

    async def page_evidence(_page, script):
        return script == _SOHU_ACCOUNT_FEED_JS and evidence["account_card"]

    async def no_challenge(_page, _rule):
        return False

    monkeypatch.setattr(prober, "detect_logged_in_by_rule", old_rule_does_not_match)
    monkeypatch.setattr(common, "eval_bool", page_evidence)
    monkeypatch.setattr(login_detector, "has_visible_login_challenge", no_challenge)

    async def scenario():
        service = LoginService(stable_login_detection=True)
        session = LoginSession(
            session_id="sohu-feed",
            req=LoginOpenParams(
                kind="selfmedia",
                platform_code="sohu",
                login_url="https://mp.sohu.com/",
                allowed_origins=["https://mp.sohu.com"],
            ),
            account_id=-1,
            page=page,
            rule=parse_rule({"login_check": {"js": "() => false"}}),
            stable_login_detection=True,
        )
        service.sessions[session.session_id] = session
        assert not (await service.status(session.session_id)).logged_in
        assert not (await service.status(session.session_id)).logged_in
        assert (await service.status(session.session_id)).logged_in
        evidence["account_card"] = False
        assert not (await service.confirm(session.session_id)).logged_in
        evidence["account_card"] = True
        assert (await service.confirm(session.session_id)).logged_in

    asyncio.run(scenario())


def test_desktop_sohu_home_fallback_auto_and_manual_share_evidence(monkeypatch):
    from app import prober
    from app.prober import common, login_detector
    from app.prober.rule import parse_rule

    class Page:
        url = "https://mp.sohu.com/home?from=passport"

        def is_closed(self):
            return False

    async def old_rule_does_not_match(_page, _rule):
        return False

    async def creator_home_matches(_page, script):
        assert script == _SOHU_CREATOR_HOME_JS
        return True

    async def no_challenge(_page, _rule):
        return False

    monkeypatch.setattr(prober, "detect_logged_in_by_rule", old_rule_does_not_match)
    monkeypatch.setattr(common, "eval_bool", creator_home_matches)
    monkeypatch.setattr(login_detector, "has_visible_login_challenge", no_challenge)

    async def scenario():
        service = LoginService(stable_login_detection=True)
        session = LoginSession(
            session_id="sohu-creator-home",
            req=LoginOpenParams(
                kind="selfmedia",
                platform_code="sohu",
                login_url="https://mp.sohu.com/mpfe/v4/contentManagement/first/page",
            ),
            account_id=-1,
            page=Page(),
            rule=parse_rule({"login_check": {"js": "() => false"}}),
            stable_login_detection=True,
        )
        service.sessions[session.session_id] = session
        assert not (await service.status(session.session_id)).logged_in
        assert not (await service.status(session.session_id)).logged_in
        assert (await service.status(session.session_id)).logged_in

        session.login_detection_streak = 0
        confirmed = await service.confirm(session.session_id)
        assert confirmed.logged_in
        assert confirmed.manual_confirm

        session.page.url = "https://mp.sohu.com/"
        assert not (await service.status(session.session_id)).logged_in

    asyncio.run(scenario())


def test_desktop_sohu_manual_confirm_reports_missing_page_evidence(monkeypatch):
    from app import prober
    from app.prober import login_detector
    from app.prober.rule import parse_rule

    class Page:
        def is_closed(self):
            return False

    evidence = {"logged_in": False}

    async def detect(_page, _rule):
        return evidence["logged_in"]

    async def no_challenge(_page, _rule):
        return False

    monkeypatch.setattr(prober, "detect_logged_in_by_rule", detect)
    monkeypatch.setattr(login_detector, "has_visible_login_challenge", no_challenge)

    async def scenario():
        service = LoginService(stable_login_detection=True)
        session = LoginSession(
            session_id="sohu-manual-page-rule",
            req=LoginOpenParams(
                kind="selfmedia",
                platform_code="sohu",
                login_url="https://mp.sohu.com/mpfe/v4/contentManagement/first/page",
            ),
            account_id=-1,
            page=Page(),
            rule=parse_rule({"login_check": {"js": "() => true"}}),
            stable_login_detection=True,
        )
        service.sessions[session.session_id] = session

        first = await service.confirm(session.session_id)
        assert not first.logged_in
        assert "S01" in first.note
        assert "kind_selfmedia=1" in first.note
        assert "allowed_origins_present=0" in first.note
        evidence["logged_in"] = True
        second = await service.status(session.session_id)
        assert second.logged_in
        assert second.note == ""

    asyncio.run(scenario())


def test_desktop_rule_manual_confirm_never_replaces_login_evidence(monkeypatch):
    from app.prober import common
    from app.prober.rule import Rule

    class Page:
        def is_closed(self):
            return False

    async def composer_ready(_page, _selectors):
        return True

    monkeypatch.setattr(common, "has_interactable_input", composer_ready)

    async def scenario():
        service = LoginService(allow_probe=False, stable_login_detection=True)
        session = LoginSession(
            session_id="sohu-manual-confirm",
            req=LoginOpenParams(
                platform_code="sohu",
                login_url="https://mp.sohu.com/mpfe/v4/contentManagement/first/page",
                rule={"login_check": {"js": "() => false"}},
            ),
            account_id=-1,
            page=Page(),
            rule=Rule(platform_code="sohu"),
            allow_probe=False,
            stable_login_detection=True,
        )
        service.sessions[session.session_id] = session

        confirmed = await service.confirm(session.session_id)
        second = await service.status(session.session_id)
        third = await service.status(session.session_id)

        assert not confirmed.logged_in
        assert not second.logged_in
        assert not third.logged_in
        assert confirmed.manual_confirm
        assert not session.probe_done
        assert session.phase == LoginPhase.INTERACTIVE_LOGIN

    asyncio.run(scenario())


def test_desktop_rule_status_poll_is_read_only_and_worker_samples_over_time(
    monkeypatch,
):
    from app import login_service as login_service_module
    from app import prober
    from app.prober import common
    from app.prober.rule import Rule

    class Page:
        def is_closed(self):
            return False

    calls = 0
    first_sample = asyncio.Event()

    async def detected(_page, _rule):
        nonlocal calls
        calls += 1
        if calls == 1:
            first_sample.set()
        return True

    async def composer_ready(_page, _selectors):
        return True

    monkeypatch.setattr(prober, "detect_logged_in_by_rule", detected)
    monkeypatch.setattr(common, "has_interactable_input", composer_ready)
    monkeypatch.setattr(login_service_module, "_METRIC_LOGIN_SETTLE_S", 0.0)
    monkeypatch.setattr(
        login_service_module, "_METRIC_LOGIN_SAMPLE_INTERVAL_S", 0.04
    )

    async def scenario():
        service = LoginService(allow_probe=False, stable_login_detection=True)
        session = LoginSession(
            session_id="sohu-auto-detect",
            req=LoginOpenParams(
                platform_code="sohu",
                login_url="https://mp.sohu.com/mpfe/v4/contentManagement/first/page",
                rule={"login_check": {"js": "() => true"}},
            ),
            account_id=-1,
            page=Page(),
            rule=Rule(
                platform_code="sohu", logged_in_check_js="() => true"
            ),
            allow_probe=False,
            stable_login_detection=True,
        )
        service.sessions[session.session_id] = session

        # Status polling never evaluates the DOM or advances the stability streak.
        for _ in range(20):
            assert not (await service.status(session.session_id)).logged_in
        assert calls == 0
        assert session.login_detection_streak == 0

        worker = asyncio.create_task(_run_metric_login(session))
        await asyncio.wait_for(first_sample.wait(), timeout=1)
        first_sample_at = asyncio.get_running_loop().time()

        # Even after the first valid background sample, a burst of status reads
        # remains read-only and cannot manufacture the remaining observations.
        for _ in range(20):
            assert not (await service.status(session.session_id)).logged_in
        assert calls == 1
        assert session.login_detection_streak == 1

        await asyncio.wait_for(worker, timeout=1)
        stable_elapsed = asyncio.get_running_loop().time() - first_sample_at

        assert (await service.status(session.session_id)).logged_in
        assert session.probe_done
        assert session.phase == LoginPhase.FINALIZING
        assert calls == 3
        assert session.login_detection_streak == 3
        assert stable_elapsed >= 0.06

    asyncio.run(scenario())


def test_metric_login_is_passive_and_never_uses_probe_question(monkeypatch):
    from app import prober
    from app.prober import common
    from app.prober.rule import Rule

    class Page:
        def is_closed(self):
            return False

        async def wait_for_load_state(self, _state):
            return None

        async def focus(self, *_args, **_kwargs):
            raise AssertionError("passive login must not focus a composer")

        async def evaluate(self, *_args, **_kwargs):
            raise AssertionError("passive login must not inject or dispatch a message")

    login_checks = 0
    composer_checks = 0

    async def logged_in(_page, _rule):
        nonlocal login_checks
        login_checks += 1
        return True

    async def composer_ready(_page, selectors):
        nonlocal composer_checks
        composer_checks += 1
        assert selectors == ["[contenteditable='true']"]
        return True

    async def no_delay(*_args, **_kwargs):
        return None

    monkeypatch.setattr(prober, "detect_logged_in_by_rule", logged_in)
    monkeypatch.setattr(common, "has_interactable_input", composer_ready)
    monkeypatch.setattr(asyncio, "sleep", no_delay)

    session = LoginSession(
        session_id="metric-passive",
        req=LoginOpenParams(
            platform_code="doubao",
            login_url="https://example.com/login",
            probe_question="THIS MUST NEVER BE SENT",
        ),
        account_id=-1,
        page=Page(),
        rule=Rule(
            platform_code="doubao",
            input_selectors=["[contenteditable='true']"],
            logged_in_check_js="() => true",
        ),
    )

    asyncio.run(_run_metric_login(session))

    assert session.probe_done
    assert session.phase == LoginPhase.FINALIZING
    assert login_checks == composer_checks == 3
    assert not hasattr(prober, "probe_send_message")


def test_metric_login_does_not_accept_login_evidence_without_composer(monkeypatch):
    from app import prober
    from app.prober import common
    from app.prober.rule import Rule

    class Page:
        checks = 0

        def is_closed(self):
            self.checks += 1
            # End the polling loop after enough failed composer checks.
            return self.checks > 8

        async def wait_for_load_state(self, _state):
            return None

    async def logged_in(_page, _rule):
        return True

    async def no_composer(_page, _selectors):
        return False

    async def no_delay(*_args, **_kwargs):
        return None

    monkeypatch.setattr(prober, "detect_logged_in_by_rule", logged_in)
    monkeypatch.setattr(common, "has_interactable_input", no_composer)
    monkeypatch.setattr(asyncio, "sleep", no_delay)
    page = Page()
    session = LoginSession(
        session_id="metric-no-composer",
        req=LoginOpenParams(platform_code="x", login_url="https://example.com"),
        account_id=-1,
        page=page,
        rule=Rule(
            platform_code="x",
            input_selectors=["textarea"],
            logged_in_check_js="() => true",
        ),
    )

    asyncio.run(_run_metric_login(session))

    assert not session.probe_done
    assert session.phase == LoginPhase.INTERACTIVE_LOGIN


def test_metric_login_visible_captcha_vetoes_login_and_composer(monkeypatch):
    from app import prober
    from app.prober import common
    from app.prober.rule import CaptchaConfig, Rule

    class Page:
        def is_closed(self):
            return False

        async def wait_for_load_state(self, _state):
            return None

        async def focus(self, *_args, **_kwargs):
            raise AssertionError("captcha-gated login must not focus a composer")

    session = LoginSession(
        session_id="metric-captcha-veto",
        req=LoginOpenParams(platform_code="x", login_url="https://example.com"),
        account_id=-1,
        page=Page(),
        rule=Rule(
            platform_code="x",
            input_selectors=["textarea"],
            logged_in_check_js="() => true",
            captcha_config=CaptchaConfig(selectors=[".captcha"]),
        ),
        captcha_solved=True,
    )
    captcha_checks = 0

    async def captcha_visible(_page, _config):
        nonlocal captcha_checks
        captcha_checks += 1
        if captcha_checks >= 3:
            session.status = LoginStatus.CANCELLED
        return True

    async def logged_in(_page, _rule):
        return True

    async def composer_ready(_page, _selectors):
        return True

    async def no_delay(*_args, **_kwargs):
        return None

    monkeypatch.setattr(common, "detect_captcha", captcha_visible)
    monkeypatch.setattr(prober, "detect_logged_in_by_rule", logged_in)
    monkeypatch.setattr(common, "has_interactable_input", composer_ready)
    monkeypatch.setattr(asyncio, "sleep", no_delay)

    asyncio.run(_run_metric_login(session))

    assert captcha_checks == 3
    assert session.captcha_pending
    assert not session.captcha_solved
    assert session.phase == LoginPhase.CAPTCHA_PENDING
    assert session.login_detection_streak == 0
    assert not session.probe_done


def test_metric_manual_confirm_cannot_override_explicit_failed_login_check(
    monkeypatch,
):
    from app import prober
    from app.prober import common
    from app.prober.rule import Rule

    class Page:
        def is_closed(self):
            return False

    async def not_logged_in(_page, _rule):
        return False

    async def composer_ready(_page, _selectors):
        return True

    monkeypatch.setattr(prober, "detect_logged_in_by_rule", not_logged_in)
    monkeypatch.setattr(common, "has_interactable_input", composer_ready)

    async def scenario():
        service = LoginService(allow_probe=False, stable_login_detection=True)
        session = LoginSession(
            session_id="explicit-login-failed",
            req=LoginOpenParams(
                platform_code="x",
                login_url="https://example.com/login",
                rule={"logged_in_check_js": "() => false"},
            ),
            account_id=-1,
            page=Page(),
            rule=Rule(
                platform_code="x",
                input_selectors=["textarea"],
                logged_in_check_js="() => false",
            ),
            allow_probe=False,
            stable_login_detection=True,
        )
        service.sessions[session.session_id] = session

        assert not (await service.confirm(session.session_id)).logged_in
        assert not (await service.status(session.session_id)).logged_in
        assert not (await service.status(session.session_id)).logged_in
        assert not session.probe_done

    asyncio.run(scenario())


def test_desktop_auto_detection_requires_each_alternative_cookie_group():
    class Context:
        calls = 0

        async def cookies(self):
            self.calls += 1
            cookies = [{"name": "tracknick", "value": "account"}]
            if self.calls >= 2:
                cookies.append({"name": "cookie2", "value": "session"})
            return cookies

    class Page:
        context = Context()

        def is_closed(self):
            return False

    async def scenario():
        service = LoginService(stable_login_detection=True)
        session = LoginSession(
            session_id="taojianghu-auto-detect",
            req=LoginOpenParams(
                platform_code="taojianghu",
                login_url="https://jianghu.taobao.com/",
                auth_cookie_groups=[
                    ["unb", "_nk_", "tracknick", "lgc"],
                    ["cookie2", "cookie17", "sgcookie", "skt"],
                ],
            ),
            account_id=-1,
            page=Page(),
            stable_login_detection=True,
        )
        service.sessions[session.session_id] = session

        assert not (await service.status(session.session_id)).logged_in
        assert not (await service.status(session.session_id)).logged_in
        assert not (await service.status(session.session_id)).logged_in
        assert (await service.status(session.session_id)).logged_in

    asyncio.run(scenario())


def test_taojianghu_account_name_fallback_does_not_navigate_to_not_found_home():
    taojianghu = LoginSession(
        session_id="taojianghu-login",
        req=LoginOpenParams(
            platform_code="taojianghu",
            login_url="https://jianghu.taobao.com/",
            home_url="https://jianghu.taobao.com/topicId/122601",
        ),
        account_id=-1,
    )
    normal = LoginSession(
        session_id="normal-login",
        req=LoginOpenParams(
            platform_code="toutiao",
            login_url="https://mp.toutiao.com/",
            home_url="https://mp.toutiao.com/profile_v4/index",
        ),
        account_id=-2,
    )

    assert not _should_retry_account_name_on_home(taojianghu)
    assert _should_retry_account_name_on_home(normal)


def test_desktop_service_is_single_session_and_cancels_pending_open():
    class Pool:
        available = True

        async def acquire(self, *_args, **_kwargs):
            await asyncio.Event().wait()

    async def scenario():
        service = LoginService(
            Pool(), enable_viewer=False, allow_probe=False, discard_on_release=True, max_sessions=1
        )
        result = await service.open(
            LoginOpenParams(platform_code="test", login_url="https://example.com/login")
        )
        session = service.sessions[result.session_id]
        assert not session.enable_viewer
        assert not session.allow_probe
        assert session.discard_on_release
        with pytest.raises(LoginServiceError) as raised:
            await service.open(
                LoginOpenParams(platform_code="test", login_url="https://example.com/login")
            )
        assert raised.value.status_code == 409
        await service.close(result.session_id)
        await asyncio.sleep(0)
        assert session.opener_task.cancelled()

    asyncio.run(scenario())


def test_desktop_service_reaps_user_closed_session_before_next_open():
    class Pool:
        available = True

        async def acquire(self, *_args, **_kwargs):
            await asyncio.Event().wait()

    async def scenario():
        service = LoginService(
            Pool(), enable_viewer=False, allow_probe=False, discard_on_release=True, max_sessions=1
        )
        first = await service.open(
            LoginOpenParams(platform_code="sohu", login_url="https://mp.sohu.com/")
        )
        stale = service.sessions[first.session_id]
        await _release(stale)
        assert stale._released
        assert first.session_id in service.sessions

        second = await service.open(
            LoginOpenParams(platform_code="sohu", login_url="https://mp.sohu.com/")
        )
        assert second.session_id != first.session_id
        assert first.session_id not in service.sessions
        await service.close(second.session_id)

    asyncio.run(scenario())


def test_release_discards_desktop_context_immediately():
    class Page:
        closed = False

        def is_closed(self):
            return self.closed

        async def close(self):
            self.closed = True

    class Pool:
        def __init__(self):
            self.discarded = []

        async def discard(self, lease):
            self.discarded.append(lease)

    async def scenario():
        pool = Pool()
        lease = object()
        page = Page()
        session = LoginSession(
            session_id="desktop",
            req=SimpleNamespace(),
            account_id=-1,
            page=page,
            lease=lease,
            pool=pool,
            enable_viewer=False,
            discard_on_release=True,
        )
        await _release(session)
        assert page.closed
        assert pool.discarded == [lease]

    asyncio.run(scenario())


def test_desktop_bundle_rejects_cloud_limit_overflow():
    bundle = CookieBundle(
        cookies=[
            Cookie(name=f"c{index}", value="x", domain="example.com")
            for index in range(501)
        ]
    )
    with pytest.raises(LoginServiceError, match="条目超过安全限制"):
        _validate_desktop_bundle_limits(bundle)


def test_desktop_bundle_counts_primary_storage_mirror_once():
    value = "x" * (600 << 10)
    origin = OriginStorage(
        origin="https://www.doubao.com",
        localStorage={"app-state": value},
    )
    bundle = CookieBundle(
        primaryOrigin=origin.origin,
        localStorage=dict(origin.localStorage),
        origins=[origin],
    )

    assert _unique_storage_bytes(bundle) < 1 << 20
    _validate_desktop_bundle_limits(bundle)


def test_desktop_bundle_compacts_cache_before_generic_storage():
    origin = OriginStorage(
        origin="https://www.doubao.com",
        localStorage={
            "access_token": "credential-must-survive",
            "conversation-history-cache": "x" * (600 << 10),
            "workspace-state": "y" * (600 << 10),
            "small-ui-state": "keep-when-cache-is-enough",
        },
    )
    bundle = CookieBundle(
        primaryOrigin=origin.origin,
        localStorage=dict(origin.localStorage),
        origins=[origin],
    )

    assert _compact_desktop_storage(bundle, platform_code="doubao")

    assert origin.localStorage["access_token"] == "credential-must-survive"
    assert "conversation-history-cache" not in origin.localStorage
    assert origin.localStorage["workspace-state"].startswith("y")
    assert origin.localStorage["small-ui-state"] == "keep-when-cache-is-enough"
    assert bundle.localStorage == origin.localStorage
    _validate_desktop_bundle_limits(bundle)


def test_desktop_bundle_does_not_truncate_oversized_credentials():
    origin = OriginStorage(
        origin="https://www.doubao.com",
        localStorage={"auth-token": "x" * ((1 << 20) + 1)},
    )
    bundle = CookieBundle(
        primaryOrigin=origin.origin,
        localStorage=dict(origin.localStorage),
        origins=[origin],
    )

    assert not _compact_desktop_storage(bundle, platform_code="doubao")
    assert origin.localStorage["auth-token"].endswith("x")
    assert len(origin.localStorage["auth-token"]) == (1 << 20) + 1
    with pytest.raises(LoginServiceError, match="storage 超过安全限制"):
        _validate_desktop_bundle_limits(bundle)


def test_desktop_bundle_compacts_top_level_storage_without_origins():
    bundle = CookieBundle(
        localStorage={
            "jwt": "credential-must-survive",
            "message-cache": "x" * ((1 << 20) + 1),
        }
    )

    assert _compact_desktop_storage(bundle, platform_code="storage-only")
    assert bundle.localStorage == {"jwt": "credential-must-survive"}
    _validate_desktop_bundle_limits(bundle)


@pytest.mark.asyncio
async def test_login_navigation_retries_transient_gateway_responses(monkeypatch):
    class Response:
        def __init__(self, status):
            self.status = status

    class Page:
        def __init__(self):
            self.statuses = [502, 503, 200]
            self.calls = 0

        async def goto(self, url, **kwargs):
            assert url == "https://creator.example.com/"
            assert kwargs["wait_until"] == "commit"
            self.calls += 1
            return Response(self.statuses.pop(0))

    async def no_sleep(_delay):
        return None

    monkeypatch.setattr("app.login_service.asyncio.sleep", no_sleep)
    page = Page()
    await _navigate_with_gateway_retry(page, "https://creator.example.com/")
    assert page.calls == 3


@pytest.mark.asyncio
async def test_login_navigation_stops_after_bounded_gateway_retries(monkeypatch):
    class Response:
        status = 502

    class Page:
        calls = 0

        async def goto(self, _url, **_kwargs):
            self.calls += 1
            return Response()

    async def no_sleep(_delay):
        return None

    monkeypatch.setattr("app.login_service.asyncio.sleep", no_sleep)
    page = Page()
    with pytest.raises(RuntimeError, match="gateway remained unavailable"):
        await _navigate_with_gateway_retry(page, "https://creator.example.com/")
    assert page.calls == 3


def test_desktop_toutiao_collect_saves_login_without_manager_identity():
    class Link:
        async def is_visible(self):
            return True

        async def get_attribute(self, name):
            assert name == "href"
            return "https://www.toutiao.com/c/user/1234567890123456/"

    class Links:
        async def count(self):
            return 1

        def nth(self, index):
            assert index == 0
            return Link()

    class Page:
        url = "https://mp.toutiao.com/profile_v4/graphic/publish"

        def is_closed(self):
            return False

        def locator(self, selector):
            assert selector == ".information a[href*='/c/user/']"
            return Links()

    async def collect_bundle(_page, _home_url):
        return CookieBundle(
            domain="mp.toutiao.com",
            primaryOrigin="https://mp.toutiao.com",
            cookies=[Cookie(name="auth", value="authenticated", domain=".toutiao.com")],
        )

    async def scenario():
        page = Page()
        service = LoginService(
            bundle_collector=collect_bundle, collect_account_name=False,
            collect_platform_subject=True,
        )
        session = LoginSession(
            session_id="toutiao-subject",
            req=LoginOpenParams(
                platform_code="toutiao", login_url="https://mp.toutiao.com/",
                home_url="https://mp.toutiao.com/profile_v4/",
                allowed_origins=["https://mp.toutiao.com"],
                auth_cookie_names=["auth"],
            ),
            account_id=-1, page=page,
        )
        service.sessions[session.session_id] = session

        editor = await service.collect(session.session_id)
        assert editor.complete
        assert editor.missing == []
        assert editor.platform_subject == ""
        assert session.status == LoginStatus.SUCCESS

        page.url = "https://mp.toutiao.com/profile_v4/manage/content/all"
        manager = await service.collect(session.session_id)
        assert manager.complete
        assert manager.missing == []
        assert manager.platform_subject == "1234567890123456"
        assert session.status == LoginStatus.SUCCESS

    asyncio.run(scenario())


def test_desktop_toutiao_home_can_save_with_required_login_cookie():
    class Page:
        url = "https://mp.toutiao.com/"

        def is_closed(self):
            return False

        def locator(self, _selector):
            raise AssertionError("home need not expose an author link")

    async def collect_bundle(_page, _home_url):
        return CookieBundle(
            domain="mp.toutiao.com", primaryOrigin="https://mp.toutiao.com",
            cookies=[Cookie(name="sessionid", value="authenticated", domain=".toutiao.com")],
        )

    async def scenario():
        service = LoginService(bundle_collector=collect_bundle,
                               collect_account_name=False, collect_platform_subject=True)
        session = LoginSession(
            session_id="toutiao-home", account_id=-1, page=Page(),
            req=LoginOpenParams(
                platform_code="toutiao", login_url="https://mp.toutiao.com/",
                home_url="https://mp.toutiao.com/",
                allowed_origins=["https://mp.toutiao.com"],
                auth_cookie_names=["sessionid"],
            ),
        )
        service.sessions[session.session_id] = session
        result = await service.collect(session.session_id)
        assert result.complete and result.platform_subject == ""

    asyncio.run(scenario())


def test_cloud_toutiao_collect_binds_editor_identity_without_nickname_navigation(monkeypatch):
    class Link:
        async def is_visible(self):
            return True

        async def get_attribute(self, name):
            assert name == "href"
            return "https://www.toutiao.com/c/user/1234567890123456/"

    class Links:
        async def count(self):
            return 1

        def nth(self, index):
            assert index == 0
            return Link()

    class Page:
        url = "https://mp.toutiao.com/profile_v4/graphic/publish"

        def is_closed(self):
            return False

        def locator(self, selector):
            assert selector == "a[href*='/c/user/']"
            return Links()

    async def collect_bundle(_page, _home_url):
        return CookieBundle(
            domain="mp.toutiao.com", primaryOrigin="https://mp.toutiao.com",
            cookies=[Cookie(name="auth", value="authenticated", domain=".toutiao.com")],
        )

    async def forbidden_nickname_probe(_session):
        raise AssertionError("nickname probe must not leave the verified editor")

    monkeypatch.setattr("app.login_service._extract_account_name", forbidden_nickname_probe)

    async def scenario():
        service = LoginService(bundle_collector=collect_bundle, collect_account_name=True)
        session = LoginSession(
            session_id="toutiao-cloud-subject",
            req=LoginOpenParams(
                platform_code="toutiao", login_url="https://mp.toutiao.com/",
                home_url="https://mp.toutiao.com/profile_v4/",
                collect_platform_subject=True,
            ),
            account_id=-1, page=Page(),
        )
        service.sessions[session.session_id] = session
        result = await service.collect(session.session_id)
        assert result.complete
        assert result.platform_subject == "1234567890123456"
        assert result.account_name == ""

    asyncio.run(scenario())


def test_desktop_toutiao_collect_never_reads_subject_before_auth_cookie():
    class Page:
        url = "https://mp.toutiao.com/profile_v4/manage/content/all"

        def is_closed(self):
            return False

        def locator(self, _selector):
            raise AssertionError("subject reader must wait for authenticated bundle")

    async def collect_bundle(_page, _home_url):
        return CookieBundle(
            domain="mp.toutiao.com", primaryOrigin="https://mp.toutiao.com",
            cookies=[Cookie(name="anonymous", value="bootstrap", domain=".toutiao.com")],
        )

    async def scenario():
        service = LoginService(bundle_collector=collect_bundle, collect_platform_subject=True)
        session = LoginSession(
            session_id="toutiao-incomplete",
            req=LoginOpenParams(
                platform_code="toutiao", login_url="https://mp.toutiao.com/",
                allowed_origins=["https://mp.toutiao.com"], auth_cookie_names=["auth"],
            ),
            account_id=-1, page=Page(),
        )
        service.sessions[session.session_id] = session
        result = await service.collect(session.session_id)
        assert not result.complete
        assert result.platform_subject == ""
        assert session.status == LoginStatus.WAITING

    asyncio.run(scenario())
