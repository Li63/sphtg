"""Account binding, publication inventory, planning and the offline dispatch adapter."""
from base64 import b64encode
from collections import Counter
from datetime import datetime, time, timedelta
from hashlib import sha256
from secrets import token_bytes
import subprocess
from typing import Annotated, Literal
from uuid import uuid4

from fastapi import APIRouter, Depends
from pydantic import AliasChoices, BaseModel, ConfigDict, Field, StrictBool
from sqlalchemy import select
from sqlalchemy.orm import Session

from .assets import get_asset, reference
from .billing_queries import history_agent_id
from .core import Actor, BusinessError, Merchant, actor, beijing, check_app, fail, now, page as paginate, session, stamp
from .matrix_models import (
    Account, AccountGroup, Binding, ItemGroup, MatrixPolicy, PublishItem, PublishPlan, PublishRecord,
)
from .matrix_schedule import BJ, assign, schedule
from .media_tools import resolve_binary

router = APIRouter()
DB = Annotated[Session, Depends(session)]
User = Annotated[Actor, Depends(actor)]
Id = Annotated[int, Field(strict=True, gt=0)]
Name = Annotated[str, Field(min_length=1, max_length=100)]
Platform = Literal["douyin", "kuaishou", "channels", "xiaohongshu", "bilibili"]
Status = Literal["success", "failed", "pending_verify", "cancelled_before_submit", "queued_browser_rpa"]
Clock = Annotated[str, Field(pattern=r"^([01]\d|2[0-3]):[0-5]\d$")]


class Form(BaseModel):
    model_config = ConfigDict(str_strip_whitespace=True, extra="forbid")


class GroupIn(Form):
    name: Name


class GroupDelete(Form):
    id: Id | None = None
    group_id: Id | None = None


class AccountEdit(Form):
    group_id: Id | None = None
    remark: str = Field("", max_length=300)


class BrowserSession(Form):
    auth_mode: Literal["demo", "browser_cookie"] = "browser_cookie"
    browser_profile_name: str = Field("", max_length=200)
    cookie_text: str = Field("", max_length=262144, repr=False)
    clear_cookie: StrictBool = False


class BindIn(AccountEdit):
    platform: Platform


class ConfirmIn(AccountEdit):
    qr_id: Name = Field(validation_alias=AliasChoices("qr_id", "qr_ticket"))
    platform: Platform | None = None
    nickname: Name | None = None


class ItemIn(Form):
    group_id: Id | None = None
    media_type: Literal["video", "image_set"]
    asset_ids: list[Id] = Field(min_length=1)
    platforms: list[Platform] = Field(min_length=1)
    title: str = Field(min_length=1, max_length=30)
    description: str = ""
    hashtags: list[str] = Field(default_factory=list)


class QuickPublish(Form):
    asset_id: Id | None = None
    asset_ids: list[Id] = Field(default_factory=list, max_length=12)
    title: str = Field(min_length=1, max_length=500)
    description: str = Field("", max_length=8000)
    hashtags: list[Name] = Field(default_factory=list, max_length=100)
    account_ids: list[Id] = Field(min_length=1, max_length=20)
    publish_mode: Literal["demo", "browser_rpa"] = "demo"
    poi_id: Id | None = None
    product_id: Id | None = None
    external_video_url: str = Field("", max_length=2048)


class Selection(Form):
    account_select_mode: Literal["accounts", "group"]
    account_ids: list[Id] | None = None
    account_group_id: Id | None = None
    item_group_id: Id
    allow_reuse: StrictBool = False


class Preview(Selection):
    publish_mode: Literal["plan", "immediate"] = "plan"
    name: Name | None = None
    schedule_type: Literal["daily", "weekdays", "once"] | None = None
    weekdays: list[Annotated[int, Field(strict=True, ge=1, le=7)]] | None = None
    time_window_start: Clock | None = None
    time_window_end: Clock | None = None
    run_at: datetime | None = None
    daily_target: Id | None = None
    total_target: Id | None = None


class Immediate(Preview):
    publish_mode: Literal["immediate"] = "immediate"
    simulate_pending_account_id: Id | None = None
    simulate_pending_verify: StrictBool = False


class PlanIn(Preview):
    publish_mode: Literal["plan"] = "plan"
    name: Name
    schedule_type: Literal["daily", "weekdays", "once"]
    daily_target: Id
    total_target: Id


