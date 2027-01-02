"""Membership, prepaid balances, campaigns and stock-backed point redemptions."""
from datetime import timedelta
from decimal import Decimal
from secrets import compare_digest, token_hex, token_urlsafe
from typing import Annotated, Literal

from fastapi import APIRouter, Body
from pydantic import AliasChoices, BaseModel, ConfigDict, Field, StrictBool, ValidationError
from sqlalchemy import BigInteger, ForeignKey, JSON, Numeric, UniqueConstraint, select
from sqlalchemy.orm import Mapped, mapped_column

from .commerce import Fen, Id, Name, TenantRow, add, cash_entry, fields, listing, masked, owned
from .core import Base, Merchant, beijing, check_app, fail, now, stamp
from .group_buy_models import Store
from .group_buy_sales import check_mock_payment, customer_key, require_verifier
from .identity import DB, Principal, demo_mode

router = APIRouter(prefix="/api/v1/merchant/group-buy", tags=["团购会员与营销"])
customer_router = APIRouter(prefix="/api/v1/customer/group-buy")
Count = Annotated[int, Field(strict=True, ge=0, le=2_147_483_647)]
Kind = Literal["coupon", "banner", "points_item", "checkin", "invite", "full_reduction", "group_buying", "flash_sale"]


class MemberLevel(TenantRow, Base):
    __tablename__ = "group_buy_member_levels"
    __table_args__ = (UniqueConstraint("merchant_id", "name"),)
    name: Mapped[str]
    required_growth: Mapped[int]
    discount_rate: Mapped[Decimal] = mapped_column(Numeric(7, 4))
    perks_desc: Mapped[str]


class Member(TenantRow, Base):
    __tablename__ = "group_buy_members"
    __table_args__ = (UniqueConstraint("merchant_id", "phone"),)
    nickname: Mapped[str]
    phone: Mapped[str]
    member_code: Mapped[str] = mapped_column(default=lambda: token_urlsafe(24), unique=True)
    store_id: Mapped[int | None] = mapped_column(ForeignKey("group_buy_stores.id"))
    level_id: Mapped[int | None] = mapped_column(ForeignKey("group_buy_member_levels.id"))
    growth_value: Mapped[int]
    balance_fen: Mapped[int] = mapped_column(BigInteger)
    points: Mapped[int]


class MemberSession(Base):
    """One current membership per merchant and visitor. Demo lookups never establish production proof."""
    __tablename__ = "group_buy_member_sessions"
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), primary_key=True)
    visitor_key: Mapped[str] = mapped_column(primary_key=True)
    member_id: Mapped[int] = mapped_column(ForeignKey("group_buy_members.id"))
    proof: Mapped[str]
    expires_at: Mapped[str]


class RechargePackage(TenantRow, Base):
    __tablename__ = "group_buy_recharge_packages"
    pay_fen: Mapped[int] = mapped_column(BigInteger)
    gift_fen: Mapped[int] = mapped_column(BigInteger)
    rules_desc: Mapped[str]
    enabled: Mapped[bool]


class BalanceLog(TenantRow, Base):
    __tablename__ = "group_buy_balance_logs"
    member_id: Mapped[int] = mapped_column(ForeignKey("group_buy_members.id"))
    amount_fen: Mapped[int] = mapped_column(BigInteger)
    gift_fen: Mapped[int] = mapped_column(BigInteger)
    balance_fen: Mapped[int] = mapped_column(BigInteger)
    event: Mapped[str]


class PointsLog(TenantRow, Base):
    __tablename__ = "group_buy_points_logs"
    member_id: Mapped[int] = mapped_column(ForeignKey("group_buy_members.id"))
    delta_points: Mapped[int]
    points: Mapped[int]
    event: Mapped[str]


class Campaign(TenantRow, Base):
    __tablename__ = "group_buy_campaigns"
    campaign_type: Mapped[str]
    title: Mapped[str]
    config_json: Mapped[dict] = mapped_column(JSON)
    start_at: Mapped[str]
    end_at: Mapped[str]
    enabled: Mapped[bool]


