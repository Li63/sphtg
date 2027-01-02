"""Public media extraction and isolated staging; never solve access challenges."""
import json
import os
import re
import tempfile
import subprocess
import time
from contextlib import contextmanager
from uuid import uuid4
from html import unescape
from html.parser import HTMLParser
from pathlib import Path
from urllib.parse import parse_qs, unquote, urljoin, urlsplit

import httpx

from . import ai_http, assets
from .core import fail

MB = 1024 * 1024
DEFAULT_VIDEO_BYTES = 200 * MB


def link_video_limit(platform):
    """Douyin imports stream to disk. Keep upload and in-memory limits separate."""
    if platform == 'douyin':
        value = os.getenv('LAIKE_DOUYIN_IMPORT_MB', '512').strip()
        if value in ('200', '512', '1024'):
            return int(value) * MB
    return DEFAULT_VIDEO_BYTES


PLATFORMS = {
    'douyin': ('douyin.com', 'iesdouyin.com'),
    'xiaohongshu': ('xiaohongshu.com', 'xhslink.com', 'r.rednote.com'),
    'kuaishou': ('kuaishou.com', 'gifshow.com', 'chenzhongtech.com'),
    'weixin': ('channels.weixin.qq.com', 'finder.video.qq.com', 'weixin.qq.com'),
    'bilibili': ('bilibili.com', 'b23.tv', 'bili2233.cn', 'bili22.cn', 'bili23.cn', 'bili33.cn'),
}
FALLBACK = '暂未取得可用的完整素材，已保留原有素材与口播。可选二级付费解析默认关闭；请直接上传本地音视频/图片或粘贴原稿。如页面要求验证或登录，请先在平台自行处理。'
PUBLIC_HEADERS = {
    'User-Agent': 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1',
    'Accept': 'text/html,application/xhtml+xml,application/json;q=0.9,*/*;q=0.8',
    'Accept-Language': 'zh-CN,zh;q=0.9',
}
DESKTOP_UA = 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36'


class UserActionRequired(ValueError):
    """A genuine login/challenge must stop the entire fallback chain."""


class ParseStageError(ValueError):
    def __init__(self, stage, message):
        super().__init__(message)
        self.stage = stage


class MediaLimitError(ParseStageError):
    """Size known from a response header or local file, or unknown for a stream."""
    def __init__(self, size=None, limit=None):
        super().__init__('size_limit', '素材超过大小限制')
        self.size = size
        self.limit = limit


def needs_user_action(html):
    # Script identifiers (e.g. captcha.js) alone are not an access challenge.
    visible = re.sub(r'<script\b[^>]*>[\s\S]*?</script>|<style\b[^>]*>[\s\S]*?</style>', '', html, flags=re.I)
    visible = re.sub(r'<[^>]+>', ' ', visible)
    visible = re.sub(r'登录后查看(?:更多|全部)?评论', '', visible)
    return bool(re.search(r'请.{0,16}(?:滑块|验证码|安全验证|完成验证)|(?:登录后|登录才能|请先登录).{0,12}(?:查看|继续|访问)|verify\s+(?:you are|your identity)|sign in to (?:continue|view)', visible, re.I))


def platform_for(url):
    host = (urlsplit(url).hostname or '').lower()
    return next((platform for platform, domains in PLATFORMS.items() if any(host == d or host.endswith('.' + d) for d in domains)), '')


def configure_client(client, platform, config):
    from .media_parser_local import cookie_pairs, REFERERS
    client.headers.update({'Referer': REFERERS.get(platform, '')})
    for domain in PLATFORMS.get(platform, ()):
        for name, value in cookie_pairs(config.get('cookies', {}).get(platform, '')):
            client.cookies.set(name, value, domain='.' + domain, path='/')
    return client


def share_topic(value):
    """Keep the user's topic when a public page cannot supply the original copy."""
    text = re.sub(r'https?://[^\s<>]+', ' ', value, flags=re.I)
    if '抖音' in value:
        # Remove the copy code only after the URL. English words in the title are content.
        link = re.search(r'https?://[^\s<>]+', value, re.I)
        if link and re.fullmatch(r'[\sA-Za-z@.:/0-9_-]*', value[link.end():]):
            text = value[:link.start()]
        text = re.sub(r'^[^\u4e00-\u9fff]{0,60}复制(?:此链接|链接|口令)?[，,\s]*打开抖音[，,\s]*(?:看看|查看)?', '', text)
        text = re.sub(r'^\s*【[^】]*的作品】\s*', '', text)
    text = re.sub(r'(?:复制此链接|复制打开|打开抖音|打开快手|打开小红书|打开哔哩哔哩|长按复制).*$', '', text)
    return ' '.join(text.split()).strip(' ，。；！')[:8000]


