"""End-to-end checks against the real request transaction and seeded tenant database."""
from concurrent.futures import ThreadPoolExecutor
from datetime import timedelta
from uuid import uuid4

import pytest
from sqlalchemy import func, select

from app import core, group_buy
from app.billing_models import MerchantLedger
from app.commerce import CashEntry
from app.group_buy_models import BookingSlot, Order, Product, Store

M = "/api/v1/merchant/group-buy"
C = "/api/v1/customer/group-buy"


def ok(response):
    assert response.status_code == 200, response.text
    result = response.json()
    assert result["code"] == 0, result
    return result["data"]


def reject(response, code=40001):
    assert 400 <= response.status_code < 500 and response.json()["code"] == code, response.text


def read(client, headers, path, **params):
    return ok(client.get(M + path, headers=headers, params=params))


def buy(client, payload, key=None):
    return client.post(C + "/orders", json=payload, headers={"X-Idempotency-Key": key or uuid4().hex})


def simultaneous(*operations):
    with ThreadPoolExecutor(max_workers=len(operations)) as pool:
        return list(pool.map(lambda op: op(), operations))


@pytest.fixture
def shop(client, login):
    h = login("coffee_direct")
    mid = ok(client.get("/api/v1/auth/me", headers=h))["merchant_id"]
    data = ok(client.get(f"{C}/store/{mid}"))
    product = data["products"][0]
    return h, data, {"merchant_id": mid, "product_id": product["id"], "customer_id": "guest-01"}


def test_demo_seed_and_role_grants(client, shop, login):
    h, data, body = shop
    mid = data["merchant_id"]
    for user, code in (("coffee_direct", "V-COFFEE-001"), ("window_oem", "V-WINDOW-001")):
        overview = read(client, login(user), "/overview")
        assert overview["today_received_fen"] == 6800 and overview["today_order_count"] == 1
        assert overview["member_count"] >= 1 and overview["pending_verify_count"] == 1
        assert overview["recent_orders"][0]["voucher_code"] == code
    assert data["booking_forms"] and data["points_items"] and data["member_levels"]
    assert len(data["stores"]) == 2
    reject(client.get(M + "/overview"), 10001)
    reject(client.get(M + "/stores", headers=login("agent_normal")), 10003)
    reject(client.post(C + "/orders", json=body))
    paid = ok(buy(client, body, "revoked"))
    with core.transaction() as db:
        merchant = db.get(core.Merchant, mid)
        group_buy.seed(db, merchant)
        assert db.scalar(select(func.count(Store.id)).filter_by(merchant_id=mid)) == 2
        merchant.grant([c for c in merchant.authorized_app_codes if c != "group_buy"])
    reject(client.get(M + "/stores", headers=h), 20001)
    reject(client.get(f"{C}/store/{mid}"), 20001)
    reject(buy(client, body, "revoked"), 20001)
    reject(buy(client, body), 20001)
    reject(client.get(f"{C}/orders/{paid['order_no']}"), 20001)


