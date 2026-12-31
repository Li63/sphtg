"""Provider protocols for the creative workbenches. No upstream URLs or payloads reach merchants."""
from base64 import b64decode
from io import BytesIO
import json
from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory
import time
import wave

from PIL import Image

from . import ai_http
from .core import MB
from .matrix_media import probe


def _read(client, method, url, *, limit, **kwargs):
    with client.stream(method, url, **kwargs) as response:
        response.raise_for_status()
        result = bytearray()
        for chunk in response.iter_bytes():
            result.extend(chunk)
            if len(result) > limit:
                raise ValueError("模型产物超过大小限制")
        if not result:
            raise ValueError("模型未返回产物")
        return bytes(result)


def _media(client, url, limit):
    # Signed object storage URLs never inherit the inference service's request headers.
    ai_http.check_url(url, media=True)
    if not url.startswith("https://"):
        raise ValueError("模型产物地址须使用 HTTPS")
    return _read(client, "GET", url, limit=limit)


def _request(client, config, path, payload=None, *, asynchronous=False):
    headers = ai_http.headers(config)
    if asynchronous:
        headers["X-DashScope-Async"] = "enable"
    method = "POST" if payload is not None else "GET"
    return json.loads(_read(client, method, config["base_url"] + path, limit=32 * MB,
                            headers=headers, json=payload))


def _poll(client, config, prefix, task_id, *, envelope=None, status="status"):
    if not isinstance(task_id, str) or not re.fullmatch("[A-Za-z0-9_-]{1,180}", task_id):
        raise ValueError("无效的上游任务")
    deadline = time.monotonic() + 600
    while time.monotonic() < deadline:
        result = _request(client, config, prefix + "/" + task_id)
        if envelope:
            result = result[envelope]
        state = result[status].lower()
        if state in {"succeeded", "succeed", "completed"}:
            return result
        if state not in {"pending", "running", "submitted", "processing", "queued", "in_progress"}:
            raise ValueError("上游任务失败")
        time.sleep(3)
    raise TimeoutError("上游任务超时")


def _bailian(client, config, prompt, video=None):
    size = {"9:16": "720*1280", "16:9": "1280*720"}.get(config.get("aspect_ratio"), "1024*1024")
    params = {"size": size, "n": 1}
    endpoint = "/services/aigc/text2image/image-synthesis"
    if video:
        size = {"16:9": "1280*720", "9:16": "720*1280", "1:1": "960*960"}[video["aspect_ratio"]]
        params = {"size": size, "duration": video["duration_sec"], "audio": False}
        endpoint = "/services/aigc/video-generation/video-synthesis"
    payload = {"model": config["default_model"], "input": {"prompt": prompt}, "parameters": params}
    job = _request(client, config, endpoint, payload, asynchronous=True)["output"]
    result = _poll(client, config, "/tasks", job["task_id"], envelope="output", status="task_status")
    return result["video_url"] if video else result["results"][0]["url"]


def _kling(client, config, prompt, video=None):
    payload = {"model_name": config["default_model"], "prompt": prompt}
    if video:
        payload.update(duration=str(video["duration_sec"]), aspect_ratio=video["aspect_ratio"])
    elif config.get("aspect_ratio"):
        payload["aspect_ratio"] = config["aspect_ratio"]
    path = "/videos/text2video" if video else "/images/generations"
    job = _request(client, config, path, payload)["data"]
    result = _poll(client, config, path, job["task_id"], envelope="data", status="task_status")
    return result["task_result"]["videos" if video else "images"][0]["url"]


def generate_image(config, prompt):
    """Produce one key visual for the product. Merchant-selected photos take priority per screen."""
    kind = config["provider_type"]
    with ai_http.client(120) as client:
        if kind in {"bailian", "kling"}:
            adapter = _bailian if kind == "bailian" else _kling
            image = _media(client, adapter(client, config, prompt), 24 * MB)
        else:
            payload = {"model": config["default_model"], "prompt": prompt}
            ratio = config.get("aspect_ratio")
            if kind == "jimeng":
                size = {"9:16": "1440x2560", "16:9": "2560x1440", "1:1": "2048x2048"}.get(ratio, "2K")
                payload.update(response_format="url", size=size, watermark=False)
            elif ratio:
                payload["size"] = {"9:16": "1024x1536", "16:9": "1536x1024", "1:1": "1024x1024"}[ratio]
            item = _request(client, config, "/images/generations", payload)["data"][0]
            image = (b64decode(item["b64_json"], validate=True) if item.get("b64_json")
                     else _media(client, item["url"], 24 * MB))
    with Image.open(BytesIO(image), formats=("PNG", "JPEG", "WEBP")) as source:
        if source.width * source.height > 24_000_000:
            raise ValueError("生成图片分辨率过大")
        source.load()
    return image


