"""v3 end-to-end contract and upgrade regressions."""
import csv
import hashlib
import io
import json
import zipfile
from datetime import timedelta

import httpx
import pytest
from sqlalchemy import inspect, select, update
from sqlalchemy.orm import Session

from app import core, main, matrix_provider
from app.group_buy_models import BookingSlot, Product, Store

GB = "/api/v1/merchant/group-buy"
GUEST = "/api/v1/customer/group-buy"
STAFF = "/api/v1/merchant/settings/staff"


def response_data(response):
    assert response.status_code == 200, response.text
    assert response.json()["code"] == 0
    return response.json()["data"]


def gb_order(client, idem):
    body = {"merchant_id": 1, "product_id": 1, "customer_id": "old-guest", "customer_phone": "13800001234"}
    return response_data(client.post(GUEST + "/orders", headers=idem({}), json=body))


def test_order_id_and_phone_both_survive_checkout(client, idem):
    order = gb_order(client, idem)
    path = GUEST + "/orders/" + order["order_no"]
    assert not any("key" in key for key in order)
    for identity in ("old-guest", "13800001234", None):
        params = {"customer_id": identity} if identity else {}
        assert response_data(client.get(path, params=params))["order_no"] == order["order_no"]
    assert client.get(path, params={"customer_id": "different"}).status_code == 404
    assert client.post(path + "/refund-apply", json={"merchant_id": 2, "customer_id": "old-guest"}).status_code == 404
    client.cookies.clear()
    assert response_data(client.get(path, params={"customer_id": "old-guest"}))["can_verify"]
    refund = {"customer_id": "old-guest", "reason": "改期"}
    key = idem({})
    for _ in range(2):
        assert response_data(client.post(path + "/refund-apply", json=refund, headers=key))["refund_status"] == "refunding"


def test_refund_filter_paginates_all_matching_orders(client, login, idem):
    merchant = login("coffee_direct")
    numbers = []
    for _ in range(21):
        number = gb_order(client, idem)["order_no"]
        numbers.append(number)
        response_data(client.post(GUEST + f"/orders/{number}/refund-apply"))
    gb_order(client, idem)
    pages = [response_data(client.get(GB + "/orders", headers=merchant, params={
        "page": page, "page_size": 20, "refund_status": "refunding"})) for page in (1, 2)]
    assert [p["total"] for p in pages] == [21, 21]
    assert [len(p["items"]) for p in pages] == [20, 1]
    assert [r["order_no"] for p in pages for r in p["items"]] == numbers[::-1]


def test_seed_appointments_follow_beijing_date(client):
    form = response_data(client.get(GUEST + "/store/1"))["booking_forms"][0]
    today = core.now().astimezone(core.BJ).date()
    assert form["available_dates"] == [(today + timedelta(days=i)).isoformat() for i in range(1, 15)]


def test_member_code_owner_and_verifier_only(client, login, idem):
    owner = login("coffee_direct")
    member = response_data(client.get(GB + "/members", headers=owner))["items"][0]
    issue = GB + f"/members/{member['id']}/issue-code"
    code = response_data(client.post(issue, headers=owner))["member_code"]
    assert len(code) >= 24 and member["member_code"] == "****" + code[-4:]
    assert client.post(issue, headers=login("window_oem")).status_code == 404
    token = response_data(client.post("/api/v1/auth/impersonate", headers=login("admin"), json={
        "target_type": "merchant", "target_id": 1, "reason": "代查发码权限"}))["access_token"]
    assert client.post(issue, headers={"Authorization": "Bearer " + token}).status_code == 403
    for row in response_data(client.get(STAFF, headers=owner)):
        staff_token = response_data(client.post(f"{STAFF}/{row['id']}/token", headers=owner))["access_token"]
        staff = {"Authorization": "Bearer " + staff_token}
        if "verify" in row["permissions"]:
            assert response_data(client.post(issue, headers=staff))["member_code"] == code
            response_data(client.put(f"{STAFF}/{row['id']}", headers=owner, json={"store_scope": "其他门店"}))
        assert client.post(issue, headers=staff).status_code == 403
    item = response_data(client.get(GUEST + "/store/1"))["points_items"][0]
    redeemed = response_data(client.post(GUEST + "/points/redeem", headers=idem({}), json={
        "merchant_id": 1, "member_id": member["id"], "member_code": code,
        "phone": member["phone"], "campaign_id": item["id"]}))
    assert redeemed["remaining_points"] == member["points"] - item["points"]


def test_product_detail_binding_is_scoped_and_survives_edit(client, login):
    owner = login("coffee_direct")
    path = GB + "/products/1"
    imgs = {"cover_image_url": "https://example.org/cover.jpg",
            "detail_images": ["https://example.org/1.jpg", "https://example.org/2.jpg"]}
    bind = path + "/bind-detail-images"
    assert client.post(bind, headers=login("window_oem"), json=imgs).status_code == 404
    assert response_data(client.post(bind, headers=owner, json=imgs))["detail_images"] == imgs["detail_images"]
    response_data(client.put(path, headers=owner, json={"title": "本周新品"}))
    edited = response_data(client.post(bind, headers=owner, json={"detail_images": imgs["detail_images"][1:]}))
    assert edited["title"] == "本周新品" and edited["cover_image_url"] == imgs["cover_image_url"]
    assert response_data(client.get(GUEST + "/store/1"))["products"][0]["detail_images"] == imgs["detail_images"][1:]


