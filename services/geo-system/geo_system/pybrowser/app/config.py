"""运行配置。

全部来自环境变量(由 Go 的 PySupervisor 拉起子进程时注入),而非命令行参数:
- token 走 env(GEO_PYBROWSER_TOKEN)不走 argv,防 `ps` 泄漏。
- chromium 路径由 Go 的 installer.go 解析后经 env 透传(本服务不自带浏览器)。

只监听 127.0.0.1:本服务是 geo-server 的本地子进程,绝不对外。
"""

from __future__ import annotations

import os
from dataclasses import dataclass, field


def _int_env(name: str, default: int) -> int:
    raw = os.environ.get(name, "").strip()
    if not raw:
        return default
    try:
        return int(raw)
    except ValueError:
        return default


def _bool_env(name: str, default: bool) -> bool:
    raw = os.environ.get(name, "").strip().lower()
    if not raw:
        return default
    return raw in ("1", "true", "yes", "on")


@dataclass(frozen=True)
class PoolConfig:
    """常驻浏览器池容量与回收策略(详见设计文档 §4)。"""

    # 常驻 Chromium 进程数(BrowserSlot)。每个 ~150-400MB RSS。
    max_slots: int = field(default_factory=lambda: _int_env("GEO_PYBROWSER_MAX_SLOTS", 3))
    # 启动期预热的最小 slot 数。0 = 懒启动(首个任务时再拉浏览器)。
    min_slots: int = field(default_factory=lambda: _int_env("GEO_PYBROWSER_MIN_SLOTS", 0))
    # 每个 slot 下最多并存的 IdentityContext 数。
    max_contexts_per_slot: int = field(
        default_factory=lambda: _int_env("GEO_PYBROWSER_MAX_CTX_PER_SLOT", 8)
    )
    # 全局 IdentityContext 上限(LRU+TTL 回收的触发线)。
    max_total_contexts: int = field(
        default_factory=lambda: _int_env("GEO_PYBROWSER_MAX_TOTAL_CTX", 24)
    )
    # 空闲 context 存活秒数(超时主动回收;现状缺的"主动回收")。
    context_idle_ttl_s: int = field(
        default_factory=lambda: _int_env("GEO_PYBROWSER_CTX_IDLE_TTL", 600)
    )
    # slot heartbeat 周期(秒)与单次 CDP 探活超时(秒)。
    heartbeat_interval_s: int = field(
        default_factory=lambda: _int_env("GEO_PYBROWSER_HEARTBEAT_INTERVAL", 30)
    )
    heartbeat_timeout_s: float = field(
        default_factory=lambda: float(_int_env("GEO_PYBROWSER_HEARTBEAT_TIMEOUT", 3))
    )


@dataclass(frozen=True)
class Config:
    # 监听地址。恒 127.0.0.1;端口默认 8230(geo-server 占 8200)。
    host: str = field(default_factory=lambda: os.environ.get("GEO_PYBROWSER_HOST", "127.0.0.1"))
    port: int = field(default_factory=lambda: _int_env("GEO_PYBROWSER_PORT", 8230))

    # Bearer token:与 Go 共享的本次启动随机密钥。缺失时鉴权拒绝一切(fail-closed)。
    token: str = field(default_factory=lambda: os.environ.get("GEO_PYBROWSER_TOKEN", ""))

    # Go installer.go 解析出的 chromium 二进制绝对路径。空 = 让 Playwright 自寻(开发兜底)。
    chromium_path: str = field(
        default_factory=lambda: os.environ.get("GEO_PYBROWSER_CHROMIUM_PATH", "")
    )

    # 与 geo-server 共享的 storage 根(截图/快照/临时文件落盘)。
    storage_dir: str = field(default_factory=lambda: os.environ.get("GEO_PYBROWSER_STORAGE_DIR", ""))

    # ── 发文失败调试包(脱敏 DOM 形状、网络元数据和稳定错误分类)──────────────────
    # 总开关(默认开):发布失败时把可用于排障的最小脱敏数据落盘到
    # <storage_dir>/selfmedia_debug/。正文、标题、Cookie/Storage、请求响应正文、
    # 原始控制台文本和截图均不写入；目录仍按内部诊断数据限制访问。
    debug_capture: bool = field(default_factory=lambda: _bool_env("GEO_PYBROWSER_DEBUG_CAPTURE", True))
    # 落盘根目录覆盖(空=用 <storage_dir>/selfmedia_debug;storage_dir 也空时回落系统临时目录)。
    debug_dir: str = field(default_factory=lambda: os.environ.get("GEO_PYBROWSER_DEBUG_DIR", ""))
    # 轮转:全局最多保留的调试包数量(超出按 mtime 删最旧),与最长保留天数。
    debug_max_bundles: int = field(default_factory=lambda: _int_env("GEO_PYBROWSER_DEBUG_MAX_BUNDLES", 300))
    debug_max_age_days: int = field(default_factory=lambda: _int_env("GEO_PYBROWSER_DEBUG_MAX_AGE_DAYS", 14))

    # 生产恒 headless;开发可关。
    headless: bool = field(default_factory=lambda: _bool_env("GEO_PYBROWSER_HEADLESS", True))

    # Windows 桌面登录专用：让有头 Chromium 跟随系统 DPI 并使用真实窗口尺寸。
    # 默认关闭，避免改变云端 headless viewer 的固定合成面与 DPR 行为。
    desktop_native_window: bool = False

    # 浏览器驱动(可插拔):patchright(默认,undetected drop-in)| playwright | drissionpage。
    # 详见 app/drivers.py 与 docs/pybrowser-anti-detection.md §4.1。
    driver: str = field(
        default_factory=lambda: os.environ.get("GEO_PYBROWSER_DRIVER", "patchright").strip().lower()
    )

    # 进度回调:Python 把 current_step POST 回 Go 的这个地址(空=不回调)。
    callback_base_url: str = field(
        default_factory=lambda: os.environ.get("GEO_PYBROWSER_CALLBACK_BASE", "")
    )

    pool: PoolConfig = field(default_factory=PoolConfig)

    def addr(self) -> str:
        return f"{self.host}:{self.port}"


_config: Config | None = None


def get_config() -> Config:
    """进程级单例。"""
    global _config
    if _config is None:
        _config = Config()
    return _config
