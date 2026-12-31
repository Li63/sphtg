"""Organization management and scoped OEM configuration."""
import os
import re
from datetime import timedelta
from decimal import Decimal
from typing import Annotated, Literal

from fastapi import APIRouter, Depends, Header
from pydantic import BaseModel, Field, StrictBool, StrictInt, field_validator
from sqlalchemy import func, or_, select
from sqlalchemy.orm import Session

from . import billing
from .assets import oss_config
from .core import (IMAGE_GEN_APPS, IMAGE_GEN_GRANTS, MB, VIDEO_GEN_GRANTS, Actor, Agent, App, Merchant, Project,
                   User, actor, beijing, fail, money, now, page as paginate, parse_points, session)
from .identity import CATALOG, demo_mode, password_hash
from .live_studio.oss_storage import is_configured

router = APIRouter(prefix="/api/v1")
DB = Annotated[Session, Depends(session)]
Who = Annotated[Actor, Depends(actor)]
Limit = Annotated[StrictInt, Field(ge=0, le=2_147_483_647)]


class AccountInput(BaseModel):
    username: str | None = Field(None, max_length=100)
    name: str | None = Field(None, min_length=1, max_length=200)
    phone: str | None = Field(None, max_length=50)
    password: str | None = Field(None, max_length=512)
    status: Literal["active", "disabled"] | None = None

    @field_validator("username", "name", "phone", "password", mode="before")
    @classmethod
    def normalize(cls, value, info):
        if isinstance(value, str):
            if info.field_name == "password":
                return value if value.strip() else None
            return value.strip()
        return value


class AgentInput(AccountInput):
    agent_type: Literal["normal", "oem"] | None = None
    max_merchants: Limit | None = None
    total_storage_mb: Limit | None = None
    max_single_merchant_storage_mb: Limit | None = None
    allowed_app_codes: list[str] | None = None
    credit_balance: str | None = None
    brand_domain: str | None = None
    brand_name: str | None = None


class MerchantInput(AccountInput):
    owner_type: Literal["direct", "normal_agent", "oem_agent"] | None = None
    agent_id: int | None = Field(None, gt=0)
    allow_multi_login: StrictBool | None = None
    storage_limit_mb: Limit | None = None
    expires_at: str | None = None
    authorized_app_codes: list[str] | None = None


def account(db, form, role, previous):
    if not previous and not (form.username and form.password and form.name):
        fail(40001, "开户须填写账号、密码和名称")
    item = previous.user if previous else User(role=role)
    if form.username:
        item.username = form.username
    if "phone" in form.model_fields_set:
        item.phone = form.phone or None
    if form.password:
        item.password_hash = password_hash(form.password)
    if previous and (form.password or (form.status and form.status != previous.status)):
        item.version += 1
        item.login_until = None
    return item


def codes(values):
    # The platform app picker also lists priced services without standalone grants.
    if "video_gen" in values:
        if VIDEO_GEN_GRANTS.isdisjoint(values):
            fail(40001, "视频生成需同时授权短视频矩阵、视频号团购或 AI 探店视频中的任一应用")
        values = [code for code in values if code != "video_gen"]
    if not IMAGE_GEN_APPS.isdisjoint(values):
        if IMAGE_GEN_GRANTS.isdisjoint(values):
            fail(40001, "图片生成需同时授权电商详情页、视频号团购或短视频矩阵中的任一应用")
        values = [code for code in values if code not in IMAGE_GEN_APPS]
    if not set(values) <= CATALOG.keys():
        fail(40001, "未知的应用编码")
    return list(dict.fromkeys(values))


def domain(value):
    name = value.strip().lower().rstrip(".")
    if len(name) > 253 or not re.fullmatch(r"(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]*", name):
        fail(40001, "请输入有效的独立域名")
    return name


def shared(row):
    return {"id": row.id, "username": row.user.username, "phone": row.user.phone or "",
            "status": row.status, "name": row.name, "credit_balance": money(row.credit_balance)}


def agent_data(db, row):
    count, space = db.execute(select(func.count(), func.sum(Merchant.storage_limit_mb))
                              .where(Merchant.agent_id == row.id)).one()
    return {**shared(row), "agent_type": row.agent_type, "max_merchants": row.max_merchants,
            "used_merchants": count, "allocated_storage_mb": space or 0,
            "total_storage_mb": row.total_storage_mb,
            "max_single_merchant_storage_mb": row.max_single_merchant_storage_mb,
            "allowed_app_codes": row.allowed_app_codes, "brand_domain": row.brand_domain,
            "brand_name": row.brand.get("brand_name", "")}


