"""v9 real media, portable QR, demo seed and credential verification regressions."""
from base64 import b64decode
import subprocess
from xml.etree import ElementTree

import pytest
from sqlalchemy import select
from sqlalchemy.orm import Session

from app import core, group_buy, shop_design
from app.matrix import ClipIn
from app.matrix_media import Clip, probe, render
from app.media_tools import resolve_binary
from app.group_buy_members import Campaign, RechargePackage


def data(response):
    assert response.status_code == 200, response.text
    return response.json()['data']


@pytest.mark.parametrize('end_ms', [None, 1700])
def test_short_mashup_uses_whole_video_and_clamps_end(tmp_path, end_ms):
    source = tmp_path / 'short.mp4'
    subprocess.run([resolve_binary('ffmpeg'), '-v', 'error', '-f', 'lavfi', '-i',
                    'color=red:s=160x90:d=1.5', '-an', str(source)], check=True, timeout=20)
    length = probe(source)[1]
    clip = Clip.prepare(source, ClipIn(asset_id=1, media_type='video', start_ms=0, end_ms=end_ms, order=0))
    assert clip.duration_ms == length
    output = tmp_path / 'out.mp4'
    output.write_bytes(render([clip], '16:9', None))
    assert abs(probe(output)[1] - length) < 100


def test_qr_is_standard_svg_without_ffmpeg(client, login, monkeypatch):
    from app import matrix_publish
    monkeypatch.setattr(matrix_publish.subprocess, 'run', lambda *a, **k: pytest.fail('QR must not call FFmpeg'))
    result = data(client.post('/api/v1/merchant/matrix/accounts/qr', headers=login('coffee_direct'),
                              json={'platform': 'channels'}))
    assert result['qr_id'] == result['qr_ticket'] and result['expires_at']
    assert result['qr_image_url'].startswith('data:image/svg+xml;base64,')
    svg = ElementTree.fromstring(b64decode(result['qr_image_url'].split(',', 1)[1]))
    assert svg.tag.endswith('svg') and len(list(svg)) > 0
    assert result['qr_url'] == result['qr_image_url']


@pytest.mark.parametrize('username', ['coffee_direct', 'window_oem'])
def test_marketing_seed_is_available_idempotent_and_preserves_edits(client, username):
    with core.transaction() as db:
        merchant = db.scalar(select(core.Merchant).join(core.User).where(core.User.username == username))
        group_buy.seed(db, merchant)
        mid = merchant.id
        campaigns = list(db.scalars(select(Campaign).filter_by(merchant_id=mid)))
        packages = list(db.scalars(select(RechargePackage).filter_by(merchant_id=mid)))
        assert len([c for c in campaigns if c.campaign_type == 'coupon' and c.enabled and c.end_at > core.stamp()]) >= 1
        assert len([c for c in campaigns if c.campaign_type == 'points_item' and c.enabled]) >= 2
        assert len([p for p in packages if p.enabled]) >= 2
        original = {c.id for c in campaigns}
        campaigns[0].title = '商家编辑后的标题'
        packages[0].gift_fen = 123
        group_buy.seed(db, merchant)
        db.flush()
        assert {c.id for c in db.scalars(select(Campaign).filter_by(merchant_id=mid))} == original
        assert campaigns[0].title == '商家编辑后的标题' and packages[0].gift_fen == 123


@pytest.mark.parametrize('app_id,ok', [('wx0123456789abcdef', True), ('bad-app', False), ('wx123', False)])
def test_miniapp_verify_validates_and_never_echoes_secret(client, login, app_id, ok):
    secret = 'v9-private-secret-never-echo'
    response = client.post('/api/v1/merchant/shop-design/miniapp/verify', headers=login('coffee_direct'),
                           json={'app_id': app_id, 'app_secret': secret})
    assert secret not in response.text and 'app_secret' not in response.text
    if ok:
        result = data(response)
        assert result['mode'] == 'offline' and result['verified'] is False
        assert result['valid'] is True and result['miniapp_path'] == 'pages/index/index?merchant_id=1'
    else:
        assert response.status_code == 400


