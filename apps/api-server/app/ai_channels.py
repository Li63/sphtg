"""Independent AI channels and the credential-free merchant model catalog."""
import asyncio
import json
import re
import time
from decimal import Decimal
from typing import Literal

import httpx
from fastapi import APIRouter
from pydantic import BaseModel, ConfigDict, Field, StrictBool, ValidationError, field_validator
from sqlalchemy import JSON, select, update
from sqlalchemy.orm import Mapped, mapped_column

from . import ai_http
from .commerce import Id, fields
from .core import Base, BusinessError, fail, stamp
from .identity import DB

router = APIRouter(prefix="/api/v1/admin/ai-channels", tags=["AI 多通道"])
Capability = Literal["video_gen", "image_gen", "llm_tts", "asr"]
PROVIDER_URLS = {"joojo": "https://xbf.joojo.cn/v1", "qlmai": "https://www.qlmai.com/api/open/v1",
                 "bailian": "https://dashscope.aliyuncs.com/api/v1", "kling": "https://api.klingai.com/v1",
                 "jimeng": "https://ark.cn-beijing.volces.com/api/v3", "openai_compat": "https://api.openai.com/v1",
                 "local_demo": "https://demo.example.com"}
PROVIDER_LABELS = {"joojo": "Joojo", "qlmai": "千里马", "bailian": "百炼", "kling": "可灵",
                   "jimeng": "即梦", "openai_compat": "OpenAI 兼容", "local_demo": "本地演示"}


def is_generation_model(code):
    return not re.search(r'(?:^|[-_/])(cleanup|upscale|upscaler|remove-watermark|watermark-removal)(?:$|[-_/])', code.lower())


def model_display(model):
    code = model['model_code']
    value = (code + ' ' + model.get('label', '')).lower()
    family = next((label for keys, label in [
        (('seedance',), 'Seedance'), (('kling', '可灵'), '可灵 Kling'),
        (('happywan', 'wan2', 'wan-', '万相'), '万相 HappyWan'),
        (('h3',), '千里马 H3'), (('jimeng', '即梦', 'seedream'), '即梦'),
    ] if any(key in value for key in keys)), '其他')
    # The stable model code retains version / speed variants without verbose sales copy.
    short = re.sub(r'^(?:qlmai|joojo)[-_/]', '', code, flags=re.I)
    if code.lower() in ('h3', 'h3-pro', 'h3-fast'):
        short = '千里马 ' + code.upper()
    durations = sorted(set(model.get('durations') or []))
    lo = durations[0] if durations else model.get('min_duration_sec')
    hi = durations[-1] if durations else model.get('max_duration_sec')
    duration = (f'{lo} 秒' if lo == hi else f'{lo}–{hi} 秒') if lo and hi else ''
    return {'short_label': short if len(short) <= 24 else short[:23] + '…', 'family': family, 'duration_range': duration}


class AIProviderChannel(Base):
    __tablename__ = "ai_provider_channels"
    __table_args__ = {"sqlite_autoincrement": True}
    id: Mapped[int] = mapped_column(primary_key=True)
    capability: Mapped[str] = mapped_column(index=True)
    name: Mapped[str]
    provider_type: Mapped[str]
    base_url: Mapped[str]
    api_key: Mapped[str] = mapped_column(default="")
    extra_headers: Mapped[dict] = mapped_column(JSON, default=dict)
    default_model: Mapped[str] = mapped_column(default="")
    models_json: Mapped[list] = mapped_column(JSON, default=list)
    enabled: Mapped[bool] = mapped_column(default=True)
    is_default: Mapped[bool] = mapped_column(default=False)
    fallback_to_local_demo: Mapped[bool] = mapped_column(default=False)
    updated_at: Mapped[str] = mapped_column(default=stamp)


