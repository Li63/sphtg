"""Merchant matrix routes, creation tasks and starter policy."""
from datetime import timedelta
from subprocess import TimeoutExpired
from typing import Annotated, Literal

from fastapi import APIRouter
from pydantic import Field
from sqlalchemy import func, select

from .assets import asset_path, reference, save_asset
from .billing import Spec, Task, fail_task, finish_task, quote, start_task
from .core import BusinessError, fail, money, now, page as paginate, project_config
from .matrix_media import Clip, render
from .matrix_models import (
    Account, Conversation, Generation, Mashup, MatrixPolicy, PublishItem, PublishRecord,
)
from .matrix_provider import generate_media, provider_name
from .matrix_publish import (
    DB, Form, Id, Name, User, add, ensure_media, owned, router as publish_router,
    run_due_plans as run_due_plans,
)

router = APIRouter(prefix="/api/v1/merchant/matrix", tags=["短视频矩阵"])
router.include_router(publish_router)


def seed(db, coffee, window):
    db.add(MatrixPolicy(id=1, max_accounts=20, max_total=200,
                        hashtag_limits={"douyin": 5, "kuaishou": 4, "channels": 5}))


class GenerateIn(Form):
    conversation_id: Id | None = None
    mode: Literal["image", "video"]
    prompt: str = Field(min_length=1, max_length=8000)
    model_code: Name
    aspect_ratio: Name
    resolution: Name
    duration_sec: Id | None = None
    ref_asset_ids: list[Id] = Field(default_factory=list)


class ClipIn(Form):
    asset_id: Id
    media_type: Literal["video", "image"]
    start_ms: Annotated[int, Field(strict=True, ge=0)] | None = None
    end_ms: Id | None = None
    display_ms: Id | None = None
    order: int = Field(strict=True, ge=0)


class MashupIn(Form):
    name: Name
    clips: list[ClipIn] = Field(min_length=1)
    aspect_ratio: Literal["9:16", "16:9", "1:1"]
    bgm_asset_id: Id | None = None
    output_count: int = Field(default=1, strict=True, ge=1, le=1)


@router.get("/overview")
def overview(db: DB, user: User):
    def count(model, *conditions):
        return db.scalar(select(func.count()).select_from(model).where(
            model.merchant_id == user.merchant_id, *conditions,
        ))

    start = (now() - timedelta(days=7)).isoformat()
    recent = dict(db.execute(select(PublishRecord.status, func.count()).where(
        PublishRecord.merchant_id == user.merchant_id, PublishRecord.created_at >= start,
    ).group_by(PublishRecord.status)).all())
    return {"account_count": count(Account, Account.status != "unbound"),
            "publish_item_count": count(PublishItem), "generation_count": count(Generation),
            "recent_publish": {"days": 7, "total": sum(recent.values()), "by_status": recent}}


def available_options(spec, provider):
    options = {key: list(spec.options.get(key, [])) for key in ("aspect_ratios", "resolutions", "durations")}
    if provider == "mock":
        options["resolutions"].extend(spec.options.get("mock_resolutions", []))
    return options


@router.get("/models")
def models(db: DB, user: User, page: int = 1, page_size: int = 20):
    provider = provider_name(project_config(db, user.merchant, "matrix"))
    rows = db.scalars(select(Spec).where(
        Spec.app_code == "matrix", Spec.service_type.in_(("image", "video"))
    ).order_by(Spec.id))
    result = []
    for spec in rows:
        priced = spec.status == "active" and spec.base_price_points is not None and spec.base_price_points > 0
        price = quote(db, user.merchant.agent_id, spec, 1)["sale_unit_price"] if priced else None
        result.append({"id": spec.id, "mode": spec.service_type, "model_code": spec.model_code,
                       "spec_key": spec.spec_key, "spec_label": spec.spec_label,
                       "max_ref_images": spec.max_ref_images, "billing_unit": spec.billing_unit,
                       "priced": priced, "unit_price": price, "sale_price_points": price,
                       "service_type": f"{spec.service_type}_gen", "provider": provider,
                       **available_options(spec, provider)})
    return paginate(result, page, page_size)


def conversation_data(row):
    return {"id": row.id, "title": row.title, "created_at": row.created_at}


def creation_data(row, task):
    output = task.outputs[0] if task.outputs else {}
    return {**row.request_json, "id": row.id, "created_at": row.created_at,
            "task_id": row.task_id, "provider": row.provider, "status": task.status,
            "charged_points": money(task.charged_points), "service_source": task.service_source,
            "failure_reason": task.failure_reason, "outputs": task.outputs,
            "asset_id": output.get("asset_id"), "url": output.get("url"),
            "result_asset_id": output.get("asset_id"), "result_url": output.get("url")}


@router.get("/conversations")
def conversations(db: DB, user: User, page: int = 1, page_size: int = 20):
    rows = db.scalars(select(Conversation).where(
        Conversation.merchant_id == user.merchant_id
    ).order_by(Conversation.id.desc()))
    result = paginate([conversation_data(row) for row in rows], page, page_size)
    selected = {item["id"]: item for item in result["items"]}
    history = db.execute(select(Generation, Task).join(Task).where(
        Generation.merchant_id == user.merchant_id, Task.merchant_id == user.merchant_id,
        Generation.conversation_id.in_(selected),
    ).order_by(Generation.id))
    for generation, task in history:
        item = selected[generation.conversation_id]
        item.setdefault("generations", []).append(creation_data(generation, task))
        item.update(mode=generation.request_json["mode"], last_prompt=generation.request_json["prompt"])
    return result


