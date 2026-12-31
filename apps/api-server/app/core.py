"""Shared request context, tenant models, exact point storage and transaction boundaries."""
from __future__ import annotations

import os
import re
from contextlib import contextmanager
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
from decimal import Decimal, ROUND_HALF_UP
from pathlib import Path
from typing import TYPE_CHECKING, NoReturn

from fastapi import Request
from sqlalchemy import JSON, BigInteger, ForeignKey, Numeric, TypeDecorator, create_engine, event, text
from sqlalchemy.orm import DeclarativeBase, Mapped, Session, mapped_column, relationship

if TYPE_CHECKING:
    from .merchant_settings import Staff

BJ = timezone(timedelta(hours=8))
DATA = Path(os.environ.get("LAIKE_DATA_DIR", Path(__file__).resolve().parents[1] / "data"))
MEDIA = DATA / "media"
MEDIA.mkdir(exist_ok=True, parents=True)
MB = 1024 * 1024


def now():
    return datetime.now(BJ)


def stamp():
    return now().isoformat(timespec="seconds")


def beijing(value: str) -> datetime:
    try:
        dt = datetime.fromisoformat(value)
    except (TypeError, ValueError):
        fail(40001, "时间格式无效")
    return dt.astimezone(BJ) if dt.tzinfo else dt.replace(tzinfo=BJ)


ERRORS = {
    10001: "未登录或令牌失效", 10002: "账号已停用或登录受限", 10003: "无权访问",
    20001: "应用未授权", 20002: "商家账号已过期", 20003: "算力余额不足",
    20004: "素材存储空间不足", 20005: "该模型规格尚未定价",
    30001: "代理客户数量配额不足", 30002: "超过代理总空间或单客户空间上限",
    40001: "参数或业务状态无效", 40004: "资源不存在", 40009: "幂等冲突或记录已存在",
}


class BusinessError(Exception):
    def __init__(self, code: int, message="", data=None, *, persist=False):
        self.code, self.message = code, message or ERRORS[code]
        self.data, self.persist = data, persist
        self.status = {10001: 401, 10002: 403, 10003: 403, 20001: 403, 20002: 403,
                       40004: 404, 40009: 409}.get(code, 400)
        super().__init__(self.message)


def fail(code: int, message="", data=None, *, persist=False) -> NoReturn:
    raise BusinessError(code, message, data, persist=persist)


def page(items, page=1, page_size=20):
    if page < 1 or not 1 <= page_size <= 1000:
        fail(40001, "分页参数超出范围")
    start = (page - 1) * page_size
    return {"items": items[start:start + page_size], "page": page, "page_size": page_size, "total": len(items)}


def parse_points(value):
    if isinstance(value, float) or not re.fullmatch(r"[+-]?[0-9]{1,16}(?:\.[0-9]{1,2})?", str(value)):
        fail(40001, "算力须为至多两位小数的十进制数")
    return Decimal(value).quantize(Decimal("0.01"))


def money(value):
    return format(Decimal(value or 0).quantize(Decimal("0.01"), rounding=ROUND_HALF_UP), "f")


class Points(TypeDecorator):
    """Store hundredths in SQLite so NUMERIC affinity cannot round money via binary floats."""
    impl = Numeric(18, 2)
    cache_ok = True

    def load_dialect_impl(self, dialect):
        return dialect.type_descriptor(BigInteger() if dialect.name == "sqlite" else Numeric(18, 2))

    def process_bind_param(self, value, dialect):
        if value is None:
            return None
        points = parse_points(value)
        return int(points * 100) if dialect.name == "sqlite" else points

    def process_result_value(self, value, dialect):
        if value is None:
            return None
        return Decimal(value).scaleb(-2) if dialect.name == "sqlite" else value


class Base(DeclarativeBase):
    pass


class User(Base):
    __tablename__ = "users"
    id: Mapped[int] = mapped_column(primary_key=True)
    username: Mapped[str] = mapped_column(unique=True)
    password_hash: Mapped[str]
    role: Mapped[str]
    phone: Mapped[str | None] = mapped_column(unique=True)
    version: Mapped[int] = mapped_column(default=1)
    login_until: Mapped[str | None]
    enabled: Mapped[bool] = mapped_column(default=True)


