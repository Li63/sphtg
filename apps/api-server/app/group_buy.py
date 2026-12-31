"""Merchant and public group-buy entry points, appointment workflow and demo data."""
import json
from datetime import date, timedelta
from secrets import token_hex

from fastapi import APIRouter
from pydantic import AliasChoices, Field, ValidationError
from sqlalchemy import select, update

from . import group_buy_members, group_buy_sales as sales, group_buy_sales_catalog as catalog
from .commerce import Id, Name, add, fields, listing, owned
from .core import Merchant, check_app, fail, now, stamp
from .group_buy_models import (
    Booking, BookingForm, BookingRecord, BookingSlot, Category, Order, Product, Store, Verifier,
)
from .group_buy_sales_catalog import DB, Input, User, active_store, form_view

router = APIRouter(prefix="/api/v1/merchant/group-buy", tags=["视频号团购"])
router.include_router(catalog.router)
router.include_router(sales.router)
customer_router = APIRouter(prefix="/api/v1/customer/group-buy", tags=["顾客团购"])
customer_router.include_router(sales.customer_router)


class Appointment(sales.Visitor):
    form_id: Id = Field(validation_alias=AliasChoices("form_id", "booking_form_id"))
    booking_date: date = Field(validation_alias=AliasChoices("booking_date", "date"))
    slot: Name = Field(validation_alias=AliasChoices("slot", "time_slot"))
    fields: dict[Name, str | int] = Field(default_factory=dict, max_length=50,
                                        validation_alias=AliasChoices("fields", "form_data", "field_values"))
    name: str = Field(default="", validation_alias=AliasChoices("name", "customer_name"))
    phone: str = Field(default="", validation_alias=AliasChoices("phone", "customer_phone"))


class Reschedule(Input):
    new_date: date
    new_slot: Name


class BookingVerification(sales.Verification):
    booking_code: Name


def check_replay(db, path, body):
    """A saved customer response never bypasses current grant or resource ownership checks."""
    try:
        if path.endswith("/orders"):
            data = sales.Purchase.model_validate(body)
            row = sales.public_resource(db, Product, data.product_id, data.merchant_id, data.member_id)
        elif path.endswith("/bookings"):
            data = Appointment.model_validate(body)
            row = sales.public_resource(db, BookingForm, data.form_id, data.merchant_id, data.member_id)
        elif path.endswith("/refund-apply"):
            data = sales.Refund.model_validate(body or {})
            return sales.customer_order(db, path.split("/")[-2], data.merchant_id, data.customer_id).merchant_id
        else:
            fail(40004)
    except ValidationError:
        fail(40001, "提交字段格式无效")
    if data.store_id is not None:
        owned(db, Store, row.merchant_id, data.store_id)
    return row.merchant_id


@customer_router.get("/store/{merchant_id}")
def storefront(db: DB, merchant_id: int, member_id: int | None = None, booking_date: date | None = None):
    merchant = db.get(Merchant, merchant_id)
    check_app(db, merchant, "group_buy")
    db.info["media_scene"] = (merchant_id, 0)
    stores = list(db.scalars(select(Store).filter_by(
        merchant_id=merchant_id, enabled=True).order_by(Store.is_branch, Store.id)))
    store_ids = {store.id for store in stores}
    products = db.scalars(select(Product).filter_by(merchant_id=merchant_id, status="on_sale").order_by(Product.id))
    categories = db.scalars(select(Category).filter_by(merchant_id=merchant_id).order_by(Category.sort_order, Category.id))
    forms = db.scalars(select(BookingForm).where(BookingForm.merchant_id == merchant_id,
                                                  BookingForm.store_id.in_(store_ids)).order_by(BookingForm.id))
    dated = [form_view(form, booking_date.isoformat() if booking_date else None, public=True) for form in forms]
    return {
        "merchant_id": merchant_id, "merchant_name": merchant.name, "stores": [fields(row) for row in stores],
        "categories": [fields(row) for row in categories],
        "products": [fields(row) for row in products if store_ids and (
            not row.applicable_store_ids or store_ids.intersection(row.applicable_store_ids))],
        "booking_forms": [row for row in dated if row["available_dates"]],
        **group_buy_members.storefront(db, merchant_id, member_id),
    }


