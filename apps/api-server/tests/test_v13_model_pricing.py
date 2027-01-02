"""Model tariffs and authoritative quotes; all upstream media is synthetic."""
from decimal import Decimal

import pytest
from sqlalchemy import select

from app import ai_inference, core
from app.billing_models import MerchantLedger, PriceOverride, Spec, Task
from test_v10_multichannel_joojo import ADMIN, CREATIVE, channel, data


def priced_channel(client, admin, *, unit='second', price='1.23', capability='video_gen'):
    body = channel(capability)
    body['models_json'][0].update(base_price_points=price, billing_unit=unit, durations=[])
    return data(client.post(ADMIN, headers=admin, json=body))


def merchant_billing_state():
    from sqlalchemy import func
    with core.transaction() as db:
        balance = db.scalar(select(core.Merchant.credit_balance).join(
            core.User, core.User.id == core.Merchant.user_id).where(core.User.username == 'coffee_direct'))
        return (balance, db.scalar(select(func.count()).select_from(Task)),
                db.scalar(select(func.count()).select_from(MerchantLedger)))


@pytest.mark.parametrize('unit,price', [('second', '1.23'), ('call', '7.00'), ('call', None)])
@pytest.mark.parametrize('implicit_model', [False, True])
def test_independent_tariff_requires_quote_before_charging(client, login, monkeypatch, unit, price, implicit_model):
    monkeypatch.setenv('LAIKE_OFFLINE', '0')
    row = priced_channel(client, login('admin'), unit=unit, price=price)
    shop = login('coffee_direct')
    received = []
    monkeypatch.setattr(ai_inference, 'generate_video', lambda options, video:
                        received.append(video['duration_sec']) or b'\x00\x00\x00\x18ftypmp42test')
    params = {'channel_id': row['id'], 'model_code': 'test-model', 'duration_sec': 15}
    body = {**params, 'mode': 'free', 'prompt': '杯子', 'title': '独立定价测试'}
    if implicit_model:
        data(client.put(f"{ADMIN}/{row['id']}", headers=login('admin'), json={'is_default': True}))
        body.pop('channel_id')
        body.pop('model_code')
    before = merchant_billing_state()
    response = client.post(CREATIVE + '/video_gen/creations', headers=shop, json=body)
    assert response.json()['code'] == 40009, response.text
    assert response.json()['message'] == '该模型采用独立定价，请先获取并确认最新报价后再提交'
    assert merchant_billing_state() == before and received == []
    quote = data(client.post(CREATIVE + '/video_gen/quote', headers=shop, json=params))
    with core.transaction() as db:
        base = Decimal(price) if price is not None else db.scalar(
            select(Spec.base_price_points).filter_by(app_code='video_gen', spec_key='video_second'))
    quantity = 15 if unit == 'second' else 1
    expected = base * quantity
    assert Decimal(quote['estimated_total']) == expected
    result = data(client.post(CREATIVE + '/video_gen/creations', headers=shop,
                             json={**body, **params, 'quote_id': quote['quote_id']}))
    assert Decimal(result['charged_points']) == expected and received == [15]
    assert merchant_billing_state() == (before[0] - expected, before[1] + 1, before[2] + 1)
    with core.transaction() as db:
        task = db.get(Task, result['task_id'])
        assert task.billing_unit == unit and task.quantity == quantity


@pytest.mark.parametrize('tariff_exists', [False, True])
def test_inherited_tariff_allows_legacy_submission(client, login, monkeypatch, tariff_exists):
    from app.creative_pricing import AIModelPrice
    monkeypatch.setenv('LAIKE_OFFLINE', '0')
    row = priced_channel(client, login('admin'), price=None)
    with core.transaction() as db:
        spec = db.scalar(select(Spec).filter_by(app_code='video_gen', spec_key='video_second'))
        expected = spec.base_price_points * 15
        tariff = db.get(AIModelPrice, (row['id'], 'test-model'))
        if tariff_exists:
            tariff.billing_unit = spec.billing_unit
        else:
            db.delete(tariff)
    monkeypatch.setattr(ai_inference, 'generate_video', lambda *args: b'\x00\x00\x00\x18ftypmp42test')
    result = data(client.post(CREATIVE + '/video_gen/creations', headers=login('coffee_direct'), json={
        'channel_id': row['id'], 'model_code': 'test-model', 'duration_sec': 15,
        'mode': 'free', 'prompt': '杯子', 'title': '兼容旧客户端'}))
    assert Decimal(result['charged_points']) == expected


