"""v12 contracts: all upstream requests are synthetic and intercepted."""
import json
from urllib.parse import quote

import httpx
import pytest
from sqlalchemy import select

from app import ai_http, core, media_parser


def data(response):
    assert response.status_code == 200, response.text
    assert response.json()['code'] == 0, response.text
    return response.json()['data']


def mock_http(monkeypatch, handler):
    monkeypatch.setattr(ai_http, 'client', lambda timeout: httpx.Client(transport=httpx.MockTransport(handler)))


@pytest.mark.parametrize('encoded', [False, True])
def test_mobile_headers_and_douyin_public_structures(monkeypatch, encoded):
    payload = {'loaderData': {'videoInfoRes': {'item_list': [{'desc': '咖啡制作技巧', 'video': {
        'play_addr': {'url_list': ['https://www.iesdouyin.com/aweme/v1/playwm/?video_id=fixture']}}}]}}}
    raw = json.dumps(payload)
    html = ('<script id="RENDER_DATA" type="application/json">' + quote(raw) + '</script>') if encoded else '<script>window._ROUTER_DATA = ' + raw + ';</script>'
    def handler(request):
        assert 'iPhone' in request.headers['user-agent'] and 'Safari' in request.headers['user-agent']
        assert 'text/html' in request.headers['accept']
        assert request.headers['accept-language'].startswith('zh-CN')
        return httpx.Response(200, text=html)
    mock_http(monkeypatch, handler)
    result = media_parser.parse_link('咖啡制作技巧 https://v.douyin.com/fixture/', {})
    assert result['parser_tier'] == 1
    assert result['copy_text'] == '咖啡制作技巧'
    assert '/play/' in result['video_url']


def test_bilibili_public_view_metadata(monkeypatch):
    calls = []
    def handler(request):
        calls.append(str(request.url))
        if request.url.host == 'b23.tv':
            return httpx.Response(302, headers={'location': 'https://www.bilibili.com/video/BV1xx411c7mD'})
        if request.url.host == 'api.bilibili.com':
            assert request.url.path == '/x/web-interface/view'
            assert request.url.params['bvid'] == 'BV1xx411c7mD'
            return httpx.Response(200, json={'code': 0, 'data': {'title': '门店咖啡科普', 'desc': '三种冲泡技巧', 'pic': 'https://cdn.example.test/cover.jpg'}})
        return httpx.Response(200, text='<html></html>')
    mock_http(monkeypatch, handler)
    result = media_parser.parse_link('https://b23.tv/fixture', {})
    assert result['title'] == '门店咖啡科普' and result['copy_text'] == '三种冲泡技巧'
    assert result['cover_url'].endswith('cover.jpg')
    assert any('x/web-interface/view' in url for url in calls)
    assert not result['video_url']  # metadata is not a playable video


@pytest.mark.parametrize('status,html', [(403, ''), (429, ''), (200, '请登录后查看 安全验证')])
def test_public_restriction_returns_200_and_topic(client, login, monkeypatch, status, html):
    mock_http(monkeypatch, lambda request: httpx.Response(status, text=html))
    headers = login('coffee_direct')
    row = data(client.post('/api/v1/merchant/viral-clone/studios', headers=headers, json={'name': 'v12'}))
    result = data(client.post(f'/api/v1/merchant/viral-clone/studios/{row["id"]}/parse-link', headers=headers,
        json={'source_url': '夏日咖啡怎么做才好喝 https://v.douyin.com/fixture/ 复制此链接打开抖音'}))
    assert '夏日咖啡怎么做才好喝' in result['original_text']
    assert 'https://' not in result['original_text']
    assert result['parse_result']['parser_tier'] == 3
    assert '二级付费解析' in result['parse_result']['fallback_tip']
    assert '上传' in result['parse_result']['fallback_tip']


def test_xhs_and_kuaishou_public_data(monkeypatch):
    for payload, url, title in [
        ({'note': {'noteDetailMap': {'id': {'note': {'title': '探店图文', 'desc': '咖啡很好喝', 'imageList': [
            {'urlDefault': 'https://cdn.example.test/a.jpg'}, {'urlDefault': 'https://cdn.example.test/b.jpg'}]}}}}}, 'https://xhslink.com/a', '探店图文'),
        ({'photo': {'caption': '咖啡很好喝', 'mainMvUrls': [{'url': 'https://cdn.example.test/a.mp4'}]}}, 'https://v.kuaishou.com/a', ''),
    ]:
        mock_http(monkeypatch, lambda request: httpx.Response(200, text='<script>window.__INITIAL_STATE__=' + json.dumps(payload) + '</script>'))
        result = media_parser.parse_link(url, {})
        assert result['parser_tier'] == 1 and result['copy_text'] == '咖啡很好喝'
        if title:
            assert result['title'] == title and len(result['image_urls']) == 2
        else:
            assert result['video_url'].endswith('.mp4')


def test_video_catalog_filters_deduplicates_and_labels(client, login, monkeypatch):
    from app import ai_providers
    admin, shop = login('admin'), login('coffee_direct')
    monkeypatch.setattr(ai_providers, 'runtime_config', lambda *a, **kw: {'provider_type': 'qlmai', 'enabled': True, 'default_model': 'h3'})
    row = data(client.post('/api/v1/admin/ai-channels', headers=admin, json={
        'capability': 'video_gen', 'provider_type': 'qlmai', 'name': '千里马 AI 视频', 'default_model': 'h3', 'is_default': True,
        'models_json': [{'id': 'h3', 'label': '千里马 H3 高清专业视频生成模型', 'durations': list(range(2, 46))},
                        {'id': 'video-cleanup'}, {'id': 'video-upscale'}]}))
    result = data(client.get('/api/v1/merchant/creative/video-models', headers=shop))
    assert [m['model_code'] for m in result['models']] == ['h3']
    model = result['models'][0]
    assert model['channel_id'] == row['id'] and model['is_default']
    assert model['family'] == '千里马 H3'
    assert model['duration_range'] == '2–45 秒'
    assert len(model['short_label']) <= 24


def test_remote_model_sync_excludes_tools(monkeypatch):
    from app.ai_channels import remote_models
    mock_http(monkeypatch, lambda request: httpx.Response(200, json={'data': [
        {'id': code, 'capabilities': {'durations': [5, 10]}} for code in ['seedance-2.0', 'video-cleanup', 'video-upscale']]}))
    result = remote_models({'provider_type': 'joojo', 'capability': 'video_gen', 'base_url': 'https://models.example.test/v1', 'api_key': 'synthetic', 'extra_headers': {}})
    assert [m['id'] for m in result] == ['seedance-2.0']


@pytest.mark.parametrize('username', ['coffee_direct', 'window_oem'])
def test_demo_coordinates_idempotent_preserve_custom(client, login, username):
    from app import group_buy
    headers = login(username)
    stores = data(client.get('/api/v1/merchant/group-buy/stores', headers=headers))['items']
    assert all(-180 <= s['lng'] <= 180 and -90 <= s['lat'] <= 90 for s in stores)
    with core.transaction() as db:
        merchant = db.scalar(select(core.Merchant).join(core.Merchant.user).where(core.User.username == username))
        store = db.get(group_buy.Store, stores[0]['id'])
        store.lng, store.lat = 121.5, 31.2
        group_buy.seed(db, merchant)
        group_buy.seed(db, merchant)
        assert (store.lng, store.lat) == (121.5, 31.2)
