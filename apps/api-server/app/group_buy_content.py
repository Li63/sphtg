"""Group-buy copy, compositions, POI placements and the independent Channels publish log."""
from subprocess import TimeoutExpired
from typing import Literal
from urllib.parse import urlsplit
from uuid import uuid4

from anyio import to_thread
from fastapi import APIRouter, Request
from pydantic import AliasChoices, BaseModel, ConfigDict, Field
from sqlalchemy import ForeignKey, JSON, select
from sqlalchemy.orm import Mapped, mapped_column

from . import assets, matrix, matrix_media
from .billing import Spec, Task, start_task
from .billing_queries import history_agent_id
from .commerce import Id, Name, TenantRow, add, fields, listing, masked, merge_config, owned
from .core import Base, fail, page as paginate
from .group_buy_models import Product, Store
from .identity import DB, Principal

router = APIRouter(prefix="/api/v1/merchant/group-buy", tags=["团购内容与发布"])


class Copywriting(TenantRow, Base):
    __tablename__ = "group_buy_copywritings"
    title: Mapped[str]
    content: Mapped[str]
    product_id: Mapped[int | None] = mapped_column(ForeignKey("group_buy_products.id"))
    topics: Mapped[list] = mapped_column(JSON)


class Video(TenantRow, Base):
    __tablename__ = "group_buy_videos"
    task_id: Mapped[str] = mapped_column(ForeignKey("tasks.task_id"), unique=True)
    request_json: Mapped[dict] = mapped_column(JSON)
    provider: Mapped[str] = mapped_column(default="ffmpeg")


class Poi(TenantRow, Base):
    __tablename__ = "group_buy_pois"
    store_id: Mapped[int] = mapped_column(ForeignKey("group_buy_stores.id"))
    poi_name: Mapped[str]
    category: Mapped[str]
    poi_link: Mapped[str]
    address: Mapped[str]


class PublishTask(TenantRow, Base):
    __tablename__ = "group_buy_publish_tasks"
    agent_id: Mapped[int | None] = mapped_column(ForeignKey("agents.id"))
    task_id: Mapped[str] = mapped_column(unique=True)
    poi_id: Mapped[int] = mapped_column(ForeignKey("group_buy_pois.id"))
    product_id: Mapped[int | None] = mapped_column(ForeignKey("group_buy_products.id"))
    asset_id: Mapped[int] = mapped_column(ForeignKey("assets.id"))
    title: Mapped[str]
    content: Mapped[str]
    status: Mapped[str]
    provider: Mapped[str]


class Miniapp(Base):
    __tablename__ = "group_buy_miniapp"
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), primary_key=True)
    config: Mapped[dict] = mapped_column(JSON)


class Form(BaseModel):
    model_config = ConfigDict(str_strip_whitespace=True, str_max_length=8000)


class CopyIn(Form):
    title: Name = "团购文案"
    content: str = Field(min_length=1, validation_alias=AliasChoices("content", "text", "copywriting"))
    product_id: Id | None = None
    topics: list[Name] = Field(default_factory=list)


class Compose(Form):
    name: Name = Field(default="团购视频", validation_alias=AliasChoices("name", "title", "task_name"))
    quantity: int = Field(default=1, strict=True, ge=1, le=5)
    scripts: list[Name] = Field(default_factory=list, max_length=50)
    product_id: Id | None = None
    copywriting_id: Id | None = None
    intro_asset_id: Id | None = None
    middle_asset_ids: list[Id] = Field(min_length=1, max_length=30)
    outro_asset_id: Id | None = None
    aspect_ratio: Literal["9:16", "16:9", "1:1"] = "9:16"


class PoiIn(Form):
    store_id: Id
    poi_name: Name
    category: str = ""
    poi_link: str = Field(min_length=1, max_length=2048)
    address: str = ""


class PublishIn(Form):
    poi_id: Id
    title: Name = "团购推广"
    product_id: Id | None = None
    copywriting_id: Id | None = None
    asset_id: Id | None = Field(default=None, validation_alias=AliasChoices("asset_id", "video_asset_id"))
    video_id: Id | None = None
    video_task_id: str | None = Field(default=None, validation_alias=AliasChoices("video_task_id", "compose_task_id"))
    content: str = ""


