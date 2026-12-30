"""Merchant CRM. Attribution follows the original contact order, even after a reverse merge."""
import re
from typing import Annotated, Literal

from fastapi import APIRouter, Query
from pydantic import AfterValidator, AliasChoices, Field
from sqlalchemy import ForeignKey, Index, case, exists, func, or_, select, update
from sqlalchemy.orm import Mapped, column_property, mapped_column, relationship

from .core import Base, beijing, fail, stamp
from .offline import DB, Identifier, Input, Name, Owned, Principal, add, owned, scoped, target, view

router = APIRouter(prefix="/api/v1/merchant/crm", tags=["CRM 线索与客户"])


class Withdrawal(Base):
    """Consent follows a phone, not a single lead. Correcting a phone must not erase its history."""
    __tablename__ = "crm_withdrawals"
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), primary_key=True)
    phone: Mapped[str] = mapped_column(primary_key=True)
    created_at: Mapped[str] = mapped_column(default=stamp)


class Touch(Owned, Base):
    __tablename__ = "crm_touches"
    lead_id: Mapped[int] = mapped_column(ForeignKey("crm_leads.id"), index=True)
    source: Mapped[str]


class CrmLead(Owned, Base):
    __tablename__ = "crm_leads"
    __table_args__ = (Index("ix_crm_phone", "merchant_id", "phone", "merged_into_id"),)
    name: Mapped[str]
    phone: Mapped[str]
    source: Mapped[str]
    stage: Mapped[str] = mapped_column(default="lead")
    owner_name: Mapped[str] = mapped_column(default="")
    demand: Mapped[str] = mapped_column(default="")
    next_followup_at: Mapped[str | None]
    merged_into_id: Mapped[int | None] = mapped_column(ForeignKey("crm_leads.id"))
    touches: Mapped[list[Touch]] = relationship(order_by=Touch.id, lazy="selectin")


CrmLead.marketing_opt_out = column_property(exists().where(
    Withdrawal.merchant_id == CrmLead.merchant_id, Withdrawal.phone == CrmLead.phone))


class Followup(Owned, Base):
    __tablename__ = "crm_followups"
    lead_id: Mapped[int] = mapped_column(ForeignKey("crm_leads.id"), index=True)
    content: Mapped[str]
    next_followup_at: Mapped[str | None]


def normalize_phone(value):
    phone = re.sub(r"[\s()（）-]", "", value)
    if not phone or not any(ch.isdigit() for ch in phone):
        raise ValueError("请填写联系电话")
    return re.sub(r"^(?:\+86|0086)(?=1[0-9]{10}$)", "", phone)


Phone = Annotated[str, Field(min_length=1, max_length=40), AfterValidator(normalize_phone)]
Stage = Literal["lead", "customer", "won", "pool"]


class LeadInput(Input):
    name: Name
    phone: Phone
    source: Name
    owner_name: str = Field(default="", max_length=120)
    demand: str = ""


class LeadUpdate(Input):
    id: Identifier | None = None
    name: Name | None = None
    phone: Phone | None = None
    source: Name | None = None
    owner_name: str | None = Field(default=None, max_length=120)
    demand: str | None = None
    stage: Stage | None = None
    next_followup_at: str | None = None


class Batch(Input):
    items: list[LeadInput] = Field(min_length=1, max_length=1000)


class Merge(Input):
    primary_id: Identifier
    duplicate_id: Identifier


class Assignment(Input):
    owner_name: Name


class Communication(Input):
    content: str = Field(min_length=1, validation_alias=AliasChoices("content", "note", "remark"))
    next_followup_at: str | None = None


class Conversion(Input):
    stage: Literal["customer", "won"]


def create_lead(db, merchant_id, *, name, phone, source, demand="", owner_name=""):
    return add(db, CrmLead, merchant_id, name=name, phone=normalize_phone(phone), source=source,
               demand=demand, owner_name=owner_name, touches=[Touch(merchant_id=merchant_id, source=source)])


def opt_out_count(db, merchant_id):
    return db.scalar(select(func.count(CrmLead.phone.distinct())).filter_by(
        merchant_id=merchant_id, merged_into_id=None).where(CrmLead.marketing_opt_out))


def withdrawn_phones(db, mid):
    # Withdrawal is also the source of CrmLead.marketing_opt_out. Retain opt-outs
    # for old numbers after a contact is edited or merged.
    return set(db.scalars(select(Withdrawal.phone).filter_by(merchant_id=mid)))


