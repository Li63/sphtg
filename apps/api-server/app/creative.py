"""Template and free-form merchant creations for shop reviews, short dramas and commerce."""
from typing import Literal

from fastapi import APIRouter
from pydantic import BaseModel, ConfigDict, Field, StrictInt
from sqlalchemy import JSON, ForeignKey, select
from sqlalchemy.orm import Mapped, mapped_column

from . import assets, creative_jobs, creative_media, matrix
from .billing_models import Task
from .billing_queries import history_agent_id
from .commerce import Id, Name, TenantRow, add, fields
from .core import Base, fail, money
from .creative_catalog import CreativeApp, CreativeTemplate
from .identity import DB, Principal

router = APIRouter(prefix="/api/v1/merchant/creative/{app_code}", tags=["模板与自由创作"])


class Creation(TenantRow, Base):
    __tablename__ = "creative_creations"
    task_id: Mapped[str] = mapped_column(ForeignKey("tasks.task_id"), unique=True)
    # Snapshot the template with the prompt so edits and deletions cannot rewrite history.
    request_json: Mapped[dict] = mapped_column(JSON)


class CreateIn(BaseModel):
    model_config = ConfigDict(str_strip_whitespace=True)
    mode: Literal["template", "free"]
    template_id: Id | None = None
    title: Name
    prompt: str = Field(min_length=1, max_length=10000)
    duration_sec: StrictInt | None = None
    spec_key: str | None = None
    ref_asset_ids: list[Id] = Field(default_factory=list, max_length=12)


def details(row, task):
    return {
        "id": row.id, "task_id": task.task_id, "app_code": task.app_code,
        "title": row.request_json["title"], "mode": row.request_json["mode"],
        "status": task.status, "charged_points": money(task.charged_points),
        "result_url": task.outputs[0]["url"] if task.outputs else None, "created_at": row.created_at,
    }


@router.get("/creations")
def creations(app_code: CreativeApp, db: DB, user: Principal):
    query = select(Creation, Task).join(Task).where(
        Creation.merchant_id == user.merchant_id, Task.merchant_id == user.merchant_id, Task.app_code == app_code)
    agent_id = history_agent_id(db, user)
    if agent_id is not None:
        query = query.where(Task.agent_id == agent_id)
    return [details(row, task) for row, task in db.execute(query.order_by(Creation.id.desc()))]


@router.post("/creations")
def create(app_code: CreativeApp, body: CreateIn, db: DB, user: Principal):
    template = None
    if body.mode == "template":
        if body.template_id is None:
            fail(40001, "请选择模板")
        template = db.get(CreativeTemplate, body.template_id)
        if not template or not template.enabled or template.app_code != app_code:
            fail(40001, "模板不属于本应用或已下架")
    elif body.template_id is not None:
        fail(40001, "自由创作无需指定模板")

    # The portal shares one form, including its inactive duration and poster controls.
    # Only the active application's own specification may determine the charge.
    if app_code == "ecom_detail":
        default = "set_6_pages" if template and template.page_count == 6 else "single_poster"
        key = default if body.spec_key is None else body.spec_key
        if key not in ("single_poster", "set_6_pages"):
            fail(40001, "无效的详情图规格")
        pages = 1 if key == "single_poster" else 6
        quantity = 1
    else:
        key = "render"
        quantity = body.duration_sec if "duration_sec" in body.model_fields_set else (
            template.duration_sec if template else 15)
        if quantity is None or not 1 <= quantity <= 30:
            fail(40001, "成片时长必须为 1 至 30 秒")

    if len(set(body.ref_asset_ids)) != len(body.ref_asset_ids):
        fail(40001, "请勿重复选择参考图")
    refs = [assets.asset_path(creative_jobs.get_asset(db, user, asset_id, "image"))
            for asset_id in body.ref_asset_ids]
    matrix.require_space(user.merchant)
    task = creative_jobs.start(db, user, app_code, key, quantity, body.title, ref_count=len(refs))
    request = {**body.model_dump(), "spec_key": key, "template": fields(template) if template else None,
               "duration_sec": quantity if app_code != "ecom_detail" else None}
    row = add(db, Creation(merchant_id=user.merchant_id, task_id=task.task_id, request_json=request))
    for asset_id in body.ref_asset_ids:
        assets.reference(db, user.merchant_id, asset_id, "creative_creation", row.id)

    def produce():
        if app_code == "ecom_detail":
            return creative_media.poster(body.title, body.prompt, pages, refs=refs)
        subtitle = template.style if template else ("探店实拍" if app_code == "shop_review" else "短剧带货")
        return creative_media.video(body.title, body.prompt, quantity, subtitle=subtitle, refs=refs,
                                    preset="warm" if app_code == "shop_review" else "modern")

    return creative_jobs.deliver(db, user, task, details(row, task), produce,
                                 lambda final, current: details(row, current))