def test_verify_uses_saved_credentials_and_mocked_wechat(client, login, monkeypatch):
    headers = login('coffee_direct')
    secret = 'saved-credential-123'
    data(client.put('/api/v1/merchant/shop-design/draft', headers=headers,
                    json={'miniapp': {'app_id': 'wx0123456789abcdef', 'app_secret': secret}}))
    monkeypatch.setenv('LAIKE_OFFLINE', '0')
    monkeypatch.setenv('LAIKE_ENV', 'production')
    class Reply:
        def raise_for_status(self): pass
        def json(self): return {'access_token': 'also-private', 'expires_in': 7200}
    def post(url, **kwargs):
        assert url == 'https://api.weixin.qq.com/cgi-bin/stable_token'
        assert kwargs['json']['secret'] == secret
        return Reply()
    monkeypatch.setattr(shop_design.httpx, 'post', post)
    response = client.post('/api/v1/merchant/shop-design/miniapp/verify', headers=headers, json={})
    assert data(response)['verified'] is True
    assert secret not in response.text and 'also-private' not in response.text


def test_verify_requires_group_buy_grant(client, login):
    headers = login('coffee_direct')
    with core.transaction() as db:
        db.get(core.Merchant, 1).grant(['crm'])
    response = client.post('/api/v1/merchant/shop-design/miniapp/verify', headers=headers,
                           json={'app_id': 'wx0123456789abcdef', 'app_secret': 'private'})
    assert response.status_code == 403


def test_verify_reports_online_failure_without_remote_body(client, login, monkeypatch):
    monkeypatch.setenv('LAIKE_ENV', 'production')
    monkeypatch.setenv('LAIKE_OFFLINE', '0')
    class Reply:
        def raise_for_status(self): pass
        def json(self): return {'errcode': 40013, 'errmsg': 'secret-private'}
    monkeypatch.setattr(shop_design.httpx, 'post', lambda *args, **kwargs: Reply())
    response = client.post('/api/v1/merchant/shop-design/miniapp/verify', headers=login('coffee_direct'),
                           json={'app_id': 'wx0123456789abcdef', 'app_secret': 'secret-private'})
    assert response.status_code == 400 and 'secret-private' not in response.text


def test_coupon_claim_persists_and_is_idempotent(client):
    shop = data(client.get('/api/v1/customer/shop/1'))
    coupon = shop['coupons'][0]
    path = f"/api/v1/customer/group-buy/coupons/{coupon['id']}/claim"
    first = data(client.post(path, json={'merchant_id': 1}))
    again = data(client.post(path, json={'merchant_id': 1}))
    assert first['coupon_code'] and again['id'] == first['id']
    mine = data(client.get('/api/v1/customer/group-buy/coupons', params={'merchant_id': 1}))
    assert [c['id'] for c in mine['items']] == [first['id']]
    assert client.post(path, json={'merchant_id': 2}).status_code == 404


def test_booking_history_only_contains_current_visitors_bookings(client):
    shop = data(client.get('/api/v1/customer/shop/1'))
    form = shop['booking_forms'][0]
    booking = data(client.post('/api/v1/customer/group-buy/bookings', json={
        'merchant_id': 1, 'form_id': form['id'], 'customer_name': '预约顾客', 'customer_phone': '13812345678',
        'booking_date': form['available_dates'][0], 'time_slot': form['time_slots'][0]['slot'],
    }, headers={'X-Idempotency-Key': 'v9-booking'}))
    # Receipt numbers are used to retrieve only records already held by this visitor.
    result = data(client.get(f"/api/v1/customer/group-buy/bookings/{booking['booking_no']}", params={'merchant_id': 1}))
    assert result['booking_code'] == booking['booking_code']
    assert client.get(f"/api/v1/customer/group-buy/bookings/{booking['booking_no']}", params={'merchant_id': 2}).status_code == 404


def test_claimed_coupon_survives_member_login_and_return_visit(client, monkeypatch):
    monkeypatch.setenv('LAIKE_ENV', 'production')
    coupon = data(client.get('/api/v1/customer/shop/1'))['coupons'][0]
    path = f"/api/v1/customer/group-buy/coupons/{coupon['id']}/claim"
    claim = data(client.post(path, json={'merchant_id': 1}))
    member = data(client.post('/api/v1/customer/group-buy/member/identify', json={'merchant_id': 1, 'phone': '13912344321'}))
    mine = data(client.get('/api/v1/customer/group-buy/coupons', params={'merchant_id': 1}))
    assert mine['items'][0]['id'] == claim['id']
    data(client.post('/api/v1/customer/group-buy/member/logout', json={'merchant_id': 1}))
    assert data(client.get('/api/v1/customer/group-buy/coupons', params={'merchant_id': 1}))['items'] == []
    data(client.post('/api/v1/customer/group-buy/member/identify', json={
        'merchant_id': 1, 'phone': '13912344321', 'member_code': member['member_code']}))
    assert data(client.post(path, json={'merchant_id': 1}))['id'] == claim['id']