def marketing_list(phones, count, withdrawn, previously_excluded=0):
    if phones is None:
        # A manually reported total contains no evidence of overlap.
        return {"count": count, "filtered_phones": None, "excluded_opt_out_count": len(withdrawn)}
    unique = dict.fromkeys(phones)
    valid = [phone for phone in unique if phone not in withdrawn]
    return {"count": len(valid), "filtered_phones": valid,
            "excluded_opt_out_count": previously_excluded + len(unique) - len(valid)}


def active_lead(db, mid, lead_id):
    row = owned(db, CrmLead, mid, lead_id)
    if row.merged_into_id is not None:
        fail(40004)
    return row


def lead_view(row):
    result = view(row)
    result.pop("merged_into_id")
    result["marketing_opt_out"] = row.marketing_opt_out
    result["sources"] = list(dict.fromkeys(t.source for t in sorted(row.touches, key=lambda t: t.id)))
    return result


def withdraw(db, row):
    key = row.merchant_id, row.phone
    if db.get(Withdrawal, key) is None:
        add(db, Withdrawal, row.merchant_id, phone=row.phone)
    db.expire(row, ["marketing_opt_out"])


@router.get("/overview")
def overview(db: DB, who: Principal, attribution: Literal["first_touch", "last_touch"] = "first_touch"):
    pick = func.min if attribution == "first_touch" else func.max
    # One contact contributes to exactly one channel. A won duplicate outranks a customer.
    contacts = (select(pick(Touch.id).label("touch"),
                       func.max(case((CrmLead.stage == "won", 2), (CrmLead.stage == "customer", 1),
                                     else_=0)).label("stage"))
                .join_from(CrmLead, Touch, Touch.lead_id == CrmLead.id)
                .where(CrmLead.merchant_id == who.merchant_id, CrmLead.merged_into_id.is_(None),
                       Touch.merchant_id == who.merchant_id)
                .group_by(CrmLead.phone).subquery())
    channels = db.execute(select(Touch.source, func.count(),
                                 func.sum(case((contacts.c.stage == 1, 1), else_=0)),
                                 func.sum(case((contacts.c.stage == 2, 1), else_=0)))
                          .join(contacts, contacts.c.touch == Touch.id)
                          .group_by(Touch.source).order_by(Touch.source)).all()
    return {"lead_count": sum(row[1] for row in channels), "customer_count": sum(row[2] for row in channels),
            "won_count": sum(row[3] for row in channels), "opt_out_count": opt_out_count(db, who.merchant_id),
            "channel_stats": [{"source": source, "lead_count": count, "won_count": won}
                              for source, count, _, won in channels]}


@router.get("/leads")
def leads(db: DB, who: Principal, keyword: str = "", stage: Stage | Literal[""] = ""):
    query = scoped(CrmLead, who.merchant_id, merged_into_id=None)
    if stage:
        query = query.where(CrmLead.stage == stage)
    if keyword.strip():
        query = query.where(or_(*(column.icontains(keyword.strip(), autoescape=True)
                                  for column in (CrmLead.name, CrmLead.phone, CrmLead.demand))))
    return [lead_view(row) for row in db.scalars(query)]


def register(db, mid, body):
    previous = db.scalar(select(func.min(CrmLead.id)).filter_by(
        merchant_id=mid, phone=body.phone, merged_into_id=None))
    return create_lead(db, mid, **body.model_dump()), previous


@router.post("/leads")
def new_lead(body: LeadInput, db: DB, who: Principal):
    row, previous = register(db, who.merchant_id, body)
    return {**lead_view(row), "duplicate_hint": previous is not None, "duplicate_lead_id": previous}


@router.post("/leads/import")
def import_leads(body: Batch, db: DB, who: Principal):
    duplicates = sum(register(db, who.merchant_id, item)[1] is not None for item in body.items)
    return {"imported_count": len(body.items), "duplicate_count": duplicates}


