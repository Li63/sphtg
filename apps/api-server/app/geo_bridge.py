"""Platform/OEM GEO configuration, bounded discovery and an iframe-only session."""
import asyncio
import hashlib
import os
import socket
from dataclasses import dataclass, field
from datetime import timedelta
from ipaddress import ip_address
from typing import Literal
from urllib.parse import unquote, urljoin, urlsplit

import httpx
import jwt
from fastapi import APIRouter, Request
from pydantic import Field, field_validator
from sqlalchemy.orm import Mapped, Session, mapped_column

from . import core, identity
from .core import Base, check_app, fail
from .offline import DB, Input, Principal

router = APIRouter(prefix="/api/v1", tags=["GEO 服务桥接"])
DEFAULT_URL = "http://127.0.0.1:8200"
COOKIE = "laike_geo_session"
ISSUER = "laike-geo-embed"
PROBE_TIMEOUT = 0.8


class GeoBridge(Base):
    __tablename__ = "geo_bridge_configs"
    # The platform owns scope 0. Only OEM agents can own a positive scope.
    scope: Mapped[int] = mapped_column(primary_key=True, autoincrement=False)
    server_url: Mapped[str]
    mode: Mapped[str]
    tenant_prefix: Mapped[str]
    bridge_secret: Mapped[str] = mapped_column(default="")


class BridgeInput(Input):
    server_url: str = Field(max_length=2048)
    mode: Literal["embedded_live", "builtin_demo"]
    tenant_prefix: str = Field(pattern=r"^[a-zA-Z0-9_.-]{0,80}$")
    bridge_secret: str | None = Field(default=None, max_length=1024)

    @field_validator("server_url")
    @classmethod
    def server_address(cls, value):
        try:
            url = urlsplit(value)
            if (url.scheme not in ("http", "https") or not url.hostname or url.username is not None
                    or url.port == 0 or any(c in value for c in "\\?#") or any(c.isspace() for c in value)):
                raise ValueError("请填写不含账号、查询参数及片段的 HTTP(S) 服务地址")
            return str(httpx.URL(value)).rstrip("/")
        except (httpx.InvalidURL, UnicodeError) as exc:
            raise ValueError("GEO 服务地址无效") from exc


def checked_address(value):
    """Check the original host and every answer, including settings saved before this policy."""
    try:
        url = urlsplit(BridgeInput.server_address(value))
        host = url.hostname
        # A base URL is a deployment prefix, never an application or management endpoint.
        segments = unquote(url.path).casefold().split("/")
        if {"mcp", "admin", "agent", "install", "api", "portal", ".."}.intersection(segments):
            raise ValueError("GEO 服务地址不能包含受限路由")
        trusted = {item.strip().lower() for item in os.getenv("LAIKE_GEO_ALLOWED_HOSTS", "").split(",")}
        if host not in {"127.0.0.1", "localhost"} | trusted:
            raise ValueError("未授权的 GEO 主机")
        try:
            addresses = [ip_address(host)]
        except ValueError:
            answers = socket.getaddrinfo(host, url.port, type=socket.SOCK_STREAM)
            addresses = [ip_address(item[4][0]) for item in answers]
        if not addresses:
            raise ValueError("GEO 地址无法解析")
        for ip in addresses:
            ip = getattr(ip, "ipv4_mapped", None) or ip
            if ip.is_link_local or ip.is_multicast or ip.is_unspecified or ip.is_reserved:
                if str(ip) != "::1":
                    raise ValueError("不允许的 GEO 地址")
            if host == "localhost":
                if str(ip) not in {"127.0.0.1", "::1"}:
                    raise ValueError("localhost 必须是本机地址")
            elif not ip.is_global and str(ip) != host and str(ip) not in trusted:
                raise ValueError("内网地址须由平台显式授权")
        # Prefer IPv4 when the bundled service only listens on 127.0.0.1.
        return str(min(addresses, key=lambda ip: ip.version))
    except (OSError, ValueError, UnicodeError) as exc:
        raise ValueError("GEO 上游未通过平台白名单或地址校验") from exc


