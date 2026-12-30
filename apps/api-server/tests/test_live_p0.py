"""Real API calls against an isolated seeded DB. No cloud credentials or device needed."""
from concurrent.futures import ThreadPoolExecutor
from decimal import Decimal
from io import BytesIO
from urllib.parse import parse_qs, urlsplit
import wave

import pytest
from starlette.websockets import WebSocketDisconnect

M = "/api/v1/merchant/live"
D = "/api/v1/device/live"
Q = "星期六能来量窗吗"


def ok(response):
    assert response.status_code in (200, 201), response.text
    body = response.json()
    assert body["code"] == 0 and body["request_id"], body
    return body["data"]


def items(client, headers, endpoint):
    return ok(client.get(f"{M}/{endpoint}", headers=headers))["items"]


@pytest.fixture
def shop(client, login):
    headers = login("window_oem")
    return headers, items(client, headers, "scenes")[0]


def media_identity(data):
    """Signatures may be refreshed at an hour boundary. Compare the persisted object identity."""
    return {**data, "audio_url": urlsplit(data["audio_url"]).path}


def pair(client, scene):
    data = ok(client.post(f"{D}/pair", json={"scene_id": scene["id"], "pair_code": scene["pair_code"]}))
    return {"Authorization": "Bearer " + data["device_token"]}


def ask(client, shop, text, key=None):
    headers, scene = shop
    if key:
        headers = {**headers, "X-Idempotency-Key": key}
    return ok(client.post(f"{M}/test-reply", headers=headers,
                          json={"scene_id": scene["id"], "comment_text": text}))


def update(client, headers, resource, **fields):
    return ok(client.put(f"{M}/{resource}", json=fields, headers=headers))


def wav(seconds):
    buf = BytesIO()
    with wave.open(buf, "wb") as w:
        w.setparams((1, 2, 16000, 0, "NONE", "not compressed"))
        w.writeframes(b"\0\0" * (16000 * seconds))
    return buf.getvalue()


def test_01_loop_bundle_and_pairing(client, shop, login):
    h, scene = shop
    sid = scene["id"]
    path = f"{D}/scenes/{sid}/bundle"
    assert client.get(path, headers=h).status_code == 401
    assert client.post(f"{D}/pair", json={"scene_id": sid, "pair_code": "bad-code"}).status_code == 401
    device = pair(client, scene)
    assert client.post(f"{D}/pair", json={"scene_id": sid, "pair_code": scene["pair_code"]}).status_code == 401
    bundle = ok(client.get(path, headers=device))
    assert bundle["group_interval_sec"] == 0 and bundle["play_mode"] == "sequential"
    assert bundle["script_groups"][0]["play_mode"] == "sequential"
    clip = bundle["script_groups"][0]["clips"][0]
    assert clip["duration_ms"] > 0 and client.get(clip["audio_url"]).content[:4] == b"RIFF"
    assert parse_qs(urlsplit(clip["audio_url"]).query)["scene"] == [str(sid)]
    assert client.get(media_identity(clip)["audio_url"]).status_code in (401, 403)
    assert client.get(clip["audio_url"], headers=device).content[:4] == b"RIFF"
    assert bundle["products"][0]["audio_group"]["clips"] and bundle["keyword_groups"]
    assert "pair_code" not in bundle and "store_knowledge" not in bundle
    update(client, h, "scenes", id=sid, play_mode="random")
    assert ok(client.get(path, headers=device))["play_mode"] == "random"
    copy = ok(client.post(f"{M}/scenes/{sid}/copy", headers=h))
    assert copy["id"] != sid and copy["pair_code"] != scene["pair_code"]
    assert client.get(f"{D}/scenes/{copy['id']}/bundle", headers=device).status_code in (401, 403, 404)
    assert client.post(f"{M}/scenes/{sid}/copy", headers=login("coffee_direct")).status_code in (403, 404)
    update(client, h, "scenes", id=sid, enabled=False)
    assert client.get(path, headers=device).json()["code"] != 0
    assert client.get(clip["audio_url"]).status_code in (401, 403, 404)


