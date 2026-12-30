"""NFC table cards, platform-specific drafts, and transactional prize draws."""
import secrets
from decimal import Decimal
from typing import Literal

from fastapi import APIRouter, Query
from pydantic import AliasChoices, Field, StrictBool, ValidationError
from sqlalchemy import func, select, update

from . import assets
from .commerce import masked, merge_config
from .core import Merchant, check_app, fail, stamp
from .nfc_models import Content, Draw, Lottery, Prize, Share, Store, Tag
from .offline import (
    DB, Code, Identifier, Input, Name, Principal, Visitor, active, add, listing,
    normalize_window, owned, patch, safe_link, scoped, target, view,
)

router = APIRouter(prefix="/api/v1/merchant/nfc", tags=["NFC 碰一碰"])
customer_router = APIRouter(prefix="/api/v1/customer/nfc", tags=["顾客碰一碰"])
Platform = Literal["douyin_kuaishou", "xiaohongshu", "moments", "dianping", "checkin"]


class StoreInput(Input):
    name: Name
    address: str = ""
    description: str = ""
    phone: str = Field(default="", max_length=32)
    enabled: StrictBool = True


class StoreUpdate(StoreInput):
    id: Identifier | None = None
    name: Name | None = None


class Bind(Input):
    store_id: Identifier | None = None
    store_name: str = Field(default="", max_length=120)
    location_label: str = Field(default="", max_length=120)
    tag_code: Code


class StoreContent(Input):
    store_id: Identifier | None = None
    enabled: StrictBool = True


class Copywriting(StoreContent):
    platform: Platform
    title: str = ""
    content: str = Field(min_length=1, validation_alias=AliasChoices("content", "text", "copywriting"))


class Topic(StoreContent):
    name: Name = Field(validation_alias=AliasChoices("name", "topic", "title"))
    platform: Platform | None = None


class ShareItem(StoreContent):
    title: Name
    platform: Platform = "moments"
    content: str = Field(default="", validation_alias=AliasChoices("content", "copywriting", "text"))
    asset_ids: list[Identifier] = Field(default_factory=list, max_length=20)
    target_url: str = Field(default="", validation_alias=AliasChoices("target_url", "url"))
    used: StrictBool = Field(default=False, validation_alias=AliasChoices("used", "is_used"))


class Tool(StoreContent):
    tool_type: Literal["group_buy", "wifi", "custom_link", "link", "miniapp"] = Field(
        validation_alias=AliasChoices("tool_type", "type"))
    title: Name = Field(validation_alias=AliasChoices("title", "name"))
    url: str = Field(default="", validation_alias=AliasChoices("url", "target_url"))
    ssid: str = Field(default="", validation_alias=AliasChoices("ssid", "wifi_ssid"))
    wifi_auth: Literal["WPA2", "OPEN"] = "WPA2"
    wifi_password: str = Field(default="", validation_alias=AliasChoices("wifi_password", "password"))
    app_id: str = ""
    path: str = ""


class PrizeInput(Input):
    store_id: Identifier | None = None
    name: Name
    total_stock: int = Field(strict=True, ge=1, le=2147483647, validation_alias=AliasChoices("total_stock", "stock"))
    condition: str = Field(default="", validation_alias=AliasChoices("condition", "claim_condition", "claim_rules"))
    requires_share: StrictBool = False


class LotteryInput(StoreContent):
    title: Name = Field(default="到店抽奖", validation_alias=AliasChoices("title", "name"))
    prize_id: Identifier | None = None
    prize_ids: list[Identifier] | None = Field(default=None, min_length=1, max_length=1000)
    probability_pct: Decimal | None = Field(default=None, ge=0, le=100, decimal_places=2,
                                             validation_alias=AliasChoices("probability_pct", "win_rate_pct"))
    probability: Decimal | None = Field(default=None, ge=0, le=1, decimal_places=4)
    start_at: str | None = None
    end_at: str | None = None


