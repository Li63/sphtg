"""#21 — inspect the public API and a separate database session while a provider is blocked."""
from concurrent.futures import ThreadPoolExecutor
from threading import Event

import pytest
from sqlalchemy import select
from sqlalchemy.orm import Session

from app import core, matrix
from app.assets import Asset
from app.billing_models import MerchantLedger, Task

BASE = "/api/v1/merchant/matrix/"
IMAGE = {"mode":"image", "prompt":"咖啡上新", "model_code":"qwen-image-2.0",
         "aspect_ratio":"1:1", "resolution":"1K"}


def data(response):
    assert response.status_code == 200, response.text
    return response.json()["data"]


def creation(client, h, endpoint):
    if endpoint == "generations":
        return IMAGE.copy()
    upload = data(client.post("/api/v1/merchant/assets/upload", headers=h,
                              files={"file": ("input.jpg", b"sample", "image/jpeg")}))
    return {"name":"新品", "aspect_ratio":"1:1",
            "clips":[{"asset_id":upload["id"], "media_type":"image", "order":1, "display_ms":1000}]}


@pytest.mark.parametrize(("endpoint", "provider"), [("generations","generate_media"), ("mashups","render")])
def test_pending_does_not_block_live_or_duplicate_production(client, login, idem, monkeypatch, endpoint, provider):
    h = login("window_oem")
    key = "slow-" + endpoint
    headers = idem(h, key)
    form = creation(client, h, endpoint)
    scene = data(client.get("/api/v1/merchant/live/scenes", headers=h))["items"][0]
    device = data(client.post("/api/v1/device/live/pair", headers=h, json={"scene_id":scene["id"]}))
    auth = {"Authorization":"Bearer " + device["device_token"]}
    package = data(client.get(device["bundle_url"], headers=auth))
    clip = package["script_groups"][0]["clips"][0]
    entered, release = Event(), Event()
    calls = []

    def block(*args):
        calls.append(1)
        entered.set()
        assert release.wait(15), "test did not release the provider"
        return b"rendered"

    def play():
        with client.websocket_connect(device["ws_url"]) as ws:
            ws.send_json({"type":"PLAYBACK_STATE","data":{"state":"playing","current_clip_id":clip["id"]}})
            ws.send_json({"type":"HEARTBEAT"})
            assert ws.receive_json()["type"] == "HEARTBEAT"
            ws.send_json({"type":"COMMENT_IN","data":{"content":"加微信","ts":11001}})
            assert ws.receive_json()["type"] == "COMMENT_RESULT"

    def submit():
        return client.post(BASE + endpoint, headers=headers, json=form)

    monkeypatch.setattr(matrix, provider, block)
    with ThreadPoolExecutor(4) as pool:
        job = pool.submit(submit)
        try:
            assert entered.wait(8)
            with Session(core.engine) as db:
                task = db.scalar(select(Task).filter_by(idempotency_key=key))
                assert task is not None and task.status == "pending"
                task_id = task.task_id
                assert db.scalar(select(MerchantLedger).filter_by(task_id=task_id)).delta_points < 0
            socket_io = pool.submit(play)
            comment = pool.submit(client.post, f"/api/v1/device/live/scenes/{scene['id']}/comment",
                                  headers=auth, json={"content":"私下交易","ts":11002})
            again = pool.submit(submit)
            assert data(comment.result(timeout=5))["status"] == "blocked"
            socket_io.result(timeout=5)
            pending = data(again.result(timeout=5))
            assert pending["status"] == "pending" and pending["task_id"] == task_id
            changed = dict(form, aspect_ratio="16:9")
            conflict = client.post(BASE + endpoint, headers=headers, json=changed).json()
            assert conflict["code"] == 40009 and conflict["data"]["task_id"] == task_id
            assert not job.done()
        finally:
            release.set()
        done = data(job.result(timeout=5))
    assert done["status"] == "completed" and done["task_id"] == task_id
    assert data(submit())["asset_id"] == done["asset_id"]
    assert calls == [1]
    with Session(core.engine) as db:
        assert len(list(db.scalars(select(MerchantLedger).filter_by(task_id=task_id)))) == 1
        assert db.get(Asset, done["asset_id"]).size_bytes == len(b"rendered")