def test_catalogue_and_tenant_boundaries(client, shop, login):
    h, data, body = shop
    other = login("window_oem")
    foreign = read(client, other, "/stores")["items"][0]["id"]
    local = data["stores"][0]["id"]
    new = ok(client.post(M + "/stores", headers=h, json={"name": "南街店"}))
    branch = ok(client.post(M + "/stores", headers=h, json={
        "name": "南街二店", "is_branch": True, "parent_store_id": new["id"]}))
    reject(client.put(M + "/stores", headers=h, json={"id": new["id"], "is_branch": True,
                                                      "parent_store_id": branch["id"]}))
    reject(client.put(M + "/stores", headers=h, json={"id": branch["id"], "parent_store_id": foreign}), 40004)
    reject(client.delete(M + "/stores", headers=h, params={"id": foreign}), 40004)
    reject(client.delete(M + "/stores", headers=h, params={"id": new["id"]}))
    staff = ok(client.post(M + "/verifiers", headers=h, json={"employee_name": "小陈", "store_ids": [branch["id"]]}))
    reject(client.put(M + "/verifiers", headers=h, json={"id": staff["id"], "store_ids": [foreign]}), 40004)
    ok(client.put(M + "/verifiers", headers=h, json={"id": staff["id"], "enabled": False}))
    assert not read(client, h, "/verifiers")["items"][0]["enabled"]
    ok(client.request("DELETE", M + "/verifiers", headers=h, json={"id": staff["id"]}))
    category = ok(client.post(M + "/categories", headers=h, json={"name": "新品", "sort_order": -5}))
    assert read(client, h, "/categories")["items"][0]["id"] == category["id"]
    product = dict(title="下午茶", category_id=category["id"], price_fen=1599, stock=4, applicable_store_ids=[local])
    for invalid in (15.99, "1599", True, -1, 0):
        reject(client.post(M + "/products", headers=h, json={**product, "price_fen": invalid}))
    reject(client.post(M + "/products", headers=h, json={**product, "applicable_store_ids": [foreign]}), 40004)
    item = ok(client.post(M + "/products", headers=h, json=product))
    reject(client.delete(M + f"/categories/{category['id']}", headers=h))
    reject(client.put(M + f"/products/{item['id']}", headers=other, json={"stock": 0}), 40004)
    ok(client.put(M + f"/products/{item['id']}", headers=h, json={"status": "off_sale"}))
    reject(buy(client, {**body, "product_id": item["id"]}))
    reject(buy(client, {**body, "store_id": foreign}), 40004)
    other_member = read(client, other, "/members")["items"][0]["id"]
    reject(buy(client, {**body, "member_id": other_member}), 40004)
    reject(buy(client, {**body, "product_id": read(client, other, "/products")["items"][0]["id"]}), 40004)
    public = ok(client.get(f"{C}/store/{data['merchant_id']}"))
    assert all(row["id"] != item["id"] for row in public["products"])
    for path, row in (("products", item), ("categories", category), ("stores", branch), ("stores", new)):
        ok(client.delete(f"{M}/{path}/{row['id']}", headers=h))


def test_sale_refund_and_commission_reversal_are_one_cash_transaction(client, shop, login):
    h, data, body = shop
    mid = body["merchant_id"]
    with core.transaction() as db:
        ledger_count = db.scalar(select(func.count(MerchantLedger.id)))
        balance = db.get(core.Merchant, mid).credit_balance
    payload = {**body, "quantity": 2, "amount_fen": 1, "promoter_code": "P-001"}
    results = simultaneous(*[lambda: buy(client, payload, "same-order") for _ in range(3)])
    first = ok(results[0])
    assert all(ok(r) == first for r in results)
    assert first["payment_mode"] == "mock" and first["amount_fen"] == 13600
    no = first["order_no"]
    reject(buy(client, {**payload, "quantity": 1}, "same-order"), 40009)
    assert read(client, h, "/overview")["today_received_fen"] == 20400
    assert read(client, h, "/products")["items"][0]["stock"] == 97
    assert read(client, h, "/distribution/commissions", order_no=no)["items"][0]["amount_fen"] == 1360
    assert read(client, h, "/distribution/relations")["total"] == 1
    other = login("window_oem")
    other_mid = ok(client.get("/api/v1/auth/me", headers=other))["merchant_id"]
    reject(client.post(f"{M}/orders/{no}/refund", headers=other), 40004)
    reject(client.post(f"{C}/orders/{no}/refund-apply", json={"merchant_id": other_mid}), 40004)
    reject(client.get(f"{C}/orders/{no}", params={"customer_id": "wrong"}), 40004)
    assert read(client, other, "/orders", order_no=no)["total"] == 0
    applying = ok(client.post(f"{C}/orders/{no}/refund-apply", json={"reason": "行程变更"}))
    assert applying["refund_status"] == "refunding" and applying["voucher_code"] is None
    assert read(client, h, "/overview")["pending_refund_count"] == 1
    verification = dict(voucher_code=first["voucher_code"], store_id=first["store_id"])
    reject(client.post(M + "/verify/voucher", headers=h, json=verification))
    ok(client.put(M + "/distribution/config", headers=h, json={"commission_rate_pct": 50}))
    refunded = simultaneous(*[lambda: client.post(f"{M}/orders/{no}/refund", headers=h) for _ in range(3)])
    assert all(ok(r)["refund_status"] == "refunded" for r in refunded)
    assert ok(client.get(f"{C}/orders/{no}"))["voucher_code"] is None
    reject(client.post(M + "/verify/voucher", headers=h, json=verification))
    rows = read(client, h, "/distribution/commissions", order_no=no)["items"]
    assert [(r["event"], r["amount_fen"]) for r in rows] == [("reversal", -1360), ("commission", 1360)]
    assert read(client, h, "/overview")["today_received_fen"] == 6800
    assert read(client, h, "/dashboard", store_id=first["store_id"])["received_fen"] == 6800
    assert read(client, h, "/products")["items"][0]["stock"] == 99
    with core.transaction() as db:
        entries = {r.event: r.amount_fen for r in db.scalars(select(CashEntry).filter_by(reference=no))}
        assert entries == {"order_paid": 13600, "order_refunded": -13600,
                           "commission": -1360, "commission_reversal": 1360}
        assert db.scalar(select(func.count(MerchantLedger.id))) == ledger_count
        assert db.get(core.Merchant, mid).credit_balance == balance


