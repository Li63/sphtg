"""Published shop snapshots, tenant boundaries and in-memory miniapp packaging."""
import io
import json
import zipfile

import pytest

from app import core
from app.group_buy_models import BookingSlot, Product, Store
from sqlalchemy import update


DESIGN = "/api/v1/merchant/shop-design"
PUBLIC_SHOP = "/api/v1/customer/shop"


def shop_ok(response):
    assert response.status_code == 200, response.text
    assert response.json()["code"] == 0
    return response.json()["data"]


@pytest.fixture
def shop_owner(client, login):
    headers = login("coffee_direct")
    mid = shop_ok(client.get("/api/v1/auth/me", headers=headers))["merchant_id"]
    return headers, mid


def test_shop_presets_match_miniapp_components(client, shop_owner):
    headers, _ = shop_owner
    presets = shop_ok(client.get(DESIGN + "/presets", headers=headers))["items"]
    assert {p["code"] for p in presets} == {"food_red", "coffee_gold", "home_blue", "beauty_green"}
    for preset in presets:
        assert preset["theme"]["preset"] == preset["code"]
        blocks = preset["components"]
        assert 8 <= len(blocks) <= 10 and len({b["id"] for b in blocks}) == len(blocks)
        assert all(b["props"] for b in blocks)
        assert {"product_list", "store_card", "booking_entry", "banner"} <= {b["type"] for b in blocks}


def test_shop_initial_config_is_stable_and_public(client, shop_owner):
    headers, mid = shop_owner
    url = DESIGN + "/config"
    assert client.get(url).status_code == 401
    default = shop_ok(client.get(url, headers=headers))
    assert shop_ok(client.get(url, headers=headers)) == default
    assert default["version"] == 1 and default["published_at"].endswith("+08:00")
    assert default["merchant_id"] == mid and default["draft_schema"] == default["published_schema"]
    public = shop_ok(client.get(f"{PUBLIC_SHOP}/{mid}"))
    assert public["schema"] == default["published_schema"]
    assert all(public[k] for k in ("stores", "products", "coupons", "campaigns", "booking_forms", "reviews"))
    assert not {"draft_schema", "published_meta", "members", "member_code"} & public.keys()


def test_shop_draft_metadata_and_layout_are_private_until_published(client, shop_owner):
    headers, mid = shop_owner
    old = shop_ok(client.get(DESIGN + "/config", headers=headers))
    before = shop_ok(client.get(f"{PUBLIC_SHOP}/{mid}"))
    payload = {"shop_name": "新装试营业", "theme": {"primary_color": "#001122"},
               "miniapp": {"app_id": "wx_demo_shop", "api_base_url": "https://example.test"},
               "draft_schema": {"components": [{"type": "notice", "props": {"text": "冬季上新"}}]}}
    draft = shop_ok(client.put(DESIGN + "/draft", headers=headers, json=payload))
    assert draft["published_schema"] == old["published_schema"] and draft["version"] == old["version"]
    assert shop_ok(client.get(f"{PUBLIC_SHOP}/{mid}")) == before
    saved = shop_ok(client.post(DESIGN + "/publish", headers=headers))
    assert saved["published_schema"] == payload["draft_schema"] and saved["version"] == old["version"] + 1
    public = shop_ok(client.get(f"{PUBLIC_SHOP}/{mid}"))
    assert public["schema"] == payload["draft_schema"] and public["shop_name"] == payload["shop_name"]
    assert public["theme"]["primary_color"] == "#001122" and public["miniapp"]["app_id"] == "wx_demo_shop"


def test_shop_publish_inline_schema_and_filter_reviews(client, shop_owner):
    headers, mid = shop_owner
    schema = {"components": [{"type": "reviews", "props": {"items": [
        {"user": "小鱼", "content": "咖啡豆很新鲜", "rating": 5},
        {"user": "路人", "content": "下次再来", "rating": 2},
    ]}}]}
    saved = shop_ok(client.post(DESIGN + "/publish", headers=headers, json={"schema": schema}))
    assert saved["published_schema"] == schema
    public = shop_ok(client.get(f"{PUBLIC_SHOP}/{mid}"))
    assert [r["user"] for r in public["reviews"]] == ["小鱼"]
    assert client.put(DESIGN + "/draft", headers=headers, json={"draft_schema": {"components": "bad"}}).is_error
    assert shop_ok(client.get(DESIGN + "/config", headers=headers)) == saved


def test_shop_filters_unavailable_campaigns_bookings_and_products(client, shop_owner):
    from app.group_buy_members import Campaign

    _, mid = shop_owner
    shop_url = f"{PUBLIC_SHOP}/{mid}"
    initial = shop_ok(client.get(shop_url))
    product = initial["products"][0]
    detail_url = f"{shop_url}/products/{product['id']}"
    detail = shop_ok(client.get(detail_url))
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
    public = shop_ok(client.get(shop_url))
    assert not public["coupons"] and not public["booking_forms"] and not public["products"]
    assert "flash_sale" not in [c["campaign_type"] for c in public["campaigns"]]
    assert client.get(detail_url).status_code == 404


def test_shop_disabled_stores_and_foreign_tenant_are_not_exposed(client, shop_owner, login):
    _, mid = shop_owner
    other = shop_ok(client.get(DESIGN + "/config", headers=login("window_oem")))
    url = f"{PUBLIC_SHOP}/{mid}"
    product = shop_ok(client.get(url))["products"][0]
    assert client.get(f"{PUBLIC_SHOP}/{other['merchant_id']}/products/{product['id']}").status_code == 404
    with core.transaction() as db:
        db.get(Store, product["applicable_store_ids"][0]).enabled = False
    public = shop_ok(client.get(url))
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
    shop_ok(client.put(DESIGN + "/draft", headers=headers, json={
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
            for path, content in originals.items():
                if path not in {"config.js", "project.config.json"}:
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
