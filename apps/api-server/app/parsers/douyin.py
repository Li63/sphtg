"""Resolve a single public Douyin work, without traversing feed or music media."""
import re
from urllib.parse import parse_qs, urlsplit

from ..media_parser import ParseStageError, _url, platform_for
from .common import finish, metadata, urls

_WORK = re.compile(r'/(video|note|slides)/([0-9]{1,22})(?:/|$)')
_KEYS = ('aweme_id', 'awemeId', 'item_id', 'itemId')
_PLAY = ('play_addr', 'playAddr', 'playUrl', 'play_url', 'video_url', 'contentUrl',
         'play_addr_h264', 'playAddrH264', 'play_addr_265', 'playAddr265')
_IGNORE = {'author', 'user', 'music', 'sound', 'audio', 'related', 'recommendations',
           'recommendList', 'comments', 'ads', 'ad', 'images', 'image_list', 'imageList'}


def work_id(url):
    if not url or platform_for(url) != 'douyin':
        return ''
    parts = urlsplit(url)
    if match := _WORK.search(parts.path):
        return match[2]
    query = parse_qs(parts.query)
    for key in ('modal_id', 'aweme_id', 'item_id', 'item_ids', 'awemeId', 'itemId'):
        value = query.get(key, [''])[0]
        if re.fullmatch('[0-9]{1,22}', value):
            return value
    return ''


def is_gallery(url):
    match = _WORK.search(urlsplit(url).path)
    return bool(match and match[1] in ('note', 'slides'))


def detail_url(url):
    target = work_id(url)
    if not target:
        return url
    return f"https://www.douyin.com/{'note' if is_gallery(url) else 'video'}/{target}"


def check_destination(expected, actual):
    target = work_id(expected)
    if platform_for(actual) != 'douyin' or (target and work_id(actual) != target):
        raise ParseStageError('target_mismatch', '分享跳转未指向指定抖音作品')


def _items(data, depth=0):
    if depth > 35:
        return
    if isinstance(data, list):
        for item in data[:500]:
            yield from _items(item, depth + 1)
    elif isinstance(data, dict):
        # A route shell with only itemId is not a video detail.
        if any(k in data for k in ('video', 'images', 'image_list', 'imageList', *_PLAY)):
            ident = next((str(data[k]) for k in _KEYS if data.get(k)), '')
            if not ident and data.get('@type') == 'VideoObject':
                ident = work_id(str(data.get('url') or data.get('@id') or ''))
            yield ident, data
        for key, value in data.items():
            if key not in _IGNORE and key not in ('video', 'bit_rate', 'bitRate', *_PLAY):
                yield from _items(value, depth + 1)


def _playback(item):
    video = item.get('video')
    if isinstance(video, str):
        yield from urls(video)
    for obj in (video, item):
        if not isinstance(obj, dict):
            continue
        for key in _PLAY:
            yield from urls(obj.get(key))
        for key in ('bit_rate', 'bitRate', 'bitRateList'):
            rates = obj.get(key)
            if isinstance(rates, list):
                for rate in rates[:20]:
                    if isinstance(rate, dict):
                        for field in _PLAY:
                            yield from urls(rate.get(field))


def media_url(url):
    """Media fetches always use TLS. Don't send a detail page back as a video."""
    parts = urlsplit(url)
    if _WORK.search(parts.path) and platform_for(url) == 'douyin':
        return ''
    if parts.path.lower().endswith(('.mp3', '.m4a', '.aac', '.webp', '.png', '.jpg', '.jpeg', '.m3u8')):
        return ''
    if parts.scheme == 'http' and parts.hostname and parts.hostname.endswith(
            ('.douyin.com', '.iesdouyin.com', '.douyinvod.com', '.snssdk.com', '.amemv.com')):
        url = parts._replace(scheme='https').geturl()
    return url if url.startswith('https://') else ''


def extract(documents, url):
    target = work_id(url)
    items = list(_items(documents))
    known = {ident for ident, _ in items if ident}
    matched = [item for ident, item in items if target and ident == target]
    result = metadata({})
    if matched:
        result['_matched_id'] = target
    elif len(items) == 1 and (not target or (not known and _WORK.search(urlsplit(url).path))):
        matched = [items[0][1]]
    elif items:
        result['_mismatch'] = True

    play = []
    for item in matched:
        # Never let a nested sound title/URL or another work supply these fields.
        video = item.get('video')
        video = video if isinstance(video, dict) else {}
        fields = {k: item[k] for k in ('title', 'name', 'desc', 'description', 'cover', 'thumbnailUrl',
                                      'images', 'image_list', 'imageList') if k in item}
        details = metadata(fields)
        for key in ('title', 'copy_text', 'cover_url', 'image_urls'):
            result[key] = result[key] or details[key]
        result['cover_url'] = result['cover_url'] or _url(video.get('cover') or video.get('origin_cover'))
        play.extend(u for raw in _playback(item) if (u := media_url(raw)))
    if result['image_urls'] or is_gallery(url):
        play = []
    result['content_type'] = 'image_set' if result['image_urls'] or is_gallery(url) else 'video'
    return finish(result, list(dict.fromkeys(play))[:12])


def supplement(client, url, result):
    """A detail or share page can contain only route metadata. Try its public counterpart."""
    from ..media_parser import MB, fetch, page_metadata
    target = work_id(url)
    if not target or result['video_url'] or result['image_urls'] or is_gallery(url):
        return result
    other = (detail_url(url) if '/share/video/' in urlsplit(url).path
             else f'https://www.iesdouyin.com/share/video/{target}/')
    body, final = fetch(client, other, 5 * MB)
    check_destination(url, final)
    extra = page_metadata(body.decode('utf-8', errors='replace'), final)
    if extra.get('_mismatch') or not (extra['video_url'] or extra['image_urls']):
        return result
    for key in ('title', 'copy_text', 'cover_url'):
        extra[key] = extra[key] or result[key]
    return extra
