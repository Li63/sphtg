"""End-to-end checks for the v2 permission upgrade, member liabilities and group-buy media."""
from concurrent.futures import ThreadPoolExecutor
from decimal import Decimal

import pytest
from sqlalchemy import func, select

from app import core, identity, main
from app.billing_models import MerchantLedger, Spec, Task
from app.commerce import CashEntry
from app.group_buy_distribution import Commission, Relation
from app.group_buy_members import Campaign, Member
from app.group_buy_models import Order, Product

API = "/api/v1"
GB = API + "/merchant/group-buy"
H5 = API + "/customer/group-buy"


def ok(response):
    assert response.status_code == 200 and response.json()["code"] == 0, response.text
    return response.json()["data"]


def get(client, headers, path):
    return ok(client.get(GB + path, headers=headers))


def post(client, headers, path, body):
    return ok(client.post(GB + path, headers=headers, json=body))


def test_dev_upgrade_only_touches_seeded_identities_and_keeps_prices(client, login):
    with core.transaction() as db:
        for key in (1, 2):
            db.get(core.Agent, key).allowed_app_codes = ["matrix"]
            db.get(core.Merchant, key).grant(["live"])
        blank = core.Merchant(name="空白商家", user=core.User(role="merchant", username="blank_shop",
                             password_hash=identity.password_hash("shop-password")), storage_limit_mb=100,
                             owner_type="direct", expires_at="2099-01-01T00:00:00+08:00")
        db.add(blank)
        db.scalar(select(Spec).filter_by(service_type="video_compose")).base_price_points = Decimal("7.25")
    main.initialize()
    main.initialize()
    for name in ("coffee_direct", "window_oem", "agent_normal", "agent_oem"):
        assert ok(client.get(API + "/auth/me", headers=login(name)))["permissions"] == list(identity.CATALOG)
    with core.transaction() as db:
        assert db.scalar(select(func.count()).select_from(Order)) == 2
        assert db.scalar(select(func.count()).select_from(Member)) == 2
        assert db.scalar(select(Spec).filter_by(service_type="video_compose")).base_price_points == Decimal("7.25")
        assert db.scalar(select(Spec).filter_by(app_code="nfc", service_type="video_make")).status == "active"
        assert not db.scalar(select(Spec).where(Spec.app_code.in_(("crm", "store_qr"))))
    catalog = ok(client.get(API + "/admin/apps", headers=login("admin")))["items"]
    assert {item["app_code"] for item in catalog if item["phase"] == "P1"} == {"store_qr", "group_buy", "nfc"}
    assert {item["app_code"] for item in catalog if not item["billable"]} == {"store_qr", "crm"}
    headers = login("blank_shop", "shop-password")
    assert ok(client.get(API + "/auth/me", headers=headers))["permissions"] == []
    for path in ("group-buy", "store-qr", "nfc"):
        response = client.get(API + "/merchant/" + path + "/overview", headers=headers)
        assert response.status_code == 403 and response.json()["code"] == 20001


def test_public_schema_and_permission_revocation_before_replay(client, idem):
    paths = client.get("/openapi.json").json()["paths"]
    for path, methods in paths.items():
        if path.startswith(API + "/customer/"):
            assert all(not op.get("security") for op in methods.values())
    params = paths[H5 + "/orders"]["post"]["parameters"]
    assert any(p["name"] == "X-Idempotency-Key" and p["required"] for p in params)
    assert client.get(GB + "/overview").status_code == 401
    store = ok(client.get(H5 + "/store/1"))
    body = {"merchant_id": 1, "product_id": store["products"][0]["id"], "customer_id": "visitor"}
    headers = idem({})
    ok(client.post(H5 + "/orders", headers=headers, json=body))
    with core.transaction() as db:
        db.get(core.Merchant, 1).grant([])
    for path in (H5 + "/store/1", API + "/customer/store-qr/COFFEE-QR", API + "/customer/nfc/COFFEE-NFC"):
        assert client.get(path).json()["code"] == 20001
    assert client.post(H5 + "/orders", headers=headers, json=body).json()["code"] == 20001


def test_guest_retry_before_cookie_delivery_does_not_place_two_orders(client, idem):
    product = ok(client.get(H5 + "/store/1"))["products"][0]
    order = {"merchant_id": 1, "product_id": product["id"]}
    key = idem({})
    receipts = []
    for _ in range(2):
        client.cookies.clear()
        response = client.post(H5 + "/orders", headers=key, json=order)
        assert "HttpOnly" in response.headers["set-cookie"]
        receipts.append(ok(response))
    assert receipts[0]["order_no"] == receipts[1]["order_no"]
    assert client.post(H5 + "/orders", headers=key, json={**order, "quantity": 2}).status_code == 409
    with core.transaction() as db:
        assert db.scalar(select(func.count()).select_from(Order).filter_by(merchant_id=1)) == 2