def occupy(db, form_id, day, slot):
    if day < now().date().isoformat():
        fail(40001, "不能预约过去的日期")
    updated = db.execute(update(BookingSlot).where(
        BookingSlot.form_id == form_id, BookingSlot.booking_date == day, BookingSlot.slot == slot,
        BookingSlot.booked < BookingSlot.capacity).values(booked=BookingSlot.booked + 1))
    if updated.rowcount != 1:
        fail(40001, "该日期或时段未开放或已满")


NAME_KEYS = ("name", "customer_name", "姓名", "联系人")
PHONE_KEYS = ("phone", "customer_phone", "手机号", "手机", "联系电话", "电话")


def contact_value(values, aliases):
    return next((values[key] for key in aliases if values.get(key)), "")


def booking_view(row):
    result = fields(row)
    result.pop("customer_key")
    return {**result, "customer_name": contact_value(row.fields, NAME_KEYS),
            "customer_phone": contact_value(row.fields, PHONE_KEYS), "time_slot": row.slot}


@customer_router.post("/bookings")
def book(db: DB, body: Appointment):
    form = sales.public_resource(db, BookingForm, body.form_id, body.merchant_id, body.member_id)
    mid = form.merchant_id
    if body.store_id is not None and body.store_id != form.store_id:
        fail(40001, "预约项目不属于该门店")
    store = active_store(db, mid, form.store_id)
    values = dict(body.fields)
    if body.name:
        values.setdefault("name", body.name)
    if body.phone:
        values.setdefault("phone", body.phone)
    for key in form.required_fields:
        if key in NAME_KEYS:
            values.setdefault(key, contact_value(values, NAME_KEYS))
        elif key in PHONE_KEYS:
            values.setdefault(key, contact_value(values, PHONE_KEYS))
        if key not in values or not str(values[key]).strip():
            fail(40001, f"请填写预约必填项：{key}")
    day = body.booking_date.isoformat()
    booking_no = "BK" + token_hex(16).upper()
    # Without a visitor ID use the submitted contact, or the anonymous request key when no contact is required.
    contact = contact_value(values, PHONE_KEYS)
    fallback = contact or db.info.get("idempotency_key") or json.dumps(values, sort_keys=True)
    identity = body.key(mid, fallback)
    if db.scalar(select(Booking.id).filter_by(form_id=form.id, booking_date=day, slot=body.slot, customer_key=identity)):
        fail(40009, "已预约该时段")
    occupy(db, form.id, day, body.slot)
    booking = add(db, Booking(merchant_id=mid, form_id=form.id, store_id=store.id, service_name=form.service_name,
                              booking_no=booking_no, booking_code="B-" + token_hex(10).upper(), booking_date=day,
                              slot=body.slot, fields=values, customer_key=identity))
    return {**booking_view(booking), "store_name": store.name, "address": store.address}


@router.get("/bookings")
def bookings(db: DB, user: User, booking_date: date | None = None, store_id: int | None = None,
             status: str = "", page: int = 1, page_size: int = 20):
    filters = []
    if booking_date:
        filters.append(Booking.booking_date == booking_date.isoformat())
    if store_id is not None:
        filters.append(Booking.store_id == store_id)
    if status:
        filters.append(Booking.status == status)
    return listing(db, Booking, user.merchant_id, page, page_size, *filters, serialize=booking_view)