def owned(db, model, merchant_id, key):
    row = db.get(model, key) if key else None
    if not row or row.merchant_id != merchant_id:
        fail(40004)
    return row


def add(db, row):
    db.add(row)
    db.flush()
    return row


def group_data(row):
    return {"id": row.id, "name": row.name, "created_at": row.created_at}


def groups(db, model, mid, page, page_size):
    rows = db.scalars(select(model).where(model.merchant_id == mid).order_by(model.id))
    return paginate([group_data(g) for g in rows], page, page_size)


def create_group(db, model, mid, name):
    if db.scalar(select(model.id).where(model.merchant_id == mid, model.name == name)):
        fail(40009, "同名分组已存在")
    return group_data(add(db, model(merchant_id=mid, name=name)))


@router.get("/account-groups")
def account_groups(db: DB, user: User, page: int = 1, page_size: int = 20):
    return groups(db, AccountGroup, user.merchant_id, page, page_size)


@router.post("/account-groups")
def create_account_group(body: GroupIn, db: DB, user: User):
    return create_group(db, AccountGroup, user.merchant_id, body.name)


@router.delete("/account-groups")
@router.delete("/account-groups/{id}", include_in_schema=False)
def delete_account_group(db: DB, user: User, id: int | None = None, group_id: int | None = None,
                         body: GroupDelete | None = None):
    key = id or group_id or (body and (body.id or body.group_id))
    if not key:
        fail(40001, "请指定分组")
    group = owned(db, AccountGroup, user.merchant_id, key)
    for account in db.scalars(select(Account).where(
        Account.merchant_id == user.merchant_id, Account.group_id == key,
    )):
        account.group_id = None
    db.flush()
    db.delete(group)
    return {"id": key, "deleted": True}


@router.get("/publish-item-groups")
def item_groups(db: DB, user: User, page: int = 1, page_size: int = 20):
    return groups(db, ItemGroup, user.merchant_id, page, page_size)


@router.post("/publish-item-groups")
def create_item_group(body: GroupIn, db: DB, user: User):
    return create_group(db, ItemGroup, user.merchant_id, body.name)


def account_data(row):
    return {"id": row.id, "platform": row.platform, "group_id": row.group_id,
            "nickname": row.nickname, "remark": row.remark, "status": row.status,
            "created_at": row.created_at, "provider": "mock", "auth_status": row.status,
            "account_uid": f"mock-{row.platform}-{row.id}",
            "auth_mode": row.auth_mode, "browser_profile_name": row.browser_profile_name,
            "cookie_status": row.cookie_status, "cookie_updated_at": row.cookie_updated_at,
            "has_cookie": row.has_cookie}


def qr_image(ticket):
    # Pure Python QR encoder: no FFmpeg filters or native image libraries required.
    import qrcode
    from qrcode.image.svg import SvgPathFillImage

    qr = qrcode.QRCode(box_size=10, border=4)
    qr.add_data(ticket)
    qr.make(fit=True)
    svg = qr.make_image(image_factory=SvgPathFillImage).to_string()
    return "data:image/svg+xml;base64," + b64encode(svg).decode()


@router.post("/accounts/qr")
def bind_qr(body: BindIn, db: DB, user: User):
    if body.group_id:
        owned(db, AccountGroup, user.merchant_id, body.group_id)
    ticket = add(db, Binding(merchant_id=user.merchant_id, qr_id=uuid4().hex,
                             expires_at=(now() + timedelta(minutes=5)).isoformat(), **body.model_dump()))
    image = qr_image(ticket.qr_id)
    return {"qr_id": ticket.qr_id, "qr_ticket": ticket.qr_id, "qr_url": image, "qr_image_url": image,
            "expires_at": ticket.expires_at, "platform": ticket.platform, "provider": "mock"}