class Activity(TenantRow, Base):
    __tablename__ = "group_buy_campaign_records"
    campaign_id: Mapped[int | None] = mapped_column(ForeignKey("group_buy_campaigns.id", ondelete="SET NULL"))
    member_id: Mapped[int] = mapped_column(ForeignKey("group_buy_members.id"))
    campaign_type: Mapped[str]
    title: Mapped[str]
    points: Mapped[int]
    quantity: Mapped[int]
    record_type: Mapped[str]


class Form(BaseModel):
    model_config = ConfigDict(str_strip_whitespace=True, str_max_length=4000)


class LevelIn(Form):
    name: Name
    required_growth: Count = 0
    discount_rate: Decimal = Field(default=Decimal(1), gt=0, le=100, decimal_places=4)
    perks_desc: str = ""


class MemberIn(Form):
    nickname: Name
    phone: str = Field(min_length=1, max_length=32)
    store_id: Id | None = None
    level_id: Id | None = None
    growth_value: Count = 0
    balance_fen: Fen = 0
    points: Count = 0


class PackageIn(Form):
    pay_fen: Fen
    gift_fen: Fen = 0
    rules_desc: str = ""
    enabled: StrictBool = True


class Recharge(Form):
    package_id: Id | None = Field(default=None, validation_alias=AliasChoices("package_id", "recharge_package_id"))
    amount_fen: Fen | None = Field(default=None, validation_alias=AliasChoices("amount_fen", "pay_fen"))
    gift_fen: Fen | None = None


Phone = Annotated[str, Field(pattern=r"^[0-9]{6,20}$")]


class Identify(Form):
    merchant_id: Id
    phone: Phone
    nickname: str = Field(default="", max_length=200)
    member_code: str | None = Field(default=None, max_length=200)


class CustomerRecharge(Form):
    merchant_id: Id
    member_id: Id
    phone: Phone
    member_code: Name
    package_id: Id


class CampaignIn(Form):
    campaign_type: Kind
    title: Name
    config_json: dict = Field(default_factory=dict)
    start_at: str = Field(default_factory=stamp)
    end_at: str = Field(default_factory=lambda: (now() + timedelta(days=30)).isoformat(timespec="seconds"))
    enabled: StrictBool = True


class PointsItem(Form):
    points: Id = Field(validation_alias=AliasChoices("points", "points_cost", "cost_points", "required_points"))
    stock: Count


class Redeem(Form):
    merchant_id: Id
    member_id: Id
    member_code: str | None = None
    phone: str | None = Field(default=None, max_length=32)
    campaign_id: Id = Field(validation_alias=AliasChoices("campaign_id", "item_id", "points_item_id"))
    quantity: Id = 1


def _key(path_id, body):
    key = body.get("id", path_id)
    if type(key) is not int or not 1 <= key <= 2_147_483_647 or path_id is not None and path_id != key:
        fail(40001, "请指定唯一的记录 ID")
    return key


def _checked(schema, values):
    try:
        return schema.model_validate(values)
    except ValidationError:
        fail(40001, "请检查配置字段或数值范围")


@router.get("/member-levels")
def levels(db: DB, user: Principal, page: int = 1, page_size: int = 20):
    return listing(db, MemberLevel, user.merchant_id, page, page_size)


@router.post("/member-levels")
def create_level(body: LevelIn, db: DB, user: Principal):
    return fields(add(db, MemberLevel(merchant_id=user.merchant_id, **body.model_dump())))


@router.put("/member-levels")
@router.put("/member-levels/{id}")
def edit_level(body: dict, db: DB, user: Principal, id: int | None = None):
    row = owned(db, MemberLevel, user.merchant_id, _key(id, body))
    for key, value in _checked(LevelIn, {**fields(row), **body}).model_dump().items():
        setattr(row, key, value)
    return fields(row)


