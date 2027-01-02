"""Offline tests for exact-work extraction and whole-file verification."""
from contextlib import nullcontext
from io import BytesIO
import json
from pathlib import Path
import subprocess
from types import SimpleNamespace

import httpx
import pytest

from app import ai_http, media_parser as parser, media_parser_local as local, media_parser_worker as worker


WORK = '7724694807079193890'
PAGE = 'https://www.douyin.com/video/' + WORK
DETAIL = 'https://www.douyin.com/public/detail'
SOURCE = 'https://www.douyin.com/media/target.mp4'
CDN = 'https://cdn.example.test/movie.mp4'
OTHER = 'https://cdn.example.test/other.mp4'


def test_ego_lite_precedes_other_browsers(monkeypatch):
    monkeypatch.setattr(Path, 'is_file', lambda self: True)
    assert Path(local.browser_path()).as_posix() == 'D:/Program Files/Citro Labs/ego lite/Application/ego.exe'


@pytest.fixture
def browser(tmp_path, monkeypatch):
    """No browser process, no network. Each status/response is explicit."""
    monkeypatch.setattr(local, 'browser_path', lambda: 'test-ego')

    def run(responses, *, final=PAGE, html='<body>公开作品</body>', after=0):
        route = []
        pending = list(responses)
        count = 0

        def emit():
            while pending:
                url, response, source = pending.pop(0)
                current.append(response)
                req = SimpleNamespace(url=url, headers={}, method='GET', post_data=None,
                                      redirected_from=SimpleNamespace(url=source) if source else None)
                route[0](SimpleNamespace(request=req, fulfill=lambda **kw: None, abort=lambda: None))
                assert not current

        def tick(ms):
            nonlocal count
            count += 1
            if count >= after:
                emit()

        def launch(**kw):
            assert kw == dict(executable_path='test-ego', headless=True, timeout=4000)
            return SimpleNamespace(new_context=lambda **opts: context, close=lambda: None)

        current = []
        monkeypatch.setattr(ai_http, 'client', lambda _: httpx.Client(
            transport=httpx.MockTransport(lambda _: current.pop(0))))
        page = SimpleNamespace(url=final, content=lambda: html, goto=lambda *a, **k: None if after else emit(),
                               locator=lambda _: SimpleNamespace(inner_text=lambda **kw: ''), wait_for_timeout=tick)
        context = SimpleNamespace(route=lambda pattern, callback: route.append(callback), new_page=lambda: page,
                                  set_default_timeout=lambda _: None, close=lambda: None)
        runtime = SimpleNamespace(chromium=SimpleNamespace(launch=launch))
        return local.run_browser(PAGE, {}, 'douyin', tmp_path, playwright_factory=lambda: nullcontext(runtime))
    return run


def test_browser_delayed_target_data_and_range_response(browser, tmp_path, monkeypatch):
    def video(code):
        return httpx.Response(code, content=b'x' * 65536, headers={'content-type': 'video/mp4'})

    item = {'aweme_id': WORK, 'desc': '目标作品', 'video': {'play_addr': {'url_list': [SOURCE]}}}
    result = browser([
        ('https://www.douyin.com/comment/list', httpx.Response(200, json={'message': '请先登录后查看更多'}), None),
        (OTHER, video(200), None),
        ('https://cdn.example.test/unrelated.mp4', video(206), OTHER),
        (CDN, video(206), SOURCE),
        (DETAIL, httpx.Response(200, json={'aweme_detail': item}), None),
    ], after=11)
    assert result['_matched_id'] == WORK
    assert result['copy_text'] == '目标作品'
    assert result['video_candidates'] == [SOURCE, CDN]
    assert result['content_type'] == 'video'
    assert 'local_video' not in result
    assert not list(tmp_path.iterdir())

    fetched = []

    def full_download(request):
        assert 'range' not in request.headers
        fetched.append(str(request.url))
        if str(request.url) == SOURCE:
            return httpx.Response(403)
        return httpx.Response(200, content=b'whole-file', headers={'content-type': 'video/mp4'})

    monkeypatch.setattr(ai_http, 'client', lambda _: httpx.Client(transport=httpx.MockTransport(full_download)))
    saved, _ = parser.prepare_assets(1, 1000000, result, {}, diagnostic_only=True)
    assert fetched == [SOURCE, CDN]
    assert saved['video_asset_id'].size_bytes == len(b'whole-file')
    assert saved['source_audio_url'] == CDN


