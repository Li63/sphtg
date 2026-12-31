"""Tenant-owned creation, media metadata, frozen schedules and delivery receipts."""
from sqlalchemy import JSON, ForeignKey, UniqueConstraint
from sqlalchemy.orm import Mapped, mapped_column

from .core import Base, stamp


class MatrixPolicy(Base):
    __tablename__ = "matrix_policy"

    id: Mapped[int] = mapped_column(primary_key=True)
    max_accounts: Mapped[int]
    max_total: Mapped[int]
    hashtag_limits: Mapped[dict] = mapped_column(JSON)


class Owned:
    id: Mapped[int] = mapped_column(primary_key=True)
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), index=True)
    created_at: Mapped[str] = mapped_column(default=stamp)


class Conversation(Owned, Base):
    __tablename__ = "matrix_conversations"

    title: Mapped[str]


class MatrixScriptDraft(Base):
    """A script handed off before the merchant has chosen a model or paid for a generation."""
    __tablename__ = "matrix_script_drafts"

    conversation_id: Mapped[int] = mapped_column(ForeignKey("matrix_conversations.id"), primary_key=True)
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), index=True)
    agent_id: Mapped[int | None] = mapped_column(ForeignKey("agents.id"))
    script_text: Mapped[str]


class Creation(Owned):
    task_id: Mapped[str] = mapped_column(ForeignKey("tasks.task_id"), unique=True)
    request_json: Mapped[dict] = mapped_column(JSON)
    provider: Mapped[str]


class Generation(Creation, Base):
    __tablename__ = "matrix_generations"

    conversation_id: Mapped[int] = mapped_column(ForeignKey("matrix_conversations.id"), index=True)


class Mashup(Creation, Base):
    __tablename__ = "matrix_mashups"


class AccountGroup(Owned, Base):
    __tablename__ = "matrix_account_groups"
    __table_args__ = (UniqueConstraint("merchant_id", "name"),)

    name: Mapped[str]


class Binding(Owned, Base):
    __tablename__ = "matrix_bindings"

    qr_id: Mapped[str] = mapped_column(unique=True)
    platform: Mapped[str]
    group_id: Mapped[int | None]
    remark: Mapped[str]
    expires_at: Mapped[str]
    account_id: Mapped[int | None]


class Account(Owned, Base):
    __tablename__ = "matrix_accounts"

    platform: Mapped[str]
    nickname: Mapped[str]
    group_id: Mapped[int | None] = mapped_column(ForeignKey("matrix_account_groups.id"))
    remark: Mapped[str]
    status: Mapped[str] = mapped_column(default="active")
    auth_mode: Mapped[str] = mapped_column(default="demo")
    browser_profile_name: Mapped[str] = mapped_column(default="")
    cookie_blob: Mapped[str] = mapped_column(default="")
    cookie_updated_at: Mapped[str | None]
    cookie_status: Mapped[str] = mapped_column(default="unbound")

    @property
    def has_cookie(self) -> bool:
        return self.cookie_status == "saved" and bool(self.cookie_blob)


class ItemGroup(Owned, Base):
    __tablename__ = "matrix_publish_item_groups"
    __table_args__ = (UniqueConstraint("merchant_id", "name"),)

    name: Mapped[str]


class PublishItem(Owned, Base):
    __tablename__ = "matrix_publish_items"

    group_id: Mapped[int | None] = mapped_column(ForeignKey("matrix_publish_item_groups.id"))
    media_type: Mapped[str]
    asset_ids: Mapped[list] = mapped_column(JSON)
    platforms: Mapped[list] = mapped_column(JSON)
    title: Mapped[str]
    description: Mapped[str]
    hashtags: Mapped[list] = mapped_column(JSON)
    used_count: Mapped[int] = mapped_column(default=0)
    reserved_count: Mapped[int] = mapped_column(default=0)


class PublishPlan(Owned, Base):
    __tablename__ = "matrix_publish_plans"
    agent_id: Mapped[int | None] = mapped_column(ForeignKey("agents.id"))

    batch_id: Mapped[str] = mapped_column(unique=True)
    settings_json: Mapped[dict] = mapped_column(JSON)
    members_snapshot_json: Mapped[list] = mapped_column(JSON)
    items_snapshot_json: Mapped[list] = mapped_column(JSON)
    schedule_json: Mapped[list] = mapped_column(JSON)
    next_run_at: Mapped[str | None] = mapped_column(index=True)
    completed_count: Mapped[int] = mapped_column(default=0)
    status: Mapped[str] = mapped_column(default="scheduled")


class PublishRecord(Owned, Base):
    __tablename__ = "matrix_publish_records"
    agent_id: Mapped[int | None] = mapped_column(ForeignKey("agents.id"))
    __table_args__ = (UniqueConstraint("batch_id", "slot_index"),)

    batch_id: Mapped[str] = mapped_column(index=True)
    slot_index: Mapped[int]
    plan_id: Mapped[int | None] = mapped_column(ForeignKey("matrix_publish_plans.id"))
    account_id: Mapped[int] = mapped_column(ForeignKey("matrix_accounts.id"), index=True)
    item_id: Mapped[int] = mapped_column(ForeignKey("matrix_publish_items.id"))
    payload_json: Mapped[dict] = mapped_column(JSON)
    status: Mapped[str] = mapped_column(index=True)
    reason: Mapped[str | None]
