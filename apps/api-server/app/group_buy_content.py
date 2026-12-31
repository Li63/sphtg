"""Group-buy copy, compositions, POI placements and the independent Channels publish log."""
import csv
from io import StringIO
from subprocess import TimeoutExpired
from typing import Literal
from urllib.parse import urlsplit
from uuid import uuid4

from anyio import to_thread
from fastapi import APIRouter, Depends, Request, Response
from pydantic import AliasChoices, BaseModel, ConfigDict, Field, StrictBool
from sqlalchemy import JSON, ForeignKey, MetaData, Table, UniqueConstraint, func, inspect, or_, select, text, update
from sqlalchemy.orm import Mapped, mapped_column
from sqlalchemy.schema import CreateTable, DropTable

from . import assets, matrix, matrix_media
from .billing import Spec, Task, start_task
from .billing_queries import history_agent_id
from .commerce import Id, Name, TenantRow, add, fields, listing, masked, merge_config, owned
from .core import Base, fail, now, page as paginate, stamp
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


class PoiCategory(TenantRow, Base):
    __tablename__ = "group_buy_poi_categories"
    __table_args__ = (UniqueConstraint("merchant_id", "name"),)
    name: Mapped[str]
    sort_order: Mapped[int] = mapped_column(default=0)
    enabled: Mapped[bool] = mapped_column(default=True)


class Poi(TenantRow, Base):
    __tablename__ = "group_buy_pois"
    store_id: Mapped[int] = mapped_column(ForeignKey("group_buy_stores.id"))
    poi_name: Mapped[str]
    category: Mapped[str]
    poi_link: Mapped[str]
    address: Mapped[str]
    category_id: Mapped[int | None] = mapped_column(ForeignKey("group_buy_poi_categories.id"))
    cover_image_url: Mapped[str] = mapped_column(default="")
    description: Mapped[str] = mapped_column(default="")
    remark: Mapped[str] = mapped_column(default="")
    sort_order: Mapped[int] = mapped_column(default=0)
    enabled: Mapped[bool] = mapped_column(default=True)
    miniapp_path: Mapped[str] = mapped_column(default="")
    product_id: Mapped[int | None] = mapped_column(ForeignKey("group_buy_products.id"))
    updated_at: Mapped[str] = mapped_column(default=stamp, onupdate=stamp)


class PublishTask(TenantRow, Base):
    __tablename__ = "group_buy_publish_tasks"
    agent_id: Mapped[int | None] = mapped_column(ForeignKey("agents.id"))
    task_id: Mapped[str] = mapped_column(unique=True)
    poi_id: Mapped[int] = mapped_column(ForeignKey("group_buy_pois.id"))
    product_id: Mapped[int | None] = mapped_column(ForeignKey("group_buy_products.id"))
    asset_id: Mapped[int | None] = mapped_column(ForeignKey("assets.id"))
    video_url: Mapped[str] = mapped_column(default="")
    mount_mode: Mapped[str] = mapped_column(default="platform_video")
    title: Mapped[str]
    content: Mapped[str]
    status: Mapped[str]
    provider: Mapped[str]


class Miniapp(Base):
    __tablename__ = "group_buy_miniapp"
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), primary_key=True)
    config: Mapped[dict] = mapped_column(JSON)


def _nullable_task_asset(conn):
    """SQLite cannot drop NOT NULL in place. Copy every column inside the startup transaction."""
    if conn.dialect.name == "postgresql":
        conn.execute(text("ALTER TABLE group_buy_publish_tasks ALTER COLUMN asset_id DROP NOT NULL"))
        return
    # Retain the actual installation's columns, primary keys, unique constraints and foreign keys.
    old = Table(PublishTask.__tablename__, MetaData(), autoload_with=conn)
    new = old.to_metadata(old.metadata, name="group_buy_publish_tasks_v6")
    new.c.asset_id.nullable = True
    extras = conn.execute(text(
        "SELECT sql FROM sqlite_master WHERE tbl_name='group_buy_publish_tasks' "
        "AND type IN ('index', 'trigger') AND sql IS NOT NULL"
    )).scalars().all()
    conn.execute(CreateTable(new))
    conn.execute(new.insert().from_select(old.c.keys(), select(old)))
    conn.execute(DropTable(old))
    conn.execute(text("ALTER TABLE group_buy_publish_tasks_v6 RENAME TO group_buy_publish_tasks"))
    for ddl in extras:
        conn.exec_driver_sql(ddl)


