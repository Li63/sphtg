"""Template and free-form merchant creations for shop reviews, short dramas and commerce."""
from typing import Annotated, Literal, TypedDict

from fastapi import APIRouter
from pydantic import Field, StrictInt, field_validator
from sqlalchemy import JSON, ForeignKey, select
from sqlalchemy.orm import Mapped, mapped_column

from . import ai_inference, ai_providers, assets, creative_jobs, creative_media, matrix, matrix_provider
from .billing_models import Task
from .billing_queries import history_agent_id
from .commerce import Id, Name, TenantRow, add, fields
from .core import IMAGE_GEN_APPS, Base, fail, money
from .creative_catalog import (
    DEFAULT_VIDEO_MODEL, AspectRatio, CreativeApp, CreativeTemplate, VariablesInput, render_prompt,
)
from .group_buy_models import Product
from .identity import DB, Principal

router = APIRouter(prefix="/api/v1/merchant/creative/{app_code}", tags=["模板与自由创作"])


class Creation(TenantRow, Base):
    __tablename__ = "creative_creations"
    task_id: Mapped[str] = mapped_column(ForeignKey("tasks.task_id"), unique=True)
    # Snapshot the template with the prompt so edits and deletions cannot rewrite history.
    request_json: Mapped[dict] = mapped_column(JSON)


class Screen(TypedDict, total=False):
    heading: Annotated[str, Field(max_length=200)]
    copy: Annotated[str, Field(max_length=2000)]
    asset_id: Id | None


class CreateIn(VariablesInput):
    mode: Literal["template", "free"]
    template_id: Id | None = None
    product_id: Id | None = None
    title: Name
    prompt: str = Field(default="", max_length=10000)
    aspect_ratio: AspectRatio | None = None
    duration_sec: StrictInt | None = None
    spec_key: str | None = None
    ref_asset_ids: list[Id] = Field(default_factory=list, max_length=12)
    theme_style: Literal["luxury_gold", "food_red", "fresh_craft", "tech_blue"] = "food_red"
    price_label: str = Field(default="", max_length=100)
    screens: list[Screen] | None = Field(default=None, min_length=1, max_length=6)

    @field_validator("screens")
    @classmethod
    def check_screen_content(cls, screens):
        for screen in screens or ():
            if not (screen.get("heading", "").strip() or screen.get("copy", "").strip()):
                raise ValueError("每屏至少填写标题或文案")
        return screens


