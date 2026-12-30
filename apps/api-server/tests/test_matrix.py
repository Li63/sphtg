"""Coffee shop acceptance flows. All provider and publishing calls are offline."""
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta
from decimal import Decimal
from uuid import uuid4

import pytest

P = "/api/v1/merchant/matrix"
A = "/api/v1/merchant/assets"


def ok(response):
    result = response.json()
    assert result["code"] == 0, result
    return result["data"]


def post(client, h, path, data, key=None):
    return client.post(P + path, json=data, headers={**h, "X-Idempotency-Key": key or uuid4().hex})


def upload(client, h, name="sample.mp4", content=b"mock", mime="video/mp4"):
    return ok(client.post(A + "/upload", headers=h, files={"file": (name, content, mime)}))["id"]


def bind(client, h, group, platform):
    qr = ok(post(client, h, "/accounts/qr", {"platform": platform, "group_id": group}))
    return ok(post(client, h, "/accounts/bind-confirm", {"qr_id": qr["qr_id"]}))["id"]


@pytest.fixture
def shop(client, login):
    h = login("coffee_direct")
    group = ok(post(client, h, "/account-groups", {"name": "咖啡店账号"}))["id"]
    ids = [bind(client, h, group, platform) for platform in ("douyin", "kuaishou", "douyin")]
    stock = ok(post(client, h, "/publish-item-groups", {"name": "新品组"}))["id"]
    selection = dict(account_select_mode="group", account_group_id=group,
                     item_group_id=stock, allow_reuse=False)
    body = dict(group_id=stock, media_type="video", asset_ids=[upload(client, h)],
                platforms=["douyin", "kuaishou"], title="日晒新品", description="两地同步上架",
                hashtags=["#上新", "上新", "冰美式", "新品", "咖啡", "门店", "早晨"])
    return h, ids, selection, body


def test_publish_requires_stock_and_never_replays_pending_verify(client, shop):
    h, ids, selection, body = shop
    empty = ok(post(client, h, "/publish/preview", selection))
    assert empty["matched_count"] == 0 and len(empty["warnings"]) == 3
    assert post(client, h, "/publish-items", dict(body, title="长" * 31)).json()["code"] == 40001
    item = ok(post(client, h, "/publish-items", body))
    assert len(item["hashtags"]) == 6 and len(item["warnings"]) == 2
    assert len(item["platform_hashtags"]["douyin"]) == 5
    assert len(item["platform_hashtags"]["kuaishou"]) == 4
    assert ok(post(client, h, "/publish/preview", selection))["matched_count"] == 1
    params = dict(selection, allow_reuse=True, simulate_pending_account_id=ids[1])
    batch = ok(post(client, h, "/publish/immediate", params, "batch-1"))
    assert batch == ok(post(client, h, "/publish/immediate", params, "batch-1"))
    url = P + "/publish/records?batch_id=" + batch["batch_id"]
    records = ok(client.get(url, headers=h))["items"]
    assert sorted(r["status"] for r in records) == ["pending_verify", "success", "success"]
    pending = ok(client.get(url + "&status=pending_verify", headers=h))["items"]
    assert len(pending) == 1 and pending[0]["account_id"] == ids[1]
    assert ok(client.get(P + "/publish-items?unused_only=true", headers=h))["total"] == 0
    assert ok(post(client, h, "/publish/preview", selection))["matched_count"] == 0


