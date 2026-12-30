"""Publisher 注册表(对齐 Go platform/registry.go)。

各平台模块在**导入时**(模块底部)调 register(code, factory) 完成自注册。
autodiscover() 用 pkgutil 把 app/publishers 下所有非框架模块都 import 一遍触发各自 register
—— 等价 Go 各平台 init() + blank-import,但无需任何人手维护 import 清单(避免 Go 侧那种
"忘了 blank-import 导致平台没注册"的坑)。
"""

from __future__ import annotations

import importlib
import pkgutil
from collections.abc import Callable

from ..logging import get_logger
from .base import Publisher

_log = get_logger("publishers.registry")

# 框架模块(非平台 publisher),autodiscover 时跳过。
_FRAMEWORK_MODULES = frozenset(
    {"base", "registry", "browserkit", "scaffold", "healthcheck", "mdrender", "formkit", "__init__"}
)

_registry: dict[str, Callable[[], Publisher]] = {}
_discovered = False


def register(code: str, factory: Callable[[], Publisher]) -> None:
    if not code or factory is None:
        raise ValueError("register: empty code or nil factory")
    if code in _registry:
        raise ValueError(f"register: code {code!r} already registered")
    _registry[code] = factory


def get(code: str) -> Publisher:
    factory = _registry.get(code)
    if factory is None:
        from ..errors import UnsupportedError

        raise UnsupportedError(f"unsupported platform: {code}")
    return factory()


def known() -> list[str]:
    return sorted(_registry.keys())


def autodiscover() -> None:
    """导入 app/publishers 下所有非框架模块,触发各自的 register()(进程级幂等)。

    幂等保证:首次调用后置 _discovered=True,后续调用直接返回;Python 模块缓存也保证同一模块
    只 import 一次(register 只跑一次,不会触发"重复注册" ValueError)。单个平台模块 import 失败
    只记 warning 跳过(资源层韧性:一个坏 publisher 不拖垮其它平台,对齐"卡死不级联"原则)。
    """
    global _discovered
    if _discovered:
        return
    _discovered = True
    pkg = importlib.import_module(__package__)
    for mod in pkgutil.iter_modules(pkg.__path__):
        if mod.name in _FRAMEWORK_MODULES:
            continue
        full = f"{__package__}.{mod.name}"
        try:
            importlib.import_module(full)
        except Exception as exc:  # noqa: BLE001
            _log.warning(
                "publisher 模块自动发现导入失败,已跳过",
                extra={"fields": {"module": full, "err": str(exc)}},
            )