class ShareInput(Visitor):
    content: str | None = Field(default=None, min_length=1)
    share_item_id: Identifier | None = Field(default=None, validation_alias=AliasChoices("share_item_id", "item_id"))
    platform: Platform | None = None


class DrawInput(Visitor):
    lottery_id: Identifier | None = None


class Verification(Input):
    store_id: Identifier | None = None
    claim_code: Code | None = None


def resolve(db, tag_code):
    tag = db.scalar(select(Tag).filter_by(tag_code=tag_code))
    if not tag:
        fail(40004, "桌牌不存在")
    check_app(db, db.get(Merchant, tag.merchant_id), "nfc")
    if not tag.enabled or not owned(db, Store, tag.merchant_id, tag.store_id).enabled:
        fail(40001, "桌牌或门店已停用")
    db.info["media_scene"] = (tag.merchant_id, 0)
    return tag


def tag_view(db, tag):
    store = owned(db, Store, tag.merchant_id, tag.store_id)
    return {**view(tag), "short_url": f"/c/nfc/{tag.tag_code}", "store_name": store.name,
            "status": "active" if tag.enabled else "unbound"}


@router.get("/overview")
def overview(db: DB, who: Principal):
    def count(model, *criteria):
        return db.scalar(select(func.count(model.id)).where(model.merchant_id == who.merchant_id, *criteria))

    tags = count(Tag, Tag.enabled.is_(True))
    claims = count(Draw, Draw.claim_code.is_not(None))
    return {"store_count": count(Store), "tag_count": tags, "active_tag_count": tags,
            "copywriting_count": count(Content, Content.kind == "copywritings"),
            "share_count": count(Share), "prize_claim_count": claims, "claim_count": claims,
            "verified_count": count(Draw, Draw.verified_at.is_not(None))}


@router.get("/stores")
def stores(db: DB, who: Principal, page: int = 1, page_size: int = 20):
    return listing(db, scoped(Store, who.merchant_id), page, page_size)


@router.post("/stores")
def create_store(body: StoreInput, db: DB, who: Principal):
    return view(add(db, Store, who.merchant_id, **body.model_dump()))


@router.put("/stores")
@router.put("/stores/{item_id}")
def update_store(body: StoreUpdate, db: DB, who: Principal, item_id: int | None = None,
                 query_id: int | None = Query(default=None, alias="id")):
    store = owned(db, Store, who.merchant_id, target(body.id, item_id, query_id))
    return view(patch(db, store, body.model_dump(exclude={"id"}, exclude_unset=True, exclude_none=True)))


@router.get("/tags")
def tags(db: DB, who: Principal, store_id: int | None = None, page: int = 1, page_size: int = 20):
    query = scoped(Tag, who.merchant_id, enabled=True)
    if store_id is not None:
        query = query.where(Tag.store_id == store_id)
    return listing(db, query, page, page_size, lambda row: tag_view(db, row))


@router.post("/tags")
def bind(body: Bind, db: DB, who: Principal):
    mid = who.merchant_id
    if body.store_id:
        store = owned(db, Store, mid, body.store_id)
        if body.store_name and store.name != body.store_name:
            fail(40001, "门店名称与编号不一致")
    else:
        matches = scoped(Store, mid)
        if body.store_name:
            matches = matches.where(Store.name == body.store_name)
        stores = list(db.scalars(matches.limit(2)))
        if len(stores) > 1 or (not stores and not body.store_name):
            fail(40001, "请指定唯一的门店名称或编号")
        store = stores[0] if stores else add(db, Store, mid, **StoreInput(name=body.store_name).model_dump())
    if not store.enabled:
        fail(40001, "门店已停用")
    fields = {"store_id": store.id, "location_label": body.location_label, "enabled": True, "unbound_at": None}
    existing = db.scalar(select(Tag).filter_by(tag_code=body.tag_code))
    if existing:
        if existing.merchant_id != mid or existing.enabled:
            fail(40009, "桌牌编号已占用")
        return tag_view(db, patch(db, existing, fields))
    return tag_view(db, add(db, Tag, mid, tag_code=body.tag_code, **fields))


