"""Local FFmpeg renderer. All inputs are tenant-authorized files, never remote URLs."""
from dataclasses import dataclass
from decimal import Decimal
import json
from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory

from PIL import Image, ImageDraw

from .media_tools import resolve_binary


FPS = 25
_READ_FLAGS = [
    "-protocol_whitelist", "file,pipe",
    "-format_whitelist", "mov,matroska,webm,avi,mpeg,mpegts,flv,ogg,wav,mp3,aac,flac,"
    "image2,image2pipe,png_pipe,jpeg_pipe,webp_pipe,bmp_pipe,gif",
]
_ENCODE = [
    "-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "veryfast", "-threads", "3",
    "-crf", "20", "-movflags", "+faststart",
]


def probe(path: Path) -> tuple[set[str], int]:
    if not path.is_file():
        return set(), 0
    path = path.resolve()
    executable = resolve_binary("ffprobe")
    if not executable:
        return _probe_ffmpeg(path)
    try:
        result = subprocess.run([
            executable, "-v", "error", *_READ_FLAGS, "-show_entries",
            "stream=codec_type,duration,width,height:format=duration", "-of", "json", str(path)
        ], capture_output=True, timeout=15)
    except FileNotFoundError:
        return _probe_ffmpeg(path)
    if result.returncode:
        return set(), 0
    info = json.loads(result.stdout)
    # FFprobe may infer a video stream from a suffix alone. Looping a zero-size still
    # produces no frames, so use the same bounded placeholder path as for empty inputs.
    streams = [s for s in info.get("streams", []) if s.get("codec_type") != "video"
               or (s.get("width", 0) > 0 and s.get("height", 0) > 0)]
    length = next((s["duration"] for s in streams
                   if s["codec_type"] == "video" and s.get("duration")), None)
    length = length or info.get("format", {}).get("duration") or "0"
    return {s["codec_type"] for s in streams}, int(Decimal(length) * 1000)


def _probe_ffmpeg(path: Path) -> tuple[set[str], int]:
    # No output is requested: FFmpeg reports input metadata on stderr and exits with 1.
    result = subprocess.run([
        resolve_binary("ffmpeg"), "-nostdin", "-hide_banner", *_READ_FLAGS, "-i", str(path),
    ], capture_output=True, timeout=15)
    diagnostic = result.stderr.decode("utf-8", errors="replace")
    streams = set()
    for kind, description in re.findall(
        r"^\s*Stream #\d+:\d+[^\r\n]*?: (Video|Audio): ([^\r\n]*)", diagnostic, re.M
    ):
        if kind == "Audio":
            streams.add("audio")
        else:
            size = re.search(r"(?:^|,\s*)(\d+)x(\d+)(?=[\s,\[]|$)", description)
            if size and int(size[1]) > 0 and int(size[2]) > 0:
                streams.add("video")
    duration = re.search(r"^\s*Duration: (\d+):(\d{2}):(\d{2}(?:\.\d+)?)", diagnostic, re.M)
    length = (int(duration[1]) * 3600 + int(duration[2]) * 60 + Decimal(duration[3])) if duration else 0
    return streams, int(length * 1000)


@dataclass(frozen=True)
class Clip:
    path: Path
    media_type: str
    start_ms: int
    duration_ms: int
    streams: set[str] | None = None

    def __post_init__(self):
        # A duration below the output time base can round to zero and leave tpad untrimmed.
        if self.duration_ms * FPS < 1000:
            raise ValueError(f"每段素材时长至少为一帧（{1000 // FPS} 毫秒）")

    @classmethod
    def prepare(cls, path, request):
        streams, length = probe(path)
        if request.media_type == "image":
            return cls(path, "image", 0, request.display_ms or 3000, streams)
        start = request.start_ms or 0
        end = request.end_ms or length or start + 3000
        if length > start:
            end = min(end, length)
        if end <= start or (length and start >= length):
            raise ValueError("视频裁切起止时间无效或超过片长")
        return cls(path, "video", start, end - start, streams)


def _ffmpeg(args: list[str], output: Path) -> bytes:
    subprocess.run(
        [resolve_binary("ffmpeg"), "-nostdin", "-hide_banner", "-loglevel", "error", *args, str(output)],
        check=True, timeout=180, capture_output=True,
    )
    return output.read_bytes()


def join_generated_videos(parts: list[bytes], duration_sec: int) -> bytes:
    """Normalize generated segments and trim to the requested 1–60 second duration."""
    if not parts or not 1 <= duration_sec <= 60:
        raise ValueError("无效的生成片段或时长")
    with TemporaryDirectory() as folder:
        root = Path(folder)
        normalized = []
        for index, content in enumerate(parts):
            source = root / f"source{index}.mp4"
            source.write_bytes(content)
            streams, length = probe(source)
            if "video" not in streams or length <= 0:
                raise ValueError("生成片段不是可播放视频")
            segment = root / f"segment{index}.mp4"
            # Normalize timestamps and encoding so concat also works across provider outputs.
            args = [*_READ_FLAGS, "-i", str(source)]
            if "audio" not in streams:
                args += ["-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo"]
            args += ["-map", "0:v:0", "-map", "0:a:0" if "audio" in streams else "1:a:0",
                     "-vf", f"fps={FPS},setsar=1,setpts=PTS-STARTPTS",
                     "-af", "aresample=48000,asetpts=PTS-STARTPTS,apad",
                     "-c:a", "aac", "-ar", "48000", "-ac", "2", "-t", str(length / 1000), *_ENCODE]
            _ffmpeg(args, segment)
            normalized.append(segment)
        listing = root / "segments.txt"
        listing.write_text("\n".join(f"file '{path.name}'" for path in normalized), encoding="utf-8")
        return _ffmpeg(["-f", "concat", "-safe", "1", "-i", str(listing),
                        "-t", str(duration_sec), "-c:a", "aac", *_ENCODE], root / "result.mp4")


