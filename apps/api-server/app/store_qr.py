"""Store QR promotions, customer claims and the cashier's redemption transaction."""
import os
import secrets
from datetime import timedelta
from typing import Literal

from fastapi import APIRouter, Query
from pydantic import AliasChoices, Field, StrictBool
from sqlalchemy import JSON, ForeignKey, UniqueConstraint, func, select, update
from sqlalchemy.orm import Mapped, mapped_column

from .commerce import cash_entry, masked, merge_config
from .core import Base, Merchant, beijing, check_app, fail, now, stamp
from .offline import (
    DB, Code, Fen, Identifier, Input, Name, Owned, PositiveFen, Principal, Visitor,
    active, add, listing, normalize_window, owned, patch, safe_link, scoped, target, view,
)

router = APIRouter(prefix="/api/v1/merchant/store-qr", tags=["视频号爆店码"])
customer_router = APIRouter(prefix="/api/v1/customer/store-qr", tags=["顾客扫码"])


class Shop(Owned, Base):
    __tablename__ = "qr_shops"
    name: Mapped[str]
    address: Mapped[str]
    phone: Mapped[str]
    entity_name: Mapped[str] = mapped_column(default="")
    qr_code: Mapped[str] = mapped_column(unique=True)
    review_status: Mapped[str]
    enabled: Mapped[bool]


class Coupon(Owned, Base):
    __tablename__ = "qr_coupons"
    store_id: Mapped[int | None] = mapped_column(ForeignKey("qr_shops.id"))
    title: Mapped[str]
    min_spend_fen: Mapped[int]
    discount_fen: Mapped[int]
    start_at: Mapped[str | None]
    end_at: Mapped[str | None]
    valid_days: Mapped[int]
    enabled: Mapped[bool]
    deleted: Mapped[bool] = mapped_column(default=False)


class Promotion(Owned, Base):
    __tablename__ = "qr_promotions"
    store_id: Mapped[int | None] = mapped_column(ForeignKey("qr_shops.id"))
    kind: Mapped[str]
    title: Mapped[str]
    content: Mapped[str]
    app_id: Mapped[str]
    url: Mapped[str]
    image_url: Mapped[str]
    enabled: Mapped[bool]
    start_at: Mapped[str | None]
    end_at: Mapped[str | None]


class Channel(Base):
    __tablename__ = "qr_channels"
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), primary_key=True)
    config: Mapped[dict] = mapped_column(JSON)


class Claim(Owned, Base):
    __tablename__ = "qr_claims"
    __table_args__ = (UniqueConstraint("merchant_id", "coupon_id", "visitor_key"),)
    coupon_id: Mapped[int] = mapped_column(ForeignKey("qr_coupons.id"))
    visitor_key: Mapped[str]
    nickname: Mapped[str]
    store_id: Mapped[int] = mapped_column(ForeignKey("qr_shops.id"))
    claim_code: Mapped[str] = mapped_column(unique=True)
    title: Mapped[str]
    min_spend_fen: Mapped[int]
    discount_fen: Mapped[int]
    expires_at: Mapped[str]
    verified_at: Mapped[str | None]


class Payment(Owned, Base):
    __tablename__ = "qr_payments"
    store_id: Mapped[int] = mapped_column(ForeignKey("qr_shops.id"))
    order_no: Mapped[str] = mapped_column(unique=True)
    claim_code: Mapped[str | None] = mapped_column(ForeignKey("qr_claims.claim_code"), unique=True)
    visitor_key: Mapped[str]
    nickname: Mapped[str]
    order_amount_fen: Mapped[int]
    discount_fen: Mapped[int]
    amount_fen: Mapped[int]
    payment_mode: Mapped[str]


class Participant(Owned, Base):
    __tablename__ = "qr_participants"
    __table_args__ = (UniqueConstraint("merchant_id", "store_id", "visitor_key"),)
    store_id: Mapped[int] = mapped_column(ForeignKey("qr_shops.id"))
    visitor_key: Mapped[str]
    nickname: Mapped[str]
    claim_count: Mapped[int] = mapped_column(default=0)
    order_count: Mapped[int] = mapped_column(default=0)
    last_seen_at: Mapped[str] = mapped_column(default=stamp)