@router.delete("/tags")
@router.delete("/tags/{item_id}")
def unbind(db: DB, who: Principal, item_id: int | None = None,
           query_id: int | None = Query(default=None, alias="id"), tag_code: str | None = None):
    if tag_code and item_id is None and query_id is None:
        tag = db.scalar(select(Tag).filter_by(tag_code=tag_code, merchant_id=who.merchant_id))
    else:
        tag = owned(db, Tag, who.merchant_id, target(item_id, query_id))
    if not tag or not tag.enabled or (tag_code and tag.tag_code != tag_code):
        fail(40004)
    tag.enabled, tag.unbound_at = False, stamp()
    return tag_view(db, tag)


def content_view(row):
    details = masked(row.details)
    # Guest Wi-Fi passwords stay fully hidden, including their suffix.
    if "wifi_password" in details:
        details["wifi_password"] = "******" if row.details["wifi_password"] else ""
    return {"id": row.id, "store_id": row.store_id, "enabled": row.enabled, "created_at": row.created_at,
            **details}


def save_content(db, mid, kind, body, row=None):
    if body.store_id:
        owned(db, Store, mid, body.store_id)
    fields = body.model_dump(exclude={"store_id", "enabled"})
    if kind == "tools":
        safe_link(body.url)
        if body.tool_type == "wifi" and not body.ssid:
            fail(40001, "请填写访客 WiFi 名称")
        if body.tool_type in {"link", "custom_link", "group_buy"} and not body.url:
            fail(40001, "请填写目标链接")
        if body.tool_type == "miniapp" and not body.app_id:
            fail(40001, "请填写小程序 AppID")
    if kind == "share-items":
        safe_link(body.target_url)
        for asset_id in body.asset_ids:
            assets.get_asset(db, mid, asset_id)
    values = dict(kind=kind, store_id=body.store_id, enabled=body.enabled, details=fields)
    row = patch(db, row, values) if row else add(db, Content, mid, **values)
    if kind == "share-items":
        assets.unreference(db, mid, "nfc_share_item", row.id)
        for asset_id in body.asset_ids:
            assets.reference(db, mid, asset_id, "nfc_share_item", row.id)
    return content_view(row)


class ToolSettings(Input):
    store_id: Identifier | None = None
    wifi_ssid: str = Field(default="", max_length=128)
    wifi_auth: Literal["WPA2", "OPEN"] = "WPA2"
    group_buy_url: str = ""
    custom_url: str = ""


def flat_tools(rows, store_id):
    settings = ToolSettings(store_id=store_id)
    # Newest store-specific entries take precedence over merchant defaults.
    seen = set()
    for row in sorted(rows, key=lambda r: r["store_id"] is None):
        kind = row["tool_type"]
        if kind == "link":
            kind = "custom_link"
        if kind in seen or not row["enabled"] or row["store_id"] not in (None, store_id):
            continue
        seen.add(kind)
        if kind == "wifi":
            settings.wifi_ssid, settings.wifi_auth = row["ssid"], row.get("wifi_auth", "WPA2")
        elif kind == "group_buy":
            settings.group_buy_url = row["url"]
        elif kind == "custom_link":
            settings.custom_url = row["url"]
    return settings.model_dump()


def default_store(db, mid, store_id):
    if store_id is not None:
        return owned(db, Store, mid, store_id).id
    return db.scalar(select(Store.id).filter_by(merchant_id=mid, enabled=True).order_by(Store.id).limit(1))


def tool_settings(db, mid, store_id):
    query = scoped(Content, mid, kind="tools", enabled=True).where(
        (Content.store_id == store_id) | Content.store_id.is_(None))
    return flat_tools([content_view(item) for item in db.scalars(query)], store_id)


