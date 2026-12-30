from __future__ import annotations

import os
import re
from pathlib import Path

BASE_DIR = Path(__file__).resolve().parent.parent
BIN_DIR = BASE_DIR / "bin"
DATA_DIR = Path(os.getenv("LIVE_DATA_DIR", BASE_DIR / "data")).resolve()
AUDIO_DIR = DATA_DIR / "audios"
CACHE_DIR = DATA_DIR / "reply_cache"
VOICE_SAMPLES_DIR = DATA_DIR / "voice_samples"
DB_PATH = DATA_DIR / "studio.db"
WEB_DIR = BASE_DIR / "web"

for _d in (DATA_DIR, AUDIO_DIR, CACHE_DIR, VOICE_SAMPLES_DIR):
    _d.mkdir(parents=True, exist_ok=True)

# LiveKit local defaults (matches `livekit-server --dev`)
LIVEKIT_URL = os.getenv("LIVEKIT_URL", "ws://127.0.0.1:7880")
LIVEKIT_PUBLIC_URL = os.getenv("LIVEKIT_PUBLIC_URL", "ws://127.0.0.1:7880")
LIVEKIT_API_KEY = os.getenv("LIVEKIT_API_KEY", "devkey")
LIVEKIT_API_SECRET = os.getenv("LIVEKIT_API_SECRET", "secret")
LIVEKIT_ROOM = os.getenv("LIVEKIT_ROOM", "douyin-voice-live")

# Server defaults
APP_HOST = os.getenv("APP_HOST", "127.0.0.1")
APP_PORT = int(os.getenv("APP_PORT", "8088"))

# Strict local CORS origins (prevents third-party sites from reading local settings/keys)
ALLOWED_ORIGINS = sorted(
    {
        "http://127.0.0.1:8088",
        "http://localhost:8088",
        f"http://127.0.0.1:{APP_PORT}",
        f"http://localhost:{APP_PORT}",
    }
)

# Audio standard for LiveKit AudioSource
SAMPLE_RATE = 48000
CHANNELS = 1
FRAME_DURATION_MS = 20

# Default Voice Cloning target model
DEFAULT_VC_MODEL = "qwen3-tts-vc-2026-01-22"

# Bailian regions
BAILIAN_REGIONS = {
    "cn-beijing": {
        "label": "华北2（北京 · 国内默认）",
        "chat_url": "https://dashscope.aliyuncs.com/compatible-mode/v1/chat/completions",
        "tts_url": "https://dashscope.aliyuncs.com/api/v1/services/aigc/multimodal-generation/generation",
        "voice_enroll_url": "https://dashscope.aliyuncs.com/api/v1/services/audio/tts/customization",
    },
    "ap-southeast-1": {
        "label": "新加坡（国际站）",
        "chat_url": "https://dashscope-intl.aliyuncs.com/compatible-mode/v1/chat/completions",
        "tts_url": "https://dashscope-intl.aliyuncs.com/api/v1/services/aigc/multimodal-generation/generation",
        "voice_enroll_url": "https://dashscope-intl.aliyuncs.com/api/v1/services/audio/tts/customization",
    },
}

_WORKSPACE_ID_RE = re.compile(r"^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$")


def resolve_bailian_urls(region: str, workspace_id: str = "") -> dict[str, str]:
    """
    Resolve Bailian API endpoints for a given region.
    When an optional workspace_id is configured, dynamically builds the dedicated
    workspace domain `https://{workspace_id}.{region}.maas.aliyuncs.com/...`.
    """
    region_key = region if region in BAILIAN_REGIONS else "cn-beijing"
    base_cfg = dict(BAILIAN_REGIONS[region_key])
    ws = (workspace_id or "").strip()
    if ws and _WORKSPACE_ID_RE.match(ws):
        host = f"https://{ws}.{region_key}.maas.aliyuncs.com"
        base_cfg["chat_url"] = f"{host}/compatible-mode/v1/chat/completions"
        base_cfg["tts_url"] = f"{host}/api/v1/services/aigc/multimodal-generation/generation"
        base_cfg["voice_enroll_url"] = f"{host}/api/v1/services/audio/tts/customization"
    return base_cfg


BAILIAN_MODELS = [
    {"id": "qwen-flash", "label": "qwen-flash（极速低价 · 直播推荐）"},
    {"id": "qwen-plus", "label": "qwen-plus（均衡效果）"},
    {"id": "qwen-max", "label": "qwen-max（高阶理解）"},
]

BAILIAN_VC_MODELS = [
    {"id": "qwen3-tts-vc-2026-01-22", "label": "qwen3-tts-vc-2026-01-22（千问3声音复刻 · 推荐）"},
    {"id": "qwen3-tts-vc-realtime-2025-11-27", "label": "qwen3-tts-vc-realtime-2025-11-27（低延迟复刻）"},
    {"id": "cosyvoice-v3-flash", "label": "cosyvoice-v3-flash（CosyVoice V3 极速复刻）"},
]

BAILIAN_VOICES = [
    {"id": "Cherry", "label": "Cherry（亲切自然女声 · 推荐）"},
    {"id": "Serena", "label": "Serena（温柔知性女声）"},
    {"id": "Chelsie", "label": "Chelsie（活力甜美女声）"},
    {"id": "Ethan", "label": "Ethan（沉稳阳光男声）"},
    {"id": "Dylan", "label": "Dylan（北京口语男声）"},
    {"id": "Jada", "label": "Jada（上海温婉女声）"},
    {"id": "Sunny", "label": "Sunny（四川活泼女声）"},
]
