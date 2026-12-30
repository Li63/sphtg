import asyncio
import io
import json
import logging
from types import SimpleNamespace
from urllib.parse import urlsplit
from urllib.request import urlopen

import pytest

from app.desktop_stdio import (
    DesktopRPC,
    _SELFCHECK_COOKIE,
    _SELFCHECK_LOCAL_KEY,
    _SELFCHECK_SESSION_KEY,
    _SELFCHECK_VALUE,
    _jsonable,
    _selfcheck_chrome,
    _selfcheck_runtime,
    _validate_local_proxy_url,
    desktop_chrome_override,
    desktop_config,
    serve,
)
from app.logging import setup_logging
from app.pool.slot import _proxy_to_playwright
from app.schemas import Account, Article, Cookie, CookieBundle, OriginStorage


class _Pool:
    available = True

    async def start(self):
        return None

    async def stop(self):
        self.available = False


def test_desktop_config_uses_native_responsive_window():
    config = desktop_config()

    assert config.headless is False
    assert config.desktop_native_window is True


def test_metric_login_rule_keeps_read_only_composer_selector():
    async def scenario():
        rpc = DesktopRPC(_Pool())
        response = await rpc.handle({
            "id": 1, "method": "open", "params": {
                "sessionId": "metric-safe-rule", "kind": "metric",
                "platformCode": "demo", "loginUrl": "https://example.com/login",
                "allowedOrigins": ["https://example.com"],
                "rule": {
                    "logged_in_check_js": "() => true",
                    "login_composer_selectors": ["textarea"],
                    "input_selectors": ["input.evil"],
                    "send_selectors": ["button.send"],
                },
            },
        })
        assert "result" in response
        rule = rpc.service.sessions["metric-safe-rule"].rule
        assert rule.input_selectors == ["textarea"]
        assert rule.send_selectors == []
        await rpc.service.close("metric-safe-rule")

    asyncio.run(scenario())


def test_publish_start_forwards_dry_run_and_task_challenge_unchanged():
    class PublishAgents:
        def __init__(self):
            self.params = None

        async def start(self, params):
            self.params = params
            return {"sessionId": params["sessionId"], "status": "running"}

    async def scenario():
        rpc = DesktopRPC(_Pool())
        publish_agents = PublishAgents()
        rpc.publish_agents = publish_agents
        response = await rpc.handle(
            {
                "id": 77,
                "method": "publishStart",
                "params": {
                    "sessionId": "dry-77",
                    "platformCode": "toutiao",
                    "dryRun": True,
                    "taskChallenge": "challenge-77",
                },
            }
        )
        assert response["result"]["status"] == "running"
        assert publish_agents.params["dryRun"] is True
        assert publish_agents.params["taskChallenge"] == "challenge-77"

    asyncio.run(scenario())


def test_publish_start_validation_error_is_specific_and_does_not_echo_input():
    class PublishAgents:
        async def start(self, _params):
            raise ValueError("cookie=must-not-leak")

    async def scenario():
        rpc = DesktopRPC(_Pool())
        rpc.publish_agents = PublishAgents()
        response = await rpc.handle(
            {
                "id": 78,
                "method": "publishStart",
                "params": {"sessionId": "legacy-78", "platformCode": "sohu"},
            }
        )
        assert response["error"]["code"] == -32602
        assert response["error"]["data"]["code"] == "invalid_params"
        assert "更新客户端" in response["error"]["message"]
        assert "must-not-leak" not in json.dumps(response, ensure_ascii=False)

    asyncio.run(scenario())


def test_eastmoney_image_rejection_returns_fixed_safe_reason_before_browser_start():
    async def scenario():
        rpc = DesktopRPC(_Pool())
        account = Account(
            id=298,
            platform_code="eastmoney",
            account_name="科技指南",
            cookies=CookieBundle(
                domain="eastmoney.com",
                cookies=[Cookie(name="session", value="must-not-leak", domain=".eastmoney.com")],
            ),
        )
        article = Article(
            id=9001,
            title="测试文章",
            content="正文 ![图](https://private.example/secret-image.png)",
        )
        response = await rpc.handle({
            "id": 79,
            "method": "publishStart",
            "params": {
                "sessionId": "eastmoney-image-79",
                "platformCode": "eastmoney",
                "dryRun": True,
                "account": account.model_dump(mode="json"),
                "article": article.model_dump(mode="json"),
            },
        })
        assert response["error"]["code"] == -32602
        assert response["error"]["data"]["code"] == "desktop_eastmoney_images_unverifiable"
        assert response["error"]["message"] == (
            "东方财富正文图片暂不支持逐张核验，已在浏览器填写前停止"
        )
        encoded = json.dumps(response, ensure_ascii=False)
        assert "must-not-leak" not in encoded
        assert "private.example" not in encoded
        assert rpc.publish_agents.session is None

    asyncio.run(scenario())


