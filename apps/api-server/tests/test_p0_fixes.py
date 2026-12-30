"""P0 production boundaries exercised against the isolated v1/v2 database."""
import csv
from concurrent.futures import ThreadPoolExecutor
from datetime import timedelta
from decimal import Decimal
from io import StringIO
from threading import Event
from urllib.parse import parse_qs, urlsplit

import pytest
from sqlalchemy import select, text
from starlette.websockets import WebSocketDisconnect

from app import billing, core, main, matrix
from app.live_models import Device, OverlayToken, Reply
from app.live_service import ungrounded_answer
from app.providers import MockLive

API = "/api/v1"
SHOP = API + "/merchant"
LIVE = SHOP + "/live"
MATRIX = SHOP + "/matrix"
DEVICE = API + "/device/live"


def data(response):
    assert response.status_code == 200 and response.json()["code"] == 0, response.text
    return response.json()["data"]


def denied(response):
    assert response.status_code == 403 and response.json()["code"] == 10003, response.text


def test_production_forbids_even_offline_overrides_and_old_receipts(client, login, idem, monkeypatch):
    shop = login("coffee_direct")
    task = data(client.get(SHOP + "/tasks", headers=shop))["items"][0]
    url = SHOP + "/tasks/" + task["task_id"] + "/refund-simulate"
    headers = idem(shop)
    body = {"refund_points": "1.00"}
    before = data(client.post(url, headers=headers, json=body))
    monkeypatch.setenv("LAIKE_ENV", "prod")
    monkeypatch.setenv("LAIKE_ALLOW_REFUND_SIMULATE", "1")
    for auth in (headers, shop, idem(shop)):
        denied(client.post(url, headers=auth, json=body))
    current = data(client.get(SHOP + "/tasks/" + task["task_id"], headers=shop))
    assert current["refunded_points"] == before["refunded_points"]


def test_old_task_ignores_preset_range_but_respects_explicit_posting_dates(client, login):
    shop = login("coffee_direct")
    task = data(client.get(SHOP + "/tasks", headers=shop))["items"][0]
    task_id = task["task_id"]
    day = (core.now() - timedelta(days=60)).date()
    with core.transaction() as db:
        for row in db.scalars(select(billing.MerchantLedger).filter_by(task_id=task_id)):
            posted = day + timedelta(days=int(row.scene == "refund"))
            row.created_at = posted.isoformat() + "T11:00:00+08:00"
    url = SHOP + "/finance"
    params = {"task_id": task_id}
    rows = data(client.get(url + "/ledgers", headers=shop, params=params))["items"]
    export = client.get(url + "/ledgers/export", headers=shop, params=params)
    csv_rows = list(csv.DictReader(StringIO(export.content.decode("utf-8-sig"))))
    assert len(rows) == len(csv_rows) == 2
    for period in ("today", "7d", "30d"):
        preset = dict(params, range=period)
        report = data(client.get(url + "/overview", headers=shop, params=preset))
        assert data(client.get(url + "/ledgers", headers=shop, params=preset))["items"] == rows
        assert client.get(url + "/ledgers/export", headers=shop, params=preset).content == export.content
        for field in ("charged_points", "refunded_points", "net_points"):
            assert report[field] == task[field] == csv_rows[0]["task_" + field]
        assert Decimal(report["net_points"]) == -sum(Decimal(r["delta_points"]) for r in rows)
    custom = dict(params, start_date=day.isoformat(), end_date=day.isoformat(), range="custom")
    report = data(client.get(url + "/overview", headers=shop, params=custom))
    assert report["charged_points"] == task["charged_points"] and report["refunded_points"] == "0.00"