def clean_video_url(value):
    # Only normalize the publicly advertised Douyin playback path, never execute
    # page scripts, supply cookies, solve challenges, or reconstruct signed URLs.
    host = (urlsplit(value).hostname or '').lower()
    if (host == 'player.bilibili.com' or host.endswith('.player.bilibili.com')
            or unquote(urlsplit(value).path).lower().endswith(('.html', '.htm', '.shtml'))):
        return ''
    if host in ('douyin.com', 'iesdouyin.com') or host.endswith(('.douyin.com', '.iesdouyin.com')):
        return value.replace('/playwm/', '/play/')
    return value


def share_url(value):
    matches = re.findall(r'https?://[^\s<>"，。；！、）】》」“”‘’\u200b]+', value, flags=re.I)
    for match in matches:
        url = match.rstrip('，。；！、）】)>.,;!\'')
        host = (urlsplit(url).hostname or '').lower()
        if platform_for(url) == 'douyin':
            url = unescape(url.split('#', 1)[0])
            url = re.split(r'(?:复制(?:此|打开)|打开抖音|长按复制)', url)[0]
        for platform, domains in PLATFORMS.items():
            if any(host == d or host.endswith('.' + d) for d in domains):
                ai_http.check_url(url, media=True, share_entry=True)
                return url, platform
    raise ValueError('请粘贴抖音、小红书、快手、视频号或 B 站公开分享链接')


@contextmanager
def public_stream(client, method, url, *, headers=None, allow_credentials=True, share_entry=False, **kwargs):
    """Apply policy after HTTPX merges its default headers and domain cookie jar."""
    request = client.build_request(method, url, headers=headers, **kwargs)
    request.extensions.update(public_media=True, share_entry=share_entry)
    for key in ('authorization', 'proxy-authorization'):
        request.headers.pop(key, None)
    if not allow_credentials or urlsplit(url).scheme != 'https':
        request.headers.pop('cookie', None)
    response = client.send(request, stream=True, follow_redirects=False)
    try:
        yield response
    finally:
        response.close()


def fetch(client, url, limit, sink=None, *, progress=None, resume=None):
    """Bound decompressed bytes and validate every redirect; Cookie jars stay scoped."""
    initial_host = urlsplit(url).hostname
    credentials = True
    for hop in range(6):
        entry = hop == 0 and sink is None and ai_http.is_share_entry(url)
        ai_http.check_url(url, media=True, share_entry=entry)
        credentials = credentials and urlsplit(url).hostname == initial_host and urlsplit(url).scheme == 'https'
        headers = {**PUBLIC_HEADERS}
        if platform_for(url) == 'bilibili':
            headers['User-Agent'] = DESKTOP_UA
        with public_stream(client, 'GET', url, headers=headers, allow_credentials=credentials, share_entry=entry) as response:
            if response.status_code in (301, 302, 303, 307, 308):
                location = response.headers.get('location')
                if not location:
                    raise ValueError('重定向缺少地址')
                url = urljoin(url, location).split('#', 1)[0]
                continue
            if response.is_error:
                preview = b''
                for chunk in response.iter_bytes(8192):
                    preview += chunk
                    if len(preview) >= 65536:
                        break
                if needs_user_action(preview.decode('utf-8', errors='replace')):
                    raise UserActionRequired('远程页面要求验证或登录')
                response.raise_for_status()
            if response.status_code != 200:
                raise ValueError('媒体下载未返回完整文件（HTTP 200）')
            length_header = response.headers.get('content-length', '').strip()
            content_length = int(length_header) if re.fullmatch(r'[0-9]+', length_header) else None
            if content_length is not None and content_length > limit:
                if sink is None:
                    raise ParseStageError('public_extract', '分享页面过大')
                raise MediaLimitError(content_length, limit)
            if resume and sink is not None:
                from .media_parser_resume import transfer
                if transfer(client, response, url, headers, sink, content_length, *resume, progress):
                    return b'', url
            total, chunks, preview = 0, [], b''
            # A compressed response's Content-Length counts transfer bytes only.
            expected = None if response.headers.get('content-encoding') else content_length
            for chunk in response.iter_bytes(64 * 1024):
                if len(preview) < 65536:
                    preview += chunk[:65536 - len(preview)]
                    if needs_user_action(preview.decode('utf-8', errors='replace')):
                        raise UserActionRequired('远程页面要求验证或登录')
                if sink is not None and total == 0:
                    prefix = chunk.lstrip().lower()
                    content_type = response.headers.get('content-type', '').lower()
                    if ('text/html' in content_type or 'application/json' in content_type
                            or prefix.startswith((b'<!doctype html', b'<html', b'<body', b'{', b'['))):
                        if needs_user_action(chunk.decode('utf-8', errors='replace')):
                            raise UserActionRequired('媒体下载要求验证或登录')
                        raise ValueError('媒体地址返回了网页或错误信息，未取得媒体文件')
                total += len(chunk)
                if total > limit:
                    if sink is None:
                        raise ParseStageError('public_extract', '分享页面过大')
                    raise MediaLimitError(limit=limit)
                if sink is not None:
                    sink.write(chunk)
                    if progress:
                        progress('download', total, expected)
                else:
                    chunks.append(chunk)
            if not total:
                raise ValueError('远程内容为空')
            # Content-Length describes transfer bytes; iter_bytes may decompress them.
            # Buffered responses have no transport counter, so use their body size.
            downloaded = response.num_bytes_downloaded or total
            if content_length is not None and downloaded != content_length:
                raise ValueError('媒体下载不完整，实际大小与 Content-Length 不一致')
            return b''.join(chunks), url
    raise ValueError('分享链接跳转次数过多')


