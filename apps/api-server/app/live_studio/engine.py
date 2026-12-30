from __future__ import annotations

import asyncio
import logging
import random
import time
import uuid
from collections import deque
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Callable, TYPE_CHECKING

from .bailian import BailianClient
from .config import AUDIO_DIR, CACHE_DIR
from .db import Database, now_iso
if TYPE_CHECKING:
    from .livekit_bridge import LiveKitBridge

logger = logging.getLogger("broadcast_engine")


@dataclass
class PlaybackTask:
    task_id: str
    priority: int  # 1=comment reply / immediate product trigger, 2=welcome, 3=product loop / script loop
    kind: str  # keyword_reply | ai_reply | welcome | product | script
    title: str
    text: str
    wav_path: Path | None
    duration_ms: int
    viewer_name: str = ""
    viewer_comment: str = ""
    cache_hit: bool = False
    product: dict[str, Any] | None = None
    created_at: str = field(default_factory=now_iso)
    # Optional background TTS preload task (resolved right before playback)
    synth_task: asyncio.Task[tuple[Path, int, bool]] | None = field(default=None, repr=False)

    def to_public_dict(self) -> dict[str, Any]:
        audio_url = ""
        if self.wav_path is not None:
            try:
                rel = self.wav_path.resolve().relative_to(AUDIO_DIR.resolve())
                audio_url = f"/media/audios/{rel.as_posix()}"
            except ValueError:
                try:
                    rel = self.wav_path.resolve().relative_to(CACHE_DIR.resolve())
                    audio_url = f"/media/cache/{rel.as_posix()}"
                except ValueError:
                    audio_url = ""
        return {
            "task_id": self.task_id,
            "priority": self.priority,
            "kind": self.kind,
            "title": self.title,
            "text": self.text,
            "audio_url": audio_url,
            "duration_ms": self.duration_ms,
            "viewer_name": self.viewer_name,
            "viewer_comment": self.viewer_comment,
            "cache_hit": self.cache_hit,
            "product": self.product,
            "preloading": self.synth_task is not None and not self.synth_task.done(),
            "created_at": self.created_at,
        }


