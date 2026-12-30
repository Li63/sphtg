import asyncio
from unittest.mock import AsyncMock

import pytest

from app.errors import PlatformDownError
from app.publishers.douyin import DouyinPublisher
from app.publishers.healthcheck import check_authenticated_shell
from app.publishers import jianshu as jianshu_mod, sohu as sohu_mod
from app.publishers.jianshu import JianshuPublisher
from app.publishers.qiehao import QiehaoPublisher
from app.publishers.smzdm import SmzdmPublisher
from app.publishers.sohu import SohuPublisher
from app.publishers.weixin_mp import WeixinMpPublisher
from app.schemas import Account


class _Response:
    def __init__(self, status=200):
        self.status = status


class _Context:
    def __init__(self, cookies):
        self._cookies = cookies

    async def cookies(self, _urls):
        return self._cookies


class _Page:
    def __init__(self, *, url, cookies=None, signal=None, status=200):
        self.url = url
        self.context = _Context(cookies or [])
        self.signal = signal or {
            "hasBody": True,
            "loginPrompt": False,
            "challenge": False,
            "creatorShell": True,
        }
        self.status = status
        self.visited = []

    async def goto(self, url, **_kwargs):
        self.visited.append(url)
        return _Response(self.status)

    async def wait_for_load_state(self, _state, **_kwargs):
        return None

    async def evaluate(self, _script, _args):
        return self.signal


async def _no_sleep(_delay):
    return None


@pytest.mark.asyncio
async def test_sohu_health_requires_private_management_route(monkeypatch):
    publisher = SohuPublisher()
    publisher._has_text = AsyncMock(return_value=False)
    monkeypatch.setattr(sohu_mod, "_wait_load", AsyncMock())
    shell_check = AsyncMock(return_value=True)
    monkeypatch.setattr(sohu_mod, "check_authenticated_shell", shell_check)
    page = _Page(url="https://mp.sohu.com/?redirect=management")

    with pytest.raises(PlatformDownError, match="固定后台管理页"):
        await publisher.check_health(page, Account(id=286, platform_code="sohu"))
    shell_check.assert_not_awaited()

    page.url = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
    assert await publisher.check_health(page, Account(id=286, platform_code="sohu"))
    assert "[class*='account-info']" not in shell_check.await_args.kwargs["shell_selectors"]

    async def bounced_during_check(_page, **_kwargs):
        page.url = "https://mp.sohu.com/"
        return True

    monkeypatch.setattr(sohu_mod, "check_authenticated_shell", bounced_during_check)
    with pytest.raises(PlatformDownError, match="验活期间离开固定后台管理页"):
        await publisher.check_health(page, Account(id=286, platform_code="sohu"))


@pytest.mark.asyncio
async def test_jianshu_health_requires_writer_route(monkeypatch):
    publisher = JianshuPublisher()
    publisher._ban_hit = AsyncMock(return_value="")
    shell_check = AsyncMock(return_value=True)
    monkeypatch.setattr(jianshu_mod, "check_authenticated_shell", shell_check)
    page = _Page(url="https://www.jianshu.com/")

    with pytest.raises(PlatformDownError, match="固定创作编辑器"):
        await publisher.check_health(page, Account(id=302, platform_code="jianshu"))
    shell_check.assert_not_awaited()

    page.url = "https://www.jianshu.com/sign_in?next=writer"
    assert not await publisher.check_health(page, Account(id=302, platform_code="jianshu"))
    shell_check.assert_not_awaited()

    page.url = "https://www.jianshu.com/writer#/notebooks/1"
    assert await publisher.check_health(page, Account(id=302, platform_code="jianshu"))


@pytest.mark.parametrize(
    ("publisher", "cookie_name", "home_url"),
    [
        (WeixinMpPublisher(), "slave_sid", "https://mp.weixin.qq.com/"),
        (SmzdmPublisher(), "sess", "https://post.smzdm.com/tougao/"),
        (QiehaoPublisher(), "omtoken", "https://om.qq.com/main/home"),
        (DouyinPublisher("imagetext"), "sessionid", "https://creator.douyin.com/creator-micro/home"),
        (DouyinPublisher("article"), "sid_tt", "https://creator.douyin.com/creator-micro/home"),
    ],
)
def test_previously_missing_publishers_accept_authenticated_shell(
    monkeypatch, publisher, cookie_name, home_url
):
    monkeypatch.setattr("app.publishers.healthcheck.asyncio.sleep", _no_sleep)
    page = _Page(
        url=home_url,
        cookies=[{"name": cookie_name, "value": "credential"}],
    )

    assert asyncio.run(
        publisher.check_health(page, Account(id=1, platform_code=publisher.code))
    )
    assert page.visited == [home_url]