def merchant_data(row):
    return {**shared(row), "owner_type": row.owner_type, "agent_id": row.agent_id,
            "allow_multi_login": row.allow_multi_login, "expires_at": row.expires_at,
            "storage_limit_mb": row.storage_limit_mb, "storage_used_bytes": row.used_bytes,
            "reserved_bytes": row.reserved_bytes, "authorized_app_codes": row.authorized_app_codes}


def quota(agent, shops):
    if len(shops) > agent.max_merchants:
        fail(30001)
    if sum(s.storage_limit_mb for s in shops) > agent.total_storage_mb or any(
            s.storage_limit_mb > agent.max_single_merchant_storage_mb for s in shops):
        fail(30002)
    if any(not set(s.authorized_app_codes).issubset(agent.allowed_app_codes) for s in shops):
        fail(20001, "客户授权超出代理获批应用")


def search(stmt, model, username, phone, keyword):
    query = stmt.join(User, model.user_id == User.id)
    if keyword:
        query = query.where(or_(*(field.contains(keyword, autoescape=True)
                                  for field in (model.name, User.username, User.phone))))
    if username:
        query = query.where(User.username == username)
    if phone:
        query = query.where(User.phone == phone)
    return query.order_by(model.id)


@router.get("/admin/agents")
def agents(db: DB, username: str = "", phone: str = "", keyword: str = "", page: int = 1, page_size: int = 20):
    rows = db.scalars(search(select(Agent), Agent, username, phone, keyword))
    return paginate([agent_data(db, row) for row in rows], page, page_size)


def save_agent(db, form, previous=None):
    user = account(db, form, "agent", previous)
    row = previous or Agent(user=user, agent_type="normal", max_merchants=50, total_storage_mb=51200,
                            max_single_merchant_storage_mb=10240, allowed_app_codes=[], brand={})
    shops = list(db.scalars(select(Merchant).filter_by(agent_id=row.id))) if previous else []
    if shops and form.agent_type and form.agent_type != row.agent_type:
        fail(40001, "已有下属商家，不能变更代理类型")
    for key in ("name", "status", "agent_type", "max_merchants", "total_storage_mb",
                "max_single_merchant_storage_mb"):
        if (value := getattr(form, key)) is not None:
            setattr(row, key, value)
    if form.allowed_app_codes is not None:
        row.allowed_app_codes = codes(form.allowed_app_codes)
    if form.credit_balance is not None:
        balance = parse_points(form.credit_balance)
        if balance < 0 or (previous and balance != row.credit_balance):
            fail(40001, "请通过算力调整接口修改余额")
    if row.agent_type == "oem":
        if form.brand_domain is not None:
            row.brand_domain = domain(form.brand_domain) if form.brand_domain else None
        if form.brand_name:
            row.brand = {**row.brand, "brand_name": form.brand_name}
    elif form.brand_domain or form.brand_name:
        fail(40001, "仅贴牌代理可以配置独立品牌")
    else:
        row.brand_domain, row.brand = None, {}
    quota(row, shops)
    db.add(row)
    db.flush()
    if not previous and form.credit_balance and balance:
        billing.adjust_agent(row.id, billing.Adjustment(delta_points=money(balance), reason="开户初始算力"),
                             db, db.info["actor"])
    return agent_data(db, row)


@router.post("/admin/agents")
def create_agent(form: AgentInput, db: DB):
    return save_agent(db, form)


@router.patch("/admin/agents/{id}")
def edit_agent(id: int, form: AgentInput, db: DB):
    row = db.get(Agent, id)
    if not row:
        fail(40004)
    return save_agent(db, form, row)


@router.get("/admin/merchants")
@router.get("/agent/merchants")
def merchants(db: DB, user: Who, username: str = "", phone: str = "", keyword: str = "",
              filter: str = "", expiring: bool = False, low_credit: bool = False,
              page: int = 1, page_size: int = 20):
    query = search(select(Merchant), Merchant, username, phone, keyword)
    if user.agent:
        query = query.where(Merchant.agent_id == user.agent_id)
    if expiring or filter == "expiring":
        query = query.where(Merchant.expires_at.between(now().isoformat(), (now() + timedelta(days=7)).isoformat()))
    if filter == "expired":
        query = query.where(Merchant.expires_at <= now().isoformat())
    if low_credit or filter == "low_credit":
        query = query.where(Merchant.credit_balance < parse_points(os.getenv("LAIKE_LOW_CREDIT_POINTS", "100.00")))
    return paginate([merchant_data(m) for m in db.scalars(query)], page, page_size)


