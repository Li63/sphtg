"""Contract inventory plus boundary cases that span multiple modules."""
import logging
from concurrent.futures import ThreadPoolExecutor

from sqlalchemy.dialects import postgresql
from sqlalchemy.schema import CreateTable

from app import core
from app.live_studio import oss_storage

API = "/api/v1"


def ok(response):
    assert response.status_code == 200, response.text
    return response.json()["data"]


def test_contract_operations_and_postgres_ddl(client):
    schema = client.get("/openapi.json").json()
    routes = schema["paths"]
    expected = {
        "": {
            "get": "health public/brand-config auth/me",
            "post": "auth/login auth/impersonate",
        },
        "admin/": {
            "get": "overview agents merchants apps pricing/specs pricing/logs ledgers",
            "post": "agents agents/{id}/credits/adjust merchants merchants/{id}/credits/adjust",
            "patch": "agents/{id} merchants/{id} apps/{app_code}",
            "put": "pricing/specs/batch",
        },
        "agent/": {
            "get": ("overview merchants pricing/specs pricing/logs settlement/summary settlement/details "
                    "ledgers/self ledgers/merchants oem/brand oem/project-configs"),
            "post": "merchants merchants/{id}/credits/adjust pricing/quote",
            "patch": "merchants/{id}",
            "put": "pricing/specs/batch oem/brand oem/project-configs/{app_code}",
        },
        "merchant/": {
            "get": ("workspace assets assets/{id}/references assets/storage-logs tasks tasks/{task_id} "
                    "finance/overview finance/ledgers finance/ledgers/export help/articles"),
            "post": "workspace/onboarding/complete assets/upload tasks/{task_id}/refund-simulate",
            "delete": "assets/{id}",
        },
        "merchant/matrix/": {
            "get": ("overview models conversations conversations/{id} mashups account-groups accounts "
                    "publish-item-groups publish-items publish/plans publish/records"),
            "post": ("generations mashups account-groups accounts/qr accounts/bind-confirm accounts/{id}/check "
                     "publish-item-groups publish-items publish/preview publish/immediate publish/plans"),
            "patch": "accounts/{id}",
            "delete": "account-groups accounts/{id}",
        },
        "merchant/live/": {
            "get": ("overview scenes config voices audio-clips audio-groups products keyword-groups "
                    "reply-library ai-usage"),
            "post": ("scenes scenes/{id}/copy config/ai-polish voices/clone audio-clips audio-groups "
                     "products keyword-groups test-reply scenes/{scene_id}/webhook/event"),
            "put": "scenes config audio-groups products keyword-groups",
            "delete": "scenes audio-clips audio-groups products keyword-groups",
        },
        "device/live/": {"post": "pair scenes/{scene_id}/comment", "get": "scenes/{scene_id}/bundle"},
    }
    for prefix, methods in expected.items():
        for method, paths in methods.items():
            for path in paths.split():
                assert method in routes[f"{API}/{prefix}{path}"]
    assert "get" in routes["/overlay"]
    for table in core.Base.metadata.sorted_tables:
        ddl = str(CreateTable(table).compile(dialect=postgresql.dialect()))
        if table.name in {"agents", "merchants", "tasks"}:
            assert "NUMERIC(18, 2)" in ddl
    generate = routes[API + "/merchant/matrix/generations"]["post"]
    assert generate["security"] and any(
        h["name"] == "X-Idempotency-Key" and h["required"] for h in generate["parameters"])


def test_user_password_rotation_and_disabled_access(client, login, caplog):
    admin, first = login("admin"), login("coffee_direct")
    secret = "test-password-new"
    path = API + "/admin/merchants/1"
    result = client.patch(path, headers=admin, json={"password":secret})
    assert "password" not in ok(result) and secret not in result.text
    assert client.get(API+"/auth/me", headers=first).json()["code"] == 10001
    ok(client.patch(path, headers=admin, json={"password":""}))
    valid = login("coffee_direct",secret)
    ok(client.patch(path, headers=admin, json={"status":"disabled"}))
    assert client.get(API+"/auth/me",headers=valid).json()["code"] == 10002
    assert client.post(API+"/auth/login",json={"username":"coffee_direct","password":secret}).json()["code"] == 10002
    assert secret not in caplog.text


