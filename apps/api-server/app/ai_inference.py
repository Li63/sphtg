"""Provider protocols for the creative workbenches. No upstream URLs or payloads reach merchants."""
from base64 import b64decode, b64encode
import hashlib
from io import BytesIO
import json
from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory
import time
import wave
from uuid import uuid4

import httpx
from PIL import Image

from . import ai_http
from .core import MB
from .matrix_media import _READ_FLAGS, probe
from .media_tools import resolve_binary


class UpstreamTaskFailed(ValueError):
    """An explicitly failed paid task must be refunded, even in demo environments."""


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


def _request(client, config, path, payload=None, *, asynchronous=False, idempotency_key=None):
    headers = ai_http.headers(config)
    if asynchronous:
        headers["X-DashScope-Async"] = "enable"
    if idempotency_key:
        headers["Idempotency-Key"] = idempotency_key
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
        params = {"size": size, "duration": video["duration_sec"], "audio": bool(video.get("generate_audio", False))}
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
    if video and (config.get('first_frame_path') or config.get('reference_paths')):
        path = '/videos/image2video'
        first = config.get('first_frame_path') or config['reference_paths'][0]
        payload['image'] = b64encode(Path(first).read_bytes()).decode('ascii')
        if config.get('last_frame_path'):
            payload['image_tail'] = b64encode(Path(config['last_frame_path']).read_bytes()).decode('ascii')
    job = _request(client, config, path, payload)["data"]
    result = _poll(client, config, path, job["task_id"], envelope="data", status="task_status")
    return result["task_result"]["videos" if video else "images"][0]["url"]