def test_02_avoid_keyword_priority_and_tenant_scope(client, shop, login):
    h, scene = shop
    hit = ask(client, shop, "地址在哪里")
    assert hit["status"] == "keyword_hit" and hit["matched_rule"]["match_type"] == "contains"
    assert "路" in hit["reply_text"] and hit["used_llm"] is False and hit["billed_points"] == "0.00"
    rule = ok(client.post(f"{M}/keyword-groups", headers=h, json={
        "name": "优先回复", "keywords": ["地址在哪里"], "match_type": "exact",
        "priority": 999, "replies": ["去展厅前请先预约"]}))
    update(client, h, "scenes", id=scene["id"], keyword_group_ids=scene["keyword_group_ids"] + [rule["id"]])
    assert ask(client, shop, "地址在哪里")["reply_text"] == "去展厅前请先预约"
    assert ask(client, shop, "地址在哪里呢")["reply_text"] == hit["reply_text"]
    update(client, h, "config", avoid_keywords=["地址在哪里"], avoid_match_type="exact")
    assert ask(client, shop, "地址在哪里")["status"] == "blocked"
    assert ask(client, shop, "地址在哪里呢")["status"] == "keyword_hit"
    other = login("coffee_direct")
    assert client.post(f"{M}/test-reply", headers=other,
                       json={"scene_id": scene["id"], "comment_text": "地址在哪里"}).status_code in (403, 404)
    assert not items(client, other, "reply-library")
    assert not items(client, h, "ai-usage")


def test_03_ai_reuse_accounting_and_config_invalidation(client, shop):
    h, scene = shop
    first = ask(client, shop, Q, "rehearsal-1")
    assert first["status"] == "ai_generated" and first["used_llm"]
    assert "周六" in first["reply_text"] and Decimal(first["billed_points"]) > 0
    assert ask(client, shop, Q, "rehearsal-1") == first
    again = ask(client, shop, Q + "？")
    assert again["status"] == "cache_hit" and again["cache_hit"] and not again["used_llm"]
    assert again["billed_points"] == "0.00"
    library = items(client, h, f"reply-library?scene_id={scene['id']}")
    assert len(library) == 1 and library[0]["call_count"] == 2 and library[0]["reuse_count"] == 1
    usage = items(client, h, "ai-usage")
    assert len(usage) == 1 and usage[0]["usage_type"] == "comment_qa"
    assert usage[0]["billed_points"] == first["billed_points"]
    task = ok(client.get(f"/api/v1/merchant/tasks/{first['task_id']}", headers=h))
    assert task["charged_points"] == first["billed_points"]
    update(client, h, "config", store_knowledge="新展厅只展示样窗。")
    assert ask(client, shop, Q)["status"] == "fallback"


def test_04_ai_disabled_at_either_level(client, shop):
    h, scene = shop
    update(client, h, "scenes", id=scene["id"], ai_reply_enabled=False)
    assert ask(client, shop, Q)["status"] == "ignored"
    assert ask(client, shop, "地址在哪里")["status"] == "keyword_hit"
    update(client, h, "scenes", id=scene["id"], ai_reply_enabled=True)
    update(client, h, "config", ai_reply_enabled=False)
    assert ask(client, shop, Q)["status"] == "ignored"
    assert not items(client, h, "ai-usage")


@pytest.mark.parametrize("question", ["我家三扇窗装完多少钱", "明天下午三点一定能上门吗", "下周日可以过来量尺吗"])
def test_05_unsupported_prices_and_appointments(client, shop, question):
    cfg = ok(client.get(f"{M}/config", headers=shop[0]))
    reply = ask(client, shop, question)
    assert reply["status"] == "fallback" and reply["reply_text"] == cfg["fallback_reply"]
    assert not reply["used_llm"] and reply["billed_points"] == "0.00"