def test_portal_direct_recharge_gift_is_not_paid_cash(client, login, idem):
    h = login("coffee_direct")
    member = get(client, h, "/members")["items"][0]
    path = f"/members/{member['id']}/recharge"
    payload = {"pay_fen": 10000, "gift_fen": 1000, "remark": "充100送10"}
    result = post(client, idem(h), path, payload)
    assert result["balance_fen"] == member["balance_fen"] + 11000
    assert result["amount_fen"] == 10000 and result["gift_fen"] == 1000
    pkg = get(client, h, "/recharge-packages")["items"][0]
    assert client.post(GB + path, headers=idem(h), json={"package_id": pkg["id"], "gift_fen": 99999}).status_code == 400
    with core.transaction() as db:
        assert db.scalar(select(CashEntry).filter_by(event="recharge")).amount_fen == 10000


def test_member_recharge_and_cash_separation(client, login, idem):
    h, other = login("coffee_direct"), login("window_oem")
    level = post(client, h, "/member-levels", {"name": "黑金卡", "required_growth": 300, "discount_rate": 0.88})
    assert ok(client.put(GB + "/member-levels", headers=h, json={"id": level["id"], "perks_desc": "赠杯"}))[
        "perks_desc"] == "赠杯"
    member = post(client, h, "/members", {"nickname": "林", "phone": "12345", "level_id": level["id"]})
    pkg = post(client, h, "/recharge-packages", {"pay_fen": 6000, "gift_fen": 1000})
    route = f"/members/{member['id']}/recharge"
    headers = idem(h)
    assert client.post(GB + route, headers=idem(other), json={"package_id": pkg["id"]}).status_code == 404
    assert client.post(GB + route, headers=h, json={"package_id": pkg["id"]}).json()["code"] == 40001
    for invalid in (True, 12.5, "300", -1):
        assert client.post(GB + route, headers=headers, json={"amount_fen": invalid}).json()["code"] == 40001
    for _ in range(2):
        log = post(client, headers, route, {"package_id": pkg["id"]})
        assert (log["amount_fen"], log["gift_fen"], log["balance_fen"]) == (6000, 1000, 7000)
    assert get(client, h, f"/members/balance-logs?member_id={member['id']}")["total"] == 1
    assert get(client, h, "/members?phone=12345")["items"][0]["balance_fen"] == 7000
    with core.transaction() as db:
        assert db.scalar(select(CashEntry).filter_by(event="recharge")).amount_fen == 6000
        assert db.get(core.Merchant, 1).credit_balance == Decimal("10000.00")
        assert db.scalar(select(func.count()).select_from(MerchantLedger)) == 2


@pytest.mark.parametrize("kind", ["coupon", "banner", "points_item", "checkin", "invite", "full_reduction",
                                  "group_buying", "flash_sale"])
def test_eight_campaign_types_and_retirement(client, login, kind):
    h = login("coffee_direct")
    entry = post(client, h, "/campaigns", {"campaign_type": kind, "title": "周末活动",
                                           "config_json": {"points": 20, "stock": 2}})
    item = ok(client.put(GB + "/campaigns", headers=h, json={"id": entry["id"], "enabled": False}))
    assert item["campaign_type"] == kind and not item["enabled"]
    assert entry["id"] in [i["id"] for i in get(client, h, "/campaigns?campaign_type=" + kind)["items"]]
    ok(client.delete(GB + f"/campaigns?id={entry['id']}", headers=h))
    assert entry["id"] not in [i["id"] for i in get(client, h, "/campaigns")["items"]]


