"""Shared creative templates, curated by platform admins and readable by authorized merchants."""
import json
import re
from pathlib import Path
from typing import Annotated, Literal, get_args

from fastapi import APIRouter, HTTPException
from fastapi.staticfiles import StaticFiles
from pydantic import BaseModel, ConfigDict, Field, StrictBool, field_validator
from sqlalchemy import JSON, ForeignKey, Text, inspect, or_, select, text
from sqlalchemy.orm import Mapped, mapped_column

from .commerce import Id, Name, add, fields
from .core import IMAGE_GEN_APPS, Base, check_app, fail, stamp
from .identity import DB

router = APIRouter(prefix="/api/v1", tags=["创作模板库"])
CreativeApp = Literal["shop_review", "short_drama", "ecom_detail", "video_gen", "product_image", "promo_image"]
AspectRatio = Literal["9:16", "16:9", "1:1"]
DEFAULT_VIDEO_MODEL = "wan2.6-t2v"
SHOWCASE = Path(__file__).resolve().parents[1] / "showcase"
_PUBLIC_MEDIA = re.compile(r"(?:[\w-]+/)*[\w.-]+\.(?:jpe?g|png|webp|gif|mp4|webm|mov)", re.I)


class ShowcaseFiles(StaticFiles):
    """Serve media only. Raw manifests, hidden files and settings are never public."""

    async def get_response(self, path, scope):
        relative = Path(path).as_posix()
        if not _PUBLIC_MEDIA.fullmatch(relative) or Path(path).name.startswith("."):
            raise HTTPException(status_code=404)
        response = await super().get_response(path, scope)
        response.headers["X-Content-Type-Options"] = "nosniff"
        return response


_DEFAULT_SHOWCASE = (
    {"id": "case_product_image", "app_code": "product_image", "category": "咖啡茶饮",
     "title": "冰拿铁手冲商业棚拍主图", "media_type": "image",
     "cover_url": "/showcase/covers/coffee.jpg", "media_url": "/showcase/covers/coffee.jpg",
     "prompt_hint": "点击直接一键做同款", "provider_label": "默认精选案例"},
    {"id": "case_promo_image", "app_code": "promo_image", "category": "餐饮美食",
     "title": "双人团购大促宣传主视觉", "media_type": "image",
     "cover_url": "/showcase/covers/promo.jpg", "media_url": "/showcase/covers/promo.jpg",
     "prompt_hint": "点击直接一键做同款", "provider_label": "默认精选案例"},
    {"id": "case_ecom_detail", "app_code": "ecom_detail", "category": "美妆护肤",
     "title": "琥珀精华清透质感详情主图", "media_type": "image",
     "cover_url": "/showcase/covers/beauty.jpg", "media_url": "/showcase/covers/beauty.jpg",
     "prompt_hint": "点击直接一键做同款", "provider_label": "默认精选案例"},
    {"id": "case_shop_review", "app_code": "shop_review", "category": "餐饮美食",
     "title": "砂锅揭盖第一秒 · 探店实拍", "media_type": "video",
     "cover_url": "/showcase/covers/food.jpg", "media_url": "/showcase/cases/shop_review_demo.mp4",
     "prompt_hint": "点击直接一键做同款", "provider_label": "默认精选案例"},
    {"id": "case_short_drama", "app_code": "short_drama", "category": "门窗家居",
     "title": "窗边静音实测 · 反转带货短剧", "media_type": "video",
     "cover_url": "/showcase/covers/home.jpg", "media_url": "/showcase/cases/short_drama_demo.mp4",
     "prompt_hint": "点击直接一键做同款", "provider_label": "默认精选案例"},
    {"id": "case_video_gen", "app_code": "video_gen", "category": "咖啡茶饮",
     "title": "午后手冲咖啡 · 团购爆款短片", "media_type": "video",
     "cover_url": "/showcase/covers/tea.jpg", "media_url": "/showcase/cases/video_gen_demo.mp4",
     "prompt_hint": "点击直接一键做同款", "provider_label": "默认精选案例"},
    {"id": "case_digital_human", "app_code": "digital_human", "category": "品牌口播",
     "title": "数字人品牌讲解 · 门店服务介绍", "media_type": "video",
     "cover_url": "/showcase/covers/local.jpg", "media_url": "/showcase/cases/digital_human_demo.mp4",
     "prompt_hint": "点击直接一键做同款", "provider_label": "默认精选案例"},
    {"id": "case_viral_clone", "app_code": "viral_clone", "category": "本地生活",
     "title": "本地生活爆款创意 · 门店推广短片", "media_type": "video",
     "cover_url": "/showcase/covers/promo.jpg", "media_url": "/showcase/cases/viral_clone_demo.mp4",
     "prompt_hint": "点击直接一键做同款", "provider_label": "默认精选案例"},
)


