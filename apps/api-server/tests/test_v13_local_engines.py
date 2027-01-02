"""Exercise the real engine adapters with injected local libraries; no live network."""
from pathlib import Path
from types import SimpleNamespace

import httpx
import pytest

from app import ai_http, media_parser, media_parser_local as local, matrix_media


def test_video_validation_uses_shared_probe_contract(tmp_path, monkeypatch):
    path = tmp_path / 'video.mp4'
    path.write_bytes(b'synthetic-file')
    monkeypatch.setattr(matrix_media, 'probe', lambda _: ({'video', 'audio'}, 15000))
    assert local.validate_video(path) == path
    monkeypatch.setattr(matrix_media, 'probe', lambda _: ({'audio'}, 15000))
    with pytest.raises(ValueError):
        local.validate_video(path)


def test_ytdlp_api_is_bounded_and_imports_valid_media(tmp_path, monkeypatch):
    options = {}
    class Downloader:
        def __init__(self, value): options.update(value)
        def __enter__(self): return self
        def __exit__(self, *args): pass
        def extract_info(self, url, download):
            assert download is True and url == 'https://v.douyin.com/example'
            (tmp_path / 'media.mp4').write_bytes(b'synthetic-file')
            return {'title': 'Example'}
    monkeypatch.setattr(matrix_media, 'probe', lambda _: ({'video', 'audio'}, 15000))
    monkeypatch.setattr(ai_http, 'client', lambda _: httpx.Client(transport=httpx.MockTransport(lambda _: pytest.fail('no live network'))))
    result = local.run_yt_dlp('https://v.douyin.com/example', {}, 'douyin', tmp_path, factory=Downloader)
    assert Path(result['local_video']).is_file()
    assert options['max_filesize'] == 200 * 1024 * 1024
    assert options['merge_output_format'] == 'mp4' and options['ffmpeg_location']
    assert options['socket_timeout'] <= 10 and options['noplaylist']
    assert options['http_headers'] == {'Referer': local.REFERERS['douyin']}


@pytest.mark.parametrize('challenge', [False, True])
def test_browser_injection_closes_resources_and_stops_verification(tmp_path, monkeypatch, challenge):
    closed, injected = [], []
    html = '<body>请完成滑块验证后继续访问</body>' if challenge else '<video src="https://www.douyin.com/video.mp4"></video>'
    page = SimpleNamespace(goto=lambda *a, **k: None, content=lambda: html, url='https://www.douyin.com/example',
                           locator=lambda _: SimpleNamespace(inner_text=lambda **k: '请完成滑块验证后继续访问' if challenge else ''),
                           wait_for_timeout=lambda _: None)
    context = SimpleNamespace(set_default_timeout=lambda _: None, add_cookies=lambda value: injected.extend(value),
                              route=lambda *a: None, new_page=lambda: page, close=lambda: closed.append('context'))
    browser = SimpleNamespace(new_context=lambda **k: context, close=lambda: closed.append('browser'))
    class Runtime:
        def __enter__(self): return SimpleNamespace(chromium=SimpleNamespace(launch=lambda **k: browser))
        def __exit__(self, *a): pass
    monkeypatch.setattr(local, 'browser_path', lambda: 'synthetic-chrome')
    monkeypatch.setattr(ai_http, 'client', lambda _: httpx.Client(transport=httpx.MockTransport(lambda _: pytest.fail('no live network'))))
    if challenge:
        with pytest.raises(media_parser.UserActionRequired):
            local.run_browser(page.url, {'cookies': {'douyin': 'session=synthetic'}}, 'douyin', tmp_path, playwright_factory=Runtime)
    else:
        assert local.run_browser(page.url, {'cookies': {'douyin': 'session=synthetic'}}, 'douyin', tmp_path, playwright_factory=Runtime)['video_url']
    assert closed == ['context', 'browser']
    assert injected[0]['url'] == 'https://www.douyin.com/'


def test_cookie_jar_is_platform_scoped(monkeypatch):
    seen = []
    def handler(request):
        seen.append((request.url.host, request.headers.get('cookie'), request.headers.get('referer')))
        return httpx.Response(200, content=b'media')
    with httpx.Client(transport=httpx.MockTransport(handler)) as client:
        media_parser.configure_client(client, 'douyin', {'cookies': {'douyin': 'session=synthetic', 'bilibili': 'other=private'}})
        media_parser.fetch(client, 'https://www.douyin.com/a', 100)
        media_parser.fetch(client, 'https://cdn.example.test/a', 100)
    assert seen[0][1] == 'session=synthetic' and seen[1][1] is None
    assert seen[1][2] == 'https://www.douyin.com/'


