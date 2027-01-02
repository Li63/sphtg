"""Private media metadata, immutable original files, reservations and reference checks."""
from __future__ import annotations

import asyncio
import logging
import mimetypes
import os
import re
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import Literal
from typing import Annotated
from uuid import uuid4

from fastapi import APIRouter, Depends, Form, UploadFile
from pydantic import BaseModel, Field
from sqlalchemy import BigInteger, ForeignKey, UniqueConstraint, delete, func, inspect, select, text, true
from sqlalchemy.orm import Mapped, Session, mapped_column

from . import core
from .core import Actor, App, Base, MB, Merchant, actor, beijing, fail, now, page as paginate, session, stamp
from .live_studio import oss_storage


log = logging.getLogger("laike")


class Asset(Base):
    __tablename__ = "assets"
    id: Mapped[int] = mapped_column(primary_key=True)
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), index=True)
    name: Mapped[str]
    media_type: Mapped[str]
    url: Mapped[str] = mapped_column(unique=True)
    size_bytes: Mapped[int] = mapped_column(BigInteger)
    storage: Mapped[str] = mapped_column(default="local")
    object_key: Mapped[str | None]
    bucket: Mapped[str | None]
    region: Mapped[str | None]
    created_at: Mapped[str] = mapped_column(default=stamp)
    in_library: Mapped[bool] = mapped_column(default=True, server_default=true())


def migrate(db):
    columns = {column["name"] for column in inspect(db.connection()).get_columns("assets")}
    if "in_library" not in columns:
        db.execute(text("ALTER TABLE assets ADD COLUMN in_library BOOLEAN NOT NULL DEFAULT TRUE"))


class Reference(Base):
    __tablename__ = "asset_references"
    __table_args__ = (UniqueConstraint("asset_id", "kind", "ref_id"),)
    id: Mapped[int] = mapped_column(primary_key=True)
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), index=True)
    asset_id: Mapped[int] = mapped_column(ForeignKey("assets.id"))
    kind: Mapped[str]
    ref_id: Mapped[str]


class StorageLog(Base):
    __tablename__ = "storage_logs"
    id: Mapped[int] = mapped_column(primary_key=True)
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), index=True)
    asset_id: Mapped[int | None]
    action: Mapped[str]
    delta_bytes: Mapped[int] = mapped_column(BigInteger)
    used_bytes: Mapped[int] = mapped_column(BigInteger)
    reserved_bytes: Mapped[int] = mapped_column(BigInteger)
    created_at: Mapped[str] = mapped_column(default=stamp)


def get_asset(db, merchant_id, asset_id):
    row = db.get(Asset, asset_id)
    if not row or row.merchant_id != merchant_id:
        fail(40004)
    return row


def reference(db, merchant_id, asset_id, kind, ref_id):
    get_asset(db, merchant_id, asset_id)
    values = dict(merchant_id=merchant_id, asset_id=asset_id, kind=kind, ref_id=str(ref_id))
    if not db.scalar(select(Reference).filter_by(**values)):
        db.add(Reference(**values))


def unreference(db, merchant_id, kind, ref_id):
    db.execute(delete(Reference).filter_by(merchant_id=merchant_id, kind=kind, ref_id=str(ref_id)))


def asset_path(asset):
    return core.MEDIA / asset.url.removeprefix("/media/")


def storage_event(db, merchant, action, delta, asset_id=None):
    db.add(StorageLog(merchant_id=merchant.id, asset_id=asset_id, action=action, delta_bytes=delta,
                      used_bytes=merchant.used_bytes, reserved_bytes=merchant.reserved_bytes))


def reserve(db, merchant, size):
    if beijing(merchant.expires_at) <= now():
        fail(20002)
    if size <= 0:
        fail(40001, "素材内容不能为空")
    if merchant.used_bytes + merchant.reserved_bytes + size > merchant.storage_limit_mb * MB:
        fail(20004)
    merchant.reserved_bytes += size
    storage_event(db, merchant, "reserve", size)


def _infer_oss_region(endpoint: str) -> str:
    match = re.search(r"oss-([a-z0-9-]+)\.aliyuncs\.com", endpoint or "", re.I)
    return match.group(1) if match else ""