class PinnedTransport(httpx.AsyncHTTPTransport):
    """Connect to the verified IP without a second DNS lookup, keeping Host and TLS verification."""
    def __init__(self, address):
        super().__init__(trust_env=False)
        self.address = address

    async def handle_async_request(self, request):
        pinned = httpx.Request(request.method, request.url.copy_with(host=self.address),
                               headers=request.headers, stream=request.stream,
                               extensions={**request.extensions, "sni_hostname": request.url.host})
        return await super().handle_async_request(pinned)


def local_redirect(response, base_url):
    root = urlsplit(base_url)
    location = urlsplit(urljoin(str(response.request.url), response.headers["location"]))
    if ((location.scheme, location.netloc) != (root.scheme, root.netloc)
            or "\\" in location.path):
        raise ValueError("禁止向外部地址重定向")
    return location


def config(db, scope):
    if scope and (row := db.get(GeoBridge, scope)):
        return row
    return db.get(GeoBridge, 0) or GeoBridge(
        scope=0, server_url=DEFAULT_URL, mode="embedded_live", tenant_prefix="laike_merchant_", bridge_secret="")


def public_config(row):
    key = row.bridge_secret
    return {"server_url": row.server_url, "mode": row.mode, "tenant_prefix": row.tenant_prefix,
            "bridge_secret_masked": ("****" + (key[-4:] if len(key) > 4 else "")) if key else ""}


@router.get("/admin/geo-bridge/config")
@router.get("/agent/oem/geo-bridge/config")
def get_config(db: DB, who: Principal):
    return public_config(config(db, who.agent_id or 0))


@router.put("/admin/geo-bridge/config")
@router.put("/agent/oem/geo-bridge/config")
def save_config(body: BridgeInput, db: DB, who: Principal):
    try:
        checked_address(body.server_url)
    except ValueError as exc:
        fail(40001, str(exc))
    scope = who.agent_id or 0
    row = db.get(GeoBridge, scope)
    if not row:
        row = GeoBridge(scope=scope, bridge_secret="")
        db.add(row)
    row.server_url, row.mode, row.tenant_prefix = body.server_url, body.mode, body.tenant_prefix
    if body.bridge_secret and "****" not in body.bridge_secret:
        row.bridge_secret = body.bridge_secret
    return public_config(row)


@dataclass(frozen=True)
class Target:
    url: str
    mode: str
    tenant: str
    merchant_id: int
    bridge_secret: str = field(repr=False)


def target(db, merchant):
    scope = merchant.agent_id if merchant.owner_type == "oem_agent" else 0
    row = config(db, scope)
    return Target(row.server_url, row.mode, f"{row.tenant_prefix}{merchant.id}", merchant.id, row.bridge_secret)


async def probe(url):
    """The bundled Go server redirects / to /portal/ and may not implement /healthz."""
    try:
        async with asyncio.timeout(PROBE_TIMEOUT):
            address = await asyncio.to_thread(checked_address, url)
            async with httpx.AsyncClient(transport=PinnedTransport(address), timeout=PROBE_TIMEOUT,
                                         trust_env=False, follow_redirects=False) as client:
                for suffix in ("/healthz", "/"):
                    async with client.stream("GET", url + suffix) as result:
                        if result.is_redirect and "location" in result.headers:
                            local_redirect(result, url)
                        if 200 <= result.status_code < 400:
                            return True
                        if result.status_code not in (404, 405):
                            break
    except (httpx.HTTPError, httpx.InvalidURL, TimeoutError, OSError, ValueError):
        pass
    return False


def set_cookie(request, db, response):
    if response.status_code == 200 and (
        request.url.path.rstrip("/") in {"/api/v1/auth/login", "/api/v1/auth/impersonate"}
        or db.info.get("clear_geo_session")
    ):
        response.delete_cookie(COOKIE, path="/geo-embed")
    elif token := db.info.get("geo_session"):
        response.set_cookie(COOKIE, token, path="/geo-embed", httponly=True, samesite="strict",
                            secure=request.url.scheme == "https")
        response.headers["Cache-Control"] = "private, no-store"


