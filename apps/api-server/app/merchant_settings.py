"""Merchant-wide settings. Never serialize the row containing map credentials directly."""
from typing import Literal

from fastapi import APIRouter
from pydantic import Field, StrictBool
from sqlalchemy import JSON, ForeignKey
from sqlalchemy.orm import Mapped, mapped_column

from .commerce import Name as StoreName
from .core import Base, fail
from .identity import CATALOG
from .offline import DB, Identifier, Input, Name, Owned, Principal, add, owned, patch, scoped, target

router = APIRouter(prefix="/api/v1/merchant/settings", tags=["商家配置"])
DEFAULT_APPROVAL_FEN = 100_000


class MerchantSettings(Base):
    __tablename__ = "merchant_settings"
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), primary_key=True)
    provider: Mapped[str] = mapped_column(default="amap")
    browser_key: Mapped[str] = mapped_column(default="")
    server_key: Mapped[str] = mapped_column(default="")
    store_name: Mapped[str]
    address: Mapped[str] = mapped_column(default="")
    selling_points: Mapped[str] = mapped_column(default="")
    allowed_apps: Mapped[list] = mapped_column(JSON, default=list)
    # Budget approval policy is outside the merchant-editable profile.
    approval_threshold_fen: Mapped[int] = mapped_column(default=DEFAULT_APPROVAL_FEN)


class Staff(Owned, Base):
    __tablename__ = "merchant_staff"
    # Deleted grants must never be addressable again through a stale staff ID.
    __table_args__ = {"sqlite_autoincrement": True}
    name: Mapped[str]
    store_scope: Mapped[str]
    role_title: Mapped[str]
    permissions: Mapped[list] = mapped_column(JSON)
    enabled: Mapped[bool]


class MapInput(Input):
    provider: Literal["amap", "tencent"] | None = None
    browser_key: str | None = Field(default=None, max_length=1024)
    server_key: str | None = Field(default=None, max_length=1024)


class ProfileInput(Input):
    store_name: StoreName
    address: str = ""
    selling_points: str = ""
    allowed_apps: list[Name] = Field(default_factory=list, max_length=len(CATALOG))


class StaffInput(Input):
    name: Name
    store_scope: Name = "全部门店"
    role_title: Name = "店员"
    permissions: list[Literal["view", "create", "publish", "export", "verify"]] = Field(
        default_factory=list, max_length=5)
    enabled: StrictBool = True


class StaffUpdate(StaffInput):
    id: Identifier | None = None
    name: Name | None = None


class StaffTarget(Input):
    id: Identifier


def _settings(db, merchant):
    row = db.get(MerchantSettings, merchant.id)
    if row is None:
        row = add(db, MerchantSettings, merchant.id, store_name=merchant.name)
    return row


def _maps(row):
    provider = row.provider if row else "amap"

    def mask(key):
        if not key:
            return ""
        return provider + "_****" + (key[-4:] if len(key) > 4 else "")

    return {"provider": provider, "browser_key_masked": mask(row and row.browser_key),
            "server_key_masked": mask(row and row.server_key)}


@router.get("/maps")
def maps(db: DB, user: Principal):
    return _maps(db.get(MerchantSettings, user.merchant_id))


@router.put("/maps")
def save_maps(body: MapInput, db: DB, user: Principal):
    row = _settings(db, user.merchant)
    if body.provider:
        row.provider = body.provider
    for key in ("browser_key", "server_key"):
        value = getattr(body, key)
        if value and "****" not in value:
            setattr(row, key, value)
    return _maps(row)


@router.get("/store-profile")
def profile(db: DB, user: Principal):
    row = db.get(MerchantSettings, user.merchant_id)
    if row is None:
        return ProfileInput(store_name=user.merchant.name).model_dump()
    return ProfileInput.model_validate(row, from_attributes=True).model_dump()


@router.put("/store-profile")
def save_profile(body: ProfileInput, db: DB, user: Principal):
    if set(body.allowed_apps).difference(CATALOG):
        fail(40001, "允许引用门店资料的应用不存在")
    row = _settings(db, user.merchant)
    patch(db, row, body.model_dump(exclude_unset=True))
    return profile(db, user)


def _staff(row):
    return {"id": row.id, **StaffInput.model_validate(row, from_attributes=True).model_dump()}


@router.get("/staff")
def staff(db: DB, user: Principal):
    return [_staff(row) for row in db.scalars(scoped(Staff, user.merchant_id))]


@router.post("/staff")
def create_staff(body: StaffInput, db: DB, user: Principal):
    return _staff(add(db, Staff, user.merchant_id, **body.model_dump()))


@router.put("/staff")
@router.put("/staff/{id}")
def update_staff(body: StaffUpdate, db: DB, user: Principal, id: int | None = None):
    row = owned(db, Staff, user.merchant_id, target(id, body.id))
    data = body.model_dump(exclude={"id"}, exclude_unset=True, exclude_none=True)
    return _staff(patch(db, row, data))


@router.delete("/staff")
@router.delete("/staff/{id}")
def revoke_staff(db: DB, user: Principal, id: int | None = None, body: StaffTarget | None = None):
    row = owned(db, Staff, user.merchant_id, target(id, body and body.id))
    db.delete(row)
    return {"id": row.id, "enabled": False, "deleted": True}


def seed(db, merchant):
    # The settings row survives staff revocation, so restarting never re-grants access.
    if db.get(MerchantSettings, merchant.id) is not None:
        return
    coffee = merchant.user.username == "coffee_direct"
    add(db, MerchantSettings, merchant.id, store_name=merchant.name,
        address="太原市迎泽区柳巷 18 号" if coffee else "太原市小店区长风街 56 号",
        selling_points="自家烘焙，工作日提供早餐套餐" if coffee else "隔音窗现场体验，预约免费上门量尺",
        allowed_apps=["matrix", "live", "group_buy"])
    add(db, Staff, merchant.id, name="张店长", store_scope="全部门店", role_title="店长",
        permissions=["view", "create", "publish", "export", "verify"], enabled=True)
    add(db, Staff, merchant.id, name="小于", store_scope="总店", role_title="剪辑师",
        permissions=["view", "create"], enabled=True)
