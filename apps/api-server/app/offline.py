"""Shared boundaries for the two public in-store experiences."""
import hashlib
from typing import Annotated
from urllib.parse import urlsplit

from fastapi import Depends
from pydantic import AliasChoices, BaseModel, ConfigDict, Field
from sqlalchemy import func, inspect, select, text
from sqlalchemy.orm import Session

from .commerce import Id as Identifier, TenantRow as Owned, fields, owned
from .core import Actor, actor, beijing, fail, now, session

DB = Annotated[Session, Depends(session)]
Principal = Annotated[Actor, Depends(actor)]
Name = Annotated[str, Field(min_length=1, max_length=120)]
Code = Annotated[str, Field(pattern=r"^[a-zA-Z0-9_-]{1,80}$")]
Fen = Annotated[int, Field(strict=True, ge=0, le=2147483647)]
PositiveFen = Annotated[int, Field(strict=True, gt=0, le=2147483647)]


class Input(BaseModel):
    model_config = ConfigDict(str_strip_whitespace=True, extra="forbid", str_max_length=4096)


class Visitor(Input):
    # A client-generated anonymous device ID is enough for demo participation.
    # Never expose a phone number/openid in the merchant lists or public responses.
    customer_id: Name | None = Field(default=None, validation_alias=AliasChoices(
        "customer_id", "guest_id", "openid", "phone"))
    nickname: str = Field(default="到店顾客", max_length=60, validation_alias=AliasChoices("nickname", "customer_name"))

    def key(self, db, merchant_id):
        identity = self.customer_id or db.info.get("visitor_id")
        if not identity:
            fail(40001, "请启用浏览器 Cookie 或提供顾客标识")
        return hashlib.sha256(f"{merchant_id}:{identity}".encode()).hexdigest()


def migrate(db):
    """Add missing columns to existing stores without rebuilding their tables."""
    db_schema = inspect(db.connection())
    for table, column, definition in (
        ("qr_shops", "entity_name", "VARCHAR DEFAULT '' NOT NULL"),
        ("nfc_tags", "location_label", "VARCHAR DEFAULT '' NOT NULL"),
        ("nfc_shares", "content", "VARCHAR DEFAULT '' NOT NULL"),
        ("nfc_lotteries", "prize_ids", "JSON"),
        ("map_packs", "filtered_phones", "JSON"),
        ("moments_audiences", "filtered_phones", "JSON"),
        ("moments_audiences", "count", "INTEGER NOT NULL DEFAULT 0"),
    ):
        if column not in {field["name"] for field in db_schema.get_columns(table)}:
            db.execute(text(f"ALTER TABLE {table} ADD COLUMN {column} {definition}"))


def target(*ids):
    distinct = {value for value in ids if value is not None}
    if len(distinct) != 1:
        fail(40001, "请指定唯一的记录 ID")
    return distinct.pop()


def add(db, model, merchant_id, **fields):
    item = model(merchant_id=merchant_id, **fields)
    db.add(item)
    db.flush()
    return item


def patch(db, item, fields):
    for key, value in fields.items():
        setattr(item, key, value)
    db.flush()
    return item


def view(item):
    data = fields(item)
    data.pop("visitor_key", None)
    return data


def listing(db, query, page, page_size, render=view):
    if page < 1 or not 1 <= page_size <= 1000:
        fail(40001, "分页参数超出范围")
    total = db.scalar(select(func.count()).select_from(query.order_by(None).subquery()))
    data = db.scalars(query.offset((page - 1) * page_size).limit(page_size))
    return {"items": [render(item) for item in data], "page": page, "page_size": page_size, "total": total}


def scoped(model, mid, **filters):
    return select(model).filter_by(merchant_id=mid, **filters).order_by(model.id.desc())


def normalize_window(fields):
    start, end = fields.get("start_at"), fields.get("end_at")
    if start and end and beijing(start) >= beijing(end):
        fail(40001, "活动开始时间必须早于结束时间")
    for key in ("start_at", "end_at"):
        fields[key] = beijing(fields[key]).isoformat() if fields.get(key) else None
    return fields


def active(item):
    when = now()
    return (item.enabled and (not item.start_at or beijing(item.start_at) <= when)
            and (not item.end_at or when < beijing(item.end_at)))


def safe_link(value):
    if not value:
        return value
    try:
        parsed = urlsplit(value)
        if ("\\" not in value and not any(ord(ch) < 32 for ch in value)
                and ((parsed.scheme in {"https", "http"} and parsed.hostname and not parsed.username)
                     or (value.startswith("/") and not value.startswith("//")))):
            return value
    except ValueError:
        pass
    fail(40001, "请输入有效的 HTTP(S) 链接或站内路径")
