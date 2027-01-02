"""Douyin public work selection and the merchant's actual parse-link transaction."""
import json
import subprocess
from types import SimpleNamespace

import httpx
import pytest

from app import ai_http, media_parser as parser, media_parser_local as local
from app.parsers import douyin

ID = '7123456789012345678'
FEED = f'https://www.douyin.com/jingxuan?modal_id={ID}'
DETAIL = f'https://www.douyin.com/video/{ID}'
MOBILE = f'https://www.iesdouyin.com/share/video/{ID}/'
SHORT = 'https://v.douyin.com/aB_3-x/'
CDN = 'https://cdn.example.test/main.mp4'
BASE = '/api/v1/merchant/viral-clone/studios'


def mock(monkeypatch, handler):
    monkeypatch.setattr(ai_http, 'client', lambda _: httpx.Client(transport=httpx.MockTransport(handler)))


def script(data):
    return '<script>window._ROUTER_DATA=' + json.dumps(data) + ';</script>'


def item(ident=ID, urls=(CDN,)):
    return {'aweme_id': ident, 'desc': '门窗怎么选', 'music': {'play_url': 'https://cdn.example.test/bgm'},
            'video': {'play_addr': {'url_list': list(urls)}}}


@pytest.mark.parametrize('entry', [FEED, DETAIL, MOBILE, f'https://so.douyin.com/video/detail?aweme_id={ID}',
                                   f'https://www.douyin.com/user/test?item_ids={ID}'])
def test_preserve_19_digits(entry):
    assert douyin.work_id(entry) == ID
    assert douyin.detail_url(entry) == DETAIL


def test_share_copy_preserves_topic_and_removes_suffix():
    text = '3.58 复制打开抖音，看看【阿林的作品】门窗怎么选？ ' + SHORT + '，复制此链接打开抖音'
    assert parser.share_url(text) == (SHORT, 'douyin')
    assert parser.share_topic(text) == '门窗怎么选？'
    assert parser.share_topic(f'复制打开抖音，看看【小店的作品】如何用 AI Agent {SHORT} 10/04 x@A.a') == '如何用 AI Agent'
    assert parser.share_url(FEED + '#分享')[0] == FEED
    assert not douyin.work_id('https://www.douyin.com.evil.test/video/100')
    assert not douyin.work_id('https://www.douyin.com/jingxuan?modal_id=abc')


def test_only_target_and_never_its_music_or_related_video():
    data = [item('111'), dict(item(), related=[item('333')])]
    data[0]['video']['play_addr']['url_list'] = [CDN + '?wrong']
    html = '<video src="https://cdn.example.test/feed"></video>' + script(data)
    result = parser.page_metadata(html, FEED)
    assert result['_matched_id'] == ID and result['video_candidates'] == [CDN]
    assert result['copy_text'] == '门窗怎么选'
    result = parser.page_metadata(html, DETAIL.replace(ID, '555'))
    assert result['_mismatch'] and not result['video_url'] and not result['copy_text']
    assert not parser.page_metadata('<video src="//cdn.example.test/1"></video><video src="//cdn.example.test/2"></video>', DETAIL)['video_url']
    assert not parser.page_metadata(script({'video': {'play_url': CDN}}), FEED)['video_url']


def test_json_ld_content_url_and_gallery_separation():
    payload = {'@type': 'VideoObject', 'url': DETAIL, 'contentUrl': CDN, 'embedUrl': DETAIL}
    result = parser.page_metadata(script(payload), DETAIL)
    assert result['_matched_id'] == ID and result['video_candidates'] == [CDN]
    slides = MOBILE.replace('/video/', '/slides/')
    result = parser.page_metadata(script(dict(item(), images=[{'url_list': [CDN + '.jpg']}])) +
                                  '<video src="//cdn.example.test/other"></video>', slides)
    assert not result['video_url'] and result['image_urls'] == [CDN + '.jpg']
    assert douyin.is_gallery(slides) and result['content_type'] == 'image_set'


def test_normalized_short_link_reaches_fallback_without_stale_sources(monkeypatch, tmp_path):
    urls = []

    def handler(request):
        if str(request.url) == SHORT:
            return httpx.Response(302, headers={'Location': MOBILE + '?from=share#test'})
        if request.url.host == 'cdn.example.test':
            return httpx.Response(403)
        return httpx.Response(200, text=script(item()))

    mock(monkeypatch, handler)
    video = tmp_path / 'clip.mp4'
    video.write_bytes(b'accepted-local-video')

    def fallback(url, *_):
        urls.append(url)
        return {'local_video': str(video)}

    result, saved, _ = parser.parse_and_prepare(SHORT, {}, 1, 100000, {}, diagnostic_only=True,
                                                 engines={'yt_dlp': fallback})
    assert urls == [DETAIL]
    assert result['status'] == 'full_success' and result['content_type'] == 'video'
    assert saved['source_audio_url'] == '' and saved['video_asset_id']
    assert result['attempts'][0]['failed_stage'] == 'download'


