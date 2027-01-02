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


_COMMERCIAL_SIZES = {"1:1": (1080, 1080), "9:16": (1080, 1620), "16:9": (1620, 1080)}


# Commercial demo art stays local. Each scene is composed on a transparent square
# so a wide banner and a tall poster can share a motif without letterboxing.
def _product_art(category, size, palette):
    _, ink, brand, paper, panel, highlight = palette
    backdrop = ImageOps.colorize(Image.radial_gradient("L").resize(size), highlight, brand)
    art = Image.new("RGBA", (760, 680))
    draw = ImageDraw.Draw(art)
    draw.ellipse((94, 524, 666, 609), fill=ink + "48")
    if category in {"咖啡茶饮", "下午茶套餐宣传"}:
        draw.ellipse((470, 203, 661, 437), outline=paper, width=36)
        draw.rounded_rectangle((130, 142, 557, 560), 134, fill=paper)
        draw.rectangle((130, 143, 557, 327), fill=paper)
        draw.ellipse((130, 73, 557, 240), fill=panel)
        draw.ellipse((154, 88, 533, 224), fill="#663B25")
        draw.ellipse((177, 101, 510, 216), fill="#B87643")
        for i in range(4):
            r = i * 12
            draw.arc((238 + r, 113 + r, 449 - r, 194), 0, 180, fill=paper, width=8)
        draw.line((343, 118, 343, 207), fill=paper, width=7)
    elif category in {"餐饮美食", "团购大促主图"}:
        draw.pieslice((94, 37, 666, 575), 0, 180, fill=paper)
        draw.ellipse((94, 179, 666, 416), fill=panel)
        draw.ellipse((115, 195, 645, 396), fill="#9B4226")
        for i in range(5):
            draw.arc((172 + 12*i, 237, 492 - 8*i, 365 - 10*i), 0, 180, fill="#FFDC89", width=8)
        draw.ellipse((392, 232, 555, 327), fill="#FFF5DD")
        draw.ellipse((438, 249, 512, 309), fill="#F6A52A")
        for x, y in ((282, 249), (536, 340), (352, 276)):
            draw.ellipse((x-29, y-12, x+29, y+12), fill="#669348")
        for dx in (0, 38):
            draw.line((274 + dx, 285, 539 + dx, 62), fill=ink, width=14)
    elif category == "烘焙甜品":
        draw.ellipse((72, 401, 688, 600), fill=panel)
        draw.polygon([(153, 219), (602, 198), (602, 462), (153, 496)], fill="#DE854C")
        for y in (216, 317, 417):
            draw.polygon([(153, y), (602, y-21), (602, y+17), (153, y+38)], fill=paper)
        draw.polygon([(153, 225), (372, 112), (602, 204)], fill=panel)
        for x, y in ((364, 126), (449, 156), (286, 169)):
            draw.ellipse((x-42, y-50, x+42, y+42), fill="#B9252D")
            draw.ellipse((x-30, y-40, x-7, y-24), fill="#FFB2A3")
    elif category in {"美妆护肤", "美业新人体验"}:
        for x, w, y in ((340, 200, 186), (166, 236, 350)):
            draw.rounded_rectangle((x+22, y-100, x+w-22, y+25), 16, fill=ink)
            draw.rounded_rectangle((x, y, x+w, 569), 38, fill=panel)
            draw.rounded_rectangle((x+18, y+18, x+32, 531), 7, fill=paper)
            draw.ellipse((x+w//2-25, y+72, x+w//2+25, y+122), fill=brand)
    elif category == "数码3C":
        draw.rounded_rectangle((205, 52, 555, 565), 55, fill=ink, outline=paper, width=7)
        draw.rounded_rectangle((226, 75, 534, 542), 38, fill=brand)
        for r in (70, 103, 136):
            draw.ellipse((380-r, 334-r, 380+r, 334+r), outline=highlight, width=9)
        draw.rounded_rectangle((327, 89, 433, 108), 10, fill=ink)
    elif category in {"门窗家居", "门窗量尺邀约", "酒店特惠房"}:
        draw.rectangle((149, 94, 611, 558), fill="#A8D5E8", outline=ink, width=27)
        draw.ellipse((436, 173, 521, 258), fill="#FFE7A1")
        draw.polygon([(176, 404), (275, 310), (584, 476), (584, 530), (176, 530)], fill="#5F9481")
        draw.rectangle((365, 95, 395, 545), fill=ink)
        draw.rectangle((149, 265, 611, 286), fill=ink)
        draw.rectangle((100, 552, 660, 575), fill=paper)
    elif category == "生鲜果蔬":
        for x, y, color in ((285, 325, "#E49126"), (491, 385, "#EFAC29"), (293, 442, "#F5BA43")):
            draw.ellipse((x-142, y-142, x+142, y+142), fill=color)
            draw.ellipse((x-10, y-165, x+96, y-130), fill="#306B43")
        draw.ellipse((169, 318, 417, 566), fill="#F89629", outline=paper, width=12)
        for angle in range(0, 360, 45):
            draw.pieslice((179, 328, 407, 556), angle, angle+45, outline=paper, width=5)
    elif category in {"母婴玩具", "亲子周末活动"}:
        for i, color in enumerate(("#395D84", "#91AF68", "#FBBB4B", "#EE7F50")):
            w, top = 245 - i*42, 455 - i*101
            draw.rounded_rectangle((380-w, top, 380+w, top+110), 55, fill=color)
        draw.ellipse((314, 52, 446, 184), fill=paper)
    elif category == "花艺绿植":
        for x, y in ((218, 259), (502, 240), (374, 131)):
            draw.line((380, 460, x, y), fill="#2D6139", width=14)
            for dx, dy in ((0, 62), (0, -62), (62, 0), (-62, 0)):
                draw.ellipse((x+dx-53, y+dy-53, x+dx+53, y+dy+53), fill=paper)
            draw.ellipse((x-38, y-38, x+38, y+38), fill="#E9A02F")
        draw.polygon([(213, 377), (547, 377), (486, 568), (274, 568)], fill="#AC6241")
        draw.rounded_rectangle((189, 364, 571, 418), 15, fill="#E79B74")
    else:
        # A gift box, shopping bag or a pet food bag.
        bag = category in {"服饰鞋包", "宠物用品"}
        if bag:
            draw.arc((255, 62, 505, 330), 180, 360, fill=paper, width=30)
        draw.rounded_rectangle((152, 196, 608, 566), 26, fill=paper)
        if category == "宠物用品":
            draw.ellipse((296, 365, 464, 484), fill=brand)
            for x, y in ((269, 350), (342, 301), (418, 301), (491, 350)):
                draw.ellipse((x-31, y-37, x+31, y+37), fill=brand)
        elif not bag:
            for x in (303, 457):
                draw.ellipse((x-73, 86, x+73, 227), outline=paper, width=24)
            draw.rounded_rectangle((128, 182, 632, 273), 16, fill=panel)
            draw.rectangle((348, 182, 412, 566), fill=brand)
    art = ImageOps.contain(art, size, method=Image.Resampling.LANCZOS)
    backdrop.paste(art, ((size[0]-art.width)//2, (size[1]-art.height)//2), art)
    return backdrop


def commercial_image(app_code, title, prompt, variables, aspect_ratio, *, refs=(), theme_style="food_red",
                     key_visual=None, category=""):
    """Use the provider's finished creative, or lay out merchant copy and photography locally."""
    promo = app_code == "promo_image"
    name = "营销宣传图.png" if promo else "商业产品图.png"
    if aspect_ratio not in _COMMERCIAL_SIZES:
        if not key_visual:
            raise ValueError("此画面比例需要模型返回真实图片")
        # Preserve the model's native canvas for dynamically advertised ratios.
        with Image.open(BytesIO(key_visual)) as picture:
            return _png(picture.convert("RGB"), name)
    size = _COMMERCIAL_SIZES[aspect_ratio]
    if theme_style is None:
        if category in {"数码3C", "门窗家居", "门窗量尺邀约", "酒店特惠房", "健身体验课"}:
            theme_style = "tech_blue"
        elif category in {"花艺绿植", "母婴玩具", "生鲜果蔬", "宠物用品", "亲子周末活动"}:
            theme_style = "fresh_craft"
        elif category in {"服饰鞋包", "茶叶礼盒", "会员储值活动"}:
            theme_style = "luxury_gold"
        else:
            theme_style = "food_red"
    palette = _THEMES[theme_style]
    if key_visual:
        return _png(_hero(key_visual, size, palette, 0), name)
    if refs and not promo:
        return _png(_hero(refs[0], size, palette, 0), name)

    def field(key):
        value = variables.get(key, "")
        return ("、".join(value) if isinstance(value, list) else str(value)).strip()

    # Never typeset the private system prompt, even after a failed online request.
    headline = field("headline" if promo else "product_name") or title
    subtitle = (field("product_name") if promo else field("selling_points")) or prompt
    offer = field("offer_text") if promo else ""
    shop = field("store_name") if promo else ""
    w, h = size
    landscape = w > h
    paper, ink, brand, contrast, panel, _ = palette
    page = ImageOps.colorize(Image.linear_gradient("L").resize(size), paper, panel)
    draw = ImageDraw.Draw(page)
    x = 72
    copy_width = 670 if landscape else w - 2 * x
    photo_box = (810, 60, 750, 960) if landscape else (60, 60, w - 120, h - 580)
    left, top, width, height = photo_box
    if refs:
        photo = _hero(refs[0], (width, height), palette, 0)
    else:
        photo = _product_art(category, (width, height), palette)
    mask = Image.new("L", (width, height))
    ImageDraw.Draw(mask).rounded_rectangle((0, 0, width - 1, height - 1), 48, fill=255)
    page.paste(photo, (left, top), mask)

    y = 140 if landscape else top + height + 55
    if shop:
        face = font(34)
        draw.text((x, y), _wrap(shop, face, copy_width, 1)[0], font=face, fill=brand, anchor="lm")
        y += 84 if landscape else 68
    else:
        draw.line((x, y, x + 110, y), fill=brand, width=8)
        y += 78 if landscape else 56
    face = font(92 if landscape else 76)
    for line in _wrap(headline, face, copy_width, 2):
        draw.text((x, y), line, font=face, fill=ink, anchor="lm", stroke_width=2)
        y += 114 if landscape else 88
    if subtitle and subtitle != headline:
        face = font(40 if landscape else 36)
        for line in _wrap(subtitle, face, copy_width, 4 if landscape else 2):
            draw.text((x, y), line, font=face, fill=ink, anchor="lm")
            y += 59 if landscape else 48
    if offer:
        face = font(45)
        label = _wrap(offer, face, copy_width - 88, 1)[0]
        bottom = h - (120 if landscape else 48)
        draw.rounded_rectangle((x, bottom - 100, x + int(face.getlength(label)) + 88, bottom), 50, fill=brand)
        draw.text((x + 44, bottom - 51), label, font=face, fill=contrast, anchor="lm", stroke_width=1)
    return _png(page, name)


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
          avatar=None, loop_extend=False, aspect_ratio="9:16"):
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
            if aspect_ratio != "9:16":
                size = (1280, 720) if aspect_ratio == "16:9" else (960, 960)
                card = ImageOps.pad(card, size, color=_PALETTES[preset][0], method=Image.Resampling.LANCZOS)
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