class Page(HTMLParser):
    def __init__(self):
        super().__init__(convert_charrefs=True)
        self.meta, self.scripts, self.videos = {}, [], []
        self.current = None

    def handle_starttag(self, tag, attrs):
        attrs = dict(attrs)
        if tag == 'meta':
            self.meta[attrs.get('property') or attrs.get('name')] = attrs.get('content', '')
        if tag == 'script':
            self.current = []
        if tag in ('video', 'source') and attrs.get('src'):
            self.videos.append(attrs['src'])
        if tag == 'video' and attrs.get('poster'):
            self.meta.setdefault('og:image', attrs['poster'])

    def handle_data(self, data):
        if self.current is not None:
            self.current.append(data)

    def handle_endtag(self, tag):
        if tag == 'script' and self.current is not None:
            self.scripts.append(''.join(self.current))
            self.current = None


def _url(value, *, video=False):
    if isinstance(value, str):
        value = unescape(value)
        if value.startswith('//'):
            value = 'https:' + value
        return (clean_video_url(value) if video else value) if value.startswith(('https://', 'http://')) else ''
    if isinstance(value, list):
        return next((url for item in value if (url := _url(item, video=video))), '')
    if isinstance(value, dict):
        for key in ('original', 'urlDefault', 'url', 'url_list', 'urlList', 'masterUrl', 'playUrl', 'baseUrl', 'base_url', 'src', 'infoList'):
            if url := _url(value.get(key), video=video):
                return url
    return ''


def metadata(payload):
    result = {'title': '', 'copy_text': '', 'video_url': '', 'cover_url': '', 'image_urls': [], 'source_audio_url': ''}
    def walk(value, depth=0):
        if depth > 35:
            return
        if isinstance(value, list):
            for item in value[:500]:
                walk(item, depth + 1)
        elif isinstance(value, dict):
            for key in ('title', 'name'):
                if isinstance(value.get(key), str) and not result['title']:
                    result['title'] = value[key][:500]
            for key in ('desc', 'description', 'copy_text', 'caption'):
                if isinstance(value.get(key), str) and not result['copy_text']:
                    result['copy_text'] = value[key][:8000]
            for key in ('video_url', 'play_addr', 'playAddr', 'playUrl', 'play_url', 'contentUrl', 'videoResource', 'mainMvUrls', 'masterUrl', 'backupUrls'):
                if not result['video_url']:
                    result['video_url'] = _url(value.get(key), video=True)
            if isinstance(value.get('video'), str):
                result['video_url'] = result['video_url'] or _url(value['video'], video=True)
            if value.get('mediaType') == 4:
                result['video_url'] = result['video_url'] or _url(value.get('url'), video=True)
            if value.get('mediaType') == 2 and (image := _url(value.get('url'))):
                if image not in result['image_urls']:
                    result['image_urls'].append(image)
            for key in ('cover_url', 'cover', 'origin_cover', 'thumbnailUrl', 'pic', 'poster', 'coverUrls'):
                result['cover_url'] = result['cover_url'] or _url(value.get(key))
            for key in ('source_audio_url', 'audio_url', 'audioUrl'):
                result['source_audio_url'] = result['source_audio_url'] or _url(value.get(key))
            for key in ('images', 'imageList', 'image_list', 'image_urls'):
                if isinstance(value.get(key), list):
                    for item in value[key]:
                        url = _url(item)
                        if url and url not in result['image_urls']:
                            result['image_urls'].append(url)
            # Bilibili's progressive durl is a complete media file; DASH video-only
            # tracks are deliberately not advertised as complete videos.
            if isinstance(value.get('durl'), list) and not result['video_url']:
                if len(value['durl']) == 1:
                    result['video_url'] = _url(value['durl'], video=True)
            for key, item in value.items():
                if key not in ('user', 'author', 'recommendations', 'related', 'comments', 'dash', 'images', 'imageList', 'image_list', 'image_urls'):
                    walk(item, depth + 1)
    walk(payload)
    result['video_url'] = clean_video_url(result['video_url'])
    if len(result['image_urls']) > 100:
        raise ValueError('图集数量超过限制')
    result['content_type'] = 'video' if result['video_url'] else 'image_set'
    return result