@pytest.mark.parametrize(("closed", "claim"), [
    ("周日闭店", "星期日可以预约"), ("星期天不营业", "周天可以预约量尺"),
    ("礼拜天不可预约", "周日正常营业"), ("周日、周一不接受预约", "星期天可以上门"),
    ("周日闭店", "可以预约的日期是星期日。"), ("周日休息", "周天正常开门可预约。"),
    ("星期日不可预约", "周六可以预约，开放预约的日子包括周日。"),
    ("周日闭店", "可预约时间为周六、星期日。"),
])
def test_sunday_contradiction_falls_back_without_caching(client, login, monkeypatch, closed, claim):
    shop = login("window_oem")
    scene = data(client.get(LIVE + "/scenes", headers=shop))["items"][0]
    knowledge = "周六可以预约，" + closed + "。"
    config = data(client.put(LIVE + "/config", headers=shop, json={"store_knowledge": knowledge}))
    monkeypatch.setattr(MockLive, "answer", lambda *_: claim)
    for _ in range(2):
        result = data(client.post(LIVE + "/test-reply", headers=shop,
                                  json={"scene_id": scene["id"], "comment_text": "想了解下服务"}))
        assert result["status"] == "fallback" and result["reply_text"] == config["fallback_reply"]
        assert result["used_llm"] and not result["cache_hit"]
    assert not data(client.get(LIVE + "/reply-library", headers=shop))["total"]
    assert not ungrounded_answer("星期六可以预约。", knowledge)
    assert not ungrounded_answer("周日不营业。", knowledge)
    assert ungrounded_answer("可以预约。", knowledge, "星期日能来吗")


@pytest.mark.parametrize("answer", [
    "周日不可以预约量尺。", "不接受预约的日期是星期天。", "可以预约的日期不是星期日。",
    "周日休息，周六正常开门可预约。", "星期天闭店，可以预约的日期是周六。",
    "预约时间为周六，周日不可预约。", "星期日不营业，不能预约。"
])
def test_weekday_guard_keeps_negations_and_other_days(answer):
    assert not ungrounded_answer(answer, "周六可以预约，周日闭店。")


def test_stale_cached_contradiction_is_removed(client, login, monkeypatch):
    shop = login("window_oem")
    sid = data(client.get(LIVE + "/scenes", headers=shop))["items"][0]["id"]
    data(client.put(LIVE + "/config", headers=shop, json={"store_knowledge": "周六可预约。星期天闭店。"}))
    monkeypatch.setattr(MockLive, "answer", lambda *_: "周六可预约。")
    body = {"scene_id": sid, "comment_text": "介绍一下服务"}
    assert data(client.post(LIVE + "/test-reply", headers=shop, json=body))["status"] == "ai_generated"
    with core.transaction() as db:
        db.scalar(select(Reply).filter_by(scene_id=sid)).answer = "可以预约的日期是星期日"
    monkeypatch.setattr(MockLive, "answer", lambda *_: "星期日可以预约")
    result = data(client.post(LIVE + "/test-reply", headers=shop, json=body))
    assert result["status"] == "fallback" and not result["cache_hit"]
    assert not data(client.get(LIVE + "/reply-library", headers=shop))["total"]


def test_subtitle_token_only_observes_its_paired_scene(client, login):
    merchant = login("window_oem")
    sid = data(client.get(LIVE + "/scenes", headers=merchant))["items"][0]["id"]
    binding = data(client.post(DEVICE + "/pair", headers=merchant, json={"scene_id": sid}))
    token = binding["overlay_token"]
    assert binding["device_token"] not in binding["overlay_url"]
    assert parse_qs(urlsplit(binding["overlay_url"]).query)["token"] == [token]
    auth = {"Authorization": "Bearer " + token}
    webhook = LIVE + f"/scenes/{sid}/webhook/event"
    comment = DEVICE + f"/scenes/{sid}/comment"
    body = {"content": "地址在哪里"}
    denied(client.get(binding["bundle_url"], headers=auth))
    denied(client.get(API + "/auth/me", headers=auth))
    denied(client.post(DEVICE + "/pair", headers=auth, json={"scene_id": sid}))
    denied(client.post(comment, headers=auth, json=body))
    denied(client.post(webhook, headers={"X-Webhook-Token": token}, json=body))
    denied(client.post(API + "/customer/group-buy/orders", headers=auth, json={}))
    with pytest.raises(WebSocketDisconnect) as closed:
        with client.websocket_connect(f"/ws/device/live/{sid}?token={token}"):
            pytest.fail("字幕令牌进入了普通设备连接")
    assert closed.value.code == 4403
    with pytest.raises(WebSocketDisconnect):
        with client.websocket_connect(f"/ws/device/live/{sid + 1}?overlay=true&token={token}"):
            pytest.fail("字幕令牌进入了其他场景")
    with client.websocket_connect(f"/ws/device/live/{sid}?overlay=true&token={token}") as ws:
        ws.send_json({"type": "HEARTBEAT"})
        assert ws.receive_json()["type"] == "HEARTBEAT"
        for kind in ("COMMENT_IN", "PLAYBACK_STATE", "REMOTE_CONTROL"):
            ws.send_json({"type": kind, **body})
            msg = ws.receive_json()
            assert msg["type"] == "ERROR" and msg["data"]["code"] == 10003
        assert not data(client.get(LIVE + "/ai-usage", headers=merchant))["total"]
        device = {"Authorization": "Bearer " + binding["device_token"]}
        reply = data(client.post(comment, headers=device, json=body))
        msg = ws.receive_json()
        assert msg["type"] == "playback_start" and msg["data"]["text"] == reply["reply_text"]
        assert "audio_url" not in msg["data"]
        with core.transaction() as db:
            capability = db.scalar(select(OverlayToken))
            assert capability.scope == "overlay" and capability.token_digest != token
            db.get(Device, capability.device_id).expires_at = "2000-01-01T00:00:00+08:00"
        ws.send_json({"type": "HEARTBEAT"})
        with pytest.raises(WebSocketDisconnect) as revoked:
            ws.receive_json()
        assert revoked.value.code == 4403


