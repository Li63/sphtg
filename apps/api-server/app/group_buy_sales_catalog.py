"""Group-buy catalogue, staff permissions and dated appointment capacity."""
from datetime import date
from typing import Annotated, Literal
from urllib.parse import urlsplit

from fastapi import APIRouter, Depends
from pydantic import BaseModel, ConfigDict, Field, StrictBool, ValidationError
from sqlalchemy import select
from sqlalchemy.orm import Session

from . import assets
from .commerce import Fen, Id, Name, fields, listing, owned
from .core import Actor, actor, fail, now, page as paginate, session
from .group_buy_models import Booking, BookingForm, BookingSlot, Category, Order, Product, Store, Verifier

DB = Annotated[Session, Depends(session)]
User = Annotated[Actor, Depends(actor)]
router = APIRouter()


class Input(BaseModel):
    model_config = ConfigDict(str_strip_whitespace=True, str_max_length=4096)


class StoreInput(Input):
    name: Name
    is_branch: StrictBool = False
    parent_store_id: Id | None = None
    address: str = ""
    business_hours: str = ""
    lng: float | None = Field(default=None, ge=-180, le=180)
    lat: float | None = Field(default=None, ge=-90, le=90)
    phone: str = ""
    enabled: StrictBool = True


class VerifierInput(Input):
    employee_name: Name
    phone: str = ""
    miniapp_member_id: Id | None = None
    store_ids: list[Id] = Field(min_length=1, max_length=500)
    enabled: StrictBool = True


class CategoryInput(Input):
    name: Name
    sort_order: int = Field(default=0, strict=True, ge=-2_147_483_648, le=2_147_483_647)


ImageURL = Annotated[str, Field(min_length=1, max_length=4096)]


class DetailImages(Input):
    cover_image_url: str | None = None
    detail_images: list[ImageURL] = Field(max_length=100)


class ProductInput(Input):
    category_id: Id | None = None
    title: Name
    content_desc: str = ""
    cover_image_url: str = ""
    detail_images: list[ImageURL] = Field(default_factory=list, max_length=100)
    price_fen: Fen
    original_price_fen: Fen | None = None
    stock: int = Field(strict=True, ge=0, le=999_999_999_999)
    applicable_store_ids: list[Id] = Field(default_factory=list, max_length=500)
    usage_rules: str = ""
    valid_days: int = Field(default=30, strict=True, ge=1, le=36500)
    status: Literal["on_sale", "off_sale"] = "on_sale"


class SlotInput(Input):
    slot: Name
    capacity: Id


class FormInput(Input):
    service_name: Name
    store_id: Id
    available_dates: list[date] = Field(min_length=1, max_length=366)
    time_slots: list[SlotInput] = Field(min_length=1, max_length=96)
    required_fields: list[Name] = Field(default_factory=list, max_length=50)


def active_store(db, mid, store_id):
    row = owned(db, Store, mid, store_id)
    if not row.enabled:
        fail(40001, "门店已停用")
    return row


def validate_stores(db, mid, store_ids):
    ids = set(store_ids)
    if len(ids) != len(store_ids):
        fail(40001, "门店列表重复")
    if ids and ids != set(db.scalars(select(Store.id).where(Store.merchant_id == mid, Store.id.in_(ids)))):
        fail(40004, "门店不存在")


def form_view(form, booking_date=None, *, public=False):
    by_date = {}
    today = now().date().isoformat()
    for row in form.slots:
        if public and row.booking_date < today:
            continue
        by_date.setdefault(row.booking_date, []).append({
            "slot": row.slot, "capacity": row.capacity, "booked": row.booked,
            "remaining": row.capacity - row.booked,
        })
    dates = sorted(by_date)
    selected = booking_date or next((d for d in dates if d >= today), dates[0] if dates else None)
    return {**fields(form), "available_dates": dates, "booking_date": selected,
            "time_slots": by_date.get(selected, []), "slots_by_date": by_date}


def set_slots(form, data):
    dates = data.pop("available_dates")
    capacities = {item["slot"]: item["capacity"] for item in data["time_slots"]}
    if len(capacities) != len(data.pop("time_slots")) or len(set(dates)) != len(dates):
        fail(40001, "日期或时段重复")
    if len(set(data["required_fields"])) != len(data["required_fields"]):
        fail(40001, "必填字段重复")
    old = {(it.booking_date, it.slot): it for it in form.slots}
    wanted = {(day, slot): n for day in dates for slot, n in capacities.items()}
    for key, row in old.items():
        if row.booked and (form.store_id != data["store_id"] or row.booked > wanted.get(key, 0)):
            fail(40001, "已有预约，不能变更门店、移除时段或缩减至已约人数以下")
    slots = []
    for (day, slot), capacity in wanted.items():
        row = old.get((day, slot)) or BookingSlot(booking_date=day, slot=slot)
        row.capacity = capacity
        slots.append(row)
    # Reuse matched rows, ignoring all client-supplied occupancy counts.
    form.slots = slots