class ModelInput(BaseModel):
    model_config = ConfigDict(str_strip_whitespace=True, extra="forbid")
    id: str = Field(min_length=1, max_length=200)
    label: str = Field(default="", max_length=200)
    enabled: StrictBool = True
    ratios: list[str] = Field(default_factory=list, max_length=30)
    resolutions: list[str] = Field(default_factory=list, max_length=30)
    durations: list[int] = Field(default_factory=list, max_length=100)
    prompt_max: int | None = Field(default=None, gt=0, le=1_000_000)
    ref_images: int | None = Field(default=None, ge=0, le=100)
    supported_modes: list[Literal["text", "first_last_frame", "reference_images"]] | None = None
    supports_audio: StrictBool | None = None
    base_price_points: Decimal | None = Field(default=None, gt=0, max_digits=18, decimal_places=2)
    billing_unit: Literal['second', 'image', 'call'] | None = None

    @field_validator('base_price_points', mode='before')
    @classmethod
    def blank_price(cls, value):
        return None if value == '' else value

    @field_validator("durations")
    @classmethod
    def check_durations(cls, values):
        if any(isinstance(v, bool) or v <= 0 or v > 600 for v in values):
            raise ValueError("无效模型时长")
        return sorted(set(values))

    @field_validator("ratios", "resolutions")
    @classmethod
    def check_options(cls, values):
        if any(not v or len(v) > 32 for v in values):
            raise ValueError("无效模型规格")
        return list(dict.fromkeys(v.lower() for v in values))


class ChannelInput(BaseModel):
    model_config = ConfigDict(str_strip_whitespace=True, extra="forbid")
    capability: Capability
    name: str = Field(min_length=1, max_length=100)
    provider_type: Literal["qlmai", "joojo", "bailian", "kling", "jimeng", "openai_compat", "local_demo"] = 'bailian'
    base_url: str = Field(default="", max_length=2048)
    api_key: str | None = Field(default=None, max_length=4096)
    extra_headers: dict[str, str] | None = None
    default_model: str = Field(default="", max_length=200)
    models_json: list[ModelInput] = Field(default_factory=list, max_length=500)
    enabled: StrictBool = True
    is_default: StrictBool = False
    fallback_to_local_demo: StrictBool = False

    @field_validator("models_json")
    @classmethod
    def unique_models(cls, models):
        if len({m.id for m in models}) != len(models):
            raise ValueError("模型代码不能重复")
        return models


def _get(db, channel_id):
    row = db.get(AIProviderChannel, channel_id)
    if row is None:
        fail(40004, "AI 通道不存在")
    return row


def _public(row, db=None):
    from .ai_providers import _public as public_provider
    result = {**public_provider(row), "has_api_key": bool(row.api_key)}
    if db is not None:
        from .creative_pricing import admin_models
        result['models_json'] = admin_models(db, row)
    # A pasted secret must not leak through an ancillary field either.
    if row.api_key:
        result = json.loads(json.dumps(result, ensure_ascii=False).replace(row.api_key, "****"))
    return result


def _save(db, body, row=None):
    from .ai_providers import ProviderInput, _origin
    values = body.model_dump()
    values['models_json'] = [m.model_dump(exclude={'base_price_points', 'billing_unit'}) for m in body.models_json]
    if body.capability == 'asr' and row is None and not body.models_json:
        model = body.default_model or 'qwen3-asr-flash-filetrans'
        body = body.model_copy(update={'default_model': model, 'models_json': [ModelInput(id=model)]})
        values = body.model_dump()
    base = body.base_url or PROVIDER_URLS[body.provider_type]
    try:
        checked = ProviderInput(provider_type=body.provider_type, base_url=base,
                                default_model=body.default_model or "unconfigured", api_key=body.api_key,
                                extra_headers=body.extra_headers)
    except ValueError:
        fail(40001, "请检查通道地址、密钥及请求头格式")
    values["base_url"] = checked.base_url
    same_origin = row is None or _origin(row.base_url) == _origin(checked.base_url)
    supplied_key = body.api_key and "****" not in body.api_key
    values["api_key"] = body.api_key if supplied_key else (row.api_key if row and same_origin else "")
    old_headers = row.extra_headers if row and same_origin else {}
    values["extra_headers"] = {k: old_headers.get(k, "") if v == "****" else v
                               for k, v in (body.extra_headers or {}).items() if v != "****" or k in old_headers}
    if row and row.api_key and supplied_key and body.api_key != row.api_key:
        values["extra_headers"] = {k: "****" if row.api_key in v else v for k, v in values["extra_headers"].items()}
    active = [m.id for m in body.models_json if m.enabled]
    if values["default_model"] not in active:
        values["default_model"] = active[0] if active else ""
    if not body.enabled:
        values["is_default"] = False
    if values["is_default"]:
        db.execute(update(AIProviderChannel).where(AIProviderChannel.capability == body.capability).values(is_default=False))
    if row is None:
        row = AIProviderChannel(**values)
        db.add(row)
    else:
        for key, value in values.items():
            setattr(row, key, value)
    row.updated_at = stamp()
    db.flush()
    from .creative_pricing import save_model_prices
    save_model_prices(db, row, body.models_json)
    return _public(row, db)