def generate_video(config, video):
    content = _video_content(config, video)
    # Some gateways return an error document with status 200. Never publish it as a merchant asset.
    if content[4:8] != b"ftyp":
        raise ValueError("视频服务未返回 MP4")
    with TemporaryDirectory() as folder:
        candidate = Path(folder, "result.mp4")
        candidate.write_bytes(content)
        streams, duration = probe(candidate)
        if "video" not in streams or duration <= 0:
            raise ValueError("视频服务未返回可播放视频")
    return content


def _video_content(config, video):
    kind, prompt = config["provider_type"], video["prompt"]
    with ai_http.client(180) as client:
        if kind in {"bailian", "kling"}:
            adapter = _bailian if kind == "bailian" else _kling
            url = adapter(client, config, prompt, video)
        elif kind == "jimeng":
            path = "/contents/generations/tasks"
            payload = {"model": config["default_model"], "content": [{"type": "text", "text": prompt}],
                       "ratio": video["aspect_ratio"], "duration": video["duration_sec"], "generate_audio": False}
            job = _request(client, config, path, payload)
            url = _poll(client, config, path, job["id"])["content"]["video_url"]
        else:
            size = {"16:9": "1280x720", "9:16": "720x1280", "1:1": "960x960"}[video["aspect_ratio"]]
            payload = {"model": config["default_model"], "prompt": prompt,
                       "seconds": str(video["duration_sec"]), "size": size}
            job = _request(client, config, "/videos", payload)
            if "data" in job:
                url = job["data"][0]["url"]
            else:
                _poll(client, config, "/videos", job["id"])
                endpoint = config["base_url"] + "/videos/" + job["id"] + "/content"
                return _read(client, "GET", endpoint, limit=512 * MB, headers=ai_http.headers(config))
        return _media(client, url, 512 * MB)


def wav_sample_rate(content: bytes) -> int:
    """Require a complete PCM recording before publishing or filtering a voice."""
    try:
        with wave.open(BytesIO(content), "rb") as source:
            frames, rate = source.getnframes(), source.getframerate()
            channels, width = source.getnchannels(), source.getsampwidth()
            # FFmpeg reads sample rates as signed integers and supports at most 512 PCM channels.
            if not (frames > 0 and 0 < rate <= 0x7fffffff and 0 < channels <= 512 and width in (1, 2, 3, 4)):
                raise ValueError("无效的配音参数或音频帧")
            # A forged data chunk can declare more frames than the response actually contains.
            source.setpos(frames - 1)
            if len(source.readframes(1)) != channels * width:
                raise ValueError("配音音频帧不完整")
        with TemporaryDirectory() as folder:
            candidate = Path(folder, "speech.wav")
            candidate.write_bytes(content)
            streams, duration = probe(candidate)
            if "audio" not in streams or duration <= 0:
                raise ValueError("配音缺少有效音频流")
            decoded = subprocess.run(
                ["ffmpeg", "-v", "error", "-f", "wav", "-i", str(candidate), "-f", "null", "-"],
                stdin=subprocess.DEVNULL, capture_output=True, timeout=30,
            )
            # Some decoders log damaged packets but still exit successfully.
            if decoded.returncode or decoded.stderr.strip():
                raise ValueError("配音音频帧解码失败")
        return rate
    except (wave.Error, EOFError, RuntimeError, OSError, subprocess.SubprocessError, ArithmeticError) as exc:
        raise ValueError("语音合成未返回有效 WAV 音频") from exc


class SpeechService:
    def __init__(self, config):
        self.config = config

    def tts(self, text, voice_spec):
        config = self.config
        voice = voice_spec.removeprefix("builtin:")
        with ai_http.client(90) as client:
            if config["provider_type"] == "bailian":
                payload = {"model": config["default_model"], "input": {"text": text, "voice": voice}}
                job = _request(client, config, "/services/aigc/multimodal-generation/generation", payload)
                wav = _media(client, job["output"]["audio"]["url"], 64 * MB)
            else:
                payload = {"model": config["default_model"], "input": text, "voice": voice, "response_format": "wav"}
                wav = _read(client, "POST", config["base_url"] + "/audio/speech", headers=ai_http.headers(config),
                            json=payload, limit=64 * MB)
        wav_sample_rate(wav)
        return wav