class Organization:
    id: Mapped[int] = mapped_column(primary_key=True)
    user_id: Mapped[int] = mapped_column(ForeignKey("users.id"), unique=True)
    name: Mapped[str]
    status: Mapped[str] = mapped_column(default="active")
    credit_balance: Mapped[Decimal] = mapped_column(Points(), default=Decimal("0.00"))


class Agent(Organization, Base):
    __tablename__ = "agents"
    user: Mapped[User] = relationship(lazy="selectin")
    agent_type: Mapped[str]
    max_merchants: Mapped[int]
    total_storage_mb: Mapped[int]
    max_single_merchant_storage_mb: Mapped[int]
    allowed_app_codes: Mapped[list] = mapped_column(JSON)
    brand_domain: Mapped[str | None] = mapped_column(unique=True)
    brand: Mapped[dict] = mapped_column(JSON, default=dict)


class Grant(Base):
    __tablename__ = "merchant_app_grants"
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), primary_key=True)
    app_code: Mapped[str] = mapped_column(ForeignKey("apps.app_code"), primary_key=True)
    position: Mapped[int]


class Merchant(Organization, Base):
    __tablename__ = "merchants"
    user: Mapped[User] = relationship(lazy="selectin")
    agent_id: Mapped[int | None] = mapped_column(ForeignKey("agents.id"), index=True)
    owner_type: Mapped[str]
    allow_multi_login: Mapped[bool] = mapped_column(default=True)
    storage_limit_mb: Mapped[int]
    used_bytes: Mapped[int] = mapped_column(BigInteger, default=0)
    reserved_bytes: Mapped[int] = mapped_column(BigInteger, default=0)
    expires_at: Mapped[str]
    onboarding_completed: Mapped[bool] = mapped_column(default=False)
    grants: Mapped[list[Grant]] = relationship(lazy="selectin", cascade="all, delete-orphan", order_by=Grant.position)

    @property
    def authorized_app_codes(self):
        return [item.app_code for item in self.grants]

    def grant(self, codes):
        old = {x.app_code: x for x in self.grants}
        rows = []
        for i, code in enumerate(codes):
            row = old.get(code) or Grant(app_code=code)
            row.position = i
            rows.append(row)
        self.grants = rows


class App(Base):
    __tablename__ = "apps"
    app_code: Mapped[str] = mapped_column(primary_key=True)
    position: Mapped[int]
    display_name: Mapped[str]
    description: Mapped[str]
    billable: Mapped[bool]
    service_config: Mapped[dict] = mapped_column(JSON, default=dict)


class Project(Base):
    __tablename__ = "agent_project_configs"
    agent_id: Mapped[int] = mapped_column(ForeignKey("agents.id"), primary_key=True)
    app_code: Mapped[str] = mapped_column(ForeignKey("apps.app_code"), primary_key=True)
    config: Mapped[dict] = mapped_column(JSON, default=dict)


class Audit(Base):
    __tablename__ = "impersonation_audit_logs"
    id: Mapped[int] = mapped_column(primary_key=True)
    operator_id: Mapped[int] = mapped_column(ForeignKey("users.id"))
    target_type: Mapped[str]
    target_id: Mapped[int]
    reason: Mapped[str]
    created_at: Mapped[str] = mapped_column(default=stamp)


class Receipt(Base):
    __tablename__ = "idempotency_receipts"
    owner: Mapped[str] = mapped_column(primary_key=True)
    key: Mapped[str] = mapped_column(primary_key=True)
    fingerprint: Mapped[str]
    payload: Mapped[dict] = mapped_column(JSON)
    status: Mapped[int]
    created_at: Mapped[str] = mapped_column(default=stamp)


def prior_receipt(db, slot, fingerprint):
    prior = db.get(Receipt, slot)
    if prior and prior.fingerprint != fingerprint:
        data = prior.payload.get("data")
        task_id = data.get("task_id") if isinstance(data, dict) else None
        fail(40009, data={"task_id": task_id} if task_id else None)
    return prior


@dataclass
class Actor:
    account: User
    agent: Agent | None = None
    merchant: Merchant | None = None
    impersonated_by: int | None = None
    staff: Staff | None = None

    def require_permission(self, permission):
        if self.staff and permission not in self.staff.permissions:
            fail(10003, "员工无此操作权限")

    @property
    def role(self):
        return self.account.role

    @property
    def id(self):
        return self.account.id

    @property
    def agent_id(self):
        return self.agent.id if self.agent else (self.merchant.agent_id if self.merchant else None)

    @property
    def merchant_id(self):
        return self.merchant.id if self.merchant else None