@router.post("/accounts/bind-confirm")
def bind_confirm(body: ConfirmIn, db: DB, user: User):
    mid = user.merchant_id
    ticket = db.scalar(select(Binding).where(
        Binding.merchant_id == mid, Binding.qr_id == body.qr_id
    ).with_for_update())
    if not ticket:
        fail(40004, "未找到扫码请求")
    if body.platform and body.platform != ticket.platform:
        fail(40001, "平台与扫码请求不一致")
    if "group_id" in body.model_fields_set and body.group_id != ticket.group_id:
        fail(40001, "账号组与扫码请求不一致，请重新获取二维码")
    if ticket.account_id:
        return account_data(owned(db, Account, mid, ticket.account_id))
    if datetime.fromisoformat(ticket.expires_at) <= now():
        fail(40001, "二维码已过期，请重新扫码")
    if ticket.group_id:
        owned(db, AccountGroup, mid, ticket.group_id)
    account = add(db, Account(merchant_id=mid, platform=ticket.platform, group_id=ticket.group_id,
                              nickname=body.nickname or f"演示账号 {ticket.qr_id[:6]}", remark=ticket.remark))
    ticket.account_id = account.id
    return account_data(account)


@router.get("/accounts")
def accounts(db: DB, user: User, group_id: int | None = None, keyword: str = "",
             page: int = 1, page_size: int = 20):
    stmt = select(Account).where(Account.merchant_id == user.merchant_id, Account.status != "unbound")
    if group_id is not None:
        stmt = stmt.where(Account.group_id == (group_id or None))
    rows = db.scalars(stmt.order_by(Account.id))
    return paginate([account_data(a) for a in rows
                     if keyword.lower() in f"{a.nickname} {a.remark} {a.id}".lower()], page, page_size)


def bound(db, mid, key, *, lock=False):
    account = db.get(Account, key, with_for_update=lock)
    if not account or account.merchant_id != mid or account.status == "unbound":
        fail(40004)
    return account


@router.patch("/accounts/{id}")
def edit_account(id: int, body: AccountEdit, db: DB, user: User):
    row = bound(db, user.merchant_id, id)
    if body.group_id:
        owned(db, AccountGroup, user.merchant_id, body.group_id)
    for field, value in body.model_dump(exclude_unset=True).items():
        setattr(row, field, value)
    return account_data(row)


@router.post("/accounts/{id}/check")
def check_account(id: int, db: DB, user: User):
    row = bound(db, user.merchant_id, id)
    return {**account_data(row), "authorized": row.status == "active"}


def clear_session(row):
    row.cookie_blob = ""
    row.cookie_status = "unbound"
    row.cookie_updated_at = None


@router.put("/accounts/{account_id}/browser-session")
def browser_session(account_id: int, body: BrowserSession, db: DB, user: User):
    row = bound(db, user.merchant_id, account_id, lock=True)
    row.auth_mode = body.auth_mode
    if "browser_profile_name" in body.model_fields_set:
        row.browser_profile_name = body.browser_profile_name
    if body.clear_cookie:
        clear_session(row)
    elif body.cookie_text:
        # This queue is simulation-only. Persist a salted fingerprint, never a
        # replayable credential. A future live adapter will require reauthorization.
        salt = token_bytes(16)
        row.cookie_blob = "sha256:" + salt.hex() + ":" + sha256(salt + body.cookie_text.encode()).hexdigest()
        row.cookie_status = "saved"
        row.cookie_updated_at = stamp()
    return account_data(row)


@router.delete("/accounts/{id}")
def unbind_account(id: int, db: DB, user: User):
    db.scalar(select(Merchant.id).where(Merchant.id == user.merchant_id).with_for_update())
    row = bound(db, user.merchant_id, id, lock=True)
    active = db.scalars(select(PublishPlan).where(
        PublishPlan.merchant_id == user.merchant_id, PublishPlan.next_run_at.is_not(None)
    ))
    if any(slot["account_id"] == id for plan in active for slot in plan.schedule_json[plan.completed_count:]):
        fail(40001, "此账号仍有未执行的发布计划，暂不能解绑")
    row.group_id = None
    row.status = "unbound"
    row.auth_mode = "demo"
    row.browser_profile_name = ""
    clear_session(row)
    return account_data(row)


def item_data(row, limits):
    tags, warnings = {}, []
    for platform in row.platforms:
        limit = limits.get(platform)
        tags[platform] = row.hashtags[:limit]
        if len(tags[platform]) < len(row.hashtags):
            warnings.append({"platform": platform, "limit": limit, "message": f"仅保留前 {limit} 个话题"})
    return {"id": row.id, "group_id": row.group_id, "media_type": row.media_type,
            "asset_ids": row.asset_ids, "platforms": row.platforms, "title": row.title,
            "description": row.description, "hashtags": row.hashtags, "platform_hashtags": tags,
            "warnings": warnings,
            "hashtag_warnings": [f"{w['platform']} {w['message']}" for w in warnings],
            "used_count": row.used_count, "reserved_count": row.reserved_count,
            "created_at": row.created_at}


