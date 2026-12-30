"""Regression coverage for the joint P0 live studio review, always offline."""
import asyncio
from concurrent.futures import ThreadPoolExecutor
from decimal import Decimal
from io import BytesIO
import wave

import pytest
from sqlalchemy import select

from app import live_device
from app.billing import Spec
from app.core import transaction
from app.live_models import Reply
from app.live_studio.config import DEFAULT_VC_MODEL
from app.providers import MockLive

ROOT = "/api/v1/merchant/live"
DEVICE = "/api/v1/device/live"


def data(response):
    assert response.status_code == 200 and response.json()["code"] == 0, response.text
    return response.json()["data"]


@pytest.fixture
def shop(client, login):
    headers = login("window_oem")
    scene = data(client.get(f"{ROOT}/scenes", headers=headers))["items"][0]
    return headers, scene["id"]


def pair(client, shop):
    headers, sid = shop
    return data(client.post(f"{DEVICE}/pair", headers=headers, json={"scene_id": sid}))


def test_stop_drops_active_pending_and_delayed_replies_without_latching_pause():
    async def scenario():
        player = live_device.Player()
        player.receive("REPLY_READY", {"task_id": "a"})
        assert player.outgoing.get_nowait()["data"]["task_id"] == "a"
        player.receive("REPLY_READY", {"task_id": "b"})
        player.receive("REMOTE_CONTROL", {"action": "stop"})
        assert player.outgoing.get_nowait()["data"]["action"] == "stop"
        assert not player.active and not player.pending and not player.paused
        player.receive("REPLY_READY", {"task_id": "delayed"}, delay=10)
        assert player.delay is not None
        player.receive("REMOTE_CONTROL", {"action": "stop"})
        assert player.delay is None and not player.pending
        assert player.outgoing.get_nowait()["data"]["action"] == "stop"
        player.state(live_device.Playback(state="playing", current_clip_id=1))
        player.receive("REPLY_READY", {"task_id": "new"})
        assert player.outgoing.get_nowait()["data"]["task_id"] == "new"
        assert player.outgoing.empty()
    asyncio.run(scenario())


def test_stop_skips_a_ready_reply_still_waiting_for_socket_delivery(monkeypatch):
    class Socket:
        def __init__(self):
            self.sent = []

        async def send_json(self, message):
            self.sent.append(message)
            raise ConnectionAbortedError

    async def scenario():
        player, socket = live_device.Player(), Socket()
        player.receive("REPLY_READY", {"task_id": "old"})
        player.receive("REMOTE_CONTROL", {"action": "stop"})
        monkeypatch.setattr(live_device, "connected_merchant", lambda *_: 1)
        with pytest.raises(ConnectionAbortedError):
            await asyncio.wait_for(live_device.send_loop(socket, player, (1, 2), "token"), timeout=2)
        assert [event["type"] for event in socket.sent] == ["REMOTE_CONTROL"]
        assert socket.sent[0]["data"] == {"action": "stop"}
    asyncio.run(scenario())


@pytest.mark.parametrize("resume", ["playing", "resume"])
def test_resume_or_player_report_releases_waiting_reply(resume):
    async def scenario():
        player = live_device.Player()
        player.receive("REMOTE_CONTROL", {"action": "pause"})
        assert player.outgoing.get_nowait()["data"]["action"] == "pause"
        player.receive("REPLY_READY", {"task_id": "queued"})
        assert not player.active and player.outgoing.empty()
        if resume == "playing":
            player.state(live_device.Playback(state="playing", current_clip_id="12"))
        else:
            player.receive("REMOTE_CONTROL", {"action": "resume"})
            assert player.outgoing.get_nowait()["data"]["action"] == "resume"
        assert not player.paused and player.active == "queued"
        assert player.outgoing.get_nowait()["data"]["task_id"] == "queued"
        assert player.outgoing.empty()
    asyncio.run(scenario())