# Base frequency, harmony and pulse rate in Hz. Only constants enter the filter graph.
_MUSIC = {
    "upbeat": (293.66, 440, 2),
    "warm": (196, 246.94, 1.25),
    "cinematic": (110, 164.81, 0.625),
}
_SUBTITLES = {
    "modern": ("#162D2A", "#FFF9EA", "#BCED80"),
    "warm": ("#532A25", "#FFF3DF", "#FFA977"),
    "tech_blue": ("#0D2141", "#F1F7FF", "#6ADDF6"),
}


def _music(style: str, duration_ms: int) -> str:
    root, harmony, pulse = _MUSIC[style]
    seconds = duration_ms / 1000
    fade = min(0.12, seconds / 3)
    # A soft, pulsing two-tone bed with short fades to avoid clicks at either edge.
    return (f"aevalsrc=(0.045*sin(2*PI*{root}*t)+0.025*sin(2*PI*{harmony}*t))"
            f"*(0.65+0.35*cos(2*PI*{pulse}*t)):s=48000:d={seconds},"
            f"afade=t=in:d={fade},afade=t=out:st={seconds - fade}:d={fade}[music]")


def _subtitle(path: Path, title: str, preset: str, width: int, height: int):
    from .matrix_provider import font

    background, ink, accent = _SUBTITLES[preset]
    unit = min(width, height) // 24
    face = font(unit)
    label = " ".join(title.split())
    while label and face.getlength(label) > width * 0.8:
        label = label[:-2] + "…"
    bar = Image.new("RGBA", (int(face.getlength(label)) + 2 * unit, 2 * unit))
    draw = ImageDraw.Draw(bar)
    draw.rounded_rectangle((0, 0, bar.width - 1, bar.height - 1), unit // 4, fill=background)
    draw.rounded_rectangle((unit // 2, unit // 2, 2 * unit // 3, 3 * unit // 2), unit // 12, fill=accent)
    draw.text((unit, unit), label, font=face, anchor="lm", fill=ink)
    bar.save(path)


def render(clips: list[Clip], aspect_ratio: str, bgm: Path | None, bgm_style: str = "none",
           subtitle_preset: str | None = None, title: str = "") -> bytes:
    """Trim, fit and pad to a common canvas, preserving source sound and mixing optional BGM."""
    w, h = {"9:16": (720, 1280), "16:9": (1280, 720), "1:1": (960, 960)}[aspect_ratio]
    inputs, filters, labels = [], [], []
    for i, clip in enumerate(clips):
        types = probe(clip.path)[0] if clip.streams is None else clip.streams
        duration = str(Decimal(clip.duration_ms) / 1000)
        if "video" not in types:
            # Fixtures without decodable frames use a local test pattern of the requested length.
            inputs += ["-f", "lavfi", "-i", f"testsrc2=size={w}x{h}:rate={FPS}:duration={duration}"]
        else:
            inputs += _READ_FLAGS + ["-threads", "2"]
            if clip.media_type == "image":
                inputs += ["-loop", "1", "-framerate", str(FPS)]
            elif clip.start_ms:
                inputs += ["-ss", str(Decimal(clip.start_ms) / 1000)]
            inputs += ["-t", duration, "-i", str(clip.path)]
        filters.append(
            f"[{i}:v:0]setpts=PTS-STARTPTS,scale={w}:{h}:force_original_aspect_ratio=decrease:"
            f"force_divisible_by=2,pad={w}:{h}:(ow-iw)/2:(oh-ih)/2,setsar=1,fps={FPS},"
            f"format=yuv420p,tpad=stop_mode=clone:stop_duration=1,trim=duration={duration}[v{i}]"
        )
        audio = (f"[{i}:a:0]aresample=48000,aformat=channel_layouts=stereo,apad"
                 if {"video", "audio"} <= types else "anullsrc=r=48000:cl=stereo")
        filters.append(f"{audio},atrim=duration={duration},asetpts=PTS-STARTPTS[a{i}]")
        labels.append(f"[v{i}][a{i}]")
    filters.append("".join(labels) + f"concat=n={len(clips)}:v=1:a=1[video][audio]")
    tracks = ["[audio]"]
    next_input = len(clips)
    if bgm and "audio" in probe(bgm)[0]:
        inputs += [*_READ_FLAGS, "-stream_loop", "-1", "-i", str(bgm)]
        filters.append(f"[{next_input}:a:0]aresample=48000,volume=0.25[bgm]")
        next_input += 1
        tracks.append("[bgm]")
    if bgm_style != "none":
        filters.append(_music(bgm_style, sum(clip.duration_ms for clip in clips)))
        tracks.append("[music]")
    track = "[audio]"
    if len(tracks) > 1:
        filters.append("".join(tracks) + f"amix=inputs={len(tracks)}:duration=first:normalize=0[mixed]")
        track = "[mixed]"
    with TemporaryDirectory() as folder:
        video = "[video]"
        if subtitle_preset:
            # The title is only drawn by Pillow. No user text is parsed as an FFmpeg expression.
            overlay = Path(folder, "subtitle.png")
            _subtitle(overlay, title, subtitle_preset, w, h)
            inputs += [*_READ_FLAGS, "-i", str(overlay)]
            filters.append(f"[video][{next_input}:v]overlay=x=(W-w)/2:y=H-h-H/12[titled]")
            video = "[titled]"
        return _ffmpeg([
            *inputs, "-filter_complex_threads", "3", "-filter_complex", ";".join(filters),
            "-map", video, "-map", track, *_ENCODE, "-c:a", "aac", "-b:a", "160k",
        ], Path(folder) / "result.mp4")
