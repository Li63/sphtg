"""Platform/OEM GEO configuration, bounded discovery and an iframe-only session."""
import asyncio
from dataclasses import dataclass
from datetime import timedelta
from typing import Literal
from urllib.parse import urlsplit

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


def target(db, merchant):
    scope = merchant.agent_id if merchant.owner_type == "oem_agent" else 0
    row = config(db, scope)
    return Target(row.server_url, row.mode, f"{row.tenant_prefix}{merchant.id}", merchant.id)


async def probe(url):
    """The bundled Go server redirects / to /portal/ and may not implement /healthz."""
    try:
        async with asyncio.timeout(PROBE_TIMEOUT):
            async with httpx.AsyncClient(timeout=PROBE_TIMEOUT, trust_env=False) as client:
                for suffix in ("/healthz", "/"):
                    async with client.stream("GET", url + suffix) as result:
                        if 200 <= result.status_code < 400:
                            return True
                        if result.status_code not in (404, 405):
                            break
    except (httpx.HTTPError, httpx.InvalidURL, TimeoutError, OSError):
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
             "mid": who.merchant_id, "app": app}, identity.SECRET, algorithm="HS256")
    entry = ({"embed_portal_url": "/geo-embed/portal"} if app == "geo" else
             {"embed_station_group_url": "/geo-embed/portal/#/station-group-publish"})
    return {"online": not who.impersonated_by and await probe(upstream.url),
            "mode": upstream.mode, "server_url": upstream.url,
            "tenant_code": upstream.tenant, **entry}


@router.get("/merchant/geo/bridge-status")
async def geo_status(db: DB, who: Principal, request: Request):
    return await status(db, who, request, "geo")


@router.get("/merchant/geo-city/bridge-status")
async def city_status(db: DB, who: Principal, request: Request):
    return await status(db, who, request, "geo_city")


def check_route(db, merchant, request, app):
    # The two workspaces share a shell and login. Native data routes have separate grants.
    path = "/" + request.path_params.get("path", "").strip("/")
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
        if request.headers.get("authorization"):
            who = identity.authenticate(db, request)
            if not who.merchant or who.impersonated_by:
                fail(10003)
            app = "geo" if "geo" in who.merchant.authorized_app_codes else "geo_city"
        elif ticket := request.cookies.get(COOKIE):
            try:
                claims = jwt.decode(ticket, identity.SECRET, algorithms=["HS256"], issuer=ISSUER,
                                    options={"require": ["exp", "sub", "mid", "ver", "app"]})
                account = db.get(core.User, int(claims["sub"]))
            except (jwt.InvalidTokenError, ValueError, TypeError):
                fail(10001)
            if not account or account.version != claims["ver"] or account.role != "merchant":
                fail(10001)
            who = identity.principal(db, account)
            if who.merchant_id != claims["mid"]:
                fail(10003)
            app = claims["app"]
        else:
            return None, config(db, 0).server_url
        check_route(db, who.merchant, request, app)
        return target(db, who.merchant), None
