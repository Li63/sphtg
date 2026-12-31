"""Growth and GEO through the same HTTP middleware, fixtures and ledgers as the portal."""
import asyncio
import socket
import time
from decimal import Decimal

import httpx
import pytest
from sqlalchemy import select
from sqlalchemy.orm import Session

from app import core, main
from app.billing_models import MerchantLedger, Spec, Task

SHOP = "/api/v1/merchant"
CRM, MAP, ADS, SETTINGS, GEO, CITY = [
    SHOP + "/" + prefix for prefix in ("crm", "map-leads", "moments-ad", "settings", "geo", "geo-city")
]
ADMIN = "/api/v1/admin/geo-bridge/config"
OEM = "/api/v1/agent/oem/geo-bridge/config"
LEAD = {"name": "周女士", "phone": "13900003345", "source": "展会", "demand": "团体预约"}
AD = {"title": "新店活动", "landing_page": "/c/group-buy/1", "ad_copy": "开业到店礼", "budget_fen": 100001}


def data(response):
    assert response.status_code == 200, response.text
    body = response.json()
    assert set(body) == {"code", "message", "request_id", "data"}
    assert body["code"] == 0 and body["request_id"] == response.headers["X-Request-Id"]
    return body["data"]


@pytest.fixture
def shop(login):
    return login("coffee_direct")


@pytest.mark.parametrize("username", ["coffee_direct", "window_oem"])
def test_demo_data_survives_repeated_startup(client, login, username):
    h = login(username)
    paths = [CRM + "/leads", MAP + "/radar", MAP + "/inquiries", ADS + "/accounts",
             ADS + "/audiences", ADS + "/executions", CITY + "/sites"]
    before = [data(client.get(path, headers=h)) for path in paths]
    assert all(before) and len(before[-1]) == 3
    main.initialize()
    assert before == [data(client.get(path, headers=h)) for path in paths]
    geo = data(client.get(GEO + "/overview", headers=h))
    assert all(geo[k] for k in ("tasks", "knowledge_items", "articles", "metrics", "diagnosis", "spiders", "leads"))
    assert len(geo["metrics"]) == 8
    with Session(core.engine) as db:
        assert db.scalar(select(Spec).filter_by(app_code="crm")) is None


def test_grants_and_shared_settings(client, shop):
    with core.transaction() as db:
        m = db.scalar(select(core.Merchant).join(core.User).filter(core.User.username == "coffee_direct"))
        m.grant([])
    for path in (CRM + "/overview", MAP + "/radar", ADS + "/ads", GEO + "/overview", CITY + "/sites",
                 GEO + "/bridge-status", CITY + "/bridge-status"):
        resp = client.get(path, headers=shop)
        assert resp.status_code == 403 and resp.json()["code"] == 20001
    assert data(client.get(SETTINGS + "/maps", headers=shop))["provider"] in {"amap", "tencent"}


def test_phone_hint_attribution_and_merge(client, shop, login):
    other = login("window_oem")
    url = CRM + "/leads"
    base = data(client.get(CRM + "/overview", headers=shop))
    a = data(client.post(url, headers=shop, json=LEAD))
    assert a["duplicate_hint"] is False and a["duplicate_lead_id"] is None
    assert data(client.post(url, headers=other, json=LEAD))["duplicate_hint"] is False
    b = data(client.post(url, headers=shop, json={**LEAD, "source": "线下回访", "demand": "试饮"}))
    assert b["duplicate_hint"] is True and b["duplicate_lead_id"] == a["id"]
    for attr, source in (("first_touch", "展会"), ("last_touch", "线下回访")):
        ov = data(client.get(CRM + "/overview", headers=shop, params={"attribution": attr}))
        assert ov["lead_count"] == base["lead_count"] + 1
        assert any(c["source"] == source and c["lead_count"] == 1 for c in ov["channel_stats"])
    data(client.post(f"{url}/{b['id']}/opt-out", headers=shop, json={"reason": "退订"}))
    merged = data(client.post(url + "/merge", headers=shop, json={"primary_id": a["id"], "duplicate_id": b["id"]}))
    assert merged["sources"] == ["展会", "线下回访"] and merged["marketing_opt_out"]
    assert "试饮" in merged["demand"] and LEAD["demand"] in merged["demand"]
    rows = data(client.get(url, headers=shop, params={"keyword": LEAD["phone"], "stage": ""}))
    assert [r["id"] for r in rows] == [a["id"]]


