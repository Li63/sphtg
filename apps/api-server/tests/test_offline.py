"""Public QR and NFC journeys exercise the real auth, receipts and transaction middleware."""
from concurrent.futures import ThreadPoolExecutor
from datetime import timedelta

import pytest
from sqlalchemy import select

from app import core, nfc, store_qr
from app.commerce import CashEntry

QR = "/api/v1/merchant/store-qr"
NFC = "/api/v1/merchant/nfc"
SCAN = "/api/v1/customer/store-qr/COFFEE-QR"
TAP = "/api/v1/customer/nfc/COFFEE-NFC"


def ok(response):
    payload = response.json()
    assert response.status_code == 200 and payload["code"] == 0, payload
    assert payload["request_id"].startswith("req_")
    return payload["data"]


def rejected(response, code=40001):
    assert 400 <= response.status_code < 500 and response.json()["code"] == code, response.text


def items(client, url, headers):
    return ok(client.get(url, headers=headers))["items"]


def test_seed_h5_and_merchant_lists(client, login):
    for user, code in (("coffee_direct", "COFFEE"), ("window_oem", "WINDOW")):
        headers = login(user)
        shop, = items(client, QR + "/shops", headers)
        tag, = items(client, NFC + "/tags", headers)
        assert shop["short_url"] == "/c/store-qr/" + code + "-QR"
        assert tag["short_url"] == "/c/nfc/" + code + "-NFC"
        scan = ok(client.get("/api/v1/customer/store-qr/" + shop["qr_code"]))
        tap = ok(client.get("/api/v1/customer/nfc/" + tag["tag_code"]))
        assert scan["shop"]["id"] == shop["id"] and tap["store"]["id"] == tag["store_id"]
        assert all(scan[key] for key in ("coupons", "popups", "wechat_shops", "redpackets"))
        assert all(tap[key] for key in ("share_items", "topics", "tools", "lotteries"))
        assert {row["platform"] for row in tap["copywritings"]} == {
            "douyin_kuaishou", "xiaohongshu", "moments", "dianping", "checkin"}
        assert {tool["tool_type"] for tool in tap["tool_items"]} == {"group_buy", "wifi", "miniapp", "custom_link"}
        assert "channel" not in scan and "merchant_id" not in scan["shop"]
        for path in ("overview", "coupons", "popups", "wechat-shops", "redpackets", "channel-config"):
            assert ok(client.get(QR + "/" + path, headers=headers))
        for path in ("overview", "copywritings", "topics", "tools", "share-items", "prizes", "lotteries"):
            assert ok(client.get(NFC + "/" + path, headers=headers))


