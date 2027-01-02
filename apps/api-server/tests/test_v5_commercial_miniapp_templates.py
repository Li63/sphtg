"""v5 commercial shop, customer checkout, private templates and migration boundaries."""
from base64 import b64encode
import io
import json
import struct
from uuid import uuid4
import wave
import zipfile

import httpx
from PIL import Image
import pytest
from sqlalchemy import select
from sqlalchemy.orm import Session

from app import ai_http, ai_inference, ai_providers, core, identity, main
from app.billing_models import Spec, Task
from app.creative import Creation
from app.creative_catalog import CatalogSeed, CreativeTemplate
from app.group_buy_models import Product

CREATIVE = "/api/v1/merchant/creative"
TEMPLATES = "/api/v1/admin/templates"
PROVIDERS = "/api/v1/admin/ai-providers"
FIELDS = {
    "product_image": {"product_name": "单品手冲", "selling_points": "柑橘香", "scene_style": "午后窗边"},
    "promo_image": {"headline": "夏日限定", "product_name": "冰拿铁", "offer_text": "第二杯半价", "store_name": "河畔咖啡"},
    "shop_review": {"store_name": "河畔咖啡", "product_title": "冰拿铁", "price": "19.9", "selling_points": "当日烘焙"},
    "short_drama": {"product_title": "挂耳咖啡", "pain_point": "开会来不及", "selling_points": "即冲即饮", "price": "29.9"},
}


def data(response):
    assert response.status_code == 200, response.text
    result = response.json()
    assert result["code"] == 0, result
    return result["data"]


def _provider(**values):
    return {"provider_type": "openai_compat", "base_url": "https://provider.example.test/v1",
            "default_model": "catalog-test", "enabled": True, "fallback_to_local_demo": False, **values}


def test_provider_header_migration_preserves_replay_and_unrelated_receipts(client, login, idem):
    admin = login("admin")
    headers = idem(admin)
    names = ["X-SeSSion-Id", "Set-CooKie", "X-Cred", "X-Secret", "X-Token", "X-Key", "X-Auth",
             "X-Pass", "X-Sign", "X-Bearer"]
    private = {name: uuid4().hex for name in names}
    original = {**private, "X-Team": "north"}
    expected = {**dict.fromkeys(names, "****"), "X-Team": "north"}
    url = PROVIDERS + "/image_gen"
    body = _provider(extra_headers=original)
    saved = data(client.put(url, headers=headers, json=body))
    assert saved["extra_headers"] == expected
    assert data(client.get(PROVIDERS, headers=admin))[1] == saved
    unchanged = {"data": {"extra_headers": original, "capability": "other"}}
    with core.transaction() as db:
        receipt = db.scalar(select(core.Receipt).filter_by(key=headers["X-Idempotency-Key"]))
        assert receipt.payload["data"] == saved
        fingerprint = receipt.fingerprint
        receipt.payload = {**receipt.payload, "data": {**saved, "extra_headers": original}}
        db.add(core.Receipt(owner="another", key="other", fingerprint="unrelated", payload=unchanged, status=200))
    main.initialize()
    main.initialize()
    assert data(client.put(url, headers=headers, json=body)) == saved
    with Session(core.engine) as db:
        receipt = db.scalar(select(core.Receipt).filter_by(key=headers["X-Idempotency-Key"]))
        assert receipt.fingerprint == fingerprint and receipt.payload["data"] == saved
        assert db.get(core.Receipt, ("another", "other")).payload == unchanged
        assert ai_providers.get_runtime_provider(db, "image_gen")["extra_headers"] == original
    # A masked form submission must leave the actual upstream credentials unchanged.
    data(client.put(url, headers=admin, json=_provider(extra_headers=expected)))
    with Session(core.engine) as db:
        assert ai_providers.get_runtime_provider(db, "image_gen")["extra_headers"] == original


def _extensible_wav(extension_length):
    # PCM GUID and samples are present. A forged cbSize makes the extended header undecodable.
    pcm = bytes.fromhex("0100000000001000800000aa00389b71")
    fmt = struct.pack("<HHIIHHHHI", 0xfffe, 1, 24000, 48000, 2, 16, extension_length, 16, 4) + pcm
    frames = bytes(4800)
    raw = b"WAVEfmt " + struct.pack("<I", len(fmt)) + fmt + b"data" + struct.pack("<I", len(frames)) + frames
    return b"RIFF" + struct.pack("<I", len(raw)) + raw


def test_wav_bad_extension_fails_after_wave_open_and_refunds_once(client, login, idem, monkeypatch):
    assert ai_inference.wav_sample_rate(_extensible_wav(22)) == 24000
    broken = _extensible_wav(0)
    with wave.open(io.BytesIO(broken)) as header:
        assert header.getnframes() == 2400 and header.getframerate() == 24000
    with pytest.raises(ValueError):
        ai_inference.wav_sample_rate(broken)

    shop = login("coffee_direct")
    data(client.put(PROVIDERS + "/llm_tts", headers=login("admin"), json=_provider(api_key=uuid4().hex)))
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    calls = []

    def speech(request):
        calls.append(request.url.path)
        return httpx.Response(200, content=broken)

    monkeypatch.setattr(ai_http, "PublicTransport", lambda **kwargs: httpx.MockTransport(speech))
    path = "/api/v1/merchant/digital-human"
    avatar = data(client.get(path + "/avatars", headers=shop))[0]
    draft = data(client.post(path + "/projects", headers=shop, json={
        "avatar_id": avatar["id"], "script_text": "本周新品", "speed": 1, "volume": 100}))
    headers = idem(shop)
    replies = [client.post(f"{path}/projects/{draft['id']}/voice", headers=headers) for _ in range(2)]
    assert all(reply.status_code == 400 and reply.json()["code"] == 40001 for reply in replies)
    assert calls == ["/v1/audio/speech"] and replies[0].json()["data"] == replies[1].json()["data"]
    task = data(client.get("/api/v1/merchant/tasks/" + replies[0].json()["data"]["task_id"], headers=shop))
    assert task["status"] == "failed" and task["refund_status"] == "full" and not task["outputs"]
    assert task["charged_points"] == task["refunded_points"] != "0.00" and task["net_points"] == "0.00"
    assert [row["scene"] for row in task["ledgers"]] == ["charge", "refund"]
    assert task["ledgers"][0]["balance_before"] == task["ledgers"][1]["balance_after"]
    assert data(client.get(path + "/projects", headers=shop)) == [draft]


@pytest.mark.parametrize("streams,duration", [({"video"}, 1000), ({"audio"}, 0)])
def test_wav_requires_real_audio_stream_and_duration(monkeypatch, streams, duration):
    monkeypatch.setattr(ai_inference, "probe", lambda _: (streams, duration))
    with pytest.raises(ValueError):
        ai_inference.wav_sample_rate(_extensible_wav(22))


