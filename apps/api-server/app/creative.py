"""Template and free-form merchant creations for shop reviews, short dramas and commerce."""
from typing import Annotated, Literal, TypedDict

from fastapi import APIRouter, Query
from pydantic import Field, StrictInt, StrictBool, field_validator, model_validator
from sqlalchemy import JSON, ForeignKey, select
from sqlalchemy.orm import Mapped, mapped_column

from . import ai_inference, ai_providers, assets, billing, creative_jobs, creative_media, creative_pricing, matrix, matrix_provider
from .billing_models import Task, Settlement
from .billing_queries import history_agent_id
from .commerce import Id, Name, TenantRow, add, fields
from .core import IMAGE_GEN_APPS, Base, fail, money
from .creative_catalog import (
    DEFAULT_VIDEO_MODEL, AspectRatio, CreativeApp, CreativeTemplate, VariablesInput, check_creative_app, render_prompt,
)
from .group_buy_models import Product
from .identity import DB, Principal
from .creative_speech import commercial_video_prompt

router = APIRouter(prefix="/api/v1/merchant/creative", tags=["模板与自由创作"])


@router.get("/video-models")
def video_models(db: DB, user: Principal, app_code: Literal["video_gen", "shop_review", "short_drama"] = "video_gen", duration_sec: int = Query(15, ge=1, le=60), template_id: Id | None = None):
    check_creative_app(db, user.merchant, app_code)
    catalog = ai_providers.model_catalog(db, user.merchant, app_code, "video_gen", demo=creative_media.demo_environment())
    return creative_pricing.priced_catalog(db, user.merchant, app_code, catalog, duration=duration_sec, template_id=template_id)


@router.get("/image-models")
def image_models(db: DB, user: Principal, app_code: Literal["product_image", "promo_image", "ecom_detail"] = "product_image", spec_key: str | None = None, template_id: Id | None = None):
    check_creative_app(db, user.merchant, app_code)
    catalog = ai_providers.model_catalog(db, user.merchant, app_code, "image_gen", demo=creative_media.demo_environment())
    return creative_pricing.priced_catalog(db, user.merchant, app_code, catalog, spec_key=spec_key, template_id=template_id)


class QuoteInput(VariablesInput):
    generation_mode: Literal['text', 'first_last_frame', 'reference_images'] | None = None
    first_frame_asset_id: Id | None = None
    last_frame_asset_id: Id | None = None
    generate_audio: StrictBool | None = None
    extra_notes: str = Field(default='', max_length=4000)
    draft_id: Id | None = None
    ref_asset_ids: list[Id] = Field(default_factory=list, max_length=12)
    channel_id: Id | None = None
    model_code: str = Field(min_length=1, max_length=200)
    duration_sec: StrictInt | None = Field(default=None, ge=1, le=60)
    template_id: Id | None = None
    spec_key: str | None = None
    aspect_ratio: str | None = None
    resolution: str | None = None