def test_claim_verify_and_independent_cash_journal(client, login, idem):
    merchant = login("coffee_direct")
    scan = ok(client.get(SCAN))
    shop_id, coupon = scan["shop"]["id"], scan["coupons"][0]
    with core.transaction() as db:
        mid = db.get(store_qr.Shop, shop_id).merchant_id
        balance = db.get(core.Merchant, mid).credit_balance
    guest = {"phone": "13800000000", "coupon_id": coupon["id"]}
    key = idem({})
    claim = ok(client.post(SCAN + "/claim", json=guest, headers=key))
    assert ok(client.post(SCAN + "/claim", json=guest, headers=key)) == claim
    rejected(client.post(SCAN + "/claim", json=guest), 40009)
    assert "13800000000" not in str(claim)
    cashier = {"store_id": shop_id, "claim_code": claim["claim_code"],
               "order_amount_fen": coupon["min_spend_fen"], "dry_run": True}
    verify = QR + "/verify-discount"
    rejected(client.post(verify, headers=merchant, json={**cashier, "order_amount_fen": 1}))
    rejected(client.post(verify, headers=merchant, json={**cashier, "order_amount_fen": 6000.1}))
    rejected(client.post(verify, headers=merchant, json={**cashier, "dry_run": 0}))
    assert ok(client.post(verify, json=cashier, headers=merchant))["verified"] is False
    assert not items(client, QR + "/orders", merchant)
    # Editing or withdrawing an offer must not change the terms already accepted.
    ok(client.put(QR + "/coupons", headers=merchant, json={"id": coupon["id"], "discount_fen": 1}))
    ok(client.delete(QR + f"/coupons/{coupon['id']}", headers=merchant))
    rejected(client.post(SCAN + "/claim", json={**guest, "phone": "13800000001"}))
    cashier["dry_run"] = False
    key = idem(merchant)
    order = ok(client.post(verify, json=cashier, headers=key))
    assert order["verified"] and order["payment_mode"] == "mock"
    assert order["amount_fen"] == coupon["min_spend_fen"] - coupon["discount_fen"]
    assert ok(client.post(verify, json=cashier, headers=key)) == order
    rejected(client.post(verify, json=cashier, headers=merchant), 40009)
    rejected(client.post(verify, json={**cashier, "dry_run": True}, headers=merchant), 40009)
    direct = {"phone": guest["phone"], "amount_fen": 3200}
    key = idem({})
    payment = ok(client.post(SCAN + "/claim", json=direct, headers=key))
    assert payment["payment_mode"] == "mock" and payment["amount_fen"] == 3200
    assert ok(client.post(SCAN + "/claim", json=direct, headers=key)) == payment
    rejected(client.post(SCAN + "/claim", json={**direct, "amount_fen": 5000}, headers=key), 40009)
    summary = ok(client.get(QR + "/overview", headers=merchant))
    assert summary == {"participant_count": 1, "claim_count": 1, "verified_count": 1,
                       "claimed_count": 1, "order_count": 2, "total_amount_fen": order["amount_fen"] + 3200,
                       "total_revenue_fen": order["amount_fen"] + 3200}
    participant, = items(client, QR + "/participants", merchant)
    assert participant["claim_count"] == 1 and participant["order_count"] == 2
    assert guest["phone"] not in str(participant)
    with core.transaction() as db:
        entries = list(db.scalars(select(CashEntry).filter_by(merchant_id=mid, app_code="store_qr")))
        assert sum(row.amount_fen for row in entries) == summary["total_amount_fen"]
        assert {row.reference for row in entries} == {order["order_no"], payment["order_no"]}
        assert db.get(core.Merchant, mid).credit_balance == balance


def test_coupon_windows_shop_scope_and_expiry(client, login):
    merchant, other = login("coffee_direct"), login("window_oem")
    shop = ok(client.get(SCAN))["shop"]
    new = ok(client.post(QR + "/shops", headers=merchant, json={"name": "分店", "review_status": "pending"}))
    url = "/api/v1/customer/store-qr/" + new["qr_code"]
    rejected(client.get(url))
    ok(client.put(QR + f"/shops/{new['id']}", headers=merchant, json={"review_status": "approved"}))
    assert ok(client.get(url))["coupons"] == []
    body = {"title": "到店礼", "store_id": new["id"], "min_spend_fen": 0, "discount_fen": 100,
            "start_at": (core.now() + timedelta(hours=1)).isoformat()}
    rejected(client.post(QR + "/coupons", headers=other, json=body), 40004)
    rejected(client.post(QR + "/coupons", headers=merchant, json={**body, "end_at": core.stamp()}))
    coupon = ok(client.post(QR + "/coupons", headers=merchant, json=body))
    guest = {"customer_id": "visitor", "coupon_id": coupon["id"]}
    rejected(client.post(url + "/claim", json=guest))
    ok(client.put(QR + f"/coupons/{coupon['id']}", headers=merchant, json={"start_at": None}))
    rejected(client.post(SCAN + "/claim", json=guest))
    rejected(client.post(SCAN.replace("COFFEE", "WINDOW") + "/claim", json=guest), 40004)
    claim = ok(client.post(url + "/claim", json=guest))
    verify = {"claim_code": claim["claim_code"], "order_amount_fen": 300, "dry_run": False,
              "store_id": shop["id"]}
    rejected(client.post(QR + "/verify-discount", headers=merchant, json=verify))
    rejected(client.post(QR + "/verify-discount", headers=other, json=verify), 40004)
    with core.transaction() as db:
        db.get(store_qr.Claim, claim["id"]).expires_at = (core.now() - timedelta(hours=1)).isoformat()
    rejected(client.post(QR + "/verify-discount", headers=merchant, json={**verify, "store_id": new["id"]}))
    assert not items(client, QR + "/orders", merchant)


