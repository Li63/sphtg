"""v11-A contracts; all remote traffic is intercepted by MockTransport."""
import json

import httpx
import pytest

from app import ai_http


def data(response):
    assert response.status_code == 200, response.text
    assert response.json()['code'] == 0, response.text
    return response.json()['data']


def mock_http(monkeypatch, handler):
    monkeypatch.setattr(ai_http, 'client', lambda timeout: httpx.Client(transport=httpx.MockTransport(handler)))


@pytest.mark.parametrize('url,platform', [
    ('https://v.douyin.com/abc/', 'douyin'), ('https://xhslink.com/abc', 'xiaohongshu'),
    ('https://v.kuaishou.com/abc', 'kuaishou'), ('https://channels.weixin.qq.com/abc', 'weixin'),
    ('https://b23.tv/abc', 'bilibili')])
def test_public_parser_platforms(monkeypatch, url, platform):
    from app import media_parser
    mock_http(monkeypatch, lambda r: httpx.Response(200, text='<meta property="og:title" content="门店"><script>window.__INITIAL_STATE__={"video":{"play_addr":{"url_list":["https://cdn.example.test/v.mp4"]}}};</script>'))
    result = media_parser.parse_link('分享口令 ' + url, {})
    assert result['platform'] == platform
    assert result['parser_tier'] == 1
    assert result['video_url'] == 'https://cdn.example.test/v.mp4'


def test_asr_submit_poll_download(monkeypatch):
    from app import asr_service
    monkeypatch.setenv('LAIKE_OFFLINE', '0')
    monkeypatch.setattr(asr_service.time, 'sleep', lambda _: None)
    calls = []
    def handler(request):
        calls.append(request)
        if request.url.host == 'cdn.example.test':
            assert 'authorization' not in request.headers
            return httpx.Response(200, json={'transcripts': [{'text': '你好，欢迎。', 'sentences': [{'begin_time': 0, 'end_time': 1200, 'text': '你好，欢迎。'}]}]})
        assert request.headers['authorization'] == 'Bearer synthetic-v11a'
        if request.method == 'POST':
            assert request.headers['x-dashscope-async'] == 'enable'
            assert json.loads(request.content) == {'model': 'qwen3-asr-flash-filetrans', 'input': {'file_url': 'https://cdn.example.test/a.mp3'}, 'parameters': {'channel_id': [0], 'enable_itn': True, 'enable_words': True}}
            return httpx.Response(200, json={'output': {'task_id': 'job-1'}})
        return httpx.Response(200, json={'output': {'task_status': 'SUCCEEDED', 'results': [{'transcription_url': 'https://cdn.example.test/result.json'}]}})
    mock_http(monkeypatch, handler)
    result = asr_service.transcribe({'provider_type': 'bailian', 'base_url': 'https://dashscope.aliyuncs.com/api/v1', 'api_key': 'synthetic-v11a', 'default_model': 'qwen3-asr-flash-filetrans'}, 'https://cdn.example.test/a.mp3')
    assert result['original_text'] == '你好，欢迎。'
    assert result['transcript_segments'] == [{'start_ms': 0, 'end_ms': 1200, 'text': '你好，欢迎。'}]
    assert len(calls) == 3


BASE = '/api/v1/merchant/viral-clone/studios'


def studio(client, headers):
    return data(client.post(BASE, headers=headers, json={'name': '测试追爆'}))


def upload(client, headers, kind='video'):
    return data(client.post('/api/v1/merchant/assets/upload', headers=headers,
        files={'file': ('source.mp4' if kind == 'video' else 'source.mp3', b'synthetic-media', 'video/mp4' if kind == 'video' else 'audio/mpeg')}))