def test_bulk_import_counts_batch_duplicates(client, shop):
    url = CRM + "/leads/import"
    result = data(client.post(url, headers=shop, json={"items": [LEAD, LEAD]}))
    assert result["imported_count"] == 2 and result["duplicate_count"] == 1


def test_crm_assignment_followup_and_conversion(client, shop):
    url = CRM + "/leads"
    row = data(client.post(url, headers=shop, json=LEAD))
    item = f"{url}/{row['id']}"
    assert data(client.put(item, headers=shop, json={"name": "周店长"}))["name"] == "周店长"
    pool = data(client.post(item + "/reclaim", headers=shop, json={"reason": "超期"}))
    assert pool["stage"] == "pool" and pool["owner_name"] == ""
    assert data(client.post(item + "/assign", headers=shop, json={"owner_name": "金经理"}))["owner_name"] == "金经理"
    data(client.post(item + "/followups", headers=shop, json={
        "content": "已回电", "next_followup_at": "2030-01-01T12:00:00+08:00"}))
    for stage in ("customer", "won"):
        assert data(client.post(item + "/convert", headers=shop, json={"stage": stage}))["stage"] == stage
        rows = data(client.get(url, headers=shop, params={"keyword": "团体预约", "stage": stage}))
        assert any(r["id"] == row["id"] and r["next_followup_at"] for r in rows)


def test_marketing_exclusions_count_unique_phones(client, shop):
    initial = data(client.get(CRM + "/overview", headers=shop))["opt_out_count"]
    for _ in range(2):
        lead = data(client.post(CRM + "/leads", headers=shop, json=LEAD))
        data(client.post(CRM + f"/leads/{lead['id']}/opt-out", headers=shop, json={}))
    pack = data(client.post(MAP + "/phone-packs", headers=shop,
                            json={"name": "门店会员", "source_desc": "会员同意回访", "count": 100}))
    audience = data(client.post(ADS + "/audiences", headers=shop, json={"name": "会员", "region": "深圳"}))
    assert audience["tencent_audience_id"].startswith("TX_AUD_")
    assert audience["excluded_opt_out_count"] == 0
    assert pack["excluded_opt_out_count"] == initial + 1
    assert pack["count"] == 100
    assert data(client.get(MAP + "/phone-packs", headers=shop))[0] == pack


def test_map_search_miniapp_and_packs(client, shop):
    for shape in ("circle", "rect", "polygon"):
        pois = data(client.post(MAP + "/search-pois", headers=shop, json={
            "location": "城东建材商圈", "shape": shape, "industry": "门窗建材", "keyword": ""}))
        assert {"name", "industry", "address", "distance_m", "lat", "lng"} <= pois["items"][0].keys()
    mini = {"store_name": "咖啡工坊", "products": [{"name": "拿铁"}], "homepage": {"title": "来尝鲜"}}
    data(client.put(MAP + "/miniapp", headers=shop, json=mini))
    assert data(client.get(MAP + "/miniapp", headers=shop))["products"] == mini["products"]
    pack = data(client.post(MAP + "/customer-packs", headers=shop,
                            json={"name": "老客", "source_desc": "小程序会员同意回访", "count": 30}))
    assert pack in data(client.get(MAP + "/customer-packs", headers=shop))