def migrate(db):
    conn = db.connection()
    schema = inspect(conn)
    columns = {col["name"] for col in schema.get_columns(Poi.__tablename__)}
    for name, definition in {
        "category_id": "INTEGER REFERENCES group_buy_poi_categories(id)",
        "cover_image_url": "TEXT NOT NULL DEFAULT ''", "description": "TEXT NOT NULL DEFAULT ''",
        "remark": "TEXT NOT NULL DEFAULT ''", "sort_order": "INTEGER NOT NULL DEFAULT 0",
        "enabled": "BOOLEAN NOT NULL DEFAULT TRUE", "miniapp_path": "TEXT NOT NULL DEFAULT ''",
        "product_id": "INTEGER REFERENCES group_buy_products(id)", "updated_at": "VARCHAR NOT NULL DEFAULT ''",
    }.items():
        if name not in columns:
            conn.execute(text(f"ALTER TABLE group_buy_pois ADD COLUMN {name} {definition}"))
    if "updated_at" not in columns:
        conn.execute(text("UPDATE group_buy_pois SET updated_at = created_at"))
    if "category_id" not in columns:
        # Keep free-form category labels searchable while adding tenant-owned category IDs.
        legacy = select(Poi.merchant_id, Poi.category).where(Poi.category != "").distinct()
        for mid, name in db.execute(legacy).all():
            category = db.scalar(select(PoiCategory).filter_by(merchant_id=mid, name=name))
            if not category:
                category = add(db, PoiCategory(merchant_id=mid, name=name))
            db.execute(update(Poi).filter_by(merchant_id=mid, category=name)
                       .values(category_id=category.id, updated_at=Poi.updated_at))

    tasks = {col["name"]: col for col in schema.get_columns(PublishTask.__tablename__)}
    if "video_url" not in tasks:
        conn.execute(text("ALTER TABLE group_buy_publish_tasks ADD COLUMN video_url TEXT NOT NULL DEFAULT ''"))
    if "mount_mode" not in tasks:
        conn.execute(text("ALTER TABLE group_buy_publish_tasks ADD COLUMN mount_mode "
                          "VARCHAR NOT NULL DEFAULT 'platform_video'"))
    if not tasks["asset_id"]["nullable"]:
        _nullable_task_asset(conn)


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


class PoiCategoryIn(Form):
    name: Name
    sort_order: int = Field(default=0, strict=True, ge=-2_147_483_648, le=2_147_483_647)
    enabled: StrictBool = True


class CategoryId(Form):
    id: Id


class PoiCategoryEdit(PoiCategoryIn):
    id: Id | None = None
    name: Name | None = None


class PoiIn(Form):
    store_id: Id
    poi_name: Name
    category: str = ""
    poi_link: str = Field(min_length=1, max_length=2048)
    address: str = ""
    category_id: Id | None = None
    cover_image_url: str = Field(default="", max_length=4096)
    description: str = ""
    remark: str = ""
    sort_order: int = Field(default=0, strict=True, ge=-2_147_483_648, le=2_147_483_647)
    enabled: StrictBool = True
    miniapp_path: str = Field(default="", max_length=2048)
    product_id: Id | None = None


class PoiEdit(PoiIn):
    store_id: Id | None = None
    poi_name: Name | None = None
    poi_link: str | None = Field(default=None, min_length=1, max_length=2048)