@pytest.mark.parametrize("mode", ["natural_pause", "after_clip", "immediate"])
def test_06_websocket_queue_replay_and_remote_control(client, shop, mode):
    h, scene = shop
    sid = scene["id"]
    device = pair(client, scene)
    url = f"/ws/device/live/{sid}?token={device['Authorization'].split()[1]}"
    with pytest.raises(WebSocketDisconnect):
        with client.websocket_connect(f"/ws/device/live/{sid}?token=invalid"):
            pass
    with client.websocket_connect(url) as ws:
        update(client, h, "scenes", id=sid, interrupt_mode=mode)
        assert ws.receive_json()["type"] == "CONFIG_UPDATED"
        ws.send_json({"type": "HEARTBEAT"})
        assert ws.receive_json()["type"] == "HEARTBEAT"
        ws.send_json({"type": "PLAYBACK_STATE", "state": "playing", "current_clip_id": 1})
        ws.send_json({"type": "COMMENT_IN", "content": "地址在哪里", "nickname": "甲", "ts": 1})
        ws.send_json({"type": "COMMENT_IN", "content": Q, "nickname": "乙", "ts": 2})
        first = ws.receive_json()
        assert first["type"] == "REPLY_READY"
        reply = first["data"]
        assert reply["kind"] == "keyword_reply" and reply["interrupt_mode"] == mode and reply["priority"] == 1
        assert parse_qs(urlsplit(reply["audio_url"]).query)["scene"] == [str(sid)]
        assert client.get(reply["audio_url"]).content[:4] == b"RIFF"
        ws.send_json({"type": "PLAYBACK_STATE", "state": "ended", "current_clip_id": reply["task_id"]})
        second = ws.receive_json()["data"]
        assert second["kind"] == "ai_reply" and second["text"] and second["task_id"] != reply["task_id"]
        ws.send_json({"type": "PLAYBACK_STATE", "state": "ended", "current_clip_id": second["task_id"]})
        assert ws.receive_json()["data"]["action"] == "resume"
        hook = f"{M}/scenes/{sid}/webhook/event"
        for action in ("pause", "resume", "next", "stop"):
            ok(client.post(hook, headers=h, json={"type": "REMOTE_CONTROL", "action": action}))
            assert ws.receive_json()["data"]["action"] == action
    assert "绿幕" in client.get("/overlay").text


def test_07_distinct_usage_types_and_clone_isolation(client, shop, login, idem):
    h, scene = shop
    source = {"store_knowledge": "静界门窗展厅，周六可预约量尺。"}
    assert client.post(f"{M}/config/ai-polish", headers=h, json=source).json()["code"] != 0
    polished = ok(client.post(f"{M}/config/ai-polish", headers=idem(h), json=source))
    assert all(k in polished["store_knowledge"] for k in ("门店名称", "门店地址", "营业时间", "主营业务",
                                                             "价格说明", "活动规则", "预约/售后说明"))
    sample = {"file": ("voice.wav", wav(3), "audio/wav")}
    voice = ok(client.post(f"{M}/voices/clone", headers=idem(h), files=sample, data={"name": "授权样音"}))
    assert voice["voice_spec"].startswith("cloned:")
    other = login("coffee_direct")
    assert voice["voice_spec"] not in [v["voice_spec"] for v in items(client, other, "voices")]
    assert client.put(f"{M}/config", headers=other, json={"voice_spec": voice["voice_spec"]}).status_code in (403, 404)
    bad = client.post(f"{M}/voices/clone", headers=idem(h), files={"file": ("short.wav", wav(1), "audio/wav")})
    assert bad.json()["code"] == 40001
    ok(client.post(f"{M}/audio-clips", headers=idem(h),
                   json={"clip_type": "reply", "text": "欢迎来到展厅", "voice_spec": voice["voice_spec"]}))
    ask(client, shop, Q)
    logs = items(client, h, "ai-usage")
    assert len(logs) == 4 and {u["usage_type"] for u in logs} == {"script_gen", "comment_qa", "tts", "voice_clone"}
    assert all(Decimal(u["billed_points"]) > 0 and u["model_code"] and u["task_id"] for u in logs)
    assert len(ok(client.get(f"{M}/overview?range=30d", headers=h))["trend"]) == 30


