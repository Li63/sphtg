"""Merchant map searches, consent-aware lists and miniapp inquiries."""
import os
from datetime import timedelta
from typing import Literal

from fastapi import APIRouter, Query
from pydantic import Field
from sqlalchemy import JSON, ForeignKey, func, inspect, select, text
from sqlalchemy.orm import Mapped, mapped_column

from . import amap, crm, moments_ad
from .amap import Search
from .commerce import masked, merge_config
from .core import Base, check_app, fail, now
from .map_phones import export_pack, pack_contacts, split_phones
from .merchant_settings import MerchantSettings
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
    poi_details: Mapped[dict] = mapped_column(JSON, default=dict)
    # Null marks a manually supplied total. A generated pack freezes its inquiry population.
    last_inquiry_id: Mapped[int | None]


def migrate(db):
    columns = inspect(db.connection()).get_columns("map_packs")
    if "poi_details" not in {field["name"] for field in columns}:
        db.execute(text("ALTER TABLE map_packs ADD COLUMN poi_details JSON NOT NULL DEFAULT '{}'"))
    moments_ad.migrate(db)


class InquiryInput(Input):
    visitor_name: Name
    phone: crm.Phone
    content: str = Field(min_length=1)


class PhonePack(Input):
    name: Name
    source_desc: str = "地图商圈采集"
    count: int | None = Field(default=None, strict=True, ge=0, le=2_147_483_647)
    phones: list[str] | None = Field(default=None, max_length=100000)
    pois: list[dict] | None = Field(default=None, max_length=10000)


class CustomerPack(Input):
    name: Name
    source_desc: str = Field(default="小程序主动咨询客户，仅用于售后跟进", min_length=1)
    count: int | None = Field(default=None, strict=True, ge=0, le=2_147_483_647)


@router.get("/sdk-config")
def sdk_config(db: DB, who: Principal):
    row = db.get(MerchantSettings, who.merchant_id)
    return {"provider": row.provider if row else "amap", "browser_key": row.browser_key if row else "",
            "browser_security_code": row.browser_security_code if row else "",
            "has_server_key": bool(row and row.server_key)}


@router.post("/search-pois")
def search_pois(body: Search, db: DB, who: Principal):
    mid = who.merchant_id
    row = db.get(MerchantSettings, mid)
    key = row.server_key if row and row.provider == "amap" else ""
    if key and os.getenv("LAIKE_OFFLINE") != "1":
        # Do not hold a database transaction for the duration of remote requests.
        db.rollback()
        center, items = amap.search(body, key)
        check_app(db, who.merchant, "map_leads")
        mode, message = "amap_live", "来自高德地图的实时检索结果"
    else:
        center, items = amap.demo(body)
        mode, message = "demo", "当前为离线演示，商家及号码均为模拟数据，请勿用于实际投放"
    phones = {number for poi in items for number in poi["mobiles"]}
    excluded = phones & crm.withdrawn_phones(db, mid)
    return {"mode": mode, "message": message, "shape": body.shape,
            "center": {"lng": center[0], "lat": center[1]}, "items": items, "total_pois": len(items),
            "valid_mobile_count": len(phones) - len(excluded), "excluded_opt_out_count": len(excluded)}


@router.get("/suggest")
def suggest_places(db: DB, who: Principal, keyword: str = Query(min_length=1, max_length=120),
                   city: str = Query(default="", max_length=120)):
    check_app(db, who.merchant, "map_leads")
    keyword, city = keyword.strip(), city.strip()
    if not keyword:
        fail(40001, "请输入目标地点")
    row = db.get(MerchantSettings, who.merchant_id)
    key = row.server_key if row and row.provider == "amap" else ""
    if key and os.getenv("LAIKE_OFFLINE") != "1":
        db.rollback()
        items = amap.suggest(keyword, city, key)
        check_app(db, who.merchant, "map_leads")
        return {"mode": "amap_live", "items": items}
    return {"mode": "demo", "items": amap.demo_suggestions(keyword, city)}


def phone_summary(row, withdrawn):
    # Re-normalize lists saved before v3 and re-apply withdrawals at every delivery boundary.
    phones = split_phones(row.filtered_phones)[0] if row.filtered_phones is not None else None
    summary = crm.marketing_list(phones, row.submitted_count, withdrawn, row.excluded_opt_out_count)
    return {**summary, "valid_mobile_count": len(summary["filtered_phones"] or [])}


def pack_view(row, withdrawn, matches=None):
    if row.kind == "phone":
        summary = phone_summary(row, withdrawn)
        summary["mobiles_preview"] = (summary["filtered_phones"] or [])[:10]
    elif row.last_inquiry_id is not None:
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
    count, last_id, filtered, details = body.count, None, None, {}
    if kind == "phone":
        if body.phones is None and body.pois is None:
            if not count:
                fail(40001, "请提供号码名单或有效人数")
            excluded = len(withdrawn)
        else:
            phones, shops = pack_contacts(body.phones, body.pois)
            count = len(phones)
            summary = crm.marketing_list(phones, count, withdrawn)
            filtered, excluded = summary["filtered_phones"], summary["excluded_opt_out_count"]
            details = {phone: shops[phone] for phone in filtered if phone in shops}
    elif count is None:
        count, last_id = db.execute(select(func.count(Inquiry.phone.distinct()),
                                           func.coalesce(func.max(Inquiry.id), 0)).filter_by(merchant_id=mid)).one()
        excluded = db.scalar(inquiry_exclusions(mid, last_id))
    else:
        excluded = len(withdrawn)
    row = add(db, Pack, mid, kind=kind, name=body.name, source_desc=body.source_desc, last_inquiry_id=last_id,
              submitted_count=count, filtered_phones=filtered, excluded_opt_out_count=excluded, poi_details=details)
    return pack_view(row, withdrawn, excluded)


@router.get("/phone-packs")
def phone_packs(db: DB, who: Principal):
    return packs(db, who.merchant_id, "phone")


@router.post("/phone-packs")
def add_phone_pack(body: PhonePack, db: DB, who: Principal):
    return create_pack(db, who.merchant_id, "phone", body)


def _deliverable(db, mid, pack_id):
    row = owned(db, Pack, mid, pack_id)
    if row.kind != "phone":
        fail(40004)
    summary = phone_summary(row, crm.withdrawn_phones(db, mid))
    if not summary["filtered_phones"]:
        fail(40001, "此包没有可用的手机号，请先导入已授权的有效号码")
    return row, summary


@router.get("/phone-packs/{pack_id}/export")
def download(pack_id: int, db: DB, who: Principal,
             format: Literal["tencent_md5", "tencent_sha256", "tencent_zip", "csv"] = "tencent_md5"):
    row, summary = _deliverable(db, who.merchant_id, pack_id)
    return export_pack(row, summary["filtered_phones"], format)


@router.post("/phone-packs/{pack_id}/push-to-moments")
def push_to_moments(pack_id: int, db: DB, who: Principal):
    check_app(db, who.merchant, "moments_ad")
    row, summary = _deliverable(db, who.merchant_id, pack_id)
    return moments_ad.save_audience(db, who.merchant_id, row.name, "", summary, source_pack_id=row.id)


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
