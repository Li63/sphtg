"""Map lead acquisition, suppression and Tencent exports through the HTTP boundary."""
import csv
import hashlib
import io
import zipfile

import httpx
import pytest
from sqlalchemy import select

from app import core

MAP_URL = "/api/v1/merchant/map-leads"
MAP_SETTINGS = "/api/v1/merchant/settings/maps"
MAP_PACKS = MAP_URL + "/phone-packs"
MAP_AUDIENCES = "/api/v1/merchant/moments-ad/audiences"
MAP_A, MAP_B = "13800000001", "13900000002"


def map_ok(response):
    assert response.status_code == 200, response.text
    return response.json()["data"]


@pytest.fixture
def map_headers(login):
    return login("coffee_direct")


def map_withdraw(client, headers, phone):
    leads = "/api/v1/merchant/crm/leads"
    lead = map_ok(client.post(leads, headers=headers, json={"name": "王女士", "source": "到店", "phone": phone}))
    map_ok(client.post(f"{leads}/{lead['id']}/opt-out", headers=headers))


def map_mock(monkeypatch, handler):
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    factory = httpx.Client

    def new_client(**kwargs):
        assert kwargs["timeout"] == 10
        return factory(transport=httpx.MockTransport(handler), **kwargs)

    monkeypatch.setattr(httpx, "Client", new_client)


def test_maps_sdk_credentials_masking_and_isolation(client, map_headers, login):
    body = {"browser_key": "demo-browser", "browser_security_code": "demo-security", "server_key": "demo-rest"}
    saved = map_ok(client.put(MAP_SETTINGS, headers=map_headers, json=body))
    for field, value in body.items():
        assert value not in str(saved) and "****" in saved[field + "_masked"]
    for code in [" ", saved["browser_security_code_masked"]]:
        assert map_ok(client.put(MAP_SETTINGS, headers=map_headers, json={"browser_security_code": code})) == saved
    sdk = MAP_URL + "/sdk-config"
    assert client.get(sdk).status_code == 401
    other = map_ok(client.get(sdk, headers=login("window_oem")))
    assert not other["has_server_key"] and not other["browser_security_code"]
    cfg = map_ok(client.get(sdk, headers=map_headers))
    assert cfg == {"provider": "amap", "browser_key": body["browser_key"],
                   "browser_security_code": body["browser_security_code"], "has_server_key": True}


@pytest.mark.parametrize("configured", [False, True])
def test_maps_demo_no_network(client, map_headers, configured, monkeypatch):
    if configured:
        map_ok(client.put(MAP_SETTINGS, headers=map_headers, json={"server_key": "example"}))
    else:
        monkeypatch.setenv("LAIKE_OFFLINE", "0")
    monkeypatch.setattr(httpx, "Client", lambda **kw: pytest.fail("demo initiated a network request"))
    data = map_ok(client.post(MAP_URL + "/search-pois", headers=map_headers,
                              json={"shape": "keyword", "keyword": "美食"}))
    assert data["mode"] == "demo" and data["valid_mobile_count"] > 0
    assert data["total_pois"] == len(data["items"])
    assert {"poi_id", "city", "district", "lng", "lat", "mobiles", "landlines", "raw_tel"} <= data["items"][0].keys()


@pytest.mark.parametrize("shape,endpoint", [("circle", "around"), ("polygon", "polygon"),
                                             ("rect", "polygon"), ("keyword", "text")])