def ensure_media(db, mid, key, expected):
    asset = get_asset(db, mid, key)
    if asset.media_type != expected:
        fail(40001, "所选素材类型与请求不匹配")
    return asset


@router.post("/publish-items")
def create_item(body: ItemIn, db: DB, user: User):
    mid = user.merchant_id
    if body.group_id:
        owned(db, ItemGroup, mid, body.group_id)
    if body.media_type == "video" and len(body.asset_ids) != 1:
        fail(40001, "单条视频发布素材只能选择一段成片")
    if len(set(body.asset_ids)) != len(body.asset_ids):
        fail(40001, "请勿重复选择同一原文件")
    for key in body.asset_ids:
        ensure_media(db, mid, key, "image" if body.media_type == "image_set" else "video")
    item = register_item(db, mid, **body.model_dump())
    return item_data(item, db.get(MatrixPolicy, 1).hashtag_limits)


def register_item(db, mid, *, platforms, hashtags, asset_ids, **fields):
    clean = (tag.strip() for text in hashtags for tag in text.split("#"))
    item = add(db, PublishItem(merchant_id=mid, asset_ids=asset_ids, platforms=list(dict.fromkeys(platforms)),
                               hashtags=list(dict.fromkeys(t for t in clean if t)), **fields))
    for key in asset_ids:
        reference(db, mid, key, "publish_item", item.id)
    return item


@router.get("/publish-items")
def items(db: DB, user: User, keyword: str = "", group_id: int | None = None,
          unused_only: bool = False, page: int = 1, page_size: int = 20):
    stmt = select(PublishItem).where(PublishItem.merchant_id == user.merchant_id)
    if group_id is not None:
        stmt = stmt.where(PublishItem.group_id == (group_id or None))
    if unused_only:
        stmt = stmt.where(PublishItem.used_count == 0, PublishItem.reserved_count == 0)
    limits = db.get(MatrixPolicy, 1).hashtag_limits
    rows = db.scalars(stmt.order_by(PublishItem.id.desc()))
    return paginate([item_data(item, limits) for item in rows
                     if keyword.casefold() in (item.title + " " + item.description).casefold()], page, page_size)


def selected_accounts(db, mid, ids, policy):
    if not ids or len(set(ids)) != len(ids) or len(ids) > policy.max_accounts:
        fail(40001, f"请逐个选择 1 至 {policy.max_accounts} 个不同的账号")
    query = select(Account).where(Account.merchant_id == mid, Account.id.in_(ids), Account.status != "unbound")
    rows = {row.id: row for row in db.scalars(query.order_by(Account.id).with_for_update())}
    if len(rows) != len(ids):
        fail(40004)
    if any(row.status != "active" for row in rows.values()):
        fail(40001, "存在需重新授权的账号")
    return [rows[key] for key in ids]


def select_accounts(db, mid, body, policy):
    if body.account_select_mode == "group":
        if not body.account_group_id or body.account_ids:
            fail(40001, "请选择一个账号组")
        owned(db, AccountGroup, mid, body.account_group_id)
        members = list(db.scalars(select(Account).where(
            Account.merchant_id == mid, Account.group_id == body.account_group_id,
            Account.status != "unbound",
        ).order_by(Account.id).limit(policy.max_accounts + 1)))
    else:
        if body.account_group_id:
            fail(40001, "请勿同时指定账号和账号组")
        return selected_accounts(db, mid, body.account_ids, policy)
    if not members or len(members) > policy.max_accounts:
        fail(40001, f"请选择 1 至 {policy.max_accounts} 个账号")
    if any(a.status != "active" for a in members):
        fail(40001, "存在需重新授权的账号")
    return members