@router.post('/{app_code}/quote')
def quote_creation(app_code: CreativeApp, body: QuoteInput, db: DB, user: Principal):
    return creative_pricing.issue(db, user.merchant, app_code, body.model_dump())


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
    generation_mode: Literal['text', 'first_last_frame', 'reference_images'] | None = None
    first_frame_asset_id: Id | None = None
    last_frame_asset_id: Id | None = None
    generate_audio: StrictBool | None = None
    extra_notes: str = Field(default='', max_length=4000)
    draft_id: Id | None = None
    quote_id: str | None = Field(default=None, max_length=100)
    mode: Literal["template", "free"]
    template_id: Id | None = None
    product_id: Id | None = None
    title: Name
    prompt: str = Field(default="", max_length=10000)
    aspect_ratio: str | None = Field(default=None, pattern=r"^[1-9][0-9]{0,2}:[1-9][0-9]{0,2}$")
    duration_sec: StrictInt | None = None
    resolution: str | None = Field(default=None, min_length=1, max_length=32)
    optimize_prompt: bool = False
    model_code: str | None = None
    channel_id: Id | None = None
    add_to_library: bool = True
    spec_key: str | None = None
    ref_asset_ids: list[Id] = Field(default_factory=list, max_length=12)
    theme_style: Literal["luxury_gold", "food_red", "fresh_craft", "tech_blue"] = "food_red"
    price_label: str = Field(default="", max_length=100)
    screens: list[Screen] | None = Field(default=None, min_length=1, max_length=6)

    @model_validator(mode="after")
    def check_legacy_options(self):
        if self.channel_id is None:
            if self.resolution not in (None, "480p", "720p", "768p", "960p", "1080p"):
                raise ValueError("请选择支持的分辨率")
            if self.aspect_ratio not in (None, "9:16", "16:9", "1:1"):
                raise ValueError("请选择支持的画面比例")
        return self

    @field_validator("screens")
    @classmethod
    def check_screen_content(cls, screens):
        for screen in screens or ():
            if not (screen.get("heading", "").strip() or screen.get("copy", "").strip()):
                raise ValueError("每屏至少填写标题或文案")
        return screens


def details(db, row, task):
    asset_id = task.outputs[0]["asset_id"] if task.outputs else None
    asset = db.get(assets.Asset, asset_id) if asset_id else None
    return {
        "id": row.id, "task_id": task.task_id, "app_code": task.app_code,
        "product_id": row.request_json.get("product_id"),
        "title": row.request_json["title"], "mode": row.request_json["mode"],
        "status": task.status, "charged_points": money(task.charged_points),
        "outputs": task.outputs or [],
        "result_url": task.outputs[0]["url"] if task.outputs else None, "created_at": row.created_at,
        "asset_id": asset_id, "in_library": bool(asset and asset.in_library),
        "screen_urls": [output["url"] for output in task.outputs[1:]] if task.outputs else [],
        "model_code": row.request_json.get("model_code") or task.model_code,
        "aspect_ratio": row.request_json.get("aspect_ratio"),
    }


@router.get("/{app_code}/creations")
def creations(app_code: CreativeApp, db: DB, user: Principal):
    query = select(Creation, Task).join(Task).where(
        Creation.merchant_id == user.merchant_id, Task.merchant_id == user.merchant_id, Task.app_code == app_code)
    agent_id = history_agent_id(db, user)
    if agent_id is not None:
        query = query.where(Task.agent_id == agent_id)
    return [details(db, row, task) for row, task in db.execute(query.order_by(Creation.id.desc()))]