class PublishIn(Form):
    poi_id: Id
    title: Name = "团购推广"
    product_id: Id | None = None
    copywriting_id: Id | None = None
    asset_id: Id | None = Field(default=None, validation_alias=AliasChoices("asset_id", "video_asset_id"))
    video_url: str = Field(default="", max_length=4096)
    mount_mode: Literal["platform_video", "external_video_link"] | None = None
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


@router.get("/poi-categories")
def poi_categories(db: DB, user: Principal, page: int = 1, page_size: int = 20):
    query = select(PoiCategory).filter_by(merchant_id=user.merchant_id).order_by(PoiCategory.sort_order, PoiCategory.id)
    return paginate([fields(category) for category in db.scalars(query)], page, page_size)


@router.post("/poi-categories")
def new_category(body: PoiCategoryIn, db: DB, user: Principal):
    return fields(add(db, PoiCategory(merchant_id=user.merchant_id, **body.model_dump())))


@router.put("/poi-categories")
@router.put("/poi-categories/{id}")
def edit_category(body: PoiCategoryEdit, db: DB, user: Principal, id: int | None = None):
    key = id or body.id
    changes = body.model_dump(exclude_unset=True, exclude={"id"})
    if not key or (body.id and key != body.id) or not changes or changes.get("name", "") is None:
        fail(40001, "请提供正确的分类编号和修改内容")
    row = owned(db, PoiCategory, user.merchant_id, key)
    if "name" in changes and row.name != changes["name"]:
        db.execute(update(Poi).filter_by(merchant_id=user.merchant_id, category_id=key)
                   .values(category=changes["name"], updated_at=stamp()))
    for field, value in changes.items():
        setattr(row, field, value)
    db.flush()
    return fields(row)


@router.delete("/poi-categories")
@router.delete("/poi-categories/{id}")
def delete_category(db: DB, user: Principal, id: int | None = None, body: CategoryId | None = None):
    key = id or (body and body.id)
    if not key or (body and key != body.id):
        fail(40001, "请指定挂载分类")
    row = owned(db, PoiCategory, user.merchant_id, key)
    if db.scalar(select(Poi.id).filter_by(merchant_id=user.merchant_id, category_id=key).limit(1)):
        fail(40001, "请先移出分类下的挂载地址")
    db.delete(row)
    return {"id": key, "deleted": True}


def _poi_query(user: Principal, store_id: int | Literal[""] | None = None, category: str = "",
               category_id: int | Literal[""] | None = None, enabled: Literal["true", "false", ""] = "",
               keyword: str = ""):
    query = select(Poi).where(Poi.merchant_id == user.merchant_id)
    if store_id not in (None, ""):
        query = query.where(Poi.store_id == store_id)
    if category.strip():
        query = query.where(Poi.category == category.strip())
    if category_id not in (None, ""):
        query = query.where(Poi.category_id == category_id)
    if enabled:
        query = query.where(Poi.enabled == (enabled == "true"))
    if keyword.strip():
        columns = (Poi.poi_name, Poi.category, Poi.poi_link, Poi.address, Poi.description, Poi.remark, Poi.miniapp_path)
        query = query.where(or_(*(column.icontains(keyword.strip(), autoescape=True) for column in columns)))
    return query.order_by(Poi.sort_order, Poi.id.desc())


