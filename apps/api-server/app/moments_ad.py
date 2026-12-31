"""Moments campaigns keep their cash budgets separate from metered WeChat previews."""
from typing import Literal
from uuid import uuid4

from fastapi import APIRouter
from pydantic import AliasChoices, Field
from sqlalchemy import JSON, ForeignKey, inspect, select, text
from sqlalchemy.orm import Mapped, mapped_column

from . import assets, billing, creative_media
from .core import Base, fail, money
from .creative_jobs import get_asset
from .crm import marketing_list, withdrawn_phones
from .map_phones import split_phones
from .merchant_settings import DEFAULT_APPROVAL_FEN, MerchantSettings
from .offline import (
    DB, Identifier, Input, Name, Owned, PositiveFen, Principal, add, owned, safe_link, scoped, view,
)

router = APIRouter(prefix="/api/v1/merchant/moments-ad", tags=["朋友圈广告"])


class AdAccount(Owned, Base):
    __tablename__ = "moments_accounts"
    auth_type: Mapped[str]
    remark: Mapped[str]
    status: Mapped[str] = mapped_column(default="demo_authorized")


class WechatApp(Owned, Base):
    __tablename__ = "moments_wechat_apps"
    account_id: Mapped[int | None] = mapped_column(ForeignKey("moments_accounts.id"))
    name: Mapped[str]
    app_id: Mapped[str]


class Audience(Owned, Base):
    __tablename__ = "moments_audiences"
    name: Mapped[str]
    region: Mapped[str]
    tencent_audience_id: Mapped[str] = mapped_column(unique=True, default=lambda: "TX_AUD_" + uuid4().hex[:16])
    excluded_opt_out_count: Mapped[int]
    count: Mapped[int] = mapped_column(default=0)
    filtered_phones: Mapped[list | None] = mapped_column(JSON)
    valid_mobile_count: Mapped[int] = mapped_column(default=0)
    source_pack_id: Mapped[int | None] = mapped_column(ForeignKey("map_packs.id"))
    user_id_type: Mapped[str] = mapped_column(default="")


def migrate(db):
    existing = {column["name"] for column in inspect(db.connection()).get_columns("moments_audiences")}
    for name, ddl in (("valid_mobile_count", "INTEGER NOT NULL DEFAULT 0"),
                      ("source_pack_id", "INTEGER REFERENCES map_packs(id)"),
                      ("user_id_type", "VARCHAR NOT NULL DEFAULT ''")):
        if name not in existing:
            db.execute(text(f"ALTER TABLE moments_audiences ADD COLUMN {name} {ddl}"))
    if "valid_mobile_count" not in existing:
        for row in db.scalars(select(Audience)):
            if row.filtered_phones is None:
                row.excluded_opt_out_count = 0
            else:
                row.valid_mobile_count = len(split_phones(row.filtered_phones)[0])


class Campaign(Owned, Base):
    __tablename__ = "moments_campaigns"
    name: Mapped[str]
    account_id: Mapped[int | None] = mapped_column(ForeignKey("moments_accounts.id"))
    wechat_app_id: Mapped[int | None] = mapped_column(ForeignKey("moments_wechat_apps.id"))
    objective: Mapped[str]
    audience_id: Mapped[int] = mapped_column(ForeignKey("moments_audiences.id"))
    bid_mode: Mapped[str]
    bid_fen: Mapped[int]
    schedule: Mapped[str]


class Ad(Owned, Base):
    __tablename__ = "moments_ads"
    campaign_id: Mapped[int | None] = mapped_column(ForeignKey("moments_campaigns.id"))
    asset_id: Mapped[int | None] = mapped_column(ForeignKey("assets.id"))
    title: Mapped[str]
    landing_page: Mapped[str]
    ad_copy: Mapped[str]
    budget_fen: Mapped[int]
    status: Mapped[str]
    remark: Mapped[str] = mapped_column(default="")


class Execution(Owned, Base):
    __tablename__ = "moments_executions"
    ad_id: Mapped[int] = mapped_column(ForeignKey("moments_ads.id"), unique=True)
    status: Mapped[str]
    impressions: Mapped[int] = mapped_column(default=0)
    clicks: Mapped[int] = mapped_column(default=0)
    spend_fen: Mapped[int] = mapped_column(default=0)


class AccountInput(Input):
    auth_type: Literal["wechat", "qq"]
    remark: Name


class WechatInput(Input):
    name: Name = Field(validation_alias=AliasChoices("name", "app_name"))
    app_id: Name = Field(validation_alias=AliasChoices("app_id", "appid"))
    account_id: Identifier | None = None