def test_catalog_upgrade_keeps_custom_prompts_and_backfills_only_legacy_seeds(client, login):
    admin, merchant = login("admin"), login("coffee_direct")
    assert len(identity.CATALOG) == 15 and core.IMAGE_GEN_APPS.isdisjoint(identity.CATALOG)
    with core.transaction() as db:
        assert db.get(CatalogSeed, 3)
        # Recreate the pre-v5 catalog in this isolated database, retaining custom edits.
        for row in db.scalars(select(CreativeTemplate).where(CreativeTemplate.id > 60)):
            db.delete(row)
        db.delete(db.get(CatalogSeed, 3))
        for code in ("shop_review", "short_drama"):
            legacy = db.scalars(select(CreativeTemplate).filter_by(app_code=code).order_by(CreativeTemplate.id)).all()
            legacy[0].system_prompt, legacy[0].variables_schema = "", []
            legacy[1].system_prompt = "商家自定义 {product_title}"
            legacy[1].variables_schema = [{"key": "product_title"}]
            legacy[1].enabled = False
        db.scalar(select(Spec).filter_by(app_code="product_image")).base_price_points = core.parse_points("8.25")
    main.initialize()
    after = data(client.get(TEMPLATES, headers=admin))
    main.initialize()
    assert data(client.get(TEMPLATES, headers=admin)) == after
    assert len(after) == 108
    with Session(core.engine) as db:
        assert db.get(CatalogSeed, 3)
        assert core.money(db.scalar(select(Spec).filter_by(app_code="product_image")).base_price_points) == "8.25"
    for code, variables in FIELDS.items():
        rows = [t for t in after if t["app_code"] == code]
        assert len([t for t in rows if t["id"] > 60]) >= 12
        if code in ("shop_review", "short_drama"):
            assert rows[0]["system_prompt"] and rows[0]["variables_schema"]
            assert rows[1]["system_prompt"] == "商家自定义 {product_title}" and not rows[1]["enabled"]
            assert rows[1]["variables_schema"] == [{"key": "product_title"}]
        for row in rows:
            if row["enabled"]:
                assert row["system_prompt"] and {v["key"] for v in row["variables_schema"]} == variables.keys()
        public = client.get(f"{CREATIVE}/{code}/templates", headers=merchant)
        assert [v["id"] for v in data(public)] == [v["id"] for v in rows if v["enabled"]]
        assert "system_prompt" not in public.text and "rendered_prompt" not in public.text
        assert all(t["system_prompt"] not in public.text for t in rows)


def test_image_grants_require_a_common_parent_permission_and_keep_catalog_stable(client, login):
    shop, agent, admin = map(login, ("window_oem", "agent_oem", "admin"))
    apps = data(client.get("/api/v1/admin/apps", headers=admin))["items"]
    assert {a["app_code"]: a["display_name"] for a in apps if a["app_code"] in core.IMAGE_GEN_APPS} == {
        "product_image": "产品图生成", "promo_image": "宣传图生成"}
    image_specs = data(client.get("/api/v1/agent/pricing/specs", headers=agent))["items"]
    assert {(s["app_code"], s["spec_key"], s["base_price_points"], s["max_ref_images"]) for s in image_specs
            if s["app_code"] in core.IMAGE_GEN_APPS} == {
                ("product_image", "single_image", "6.00", 12), ("promo_image", "single_image", "6.00", 12)}
    for code in ("product_image", "promo_image"):
        path = f"{CREATIVE}/{code}/templates"
        for grant in ("group_buy", "ecom_detail", "matrix"):
            with core.transaction() as db:
                shop_row = db.get(core.Merchant, 2)
                shop_row.grant([grant])
                db.get(core.Agent, shop_row.agent_id).allowed_app_codes = [grant]
            assert len(data(client.get(path, headers=shop))) >= 12
        with core.transaction() as db:
            db.get(core.Agent, 2).allowed_app_codes = ["group_buy"]
        assert client.get(path, headers=shop).json()["code"] == 10003
        grant_url = "/api/v1/admin/merchants/1"
        assert client.patch(grant_url, headers=admin, json={"authorized_app_codes": [code]}).status_code == 400
        saved = data(client.patch(grant_url, headers=admin, json={"authorized_app_codes": ["matrix", code]}))
        assert saved["authorized_app_codes"] == ["matrix"]
    with core.transaction() as db:
        db.get(core.Agent, 2).allowed_app_codes = ["crm"]
    assert not any(s["app_code"] in core.IMAGE_GEN_APPS for s in
                   data(client.get("/api/v1/agent/pricing/specs", headers=agent))["items"])


_SALES_API = "/api/v1/customer/group-buy"
_SALES_CART = _SALES_API + "/cart-checkout"
_SALES_IDENTIFY = _SALES_API + "/member/identify"
_SALES_RECHARGE = _SALES_API + "/recharge"


def _sales_cart(client, login):
    product = data(client.post("/api/v1/merchant/group-buy/products", headers=login("coffee_direct"), json={
        "title": "第二件商品", "price_fen": 1200, "stock": 1, "applicable_store_ids": [1]}))
    return {"merchant_id": 1, "store_id": 1, "customer_name": "小周", "customer_phone": "13800000001",
            "promoter_code": "sales-demo", "items": [{"product_id": 1, "quantity": 2},
                                                     {"product_id": product["id"], "quantity": 1}]}


def _sales_state():
    from sqlalchemy import func

    from app.commerce import CashEntry
    from app.group_buy_distribution import Commission, Relation
    from app.group_buy_members import BalanceLog, Member
    from app.group_buy_models import Order

    with Session(core.engine) as db:
        return (db.execute(select(Product.id, Product.stock).order_by(Product.id)).all(),
                db.execute(select(Member.id, Member.balance_fen).order_by(Member.id)).all(),
                [db.scalar(select(func.count()).select_from(model))
                 for model in (Order, CashEntry, Commission, Relation, BalanceLog, core.Receipt)])