@pytest.mark.parametrize('status', [403, 429])
def test_parser_paid_and_upload_fallback(monkeypatch, status):
    from app import media_parser
    calls = []
    def handler(request):
        calls.append(request)
        if request.url.host == 'parser.example.test':
            assert request.headers['authorization'] == 'Bearer synthetic-parser'
            return httpx.Response(200, json={'data': {'title': '图文', 'images': [{'url': 'https://cdn.example.test/1.jpg'}, {'url': 'https://cdn.example.test/2.jpg'}]}})
        return httpx.Response(status)
    mock_http(monkeypatch, handler)
    result = media_parser.parse_link('https://xhslink.com/a', {'enabled': True, 'base_url': 'https://parser.example.test/parse', 'api_key': 'synthetic-parser'})
    assert result['parser_tier'] == 2 and result['content_type'] == 'image_set'
    assert len(result['image_urls']) == 2
    result = media_parser.parse_link('https://xhslink.com/a', {})
    assert result['parser_tier'] == 3 and result['fallback_tip']


def test_parse_persists_private_assets_without_charging(client, login, monkeypatch):
    from app import assets, core
    from sqlalchemy import select
    shop, other = login('coffee_direct'), login('window_oem')
    row = studio(client, shop)
    def handler(request):
        if request.url.host == 'b23.tv':
            return httpx.Response(302, headers={'location': 'https://www.bilibili.com/video/BVtest'})
        if request.url.host == 'www.bilibili.com':
            return httpx.Response(200, text='<script>window.__INITIAL_STATE__={"title":"图文","images":[{"url":"https://cdn.example.test/a.jpg"},{"url":"https://cdn.example.test/b.jpg"}]};</script>')
        return httpx.Response(200, content=b'image-content')
    mock_http(monkeypatch, handler)
    with core.transaction() as db:
        merchant = db.scalar(select(core.Merchant).join(core.Merchant.user).where(core.User.username == 'coffee_direct'))
        mid, before, used = merchant.id, merchant.credit_balance, merchant.used_bytes
    result = data(client.post(f'{BASE}/{row["id"]}/parse-link', headers=shop, json={'source_url': '分享 https://b23.tv/abc'}))
    assert result['source_platform'] == 'bilibili' and result['source_content_type'] == 'image_set'
    ids = result['parse_result']['image_asset_ids']
    assert len(ids) == 2
    with core.transaction() as db:
        merchant = db.get(core.Merchant, mid)
        assert merchant.credit_balance == before and merchant.used_bytes == used + 26
        assert all(db.get(assets.Asset, aid).merchant_id == mid and assets.asset_path(db.get(assets.Asset, aid)).exists() for aid in ids)
    assert client.post(f'{BASE}/{row["id"]}/parse-link', headers=other, json={'source_url': 'https://b23.tv/a'}).status_code != 200


def test_asr_required_key_replay_refund_and_isolation(client, login, idem, monkeypatch):
    from app import asr_service, core, billing
    from sqlalchemy import select
    shop, other = login('coffee_direct'), login('window_oem')
    row, asset = studio(client, shop), upload(client, shop)
    foreign = upload(client, other)
    path = f'{BASE}/{row["id"]}/transcribe'
    assert client.post(path, headers=shop, json={'asset_id': asset['id']}).status_code == 400
    assert client.post(path, headers=idem(shop), json={'asset_id': foreign['id']}).status_code != 200
    calls = []
    def transcribe(config, source):
        calls.append(source)
        return {'original_text': '高精度原稿。', 'transcript_segments': [{'start_ms': 0, 'end_ms': 1000, 'text': '高精度原稿。'}], 'provider': 'bailian'}
    monkeypatch.setattr(asr_service, 'transcribe', transcribe)
    headers = idem(shop)
    result = data(client.post(path, headers=headers, json={'asset_id': asset['id']}))
    assert result['original_text'] == '高精度原稿。' and len(result['transcript_segments_json']) == 1
    assert data(client.post(path, headers=headers, json={'asset_id': asset['id']}))['task_id'] == result['task_id']
    assert len(calls) == 1
    with core.transaction() as db:
        task = db.get(billing.Task, result['task_id'])
        mid, balance = task.merchant_id, db.get(core.Merchant, task.merchant_id).credit_balance
    monkeypatch.setattr(asr_service, 'transcribe', lambda *_: (_ for _ in ()).throw(ValueError('synthetic failure')))
    failed = client.post(path, headers=idem(shop), json={'asset_id': asset['id']})
    assert failed.status_code == 400
    with core.transaction() as db:
        assert db.get(core.Merchant, mid).credit_balance == balance
        assert db.scalar(select(billing.Task).filter_by(task_id=failed.json()['data']['task_id'])).status == 'failed'


