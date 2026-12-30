"""账本查询以实际记账日为准。跨日退回不会改写原扣款当日的报表。"""
import csv
from datetime import date as Date, timedelta
from decimal import Decimal, ROUND_HALF_UP
from io import StringIO
from typing import Annotated, Literal

from fastapi import APIRouter, Depends, Response
from sqlalchemy import select
from sqlalchemy.orm import Session

from .billing_models import AgentLedger, MerchantLedger, Settlement, Task
from .core import Actor, Agent, Merchant, User as Account, actor, fail, money, now, page as paginate, session

router = APIRouter()
DB = Annotated[Session, Depends(session)]
User = Annotated[Actor, Depends(actor)]
Period = Literal["today", "7d", "30d", "custom"]


def _dates(stmt, column, start_date=None, end_date=None, period=None):
    if period == "custom" and (not start_date or not end_date):
        fail(40001, "自定义时间范围需同时提供开始日期和结束日期")
    if start_date and end_date and start_date > end_date:
        fail(40001, "开始日期不能晚于结束日期")
    if period and period != "custom":
        # 固定周期与额外的起止日期同时传入时取交集，不能悄悄覆盖任一筛选条件。
        today = now().date()
        first = today - timedelta(days={"today": 0, "7d": 6, "30d": 29}[period])
        start_date = max(first, start_date) if start_date else first
        end_date = min(today, end_date) if end_date else today
    if start_date:
        stmt = stmt.where(column >= start_date.isoformat())
    if end_date and end_date != Date.max:
        stmt = stmt.where(column < (end_date + timedelta(days=1)).isoformat())
    return stmt


def history_agent_id(db, user):
    """代理代查只能查看该代理名下产生的历史，商家本人和总后台可核对全部历史。"""
    if user.role == "agent":
        return user.agent_id
    if user.impersonated_by and db.get(Account, user.impersonated_by).role == "agent":
        return user.agent_id
    return None


def task_for_merchant(db, merchant_id, task_id, agent_id=None):
    stmt = select(Task).where(Task.merchant_id == merchant_id, Task.task_id == task_id)
    if agent_id is not None:
        stmt = stmt.where(Task.agent_id == agent_id)
    task = db.scalar(stmt)
    if task is None:
        fail(40004, "未找到该任务")
    return task


def _amounts(task):
    return {"charged_points": money(task.charged_points), "refunded_points": money(task.refunded_points),
            "net_points": money(task.net_points)}


def _entry(row, task=None):
    result = {
        "id": row.id, "ledger_type": "agent" if isinstance(row, AgentLedger) else "merchant",
        "merchant_id": row.merchant_id, "agent_id": row.agent_id, "business_id": row.business_id,
        "scene": row.scene, "change_type": row.scene, "app_code": row.app_code, "task_id": row.task_id,
        "delta_points": money(row.delta_points), "balance_before": money(row.balance_before),
        "balance_after": money(row.balance_after), "reason": row.reason, "created_at": row.created_at,
    }
    if task:
        result.update(_amounts(task), service_type=task.service_type, service_source=task.service_source)
    return result


def task_data(task, db=None):
    primary = task.outputs[0] if task.outputs else {}
    result = {
        "title": task.title, "task_type": task.service_type,
        "result_url": primary.get("url") or primary.get("audio_url"), "error_message": task.failure_reason,
        "task_id": task.task_id, "app_code": task.app_code, "spec_id": task.spec_id,
        "service_type": task.service_type, "model_code": task.model_code, "quantity": task.quantity,
        "service_source": task.service_source, "status": task.status, "progress": task.progress,
        "outputs": task.outputs, "failure_reason": task.failure_reason, "refund_status": task.refund_status,
        "created_at": task.created_at, "updated_at": task.updated_at, **_amounts(task),
    }
    if db is not None:
        stmt = select(MerchantLedger).where(
            MerchantLedger.task_id == task.task_id, MerchantLedger.merchant_id == task.merchant_id,
        ).order_by(MerchantLedger.id)
        result["ledgers"] = [_entry(row) for row in db.scalars(stmt)]
    return result


@router.get("/api/v1/merchant/tasks")
def tasks(
    db: DB, user: User, task_id: str | None = None, status: str | None = None, app_code: str | None = None,
    date: Date | None = None, start_date: Date | None = None, end_date: Date | None = None,
    page: int = 1, page_size: int = 20,
):
    stmt = select(Task).where(Task.merchant_id == user.merchant_id)
    agent_id = history_agent_id(db, user)
    if agent_id is not None:
        stmt = stmt.where(Task.agent_id == agent_id)
    for field, value in ((Task.task_id, task_id), (Task.status, status), (Task.app_code, app_code)):
        if value:
            stmt = stmt.where(field == value)
    stmt = _dates(stmt, Task.created_at, date or start_date, date or end_date)
    rows = db.scalars(stmt.order_by(Task.created_at.desc(), Task.task_id))
    return paginate([task_data(task) for task in rows], page, page_size)


