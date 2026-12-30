import asyncio

import pytest

from app.errors import PlatformDownError
from app.publishers.xiaohongshu import XiaohongshuPublisher, _HEALTH_URL
from app.schemas import Account


class _Response:
    def __init__(self, status=200):
        self.status = status


class _Body:
    async def inner_text(self, timeout=0):
        return ""


class _Locator:
    async def inner_text(self, timeout=0):
        return ""


class _Context:
    def __init__(self, cookies):
        self._cookies = cookies

    async def cookies(self, _urls):
        return self._cookies


class _Page:
    def __init__(self, *, url=_HEALTH_URL, status=200, cookies=None, signal=None, gateway=False):
        self.url = url
        self.status = status
        self.context = _Context(cookies or [])
        self.signal = signal or {"loginPrompt": False, "creatorShell": True, "hasBody": True}
        self.gateway = gateway

    async def goto(self, _url, **_kwargs):
        return _Response(self.status)

    async def wait_for_load_state(self, _state, **_kwargs):
        return None

    async def evaluate(self, _script):
        return self.signal

    def locator(self, _selector):
        return _Locator()


def _account():
    return Account(id=1, platform_code="xiaohongshu")


async def _no_sleep(_delay):
    return None


async def _not_gateway(_page):
    return False


async def _gateway(_page):
    return True


def test_xiaohongshu_health_accepts_authenticated_creator_shell(monkeypatch):
    page = _Page(
        cookies=[{"name": "galaxy_creator_session_id", "value": "session"}],
    )
    publisher = XiaohongshuPublisher()
    monkeypatch.setattr(publisher, "_is_gateway_error", _not_gateway)
    monkeypatch.setattr("app.publishers.xiaohongshu.asyncio.sleep", _no_sleep)

    assert asyncio.run(publisher.check_health(page, _account()))


@pytest.mark.parametrize(
    "page",
    [
        _Page(url="https://creator.xiaohongshu.com/login", cookies=[{"name": "galaxy_creator_session_id", "value": "session"}]),
        _Page(cookies=[]),
        _Page(
            cookies=[{"name": "access-token-creator.xiaohongshu.com", "value": "token"}],
            signal={"loginPrompt": True, "creatorShell": False, "hasBody": True},
        ),
    ],
)
def test_xiaohongshu_health_rejects_login_shell_or_missing_cookie(monkeypatch, page):
    publisher = XiaohongshuPublisher()
    monkeypatch.setattr(publisher, "_is_gateway_error", _not_gateway)
    monkeypatch.setattr("app.publishers.xiaohongshu.asyncio.sleep", _no_sleep)

    assert not asyncio.run(publisher.check_health(page, _account()))


def test_xiaohongshu_health_reports_gateway_failure(monkeypatch):
    page = _Page(status=502)
    publisher = XiaohongshuPublisher()
    monkeypatch.setattr(publisher, "_is_gateway_error", _gateway)
    monkeypatch.setattr("app.publishers.xiaohongshu.asyncio.sleep", _no_sleep)

    with pytest.raises(PlatformDownError):
        asyncio.run(publisher.check_health(page, _account()))


def test_xiaohongshu_final_note_business_code_without_id_is_accepted():
    from app.publishers.xiaohongshu import _note_response_state

    assert _note_response_state('{"code":0,"data":{}}') == "success"
    assert _note_response_state('{"code":1001,"data":{}}') == "rejected"
    assert _note_response_state('{}') == "unknown"
