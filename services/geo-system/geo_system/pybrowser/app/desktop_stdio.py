"""Windows desktop login helper: allowlisted, line-delimited JSON-RPC over stdio.

Login, publishing and metric queries use separate allowlisted operations.
Browser stdout is redirected to stderr; stdout only carries JSON-RPC frames.
"""

from __future__ import annotations

import asyncio
import json
import sys
import threading
from dataclasses import asdict, is_dataclass, replace
from datetime import datetime
from enum import Enum
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any, TextIO
from urllib.parse import urlsplit

from .config import PoolConfig, get_config
from .logging import get_logger, setup_logging
from .login_service import (
    LoginOpenParams,
    LoginService,
    LoginServiceError,
    _collect_bundle,
)
from .pool import BrowserPool
from .schemas import CookieBundle

_log = get_logger("desktop")
_METHODS = {
    "metricAsk",
    "ping",
    "open",
    "openAuthenticated",
    "start",
    "status",
    "confirm",
    "captchaSolved",
    "collect",
    "close",
    "shutdown",
    "publishStart",
    "publishStatus",
    "publishPause",
    "publishResume",
    "publishCancel",
    "checkpointAck",
    "toutiaoPreflightAck",
    "publishClose",
}
_METHOD_ALIASES = {
    "login.open": "open",
    "login.openAuthenticated": "openAuthenticated",
    "login.start": "start",
    "login.status": "status",
    "login.confirm": "confirm",
    "login.captchaSolved": "captchaSolved",
    "login.collect": "collect",
    "login.close": "close",
}
_METHODS.update(_METHOD_ALIASES)
_PARAM_KEYS = {
    "sessionId": "session_id",
    "platformCode": "platform_code",
    "loginUrl": "login_url",
    "homeUrl": "home_url",
    "authCookieNames": "auth_cookie_names",
    "authCookieGroups": "auth_cookie_groups",
    "requiredCookieNames": "required_cookie_names",
    "proxyUrl": "proxy_url",
    "accountId": "account_id",
    "probeQuestion": "probe_question",
    "fingerprintSeed": "fingerprint_seed",
    "allowedOrigins": "allowed_origins",
    "bundleSchemaVersion": "bundle_schema_version",
    "ruleVersion": "rule_version",
    "bundle": "initial_bundle",
}
_SELFCHECK_COOKIE = "geo_desktop_selfcheck_cookie"
_SELFCHECK_LOCAL_KEY = "geo_desktop_selfcheck_local"
_SELFCHECK_SESSION_KEY = "geo_desktop_selfcheck_session"
_SELFCHECK_VALUE = "verified"
_SELFCHECK_HTML = f"""<!doctype html>
<meta charset="utf-8">
<title>Geo desktop login selfcheck</title>
<script>
document.cookie = "{_SELFCHECK_COOKIE}={_SELFCHECK_VALUE}; Path=/; SameSite=Lax";
localStorage.setItem("{_SELFCHECK_LOCAL_KEY}", "{_SELFCHECK_VALUE}");
sessionStorage.setItem("{_SELFCHECK_SESSION_KEY}", "{_SELFCHECK_VALUE}");
</script>
""".encode("utf-8")


class _SelfcheckReplayHandler(BaseHTTPRequestHandler):
    def do_GET(self) -> None:  # noqa: N802 stdlib handler API
        if self.path.split("?", 1)[0] != "/selfcheck":
            self.send_error(404)
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.send_header("Cache-Control", "no-store")
        self.send_header("Content-Length", str(len(_SELFCHECK_HTML)))
        self.end_headers()
        self.wfile.write(_SELFCHECK_HTML)

    def log_message(self, _format: str, *_args: Any) -> None:
        return


class _SelfcheckDenyProxyHandler(BaseHTTPRequestHandler):
    def _deny(self) -> None:
        self.send_response(403)
        self.send_header("Content-Length", "0")
        self.send_header("Connection", "close")
        self.end_headers()

    do_CONNECT = _deny  # noqa: N815 stdlib handler API
    do_DELETE = _deny  # noqa: N815 stdlib handler API
    do_GET = _deny  # noqa: N815 stdlib handler API
    do_HEAD = _deny  # noqa: N815 stdlib handler API
    do_OPTIONS = _deny  # noqa: N815 stdlib handler API
    do_PATCH = _deny  # noqa: N815 stdlib handler API
    do_POST = _deny  # noqa: N815 stdlib handler API
    do_PUT = _deny  # noqa: N815 stdlib handler API

    def log_message(self, _format: str, *_args: Any) -> None:
        return