def prepare(db, mid, body, *, reserve=False):
    policy = db.get(MatrixPolicy, 1)
    if reserve:
        # Serialize competing reservations by merchant even on multiple PostgreSQL workers.
        db.scalar(select(Merchant.id).where(Merchant.id == mid).with_for_update())
    members = select_accounts(db, mid, body, policy)
    owned(db, ItemGroup, mid, body.item_group_id)
    stmt = select(PublishItem).where(
        PublishItem.merchant_id == mid, PublishItem.group_id == body.item_group_id
    )
    if not body.allow_reuse:
        stmt = stmt.where(PublishItem.used_count == 0, PublishItem.reserved_count == 0)
    inventory = list(db.scalars(stmt.order_by(PublishItem.id)))
    times = [None] * len(members)
    if body.publish_mode == "plan" and (
        body.schedule_type or body.daily_target or body.total_target
    ):
        total = body.total_target or body.daily_target or len(members)
        daily = body.daily_target or total
        if total > policy.max_total:
            fail(40001, f"计划总数最多为 {policy.max_total} 条")
        try:
            times = schedule(now(), body.schedule_type or "daily", body.weekdays or [],
                             body.time_window_start, body.time_window_end, body.run_at, daily, total)
        except ValueError as exc:
            fail(40001, str(exc))
    # Index the candidates first. Only materialize the full payloads selected for this plan.
    owners = [members[i % len(members)] for i in range(len(times))]
    picks = assign([a.platform for a in owners], [{"platforms": x.platforms} for x in inventory],
                   body.allow_reuse)
    matches, missing, stock = [], [], {}
    for i, (account, pick, at) in enumerate(zip(owners, picks, times)):
        item = inventory[pick] if pick is not None else None
        slot = {"account_id": account.id, "platform": account.platform, "nickname": account.nickname,
                "scheduled_at": at.isoformat() if at else None, "item_id": item.id if item else None,
                "title": item.title if item else None}
        slot.update(account_nickname=account.nickname, item_title=slot["title"])
        if item:
            stock[item.id] = item
        else:
            missing.append({"account_id": account.id, "slot_index": i,
                            "message": "缺少适用发布素材，请检查平台、分组和已用或预占状态"})
        matches.append(slot)
    preview = {"matched_count": len(matches) - len(missing), "matches": matches, "warnings": missing,
               "missing_count": len(missing), "account_count": len(members)}
    preview["assignments"] = [slot for slot in matches if slot["item_id"] is not None]
    preview["warning"] = f"缺少 {len(missing)} 条可用发布素材，请检查分组、平台和预占情况" if missing else ""
    if reserve and missing:
        fail(40001, "可用发布素材不足，请补充或允许复用", preview)
    snapshots = [item_data(item, policy.hashtag_limits) for item in inventory if item.id in stock]
    return preview, [account_data(a) for a in members], snapshots, stock


@router.post("/publish/preview")
def preview(body: Preview, db: DB, user: User):
    return prepare(db, user.merchant_id, body)[0]


def record_data(row):
    return {**row.payload_json, "id": row.id, "batch_id": row.batch_id, "plan_id": row.plan_id,
            "slot_index": row.slot_index, "status": row.status, "reason": row.reason,
            "created_at": row.created_at, "provider": "mock",
            "detail": row.reason or "模拟发布完成，未向平台发送内容"}


def dispatch(db, mid, batch, index, slot, snapshot, current, *, agent_id, plan_id=None,
             pending=False, cancel_reason=None, queued=False):
    # All published content comes from the snapshot. The mutable item only keeps stock counters.
    payload = {**slot, "asset_ids": snapshot["asset_ids"], "media_type": snapshot["media_type"],
               "description": snapshot["description"],
               "hashtags": snapshot["platform_hashtags"][slot["platform"]]}
    if plan_id is not None:
        current.reserved_count -= 1
    status, reason = "success", None
    if cancel_reason:
        status, reason = "cancelled_before_submit", cancel_reason
    else:
        current.used_count += 1
        if queued:
            status, reason = "queued_browser_rpa", "已加入浏览器发布队列，尚未执行"
        elif pending:
            status, reason = "pending_verify", "模拟平台回执待核对，禁止自动重发"
    return add(db, PublishRecord(merchant_id=mid, agent_id=agent_id, batch_id=batch,
                                 slot_index=index, plan_id=plan_id,
                                 account_id=slot["account_id"], item_id=snapshot["id"],
                                 payload_json=payload, status=status, reason=reason))