def test_desktop_chrome_override_never_discovers_bundled_browser(tmp_path):
    bundled = tmp_path / "chromium" / "chrome.exe"
    bundled.parent.mkdir()
    bundled.write_bytes(b"not-a-real-browser")

    assert desktop_chrome_override("") == ""
    assert desktop_chrome_override("  C:/Program Files/Google/Chrome/Application/chrome.exe  ") == (
        "C:/Program Files/Google/Chrome/Application/chrome.exe"
    )


def test_runtime_selfcheck_initializes_driver_without_launching_chrome(monkeypatch):
    class Chromium:
        async def launch(self, **_kwargs):
            raise AssertionError("runtime-only selfcheck must not launch Chrome")

    class Playwright:
        chromium = Chromium()

        def __init__(self):
            self.stopped = False

        async def stop(self):
            self.stopped = True

    playwright = Playwright()

    class Manager:
        async def start(self):
            return playwright

    monkeypatch.setattr(
        "app.drivers.load_async_playwright",
        lambda _driver, _log: (lambda: Manager(), "patchright"),
    )

    result = asyncio.run(_selfcheck_runtime())

    assert result == "driver=patchright runtime=ok browser=chrome publishers=20"
    assert playwright.stopped


def test_chrome_selfcheck_replays_loopback_and_collects_real_bundle(monkeypatch):
    class CDP:
        detached = False

        async def send(self, method):
            assert method == "Network.getAllCookies"
            return {"cookies": []}

        async def detach(self):
            self.detached = True

    class Page:
        def __init__(self, context):
            self.context = context
            self.frames = [self]
            self.closed = False
            self.visited_url = ""
            self.origin = ""
            self.html = ""

        async def goto(self, url, **kwargs):
            assert kwargs == {"wait_until": "load", "timeout": 15_000}
            parsed = urlsplit(url)
            assert parsed.scheme == "http"
            assert parsed.hostname == "127.0.0.1"
            self.visited_url = url
            self.origin = f"{parsed.scheme}://{parsed.netloc}"
            with urlopen(url, timeout=2) as response:  # noqa: S310 loopback asserted above
                self.html = response.read().decode("utf-8")
            assert _SELFCHECK_COOKIE in self.html
            assert _SELFCHECK_LOCAL_KEY in self.html
            assert _SELFCHECK_SESSION_KEY in self.html

        async def evaluate(self, script):
            if "localStorage.getItem" in script:
                return _SELFCHECK_VALUE
            if script == "() => location.origin":
                return self.origin
            if "sessionStorage" in script and "location.origin" in script:
                return {
                    "origin": self.origin,
                    "localStorage": {_SELFCHECK_LOCAL_KEY: _SELFCHECK_VALUE},
                    "sessionStorage": {_SELFCHECK_SESSION_KEY: _SELFCHECK_VALUE},
                }
            raise AssertionError(f"unexpected evaluate: {script}")

        async def close(self):
            self.closed = True

    class Context:
        def __init__(self):
            self.page = None
            self.pages = []
            self.route_handler = None
            self.closed = False
            self.cdp = CDP()

        async def route(self, pattern, handler):
            assert pattern == "**/*"
            self.route_handler = handler

        async def new_page(self):
            self.page = Page(self)
            self.pages = [self.page]
            return self.page

        async def cookies(self):
            return [
                {
                    "name": _SELFCHECK_COOKIE,
                    "value": _SELFCHECK_VALUE,
                    "domain": "127.0.0.1",
                    "path": "/",
                    "sameSite": "Lax",
                }
            ]

        async def new_cdp_session(self, _page):
            return self.cdp

        async def storage_state(self):
            return {
                "origins": [
                    {
                        "origin": self.page.origin,
                        "localStorage": [
                            {
                                "name": _SELFCHECK_LOCAL_KEY,
                                "value": _SELFCHECK_VALUE,
                            }
                        ],
                    }
                ]
            }

        async def close(self):
            self.closed = True

    class Browser:
        version = "131.0.1"

        def __init__(self):
            self.context = Context()
            self.closed = False

        async def new_context(self):
            return self.context

        async def close(self):
            self.closed = True

    class Chromium:
        def __init__(self, browser):
            self.browser = browser
            self.launch_kwargs = None

        async def launch(self, **kwargs):
            self.launch_kwargs = kwargs
            return self.browser

    browser = Browser()
    chromium = Chromium(browser)

    class Playwright:
        def __init__(self):
            self.chromium = chromium
            self.stopped = False

        async def stop(self):
            self.stopped = True

    playwright = Playwright()

    class Manager:
        async def start(self):
            return playwright

    monkeypatch.setattr(
        "app.drivers.load_async_playwright",
        lambda _driver, _log: (lambda: Manager(), "patchright"),
    )

    class Request:
        def __init__(self, url):
            self.url = url

    class Route:
        def __init__(self, url):
            self.request = Request(url)
            self.continued = False
            self.aborted = False

        async def continue_(self):
            self.continued = True

        async def abort(self):
            self.aborted = True

    async def scenario():
        result = await _selfcheck_chrome()
        page = browser.context.page
        local = Route(page.visited_url)
        different_loopback_port = Route("http://127.0.0.1:9/forbidden")
        external = Route("https://example.com/forbidden")
        await browser.context.route_handler(local)
        await browser.context.route_handler(different_loopback_port)
        await browser.context.route_handler(external)
        return result, page, local, different_loopback_port, external

    result, page, local, different_loopback_port, external = asyncio.run(scenario())

    assert result == (
        "driver=patchright chrome=131.0.1 "
        "bundle=cookie,localStorage,sessionStorage"
    )
    assert local.continued and not local.aborted
    assert different_loopback_port.aborted and not different_loopback_port.continued
    assert external.aborted and not external.continued
    assert page.closed
    assert browser.context.closed
    assert browser.closed
    assert playwright.stopped
    assert browser.context.cdp.detached
    launch_args = chromium.launch_kwargs["args"]
    assert "--disable-background-networking" in launch_args
    assert "--disable-quic" in launch_args
    assert "--force-webrtc-ip-handling-policy=disable_non_proxied_udp" in launch_args
    assert "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1" in launch_args
    deny_proxy_arg = next(
        value for value in launch_args if value.startswith("--proxy-server=")
    )
    deny_proxy_url = deny_proxy_arg.removeprefix("--proxy-server=")
    replay_address = page.origin.removeprefix("http://")
    assert f"--proxy-bypass-list=<-loopback>;{replay_address}" in launch_args
    with pytest.raises(OSError):
        urlopen(page.visited_url, timeout=0.2)  # noqa: S310 loopback cleanup check
    with pytest.raises(OSError):
        urlopen(deny_proxy_url, timeout=0.2)  # noqa: S310 loopback cleanup check