def test_bound_media_is_tenant_checked_and_signed_at_read_time(client, login):
    owner = login("coffee_direct")
    bind = GB + "/products/1/bind-detail-images"

    def upload(headers):
        return response_data(client.post("/api/v1/merchant/assets/upload", headers=headers,
                                   files={"file": ("detail.png", b"image-content", "image/png")}))

    other = upload(login("window_oem"))
    assert client.post(bind, headers=owner, json={"detail_images": [other["url"]]}).status_code == 404
    assert client.post(bind, headers=owner, json={"detail_images": ["javascript:alert(1)"]}).status_code == 400
    own = upload(owner)
    plain = own["url"].split("?")[0]
    response_data(client.post(bind, headers=owner, json={"cover_image_url": own["url"], "detail_images": [own["url"]]}))
    with Session(core.engine) as db:
        assert db.get(Product, 1).detail_images == [plain]
    assert client.get(plain).status_code == 403
    for page in (response_data(client.get(GUEST + "/store/1"))["products"][0],
                 response_data(client.get("/api/v1/customer/shop/1/products/1"))):
        assert client.get(page["detail_images"][0]).content == b"image-content"
        assert client.get(page["cover_image_url"]).content == b"image-content"
    asset = "/api/v1/merchant/assets/" + str(own["id"])
    assert client.delete(asset, headers=owner).status_code == 400
    response_data(client.post(bind, headers=owner, json={"cover_image_url": "", "detail_images": []}))
    response_data(client.delete(asset, headers=owner))


def test_new_store_coordinates_are_validated(client, login):
    owner = login("coffee_direct")
    path = GB + "/stores/1"
    coords = {"lng": 112.55, "lat": 37.87}
    result = response_data(client.put(path, headers=owner, json=coords))
    assert (result["lng"], result["lat"]) == (112.55, 37.87)
    assert client.put(path, headers=owner, json={"lat": 91}).status_code == 400


def test_video_permission_requires_same_parent_and_merchant_grant(client):
    with core.transaction() as db:
        merchant = db.get(core.Merchant, 2)
        agent = db.get(core.Agent, merchant.agent_id)
        merchant.grant(["matrix"])
        agent.allowed_app_codes = ["shop_review", "group_buy"]
        with pytest.raises(core.BusinessError) as exc:
            core.check_app(db, merchant, "video_gen")
        assert exc.value.code == 10003
        for grant in ("group_buy", "matrix", "shop_review"):
            merchant.grant([grant])
            agent.allowed_app_codes = [grant]
            core.check_app(db, merchant, "video_gen")


def test_v2_upgrade_preserves_data_and_reseeds_only_new_catalog(client):
    """Simulate an existing SQLite installation that already has v2 demo and custom records."""
    import sqlite3
    from contextlib import closing

    from app.creative_catalog import CreativeTemplate
    from app.group_buy_models import Order
    from app.merchant_settings import MerchantSettings

    columns = {
        "group_buy_products": ("cover_image_url", "detail_images"),
        "group_buy_orders": ("customer_id_key",),
        "group_buy_stores": ("lng", "lat"),
        "map_packs": ("poi_details",),
        "merchant_settings": ("browser_security_code",),
        "moments_audiences": ("valid_mobile_count", "source_pack_id", "user_id_type"),
        "creative_templates": ("system_prompt", "variables_schema", "model_code", "aspect_ratio", "cover_url", "tags"),
    }
    # Restore the old audience definition in the private test copy. SQLite cannot drop a
    # column referenced in a table-level foreign key. The upgrade itself runs with FKs enabled.
    with closing(sqlite3.connect(core.engine.url.database)) as conn, conn:
        conn.execute("""CREATE TABLE v2_audiences (
            id INTEGER PRIMARY KEY, merchant_id INTEGER NOT NULL REFERENCES merchants(id),
            created_at VARCHAR NOT NULL, name VARCHAR NOT NULL, region VARCHAR NOT NULL,
            tencent_audience_id VARCHAR NOT NULL UNIQUE, excluded_opt_out_count INTEGER NOT NULL,
            count INTEGER NOT NULL, filtered_phones JSON)""")
        conn.execute("""INSERT INTO v2_audiences SELECT id, merchant_id, created_at, name, region,
                     tencent_audience_id, excluded_opt_out_count, count, filtered_phones FROM moments_audiences""")
        conn.execute("DROP TABLE moments_audiences")
        conn.execute("ALTER TABLE v2_audiences RENAME TO moments_audiences")
        conn.execute("UPDATE group_buy_products SET title='保留原套餐' WHERE id=1")
        conn.execute("UPDATE merchant_settings SET browser_key='example-browser' WHERE merchant_id=1")
        # Only the first 48 templates existed in v2, before both subsequent seed batches.
        conn.execute("DELETE FROM creative_templates WHERE id > 48")
        conn.execute("DELETE FROM creative_catalog_seeds WHERE version IN (2, 3)")
        conn.execute("DELETE FROM apps WHERE app_code IN ('video_gen', 'product_image', 'promo_image')")
        conn.execute("DROP TABLE shop_designs")
        for table, names in columns.items():
            if table == "moments_audiences":
                continue
            for name in names:
                conn.execute(f"ALTER TABLE {table} DROP COLUMN {name}")
    main.initialize()
    main.initialize()
    schema = inspect(core.engine)
    assert schema.has_table("shop_designs")
    for table, names in columns.items():
        assert set(names) <= {col["name"] for col in schema.get_columns(table)}
    with Session(core.engine) as db:
        assert db.get(core.App, "video_gen")
        settings = db.get(MerchantSettings, 1)
        assert settings.browser_key == "example-browser" and settings.browser_security_code == ""
        item = db.get(Product, 1)
        assert (item.title, item.cover_image_url, item.detail_images) == ("保留原套餐", "", [])
        assert db.get(Order, 1).customer_id_key is None
        templates = db.scalars(select(CreativeTemplate)).all()
        old = [row for row in templates if row.id <= 48]
        assert len(old) == 48 and len(templates) == 108
        assert all(t.cover_url == "" and t.tags == [] and t.aspect_ratio == "9:16"
                   and t.model_code == "wan2.6-t2v" for t in old)
        for row in old:
            if row.app_code == "ecom_detail":
                assert row.system_prompt == "" and row.variables_schema == []
            else:
                assert row.system_prompt and row.variables_schema


def test_binary_download_openapi(client):
    paths = client.app.openapi()["paths"]
    for suffix, media in (("shop-design/miniapp-package.zip", {"application/zip"}),
                          ("map-leads/phone-packs/{pack_id}/export", {"application/zip", "text/plain", "text/csv"})):
        operation = paths["/api/v1/merchant/" + suffix]["get"]
        assert operation["security"] and set(operation["responses"]["200"]["content"]) == media