def save_settings(db, mid, body):
    # The Vue form also posts the paginated read model. Never persist its rows or masked credentials.
    data = {k: v for k, v in body.items() if k not in {"items", "total", "page", "page_size"}}
    try:
        config = ToolSettings.model_validate(data)
    except ValidationError:
        fail(40001)
    sid = default_store(db, mid, config.store_id)
    for kind, title, key in (("wifi", "访客 WiFi", "wifi_ssid"), ("group_buy", "门店团购", "group_buy_url"),
                             ("custom_link", "自定义链接", "custom_url")):
        if key not in data and not (kind == "wifi" and "wifi_auth" in data):
            continue
        kinds = ("link", "custom_link") if kind == "custom_link" else (kind,)
        query = scoped(Content, mid, store_id=sid, kind="tools").where(
            Content.details["tool_type"].as_string().in_(kinds))
        row = db.scalar(query.limit(1))
        fields = row.details.copy() if row else {"tool_type": kind, "title": title}
        if kind == "wifi":
            fields["ssid"] = data.get(key, fields.get("ssid", "")).strip()
            fields["wifi_auth"] = data.get("wifi_auth", fields.get("wifi_auth", "WPA2"))
            value = fields["ssid"]
        else:
            fields["url"] = value = getattr(config, key)
        if not value:
            if row:
                row.enabled = False
            continue
        save_content(db, mid, "tools", Tool(store_id=sid, **fields), row)
    return tool_settings(db, mid, sid)


def register_content(kind, schema):
    path = "/" + kind

    @router.get(path, name=f"list_nfc_{kind}")
    def content(db: DB, who: Principal, platform: Platform | None = None, store_id: int | None = None,
                page: int = 1, page_size: int = 20):
        query = scoped(Content, who.merchant_id, kind=kind)
        if store_id is not None:
            query = query.where((Content.store_id == store_id) | Content.store_id.is_(None))
        if platform:
            query = query.where(Content.details["platform"].as_string() == platform)
        result = listing(db, query, page, page_size, content_view)
        if kind == "tools":
            sid = default_store(db, who.merchant_id, store_id)
            result.update(tool_settings(db, who.merchant_id, sid))
        return result

    @router.post(path, name=f"create_nfc_{kind}")
    def create_content(body: schema, db: DB, who: Principal):
        return save_content(db, who.merchant_id, kind, body)

    def get_row(db, mid, key):
        row = owned(db, Content, mid, key)
        if row.kind != kind:
            fail(40004)
        return row

    if kind == "copywritings":
        @router.delete(path, name="remove_nfc_copywriting")
        @router.delete(path + "/{item_id}", name="remove_nfc_copywriting_by_id")
        def remove_copywriting(db: DB, who: Principal, item_id: int | None = None,
                               query_id: int | None = Query(default=None, alias="id")):
            row = get_row(db, who.merchant_id, target(item_id, query_id))
            db.delete(row)
            return {"id": row.id, "deleted": True}

    if kind in {"share-items", "tools"}:
        @router.put(path, name=f"update_nfc_{kind}")
        @router.put(path + "/{item_id}", name=f"update_nfc_{kind}_by_id")
        def update_content(body: dict, db: DB, who: Principal, item_id: int | None = None,
                           query_id: int | None = Query(default=None, alias="id")):
            if kind == "tools" and item_id is None and query_id is None and "id" not in body:
                return save_settings(db, who.merchant_id, body)
            key = body.pop("id", None)
            if key is not None and type(key) is not int:
                fail(40001)
            row = get_row(db, who.merchant_id, target(item_id, query_id, key))
            original = {"store_id": row.store_id, "enabled": row.enabled, **row.details}
            try:
                values = schema.model_validate(merge_config(original, body))
            except ValidationError:
                fail(40001)
            return save_content(db, who.merchant_id, kind, values, row)


for content_kind, content_schema in (("copywritings", Copywriting), ("topics", Topic),
                                     ("share-items", ShareItem), ("tools", Tool)):
    register_content(content_kind, content_schema)


def prize_view(prize):
    return {**view(prize), "claim_rules": prize.condition}


@router.get("/prizes")
def prizes(db: DB, who: Principal, page: int = 1, page_size: int = 20):
    return listing(db, scoped(Prize, who.merchant_id), page, page_size, prize_view)


