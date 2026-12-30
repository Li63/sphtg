"""P0 live studio merchant API. The mobile and OBS transports live in live_device."""
from collections import Counter
from datetime import timedelta
from typing import Annotated, Literal
from functools import lru_cache

from fastapi import APIRouter, Body, Depends, Request
from pydantic import BaseModel, ConfigDict, Field, PositiveInt, StringConstraints, ValidationError
from sqlalchemy import delete, select
from sqlalchemy.orm import Session
from starlette.datastructures import UploadFile
from starlette.concurrency import run_in_threadpool

from .assets import asset_path, get_asset, unreference
from .billing_models import Task
from .billing_queries import history_agent_id
from .core import Actor, Merchant, actor, fail, money, now, page as paginate, project_config, session
from .live_device import configuration_changed, router as device_router
from .live_models import (AudioGroup, Clip, Config, Device, KeywordGroup, Product, Reply, Reuse, Scene,
                          Usage, Voice, add, owned, public, records)
from .live_service import (BAILIAN_VOICES, DEFAULTS, SceneEngine, knowledge_sections, metered,
                           settings, standard_audio, store_clip, voice_target)
from .providers import MockLive, mock_audio, provider

router = APIRouter()
router.include_router(device_router)
ROOT = "/api/v1/merchant/live"
DB = Annotated[Session, Depends(session)]
User = Annotated[Actor, Depends(actor)]
PlayMode = Literal["sequential", "random"]
Match = Literal["contains", "exact"]
Interrupt = Literal["natural_pause", "after_clip", "immediate"]
ClipType = Literal["loop", "product", "reply"]
Platform = Literal["douyin_normal", "douyin_local", "douyin_shop", "kuaishou_normal",
                   "kuaishou_local", "channels_normal"]
Label = Annotated[str, StringConstraints(strip_whitespace=True, min_length=1)]
Keyword = Annotated[str, StringConstraints(strip_whitespace=True, min_length=1, max_length=30)]


class Input(BaseModel):
    model_config = ConfigDict(str_strip_whitespace=True)


class SceneInput(Input):
    name: Label
    platform_type: Platform
    enabled: bool = True
    remark: str = ""
    play_mode: PlayMode = "sequential"
    group_interval_sec: int = Field(default=0, ge=0)
    script_group_ids: list[PositiveInt] = Field(default_factory=list, max_length=100)
    product_ids: list[PositiveInt] = []
    keyword_group_ids: list[PositiveInt] = []
    ai_reply_enabled: bool = False
    interrupt_mode: Interrupt = "natural_pause"


class GroupInput(Input):
    name: Label
    clip_type: ClipType
    clip_ids: list[PositiveInt] = Field(min_length=1)
    play_mode: PlayMode = "sequential"


class ProductInput(Input):
    position: PositiveInt
    title: Label
    price_text: str = ""
    audio_group_id: PositiveInt
    enabled: bool = True


class KeywordInput(Input):
    name: Label
    keywords: list[Keyword] = Field(min_length=1, max_length=20)
    match_type: Match = "contains"
    priority: int = 5
    replies: list[Label] = Field(min_length=1)
    enabled: bool = True


class ConfigInput(Input):
    ai_reply_enabled: bool
    voice_spec: Label
    store_knowledge: str
    style_prompt: str
    fallback_reply: Label
    avoid_keywords: list[Label]
    avoid_match_type: Match
    reply_delay_sec: int = Field(ge=0)
    max_reply_chars: PositiveInt
    preload_next_audio: bool
    reply_interrupt_mode: Interrupt


class ClipInput(Input):
    name: Label = "直播语音"
    clip_type: ClipType
    text: str = ""
    asset_id: PositiveInt | None = None
    voice_spec: Label | None = None


class Rehearsal(Input):
    scene_id: PositiveInt
    comment_text: str
    nickname: str = "观众"


def parse(schema, data):
    try:
        return schema.model_validate(data)
    except ValidationError:
        fail(40001, "请检查必填字段、类型、数量或长度限制")