# Shop design, public storefront and native WeChat project
DESIGN = "/api/v1/merchant/shop-design"
PUBLIC_SHOP = "/api/v1/customer/shop"


@pytest.fixture
def shop_owner(client, login):
    headers = login("coffee_direct")
    mid = response_data(client.get("/api/v1/auth/me", headers=headers))["merchant_id"]
    return headers, mid


def test_shop_presets_match_miniapp_components(client, shop_owner):
    headers, _ = shop_owner
    presets = response_data(client.get(DESIGN + "/presets", headers=headers))["items"]
    assert {p["code"] for p in presets} == {"food_red", "coffee_gold", "home_blue", "beauty_green"}
    for preset in presets:
        assert preset["theme"]["preset"] == preset["code"] == preset["key"]
        assert preset["schema"] == {"components": preset["components"], "tab_bar": preset["tab_bar"]}
        blocks = preset["components"]
        assert 8 <= len(blocks) <= 10 and len({b["id"] for b in blocks}) == len(blocks)
        assert all(b["props"] for b in blocks)
        assert {"product_list", "store_card", "booking_entry", "banner"} <= {b["type"] for b in blocks}


def test_shop_initial_config_is_stable_and_public(client, shop_owner):
    headers, mid = shop_owner
    url = DESIGN + "/config"
    assert client.get(url).status_code == 401
    default = response_data(client.get(url, headers=headers))
    assert response_data(client.get(url, headers=headers)) == default
    assert default["version"] == 1 and default["published_at"].endswith("+08:00")
    assert default["merchant_id"] == mid and default["draft_schema"] == default["published_schema"]
    public = response_data(client.get(f"{PUBLIC_SHOP}/{mid}"))
    assert public["schema"] == default["published_schema"]
    assert all(public[k] for k in ("stores", "products", "coupons", "campaigns", "booking_forms", "reviews"))
    assert not {"draft_schema", "published_meta", "members", "member_code"} & public.keys()


def test_shop_draft_metadata_and_layout_are_private_until_published(client, shop_owner):
    headers, mid = shop_owner
    old = response_data(client.get(DESIGN + "/config", headers=headers))
    before = response_data(client.get(f"{PUBLIC_SHOP}/{mid}"))
    payload = {"shop_name": "新装试营业", "theme": {"primary_color": "#001122"},
               "miniapp": {"app_id": "wx_demo_shop", "api_base_url": "https://example.test"},
               "draft_schema": {"components": [{"type": "notice", "props": {"text": "冬季上新"}}]}}
    draft = response_data(client.put(DESIGN + "/draft", headers=headers, json=payload))
    assert draft["published_schema"] == old["published_schema"] and draft["version"] == old["version"]
    assert response_data(client.get(f"{PUBLIC_SHOP}/{mid}")) == before
    saved = response_data(client.post(DESIGN + "/publish", headers=headers))
    assert saved["published_schema"] == payload["draft_schema"] and saved["version"] == old["version"] + 1
    public = response_data(client.get(f"{PUBLIC_SHOP}/{mid}"))
    assert public["schema"] == payload["draft_schema"] and public["shop_name"] == payload["shop_name"]
    assert public["theme"]["primary_color"] == "#001122" and public["miniapp"]["app_id"] == "wx_demo_shop"


def test_shop_publish_inline_schema_and_filter_reviews(client, shop_owner):
    headers, mid = shop_owner
    schema = {"components": [{"type": "reviews", "props": {"items": [
        {"user": "小鱼", "content": "咖啡豆很新鲜", "rating": 5},
        {"user": "路人", "content": "下次再来", "rating": 2},
    ]}}]}
    saved = response_data(client.post(DESIGN + "/publish", headers=headers, json={"schema": schema}))
    assert saved["published_schema"] == schema
    public = response_data(client.get(f"{PUBLIC_SHOP}/{mid}"))
    assert [r["user"] for r in public["reviews"]] == ["小鱼"]
    assert client.put(DESIGN + "/draft", headers=headers, json={"draft_schema": {"components": "bad"}}).is_error
    assert response_data(client.get(DESIGN + "/config", headers=headers)) == saved


def test_shop_filters_unavailable_campaigns_bookings_and_products(client, shop_owner):
    from app.group_buy_members import Campaign

    _, mid = shop_owner
    shop_url = f"{PUBLIC_SHOP}/{mid}"
    initial = response_data(client.get(shop_url))
    product = initial["products"][0]
    detail_url = f"{shop_url}/products/{product['id']}"
    detail = response_data(client.get(detail_url))
    assert {s["id"] for s in detail["stores"]} == set(product["applicable_store_ids"])
    assert {"stock", "price_fen", "usage_rules", "detail_images", "cover_image_url"} <= detail.keys()
    with core.transaction() as db:
        db.execute(update(Campaign).where(Campaign.merchant_id == mid, Campaign.campaign_type == "coupon")
                   .values(end_at="2000-01-01T00:00:00+08:00"))
        db.execute(update(Campaign).where(Campaign.merchant_id == mid, Campaign.campaign_type == "flash_sale")
                   .values(enabled=False))
        db.execute(update(BookingSlot).where(BookingSlot.form_id == initial["booking_forms"][0]["id"])
                   .values(booked=BookingSlot.capacity))
        db.get(Product, product["id"]).status = "off_sale"
    public = response_data(client.get(shop_url))
    assert not public["coupons"] and not public["booking_forms"] and not public["products"]
    assert "flash_sale" not in [c["campaign_type"] for c in public["campaigns"]]
    assert client.get(detail_url).status_code == 404


