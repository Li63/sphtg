"""Digital-human authorizations and merchant-owned narration projects."""
from datetime import timedelta
from pathlib import Path
from typing import Annotated, Literal

from fastapi import APIRouter, Depends
from pydantic import BaseModel, Field
from sqlalchemy import ForeignKey, select
from sqlalchemy.orm import Mapped, Session, mapped_column

from . import assets, core, creative_media
from .commerce import Id, Name, add
from .core import Actor, Base, actor, beijing, fail, now, session, stamp
from .creative_jobs import get_asset, note_revision, run_media, visible
from .live_service import voice_target

router = APIRouter(prefix="/api/v1/merchant/digital-human", tags=["数字人克隆"])
DB = Annotated[Session, Depends(session)]
User = Annotated[Actor, Depends(actor)]


class Owned:
    id: Mapped[int] = mapped_column(primary_key=True)
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), index=True)
    agent_id: Mapped[int | None] = mapped_column(ForeignKey("agents.id"))


class Avatar(Owned, Base):
    __tablename__ = "digital_human_avatars"
    name: Mapped[str]
    video_asset_id: Mapped[int | None] = mapped_column(ForeignKey("assets.id"))
    auth_expires_at: Mapped[str]
    auth_scope: Mapped[str]
    status: Mapped[str] = mapped_column(default="active")
    created_at: Mapped[str] = mapped_column(default=stamp)


class DigitalProject(Owned, Base):
    __tablename__ = "digital_human_projects"
    name: Mapped[str]
    avatar_id: Mapped[int] = mapped_column(ForeignKey("digital_human_avatars.id"))
    voice_source: Mapped[str]
    voice_spec: Mapped[str]
    script_text: Mapped[str]
    speed: Mapped[float]
    volume: Mapped[int]
    audio_asset_id: Mapped[int | None] = mapped_column(ForeignKey("assets.id"))
    duration_sec: Mapped[int]
    loop_extend: Mapped[bool]
    status: Mapped[str] = mapped_column(default="draft")
    audio_url: Mapped[str | None]
    video_url: Mapped[str | None]
    task_id: Mapped[str | None] = mapped_column(ForeignKey("tasks.task_id"))
    created_at: Mapped[str] = mapped_column(default=stamp)


class AvatarIn(BaseModel):
    name: Name
    video_asset_id: Id | None = None
    auth_expires_at: str
    auth_scope: str = Field("", max_length=2000)


class AvatarPatch(BaseModel):
    status: Literal["active", "disabled"] | None = None
    auth_expires_at: str | None = None
    auth_scope: str | None = Field(None, max_length=2000)


class ProjectIn(BaseModel):
    name: Name = "数字人口播"
    avatar_id: Id | None = None
    voice_source: Literal["tts", "existing_audio"] = "tts"
    voice_spec: Name = "builtin:Cherry"
    script_text: str = Field("", max_length=20000)
    speed: float = Field(1.0, ge=0.5, le=2)
    volume: int = Field(80, ge=0, le=100)
    audio_asset_id: Id | None = None
    duration_sec: int = Field(10, strict=True, ge=1, le=120)
    loop_extend: bool = True


def public(row):
    data = {c.key: getattr(row, c.key) for c in row.__table__.columns if c.key not in {"merchant_id", "agent_id"}}
    if "video_url" in data and "video_asset_id" not in data:
        video_asset_id = None
        url = (data.get("video_url") or "").split("?")[0]
        if url:
            from sqlalchemy.orm import object_session
            from .assets import Asset
            db = object_session(row)
            if db is not None:
                video_asset_id = db.scalar(select(Asset.id).filter_by(
                    merchant_id=row.merchant_id, url=url, media_type="video"
                ).limit(1))
        data["video_asset_id"] = video_asset_id
        data["asset_id"] = video_asset_id
    return data


def owned(db, user, model, key):
    row = db.scalar(visible(db, user, model).where(model.id == key))
    if row is None:
        fail(40004)
    return row


def expiry(value):
    # A date-only authorization covers the full last day in Beijing.
    if len(value) == 10:
        value += "T23:59:59"
    return beijing(value).isoformat(timespec="seconds")


def require_avatar(db, user, avatar_id):
    if not avatar_id:
        fail(40001, "请选择已授权的形象")
    row = owned(db, user, Avatar, avatar_id)
    if row.status != "active" or beijing(row.auth_expires_at) <= now():
        fail(40001, "该形象已停用或肖像授权已过期")
    return row


@router.get("/avatars")
def avatars(db: DB, user: User):
    query = visible(db, user, Avatar, source_asset=Avatar.video_asset_id)
    return [public(row) for row in db.scalars(query.order_by(Avatar.id.desc()))]


@router.post("/avatars")
def create_avatar(body: AvatarIn, db: DB, user: User):
    if body.video_asset_id:
        get_asset(db, user, body.video_asset_id, "video")
    body.auth_expires_at = expiry(body.auth_expires_at)
    row = add(db, Avatar(merchant_id=user.merchant_id, agent_id=user.agent_id, **body.model_dump()))
    if row.video_asset_id:
        assets.reference(db, user.merchant_id, row.video_asset_id, "digital_human_avatar", row.id)
    return public(row)


@router.patch("/avatars/{id}")
def patch_avatar(id: int, body: AvatarPatch, db: DB, user: User):
    row = owned(db, user, Avatar, id)
    for key, value in body.model_dump(exclude_none=True).items():
        setattr(row, key, expiry(value) if key == "auth_expires_at" else value)
    if db.is_modified(row):
        note_revision(row, user.agent_id)
    return public(row)