@router.get("/merchant/creative/showcase")
def showcase():
    try:
        manifest = json.loads((SHOWCASE / "manifest.json").read_text(encoding="utf-8-sig"))
    except (OSError, ValueError):
        return {"items": [dict(item) for item in _DEFAULT_SHOWCASE]}
    rows = manifest.get("items") if isinstance(manifest, dict) else manifest
    items = []
    for row in rows if isinstance(rows, list) else []:
        if not isinstance(row, dict) or row.get("media_type") not in ("image", "video"):
            continue
        # Explicit projection prevents ancillary provider data from being returned to merchants.
        fields = ("id", "app_code", "category", "title", "media_type", "cover_url", "media_url",
                  "prompt_hint", "provider_label")
        item = {key: row.get(key, "") for key in fields}
        if not all(isinstance(v, str) or (k == "id" and isinstance(v, int)) for k, v in item.items()):
            continue
        if all(url.startswith("/showcase/") and _PUBLIC_MEDIA.fullmatch(url.removeprefix("/showcase/"))
               for url in (item["cover_url"], item["media_url"])):
            items.append(item)
    return {"items": items}


class CreativeTemplate(Base):
    __tablename__ = "creative_templates"
    __table_args__ = {"sqlite_autoincrement": True}
    id: Mapped[int] = mapped_column(primary_key=True)
    app_code: Mapped[str] = mapped_column(ForeignKey("apps.app_code"), index=True)
    category: Mapped[str]
    title: Mapped[str]
    style: Mapped[str]
    sample_script: Mapped[str]
    duration_sec: Mapped[int]
    page_count: Mapped[int]
    enabled: Mapped[bool] = mapped_column(default=True)
    system_prompt: Mapped[str] = mapped_column(Text, default="")
    variables_schema: Mapped[list] = mapped_column(JSON, default=list)
    model_code: Mapped[str] = mapped_column(default=DEFAULT_VIDEO_MODEL)
    aspect_ratio: Mapped[str] = mapped_column(default="9:16")
    cover_url: Mapped[str] = mapped_column(default="")
    sample_video_url: Mapped[str] = mapped_column(default="")
    tags: Mapped[list] = mapped_column(JSON, default=list)


def migrate(db):
    columns = {col["name"] for col in inspect(db.connection()).get_columns("creative_templates")}
    for name, spec in (
        ("system_prompt", "TEXT NOT NULL DEFAULT ''"), ("variables_schema", "JSON NOT NULL DEFAULT '[]'"),
        ("model_code", "VARCHAR NOT NULL DEFAULT 'wan2.6-t2v'"), ("aspect_ratio", "VARCHAR NOT NULL DEFAULT '9:16'"),
        ("cover_url", "VARCHAR NOT NULL DEFAULT ''"), ("tags", "JSON NOT NULL DEFAULT '[]'"),
        ("sample_video_url", "VARCHAR NOT NULL DEFAULT ''"),
    ):
        if name not in columns:
            db.execute(text(f"ALTER TABLE creative_templates ADD COLUMN {name} {spec}"))


class CatalogSeed(Base):
    """Keep the initial import separate from user data, even when the last template is deleted."""
    __tablename__ = "creative_catalog_seeds"
    version: Mapped[int] = mapped_column(primary_key=True)


VariableText = Annotated[str, Field(max_length=2000)]
VariableList = Annotated[list[VariableText], Field(max_length=20)]
_SLOT = re.compile(r"\{([A-Za-z_][A-Za-z0-9_]{0,63})\}")


class VariablesInput(BaseModel):
    model_config = ConfigDict(str_strip_whitespace=True)
    variables: dict[str, VariableText | int | float | VariableList] = Field(default_factory=dict, max_length=40)


from .creative_speech import preprocess_spoken_text, normalize_dialogue, NO_TEXT