def test_maps_live_amap_v5(client, map_headers, monkeypatch, shape, endpoint):
    map_withdraw(client, map_headers, MAP_B)
    map_ok(client.put(MAP_SETTINGS, headers=map_headers, json={"server_key": "example"}))
    requested = []

    def handler(request):
        params = request.url.params
        requested.append(request.url.path)
        assert request.url.host == "restapi.amap.com" and params["key"] == "example"
        if request.url.path == "/v3/geocode/geo":
            assert params["address"] == "王府井" and params["city"] == "北京"
            return httpx.Response(200, json={"status": "1", "geocodes": [{"location": "116.41,39.91"}]})
        assert request.url.path == "/v5/place/" + endpoint
        assert params["show_fields"] == "business"
        assert params["page_size"] == "25" and params["page_num"] == "2"
        if shape == "circle":
            assert params["location"] == "116.41,39.91" and params["radius"] == "3000"
        elif endpoint == "polygon":
            vertices = params["polygon"].split("|")
            assert len(vertices) >= 4 and vertices[0] == vertices[-1]
        else:
            assert params["region"] == "北京" and params["keywords"] == "咖啡"
        poi = {"id": "S001", "name": "手冲体验馆", "type": "餐饮服务", "cityname": "北京",
               "adname": "东城", "address": "路口", "location": "116.42,39.9", "distance": "98",
               "business": {"tel": "+86 138-0000-0001;010-88888888/400-800-8888, 13900000002;13800000001"}}
        return httpx.Response(200, json={"status": "1", "pois": [poi]})

    map_mock(monkeypatch, handler)
    body = {"shape": shape, "keyword": "咖啡", "city": "北京", "page": 2}
    if shape == "circle":
        body["location"] = "王府井"
    if endpoint == "polygon":
        body["polygon"] = "116.4,39.8|116.5,39.9" if shape == "rect" else "116.4,39.8|116.5,39.9|116.3,39.9"
    data = map_ok(client.post(MAP_URL + "/search-pois", headers=map_headers, json=body))
    assert len(requested) == (2 if shape == "circle" else 1)
    if shape == "circle":
        assert data["center"] == {"lng": 116.41, "lat": 39.91}
    assert data["mode"] == "amap_live" and data["total_pois"] == 1
    assert data["valid_mobile_count"] == data["excluded_opt_out_count"] == 1
    item = data["items"][0]
    assert item["poi_id"] == "S001" and item["lng"] == 116.42 and item["distance_m"] == 98
    assert item["mobiles"] == [MAP_A, MAP_B]
    assert {tel.replace("-", "") for tel in item["landlines"]} == {"01088888888", "4008008888"}


def test_maps_live_pagination_with_explicit_coordinates(client, map_headers, monkeypatch):
    map_ok(client.put(MAP_SETTINGS, headers=map_headers, json={"server_key": "example"}))
    pages = []

    def handler(request):
        assert request.url.path == "/v5/place/around"
        page = int(request.url.params["page_num"])
        pages.append(page)
        return httpx.Response(200, json={"status": "1", "pois": [
            {"id": f"p{page}-{i}", "location": "113,37", "business": {"tel": MAP_A}} for i in range(25)]})

    map_mock(monkeypatch, handler)
    data = map_ok(client.post(MAP_URL + "/search-pois", headers=map_headers, json={
        "shape": "circle", "center_lng": 112.55, "center_lat": 37.8, "max_pages": 4, "industry": "餐饮"}))
    assert pages == [1, 2, 3, 4]
    assert data["total_pois"] == 100 and data["valid_mobile_count"] == 1


def test_maps_amap_errors_keep_server_key_private(client, map_headers, monkeypatch):
    map_ok(client.put(MAP_SETTINGS, headers=map_headers, json={"server_key": "demo-rest-secret"}))
    map_mock(monkeypatch, lambda req: httpx.Response(403, text=str(req.url)))
    result = client.post(MAP_URL + "/search-pois", headers=map_headers, json={"shape": "keyword", "keyword": "茶"})
    assert result.status_code == 400 and "demo-rest-secret" not in result.text


@pytest.fixture
def map_pack(client, map_headers, login):
    map_withdraw(client, map_headers, "13700000003")
    map_withdraw(client, login("window_oem"), MAP_A)
    payload = {"name": "同城回访", "source_desc": "授权回访",
               "phones": ["+86 138-0000-0001", "12800000000", "abc", "010-34567890", MAP_A],
               "pois": [{"name": "店铺甲", "address": "一号街", "mobiles": [MAP_A, "13700000003"],
                         "landlines": ["010-88221122"]},
                        {"name": "=2+2", "raw_tel": "139-0000-0002;400-800-8000"}]}
    return map_ok(client.post(MAP_PACKS, headers=map_headers, json=payload))


