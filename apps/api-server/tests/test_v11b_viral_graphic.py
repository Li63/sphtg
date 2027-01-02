"""v11-B contracts: isolated databases and offline / mocked inference only."""
import base64
from io import BytesIO

import pytest
from PIL import Image
from sqlalchemy import select

from app import assets, billing, core

BASE = '/api/v1/merchant/viral-clone/studios'


def data(response):
    assert response.status_code == 200, response.text
    assert response.json()['code'] == 0, response.text
    return response.json()['data']


def studio(client, headers):
    row = data(client.post(BASE, headers=headers, json={
        'name': '咖啡笔记', 'original_text': '选咖啡先看风味，再比较价格。',
        'merchant_store_name': '南街咖啡', 'merchant_product': '手冲双人套餐',
        'merchant_selling_points': '现磨咖啡豆，咨询 13812345678，不承诺最好。',
    }))
    from app.viral_clone import ViralStudio
    with core.transaction() as db:
        row['merchant_id'] = db.get(ViralStudio, row['id']).merchant_id
    return row


def png():
    stream = BytesIO()
    Image.new('RGB', (32, 32), '#caa47a').save(stream, format='PNG')
    return stream.getvalue()


def images(count=3):
    return {'images': ['data:image/png;base64,' + base64.b64encode(png()).decode()] * count}


def balance(mid):
    with core.transaction() as db:
        merchant = db.get(core.Merchant, mid)
        return merchant.credit_balance, merchant.used_bytes


@pytest.mark.parametrize('mode,count', [('from_image_note', 3), ('from_video_analysis', 6)])
def test_generate_modes_idempotent_charge_and_video_unchanged(client, login, idem, mode, count):
    from app.viral_clone import ViralStudio
    headers = login('coffee_direct')
    row = studio(client, headers)
    with core.transaction() as db:
        saved = db.get(ViralStudio, row['id'])
        saved.analysis_json = {'hook_3s': '比较风味', 'structure_steps': ['看研磨', '看水温']}
        saved.source_media_json = {'title': '选咖啡避坑', 'copy_text': '先看风味，再看萃取方式。'}
        saved.enhanced_text, saved.status = '现磨咖啡介绍', 'enhanced'
    path = f'{BASE}/{row["id"]}/graphic-draft'
    body = {'mode': mode, 'page_count': count, 'aspect_ratio': '1:1', 'theme': 'dark_luxury'}
    assert client.post(path, headers=headers, json=body).status_code == 400
    before = balance(row['merchant_id'])[0]
    key = idem(headers)
    result = data(client.post(path, headers=key, json=body))
    draft = result['graphic_draft_json']
    assert len(draft['pages']) == count and draft['aspect_ratio'] == '1:1'
    assert draft['pages'][0]['layout'] == 'cover' and draft['pages'][-1]['layout'] == 'cta'
    assert '南街咖啡' in str(draft) and '13812345678' not in str(draft) and '最好' not in str(draft)
    assert result['status'] == 'enhanced' and result['enhanced_text'] == '现磨咖啡介绍'
    assert balance(row['merchant_id'])[0] == before - 2
    replay = data(client.post(path, headers=key, json=body))
    assert replay['graphic_draft_json'] == draft
    assert balance(row['merchant_id'])[0] == before - 2
    assert client.post(path, headers=key, json={**body, 'page_count': 4}).status_code == 409


def test_generate_failure_refunds_and_replays(client, login, idem, monkeypatch):
    from app import viral_graphic
    headers = login('coffee_direct')
    row = studio(client, headers)
    before = balance(row['merchant_id'])[0]
    def broken(*args):
        raise ValueError('synthetic provider failure')
    monkeypatch.setattr(viral_graphic, 'generate', broken)
    key = idem(headers)
    path = f'{BASE}/{row["id"]}/graphic-draft'
    response = client.post(path, headers=key, json={'mode': 'from_video_analysis'})
    assert response.status_code == 400
    assert balance(row['merchant_id'])[0] == before
    assert client.post(path, headers=key, json={'mode': 'from_video_analysis'}).status_code == 400
    with core.transaction() as db:
        task = db.get(billing.Task, response.json()['data']['task_id'])
        assert task.status == 'failed'


