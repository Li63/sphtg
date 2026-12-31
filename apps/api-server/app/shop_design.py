"""Merchant shop drafts, published snapshots and anonymous storefront reads."""
from copy import deepcopy
from pathlib import Path
from typing import Literal
from urllib.parse import urlsplit

from fastapi import APIRouter
from fastapi.responses import StreamingResponse
from pydantic import AliasChoices, BaseModel, ConfigDict, Field, ValidationError, field_validator, model_validator
from sqlalchemy import JSON, ForeignKey, select
from sqlalchemy.orm import Mapped, mapped_column

from . import assets, group_buy
from .commerce import Name, add, fields, masked
from .core import Base, Merchant, check_app, fail, stamp
from .group_buy_members import Campaign
from .group_buy_models import Product, Store
from .identity import DB, Principal
from .shop_package import miniapp_zip
from .shop_presets import STYLES, default_preset, preset

MINIAPP_ROOT = Path(__file__).resolve().parents[3] / "apps" / "wechat-miniapp"
DESIGN = "/api/v1/merchant/shop-design"
PUBLIC = "/api/v1/customer/shop/{merchant_id}"
router = APIRouter(tags=["店铺装修与顾客店铺"])


class ShopDesign(Base):
    __tablename__ = "shop_designs"
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), primary_key=True)
    shop_name: Mapped[str]
    theme: Mapped[dict] = mapped_column(JSON)
    miniapp: Mapped[dict] = mapped_column(JSON)
    draft_schema: Mapped[dict] = mapped_column(JSON)
    published_schema: Mapped[dict] = mapped_column(JSON)
    # The title, palette and miniapp settings must stay in step with the published layout.
    published_meta: Mapped[dict] = mapped_column(JSON)
    version: Mapped[int]
    published_at: Mapped[str]


class TabItem(BaseModel):
    model_config = ConfigDict(str_strip_whitespace=True)
    pagePath: Literal["pages/index/index", "pages/booking/booking", "pages/member/member",
                      "pages/orders/orders", "pages/product/product"]
    text: Name


class MiniappInput(BaseModel):
    model_config = ConfigDict(str_strip_whitespace=True)
    app_id: str = Field(default="", max_length=128)
    api_base_url: str = Field(default="http://127.0.0.1:8000", max_length=2048)
    nav_title: str = Field(default="", max_length=200)

    tab_bar: list[TabItem] | None = Field(default=None, min_length=2, max_length=5)
    tab_selected_color: str | None = Field(default=None, pattern=r"^#[a-fA-F0-9]{6}$")

    @field_validator("tab_bar", mode="wrap")
    @classmethod
    def validate_tabs(cls, value, handler):
        try:
            tabs = handler(value)
        except ValidationError:
            fail(40001, "底部导航须配置 2 至 5 个有效的小程序页面")
        if not tabs or len({tab.pagePath for tab in tabs}) != len(tabs):
            fail(40001, "底部导航不能为空或包含重复页面")
        return tabs

    @field_validator("api_base_url")
    @classmethod
    def api_url(cls, value):
        parsed = urlsplit(value)
        if (parsed.scheme not in {"http", "https"} or not parsed.hostname or parsed.username is not None
                or parsed.query or parsed.fragment or any(c.isspace() for c in value)):
            raise ValueError("请填写完整的 HTTP(S) 服务地址")
        return value.rstrip("/")


class Layout(BaseModel):
    model_config = ConfigDict(extra="allow")
    components: list[dict] = Field(max_length=100)
    tab_bar: list[dict] = Field(default_factory=list, max_length=10)

    @field_validator("components")
    @classmethod
    def validate_blocks(cls, blocks):
        for block in blocks:
            if not isinstance(block.get("type"), str) or not isinstance(block.get("props", {}), dict):
                raise ValueError("积木类型或配置格式错误")
            if block["type"] != "banner":
                continue
            slides = block.get("props", {}).get("items", [])
            if not isinstance(slides, list) or not all(isinstance(slide, dict) for slide in slides):
                raise ValueError("请使用轮播图列表")
            for slide in slides:
                url = slide.get("image_url")
                if url is None or url == "":
                    continue
                if not isinstance(url, str) or len(url) > 4096:
                    raise ValueError("轮播图片地址无效")
                parsed = urlsplit(url)
                if url.startswith("/media/"):
                    # Persist the canonical local path, never a browser's expiring signature.
                    slide["image_url"] = parsed.path
                elif not (parsed.scheme in ("http", "https") and parsed.hostname or
                          url.startswith("/") and not url.startswith(("//", "/\\"))):
                    raise ValueError("轮播图片需使用站内路径或 HTTP(S) 地址")
        return blocks


