"""Shared tenant queries, cash journal and write-only channel credentials for local commerce."""
import re
from typing import Annotated

from pydantic import Field
from sqlalchemy import BigInteger, ForeignKey, UniqueConstraint, func, select
from sqlalchemy.orm import Mapped, mapped_column

from .core import Base, fail, stamp

Id = Annotated[int, Field(strict=True, gt=0, le=2_147_483_647)]
Fen = Annotated[int, Field(strict=True, ge=0, le=999_999_999_999)]
Name = Annotated[str, Field(min_length=1, max_length=200, pattern=r"\S")]


class TenantRow:
    id: Mapped[int] = mapped_column(primary_key=True)
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), index=True)
    created_at: Mapped[str] = mapped_column(default=stamp)


class CashEntry(TenantRow, Base):
    __tablename__ = "commerce_cash_entries"
    __table_args__ = (UniqueConstraint("merchant_id", "app_code", "event", "reference"),)
    app_code: Mapped[str]
    event: Mapped[str]
    reference: Mapped[str]
    amount_fen: Mapped[int] = mapped_column(BigInteger)


def cash_entry(db, merchant_id, app_code, event, reference, amount_fen):
    """Signed fen, separate from compute ledgers. Commit only with the business transaction."""
    if type(amount_fen) is not int:
        fail(40001, "现金金额必须为整数分")
    db.add(CashEntry(merchant_id=merchant_id, app_code=app_code, event=event,
                     reference=str(reference), amount_fen=amount_fen))


def owned(db, model, mid, key):
    row = db.get(model, key)
    if row is None or row.merchant_id != mid:
        fail(40004)
    return row


def add(db, row):
    db.add(row)
    db.flush()
    return row


def fields(row):
    return {c.key: getattr(row, c.key) for c in row.__table__.columns if c.key != "merchant_id"}


def listing(db, model, mid, page, page_size, *conditions, serialize=fields):
    if page < 1 or not 1 <= page_size <= 1000:
        fail(40001, "分页参数超出范围")
    query = select(model).where(model.merchant_id == mid, *conditions)
    total = db.scalar(select(func.count()).select_from(query.subquery()))
    rows = db.scalars(query.order_by(model.id.desc()).offset((page - 1) * page_size).limit(page_size))
    return {"items": [serialize(row) for row in rows], "total": total, "page": page, "page_size": page_size}


_SECRET = re.compile(r"secret|password|passwd|token|key|authorization|credential|private|certificate|密钥|密码|证书", re.I)


def _masked_secret(value):
    # Never serialize a composite credential to derive a suffix.
    return "****" + (value[-4:] if isinstance(value, str) and len(value) > 4 else "")


def masked(value):
    if isinstance(value, list):
        return [masked(item) for item in value]
    if isinstance(value, dict):
        return {key: _masked_secret(item) if _SECRET.search(key) else masked(item)
                for key, item in value.items()}
    return value


def merge_config(old, patch):
    """Merge objects and replace arrays, matching redacted fields by their original path."""
    if isinstance(patch, list):
        prior = old if isinstance(old, list) else []
        return [merge_config(prior[i] if i < len(prior) else None, value)
                for i, value in enumerate(patch)]
    if not isinstance(patch, dict):
        return patch
    values = dict(old) if isinstance(old, dict) else {}
    for key, value in patch.items():
        if _SECRET.search(key) and (not value or isinstance(value, str) and (
                "****" in value or not value.strip(" *"))):
            continue
        values[key] = merge_config(values.get(key), value)
    return values