@router.get("/projects")
def projects(db: DB, user: User):
    query = visible(db, user, DigitalProject, source_asset=DigitalProject.audio_asset_id).order_by(
        DigitalProject.id.desc())
    return [public(row) for row in db.scalars(query)]


def save_project(db, user, body, row=None):
    # The portal resubmits the complete response on PUT. Only accept editable fields.
    values = body.model_dump(exclude_unset=row is not None)
    if row is not None:
        values = {key: getattr(row, key) for key in ProjectIn.model_fields} | values
    require_avatar(db, user, values["avatar_id"])
    audio = None
    if values["voice_source"] == "existing_audio":
        if not values["audio_asset_id"]:
            fail(40001, "请选择本店已有的音频素材")
        audio = get_asset(db, user, values["audio_asset_id"], "audio")
    else:
        values["audio_asset_id"] = None
        if values["voice_spec"].startswith("cloned:"):
            voice_target(db, user.merchant, values["voice_spec"])

    if row is None:
        row = add(db, DigitalProject(merchant_id=user.merchant_id, agent_id=user.agent_id,
                                     audio_url=audio.url if audio else None, **values))
    else:
        changed = {key for key, value in values.items() if getattr(row, key) != value}
        if changed:
            note_revision(row, user.agent_id)
        if changed - {"name"}:
            row.video_url = row.task_id = None
            if changed & {"voice_source", "audio_asset_id", "voice_spec", "speed", "volume", "script_text"}:
                row.audio_url = audio.url if audio else None
            row.status = "voiced" if row.voice_source == "tts" and not audio and row.audio_url else "draft"
        if "audio_asset_id" in changed:
            assets.unreference(db, user.merchant_id, "digital_human_project", row.id)
        for key in changed:
            setattr(row, key, values[key])
    if audio:
        assets.reference(db, user.merchant_id, audio.id, "digital_human_project", row.id)
    return row


@router.post("/projects")
def create_project(body: ProjectIn, db: DB, user: User):
    return public(save_project(db, user, body))


@router.put("/projects/{id}")
def edit_project(id: int, body: ProjectIn, db: DB, user: User):
    return public(save_project(db, user, body, owned(db, user, DigitalProject, id)))


@router.post("/projects/{id}/voice")
def voice_project(id: int, db: DB, user: User):
    row = owned(db, user, DigitalProject, id)
    require_avatar(db, user, row.avatar_id)
    if row.voice_source != "tts" or not row.script_text.strip():
        fail(40001, "请使用文案配音并填写口播文案")
    service, provider = creative_media.voice_service(db, user.merchant, "digital_human")
    target = voice_target(db, user.merchant, row.voice_spec)
    return run_media(db, user, row, "digital_human", "voice", 1,
                     lambda: creative_media.voice(service, row.script_text, row.speed, row.volume, voice_spec=target),
                     public, provider=provider)


def audio_path(row):
    # Only server-produced, unsigned local URLs are stored on projects and studios.
    return core.MEDIA / row.audio_url.removeprefix("/media/") if row.audio_url else None


@router.post("/projects/{id}/render")
def render_project(id: int, db: DB, user: User):
    row = owned(db, user, DigitalProject, id)
    avatar = require_avatar(db, user, row.avatar_id)
    creative_media.require_demo_inference()
    video = assets.asset_path(get_asset(db, user, avatar.video_asset_id, "video")) if avatar.video_asset_id else None
    audio = audio_path(row)
    if row.voice_source == "existing_audio":
        audio = assets.asset_path(get_asset(db, user, row.audio_asset_id, "audio"))
    return run_media(db, user, row, "digital_human", "render", row.duration_sec,
                     lambda: creative_media.video(row.name, row.script_text, row.duration_sec, audio=audio,
                                                  avatar=video, loop_extend=row.loop_extend), public)


def from_script(db, user, name, script):
    query = visible(db, user, Avatar).where(Avatar.status == "active", Avatar.auth_expires_at > stamp())
    avatar_id = db.scalar(query.with_only_columns(Avatar.id).order_by(Avatar.id).limit(1))
    if not avatar_id:
        fail(40001, "请先添加一个授权有效的数字人形象")
    return save_project(db, user, ProjectIn(name=name, avatar_id=avatar_id, script_text=script))


def seed(db, merchant):
    name = "拾光咖啡主理人" if merchant.user.username == "coffee_direct" else "静界门窗顾问"
    # Upgrade the original empty demonstration avatar, never a merchant-created profile.
    avatar = db.scalar(select(Avatar).filter_by(merchant_id=merchant.id).order_by(Avatar.id).limit(1))
    if avatar is None:
        avatar = add(db, Avatar(merchant_id=merchant.id, agent_id=merchant.agent_id, name=name,
                                auth_expires_at=(now() + timedelta(days=730)).isoformat(timespec="seconds"),
                                auth_scope="门店介绍、新品讲解与常见问题解答"))
    if avatar.video_asset_id is None and avatar.name == name:
        content = Path(__file__).with_name("presets").joinpath("demo_presenter.mp4").read_bytes()
        if (beijing(merchant.expires_at) <= now() or
                merchant.used_bytes + merchant.reserved_bytes + len(content) > merchant.storage_limit_mb * core.MB):
            return
        assets.reserve(db, merchant, len(content))
        asset = assets.stage_asset(merchant.id, name + ".mp4", "video", content, None)
        assets.register_asset(db, merchant, asset, reserved=True)
        avatar.video_asset_id = asset.id
        assets.reference(db, merchant.id, asset.id, "digital_human_avatar", avatar.id)
