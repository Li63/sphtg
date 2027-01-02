"""Admin-only inference configuration. Only internal callers receive the credentials."""
import asyncio
import json
import os
import re
import time
from typing import Literal

import httpx
from fastapi import APIRouter
from pydantic import BaseModel, ConfigDict, Field, StrictBool, ValidationInfo, field_validator
from sqlalchemy import JSON, ForeignKey, inspect, select, text
from sqlalchemy.orm import Mapped, mapped_column

from . import ai_http
from .commerce import fields
from .core import Base, BusinessError, Project, Receipt, fail, project_config, stamp
from .identity import DB, Principal
from .matrix_provider import bailian_base_url

PREFIX = "/api/v1/admin/ai-providers"
SENSITIVE_HEADER = re.compile(r"session|cookie|cred|secret|token|key|auth|pass|sign|bearer", re.I)
router = APIRouter(prefix=PREFIX, tags=["AI 模型供应商"])
DEFAULT_URL = "https://dashscope.aliyuncs.com/api/v1"
DEFAULTS = {
    "video_gen": ("视频生成", "wan2.6-t2v"),
    "image_gen": ("图片生成", "wanx2.1-t2i-turbo"),
    "llm_tts": ("大语言模型与语音合成", "qwen3-tts-flash"),
    "asr": ("语音转文字", "qwen3-asr-flash-filetrans"),
}
ProviderType = Literal["bailian", "jimeng", "kling", "qlmai", "joojo", "openai_compat", "local_demo"]
JOOJO_URL = "https://xbf.joojo.cn/v1"
QLMAI_URL = "https://www.qlmai.com/api/open/v1"
VIDEO_MODELS = {
    "qlmai": (
        ("h3-video", "H3 Video · 通用均衡", "4–30秒 / 可拼接至60秒"),
        ("h3-video-prism", "H3 Video Prism · 高画质多参", "4–30秒"),
        ("h3-video-flex", "H3 Video Flex · 灵活创意", "4–30秒"),
        ("h3-video-frames", "H3 Frames · 首尾帧", "4–15秒"),
    ),
    "bailian": (("wan2.6-t2v", "通义万相 2.6", ""), ("wan2.1-t2v-turbo", "通义万相 2.1 Turbo", "")),
    "kling": (("kling-v1", "可灵 V1", ""), ("kling-v1-6", "可灵 V1.6", "")),
    "jimeng": (("doubao-seedance-1-0-pro", "Seedance 1.0 Pro", ""),
               ("doubao-seedance-1-0-lite", "Seedance 1.0 Lite", "")),
    "openai_compat": (("sora-2", "Sora 2", ""), ("sora-2-pro", "Sora 2 Pro", "")),
    "local_demo": (("demo-video", "本地演示视频", ""),),
}
QLMAI_VIDEO_LIMITS = {"h3-video-prism": (4, 30), "h3-video-flex": (4, 30), "h3-video-frames": (4, 15)}


def video_models(config):
    """Explicit public projection shared by the picker and request validation."""
    provider = config["provider_type"]
    options = list(VIDEO_MODELS.get(provider, ((config.get("default_model") or "", config.get("default_model") or "", ""),)))
    default = config.get("default_model") or options[0][0]
    if default not in {code for code, _, _ in options}:
        options.append((default, default, ""))
    limits = QLMAI_VIDEO_LIMITS if provider == "qlmai" else {}
    return {"provider_type": provider, "default_model": default, "models": [
        {"model_code": code, "label": label, "description": description, "is_default": code == default,
         "min_duration_sec": limits.get(code, (1, 60))[0], "max_duration_sec": limits.get(code, (1, 60))[1]}
        for code, label, description in options
    ]}


class AIProviderConfig(Base):
    __tablename__ = "ai_provider_configs"
    capability: Mapped[str] = mapped_column(primary_key=True)
    label: Mapped[str]
    provider_type: Mapped[str] = mapped_column(default="bailian")
    base_url: Mapped[str] = mapped_column(default=DEFAULT_URL)
    default_model: Mapped[str]
    api_key: Mapped[str] = mapped_column(default="")
    extra_headers: Mapped[dict] = mapped_column(JSON, default=dict)
    enabled: Mapped[bool] = mapped_column(default=True)
    fallback_to_local_demo: Mapped[bool] = mapped_column(default=True)
    updated_at: Mapped[str] = mapped_column(default=stamp)