def test_shop_disabled_stores_and_foreign_tenant_are_not_exposed(client, shop_owner, login):
    _, mid = shop_owner
    other = response_data(client.get(DESIGN + "/config", headers=login("window_oem")))
    url = f"{PUBLIC_SHOP}/{mid}"
    product = response_data(client.get(url))["products"][0]
    assert client.get(f"{PUBLIC_SHOP}/{other['merchant_id']}/products/{product['id']}").status_code == 404
    with core.transaction() as db:
        db.get(Store, product["applicable_store_ids"][0]).enabled = False
    public = response_data(client.get(url))
    assert len(public["stores"]) == 1 and not public["products"] and not public["booking_forms"]
    assert client.get(f"{url}/products/{product['id']}").status_code == 404


def test_shop_revoked_grant_blocks_package_and_public_reads(client, shop_owner):
    headers, mid = shop_owner
    with core.transaction() as db:
        merchant = db.get(core.Merchant, mid)
        merchant.grant([c for c in merchant.authorized_app_codes if c != "group_buy"])
    for suffix in ("/config", "/presets", "/miniapp-package.zip"):
        assert client.get(DESIGN + suffix, headers=headers).json()["code"] == 20001
    assert client.get(f"{PUBLIC_SHOP}/{mid}").json()["code"] == 20001


def test_shop_miniapp_package_injects_current_tenant_without_touching_sources(client, shop_owner, login):
    from app import shop_design

    headers, mid = shop_owner
    root = shop_design.MINIAPP_ROOT
    originals = {p.relative_to(root).as_posix(): p.read_bytes() for p in root.rglob("*")
                 if p.is_file() and not p.name.startswith(".") and p.name != "project.private.config.json"}
    name = '三街 "咖啡" 店'
    app_id = "wx_sample_only"
    url = "https://shop.example.test"
    response_data(client.put(DESIGN + "/draft", headers=headers, json={
        "shop_name": name, "miniapp": {"app_id": app_id, "api_base_url": url}}))
    result = client.get(DESIGN + "/miniapp-package.zip", headers=headers)
    assert result.headers["content-type"] == "application/zip"
    assert result.headers["content-disposition"] == f'attachment; filename="laike-miniapp-merchant-{mid}.zip"'
    with zipfile.ZipFile(io.BytesIO(result.content)) as archive:
        metadata = json.loads(archive.read("project.config.json"))
        assert metadata["appid"] == app_id and metadata["projectname"] == name
        source = archive.read("config.js").decode()
        assert app_id in source and url in source and json.dumps(name, ensure_ascii=False) in source
        assert f"MERCHANT_ID: {mid}" in source and "__LAIKE_" not in source
        if "app.json" in originals:
            assert json.loads(archive.read("app.json"))["window"]["navigationBarTitleText"] == name
            for path, content in originals.items():
                if path not in {"config.js", "project.config.json", "app.json"}:
                    assert archive.read(path) == content
                assert (root / path).read_bytes() == content
    other = client.get(DESIGN + "/miniapp-package.zip", headers=login("window_oem"))
    with zipfile.ZipFile(io.BytesIO(other.content)) as archive:
        assert app_id not in archive.read("config.js").decode()


def test_shop_missing_miniapp_tree_provides_minimal_package(client, shop_owner, tmp_path, monkeypatch):
    from app import shop_design

    headers, _ = shop_owner
    monkeypatch.setattr(shop_design, "MINIAPP_ROOT", tmp_path / "absent")
    result = client.get(DESIGN + "/miniapp-package.zip", headers=headers)
    with zipfile.ZipFile(io.BytesIO(result.content)) as archive:
        assert json.loads(archive.read("project.config.json"))["appid"] == "wx_replace_with_your_appid"
        assert {"app.js", "app.json", "config.js"} <= set(archive.namelist())
        page = json.loads(archive.read("app.json"))["pages"][0]
        assert {page + ".js", page + ".wxml"} <= set(archive.namelist())


# Amap POI searches, consent and Tencent exports
MAP_URL = "/api/v1/merchant/map-leads"
MAP_SETTINGS = "/api/v1/merchant/settings/maps"
MAP_PACKS = MAP_URL + "/phone-packs"
MAP_AUDIENCES = "/api/v1/merchant/moments-ad/audiences"
MAP_A, MAP_B = "13800000001", "13900000002"


@pytest.fixture
def map_headers(login):
    return login("coffee_direct")


def map_withdraw(client, headers, phone):
    leads = "/api/v1/merchant/crm/leads"
    lead = response_data(client.post(leads, headers=headers, json={"name": "王女士", "source": "到店", "phone": phone}))
    response_data(client.post(f"{leads}/{lead['id']}/opt-out", headers=headers))


def map_mock(monkeypatch, handler):
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    factory = httpx.Client

    def new_client(**kwargs):
        assert kwargs["timeout"] == 10
        return factory(transport=httpx.MockTransport(handler), **kwargs)

    monkeypatch.setattr(httpx, "Client", new_client)


def test_maps_sdk_credentials_masking_and_isolation(client, map_headers, login):
    body = {"browser_key": "demo-browser", "browser_security_code": "demo-security", "server_key": "demo-rest"}
    saved = response_data(client.put(MAP_SETTINGS, headers=map_headers, json=body))
    for field, value in body.items():
        assert value not in str(saved) and "****" in saved[field + "_masked"]
    for code in [" ", saved["browser_security_code_masked"]]:
        assert response_data(client.put(MAP_SETTINGS, headers=map_headers, json={"browser_security_code": code})) == saved
    sdk = MAP_URL + "/sdk-config"
    assert client.get(sdk).status_code == 401
    other = response_data(client.get(sdk, headers=login("window_oem")))
    assert not other["has_server_key"] and not other["browser_security_code"]
    cfg = response_data(client.get(sdk, headers=map_headers))
    assert cfg == {"provider": "amap", "browser_key": body["browser_key"],
                   "browser_security_code": body["browser_security_code"], "has_server_key": True}


