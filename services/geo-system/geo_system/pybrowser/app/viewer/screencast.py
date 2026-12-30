"""CDP screencast 双向桥 —— 逐字节移植 Go prober/viewer.go(RunViewer)。

架构(对应 Go viewer.go 头注释):
    前端 <WS> Go 反代边缘 <WS> Python(本桥)<裸 CDP> chromium
    ────────                ───────────────              ──────────
Go 只做哑字节反代(portal JWT + TenantGate + 归属在 Go 边缘做);真正的 screencast 推帧 +
输入回灌在这里,用 Playwright 的 context.new_cdp_session(page) 走裸 CDP 实现。

命门(与 Go 1:1,改任意一条都会复现 2026-06-12 CSDN 黑屏类故障):
  1. bringToFront:screencast 只对前台 target 产帧,启动前先抢前台。
  2. 无条件 800ms captureScreenshot 保活:绝不依赖 screencast 先成功;最近 ~1.2s 没有
     真帧就主动截图推一帧(~1.25fps 兜底),screencast 一旦产帧就跳过截图用高帧率真帧。
  3. 每帧先 ack 后写 WS:screencastFrameAck 必须先于写 WS,顺序错了 chromium 卡 30s+ 后 OOM。
  4. 每个 CDP 调用 asyncio.wait_for(3~4s):页面处于「导航黑洞挂起」时单次 CDP 调用可能永不
     返回,绝不允许卡死主流程(Go 用 page.Timeout,这里用 asyncio.wait_for 取代 goroutine+select)。
  5. 功能键 rawKeyDown + WindowsVirtualKeyCode:退格/回车/方向键/Ctrl 组合等无 Text 的键
     必须 rawKeyDown 且带虚拟键码,否则远端完全不生效;可打印字符仍用 keyDown + text。
  6. 首次 startScreencast 失败绝不退出:只记日志,由 800ms watchdog 持续重试 + 截图兜底接管。

asyncio 取代 Go 的 goroutine+select:
  - 帧推送   = CDP 事件回调(ack 后进单槽)→ 发送协程(_frame_sender_loop)写 WS
  - 截图保活 = 一个 800ms ticker task(_keepalive_loop)
  - 输入读取 = 主协程读 WS 循环(_input_loop,只入队不派发)
  - 输入派发 = 专用协程(_input_dispatch_loop)顺序消费队列
  - 退出协调 = _stop Event + page close 监听(取代 stopCh/ctx.Done)

0712 性能改造(快速操作卡顿/画面延迟)+ popup 跟随(企鹅号 QQ 登录弹标签页):
  A. 帧发送 latest-wins 单槽:此前每帧 spawn task 抢 _write_lock 串行写 WS,公网/反代慢时
     帧在锁队列上无界积压 → 画面延迟持续增长。改为「单槽覆盖 + 专用发送协程」:发送慢时新帧
     覆盖旧帧,延迟恒 ≤1 帧,帧率自适应带宽(Go 反代是阻塞直转无缓冲,TCP 背压能传导到这里)。
  B. 输入读取/派发解耦 + 合并:此前 _input_loop 每条输入 await 一次 CDP(时间盒 3s),页面
     繁忙时队头阻塞,快速点击/拖动的事件排队 → 操作延迟。改为读 WS 只入队(永不被 CDP 阻塞),
     专用协程顺序派发;队列内连续 mousemove 只留最新、连续 wheel 合并 delta(down/up/key
     绝不丢),CDP 时间盒降到 1.5s。保序:单消费协程,先进先出。
  C. 帧 JSON 手拼:base64([A-Za-z0-9+/=])无需 JSON 转义,绕过 json.dumps 对 300KB+ 字符串
     的转义扫描,省每帧一次大字符串开销。
  D. popup 跟随(仅交互式登录,readonly 旁观不启用):企鹅号选 QQ 登录会 window.open 弹出
     graph.qq.com 授权标签页,旧桥钉死初始 page → 弹页不透传无法扫码/输密码。现监听 context
     "page" 事件:新页出现即整体切换(旧 cast 停,新页 new_cdp_session + startScreencast +
     输入派发跟随);popup 关闭自动切回最近存活页(QQ 授权完成回跳主页面继续)。主页面关闭且
     无处可切才停桥。
"""

from __future__ import annotations

import asyncio
import json
from collections import deque
from dataclasses import dataclass
from typing import TYPE_CHECKING, Any
from weakref import WeakSet

from ..logging import get_logger
from .sessions import ViewerSession

if TYPE_CHECKING:
    from playwright.async_api import CDPSession, Page
    from starlette.websockets import WebSocket

_log = get_logger("viewer.screencast")


# 登录视口方案(0701 实测锁定):交互式登录 context 走【no_viewport】(见 pool/slot.py create_context),
# 页面直接用真实窗口(--window-size=1280,1000)→ screencast 合成面≈907≥800、人机验证确认键进帧。
# 废弃手段(实测无效,勿复活):① set_viewport/device-metrics 只撑布局撑不动合成面(新版 --headless=new);
# ② Browser.setWindowBounds 改了窗口但合成面不跟随;③ --window-size 对有 viewport 的 context 被 Playwright
# 按视口覆盖。故登录侧不再对页面 set_viewport / setWindowBounds。


