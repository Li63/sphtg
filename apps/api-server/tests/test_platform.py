from concurrent.futures import ThreadPoolExecutor
import pytest

P = "/api/v1/"


def data(response):
    body = response.json()
    assert set(body) == {"code", "request_id", "data", "message"}
    assert body["code"] == 0 and body["request_id"].startswith("req_"), body
    return body["data"]


def test_bootstrap(client, login):
    assert client.get(P+"health").json()["message"] == "ok"
    for name in ("admin", "agent_normal", "agent_oem", "coffee_direct", "window_oem"):
        assert data(client.get(P+"auth/me",headers=login(name)))["username"] == name
    assert client.get(P+"merchant/tasks").json()["code"] == 10001
    assert client.get(P+"admin/apps", headers=login("window_oem")).json()["code"] == 10003
    assert client.get(P+"auth/me",headers={**login("coffee_direct"),"X-Tenant-Id":"2"}).status_code == 403
    for origin in ("http://127.0.0.1:5173","http://localhost:5173","http://127.0.0.1:8000"):
        resp = client.options(P+"auth/me", headers={"Origin": origin,"Access-Control-Request-Method":"GET"})
        assert resp.headers["access-control-allow-origin"] == origin


def test_organization_and_grants(client, login):
    admin = login("admin")
    apps = data(client.get(P+"admin/apps",headers=admin))["items"]
    assert len(apps) == 18
    assert any(a["app_code"] == "video_gen" for a in apps)
    assert [a["app_code"] for a in apps if not a["billable"]] == ["store_qr","crm"]
    for i, name in enumerate(("admin","agent_normal","agent_oem")):
        who = login(name)
        url = P+("admin" if not i else "agent")+"/merchants"
        item = {"username":f"tenant{i}","password":"test-Password1","name":"门店","phone":f"1350000000{i}",
                "storage_limit_mb":10, "authorized_app_codes":["store_qr"]}
        new = data(client.post(url,headers=who,json=item))
        assert new["owner_type"] == ["direct","normal_agent","oem_agent"][i]
        assert "password" not in new
        assert client.post(url,headers=who,json=item).json()["code"] == 40009
        merchant = login(item["username"], item["password"])
        workspace = data(client.get(P+"merchant/workspace",headers=merchant))
        assert workspace["authorized_app_codes"] == ["store_qr"]
        assert client.get(P+"merchant/live/scenes",headers=merchant).json()["code"] == 20001
        assert client.get(P+"merchant/matrix/models",headers=merchant).json()["code"] == 20001
        data(client.patch(url+f"/{new['id']}", headers=who,json={"expires_at":"2020-01-01","authorized_app_codes":["matrix"]}))
        assert client.get(P+"merchant/matrix/models",headers=merchant).json()["code"] == 20002


def test_agent_limits_and_concurrent_open(client, login):
    admin, normal = login("admin"),login("agent_normal")
    ident = data(client.get(P+"auth/me",headers=normal))["agent_id"]
    endpoint = P+f"admin/agents/{ident}"
    data(client.patch(endpoint,headers=admin,json={"max_merchants":2,"total_storage_mb":12,
        "max_single_merchant_storage_mb":9,"allowed_app_codes":["matrix"]}))
    def signup(i, size=8, app="matrix"):
        return client.post(P+"agent/merchants",headers=normal,json={"name":"n","username":f"u{i}",
            "password":"test-pass","storage_limit_mb":size,"authorized_app_codes":[app]}).json()
    assert signup(1,10)["code"] == 30002
    assert signup(1,1,"crm")["code"] == 20001
    with ThreadPoolExecutor(3) as pool:
        assert sorted(x["code"] for x in pool.map(signup,range(3))) == [0,30002,30002]
    assert signup(9,4)["code"] == 0
    assert signup(10,1)["code"] == 30001
    assert client.patch(endpoint,headers=admin,json={"total_storage_mb":10}).json()["code"] == 30002


def test_impersonation(client, login):
    from app.core import Audit, transaction
    from sqlalchemy import select
    req = {"target_type":"merchant","target_id":2,"reason":"核查用量"}
    assert client.post(P+"auth/impersonate",headers=login("agent_normal"),json=req).json()["code"] == 10003
    impersonated = data(client.post(P+"auth/impersonate",headers=login("agent_oem"),json=req))
    h = {"Authorization":"Bearer "+impersonated["access_token"]}
    me = data(client.get(P+"auth/me",headers=h))
    assert me["impersonated_by"] and me["read_only"]
    assert client.post(P+"merchant/workspace/onboarding/complete",headers=h).status_code == 403
    with transaction() as db:
        assert db.scalar(select(Audit)).reason == req["reason"]


def test_oem_and_secrets(client, login, caplog):
    oem = login("agent_oem")
    assert data(client.get(P+"public/brand-config",headers={"X-Brand-Host":"brand.demo.local"}))["brand_name"] == "星火增长云"
    assert client.get(P+"agent/oem/brand",headers=login("agent_normal")).status_code == 403
    data(client.put(P+"agent/oem/brand",headers=oem,json={"domain":"other.local","brand_name":"新品牌"}))
    assert data(client.get(P+"public/brand-config?host=other.local"))["brand_name"] == "新品牌"
    url = P+"agent/oem/project-configs/live"
    key = "sk-sensitive-do-not-log"
    for value in (key,""):
        resp = client.put(url,headers=oem,json={"service_source":"oem_own","bailian_api_key":value})
        assert data(resp)["key_configured"] and key not in resp.text
    for path in ("agent/pricing/logs","agent/oem/project-configs"):
        assert key not in client.get(P+path,headers=oem).text
    assert key not in caplog.text


def test_assets(client, login):
    h, other = login("coffee_direct"),login("window_oem")
    url = P+"merchant/assets"
    row = data(client.post(url+"/upload", headers=h,files={"file":("ice.png",b"png","image/png")}))
    assert client.get(row["url"]).content == b"png"
    assert client.get(row["url"],headers=other).status_code in (403,404)
    assert data(client.get(url+"?keyword=ice",headers=h))["total"] == 1
    path = url+f"/{row['id']}"
    assert client.get(path+"/references",headers=other).json()["code"] == 40004
    assert client.delete(path,headers=other).json()["code"] == 40004
    data(client.delete(path,headers=h))
    assert client.get(row["url"]).status_code == 404
    assert data(client.get(url+"/storage-logs",headers=h))["total"] >= 3


def test_login_policy_and_overviews(client, login):
    admin = login("admin")
    data(client.patch(P+"admin/merchants/1", headers=admin,json={"allow_multi_login":False}))
    first = login("coffee_direct")
    assert client.post(P+"auth/login",json={"username":"coffee_direct","password":"Merchant@123456"}).json()["code"] == 10002
    data(client.post(P+"merchant/workspace/onboarding/complete", headers=first))
    assert data(client.get(P+"merchant/workspace", headers=first))["onboarding_completed"]
    assert data(client.get(P+"merchant/help/articles",headers=first))["total"]
    for path,headers in (("admin",admin),("agent",login("agent_oem"))):
        assert len(data(client.get(P+path+"/overview",headers=headers))["trend_30d"]) == 30
    data(client.patch(P+"admin/merchants/1",headers=admin,json={"status":"disabled"}))
    assert client.get(P+"auth/me",headers=first).json()["code"] == 10002