def render_prompt(variables: dict, template, *, prompt="", title=""):
    """Interpolate simple named slots once. Never evaluate attributes, expressions or format strings."""
    values = {key: "、".join(filter(None, value)) if isinstance(value, list) else str(value)
              for key, value in variables.items()}
    if any(len(value) > 2000 for value in values.values()):
        fail(40001, "单个模板变量过长")
    for field in template.variables_schema:
        if field.get("required") and not values.get(field["key"], "").strip():
            fail(40001, "请填写模板的必填变量")
    script = _SLOT.sub(lambda match: values.get(match[1], ""), template.system_prompt)
    rendered = "\n".join(filter(None, (script.strip(), prompt)))
    if not rendered or len(rendered) > 20000:
        fail(40001, "请检查模板内容及变量长度")
    if template.app_code in ("video_gen", "shop_review", "short_drama"):
        rendered = normalize_dialogue(rendered)
    return rendered, " ".join([*values.values(), prompt, title]).strip()


class Variable(BaseModel):
    model_config = ConfigDict(str_strip_whitespace=True, extra="forbid")
    key: str = Field(pattern=r"^[a-zA-Z_][a-zA-Z0-9_]{0,63}$")
    label: Name | None = None
    placeholder: str = Field(default="", max_length=500)
    required: StrictBool = False
    type: Name | None = None


class TemplateInput(BaseModel):
    model_config = ConfigDict(str_strip_whitespace=True, extra="forbid")
    # Older exports include the source key. Never assign it to a newly imported row.
    id: Id | None = Field(default=None, exclude=True)
    app_code: CreativeApp
    category: Name = "通用"
    title: Name
    style: Name = "自然"
    sample_script: str = Field(default="", max_length=10000)
    duration_sec: int = Field(default=15, strict=True, ge=0, le=60)
    page_count: int = Field(default=6, strict=True, ge=0, le=6)
    enabled: StrictBool = True
    system_prompt: str = Field(default="", max_length=10000)
    variables_schema: list[dict] = Field(default_factory=list, max_length=40)
    model_code: Name = DEFAULT_VIDEO_MODEL
    aspect_ratio: AspectRatio = "9:16"
    cover_url: str = Field(default="", max_length=4096)
    sample_video_url: str = Field(default="", max_length=4096)
    tags: list[Name] = Field(default_factory=list, max_length=40)

    @field_validator("variables_schema")
    @classmethod
    def check_variables(cls, value):
        variables = [Variable.model_validate(item) for item in value]
        names = {v.key for v in variables}
        if len(names) != len(variables) or names & {"system_prompt", "rendered_prompt"}:
            raise ValueError("变量名重复或使用了保留字段")
        return [v.model_dump(exclude_unset=True) for v in variables]


TemplateList = Annotated[list[TemplateInput], Field(max_length=1000)]


class TemplateBatch(BaseModel):
    items: TemplateList
    exported_at: str | None = None
    count: int | None = Field(default=None, strict=True, ge=0)


class TemplateEdit(TemplateInput):
    id: Id | None = None
    app_code: CreativeApp | None = None
    title: Name | None = None


def check_creative_app(db, merchant, app_code):
    if app_code not in get_args(CreativeApp):
        fail(40001, "不支持此创作应用")
    check_app(db, merchant, app_code)


def _validate(row):
    if row.app_code == "ecom_detail":
        if row.page_count not in (1, 6):
            fail(40001, "详情页模板仅支持单张或整套六屏")
    elif row.app_code not in IMAGE_GEN_APPS and row.duration_sec < 1:
        fail(40001, "视频模板时长须为 1 至 30 秒")


def _new_template(body):
    if body.app_code in IMAGE_GEN_APPS:
        defaults = dict(duration_sec=0, page_count=1, aspect_ratio="1:1", model_code="image")
        data = body.model_dump()
        data.update({k: v for k, v in defaults.items() if k not in body.model_fields_set})
        return CreativeTemplate(**data)
    return CreativeTemplate(**body.model_dump())


def _get(db, key):
    row = db.get(CreativeTemplate, key)
    if row is None:
        fail(40004, "模板不存在")
    return row


@router.get("/admin/templates")
def admin_templates(db: DB, app_code: CreativeApp | Literal[""] | None = None):
    query = select(CreativeTemplate).order_by(CreativeTemplate.id)
    if app_code:
        query = query.filter_by(app_code=app_code)
    return [fields(row) for row in db.scalars(query)]


@router.post("/admin/templates")
def create_template(body: TemplateInput, db: DB):
    row = _new_template(body)
    _validate(row)
    return fields(add(db, row))


@router.post("/admin/templates/batch-import")
def import_templates(body: TemplateBatch | TemplateList, db: DB):
    batch = body if isinstance(body, TemplateBatch) else TemplateBatch(items=body)
    if not batch.items and not (batch.exported_at and batch.count == 0):
        fail(40001, "导入列表为空，请至少包含 1 条模板")
    if batch.exported_at and batch.count is not None and batch.count != len(batch.items):
        fail(40001, "备份模板数量不一致")
    rows = [_new_template(item) for item in batch.items]
    for row in rows:
        _validate(row)
    db.add_all(rows)
    db.flush()
    return {"count": len(rows), "imported_count": len(rows), "items": [fields(row) for row in rows]}


