"""FastAPI service. Long media jobs commit precharges before starting media work."""
import asyncio
import hashlib
import json
import logging
import os
import re
from contextlib import asynccontextmanager, nullcontext, suppress
from uuid import uuid4

from anyio import CapacityLimiter
from fastapi import FastAPI, Request
from fastapi.middleware.cors import CORSMiddleware
from fastapi.responses import JSONResponse, RedirectResponse
from fastapi.staticfiles import StaticFiles
from sqlalchemy.exc import IntegrityError
from sqlalchemy.orm import Session

from . import assets, billing, core, identity, live, matrix, organizations, overview
from . import customer_public, group_buy, group_buy_content, group_buy_distribution, group_buy_members, nfc, offline, store_qr
from . import ai_providers, creative, creative_catalog, digital_human, viral_clone, viral_graphic
from . import creative_pricing, creative_optimizer, creative_drafts
from . import group_buy_models, platform_settings, shop_design
from . import crm, geo, geo_bridge, geo_embed, map_leads, merchant_settings, moments_ad
from .api_schema import install_schema
from .privacy import install_filters
from .media_access import authorize, signed_links
from .core import BusinessError, Receipt, check_app, fail

install_filters()
log = logging.getLogger("laike")
REQUIRED = ("/credits/adjust", "/refund-simulate", "/matrix/generations", "/matrix/studio/generations", "/matrix/mashups",
            "/publish/immediate", "/publish/plans", "/live/config/ai-polish", "/live/voices/clone",
            "/customer/group-buy/orders", "/points/redeem", "/recharge", "/group-buy/videos/compose",
            "/group-buy/publish-tasks", "/customer/group-buy/cart-checkout", "/matrix/publish/quick", "/transcribe", "/graphic-draft")
MEDIA_JOBS = {"/api/v1/merchant/matrix/studio/generations", "/api/v1/merchant/matrix/generations", "/api/v1/merchant/matrix/mashups",
              "/api/v1/merchant/group-buy/videos/compose"}
PARSE_LINK = re.compile(r"/api/v1/merchant/viral-clone/studios/[^/]+/parse-link")
CREATIVE_MEDIA = re.compile(
    r"/api/v1/merchant/(?:creative/[^/]+/creations|viral-clone/studios/[^/]+/(?:enhance|transcribe|graphic-draft)"
    r"|(?:digital-human/projects|viral-clone/studios)/[^/]+/(?:voice|render))"
)
CREATIVE_PATHS = ("/api/v1/merchant/creative/", "/api/v1/merchant/digital-human/",
                  "/api/v1/merchant/viral-clone/", "/api/v1/admin/templates", "/api/v1/admin/ai-providers")
PUBLIC = {"/api/v1/health", "/api/v1/public/brand-config", "/api/v1/auth/login"}


def initialize():
    # Serialize first-time schema creation across workers. SQLite otherwise commits every DDL
    # statement separately. Keep the schema even when deployment credentials still need setup.
    with core.transaction() as db:
        core.Base.metadata.create_all(db.connection())
    with core.transaction() as db:
        creative_pricing.migrate(db)
        assets.migrate(db)
        matrix.migrate_history(db)
        offline.migrate(db)
        merchant_settings.migrate(db)
        map_leads.migrate(db)
        group_buy_models.migrate(db)
        group_buy_content.migrate(db)
        creative_catalog.migrate(db)
        viral_clone.migrate(db)
        ai_providers.initialize(db)
        platform_settings.initialize(db)
        demo_shops = identity.bootstrap(db)
        if db.get(matrix.MatrixPolicy, 1) is None:
            matrix.seed(db)
        if demo_shops:
            billing.seed(db, *demo_shops)
            live.seed(db, *demo_shops)
        else:
            billing.seed_catalog(db)
        creative_catalog.seed(db)
        for merchant in identity.demo_merchants(db):
            digital_human.seed(db, merchant)
            viral_clone.seed(db, merchant)
            group_buy_distribution.seed(db, merchant)
            group_buy.seed(db, merchant)
            group_buy_members.seed(db, merchant)
            group_buy_content.seed(db, merchant)
            store_qr.seed(db, merchant)
            nfc.seed(db, merchant)
            for module in (crm, map_leads, merchant_settings, moments_ad, geo):
                module.seed(db, merchant)
        matrix.recover_pending_tasks(db)


def execute_plans():
    with core.transaction() as db:
        matrix.recover_pending_tasks(db)
        matrix.run_due_plans(db)


async def scheduler():
    while True:
        try:
            await asyncio.to_thread(execute_plans)
        except Exception as exc:
            log.error("排期扫描失败 (%s)", type(exc).__name__)
        await asyncio.sleep(5)


@asynccontextmanager
async def lifespan(app):
    app.state.writer = asyncio.Lock()
    app.state.media_workers = CapacityLimiter(4)
    await asyncio.to_thread(initialize)
    worker = asyncio.create_task(scheduler()) if os.getenv("LAIKE_SCHEDULER", "1") == "1" else None
    try:
        yield
    finally:
        if worker:
            worker.cancel()
            with suppress(asyncio.CancelledError):
                await worker
        core.engine.dispose()