@router.post("/prizes")
def create_prize(body: PrizeInput, db: DB, who: Principal):
    if body.store_id:
        owned(db, Store, who.merchant_id, body.store_id)
    return prize_view(add(db, Prize, who.merchant_id, **body.model_dump(), remaining_stock=body.total_stock))


def lottery_prizes(db, mid, ids):
    rows = db.scalars(select(Prize).where(Prize.merchant_id == mid, Prize.id.in_(ids)))
    by_id = {row.id: row for row in rows}
    if len(by_id) != len(ids):
        fail(40004, "未找到本店奖品")
    return [by_id[key] for key in ids]


def lottery_view(db, lottery):
    data = view(lottery)
    data["probability_pct"] = data.pop("probability_bps") / 100
    data["win_rate_pct"] = data["probability_pct"]
    data["prize_ids"] = lottery.prize_ids or [lottery.prize_id]
    data["prizes"] = [prize_view(p) for p in lottery_prizes(db, lottery.merchant_id, data["prize_ids"])]
    data["prize"] = data["prizes"][0]
    return data


@router.get("/lotteries")
def lotteries(db: DB, who: Principal, page: int = 1, page_size: int = 20):
    return listing(db, scoped(Lottery, who.merchant_id), page, page_size, lambda item: lottery_view(db, item))


@router.post("/lotteries")
def create_lottery(body: LotteryInput, db: DB, who: Principal):
    mid = who.merchant_id
    if (body.prize_id is None) == (body.prize_ids is None):
        fail(40001, "请指定单个奖品或奖品列表")
    ids = body.prize_ids or [body.prize_id]
    if len(set(ids)) != len(ids):
        fail(40001, "请勿重复选择奖品")
    prizes = lottery_prizes(db, mid, ids)
    if body.store_id:
        owned(db, Store, mid, body.store_id)
    stores = {prize.store_id for prize in prizes if prize.store_id}
    if body.store_id:
        stores.add(body.store_id)
    if len(stores) > 1:
        fail(40001, "活动与奖品适用门店不一致")
    if body.probability is not None and body.probability_pct is not None:
        fail(40001, "请仅指定一种中奖概率")
    pct = body.probability_pct
    if pct is None:
        pct = body.probability * 100 if body.probability is not None else Decimal(100)
    values = normalize_window(body.model_dump(exclude={"probability", "probability_pct"}))
    values.update(store_id=next(iter(stores), None), prize_id=ids[0], prize_ids=ids)
    return lottery_view(db, add(db, Lottery, mid, probability_bps=int(pct * 100), **values))


@router.get("/share-records")
def share_records(db: DB, who: Principal, store_id: int | None = None, page: int = 1, page_size: int = 20):
    query = scoped(Share, who.merchant_id)
    if store_id is not None:
        query = query.where(Share.store_id == store_id)
    return listing(db, query, page, page_size)


def draw_view(draw):
    return {**view(draw), "won": draw.claim_code is not None, "verified": draw.verified_at is not None}


@router.get("/prize-claims")
def prize_claims(db: DB, who: Principal, store_id: int | None = None, page: int = 1, page_size: int = 20):
    query = scoped(Draw, who.merchant_id).where(Draw.claim_code.is_not(None))
    if store_id is not None:
        query = query.where(Draw.store_id == store_id)
    return listing(db, query, page, page_size, draw_view)


@router.post("/prize-claims/{id}/verify")
def verify(id: int, db: DB, who: Principal, body: Verification | None = None):
    draw = owned(db, Draw, who.merchant_id, id)
    if not draw.claim_code:
        fail(40004)
    if body and body.store_id and body.store_id != draw.store_id:
        fail(40001, "请在领奖门店核销")
    if body and body.claim_code and body.claim_code != draw.claim_code:
        fail(40001, "领奖码不正确")
    if not owned(db, Store, who.merchant_id, draw.store_id).enabled:
        fail(40001, "门店已停用")
    result = db.execute(update(Draw).where(Draw.id == id, Draw.merchant_id == who.merchant_id,
                                          Draw.verified_at.is_(None)).values(verified_at=stamp()))
    if result.rowcount != 1:
        fail(40009, "奖品已核销")
    return draw_view(draw)