def page_metadata(html, final_url):
    page = Page()
    page.feed(html)
    documents = []
    decoder = json.JSONDecoder()
    for script in page.scripts:
        candidates = [script.strip()]
        for match in re.finditer(r'(?:__INITIAL_STATE__|INIT_STATE|__APOLLO_STATE__|_ROUTER_DATA|RENDER_DATA|__NEXT_DATA__|__playinfo__)\s*=\s*', script):
            candidates.append(script[match.end():].lstrip())
        for candidate in candidates:
            # Normalize only the JS undefined token, never execute page code.
            candidate = re.sub(r'(?<=[,:])\s*undefined(?=\s*[,}\]])', 'null', candidate)
            try:
                documents.append(decoder.raw_decode(candidate)[0])
            except (ValueError, RecursionError):
                try:
                    documents.append(json.loads(unquote(candidate)))
                except (ValueError, RecursionError):
                    pass
    from .parsers import ADAPTERS
    platform = platform_for(final_url)
    adapter = ADAPTERS.get(platform)
    result = adapter.extract(documents, final_url) if adapter else metadata(documents)
    result.setdefault('video_candidates', [result['video_url']] if result['video_url'] else [])
    if platform == 'douyin':
        # Feed players, recommendations and slide soundtracks are not the selected video.
        expected = adapter.work_id(final_url)
        og_id = adapter.work_id(page.meta.get('og:url', ''))
        if expected and og_id and og_id != expected and not result.get('_matched_id'):
            result = {**metadata({}), 'video_candidates': [], '_mismatch': True}
        if result.get('_mismatch'):
            page.meta.clear()
        if (result.get('_mismatch') or result['image_urls'] or adapter.is_gallery(final_url)
                or result['video_candidates'] or len(set(page.videos)) > 1
                or (expected and not re.search(r'/video/[0-9]+/?$', urlsplit(final_url).path))):
            page.videos.clear()
            page.meta.pop('og:video', None)
            page.meta.pop('og:video:url', None)
        if not result.get('video_candidates'):
            page.videos = [v for v in page.videos if not v.startswith(('blob:', 'data:'))]
    result['author'] = page.meta.get('author', '')
    result['title'] = result['title'] or page.meta.get('og:title', '')
    result['copy_text'] = result['copy_text'] or page.meta.get('og:description', '')
    result['cover_url'] = result['cover_url'] or page.meta.get('og:image', '')
    result['video_url'] = next((url for candidate in (
        result['video_url'], page.meta.get('og:video:url'), page.meta.get('og:video'), *page.videos
    ) if candidate and (url := _url(urljoin(final_url, candidate), video=True))), '')
    result['video_url'] = clean_video_url(result['video_url'])
    if platform == 'douyin':
        result['video_url'] = adapter.media_url(result['video_url'])
    if result['video_url'] and result['video_url'] not in result['video_candidates']:
        result['video_candidates'].append(result['video_url'])
    for key in ('video_url', 'cover_url'):
        if result[key]:
            result[key] = urljoin(final_url, result[key])
    result['content_type'] = 'image_set' if result['image_urls'] and not result['video_url'] else 'video'
    result['_page_url'] = final_url
    if not (result['video_url'] or result['image_urls']) and needs_user_action(html):
        raise UserActionRequired('页面需要您自行完成验证或登录，请上传本地素材继续')
    return result


def find_values(value, key, depth=0):
    if depth > 35:
        return []
    if isinstance(value, list):
        return [found for child in value[:500] for found in find_values(child, key, depth + 1)]
    if isinstance(value, dict):
        return ([value[key]] if key in value else []) + [found for k, child in value.items() if k != key for found in find_values(child, key, depth + 1)]
    return []


def target_document(documents, target, id_keys, map_key=None):
    if map_key:
        maps = find_values(documents, map_key)
        if maps:
            return next((item[target].get('note', item[target]) for item in maps if isinstance(item, dict) and target in item), {})
    identified = []
    def walk(value, depth=0):
        if depth > 35:
            return
        if isinstance(value, dict):
            if any(key in value for key in id_keys):
                identified.append(value)
            for child in value.values():
                walk(child, depth + 1)
        elif isinstance(value, list):
            for child in value[:500]:
                walk(child, depth + 1)
    walk(documents)
    return next((value for value in identified if any(str(value.get(key)) == target for key in id_keys)), {}) if identified else documents


def public_page(client, url):
    from .parsers import ADAPTERS
    douyin = ADAPTERS['douyin'] if platform_for(url) == 'douyin' else None
    if douyin and douyin.work_id(url) and not re.search(r'/(?:video|note|slides)/[0-9]+/?$', urlsplit(url).path):
        # In particular, /jingxuan?modal_id=... is a feed, not a work detail.
        url = douyin.detail_url(url)
    raw, final_url = fetch(client, url, 5 * MB)
    html = raw.decode('utf-8', errors='replace')
    if douyin:
        if needs_user_action(html):
            raise UserActionRequired('平台要求验证或登录')
        douyin.check_destination(url, final_url)
    result = page_metadata(html, final_url)
    adapter = ADAPTERS.get(platform_for(final_url))
    if adapter and hasattr(adapter, 'supplement'):
        try:
            result = adapter.supplement(client, final_url, result)
        except UserActionRequired:
            raise
        except (ValueError, OSError, httpx.HTTPError):
            pass
    result['content_type'] = 'image_set' if result['image_urls'] and not result['video_url'] else 'video'
    return result