def test_desktop_rpc_accepts_only_authenticated_loopback_proxy():
    async def scenario():
        rpc = DesktopRPC(_Pool())
        rejected = await rpc.handle(
            {
                "id": 1,
                "method": "open",
                "params": {
                    "platformCode": "demo",
                    "loginUrl": "https://example.com/login",
                    "proxyUrl": "http://proxy.example:8080",
                },
            }
        )
        assert rejected["error"]["code"] == -32602
        assert rejected["error"]["data"]["code"] == "invalid_params"

        # The native host owns this random-auth loopback endpoint. Provider proxy
        # credentials and external addresses remain outside the sidecar process.
        loopback_proxy = "http://local-user:local-password@127.0.0.1:43123"

        forbidden = await rpc.handle({"id": 2, "method": "publish", "params": {}})
        assert forbidden["error"]["code"] == -32601

        wrong_schema = await rpc.handle(
            {
                "id": 4,
                "method": "login.open",
                "params": {
                    "platformCode": "demo",
                    "loginUrl": "https://example.com/login",
                    "allowedOrigins": ["https://example.com"],
                    "proxyUrl": loopback_proxy,
                    "bundleSchemaVersion": 1,
                    "ruleVersion": "1",
                },
            }
        )
        assert wrong_schema["error"]["data"]["code"] == "invalid_state"

        ping = await rpc.handle({"id": 3, "method": "ping"})
        assert ping == {
            "jsonrpc": "2.0",
            "id": 3,
            "result": {"protocolVersion": 1, "browserAvailable": True},
        }

        opened = await rpc.handle(
            {
                "id": 5,
                "method": "open",
                "params": {
                    "sessionId": "safe-desktop",
                    "platformCode": "demo",
                    "loginUrl": "https://example.com/login",
                    "allowedOrigins": ["https://example.com"],
                    "proxyUrl": loopback_proxy,
                    "rule": {
                        "platform_code": "demo",
                        "login_check": {"any_of": [{"kind": "has_visible", "selectors": [".avatar"]}]},
                        "send_selectors": ["button.send"],
                    },
                    "probeQuestion": "must never be sent",
                },
            }
        )
        assert "result" in opened
        session = rpc.service.sessions["safe-desktop"]
        assert session.req.rule == {
            "platform_code": "demo",
            "login_check": {"any_of": [{"kind": "has_visible", "selectors": [".avatar"]}]},
        }
        assert session.req.probe_question == ""
        assert session.req.proxy_url == loopback_proxy
        assert not session.require_manual_confirm
        assert session.stable_login_detection
        await rpc.service.close("safe-desktop")

    asyncio.run(scenario())


