"""IdentityContext:一个账号+代理身份对应的 BrowserContext。

key = "<accountID>|<proxyURL>|<context-mode>|<credential-fingerprint>"；context-mode 含
viewport/init-script 开关，避免列举网 no-init 上下文与普通反检测上下文误复用。
credential-fingerprint 仅由 metric 路径在内存中传入，不得记录或返回。
代理在 context 创建时绑定(per-context proxy),创建后不可变更 —— 换代理 = 换 context。

每个 page 在创建后经 CDP Emulation.setUserAgentOverride 注入 UA + Client Hints(userAgentData),
这是 jianshu/bilibili 命门:new_context 只设 UA 字符串、不带 userAgentData → 一致性校验判异常。
"""

from __future__ import annotations

import asyncio
import time
from enum import Enum
from typing import TYPE_CHECKING

from ..logging import get_logger
from .fingerprint import Fingerprint

if TYPE_CHECKING:
    from playwright.async_api import BrowserContext, Page

_log = get_logger("identity")


class ContextState(str, Enum):
    IDLE = "idle"
    LEASED = "leased"
    ACTIVE = "active"
    RELEASING = "releasing"
    CLOSED = "closed"


def context_key(
    account_id: int,
    proxy_url: str,
    *,
    no_viewport: bool = False,
    no_init_scripts: bool = False,
    credential_fingerprint: str = "",
    fingerprint_seed: int = 0,
) -> str:
    """上下文复用 key 必须包含会改变 context 构造结果的开关。"""
    key = (
        f"{account_id}|{proxy_url or ''}"
        f"|no_viewport={int(no_viewport)}|no_init_scripts={int(no_init_scripts)}"
    )
    if fingerprint_seed and fingerprint_seed != account_id:
        key += f"|fp_seed={fingerprint_seed}"
    if credential_fingerprint:
        key += f"|credential={credential_fingerprint}"
    return key


class IdentityContext:
    def __init__(
        self,
        key: str,
        context: "BrowserContext",
        fingerprint: Fingerprint,
        proxy_url: str,
        aligned_ua: str,
        ua_metadata: dict | None,
    ) -> None:
        self.key = key
        self._context = context
        self.fingerprint = fingerprint
        self.proxy_url = proxy_url
        self.aligned_ua = aligned_ua
        self.ua_metadata = ua_metadata
        self.fingerprint_injected = False
        self.credentials_seeded = False
        self.state = ContextState.IDLE
        self.created_ts = time.monotonic()
        self.last_used_ts = self.created_ts
        self._worker_js = ""

    def enable_worker_override(self) -> None:
        """为本上下文派生的新 Worker / ServiceWorker 挂载同源反检测脚本(反检测 #28)。"""
        self.fingerprint_injected = True
        self._worker_js = self.fingerprint.worker_override_js()
        on = getattr(self._context, "on", None)
        if callable(on) and self._worker_js:
            on("serviceworker", self._on_worker)

    def _on_worker(self, worker) -> None:
        if not self._worker_js:
            return
        try:
            loop = asyncio.get_running_loop()
        except RuntimeError:
            return
        loop.create_task(self._inject_worker(worker))

    async def _inject_worker(self, worker) -> None:
        try:
            await asyncio.wait_for(worker.evaluate(self._worker_js), timeout=5.0)
        except Exception:  # noqa: BLE001 worker 可能瞬时销毁,绝不阻断业务流
            pass

    @property
    def raw(self) -> "BrowserContext":
        return self._context

    def touch(self) -> None:
        self.last_used_ts = time.monotonic()

    @property
    def idle_seconds(self) -> float:
        return time.monotonic() - self.last_used_ts

    async def new_page(self) -> "Page":
        """新建临时 page(每任务用完关),并注入 UA + Client Hints 与 Worker 反检测守卫。"""
        self.touch()
        page = await self._context.new_page()
        if self.fingerprint_injected:
            try:
                setattr(page, "_geo_fingerprint_injected", True)
            except Exception:  # noqa: BLE001
                pass
            on = getattr(page, "on", None)
            if callable(on) and self._worker_js:
                on("worker", self._on_worker)
        await self._apply_ua_override(page)
        return page

    async def _apply_ua_override(self, page: "Page") -> None:
        """经 CDP 注 UA + userAgentData(Client Hints)。失败静默(旧 chromium 不支持 metadata)。"""
        params: dict = {
            "userAgent": self.aligned_ua,
            "acceptLanguage": self.fingerprint.accept_language,
            "platform": self.fingerprint.platform,
        }
        if self.ua_metadata is not None:
            params["userAgentMetadata"] = self.ua_metadata
        try:
            cdp = await self._context.new_cdp_session(page)
            await cdp.send("Emulation.setUserAgentOverride", params)
        except Exception as exc:  # noqa: BLE001
            _log.warning(
                "setUserAgentOverride 失败(降级:仅 context UA 字符串)",
                # context key 在 metric 路径含凭据指纹，不得进日志。
                extra={"fields": {"error_type": type(exc).__name__}},
            )

    async def apply_cookies(self, cookies: list[dict]) -> None:
        """注入 cookie 还原登录态(localStorage/sessionStorage 由各 publisher/prober 注入)。"""
        if cookies:
            await self._context.add_cookies(cookies)

    async def close(self) -> None:
        self.state = ContextState.CLOSED
        try:
            await self._context.close()
        except Exception:  # noqa: BLE001 关闭失败不抛(可能已死),丢引用即可
            pass
