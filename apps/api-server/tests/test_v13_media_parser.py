"""Local parser contracts: synthetic HTTP and injected browser/download engines only."""
import json
from pathlib import Path
from urllib.parse import quote

import httpx
import pytest

from app import ai_http, media_parser


def mock_http(monkeypatch, handler):
    monkeypatch.setattr(ai_http, 'client', lambda timeout: httpx.Client(transport=httpx.MockTransport(handler)))


def data(response):
    assert response.status_code == 200, response.text
    return response.json()['data']


def test_captcha_script_does_not_hide_real_media(monkeypatch):
    mock_http(monkeypatch, lambda _: httpx.Response(200, text='<script src="captcha.js"></script><video src="https://cdn.example.test/v.mp4"></video>'))
    result = media_parser.parse_link('https://v.douyin.com/a', {})
    assert result['video_url'].endswith('v.mp4')
    assert result['status'] == 'full_success'


@pytest.mark.parametrize('encoded', [False, True])
def test_douyin_target_not_recommendation(monkeypatch, encoded):
    payload = {'items': [{'aweme_id': '111', 'video': {'play_addr': {'url_list': ['https://aweme.snssdk.com/wrong']}}},
                         {'aweme_id': '222', 'desc': '目标', 'video': {'play_addr': {'url_list': ['https://aweme.snssdk.com/right']}}}]}
    script = quote(json.dumps(payload)) if encoded else 'window._ROUTER_DATA=' + json.dumps(payload)
    mock_http(monkeypatch, lambda _: httpx.Response(200, text='<script>' + script + '</script>'))
    result = media_parser.parse_link('https://www.iesdouyin.com/share/video/222/', {})
    assert result['video_url'].endswith('/right') and result['copy_text'] == '目标'


def test_xhs_query_target_and_images_are_not_video(monkeypatch):
    payload = {'note': {'noteDetailMap': {'wrong': {'note': {'video': {'masterUrl': 'https://cdn.example.test/wrong.mp4'}}},
        'target': {'note': {'title': '目标图文', 'imageList': [{'masterUrl': 'https://cdn.example.test/a.jpg'}], 'optional': None}}}}}
    def handler(request):
        assert request.url.params['xsec_token'] == 'synthetic-token'
        return httpx.Response(200, text='<script>window.__INITIAL_STATE__=' + json.dumps(payload).replace('null', 'undefined') + '</script>')
    mock_http(monkeypatch, handler)
    result = media_parser.parse_link('https://www.xiaohongshu.com/explore/target?xsec_token=synthetic-token', {})
    assert result['title'] == '目标图文' and not result['video_url']
    assert result['image_urls'] == ['https://cdn.example.test/a.jpg']


@pytest.mark.parametrize('state', ['INIT_STATE', '__APOLLO_STATE__', '__INITIAL_STATE__'])
def test_kuaishou_state_aliases(monkeypatch, state):
    mock_http(monkeypatch, lambda _: httpx.Response(200, text=f'<script>window.{state}={{"photo":{{"mainMvUrls":[{{"url":"https://cdn.example.test/v.mp4"}}],"x":undefined}}}}</script>'))
    assert media_parser.parse_link('https://v.kuaishou.com/a', {})['video_url'].endswith('v.mp4')


def test_real_verification_stops_local_engines(monkeypatch):
    mock_http(monkeypatch, lambda _: httpx.Response(200, text='<html><body>请完成滑块验证后继续访问</body></html>'))
    called = []
    result, saved, created = media_parser.parse_and_prepare('https://v.douyin.com/a', {}, 1, 100000, {},
        engines={'yt_dlp': lambda *a: called.append(True), 'browser': lambda *a: called.append(True)})
    assert result['status'] == 'needs_user_action' and not called and not created
    assert result['error_code'] == 'verification_required'


