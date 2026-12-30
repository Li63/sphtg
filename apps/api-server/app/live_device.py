"""Scene-bound Android/OBS transport. A separate FIFO belongs to each connected player."""
import asyncio
from collections import deque
from datetime import timedelta
from hashlib import sha256
import json
from pathlib import Path
import secrets
from threading import RLock
from typing import Annotated, Literal

from anyio import CancelScope
from fastapi import APIRouter, Depends, Request, WebSocket, WebSocketDisconnect
from fastapi.responses import HTMLResponse
from pydantic import BaseModel, Field, ValidationError
from sqlalchemy import event as sql_event, select
from sqlalchemy.orm import Session
from starlette.concurrency import run_in_threadpool

from . import core
from .core import BusinessError, Merchant, check_app, fail, now, session, stamp, transaction
from .identity import OVERLAY_PREFIX, authenticate as merchant_login
from .live_models import (AudioGroup, Clip, Device, DeviceEvent, KeywordGroup, OverlayToken,
                          Product, Scene, add, owned, pairing_code, public)
from .live_service import SceneEngine, settings
from .media_access import signed_links

router = APIRouter()
ROOT = "/api/v1/device/live"
DB = Annotated[Session, Depends(session)]
PlayerKey = tuple[int, int]
WS_AUTH_CHECK_SEC = 15


class Pair(BaseModel):
    scene_id: int
    pair_code: str = ""


class Comment(BaseModel):
    nickname: str = "观众"
    content: str = Field(max_length=2000)
    ts: int | str | None = None


class Playback(BaseModel):
    state: str
    current_clip_id: str | int | None = None


class Command(BaseModel):
    action: Literal["pause", "resume", "next", "stop"]


def digest(text):
    return sha256(text.encode()).hexdigest()


def bearer(request):
    scheme, _, token = request.headers.get("authorization", "").partition(" ")
    return token if scheme.lower() == "bearer" else ""


def validate_scene(db, scene):
    merchant = db.get(Merchant, scene.merchant_id)
    if not merchant:
        fail(10001)
    check_app(db, merchant, "live")
    if not scene.enabled:
        fail(40001, "该直播场景已停用")
    return merchant


def authenticate(db, scene_id, token, observer=False):
    stmt = select(Device).where(Device.scene_id == scene_id)
    if token.startswith(OVERLAY_PREFIX):
        if not observer:
            fail(10003, "字幕令牌仅允许连接字幕屏")
        stmt = stmt.join(OverlayToken).where(
            OverlayToken.token_digest == digest(token), OverlayToken.scope == "overlay",
        )
    else:
        stmt = stmt.where(Device.token_digest == digest(token))
    device = db.scalar(stmt)
    if not device or device.expires_at <= stamp():
        fail(10001, "设备未配对或授权已失效")
    scene = owned(db, Scene, device.merchant_id, scene_id)
    merchant = validate_scene(db, scene)
    db.info["media_scene"] = (scene.merchant_id, scene.id)
    return merchant, scene


@router.post(ROOT + "/pair")
def pair(body: Pair, request: Request, db: DB):
    if bearer(request):
        operator = merchant_login(db, request)
        if operator.role != "merchant" or operator.impersonated_by:
            fail(10003)
        scene = owned(db, Scene, operator.merchant_id, body.scene_id)
    else:
        scene = db.scalar(select(Scene).filter_by(id=body.scene_id).with_for_update())
        if not scene or not secrets.compare_digest(scene.pair_code.encode(), body.pair_code.strip().upper().encode()):
            fail(10001, "场景或配对码无效")
    validate_scene(db, scene)
    token = secrets.token_urlsafe(32)
    scene.pair_code = pairing_code()
    device = add(db, Device, scene.merchant_id, scene_id=scene.id, token_digest=digest(token),
                 expires_at=(now() + timedelta(days=30)).isoformat(timespec="seconds"))
    overlay_token = OVERLAY_PREFIX + secrets.token_urlsafe(32)
    db.add(OverlayToken(device_id=device.id, token_digest=digest(overlay_token), scope="overlay"))
    return {"device_token": token, "overlay_token": overlay_token,
            "scene_id": scene.id, "expires_at": device.expires_at,
            "bundle_url": f"{ROOT}/scenes/{scene.id}/bundle",
            "ws_url": f"/ws/device/live/{scene.id}?token={token}",
            "overlay_url": (f"/overlay?scene_id={scene.id}&token={overlay_token}"
                            "&layout=vertical&bg=green&pos=bottom&controls=1")}