def test_local_proxy_url_validation_rejects_unsafe_forms():
    assert (
        _validate_local_proxy_url("http://user:password@[::1]:49152")
        == "http://user:password@[::1]:49152"
    )
    assert _validate_local_proxy_url("") == ""
    for value in (
        "http://127.0.0.1:49152",
        "http://user:password@127.0.0.1",
        "https://user:password@127.0.0.1:49152",
        "http://user:password@localhost:49152",
        "http://user:password@10.0.0.1:49152",
        "http://user:password@127.0.0.1:49152/path",
    ):
        with pytest.raises(Exception) as raised:
            _validate_local_proxy_url(value)
        assert getattr(raised.value, "code", "") == "invalid_params"


def test_loopback_proxy_credentials_are_split_for_playwright_context():
    assert _proxy_to_playwright(
        "http://native-user:native-password@127.0.0.1:49152"
    ) == {
        "server": "http://127.0.0.1:49152",
        "username": "native-user",
        "password": "native-password",
    }


def test_bundle_protocol_keeps_v2_fields_and_camel_case():
    bundle = CookieBundle(
        cookies=[
            Cookie(
                name="sid",
                value="secret",
                expires=123.0,
                sameSite="Strict",
                partitionKey="https://example.com",
            )
        ],
        origins=[
            OriginStorage(
                origin="https://example.com",
                localStorage={"jwt": "token"},
                sessionStorage={"tab": "1"},
            )
        ],
    )
    value = _jsonable(bundle)
    assert value["schemaVersion"] == 2
    assert value["cookies"][0]["sameSite"] == "Strict"
    assert value["cookies"][0]["partitionKey"] == "https://example.com"
    assert value["origins"][0]["sessionStorage"] == {"tab": "1"}


def test_desktop_stderr_logging_redacts_secret_values():
    stream = io.StringIO()
    setup_logging(stream=stream, redact=True)
    logging.getLogger("desktop-test").error(
        "password=hunter2 token=abc https://example.com/callback?code=oauth-secret",
        extra={"fields": {"cookie": "sid=secret"}},
    )
    payload = json.loads(stream.getvalue())
    assert "hunter2" not in payload["msg"]
    assert "abc" not in payload["msg"]
    assert "oauth-secret" not in payload["msg"]
    assert payload["cookie"] == "[REDACTED]"


def test_stdio_line_framing_matches_go_sidecar(monkeypatch):
    rpc = DesktopRPC(_Pool())
    monkeypatch.setattr("app.desktop_stdio.DesktopRPC", lambda: rpc)
    stdin = io.StringIO(
        '{"jsonrpc":"2.0","id":1,"method":"ping"}\n'
        '{"jsonrpc":"2.0","id":2,"method":"shutdown"}\n'
    )
    stdout = io.StringIO()

    asyncio.run(serve(stdin, stdout))

    lines = stdout.getvalue().splitlines()
    assert len(lines) == 2
    assert json.loads(lines[0]) == {
        "jsonrpc": "2.0",
        "id": 1,
        "result": {"protocolVersion": 1, "browserAvailable": True},
    }
    assert json.loads(lines[1]) == {
        "jsonrpc": "2.0",
        "id": 2,
        "result": {"ok": True},
    }