def test_scene_and_group_invariants_and_asset_references(client, shop, login):
    h, scene = shop
    invalid = {"name": "无话术", "platform_type": "douyin_normal", "enabled": False}
    assert client.post(f"{M}/scenes", json=invalid, headers=h).json()["code"] == 40001
    invalid["script_group_ids"] = scene["script_group_ids"]
    assert client.post(f"{M}/scenes", json=invalid, headers=login("coffee_direct")).status_code in (403, 404)
    for patch in ({"group_interval_sec": -1}, {"interrupt_mode": "invalid"}, {"platform_type": "unknown"}):
        assert client.post(f"{M}/scenes", json={**invalid, **patch}, headers=h).json()["code"] == 40001
    for keywords in [["门"] * 21, ["窗" * 31], ["   "]]:
        assert client.post(f"{M}/keyword-groups", headers=h, json={
            "name": "超限", "keywords": keywords, "replies": ["答复"]}).json()["code"] == 40001
    clip = ok(client.post(f"{M}/audio-clips", headers=h, data={"name": "上传", "clip_type": "reply"},
                          files={"file": ("sample.wav", wav(1), "audio/wav")}))
    assert client.post(f"{M}/audio-groups", headers=h, json={
        "name": "混合类型", "clip_type": "loop", "clip_ids": [clip["id"]]}).json()["code"] == 40001
    assert client.delete(f"/api/v1/merchant/assets/{clip['asset_id']}", headers=h).json()["code"] != 0
    ok(client.delete(f"{M}/audio-clips?id={clip['id']}", headers=h))
    ok(client.delete(f"/api/v1/merchant/assets/{clip['asset_id']}", headers=h))
    assert client.delete(f"{M}/audio-groups?id={scene['script_group_ids'][0]}", headers=h).json()["code"] != 0


def test_concurrent_device_comment_replay_and_voice_cache(client, shop, idem):
    h, scene = shop
    device = pair(client, scene)
    headers = idem(device)
    url = f"{D}/scenes/{scene['id']}/comment"
    payload = {"content": Q, "nickname": "游客", "ts": 123}
    with ThreadPoolExecutor(max_workers=3) as executor:
        answers = list(executor.map(lambda _: ok(client.post(url, headers=headers, json=payload)), range(3)))
    assert media_identity(answers[0]) == media_identity(answers[1]) == media_identity(answers[2])
    again = ok(client.post(url, headers=device, json={**payload, "ts": 124}))
    assert again["cache_hit"] and again["billed_points"] == "0.00"
    assert len(items(client, h, "ai-usage")) == 2
    update(client, h, "config", voice_spec="builtin:Ethan")
    other = ok(client.post(url, headers=device, json={**payload, "ts": 125}))
    assert media_identity(other)["audio_url"] != media_identity(again)["audio_url"]
    assert Decimal(other["billed_points"]) > 0
    assert len(items(client, h, "ai-usage?usage_type=tts")) == 2


def test_portal_payloads_and_one_time_pairing(client, shop, login, idem):
    h, scene = shop
    sid = scene["id"]
    request = {"scene_id": sid, "device_name": "展厅安卓播音机"}
    assert client.post(f"{D}/pair", json=request).json()["code"] == 10001
    assert client.post(f"{D}/pair", headers=login("coffee_direct"), json=request).status_code in (403, 404)
    bound = ok(client.post(f"{D}/pair", headers=h, json=request))
    assert bound["device_token"] and bound["bundle_url"] and bound["ws_url"]
    assert ask(client, shop, "加微信返现")["status"] == "blocked"
    copied = ok(client.post(f"{M}/scenes/{sid}/copy", headers=h))
    target = f"{M}/scenes/{copied['id']}"
    assert ok(client.put(target, headers=h, json={"name": "二店"}))["name"] == "二店"
    ok(client.delete(target, headers=h))
    data = ok(client.post(f"{M}/config/ai-polish", headers=idem(h), json={"raw_text": "周六可预约量尺"}))
    assert "周六" in data["polished_text"] and data["charged_points"] == data["billed_points"]
    mock = ok(client.post(f"{M}/voices/clone", headers=idem(h), json={"name": "演示音色"}))
    assert mock["is_mock"] and mock["voice_spec"].startswith("cloned:")
    assert all(row["display_name"] and row["voice_type"] for row in items(client, h, "voices"))
    assert items(client, h, "ai-usage")[0]["charged_points"]
    ask(client, shop, Q)
    ask(client, shop, Q)
    overview = ok(client.get(f"{M}/overview", headers=h))
    assert overview["reuse_hits"] == 1 and overview["total_calls"] == 3