class ShopInput(Input):
    name: Name
    entity_name: str = Field(default="", max_length=200)
    address: str = ""
    phone: str = Field(default="", max_length=32)
    qr_code: Code | None = None
    review_status: Literal["pending", "approved", "rejected"] = Field(
        default="approved", validation_alias=AliasChoices("review_status", "audit_status"))
    enabled: StrictBool = True


class ShopUpdate(Input):
    entity_name: str | None = Field(default=None, max_length=200)
    id: Identifier | None = None
    name: Name | None = None
    address: str | None = None
    phone: str | None = Field(default=None, max_length=32)
    review_status: Literal["pending", "approved", "rejected"] | None = Field(
        default=None, validation_alias=AliasChoices("review_status", "audit_status"))
    enabled: StrictBool | None = None


class CouponInput(Input):
    store_id: Identifier | None = Field(default=None, validation_alias=AliasChoices("store_id", "shop_id"))
    title: Name = Field(default="到店优惠券", validation_alias=AliasChoices("title", "name"))
    min_spend_fen: Fen
    discount_fen: PositiveFen
    start_at: str | None = Field(default=None, validation_alias=AliasChoices("start_at", "claim_start_at"))
    end_at: str | None = Field(default=None, validation_alias=AliasChoices("end_at", "claim_end_at"))
    valid_days: int = Field(default=7, strict=True, ge=1, le=3650)
    enabled: StrictBool = True


class CouponUpdate(CouponInput):
    id: Identifier | None = None
    min_spend_fen: Fen | None = None
    discount_fen: PositiveFen | None = None


class PromotionInput(Input):
    store_id: Identifier | None = Field(default=None, validation_alias=AliasChoices("store_id", "shop_id"))
    title: Name = Field(validation_alias=AliasChoices("title", "name", "shop_name"))
    content: str = ""
    app_id: str = ""
    image_url: str = ""
    url: str = Field(default="", validation_alias=AliasChoices("url", "target_url", "jump_url", "shop_url"))
    start_at: str | None = None
    end_at: str | None = None
    enabled: StrictBool = True


class Cashier(Input):
    claim_code: Code
    order_amount_fen: PositiveFen
    store_id: Identifier
    dry_run: StrictBool


class ClaimInput(Visitor):
    coupon_id: Identifier | None = None
    order_amount_fen: PositiveFen | None = Field(
        default=None, validation_alias=AliasChoices("order_amount_fen", "amount_fen"))


def shop_view(shop):
    return {**view(shop), "audit_status": shop.review_status, "short_url": f"/c/store-qr/{shop.qr_code}"}


def check_shop(db, shop):
    if not shop:
        fail(40004, "爆店码不存在")
    check_app(db, db.get(Merchant, shop.merchant_id), "store_qr")
    if not shop.enabled or shop.review_status != "approved":
        fail(40001, "门店已停用或尚未通过审核")
    return shop


def resolve(db, qr_code):
    return check_shop(db, db.scalar(select(Shop).filter_by(qr_code=qr_code)))


@router.get("/overview")
def overview(db: DB, who: Principal):
    mid = who.merchant_id
    participants = db.scalar(select(func.count(Participant.visitor_key.distinct())).filter_by(merchant_id=mid))
    claims, verified = db.execute(select(func.count(Claim.id), func.count(Claim.verified_at))
                                  .filter_by(merchant_id=mid)).one()
    orders, amount = db.execute(select(func.count(Payment.id), func.sum(Payment.amount_fen))
                                .filter_by(merchant_id=mid)).one()
    return {"participant_count": participants, "claim_count": claims, "verified_count": verified,
            "claimed_count": claims, "order_count": orders, "total_amount_fen": amount or 0,
            "total_revenue_fen": amount or 0}


@router.get("/shops")
def shops(db: DB, who: Principal, page: int = 1, page_size: int = 20):
    return listing(db, scoped(Shop, who.merchant_id), page, page_size, shop_view)


@router.post("/shops")
def create_shop(body: ShopInput, db: DB, who: Principal):
    fields = body.model_dump()
    fields["qr_code"] = body.qr_code or "QR-" + secrets.token_hex(8).upper()
    return shop_view(add(db, Shop, who.merchant_id, **fields))