def audio_group(db, mid, gid):
    group = owned(db, AudioGroup, mid, gid)
    clips = [public(owned(db, Clip, mid, cid)) for cid in group.clip_ids]
    return {**public(group), "clips": clips}


@router.get(ROOT + "/scenes/{scene_id}/bundle")
def bundle(scene_id: int, request: Request, db: DB):
    merchant, scene = authenticate(db, scene_id, bearer(request))
    mid = merchant.id
    cfg = settings(db, mid)
    scripts = [audio_group(db, mid, gid) for gid in scene.script_group_ids]
    products = [owned(db, Product, mid, pid) for pid in scene.product_ids]
    rules = [owned(db, KeywordGroup, mid, gid) for gid in scene.keyword_group_ids]
    return {
        "scene_id": scene.id, "name": scene.name, "platform_type": scene.platform_type,
        "play_mode": scene.play_mode, "group_interval_sec": scene.group_interval_sec,
        "script_groups": scripts, "products": [
            {**public(p), "audio_group": audio_group(db, mid, p.audio_group_id)}
            for p in products if p.enabled
        ],
        "keyword_groups": [public(g) for g in sorted(rules, key=lambda r: (-r.priority, -r.id)) if g.enabled],
        "ai_reply_enabled": scene.ai_reply_enabled and cfg["ai_reply_enabled"],
        "interrupt_mode": scene.interrupt_mode, "reply_delay_sec": cfg["reply_delay_sec"],
        "preload_next_audio": cfg["preload_next_audio"],
        "debounce": {"event_fields": ["ts", "nickname", "content"], "deduplicate": True},
    }


class Player:
    """Send one ready reply at a time. Only the active task's completion advances the queue."""
    def __init__(self, observer=False):
        self.observer = observer
        self.loop = asyncio.get_running_loop()
        self.outgoing = asyncio.Queue()
        self.pending = deque()
        self.active = None
        self.paused = False
        self.resume = None
        self.delay = None

    def emit(self, kind, data):
        self.outgoing.put_nowait({"type": kind, "data": data, "ts": stamp()})

    def advance(self):
        if self.active or self.paused or self.delay:
            return
        if self.pending:
            ready_at, event = self.pending[0]
            if ready_at > self.loop.time():
                self.delay = self.loop.call_at(ready_at, self.wake)
                return
            self.pending.popleft()
            self.active = event["task_id"]
            self.emit("REPLY_READY", event)
        elif self.resume is not None:
            self.emit("REMOTE_CONTROL", {"action": "resume", "current_clip_id": self.resume})
            self.resume = None

    def wake(self):
        self.delay = None
        self.advance()

    def state(self, body):
        if body.state in ("ended", "completed", "finished", "error"):
            if self.active and str(body.current_clip_id) == self.active:
                self.active = None
                self.advance()
            elif body.current_clip_id == self.resume:
                self.resume = None
        elif body.state == "playing":
            self.paused = False
            if not self.active:
                self.resume = body.current_clip_id
            if self.pending:
                self.advance()
        elif body.state == "stopped":
            self.clear()

    def clear(self):
        self.paused = False
        self.pending.clear()
        self.active = self.resume = None
        if self.delay:
            self.delay.cancel()
            self.delay = None

    def receive(self, kind, data, delay=0):
        if self.observer:
            if kind in ("playback_start", "REPLY_READY"):
                # Subtitles never need a signed URL or an internal billing identifier.
                self.emit("playback_start", {k: data[k] for k in ("kind", "title", "text", "duration_ms") if k in data})
            elif kind == "REMOTE_CONTROL":
                self.emit("state", {"human_takeover": data["action"] == "pause"})
            return
        if kind == "playback_start":
            return
        if kind == "REPLY_READY":
            self.pending.append((self.loop.time() + delay, data))
            self.advance()
            return
        self.emit(kind, data)
        if kind == "REMOTE_CONTROL":
            if data["action"] == "stop":
                self.clear()
            elif data["action"] == "pause":
                self.paused = True
            elif data["action"] == "resume":
                self.paused = False
                if self.pending:
                    self.advance()


# This registry only carries live sockets. Authentication, settings, clips, usage and retries are durable.
_connections: dict[PlayerKey, set[Player]] = {}
_guard = RLock()


def broadcast(key, kind, data, delay=0):
    with _guard:
        for player in _connections.get(key, ()):
            player.loop.call_soon_threadsafe(player.receive, kind, data, delay)


def configuration_changed(db, mid, scene_id=None, stop=False):
    # Notify only after the old pair credentials/config have been replaced atomically.
    sql_event.listen(db, "after_commit", lambda _: notify_configuration(mid, scene_id, stop), once=True)