@router.get("/members")
def members(db: DB, user: Principal, store_id: int | None = None, level_id: int | None = None,
            phone: str = "", page: int = 1, page_size: int = 20):
    return listing(db, Member, user.merchant_id, page, page_size,
                   Member.store_id == store_id if store_id is not None else True,
                   Member.level_id == level_id if level_id is not None else True,
                   Member.phone == phone if phone else True,
                   serialize=lambda row: {**fields(row), "member_code": "****" + row.member_code[-4:]})


def _register(db, mid, body):
    if body.store_id:
        owned(db, Store, mid, body.store_id)
    if body.level_id:
        owned(db, MemberLevel, mid, body.level_id)
    row = add(db, Member(merchant_id=mid, **body.model_dump()))
    if row.balance_fen:
        db.add(BalanceLog(merchant_id=mid, member_id=row.id, amount_fen=row.balance_fen, gift_fen=0,
                          balance_fen=row.balance_fen, event="opening"))
        cash_entry(db, mid, "group_buy", "balance_opening", row.id, row.balance_fen)
    if row.points:
        db.add(PointsLog(merchant_id=mid, member_id=row.id, delta_points=row.points, points=row.points, event="opening"))
    return row


@router.post("/members")
def create_member(body: MemberIn, db: DB, user: Principal):
    return fields(_register(db, user.merchant_id, body))


@router.post("/members/{member_id}/issue-code")
def issue_code(member_id: int, db: DB, user: Principal):
    member = owned(db, Member, user.merchant_id, member_id)
    if user.staff:
        require_verifier(db, user, member.store_id)
    return {"member_id": member.id, "member_code": member.member_code}


@router.get("/recharge-packages")
def packages(db: DB, user: Principal, page: int = 1, page_size: int = 20):
    return listing(db, RechargePackage, user.merchant_id, page, page_size)


@router.post("/recharge-packages")
def new_package(body: PackageIn, db: DB, user: Principal):
    if not body.pay_fen:
        fail(40001, "充值金额须大于零")
    return fields(add(db, RechargePackage(merchant_id=user.merchant_id, **body.model_dump())))


@router.post("/members/{id}/recharge")
def recharge(id: int, body: Recharge, db: DB, user: Principal):
    mid = user.merchant_id
    row = owned(db, Member, mid, id)
    amount, gift = body.amount_fen, body.gift_fen or 0
    if body.package_id:
        pkg = owned(db, RechargePackage, mid, body.package_id)
        if (not pkg.enabled or amount is not None and amount != pkg.pay_fen
                or body.gift_fen is not None and body.gift_fen != pkg.gift_fen):
            fail(40001, "充值套餐不可用或金额不符")
        amount, gift = pkg.pay_fen, pkg.gift_fen
    return _credit_balance(db, row, amount, gift)


def _credit_balance(db, row, amount, gift):
    mid = row.merchant_id
    if not amount or amount < 0 or gift < 0 or row.balance_fen + amount + gift > 9_999_999_999_999_999:
        fail(40001, "充值金额无效")
    row.balance_fen += amount + gift
    log = add(db, BalanceLog(merchant_id=mid, member_id=row.id, amount_fen=amount, gift_fen=gift,
                             balance_fen=row.balance_fen, event="recharge"))
    cash_entry(db, mid, "group_buy", "recharge", log.id, amount)
    return {**fields(log), "delta_fen": amount + gift}


@router.get("/members/balance-logs")
def balances(db: DB, user: Principal, member_id: int | None = None, page: int = 1, page_size: int = 20):
    return listing(db, BalanceLog, user.merchant_id, page, page_size,
                   BalanceLog.member_id == member_id if member_id is not None else True)


@router.get("/members/points-logs")
def points(db: DB, user: Principal, member_id: int | None = None, page: int = 1, page_size: int = 20):
    return listing(db, PointsLog, user.merchant_id, page, page_size,
                   PointsLog.member_id == member_id if member_id is not None else True)


