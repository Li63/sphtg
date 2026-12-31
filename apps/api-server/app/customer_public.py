"""Public H5 writes share the merchant receipt transaction without borrowing merchant credentials."""
import hashlib
import hmac
import json
import re
from uuid import uuid4

from fastapi import APIRouter

from . import group_buy, group_buy_members, group_buy_sales, identity, nfc, store_qr
from .core import fail

PREFIX = "/api/v1/customer/"
router = APIRouter(tags=["顾客 H5"])
for module in (group_buy, group_buy_members, nfc, store_qr):
    router.include_router(module.customer_router)


COOKIE = "laike_visitor"
MEMBER_IDENTIFY = PREFIX + "group-buy/member/identify"
MEMBER_LOGOUT = PREFIX + "group-buy/member/logout"


def identify(request, db):
    path = request.url.path.rstrip("/")
    if request.method == "POST" and path in {
        PREFIX + "group-buy/orders", PREFIX + "group-buy/cart-checkout", PREFIX + "group-buy/recharge",
    }:
        # Check before validation and before any earlier development receipt can be replayed.
        group_buy_sales.check_mock_payment()
    # A random browser handle supports guest claims without treating a nickname as identity.
    visitor = request.cookies.get(COOKIE, "")
    if not re.fullmatch(r"[a-f0-9]{32}", visitor):
        # A retry can arrive before the first Set-Cookie response, e.g. after a network timeout.
        key = request.headers.get("x-idempotency-key", "").strip()
        if key and request.method == "POST" and path not in {MEMBER_IDENTIFY, MEMBER_LOGOUT}:
            seed = f"laike-guest\n{request.url.path.rstrip('/')}\n{key}".encode()
            visitor = hmac.new(identity.SECRET.encode(), seed, hashlib.sha256).hexdigest()[:32]
        else:
            visitor = uuid4().hex
        db.info["set_visitor_cookie"] = True
    db.info["visitor_id"] = visitor


def set_cookie(request, db, response):
    if db.info.get("set_visitor_cookie"):
        response.set_cookie(COOKIE, db.info["visitor_id"], httponly=True, samesite="lax", path=PREFIX,
                            secure=request.url.scheme == "https", max_age=60 * 60 * 24 * 180)


async def receipt_slot(request, path, key):
    try:
        body = json.loads(await request.body() or b"{}")
    except (ValueError, UnicodeError):
        fail(40001, "请求 JSON 格式无效")
    if not isinstance(body, dict):
        fail(40001)
    # Phone numbers and open IDs must not be persisted in the receipt owner's name.
    family, code, *_ = (path[len(PREFIX):] + "/").split("/")
    tenant = body.get("merchant_id") if family == "group-buy" else code
    identity = next((body[k] for k in ("customer_id", "guest_id", "openid", "phone", "customer_phone", "member_id")
                     if body.get(k)), request.state.db.info["visitor_id"])
    if family == "group-buy" and code in {"orders", "points"}:
        phone = body.get("phone") or body.get("customer_phone")
        identity = [request.state.db.info["visitor_id"], phone or identity]
    elif family == "group-buy" and code == "cart-checkout":
        # Keep mutable contact fields in the fingerprint, never in the checkout scope.
        identity = ["cart-checkout", request.state.db.info["visitor_id"]]
    elif family == "group-buy" and code == "recharge":
        # Credentials are rechecked on every replay. A lost cookie must not double-credit a member.
        identity = ["recharge", body.get("member_id")]
    scope = json.dumps([family, tenant, identity], sort_keys=True).encode()
    return ("customer:" + hashlib.sha256(scope).hexdigest(), key), body


def check_replay(db, path, body, prior_data):
    # A revoked app or an unbound tag must not be reactivated via an old success receipt.
    family, code, *_ = path[len(PREFIX):].split("/")
    if family == "nfc":
        tag = nfc.resolve(db, code)
        if prior_data.get("store_id", tag.store_id) != tag.store_id:
            fail(40009, "桌牌绑定已变更，请重新发起操作")
    elif family == "store-qr":
        store_qr.resolve(db, code)
    elif path.endswith("/points/redeem"):
        group_buy_members.check_redeem(db, group_buy_members.Redeem.model_validate(body))
    elif path == PREFIX + "group-buy/cart-checkout":
        group_buy_sales.cart_products(db, group_buy_sales.CartCheckout.model_validate(body))
    elif path == PREFIX + "group-buy/recharge":
        group_buy_members.check_recharge(db, group_buy_members.CustomerRecharge.model_validate(body))
    else:
        group_buy.check_replay(db, path, body)