def at_store(model, tag):
    return scoped(model, tag.merchant_id, enabled=True).where(
        (model.store_id == tag.store_id) | model.store_id.is_(None))


def public_content(db, item):
    data = content_view(item)
    data.pop("wifi_password", None)
    if item.kind == "share-items":
        data["assets"] = []
        for asset_id in item.details["asset_ids"]:
            asset = assets.get_asset(db, item.merchant_id, asset_id)
            data["assets"].append({"id": asset.id, "name": asset.name, "media_type": asset.media_type,
                                   "url": asset.url})
    return data


@customer_router.get("/{tag_code}")
def browse(tag_code: str, db: DB):
    tag = resolve(db, tag_code)
    store = owned(db, Store, tag.merchant_id, tag.store_id)
    groups = {"copywritings": [], "topics": [], "share_items": [], "tools": []}
    for item in db.scalars(at_store(Content, tag)):
        groups[item.kind.replace("-", "_")].append(public_content(db, item))
    campaigns = [lottery_view(db, row) for row in db.scalars(at_store(Lottery, tag)) if active(row)]
    tools = groups.pop("tools")
    return {"store": view(store), "tag_code": tag.tag_code, "tag": tag_view(db, tag),
            "tool_items": tools, "tools": flat_tools(tools, tag.store_id), "lotteries": campaigns, **groups}


@customer_router.post("/{tag_code}/share")
def share(tag_code: str, body: ShareInput, db: DB):
    tag = resolve(db, tag_code)
    query = at_store(Content, tag).where(Content.kind == "share-items")
    if body.share_item_id:
        query = query.where(Content.id == body.share_item_id)
    if body.platform:
        query = query.where(Content.details["platform"].as_string() == body.platform)
    item = db.scalar(query.limit(1))
    if not item:
        if body.share_item_id or not body.content or not body.platform:
            fail(40004, "未找到本店可领取的分享内容")
        # A visitor can submit their own writing without publishing it into the merchant's library.
        item = add(db, Content, tag.merchant_id, kind="visitor-draft", store_id=tag.store_id,
                   enabled=False, details={"title": "顾客自拟分享", "platform": body.platform, "content": body.content})
    item.details = {**item.details, "used": True}
    content = body.content or item.details["content"]
    record = add(db, Share, tag.merchant_id, visitor_key=body.key(db, tag.merchant_id), nickname=body.nickname,
                 store_id=tag.store_id, tag_code=tag.tag_code, share_item_id=item.id, content=content,
                 title=item.details["title"], platform=item.details["platform"])
    return {**view(record), "draft": {**public_content(db, item), "content": content}}


@customer_router.post("/{tag_code}/draw")
def draw(tag_code: str, body: DrawInput, db: DB):
    tag = resolve(db, tag_code)
    mid = tag.merchant_id
    eligible = at_store(Lottery, tag)
    if body.lottery_id:
        eligible = eligible.where(Lottery.id == body.lottery_id)
    lottery = next((item for item in db.scalars(eligible) if active(item)), None)
    if not lottery:
        fail(40004, "当前门店暂无此抽奖活动")
    key = body.key(db, mid)
    if db.scalar(select(Draw.id).filter_by(merchant_id=mid, lottery_id=lottery.id, visitor_key=key)):
        fail(40009, "您已参加过本次抽奖")
    prizes = lottery_prizes(db, mid, lottery.prize_ids or [lottery.prize_id])
    available = [p for p in prizes if p.remaining_stock > 0 and p.store_id in (None, tag.store_id)]
    if not available:
        fail(40001, "奖品已领完")
    if any(p.requires_share for p in available) and not db.scalar(select(Share.id).filter_by(
            merchant_id=mid, store_id=tag.store_id, visitor_key=key).limit(1)):
        available = [p for p in available if not p.requires_share]
        if not available:
            fail(40001, "请先领取本店分享草稿")
    prize = secrets.choice(available)
    won = secrets.randbelow(10000) < lottery.probability_bps
    if won:
        changed = db.execute(update(Prize).where(Prize.merchant_id == mid, Prize.id == prize.id,
                                                   Prize.remaining_stock > 0)
                             .values(remaining_stock=Prize.remaining_stock - 1))
        if changed.rowcount != 1:
            fail(40001, "奖品已领完")
    record = add(db, Draw, mid, store_id=tag.store_id, tag_code=tag.tag_code,
                 lottery_id=lottery.id, visitor_key=key, nickname=body.nickname,
                 claim_code="NFC" + secrets.token_hex(8).upper() if won else None,
                 prize_id=prize.id if won else None, prize_name=prize.name if won else None)
    return {**draw_view(record), "remaining_stock": prize.remaining_stock}


