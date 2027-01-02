"""Bailian asynchronous file transcription, with bounded local audio preparation."""
import json
import os
import re
import subprocess
import tempfile
import time
from contextlib import contextmanager
from pathlib import Path
from urllib.parse import urlencode
from uuid import uuid4

from . import ai_http, ai_providers, assets, media_tools
from .media_parser import fetch

DEFAULT_MODEL = 'qwen3-asr-flash-filetrans'
DEFAULT_BASE = 'https://dashscope.aliyuncs.com/api/v1'


def extract_audio(source, target):
    binary = media_tools.resolve_binary('ffmpeg')
    if not binary:
        raise ValueError('未找到 FFmpeg，无法抽取音轨')
    subprocess.run([binary, '-nostdin', '-y', '-v', 'error', '-protocol_whitelist', 'file,pipe',
                    '-i', str(source), '-vn', '-ac', '1', '-ar', '16000', '-codec:a', 'libmp3lame',
                    '-b:a', '48k', str(target)], check=True, capture_output=True, timeout=180)
    if not target.exists() or not 0 < target.stat().st_size <= 200 * 1024 * 1024:
        raise ValueError('音轨为空或超过大小限制')


@contextmanager
def audio_url(config, source):
    source = source if isinstance(source, dict) else (
        {'file_url': str(source)} if str(source).startswith(('https://', 'http://')) else {'path': source})
    storage = config.get('storage') or {}
    oss = assets.oss_storage
    key = None
    with tempfile.TemporaryDirectory(prefix='viral-asr-') as folder:
        try:
            if source.get('path'):
                path = Path(folder) / 'audio.mp3'
                extract_audio(Path(source['path']), path)
                if oss.is_configured(storage):
                    key = f"asr-temp/{config['merchant_id']}/{uuid4().hex}.mp3"
                    endpoint = oss.normalize_endpoint(storage['oss_endpoint'], storage['oss_bucket'])
                    url = oss.build_virtual_host_url(storage['oss_bucket'], endpoint, key)
                    ai_http.check_url(url, media=True)
                    auth, date = oss.sign_oss_v1_request('PUT', storage['oss_bucket'], key,
                        access_key_id=storage['oss_access_key_id'], access_key_secret=storage['oss_access_key_secret'],
                        content_type='audio/mpeg')
                    with ai_http.client(60) as client, path.open('rb') as stream:
                        response = client.put(url, content=stream, headers={'Authorization': auth, 'Date': date,
                            'Content-Type': 'audio/mpeg', 'Content-Length': str(path.stat().st_size)}, follow_redirects=False)
                        response.raise_for_status()
                    expires = str(int(time.time()) + 3600)
                    auth, _ = oss.sign_oss_v1_request('GET', storage['oss_bucket'], key,
                        access_key_id=storage['oss_access_key_id'], access_key_secret=storage['oss_access_key_secret'], date_gmt=expires)
                    yield url + '?' + urlencode({'OSSAccessKeyId': storage['oss_access_key_id'],
                        'Expires': expires, 'Signature': auth.split(':', 1)[1]})
                    return
            file_url = source.get('file_url')
            if not file_url:
                raise ValueError('本地素材转写需要配置阿里云 OSS，或重新解析获取可用公网音视频地址')
            yield ai_http.check_url(file_url, media=True)
        finally:
            if key:
                # Temporary audio is never exposed in studio views or retained after polling.
                try:
                    auth, date = oss.sign_oss_v1_request('DELETE', storage['oss_bucket'], key,
                        access_key_id=storage['oss_access_key_id'], access_key_secret=storage['oss_access_key_secret'])
                    with ai_http.client(20) as client:
                        client.delete(url, headers={'Authorization': auth, 'Date': date}, follow_redirects=False).raise_for_status()
                except Exception:
                    assets.log.warning('ASR 临时音轨清理失败，请检查 OSS 生命周期规则')


