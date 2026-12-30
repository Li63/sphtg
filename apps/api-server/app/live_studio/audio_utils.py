from __future__ import annotations

import asyncio
import base64
import shutil
import subprocess
import uuid
import wave
from pathlib import Path
from typing import Any, Iterator

import numpy as np

from .config import CHANNELS, FRAME_DURATION_MS, SAMPLE_RATE

CLONE_MIN_DURATION_MS = 3_000
CLONE_MAX_DURATION_MS = 60_000
CLONE_MAX_FILE_BYTES = 10 * 1024 * 1024  # 10 MB


def _get_imageio_ffmpeg_exe() -> str | None:
    try:
        import imageio_ffmpeg  # type: ignore[import-untyped]

        exe = imageio_ffmpeg.get_ffmpeg_exe()
        if exe and Path(exe).exists():
            return str(exe)
    except Exception:
        return None
    return None


def detect_audio_tools() -> dict[str, Any]:
    """Detect available cross-platform audio transcoding backends."""
    imageio_exe = _get_imageio_ffmpeg_exe()
    sys_ffmpeg = shutil.which("ffmpeg")
    afconvert = shutil.which("afconvert")
    return {
        "pure_python_wav": True,
        "imageio_ffmpeg": imageio_exe or "",
        "system_ffmpeg": sys_ffmpeg or "",
        "afconvert": afconvert or "",
        "any_transcoder": bool(imageio_exe or sys_ffmpeg or afconvert),
    }


def _is_standard_pcm16_wav(src_path: Path) -> bool:
    try:
        with wave.open(str(src_path), "rb") as wf:
            return wf.getsampwidth() == 2 and wf.getcomptype() == "NONE" and wf.getframerate() > 0
    except Exception:
        return False


def _run_ffmpeg(ffmpeg_exe: str, src_path: Path, tmp_dst: Path) -> bool:
    proc = subprocess.run(
        [
            ffmpeg_exe,
            "-nostdin",
            "-y",
            "-protocol_whitelist", "file,pipe",
            "-format_whitelist", "mov,matroska,webm,ogg,wav,mp3,aac,flac,avi,mpeg,mpegts,flv,amr,aiff",
            "-i",
            str(src_path),
            "-ar",
            str(SAMPLE_RATE),
            "-ac",
            str(CHANNELS),
            "-sample_fmt",
            "s16",
            str(tmp_dst),
        ],
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        timeout=60,
    )
    return proc.returncode == 0 and tmp_dst.exists() and tmp_dst.stat().st_size > 44


def convert_to_standard_wav(src_path: Path, dst_path: Path) -> tuple[int, int]:
    """
    Convert any common audio file (wav/mp3/m4a/aac/ogg/webm) into 48kHz mono 16-bit PCM WAV.
    Cross-platform priority:
      1. Pure Python `wave` + `numpy` resampling when input is standard 16-bit PCM WAV
      2. Bundled `imageio-ffmpeg` binary (Windows/macOS/Linux zero-setup)
      3. System `ffmpeg` in PATH
      4. macOS native `afconvert`
    Returns (duration_ms, file_size).
    """
    dst_path.parent.mkdir(parents=True, exist_ok=True)
    tmp_dst = dst_path.parent / f".{dst_path.stem}.{uuid.uuid4().hex[:10]}.tmp.wav"

    try:
        converted = False

        # 1. Pure Python fast path for standard 16-bit PCM WAV
        if _is_standard_pcm16_wav(src_path):
            try:
                _resample_wav_pure_python(src_path, tmp_dst)
                converted = tmp_dst.exists() and tmp_dst.stat().st_size > 44
            except Exception:
                converted = False

        # 2. imageio-ffmpeg bundled binary
        if not converted:
            imageio_exe = _get_imageio_ffmpeg_exe()
            if imageio_exe:
                try:
                    converted = _run_ffmpeg(imageio_exe, src_path, tmp_dst)
                except Exception:
                    converted = False

        # 3. System ffmpeg
        if not converted:
            sys_ffmpeg = shutil.which("ffmpeg")
            if sys_ffmpeg:
                try:
                    converted = _run_ffmpeg(sys_ffmpeg, src_path, tmp_dst)
                except Exception:
                    converted = False

        # 4. macOS native afconvert fallback
        if not converted:
            afconvert_exe = shutil.which("afconvert")
            if afconvert_exe:
                try:
                    proc = subprocess.run(
                        [
                            afconvert_exe,
                            "-f",
                            "WAVE",
                            "-d",
                            f"LEI16@{SAMPLE_RATE}",
                            "-c",
                            str(CHANNELS),
                            str(src_path),
                            str(tmp_dst),
                        ],
                        capture_output=True,
                        text=True,
                        encoding="utf-8",
                        errors="replace",
                        timeout=60,
                    )
                    converted = proc.returncode == 0 and tmp_dst.exists() and tmp_dst.stat().st_size > 44
                except Exception:
                    converted = False

        if not converted:
            raise RuntimeError(
                f"无法转换音频格式: {src_path.name}（请上传标准 WAV/MP3/M4A，或确认 imageio-ffmpeg/ffmpeg 可用）"
            )

        tmp_dst.replace(dst_path)
        duration_ms = get_wav_duration_ms(dst_path)
        return duration_ms, dst_path.stat().st_size
    finally:
        tmp_dst.unlink(missing_ok=True)


async def async_convert_to_standard_wav(src_path: Path, dst_path: Path) -> tuple[int, int]:
    """Non-blocking async wrapper for audio conversion so 20ms LiveKit streaming is never stalled."""
    return await asyncio.to_thread(convert_to_standard_wav, src_path, dst_path)