class BroadcastEngine:
    """
    4-Level Priority Voice Broadcast Engine:
      P0: Human Takeover (LiveKit mic override, mutes AI immediately)
      P1: Viewer Comment Reply (avoid filter -> keyword priority -> reply cache -> Bailian LLM + async preload TTS)
      P2: Viewer Join Welcome (time-window batching & cooldown deduplication)
      P3: Timed Product Spotlight Loop (`live_products`) & Fixed Script Audio Group Loop (sequential / random, resume after interrupt)
    """

    def __init__(self, db: Database, bailian: BailianClient, livekit: LiveKitBridge) -> None:
        self.db = db
        self.bailian = bailian
        self.livekit = livekit

        self.running: bool = False
        self.paused: bool = False
        self.human_takeover: bool = False

        self.current_task: PlaybackTask | None = None
        self._play_stop_event = asyncio.Event()
        self._soft_yield_event = asyncio.Event()
        self._wakeup_event = asyncio.Event()
        self._last_ended_priority: int = 0

        self._reply_queue: deque[PlaybackTask] = deque(maxlen=40)
        self._welcome_queue: deque[PlaybackTask] = deque(maxlen=15)
        self._manual_product_queue: deque[PlaybackTask] = deque(maxlen=10)

        # Viewer join batching state
        self._pending_joins: list[str] = []
        self._recent_welcomed: dict[str, float] = {}
        self._welcome_flush_task: asyncio.Task[None] | None = None

        # Script & product loop cursors
        self._script_cursor: int = 0
        self._product_cursor: int = 0
        self._product_item_cursors: dict[int, int] = {}
        self._last_product_played_at: float = 0.0
        self._last_reply_finished_at: float = 0.0

        # Background worker tasks
        self._loop_task: asyncio.Task[None] | None = None

        # Telemetry & subscribers
        self.event_log: deque[dict[str, Any]] = deque(maxlen=120)
        self._listeners: set[Callable[[dict[str, Any]], Any]] = set()

    def subscribe(self, cb: Callable[[dict[str, Any]], Any]) -> None:
        self._listeners.add(cb)

    def unsubscribe(self, cb: Callable[[dict[str, Any]], Any]) -> None:
        self._listeners.discard(cb)

    async def _emit(self, event_type: str, payload: dict[str, Any]) -> None:
        msg = {"type": event_type, "ts": now_iso(), "data": payload}
        if event_type == "log":
            self.event_log.appendleft(msg["data"])
        for cb in list(self._listeners):
            try:
                res = cb(msg)
                if asyncio.iscoroutine(res):
                    await res
            except Exception:
                pass
        if event_type in ("playback_start", "playback_end", "state"):
            await self.livekit.publish_data(msg, topic="studio")

    async def _log(self, level: str, category: str, message: str, extra: dict[str, Any] | None = None) -> None:
        entry = {
            "id": uuid.uuid4().hex[:8],
            "time": now_iso().split(" ")[1],
            "level": level,
            "category": category,
            "message": message,
            "extra": extra or {},
        }
        await self._emit("log", entry)

    def get_state(self) -> dict[str, Any]:
        return {
            "running": self.running,
            "paused": self.paused,
            "human_takeover": self.human_takeover,
            "current_task": self.current_task.to_public_dict() if self.current_task else None,
            "reply_queue_size": len(self._reply_queue),
            "welcome_queue_size": len(self._welcome_queue),
            "pending_joins": list(self._pending_joins),
            "livekit": self.livekit.status(),
            "logs": list(self.event_log)[:50],
        }

    async def start(self) -> dict[str, Any]:
        if self.running:
            return self.get_state()
        await self.livekit.connect()
        self.running = True
        self.paused = False
        self._last_product_played_at = time.monotonic()
        self._play_stop_event.clear()
        self._soft_yield_event.clear()
        self._last_ended_priority = 0
        self._wakeup_event.set()
        self._loop_task = asyncio.create_task(self._broadcast_loop(), name="broadcast-loop")
        await self._log(
            "info",
            "system",
            "语音直播播控引擎已启动" + ("（已接入 LiveKit 实时音频通道）" if self.livekit.connected else "（网页直出音频模式）"),
        )
        await self._emit("state", self.get_state())
        return self.get_state()

    async def stop(self) -> dict[str, Any]:
        if not self.running:
            return self.get_state()
        self.running = False
        self.paused = False
        self._play_stop_event.set()
        self._wakeup_event.set()
        if self._welcome_flush_task and not self._welcome_flush_task.done():
            self._welcome_flush_task.cancel()
        if self._loop_task and not self._loop_task.done():
            self._loop_task.cancel()
            try:
                await self._loop_task
            except asyncio.CancelledError:
                pass
        # Cancel any pending preloaded TTS tasks cleanly
        for q in (self._reply_queue, self._welcome_queue, self._manual_product_queue):
            for t in q:
                if t.synth_task and not t.synth_task.done():
                    t.synth_task.cancel()
            q.clear()
        self._pending_joins.clear()
        self.current_task = None
        await self._log("info", "system", "语音直播播控已停止")
        await self._emit("playback_end", {"reason": "stopped"})
        await self._emit("state", self.get_state())
        return self.get_state()

    async def set_paused(self, paused: bool) -> dict[str, Any]:
        self.paused = paused
        if paused:
            self._play_stop_event.set()
            await self._log("warn", "control", "AI 播报已暂停")
        else:
            self._play_stop_event.clear()
            self._wakeup_event.set()
            await self._log("info", "control", "AI 播报已恢复")
        await self._emit("state", self.get_state())
        return self.get_state()

    async def set_human_takeover(self, active: bool) -> dict[str, Any]:
        """P0 Priority: Immediately mute/interrupt AI when human operator takes the mic."""
        self.human_takeover = active
        if active:
            self._play_stop_event.set()
            await self._log("warn", "takeover", "真人运营已接管开麦（P0），AI 立即静音退让")
            await self._emit("playback_end", {"reason": "human_takeover"})
        else:
            self._play_stop_event.clear()
            self._wakeup_event.set()
            await self._log("info", "takeover", "真人已结束插话，AI 无缝恢复播报")
        await self._emit("state", self.get_state())
        return self.get_state()

    async def skip_current(self) -> dict[str, Any]:
        if self.current_task:
            title = self.current_task.title
            self._play_stop_event.set()
            await self._log("info", "control", f"已跳过当前播报：{title}")
        return self.get_state()

    async def release_file_if_playing(self, file_path: Path) -> None:
        """
        Windows WinError 32 safety: if the target audio file is currently open/playing,
        skip it first and briefly wait for the wave reader handle to close.
        """
        cur = self.current_task
        if cur is None or cur.wav_path is None:
            return
        try:
            if cur.wav_path.resolve() == file_path.resolve():
                await self.skip_current()
                for _ in range(15):
                    if self.current_task is None or self.current_task.task_id != cur.task_id:
                        break
                    await asyncio.sleep(0.04)
        except Exception:
            pass

    # ---------- Rules Matching (Avoid -> Keyword -> AI) ----------
    @staticmethod
    def matches_avoid_keywords(comment: str, settings: dict[str, Any]) -> str | None:
        avoid_list = settings.get("avoid_keywords") or []
        match_type = str(settings.get("avoid_match_type") or "contains")
        c_low = comment.strip().lower()
        for kw in avoid_list:
            k = str(kw).strip().lower()
            if not k:
                continue
            if match_type == "exact" and c_low == k:
                return str(kw)
            if match_type != "exact" and k in c_low:
                return str(kw)
        return None

    def match_keyword_group(self, comment: str) -> tuple[dict[str, Any], str] | None:
        c_low = comment.strip().lower()
        for grp in self.db.list_keyword_groups():
            if not grp["enabled"] or not grp["keywords"] or not grp["replies"]:
                continue
            mtype = grp["match_type"]
            hit = False
            for kw in grp["keywords"]:
                k = str(kw).strip().lower()
                if not k:
                    continue
                if mtype == "exact" and c_low == k:
                    hit = True
                    break
                if mtype != "exact" and k in c_low:
                    hit = True
                    break
            if hit:
                reply = random.choice(grp["replies"])
                return grp, str(reply)
        return None

    # ---------- Audience Events ----------
    async def handle_comment(
        self,
        *,
        nickname: str,
        comment: str,
        enqueue: bool = True,
        source: str = "live",
    ) -> dict[str, Any]:
        clean_comment = comment.strip()
        clean_nick = (nickname or "朋友").strip()[:20]
        if not clean_comment:
            return {"status": "ignored", "reason": "空评论"}

        settings = self.db.get_settings()

        # 1. Avoid keyword guardrail
        avoided = self.matches_avoid_keywords(clean_comment, settings)
        if avoided:
            await self._log("warn", "guardrail", f"拦截规避词「{avoided}」| {clean_nick}: {clean_comment}")
            return {"status": "blocked", "reason": f"命中规避词：{avoided}", "reply": ""}

        # 2. Keyword group priority match
        matched_kind = ""
        matched_title = ""
        reply_text = ""
        from_reply_cache = False

        kw_hit = self.match_keyword_group(clean_comment)
        if kw_hit:
            grp, reply_text = kw_hit
            matched_kind = "keyword_reply"
            matched_title = f"关键词回复 · {grp['name']}"
        elif settings.get("ai_reply_enabled", True):
            reply_text, from_reply_cache = await self.bailian.generate_reply(
                comment=clean_comment,
                nickname=clean_nick,
                settings=settings,
                source=source,
            )
            matched_kind = "ai_reply"
            matched_title = "AI 知识库回复（命中回复库）" if from_reply_cache else "AI 知识库实时回复"
        else:
            await self._log("info", "comment", f"未命中关键词且 AI 回复已关闭 | {clean_nick}: {clean_comment}")
            return {"status": "ignored", "reason": "未命中关键词且 AI 回复未开启", "reply": ""}

        spoken_text = reply_text
        if settings.get("reply_with_nickname", False) and clean_nick and clean_nick != "朋友":
            spoken_text = f"{clean_nick}您好，{reply_text}"

        # 3. TTS synthesis (concurrent background preload when engine is busy and preload enabled)
        can_preload = (
            enqueue
            and self.running
            and bool(settings.get("preload_next_reply", True))
            and (self.current_task is not None or len(self._reply_queue) > 0)
        )

        if can_preload:
            synth_coro = self.bailian.synthesize_tts(
                text=spoken_text,
                settings=settings,
                use_cache=True,
                source=source,
            )
            synth_task = asyncio.create_task(synth_coro, name=f"preload-tts-{uuid.uuid4().hex[:6]}")
            task = PlaybackTask(
                task_id=uuid.uuid4().hex[:10],
                priority=1,
                kind=matched_kind,
                title=matched_title,
                text=spoken_text,
                wav_path=None,
                duration_ms=0,
                viewer_name=clean_nick,
                viewer_comment=clean_comment,
                cache_hit=from_reply_cache,
                synth_task=synth_task,
            )
        else:
            try:
                wav_path, dur_ms, audio_cache_hit = await self.bailian.synthesize_tts(
                    text=spoken_text,
                    settings=settings,
                    use_cache=True,
                    source=source,
                )
            except Exception as exc:
                await self._log("error", "tts", f"语音合成失败：{exc}")
                return {"status": "error", "reason": str(exc), "reply": spoken_text}

            task = PlaybackTask(
                task_id=uuid.uuid4().hex[:10],
                priority=1,
                kind=matched_kind,
                title=matched_title,
                text=spoken_text,
                wav_path=wav_path,
                duration_ms=dur_ms,
                viewer_name=clean_nick,
                viewer_comment=clean_comment,
                cache_hit=audio_cache_hit or from_reply_cache,
            )

        if enqueue and self.running:
            self._reply_queue.append(task)
            interrupt_mode = str(settings.get("reply_interrupt_mode") or "natural_pause")
            if self.current_task and self.current_task.priority > 1:
                if interrupt_mode == "immediate":
                    self._play_stop_event.set()
                elif interrupt_mode == "natural_pause":
                    # Graceful soft yield: wait for natural breath pause + smooth fade-out
                    self._soft_yield_event.set()
                # If "after_clip", let current script clip finish naturally before replying
            self._wakeup_event.set()
            suffix = "（后台预合成中）" if can_preload else ("（命中缓存）" if task.cache_hit else "")
            mode_note = (
                " [等待自然换气停顿后回复]"
                if (self.current_task and self.current_task.priority > 1 and interrupt_mode == "natural_pause")
                else ""
            )
            await self._log("info", matched_kind, f"[{clean_nick}] {clean_comment} → {spoken_text}{suffix}{mode_note}")
            await self._emit("state", self.get_state())
        else:
            await self._log("info", "rehearsal", f"演练测试 [{clean_nick}] {clean_comment} → {spoken_text}")

        return {
            "status": "ok",
            "kind": matched_kind,
            "title": matched_title,
            "reply": spoken_text,
            "cache_hit": task.cache_hit,
            "preloading": can_preload,
            "task": task.to_public_dict(),
        }

    async def handle_viewer_join(self, nickname: str) -> dict[str, Any]:
        """P2 Priority: Batch viewer joins in a sliding time window with cooldown deduplication."""
        clean_nick = (nickname or "").strip()[:16]
        if not clean_nick:
            return {"status": "ignored", "reason": "空昵称"}

        settings = self.db.get_settings()
        if not settings.get("welcome_enabled", True):
            return {"status": "ignored", "reason": "进场欢迎已关闭"}

        now_ts = time.monotonic()
        cooldown = max(5, int(settings.get("welcome_cooldown_seconds") or 120))
        self._recent_welcomed = {k: v for k, v in self._recent_welcomed.items() if now_ts - v < cooldown}

        if clean_nick in self._recent_welcomed or clean_nick in self._pending_joins:
            return {"status": "deduped", "reason": f"{clean_nick} 在冷却期内已欢迎"}

        self._recent_welcomed[clean_nick] = now_ts
        self._pending_joins.append(clean_nick)
        await self._log("info", "join", f"观众进入：{clean_nick}（已加入合并欢迎窗口）")
        await self._emit("state", self.get_state())

        if self._welcome_flush_task is None or self._welcome_flush_task.done():
            window = max(1, min(30, int(settings.get("welcome_window_seconds") or 6)))
            self._welcome_flush_task = asyncio.create_task(self._flush_welcomes_after(window))

        return {"status": "queued", "pending_count": len(self._pending_joins)}

    async def _flush_welcomes_after(self, delay_sec: int) -> None:
        try:
            await asyncio.sleep(delay_sec)
            if not self._pending_joins:
                return
            names = self._pending_joins[:]
            self._pending_joins.clear()

            if len(names) <= 3:
                joined_names = "、".join(names)
            else:
                joined_names = "、".join(names[:3]) + " 等朋友"

            settings = self.db.get_settings()
            tpl = str(settings.get("welcome_template") or "欢迎 {names} 来到直播间！")
            text = tpl.replace("{names}", joined_names)

            try:
                wav_path, dur_ms, cache_hit = await self.bailian.synthesize_tts(
                    text=text,
                    settings=settings,
                    use_cache=True,
                    source="welcome",
                )
            except Exception as exc:
                await self._log("error", "welcome", f"欢迎语音合成失败：{exc}")
                return

            task = PlaybackTask(
                task_id=uuid.uuid4().hex[:10],
                priority=2,
                kind="welcome",
                title="观众进场欢迎",
                text=text,
                wav_path=wav_path,
                duration_ms=dur_ms,
                viewer_name=joined_names,
                cache_hit=cache_hit,
            )
            if self.running:
                self._welcome_queue.append(task)
                self._wakeup_event.set()
            await self._emit("state", self.get_state())
        except asyncio.CancelledError:
            pass

    # ---------- Live Product Spotlight ----------
    def _build_product_task(self, prod: dict[str, Any], priority: int = 3) -> PlaybackTask | None:
        gid = int(prod.get("audio_group_id") or 0)
        grp = self.db.get_audio_group(gid) if gid > 0 else None
        if grp is None or not grp.get("items"):
            return None

        items = grp["items"]
        cur_idx = self._product_item_cursors.get(prod["id"], 0) % len(items)
        chosen = items[cur_idx]
        self._product_item_cursors[prod["id"]] = (cur_idx + 1) % len(items)

        wav_path = Path(chosen["file_path"])
        if not wav_path.exists():
            return None

        product_meta = {
            "id": prod["id"],
            "position": prod["position"],
            "title": prod["title"],
            "price_text": prod["price_text"],
        }
        return PlaybackTask(
            task_id=uuid.uuid4().hex[:10],
            priority=priority,
            kind="product",
            title=f"商品讲解 · {prod['position']}号 {prod['title']}",
            text=chosen.get("source_text") or f"正在讲解 {prod['position']} 号链接：{prod['title']} {prod['price_text']}".strip(),
            wav_path=wav_path,
            duration_ms=int(chosen.get("duration_ms") or 0),
            product=product_meta,
        )

    def _pick_next_timed_product_task(self, settings: dict[str, Any]) -> PlaybackTask | None:
        interval = int(settings.get("product_interval_seconds") or 0)
        if interval <= 0:
            return None
        if time.monotonic() - self._last_product_played_at < interval:
            return None

        products = [p for p in self.db.list_products() if p["enabled"] and int(p.get("audio_group_id") or 0) > 0]
        if not products:
            return None

        # Try up to len(products) to find one with existing audio files
        for _ in range(len(products)):
            idx = self._product_cursor % len(products)
            prod = products[idx]
            self._product_cursor = (idx + 1) % len(products)
            task = self._build_product_task(prod, priority=3)
            if task is not None:
                return task
        return None

    async def trigger_product(self, product_id: int) -> dict[str, Any]:
        """Immediately trigger a product spotlight clip (interleaving P3 or returning preview if stopped)."""
        prod = self.db.get_product(product_id)
        if not prod:
            raise ValueError("商品不存在")

        task = self._build_product_task(prod, priority=1)
        if task is None:
            # Synthesize a brief spoken introduction if no audio group clip is attached yet
            settings = self.db.get_settings()
            intro = f"现在为大家介绍 {prod['position']} 号链接，{prod['title']}"
            if prod.get("price_text"):
                intro += f"，直播间专属价 {prod['price_text']}"
            intro += "，喜欢的宝宝可以直接点击下方小黄车了解哦！"
            wav_path, dur_ms, cache_hit = await self.bailian.synthesize_tts(
                text=intro,
                settings=settings,
                use_cache=True,
                source="product_trigger",
            )
            task = PlaybackTask(
                task_id=uuid.uuid4().hex[:10],
                priority=1,
                kind="product",
                title=f"商品讲解 · {prod['position']}号 {prod['title']}",
                text=intro,
                wav_path=wav_path,
                duration_ms=dur_ms,
                cache_hit=cache_hit,
                product={
                    "id": prod["id"],
                    "position": prod["position"],
                    "title": prod["title"],
                    "price_text": prod["price_text"],
                },
            )

        if self.running:
            self._manual_product_queue.append(task)
            if self.current_task and self.current_task.priority > 1:
                self._play_stop_event.set()
            self._wakeup_event.set()
            await self._log("info", "product", f"已触发商品插播：{prod['position']}号 {prod['title']}")
            await self._emit("state", self.get_state())
        else:
            # Broadcast playback_start event so /overlay can preview product badge even before starting loop
            await self._emit("playback_start", task.to_public_dict())
            await self._log("info", "product", f"商品插播测试预览：{prod['position']}号 {prod['title']}")

        return {"ok": True, "queued": self.running, "task": task.to_public_dict()}

    # ---------- Main Broadcast Loop ----------
    def _pick_next_script_task(self, settings: dict[str, Any]) -> PlaybackTask | None:
        active_gid = int(settings.get("active_group_id") or 0)
        groups = self.db.list_audio_groups()
        target = None
        for g in groups:
            if g["id"] == active_gid and g["enabled"] and g["items"]:
                target = g
                break
        if target is None:
            for g in groups:
                if g["enabled"] and g["items"]:
                    target = g
                    break
        if target is None or not target["items"]:
            return None

        items = target["items"]
        play_mode = target.get("play_mode") or settings.get("play_mode") or "sequential"
        if play_mode == "random":
            chosen = random.choice(items)
        else:
            idx = self._script_cursor % len(items)
            chosen = items[idx]
            self._script_cursor = (idx + 1) % len(items)

        wav_path = Path(chosen["file_path"])
        if not wav_path.exists():
            return None

        return PlaybackTask(
            task_id=uuid.uuid4().hex[:10],
            priority=3,
            kind="script",
            title=f"循环讲解 · {chosen['name']}",
            text=chosen.get("source_text") or f"正在播放语音：{chosen['name']}",
            wav_path=wav_path,
            duration_ms=int(chosen.get("duration_ms") or 0),
        )

    async def _resolve_preloaded_task(self, task: PlaybackTask) -> bool:
        if task.synth_task is None:
            return task.wav_path is not None and task.wav_path.exists()
        try:
            wav_path, dur_ms, audio_cache_hit = await task.synth_task
            task.wav_path = wav_path
            task.duration_ms = dur_ms
            task.cache_hit = task.cache_hit or audio_cache_hit
            task.synth_task = None
            return wav_path.exists()
        except asyncio.CancelledError:
            raise
        except Exception as exc:
            task.synth_task = None
            await self._log("error", "tts", f"后台预合成语音失败：{exc}")
            return False

    async def _broadcast_loop(self) -> None:
        try:
            while self.running:
                # P0: Human takeover or manual pause
                if self.human_takeover or self.paused:
                    self.current_task = None
                    self._wakeup_event.clear()
                    try:
                        await asyncio.wait_for(self._wakeup_event.wait(), timeout=0.5)
                    except asyncio.TimeoutError:
                        pass
                    continue

                settings = self.db.get_settings()
                next_task: PlaybackTask | None = None

                # P1: Comment replies (respect reply interval)
                if self._reply_queue:
                    reply_gap = max(0, int(settings.get("reply_interval_seconds") or 0))
                    wait_left = reply_gap - (time.monotonic() - self._last_reply_finished_at)
                    if wait_left > 0:
                        await asyncio.sleep(min(wait_left, 0.5))
                        continue
                    next_task = self._reply_queue.popleft()
                # P1.5: Manually triggered product spotlight
                elif self._manual_product_queue:
                    next_task = self._manual_product_queue.popleft()
                # P2: Viewer welcomes
                elif self._welcome_queue:
                    next_task = self._welcome_queue.popleft()
                # P3: Timed product rotation or fixed script loop
                else:
                    next_task = self._pick_next_timed_product_task(settings)
                    if next_task is None:
                        next_task = self._pick_next_script_task(settings)

                if next_task is None:
                    self.current_task = None
                    self._wakeup_event.clear()
                    try:
                        await asyncio.wait_for(self._wakeup_event.wait(), timeout=1.0)
                    except asyncio.TimeoutError:
                        pass
                    continue

                # Resolve any preloaded background TTS task before starting playback
                ready = await self._resolve_preloaded_task(next_task)
                if not ready or next_task.wav_path is None:
                    continue

                # Natural human reaction pause when switching from script -> viewer reply/welcome
                if next_task.priority in (1, 2) and self._last_ended_priority >= 3:
                    p_min = max(0, int(settings.get("reply_pause_ms_min") or 450))
                    p_max = max(p_min, int(settings.get("reply_pause_ms_max") or 850))
                    pause_sec = random.uniform(p_min, p_max) / 1000.0
                    if pause_sec > 0.05:
                        self._play_stop_event.clear()
                        try:
                            await asyncio.wait_for(self._play_stop_event.wait(), timeout=pause_sec)
                            if self.human_takeover or self.paused or not self.running:
                                continue
                        except asyncio.TimeoutError:
                            pass
                # Natural transition breath when returning from reply -> script loop
                elif next_task.priority >= 3 and self._last_ended_priority in (1, 2):
                    back_sec = random.uniform(0.55, 1.05)
                    self._play_stop_event.clear()
                    try:
                        await asyncio.wait_for(self._play_stop_event.wait(), timeout=back_sec)
                        if self.human_takeover or self.paused or not self.running:
                            continue
                    except asyncio.TimeoutError:
                        pass

                self.current_task = next_task
                self._play_stop_event.clear()
                self._soft_yield_event.clear()
                await self._emit("playback_start", next_task.to_public_dict())
                await self._emit("state", self.get_state())

                use_rhythm = bool(settings.get("natural_rhythm_enabled", True)) and next_task.priority >= 3
                rhythm_chance = float(settings.get("rhythm_pause_chance") or 0.55)
                completed = await self.livekit.play_wav(
                    next_task.wav_path,
                    self._play_stop_event,
                    soft_yield_event=self._soft_yield_event if next_task.priority >= 3 else None,
                    natural_rhythm=use_rhythm,
                    rhythm_pause_chance=rhythm_chance,
                )

                self._last_ended_priority = next_task.priority

                if next_task.priority == 1 and next_task.kind in ("keyword_reply", "ai_reply"):
                    self._last_reply_finished_at = time.monotonic()

                if next_task.kind == "product":
                    self._last_product_played_at = time.monotonic()

                # If a P3 sequential script was interrupted/yielded by P1/P0, rewind cursor by 1 so it resumes next
                if not completed and next_task.priority == 3 and next_task.kind == "script":
                    self._script_cursor = max(0, self._script_cursor - 1)

                self.current_task = None
                await self._emit(
                    "playback_end",
                    {"task_id": next_task.task_id, "completed": completed, "kind": next_task.kind},
                )
                await self._emit("state", self.get_state())

                # Randomized natural breathing gap between normal script clips
                if (
                    completed
                    and next_task.priority == 3
                    and not self._reply_queue
                    and not self._manual_product_queue
                    and not self._welcome_queue
                ):
                    base_gap = max(0.0, float(settings.get("speech_interval_seconds") or 0))
                    if bool(settings.get("natural_rhythm_enabled", True)):
                        gap = max(0.6, base_gap + random.uniform(-0.5, 1.4)) if base_gap > 0 else random.uniform(0.5, 1.2)
                    else:
                        gap = base_gap
                    if gap > 0:
                        self._wakeup_event.clear()
                        try:
                            await asyncio.wait_for(self._wakeup_event.wait(), timeout=gap)
                        except asyncio.TimeoutError:
                            pass
        except asyncio.CancelledError:
            pass
