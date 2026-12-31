"""Merchant media composition from authorized assets and in-memory provider results."""
from io import BytesIO
from pathlib import Path
import re
from tempfile import TemporaryDirectory

from PIL import Image, ImageDraw, ImageOps

from . import ai_inference, ai_providers, providers
from .ai_providers import demo_environment
from .core import BusinessError
from .matrix_media import _ENCODE, _READ_FLAGS, _ffmpeg
from .matrix_provider import font


# Background, ink and accent for the three subtitle presets in the studio.
_PALETTES = {
    "modern": ("#162D2A", "#FFF9EA", "#BCED80"),
    "tech_blue": ("#0D2141", "#F1F7FF", "#6ADDF6"),
    "warm": ("#532A25", "#FFF3DF", "#FFA977"),
}


def require_demo_inference():
    # A configured general-purpose key cannot make a local preview a real inference result.
    if not demo_environment():
        error = BusinessError(40001, "生产环境请先配置真实上游 AI 语音/视频推理服务")
        error.status = 503
        raise error


def voice_service(db, merchant, app_code):
    config = ai_providers.runtime_config(db, merchant, app_code, "llm_tts", demo=demo_environment())
    if config["provider_type"] == "local_demo":
        return providers.MockLive(), "mock"
    if config.get("legacy"):
        return providers.BailianLive(config), "bailian"
    return ai_inference.SpeechService(config), config["provider_type"]


def voice(service, text, speed=1, volume=100, *, voice_spec="builtin:Cherry"):
    raw = service.tts(text, voice_spec)
    # Legacy and local providers bypass the HTTP speech adapter.
    sr = ai_inference.wav_sample_rate(raw)
    # Only the local provider needs a pitch adjustment for Ethan.
    demo = isinstance(service, providers.MockLive)
    pitch = 0.90 if demo and voice_spec == "builtin:Ethan" else 1.0
    if (pitch, speed, volume) != (1.0, 1, 100):
        filters = f"atempo={float(speed) / pitch},volume={float(volume) / 100}"
        if pitch != 1.0:
            filters = f"asetrate={int(sr * pitch)},aresample={sr}," + filters
        with TemporaryDirectory() as folder:
            source = Path(folder, "source.wav")
            source.write_bytes(raw)
            raw = _ffmpeg(["-f", "wav", "-i", str(source), "-af", filters], Path(folder, "voice.wav"))
            ai_inference.wav_sample_rate(raw)
    return "本地配音.wav" if demo else "口播配音.wav", "audio", raw


def _png(image, name):
    stream = BytesIO()
    image.save(stream, "PNG")
    return name, "image", stream.getvalue()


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
    draw.text((48, 38), "精选影像", fill=accent, font=font(23))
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


# Paper, type, brand, type on brand, copy panel, illustration highlight.
_THEMES = {
    "luxury_gold": ("#181614", "#FFF3DC", "#EDC887", "#291E12", "#302923", "#9E693C"),
    "food_red": ("#FFF8F0", "#421C19", "#C82D22", "#FFFFFF", "#FFE9DA", "#FF9963"),
    "fresh_craft": ("#F8F6E9", "#1B3E31", "#22654B", "#FFF9E5", "#E5ECD5", "#91BC7E"),
    "tech_blue": ("#EDF4FE", "#112757", "#1453C8", "#FFFFFF", "#FFFFFF", "#65BFFF"),
}
_PAGE_SIZE = (1080, 1620)
_HEADINGS = ("商品概览", "细节展示", "设计亮点", "使用体验", "规格参考", "选购提示")


def _wrap(text, face, width, lines):
    """Fit CJK and proportional Latin text by rendered width, bounding work on long prompts."""
    rest = " ".join(text.split())
    result = []
    for row in range(lines):
        if not rest:
            break
        lo, hi = 0, min(len(rest), 256)
        while lo < hi:
            mid = (lo + hi + 1) // 2
            if face.getlength(rest[:mid]) <= width:
                lo = mid
            else:
                hi = mid - 1
        line, rest = rest[:lo].rstrip(), rest[lo:].lstrip()
        if row == lines - 1 and rest:
            while line and face.getlength(line + "…") > width:
                line = line[:-1]
            line += "…"
        result.append(line)
    return result


def _spark(draw, x, y, size, color):
    d = size // 4
    draw.polygon([(x, y - size), (x + d, y - d), (x + size, y), (x + d, y + d),
                  (x, y + size), (x - d, y + d), (x - size, y), (x - d, y - d)], fill=color)