def parse_transcript(payload):
    texts, segments = [], []
    for transcript in payload.get('transcripts', []):
        if transcript.get('channel_id', 0) != 0:
            continue
        sentences = transcript.get('sentences') or []
        content = transcript.get('text') or ''.join(str(s.get('text') or '') for s in sentences)
        if content.strip():
            texts.append(content.strip())
        for sentence in sentences:
            start, end = int(sentence['begin_time']), int(sentence['end_time'])
            if start < 0 or end < start:
                raise ValueError('转写时间戳格式错误')
            segments.append({'start_ms': start, 'end_ms': end, 'text': str(sentence['text'])})
    if not texts:
        raise ValueError('转写结果为空，请检查素材中是否包含人声')
    text = '\n'.join(texts)
    if len(text) > 8000:
        raise ValueError('转写原稿超过工作室 8000 字限制，请裁剪素材后重试')
    return {'original_text': text, 'transcript_segments': sorted(segments, key=lambda s: s['start_ms']), 'provider': 'bailian'}


def transcribe(config, audio_source):
    base = config.get('base_url') or DEFAULT_BASE
    key = config.get('api_key') or (os.getenv('DASHSCOPE_API_KEY', '')
        if base.rstrip('/') == DEFAULT_BASE and not config.get('key_requires_update') else '')
    offline = os.getenv('LAIKE_OFFLINE') == '1'
    if offline or not key or config.get('provider_type') == 'local_demo':
        if ai_providers.demo_environment() and config.get('fallback_to_local_demo', False):
            text = '这是演示转写原稿。配置千问语音识别服务后，将显示素材中的真实口播内容。'
            return {'original_text': text, 'transcript_segments': [{'start_ms': 0, 'end_ms': 5000, 'text': text}], 'provider': 'mock', 'demo': True}
        raise ValueError('请配置可用的千问 ASR 密钥并关闭离线模式')
    if config.get('provider_type', 'bailian') != 'bailian':
        raise ValueError('语音识别通道请使用阿里云百炼')
    base = ai_http.check_url(base).rstrip('/')
    headers = {**config.get('extra_headers', {}), 'Authorization': 'Bearer ' + key}
    with audio_url(config, audio_source) as file_url, ai_http.client(30) as client:
        response = client.post(base + '/services/audio/asr/transcription',
            headers={**headers, 'X-DashScope-Async': 'enable'},
            json={'model': config.get('default_model') or DEFAULT_MODEL, 'input': {'file_url': file_url},
                  'parameters': {'channel_id': [0], 'enable_itn': True, 'enable_words': True}}, follow_redirects=False)
        response.raise_for_status()
        task_id = response.json().get('output', {}).get('task_id', '')
        if not re.fullmatch(r'[A-Za-z0-9_-]{1,200}', task_id):
            raise ValueError('语音识别未返回有效任务编号')
        deadline = time.monotonic() + 240
        for _ in range(120):
            if time.monotonic() >= deadline:
                break
            response = client.get(base + '/tasks/' + task_id, headers=headers, follow_redirects=False)
            response.raise_for_status()
            output = response.json().get('output', {})
            status = output.get('task_status')
            if status == 'SUCCEEDED':
                results = output.get('results') or [output]
                transcripts = []
                for result in results:
                    if result.get('subtask_status') in {'FAILED', 'CANCELED'}:
                        raise ValueError('语音识别子任务失败')
                    # Fresh credential-free client, including on redirected result downloads.
                    with ai_http.client(30) as download:
                        raw, _ = fetch(download, result['transcription_url'], 10 * 1024 * 1024)
                    transcripts.extend(json.loads(raw).get('transcripts', []))
                return parse_transcript({'transcripts': transcripts})
            if status not in {'PENDING', 'RUNNING'}:
                raise ValueError('语音识别任务失败，请检查素材与通道配置')
            time.sleep(2)
        raise TimeoutError('语音识别等待超时，请稍后重试')