def test_v5_cart_atomic_stock_cash_commission_and_replay(client, login, idem):
    from app.commerce import CashEntry
    from app.group_buy_distribution import Commission

    body, key = _sales_cart(client, login), idem({})
    before = _sales_state()
    assert client.post(_SALES_CART, json=body).json()["code"] == 40001
    first, second = body["items"]
    # The first order, commission and cash entries must disappear when the second item fails.
    response = client.post(_SALES_CART, headers=key, json={**body, "items": [first, {**second, "quantity": 2}]})
    assert response.status_code == 400 and "库存" in response.json()["message"]
    assert _sales_state() == before
    result = data(client.post(_SALES_CART, headers=key, json=body))
    assert result["merchant_id"] == 1 and result["payment_mode"] == "mock"
    assert (result["total_quantity"], result["total_amount_fen"]) == (3, 14800)
    orders = result["orders"]
    assert [row["product_id"] for row in orders] == [first["product_id"], second["product_id"]]
    assert len({row["voucher_code"] for row in orders}) == len({row["order_no"] for row in orders}) == 2
    for row in orders:
        assert len(bytes.fromhex(row["voucher_code"].removeprefix("V-"))) == 16
        assert data(client.get(_SALES_API + "/orders/" + row["order_no"]))["voucher_code"] == row["voucher_code"]
    with Session(core.engine) as db:
        assert db.get(Product, 1).stock == 97 and db.get(Product, second["product_id"]).stock == 0
        for row in orders:
            cash = db.scalar(select(CashEntry).filter_by(reference=row["order_no"], event="order_paid"))
            commission = db.scalar(select(Commission).filter_by(order_no=row["order_no"]))
            assert cash.amount_fen == row["amount_fen"] == commission.amount_fen * 10
            assert commission.promoter_code == body["promoter_code"]
    after = _sales_state()
    assert data(client.post(_SALES_CART, headers=key, json=body)) == result
    assert client.post(_SALES_CART, headers=key, json={**body, "items": [second]}).status_code == 409
    assert _sales_state() == after
    with core.transaction() as db:
        db.get(core.Merchant, 1).grant([])
    assert client.post(_SALES_CART, headers=key, json=body).json()["code"] == 20001


def test_v5_cart_validates_tenant_store_status_and_limits(client, login, idem):
    body = _sales_cart(client, login)
    before = _sales_state()
    first, second = body["items"]
    for change in ({"items": []}, {"items": [first, first]}, {"items": [first] * 21},
                   {"items": [first, {"product_id": 2, "quantity": 1}]},
                   {"store_id": 2}, {"store_id": 3},
                   *({"items": [{**first, "quantity": n}]} for n in (0, 101, True, 1.1))):
        response = client.post(_SALES_CART, headers=idem({}), json={**body, **change})
        assert response.json()["code"] in (40001, 40004), response.text
    with core.transaction() as db:
        db.get(Product, second["product_id"]).status = "off_sale"
    assert client.post(_SALES_CART, headers=idem({}), json=body).json()["code"] == 40001
    assert _sales_state() == before


def test_v5_cart_visitor_scope_and_retry_before_first_cookie(client, idem):
    body = {"merchant_id": 1, "store_id": 1, "items": [{"product_id": 1, "quantity": 1}],
            "customer_phone": "13800000111"}
    key = idem({})
    order = data(client.post(_SALES_CART, headers=key, json=body))
    after = _sales_state()
    for phone in (body["customer_phone"] + " ", "13800000222", ""):
        conflict = client.post(_SALES_CART, headers=key, json={**body, "customer_phone": phone})
        assert conflict.status_code == 409 and conflict.json()["code"] == 40009
    assert _sales_state() == after
    client.cookies.clear()
    assert data(client.post(_SALES_CART, headers=key, json=body)) == order
    client.cookies.clear()
    data(client.get(_SALES_API + "/store/1"))
    assert data(client.post(_SALES_CART, headers=key, json=body)) != order


def test_cart_concurrent_retries_and_competing_stock(client, idem):
    from concurrent.futures import ThreadPoolExecutor

    data(client.get("/api/v1/customer/shop/1"))  # one existing visitor for all requests
    body = {"merchant_id": 1, "store_id": 1, "items": [{"product_id": 1, "quantity": 100}]}
    with core.transaction() as db:
        db.get(Product, 1).stock = 100
    keys = [idem({}), idem({})]

    def submit(headers):
        return client.post(_SALES_CART, headers=headers, json=body)

    with ThreadPoolExecutor(max_workers=4) as pool:
        results = list(pool.map(submit, keys * 2))
    assert sorted(r.status_code for r in results) == [200, 200, 400, 400]
    for original, retry in zip(results[:2], results[2:]):
        assert original.status_code == retry.status_code
        if original.status_code == 200:
            assert data(original) == data(retry) and data(original)["total_quantity"] == 100
        else:
            assert original.json()["code"] == 40001 and "库存" in original.json()["message"]
    with Session(core.engine) as db:
        assert db.get(Product, 1).stock == 0


def test_v5_member_identify_registers_once_and_returns_public_offers(client, idem):
    from app.group_buy_members import Member, PointsLog

    body = {"merchant_id": 1, "phone": "13800000001"}
    key = idem({})
    profile = data(client.post(_SALES_IDENTIFY, headers=key, json=body))
    assert client.cookies.get("laike_visitor") and profile["member_code"]
    assert profile["phone_masked"] == "138****0001" and body["phone"] not in str(profile)
    assert (profile["nickname"], profile["balance_fen"], profile["points"]) == ("小周", 8000, 360)
    assert (profile["level_name"], profile["next_level_name"]) == ("银卡会员", "金卡会员")
    assert (profile["growth_value"], profile["next_level_growth"]) == (180, 500)
    assert profile["coupon_count"] == len(profile["coupons"]) > 0
    public = data(client.get("/api/v1/customer/shop/1"))
    for field in ("recharge_packages", "points_items"):
        assert profile[field] == public[field] and public[field]
    for phone in ("12345", "1234567a", "1" * 21, "１２３４５６", ""):
        assert client.post(_SALES_IDENTIFY, json={**body, "phone": phone}).json()["code"] == 40001
    new = {"merchant_id": 1, "phone": "13500001234", "nickname": "新客"}
    registered = data(client.post(_SALES_IDENTIFY, json=new))
    assert data(client.post(_SALES_IDENTIFY, json=new)) == registered
    assert (registered["points"], registered["balance_fen"], registered["nickname"]) == (100, 0, "新客")
    assert registered["level_name"] == "银卡会员" and registered["next_level_name"] == "金卡会员"
    with Session(core.engine) as db:
        assert not db.scalar(select(core.Receipt).filter_by(key=key["X-Idempotency-Key"]))
        row = db.get(Member, registered["member_id"])
        assert row.phone == new["phone"] and row.member_code == registered["member_code"]
        assert db.scalars(select(PointsLog.delta_points).filter_by(member_id=row.id)).all() == [100]
    with core.transaction() as db:
        db.get(core.Merchant, 1).grant([])
    assert client.post(_SALES_IDENTIFY, json=body).json()["code"] == 20001


def test_v5_production_identify_requires_new_registration_or_verified_session(client, monkeypatch, idem):
    body = {"merchant_id": 1, "phone": "13800000001"}
    key = idem({})
    code = data(client.post(_SALES_IDENTIFY, headers=key, json=body))["member_code"]
    monkeypatch.setenv("LAIKE_ENV", "production")
    for extra in ({}, {"member_code": "wrong"}):
        denied = client.post(_SALES_IDENTIFY, headers=key, json={**body, **extra})
        assert denied.status_code == 403 and code not in denied.text
    verified = data(client.post(_SALES_IDENTIFY, json={**body, "member_code": code}))
    assert data(client.post(_SALES_IDENTIFY, json=body)) == verified
    client.cookies.clear()
    assert client.post(_SALES_IDENTIFY, json=body).status_code == 403
    new = {**body, "phone": "13999999999"}
    registered = data(client.post(_SALES_IDENTIFY, headers=key, json=new))
    assert registered["member_code"] != code and data(client.post(_SALES_IDENTIFY, json=new)) == registered
    client.cookies.clear()
    assert client.post(_SALES_IDENTIFY, headers=key, json=new).status_code == 403