def _illustration(size, palette, index):
    """A shop illustration for layouts without a product photograph."""
    _, _, brand, contrast, panel, highlight = palette
    w, h = size
    gradient = Image.radial_gradient("L").resize(size, Image.Resampling.BICUBIC)
    image = ImageOps.colorize(gradient, highlight, brand)
    draw = ImageDraw.Draw(image)
    x, y = w // 2, h // 2 + 4
    for r in (293, 307):
        draw.ellipse((x-r, y-r, x+r, y+r), outline=panel, width=2)
    for dx, dy, radius in ((-335, -180, 42), (295, 162, 36), (356, 81, 15), (198, -215, 20)):
        _spark(draw, x + dx, y + dy, radius, contrast)
    if index == 0:  # Wrapped gift
        draw.ellipse((x-218, y+176, x+218, y+207), fill=brand)
        for dx in (-70, 70):
            draw.ellipse((x+dx-71, y-181, x+dx+71, y-65), outline=contrast, width=27)
        draw.rounded_rectangle((x-164, y-32, x+164, y+167), 19, fill=contrast)
        draw.rectangle((x-164, y-32, x+164, y-9), fill=highlight)
        draw.rounded_rectangle((x-188, y-92, x+188, y-28), 12, fill=contrast)
        draw.rectangle((x-23, y-92, x+23, y+167), fill=brand)
    elif index == 1:  # Detail lens
        draw.line((x+48, y+48, x+155, y+155), fill=contrast, width=54)
        draw.ellipse((x+128, y+128, x+182, y+182), fill=contrast)
        draw.ellipse((x-187, y-187, x+105, y+105), outline=contrast, width=36)
        _spark(draw, x-41, y-41, 76, contrast)
    elif index == 2:
        _spark(draw, x-42, y+28, 172, contrast)
        _spark(draw, x+102, y-108, 84, contrast)
        _spark(draw, x+117, y+78, 36, contrast)
    elif index == 3:  # Customer experience
        for cx in (x-77, x+77):
            draw.ellipse((cx-100, y-137, cx+100, y+63), fill=contrast)
        draw.polygon([(x-152, y+29), (x, y+178), (x+152, y+29)], fill=contrast)
    elif index == 4:  # Package dimensions
        draw.polygon([(x, y-194), (x+175, y-110), (x, y-26), (x-175, y-110)], fill=contrast)
        for d in (-1, 1):
            draw.polygon([(x+12*d, y-6), (x+177*d, y-86), (x+177*d, y+105),
                          (x+12*d, y+186)], fill=contrast)
        draw.line((x-104, y-42, x-104, y+25), fill=brand, width=38)
    else:  # Shopping bag
        draw.ellipse((x-79, y-193, x+79, y-8), outline=contrast, width=30)
        draw.polygon([(x-151, y-80), (x+151, y-80), (x+172, y+174), (x-172, y+174)], fill=contrast)
        draw.line([(x-71, y+42), (x-17, y+94), (x+81, y-3)], fill=brand, width=29, joint="curve")
    return image


def _hero(source, size, palette, index):
    if source is None:
        return _illustration(size, palette, index)
    # Only paths resolved by the merchant route and bytes from the provider may be opened.
    with Image.open(BytesIO(source) if isinstance(source, bytes) else source,
                    formats=("JPEG", "PNG", "WEBP", "GIF", "BMP")) as src:
        if src.width * src.height > 24_000_000:
            raise ValueError("参考图像素超出上限")
        cut = ImageOps.fit(ImageOps.exif_transpose(src), size, method=Image.Resampling.LANCZOS)
        if cut.has_transparency_data:
            backdrop = Image.new("RGB", size, palette[4])
            backdrop.paste(cut, mask=cut.convert("RGBA").getchannel("A"))
            return backdrop
        return cut.convert("RGB")