@dataclass
class ViewerOpts:
    """screencast 行为参数(零值=推荐默认,对齐 Go ViewerOpts)。"""

    format: str = "jpeg"  # "jpeg" | "png"(png 文件大 5-10x,带宽撑不住)
    quality: int = 60  # 1-100(70 以上人眼基本无差,带宽 +30%)
    max_width: int = 1280  # 逻辑取景宽(CSS 像素);物理上限 = max_width × device_scale_factor
    max_height: int = 720  # 逻辑取景高(CSS 像素);物理上限 = max_height × device_scale_factor
    every_nth_frame: int = 2  # 1 在快速场景内存涨,3 卡顿明显
    # HiDPI 超采样倍数:登录 viewer 传 2(chromium 以 DPR=2 渲染,物理帧=逻辑×2)。据此把 CDP
    # startScreencast 的 maxWidth/maxHeight 放大到物理分辨率,否则 maxWidth=1280 会把 2x 物理帧
    # 降采样回 1280、抹掉超采样收益。帧 metadata 的 device_width 仍是逻辑像素(CDP deviceWidth),
    # 前端坐标基准不变;前端按 JPEG 真实像素建 canvas backing、CSS 缩回当前框显示 → 更清晰。
    device_scale_factor: int = 1

    def normalized(self) -> "ViewerOpts":
        return ViewerOpts(
            format=self.format or "jpeg",
            quality=self.quality or 60,
            max_width=self.max_width or 1280,
            max_height=self.max_height or 720,
            every_nth_frame=self.every_nth_frame or 2,
            device_scale_factor=self.device_scale_factor if self.device_scale_factor >= 1 else 1,
        )


# ── 键盘:KeyboardEvent.code → Windows 虚拟键码(移植 viewer.go keyCodeByCode)───────
_KEYCODE_BY_CODE: dict[str, int] = {
    "Backspace": 8, "Tab": 9, "Enter": 13, "NumpadEnter": 13,
    "ShiftLeft": 16, "ShiftRight": 16, "ControlLeft": 17, "ControlRight": 17,
    "AltLeft": 18, "AltRight": 18, "Pause": 19, "CapsLock": 20, "Escape": 27, "Space": 32,
    "PageUp": 33, "PageDown": 34, "End": 35, "Home": 36,
    "ArrowLeft": 37, "ArrowUp": 38, "ArrowRight": 39, "ArrowDown": 40,
    "Insert": 45, "Delete": 46,
    "MetaLeft": 91, "MetaRight": 92, "ContextMenu": 93,
    "Semicolon": 186, "Equal": 187, "Comma": 188, "Minus": 189, "Period": 190,
    "Slash": 191, "Backquote": 192, "BracketLeft": 219, "Backslash": 220,
    "BracketRight": 221, "Quote": 222,
}


def virtual_key_code(code: str, key: str) -> int:
    """反查 Windows 虚拟键码(移植 viewer.go virtualKeyCode):先查功能键表,再按规律计算。"""
    vk = _KEYCODE_BY_CODE.get(code)
    if vk is not None:
        return vk
    if code.startswith("Key") and len(code) == 4:  # KeyA..KeyZ → 65..90
        c = code[3]
        if "A" <= c <= "Z":
            return ord(c)
    elif code.startswith("Digit") and len(code) == 6:  # Digit0..Digit9 → 48..57
        d = code[5]
        if "0" <= d <= "9":
            return ord(d)
    elif code.startswith("Numpad") and len(code) == 7:  # Numpad0..Numpad9 → 96..105
        d = code[6]
        if "0" <= d <= "9":
            return 96 + (ord(d) - ord("0"))
    elif code.startswith("F"):  # F1..F12 → 112..123
        try:
            n = int(code[1:])
            if 1 <= n <= 12:
                return 111 + n
        except ValueError:
            pass
    if len(key) == 1:  # 单字符 key 兜底
        c = key[0]
        if "a" <= c <= "z":
            return ord(c) - 32
        if ("A" <= c <= "Z") or ("0" <= c <= "9"):
            return ord(c)
    return 0


def _mouse_button(s: str) -> str:
    """前端 button 名 → CDP InputMouseButton 字符串(移植 viewer.go mouseButton)。"""
    if s in ("left", "right", "middle", "back", "forward"):
        return s
    return "none"