def test_redemption_checks_paid_terms_staff_expiry_count_and_filters(client, shop, login, idem):
    h, data, body = shop
    a, b = [s["id"] for s in data["stores"]]
    ok(client.put(M + "/distribution/config", headers=h, json={"settle_node": "verified"}))
    order = ok(buy(client, {**body, "quantity": 2, "promoter_code": "P-2"}))
    no = order["order_no"]
    assert read(client, h, "/distribution/commissions", order_no=no)["items"][0]["status"] == "pending"
    reject(buy(client, {**body, "store_id": b}))
    ok(client.put(M + "/products", headers=h, json={"id": body["product_id"], "applicable_store_ids": [b]}))
    verify = {"voucher_code": order["voucher_code"], "store_id": a}
    reject(client.post(M + "/verify/voucher", headers=h, json={**verify, "store_id": b}))
    reject(client.post(M + "/verify/voucher", headers=h, json={**verify, "count": 3}))
    reject(client.post(M + "/verify/voucher", headers=h, json={**verify, "count": 0}))
    reject(client.post(M + "/verify/voucher", headers=h, json={**verify, "verifier_name": "无权限"}), 10003)
    other = login("window_oem")
    other_store = read(client, other, "/stores")["items"][0]["id"]
    reject(client.post(M + "/verify/voucher", headers=other, json={**verify, "store_id": other_store}), 40004)
    key = idem(h)
    first = ok(client.post(M + "/verify/voucher", headers=key, json={**verify, "verifier_name": "前台"}))
    assert first["remaining_count"] == 1 and first["use_status"] == "partial"
    assert ok(client.post(M + "/verify/voucher", headers=key, json={**verify, "verifier_name": "前台"})) == first
    reject(client.post(f"{M}/orders/{no}/refund", headers=h))
    reject(client.post(f"{C}/orders/{no}/refund-apply"))
    assert read(client, h, "/orders", order_no=no, use_status="partial", store_id=a)["total"] == 1
    second = ok(client.post(M + "/verify/voucher", headers=h, json=verify))
    assert second["remaining_count"] == 0 and second["use_status"] == "used"
    reject(client.post(M + "/verify/voucher", headers=h, json=verify))
    assert read(client, h, "/distribution/commissions", order_no=no)["items"][0]["status"] == "settled"
    today = core.now().date().isoformat()
    assert read(client, h, "/verify/voucher-records", order_no=no, store_id=a, start_date=today, end_date=today)["total"] == 2
    assert read(client, h, "/verify/voucher-records", store_id=b)["total"] == 0
    assert read(client, h, "/dashboard", store_id=a)["verified_count"] == 1
    assert len(ok(client.get(f"{C}/orders/{no}"))["verification_records"]) == 2
    with core.transaction() as db:
        seed = db.scalar(select(Order).filter_by(voucher_code="V-COFFEE-001"))
        seed.expires_at = (core.now() - timedelta(days=1)).isoformat()
    reject(client.post(M + "/verify/voucher", headers=h, json={"voucher_code": "V-COFFEE-001", "store_id": a}))
    with core.transaction() as db:
        seed = db.scalar(select(Order).filter_by(voucher_code="V-COFFEE-001"))
        seed.expires_at, seed.pay_status = (core.now() + timedelta(days=1)).isoformat(), "cancelled"
    reject(client.post(M + "/verify/voucher", headers=h, json={"voucher_code": "V-COFFEE-001", "store_id": a}))
    assert read(client, h, "/overview")["today_received_fen"] == order["amount_fen"]
    assert read(client, h, "/dashboard")["received_fen"] == order["amount_fen"]


