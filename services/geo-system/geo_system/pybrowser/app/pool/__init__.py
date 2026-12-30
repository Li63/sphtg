"""常驻浏览器池(详见 ../../docs/pybrowser-migration-design.md §4)。

三层模型:
  BrowserSlot(常驻 Chromium 进程)
    └── IdentityContext(BrowserContext,key=accountID|proxyURL|context-mode,绑定 per-context 代理 + 指纹)
          └── Page(每任务临时新建,用完关)

核心创新:Playwright per-context proxy —— 一个常驻 Chromium 挂多代理,
"换代理 = 在同一进程内新建带新代理的 context",不再像 go-rod 那样换代理=换进程。
"""

from .pool import BrowserPool, Lease, PoolUnavailableError
from .identity import IdentityContext
from .slot import BrowserSlot

__all__ = ["BrowserPool", "Lease", "PoolUnavailableError", "IdentityContext", "BrowserSlot"]
