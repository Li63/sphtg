"""各端工作台。消费趋势按商家流水记账时间计算，配额按开户分配值计算。"""
import os
from datetime import timedelta
from decimal import Decimal
from typing import Annotated, Literal

from fastapi import APIRouter, Depends
from sqlalchemy import func, select
from sqlalchemy.orm import Session

from .assets import Asset, Reference, history_products, stats
from .billing_queries import history_agent_id, trends
from .billing_models import MerchantLedger, Spec, Task
from .group_buy_content import Poi
from .group_buy_models import Product
from .group_buy_sales import summaries
from .matrix_models import Account, PublishRecord
from .shop_design import ShopDesign
from .core import (
    MB, Actor, Agent, App, Merchant, User, actor, beijing, money, now, page as paginate, parse_points, session,
)

router = APIRouter(prefix="/api/v1")
DB = Annotated[Session, Depends(session)]
Identity = Annotated[Actor, Depends(actor)]


def _reminders(db, agent_id=None):
    columns = (Merchant.id, Merchant.name, User.username, Merchant.credit_balance, Merchant.expires_at)
    stmt = select(*columns).join(User, User.id == Merchant.user_id).where(Merchant.status == "active")
    if agent_id is not None:
        stmt = stmt.where(Merchant.agent_id == agent_id)
    start = now()
    end = start + timedelta(days=7)
    threshold = parse_points(os.getenv("LAIKE_LOW_CREDIT_POINTS", "100.00"))
    expiring = []
    low = []
    for row in db.execute(stmt.order_by(Merchant.expires_at, Merchant.id)):
        item = {"id": row.id, "name": row.name, "username": row.username,
                "credit_balance": money(row.credit_balance), "expires_at": row.expires_at}
        if start < beijing(row.expires_at) <= end:
            expiring.append(item)
        if row.credit_balance < threshold:
            low.append(item)
    return {"expiring_soon_merchants": expiring, "low_credit_merchants": low,
            "low_credit_threshold": money(threshold)}


def _trend_data(db, merchant_ids, *, agent_id=None):
    month = trends(db, merchant_ids, 30, agent_id=agent_id)
    return {"trend_7d": month[-7:], "trend_30d": month}


@router.get("/admin/overview")
def platform(db: DB, user: Identity):
    agents = dict(db.execute(select(Agent.agent_type, func.count()).group_by(Agent.agent_type)).all())
    merchants = dict(db.execute(select(Merchant.owner_type, func.count()).group_by(Merchant.owner_type)).all())
    direct = merchants.get("direct", 0)
    total = sum(merchants.values())
    # 限定为任务流水，避免充值、调账、代理入账或冲回被重复计入平台消耗。
    rows = select(MerchantLedger.scene, MerchantLedger.delta_points).where(
        MerchantLedger.scene.in_(("charge", "refund"))
    )
    charged = refunded = Decimal(0)
    for scene, delta in db.execute(rows.execution_options(yield_per=1000)):
        if scene == "charge":
            charged -= delta
        else:
            refunded += delta
    unpriced = db.scalar(select(func.count()).select_from(Spec).where(Spec.status == "unpriced"))
    return {
        "agent_count": sum(agents.values()), "normal_agent_count": agents.get("normal", 0),
        "oem_agent_count": agents.get("oem", 0), "merchant_count": total,
        "direct_merchant_count": direct, "agent_merchant_count": total - direct,
        "total_charged_points": money(charged), "total_refunded_points": money(refunded),
        "total_net_points": money(charged - refunded), "unpriced_spec_count": unpriced,
        **_trend_data(db, None), **_reminders(db),
    }


@router.get("/agent/overview")
def agent_overview(db: DB, user: Identity):
    agent = user.agent
    stmt = select(Merchant.id, Merchant.storage_limit_mb).where(Merchant.agent_id == agent.id)
    merchants = db.execute(stmt).all()
    allocated = sum(row.storage_limit_mb for row in merchants)
    return {
        "credit_balance": money(agent.credit_balance), "max_merchants": agent.max_merchants,
        "used_merchants": len(merchants), "remaining_merchants": agent.max_merchants - len(merchants),
        "total_storage_mb": agent.total_storage_mb, "allocated_storage_mb": allocated,
        "remaining_storage_mb": agent.total_storage_mb - allocated,
        "max_single_merchant_storage_mb": agent.max_single_merchant_storage_mb,
        "allowed_app_codes": agent.allowed_app_codes, **_reminders(db, agent.id),
        **_trend_data(db, None, agent_id=agent.id),
    }


ONBOARDING = [
    {"step": 1, "title": "完善资料", "module": "workspace"},
    {"step": 2, "title": "准备素材", "module": "assets"},
    {"step": 3, "title": "选择已授权应用", "module": "apps"},
    {"step": 4, "title": "跟踪任务与退回", "module": "tasks"},
]


