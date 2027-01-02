"""算力定价与记账入口。调用方负责整个业务请求的提交和回滚。"""
import os
from decimal import Decimal, ROUND_HALF_UP, localcontext
from typing import Annotated, Literal
from uuid import uuid4

from fastapi import APIRouter, Depends
from pydantic import BaseModel, ConfigDict, Field, StrictBool, StrictInt
from sqlalchemy import select
from sqlalchemy.orm import Session

from .live_studio.config import DEFAULT_VC_MODEL
from .billing_models import AgentLedger, MerchantLedger, PriceChange, PriceOverride, Settlement, Spec, Task
from .billing_queries import router as reports, task_data, task_for_merchant, trends
from .core import (
    IMAGE_GEN_APPS, IMAGE_GEN_GRANTS, VIDEO_GEN_GRANTS, Actor, Agent, App, Merchant, Project, User as Account,
    actor, check_app, fail, money,
    page as paginate, parse_points, project_config, session,
)

router = APIRouter()
router.include_router(reports)
DB = Annotated[Session, Depends(session)]
User = Annotated[Actor, Depends(actor)]
CENT = Decimal("0.01")
LIMIT = Decimal("9999999999999999.99")

# 多页图文按一次文案增强计费，与页数无关；保存与 PNG 导出不创建任务。
VIRAL_GRAPHIC_SPEC = "enhance"


def _rounded(value: Decimal) -> Decimal:
    if value > LIMIT:
        fail(40001, "算力超出可记账范围")
    return value.quantize(CENT, rounding=ROUND_HALF_UP)


def _override(db, agent_id, spec):
    if agent_id is not None:
        return db.get(PriceOverride, (agent_id, spec.id))


def quote(db: Session, agent_id: int | None, spec: Spec, quantity: int):
    if type(quantity) is not int or quantity <= 0 or quantity > 2_147_483_647:
        fail(40001, "请输入正整数计费数量")
    base = spec.base_price_points
    if spec.status != "active" or base is None or base <= 0:
        fail(20005)
    rule = _override(db, agent_id, spec)
    percent = rule.markup_pct if rule and rule.pricing_mode == "markup_pct" else Decimal(0)
    # 对客户展示的两位单价就是扣费单价；先定单价，再按数量相乘。
    with localcontext() as ctx:
        ctx.prec = 48
        sale = _rounded(base * (1 + percent / 100))
        cost = _rounded(base * quantity)
        total = _rounded(sale * quantity)
    return {
        "base_unit_price": money(base), "sale_unit_price": money(sale), "base_total": money(cost),
        "sale_total": money(total), "estimated_commission": money(total - cost),
        "billing_unit": spec.billing_unit,
    }


def _operator(db):
    return getattr(db.info.get("actor"), "id", None)


def log_change(db: Session, agent_id: int | None, app_code: str, detail: dict):
    db.add(PriceChange(agent_id=agent_id, app_code=app_code, operator_id=_operator(db), detail=detail))


def _write(db, account, delta, scene, reason, *, task=None, business_id=None, merchant_id=None):
    before = account.credit_balance
    after = before + delta
    if after < 0:
        fail(20003)
    if after > LIMIT:
        fail(40001, "算力余额超出可记账范围")
    account.credit_balance = after
    if isinstance(account, Merchant):
        # 转归属不迁移历史任务，退回与原扣款、代理结算使用同一个归属快照。
        entry = MerchantLedger(merchant_id=account.id, agent_id=task.agent_id if task else account.agent_id)
    else:
        entry = AgentLedger(agent_id=account.id, merchant_id=task.merchant_id if task else merchant_id)
    entry.delta_points = delta
    entry.scene = scene
    entry.reason = reason
    entry.balance_before = before
    entry.balance_after = after
    entry.business_id = business_id or uuid4().hex
    entry.operator_id = _operator(db)
    if task:
        entry.task_id = task.task_id
        entry.app_code = task.app_code
    db.add(entry)
    db.flush()
    return entry


def _lock_balance(db, account):
    # 先同步本事务已有更改，再刷新锁定的余额，避免复用鉴权时读取的旧值。
    db.flush()
    db.refresh(account, attribute_names=["credit_balance"], with_for_update=True)