@router.get("/pois")
def pois(db: DB, user: Principal, page: int = 1, page_size: int = 20, query=Depends(_poi_query)):
    if page < 1 or not 1 <= page_size <= 1000:
        fail(40001, "分页参数超出范围")
    # The cards cover all of this merchant's locations, independent of the current search and page.
    total, active, today = db.execute(select(
        func.count(), func.count().filter(Poi.enabled),
        func.count().filter(Poi.updated_at.startswith(now().date().isoformat())),
    ).where(Poi.merchant_id == user.merchant_id)).one()
    summary = {"total": total, "enabled": active, "disabled": total - active, "updated_today": today}
    matched = db.scalar(select(func.count()).select_from(query.order_by(None).subquery()))
    items = [fields(row) for row in db.scalars(query.limit(page_size).offset((page - 1) * page_size))]
    # Do not issue signed previews for an earlier agent's generated images after a transfer.
    hidden = assets.history_products(db, user)
    covers = {item["cover_image_url"] for item in items if item["cover_image_url"].startswith("/media/")}
    if hidden is not None and covers:
        visible = set(db.scalars(select(assets.Asset.url).where(
            assets.Asset.merchant_id == user.merchant_id, assets.Asset.url.in_(covers), assets.Asset.id.not_in(hidden))))
        hidden_covers = covers - visible
        for item in items:
            if item["cover_image_url"] in hidden_covers:
                item["cover_image_url"] = ""
    return {"items": items, "total": matched, "page": page, "page_size": page_size, "summary": summary}


@router.get("/pois/export-csv")
def export_pois(db: DB, query=Depends(_poi_query)):
    output = StringIO()
    writer = csv.writer(output)
    writer.writerow(["挂载名称", "挂载分类", "挂载链接", "小程序路径", "说明", "状态", "更新时间"])
    for row in db.scalars(query.execution_options(yield_per=500)):
        values = (row.poi_name, row.category, row.poi_link, row.miniapp_path, row.description,
                  "已启用" if row.enabled else "已停用", row.updated_at)
        writer.writerow("'" + v if v.lstrip().startswith(("=", "+", "-", "@")) else v for v in values)
    return Response(output.getvalue().encode("utf-8-sig"), media_type="text/csv",
                    headers={"Content-Disposition": 'attachment; filename="group-buy-pois.csv"'})


def _valid_url(value, schemes):
    try:
        link = urlsplit(value)
        return (link.scheme in schemes and bool(link.hostname) and link.username is None and
                link.port != 0 and "\\" not in value and not any(c.isspace() or ord(c) < 32 for c in value))
    except ValueError:
        return False


def validate_video_url(value: str) -> None:
    if not _valid_url(value, {"http", "https", "weixin"}):
        fail(40001, "请填写有效的 HTTP(S) 或 weixin:// 视频链接")


def _miniapp_path(value):
    path = value.split("?", 1)[0]
    return (path.startswith("pages/") and all(part not in ("", ".", "..") for part in path.split("/"))
            and "\\" not in value and not any(c.isspace() or ord(c) < 32 for c in value))


def _save_poi(db, user, row, changes):
    mid = user.merchant_id
    if not changes or any(value is None and key not in {"product_id", "category_id"} for key, value in changes.items()):
        fail(40001, "请检查挂载地址修改内容")
    if "category_id" in changes:
        key = changes["category_id"]
        if key is not None:
            changes["category"] = owned(db, PoiCategory, mid, key).name
        else:
            changes.setdefault("category", "")
    elif "category" in changes and changes["category"] != row.category:
        changes["category_id"] = None
    store_id = changes.get("store_id", row.store_id)
    product_id = changes.get("product_id", row.product_id)
    owned(db, Store, mid, store_id)
    if product_id:
        product = owned(db, Product, mid, product_id)
        if product.applicable_store_ids and store_id not in product.applicable_store_ids:
            fail(40001, "套餐不适用于挂载门店")
    link = changes.get("poi_link", row.poi_link)
    if not _miniapp_path(link) and not _valid_url(link, {"http", "https", "weixin"}):
        fail(40001, "POI 地址无效")
    miniapp = changes.get("miniapp_path", "")
    if miniapp and not _miniapp_path(miniapp.removeprefix("/")):
        fail(40001, "请填写以 pages/ 开头的小程序路径")
    cover = changes.get("cover_image_url", "")
    image = None
    if cover.startswith("/media/"):
        # Store the canonical tenant-owned URL, never an expiring preview signature.
        changes["cover_image_url"] = urlsplit(cover).path
        image = db.scalar(select(assets.Asset).filter_by(
            merchant_id=mid, media_type="image", url=changes["cover_image_url"]))
        if image is None:
            fail(40004, "封面图片不存在")
        assets.check_product_access(db, user, image.id)
    elif (cover and (not cover.startswith("/") or cover.startswith(("//", "/\\")))
          and not _valid_url(cover, {"http", "https"})):
        fail(40001, "封面图片需使用站内路径或 HTTP(S) 地址")
    for field, value in changes.items():
        setattr(row, field, value)
    row.updated_at = stamp()
    add(db, row)
    if "cover_image_url" in changes:
        assets.unreference(db, mid, "group_buy_poi", row.id)
        if image:
            assets.reference(db, mid, image.id, "group_buy_poi", row.id)
    return fields(row)