def notify_configuration(mid, scene_id, stop):
    with _guard:
        for key in tuple(_connections):
            if key[0] == mid and (scene_id is None or key[1] == scene_id):
                broadcast(key, "REMOTE_CONTROL" if stop else "CONFIG_UPDATED",
                          {"action": "stop"} if stop else {"scene_id": key[1]})


async def comment(db, merchant, scene, body, source):
    mid = merchant.id
    # A device token is independent of merchant login. Check both explicit HTTP retries and
    # the same mobile event forwarded across HTTP and WebSocket during a reconnect.
    fingerprint = digest(json.dumps([mid, scene.id, body.ts, body.nickname, body.content], ensure_ascii=False))
    event_keys = []
    key = db.info.get("idempotency_key")
    if key:
        event_keys.append(digest(f"live-event:{mid}:{scene.id}:{key}"))
    if body.ts is not None:
        event_keys.append(fingerprint)
    if event_keys:
        previous = db.scalar(select(DeviceEvent).filter_by(merchant_id=mid, scene_id=scene.id)
                             .where(DeviceEvent.event_key.in_(event_keys)))
        if previous:
            if previous.response["fingerprint"] != fingerprint:
                fail(40009, "同一设备幂等键已用于其他评论")
            return previous.response["result"]
        db.info["idempotency_key"] = event_keys[0]
    engine = SceneEngine(db, merchant, scene, source, with_audio=True)
    data = await engine.reply(body.content, body.nickname)
    for event_key in event_keys:
        add(db, DeviceEvent, mid, scene_id=scene.id, event_key=event_key,
            response={"fingerprint": fingerprint, "result": data})
    if data.get("audio_url"):
        event = {k: data[k] for k in ("task_id", "kind", "text", "audio_url", "duration_ms",
                                      "interrupt_mode", "cache_hit", "priority")}
        # A fast player can fetch the media as soon as it sees the event.
        key = (mid, scene.id)
        delay = engine.cfg["reply_delay_sec"]
        sql_event.listen(db, "after_commit", lambda _: broadcast(key, "REPLY_READY", event, delay), once=True)
    return data


@router.post(ROOT + "/scenes/{scene_id}/comment")
async def device_comment(scene_id: int, body: Comment, request: Request, db: DB):
    merchant, scene = authenticate(db, scene_id, bearer(request))
    return await comment(db, merchant, scene, body, "device")


@router.post("/api/v1/merchant/live/scenes/{scene_id}/webhook/event")
async def webhook(scene_id: int, body: dict, request: Request, db: DB):
    actor = getattr(request.state, "actor", None)
    if actor:
        if actor.role != "merchant" or getattr(actor, "impersonated_by", None):
            fail(10003)
        scene = owned(db, Scene, actor.merchant_id, scene_id)
        merchant = validate_scene(db, scene)
    else:
        merchant, scene = authenticate(db, scene_id, request.headers.get("X-Webhook-Token", ""))
    kind = body.get("type", "comment")
    data = body.get("data", body)
    try:
        if kind == "REMOTE_CONTROL":
            if not actor:
                fail(10003, "只有商家可以远程控制播放")
            command = Command.model_validate(data).model_dump()
            broadcast((merchant.id, scene.id), kind, command)
            return command
        if kind in ("comment", "COMMENT_IN"):
            return await comment(db, merchant, scene, Comment.model_validate(data), "webhook")
        if kind == "join":
            # No welcome is configured in the v1 contract; joining alone never incurs a fee.
            return {"status": "ignored", "billed_points": "0.00"}
    except ValidationError:
        fail(40001, "弹幕或远程控制事件格式错误")
    fail(40001, "不支持的直播事件")


def ws_event(scene_id, token, event):
    """Per-event unit of work: never hold the HTTP transaction open for a long-lived socket."""
    kind, data = event.get("type"), event.get("data", event)
    # Heartbeats and playback only read scene data. Never queue them behind a writer.
    with (transaction() if kind == "COMMENT_IN" else Session(core.engine)) as db:
        merchant, scene = authenticate(db, scene_id, token)
        if kind == "COMMENT_IN":
            return asyncio.run(comment(db, merchant, scene, Comment.model_validate(data), "device"))
        if kind == "PLAYBACK_STATE":
            state = Playback.model_validate(data)
            clip_id = state.current_clip_id
            if isinstance(clip_id, str) and len(clip_id) <= 19 and clip_id.isdecimal():
                clip_id = int(clip_id)
            if state.state == "playing" and isinstance(clip_id, int):
                group_ids = scene.script_group_ids + [
                    owned(db, Product, merchant.id, pid).audio_group_id for pid in scene.product_ids
                ]
                if any(clip_id in owned(db, AudioGroup, merchant.id, gid).clip_ids for gid in group_ids):
                    clip = owned(db, Clip, merchant.id, clip_id)
                    broadcast((merchant.id, scene_id), "playback_start",
                              {"kind": "product" if clip.clip_type == "product" else "script",
                               "title": clip.name, "text": clip.text})
            return state
        if kind != "HEARTBEAT":
            fail(40001, "不支持的直播事件")