def test_redeem_last_item_atomically_with_tenant_and_member_checks(client, login, idem, monkeypatch):
    h = login("coffee_direct")
    member = get(client, h, "/members")["items"][0]
    item = post(client, h, "/campaigns", {"campaign_type": "points_item", "title": "末件",
                                          "config_json": {"points_cost": 100, "stock": 1}})
    body = {"merchant_id": 1, "campaign_id": item["id"], "member_id": member["id"]}
    route = H5 + "/points/redeem"
    public = ok(client.get(H5 + "/store/1", params={"member_id": member["id"]}))
    with core.transaction() as db:
        code = db.get(Member, member["id"]).member_code
    assert code not in str(public) and member["phone"] not in str(public)
    assert code not in str(member) and member["member_code"].endswith(code[-4:])
    readonly = ok(client.post(API + "/auth/impersonate", headers=login("admin"), json={
        "target_type": "merchant", "target_id": 1, "reason": "核验会员凭证脱敏"}))
    headers = {"Authorization": "Bearer " + readonly["access_token"]}
    assert get(client, headers, "/members")["items"][0]["member_code"] == member["member_code"]
    for credentials in ({}, {"phone": member["phone"]}, {"member_code": code},
                        {"phone": "13800000009", "member_code": code},
                        {"phone": member["phone"], "member_code": member["member_code"]}):
        response = client.post(route, json={**body, **credentials}, headers=idem({}))
        assert response.status_code == 403 and response.json()["code"] == 10003
    assert client.post(route, json={**body, "merchant_id": 2}, headers=idem({})).status_code == 404
    monkeypatch.setenv("LAIKE_ENV", "prod")
    assert client.post(route, json=body, headers=idem({})).status_code == 403
    body.update(phone=member["phone"], member_code=code)
    keys = [idem({}), idem({})]
    with ThreadPoolExecutor(2) as pool:
        responses = list(pool.map(lambda k: client.post(route, headers=k, json=body), keys))
    assert sorted(r.status_code for r in responses) == [200, 400]
    winner = next(i for i, response in enumerate(responses) if response.status_code == 200)
    result = ok(responses[winner])
    assert ok(client.post(route, headers=keys[winner], json=body)) == result
    assert result["remaining_stock"] == 0 and result["remaining_points"] == member["points"] - 100
    assert get(client, h, "/members/points-logs")["items"][0]["delta_points"] == -100
    assert get(client, h, "/campaigns/records?campaign_type=points_item")["total"] == 1
    with core.transaction() as db:
        db.get(Member, member["id"]).phone = "13800000009"
    assert client.post(route, headers=keys[winner], json=body).status_code == 403
    with core.transaction() as db:
        assert db.get(Campaign, item["id"]).config_json["stock"] == 0
        assert db.get(Member, member["id"]).points == member["points"] - 100
        assert db.get(core.Merchant, 1).credit_balance == Decimal("10000.00")


def test_verified_settlement_freezes_rate_and_blocks_excess_withdrawal(client, login, idem):
    h = login("coffee_direct")
    product = ok(client.get(H5 + "/store/1"))["products"][0]
    config = {"enabled": True, "commission_rate_pct": 12.5, "settle_node": "verified", "product_ids": [product["id"]]}
    ok(client.put(GB + "/distribution/config", headers=h, json=config))
    purchase = {"merchant_id": 1, "customer_id": "g", "product_id": product["id"], "promoter_code": "P100",
                "quantity": 2}
    order = ok(client.post(H5 + "/orders", headers=idem({}), json=purchase))
    ok(client.put(GB + "/distribution/config", headers=h, json={"commission_rate_pct": 50}))
    query = "/distribution/commissions?order_no=" + order["order_no"]
    withdrawal = {"promoter_code": "P100", "apply_fen": 1700, "fee_fen": 100}
    assert client.post(GB + "/distribution/withdrawals", headers=h, json=withdrawal).status_code == 400
    for status in ("pending", "settled"):
        post(client, h, "/verify/voucher", {"voucher_code": order["voucher_code"], "store_id": order["store_id"]})
        entry = get(client, h, query)["items"][0]
        assert entry["amount_fen"] == 1700 and entry["status"] == status
    assert post(client, h, "/distribution/withdrawals", withdrawal)["actual_fen"] == 1600
    assert client.post(GB + "/distribution/withdrawals", headers=h, json=withdrawal).status_code == 400
    assert get(client, h, "/distribution/withdrawals")["total"] == 1
    assert get(client, h, "/distribution/relations?promoter_code=P100")["total"] == 1
    with core.transaction() as db:
        assert db.scalar(select(Commission).filter_by(order_no=order["order_no"])).settled_at
        assert db.get(core.Merchant, 1).credit_balance == Decimal("10000.00")


