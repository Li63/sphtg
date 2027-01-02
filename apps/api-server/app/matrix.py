"""Merchant matrix routes, creation tasks and starter policy."""
from datetime import timedelta
import os
from subprocess import TimeoutExpired
from typing import Annotated, Literal

from anyio import to_thread
from fastapi import APIRouter, Request
from pydantic import Field, StrictBool
from sqlalchemy import func, inspect, select, text

from . import core
from .assets import asset_path, discard_staged, oss_config, reference, register_asset, stage_asset
from .billing import Spec, Task, fail_task, finish_task, quote, start_task
from .billing_queries import history_agent_id
from .core import BusinessError, fail, money, now, page as paginate, project_config
from .matrix_media import Clip, render
from .matrix_models import (
    Account, Conversation, Generation, Mashup, MatrixPolicy, MatrixScriptDraft, PublishItem, PublishPlan, PublishRecord,
)
from .matrix_provider import generate_media, provider_name
from .matrix_publish import (
    DB, Form, Id, Name, User, add, ensure_media, owned, router as publish_router,
    run_due_plans as run_due_plans,
)

router = APIRouter(prefix="/api/v1/merchant/matrix", tags=["短视频矩阵"])
router.include_router(publish_router)


def migrate_history(db):
    """Add ownership snapshots on v1 databases. Unknown provenance stays hidden from agents."""
    from .live_models import Clip as LiveClip, Reply

    schema = inspect(db.connection())
    for model in (LiveClip, Reply, PublishPlan, PublishRecord):
        table = model.__tablename__
        if not any(col["name"] == "agent_id" for col in schema.get_columns(table)):
            db.execute(text(f"ALTER TABLE {table} ADD COLUMN agent_id INTEGER REFERENCES agents(id)"))

    migrate_accounts(db)


def migrate_accounts(db):
    columns = {col["name"] for col in inspect(db.connection()).get_columns("matrix_accounts")}
    for name, spec in (
        ("auth_mode", "VARCHAR NOT NULL DEFAULT 'demo'"),
        ("browser_profile_name", "VARCHAR NOT NULL DEFAULT ''"),
        ("cookie_blob", "VARCHAR NOT NULL DEFAULT ''"),
        ("cookie_updated_at", "VARCHAR"),
        ("cookie_status", "VARCHAR NOT NULL DEFAULT 'unbound'"),
    ):
        if name not in columns:
            db.execute(text(f"ALTER TABLE matrix_accounts ADD COLUMN {name} {spec}"))


def recover_pending_tasks(db):
    """Finish interrupted precharges and replace the pending response in the same transaction."""
    try:
        seconds = int(os.getenv("LAIKE_PENDING_TASK_TIMEOUT_SEC", "900"))
        cutoff = now() - timedelta(seconds=seconds if seconds > 0 else 900)
    except (ValueError, OverflowError):
        cutoff = now() - timedelta(seconds=900)
    eligible = Task.app_code.in_({"matrix", *core.CREATIVE_APPS}) | (
        (Task.app_code == "group_buy") & (Task.service_type == "video_compose")
    )
    overdue = select(Task).where(
        eligible, Task.status == "pending", Task.created_at < cutoff.isoformat(timespec="seconds"),
    ).with_for_update(skip_locked=True)
    count = 0
    for task in db.scalars(overdue):
        reason = "媒体任务超时中断，已全额退回预扣算力"
        fail_task(db, task, reason)
        owner = db.get(core.Merchant, task.merchant_id)
        receipt = db.get(core.Receipt, (str(owner.user_id), task.idempotency_key))
        if receipt and (receipt.payload.get("data") or {}).get("task_id") == task.task_id:
            receipt.status = 400
            receipt.payload = {"code": 40001, "message": reason, "data": {"task_id": task.task_id}}
        count += 1
    return count


def seed(db):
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
    bgm_style: Literal["none", "upbeat", "warm", "cinematic"] = "none"
    subtitle_preset: Literal["modern", "warm", "tech_blue"] = "modern"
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


def script_drafts(mid, agent_id):
    drafts = select(MatrixScriptDraft).filter_by(merchant_id=mid)
    if agent_id is not None:
        drafts = drafts.filter_by(agent_id=agent_id)
    return drafts