def test_parser_settings_mask_and_asr_defaults(client, login):
    admin = login('admin')
    response = data(client.put('/api/v1/admin/system-settings', headers=admin, json={'media_parser': {'enabled': True, 'provider': 'custom_json', 'base_url': 'https://parser.example.test/parse', 'api_key': 'synthetic-parser', 'timeout_sec': 12}}))
    assert 'api_key' not in response['media_parser'] and response['media_parser']['api_key_masked']
    row = data(client.post('/api/v1/admin/ai-channels', headers=admin, json={'capability': 'asr', 'name': '千问语音识别', 'is_default': True}))
    assert row['default_model'] == 'qwen3-asr-flash-filetrans'
    assert row['base_url'] == 'https://dashscope.aliyuncs.com/api/v1'


@pytest.mark.parametrize('payload', [
    {'note': {'video': {'media': {'stream': {'h264': [{'masterUrl': 'https://cdn.example.test/v.mp4'}]}}}}},
    {'photo': {'mainMvUrls': [{'url': 'https://cdn.example.test/v.mp4'}], 'caption': '快手作品'}},
    {'objectDesc': {'media': [{'mediaType': 4, 'url': 'https://cdn.example.test/v.mp4'}]}},
])
def test_native_public_metadata_shapes(payload):
    from app.media_parser import metadata
    assert metadata(payload)['video_url'] == 'https://cdn.example.test/v.mp4'


def test_expired_media_uses_paid_tier_without_database_lock(client, login, monkeypatch):
    from app import core
    admin, shop = login('admin'), login('coffee_direct')
    data(client.put('/api/v1/admin/system-settings', headers=admin, json={'media_parser': {'enabled': True, 'base_url': 'https://parser.example.test/parse'}}))
    row = studio(client, shop)
    calls = []
    def handler(request):
        calls.append(str(request.url))
        with core.transaction() as db:
            assert db.get(core.Merchant, 1)  # A second writer can proceed during every HTTP request.
        if request.url.host == 'v.douyin.com':
            return httpx.Response(200, text='<video src="https://cdn.example.test/expired.mp4"></video>')
        if request.url.path.endswith('expired.mp4'):
            return httpx.Response(403)
        if request.url.host == 'parser.example.test':
            return httpx.Response(200, json={'video_url': 'https://cdn.example.test/fresh.mp4'})
        return httpx.Response(200, content=b'fresh-video')
    mock_http(monkeypatch, handler)
    result = data(client.post(f'{BASE}/{row["id"]}/parse-link', headers=shop, json={'source_url': 'https://v.douyin.com/a'}))
    assert result['parse_result']['parser_tier'] == 2 and result['parse_result']['video_asset_id']
    assert len(calls) == 4


def test_local_upload_binding_and_quota(client, login, monkeypatch):
    from app import core
    shop, other = login('coffee_direct'), login('window_oem')
    row, own, foreign = studio(client, shop), upload(client, shop, 'audio'), upload(client, other)
    path = f'{BASE}/{row["id"]}/source-assets'
    assert client.post(path, headers=shop, json={'asset_ids': [foreign['id']]}).status_code == 404
    result = data(client.post(path, headers=shop, json={'asset_ids': [own['id']]}))
    assert result['source_media_json']['audio_asset_id'] == own['id']
    assert result['source_media_json']['parser_tier'] == 3
    with core.transaction() as db:
        merchant = db.get(core.Merchant, 1)
        merchant.used_bytes = merchant.storage_limit_mb * core.MB
    mock_http(monkeypatch, lambda _: pytest.fail('空间不足时不应请求网络'))
    assert client.post(f'{BASE}/{row["id"]}/parse-link', headers=shop, json={'source_url': 'https://b23.tv/a'}).json()['code'] == 20004


