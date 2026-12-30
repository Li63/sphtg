"""Distribution terms are captured on payment. Refunds reverse the captured amount, never today's rate."""
from decimal import Decimal, ROUND_HALF_UP

from fastapi import APIRouter
from pydantic import BaseModel, Field, StrictBool
from sqlalchemy import JSON, BigInteger, ForeignKey, Numeric, UniqueConstraint, func, select
from sqlalchemy.orm import Mapped, mapped_column
from typing import Literal

from .commerce import Fen, Id, Name, TenantRow, add, cash_entry, fields, listing, owned
from .core import Base, fail, stamp
from .group_buy_models import Product
from .identity import DB, Principal

router = APIRouter(prefix="/api/v1/merchant/group-buy/distribution", tags=["团购分销"])


class Distribution(Base):
    __tablename__ = "group_buy_distribution"
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), primary_key=True)
    enabled: Mapped[bool]
    commission_rate_pct: Mapped[Decimal] = mapped_column(Numeric(5, 2))
    settle_node: Mapped[str]
    product_ids: Mapped[list] = mapped_column(JSON)


class Relation(TenantRow, Base):
    __tablename__ = "group_buy_relations"
    __table_args__ = (UniqueConstraint("merchant_id", "customer_key"),)
    customer_key: Mapped[str]
    promoter_code: Mapped[str]


class Commission(TenantRow, Base):
    __tablename__ = "group_buy_commissions"
    __table_args__ = (UniqueConstraint("order_no", "event"),)
    order_no: Mapped[str] = mapped_column(ForeignKey("group_buy_orders.order_no"))
    promoter_code: Mapped[str]
    event: Mapped[str]
    amount_fen: Mapped[int] = mapped_column(BigInteger)
    status: Mapped[str]
    settled_at: Mapped[str | None]
    reversed_at: Mapped[str | None]


class Withdrawal(TenantRow, Base):
    __tablename__ = "group_buy_withdrawals"
    promoter_code: Mapped[str]
    apply_fen: Mapped[int] = mapped_column(BigInteger)
    fee_fen: Mapped[int] = mapped_column(BigInteger)
    actual_fen: Mapped[int] = mapped_column(BigInteger)
    status: Mapped[str] = mapped_column(default="pending")


class Settings(BaseModel):
    enabled: StrictBool = False
    commission_rate_pct: Decimal = Field(default=Decimal("0"), ge=0, le=100, decimal_places=2)
    settle_node: Literal["paid", "verified"] = "paid"
    product_ids: list[Id] = Field(default_factory=list)


def seed(db, merchant):
    if not db.get(Distribution, merchant.id):
        db.add(Distribution(merchant_id=merchant.id, enabled=True, commission_rate_pct=Decimal(10),
                            settle_node="paid", product_ids=[]))


@router.get("/config")
def config(db: DB, user: Principal):
    row = db.get(Distribution, user.merchant_id)
    return fields(row) if row else Settings().model_dump()


@router.put("/config")
def configure(body: Settings, db: DB, user: Principal):
    mid = user.merchant_id
    for key in set(body.product_ids):
        owned(db, Product, mid, key)
    row = db.get(Distribution, mid)
    if not row:
        row = add(db, Distribution(merchant_id=mid, **body.model_dump()))
    else:
        for key, value in body.model_dump(exclude_unset=True).items():
            setattr(row, key, value)
    return fields(row)


def _settle(db, row):
    row.status, row.settled_at = "settled", stamp()
    cash_entry(db, row.merchant_id, "group_buy", "commission", row.order_no, -row.amount_fen)


def on_paid(db, order, promoter_code):
    mid, customer_key = order.merchant_id, order.customer_key
    rule = db.get(Distribution, mid)
    if not rule or not rule.enabled or rule.product_ids and order.product_id not in rule.product_ids:
        return
    relation = db.scalar(select(Relation).filter_by(merchant_id=mid, customer_key=customer_key))
    if not relation:
        if not promoter_code or not promoter_code.strip():
            return
        relation = add(db, Relation(merchant_id=mid, promoter_code=promoter_code.strip(), customer_key=customer_key))
    amount = int((order.amount_fen * rule.commission_rate_pct / 100).quantize(Decimal(1), rounding=ROUND_HALF_UP))
    if amount:
        entry = add(db, Commission(merchant_id=mid, order_no=order.order_no, promoter_code=relation.promoter_code,
                                   amount_fen=amount, event="commission", status="pending"))
        if rule.settle_node == "paid":
            _settle(db, entry)