def quick_mount(db, mid, body):
    # Imported lazily because group_buy_content also uses the matrix media pipeline.
    from .group_buy_content import Poi, validate_video_url
    from .group_buy_models import Product, Store

    if body.external_video_url:
        validate_video_url(body.external_video_url)
    product = None
    if body.product_id:
        product = owned(db, Product, mid, body.product_id)
        if product.status != "on_sale":
            fail(40001, "所选团购商品已下架")
    mount = {"poi_id": body.poi_id, "product_id": body.product_id, "external_video_url": body.external_video_url}
    if body.poi_id:
        poi = owned(db, Poi, mid, body.poi_id)
        if not poi.enabled:
            fail(40001, "所选 POI 已停用")
        if not owned(db, Store, mid, poi.store_id).enabled:
            fail(40001, "挂载门店已停用")
        if product and product.applicable_store_ids and poi.store_id not in product.applicable_store_ids:
            fail(40001, "套餐不适用于挂载门店")
        if poi.product_id and (not product or product.id != poi.product_id):
            poi_product = owned(db, Product, mid, poi.product_id)
            if poi_product.status != "on_sale":
                fail(40001, "所选 POI 关联的商品已下架")
            if poi_product.applicable_store_ids and poi.store_id not in poi_product.applicable_store_ids:
                fail(40001, "所选 POI 关联的商品不适用于该门店")
        mount.update(poi_name=poi.poi_name, poi_link=poi.poi_link, miniapp_path=poi.miniapp_path)
    return mount


@router.post("/publish/quick")
def quick_publish(body: QuickPublish, db: DB, user: User):
    mid = user.merchant_id
    if bool(body.asset_id) == bool(body.asset_ids):
        fail(40001, '请选择一个视频或 1~12 张图文图片')
    ids = body.asset_ids or [body.asset_id]
    if len(set(ids)) != len(ids):
        fail(40001, '图文图片不能重复')
    media_type = 'image_set' if body.asset_ids else 'video'
    for aid in ids:
        ensure_media(db, mid, aid, 'image' if body.asset_ids else 'video')
    policy = db.get(MatrixPolicy, 1)
    members = selected_accounts(db, mid, body.account_ids, policy)
    queued = body.publish_mode == "browser_rpa"
    if queued and any(not row.has_cookie for row in members):
        fail(40001, "请先为该账号保存浏览器登录态 Cookie")
    mount = quick_mount(db, mid, body)
    item = register_item(db, mid, media_type=media_type, asset_ids=ids,
                         platforms=[row.platform for row in members], title=body.title,
                         description=body.description, hashtags=body.hashtags)
    snapshot = item_data(item, policy.hashtag_limits)
    batch = "batch_" + uuid4().hex
    records = []
    for index, account in enumerate(members):
        slot = {**mount, "publish_mode": body.publish_mode, "asset_id": body.asset_id, "item_id": item.id,
                "title": item.title, "item_title": item.title, "account_id": account.id,
                "platform": account.platform, "nickname": account.nickname, "account_name": account.nickname,
                "account_nickname": account.nickname, "scheduled_at": None}
        row = dispatch(db, mid, batch, index, slot, snapshot, item, agent_id=user.agent_id, queued=queued)
        records.append(record_data(row))
    return {"batch_id": batch, "publish_mode": body.publish_mode, "total_accounts": len(records),
            "success_count": 0 if queued else len(records), "queued_count": len(records) if queued else 0,
            "records": records}


@router.post("/publish/immediate")
def immediate(body: Immediate, db: DB, user: User):
    mid = user.merchant_id
    preview, members, snapshots, stock = prepare(db, mid, body, reserve=True)
    items = {s["id"]: s for s in snapshots}
    target = body.simulate_pending_account_id
    if target and target not in {m["id"] for m in members}:
        fail(40001, "请在本次选择的账号中模拟待核对结果")
    if body.simulate_pending_verify and not target:
        target = members[-1]["id"]
    batch = "batch_" + uuid4().hex
    records = []
    for i, slot in enumerate(preview["matches"]):
        key = slot["item_id"]
        row = dispatch(db, mid, batch, i, slot, items[key], stock[key],
                       agent_id=user.agent_id, pending=slot["account_id"] == target)
        records.append(record_data(row))
    return {"batch_id": batch, "records": records}


def plan_data(row):
    return {**row.settings_json, "id": row.id, "batch_id": row.batch_id, "status": row.status,
            "created_at": row.created_at, "completed_count": row.completed_count,
            "next_run_at": row.next_run_at, "schedule": row.schedule_json,
            "members_snapshot": row.members_snapshot_json, "items_snapshot": row.items_snapshot_json}


