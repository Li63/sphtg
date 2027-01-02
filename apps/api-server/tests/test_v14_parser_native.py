"""Native parser v14: synthetic HTTP only, never contact public platforms."""
import io
import json
import socket
from pathlib import Path
from types import SimpleNamespace

import httpx
import pytest

from app import ai_http, media_parser as parser, media_parser_local as local


@pytest.mark.parametrize('url', ['http://xhslink.com/o/abc', 'http://xhslink.com/a/abc',
    'http://v.douyin.com/abc/', 'http://v.kuaishou.com/abc', 'http://b23.tv/abc', 'http://bili2233.cn/abc'])
def test_public_http_entry_is_explicit_and_connection_consistent(url, monkeypatch):
    assert parser.share_url(url)[0] == url
    assert ai_http.check_url(url, media=True, share_entry=True) == url
    with pytest.raises(ValueError):
        ai_http.check_url(url, media=True)
    monkeypatch.setattr(socket, 'getaddrinfo', lambda *a, **k: [(2, 1, 6, '', ('93.184.216.34', 80))])
    seen = []
    monkeypatch.setattr(httpx.HTTPTransport, 'handle_request', lambda self, request: seen.append(request) or httpx.Response(200))
    with ai_http.PublicTransport() as transport:
        transport.handle_request(httpx.Request('GET', url, extensions={'share_entry': True}))
    assert seen[0].url.host == '93.184.216.34'


@pytest.mark.parametrize('url', ['http://xhslink.com/no/abc', 'http://xhslink.com/o/abc:81',
    'http://xhslink.com:81/o/abc', 'http://user:pass@xhslink.com/o/abc',
    'http://v.douyin.com.evil.test/abc', 'http://www.douyin.com/video/123', 'http://bili22.cn/a'])
def test_http_entry_rejects_unlisted_paths_hosts_and_credentials(url):
    with pytest.raises(ValueError):
        ai_http.check_url(url, media=True, share_entry=True)


def test_http_entry_private_dns_and_credential_requests_rejected(monkeypatch):
    monkeypatch.setattr(socket, 'getaddrinfo', lambda *a, **k: [(2, 1, 6, '', ('127.0.0.1', 80))])
    with ai_http.PublicTransport() as transport:
        with pytest.raises(ValueError):
            transport.handle_request(httpx.Request('GET', 'http://v.douyin.com/a', extensions={'share_entry': True}))
        for method, headers in [('POST', {}), ('GET', {'Cookie': 'session=secret'}), ('GET', {'Authorization': 'Bearer secret'})]:
            with pytest.raises(ValueError):
                transport.handle_request(httpx.Request(method, 'http://v.douyin.com/a', headers=headers, extensions={'share_entry': True}))


def test_http_first_hop_strips_credentials_and_redirect_requires_https():
    seen = []
    def handler(request):
        seen.append(request)
        return httpx.Response(302, headers={'location': 'http://v.douyin.com/b'})
    with httpx.Client(transport=httpx.MockTransport(handler), headers={'Authorization': 'secret'}, cookies={'session': 'secret'}) as client:
        with pytest.raises(ValueError):
            parser.fetch(client, 'http://v.douyin.com/a', 1000)
    assert len(seen) == 1
    assert 'cookie' not in seen[0].headers and 'authorization' not in seen[0].headers


def test_cross_host_redirect_drops_even_domain_scoped_cookie():
    seen = []
    def handler(request):
        seen.append(request)
        if len(seen) == 1:
            return httpx.Response(302, headers={'location': 'https://www.douyin.com/end'})
        return httpx.Response(200, content=b'ok')
    with httpx.Client(transport=httpx.MockTransport(handler)) as client:
        parser.configure_client(client, 'douyin', {'cookies': {'douyin': 'session=secret'}})
        parser.fetch(client, 'https://v.douyin.com/start', 1000)
    assert seen[0].headers.get('cookie') == 'session=secret'
    assert 'cookie' not in seen[1].headers


@pytest.mark.parametrize('url,platform', [('https://r.rednote.com/a', 'xiaohongshu'),
    ('https://bili2233.cn/a', 'bilibili'), ('https://bili22.cn/a', 'bilibili'),
    ('https://bili23.cn/a', 'bilibili'), ('https://bili33.cn/a', 'bilibili'),
    ('https://t.bilibili.com/123', 'bilibili'), ('https://m.douyin.com/share/video/123', 'douyin'),
    ('https://so.douyin.com/video/detail?aweme_id=123', 'douyin'),
    ('https://abc.m.chenzhongtech.com/fw/photo/123', 'kuaishou')])
def test_added_share_domains(url, platform):
    assert parser.share_url(url) == (url, platform)
    assert local.allow_url(url) == url


def page(payload, state='__INITIAL_STATE__'):
    return '<script>window.' + state + '=' + json.dumps(payload) + '</script>'