class _SelfcheckReplay:
    def __init__(self) -> None:
        self.server = ThreadingHTTPServer(
            ("127.0.0.1", 0), _SelfcheckReplayHandler
        )
        self.server.daemon_threads = True
        port = int(self.server.server_address[1])
        self.origin = f"http://127.0.0.1:{port}"
        self.url = self.origin + "/selfcheck"
        self.thread = threading.Thread(
            target=self.server.serve_forever,
            name="desktop-login-selfcheck",
            daemon=True,
        )
        try:
            self.thread.start()
        except Exception:
            self.server.server_close()
            raise

    def close(self) -> None:
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(timeout=5)
        if self.thread.is_alive():
            raise RuntimeError("local replay server did not stop")


class _SelfcheckDenyProxy:
    def __init__(self) -> None:
        self.server = ThreadingHTTPServer(
            ("127.0.0.1", 0), _SelfcheckDenyProxyHandler
        )
        self.server.daemon_threads = True
        port = int(self.server.server_address[1])
        self.url = f"http://127.0.0.1:{port}"
        self.thread = threading.Thread(
            target=self.server.serve_forever,
            name="desktop-login-selfcheck-deny-proxy",
            daemon=True,
        )
        try:
            self.thread.start()
        except Exception:
            self.server.server_close()
            raise

    def close(self) -> None:
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(timeout=5)
        if self.thread.is_alive():
            raise RuntimeError("local deny proxy did not stop")


class ProtocolError(RuntimeError):
    def __init__(self, code: str, message: str) -> None:
        super().__init__(message)
        self.code = code
        self.message = message


def desktop_config():
    """Force a headed, one-context desktop pool regardless of ambient server env."""
    base = get_config()
    pool = PoolConfig(
        max_slots=1,
        min_slots=0,
        max_contexts_per_slot=1,
        max_total_contexts=1,
        context_idle_ttl_s=1,
        heartbeat_interval_s=base.pool.heartbeat_interval_s,
        heartbeat_timeout_s=base.pool.heartbeat_timeout_s,
    )
    return replace(
        base,
        # An explicit path is accepted only as a caller-provided system Chrome
        # override. With no override BrowserSlot uses Playwright's official
        # ``channel="chrome"`` lookup; the desktop sidecar never discovers or
        # falls back to a bundled Playwright Chromium build.
        chromium_path=desktop_chrome_override(base.chromium_path),
        headless=False,
        desktop_native_window=True,
        driver="patchright",
        debug_capture=False,
        callback_base_url="",
        pool=pool,
    )


def desktop_chrome_override(configured: str = "") -> str:
    """Return the exact system-Chrome path supplied by the desktop host, if any.

    Deliberately do not inspect the sidecar/install directory or Playwright's browser
    cache. An empty result means BrowserSlot must launch the stable Chrome channel.
    """
    return configured.strip()