@pytest.mark.parametrize("configured", [False, True])
def test_maps_demo_no_network(client, map_headers, configured, monkeypatch):
    if configured:
        response_data(client.put(MAP_SETTINGS, headers=map_headers, json={"server_key": "example"}))
    else:
        monkeypatch.setenv("LAIKE_OFFLINE", "0")
    monkeypatch.setattr(httpx, "Client", lambda **kw: pytest.fail("demo initiated a network request"))
    data = response_data(client.post(MAP_URL + "/search-pois", headers=map_headers,
                              json={"shape": "keyword", "keyword": "美食"}))
    assert data["mode"] == "demo" and data["valid_mobile_count"] > 0
    assert data["total_pois"] == len(data["items"])
    assert {"poi_id", "city", "district", "lng", "lat", "mobiles", "landlines", "raw_tel"} <= data["items"][0].keys()


@pytest.mark.parametrize("shape,endpoint", [("circle", "around"), ("polygon", "polygon"),
                                             ("rect", "polygon"), ("keyword", "text")])
def test_maps_live_amap_v5(client, map_headers, monkeypatch, shape, endpoint):
    map_withdraw(client, map_headers, MAP_B)
    response_data(client.put(MAP_SETTINGS, headers=map_headers, json={"server_key": "example"}))
    requested = []

    def handler(request):
        params = request.url.params
        requested.append(request.url.path)
        assert request.url.host == "restapi.amap.com" and params["key"] == "example"
        if request.url.path == "/v3/geocode/geo":
            assert params["address"] == "王府井" and params["city"] == "北京"
            return httpx.Response(200, json={"status": "1", "geocodes": [{"location": "116.41,39.91"}]})
        assert request.url.path == "/v5/place/" + endpoint
        assert params["show_fields"] == "business"
        assert params["page_size"] == "25" and params["page_num"] == "2"
        if shape == "circle":
            assert params["location"] == "116.41,39.91" and params["radius"] == "3000"
        elif endpoint == "polygon":
            vertices = params["polygon"].split("|")
            assert len(vertices) >= 4 and vertices[0] == vertices[-1]
        else:
            assert params["region"] == "北京" and params["keywords"] == "咖啡"
        poi = {"id": "S001", "name": "手冲体验馆", "type": "餐饮服务", "cityname": "北京",
               "adname": "东城", "address": "路口", "location": "116.42,39.9", "distance": "98",
               "business": {"tel": "+86 138-0000-0001;010-88888888/400-800-8888, 13900000002;13800000001"}}
        return httpx.Response(200, json={"status": "1", "pois": [poi]})

    map_mock(monkeypatch, handler)
    body = {"shape": shape, "keyword": "咖啡", "city": "北京", "page": 2}
    if shape == "circle":
        body["location"] = "王府井"
    if endpoint == "polygon":
        body["polygon"] = "116.4,39.8|116.5,39.9" if shape == "rect" else "116.4,39.8|116.5,39.9|116.3,39.9"
    data = response_data(client.post(MAP_URL + "/search-pois", headers=map_headers, json=body))
    assert len(requested) == (2 if shape == "circle" else 1)
    if shape == "circle":
        assert data["center"] == {"lng": 116.41, "lat": 39.91}
    assert data["mode"] == "amap_live" and data["total_pois"] == 1
    assert data["valid_mobile_count"] == data["excluded_opt_out_count"] == 1
    item = data["items"][0]
    assert item["poi_id"] == "S001" and item["lng"] == 116.42 and item["distance_m"] == 98
    assert item["mobiles"] == [MAP_A, MAP_B]
    assert {tel.replace("-", "") for tel in item["landlines"]} == {"01088888888", "4008008888"}


def test_maps_live_pagination_with_explicit_coordinates(client, map_headers, monkeypatch):
    response_data(client.put(MAP_SETTINGS, headers=map_headers, json={"server_key": "example"}))
    pages = []

    def handler(request):
        assert request.url.path == "/v5/place/around"
        page = int(request.url.params["page_num"])
        pages.append(page)
        return httpx.Response(200, json={"status": "1", "pois": [
            {"id": f"p{page}-{i}", "location": "113,37", "business": {"tel": MAP_A}} for i in range(25)]})

    map_mock(monkeypatch, handler)
    data = response_data(client.post(MAP_URL + "/search-pois", headers=map_headers, json={
        "shape": "circle", "center_lng": 112.55, "center_lat": 37.8, "max_pages": 4, "industry": "餐饮"}))
    assert pages == [1, 2, 3, 4]
    assert data["total_pois"] == 100 and data["valid_mobile_count"] == 1


def test_maps_amap_errors_keep_server_key_private(client, map_headers, monkeypatch):
    response_data(client.put(MAP_SETTINGS, headers=map_headers, json={"server_key": "demo-rest-secret"}))
    map_mock(monkeypatch, lambda req: httpx.Response(403, text=str(req.url)))
    result = client.post(MAP_URL + "/search-pois", headers=map_headers, json={"shape": "keyword", "keyword": "茶"})
    assert result.status_code == 400 and "demo-rest-secret" not in result.text


@pytest.fixture
def map_pack(client, map_headers, login):
    map_withdraw(client, map_headers, "13700000003")
    map_withdraw(client, login("window_oem"), MAP_A)
    payload = {"name": "同城回访", "source_desc": "授权回访",
               "phones": ["+86 138-0000-0001", "12800000000", "abc", "010-34567890", MAP_A],
               "pois": [{"name": "店铺甲", "address": "一号街", "mobiles": [MAP_A, "13700000003"],
                         "landlines": ["010-88221122"]},
                        {"name": "=2+2", "raw_tel": "139-0000-0002;400-800-8000"}]}
    return response_data(client.post(MAP_PACKS, headers=map_headers, json=payload))


def test_maps_clean_dedup_and_save(client, map_headers, map_pack):
    assert map_pack["count"] == 2 and map_pack["excluded_opt_out_count"] == 1
    assert map_pack["filtered_phones"] == [MAP_A, MAP_B] and map_pack["mobiles_preview"]
    assert map_pack in response_data(client.get(MAP_PACKS, headers=map_headers))


