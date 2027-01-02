"""Merchant shop drafts, published snapshots and anonymous storefront reads."""
from copy import deepcopy
import os
import re
from pathlib import Path
from typing import Literal
from urllib.parse import urlsplit

from fastapi import APIRouter
import httpx
from fastapi.responses import Response, StreamingResponse
from pydantic import AliasChoices, BaseModel, ConfigDict, Field, StrictBool, ValidationError, field_validator, model_validator
from sqlalchemy import JSON, ForeignKey, select
from sqlalchemy.orm import Mapped, mapped_column

from . import assets, group_buy, platform_settings
from .commerce import Name, add, fields, masked
from .core import Base, BusinessError, Merchant, check_app, fail, stamp
from .group_buy_members import Campaign
from .group_buy_models import Product, Store
from .identity import DB, Principal
from .identity import demo_mode
from .shop_package import config_js, miniapp_zip
from .shop_presets import STYLES, TAB_BAR, default_preset, preset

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
    pagePath: Literal["pages/index/index", "pages/menu/menu", "pages/orders/orders", "pages/mine/mine"]
    text: Name


def _default_tabs():
    return [{"pagePath": f"pages/{item['target']}/{item['target']}", "text": item["label"]} for item in TAB_BAR]


class WechatPay(BaseModel):
    enabled: StrictBool = False
    mchid: str = Field(default="", max_length=128)
    cert_serial_no: str = Field(default="", max_length=256)
    api_v3_key: platform_settings.Secret = ""
    private_key: str | None = Field(default="", max_length=32768)


class MiniappInput(BaseModel):
    access_mode: Literal["platform_public", "merchant_own"] = "platform_public"
    app_id: str = Field(default="", max_length=128)
    app_secret: platform_settings.Secret = ""
    qr_code_url: platform_settings.ImageURL = ""
    logo_url: platform_settings.ImageURL = ""
    default_avatar_url: platform_settings.ImageURL = ""
    api_base_url: str = Field(default="", max_length=2048)
    nav_title: str = Field(default="", max_length=200)
    wechat_pay: WechatPay = Field(default_factory=WechatPay)
    tab_bar: list[TabItem] = Field(default_factory=_default_tabs, validate_default=True, min_length=2, max_length=4)
    tab_selected_color: str | None = Field(default=None, pattern=r"^#[a-fA-F0-9]{6}$")

    @field_validator("tab_bar", mode="wrap")
    @classmethod
    def validate_tabs(cls, value, handler):
        try:
            tabs = handler(value)
        except ValidationError:
            fail(40001, "底部导航须配置 2 至 4 个有效的小程序页面")
        if len({tab.pagePath for tab in tabs}) != len(tabs):
            fail(40001, "底部导航不能包含重复页面")
        return tabs

    @field_validator("api_base_url")
    @classmethod
    def api_url(cls, value):
        return platform_settings.api_url(value) if value else ""


class LayoutTab(BaseModel):
    target: Literal["index", "menu", "orders", "mine"]
    label: Name


class Layout(BaseModel):
    model_config = ConfigDict(extra="allow")
    components: list[dict] = Field(max_length=100)
    tab_bar: list[LayoutTab | TabItem] = Field(default_factory=list, min_length=2, max_length=4)

    @field_validator("tab_bar")
    @classmethod
    def unique_tabs(cls, tabs):
        targets = {tab.target if isinstance(tab, LayoutTab) else tab.pagePath.split("/")[1] for tab in tabs}
        if len(targets) != len(tabs):
            fail(40001, "底部导航不能包含重复页面")
        return tabs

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


def _legacy_tabs(values, *, layout=False):
    tabs = values.get("tab_bar")
    if isinstance(tabs, list) and any(
        isinstance(tab, dict) and (tab.get("pagePath") in ("pages/booking/booking", "pages/member/member")
                                   or tab.get("target") in ("booking", "member")) for tab in tabs
    ):
        return {**values, "tab_bar": deepcopy(TAB_BAR) if layout else _default_tabs()}
    return values


def _upgrade_miniapp(saved):
    saved = _legacy_tabs(saved)
    for key in ("qr_code_url", "logo_url", "default_avatar_url"):
        url = saved.get(key)
        if isinstance(url, str) and url.startswith("/media/") and ("?" in url or "#" in url):
            saved = {**saved, key: urlsplit(url).path}
    if "access_mode" not in saved:
        # v3/v4 persisted localhost even when the merchant never supplied an override.
        saved = {**saved, "access_mode": "merchant_own" if saved.get("app_id") else "platform_public"}
        if saved.get("api_base_url") == platform_settings.DEFAULT_API:
            saved["api_base_url"] = ""
    return saved