def test_download_stream_limits_and_redirect_validation(monkeypatch):
    from app import media_parser
    class Chunks(httpx.SyncByteStream):
        def __iter__(self):
            yield b'a' * 65536
            yield b'b' * 65536
    with httpx.Client(transport=httpx.MockTransport(lambda _: httpx.Response(200, stream=Chunks()))) as client:
        with pytest.raises(ValueError):
            media_parser.fetch(client, 'https://cdn.example.test/v.mp4', 70000)
    with httpx.Client(transport=httpx.MockTransport(lambda _: httpx.Response(302, headers={'location': 'https://127.0.0.1/a'}))) as client:
        with pytest.raises(ValueError):
            media_parser.fetch(client, 'https://cdn.example.test/a', 100)


@pytest.mark.parametrize('state', ['FAILED', 'CANCELED', 'RUNNING'])
def test_asr_http_failure_refunds_once(client, login, idem, monkeypatch, state):
    from app import asr_service
    monkeypatch.setenv('LAIKE_OFFLINE', '0')
    monkeypatch.setattr(asr_service.time, 'sleep', lambda _: None)
    admin, shop = login('admin'), login('coffee_direct')
    data(client.post('/api/v1/admin/ai-channels', headers=admin, json={'capability': 'asr', 'name': '千问', 'api_key': 'synthetic-asr', 'is_default': True}))
    row, own = studio(client, shop), upload(client, shop)
    from contextlib import contextmanager
    @contextmanager
    def public_audio(*_):
        yield 'https://cdn.example.test/a.mp3'
    monkeypatch.setattr(asr_service, 'audio_url', public_audio)
    calls = []
    def handler(request):
        calls.append(request)
        return httpx.Response(200, json={'output': {'task_id': 'task-1'} if request.method == 'POST' else {'task_status': state}})
    mock_http(monkeypatch, handler)
    headers = idem(shop)
    response = client.post(f'{BASE}/{row["id"]}/transcribe', headers=headers, json={'asset_id': own['id']})
    assert response.status_code == 400
    count = len(calls)
    assert client.post(f'{BASE}/{row["id"]}/transcribe', headers=headers, json={'asset_id': own['id']}).json()['code'] != 0
    assert len(calls) == count
    task = data(client.get('/api/v1/merchant/tasks/' + response.json()['data']['task_id'], headers=shop))
    assert task['refund_status'] == 'full' and task['net_points'] == '0.00'
    assert [item['scene'] for item in task['ledgers']] == ['charge', 'refund']


def test_asr_demo_production_and_disabled_fallback(monkeypatch):
    from app import asr_service
    result = asr_service.transcribe({'fallback_to_local_demo': True}, '/missing.mp4')
    assert result['demo'] and result['transcript_segments']
    with pytest.raises(ValueError):
        asr_service.transcribe({'fallback_to_local_demo': False}, '/missing.mp4')
    monkeypatch.setenv('LAIKE_ENV', 'production')
    with pytest.raises(ValueError):
        asr_service.transcribe({'fallback_to_local_demo': True}, '/missing.mp4')


def test_asr_local_audio_oss_signed_url_and_cleanup(monkeypatch, tmp_path):
    from app import asr_service
    monkeypatch.setenv('LAIKE_OFFLINE', '0')
    args = []
    monkeypatch.setattr(asr_service.media_tools, 'resolve_binary', lambda _: 'ffmpeg')
    def ffmpeg(command, **kwargs):
        args.extend(command)
        from pathlib import Path
        Path(command[-1]).write_bytes(b'mp3-audio')
    monkeypatch.setattr(asr_service.subprocess, 'run', ffmpeg)
    calls = []
    def handler(request):
        calls.append(request)
        return httpx.Response(200)
    mock_http(monkeypatch, handler)
    cfg = {'merchant_id': 77, 'storage': {'oss_enabled': True, 'oss_endpoint': 'https://oss-cn-beijing.aliyuncs.com', 'oss_bucket': 'synthetic-bucket', 'oss_access_key_id': 'synthetic-id', 'oss_access_key_secret': 'synthetic-secret'}}
    with asr_service.audio_url(cfg, tmp_path / 'source.mp4') as url:
        assert '/asr-temp/77/' in url and 'Signature=' in url and 'Expires=' in url
        assert 'synthetic-secret' not in url
        assert calls[0].method == 'PUT' and calls[0].content == b'mp3-audio'
    assert calls[-1].method == 'DELETE'
    assert args[args.index('-ar') + 1] == '16000' and args[args.index('-ac') + 1] == '1'