@pytest.mark.parametrize("fmt,algorithm", [("tencent_md5", "md5"), ("tencent_sha256", "sha256")])
def test_maps_tencent_hash_export(client, map_headers, map_pack, fmt, algorithm):
    response = client.get(f"{MAP_PACKS}/{map_pack['id']}/export?format={fmt}", headers=map_headers)
    assert "attachment" in response.headers["content-disposition"] and ".txt" in response.headers["content-disposition"]
    assert response.content.splitlines() == [hashlib.new(algorithm, n.encode()).hexdigest().encode() for n in (MAP_A, MAP_B)]


def test_maps_tencent_zip_export(client, map_headers, map_pack):
    response = client.get(f"{MAP_PACKS}/{map_pack['id']}/export?format=tencent_zip", headers=map_headers)
    with zipfile.ZipFile(io.BytesIO(response.content)) as archive:
        md5, sha, guide = "tencent_hash_mobile_md5.txt", "tencent_sha256_mobile.txt", "腾讯广告DMP上传指南.txt"
        assert set(archive.namelist()) == {md5, sha, guide}
        for name, alg in [(md5, "md5"), (sha, "sha256")]:
            assert archive.read(name).splitlines() == [hashlib.new(alg, n.encode()).hexdigest().encode() for n in (MAP_A, MAP_B)]
        assert "SHA256_MOBILE_PHONE" in archive.read(guide).decode()


def test_maps_csv_export_retains_details(client, map_headers, map_pack):
    response = client.get(f"{MAP_PACKS}/{map_pack['id']}/export?format=csv", headers=map_headers)
    assert response.content.startswith(b"\xef\xbb\xbf")
    rows = list(csv.reader(io.StringIO(response.content.decode("utf-8-sig"))))
    assert len(rows) == 3 and {"店铺甲", "一号街", MAP_A, "同城回访"} <= set(rows[1])
    assert rows[2][0] != "=2+2" and "13700000003" not in response.text


def test_maps_late_opt_out_for_export_and_push(client, map_headers, map_pack):
    map_withdraw(client, map_headers, MAP_A)
    path = f"{MAP_PACKS}/{map_pack['id']}"
    csv_data = client.get(path + "/export?format=csv", headers=map_headers).text
    assert MAP_A not in csv_data and MAP_B in csv_data
    audience = response_data(client.post(path + "/push-to-moments", headers=map_headers))
    assert audience["source_pack_id"] == map_pack["id"] and audience["user_id_type"] == "SHA256_MOBILE_PHONE"
    assert audience["valid_mobile_count"] == audience["count"] == 1 and audience["excluded_opt_out_count"] == 2
    assert audience["filtered_phones"] == [MAP_B]
    assert audience in response_data(client.get(MAP_AUDIENCES, headers=map_headers))


def test_maps_grants_and_tenant_boundary(client, map_headers, map_pack, login):
    path = f"{MAP_PACKS}/{map_pack['id']}"
    other = login("window_oem")
    assert client.post(path + "/push-to-moments", headers=other).status_code == 404
    assert client.get(path + "/export?format=csv", headers=other).status_code == 404
    with core.transaction() as db:
        merchant = db.scalar(select(core.Merchant).join(core.User).filter(core.User.username == "coffee_direct"))
        merchant.grant(["map_leads"])
    assert client.post(path + "/push-to-moments", headers=map_headers).status_code == 403
    with core.transaction() as db:
        db.get(core.Merchant, merchant.id).grant(["moments_ad"])
    assert client.get(MAP_URL + "/sdk-config", headers=map_headers).status_code == 403


def test_maps_empty_audience_has_no_exclusions(client, map_headers):
    audience = response_data(client.post(MAP_AUDIENCES, headers=map_headers, json={"name": "商圈"}))
    assert audience["excluded_opt_out_count"] == 0 and audience["valid_mobile_count"] == 0
    assert audience in response_data(client.get(MAP_AUDIENCES, headers=map_headers))


# Confidential video templates, billing and publication
VIDEO_ADMIN = "/api/v1/admin/templates"
VIDEO_MERCHANT = "/api/v1/merchant/creative/video_gen"
VIDEO_TASKS = "/api/v1/merchant/tasks"
VIDEO_SECRET = "仅内部可见的镜头切换指令"
VIDEO_TEMPLATE = {
    "app_code": "video_gen", "title": "春日茶座", "style": "慢镜头", "duration_sec": 5,
    "system_prompt": VIDEO_SECRET + " 在{store_name}拍摄{product_title}。",
    "variables_schema": [{"key": "store_name", "label": "门店", "required": True},
                         {"key": "product_title", "label": "套餐", "required": False}],
    "aspect_ratio": "16:9", "tags": ["咖啡", "探店"], "cover_url": "/cover.png",
    "model_code": "wan2.6-t2v",
}


def video_public(response):
    data = response_data(response)
    assert "system_prompt" not in response.text and VIDEO_SECRET not in response.text
    return data


def test_video_seeded_templates_private_repeatable(client, login):
    shop, admin = login("coffee_direct"), login("admin")
    url = VIDEO_ADMIN + "?app_code=video_gen"
    private = response_data(client.get(url, headers=admin))
    assert len({item["title"] for item in private}) >= 12
    assert private[0]["id"] > 48  # Existing demo template IDs stay stable on new installs.
    assert all(item["system_prompt"] and item["variables_schema"] for item in private)
    main.initialize()
    assert private == response_data(client.get(url, headers=admin))
    public = video_public(client.get(VIDEO_MERCHANT + "/templates", headers=shop))
    assert [{k: v for k, v in row.items() if k != "user_prompt_template"} for row in public] == [
        {k: v for k, v in row.items() if k != "system_prompt"} for row in private]
    assert all("{product_name}" in row["user_prompt_template"] for row in public)
    assert all(private_row["system_prompt"] not in public_row["user_prompt_template"]
               for private_row, public_row in zip(private, public))