def _recover(db, agent):
    """代理已划出历史收益时先退给商家。以后代理入账时，按先后抵扣待冲回。"""
    db.flush()
    waiting = db.scalars(select(Settlement).where(
        Settlement.agent_id == agent.id, Settlement.status == "pending_clawback",
    ).order_by(Settlement.created_at, Settlement.task_id).with_for_update())
    for settlement in waiting:
        if not agent.credit_balance:
            break
        task = db.get(Task, settlement.task_id)
        amount = min(settlement.pending_clawback_points, agent.credit_balance)
        _write(db, agent, -amount, "clawback", "退回冲减代理收益", task=task)
        settlement.clawed_back_points += amount
        settlement.pending_clawback_points -= amount
        if not settlement.pending_clawback_points:
            settlement.status = "clawed_back"
    db.flush()


def start_task(db: Session, merchant: Merchant, spec: Spec, quantity: int = 1, scene_id: int | None = None, *, service_type: str | None = None, pricing_snapshot: dict | None = None):
    check_app(db, merchant, spec.app_code)
    _lock_balance(db, merchant)
    service_type = service_type or spec.service_type
    key = db.info.get("idempotency_key") or uuid4().hex
    previous = db.scalar(select(Task).where(
        Task.merchant_id == merchant.id, Task.service_type == service_type, Task.idempotency_key == key,
    ))
    if previous:
        if (previous.spec_id, previous.quantity, previous.scene_id) != (spec.id, quantity, scene_id):
            fail(40009, "同一幂等键已用于其他任务", {"task_id": previous.task_id})
        return previous
    pricing = pricing_snapshot if pricing_snapshot is not None else quote(db, merchant.agent_id, spec, quantity)
    charged = Decimal(pricing["sale_total"])
    if charged > merchant.credit_balance:
        fail(20003)
    source = "platform"
    if merchant.owner_type == "oem_agent" and service_type in {
        "image", "video", "script_gen", "comment_qa", "tts", "voice_clone",
        "enhance", "asr",  # 一键追爆使用自有百炼时，与现有在线创作按同一来源结算。
    }:
        config = project_config(db, merchant, spec.app_code)
        key_value = (config.get("api_key") or "").strip()
        if (config.get("service_source") == "oem_own" and key_value and "*" not in key_value
                and os.getenv("LAIKE_OFFLINE") != "1"):
            source = "oem_own"
    if pricing_snapshot is not None:
        source = 'platform'
    task = Task(
        task_id="task_" + uuid4().hex, merchant_id=merchant.id, agent_id=merchant.agent_id, spec_id=spec.id,
        service_type=service_type, app_code=spec.app_code, model_code=spec.model_code, scene_id=scene_id,
        title=spec.spec_label, quantity=quantity, service_source=source, base_total=Decimal(pricing["base_total"]),
        charged_points=charged, idempotency_key=key, billing_unit=pricing['billing_unit'],
    )
    db.add(task)
    db.flush()
    _write(db, merchant, -charged, "charge", spec.spec_label, task=task)
    if merchant.agent_id is not None:
        commission = charged if source == "oem_own" else charged - task.base_total
        db.add(Settlement(task_id=task.task_id, agent_id=merchant.agent_id, commission_points=commission))
        db.flush()
    return task


def _lock_task(db, task):
    db.flush()
    db.refresh(task, with_for_update=True)


def finish_task(db: Session, task: Task, outputs: list[dict], *, provider: str | None = None):
    _lock_task(db, task)
    if task.status != "pending":
        return task
    task.status = "completed"
    task.progress = 100
    task.outputs = outputs
    # 实际使用的适配器优先于提交时的配置。离线、公共剪辑或降级路径只能赚取差价。
    if task.service_source == "oem_own" and (provider not in (None, "bailian") or os.getenv("LAIKE_OFFLINE") == "1"):
        task.service_source = "platform"
    settlement = db.get(Settlement, task.task_id)
    if settlement:
        if task.service_source == "platform":
            settlement.commission_points = task.charged_points - task.base_total
        agent = db.get(Agent, settlement.agent_id)
        _lock_balance(db, agent)
        settlement.status = "settled"
        settlement.settled_points = settlement.commission_points
        if settlement.settled_points:
            reason = "自有百炼全额返还" if task.service_source == "oem_own" else "平台服务差价"
            _write(db, agent, settlement.settled_points, "commission", reason, task=task)
            _recover(db, agent)
    db.flush()
    return task