@router.get("/conversations")
def conversations(db: DB, user: User, page: int = 1, page_size: int = 20):
    agent_id = history_agent_id(db, user)
    drafts = script_drafts(user.merchant_id, agent_id)
    query = select(Conversation).where(Conversation.merchant_id == user.merchant_id)
    history = select(Generation, Task).join(Task).where(
        Generation.merchant_id == user.merchant_id, Task.merchant_id == user.merchant_id,
    )
    if agent_id is not None:
        history = history.where(Task.agent_id == agent_id)
        query = query.where(Conversation.id.in_(history.with_only_columns(Generation.conversation_id)) |
                            Conversation.id.in_(drafts.with_only_columns(MatrixScriptDraft.conversation_id)))
    rows = db.scalars(query.order_by(Conversation.id.desc()))
    result = paginate([conversation_data(row) for row in rows], page, page_size)
    selected = {item["id"]: item for item in result["items"]}
    for draft in db.scalars(drafts.where(MatrixScriptDraft.conversation_id.in_(selected))):
        selected[draft.conversation_id].update(generations=[], mode="video", last_prompt=draft.script_text)
    history = history.where(Generation.conversation_id.in_(selected)).order_by(Generation.id)
    for generation, task in db.execute(history):
        item = selected[generation.conversation_id]
        if agent_id is not None and "generations" not in item:
            # A conversation may span multiple agents. Its original title contains the first prompt.
            item.update(title=generation.request_json["prompt"][:40], created_at=generation.created_at)
        item.setdefault("generations", []).append(creation_data(generation, task))
        item.update(mode=generation.request_json["mode"], last_prompt=generation.request_json["prompt"])
    return result


@router.get("/conversations/{id}")
def conversation(id: int, db: DB, user: User):
    row = owned(db, Conversation, user.merchant_id, id)
    agent_id = history_agent_id(db, user)
    history = select(Generation, Task).join(Task).where(
        Generation.merchant_id == user.merchant_id, Generation.conversation_id == id,
        Task.merchant_id == user.merchant_id,
    )
    if agent_id is not None:
        history = history.where(Task.agent_id == agent_id)
    turns = [creation_data(g, t) for g, t in db.execute(history.order_by(Generation.id))]
    result = conversation_data(row)
    draft = db.scalar(script_drafts(user.merchant_id, agent_id).filter_by(conversation_id=id))
    if draft:
        result.update(mode="video", last_prompt=turns[-1]["prompt"] if turns else draft.script_text)
    elif agent_id is not None:
        if not turns:
            fail(40004)
        result.update(title=turns[0]["prompt"][:40], created_at=turns[0]["created_at"])
    return {**result, "generations": turns}


def require_space(merchant):
    if merchant.used_bytes + merchant.reserved_bytes >= merchant.storage_limit_mb * 1024 * 1024:
        fail(20004)


def begin_submission(db):
    """Recheck the receipt inside the writer transaction, after any unlocked media probing."""
    db.rollback()
    core.begin(db)
    slot, digest = db.info["submission"]
    previous = core.prior_receipt(db, slot, digest)
    if previous:
        payload = previous.payload
        if payload["code"]:
            fail(payload["code"], payload["message"], payload["data"])
        return payload["data"]


def produce(db, merchant, task, row, media_type, name, producer, *, output_count=1):
    def files():
        for index in range(output_count):
            label = name if output_count == 1 else f"{index + 1}-{name}"
            yield label, media_type, producer()

    return produce_media(db, merchant, task, creation_data(row, task), files,
                         lambda final, current: creation_data(row, current), row.provider, oss_config(db))


