"""New studio contracts use an isolated SQLite fixture and local rendering."""
from sqlalchemy import select, func
import pytest
from app import core
from app.billing_models import Task
from app.matrix_models import Generation

ROOT = '/api/v1/merchant/matrix/studio'


@pytest.mark.parametrize('capability', ['video_gen', 'image_gen'])
@pytest.mark.parametrize('reason', ['unconfigured', 'disabled', 'unauthorized', 'empty'])
def test_studio_catalog_keeps_other_capability(client, login, monkeypatch, capability, reason):
    from app import ai_providers
    headers = login('coffee_direct')
    original = ai_providers.model_catalog
    if reason in ('unconfigured', 'disabled'):
        with core.transaction() as db:
            config = db.get(ai_providers.AIProviderConfig, capability)
            config.api_key = ''
            config.enabled = reason != 'disabled'
            config.fallback_to_local_demo = False
    else:
        def catalog(db, merchant, code, kind, **kwargs):
            if kind == capability:
                if reason == 'unauthorized':
                    core.fail(10003, '该能力未授权')
                return {'models': []}
            return original(db, merchant, code, kind, **kwargs)
        monkeypatch.setattr(ai_providers, 'model_catalog', catalog)
    result = data(client.get(ROOT + '/models', headers=headers))
    other = 'image_gen' if capability == 'video_gen' else 'video_gen'
    assert result['models'] and all(m['service_type'] == other for m in result['models'])
    unavailable = result['capabilities'][capability]
    assert unavailable['models'] == [] and unavailable['status'] == 'unavailable'
    assert unavailable['message']
    assert result['capabilities'][other]['status'] == 'available'
    assert result['capabilities'][other]['models'] == result['models']

def data(response):
    assert response.status_code == 200, response.text
    return response.json()['data']

def params(client, headers, mode='image'):
    catalog = data(client.get(ROOT + '/models', headers=headers))
    model = next(m for m in catalog['models'] if m['service_type'] == ('image_gen' if mode == 'image' else 'video_gen'))
    return {'mode': mode, 'prompt': '本店新品', 'model_code': model['model_code'], 'channel_id': model.get('channel_id'),
            'aspect_ratio': '1:1', 'resolution': '1K' if mode == 'image' else '720p', 'duration_sec': 5, 'generation_mode': 'text'}

def test_studio_catalog_quote_generation_and_replay(client, login, idem):
    headers = login('coffee_direct')
    body = params(client, headers)
    quoted = data(client.post(ROOT + '/quote', headers=headers, json=body))
    keyed = idem(headers)
    body['quote_id'] = quoted['quote_id']
    result = data(client.post(ROOT + '/generations', headers=keyed, json=body))
    repeated = data(client.post(ROOT + '/generations', headers=keyed, json=body))
    assert result['task_id'] == repeated['task_id'] and result['asset_id']
    with core.transaction() as db:
        task = db.get(Task, result['task_id'])
        assert task.app_code == 'matrix'
        assert db.scalar(select(func.count()).select_from(Generation).where(Generation.task_id == task.task_id)) == 1
    history = data(client.get('/api/v1/merchant/matrix/conversations/' + str(result['conversation_id']), headers=headers))
    assert history['generations'][0]['asset_id'] == result['asset_id']
    legacy = data(client.get('/api/v1/merchant/matrix/models', headers=headers))
    assert 'items' in legacy and 'models' not in legacy

def test_studio_rejects_stale_quote_and_revoked_matrix_permission(client, login, idem):
    headers = login('coffee_direct')
    body = params(client, headers, 'video')
    q = data(client.post(ROOT + '/quote', headers=headers, json=body))
    result = client.post(ROOT + '/generations', headers=idem(headers), json={**body, 'quote_id': q['quote_id'], 'extra_notes':'changed'})
    assert result.status_code == 409
    with core.transaction() as db:
        merchant = db.scalar(select(core.Merchant).join(core.User, core.User.id == core.Merchant.user_id).where(core.User.username == 'coffee_direct'))
        merchant.grant([code for code in merchant.authorized_app_codes if code != 'matrix'])
    for method, endpoint in [('get','/models'),('post','/quote'),('post','/generations')]:
        response = getattr(client, method)(ROOT + endpoint, headers=idem(headers), **({'json':body} if method=='post' else {}))
        assert response.json()['code'] == 20001