@pytest.mark.parametrize("source", ["map_leads", "geo"])
def test_inbound_contact_is_tenant_scoped_and_synced_once(client, shop, login, source):
    other = login("window_oem")
    if source == "map_leads":
        item = data(client.post(MAP + "/inquiries", headers=shop, json={
            "visitor_name": "袁先生", "phone": "13955553344", "content": "预约参观"}))
        path, field = MAP + "/inquiries", "synced_crm_lead_id"
    else:
        item = data(client.get(GEO + "/overview", headers=shop))["leads"][0]
        path, field = GEO + "/leads", "crm_lead_id"
    url = f"{path}/{item['id']}/to-crm"
    assert client.post(url, headers=other, json={}).status_code == 404
    before = data(client.get(CRM + "/leads", headers=shop))
    result = data(client.post(url, headers=shop, json={}))
    assert data(client.post(url, headers=shop, json={}))[field] == result[field]
    after = data(client.get(CRM + "/leads", headers=shop))
    assert len(after) == len(before) + 1
    assert any(r["id"] == result[field] and r["source"] == source and r["phone"] == item["phone"] for r in after)


def test_ad_accounts_apps_and_campaign_references(client, shop, login):
    acc = data(client.post(ADS + "/accounts", headers=shop, json={"auth_type": "qq", "remark": "主账号"}))
    app = data(client.post(ADS + "/wechat-apps", headers=shop, json={
        "name": "会员中心", "app_id": "wx0123456789", "account_id": acc["id"]}))
    audience = data(client.get(ADS + "/audiences", headers=shop))[0]
    body = {"name": "会员活动", "objective": "traffic", "audience_id": audience["id"], "bid_mode": "cpc",
            "bid_fen": 230, "schedule": "09:00-17:00", "account_id": acc["id"], "wechat_app_id": app["id"]}
    campaign = data(client.post(ADS + "/campaigns", headers=shop, json=body))
    assert campaign["bid_fen"] == 230 and campaign in data(client.get(ADS + "/campaigns", headers=shop))
    assert app in data(client.get(ADS + "/wechat-apps", headers=shop))
    assert client.post(ADS + "/campaigns", headers=login("window_oem"), json=body).status_code == 404


def test_budget_boundary_and_approval_state_machine(client, shop, login):
    url = ADS + "/ads"
    low = data(client.post(url, headers=shop, json={**AD, "budget_fen": 100000}))
    assert low["status"] == "approved"
    for invalid in (1.5, -100, True):
        resp = client.post(url, headers=shop, json={**AD, "budget_fen": invalid})
        assert resp.status_code in (400, 422) and resp.json()["code"] == 40001
    other = login("window_oem")
    for action, state in (("approve", "approved"), ("reject", "rejected")):
        ad = data(client.post(url, headers=shop, json=AD))
        assert ad["status"] == "pending_approval"
        execution = next(r for r in data(client.get(ADS + "/executions", headers=shop)) if r["ad_id"] == ad["id"])
        assert execution["spend_fen"] == 0
        path = f"{url}/{ad['id']}/{action}"
        assert client.post(path, headers=other, json={}).status_code == 404
        assert data(client.post(path, headers=shop, json={"remark": "负责人复核"}))["status"] == state
        assert client.post(path, headers=shop, json={}).status_code in (400, 409)


def test_wechat_preview_one_task_and_debit_no_media_spend(client, shop, idem):
    url = ADS + "/ads"
    ad = data(client.post(url, headers=shop, json=AD))
    executions = data(client.get(ADS + "/executions", headers=shop))
    path, h = f"{url}/{ad['id']}/preview-wechat", idem(shop)
    preview = data(client.post(path, headers=h, json={}))
    assert preview["ad_id"] == ad["id"] and preview["charged_points"] == "1.00"
    assert client.get(preview["preview_url"]).status_code == 200
    replay = data(client.post(path, headers=h, json={}))
    assert replay["task_id"] == preview["task_id"]
    assert client.post(path, headers=h, json={"different": True}).status_code == 409
    assert data(client.get(ADS + "/executions", headers=shop)) == executions
    assert ad in data(client.get(url, headers=shop))
    with Session(core.engine) as db:
        task = db.get(Task, preview["task_id"])
        assert (task.app_code, task.status, task.service_type) == ("moments_ad", "completed", "preview_wechat")
        ledger = db.scalars(select(MerchantLedger).filter_by(app_code="moments_ad")).one()
        assert ledger.task_id == task.task_id and ledger.delta_points == Decimal("-1.00")
        assert db.get(core.Merchant, task.merchant_id).credit_balance == Decimal("9999.00")


