"""Portal authentication, signed short-lived impersonations and development fixtures."""
from __future__ import annotations

import hashlib
import hmac
import os
import re
import secrets
from datetime import timedelta
from typing import Annotated, Literal

import jwt
from fastapi import APIRouter, Depends, Request
from pydantic import BaseModel, Field
from sqlalchemy import select
from sqlalchemy.orm import Session

from .core import Actor, Agent, App, Audit, Merchant, User, actor, beijing, fail, now, parse_points, session

router = APIRouter(prefix="/api/v1")
DB = Annotated[Session, Depends(session)]
Principal = Annotated[Actor, Depends(actor)]

CATALOG = {
    "matrix": "短视频矩阵", "live": "实景无人直播", "store_qr": "视频号爆店码",
    "nfc": "NFC 碰一碰", "digital_human": "AI 数字人克隆", "crm": "CRM 系统",
    "viral_clone": "一键追爆", "moments_ad": "朋友圈广告", "geo": "GEO 优化系统",
    "geo_city": "GEO 城市分站", "group_buy": "视频号团购", "shop_review": "AI 探店视频",
    "short_drama": "AI 短剧带货", "ecom_detail": "AI 电商详情页", "map_leads": "地图获客",
}
SECRET = os.getenv("LAIKE_JWT_SECRET") or secrets.token_hex(32)


def password_hash(password, salt=None):
    if not password or not password.strip():
        fail(40001, "密码不能为空")
    salt = salt or secrets.token_hex(16)
    digest = hashlib.pbkdf2_hmac("sha256", password.encode(), bytes.fromhex(salt), 310000)
    return salt + "$" + digest.hex()


def principal(db, user, operator=None):
    if not user.enabled:
        fail(10001)
    who = Actor(user, impersonated_by=operator)
    if user.role == "merchant":
        who.merchant = db.scalar(select(Merchant).filter_by(user_id=user.id))
        if not who.merchant:
            from .merchant_settings import Staff
            who.staff = db.scalar(select(Staff).filter_by(user_id=user.id))
            if not who.staff or not who.staff.enabled:
                fail(10001)
            who.merchant = db.get(Merchant, who.staff.merchant_id)
        if not who.merchant or who.merchant.status != "active":
            fail(10002)
        if who.merchant.agent_id and db.get(Agent, who.merchant.agent_id).status != "active":
            fail(10002)
    elif user.role == "agent":
        who.agent = db.scalar(select(Agent).filter_by(user_id=user.id))
        if not who.agent or who.agent.status != "active":
            fail(10002)
    return who


OVERLAY_PREFIX = "overlay."


def reject_overlay(request: Request):
    """The observer capability is accepted exclusively by the live subtitle socket."""
    bearer = request.headers.get("authorization", "").partition(" ")[2].strip()
    tokens = (bearer, request.headers.get("x-webhook-token", ""),
              request.query_params.get("token", ""), request.query_params.get("overlay_token", ""))
    if any(value.startswith(OVERLAY_PREFIX) for value in tokens):
        fail(10003, "字幕令牌仅允许连接字幕屏")


def _staff_access(who, request):
    """Limit the new staff credential before idempotent replay or dispatch."""
    path = request.url.path.rstrip("/")
    if path in {"/api/v1/auth/me", "/api/v1/auth/logout"}:
        return
    if request.method == "POST":
        if path in {"/api/v1/merchant/group-buy/verify/voucher", "/api/v1/merchant/group-buy/verify/booking"}:
            return who.require_permission("verify")
        if re.fullmatch(r"/api/v1/merchant/group-buy/members/[0-9]+/issue-code", path):
            return who.require_permission("verify")
        if re.fullmatch(r"/api/v1/merchant/moments-ad/ads/[0-9]+/(?:approve|reject)", path):
            return who.require_permission("approve")
    if request.method in {"GET", "HEAD"} and path.startswith("/api/v1/merchant/") and not path.endswith("/bridge-status"):
        return who.require_permission("export" if path.endswith(("/export", "/export-csv", "/miniapp-package.zip", "/config-js")) else "view")
    fail(10003, "该操作须由商家主账号执行")


