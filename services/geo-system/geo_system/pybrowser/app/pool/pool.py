"""BrowserPool:常驻浏览器池编排。

职责:slot 预热/容量管理/LRU+TTL 回收/heartbeat 自愈/租约(lease)发放。
不承担业务不变量(去重/幂等/计费在 Go);这里只是"别把常驻池压垮"的资源层。
"""

from __future__ import annotations

import asyncio
import logging

from . import fingerprint as fp
from .identity import ContextState, IdentityContext, context_key
from .slot import BrowserSlot, SlotState


class PoolUnavailableError(RuntimeError):
    """Playwright 未安装或池未就绪时抛出 → 上层归一为 platform_down。"""


class Lease:
    """一次执行对某 IdentityContext 的租约。执行完必须 release。"""

    def __init__(
        self, context: IdentityContext, slot: BrowserSlot, *, ephemeral: bool = False
    ) -> None:
        self.context = context
        self.slot = slot
        self.key = context.key
        self.ephemeral = ephemeral


class BrowserPool:
    def __init__(self, config, log: logging.Logger) -> None:
        self._cfg = config
        self._pool_cfg = config.pool
        self._log = log
        self._slots: list[BrowserSlot] = []
        self._lock = asyncio.Lock()
        self._playwright = None
        self._pw_cm = None
        self._hb_task: asyncio.Task | None = None
        self._slot_seq = 0
        self._ephemeral_seq = 0
        self._closing = False
        self.available = False
        self.driver_name: str | None = None  # 实际生效的浏览器驱动(patchright/playwright)

    # ── 生命周期 ────────────────────────────────────────────────────────────
    async def start(self) -> None:
        from ..drivers import load_async_playwright

        async_playwright, driver_name = load_async_playwright(self._cfg.driver, self._log)
        if async_playwright is None:
            self._log.warning(
                "浏览器驱动(patchright/playwright)均未安装,池不可用(执行请求回 platform_down);"
                "本地仅 /healthz 等管理端点可用"
            )
            self.available = False
            return
        self.driver_name = driver_name
        self._pw_cm = async_playwright()
        self._playwright = await self._pw_cm.start()
        self.available = True
        self._log.info("browser driver loaded", extra={"fields": {"driver": driver_name}})
        # 预热 min_slots(失败不阻断启动,首个任务时再补)。
        for _ in range(max(0, self._pool_cfg.min_slots)):
            try:
                await self._launch_slot()
            except Exception as exc:  # noqa: BLE001
                self._log.warning("预热 slot 失败", extra={"fields": {"err": str(exc)}})
                break
        self._hb_task = asyncio.create_task(self._heartbeat_loop(), name="pool-heartbeat")
        self._log.info(
            "browser pool started",
            extra={"fields": {"slots": len(self._slots), "max_slots": self._pool_cfg.max_slots}},
        )

    async def stop(self) -> None:
        self._closing = True
        if self._hb_task is not None:
            self._hb_task.cancel()
            try:
                await self._hb_task
            except (asyncio.CancelledError, Exception):  # noqa: BLE001
                pass
        async with self._lock:
            for slot in self._slots:
                await slot.close()
            self._slots.clear()
        if self._playwright is not None:
            try:
                await self._playwright.stop()
            except Exception:  # noqa: BLE001
                pass
        self.available = False

    # ── 租约 ────────────────────────────────────────────────────────────────
    async def acquire(
        self,
        account_id: int,
        proxy_url: str,
        *,
        no_viewport: bool = False,
        no_init_scripts: bool = False,
        ephemeral: bool = False,
        credential_fingerprint: str = "",
        fingerprint_seed: int = 0,
    ) -> Lease:
        # no_viewport=True(登录会话用):context 不下 device-metrics、页面直接用真实窗口
        # (--window-size),使 screencast 合成面≥800、消除登录 viewer 底部裁切。登录用每会话唯一
        # 负数 account_id → 必走下方新建分支(不命中缓存复用),故该 context 恒为独立 no_viewport 窗口。
        if not self.available:
            raise PoolUnavailableError("browser pool unavailable")
        effective_seed = fingerprint_seed if fingerprint_seed != 0 else account_id
        base_key = context_key(
            account_id,
            proxy_url,
            no_viewport=no_viewport,
            no_init_scripts=no_init_scripts,
            credential_fingerprint=credential_fingerprint,
            fingerprint_seed=effective_seed,
        )
        async with self._lock:
            key = base_key
            if ephemeral:
                # Candidate validation must start with an empty cookie/storage
                # jar while retaining the real account fingerprint. A unique
                # key prevents an old authenticated context from making an
                # incomplete candidate look healthy.
                self._ephemeral_seq += 1
                key = f"{base_key}|ephemeral={self._ephemeral_seq}"
            else:
                # 1) 命中既有 context(同账号+代理+构造模式)直接复用。
                for slot in self._slots:
                    identity = slot.contexts.get(key)
                    if identity is not None and identity.state in (
                        ContextState.IDLE,
                        ContextState.ACTIVE,
                    ):
                        identity.state = ContextState.LEASED
                        identity.touch()
                        return Lease(identity, slot)
            # 2) 没有则创建:先确保容量(必要时回收 LRU),再选/建 slot。
            # launch/new_context/add_init_script 均已在 slot 层加硬超时(绝不在本全局锁内永挂 wedge 整池),
            # 任一失败(含超时)归一为 PoolUnavailableError → 上层映射 platform_down(可重试),不当终态。
            try:
                await self._ensure_capacity_locked()
                slot = await self._slot_with_capacity_locked()
                fingerprint = fp.derive(effective_seed)
                identity = await slot.create_context(
                    key,
                    fingerprint,
                    proxy_url,
                    no_viewport=no_viewport,
                    no_init_scripts=no_init_scripts,
                )
            except PoolUnavailableError:
                raise
            except Exception as exc:  # noqa: BLE001
                raise PoolUnavailableError(f"创建浏览器上下文失败: {exc}") from exc
            identity.state = ContextState.LEASED
            identity.touch()
            return Lease(identity, slot, ephemeral=ephemeral)

    async def release(self, lease: Lease) -> None:
        async with self._lock:
            ctx = lease.context
            if ctx.state == ContextState.CLOSED:
                return
            if lease.ephemeral:
                if lease.slot.contexts.get(lease.key) is ctx:
                    await lease.slot.drop_context(lease.key)
                else:
                    await ctx.close()
                return
            # 命门(防孤儿泄漏):同 (account,proxy) key 并发租约时,acquire 步骤2 的 create_context 会用新 context
            # **覆盖** slot.contexts[key] 条目,使先前那条 LEASED context 脱离字典——它不计容量、不被 idle-TTL
            # 回收、heartbeat 也探不到(浏览器进程仍活)。故 release 时若本 context 已不是该 key 的当前条目(被覆盖
            # 成孤儿),**直接关闭回收**而非标 IDLE,杜绝永久泄漏;仍是当前条目的才标 IDLE 供复用。
            if lease.slot.contexts.get(lease.key) is not ctx:
                await ctx.close()
                return
            ctx.state = ContextState.IDLE
            ctx.touch()

    async def discard(self, lease: Lease) -> None:
        """立即销毁租约 context；桌面登录关闭时不保留任何临时资料。"""
        async with self._lock:
            ctx = lease.context
            if ctx.state == ContextState.CLOSED:
                return
            if lease.slot.contexts.get(lease.key) is ctx:
                await lease.slot.drop_context(lease.key)
            else:
                await ctx.close()

    # ── 容量 / 选 slot(均在持锁下调用)──────────────────────────────────────
    async def _ensure_capacity_locked(self) -> None:
        total = sum(len(s.contexts) for s in self._slots)
        while total >= self._pool_cfg.max_total_contexts:
            if not await self._evict_one_lru_locked():
                break  # 全部在租用中,无法回收 → 让创建继续(由 slot 容量兜底)
            total -= 1

    async def _slot_with_capacity_locked(self) -> BrowserSlot:
        for slot in self._slots:
            if slot.has_capacity():
                return slot
        if len(self._slots) < self._pool_cfg.max_slots:
            return await self._launch_slot()
        # slot 满且 context 满:强制回收一个 LRU 再退而求其次返回首个 ready slot。
        await self._evict_one_lru_locked()
        for slot in self._slots:
            if slot.state == SlotState.READY:
                return slot
        # 极端情况:全 dead → 重建一个。
        return await self._launch_slot()

    async def _launch_slot(self) -> BrowserSlot:
        assert self._playwright is not None
        self._slot_seq += 1
        slot = BrowserSlot(self._slot_seq, self._cfg, self._log)
        try:
            await slot.launch(self._playwright)
        except Exception:  # noqa: BLE001 含超时:关掉半启动的浏览器防进程泄漏,再上抛(调用方各自兜底)
            try:
                await slot.close()
            except Exception:  # noqa: BLE001
                pass
            raise
        self._slots.append(slot)
        return slot

    async def _evict_one_lru_locked(self) -> bool:
        """回收最久未用的空闲 context。返回是否回收成功。"""
        candidates = [
            (identity, slot)
            for slot in self._slots
            for identity in slot.contexts.values()
            if identity.state == ContextState.IDLE
        ]
        if not candidates:
            return False
        identity, slot = max(candidates, key=lambda pair: pair[0].idle_seconds)
        await slot.drop_context(identity.key)
        return True

    # ── heartbeat 自愈 ───────────────────────────────────────────────────────
    async def _heartbeat_loop(self) -> None:
        interval = self._pool_cfg.heartbeat_interval_s
        while not self._closing:
            try:
                await asyncio.sleep(interval)
                await self._heartbeat_once()
            except asyncio.CancelledError:
                raise
            except Exception as exc:  # noqa: BLE001
                self._log.warning("heartbeat 异常", extra={"fields": {"err": str(exc)}})

    async def _heartbeat_once(self) -> None:
        # 探活在锁外做(可能耗时),只在锁内增删 slot 列表。
        unhealthy: list[BrowserSlot] = []
        idle_evict: list[tuple[IdentityContext, BrowserSlot]] = []
        snapshot = list(self._slots)
        for slot in snapshot:
            ok = await slot.heartbeat(self._pool_cfg.heartbeat_timeout_s)
            if not ok:
                # 不杀有在途租约(LEASED)的 slot:正在发布/测评的操作各有硬超时看门狗(publish 300s /
                # metric ask_timeout+150s)会收尾并 release,之后这个(可能已死的)slot 的 context 转为非
                # LEASED,下一轮 heartbeat 再回收。在途时单次 3s 探活失败就强杀会中断发布 → Go 侧重试 →
                # 可能产生重复文章(双发)。故仅回收无在途租约的不健康 slot,把 transient 抖动与真故障区分开。
                if any(c.state == ContextState.LEASED for c in slot.contexts.values()):
                    self._log.warning(
                        "slot 探活失败但有在途租约,暂不回收(待操作自身超时收尾)",
                        extra={"fields": {"slot": slot.slot_id}},
                    )
                    continue
                unhealthy.append(slot)
                continue
            for identity in list(slot.contexts.values()):
                if (
                    identity.state == ContextState.IDLE
                    and identity.idle_seconds > self._pool_cfg.context_idle_ttl_s
                ):
                    idle_evict.append((identity, slot))
        if not unhealthy and not idle_evict:
            return
        async with self._lock:
            for identity, slot in idle_evict:
                if identity.state == ContextState.IDLE:  # 复查:可能刚被重新租用
                    await slot.drop_context(identity.key)
            for slot in unhealthy:
                self._log.warning(
                    "slot 不健康,杀进程重建", extra={"fields": {"slot": slot.slot_id}}
                )
                await slot.close()
                if slot in self._slots:
                    self._slots.remove(slot)
        # 重建到 min_slots(锁外触发,逐个补)。
        await self._refill_to_min()

    async def _refill_to_min(self) -> None:
        async with self._lock:
            deficit = self._pool_cfg.min_slots - len(self._slots)
        for _ in range(max(0, deficit)):
            async with self._lock:
                if self._closing or len(self._slots) >= self._pool_cfg.min_slots:
                    return
                try:
                    await self._launch_slot()
                except Exception as exc:  # noqa: BLE001
                    self._log.warning("补 slot 失败", extra={"fields": {"err": str(exc)}})
                    return

    # ── 运维 ────────────────────────────────────────────────────────────────
    async def recreate(self) -> None:
        """对应 Go RecreateBrowser:丢弃全部 slot 触发重建。"""
        async with self._lock:
            for slot in self._slots:
                await slot.close()
            self._slots.clear()
        await self._refill_to_min()

    async def stats(self) -> dict:
        async with self._lock:
            slots = [
                {
                    "id": s.slot_id,
                    "state": s.state.value,
                    "contexts": len(s.contexts),
                }
                for s in self._slots
            ]
            total_ctx = sum(len(s.contexts) for s in self._slots)
        return {
            "available": self.available,
            "driver": self.driver_name,
            "slots": slots,
            "slot_count": len(slots),
            "context_count": total_ctx,
            "max_slots": self._pool_cfg.max_slots,
            "max_total_contexts": self._pool_cfg.max_total_contexts,
        }