def test_live_provider_failure_refunds_once(client, shop, monkeypatch, idem):
    from app.providers import MockLive
    h = shop[0]
    def unavailable(self, text, voice):
        raise RuntimeError("sensitive-upstream-debug-detail")
    monkeypatch.setattr(MockLive, "tts", unavailable)
    key = idem(h)
    responses = [client.post(f"{M}/audio-clips", headers=key, json={"clip_type": "loop", "text": "失败重试"})
                 for _ in range(2)]
    assert all("sensitive" not in r.text and r.json()["code"] == 40001 for r in responses)
    logs = items(client, h, "ai-usage")
    assert len(logs) == 1 and logs[0]["status"] == "failed"
    task = ok(client.get("/api/v1/merchant/tasks/" + logs[0]["task_id"], headers=h))
    assert task["charged_points"] == task["refunded_points"] and task["net_points"] == "0.00"


def test_polished_and_generated_answers_resist_invented_commitments(client, shop, monkeypatch):
    from app.providers import MockLive
    monkeypatch.setattr(MockLive, "answer", lambda *args: "保证明天九点上门，总价 6666 元。")
    result = ask(client, shop, "你们做什么业务")
    assert result["status"] == "fallback" and "6666" not in result["reply_text"]
    assert not items(client, shop[0], "reply-library")


def test_pairing_code_is_private_during_impersonation(client, shop, login):
    _, scene = shop
    admin = login("admin")
    me = ok(client.get("/api/v1/auth/me", headers=shop[0]))
    token = ok(client.post("/api/v1/auth/impersonate", headers=admin, json={
        "target_type": "merchant", "target_id": me["merchant_id"], "reason": "直播只读排查"}))
    operator = {"Authorization": "Bearer " + token["access_token"]}
    assert "pair_code" not in items(client, operator, "scenes")[0]
    assert client.post(f"{D}/pair", headers=operator, json={"scene_id": scene["id"]}).json()["code"] == 10003


def test_device_key_without_timestamp_replays_and_rejects_conflicts(client, shop, idem):
    h, scene = shop
    device = pair(client, scene)
    url = f"{D}/scenes/{scene['id']}/comment"
    key = idem(device)
    first = ok(client.post(url, headers=key, json={"content": Q}))
    assert media_identity(ok(client.post(url, headers=key, json={"content": Q}))) == media_identity(first)
    assert client.post(url, headers=key, json={"content": "地址在哪里"}).json()["code"] == 40009
    assert len(items(client, h, "ai-usage")) == 2
    assert items(client, h, "reply-library")[0]["call_count"] == 1


def test_device_webhook_credentials_and_overlay(client, shop):
    h, scene = shop
    sid = scene["id"]
    device = pair(client, scene)
    token = device["Authorization"].split()[1]
    webhook = f"{M}/scenes/{sid}/webhook/event"
    body = {"type": "comment", "nickname": "客户", "content": "地址在哪里"}
    assert client.post(webhook, json=body).status_code == 401
    headers = {"X-Webhook-Token": token}
    assert client.post(webhook, headers=headers, json={"type": "REMOTE_CONTROL", "action": "stop"}).status_code == 403
    with client.websocket_connect(f"/ws/device/live/{sid}?token={token}&overlay=true") as observer:
        out = ok(client.post(webhook, headers=headers, json=body))
        event = observer.receive_json()
        assert event["type"] == "playback_start" and event["data"]["text"] == out["reply_text"]
        observer.send_json({"type": "COMMENT_IN", "content": "非法提问"})
        assert observer.receive_json()["type"] == "ERROR"
    assert len(items(client, h, "ai-usage")) == 1
    assert "/ws/device/live/" in client.get("/overlay?layout=vertical&bg=green").text