def test_agent_cannot_read_prior_clips_replies_or_publications(client, login, idem):
    shop, agent, admin = map(login, ("window_oem", "agent_normal", "admin"))
    mid = data(client.get(API + "/auth/me", headers=shop))["merchant_id"]
    aid = data(client.get(API + "/auth/me", headers=agent))["agent_id"]
    sid = data(client.get(LIVE + "/scenes", headers=shop))["items"][0]["id"]

    def get(path, auth=shop):
        return data(client.get(path, headers=auth))

    def post(path, **body):
        return data(client.post(path, headers=idem(shop), json=body))

    def as_merchant(operator):
        req = {"target_type": "merchant", "target_id": mid, "reason": "核查历史归属"}
        token = data(client.post(API + "/auth/impersonate", headers=operator, json=req))["access_token"]
        return {"Authorization": "Bearer " + token}

    qr = post(MATRIX + "/accounts/qr", platform="douyin")
    account = post(MATRIX + "/accounts/bind-confirm", qr_id=qr["qr_id"])
    asset = data(client.post(SHOP + "/assets/upload", headers=shop,
                             files={"file": ("sample.mp4", b"mock", "video/mp4")}))["id"]
    run_at = core.now() + timedelta(hours=1)

    def create_history(label):
        clip = post(LIVE + "/audio-clips", name=label, clip_type="loop", text=label)
        post(LIVE + "/test-reply", scene_id=sid, comment_text="地址在哪里")
        group = post(MATRIX + "/publish-item-groups", name=label)["id"]
        post(MATRIX + "/publish-items", group_id=group, media_type="video", asset_ids=[asset],
             platforms=["douyin"], title=label)
        selection = dict(account_select_mode="accounts", account_ids=[account["id"]],
                         item_group_id=group, allow_reuse=True)
        post(MATRIX + "/publish/immediate", **selection)
        post(MATRIX + "/publish/plans", **selection, name=label, schedule_type="once",
             daily_target=1, total_target=1, run_at=run_at.isoformat())
        return clip["id"]

    paths = [LIVE + "/audio-clips", LIVE + "/reply-library", MATRIX + "/publish/records",
             MATRIX + "/publish/plans"]
    original = create_history("旧代理历史")
    data(client.patch(API + f"/admin/merchants/{mid}", headers=admin,
                      json={"agent_id": aid, "owner_type": "normal_agent"}))
    view = as_merchant(agent)
    with core.transaction() as db:
        # The schedule was frozen before the transfer, even though dispatch happens afterwards.
        assert matrix.run_due_plans(db, run_at) == 1
    for path in paths:
        assert get(path)["total"] > 0
        assert not get(path, view)["total"]
    assert client.get(paths[0], headers=view, params={"id": original}).status_code == 404
    current = create_history("新代理记录")
    for path in paths:
        visible = get(path, view)
        assert visible["total"] == 1 and "旧代理历史" not in str(visible)
        assert get(path, as_merchant(admin))["total"] == get(path)["total"] > 1
    assert get(paths[0], view)["items"][0]["id"] == current
    assert get(paths[1], view)["items"][0]["call_count"] == 1