def test_shared_map_secrets_preserved_and_isolated(client, shop, login):
    path = SETTINGS + "/maps"
    keys = {"browser_key": "browser-private-1234", "server_key": "server-private-5678"}
    saved = data(client.put(path, headers=shop, json={"provider": "tencent", **keys}))
    assert set(saved) == {"provider", "browser_key_masked", "browser_security_code_masked", "server_key_masked"}
    assert all(key not in str(saved) for key in keys.values())
    assert saved["browser_key_masked"].endswith("1234") and saved["server_key_masked"].endswith("5678")
    assert data(client.put(path, headers=shop, json={"provider": "tencent", "browser_key": ""})) == saved
    assert data(client.get(path, headers=shop)) == saved
    assert data(client.get(path, headers=login("window_oem"))) != saved


def test_profile_and_revocable_staff(client, shop, login):
    path = SETTINGS + "/store-profile"
    body = {"store_name": "咖啡一店", "address": "兴业街1号", "selling_points": "自家烘焙", "allowed_apps": ["live"]}
    data(client.put(path, headers=shop, json=body))
    assert data(client.get(path, headers=shop)) == body
    staff = SETTINGS + "/staff"
    person = data(client.post(staff, headers=shop, json={
        "name": "小杨", "store_scope": "一店", "role_title": "外包剪辑", "permissions": ["view", "create"]}))
    target = f"{staff}/{person['id']}"
    assert client.delete(target, headers=login("window_oem")).status_code == 404
    updated = data(client.put(target, headers=shop, json={"permissions": ["view"]}))
    assert updated["permissions"] == ["view"] and updated["role_title"] == "外包剪辑"
    data(client.delete(target, headers=shop))
    assert not any(p["id"] == person["id"] for p in data(client.get(staff, headers=shop)))
    assert client.put(target, headers=shop, json={"enabled": True}).status_code == 404


def test_geo_tasks_knowledge_and_writing(client, shop):
    for qs in ([], ["如何挑选咖啡豆？"]):
        task = data(client.post(GEO + "/tasks", headers=shop, json={
            "keyword": "精品咖啡", "target_region": "上海", "expanded_questions": qs}))
        if qs:
            assert task["expanded_questions"] == qs
        else:
            assert len(set(task["expanded_questions"])) == 3
    kb = data(client.post(GEO + "/knowledge", headers=shop, json={
        "category": "product", "title": "产地", "content": "云南保山"}))
    article = data(client.post(GEO + "/articles", headers=shop, json={
        "title": "云南咖啡豆怎么选", "prompt_style": "comparison", "target_channel": "官网专栏"}))
    assert article["content"] and 0 < article["geo_score"] <= 100
    overview = data(client.get(GEO + "/overview", headers=shop))
    for key, row in (("articles", article), ("tasks", task), ("knowledge_items", kb)):
        assert row in overview[key]


def test_eight_metric_platforms_refresh_in_place(client, shop):
    platforms = {"豆包", "DeepSeek", "腾讯元宝", "Kimi", "通义千问", "文心一言", "智谱清言", "纳米 AI"}
    for _ in range(2):
        data(client.post(GEO + "/metrics/check", headers=shop, json={}))
        rows = data(client.get(GEO + "/overview", headers=shop))["metrics"]
        assert {r["platform"] for r in rows} == platforms and len(rows) == 8
        assert all(0 <= r["hit_count"] <= r["query_count"] and 0 <= r["mention_rate"] <= 100 for r in rows)