@router.get("/api/v1/merchant/tasks/{task_id}")
def task_detail(task_id: str, db: DB, user: User):
    return task_data(task_for_merchant(db, user.merchant_id, task_id, history_agent_id(db, user)), db)


class LedgerFilter:
    def __init__(
        self, merchant_id: int | None = None, agent_id: int | None = None, scene: str | None = None,
        app_code: str | None = None, task_id: str | None = None, business_id: str | None = None,
        keyword: str | None = None, start_date: Date | None = None, end_date: Date | None = None,
        range: Period | None = None,
    ):
        self.merchant_id = merchant_id
        self.agent_id = agent_id
        self.scene = scene
        self.app_code = app_code
        self.task_id = task_id
        self.business_id = business_id
        self.keyword = keyword
        self.start_date = start_date
        self.end_date = end_date
        self.period = range


Filter = Annotated[LedgerFilter, Depends()]


def _filter_ledger(stmt, query, model):
    for key in ("merchant_id", "agent_id", "scene", "app_code", "task_id", "business_id"):
        value = getattr(query, key)
        if key == "app_code" and value == "adjust":
            stmt = stmt.where(model.scene.in_(("adjust", "transfer", "reclaim")))
        elif value is not None:
            stmt = stmt.where(getattr(model, key) == value)
    if query.keyword:
        stmt = stmt.where(model.reason.contains(query.keyword, autoescape=True))
    return _dates(stmt, model.created_at, query.start_date, query.end_date, query.period)


def _ledger_rows(db, user, query, model):
    stmt = (select(model, Task, Merchant.name, Agent.name, Merchant.agent_id)
            .outerjoin(Task, model.task_id == Task.task_id)
            .outerjoin(Merchant, model.merchant_id == Merchant.id)
            .outerjoin(Agent, model.agent_id == Agent.id))
    if user.role == "merchant":
        stmt = stmt.where(model.merchant_id == user.merchant_id)
        # Match the single-task header. A drill-down into a particular entry keeps its own dates.
        if query.task_id and not (query.start_date or query.end_date or query.scene or query.business_id or query.keyword):
            query.period = None
    agent_id = history_agent_id(db, user)
    if agent_id is not None:
        stmt = stmt.where(model.agent_id == agent_id)
    stmt = _filter_ledger(stmt, query, model).order_by(model.created_at.desc(), model.id.desc())
    result = []
    for row, task, merchant_name, agent_name, current_agent_id in db.execute(stmt):
        entry = _entry(row, task)
        if agent_id is not None and current_agent_id != agent_id:
            # 保留历史业务号与金额，不向原代理披露转出之后的商家资料及余额。
            merchant_name = None
            if model is MerchantLedger:
                entry["balance_before"] = entry["balance_after"] = None
        entry["merchant_name"] = merchant_name
        entry["account_name"] = agent_name if model is AgentLedger else merchant_name
        result.append(entry)
    return result


@router.get("/api/v1/admin/ledgers")
def admin_ledgers(
    db: DB, user: User, query: Filter, ledger_type: Literal["agent", "merchant"] | None = None,
    page: int = 1, page_size: int = 20,
):
    rows = []
    if ledger_type != "merchant":
        rows.extend(_ledger_rows(db, user, query, AgentLedger))
    if ledger_type != "agent":
        rows.extend(_ledger_rows(db, user, query, MerchantLedger))
    rows.sort(key=lambda row: (row["created_at"], row["id"]), reverse=True)
    return paginate(rows, page, page_size)


@router.get("/api/v1/agent/ledgers/self")
def agent_ledgers(db: DB, user: User, query: Filter, page: int = 1, page_size: int = 20):
    return paginate(_ledger_rows(db, user, query, AgentLedger), page, page_size)


@router.get("/api/v1/agent/ledgers/merchants")
@router.get("/api/v1/merchant/finance/ledgers")
def merchant_ledgers(db: DB, user: User, query: Filter, page: int = 1, page_size: int = 20):
    return paginate(_ledger_rows(db, user, query, MerchantLedger), page, page_size)


@router.get("/api/v1/merchant/finance/ledgers/export")
def export_csv(db: DB, user: User, query: Filter):
    stream = StringIO(newline="")
    columns = (
        "id", "created_at", "business_id", "scene", "app_code", "task_id", "service_type", "service_source",
        "balance_before", "delta_points", "balance_after", "charged_points", "refunded_points", "net_points",
        "task_charged_points", "task_refunded_points", "task_net_points", "reason",
    )
    writer = csv.DictWriter(stream, fieldnames=columns, extrasaction="ignore")
    writer.writeheader()
    for row in _ledger_rows(db, user, query, MerchantLedger):
        if row["reason"].lstrip().startswith(("=", "+", "-", "@")):
            row["reason"] = "'" + row["reason"]
        for field in ("charged_points", "refunded_points", "net_points"):
            row["task_" + field] = row.get(field)
        writer.writerow(row)
    return Response(stream.getvalue().encode("utf-8-sig"), media_type="text/csv",
                    headers={"Content-Disposition": 'attachment; filename="merchant-ledgers.csv"'})