def details(row, task):
    return {
        "id": row.id, "task_id": task.task_id, "app_code": task.app_code,
        "product_id": row.request_json.get("product_id"),
        "title": row.request_json["title"], "mode": row.request_json["mode"],
        "status": task.status, "charged_points": money(task.charged_points),
        "outputs": task.outputs or [],
        "result_url": task.outputs[0]["url"] if task.outputs else None, "created_at": row.created_at,
        "asset_id": task.outputs[0]["asset_id"] if task.outputs else None,
        "screen_urls": [output["url"] for output in task.outputs[1:]] if task.outputs else [],
        "model_code": task.model_code, "aspect_ratio": row.request_json.get("aspect_ratio"),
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
    if body.product_id is not None:
        product = db.scalar(select(Product.id).filter_by(
            merchant_id=user.merchant_id, id=body.product_id, status="on_sale"))
        if product is None:
            fail(40001, "请选择本店在售的团购商品")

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
    single_image = app_code in IMAGE_GEN_APPS
    is_video = not single_image and app_code != "ecom_detail"
    screens = (body.screens or []) if app_code == "ecom_detail" else []
    ratio = body.aspect_ratio
    model = None
    if single_image:
        if body.spec_key not in (None, "single_image"):
            fail(40001, "无效的图片生成规格")
        key, quantity = "single_image", 1
        ratio = ratio or (template.aspect_ratio if template else "1:1")
    elif app_code == "ecom_detail":
        default = "set_6_pages" if template and template.page_count == 6 else "single_poster"
        key = default if body.spec_key is None else body.spec_key
        if key not in ("single_poster", "set_6_pages"):
            fail(40001, "无效的详情图规格")
        pages = 1 if key == "single_poster" else 6
        quantity = 1
    else:
        key = "video_second" if app_code == "video_gen" else "render"
        if app_code == "video_gen":
            model = template.model_code if template else DEFAULT_VIDEO_MODEL
        ratio = ratio or (template.aspect_ratio if template else "9:16")
        quantity = body.duration_sec if "duration_sec" in body.model_fields_set else (
            template.duration_sec if template else 15)
        if quantity is None or not 1 <= quantity <= 30:
            fail(40001, "成片时长必须为 1 至 30 秒")

    # Only the upstream request may include private directions. Local assets use public copy.
    if template and app_code != "ecom_detail":
        prompt, caption = render_prompt(body.variables, template, prompt=body.prompt, title=body.title)
    elif body.prompt or any(s.get("heading") or s.get("copy") for s in screens):
        prompt = caption = body.prompt
    else:
        fail(40001, "请填写创作内容")

    if len(set(body.ref_asset_ids)) != len(body.ref_asset_ids):
        fail(40001, "请勿重复选择参考图")
    image_ids = set(body.ref_asset_ids) | {s["asset_id"] for s in screens if s.get("asset_id")}
    images = {aid: assets.asset_path(creative_jobs.get_asset(db, user, aid, "image")) for aid in image_ids}
    refs = [images[aid] for aid in body.ref_asset_ids]
    demo = creative_media.demo_environment()
    capability = "video_gen" if is_video else "image_gen"
    config = ai_providers.runtime_config(db, user.merchant, app_code, capability, demo=demo)
    provider = config["provider_type"]
    # OEM-owned jobs must never settle as paid upstream work after a local fallback.
    local_fallback = demo and config["fallback_to_local_demo"] and config.get("service_source") != "oem_own"
    if is_video:
        if provider != "local_demo" and body.ref_asset_ids:
            fail(40001, "在线文生视频暂不支持参考图")
        if app_code == "video_gen" and provider == "bailian" and quantity not in (5, 10, 15):
            fail(40001, "百炼文生视频支持 5、10 或 15 秒")
        # Pricing remains tied to the approved spec, independent of the upstream model alias.
        upstream = model if model and model != DEFAULT_VIDEO_MODEL else config["default_model"]
        video = {"mode": "video", "model_code": upstream, "duration_sec": quantity, "aspect_ratio": ratio,
                 "resolution": "720P", "prompt": caption if provider == "local_demo" else prompt}
    elif app_code == "ecom_detail":
        screen_refs = [images.get(s.get("asset_id")) for s in screens]
    matrix.require_space(user.merchant)
    task = creative_jobs.start(db, user, app_code, key, quantity, body.title, ref_count=len(images), model_code=model)
    request = {**body.model_dump(), "spec_key": key, "template": fields(template) if template else None,
               "aspect_ratio": ratio,
               "duration_sec": quantity if is_video else None}
    row = add(db, Creation(merchant_id=user.merchant_id, task_id=task.task_id, request_json=request))
    for asset_id in images:
        assets.reference(db, user.merchant_id, asset_id, "creative_creation", row.id)

    def produce():
        if app_code == "video_gen":
            if provider == "local_demo" or config.get("legacy"):
                content = matrix_provider.generate_media(config, video, refs)
            else:
                content = ai_inference.generate_video({**config, "default_model": video["model_code"]}, video)
            return "团购创作.mp4", "video", content
        if is_video:
            if provider != "local_demo":
                try:
                    content = ai_inference.generate_video(config, video)
                    return "探店视频.mp4" if app_code == "shop_review" else "带货短剧.mp4", "video", content
                except Exception:
                    if not local_fallback:
                        raise
            subtitle = template.style if template else ("探店实拍" if app_code == "shop_review" else "短剧带货")
            return creative_media.video(body.title, caption, quantity, subtitle=subtitle, refs=refs,
                                        preset="warm" if app_code == "shop_review" else "modern", aspect_ratio=ratio)

        visual = None
        if provider != "local_demo":
            # Never send local asset paths or credentials as part of the creative brief.
            if single_image:
                brief = prompt
            else:
                subject = "，".join(s.get("heading", "") + s.get("copy", "") for s in screens)
                brief = f"商品摄影，{body.title}，{body.prompt}，{subject}，{body.theme_style}，无文字、无水印"
            try:
                options = {**config, "aspect_ratio": ratio} if single_image else config
                visual = ai_inference.generate_image(options, brief)
            except Exception:
                if not local_fallback:
                    raise
        if single_image:
            theme = body.theme_style if "theme_style" in body.model_fields_set else None
            return creative_media.commercial_image(app_code, body.title, body.prompt, body.variables, ratio,
                                                   refs=refs, theme_style=theme, key_visual=visual,
                                                   category=template.category if template else "")
        return creative_media.poster(body.title, body.prompt, pages, refs=refs, theme_style=body.theme_style,
                                     price_label=body.price_label, screens=screens, screen_refs=screen_refs,
                                     key_visual=visual)

    return creative_jobs.deliver(db, user, task, details(row, task), produce,
                                 lambda final, current: details(row, current), provider=provider)