def test_disabled_device_and_app_grant_checked_on_every_event(client, shop):
    from app.core import Merchant, transaction
    h, scene = shop
    mid = ok(client.get("/api/v1/auth/me", headers=h))["merchant_id"]
    device = pair(client, scene)
    sid = scene["id"]
    with client.websocket_connect(f"/ws/device/live/{sid}?token={device['Authorization'].split()[1]}") as ws:
        with transaction() as db:
            db.get(Merchant, mid).grant(["matrix"])
        ws.send_json({"type": "COMMENT_IN", "content": Q})
        with pytest.raises(WebSocketDisconnect):
            ws.receive_json()
    assert client.get(f"{D}/scenes/{sid}/bundle", headers=device).json()["code"] == 20001
    assert client.get(f"{M}/scenes", headers=h).json()["code"] == 20001


def test_cache_precedes_ai_switch_and_all_media_are_scene_scoped(client, shop, monkeypatch):
    from app.providers import MockLive
    h, scene = shop
    sid = scene["id"]
    copy = ok(client.post(f"{M}/scenes/{sid}/copy", headers=h))
    first_device, second_device = pair(client, scene), pair(client, copy)
    original = ok(client.post(f"{D}/scenes/{sid}/comment", headers=first_device, json={"content": Q}))
    assert original["used_llm"] and not original["audio_cache_hit"]
    update(client, h, "config", ai_reply_enabled=False)
    with monkeypatch.context() as guard:
        guard.setattr(MockLive, "answer", lambda *args: pytest.fail("AI 开关已关闭，不得调用大模型"))
        cached = ok(client.post(f"{D}/scenes/{sid}/comment", headers=first_device, json={"content": Q}))
        assert cached["status"] == "cache_hit"
        assert media_identity(cached)["audio_url"] == media_identity(original)["audio_url"]
        assert cached["billed_points"] == "0.00" and not cached["used_llm"]
        assert ask(client, (h, copy), Q)["status"] == "ignored"
        assert ask(client, shop, "新问题")["status"] == "ignored"
    update(client, h, "config", ai_reply_enabled=True)
    update(client, h, "scenes", id=sid, ai_reply_enabled=False)
    assert ask(client, shop, Q)["status"] == "cache_hit"
    other = ok(client.post(f"{D}/scenes/{copy['id']}/comment", headers=second_device, json={"content": Q}))
    assert other["used_llm"] and not other["audio_cache_hit"]
    assert media_identity(other)["audio_url"] != media_identity(original)["audio_url"]
    assert len(items(client, h, "ai-usage?usage_type=comment_qa")) == 2
    assert len(items(client, h, "ai-usage?usage_type=tts")) == 2


@pytest.mark.parametrize("observer", [False, True])
def test_revoked_passive_socket_cannot_receive_broadcast(client, shop, observer):
    from app.core import transaction
    from app.live_models import Device
    from sqlalchemy import select

    h, scene = shop
    sid = scene["id"]
    token = pair(client, scene)["Authorization"].split()[1]
    with client.websocket_connect(f"/ws/device/live/{sid}?token={token}&overlay={observer}") as ws:
        with transaction() as db:
            device = db.scalar(select(Device).filter_by(scene_id=sid))
            device.expires_at = "2000-01-01T00:00:00+08:00"
        ok(client.post(f"{M}/scenes/{sid}/webhook/event", headers=h,
                       json={"type": "REMOTE_CONTROL", "action": "pause"}))
        with pytest.raises(WebSocketDisconnect) as closed:
            ws.receive_json()
        assert closed.value.code == 4403