def _refund(db, task, amount, reason, *, failed):
    if amount <= 0 or amount > task.net_points:
        fail(40001, "退回点数必须大于零且不能超过剩余扣款")
    if failed:
        if amount != task.net_points:
            fail(40001, "失败任务必须退回剩余全部扣款")
        task.status = "failed"
        task.failure_reason = reason
    elif task.status != "completed":
        fail(40001, "仅已完成任务可申请部分退回")
    merchant = db.get(Merchant, task.merchant_id)
    _lock_balance(db, merchant)
    task.refunded_points += amount
    _write(db, merchant, amount, "refund", reason, task=task)
    settlement = db.get(Settlement, task.task_id)
    if settlement and settlement.status == "pending":
        # 任务未完成，预估收益从未入账，无需产生代理冲回流水。
        settlement.status = "cancelled"
    elif settlement and settlement.settled_points:
        # 按退款累计额舍入，避免拆成多次退款后漏冲或多冲一分。
        with localcontext() as ctx:
            ctx.prec = 48
            target = _rounded(settlement.settled_points * task.refunded_points / task.charged_points)
        settlement.pending_clawback_points = target - settlement.clawed_back_points
        if settlement.pending_clawback_points:
            settlement.status = "pending_clawback"
            agent = db.get(Agent, settlement.agent_id)
            _lock_balance(db, agent)
            _recover(db, agent)
    db.flush()
    return task


def fail_task(db: Session, task: Task, reason: str):
    _lock_task(db, task)
    if task.status == "failed":
        return task
    return _refund(db, task, task.net_points, reason, failed=True)


# ---- 定价和调整接口 ----------------------------------------------------------

def _spec_data(db, spec, agent_id=None):
    result = {
        "id": spec.id, "app_code": spec.app_code, "service_type": spec.service_type,
        "model_code": spec.model_code, "spec_key": spec.spec_key, "spec_label": spec.spec_label,
        "billing_unit": spec.billing_unit, "max_ref_images": spec.max_ref_images, "status": spec.status,
        "base_price_points": money(spec.base_price_points) if spec.base_price_points is not None else None,
    }
    if agent_id is not None:
        override = _override(db, agent_id, spec)
        result.update(
            pricing_mode=override.pricing_mode if override else "follow",
            markup_pct=money(override.markup_pct) if override else "0.00",
            sale_unit_price=quote(db, agent_id, spec, 1)["sale_unit_price"] if spec.status == "active" else None,
        )
    return result


def _agent_price_codes(agent):
    codes = set(agent.allowed_app_codes)
    if codes & VIDEO_GEN_GRANTS:
        codes.add("video_gen")
    if codes & IMAGE_GEN_GRANTS:
        codes.update(IMAGE_GEN_APPS)
    return codes


def _visible_spec(db, user, spec_id):
    spec = db.get(Spec, spec_id)
    if not spec:
        fail(40004, "未找到定价规格")
    if user.role == "agent" and spec.app_code not in _agent_price_codes(user.agent):
        fail(10003)
    return spec


@router.get("/api/v1/admin/pricing/specs")
@router.get("/api/v1/agent/pricing/specs")
def price_specs(
    db: DB, user: User, app_code: str | None = None, service_type: str | None = None,
    model_code: str | None = None, status: str | None = None, page: int = 1, page_size: int = 100,
):
    stmt = select(Spec).order_by(Spec.id)
    if user.role == "agent":
        stmt = stmt.where(Spec.app_code.in_(_agent_price_codes(user.agent)))
    for field, value in ((Spec.app_code, app_code), (Spec.service_type, service_type),
                         (Spec.model_code, model_code), (Spec.status, status)):
        if value:
            stmt = stmt.where(field == value)
    return paginate([_spec_data(db, row, user.agent_id) for row in db.scalars(stmt)], page, page_size)


class PriceEdit(BaseModel):
    id: StrictInt | None = None
    spec_id: StrictInt | None = None
    base_price_points: str | None = None
    status: Literal["active", "unpriced"] | None = None
    pricing_mode: Literal["follow", "markup_pct"] | None = None
    markup_pct: str | None = None


class PriceBatch(BaseModel):
    items: list[PriceEdit]


