"""Merchant-owned group-buy resources and immutable sale terms."""
from __future__ import annotations

from sqlalchemy import JSON, BigInteger, CheckConstraint, ForeignKey, ForeignKeyConstraint, UniqueConstraint, inspect, text
from sqlalchemy.orm import Mapped, mapped_column, relationship

from .commerce import TenantRow
from .core import Base, stamp


class Store(TenantRow, Base):
    __tablename__ = "group_buy_stores"
    __table_args__ = (UniqueConstraint("merchant_id", "name"),)
    name: Mapped[str]
    is_branch: Mapped[bool] = mapped_column(default=False)
    parent_store_id: Mapped[int | None] = mapped_column(ForeignKey("group_buy_stores.id"))
    address: Mapped[str] = mapped_column(default="")
    lng: Mapped[float | None]
    lat: Mapped[float | None]
    business_hours: Mapped[str] = mapped_column(default="")
    phone: Mapped[str] = mapped_column(default="")
    enabled: Mapped[bool] = mapped_column(default=True)


class Verifier(TenantRow, Base):
    __tablename__ = "group_buy_verifiers"
    __table_args__ = (UniqueConstraint("merchant_id", "employee_name"),)
    employee_name: Mapped[str]
    phone: Mapped[str] = mapped_column(default="")
    miniapp_member_id: Mapped[int | None] = mapped_column(ForeignKey("group_buy_members.id"))
    store_ids: Mapped[list] = mapped_column(JSON)
    enabled: Mapped[bool] = mapped_column(default=True)


class Category(TenantRow, Base):
    __tablename__ = "group_buy_categories"
    __table_args__ = (UniqueConstraint("merchant_id", "name"),)
    name: Mapped[str]
    sort_order: Mapped[int] = mapped_column(default=0)


class Product(TenantRow, Base):
    __tablename__ = "group_buy_products"
    __table_args__ = (CheckConstraint("stock >= 0 AND price_fen > 0 AND valid_days > 0"), {"sqlite_autoincrement": True})
    category_id: Mapped[int | None] = mapped_column(ForeignKey("group_buy_categories.id"))
    title: Mapped[str]
    content_desc: Mapped[str] = mapped_column(default="")
    cover_image_url: Mapped[str] = mapped_column(default="")
    detail_images: Mapped[list[str]] = mapped_column(JSON, default=list)
    price_fen: Mapped[int] = mapped_column(BigInteger)
    original_price_fen: Mapped[int] = mapped_column(BigInteger)
    stock: Mapped[int] = mapped_column(BigInteger)
    applicable_store_ids: Mapped[list] = mapped_column(JSON, default=list)
    usage_rules: Mapped[str] = mapped_column(default="")
    valid_days: Mapped[int] = mapped_column(default=30)
    status: Mapped[str] = mapped_column(default="on_sale")


class Order(TenantRow, Base):
    __tablename__ = "group_buy_orders"
    __table_args__ = (
        CheckConstraint("quantity > 0 AND used_count BETWEEN 0 AND quantity"),
        CheckConstraint("unit_price_fen > 0 AND amount_fen = unit_price_fen * quantity"),
    )
    order_no: Mapped[str] = mapped_column(unique=True)
    voucher_code: Mapped[str] = mapped_column(unique=True)
    product_id: Mapped[int] = mapped_column(ForeignKey("group_buy_products.id"))
    store_id: Mapped[int] = mapped_column(ForeignKey("group_buy_stores.id"))
    member_id: Mapped[int | None] = mapped_column(ForeignKey("group_buy_members.id"))
    customer_key: Mapped[str]
    customer_id_key: Mapped[str | None]
    product_title: Mapped[str]
    applicable_store_ids: Mapped[list] = mapped_column(JSON)
    usage_rules: Mapped[str]
    quantity: Mapped[int]
    used_count: Mapped[int] = mapped_column(default=0)
    unit_price_fen: Mapped[int] = mapped_column(BigInteger)
    amount_fen: Mapped[int] = mapped_column(BigInteger)
    pay_status: Mapped[str] = mapped_column(default="paid")
    refund_status: Mapped[str] = mapped_column(default="none")
    use_status: Mapped[str] = mapped_column(default="unused")
    refund_reason: Mapped[str] = mapped_column(default="")
    paid_at: Mapped[str] = mapped_column(default=stamp)
    expires_at: Mapped[str]
    refund_applied_at: Mapped[str | None]
    refunded_at: Mapped[str | None]