def test_download_failure_advances_engine_and_cover_is_optional(monkeypatch, tmp_path):
    from app import assets
    from types import SimpleNamespace
    mock_http(monkeypatch, lambda r: httpx.Response(200, text='<video src="https://cdn.example.test/expired.mp4"></video>') if r.url.host == 'v.douyin.com' else httpx.Response(403))
    path = tmp_path / 'v.mp4'; path.write_bytes(b'synthetic-video')
    staged = []
    def stage(mid, name, kind, source, **kw):
        staged.append(source.read_bytes())
        return SimpleNamespace(size_bytes=source.stat().st_size)
    monkeypatch.setattr(assets, 'stage_asset_file', stage)
    result, saved, created = media_parser.parse_and_prepare('https://v.douyin.com/a', {}, 1, 100000, {},
        engines={'yt_dlp': lambda *args: {'local_video': str(path), 'cover_url': 'https://cdn.example.test/cover.jpg'},
                 'browser': lambda *args: pytest.fail('successful download must stop chain')})
    assert result['status'] == 'full_success' and result['source_engine'] == 'yt_dlp'
    assert saved['video_asset_id'] and len(created) == 1 and result['warnings']
    assert staged == [b'synthetic-video']
    assert [a['engine'] for a in result['attempts']] == ['http', 'yt_dlp']


def test_failed_parse_keeps_existing_draft(client, login, monkeypatch):
    shop = login('coffee_direct')
    row = data(client.post('/api/v1/merchant/viral-clone/studios', headers=shop, json={'name': '保留原稿', 'original_text': '已有口播'}))
    asset = data(client.post('/api/v1/merchant/assets/upload', headers=shop, files={'file': ('v.mp4', b'synthetic', 'video/mp4')}))
    path = f'/api/v1/merchant/viral-clone/studios/{row["id"]}'
    bound = data(client.post(path + '/source-assets', headers=shop, json={'asset_ids': [asset['id']]}))
    mock_http(monkeypatch, lambda _: httpx.Response(403))
    result = data(client.post(path + '/parse-link', headers=shop, json={'source_url': 'https://v.douyin.com/a'}))
    assert result['source_media_json'] == bound['source_media_json']
    assert result['original_text'] == bound['original_text']
    assert result['parse_result']['status'] in ('failed', 'metadata_only')


def test_cookies_mask_clear_and_status(client, login):
    admin = login('admin')
    result = data(client.put('/api/v1/admin/system-settings', headers=admin, json={'media_parser': {'cookies': {'douyin': 'session=synthetic-private'}, 'http_enabled': True}}))
    assert 'synthetic-private' not in json.dumps(result)
    assert result['media_parser']['cookies_configured']['douyin'] is True
    result = data(client.put('/api/v1/admin/system-settings', headers=admin, json={'media_parser': {'clear_cookies': ['douyin']}}))
    assert not result['media_parser']['cookies_configured']['douyin']
    status = data(client.get('/api/v1/admin/media-parser/status', headers=admin))
    assert {'http', 'yt_dlp', 'ffmpeg', 'browser'} <= status.keys()


def test_diagnostic_test_does_not_create_assets(client, login, monkeypatch):
    from app import core, assets
    from sqlalchemy import func, select
    with core.transaction() as db:
        before = db.scalar(select(func.count()).select_from(assets.Asset))
    mock_http(monkeypatch, lambda _: httpx.Response(200, text='<html>公开主题</html>'))
    result = data(client.post('/api/v1/admin/media-parser/test', headers=login('admin'), json={'source_url': 'https://v.douyin.com/a'}))
    assert result['trace_id'] and result['attempts']
    with core.transaction() as db:
        assert db.scalar(select(func.count()).select_from(assets.Asset)) == before