def test_asr_all_models_disabled_prevents_request(client, login, idem, monkeypatch):
    admin, shop = login('admin'), login('coffee_direct')
    data(client.post('/api/v1/admin/ai-channels', headers=admin, json={'capability': 'asr', 'name': '停用模型', 'is_default': True, 'models_json': [{'id': 'qwen3-asr-flash-filetrans', 'enabled': False}]}))
    row, own = studio(client, shop), upload(client, shop)
    mock_http(monkeypatch, lambda _: pytest.fail('已下架模型不可请求'))
    response = client.post(f'{BASE}/{row["id"]}/transcribe', headers=idem(shop), json={'asset_id': own['id']})
    assert response.status_code == 400 and '上架' in response.json()['message']


def test_asr_removing_all_models_does_not_recreate_them(client, login):
    admin = login('admin')
    row = data(client.post('/api/v1/admin/ai-channels', headers=admin, json={'capability': 'asr', 'name': '千问'}))
    row = data(client.put(f'/api/v1/admin/ai-channels/{row["id"]}', headers=admin, json={'models_json': []}))
    assert row['models_json'] == [] and row['default_model'] == ''


def test_parse_request_uses_media_worker_pool():
    from app import main
    assert not main.needs_writer('POST', BASE + '/1/parse-link')
    assert main.PARSE_LINK.fullmatch(BASE + '/1/parse-link')


def test_provider_legacy_catalog_and_opt_in_asr(client, login):
    admin = login('admin')
    legacy = data(client.get('/api/v1/admin/ai-providers', headers=admin))
    assert [r['capability'] for r in legacy] == ['video_gen', 'image_gen', 'llm_tts']
    asr = data(client.get('/api/v1/admin/ai-providers?capability=asr', headers=admin))
    assert len(asr) == 1 and asr[0]['default_model'] == 'qwen3-asr-flash-filetrans'


def test_viral_migration_preserves_existing_rows(client):
    from app import core, viral_clone
    from sqlalchemy import text, inspect, select
    with core.transaction() as db:
        for field in ('source_platform', 'source_content_type', 'source_media_json', 'transcript_segments_json'):
            db.execute(text(f'ALTER TABLE viral_clone_studios DROP COLUMN {field}'))
        viral_clone.migrate(db)
        viral_clone.migrate(db)
        assert 'source_media_json' in {c['name'] for c in inspect(db.connection()).get_columns('viral_clone_studios')}
        row = db.scalar(select(viral_clone.ViralStudio))
        assert row.source_platform == '' and row.source_content_type == 'video'
        assert row.source_media_json == {} and row.transcript_segments_json == []


def test_asr_environment_key_keeps_oem_own_isolated(client, monkeypatch):
    from app import core, ai_providers
    from sqlalchemy import select
    monkeypatch.setenv('LAIKE_OFFLINE', '0')
    monkeypatch.setenv('DASHSCOPE_API_KEY', 'synthetic-platform-env')
    with core.transaction() as db:
        shop = db.scalar(select(core.Merchant).join(core.Merchant.user).where(core.User.username == 'coffee_direct'))
        config = ai_providers.runtime_config(db, shop, 'viral_clone', 'asr', demo=False)
        assert config['api_key'] == 'synthetic-platform-env'
        own = db.scalar(select(core.Merchant).join(core.Merchant.user).where(core.User.username == 'window_oem'))
        project = db.get(core.Project, (own.agent_id, 'viral_clone'))
        if project is None:
            project = core.Project(agent_id=own.agent_id, app_code='viral_clone', config={})
            db.add(project)
        project.config = {**project.config, 'service_source': 'oem_own', 'api_key': ''}
        db.flush()
        with pytest.raises(core.BusinessError):
            ai_providers.runtime_config(db, own, 'viral_clone', 'asr', demo=False)