def test_authenticated_shell_check_rejects_redirect_and_missing_cookie(monkeypatch):
    monkeypatch.setattr("app.publishers.healthcheck.asyncio.sleep", _no_sleep)
    common = {
        "url": "https://example.com/home",
        "platform_name": "示例平台",
        "auth_cookie_names": {"auth"},
        "login_url_markers": ("/login",),
        "login_texts": ("扫码登录",),
        "shell_selectors": (".console",),
        "shell_texts": ("内容管理",),
    }

    redirected = _Page(
        url="https://example.com/login",
        cookies=[{"name": "auth", "value": "credential"}],
    )
    assert not asyncio.run(check_authenticated_shell(redirected, **common))

    missing = _Page(url="https://example.com/home", cookies=[])
    assert not asyncio.run(check_authenticated_shell(missing, **common))


def test_authenticated_shell_check_preserves_credentials_on_challenge(monkeypatch):
    monkeypatch.setattr("app.publishers.healthcheck.asyncio.sleep", _no_sleep)
    page = _Page(
        url="https://example.com/home",
        cookies=[{"name": "auth", "value": "credential"}],
        signal={
            "hasBody": True,
            "loginPrompt": False,
            "challenge": True,
            "creatorShell": False,
        },
    )

    with pytest.raises(PlatformDownError):
        asyncio.run(
            check_authenticated_shell(
                page,
                url="https://example.com/home",
                platform_name="示例平台",
                auth_cookie_names={"auth"},
                login_url_markers=("/login",),
                login_texts=("扫码登录",),
                shell_selectors=(".console",),
                shell_texts=("内容管理",),
                challenge_texts=("安全验证",),
            )
        )


def test_authenticated_shell_waits_for_slow_spa(monkeypatch):
    async def main():
        page = _Page(
            url="https://example.com/home",
            cookies=[{"name": "auth", "value": "credential"}],
            signal={
                "hasBody": True,
                "loginPrompt": False,
                "challenge": False,
                "creatorShell": False,
            },
        )
        evaluations = 0

        async def evaluate(_script, _args):
            nonlocal evaluations
            evaluations += 1
            if evaluations >= 3:
                page.signal["creatorShell"] = True
            return page.signal

        page.evaluate = evaluate
        assert await check_authenticated_shell(
            page,
            url="https://example.com/home",
            platform_name="示例平台",
            auth_cookie_names={"auth"},
            login_url_markers=("/login",),
            login_texts=("扫码登录",),
            shell_selectors=(".console",),
            shell_texts=("内容管理",),
            max_wait_seconds=3,
            poll_seconds=1,
        )
        assert evaluations == 3

    monkeypatch.setattr("app.publishers.healthcheck.asyncio.sleep", _no_sleep)
    asyncio.run(main())


def test_authenticated_shell_timeout_is_not_expired(monkeypatch):
    monkeypatch.setattr("app.publishers.healthcheck.asyncio.sleep", _no_sleep)
    page = _Page(
        url="https://example.com/home",
        cookies=[{"name": "auth", "value": "credential"}],
        signal={
            "hasBody": True,
            "loginPrompt": False,
            "challenge": False,
            "creatorShell": False,
        },
    )

    with pytest.raises(PlatformDownError, match="后台页面未完成加载"):
        asyncio.run(
            check_authenticated_shell(
                page,
                url="https://example.com/home",
                platform_name="示例平台",
                auth_cookie_names={"auth"},
                login_url_markers=("/login",),
                login_texts=("扫码登录",),
                shell_selectors=(".console",),
                shell_texts=("内容管理",),
                max_wait_seconds=2,
                poll_seconds=1,
            )
        )