@router.post("/{app_code}/creations")
def create(app_code: CreativeApp, body: CreateIn, db: DB, user: Principal):
    confirmed = creative_pricing.validate(db, user.merchant, app_code, body.quote_id, body.model_dump()) if body.quote_id else None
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
            # Historical template tariffs remain validated; this never selects the upstream model.
            model = template.model_code if template else DEFAULT_VIDEO_MODEL
        ratio = ratio or (template.aspect_ratio if template else "9:16")
        quantity = body.duration_sec if "duration_sec" in body.model_fields_set else (
            template.duration_sec if template else 15)
        if quantity is None or not 1 <= quantity <= 60:
            fail(40001, "成片时长必须为 1 至 60 秒（最长 1 分钟）")

    # Only the upstream request may include private directions. Local assets use public copy.
    if template and app_code != "ecom_detail":
        prompt, caption = render_prompt(body.variables, template, prompt=body.prompt, title=body.title)
    elif body.prompt or any(s.get("heading") or s.get("copy") for s in screens):
        prompt = caption = body.prompt
    else:
        fail(40001, "请填写创作内容")

    if len(set(body.ref_asset_ids)) != len(body.ref_asset_ids):
        fail(40001, "请勿重复选择参考图")
    image_ids = {v for v in (body.first_frame_asset_id, body.last_frame_asset_id) if v} | set(body.ref_asset_ids) | {s["asset_id"] for s in screens if s.get("asset_id")}
    images = {aid: assets.asset_path(creative_jobs.get_asset(db, user, aid, "image")) for aid in image_ids}
    refs = [images[aid] for aid in body.ref_asset_ids]
    demo = creative_media.demo_environment()
    capability = "video_gen" if is_video else "image_gen"
    # An explicit null channel with a model selects the legacy catalog entry, even
    # when a new channel has since become the default.
    use_channels = body.channel_id is not None or not ("channel_id" in body.model_fields_set and body.model_code)
    config = ai_providers.runtime_config(db, user.merchant, app_code, capability, demo=demo,
                                         channel_id=body.channel_id, use_channels=use_channels)
    # Templates supply creative directions/specs only; historical model_code is never routing input.
    upstream = body.model_code or config["default_model"]
    spec = {}
    if config.get("channel_id"):
        spec = next((m for m in config["models_json"] if m["id"] == upstream and m["enabled"]), None)
        if spec is None:
            fail(40001, "请选择已启用通道的上架模型")
        if spec.get("ratios") and ratio and ratio not in spec["ratios"]:
            fail(40001, "所选模型不支持此画面比例")
        if spec.get("ref_images") is not None and len(refs) > spec["ref_images"]:
            fail(40001, "参考图数量超过所选模型限制")
    elif not is_video:
        allowed = {config["default_model"]}
        if config["provider_type"] == "qlmai":
            allowed.update(("img-2", "img-2-5f", "img-2-5s"))
        if upstream not in allowed:
            fail(40001, "请选择当前供应商支持的图片模型")
    from .creative_capabilities import project_capabilities, validate_generation
    tariff = creative_pricing.spec_for(db, app_code, key, template)
    caps = project_capabilities(config['provider_type'], {**spec, 'id': upstream}, tariff.max_ref_images, capability)
    # Old image requests can use local layout references without an upstream image-to-image mode.
    generation = {}
    if is_video or body.generation_mode or body.first_frame_asset_id or body.last_frame_asset_id or body.generate_audio is not None:
        generation = validate_generation(db, user.merchant, body.model_dump(), {**caps, 'provider_type': config['provider_type']},
                                         duration=quantity, spec_limit=tariff.max_ref_images, video=is_video)
    if body.draft_id:
        from .creative_drafts import owned as owned_draft
        draft = owned_draft(db, user, body.draft_id)
        if draft.app_code != app_code:
            fail(40001, '草稿不属于此应用')
    if body.extra_notes:
        prompt += '\n补充要求：' + body.extra_notes
    if is_video:
        prompt = commercial_video_prompt(prompt)
    if spec.get("prompt_max") and len(prompt) > spec["prompt_max"]:
        fail(40001, "提示词超过所选模型的长度限制")
    config = {**config, "model_spec": spec, "reference_paths": refs, "first_frame_path": images.get(body.first_frame_asset_id), "last_frame_path": images.get(body.last_frame_asset_id)}
    provider = config["provider_type"]
    if ratio not in (None, "9:16", "16:9", "1:1") and not (config.get("channel_id") and ratio in spec.get("ratios", []) and provider in {"joojo", "qlmai"}):
        fail(40001, "请选择此模型支持的画面比例")
    if not config.get("channel_id") and body.resolution not in (None, "480p", "720p", "768p", "960p", "1080p"):
        fail(40001, "请选择支持的分辨率")
    # OEM-owned jobs must never settle as paid upstream work after a local fallback.
    local_fallback = demo and config["fallback_to_local_demo"] and config.get("service_source") != "oem_own"
    if is_video:
        resolution = (body.resolution or (spec.get("resolutions") or ["768p" if provider == "qlmai" else "720p"])[0]).lower()
        if not config.get("channel_id") and provider not in {"qlmai", "joojo"}:
            resolution = "720P"
        if spec.get("resolutions") and resolution not in spec["resolutions"]:
            fail(40001, "所选模型不支持此分辨率")
        durations = spec.get("durations") or []
        if durations and quantity not in durations and not (provider == "joojo" and quantity > max(durations)):
            fail(40001, "请选择模型支持的时长；Joojo 超出单段上限可自动拼接")
        if provider == "qlmai" and quantity > 15 and resolution in ("960p", "1080p"):
            fail(40001, "960p / 1080p 最高支持 15 秒，超过 15 秒请选择 768p、720p 或 480p")
        catalog = ai_providers.video_models(config)
        if not config.get("channel_id") and body.model_code is not None and body.model_code not in {item["model_code"] for item in catalog["models"]}:
            fail(40001, "请选择当前供应商支持的视频模型")
        if app_code == "video_gen" and provider == "bailian" and quantity not in (5, 10, 15):
            fail(40001, "百炼文生视频支持 5、10 或 15 秒")
        # Pricing remains tied to the approved spec, independent of the upstream model alias.
        upstream = body.model_code or config['default_model']
        selected = next((item for item in catalog["models"] if item["model_code"] == upstream), None)
        if not config.get("channel_id") and selected and not selected["min_duration_sec"] <= quantity <= selected["max_duration_sec"]:
            fail(40001, f"所选模型支持 {selected['min_duration_sec']} 至 {selected['max_duration_sec']} 秒，请调整时长")
        video = {**generation, "mode": "video", "model_code": upstream, "duration_sec": quantity, "aspect_ratio": ratio,
                 "resolution": resolution, "prompt": caption if provider == "local_demo" else prompt}
        if provider == "qlmai":
            video["optimize_prompt"] = body.optimize_prompt
    elif app_code == "ecom_detail":
        screen_refs = [images.get(s.get("asset_id")) for s in screens]
    if not confirmed and config.get('channel_id'):
        tariff = creative_pricing.spec_for(db, app_code, key, template)
        if creative_pricing.requires_quote(db, config['channel_id'], upstream, tariff):
            fail(40009, '该模型采用独立定价，请先获取并确认最新报价后再提交')
    matrix.require_space(user.merchant)
    generation_duration_sec = quantity if is_video else None
    if confirmed:
        from .billing_models import Spec
        tariff = db.get(Spec, confirmed.pricing['spec_id'])
        if len(images) > tariff.max_ref_images:
            fail(40001, f'最多选用 {tariff.max_ref_images} 张参考图')
        task = billing.start_task(db, user.merchant, tariff, confirmed.pricing['billable_quantity'], pricing_snapshot=confirmed.pricing)
        task.title = body.title
        confirmed.task_id = task.task_id
    else:
        task = creative_jobs.start(db, user, app_code, key, quantity, body.title, ref_count=len(images), model_code=model)
    if config.get("channel_id"):
        # Channels belong to the platform; an OEM project's own-key setting must
        # not turn a platform-funded Bailian request into a full agent rebate.
        task.service_source = "platform"
        settlement = db.get(Settlement, task.task_id)
        if settlement:
            settlement.commission_points = task.charged_points - task.base_total
    request = {**body.model_dump(), "spec_key": key, "template": fields(template) if template else None,
               "model_code": upstream, "channel_id": config.get("channel_id"),
               "aspect_ratio": ratio,
               "duration_sec": generation_duration_sec, "generation_duration_sec": generation_duration_sec,
               "billable_quantity": task.quantity}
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
                    content = ai_inference.generate_video({**config, "default_model": video["model_code"]}, video)
                    return "探店视频.mp4" if app_code == "shop_review" else "带货短剧.mp4", "video", content
                except ai_inference.UpstreamTaskFailed:
                    raise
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
                options = {**config, "default_model": upstream, "aspect_ratio": ratio or "1:1"}
                visual = ai_inference.generate_image(options, brief)
            except ai_inference.UpstreamTaskFailed:
                raise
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

    def complete(final, current):
        for output in current.outputs or []:
            asset = assets.get_asset(final, current.merchant_id, output["asset_id"])
            asset.in_library = body.add_to_library
        final.flush()
        return details(final, row, current)

    return creative_jobs.deliver(db, user, task, details(db, row, task), produce, complete, provider=provider)