@router.put("/api/v1/admin/pricing/specs/batch")
@router.put("/api/v1/agent/pricing/specs/batch")
def edit_prices(body: PriceBatch | list[PriceEdit], db: DB, user: User):
    changes = body.items if isinstance(body, PriceBatch) else body
    if not changes:
        fail(40001, "请至少选择一个规格")
    seen = set()
    result = []
    for change in changes:
        if change.id is not None and change.spec_id is not None and change.id != change.spec_id:
            fail(40001, "规格编号不一致")
        spec_id = change.id if change.id is not None else change.spec_id
        if not spec_id or spec_id in seen:
            fail(40001, "规格编号为空或重复")
        seen.add(spec_id)
        spec = _visible_spec(db, user, spec_id)
        before = _spec_data(db, spec, user.agent_id)
        if user.role == "admin":
            if "base_price_points" not in change.model_fields_set and change.status != "unpriced":
                fail(40001, "请明确填写底价或将规格设为未定价")
            value = parse_points(change.base_price_points) if change.base_price_points is not None else None
            if value is not None and value <= 0:
                fail(40001, "底价必须大于零，未定价请留空")
            if change.status == "active" and value is None:
                fail(40001, "未填写底价，不能启用")
            spec.base_price_points = None if change.status == "unpriced" else value
            spec.status = "active" if spec.base_price_points is not None else "unpriced"
        else:
            if not change.pricing_mode:
                fail(40001, "请选择跟随底价或按比例加价")
            percent = Decimal(0)
            if change.pricing_mode == "markup_pct":
                if change.markup_pct is None:
                    fail(40001, "请输入加价比例")
                percent = parse_points(change.markup_pct)
                if percent < 0:
                    fail(40001, "加价比例不能为负数")
            rule = _override(db, user.agent_id, spec)
            if not rule:
                rule = PriceOverride(agent_id=user.agent_id, spec_id=spec.id)
                db.add(rule)
            rule.pricing_mode = change.pricing_mode
            rule.markup_pct = percent
        db.flush()
        after = _spec_data(db, spec, user.agent_id)
        if before != after:
            log_change(db, user.agent_id, spec.app_code,
                       {"spec_id": spec.id, "kind": "pricing", "before": before, "after": after})
        result.append(after)
    return {"items": result, "total": len(result)}


class Estimate(BaseModel):
    spec_id: StrictInt
    quantity: StrictInt


@router.post("/api/v1/agent/pricing/quote")
def estimate(body: Estimate, db: DB, user: User):
    return quote(db, user.agent_id, _visible_spec(db, user, body.spec_id), body.quantity)


@router.get("/api/v1/admin/pricing/logs")
@router.get("/api/v1/agent/pricing/logs")
def price_logs(db: DB, user: User, app_code: str | None = None, page: int = 1, page_size: int = 20):
    stmt = (select(PriceChange, Account.username).outerjoin(Account, PriceChange.operator_id == Account.id)
            .order_by(PriceChange.id.desc()))
    if user.role == "agent":
        stmt = stmt.where(PriceChange.agent_id == user.agent_id)
    if app_code:
        stmt = stmt.where(PriceChange.app_code == app_code)
    rows = []
    for row, username in db.execute(stmt):
        detail = row.detail
        item = {
            "id": row.id, "agent_id": row.agent_id, "app_code": row.app_code, "detail": detail,
            "operator_id": row.operator_id, "operator_username": username, "created_at": row.created_at,
        }
        if detail.get("kind") == "pricing":
            before, after = detail["before"], detail["after"]
            item["spec_key"] = after["spec_key"]
            item["remark"] = after["spec_label"]
            if row.agent_id is None:
                item.update(old_value=before["base_price_points"], new_value=after["base_price_points"])
            else:
                item.update(old_value=_price_label(before), new_value=_price_label(after))
        else:
            item.update(target_key="service_source", old_value=detail.get("old_value"),
                        new_value=detail.get("new_value"), remark="项目接口来源")
        rows.append(item)
    return paginate(rows, page, page_size)


def _price_label(data):
    return "跟随平台" if data["pricing_mode"] == "follow" else f"加价 {data['markup_pct']}%"


class Adjustment(BaseModel):
    model_config = ConfigDict(extra="forbid")
    delta_points: str
    reason: str = Field(max_length=500)


def _adjustment(body):
    delta = parse_points(body.delta_points)
    if not delta or not body.reason.strip():
        fail(40001, "请填写非零变动额与调整原因")
    return delta, body.reason.strip()


@router.post("/api/v1/admin/agents/{id}/credits/adjust")
def adjust_agent(id: int, body: Adjustment, db: DB, user: User):
    delta, reason = _adjustment(body)
    agent = db.get(Agent, id)
    if not agent:
        fail(40004, "找不到代理账户")
    _lock_balance(db, agent)
    row = _write(db, agent, delta, "adjust", reason)
    if delta > 0:
        _recover(db, agent)
    return {
        "agent_id": agent.id, "agent_ledger_id": row.id, "balance_after": money(agent.credit_balance),
        "agent_balance_after": money(agent.credit_balance), "business_id": row.business_id,
    }