def test_bilibili_progressive_api(monkeypatch):
    def handler(request):
        if request.url.path.endswith('/view'):
            return httpx.Response(200, json={'code': 0, 'data': {'cid': 123, 'title': '视频'}})
        if request.url.path.endswith('/playurl'):
            assert request.url.params['platform'] == 'html5' and request.url.params['high_quality'] == '1'
            return httpx.Response(200, json={'code': 0, 'data': {'durl': [{'url': 'https://upos-sz-mirrorcos.bilivideo.com/full.mp4'}]}})
        assert 'Chrome/' in request.headers['user-agent'] and 'iPhone' not in request.headers['user-agent']
        return httpx.Response(200, text='<meta property="og:video:url" content="https://player.bilibili.com/player.html?bvid=example">')
    mock_http(monkeypatch, handler)
    assert media_parser.parse_link('https://www.bilibili.com/video/BV1xx411c7mD', {})['video_url'].endswith('/full.mp4')


@pytest.mark.parametrize('url', ['https://player.bilibili.com/player.html?bvid=example',
    'https://player.bilibili.com/embed', 'https://cdn.example.test/player.HTM?q=1',
    'https://cdn.example.test/player.shtml', 'https://cdn.example.test/player.html'])
def test_player_pages_are_not_video_urls(url):
    assert not media_parser.metadata({'video_url': url})['video_url']
    assert not media_parser.page_metadata(f'<meta property="og:video:url" content="{url}">',
                                         'https://www.bilibili.com/video/example')['video_url']
    # A rejected candidate must not hide a later valid video source.
    valid = 'https://cdn.example.test/full.mp4'
    assert media_parser.metadata({'video_url': url, 'play_url': valid})['video_url'] == valid
    assert media_parser.page_metadata(f'<meta property="og:video:url" content="{url}"><video src="{valid}"></video>',
                                         'https://www.bilibili.com/video/example')['video_url'] == valid


def test_kuaishou_chenzhongtech_share_link():
    assert media_parser.share_url('https://v.chenzhongtech.com/example')[1] == 'kuaishou'


@pytest.mark.parametrize('status_code', [200, 403])
def test_media_download_verification_stops_instead_of_saving_html(monkeypatch, status_code):
    from app import assets
    monkeypatch.setattr(assets, 'stage_asset_file', lambda *a, **k: pytest.fail('verification HTML must not be staged'))
    def handler(request):
        if request.url.host == 'v.douyin.com':
            return httpx.Response(200, text='<video src="https://cdn.example.test/v.mp4"></video>')
        return httpx.Response(status_code, text='<html><body>请完成滑块验证后继续访问</body></html>')
    mock_http(monkeypatch, handler)
    result, saved, created = media_parser.parse_and_prepare('https://v.douyin.com/a', {}, 1, 100000, {},
        engines={'yt_dlp': lambda *a: pytest.fail('verification must stop the chain')})
    assert result['status'] == 'needs_user_action'
    assert not saved['video_asset_id'] and not created


@pytest.mark.parametrize('endpoint', ['view', 'playurl'])
def test_bilibili_extra_api_verification_stops_entire_chain(monkeypatch, endpoint):
    visited = []
    def handler(request):
        visited.append(request.url.path)
        if request.url.path.endswith('/' + endpoint):
            return httpx.Response(403, text='<body>请先登录后继续访问</body>')
        if request.url.path.endswith('/view'):
            return httpx.Response(200, json={'code': 0, 'data': {'cid': 123}})
        return httpx.Response(200, text='<meta property="og:title" content="公开标题">')
    mock_http(monkeypatch, handler)
    stop = lambda *args: pytest.fail('verification must stop all fallback engines')
    monkeypatch.setattr(media_parser, 'paid_parse', stop)
    result, saved, created = media_parser.parse_and_prepare(
        'https://www.bilibili.com/video/BV1xx411c7mD', {'enabled': True}, 1, 100000, {},
        engines={'yt_dlp': stop, 'browser': stop})
    assert result['status'] == 'needs_user_action'
    assert not saved['video_asset_id'] and not created
    assert visited[-1].endswith('/' + endpoint)
    assert len(result['attempts']) == 1