@router.put("/leads")
@router.put("/leads/{lead_id}")
def edit_lead(body: LeadUpdate, db: DB, who: Principal, lead_id: int | None = None,
              query_id: int | None = Query(default=None, alias="id")):
    row = active_lead(db, who.merchant_id, target(lead_id, query_id, body.id))
    withdrawn = row.marketing_opt_out
    if body.source and body.source != row.source:
        row.touches.append(Touch(merchant_id=who.merchant_id, source=body.source))
    for key, value in body.model_dump(exclude_none=True, exclude={"id", "next_followup_at"}).items():
        setattr(row, key, value)
    if "next_followup_at" in body.model_fields_set:
        row.next_followup_at = beijing(body.next_followup_at).isoformat() if body.next_followup_at else None
    if row.stage == "pool":
        row.owner_name = ""
    db.flush()
    if withdrawn and body.phone:
        withdraw(db, row)
    return lead_view(row)


@router.post("/leads/merge")
def merge(body: Merge, db: DB, who: Principal):
    if body.primary_id == body.duplicate_id:
        fail(40001, "请选择两条不同的线索")
    mid = who.merchant_id
    primary, duplicate = (active_lead(db, mid, key) for key in (body.primary_id, body.duplicate_id))
    if duplicate.marketing_opt_out:
        withdraw(db, primary)
    primary.touches.extend(duplicate.touches)
    primary.demand = "\n".join(dict.fromkeys(filter(None, [primary.demand, duplicate.demand])))
    if duplicate.stage == "won" or (duplicate.stage == "customer" and primary.stage in {"lead", "pool"}):
        primary.stage = duplicate.stage
    primary.next_followup_at = primary.next_followup_at or duplicate.next_followup_at
    duplicate.merged_into_id = primary.id
    # Keep all inbound references live in this transaction, including on subsequent merges.
    from .geo_models import GeoLead
    from .map_leads import Inquiry
    for model, link in ((Followup, Followup.lead_id), (GeoLead, GeoLead.crm_lead_id),
                        (Inquiry, Inquiry.synced_crm_lead_id)):
        db.execute(update(model).where(model.merchant_id == mid, link == duplicate.id).values({link: primary.id}))
    return lead_view(primary)


@router.post("/leads/{lead_id}/assign")
def assign(lead_id: int, body: Assignment, db: DB, who: Principal):
    row = active_lead(db, who.merchant_id, lead_id)
    row.owner_name = body.owner_name
    if row.stage == "pool":
        row.stage = "lead"
    return lead_view(row)


@router.post("/leads/{lead_id}/reclaim")
def reclaim(lead_id: int, db: DB, who: Principal):
    row = active_lead(db, who.merchant_id, lead_id)
    row.stage, row.owner_name = "pool", ""
    return lead_view(row)


@router.post("/leads/{lead_id}/followups")
def followup(lead_id: int, body: Communication, db: DB, who: Principal):
    row = active_lead(db, who.merchant_id, lead_id)
    row.next_followup_at = beijing(body.next_followup_at).isoformat() if body.next_followup_at else None
    return view(add(db, Followup, who.merchant_id, lead_id=row.id, content=body.content,
                    next_followup_at=row.next_followup_at))


@router.post("/leads/{lead_id}/convert")
def convert(lead_id: int, body: Conversion, db: DB, who: Principal):
    row = active_lead(db, who.merchant_id, lead_id)
    row.stage = body.stage
    return lead_view(row)


@router.post("/leads/{lead_id}/opt-out")
def opt_out(lead_id: int, db: DB, who: Principal):
    row = active_lead(db, who.merchant_id, lead_id)
    withdraw(db, row)
    return lead_view(row)


def seed(db, merchant):
    mid = merchant.id
    if db.scalar(select(CrmLead.id).filter_by(merchant_id=mid).limit(1)):
        return
    coffee = merchant.user.username == "coffee_direct"
    for i, (name, stage, source, drinks, windows) in enumerate((
            ("杨女士", "won", "geo", "周五会议茶歇，预订 30 杯拿铁", "卧室隔音窗已安装，等待回访"),
            ("何先生", "customer", "moments_ad", "咨询公司月度咖啡卡", "预约上门量尺并核对五金规格"),
            ("苏女士", "lead", "map_leads", "询问周末拉花体验课", "咨询阳台封窗工期"),
            ("戴先生", "pool", "offline", "手冲豆到货提醒", "老房换窗方案"),
            ("梁女士", "customer", "live", "保留历史订单，仅售后联系", "仅接收安装售后通知"))):
        row = create_lead(db, mid, name=name, phone=f"188700{mid:02}{i:03}", source=source,
                          owner_name="门店销售小刘" if stage != "pool" else "", demand=drinks if coffee else windows)
        row.stage = stage
        if source == "live":
            withdraw(db, row)