def oss_config(db):
    from .platform_settings import PlatformSetting

    setting = db.get(PlatformSetting, 1)
    storage = (setting.storage or {}) if setting else {}
    if storage.get("mode") == "oss":
        endpoint = storage.get("oss_endpoint") or ""
        return {
            "oss_endpoint": endpoint,
            "oss_bucket": storage.get("oss_bucket") or "",
            "oss_access_key_id": storage.get("oss_access_key_id") or "",
            "oss_access_key_secret": storage.get("oss_access_key_secret") or "",
            "oss_region": _infer_oss_region(endpoint),
            "oss_public_domain": storage.get("oss_public_domain") or "",
            "oss_enabled": os.getenv("LAIKE_OFFLINE") != "1",
        }
    if storage.get("mode") == "local" and any(storage.get(k) for k in ("oss_endpoint", "oss_bucket", "oss_access_key_id")):
        return {"oss_endpoint": "", "oss_bucket": "", "oss_access_key_id": "",
                "oss_access_key_secret": "", "oss_region": "", "oss_public_domain": "", "oss_enabled": False}
    cfg = db.get(App, "matrix").service_config
    result = {key: cfg.get(key) or os.environ.get(key.upper(), "") for key in
              ("oss_endpoint", "oss_bucket", "oss_access_key_id", "oss_access_key_secret", "oss_region")}
    result["oss_enabled"] = os.getenv("LAIKE_OFFLINE") != "1" and bool(cfg.get("oss_enabled", True))
    return result


def oss_call(operation):
    # Some callers are async upload handlers, others are synchronous FastAPI workers.
    try:
        with ThreadPoolExecutor(max_workers=1) as pool:
            return pool.submit(asyncio.run, operation).result()
    except Exception:
        fail(40001, "OSS 操作失败，请核实存储配置")


def stage_asset(mid: int, name: str, media_type: str, content: bytes, config: dict | None):
    """Write bytes without a database transaction. The unregistered URL is not yet readable."""
    if not content:
        fail(40001, "素材内容不能为空")
    suffix = Path(name).suffix.lower()
    # Do not serve active HTML, scripts or SVG from the application's origin.
    if suffix not in {".png", ".jpg", ".jpeg", ".gif", ".webp", ".mp4", ".mov", ".webm", ".mkv",
                      ".mp3", ".aac", ".m4a", ".ogg", ".wav", ".flac", ".pdf", ".txt", ".docx"}:
        suffix = ".bin"
    row = Asset(merchant_id=mid, name=Path(name).name, media_type=media_type,
                url=f"/media/{mid}/{uuid4().hex}{suffix}", size_bytes=len(content))
    path = asset_path(row)
    try:
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(content)
        if config and oss_storage.is_configured(config):
            key = row.url.lstrip("/")
            oss_call(oss_storage.upload_bytes(key, content, mimetypes.guess_type(path)[0] or
                                              "application/octet-stream", config))
            row.storage, row.object_key = "oss", key
            row.bucket, row.region = config["oss_bucket"], config["oss_region"] or config["oss_endpoint"]
    except BaseException:
        path.unlink(missing_ok=True)
        raise
    return row


def save_asset_file(db, merchant, name, media_type, source, *, config=None):
    """Persist a bounded downloaded file without loading the video into memory."""
    reserve(db, merchant, source.stat().st_size)
    row = stage_asset_file(merchant.id, name, media_type, source, config=config)
    return register_asset(db, merchant, row, reserved=True)


def stage_asset_file(merchant_id, name, media_type, source, *, config=None):
    """Stage downloaded media outside the database writer transaction."""
    from . import ai_http
    import shutil
    size = source.stat().st_size
    if size <= 0:
        fail(40001, "素材内容不能为空")
    suffix = Path(name).suffix.lower()
    if suffix not in {'.mp4', '.mov', '.webm', '.mkv', '.mp3', '.wav', '.m4a', '.aac', '.ogg', '.flac', '.png', '.jpg', '.jpeg', '.gif', '.webp'}:
        fail(40001, '素材文件扩展名不支持')
    row = Asset(merchant_id=merchant_id, name=Path(name).name, media_type=media_type,
                url=f"/media/{merchant_id}/{uuid4().hex}{suffix}", size_bytes=size)
    path = asset_path(row)
    try:
        path.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(source, path)
        if config and oss_storage.is_configured(config):
            key = row.url.lstrip('/')
            endpoint = oss_storage.normalize_endpoint(config['oss_endpoint'], config['oss_bucket'])
            url = oss_storage.build_virtual_host_url(config['oss_bucket'], endpoint, key)
            ai_http.check_url(url, media=True)
            mime = mimetypes.guess_type(name)[0] or 'application/octet-stream'
            auth, date = oss_storage.sign_oss_v1_request('PUT', config['oss_bucket'], key,
                access_key_id=config['oss_access_key_id'], access_key_secret=config['oss_access_key_secret'],
                content_type=mime)
            # A timeout can happen after OSS accepted the object; retain its identity for cleanup.
            row.storage, row.object_key = 'oss', key
            row.bucket, row.region = config['oss_bucket'], config.get('oss_region') or endpoint
            with ai_http.client(60) as client, path.open('rb') as stream:
                response = client.put(url, content=stream, headers={'Authorization': auth, 'Date': date,
                    'Content-Type': mime, 'Content-Length': str(size)}, follow_redirects=False)
                response.raise_for_status()
        return row
    except BaseException:
        discard_staged(row, config)
        raise