@router.get("")
def list_channels(db: DB, capability: Capability | None = None):
    query = select(AIProviderChannel).order_by(AIProviderChannel.id)
    if capability:
        query = query.where(AIProviderChannel.capability == capability)
    return [_public(row, db) for row in db.scalars(query)]


@router.post("")
def create_channel(body: ChannelInput, db: DB):
    return _save(db, body)


@router.put("/{channel_id}")
def update_channel(channel_id: Id, body: dict, db: DB):
    from .ai_providers import _origin
    row = _get(db, channel_id)
    current = {key: value for key, value in fields(row).items() if key not in {"id", "updated_at"}}
    try:
        validated = ChannelInput(**{**current, **body})
    except ValidationError:
        fail(40001, "请检查通道配置及模型规格")
    # Treat an omitted key as preserved, never as newly supplied to a changed host.
    if "api_key" not in body:
        validated.api_key = None
    if "extra_headers" not in body and _origin(row.base_url) != _origin(validated.base_url or PROVIDER_URLS[validated.provider_type]):
        validated.extra_headers = {}
    return _save(db, validated, row)


@router.delete("/{channel_id}")
def delete_channel(channel_id: Id, db: DB):
    db.delete(_get(db, channel_id))
    db.flush()
    return {"deleted": True}


def runtime_channel(db, capability, channel_id=None):
    if channel_id is not None:
        row = _get(db, channel_id)
        if not row.enabled or row.capability != capability:
            fail(40001, "请选择已启用的对应能力通道")
    else:
        row = db.scalar(select(AIProviderChannel).filter_by(capability=capability, enabled=True, is_default=True))
    if row is None:
        return None
    result = fields(row)
    result.update(channel_id=row.id, label=row.name)
    result["extra_headers"] = {k: v for k, v in row.extra_headers.items() if v != "****"}
    return result


def remote_models(config):
    from .ai_inference import _request
    with ai_http.client(10) as client:
        payload = _request(client, config, "/models")
    rows = payload.get("data", payload.get("models", [])) if isinstance(payload, dict) else payload
    if isinstance(rows, dict):
        rows = rows.get("models", [])
    if not isinstance(rows, list) or len(rows) > 5000:
        raise ValueError("模型目录格式错误")
    models = []
    for item in rows:
        if not isinstance(item, dict) or item.get("available") is False:
            continue
        code = item.get("id") or item.get("model")
        if not isinstance(code, str) or not code:
            continue
        if config['capability'] == 'video_gen' and not is_generation_model(code):
            continue
        caps = item.get("capabilities") or {}
        if not isinstance(caps, dict):
            caps = {}
        durations = caps.get("durations") or []
        if config["provider_type"] == "joojo":
            capability = "video_gen" if durations else "image_gen"
        else:
            capability = item.get("capability") or ('asr' if 'asr' in code.lower() or 'filetrans' in code.lower() else "video_gen" if durations or any(s in code.lower() for s in ("video", "sora", "t2v", "seedance", "kling")) else
                         "llm_tts" if any(s in code.lower() for s in ("tts", "gpt", "qwen", "llama")) and "image" not in code.lower() else "image_gen")
        if capability != config["capability"]:
            continue
        model = ModelInput(id=code, label=item.get("label") or code, ratios=caps.get("ratios") or [],
                           resolutions=caps.get("resolutions") or [], durations=durations,
                           prompt_max=caps.get("promptMax"), ref_images=caps.get("refImages"),
                           supported_modes=caps.get("supported_modes"), supports_audio=caps.get("supports_audio"))
        models.append(model.model_dump())
    return list({m["id"]: m for m in models}.values())[:500]