def _commission(db, order):
    return db.scalar(select(Commission).filter_by(merchant_id=order.merchant_id, order_no=order.order_no,
                                                 event="commission").with_for_update())


def on_verified(db, order):
    entry = _commission(db, order)
    if entry and entry.status == "pending" and order.used_count == order.quantity:
        _settle(db, entry)


def on_refunded(db, order):
    entry = _commission(db, order)
    if not entry or entry.status == "reversed":
        return
    entry.status, entry.reversed_at = "reversed", stamp()
    db.add(Commission(merchant_id=entry.merchant_id, order_no=entry.order_no, event="reversal",
                      amount_fen=-entry.amount_fen, promoter_code=entry.promoter_code, status="reversal"))
    if entry.settled_at:
        cash_entry(db, entry.merchant_id, "group_buy", "commission_reversal", entry.order_no, entry.amount_fen)
        _release_excess_holds(db, entry.merchant_id, entry.promoter_code)


def _available_commission(db, mid, code):
    earned = db.scalar(select(func.sum(Commission.amount_fen)).filter_by(
        merchant_id=mid, promoter_code=code, status="settled")) or 0
    reserved = db.scalar(select(func.sum(Withdrawal.apply_fen)).filter_by(
        merchant_id=mid, promoter_code=code).where(Withdrawal.status.not_in(("rejected", "cancelled")))) or 0
    return earned - reserved


def _release_excess_holds(db, mid, code):
    # Honour older applications first. Already paid withdrawals remain charged against future income.
    available = _available_commission(db, mid, code)
    if available >= 0:
        return
    pending = select(Withdrawal).filter_by(merchant_id=mid, promoter_code=code, status="pending")
    for row in db.scalars(pending.order_by(Withdrawal.id.desc()).with_for_update()):
        row.status = "cancelled"
        cash_entry(db, mid, "group_buy", "withdrawal_release", row.id, row.apply_fen)
        available += row.apply_fen
        if available >= 0:
            break


@router.get("/relations")
def relations(db: DB, user: Principal, promoter_code: str = "", page: int = 1, page_size: int = 20):
    return listing(db, Relation, user.merchant_id, page, page_size,
                   Relation.promoter_code == promoter_code if promoter_code else True)


@router.get("/commissions")
def commissions(db: DB, user: Principal, order_no: str = "", promoter_code: str = "", status: str = "",
                page: int = 1, page_size: int = 20):
    return listing(db, Commission, user.merchant_id, page, page_size,
                   Commission.order_no == order_no if order_no else True,
                   Commission.promoter_code == promoter_code if promoter_code else True,
                   Commission.status == status if status else True,
                   serialize=lambda row: {**fields(row), "commission_fen": row.amount_fen})


@router.get("/withdrawals")
def withdrawals(db: DB, user: Principal, promoter_code: str = "", page: int = 1, page_size: int = 20):
    return listing(db, Withdrawal, user.merchant_id, page, page_size,
                   Withdrawal.promoter_code == promoter_code if promoter_code else True)


class Apply(BaseModel):
    promoter_code: Name
    apply_fen: Fen
    fee_fen: Fen = 0


@router.post("/withdrawals")
def withdraw(body: Apply, db: DB, user: Principal):
    if body.apply_fen <= body.fee_fen:
        fail(40001, "申请金额必须大于手续费")
    mid, code = user.merchant_id, body.promoter_code
    if body.apply_fen > _available_commission(db, mid, code):
        fail(40001, "可提现佣金不足")
    row = add(db, Withdrawal(merchant_id=mid, **body.model_dump(), actual_fen=body.apply_fen - body.fee_fen))
    cash_entry(db, mid, "group_buy", "withdrawal_hold", row.id, -row.apply_fen)
    return fields(row)