def test_city_publish_validates_whole_batch_and_localizes(client, shop, login):
    path = CITY + "/sites"
    site = data(client.post(path, headers=shop, json={
        "city": "大理", "domain": "dali.example.org", "region_keywords": "洱海,古城"}))
    sites = data(client.get(path, headers=shop))
    foreign = data(client.get(path, headers=login("window_oem")))[0]
    ids = [site["id"], next(row["id"] for row in sites if row["id"] != site["id"])]
    batch = CITY + "/batch-publish"
    topic = "{城市}周末咖啡之旅"
    failed = client.post(batch, headers=shop, json={"topic": topic, "site_ids": [ids[0], foreign["id"]]})
    assert failed.status_code == 404 and sites == data(client.get(path, headers=shop))
    result = data(client.post(batch, headers=shop, json={"topic": topic, "site_ids": ids}))
    assert result["site_ids"] == ids and result["published_count"] == 2
    totals = {s["id"]: s["article_count"] for s in data(client.get(path, headers=shop))}
    assert all(totals[s["id"]] == s["article_count"] + (s["id"] in ids) for s in sites)
    articles = data(client.get(GEO + "/overview", headers=shop))["articles"]
    posts = [a for a in articles if "周末咖啡之旅" in a["title"]]
    assert len({a["content"] for a in posts}) == 2 and any("大理" in a["title"] for a in posts)


def bridge_config(url, prefix="shop_"):
    return {"server_url": url, "mode": "embedded_live", "tenant_prefix": prefix, "bridge_secret": "private-value-7890"}


def test_bridge_roles_and_secret_updates(client, login, shop):
    admin, oem, normal = login("admin"), login("agent_oem"), login("agent_normal")
    for headers, path in ((admin, OEM), (normal, OEM), (shop, OEM), (oem, ADMIN), (shop, ADMIN)):
        for method in ("get", "put"):
            assert client.request(method, path, headers=headers).status_code == 403
    for headers, path in ((admin, ADMIN), (oem, OEM)):
        body = bridge_config("http://127.0.0.1:8200")
        saved = data(client.put(path, headers=headers, json=body))
        assert "bridge_secret" not in saved and body["bridge_secret"] not in str(saved)
        assert "****" in saved["bridge_secret_masked"]
        assert data(client.put(path, headers=headers, json={**body, "bridge_secret": ""})) == saved
        assert data(client.get(path, headers=headers)) == saved
        for invalid in ("file:///tmp", "https://user:password@example.com", "http://", "http://example.org/?key=x"):
            response = client.put(path, headers=headers, json=bridge_config(invalid))
            assert response.status_code in (400, 422) and response.json()["code"] == 40001


def test_bridge_inheritance_and_cookie_select_oem(client, login, shop, monkeypatch):
    monkeypatch.setenv("LAIKE_GEO_ALLOWED_HOSTS", "platform.example.org,oem.example.org")
    monkeypatch.setattr(socket, "getaddrinfo", lambda *a, **kw: [
        (socket.AF_INET, socket.SOCK_STREAM, 6, "", ("8.8.8.8", 443))])
    calls = []

    async def upstream(self, request, **kwargs):
        calls.append(request)
        return httpx.Response(404 if request.url.path.endswith("/healthz") else 200, text="ok", request=request)

    monkeypatch.setattr(httpx.AsyncClient, "send", upstream)
    data(client.put(ADMIN, headers=login("admin"), json=bridge_config("https://platform.example.org")))
    oem = login("window_oem")
    a = data(client.get(GEO + "/bridge-status", headers=shop))
    b = data(client.get(GEO + "/bridge-status", headers=oem))
    assert a["online"] and a["embed_portal_url"] == "/geo-embed/portal"
    assert a["tenant_code"] != b["tenant_code"] and a["server_url"] == b["server_url"]
    assert a["tenant_code"].startswith("shop_")
    data(client.put(OEM, headers=login("agent_oem"), json=bridge_config("https://oem.example.org/geo/", "brand_")))
    city = data(client.get(CITY + "/bridge-status", headers=oem))
    assert city["embed_station_group_url"] == "/geo-embed/portal/#/station-group-publish"
    assert city["tenant_code"].startswith("brand_") and city["online"]
    assert client.get("/geo-embed/portal").text == "ok"
    assert str(calls[-1].url) == "https://oem.example.org/geo/portal"
    assert data(client.get(GEO + "/bridge-status", headers=shop))["server_url"] == a["server_url"]