def authenticate(db, request: Request):
    scheme, _, token = request.headers.get("authorization", "").partition(" ")
    if scheme.lower() != "bearer":
        fail(10001)
    try:
        payload = jwt.decode(token, SECRET, algorithms=["HS256"], issuer="laike",
                             options={"require": ["exp", "sub", "ver", "iss"]})
        uid = int(payload["sub"])
    except (jwt.InvalidTokenError, ValueError, TypeError):
        fail(10001)
    user = db.get(User, uid)
    if not user:
        fail(10001)
    who = principal(db, user, payload.get("operator"))
    if user.version != payload["ver"]:
        fail(10001)
    if who.staff:
        if payload.get("staff_id") != who.staff.id:
            fail(10001)
        _staff_access(who, request)
    if who.impersonated_by:
        original = db.get(User, who.impersonated_by)
        if not original or original.version != payload.get("operator_ver"):
            fail(10001)
        source = principal(db, original)
        if source.role != "admin" and (source.role != "agent" or not who.merchant or
                                       who.merchant.agent_id != source.agent_id):
            fail(10003)
        if request.method not in ("GET", "HEAD"):
            fail(10003, "代查身份只允许查看数据")
    tenant = request.headers.get("x-tenant-id")
    if tenant and tenant != str(who.merchant_id):
        fail(10003)
    return who


def profile(who):
    target = who.merchant or who.agent
    data = {"id": who.id, "username": who.account.username, "role": who.role,
            "display_name": target.name if target else "平台超级管理员",
            "read_only": bool(who.impersonated_by), "impersonated_by": who.impersonated_by,
            "warning": "正在以只读模式代查" if who.impersonated_by else ""}
    if who.agent:
        data.update(agent_type=who.agent.agent_type, agent_id=who.agent_id,
                    permissions=who.agent.allowed_app_codes)
    elif who.merchant:
        data.update(merchant_id=who.merchant_id, agent_id=who.agent_id,
                    permissions=who.merchant.authorized_app_codes)
    else:
        data["permissions"] = ["*"]
    if who.staff:
        data.update(staff_id=who.staff.id, display_name=who.staff.name,
                    staff_permissions=who.staff.permissions, store_scope=who.staff.store_scope)
    return data


def issue(who, operator=None):
    expiry = now() + (timedelta(minutes=15) if operator else timedelta(hours=12))
    claims = {"sub": str(who.id), "ver": who.account.version, "iss": "laike",
              "jti": secrets.token_hex(16), "exp": expiry}
    if who.staff:
        claims["staff_id"] = who.staff.id
    if operator:
        claims.update(operator=operator.id, operator_ver=operator.account.version)
    else:
        who.account.login_until = expiry.isoformat()
    return {"access_token": jwt.encode(claims, SECRET, algorithm="HS256"),
            "token_type": "bearer", "user": profile(who)}


class Login(BaseModel):
    username: str = Field(min_length=1, max_length=100)
    password: str = Field(min_length=1, max_length=512)
    portal: Literal["admin", "agent", "merchant"] | None = None


DEMO_ALIASES = {
    "admin": "admin",
    "agent": "agent_normal",
    "oem": "agent_oem",
    "shop": "coffee_direct",
    "user": "coffee_direct",
    "shop2": "window_oem",
}
DEMO_USERS = {"admin", "agent_normal", "agent_oem", "coffee_direct", "window_oem"}


@router.post("/auth/login")
def login(body: Login, db: DB):
    raw_name = body.username.strip()
    lookup_name = DEMO_ALIASES.get(raw_name, raw_name) if demo_mode() else raw_name
    account = db.scalar(select(User).filter_by(username=lookup_name))
    demo_simple_ok = bool(
        demo_mode() and account and account.username in DEMO_USERS and body.password.strip() == "123456"
    )
    if not account or not body.password.strip() or (
        not demo_simple_ok and not hmac.compare_digest(
            account.password_hash, password_hash(body.password, account.password_hash.split("$")[0])
        )
    ):
        fail(10001, "账号或密码不正确")
    if body.portal and body.portal != account.role:
        fail(10003, "登录端与账号不匹配")
    who = principal(db, account)
    if who.merchant and not who.merchant.allow_multi_login and account.login_until and beijing(account.login_until) > now():
        fail(10002, "当前账号已有有效会话")
    return issue(who)


@router.post("/auth/logout")
def logout(db: DB, user: Principal):
    # Clear this browser's bridge ticket without invalidating independent multi-login sessions.
    db.info["clear_geo_session"] = True
    return {"logged_out": True}


@router.get("/auth/me")
def me(user: Principal):
    return profile(user)


class Impersonate(BaseModel):
    target_type: Literal["agent", "merchant"]
    target_id: int = Field(gt=0)
    reason: str = Field(min_length=1, max_length=500)


@router.post("/auth/impersonate")
def impersonate(body: Impersonate, db: DB, user: Principal):
    if user.role == "merchant" or (user.role == "agent" and body.target_type != "merchant"):
        fail(10003)
    if not body.reason.strip():
        fail(40001, "请填写代查原因")
    target = db.get(Agent if body.target_type == "agent" else Merchant, body.target_id)
    if not target:
        fail(40004)
    if user.agent and target.agent_id != user.agent_id:
        fail(10003)
    db.add(Audit(operator_id=user.id, **body.model_dump()))
    return issue(principal(db, target.user, user.id), user)