def test_mock_payment_blocked_before_writes_and_replay_outside_development(client, idem, monkeypatch):
    product = ok(client.get(H5 + "/store/1"))["products"][0]
    body = {"merchant_id": 1, "product_id": product["id"], "phone": "13800000000", "promoter_code": "REF"}
    key = idem({})
    monkeypatch.delenv("LAIKE_ENV")
    assert ok(client.post(H5 + "/orders", headers=key, json=body))["payment_mode"] == "mock"

    def snapshot():
        with core.transaction() as db:
            return (db.get(Product, product["id"]).stock, *(
                db.scalar(select(func.count()).select_from(model)) for model in (Order, CashEntry, Commission, Relation)))

    before = snapshot()
    for environment in ("prod", " staging ", "PRODUCTION", ""):
        monkeypatch.setenv("LAIKE_ENV", environment)
        for headers in (idem({}), key, {}):
            response = client.post(H5 + "/orders", headers=headers, json=body)
            assert response.status_code == 403 and response.json()["code"] == 10003
            assert response.json()["message"] == "生产环境禁止直接模拟支付，请接入真实微信支付回调"
    assert snapshot() == before


def test_order_commission_and_retries_are_scoped_to_visitor_and_phone(client, login, idem):
    h = login("coffee_direct")
    product = ok(client.get(H5 + "/store/1"))["products"][0]
    body = {"merchant_id": 1, "product_id": product["id"], "customer_id": "shared", "customer_phone": "13800000001"}

    def order(key, **values):
        return ok(client.post(H5 + "/orders", json={**body, **values}, headers=key))["order_no"]

    key = idem({})
    first = order(key, promoter_code="A")
    assert order(key, promoter_code="A") == first
    repeat = order(idem({}))
    other_phone = order(idem({}), customer_phone="13800000002")
    other_promo = order(idem({}), customer_phone="13800000002", promoter_code="B")
    client.cookies.clear()
    ok(client.get(H5 + "/store/1"))
    second = order(key, promoter_code="C")
    client.cookies.clear()
    ok(client.get(H5 + "/store/1"))
    anonymous = order(idem({}))
    assert len({first, repeat, other_phone, other_promo, second, anonymous}) == 6
    entries = get(client, h, "/distribution/commissions")["items"]
    assert {row["order_no"]: row["promoter_code"] for row in entries} == {
        first: "A", repeat: "A", other_promo: "B", second: "C"}
    assert get(client, h, "/distribution/relations")["total"] == 3


@pytest.mark.parametrize("apply_first", [False, True])
def test_refund_releases_only_unfunded_withdrawals_once(client, login, idem, apply_first):
    h = login("coffee_direct")
    product = ok(client.get(H5 + "/store/1"))["products"][0]
    body = {"merchant_id": 1, "product_id": product["id"], "phone": "13800000001", "promoter_code": "A"}
    orders = [ok(client.post(H5 + "/orders", json=body, headers=idem({}))) for _ in range(2)]
    ok(client.post(H5 + "/orders", json={**body, "phone": "13800000002", "promoter_code": "B"}, headers=idem({})))
    path = "/distribution/withdrawals"
    pending = [post(client, h, path, {"promoter_code": code, "apply_fen": amount, "fee_fen": 10})
               for code, amount in (("A", 500), ("A", 800), ("B", 680))]
    first = "/orders/" + orders[0]["order_no"]
    if apply_first:
        assert ok(client.post(H5 + first + "/refund-apply"))["refund_status"] == "refunding"
        voucher = {"store_id": orders[0]["store_id"], "voucher_code": orders[0]["voucher_code"]}
        assert client.post(GB + "/verify/voucher", headers=h, json=voucher).json()["code"] == 40001
    for _ in range(2):
        assert post(client, h, first + "/refund", {})["refund_status"] == "refunded"
    assert get(client, h, "/products")["items"][0]["stock"] == product["stock"] - 2
    statuses = {row["id"]: row["status"] for row in get(client, h, path)["items"]}
    assert [statuses[row["id"]] for row in pending] == ["pending", "cancelled", "pending"]
    with core.transaction() as db:
        releases = db.scalars(select(CashEntry).filter_by(event="withdrawal_release")).all()
        assert [(row.reference, row.amount_fen) for row in releases] == [(str(pending[1]["id"]), 800)]
    assert post(client, h, path, {"promoter_code": "A", "apply_fen": 180})["status"] == "pending"
    assert client.post(GB + path, headers=h, json={"promoter_code": "A", "apply_fen": 1}).status_code == 400
    post(client, h, "/orders/" + orders[1]["order_no"] + "/refund", {})
    assert all(row["status"] == "cancelled" for row in get(client, h, path + "?promoter_code=A")["items"])
    with core.transaction() as db:
        amounts = db.scalars(select(CashEntry.amount_fen).filter_by(event="withdrawal_release"))
        assert sorted(amounts) == [180, 500, 800]
        holds = db.scalar(select(func.sum(CashEntry.amount_fen)).where(
            CashEntry.event.in_(("withdrawal_hold", "withdrawal_release"))))
        assert holds == -680  # Only promoter B still has a pending application.