def test_douyin_candidates_only_from_requested_aweme():
    payload = {'items': [{'aweme_id': '111', 'video': {'play_addr': {'url_list': ['https://cdn.example.test/wrong']}}},
        {'aweme_id': '222', 'desc': 'target', 'video': {'play_addr': {'url_list': ['https://cdn.example.test/one', 'https://cdn.example.test/two']},
         'bit_rate': [{'play_addr': {'url_list': ['https://cdn.example.test/three']}}]}}]}
    result = parser.page_metadata(page(payload), 'https://so.douyin.com/video/detail?aweme_id=222')
    assert result['video_candidates'] == ['https://cdn.example.test/one', 'https://cdn.example.test/two', 'https://cdn.example.test/three']
    assert result['video_url'] == result['video_candidates'][0]


def test_xhs_streams_backup_origin_and_graphic_separation():
    note = {'noteId': 'target', 'type': 'video', 'video': {'media': {'stream': {
        'h264': [{'masterUrl': 'https://cdn.example.test/a', 'backupUrls': ['https://cdn.example.test/b']}],
        'h265': [{'masterUrl': 'https://cdn.example.test/c'}]}}, 'consumer': {'originVideoKey': 'stream/key.mp4'}},
        'imageList': [{'urlDefault': 'https://cdn.example.test/cover.jpg'}]}
    result = parser.page_metadata(page({'noteDetailMap': {'target': {'note': note}}}), 'https://www.xiaohongshu.com/explore/target?xsec_token=synthetic')
    assert result['video_candidates'][:3] == ['https://cdn.example.test/a', 'https://cdn.example.test/b', 'https://cdn.example.test/c']
    assert result['video_candidates'][-1].endswith('/stream/key.mp4')
    assert not result['image_urls']
    note['type'] = 'normal'
    note.pop('video')
    result = parser.page_metadata(page(note), 'https://www.xiaohongshu.com/explore/target')
    assert not result['video_candidates'] and result['image_urls'] == ['https://cdn.example.test/cover.jpg']


@pytest.mark.parametrize('state', ['INIT_STATE', '__APOLLO_STATE__', '__INITIAL_STATE__'])
def test_kuaishou_atlas_and_target(state):
    result = parser.page_metadata(page({'photos': [{'photoId': 'other', 'mainMvUrls': [{'url': 'https://cdn.example.test/wrong'}]},
        {'photoId': 'target', 'caption': 'album', 'atlas': {'list': ['https://cdn.example.test/a.jpg', 'https://cdn.example.test/b.jpg']}}]}, state),
        'https://www.kuaishou.com/short-video/target')
    assert not result['video_url'] and result['copy_text'] == 'album'
    assert result['image_urls'] == ['https://cdn.example.test/a.jpg', 'https://cdn.example.test/b.jpg']


@pytest.mark.parametrize('challenge', [False, True])
def test_kuaishou_public_graphql_stops_result_two(challenge):
    calls = []
    def handler(request):
        calls.append(request)
        if request.url.path == '/graphql':
            assert request.method == 'POST'
            assert json.loads(request.content)['variables']['photoId'] == 'target'
            return httpx.Response(200, json={'data': {'visionVideoDetail': {'result': 2 if challenge else 1,
                'photo': {'id': 'target', 'photoUrl': 'https://cdn.example.test/movie.mp4'}}}})
        return httpx.Response(200, text='<body>public metadata</body>')
    with httpx.Client(transport=httpx.MockTransport(handler)) as client:
        if challenge:
            with pytest.raises(parser.UserActionRequired):
                parser.public_page(client, 'https://www.kuaishou.com/short-video/target')
        else:
            assert parser.public_page(client, 'https://www.kuaishou.com/short-video/target')['video_url'].endswith('/movie.mp4')
    assert calls[-1].url.path == '/graphql'


@pytest.mark.parametrize('endpoint', ['view', 'playurl'])
def test_bilibili_200_challenge_before_json(endpoint):
    def handler(request):
        if request.url.path.endswith('/' + endpoint):
            return httpx.Response(200, text='<body>请完成安全验证后继续访问</body>')
        if request.url.path.endswith('/view'):
            return httpx.Response(200, json={'code': 0, 'data': {'cid': 1}})
        return httpx.Response(200, text='<body>公开页</body>')
    with httpx.Client(transport=httpx.MockTransport(handler)) as client:
        with pytest.raises(parser.UserActionRequired):
            parser.public_page(client, 'https://www.bilibili.com/video/av123?p=2')


def test_bilibili_aid_page_selection_and_candidates():
    def handler(request):
        if request.url.path.endswith('/view'):
            assert request.url.params['aid'] == '123'
            return httpx.Response(200, json={'code': 0, 'data': {'cid': 1, 'pages': [{'page': 1, 'cid': 1}, {'page': 2, 'cid': 2}]}})
        if request.url.path.endswith('/playurl'):
            assert request.url.params['cid'] == '2'
            return httpx.Response(200, json={'code': 0, 'data': {'durl': [{'url': 'https://cdn.example.test/v', 'backup_url': ['https://cdn.example.test/backup']}],
                'dash': {'video': [{'baseUrl': 'https://cdn.example.test/dashv'}], 'audio': [{'baseUrl': 'https://cdn.example.test/dasha'}]}}})
        return httpx.Response(200, text='<body>公开页</body>')
    with httpx.Client(transport=httpx.MockTransport(handler)) as client:
        result = parser.public_page(client, 'https://www.bilibili.com/video/av123?p=2')
    assert result['video_candidates'] == ['https://cdn.example.test/v', 'https://cdn.example.test/backup']
    assert result['_dash']['video'].endswith('/dashv')