def save_merchant(db, who, form, previous=None):
    if who.agent and ((previous and previous.agent_id != who.agent_id) or form.agent_id not in (None, who.agent_id)):
        fail(10003)
    parent_id = previous.agent_id if previous else None
    if who.agent:
        parent_id = who.agent_id
    elif "agent_id" in form.model_fields_set:
        parent_id = form.agent_id
    elif form.owner_type == "direct":
        parent_id = None
    parent = db.get(Agent, parent_id) if parent_id else None
    if parent_id and not parent:
        fail(40004)
    owner = parent.agent_type + "_agent" if parent else "direct"
    if form.owner_type and form.owner_type != owner:
        fail(10003 if who.agent else 40001, "商家归属与代理类型不符")
    if parent and parent.status != "active" and (not previous or previous.agent_id != parent.id):
        fail(10002)
    shops = list(db.scalars(select(Merchant).filter_by(agent_id=parent_id))) if parent else []
    user = account(db, form, "merchant", previous)
    row = previous or Merchant(user=user, storage_limit_mb=1024, used_bytes=0, reserved_bytes=0,
                               expires_at=(now() + timedelta(days=365)).isoformat(timespec="seconds"))
    row.owner_type, row.agent_id = owner, parent_id
    for key in ("name", "status", "allow_multi_login", "storage_limit_mb"):
        if (value := getattr(form, key)) is not None:
            setattr(row, key, value)
    if form.expires_at is not None:
        row.expires_at = beijing(form.expires_at).isoformat(timespec="seconds")
    if form.authorized_app_codes is not None:
        row.grant(codes(form.authorized_app_codes))
    if row.storage_limit_mb * MB < row.used_bytes + row.reserved_bytes:
        fail(20004)
    if parent:
        quota(parent, [s for s in shops if s.id != row.id] + [row])
    db.add(row)
    db.flush()
    return merchant_data(row)


@router.post("/admin/merchants")
@router.post("/agent/merchants")
def create_merchant(form: MerchantInput, db: DB, user: Who):
    return save_merchant(db, user, form)


@router.patch("/admin/merchants/{id}")
@router.patch("/agent/merchants/{id}")
def edit_merchant(id: int, form: MerchantInput, db: DB, user: Who):
    row = db.get(Merchant, id)
    if not row:
        fail(40004)
    return save_merchant(db, user, form, row)


class Brand(BaseModel):
    brand_name: str = "来客营销伴侣"
    domain: str = "localhost"
    icp_no: str = ""
    login_title: str = "企业营销增长伴侣工作台"
    brand_logo_url: str = ""
    login_logo_url: str = ""
    favicon_url: str = ""
    login_banner_url: str = ""
    login_bg_url: str = ""
    bg_opacity: float = Field(default=0.15, ge=0, le=1)
    portal_hint: str = "merchant"


def brand_data(agent):
    return {**Brand().model_dump(), **agent.brand, "domain": agent.brand_domain or ""}


@router.get("/public/brand-config")
def brand(db: DB, host: str = "", x_brand_host: str = Header("localhost")):
    host = (host or x_brand_host).split(":")[0].strip().lower().rstrip(".")
    row = db.scalar(select(Agent).filter_by(agent_type="oem", brand_domain=host, status="active"))
    config = brand_data(row) if row else Brand().model_dump()
    return {**config, "demo_mode": demo_mode()}


@router.get("/agent/oem/brand")
def get_brand(user: Who):
    return brand_data(user.agent)


@router.put("/agent/oem/brand")
def save_brand(form: Brand, user: Who, db: DB):
    patch = form.model_dump(exclude_unset=True)
    if "domain" in patch:
        user.agent.brand_domain = domain(patch.pop("domain"))
    user.agent.brand = {**user.agent.brand, **patch}
    db.flush()
    return brand_data(user.agent)