def generate_image(config, prompt):
    """Produce one key visual for the product. Merchant-selected photos take priority per screen."""
    kind = config["provider_type"]
    with ai_http.client(120) as client:
        if kind == "joojo":
            image = _joojo(client, config, prompt, limit=24 * MB)
        elif kind == "qlmai":
            url = _qlmai(client, config, prompt, {
                "quality": "standard", "aspect_ratio": config.get("aspect_ratio") or "1:1", "output_count": 1,
            }, "img-2")
            image = _media(client, url, 24 * MB)
        elif kind in {"bailian", "kling"}:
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
        if kind == "joojo":
            seconds = int(video["duration_sec"])
            durations = sorted(config.get("model_spec", {}).get("durations") or [seconds])
            if not 1 <= seconds <= 60:
                raise ValueError("视频时长须为 1 至 60 秒")
            maximum = max(durations)
            remaining, offset, parts = seconds, 0, []
            file_ids = _joojo_upload(client, config)
            while remaining > 0:
                length = maximum if remaining > maximum else next((n for n in durations if n >= remaining), maximum)
                segment = _h3_segment_prompt(prompt, offset, min(seconds, offset + length), seconds) if seconds > maximum else prompt
                parts.append(_joojo(client, config, segment, video={**video, "duration_sec": length}, file_ids=file_ids))
                remaining -= length
                offset += length
            if len(parts) > 1 or offset != seconds:
                from .matrix_media import join_generated_videos
                return join_generated_videos(parts, seconds)
            return parts[0]
        elif kind == "qlmai":
            seconds = int(video["duration_sec"])
            if not 1 <= seconds <= 60:
                raise ValueError("视频时长须为 1 至 60 秒")
            mode = video.get('generation_mode') or ('reference_images' if config.get('reference_paths') else 'text')
            if mode == 'first_last_frame':
                if config.get('default_model') != 'h3-video-frames' or not 4 <= seconds <= 15 or not (config.get('first_frame_path') or config.get('last_frame_path')):
                    raise ValueError('首尾帧必须选择帧图片与原生 4–15 秒时长')
            elif config.get('default_model') == 'h3-video-frames':
                raise ValueError('首尾帧模型必须使用首尾帧方式')
            if mode == 'reference_images' and not 1 <= len(config.get('reference_paths', [])) <= 9:
                raise ValueError('参考图须为 1–9 张')
            config = {**config, 'generation_mode': mode}
            count = 1 if mode == 'first_last_frame' else (seconds + 29) // 30
            lengths = [max(4, seconds // count + (i < seconds % count)) for i in range(count)]
            parts = []
            offset = 0
            for length in lengths:
                segment_prompt = _h3_segment_prompt(prompt, offset, offset + length, seconds) if count > 1 else prompt
                url = _qlmai(client, config, segment_prompt, {
                    "duration": length, "resolution": str(video.get("resolution") or "480p").lower(),
                    "aspect_ratio": video["aspect_ratio"],
                }, "h3-video", optimize_prompt=bool(video.get("optimize_prompt", False)))
                parts.append(_media(client, url, 512 * MB))
                offset += length
            if count > 1 or seconds < 4:
                from .matrix_media import join_generated_videos
                return join_generated_videos(parts, seconds)
            return parts[0]
        elif kind in {"bailian", "kling"}:
            adapter = _bailian if kind == "bailian" else _kling
            url = adapter(client, config, prompt, video)
        elif kind == "jimeng":
            path = "/contents/generations/tasks"
            payload = {"model": config["default_model"], "content": [{"type": "text", "text": prompt}],
                       "ratio": video["aspect_ratio"], "duration": video["duration_sec"], "generate_audio": bool(video.get("generate_audio", False))}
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


def _joojo_upload(client, config):
    ids = []
    for path in config.get("reference_paths", []):
        with Path(path).open("rb") as source:
            with client.stream("POST", config["base_url"] + "/files", headers=ai_http.headers(config),
                               files={"file": (Path(path).name, source)}, follow_redirects=False) as response:
                if response.status_code != 201:
                    raise ValueError("参考图上传失败")
                content = bytearray()
                for chunk in response.iter_bytes():
                    content.extend(chunk)
                    if len(content) > MB:
                        raise ValueError("参考图响应过大")
                file_id = json.loads(content).get("id")
        if not isinstance(file_id, str) or not re.fullmatch(r"[A-Za-z0-9_-]{1,180}", file_id):
            raise ValueError("参考图上传未返回文件编号")
        ids.append(file_id)
    return ids


def _joojo_download(client, config, task_id, result, limit):
    url = result.get("result_url") or config["base_url"] + "/tasks/" + task_id + "/content"
    headers = {} if result.get("result_url") else ai_http.headers(config)
    for _ in range(6):
        ai_http.check_url(url, media=True)
        if httpx.URL(url).scheme != "https":
            raise ValueError("模型产物地址须使用 HTTPS")
        with client.stream("GET", url, headers=headers, follow_redirects=False) as response:
            if response.status_code in {301, 302, 303, 307, 308}:
                location = response.headers.get("location")
                if not location:
                    raise ValueError("产物跳转缺少地址")
                url = str(httpx.URL(url).join(location))
                headers = {}  # Never forward provider headers to redirected storage.
                continue
            response.raise_for_status()
            content = bytearray()
            for chunk in response.iter_bytes():
                content.extend(chunk)
                if len(content) > limit:
                    raise ValueError("模型产物超过大小限制")
            if not content:
                raise ValueError("模型未返回产物")
            return bytes(content)
    raise ValueError("产物跳转次数过多")


def _joojo(client, config, prompt, *, video=None, file_ids=None, limit=512 * MB):
    payload = {"model": config["default_model"], "prompt": prompt,
               "aspect_ratio": (video or config).get("aspect_ratio") or "1:1"}
    if video:
        payload.update(resolution=str(video.get("resolution") or "720p").lower(), duration=video["duration_sec"])
    ids = _joojo_upload(client, config) if file_ids is None else file_ids
    if ids:
        payload["image_file_ids"] = ids
    job = _request(client, config, "/videos/generations" if video else "/images/generations", payload,
                   idempotency_key=str(uuid4()))
    task_id = job.get("task_id") or job.get("id")
    if not isinstance(task_id, str) or not re.fullmatch(r"[A-Za-z0-9_-]{1,180}", task_id):
        raise ValueError("无效的上游任务")
    deadline = time.monotonic() + 600
    while True:
        state, delivery = str(job.get("status", "queued")).lower(), job.get("delivery_status")
        if state == "succeeded" and delivery in ("ready", "refreshable", "", None):
            return _joojo_download(client, config, task_id, job, limit)
        if state not in {"queued", "submitting", "running", "downloading"} and not (state == "succeeded" and delivery == "saving"):
            raise UpstreamTaskFailed("上游任务失败或取消")
        if time.monotonic() >= deadline:
            raise TimeoutError("上游任务超时")
        time.sleep(3)
        job = _request(client, config, "/tasks/" + task_id)


def _h3_segment_prompt(prompt, start, end, total):
    """Clip the editor's contiguous H3 timeline to one native generation (max 30s).

    Unrecognized/manual layouts remain untouched; only complete, valid shot blocks
    are retimed. Prefix instructions and the shared soundscape are preserved.
    """
    natural = r"^(\d+)–(\d+) 秒：([^\r\n]+)"
    structured = r"^\[Shot \d+\] At (\d{2}):(\d{2})\.000, ([^\r\n]+)"
    for pattern, is_structured in ((natural, False), (structured, True)):
        matches = list(re.finditer(pattern, prompt, re.M))
        if not matches:
            continue
        # Only the final contiguous block belongs to the public editor's timeline.
        block = [matches[-1]]
        for match in reversed(matches[:-1]):
            if prompt[match.end():block[0].start()].strip():
                break
            block.insert(0, match)
        starts = [int(m[1]) * 60 + int(m[2]) if is_structured else int(m[1]) for m in block]
        ends = starts[1:] + [total] if is_structured else [int(m[2]) for m in block]
        if (len(block) < 2 or starts[0] != 0 or ends[-1] != total
                or any(a >= b for a, b in zip(starts, ends)) or ends[:-1] != starts[1:]):
            continue
        lines = []
        for match, left, right in zip(block, starts, ends):
            if right <= start or left >= end:
                continue
            local_start, local_end = max(left, start) - start, min(right, end) - start
            if is_structured:
                marker = f"[Shot {len(lines) + 1}] At {local_start // 60:02d}:{local_start % 60:02d}.000, "
            else:
                marker = f"{local_start}–{local_end} 秒："
            lines.append(marker + match[3])
        suffix = prompt[block[-1].end():]
        if end < total:
            # The editor's closing sales line is delivered once, in the final part.
            suffix = re.sub(r'^店主 \(S1\) 用[^\n]*说：“[^\n]*”[。]?\r?\n?', '', suffix, flags=re.M)
        return prompt[:block[0].start()] + "\n".join(lines) + suffix
    return prompt


def _qlmai_upload(client, config, path):
    from .creative_capabilities import image_info
    path = Path(path)
    info = image_info(path, qlmai=True)
    content = path.read_bytes()
    upload = _request(client, config, '/uploads', {
        'filename': path.name, 'content_type': info['content_type'],
        'byte_length': len(content), 'sha256': hashlib.sha256(content).hexdigest(),
    })
    asset_id = upload.get('asset_id')
    if not isinstance(asset_id, str) or not re.fullmatch(r'[A-Za-z0-9_-]{1,180}', asset_id):
        raise ValueError('上传未返回有效素材编号')
    if upload.get('reused') and upload.get('state') == 'READY':
        return asset_id
    target = upload.get('upload') or {}
    url = ai_http.check_url(target.get('url'), media=True)
    headers = {k: v for k, v in (target.get('headers') or {}).items()
               if k.lower() not in ('authorization', 'cookie', 'proxy-authorization', 'host')}
    headers.setdefault('Content-Type', info['content_type'])
    request = client.build_request('PUT', url, content=content, headers=headers)
    for key in ('authorization', 'cookie', 'proxy-authorization'):
        request.headers.pop(key, None)
    request.extensions['public_media'] = True
    response = client.send(request, stream=True, follow_redirects=False)
    try:
        if response.status_code not in (200, 201, 204):
            raise ValueError('图片上传失败')
    finally:
        response.close()
    completed = _request(client, config, f'/uploads/{asset_id}/complete', {})
    if completed.get('state') != 'READY' or completed.get('asset_id', asset_id) != asset_id:
        raise ValueError('上传素材尚未就绪')
    return asset_id


def _qlmai(client, config, prompt, parameters, default_model, *, optimize_prompt=False):
    """Native asynchronous protocol: https://www.qlmai.com/developers."""
    payload = {"model": config.get("default_model") or default_model,
               "prompt": prompt, "parameters": parameters, "optimize_prompt": bool(optimize_prompt)}
    mode = config.get('generation_mode', 'text')
    if mode == 'first_last_frame':
        payload['mode'] = 'frames_to_video'
        payload['inputs'] = [{'asset_id': _qlmai_upload(client, config, config[key]), 'role': role}
                             for key, role in (('first_frame_path', 'first_frame'), ('last_frame_path', 'last_frame')) if config.get(key)]
    elif mode == 'reference_images':
        payload['mode'] = 'image_to_video'
        payload['inputs'] = [{'asset_id': _qlmai_upload(client, config, path), 'role': 'reference_image'}
                             for path in config.get('reference_paths', [])]
    job = _request(client, config, '/generations', payload, idempotency_key=uuid4().hex)
    task_id = job.get("id")
    if not isinstance(task_id, str) or not re.fullmatch(r"[A-Za-z0-9_-]{1,180}", task_id):
        raise ValueError("无效的上游任务")
    deadline = time.monotonic() + 600
    while True:
        state = str(job.get("status", "")).lower()
        if state in {"succeeded", "completed"}:
            outputs = job.get("outputs") or []
            if not outputs or not outputs[0].get("download_url"):
                raise ValueError("上游任务未返回产物")
            return outputs[0]["download_url"]
        if state not in {
            "pending", "queued", "running", "processing", "submitted", "in_progress",
            "generating", "starting", "preparing", "rendering", "optimizing",
        }:
            raise ValueError("上游任务失败或取消")
        if time.monotonic() >= deadline:
            raise TimeoutError("上游任务超时")
        time.sleep(5)
        job = _request(client, config, "/generations/" + task_id)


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
                [resolve_binary("ffmpeg"), "-v", "error", *_READ_FLAGS,
                 "-f", "wav", "-i", str(candidate), "-f", "null", "-"],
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