def _current(db, merchant):
    row = db.get(ShopDesign, merchant.id) or add(db, _initial(merchant))
    row.miniapp = _upgrade_miniapp(row.miniapp)
    row.draft_schema = _legacy_tabs(row.draft_schema, layout=True)
    row.published_schema = _legacy_tabs(row.published_schema, layout=True)
    return row


def _miniapp_view(db, merchant_id, saved, theme, *, public=False):
    platform = platform_settings.defaults(db, merchant_id)
    common = platform["public_miniapp"]
    values = {**MiniappInput().model_dump(), **_upgrade_miniapp(saved)}
    # Explicit allowlist shared by customer reads and both download paths.
    view = {name: values[name] for name in ("access_mode", "app_id", "qr_code_url", "logo_url",
                                           "default_avatar_url", "nav_title")}
    try:
        view["tab_bar"] = [tab.model_dump() for tab in MiniappInput(tab_bar=values["tab_bar"]).tab_bar]
    except BusinessError:
        # Keep old invalid drafts readable. Publishing and exporting still require a valid saved list.
        view["tab_bar"] = _default_tabs()
    view["api_base_url"] = values["api_base_url"] or platform["api_base_url"]
    view["tab_selected_color"] = values["tab_selected_color"] or theme.get("primary_color") or "#c62d33"
    if public:
        view["public_entry_path"] = common["entry_path"]
        if view["access_mode"] == "platform_public":
            view["app_id"] = common["app_id"]
            view["qr_code_url"] = common["qr_code_url"] or view["qr_code_url"]
        return view

    pay = {**WechatPay().model_dump(), **(saved.get("wechat_pay") or {})}
    view["app_secret_masked"] = platform_settings.mask(values["app_secret"])
    view["wechat_pay"] = {
        "enabled": pay["enabled"], "mchid": pay["mchid"], "cert_serial_no": pay["cert_serial_no"],
        "api_v3_key_masked": platform_settings.mask(pay["api_v3_key"]),
        "private_key_masked": "****" if pay["private_key"] else "",
    }
    return view


def _config(db, row):
    result = {key: getattr(row, key) for key in ("merchant_id", "shop_name", "theme",
              "draft_schema", "published_schema", "version", "published_at")}
    result["miniapp"] = _miniapp_view(db, row.merchant_id, row.miniapp, row.theme)
    return result


def _edit(db, row, body):
    if body.shop_name is not None:
        row.shop_name = body.shop_name
    if body.theme is not None:
        row.theme = {**row.theme, **body.theme}
    if body.miniapp is not None:
        patch = body.miniapp.model_dump(exclude_unset=True, exclude_none=True)
        platform_settings.merge_secret(patch, "app_secret")
        if "wechat_pay" in patch:
            pay = patch["wechat_pay"]
            for key in ("api_v3_key", "private_key"):
                platform_settings.merge_secret(pay, key)
            patch["wechat_pay"] = {**(row.miniapp.get("wechat_pay") or {}), **pay}
        if patch.get("app_id") and "access_mode" not in patch:
            # Old clients supplied only their own app_id, before access_mode existed.
            patch["access_mode"] = "merchant_own"
        if "api_base_url" in patch and not row.miniapp.get("api_base_url"):
            if patch["api_base_url"] == platform_settings.defaults(db, row.merchant_id)["api_base_url"]:
                patch["api_base_url"] = ""  # A form round-trip must not pin an inherited URL.
        row.miniapp = {**row.miniapp, **patch}
    if body.draft_schema is not None:
        row.draft_schema = body.draft_schema.model_dump(exclude_unset=True)


def _check_saved_tabs(row):
    # A publish without a request body can reuse drafts saved before page validation.
    if "tab_bar" in row.miniapp:
        MiniappInput(tab_bar=row.miniapp["tab_bar"])
    if "tab_bar" in row.draft_schema:
        try:
            Layout(components=[], tab_bar=row.draft_schema["tab_bar"])
        except ValidationError:
            fail(40001, "请检查底部导航配置")


def _save(db, row):
    _check_saved_tabs(row)
    # Retain images used by either version until both draft and published views release them.
    paths = set()
    for miniapp in (row.miniapp, row.published_meta.get("miniapp", {})):
        for key in ("qr_code_url", "logo_url", "default_avatar_url"):
            url = miniapp.get(key)
            if isinstance(url, str) and url.startswith("/media/"):
                paths.add(urlsplit(url).path)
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
            fail(40004, "店铺图片素材不存在")
        for image in images:
            assets.check_product_access(db, db.info["actor"], image.id)
            assets.reference(db, mid, image.id, "shop_design", mid)
    return _config(db, row)


