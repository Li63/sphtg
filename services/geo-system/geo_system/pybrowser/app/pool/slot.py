"""BrowserSlot:一个常驻 Chromium 进程(Playwright Browser)。

用 proxy={"server":"per-context"} 启动作占位开关,随后每个 IdentityContext
在 new_context 时绑定各自代理 —— 一个进程挂多代理。

Slot 状态机:launching → ready → draining → dead。
heartbeat 超时即 dead → 异步杀进程 + 丢弃全部 context + 由 pool 重建(只影响这一个 slot,
不级联,这正是对现状"共享 chromium 毒化级联堵队列"的架构级修复)。
"""

from __future__ import annotations

import asyncio
import logging
import os
from enum import Enum
from typing import TYPE_CHECKING

from .fingerprint import Fingerprint, align_chrome_version
from .identity import ContextState, IdentityContext

if TYPE_CHECKING:
    from playwright.async_api import Browser, CDPSession, Playwright

    from ..config import Config

# Chromium 启动参数。
# 前 4 个对齐 Go launcher(browser.go:124-179);后续为 Playwright 专属防风控硬化。
_CHROMIUM_ARGS = [
    "--no-sandbox",
    # 窗口尺寸:仅对【no_viewport】context 生效(登录用)。0701 实测:有 viewport 的 context,
    # Playwright 按视口给页面开窗口、忽略本参(且新版 --headless=new 里 device-metrics/窗口都撑不动
    # screencast 合成面,顶死 ~713);唯有 no_viewport(不下 device-metrics)让页面直接用真实窗口 →
    # 合成面=窗口内高(实测 --window-size=1280,1000 → 合成面≈907≥登录所需 800)→ 底部确认键进帧。
    # 对 metric/发布(均有 viewport)无影响(它们窗口按视口算,忽略本参)。
    "--window-size=1280,1000",
    # 注:--disable-gpu 会强制 SwiftShader 软渲染 → WebGL renderer 字符串(声称 NVIDIA)与
    # readPixels 实际产物矛盾(反检测 #9)。无 GPU 的服务器上软渲染不可避免,根治需真 GPU,
    # 详见 docs/pybrowser-anti-detection.md §4。当前保留 Go parity。
    "--disable-gpu",
    "--disable-dev-shm-usage",
    "--disable-blink-features=AutomationControlled",
    # 防 WebRTC 经 STUN/ICE 泄漏代理后的真实 IP(击穿 per-context proxy)。反检测 #29。
    "--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
    "--webrtc-ip-handling-policy=disable_non_proxied_udp",
    # 后台联网隐私硬化:关组件更新/SafeBrowsing 更新/captive 探针/pings,避免从真实 IP 直发。反检测 #31。
    "--disable-background-networking",
    "--disable-component-update",
    "--no-pings",
    "--no-default-browser-check",
    "--disable-sync",
    # TODO(反检测 #30,依赖代理类型):SOCKS5 优先 + --disable-features=AsyncDns +
    #   --host-resolver-rules 按代理 EXCLUDE + 关 DoH;HTTP 代理由 chromium 转发域名解析。
    #   盲开会在某些代理类型下引入 DNS 泄漏,故按代理类型在 Go 侧决定后经 env 注入。
]
# 登录 viewer HiDPI 超采样倍数(环境变量 GEO_LOGIN_VIEWER_DPR 可调,默认 2;设 1=关闭回退原生 1x)。
# 作用:让 chromium 以该 DPR 渲染,交互式登录的 screencast 物理帧 = 逻辑尺寸 × DPR,前端把这张
# 高分辨率帧「压缩进当前显示框」→ 二维码/短信框/验证码/文字更清晰(需求:远程登录画面清晰化,
# 不是把内容放大占更多空间,而是同框内提升像素密度)。
#
# 隔离(零发文/测评回归的关键):--force-device-scale-factor 是浏览器进程级,但只对【不显式设
# device_scale_factor 的 context】生效。本项目里唯有 no_viewport 登录 context 不设 DSF(见
# create_context:186-187 有 viewport 的 metric/发布 context 恒 device_scale_factor=1.0),Playwright
# 会为它们下 Emulation.setDeviceMetricsOverride(deviceScaleFactor=1.0) 覆盖命令行 → DPR 恒 1。
# 故本参数只抬高登录 viewer 的像素密度,发文/测评的渲染/坐标/截图一律不受影响。
# 逻辑视口尺寸不随 DPR 变(仍 --window-size=1280,1000 → 合成面逻辑高≈907),人机验证/滑块坐标
# (前端按 device_width 逻辑像素换算)零影响;DPR=2 反而更贴近真实 Retina 用户。
def _read_login_viewer_dpr() -> int:
    try:
        v = int(os.getenv("GEO_LOGIN_VIEWER_DPR", "2"))
    except ValueError:
        return 2
    return v if 1 <= v <= 3 else 2