def test_redaction_public_promotion_and_unauthorized_writes(client, login, monkeypatch):
    merchant = login("coffee_direct")
    url = QR + "/channel-config"
    payload = {"wechat": {"app_secret": "hide-me"}, "sms_api_key": "hide-me", "merchant_no": "M123"}
    redacted = ok(client.put(url, json=payload, headers=merchant))
    assert "hide-me" not in str(redacted) and redacted["merchant_no"] == "M123"
    assert ok(client.get(url, headers=merchant)) == redacted
    ok(client.put(url, headers=merchant, json=redacted))
    with core.transaction() as db:
        mid = db.scalar(select(store_qr.Shop.merchant_id).filter_by(qr_code="COFFEE-QR"))
        assert db.get(store_qr.Channel, mid).config["wechat"] == payload["wechat"]
    assert "M123" not in client.get(SCAN).text
    for path in ("redpackets", "popups", "wechat-shops"):
        ok(client.post(QR + "/" + path, headers=merchant, json={"title": "补充活动", "url": "/c/activity"}))
        assert ok(client.get(SCAN))[path.replace("-", "_")][0]["title"] == "补充活动"
    rejected(client.post(QR + "/popups", headers=merchant, json={"title": "无效", "url": "javascript:alert(1)"}))
    monkeypatch.setenv("LAIKE_ENV", "prod")
    rejected(client.post(SCAN + "/claim", json={"customer_id": "guest", "amount_fen": 123}), 10003)


def test_nfc_draft_attendance_and_verify(client, login, idem):
    merchant, other = login("coffee_direct"), login("window_oem")
    page = ok(client.get(TAP))
    share = {"share_item_id": page["share_items"][0]["id"], "customer_id": "visitor"}
    key = idem({})
    record = ok(client.post(TAP + "/share", headers=key, json=share))
    assert record["draft"]["used"] and record["draft"]["content"]
    assert ok(client.post(TAP + "/share", headers=key, json=share)) == record
    assert len(items(client, NFC + "/share-records", merchant)) == 1
    lottery = page["lotteries"][0]
    req = {"customer_id": "visitor", "lottery_id": lottery["id"]}
    key = idem({})
    won = ok(client.post(TAP + "/draw", json=req, headers=key))
    assert won["won"] and not won["verified"] and won["claim_code"]
    assert ok(client.post(TAP + "/draw", json=req, headers=key)) == won
    rejected(client.post(TAP + "/draw", json=req), 40009)
    prize, = items(client, NFC + "/prizes", merchant)
    assert prize["remaining_stock"] == lottery["prize"]["remaining_stock"] - 1 == won["remaining_stock"]
    verify = NFC + f"/prize-claims/{won['id']}/verify"
    rejected(client.post(verify, headers=other), 40004)
    rejected(client.post(verify, headers=merchant, json={"claim_code": "wrong"}))
    rejected(client.post(verify, headers=merchant, json={"store_id": page["store"]["id"] + 1}))
    key = idem(merchant)
    verified = ok(client.post(verify, headers=key))
    assert verified["verified"] and ok(client.post(verify, headers=key)) == verified
    rejected(client.post(verify, headers=merchant), 40009)
    assert items(client, NFC + "/prize-claims", merchant) == [verified]
    summary = ok(client.get(NFC + "/overview", headers=merchant))
    assert summary["share_count"] == summary["prize_claim_count"] == summary["verified_count"] == 1