def test_login_gate_stops_all_engines(monkeypatch):
    calls = []

    def handler(request):
        calls.append(str(request.url))
        return httpx.Response(200, text='请先登录后观看视频，登录才能继续')

    mock(monkeypatch, handler)
    result, _, created = parser.parse_and_prepare(FEED, {}, 1, 100000, {}, diagnostic_only=True,
        engines={'yt_dlp': lambda *_: pytest.fail('must stop')})
    assert result['status'] == 'needs_user_action' and not created and calls == [DETAIL]


@pytest.mark.parametrize('stage', ['network', 'target_mismatch', 'storage_limit'])
def test_failure_reason_and_no_assets(monkeypatch, stage):
    def handler(request):
        if stage == 'network':
            raise httpx.ConnectError('redacted')
        if stage == 'target_mismatch':
            return httpx.Response(200, text=script(item('321')))
        if request.url.host == 'cdn.example.test':
            return httpx.Response(200, headers={'content-length': '123456789'}, content=b'too big')
        return httpx.Response(200, text=script(item()))

    mock(monkeypatch, handler)
    result, saved, created = parser.parse_and_prepare(FEED, {'yt_dlp_enabled': False, 'browser_enabled': False},
                                                      1, 1024, {}, diagnostic_only=True)
    assert not saved['video_asset_id'] and not created
    assert result['failed_stage'] == stage and result['status'] != 'full_success'
    assert 'redacted' not in json.dumps(parser.public_diagnostic(result))


@pytest.mark.parametrize('lengths,remaining,expected', [
    ([1200, 1500], 2000, 'size_limit'),
    ([100, 1200], 80, 'storage_limit'),
    ([1200, 100], 80, 'storage_limit'),
    ([1200, 100, 0], 80, 'full_success'),
])
def test_rendition_limits(monkeypatch, lengths, remaining, expected):
    visited = []
    urls = [f'{CDN}?v={i}' for i in range(len(lengths))]

    def handler(request):
        if request.url.host != 'cdn.example.test':
            return httpx.Response(200, text=script(item(urls=urls)))
        visited.append(str(request.url))
        size = lengths[int(request.url.params['v'])] * parser.MB
        if size:
            return httpx.Response(200, headers={'Content-Length': str(size)}, content=b'')
        return httpx.Response(200, content=b'small-clip')

    mock(monkeypatch, handler)
    result, saved, created = parser.parse_and_prepare(FEED, {'enabled': True}, 1, remaining * parser.MB,
        {}, diagnostic_only=True, engines={'yt_dlp': lambda *_: pytest.fail('do not re-download')})
    assert visited == urls and len(result['attempts']) == 1
    if expected == 'full_success':
        assert result['status'] == expected and saved['video_asset_id'] and len(created) == 1
    else:
        assert result['failed_stage'] == expected and not saved['video_asset_id'] and not created
        assert ('1200.0 MB' in result['next_action']) == (expected == 'size_limit')
        assert ('素材库' in result['next_action']) == (expected == 'storage_limit')


@pytest.mark.parametrize('configured,expected', [(None, 512), ('200', 200), ('512', 512), ('1024', 1024), ('0', 200), ('oops', 200)])
def test_douyin_streaming_limit_is_scoped(monkeypatch, configured, expected):
    if configured is None:
        monkeypatch.delenv('LAIKE_DOUYIN_IMPORT_MB', raising=False)
    else:
        monkeypatch.setenv('LAIKE_DOUYIN_IMPORT_MB', configured)
    assert parser.link_video_limit('douyin') == expected * parser.MB
    assert parser.link_video_limit('bilibili') == local.MAX_BYTES == 200 * parser.MB
    seen = []

    def handler(request):
        if request.url.host == 'cdn.example.test':
            return httpx.Response(200, content=b'test-video')
        return httpx.Response(200, text=script(item()))

    mock(monkeypatch, handler)
    monkeypatch.setenv('LAIKE_OFFLINE', '0')
    monkeypatch.setattr(local, 'validate_video', lambda path, *, max_bytes: seen.append(max_bytes))
    for remaining in (4096, 40):
        result, _, _ = parser.parse_and_prepare(FEED, {}, 1, remaining * parser.MB, {}, diagnostic_only=True)
        assert result['status'] == 'full_success'
    assert seen == [expected * parser.MB, 40 * parser.MB]


def test_no_content_length_stops_at_remaining_bytes(monkeypatch):
    class Stream(httpx.SyncByteStream):
        def __iter__(self):
            yield b'v' * 65536
            yield b'v' * 65536
            pytest.fail('continued reading after exceeding remaining storage')

    def handler(request):
        if request.url.host == 'cdn.example.test':
            return httpx.Response(200, stream=Stream())
        return httpx.Response(200, text=script(item()))

    mock(monkeypatch, handler)
    events = []
    result, _, created = parser.parse_and_prepare(FEED, {}, 1, 70000, {}, diagnostic_only=True,
                                                  progress=lambda *e: events.append(e))
    assert result['failed_stage'] == 'storage_limit' and not created
    assert events[-1] == ('download', 65536, None)