class DesignInput(BaseModel):
    model_config = ConfigDict(str_strip_whitespace=True)
    shop_name: Name | None = None
    theme: dict | None = None
    miniapp: MiniappInput | None = None
    draft_schema: Layout | None = Field(default=None, validation_alias=AliasChoices(
        "draft_schema", "schema", "published_schema"))

    @model_validator(mode="before")
    @classmethod
    def inline_layout(cls, value):
        if isinstance(value, dict) and "components" in value and "draft_schema" not in value:
            meta = {key: value[key] for key in ("shop_name", "theme", "miniapp") if key in value}
            return {**meta, "draft_schema": {k: v for k, v in value.items() if k not in meta}}
        return value


def _initial(merchant):
    style = default_preset(merchant)
    schema = {"components": style["components"], "tab_bar": style["tab_bar"]}
    miniapp = MiniappInput(nav_title=merchant.name[:200]).model_dump(exclude_none=True)
    meta = {"shop_name": merchant.name, "theme": style["theme"], "miniapp": miniapp}
    return ShopDesign(merchant_id=merchant.id, **meta, draft_schema=schema, published_schema=deepcopy(schema),
                      published_meta=deepcopy(meta), version=1, published_at=stamp())


def _current(db, merchant):
    return db.get(ShopDesign, merchant.id) or add(db, _initial(merchant))


def _config(row):
    return {key: getattr(row, key) for key in ("merchant_id", "shop_name", "theme", "miniapp",
            "draft_schema", "published_schema", "version", "published_at")}


def _edit(row, body):
    if body.shop_name is not None:
        row.shop_name = body.shop_name
    if body.theme is not None:
        row.theme = {**row.theme, **body.theme}
    if body.miniapp is not None:
        row.miniapp = {**row.miniapp, **body.miniapp.model_dump(exclude_unset=True)}
    if body.draft_schema is not None:
        row.draft_schema = body.draft_schema.model_dump(exclude_unset=True)


def _check_saved_tabs(row):
    # A publish without a request body can reuse drafts saved before page validation.
    if "tab_bar" in row.miniapp:
        MiniappInput(tab_bar=row.miniapp["tab_bar"])


def _save(db, row):
    _check_saved_tabs(row)
    # Retain images used by either version until both draft and published views release them.
    paths = set()
    for schema in (row.draft_schema, row.published_schema):
        for block in (schema or {}).get("components", []):
            if block["type"] != "banner":
                continue
            for slide in block.get("props", {}).get("items") or []:
                url = slide.get("image_url") if isinstance(slide, dict) else None
                if isinstance(url, str) and url.startswith("/media/"):
                    paths.add(urlsplit(url).path)
    mid = row.merchant_id
    assets.unreference(db, mid, "shop_design", mid)
    if paths:
        images = list(db.scalars(select(assets.Asset).filter_by(merchant_id=mid, media_type="image")
                                 .where(assets.Asset.url.in_(paths))))
        if len(images) != len(paths):
            fail(40004, "轮播图片素材不存在")
        for image in images:
            assets.check_product_access(db, db.info["actor"], image.id)
            assets.reference(db, mid, image.id, "shop_design", mid)
    return _config(row)


@router.get(DESIGN + "/config")
def config(db: DB, user: Principal):
    return _config(_current(db, user.merchant))


@router.get(DESIGN + "/presets")
def presets(user: Principal):
    items = [preset(code) for code in STYLES]
    for item in items:
        # The visual editor applies a complete schema. Other clients consume the flat components.
        item["key"] = item["code"]
        item["schema"] = {"components": item["components"], "tab_bar": item["tab_bar"]}
    return {"items": items}


@router.put(DESIGN + "/draft")
def draft(body: DesignInput, db: DB, user: Principal):
    row = _current(db, user.merchant)
    _edit(row, body)
    return _save(db, row)