def seed(db, merchant):
    mid = merchant.id
    if db.scalar(select(Store.id).filter_by(merchant_id=mid).limit(1)):
        return
    coffee = merchant.user.username == "coffee_direct"
    brand, code = ("拾光咖啡", "COFFEE") if coffee else ("静界门窗", "WINDOW")
    store = add(db, Store, mid, name=brand + ("·湖畔店" if coffee else "·体验展厅"),
                address="滨湖路 16 号" if coffee else "建材大道 26 号", phone="",
                description="湖边的手冲咖啡与现烤点心" if coffee else "到店体验不同窗型的隔音与采光", enabled=True)
    add(db, Tag, mid, tag_code=code + "-NFC", store_id=store.id, location_label="前台收银处", enabled=True)
    scripts = (
        ("douyin_kuaishou", "到店实拍", "看咖啡师手冲，镜头跟着水流绕一圈。" if coffee else "开窗、关窗，听听街边的声音有什么变化。"),
        ("xiaohongshu", "体验笔记", "窗边座位能看到湖面，点了手冲和一份现烤司康。" if coffee else "带着户型图来选窗，现场比了两种开启方式。"),
        ("moments", "今天在这里", "偷得半小时，喝杯咖啡看看湖。" if coffee else "给家里的阳台挑一扇合适的窗。"),
        ("dianping", "到店体验", "试了本周的手冲豆，记下自己喜欢的风味。" if coffee else "分享展厅看样经历，记录选材和测量建议。"),
        ("checkin", "门店打卡", "在湖边打卡今天的第一杯。" if coffee else "在静界展厅体验隔音窗。"),
    )
    for platform, title, text in scripts:
        save_content(db, mid, "copywritings", Copywriting(store_id=store.id, platform=platform,
                                                          title=title, content=text))
        save_content(db, mid, "share-items", ShareItem(store_id=store.id, platform=platform,
                                                       title=title, content=text, target_url=f"/c/group-buy/{mid}"))
    for topic in (("湖畔咖啡", "手冲日常") if coffee else ("隔音体验", "装修日记")):
        save_content(db, mid, "topics", Topic(store_id=store.id, name=topic))
    for tool in (
            Tool(tool_type="group_buy", title="门店团购", url=f"/c/group-buy/{mid}"),
            Tool(tool_type="wifi", title="访客 WiFi", ssid=code + "-Guest"),
            Tool(tool_type="custom_link", title="领到店优惠", url=f"/c/store-qr/{code}-QR"),
            Tool(tool_type="miniapp", title=brand + "小程序", app_id="demo-" + code, path="/pages/index/index")):
        tool.store_id = store.id
        save_content(db, mid, "tools", tool)
    prize = add(db, Prize, mid, store_id=store.id, name="手冲品鉴杯" if coffee else "门窗养护套装",
                total_stock=30, remaining_stock=30, condition="每位顾客限一次，到店出示领奖码", requires_share=False)
    add(db, Lottery, mid, title="新客到店礼", prize_id=prize.id, probability_bps=10000,
        enabled=True, store_id=store.id)