@router.post("/{channel_id}/test")
async def test_channel(channel_id: Id, db: DB):
    row = _get(db, channel_id)
    if row.provider_type == "local_demo":
        return {"ok": True, "latency_ms": 0, "message": "本地演示引擎就绪"}
    if not row.api_key:
        return {"ok": False, "latency_ms": 0, "message": "请先保存 API Key"}
    started = time.monotonic()
    try:
        models = await asyncio.wait_for(asyncio.to_thread(remote_models, fields(row)), timeout=10)
        result = {"ok": True, "message": "连接成功", "models": models}
    except (ValueError, OSError, httpx.HTTPError, TimeoutError):
        result = {"ok": False, "message": "连接失败，请检查服务地址和网络"}
    return {**result, "latency_ms": int((time.monotonic() - started) * 1000)}


@router.post("/{channel_id}/sync-models")
def sync_models(channel_id: Id, db: DB):
    row = _get(db, channel_id)
    try:
        models = remote_models(fields(row))
    except (ValueError, OSError, httpx.HTTPError):
        fail(40001, "同步失败，请检查通道配置和模型目录")
    existing = {item["id"]: item for item in row.models_json}
    for model in models:
        model.pop('base_price_points', None)
        model.pop('billing_unit', None)
        if model["id"] in existing:
            model.update(enabled=existing[model["id"]]["enabled"], label=existing[model["id"]].get("label") or model["label"])
    # Models absent from the current remote catalog are no longer advertised.
    return update_channel(channel_id, {"models_json": models}, db)


def _projection(config, models):
    from .creative_capabilities import project_capabilities
    provider = config["provider_type"]
    result = []
    for model in models:
        if not model.get("enabled", True) or (config.get('capability') == 'video_gen' and not is_generation_model(model['id'])):
            continue
        ratios = model.get("ratios") or ["9:16", "16:9", "1:1"]
        if provider not in {"joojo", "qlmai"}:
            ratios = [ratio for ratio in ratios if ratio in {"9:16", "16:9", "1:1"}]
            if not ratios:
                continue
        result.append({"model_code": model["id"], "channel_id": config.get("channel_id"),
                       "provider_type": provider, "provider_label": PROVIDER_LABELS.get(provider, provider),
                       "channel_name": config.get("name", "默认通道"), "label": model.get("label") or model["id"],
                       "ratios": ratios,
                       "resolutions": model.get("resolutions") or [], "durations": model.get("durations") or [],
                       "default": False, "is_default": False, "description": model.get("description", ""),
                       "min_duration_sec": model.get("min_duration_sec", 1),
                       "max_duration_sec": model.get("max_duration_sec", 60),
                       **project_capabilities(provider, model, capability=config.get("capability", "video_gen"))})
    for item in result:
        item.update(model_display(item))
        if config.get('capability') == 'image_gen':
            item['duration_range'] = ''
    return result


def model_catalog(db, merchant, app_code, capability, *, demo):
    from . import ai_providers
    channels = list(db.scalars(select(AIProviderChannel).filter_by(capability=capability, enabled=True).order_by(AIProviderChannel.id)))
    items, default_pair = [], None
    for row in channels:
        public = _projection({**fields(row), "channel_id": row.id}, row.models_json)
        items.extend(public)
        if row.is_default and public:
            default_pair = (row.id, row.default_model)
    legacy = None
    try:
        legacy = ai_providers.runtime_config(db, merchant, app_code, capability, demo=demo, use_channels=False)
    except BusinessError:
        if not items:
            raise
    if legacy and legacy["enabled"] and legacy['provider_type'] not in {row.provider_type for row in channels}:
        if capability == "video_gen":
            models = [{**m, "id": m["model_code"]} for m in ai_providers.video_models(legacy)["models"]]
        else:
            codes = ["img-2", "img-2-5f", "img-2-5s"] if legacy["provider_type"] == "qlmai" else []
            codes = list(dict.fromkeys([legacy["default_model"], *codes]))
            models = [{"id": code, "label": code} for code in codes]
        items.extend(_projection({**legacy, 'capability': capability}, models))
        if default_pair is None:
            default_pair = (None, legacy["default_model"])
    default = next((item for item in items if (item["channel_id"], item["model_code"]) == default_pair), items[0] if items else None)
    if default:
        default.update(default=True, is_default=True)
    result = {"models": items, "default_model": default["model_code"] if default else "",
              "provider_type": default["provider_type"] if default else "local_demo"}
    if channels:
        result["default_channel_id"] = default["channel_id"] if default else None
    return result