@router.put("/shops")
@router.put("/shops/{item_id}")
def update_shop(body: ShopUpdate, db: DB, who: Principal, item_id: int | None = None,
                query_id: int | None = Query(default=None, alias="id")):
    shop = owned(db, Shop, who.merchant_id, target(body.id, item_id, query_id))
    return shop_view(patch(db, shop, body.model_dump(exclude={"id"}, exclude_none=True)))


@router.get("/coupons")
def coupons(db: DB, who: Principal, store_id: int | None = None, page: int = 1, page_size: int = 20):
    query = scoped(Coupon, who.merchant_id, deleted=False)
    if store_id is not None:
        query = query.where((Coupon.store_id == store_id) | Coupon.store_id.is_(None))
    return listing(db, query, page, page_size, coupon_view)


def coupon_view(coupon):
    fields = view(coupon)
    fields.pop("deleted")
    return fields


def coupon_fields(db, mid, fields):
    if fields["store_id"] is not None:
        owned(db, Shop, mid, fields["store_id"])
    if fields["discount_fen"] is None or fields["min_spend_fen"] is None:
        fail(40001, "请填写优惠券金额")
    return normalize_window(fields)


@router.post("/coupons")
def create_coupon(body: CouponInput, db: DB, who: Principal):
    fields = coupon_fields(db, who.merchant_id, body.model_dump())
    return coupon_view(add(db, Coupon, who.merchant_id, **fields))


@router.put("/coupons")
@router.put("/coupons/{item_id}")
def update_coupon(body: CouponUpdate, db: DB, who: Principal, item_id: int | None = None,
                  query_id: int | None = Query(default=None, alias="id")):
    coupon = owned(db, Coupon, who.merchant_id, target(body.id, item_id, query_id))
    if coupon.deleted:
        fail(40004)
    fields = {key: getattr(coupon, key) for key in CouponInput.model_fields}
    fields.update(body.model_dump(exclude={"id"}, exclude_unset=True))
    return coupon_view(patch(db, coupon, coupon_fields(db, who.merchant_id, fields)))


@router.delete("/coupons")
@router.delete("/coupons/{item_id}")
def delete_coupon(db: DB, who: Principal, item_id: int | None = None,
                  query_id: int | None = Query(default=None, alias="id")):
    coupon = owned(db, Coupon, who.merchant_id, target(item_id, query_id))
    if coupon.deleted:
        fail(40004)
    coupon.deleted, coupon.enabled = True, False
    return {"id": coupon.id, "deleted": True}


def register_promotion(kind):
    path = "/" + kind.replace("_", "-")

    @router.get(path, name=f"list_{kind}")
    def promotions(db: DB, who: Principal, page: int = 1, page_size: int = 20):
        return listing(db, scoped(Promotion, who.merchant_id, kind=kind), page, page_size)

    @router.post(path, name=f"add_{kind}")
    def create_promotion(body: PromotionInput, db: DB, who: Principal):
        if body.store_id:
            owned(db, Shop, who.merchant_id, body.store_id)
        safe_link(body.url)
        safe_link(body.image_url)
        return view(add(db, Promotion, who.merchant_id, kind=kind, **normalize_window(body.model_dump())))


PROMOTIONS = ("wechat_shops", "redpackets", "popups")
for promotion_type in PROMOTIONS:
    register_promotion(promotion_type)


@router.get("/orders")
def orders(db: DB, who: Principal, store_id: int | None = None, page: int = 1, page_size: int = 20):
    query = scoped(Payment, who.merchant_id)
    if store_id is not None:
        query = query.where(Payment.store_id == store_id)
    return listing(db, query, page, page_size)