@router.post("/pois")
def new_poi(body: PoiIn, db: DB, user: Principal):
    return _save_poi(db, user, Poi(merchant_id=user.merchant_id), body.model_dump())


@router.put("/pois/{id}")
def edit_poi(id: int, body: PoiEdit, db: DB, user: Principal):
    return _save_poi(db, user, owned(db, Poi, user.merchant_id, id), body.model_dump(exclude_unset=True))


@router.delete("/pois/{id}")
def delete_poi(id: int, db: DB, user: Principal):
    row = owned(db, Poi, user.merchant_id, id)
    if db.scalar(select(PublishTask.id).filter_by(merchant_id=user.merchant_id, poi_id=id).limit(1)):
        fail(40001, "该挂载地址已有发布记录，请改为停用")
    assets.unreference(db, user.merchant_id, "group_buy_poi", id)
    db.delete(row)
    return {"id": id, "deleted": True}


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
    if not poi.enabled:
        fail(40001, "挂载地址已停用")
    if not owned(db, Store, mid, poi.store_id).enabled:
        fail(40001, "挂载门店已停用")
    if body.product_id:
        product = owned(db, Product, mid, body.product_id)
        if product.status != "on_sale" or product.applicable_store_ids and poi.store_id not in product.applicable_store_ids:
            fail(40001, "套餐不适用于挂载门店")
    copy = owned(db, Copywriting, mid, body.copywriting_id) if body.copywriting_id else None
    mode = "external_video_link" if body.video_url else "platform_video"
    if body.mount_mode and body.mount_mode != mode:
        fail(40001, "挂载方式与视频来源不匹配")
    if body.video_url:
        if any(source is not None for source in (body.video_id, body.video_task_id, body.asset_id)):
            fail(40001, "视频号链接和平台成片只能选择一种")
        validate_video_url(body.video_url)
        asset = None
    else:
        asset = _publish_asset(db, mid, body)
    row = add(db, PublishTask(merchant_id=mid, agent_id=user.agent_id, task_id="gb_pub_" + uuid4().hex,
                              poi_id=poi.id, product_id=body.product_id, asset_id=asset.id if asset else None,
                              title=body.title, mount_mode=mode, video_url=body.video_url,
                              content=copy.content if copy else body.content, status="success", provider="mock"))
    if asset:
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
    category = db.scalar(select(PoiCategory).filter_by(merchant_id=mid, name="门店"))
    if not category:
        category = add(db, PoiCategory(merchant_id=mid, name="门店"))
    db.add(Poi(merchant_id=mid, store_id=store.id, poi_name=store.name, category=category.name, category_id=category.id,
               poi_link=f"https://map.qq.com/?q={store.name}", address=store.address))
    db.add(Copywriting(merchant_id=mid, title="周末双人套餐", content=f"周末约上好友，来{store.name}享用双人餐。到店出示团购券即可。",
                       topics=["双人套餐", "周末去哪儿"]))