class ProviderChange(Base):
    __tablename__ = "ai_provider_change_logs"
    id: Mapped[int] = mapped_column(primary_key=True)
    operator_id: Mapped[int] = mapped_column(ForeignKey("users.id"))
    capability: Mapped[str]
    provider_type: Mapped[str]
    changed_fields: Mapped[list] = mapped_column(JSON)
    key_origin: Mapped[str | None]
    created_at: Mapped[str] = mapped_column(default=stamp)


def initialize(db):
    AIProviderChannel.__table__.create(db.connection(), checkfirst=True)
    columns = {col["name"] for col in inspect(db.connection()).get_columns("ai_provider_configs")}
    for name, spec in (
        ("label", "VARCHAR NOT NULL DEFAULT ''"), ("provider_type", "VARCHAR NOT NULL DEFAULT 'bailian'"),
        ("base_url", f"VARCHAR NOT NULL DEFAULT '{DEFAULT_URL}'"), ("default_model", "VARCHAR NOT NULL DEFAULT ''"),
        ("api_key", "VARCHAR NOT NULL DEFAULT ''"), ("extra_headers", "JSON NOT NULL DEFAULT '{}'"),
        ("enabled", "BOOLEAN NOT NULL DEFAULT TRUE"), ("fallback_to_local_demo", "BOOLEAN NOT NULL DEFAULT TRUE"),
        ("updated_at", "VARCHAR NOT NULL DEFAULT ''"),
    ):
        if name not in columns:
            db.execute(text(f"ALTER TABLE ai_provider_configs ADD COLUMN {name} {spec}"))
    for capability, (label, model) in DEFAULTS.items():
        row = _row(db, capability)
        row.label = row.label or label
        row.default_model = row.default_model or model
        row.updated_at = row.updated_at or stamp()
    _scrub_provider_receipts(db)


def _masked_headers(headers, key=""):
    return {name: "****" if SENSITIVE_HEADER.search(name) or (key and key in value) else value
            for name, value in headers.items()}


def _scrub_provider_receipts(db):
    # The route is hashed in the fingerprint. Identify legacy PUT responses by their
    # capability and header map, and keep their business data and replay key intact.
    query = select(Receipt).where(Receipt.payload[("data", "capability")].as_string().in_(tuple(DEFAULTS)))
    for receipt in db.scalars(query.execution_options(yield_per=100)):
        data = receipt.payload["data"]
        headers = data.get("extra_headers")
        if isinstance(headers, dict):
            cleaned = _masked_headers(headers)
            if cleaned != headers:
                receipt.payload = {**receipt.payload, "data": {**data, "extra_headers": cleaned}}


def _row(db, capability):
    if capability not in DEFAULTS:
        fail(40001, "不支持的 AI 能力")
    row = db.get(AIProviderConfig, capability)
    if row is None:
        label, model = DEFAULTS[capability]
        row = AIProviderConfig(capability=capability, label=label, default_model=model)
        db.add(row)
        db.flush()
    return row


class ProviderInput(BaseModel):
    model_config = ConfigDict(str_strip_whitespace=True)
    provider_type: ProviderType
    base_url: str = Field(min_length=1, max_length=2048)
    default_model: str = Field(min_length=1, max_length=200)
    api_key: str | None = Field(default=None, max_length=4096)
    extra_headers: dict[str, str] | None = Field(default=None, max_length=32)
    enabled: StrictBool = True
    fallback_to_local_demo: StrictBool = True

    @field_validator("base_url")
    @classmethod
    def validate_url(cls, value, info: ValidationInfo):
        checked = ai_http.check_url(value, local_demo=info.data.get("provider_type") == "local_demo")
        return str(httpx.URL(checked)).rstrip("/")

    @field_validator("api_key")
    @classmethod
    def validate_key(cls, value):
        if value and not re.fullmatch(r"[\x21-\x7e]+", value):
            raise ValueError("密钥格式错误")
        return value

    @field_validator("extra_headers")
    @classmethod
    def validate_headers(cls, values):
        reserved = {"host", "authorization", "content-length", "transfer-encoding", "connection",
                    "proxy-authorization", "cookie", "upgrade", "expect", "te", "trailer"}
        for key, value in (values or {}).items():
            if (not re.fullmatch(r"[a-zA-Z0-9_-]{1,80}", key) or key.lower() in reserved
                    or not re.fullmatch(r"[\x20-\x7e]{0,2048}", value)):
                raise ValueError("自定义请求头无效")
        return values


