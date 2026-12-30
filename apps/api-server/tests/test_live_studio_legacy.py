from __future__ import annotations

import asyncio
import base64
import hashlib
import hmac
import re
import sqlite3
import wave
from pathlib import Path
from typing import Any

import httpx
import numpy as np
import pytest
from fastapi.testclient import TestClient

from app.live_studio import bailian as bailian_mod
from app.live_studio import oss_storage
from app.live_studio.audio_utils import (
    async_convert_to_standard_wav,
    convert_to_standard_wav,
    detect_audio_tools,
    encode_wav_to_data_uri,
    get_wav_duration_ms,
    iter_wav_pcm_frames,
    validate_clone_sample,
    write_demo_tone_wav,
)
from app.live_studio.bailian import BailianClient, make_voice_prefix, text_audio_cache_key
from app.live_studio.danmaku_ocr import OcrIncrementalTracker, classify_danmaku_line, validate_ocr_region
from app.live_studio.db import Database, estimate_log_cost_cny
from app.live_studio.engine import BroadcastEngine
from app.live_studio.livekit_bridge import LiveKitBridge


@pytest.fixture
def studio_api(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    """Keep the legacy module's default app, each test app and all audio inside tmp_path."""
    from app.live_studio import config, db, engine, livekit_bridge, process_manager

    monkeypatch.setattr(db, "DB_PATH", tmp_path / "default-studio.db")
    monkeypatch.setattr(process_manager, "DATA_DIR", tmp_path)
    monkeypatch.setattr(livekit_bridge, "LIVEKIT_URL", "ws://127.0.0.1:7880")
    monkeypatch.setattr(livekit_bridge, "LIVEKIT_ROOM", "douyin-voice-live")
    monkeypatch.setattr(livekit_bridge, "LIVEKIT_API_KEY", "test-key")
    monkeypatch.setattr(livekit_bridge, "LIVEKIT_API_SECRET", "offline-studio-test-key-not-a-real-secret")
    monkeypatch.setattr(livekit_bridge, "is_port_listening", lambda *_: False)
    monkeypatch.setattr(process_manager, "is_port_listening", lambda *args, **kwargs: False)
    paths = {"AUDIO_DIR": tmp_path / "audios", "CACHE_DIR": tmp_path / "cache",
             "VOICE_SAMPLES_DIR": tmp_path / "voice_samples"}
    for key, path in paths.items():
        path.mkdir(parents=True, exist_ok=True)
        monkeypatch.setattr(config, key, path)
    monkeypatch.setattr(engine, "AUDIO_DIR", paths["AUDIO_DIR"])
    monkeypatch.setattr(engine, "CACHE_DIR", paths["CACHE_DIR"])
    monkeypatch.setattr(bailian_mod, "CACHE_DIR", paths["CACHE_DIR"])

    from app.live_studio import main
    for key, path in paths.items():
        monkeypatch.setattr(main, key, path)
    return main


def _write_pcm16_wav(path: Path, *, sample_rate: int, channels: int, duration_ms: int) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    n_frames = int(sample_rate * duration_ms / 1000)
    t = np.linspace(0.0, duration_ms / 1000.0, n_frames, endpoint=False)
    mono = (np.sin(2 * np.pi * 440.0 * t) * 0.3 * 32767).astype(np.int16)
    if channels == 1:
        pcm = mono
    else:
        pcm = np.repeat(mono[:, None], channels, axis=1).reshape(-1)
    with wave.open(str(path), "wb") as wf:
        wf.setnchannels(channels)
        wf.setsampwidth(2)
        wf.setframerate(sample_rate)
        wf.writeframes(pcm.tobytes())


# =====================================================================
# 1. audio_utils tests
# =====================================================================
def test_audio_utils_roundtrip_and_frames(tmp_path: Path) -> None:
    wav_path = tmp_path / "demo.wav"
    dur_ms, size = write_demo_tone_wav(wav_path, duration_ms=600)
    assert dur_ms == 600
    assert size > 1000
    assert get_wav_duration_ms(wav_path) == 600

    frames = list(iter_wav_pcm_frames(wav_path, frame_ms=20))
    assert len(frames) == 30
    pcm, rate, ch, samples = frames[0]
    assert rate == 48000
    assert ch == 1
    assert samples == 960
    assert len(pcm) == 960 * 2

    tools = detect_audio_tools()
    assert tools["pure_python_wav"] is True
    assert isinstance(tools["any_transcoder"], bool)


def test_audio_utils_pure_python_resample_and_async_convert(tmp_path: Path) -> None:
    src = tmp_path / "stereo_16k.wav"
    dst_sync = tmp_path / "out_sync.wav"
    dst_async = tmp_path / "out_async.wav"
    _write_pcm16_wav(src, sample_rate=16000, channels=2, duration_ms=500)

    dur_sync, size_sync = convert_to_standard_wav(src, dst_sync)
    assert 490 <= dur_sync <= 510
    assert size_sync > 44
    with wave.open(str(dst_sync), "rb") as wf:
        assert wf.getframerate() == 48000
        assert wf.getnchannels() == 1
        assert wf.getsampwidth() == 2

    dur_async, size_async = asyncio.run(async_convert_to_standard_wav(src, dst_async))
    assert 490 <= dur_async <= 510
    assert size_async == size_sync


def test_audio_utils_clone_sample_validation_and_data_uri(tmp_path: Path) -> None:
    too_short = tmp_path / "short.wav"
    write_demo_tone_wav(too_short, duration_ms=1500)
    with pytest.raises(ValueError, match="过短"):
        validate_clone_sample(too_short)

    too_long = tmp_path / "long.wav"
    _write_pcm16_wav(too_long, sample_rate=8000, channels=1, duration_ms=62000)
    with pytest.raises(ValueError, match="过长"):
        validate_clone_sample(too_long)

    with pytest.raises(ValueError, match="不存在"):
        validate_clone_sample(tmp_path / "missing.wav")

    valid = tmp_path / "valid_5s.wav"
    write_demo_tone_wav(valid, duration_ms=5000)
    dur_ms, fsize = validate_clone_sample(valid)
    assert dur_ms == 5000
    assert fsize > 1000

    uri = encode_wav_to_data_uri(valid)
    assert uri.startswith("data:audio/wav;base64,")
    decoded = base64.b64decode(uri.split(",", 1)[1])
    assert decoded == valid.read_bytes()


# =====================================================================
# 2. oss_storage tests
# =====================================================================
def test_oss_endpoint_key_public_url_and_v1_signature() -> None:
    assert oss_storage.normalize_endpoint("https://oss-cn-beijing.aliyuncs.com/") == "oss-cn-beijing.aliyuncs.com"
    assert (
        oss_storage.normalize_endpoint("https://my-bucket.oss-cn-hangzhou.aliyuncs.com/foo", bucket="my-bucket")
        == "oss-cn-hangzhou.aliyuncs.com"
    )
    with pytest.raises(ValueError):
        oss_storage.normalize_endpoint("https://bad host/path")

    key = oss_storage.build_ascii_object_key("中文目录/直播素材", "声音 样本", "WAV")
    assert key.isascii()
    assert key.endswith(".wav")
    assert "/" in key

    assert (
        oss_storage.build_public_url("my-bkt", "oss-cn-beijing.aliyuncs.com", key)
        == f"https://my-bkt.oss-cn-beijing.aliyuncs.com/{key}"
    )
    assert (
        oss_storage.build_public_url("my-bkt", "oss-cn-beijing.aliyuncs.com", key, "cdn.example.com/")
        == f"https://cdn.example.com/{key}"
    )

    fixed_gmt = "Fri, 04 Dec 2026 08:00:00 GMT"
    auth, date_out = oss_storage.sign_oss_v1_request(
        "PUT",
        "demo-bucket",
        "live-studio/test.wav",
        access_key_id="LTAI_TEST",
        access_key_secret="SECRET_VAL",
        content_type="audio/wav",
        content_md5="1B2M2Y8AsgTpgAmY7PhCfg==",
        date_gmt=fixed_gmt,
        oss_headers={"X-OSS-Meta-Z": "2", "x-oss-meta-a": "1"},
    )
    assert date_out == fixed_gmt
    expected_sts = (
        "PUT\n1B2M2Y8AsgTpgAmY7PhCfg==\naudio/wav\nFri, 04 Dec 2026 08:00:00 GMT\n"
        "x-oss-meta-a:1\nx-oss-meta-z:2\n/demo-bucket/live-studio/test.wav"
    )
    expected_sig = base64.b64encode(
        hmac.new(b"SECRET_VAL", expected_sts.encode("utf-8"), hashlib.sha1).digest()
    ).decode("ascii")
    assert auth == f"OSS LTAI_TEST:{expected_sig}"

    # Default GMT date must strictly use English RFC 2822 weekday/month + GMT
    _, auto_date = oss_storage.sign_oss_v1_request(
        "DELETE",
        "demo-bucket",
        "live-studio/test.wav",
        access_key_id="LTAI_TEST",
        access_key_secret="SECRET_VAL",
    )
    assert re.match(r"^(Mon|Tue|Wed|Thu|Fri|Sat|Sun), \d{2} [A-Z][a-z]{2} \d{4} \d{2}:\d{2}:\d{2} GMT$", auto_date)


def test_oss_test_read_write_lifecycle_and_secret_redaction(monkeypatch: pytest.MonkeyPatch) -> None:
    cfg = {
        "oss_enabled": True,
        "oss_endpoint": "https://oss-cn-beijing.aliyuncs.com",
        "oss_bucket": "demo-bucket",
        "oss_access_key_id": "LTAI_DEMO",
        "oss_access_key_secret": "SUPER_SECRET_OSS_999",
        "oss_domain": "",
        "oss_prefix": "live-studio",
    }

    # Case 1: Full 3-step success (PUT -> public GET -> DELETE)
    calls: list[tuple[str, str]] = []
    stored_blobs: dict[str, bytes] = {}

    class _FakeSuccessClient:
        def __init__(self, *args: Any, **kwargs: Any) -> None:
            pass

        async def __aenter__(self) -> _FakeSuccessClient:
            return self

        async def __aexit__(self, *args: Any) -> None:
            pass

        async def put(self, url: str, content: bytes, headers: dict[str, str]) -> httpx.Response:
            calls.append(("PUT", url))
            assert headers["Authorization"].startswith("OSS LTAI_DEMO:")
            assert headers["Date"].endswith(" GMT")
            stored_blobs[url] = content
            return httpx.Response(200, text="")

        async def get(self, url: str) -> httpx.Response:
            calls.append(("GET", url))
            return httpx.Response(200, content=stored_blobs[url])

        async def delete(self, url: str, headers: dict[str, str]) -> httpx.Response:
            calls.append(("DELETE", url))
            stored_blobs.pop(url, None)
            return httpx.Response(204, text="")

    monkeypatch.setattr(oss_storage.httpx, "AsyncClient", _FakeSuccessClient)
    res_ok = asyncio.run(oss_storage.test_read_write(cfg))
    assert res_ok["ok"] is True
    assert res_ok["steps"]["put"]["ok"] is True
    assert res_ok["steps"]["get"]["ok"] is True
    assert res_ok["steps"]["delete"]["ok"] is True
    assert [m for m, _ in calls] == ["PUT", "GET", "DELETE"]
    assert stored_blobs == {}

    # Case 2: Public GET returns 403 -> still cleans up probe via DELETE in finally
    calls_403: list[str] = []

    class _Fake403Client(_FakeSuccessClient):
        async def put(self, url: str, content: bytes, headers: dict[str, str]) -> httpx.Response:
            calls_403.append("PUT")
            return httpx.Response(200, text="")

        async def get(self, url: str) -> httpx.Response:
            calls_403.append("GET")
            return httpx.Response(403, text="AccessDenied")

        async def delete(self, url: str, headers: dict[str, str]) -> httpx.Response:
            calls_403.append("DELETE")
            return httpx.Response(204, text="")

    monkeypatch.setattr(oss_storage.httpx, "AsyncClient", _Fake403Client)
    res_403 = asyncio.run(oss_storage.test_read_write(cfg))
    assert res_403["ok"] is False
    assert "403" in res_403["message"]
    assert res_403["steps"]["delete"]["ok"] is True
    assert calls_403 == ["PUT", "GET", "DELETE"]

    # Case 3: Error message leaking secret gets redacted
    class _FakeSecretLeakClient(_FakeSuccessClient):
        async def put(self, url: str, content: bytes, headers: dict[str, str]) -> httpx.Response:
            return httpx.Response(403, text="SignatureDoesNotMatch for SUPER_SECRET_OSS_999")

    monkeypatch.setattr(oss_storage.httpx, "AsyncClient", _FakeSecretLeakClient)
    res_err = asyncio.run(oss_storage.test_read_write(cfg))
    assert res_err["ok"] is False
    assert "SUPER_SECRET_OSS_999" not in res_err["message"]
    assert "SUPER_SECRET_OSS_999" not in res_err["steps"]["put"]["detail"]
    assert "***" in res_err["message"]


# =====================================================================
# 3. bailian dual-track TTS, voice enrollment, cache isolation & cost
# =====================================================================
def test_bailian_dual_track_voice_routing_enrollment_cache_and_cost(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(bailian_mod, "CACHE_DIR", tmp_path / "cache")
    db = Database(db_path=tmp_path / "bailian.db")
    client = BailianClient(db)

    prefix = make_voice_prefix("店长Alex!!")
    assert len(prefix) <= 10 and prefix.isascii() and prefix.isalnum()

    # Enroll cloned voice: Case A (no OSS -> Base64 Data URI fallback)
    sample_wav = tmp_path / "voice_sample.wav"
    write_demo_tone_wav(sample_wav, duration_ms=5000)

    captured_payloads: list[dict[str, Any]] = []

    class _FakeEnrollHttpClient:
        def __init__(self, *args: Any, **kwargs: Any) -> None:
            pass

        async def __aenter__(self) -> _FakeEnrollHttpClient:
            return self

        async def __aexit__(self, *args: Any) -> None:
            pass

        async def post(self, url: str, headers: dict[str, str], json: dict[str, Any]) -> httpx.Response:
            captured_payloads.append({"url": url, "json": json})
            if json.get("model") == "qwen-voice-enrollment":
                return httpx.Response(200, json={"output": {"voice": "qwen-tts-vc-custom-001"}})
            # Synthesize TTS mock: return base64 wav
            tone_tmp = tmp_path / "mock_tts_return.wav"
            write_demo_tone_wav(tone_tmp, duration_ms=600)
            b64 = base64.b64encode(tone_tmp.read_bytes()).decode("ascii")
            return httpx.Response(
                200,
                json={"output": {"audio": {"data": b64}}, "usage": {"characters": len(json["input"]["text"])}},
            )

    monkeypatch.setattr(bailian_mod.httpx, "AsyncClient", _FakeEnrollHttpClient)

    settings_no_oss = db.update_settings({"bailian_api_key": "sk-test-bailian", "oss_enabled": False})
    enrolled_b64 = asyncio.run(
        client.enroll_cloned_voice(sample_wav=sample_wav, display_name="店长原声", settings=settings_no_oss)
    )
    assert enrolled_b64["transport"] == "data_uri"
    assert enrolled_b64["provider_voice_id"] == "qwen-tts-vc-custom-001"
    assert captured_payloads[-1]["json"]["input"]["audio"]["data"].startswith("data:audio/wav;base64,")

    # Enroll cloned voice: Case B (OSS enabled -> OSS HTTPS URL)
    async def _fake_oss_upload(key: str, data: bytes, ct: str, settings: dict[str, Any]) -> str:
        return f"https://demo-bkt.oss-cn-beijing.aliyuncs.com/{key}"

    monkeypatch.setattr(oss_storage, "upload_bytes", _fake_oss_upload)
    settings_oss = db.update_settings(
        {
            "oss_enabled": True,
            "oss_endpoint": "oss-cn-beijing.aliyuncs.com",
            "oss_bucket": "demo-bkt",
            "oss_access_key_id": "ak123",
            "oss_access_key_secret": "sk456",
        }
    )
    enrolled_oss = asyncio.run(
        client.enroll_cloned_voice(sample_wav=sample_wav, display_name="店长OSS版", settings=settings_oss)
    )
    assert enrolled_oss["transport"] == "oss_url"
    assert enrolled_oss["sample_url"].startswith("https://demo-bkt.oss-cn-beijing.aliyuncs.com/")
    assert captured_payloads[-1]["json"]["input"]["audio"]["data"] == enrolled_oss["sample_url"]

    # Persist cloned voice and test dual-track resolution & WAV cache isolation
    cv = db.create_cloned_voice(
        name="店长原声",
        prefix=enrolled_b64["prefix"],
        region="cn-beijing",
        target_model="qwen3-tts-vc-2026-01-22",
        provider_voice_id="qwen-tts-vc-custom-001",
        sample_path=str(sample_wav),
        duration_ms=5000,
    )

    t_builtin = client.resolve_voice_target(settings_no_oss, "builtin:Cherry")
    assert t_builtin["voice_type"] == "builtin"
    assert t_builtin["model"] == "qwen3-tts-flash"
    assert t_builtin["voice_id"] == "Cherry"

    t_cloned = client.resolve_voice_target(settings_no_oss, f"cloned:{cv['id']}")
    assert t_cloned["voice_type"] == "cloned"
    assert t_cloned["model"] == "qwen3-tts-vc-2026-01-22"
    assert t_cloned["voice_id"] == "qwen-tts-vc-custom-001"
    assert t_builtin["cache_voice_key"] != t_cloned["cache_voice_key"]

    same_text = "今天直播间全场享限时福利价！"
    p1, _, hit1 = asyncio.run(
        client.synthesize_tts(text=same_text, settings=settings_no_oss, voice_spec="builtin:Cherry")
    )
    p2, _, hit2 = asyncio.run(
        client.synthesize_tts(text=same_text, settings=settings_no_oss, voice_spec=f"cloned:{cv['id']}")
    )
    p3, _, hit3 = asyncio.run(
        client.synthesize_tts(text=same_text, settings=settings_no_oss, voice_spec=f"cloned:{cv['id']}")
    )
    assert hit1 is False
    assert hit2 is False
    assert hit3 is True
    assert p1 != p2
    assert p2 == p3
    assert text_audio_cache_key("builtin:Cherry", "qwen3-tts-flash", same_text) != text_audio_cache_key(
        t_cloned["cache_voice_key"], t_cloned["model"], same_text
    )

    # Verify cost estimation & cache savings
    assert estimate_log_cost_cny("tts", "qwen3-tts-vc-2026-01-22", 0, 0, 1000) > estimate_log_cost_cny(
        "tts", "qwen3-tts-flash", 0, 0, 1000
    )
    usage = db.list_usage_logs()
    assert usage["summary"]["cache_hits"] >= 1
    assert usage["summary"]["saved_characters"] >= len(same_text)
    assert usage["summary"]["estimated_cost_cny"] > 0
    assert usage["summary"]["saved_cost_cny"] > 0


# =====================================================================
# 4. danmaku_ocr tests
# =====================================================================
def test_danmaku_ocr_parsing_tracker_and_region_validation() -> None:
    # Regex parsing: comments, joins, and noise filtering
    c1 = classify_danmaku_line("小美：请问这个多少钱？")
    assert c1 == {"type": "comment", "nickname": "小美", "content": "请问这个多少钱？", "raw": "小美：请问这个多少钱？"}

    c2 = classify_danmaku_line("Tom: 什么时候发货")
    assert c2 is not None and c2["type"] == "comment" and c2["nickname"] == "Tom"

    j1 = classify_danmaku_line("阳光男孩 来了")
    assert j1 is not None and j1["type"] == "join" and j1["nickname"] == "阳光男孩"

    j2 = classify_danmaku_line("小橘子进入直播间")
    assert j2 is not None and j2["type"] == "join" and j2["nickname"] == "小橘子"

    # Noise & system messages must be ignored
    for noise in [
        "欢迎来到直播间，绿色直播文明发言",
        "系统提示：严禁私下交易",
        "小红 点亮了直播间",
        "12:34",
        "999",
        "小王：送出了 玫瑰",
        "公告：本直播间严禁刷屏",
    ]:
        assert classify_danmaku_line(noise) is None

    # First-frame baseline silence & fuzzy deduplication
    tracker = OcrIncrementalTracker(maxlen=50, fuzzy_threshold=0.88)
    assert tracker.feed_frame(["小美：请问多少钱？", "大强 来了"]) == []
    assert tracker.baseline_initialized is True

    # Punctuation/jitter variant of existing line should be suppressed; brand new line should pass
    fresh = tracker.feed_frame(
        [
            "小美: 请问多少钱",  # punctuation-stripped duplicate
            "小美：请问多少钱呀？",  # fuzzy >= 0.88 near-duplicate? check distinct new line too
            "阿杰：门店地址在哪里呀？",
        ]
    )
    assert "阿杰：门店地址在哪里呀？" in fresh
    assert "小美: 请问多少钱" not in fresh

    # Multi-monitor negative coordinates must be permitted
    valid_neg = validate_ocr_region({"monitor": 2, "left": -1920, "top": -420, "width": 400, "height": 500, "interval_ms": 1000})
    assert valid_neg["left"] == -1920
    assert valid_neg["top"] == -420

    with pytest.raises(ValueError, match="宽度"):
        validate_ocr_region({"width": 10})
    with pytest.raises(ValueError, match="间隔"):
        validate_ocr_region({"interval_ms": 100})
    with pytest.raises(ValueError, match="超出合理范围"):
        validate_ocr_region({"left": -99999})


# =====================================================================
# 5. engine rules & reply_with_nickname default False
# =====================================================================
def test_rules_guardrail_keyword_nickname_default_and_join_batching(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(bailian_mod, "CACHE_DIR", tmp_path / "cache")
    db = Database(db_path=tmp_path / "test.db")
    bailian = BailianClient(db)
    lk = LiveKitBridge()
    engine = BroadcastEngine(db, bailian, lk)

    # Default reply_with_nickname MUST be False for 0-cost WAV cache reuse
    assert db.get_settings()["reply_with_nickname"] is False

    # 1. Avoid keyword should block
    res_block = asyncio.run(engine.handle_comment(nickname="路人", comment="可以加微信私下转吗？", enqueue=False))
    assert res_block["status"] == "blocked"

    # 2. Keyword priority match (without nickname by default)
    db.save_keyword_group(
        name="高优特价规则",
        priority=99,
        match_type="contains",
        keywords=["多少钱"],
        replies=["全场统一直播间特惠价九十九！"],
        enabled=True,
    )
    res_kw = asyncio.run(engine.handle_comment(nickname="小王", comment="请问这个多少钱呀", enqueue=False))
    assert res_kw["status"] == "ok"
    assert res_kw["kind"] == "keyword_reply"
    assert res_kw["reply"] == "全场统一直播间特惠价九十九！"
    assert "小王您好" not in res_kw["reply"]

    # When explicitly enabled, nickname prefix should be prepended
    db.update_settings({"reply_with_nickname": True})
    res_kw_nick = asyncio.run(engine.handle_comment(nickname="小王", comment="请问这个多少钱呀", enqueue=False))
    assert res_kw_nick["reply"] == "小王您好，全场统一直播间特惠价九十九！"

    # 3. Join deduplication & batching
    db.update_settings({"welcome_window_seconds": 1, "welcome_cooldown_seconds": 60})

    async def _run_joins() -> None:
        r1 = await engine.handle_viewer_join("小明")
        r2 = await engine.handle_viewer_join("小明")  # deduped
        r3 = await engine.handle_viewer_join("小红")
        assert r1["status"] == "queued"
        assert r2["status"] == "deduped"
        assert r3["status"] == "queued"
        await asyncio.sleep(1.3)

    asyncio.run(_run_joins())
    assert engine._pending_joins == []


# =====================================================================
# 6. Legacy SQLite schema migration test
# =====================================================================
def test_legacy_db_migration_adds_oss_url_without_data_loss(tmp_path: Path) -> None:
    legacy_db = tmp_path / "legacy.db"
    conn = sqlite3.connect(str(legacy_db))
    conn.executescript(
        """
        CREATE TABLE audios (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            name TEXT NOT NULL,
            category TEXT NOT NULL DEFAULT 'speech',
            source_type TEXT NOT NULL DEFAULT 'tts',
            source_text TEXT NOT NULL DEFAULT '',
            voice_name TEXT NOT NULL DEFAULT '',
            file_path TEXT NOT NULL,
            duration_ms INTEGER NOT NULL DEFAULT 0,
            file_size INTEGER NOT NULL DEFAULT 0,
            created_at TEXT NOT NULL
        );
        INSERT INTO audios(name, file_path, duration_ms, file_size, created_at)
        VALUES ('老版本话术', '/tmp/old.wav', 3000, 12345, '2025-01-01 00:00:00');
        """
    )
    conn.commit()
    conn.close()

    db = Database(db_path=legacy_db)
    audios = db.list_audios()
    assert len(audios) == 1
    assert audios[0]["name"] == "老版本话术"
    assert audios[0]["oss_url"] == ""


# =====================================================================
# 7. FastAPI endpoints, CORS, secret masking, webhook, products, voices, OCR & WinError 32
# =====================================================================
def test_fastapi_cors_secret_masking_and_clear_flags(tmp_path: Path, studio_api) -> None:
    app = studio_api.create_app(db_path=tmp_path / "sec.db", auto_start_livekit=False)
    with TestClient(app) as client:
        # Strict CORS: evil third-party Origin must NOT receive Access-Control-Allow-Origin
        evil_resp = client.get("/api/settings", headers={"Origin": "https://evil.example.com"})
        assert evil_resp.status_code == 200
        assert "access-control-allow-origin" not in evil_resp.headers

        evil_preflight = client.options(
            "/api/settings",
            headers={
                "Origin": "https://evil.example.com",
                "Access-Control-Request-Method": "PUT",
            },
        )
        assert "access-control-allow-origin" not in evil_preflight.headers

        # Allowed local Origin passes
        good_resp = client.get("/api/settings", headers={"Origin": "http://127.0.0.1:8088"})
        assert good_resp.headers.get("access-control-allow-origin") == "http://127.0.0.1:8088"

        # Save real secrets -> response must NEVER contain plaintext secrets
        saved = client.put(
            "/api/settings",
            json={
                "bailian_api_key": "sk-real-secret-abcd",
                "oss_access_key_secret": "oss-real-secret-wxyz",
                "webhook_token": "wh-real-token-1234",
            },
        ).json()
        assert saved["bailian_api_key"] == ""
        assert saved["has_api_key"] is True
        assert saved["bailian_api_key_mask"] == "****abcd"
        assert saved["oss_access_key_secret"] == ""
        assert saved["has_oss_secret"] is True
        assert saved["oss_access_key_secret_mask"] == "****wxyz"
        assert saved["webhook_token"] == ""
        assert saved["has_webhook_token"] is True
        assert saved["webhook_token_mask"] == "****1234"

        # Submitting blank or masked strings must NOT overwrite stored secrets
        client.put(
            "/api/settings",
            json={
                "bailian_api_key": "",
                "oss_access_key_secret": "****wxyz",
                "webhook_token": "****1234",
                "max_reply_chars": 55,
            },
        )
        raw_db_cfg = app.state.studio.db.get_settings()
        assert raw_db_cfg["bailian_api_key"] == "sk-real-secret-abcd"
        assert raw_db_cfg["oss_access_key_secret"] == "oss-real-secret-wxyz"
        assert raw_db_cfg["webhook_token"] == "wh-real-token-1234"
        assert raw_db_cfg["max_reply_chars"] == 55

        # Explicit clear_* flags wipe stored secrets
        cleared = client.put(
            "/api/settings",
            json={
                "clear_bailian_api_key": True,
                "clear_oss_access_key_secret": True,
                "clear_webhook_token": True,
            },
        ).json()
        assert cleared["has_api_key"] is False
        assert cleared["has_oss_secret"] is False
        assert cleared["has_webhook_token"] is False

        # Generate webhook token endpoint returns one-time plaintext token
        gen = client.post("/api/settings/generate-webhook-token").json()
        assert gen["ok"] is True
        assert gen["webhook_token"].startswith("lk_")
        assert gen["has_webhook_token"] is True
        assert client.get("/api/settings").json()["webhook_token"] == ""


def test_fastapi_full_endpoints_products_voices_ocr_and_windows_delete(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    studio_api,
) -> None:
    app = studio_api.create_app(db_path=tmp_path / "api.db", auto_start_livekit=False)
    with TestClient(app) as client:
        overlay = client.get("/overlay")
        assert overlay.status_code == 200
        assert "text/html" in overlay.headers["content-type"]
        assert "直播实时字幕屏" in overlay.text

        meta = client.get("/api/meta").json()
        assert len(meta["models"]) >= 3
        assert len(meta["voices"]) >= 5
        assert len(meta["vc_models"]) >= 1

        sys_check = client.get("/api/system/check").json()
        assert sys_check["ok"] is True
        assert "audio_tools" in sys_check and "any_transcoder" in sys_check["audio_tools"]

        # Webhook token & 422 payload length validation
        client.put("/api/settings", json={"max_reply_chars": 50, "webhook_token": "sec123"})
        assert client.post("/api/webhook/event", json={"type": "comment", "nickname": "A", "content": "多少钱"}).status_code == 401
        too_long = client.post(
            "/api/webhook/event",
            headers={"X-Webhook-Token": "sec123"},
            json={"type": "comment", "nickname": "A", "content": "x" * 305},
        )
        assert too_long.status_code == 422

        ok = client.post(
            "/api/webhook/event",
            headers={"X-Webhook-Token": "sec123"},
            json={"type": "comment", "nickname": "A", "content": "多少钱"},
        )
        assert ok.status_code == 200
        assert ok.json()["status"] == "ok"

        # Synthesize demo audio (no API key -> chime demo mode) & auto-added to active group
        synth = client.post(
            "/api/audios/synthesize",
            json={"name": "开场白", "text": "欢迎来到直播间，今天福利多多！", "add_to_active_group": True},
        )
        assert synth.status_code == 200
        audio = synth.json()
        assert audio["name"] == "开场白"
        assert audio["duration_ms"] >= 1000
        groups = client.get("/api/audio-groups").json()
        assert audio["id"] in groups[0]["audio_ids"]

        # Products CRUD + immediate trigger (with and without linked audio group)
        p1 = client.post(
            "/api/products",
            json={"position": 1, "title": "鲜炖燕窝礼盒", "price_text": "¥199", "audio_group_id": groups[0]["id"], "enabled": True},
        ).json()
        assert p1["position"] == 1
        assert p1["title"] == "鲜炖燕窝礼盒"

        p1_upd = client.put(
            f"/api/products/{p1['id']}",
            json={"position": 2, "title": "鲜炖燕窝升级装", "price_text": "¥219", "audio_group_id": 0, "enabled": True},
        ).json()
        assert p1_upd["position"] == 2
        assert len(client.get("/api/products").json()) == 1

        trig = client.post(f"/api/products/{p1['id']}/trigger").json()
        assert trig["ok"] is True
        assert trig["task"]["kind"] == "product"
        assert trig["task"]["product"]["position"] == 2
        assert trig["task"]["product"]["title"] == "鲜炖燕窝升级装"
        assert trig["task"]["product"]["price_text"] == "¥219"

        assert client.delete(f"/api/products/{p1['id']}").status_code == 200
        assert client.get("/api/products").json() == []

        # Cloned voice routes (create -> list -> select as default -> preview -> delete & fallback)
        async def _fake_enroll(
            self: BailianClient,
            *,
            sample_wav: Path,
            display_name: str,
            settings: dict[str, Any],
            target_model: str | None = None,
            oss_url: str = "",
        ) -> dict[str, Any]:
            return {
                "provider_voice_id": "qwen-vc-mock-888",
                "prefix": "vmock01",
                "target_model": target_model or "qwen3-tts-vc-2026-01-22",
                "region": "cn-beijing",
                "sample_url": "",
                "duration_ms": 5000,
                "transport": "data_uri",
            }

        monkeypatch.setattr(BailianClient, "enroll_cloned_voice", _fake_enroll)
        sample_upload = tmp_path / "upload_sample.wav"
        write_demo_tone_wav(sample_upload, duration_ms=5000)

        with sample_upload.open("rb") as f:
            cv_resp = client.post(
                "/api/voices/cloned",
                files={"file": ("sample.wav", f, "audio/wav")},
                data={"name": "主播原声"},
            )
        assert cv_resp.status_code == 200
        cv = cv_resp.json()
        assert cv["voice_spec"] == f"cloned:{cv['id']}"
        assert cv["transport"] == "data_uri"
        assert len(client.get("/api/voices/cloned").json()) == 1

        # Select cloned voice globally & preview it (demo mode chime)
        client.put("/api/settings", json={"tts_voice_type": "cloned", "tts_cloned_voice_id": cv["id"]})
        prev_resp = client.post(f"/api/voices/cloned/{cv['id']}/preview", json={"text": "试听一下克隆音色"})
        assert prev_resp.status_code == 200
        assert prev_resp.json()["audio_url"].startswith("/media/cache/")

        # Deleting active cloned voice must cleanly fall back to builtin
        assert client.delete(f"/api/voices/cloned/{cv['id']}").status_code == 200
        after_del_cfg = client.get("/api/settings").json()
        assert after_del_cfg["tts_voice_type"] == "builtin"
        assert after_del_cfg["tts_cloned_voice_id"] == 0

        # OCR config & status routes (multi-monitor negative coordinates + invalid rejection)
        st_ocr = client.get("/api/ocr/status").json()
        assert st_ocr["running"] is False
        assert "last_elapsed_ms" in st_ocr
        upd_ocr = client.put(
            "/api/ocr/config",
            json={"monitor": 2, "left": -1280, "top": -200, "width": 380, "height": 420, "interval_ms": 1000},
        )
        assert upd_ocr.status_code == 200
        assert upd_ocr.json()["config"]["left"] == -1280
        assert client.put("/api/ocr/config", json={"width": 5}).status_code == 400

        # Windows PermissionError (WinError 32) deletion protection
        original_unlink = Path.unlink

        def _locked_unlink(self: Path, missing_ok: bool = False) -> None:
            if self.name == Path(audio["file_path"]).name:
                raise PermissionError(32, "The process cannot access the file because it is being used")
            original_unlink(self, missing_ok=missing_ok)

        monkeypatch.setattr(Path, "unlink", _locked_unlink)
        del_locked = client.delete(f"/api/audios/{audio['id']}")
        assert del_locked.status_code == 200
        assert del_locked.json() == {"ok": True, "file_deleted": False}

        # Human takeover & LiveKit token minting
        tk = client.post("/api/engine/takeover", json={"active": True}).json()
        assert tk["human_takeover"] is True
        tk2 = client.post("/api/engine/takeover", json={"active": False}).json()
        assert tk2["human_takeover"] is False

        response = client.post("/api/livekit/token", json={"role": "operator"})
        assert sys_check["livekit"]["mode"] == "web_audio_fallback"
        if LiveKitBridge.sdk_available:
            assert response.status_code == 200
            assert response.json()["token"]
            assert response.json()["room"] == "douyin-voice-live"
        else:
            assert response.status_code == 503
            assert "LiveKit SDK" in response.json()["detail"]
            assert "token" not in response.json()



def test_voice_resync_and_natural_rhythm_settings(tmp_path: Path, studio_api) -> None:
    app = studio_api.create_app(db_path=tmp_path / "resync.db", auto_start_livekit=False)
    with TestClient(app) as client:
        # Synthesize audio with Serena while global default is Cherry
        synth = client.post(
            "/api/audios/synthesize",
            json={
                "name": "测试开场语",
                "text": "欢迎来到企来客科技直播间，专注实体企业AI数字化。",
                "voice": "builtin:Serena",
                "add_to_active_group": True,
            },
        )
        assert synth.status_code == 200
        audio = synth.json()
        assert audio["voice_name"] == "Serena"
        assert audio["matches_active_voice"] is False

        # Switch global voice to Chelsie and verify mismatch detection
        client.put(
            "/api/settings",
            json={
                "tts_voice_type": "builtin",
                "tts_voice": "Chelsie",
                "reply_interrupt_mode": "natural_pause",
                "reply_pause_ms_min": 500,
                "reply_pause_ms_max": 900,
                "natural_rhythm_enabled": True,
            },
        )
        cfg = client.get("/api/settings").json()
        assert cfg["reply_interrupt_mode"] == "natural_pause"
        assert cfg["reply_pause_ms_min"] == 500
        assert cfg["natural_rhythm_enabled"] is True

        # One-click resynthesize all mismatched audios
        resync = client.post("/api/audios/resynthesize-all", json={"force": False})
        assert resync.status_code == 200
        data = resync.json()
        assert data["ok"] is True
        assert data["target_voice"] == "Chelsie"
        assert data["updated_count"] == 1

        # Audio ID and active group binding remain intact, now matching active voice
        audios_after = client.get("/api/audios").json()
        assert len(audios_after) == 1
        assert audios_after[0]["id"] == audio["id"]
        assert audios_after[0]["voice_name"] == "Chelsie"
        assert audios_after[0]["matches_active_voice"] is True
        groups = client.get("/api/audio-groups").json()
        assert audio["id"] in groups[0]["audio_ids"]


def test_livekit_soft_yield_at_breath_pause(tmp_path: Path) -> None:
    """Verify soft_yield waits for a natural silence valley rather than cutting mid-word immediately."""
    wav_path = tmp_path / "speech_with_pause.wav"
    sr = 48000
    # 0.6s tone + 0.2s silence breath + 3.0s tone (total 3.8s > 2.4s tail threshold)
    t1 = np.linspace(0, 0.6, int(sr * 0.6), endpoint=False)
    part1 = (np.sin(2 * np.pi * 440 * t1) * 8000).astype(np.int16)
    pause = np.zeros(int(sr * 0.2), dtype=np.int16)
    t2 = np.linspace(0, 3.0, int(sr * 3.0), endpoint=False)
    part2 = (np.sin(2 * np.pi * 440 * t2) * 8000).astype(np.int16)
    pcm = np.concatenate([part1, pause, part2])
    with wave.open(str(wav_path), "wb") as wf:
        wf.setnchannels(1)
        wf.setsampwidth(2)
        wf.setframerate(sr)
        wf.writeframes(pcm.tobytes())

    lk = LiveKitBridge()
    stop_ev = asyncio.Event()
    soft_ev = asyncio.Event()

    async def _run() -> tuple[bool, float]:
        soft_ev.set()
        t0 = asyncio.get_running_loop().time()
        done = await lk.play_wav(wav_path, stop_ev, soft_yield_event=soft_ev, natural_rhythm=False)
        elapsed = asyncio.get_running_loop().time() - t0
        return done, elapsed

    completed, elapsed = asyncio.run(_run())
    assert completed is False
    # Should wait past first speech segment (~0.6s) + breath (~0.08s) + fade (~0.16s), well before full 3.8s!
    assert 0.5 <= elapsed <= 1.8