@router.get("/campaigns")
def campaigns(db: DB, user: Principal, campaign_type: Kind | None = None, page: int = 1, page_size: int = 20):
    return listing(db, Campaign, user.merchant_id, page, page_size,
                   Campaign.campaign_type == campaign_type if campaign_type else True)


def _campaign_values(body):
    start, end = beijing(body.start_at), beijing(body.end_at)
    if start >= end:
        fail(40001, "活动结束时间必须晚于开始时间")
    cfg = body.config_json
    if body.campaign_type == "points_item":
        # An empty portal draft remains out of stock until the merchant sets its terms.
        cfg = {**cfg, **_checked(PointsItem, cfg or {"stock": 0, "points": 100}).model_dump()}
    for key, value in cfg.items():
        if key.endswith("_fen") and (type(value) is not int or value < 0):
            fail(40001, "活动金额须为非负整数分")
    return {**body.model_dump(), "start_at": start.isoformat(timespec="seconds"),
            "end_at": end.isoformat(timespec="seconds"), "config_json": cfg}


@router.post("/campaigns")
def new_campaign(body: CampaignIn, db: DB, user: Principal):
    return fields(add(db, Campaign(merchant_id=user.merchant_id, **_campaign_values(body))))


@router.put("/campaigns")
@router.put("/campaigns/{id}")
def edit_campaign(body: dict, db: DB, user: Principal, id: int | None = None):
    row = owned(db, Campaign, user.merchant_id, _key(id, body))
    values = _campaign_values(_checked(CampaignIn, {**fields(row), **body}))
    for key, value in values.items():
        setattr(row, key, value)
    return fields(row)


@router.delete("/campaigns")
@router.delete("/campaigns/{id}")
def delete_campaign(db: DB, user: Principal, id: int | None = None, body: dict | None = Body(None)):
    row = owned(db, Campaign, user.merchant_id, _key(id, body or {}))
    db.delete(row)
    return {"id": row.id, "deleted": True}


@router.get("/campaigns/records")
def records(db: DB, user: Principal, campaign_type: Kind | None = None, member_id: int | None = None,
            page: int = 1, page_size: int = 20):
    return listing(db, Activity, user.merchant_id, page, page_size,
                   Activity.campaign_type == campaign_type if campaign_type else True,
                   Activity.member_id == member_id if member_id is not None else True)


def _active_campaigns(db, mid, kind):
    at = stamp()
    return db.scalars(select(Campaign).filter_by(merchant_id=mid, campaign_type=kind, enabled=True).where(
        Campaign.start_at <= at, Campaign.end_at > at).order_by(Campaign.id))


def public_benefits(db, merchant_id):
    levels = db.scalars(select(MemberLevel).filter_by(merchant_id=merchant_id).order_by(
        MemberLevel.required_growth, MemberLevel.id))
    packages = db.scalars(select(RechargePackage).filter_by(merchant_id=merchant_id, enabled=True).order_by(
        RechargePackage.pay_fen, RechargePackage.id))
    return {
        "member_levels": [fields(row) for row in levels],
        "points_items": [{"id": row.id, "title": row.title, "campaign_id": row.id,
                          "points": row.config_json["points"], "stock": row.config_json["stock"]}
                         for row in _active_campaigns(db, merchant_id, "points_item")],
        "recharge_packages": [{"id": row.id, "pay_fen": row.pay_fen, "gift_fen": row.gift_fen,
                               "rules_desc": row.rules_desc} for row in packages],
    }


def storefront(db, merchant_id, member_id=None):
    member = None
    if member_id is not None:
        row = owned(db, Member, merchant_id, member_id)
        member = {"id": row.id, "nickname": row.nickname[:1] + "**", "level_id": row.level_id}
        if demo_mode():
            member["points"] = row.points
    return {**public_benefits(db, merchant_id), "member": member}