@router.post("/bookings/{booking_no}/reschedule")
def reschedule(db: DB, user: User, booking_no: str, body: Reschedule):
    booking = db.scalar(select(Booking).filter_by(merchant_id=user.merchant_id, booking_no=booking_no).with_for_update())
    if not booking:
        fail(40004)
    if booking.status != "booked":
        fail(40001, "仅待履约预约可改期")
    active_store(db, booking.merchant_id, booking.store_id)
    day = body.new_date.isoformat()
    if (day, body.new_slot) != (booking.booking_date, booking.slot):
        # Claim first. Failure here or on either following write rolls back the whole transaction.
        occupy(db, booking.form_id, day, body.new_slot)
        released = db.execute(update(BookingSlot).where(
            BookingSlot.form_id == booking.form_id, BookingSlot.booking_date == booking.booking_date,
            BookingSlot.slot == booking.slot, BookingSlot.booked > 0).values(booked=BookingSlot.booked - 1))
        if released.rowcount != 1:
            fail(40001, "原预约名额状态异常")
        booking.booking_date, booking.slot, booking.rescheduled_at = day, body.new_slot, stamp()
        db.flush()
    return booking_view(booking)


@router.post("/verify/booking")
def verify_booking(db: DB, user: User, body: BookingVerification):
    mid = user.merchant_id
    name = sales.verifier(db, user, body)
    booking = db.scalar(select(Booking).filter_by(merchant_id=mid, booking_code=body.booking_code).with_for_update())
    if not booking:
        if db.scalar(select(Order.id).filter_by(merchant_id=mid, voucher_code=body.booking_code)):
            fail(40001, "团购券请到团购核销台办理")
        fail(40004, "未找到预约码")
    if body.store_id != booking.store_id:
        fail(40001, "预约仅限所选门店核销")
    if booking.status != "booked":
        fail(40001, "预约已核销或不可用")
    booking.status, booking.verified_at = "verified", stamp()
    record = add(db, BookingRecord(merchant_id=mid, store_id=body.store_id, booking_no=booking.booking_no,
                                   booking_date=booking.booking_date, slot=booking.slot, verifier_name=name,
                                   verified_at=booking.verified_at))
    return {**fields(record), "status": booking.status}


@router.get("/verify/booking-records")
def booking_records(db: DB, user: User, booking_no: str = "", store_id: int | None = None, start_date: date | None = None,
                    end_date: date | None = None, page: int = 1, page_size: int = 20):
    filters = sales.record_filters(BookingRecord, store_id, start_date, end_date)
    if booking_no:
        filters.append(BookingRecord.booking_no == booking_no)
    return listing(db, BookingRecord, user.merchant_id, page, page_size, *filters)


def seed(db, merchant):
    mid = merchant.id
    if db.scalar(select(Store.id).filter_by(merchant_id=mid)):
        return
    coffee = merchant.user.username == "coffee_direct"
    brand = "拾光咖啡" if coffee else "静界门窗"
    store = add(db, Store(merchant_id=mid, name=brand + "总店", address="迎宾路 18 号", business_hours="09:00–20:00",
                          phone="010-55550001" if coffee else "010-55550002"))
    add(db, Store(merchant_id=mid, name=brand + "公园分店", address="公园路 8 号", business_hours="10:00–19:00",
                  is_branch=True, parent_store_id=store.id))
    add(db, Verifier(merchant_id=mid, employee_name="前台", store_ids=[store.id]))
    category = add(db, Category(merchant_id=mid, name="双人套餐"))
    product = add(db, Product(merchant_id=mid, category_id=category.id, title=brand + " · 双人餐",
                              content_desc="两杯手冲咖啡、两份三明治和一份甜品", price_fen=6800,
                              original_price_fen=9600, stock=100, applicable_store_ids=[store.id],
                              usage_rules="仅限总店堂食，出示团购券核销", valid_days=30))
    sales.purchase(db, product, sales.Purchase(product_id=product.id, store_id=store.id),
                   demo_code="V-COFFEE-001" if coffee else "V-WINDOW-001")
    today = now().date()  # One Beijing date for the whole batch, even if seeding crosses midnight.
    days = [(today + timedelta(days=i)).isoformat() for i in range(1, 15)]
    catalog.save(db, BookingForm(merchant_id=mid), {
        "store_id": store.id, "service_name": "咖啡馆人像约拍" if coffee else "门窗量尺咨询",
        "available_dates": days, "time_slots": [
            {"slot": slot, "capacity": 2} for slot in ("10:00", "14:00", "10:00-12:00", "14:00-16:00")
        ],
        "required_fields": ["name", "phone"],
    })