def _resample_wav_pure_python(src_path: Path, dst_path: Path) -> None:
    with wave.open(str(src_path), "rb") as wf:
        n_channels = wf.getnchannels()
        sampwidth = wf.getsampwidth()
        framerate = wf.getframerate()
        raw = wf.readframes(wf.getnframes())

    if sampwidth != 2:
        raise RuntimeError(f"不支持的 WAV 位深: {sampwidth * 8}bit")

    samples = np.frombuffer(raw, dtype=np.int16).astype(np.float32)
    if n_channels > 1:
        samples = samples.reshape(-1, n_channels).mean(axis=1)

    if framerate != SAMPLE_RATE and len(samples) > 0:
        new_len = max(1, int(round(len(samples) * SAMPLE_RATE / framerate)))
        x_old = np.linspace(0.0, 1.0, num=len(samples), endpoint=False)
        x_new = np.linspace(0.0, 1.0, num=new_len, endpoint=False)
        samples = np.interp(x_new, x_old, samples)

    pcm16 = np.clip(samples, -32768, 32767).astype(np.int16)
    with wave.open(str(dst_path), "wb") as out:
        out.setnchannels(CHANNELS)
        out.setsampwidth(2)
        out.setframerate(SAMPLE_RATE)
        out.writeframes(pcm16.tobytes())


def get_wav_duration_ms(wav_path: Path) -> int:
    with wave.open(str(wav_path), "rb") as wf:
        frames = wf.getnframes()
        rate = wf.getframerate()
        if rate <= 0:
            return 0
        return int(round(frames * 1000 / rate))


def validate_clone_sample(wav_path: Path) -> tuple[int, int]:
    """
    Validate voice-cloning sample WAV according to Bailian requirements:
      - Duration between 3s and 60s
      - File size strictly under 10 MB
    Returns (duration_ms, file_size).
    """
    if not wav_path.exists():
        raise ValueError("声音样本文件不存在")
    file_size = wav_path.stat().st_size
    if file_size <= 44:
        raise ValueError("声音样本文件为空或损坏，请重新录制或上传")
    if file_size >= CLONE_MAX_FILE_BYTES:
        mb = file_size / (1024 * 1024)
        raise ValueError(f"声音样本文件过大（{mb:.1f} MB），百炼要求小于 10 MB")
    try:
        duration_ms = get_wav_duration_ms(wav_path)
    except Exception as exc:
        raise ValueError(f"无法读取样本 WAV 时长：{exc}") from exc

    if duration_ms < CLONE_MIN_DURATION_MS:
        raise ValueError(f"声音样本时长过短（{duration_ms / 1000:.1f} 秒），建议录制 10~20 秒清晰人声（最短 3 秒）")
    if duration_ms > CLONE_MAX_DURATION_MS:
        raise ValueError(f"声音样本时长过长（{duration_ms / 1000:.1f} 秒），请控制在 60 秒以内（建议 10~20 秒）")
    return duration_ms, file_size


def encode_wav_to_data_uri(wav_path: Path) -> str:
    """Encode a local WAV file into a Base64 Data URI for direct Bailian voice enrollment."""
    raw = wav_path.read_bytes()
    b64 = base64.b64encode(raw).decode("ascii")
    return f"data:audio/wav;base64,{b64}"


def iter_wav_pcm_frames(
    wav_path: Path,
    frame_ms: int = FRAME_DURATION_MS,
) -> Iterator[tuple[bytes, int, int, int]]:
    """
    Yield (pcm_bytes, sample_rate, channels, samples_per_channel) chunks padded to exact frame size.
    """
    with wave.open(str(wav_path), "rb") as wf:
        rate = wf.getframerate()
        channels = wf.getnchannels()
        sampwidth = wf.getsampwidth()
        samples_per_frame = int(rate * frame_ms / 1000)
        bytes_per_frame = samples_per_frame * channels * sampwidth

        while True:
            chunk = wf.readframes(samples_per_frame)
            if not chunk:
                break
            if len(chunk) < bytes_per_frame:
                chunk = chunk + b"\x00" * (bytes_per_frame - len(chunk))
            yield chunk, rate, channels, samples_per_frame


def write_demo_tone_wav(dst_path: Path, duration_ms: int = 1200, freq_hz: float = 523.25) -> tuple[int, int]:
    """Generate a gentle chime WAV for demo/test mode when no Bailian API key is configured."""
    dst_path.parent.mkdir(parents=True, exist_ok=True)
    n_samples = int(SAMPLE_RATE * duration_ms / 1000)
    t = np.linspace(0, duration_ms / 1000.0, n_samples, endpoint=False)
    # Soft 2-note chime envelope
    half = n_samples // 2
    tone = np.zeros(n_samples, dtype=np.float32)
    tone[:half] = np.sin(2 * np.pi * freq_hz * t[:half]) * np.exp(-3.0 * t[:half])
    tone[half:] = np.sin(2 * np.pi * (freq_hz * 1.25) * (t[half:] - t[half])) * np.exp(-3.5 * (t[half:] - t[half]))
    pcm16 = (tone * 0.25 * 32767).astype(np.int16)
    with wave.open(str(dst_path), "wb") as out:
        out.setnchannels(CHANNELS)
        out.setsampwidth(2)
        out.setframerate(SAMPLE_RATE)
        out.writeframes(pcm16.tobytes())
    return duration_ms, dst_path.stat().st_size