def test_plan_freezes_original_contents_and_executes_each_slot_once(client, shop):
    from app.core import transaction
    from app.matrix import run_due_plans
    from app.matrix_models import PublishItem
    h, ids, selection, body = shop
    stock = [ok(post(client, h, "/publish-items", dict(body, title=f"新品{i}")))["id"] for i in range(6)]
    plan = dict(selection, name="新品首发", schedule_type="daily", time_window_start="09:00",
                time_window_end="21:00", daily_target=6, total_target=6)
    assert post(client, h, "/publish/plans", dict(plan, total_target=201)).json()["code"] == 40001
    preview = ok(post(client, h, "/publish/preview", plan))
    assert [x["account_id"] for x in preview["matches"]] == ids * 2
    result = ok(post(client, h, "/publish/plans", plan, "plan-1"))
    assert result == ok(post(client, h, "/publish/plans", plan, "plan-1"))
    assert ok(post(client, h, "/publish/preview", plan))["matched_count"] == 0
    assert client.delete(P + f"/accounts/{ids[0]}", headers=h).json()["code"] == 40001
    bind(client, h, selection["account_group_id"], "douyin")
    ok(client.patch(P + f"/accounts/{ids[0]}", json={"group_id": None, "remark": "已改"}, headers=h))
    ok(post(client, h, "/publish-items", dict(body, title="新内容")))
    with transaction() as db:
        db.get(PublishItem, stock[0]).title = "后改标题"
    saved = ok(client.get(P + "/publish/plans", headers=h))["items"][0]
    assert [m["id"] for m in saved["members_snapshot"]] == ids
    assert [m["id"] for m in saved["items_snapshot"]] == stock
    assert saved["items_snapshot"][0]["title"] == "新品0"
    times = [datetime.fromisoformat(s["scheduled_at"]) for s in saved["schedule"]]
    assert len(set(t.date() for t in times)) == 1
    assert len(set(t.utcoffset() for t in times)) == 1 and times[0].utcoffset() == timedelta(hours=8)
    with transaction() as db:
        assert run_due_plans(db, times[0] - timedelta(seconds=1)) == 0
        assert run_due_plans(db, times[0]) == 1
        assert run_due_plans(db, times[-1]) == 5
        assert run_due_plans(db, times[-1]) == 0
    records = ok(client.get(P + "/publish/records", headers=h))["items"]
    assert len(records) == 6 and {r["account_id"] for r in records} == set(ids)
    assert {r["title"] for r in records} == {f"新品{i}" for i in range(6)}
    assert ok(client.get(P + "/publish/plans", headers=h))["items"][0]["status"] == "completed"


def test_isolation_and_mutable_configuration(client, login, shop):
    from app.core import transaction
    from app.matrix_models import MatrixPolicy
    h, ids, selection, body = shop
    other = login("window_oem")
    assert post(client, other, "/publish/preview", selection).json()["code"] in (10003, 40004)
    assert post(client, other, "/publish-items", dict(body, group_id=None)).json()["code"] in (10003, 40004)
    assert client.delete(P + f"/accounts/{ids[1]}", headers=other).json()["code"] in (10003, 40004)
    with transaction() as db:
        config = db.get(MatrixPolicy, 1)
        config.max_accounts = 2
        config.hashtag_limits = {"douyin": 1, "kuaishou": 2}
    assert post(client, h, "/publish/preview", selection).json()["code"] == 40001
    assert len(ok(post(client, h, "/publish-items", body))["platform_hashtags"]["douyin"]) == 1


def creation(mode):
    if mode == "image":
        return dict(mode=mode, prompt="咖啡新品宣传图", model_code="qwen-image-2.0",
                    resolution="1K", aspect_ratio="1:1", ref_asset_ids=[])
    return dict(mode=mode, prompt="冰块落杯，咖啡注入", model_code="wan2.6-t2v",
                resolution="720P", aspect_ratio="9:16", duration_sec=5, ref_asset_ids=[])


def test_mock_generation_and_real_mashup(client, login):
    from app.core import transaction
    from app.assets import asset_path, get_asset
    from app.matrix_media import probe

    h = login("coffee_direct")
    models = ok(client.get(P + "/models", headers=h))["items"]
    assert any(m["mode"] == "video" and not m["priced"] for m in models)
    video = creation("video")
    assert post(client, h, "/generations", dict(video, model_code="wan-unpriced")).json()["code"] == 20005
    assert post(client, h, "/generations", dict(video, ref_asset_ids=[1])).json()["code"] == 40001
    assert post(client, h, "/generations", dict(video, duration_sec=-1)).json()["code"] == 40001
    gen = ok(post(client, h, "/generations", video))
    image = dict(creation("image"), conversation_id=gen["conversation_id"])
    first = ok(post(client, h, "/generations", image))
    second = ok(post(client, h, "/generations", dict(image, ref_asset_ids=[first["asset_id"]])))
    assert second["asset_id"] != first["asset_id"]
    conversation = ok(client.get(P + f"/conversations/{gen['conversation_id']}", headers=h))
    assert len(conversation["generations"]) == 3
    clips = [
        dict(media_type="video", asset_id=gen["asset_id"], start_ms=100, end_ms=1200, order=3),
        dict(media_type="video", asset_id=upload(client, h, "front.mp4"), end_ms=500, order=1),
        dict(media_type="video", asset_id=upload(client, h, "counter.mp4"), end_ms=500, order=2),
    ]
    payload = dict(name="咖啡店上新", clips=clips, aspect_ratio="9:16", output_count=1)
    cut = ok(post(client, h, "/mashups", payload, "once-only"))
    assert cut == ok(post(client, h, "/mashups", payload, "once-only"))
    assert cut["asset_id"] not in {x["asset_id"] for x in clips}
    task = ok(client.get("/api/v1/merchant/tasks/" + cut["task_id"], headers=h))
    assert Decimal(task["charged_points"]) > 0 and task["service_source"] == "platform"
    merchant_id = ok(client.get("/api/v1/auth/me", headers=h))["merchant_id"]
    with transaction() as db:
        _, length = probe(asset_path(get_asset(db, merchant_id, cut["asset_id"])))
    assert abs(length - 2100) < 150
    assert ok(client.get(P + "/mashups", headers=h))["total"] == 1