def test_progress_is_scoped_to_studio_and_cleared_on_error(client, login):
    from app import core, viral_clone
    shop, other = login('coffee_direct'), login('window_oem')
    row = client.post(BASE, headers=shop, json={'name': '进度测试'}).json()['data']
    url = f"{BASE}/{row['id']}/parse-progress"
    with core.transaction() as db:
        merchant_id = db.get(viral_clone.ViralStudio, row['id']).merchant_id
    with pytest.raises(RuntimeError):
        with viral_clone._track_parse(merchant_id, row['id']) as update:
            update('download', 4096, 8192)
            assert client.get(url, headers=shop).json()['data'] == {
                'stage': 'download', 'received_bytes': 4096, 'total_bytes': 8192}
            assert client.get(url, headers=other).status_code == 404
            assert client.get(url).status_code != 200
            duplicate = client.post(url.replace('parse-progress', 'parse-link'), headers=shop, json={'source_url': FEED})
            assert duplicate.json()['code'] == 40009
            assert client.get(url, headers=shop).json()['data']['stage'] == 'download'
            raise RuntimeError('interrupted')
    assert client.get(url, headers=shop).json()['data'] == {'stage': 'idle'}


@pytest.mark.parametrize('duration,limit', [(1000, 20), (2030434, 68), (2594875, 87), (99999999, 120)])
def test_decode_time_budget(monkeypatch, tmp_path, duration, limit):
    from app import matrix_media
    path = tmp_path / 'test.mp4'
    path.write_bytes(b'test')
    monkeypatch.setattr(matrix_media, 'probe', lambda _: ({'video'}, duration))
    monkeypatch.setattr(local, 'FULL_DECODE_CHECK', True)
    times = []
    monkeypatch.setattr(subprocess, 'run', lambda cmd, **opts: times.append(opts['timeout']) or
                        SimpleNamespace(returncode=0, stderr=b''))
    assert local.validate_video(path) == path and times == [limit]


def test_feed_to_private_video_and_failed_reparse(client, login, monkeypatch, tmp_path):
    from app.media_tools import ffmpeg_bin
    from app import assets, core, viral_clone
    path = tmp_path / 'clip.mp4'
    subprocess.run([ffmpeg_bin(), '-nostdin', '-v', 'error', '-f', 'lavfi', '-i', 'color=s=32x32:d=1',
                    '-an', '-c:v', 'mpeg4', str(path)], check=True, timeout=20)
    binary = path.read_bytes()
    secret = '?temporary=not-for-ui'
    visited = []

    def handler(request):
        url = str(request.url)
        visited.append(url)
        if url == DETAIL:
            return httpx.Response(200, text=script({'loaderData': {'video_(id)/page': {'itemId': ID}}}))
        if url == MOBILE:
            return httpx.Response(200, text=script({'loaderData': {'video_(id)/page': {'videoInfoRes': {
                'item_list': [item('444'), item(urls=(CDN + '?expired', CDN + secret))]}}}}))
        if url == CDN + '?expired':
            return httpx.Response(403)
        if url == CDN + secret:
            return httpx.Response(200, content=binary)
        return httpx.Response(200, text='请完成安全验证后访问')

    mock(monkeypatch, handler)
    shop = login('coffee_direct')
    row = client.post(BASE, headers=shop, json={'name': '视频解析验收'}).json()['data']
    parse = f"{BASE}/{row['id']}/parse-link"
    monkeypatch.setenv('LAIKE_OFFLINE', '0')
    monkeypatch.setattr(local, 'FULL_DECODE_CHECK', True)
    checks = []
    original = local.validate_video
    monkeypatch.setattr(local, 'validate_video', lambda path, **kw: checks.append(1) or original(path, **kw))
    events = []
    original_parse = parser.parse_and_prepare

    def observe(*args, progress, **kw):
        def report(*event):
            events.append(event)
            progress(*event)
        return original_parse(*args, progress=report, **kw)

    monkeypatch.setattr(parser, 'parse_and_prepare', observe)
    result = client.post(parse, headers=shop, json={'source_url': FEED}).json()['data']
    assert visited == [DETAIL, MOBILE, CDN + '?expired', CDN + secret] and checks == [1]
    assert events[-3:] == [('download', len(binary), len(binary)), ('decode_verify',), ('saving',)]
    assert client.get(parse.replace('parse-link', 'parse-progress'), headers=shop).json()['data']['stage'] == 'idle'
    assert result['parse_result']['status'] == 'full_success' and result['source_content_type'] == 'video'
    assert result['source_media_json']['video_asset_id'] == result['source_assets'][0]['id']
    assert result['source_assets'][0]['size_bytes'] == len(binary) and secret not in json.dumps(result)
    with core.transaction() as db:
        stored = db.get(viral_clone.ViralStudio, row['id']).source_media_json
        assert stored['source_audio_url'] == CDN + secret
        assert assets.asset_path(db.get(assets.Asset, stored['video_asset_id'])).read_bytes() == binary
    failed = client.post(parse, headers=shop, json={'source_url': SHORT}).json()['data']
    assert failed['parse_result']['status'] == 'needs_user_action'
    assert not failed['parse_result']['video_asset_id']
    for key in ('source_url', 'original_text', 'source_media_json', 'source_assets'):
        assert failed[key] == result[key]