def _sales_recharge(client):
    body = {"merchant_id": 1, "phone": "13800000001"}
    member = data(client.post(_SALES_IDENTIFY, json=body))
    return {**body, "member_id": member["member_id"], "member_code": member["member_code"],
            "package_id": member["recharge_packages"][0]["id"]}


def test_v5_recharge_strong_credentials_scope_cash_and_replay(client, idem):
    from app.commerce import CashEntry
    from app.group_buy_members import BalanceLog, Member, RechargePackage

    body, key = _sales_recharge(client), idem({})
    with core.transaction() as db:
        package = db.get(RechargePackage, body["package_id"])
        pay, gift = package.pay_fen, package.gift_fen
        expected_balance = db.get(Member, body["member_id"]).balance_fen + pay + gift
        other_package_id = db.scalar(select(RechargePackage.id).where(RechargePackage.merchant_id != body["merchant_id"]))
    before = _sales_state()
    assert client.post(_SALES_RECHARGE, json=body).json()["code"] == 40001
    for change in ({"phone": "13800000002"}, {"member_code": "wrong"}, {"member_id": 2}, {"merchant_id": 2},
                   {"package_id": other_package_id}, {"member_code": ""}):
        denied = client.post(_SALES_RECHARGE, headers=idem({}), json={**body, **change})
        assert denied.json()["code"] in (10003, 40004, 40001)
    with core.transaction() as db:
        db.get(RechargePackage, body["package_id"]).enabled = False
    assert client.post(_SALES_RECHARGE, headers=key, json=body).json()["code"] == 40001
    assert body["package_id"] not in [pkg["id"] for pkg in data(client.get("/api/v1/customer/shop/1"))["recharge_packages"]]
    assert _sales_state() == before
    with core.transaction() as db:
        db.get(RechargePackage, body["package_id"]).enabled = True
    result = data(client.post(_SALES_RECHARGE, headers=key, json=body))
    assert result["balance_fen"] == result["log"]["balance_fen"] == expected_balance
    assert result["log"]["amount_fen"] == pay and result["log"]["gift_fen"] == gift
    client.cookies.clear()
    assert data(client.post(_SALES_RECHARGE, headers=key, json=body)) == result
    with core.transaction() as db:
        member = db.get(Member, body["member_id"])
        assert member.balance_fen == expected_balance
        assert len(db.scalars(select(BalanceLog).filter_by(event="recharge")).all()) == 1
        assert db.scalars(select(CashEntry.amount_fen).filter_by(event="recharge")).all() == [pay]
        member.member_code = "rotated"
    assert client.post(_SALES_RECHARGE, headers=key, json=body).status_code == 403


def test_v5_mock_payment_guards_new_requests_and_replays(client, login, idem, monkeypatch):
    cart, recharge = _sales_cart(client, login), _sales_recharge(client)
    operations = [(_SALES_CART, cart, idem({})), (_SALES_RECHARGE, recharge, idem({}))]
    for route, body, key in operations:
        data(client.post(route, headers=key, json=body))
    before = _sales_state()
    monkeypatch.setenv("LAIKE_ENV", "prod")
    for route, body, key in operations:
        for headers in (key, idem({}), {}):
            response = client.post(route, headers=headers, json=body)
            assert response.status_code == 403 and response.json()["code"] == 10003
    assert _sales_state() == before


def test_template_array_and_object_round_trip_and_thousand_item_limit(client, login):
    admin = login("admin")
    route = TEMPLATES + "/batch-import"
    item = {"app_code": "product_image", "title": "一杯手冲", "system_prompt": "主体 {product_name}",
            "variables_schema": [{"key": "product_name", "required": True}]}
    for empty in ([], {"items": []}, {"items": [], "count": 0}, {"items": [], "exported_at": core.stamp()}):
        response = client.post(route, headers=admin, json=empty)
        assert response.status_code == 400 and response.json()["code"] == 40001
        assert response.json()["message"] == "导入列表为空，请至少包含 1 条模板"
    backup = {"items": [], "count": 0, "exported_at": core.stamp()}
    assert data(client.post(route, headers=admin, json=backup)) == {"items": [], "count": 0, "imported_count": 0}
    first = data(client.post(route, headers=admin, json=[item]))["items"][0]
    assert first["title"] == item["title"] and first["aspect_ratio"] == "1:1"
    for suffix in ("/export", "/batch-export"):
        saved = data(client.get(TEMPLATES + suffix, params={"app_code": "product_image"}, headers=admin))
        assert saved["items"][-1]["system_prompt"] == item["system_prompt"]
        copy = data(client.post(route, headers=admin, json=saved))
        assert copy["count"] == copy["imported_count"] == saved["count"]
        assert [{k: v for k, v in row.items() if k != "id"} for row in copy["items"]] == saved["items"]
    before = data(client.get(TEMPLATES, headers=admin))
    for invalid in ([item, {**item, "app_code": "unknown"}], [item] * 1001,
                    {**backup, "count": 1001, "items": [item] * 1001}, {**backup, "items": [item]}):
        result = client.post(route, headers=admin, json=invalid)
        assert result.status_code == 400 and result.json()["code"] == 40001
    assert data(client.get(TEMPLATES, headers=admin)) == before
    result = data(client.post(route, headers=admin, json={"items": [item] * 1000}))
    assert result["count"] == result["imported_count"] == len({r["id"] for r in result["items"]}) == 1000


def _creation_body(client, headers, code, **overrides):
    template = data(client.get(f"{CREATIVE}/{code}/templates", headers=headers))[-1]
    return {"mode": "template", "template_id": template["id"], "title": "新品试用",
            "variables": FIELDS[code], **overrides}