def produce_media(db, merchant, task, pending_data, files, complete, provider, config=None):
    """Commit the precharge, render outside the write lock, then settle and update the business row atomically."""
    slot, digest = db.info["submission"]
    mid, task_id = merchant.id, task.task_id
    actor = db.info["actor"]
    pending = {"code": 0, "message": "ok", "data": pending_data}
    db.add(core.Receipt(owner=slot[0], key=slot[1], fingerprint=digest, status=200, payload=pending))
    db.commit()
    db.expunge_all()

    # The immutable input file references were committed above. All costly operations,
    # including writing large files and uploading to OSS, happen outside both write scopes.
    staged = []
    try:
        for label, kind, content in files():
            staged.append(stage_asset(mid, label, kind, content, config))
        with core.transaction() as final:
            final.info["actor"] = actor
            current = final.get(Task, task_id)
            if current.status != "pending":
                fail(40009, "任务已结束")
            owner = final.get(core.Merchant, mid)
            outputs = []
            for item in staged:
                asset = register_asset(final, owner, item)
                outputs.append({"asset_id": asset.id, "url": asset.url, "media_type": asset.media_type,
                                "name": asset.name, "size_bytes": asset.size_bytes})
            finish_task(final, current, outputs, provider=provider)
            result = complete(final, current)
            final.get(core.Receipt, slot).payload = {"code": 0, "message": "ok", "data": result}
        return result
    except Exception as exc:
        reason = exc.message if isinstance(exc, BusinessError) else "媒体处理失败，已全额退回算力"
        error = BusinessError(exc.code if isinstance(exc, BusinessError) else 40001, reason, {"task_id": task_id})
        # A failed settlement has rolled back. Refund the committed precharge in a clean session.
        with core.transaction() as final:
            final.info["actor"] = actor
            current = final.get(Task, task_id)
            if current.status == "pending":
                fail_task(final, current, reason)
                receipt = final.get(core.Receipt, slot)
                receipt.payload = {"code": error.code, "message": reason, "data": error.data}
                receipt.status = error.status
            elif current.status == "failed":
                # A timeout scan may have completed while this worker was rendering.
                error = BusinessError(40001, current.failure_reason, {"task_id": task_id})
        for item in staged:
            discard_staged(item, config)
        raise error from None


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
async def generate(body: GenerateIn, db: DB, user: User, request: Request):
    return await to_thread.run_sync(_generate, body, db, user, limiter=request.app.state.media_workers)


def _generate(body, db, user):
    if previous := begin_submission(db):
        return previous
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
    history = select(Mashup, Task).join(Task).where(
        Mashup.merchant_id == user.merchant_id, Task.merchant_id == user.merchant_id,
    ).order_by(Mashup.id.desc())
    agent_id = history_agent_id(db, user)
    if agent_id is not None:
        history = history.where(Task.agent_id == agent_id)
    return paginate([creation_data(row, task) for row, task in db.execute(history)], page, page_size)


@router.post("/mashups")
async def mashup(body: MashupIn, db: DB, user: User, request: Request):
    return await to_thread.run_sync(_mashup, body, db, user, limiter=request.app.state.media_workers)


def _mashup(body, db, user):
    mid = user.merchant_id
    if len({c.order for c in body.clips}) != len(body.clips):
        fail(40001, "片段顺序不能重复")
    body.clips.sort(key=lambda c: c.order)
    # ffprobe may be slow. Probe before acquiring the writer, then revalidate the exact paths.
    paths = [asset_path(ensure_media(db, mid, c.asset_id, c.media_type)) for c in body.clips]
    db.rollback()
    try:
        clips = [Clip.prepare(path, c) for path, c in zip(paths, body.clips)]
    except ValueError as exc:
        fail(40001, str(exc))
    except (OSError, TimeoutExpired):
        fail(40001, "无法读取媒体，请检查 FFmpeg 和 FFprobe 安装")
    if previous := begin_submission(db):
        return previous
    spec = db.scalar(select(Spec).where(
        Spec.app_code == "matrix", Spec.service_type == "mashup", Spec.model_code == "ffmpeg"
    ))
    if not spec:
        fail(20005)
    require_space(user.merchant)
    for path, clip in zip(paths, body.clips):
        if asset_path(ensure_media(db, mid, clip.asset_id, clip.media_type)) != path:
            fail(40009, "素材已变更，请重新提交")
    bgm = asset_path(ensure_media(db, mid, body.bgm_asset_id, "audio")) if body.bgm_asset_id else None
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
                   lambda: render(clips, body.aspect_ratio, bgm, body.bgm_style, body.subtitle_preset, body.name))


class StudioInput(GenerateIn):
    prompt: str = Field(default='', max_length=10000)
    aspect_ratio: str = '9:16'
    resolution: str = '720p'
    channel_id: Id | None = None
    quote_id: str | None = Field(default=None, max_length=100)
    generation_mode: Literal['text', 'reference_images', 'first_last_frame'] | None = None
    first_frame_asset_id: Id | None = None
    last_frame_asset_id: Id | None = None
    generate_audio: StrictBool | None = None
    extra_notes: str = Field(default='', max_length=4000)
    draft_id: Id | None = None