def test_ytdlp_http_error_verification_is_not_a_generic_failure(tmp_path, monkeypatch):
    from yt_dlp import YoutubeDL
    monkeypatch.setattr(ai_http, 'client', lambda _: httpx.Client(transport=httpx.MockTransport(
        lambda _: httpx.Response(403, text='<body>请完成滑块验证后继续访问</body>'))))
    monkeypatch.setattr(YoutubeDL, 'extract_info', lambda self, url, download: self.urlopen(url))
    with pytest.raises(media_parser.UserActionRequired):
        local.run_yt_dlp('https://v.douyin.com/example', {}, 'douyin', tmp_path)


def test_download_domain_catalog():
    expected = {'chenzhongtech.com', 'kwimgs.com', 'kwaizt.com', 'douyincdn.com',
                'douyinstatic.com', 'zjcdn.com', 'zijieapi.com', 'bytegoofy.com',
                'bytegecko.com', 'akamaized.net', 'biliapi.com', 'xhscdn.net'}
    assert expected <= set(local.DOMAINS)


def test_ytdlp_keeps_extractor_headers_and_scopes_cookies_on_public_redirects(tmp_path, monkeypatch):
    from yt_dlp import YoutubeDL
    from yt_dlp.networking import Request
    seen, checked = [], []
    check_url = ai_http.check_url
    def check(url, **kwargs):
        checked.append((url, kwargs))
        return check_url(url, **kwargs)
    def handler(request):
        seen.append(request)
        if request.url.path == '/redirect':
            return httpx.Response(302, headers={'location': 'https://pcdn.example.test/full.mp4'})
        return httpx.Response(200, content=b'synthetic-media')
    def extract(self, url, download):
        headers = {'User-Agent': 'desktop-Chrome/extractor', 'Cookie': 'extractor=synthetic',
                   'Authorization': 'synthetic', 'Host': 'unused.example.test',
                   'Referer': local.REFERERS['bilibili'], 'Origin': 'https://www.bilibili.com'}
        self.urlopen(Request('https://www.bilibili.com/redirect', headers=headers)).close()
        self.urlopen(Request('https://pcdn.example.test/direct.mp4', headers=headers)).close()
        self.urlopen('https://www.bilibili.com/own').close()
        self.urlopen('https://pcdn.example.test/plain.mp4').close()
        (tmp_path / 'media.mp4').write_bytes(b'synthetic-file')
        return {'title': 'Offline'}
    monkeypatch.setattr(ai_http, 'check_url', check)
    monkeypatch.setattr(ai_http, 'client', lambda _: httpx.Client(transport=httpx.MockTransport(handler)))
    monkeypatch.setattr(YoutubeDL, 'extract_info', extract)
    monkeypatch.setattr(local, 'validate_video', Path)
    local.run_yt_dlp('https://www.bilibili.com/video/example',
                     {'cookies': {'bilibili': 'owner=synthetic'}}, 'bilibili', tmp_path)
    assert seen[0].headers['cookie'] == 'extractor=synthetic'
    assert seen[3].headers['cookie'] == 'owner=synthetic'
    for request in seen:
        assert 'authorization' not in request.headers
        assert request.headers['host'] == request.url.host
        if request.url.host == 'pcdn.example.test':
            assert 'cookie' not in request.headers
    for request in seen[:3]:
        assert request.headers['user-agent'] == 'desktop-Chrome/extractor'
        assert request.headers['referer'] == local.REFERERS['bilibili']
        assert request.headers['origin'] == 'https://www.bilibili.com'
    assert all((str(request.url), {'media': True}) in checked for request in seen)