def register_asset(db, merchant, row, *, reserved=False):
    if row.merchant_id != merchant.id:
        fail(10003)
    if not reserved:
        reserve(db, merchant, row.size_bytes)
    db.info.setdefault("delete_on_rollback", []).append(asset_path(row))
    db.add(row)
    merchant.reserved_bytes -= row.size_bytes
    merchant.used_bytes += row.size_bytes
    db.flush()
    storage_event(db, merchant, "upload", row.size_bytes, row.id)
    return row


def save_asset(db, merchant: Merchant, name: str, media_type: str, content: bytes, *, reserved=False):
    size = len(content)
    if not reserved:
        reserve(db, merchant, size)
    try:
        config = None if db.info.get("seeding") else oss_config(db)
        row = stage_asset(merchant.id, name, media_type, content, config)
    except BaseException:
        merchant.reserved_bytes -= size
        storage_event(db, merchant, "release", -size)
        raise
    return register_asset(db, merchant, row, reserved=True)


def discard_staged(row, config):
    """Best effort after an unsuccessful registration. No financial locks are held."""
    try:
        asset_path(row).unlink(missing_ok=True)
        if row.storage == "oss" and not oss_call(oss_storage.delete_object(row.object_key, config)):
            log.warning("未能清理未登记的 OSS 产物")
    except (OSError, core.BusinessError):
        log.warning("未能清理未登记的媒体产物")


def details(row):
    return {"asset_type": row.media_type, "file_type": row.media_type, **{key: getattr(row, key) for key in
            ("id", "merchant_id", "name", "media_type", "url", "size_bytes", "storage", "created_at", "in_library")}}


def stats(db, mid):
    counts = {kind: {"count": 0, "size_bytes": 0} for kind in ("image", "video", "audio", "doc")}
    query = select(Asset.media_type, func.count(), func.sum(Asset.size_bytes)).filter_by(
        merchant_id=mid).group_by(Asset.media_type)
    for kind, count, size in db.execute(query):
        counts[kind] = {"count": count, "size_bytes": size}
    return counts


router = APIRouter(prefix="/api/v1/merchant/assets")
DB = Annotated[Session, Depends(session)]
User = Annotated[Actor, Depends(actor)]


def previous_output_ids(dialect, mid, agent_id):
    """Select this merchant's historical task products, including all outputs of a task."""
    from sqlalchemy import JSON, or_, true, type_coerce
    from sqlalchemy.orm import aliased
    from .billing_models import Task

    expand = func.json_array_elements if dialect == "postgresql" else func.json_each
    elements = expand(Task.outputs).table_valued("value")
    output = type_coerce(elements.c.value, JSON)
    key = output["asset_id"].as_integer()
    url = func.coalesce(output["url"].as_string(), output["audio_url"].as_string())
    current = aliased(Asset)
    # SQLite may reuse the ID of a deleted product for a subsequent upload.
    return (select(key).select_from(Task).join(elements, true())
            .outerjoin(current, (current.id == key) & (current.merchant_id == mid))
            .where(Task.merchant_id == mid, Task.agent_id.is_distinct_from(agent_id),
                   key.is_not(None), or_(url.is_(None), current.id.is_(None), url == current.url)))


def history_products(db, user):
    from .billing_queries import history_agent_id

    agent_id = history_agent_id(db, user)
    if agent_id is not None:
        return previous_output_ids(db.get_bind().dialect.name, user.merchant_id, agent_id)


def check_product_access(db, user, key):
    from sqlalchemy import literal

    hidden = history_products(db, user)
    if hidden is not None and db.scalar(select(literal(key).in_(hidden))):
        fail(40004)


@router.get("")
def assets(db: DB, user: User, keyword: str = "", media_type: str = "", type: str = "", file_type: str = "",
           page: int = 1, page_size: int = 20, include_unlisted: bool = False):
    q = select(Asset).filter_by(merchant_id=user.merchant_id)
    if not include_unlisted:
        q = q.where(Asset.in_library.is_(True))
    hidden = history_products(db, user)
    if hidden is not None:
        q = q.where(Asset.id.not_in(hidden))
    if media_type or type or file_type:
        q = q.filter_by(media_type=media_type or type or file_type)
    if keyword:
        q = q.where(Asset.name.contains(keyword, autoescape=True))
    return paginate([details(row) for row in db.scalars(q.order_by(Asset.id.desc()))], page, page_size)


@router.post("/{asset_id}/add-to-library")
def add_to_library(asset_id: int, db: DB, user: User):
    row = get_asset(db, user.merchant_id, asset_id)
    check_product_access(db, user, asset_id)
    row.in_library = True
    db.flush()
    return details(row)