def set_product_images(db, row, cover, images):
    """Keep expiring preview signatures out of the catalog and retain bound local assets."""
    local = set()

    def normalize(url):
        if not url:
            return ""
        try:
            parsed = urlsplit(url)
        except ValueError:
            fail(40001, "商品图片地址无效")
        if url.startswith("/media/"):
            local.add(parsed.path)
            return parsed.path
        if (parsed.scheme in ("http", "https") and parsed.hostname or
                url.startswith("/") and not url.startswith(("//", "/\\"))):
            return url
        fail(40001, "商品图片需使用站内路径或 HTTP(S) 地址")

    row.cover_image_url = normalize(cover)
    row.detail_images = [normalize(url) for url in images]
    assets.unreference(db, row.merchant_id, "group_buy_product", row.id)
    if local:
        bound = list(db.scalars(select(assets.Asset).filter_by(merchant_id=row.merchant_id, media_type="image")
                                .where(assets.Asset.url.in_(local))))
        if len(bound) != len(local):
            fail(40004, "图片素材不存在")
        for asset in bound:
            assets.check_product_access(db, db.info["actor"], asset.id)
            assets.reference(db, row.merchant_id, asset.id, "group_buy_product", row.id)


@router.post("/products/{product_id}/bind-detail-images")
def bind_detail_images(product_id: int, body: DetailImages, db: DB, user: User):
    product = owned(db, Product, user.merchant_id, product_id)
    cover = product.cover_image_url if body.cover_image_url is None else body.cover_image_url
    set_product_images(db, product, cover, body.detail_images)
    return fields(product)


def save(db, row, data):
    mid = row.merchant_id
    if isinstance(row, Store):
        parent_id = data["parent_store_id"]
        if data["is_branch"] and parent_id is None:
            heads = list(db.scalars(select(Store.id).filter_by(merchant_id=mid, is_branch=False)
                                    .where(Store.id != row.id).limit(2)))
            if len(heads) == 1:
                parent_id = data["parent_store_id"] = heads[0]
        if data["is_branch"] != bool(parent_id):
            fail(40001, "分店必须选择所属总店，总店无需上级门店")
        if parent_id:
            parent = owned(db, Store, mid, parent_id)
            if parent.is_branch or parent.id == row.id or (row.id and db.scalar(
                    select(Store.id).filter_by(merchant_id=mid, parent_store_id=row.id))):
                fail(40001, "请选择独立总店，不可形成多级或循环归属")
    elif isinstance(row, Verifier):
        validate_stores(db, mid, data["store_ids"])
        if data["miniapp_member_id"]:
            from .group_buy_members import Member
            owned(db, Member, mid, data["miniapp_member_id"])
    elif isinstance(row, Product):
        validate_stores(db, mid, data["applicable_store_ids"])
        if data["category_id"]:
            owned(db, Category, mid, data["category_id"])
        if data["original_price_fen"] is None:
            data["original_price_fen"] = data["price_fen"]
        if not data["price_fen"]:
            fail(40001, "售价必须大于零")
    elif isinstance(row, BookingForm):
        owned(db, Store, mid, data["store_id"])
        set_slots(row, data)
    for key, value in data.items():
        setattr(row, key, value)
    db.add(row)
    db.flush()
    if isinstance(row, Product):
        set_product_images(db, row, row.cover_image_url, row.detail_images)
    return form_view(row) if isinstance(row, BookingForm) else fields(row)