@pytest.mark.parametrize("code,ratio,dimensions", [
    ("product_image", "1:1", (1080, 1080)), ("product_image", "9:16", (1080, 1620)),
    ("promo_image", "16:9", (1620, 1080)),
])
def test_single_image_png_dimensions_charge_and_replay(client, login, idem, code, ratio, dimensions):
    headers = login("coffee_direct")
    url = f"{CREATIVE}/{code}/creations"
    body = _creation_body(client, headers, code, aspect_ratio=ratio, spec_key="single_image", duration_sec=30)
    for change in ({"aspect_ratio": "4:3"}, {"variables": {}}, {"spec_key": "set_6_pages"}):
        assert client.post(url, headers=idem(headers), json={**body, **change}).json()["code"] == 40001
    assert data(client.get(url, headers=headers)) == []
    key = idem(headers)
    created = data(client.post(url, headers=key, json=body))
    assert created == data(client.post(url, headers=key, json=body))
    assert data(client.get(url, headers=headers)) == [created]
    assert created["status"] == "completed" and created["charged_points"] == "6.00"
    assert len(created["outputs"]) == 1 and created["aspect_ratio"] == ratio
    with Image.open(io.BytesIO(client.get(created["result_url"]).content)) as image:
        assert image.format == "PNG" and image.size == dimensions
        assert any(high - low > 30 for low, high in image.convert("RGB").getextrema())
    with Session(core.engine) as db:
        task = db.get(Task, created["task_id"])
        assert task.quantity == 1 and db.get(Spec, task.spec_id).spec_key == "single_image"
        assert db.get(Creation, created["id"]).request_json["duration_sec"] is None
    with core.transaction() as db:
        db.get(core.Merchant, 1).grant(["crm"])
    assert client.post(url, headers=key, json=body).status_code == 403


def test_free_product_image_uses_owned_reference_without_watermark(client, login, idem):
    photo = io.BytesIO()
    Image.new("RGB", (200, 200), (36, 133, 106)).save(photo, "PNG")

    def upload(owner):
        return data(client.post("/api/v1/merchant/assets/upload", headers=owner,
                                files={"file": ("product.png", photo.getvalue(), "image/png")}))["id"]

    shop = login("coffee_direct")
    own, other = upload(shop), upload(login("window_oem"))
    url = f"{CREATIVE}/product_image/creations"
    body = {"mode": "free", "title": "茶礼", "prompt": "突出包装细节", "ref_asset_ids": [own]}
    for change in ({"ref_asset_ids": [other]}, {"ref_asset_ids": [own, own]}, {"prompt": ""}):
        assert client.post(url, headers=idem(shop), json={**body, **change}).status_code in (400, 404)
    result = data(client.post(url, headers=idem(shop), json=body))
    assert result["aspect_ratio"] == "1:1" and result["charged_points"] == "6.00"
    with Image.open(io.BytesIO(client.get(result["result_url"]).content)) as image:
        assert image.size == (1080, 1080) and image.getextrema() == ((36, 36), (133, 133), (106, 106))
    refs = data(client.get(f"/api/v1/merchant/assets/{own}/references", headers=shop))["items"]
    assert any(row["kind"] == "creative_creation" and row["ref_id"] == str(result["id"]) for row in refs)


def test_product_binding_validates_before_billing_and_preserves_history(client, login, idem):
    shop = login("coffee_direct")
    url = f"{CREATIVE}/short_drama/creations"
    body = _creation_body(client, shop, "short_drama", product_id=1, duration_sec=1)
    for invalid in (2, 999999, True, "1"):
        assert client.post(url, headers=idem(shop), json={**body, "product_id": invalid}).json()["code"] == 40001
    assert not data(client.get(url, headers=shop))
    created = data(client.post(url, headers=idem(shop), json=body))
    assert created["product_id"] == 1 and created["charged_points"] == "6.00"
    assert client.get(created["result_url"]).content[4:8] == b"ftyp"
    with core.transaction() as db:
        assert db.get(Creation, created["id"]).request_json["product_id"] == 1
        db.get(Product, 1).status = "off_sale"
    assert client.post(url, headers=idem(shop), json=body).json()["code"] == 40001
    assert data(client.get(url, headers=shop)) == [created]
    with Session(core.engine) as db:
        assert db.scalars(select(Task.task_id).filter_by(app_code="short_drama")).all() == [created["task_id"]]


@pytest.mark.parametrize("code", list(FIELDS))
def test_online_private_render_uses_configured_provider_without_prompt_leak(client, login, idem, monkeypatch, code):
    shop, admin, secret = login("coffee_direct"), login("admin"), uuid4().hex
    is_image = code in core.IMAGE_GEN_APPS
    capability = "image_gen" if is_image else "video_gen"
    data(client.put(f"{PROVIDERS}/{capability}", headers=admin, json=_provider(api_key=secret)))
    body = _creation_body(client, shop, code, aspect_ratio="16:9", duration_sec=5)
    template_path = f"{TEMPLATES}/{body['template_id']}/preview-prompt"
    preview = data(client.post(template_path, headers=admin, json={"variables": body["variables"]}))["rendered_prompt"]
    assert all(str(value) in preview for value in FIELDS[code].values())
    source = data(client.get("/api/v1/merchant/assets?media_type=video", headers=shop))["items"][0]
    mp4 = client.get(source["url"]).content
    picture = io.BytesIO()
    Image.new("RGB", (180, 120), "teal").save(picture, "PNG")
    calls = []

    def handle(request):
        if request.url.host == "assets.example.test":
            assert "authorization" not in request.headers
            return httpx.Response(200, content=mp4)
        assert request.headers["authorization"] == "Bearer " + secret
        payload = json.loads(request.content)
        calls.append((request.url.path, payload))
        if is_image:
            return httpx.Response(200, json={"data": [{"b64_json": b64encode(picture.getvalue()).decode()}]})
        return httpx.Response(200, json={"data": [{"url": "https://assets.example.test/clip.mp4"}]})

    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    monkeypatch.setattr(ai_http, "PublicTransport", lambda **kwargs: httpx.MockTransport(handle))
    url = f"{CREATIVE}/{code}/creations"
    response = client.post(url, headers=idem(shop), json=body)
    result = data(response)
    assert len(calls) == 1
    endpoint, payload = calls[0]
    from app.creative_speech import commercial_video_prompt
    # v10 adds commercial filming and speech directions at the inference boundary;
    # the admin preview remains the original, single-pass template interpolation.
    assert payload["model"] == "catalog-test" and payload["prompt"] == (preview if is_image else commercial_video_prompt(preview))
    assert result["status"] == "completed" and result["product_id"] is None
    generated = client.get(result["result_url"]).content
    if is_image:
        assert endpoint == "/v1/images/generations" and payload["size"] == "1536x1024"
        with Image.open(io.BytesIO(generated)) as image:
            assert image.getpixel((0, 0))[:3] == (0, 128, 128)
    else:
        assert endpoint == "/v1/videos" and payload["size"] == "1280x720" and payload["seconds"] == "5"
        assert generated == mp4
    for reply in (response, client.get(url, headers=shop),
                  client.get("/api/v1/merchant/tasks/" + result["task_id"], headers=shop)):
        assert all(value not in reply.text for value in ("system_prompt", "rendered_prompt", preview, secret))