class BookingForm(TenantRow, Base):
    __tablename__ = "group_buy_booking_forms"
    service_name: Mapped[str]
    store_id: Mapped[int] = mapped_column(ForeignKey("group_buy_stores.id"))
    required_fields: Mapped[list] = mapped_column(JSON, default=list)
    slots: Mapped[list[BookingSlot]] = relationship(
        cascade="all, delete-orphan", order_by="BookingSlot.id", lazy="selectin")


class BookingSlot(Base):
    """Capacity belongs to a specific service, date and time, never to the template alone."""
    __tablename__ = "group_buy_booking_slots"
    __table_args__ = (
        UniqueConstraint("form_id", "booking_date", "slot"),
        CheckConstraint("capacity > 0 AND booked BETWEEN 0 AND capacity"),
    )
    id: Mapped[int] = mapped_column(primary_key=True)
    form_id: Mapped[int] = mapped_column(ForeignKey("group_buy_booking_forms.id"), index=True)
    booking_date: Mapped[str]
    slot: Mapped[str]
    capacity: Mapped[int]
    booked: Mapped[int] = mapped_column(default=0)


class Booking(TenantRow, Base):
    __tablename__ = "group_buy_bookings"
    __table_args__ = (
        UniqueConstraint("form_id", "booking_date", "slot", "customer_key"),
        ForeignKeyConstraint(
            ["form_id", "booking_date", "slot"],
            ["group_buy_booking_slots.form_id", "group_buy_booking_slots.booking_date", "group_buy_booking_slots.slot"],
        ),
    )
    booking_no: Mapped[str] = mapped_column(unique=True)
    booking_code: Mapped[str] = mapped_column(unique=True)
    form_id: Mapped[int] = mapped_column(ForeignKey("group_buy_booking_forms.id"))
    store_id: Mapped[int] = mapped_column(ForeignKey("group_buy_stores.id"))
    service_name: Mapped[str]
    booking_date: Mapped[str]
    slot: Mapped[str]
    fields: Mapped[dict] = mapped_column(JSON)
    customer_key: Mapped[str]
    status: Mapped[str] = mapped_column(default="booked")
    rescheduled_at: Mapped[str | None]
    verified_at: Mapped[str | None]


class Verification(TenantRow):
    store_id: Mapped[int] = mapped_column(ForeignKey("group_buy_stores.id"))
    verifier_name: Mapped[str]
    verified_at: Mapped[str] = mapped_column(default=stamp)


class VoucherRecord(Verification, Base):
    __tablename__ = "group_buy_voucher_records"
    __table_args__ = (CheckConstraint("count > 0 AND remaining_count >= 0"),)
    order_no: Mapped[str] = mapped_column(ForeignKey("group_buy_orders.order_no"), index=True)
    count: Mapped[int]
    remaining_count: Mapped[int]


class BookingRecord(Verification, Base):
    __tablename__ = "group_buy_booking_records"
    booking_no: Mapped[str] = mapped_column(ForeignKey("group_buy_bookings.booking_no"), unique=True)
    booking_date: Mapped[str]
    slot: Mapped[str]


def migrate(db):
    """Extend installations that already have the v2 commerce tables, without rewriting sale data."""
    schema = inspect(db.connection())
    for table, additions in {
        "group_buy_products": {"cover_image_url": "TEXT NOT NULL DEFAULT ''", "detail_images": "JSON NOT NULL DEFAULT '[]'"},
        "group_buy_stores": {"lng": "FLOAT", "lat": "FLOAT"},
        "group_buy_orders": {"customer_id_key": "VARCHAR"},
    }.items():
        existing = {col["name"] for col in schema.get_columns(table)}
        for name, definition in additions.items():
            if name not in existing:
                db.execute(text(f"ALTER TABLE {table} ADD COLUMN {name} {definition}"))