def paid_parse(client, url, platform, config):
    base = ai_http.check_url(config['base_url']).rstrip('/')
    headers = {'Authorization': 'Bearer ' + (config.get('api_key') or '')}
    provider = config.get('provider', 'custom_json')
    if provider == 'tikhub':
        # A full API endpoint can be supplied for provider-specific platform routes.
        if urlsplit(base).path in ('', '/'):
            if platform != 'douyin':
                raise ValueError('请配置该平台的 TikHub 完整解析接口地址')
            base += '/api/v1/douyin/web/fetch_one_video_by_share_url'
        method, options = 'GET', {'params': {'share_url': url}, 'headers': headers}
    elif provider == 'jizhile':
        method, options = 'GET', {'params': {'url': url, 'key': config.get('api_key') or ''}}
    else:
        method, options = 'POST', {'json': {'url': url, 'platform': platform}, 'headers': headers}
    with client.stream(method, base, **options, follow_redirects=False) as response:
        response.raise_for_status()
        chunks, size = [], 0
        for chunk in response.iter_bytes(64 * 1024):
            size += len(chunk)
            if size > 5 * MB:
                raise ValueError('解析结果过大')
            chunks.append(chunk)
        return metadata(json.loads(b''.join(chunks)))


def diagnostic(result, *, engine='http', status=None, error_code='', stage=''):
    complete = bool(result.get('video_url') or result.get('image_urls') or result.get('_dash') or result.get('local_video'))
    status = status or ('full_success' if complete else 'metadata_only' if result.get('title') or result.get('copy_text') else 'failed')
    action = {
        'target_mismatch': '页面返回的作品与分享链接不符。请在目标作品中点分享，重新复制链接。',
        'network': '解析服务未连接到媒体平台，请检查服务端网络后重试。',
        'timeout': '读取或校验视频超时，请稍后重试或上传本地文件。',
        'size_limit': f"单条视频上限为 {link_video_limit(result.get('platform')) // MB} MB，图片上限为 20 MB。请换用较小的素材。",
        'storage_limit': '素材库剩余空间不足，请释放空间或换用较小的素材。',
        'interrupted': '长视频下载中断。请在一小时内用同一链接重试，系统将核对文件并尝试续传。',
        'public_extract': '未取得目标作品的公开素材，请确认链接可公开播放，或上传已获授权的原文件。',
        'download': '媒体地址未返回完整文件，请重新复制最新分享链接或上传原文件。',
        'decode_verify': '视频未通过完整性检查，请换用完整的原始视频。',
        'link_check': '未识别到有效的分享链接，请粘贴完整作品链接。',
    }.get(stage, '请上传本地素材，或自行在平台完成验证后重试')
    return {**result, 'trace_id': result.get('trace_id') or uuid4().hex, 'status': status,
            'failed_stage': stage, 'error_code': error_code, 'source_engine': engine,
            'attempts': result.get('attempts', []), 'warnings': result.get('warnings', []),
            'next_action': '' if status == 'full_success' else action,
            'fallback_tip': '' if status == 'full_success' else FALLBACK}


def parse_link(value, config, *, start_tier=1):
    from .media_parser_local import network_client
    url, platform = share_url(value)
    result = {'title': '', 'copy_text': '', 'content_type': 'video', 'video_url': '', 'image_urls': [], 'cover_url': '', 'source_audio_url': '', 'platform': platform, 'parser_tier': 3}
    stage = 'public_extract'
    with network_client(config, config.get('timeout_sec', 20)) as client:
        configure_client(client, platform, config)
        for tier in range(start_tier, 3):
            if tier == 2 and not config.get('enabled'):
                break
            if tier == 1 and not config.get('http_enabled', True):
                continue
            try:
                parsed = public_page(client, url) if tier == 1 else paid_parse(client, url, platform, config)
                if parsed['video_url'] or parsed['image_urls'] or parsed.get('_dash'):
                    return diagnostic({**parsed, 'platform': platform, 'parser_tier': tier}, engine='http' if tier == 1 else 'commercial')
                result.update(parsed)
                if parsed.get('_mismatch'):
                    stage = 'target_mismatch'
            except UserActionRequired:
                result['copy_text'] = result['copy_text'] or share_topic(value)
                return diagnostic(result, status='needs_user_action', error_code='verification_required', stage='verification_required')
            except ParseStageError as exc:
                stage = exc.stage
            except (httpx.TimeoutException, TimeoutError):
                stage = 'timeout'
            except (httpx.NetworkError, OSError):
                stage = 'network'
            except (ValueError, TypeError, KeyError, RecursionError, httpx.HTTPError):
                continue
    result['copy_text'] = result['copy_text'] or share_topic(value) or result['title']
    return diagnostic(result, error_code='media_unavailable', stage=stage)