@router.get("/conversations/{id}")
def conversation(id: int, db: DB, user: User):
    row = owned(db, Conversation, user.merchant_id, id)
    history = db.execute(select(Generation, Task).join(Task).where(
        Generation.merchant_id == user.merchant_id, Generation.conversation_id == id,
        Task.merchant_id == user.merchant_id,
    ).order_by(Generation.id))
    return {**conversation_data(row), "generations": [creation_data(g, t) for g, t in history]}


def require_space(merchant):
    if merchant.used_bytes + merchant.reserved_bytes >= merchant.storage_limit_mb * 1024 * 1024:
        fail(20004)


def produce(db, merchant, task, row, media_type, name, producer):
    """Keep a failed task and its full refund, but never commit a partial output."""
    try:
        with db.begin_nested():
            content = producer()
            asset = save_asset(db, merchant, name, media_type, content)
    except Exception as exc:
        reason = exc.message if isinstance(exc, BusinessError) else "媒体处理失败，已全额退回算力"
        fail_task(db, task, reason)
        fail(exc.code if isinstance(exc, BusinessError) else 40001, reason,
             {"task_id": task.task_id}, persist=True)
    finish_task(db, task, [{"asset_id": asset.id, "url": asset.url, "media_type": media_type,
                            "name": asset.name, "size_bytes": asset.size_bytes}])
    return creation_data(row, task)


def generation_spec(db, body, provider):
    candidates = db.scalars(select(Spec).where(
        Spec.app_code == "matrix", Spec.service_type == body.mode, Spec.model_code == body.model_code,
    ))
    for spec in candidates:
        options = available_options(spec, provider)
        if body.aspect_ratio not in options["aspect_ratios"]:
            continue
        if body.resolution.upper() not in [s.upper() for s in options["resolutions"]]:
            continue
        if body.mode == "video":
            durations = options["durations"]
            if not durations or (body.duration_sec and body.duration_sec not in durations):
                continue
            body.duration_sec = body.duration_sec or durations[0]
        else:
            # The portal keeps the video control mounted when switching to image mode.
            body.duration_sec = None
        if len(body.ref_asset_ids) > spec.max_ref_images:
            fail(40001, f"此规格最多支持 {spec.max_ref_images} 张参考图")
        return spec
    fail(40001, "不支持的模型、画幅、分辨率或时长")


@router.post("/generations")
def generate(body: GenerateIn, db: DB, user: User):
    mid = user.merchant_id
    config = project_config(db, user.merchant, "matrix")
    spec = generation_spec(db, body, provider_name(config))
    if body.conversation_id:
        owned(db, Conversation, mid, body.conversation_id)
    refs = [asset_path(ensure_media(db, mid, key, "image")) for key in body.ref_asset_ids]
    require_space(user.merchant)
    task = start_task(db, user.merchant, spec, body.duration_sec if spec.billing_unit == "second" else 1)
    if not body.conversation_id:
        body.conversation_id = add(db, Conversation(merchant_id=mid, title=body.prompt[:40])).id
    row = add(db, Generation(merchant_id=mid, task_id=task.task_id, request_json=body.model_dump(),
                             conversation_id=body.conversation_id, provider=provider_name(config)))
    for key in set(body.ref_asset_ids):
        reference(db, mid, key, "generation", row.id)
    ext = "mp4" if body.mode == "video" else "png"
    return produce(db, user.merchant, task, row, body.mode, f"{task.task_id}.{ext}",
                   lambda: generate_media(config, row.request_json, refs))


@router.get("/mashups")
def mashups(db: DB, user: User, page: int = 1, page_size: int = 20):
    history = db.execute(select(Mashup, Task).join(Task).where(
        Mashup.merchant_id == user.merchant_id, Task.merchant_id == user.merchant_id,
    ).order_by(Mashup.id.desc()))
    return paginate([creation_data(row, task) for row, task in history], page, page_size)


@router.post("/mashups")
def mashup(body: MashupIn, db: DB, user: User):
    mid = user.merchant_id
    spec = db.scalar(select(Spec).where(
        Spec.app_code == "matrix", Spec.service_type == "mashup", Spec.model_code == "ffmpeg"
    ))
    if not spec:
        fail(20005)
    require_space(user.merchant)
    if len({c.order for c in body.clips}) != len(body.clips):
        fail(40001, "片段顺序不能重复")
    body.clips.sort(key=lambda c: c.order)
    bgm = asset_path(ensure_media(db, mid, body.bgm_asset_id, "audio")) if body.bgm_asset_id else None
    try:
        clips = [Clip.prepare(asset_path(ensure_media(db, mid, c.asset_id, c.media_type)), c)
                 for c in body.clips]
    except ValueError as exc:
        fail(40001, str(exc))
    except (OSError, TimeoutExpired):
        fail(40001, "无法读取媒体，请检查 FFmpeg 和 FFprobe 安装")
    # Bill the combined duration once, rounded up to a whole second.
    seconds = (sum(c.duration_ms for c in clips) + 999) // 1000
    task = start_task(db, user.merchant, spec, seconds if spec.billing_unit == "second" else 1)
    request = body.model_dump()
    request["placeholder_clip_orders"] = [c.order for c, clip in zip(body.clips, clips)
                                          if "video" not in clip.streams]
    row = add(db, Mashup(merchant_id=mid, task_id=task.task_id, request_json=request, provider="ffmpeg"))
    for key in {c.asset_id for c in body.clips} | ({body.bgm_asset_id} if bgm else set()):
        reference(db, mid, key, "mashup", row.id)
    return produce(db, user.merchant, task, row, "video", body.name + ".mp4",
                   lambda: render(clips, body.aspect_ratio, bgm))
