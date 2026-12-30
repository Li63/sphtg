"""发文进度回调:把 current_step POST 回 geo-server(对齐 Go PublishOpts.OnStep)。

默认回调是旁路遥测 —— fire-and-forget(调度后台任务即返回)+吞异常 + 3s 超时 +
不重试。所有带 ``final_submit_started`` 的最终提交检查点，以及兼容旧版一点号的
固定检查点步骤，都必须等待服务端明确落库后才能点击真站按钮。鉴权复用内部
Bearer token(与 viewer WS 同一套,见 auth.py / config.token)。

⭐ POST body 契约:
    {"viewer_session_id": "<sid>", "current_step": "<人类可读步骤文案>",
     "submit_state": "<可选机器态>", "attempt_id": "<可选认领轮次>"}
current_step === on_step 的第一个实参(step),Go 原样透传给前端展示;detail 只允许传已知
submit_state。最终提交检查点同步等待服务端落库，普通步骤仍是旁路遥测。
"""

from __future__ import annotations

import asyncio
import hashlib
import re
from collections.abc import Awaitable, Callable

import httpx

from .config import get_config
from .logging import get_logger
from .publish_protocol import (
    SUBMIT_STATE_FINAL_CONTINUATION,
    SUBMIT_STATE_FINAL_CONTINUATION_END,
    SUBMIT_STATE_FINAL_STARTED,
)

_log = get_logger("publish.progress")

# (step, detail) -> 异步发一条进度。publisher / publish.py 持这个钩子,在每步起点 await 它。
# detail 可选(默认 ""),当前不进 POST body,仅 step 作为 current_step 上报。
OnStep = Callable[[str, str], Awaitable[None]]

# 保留对在途回调任务的强引用,防止 asyncio 在 POST 完成前把任务 GC 掉(fire-and-forget 的代价)。
_pending: set[asyncio.Task] = set()
_STRICT_CHECKPOINT_STEPS = frozenset({"确认提交一点号审核"})
_ALLOWED_SUBMIT_STATES = frozenset(
    {
        SUBMIT_STATE_FINAL_STARTED,
        SUBMIT_STATE_FINAL_CONTINUATION,
        SUBMIT_STATE_FINAL_CONTINUATION_END,
    }
)
_STRICT_SUBMIT_STATES = frozenset(
    {
        SUBMIT_STATE_FINAL_STARTED,
        SUBMIT_STATE_FINAL_CONTINUATION,
        SUBMIT_STATE_FINAL_CONTINUATION_END,
    }
)


def make_on_step(
    *, callback_url: str, record_id: int, viewer_session_id: str,
    attempt_id: str = "",
) -> OnStep | None:
    """构造进度发射器。

    callback_url 为空时回落 config.callback_base_url,仍空则返回 None(no-op,调用方据此跳过)。
    record_id 入参保留以对齐 Go 契约，但不进 POST body；非空 attempt_id
    用于 Go 验证本次认领轮次，空值兼容旧在途任务。
    """
    url = (callback_url or "").strip() or (get_config().callback_base_url or "").strip()
    if not url:
        return None
    token = get_config().token
    sid = (viewer_session_id or "").strip()

    async def _post(
        step: str, submit_state: str = "", *, strict: bool = False
    ) -> None:
        payload = {"viewer_session_id": sid, "current_step": step}
        if submit_state:
            payload["submit_state"] = submit_state
        if attempt_id:
            payload["attempt_id"] = attempt_id
        headers = {"Authorization": f"Bearer {token}"} if token else {}
        try:
            async with httpx.AsyncClient(timeout=3.0) as client:
                response = await client.post(url, json=payload, headers=headers)
                if strict:
                    response.raise_for_status()
        except Exception as exc:  # noqa: BLE001 普通遥测吞错；严格检查点向上抛出
            _log.debug(
                "progress callback failed",
                extra={"fields": {"step": step, "error_type": type(exc).__name__}},
            )
            if strict:
                raise

    async def _emit(step: str, detail: str = "") -> None:
        submit_state = detail.strip() if detail.strip() in _ALLOWED_SUBMIT_STATES else ""
        # 真站最终确认前的幂等检查点必须等待 geo-server 明确落库；否则平台已收到
        # 请求而回调尚未持久化时，服务端可能把记录误判为可安全恢复。
        if step in _STRICT_CHECKPOINT_STEPS or submit_state in _STRICT_SUBMIT_STATES:
            await _post(step, submit_state, strict=True)
            return
        # fire-and-forget:调度后台任务后立即返回,POST 慢/挂都不阻塞发文主流程。
        try:
            task = asyncio.ensure_future(_post(step))
            _pending.add(task)
            task.add_done_callback(_pending.discard)
        except Exception:  # noqa: BLE001 极端情况(无运行 loop)也绝不影响发文
            pass

    return _emit


