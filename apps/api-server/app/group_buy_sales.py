"""Cash orders and voucher redemption share the request transaction, including commissions."""
import hashlib
import os
from datetime import date, timedelta
from secrets import token_hex
from typing import Literal

from fastapi import APIRouter
from pydantic import AliasChoices, Field
from sqlalchemy import case, func, select, update

from . import group_buy_distribution as distribution
from .commerce import Id, Name, add, cash_entry, fields, listing, owned
from .core import Merchant, beijing, check_app, fail, now, stamp
from .group_buy_models import Booking, Order, Product, Store, Verifier, VoucherRecord
from .group_buy_sales_catalog import DB, Input, User, active_store

router = APIRouter()
customer_router = APIRouter()


class Visitor(Input):
    merchant_id: Id | None = None
    customer_id: Name | Id | None = Field(
        default=None, validation_alias=AliasChoices("customer_id", "guest_id", "openid", "phone", "customer_phone"))
    member_id: Id | None = None
    store_id: Id | None = None

    def key(self, mid, fallback):
        identity = self.customer_id or (f"member:{self.member_id}" if self.member_id else fallback)
        return customer_key(mid, identity)


def customer_key(mid, identity, visitor=None):
    # Keep appointment and pre-upgrade receipt keys distinct from browser-scoped purchases.
    scope = f"guest:{mid}:{visitor}:" if visitor else f"{mid}:"
    return hashlib.sha256(f"{scope}{identity}".encode()).hexdigest()


def check_mock_payment():
    # This endpoint has no authenticated payment callback. A configured key alone is insufficient.
    if os.getenv("LAIKE_ENV", "dev").strip().lower() not in {"dev", "development", "test", "local"}:
        fail(10003, "生产环境禁止直接模拟支付，请接入真实微信支付回调")


class Purchase(Visitor):
    # Unlike a booking, checkout must distinguish a supplied ID from the phone fallback.
    customer_id: Name | Id | None = Field(
        default=None, validation_alias=AliasChoices("customer_id", "guest_id", "openid"))
    product_id: Id
    phone: Name | None = Field(default=None, validation_alias=AliasChoices("phone", "customer_phone"))
    quantity: int = Field(default=1, strict=True, ge=1, le=10000, validation_alias=AliasChoices("quantity", "count"))
    promoter_code: str | None = Field(default=None, max_length=120)


class CartItem(Input):
    product_id: Id
    quantity: int = Field(strict=True, ge=1, le=100)


class CartCheckout(Input):
    merchant_id: Id
    store_id: Id
    items: list[CartItem] = Field(min_length=1, max_length=20)
    customer_name: str = Field(default="", max_length=200)
    customer_phone: str = Field(default="", max_length=200)
    promoter_code: str = Field(default="", max_length=120)


class Refund(Input):
    merchant_id: Id | None = None
    customer_id: Name | Id | None = Field(
        default=None, validation_alias=AliasChoices("customer_id", "guest_id", "openid"))
    reason: str = Field(default="", validation_alias=AliasChoices("reason", "refund_reason"))


class Verification(Input):
    store_id: Id
    verifier_name: Name | None = None
    verifier_id: Id | None = None


class VoucherVerification(Verification):
    voucher_code: Name
    count: Id = 1


def public_resource(db, model, key, merchant_id=None, member_id=None):
    row = db.get(model, key)
    if not row or merchant_id is not None and row.merchant_id != merchant_id:
        fail(40004)
    check_app(db, db.get(Merchant, row.merchant_id), "group_buy")
    if member_id is not None:
        from .group_buy_members import Member
        owned(db, Member, row.merchant_id, member_id)
    return row


def customer_order(db, order_no, merchant_id=None, customer_id=None):
    # The random 128-bit order number is the receipt for an anonymous H5 visitor.
    order = db.scalar(select(Order).filter_by(order_no=order_no))
    if not order or merchant_id is not None and order.merchant_id != merchant_id:
        fail(40004)
    if customer_id is not None:
        # An explicit ID is scoped to this receipt. Keep both phone/visitor and pre-cookie lookups.
        mid = order.merchant_id
        if (order.customer_id_key != customer_key(mid, customer_id, order_no)
                and order.customer_key != customer_key(mid, customer_id, db.info.get("visitor_id"))
                and order.customer_key != customer_key(mid, customer_id)):
            fail(40004)
    check_app(db, db.get(Merchant, order.merchant_id), "group_buy")
    return order


