from __future__ import annotations

import asyncio
import hmac
import json
import logging
import os
import platform
import secrets
import shutil
import sys
import uuid
from contextlib import asynccontextmanager
from pathlib import Path
from typing import Any

from fastapi import FastAPI, File, Form, Header, HTTPException, Query, Response, UploadFile, WebSocket, WebSocketDisconnect
from fastapi.middleware.cors import CORSMiddleware
from fastapi.responses import FileResponse
from fastapi.staticfiles import StaticFiles
from pydantic import BaseModel, Field

from . import oss_storage
from .audio_utils import async_convert_to_standard_wav, detect_audio_tools, validate_clone_sample
from .bailian import BailianClient
from .config import (
    ALLOWED_ORIGINS,
    APP_HOST,
    APP_PORT,
    AUDIO_DIR,
    BAILIAN_MODELS,
    BAILIAN_REGIONS,
    BAILIAN_VC_MODELS,
    BAILIAN_VOICES,
    CACHE_DIR,
    VOICE_SAMPLES_DIR,
    WEB_DIR,
)
from .danmaku_ocr import DanmakuOcrCollector, check_ocr_environment
from .db import Database
from .engine import BroadcastEngine
from .livekit_bridge import LiveKitBridge
from .process_manager import LiveKitProcessManager

logging.basicConfig(level=logging.INFO, format="%(asctime)s [%(levelname)s] %(name)s: %(message)s")
logger = logging.getLogger("studio_api")

_SECRET_SETTINGS_FIELDS = (
    ("bailian_api_key", "has_api_key", "bailian_api_key_mask", "clear_bailian_api_key"),
    ("oss_access_key_secret", "has_oss_secret", "oss_access_key_secret_mask", "clear_oss_access_key_secret"),
    ("webhook_token", "has_webhook_token", "webhook_token_mask", "clear_webhook_token"),
)


def mask_secret(value: str) -> str:
    raw = (value or "").strip()
    if not raw:
        return ""
    if len(raw) <= 4:
        return "****"
    return f"****{raw[-4:]}"


def sanitize_settings_for_client(cfg: dict[str, Any]) -> dict[str, Any]:
    """Never expose raw API keys, OSS secrets, or webhook tokens over HTTP."""
    out = dict(cfg)
    for field_name, has_key, mask_key, _clear_key in _SECRET_SETTINGS_FIELDS:
        raw_val = str(cfg.get(field_name) or "").strip()
        out[field_name] = ""
        out[has_key] = bool(raw_val)
        out[mask_key] = mask_secret(raw_val)
    return out


def _safe_unlink(path: Path) -> bool:
    """Safely delete a file, tolerating Windows PermissionError (WinError 32)."""
    try:
        path.unlink(missing_ok=True)
        return True
    except PermissionError as exc:
        logger.warning("File locked during delete (Windows lock): %s (%s)", path, exc)
        return False
    except OSError as exc:
        logger.warning("Failed to delete file %s: %s", path, exc)
        return False


def _detect_platform_info() -> dict[str, Any]:
    sys_name = platform.system().lower()
    if sys_name.startswith("win"):
        os_key = "windows"
        os_label = f"Windows {platform.release()}"
        virtual_audio = {
            "recommended_device": "CABLE Input (VB-Audio Virtual Cable)",
            "capture_source": "CABLE Output (VB-Audio Virtual Cable)",
            "driver_name": "VB-Audio Virtual Cable（免费）",
            "download_url": "https://vb-audio.com/Cable/",
            "steps": [
                "下载并解压 VB-Cable，以管理员身份运行 VBCABLE_Setup_x64.exe 安装后重启电脑",
                "在控制台「输出设备」下拉框中选择 CABLE Input (VB-Audio Virtual Cable)",
                "在抖音直播伴侣 / OBS 中新增音频输入源，选择 CABLE Output (VB-Audio Virtual Cable)",
            ],
        }
    elif sys_name == "darwin":
        os_key = "macos"
        os_label = f"macOS {platform.mac_ver()[0] or platform.release()}"
        virtual_audio = {
            "recommended_device": "BlackHole 2ch",
            "capture_source": "BlackHole 2ch",
            "driver_name": "BlackHole 2ch（开源免费）",
            "download_url": "https://existential.audio/blackhole/",
            "steps": [
                "在终端执行 brew install blackhole-2ch（或从官网下载安装包）",
                "在控制台「输出设备」下拉框中选择 BlackHole 2ch",
                "在抖音直播伴侣 / OBS 中添加音频输入源并选择 BlackHole 2ch",
            ],
        }
    else:
        os_key = "linux"
        os_label = f"Linux {platform.release()}"
        virtual_audio = {
            "recommended_device": "PulseAudio / PipeWire Virtual Sink",
            "capture_source": "Virtual Sink Monitor",
            "driver_name": "PipeWire / PulseAudio Null Sink",
            "download_url": "",
            "steps": [
                "使用 pactl load-module module-null-sink sink_name=LiveVirtual 创建虚拟声卡",
                "在浏览器输出设备中选择 LiveVirtual，在 OBS 中采集其 Monitor 音源",
            ],
        }
    return {
        "os": os_key,
        "os_label": os_label,
        "arch": platform.machine(),
        "python_version": f"{sys.version_info.major}.{sys.version_info.minor}.{sys.version_info.micro}",
        "virtual_audio": virtual_audio,
    }