def validate_links(db, mid, value):
    if isinstance(value, GroupInput):
        if any(owned(db, Clip, mid, cid).clip_type != value.clip_type for cid in value.clip_ids):
            fail(40001, "同一语音组只能包含同一类型的语音")
    if isinstance(value, ProductInput):
        if owned(db, AudioGroup, mid, value.audio_group_id).clip_type != "product":
            fail(40001, "商品必须关联商品讲解语音组")
    if isinstance(value, SceneInput):
        products = [owned(db, Product, mid, pid) for pid in value.product_ids]
        if not value.script_group_ids and not any(p.enabled for p in products):
            fail(40001, "场景至少需要一组循环话术或一个启用的直播商品")
        for gid in value.script_group_ids:
            if owned(db, AudioGroup, mid, gid).clip_type != "loop":
                fail(40001, "场景话术只能使用循环话术语音组")
        for gid in value.keyword_group_ids:
            owned(db, KeywordGroup, mid, gid)


def check_references(db, mid, row):
    if isinstance(row, Clip):
        linked = any(row.id in group.clip_ids for group in records(db, AudioGroup, mid))
    elif isinstance(row, AudioGroup):
        linked = (any(row.id in scene.script_group_ids for scene in records(db, Scene, mid))
                  or any(row.id == p.audio_group_id for p in records(db, Product, mid)))
    elif isinstance(row, Product):
        linked = any(row.id in scene.product_ids for scene in records(db, Scene, mid))
    elif isinstance(row, KeywordGroup):
        linked = any(row.id in scene.keyword_group_ids for scene in records(db, Scene, mid))
    else:
        linked = False
    if linked:
        fail(40001, "该资源仍在使用中，请先解除关联")


def register(path, model, schema=None):
    """Contract uses collection URLs. PUT and DELETE identify the record by body or query id."""
    route = ROOT + "/" + path

    @router.get(route, name="live_list_" + path)
    def listing(db: DB, user: User, page: int = 1, page_size: int = 20, keyword: str = "",
                enabled: bool | None = None, platform_type: Platform | None = None,
                clip_type: ClipType | None = None, id: int | None = None):
        stmt = select(model).where(model.merchant_id == user.merchant_id)
        if model is Clip:
            agent_id = history_agent_id(db, user)
            if agent_id is not None:
                stmt = stmt.where(Clip.agent_id == agent_id)
        if id is not None:
            stmt = stmt.where(model.id == id)
        rows = db.scalars(stmt.order_by(model.id.desc())).all()
        if id is not None and not rows:
            fail(40004, "直播资源不存在")
        filters = {"platform_type": platform_type, "enabled": enabled, "clip_type": clip_type}
        result = []
        for row in rows:
            if any(v is not None and getattr(row, key, None) != v for key, v in filters.items()):
                continue
            data = public(row)
            if user.impersonated_by:
                data.pop("pair_code", None)
            if keyword and not any(keyword in data.get(k, "") for k in ("name", "remark", "title", "text")):
                continue
            result.append(data)
        return paginate(result, page, page_size)

    @router.delete(route, name="live_delete_" + path)
    def remove(db: DB, user: User, id: PositiveInt | None = None, body: dict | None = Body(None)):
        mid = user.merchant_id
        key = id or (body or {}).get("id")
        if type(key) is not int or key < 1:
            fail(40001, "请指定需要删除的记录")
        row = owned(db, model, mid, key)
        check_references(db, mid, row)
        if model is Scene:
            db.execute(delete(Device).filter_by(merchant_id=mid, scene_id=row.id))
            configuration_changed(db, mid, row.id, stop=True)
        elif model is Clip:
            unreference(db, mid, "live_audio_clip", row.id)
        db.delete(row)
        db.flush()
        return {"id": key}

    if model is Scene:
        @router.delete(route + "/{id}", include_in_schema=False)
        def delete_scene(id: PositiveInt, db: DB, user: User):
            return remove(db, user, id, None)

    if schema is None:
        return

    @router.post(route, name="live_create_" + path)
    def create(db: DB, user: User, body: schema):
        if model is Scene and "interrupt_mode" not in body.model_fields_set:
            body.interrupt_mode = settings(db, user.merchant_id)["reply_interrupt_mode"]
        validate_links(db, user.merchant_id, body)
        return public(add(db, model, user.merchant_id, **body.model_dump()))

    @router.put(route, name="live_update_" + path)
    def update(db: DB, user: User, body: dict, id: PositiveInt | None = None):
        mid = user.merchant_id
        key = id or body.get("id")
        if type(key) is not int or key < 1:
            fail(40001, "请指定需要更新的记录")
        row = owned(db, model, mid, key)
        value = parse(schema, {**public(row), **body})
        validate_links(db, mid, value)
        if model is AudioGroup and row.clip_type != value.clip_type:
            check_references(db, mid, row)
        if model is Product and row.enabled and not value.enabled:
            for scene in records(db, Scene, mid):
                if key in scene.product_ids and not scene.script_group_ids and not any(
                    owned(db, Product, mid, pid).enabled for pid in scene.product_ids if pid != key
                ):
                    fail(40001, "停用后关联场景将没有可播放内容")
        for field, val in value.model_dump().items():
            setattr(row, field, val)
        db.flush()
        configuration_changed(db, mid, row.id if model is Scene else None, stop=model is Scene and not row.enabled)
        return public(row)

    if model is Scene:
        @router.put(route + "/{id}", include_in_schema=False)
        def edit_scene(id: PositiveInt, db: DB, user: User, body: dict):
            return update(db, user, body, id)