def _public(row):
    result = fields(row)
    key = result.pop("api_key")
    result["api_key_masked"] = ("****" + (key[-4:] if len(key) > 4 else "")) if key else ""
    result["extra_headers"] = _masked_headers(row.extra_headers, key)
    return result


def _origin(base_url):
    url = httpx.URL(base_url)
    return str(url.copy_with(path="/", query=None, fragment=None))


def _key_origin(db, row):
    return db.scalar(select(ProviderChange.key_origin).where(
        ProviderChange.capability == row.capability, ProviderChange.key_origin.is_not(None)
    ).order_by(ProviderChange.id.desc()).limit(1)) or _origin(row.base_url)


def get_runtime_provider(db, capability, *, channel_id=None, use_channels=True):
    """Take a snapshot for a worker before it releases the request transaction."""
    if use_channels:
        channel = runtime_channel(db, capability, channel_id)
        if channel is not None:
            return channel
    row = _row(db, capability)
    config = fields(row)
    config["extra_headers"] = {k: v for k, v in row.extra_headers.items() if v != "****"}
    # Preserve masked/empty edits, but do not forward a saved credential to a different origin.
    if row.api_key and _key_origin(db, row) != _origin(row.base_url):
        config.update(api_key="", key_requires_update=True)
    return config


def demo_environment():
    return os.getenv("LAIKE_ENV", "dev").strip().lower() in {"dev", "development", "test", "local"}


def runtime_config(db, merchant, app_code, capability, *, demo, channel_id=None, use_channels=True):
    """Keep existing OEM credentials isolated. Never send legacy keys to a new endpoint."""
    legacy = project_config(db, merchant, app_code)
    project = db.get(Project, (merchant.agent_id, app_code)) if merchant.owner_type == "oem_agent" else None
    own = project and project.config.get("service_source") == "oem_own"
    config = get_runtime_provider(db, capability, channel_id=channel_id,
                                  use_channels=use_channels and not (own and channel_id is None))
    if capability == 'asr' and config.get('channel_id') and not any(
            model.get('enabled') and model['id'] == config.get('default_model') for model in config['models_json']):
        fail(40001, '语音识别通道没有已上架的默认模型')
    default = config["provider_type"] == "bailian" and config["base_url"] == DEFAULT_URL
    if not config.get("channel_id") and (own or (default and not config["api_key"] and not config["extra_headers"]
               and not config.get("key_requires_update"))):
        config = {**config, **legacy, "legacy": True, "base_url": DEFAULT_URL,
                  "provider_type": "bailian", "extra_headers": {}}
        if own:
            config["default_model"] = DEFAULTS[capability][1]
    if (capability == 'asr' and not own and config['provider_type'] == 'bailian'
            and config['base_url'].rstrip('/') == DEFAULT_URL and not config.get('key_requires_update')):
        config['api_key'] = config.get('api_key') or os.getenv('DASHSCOPE_API_KEY', '')
    online = (config["enabled"] and config["provider_type"] != "local_demo" and config["api_key"]
              and "*" not in config["api_key"] and os.getenv("LAIKE_OFFLINE") != "1")
    if online:
        if config.get("legacy"):
            config["base_url"] = bailian_base_url(config)
        try:
            ai_http.check_url(config["base_url"])
        except ValueError:
            fail(40001, "请检查 AI 网关地址并使用 HTTPS")
        return config
    if demo and (config["fallback_to_local_demo"] or (config["enabled"] and config["provider_type"] == "local_demo")):
        return {**config, "provider_type": "local_demo", "api_key": "", "extra_headers": {}}
    message = ("请先配置可用的图片生成服务" if capability == "image_gen"
               else "生产环境请先配置真实上游 AI 语音/视频推理服务")
    error = BusinessError(40001, message)
    error.status = 503
    raise error


