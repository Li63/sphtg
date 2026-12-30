"""Local-only regression coverage for GEO forwarding and public QR entry points."""
import hashlib
import hmac
import socket
import time

import httpx
import pytest
from sqlalchemy import select

from app import core, geo_bridge

ADMIN = "/api/v1/admin/geo-bridge/config"
OEM = "/api/v1/agent/oem/geo-bridge/config"
STATUS = "/api/v1/merchant/geo/bridge-status"
PORTAL = "/geo-embed/portal/"


def config(url, secret=""):
    return {"server_url": url, "mode": "embedded_live", "tenant_prefix": "shop_", "bridge_secret": secret}


@pytest.fixture
def requests(monkeypatch):
    calls = []

    async def upstream(self, request, **kwargs):
        calls.append(request)
        return httpx.Response(200, request=request, text="<html></html>", headers={"Content-Type": "text/html"})

    monkeypatch.setattr(httpx.AsyncClient, "send", upstream)
    monkeypatch.delenv("LAIKE_GEO_ALLOWED_HOSTS", raising=False)
    return calls


@pytest.mark.parametrize("actor,route", [("admin", ADMIN), ("agent_oem", OEM)])
def test_only_approved_hosts_may_be_saved(client, login, requests, actor, route):
    headers = login(actor)
    for url in ("http://169.254.169.254", "https://192.168.2.3", "https://geo.example.org",
                "http://127.0.0.2", "http://localhost.example.org", "http://[::1]"):
        response = client.put(route, headers=headers, json=config(url))
        assert response.status_code in (400, 422) and response.json()["code"] == 40001
    for url in ("http://127.0.0.1:8200", "http://localhost:8200"):
        assert client.put(route, headers=headers, json=config(url)).status_code == 200
    assert not requests


def test_dns_is_checked_on_save_probe_and_forward(client, login, requests, monkeypatch):
    admin, merchant = login("admin"), login("coffee_direct")
    ip = "169.254.169.254"
    monkeypatch.setenv("LAIKE_GEO_ALLOWED_HOSTS", "geo.example.org, 169.254.169.254")
    monkeypatch.setattr(socket, "getaddrinfo", lambda *a, **kw: [
        (socket.AF_INET, socket.SOCK_STREAM, 6, "", ("8.8.8.8", 443)),
        (socket.AF_INET, socket.SOCK_STREAM, 6, "", (ip, 443)),
    ])
    body = config("https://geo.example.org")
    for candidate in (config("http://169.254.169.254"), body):
        assert client.put(ADMIN, headers=admin, json=candidate).status_code in (400, 422)
    ip = "8.8.4.4"
    assert client.put(ADMIN, headers=admin, json=body).status_code == 200
    assert client.get(STATUS, headers=merchant).json()["data"]["online"]
    requests.clear()
    ip = "169.254.169.254"
    assert not client.get(STATUS, headers=merchant).json()["data"]["online"]
    assert client.get(PORTAL).status_code == 403
    ip = "8.8.4.4"
    monkeypatch.delenv("LAIKE_GEO_ALLOWED_HOSTS")
    assert client.get(PORTAL).status_code == 403
    assert not requests


def test_proxy_pins_checked_address_and_preserves_host_and_tls(client, login, monkeypatch):
    admin, merchant = login("admin"), login("coffee_direct")
    monkeypatch.setenv("LAIKE_GEO_ALLOWED_HOSTS", "geo.example.org")
    monkeypatch.setattr(socket, "getaddrinfo", lambda *a, **kw: [
        (socket.AF_INET, socket.SOCK_STREAM, 6, "", ("8.8.8.8", 443)),
    ])
    seen = []

    async def send(self, request):
        seen.append((request.url.host, request.headers["host"], request.extensions.get("sni_hostname")))
        return httpx.Response(200, request=request, text="portal")

    monkeypatch.setattr(httpx.AsyncHTTPTransport, "handle_async_request", send)
    assert client.put(ADMIN, headers=admin, json=config("https://geo.example.org:8443")).status_code == 200
    assert client.get(STATUS, headers=merchant).json()["data"]["online"]
    assert client.get(PORTAL).status_code == 200
    assert seen == [("8.8.8.8", "geo.example.org:8443", "geo.example.org")] * 2


def test_proxy_blocks_external_redirects_and_rewrites_local_ones(client, login, monkeypatch):
    merchant = login("coffee_direct")
    destination = "http://169.254.169.254/"
    calls = []

    async def redirect(self, request, **kwargs):
        calls.append(request)
        return httpx.Response(302, headers={"Location": destination}, request=request)

    monkeypatch.setattr(httpx.AsyncClient, "send", redirect)
    assert not client.get(STATUS, headers=merchant).json()["data"]["online"]
    blocked = client.get(PORTAL, follow_redirects=False)
    assert blocked.status_code == 403 and "location" not in blocked.headers
    assert len(calls) == 2
    destination = "/portal/signin"
    local = client.get(PORTAL, follow_redirects=False)
    assert local.status_code == 302 and local.headers["location"] == "/geo-embed/portal/signin"


