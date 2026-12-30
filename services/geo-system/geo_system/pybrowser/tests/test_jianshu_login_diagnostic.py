import asyncio
import logging

from app.logging import _JsonFormatter, safe_publish_fields
from app.login_service import LoginOpenParams, LoginService, LoginSession
from app.schemas import Cookie, CookieBundle


class _Context:
    def __init__(self, cookies):
        self.cookie_rows = cookies

    async def cookies(self):
        return self.cookie_rows


class _Page:
    def __init__(self, url, cookies):
        self.url = url
        self.context = _Context(cookies)

    def is_closed(self):
        return False


def _session(page):
    return LoginSession(
        session_id="jianshu-test",
        req=LoginOpenParams(
            kind="selfmedia",
            platform_code="jianshu",
            login_url="https://www.jianshu.com/sign_in",
            home_url="https://www.jianshu.com/writer",
            allowed_origins=["https://www.jianshu.com"],
            auth_cookie_names=["remember_user_token"],
        ),
        account_id=-1,
        page=page,
    )


def test_jianshu_status_uses_fixed_page_and_auth_classes_without_leaking_input(caplog):
    async def scenario():
        service = LoginService(stable_login_detection=True)
        page = _Page(
            "https://www.jianshu.com/writer?secret=query-private",
            [{"name": "visitor", "value": "cookie-private"}],
        )
        session = _session(page)
        service.sessions[session.session_id] = session

        status = await service.status(session.session_id)
        assert not status.logged_in
        assert status.note == "简书登录诊断 J01：页面=创作后台；登录凭据=未识别"

        confirmed = await service.confirm(session.session_id)
        assert confirmed.logged_in  # Existing manual-confirm behavior is unchanged.
        assert confirmed.note == status.note

        page.url = "https://www.jianshu.com/sign_in?private=route-token"
        page.context.cookie_rows = [{"name": "remember_user_token", "value": "cookie-private"}]
        next_status = await service.status(session.session_id)
        assert next_status.note == "简书登录诊断 J01：页面=登录页；登录凭据=已识别"

    with caplog.at_level(logging.INFO, logger="login"):
        asyncio.run(scenario())
    for record in caplog.records:
        if record.name != "login":
            continue
        fields = safe_publish_fields(record.fields)
        assert fields["jianshu_login_page"] in {"writer", "sign_in"}
        assert fields["jianshu_auth_state"] in {"absent", "present"}
        serialized = _JsonFormatter(redact=True).format(record)
        for secret in ("query-private", "route-token", "cookie-private", "remember_user_token"):
            assert secret not in serialized


def test_jianshu_collect_failure_logs_fixed_diagnostic_and_preserves_gate(caplog):
    async def collect_bundle(_page, _home_url):
        return CookieBundle(
            domain="https://www.jianshu.com/writer",
            primaryOrigin="https://www.jianshu.com",
            cookies=[Cookie(name="visitor", value="cookie-private", domain=".jianshu.com")],
        )

    async def scenario():
        service = LoginService(bundle_collector=collect_bundle, collect_account_name=False)
        page = _Page("https://www.jianshu.com/writer?secret=query-private", [])
        session = _session(page)
        service.sessions[session.session_id] = session
        result = await service.collect(session.session_id)
        assert not result.complete
        assert result.missing == ["remember_user_token"]
        assert session.note == "简书登录诊断 J01：页面=创作后台；登录凭据=未识别"

    with caplog.at_level(logging.INFO, logger="login"):
        asyncio.run(scenario())
    records = [record for record in caplog.records if record.name == "login"]
    assert len(records) == 1
    fields = safe_publish_fields(records[0].fields)
    assert fields == {
        "platform": "jianshu",
        "strategy": "login_collect",
        "jianshu_login_page": "writer",
        "jianshu_auth_state": "absent",
    }
    serialized = _JsonFormatter(redact=True).format(records[0])
    assert "query-private" not in serialized
    assert "cookie-private" not in serialized


def test_jianshu_diagnostic_rejects_untrusted_log_values():
    assert safe_publish_fields({
        "jianshu_login_page": "writer?secret=1",
        "jianshu_auth_state": "cookie-private",
        "url": "https://www.jianshu.com/writer?secret=1",
    }) == {}