def test_pair_returns_ready_to_use_overlay_url(client, shop):
    binding = pair(client, shop)
    assert binding["overlay_token"] != binding["device_token"]
    assert binding["device_token"] not in binding["overlay_url"]
    expected = (f"/overlay?scene_id={shop[1]}&token={binding['overlay_token']}"
                "&layout=vertical&bg=green&pos=bottom&controls=1")
    assert binding["overlay_url"] == expected
    html = client.get(expected)
    assert html.status_code == 200 and "/ws/device/live/" in html.text
    assert binding["device_token"] not in html.text


@pytest.mark.parametrize("as_text", [True, False])
def test_playback_clip_id_reaches_overlay_in_both_wire_formats(client, shop, as_text, monkeypatch):
    binding = pair(client, shop)
    token = binding["device_token"]
    bundle = data(client.get(binding["bundle_url"], headers={"Authorization": "Bearer " + token}))
    clip = bundle["script_groups"][0]["clips"][0]
    sent = []
    monkeypatch.setattr(live_device, "broadcast", lambda *args: sent.append(args))
    for value in (str(clip["id"]) if as_text else clip["id"], "task_1", "99999999999999999999999"):
        live_device.ws_event(shop[1], token, {"type": "PLAYBACK_STATE", "state": "playing", "current_clip_id": value})
    assert len(sent) == 1
    key, kind, payload = sent[0]
    assert key[1] == shop[1] and kind == "playback_start" and payload["text"] == clip["text"]


def test_heartbeat_and_playback_can_read_while_a_writer_is_active(client, shop):
    token = pair(client, shop)["device_token"]
    # Keep the write transaction open until both events have returned. The executor
    # exits outside the transaction so even a regression cannot deadlock teardown.
    with ThreadPoolExecutor(max_workers=2) as pool:
        with transaction():
            heartbeat = pool.submit(live_device.ws_event, shop[1], token, {"type": "HEARTBEAT"})
            playing = pool.submit(live_device.ws_event, shop[1], token, {
                "type": "PLAYBACK_STATE", "state": "playing", "current_clip_id": "1"})
            assert heartbeat.result(timeout=2) is None
            assert playing.result(timeout=2).state == "playing"


@pytest.mark.parametrize("day", ["周日", "星期天", "礼拜一", "周三", "星期四", "礼拜天"])
def test_unsupported_weekday_promises_are_never_cached(client, shop, monkeypatch, day):
    h, sid = shop
    fallback = data(client.get(f"{ROOT}/config", headers=h))["fallback_reply"]
    monkeypatch.setattr(MockLive, "answer", lambda *_: f"{day}可以上门量尺。")
    for _ in range(2):
        reply = data(client.post(f"{ROOT}/test-reply", headers=h,
                                 json={"scene_id": sid, "comment_text": "想了解下服务"}))
        assert reply["status"] == "fallback" and reply["reply_text"] == fallback
        assert reply["used_llm"] and not reply["cache_hit"]
    assert data(client.get(f"{ROOT}/reply-library?scene_id={sid}", headers=h))["total"] == 0


def test_weekday_aliases_match_existing_store_knowledge(client, shop, monkeypatch):
    h, sid = shop
    monkeypatch.setattr(MockLive, "answer", lambda *_: "星期六可以预约量尺。")
    result = data(client.post(f"{ROOT}/test-reply", headers=h,
                              json={"scene_id": sid, "comment_text": "礼拜六能量尺吗"}))
    assert result["status"] == "ai_generated" and "星期六" in result["reply_text"]


def test_previously_cached_unsupported_promise_is_not_replayed(client, shop, monkeypatch):
    h, sid = shop

    def ask():
        return data(client.post(f"{ROOT}/test-reply", headers=h,
                                json={"scene_id": sid, "comment_text": "想了解量尺服务"}))

    monkeypatch.setattr(MockLive, "answer", lambda *_: "周六可以预约量尺。")
    assert ask()["status"] == "ai_generated"
    with transaction() as db:
        old = db.scalar(select(Reply).where(Reply.scene_id == sid))
        old.answer = "周日可以预约量尺。"
    data(client.put(f"{ROOT}/config", headers=h, json={"ai_reply_enabled": False}))
    result = ask()
    assert not result["used_llm"] and not result["cache_hit"] and "周日" not in result["reply_text"]
    assert data(client.get(f"{ROOT}/reply-library?scene_id={sid}", headers=h))["total"] == 0