class AppState:
    def __init__(self, db_path: Path | None = None, auto_start_livekit: bool | None = None) -> None:
        self.db = Database(db_path=db_path)
        self.bailian = BailianClient(self.db)
        self.livekit = LiveKitBridge()
        self.engine = BroadcastEngine(self.db, self.bailian, self.livekit)
        self.ocr = DanmakuOcrCollector(self.db, self.engine)
        self.lk_manager = LiveKitProcessManager(self.livekit.url)
        if auto_start_livekit is None:
            in_pytest = "PYTEST_CURRENT_TEST" in os.environ
            self.auto_start_livekit = (os.getenv("AUTO_START_LIVEKIT", "1") != "0") and not in_pytest
        else:
            self.auto_start_livekit = auto_start_livekit

        self.ws_clients: set[WebSocket] = set()
        self.engine.subscribe(self.broadcast_ws)

    async def broadcast_ws(self, message: dict[str, Any]) -> None:
        if not self.ws_clients:
            return
        text = json.dumps(message, ensure_ascii=False)
        dead: list[WebSocket] = []
        for ws in list(self.ws_clients):
            try:
                await ws.send_text(text)
            except Exception:
                dead.append(ws)
        for ws in dead:
            self.ws_clients.discard(ws)


# ---------- Request Schemas ----------
class SettingsPatch(BaseModel):
    bailian_api_key: str | None = None
    clear_bailian_api_key: bool | None = None
    bailian_region: str | None = None
    bailian_workspace_id: str | None = None
    bailian_model: str | None = None
    tts_model: str | None = None
    tts_voice: str | None = None
    tts_voice_type: str | None = None
    tts_cloned_voice_id: int | None = None
    vc_target_model: str | None = None
    oss_enabled: bool | None = None
    oss_endpoint: str | None = None
    oss_bucket: str | None = None
    oss_access_key_id: str | None = None
    oss_access_key_secret: str | None = None
    clear_oss_access_key_secret: bool | None = None
    oss_domain: str | None = None
    oss_prefix: str | None = None
    ai_reply_enabled: bool | None = None
    welcome_enabled: bool | None = None
    welcome_window_seconds: int | None = None
    welcome_cooldown_seconds: int | None = None
    welcome_template: str | None = None
    speech_interval_seconds: int | None = None
    reply_interval_seconds: int | None = None
    product_interval_seconds: int | None = None
    preload_next_reply: bool | None = None
    reply_interrupt_mode: str | None = None
    reply_pause_ms_min: int | None = None
    reply_pause_ms_max: int | None = None
    natural_rhythm_enabled: bool | None = None
    rhythm_pause_chance: float | None = None
    max_reply_chars: int | None = None
    fallback_reply: str | None = None
    avoid_keywords: list[str] | None = None
    avoid_match_type: str | None = None
    store_knowledge: str | None = None
    style_prompt: str | None = None
    play_mode: str | None = None
    active_group_id: int | None = None
    reply_cache_enabled: bool | None = None
    reply_with_nickname: bool | None = None
    room_title: str | None = None
    webhook_token: str | None = None
    clear_webhook_token: bool | None = None
    ocr_region: dict[str, Any] | None = None


class OssTestReq(BaseModel):
    oss_endpoint: str | None = None
    oss_bucket: str | None = None
    oss_access_key_id: str | None = None
    oss_access_key_secret: str | None = None
    oss_domain: str | None = None
    oss_prefix: str | None = None


class BailianTestReq(BaseModel):
    bailian_api_key: str | None = None
    bailian_region: str | None = None
    bailian_workspace_id: str | None = None
    bailian_model: str | None = None


class SynthesizeAudioReq(BaseModel):
    name: str = Field(..., min_length=1, max_length=80)
    text: str = Field(..., min_length=1, max_length=800)
    voice: str | None = None  # supports "builtin:Cherry", "cloned:<id>", or "Cherry"
    category: str = "speech"
    add_to_active_group: bool = True


class ResynthesizeReq(BaseModel):
    voice: str | None = None  # optional override; defaults to current active global voice
    force: bool = False


class PolishReq(BaseModel):
    raw_text: str = Field(..., min_length=2, max_length=2000)
    mode: str = Field(default="script")  # script | knowledge


class AudioGroupReq(BaseModel):
    name: str = Field(..., min_length=1, max_length=80)
    play_mode: str = "sequential"
    enabled: bool = True
    remark: str = ""
    audio_ids: list[int] = Field(default_factory=list)


class KeywordGroupReq(BaseModel):
    name: str = Field(..., min_length=1, max_length=60)
    priority: int = 5
    match_type: str = "contains"  # contains | exact
    keywords: list[str] = Field(default_factory=list)
    replies: list[str] = Field(default_factory=list)
    enabled: bool = True


class ClonedVoicePreviewReq(BaseModel):
    text: str = Field(
        default="欢迎来到直播间，这是您的专属声音克隆试听效果，自然清晰，适合全天候语音播报！",
        min_length=1,
        max_length=240,
    )


class ProductReq(BaseModel):
    position: int = Field(default=1, ge=1, le=999)
    title: str = Field(..., min_length=1, max_length=120)
    price_text: str = Field(default="", max_length=40)
    audio_group_id: int = 0
    enabled: bool = True


class OcrConfigReq(BaseModel):
    monitor: int | None = None
    left: int | None = None
    top: int | None = None
    width: int | None = None
    height: int | None = None
    interval_ms: int | None = None


class CommentEventReq(BaseModel):
    nickname: str = Field(default="热心观众", max_length=40)
    comment: str = Field(..., min_length=1, max_length=300)
    enqueue: bool = True


class JoinEventReq(BaseModel):
    nickname: str = Field(..., min_length=1, max_length=40)


class WebhookEventReq(BaseModel):
    type: str = Field(..., pattern="^(comment|join)$")
    nickname: str = Field(default="观众", max_length=40)
    content: str = Field(default="", max_length=300)


class TakeoverReq(BaseModel):
    active: bool


class LiveKitTokenReq(BaseModel):
    role: str = "operator"  # operator | overlay


class ReplyToggleReq(BaseModel):
    enabled: bool


