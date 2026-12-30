from __future__ import annotations

import importlib
import ipaddress
import socket
from typing import Any

import pytest


@pytest.fixture
def legacy_portal_body_renderer(monkeypatch: pytest.MonkeyPatch, request) -> None:
    """Keep existing publisher unit fakes focused on their editor contracts.

    Portal rendering itself is exercised with a real isolated browser in the
    dedicated tests. These older tests use Page stubs with no Browser context.
    """
    platform = request.module.__name__.removeprefix("test_").split("_", 1)[0]
    module_name = {
        "baijiahao": "baijiahao",
        "csdn": "csdn",
        "douyin": "douyin",
        "qiehao": "qiehao",
        "smzdm": "smzdm",
        "weixin": "weixin_mp",
        "eastmoney": "eastmoney",
        "yidian": "yidian",
        "topnews": "topnews",
        "taojianghu": "taojianghu",
        "netease": "netease",
        "body": "smzdm",
        "social": "douyin",
    }[platform]
    publisher = importlib.import_module(f"app.publishers.{module_name}")
    from app.publishers import mdrender

    legacy_renderer = getattr(publisher, "_render_markdown_to_html", None)
    if module_name == "netease":
        legacy_renderer = publisher.render_markdown_to_html
    if legacy_renderer is None:
        legacy_renderer = mdrender.render_markdown_to_html

    async def render(_page, source: str) -> str:
        return legacy_renderer(source) or "<p></p>"

    monkeypatch.setattr(publisher, "render_publish_body_html", render)


_LOOPBACK_NAMES = {"", "localhost", "localhost.localdomain"}
_CHROME_NETWORK_GUARD_ARGS = (
    "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE localhost, EXCLUDE 127.0.0.1, EXCLUDE [::1]",
    "--proxy-server=http://127.0.0.1:9",
    "--proxy-bypass-list=localhost;127.0.0.1;[::1]",
)


def _is_loopback_host(value: Any) -> bool:
    if value is None:
        return True
    if isinstance(value, bytes):
        value = value.decode("ascii", errors="ignore")
    host = str(value).strip().lower().rstrip(".")
    if host in _LOOPBACK_NAMES:
        return True
    if "%" in host:
        host = host.split("%", 1)[0]
    try:
        address = ipaddress.ip_address(host)
    except ValueError:
        return False
    return address.is_loopback or address.is_unspecified


def _assert_loopback_address(address: Any) -> None:
    # AF_UNIX paths and socketpair internals are local by construction.
    if not isinstance(address, tuple) or not address:
        return
    if not _is_loopback_host(address[0]):
        raise RuntimeError(
            f"pytest network safety guard blocked non-loopback destination: {address[0]!r}"
        )


def _guard_browser_launch_kwargs(kwargs: dict[str, Any]) -> dict[str, Any]:
    guarded = dict(kwargs)
    args = list(guarded.get("args") or ())
    for item in _CHROME_NETWORK_GUARD_ARGS:
        if item not in args:
            args.append(item)
    guarded["args"] = args
    return guarded


@pytest.fixture(autouse=True)
def block_external_network(monkeypatch: pytest.MonkeyPatch) -> None:
    """Keep every automated test on loopback, including opt-in real Chrome.

    Python clients are stopped at DNS/socket boundaries. When a real
    Playwright/Patchright browser is installed, its launch is also forced
    through a closed loopback proxy while explicit localhost pages bypass it.
    This fixture is deliberately autouse: a new test cannot accidentally turn
    a production editor URL into a live publish merely by forgetting a marker.
    """

    original_getaddrinfo = socket.getaddrinfo
    original_connect = socket.socket.connect
    original_connect_ex = socket.socket.connect_ex
    original_create_connection = socket.create_connection

    def guarded_getaddrinfo(host: Any, *args: Any, **kwargs: Any):
        if not _is_loopback_host(host):
            raise RuntimeError(
                f"pytest network safety guard blocked DNS lookup: {host!r}"
            )
        return original_getaddrinfo(host, *args, **kwargs)

    def guarded_connect(sock: socket.socket, address: Any):
        _assert_loopback_address(address)
        return original_connect(sock, address)

    def guarded_connect_ex(sock: socket.socket, address: Any):
        _assert_loopback_address(address)
        return original_connect_ex(sock, address)

    def guarded_create_connection(address: Any, *args: Any, **kwargs: Any):
        _assert_loopback_address(address)
        return original_create_connection(address, *args, **kwargs)

    monkeypatch.setattr(socket, "getaddrinfo", guarded_getaddrinfo)
    monkeypatch.setattr(socket.socket, "connect", guarded_connect)
    monkeypatch.setattr(socket.socket, "connect_ex", guarded_connect_ex)
    monkeypatch.setattr(socket, "create_connection", guarded_create_connection)

    # Browser libraries are optional in the unit-test environment. Patch every
    # installed async implementation without importing one as a hard dependency.
    for module_name in ("patchright.async_api", "playwright.async_api"):
        try:
            module = __import__(module_name, fromlist=["BrowserType"])
        except ImportError:
            continue
        browser_type = module.BrowserType
        original_launch = browser_type.launch

        async def guarded_launch(
            instance: Any,
            *args: Any,
            __original: Any = original_launch,
            **kwargs: Any,
        ):
            return await __original(
                instance, *args, **_guard_browser_launch_kwargs(kwargs)
            )

        monkeypatch.setattr(browser_type, "launch", guarded_launch)