@pytest.mark.parametrize("code", ["promo_image", "shop_review"])
def test_online_failure_only_falls_back_in_demo_and_production_refunds(client, login, idem, monkeypatch, tmp_path, code):
    from app.matrix_media import probe

    shop = login("coffee_direct")
    is_image = code == "promo_image"
    capability = "image_gen" if is_image else "video_gen"
    data(client.put(f"{PROVIDERS}/{capability}", headers=login("admin"), json=_provider(
        api_key=uuid4().hex, fallback_to_local_demo=True)))
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    calls = []

    def error(request):
        calls.append(request.url.path)
        return httpx.Response(503, text="internal-upstream-error")

    monkeypatch.setattr(ai_http, "PublicTransport", lambda **kwargs: httpx.MockTransport(error))
    url = f"{CREATIVE}/{code}/creations"
    body = _creation_body(client, shop, code, duration_sec=1)
    result = data(client.post(url, headers=idem(shop), json=body))
    assert result["status"] == "completed" and len(calls) == 1
    artifact = client.get(result["result_url"]).content
    if is_image:
        with Image.open(io.BytesIO(artifact)) as image:
            assert image.size == (1620, 1080) and image.format == "PNG"
    else:
        clip = tmp_path / "review.mp4"
        clip.write_bytes(artifact)
        streams, duration = probe(clip)
        assert "video" in streams and duration > 0
    monkeypatch.setenv("LAIKE_ENV", "prod")
    failure = client.post(url, headers=idem(shop), json=body)
    assert failure.status_code == 400 and "internal-upstream-error" not in failure.text and len(calls) == 2
    task = data(client.get("/api/v1/merchant/tasks/" + failure.json()["data"]["task_id"], headers=shop))
    assert task["status"] == "failed" and task["net_points"] == "0.00" and task["refund_status"] == "full"


def test_v5_openapi_required_checkout_headers(client):
    paths = client.app.openapi()["paths"]
    for route in (_SALES_CART, _SALES_RECHARGE):
        operation = paths[route]["post"]
        assert not operation.get("security")
        assert next(p for p in operation["parameters"] if p["name"] == "X-Idempotency-Key")["required"]


_SHOP_SETTINGS = "/api/v1/admin/system-settings"
_SHOP_DESIGN = "/api/v1/merchant/shop-design"
_SHOP_PUBLIC = "/api/v1/customer/shop/1"


def test_v5_platform_settings_private_partial_and_persistent(client, login, idem):
    from app import platform_settings

    admin, owner = login("admin"), login("coffee_direct")
    for headers, status in (({}, 401), (owner, 403), (login("agent_oem"), 403)):
        for method in ("GET", "PUT"):
            assert client.request(method, _SHOP_SETTINGS, headers=headers, json={}).status_code == status

    initial = data(client.get(_SHOP_SETTINGS, headers=admin))
    assert initial["site"]["low_credit_alert_points"] == "50.00" and initial["storage"]["mode"] == "local"
    assert initial["public_miniapp"]["enabled"] and not initial["tencent_ad"]["enabled"]
    assert initial["storage"]["cors_tip"] and initial["updated_at"]
    secrets = {key: uuid4().hex for key in ("oss_access_key_secret", "app_secret", "client_secret")}
    sections = dict(zip(("storage", "public_miniapp", "tencent_ad"), secrets))
    change = {
        "site": {"site_name": "城市团购", "api_base_url": "https://api.example.test/v5///",
                 "logo_url": "/media/site.png", "allow_self_register": True, "low_credit_alert_points": "4.5"},
        "storage": {"mode": "oss", "oss_endpoint": "https://oss.example.test", "oss_bucket": "store",
                    "oss_access_key_id": "demo-id", "oss_public_domain": ""},
        "public_miniapp": {"app_id": "wx_public", "entry_path_template": "pages/menu/menu?shop={merchant_id}",
                           "qr_code_url": "https://img.example.test/q.png"},
        "tencent_ad": {"enabled": True, "client_id": "demo", "callback_url": "https://ads.example.test/callback"},
    }
    for section, name in sections.items():
        change[section][name] = secrets[name]
    reply = client.put(_SHOP_SETTINGS, headers=idem(admin), json=change)
    saved = data(reply)
    assert saved["site"]["api_base_url"] == "https://api.example.test/v5"
    assert saved["site"]["low_credit_alert_points"] == "4.50"
    for section, name in sections.items():
        assert name not in saved[section] and saved[section][name + "_masked"] == "****" + secrets[name][-4:]
        assert secrets[name] not in reply.text
    for blank in ("", "   ", None, "copy****1234"):
        patch = {section: {name: blank} for section, name in sections.items()}
        updated = data(client.put(_SHOP_SETTINGS, headers=admin, json={**patch, "site": {"icp_number": "沪 123"}}))
        assert all(updated[key] == saved[key] for key in sections)
    main.initialize()
    assert data(client.get(_SHOP_SETTINGS, headers=admin)) == updated
    with Session(core.engine) as db:
        row = db.get(platform_settings.PlatformSetting, 1)
        assert all(getattr(row, section)[name] == secrets[name] for section, name in sections.items())
        assert all(secret not in str(r.payload) for r in db.scalars(select(core.Receipt)) for secret in secrets.values())

    defaults = data(client.get(_SHOP_DESIGN + "/platform-defaults", headers=owner))
    assert set(defaults) == {"api_base_url", "site_name", "storage_mode", "public_miniapp"}
    assert defaults["storage_mode"] == "oss" and defaults["site_name"] == "城市团购"
    assert defaults["public_miniapp"]["entry_path"] == "pages/menu/menu?shop=1"
    assert defaults["public_miniapp"]["h5_preview_path"] == "/#/c/group-buy/1"
    assert all(word not in str(defaults).lower() for word in ("secret", "key", "demo-id", *secrets.values()))
    with core.transaction() as db:
        db.get(core.Merchant, 1).grant(["matrix"])
    for path in ("/platform-defaults", "/config-js"):
        assert client.get(_SHOP_DESIGN + path, headers=owner).json()["code"] == 20001


def test_v5_invalid_settings_and_shop_urls_are_atomic(client, login):
    admin, shop = login("admin"), login("coffee_direct")
    before = data(client.get(_SHOP_SETTINGS, headers=admin))
    for group, key, bad in (
        ("site", "api_base_url", ["", "ftp://bad", "https://", "https://a:80000", "https://a b",
                                 " https://a", "https://a?x=1", "https://a#", "https://x:y@site.test"]),
        ("storage", "mode", ["s3"]), ("storage", "oss_endpoint", ["//bad"]),
        ("storage", "oss_public_domain", ["ftp://bad.test"]),
        ("site", "logo_url", ["file:///c:/users", "/media/../private"]),
        ("public_miniapp", "entry_path_template", ["pages/evil\npath", "pages/test\x00"]),
        ("public_miniapp", "qr_code_url", ["data:text/html,abc"]),
        ("tencent_ad", "callback_url", ["javascript:alert(1)"]),
    ):
        for value in bad:
            reply = client.put(_SHOP_SETTINGS, headers=admin, json={group: {key: value}})
            assert reply.status_code == 400 and reply.json()["code"] == 40001, (value, reply.text)
    assert data(client.get(_SHOP_SETTINGS, headers=admin)) == before
    for key in ("api_base_url", "qr_code_url", "default_avatar_url", "logo_url", "access_mode"):
        assert client.put(_SHOP_DESIGN + "/draft", headers=shop, json={"miniapp": {key: "invalid"}}).status_code == 400