DEMO_PASSWORDS = {
    "admin": "Admin@123456", "agent_normal": "Agent@123456", "agent_oem": "Agent@123456",
    "coffee_direct": "Merchant@123456", "window_oem": "Merchant@123456",
}


def demo_mode():
    environment = os.getenv("LAIKE_ENV", "dev").strip().lower()
    return environment in {"dev", "development", "test", "local"} and os.getenv(
        "LAIKE_SEED_DEMO", "1").strip().lower() in {"1", "true", "yes", "on"}


def bootstrap(db):
    """Only an empty development database can receive public demonstration identities."""
    demo = demo_mode()
    existing = db.scalar(select(User.id).limit(1)) is not None
    if not demo:
        # Refuse to expose known passwords if a development database is reused in production.
        for user in db.scalars(select(User).where(User.username.in_(DEMO_PASSWORDS))):
            known = password_hash(DEMO_PASSWORDS[user.username], user.password_hash.split("$")[0])
            if hmac.compare_digest(user.password_hash, known):
                raise RuntimeError("检测到公开演示凭据，请更换演示密码或使用独立生产数据库")
        if not db.scalar(select(User.id).filter_by(role="admin").limit(1)):
            secret = os.getenv("LAIKE_BOOTSTRAP_ADMIN_PASSWORD", "")
            if not secret.strip() or secret.strip() in DEMO_PASSWORDS.values() or len(secret) > 512:
                raise RuntimeError("请设置独立的 LAIKE_BOOTSTRAP_ADMIN_PASSWORD 后初始化管理员")
            db.add(User(username="admin", role="admin", password_hash=password_hash(secret)))

    installed = set(db.scalars(select(App.app_code)))
    # Template and pricing records need app keys, but grants come from existing apps.
    services = {**CATALOG, "video_gen": "AI 视频生成", "product_image": "产品图生成", "promo_image": "宣传图生成"}
    for index, (code, label) in enumerate(services.items(), 1):
        if code not in installed:
            db.add(App(app_code=code, display_name=label, description=label, position=index,
                       billable=code not in {"store_qr", "crm"}))
    if demo and not existing:
        db.info["seeding"] = True
        return seed(db)


def demo_merchants(db):
    """Upgrade only the named demo identities, never infer eligibility from an empty grant list."""
    if not demo_mode():
        return []
    codes = list(CATALOG)
    for agent in db.scalars(select(Agent).join(User).where(
            User.role == "agent", User.username.in_(("agent_normal", "agent_oem")))):
        if agent.allowed_app_codes != codes:
            agent.allowed_app_codes = codes
    shops = list(db.scalars(select(Merchant).join(User).where(
        User.role == "merchant", User.username.in_(("coffee_direct", "window_oem"))).order_by(Merchant.id)))
    for shop in shops:
        if shop.authorized_app_codes != codes:
            shop.grant(codes)
    db.flush()
    return shops


def seed(db):
    if not demo_mode():
        raise RuntimeError("当前环境禁止初始化演示账号")
    db.add(User(username="admin", role="admin", password_hash=password_hash(DEMO_PASSWORDS["admin"])))
    for kind, label in (("normal", "渠道服务商"), ("oem", "品牌贴牌商")):
        u = User(username=f"agent_{kind}", role="agent", password_hash=password_hash(DEMO_PASSWORDS[f"agent_{kind}"]))
        agent = Agent(user=u, name=label, agent_type=kind, max_merchants=50, total_storage_mb=51200,
                      max_single_merchant_storage_mb=10240, allowed_app_codes=list(CATALOG),
                      credit_balance=parse_points("50000.00"))
        if kind == "oem":
            agent.brand_domain = "brand.demo.local"
            agent.brand = {"brand_name": "星火增长云", "login_title": "星火增长云"}
        db.add(agent)
        db.flush()
    shops = []
    for name, title, balance in (
        ("coffee_direct", "拾光咖啡（直属演示店）", "10000"),
        ("window_oem", "静界门窗展厅（贴牌代理店）", "8000"),
    ):
        u = User(username=name, role="merchant", password_hash=password_hash(DEMO_PASSWORDS[name]))
        shop = Merchant(user=u, name=title, storage_limit_mb=5120, credit_balance=parse_points(balance),
                        owner_type="direct" if not shops else "oem_agent", agent_id=agent.id if shops else None,
                        expires_at=(now() + timedelta(days=365)).isoformat(timespec="seconds"))
        shop.grant(list(CATALOG))
        db.add(shop)
        db.flush()
        shops.append(shop)
    return shops