class AudienceInput(Input):
    name: Name
    region: str = ""
    count: int = Field(default=0, strict=True, ge=0, le=2_147_483_647)
    phones: list[str] | None = Field(default=None, max_length=100000)


class CampaignInput(Input):
    name: Name = "同城推广"
    account_id: Identifier | None = None
    wechat_app_id: Identifier | None = None
    objective: Name = Field(validation_alias=AliasChoices("objective", "goal"))
    audience_id: Identifier
    bid_mode: Name = Field(validation_alias=AliasChoices("bid_mode", "bid_type"))
    bid_fen: PositiveFen
    schedule: Name = "全天"


class AdInput(Input):
    campaign_id: Identifier | None = None
    asset_id: Identifier | None = None
    title: Name
    landing_page: str = Field(min_length=1, max_length=2048)
    ad_copy: str = Field(min_length=1)
    budget_fen: PositiveFen


class ReviewInput(Input):
    remark: str = Field(default="", max_length=500)


def _rows(db, model, mid):
    return [view(row) for row in db.scalars(scoped(model, mid))]


@router.get("/accounts")
def accounts(db: DB, user: Principal):
    return _rows(db, AdAccount, user.merchant_id)


@router.post("/accounts")
def create_account(body: AccountInput, db: DB, user: Principal):
    return view(add(db, AdAccount, user.merchant_id, **body.model_dump()))


@router.get("/wechat-apps")
def wechat_apps(db: DB, user: Principal):
    return _rows(db, WechatApp, user.merchant_id)


@router.post("/wechat-apps")
def create_wechat_app(body: WechatInput, db: DB, user: Principal):
    if body.account_id:
        owned(db, AdAccount, user.merchant_id, body.account_id)
    return view(add(db, WechatApp, user.merchant_id, **body.model_dump()))


@router.get("/audiences")
def audiences(db: DB, user: Principal):
    # Suppress numbers withdrawn since import, including those in older, unnormalized lists.
    withdrawn = withdrawn_phones(db, user.merchant_id)
    return [{**view(row), **_summary(row.filtered_phones, row.count, withdrawn, row.excluded_opt_out_count)}
            for row in db.scalars(scoped(Audience, user.merchant_id))]


def _summary(phones, count, withdrawn, excluded=0):
    if phones is None:
        # A reported total alone gives no evidence that even one withdrawn number was included.
        return {"filtered_phones": None, "count": count, "valid_mobile_count": 0, "excluded_opt_out_count": 0}
    result = marketing_list(split_phones(phones)[0], count, withdrawn, excluded)
    return {**result, "valid_mobile_count": result["count"]}


def save_audience(db, mid, name, region, summary, source_pack_id=None):
    return view(add(db, Audience, mid, name=name, region=region, source_pack_id=source_pack_id,
                    user_id_type="SHA256_MOBILE_PHONE" if summary["filtered_phones"] is not None else "",
                    **summary))


@router.post("/audiences")
def create_audience(body: AudienceInput, db: DB, user: Principal):
    summary = _summary(body.phones, body.count, withdrawn_phones(db, user.merchant_id))
    return save_audience(db, user.merchant_id, body.name, body.region, summary)


@router.get("/campaigns")
def campaigns(db: DB, user: Principal):
    return _rows(db, Campaign, user.merchant_id)


@router.post("/campaigns")
def create_campaign(body: CampaignInput, db: DB, user: Principal):
    mid = user.merchant_id
    owned(db, Audience, mid, body.audience_id)
    if body.account_id:
        owned(db, AdAccount, mid, body.account_id)
    if body.wechat_app_id:
        app = owned(db, WechatApp, mid, body.wechat_app_id)
        if body.account_id and app.account_id and app.account_id != body.account_id:
            fail(40001, "微信应用与所选广告账户不匹配")
    return view(add(db, Campaign, mid, **body.model_dump()))


def _submit(db, mid, body):
    settings = db.get(MerchantSettings, mid)
    threshold = settings.approval_threshold_fen if settings else DEFAULT_APPROVAL_FEN
    status = "pending_approval" if body.budget_fen > threshold else "approved"
    ad = add(db, Ad, mid, **body.model_dump(), status=status)
    execution = add(db, Execution, mid, ad_id=ad.id, status="queued" if status == "approved" else status)
    return ad, execution


@router.get("/ads")
def ads(db: DB, user: Principal):
    return _rows(db, Ad, user.merchant_id)


