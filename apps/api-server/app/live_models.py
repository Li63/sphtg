"""Tenant-owned live studio data. All media stay in the shared asset catalogue."""
import secrets
from decimal import Decimal

from sqlalchemy import JSON, ForeignKey, UniqueConstraint, select
from sqlalchemy.orm import Mapped, Session, mapped_column

from .core import Base, Points, fail, stamp


class Owned:
    id: Mapped[int] = mapped_column(primary_key=True)
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), index=True)


class Config(Owned, Base):
    __tablename__ = "live_global_configs"
    __table_args__ = (UniqueConstraint("merchant_id"),)
    settings: Mapped[dict] = mapped_column(JSON)


class Voice(Owned, Base):
    __tablename__ = "live_voices"
    name: Mapped[str]
    provider_voice_id: Mapped[str]
    is_mock: Mapped[bool]
    service_source: Mapped[str]


class Clip(Owned, Base):
    __tablename__ = "live_audio_clips"
    agent_id: Mapped[int | None] = mapped_column(ForeignKey("agents.id"))
    name: Mapped[str]
    clip_type: Mapped[str]
    asset_id: Mapped[int] = mapped_column(ForeignKey("assets.id"))
    audio_url: Mapped[str]
    duration_ms: Mapped[int]
    text: Mapped[str]
    voice_spec: Mapped[str]
    checksum: Mapped[str]


class AudioGroup(Owned, Base):
    __tablename__ = "live_audio_groups"
    name: Mapped[str]
    clip_type: Mapped[str]
    play_mode: Mapped[str]
    clip_ids: Mapped[list] = mapped_column(JSON)


class Product(Owned, Base):
    __tablename__ = "live_products"
    position: Mapped[int]
    title: Mapped[str]
    price_text: Mapped[str]
    enabled: Mapped[bool]
    audio_group_id: Mapped[int] = mapped_column(ForeignKey("live_audio_groups.id"))


class KeywordGroup(Owned, Base):
    __tablename__ = "live_keyword_groups"
    name: Mapped[str]
    enabled: Mapped[bool]
    priority: Mapped[int]
    match_type: Mapped[str]
    keywords: Mapped[list] = mapped_column(JSON)
    replies: Mapped[list] = mapped_column(JSON)


def pairing_code():
    return secrets.token_hex(6).upper()


class Scene(Owned, Base):
    __tablename__ = "live_scenes"
    __table_args__ = {"sqlite_autoincrement": True}
    name: Mapped[str]
    remark: Mapped[str]
    platform_type: Mapped[str]
    enabled: Mapped[bool]
    play_mode: Mapped[str]
    group_interval_sec: Mapped[int]
    script_group_ids: Mapped[list] = mapped_column(JSON)
    product_ids: Mapped[list] = mapped_column(JSON)
    keyword_group_ids: Mapped[list] = mapped_column(JSON)
    ai_reply_enabled: Mapped[bool]
    interrupt_mode: Mapped[str]
    pair_code: Mapped[str] = mapped_column(default=pairing_code, unique=True)


class Reply(Owned, Base):
    __tablename__ = "live_reply_library"
    agent_id: Mapped[int | None] = mapped_column(ForeignKey("agents.id"))
    __table_args__ = (UniqueConstraint("merchant_id", "scene_id", "cache_key"),)
    scene_id: Mapped[int] = mapped_column(index=True)
    cache_key: Mapped[str]
    question: Mapped[str]
    answer: Mapped[str]
    source: Mapped[str]
    call_count: Mapped[int] = mapped_column(default=1)
    reuse_count: Mapped[int] = mapped_column(default=0)


class Reuse(Owned, Base):
    __tablename__ = "live_reply_reuses"
    scene_id: Mapped[int]
    created_at: Mapped[str] = mapped_column(default=stamp)


class Usage(Owned, Base):
    __tablename__ = "live_ai_usage_logs"
    scene_id: Mapped[int | None]
    usage_type: Mapped[str]
    model_code: Mapped[str]
    service_source: Mapped[str]
    source: Mapped[str]
    billing_unit: Mapped[str]
    quantity: Mapped[int]
    billed_points: Mapped[Decimal] = mapped_column(Points())
    task_id: Mapped[str] = mapped_column(unique=True)
    status: Mapped[str]
    created_at: Mapped[str] = mapped_column(default=stamp)


class ReplyAudio(Owned, Base):
    __tablename__ = "live_reply_audio"
    __table_args__ = (UniqueConstraint("merchant_id", "cache_key"),)
    cache_key: Mapped[str]
    asset_id: Mapped[int] = mapped_column(ForeignKey("assets.id"))
    duration_ms: Mapped[int]


class Device(Owned, Base):
    __tablename__ = "live_devices"
    scene_id: Mapped[int] = mapped_column(ForeignKey("live_scenes.id"), index=True)
    token_digest: Mapped[str] = mapped_column(unique=True)
    expires_at: Mapped[str]


class OverlayToken(Base):
    __tablename__ = "live_overlay_tokens"
    device_id: Mapped[int] = mapped_column(ForeignKey("live_devices.id", ondelete="CASCADE"), primary_key=True)
    token_digest: Mapped[str] = mapped_column(unique=True)
    scope: Mapped[str] = mapped_column(default="overlay")


class DeviceEvent(Owned, Base):
    """A reconnect/retry with the same event timestamp must not trigger another charge."""
    __tablename__ = "live_device_events"
    __table_args__ = (UniqueConstraint("merchant_id", "scene_id", "event_key"),)
    scene_id: Mapped[int]
    event_key: Mapped[str]
    response: Mapped[dict] = mapped_column(JSON)
    created_at: Mapped[str] = mapped_column(default=stamp)


def owned(db: Session, model, mid: int, object_id: int):
    obj = db.scalar(select(model).filter_by(merchant_id=mid, id=object_id))
    if not obj:
        fail(40004, "直播资源不存在")
    return obj


def records(db: Session, model, mid: int):
    return db.scalars(select(model).filter_by(merchant_id=mid).order_by(model.id.desc())).all()


def add(db: Session, model, mid: int, **fields):
    obj = model(merchant_id=mid, **fields)
    db.add(obj)
    db.flush()
    return obj


def public(row):
    private = {"merchant_id", "agent_id", "provider_voice_id", "token_digest", "cache_key"}
    return {col.name: getattr(row, col.name) for col in row.__table__.columns if col.name not in private}
