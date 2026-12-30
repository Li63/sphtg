"""浏览器驱动可插拔层(用户要求:浏览器库做成可选)。

支持三种驱动,经 GEO_PYBROWSER_DRIVER 选择:
  - patchright  (默认):undetected 的 drop-in Playwright 异步分叉。修协议层泄漏
                (__pwInitScripts / __playwright__binding__ / CDP Runtime.enable 副作用)——
                这些 add_init_script 根本治不了。API 与 Playwright 兼容,直接套现有 pool/slot/identity。
  - playwright  :原生 Playwright(回落)。协议层泄漏未修。
  - drissionpage:中文生态、不走 WebDriver、反检测口碑好,但**同步 + 代理实例级**,
                  与我们的 asyncio 常驻池 + per-context 代理热换正面冲突 → 独立驱动路径,
                  暂未实现(见 docs/pybrowser-anti-detection.md §4.1 三方对比)。

patchright 与 playwright 的 async API 完全兼容(都是 `async_playwright()` → chromium.launch),
故二者共用 pool/slot/identity 代码,仅 import 来源不同。drissionpage 需独立实现。
"""

from __future__ import annotations

import logging
from typing import Callable

# 合法驱动名。
DRIVER_PATCHRIGHT = "patchright"
DRIVER_PLAYWRIGHT = "playwright"
DRIVER_DRISSIONPAGE = "drissionpage"
KNOWN_DRIVERS = (DRIVER_PATCHRIGHT, DRIVER_PLAYWRIGHT, DRIVER_DRISSIONPAGE)


def _import_async_playwright(name: str) -> Callable:
    """按驱动名 import 对应的 async_playwright(patchright / playwright API 兼容)。"""
    if name == DRIVER_PATCHRIGHT:
        from patchright.async_api import async_playwright  # type: ignore
        return async_playwright
    from playwright.async_api import async_playwright

    return async_playwright


def load_async_playwright(
    driver: str, log: logging.Logger
) -> tuple[Callable | None, str | None]:
    """解析驱动并返回 (async_playwright 可调用, 实际生效驱动名)。

    选不到/未装时回落;全不可用返 (None, None) → 池标记不可用,执行端点回 platform_down。
    drissionpage 暂未实现 → 警告并回落 patchright→playwright。
    """
    want = (driver or DRIVER_PATCHRIGHT).strip().lower()
    if want not in KNOWN_DRIVERS:
        log.warning("未知驱动 %s,回落 patchright", want, extra={"fields": {"driver": want}})
        want = DRIVER_PATCHRIGHT

    if want == DRIVER_DRISSIONPAGE:
        log.warning(
            "drissionpage 驱动暂未实现(同步+代理实例级,与 per-context 热换冲突);"
            "回落 patchright→playwright。详见 docs/pybrowser-anti-detection.md §4.1",
        )
        order = [DRIVER_PATCHRIGHT, DRIVER_PLAYWRIGHT]
    elif want == DRIVER_PLAYWRIGHT:
        order = [DRIVER_PLAYWRIGHT, DRIVER_PATCHRIGHT]
    else:
        order = [DRIVER_PATCHRIGHT, DRIVER_PLAYWRIGHT]

    for name in order:
        try:
            starter = _import_async_playwright(name)
        except ImportError:
            continue
        if name != want and want != DRIVER_DRISSIONPAGE:
            log.warning("驱动 %s 不可用,回落 %s", want, name)
        return starter, name

    return None, None