def test_booking_capacity_reschedule_and_distinct_verification_desks(client, shop, login, idem):
    h, data, body = shop
    a, b = [s["id"] for s in data["stores"]]
    d1, d2 = data["booking_forms"][0]["available_dates"][:2]
    template = dict(service_name="单人证件照", store_id=a, available_dates=[d1, d2],
                    time_slots=[{"slot": "10:30", "capacity": 1, "booked": 8},
                                {"slot": "14:00", "capacity": 1}], required_fields=["phone"])
    form = ok(client.post(M + "/booking-forms", headers=h, json=template))
    assert form["time_slots"][0]["booked"] == 0
    booking = dict(merchant_id=body["merchant_id"], form_id=form["id"], store_id=a, booking_date=d1, slot="10:30")
    reject(client.post(C + "/bookings", json=booking))
    booking.update(phone="13900000001")
    reject(client.post(C + "/bookings", json={**booking, "store_id": b}))
    reject(client.post(C + "/bookings", json={**booking, "booking_date": "2020-01-01"}))
    reject(client.post(C + "/bookings", json={**booking, "slot": "16:00"}))
    ticket_key = idem({})
    first = ok(client.post(C + "/bookings", json=booking, headers=ticket_key))
    assert first == ok(client.post(C + "/bookings", json=booking, headers=ticket_key))
    reject(client.post(C + "/bookings", json=booking), 40009)
    reject(client.post(C + "/bookings", json={**booking, "phone": "13900000002"}))
    ok(client.post(C + "/bookings", json={**booking, "booking_date": d2, "phone": "13900000002"}))
    no = first["booking_no"]
    move = f"{M}/bookings/{no}/reschedule"
    target = {"new_date": d2, "new_slot": "10:30"}
    reject(client.post(move, headers=h, json=target))
    reject(client.put(M + f"/booking-forms/{form['id']}", headers=h, json={"available_dates": [d2]}))
    reject(client.delete(M + f"/booking-forms/{form['id']}", headers=h))
    assert read(client, h, "/bookings", booking_date=d1, store_id=a, status="booked")["total"] == 1

    def occupancy(day):
        forms = read(client, h, "/booking-forms", store_id=a, booking_date=day)["items"]
        item = next(row for row in forms if row["id"] == form["id"])
        return [slot["booked"] for slot in item["time_slots"]]

    assert occupancy(d1) == [1, 0] and occupancy(d2) == [1, 0]
    target["new_slot"] = "14:00"
    other = login("window_oem")
    reject(client.post(move, headers=other, json=target), 40004)
    assert ok(client.post(move, headers=h, json=target))["slot"] == "14:00"
    ok(client.post(move, headers=h, json=target))
    assert occupancy(d1) == [0, 0] and occupancy(d2) == [1, 1]
    ok(client.post(C + "/bookings", json={**booking, "phone": "13900000003"}))
    checked = {"store_id": a, "booking_code": first["booking_code"]}
    reject(client.post(M + "/verify/booking", headers=h, json={**checked, "booking_code": "V-COFFEE-001"}))
    reject(client.post(M + "/verify/voucher", headers=h, json={"voucher_code": first["booking_code"], "store_id": a}))
    reject(client.post(M + "/verify/booking", headers=h, json={**checked, "store_id": b}))
    result = ok(client.post(M + "/verify/booking", headers=h, json=checked))
    assert (result["booking_date"], result["slot"], result["status"]) == (d2, "14:00", "verified")
    reject(client.post(M + "/verify/booking", headers=h, json=checked))
    reject(client.post(move, headers=h, json={"new_date": d1, "new_slot": "14:00"}))
    assert read(client, h, "/verify/booking-records", store_id=a, booking_no=no)["total"] == 1
    assert read(client, other, "/verify/booking-records", booking_no=no)["total"] == 0
    assert read(client, h, "/verify/voucher-records")["total"] == 0
    assert read(client, h, "/overview")["booking_count"] == 3