async def status(db, who, request, app):
    upstream = target(db, who.merchant)
    if who.impersonated_by:
        db.info["clear_geo_session"] = True
    else:
        # Browsers cannot attach the portal's Authorization header to iframe navigation.
        # Bind a separate, short-lived ticket to this session, never copy its bearer to GEO.
        auth = request.headers["authorization"].partition(" ")[2].strip()
        try:
            signed = jwt.decode(auth, identity.SECRET, algorithms=["HS256"], issuer="laike")
        except jwt.InvalidTokenError:
            fail(10001)
        deadline = min(signed["exp"], int((core.now() + timedelta(hours=1)).timestamp()))
        db.info["geo_session"] = jwt.encode(
            {"iss": ISSUER, "sub": str(who.id), "ver": who.account.version, "exp": deadline,
             "mid": who.merchant_id, "app": app, "sid": hashlib.sha256(auth.encode()).hexdigest()},
            identity.SECRET, algorithm="HS256")
    entry = ({"embed_portal_url": "/geo-embed/portal"} if app == "geo" else
             {"embed_station_group_url": "/geo-embed/portal/#/station-group-publish"})
    return {"online": not who.impersonated_by and await probe(upstream.url),
            "mode": upstream.mode, "server_url": upstream.url,
            "sso_mode": "signed_headers" if upstream.bridge_secret else "tenant_header_only",
            "crm_sync_scope": "local_geo_leads", "tenant_code": upstream.tenant, **entry}


@router.get("/merchant/geo/bridge-status")
async def geo_status(db: DB, who: Principal, request: Request):
    return await status(db, who, request, "geo")


@router.get("/merchant/geo-city/bridge-status")
async def city_status(db: DB, who: Principal, request: Request):
    return await status(db, who, request, "geo_city")


def check_route(db, merchant, request, app):
    # The two workspaces share a shell and login. Native data routes have separate grants.
    path = "/" + request.path_params.get("path", "").strip("/")
    if "mcp" in unquote(path).casefold().split("/"):
        fail(10003, "禁止通过 GEO 代理调用 MCP")
    if path.startswith(("/admin", "/agent", "/install", "/api/v1/admin", "/api/v1/agent",
                        "/api/v1/public/admin", "/api/v1/public/agent")):
        fail(10003)
    if path.startswith("/api/v1/install") and not (
            request.method == "GET" and path == "/api/v1/install/status"):
        fail(10003)
    if path.startswith(("/api/v1/portal/station-group", "/portal/station-group")):
        app = "geo_city"
    elif path.startswith("/api/v1/portal/") and not (
            request.method in {"GET", "HEAD"} and path in {"/api/v1/portal/me", "/api/v1/portal/prompts"}):
        app = "geo"
    check_app(db, merchant, app)


def resolve_embed(request):
    """Revalidate each iframe request and release the DB connection before HTTP I/O."""
    with Session(core.engine) as db:
        auth = request.headers.get("authorization")
        ticket = request.cookies.get(COOKIE)
        if ticket:
            try:
                claims = jwt.decode(ticket, identity.SECRET, algorithms=["HS256"], issuer=ISSUER,
                                    options={"require": ["exp", "sub", "mid", "ver", "app", "sid"]})
                account = db.get(core.User, int(claims["sub"]))
            except (jwt.InvalidTokenError, ValueError, TypeError):
                fail(10001)
            if not account or account.version != claims["ver"] or account.role != "merchant":
                fail(10001)
            if auth:
                bearer = auth.partition(" ")[2].strip()
                if hashlib.sha256(bearer.encode()).hexdigest() != claims["sid"]:
                    fail(10001)
                who = identity.authenticate(db, request)
            else:
                who = identity.principal(db, account)
            if who.merchant_id != claims["mid"] or who.id != account.id or who.impersonated_by:
                fail(10001)
            app = claims["app"]
        elif auth:
            who = identity.authenticate(db, request)
            if not who.merchant or who.impersonated_by:
                fail(10003)
            app = "geo" if "geo" in who.merchant.authorized_app_codes else "geo_city"
        elif "x-laike-merchant-id" in request.headers:
            fail(10001)
        else:
            return None, config(db, 0).server_url
        supplied = request.headers.get("x-laike-merchant-id")
        if supplied is not None and supplied != str(who.merchant_id):
            fail(10001)
        check_route(db, who.merchant, request, app)
        return target(db, who.merchant), None