def test_only_confirmed_work_json_overrides_detail_player(browser):
    unrelated = {'aweme_id': '123', 'video': {'play_addr': OTHER}}
    missing_id = {'video': {'play_addr': OTHER}}
    result = browser([(DETAIL, httpx.Response(200, json=data), None) for data in (unrelated, missing_id)],
                     html=f'<video src="{SOURCE}"></video>')
    assert result['video_candidates'] == [SOURCE]


def test_no_unbound_video_capture_or_recommendation(browser, tmp_path):
    result = browser([(OTHER, httpx.Response(200, content=b'x' * 65536, headers={'content-type': 'video/mp4'}), None)],
                     html=f'<video src="{OTHER}"></video><video src="{CDN}"></video>')
    assert not result.get('video_url') and not result.get('local_video')
    assert not list(tmp_path.iterdir())


def test_browser_changed_target_rejected(browser):
    with pytest.raises(parser.ParseStageError) as exc:
        browser([], final='https://www.douyin.com/video/888', html=f'<video src="{OTHER}"></video>')
    assert exc.value.stage == 'target_mismatch'


@pytest.mark.parametrize('code', [200, 403])
def test_real_verification_stops_browser(browser, code):
    with pytest.raises(parser.UserActionRequired):
        browser([(DETAIL, httpx.Response(code, json={'status_msg': '请完成滑块验证'}), None)])


@pytest.mark.parametrize('reported', [WORK, '123', None])
def test_yt_dlp_checks_work_id_and_defers_decode(tmp_path, monkeypatch, reported):
    class Downloader:
        def extract_info(self, url, download):
            assert url == PAGE and download
            (tmp_path / 'media.mp4').write_bytes(b'test-file')
            return {'id': reported, 'title': '目标作品'}

    monkeypatch.setattr(ai_http, 'client', lambda _: httpx.Client(
        transport=httpx.MockTransport(lambda _: pytest.fail('Unexpected request'))))
    monkeypatch.setattr(local, 'validate_video', lambda _: pytest.fail('Decoder belongs in parent'))
    args = (PAGE, {}, 'douyin', tmp_path)
    def factory(_):
        return nullcontext(Downloader())
    if reported != WORK:
        with pytest.raises(parser.ParseStageError) as exc:
            local.run_yt_dlp(*args, factory=factory)
        assert exc.value.stage == 'target_mismatch'
    else:
        result = local.run_yt_dlp(*args, factory=factory)
        assert result['_matched_id'] == WORK
        assert Path(result['local_video']).name == 'media.mp4'


@pytest.mark.parametrize('error,stage', [(httpx.ReadTimeout, 'timeout'), (httpx.ConnectError, 'network')])
def test_worker_redacts_network_errors(monkeypatch, capsys, error, stage):
    def fail(*args):
        raise error('private upstream URL')
    body = {'url': PAGE, 'folder': '', 'engine': 'browser', 'platform': 'douyin', 'config': {}}
    monkeypatch.setattr(worker.sys, 'stdin', SimpleNamespace(buffer=BytesIO(json.dumps(body).encode())))
    monkeypatch.setattr(worker, 'run_browser', fail)
    worker.main()
    assert json.loads(capsys.readouterr().out) == {'error': 'engine_failed', 'failed_stage': stage}


def test_decode_distinguishes_real_video_from_audio_cover(tmp_path, monkeypatch):
    # Verify against FFmpeg itself with a local silent clip and a silent audio file
    # whose only video stream is an attached JPEG.
    ffmpeg = local.media_tools.ffmpeg_bin()
    monkeypatch.setattr(local, 'FULL_DECODE_CHECK', True)
    clip = tmp_path / 'clip.mp4'
    audio = tmp_path / 'cover.mp4'
    base = [ffmpeg, '-nostdin', '-v', 'error', '-f', 'lavfi', '-i', 'color=c=black:s=64x64:r=10:d=1']
    subprocess.run([*base, '-c:v', 'libx264', str(clip)], check=True, timeout=15, capture_output=True)
    subprocess.run([*base, '-f', 'lavfi', '-i', 'anullsrc=d=1', '-map', '0:v:0', '-map', '1:a:0',
                    '-frames:v', '1', '-c:v', 'mjpeg', '-disposition:v:0', 'attached_pic',
                    '-c:a', 'aac', str(audio)], check=True, timeout=15, capture_output=True)
    assert local.validate_video(clip) == clip
    with pytest.raises(parser.ParseStageError) as exc:
        local.validate_video(audio)
    assert exc.value.stage == 'decode_verify'