def test_save_validation_and_all_endpoints_tenant_isolation(client, login, idem):
    shop, other = login('coffee_direct'), login('window_oem')
    row = studio(client, shop)
    path = f'{BASE}/{row["id"]}'
    draft = data(client.post(path + '/graphic-draft', headers=idem(shop), json={'mode': 'from_image_note'}))['graphic_draft_json']
    before = balance(row['merchant_id'])[0]
    draft['pages'][0].update(title='新的标题', title_size=86, text_align='center', title_pos={'x': 100, 'y': 90})
    result = data(client.put(path + '/graphic-draft', headers=shop, json=draft))
    assert result['graphic_draft_json']['pages'][0]['title'] == '新的标题'
    assert balance(row['merchant_id'])[0] == before
    assert client.put(path + '/graphic-draft', headers=shop, json={**draft, 'pages': []}).status_code == 400
    bad = {**draft, 'pages': [{**draft['pages'][0], 'bg_color': 'url(javascript:x)'}]}
    assert client.put(path + '/graphic-draft', headers=shop, json=bad).status_code == 400
    for method, suffix, payload in [('post', 'graphic-draft', {'mode': 'from_video_analysis'}),
                                    ('put', 'graphic-draft', draft), ('post', 'graphic-export', images())]:
        assert getattr(client, method)(path + '/' + suffix, headers=idem(other), json=payload).status_code != 200


@pytest.mark.parametrize('multipart', [False, True])
def test_export_png_library_quota_and_no_charge(client, login, idem, multipart):
    from app.viral_clone import ViralStudio
    shop = login('coffee_direct')
    row = studio(client, shop)
    path = f'{BASE}/{row["id"]}'
    data(client.post(path + '/graphic-draft', headers=idem(shop), json={'mode': 'from_video_analysis'}))
    before, used = balance(row['merchant_id'])
    kwargs = {'files': [('files', (f'{i}.png', png(), 'image/png')) for i in range(3)]} if multipart else {'json': images()}
    result = data(client.post(path + '/graphic-export', headers=shop, **kwargs))
    assert len(result['asset_ids']) == len(result['items']) == 3
    assert balance(row['merchant_id']) == (before, used + len(png()) * 3)
    with core.transaction() as db:
        assert db.get(ViralStudio, row['id']).graphic_draft_json['exported_asset_ids'] == result['asset_ids']
        for aid in result['asset_ids']:
            asset = db.get(assets.Asset, aid)
            assert asset.in_library and asset.merchant_id == row['merchant_id']
            assert assets.asset_path(asset).read_bytes() == png()
        db.get(core.Merchant, row['merchant_id']).storage_limit_mb = 0
    assert client.post(path + '/graphic-export', headers=shop, json=images()).status_code != 200
    assert balance(row['merchant_id']) == (before, used + len(png()) * 3)


@pytest.mark.parametrize('payload', [[], ['data:image/png;base64,aGVsbG8='], ['data:image/png;base64,!!!'],
                                  ['data:image/jpeg;base64,aGVsbG8='], ['data:image/png;base64,aGVsbG8='] * 13,
                                  ['data:image/png;base64,iVBORw0KGgo=']])
def test_export_rejects_invalid_files_without_partial_storage(client, login, idem, payload):
    shop = login('coffee_direct')
    row = studio(client, shop)
    data(client.post(f'{BASE}/{row["id"]}/graphic-draft', headers=idem(shop), json={'mode': 'from_image_note'}))
    before = balance(row['merchant_id'])
    response = client.post(f'{BASE}/{row["id"]}/graphic-export', headers=shop, json={'images': payload})
    assert response.status_code == 400
    assert balance(row['merchant_id']) == before


def test_foreign_image_and_forged_export_ids_rejected(client, login, idem):
    shop, other = login('coffee_direct'), login('window_oem')
    row = studio(client, shop)
    foreign = data(client.post('/api/v1/merchant/assets/upload', headers=other, files={'file': ('photo.png', png(), 'image/png')}))
    path = f'{BASE}/{row["id"]}/graphic-draft'
    draft = data(client.post(path, headers=idem(shop), json={'mode': 'from_image_note'}))['graphic_draft_json']
    draft['pages'][0].update(image_asset_id=foreign['id'], image_url=foreign['url'])
    assert client.put(path, headers=shop, json=draft).status_code != 200
    draft['pages'][0].update(image_asset_id=None, image_url='https://external.test/image.png')
    assert client.put(path, headers=shop, json=draft).status_code == 400


def test_quick_publish_ordered_image_note_and_legacy_validation(client, login, idem):
    shop = login('coffee_direct')
    ids = [data(client.post('/api/v1/merchant/assets/upload', headers=shop,
        files={'file': (f'{i}.png', png(), 'image/png')}))['id'] for i in range(3)]
    ticket = data(client.post('/api/v1/merchant/matrix/accounts/qr', headers=shop, json={'platform': 'xiaohongshu'}))
    account = data(client.post('/api/v1/merchant/matrix/accounts/bind-confirm', headers=shop,
        json={'qr_id': ticket['qr_id'], 'nickname': '测试图文账号'}))['id']
    body = {'asset_ids': ids[::-1], 'title': '手冲笔记', 'account_ids': [account]}
    result = data(client.post('/api/v1/merchant/matrix/publish/quick', headers=idem(shop), json=body))
    assert result['total_accounts'] == 1
    items = data(client.get('/api/v1/merchant/matrix/publish-items', headers=shop))['items']
    assert items[0]['media_type'] == 'image_set' and items[0]['asset_ids'] == ids[::-1]
    for invalid in ({'asset_ids': []}, {'asset_ids': [ids[0]] * 2}, {'asset_ids': ids * 5}, {'asset_id': ids[0]}):
        response = client.post('/api/v1/merchant/matrix/publish/quick', headers=idem(shop), json={**body, **invalid})
        assert response.status_code in (400, 422)