def persist(db, user, result):
    config = assets.oss_config(db)
    remaining = user.merchant.storage_limit_mb * MB - user.merchant.used_bytes - user.merchant.reserved_bytes
    saved, created = prepare_assets(user.merchant_id, remaining, result, config)
    try:
        return register_assets(db, user.merchant, saved, created)
    except BaseException:
        for row in created:
            assets.discard_staged(row, config)
        raise


def register_assets(db, merchant, saved, created):
    for row in created:
        assets.register_asset(db, merchant, row)
    return {**saved, 'video_asset_id': saved['video_asset_id'].id if saved['video_asset_id'] else None,
        'cover_asset_id': saved['cover_asset_id'].id if saved['cover_asset_id'] else None,
        'image_asset_ids': [row.id for row in saved['image_asset_ids']]}


def _check_video(path, max_bytes=DEFAULT_VIDEO_BYTES):
    from .media_parser_local import validate_video
    if os.getenv('LAIKE_OFFLINE') != '1':
        try:
            validate_video(path, max_bytes=max_bytes)
        except ParseStageError:
            raise
        except subprocess.TimeoutExpired as exc:
            raise ParseStageError('timeout', '视频完整性检查超时') from exc
        except (ValueError, ArithmeticError) as exc:
            raise ParseStageError('decode_verify', '视频完整性校验失败') from exc


def _stream_candidate(client, candidate, limit, path, progress, resume):
    from .media_parser_resume import TransferInterrupted
    previous = 0
    for attempt in range(4):
        try:
            with path.open('wb') as output:
                fetch(client, candidate, limit, output, progress=progress, resume=resume)
            return
        except TransferInterrupted as exc:
            if not resume or attempt == 3 or exc.offset <= previous:
                raise ParseStageError('interrupted', '长视频传输中断') from exc
            previous = exc.offset
            if progress:
                progress('reconnecting', previous)
            time.sleep(2 ** attempt)


def _download_file(client, path, url, limit, kind, result, saved, progress=None, resume=None):
    local = result.get('local_video') if kind == 'video' else None
    sources = [url]
    if kind == 'video':
        sources.extend([result.get('video_url'), *result.get('video_candidates', [])])
    last_error = limit_error = None
    for candidate in dict.fromkeys(filter(None, sources)):
        try:
            if candidate == local:
                source = Path(local)
                if not source.is_file() or source.is_symlink() or not source.stat().st_size:
                    raise ValueError('本地媒体无效')
                if source.stat().st_size > limit:
                    raise MediaLimitError(source.stat().st_size, limit)
            else:
                source = path
                if progress:
                    progress('download')
                _stream_candidate(client, candidate, limit, path, progress, resume)
            if kind == 'video':
                if progress:
                    progress('decode_verify')
                _check_video(source, limit)
                # ASR must use the candidate that actually passed decoding.
                if not result.get('source_audio_url'):
                    saved['source_audio_url'] = '' if candidate == local else candidate
                if candidate != local:
                    result['video_url'] = candidate
            return source
        except UserActionRequired:
            raise
        except MediaLimitError as exc:
            # Continue trying smaller renditions before reporting a limit.
            if limit_error is None or (exc.size is not None and (limit_error.size is None or exc.size < limit_error.size)):
                limit_error = exc
        except (ValueError, OSError, httpx.HTTPError) as exc:
            last_error = exc
    if limit_error:
        raise limit_error
    if isinstance(last_error, ParseStageError):
        raise last_error
    stage = 'timeout' if isinstance(last_error, (TimeoutError, httpx.TimeoutException)) else 'download'
    raise ParseStageError(stage, '素材下载失败') from last_error


