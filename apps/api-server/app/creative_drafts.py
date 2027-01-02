"""Uncharged, tenant-scoped creative drafts with compare-and-swap updates."""
import json
from typing import Literal
from fastapi import APIRouter
from pydantic import Field, StrictInt, model_validator
from sqlalchemy import JSON, ForeignKey, select, update
from sqlalchemy.orm import Mapped, mapped_column
from . import assets
from .commerce import Id
from pydantic import BaseModel as Form
from .core import Base, fail, stamp, check_app, BusinessError
from .identity import DB, Principal

router = APIRouter(prefix='/api/v1/merchant/creative/drafts', tags=['创作草稿'])

class CreativeDraft(Base):
    __tablename__ = 'creative_drafts'
    id: Mapped[int] = mapped_column(primary_key=True)
    merchant_id: Mapped[int] = mapped_column(ForeignKey('merchants.id'), index=True)
    agent_id: Mapped[int | None]
    entry: Mapped[str]
    app_code: Mapped[str]
    title: Mapped[str]
    form_json: Mapped[dict] = mapped_column(JSON)
    version: Mapped[int] = mapped_column(default=1)
    updated_at: Mapped[str] = mapped_column(default=stamp)

class DraftIn(Form):
    id: Id | None = None
    version: StrictInt = Field(default=0, ge=0)
    entry: Literal['video_drawer', 'matrix_studio']
    app_code: Literal['video_gen', 'shop_review', 'short_drama', 'matrix']
    title: str = Field(default='', max_length=200)
    form_json: dict

    @model_validator(mode='after')
    def validate_draft(self):
        if (self.entry == 'matrix_studio') != (self.app_code == 'matrix'):
            raise ValueError('草稿入口与应用不一致')
        if len(json.dumps(self.form_json, ensure_ascii=False).encode()) > 65536:
            raise ValueError('草稿内容超过 64 KiB')
        if not self.id and self.version != 0:
            raise ValueError('新草稿版本应为 0')
        return self

def image_ids(form):
    values = form.get('ref_asset_ids') or []
    if not isinstance(values, list):
        fail(40001, '素材列表无效')
    values = [*values, *[form[k] for k in ('first_frame_asset_id', 'last_frame_asset_id') if form.get(k) is not None]]
    if len(values) > 14 or any(type(v) is not int or v <= 0 for v in values):
        fail(40001, '图片编号无效')
    return set(values)

def data(row):
    return {k: getattr(row, k) for k in ('id', 'merchant_id', 'entry', 'app_code', 'title', 'form_json', 'version', 'updated_at')}

def owned(db, user, id):
    row = db.get(CreativeDraft, id)
    if not row or row.merchant_id != user.merchant_id or row.agent_id != user.merchant.agent_id:
        fail(40004)
    check_app(db, user.merchant, row.app_code)
    return row

@router.get('')
def listing(db: DB, user: Principal, entry: str | None = None, app_code: str | None = None):
    query = select(CreativeDraft).filter_by(merchant_id=user.merchant_id, agent_id=user.merchant.agent_id)
    if entry:
        query = query.filter_by(entry=entry)
    if app_code:
        query = query.filter_by(app_code=app_code)
    result = []
    for row in db.scalars(query.order_by(CreativeDraft.id.desc())):
        try:
            check_app(db, user.merchant, row.app_code)
        except BusinessError:
            continue
        result.append(data(row))
    return {'items': result}

@router.post('')
def save(body: DraftIn, db: DB, user: Principal):
    check_app(db, user.merchant, body.app_code)
    ids = image_ids(body.form_json)
    for aid in ids:
        assets.check_product_access(db, user, aid)
        if assets.get_asset(db, user.merchant_id, aid).media_type != 'image':
            fail(40001, '所选素材必须为图片')
    if body.id:
        row = owned(db, user, body.id)
        if row.entry != body.entry or row.app_code != body.app_code:
            fail(40001, '不可更改草稿入口')
        changed = db.execute(update(CreativeDraft).where(CreativeDraft.id == row.id, CreativeDraft.version == body.version).values(
            version=body.version + 1, title=body.title, form_json=body.form_json, updated_at=stamp()))
        if changed.rowcount != 1:
            fail(40009, '草稿版本冲突，请保留本地内容并重新读取')
        db.refresh(row)
    else:
        row = CreativeDraft(merchant_id=user.merchant_id, agent_id=user.merchant.agent_id, entry=body.entry,
                            app_code=body.app_code, title=body.title, form_json=body.form_json, version=1)
        db.add(row)
        db.flush()
    assets.unreference(db, user.merchant_id, 'creative_draft', row.id)
    for aid in ids:
        assets.reference(db, user.merchant_id, aid, 'creative_draft', row.id)
    return data(row)

@router.delete('/{id}')
def remove(id: int, db: DB, user: Principal):
    row = owned(db, user, id)
    assets.unreference(db, user.merchant_id, 'creative_draft', row.id)
    db.delete(row)
    return {'deleted': True}