def test_unchanged_save_preserves_export_and_edit_invalidates_it(client, login, idem):
    shop = login('coffee_direct')
    row = studio(client, shop)
    path = f'{BASE}/{row["id"]}'
    draft = data(client.post(path + '/graphic-draft', headers=idem(shop), json={'mode': 'from_image_note'}))['graphic_draft_json']
    ids = data(client.post(path + '/graphic-export', headers=shop, json=images()))['asset_ids']
    draft['exported_asset_ids'] = ids
    saved = data(client.put(path + '/graphic-draft', headers=shop, json=draft))['graphic_draft_json']
    assert saved['exported_asset_ids'] == ids
    draft['pages'][0]['title'] = '已修改'
    saved = data(client.put(path + '/graphic-draft', headers=shop, json=draft))['graphic_draft_json']
    assert saved['exported_asset_ids'] == []


def test_migration_old_table_is_repeatable_and_preserves_rows():
    from sqlalchemy import create_engine, text
    from sqlalchemy.orm import Session
    from app.viral_clone import migrate
    engine = create_engine('sqlite://')
    with Session(engine) as db:
        db.execute(text('CREATE TABLE viral_clone_studios (id INTEGER PRIMARY KEY, original_text TEXT)'))
        db.execute(text("INSERT INTO viral_clone_studios VALUES (1, 'existing')"))
        migrate(db); migrate(db)
        assert db.execute(text('SELECT original_text, graphic_draft_json FROM viral_clone_studios')).one() == ('existing', '{}')
    engine.dispose()


@pytest.mark.parametrize('provider', ['openai_compat', 'bailian'])
def test_online_structured_copy_uses_mock_http_and_redacts(provider, monkeypatch):
    import httpx
    import json
    from app import ai_http, viral_graphic
    config = {'provider_type': provider, 'api_key': 'synthetic-v11b', 'default_model': 'qwen-plus', 'extra_headers': {},
              'base_url': 'https://model.example.test/api/v1' if provider == 'bailian' else 'https://model.example.test/v1'}
    calls = []
    def handler(request):
        calls.append(json.loads(request.content))
        pages = [{'layout': 'cards', 'title': f'模型文案{i}', 'subtitle': '电话 13812345678 最好',
                  'bullets': ['本店真实卖点'], 'footer': '欢迎咨询'} for i in range(4)]
        return httpx.Response(200, json={'choices': [{'message': {'content': json.dumps({'pages': pages})}}]})
    monkeypatch.setattr(ai_http, 'client', lambda _: httpx.Client(transport=httpx.MockTransport(handler)))
    draft, actual_provider = viral_graphic.generate(config, {'analysis_json': {'hook_3s': '先看风味'}, 'merchant_store_name': '南街咖啡'}, viral_graphic.GenerateIn(mode='from_video_analysis'))
    assert actual_provider == provider and len(calls) == 1
    assert draft.pages[0].title == '模型文案0' and draft.pages[-1].layout == 'cta'
    assert '13812345678' not in draft.model_dump_json() and '最好' not in draft.model_dump_json()
    assert '先看风味' in json.dumps(calls, ensure_ascii=False)


def test_export_stage_failure_rolls_back_batch(client, login, idem, monkeypatch):
    shop = login('coffee_direct')
    row = studio(client, shop)
    path = f'{BASE}/{row["id"]}'
    data(client.post(path + '/graphic-draft', headers=idem(shop), json={'mode': 'from_video_analysis'}))
    before = balance(row['merchant_id'])
    original = assets.stage_asset
    paths = []
    def stage(*args):
        if paths:
            raise OSError('synthetic disk failure')
        asset = original(*args); paths.append(assets.asset_path(asset)); return asset
    monkeypatch.setattr(assets, 'stage_asset', stage)
    assert client.post(path + '/graphic-export', headers=shop, json=images()).status_code == 500
    assert balance(row['merchant_id']) == before
    assert paths and not paths[0].exists()


def test_oversized_png_rejected_before_storage(client, login, idem):
    shop = login('coffee_direct'); row = studio(client, shop)
    before = balance(row['merchant_id'])
    response = client.post(f'{BASE}/{row["id"]}/graphic-export', headers=shop,
        files={'files': ('large.png', png() + b'0' * (15 * core.MB), 'image/png')})
    assert response.status_code == 400 and balance(row['merchant_id']) == before


