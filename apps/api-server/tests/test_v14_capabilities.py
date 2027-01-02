"""v14 capability and protocol contracts; synthetic files and in-process HTTP only."""
import hashlib
import json
from io import BytesIO

import httpx
import pytest
from PIL import Image

from app import ai_channels, ai_http, ai_inference
from test_v10_multichannel_joojo import ADMIN, CREATIVE, channel, data, mock_http


def picture(path, size=(80, 80), kind='PNG'):
    Image.new('RGB', size, 'red').save(path, kind)
    return path


def qlmai(**changes):
    return {'provider_type': 'qlmai', 'base_url': 'https://www.qlmai.com/api/open/v1',
            'api_key': 'synthetic-key-v14', 'extra_headers': {}, 'default_model': 'h3-video', **changes}


@pytest.mark.parametrize('provider,code,refs,modes,audio,limit', [
    ('qlmai', 'h3-video-frames', None, ['first_last_frame'], 'fixed_on', 0),
    ('qlmai', 'h3-video', None, ['text', 'reference_images'], 'fixed_on', 9),
    ('qlmai', 'h3-video-flex', None, ['text', 'reference_images'], 'fixed_on', 9),
    ('qlmai', 'h3-video-prism', None, ['text', 'reference_images'], 'fixed_on', 9),
    ('joojo', 'test-video', 24, ['text', 'reference_images'], 'unsupported', 12),
    ('joojo', 'test-video', 0, ['text'], 'unsupported', 0),
    ('bailian', 'wan2.6-t2v', None, ['text'], 'toggle', 0),
    ('bailian', 'wan2.1-t2v-turbo', None, ['text'], 'unsupported', 0),
    ('bailian', 'wanx2.1-t2v-turbo', None, ['text'], 'unsupported', 0),
    ('bailian', 'unknown-video', None, ['text'], 'unsupported', 0),
    ('bailian', 'wan2.60-t2v', None, ['text'], 'unsupported', 0),
    ('bailian', 'wan2.5-t2v-preview', None, ['text'], 'toggle', 0),
    ('jimeng', 'seedance', None, ['text'], 'unsupported', 0),
    ('jimeng', 'doubao-seedance-1-0-pro', None, ['text'], 'unsupported', 0),
    ('jimeng', 'doubao-seedance-1-5-pro', None, ['text'], 'toggle', 0),
    ('jimeng', 'seedance-2-0', None, ['text'], 'toggle', 0),
    ('jimeng', 'unknown-video', None, ['text'], 'unsupported', 0),
    ('jimeng', 'seedance-20-0', None, ['text'], 'unsupported', 0),
    ('kling', 'kling-v1', None, ['text', 'reference_images', 'first_last_frame'], 'unsupported', 1),
    ('local_demo', 'demo-video', None, ['text', 'first_last_frame', 'reference_images'], 'toggle', 9),
])
def test_projection_real_capabilities(provider, code, refs, modes, audio, limit):
    result = ai_channels._projection({'provider_type': provider, 'capability': 'video_gen'},
                                    [{'id': code, 'ref_images': refs}])[0]
    assert result.get('supported_modes') == modes
    assert result['supports_audio'] is (audio == 'toggle')
    assert result['audio_mode'] == audio and result['max_ref_images'] == limit
    if code == 'h3-video-frames':
        assert result['durations'] == list(range(4, 16))


@pytest.mark.parametrize('provider,code', [('bailian', 'wan2.6-t2v'), ('jimeng', 'seedance-2-0')])
@pytest.mark.parametrize('declared', [True, False])
def test_audio_projection_respects_explicit_model_declaration(provider, code, declared):
    from app.creative_capabilities import project_capabilities
    for model_code in (code, 'custom-video'):
        result = project_capabilities(provider, {'id': model_code, 'supports_audio': declared})
        assert result['supports_audio'] is declared
        assert result['audio_mode'] == ('toggle' if declared else 'unsupported')