def fake_audio(*_):
    buf = BytesIO()
    with wave.open(buf, "wb") as out:
        out.setparams((1, 2, 48000, 0, "NONE", ""))
        out.writeframes(bytes(9600))
    return buf.getvalue()


def test_cloned_tts_charges_correct_spec_for_clips_and_replies(client, shop, idem, monkeypatch):
    h, sid = shop
    monkeypatch.setattr(MockLive, "tts", fake_audio)
    voice = data(client.post(f"{ROOT}/voices/clone", headers=idem(h), json={"name": "克隆演示"}))["voice_spec"]
    with transaction() as db:
        spec = db.scalar(select(Spec).filter_by(app_code="live", service_type="tts", model_code=DEFAULT_VC_MODEL))
        assert spec is not None
        spec.base_price_points = Decimal("7.31")
        spec_id = spec.id
    clip = data(client.post(f"{ROOT}/audio-clips", headers=idem(h), json={
        "clip_type": "loop", "text": "展厅讲解", "voice_spec": voice}))
    data(client.put(f"{ROOT}/config", headers=h, json={"voice_spec": voice}))
    device = pair(client, shop)
    reply = data(client.post(f"{DEVICE}/scenes/{sid}/comment",
                             headers={"Authorization": "Bearer " + device["device_token"]},
                             json={"content": "地址在哪里"}))
    assert clip["billed_points"] == reply["billed_points"] == "7.31"
    entries = data(client.get(f"{ROOT}/ai-usage?usage_type=tts", headers=h))["items"]
    assert {r["task_id"] for r in entries} == {clip["task_id"], reply["task_id"]}
    for entry in entries:
        task = data(client.get(f"/api/v1/merchant/tasks/{entry['task_id']}", headers=h))
        assert task["model_code"] == entry["model_code"] == DEFAULT_VC_MODEL
        assert task["spec_id"] == spec_id and task["charged_points"] == entry["billed_points"] == "7.31"
    with transaction() as db:
        db.get(Spec, spec_id).status = "unpriced"
    rejected = client.post(f"{ROOT}/audio-clips", headers=idem(h),
                           json={"clip_type": "loop", "text": "无价不可生成", "voice_spec": voice})
    assert rejected.json()["code"] == 20005
    builtin = data(client.post(f"{ROOT}/audio-clips", headers=idem(h), json={
        "clip_type": "loop", "text": "内置音色", "voice_spec": "builtin:Cherry"}))
    assert data(client.get(f"/api/v1/merchant/tasks/{builtin['task_id']}", headers=h))["model_code"] == "qwen3-tts-flash"


def test_agent_impersonation_filters_usage_by_task_owner_at_billing_time(client, shop, login, idem):
    h, _ = shop
    admin, new_agent = login("admin"), login("agent_normal")
    mid = data(client.get("/api/v1/auth/me", headers=h))["merchant_id"]
    agent_id = data(client.get("/api/v1/auth/me", headers=new_agent))["agent_id"]

    def polish(headers, text):
        return data(client.post(f"{ROOT}/config/ai-polish", headers=idem(headers), json={"raw_text": text}))["task_id"]

    def view_as(operator):
        token = data(client.post("/api/v1/auth/impersonate", headers=operator, json={
            "target_type": "merchant", "target_id": mid, "reason": "核对直播用量"}))["access_token"]
        return {"Authorization": "Bearer " + token}

    def task_ids(headers):
        return {r["task_id"] for r in data(client.get(f"{ROOT}/ai-usage", headers=headers))["items"]}

    old_task = polish(h, "此前的资料")
    data(client.patch(f"/api/v1/admin/merchants/{mid}", headers=admin,
                      json={"agent_id": agent_id, "owner_type": "normal_agent"}))
    h = login("window_oem")
    new_task = polish(h, "转移后的资料")
    assert task_ids(h) == task_ids(view_as(admin)) == {old_task, new_task}
    merchant_view = view_as(new_agent)
    assert task_ids(merchant_view) == {new_task}
    assert data(client.get(f"{ROOT}/overview", headers=merchant_view))["total_calls"] == 1
