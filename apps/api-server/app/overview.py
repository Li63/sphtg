"""各端工作台。消费趋势按商家流水记账时间计算，配额按开户分配值计算。"""
import os
from datetime import timedelta
from decimal import Decimal
from typing import Annotated, Literal

from fastapi import APIRouter, Depends
from sqlalchemy import func, select
from sqlalchemy.orm import Session

from .assets import stats
from .billing_queries import history_agent_id, trends
from .billing_models import MerchantLedger, Spec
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
    chart = _trend_data(db, [merchant.id], agent_id=history_agent_id(db, user))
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