def test_worker_uses_api_package_directory(tmp_path, monkeypatch):
    captured = {}
    class Process:
        returncode = 0
        def communicate(self, *args, **kwargs): return b'{}', b''
        def poll(self): return 0
    def popen(*args, **kwargs):
        captured.update(kwargs)
        return Process()
    monkeypatch.delenv('LAIKE_OFFLINE')
    monkeypatch.setattr(local.subprocess, 'Popen', popen)
    local._worker('yt_dlp', 'https://v.douyin.com/example', {}, 'douyin', tmp_path, 10)
    assert captured['cwd'] == str(Path(local.__file__).resolve().parents[1])


def test_ytdlp_extractor_cookie_jar_keeps_domain_and_path_scope(tmp_path, monkeypatch):
    from http.cookiejar import Cookie
    from yt_dlp import YoutubeDL
    seen = []
    def handler(request):
        seen.append(request)
        return httpx.Response(200, content=b'synthetic-media')
    def extract(self, url, download):
        self.cookiejar.set_cookie(Cookie(0, 'extractor', 'synthetic', None, False,
                                        '.bilibili.com', True, True, '/api', True,
                                        True, None, True, None, None, {}))
        for target in ('https://www.bilibili.com/api/info', 'https://www.bilibili.com/other',
                       'https://pcdn.example.test/api/full.mp4'):
            self.urlopen(target).close()
        (tmp_path / 'media.mp4').write_bytes(b'synthetic-file')
        return {}
    monkeypatch.setattr(ai_http, 'client', lambda _: httpx.Client(transport=httpx.MockTransport(handler)))
    monkeypatch.setattr(YoutubeDL, 'extract_info', extract)
    monkeypatch.setattr(local, 'validate_video', Path)
    local.run_yt_dlp('https://www.bilibili.com/video/example',
                     {'cookies': {'bilibili': 'owner=synthetic'}}, 'bilibili', tmp_path)
    assert 'extractor=synthetic' in seen[0].headers['cookie']
    assert 'owner=synthetic' in seen[0].headers['cookie']
    assert seen[1].headers['cookie'] == 'owner=synthetic'
    assert 'cookie' not in seen[2].headers
    assert all('iPhone' not in request.headers['user-agent'] for request in seen)


@pytest.mark.parametrize('status_code,size,captured', [(206, 65536, False), (200, 32767, False), (200, 32768, True)])
def test_browser_only_captures_complete_video_and_preserves_context(tmp_path, monkeypatch, status_code, size, captured):
    seen, routes = [], []
    def handler(request):
        seen.append(request)
        return httpx.Response(status_code, headers={'content-type': 'video/mp4'}, content=b'x' * size)
    def goto(*args, **kwargs):
        request = SimpleNamespace(url='https://pcdn.example.test/full.mp4', method='GET', post_data=None,
                                  headers={'referer': 'https://www.bilibili.com/video/example',
                                           'origin': 'https://www.bilibili.com', 'cookie': 'ignored=synthetic'})
        routes[0](SimpleNamespace(request=request, abort=lambda: pytest.fail('public media must load'), fulfill=lambda **k: None))
    page = SimpleNamespace(goto=goto, content=lambda: '<body>公开页面</body>', url='https://www.bilibili.com/video/example',
                           locator=lambda _: SimpleNamespace(inner_text=lambda **k: ''), wait_for_timeout=lambda _: None)
    context = SimpleNamespace(set_default_timeout=lambda _: None, add_cookies=lambda _: None,
                              route=lambda pattern, fn: routes.append(fn), new_page=lambda: page, close=lambda: None)
    browser = SimpleNamespace(new_context=lambda **k: context, close=lambda: None)
    class Runtime:
        def __enter__(self): return SimpleNamespace(chromium=SimpleNamespace(launch=lambda **k: browser))
        def __exit__(self, *a): pass
    monkeypatch.setattr(local, 'browser_path', lambda: 'synthetic-chrome')
    monkeypatch.setattr(local, 'validate_video', Path)
    monkeypatch.setattr(ai_http, 'client', lambda _: httpx.Client(transport=httpx.MockTransport(handler)))
    result = local.run_browser(page.url, {'cookies': {'bilibili': 'owner=synthetic'}}, 'bilibili', tmp_path, playwright_factory=Runtime)
    assert bool(result.get('local_video')) is captured
    assert len(list(tmp_path.glob('captured-*'))) == int(captured)
    assert seen[0].headers['referer'] == page.url
    assert seen[0].headers['origin'] == 'https://www.bilibili.com'
    assert 'cookie' not in seen[0].headers