class Totals:
    def __init__(self):
        self.charged = Decimal(0)
        self.refunded = Decimal(0)
        self.count = 0

    def add(self, row):
        if row.scene == "charge":
            self.charged -= row.delta_points
            self.count += 1
        elif row.scene == "refund":
            self.refunded += row.delta_points

    def data(self):
        return {
            "charged_points": money(self.charged), "refunded_points": money(self.refunded),
            "net_points": money(self.charged - self.refunded), "charge_count": self.count,
        }


def _expenses(merchant_ids, agent_id=None):
    stmt = select(MerchantLedger).where(MerchantLedger.scene.in_(("charge", "refund")))
    if merchant_ids is not None:
        stmt = stmt.where(MerchantLedger.merchant_id.in_(merchant_ids))
    if agent_id is not None:
        stmt = stmt.where(MerchantLedger.agent_id == agent_id)
    return stmt


def trends(db: Session, merchant_ids: list[int] | None, days: int, *, agent_id: int | None = None):
    today = now().date()
    first = today - timedelta(days=days - 1)
    buckets = {(first + timedelta(days=i)).isoformat(): Totals() for i in range(days)}
    for row in db.scalars(_dates(_expenses(merchant_ids, agent_id), MerchantLedger.created_at, first, today)):
        buckets[row.created_at[:10]].add(row)
    return [{"date": date, **value.data()} for date, value in buckets.items()]


@router.get("/api/v1/merchant/finance/overview")
def finance(db: DB, user: User, query: Filter):
    scoped = _expenses([user.merchant_id], history_agent_id(db, user))
    if not (query.start_date or query.end_date):
        # 任务详情会携带工作台的预设周期。只有显式日期才能限定该任务的入账日。
        query.period = None if query.task_id else (query.period or "7d")
    stmt = _filter_ledger(scoped, query, MerchantLedger)
    totals = Totals()
    by_app = {}
    for row in db.scalars(stmt):
        totals.add(row)
        by_app.setdefault(row.app_code, Totals()).add(row)
    breakdown = []
    for code, group in sorted(by_app.items()):
        pct = group.charged * 100 / totals.charged if totals.charged else Decimal(0)
        share = pct.quantize(Decimal("0.01"), rounding=ROUND_HALF_UP)
        breakdown.append({"app_code": code, "share_pct": money(share), **group.data()})
    return {**totals.data(), "credit_balance": money(user.merchant.credit_balance), "business_breakdown": breakdown}


def _settlements(db, agent_id, merchant_id, task_id, start_date, end_date):
    stmt = select(Settlement, Task).join(Task, Task.task_id == Settlement.task_id).where(
        Settlement.agent_id == agent_id,
    )
    if task_id:
        stmt = stmt.where(Settlement.task_id == task_id)
    if merchant_id is not None:
        stmt = stmt.where(Task.merchant_id == merchant_id)
    stmt = _dates(stmt, Settlement.created_at, start_date, end_date)
    return db.execute(stmt.order_by(Settlement.created_at.desc(), Settlement.task_id))


def _settlement_amounts(row):
    return {
        "pending_points": row.commission_points if row.status == "pending" else Decimal(0),
        "settled_net_points": row.settled_net_points,
        "pending_clawback_points": row.pending_clawback_points, "clawed_back_points": row.clawed_back_points,
    }


@router.get("/api/v1/agent/settlement/summary")
def summary(
    db: DB, user: User, merchant_id: int | None = None, task_id: str | None = None,
    start_date: Date | None = None, end_date: Date | None = None,
):
    totals = dict.fromkeys(
        ("pending_points", "settled_net_points", "pending_clawback_points", "clawed_back_points"), Decimal(0)
    )
    for row, _ in _settlements(db, user.agent_id, merchant_id, task_id, start_date, end_date):
        for name, amount in _settlement_amounts(row).items():
            totals[name] += amount
    return {key: money(value) for key, value in totals.items()}


@router.get("/api/v1/agent/settlement/details")
def settlement_details(
    db: DB, user: User, merchant_id: int | None = None, task_id: str | None = None,
    start_date: Date | None = None, end_date: Date | None = None, page: int = 1, page_size: int = 20,
):
    rows = []
    for row, task in _settlements(db, user.agent_id, merchant_id, task_id, start_date, end_date):
        rows.append({
            "id": task.task_id, "task_id": task.task_id, "merchant_id": task.merchant_id, "app_code": task.app_code,
            "service_type": task.service_type, "service_source": task.service_source, "status": row.status,
            "settlement_type": "full_return" if task.service_source == "oem_own" else "price_difference",
            "commission_points": money(row.commission_points), "settled_points": money(row.settled_points),
            "created_at": row.created_at, "updated_at": row.updated_at, **_amounts(task),
            **{name: money(amount) for name, amount in _settlement_amounts(row).items()},
        })
    return paginate(rows, page, page_size)