@pytest.mark.parametrize('sink', [False, True])
@pytest.mark.parametrize('status,length,body', [(206, 4, b'data'), (200, 12, b'data'), (200, 4, '<body>请先登录后继续访问</body>'.encode())])
def test_buffer_and_sink_both_reject_partial_or_challenge(sink, status, length, body):
    with httpx.Client(transport=httpx.MockTransport(lambda _: httpx.Response(status, headers={'Content-Length': str(length)}, content=body))) as client:
        with pytest.raises(ValueError):
            parser.fetch(client, 'https://cdn.example.test/v', 1000, io.BytesIO() if sink else None)


def test_download_candidate_retry_and_decode_stage(monkeypatch):
    visited = []
    def handler(request):
        visited.append(request.url.path)
        return httpx.Response(403) if request.url.path == '/one' else httpx.Response(200, content=b'synthetic-video')
    monkeypatch.setattr(ai_http, 'client', lambda _: httpx.Client(transport=httpx.MockTransport(handler)))
    saved, created = parser.prepare_assets(1, 10000, {'video_url': 'https://cdn.example.test/one',
        'video_candidates': ['https://cdn.example.test/one', 'https://cdn.example.test/two']}, {}, diagnostic_only=True)
    assert saved['video_asset_id'] and len(created) == 1 and visited == ['/one', '/two']


def test_decode_integrity_rejects_ffmpeg_errors_and_timeout(monkeypatch, tmp_path):
    from app import matrix_media
    path = tmp_path / 'broken.mp4'; path.write_bytes(b'video')
    monkeypatch.setattr(matrix_media, 'probe', lambda _: ({'video'}, 1000))
    monkeypatch.setattr(local, 'FULL_DECODE_CHECK', True)
    calls = []
    monkeypatch.setattr(local.subprocess, 'run', lambda command, **kwargs: calls.append((command, kwargs)) or SimpleNamespace(returncode=0, stderr=b'corrupt decoded frame'))
    with pytest.raises(ValueError, match='完整'):
        local.validate_video(path)
    assert calls[0][1]['timeout'] == 20
    assert calls[0][0][-3:] == ['-f', 'null', '-']


def test_weixin_metadata_has_local_upload_guidance():
    result = parser.page_metadata('<meta property="og:title" content="门店"><meta name="author" content="作者">',
                                  'https://channels.weixin.qq.com/example')
    assert result['author'] == '作者' and '上传' in result['next_action']

def test_browser_collects_target_json_candidates(tmp_path, monkeypatch):
    routes = []
    payload = {'items': [
        {'aweme_id':'111','video':{'play_addr':{'url_list':['https://cdn.example.test/wrong']}}},
        {'aweme_id':'222','video':{'play_addr':{'url_list':['https://cdn.example.test/one','https://cdn.example.test/two']}}},
    ]}
    def goto(*args, **kwargs):
        request = SimpleNamespace(url='https://www.douyin.com/public-json',method='GET',post_data=None,headers={})
        routes[0](SimpleNamespace(request=request,abort=lambda:pytest.fail('normal JSON should load'),fulfill=lambda **kw:None))
    page = SimpleNamespace(goto=goto,content=lambda:'<body>公开页</body>',url='https://www.douyin.com/video/222',
                           locator=lambda _:SimpleNamespace(inner_text=lambda **kw:''),wait_for_timeout=lambda _:None)
    context = SimpleNamespace(set_default_timeout=lambda _:None,add_cookies=lambda _:None,route=lambda p,fn:routes.append(fn),new_page=lambda:page,close=lambda:None)
    browser = SimpleNamespace(new_context=lambda **kw:context,close=lambda:None)
    class Runtime:
        def __enter__(self):return SimpleNamespace(chromium=SimpleNamespace(launch=lambda **kw:browser))
        def __exit__(self,*args):pass
    monkeypatch.setattr(local,'browser_path',lambda:'synthetic-browser')
    monkeypatch.setattr(ai_http,'client',lambda _:httpx.Client(transport=httpx.MockTransport(lambda _:httpx.Response(200,json=payload))))
    result=local.run_browser(page.url,{},'douyin',tmp_path,playwright_factory=Runtime)
    assert result['video_candidates']==['https://cdn.example.test/one','https://cdn.example.test/two']
    assert not result.get('local_video')


def test_bilibili_segment_list_is_not_a_complete_candidate():
    payload={'durl':[{'url':'https://cdn.example.test/segment1'},{'url':'https://cdn.example.test/segment2'}]}
    result=parser.page_metadata(page(payload),'https://www.bilibili.com/video/av123')
    assert not result['video_candidates'] and not result['video_url']