def test_races_for_final_inventory_seat_and_refund_or_use(client, shop):
    h, data, body = shop
    ok(client.put(M + "/products", headers=h, json={"id": body["product_id"], "stock": 1}))
    results = simultaneous(*[lambda: buy(client, body) for _ in range(3)])
    assert sorted(r.json()["code"] for r in results) == [0, 40001, 40001]
    order = ok(next(r for r in results if r.status_code == 200))
    code = {"voucher_code": order["voucher_code"], "store_id": order["store_id"]}
    responses = simultaneous(lambda: client.post(M + "/verify/voucher", headers=h, json=code),
                             lambda: client.post(f"{M}/orders/{order['order_no']}/refund", headers=h))
    assert sorted(r.json()["code"] for r in responses) == [0, 40001]
    current = ok(client.get(f"{C}/orders/{order['order_no']}"))
    assert (current["used_count"], current["refund_status"]) in {(1, "none"), (0, "refunded")}
    stock = read(client, h, "/products")["items"][0]["stock"]
    assert stock == (1 if current["refund_status"] == "refunded" else 0)
    form = data["booking_forms"][0]
    payload = {"form_id": form["id"], "booking_date": form["available_dates"][0], "slot": "10:00", "name": "小陈"}
    responses = simultaneous(*[lambda n=i: client.post(C + "/bookings", json={**payload, "phone": f"1390000000{n}"})
                               for i in range(4)])
    assert sorted(r.json()["code"] for r in responses) == [0, 0, 40001, 40001]
    public = ok(client.get(f"{C}/store/{body['merchant_id']}"))
    assert public["booking_forms"][0]["time_slots"][0]["remaining"] == 0


def test_failed_writes_roll_back_cash_stock_and_new_booking_seat(client, shop, monkeypatch):
    h, data, body = shop
    original = group_buy.sales.distribution.on_paid

    def fail_after_commission(*args):
        original(*args)
        core.fail(40001, "模拟结算失败")

    monkeypatch.setattr(group_buy.sales.distribution, "on_paid", fail_after_commission)
    reject(buy(client, {**body, "promoter_code": "PROMO-X"}))
    assert read(client, h, "/orders")["total"] == 1
    assert read(client, h, "/distribution/relations")["total"] == 0
    assert read(client, h, "/distribution/commissions")["total"] == 0
    with core.transaction() as db:
        assert db.get(Product, body["product_id"]).stock == 99
        assert db.scalar(select(func.count(CashEntry.id)).filter_by(
            merchant_id=body["merchant_id"], event="order_paid")) == 1
    form = data["booking_forms"][0]
    d1, d2 = form["available_dates"][:2]
    payload = {"form_id": form["id"], "booking_date": d1, "slot": "10:00", "name": "小陈", "phone": "13900000000"}
    ticket = ok(client.post(C + "/bookings", json=payload))
    # Simulate an inconsistent old seat. The new seat must be rolled back if releasing the old one fails.
    with core.transaction() as db:
        db.scalar(select(BookingSlot).filter_by(form_id=form["id"], booking_date=d1, slot="10:00")).booked = 0
    reject(client.post(f"{M}/bookings/{ticket['booking_no']}/reschedule", headers=h,
                       json={"new_date": d2, "new_slot": "14:00"}))
    assert read(client, h, "/bookings")["items"][0]["booking_date"] == d1
    fresh = ok(client.get(f"{C}/store/{body['merchant_id']}"))["booking_forms"][0]
    assert fresh["slots_by_date"][d2][1]["booked"] == 0