def actor(request: Request) -> Actor:
    if not request.state.actor:
        fail(10001)
    return request.state.actor


def session(request: Request) -> Session:
    return request.state.db


IMAGE_GEN_APPS = frozenset({"product_image", "promo_image"})
IMAGE_GEN_GRANTS = frozenset({"ecom_detail", "group_buy", "matrix"})
CREATIVE_APPS = frozenset({"digital_human", "viral_clone", "shop_review", "short_drama", "ecom_detail",
                           "video_gen"}) | IMAGE_GEN_APPS
VIDEO_GEN_GRANTS = frozenset({"matrix", "group_buy", "shop_review"})


def check_app(db, merchant, app_code):
    if not merchant:
        fail(40004)
    parent = db.get(Agent, merchant.agent_id) if merchant.agent_id else None
    if merchant.status != "active" or (parent and parent.status != "active"):
        fail(10002)
    # Shared generation capabilities need the same underlying grant at both levels.
    grants = set(merchant.authorized_app_codes)
    if parent:
        grants.intersection_update(parent.allowed_app_codes)
    if app_code in IMAGE_GEN_APPS:
        allowed = not grants.isdisjoint(IMAGE_GEN_GRANTS)
    elif app_code == "video_gen":
        allowed = not grants.isdisjoint(VIDEO_GEN_GRANTS)
    else:
        allowed = app_code in grants
    if not allowed:
        fail(10003 if app_code in CREATIVE_APPS else 20001)
    if beijing(merchant.expires_at) <= now():
        fail(20002)


def project_config(db, merchant, app_code):
    if merchant.owner_type == "oem_agent":
        record = db.get(Project, (merchant.agent_id, app_code))
        if record and record.config.get("service_source") == "oem_own":
            cfg = {"workspace_id": "", "region": "cn-beijing", **record.config}
            key = (cfg.get("api_key") or "").strip()
            if not key or "*" in key or os.getenv("LAIKE_OFFLINE") == "1":
                # Legacy incomplete projects stay offline: never fall through to a paid platform key.
                return {**cfg, "service_source": "platform", "api_key": ""}
            return {**cfg, "api_key": key}
    settings = db.get(App, app_code).service_config
    return {"service_source": "platform",
            "api_key": settings.get("api_key") or os.getenv("BAILIAN_API_KEY") or os.getenv("DASHSCOPE_API_KEY", ""),
            "region": settings.get("region") or os.getenv("BAILIAN_REGION", "cn-beijing"),
            "workspace_id": settings.get("workspace_id") or os.getenv("BAILIAN_WORKSPACE_ID", "")}


def make_engine(url):
    url = re.sub(r"^postgres(?:ql)?://", "postgresql+psycopg://", url)
    if url.startswith("sqlite"):
        result = create_engine(url, hide_parameters=True, connect_args={"check_same_thread": False, "timeout": 120})
        @event.listens_for(result, "connect")
        def sqlite_setup(conn, _):
            conn.execute("PRAGMA foreign_keys=ON")
    else:
        result = create_engine(url, hide_parameters=True, pool_pre_ping=True)
    return result


engine = make_engine(os.getenv("DATABASE_URL") or f"sqlite:///{DATA / 'laike.db'}")


def begin(db, write=True):
    # Acquire a writer slot before reading balances, quotas and duplicate request keys.
    if write and db.bind.dialect.name == "sqlite":
        db.execute(text("BEGIN IMMEDIATE"))
    elif write and db.bind.dialect.name == "postgresql":
        db.execute(text("SELECT pg_advisory_xact_lock(1835102821)"))


def finalize(db, success):
    try:
        if success:
            db.commit()
        else:
            db.rollback()
    except Exception:
        success = False
        raise
    finally:
        db.close()
        for path in db.info.get("delete_on_commit" if success else "delete_on_rollback", []):
            path.unlink(missing_ok=True)


@contextmanager
def transaction():
    db = Session(engine, expire_on_commit=False)
    try:
        begin(db)
        yield db
    except BaseException as exc:
        finalize(db, isinstance(exc, BusinessError) and exc.persist)
        raise
    else:
        finalize(db, True)