def test_maps_clean_dedup_and_save(client, map_headers, map_pack):
    assert map_pack["count"] == 2 and map_pack["excluded_opt_out_count"] == 1
    assert map_pack["filtered_phones"] == [MAP_A, MAP_B] and map_pack["mobiles_preview"]
    assert map_pack in map_ok(client.get(MAP_PACKS, headers=map_headers))


@pytest.mark.parametrize("fmt,algorithm", [("tencent_md5", "md5"), ("tencent_sha256", "sha256")])
def test_maps_tencent_hash_export(client, map_headers, map_pack, fmt, algorithm):
    response = client.get(f"{MAP_PACKS}/{map_pack['id']}/export?format={fmt}", headers=map_headers)
    assert "attachment" in response.headers["content-disposition"] and ".txt" in response.headers["content-disposition"]
    assert response.content.splitlines() == [hashlib.new(algorithm, n.encode()).hexdigest().encode() for n in (MAP_A, MAP_B)]


def test_maps_tencent_zip_export(client, map_headers, map_pack):
    response = client.get(f"{MAP_PACKS}/{map_pack['id']}/export?format=tencent_zip", headers=map_headers)
    with zipfile.ZipFile(io.BytesIO(response.content)) as archive:
        md5, sha, guide = "tencent_hash_mobile_md5.txt", "tencent_sha256_mobile.txt", "腾讯广告DMP上传指南.txt"
        assert set(archive.namelist()) == {md5, sha, guide}
        for name, alg in [(md5, "md5"), (sha, "sha256")]:
            assert archive.read(name).splitlines() == [hashlib.new(alg, n.encode()).hexdigest().encode() for n in (MAP_A, MAP_B)]
        assert "SHA256_MOBILE_PHONE" in archive.read(guide).decode()


def test_maps_csv_export_retains_details(client, map_headers, map_pack):
    response = client.get(f"{MAP_PACKS}/{map_pack['id']}/export?format=csv", headers=map_headers)
    assert response.content.startswith(b"\xef\xbb\xbf")
    rows = list(csv.reader(io.StringIO(response.content.decode("utf-8-sig"))))
    assert len(rows) == 3 and {"店铺甲", "一号街", MAP_A, "同城回访"} <= set(rows[1])
    assert rows[2][0] != "=2+2" and "13700000003" not in response.text


def test_maps_late_opt_out_for_export_and_push(client, map_headers, map_pack):
    map_withdraw(client, map_headers, MAP_A)
    path = f"{MAP_PACKS}/{map_pack['id']}"
    csv_data = client.get(path + "/export?format=csv", headers=map_headers).text
    assert MAP_A not in csv_data and MAP_B in csv_data
    audience = map_ok(client.post(path + "/push-to-moments", headers=map_headers))
    assert audience["source_pack_id"] == map_pack["id"] and audience["user_id_type"] == "SHA256_MOBILE_PHONE"
    assert audience["valid_mobile_count"] == audience["count"] == 1 and audience["excluded_opt_out_count"] == 2
    assert audience["filtered_phones"] == [MAP_B]
    assert audience in map_ok(client.get(MAP_AUDIENCES, headers=map_headers))


def test_maps_grants_and_tenant_boundary(client, map_headers, map_pack, login):
    path = f"{MAP_PACKS}/{map_pack['id']}"
    other = login("window_oem")
    assert client.post(path + "/push-to-moments", headers=other).status_code == 404
    assert client.get(path + "/export?format=csv", headers=other).status_code == 404
    with core.transaction() as db:
        merchant = db.scalar(select(core.Merchant).join(core.User).filter(core.User.username == "coffee_direct"))
        merchant.grant(["map_leads"])
    assert client.post(path + "/push-to-moments", headers=map_headers).status_code == 403
    with core.transaction() as db:
        db.get(core.Merchant, merchant.id).grant(["moments_ad"])
    assert client.get(MAP_URL + "/sdk-config", headers=map_headers).status_code == 403


def test_maps_empty_audience_has_no_exclusions(client, map_headers):
    audience = map_ok(client.post(MAP_AUDIENCES, headers=map_headers, json={"name": "商圈"}))
    assert audience["excluded_opt_out_count"] == 0 and audience["valid_mobile_count"] == 0
    assert audience in map_ok(client.get(MAP_AUDIENCES, headers=map_headers))