SHOP_READS_WITH_INIT = {"/api/v1/merchant/shop-design/config", "/api/v1/merchant/shop-design/miniapp-package.zip",
                        "/api/v1/merchant/shop-design/config-js"}
V5_INPUT_PATHS = ("/api/v1/admin/system-settings", "/api/v1/merchant/shop-design/",
                  "/api/v1/customer/group-buy/cart-checkout", "/api/v1/customer/group-buy/recharge",
                  customer_public.MEMBER_IDENTIFY)
POI_SEARCH = "/api/v1/merchant/map-leads/search-pois"


def needs_writer(method, path):
    if ai_providers.is_probe(path) or PARSE_LINK.fullmatch(path):
        return False
    # Only lazy shop reads may initialize a row. A remote POI search must never hold
    # the global writer lock while awaiting geocoding and up to four pages from the vendor.
    return (path in SHOP_READS_WITH_INIT or
            (method not in {"GET", "HEAD", "OPTIONS"} and path not in MEDIA_JOBS and path != POI_SEARCH))


def prepare(request, db, path, write):
    identity.reject_overlay(request)
    if request.method == "POST" and path.endswith("/refund-simulate"):
        billing.check_refund_environment()
    core.begin(db, write=needs_writer(request.method, path))
    user = None
    hook = path.endswith("/webhook/event") and not request.headers.get("authorization")
    if path.startswith("/media/"):
        user = authorize(db, request, path)
    elif path.startswith(customer_public.PREFIX):
        customer_public.identify(request, db)
    elif path not in PUBLIC and not path.startswith("/api/v1/device/") and not hook:
        user = identity.authenticate(db, request)
        parts = path.strip("/").split("/")
        role = parts[2] if len(parts) > 2 else ""
        if role in {"admin", "agent", "merchant"} and role != user.role:
            fail(10003)
        if role == "merchant" and len(parts) > 3:
            app_code = parts[3].replace("-", "_")
            if app_code == "creative" and len(parts) > 4 and parts[4] not in {"showcase", "video-models", "image-models", "llm-models", "drafts"}:
                creative_catalog.check_creative_app(db, user.merchant, parts[4])
            elif app_code == "shop_design":
                check_app(db, user.merchant, "group_buy")
            elif app_code in identity.CATALOG:
                check_app(db, user.merchant, app_code)
                if app_code == "map_leads" and path.endswith("/push-to-moments"):
                    check_app(db, user.merchant, "moments_ad")
        if path.startswith("/api/v1/agent/oem/") and user.agent.agent_type != "oem":
            fail(10003)
    request.state.actor = user
    request.state.db = db
    db.info["actor"] = user
    # Pure lookups must re-check current scope and must not persist credentials in receipts.
    cacheable = (write and not ai_providers.is_probe(path) and path not in {POI_SEARCH, customer_public.MEMBER_IDENTIFY}
                 and not path.endswith("/issue-code"))
    key = request.headers.get("x-idempotency-key", "").strip() if cacheable else ""
    if (not key and request.method == "POST" and path.endswith(REQUIRED)) or len(key) > 200:
        fail(40001, "请提供有效的 X-Idempotency-Key")
    if not key and request.method == "POST" and CREATIVE_MEDIA.fullmatch(path):
        # The portal sends a key. Direct callers may omit it for a fresh job.
        key = uuid4().hex
    db.info["idempotency_key"] = key
    if key and user and not path.startswith("/api/v1/auth/"):
        return str(user.id), key


async def fingerprint(request, path):
    raw = await request.body()
    content_type = request.headers.get("content-type", "")
    if "application/json" in content_type:
        try:
            raw = json.dumps(json.loads(raw), sort_keys=True, separators=(",", ":")).encode()
        except (ValueError, UnicodeError):
            fail(40001, "请求 JSON 格式无效")
    elif "multipart/form-data" in content_type:
        boundary = re.search(r'boundary="?([^";]+)', content_type)
        if boundary:
            raw = raw.replace(b"--" + boundary[1].encode(), b"--boundary")
    fields = [request.method.encode(), path.encode(), request.scope["query_string"], raw]
    return hashlib.sha256(b"\0".join(fields)).hexdigest()


def respond(request_id, data=None, *, code=0, message="ok", status=200):
    return JSONResponse({"code": code, "message": message, "request_id": request_id, "data": data},
                        status_code=status, headers={"X-Request-Id": request_id})


def replay(db, rid, payload, status):
    owner = db.info.get("actor")
    mid, sid = db.info.get("media_scene", (owner.merchant_id if owner else None, 0))
    data = signed_links(payload["data"], mid, sid)
    return respond(rid, data, code=payload["code"], message=payload["message"], status=status)