def test_concurrent_generation_does_not_charge_twice(client, login):
    h = login("coffee_direct")

    def submit(_):
        return ok(post(client, h, "/generations", creation("image"), "one-draft"))

    with ThreadPoolExecutor(3) as pool:
        results = list(pool.map(submit, range(3)))
    assert len({r["task_id"] for r in results}) == 1
    assert ok(client.get(P + "/conversations", headers=h))["total"] == 1
    changed = dict(creation("image"), prompt="另一张图")
    assert post(client, h, "/generations", changed, "one-draft").json()["code"] == 40009


def test_provider_failure_refunds_and_replay_does_not_trigger_retry(client, login, monkeypatch):
    from app import matrix
    calls = []

    def unavailable(*args, **kwargs):
        calls.append(True)
        raise RuntimeError("secret-marker")

    monkeypatch.setattr(matrix, "generate_media", unavailable)
    h = login("coffee_direct")
    failed = post(client, h, "/generations", creation("image"), "fail-key")
    again = post(client, h, "/generations", creation("image"), "fail-key")
    assert len(calls) == 1
    assert failed.json()["code"] != 0 and "secret-marker" not in failed.text
    task_id = failed.json()["data"]["task_id"]
    assert again.json()["data"]["task_id"] == task_id
    task = ok(client.get("/api/v1/merchant/tasks/" + task_id, headers=h))
    assert task["status"] == "failed" and task["net_points"] == "0.00"


def test_real_adapter_protocol_uses_mock_transport_and_isolates_credentials(tmp_path, monkeypatch):
    import httpx
    from app.matrix_provider import bailian

    def handler(request):
        if request.url.host == "sample.oss-cn-beijing.aliyuncs.com":
            assert "Authorization" not in request.headers
            return httpx.Response(200, content=b"media")
        assert request.headers["Authorization"] == "Bearer test-only"
        remote = "https://sample.oss-cn-beijing.aliyuncs.com/output"
        if request.url.path.endswith("video-synthesis"):
            assert request.headers["X-DashScope-Async"] == "enable"
            return httpx.Response(200, json={"output": {"task_id": "123"}})
        if request.url.path.endswith("/tasks/123"):
            return httpx.Response(200, json={"output": {"task_status": "SUCCEEDED", "video_url": remote}})
        assert b"data:image/png;base64," in request.content
        message = {"content": [{"image": remote}]}
        return httpx.Response(200, json={"output": {"choices": [{"message": message}]}})

    sample = tmp_path / "test.png"
    sample.write_bytes(b"sample")
    with httpx.Client(transport=httpx.MockTransport(handler)) as client:
        for mode in ("image", "video"):
            config = dict(api_key="test-only", workspace_id="demo", region="cn-beijing")
            refs = [sample] if mode == "image" else []
            assert bailian(client, config, creation(mode), refs) == b"media"