@router.get(DESIGN + "/config")
def config(db: DB, user: Principal):
    return _config(db, _current(db, user.merchant))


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
    _edit(db, row, body)
    return _save(db, row)


@router.post(DESIGN + "/publish")
def publish(db: DB, user: Principal, body: DesignInput | None = None):
    row = _current(db, user.merchant)
    if body is not None:
        _edit(db, row, body)
    row.published_schema = deepcopy(row.draft_schema)
    # A published snapshot needs neither WeChat credentials nor the current platform defaults.
    miniapp = {key: deepcopy(value) for key, value in row.miniapp.items() if key not in ("app_secret", "wechat_pay")}
    row.published_meta = {"shop_name": row.shop_name, "theme": deepcopy(row.theme), "miniapp": miniapp}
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


class MiniappVerifyInput(BaseModel):
    app_id: str | None = Field(default=None, max_length=128)
    app_secret: str | None = Field(default=None, max_length=4096, repr=False)


@router.post(DESIGN + "/miniapp/verify")
def verify_miniapp(db: DB, user: Principal, body: MiniappVerifyInput | None = None):
    check_app(db, user.merchant, "group_buy")
    row = _current(db, user.merchant)
    body = body or MiniappVerifyInput()
    app_id = (body.app_id if body.app_id is not None else row.miniapp.get("app_id", "")).strip()
    secret = body.app_secret if body.app_secret else row.miniapp.get("app_secret", "")
    if not re.fullmatch(r"wx[0-9a-fA-F]{16}", app_id):
        fail(40001, "AppID 格式不正确，应为 wx 加 16 位字母数字标识")
    if not secret or not secret.strip() or "*" in secret:
        fail(40001, "请填写有效的小程序密钥，或先保存小程序配置")
    result = {"valid": True, "verified": False, "miniapp_path": f"pages/index/index?merchant_id={user.merchant_id}"}
    if demo_mode() or os.getenv("LAIKE_OFFLINE", "0").lower() in {"1", "true", "yes", "on"}:
        return {**result, "mode": "offline", "message": "演示/离线模式：配置格式校验通过，尚未向微信验证凭据。正式上线请在线测试联通。"}
    try:
        response = httpx.post("https://api.weixin.qq.com/cgi-bin/stable_token", json={
            "grant_type": "client_credential", "appid": app_id, "secret": secret, "force_refresh": False,
        }, timeout=10, follow_redirects=False)
        response.raise_for_status()
        payload = response.json()
    except (httpx.HTTPError, ValueError):
        fail(40001, "微信联通校验暂时失败，请检查网络后重试")
    if not isinstance(payload, dict) or payload.get("errcode") or not payload.get("access_token"):
        fail(40001, "微信拒绝了联通校验，请核对 AppID、密钥与服务器 IP 白名单")
    return {**result, "verified": True, "mode": "online", "message": "微信联通成功，凭据有效。可同步店铺装修。"}


@router.get(DESIGN + "/miniapp-package.zip", response_class=StreamingResponse)
def package(db: DB, user: Principal):
    row = _current(db, user.merchant)
    _check_saved_tabs(row)
    name = f"laike-miniapp-merchant-{row.merchant_id}.zip"
    miniapp = _miniapp_view(db, row.merchant_id, row.miniapp, row.theme, public=True)
    stream = miniapp_zip(MINIAPP_ROOT, row.merchant_id, row.shop_name, miniapp, row.theme)
    return StreamingResponse(stream, media_type="application/zip", headers={
        "Content-Disposition": f'attachment; filename="{name}"', "Cache-Control": "private, no-store"})


@router.get(DESIGN + "/config-js", response_class=Response)
def download_config(db: DB, user: Principal):
    row = _current(db, user.merchant)
    _check_saved_tabs(row)
    miniapp = _miniapp_view(db, row.merchant_id, row.miniapp, row.theme, public=True)
    return Response(config_js(row.merchant_id, row.shop_name, miniapp), media_type="text/javascript", headers={
        "Content-Disposition": 'attachment; filename="config.js"', "Cache-Control": "private, no-store"})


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
    meta = row.published_meta
    levels = ("id", "name", "required_growth", "discount_rate", "perks_desc")
    return {
        "merchant_id": merchant_id, "shop_name": meta["shop_name"], "theme": meta["theme"],
        "miniapp": _miniapp_view(db, merchant_id, meta.get("miniapp", {}), meta["theme"], public=True),
        "schema": _legacy_tabs(row.published_schema, layout=True),
        "categories": [{k: item[k] for k in ("id", "name", "sort_order")} for item in shop["categories"]],
        "member_levels": [{k: level[k] for k in levels} for level in shop["member_levels"]],
        "points_items": shop["points_items"], "recharge_packages": shop["recharge_packages"], "payment_mode": "mock",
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
