"""Draft persistence uses private SQLite fixtures and never calls an upstream."""
from io import BytesIO
from PIL import Image

from sqlalchemy import func, select

from app import assets, core
from app.billing_models import MerchantLedger, Task

URL = '/api/v1/merchant/creative/drafts'


def data(response):
    assert response.status_code == 200, response.text
    assert response.json()['code'] == 0, response.text
    return response.json()['data']


def upload_image(client, headers):
    content = BytesIO()
    Image.new('RGB', (80, 80), 'white').save(content, format='PNG')
    return data(client.post('/api/v1/merchant/assets/upload', headers=headers, files={'file': ('draft.png', content.getvalue(), 'image/png')}))['id']

def save(client, headers, **values):
    return client.post(URL, headers=headers, json={
        'entry': 'video_drawer', 'app_code': 'video_gen', 'title': '未完成的创作',
        'version': 0, 'form_json': {'prompt': '保留原话', 'ref_asset_ids': []}, **values,
    })


def billing_state():
    with core.transaction() as db:
        return (list(db.execute(select(core.Merchant.id, core.Merchant.credit_balance))),
                db.scalar(select(func.count()).select_from(Task)),
                db.scalar(select(func.count()).select_from(MerchantLedger)))


def test_draft_roundtrip_conflict_and_delete_cost_nothing(client, login):
    headers = login('coffee_direct')
    before = billing_state()
    created = data(save(client, headers))
    assert created['version'] == 1
    assert created['form_json']['prompt'] == '保留原话'
    listing = data(client.get(URL, headers=headers, params={'entry': 'video_drawer', 'app_code': 'video_gen'}))
    assert [row['id'] for row in listing['items']] == [created['id']]
    updated = data(save(client, headers, id=created['id'], version=1, form_json={'prompt': '第二标签页更新'}))
    assert updated['version'] == 2
    stale = save(client, headers, id=created['id'], version=1, form_json={'prompt': '过期覆盖'})
    assert stale.status_code == 409 and stale.json()['code'] == 40009
    latest = data(client.get(URL, headers=headers))['items'][0]
    assert latest['form_json']['prompt'] == '第二标签页更新'
    data(client.delete(URL + '/' + str(created['id']), headers=headers))
    assert data(client.get(URL, headers=headers))['items'] == []
    assert billing_state() == before


def test_draft_asset_references_follow_save_and_delete(client, login):
    headers = login('coffee_direct')
    aid = upload_image(client, headers)
    created = data(save(client, headers, form_json={'ref_asset_ids': [aid], 'first_frame_asset_id': aid}))
    with core.transaction() as db:
        refs = list(db.scalars(select(assets.Reference).filter_by(kind='creative_draft', ref_id=str(created['id']))))
        assert [ref.asset_id for ref in refs] == [aid]
    data(save(client, headers, id=created['id'], version=1, form_json={'last_frame_asset_id': aid}))
    data(save(client, headers, id=created['id'], version=2, form_json={'prompt': '只留下文字'}))
    with core.transaction() as db:
        assert not list(db.scalars(select(assets.Reference).filter_by(kind='creative_draft', ref_id=str(created['id']))))


def test_draft_foreign_owner_and_asset_are_rejected(client, login):
    first, other = login('coffee_direct'), login('window_oem')
    created = data(save(client, first))
    assert data(client.get(URL, headers=other))['items'] == []
    assert save(client, other, id=created['id'], version=1).json()['code'] == 40004
    assert client.delete(URL + '/' + str(created['id']), headers=other).json()['code'] == 40004
    aid = upload_image(client, first)
    assert save(client, other, form_json={'first_frame_asset_id': aid}).json()['code'] == 40004
    assert data(client.get(URL, headers=other))['items'] == []


def test_draft_validates_entry_version_size_and_asset_types(client, login):
    headers = login('coffee_direct')
    for values in ({'version': 1}, {'entry': 'unknown'}, {'version': -1},
                   {'entry': 'matrix_studio', 'app_code': 'video_gen'},
                   {'form_json': {'prompt': 'x' * 70000}}, {'form_json': {'ref_asset_ids': ['1']}}):
        assert save(client, headers, **values).status_code == 400
    aid = data(client.get('/api/v1/merchant/assets?media_type=video', headers=headers))['items'][0]['id']
    assert save(client, headers, form_json={'ref_asset_ids': [aid]}).status_code == 400
    assert data(client.get(URL, headers=headers))['items'] == []


def test_matrix_draft_and_permission_recheck(client, login):
    headers = login('coffee_direct')
    created = data(save(client, headers, entry='matrix_studio', app_code='matrix', form_json={'mode': 'video', 'prompt': '新品'}))
    with core.transaction() as db:
        merchant = db.get(core.Merchant, created['merchant_id'])
        merchant.grant([code for code in merchant.authorized_app_codes if code != 'matrix'])
    assert save(client, headers, id=created['id'], version=1, entry='matrix_studio', app_code='matrix').json()['code'] == 20001
    assert data(client.get(URL, headers=headers))['items'] == []
