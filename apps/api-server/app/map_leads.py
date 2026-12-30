"""Offline business POIs, consent-aware lists and miniapp inquiries."""
from datetime import timedelta
from math import hypot
from typing import Literal

from fastapi import APIRouter
from pydantic import Field
from sqlalchemy import JSON, ForeignKey, func, select
from sqlalchemy.orm import Mapped, mapped_column

from . import crm
from .commerce import masked, merge_config
from .core import Base, check_app, fail, now
from .offline import DB, Input, Name, Owned, Principal, add, owned, scoped, view

router = APIRouter(prefix="/api/v1/merchant/map-leads", tags=["地图获客"])


class Miniapp(Base):
    __tablename__ = "map_miniapps"
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), primary_key=True)
    config: Mapped[dict] = mapped_column(JSON)


class Visit(Owned, Base):
    __tablename__ = "map_visits"
    visit_date: Mapped[str]
    product_name: Mapped[str]
    action_type: Mapped[str]
    event_count: Mapped[int]
    stay_sec: Mapped[int]


class Inquiry(Owned, Base):
    __tablename__ = "map_inquiries"
    visitor_name: Mapped[str]
    phone: Mapped[str]
    content: Mapped[str]
    synced_crm_lead_id: Mapped[int | None] = mapped_column(ForeignKey("crm_leads.id"))


class Pack(Owned, Base):
    __tablename__ = "map_packs"
    kind: Mapped[str]
    name: Mapped[str]
    source_desc: Mapped[str]
    submitted_count: Mapped[int]
    excluded_opt_out_count: Mapped[int]
    filtered_phones: Mapped[list | None] = mapped_column(JSON)
    # Null marks a manually supplied total. A generated pack freezes its inquiry population.
    last_inquiry_id: Mapped[int | None]


class Search(Input):
    location: Name
    shape: Literal["circle", "rect", "polygon"]
    industry: Name
    keyword: str = Field(default="", max_length=120)


class InquiryInput(Input):
    visitor_name: Name
    phone: crm.Phone
    content: str = Field(min_length=1)


class PhonePack(Input):
    name: Name
    source_desc: str = Field(min_length=1)
    count: int | None = Field(default=None, strict=True, ge=0, le=2_147_483_647)
    phones: list[crm.Phone] | None = None


class CustomerPack(Input):
    name: Name
    source_desc: str = Field(default="小程序主动咨询客户，仅用于售后跟进", min_length=1)
    count: int | None = Field(default=None, strict=True, ge=0, le=2_147_483_647)


# Offsets in metres from the centre of a simulated commercial district. No personal contacts.
DISTRICT = (("城东", 90, 120), ("鑫源", 180, -110), ("华盛", -320, 90),
            ("邻里", -80, 420), ("万家", 550, 300), ("锦程", -490, -180))


@router.post("/search-pois")
def search_pois(body: Search):
    items = []
    for index, (brand, x, y) in enumerate(DISTRICT, 1):
        if body.shape == "circle" and hypot(x, y) > 600:
            continue
        if body.shape == "rect" and (abs(x) > 600 or abs(y) > 350):
            continue
        if body.shape == "polygon" and abs(x) + abs(y) > 550:
            continue
        name = f"{brand}{body.industry}（{body.location}店）"
        if body.keyword.casefold() not in name.casefold():
            continue
        items.append({"name": name, "industry": body.industry, "address": f"{body.location} {index} 号楼",
                      "distance_m": round(hypot(x, y)), "lat": round(37.87 + y / 111000, 6),
                      "lng": round(112.55 + x / 88000, 6)})
    return {"mode": "builtin_demo", "shape": body.shape, "items": sorted(items, key=lambda p: p["distance_m"])}


def pack_view(row, withdrawn, matches=None):
    if row.last_inquiry_id is not None:
        # Generated inquiry packs can use the exact number of matching withdrawals.
        summary = {"count": max(0, row.submitted_count - matches), "excluded_opt_out_count": matches}
    else:
        summary = crm.marketing_list(row.filtered_phones, row.submitted_count, withdrawn,
                                     row.excluded_opt_out_count)
    return {"id": row.id, "name": row.name, "source_desc": row.source_desc,
            **summary, "created_at": row.created_at}


def inquiry_exclusions(mid, through):
    return (select(func.count(Inquiry.phone.distinct()))
            .join(crm.Withdrawal, (crm.Withdrawal.merchant_id == Inquiry.merchant_id)
                  & (crm.Withdrawal.phone == Inquiry.phone))
            .where(Inquiry.merchant_id == mid, Inquiry.id <= through)
            .correlate(Pack))


def packs(db, mid, kind):
    withdrawn = crm.withdrawn_phones(db, mid)
    query = scoped(Pack, mid, kind=kind)
    if kind == "phone":
        return [pack_view(row, withdrawn) for row in db.scalars(query)]
    query = query.add_columns(inquiry_exclusions(mid, Pack.last_inquiry_id).scalar_subquery())
    return [pack_view(row, withdrawn, matches)
            for row, matches in db.execute(query)]