@pytest.mark.parametrize("prefix", [GEO, CITY])
def test_probe_has_one_total_deadline(client, shop, monkeypatch, prefix):
    async def slow(self, request, **kwargs):
        await asyncio.sleep(2)
        return httpx.Response(200, request=request)

    monkeypatch.setattr(httpx.AsyncClient, "send", slow)
    start = time.monotonic()
    info = data(client.get(prefix + "/bridge-status", headers=shop))
    assert time.monotonic() - start < 1
    assert info["online"] is False and info["server_url"] == "http://127.0.0.1:8200"


def test_embed_offline_root_and_nested_routes(client, monkeypatch, shop):
    async def offline(self, request, **kwargs):
        raise httpx.ConnectError("offline", request=request)

    monkeypatch.setattr(httpx.AsyncClient, "send", offline)
    assert not data(client.get(GEO + "/bridge-status", headers=shop))["online"]
    for url in ("/geo-embed", "/geo-embed/", "/geo-embed/portal"):
        result = client.get(url)
        assert result.status_code == 503 and "start-geo-docker.bat" in result.text


def test_embed_rewrites_resources_csp_and_scopes_cookies(client, shop, monkeypatch):
    seen = []

    async def upstream(self, request, **kwargs):
        seen.append(request)
        return httpx.Response(200, request=request, text='<script src="/portal/assets/app.js"></script>', headers={
            "Content-Type": "text/html", "X-Frame-Options": "DENY",
            "Content-Security-Policy": "default-src 'self'; frame-ancestors 'none'; object-src 'none'",
            "Set-Cookie": "sid=geo-only; Domain=127.0.0.1; Path=/; HttpOnly"})

    monkeypatch.setattr(httpx.AsyncClient, "send", upstream)
    data(client.get(GEO + "/bridge-status", headers=shop))
    client.cookies.set("not_geo", "private")
    result = client.get("/geo-embed/portal/", headers=shop)
    assert result.status_code == 200 and "/geo-embed/portal/assets/app.js" in result.text
    assert "x-frame-options" not in result.headers
    policy = result.headers["content-security-policy"]
    assert "frame-ancestors" not in policy and "object-src 'none'" in policy
    assert "Path=/geo-embed" in result.headers["set-cookie"] and "Domain=" not in result.headers["set-cookie"]
    assert "authorization" not in seen[-1].headers and "private" not in seen[-1].headers.get("cookie", "")
    for method in ("POST", "PUT", "PATCH", "DELETE"):
        resp = client.request(method, "/geo-embed/api/test?a=1&a=2", content=b"body")
        assert resp.status_code == 200 and seen[-1].method == method
        assert seen[-1].url.query == b"a=1&a=2" and seen[-1].content == b"body"
        assert seen[-1].headers["cookie"] == "sid=geo-only"


def test_embed_cookie_rechecks_revoked_grants(client, shop, monkeypatch):
    async def online(self, request, **kwargs):
        return httpx.Response(200, request=request, text="ok")

    monkeypatch.setattr(httpx.AsyncClient, "send", online)
    data(client.get(GEO + "/bridge-status", headers=shop))
    assert client.get("/geo-embed/portal/").status_code == 200
    with core.transaction() as db:
        m = db.scalar(select(core.Merchant).join(core.User).filter(core.User.username == "coffee_direct"))
        m.grant([])
    assert client.get("/geo-embed/portal/").status_code == 403
    assert client.get("/geo-embed/portal/", headers=shop).status_code == 403


@pytest.mark.parametrize("source", ["geo", "map_leads"])
def test_merge_keeps_original_inquiry_linked_to_active_lead(client, shop, source):
    if source == "geo":
        row = data(client.get(GEO + "/overview", headers=shop))["leads"][0]
        url, field = GEO + "/leads", "crm_lead_id"
    else:
        row = data(client.get(MAP + "/inquiries", headers=shop))[0]
        url, field = MAP + "/inquiries", "synced_crm_lead_id"
    primary = data(client.post(CRM + "/leads", headers=shop, json={**LEAD, "phone": row["phone"]}))
    sync = f"{url}/{row['id']}/to-crm"
    original = data(client.post(sync, headers=shop, json={}))[field]
    data(client.post(CRM + "/leads/merge", headers=shop,
                     json={"primary_id": primary["id"], "duplicate_id": original}))
    assert data(client.post(sync, headers=shop, json={}))[field] == primary["id"]