register("scenes", Scene, SceneInput)
register("audio-clips", Clip)
register("audio-groups", AudioGroup, GroupInput)
register("products", Product, ProductInput)
register("keyword-groups", KeywordGroup, KeywordInput)


@router.post(ROOT + "/scenes/{id}/copy")
def copy_scene(id: int, db: DB, user: User):
    original = owned(db, Scene, user.merchant_id, id)
    value = parse(SceneInput, public(original))
    validate_links(db, user.merchant_id, value)
    value.name += "（副本）"
    return public(add(db, Scene, user.merchant_id, **value.model_dump()))


@router.get(ROOT + "/config")
def config(db: DB, user: User):
    return settings(db, user.merchant_id)


@router.put(ROOT + "/config")
def update_config(body: dict, db: DB, user: User):
    mid = user.merchant_id
    data = parse(ConfigInput, {**settings(db, mid), **body})
    voice_target(db, user.merchant, data.voice_spec)
    row = db.scalar(select(Config).filter_by(merchant_id=mid))
    if row:
        row.settings = data.model_dump()
    else:
        add(db, Config, mid, settings=data.model_dump())
    db.flush()
    configuration_changed(db, mid)
    return data.model_dump()


def require_key(db):
    if not db.info.get("idempotency_key"):
        fail(40001, "请提供 X-Idempotency-Key 幂等请求头")


@router.post(ROOT + "/config/ai-polish")
def polish(body: dict, db: DB, user: User):
    require_key(db)
    text = body.get("raw_text", body.get("store_knowledge", body.get("text", settings(db, user.merchant_id)["store_knowledge"])))
    if not isinstance(text, str) or not text.strip():
        fail(40001, "请提供需要整理的门店资料")
    result = metered(db, user.merchant, "script_gen", "config",
                     lambda api: {"store_knowledge": knowledge_sections(api.polish(text))})
    return {**result, "polished_text": result["store_knowledge"], "charged_points": result["billed_points"]}


def voices_for(db, mid):
    return ([{"id": v["id"], "display_name": v["label"], "voice_spec": "builtin:" + v["id"], "voice_type": "builtin"}
             for v in BAILIAN_VOICES] +
            [{"id": v.id, "display_name": v.name + ("（模拟）" if v.is_mock else ""), "is_mock": v.is_mock,
              "voice_spec": f"cloned:{v.id}", "voice_type": "cloned"}
             for v in records(db, Voice, mid)])


@router.get(ROOT + "/voices")
def voices(db: DB, user: User, page: int = 1, page_size: int = 20):
    return paginate(voices_for(db, user.merchant_id), page, page_size)