def create_pack(db, mid, kind, body):
    withdrawn = crm.withdrawn_phones(db, mid)
    count, last_id, filtered = body.count, None, None
    if kind == "phone":
        if body.phones is None and not count:
            fail(40001, "请提供号码名单或有效人数")
        summary = crm.marketing_list(body.phones, count, withdrawn)
        filtered, excluded = summary["filtered_phones"], summary["excluded_opt_out_count"]
        count = summary["count"] + excluded if filtered is not None else count
    elif count is None:
        count, last_id = db.execute(select(func.count(Inquiry.phone.distinct()),
                                           func.coalesce(func.max(Inquiry.id), 0)).filter_by(merchant_id=mid)).one()
        excluded = db.scalar(inquiry_exclusions(mid, last_id))
    else:
        excluded = len(withdrawn)
    row = add(db, Pack, mid, kind=kind, name=body.name, source_desc=body.source_desc, last_inquiry_id=last_id,
              submitted_count=count, filtered_phones=filtered, excluded_opt_out_count=excluded)
    return pack_view(row, withdrawn, excluded)


@router.get("/phone-packs")
def phone_packs(db: DB, who: Principal):
    return packs(db, who.merchant_id, "phone")


@router.post("/phone-packs")
def add_phone_pack(body: PhonePack, db: DB, who: Principal):
    return create_pack(db, who.merchant_id, "phone", body)


@router.get("/customer-packs")
def customer_packs(db: DB, who: Principal):
    return packs(db, who.merchant_id, "customer")


@router.post("/customer-packs")
def add_customer_pack(body: CustomerPack, db: DB, who: Principal):
    return create_pack(db, who.merchant_id, "customer", body)


@router.get("/miniapp")
def miniapp(db: DB, who: Principal):
    row = db.get(Miniapp, who.merchant_id)
    return masked(row.config) if row else {"store_name": who.merchant.name, "products": [], "homepage": {}}


@router.put("/miniapp")
def update_miniapp(body: dict, db: DB, who: Principal):
    row = db.get(Miniapp, who.merchant_id)
    if not row:
        row = Miniapp(merchant_id=who.merchant_id, config=miniapp(db, who))
        db.add(row)
    row.config = merge_config(row.config, body)
    return masked(row.config)


@router.get("/radar")
def radar(db: DB, who: Principal):
    query = scoped(Visit, who.merchant_id).order_by(None).order_by(Visit.visit_date.desc(), Visit.id.desc())
    return [view(row) for row in db.scalars(query)]


@router.get("/inquiries")
def inquiries(db: DB, who: Principal):
    return [view(row) for row in db.scalars(scoped(Inquiry, who.merchant_id))]


@router.post("/inquiries")
def add_inquiry(body: InquiryInput, db: DB, who: Principal):
    return view(add(db, Inquiry, who.merchant_id, **body.model_dump()))


@router.post("/inquiries/{inquiry_id}/to-crm")
def sync_inquiry(inquiry_id: int, db: DB, who: Principal):
    check_app(db, who.merchant, "crm")
    row = owned(db, Inquiry, who.merchant_id, inquiry_id)
    # The request's writer transaction serializes the check, creation and link update.
    if row.synced_crm_lead_id is None:
        lead = crm.create_lead(db, who.merchant_id, name=row.visitor_name, phone=row.phone,
                               demand=row.content, source="map_leads")
        row.synced_crm_lead_id = lead.id
    return {**view(row), "crm_lead_id": row.synced_crm_lead_id}


def seed(db, merchant):
    mid = merchant.id
    if db.scalar(select(Visit.id).filter_by(merchant_id=mid).limit(1)):
        return
    coffee = merchant.user.username == "coffee_direct"
    products = ("燕麦拿铁", "周末下午茶", "双人手冲课") if coffee else ("断桥铝窗", "静音推拉门", "阳台封窗")
    if not db.get(Miniapp, mid):
        db.add(Miniapp(merchant_id=mid, config={
            "store_name": merchant.name, "products": [{"name": name} for name in products],
            "homepage": {"title": "本周咖啡推荐" if coffee else "体验展厅预约量尺"}}))
    for i, event in enumerate(("浏览详情", "收藏商品", "查看门店", "分享商品", "浏览详情", "咨询门店")):
        add(db, Visit, mid, visit_date=(now().date() - timedelta(days=i // 2)).isoformat(),
            product_name=products[i % 3], action_type=event, event_count=18 - 3 * i, stay_sec=42 + i * 8)
    for i, (visitor, drinks, windows) in enumerate((
            ("陈女士", "周五下午可以预订八人座吗？", "想约周末上门量尺，请回电。"),
            ("林先生", "双人手冲课还有名额吗？", "儿童房能加装防护栏吗？"))):
        add(db, Inquiry, mid, visitor_name=visitor, phone=f"186510{mid:02}{i:03}", content=drinks if coffee else windows)
    create_pack(db, mid, "phone", PhonePack(name="到店会员回访", source_desc="会员已授权接收门店活动通知", count=86))
    create_pack(db, mid, "customer", CustomerPack(name="小程序咨询客户"))