class UploadPlan(BaseModel):
    filename: str = Field(min_length=1, max_length=255)
    media_type: Literal["image", "video", "audio", "doc"]
    size_bytes: int = Field(gt=0, strict=True)


class UploadConfirm(BaseModel):
    asset_id: int = Field(gt=0, strict=True)


@router.post("/presign")
def presign(body: UploadPlan, db: DB, user: User):
    # This installation uploads through the authenticated local endpoint. The upload itself
    # reserves quota atomically; a plan must not leave quota held after an abandoned picker.
    merchant = user.merchant
    if beijing(merchant.expires_at) <= now():
        fail(20002)
    if merchant.used_bytes + merchant.reserved_bytes + body.size_bytes > merchant.storage_limit_mb * MB:
        fail(20004)
    return {"upload_url": "/api/v1/merchant/assets/upload", "method": "POST"}


@router.post("/confirm")
def confirm_upload(body: UploadConfirm, db: DB, user: User):
    row = get_asset(db, user.merchant_id, body.asset_id)
    check_product_access(db, user, row.id)
    return details(row)


@router.post("/upload")
def upload(db: DB, user: User, file: UploadFile, media_type: str = Form(""), type: str = Form("")):
    mime = file.content_type or ""
    if mime in ("", "application/octet-stream"):
        mime = mimetypes.guess_type(file.filename or "")[0] or mime
    kind = media_type or type or mime.split("/")[0]
    if not (media_type or type) and kind not in {"video", "image", "audio"}:
        kind = "doc"
    if kind not in {"image", "video", "audio", "doc"}:
        fail(40001, "素材类型不支持")
    reserve(db, user.merchant, file.size or 0)
    content = file.file.read()
    if len(content) != file.size:
        fail(40001, "素材长度异常")
    return details(save_asset(db, user.merchant, file.filename or "upload", kind, content, reserved=True))


@router.get("/storage-logs")
def logs(db: DB, user: User, page: int = 1, page_size: int = 20):
    query = select(StorageLog).filter_by(merchant_id=user.merchant_id).order_by(StorageLog.id.desc())
    hidden = history_products(db, user)
    if hidden is not None:
        query = query.where(StorageLog.asset_id.is_(None) | StorageLog.asset_id.not_in(hidden))
    return paginate([{c.name: getattr(row, c.name) for c in StorageLog.__table__.columns}
                     for row in db.scalars(query)], page, page_size)


@router.get("/{id}/references")
def references(id: int, db: DB, user: User):
    get_asset(db, user.merchant_id, id)
    from sqlalchemy import String, cast
    from .billing_models import Task
    from .billing_queries import history_agent_id
    from .matrix_models import Generation, Mashup

    check_product_access(db, user, id)
    query = select(Reference).filter_by(merchant_id=user.merchant_id, asset_id=id)
    agent_id = history_agent_id(db, user)
    if agent_id is not None:
        # Ordinary uploads stay visible. Only hide links to work performed under a different owner.
        from .creative import Creation
        from .digital_human import Avatar, DigitalProject

        for kind, model in (("generation", Generation), ("mashup", Mashup), ("creative_creation", Creation)):
            prior = select(cast(model.id, String)).join(Task).where(
                model.merchant_id == user.merchant_id, Task.merchant_id == user.merchant_id,
                Task.agent_id.is_distinct_from(agent_id),
            )
            query = query.where((Reference.kind != kind) | Reference.ref_id.not_in(prior))
        for kind, model in (("digital_human_avatar", Avatar), ("digital_human_project", DigitalProject)):
            prior = select(cast(model.id, String)).where(
                model.merchant_id == user.merchant_id, model.agent_id.is_distinct_from(agent_id))
            query = query.where((Reference.kind != kind) | Reference.ref_id.not_in(prior))
    refs = db.scalars(query)
    items = [{"kind": r.kind, "ref_id": r.ref_id} for r in refs]
    return {**paginate(items), "can_delete": not items, "references": items, "total_references": len(items)}


@router.delete("/{id}")
def remove(id: int, db: DB, user: User):
    usage = references(id, db, user)
    if not usage["can_delete"]:
        fail(40001, "该文件仍被引用，请先解除引用", usage)
    item = get_asset(db, user.merchant_id, id)
    if item.storage == "oss":
        config = oss_config(db)
        if config["oss_bucket"] != item.bucket or not oss_storage.is_configured(config):
            fail(40001, "当前 OSS 配置与素材存储桶不一致")
        if not oss_call(oss_storage.delete_object(item.object_key, config)):
            fail(40001, "OSS 删除失败，已保留素材和原空间占用")
    user.merchant.used_bytes -= item.size_bytes
    storage_event(db, user.merchant, "delete", -item.size_bytes, item.id)
    db.info.setdefault("delete_on_commit", []).append(asset_path(item))
    db.delete(item)
    return {"id": id, "released_bytes": item.size_bytes}