def test_empty_form_deletion_and_foreign_keys_are_tenant_scoped(client, shop, login):
    h, data, body = shop
    other = login("window_oem")
    foreign = read(client, other, "/stores")["items"][0]["id"]
    other_member = read(client, other, "/members")["items"][0]["id"]
    store = data["stores"][0]["id"]
    template = dict(store_id=store, service_name="拉花体验", required_fields=[],
                    available_dates=data["booking_forms"][0]["available_dates"][:2],
                    time_slots=[{"slot": "16:00", "capacity": 2}])
    reject(client.post(M + "/booking-forms", headers=h, json={**template, "store_id": foreign}), 40004)
    test_form = ok(client.post(M + "/booking-forms", headers=h, json=template))
    fid = test_form["id"]
    path = f"{M}/booking-forms/{fid}"
    reject(client.put(path, headers=h, json={"store_id": foreign}), 40004)
    reject(client.delete(path, headers=other), 40004)
    reservation = {"merchant_id": body["merchant_id"], "form_id": fid, "slot": "16:00",
                   "booking_date": template["available_dates"][0]}
    reject(client.post(C + "/bookings", json={**reservation, "store_id": foreign}))
    reject(client.post(C + "/bookings", json={**reservation, "member_id": other_member}), 40004)
    other_form = read(client, other, "/booking-forms")["items"][0]["id"]
    reject(client.post(C + "/bookings", json={**reservation, "form_id": other_form}), 40004)
    reject(client.post(M + "/verifiers", headers=h, json={
        "employee_name": "小王", "store_ids": [store], "miniapp_member_id": other_member}), 40004)
    edited = ok(client.put(path, headers=h, json={"service_name": "手冲体验"}))
    assert edited["available_dates"] == template["available_dates"] and edited["time_slots"][0]["capacity"] == 2
    ok(client.request("DELETE", M + "/booking-forms", headers=h, json={"id": fid}))
    with core.transaction() as db:
        assert db.scalar(select(func.count(BookingSlot.id)).filter_by(form_id=fid)) == 0
    reject(client.post(C + "/bookings", json=reservation), 40004)
    new = ok(client.post(M + "/products", headers=h, json=dict(title="限时款", price_fen=600, stock=2)))
    ok(client.put(M + "/distribution/config", headers=h, json={"product_ids": [new["id"]]}))
    reject(client.delete(f"{M}/products/{new['id']}", headers=h))


def test_verifier_scope_and_refund_failure_roll_back_all_effects(client, shop, monkeypatch):
    h, data, body = shop
    a, b = [item["id"] for item in data["stores"]]
    paid = ok(buy(client, {**body, "promoter_code": "REFUND-TEST"}))
    no = paid["order_no"]
    staff = ok(client.post(M + "/verifiers", headers=h, json={"employee_name": "乙店员工", "store_ids": [b]}))
    code = {"voucher_code": paid["voucher_code"], "store_id": a, "verifier_id": staff["id"]}
    reject(client.post(M + "/verify/voucher", headers=h, json=code), 10003)
    ok(client.put(M + f"/verifiers/{staff['id']}", headers=h, json={"store_ids": [a], "enabled": False}))
    reject(client.post(M + "/verify/voucher", headers=h, json=code), 10003)
    withdrawal = ok(client.post(M + "/distribution/withdrawals", headers=h, json={
        "promoter_code": "REFUND-TEST", "apply_fen": 680}))
    ok(client.post(f"{C}/orders/{no}/refund-apply"))
    original = group_buy.sales.distribution.on_refunded

    def fail_after_reversal(*args):
        original(*args)
        core.fail(40001, "模拟退款冲回失败")

    with monkeypatch.context() as patch:
        patch.setattr(group_buy.sales.distribution, "on_refunded", fail_after_reversal)
        reject(client.post(f"{M}/orders/{no}/refund", headers=h))
    assert ok(client.get(f"{C}/orders/{no}"))["refund_status"] == "refunding"
    assert read(client, h, "/products")["items"][0]["stock"] == 98
    commissions = read(client, h, "/distribution/commissions", order_no=no)
    assert commissions["total"] == 1 and commissions["items"][0]["status"] == "settled"
    assert read(client, h, "/distribution/withdrawals")["items"] == [withdrawal]
    with core.transaction() as db:
        assert set(db.scalars(select(CashEntry.event).filter_by(reference=no))) == {"order_paid", "commission"}
        assert db.scalar(select(CashEntry).filter_by(event="withdrawal_release")) is None
    assert ok(client.post(f"{M}/orders/{no}/refund", headers=h))["refund_status"] == "refunded"
    assert read(client, h, "/distribution/withdrawals")["items"][0]["status"] == "cancelled"
    assert read(client, h, "/products")["items"][0]["stock"] == 99