def test_create_oem_and_isolate_tenant_resources(client, login, idem):
    admin = login("admin")
    parent = {"agent_type":"oem","brand_domain":"shops.local","brand_name":"商家云",
              "name":"独立贴牌","username":"second_oem","password":"Example-2026",
              "allowed_app_codes":["live","matrix"],"credit_balance":"300.01"}
    agent = ok(client.post(API+"/admin/agents",json=parent,headers=idem(admin)))
    assert agent["credit_balance"] == "300.01"
    duplicate = dict(parent,username="duplicate")
    assert client.post(API+"/admin/agents",json=duplicate,headers=admin).json()["code"] == 40009
    owner = login("second_oem", parent["password"])
    shop = ok(client.post(API+"/agent/merchants",headers=owner,json={
        "username":"other_shop","password":"example","name":"其他店","authorized_app_codes":["live","matrix"]}))
    foreign = login("other_shop","example")
    other_agent, window = login("agent_oem"),login("window_oem")
    path = API+"/agent/merchants/"+str(shop["id"])
    assert client.patch(path,headers=other_agent,json={"name":"修改"}).status_code == 403
    assert client.post(path+"/credits/adjust", headers=idem(other_agent),
                       json={"delta_points":"10","reason":"越权"}).status_code == 403
    scene = ok(client.get(API+"/merchant/live/scenes", headers=window))["items"][0]
    assert client.get(API+"/merchant/live/scenes?id="+str(scene["id"]),headers=foreign).status_code == 404
    asset = ok(client.get(API+"/merchant/assets",headers=window))["items"][0]
    assert client.delete(API+f"/merchant/assets/{asset['id']}",headers=foreign).status_code == 404
    result = ok(client.post(API+"/merchant/live/config/ai-polish",headers=idem(window),json={"raw_text":"门窗店"}))
    assert client.get(API+"/merchant/tasks/"+result["task_id"],headers=foreign).status_code == 404
    assert ok(client.get(API+"/agent/ledgers/merchants",headers=owner))["total"] == 0


def test_concurrent_storage_quota_and_rollback(client, login):
    admin, h = login("admin"), login("coffee_direct")
    ok(client.patch(API+"/admin/merchants/1",headers=admin,json={"storage_limit_mb":1}))
    path = API+"/merchant/assets"
    used = ok(client.get(API+"/merchant/workspace", headers=h))["storage_used_bytes"]
    logs = ok(client.get(path+"/storage-logs", headers=h))["total"]

    def push(i):
        return client.post(path+"/upload", headers=h, files={"file":(f"{i}.png",bytes(600000),"image/png")}).json()
    with ThreadPoolExecutor(max_workers=3) as pool:
        results = list(pool.map(push, range(3)))
    assert sorted(x["code"] for x in results) == [0,20004,20004]
    workspace = ok(client.get(API+"/merchant/workspace", headers=h))
    assert workspace["storage_used_bytes"] == used + 600000 and workspace["storage_reserved_bytes"] == 0
    assert ok(client.get(path+"/storage-logs",headers=h))["total"] == logs + 2