def test_stdio_wire_escapes_unicode_for_windows_pipe(monkeypatch):
    class RPC:
        stopping = False

        async def start_pool(self):
            return None

        async def handle(self, request):
            self.stopping = True
            return {"jsonrpc": "2.0", "id": request["id"], "result": {"nickname": "昵称😀"}}

    monkeypatch.setattr("app.desktop_stdio.DesktopRPC", RPC)
    stdout = io.StringIO()

    asyncio.run(serve(io.StringIO('{"id":1,"method":"ping"}\n'), stdout))

    wire = stdout.getvalue()
    assert wire.isascii()
    assert json.loads(wire)["result"]["nickname"] == "昵称😀"


def test_cancelled_rpc_does_not_terminate_desktop_helper():
    async def scenario():
        rpc = DesktopRPC(_Pool())

        async def cancelled(_session_id):
            raise asyncio.CancelledError

        rpc.service.status = cancelled
        response = await rpc.handle(
            {"jsonrpc": "2.0", "id": 1, "method": "status", "params": {"sessionId": "x"}}
        )

        assert response["error"]["data"]["code"] == "operation_cancelled"
        assert not rpc.stopping
        assert (await rpc.handle({"id": 2, "method": "ping"}))["result"]["browserAvailable"]

    asyncio.run(scenario())


def test_rpc_open_collect_real_manifest_shape_filters_bundle_v2(monkeypatch):
    class Frame:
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

    class CDP:
        async def send(self, _method):
            return {"cookies": []}

        async def detach(self):
            return None

    class Context:
        def __init__(self):
            self.pages = []

        async def cookies(self):
            return [
                {"name": "sid", "value": "ok", "domain": ".example.com", "path": "/"},
                {"name": "evil", "value": "drop", "domain": ".evil.test", "path": "/"},
            ]

        async def new_cdp_session(self, _page):
            return CDP()

        async def storage_state(self):
            return {"origins": []}

    class Page:
        def __init__(self):
            self.context = Context()
            self.frames = [
                Frame("https://app.example.com", {"jwt": "ok"}, {"tab": "1"}),
                Frame("https://evil.test", {"leak": "drop"}),
            ]
            self.context.pages = [self]
            self.closed = False

        async def goto(self, _url, **_kwargs):
            return None

        async def evaluate(self, script):
            if script == "() => location.origin":
                return "https://app.example.com"
            raise AssertionError("unexpected evaluate")

        def is_closed(self):
            return self.closed

        async def close(self):
            self.closed = True

    class Identity:
        def __init__(self, page):
            self.page = page

        async def new_page(self):
            return self.page

    class Slot:
        _real_chrome = "131.0.1"

    class Lease:
        def __init__(self, page):
            self.context = Identity(page)
            self.slot = Slot()

    class Pool:
        available = True

        def __init__(self):
            self.page = Page()
            self.lease = Lease(self.page)
            self.discarded = []

        async def acquire(self, *_args, **_kwargs):
            return self.lease

        async def discard(self, lease):
            self.discarded.append(lease)

        async def stop(self):
            self.available = False

    async def no_account_name(_session):
        raise AssertionError("desktop credential collection must not inspect account-name UI")

    monkeypatch.setattr("app.login_service._extract_account_name", no_account_name)

    async def scenario():
        pool = Pool()
        rpc = DesktopRPC(pool)
        rpc.service.stable_login_detection = False
        opened = await rpc.handle(
            {
                "jsonrpc": "2.0",
                "id": 10,
                "method": "login.open",
                "params": {
                    "sessionId": "42",
                    "platformCode": "doubao",
                    "loginUrl": "https://login.example.com/",
                    "allowedOrigins": [
                        "https://login.example.com",
                        "https://app.example.com",
                    ],
                    "bundleSchemaVersion": 2,
                    "ruleVersion": "7",
                },
            }
        )
        assert opened["result"]["sessionId"] == "42"
        for _ in range(10):
            await asyncio.sleep(0)
            if rpc.service.sessions["42"].page_ready():
                break

        confirmed = await rpc.handle(
            {"id": 11, "method": "login.confirm", "params": {"sessionId": "42"}}
        )
        assert confirmed["result"]["loggedIn"]

        collected = await rpc.handle(
            {"id": 12, "method": "login.collect", "params": {"sessionId": "42"}}
        )
        result = collected["result"]
        bundle = result["bundle"]
        assert result["complete"]
        assert bundle["schemaVersion"] == 2
        assert bundle["primaryOrigin"] == "https://app.example.com"
        assert bundle["domain"] == "app.example.com"
        assert bundle["capturedAt"].endswith("Z")
        assert bundle["browserVersion"] == "Chrome/131.0.1"
        assert bundle["ruleVersion"] == "7"
        assert [cookie["name"] for cookie in bundle["cookies"]] == ["sid"]
        assert [origin["origin"] for origin in bundle["origins"]] == [
            "https://app.example.com"
        ]
        assert bundle["localStorage"] == {"jwt": "ok"}
        assert bundle["sessionStorage"] == {"tab": "1"}

        closed = await rpc.handle(
            {"id": 13, "method": "login.close", "params": {"sessionId": "42"}}
        )
        assert closed["result"]["ok"]
        assert pool.discarded == [pool.lease]

    asyncio.run(scenario())


