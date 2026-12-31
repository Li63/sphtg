"""v3 end-to-end contract and upgrade regressions."""
from datetime import timedelta

import pytest
from sqlalchemy import inspect, select
from sqlalchemy.orm import Session

from app import core, main
from app.group_buy_models import Product

GB = "/api/v1/merchant/group-buy"
GUEST = "/api/v1/customer/group-buy"
STAFF = "/api/v1/merchant/settings/staff"


def gb_data(response):
    assert response.status_code == 200, response.text
    return response.json()["data"]


def gb_order(client, idem):
    body = {"merchant_id": 1, "product_id": 1, "customer_id": "old-guest", "customer_phone": "13800001234"}
    return gb_data(client.post(GUEST + "/orders", headers=idem({}), json=body))


def test_order_id_and_phone_both_survive_checkout(client, idem):
    order = gb_order(client, idem)
    path = GUEST + "/orders/" + order["order_no"]
    assert not any("key" in key for key in order)
    for identity in ("old-guest", "13800001234", None):
        params = {"customer_id": identity} if identity else {}
        assert gb_data(client.get(path, params=params))["order_no"] == order["order_no"]
    assert client.get(path, params={"customer_id": "different"}).status_code == 404
    assert client.post(path + "/refund-apply", json={"merchant_id": 2, "customer_id": "old-guest"}).status_code == 404
    client.cookies.clear()
    assert gb_data(client.get(path, params={"customer_id": "old-guest"}))["can_verify"]
    refund = {"customer_id": "old-guest", "reason": "改期"}
    key = idem({})
    for _ in range(2):
        assert gb_data(client.post(path + "/refund-apply", json=refund, headers=key))["refund_status"] == "refunding"


def test_refund_filter_paginates_all_matching_orders(client, login, idem):
    merchant = login("coffee_direct")
    numbers = []
    for _ in range(21):
        number = gb_order(client, idem)["order_no"]
        numbers.append(number)
        gb_data(client.post(GUEST + f"/orders/{number}/refund-apply"))
    gb_order(client, idem)
    pages = [gb_data(client.get(GB + "/orders", headers=merchant, params={
        "page": page, "page_size": 20, "refund_status": "refunding"})) for page in (1, 2)]
    assert [p["total"] for p in pages] == [21, 21]
    assert [len(p["items"]) for p in pages] == [20, 1]
    assert [r["order_no"] for p in pages for r in p["items"]] == numbers[::-1]


def test_seed_appointments_follow_beijing_date(client):
    form = gb_data(client.get(GUEST + "/store/1"))["booking_forms"][0]
    today = core.now().astimezone(core.BJ).date()
    assert form["available_dates"] == [(today + timedelta(days=i)).isoformat() for i in range(1, 15)]