@pytest.mark.parametrize('provider,code,supported', [
    ('bailian', 'wan2.1-t2v-turbo', False), ('bailian', 'wan2.6-t2v', True),
    ('jimeng', 'unknown-video', False), ('jimeng', 'doubao-seedance-1-5-pro', True),
])
def test_audio_catalog_quote_and_generation_agree(client, login, monkeypatch, provider, code, supported):
    monkeypatch.setenv('LAIKE_OFFLINE', '0')
    row = data(client.post(ADMIN, headers=login('admin'), json=channel(
        provider_type=provider, default_model=code, models_json=[{'id': code, 'enabled': True}])))
    headers = login('coffee_direct')
    catalog = data(client.get(CREATIVE + '/video-models', headers=headers))
    selected = next(m for m in catalog['models'] if m['channel_id'] == row['id'])
    assert selected['supports_audio'] is supported
    assert selected['audio_mode'] == ('toggle' if supported else 'unsupported')
    sent = []
    monkeypatch.setattr(ai_inference, 'generate_video', lambda config, video: sent.append(video) or b'synthetic-video')
    body = {'mode': 'free', 'title': '原生音频', 'prompt': '产品展示', 'duration_sec': 5,
            'channel_id': row['id'], 'model_code': code, 'generate_audio': True}
    quote = client.post(CREATIVE + '/video_gen/quote', headers=headers, json=body)
    if supported:
        body['quote_id'] = data(quote)['quote_id']
    else:
        assert quote.status_code == 400 and quote.json()['code'] == 40001
    generated = client.post(CREATIVE + '/video_gen/creations', headers=headers, json=body)
    if supported:
        assert data(generated)['status'] == 'completed'
        assert len(sent) == 1 and sent[0]['generate_audio'] is True
    else:
        assert generated.status_code == 400 and generated.json()['code'] == 40001
        assert not sent


@pytest.mark.parametrize('enabled', [None, False, True])
def test_legacy_bailian_audio_payload(monkeypatch, enabled):
    from app import matrix_provider
    sent = []
    def handler(request):
        if request.method == 'POST':
            sent.append(json.loads(request.content))
            return httpx.Response(200, json={'output': {'task_id': 'legacy-task'}})
        return httpx.Response(200, json={'output': {'task_status': 'SUCCEEDED', 'video_url': 'https://media.example.test/video.mp4'}})
    monkeypatch.setattr(matrix_provider, '_download', lambda *_: b'video')
    video = {'mode': 'video', 'model_code': 'wan2.6-t2v', 'duration_sec': 5,
             'aspect_ratio': '9:16', 'resolution': '720p', 'prompt': '展示'}
    if enabled is not None:
        video['generate_audio'] = enabled
    with httpx.Client(transport=httpx.MockTransport(handler)) as http:
        assert matrix_provider.bailian(http, {'api_key': 'synthetic'}, video, []) == b'video'
    assert sent[0]['parameters']['audio'] is bool(enabled)


@pytest.mark.parametrize('username', ['coffee_direct', 'window_oem'])
def test_legacy_creative_audio_reaches_bailian(client, login, monkeypatch, username):
    from sqlalchemy import select
    from app import core, matrix_provider
    from app.core import Project
    headers = login(username)
    with core.transaction() as db:
        merchant = db.scalar(select(core.Merchant).join(core.User).where(core.User.username == username))
        if username == 'window_oem':
            project = db.get(Project, (merchant.agent_id, 'video_gen'))
            if project is None:
                project = Project(agent_id=merchant.agent_id, app_code='video_gen', config={})
                db.add(project)
            project.config = {**project.config, 'service_source': 'oem_own', 'api_key': 'synthetic-oem-key'}
        else:
            monkeypatch.setenv('BAILIAN_API_KEY', 'synthetic-platform-key')
    monkeypatch.setenv('LAIKE_OFFLINE', '0')
    sent = []
    def handler(request):
        if request.method == 'POST':
            sent.append(json.loads(request.content))
            return httpx.Response(200, json={'output': {'task_id': 'legacy-task'}})
        return httpx.Response(200, json={'output': {'task_status': 'SUCCEEDED', 'video_url': 'https://media.example.test/video.mp4'}})
    # Keep the actual legacy adapter and request serialization; isolate HTTP/media output only.
    def generate(config, video, refs):
        assert config.get('legacy') and not config.get('channel_id')
        assert config['api_key'] == ('synthetic-oem-key' if username == 'window_oem' else 'synthetic-platform-key')
        assert video['generate_audio'] is True
        with httpx.Client(transport=httpx.MockTransport(handler)) as http:
            return matrix_provider.bailian(http, config, video, refs)
    monkeypatch.setattr(matrix_provider, 'generate_media', generate)
    monkeypatch.setattr(matrix_provider, '_download', lambda *_: b'synthetic-video')
    result = data(client.post(CREATIVE + '/video_gen/creations', headers=headers, json={
        'mode': 'free', 'title': '原生声音', 'prompt': '产品展示', 'model_code': 'wan2.6-t2v',
        'channel_id': None, 'duration_sec': 5, 'generate_audio': True}))
    assert result['status'] == 'completed'
    assert sent[0]['parameters']['audio'] is True


def test_projection_intersects_declared_and_tariff_limits(client, login):
    body = channel(provider_type='qlmai', default_model='h3-video',
                   models_json=[{'id': 'h3-video', 'ref_images': 3}])
    row = data(client.post(ADMIN, headers=login('admin'), json=body))
    selected = next(m for m in data(client.get(CREATIVE + '/video-models', headers=login('coffee_direct')))['models']
                    if m['channel_id'] == row['id'])
    assert selected.get('max_ref_images') == 3