@router.get("/copywritings")
def copies(db: DB, user: Principal, page: int = 1, page_size: int = 20):
    return listing(db, Copywriting, user.merchant_id, page, page_size)


@router.post("/copywritings")
def write_copy(body: CopyIn, db: DB, user: Principal):
    if body.product_id:
        owned(db, Product, user.merchant_id, body.product_id)
    return fields(add(db, Copywriting(merchant_id=user.merchant_id, **body.model_dump())))


@router.get("/videos/compose")
def videos(db: DB, user: Principal, page: int = 1, page_size: int = 20):
    rows = select(Video, Task).join(Task).where(Video.merchant_id == user.merchant_id,
                                               Task.merchant_id == user.merchant_id)
    agent_id = history_agent_id(db, user)
    if agent_id is not None:
        rows = rows.where(Task.agent_id == agent_id)
    return paginate([matrix.creation_data(v, t) for v, t in db.execute(rows.order_by(Video.id.desc()))],
                    page, page_size)


def _input(db, mid, key):
    row = assets.get_asset(db, mid, key)
    if row.media_type not in {"image", "video"}:
        fail(40001, "合成素材仅支持本店的图片或视频")
    return assets.asset_path(row), row.media_type


def _compose(body, db, user):
    mid = user.merchant_id
    keys = [i for i in [body.intro_asset_id, *body.middle_asset_ids, body.outro_asset_id] if i is not None]
    sources = [_input(db, mid, key) for key in keys]
    db.rollback()
    try:
        clips = [matrix_media.Clip.prepare(path, matrix.ClipIn(asset_id=key, media_type=kind, order=i))
                 for i, (key, (path, kind)) in enumerate(zip(keys, sources))]
    except (ValueError, OSError, TimeoutExpired):
        fail(40001, "无法读取合成素材，请检查文件和 FFmpeg")
    if sum(clip.duration_ms for clip in clips) > 600_000:
        fail(40001, "合成视频不能超过 10 分钟")
    if previous := matrix.begin_submission(db):
        return previous
    # Revalidate after releasing the read session for FFprobe, before committing any charge.
    if sources != [_input(db, mid, key) for key in keys]:
        fail(40009, "素材已变更，请重新提交")
    if body.product_id:
        owned(db, Product, mid, body.product_id)
    if body.copywriting_id:
        owned(db, Copywriting, mid, body.copywriting_id)
    spec = db.scalar(select(Spec).filter_by(app_code="group_buy", service_type="video_compose", model_code="ffmpeg"))
    if not spec:
        fail(20005)
    matrix.require_space(user.merchant)
    task = start_task(db, user.merchant, spec, body.quantity)
    task.title = body.name
    data = {**body.model_dump(), "task_name": body.name, "app_code": task.app_code, "service_type": task.service_type,
            "placeholder_clip_orders": [i for i, clip in enumerate(clips) if "video" not in clip.streams]}
    row = add(db, Video(merchant_id=mid, task_id=task.task_id, request_json=data))
    for key in set(keys):
        assets.reference(db, mid, key, "group_buy_video", row.id)
    # Keep the intro and outro fixed. Rotate the middle sequence across variants.
    first = int(body.intro_asset_id is not None)
    last = first + len(body.middle_asset_ids)
    variants = iter(range(body.quantity))

    def render_variant():
        pivot = first + next(variants) % len(body.middle_asset_ids)
        ordered = clips[:first] + clips[pivot:last] + clips[first:pivot] + clips[last:]
        return matrix_media.render(ordered, body.aspect_ratio, None)

    return matrix.produce(db, user.merchant, task, row, "video", body.name + ".mp4",
                          render_variant, output_count=body.quantity)


@router.post("/videos/compose")
async def compose(body: Compose, db: DB, user: Principal, request: Request):
    return await to_thread.run_sync(_compose, body, db, user, limiter=request.app.state.media_workers)


@router.get("/pois")
def pois(db: DB, user: Principal, store_id: int | None = None, page: int = 1, page_size: int = 20):
    return listing(db, Poi, user.merchant_id, page, page_size, Poi.store_id == store_id if store_id else True)


