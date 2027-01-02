"""Matrix media adapters. Mock mode is fully local, including the generated MP4."""
from base64 import b64encode
from hashlib import sha256
from io import BytesIO
import mimetypes
import os
from pathlib import Path
import re
from tempfile import TemporaryDirectory
import time
from urllib.parse import urlsplit

import httpx
from PIL import Image, ImageDraw, ImageFont, ImageOps, UnidentifiedImageError

from .matrix_media import _ENCODE, _ffmpeg


def dimensions(data):
    landscape, square = {
        "1K": ((1344, 768), 1024), "2K": ((2560, 1440), 2048),
        "480P": ((832, 480), 624), "720P": ((1280, 720), 960), "1080P": ((1920, 1080), 1440),
    }[data["resolution"].upper()]
    return {"16:9": landscape, "9:16": landscape[::-1], "1:1": (square, square)}[data["aspect_ratio"]]


def font(size):
    for name in ("C:/Windows/Fonts/msyh.ttc", "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
                 "DejaVuSans.ttf"):
        try:
            return ImageFont.truetype(name, size)
        except OSError:
            pass
    return ImageFont.load_default(size)


def mock_art(data, refs):
    """Render a prompt-specific campaign proof with an explicit, visible offline label."""
    w, h = dimensions(data)
    s = min(w, h)
    prompt = " ".join(data["prompt"].split())
    palette = [("#183D39", "#F8924B"), ("#302B55", "#DB7652"), ("#74352B", "#F4AC63")]
    ink, accent = palette[sha256(prompt.encode()).digest()[0] % len(palette)]
    paper = "#FFF3DE"
    image = Image.new("RGB", (w, h), ink)
    draw = ImageDraw.Draw(image)
    cx, cy = w // 2, h // 2 - s // 18
    radius = int(s * .30)
    draw.ellipse((cx - radius, cy - radius, cx + radius, cy + radius), fill=accent)
    for r in (radius + s // 40, radius + s // 25):
        draw.ellipse((cx - r, cy - r, cx + r, cy + r), outline=paper, width=2)
    if refs:
        try:
            with Image.open(refs[0]) as src:
                cut = ImageOps.fit(src.convert("RGB"), (radius * 2, radius * 2))
            alpha = Image.new("L", cut.size)
            ImageDraw.Draw(alpha).ellipse((0, 0, *cut.size), fill=255)
            image.paste(cut, (cx - radius, cy - radius), alpha)
        except (OSError, UnidentifiedImageError, Image.DecompressionBombError):
            pass
    else:
        # A simple vector illustration makes sample footage distinct from an FFmpeg test pattern.
        r = radius
        draw.ellipse((cx - r * .62, cy + r * .48, cx + r * .63, cy + r * .66), fill=ink)
        draw.polygon([(cx - r * .48, cy - r * .42), (cx + r * .48, cy - r * .42),
                      (cx + r * .35, cy + r * .54), (cx - r * .35, cy + r * .54)], fill=paper)
        draw.rounded_rectangle((cx - r * .54, cy - r * .55, cx + r * .54, cy - r * .39),
                               radius=r // 17, fill=ink)
        draw.ellipse((cx - r * .19, cy - r * .13, cx + r * .19, cy + r * .25), fill=ink)
        draw.arc((cx - r * .19, cy - r * .06, cx + r * .04, cy + r * .21), -80, 70, fill=paper, width=4)
    draw.text((s // 20, s // 24), "MATRIX   /   LOCAL PROOF", font=font(s // 42), fill=paper)
    draw.text((w - s // 20, s // 24), "MOCK", anchor="ra", font=font(s // 42), fill=paper)
    label = prompt[:19] + ("…" if len(prompt) > 19 else "")
    draw.text((cx, h - s // 8), label, anchor="mm", fill=paper, font=font(s // 24))
    draw.line((w // 3, h - s // 18, w * 2 // 3, h - s // 18), fill=accent, width=3)
    return image


def mock_media(data, refs):
    artwork = mock_art(data, refs)
    if data["mode"] == "image":
        buffer = BytesIO()
        artwork.save(buffer, "PNG")
        return buffer.getvalue()
    w, h = artwork.size
    frames = 25 * data["duration_sec"]
    with TemporaryDirectory() as folder:
        still = Path(folder) / "proof.png"
        artwork.save(still)
        return _ffmpeg([
            "-i", str(still), "-vf",
            f"scale=iw*2:ih*2,zoompan=z='1+0.055*on/{frames}':x='iw/2-iw/zoom/2':"
            f"y='ih/2-ih/zoom/2':d={frames}:s={w}x{h}:fps=25,format=yuv420p",
            "-frames:v", str(frames), *_ENCODE,
        ], Path(folder) / "proof.mp4")


def _download(client, url):
    parts = urlsplit(url)
    if parts.scheme != "https" or not (parts.hostname or "").endswith((".aliyuncs.com", ".aliyun.com")):
        raise ValueError("无效的百炼产物地址")
    # Never forward API credentials to the signed, short-lived object URL.
    with client.stream("GET", url) as response:
        response.raise_for_status()
        result = bytearray()
        for chunk in response.iter_bytes():
            result.extend(chunk)
            if len(result) > 512 * 1024 * 1024:
                raise ValueError("产物超过下载限制")
        if not result:
            raise ValueError("百炼返回空产物")
        return bytes(result)


def _ref_uri(path):
    mime = mimetypes.guess_type(path.name)[0] or "image/png"
    if path.stat().st_size > 10 * 1024 * 1024:
        raise ValueError("参考图超过支持范围")
    return "data:" + mime + ";base64," + b64encode(path.read_bytes()).decode()


def bailian_base_url(config):
    region = config.get("region") or "cn-beijing"
    workspace = config.get("workspace_id")
    hosts = {"cn-beijing": "dashscope.aliyuncs.com", "ap-southeast-1": "dashscope-intl.aliyuncs.com",
             "us-east-1": "dashscope-us.aliyuncs.com"}
    if workspace:
        if not re.fullmatch(r"[a-zA-Z0-9-]+", workspace) or not re.fullmatch(r"[a-z0-9-]+", region):
            raise ValueError("业务空间或地域格式无效")
        host = f"{workspace}.{region}.maas.aliyuncs.com"
    else:
        host = hosts[region]
    return f"https://{host}/api/v1"


def bailian(client, config, data, refs):
    base = bailian_base_url(config)
    headers = {"Authorization": "Bearer " + config["api_key"]}
    width, height = dimensions(data)
    params = {"size": f"{width}*{height}"}
    payload = {"model": data["model_code"], "parameters": params}
    if data["mode"] == "image":
        content = [{"image": _ref_uri(path)} for path in refs] + [{"text": data["prompt"]}]
        payload["input"] = {"messages": [{"role": "user", "content": content}]}
        response = client.post(base + "/services/aigc/multimodal-generation/generation",
                               headers=headers, json=payload)
        output = response.raise_for_status().json()["output"]
        messages = output["choices"][0]["message"]["content"]
        return _download(client, next(m["image"] for m in messages if "image" in m))
    if refs:
        raise ValueError("文生视频适配器不支持参考图")
    params.update(duration=data["duration_sec"], audio=bool(data.get("generate_audio")))
    payload["input"] = {"prompt": data["prompt"]}
    response = client.post(base + "/services/aigc/video-generation/video-synthesis",
                           headers={**headers, "X-DashScope-Async": "enable"}, json=payload)
    task = response.raise_for_status().json()["output"]["task_id"]
    deadline = time.monotonic() + 600
    while time.monotonic() < deadline:
        result = client.get(f"{base}/tasks/{task}", headers=headers).raise_for_status().json()["output"]
        if result["task_status"] == "SUCCEEDED":
            return _download(client, result["video_url"])
        if result["task_status"] not in ("PENDING", "RUNNING"):
            raise ValueError("百炼任务未完成")
        time.sleep(5)
    raise TimeoutError("百炼视频生成超时")


def provider_name(config):
    return "bailian" if config.get("api_key") and os.getenv("LAIKE_OFFLINE") != "1" else "mock"


def generate_media(config, data, refs):
    if provider_name(config) == "mock":
        return mock_media(data, refs)
    with httpx.Client(timeout=180.0, follow_redirects=False) as client:
        return bailian(client, config, data, refs)