@customer_router.post("/member/identify")
def identify_member(db: DB, body: Identify):
    mid = body.merchant_id
    check_app(db, db.get(Merchant, mid), "group_buy")
    visitor = db.info["visitor_id"]
    visitor_key = customer_key(mid, visitor)
    binding = db.get(MemberSession, (mid, visitor_key))
    member = db.scalar(select(Member).filter_by(merchant_id=mid, phone=body.phone))
    benefits = public_benefits(db, mid)
    levels = benefits.pop("member_levels")
    demo = demo_mode()
    bound = (binding and member and binding.member_id == member.id and binding.expires_at > stamp()
             and compare_digest(binding.proof, customer_key(mid, member.member_code, visitor)))
    if member is None:
        member = _register(db, mid, MemberIn(phone=body.phone, nickname=body.nickname or "新会员",
                                             points=100, level_id=levels[0]["id"] if levels else None))
    else:
        if body.member_code:
            if not compare_digest(body.member_code.encode(), member.member_code.encode()):
                fail(10003, "请先核验会员码")
        elif not (demo or bound):
            fail(10003, "请先核验会员码")
    if not binding or binding.member_id == member.id:
        from .group_buy import attach_member_coupons
        attach_member_coupons(db, mid, visitor, member.id)
    if not demo and not bound:
        # Anonymous handles can originate from a retry key. Never promote a caller-chosen handle.
        visitor = db.info["visitor_id"] = token_hex(16)
        db.info["set_visitor_cookie"] = True
        visitor_key = customer_key(mid, visitor)
        if binding:
            binding.visitor_key = visitor_key
    if not binding:
        binding = MemberSession(merchant_id=mid, visitor_key=visitor_key)
        db.add(binding)
    binding.member_id = member.id
    binding.proof = "" if demo else customer_key(mid, member.member_code, visitor)
    binding.expires_at = (now() + timedelta(days=180)).isoformat(timespec="seconds")

    current = next((level for level in levels if level["id"] == member.level_id), {})
    threshold = max(member.growth_value, current.get("required_growth", 0))
    upcoming = next((level for level in levels if level["required_growth"] > threshold), {})
    coupons = [masked(fields(row)) for row in _active_campaigns(db, mid, "coupon")
               if row.config_json.get("stock") != 0]
    phone = member.phone
    return {
        "member_id": member.id, "nickname": member.nickname, "member_code": member.member_code,
        "phone_masked": phone[:3] + "****" + phone[-4:] if len(phone) >= 11 else "****" + phone[-2:],
        "level_name": current.get("name", ""), "next_level_name": upcoming.get("name", ""),
        "next_level_growth": upcoming.get("required_growth"), "growth_value": member.growth_value,
        "balance_fen": member.balance_fen, "points": member.points, "coupon_count": len(coupons),
        "coupons": coupons, **benefits,
    }


class Logout(Form):
    merchant_id: Id


@customer_router.post("/member/logout")
def logout_member(db: DB, body: Logout):
    mid = body.merchant_id
    check_app(db, db.get(Merchant, mid), "group_buy")
    visitor = db.info.get("visitor_id", "")
    if visitor:
        binding = db.get(MemberSession, (mid, customer_key(mid, visitor)))
        if binding:
            db.delete(binding)
    # Rotate the browser cookie so the next user on a shared device cannot reuse the prior session.
    db.info["visitor_id"] = token_hex(16)
    db.info["set_visitor_cookie"] = True
    return {"logged_out": True}


def check_redeem(db, body):
    check_app(db, db.get(Merchant, body.merchant_id), "group_buy")
    member = owned(db, Member, body.merchant_id, body.member_id)
    if (not body.phone or body.phone != member.phone or not body.member_code or
            not compare_digest(body.member_code.encode(), member.member_code.encode())):
        fail(10003, "会员凭证或手机号无效")
    return member


