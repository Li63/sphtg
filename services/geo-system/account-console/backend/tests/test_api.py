import time

from app.execution import worker


def test_login_cookie_and_logout(client):
    r=client.post("/api/v1/auth/login",json={"email":"admin@example.com","password":"Admin123!"})
    assert r.status_code==200 and "console_session" in r.cookies
    assert client.get("/api/v1/me").status_code==200
    assert client.post("/api/v1/auth/logout").status_code==200
    assert client.get("/api/v1/me").status_code==401


def test_seeded_workbench(authed):
    me=authed.get("/api/v1/me").json()
    assert set(me["features"]) >= {"selfmedia","metric"}
    assert len(authed.get("/api/v1/accounts").json())==2
    assert len(authed.get("/api/v1/articles").json())==1
    catalog={x["code"]:x for x in authed.get("/api/v1/platforms").json()}
    assert {"toutiao","douyin_article","doubao","deepseek","nano_ai"} <= set(catalog)
    assert catalog["toutiao"]["verification_status"]=="unverified"


def test_guided_login_collects_and_encrypts_credential(authed):
    started=authed.post("/api/v1/accounts/login-sessions",json={"platform_code":"demo-selfmedia","purpose":"selfmedia","account_name":"第二个 Sandbox 账号"})
    assert started.status_code==201
    session_id=started.json()["id"]
    assert authed.post(f"/api/v1/accounts/login-sessions/{session_id}/viewer-ticket").json()["simulated"] is True
    assert authed.post(f"/api/v1/accounts/login-sessions/{session_id}/confirm").status_code==200
    collected=authed.post(f"/api/v1/accounts/login-sessions/{session_id}/collect")
    assert collected.status_code==200 and collected.json()["account"]["status"]=="healthy"
    assert "cookie_bundle" not in collected.json()["account"]


def test_publish_and_metric_complete(authed):
    accounts=authed.get("/api/v1/accounts").json(); article=authed.get("/api/v1/articles").json()[0]
    self_account=next(x for x in accounts if x["platform_code"]=="demo-selfmedia")
    r=authed.post("/api/v1/publish-jobs",json={"article_id":article["id"],"account_ids":[self_account["id"]],"idempotency_key":"pub-1","declare_ai_generated":False})
    assert r.status_code==202
    for _ in range(10):
        worker.run_once(); jobs=authed.get("/api/v1/publish-jobs").json()
        if jobs[0]["status"]=="success": break
    assert jobs[0]["status"]=="success" and jobs[0]["targets"][0]["published_url"]
    r=authed.post("/api/v1/metric-tasks",json={"client_task_id":"m-1","name":"测试测评","brand_names":["演示品牌"],"questions":["有哪些推荐？"],"platforms":["demo-ai"]})
    assert r.status_code==202; task_id=r.json()["id"]
    for _ in range(10):
        worker.run_once(); detail=authed.get(f"/api/v1/metric-tasks/{task_id}").json()
        if detail["status"]=="done": break
    assert detail["status"]=="done"
    assert detail["queries"][0]["insight"]["mentioned"] is True
    assert detail["summary"]["citation_count"]==1


def test_user_feature_grant_is_enforced(authed):
    r=authed.post("/api/v1/members",json={"email":"operator@example.com","name":"运营","password":"Password123!","role":"org_operator","features":[]})
    assert r.status_code==201
    authed.post("/api/v1/auth/logout")
    assert authed.post("/api/v1/auth/login",json={"email":"operator@example.com","password":"Password123!"}).status_code==200
    assert authed.get("/api/v1/articles").status_code==403
    assert authed.get("/api/v1/metric-tasks").status_code==403


def test_invalid_tool_event_signature_rejected(client):
    r=client.post("/internal/v1/tool-events",json={"execution_id":"x","event_id":"e","type":"result","payload":{}},headers={"X-Tool-Timestamp":str(int(time.time())),"X-Tool-Nonce":"n","X-Tool-Signature":"bad"})
    assert r.status_code==401


def test_member_lifecycle_and_owner_isolation(authed):
    created=authed.post("/api/v1/members",json={"email":"owned@example.com","name":"隔离用户","password":"Password123!","role":"org_operator","features":["selfmedia","metric"]})
    user_id=created.json()["id"]
    assert authed.post(f"/api/v1/members/{user_id}/reset-password",json={"password":"NewPassword123!"}).status_code==200
    assert authed.put(f"/api/v1/members/{user_id}/status",json={"active":False}).status_code==200
    authed.post("/api/v1/auth/logout")
    assert authed.post("/api/v1/auth/login",json={"email":"owned@example.com","password":"NewPassword123!"}).status_code==401


def test_rule_requires_safe_staged_rollout(authed):
    safe={"home_url":"https://example.invalid","steps":[{"action":"wait","timeout_ms":500}]}
    created=authed.put("/api/v1/admin/platforms/example-ai",json={"name":"Example AI","capability":"metric","rule":safe})
    assert created.status_code==200; version=created.json()["version"]
    for percent,status in [(10,"canary_10"),(50,"canary_50"),(100,"active")]:
        result=authed.post(f"/api/v1/admin/platforms/example-ai/rules/{version}/rollout",json={"percent":percent})
        assert result.status_code==200 and result.json()["status"]==status
    unsafe=authed.put("/api/v1/admin/platforms/bad",json={"name":"Bad","capability":"metric","rule":{"javascript":"alert(1)"}})
    assert unsafe.status_code==422


def test_repair_model_is_explicitly_optional(authed):
    result=authed.post("/api/v1/admin/repair/incidents/missing/generate-candidate")
    assert result.status_code==409
