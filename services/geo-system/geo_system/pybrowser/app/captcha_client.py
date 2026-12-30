"""打码:同步调 geo-server /internal/selfmedia/captcha/solve 拿坐标/角度 + 一次发文的验证码现场累加器。

与 progress.py 的 fire-and-forget 遥测不同:solve **必须读响应体拿结果**,故独立 helper。
鉴权同源(supervisor token,见 config.token);solve_url 由 Go 经 opts.captcha_solve_url 下发。

铁律:打码是旁路增强,**绝不能让打码失败掩盖/阻断发文主流程**——识别失败/网络错一律返回 None,
调用方(publisher)据此回落人工兜底(raise CaptchaError),与"未接打码"时行为一致。
"""

from __future__ import annotations

import base64
from collections.abc import Awaitable, Callable

import httpx

from .logging import get_logger

_log = get_logger("publish.captcha")

# (image_bytes, kind, ...) -> result dict | None。
# result 形如 {"kind","angle"(旋转),"points"[{x,y}](点选),"distance"(滑块),"mark","vendor","raw"}。
SolveCaptcha = Callable[..., Awaitable["dict | None"]]


class CaptchaTrace:
    """累加一次发文里所有验证码尝试的现场数据(截图/识别请求响应/角度/拖拽轨迹/结果)。

    失败或卡住时,由 FailureRecorder 把这些数据写进失败调试包的 captcha/ 子目录,
    避免"验证码没过去/卡住了却拿不到当时的图和数据"的排障黑洞。
    纯旁路留证:add_attempt 绝不参与主流程判定,也绝不抛错影响发文。
    """

    def __init__(self) -> None:
        # 每项:{"meta": <可 json 序列化的元数据>, "images": {文件名: png 字节}}。
        self.attempts: list[dict] = []

    def add_attempt(self, *, meta: dict, images: "dict[str, bytes] | None" = None) -> None:
        try:
            self.attempts.append({"meta": meta, "images": images or {}})
        except Exception:  # noqa: BLE001 留证绝不影响主流程
            pass


def make_solve_captcha(*, solve_url: str, token: str) -> "SolveCaptcha | None":
    """构造同步打码器。solve_url 空 → None(调用方据此回落人工,零改动兼容未配打码)。"""
    url = (solve_url or "").strip()
    if not url:
        return None
    headers = {"Authorization": f"Bearer {token}"} if token else {}

    async def _solve(
        image_bytes: bytes,
        kind: str,
        *,
        platform_code: str = "",
        sub_image: "bytes | None" = None,
        ques: str = "",
        circular: bool = False,
        type_code: int = 0,
        timeout: float = 20.0,
    ) -> "dict | None":
        payload: dict = {
            "platform_code": platform_code,
            "kind": kind,
            "image_b64": base64.b64encode(image_bytes).decode(),
            "ques": ques,
            "circular": circular,
        }
        if type_code > 0:
            payload["type_code"] = type_code
        if sub_image:
            payload["sub_image_b64"] = base64.b64encode(sub_image).decode()
        try:
            async with httpx.AsyncClient(timeout=timeout) as client:
                resp = await client.post(url, json=payload, headers=headers)
            data = resp.json()
        except Exception as exc:  # noqa: BLE001 打码请求失败绝不阻断发文,回落人工
            _solve.failure_reason = "captcha_recognition_failed"
            _log.warning("captcha solve request failed",
                         extra={"fields": {"kind": kind, "error_type": type(exc).__name__}})
            return None
        if not isinstance(data, dict) or not data.get("ok"):
            _solve.failure_reason = "captcha_solver_unavailable" if resp.status_code == 503 else "captcha_recognition_failed"
            _log.warning("captcha solve not ok",
                         extra={"fields": {"kind": kind, "status": resp.status_code}})
            return None
        _solve.failure_reason = ""
        return data.get("result")

    _solve.failure_reason = ""
    return _solve


# (image_bytes, description, *, cell_count) -> list[int] | None(格子序号 1-based;None=识别失败回落人工)。
VisionSolve = Callable[..., Awaitable["list[int] | None"]]


def make_vision_solve(*, solve_url: str, token: str) -> "VisionSolve | None":
    """构造九宫格「视觉识别」器。solve_url 空 → None(调用方据此回落人工,零改动兼容未配)。

    POST {image_b64, description, cell_count} 到 geo-server /internal/captcha/vision-solve,
    由勾了「验证码识别」的多模态模型判哪些格子匹配,返回 1-based 序号列表。
    识别失败/网络错一律返 None → 回落人工,与"未接识别"时行为一致。
    """
    url = (solve_url or "").strip()
    if not url:
        return None
    headers = {"Authorization": f"Bearer {token}"} if token else {}

    async def _solve(
        image_bytes: bytes, description: str, *, cell_count: int = 9, timeout: float = 30.0
    ) -> "list[int] | None":
        payload = {
            "image_b64": base64.b64encode(image_bytes).decode(),
            "description": description,
            "cell_count": cell_count,
        }
        try:
            async with httpx.AsyncClient(timeout=timeout) as client:
                resp = await client.post(url, json=payload, headers=headers)
            data = resp.json()
        except Exception as exc:  # noqa: BLE001 识别请求失败绝不阻断主流程,回落人工
            _solve.failure_reason = "captcha_recognition_failed"
            _log.warning("captcha vision solve request failed", extra={"fields": {"error_type": type(exc).__name__}})
            return None
        if not isinstance(data, dict) or not data.get("ok"):
            _solve.failure_reason = "captcha_solver_unavailable" if resp.status_code == 503 else "captcha_recognition_failed"
            _log.warning("captcha vision solve not ok", extra={"fields": {"status": resp.status_code}})
            return None
        _solve.failure_reason = ""
        result = data.get("result") or {}
        cells = result.get("cells")
        if not isinstance(cells, list):
            return None
        out: list[int] = []
        for c in cells:
            try:
                out.append(int(c))
            except (TypeError, ValueError):
                continue
        return out

    _solve.failure_reason = ""
    return _solve