LOGIN_VIEWER_DPR = _read_login_viewer_dpr()
if LOGIN_VIEWER_DPR > 1:
    # 仅 >1 时注入:=1 时省略,保持与历史启动参数逐字一致(纯回退、零行为变化)。
    _CHROMIUM_ARGS.append(f"--force-device-scale-factor={LOGIN_VIEWER_DPR}")


def _chromium_args(config: "Config") -> list[str]:
    """Return launch flags without leaking cloud-viewer geometry into desktop mode."""
    if not getattr(config, "desktop_native_window", False):
        return list(_CHROMIUM_ARGS)

    # The desktop browser is a real Windows window. A fixed Linux viewer size, disabled
    # GPU and forced DPR fight Windows display scaling and make responsive sites render
    # at surprising proportions. Keep the security/network flags, but let Chromium use
    # the monitor's native DPI and maximize the window. CDP reinforces maximization once
    # the first page exists because some Chromium builds ignore --start-maximized during
    # Playwright's initial no-window launch.
    desktop_omitted = {
        "--no-sandbox",
        "--window-size=1280,1000",
        "--disable-gpu",
        "--disable-dev-shm-usage",
    }
    args = [arg for arg in _CHROMIUM_ARGS if arg not in desktop_omitted]
    args = [arg for arg in args if not arg.startswith("--force-device-scale-factor=")]
    args.append("--start-maximized")
    return args

# 去掉 Playwright 默认会带的自动化标志("Chrome 正受自动化软件控制")。
_IGNORE_DEFAULT_ARGS = ["--enable-automation"]

# 登录 viewer 弹窗修复(仅 no_viewport 登录 context 注入)。修豆包登录框被拉满视口高:
# 根因(0703 生产同款 Linux Chrome 128/149 容器实测坐实):Linux 版 Chrome 把字节 Semi Design 模态用 flex
# 拉满整个视口高(`.semi-modal-body{flex:1 1 auto}` 在全高 flex 父容器里长满)——内容挤顶部、下方一大片空白
# (Windows 渲染同一 CSS 是紧凑的)。逐一证伪:非我方注入/非 chromium 版本/非 no_viewport/非 headless
# (headful+Xvfb 也拉),唯一变量是 OS。修=把 Semi 模态高度约束回内容高(容器实测 913→342 紧凑居中,0703 已上线实测)。
# add_init_script 对所有帧 document-start 生效;纯附加 <style>、只放宽不改行为。见记忆 doubao-modal-linux-flex-stretch-0703。
# Patchright + 实际 per-context HTTP proxy 下，任意 add_init_script（即使 noop）都足以破坏
# GB2312/GBK 解码。列举网必须由 create_context(no_init_scripts=True) 完全跳过本脚本和指纹脚本；
# 修改本脚本内容或延迟 DOM 写入均不能修复该驱动问题。
# (人机验证码底栏被裁是另一处修复,在 api/login.py 的 _fit_captcha_iframe——因验证码是跨域 OOPIF,init-script
#  注不进去,故由 Python 侧 frame.evaluate 读内容高 + page.evaluate 撑 iframe。)
_LOGIN_MODAL_FIX_JS = r"""
(() => {
  try {
    var css =
      '.semi-modal.semi-modal-centered{height:auto!important;align-self:center!important;margin:auto!important;}' +
      '.semi-modal-content{height:auto!important;}' +
      '.semi-modal-body{flex:0 1 auto!important;height:auto!important;min-height:0!important;}';
    var apply = function () {
      try {
        if (document.getElementById('__geo_modal_fix__')) return;
        var s = document.createElement('style');
        s.id = '__geo_modal_fix__';
        s.textContent = css;
        (document.head || document.documentElement).appendChild(s);
      } catch (e) {}
    };
    apply();
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', apply, { once: true });
    }
  } catch (e) {}
})();
"""


class SlotState(str, Enum):
    LAUNCHING = "launching"
    READY = "ready"
    DRAINING = "draining"
    DEAD = "dead"