def test_asr_stale_draft_refunds_without_overwriting(client, login, idem, monkeypatch):
    from app import asr_service, core, viral_clone
    shop = login('coffee_direct')
    row, own = studio(client, shop), upload(client, shop)
    def result(*_):
        with core.transaction() as db:
            saved = db.get(viral_clone.ViralStudio, row['id'])
            saved.original_text = '用户的新原稿'
        return {'original_text': '旧素材原稿', 'transcript_segments': [], 'provider': 'mock'}
    monkeypatch.setattr(asr_service, 'transcribe', result)
    failed = client.post(f'{BASE}/{row["id"]}/transcribe', headers=idem(shop), json={'asset_id': own['id']})
    assert failed.status_code == 409
    with core.transaction() as db:
        assert db.get(viral_clone.ViralStudio, row['id']).original_text == '用户的新原稿'
    task = data(client.get('/api/v1/merchant/tasks/' + failed.json()['data']['task_id'], headers=shop))
    assert task['refund_status'] == 'full'


def test_partial_download_failure_cleans_staged_files(client, login, monkeypatch):
    from app import assets, core
    from sqlalchemy import select, func
    shop = login('coffee_direct')
    row = studio(client, shop)
    with core.transaction() as db:
        before = db.scalar(select(func.count()).select_from(assets.Asset))
        used = db.get(core.Merchant, 1).used_bytes
    files_before = set(core.MEDIA.rglob('*'))
    def handler(request):
        if request.url.host == 'xhslink.com':
            return httpx.Response(200, text='<script>{"images":["https://cdn.example.test/a.jpg","https://cdn.example.test/b.jpg"]}</script>')
        return httpx.Response(200, content=b'image') if request.url.path == '/a.jpg' else httpx.Response(403)
    mock_http(monkeypatch, handler)
    result = data(client.post(f'{BASE}/{row["id"]}/parse-link', headers=shop, json={'source_url': 'https://xhslink.com/a'}))
    assert result['parse_result']['parser_tier'] == 3
    with core.transaction() as db:
        assert db.scalar(select(func.count()).select_from(assets.Asset)) == before
        assert db.get(core.Merchant, 1).used_bytes == used and db.get(core.Merchant, 1).reserved_bytes == 0
    assert not [p for p in set(core.MEDIA.rglob('*')) - files_before if p.is_file()]


@pytest.mark.parametrize('app,capability', [('video_gen', 'video_gen'), ('product_image', 'image_gen')])
def test_template_never_overrides_channel_model(client, login, monkeypatch, app, capability):
    from app import ai_inference
    from io import BytesIO
    from PIL import Image
    monkeypatch.setenv('LAIKE_OFFLINE', '0')
    admin, shop = login('admin'), login('coffee_direct')
    tpl = data(client.post('/api/v1/admin/templates', headers=admin, json={'app_code': app, 'title': '全模型模板', 'model_code': 'wan2.6-t2v', 'system_prompt': '展示门店', 'duration_sec': 5, 'aspect_ratio': '1:1'}))
    ch = data(client.post('/api/v1/admin/ai-channels', headers=admin, json={'capability': capability, 'name': '默认模型通道', 'provider_type': 'joojo', 'api_key': 'synthetic-model', 'is_default': True, 'default_model': 'current-model', 'models_json': [{'id': 'current-model'}, {'id': 'chosen-model'}]}))
    models = []
    def generate(config, _):
        models.append(config['default_model'])
        if capability == 'video_gen':
            return b'\x00\x00\x00\x18ftypmp42test'
        file = BytesIO()
        Image.new('RGB', (16, 16)).save(file, 'PNG')
        return file.getvalue()
    monkeypatch.setattr(ai_inference, 'generate_video' if capability == 'video_gen' else 'generate_image', generate)
    for extra in ({}, {'channel_id': ch['id'], 'model_code': 'chosen-model'}):
        data(client.post(f'/api/v1/merchant/creative/{app}/creations', headers=shop, json={'mode': 'template', 'template_id': tpl['id'], 'title': '通用模板生成', 'duration_sec': 5, 'aspect_ratio': '1:1', **extra}))
    assert models == ['current-model', 'chosen-model']