@pytest.fixture
def staged_media(monkeypatch):
    from types import SimpleNamespace
    from app import assets
    staged, discarded = [], []
    def stage(mid, name, kind, path, **kwargs):
        row = SimpleNamespace(size_bytes=path.stat().st_size, content=path.read_bytes())
        staged.append(row)
        return row
    monkeypatch.setattr(assets, 'stage_asset_file', stage)
    monkeypatch.setattr(assets, 'discard_staged', lambda row, config: discarded.append(row))
    return staged, discarded


@pytest.mark.parametrize('diagnostic_only', [False, True])
@pytest.mark.parametrize('cover_status,challenge', [(403, True), (200, True), (403, False), (500, False)])
def test_optional_cover_preserves_failures_but_propagates_verification(
        monkeypatch, staged_media, diagnostic_only, cover_status, challenge):
    def handler(request):
        if request.url.host == 'v.douyin.com':
            return httpx.Response(200, text='<video src="https://cdn.example.test/v.mp4" poster="https://cdn.example.test/cover.jpg"></video>')
        if request.url.path == '/cover.jpg':
            return httpx.Response(cover_status, text='<body>请完成安全验证后继续访问</body>' if challenge else 'unavailable')
        return httpx.Response(200, content=b'synthetic-video')
    mock_http(monkeypatch, handler)
    stop = lambda *args: pytest.fail('cover verification or main-media success must stop fallback')
    monkeypatch.setattr(media_parser, 'paid_parse', stop)
    result, saved, created = media_parser.parse_and_prepare(
        'https://v.douyin.com/a', {'enabled': True}, 1, 100000, {},
        engines={'yt_dlp': stop, 'browser': stop}, diagnostic_only=diagnostic_only)
    staged, discarded = staged_media
    if challenge:
        assert result['status'] == 'needs_user_action'
        assert not saved['video_asset_id'] and not created
        assert discarded == staged
    else:
        assert result['status'] == 'full_success' and saved['video_asset_id']
        assert len(created) == 1 and result['warnings'] == ['封面下载失败，已保留主素材']
        assert not discarded
    if diagnostic_only:
        assert not staged


@pytest.mark.parametrize('status,length', [(206, 5), (201, 5), (200, 10), (200, 3)])
def test_incomplete_http_video_falls_back(monkeypatch, tmp_path, staged_media, status, length):
    def handler(request):
        if request.url.host == 'v.douyin.com':
            return httpx.Response(200, text='<video src="https://cdn.example.test/v.mp4"></video>')
        return httpx.Response(status, headers={'Content-Length': str(length)}, content=b'video')
    mock_http(monkeypatch, handler)
    fallback = tmp_path / 'fallback.mp4'
    fallback.write_bytes(b'complete-synthetic-video')
    result, saved, created = media_parser.parse_and_prepare(
        'https://v.douyin.com/a', {}, 1, 100000, {}, engines={
            'yt_dlp': lambda *args: {'local_video': str(fallback)},
            'browser': lambda *args: pytest.fail('second engine succeeded')})
    assert result['status'] == 'full_success' and result['source_engine'] == 'yt_dlp'
    assert result['attempts'][0]['status'] == 'failed'
    assert saved['video_asset_id'] and len(created) == 1
    assert [row.content for row in staged_media[0]] == [fallback.read_bytes()]


@pytest.fixture
def valid_mp4(tmp_path):
    import os
    import subprocess
    from app.media_tools import ffmpeg_bin
    path = tmp_path / 'valid.mp4'
    subprocess.run([ffmpeg_bin(), '-nostdin', '-y', '-f', 'lavfi', '-i',
                    'color=c=black:s=32x32:r=10', '-t', '1', '-an', '-c:v', 'mpeg4', str(path)],
                   check=True, capture_output=True, timeout=30,
                   creationflags=subprocess.CREATE_NO_WINDOW if os.name == 'nt' else 0)
    return path