class BrowserSlot:
    def __init__(self, slot_id: int, config: "Config", log: logging.Logger) -> None:
        self.slot_id = slot_id
        self._cfg = config
        self._log = log
        self.state = SlotState.LAUNCHING
        self.contexts: dict[str, IdentityContext] = {}
        self._browser: "Browser | None" = None
        self._hb_cdp: "CDPSession | None" = None
        # 真实 chromium 版本(用于 UA 对齐;命门:jianshu/bilibili 校验真实版本)。
        self._real_chrome: str = ""

    async def launch(self, playwright: "Playwright", timeout_s: float = 60.0) -> None:
        launch_kwargs: dict = {
            "headless": self._cfg.headless,
            "args": _chromium_args(self._cfg),
            "ignore_default_args": _IGNORE_DEFAULT_ARGS,
            # per-context proxy 占位开关:必须 launch 时声明(带 http:// scheme),才能在 new_context 覆盖。
            "proxy": {"server": "http://per-context"},
        }
        if self._cfg.chromium_path:
            launch_kwargs["executable_path"] = self._cfg.chromium_path
        elif getattr(self._cfg, "desktop_native_window", False):
            # Stable system Chrome only. In particular, do not omit the target here:
            # Playwright would then silently use its managed Chromium build.
            launch_kwargs["channel"] = "chrome"
        # 硬超时:chromium 冷启动若 hang,本调用是在 BrowserPool 全局锁内执行的,永挂会 wedge 整个池
        # (acquire/release/heartbeat 全堵)。playwright 自带默认超时,这里再加 asyncio 兜底防边界情况。
        self._browser = await asyncio.wait_for(
            playwright.chromium.launch(**launch_kwargs), timeout=timeout_s
        )
        # Playwright Browser.version 形如 "131.0.6778.33";拼成 "Chrome/<ver>" 供 UA 对齐。
        try:
            self._real_chrome = self._browser.version
        except Exception:  # noqa: BLE001
            self._real_chrome = ""
        try:
            self._hb_cdp = await self._browser.new_browser_cdp_session()
        except Exception:  # noqa: BLE001 个别版本不支持 → 降级靠连接状态探活
            self._hb_cdp = None
        self.state = SlotState.READY
        self._log.info(
            "browser slot launched",
            extra={"fields": {
                "slot": self.slot_id,
                "headless": self._cfg.headless,
                "chrome": self._real_chrome,
            }},
        )

    def has_capacity(self) -> bool:
        return (
            self.state == SlotState.READY
            and len(self.contexts) < self._cfg.pool.max_contexts_per_slot
        )

    async def create_context(
        self,
        key: str,
        fingerprint: Fingerprint,
        proxy_url: str,
        timeout_s: float = 30.0,
        *,
        no_viewport: bool = False,
        no_init_scripts: bool = False,
    ) -> IdentityContext:
        assert self._browser is not None
        # UA 版本对齐到真实 chromium(取不到真实版本则原样)。
        aligned_ua = fingerprint.ua
        if self._real_chrome:
            aligned_ua = align_chrome_version(fingerprint.ua, "Chrome/" + self._real_chrome)
        ua_metadata = fingerprint.ua_metadata()

        ctx_kwargs: dict = {
            "user_agent": aligned_ua,
            "locale": fingerprint.locale,
            "timezone_id": fingerprint.timezone,
            "extra_http_headers": {"Accept-Language": fingerprint.accept_language},
            # ⭐CSP 旁路(根治简书类「SPA 永不挂载」):patchright 注入隐身 init-script 时会给文档
            # 注入带 nonce 的 <script> 并把该 nonce 写进 CSP;一旦 script-src 出现 nonce,浏览器按 CSP3
            # 规范【忽略 'unsafe-inline'】,连带把【站点自身无 nonce 的内联脚本】一起拦死 —— 简书 /writer 的
            # webpack JSONP 引导脚本即被拦 → 入口永不执行 → 编辑器/标题框永不渲染 → platform_down「标题框未出现」。
            # bypass_csp 关 CSP 强制后,注入脚本与站点内联脚本都能跑;对任何 nonce-CSP 的自媒体 SPA 通用,
            # 是注入式驱动(patchright)的标准配套(只放宽限制、不改站点行为,反检测不受影响)。
            "bypass_csp": True,
        }
        # 视口:默认下 device-metrics 到指纹视口(metric/发布,反检测按指纹一致)。
        # no_viewport(登录用):不下 device-metrics,页面直接用真实窗口(--window-size=1280,1000)——
        #   这是让 screencast 合成面≥800、消除登录 viewer 底部裁切的唯一有效手段(见 _CHROMIUM_ARGS 注释;
        #   新版 --headless=new 下有 viewport 时 device-metrics/窗口都撑不动合成面)。
        if no_viewport:
            ctx_kwargs["no_viewport"] = True
        else:
            ctx_kwargs["viewport"] = {"width": fingerprint.viewport_w, "height": fingerprint.viewport_h}
            ctx_kwargs["device_scale_factor"] = 1.0
        if proxy_url:
            ctx_kwargs["proxy"] = _proxy_to_playwright(proxy_url)
        else:
            # launch 用 per-context 占位({"server":"http://per-context"})开启 per-context 代理;
            # 无代理的 context 必须**显式 bypass 全部**才能直连,否则 chromium 拿占位当真代理
            # → net::ERR_PROXY_CONNECTION_FAILED(真站实测;direct:// 不被识别,bypass:"*" 才行)。
            ctx_kwargs["proxy"] = {"server": "http://per-context", "bypass": "*"}
        # 硬超时:new_context / add_init_script 在 BrowserPool 全局锁内执行,Playwright new_context 无内建
        # 超时,浏览器进程存活但 CDP wedge 时可无限挂 → 永久 wedge 整个池。超时则关掉刚建的 context 避免孤儿。
        context = await asyncio.wait_for(
            self._browser.new_context(**ctx_kwargs), timeout=timeout_s
        )
        try:
            # Patchright 在「实际 per-context HTTP proxy + 任意 context.add_init_script +
            # GB2312/GBK」组合下会把文档错误锁成 UTF-8。列举网专用 no_init_scripts
            # context 必须完全跳过所有 context init script，不能只延迟脚本里的 DOM 写入。
            if not no_init_scripts:
                # 14 段反检测脚本在文档加载前注入(EvalOnNewDocument 等价物,context 级对所有页/帧生效)。
                await asyncio.wait_for(
                    context.add_init_script(fingerprint.override_js()), timeout=timeout_s
                )
                # 登录 viewer 弹窗修复:仅登录(no_viewport)context 注入,修 Linux Chrome 把 Semi 模态拉满视口高。
                if no_viewport and not getattr(self._cfg, "desktop_native_window", False):
                    await asyncio.wait_for(
                        context.add_init_script(_LOGIN_MODAL_FIX_JS), timeout=timeout_s
                    )
        except Exception:  # noqa: BLE001 含超时:关掉已建 context 防孤儿后上抛
            try:
                await context.close()
            except Exception:  # noqa: BLE001
                pass
            raise

        identity = IdentityContext(
            key=key,
            context=context,
            fingerprint=fingerprint,
            proxy_url=proxy_url,
            aligned_ua=aligned_ua,
            ua_metadata=ua_metadata,
        )
        if not no_init_scripts:
            identity.enable_worker_override()
        self.contexts[key] = identity
        return identity

    async def adapt_native_window(
        self,
        page,
        timeout_s: float = 5.0,
        *,
        strict: bool = False,
    ) -> None:
        """Maximize a headed desktop page while keeping its no-viewport layout responsive."""
        if not getattr(self._cfg, "desktop_native_window", False):
            return
        session = None
        try:
            session = await asyncio.wait_for(
                page.context.new_cdp_session(page), timeout=timeout_s
            )
            result = await asyncio.wait_for(
                session.send("Browser.getWindowForTarget"), timeout=timeout_s
            )
            window_id = result.get("windowId") if isinstance(result, dict) else None
            if window_id is None:
                if strict:
                    raise RuntimeError("浏览器未返回可适配的原生窗口")
                return
            await asyncio.wait_for(
                session.send(
                    "Browser.setWindowBounds",
                    {"windowId": window_id, "bounds": {"windowState": "maximized"}},
                ),
                timeout=timeout_s,
            )
        except Exception as exc:  # noqa: BLE001 maximization failure must not block login
            self._log.debug(
                "desktop browser window maximization skipped",
                extra={"fields": {"slot": self.slot_id, "error_type": type(exc).__name__}},
            )
            if strict:
                raise RuntimeError("无法将桌面发布浏览器适配到当前显示器") from exc
        finally:
            if session is not None:
                try:
                    await asyncio.wait_for(session.detach(), timeout=2)
                except Exception:  # noqa: BLE001
                    pass

    async def drop_context(self, key: str) -> None:
        identity = self.contexts.pop(key, None)
        if identity is not None:
            await identity.close()

    async def heartbeat(self, timeout_s: float) -> bool:
        if self.state != SlotState.READY:
            return False
        if self._hb_cdp is None:
            return self._browser is not None and self._browser.is_connected()
        try:
            await asyncio.wait_for(self._hb_cdp.send("Browser.getVersion"), timeout=timeout_s)
            return True
        except Exception:  # noqa: BLE001
            return False

    async def close(self) -> None:
        self.state = SlotState.DEAD
        for identity in list(self.contexts.values()):
            identity.state = ContextState.CLOSED
        self.contexts.clear()
        if self._browser is not None:
            try:
                await self._browser.close()
            except Exception:  # noqa: BLE001
                pass
            self._browser = None


def _proxy_to_playwright(proxy_url: str) -> dict:
    """把 http://user:pass@host:port 拆成 Playwright proxy dict。

    Playwright 原生支持 server+username+password,无需像 go-rod 那样走 CDP
    Fetch.continueWithAuth 常驻 goroutine 应答认证。
    """
    from urllib.parse import urlsplit

    parts = urlsplit(proxy_url)
    scheme = parts.scheme or "http"
    host = parts.hostname or ""
    port = f":{parts.port}" if parts.port else ""
    out: dict = {"server": f"{scheme}://{host}{port}"}
    if parts.username:
        out["username"] = parts.username
    if parts.password:
        out["password"] = parts.password
    return out