def test_model_catalog_pricing_rounded_before_quantity(client, login):
    admin, shop = login('admin'), login('window_oem')
    row = priced_channel(client, admin)
    with core.transaction() as db:
        merchant = db.scalar(select(core.Merchant).join(core.User, core.User.id == core.Merchant.user_id).where(core.User.username == 'window_oem'))
        spec = db.scalar(select(Spec).filter_by(app_code='video_gen', spec_key='video_second'))
        rule = db.get(PriceOverride, (merchant.agent_id, spec.id))
        if rule is None:
            db.add(PriceOverride(agent_id=merchant.agent_id, spec_id=spec.id, pricing_mode='markup_pct', markup_pct=Decimal('10')))
        else:
            rule.pricing_mode, rule.markup_pct = 'markup_pct', Decimal('10')
    response = client.get(CREATIVE + '/video-models', headers=shop, params={'duration_sec': 15})
    model = next(m for m in data(response)['models'] if m['channel_id'] == row['id'])
    assert model['sale_unit_price'] == '1.35'
    assert model['estimated_total'] == '20.25'
    assert model['billing_unit'] == 'second'
    assert 'base_price' not in response.text and 'markup' not in response.text


def test_remote_sync_does_not_overwrite_price(client, login, monkeypatch):
    from app import ai_channels
    admin = login('admin')
    row = priced_channel(client, admin, unit='call', price='7.00')
    monkeypatch.setattr(ai_channels, 'remote_models', lambda config: [{'id': 'test-model', 'label': '更新', 'enabled': True}])
    updated = data(client.post(f"{ADMIN}/{row['id']}/sync-models", headers=admin))
    assert updated['models_json'][0]['base_price_points'] == '7.00'
    assert updated['models_json'][0]['billing_unit'] == 'call'


def test_quote_snapshot_call_model_preserves_generation_duration_and_replay(client, login, idem, monkeypatch):
    monkeypatch.setenv('LAIKE_OFFLINE', '0')
    admin, shop = login('admin'), login('coffee_direct')
    row = priced_channel(client, admin, unit='call', price='7.00')
    received = []
    monkeypatch.setattr(ai_inference, 'generate_video', lambda options, video: received.append(video['duration_sec']) or b'\x00\x00\x00\x18ftypmp42test')
    params = {'channel_id': row['id'], 'model_code': 'test-model', 'duration_sec': 15, 'aspect_ratio': '9:16', 'resolution': '720p'}
    quote = data(client.post(CREATIVE + '/video_gen/quote', headers=shop, json=params))
    assert quote['estimated_total'] == '7.00' and quote['billable_quantity'] == 1
    headers = idem(shop)
    body = {**params, 'quote_id': quote['quote_id'], 'mode': 'free', 'prompt': '一只杯子', 'title': '测试'}
    result = data(client.post(CREATIVE + '/video_gen/creations', headers=headers, json=body))
    assert received == [15] and result['charged_points'] == '7.00'
    data(client.put(f"{ADMIN}/{row['id']}", headers=admin, json={'models_json': [{'id': 'test-model', 'base_price_points': '9.00', 'billing_unit': 'call'}]}))
    assert data(client.post(CREATIVE + '/video_gen/creations', headers=headers, json=body))['task_id'] == result['task_id']
    assert received == [15]
    with core.transaction() as db:
        task = db.get(Task, result['task_id'])
        assert task.quantity == 1 and task.billing_unit == 'call'
        assert len(list(db.scalars(select(MerchantLedger).filter_by(task_id=task.task_id)))) == 1