def connected_merchant(scene_id, token, observer=False):
    # A fresh, read-only session observes token expiry and grant changes without taking
    # the writer lock used for billable events.
    with Session(core.engine) as db:
        merchant, _ = authenticate(db, scene_id, token, observer)
        return merchant.id


async def send_loop(socket, player, key, token):
    mid, scene_id = key
    while True:
        try:
            msg = await asyncio.wait_for(player.outgoing.get(), timeout=WS_AUTH_CHECK_SEC)
        except TimeoutError:
            msg = None
        # Check *after* the delay/queue wait, including for write-only OBS subscribers.
        if await run_in_threadpool(connected_merchant, scene_id, token, player.observer) != mid:
            fail(10003)
        if msg:
            # A stop may have cleared the queue while authorization was being checked.
            if msg["type"] == "REPLY_READY" and msg["data"]["task_id"] != player.active:
                continue
            await socket.send_json(signed_links(msg, mid, scene_id))


async def receive_loop(socket, player, scene_id, token):
    while True:
        try:
            event = await socket.receive_json()
            if not isinstance(event, dict):
                fail(40001, "无效的设备事件")
            if player.observer:
                if event.get("type") == "HEARTBEAT":
                    player.emit("HEARTBEAT", {"scene_id": scene_id})
                else:
                    player.emit("ERROR", {"code": 10003, "message": "字幕屏只允许观流"})
                continue
            result = await run_in_threadpool(ws_event, scene_id, token, event)
            if event["type"] == "HEARTBEAT":
                player.emit("HEARTBEAT", {"scene_id": scene_id})
            elif event["type"] == "PLAYBACK_STATE":
                player.state(result)
            elif not result.get("audio_url"):
                player.emit("COMMENT_RESULT", result)
        except (ValidationError, ValueError):
            player.emit("ERROR", {"code": 40001, "message": "设备事件格式错误"})
        except BusinessError as exc:
            if exc.code in (10001, 10002, 10003, 20001, 20002, 40004):
                raise
            player.emit("ERROR", {"code": exc.code, "message": exc.message})


@router.websocket("/ws/device/live/{scene_id}")
async def live_socket(socket: WebSocket, scene_id: int, token: str = "", overlay: bool = False):
    try:
        mid = await run_in_threadpool(connected_merchant, scene_id, token, overlay)
    except BusinessError as exc:
        await socket.close(code=4403 if exc.code == 10003 else 4401)
        return
    player = Player(observer=overlay)
    key = (mid, scene_id)
    with _guard:
        _connections.setdefault(key, set()).add(player)
    workers = []
    try:
        await socket.accept()
        workers = [asyncio.create_task(send_loop(socket, player, key, token)),
                   asyncio.create_task(receive_loop(socket, player, scene_id, token))]
        done, _ = await asyncio.wait(workers, return_when=asyncio.FIRST_COMPLETED)
        for worker in done:
            worker.result()
    except WebSocketDisconnect:
        pass
    except BusinessError:
        await socket.close(code=4403)
    finally:
        with _guard:
            _connections[key].discard(player)
            if not _connections[key]:
                _connections.pop(key)
        player.clear()
        for worker in workers:
            worker.cancel()
        # A disconnect can cancel the parent while its sibling socket worker is exiting.
        with CancelScope(shield=True):
            await asyncio.gather(*workers, return_exceptions=True)


@router.get("/overlay", response_class=HTMLResponse)
def overlay():
    # Keep the original green-screen, vertical safe zones, controls and textContent renderer.
    html = Path(__file__).with_name("live_studio").joinpath("overlay.html").read_text("utf-8")
    return HTMLResponse(html.replace(
        "const ws = new WebSocket(`${proto}//${location.host}/ws`);",
        """const sid = params.get("scene_id");
          const token = new URLSearchParams(location.hash.slice(1)).get("token") || params.get("token");
          if (!sid || !token) return;
          const ws = new WebSocket(proto + "//" + location.host + "/ws/device/live/" +
            encodeURIComponent(sid) + "?overlay=true&token=" + encodeURIComponent(token));"""
    ), headers={"Referrer-Policy": "no-referrer", "Cache-Control": "no-store"})