def _poster_page(title, heading, copy, photo, palette, price, index, count, backdrop=None):
    paper, ink, brand, contrast, panel, _ = palette
    page = Image.new("RGB", _PAGE_SIZE, paper)
    if backdrop is not None:
        page.paste(backdrop)
    draw = ImageDraw.Draw(page)
    small, headline, body = font(31), font(88), font(43)
    draw.rounded_rectangle((64, 56, 288, 124), 34, fill=brand)
    _spark(draw, 102, 90, 19, contrast)
    draw.text((135, 89), "团购精选", font=small, fill=contrast, anchor="lm", stroke_width=1)
    eyebrow = title if heading != title else _HEADINGS[index]
    draw.text((318, 89), _wrap(eyebrow, small, 475, 1)[0], font=small, fill=ink, anchor="lm")
    if count > 1:
        draw.text((1016, 89), f"{index+1:02}   /   {count:02}", font=small, fill=ink, anchor="rm")
    lines = _wrap(heading, headline, 948, 2)
    for j, line in enumerate(lines):
        draw.text((62, 216 + 103 * j), line, font=headline, fill=ink, anchor="lm", stroke_width=2)
    top = 304 if len(lines) == 1 else 408
    size = (952, 1064 - top)
    hero = _hero(photo, size, palette, index)
    mask = Image.new("L", size)
    ImageDraw.Draw(mask).rounded_rectangle((0, 0, size[0]-1, size[1]-1), 42, fill=255)
    page.paste(hero, (64, top), mask)
    if price.strip():
        tag = font(46)
        if tag.getlength(price[:80]) > 800:
            tag = font(32)
        label = _wrap(price, tag, 800, 1)[0]
        left = 1016 - int(tag.getlength(label)) - 100
        draw.rounded_rectangle((left-8, 1000, 1024, 1116), 58, fill=paper)
        draw.rounded_rectangle((left, 1008, 1016, 1108), 50, fill=brand)
        draw.text((left+50, 1055), label, font=tag, fill=contrast, anchor="lm", stroke_width=1)
    draw.rounded_rectangle((64, 1130, 1016, 1464), 36, fill=panel)
    draw.rounded_rectangle((110, 1175, 121, 1209), 5, fill=brand)
    draw.text((141, 1190), "商品亮点" if _HEADINGS[index] in (heading, eyebrow) else _HEADINGS[index],
              font=small, anchor="lm", fill=brand, stroke_width=1)
    for j, line in enumerate(_wrap(copy, body, 865, 4)):
        draw.text((108, 1261 + j * 54), line, font=body, fill=ink, anchor="lm")
    for x, label in zip((126, 450, 774), ("订单可查", "核销可验", "售后可询")):
        draw.ellipse((x, 1519, x+40, 1559), outline=brand, width=3)
        draw.line([(x+10, 1539), (x+18, 1547), (x+31, 1531)], fill=brand, width=4)
        draw.text((x+59, 1538), label, font=small, fill=ink, anchor="lm")
    if count > 1:
        for i in range(count):
            x = 64 + i * 160
            draw.rectangle((x, 1608, x+151, 1619), fill=brand if i == index else panel)
    return page


def poster(title, text, page_count, refs=(), *, theme_style="food_red", price_label="", screens=(),
           screen_refs=(), key_visual=None):
    # Numbered e-commerce templates may contain punctuation inside a screen.
    sections = [s.strip() for s in re.split(r"[①②③④⑤⑥]", text) if s.strip()]
    if len(sections) != 6:
        sections = [s.strip() for s in re.split(r"[；;，,。|\n]+", text, maxsplit=5) if s.strip()] or [text]
    w, h = _PAGE_SIZE
    sheet = Image.new("RGB", (w, h * page_count)) if page_count > 1 else None
    exports = []
    palette = _THEMES[theme_style]
    backdrop = None
    if key_visual:
        # Keep real product photographs intact. A fading crop carries the generated art across all headers.
        banner = _hero(key_visual, (w, 300), palette, 0)
        fade = Image.linear_gradient("L").resize(banner.size).point(lambda v: int((255 - v) * 0.14))
        backdrop = Image.composite(banner, Image.new("RGB", banner.size, palette[0]), fade)
    for i in range(page_count):
        screen = screens[i] if i < len(screens) else {}
        heading = screen.get("heading") or (title if i == 0 else _HEADINGS[i])
        copy = screen.get("copy") or (sections[i % len(sections)] if page_count == 6 else text)
        photo = screen_refs[i] if i < len(screen_refs) else None
        if photo is None and refs:
            photo = refs[i % len(refs)]
        page = _poster_page(title, heading, copy or title, photo or key_visual, palette, price_label,
                            i, page_count, backdrop)
        if sheet is None:
            return _png(page, "商品海报.png")
        sheet.paste(page, (0, h * i))
        exports.append(_png(page, f"商品详情-{i+1:02}.png"))
    return [_png(sheet, "商品详情长图.png"), *exports]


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