class ScreencastBridge:
    """在一个 page 上跑双向 CDP 中转,阻塞直到 WS 断开 / page 关闭 / 出错。

    对应 Go RunViewer。readonly=True(发布旁观)时只推帧、绝不派发输入。
    """

    def __init__(
        self,
        page: "Page",
        websocket: "WebSocket",
        opts: ViewerOpts | None = None,
        *,
        readonly: bool = False,
        session: ViewerSession | None = None,
    ) -> None:
        self._page = page
        self._ws = websocket
        self._opts = (opts or ViewerOpts()).normalized()
        self._readonly = readonly
        self._session = session
        self._cdp: "CDPSession | None" = None
        self._write_lock = asyncio.Lock()  # WS 非线程/任务安全:推帧 + 保活 + 剪贴板都写,串行化
        self._stop = asyncio.Event()
        self._loop = asyncio.get_event_loop()
        # screencast 真帧时间戳(秒,event loop 单调时钟):只统计 screencast 真帧,截图保活不更新。
        self._last_frame_ts = self._loop.time()
        # 一次性视口诊断门闩(仅交互式登录会话打一次 VIEWPORT_DIAG,复验窗口修复)。
        self._diag_logged = False
        # 短命后台任务(逐帧 ack+转发 / 关 WS)用自清理集合:done 回调 discard,绝不无界堆积。
        # ⭐命门(抖音登录卡死根因):此前用 list 且每帧 append 一个【永不移除】的任务 —— 15min 交互式
        # 登录会累积上万个已完成 Task 对象,内存膨胀 + GC/调度压力 → 实时画面卡顿、输入失灵(重页如抖音
        # 登录反爬 JS 繁忙时尤甚)。改自清理集合后在途任务数恒为 ack 协议天然上限(~1),内存稳定。
        self._bg_tasks: set[asyncio.Task] = set()
        self._keepalive_task: asyncio.Task | None = None
        # 帧发送 latest-wins 单槽(改造 A):槽里只留最新一帧的 JSON 文本,发送协程消费。
        self._pending_frame: str | None = None
        self._frame_ready = asyncio.Event()
        self._sender_task: asyncio.Task | None = None
        # 输入队列(改造 B):读 WS 协程只入队,派发协程顺序消费;move/wheel 在队列上合并。
        self._input_q: deque[dict] = deque()
        self._input_ready = asyncio.Event()
        self._dispatcher_task: asyncio.Task | None = None
        # popup 跟随(改造 D):仅交互式登录启用;_home_page=初始主页面,切换互斥防并发重入。
        self._follow_popups = not self._is_readonly
        self._home_page = page
        self._switching = False
        self._close_hooked: "WeakSet" = WeakSet()  # 已挂 close 回调的 page(防重复挂钩堆积)

    # ── CDP 时间盒封装(取代 Go 的 page.Timeout(3s))──────────────────────────────
    async def _cdp_send(self, method: str, params: dict | None = None, timeout: float = 3.0) -> Any:
        """单次 CDP 调用配时间盒;失败/超时返回 None(绝不让一次调用卡死整桥)。"""
        if self._cdp is None:
            return None
        try:
            return await asyncio.wait_for(self._cdp.send(method, params or {}), timeout=timeout)
        except Exception as exc:  # noqa: BLE001 包含 asyncio.TimeoutError
            _log.debug("cdp send failed", extra={"fields": {"method": method, "err": str(exc)}})
            return None

    def _spawn_bg(self, coro) -> None:
        """派生一个短命后台任务并登记到自清理集合(done 即从集合移除,杜绝任务对象堆积)。"""
        try:
            task = asyncio.ensure_future(coro)
        except RuntimeError:
            return  # 无运行中的事件循环(不该发生)
        self._bg_tasks.add(task)
        task.add_done_callback(self._bg_tasks.discard)

    async def _write_json(self, msg: dict) -> bool:
        """串行写 WS;失败返回 False 并触发停止(对齐 Go writeJSON + stop())。"""
        try:
            async with self._write_lock:
                await self._ws.send_text(json.dumps(msg, ensure_ascii=False))
            return True
        except Exception as exc:  # noqa: BLE001 对端断开 / 连接已关
            _log.debug("write ws failed", extra={"fields": {"err": str(exc)}})
            self._stop.set()
            return False

    @property
    def _is_readonly(self) -> bool:
        return self._session.readonly if self._session is not None else self._readonly

    def _on_mode_changed(self, readonly: bool) -> None:
        if readonly:
            self._input_q.clear()
        self._spawn_bg(self._write_json({
            "type": "status", "status": "mode_changed", "readonly": readonly,
        }))

    # ── 主流程 ────────────────────────────────────────────────────────────────
    async def run(self) -> str:
        """阻塞直到任一退出信号。返回退出原因(client_closed/page_closed/error)。"""
        if self._session is not None:
            self._session.add_mode_listener(self._on_mode_changed)
        try:
            return await self._run()
        finally:
            await self._shutdown()

    async def _run(self) -> str:
        if not await self._attach(self._page):
            return "error"

        # popup 跟随(改造 D):仅交互式登录监听 context 新页(QQ 授权 window.open 等),出现即切换。
        # 登录 context 为该账号独享(pool.acquire per-account),不会收到无关 page。
        if self._follow_popups:
            try:
                self._page.context.on("page", self._on_context_page)
            except Exception as exc:  # noqa: BLE001 context 已散(极端竞态)不影响主流程
                _log.debug("hook context page failed", extra={"fields": {"err": str(exc)}})

        # 截图保活 + 节流重启 watchdog(命门②);长命任务单独持有,shutdown 显式取消。
        self._keepalive_task = asyncio.create_task(self._keepalive_loop(), name="viewer-keepalive")
        # 帧发送协程(改造 A):单槽 latest-wins,WS 慢时自动丢旧帧。
        self._sender_task = asyncio.create_task(self._frame_sender_loop(), name="viewer-sender")
        # 输入派发协程(改造 B):顺序消费输入队列,读 WS 永不被 CDP 阻塞。
        self._dispatcher_task = asyncio.create_task(
            self._input_dispatch_loop(), name="viewer-dispatch"
        )

        # 输入读取(主协程):读 WS → 入队,阻塞直到断开。
        return await self._input_loop()

    async def _attach(self, page: "Page") -> bool:
        """把桥绑到 page:建 CDP session + enable + 抢前台 + startScreencast + 推首帧。
        初次 run 和 popup 切换共用(可重入);失败返回 False,不改桥状态语义。"""
        try:
            cdp = await page.context.new_cdp_session(page)
        except Exception as exc:  # noqa: BLE001
            _log.warning("new_cdp_session failed", extra={"fields": {"err": str(exc)}})
            return False
        self._cdp = cdp
        self._page = page

        # page 关闭 → 按身份处理(当前页是 popup 则切回,是主页面则停桥)。WeakSet 防重复挂钩
        # (home→popup→home 往返时同一 page 只挂一次)。
        if page not in self._close_hooked:
            self._close_hooked.add(page)
            page.on(
                "close",
                lambda _=None, p=page: self._loop.call_soon_threadsafe(self._on_page_closed, p),
            )

        # Page 域事件须先 enable(rod 自动 enable,裸 CDP 必须显式)。
        await self._cdp_send("Page.enable", {})
        # 命门①:启动前 bringToFront 抢回前台(screencast 只对前台 target 产帧)。
        await self._cdp_send("Page.bringToFront", {})
        # 命门⑥:首次 startScreencast 失败绝不退出,只记日志,由 watchdog 重试 + 截图兜底接管。
        if not await self._start_cast():
            _log.debug("initial startScreencast failed, fallback watchdog will retry + screenshot")
        # 帧推送走 CDP 事件回调(命门③ 先 ack 后写)。
        cdp.on("Page.screencastFrame", self._on_screencast_frame)
        # 立即推一帧截图作首帧:即便 screencast 启动失败/首帧未到,前端也立刻有画面。
        first = await self._capture_fallback_frame()
        if first is not None:
            self._enqueue_frame(first)
        return True

    # ── popup 跟随(改造 D)────────────────────────────────────────────────────
    def _on_context_page(self, page: "Page") -> None:
        """context 冒出新 page(window.open / target=_blank):切过去跟随展示。"""
        if self._stop.is_set():
            return
        self._spawn_bg(self._switch_to(page))

    def _on_page_closed(self, page: "Page") -> None:
        if self._stop.is_set() or page is not self._page:
            return  # 关的不是当前展示页(后台残留 popup)→ 无感
        if self._follow_popups and page is not self._home_page:
            # 当前 popup 关闭(如 QQ 授权完成自动关窗)→ 切回最近存活页(通常是回跳后的主页面)。
            self._spawn_bg(self._switch_to(self._pick_fallback_page()))
            return
        # 主页面关闭(或不跟随 popup)→ 停桥 + 关 WS,让 receive 立刻返回(取代 Go GetSessionPage→nil)。
        self._stop.set()
        self._spawn_bg(self._safe_close_ws())

    def _pick_fallback_page(self) -> "Page | None":
        """当前页关闭后选下一个展示页:context 里最新的存活 page(创建序=栈序,多层 popup 逐层回退),
        都没了返回 None(由 _switch_to 停桥)。"""
        try:
            pages = [p for p in self._page.context.pages if not p.is_closed() and p is not self._page]
        except Exception:  # noqa: BLE001 context 已散
            pages = []
        return pages[-1] if pages else None

    async def _switch_to(self, page: "Page | None") -> None:
        """把整座桥切到另一个 page(停旧 cast → detach → attach 新页)。
        并发切换取最先到者(后到丢弃);切换失败回退存活页,无处可去才停桥。"""
        if self._stop.is_set() or self._switching:
            return
        self._switching = True
        try:
            if page is None or page is self._page:
                if page is None:
                    self._stop.set()
                    self._spawn_bg(self._safe_close_ws())
                return
            try:
                if page.is_closed():
                    return
            except Exception:  # noqa: BLE001
                return
            old_cdp, self._cdp = self._cdp, None  # 置空防 keepalive 在空窗期用旧 session
            if old_cdp is not None:
                try:
                    await asyncio.wait_for(old_cdp.send("Page.stopScreencast", {}), timeout=2.0)
                except Exception:  # noqa: BLE001 旧页可能已死
                    pass
                try:
                    await old_cdp.detach()
                except Exception:  # noqa: BLE001
                    pass
            if await self._attach(page):
                _log.info(
                    "viewer switched page",
                    extra={"fields": {"url": (page.url or "")[:120]}},
                )
                return
            # 新页 attach 失败(可能秒开秒关):回退最近存活页;无处可去停桥。
            fallback = self._pick_fallback_page()
            if fallback is None or not await self._attach(fallback):
                self._stop.set()
                self._spawn_bg(self._safe_close_ws())
        finally:
            self._switching = False

    async def _safe_close_ws(self) -> None:
        try:
            await self._ws.close()
        except Exception:  # noqa: BLE001
            pass

    async def _start_cast(self) -> bool:
        """启动 screencast(可重入:watchdog 黑屏自愈反复调)。成功返回 True。"""
        opts = self._opts
        # 物理上限 = 逻辑取景 × DPR:登录 viewer DPR=2 时 maxWidth 1280→2560,让 2x 物理帧原样回传
        # (不降采样);非登录 DPR=1 时与旧行为逐字一致。CDP maxWidth/maxHeight 是"只缩不放"的上限。
        dsf = opts.device_scale_factor if opts.device_scale_factor >= 1 else 1
        params: dict = {
            "format": opts.format if opts.format in ("jpeg", "png") else "jpeg",
            "maxWidth": opts.max_width * dsf,
            "maxHeight": opts.max_height * dsf,
            "everyNthFrame": opts.every_nth_frame,
        }
        if params["format"] == "jpeg":
            params["quality"] = opts.quality  # quality 仅对 jpeg 生效
        res = await self._cdp_send("Page.startScreencast", params)
        return res is not None

    # ── 帧推送:CDP 事件回调(命门③ 先 ack 后写)─────────────────────────────────
    def _on_screencast_frame(self, params: dict) -> None:
        # 回调是同步的:调度一个 task 立刻 ack 再写 WS(Python 单事件循环,ack 很快被执行)。
        if self._stop.is_set():
            return
        self._spawn_bg(self._ack_and_forward(params))

    async def _ack_and_forward(self, params: dict) -> None:
        sid = params.get("sessionId")
        # 命门③:必须先 ack 再写 WS;ack 也走时间盒(挂死一次会永久停掉后续帧处理)。
        if sid is not None:
            await self._cdp_send("Page.screencastFrameAck", {"sessionId": sid})
        self._last_frame_ts = self._loop.time()
        meta = params.get("metadata") or {}
        # CDP screencastFrame.data 已是 base64 字符串,直接转发(前端拼 data:image/jpeg;base64,)。
        self._enqueue_frame(
            {
                "type": "frame",
                "data": params.get("data", ""),
                "device_width": int(meta.get("deviceWidth", 0) or 0),
                "device_height": int(meta.get("deviceHeight", 0) or 0),
                "scale": float(meta.get("pageScaleFactor", 0) or 0),
                "offset_top": float(meta.get("offsetTop", 0) or 0),
            }
        )

    # ── 帧发送:latest-wins 单槽 + 专用发送协程(改造 A)──────────────────────────
    def _enqueue_frame(self, msg: dict) -> None:
        """帧入槽(覆盖旧值)并叫醒发送协程。发送慢时新帧覆盖未发出的旧帧 → 延迟恒 ≤1 帧,
        帧率自适应带宽,绝不无界积压(此前每帧抢 _write_lock 串行写,公网慢时延迟持续增长)。"""
        self._pending_frame = self._frame_json(msg)
        self._frame_ready.set()

    @staticmethod
    def _frame_json(msg: dict) -> str:
        """手拼帧 JSON(改造 C):data 是 base64([A-Za-z0-9+/=])无需转义,绕过 json.dumps
        对 300KB+ 大字符串的逐字符扫描;其余字段全是数值。协议与 json.dumps 输出等价。"""
        return (
            '{"type":"frame","data":"'
            + str(msg.get("data", ""))
            + '","device_width":'
            + str(int(msg.get("device_width", 0) or 0))
            + ',"device_height":'
            + str(int(msg.get("device_height", 0) or 0))
            + ',"scale":'
            + repr(float(msg.get("scale", 0) or 0))
            + ',"offset_top":'
            + repr(float(msg.get("offset_top", 0) or 0))
            + "}"
        )

    async def _frame_sender_loop(self) -> None:
        """单消费者:取槽(清槽)→ 写 WS。WS 写失败触发停桥(对齐旧 _write_json 语义)。"""
        while not self._stop.is_set():
            await self._frame_ready.wait()
            self._frame_ready.clear()
            text, self._pending_frame = self._pending_frame, None
            if text is None:
                continue
            try:
                async with self._write_lock:
                    await self._ws.send_text(text)
            except Exception as exc:  # noqa: BLE001 对端断开 / 连接已关
                _log.debug("write frame failed", extra={"fields": {"err": str(exc)}})
                self._stop.set()
                return

    async def _log_viewport_diag(self, metrics: dict) -> None:
        """一次性打印登录视口诊断,复验窗口修复是否生效(仅交互式登录会话一次)。

        已实测锁定的根因:headless 默认窗口 1280×720 → 合成面(screencast 抓的视觉视口)≈713 顶死;
        vvs(visualViewport.scale)恒=1【无任何缩放】,底部约 87px 落在窗口外不出帧。修复=启动参
        --window-size=1280,1000 把窗口/合成面撑到≥800(见 pool/slot.py)。
        复验判据(修复后应看到):visualH(vvh)从 713 变【800】、layoutH 稳定=800;若 vvh 仍 713,
        说明本部署 chromium 未 honor --window-size(需排查)。经 Go supervisor 转记进 geo-server
        日志,运维可 `grep VIEWPORT_DIAG`。上线复验通过后可删本诊断(临时观测用)。
        """
        lv = metrics.get("cssLayoutViewport") or {}
        vv = metrics.get("cssVisualViewport") or {}
        win: Any = {}
        try:
            win = await asyncio.wait_for(
                self._page.evaluate(
                    "() => ({iw:innerWidth,ih:innerHeight,ow:outerWidth,oh:outerHeight,"
                    "dpr:devicePixelRatio,sw:screen.width,sh:screen.height,"
                    "vvw:(window.visualViewport?Math.round(visualViewport.width):0),"
                    "vvh:(window.visualViewport?Math.round(visualViewport.height):0),"
                    "vvs:(window.visualViewport?visualViewport.scale:0)})"
                ),
                timeout=3.0,
            )
        except Exception as exc:  # noqa: BLE001 页面繁忙/挂起 evaluate 可能超时,不影响诊断主干
            win = {"err": str(exc)}
        _log.info(
            "VIEWPORT_DIAG layoutH=%s visualH=%s layoutW=%s visualW=%s max_h=%s win=%s"
            % (
                lv.get("clientHeight"),
                vv.get("clientHeight"),
                lv.get("clientWidth"),
                vv.get("clientWidth"),
                self._opts.max_height,
                win,
            )
        )

    # ── 截图保活 + 节流重启 watchdog(命门②)────────────────────────────────────
    async def _keepalive_loop(self) -> None:
        last_restart = 0.0
        capture_fails = 0
        while not self._stop.is_set():
            try:
                await asyncio.wait_for(self._stop.wait(), timeout=0.8)
                return  # _stop 被 set
            except asyncio.TimeoutError:
                pass  # 800ms tick
            # screencast 最近 1.2s 有真帧 → 画面流畅,跳过截图省 CPU。
            if self._loop.time() - self._last_frame_ts < 1.2:
                continue
            shot = await self._capture_fallback_frame()
            if shot is not None:
                capture_fails = 0
                self._enqueue_frame(shot)  # 兜底帧同走单槽(WS 失败由发送协程停桥)
            else:
                # 截图失败:连续 3 次才推一次状态,避免刷屏。
                capture_fails += 1
                if capture_fails == 3:
                    await self._write_json(
                        {
                            "type": "status",
                            "status": "capture_error",
                            "message": "实时画面截图失败,正在重试",
                        }
                    )
            # 每 8s 尝试重启 screencast 升回高帧率(抢前台是全局副作用,克制使用)。
            now = self._loop.time()
            if now - last_restart >= 8.0:
                last_restart = now
                await self._cdp_send("Page.bringToFront", {})
                await self._cdp_send("Page.stopScreencast", {})
                if not await self._start_cast():
                    _log.debug("screencast restart failed")

    async def _capture_fallback_frame(self) -> dict | None:
        """captureScreenshot 抓一帧打包成与 screencast 同构的 frameMsg(移植 captureFallbackFrame)。

        4s 时间盒(两次 CDP 调用):导航黑洞挂起页 captureScreenshot 可能永不返回。
        出帧第一优先:不依赖 getLayoutMetrics 成功(那是导航中最易失败的调用),拿不到视口
        尺寸就退化为不带 clip 的整窗截图——哪怕分辨率不受控,有画面也远胜纯黑。
        """
        opts = self._opts
        device_w, device_h = opts.max_width, opts.max_height
        scale_out = 1.0
        req: dict = {"format": opts.format if opts.format in ("jpeg", "png") else "jpeg"}
        if req["format"] == "jpeg":
            req["quality"] = opts.quality

        metrics = await self._cdp_send("Page.getLayoutMetrics", {}, timeout=4.0)
        # 一次性视口诊断:把布局/视觉视口 + window 度量打进日志,复验窗口修复是否生效(见 _log_viewport_diag)。
        if not self._is_readonly and metrics and not self._diag_logged:
            self._diag_logged = True
            self._spawn_bg(self._log_viewport_diag(metrics))
        # ⭐ 用布局视口(cssLayoutViewport)而非视觉视口(cssVisualViewport)作截图 clip:
        #   截图恒按布局视口 1280×800 取景,与真帧 metadata.deviceWidth/Height(=布局视口)同口径,
        #   消除 800/713 device 尺寸逐帧抖动、前端画布反复重置的跳变。真正让底部确认键进帧的是把 headless
        #   窗口/合成面撑到≥800(启动参 --window-size,见 pool/slot.py);窗口撑够后这个 800 高 clip 才有
        #   完整内容(此前合成面 713 时截 800 会底部留白)。回落到视觉视口仅作 getLayoutMetrics 异常时的兜底。
        vp = None
        if metrics:
            vp = metrics.get("cssLayoutViewport") or metrics.get("cssVisualViewport")
        if vp and vp.get("clientWidth", 0) > 0 and vp.get("clientHeight", 0) > 0:
            cw = float(vp["clientWidth"])
            ch = float(vp["clientHeight"])
            scale = 1.0
            s = opts.max_width / cw
            if s < scale:
                scale = s
            s = opts.max_height / ch
            if s < scale:
                scale = s
            req["clip"] = {"x": 0, "y": 0, "width": cw, "height": ch, "scale": scale}
            device_w, device_h = int(cw), int(ch)

        shot = await self._cdp_send("Page.captureScreenshot", req, timeout=4.0)
        data = (shot or {}).get("data") if shot else None
        if not data:
            return None
        return {
            "type": "frame",
            "data": data,  # captureScreenshot.data 已是 base64
            "device_width": device_w,
            "device_height": device_h,
            "scale": scale_out,
            "offset_top": 0.0,
        }

    # ── 输入读取(主协程,只入队)+ 专用派发协程(改造 B)─────────────────────────
    async def _input_loop(self) -> str:
        """读 WS → 入队。绝不在此 await CDP:页面繁忙时 dispatch 变慢,若读循环被阻塞,
        快速点击/拖动的事件会在 TCP/WS 上排队 → 操作延迟越滚越大(用户实际反馈的病征)。"""
        while not self._stop.is_set():
            try:
                raw = await self._ws.receive_text()
            except Exception as exc:  # noqa: BLE001 WebSocketDisconnect / 连接关闭
                _log.debug("ws receive ended", extra={"fields": {"err": str(exc)}})
                return "page_closed" if self._page.is_closed() else "client_closed"
            if self._is_readonly:
                continue  # 只读旁观:绝不派发输入,只靠 receive 检测断开
            try:
                m = json.loads(raw)
            except (json.JSONDecodeError, TypeError):
                continue
            if isinstance(m, dict):
                self._enqueue_input(m)
        return "client_closed"

    def _enqueue_input(self, m: dict) -> None:
        """入队 + 合并:队尾连续 mousemove 只留最新(两次派发间只有最新位置有意义)、连续 wheel
        累加 delta(丢弃会让滚动变钝,累加保滚动总量);down/up/key/text/剪贴板绝不合并绝不丢。"""
        t = m.get("type", "")
        tail = self._input_q[-1] if self._input_q else None
        if (
            t == "mouse"
            and m.get("action") == "move"
            and tail is not None
            and tail.get("type") == "mouse"
            and tail.get("action") == "move"
        ):
            self._input_q[-1] = m
            return  # 队非空,event 已置位
        if t == "wheel" and tail is not None and tail.get("type") == "wheel":
            tail["delta_x"] = float(tail.get("delta_x", 0) or 0) + float(m.get("delta_x", 0) or 0)
            tail["delta_y"] = float(tail.get("delta_y", 0) or 0) + float(m.get("delta_y", 0) or 0)
            tail["x"], tail["y"] = m.get("x", 0), m.get("y", 0)
            tail["modifiers"] = m.get("modifiers", 0)
            return
        self._input_q.append(m)
        self._input_ready.set()

    async def _input_dispatch_loop(self) -> None:
        """单消费者顺序派发(保序:down→up、keydown→keyup 的相对顺序绝不乱)。
        ⭐先 clear 再消费:若消费完队空后才 clear,「队空→enqueue(append+set)→clear」的交错
        会抹掉唤醒信号、那条输入滞留到下次输入才被派发;先 clear 则消费循环必吃掉后来者,
        set 残留最多多空转一圈,绝不丢事件。"""
        while not self._stop.is_set():
            await self._input_ready.wait()
            self._input_ready.clear()
            while self._input_q and not self._stop.is_set():
                if self._is_readonly:
                    self._input_q.clear()
                    break
                await self._handle_input(self._input_q.popleft())

    async def _handle_input(self, m: dict) -> None:
        if self._is_readonly:
            return
        t = m.get("type", "")
        # 剪贴板回程(远端选区 → 本地剪贴板):copy/cut 需读远端选区写回 WS。
        if t in ("copy", "cut"):
            await self._handle_clipboard(t)
            return
        try:
            if t == "mouse":
                await self._dispatch_mouse(m)
            elif t == "wheel":
                await self._dispatch_wheel(m)
            elif t == "key":
                await self._dispatch_key(m)
            elif t == "text":
                await self._dispatch_text(m)
            else:
                _log.debug("unknown input type", extra={"fields": {"type": t}})
        except Exception as exc:  # noqa: BLE001 单次派发失败不退出(前端可能发了不规范字段)
            _log.warning(
                "dispatch input failed",
                extra={"fields": {"type": t, "action": m.get("action", ""), "err": str(exc)}},
            )

    async def _handle_clipboard(self, t: str) -> None:
        sel = ""
        try:
            sel = await asyncio.wait_for(
                self._page.evaluate(
                    "() => (window.getSelection ? window.getSelection().toString() : '')"
                ),
                timeout=3.0,
            )
        except Exception as exc:  # noqa: BLE001
            _log.debug("read selection failed", extra={"fields": {"err": str(exc)}})
            return
        if self._is_readonly:
            return
        if sel:
            await self._write_json({"type": "clipboard", "text": sel})
        # 剪切 = 复制 + 删除选区:仅在确有非空选区时才补发 Delete(对齐浏览器原生 Ctrl+X 无选区 no-op)。
        if t == "cut" and sel and not self._is_readonly:
            await self._dispatch_key({"type": "key", "action": "down", "key": "Delete", "code": "Delete"})
            await self._dispatch_key({"type": "key", "action": "up", "key": "Delete", "code": "Delete"})

    async def _dispatch_mouse(self, m: dict) -> None:
        action = m.get("action", "")
        ev = {"down": "mousePressed", "up": "mouseReleased", "move": "mouseMoved"}.get(action)
        if ev is None:
            raise ValueError(f"unknown mouse action: {action!r}")
        clicks = int(m.get("click_count", 0) or 0)
        if clicks == 0 and ev == "mousePressed":
            clicks = 1
        # 输入派发用短时间盒(1.5s):挂死页上一次 dispatch 卡 3s 会拖住整条输入队列。
        await self._cdp_send(
            "Input.dispatchMouseEvent",
            {
                "type": ev,
                "x": float(m.get("x", 0) or 0),
                "y": float(m.get("y", 0) or 0),
                "button": _mouse_button(m.get("button", "")),
                "clickCount": clicks,
                "modifiers": int(m.get("modifiers", 0) or 0),
            },
            timeout=1.5,
        )

    async def _dispatch_wheel(self, m: dict) -> None:
        await self._cdp_send(
            "Input.dispatchMouseEvent",
            {
                "type": "mouseWheel",
                "x": float(m.get("x", 0) or 0),
                "y": float(m.get("y", 0) or 0),
                "deltaX": float(m.get("delta_x", 0) or 0),
                "deltaY": float(m.get("delta_y", 0) or 0),
                "button": "none",
                "modifiers": int(m.get("modifiers", 0) or 0),
            },
            timeout=1.5,
        )

    async def _dispatch_key(self, m: dict) -> None:
        action = m.get("action", "")
        text = m.get("text", "") or ""
        if action == "down":
            # 命门⑤:无 Text 的功能键必须 rawKeyDown + 虚拟键码;可打印字符用 keyDown + text。
            ev = "rawKeyDown" if text == "" else "keyDown"
        elif action == "up":
            ev = "keyUp"
        else:
            raise ValueError(f"unknown key action: {action!r}")
        code = m.get("code", "") or ""
        key = m.get("key", "") or ""
        vk = int(m.get("key_code", 0) or 0)  # 优先用前端透传的 e.keyCode(= Windows 虚拟键码)
        if vk == 0:
            vk = virtual_key_code(code, key)
        await self._cdp_send(
            "Input.dispatchKeyEvent",
            {
                "type": ev,
                "key": key,
                "code": code,
                "text": text,
                "windowsVirtualKeyCode": vk,
                "nativeVirtualKeyCode": vk,
                "modifiers": int(m.get("modifiers", 0) or 0),
            },
            timeout=1.5,
        )

    async def _dispatch_text(self, m: dict) -> None:
        # Input.insertText 整体插入聚焦输入框(粘贴密码/验证码、IME 合成后整段中文)。
        text = m.get("text", "") or ""
        if not text:
            return
        await self._cdp_send("Input.insertText", {"text": text}, timeout=1.5)

    # ── 收尾 ──────────────────────────────────────────────────────────────────
    async def _shutdown(self) -> None:
        if self._session is not None:
            self._session.remove_mode_listener(self._on_mode_changed)
        self._stop.set()
        # 任何退出路径都停掉 screencast,否则 chromium 继续生成帧浪费 CPU。
        await self._cdp_send("Page.stopScreencast", {})
        pending = list(self._bg_tasks)
        for t in (self._keepalive_task, self._sender_task, self._dispatcher_task):
            if t is not None:
                pending.append(t)
        for task in pending:
            if not task.done():
                task.cancel()
        if pending:
            await asyncio.gather(*pending, return_exceptions=True)
        if self._cdp is not None:
            try:
                await self._cdp.detach()
            except Exception:  # noqa: BLE001 page 已关时 detach 会失败,忽略
                pass