@router.post("/api/v1/admin/merchants/{id}/credits/adjust")
@router.post("/api/v1/agent/merchants/{id}/credits/adjust")
def adjust_merchant(id: int, body: Adjustment, db: DB, user: User):
    delta, reason = _adjustment(body)
    merchant = db.get(Merchant, id)
    if not merchant:
        fail(40004, "找不到商家账户")
    if user.role == "agent" and merchant.agent_id != user.agent_id:
        fail(10003)
    _lock_balance(db, merchant)
    business_id = uuid4().hex
    result = {"merchant_id": merchant.id, "business_id": business_id}
    scene = "adjust"
    if user.role == "agent":
        agent = user.agent
        _lock_balance(db, agent)
        scene = "transfer" if delta > 0 else "reclaim"
        ledger = _write(db, agent, -delta, scene, reason, business_id=business_id, merchant_id=id)
        if delta < 0:
            _recover(db, agent)
        result.update(agent_ledger_id=ledger.id, agent_balance_after=money(agent.credit_balance))
    ledger = _write(db, merchant, delta, scene, reason, business_id=business_id)
    result.update(merchant_ledger_id=ledger.id, merchant_balance_after=money(merchant.credit_balance),
                  balance_after=money(merchant.credit_balance))
    return result


class Refund(BaseModel):
    model_config = ConfigDict(extra="forbid")
    refund_points: str | None = None
    failed: StrictBool = False
    status: Literal["failed", "completed"] | None = None
    reason: str | None = Field(default=None, max_length=500)


def check_refund_environment():
    # Check before idempotency replay as well as at the route boundary.
    if os.getenv("LAIKE_ENV", "dev").strip().lower() not in {"dev", "development", "test", "local"}:
        fail(10003, "当前环境已禁用模拟退回")


def _allow_simulation(db, merchant, task):
    override = os.getenv("LAIKE_ALLOW_REFUND_SIMULATE")
    if override is not None:
        return override == "1"
    if os.getenv("LAIKE_OFFLINE") == "1":
        return True
    if any(os.getenv(key) for key in ("BAILIAN_API_KEY", "DASHSCOPE_API_KEY", "OSS_ACCESS_KEY_SECRET")):
        return False
    for config in db.scalars(select(App.service_config).where(App.app_code.in_(("matrix", "live", "video_gen")))):
        if config.get("api_key") or config.get("oss_access_key_secret") or config.get("ice_enabled"):
            return False
    # 兼顾转归属前的服务来源和当前项目，其他租户的凭据不会改变本租户的演示权限。
    agents = {task.agent_id, merchant.agent_id} - {None}
    if agents:
        for config in db.scalars(select(Project.config).where(Project.agent_id.in_(agents))):
            if config.get("service_source") == "oem_own" and config.get("api_key"):
                return False
    return True


@router.post("/api/v1/merchant/tasks/{task_id}/refund-simulate")
def simulate_refund(task_id: str, body: Refund, db: DB, user: User):
    check_refund_environment()
    task = task_for_merchant(db, user.merchant_id, task_id)
    if not _allow_simulation(db, user.merchant, task):
        fail(10003, "当前环境已禁用模拟退回")
    _lock_task(db, task)
    failed = body.failed or body.status == "failed"
    if not failed and body.refund_points is None:
        fail(40001, "请填写退回点数")
    amount = parse_points(body.refund_points) if body.refund_points is not None else task.net_points
    reason = (body.reason or "").strip() or ("模拟任务失败" if failed else "模拟任务退回")
    _refund(db, task, amount, reason, failed=failed)
    return task_data(task, db)