@pytest.mark.parametrize('change', ['price', 'duration', 'expired', 'owner', 'missing'])
def test_quote_rejects_stale_or_mismatched_without_charge(client, login, monkeypatch, change):
    from app import creative_pricing
    admin, shop = login('admin'), login('coffee_direct')
    row = priced_channel(client, admin)
    params = {'channel_id': row['id'], 'model_code': 'test-model', 'duration_sec': 15}
    quote = data(client.post(CREATIVE + '/video_gen/quote', headers=shop, json=params))
    if change == 'price':
        data(client.put(f"{ADMIN}/{row['id']}", headers=admin, json={'models_json': [{'id': 'test-model', 'base_price_points': '2.00'}]}))
    elif change == 'duration':
        params['duration_sec'] = 10
    elif change == 'missing':
        quote['quote_id'] = 'quote_nonexistent'
    else:
        with core.transaction() as db:
            saved = db.get(creative_pricing.CreativeQuote, quote['quote_id'])
            if change == 'expired': saved.expires_at = '2000-01-01T00:00:00+00:00'
            else: saved.merchant_id = 999
    before = merchant_billing_state()
    response = client.post(CREATIVE + '/video_gen/creations', headers=shop, json={**params, 'quote_id': quote['quote_id'], 'mode': 'free', 'prompt': '杯子', 'title': '测试'})
    assert response.json()['code'] == 40009, response.text
    assert merchant_billing_state() == before


def test_new_tables_initialized_and_legacy_units_preserved(client):
    from sqlalchemy import inspect
    from app import main
    main.initialize()
    assert {'ai_model_prices', 'creative_quotes'} <= set(inspect(core.engine).get_table_names())
    with core.transaction() as db:
        for app in ('video_gen', 'shop_review', 'short_drama'):
            assert 'call' not in list(db.scalars(select(Spec.billing_unit).filter_by(app_code=app)))


def test_six_images_inherit_package_price_not_six_packages(client, login):
    row = priced_channel(client, login('admin'), capability='image_gen', unit='image', price=None)
    models = data(client.get(CREATIVE + '/image-models', headers=login('coffee_direct'),
                             params={'app_code': 'ecom_detail', 'spec_key': 'set_6_pages'}))['models']
    model = next(m for m in models if m['channel_id'] == row['id'])
    with core.transaction() as db:
        spec = db.scalar(select(Spec).filter_by(app_code='ecom_detail', spec_key='set_6_pages'))
        assert Decimal(model['estimated_total']) == spec.base_price_points
    assert model['billable_quantity'] == 6


def test_quoted_generation_failure_refunds_snapshot(client, login, idem, monkeypatch):
    monkeypatch.setenv('LAIKE_OFFLINE', '0')
    row = priced_channel(client, login('admin'), unit='call', price='7.00')
    def failed(*args):
        raise ai_inference.UpstreamTaskFailed('synthetic failure')
    monkeypatch.setattr(ai_inference, 'generate_video', failed)
    headers = idem(login('coffee_direct'))
    params = {'channel_id': row['id'], 'model_code': 'test-model', 'duration_sec': 15}
    quote = data(client.post(CREATIVE + '/video_gen/quote', headers=login('coffee_direct'), json=params))
    payload = {**params, 'quote_id': quote['quote_id'], 'mode': 'free', 'prompt': '杯子', 'title': '退款测试'}
    response = client.post(CREATIVE + '/video_gen/creations', headers=headers, json=payload)
    replay = client.post(CREATIVE + '/video_gen/creations', headers=headers, json=payload)
    assert replay.json()['data'] == response.json()['data']
    assert replay.json()['code'] == response.json()['code']
    with core.transaction() as db:
        task = db.scalar(select(Task).where(Task.title == '退款测试'))
        assert task.status == 'failed'
        assert task.refunded_points == task.charged_points == Decimal('7.00')
        ledger = list(db.scalars(select(MerchantLedger).filter_by(task_id=task.task_id)))
        assert len(ledger) == 2 and sum(row.delta_points for row in ledger) == 0


def test_migration_preserves_existing_sqlite_task_rows(tmp_path):
    from sqlalchemy import create_engine, text
    from sqlalchemy.orm import Session
    from app import creative_pricing
    engine = create_engine('sqlite:///' + str(tmp_path / 'legacy.db'))
    with engine.begin() as connection:
        connection.execute(text('CREATE TABLE tasks (task_id VARCHAR PRIMARY KEY, title VARCHAR)'))
        connection.execute(text("INSERT INTO tasks VALUES ('old-task', 'preserved')"))
    with Session(engine) as db:
        creative_pricing.migrate(db)
        creative_pricing.migrate(db)
        assert tuple(db.execute(text('SELECT task_id, title, billing_unit FROM tasks')).one()) == ('old-task', 'preserved', None)
        db.commit()
    engine.dispose()