@pytest.mark.parametrize('reuse', [False, True])
def test_qlmai_upload_ready_and_put_complete(tmp_path, reuse):
    path = picture(tmp_path / 'ref.png')
    calls = []
    def handler(request):
        calls.append(request)
        if request.url.host == 'storage.example.test':
            assert request.method == 'PUT' and request.content == path.read_bytes()
            assert request.headers['x-upload-token'] == 'synthetic-upload-token'
            assert 'authorization' not in request.headers and 'cookie' not in request.headers
            return httpx.Response(204)
        assert request.headers['authorization'] == 'Bearer synthetic-key-v14'
        if request.url.path.endswith('/complete'):
            return httpx.Response(200, json={'asset_id': 'asset-1', 'state': 'READY'})
        assert json.loads(request.content) == {'filename': 'ref.png', 'content_type': 'image/png',
            'byte_length': path.stat().st_size, 'sha256': hashlib.sha256(path.read_bytes()).hexdigest()}
        return httpx.Response(200, json={'asset_id': 'asset-1', 'state': 'READY' if reuse else 'CREATED',
            'reused': reuse, 'upload': {'url': 'https://storage.example.test/upload?signature=synthetic',
                                     'headers': {'X-Upload-Token': 'synthetic-upload-token'}}})
    with httpx.Client(transport=httpx.MockTransport(handler)) as client:
        assert ai_inference._qlmai_upload(client, qlmai(), path) == 'asset-1'
    assert len(calls) == (1 if reuse else 3)


@pytest.mark.parametrize('size,kind', [((63, 80), 'PNG'), ((80, 63), 'JPEG'), ((4000, 3001), 'PNG'), ((80, 80), 'GIF')])
def test_qlmai_upload_rejects_invalid_image_before_network(tmp_path, size, kind):
    path = picture(tmp_path / ('ref.' + kind.lower()), size, kind)
    with httpx.Client(transport=httpx.MockTransport(lambda _: pytest.fail('must not upload'))) as client:
        with pytest.raises(ValueError):
            ai_inference._qlmai_upload(client, qlmai(), path)


@pytest.mark.parametrize('url', ['http://storage.example.test/upload', 'https://127.0.0.1/upload',
                               'https://user:secret@storage.example.test/upload'])
def test_qlmai_upload_rejects_unsafe_put_url(tmp_path, url):
    path = picture(tmp_path / 'ref.png')
    def handler(request):
        assert request.method == 'POST' and request.url.path.endswith('/uploads')
        return httpx.Response(200, json={'asset_id': 'asset-1', 'state': 'CREATED', 'upload': {'url': url, 'headers': {}}})
    with httpx.Client(transport=httpx.MockTransport(handler)) as client:
        with pytest.raises(ValueError):
            ai_inference._qlmai_upload(client, qlmai(), path)


@pytest.mark.parametrize('mode,model,roles', [
    ('first_last_frame', 'h3-video-frames', ['first_frame', 'last_frame']),
    ('reference_images', 'h3-video', ['reference_image', 'reference_image']),
])
def test_qlmai_actual_modes_and_inputs(tmp_path, monkeypatch, mode, model, roles):
    path = picture(tmp_path / 'ref.png')
    sent = []
    monkeypatch.setattr(ai_inference, '_qlmai_upload', lambda *_: 'uploaded-asset')
    def handler(request):
        if request.method == 'POST':
            sent.append(json.loads(request.content))
            return httpx.Response(200, json={'id': 'task-v14', 'status': 'completed',
                'outputs': [{'download_url': 'https://storage.example.test/result.mp4'}]})
        return httpx.Response(200, content=b'mock-video')
    mock_http(monkeypatch, handler)
    config = qlmai(default_model=model, first_frame_path=path, last_frame_path=path) if mode == 'first_last_frame' else qlmai(reference_paths=[path, path])
    result = ai_inference._video_content(config, {'prompt': '产品展示', 'duration_sec': 10,
        'aspect_ratio': '9:16', 'generation_mode': mode})
    assert result == b'mock-video' and len(sent) == 1
    assert sent[0]['mode'] == ('frames_to_video' if mode == 'first_last_frame' else 'image_to_video')
    assert sent[0]['inputs'] == [{'asset_id': 'uploaded-asset', 'role': role} for role in roles]