def require_verifier(db, user, store_id):
    user.require_permission("verify")
    store = active_store(db, user.merchant_id, store_id) if store_id is not None else None
    if user.staff and user.staff.store_scope != "全部门店":
        scope = user.staff.store_scope
        if not store or scope != (str(store.id) if scope.isdecimal() else store.name):
            fail(10003, "该员工无此门店的核销权限")


def verifier(db, user, body):
    mid = user.merchant_id
    require_verifier(db, user, body.store_id)
    if body.verifier_id:
        staff = owned(db, Verifier, mid, body.verifier_id)
    elif body.verifier_name:
        staff = db.scalar(select(Verifier).filter_by(merchant_id=mid, employee_name=body.verifier_name))
    else:
        return user.staff.name if user.staff else user.account.username
    if (not staff or not staff.enabled or body.store_id not in staff.store_ids or
            body.verifier_name and body.verifier_name != staff.employee_name):
        fail(10003, "该核销员无此门店的核销权限")
    return staff.employee_name


def order_view(order, *, public=False):
    data = fields(order)
    data.pop("customer_key")
    data.pop("customer_id_key")
    data.update(merchant_id=order.merchant_id, remaining_count=order.quantity - order.used_count,
                payment_mode="mock")
    usable = (order.pay_status == "paid" and order.refund_status == "none" and
              order.used_count < order.quantity and beijing(order.expires_at) > now())
    data["can_verify"] = usable
    if public and not usable:
        data["voucher_code"] = None
    return data


def purchase(db, product, body, *, demo_code=None):
    check_mock_payment()
    mid = product.merchant_id
    if product.status != "on_sale":
        fail(40001, "套餐已下架")
    if body.store_id:
        store = active_store(db, mid, body.store_id)
        if product.applicable_store_ids and store.id not in product.applicable_store_ids:
            fail(40001, "套餐不适用于该门店")
    else:
        stores = select(Store).filter_by(merchant_id=mid, enabled=True)
        if product.applicable_store_ids:
            stores = stores.where(Store.id.in_(product.applicable_store_ids))
        store = db.scalar(stores.order_by(Store.is_branch, Store.id))
        if not store:
            fail(40001, "套餐暂无可用门店")
    changed = db.execute(update(Product).where(
        Product.id == product.id, Product.merchant_id == mid, Product.status == "on_sale",
        Product.stock >= body.quantity).values(stock=Product.stock - body.quantity))
    if changed.rowcount != 1:
        fail(40001, "库存不足")
    paid = now()
    order_no = "GB" + token_hex(16).upper()
    visitor = db.info.get("visitor_id")
    identity = body.phone or body.customer_id or (f"member:{body.member_id}" if body.member_id else visitor or order_no)
    # Commission attribution stays bound to browser + phone. The customer ID can differ from both.
    order = add(db, Order(
        customer_id_key=customer_key(mid, body.customer_id, order_no) if body.customer_id is not None else None,
        merchant_id=mid, product_id=product.id, store_id=store.id, member_id=body.member_id,
        customer_key=customer_key(mid, identity, visitor), order_no=order_no,
        voucher_code=demo_code or "V-" + token_hex(16).upper(), product_title=product.title,
        usage_rules=product.usage_rules, applicable_store_ids=list(product.applicable_store_ids),
        quantity=body.quantity, unit_price_fen=product.price_fen, amount_fen=product.price_fen * body.quantity,
        paid_at=paid.isoformat(timespec="seconds"), expires_at=(paid + timedelta(days=product.valid_days)).isoformat(
            timespec="seconds")))
    cash_entry(db, mid, "group_buy", "order_paid", order_no, order.amount_fen)
    distribution.on_paid(db, order, body.promoter_code)
    return order


@customer_router.post("/orders")
def place_order(db: DB, body: Purchase):
    product = public_resource(db, Product, body.product_id, body.merchant_id, body.member_id)
    return order_view(purchase(db, product, body), public=True)


def cart_products(db, body):
    """Replay checks ownership but never re-checks stock already consumed by this receipt."""
    mid = body.merchant_id
    check_app(db, db.get(Merchant, mid), "group_buy")
    owned(db, Store, mid, body.store_id)
    ids = {item.product_id for item in body.items}
    if len(ids) != len(body.items):
        fail(40001, "购物车中商品重复，请合并数量后提交")
    products = {row.id: row for row in db.scalars(select(Product).where(
        Product.merchant_id == mid, Product.id.in_(ids)))}
    if len(products) != len(ids):
        fail(40004)
    return products