@router.post(DESIGN + "/publish")
def publish(db: DB, user: Principal, body: DesignInput | None = None):
    row = _current(db, user.merchant)
    if body is not None:
        _edit(row, body)
    row.published_schema = deepcopy(row.draft_schema)
    row.published_meta = {"shop_name": row.shop_name, "theme": deepcopy(row.theme), "miniapp": deepcopy(row.miniapp)}
    row.version += 1
    row.published_at = stamp()
    return _save(db, row)


@router.post(DESIGN + "/rollback")
def rollback(db: DB, user: Principal):
    row = _current(db, user.merchant)
    if not row.published_schema:
        fail(40001, "暂无已发布的店铺装修")
    row.draft_schema = deepcopy(row.published_schema)
    return _save(db, row)


@router.get(DESIGN + "/miniapp-package.zip", response_class=StreamingResponse)
def package(db: DB, user: Principal):
    row = _current(db, user.merchant)
    _check_saved_tabs(row)
    name = f"laike-miniapp-merchant-{row.merchant_id}.zip"
    stream = miniapp_zip(MINIAPP_ROOT, row.merchant_id, row.shop_name, row.miniapp, row.theme)
    return StreamingResponse(stream, media_type="application/zip", headers={
        "Content-Disposition": f'attachment; filename="{name}"', "Cache-Control": "private, no-store"})


def _reviews(schema):
    for block in schema.get("components", []):
        if block.get("type") != "reviews" or block.get("visible") is False:
            continue
        items = block.get("props", {}).get("items")
        if not isinstance(items, list):
            continue
        for review in items:
            if (isinstance(review, dict) and type(review.get("rating")) in (float, int)
                    and 4 <= review["rating"] <= 5 and isinstance(review.get("user"), str)
                    and isinstance(review.get("content"), str) and review["content"].strip()):
                yield {k: review[k] for k in ("user", "content", "rating")}


def _open_forms(forms):
    for form in forms:
        slots = {day: [slot for slot in rows if slot["remaining"]] for day, rows in form["slots_by_date"].items()}
        days = [day for day in form["available_dates"] if slots[day]]
        if days:
            yield {**form, "available_dates": days, "booking_date": days[0], "time_slots": slots[days[0]],
                   "slots_by_date": {day: slots[day] for day in days}}


@router.get(PUBLIC)
def storefront(db: DB, merchant_id: int):
    # Reuse the existing check_app, active store, on-sale product and Beijing date filters.
    shop = group_buy.storefront(db, merchant_id)
    row = db.get(ShopDesign, merchant_id)
    if not row or not row.published_schema:
        row = _initial(db.get(Merchant, merchant_id))
    at = stamp()
    active = db.scalars(select(Campaign).filter_by(merchant_id=merchant_id, enabled=True).where(
        Campaign.start_at <= at, Campaign.end_at > at,
        Campaign.campaign_type.in_(("coupon", "flash_sale", "group_buying", "full_reduction", "points_item")),
    ).order_by(Campaign.id))
    coupons, campaigns = [], []
    for campaign in active:
        if campaign.campaign_type == "coupon" and campaign.config_json.get("stock") == 0:
            continue
        target = coupons if campaign.campaign_type == "coupon" else campaigns
        target.append(masked(fields(campaign)))
    return {
        "merchant_id": merchant_id, **row.published_meta, "schema": row.published_schema,
        "stores": shop["stores"], "products": shop["products"], "coupons": coupons, "campaigns": campaigns,
        "booking_forms": list(_open_forms(shop["booking_forms"])), "reviews": list(_reviews(row.published_schema)),
    }


@router.get(PUBLIC + "/products/{product_id}")
def product_detail(db: DB, merchant_id: int, product_id: int):
    check_app(db, db.get(Merchant, merchant_id), "group_buy")
    product = db.scalar(select(Product).filter_by(merchant_id=merchant_id, id=product_id, status="on_sale"))
    if not product:
        fail(40004)
    query = select(Store).filter_by(merchant_id=merchant_id, enabled=True)
    if product.applicable_store_ids:
        query = query.where(Store.id.in_(product.applicable_store_ids))
    stores = [fields(store) for store in db.scalars(query.order_by(Store.is_branch, Store.id))]
    if not stores:
        fail(40004)
    db.info["media_scene"] = (merchant_id, 0)
    return {"merchant_id": merchant_id, **fields(product), "stores": stores}