def test_silent_overlay_closes_without_new_events_when_grant_revoked(client, shop, monkeypatch):
    from app import live_device
    from app.core import Merchant, transaction

    monkeypatch.setattr(live_device, "WS_AUTH_CHECK_SEC", 0.05)
    h, scene = shop
    mid = ok(client.get("/api/v1/auth/me", headers=h))["merchant_id"]
    token = pair(client, scene)["Authorization"].split()[1]
    with client.websocket_connect(f"/ws/device/live/{scene['id']}?token={token}&overlay=true") as ws:
        with transaction() as db:
            db.get(Merchant, mid).grant(["matrix"])
        with pytest.raises(WebSocketDisconnect) as closed:
            ws.receive_json()
        assert closed.value.code == 4403


def test_queued_audio_not_delivered_to_revoked_player(client, shop):
    from app import live_device
    from app.core import Merchant, transaction

    h, scene = shop
    mid = ok(client.get("/api/v1/auth/me", headers=h))["merchant_id"]
    token = pair(client, scene)["Authorization"].split()[1]
    sid = scene["id"]
    with client.websocket_connect(f"/ws/device/live/{sid}?token={token}") as ws:
        live_device.broadcast((mid, sid), "REPLY_READY", {"task_id": "delayed", "text": "不可再播"}, delay=0.3)
        with transaction() as db:
            db.get(Merchant, mid).grant(["matrix"])
        with pytest.raises(WebSocketDisconnect) as closed:
            ws.receive_json()
        assert closed.value.code == 4403


@pytest.mark.parametrize("failure", ["unpriced", "insufficient"])
def test_qa_success_survives_tts_preflight_failure(client, shop, monkeypatch, failure):
    from app.billing import Spec
    from app.core import Merchant, transaction
    from app.providers import MockLive
    from sqlalchemy import select

    h, scene = shop
    mid = ok(client.get("/api/v1/auth/me", headers=h))["merchant_id"]
    device = pair(client, scene)
    route = f"{D}/scenes/{scene['id']}/comment"
    payload = {"content": Q, "ts": 901}
    with transaction() as db:
        spec = db.scalar(select(Spec).filter_by(app_code="live", service_type="tts", model_code="qwen3-tts-flash"))
        if failure == "unpriced":
            spec.status = "unpriced"
        else:
            spec.base_price_points = Decimal("900000.00")
    result = client.post(route, headers=device, json=payload).json()
    assert result["code"] == (20005 if failure == "unpriced" else 20003)
    logs = items(client, h, "ai-usage")
    assert len(logs) == 1 and logs[0]["usage_type"] == "comment_qa" and logs[0]["status"] == "success"
    assert result["data"]["qa_task_id"] == logs[0]["task_id"]
    with transaction() as db:
        spec = db.scalar(select(Spec).filter_by(app_code="live", service_type="tts", model_code="qwen3-tts-flash"))
        spec.status = "active"
        spec.base_price_points = Decimal("2.00")
        assert db.get(Merchant, mid).credit_balance == Decimal("8000.00") - Decimal(logs[0]["billed_points"])
    monkeypatch.setattr(MockLive, "answer", lambda *args: pytest.fail("重试不能再次调用已完成的问答"))
    again = ok(client.post(route, headers=device, json=payload))
    assert again["cache_hit"] and not again["used_llm"]
    assert len(items(client, h, "ai-usage")) == 2


def test_switching_provider_separates_text_and_audio_cache(client, shop, monkeypatch):
    from app import live_service

    h, scene = shop
    device = pair(client, scene)
    route = f"{D}/scenes/{scene['id']}/comment"
    initial = ok(client.post(route, headers=device, json={"content": Q}))
    calls = []

    class FakeRemote:
        def answer(self, *args):
            calls.append("answer")
            return initial["reply_text"]

        def tts(self, *args):
            calls.append("tts")
            return wav(1)

    monkeypatch.setattr(live_service, "provider", lambda db, merchant: FakeRemote())
    fresh = ok(client.post(route, headers=device, json={"content": Q}))
    assert fresh["used_llm"] and not fresh["audio_cache_hit"] and calls == ["answer", "tts"]
    assert media_identity(fresh)["audio_url"] != media_identity(initial)["audio_url"]
    cached = ok(client.post(route, headers=device, json={"content": Q}))
    assert cached["cache_hit"] and cached["audio_cache_hit"] and calls == ["answer", "tts"]