@router.post("/publish/plans")
def create_plan(body: PlanIn, db: DB, user: User):
    mid = user.merchant_id
    preview, members, snapshots, stock = prepare(db, mid, body, reserve=True)
    slots = preview["matches"]
    for item_id, count in Counter(s["item_id"] for s in slots).items():
        stock[item_id].reserved_count += count
    settings = body.model_dump(mode="json")
    if body.schedule_type == "once":
        settings["run_at"] = slots[0]["scheduled_at"]
    plan = add(db, PublishPlan(merchant_id=mid, agent_id=user.agent_id, batch_id="plan_" + uuid4().hex,
                               settings_json=settings,
                               members_snapshot_json=members, items_snapshot_json=snapshots,
                               schedule_json=slots, next_run_at=slots[0]["scheduled_at"]))
    for key in {key for item in snapshots for key in item["asset_ids"]}:
        reference(db, mid, key, "publish_plan", plan.id)
    return plan_data(plan)


@router.get("/publish/plans")
def plans(db: DB, user: User, page: int = 1, page_size: int = 20):
    stmt = select(PublishPlan).where(PublishPlan.merchant_id == user.merchant_id)
    agent_id = history_agent_id(db, user)
    if agent_id is not None:
        stmt = stmt.where(PublishPlan.agent_id == agent_id)
    rows = db.scalars(stmt.order_by(PublishPlan.id.desc()))
    return paginate([plan_data(row) for row in rows], page, page_size)


@router.get("/publish/records")
def records(db: DB, user: User, batch_id: str | None = None, account_id: int | None = None,
            status: Status | None = None, page: int = 1, page_size: int = 20):
    stmt = select(PublishRecord).where(PublishRecord.merchant_id == user.merchant_id)
    agent_id = history_agent_id(db, user)
    if agent_id is not None:
        stmt = stmt.where(PublishRecord.agent_id == agent_id)
    for column, value in [(PublishRecord.batch_id, batch_id), (PublishRecord.account_id, account_id),
                          (PublishRecord.status, status)]:
        if value is not None:
            stmt = stmt.where(column == value)
    rows = db.scalars(stmt.order_by(PublishRecord.id.desc()))
    return paginate([record_data(row) for row in rows], page, page_size)


def run_due_plans(db: Session, at: datetime | None = None) -> int:
    """Consume each elapsed slot exactly once, atomically advancing the durable cursor."""
    at = at or now()
    at = at.astimezone(BJ) if at.tzinfo else at.replace(tzinfo=BJ)
    cutoff = at.isoformat()
    db.flush()
    due = db.scalars(select(PublishPlan).where(PublishPlan.next_run_at <= cutoff)
                     .order_by(PublishPlan.next_run_at, PublishPlan.id).with_for_update(skip_locked=True))
    count = 0
    for plan in due:
        mid = plan.merchant_id
        merchant = db.get(Merchant, mid)
        try:
            check_app(db, merchant, "matrix")
            disabled = beijing(merchant.expires_at) <= at
        except BusinessError:
            disabled = True
        snapshots = {item["id"]: item for item in plan.items_snapshot_json}
        slots = plan.schedule_json
        settings = plan.settings_json
        closing = (time.fromisoformat(settings["time_window_end"])
                   if settings["schedule_type"] != "once" else None)
        while plan.next_run_at and plan.next_run_at <= cutoff:
            index = plan.completed_count
            slot = slots[index]
            account = owned(db, Account, mid, slot["account_id"])
            item = owned(db, PublishItem, mid, slot["item_id"])
            cancel_reason = None
            if disabled or account.status != "active":
                cancel_reason = "商家或账号授权已失效，未提交平台"
            elif closing and (beijing(slot["scheduled_at"]).date() != at.date() or at.time() >= closing):
                # Never catch up a missed daily window by flooding the next one.
                cancel_reason = "已错过计划发布时段，未提交平台"
            dispatch(db, mid, plan.batch_id, index, slot, snapshots[item.id], item, plan_id=plan.id,
                     agent_id=plan.agent_id, cancel_reason=cancel_reason)
            count += 1
            plan.completed_count += 1
            if plan.completed_count == len(slots):
                plan.next_run_at = None
                plan.status = "completed"
            else:
                plan.next_run_at = slots[plan.completed_count]["scheduled_at"]
                plan.status = "running"
    db.flush()
    return count