async def audio_input(request, db, mid):
    if request.headers.get("content-type", "").startswith("multipart/form-data"):
        async with request.form() as form:
            fields = dict(form)
            upload = fields.pop("file", None)
            if not isinstance(upload, UploadFile):
                fail(40001, "请提供音频文件")
            return fields, await upload.read(), None
    try:
        fields = await request.json()
    except ValueError:
        fail(40001, "请求内容格式错误")
    if not isinstance(fields, dict):
        fail(40001, "请提供音频信息")
    if "asset_id" in fields and fields["asset_id"] is not None:
        if type(fields["asset_id"]) is not int:
            fail(40001, "请选择音频素材")
        asset = get_asset(db, mid, fields["asset_id"])
        if asset.media_type != "audio":
            fail(40001, "请选择音频素材")
        return fields, asset_path(asset).read_bytes(), asset
    return fields, None, None


@router.post(ROOT + "/voices/clone")
async def clone(request: Request, db: DB, user: User):
    require_key(db)
    fields, content, _ = await audio_input(request, db, user.merchant_id)
    is_mock = isinstance(provider(db, user.merchant), MockLive)
    if content is None and is_mock:
        # The P0 demo form submits a name only. Never send placeholder audio to Bailian.
        sample = b""
    else:
        sample = await run_in_threadpool(standard_audio, content, clone=True)
    name = fields.get("name", "克隆音色")
    if not isinstance(name, str) or not name.strip():
        fail(40001, "请填写音色名称")

    def enroll(api):
        voice = add(db, Voice, user.merchant_id, name=name.strip(), provider_voice_id=api.clone(name, sample), is_mock=is_mock,
                    service_source=project_config(db, user.merchant, "live")["service_source"])
        return {"id": voice.id, "name": voice.name, "voice_spec": f"cloned:{voice.id}", "voice_type": "cloned", "is_mock": is_mock}

    return await run_in_threadpool(metered, db, user.merchant, "voice_clone", "voices", enroll)


@router.post(ROOT + "/audio-clips")
async def create_clip(request: Request, db: DB, user: User):
    fields, upload, asset = await audio_input(request, db, user.merchant_id)
    value = parse(ClipInput, fields)
    if upload is not None:
        audio = await run_in_threadpool(standard_audio, upload)
        # Link an existing source file directly if it already meets the playback format.
        return await run_in_threadpool(store_clip, db, user.merchant, value.name, value.clip_type, audio,
                                       value.text, asset=asset if upload == audio else None)
    if not value.text:
        fail(40001, "请上传语音或填写配音内容")
    require_key(db)
    voice = value.voice_spec or settings(db, user.merchant_id)["voice_spec"]
    target = voice_target(db, user.merchant, voice)
    def synthesize(api):
        return store_clip(db, user.merchant, value.name, value.clip_type,
                          api.tts(value.text, target), value.text, voice)

    return await run_in_threadpool(metered, db, user.merchant, "tts", "audio-clips", synthesize,
                                   voice_spec=voice)


@router.post(ROOT + "/test-reply")
async def test_reply(body: Rehearsal, db: DB, user: User):
    scene = owned(db, Scene, user.merchant_id, body.scene_id)
    engine = SceneEngine(db, user.merchant, scene, "test", with_audio=False)
    return await engine.reply(body.comment_text, body.nickname)


@router.get(ROOT + "/reply-library")
def reply_library(db: DB, user: User, scene_id: int | None = None, page: int = 1, page_size: int = 20):
    if scene_id is not None:
        owned(db, Scene, user.merchant_id, scene_id)
    stmt = select(Reply).where(Reply.merchant_id == user.merchant_id)
    agent_id = history_agent_id(db, user)
    if agent_id is not None:
        stmt = stmt.where(Reply.agent_id == agent_id)
    if scene_id is not None:
        stmt = stmt.where(Reply.scene_id == scene_id)
    rows = db.scalars(stmt.order_by(Reply.id.desc()))
    return paginate([public(row) for row in rows], page, page_size)


def usage_history(db, user):
    stmt = select(Usage).where(Usage.merchant_id == user.merchant_id)
    agent_id = history_agent_id(db, user)
    if agent_id is not None:
        stmt = stmt.join(Task, Task.task_id == Usage.task_id).where(
            Task.merchant_id == user.merchant_id, Task.agent_id == agent_id)
    return db.scalars(stmt.order_by(Usage.id.desc()))