class Settings(BaseModel):
    service_source: Literal["platform", "oem_own"] | None = None
    bailian_api_key: str = ""
    api_key: str = ""
    bailian_region: str | None = None
    region: str | None = None
    bailian_workspace_id: str | None = None
    workspace_id: str | None = None
    oss_access_key_secret: str = ""
    oss_access_key_id: str = ""
    oss_region: str | None = None
    oss_endpoint: str | None = None
    oss_bucket: str | None = None
    oss_enabled: StrictBool | None = None
    ice_enabled: StrictBool | None = None

    def merge(self, existing, *, oem=False):
        updated = dict(existing)
        for key, value in self.model_dump(exclude_unset=True, exclude_none=True).items():
            key = key.removeprefix("bailian_")
            if oem and key.startswith(("oss_", "ice_")):
                fail(10003, "平台公共服务由总后台维护")
            if not oem and key == "service_source":
                continue
            if key in {"api_key", "oss_access_key_id", "oss_access_key_secret"}:
                value = value.strip()
                if not value or "*" in value:
                    continue
            if key == "workspace_id" and value and not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}", value):
                fail(40001, "百炼业务空间标识不正确")
            if key == "region" and value not in {"cn-beijing", "ap-southeast-1"}:
                fail(40001, "不支持该百炼地域")
            updated[key] = value
        return updated


class AppPatch(BaseModel):
    display_name: str | None = Field(default=None, min_length=1)
    description: str | None = None
    billable: StrictBool | None = None
    service_config: Settings | None = None


def dependencies(db):
    oss = oss_config(db)
    oss["oss_enabled"] = db.get(App, "matrix").service_config.get("oss_enabled", True)
    return {"oss_status": "configured" if is_configured(oss) else "unconfigured",
            "ice_status": "configured" if db.get(App, "matrix").service_config.get("ice_enabled") else "local_ffmpeg"}


def safe_settings(db, config, platform=False):
    present = bool(config.get("api_key") or (platform and
                   (os.getenv("BAILIAN_API_KEY") or os.getenv("DASHSCOPE_API_KEY"))))
    return {"key_configured": present, "bailian_api_key_masked": "******" if present else "",
            "bailian_status": "configured" if present else "mock",
            "bailian_region": config.get("region", "cn-beijing"),
            "bailian_workspace_id": config.get("workspace_id", ""), **dependencies(db)}


def app_data(db, row):
    phase = {"live": "P0", "matrix": "P0", "group_buy": "P1", "store_qr": "P1", "nfc": "P1"}
    return {"app_code": row.app_code, "display_name": row.display_name, "description": row.description,
            "billable": row.billable, "phase": phase.get(row.app_code, "预留"),
            "service_config": safe_settings(db, row.service_config, platform=True),
            "service_note": "按规格计费" if row.billable else "仅需应用授权，无计价行"}


@router.get("/admin/apps")
def apps(db: DB, page: int = 1, page_size: int = 20):
    rows = db.scalars(select(App).order_by(App.position))
    return paginate([app_data(db, row) for row in rows], page, page_size)


@router.patch("/admin/apps/{app_code}")
def edit_app(app_code: str, form: AppPatch, db: DB):
    row = db.get(App, app_code)
    if not row:
        fail(40004)
    if form.billable is not None and form.billable != row.billable:
        fail(40001, "应用计价属性由一期应用清单确定")
    if form.display_name:
        row.display_name = form.display_name
    if form.description is not None:
        row.description = form.description
    if form.service_config:
        row.service_config = form.service_config.merge(row.service_config)
    return app_data(db, row)


def project_data(db, agent, code):
    row = db.get(Project, (agent.id, code))
    cfg = row.config if row else {}
    return {"app_code": code, "app_name": db.get(App, code).display_name,
            "service_source": cfg.get("service_source", "platform"), **safe_settings(db, cfg)}


@router.get("/agent/oem/project-configs")
def projects(db: DB, user: Who, page: int = 1, page_size: int = 20):
    return paginate([project_data(db, user.agent, code) for code in user.agent.allowed_app_codes], page, page_size)


@router.put("/agent/oem/project-configs/{app_code}")
def save_project(app_code: str, form: Settings, user: Who, db: DB):
    if app_code not in user.agent.allowed_app_codes:
        fail(20001)
    row = db.get(Project, (user.agent_id, app_code))
    if not row:
        row = Project(agent_id=user.agent_id, app_code=app_code, config={})
        db.add(row)
    old = row.config
    merged = form.merge(old, oem=True)
    key = (merged.get("api_key") or "").strip()
    if merged.get("service_source") == "oem_own" and (not key or "*" in key):
        fail(40001, "切换自有百炼接口前请先配置有效的百炼 API Key")
    row.config = merged
    billing.log_change(db, user.agent_id, app_code, {
        "type": "service_source", "old_value": old.get("service_source", "platform"),
        "new_value": row.config.get("service_source", "platform"),
        "changed_fields": sorted(k for k, v in row.config.items() if old.get(k) != v),
    })
    db.flush()
    return project_data(db, user.agent, app_code)