@router.get("/participants")
def participants(db: DB, who: Principal, store_id: int | None = None, page: int = 1, page_size: int = 20):
    if page < 1 or not 1 <= page_size <= 1000:
        fail(40001, "分页参数超出范围")
    # Keep every issued code visible while retaining visitors who paid without a coupon.
    query = select(Participant, Claim).outerjoin(Claim, (
        (Participant.merchant_id == Claim.merchant_id) & (Participant.store_id == Claim.store_id)
        & (Participant.visitor_key == Claim.visitor_key)
    )).where(Participant.merchant_id == who.merchant_id)
    if store_id is not None:
        query = query.where(Participant.store_id == store_id)
    total = db.scalar(select(func.count()).select_from(query.subquery()))
    query = query.order_by(func.coalesce(Claim.created_at, Participant.created_at).desc(),
                           Participant.id.desc(), Claim.id.desc())
    rows = []
    for participant, claim in db.execute(query.offset((page - 1) * page_size).limit(page_size)):
        data = {**view(participant), "customer_name": participant.nickname, "claim_code": None, "status": "paid"}
        if claim:
            data.update(id=claim.id, participant_id=participant.id, customer_name=claim.nickname,
                        created_at=claim.created_at, claim_code=claim.claim_code,
                        status="verified" if claim.verified_at else
                        "expired" if beijing(claim.expires_at) <= now() else "claimed")
        else:
            data["id"] = -participant.id
        rows.append(data)
    return {"items": rows, "page": page, "page_size": page_size, "total": total}


@router.get("/channel-config")
def channel_config(db: DB, who: Principal):
    row = db.get(Channel, who.merchant_id)
    return masked(row.config if row else {})


@router.put("/channel-config")
def update_config(body: dict, db: DB, who: Principal):
    row = db.get(Channel, who.merchant_id)
    if not row:
        row = Channel(merchant_id=who.merchant_id, config={})
        db.add(row)
    row.config = merge_config(row.config, body)
    return masked(row.config)


def participate(db, shop, visitor_key, nickname, event):
    participant = db.scalar(select(Participant).filter_by(
        merchant_id=shop.merchant_id, store_id=shop.id, visitor_key=visitor_key))
    if not participant:
        participant = add(db, Participant, shop.merchant_id, store_id=shop.id,
                          visitor_key=visitor_key, nickname=nickname)
    participant.last_seen_at = stamp()
    if event == "claim":
        participant.claim_count += 1
    else:
        participant.order_count += 1


def collect(db, shop, visitor_key, nickname, amount, discount=0, claim_code=None):
    mid = shop.merchant_id
    order = add(db, Payment, mid, order_no="SQ" + secrets.token_hex(10).upper(),
                order_amount_fen=amount, amount_fen=amount - discount, discount_fen=discount,
                payment_mode="mock", claim_code=claim_code, store_id=shop.id,
                visitor_key=visitor_key, nickname=nickname)
    cash_entry(db, mid, "store_qr", "order_paid", order.order_no, order.amount_fen)
    participate(db, shop, visitor_key, nickname, "order")
    return view(order)


@router.post("/verify-discount")
def verify_discount(body: Cashier, db: DB, who: Principal):
    shop = check_shop(db, owned(db, Shop, who.merchant_id, body.store_id))
    claim = db.scalar(select(Claim).filter_by(merchant_id=who.merchant_id, claim_code=body.claim_code))
    if not claim:
        fail(40004, "优惠券不存在")
    if claim.store_id != shop.id:
        fail(40001, "仅限领券门店使用")
    if claim.verified_at:
        fail(40009, "优惠券已核销")
    if now() >= beijing(claim.expires_at):
        fail(40001, "优惠券已过期")
    if body.order_amount_fen < claim.min_spend_fen:
        fail(40001, "订单金额未达到使用门槛")
    discount = min(claim.discount_fen, body.order_amount_fen)
    result = {**body.model_dump(), "discount_fen": discount, "verified": False,
              "amount_fen": body.order_amount_fen - discount, "eligible": True,
              "payable_fen": body.order_amount_fen - discount}
    if body.dry_run:
        return result
    verified_at = stamp()
    changed = db.execute(update(Claim).where(
        Claim.id == claim.id, Claim.merchant_id == who.merchant_id,
        Claim.verified_at.is_(None)).values(verified_at=verified_at))
    if changed.rowcount != 1:
        fail(40009, "优惠券已核销")
    order = collect(db, shop, claim.visitor_key, claim.nickname, body.order_amount_fen, discount, claim.claim_code)
    return {**result, **order, "verified": True, "verified_at": verified_at}