@router.get(ROOT + "/ai-usage")
def usage(db: DB, user: User, scene_id: int | None = None, usage_type: str | None = None,
          page: int = 1, page_size: int = 20, start_date: str = "", end_date: str = ""):
    if scene_id is not None:
        owned(db, Scene, user.merchant_id, scene_id)
    rows = []
    for row in usage_history(db, user):
        if scene_id is not None and row.scene_id != scene_id or usage_type and row.usage_type != usage_type:
            continue
        if row.created_at[:10] < start_date or (end_date and row.created_at[:10] > end_date):
            continue
        rows.append({**public(row), "billed_points": money(row.billed_points), "charged_points": money(row.billed_points)})
    return paginate(rows, page, page_size)


@router.get(ROOT + "/overview")
def overview(db: DB, user: User, range: Literal["7d", "30d"] = "7d"):
    mid = user.merchant_id
    days = int(range[:-1])
    day = now().date() - timedelta(days=days - 1)
    counts = Counter()
    success = Counter()
    for row in usage_history(db, user):
        date = row.created_at[:10]
        if date >= day.isoformat():
            counts[date] += 1
            success[date] += row.status == "success"
    hits = sum(item.created_at[:10] >= day.isoformat() for item in records(db, Reuse, mid))
    trend = []
    while len(trend) < days:
        key = day.isoformat()
        trend.append({"date": key, "calls": counts[key], "success": success[key]})
        day += timedelta(days=1)
    return {"total_calls": counts.total(), "reuse_hits": hits,
            "scene_count": len(records(db, Scene, mid)), "voice_count": len(voices_for(db, mid)),
            "audio_group_count": len(records(db, AudioGroup, mid)), "product_count": len(records(db, Product, mid)),
            "keyword_group_count": len(records(db, KeywordGroup, mid)), "trend": trend,
            "success_rate": round(100 * success.total() / counts.total(), 2) if counts else 0}


@lru_cache(maxsize=3)
def _seed_audio(text):
    return mock_audio(text)


def seed(db: Session, coffee: Merchant, window: Merchant):
    mid = window.id
    if db.scalar(select(Scene).filter_by(merchant_id=mid)):
        return
    address = "静界门窗展厅在春华路 18 号，欢迎到店看样窗。"
    knowledge = ("门店名称：静界门窗展厅\n门店地址：春华路 18 号\n营业时间：到店前请先确认\n"
                 "主营业务：门窗展示和上门量尺\n价格说明：需要确认尺寸和型号后才能报价。\n"
                 "活动规则：待补充\n预约/售后说明：周六可以预约量尺，具体时间需要和门店确认。")
    add(db, Config, mid, settings={**DEFAULTS, "ai_reply_enabled": True, "store_knowledge": knowledge,
                                   "avoid_keywords": ["加微信", "返现", "私下交易"], "fallback_reply": "需要确认尺寸、型号和档期，请联系门店核实。"})
    groups = []
    for kind, name, texts in (
        ("loop", "展厅讲解", ["欢迎来到静界门窗展厅。", "接下来为大家介绍样窗的密封结构。"]),
        ("product", "双层窗讲解", ["这款双层玻璃窗，欢迎到店体验隔音效果。"]),
    ):
        clips = [store_clip(db, window, f"{name}{i}", kind, _seed_audio(text), text, "builtin:Cherry")["id"]
                 for i, text in enumerate(texts, 1)]
        groups.append(add(db, AudioGroup, mid, name=name, clip_type=kind, clip_ids=clips, play_mode="sequential"))
    product = add(db, Product, mid, position=1, title="双层玻璃窗", price_text="量尺后报价",
                  enabled=True, audio_group_id=groups[1].id)
    rule = add(db, KeywordGroup, mid, name="展厅地址", enabled=True, priority=10, match_type="contains",
               keywords=["地址", "位置"], replies=[address])
    add(db, Scene, mid, name="静界门窗展厅实景直播", platform_type="douyin_normal", remark="演示场景",
        enabled=True, play_mode="sequential", group_interval_sec=0, script_group_ids=[groups[0].id],
        product_ids=[product.id], keyword_group_ids=[rule.id], ai_reply_enabled=True, interrupt_mode="natural_pause")