@pytest.mark.parametrize("code", ["matrix", "shop_review", "group_buy"])
def test_video_any_supported_grant_allows_generation(client, login, code, monkeypatch):
    h = login("coffee_direct")
    with core.transaction() as db:
        db.get(core.Merchant, 1).grant([code])
    video_public(client.get(VIDEO_MERCHANT + "/templates", headers=h))
    monkeypatch.setattr(matrix_provider, "generate_media", lambda *args: b"test-video")
    result = video_public(client.post(VIDEO_MERCHANT + "/creations", headers=h,
                                      json={"mode": "free", "prompt": "门店开业", "title": "探店",
                                            "duration_sec": 1}))
    assert result["status"] == "completed"
    with core.transaction() as db:
        db.get(core.Merchant, 1).grant(["crm"])
    for path in ("/templates", "/creations"):
        assert client.get(VIDEO_MERCHANT + path, headers=h).status_code == 403


def test_video_batch_admin_round_trip_and_private_templates(client, login):
    admin, h = login("admin"), login("coffee_direct")
    batch = {"items": [VIDEO_TEMPLATE, dict(VIDEO_TEMPLATE, title="鲜花甜品", app_code="shop_review")]}
    assert client.post(VIDEO_ADMIN + "/batch-import", headers=h, json=batch).status_code == 403
    imported = response_data(client.post(VIDEO_ADMIN + "/batch-import", headers=admin, json=batch))
    assert imported["count"] == imported["imported_count"] == 2
    first = imported["items"][0]
    assert all(first[key] == value for key, value in VIDEO_TEMPLATE.items())
    changed = response_data(client.put(VIDEO_ADMIN + "/" + str(first["id"]), headers=admin,
                                    json={"system_prompt": VIDEO_SECRET + " {store_name}"}))
    assert changed["system_prompt"] == VIDEO_SECRET + " {store_name}"
    exported = response_data(client.get(VIDEO_ADMIN + "/batch-export?app_code=video_gen", headers=admin))
    assert {**VIDEO_TEMPLATE, "system_prompt": changed["system_prompt"]}.items() <= exported["items"][-1].items()
    assert "id" not in exported["items"][-1]
    assert client.get(VIDEO_ADMIN + "/batch-export", headers=h).status_code == 403
    for code in ("video_gen", "shop_review"):
        video_public(client.get(f"/api/v1/merchant/creative/{code}/templates", headers=h))


def test_video_import_is_atomic(client, login):
    admin = login("admin")
    body = {"items": [VIDEO_TEMPLATE, dict(VIDEO_TEMPLATE, duration_sec=0)]}
    before = response_data(client.get(VIDEO_ADMIN, headers=admin))
    assert client.post(VIDEO_ADMIN + "/batch-import", headers=admin, json=body).status_code == 400
    assert response_data(client.get(VIDEO_ADMIN, headers=admin)) == before


def test_video_safe_single_pass_rendering_and_private_history(client, login, idem, monkeypatch):
    admin, h = login("admin"), login("coffee_direct")
    row = response_data(client.post(VIDEO_ADMIN, headers=admin, json=VIDEO_TEMPLATE))
    body = {"mode": "template", "template_id": row["id"], "title": "探店",
            "variables": {"store_name": "拾光{product_title}", "product_title": "双人餐"},
            "prompt": "补拍甜品"}
    captured = []
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    monkeypatch.setenv("BAILIAN_API_KEY", "mock-provider-for-test")

    def capture(config, data, refs):
        captured.append(data)
        return b"test-video"

    monkeypatch.setattr(matrix_provider, "generate_media", capture)
    headers = idem(h)
    url = VIDEO_MERCHANT + "/creations"
    created = video_public(client.post(url, headers=headers, json=body))
    assert created == video_public(client.post(url, headers=headers, json=body))
    assert len(captured) == 1
    assert captured[0]["aspect_ratio"] == "16:9"
    assert captured[0]["model_code"] == "wan2.6-t2v"
    assert VIDEO_SECRET + " 在拾光{product_title}拍摄双人餐。" in captured[0]["prompt"]
    assert "补拍甜品" in captured[0]["prompt"]
    assert video_public(client.get(url, headers=h)) == [created]
    assert video_public(client.get(url, headers=login("window_oem"))) == []
    task = video_public(client.get(VIDEO_TASKS + "/" + created["task_id"], headers=h))
    assert task["app_code"] == "video_gen" and task["quantity"] == 5
    assert task["outputs"][0]["asset_id"] == created["asset_id"]
    assert task["charged_points"] == created["charged_points"] and len(task["ledgers"]) == 1


def test_video_required_variables_and_free_prompt_before_charge(client, login):
    h, admin = login("coffee_direct"), login("admin")
    tpl = response_data(client.post(VIDEO_ADMIN, headers=admin, json=VIDEO_TEMPLATE))
    for invalid in ({"mode": "free"}, {"mode": "template", "template_id": tpl["id"], "variables": {}},
                    {"mode": "template", "template_id": tpl["id"], "variables": {"store_name": "  "}}):
        response = client.post(VIDEO_MERCHANT + "/creations", headers=h, json={"title": "活动", **invalid})
        assert response.status_code == 400 and VIDEO_SECRET not in response.text
    assert video_public(client.get(VIDEO_TASKS + "?app_code=video_gen", headers=h))["total"] == 0


def test_video_offline_mp4_and_group_buy_publish(client, login, idem, monkeypatch):
    admin, h = login("admin"), login("coffee_direct")
    tpl = response_data(client.post(VIDEO_ADMIN, headers=admin, json=VIDEO_TEMPLATE))
    body = {"mode": "template", "template_id": tpl["id"], "title": "套餐", "duration_sec": 1,
            "variables": {"store_name": "花园咖啡"}, "aspect_ratio": "1:1"}
    original = matrix_provider.mock_art

    def verify_public_caption(data, refs):
        assert VIDEO_SECRET not in data["prompt"] and "花园咖啡" in data["prompt"]
        return original(data, refs)

    monkeypatch.setattr(matrix_provider, "mock_art", verify_public_caption)
    created = video_public(client.post(VIDEO_MERCHANT + "/creations", headers=idem(h), json=body))
    assert created["aspect_ratio"] == "1:1" and created["status"] == "completed"
    assert client.get(created["result_url"]).content[4:8] == b"ftyp"
    group = "/api/v1/merchant/group-buy"
    poi = response_data(client.get(group + "/pois", headers=h))["items"][0]
    published = response_data(client.post(group + "/publish-tasks", headers=idem(h),
                                       json={"poi_id": poi["id"], "asset_id": created["asset_id"]}))
    assert published["asset_id"] == created["asset_id"]