def test_nfc_unbind_replay_rebind_and_tenant_scope(client, login, idem):
    merchant, other = login("coffee_direct"), login("window_oem")
    first = ok(client.get(TAP))
    tag, = items(client, NFC + "/tags", merchant)
    new = ok(client.post(NFC + "/stores", headers=merchant, json={"name": "分店"}))
    rejected(client.post(NFC + "/tags", headers=other, json={"store_id": new["id"], "tag_code": "test"}), 40004)
    rejected(client.delete(NFC + f"/tags/{tag['id']}", headers=other), 40004)
    key, guest = idem({}), {"customer_id": "visitor"}
    ok(client.post(TAP + "/draw", headers=key, json=guest))
    ok(client.delete(NFC + f"/tags/{tag['id']}", headers=merchant))
    assert not items(client, NFC + "/tags", merchant)
    assert "已停用" in client.get(TAP).json()["message"]
    rejected(client.post(TAP + "/draw", headers=key, json=guest))
    rejected(client.post(TAP + "/share", json=guest))
    other_store = items(client, NFC + "/stores", other)[0]
    rejected(client.post(NFC + "/tags", headers=other, json={"store_id": other_store["id"],
                                                            "tag_code": tag["tag_code"]}), 40009)
    ok(client.post(NFC + "/tags", headers=merchant, json={"store_id": new["id"], "tag_code": tag["tag_code"]}))
    page = ok(client.get(TAP))
    assert page["store"]["id"] == new["id"] and not page["lotteries"] and not page["share_items"]
    rejected(client.post(TAP + "/draw", headers=key, json=guest), 40009)
    rejected(client.post(TAP + "/draw", json={**guest, "lottery_id": first["lotteries"][0]["id"]}), 40004)
    rejected(client.post(TAP + "/share", json={**guest, "share_item_id": first["share_items"][0]["id"]}), 40004)
    ok(client.put(NFC + "/stores", headers=merchant, json={"id": new["id"], "enabled": False}))
    rejected(client.get(TAP))


def test_nfc_platform_tools_and_draft_updates(client, login):
    merchant = login("coffee_direct")
    other = login("window_oem")
    copy = {"platform": "xiaohongshu", "content": "新品体验"}
    rejected(client.post(NFC + "/copywritings", headers=merchant, json={**copy, "platform": "other"}))
    created = ok(client.post(NFC + "/copywritings", headers=merchant, json=copy))
    assert all(row["platform"] == "xiaohongshu" for row in
               items(client, NFC + "/copywritings?platform=xiaohongshu", merchant))
    ok(client.delete(NFC + "/copywritings?id=" + str(created["id"]), headers=merchant))
    ok(client.post(NFC + "/topics", headers=merchant, json={"name": "夏天"}))
    draft = ok(client.post(NFC + "/share-items", headers=merchant, json={**copy, "title": "冰咖啡"}))
    url = NFC + f"/share-items/{draft['id']}"
    rejected(client.put(url, headers=other, json={"title": "越权"}), 40004)
    rejected(client.put(url, headers=merchant, json={"asset_ids": [99999999]}), 40004)
    changed = ok(client.put(url, headers=merchant, json={"title": "气泡冰咖啡"}))
    assert changed["title"] == "气泡冰咖啡" and changed["content"] == copy["content"]
    tool = {"tool_type": "wifi", "title": "上网", "ssid": "VIP", "wifi_password": "private-wifi"}
    wifi = ok(client.post(NFC + "/tools", headers=merchant, json=tool))
    assert wifi["wifi_password"] == "******"
    updated = ok(client.put(NFC + "/tools", headers=merchant, json={
        "id": wifi["id"], "ssid": "VIP-2", "wifi_password": wifi["wifi_password"]}))
    assert updated["ssid"] == "VIP-2"
    assert "private-wifi" not in client.get(TAP).text and "wifi_password" not in client.get(TAP).text
    with core.transaction() as db:
        assert db.get(nfc.Content, wifi["id"]).details["wifi_password"] == "private-wifi"


