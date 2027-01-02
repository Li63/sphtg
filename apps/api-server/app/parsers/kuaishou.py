import json
import re
import httpx
from .common import metadata, target_document, candidates, find_values, finish, urls

def photo_id(url):
    match = re.search(r'/(?:short-video|photo)/([\w-]+)', url)
    return match[1] if match else None

def extract(documents, url):
    target = photo_id(url)
    data = target_document(documents, target, ('photoId', 'photo_id', 'id')) if target else documents
    result = metadata(data)
    finish(result, candidates(data, ('mainMvUrls', 'photoUrl', 'play_addr', 'playAddr', 'playUrl', 'play_url', 'video_url')))
    for atlas in find_values(data, 'atlas'):
        if isinstance(atlas, dict):
            result['image_urls'] += urls(atlas.get('list') or atlas.get('images') or [])
    result['image_urls'] = list(dict.fromkeys(result['image_urls']))
    return result

def supplement(client, url, result):
    from ..media_parser import fetch, page_metadata, public_stream, needs_user_action, UserActionRequired, MB
    target = photo_id(url)
    if not target or result['video_url'] or result['image_urls']:
        return result
    routes = [f'https://www.kuaishou.com/short-video/{target}', f'https://www.kuaishou.com/photo/{target}']
    for route in routes:
        if route == url:
            continue
        try:
            raw, final = fetch(client, route, 5 * MB)
            candidate = page_metadata(raw.decode('utf-8', errors='replace'), final)
            if candidate['video_url'] or candidate['image_urls']:
                return candidate
        except UserActionRequired:
            raise
        except (ValueError, httpx.HTTPError, OSError):
            continue
    payload = {'operationName': 'visionVideoDetail', 'variables': {'photoId': target},
               'query': 'query visionVideoDetail($photoId: String) { visionVideoDetail(photoId: $photoId) { result photo { id caption photoUrl coverUrl } } }'}
    with public_stream(client, 'POST', 'https://www.kuaishou.com/graphql', json=payload, allow_credentials=False) as response:
        raw = bytearray()
        for chunk in response.iter_bytes(65536):
            raw.extend(chunk)
            if len(raw) > 5 * MB:
                raise ValueError('公开数据过大')
        if needs_user_action(raw.decode('utf-8', errors='replace')):
            raise UserActionRequired('需要自行验证或登录')
        response.raise_for_status()
        details = json.loads(raw).get('data', {}).get('visionVideoDetail') or {}
        if details.get('result') == 2:
            raise UserActionRequired('需要自行验证或登录')
        return {**result, **extract(details.get('photo') or {}, url)}