@customer_router.post("/cart-checkout")
def cart_checkout(db: DB, body: CartCheckout):
    check_mock_payment()
    products = cart_products(db, body)
    orders = []
    for item in body.items:
        sale = Purchase(merchant_id=body.merchant_id, store_id=body.store_id, product_id=item.product_id,
                        quantity=item.quantity, phone=body.customer_phone or None, promoter_code=body.promoter_code)
        orders.append(order_view(purchase(db, products[item.product_id], sale), public=True))
    return {"merchant_id": body.merchant_id, "payment_mode": "mock", "orders": orders,
            "total_amount_fen": sum(order["amount_fen"] for order in orders),
            "total_quantity": sum(order["quantity"] for order in orders)}


@customer_router.get("/orders/{order_no}")
def receipt(db: DB, order_no: str, merchant_id: int | None = None, customer_id: str | None = None):
    order = customer_order(db, order_no, merchant_id, customer_id)
    records = db.scalars(select(VoucherRecord).filter_by(
        merchant_id=order.merchant_id, order_no=order_no).order_by(VoucherRecord.id))
    return {**order_view(order, public=True), "verification_records": [
        {"count": row.count, "store_id": row.store_id, "verified_at": row.verified_at,
         "remaining_count": row.remaining_count} for row in records]}


def refundable(order):
    if order.pay_status != "paid" or order.used_count or order.refund_status not in {"none", "refunding"}:
        fail(40001, "仅可全额退回已付款且未使用的订单")


@customer_router.post("/orders/{order_no}/refund-apply")
def apply_refund(db: DB, order_no: str, body: Refund | None = None):
    body = body or Refund()
    order = customer_order(db, order_no, body.merchant_id, body.customer_id)
    if order.refund_status not in {"refunded", "refunding"}:
        refundable(order)
        order.refund_status, order.refund_applied_at, order.refund_reason = "refunding", stamp(), body.reason
    return order_view(order, public=True)


@router.get("/orders")
def orders(db: DB, user: User, order_no: str = "", pay_status: str = "", refund_status: str = "",
           use_status: str = "", store_id: int | None = None, page: int = 1, page_size: int = 20):
    filters = [col == val for col, val in ((Order.order_no, order_no), (Order.pay_status, pay_status),
               (Order.refund_status, refund_status), (Order.use_status, use_status),
               (Order.store_id, store_id)) if val is not None and val != ""]
    return listing(db, Order, user.merchant_id, page, page_size, *filters, serialize=order_view)


@router.post("/orders/{order_no}/refund")
def refund(db: DB, user: User, order_no: str, body: Refund | None = None):
    mid = user.merchant_id
    order = db.scalar(select(Order).filter_by(merchant_id=mid, order_no=order_no).with_for_update())
    if not order or body and body.merchant_id is not None and body.merchant_id != mid:
        fail(40004)
    if order.refund_status != "refunded":
        refundable(order)
        if body and body.reason and not order.refund_reason:
            order.refund_reason = body.reason
        order.pay_status = order.refund_status = "refunded"
        order.refunded_at = stamp()
        restored = db.execute(update(Product).where(Product.id == order.product_id, Product.merchant_id == mid).values(
            stock=Product.stock + order.quantity))
        if restored.rowcount != 1:
            fail(40001, "关联商品异常，未完成退款")
        cash_entry(db, mid, "group_buy", "order_refunded", order_no, -order.amount_fen)
        distribution.on_refunded(db, order)
    return order_view(order)


@router.post("/verify/voucher")
def verify_voucher(db: DB, user: User, body: VoucherVerification):
    mid = user.merchant_id
    name = verifier(db, user, body)
    order = db.scalar(select(Order).filter_by(merchant_id=mid, voucher_code=body.voucher_code).with_for_update())
    if not order:
        if db.scalar(select(Booking.id).filter_by(merchant_id=mid, booking_code=body.voucher_code)):
            fail(40001, "预约码请到预约核销台办理")
        fail(40004, "未找到团购券")
    if order.refund_status != "none" or order.pay_status != "paid":
        fail(40001, "未付款、退款中或已退款订单不可核销")
    if order.applicable_store_ids and body.store_id not in order.applicable_store_ids:
        fail(40001, "团购券不适用于该门店")
    if beijing(order.expires_at) <= now():
        fail(40001, "团购券已过期")
    if body.count > order.quantity - order.used_count:
        fail(40001, "已核销或剩余份数不足")
    order.used_count += body.count
    order.use_status = "used" if order.used_count == order.quantity else "partial"
    record = add(db, VoucherRecord(merchant_id=mid, order_no=order.order_no, store_id=body.store_id,
                                  verifier_name=name, count=body.count, remaining_count=order.quantity - order.used_count))
    distribution.on_verified(db, order)
    return {**fields(record), "use_status": order.use_status}