def create_app(db_path: Path | None = None, auto_start_livekit: bool | None = None) -> FastAPI:
    state = AppState(db_path=db_path, auto_start_livekit=auto_start_livekit)

    @asynccontextmanager
    async def lifespan(_app: FastAPI):
        if state.auto_start_livekit and state.livekit.sdk_available:
            await asyncio.to_thread(state.lk_manager.start)
        await state.livekit.connect()
        try:
            yield
        finally:
            await state.ocr.stop()
            await state.engine.stop()
            await state.livekit.disconnect()
            await asyncio.to_thread(state.lk_manager.stop)

    app = FastAPI(title="LiveKit 阿里云百炼语音直播控制台", lifespan=lifespan)
    app.state.studio = state

    app.add_middleware(
        CORSMiddleware,
        allow_origins=ALLOWED_ORIGINS,
        allow_credentials=False,
        allow_methods=["GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"],
        allow_headers=["Content-Type", "X-Webhook-Token", "Authorization"],
        expose_headers=[
            "X-Monitor-Index",
            "X-Monitor-Left",
            "X-Monitor-Top",
            "X-Monitor-Width",
            "X-Monitor-Height",
            "X-Image-Width",
            "X-Image-Height",
        ],
    )

    # ---------- Decorators / Helpers ----------
    def _audio_matches_active_voice(a: dict[str, Any], active_target: dict[str, Any]) -> bool:
        if a.get("source_type") != "tts":
            return True
        vn = str(a.get("voice_name") or "").strip()
        if not vn:
            return False
        accepted = {
            str(active_target.get("display_name") or "").strip(),
            str(active_target.get("voice") or "").strip(),
            str(active_target.get("cache_voice_key") or "").strip(),
        }
        return vn in accepted

    def _decorate_audio(a: dict[str, Any], active_target: dict[str, Any] | None = None) -> dict[str, Any]:
        out = dict(a)
        p = Path(out["file_path"])
        out["audio_url"] = f"/media/audios/{p.name}"
        if active_target is None:
            active_target = state.bailian.resolve_voice_target(state.db.get_settings())
        out["matches_active_voice"] = _audio_matches_active_voice(out, active_target)
        out["active_voice_name"] = active_target.get("display_name") or ""
        return out

    def _decorate_cloned_voice(v: dict[str, Any]) -> dict[str, Any]:
        out = dict(v)
        sp = str(out.get("sample_path") or "")
        out["sample_audio_url"] = f"/media/voice-samples/{Path(sp).name}" if sp else ""
        out["voice_spec"] = f"cloned:{out['id']}"
        return out

    async def _maybe_sync_audio_to_oss(wav_path: Path, settings: dict[str, Any]) -> str:
        if not oss_storage.is_configured(settings):
            return ""
        try:
            key = oss_storage.build_ascii_object_key(
                str(settings.get("oss_prefix") or "live-studio"),
                "audios",
                ".wav",
            )
            return await oss_storage.upload_bytes(key, wav_path.read_bytes(), "audio/wav", settings)
        except Exception as exc:
            logger.warning("OSS sync failed for %s (kept local copy): %s", wav_path.name, exc)
            await state.engine._log("warn", "oss", f"本地音频已保存，但同步 OSS 失败：{exc}")
            return ""

    # ---------- Meta, Health & Cross-Platform Self-Check ----------
    @app.get("/api/health")
    async def health() -> dict[str, Any]:
        return {
            "ok": True,
            "livekit": state.livekit.status(),
            "running": state.engine.running,
            "ocr_running": state.ocr.running,
        }

    @app.get("/api/meta")
    async def get_meta() -> dict[str, Any]:
        return {
            "regions": [{"id": k, "label": v["label"]} for k, v in BAILIAN_REGIONS.items()],
            "models": BAILIAN_MODELS,
            "vc_models": BAILIAN_VC_MODELS,
            "voices": BAILIAN_VOICES,
            "cloned_voices": [_decorate_cloned_voice(v) for v in state.db.list_cloned_voices()],
            "livekit": state.livekit.status(),
            "webhook_url": f"http://{APP_HOST}:{APP_PORT}/api/webhook/event",
            "platform": _detect_platform_info(),
        }

    @app.get("/api/system/check")
    async def system_check() -> dict[str, Any]:
        plat = _detect_platform_info()
        settings = state.db.get_settings()
        lk_proc = await asyncio.to_thread(state.lk_manager.status)
        audio_tools = await asyncio.to_thread(detect_audio_tools)
        ocr_env = check_ocr_environment()
        has_api_key = bool(str(settings.get("bailian_api_key") or "").strip())
        oss_ready = oss_storage.is_configured(settings)

        return {
            "ok": True,
            "platform": plat,
            "livekit": {
                **state.livekit.status(),
                **lk_proc,
                "mode": "webrtc" if state.livekit.connected else "web_audio_fallback",
                "hint": state.livekit.sdk_hint if not state.livekit.sdk_available else (
                    "已连接本地 LiveKit Server，支持完整 WebRTC 与真人开麦接管"
                    if state.livekit.connected
                    else (
                        "请将官方 livekit-server.exe 放到 bin/ 目录后重启"
                        if plat["os"] == "windows"
                        else "可执行 brew install livekit 开启完整 WebRTC 模式（当前网页直出模式仍可正常播报）"
                    )
                ),
            },
            "audio_tools": audio_tools,
            "ocr": {
                **ocr_env,
                "running": state.ocr.running,
                "hint": (
                    "跨平台屏幕区域 OCR 已就绪"
                    if ocr_env["ready"]
                    else f"OCR 可选依赖未完全就绪：{ocr_env['error']}（可执行 uv sync 安装，或改用 Chrome 扩展采集）"
                ),
            },
            "bailian": {
                "configured": has_api_key,
                "region": settings.get("bailian_region"),
                "model": settings.get("bailian_model"),
                "voice_type": settings.get("tts_voice_type"),
            },
            "oss": {
                "enabled": bool(settings.get("oss_enabled", False)),
                "configured": oss_ready,
                "bucket": settings.get("oss_bucket") or "",
                "endpoint": settings.get("oss_endpoint") or "",
            },
            "readiness": {
                "bailian_ready": has_api_key,
                "audio_ready": len(state.db.list_audios()) > 0,
                "ocr_ready": ocr_env["ready"],
                "livekit_ready": state.livekit.connected,
                "oss_ready": oss_ready,
            },
        }

    # ---------- Settings, Security & AI ----------
    @app.get("/api/settings")
    async def get_settings() -> dict[str, Any]:
        return sanitize_settings_for_client(state.db.get_settings())

    @app.put("/api/settings")
    async def update_settings(body: SettingsPatch) -> dict[str, Any]:
        raw_patch = body.model_dump(exclude_none=True)
        patch: dict[str, Any] = {}

        # Handle protected secret fields safely
        secret_clear_flags: dict[str, bool] = {}
        for field_name, _has_key, _mask_key, clear_key in _SECRET_SETTINGS_FIELDS:
            secret_clear_flags[field_name] = bool(raw_patch.pop(clear_key, False))

        for k, v in raw_patch.items():
            if k in secret_clear_flags:
                sval = str(v).strip()
                # Blank string or masked placeholder must never overwrite existing stored secret
                if not sval or "****" in sval:
                    continue
                patch[k] = sval
            else:
                patch[k] = v

        for field_name, should_clear in secret_clear_flags.items():
            if should_clear:
                patch[field_name] = ""

        if "ocr_region" in patch:
            try:
                patch["ocr_region"] = state.ocr.update_config(patch["ocr_region"])
            except ValueError as exc:
                raise HTTPException(status_code=400, detail=str(exc))

        cfg = state.db.update_settings(patch)
        await state.engine._log("info", "config", "系统配置已热更新，无需停播立即生效")
        await state.engine._emit("state", state.engine.get_state())
        return sanitize_settings_for_client(cfg)

    @app.post("/api/settings/generate-webhook-token")
    async def generate_webhook_token() -> dict[str, Any]:
        new_token = f"lk_{secrets.token_urlsafe(24)}"
        state.db.update_settings({"webhook_token": new_token})
        await state.engine._log("info", "security", "已重新生成 Webhook 访问密钥（旧密钥立即失效）")
        return {
            "ok": True,
            "webhook_token": new_token,
            "webhook_token_mask": mask_secret(new_token),
            "has_webhook_token": True,
        }

    @app.post("/api/settings/test-bailian")
    async def test_bailian(body: BailianTestReq | None = None) -> dict[str, Any]:
        cfg = state.db.get_settings()
        if body is not None:
            for k, v in body.model_dump(exclude_none=True).items():
                if k == "bailian_api_key" and (not str(v).strip() or "****" in str(v)):
                    continue
                cfg[k] = v
        return await state.bailian.test_connection(cfg)

    @app.post("/api/settings/test-oss")
    async def test_oss(body: OssTestReq | None = None) -> dict[str, Any]:
        cfg = state.db.get_settings()
        if body is not None:
            for k, v in body.model_dump(exclude_none=True).items():
                if k == "oss_access_key_secret" and (not str(v).strip() or "****" in str(v)):
                    continue
                cfg[k] = v
        return await oss_storage.test_read_write(cfg)

    @app.post("/api/ai/polish")
    async def polish_text(body: PolishReq) -> dict[str, Any]:
        try:
            text = await state.bailian.organize_script_or_knowledge(
                raw_text=body.raw_text,
                mode=body.mode,
                settings=state.db.get_settings(),
            )
            return {"ok": True, "text": text}
        except Exception as exc:
            raise HTTPException(status_code=400, detail=str(exc))

    # ---------- Audios ----------
    @app.get("/api/audios")
    async def list_audios() -> list[dict[str, Any]]:
        active_target = state.bailian.resolve_voice_target(state.db.get_settings())
        return [_decorate_audio(a, active_target) for a in state.db.list_audios()]

    @app.post("/api/audios/upload")
    async def upload_audio(
        file: UploadFile = File(...),
        name: str = Form(""),
        category: str = Form("speech"),
        source_text: str = Form(""),
        add_to_active_group: bool = Form(True),
    ) -> dict[str, Any]:
        orig_name = file.filename or "audio.wav"
        display_name = name.strip() or Path(orig_name).stem[:60]
        raw_suffix = Path(orig_name).suffix or ".wav"
        uid = uuid.uuid4().hex[:12]
        tmp_path = AUDIO_DIR / f"raw_{uid}{raw_suffix}"
        dst_path = AUDIO_DIR / f"audio_{uid}.wav"

        try:
            with tmp_path.open("wb") as f:
                shutil.copyfileobj(file.file, f)
            dur_ms, size = await async_convert_to_standard_wav(tmp_path, dst_path)
        except Exception as exc:
            _safe_unlink(dst_path)
            raise HTTPException(status_code=400, detail=f"音频转码失败：{exc}")
        finally:
            _safe_unlink(tmp_path)

        settings = state.db.get_settings()
        oss_url = await _maybe_sync_audio_to_oss(dst_path, settings)

        audio = state.db.create_audio(
            name=display_name,
            file_path=str(dst_path),
            duration_ms=dur_ms,
            file_size=size,
            category=category,
            source_type="upload",
            source_text=source_text.strip(),
            oss_url=oss_url,
        )
        if add_to_active_group:
            _append_to_active_group(state.db, audio["id"])
        return _decorate_audio(audio)

    @app.post("/api/audios/synthesize")
    async def synthesize_audio(body: SynthesizeAudioReq) -> dict[str, Any]:
        settings = state.db.get_settings()
        dst_path = AUDIO_DIR / f"tts_{uuid.uuid4().hex[:12]}.wav"
        try:
            target = state.bailian.resolve_voice_target(settings, body.voice)
            wav_path, dur_ms, _ = await state.bailian.synthesize_tts(
                text=body.text,
                settings=settings,
                voice_spec=body.voice,
                target_path=dst_path,
                use_cache=False,
                source="audio_library",
            )
        except Exception as exc:
            _safe_unlink(dst_path)
            raise HTTPException(status_code=400, detail=f"百炼语音合成失败：{exc}")

        oss_url = await _maybe_sync_audio_to_oss(wav_path, settings)

        audio = state.db.create_audio(
            name=body.name.strip(),
            file_path=str(wav_path),
            duration_ms=dur_ms,
            file_size=wav_path.stat().st_size,
            category=body.category,
            source_type="tts",
            source_text=body.text.strip(),
            voice_name=target["display_name"],
            oss_url=oss_url,
        )
        if body.add_to_active_group:
            _append_to_active_group(state.db, audio["id"])
        return _decorate_audio(audio)

    async def _resynthesize_single_audio(
        audio: dict[str, Any],
        settings: dict[str, Any],
        voice_spec: str | None = None,
    ) -> dict[str, Any]:
        source_text = str(audio.get("source_text") or "").strip()
        if not source_text:
            raise ValueError(f"语音「{audio['name']}」没有保存源文案，无法重新合成")

        target = state.bailian.resolve_voice_target(settings, voice_spec)
        new_path = AUDIO_DIR / f"tts_{uuid.uuid4().hex[:12]}.wav"
        try:
            wav_path, dur_ms, _ = await state.bailian.synthesize_tts(
                text=source_text,
                settings=settings,
                voice_spec=voice_spec,
                target_path=new_path,
                use_cache=False,
                source="audio_resync",
            )
        except Exception:
            _safe_unlink(new_path)
            raise

        oss_url = await _maybe_sync_audio_to_oss(wav_path, settings)
        old_path = Path(audio["file_path"])
        await state.engine.release_file_if_playing(old_path)

        updated = state.db.update_audio(
            audio["id"],
            file_path=str(wav_path),
            duration_ms=dur_ms,
            file_size=wav_path.stat().st_size,
            voice_name=target["display_name"],
            oss_url=oss_url,
        )
        if old_path != wav_path:
            _safe_unlink(old_path)
        return _decorate_audio(updated or audio, target)

    @app.post("/api/audios/{audio_id}/resynthesize")
    async def resynthesize_audio(audio_id: int, body: ResynthesizeReq | None = None) -> dict[str, Any]:
        audio = state.db.get_audio(audio_id)
        if not audio:
            raise HTTPException(status_code=404, detail="语音不存在")
        settings = state.db.get_settings()
        voice_spec = body.voice if body else None
        try:
            updated = await _resynthesize_single_audio(audio, settings, voice_spec=voice_spec)
            await state.engine._log("info", "voice", f"话术「{audio['name']}」已同步重合成为「{updated['voice_name']}」")
            return {"ok": True, "audio": updated}
        except Exception as exc:
            raise HTTPException(status_code=400, detail=f"重合成失败：{exc}")

    @app.post("/api/audios/resynthesize-all")
    async def resynthesize_all_audios(body: ResynthesizeReq | None = None) -> dict[str, Any]:
        settings = state.db.get_settings()
        voice_spec = body.voice if body else None
        force = bool(body.force) if body else False
        target = state.bailian.resolve_voice_target(settings, voice_spec)

        audios = state.db.list_audios()
        updated_items: list[dict[str, Any]] = []
        errors: list[str] = []
        skipped = 0

        for a in audios:
            if a.get("source_type") != "tts" or not str(a.get("source_text") or "").strip():
                skipped += 1
                continue
            if not force and _audio_matches_active_voice(a, target):
                skipped += 1
                continue
            try:
                item = await _resynthesize_single_audio(a, settings, voice_spec=voice_spec)
                updated_items.append(item)
            except Exception as exc:
                errors.append(f"{a['name']}: {exc}")

        if updated_items:
            await state.engine._log(
                "info",
                "voice",
                f"一键同步重合成完成：已将 {len(updated_items)} 条话术统一为「{target['display_name']}」",
            )
            await state.engine._emit("state", state.engine.get_state())

        return {
            "ok": len(errors) == 0,
            "target_voice": target["display_name"],
            "updated_count": len(updated_items),
            "skipped_count": skipped,
            "failed_count": len(errors),
            "items": updated_items,
            "errors": errors,
        }

    @app.delete("/api/audios/{audio_id}")
    async def delete_audio(audio_id: int) -> dict[str, Any]:
        existing = state.db.get_audio(audio_id)
        if not existing:
            raise HTTPException(status_code=404, detail="语音不存在")
        fp = Path(existing["file_path"])
        # Release playback handle first if currently playing (prevents WinError 32 on Windows)
        await state.engine.release_file_if_playing(fp)
        state.db.delete_audio(audio_id)
        file_deleted = _safe_unlink(fp)
        return {"ok": True, "file_deleted": file_deleted}

    # ---------- Audio Groups ----------
    @app.get("/api/audio-groups")
    async def list_audio_groups() -> list[dict[str, Any]]:
        groups = state.db.list_audio_groups()
        for g in groups:
            g["items"] = [_decorate_audio(i) for i in g["items"]]
        return groups

    @app.post("/api/audio-groups")
    async def create_audio_group(body: AudioGroupReq) -> dict[str, Any]:
        grp = state.db.save_audio_group(
            name=body.name,
            play_mode=body.play_mode,
            enabled=body.enabled,
            remark=body.remark,
            audio_ids=body.audio_ids,
        )
        grp["items"] = [_decorate_audio(i) for i in grp["items"]]
        return grp

    @app.put("/api/audio-groups/{group_id}")
    async def update_audio_group(group_id: int, body: AudioGroupReq) -> dict[str, Any]:
        grp = state.db.save_audio_group(
            group_id=group_id,
            name=body.name,
            play_mode=body.play_mode,
            enabled=body.enabled,
            remark=body.remark,
            audio_ids=body.audio_ids,
        )
        grp["items"] = [_decorate_audio(i) for i in grp["items"]]
        return grp

    @app.delete("/api/audio-groups/{group_id}")
    async def delete_audio_group(group_id: int) -> dict[str, Any]:
        if not state.db.delete_audio_group(group_id):
            raise HTTPException(status_code=404, detail="语音组不存在")
        return {"ok": True}

    # ---------- Keyword Groups ----------
    @app.get("/api/keyword-groups")
    async def list_keyword_groups() -> list[dict[str, Any]]:
        return state.db.list_keyword_groups()

    @app.post("/api/keyword-groups")
    async def create_keyword_group(body: KeywordGroupReq) -> dict[str, Any]:
        return state.db.save_keyword_group(
            name=body.name,
            priority=body.priority,
            match_type=body.match_type,
            keywords=body.keywords,
            replies=body.replies,
            enabled=body.enabled,
        )

    @app.put("/api/keyword-groups/{group_id}")
    async def update_keyword_group(group_id: int, body: KeywordGroupReq) -> dict[str, Any]:
        return state.db.save_keyword_group(
            group_id=group_id,
            name=body.name,
            priority=body.priority,
            match_type=body.match_type,
            keywords=body.keywords,
            replies=body.replies,
            enabled=body.enabled,
        )

    @app.delete("/api/keyword-groups/{group_id}")
    async def delete_keyword_group(group_id: int) -> dict[str, Any]:
        if not state.db.delete_keyword_group(group_id):
            raise HTTPException(status_code=404, detail="关键词组不存在")
        return {"ok": True}

    # ---------- Cloned Voices (Bailian Voice Enrollment) ----------
    @app.get("/api/voices/cloned")
    async def list_cloned_voices() -> list[dict[str, Any]]:
        return [_decorate_cloned_voice(v) for v in state.db.list_cloned_voices()]

    @app.post("/api/voices/cloned")
    async def create_cloned_voice(
        file: UploadFile = File(...),
        name: str = Form(...),
        target_model: str = Form(""),
    ) -> dict[str, Any]:
        clean_name = name.strip()[:40]
        if not clean_name:
            raise HTTPException(status_code=400, detail="请填写克隆音色名称")

        orig_name = file.filename or "sample.wav"
        raw_suffix = Path(orig_name).suffix or ".wav"
        uid = uuid.uuid4().hex[:12]
        tmp_path = VOICE_SAMPLES_DIR / f"raw_{uid}{raw_suffix}"
        sample_wav = VOICE_SAMPLES_DIR / f"sample_{uid}.wav"

        try:
            with tmp_path.open("wb") as f:
                shutil.copyfileobj(file.file, f)
            await async_convert_to_standard_wav(tmp_path, sample_wav)
            validate_clone_sample(sample_wav)
        except Exception as exc:
            _safe_unlink(sample_wav)
            raise HTTPException(status_code=400, detail=f"声音样本处理失败：{exc}")
        finally:
            _safe_unlink(tmp_path)

        settings = state.db.get_settings()
        try:
            enrolled = await state.bailian.enroll_cloned_voice(
                sample_wav=sample_wav,
                display_name=clean_name,
                settings=settings,
                target_model=target_model.strip() or None,
            )
        except Exception as exc:
            _safe_unlink(sample_wav)
            raise HTTPException(status_code=400, detail=str(exc))

        record = state.db.create_cloned_voice(
            name=clean_name,
            prefix=enrolled["prefix"],
            region=enrolled["region"],
            target_model=enrolled["target_model"],
            provider_voice_id=enrolled["provider_voice_id"],
            sample_path=str(sample_wav),
            sample_url=enrolled["sample_url"],
            duration_ms=enrolled["duration_ms"],
        )
        out = _decorate_cloned_voice(record)
        out["transport"] = enrolled["transport"]
        await state.engine._log("info", "voice", f"声音克隆成功：{clean_name}（{enrolled['transport']}）")
        return out

    @app.delete("/api/voices/cloned/{voice_id}")
    async def delete_cloned_voice(voice_id: int) -> dict[str, Any]:
        deleted = state.db.delete_cloned_voice(voice_id)
        if not deleted:
            raise HTTPException(status_code=404, detail="克隆音色不存在")
        # Fallback active voice to builtin if currently selected
        cfg = state.db.get_settings()
        if int(cfg.get("tts_cloned_voice_id") or 0) == voice_id:
            state.db.update_settings({"tts_voice_type": "builtin", "tts_cloned_voice_id": 0})
        sp = str(deleted.get("sample_path") or "")
        if sp:
            _safe_unlink(Path(sp))
        return {"ok": True}

    @app.post("/api/voices/cloned/{voice_id}/preview")
    async def preview_cloned_voice(voice_id: int, body: ClonedVoicePreviewReq | None = None) -> dict[str, Any]:
        cv = state.db.get_cloned_voice(voice_id)
        if not cv:
            raise HTTPException(status_code=404, detail="克隆音色不存在")
        req = body or ClonedVoicePreviewReq()
        settings = state.db.get_settings()
        try:
            wav_path, dur_ms, cache_hit = await state.bailian.synthesize_tts(
                text=req.text,
                settings=settings,
                voice_spec=f"cloned:{voice_id}",
                use_cache=True,
                source="voice_preview",
            )
        except Exception as exc:
            raise HTTPException(status_code=400, detail=f"克隆音色试听合成失败：{exc}")

        return {
            "ok": True,
            "voice_id": voice_id,
            "voice_name": cv["name"],
            "text": req.text,
            "audio_url": f"/media/cache/{wav_path.name}",
            "duration_ms": dur_ms,
            "cache_hit": cache_hit,
        }

    # ---------- Live Products ----------
    @app.get("/api/products")
    async def list_products() -> list[dict[str, Any]]:
        return state.db.list_products()

    @app.post("/api/products")
    async def create_product(body: ProductReq) -> dict[str, Any]:
        return state.db.save_product(
            position=body.position,
            title=body.title,
            price_text=body.price_text,
            audio_group_id=body.audio_group_id,
            enabled=body.enabled,
        )

    @app.put("/api/products/{product_id}")
    async def update_product(product_id: int, body: ProductReq) -> dict[str, Any]:
        if not state.db.get_product(product_id):
            raise HTTPException(status_code=404, detail="商品不存在")
        return state.db.save_product(
            product_id=product_id,
            position=body.position,
            title=body.title,
            price_text=body.price_text,
            audio_group_id=body.audio_group_id,
            enabled=body.enabled,
        )

    @app.delete("/api/products/{product_id}")
    async def delete_product(product_id: int) -> dict[str, Any]:
        if not state.db.delete_product(product_id):
            raise HTTPException(status_code=404, detail="商品不存在")
        return {"ok": True}

    @app.post("/api/products/{product_id}/trigger")
    async def trigger_product(product_id: int) -> dict[str, Any]:
        try:
            return await state.engine.trigger_product(product_id)
        except ValueError as exc:
            raise HTTPException(status_code=404, detail=str(exc))
        except Exception as exc:
            raise HTTPException(status_code=400, detail=f"商品插播失败：{exc}")

    # ---------- Cross-Platform Screen Region OCR ----------
    @app.get("/api/ocr/status")
    async def ocr_status() -> dict[str, Any]:
        return state.ocr.status()

    @app.get("/api/ocr/config")
    async def ocr_get_config() -> dict[str, Any]:
        return state.ocr.get_config()

    @app.put("/api/ocr/config")
    async def ocr_update_config(body: OcrConfigReq) -> dict[str, Any]:
        try:
            cfg = state.ocr.update_config(body.model_dump(exclude_none=True))
            return {"ok": True, "config": cfg}
        except ValueError as exc:
            raise HTTPException(status_code=400, detail=str(exc))

    @app.post("/api/ocr/start")
    async def ocr_start() -> dict[str, Any]:
        try:
            return await state.ocr.start()
        except Exception as exc:
            raise HTTPException(status_code=400, detail=str(exc))

    @app.post("/api/ocr/stop")
    async def ocr_stop() -> dict[str, Any]:
        return await state.ocr.stop()

    @app.get("/api/ocr/monitors")
    async def ocr_monitors() -> dict[str, Any]:
        try:
            monitors = await state.ocr.list_monitors()
            return {"ok": True, "monitors": monitors}
        except Exception as exc:
            raise HTTPException(status_code=400, detail=str(exc))

    @app.get("/api/ocr/screen")
    async def ocr_screen(monitor: int = Query(default=1, ge=0, le=16)) -> Response:
        try:
            png_bytes, meta = await state.ocr.capture_monitor_png(monitor)
        except Exception as exc:
            raise HTTPException(status_code=400, detail=f"截取屏幕失败：{exc}")
        return Response(
            content=png_bytes,
            media_type="image/png",
            headers={
                "Cache-Control": "no-store",
                "X-Monitor-Index": str(meta["monitor"]),
                "X-Monitor-Left": str(meta["left"]),
                "X-Monitor-Top": str(meta["top"]),
                "X-Monitor-Width": str(meta["width"]),
                "X-Monitor-Height": str(meta["height"]),
                "X-Image-Width": str(meta["image_width"]),
                "X-Image-Height": str(meta["image_height"]),
            },
        )

    @app.get("/api/ocr/preview")
    async def ocr_preview(
        left: int | None = Query(default=None),
        top: int | None = Query(default=None),
        width: int | None = Query(default=None),
        height: int | None = Query(default=None),
    ) -> Response:
        region_override: dict[str, Any] | None = None
        if any(v is not None for v in (left, top, width, height)):
            base = state.ocr.get_config()
            if left is not None:
                base["left"] = left
            if top is not None:
                base["top"] = top
            if width is not None:
                base["width"] = width
            if height is not None:
                base["height"] = height
            region_override = base
        try:
            png_bytes = await state.ocr.capture_region_png(region_override)
        except Exception as exc:
            raise HTTPException(status_code=400, detail=f"截取选区预览失败：{exc}")
        return Response(content=png_bytes, media_type="image/png", headers={"Cache-Control": "no-store"})

    @app.post("/api/ocr/test-frame")
    async def ocr_test_frame(body: OcrConfigReq | None = None) -> dict[str, Any]:
        region: dict[str, Any] | None = None
        if body is not None:
            patch = body.model_dump(exclude_none=True)
            if patch:
                base = state.ocr.get_config()
                base.update(patch)
                region = base
        try:
            return await state.ocr.test_single_frame(region)
        except Exception as exc:
            raise HTTPException(status_code=400, detail=f"试识单帧失败：{exc}")

    # ---------- Reply Library & Usage ----------
    @app.get("/api/reply-library")
    async def list_reply_library() -> list[dict[str, Any]]:
        return state.db.list_reply_entries()

    @app.patch("/api/reply-library/{entry_id}")
    async def toggle_reply_entry(entry_id: int, body: ReplyToggleReq) -> dict[str, Any]:
        if not state.db.toggle_reply_entry(entry_id, body.enabled):
            raise HTTPException(status_code=404, detail="记录不存在")
        return {"ok": True}

    @app.delete("/api/reply-library/{entry_id}")
    async def delete_reply_entry(entry_id: int) -> dict[str, Any]:
        if not state.db.delete_reply_entry(entry_id):
            raise HTTPException(status_code=404, detail="记录不存在")
        return {"ok": True}

    @app.get("/api/usage")
    async def list_usage() -> dict[str, Any]:
        return state.db.list_usage_logs()

    # ---------- Engine Control ----------
    @app.get("/api/engine/state")
    async def engine_state() -> dict[str, Any]:
        return state.engine.get_state()

    @app.post("/api/engine/start")
    async def engine_start() -> dict[str, Any]:
        return await state.engine.start()

    @app.post("/api/engine/stop")
    async def engine_stop() -> dict[str, Any]:
        return await state.engine.stop()

    @app.post("/api/engine/pause")
    async def engine_pause() -> dict[str, Any]:
        return await state.engine.set_paused(True)

    @app.post("/api/engine/resume")
    async def engine_resume() -> dict[str, Any]:
        return await state.engine.set_paused(False)

    @app.post("/api/engine/skip")
    async def engine_skip() -> dict[str, Any]:
        return await state.engine.skip_current()

    @app.post("/api/engine/takeover")
    async def engine_takeover(body: TakeoverReq) -> dict[str, Any]:
        return await state.engine.set_human_takeover(body.active)

    # ---------- Live / Rehearsal / Webhook Events ----------
    @app.post("/api/events/comment")
    async def post_comment(body: CommentEventReq) -> dict[str, Any]:
        return await state.engine.handle_comment(
            nickname=body.nickname,
            comment=body.comment,
            enqueue=body.enqueue,
            source="rehearsal" if not body.enqueue else "live",
        )

    @app.post("/api/events/join")
    async def post_join(body: JoinEventReq) -> dict[str, Any]:
        return await state.engine.handle_viewer_join(body.nickname)

    @app.post("/api/webhook/event")
    async def webhook_event(
        body: WebhookEventReq,
        x_webhook_token: str | None = Header(default=None),
    ) -> dict[str, Any]:
        expected = str(state.db.get_settings().get("webhook_token") or "").strip()
        if expected and not hmac.compare_digest(x_webhook_token or "", expected):
            raise HTTPException(status_code=401, detail="Invalid X-Webhook-Token")
        if body.type == "join":
            return await state.engine.handle_viewer_join(body.nickname)
        return await state.engine.handle_comment(
            nickname=body.nickname,
            comment=body.content,
            enqueue=True,
            source="webhook",
        )

    # ---------- LiveKit Client Token ----------
    @app.post("/api/livekit/token")
    async def livekit_token(body: LiveKitTokenReq) -> dict[str, Any]:
        if not state.livekit.sdk_available:
            raise HTTPException(status_code=503, detail=state.livekit.sdk_hint)
        if not state.livekit.connected:
            await state.livekit.connect()
        if body.role == "overlay":
            return state.livekit.create_client_token(
                identity=f"overlay-{uuid.uuid4().hex[:6]}",
                name="直播字幕展示屏",
                can_publish=False,
            )
        return state.livekit.create_client_token(
            identity=f"operator-{uuid.uuid4().hex[:6]}",
            name="真人运营控台",
            can_publish=True,
        )

    # ---------- WebSocket Telemetry ----------
    @app.websocket("/ws")
    async def ws_endpoint(ws: WebSocket) -> None:
        await ws.accept()
        state.ws_clients.add(ws)
        try:
            await ws.send_text(
                json.dumps({"type": "state", "data": state.engine.get_state()}, ensure_ascii=False)
            )
            while True:
                await ws.receive_text()
        except WebSocketDisconnect:
            pass
        except Exception:
            pass
        finally:
            state.ws_clients.discard(ws)

    # ---------- Static Media & Web UI ----------
    app.mount("/media/audios", StaticFiles(directory=str(AUDIO_DIR)), name="media_audios")
    app.mount("/media/cache", StaticFiles(directory=str(CACHE_DIR)), name="media_cache")
    app.mount(
        "/media/voice-samples",
        StaticFiles(directory=str(VOICE_SAMPLES_DIR)),
        name="media_voice_samples",
    )

    if WEB_DIR.exists():
        app.mount("/static", StaticFiles(directory=str(WEB_DIR)), name="web_static")

    @app.get("/")
    async def index_page() -> FileResponse:
        index = WEB_DIR / "index.html"
        if not index.is_file():
            raise HTTPException(status_code=404, detail="未安装旧版控制台页面，请使用 /overlay 字幕屏")
        return FileResponse(index)

    @app.get("/overlay")
    async def overlay_page() -> FileResponse:
        overlay = WEB_DIR / "overlay.html"
        return FileResponse(overlay if overlay.is_file() else Path(__file__).with_name("overlay.html"))

    return app


def _append_to_active_group(db: Database, audio_id: int) -> None:
    cfg = db.get_settings()
    gid = int(cfg.get("active_group_id") or 0)
    grp = db.get_audio_group(gid) if gid else None
    if grp is None:
        groups = db.list_audio_groups()
        grp = groups[0] if groups else None
    if grp:
        ids = list(grp["audio_ids"])
        if audio_id not in ids:
            ids.append(audio_id)
            db.save_audio_group(
                group_id=grp["id"],
                name=grp["name"],
                play_mode=grp["play_mode"],
                enabled=bool(grp["enabled"]),
                remark=grp["remark"],
                audio_ids=ids,
            )


app = create_app()