def _boss_dashboard(db, user, agent_id, counts, codes=()):
    merchant = user.merchant
    mid = merchant.id
    today = now().date()

    def history(model):
        scope = [model.merchant_id == mid]
        if agent_id is not None:
            scope.append(model.agent_id == agent_id)
        return scope

    # Use the booking date of each charge/refund, including refunds for older tasks.
    month = ((MerchantLedger.created_at >= today.replace(day=1).isoformat()) &
             (MerchantLedger.created_at < (today + timedelta(days=1)).isoformat()))
    ledger = select(
        MerchantLedger.scene, func.sum(MerchantLedger.delta_points),
        func.sum(MerchantLedger.delta_points).filter(month),
    ).where(*history(MerchantLedger), MerchantLedger.scene.in_(("charge", "refund"))).group_by(MerchantLedger.scene)
    charged = refunded = month_net = Decimal(0)
    for scene, delta, monthly in db.execute(ledger):
        if scene == "charge":
            charged = -delta
        else:
            refunded = delta
        month_net -= monthly or 0

    def totals(model, condition, *filters):
        return db.execute(select(func.count(model.id), func.count(model.id).filter(condition)).where(
            model.merchant_id == mid, *filters)).one()

    accounts, ready = totals(Account, (Account.cookie_status == "saved") & (Account.cookie_blob != ""),
                             Account.status == "active")
    # The current dispatcher is a simulator. A successful run has no platform receipt.
    publishes, demos, queued = db.execute(select(
        func.count(PublishRecord.id),
        func.count(PublishRecord.id).filter(PublishRecord.status == "success"),
        func.count(PublishRecord.id).filter(PublishRecord.status == "queued_browser_rpa"),
    ).where(*history(PublishRecord))).one()
    products, on_sale = totals(Product, Product.status == "on_sale")
    pois, enabled_pois = totals(Poi, Poi.enabled)
    orders = summaries(db, mid).values()
    version = db.scalar(select(ShopDesign.version).where(ShopDesign.merchant_id == mid)) or 0
    # A seeded avatar video is a production input, not a finished post.
    avatars = select(Reference.asset_id).filter_by(merchant_id=mid, kind="digital_human_avatar")
    content = select(Asset.id).where(Asset.merchant_id == mid, Asset.media_type.in_(("image", "video")),
                                     Asset.id.not_in(avatars))
    hidden = history_products(db, user)
    if hidden is not None:
        content = content.where(Asset.id.not_in(hidden))
    has_content = db.scalar(content.limit(1)) is not None
    content_path = ("shop-review" if "shop_review" in codes else
                    "short-drama" if "short_drama" in codes else
                    "video-gen" if ("matrix" in codes or "group_buy" in codes) else
                    "ecom-detail" if "ecom_detail" in codes else "assets")
    # v1 is created on the first shop settings GET, before a merchant publishes anything.
    checklist = [
        ("shop_design", "搭建并发布团购小程序", version > 1,
         f"已发布 v{version}" if version > 1 else "待发布", "shop-design"),
        ("group_buy_products", "上架团购套餐与 POI 挂载", on_sale > 0 and enabled_pois > 0,
         f"{on_sale} 个在售套餐 · {enabled_pois} 个已启用 POI", "group-buy"),
        ("content_assets", "生成爆款图文或短视频素材", has_content,
         f"素材库 {sum(counts.values())} 个文件", content_path),
        ("matrix_accounts", "绑定自媒体账号与登录态", ready > 0,
         f"已绑 {accounts} 个账号 · {ready} 个已保存登录态", "matrix"),
        ("quick_publish", "演练一键发布", demos > 0, f"模拟完成 {demos} 次 · 排队 {queued} 次，均未外发", "matrix"),
    ]
    tasks = select(Task.task_id, Task.app_code, Task.title, Task.status, Task.charged_points, Task.created_at).where(
        *history(Task)).order_by(Task.created_at.desc(), Task.task_id).limit(5)
    recent = select(PublishRecord).where(*history(PublishRecord)).order_by(
        PublishRecord.created_at.desc(), PublishRecord.id.desc()).limit(5)
    recent_publishes = []
    for record in db.scalars(recent):
        payload = record.payload_json
        recent_publishes.append({
            "id": record.id, "platform": payload.get("platform", ""),
            "account_name": payload.get("account_name") or payload.get("account_nickname") or payload.get("nickname", ""),
            "title": payload.get("title") or payload.get("item_title", ""),
            "status": record.status, "provider": "mock", "created_at": record.created_at,
        })
    capacity = merchant.storage_limit_mb * MB
    return {
        "total_charged_points": money(charged), "total_refunded_points": money(refunded),
        "total_net_points": money(charged - refunded), "month_net_points": money(month_net),
        "days_remaining": max(0, (beijing(merchant.expires_at).date() - today).days),
        "storage_usage_pct": round(100 * merchant.used_bytes / capacity, 2) if capacity else 0,
        "matrix_account_count": accounts, "matrix_cookie_ready_count": ready, "matrix_publish_count": publishes,
        "matrix_demo_count": demos, "matrix_queued_count": queued,
        "group_buy_product_count": products, "group_buy_on_sale_product_count": on_sale,
        "group_buy_poi_count": pois, "group_buy_enabled_poi_count": enabled_pois,
        "group_buy_order_count": sum(row["order_count"] for row in orders),
        "group_buy_verified_count": sum(row["verified_count"] for row in orders),
        "recent_tasks": [{**row, "charged_points": money(row["charged_points"])} for row in db.execute(tasks).mappings()],
        "recent_publishes": recent_publishes,
        "action_checklist": [{"key": key, "title": title, "done": done, "metric": metric, "path": "/merchant/" + path}
                             for key, title, done, metric, path in checklist],
    }