class DesktopRPC:
    def __init__(self, pool: BrowserPool | None = None) -> None:
        self.pool = pool or BrowserPool(desktop_config(), _log)
        self.service = LoginService(
            self.pool,
            enable_viewer=False,
            allow_probe=False,
            discard_on_release=True,
            require_manual_confirm=False,
            stable_login_detection=True,
            collect_account_name=False,
            collect_platform_subject=True,
            max_sessions=1,
        )
        self.stopping = False
        self.metric_progress = None
        from .desktop_agents import DesktopPublishAgents

        self.publish_agents = DesktopPublishAgents(self.pool)

    async def start_pool(self) -> None:
        await self.pool.start()

    async def handle(self, request: Any) -> dict[str, Any]:
        request_id = request.get("id") if isinstance(request, dict) else None
        try:
            if not isinstance(request, dict):
                raise ProtocolError("invalid_request", "request must be an object")
            method = request.get("method")
            if method not in _METHODS:
                raise ProtocolError("method_not_found", "method is not allowed")
            method = _METHOD_ALIASES.get(method, method)
            params = request.get("params", {})
            if not isinstance(params, dict):
                raise ProtocolError("invalid_params", "params must be an object")
            result = await self._dispatch(method, params)
            return {"jsonrpc": "2.0", "id": request_id, "result": _jsonable(result)}
        except ProtocolError as exc:
            return _error(request_id, _rpc_error_code(exc.code), exc.message, exc.code)
        except LoginServiceError as exc:
            app_code = _service_error_code(exc.status_code)
            return _error(request_id, -32000, exc.detail, app_code)
        except asyncio.CancelledError:
            # A renderer/target transition can cancel an in-flight Playwright await.
            # It must not escape the request boundary and terminate the whole stdio
            # helper; keep the process alive so the desktop host can retry or close
            # the session deterministically.
            if self.stopping:
                raise
            _log.warning(
                "desktop RPC cancelled",
                extra={"fields": {"method": request.get("method", "") if isinstance(request, dict) else ""}},
            )
            return _error(request_id, -32000, "desktop login operation was interrupted", "operation_cancelled")
        except Exception as exc:  # noqa: BLE001
            # Never echo request params or exception text: both may contain credentials.
            _log.error(
                "desktop RPC failed",
                extra={"fields": {"method": request.get("method", "") if isinstance(request, dict) else "", "error_type": type(exc).__name__}},
            )
            if isinstance(request, dict) and request.get("method") == "metricAsk":
                return _error(request_id, -32603, "桌面监测处理失败", "internal_error")
            return _error(request_id, -32603, "桌面登录处理失败，请重试", "internal_error")

    async def _dispatch(self, method: str, params: dict[str, Any]) -> Any:
        if method == "ping":
            return {"protocolVersion": 1, "browserAvailable": bool(self.pool.available)}
        if method == "metricAsk":
            from .desktop_metric import MetricError, metric_ask

            try:
                return await metric_ask(self.pool, params, self.metric_progress)
            except MetricError as exc:
                raise ProtocolError(exc.code, str(exc)) from exc
        if method in ("open", "start", "openAuthenticated"):
            values = {_PARAM_KEYS.get(key, key): value for key, value in params.items()}
            values["proxy_url"] = _validate_local_proxy_url(values.get("proxy_url"))
            # Only accept the read-only login detector subset. The desktop
            # helper never accepts input/send/probe/publish configuration and
            # allow_probe=False prevents an AI test message from being sent.
            raw_rule = values.get("rule")
            if raw_rule is not None and not isinstance(raw_rule, dict):
                raise ProtocolError("invalid_params", "rule must be an object")
            allowed_rule_keys = {
                "platform_code",
                "platform_name",
                "home_url",
                "login_url",
                "logged_in_selectors",
                "login_composer_selectors",
                "logged_in_check_js",
                "login_prepare_steps",
                "login_check",
            }
            values["rule"] = {
                key: value
                for key, value in (raw_rule or {}).items()
                if key in allowed_rule_keys
            }
            # Only the server's read-only composer detector can populate this
            # internal Rule field. Raw input/send selectors are discarded.
            if "login_composer_selectors" in values["rule"]:
                values["rule"]["input_selectors"] = values["rule"].pop(
                    "login_composer_selectors"
                )
            values["probe_question"] = ""
            if not values.get("allowed_origins"):
                raise ProtocolError("invalid_params", "allowedOrigins is required")
            if method == "openAuthenticated":
                if not values.get("home_url"):
                    raise ProtocolError("invalid_params", "homeUrl is required")
                raw_bundle = values.get("initial_bundle")
                if not isinstance(raw_bundle, dict):
                    raise ProtocolError("invalid_params", "bundle is required")
                try:
                    values["initial_bundle"] = CookieBundle.model_validate(raw_bundle)
                except (TypeError, ValueError) as exc:
                    raise ProtocolError("invalid_params", "invalid credential bundle") from exc
            else:
                # Never accept credential material through the legacy login-open
                # method. Callers must make the sensitive operation explicit.
                values.pop("initial_bundle", None)
            try:
                body = LoginOpenParams(**values)
            except (TypeError, ValueError) as exc:
                raise ProtocolError("invalid_params", "invalid login parameters") from exc
            return await self.service.open(body)
        if method == "shutdown":
            self.stopping = True
            await self.publish_agents.shutdown()
            await self.service.shutdown()
            await self.pool.stop()
            return {"ok": True}
        if method == "publishStart":
            from .desktop_agents import EastmoneyInlineImagesUnsupported

            try:
                return await self.publish_agents.start(params)
            except EastmoneyInlineImagesUnsupported as exc:
                # Never forward exception text: even a future validation change
                # must not echo article input, credentials, or local paths.
                raise ProtocolError(
                    "desktop_eastmoney_images_unverifiable",
                    "东方财富正文图片暂不支持逐张核验，已在浏览器填写前停止",
                ) from exc
            except (TypeError, ValueError) as exc:
                # Pydantic validation errors may include credential-bearing
                # input values. Return only a fixed message and protocol code;
                # retain the exception chain locally without logging it.
                raise ProtocolError(
                    "invalid_params", "桌面发布任务参数无效，请更新客户端后重试"
                ) from exc
        if method == "publishStatus":
            session_id = str(params.get("sessionId") or "")
            return await self.publish_agents.status(
                session_id, int(params.get("afterSequence") or 0)
            )
        if method == "publishPause":
            return await self.publish_agents.pause(
                str(params.get("sessionId") or ""), str(params.get("reason") or "")
            )
        if method == "publishResume":
            return await self.publish_agents.resume(str(params.get("sessionId") or ""))
        if method == "checkpointAck":
            return await self.publish_agents.checkpoint_ack(
                str(params.get("sessionId") or "")
            )
        if method == "toutiaoPreflightAck":
            return await self.publish_agents.toutiao_preflight_ack(
                str(params.get("sessionId") or "")
            )
        if method == "publishCancel":
            return await self.publish_agents.cancel(str(params.get("sessionId") or ""))
        if method == "publishClose":
            return await self.publish_agents.close(str(params.get("sessionId") or ""))

        session_id = str(params.get("sessionId") or params.get("session_id") or "")
        if not session_id:
            raise ProtocolError("invalid_params", "sessionId is required")
        if method == "status":
            return await self.service.status(session_id)
        if method == "confirm":
            return await self.service.confirm(session_id)
        if method == "captchaSolved":
            return await self.service.captcha_solved(session_id)
        if method == "collect":
            return await self.service.collect(session_id)
        if method == "close":
            return await self.service.close(session_id)
        raise ProtocolError("method_not_found", "method is not allowed")


