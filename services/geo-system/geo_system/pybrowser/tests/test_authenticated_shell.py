from __future__ import annotations

import asyncio

import pytest

from app.errors import PlatformDownError
from app.publishers.healthcheck import check_authenticated_shell


class _Response:
    def __init__(self, status=200):
        self.status = status


class _Context:
    def __init__(self, cookies: list[dict] | Exception):
        self._cookies = cookies

    async def cookies(self, _urls):
        if isinstance(self._cookies, Exception):
            raise self._cookies
        return self._cookies


class _Page:
    def __init__(self, *, url="https://creator.example/home", cookies=None, signal=None, status=200, navigation_error=None):
        self.url = url
        self.context = _Context(cookies if cookies is not None else [])
        self.status = status
        self.navigation_error = navigation_error
        self.signal = signal if signal is not None else {
            "hasBody": True, "loginPrompt": False, "challenge": False, "creatorShell": True,
        }

    async def goto(self, _url, **_kwargs):
        if self.navigation_error is not None:
            raise self.navigation_error
        return _Response(self.status)

    async def wait_for_load_state(self, _state, **_kwargs):
        return None

    async def evaluate(self, _script, _args):
        if isinstance(self.signal, list):
            return self.signal.pop(0)
        return self.signal


def _check(page: _Page, *, auth_cookies=("sessionid",)):
    return asyncio.run(check_authenticated_shell(
        page,
        url="https://creator.example/home",
        platform_name="测试平台",
        auth_cookie_names=auth_cookies,
        login_url_markers=("/login",),
        login_texts=("扫码登录",),
        shell_selectors=(".private-account",),
        shell_texts=(),
        challenge_texts=("安全验证",),
        settle_seconds=0,
        max_wait_seconds=0,
    ))


def test_authenticated_shell_requires_cookie_and_private_page():
    assert _check(_Page(cookies=[{"name": "sessionid", "value": "valid"}]))
    assert not _check(_Page(cookies=[]))
    assert not _check(_Page(url="https://creator.example/login", cookies=[{"name": "sessionid", "value": "old"}]))


def test_public_shell_with_old_cookie_is_inconclusive():
    page = _Page(
        cookies=[{"name": "sessionid", "value": "old"}],
        signal={"hasBody": True, "loginPrompt": False, "challenge": False, "creatorShell": False},
    )
    with pytest.raises(PlatformDownError):
        _check(page)


def test_challenge_and_unreadable_cookie_inventory_are_inconclusive():
    challenge = _Page(cookies=[{"name": "sessionid", "value": "old"}], signal={
        "hasBody": True, "loginPrompt": False, "challenge": True, "creatorShell": False,
    })
    with pytest.raises(PlatformDownError):
        _check(challenge)
    with pytest.raises(PlatformDownError):
        _check(_Page(cookies=RuntimeError("browser unavailable")))


def test_platform_without_stable_cookie_requires_private_page():
    assert _check(_Page(), auth_cookies=())
    with pytest.raises(PlatformDownError):
        _check(_Page(signal={
            "hasBody": True, "loginPrompt": False, "challenge": False, "creatorShell": False,
        }), auth_cookies=())


def test_gateway_error_navigation_timeout_and_cross_origin_are_inconclusive():
    for page in (
        _Page(status=502, cookies=[{"name": "sessionid", "value": "old"}]),
        _Page(navigation_error=TimeoutError("navigation timed out")),
        _Page(url="https://public.example/home", cookies=[{"name": "sessionid", "value": "old"}]),
    ):
        with pytest.raises(PlatformDownError):
            _check(page)


def test_stable_shell_polls_reject_reload_loop_and_accept_settled_document():
    def signal(document_start: int) -> dict:
        return {
            "hasBody": True, "loginPrompt": False, "challenge": False,
            "creatorShell": True, "documentStart": document_start,
        }

    async def check(page: _Page) -> bool:
        return await check_authenticated_shell(
            page,
            url="https://creator.example/home",
            platform_name="测试平台",
            auth_cookie_names=("sessionid",),
            login_url_markers=("/login",),
            login_texts=("扫码登录",),
            shell_selectors=(".private-account",),
            shell_texts=(),
            settle_seconds=0,
            max_wait_seconds=0.5,
            poll_seconds=0.1,
            stable_shell_polls=3,
        )

    cookies = [{"name": "sessionid", "value": "valid"}]
    settled = _Page(cookies=cookies, signal=[signal(100), signal(200), signal(200), signal(200)])
    assert asyncio.run(check(settled))
    reloading = _Page(cookies=cookies, signal=[signal(100), signal(200), signal(300), signal(400), signal(500)])
    with pytest.raises(PlatformDownError, match="后台页面未完成加载"):
        asyncio.run(check(reloading))