def _shop_download(client, headers, app_id, url, private):
    js = client.get(_SHOP_DESIGN + "/config-js", headers=headers)
    assert js.status_code == 200 and js.headers["content-type"].startswith("text/javascript")
    assert js.headers["content-disposition"] == 'attachment; filename="config.js"'
    assert "MERCHANT_ID: 1" in js.text and app_id in js.text and url in js.text
    result = client.get(_SHOP_DESIGN + "/miniapp-package.zip", headers=headers)
    assert result.status_code == 200
    with zipfile.ZipFile(io.BytesIO(result.content)) as bundle:
        assert bundle.read("config.js") == js.content
        assert json.loads(bundle.read("project.config.json"))["appid"] == app_id
        for name in bundle.namelist():
            content = bundle.read(name)
            assert all(value.encode() not in content for value in private), name
    assert all(word not in js.text.lower() for word in ("app_secret", "wechat_pay", "private_key", "api_v3_key"))


def test_v5_miniapp_secrets_inheritance_public_views_and_downloads(client, login, idem):
    from app.shop_design import ShopDesign

    admin, shop = login("admin"), login("coffee_direct")
    private = [uuid4().hex for _ in range(4)]
    platform, app_secret, v3, private_key = private
    before = data(client.get(_SHOP_DESIGN + "/config", headers=shop))
    assert before["miniapp"]["access_mode"] == "platform_public" and not before["miniapp"]["wechat_pay"]["enabled"]
    data(client.put(_SHOP_SETTINGS, headers=admin, json={
        "site": {"api_base_url": "https://common.example.test/"},
        "public_miniapp": {"app_id": "wx_public", "app_secret": platform}}))
    _shop_download(client, shop, "wx_public", "https://common.example.test", private)
    pay = {"enabled": True, "mchid": "12345", "cert_serial_no": "4466", "api_v3_key": v3, "private_key": private_key}
    settings = {"access_mode": "merchant_own", "app_id": "wx_own", "app_secret": app_secret, "wechat_pay": pay,
                "nav_title": "小铺", "api_base_url": "https://own.example.test/", "tab_selected_color": "#185387"}
    draft = client.put(_SHOP_DESIGN + "/draft", headers=idem(shop), json={"miniapp": settings})
    assert data(client.get(_SHOP_PUBLIC))["miniapp"]["app_id"] == "wx_public"
    retained = {"app_secret": "****1234", "wechat_pay": {"api_v3_key": "", "private_key": "prefix****suffix"}}
    for reply in (draft, client.put(_SHOP_DESIGN + "/draft", headers=shop, json={"miniapp": retained}),
                  client.post(_SHOP_DESIGN + "/publish", headers=idem(shop)),
                  client.post(_SHOP_DESIGN + "/rollback", headers=shop),
                  client.get(_SHOP_DESIGN + "/config", headers=shop)):
        assert all(value not in reply.text for value in private)
        view = data(reply)["miniapp"]
        assert "app_secret" not in view and view["app_secret_masked"] == "****" + app_secret[-4:]
        assert view["wechat_pay"] == {"enabled": True, "mchid": "12345", "cert_serial_no": "4466",
                                      "api_v3_key_masked": "****" + v3[-4:], "private_key_masked": "****"}
    with Session(core.engine) as db:
        row = db.get(ShopDesign, 1)
        assert row.miniapp["app_secret"] == app_secret and row.miniapp["wechat_pay"] == pay
        assert all(secret not in str(r.payload) for r in db.scalars(select(core.Receipt)) for secret in private)

    public = client.get(_SHOP_PUBLIC)
    assert all(value not in public.text for value in (*private, "app_secret", "wechat_pay"))
    resource = data(public)
    assert set(resource["miniapp"]) == {"access_mode", "app_id", "nav_title", "api_base_url", "logo_url",
                                        "qr_code_url", "default_avatar_url", "tab_bar", "tab_selected_color",
                                        "public_entry_path"}
    assert resource["miniapp"]["app_id"] == "wx_own" and resource["payment_mode"] == "mock"
    assert set(resource["categories"][0]) == {"id", "name", "sort_order"}
    assert set(resource["recharge_packages"][0]) == {"id", "pay_fen", "gift_fen", "rules_desc"}
    assert set(resource["points_items"][0]) == {"id", "campaign_id", "title", "points", "stock"}
    assert set(resource["member_levels"][0]) == {"id", "name", "required_growth", "discount_rate", "perks_desc"}
    _shop_download(client, shop, "wx_own", "https://own.example.test", private)
    data(client.post(_SHOP_DESIGN + "/publish", headers=shop, json={
        "miniapp": {"access_mode": "platform_public", "api_base_url": ""}}))
    _shop_download(client, shop, "wx_public", "https://common.example.test", private)
    assert data(client.get(_SHOP_PUBLIC))["miniapp"]["app_id"] == "wx_public"


def test_v5_shop_local_images_are_owned_signed_and_retained_until_unpublished(client, login):
    from app.shop_design import ShopDesign

    shop = login("coffee_direct")
    assets = "/api/v1/merchant/assets"

    def upload(headers):
        return data(client.post(assets + "/upload", headers=headers,
                                files={"file": ("logo.png", b"merchant-image", "image/png")}))

    foreign, own = upload(login("window_oem")), upload(shop)
    fields = ("qr_code_url", "default_avatar_url", "logo_url")
    for key in fields:
        assert client.put(_SHOP_DESIGN + "/draft", headers=shop,
                          json={"miniapp": {key: foreign["url"]}}).status_code == 404
    data(client.post(_SHOP_DESIGN + "/publish", headers=shop, json={
        "miniapp": {"access_mode": "merchant_own", **dict.fromkeys(fields, own["url"])}}))
    with Session(core.engine) as db:
        saved = db.get(ShopDesign, 1).miniapp
        assert all(saved[key] == own["url"].split("?")[0] for key in fields)
    public = data(client.get(_SHOP_PUBLIC))["miniapp"]
    assert all(client.get(public[key]).content == b"merchant-image" for key in fields)
    item = f"{assets}/{own['id']}"
    assert any(ref["kind"] == "shop_design" for ref in data(client.get(item + "/references", headers=shop))["items"])
    data(client.put(_SHOP_DESIGN + "/draft", headers=shop, json={"miniapp": dict.fromkeys(fields, "")}))
    assert client.delete(item, headers=shop).status_code == 400
    data(client.post(_SHOP_DESIGN + "/publish", headers=shop))
    data(client.delete(item, headers=shop))