def test_frames_never_segment_or_send_without_frames(monkeypatch):
    mock_http(monkeypatch, lambda _: pytest.fail('must fail before any upstream request'))
    for duration, paths in [(16, {'first_frame_path': 'local.png'}), (3, {'first_frame_path': 'local.png'}), (10, {})]:
        with pytest.raises(ValueError):
            ai_inference._video_content(qlmai(default_model='h3-video-frames', **paths),
                {'prompt': '展示', 'duration_sec': duration, 'aspect_ratio': '9:16', 'generation_mode': 'first_last_frame'})


@pytest.mark.parametrize('provider,key', [('bailian', 'audio'), ('jimeng', 'generate_audio')])
@pytest.mark.parametrize('enabled', [False, True])
def test_audio_toggle_reaches_real_adapter(monkeypatch, provider, key, enabled):
    sent = []
    def request(client, config, path, payload=None, **kwargs):
        sent.append(payload)
        return {'output': {'task_id': 'task-v14'}} if provider == 'bailian' else {'id': 'task-v14'}
    monkeypatch.setattr(ai_inference, '_request', request)
    monkeypatch.setattr(ai_inference, '_poll', lambda *a, **kw: {'video_url': 'https://storage.example.test/result.mp4',
        'content': {'video_url': 'https://storage.example.test/result.mp4'}})
    monkeypatch.setattr(ai_inference, '_media', lambda *_: b'mock-video')
    mock_http(monkeypatch, lambda _: pytest.fail('unexpected network'))
    ai_inference._video_content(qlmai(provider_type=provider), {'prompt': '展示', 'duration_sec': 10,
        'aspect_ratio': '9:16', 'generate_audio': enabled})
    assert (sent[0]['parameters'] if provider == 'bailian' else sent[0])[key] is enabled


def test_kling_first_tail_payload(tmp_path, monkeypatch):
    path = picture(tmp_path / 'ref.png')
    sent = []
    monkeypatch.setattr(ai_inference, '_request', lambda c, cfg, endpoint, payload: sent.append((endpoint, payload)) or {'data': {'task_id': 'task'}})
    monkeypatch.setattr(ai_inference, '_poll', lambda *a, **k: {'task_result': {'videos': [{'url': 'https://media.example.test/result.mp4'}]}})
    ai_inference._kling(None, qlmai(provider_type='kling', first_frame_path=path, last_frame_path=path), '展示',
                        {'duration_sec': 5, 'aspect_ratio': '9:16', 'generation_mode': 'first_last_frame'})
    assert sent[0][0] == '/videos/image2video'
    assert sent[0][1]['image'] and sent[0][1]['image_tail']

def test_video_quote_snapshots_frames_audio_and_notes(client, login):
    from test_v14_drafts import upload_image
    headers = login('coffee_direct')
    aid = upload_image(client, headers)
    catalog = data(client.get(CREATIVE + '/video-models', headers=headers))
    model = next(m for m in catalog['models'] if m['provider_type']=='local_demo')
    body = {'model_code':model['model_code'],'channel_id':model.get('channel_id'),'generation_mode':'first_last_frame',
            'first_frame_asset_id':aid,'last_frame_asset_id':aid,'generate_audio':True,'extra_notes':'温暖光线',
            'duration_sec':5,'aspect_ratio':'9:16','resolution':'720p'}
    quoted = data(client.post(CREATIVE+'/video_gen/quote',headers=headers,json=body))
    from app import core
    from app.creative_pricing import CreativeQuote
    with core.transaction() as db:
        saved=db.get(CreativeQuote,quoted['quote_id'])
        assert saved.parameters['first_frame_asset_id']==aid
        assert saved.parameters['last_frame_asset_id']==aid
        assert saved.parameters['generate_audio'] is True
        assert saved.parameters['extra_notes']=='温暖光线'
    response=client.post(CREATIVE+'/video_gen/creations',headers=headers,json={**body,'quote_id':quoted['quote_id'],
        'mode':'free','title':'首尾帧','prompt':'产品展示','generate_audio':False})
    assert response.status_code==409
    other=login('window_oem')
    response=client.post(CREATIVE+'/video_gen/quote',headers=other,json=body)
    assert response.status_code==404 and response.json()['code']==40004


def test_unsupported_modes_and_missing_frames_never_create_quote(client,login):
    headers=login('coffee_direct')
    catalog=data(client.get(CREATIVE+'/video-models',headers=headers))
    model=next(m for m in catalog['models'] if m['provider_type']=='local_demo')
    base={'model_code':model['model_code'],'channel_id':model.get('channel_id'),'duration_sec':5}
    for fields in ({'generation_mode':'first_last_frame'}, {'generation_mode':'reference_images'}, {'generation_mode':'text','first_frame_asset_id':123}):
        response=client.post(CREATIVE+'/video_gen/quote',headers=headers,json={**base,**fields})
        assert response.status_code==400