def check_recharge(db, body):
    member = check_redeem(db, body)
    package = owned(db, RechargePackage, body.merchant_id, body.package_id)
    if not package.enabled:
        fail(40001, "充值套餐不可用")
    return member, package


@customer_router.post("/recharge")
def customer_recharge(body: CustomerRecharge, db: DB):
    check_mock_payment()
    member, package = check_recharge(db, body)
    log = _credit_balance(db, member, package.pay_fen, package.gift_fen)
    return {"balance_fen": member.balance_fen, "log": log}


@customer_router.post("/points/redeem")
def redeem(body: Redeem, db: DB):
    member = check_redeem(db, body)
    mid = member.merchant_id
    row = owned(db, Campaign, mid, body.campaign_id)
    if row.campaign_type != "points_item" or not row.enabled or not row.start_at <= stamp() < row.end_at:
        fail(40001, "商品不在兑换期内")
    cfg = row.config_json
    cost = cfg["points"] * body.quantity
    if cfg["stock"] < body.quantity or member.points < cost:
        fail(40001, "积分或库存不足")
    # The request holds the database writer lock. Both deductions and both logs commit together.
    row.config_json = {**cfg, "stock": cfg["stock"] - body.quantity}
    member.points -= cost
    db.add(PointsLog(merchant_id=mid, member_id=member.id, delta_points=-cost, points=member.points, event="redeem"))
    record = add(db, Activity(merchant_id=mid, campaign_id=row.id, campaign_type="points_item", title=row.title,
                              member_id=member.id, quantity=body.quantity, points=cost, record_type="redeem"))
    return {**fields(record), "remaining_points": member.points, "remaining_stock": row.config_json["stock"]}


def seed(db, merchant):
    mid = merchant.id
    if db.scalar(select(MemberLevel.id).filter_by(merchant_id=mid).limit(1)):
        return
    store = db.scalar(select(Store).filter_by(merchant_id=mid, is_branch=False).order_by(Store.id))
    if not store:
        return
    coffee = merchant.user.username == "coffee_direct"
    level = add(db, MemberLevel(merchant_id=mid, name="银卡会员", required_growth=100,
                                discount_rate=Decimal("0.95"), perks_desc="到店消费享九五折，生日月双倍积分"))
    db.add(MemberLevel(merchant_id=mid, name="金卡会员", required_growth=500,
                       discount_rate=Decimal("0.90"), perks_desc="九折优惠与优先预约"))
    member = _register(db, mid, MemberIn(nickname="小周" if coffee else "林女士", phone="13800000001" if coffee
                                        else "13800000002", level_id=level.id, store_id=store.id, growth_value=180,
                                        balance_fen=8000, points=360))
    db.add(RechargePackage(merchant_id=mid, pay_fen=20000, gift_fen=2000, rules_desc="充 200 元赠 20 元", enabled=True))
    for kind, title, cfg in (
        ("points_item", "手冲体验券" if coffee else "门窗养护包", {"points": 100, "stock": 20}),
        ("coupon", "新客专享券", {"discount_fen": 1000}), ("banner", "周末到店礼", {}),
        ("checkin", "每日签到", {"points": 5}), ("invite", "邀好友到店", {"points": 30}),
        ("full_reduction", "消费满减", {"min_spend_fen": 10000, "discount_fen": 1500}),
        ("group_buying", "两人成团", {"group_size": 2}), ("flash_sale", "午间秒杀", {"stock": 10}),
    ):
        values = _campaign_values(CampaignIn(campaign_type=kind, title=title, config_json=cfg,
                                            end_at=(now() + timedelta(days=365)).isoformat()))
        campaign = add(db, Campaign(merchant_id=mid, **values))
        if kind in {"checkin", "invite"}:
            db.add(Activity(merchant_id=mid, campaign_id=campaign.id, campaign_type=kind, title=title,
                            member_id=member.id, quantity=1, points=cfg["points"], record_type=kind))
