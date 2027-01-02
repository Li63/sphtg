"""Resolve local media tools without requiring Windows PATH configuration."""
import shutil
from typing import Literal

import imageio_ffmpeg


def ffmpeg_bin() -> str:
    """Shared, platform-independent executable path for local media engines."""
    return resolve_binary("ffmpeg")


def resolve_binary(name: Literal["ffmpeg", "ffprobe"]) -> str | None:
    executable = shutil.which(name)
    if executable:
        return executable
    if name == "ffprobe":
        # imageio-ffmpeg ships FFmpeg only; callers can probe with its input diagnostics.
        return None
    try:
        return imageio_ffmpeg.get_ffmpeg_exe()
    except RuntimeError as exc:
        raise FileNotFoundError("FFmpeg is unavailable in PATH and imageio-ffmpeg") from exc
