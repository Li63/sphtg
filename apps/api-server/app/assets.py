"""Private media metadata, immutable original files, reservations and reference checks."""
from __future__ import annotations

import asyncio
import mimetypes
import os
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import Annotated
from uuid import uuid4

from fastapi import APIRouter, Depends, Form, UploadFile
from sqlalchemy import BigInteger, ForeignKey, UniqueConstraint, delete, func, select
from sqlalchemy.orm import Mapped, Session, mapped_column

from . import core
from .core import Actor, App, Base, MB, Merchant, actor, beijing, fail, now, page as paginate, session, stamp
from .live_studio import oss_storage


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


def oss_config(db):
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


def save_asset(db, merchant: Merchant, name: str, media_type: str, content: bytes, *, reserved=False):
    size = len(content)
    if not reserved:
        reserve(db, merchant, size)
    suffix = Path(name).suffix.lower()
    # Do not serve active HTML, scripts or SVG from the application's origin.
    if suffix not in {".png", ".jpg", ".jpeg", ".gif", ".webp", ".mp4", ".mov", ".webm", ".mkv",
                      ".mp3", ".aac", ".m4a", ".ogg", ".wav", ".flac", ".pdf", ".txt", ".docx"}:
        suffix = ".bin"
    row = Asset(merchant_id=merchant.id, name=Path(name).name, media_type=media_type,
                url=f"/media/{merchant.id}/{uuid4().hex}{suffix}", size_bytes=size)
    path = asset_path(row)
    try:
        path.parent.mkdir(parents=True, exist_ok=True)
        db.info.setdefault("delete_on_rollback", []).append(path)
        path.write_bytes(content)
        config = oss_config(db)
        if not db.info.get("seeding") and oss_storage.is_configured(config):
            key = row.url.lstrip("/")
            oss_call(oss_storage.upload_bytes(key, content, mimetypes.guess_type(path)[0] or
                                              "application/octet-stream", config))
            row.storage, row.object_key = "oss", key
            row.bucket, row.region = config["oss_bucket"], config["oss_region"] or config["oss_endpoint"]
    except BaseException:
        merchant.reserved_bytes -= size
        storage_event(db, merchant, "release", -size)
        path.unlink(missing_ok=True)
        raise
    db.add(row)
    merchant.reserved_bytes -= size
    merchant.used_bytes += size
    db.flush()
    storage_event(db, merchant, "upload", size, row.id)
    return row


def details(row):
    return {"asset_type": row.media_type, "file_type": row.media_type, **{key: getattr(row, key) for key in
            ("id", "merchant_id", "name", "media_type", "url", "size_bytes", "storage", "created_at")}}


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


@router.get("")
def assets(db: DB, user: User, keyword: str = "", media_type: str = "", type: str = "", file_type: str = "",
           page: int = 1, page_size: int = 20):
    q = select(Asset).filter_by(merchant_id=user.merchant_id)
    if media_type or type or file_type:
        q = q.filter_by(media_type=media_type or type or file_type)
    if keyword:
        q = q.where(Asset.name.contains(keyword, autoescape=True))
    return paginate([details(row) for row in db.scalars(q.order_by(Asset.id.desc()))], page, page_size)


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
    return paginate([{c.name: getattr(row, c.name) for c in StorageLog.__table__.columns}
                     for row in db.scalars(query)], page, page_size)


@router.get("/{id}/references")
def references(id: int, db: DB, user: User):
    get_asset(db, user.merchant_id, id)
    refs = db.scalars(select(Reference).filter_by(merchant_id=user.merchant_id, asset_id=id))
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