def test_member_code_owner_and_verifier_only(client, login, idem):
    owner = login("coffee_direct")
    member = gb_data(client.get(GB + "/members", headers=owner))["items"][0]
    issue = GB + f"/members/{member['id']}/issue-code"
    code = gb_data(client.post(issue, headers=owner))["member_code"]
    assert len(code) >= 24 and member["member_code"] == "****" + code[-4:]
    assert client.post(issue, headers=login("window_oem")).status_code == 404
    token = gb_data(client.post("/api/v1/auth/impersonate", headers=login("admin"), json={
        "target_type": "merchant", "target_id": 1, "reason": "代查发码权限"}))["access_token"]
    assert client.post(issue, headers={"Authorization": "Bearer " + token}).status_code == 403
    for row in gb_data(client.get(STAFF, headers=owner)):
        staff_token = gb_data(client.post(f"{STAFF}/{row['id']}/token", headers=owner))["access_token"]
        staff = {"Authorization": "Bearer " + staff_token}
        if "verify" in row["permissions"]:
            assert gb_data(client.post(issue, headers=staff))["member_code"] == code
            gb_data(client.put(f"{STAFF}/{row['id']}", headers=owner, json={"store_scope": "其他门店"}))
        assert client.post(issue, headers=staff).status_code == 403
    item = gb_data(client.get(GUEST + "/store/1"))["points_items"][0]
    redeemed = gb_data(client.post(GUEST + "/points/redeem", headers=idem({}), json={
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
    assert gb_data(client.post(bind, headers=owner, json=imgs))["detail_images"] == imgs["detail_images"]
    gb_data(client.put(path, headers=owner, json={"title": "本周新品"}))
    edited = gb_data(client.post(bind, headers=owner, json={"detail_images": imgs["detail_images"][1:]}))
    assert edited["title"] == "本周新品" and edited["cover_image_url"] == imgs["cover_image_url"]
    assert gb_data(client.get(GUEST + "/store/1"))["products"][0]["detail_images"] == imgs["detail_images"][1:]


def test_bound_media_is_tenant_checked_and_signed_at_read_time(client, login):
    owner = login("coffee_direct")
    bind = GB + "/products/1/bind-detail-images"

    def upload(headers):
        return gb_data(client.post("/api/v1/merchant/assets/upload", headers=headers,
                                   files={"file": ("detail.png", b"image-content", "image/png")}))

    other = upload(login("window_oem"))
    assert client.post(bind, headers=owner, json={"detail_images": [other["url"]]}).status_code == 404
    assert client.post(bind, headers=owner, json={"detail_images": ["javascript:alert(1)"]}).status_code == 400
    own = upload(owner)
    plain = own["url"].split("?")[0]
    gb_data(client.post(bind, headers=owner, json={"cover_image_url": own["url"], "detail_images": [own["url"]]}))
    with Session(core.engine) as db:
        assert db.get(Product, 1).detail_images == [plain]
    assert client.get(plain).status_code == 403
    for page in (gb_data(client.get(GUEST + "/store/1"))["products"][0],
                 gb_data(client.get("/api/v1/customer/shop/1/products/1"))):
        assert client.get(page["detail_images"][0]).content == b"image-content"
        assert client.get(page["cover_image_url"]).content == b"image-content"
    asset = "/api/v1/merchant/assets/" + str(own["id"])
    assert client.delete(asset, headers=owner).status_code == 400
    gb_data(client.post(bind, headers=owner, json={"cover_image_url": "", "detail_images": []}))
    gb_data(client.delete(asset, headers=owner))


def test_new_store_coordinates_are_validated(client, login):
    owner = login("coffee_direct")
    path = GB + "/stores/1"
    coords = {"lng": 112.55, "lat": 37.87}
    result = gb_data(client.put(path, headers=owner, json=coords))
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
    with core.engine.begin() as conn:
        conn.exec_driver_sql("UPDATE group_buy_products SET title='保留原套餐' WHERE id=1")
        conn.exec_driver_sql("UPDATE merchant_settings SET browser_key='example-browser' WHERE merchant_id=1")
        conn.exec_driver_sql("DELETE FROM creative_templates WHERE app_code='video_gen'")
        conn.exec_driver_sql("DELETE FROM creative_catalog_seeds WHERE version=2")
        conn.exec_driver_sql("DELETE FROM apps WHERE app_code='video_gen'")
        conn.exec_driver_sql("DROP TABLE shop_designs")
        for table, names in columns.items():
            for name in names:
                conn.exec_driver_sql(f"ALTER TABLE {table} DROP COLUMN {name}")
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
        old = [row for row in templates if row.app_code != "video_gen"]
        assert len(old) == 48 and len(templates) == 60
        assert all(t.system_prompt == t.cover_url == "" and t.variables_schema == t.tags == []
                   and t.aspect_ratio == "9:16" and t.model_code == "wan2.6-t2v" for t in old)


def test_binary_download_openapi(client):
    paths = client.app.openapi()["paths"]
    for suffix, media in (("shop-design/miniapp-package.zip", {"application/zip"}),
                          ("map-leads/phone-packs/{pack_id}/export", {"application/zip", "text/plain", "text/csv"})):
        operation = paths["/api/v1/merchant/" + suffix]["get"]
        assert operation["security"] and set(operation["responses"]["200"]["content"]) == media