@pytest.mark.parametrize("endpoint,provider", [("generations","generate_media"), ("mashups","render")])
def test_second_phase_failure_refunds_exactly_once(client, login, idem, monkeypatch, endpoint, provider):
    shop = login("coffee_direct")
    form = creation(client, shop, endpoint)
    h = idem(shop)
    calls = []

    def failure(*args):
        calls.append(1)
        with Session(core.engine) as db:
            assert db.scalar(select(Task.status).filter_by(idempotency_key=h["X-Idempotency-Key"])) == "pending"
        raise RuntimeError("secret-provider-body")

    monkeypatch.setattr(matrix, provider, failure)
    results = [client.post(BASE + endpoint, headers=h, json=form).json() for _ in range(2)]
    assert calls == [1] and results[0]["data"] == results[1]["data"]
    assert results[0]["code"] == results[1]["code"] == 40001 and "secret-provider-body" not in str(results)
    task_id = results[0]["data"]["task_id"]
    with Session(core.engine) as db:
        task = db.get(Task, task_id)
        assert task.status == "failed" and task.net_points == 0 and not task.outputs
        events = list(db.scalars(select(MerchantLedger).filter_by(task_id=task_id).order_by(MerchantLedger.id)))
        assert [e.scene for e in events] == ["charge","refund"]
        assert events[0].delta_points == -events[1].delta_points


@pytest.fixture
def empty_shop(client, login, idem):
    # Demo merchants now own a referenced avatar. Exercise zero quota with a truly empty tenant.
    admin = login("admin")
    account = {"username": "empty", "name": "空素材库", "password": "test-no-assets",
               "authorized_app_codes": ["matrix"]}
    mid = data(client.post("/api/v1/admin/merchants", headers=admin, json=account))["id"]
    data(client.post(f"/api/v1/admin/merchants/{mid}/credits/adjust", headers=idem(admin),
                     json={"delta_points": "10000", "reason": "测试初始余额"}))
    return mid, admin, login(account["username"], account["password"])


def test_failed_save_after_concurrent_quota_change_keeps_new_balance(client, empty_shop, idem, monkeypatch):
    mid, admin, shop = empty_shop
    h = idem(shop)
    results = []

    def changing_quota(*args):
        results.append(client.patch(f"/api/v1/admin/merchants/{mid}", headers=admin, json={"storage_limit_mb":0}))
        return b"no-room"

    monkeypatch.setattr(matrix, "generate_media", changing_quota)
    result = client.post(BASE+"generations", headers=h, json=IMAGE).json()
    assert results[0].status_code == 200
    assert result["code"] == 20004
    with Session(core.engine) as db:
        account = db.get(core.Merchant, mid)
        assert account.storage_limit_mb == 0 and account.credit_balance == 10000
        assert account.used_bytes == account.reserved_bytes == 0
        assert not db.scalar(select(Asset.id).filter_by(merchant_id=mid))
        assert db.get(Task, result["data"]["task_id"]).status == "failed"


def test_invalid_still_does_not_enter_ffmpeg_image_loop(tmp_path):
    from app.matrix_media import probe
    sample = tmp_path / "placeholder.png"
    sample.write_bytes(b"sample")
    assert "video" not in probe(sample)[0]


def test_concurrent_writes_survive_failed_job_and_cleanup(client, empty_shop, idem, monkeypatch):
    mid, admin, shop = empty_shop
    headers = idem(shop)
    captured = []

    def deposit_then_generate(*args):
        captured.append(client.post(f"/api/v1/admin/merchants/{mid}/credits/adjust", headers=idem(admin),
                                    json={"delta_points":"7.23", "reason":"并发入账"}))
        return b"file-bytes"

    def failed_settlement(*args, **kwargs):
        raise RuntimeError("settlement failed")

    monkeypatch.setattr(matrix, "generate_media", deposit_then_generate)
    monkeypatch.setattr(matrix, "finish_task", failed_settlement)
    first = client.post(BASE+"generations", headers=headers, json=IMAGE).json()
    replay = client.post(BASE+"generations", headers=headers, json=IMAGE).json()
    assert first["code"] == replay["code"] == 40001 and first["data"] == replay["data"]
    assert len(captured) == 1 and captured[0].status_code == 200
    with Session(core.engine) as db:
        assert str(db.get(core.Merchant, mid).credit_balance) == "10007.23"
        assert not db.scalar(select(Asset.id).filter_by(merchant_id=mid))
        assert db.get(Task, first["data"]["task_id"]).status == "failed"
    assert not list((core.MEDIA / str(mid)).glob("*"))
