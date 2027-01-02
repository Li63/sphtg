"""Customer-facing demo categories and their in-place upgrade."""
import pytest
from sqlalchemy import select

from app import core, group_buy
from app.group_buy_models import Category, Product


@pytest.mark.parametrize("username, name, banner", [
    ("window_oem", "门窗量尺", "home_blue"),
    ("coffee_direct", "双人套餐", "coffee_gold"),
])
def test_storefront_demo_category_and_banner(client, username, name, banner):
    with core.transaction() as db:
        mid = db.scalar(select(core.Merchant.id).join(core.User).where(core.User.username == username))
    shop = client.get(f"/api/v1/customer/shop/{mid}").json()["data"]
    category = next(c for c in shop["categories"] if c["id"] == shop["products"][0]["category_id"])
    assert category["name"] == name
    slides = next(c for c in shop["schema"]["components"] if c["type"] == "banner")["props"]["items"]
    assert slides[0]["image_url"] == f"/showcase/banners/{banner}.jpg"
    assert client.get(slides[0]["image_url"]).headers["content-type"] == "image/jpeg"


@pytest.mark.parametrize("variant, expected", [
    ("legacy", "门窗量尺"), ("v7", "门窗量尺"), ("renamed", "现场服务"),
    ("shared", "双人套餐"), ("duplicate", "双人套餐"), ("sorted", "双人套餐"),
])
def test_window_upgrade_only_renames_untouched_demo_category(client, variant, expected):
    with core.transaction() as db:
        merchant = db.scalar(select(core.Merchant).join(core.User).where(core.User.username == "window_oem"))
        product = db.scalar(select(Product).filter_by(merchant_id=merchant.id))
        category = db.get(Category, product.category_id)
        category.name = "现场服务" if variant == "renamed" else "双人套餐"
        if variant == "legacy":
            product.title = "静界门窗 · 双人餐"
            product.content_desc = "两杯手冲咖啡、两份三明治和一份甜品"
            product.usage_rules = "仅限总店堂食，出示团购券核销"
        if variant == "shared":
            db.add(Product(merchant_id=merchant.id, category_id=category.id, title="自定义商品",
                           price_fen=1000, original_price_fen=1100, stock=10))
        if variant == "sorted":
            category.sort_order = 3
        db.flush()
        if variant == "duplicate":
            db.add(Category(merchant_id=merchant.id, name="门窗量尺"))
            db.flush()
        for _ in range(2):
            group_buy.seed(db, merchant)
            db.flush()
            db.refresh(category)
            assert category.name == expected
            assert product.category_id == category.id