def test_proxy_adds_isolation_without_upstream_csp(client, login, requests):
    result = client.get(PORTAL, headers=login("coffee_direct"))
    assert result.status_code == 200
    policy = result.headers["Content-Security-Policy"]
    assert "connect-src 'self'" in policy and "base-uri 'self'" in policy


def test_geo_logout_clears_ticket(client, login, requests):
    merchant = login("coffee_direct")
    assert client.get(STATUS, headers=merchant).status_code == 200
    assert geo_bridge.COOKIE in client.cookies
    logout = client.post("/api/v1/auth/logout", headers=merchant)
    assert logout.status_code == 200
    assert "Max-Age=0" in logout.headers["set-cookie"] and "Path=/geo-embed" in logout.headers["set-cookie"]
    assert geo_bridge.COOKIE not in client.cookies
    assert client.get(PORTAL).status_code == 401


def test_proxy_clears_stale_or_mismatched_ticket(client, login, requests):
    other, shop = login("window_oem"), login("coffee_direct")
    for headers in ({"X-Laike-Merchant-Id": "999999"}, other, {}):
        assert client.get(STATUS, headers=shop).status_code == 200
        assert geo_bridge.COOKIE in client.cookies
        if not headers:
            with core.transaction() as db:
                db.scalar(select(core.User).filter_by(username="coffee_direct")).version += 1
        result = client.get(PORTAL, headers=headers)
        assert result.status_code == 401
        assert "Max-Age=0" in result.headers["set-cookie"] and geo_bridge.COOKIE not in client.cookies
    assert all(request.url.path == "/healthz" for request in requests)


def test_mcp_never_reaches_upstream(client, login, requests):
    merchant = login("coffee_direct")
    for path in ("/mcp", "/mcp/", "/mcp/tools", "/api/v1/mcp", "/api/v1/mcp/tools"):
        denied = client.get("/geo-embed" + path, headers=merchant)
        assert denied.status_code == 403 and denied.json()["code"] == 10003
    assert not requests


def test_mcp_cannot_be_configured_as_proxy_root(client, login, requests):
    admin, merchant = login("agent_oem"), login("window_oem")
    body = config("http://localhost:8200/api/v1/%6dcp")
    assert client.put(OEM, headers=admin, json=body).json()["code"] == 40001
    with core.transaction() as db:
        agent_id = db.scalar(select(core.Agent.id).filter_by(agent_type="oem"))
        db.add(geo_bridge.GeoBridge(scope=agent_id, **body))
    assert not client.get(STATUS, headers=merchant).json()["data"]["online"]
    assert client.post(PORTAL).status_code == 403
    assert not requests


def test_signed_headers_and_honest_status(client, login, requests):
    admin, merchant = login("admin"), login("coffee_direct")
    unsigned = client.get(STATUS, headers=merchant).json()["data"]
    assert unsigned["sso_mode"] == "tenant_header_only" and unsigned["crm_sync_scope"] == "local_geo_leads"
    assert client.get(PORTAL, headers={"X-Laike-Signature": "client"}).status_code == 200
    assert "X-Laike-Signature" not in requests[-1].headers
    secret = "test-bridge-secret"
    assert client.put(ADMIN, headers=admin, json=config("http://127.0.0.1:8200/geo", secret)).status_code == 200
    signed = client.get(STATUS, headers=merchant).json()["data"]
    assert signed["sso_mode"] == "signed_headers" and signed["crm_sync_scope"] == "local_geo_leads"
    assert secret not in str(signed)
    result = client.post(PORTAL + "?a=1&a=2", content=b"hello",
                         headers={"X-Laike-Tenant": "fake", "X-Laike-Timestamp": "1", "X-Laike-Signature": "fake"})
    assert result.status_code == 200
    sent = requests[-1].headers
    tenant, stamp = sent["X-Laike-Tenant"], sent["X-Laike-Timestamp"]
    assert tenant == signed["tenant_code"] and abs(time.time() - int(stamp)) < 5
    digest = hashlib.sha256(b"hello").hexdigest()
    message = f"{tenant}\n{stamp}\nPOST\n/geo/portal/?a=1&a=2\n{digest}".encode()
    assert sent["X-Laike-Signature"] == hmac.new(secret.encode(), message, hashlib.sha256).hexdigest()


@pytest.mark.parametrize("origin", ["", "https://web.example.org/"])
def test_public_scan_routes_keep_query_inside_hash(client, monkeypatch, origin):
    if origin:
        monkeypatch.setenv("LAIKE_WEB_ORIGIN", origin)
    else:
        monkeypatch.delenv("LAIKE_WEB_ORIGIN", raising=False)
    for path in ("nfc/DEMO", "store-qr/QR123", "group-buy/20", "nfc/%E6%B5%8B%E8%AF%95"):
        suffix = f"/c/{path}?from=scan&a=1&a=2&detail=x%2Fy"
        result = client.get(suffix, follow_redirects=False)
        assert result.status_code == 302
        assert result.headers["location"] == origin.rstrip("/") + "/#" + suffix