def test_rpc_authenticated_open_injects_bundle_before_home_and_collects_updates():
    class CDP:
        def __init__(self):
            self.source = ""
            self.removed = []
            self.detached = False

        async def send(self, method, params=None):
            if method == "Page.addScriptToEvaluateOnNewDocument":
                self.source = params["source"]
                return {"identifier": "storage-seed"}
            if method == "Page.removeScriptToEvaluateOnNewDocument":
                self.removed.append(params["identifier"])
                return {}
            raise AssertionError(f"unexpected CDP method: {method}")

        async def detach(self):
            self.detached = True

    class Context:
        def __init__(self):
            self.cookies_added = []
            self.cdp = CDP()

        async def new_cdp_session(self, _page):
            return self.cdp

    class Page:
        def __init__(self, context):
            self.context = context
            self.closed = False
            self.target = ""
            self.callbacks = {}

        def on(self, event, callback):
            self.callbacks[event] = callback

        async def goto(self, url, **_kwargs):
            self.target = url

        def is_closed(self):
            return self.closed

        async def close(self):
            self.closed = True
            callback = self.callbacks.get("close")
            if callback:
                callback()

    class Identity:
        def __init__(self):
            self.raw = Context()
            self.page = Page(self.raw)

        async def apply_cookies(self, cookies):
            self.raw.cookies_added.extend(cookies)

        async def new_page(self):
            return self.page

    class Pool:
        available = True

        def __init__(self):
            self.identity = Identity()
            self.lease = SimpleNamespace(
                context=self.identity,
                slot=SimpleNamespace(_real_chrome="131.0.1"),
            )
            self.discarded = []

        async def acquire(self, *_args, **_kwargs):
            return self.lease

        async def discard(self, lease):
            self.discarded.append(lease)

        async def stop(self):
            return None

    initial = CookieBundle(
        schemaVersion=2,
        primaryOrigin="https://app.example.com",
        cookies=[
            Cookie(
                name="sid",
                value="cloud-secret",
                domain=".example.com",
                path="/",
                secure=True,
                httpOnly=True,
                sameSite="Lax",
            )
        ],
        origins=[
            OriginStorage(
                origin="https://app.example.com",
                localStorage={"access_token": "storage-secret"},
                sessionStorage={"tab": "cloud"},
            )
        ],
    )

    async def scenario():
        pool = Pool()
        rpc = DesktopRPC(pool)
        rpc.service.stable_login_detection = False

        async def collect_updated(_page, _home_url):
            return CookieBundle(
                primaryOrigin="https://app.example.com",
                cookies=[Cookie(name="sid", value="updated", domain=".example.com")],
                origins=[
                    OriginStorage(
                        origin="https://app.example.com",
                        localStorage={"access_token": "updated-storage"},
                    )
                ],
            )

        rpc.service.bundle_collector = collect_updated
        opened = await rpc.handle(
            {
                "jsonrpc": "2.0",
                "id": 20,
                "method": "openAuthenticated",
                "params": {
                    "sessionId": "open-42",
                    "platformCode": "doubao",
                    "loginUrl": "https://app.example.com/login",
                    "homeUrl": "https://app.example.com/chat",
                    "allowedOrigins": ["https://app.example.com"],
                    "bundleSchemaVersion": 2,
                    "bundle": initial.model_dump(mode="json"),
                },
            }
        )
        assert opened["result"]["sessionId"] == "open-42"
        for _ in range(20):
            await asyncio.sleep(0)
            if rpc.service.sessions["open-42"].page_ready():
                break

        assert pool.identity.page.target == "https://app.example.com/chat"
        assert pool.identity.raw.cookies_added == [
            {
                "name": "sid",
                "value": "cloud-secret",
                "domain": ".example.com",
                "path": "/",
                "secure": True,
                "httpOnly": True,
                "sameSite": "Lax",
            }
        ]
        source = pool.identity.raw.cdp.source
        assert "storage-secret" in source
        assert 'all[location.origin]' in source
        assert pool.identity.raw.cdp.removed == ["storage-seed"]
        assert pool.identity.raw.cdp.detached
        assert rpc.service.sessions["open-42"].req.initial_bundle is None

        collected = await rpc.handle(
            {"id": 21, "method": "collect", "params": {"sessionId": "open-42"}}
        )
        assert collected["result"]["complete"]
        assert collected["result"]["loggedIn"] is True
        assert collected["result"]["checkedAt"].endswith("Z")
        json.dumps(collected)
        assert collected["result"]["bundle"]["cookies"][0]["value"] == "updated"
        await rpc.handle({"id": 22, "method": "close", "params": {"sessionId": "open-42"}})
        assert pool.discarded == [pool.lease]

    asyncio.run(scenario())