def _validate_local_proxy_url(value: Any) -> str:
    """Accept only native-owned, authenticated loopback HTTP proxies.

    Provider/cloud proxy URLs remain forbidden: the sidecar must never receive
    their hostnames or credentials. An empty value keeps portable platforms on
    direct local access.
    """
    raw = str(value or "").strip()
    if not raw:
        return ""
    try:
        parsed = urlsplit(raw)
        port = parsed.port
    except (TypeError, ValueError) as exc:
        raise ProtocolError("invalid_params", "invalid local proxy URL") from exc
    if (
        parsed.scheme.lower() != "http"
        or parsed.hostname not in ("127.0.0.1", "::1")
        or port is None
        or not (1 <= port <= 65535)
        or not parsed.username
        or not parsed.password
        or parsed.path not in ("", "/")
        or parsed.query
        or parsed.fragment
    ):
        raise ProtocolError(
            "invalid_params",
            "desktop proxy must be an authenticated loopback HTTP endpoint",
        )
    return raw


def _service_error_code(status_code: int) -> str:
    return {
        400: "invalid_state",
        404: "not_found",
        409: "conflict",
        503: "browser_unavailable",
    }.get(status_code, "operation_failed")


def _rpc_error_code(code: str) -> int:
    return {
        "invalid_request": -32600,
        "method_not_found": -32601,
        "invalid_params": -32602,
        "desktop_eastmoney_images_unverifiable": -32602,
        "parse_error": -32700,
    }.get(code, -32000)


def _error(request_id: Any, code: int, message: str, app_code: str) -> dict[str, Any]:
    return {
        "jsonrpc": "2.0",
        "id": request_id,
        "error": {"code": code, "message": message, "data": {"code": app_code}},
    }


def _jsonable(value: Any) -> Any:
    if hasattr(value, "model_dump"):
        return value.model_dump(mode="json")
    if is_dataclass(value):
        return _jsonable(asdict(value))
    if isinstance(value, Enum):
        return value.value
    if isinstance(value, datetime):
        return value.isoformat().replace("+00:00", "Z")
    if isinstance(value, dict):
        return {_camel(str(key)): _jsonable(item) for key, item in value.items()}
    if isinstance(value, (list, tuple)):
        return [_jsonable(item) for item in value]
    return value