def test_video_private_provider_failure_is_sanitized_and_refunded(client, login, idem, monkeypatch):
    shop = login("coffee_direct")
    admin = login("admin")
    row = response_data(client.post(VIDEO_ADMIN, headers=admin, json=VIDEO_TEMPLATE))
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    monkeypatch.setenv("BAILIAN_API_KEY", "mock-only-provider")
    calls = []

    def fail_provider(config, data, refs):
        calls.append(data["prompt"])
        raise RuntimeError(data["prompt"])

    monkeypatch.setattr(matrix_provider, "generate_media", fail_provider)
    payload = {"mode": "template", "template_id": row["id"], "title": "到店",
               "variables": {"store_name": "门店"}}
    headers = idem(shop)
    for _ in range(2):
        response = client.post(VIDEO_MERCHANT + "/creations", json=payload, headers=headers)
        assert response.status_code == 400 and VIDEO_SECRET not in response.text
        task_id = response.json()["data"]["task_id"]
    assert len(calls) == 1 and VIDEO_SECRET in calls[0]
    task = video_public(client.get(VIDEO_TASKS + "/" + task_id, headers=shop))
    assert task["status"] == "failed" and task["net_points"] == "0.00"
    assert [row["scene"] for row in task["ledgers"]] == ["charge", "refund"]
    assert video_public(client.get(VIDEO_MERCHANT + "/creations", headers=shop))[0]["status"] == "failed"


def test_video_missing_price_and_unsafe_template_metadata_rejected(client, login):
    admin, h = login("admin"), login("coffee_direct")
    for variables in ([{"key": "object.__class__"}], [{"key": "system_prompt"}],
                      [{"key": "name", "system_prompt": VIDEO_SECRET}], [{"key": "name"}] * 2):
        invalid = dict(VIDEO_TEMPLATE, variables_schema=variables)
        assert client.post(VIDEO_ADMIN, headers=admin, json=invalid).status_code == 400
    row = response_data(client.post(VIDEO_ADMIN, headers=admin, json=dict(VIDEO_TEMPLATE, model_code="unpriced")))
    payload = {"title": "门店", "template_id": row["id"], "mode": "template", "variables": {"store_name": "店"}}
    response = client.post(VIDEO_MERCHANT + "/creations", headers=h, json=payload)
    assert response.json()["code"] == 20005 and VIDEO_SECRET not in response.text
    assert video_public(client.get(VIDEO_TASKS + "?app_code=video_gen", headers=h))["total"] == 0


def test_explicit_customer_id_equal_to_phone_survives_cookie_loss(client, idem):
    body = {"merchant_id": 1, "product_id": 1, "customer_id": "13800001234", "customer_phone": "13800001234"}
    order = response_data(client.post(GUEST + "/orders", headers=idem({}), json=body))
    path = GUEST + "/orders/" + order["order_no"]
    client.cookies.clear()
    identity = {"customer_id": body["customer_id"]}
    assert response_data(client.get(path, params=identity))["order_no"] == order["order_no"]
    assert response_data(client.post(path + "/refund-apply", json=identity))["refund_status"] == "refunding"


def test_admin_can_submit_full_catalog_without_granting_video_independently(client, login):
    admin = login("admin")
    catalog = response_data(client.get("/api/v1/admin/apps", headers=admin))["items"]
    values = [a["app_code"] for a in catalog]
    assert "video_gen" in values
    for endpoint, key in (("merchants", "authorized_app_codes"), ("agents", "allowed_app_codes")):
        path = f"/api/v1/admin/{endpoint}/1"
        saved = response_data(client.patch(path, headers=admin, json={key: values}))
        assert saved[key] == [code for code in values if code not in {"video_gen", "product_image", "promo_image"}]
        assert client.patch(path, headers=admin, json={key: ["crm", "video_gen"]}).status_code == 400


def test_maps_keyword_uses_portal_address_to_limit_city(client, map_headers, monkeypatch):
    response_data(client.put(MAP_SETTINGS, headers=map_headers, json={"server_key": "example"}))

    def handler(request):
        params = request.url.params
        assert params["show_fields"] == "business"
        if request.url.path == "/v3/geocode/geo":
            assert params["address"] == "杭州市西湖区"
            return httpx.Response(200, json={"status": "1", "geocodes": [
                {"location": "120.13,30.26", "city": "杭州市", "adcode": "330106"}]})
        assert request.url.path == "/v5/place/text"
        assert params["region"] == "杭州市" and params["city_limit"] == "true" and params["keywords"] == "咖啡"
        return httpx.Response(200, json={"status": "1", "pois": []})

    map_mock(monkeypatch, handler)
    result = response_data(client.post(MAP_URL + "/search-pois", headers=map_headers, json={
        "location": "杭州市西湖区", "industry": "咖啡", "shape": "keyword"}))
    assert result["center"] == {"lng": 120.13, "lat": 30.26}


def test_generated_poster_binds_to_both_public_shop_views(client, login, idem):
    owner = login("coffee_direct")
    generated = response_data(client.post("/api/v1/merchant/creative/ecom_detail/creations", headers=idem(owner),
                                          json={"title": "店内手冲", "mode": "free", "prompt": "双人早餐"}))
    url = generated["result_url"]
    image = client.get(url).content
    assert image.startswith(b"\x89PNG")
    response_data(client.post(GB + "/products/1/bind-detail-images", headers=owner,
                              json={"cover_image_url": url, "detail_images": [url]}))
    for product in (response_data(client.get(PUBLIC_SHOP + "/1"))["products"][0],
                    response_data(client.get(PUBLIC_SHOP + "/1/products/1"))):
        assert client.get(product["cover_image_url"]).content == image
        assert client.get(product["detail_images"][0]).content == image
