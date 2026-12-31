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
from .core import Base, fail, money
from .creative_catalog import (
    DEFAULT_VIDEO_MODEL, AspectRatio, CreativeApp, CreativeTemplate, VariablesInput, render_prompt,
)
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
    if app_code == "ecom_detail":
        default = "set_6_pages" if template and template.page_count == 6 else "single_poster"
        key = default if body.spec_key is None else body.spec_key
        if key not in ("single_poster", "set_6_pages"):
            fail(40001, "无效的详情图规格")
        pages = 1 if key == "single_poster" else 6
        quantity = 1
    else:
        key = "render"
        quantity = body.duration_sec if "duration_sec" in body.model_fields_set else (
            template.duration_sec if template else 15)
        if quantity is None or not 1 <= quantity <= 30:
            fail(40001, "成片时长必须为 1 至 30 秒")

    provider, model, ratio = "mock", None, body.aspect_ratio
    demo = creative_media.demo_environment()
    screens = (body.screens or []) if app_code == "ecom_detail" else []
    if app_code == "video_gen":
        key = "video_second"
        model = template.model_code if template else DEFAULT_VIDEO_MODEL
        ratio = ratio or (template.aspect_ratio if template else "9:16")
        if template:
            prompt, caption = render_prompt(body.variables, template, prompt=body.prompt, title=body.title)
        elif body.prompt:
            prompt = caption = body.prompt
        else:
            fail(40001, "请填写视频创作内容")
        config = ai_providers.runtime_config(db, user.merchant, app_code, "video_gen", demo=demo)
        provider = config["provider_type"]
        if provider != "local_demo" and body.ref_asset_ids:
            fail(40001, "在线文生视频暂不支持参考图")
        if provider == "bailian" and quantity not in (5, 10, 15):
            fail(40001, "百炼文生视频支持 5、10 或 15 秒")
        # Pricing remains tied to the approved template spec, independent of the upstream model alias.
        upstream = model if model != DEFAULT_VIDEO_MODEL else config["default_model"]
        video = {"mode": "video", "model_code": upstream, "duration_sec": quantity, "aspect_ratio": ratio,
                 "resolution": "720P", "prompt": caption if provider == "local_demo" else prompt}
    elif not body.prompt and not any(s.get("heading") or s.get("copy") for s in screens):
        fail(40001, "请填写创作内容")

    if len(set(body.ref_asset_ids)) != len(body.ref_asset_ids):
        fail(40001, "请勿重复选择参考图")
    image_ids = set(body.ref_asset_ids) | {s["asset_id"] for s in screens if s.get("asset_id")}
    images = {aid: assets.asset_path(creative_jobs.get_asset(db, user, aid, "image")) for aid in image_ids}
    refs = [images[aid] for aid in body.ref_asset_ids]
    if app_code == "ecom_detail":
        config = ai_providers.runtime_config(db, user.merchant, app_code, "image_gen", demo=demo)
        provider = config["provider_type"]
        screen_refs = [images.get(s.get("asset_id")) for s in screens]
    matrix.require_space(user.merchant)
    task = creative_jobs.start(db, user, app_code, key, quantity, body.title, ref_count=len(images), model_code=model)
    request = {**body.model_dump(), "spec_key": key, "template": fields(template) if template else None,
               "aspect_ratio": ratio,
               "duration_sec": quantity if app_code != "ecom_detail" else None}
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
        if app_code == "ecom_detail":
            visual = None
            if provider != "local_demo":
                # One upstream key visual per order. Never send local merchant asset paths or credentials.
                subject = "，".join(s.get("heading", "") + s.get("copy", "") for s in screens)
                brief = f"商品摄影，{body.title}，{body.prompt}，{subject}，{body.theme_style}，无文字、无水印"
                try:
                    visual = ai_inference.generate_image(config, brief)
                except Exception:
                    if not (demo and config["fallback_to_local_demo"]) or config.get("service_source") == "oem_own":
                        raise
            return creative_media.poster(body.title, body.prompt, pages, refs=refs, theme_style=body.theme_style,
                                         price_label=body.price_label, screens=screens, screen_refs=screen_refs,
                                         key_visual=visual)
        subtitle = template.style if template else ("探店实拍" if app_code == "shop_review" else "短剧带货")
        return creative_media.video(body.title, body.prompt, quantity, subtitle=subtitle, refs=refs,
                                    preset="warm" if app_code == "shop_review" else "modern")

    return creative_jobs.deliver(db, user, task, details(row, task), produce,
                                 lambda final, current: details(row, current), provider=provider)