def prepare_assets(merchant_id, remaining, result, config, *, parser_config=None, diagnostic_only=False, progress=None):
    """Download and upload outside DB transactions; register only after all files succeed."""
    from .media_parser_local import network_client
    parser_config = parser_config or {}
    saved = {'parser_tier': result.get('parser_tier', 1), 'title': result.get('title', ''), 'copy_text': result.get('copy_text', ''),
             'cover_asset_id': None, 'video_asset_id': None, 'image_asset_ids': [],
             'source_audio_url': result.get('source_audio_url') or result.get('video_url', '')}
    jobs = []
    video_limit = link_video_limit(result.get('platform'))
    resume = None
    if (not diagnostic_only and result.get('platform') == 'douyin' and result.get('source_engine') == 'http'
            and result.get('_matched_id')):
        resume = (merchant_id, result['_matched_id'])
    if result.get('local_video'):
        jobs.append(('video_asset_id', result['local_video'], 'video', video_limit))
    elif result.get('_dash') and not result.get('video_url'):
        jobs.append(('video_asset_id', 'dash', 'video', DEFAULT_VIDEO_BYTES))
    elif result.get('video_url'):
        jobs.append(('video_asset_id', result['video_url'], 'video', video_limit))
    jobs += [('image_asset_ids', url, 'image', 20 * MB) for url in result.get('image_urls', [])]
    if result.get('cover_url'):
        jobs.append(('cover_asset_id', result['cover_url'], 'image', 20 * MB))
    created, seen = [], {}
    try:
        with network_client(parser_config, 30) as client:
            configure_client(client, result.get('platform', ''), parser_config)
            for key, url, kind, limit in jobs:
                try:
                    if url not in seen:
                        if remaining <= 0:
                            raise ParseStageError('storage_limit', '素材空间不足，请释放空间后重试')
                        with tempfile.TemporaryDirectory(prefix='viral-media-') as folder:
                            path = Path(folder) / ('source.mp4' if kind == 'video' else 'source.jpg')
                            if url == 'dash':
                                from .media_tools import ffmpeg_bin
                                from .matrix_media import _READ_FLAGS
                                tracks = []
                                for track in ('video', 'audio'):
                                    file = Path(folder) / (track + '.mp4')
                                    with file.open('wb') as output:
                                        fetch(client, result['_dash'][track], min(limit, remaining) - sum(p.stat().st_size for p in tracks), output)
                                    tracks.append(file)
                                subprocess.run([ffmpeg_bin(), '-nostdin', '-y', *_READ_FLAGS, '-i', str(tracks[0]), *_READ_FLAGS, '-i', str(tracks[1]),
                                                '-map', '0:v:0', '-map', '1:a:0', '-c', 'copy', '-movflags', '+faststart', str(path)],
                                               check=True, capture_output=True, timeout=45,
                                               creationflags=subprocess.CREATE_NO_WINDOW if __import__('os').name == 'nt' else 0)
                                _check_video(path)
                            else:
                                path = _download_file(client, path, url, min(limit, remaining), kind, result, saved,
                                                      progress=progress if kind == 'video' else None,
                                                      resume=resume if kind == 'video' else None)
                            if path.stat().st_size > min(limit, remaining):
                                raise MediaLimitError(path.stat().st_size, limit)
                            if diagnostic_only:
                                from types import SimpleNamespace
                                row = SimpleNamespace(size_bytes=path.stat().st_size)
                            else:
                                if progress:
                                    progress('saving')
                                row = assets.stage_asset_file(merchant_id, path.name, kind, path, config=config)
                            remaining -= row.size_bytes
                        created.append(row)
                        seen[url] = row
                    if key == 'image_asset_ids':
                        saved[key].append(seen[url])
                    else:
                        saved[key] = seen[url]
                except UserActionRequired:
                    raise
                except Exception as exc:
                    if key != 'cover_asset_id':
                        if isinstance(exc, MediaLimitError):
                            if remaining < limit and (exc.size is None or exc.size <= limit):
                                raise ParseStageError('storage_limit', '素材空间不足') from exc
                            raise MediaLimitError(exc.size, limit) from exc
                        raise
                    result.setdefault('warnings', []).append('封面下载失败，已保留主素材')
    except BaseException:
        if not diagnostic_only:
            for row in created:
                assets.discard_staged(row, config)
        raise
    return saved, created