@router.post("/pois")
def new_poi(body: PoiIn, db: DB, user: Principal):
    owned(db, Store, user.merchant_id, body.store_id)
    try:
        link = urlsplit(body.poi_link)
        if link.scheme not in {"http", "https", "weixin"} or not link.hostname:
            fail(40001, "POI 地址无效")
    except ValueError:
        fail(40001, "POI 地址无效")
    return fields(add(db, Poi(merchant_id=user.merchant_id, **body.model_dump())))


@router.get("/publish-tasks")
def published(db: DB, user: Principal, page: int = 1, page_size: int = 20):
    agent_id = history_agent_id(db, user)
    return listing(db, PublishTask, user.merchant_id, page, page_size,
                   PublishTask.agent_id == agent_id if agent_id is not None else True)


def _publish_asset(db, mid, body):
    if sum(value is not None for value in (body.video_id, body.video_task_id, body.asset_id)) != 1:
        fail(40001, "请选择一条团购视频或一个视频素材")
    key = body.asset_id
    if body.video_id or body.video_task_id:
        query = select(Video).filter_by(merchant_id=mid)
        video = db.scalar(query.where(Video.id == body.video_id if body.video_id else Video.task_id == body.video_task_id))
        if not video:
            fail(40004)
        task = db.get(Task, video.task_id)
        if task.status != "completed" or not task.outputs:
            fail(40001, "视频还未合成成功")
        key = task.outputs[0]["asset_id"]
        if assets.get_asset(db, mid, key).url != task.outputs[0]["url"]:
            fail(40004, "原视频已删除")
    asset = assets.get_asset(db, mid, key)
    if asset.media_type != "video":
        fail(40001, "请选择视频素材")
    return asset


@router.post("/publish-tasks")
def publish(body: PublishIn, db: DB, user: Principal):
    mid = user.merchant_id
    poi = owned(db, Poi, mid, body.poi_id)
    if not owned(db, Store, mid, poi.store_id).enabled:
        fail(40001, "挂载门店已停用")
    if body.product_id:
        product = owned(db, Product, mid, body.product_id)
        if product.status != "on_sale" or product.applicable_store_ids and poi.store_id not in product.applicable_store_ids:
            fail(40001, "套餐不适用于挂载门店")
    copy = owned(db, Copywriting, mid, body.copywriting_id) if body.copywriting_id else None
    asset = _publish_asset(db, mid, body)
    row = add(db, PublishTask(merchant_id=mid, agent_id=user.agent_id, task_id="gb_pub_" + uuid4().hex,
                              poi_id=poi.id, product_id=body.product_id, asset_id=asset.id, title=body.title,
                              content=copy.content if copy else body.content, status="success", provider="mock"))
    assets.reference(db, mid, asset.id, "group_buy_publish", row.id)
    return fields(row)


@router.get("/miniapp-config")
def miniapp(db: DB, user: Principal):
    row = db.get(Miniapp, user.merchant_id)
    return masked(row.config) if row else {}


@router.put("/miniapp-config")
def edit_miniapp(body: dict, db: DB, user: Principal):
    row = db.get(Miniapp, user.merchant_id)
    if not row:
        row = add(db, Miniapp(merchant_id=user.merchant_id, config={}))
    row.config = merge_config(row.config, body)
    return masked(row.config)


def seed(db, merchant):
    mid = merchant.id
    if db.get(Miniapp, mid):
        return
    store = db.scalar(select(Store).filter_by(merchant_id=mid, is_branch=False).order_by(Store.id))
    if not store:
        return
    db.add(Miniapp(merchant_id=mid, config={"app_id": "", "page_path": f"/c/group-buy/{mid}",
                                         "bottom_nav": ["团购", "预约", "会员"], "api_config": {}}))
    db.add(Poi(merchant_id=mid, store_id=store.id, poi_name=store.name, category="门店",
               poi_link=f"https://map.qq.com/?q={store.name}", address=store.address))
    db.add(Copywriting(merchant_id=mid, title="周末双人套餐", content=f"周末约上好友，来{store.name}享用双人餐。到店出示团购券即可。",
                       topics=["双人套餐", "周末去哪儿"]))