def test_portal_form_payloads_and_response_fields(client, login):
    """Exercise the Vue matrix forms, including inactive controls that remain in their payloads."""
    h = login("coffee_direct")
    models = ok(client.get(P + "/models", headers=h))["items"]
    video = next(m for m in models if m["service_type"] == "video_gen" and m["priced"])
    assert "480P" in video["resolutions"] and video["sale_price_points"] == video["unit_price"]
    sample = ok(post(client, h, "/generations", dict(creation("video"), resolution="480P")))
    image = ok(post(client, h, "/generations", dict(creation("image"), duration_sec=5)))
    assert image["charged_points"] == next(m["sale_price_points"] for m in models if m["mode"] == "image")
    conversation = ok(client.get(P + "/conversations", headers=h))["items"][0]
    assert conversation["mode"] == "image" and conversation["last_prompt"]
    assert conversation["generations"][0]["result_asset_id"] == image["asset_id"]
    clips = [dict(asset_id=r["asset_id"], media_type=r["mode"], start_ms=0, end_ms=4000,
                  display_ms=2500, order=i) for i, r in enumerate([sample, image], start=1)]
    cut = ok(post(client, h, "/mashups", dict(clips=clips, name="春季新品", output_count=1,
                                                aspect_ratio="9:16")))
    assert cut["result_asset_id"] == cut["asset_id"] and cut["result_url"] == cut["url"]
    group = ok(post(client, h, "/account-groups", {"name": "新店"}))["id"]
    form = dict(group_id=group, platform="douyin", remark="主号")
    qr = ok(post(client, h, "/accounts/qr", form))
    confirm = dict(form, qr_ticket=qr["qr_ticket"], nickname="咖啡店主号")
    account = ok(post(client, h, "/accounts/bind-confirm", confirm))
    assert account["auth_status"] == "active" and account["account_uid"]
    assert ok(post(client, h, "/accounts/bind-confirm", confirm))["id"] == account["id"]
    assert ok(post(client, h, f"/accounts/{account['id']}/check", {}))["auth_status"] == "active"
    stock = ok(post(client, h, "/publish-item-groups", {"name": "春日上新"}))["id"]
    body = dict(group_id=stock, media_type="video", asset_ids=[cut["asset_id"]], title="冰咖啡",
                platforms=["douyin"], hashtags=list("甲乙丙丁戊己"))
    assert ok(post(client, h, "/publish-items", body))["hashtag_warnings"]
    selection = dict(name="轮排", schedule_type="daily", time_window_start="09:00",
                     time_window_end="21:00", daily_target=6, total_target=18,
                     account_select_mode="group", account_group_id=group, item_group_id=stock,
                     allow_reuse=True)
    preview = ok(post(client, h, "/publish/preview", selection))
    assert len(preview["assignments"]) == 18
    assert preview["assignments"][0]["account_nickname"] == "咖啡店主号"
    batch = ok(post(client, h, "/publish/immediate", selection))
    assert len(batch["records"]) == 1 and batch["records"][0]["item_title"] == "冰咖啡"
    assert ok(client.delete(P + f"/accounts/{account['id']}", headers=h))["status"] == "unbound"
    assert ok(client.delete(P + f"/account-groups?id={group}", headers=h))["deleted"]


def test_concurrent_plans_reserve_once_and_cancel_on_revoked_grant(client, shop):
    from app.core import Merchant, now, transaction
    from app.matrix import run_due_plans

    h, ids, selection, body = shop
    ok(post(client, h, "/publish-items", body))
    mid = ok(client.get("/api/v1/auth/me", headers=h))["merchant_id"]
    run_at = now() + timedelta(hours=1)
    plan = dict(name="午间排期", account_select_mode="accounts", account_ids=ids[:1],
                item_group_id=selection["item_group_id"], schedule_type="once",
                run_at=run_at.isoformat(), daily_target=1, total_target=1, allow_reuse=False)

    def reserve(i):
        return post(client, h, "/publish/plans", plan, f"reserve-{i}").json()["code"]

    with ThreadPoolExecutor(3) as pool:
        assert sorted(pool.map(reserve, range(3))) == [0, 40001, 40001]
    assert ok(client.get(P + "/publish/plans", headers=h))["total"] == 1
    with transaction() as db:
        merchant = db.get(Merchant, mid)
        merchant.grant(["live"])
        db.flush()
        assert run_due_plans(db, run_at) == 1
        merchant.grant(["live", "matrix"])
    assert ok(client.get(P + "/publish-items?unused_only=true", headers=h))["total"] == 1
    records = ok(client.get(P + "/publish/records?status=cancelled_before_submit", headers=h))
    assert records["total"] == 1
    with transaction() as db:
        assert run_due_plans(db, run_at + timedelta(days=1)) == 0


