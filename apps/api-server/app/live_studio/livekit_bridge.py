from __future__ import annotations

import asyncio
import json
import logging
import random
import time
from pathlib import Path
from typing import Any

import numpy as np
try:
    from livekit import api as lk_api
    from livekit import rtc
except (ImportError, OSError):
    # Web audio and local PCM timing do not require the optional WebRTC SDK.
    lk_api = rtc = None

from .audio_utils import iter_wav_pcm_frames
from .config import (
    CHANNELS,
    FRAME_DURATION_MS,
    LIVEKIT_API_KEY,
    LIVEKIT_API_SECRET,
    LIVEKIT_PUBLIC_URL,
    LIVEKIT_ROOM,
    LIVEKIT_URL,
    SAMPLE_RATE,
)
from .process_manager import _parse_livekit_host_port, is_port_listening

logger = logging.getLogger("livekit_bridge")


class LiveKitBridge:
    """Publishes AI broadcaster PCM audio track into a local/self-hosted LiveKit room."""

    sdk_available = lk_api is not None and rtc is not None
    sdk_hint = "未安装可用的 LiveKit SDK，已使用网页直出音频模式"

    def __init__(self) -> None:
        self.url = LIVEKIT_URL
        self.public_url = LIVEKIT_PUBLIC_URL
        self.api_key = LIVEKIT_API_KEY
        self.api_secret = LIVEKIT_API_SECRET
        self.room_name = LIVEKIT_ROOM

        self.room: rtc.Room | None = None
        self.audio_source: rtc.AudioSource | None = None
        self.audio_track: rtc.LocalAudioTrack | None = None
        self.connected: bool = False
        self.last_error: str = ""
        self._connect_lock = asyncio.Lock()

    def create_client_token(self, identity: str, name: str, can_publish: bool = True) -> dict[str, Any]:
        if not self.sdk_available:
            raise RuntimeError(self.sdk_hint)
        grants = lk_api.VideoGrants(
            room_join=True,
            room=self.room_name,
            can_publish=can_publish,
            can_subscribe=True,
            can_publish_data=True,
        )
        token = (
            lk_api.AccessToken(self.api_key, self.api_secret)
            .with_identity(identity)
            .with_name(name)
            .with_grants(grants)
            .to_jwt()
        )
        return {
            "url": self.public_url,
            "room": self.room_name,
            "identity": identity,
            "token": token,
            "server_connected": self.connected,
        }

    async def connect(self) -> bool:
        if not self.sdk_available:
            self.last_error = self.sdk_hint
            return False
        async with self._connect_lock:
            if self.connected and self.room is not None:
                return True
            host, port = _parse_livekit_host_port(self.url)
            if host in ("127.0.0.1", "localhost", "::1"):
                listening = await asyncio.to_thread(is_port_listening, host, port, 0.15)
                if not listening:
                    self.connected = False
                    self.last_error = f"本地 LiveKit Server ({host}:{port}) 未启动，已自动使用网页直出音频模式"
                    return False
            try:
                room = rtc.Room()

                @room.on("disconnected")
                def _on_disconnected(*_args: Any) -> None:
                    self.connected = False
                    logger.warning("LiveKit AI broadcaster disconnected")

                token = (
                    lk_api.AccessToken(self.api_key, self.api_secret)
                    .with_identity("ai-broadcaster")
                    .with_name("AI 语音主播")
                    .with_grants(
                        lk_api.VideoGrants(
                            room_join=True,
                            room=self.room_name,
                            can_publish=True,
                            can_subscribe=True,
                            can_publish_data=True,
                        )
                    )
                    .to_jwt()
                )
                await asyncio.wait_for(room.connect(self.url, token), timeout=5.0)
                source = rtc.AudioSource(SAMPLE_RATE, CHANNELS)
                track = rtc.LocalAudioTrack.create_audio_track("ai-voice", source)
                opts = rtc.TrackPublishOptions(source=rtc.TrackSource.SOURCE_MICROPHONE)
                await room.local_participant.publish_track(track, opts)

                self.room = room
                self.audio_source = source
                self.audio_track = track
                self.connected = True
                self.last_error = ""
                logger.info("Connected to LiveKit room=%s at %s", self.room_name, self.url)
                return True
            except Exception as exc:
                self.connected = False
                self.last_error = str(exc)
                logger.warning("LiveKit unavailable (%s), falling back to Web audio preview mode", exc)
                return False

    async def disconnect(self) -> None:
        async with self._connect_lock:
            if self.room is not None:
                try:
                    await self.room.disconnect()
                except Exception:
                    pass
            self.room = None
            self.audio_source = None
            self.audio_track = None
            self.connected = False

    async def publish_data(self, payload: dict[str, Any], topic: str = "studio") -> None:
        if not self.connected or self.room is None:
            return
        try:
            raw = json.dumps(payload, ensure_ascii=False).encode("utf-8")
            await self.room.local_participant.publish_data(raw, reliable=True, topic=topic)
        except Exception:
            pass

    @staticmethod
    def _frame_rms(pcm_bytes: bytes) -> float:
        if not pcm_bytes:
            return 0.0
        arr = np.frombuffer(pcm_bytes, dtype=np.int16).astype(np.float32)
        if arr.size == 0:
            return 0.0
        return float(np.sqrt(np.mean(arr * arr)))

    @staticmethod
    def _scale_pcm(pcm_bytes: bytes, gain: float) -> bytes:
        arr = np.frombuffer(pcm_bytes, dtype=np.int16).astype(np.float32) * gain
        return np.clip(arr, -32768, 32767).astype(np.int16).tobytes()

    async def _push_frame(self, pcm_bytes: bytes, rate: int, channels: int, samples_per_frame: int) -> None:
        if not self.connected or self.audio_source is None:
            return
        try:
            frame = rtc.AudioFrame(pcm_bytes, rate, channels, samples_per_frame)
            await self.audio_source.capture_frame(frame)
        except Exception as exc:
            logger.warning("LiveKit capture_frame error: %s", exc)
            self.connected = False
            self.last_error = str(exc)

    async def play_wav(
        self,
        wav_path: Path,
        stop_event: asyncio.Event,
        *,
        soft_yield_event: asyncio.Event | None = None,
        natural_rhythm: bool = False,
        rhythm_pause_chance: float = 0.55,
    ) -> bool:
        """
        Stream WAV audio frames into LiveKit AudioSource in real time.
        Supports:
          - `stop_event`: immediate stop with 40ms smooth micro-fade-out (for P0 human takeover / skip / pause).
          - `soft_yield_event`: graceful yield at natural breath/silence pause with 160ms fade-out
            (or lets short tails <= 2.4s finish completely) so comment replies never cut mid-word.
          - `natural_rhythm`: dynamically injects subtle randomized breathing pauses (140~380ms)
            at detected internal clause silence valleys so loops sound human rather than robotic.
        Returns True if played completely, False if interrupted/yielded early.
        """
        if not wav_path.exists():
            return True

        frames = list(iter_wav_pcm_frames(wav_path, FRAME_DURATION_MS))
        if not frames:
            return True

        total_frames = len(frames)
        frame_sec = FRAME_DURATION_MS / 1000.0
        start_time = time.monotonic()
        emitted_frames = 0

        # State for graceful soft-yield (Wait for natural breath pause before handing off to reply)
        soft_yield_started_at: float | None = None
        fading_frames_left: int = 0
        fade_total_frames: int = 0

        # State for dynamic natural clause pause injection
        quiet_run = 0
        had_speech_before_quiet = False
        last_pause_injected_at = 0.0
        pause_cooldown_sec = 2.2
        quiet_rms_threshold = 280.0
        yield_rms_threshold = 340.0

        async def _pace_wait() -> bool:
            nonlocal emitted_frames
            emitted_frames += 1
            target_t = start_time + emitted_frames * frame_sec
            sleep_for = target_t - time.monotonic()
            if sleep_for > 0:
                try:
                    await asyncio.wait_for(stop_event.wait(), timeout=sleep_for)
                    return False
                except asyncio.TimeoutError:
                    pass
            return not stop_event.is_set()

        idx = 0
        while idx < total_frames:
            pcm_bytes, rate, channels, samples_per_frame = frames[idx]
            silence_bytes = b"\x00" * len(pcm_bytes)

            # Hard stop (P0 human takeover / manual skip / pause): fast 40ms de-click fade-out
            if stop_event.is_set():
                for step in range(2):
                    gain = max(0.0, 1.0 - (step + 1) / 2.0)
                    fade_pcm = self._scale_pcm(pcm_bytes, gain) if idx + step < total_frames else silence_bytes
                    await self._push_frame(fade_pcm, rate, channels, samples_per_frame)
                await self._push_frame(silence_bytes, rate, channels, samples_per_frame)
                return False

            rms = self._frame_rms(pcm_bytes)
            is_quiet = rms < quiet_rms_threshold
            remaining_sec = (total_frames - idx) * frame_sec

            # Check graceful soft-yield trigger (when an audience comment arrives during P3 script)
            if soft_yield_event is not None and soft_yield_event.is_set() and fading_frames_left == 0:
                if soft_yield_started_at is None:
                    soft_yield_started_at = time.monotonic()
                elapsed_wait = time.monotonic() - soft_yield_started_at

                # If clip is almost done (<= 2.4s left), let this sentence finish naturally!
                if remaining_sec > 2.4:
                    at_breath_pause = (
                        elapsed_wait >= 0.35
                        and rms < yield_rms_threshold
                        and quiet_run >= 4  # >= 80ms quiet breath valley
                    )
                    timed_out = elapsed_wait >= 3.2
                    if at_breath_pause or timed_out:
                        fade_total_frames = 8  # 160ms silky fade-out
                        fading_frames_left = fade_total_frames

            # Apply smooth fade-out if soft-yielding
            if fading_frames_left > 0:
                gain = fading_frames_left / float(max(1, fade_total_frames))
                await self._push_frame(self._scale_pcm(pcm_bytes, gain), rate, channels, samples_per_frame)
                fading_frames_left -= 1
                if not await _pace_wait():
                    return False
                if fading_frames_left == 0:
                    await self._push_frame(silence_bytes, rate, channels, samples_per_frame)
                    return False
                idx += 1
                continue

            # Dynamic natural breathing pause jitter at internal clause boundaries
            if natural_rhythm and (soft_yield_event is None or not soft_yield_event.is_set()):
                if is_quiet:
                    quiet_run += 1
                else:
                    # Speech is resuming right after a natural internal pause (120ms ~ 460ms)
                    elapsed_since_last = time.monotonic() - last_pause_injected_at
                    if (
                        had_speech_before_quiet
                        and 6 <= quiet_run <= 23
                        and remaining_sec > 1.2
                        and elapsed_since_last >= pause_cooldown_sec
                        and random.random() < max(0.0, min(1.0, rhythm_pause_chance))
                    ):
                        extra_frames = random.randint(7, 19)  # 140ms ~ 380ms natural breathing pause
                        last_pause_injected_at = time.monotonic()
                        for _ in range(extra_frames):
                            if stop_event.is_set():
                                await self._push_frame(silence_bytes, rate, channels, samples_per_frame)
                                return False
                            if soft_yield_event is not None and soft_yield_event.is_set():
                                # Perfect natural breath point to hand over to reply immediately!
                                await self._push_frame(silence_bytes, rate, channels, samples_per_frame)
                                return False
                            await self._push_frame(silence_bytes, rate, channels, samples_per_frame)
                            if not await _pace_wait():
                                return False
                    quiet_run = 0
                    had_speech_before_quiet = True
            else:
                if rms < yield_rms_threshold:
                    quiet_run += 1
                else:
                    quiet_run = 0
                    had_speech_before_quiet = True

            await self._push_frame(pcm_bytes, rate, channels, samples_per_frame)
            if not await _pace_wait():
                return False
            idx += 1

        return True

    def status(self) -> dict[str, Any]:
        return {
            "connected": self.connected,
            "sdk_available": self.sdk_available,
            "url": self.public_url,
            "room": self.room_name,
            "last_error": self.last_error,
        }