async def handle(request, call_next, db, path, rid):
    write = request.method not in {"GET", "HEAD", "OPTIONS"}
    slot = await asyncio.to_thread(prepare, request, db, path, write)
    customer_body = None
    if path.startswith(customer_public.PREFIX) and db.info["idempotency_key"]:
        slot, customer_body = await customer_public.receipt_slot(request, path, db.info["idempotency_key"])
    if slot:
        digest = await fingerprint(request, path)
        prior = core.prior_receipt(db, slot, digest)
        if prior:
            if customer_body is not None:
                await asyncio.to_thread(customer_public.check_replay, db, path, customer_body,
                                        prior.payload.get("data") or {})
            return replay(db, rid, prior.payload, prior.status), False
        if path in MEDIA_JOBS or (request.method == "POST" and CREATIVE_MEDIA.fullmatch(path)):
            # Creative jobs already hold the writer transaction. Matrix/group-buy probe
            # files before reacquiring it via begin_submission.
            db.info["submission"] = (slot, digest)
            if path in MEDIA_JOBS:
                db.rollback()
            slot = None
    commit = True
    try:
        result = await call_next(request)
        if result.status_code >= 400:
            status = result.status_code
            if status == 422 and path.startswith(CREATIVE_PATHS + V5_INPUT_PATHS):
                status = 400
            code = 40004 if status == 404 else 40001
            return respond(rid, code=code, status=status, message=core.ERRORS[code]), False
        if not result.headers.get("content-type", "").startswith("application/json"):
            result.headers["X-Content-Type-Options"] = "nosniff"
            return result, True
        data = json.loads(b"".join([chunk async for chunk in result.body_iterator]))
        payload, status = {"data": data, "code": 0, "message": "ok"}, result.status_code
    except BusinessError as exc:
        commit = exc.persist
        payload, status = {"data": exc.data, "code": exc.code, "message": exc.message}, exc.status
    if slot and commit:
        db.add(Receipt(owner=slot[0], key=slot[1], fingerprint=digest, payload=payload, status=status))
    return replay(db, rid, payload, status), commit


async def request_context(request: Request, call_next):
    path = request.url.path.rstrip("/")
    if not path.startswith(("/api/", "/media/")):
        return await call_next(request)
    rid = "req_" + uuid4().hex
    db = Session(core.engine, expire_on_commit=False)
    commit = False
    try:
        # Wait outside the executor, so a burst of writers cannot starve the committing worker.
        short_write = needs_writer(request.method, path)
        gate = request.app.state.writer if short_write else nullcontext()
        if request.method == "POST" and (CREATIVE_MEDIA.fullmatch(path) or PARSE_LINK.fullmatch(path)):
            gate = request.app.state.media_workers
        async with gate:
            try:
                response, commit = await handle(request, call_next, db, path, rid)
            finally:
                await asyncio.to_thread(core.finalize, db, commit)
        customer_public.set_cookie(request, db, response)
        geo_bridge.set_cookie(request, db, response)
        return response
    except BusinessError as exc:
        return respond(rid, exc.data, code=exc.code, message=exc.message, status=exc.status)
    except IntegrityError:
        return respond(rid, code=40009, message=core.ERRORS[40009], status=409)
    except Exception as exc:
        # Never echo vendor bodies, SQL parameters, secrets or validation inputs.
        log.error("请求 %s 处理失败 (%s)", rid, type(exc).__name__)
        return respond(rid, code=40001, message="服务器处理异常，请凭请求编号排查", status=500)


def create_app():
    service = FastAPI(title="来客营销伴侣", version="1.0", lifespan=lifespan)
    service.middleware("http")(request_context)
    service.add_middleware(
        CORSMiddleware,
        allow_origins=["http://127.0.0.1:5173", "http://localhost:5173", "http://127.0.0.1:8000"],
        allow_credentials=True, allow_methods=["*"], allow_headers=["*"], expose_headers=["X-Request-Id", "Content-Disposition"])

    @service.get("/c/{path:path}", include_in_schema=False)
    def customer_short_link(request: Request, path: str):
        origin = os.getenv("LAIKE_WEB_ORIGIN", "").strip().rstrip("/")
        # Keep encoded path components and repeated query parameters inside the H5 hash route.
        suffix = request.scope["raw_path"].decode("ascii")
        if request.scope["query_string"]:
            suffix += "?" + request.scope["query_string"].decode("ascii")
        return RedirectResponse(f"{origin}/#{suffix}", status_code=302)

    @service.get("/api/v1/health")
    def health():
        return {"status": "healthy", "time": core.stamp()}

    # FastAPI includes routers lazily. Resolve the short-deadline GEO probe before heavier workflows.
    for module in (identity, geo_bridge, geo_embed, organizations, overview, billing, assets, matrix, live,
                   group_buy, group_buy_members, shop_design, platform_settings,
                   group_buy_distribution, group_buy_content, store_qr, nfc, customer_public,
                   digital_human, viral_clone, viral_graphic, creative_catalog, creative, creative_optimizer, creative_drafts, ai_providers,
                   crm, map_leads, merchant_settings, moments_ad, geo):
        service.include_router(module.router)
    service.mount("/media", StaticFiles(directory=core.MEDIA), name="media")
    creative_catalog.SHOWCASE.mkdir(exist_ok=True, parents=True)
    service.mount("/showcase", creative_catalog.ShowcaseFiles(directory=creative_catalog.SHOWCASE), name="showcase")
    install_schema(service, PUBLIC, REQUIRED, customer_public.PREFIX)
    return service


app = create_app()