def test_generation_conflict_refunds_and_keeps_newer_draft(client, login, idem, monkeypatch):
    from app import viral_graphic
    from app.viral_clone import ViralStudio
    shop = login('coffee_direct'); row = studio(client, shop)
    original = viral_graphic.generate
    def concurrent(*args):
        with core.transaction() as db:
            db.get(ViralStudio, row['id']).enhanced_text = '另一标签页的新口播'
        return original(*args)
    monkeypatch.setattr(viral_graphic, 'generate', concurrent)
    before = balance(row['merchant_id'])[0]
    response = client.post(f'{BASE}/{row["id"]}/graphic-draft', headers=idem(shop), json={'mode': 'from_video_analysis'})
    assert response.status_code == 409 and balance(row['merchant_id'])[0] == before
    with core.transaction() as db:
        saved = db.get(ViralStudio, row['id'])
        assert saved.enhanced_text == '另一标签页的新口播' and not saved.graphic_draft_json


def test_export_old_revision_is_rejected_without_storage(client, login, idem):
    shop = login('coffee_direct'); row = studio(client, shop)
    path = f'{BASE}/{row["id"]}'
    generated = data(client.post(path + '/graphic-draft', headers=idem(shop), json={'mode': 'from_image_note'}))
    draft = generated['graphic_draft_json']
    saved = data(client.put(path + '/graphic-draft', headers=shop, json=draft))
    revision = saved['graphic_revision']
    draft['pages'][0]['title'] = '另一标签页的新标题'
    data(client.put(path + '/graphic-draft', headers=shop, json=draft))
    before = balance(row['merchant_id'])
    response = client.post(path + '/graphic-export', headers=shop, json={**images(), 'draft_revision': revision})
    assert response.status_code == 409 and balance(row['merchant_id']) == before


def test_pending_graphic_receipt_is_compatible_with_timeout_recovery(client, login, idem, monkeypatch):
    from app import viral_graphic, matrix
    shop = login('coffee_direct'); row = studio(client, shop)
    original = viral_graphic.generate
    def recover(*args):
        with core.transaction() as db:
            task = db.scalar(select(billing.Task).filter_by(merchant_id=row['merchant_id'], status='pending'))
            task.created_at = '2000-01-01T00:00:00+08:00'
            merchant = db.get(core.Merchant, row['merchant_id'])
            receipt = db.get(core.Receipt, (str(merchant.user_id), task.idempotency_key))
            assert receipt.payload['data']['task_id'] == task.task_id
            db.flush()
            assert matrix.recover_pending_tasks(db) == 1
            assert receipt.status == 400
        return original(*args)
    monkeypatch.setattr(viral_graphic, 'generate', recover)
    key = idem(shop); before = balance(row['merchant_id'])[0]
    response = client.post(f'{BASE}/{row["id"]}/graphic-draft', headers=key, json={'mode': 'from_video_analysis'})
    assert response.status_code == 409
    assert balance(row['merchant_id'])[0] == before
    assert client.post(f'{BASE}/{row["id"]}/graphic-draft', headers=key, json={'mode': 'from_video_analysis'}).status_code != 200


def test_graphic_endpoints_require_grant(client, login, idem):
    shop = login('coffee_direct'); row = studio(client, shop)
    path = f'{BASE}/{row["id"]}'
    draft = data(client.post(path + '/graphic-draft', headers=idem(shop), json={'mode': 'from_image_note'}))['graphic_draft_json']
    with core.transaction() as db:
        db.delete(db.get(core.Grant, (row['merchant_id'], 'viral_clone')))
    for method, suffix, body in [('post', 'graphic-draft', {'mode': 'from_image_note'}), ('put', 'graphic-draft', draft), ('post', 'graphic-export', images())]:
        assert getattr(client, method)(path + '/' + suffix, headers=idem(shop), json=body).status_code != 200


def test_stale_save_cannot_overwrite_newer_graphic(client, login, idem):
    shop = login('coffee_direct'); row = studio(client, shop)
    path = f'{BASE}/{row["id"]}/graphic-draft'
    generated = data(client.post(path, headers=idem(shop), json={'mode': 'from_image_note'}))
    revision = generated['graphic_revision']
    draft = generated['graphic_draft_json']
    draft['pages'][0]['title'] = '新稿'
    data(client.put(path, headers=shop, json={**draft, 'expected_revision': revision}))
    draft['pages'][0]['title'] = '旧窗口稿'
    assert client.put(path, headers=shop, json={**draft, 'expected_revision': revision}).status_code == 409
    rows = data(client.get(BASE, headers=shop))
    assert next(r for r in rows if r['id'] == row['id'])['graphic_draft_json']['pages'][0]['title'] == '新稿'