@router.get("/admin/templates/batch-export")
def export_templates(db: DB, app_code: CreativeApp | Literal[""] | None = None):
    items = admin_templates(db, app_code)
    for item in items:
        del item["id"]
    return {"count": len(items), "items": items}


@router.get("/admin/templates/export")
def export_catalog(db: DB, app_code: CreativeApp | Literal[""] | None = None):
    return {"exported_at": stamp(), **export_templates(db, app_code)}


@router.post("/admin/templates/{id}/preview-prompt")
def preview_prompt(id: int, body: VariablesInput, db: DB):
    rendered, _ = render_prompt(body.variables, _get(db, id))
    return {"template_id": id, "rendered_prompt": rendered}


@router.put("/admin/templates/{id}")
def update_template(id: int, body: TemplateEdit, db: DB):
    row = _get(db, id)
    if body.id is not None and body.id != id:
        fail(40001, "模板编号不一致")
    changes = body.model_dump(exclude={"id"}, exclude_unset=True, exclude_none=True)
    if not changes:
        fail(40001, "请提供修改内容")
    for key, value in changes.items():
        setattr(row, key, value)
    _validate(row)
    return fields(row)


@router.delete("/admin/templates/{id}")
def delete_template(id: int, db: DB):
    db.delete(_get(db, id))
    return {"id": id, "deleted": True}