def test_rpc_authenticated_open_rejects_out_of_manifest_credentials():
    async def scenario():
        rpc = DesktopRPC(_Pool())
        response = await rpc.handle(
            {
                "id": 30,
                "method": "openAuthenticated",
                "params": {
                    "sessionId": "unsafe",
                    "platformCode": "demo",
                    "loginUrl": "https://app.example.com/login",
                    "homeUrl": "https://app.example.com/home",
                    "allowedOrigins": ["https://app.example.com"],
                    "bundleSchemaVersion": 2,
                    "bundle": {
                        "schemaVersion": 2,
                        "primaryOrigin": "https://app.example.com",
                        "cookies": [
                            {"name": "sid", "value": "secret", "domain": ".evil.test"}
                        ],
                    },
                },
            }
        )
        assert response["error"]["data"]["code"] == "invalid_state"
        assert "unsafe" not in rpc.service.sessions

    asyncio.run(scenario())


def test_authenticated_open_user_closed_window_discards_without_collect():
    class Context:
        async def new_cdp_session(self, _page):
            raise AssertionError("empty storage bundle should not install a script")

    class Page:
        def __init__(self):
            self.context = Context()
            self.closed = False
            self.callbacks = {}

        def on(self, event, callback):
            self.callbacks[event] = callback

        async def goto(self, _url, **_kwargs):
            return None

        def is_closed(self):
            return self.closed

        async def close(self):
            self.closed = True

        def user_close(self):
            self.closed = True
            self.callbacks["close"]()

    class Identity:
        def __init__(self):
            self.page = Page()

        async def apply_cookies(self, _cookies):
            return None

        async def new_page(self):
            return self.page

    class Pool:
        available = True

        def __init__(self):
            self.identity = Identity()
            self.lease = SimpleNamespace(
                context=self.identity,
                slot=SimpleNamespace(_real_chrome="131.0.1"),
            )
            self.discarded = []

        async def acquire(self, *_args, **_kwargs):
            return self.lease

        async def discard(self, lease):
            self.discarded.append(lease)

    async def scenario():
        pool = Pool()
        rpc = DesktopRPC(pool)
        response = await rpc.handle(
            {
                "id": 40,
                "method": "openAuthenticated",
                "params": {
                    "sessionId": "close-me",
                    "platformCode": "demo",
                    "loginUrl": "https://app.example.com/login",
                    "homeUrl": "https://app.example.com/home",
                    "allowedOrigins": ["https://app.example.com"],
                    "bundleSchemaVersion": 2,
                    "bundle": {
                        "schemaVersion": 2,
                        "primaryOrigin": "https://app.example.com",
                        "cookies": [
                            {"name": "sid", "value": "secret", "domain": ".example.com"}
                        ],
                    },
                },
            }
        )
        assert "result" in response
        for _ in range(20):
            await asyncio.sleep(0)
            if rpc.service.sessions["close-me"].page_ready():
                break

        pool.identity.page.user_close()
        for _ in range(20):
            await asyncio.sleep(0)
            if pool.discarded:
                break

        session = rpc.service.sessions["close-me"]
        assert session.status.value == "cancelled"
        assert not session.page_ready()
        assert pool.discarded == [pool.lease]

    asyncio.run(scenario())
