"""Offline previews. Only local assets checked by the calling merchant route are accepted."""
from io import BytesIO
import os
from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory

from PIL import Image, ImageDraw, ImageOps

from . import providers
from .core import BusinessError, project_config
from .matrix_media import _ENCODE, _READ_FLAGS, _ffmpeg
from .matrix_provider import font


# Background, ink and accent for the three subtitle presets in the studio.
_PALETTES = {
    "modern": ("#162D2A", "#FFF9EA", "#BCED80"),
    "tech_blue": ("#0D2141", "#F1F7FF", "#6ADDF6"),
    "warm": ("#532A25", "#FFF3DF", "#FFA977"),
}


def demo_environment():
    return os.getenv("LAIKE_ENV", "dev").strip().lower() in {"dev", "development", "test", "local"}


def require_demo_inference():
    # A configured general-purpose key cannot make a local preview a real inference result.
    if not demo_environment():
        error = BusinessError(40001, "生产环境请先配置真实上游 AI 语音/视频推理服务")
        error.status = 503
        raise error


def voice_service(db, merchant, app_code):
    if demo_environment():
        return providers.MockLive(), "mock"
    config = project_config(db, merchant, app_code)
    key = (config.get("api_key") or "").strip()
    if os.getenv("LAIKE_OFFLINE") == "1" or not key or "*" in key:
        require_demo_inference()
    return providers.BailianLive(config), "bailian"


def voice(service, text, speed=1, volume=100, *, voice_spec="builtin:Cherry"):
    raw = service.tts(text, voice_spec)
    # Only the local provider needs a pitch adjustment for Ethan.
    demo = isinstance(service, providers.MockLive)
    pitch = 0.90 if demo and voice_spec == "builtin:Ethan" else 1.0
    if (pitch, speed, volume) != (1.0, 1, 100):
        filters = (f"asetrate={int(48000 * pitch)},aresample=48000,"
                   f"atempo={float(speed) / pitch},volume={float(volume) / 100}")
        with TemporaryDirectory() as folder:
            source = Path(folder, "source.wav")
            source.write_bytes(raw)
            try:
                raw = _ffmpeg(["-i", str(source), "-af", filters], Path(folder, "voice.wav"))
            except (OSError, subprocess.SubprocessError):
                if not demo:
                    raise
    return "本地配音.wav" if demo else "口播配音.wav", "audio", raw


def _png(image):
    stream = BytesIO()
    image.save(stream, "PNG")
    return "创作预览.png", "image", stream.getvalue()


def _photo(image, path):
    try:
        with Image.open(path, formats=("JPEG", "PNG", "WEBP", "GIF", "BMP")) as src:
            if src.width * src.height > 24_000_000:
                return False
            cut = ImageOps.fit(ImageOps.exif_transpose(src).convert("RGB"), (624, 624))
            image.paste(cut, (48, 320))
            return True
    except (OSError, ValueError, Image.DecompressionBombError):
        return False


def _lines(text, width, limit):
    clean = " ".join(text.split())
    if len(clean) > width * limit:
        clean = clean[:width * limit - 1] + "…"
    return "\n".join(clean[i:i + width] for i in range(0, len(clean), width))


def _card(title, text, subtitle, preset, refs, index, count):
    bg, ink, accent = _PALETTES.get(str(preset), _PALETTES["modern"])
    image = Image.new("RGB", (720, 1280), bg)
    draw = ImageDraw.Draw(image)
    draw.text((48, 38), "LAIKE     /     本地演示", fill=accent, font=font(23))
    draw.text((672, 38), f"{index + 1:02}   /   {count:02}", fill=ink, font=font(23), anchor="ra")
    draw.multiline_text((46, 106), _lines(title, 11, 2), fill=ink, font=font(54), spacing=6)
    draw.text((48, 251), _lines(subtitle, 22, 1), fill=accent, font=font(27))
    if not refs or not _photo(image, refs[index % len(refs)]):
        draw.rounded_rectangle((48, 320, 672, 944), 30, fill=accent)
        for i in range(8):
            r = 80 + 25 * i
            x = 360 + (index % 3 - 1) * (7 - i) * 6
            draw.ellipse((x - r, 632 - r, x + r, 632 + r), outline=bg, width=3)
        draw.ellipse((326, 598, 394, 666), fill=bg)
    draw.multiline_text((48, 986), _lines(text, 18, 5), fill=ink, font=font(32), spacing=10)
    draw.line((48, 1230, 672, 1230), fill=ink, width=2)
    draw.line((48, 1230, 48 + int(624 * (index + 1) / count), 1230), fill=accent, width=7)
    return image


def poster(title, text, page_count, refs=()):
    # Numbered e-commerce templates may contain punctuation inside a screen.
    sections = [s.strip() for s in re.split(r"[①②③④⑤⑥]", text) if s.strip()]
    if len(sections) != 6:
        sections = [s.strip() for s in re.split(r"[；;，,。|\n]+", text, maxsplit=5) if s.strip()] or [text]
    headings = ("商品概览", "细节展示", "设计亮点", "使用体验", "规格参考", "选购提示")
    sheet = Image.new("RGB", (720, 1280 * page_count))
    for i in range(page_count):
        preset = ("modern", "warm", "tech_blue")[i % 3]
        copy = sections[i % len(sections)] if page_count == 6 else text
        page = _card(title, copy, headings[i], preset, refs, i, page_count)
        sheet.paste(page, (0, 1280 * i))
    return _png(sheet)


def video(title, text, duration_sec, *, subtitle="", preset="modern", refs=(), audio=None,
          avatar=None, loop_extend=False):
    # Vary the caption cards as the script advances. User text is rasterized
    # with Pillow and never interpolated into a command or filter expression.
    seconds = int(duration_sec)
    count = min(seconds, 12, max(1, len(refs), (len(text) + 29) // 30))
    span = max(1, (len(text) + count - 1) // count)
    with TemporaryDirectory() as folder:
        root = Path(folder)
        for i in range(count):
            caption = text[i * span:(i + 1) * span] or text
            card = _card(title, caption, subtitle, preset, refs, i, count)
            card.save(root / f"card{i}.png")
        inputs = ["-framerate", f"{count}/{seconds}", "-loop", "1", "-i", str(root / "card%d.png")]
        filters = "[0:v]fps=15"
        if avatar:
            inputs += [*_READ_FLAGS, *(["-stream_loop", "-1"] if loop_extend else []), "-i", str(avatar)]
            filters += ("[base];[1:v]scale=624:624:force_original_aspect_ratio=decrease,"
                        "pad=624:624:(ow-iw)/2:(oh-ih)/2,setsar=1[face];[base][face]overlay=48:320")
        if audio:
            inputs += [*_READ_FLAGS, "-i", str(audio)]
        args = [*inputs, "-filter_complex", filters + "[out]", "-map", "[out]"]
        if audio:
            args += ["-map", "2:a:0" if avatar else "1:a:0", "-af", "apad", "-c:a", "aac"]
        content = _ffmpeg([*args, "-t", str(seconds), *_ENCODE], root / "preview.mp4")
        return "创作成片.mp4", "video", content