@router.get("")
def list_providers(db: DB, capability: str | None = None):
    # Keep the legacy three-card response stable. ASR is managed in channels or explicitly queried.
    capabilities = [capability] if capability else ['video_gen', 'image_gen', 'llm_tts']
    return [_public(_row(db, item)) for item in capabilities]


@router.put("/{capability}")
def update_provider(capability: str, body: ProviderInput, db: DB, user: Principal):
    row = _row(db, capability)
    changes = body.model_dump(exclude_none=True, exclude_unset=True)
    if not body.api_key or "****" in body.api_key:
        changes.pop("api_key", None)
    origin = _origin(body.base_url)
    key_origin = origin if "api_key" in changes else (_key_origin(db, row) if row.api_key else None)
    same_origin = _origin(row.base_url) == origin
    if body.extra_headers is not None or not same_origin:
        changes["extra_headers"] = {
            k: row.extra_headers.get(k, "") if v == "****" else v for k, v in (body.extra_headers or {}).items()
            if same_origin or v != "****"
        }
    if row.api_key and "api_key" in changes and changes["api_key"] != row.api_key:
        # Once rotated, the old key is no longer available to mask later reads.
        headers = changes.get("extra_headers", row.extra_headers)
        changes["extra_headers"] = {k: "****" if row.api_key in v else v for k, v in headers.items()}
    changed = [key for key, value in changes.items() if getattr(row, key) != value]
    for key, value in changes.items():
        setattr(row, key, value)
    row.updated_at = stamp()
    db.add(ProviderChange(operator_id=user.id, capability=capability, provider_type=row.provider_type,
                          changed_fields=changed, key_origin=key_origin))
    return _public(row)


def is_probe(path):
    return path.startswith((PREFIX + "/", "/api/v1/admin/ai-channels/")) and path.endswith("/test")


def _probe_request(config):
    base = ai_http.check_url(config["base_url"])
    with ai_http.client(5.0) as client:
        # A read-only request, no generation, redirects or response body.
        with client.stream("GET", base + "/models", headers=ai_http.headers(config)) as response:
            result = {"ok": response.is_success, "status_code": response.status_code,
                      "message": "连接成功" if response.is_success else "服务未通过连通性检测"}
            if config["provider_type"] in {"qlmai", "joojo"} and response.status_code == 200:
                content = bytearray()
                for chunk in response.iter_bytes():
                    content.extend(chunk)
                    if len(content) > 1024 * 1024:
                        raise ValueError("模型列表过大")
                payload = json.loads(content)
                rows = payload.get("data", payload.get("models", [])) if isinstance(payload, dict) else payload
                if isinstance(rows, dict):
                    rows = rows.get("models", [])
                result["models"] = [str(row.get("id") or row.get("model") or row.get("name") or "")[:200]
                                    for row in rows[:100] if isinstance(row, dict)] if isinstance(rows, list) else []
            return result


@router.post("/{capability}/test")
async def probe(capability: str, db: DB):
    config = get_runtime_provider(db, capability, use_channels=False)
    if config["provider_type"] == "local_demo":
        return {"ok": True, "mode": "local_demo", "latency_ms": 0, "message": "本地演示引擎就绪"}
    if not config["api_key"].strip():
        return {"ok": False, "latency_ms": 0, "message": "请先保存 API Key"}
    start = time.monotonic()
    try:
        # Include DNS resolution and connection setup in the overall five-second deadline.
        result = await asyncio.wait_for(asyncio.to_thread(_probe_request, config), timeout=5.0)
    except (httpx.TimeoutException, TimeoutError):
        result = {"ok": False, "message": "连接超时"}
    except (httpx.HTTPError, OSError, ValueError, httpx.InvalidURL):
        result = {"ok": False, "message": "连接失败，请检查服务地址和网络"}
    return {**result, "latency_ms": int((time.monotonic() - start) * 1000)}


# Keep the existing public router so application bootstrap and legacy routes stay stable.
from .ai_channels import AIProviderChannel, router as channels_router, runtime_channel, model_catalog

router = APIRouter(routes=[*router.routes, *channels_router.routes])
