"""定价和两套算力账本。点数统一走 core.Points，流水只追加。"""
from decimal import Decimal

from sqlalchemy import JSON, ForeignKey, String, UniqueConstraint
from sqlalchemy.orm import Mapped, mapped_column

from .core import Base, Points, stamp


class Spec(Base):
    __tablename__ = "pricing_specs"
    __table_args__ = (UniqueConstraint("app_code", "service_type", "model_code", "spec_key"),)

    id: Mapped[int] = mapped_column(primary_key=True)
    app_code: Mapped[str] = mapped_column(index=True)
    service_type: Mapped[str] = mapped_column(index=True)
    model_code: Mapped[str]
    spec_key: Mapped[str]
    spec_label: Mapped[str]
    billing_unit: Mapped[str]
    base_price_points: Mapped[Decimal | None] = mapped_column(Points())
    status: Mapped[str]
    max_ref_images: Mapped[int] = mapped_column(default=0)
    options: Mapped[dict] = mapped_column(JSON, default=dict)


class PriceOverride(Base):
    __tablename__ = "agent_pricing_overrides"

    agent_id: Mapped[int] = mapped_column(ForeignKey("agents.id"), primary_key=True)
    spec_id: Mapped[int] = mapped_column(ForeignKey("pricing_specs.id"), primary_key=True)
    pricing_mode: Mapped[str]
    markup_pct: Mapped[Decimal] = mapped_column(Points())


class PriceChange(Base):
    __tablename__ = "pricing_change_logs"

    id: Mapped[int] = mapped_column(primary_key=True)
    agent_id: Mapped[int | None] = mapped_column(ForeignKey("agents.id"), index=True)
    app_code: Mapped[str]
    operator_id: Mapped[int | None]
    detail: Mapped[dict] = mapped_column(JSON)
    created_at: Mapped[str] = mapped_column(default=stamp)


class Task(Base):
    __tablename__ = "tasks"
    __table_args__ = (UniqueConstraint("merchant_id", "service_type", "idempotency_key"),)

    task_id: Mapped[str] = mapped_column(String(64), primary_key=True)
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), index=True)
    agent_id: Mapped[int | None] = mapped_column(ForeignKey("agents.id"), index=True)
    spec_id: Mapped[int] = mapped_column(ForeignKey("pricing_specs.id"))
    app_code: Mapped[str]
    service_type: Mapped[str]
    service_source: Mapped[str]
    title: Mapped[str]
    model_code: Mapped[str]
    scene_id: Mapped[int | None]
    idempotency_key: Mapped[str]
    quantity: Mapped[int]
    billing_unit: Mapped[str | None]
    base_total: Mapped[Decimal] = mapped_column(Points())
    charged_points: Mapped[Decimal] = mapped_column(Points())
    refunded_points: Mapped[Decimal] = mapped_column(Points(), default=Decimal(0))
    status: Mapped[str] = mapped_column(default="pending")
    progress: Mapped[int] = mapped_column(default=0)
    outputs: Mapped[list] = mapped_column(JSON, default=list)
    failure_reason: Mapped[str | None]
    created_at: Mapped[str] = mapped_column(default=stamp, index=True)
    updated_at: Mapped[str] = mapped_column(default=stamp, onupdate=stamp)

    @property
    def net_points(self):
        return self.charged_points - self.refunded_points

    @property
    def refund_status(self):
        if not self.refunded_points:
            return "none"
        return "full" if not self.net_points else "partial"


class Ledger:
    id: Mapped[int] = mapped_column(primary_key=True)
    task_id: Mapped[str | None] = mapped_column(ForeignKey("tasks.task_id"), index=True)
    business_id: Mapped[str] = mapped_column(index=True)
    scene: Mapped[str]
    app_code: Mapped[str | None]
    delta_points: Mapped[Decimal] = mapped_column(Points())
    balance_before: Mapped[Decimal] = mapped_column(Points())
    balance_after: Mapped[Decimal] = mapped_column(Points())
    reason: Mapped[str]
    operator_id: Mapped[int | None]
    created_at: Mapped[str] = mapped_column(default=stamp, index=True)


class MerchantLedger(Ledger, Base):
    __tablename__ = "merchant_credit_ledgers"

    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), index=True)
    agent_id: Mapped[int | None] = mapped_column(ForeignKey("agents.id"), index=True)


class AgentLedger(Ledger, Base):
    __tablename__ = "agent_credit_ledgers"

    agent_id: Mapped[int] = mapped_column(ForeignKey("agents.id"), index=True)
    merchant_id: Mapped[int | None] = mapped_column(ForeignKey("merchants.id"), index=True)


class Settlement(Base):
    __tablename__ = "agent_commission_settlements"

    task_id: Mapped[str] = mapped_column(ForeignKey("tasks.task_id"), primary_key=True)
    agent_id: Mapped[int] = mapped_column(ForeignKey("agents.id"), index=True)
    status: Mapped[str] = mapped_column(default="pending")
    commission_points: Mapped[Decimal] = mapped_column(Points())
    settled_points: Mapped[Decimal] = mapped_column(Points(), default=Decimal(0))
    pending_clawback_points: Mapped[Decimal] = mapped_column(Points(), default=Decimal(0))
    clawed_back_points: Mapped[Decimal] = mapped_column(Points(), default=Decimal(0))
    created_at: Mapped[str] = mapped_column(default=stamp)
    updated_at: Mapped[str] = mapped_column(default=stamp, onupdate=stamp)

    @property
    def settled_net_points(self):
        return self.settled_points - self.clawed_back_points