def _camel(value: str) -> str:
    head, *tail = value.split("_")
    return head + "".join(item[:1].upper() + item[1:] for item in tail)


async def serve(stdin: TextIO, protocol_out: TextIO) -> None:
    rpc = DesktopRPC()

    def progress(status: str) -> None:
        frame = {"jsonrpc": "2.0", "method": "metricProgress", "params": {"status": status}}
        protocol_out.write(json.dumps(frame, separators=(",", ":")) + "\n")
        protocol_out.flush()

    rpc.metric_progress = progress
    try:
        await rpc.start_pool()
        while not rpc.stopping:
            line = await asyncio.to_thread(stdin.readline)
            if not line:
                break
            try:
                request = json.loads(line)
            except (TypeError, ValueError):
                response = _error(None, -32700, "invalid JSON", "parse_error")
            else:
                response = await rpc.handle(request)
            # The frozen Windows helper can be started without a console.  Escaping
            # non-ASCII characters keeps the JSON-RPC wire format ASCII/UTF-8 safe
            # regardless of the active Windows code page or account nickname.
            protocol_out.write(json.dumps(response, ensure_ascii=True, separators=(",", ":")) + "\n")
            protocol_out.flush()
    finally:
        if not rpc.stopping:
            await rpc.publish_agents.shutdown()
            await rpc.service.shutdown()
            await rpc.pool.stop()


def main() -> None:
    if "--selfcheck-chrome" in sys.argv:
        raise SystemExit(_chrome_selfcheck())
    if "--selfcheck" in sys.argv:
        raise SystemExit(_selfcheck())
    protocol_out = sys.stdout
    # Quarantine accidental print() from browser/runtime dependencies away from protocol stdout.
    sys.stdout = sys.stderr
    setup_logging(stream=sys.stderr, redact=True)
    asyncio.run(serve(sys.stdin, protocol_out))


def _selfcheck() -> int:
    """Frozen-package smoke check that does not require Chrome to be installed."""
    setup_logging(stream=sys.stderr, redact=True)
    try:
        runtime = asyncio.run(_selfcheck_runtime())
    except Exception as exc:  # noqa: BLE001 build gate; never prints secrets
        sys.stderr.write(f"[selfcheck] FAIL {type(exc).__name__}: {exc}\n")
        return 1
    sys.stderr.write(f"[selfcheck] PASS {runtime}\n")
    return 0


async def _selfcheck_runtime() -> str:
    """Start the packaged driver transport, but intentionally do not launch a browser."""
    from .desktop_agents import _SUPPORTED, _register_supported_publishers
    from .desktop_metric import metric_ask
    from .drivers import load_async_playwright
    from .prober import detect_logged_in_by_rule
    from .publishers import registry

    if not callable(metric_ask):
        raise RuntimeError("desktop metric engine unavailable")
    if not callable(detect_logged_in_by_rule):
        raise RuntimeError("read-only login detector unavailable")
    _register_supported_publishers()
    missing = sorted(_SUPPORTED.difference(registry.known()))
    if missing:
        raise RuntimeError("desktop publisher bundle incomplete: " + ",".join(missing))

    config = desktop_config()
    starter, driver_name = load_async_playwright(config.driver, _log)
    if starter is None:
        raise RuntimeError("patchright runtime unavailable")
    manager = starter()
    playwright = await manager.start()
    try:
        # Accessing the browser type also verifies that the packaged Node driver
        # protocol initialized correctly. No Chrome installation is needed.
        if playwright.chromium is None:
            raise RuntimeError("chromium driver unavailable")
        return f"driver={driver_name} runtime=ok browser=chrome publishers={len(_SUPPORTED)}"
    finally:
        await playwright.stop()


def _chrome_selfcheck() -> int:
    """Optional installed-machine check that really launches system Chrome Stable."""
    setup_logging(stream=sys.stderr, redact=True)
    try:
        version = asyncio.run(_selfcheck_chrome())
    except Exception as exc:  # noqa: BLE001 diagnostic command; never prints secrets
        sys.stderr.write(f"[selfcheck-chrome] FAIL {type(exc).__name__}: {exc}\n")
        return 1
    sys.stderr.write(f"[selfcheck-chrome] PASS {version}\n")
    return 0