@customer_router.get("/{qr_code}")
def browse(qr_code: str, db: DB):
    shop = resolve(db, qr_code)
    offers = {key: [] for key in PROMOTIONS}
    promotions = scoped(Promotion, shop.merchant_id, enabled=True).where(
        (Promotion.store_id == shop.id) | Promotion.store_id.is_(None))
    for promotion in db.scalars(promotions):
        if active(promotion):
            offers[promotion.kind].append(view(promotion))
    available = scoped(Coupon, shop.merchant_id, enabled=True, deleted=False).where(
        (Coupon.store_id == shop.id) | Coupon.store_id.is_(None))
    return {"shop": shop_view(shop), "coupons": [coupon_view(c) for c in db.scalars(available) if active(c)],
            "payment_mode": "mock", **offers}


@customer_router.post("/{qr_code}/claim")
def claim(qr_code: str, body: ClaimInput, db: DB):
    shop = resolve(db, qr_code)
    mid = shop.merchant_id
    visitor_key = body.key(db, mid)
    if bool(body.coupon_id) == bool(body.order_amount_fen):
        fail(40001, "请选择一张优惠券或输入直接付款金额")
    if body.order_amount_fen:
        if os.getenv("LAIKE_ENV", "dev").strip().lower() not in {"dev", "development", "test", "local"}:
            fail(10003, "当前环境未开通模拟付款")
        return collect(db, shop, visitor_key, body.nickname, body.order_amount_fen)
    coupon = owned(db, Coupon, mid, body.coupon_id)
    if coupon.store_id not in (None, shop.id) or coupon.deleted or not active(coupon):
        fail(40001, "本店当前不可领取该券")
    previous = db.scalar(select(Claim.id).filter_by(merchant_id=mid, coupon_id=coupon.id,
                                                   visitor_key=visitor_key))
    if previous:
        fail(40009, "您已领取过这张券")
    # Snapshot the terms: subsequent edits or ending distribution must not change issued vouchers.
    issued = add(db, Claim, mid, coupon_id=coupon.id, store_id=shop.id, nickname=body.nickname,
                 claim_code="SQV" + secrets.token_hex(8).upper(), visitor_key=visitor_key,
                 title=coupon.title, min_spend_fen=coupon.min_spend_fen, discount_fen=coupon.discount_fen,
                 expires_at=(now() + timedelta(days=coupon.valid_days)).isoformat(timespec="seconds"))
    participate(db, shop, visitor_key, body.nickname, "claim")
    return {**view(issued), "customer_name": issued.nickname, "status": "claimed"}


def seed(db, merchant):
    mid = merchant.id
    if db.scalar(select(Shop.id).filter_by(merchant_id=mid).limit(1)):
        return
    coffee = merchant.user.username == "coffee_direct"
    brand, code = ("拾光咖啡", "COFFEE") if coffee else ("静界门窗", "WINDOW")
    shop = add(db, Shop, mid, name=brand + ("·湖畔店" if coffee else "·体验展厅"),
               address="滨湖路 16 号" if coffee else "建材大道 26 号", phone="",
               qr_code=code + "-QR", entity_name=brand, review_status="approved", enabled=True)
    start = (now() - timedelta(days=7)).isoformat(timespec="seconds")
    end = (now() + timedelta(days=365)).isoformat(timespec="seconds")
    tiers = [("双杯立减", 3000, 500), ("周末下午茶", 5800, 1000)] if coffee else [
        ("到店选样礼", 50000, 5000), ("全屋焕新礼", 500000, 30000)]
    for title, minimum, discount in tiers:
        add(db, Coupon, mid, title=title, store_id=shop.id, min_spend_fen=minimum,
            discount_fen=discount, start_at=start, end_at=end, valid_days=7, enabled=True)
    for kind, title, description in (
            ("wechat_shops", brand + "微信小店", "浏览当季新品"),
            ("redpackets", "每日到店红包", "每日一次，结账前告诉收银员"),
            ("popups", "欢迎光临" + brand, "领取下方优惠券，在收银台出示券码即可抵扣")):
        add(db, Promotion, mid, kind=kind, store_id=shop.id, enabled=True, title=title,
            app_id="", content=description, url=f"/c/group-buy/{mid}" if kind != "popups" else "",
            image_url="", start_at=start, end_at=end)
    db.add(Channel(merchant_id=mid, config={"miniapp_appid": "", "sp_mchid": "",
           "sub_mchid": "", "sms_provider": "mock", "sms_sign": brand, "sms_template": "",
           "payment_mode": "mock"}))