async def persist_sohu_child_binding(
    *, callback_url: str, viewer_session_id: str, attempt_id: str, child_id: str,
    subject_hash: str = "",
) -> None:
    """Strict pre-write bind for the unique child observed in the saved session.

    The numeric ID is never sent or logged; only its domain-separated digest
    crosses to Go. Missing callback, attempt or acknowledgement is fatal.
    """
    if (not callback_url or not re.fullmatch(r"[1-9][0-9]{0,19}", viewer_session_id) or
            not attempt_id or not re.fullmatch(r"[1-9][0-9]{0,19}", child_id) or
            (subject_hash and not re.fullmatch(r"[0-9a-f]{64}", subject_hash))):
        raise RuntimeError("sohu child binding unavailable")
    digest = hashlib.sha256(b"sohu-child\0" + child_id.encode("ascii")).hexdigest()
    token = get_config().token
    if not token:
        raise RuntimeError("sohu child binding unavailable")
    body = {
        "viewer_session_id": viewer_session_id,
        "attempt_id": attempt_id,
        "sohu_child_id_hash": digest,
    }
    if subject_hash:
        body["sohu_subject_hash"] = subject_hash
    try:
        async with httpx.AsyncClient(timeout=5.0) as client:
            response = await client.post(
                callback_url,
                json=body,
                headers={"Authorization": f"Bearer {token}"},
            )
        if response.status_code != 200 or response.json() != {"ok": True}:
            raise RuntimeError("sohu child binding not acknowledged")
    except Exception:
        raise RuntimeError("sohu child binding not acknowledged") from None


def make_sohu_child_binding(
    *, callback_url: str, viewer_session_id: str, attempt_id: str,
) -> Callable[..., Awaitable[None]]:
    """Inject the strict internal callback without coupling publishers to HTTP."""
    async def bind(child_id: str, subject_hash: str = "") -> None:
        await persist_sohu_child_binding(
            callback_url=callback_url, viewer_session_id=viewer_session_id,
            attempt_id=attempt_id, child_id=child_id, subject_hash=subject_hash,
        )
    bind._accepts_subject_hash = True  # type: ignore[attr-defined]
    return bind


async def persist_toutiao_subject_binding(
    *, callback_url: str, viewer_session_id: str, attempt_id: str, subject_hash: str,
) -> None:
    """Acknowledge the official editor subject before the first field write."""
    if (not callback_url or not re.fullmatch(r"[1-9][0-9]{0,19}", viewer_session_id)
            or not attempt_id or not re.fullmatch(r"[0-9a-f]{64}", subject_hash)):
        raise RuntimeError("toutiao subject binding unavailable")
    token = get_config().token
    if not token:
        raise RuntimeError("toutiao subject binding unavailable")
    try:
        async with httpx.AsyncClient(timeout=5.0) as client:
            response = await client.post(
                callback_url,
                json={"viewer_session_id": viewer_session_id,
                      "attempt_id": attempt_id, "toutiao_subject_hash": subject_hash},
                headers={"Authorization": f"Bearer {token}"},
            )
        if response.status_code != 200 or response.json() != {"ok": True}:
            raise RuntimeError("toutiao subject binding not acknowledged")
    except Exception:
        raise RuntimeError("toutiao subject binding not acknowledged") from None


def make_toutiao_subject_binding(
    *, callback_url: str, viewer_session_id: str, attempt_id: str,
) -> Callable[[str], Awaitable[None]]:
    async def bind(subject_hash: str) -> None:
        await persist_toutiao_subject_binding(
            callback_url=callback_url, viewer_session_id=viewer_session_id,
            attempt_id=attempt_id, subject_hash=subject_hash,
        )
    return bind


async def persist_baijia_subject_binding(
    *, callback_url: str, viewer_session_id: str, attempt_id: str, subject_hash: str,
) -> None:
    """Acknowledge one stable-ID binding before the first editor field write."""
    if (not callback_url or not re.fullmatch(r"[1-9][0-9]{0,19}", viewer_session_id)
            or not attempt_id or not re.fullmatch(r"[0-9a-f]{64}", subject_hash)):
        raise RuntimeError("baijia subject binding unavailable")
    token = get_config().token
    if not token:
        raise RuntimeError("baijia subject binding unavailable")
    try:
        async with httpx.AsyncClient(timeout=5.0) as client:
            response = await client.post(
                callback_url,
                json={"viewer_session_id": viewer_session_id,
                      "attempt_id": attempt_id, "baijia_subject_hash": subject_hash},
                headers={"Authorization": f"Bearer {token}"},
            )
        if response.status_code != 200 or response.json() != {"ok": True}:
            raise RuntimeError("baijia subject binding not acknowledged")
    except Exception:
        raise RuntimeError("baijia subject binding not acknowledged") from None


def make_baijia_subject_binding(
    *, callback_url: str, viewer_session_id: str, attempt_id: str,
) -> Callable[[str], Awaitable[None]]:
    async def bind(subject_hash: str) -> None:
        await persist_baijia_subject_binding(
            callback_url=callback_url, viewer_session_id=viewer_session_id,
            attempt_id=attempt_id, subject_hash=subject_hash,
        )
    return bind