def seed_catalog(db: Session):
    """新库与升级时只补缺失规格。既有单价、未定价状态及平台配置均保留。"""
    ratios = ["9:16", "16:9", "1:1"]
    image_options = {"aspect_ratios": ratios, "resolutions": ["1K", "2K", "1080P"], "durations": []}
    video_options = {"aspect_ratios": ratios, "resolutions": ["720P", "1080P"], "durations": [5, 10, 15],
                     "mock_resolutions": ["480P"]}
    specs = [
        ("matrix", "image", "qwen-image-2.0", "图片生成", "image", "10.00", 3, image_options),
        ("matrix", "video", "wan2.6-t2v", "视频生成", "second", "10.00", 0, video_options),
        ("matrix", "video", "wan-unpriced", "视频生成（待定价）", "second", None, 0, video_options),
        ("matrix", "mashup", "ffmpeg", "多素材混剪", "second", "10.00", 0, {}),
        ("live", "script_gen", "qwen-flash", "直播话术生成", "call", "2.00", 0, {}),
        ("live", "comment_qa", "qwen-flash", "直播评论问答", "call", "1.00", 0, {}),
        ("live", "tts", "qwen3-tts-flash", "直播配音合成", "call", "3.00", 0, {}),
        ("live", "voice_clone", "qwen-voice-enrollment", "直播声音克隆", "call", "50.00", 0, {}),
        ("live", "tts", DEFAULT_VC_MODEL, "直播克隆音色配音", "call", "5.00", 0, {}),
        ("group_buy", "video_compose", "ffmpeg", "团购视频合成", "item", "10.00", 0, {}),
        ("nfc", "video_make", "ffmpeg", "碰一碰视频制作", "item", "10.00", 0, {}),
        ("video_gen", "video", "wan2.6-t2v", "模板视频生成", "second", "10.00", 12, video_options),
    ]
    existing = set(db.execute(select(Spec.app_code, Spec.service_type, Spec.model_code)))
    for app, service, model, label, unit, price, refs, options in specs:
        if (app, service, model) in existing:
            continue
        spec_key = "tts_cloned_call" if model == DEFAULT_VC_MODEL else f"{service}_{unit}"
        db.add(Spec(
            app_code=app, service_type=service, model_code=model, spec_key=spec_key,
            spec_label=label, billing_unit=unit, base_price_points=Decimal(price) if price else None,
            status="active" if price else "unpriced", max_ref_images=refs, options=options,
        ))
    # Explicit operation keys distinguish the two detail products and independent
    # voice/video prices across apps. Upgrades never reset a price or an override.
    local_specs = [
        ("moments_ad", "preview_wechat", "preview_wechat", "朋友圈广告微信预览", "call", "1.00", 0),
        ("geo", "article", "geo_article", "GEO 在线文章生成", "call", "2.00", 0),
        ("geo_city", "publish", "city_publish", "城市分站在线铺稿", "item", "1.00", 0),
        ("digital_human", "tts", "voice", "数字人口播配音", "call", "3.00", 0),
        ("digital_human", "video", "render", "数字人视频合成", "second", "5.00", 0),
        ("viral_clone", "extract", "extract", "追爆文案提取", "call", "1.00", 0),
        ("viral_clone", "enhance", "enhance", "追爆文案增强", "call", "2.00", 0),
        ("viral_clone", "tts", "voice", "追爆口播配音", "call", "3.00", 0),
        ("viral_clone", "video", "render", "追爆口播装修合成", "second", "4.00", 0),
        ("shop_review", "video", "render", "探店视频制作", "second", "5.00", 12),
        ("short_drama", "video", "render", "带货短剧制作", "second", "6.00", 12),
        ("ecom_detail", "image", "single_poster", "商品卖点海报", "image", "8.00", 12),
        ("ecom_detail", "image", "set_6_pages", "整套六屏商品详情图", "call", "36.00", 12),
        ("product_image", "image", "single_image", "商业产品图生成", "image", "6.00", 12),
        ("promo_image", "image", "single_image", "营销宣传图生成", "image", "6.00", 12),
    ]
    for app, service, key, label, unit, price, refs in local_specs:
        model = f"local-{key}"
        if (app, service, model) not in existing:
            db.add(Spec(app_code=app, service_type=service, model_code=model, spec_key=key, spec_label=label,
                        billing_unit=unit, base_price_points=Decimal(price), status="active", max_ref_images=refs))
    db.flush()


def seed(db: Session, coffee: Merchant, window: Merchant):
    """仅演示库写入历史对账样例。保留已存在的任务、退款和余额。"""
    seed_catalog(db)
    if db.scalar(select(Task.task_id).where(Task.merchant_id == coffee.id).limit(1)):
        return
    # 历史单起始余额包含已净耗的 480 点，走正常扣退流程后保留契约约定的开户余额。
    coffee.credit_balance += Decimal("480.00")
    db.flush()
    spec = db.scalar(select(Spec).where(Spec.service_type == "mashup"))
    task = start_task(db, coffee, spec, quantity=144)
    finish_task(db, task, [])
    _refund(db, task, Decimal("960.00"), "历史混剪任务部分退回", failed=False)