def test_oss_credentials_never_return_and_failed_delete_preserves_asset(client, login, monkeypatch, caplog):
    admin, h = login("admin"),login("coffee_direct")
    config = {"oss_bucket":"demo", "oss_endpoint":"oss-cn-beijing.aliyuncs.com",
              "oss_access_key_id":"test-key-id","oss_access_key_secret":"test-secret-value",
              "bailian_api_key":"test-api-value"}
    path = API+"/admin/apps/matrix"
    for patch in (config, {"oss_access_key_secret":"", "bailian_api_key":" "}):
        r = client.patch(path,headers=admin,json={"service_config":patch})
        assert ok(r)["service_config"]["key_configured"]
        for text in ("test-secret-value","test-api-value","test-key-id"):
            assert text not in r.text
    with core.transaction() as db:
        cfg = db.get(core.App, "matrix").service_config
        assert cfg["oss_access_key_secret"] == config["oss_access_key_secret"]
        assert cfg["api_key"] == config["bailian_api_key"]

    uploads = []
    async def put(key, content, kind, options):
        uploads.append(key)
        return "https://example.invalid/" + key

    async def reject(*args):
        return False

    monkeypatch.setattr(oss_storage, "upload_bytes", put)
    monkeypatch.setattr(oss_storage, "delete_object", reject)
    monkeypatch.setenv("LAIKE_OFFLINE","0")
    base = API+"/merchant/assets"
    asset = ok(client.post(base+"/upload", headers=h, files={"file":("sample.wav",b"test","audio/wav")}))
    assert uploads and asset["storage"] == "oss"
    assert client.delete(base+f"/{asset['id']}",headers=h).json()["code"] == 40001
    assert client.get(asset["url"]).content == b"test"
    assert "test-secret-value" not in caplog.text


def test_sensitive_query_strings_are_redacted(client, caplog):
    caplog.set_level(logging.INFO)
    logger = logging.getLogger("httpx")
    logger.info("HTTP Request: GET %s", "https://example.invalid/video?token=test-only-private&Signature=test-oss")
    assert "test-only-private" not in caplog.text and "test-oss" not in caplog.text


def test_signed_preview_owner_expiry_and_scene_revocation(client, login, monkeypatch):
    from app import media_access

    admin, owner = login("admin"), login("window_oem")
    scene = ok(client.get(API+"/merchant/live/scenes", headers=owner))["items"][0]
    device = ok(client.post(API+"/device/live/pair", json={
        "scene_id":scene["id"], "pair_code":scene["pair_code"]}))
    device_auth = {"Authorization": "Bearer " + device["device_token"]}
    package = ok(client.get(device["bundle_url"], headers=device_auth))
    url = package["script_groups"][0]["clips"][0]["audio_url"]
    path = url.split("?")[0]
    assert client.get(path).status_code == 403
    assert client.get(url, headers=device_auth).content.startswith(b"RIFF")
    assert client.get(path, headers=owner).content.startswith(b"RIFF")
    assert client.get(url.replace("sig=", "sig=0")).status_code == 403
    with monkeypatch.context() as context:
        context.setattr(media_access, "time", type("Clock", (), {"time": lambda: 9999999999}))
        assert client.get(url).status_code == 403
    ok(client.patch(API+"/admin/merchants/2", headers=admin, json={"authorized_app_codes":["matrix"]}))
    assert client.get(url).json()["code"] == 20001


def test_logs_hide_credential_fields_and_keep_access_formatter(client, caplog):
    caplog.set_level(logging.INFO)
    logging.getLogger("laike").info('{"password":"not-a-password","oss_access_key_secret":"not-a-secret"}')
    logging.getLogger("uvicorn.access").info('%s - "%s %s HTTP/%s" %d', "client", "GET",
                                               "/socket?token=demo-token", "1.1", 200)
    assert all(x not in caplog.text for x in ("not-a-password", "not-a-secret", "demo-token"))
    assert "HTTP/1.1" in caplog.text


def test_blank_password_preserves_significant_whitespace(client, login):
    admin = login("admin")
    password = "  secret with spaces  "
    url = API+"/admin/merchants/1"
    for new_value in (password, "    "):
        ok(client.patch(url, headers=admin, json={"password": new_value}))
    assert login("coffee_direct", password)
    assert client.post(API+"/auth/login", json={
        "username":"coffee_direct", "password":password.strip()}).json()["code"] == 10001