def record_filters(model, store_id, start_date, end_date):
    if start_date and end_date and start_date > end_date:
        fail(40001, "开始日期不能晚于结束日期")
    result = []
    if store_id is not None:
        result.append(model.store_id == store_id)
    if start_date:
        result.append(model.verified_at >= start_date.isoformat())
    if end_date and end_date < date.max:
        result.append(model.verified_at < (end_date + timedelta(days=1)).isoformat())
    return result


@router.get("/verify/voucher-records")
def voucher_records(db: DB, user: User, order_no: str = "", store_id: int | None = None, start_date: date | None = None,
                    end_date: date | None = None, page: int = 1, page_size: int = 20):
    filters = record_filters(VoucherRecord, store_id, start_date, end_date)
    if order_no:
        filters.append(VoucherRecord.order_no == order_no)
    return listing(db, VoucherRecord, user.merchant_id, page, page_size, *filters)


def summaries(db, mid, store_id=None):
    live = (Order.pay_status == "paid") & (Order.refund_status != "refunded")
    remaining = live & (Order.refund_status == "none") & (Order.used_count < Order.quantity) & (Order.expires_at > stamp())
    query = select(
        Order.store_id, func.count(Order.id).label("order_count"),
        func.sum(case((live, Order.amount_fen), else_=0)).label("received_fen"),
        func.count(case((remaining, 1))).label("pending_verify_count"),
        func.count(case((live & (Order.used_count == Order.quantity), 1))).label("verified_count"),
        func.count(case((Order.refund_status == "refunding", 1))).label("pending_refund_count"),
    ).where(Order.merchant_id == mid).group_by(Order.store_id)
    if store_id is not None:
        query = query.where(Order.store_id == store_id)
    return {row["store_id"]: {k: int(v) for k, v in row.items()} for row in db.execute(query).mappings()}


@router.get("/dashboard")
def dashboard(db: DB, user: User, store_id: int | Literal[""] | None = None):
    if store_id == "":
        store_id = None
    mid = user.merchant_id
    stores = [owned(db, Store, mid, store_id)] if store_id is not None else db.scalars(
        select(Store).filter_by(merchant_id=mid).order_by(Store.id))
    stats = summaries(db, mid, store_id)
    keys = ("order_count", "received_fen", "pending_verify_count", "verified_count", "pending_refund_count")
    rows = [{"store_id": store.id, "store_name": store.name, **dict.fromkeys(keys, 0),
             **stats.get(store.id, {})} for store in stores]
    for row in rows:
        row["revenue_fen"] = row["received_fen"]
    return {"items": rows, "store_id": store_id, **{key: sum(item[key] for item in rows) for key in keys}}


@router.get("/overview")
def overview(db: DB, user: User):
    from .group_buy_members import Member
    mid = user.merchant_id
    today = now().date()
    first, after = today.isoformat(), (today + timedelta(days=1)).isoformat()
    paid = select(func.sum(Order.amount_fen)).filter_by(merchant_id=mid, pay_status="paid").where(
        Order.refund_status != "refunded", Order.paid_at >= first, Order.paid_at < after)
    created = select(func.count(Order.id)).filter_by(merchant_id=mid).where(
        Order.created_at >= first, Order.created_at < after)
    stats = summaries(db, mid)
    recent = db.scalars(select(Order).filter_by(merchant_id=mid).order_by(Order.id.desc()).limit(10))
    amount, count = int(db.scalar(paid) or 0), db.scalar(created)
    return {
        "today_received_fen": amount, "today_order_count": count,
        "today_revenue_fen": amount, "today_orders": count,
        "pending_verify_count": sum(x["pending_verify_count"] for x in stats.values()),
        "pending_refund_count": sum(x["pending_refund_count"] for x in stats.values()),
        "booking_count": db.scalar(select(func.count(Booking.id)).filter_by(merchant_id=mid)),
        "member_count": db.scalar(select(func.count(Member.id)).filter_by(merchant_id=mid)),
        "recent_orders": [order_view(order) for order in recent],
    }