def test_portal_dashboard_stores_and_customer_fields(client, shop, idem):
    h, data, body = shop
    main = read(client, h, "/stores")["items"][0]
    assert not main["is_branch"] and main["id"] == data["stores"][0]["id"]
    branch = ok(client.post(M + "/stores", headers=h, json={"name": "西街店", "is_branch": True}))
    assert branch["parent_store_id"] == main["id"]
    ok(client.post(M + "/stores", headers=h, json={"name": "第二总店"}))
    reject(client.post(M + "/stores", headers=h, json={"name": "未定归属分店", "is_branch": True}))
    overview = read(client, h, "/overview")
    assert overview["today_revenue_fen"] == overview["today_received_fen"] == 6800
    assert overview["today_orders"] == overview["today_order_count"] == 1
    dashboard = read(client, h, "/dashboard", store_id="")
    assert dashboard["store_id"] is None and len(dashboard["items"]) == 4
    assert sum(row["revenue_fen"] for row in dashboard["items"]) == dashboard["received_fen"] == 6800
    assert read(client, h, "/dashboard", store_id=str(main["id"]))["items"][0]["revenue_fen"] == 6800
    reject(client.get(M + "/dashboard?store_id=invalid", headers=h))

    buyer = {"customer_name": "到店顾客", "customer_phone": "13800138000"}
    order = ok(buy(client, {"merchant_id": body["merchant_id"], "product_id": body["product_id"], **buyer}))
    assert order["store_id"] == main["id"]
    assert ok(client.get(f"{C}/orders/{order['order_no']}", params={"customer_id": buyer["customer_phone"]}))
    form = data["booking_forms"][0]
    day, later = form["available_dates"][:2]
    booking = ok(client.post(C + "/bookings", headers=idem({}), json={
        "form_id": form["id"], **buyer, "booking_date": day, "time_slot": "10:00-12:00"}))
    assert booking["slot"] == booking["time_slot"] == "10:00-12:00"
    assert booking["customer_name"] == buyer["customer_name"] and booking["customer_phone"] == buyer["customer_phone"]
    moved = ok(client.post(f"{M}/bookings/{booking['booking_no']}/reschedule", headers=h,
                           json={"new_date": later, "new_slot": "14:00-16:00"}))
    assert moved["slot"] == moved["time_slot"] == "14:00-16:00"
    custom = ok(client.post(M + "/booking-forms", headers=h, json={
        "service_name": "拍摄", "store_id": main["id"], "available_dates": [day],
        "time_slots": [{"slot": "10:00-12:00", "capacity": 2}], "required_fields": ["customer_name", "customer_phone"]}))
    payload = {"form_id": custom["id"], "booking_date": day, "time_slot": "10:00-12:00"}
    reject(client.post(C + "/bookings", json={**payload, "customer_name": "缺少电话"}))
    ok(client.post(C + "/bookings", json={**payload, **buyer}))
    latest = read(client, h, "/bookings")["items"][0]
    assert latest["customer_name"] == "到店顾客" and latest["customer_phone"] == "13800138000"
    assert latest["time_slot"] == latest["slot"] == "10:00-12:00"