def test_existing_v1_history_without_provenance_is_not_assigned_to_current_agent(client, login):
    shop, agent = map(login, ("window_oem", "agent_oem"))
    before = data(client.get(LIVE + "/audio-clips", headers=shop))["total"]
    assert before
    mid = data(client.get(API + "/auth/me", headers=shop))["merchant_id"]
    with core.transaction() as db:
        for table in ("live_audio_clips", "live_reply_library", "matrix_publish_plans", "matrix_publish_records"):
            # Hide the new column without dropping SQLite's table-level foreign key constraint.
            db.execute(text(f"ALTER TABLE {table} RENAME COLUMN agent_id TO unused_snapshot"))
    main.initialize()
    main.initialize()
    req = {"target_type": "merchant", "target_id": mid, "reason": "核查历史归属"}
    token = data(client.post(API + "/auth/impersonate", headers=agent, json=req))["access_token"]
    assert data(client.get(LIVE + "/audio-clips", headers=shop))["total"] == before
    assert not data(client.get(LIVE + "/audio-clips", headers={"Authorization": "Bearer " + token}))["total"]


@pytest.mark.parametrize("scan", ["initialize", "execute_plans"])
def test_timeout_refunds_precharges_once_and_cancels_pending_income(client, login, monkeypatch, scan):
    shop = login("window_oem")
    mid = data(client.get(API + "/auth/me", headers=shop))["merchant_id"]
    monkeypatch.setenv("LAIKE_PENDING_TASK_TIMEOUT_SEC", "60")
    with core.transaction() as db:
        owner = db.get(core.Merchant, mid)
        before = owner.credit_balance

        def create(app, service, age):
            spec = db.scalar(select(billing.Spec).filter_by(app_code=app, service_type=service, status="active"))
            job = billing.start_task(db, owner, spec)
            job.created_at = (core.now() - timedelta(seconds=age)).isoformat(timespec="seconds")
            return job

        stalled = [create("matrix", "image", 120), create("matrix", "mashup", 120),
                   create("group_buy", "video_compose", 120)]
        keep = [create("matrix", "image", 1), create("live", "comment_qa", 3600)]
        expected = before - sum(item.charged_points for item in keep)
    for _ in range(2):
        getattr(main, scan)()
    with core.transaction() as db:
        assert db.get(core.Merchant, mid).credit_balance == expected
        for original in stalled:
            job = db.get(billing.Task, original.task_id)
            assert job.status == "failed" and "超时" in job.failure_reason
            assert job.refunded_points == job.charged_points and job.net_points == 0
            assert db.get(billing.Settlement, job.task_id).status == "cancelled"
            rows = db.scalars(select(billing.MerchantLedger).filter_by(task_id=job.task_id, scene="refund")).all()
            assert len(rows) == 1 and rows[0].delta_points == job.charged_points
        for job in keep:
            assert db.get(billing.Task, job.task_id).status == "pending"


def test_late_worker_and_replay_preserve_timeout_receipt(client, login, idem, monkeypatch):
    shop = idem(login("coffee_direct"))
    started, release = Event(), Event()
    original = matrix.generate_media

    def delayed(*args):
        started.set()
        assert release.wait(20)
        return original(*args)

    monkeypatch.setattr(matrix, "generate_media", delayed)
    monkeypatch.delenv("LAIKE_PENDING_TASK_TIMEOUT_SEC", raising=False)
    body = {"mode": "image", "model_code": "qwen-image-2.0", "resolution": "1K",
            "aspect_ratio": "1:1", "prompt": "超时测试", "ref_asset_ids": []}

    def submit():
        return client.post(MATRIX + "/generations", headers=shop, json=body)

    with ThreadPoolExecutor(max_workers=1) as pool:
        worker = pool.submit(submit)
        try:
            assert started.wait(15)
            with core.transaction() as db:
                job = db.scalar(select(billing.Task).filter_by(idempotency_key=shop["X-Idempotency-Key"]))
                job.created_at = (core.now() - timedelta(seconds=910)).isoformat(timespec="seconds")
            main.execute_plans()
            replay = submit()
            assert replay.status_code == 400 and replay.json()["data"]["task_id"] == job.task_id
            assert "超时" in replay.json()["message"]
        finally:
            release.set()
        for result in (worker.result(timeout=20), submit()):
            assert result.status_code == replay.status_code
            assert result.json()["message"] == replay.json()["message"]
    task = data(client.get(SHOP + "/tasks/" + job.task_id, headers=shop))
    assert task["status"] == "failed" and task["net_points"] == "0.00"
    assert not task["outputs"] and len(task["ledgers"]) == 2
