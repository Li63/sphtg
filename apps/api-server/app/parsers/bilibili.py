import json
import re
from urllib.parse import parse_qs, urlsplit
from .common import metadata, candidates, finish, _url, find_values

def extract(documents, url):
    result = metadata(documents)
    if not find_values(documents, 'durl'):
        return finish(result, candidates(documents, ('video_url', 'play_addr', 'playUrl')))
    return finish(result, [u for items in find_values(documents, 'durl') if isinstance(items, list) and len(items) == 1 for u in candidates({'durl': items}, ('durl',))])

def supplement(client, url, result):
    from ..media_parser import fetch, MB
    match = re.search(r'/video/(BV[0-9A-Za-z]{10}|av[0-9]+)', url)
    if not match:
        return result
    ident = ('aid=' + match[1][2:]) if match[1].startswith('av') else ('bvid=' + match[1])
    raw, _ = fetch(client, 'https://api.bilibili.com/x/web-interface/view?' + ident, 5 * MB)
    view = json.loads(raw)
    if view.get('code') != 0 or not isinstance(view.get('data'), dict):
        return result
    view = view['data']
    info = metadata(view)
    for key in ('title', 'copy_text', 'cover_url'):
        result[key] = result[key] or info[key]
    page = int(parse_qs(urlsplit(url).query).get('p', ['1'])[0])
    cid = next((v.get('cid') for v in view.get('pages', []) if v.get('page') == page), view.get('cid'))
    if not cid:
        return result
    raw, _ = fetch(client, f'https://api.bilibili.com/x/player/playurl?{ident}&cid={int(cid)}&platform=html5&high_quality=1&qn=64&fnval=1', 5 * MB)
    playback = json.loads(raw).get('data') or {}
    durl = playback.get('durl') or []
    if len(durl) == 1:
        finish(result, candidates(playback, ('durl',)))
    dash = playback.get('dash') or {}
    if dash.get('video') and dash.get('audio'):
        result['_dash'] = {'video': _url(dash['video'][0]), 'audio': _url(dash['audio'][0]),
                           'video_candidates': candidates(dash['video'], ('baseUrl', 'base_url', 'backupUrl')),
                           'audio_candidates': candidates(dash['audio'], ('baseUrl', 'base_url', 'backupUrl'))}
    return result