def parse_and_prepare(value, config, merchant_id, remaining, storage, *, engines=None, diagnostic_only=False, progress=None):
    from .media_parser_local import yt_dlp_download, browser_download
    from .parsers import douyin
    url, platform = share_url(value)
    result = parse_link(value, {**config, 'enabled': False})
    engine_url = url
    if platform == 'douyin':
        resolved = result.get('_page_url') or url
        engine_url = douyin.detail_url(resolved if douyin.work_id(resolved) else url)
    attempts = []
    result['attempts'] = attempts
    empty = {'parser_tier': 3, 'title': result.get('title', ''), 'copy_text': result.get('copy_text', ''),
             'video_asset_id': None, 'cover_asset_id': None, 'image_asset_ids': [], 'source_audio_url': ''}
    if result['status'] == 'needs_user_action':
        attempts.append({'engine': 'http', 'status': 'needs_user_action', 'error_code': 'verification_required'})
        return result, empty, []
    engines = engines or {'yt_dlp': yt_dlp_download, 'browser': browser_download}
    chain = [('http', None), ('yt_dlp', engines.get('yt_dlp')), ('browser', engines.get('browser'))]
    if config.get('enabled'):
        chain.append(('commercial', None))
    for engine, run in chain:
        if engine != 'commercial' and not config.get(engine + '_enabled', True):
            continue
        if platform == 'douyin' and engine == 'yt_dlp' and douyin.is_gallery(engine_url):
            continue
        try:
            with tempfile.TemporaryDirectory(prefix='local-parser-') as folder:
                if progress:
                    progress('reading')
                if engine == 'commercial':
                    parsed = parse_link(value, config, start_tier=2)
                elif run:
                    parsed = run(engine_url, config, platform, folder)
                elif engine == 'http':
                    parsed = result
                else:
                    continue
                # Each engine owns its media. Carry only descriptive text across attempts.
                candidate = {**parsed, 'trace_id': result['trace_id'], 'platform': platform, 'source_engine': engine,
                             'parser_tier': 2 if engine == 'commercial' else 1, 'attempts': attempts}
                if candidate.get('status') == 'needs_user_action':
                    raise UserActionRequired()
                for key in ('title', 'copy_text'):
                    candidate[key] = candidate.get(key) or result.get(key, '')
                if platform == 'douyin':
                    expected = douyin.work_id(engine_url)
                    if candidate.get('_mismatch') or (expected and candidate.get('_matched_id', expected) != expected):
                        raise ParseStageError('target_mismatch', '作品不匹配')
                if not any(candidate.get(k) for k in ('video_url', 'local_video', 'image_urls', '_dash')):
                    stage = candidate.get('failed_stage') or 'public_extract'
                    result.update({k: candidate[k] for k in ('title', 'copy_text') if candidate.get(k)})
                    attempts.append({'engine': engine, 'status': 'metadata_only' if candidate['title'] or candidate['copy_text'] else 'failed',
                                     'error_code': 'main_media_missing', 'failed_stage': stage})
                    continue
                saved, created = prepare_assets(merchant_id, remaining, candidate, storage, parser_config=config,
                                               diagnostic_only=diagnostic_only, progress=progress)
                if saved['video_asset_id'] or saved['image_asset_ids']:
                    candidate['content_type'] = 'video' if saved['video_asset_id'] else 'image_set'
                    attempts.append({'engine': engine, 'status': 'full_success', 'error_code': ''})
                    return diagnostic(candidate, engine=engine, status='full_success'), saved, created
                # A cover by itself is not a completed main asset.
                if not diagnostic_only:
                    for row in created:
                        assets.discard_staged(row, storage)
                result.update({key: candidate[key] for key in ('title', 'copy_text') if candidate.get(key)})
                attempts.append({'engine': engine, 'status': 'metadata_only', 'error_code': 'main_media_missing'})
        except UserActionRequired:
            attempts.append({'engine': engine, 'status': 'needs_user_action', 'error_code': 'verification_required'})
            return diagnostic(result, engine=engine, status='needs_user_action', error_code='verification_required', stage='verification_required'), empty, []
        except Exception as exc:
            stage = getattr(exc, 'stage', 'timeout' if isinstance(exc, (TimeoutError, httpx.TimeoutException, subprocess.TimeoutExpired)) else 'public_extract')
            attempts.append({'engine': engine, 'status': 'failed', 'error_code': 'media_unavailable', 'failed_stage': stage})
            if stage in ('storage_limit', 'interrupted') or (platform == 'douyin' and isinstance(exc, MediaLimitError)):
                # All public renditions were tried. Do not re-download or bill for an oversized file.
                if isinstance(exc, MediaLimitError):
                    attempts[-1].update(size_bytes=exc.size, limit_bytes=exc.limit)
                break
    result.update(parser_tier=3, video_url='', video_candidates=[], image_urls=[], cover_url='', source_audio_url='')
    # A later empty page must not hide an earlier concrete failure.
    failure = next((a for a in attempts if a.get('failed_stage') in ('size_limit', 'storage_limit')), None)
    failure = failure or next((a for a in attempts if a.get('failed_stage') == 'decode_verify'), None)
    failure = failure or next((a for a in reversed(attempts) if a.get('failed_stage') not in ('public_extract', None)), None)
    failure = failure or (attempts[-1] if attempts else {})
    empty.update(title=result.get('title', ''), copy_text=result.get('copy_text', ''))
    response = diagnostic(result, engine=failure.get('engine', 'http'),
                          status='metadata_only' if result.get('copy_text') or result.get('title') else 'failed',
                          error_code='media_unavailable', stage=failure.get('failed_stage', 'public_extract'))
    if failure.get('limit_bytes'):
        size = failure.get('size_bytes')
        label = f'当前文件约 {size / MB:.1f} MB，' if size else ''
        response['next_action'] = f"{label}单文件上限为 {failure['limit_bytes'] // MB} MB。请换用较小的素材。"
    return response, empty, []


def public_diagnostic(result):
    keys = ('status', 'trace_id', 'failed_stage', 'error_code', 'attempts', 'warnings', 'next_action',
            'source_engine', 'platform', 'content_type', 'parser_tier', 'fallback_tip')
    return {key: result.get(key) for key in keys}