@router.post("/ads")
def create_ad(body: AdInput, db: DB, user: Principal):
    mid = user.merchant_id
    safe_link(body.landing_page)
    if body.campaign_id:
        owned(db, Campaign, mid, body.campaign_id)
    if body.asset_id:
        get_asset(db, user, body.asset_id, "image")
    ad, _ = _submit(db, mid, body)
    if ad.asset_id:
        assets.reference(db, mid, ad.asset_id, "moments_ad", ad.id)
    return view(ad)


def _review(db, user, ad_id, body, approved):
    user.require_permission("approve")
    mid = user.merchant_id
    ad = owned(db, Ad, mid, ad_id)
    if ad.status != "pending_approval":
        fail(40001, "仅待审批广告可进行预算复核")
    ad.status = "approved" if approved else "rejected"
    ad.remark = body.remark if body else ""
    execution = db.scalar(scoped(Execution, mid, ad_id=ad.id))
    execution.status = "queued" if approved else "rejected"
    return view(ad)


@router.post("/ads/{id}/approve")
def approve(id: int, db: DB, user: Principal, body: ReviewInput | None = None):
    return _review(db, user, id, body, True)


@router.post("/ads/{id}/reject")
def reject(id: int, db: DB, user: Principal, body: ReviewInput | None = None):
    return _review(db, user, id, body, False)


@router.post("/ads/{id}/preview-wechat")
def preview_wechat(id: int, db: DB, user: Principal):
    ad = owned(db, Ad, user.merchant_id, id)
    spec = db.scalar(select(billing.Spec).filter_by(app_code="moments_ad", service_type="preview_wechat",
                                                  spec_key="preview_wechat"))
    if spec is None:
        fail(20005)
    task = billing.start_task(db, user.merchant, spec, scene_id=ad.id)
    if task.status == "pending":
        # One local proof and its charge commit atomically. No media buy is placed here.
        refs = [assets.asset_path(get_asset(db, user, ad.asset_id, "image"))] if ad.asset_id else []
        _, kind, data = creative_media.poster(ad.title, ad.ad_copy, 1, refs)
        assets.reserve(db, user.merchant, len(data))
        preview = assets.stage_asset(user.merchant_id, "朋友圈广告微信预览.png", kind, data, None)
        assets.register_asset(db, user.merchant, preview, reserved=True)
        assets.reference(db, user.merchant_id, preview.id, "moments_preview", task.task_id)
        task.title = "微信预览 · " + ad.title
        billing.finish_task(db, task, [{"ad_id": ad.id, "asset_id": preview.id, "url": preview.url}])
    return {"ad_id": ad.id, "preview_url": task.outputs[0]["url"],
            "charged_points": money(task.charged_points), "task_id": task.task_id}


@router.get("/executions")
def executions(db: DB, user: Principal):
    query = (select(Execution, Ad.title).join(Ad, Ad.id == Execution.ad_id)
             .where(Execution.merchant_id == user.merchant_id, Ad.merchant_id == user.merchant_id)
             .order_by(Execution.id.desc()))
    return [{**view(row), "ad_title": title} for row, title in db.execute(query)]


def seed(db, merchant):
    mid = merchant.id
    if db.scalar(scoped(AdAccount, mid).limit(1)):
        return
    coffee = merchant.user.username == "coffee_direct"
    account = add(db, AdAccount, mid, auth_type="wechat", remark=merchant.name + "主账户")
    add(db, AdAccount, mid, auth_type="qq", remark="同城活动账户")
    app = add(db, WechatApp, mid, account_id=account.id, name="到店预约", app_id=f"wx_demo_{mid}")
    audience = add(db, Audience, mid, name="商圈通勤人群" if coffee else "同城装修人群", region="太原市",
                   excluded_opt_out_count=0)
    campaign = add(db, Campaign, mid, account_id=account.id, wechat_app_id=app.id, audience_id=audience.id,
                   name="周末到店专场", objective="到店预约", bid_mode="cpc", bid_fen=150, schedule="08:00-20:00")
    _, execution = _submit(db, mid, AdInput(
        campaign_id=campaign.id, title="早安手冲体验" if coffee else "隔音窗现场体验",
        ad_copy="到店选豆，体验手冲" if coffee else "预约展厅体验，免费测量设计",
        landing_page=f"/c/group-buy/{mid}", budget_fen=60_000))
    execution.status, execution.impressions, execution.clicks, execution.spend_fen = "running", 8130, 327, 18_650
    _submit(db, mid, AdInput(
        campaign_id=campaign.id, title="双人下午茶" if coffee else "全屋换窗预约",
        ad_copy="周末双人套餐限量预约" if coffee else "预约上门，定制全屋门窗方案",
        landing_page=f"/c/group-buy/{mid}", budget_fen=150_000))