def test_validation_fails_before_billing_and_checks_reference_tenant(client, login):
    from app.core import Merchant, transaction
    from app.billing import Task
    from sqlalchemy import func, select

    h, other = login("coffee_direct"), login("window_oem")
    mid = ok(client.get("/api/v1/auth/me", headers=h))["merchant_id"]
    image = creation("image")
    assert client.post(P + "/generations", headers=h, json=image).json()["code"] == 40001
    foreign = upload(client, other, "private.png", b"png", "image/png")
    assert post(client, h, "/generations", dict(image, ref_asset_ids=[foreign])).json()["code"] == 40004
    over_limit = dict(image, ref_asset_ids=[1, 2, 3, 4])
    assert post(client, h, "/generations", over_limit).json()["code"] == 40001
    query = select(func.count()).select_from(Task).where(Task.merchant_id == mid)
    with transaction() as db:
        before = db.scalar(query)
        merchant = db.get(Merchant, mid)
        merchant.credit_balance = Decimal("0.01")
    assert post(client, h, "/generations", image).json()["code"] == 20003
    with transaction() as db:
        merchant = db.get(Merchant, mid)
        merchant.credit_balance = Decimal("10.00")
        merchant.reserved_bytes = merchant.storage_limit_mb * 1024 * 1024 - merchant.used_bytes
    assert post(client, h, "/generations", image).json()["code"] == 20004
    with transaction() as db:
        assert db.scalar(query) == before


def test_account_qr_is_tenant_bound_and_expires(client, login):
    from app.core import now, transaction
    from app.matrix_models import Binding
    from sqlalchemy import select

    h, other = login("coffee_direct"), login("window_oem")
    qr = ok(post(client, h, "/accounts/qr", {"platform": "channels"}))
    payload = {"qr_id": qr["qr_id"]}
    assert post(client, other, "/accounts/bind-confirm", payload).json()["code"] == 40004
    assert post(client, h, "/accounts/bind-confirm", dict(payload, platform="douyin")).json()["code"] == 40001
    with transaction() as db:
        binding = db.scalar(select(Binding).filter_by(**payload))
        binding.expires_at = (now() - timedelta(seconds=1)).isoformat()
    assert post(client, h, "/accounts/bind-confirm", payload).json()["code"] == 40001
    assert ok(client.get(P + "/accounts", headers=h))["total"] == 0


@pytest.mark.parametrize("kind", ["daily", "weekdays"])
def test_restart_cancels_expired_slots_without_republishing_old_days(client, shop, kind):
    from app.core import transaction
    from app.matrix import run_due_plans

    h, _, selection, body = shop
    ok(post(client, h, "/publish-items", body))
    payload = dict(selection, allow_reuse=True, schedule_type=kind, time_window_start="09:00",
                   time_window_end="21:00", daily_target=6, total_target=18, name="恢复测试")
    if kind == "weekdays":
        payload["weekdays"] = [1, 3, 5]
    saved = ok(post(client, h, "/publish/plans", payload))
    current = datetime.fromisoformat(saved["schedule"][12]["scheduled_at"])
    end = current.replace(hour=21, minute=0, second=0, microsecond=0)
    with transaction() as db:
        assert run_due_plans(db, current) == 13
        assert run_due_plans(db, current) == 0
    query = P + "/publish/records?batch_id=" + saved["batch_id"]
    assert ok(client.get(query + "&status=success", headers=h))["total"] == 1
    with transaction() as db:
        assert run_due_plans(db, end) == 5
        assert run_due_plans(db, end + timedelta(days=1)) == 0
    cancelled = ok(client.get(query + "&status=cancelled_before_submit", headers=h))
    assert cancelled["total"] == 17 and all("时段" in r["reason"] for r in cancelled["items"])
    item = ok(client.get(P + "/publish-items", headers=h))["items"][0]
    assert item["used_count"] == 1 and item["reserved_count"] == 0


def test_subframe_mashup_rejected_before_charging(client, login):
    h = login("coffee_direct")
    video = upload(client, h)
    image = upload(client, h, "sample.png", b"mock", "image/png")
    for clip in (dict(asset_id=video, media_type="video", start_ms=100, end_ms=110),
                 dict(asset_id=image, media_type="image", display_ms=39)):
        request = dict(name="不足一帧", clips=[dict(clip, order=1)], aspect_ratio="9:16", output_count=1)
        assert post(client, h, "/mashups", request).json()["code"] == 40001
    assert ok(client.get(P + "/mashups", headers=h))["total"] == 0
    request["clips"] = [dict(asset_id=video, media_type="video", start_ms=100, end_ms=140, order=1)]
    assert ok(post(client, h, "/mashups", request))["status"] == "completed"


def test_model_list_uses_standard_pagination(client, login):
    h = login("coffee_direct")
    first = ok(client.get(P + "/models", headers=h))
    assert (first["page"], first["page_size"]) == (1, 20)
    second = ok(client.get(P + "/models?page=2&page_size=1", headers=h))
    assert second["items"] == first["items"][1:2] and second["total"] == first["total"]
    assert client.get(P + "/models?page_size=0", headers=h).json()["code"] == 40001