@router.get("/merchant/creative/{app_code}/templates")
def merchant_templates(app_code: CreativeApp, db: DB, category: str = "", style: str = "", keyword: str = ""):
    # main.prepare authorizes the app before handling any idempotency replay.
    query = select(CreativeTemplate).filter_by(app_code=app_code, enabled=True).order_by(CreativeTemplate.id)
    if category.strip():
        query = query.filter_by(category=category.strip())
    if style.strip():
        query = query.filter_by(style=style.strip())
    if keyword.strip():
        columns = (CreativeTemplate.title, CreativeTemplate.category, CreativeTemplate.style,
                   CreativeTemplate.sample_script)
        query = query.where(or_(*(column.icontains(keyword.strip(), autoescape=True) for column in columns)))
    public = ("id", "app_code", "category", "title", "style", "sample_script", "duration_sec", "page_count",
              "enabled", "variables_schema", "model_code", "aspect_ratio", "cover_url", "sample_video_url", "tags")
    items = []
    for row in db.scalars(query):
        item = {key: getattr(row, key) for key in public}
        item["variables_schema"] = row.variables_schema or [
            {"key": key, "label": label, "placeholder": placeholder, "required": False}
            for key, label, placeholder in (
                ("store_name", "门店/品牌名", "如：拾光咖啡"),
                ("product_name", "产品/套餐名", "如：双人下午茶套餐"),
                ("selling_points", "核心卖点/价格", "如：现磨咖啡配甜点，双人68元"),
                ("scene_style", "画面风格/补充", "如：自然光、温馨门店"))]
        # Build public copy independently; never derive it from the confidential instructions.
        medium = "商品图片" if row.app_code in IMAGE_GEN_APPS else "推广短视频"
        item["user_prompt_template"] = (
            f"请为「{{store_name}}」的「{{product_name}}」制作{medium}。"
            "重点展示：{selling_points}。画面风格与补充要求：{scene_style}。"
            "突出商品细节和真实使用场景，表达清晰自然，不编造价格与功效。")
        if row.app_code in ("shop_review", "short_drama", "video_gen"):
            seconds = max(1, min(60, row.duration_sec or 15))
            count = min(3, seconds)
            boundaries = [seconds * i // count for i in range(count + 1)]
            actions = (
                "店主 (S1) 将展示品轻放到台面，镜头缓慢向前推进，最终停在双手与展示品的近景。",
                "店主 (S1) 指向展示品的一处细节，镜头从左向右缓慢横摇，最终停在该细节的特写。",
                "店主 (S1) 向来客微笑致意，镜头缓慢向后拉远，最终停在店主与门店环境的中景。",
            )
            shots = "\n".join(f"{boundaries[i]}–{boundaries[i + 1]} 秒：{actions[i]}" for i in range(count))
            item["user_prompt_template"] = (
                "商业广告与电影质感，真实自然光，人物和展示品前后一致。画面风格：{scene_style}。\n"
                + shots + "\n店主 (S1) 用标准普通话、咬字清晰、语速舒缓自然地说：“欢迎来到{store_name}，"
                "为你推荐{product_name}，{selling_points}。”\n"
                "环境声与动作声：保留门店轻微环境声、衣料摩擦与展示品接触台面的声音。\n"
                "轻快舒缓的背景轻音乐，音量低于口播。\n"
                "门店名、产品名与价格仅通过口播表达，不编造价格或功效。"
                "画面中不要出现任何文字、字幕、水印或价格标签。" + NO_TEXT + "。")
        items.append(item)
    return items


# Ordered matches keep a category stable across database IDs and Python processes.
_COVER_RULES = (
    ("bakery", "烘焙|甜品"), ("coffee", "咖啡|下午茶"), ("tea", "茶叶|茶饮"),
    ("fresh", "生鲜|果蔬"), ("food", "餐饮|美食|零食|厨房|双人餐"),
    ("home", "家居|家具|门窗|建材|收纳|家纺"), ("beauty", "美妆|护肤|个护"),
    ("care", "美发|美容|美业|丽人|养护|清洁"), ("fashion", "服饰|鞋靴|鞋包|穿搭"),
    ("digital", "数码|3C"), ("kids", "亲子|母婴|玩具"), ("fitness", "运动|健身|户外"),
    ("hotel", "酒店|民宿|旅行"), ("pet", "宠物"), ("flower", "花艺|绿植"),
    ("opening", "开业"), ("promo", "团购|大促|促销|限时|新品|会员|宣传"),
    ("local", "同城|休闲|娱乐|书店|门店"),
)


def _cover_slug(app_code, category):
    for slug, pattern in _COVER_RULES:
        if re.search(pattern, category):
            return slug
    return {"shop_review": "local", "promo_image": "promo", "video_gen": "local"}.get(app_code, "general")


def seed(db):
    # Append the new catalog after the original seed so template IDs match upgraded databases.
    if not db.get(CatalogSeed, 1):
        _seed_original(db)
    if not db.get(CatalogSeed, 2):
        from .creative_presets import video_templates
        db.add_all(CreativeTemplate(**item) for item in video_templates())
        db.add(CatalogSeed(version=2))
    if not db.get(CatalogSeed, 3):
        _seed_commercial(db)
    if not db.get(CatalogSeed, 4):
        db.flush()
        for row in db.scalars(select(CreativeTemplate).filter_by(cover_url="")):
            row.cover_url = f"/showcase/covers/{_cover_slug(row.app_code, row.category)}.jpg"
        db.add(CatalogSeed(version=4))
    if not db.get(CatalogSeed, 5):
        db.flush()
        query = select(CreativeTemplate).where(
            CreativeTemplate.sample_video_url == "",
            CreativeTemplate.app_code.in_(("shop_review", "short_drama", "video_gen")),
        )
        for row in db.scalars(query):
            row.sample_video_url = f"/showcase/cases/{row.app_code}_demo.mp4"
        db.add(CatalogSeed(version=5))


def _seed_commercial(db):
    from .creative_presets import commercial_templates, video_instructions

    # Identify the original seed by its public script as well as its name. Admin-created
    # templates without a system prompt must remain editable as free-form scripts.
    originals = {(code, title, script) for code, entries in (("shop_review", REVIEWS), ("short_drama", DRAMAS))
                 for _, title, _, _, script in entries}
    query = select(CreativeTemplate).where(CreativeTemplate.app_code.in_(("shop_review", "short_drama")),
                                            CreativeTemplate.system_prompt == "")
    for row in db.scalars(query):
        if (row.app_code, row.title, row.sample_script) in originals:
            prompt, schema = video_instructions(row.app_code, row.sample_script)
            row.system_prompt = prompt
            if not row.variables_schema:
                # Original clients still send a complete script without form variables.
                row.variables_schema = [{**field, "required": False} for field in schema]
    db.add_all(CreativeTemplate(**item) for item in commercial_templates())
    db.add(CatalogSeed(version=3))


def _seed_original(db):
    for app_code, scripts in (("shop_review", REVIEWS), ("short_drama", DRAMAS)):
        for category, title, style, seconds, script in scripts:
            db.add(CreativeTemplate(app_code=app_code, category=category, title=title, style=style,
                                    sample_script=script, duration_sec=seconds, page_count=0))
    for category, title, style, script in DETAILS:
        db.add(CreativeTemplate(app_code="ecom_detail", category=category, title=title, style=style,
                                sample_script=script, duration_sec=0, page_count=6))
    db.add(CatalogSeed(version=1))


# Each video idea includes a shot sequence and lines that can be localized by the merchant.
REVIEWS = (
    ("餐饮美食", "赶早吃一碗手擀面", "第一视角", 18,
     "跟着擀面杖的声音进店。老板，这碗面要醒多久？拍下切面、下锅、浇卤，挑起一筷子，报出今天这碗的价格。"),
    ("咖啡茶饮", "靠窗喝一杯手冲", "慢节奏特写", 20,
     "今天不点拿铁，试试黑板上的当季豆。拍研磨、闷蒸和第一滴咖啡，坐到窗边，分别说说热饮和放凉后的风味。"),
    ("烘焙甜品", "掰开刚出炉的可颂", "原声实拍", 15,
     "先听外壳裂开的声音，再看切面里的蜂窝。跟拍师傅给下一盘刷蛋液，结尾问清下午几点还有新鲜出炉的一批。"),
    ("餐饮美食", "两个人怎么点火锅", "双人对话", 25,
     "“咱俩能吃完吗？”镜头扫过菜单的半份区。拍鸳鸯锅两边下菜，展示实际分量，结账时把锅底、蘸料和菜品分开列。"),
    ("家居建材", "临街房选窗实测", "对比体验", 22,
     "这条路的车流声，关上窗还听得到吗？手机固定在同一位置，原声记录开窗和关窗。再近拍密封条，问清样窗的玻璃配置。"),
    ("美发造型", "下班后的短发改造", "跟拍日记", 25,
     "我每天只有五分钟打理头发。先让发型师看发旋，再拍修剪层次和吹风方向。用同一机位记录背面，带走一个在家能做的造型动作。"),
    ("运动健身", "第一次走进攀岩馆", "新手体验", 28,
     "从租鞋柜走到新手墙，跟教练确认落地垫和下墙方式。拍一段低位横移，最后指给大家看难度标和适合预约的入门场次。"),
    ("亲子乐园", "雨天带娃去哪玩", "路线导览", 20,
     "从入口储物柜出发，依次拍低龄区、手工桌和家长休息区。给身高限制牌一个近景，离场前问问当天能不能二次入园。"),
    ("宠物服务", "看一只小狗洗澡", "萌宠旁白", 18,
     "今天我来当店里的小客人。先闻闻毛巾，再梳毛、冲洗、吹干。拍下单独清洁工具的过程，最后让主人摸摸蓬松的耳朵。"),
    ("汽车养护", "一趟精洗都洗了哪", "流程拆解", 24,
     "先拍轮毂缝和脚垫下的灰。跟着师傅看预冲、刷洗和车内吸尘，再回到同一角度复拍，补上这次服务包含的项目和用时。"),
    ("酒店民宿", "推开山景房的窗", "一镜到底", 20,
     "从门口放下行李，走过洗手间和床边，一把拉开窗帘。拍清窗外的真实视野，指明这是哪种房型，早餐要走多远。"),
    ("休闲娱乐", "从泥团到一只杯子", "手作纪实", 30,
     "这团泥，今天能直接带走吗？拍老师示范定中心，跟拍拉坯和刻字。展示上次烧好的成品，讲清上釉、烧制和取件时间。"),
    ("服饰穿搭", "一件衬衫试穿三次", "换装快剪", 15,
     "先穿常规码扎进裤腰，再换大一码当外套，最后卷袖配长裙。三次都拍肩线和衣长，屏幕标出试穿者身高和对应尺码。"),
    ("花艺绿植", "挑一束不撞色的花", "店主问答", 18,
     "“朋友家是浅木色，送什么花？”跟花艺师选主花、搭配叶材、剪出高低差。最后拍包装完成的样子，教一个换水小窍门。"),
    ("书店文创", "找一处能坐下读书的角落", "安静漫游", 20,
     "从店员推荐书架开始，翻到一本本地作者的散文集。沿走廊找靠窗座位，拍阅读区的开放时间和本周分享会报名牌。"),
    ("生鲜零售", "跟着店长挑当季水果", "实用教学", 18,
     "同一筐水果，今天吃和周末吃怎么选？请店长各挑一个，近拍表皮、果蒂和切面。最后看当日价签，问清回家怎么存放。"),
)

DRAMAS = (
    ("咖啡茶饮", "会议前借一把剪刀", "办公室反转", 18,
     "同事抱着咖啡袋冲进来：“借剪刀！”我拉开易撕口，撑开挂耳架在杯沿。“那我借点热水。”镜头切到两只杯子并排滴滤。"),
    ("家居收纳", "玄关失踪的钥匙", "家庭喜剧", 20,
     "“又把钥匙放哪儿了？”两人同步翻包。画面倒回昨晚，进门随手把钥匙挂上磁吸挂钩。镜头回到玄关：“这回连备用的都在。”"),
    ("厨房用具", "谁洗这一摞饭盒", "情侣对话", 20,
     "“带三道菜，得洗三个盒子？”她拎出分格餐盒，依次装入饭、菜和水果。他取下隔板冲洗：“明天的午饭我也带一份。”"),
    ("服饰穿搭", "十分钟后有个面试", "倒计时换装", 15,
     "手机弹出视频面试提醒。室友：“你穿这身？”主角把针织开衫翻到纯色面，扣好领口。面试结束再翻回印花面：“走，逛街。”"),
    ("美妆个护", "谁动了我的粉底", "闺蜜悬疑", 22,
     "“你偷用我的色号了？”朋友把两张试色卡并排移到窗边。“原来是灯光！”镜头切换室内和自然光，定格在两人实际试用的色号。"),
    ("数码配件", "插座旁的最后一个位子", "通勤喜剧", 18,
     "候车室只剩一个插座，两人同时递出充电线。“你先。”“一起吧。”拿出双口充电器，拍清两个接口和同时供电时的功率标注。"),
    ("母婴用品", "爸爸也会打包了", "亲子日常", 24,
     "“纸巾呢？”爸爸拉开侧袋。“水杯呢？”转到保温隔层。“那你的东西呢？”他从背带小袋摸出车钥匙，一家人笑着出门。"),
    ("户外运动", "说好轻装出门的", "好友互怼", 22,
     "“你把客厅也搬来了？”好友展开折叠椅坐下。收营时一拉一折，装进背包侧袋。“等等，你发个尺寸给我，我也量量包。”"),
    ("宠物用品", "掉毛案的另一位嫌疑人", "侦探喜剧", 17,
     "沙发上一层毛，猫一脸无辜。主人拿除毛刷来回推两次，打开集毛盒。镜头转向穿毛衣的室友：“这根蓝色的，怎么解释？”"),
    ("零食特产", "追剧时别出声", "原声喜剧", 15,
     "“嘘，关键剧情！”咔嚓一声，室友扭头盯着我。近拍冻干果片的断面。下一秒又是咔嚓一声，这回她也捏着一片。"),
    ("鞋靴箱包", "下班后直接去球场", "双线切换", 23,
     "同事：“球鞋也跟电脑放一起？”我拉开背包底部独立鞋仓。切到球场，把鞋换上，电脑仍在夹层里。“你看，刚好各住一层。”"),
    ("清洁用品", "白衬衫遇上早餐", "通勤急救", 20,
     "“快看你袖口！”主角停在电梯前，拿出去渍笔。先看洗标，再按说明在隐蔽处试用。镜头记录轻按和吸干后的实际效果。"),
    ("家居建材", "样窗前的两通电话", "场景对照", 25,
     "“你那边怎么这么吵？”展厅店员指指开着的样窗。主角关窗再回拨，保持现场原声。“这扇怎么配的？”切到玻璃和窗框剖面。"),
    ("文具办公", "被打断的灵感", "同事对戏", 16,
     "“你刚在会上说的点子呢？”同事摊开活页本，取出速记页，换到项目分区。“在这儿，连你画的小草图一起归档了。”"),
    ("旅行用品", "行李箱里的空位", "旅行反转", 20,
     "“别买伴手礼了，箱子满了！”朋友拉上衣物收纳袋的压缩拉链，把衣服竖着排好。空出的一格刚好装下两盒点心。"),
    ("家纺床品", "被芯又跑到哪儿了", "居家短剧", 22,
     "“我这半边怎么只有被套？”两人把被套翻过来，将四角绑带逐一固定，再翻回铺平。次日清晨：“这次，轮到枕头失踪了。”"),
)

# The six clauses correspond to the six screens in the detail-page preset.
DETAILS = (
    ("咖啡茶饮", "单一产地咖啡豆风味卡", "暖调手绘",
     "① 杯中风味与豆袋同框 ② 产区和海拔地图 ③ 处理法与烘焙度 ④ 干香、入口、余韵 ⑤ 建议粉水比与水温 ⑥ 净含量、烘焙日期和保存方式"),
    ("家居建材", "系统窗选型说明书", "蓝图剖面",
     "① 实景阳台展示开启方向 ② 窗框剖面标注型材 ③ 玻璃组合与厚度 ④ 五金和密封结构 ⑤ 测量方式与适配洞口 ⑥ 报价包含项及安装范围"),
    ("美妆个护", "口红试色图鉴", "自然光实拍",
     "① 主推色妆效 ② 全系色号排列 ③ 同一光源下薄涂和厚涂 ④ 膏体纹理特写 ⑤ 成分表与净含量 ⑥ 包装批号、保质期及色差提示"),
    ("服饰穿搭", "通勤衬衫版型档案", "杂志排版",
     "① 上身正面全景 ② 侧身与后背垂坠效果 ③ 领口及袖口细节 ④ 面料成分与透光实拍 ⑤ 平铺尺寸和试穿参考 ⑥ 洗护图标与晾晒方式"),
    ("鞋靴箱包", "双肩包能装下什么", "平铺拆解",
     "① 真人背负比例 ② 包身三围和空包重量 ③ 主仓实装物品清单 ④ 电脑夹层内尺寸 ⑤ 肩带与拉链细节 ⑥ 配色和随包附件"),
    ("数码配件", "桌面充电器接口地图", "深色科技",
     "① 桌面多设备场景 ② 每个输出口编号 ③ 单口输出参数 ④ 多口同时使用时的功率分配 ⑤ 支持协议及线材条件 ⑥ 包装清单与使用注意事项"),
    ("厨房用具", "一口锅的结构与尺寸", "厨房实景",
     "① 成菜端上餐桌 ② 锅口、锅底和锅高标尺 ③ 锅体材质剖面 ④ 锅柄与锅盖细节 ⑤ 可用炉具图示 ⑥ 清洗、养护及禁用工具"),
    ("家纺床品", "四件套卧室配色方案", "柔光家居",
     "① 整床铺陈 ② 同光线下的面料色卡 ③ 织纹和纤维成分 ④ 拉链、绑带与走线 ⑤ 床单款和床笠款尺寸对照 ⑥ 套件数量与洗护要求"),
    ("零食特产", "坚果礼盒开箱清单", "节庆礼赠",
     "① 礼盒正面与手提袋 ② 展开内盒排列 ③ 各款果仁近景 ④ 分袋克重和总净含量 ⑤ 配料与致敏原信息 ⑥ 保质期、贮存和发货包装"),
    ("户外运动", "露营帐篷搭建指南", "户外图解",
     "① 营地全景与人数参考 ② 展开尺寸和睡垫布局 ③ 帐杆、外帐及内帐材质 ④ 通风口与门厅 ⑤ 搭建步骤图 ⑥ 打包尺寸、重量和配件表"),
    ("宠物用品", "猫咪出行包选码", "宠物视角",
     "① 实拍猫咪进包 ② 测量身长和肩高 ③ 内部净尺寸及承重说明 ④ 透气网和观察窗 ⑤ 双向拉链与固定扣 ⑥ 底垫拆洗和收纳示意"),
    ("母婴用品", "儿童餐具分龄选购", "明快插画",
     "① 餐桌使用场景 ② 各件尺寸和容量 ③ 接触食物部分的材质 ④ 握柄与防滑底座特写 ⑤ 清洗方式与耐温标识 ⑥ 适用年龄和监护提示"),
    ("家具收纳", "模块书架自由组合", "等距示意图",
     "① 客厅组合实景 ② 单格内径与板厚 ③ 横排和竖排占地对照 ④ 单层承重条件 ⑤ 连接件及固定方式 ⑥ 组装工具和配送清单"),
    ("花艺绿植", "桌面绿植到家指南", "植物图鉴",
     "① 书桌摆放比例 ② 实发株高与冠幅范围 ③ 花盆外径及底孔 ④ 散射光摆放建议 ⑤ 观察土壤后浇水的步骤 ⑥ 运输包装及到货缓苗提示"),
    ("文具办公", "手账本内页试写", "纸张拼贴",
     "① 展示封面和书脊 ② 平摊尺寸与总页数 ③ 月历、周计划和空白页 ④ 纸张克重及网格间距 ⑤ 三种笔迹正反面对照 ⑥ 随附贴纸和可选封色"),
    ("汽车用品", "后备箱收纳箱适配表", "实测标注",
     "① 满载与整理后的后备箱 ② 箱体展开长宽高 ③ 折叠后厚度 ④ 隔板位置和提手走线 ⑤ 尾门开合与轮拱避让测量 ⑥ 选码、安装和清洁说明"),
)