async def _selfcheck_chrome() -> str:
    from .drivers import load_async_playwright

    config = desktop_config()
    replay = _SelfcheckReplay()
    try:
        deny_proxy = _SelfcheckDenyProxy()
    except Exception:
        replay.close()
        raise
    playwright = None
    browser = None
    context = None
    page = None
    try:
        starter, driver_name = load_async_playwright(config.driver, _log)
        if starter is None:
            raise RuntimeError("patchright runtime unavailable")
        manager = starter()
        playwright = await manager.start()
        launch_kwargs: dict[str, Any] = {
            "headless": True,
            "args": [
                "--disable-background-networking",
                "--disable-component-update",
                "--disable-default-apps",
                "--disable-quic",
                "--disable-sync",
                "--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
                "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
                "--metrics-recording-only",
                "--no-first-run",
                f"--proxy-server={deny_proxy.url}",
                f"--proxy-bypass-list=<-loopback>;{replay.origin.removeprefix('http://')}",
            ],
        }
        if config.chromium_path:
            launch_kwargs["executable_path"] = config.chromium_path
        else:
            launch_kwargs["channel"] = "chrome"
        browser = await playwright.chromium.launch(**launch_kwargs)
        context = await browser.new_context()

        async def local_only(route) -> None:
            target = urlsplit(str(route.request.url or ""))
            if (
                target.scheme == "http"
                and target.hostname == "127.0.0.1"
                and f"{target.scheme}://{target.netloc}" == replay.origin
            ):
                await route.continue_()
                return
            await route.abort()

        await context.route("**/*", local_only)
        page = await context.new_page()
        await page.goto(replay.url, wait_until="load", timeout=15_000)
        ready = await page.evaluate(
            f"() => localStorage.getItem({_SELFCHECK_LOCAL_KEY!r})"
        )
        if ready != _SELFCHECK_VALUE:
            raise RuntimeError("local replay page did not initialize")

        bundle = await _collect_bundle(page, replay.url)
        _verify_selfcheck_bundle(bundle, replay.origin)
        return (
            f"driver={driver_name} chrome={browser.version} "
            "bundle=cookie,localStorage,sessionStorage"
        )
    finally:
        try:
            if page is not None:
                await page.close()
        finally:
            try:
                if context is not None:
                    await context.close()
            finally:
                try:
                    if browser is not None:
                        await browser.close()
                finally:
                    try:
                        if playwright is not None:
                            await playwright.stop()
                    finally:
                        try:
                            deny_proxy.close()
                        finally:
                            replay.close()


def _verify_selfcheck_bundle(bundle: CookieBundle, expected_origin: str) -> None:
    parsed = urlsplit(expected_origin)
    if (
        parsed.scheme != "http"
        or parsed.hostname != "127.0.0.1"
        or not parsed.port
        or bundle.primaryOrigin != expected_origin
    ):
        raise RuntimeError("selfcheck bundle did not originate from loopback")
    cookie = next(
        (item for item in bundle.cookies if item.name == _SELFCHECK_COOKIE), None
    )
    if (
        cookie is None
        or cookie.value != _SELFCHECK_VALUE
        or cookie.domain.lstrip(".") != parsed.hostname
    ):
        raise RuntimeError("selfcheck cookie collection failed")
    current = next(
        (item for item in bundle.origins if item.origin == expected_origin), None
    )
    if (
        current is None
        or current.localStorage.get(_SELFCHECK_LOCAL_KEY) != _SELFCHECK_VALUE
    ):
        raise RuntimeError("selfcheck localStorage collection failed")
    if current.sessionStorage.get(_SELFCHECK_SESSION_KEY) != _SELFCHECK_VALUE:
        raise RuntimeError("selfcheck sessionStorage collection failed")
    if bundle.localStorage.get(_SELFCHECK_LOCAL_KEY) != _SELFCHECK_VALUE:
        raise RuntimeError("selfcheck localStorage compatibility mirror failed")
    if bundle.sessionStorage.get(_SELFCHECK_SESSION_KEY) != _SELFCHECK_VALUE:
        raise RuntimeError("selfcheck sessionStorage compatibility mirror failed")


if __name__ == "__main__":
    main()