@pytest.mark.parametrize('truncated', [False, True])
def test_content_length_checks_transferred_bytes_before_decompression(valid_mp4, truncated):
    import gzip
    from io import BytesIO
    content = valid_mp4.read_bytes()
    compressed = gzip.compress(content)
    response = httpx.Response(200, headers={'Content-Encoding': 'gzip', 'Content-Length': str(len(compressed))},
                              stream=httpx.ByteStream(compressed[:-4] if truncated else compressed))
    with httpx.Client(transport=httpx.MockTransport(lambda _: response)) as client:
        sink = BytesIO()
        if truncated:
            with pytest.raises(ValueError, match='下载不完整'):
                media_parser.fetch(client, 'https://cdn.example.test/v.mp4', 100000, sink)
        else:
            media_parser.fetch(client, 'https://cdn.example.test/v.mp4', 100000, sink)
            assert sink.getvalue() == content


@pytest.mark.parametrize('diagnostic_only', [False, True])
@pytest.mark.parametrize('valid', [False, True])
def test_http_video_real_stream_validation_and_fallback(
        monkeypatch, staged_media, valid_mp4, diagnostic_only, valid):
    monkeypatch.setenv('LAIKE_OFFLINE', '0')
    content = valid_mp4.read_bytes() if valid else b'not-a-video'
    def handler(request):
        if request.url.host == 'v.douyin.com':
            return httpx.Response(200, text='<video src="https://cdn.example.test/v.mp4"></video>')
        return httpx.Response(200, content=content)
    mock_http(monkeypatch, handler)
    called = []
    def fallback(*args):
        called.append('yt_dlp')
        return {'local_video': str(valid_mp4)}
    result, saved, created = media_parser.parse_and_prepare(
        'https://v.douyin.com/a', {}, 1, 100000, {}, engines={
            'yt_dlp': fallback, 'browser': lambda *args: pytest.fail('valid video must succeed')},
        diagnostic_only=diagnostic_only)
    assert result['status'] == 'full_success' and saved['video_asset_id'] and len(created) == 1
    assert result['source_engine'] == ('http' if valid else 'yt_dlp')
    assert called == ([] if valid else ['yt_dlp'])
    if diagnostic_only:
        assert not staged_media[0]
    else:
        assert [row.content for row in staged_media[0]] == [valid_mp4.read_bytes()]


@pytest.mark.parametrize('source', ['local_video', '_dash'])
@pytest.mark.parametrize('diagnostic_only', [False, True])
@pytest.mark.parametrize('streams,duration', [({'audio'}, 1000), ({'video'}, 0), ({'video'}, 1000)])
def test_all_main_video_sources_share_stream_validation(
        monkeypatch, tmp_path, staged_media, source, diagnostic_only, streams, duration):
    from app import matrix_media
    monkeypatch.setenv('LAIKE_OFFLINE', '0')
    checked = []
    monkeypatch.setattr(matrix_media, 'probe', lambda path: checked.append(path.read_bytes()) or (streams, duration))
    path = tmp_path / 'local.mp4'
    path.write_bytes(b'synthetic-video')
    result = {source: str(path) if source == 'local_video' else {
        'video': 'https://cdn.example.test/video.mp4', 'audio': 'https://cdn.example.test/audio.mp4'}}
    mock_http(monkeypatch, lambda _: httpx.Response(200, content=b'synthetic-track'))
    monkeypatch.setattr(media_parser.subprocess, 'run', lambda command, **kwargs: Path(command[-1]).write_bytes(b'synthetic-video'))
    if 'video' in streams and duration > 0:
        saved, created = media_parser.prepare_assets(1, 100000, result, {}, diagnostic_only=diagnostic_only)
        assert saved['video_asset_id'] and len(created) == 1
    else:
        with pytest.raises(ValueError, match='不是有效视频'):
            media_parser.prepare_assets(1, 100000, result, {}, diagnostic_only=diagnostic_only)
        assert not staged_media[0]
    assert checked == [b'synthetic-video']