def test_draw_share_requirement_losing_result_and_last_unit(client, login):
    merchant = login("coffee_direct")
    prize = ok(client.post(NFC + "/prizes", headers=merchant, json={
        "name": "分享奖", "requires_share": True, "total_stock": 1}))
    data = {"prize_id": prize["id"], "probability_pct": 0}
    miss = ok(client.post(NFC + "/lotteries", headers=merchant, json=data))
    guest = {"customer_id": "guest", "lottery_id": miss["id"]}
    rejected(client.post(TAP + "/draw", json=guest))
    ok(client.post(TAP + "/share", json={"customer_id": "guest"}))
    draw = ok(client.post(TAP + "/draw", json=guest))
    assert not draw["won"] and not draw["claim_code"] and draw["remaining_stock"] == 1
    rejected(client.post(TAP + "/draw", json=guest), 40009)
    rejected(client.post(NFC + f"/prize-claims/{draw['id']}/verify", headers=merchant), 40004)
    assert not items(client, NFC + "/prize-claims", merchant)
    lottery = ok(client.post(NFC + "/lotteries", headers=merchant, json={**data, "probability_pct": 100}))
    ok(client.post(TAP + "/share", json={"customer_id": "second"}))

    def enter(customer):
        return client.post(TAP + "/draw", json={"customer_id": customer, "lottery_id": lottery["id"]})

    with ThreadPoolExecutor(max_workers=2) as pool:
        results = list(pool.map(enter, ("guest", "second")))
    assert sorted(result.json()["code"] for result in results) == [0, 40001]
    assert items(client, NFC + "/prizes", merchant)[0]["remaining_stock"] == 0
    assert len(items(client, NFC + "/prize-claims", merchant)) == 1


def test_concurrent_cashier_verification_is_single_use(client, login):
    merchant = login("coffee_direct")
    scan = ok(client.get(SCAN))
    coupon_id = scan["coupons"][0]["id"]
    claim = ok(client.post(SCAN + "/claim", json={"customer_id": "counter", "coupon_id": coupon_id}))
    payload = {"store_id": scan["shop"]["id"], "claim_code": claim["claim_code"],
               "order_amount_fen": 10000, "dry_run": False}

    def cashier(_):
        return client.post(QR + "/verify-discount", headers=merchant, json=payload)

    with ThreadPoolExecutor(max_workers=2) as pool:
        results = list(pool.map(cashier, range(2)))
    assert sorted(result.json()["code"] for result in results) == [0, 40009]
    assert len(items(client, QR + "/orders", merchant)) == 1


@pytest.mark.parametrize("base,url,action,app", [(NFC, TAP, "/share", "nfc"), (QR, SCAN, "/claim", "store_qr")])
def test_revocation_blocks_merchant_public_and_receipt_replay(client, login, idem, base, url, action, app):
    key, guest = idem({}), {"customer_id": "visitor"}
    if app == "store_qr":
        guest["coupon_id"] = ok(client.get(SCAN))["coupons"][0]["id"]
    ok(client.post(url + action, headers=key, json=guest))
    merchant = login("coffee_direct")
    rejected(client.get(base + "/overview"), 10001)
    rejected(client.get(base + "/overview", headers=login("agent_oem")), 10003)
    with core.transaction() as db:
        shop = db.scalar(select(core.Merchant).join(core.User).where(core.User.username == "coffee_direct"))
        shop.grant([code for code in shop.authorized_app_codes if code != app])
    rejected(client.get(url), 20001)
    rejected(client.get(base + "/overview", headers=merchant), 20001)
    rejected(client.post(url + action, headers=key, json=guest), 20001)