def test_v5_native_tabs_migrate_old_rows_but_reject_new_invalid_writes(client, login):
    from app.shop_design import ShopDesign

    shop = login("coffee_direct")
    expected = [{"pagePath": f"pages/{page}/{page}", "text": label}
                for page, label in (("index", "首页"), ("menu", "选购"), ("orders", "订单"), ("mine", "我的"))]
    assert data(client.get(_SHOP_DESIGN + "/config", headers=shop))["miniapp"]["tab_bar"] == expected
    for preset in data(client.get(_SHOP_DESIGN + "/presets", headers=shop))["items"]:
        assert [tab["target"] for tab in preset["tab_bar"]] == ["index", "menu", "orders", "mine"]

    legacy = [{"pagePath": f"pages/{page}/{page}", "text": "旧页"} for page in ("index", "booking", "member")]
    with core.transaction() as db:
        row = db.get(ShopDesign, 1)
        row.miniapp = {"tab_bar": legacy, "api_base_url": "http://127.0.0.1:8000", "app_id": "wx_old"}
        row.published_meta = {**row.published_meta, "miniapp": row.miniapp}
        row.draft_schema = {**row.draft_schema, "tab_bar": [{"target": "booking", "label": "预约"}]}
    assert data(client.get(_SHOP_PUBLIC))["miniapp"]["tab_bar"] == expected
    migrated = data(client.get(_SHOP_DESIGN + "/config", headers=shop))
    assert migrated["miniapp"]["tab_bar"] == expected and migrated["miniapp"]["access_mode"] == "merchant_own"
    assert data(client.post(_SHOP_DESIGN + "/publish", headers=shop))["miniapp"]["tab_bar"] == expected
    for bad in (legacy, [expected[0], {"pagePath": "pages/product/product", "text": "详情"}],
                expected + [expected[0]], [expected[1], expected[1]], expected[:1]):
        for method, suffix in (("PUT", "/draft"), ("POST", "/publish")):
            response = client.request(method, _SHOP_DESIGN + suffix, headers=shop, json={"miniapp": {"tab_bar": bad}})
            assert response.status_code == 400 and response.json()["code"] == 40001
    assert data(client.get(_SHOP_DESIGN + "/config", headers=shop))["miniapp"]["tab_bar"] == expected


def test_v5_config_js_requires_export_and_has_correct_openapi(client, login):
    owner = login("coffee_direct")
    staff = "/api/v1/merchant/settings/staff"
    statuses = set()
    for employee in data(client.get(staff, headers=owner)):
        token = data(client.post(f"{staff}/{employee['id']}/token", headers=owner))["access_token"]
        headers = {"Authorization": "Bearer " + token}
        expected = 200 if "export" in employee["permissions"] else 403
        for suffix in ("/config-js", "/miniapp-package.zip"):
            reply = client.get(_SHOP_DESIGN + suffix, headers=headers)
            assert reply.status_code == expected
            statuses.add(reply.status_code)
    assert statuses == {200, 403}
    operation = client.app.openapi()["paths"][_SHOP_DESIGN + "/config-js"]["get"]
    assert operation["security"] and set(operation["responses"]["200"]["content"]) == {"text/javascript"}


def test_v5_member_logout_invalidates_session_cookie_in_prod(client, monkeypatch):
    monkeypatch.setenv("LAIKE_ENV", "prod")
    identified = data(client.post("/api/v1/customer/group-buy/member/identify",
                                  json={"merchant_id": 1, "phone": "13800009988", "nickname": "退登测试"}))
    assert identified["member_code"]
    # 同浏览器会话无需重复输会员码
    rebound = data(client.post("/api/v1/customer/group-buy/member/identify",
                               json={"merchant_id": 1, "phone": "13800009988"}))
    assert rebound["member_id"] == identified["member_id"]
    # 退出后销毁服务端绑定并轮换 Cookie，下一位用户仅凭手机号无法恢复
    assert data(client.post("/api/v1/customer/group-buy/member/logout", json={"merchant_id": 1})) == {"logged_out": True}
    blocked = client.post("/api/v1/customer/group-buy/member/identify",
                          json={"merchant_id": 1, "phone": "13800009988"})
    assert blocked.status_code == 403
    # 凭会员码仍可在新会话登录
    verified = data(client.post("/api/v1/customer/group-buy/member/identify",
                                json={"merchant_id": 1, "phone": "13800009988",
                                      "member_code": identified["member_code"]}))
    assert verified["member_id"] == identified["member_id"]


def test_v5_product_with_creation_cannot_be_deleted(client, login, idem):
    shop = login("coffee_direct")
    created = data(client.post("/api/v1/merchant/group-buy/products", headers=shop, json={
        "title": "防串绑测试套餐", "price_fen": 3900, "original_price_fen": 5900, "stock": 10, "status": "on_sale",
    }))
    data(client.post("/api/v1/merchant/creative/product_image/creations", headers=idem(shop), json={
        "mode": "free", "title": "关联商品主图", "prompt": "精品拿铁特写", "product_id": created["id"],
    }))
    denied = client.delete(f"/api/v1/merchant/group-buy/products/{created['id']}", headers=shop)
    assert denied.status_code == 400 and denied.json()["code"] == 40001


def test_v5_platform_oss_settings_feed_assets_oss_config(client, login, monkeypatch):
    from app import assets

    monkeypatch.delenv("LAIKE_OFFLINE", raising=False)
    admin = login("admin")
    data(client.put(_SHOP_SETTINGS, headers=admin, json={
        "storage": {
            "mode": "oss",
            "oss_endpoint": "https://oss-cn-hangzhou.aliyuncs.com",
            "oss_bucket": "laike-prod-bucket",
            "oss_access_key_id": "LTAI5tDemoKey",
            "oss_access_key_secret": "oss-secret-value-9988",
            "oss_public_domain": "https://cdn.laike.example.com",
        }
    }))
    with Session(core.engine) as db:
        cfg = assets.oss_config(db)
        assert cfg["oss_enabled"] is True
        assert cfg["oss_bucket"] == "laike-prod-bucket"
        assert cfg["oss_region"] == "cn-hangzhou"
        assert cfg["oss_access_key_secret"] == "oss-secret-value-9988"
    data(client.put(_SHOP_SETTINGS, headers=admin, json={"storage": {"mode": "local"}}))
    with Session(core.engine) as db:
        assert assets.oss_config(db)["oss_enabled"] is False


def test_v5_config_js_includes_dynamic_tab_pages(client, login):
    shop = login("coffee_direct")
    two_tabs = [{"pagePath": "pages/index/index", "text": "首页"},
                {"pagePath": "pages/menu/menu", "text": "点单"}]
    data(client.put(_SHOP_DESIGN + "/draft", headers=shop, json={"miniapp": {"tab_bar": two_tabs}}))
    js = client.get(_SHOP_DESIGN + "/config-js", headers=shop).text
    assert '"TAB_PAGES"' in js or "TAB_PAGES:" in js
    assert "pages/index/index" in js and "pages/menu/menu" in js
    assert "pages/orders/orders" not in js and "pages/mine/mine" not in js
