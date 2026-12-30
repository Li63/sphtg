"""可视化登录/操作 WS 端点 /internal/viewer/{session}。

架构(对应 Go prober/viewer.go + handlers/metric.go ViewerWS):
    前端 <WS> Go 反代边缘(portal JWT + TenantGate + phase/归属校验)
            <WS,Bearer,127.0.0.1> 本端点 <裸 CDP> chromium

Go 边缘把帧流哑字节反代到这里;真正的 screencast 双向桥在 app/viewer/screencast.py。
本端点职责:WS 鉴权(Bearer)→ 按 session_id 取就绪 page → 跑 ScreencastBridge。

鉴权链分层(与 Go ViewerWS 一致):
  - 业务鉴权(portal JWT / tenant / session.phase / 归属)在 Go 边缘做,不通则不反代到这里;
  - 本端点只校验内部 Bearer(防同机其它进程串门)+ session 是否有就绪 page。
"""

from __future__ import annotations

from fastapi import APIRouter, WebSocket
from starlette.websockets import WebSocketDisconnect, WebSocketState

from ..auth import token_ok
from ..logging import get_logger
from ..pool.slot import LOGIN_VIEWER_DPR
from ..viewer import ScreencastBridge, ViewerOpts, registry

router = APIRouter()
_log = get_logger("viewer")


@router.websocket("/internal/viewer/{session_id}")
async def viewer_ws(websocket: WebSocket, session_id: str) -> None:
    # WS 鉴权:Go 作为客户端可设 header(Bearer)或 query(token=...)。两者都收。
    presented = websocket.headers.get("authorization", "")
    if presented.startswith("Bearer "):
        presented = presented[len("Bearer ") :]
    if not presented:
        presented = websocket.query_params.get("token", "")
    if not token_ok(presented):
        await websocket.close(code=4401)  # 鉴权失败
        return

    # 取就绪 page:不在/已关 → 1013(等会重试),对齐 Go 409「登录页准备中」让前端静默重连。
    sess = registry.get(session_id)
    if sess is None or not sess.viewable():
        await websocket.accept()
        await websocket.close(code=1013)  # Try Again Later
        _log.info("viewer page not ready", extra={"fields": {"session": session_id}})
        return

    await websocket.accept()
    # Go 边缘必须收到显式 ready 后才把此连接交给浏览器端。不要再靠短读超时推断就绪：
    # Gorilla WebSocket 在读超时后连接已不可继续读取，会造成前端约 0.5 秒一次的断连重试。
    await websocket.send_json({"type": "status", "status": "viewer_ready"})
    # 交互式登录(非旁观)推原生全高帧:登录 context 走 no_viewport,页面直接用真实窗口
    # (--window-size=1280,1000)→ 合成面≈907;把 screencast max_height 抬到 1000,使真帧按原生高度
    # 1:1 回传(不被降采样)——二维码/验证码清晰、人机验证底部确认键完整进帧。
    # 再叠加 HiDPI 超采样(device_scale_factor=LOGIN_VIEWER_DPR):登录 context 以该 DPR 渲染
    # (见 pool/slot.py --force-device-scale-factor),这里同倍放大 screencast 取景上限,把高密度物理帧
    # 原样回传,前端压缩进当前框显示 → 画面更清晰。DPR 必须与 slot 渲染一致,故共用同一常量。
    # 发布旁观(readonly)维持 720/1x 默认,避免旁观帧变大徒增带宽(旁观 context 有 viewport、DPR 恒 1)。
    opts = (
        ViewerOpts(max_height=1000, device_scale_factor=LOGIN_VIEWER_DPR)
        if not sess.readonly
        else ViewerOpts()
    )
    bridge = ScreencastBridge(sess.page, websocket, opts, readonly=sess.readonly, session=sess)
    reason = "error"
    try:
        reason = await bridge.run()
    except WebSocketDisconnect:
        reason = "client_closed"
    except Exception as exc:  # noqa: BLE001 桥内部异常不外泄,只记日志保证 WS 收尾
        _log.warning("viewer bridge error", extra={"fields": {"session": session_id, "err": str(exc)}})
    finally:
        if websocket.client_state != WebSocketState.DISCONNECTED:
            try:
                await websocket.close()
            except Exception:  # noqa: BLE001
                pass
    _log.info("viewer ws closed", extra={"fields": {"session": session_id, "reason": reason}})