def check_delete(db, row):
    mid = row.merchant_id
    if isinstance(row, Store):
        from .group_buy_content import Poi
        from .group_buy_members import Member

        for column in (Verifier.store_ids, Product.applicable_store_ids, Order.applicable_store_ids):
            if any(row.id in ids for ids in db.scalars(select(column).filter_by(merchant_id=mid))):
                fail(40001, "门店已关联核销员、套餐或订单，请先解除关联或停用门店")
        if (db.scalar(select(Store.id).filter_by(merchant_id=mid, parent_store_id=row.id)) or
                any(db.scalar(select(model.id).filter_by(merchant_id=mid, store_id=row.id).limit(1))
                    for model in (BookingForm, Order, Member, Poi))):
            fail(40001, "门店已有分店、预约、会员、位置或交易记录，请改为停用")
    elif isinstance(row, BookingForm):
        if any(slot.booked for slot in row.slots) or db.scalar(
                select(Booking.id).filter_by(merchant_id=mid, form_id=row.id).limit(1)):
            fail(40001, "已有预约记录，无法删除此表单")
    elif isinstance(row, Category) and db.scalar(select(Product.id).filter_by(merchant_id=mid, category_id=row.id)):
        fail(40001, "请先移出分类下的商品")
    elif isinstance(row, Product):
        from .group_buy_content import Copywriting, Poi, PublishTask
        from .group_buy_distribution import Distribution

        config = db.get(Distribution, mid)
        if config and row.id in config.product_ids:
            fail(40001, "请先将商品从分销配置移除")
        if any(db.scalar(select(model.id).filter_by(merchant_id=mid, product_id=row.id).limit(1))
               for model in (Order, Copywriting, Poi, PublishTask)):
            fail(40001, "已关联订单、文案、挂载地址或发布任务的商品请改为下架")
        from .creative import Creation
        for req in db.scalars(select(Creation.request_json).filter_by(merchant_id=mid)):
            if isinstance(req, dict) and req.get("product_id") == row.id:
                fail(40001, "已关联图片或视频创作作品的商品请改为下架")


def resource(path, model, schema):
    """Accept both collection writes with id in the body/query and item paths."""
    def create(db: DB, user: User, body: schema):
        return save(db, model(merchant_id=user.merchant_id), body.model_dump(mode="json"))

    def target(db, user, query_id, body):
        key = body.get("id", query_id)
        if type(key) is not int or not 1 <= key <= 2_147_483_647 or query_id is not None and key != query_id:
            fail(40001, "请指定唯一有效的 ID")
        return owned(db, model, user.merchant_id, key)

    def update(db: DB, user: User, body: dict, id: int | None = None):
        row = target(db, user, id, body)
        old = form_view(row) if model is BookingForm else fields(row)
        try:
            data = schema.model_validate({**old, **body}).model_dump(mode="json")
        except ValidationError:
            fail(40001, "提交字段格式无效")
        return save(db, row, data)

    def remove(db: DB, user: User, id: int | None = None, body: dict | None = None):
        row = target(db, user, id, body or {})
        check_delete(db, row)
        if isinstance(row, Product):
            assets.unreference(db, row.merchant_id, "group_buy_product", row.id)
        db.delete(row)
        db.flush()
        return {"id": row.id, "deleted": True}

    router.add_api_route(path, create, methods=["POST"])
    for url in (path, path + "/{id}"):
        if model is not Category:
            router.add_api_route(url, update, methods=["PUT"])
        router.add_api_route(url, remove, methods=["DELETE"])


resource("/stores", Store, StoreInput)
resource("/verifiers", Verifier, VerifierInput)
resource("/categories", Category, CategoryInput)
resource("/products", Product, ProductInput)
resource("/booking-forms", BookingForm, FormInput)


@router.get("/stores")
def stores(db: DB, user: User, page: int = 1, page_size: int = 20):
    rows = db.scalars(select(Store).filter_by(merchant_id=user.merchant_id).order_by(Store.is_branch, Store.id))
    return paginate([fields(row) for row in rows], page, page_size)


@router.get("/verifiers")
def verifiers(db: DB, user: User, page: int = 1, page_size: int = 20):
    return listing(db, Verifier, user.merchant_id, page, page_size)


@router.get("/categories")
def categories(db: DB, user: User, page: int = 1, page_size: int = 20):
    rows = db.scalars(select(Category).filter_by(merchant_id=user.merchant_id).order_by(Category.sort_order, Category.id))
    return paginate([fields(row) for row in rows], page, page_size)


@router.get("/products")
def products(db: DB, user: User, page: int = 1, page_size: int = 20,
             status: str | None = None, category_id: int | None = None):
    conditions = []
    if status:
        conditions.append(Product.status == status)
    if category_id is not None:
        conditions.append(Product.category_id == category_id)
    return listing(db, Product, user.merchant_id, page, page_size, *conditions)


@router.get("/booking-forms")
def forms(db: DB, user: User, page: int = 1, page_size: int = 20,
          store_id: int | None = None, booking_date: date | None = None):
    date_key = booking_date.isoformat() if booking_date else None
    return listing(db, BookingForm, user.merchant_id, page, page_size,
                   BookingForm.store_id == store_id if store_id is not None else True,
                   serialize=lambda form: form_view(form, date_key))