def test_portal_qr_anonymous_cookie_and_receipt_scope(client, login, idem):
    headers = login("coffee_direct")
    shop = ok(client.post(QR + "/shops", headers=headers, json={
        "name": "湖西店", "entity_name": "拾光餐饮有限公司", "address": "湖西路 19 号"}))
    assert shop["audit_status"] == "approved" and shop["entity_name"] == "拾光餐饮有限公司"
    coupon = ok(client.post(QR + "/coupons", headers=headers, json={
        "title": "晚餐券", "min_spend_fen": 5000, "discount_fen": 1000, "valid_days": 7}))
    url = "/api/v1/customer/store-qr/" + shop["qr_code"]
    assert ok(client.get(url))["coupons"][0]["id"] == coupon["id"]
    body, key = {"coupon_id": coupon["id"], "customer_name": "扫码顾客"}, idem({})
    claim = ok(client.post(url + "/claim", headers=key, json=body))
    assert ok(client.post(url + "/claim", headers=key, json=body)) == claim
    rejected(client.post(url + "/claim", headers=idem({}), json={**body, "customer_name": "换个昵称"}), 40009)
    participant, = items(client, QR + "/participants", headers)
    assert participant["customer_name"] == "扫码顾客" and participant["status"] == "claimed"
    assert participant["claim_code"] == claim["claim_code"]
    for dry_run in (True, False):
        check = ok(client.post(QR + "/verify-discount", headers=idem(headers), json={
            "claim_code": claim["claim_code"], "order_amount_fen": 6800,
            "store_id": shop["id"], "dry_run": dry_run}))
        assert check["payable_fen"] == 5800
    assert items(client, QR + "/participants", headers)[0]["status"] == "verified"
    client.cookies.clear()
    another = ok(client.post(url + "/claim", headers=key, json=body))
    assert claim["claim_code"] != another["claim_code"]
    summary = ok(client.get(QR + "/overview", headers=headers))
    assert summary["claimed_count"] == 2 and summary["total_revenue_fen"] == 5800


def test_portal_nfc_tools_guest_edits_and_prizes(client, login, idem):
    headers = login("coffee_direct")
    page = ok(client.get(TAP))
    assert page["tag"]["store_name"] == page["store"]["name"] and page["tag"]["location_label"]
    tools = ok(client.get(NFC + "/tools", headers=headers))
    assert tools["items"] and tools["wifi_ssid"] == page["tools"]["wifi_ssid"]
    patch = {**tools, "wifi_ssid": "LakeGuests", "wifi_auth": "OPEN",
             "custom_url": "/c/arrival", "group_buy_url": "/c/group-buy/1"}
    ok(client.put(NFC + "/tools", headers=headers, json=patch))
    saved = ok(client.get(TAP))
    for key in ("wifi_ssid", "wifi_auth", "custom_url", "group_buy_url"):
        assert patch[key] == saved["tools"][key]
    rejected(client.put(NFC + "/tools", headers=headers, json={**patch, "custom_url": "javascript:alert(1)"}))
    tag = ok(client.post(NFC + "/tags", headers=headers, json={
        "tag_code": "TABLE-08", "store_name": page["tag"]["store_name"], "location_label": "前厅 8 号"}))
    assert tag["status"] == "active" and tag["store_id"] == page["store"]["id"]
    url = "/api/v1/customer/nfc/TABLE-08"
    assert ok(client.get(url))["tag"]["location_label"] == "前厅 8 号"
    share = {"platform": "xiaohongshu", "content": "我自己写的到店体验"}
    ok(client.post(url + "/share", json=share))
    assert items(client, NFC + "/share-records", headers)[0]["content"] == share["content"]
    assert share["content"] not in client.get(url).text
    prize = ok(client.post(NFC + "/prizes", headers=headers, json={
        "name": "免单券", "total_stock": 50, "claim_rules": "限本店当月有效"}))
    assert prize["claim_rules"] == "限本店当月有效"
    req, key = {"customer_name": "碰一碰顾客"}, idem({})
    won = ok(client.post(url + "/draw", headers=key, json=req))
    assert won["won"] and won["claim_code"] and won["prize_name"]
    assert ok(client.post(url + "/draw", headers=key, json=req)) == won
    rejected(client.post(url + "/draw", headers=idem({}), json=req), 40009)
    overview = ok(client.get(NFC + "/overview", headers=headers))
    assert overview["active_tag_count"] == 2 and overview["copywriting_count"] == 5
    assert overview["claim_count"] == 1 and overview["share_count"] == 1
    new = ok(client.post(NFC + "/tags", headers=headers, json={
        "tag_code": "WEST-CAFE", "store_name": "新开分店", "location_label": "前台"}))
    assert new["store_id"] != page["store"]["id"]
    assert not ok(client.get("/api/v1/customer/nfc/WEST-CAFE"))["tools"]["wifi_ssid"]
    ok(client.post("/api/v1/customer/nfc/WEST-CAFE/share", json=share))