def test_automatic_customer_pack_only_counts_matching_withdrawals(client, shop):
    contacts = data(client.get(MAP + "/inquiries", headers=shop))
    count = len({row["phone"] for row in contacts})
    path = MAP + "/customer-packs"
    pack = data(client.post(path, headers=shop, json={"name": "咨询回访"}))
    assert pack["count"] == count and pack["excluded_opt_out_count"] == 0
    synced = data(client.post(MAP + f"/inquiries/{contacts[0]['id']}/to-crm", headers=shop))
    data(client.post(CRM + f"/leads/{synced['synced_crm_lead_id']}/opt-out", headers=shop))
    current = next(r for r in data(client.get(path, headers=shop)) if r["id"] == pack["id"])
    assert current["count"] == count - 1 and current["excluded_opt_out_count"] == 1


def test_proxy_checks_native_feature_and_blocks_management_routes(client, shop, monkeypatch):
    async def online(self, request, **kwargs):
        return httpx.Response(200, request=request, text="ok")

    monkeypatch.setattr(httpx.AsyncClient, "send", online)
    for code, allowed, denied, route in (
        ("geo", "articles", "station-group/sites", GEO),
        ("geo_city", "station-group/sites", "articles", CITY),
    ):
        with core.transaction() as db:
            m = db.scalar(select(core.Merchant).join(core.User).filter(core.User.username == "coffee_direct"))
            m.grant([code])
        data(client.get(route + "/bridge-status", headers=shop))
        base = "/geo-embed/api/v1/portal/"
        assert client.get(base + "me").status_code == 200
        assert client.get(base + allowed).status_code == 200
        assert client.get(base + denied).status_code == 403
        assert client.get("/geo-embed/api/v1/admin/users").status_code == 403


def test_proxy_drops_previous_ticket_on_login(client, shop, login, monkeypatch):
    async def online(self, request, **kwargs):
        return httpx.Response(200, request=request, text="ok")

    monkeypatch.setattr(httpx.AsyncClient, "send", online)
    data(client.get(GEO + "/bridge-status", headers=shop))
    assert client.get("/geo-embed/portal").status_code == 200
    login("window_oem")
    assert client.get("/geo-embed/portal").status_code == 401


def test_preview_with_insufficient_balance_rolls_back(client, shop, idem):
    ad = data(client.get(ADS + "/ads", headers=shop))[0]
    with core.transaction() as db:
        merchant = db.scalar(select(core.Merchant).join(core.User).filter(core.User.username == "coffee_direct"))
        merchant.credit_balance = Decimal("0.99")
    path = ADS + f"/ads/{ad['id']}/preview-wechat"
    result = client.post(path, json={}, headers=idem(shop))
    assert result.status_code == 400 and result.json()["code"] == 20003
    with Session(core.engine) as db:
        assert db.scalar(select(Task).filter_by(app_code="moments_ad")) is None
        assert db.scalar(select(MerchantLedger).filter_by(app_code="moments_ad")) is None
    assert ad in data(client.get(ADS + "/ads", headers=shop))


def test_cross_app_sync_requires_crm_and_rechecks_tenant(client, shop):
    lead = data(client.post(CRM + "/leads", headers=shop, json=LEAD))
    other = data(client.get(GEO + "/overview", headers=shop))["leads"][0]
    inquiry = data(client.get(MAP + "/inquiries", headers=shop))[0]
    with core.transaction() as db:
        merchant = db.scalar(select(core.Merchant).join(core.User).filter(core.User.username == "coffee_direct"))
        merchant.grant(["geo", "map_leads"])
    for path in (GEO + f"/leads/{other['id']}/to-crm", MAP + f"/inquiries/{inquiry['id']}/to-crm",
                 CRM + f"/leads/{lead['id']}/opt-out"):
        response = client.post(path, headers=shop, json={})
        assert response.status_code == 403 and response.json()["code"] == 20001