@router.get('/studio/models')
def studio_models(db: DB, user: User, duration_sec: int = 15):
    from . import ai_providers, creative_media, creative_pricing
    core.check_app(db, user.merchant, 'matrix')
    result, capabilities = [], {}
    for code, capability in (('video_gen', 'video_gen'), ('product_image', 'image_gen')):
        try:
            core.check_app(db, user.merchant, code)
            catalog = ai_providers.model_catalog(db, user.merchant, code, capability, demo=creative_media.demo_environment())
            priced = creative_pricing.priced_catalog(db, user.merchant, code, catalog, duration=max(1, min(60, duration_sec)))
            items = [{**item, 'service_type': capability, 'mode': 'video' if capability == 'video_gen' else 'image',
                      'aspect_ratios': item.get('ratios', []), 'spec_label': item['label']} for item in priced['models']]
            capabilities[capability] = {'models': items, 'status': 'available' if items else 'unavailable',
                                       'message': '' if items else '暂无可用的视频模型' if capability == 'video_gen' else '暂无可用的图片模型'}
            result.extend(items)
        except core.BusinessError as exc:
            capabilities[capability] = {'models': [], 'status': 'unavailable', 'code': exc.code, 'message': exc.message}
    return {'models': result, 'capabilities': capabilities}


@router.post('/studio/quote')
def studio_quote(body: StudioInput, db: DB, user: User):
    from . import creative_pricing
    return creative_pricing.issue(db, user.merchant, 'video_gen' if body.mode == 'video' else 'product_image',
                                  body.model_dump(), permission_app='matrix')


@router.post('/studio/generations')
async def studio_generate(body: StudioInput, db: DB, user: User, request: Request):
    return await to_thread.run_sync(_studio_generate, body, db, user, limiter=request.app.state.media_workers)


def _studio_generate(body, db, user):
    from . import ai_providers, ai_inference, creative_media, creative_pricing, assets
    from .creative_capabilities import resolve_image_paths
    if previous := begin_submission(db):
        return previous
    core.check_app(db, user.merchant, 'matrix')
    if not body.prompt.strip() or not body.quote_id:
        fail(40001, '请填写创作内容并确认报价')
    code = 'video_gen' if body.mode == 'video' else 'product_image'
    confirmed = creative_pricing.validate(db, user.merchant, code, body.quote_id, body.model_dump(), permission_app='matrix')
    if body.conversation_id:
        conversation(body.conversation_id, db, user)
    config = ai_providers.runtime_config(db, user.merchant, code, 'video_gen' if body.mode == 'video' else 'image_gen',
        demo=creative_media.demo_environment(), channel_id=body.channel_id, use_channels=body.channel_id is not None)
    images = resolve_image_paths(db, user.merchant, body.model_dump())
    for aid in images:
        assets.check_product_access(db, user, aid)
    spec = next((m for m in config.get('models_json', []) if m['id'] == body.model_code), {})
    config = {**config, 'default_model': body.model_code, 'model_spec': spec,
              'reference_paths': [images[aid] for aid in body.ref_asset_ids],
              'first_frame_path': images.get(body.first_frame_asset_id), 'last_frame_path': images.get(body.last_frame_asset_id)}
    require_space(user.merchant)
    tariff = db.get(Spec, confirmed.pricing['spec_id'])
    task = start_task(db, user.merchant, tariff, confirmed.pricing['billable_quantity'], pricing_snapshot=confirmed.pricing)
    task.app_code, task.title, task.model_code = 'matrix', body.prompt[:40], body.model_code
    confirmed.task_id = task.task_id
    if not body.conversation_id:
        body.conversation_id = add(db, Conversation(merchant_id=user.merchant_id, title=body.prompt[:40])).id
    params = {**body.model_dump(), **confirmed.parameters, 'mode': body.mode, 'conversation_id': body.conversation_id}
    row = add(db, Generation(merchant_id=user.merchant_id, task_id=task.task_id, request_json=params,
                             conversation_id=body.conversation_id, provider=config['provider_type']))
    for aid in images:
        reference(db, user.merchant_id, aid, 'generation', row.id)
    def render_studio():
        request = {**params, 'prompt': body.prompt + ('\n补充要求：' + body.extra_notes if body.extra_notes else '')}
        if config['provider_type'] == 'local_demo':
            from .matrix_provider import mock_media
            request['resolution'] = '720p' if body.mode == 'video' else '1K'
            return mock_media(request, list(images.values()))
        if body.mode == 'video':
            return ai_inference.generate_video(config, request)
        return ai_inference.generate_image({**config, 'aspect_ratio': body.aspect_ratio}, request['prompt'])
    return produce(db, user.merchant, task, row, body.mode, task.task_id + ('.mp4' if body.mode == 'video' else '.png'), render_studio)