@router.get("/merchant/workspace")
def workspace(db: DB, user: Identity, keyword: str = "", range: Literal["7d", "30d"] = "7d"):
    merchant = user.merchant
    codes = merchant.authorized_app_codes
    if merchant.agent_id is not None:
        allowed = db.get(Agent, merchant.agent_id).allowed_app_codes
        codes = [code for code in codes if code in allowed]
    apps = []
    term = keyword.strip().casefold()
    for app in db.scalars(select(App).where(App.app_code.in_(codes)).order_by(App.position)):
        if term in f"{app.display_name} {app.app_code} {app.description}".casefold():
            apps.append({"app_code": app.app_code, "display_name": app.display_name,
                         "billable": app.billable, "description": app.description})
    assets = stats(db, merchant.id)
    counts = {kind: value["count"] for kind, value in assets.items()}
    agent_id = history_agent_id(db, user)
    chart = _trend_data(db, [merchant.id], agent_id=agent_id)
    days = chart["trend_" + range]
    period = {
        "period_" + field: money(sum(Decimal(row[field]) for row in days))
        for field in ("charged_points", "refunded_points", "net_points")
    }
    resources = {
        "credit_balance": money(merchant.credit_balance), "expires_at": merchant.expires_at,
        "storage_limit_mb": merchant.storage_limit_mb, "storage_used_bytes": merchant.used_bytes,
        "storage_reserved_bytes": merchant.reserved_bytes,
        "storage_remaining_bytes": merchant.storage_limit_mb * MB - merchant.used_bytes - merchant.reserved_bytes,
    }
    return {
        "merchant": {"id": merchant.id, "name": merchant.name, "username": user.account.username,
                     "owner_type": merchant.owner_type, "agent_id": merchant.agent_id, **resources},
        **resources, **period, "authorized_apps": apps, "authorized_app_codes": codes,
        "onboarding_completed": merchant.onboarding_completed, "onboarding_steps": ONBOARDING,
        "asset_stats": assets, "asset_counts": counts, "asset_total_count": sum(counts.values()),
        "trends": {"7d": chart["trend_7d"], "30d": chart["trend_30d"]},
        "boss_dashboard": _boss_dashboard(db, user, agent_id, counts, codes),
    }


@router.post("/merchant/workspace/onboarding/complete")
def complete(user: Identity):
    user.merchant.onboarding_completed = True
    return {"onboarding_completed": True}


ARTICLES = [
    ("workspace", "工作台", "第一次登录，先核对哪些信息？",
     "核对商家名称、服务到期日、算力余额和剩余素材空间。\n在已授权应用中搜索项目名称。缺少入口时请联系服务商核对授权。"),
    ("assets", "素材中心", "上传素材与释放空间",
     "上传图片、视频、音频或文档前先核对可用空间。上传中的文件会预占空间。\n删除前查看引用列表，先处理关联的创作、混剪或发布记录。"),
    ("matrix", "短视频矩阵", "第一次发布短视频",
     "先绑定平台账号并分组，再上传原文件或生成视频。\n把成片加入发布素材，补齐标题、话题和适用平台。预览账号与素材的匹配结果后，再确认发布或排期。"),
    ("matrix", "短视频矩阵", "预览缺片或发布结果待核对",
     "检查账号授权、素材组、平台适用范围和是否允许重复使用。素材中心的原文件需要先加入发布素材。\n遇到待核对记录时，请先查平台发布结果，避免重复提交。"),
    ("live", "实景无人直播", "开播前测试声音和答复",
     "创建同类音频组成的话术组，将话术组或商品关联到场景。\n用测试台检查关键词和规避词。开启智能回复前补齐门店知识和兜底文案，再配对设备检查播放。"),
    ("tasks", "任务中心", "查看进度、产物与失败说明",
     "按任务编号查找原始任务，打开详情查看进度、产物和失败原因。\n已完成的任务也可能有部分退回，核账时请查看关联流水。"),
    ("finance", "财务中心", "按任务编号核对净消耗",
     "在财务中心查询任务编号并导出明细。原扣款减去累计退回等于该任务的净消耗。\n退回按实际到账日统计。跨日退款时，请把原扣款日和退款日都包含在查询范围内。"),
]


@router.get("/merchant/help/articles")
def articles(user: Identity, module: str = "", keyword: str = "", page: int = 1, page_size: int = 20):
    rows = []
    for ident, (code, category, title, content) in enumerate(ARTICLES, 1):
        if module and module not in (code, category):
            continue
        if keyword.strip().casefold() in f"{category} {title} {content}".casefold():
            rows.append({"id": ident, "module": code, "category": category, "title": title, "content": content})
    return paginate(rows, page, page_size)
