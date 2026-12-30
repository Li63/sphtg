"""Bearer token 鉴权依赖。

本服务只监听 127.0.0.1(见 config),但仍强制 Bearer:防同机其它进程串门。
token 缺失时 fail-closed(拒绝一切),绝不"空 token 放行"。
内部 viewer WS 端点同样校验(WS 鉴权见 api/viewer.py)。
"""

from __future__ import annotations

import hmac

from fastapi import Header, HTTPException, status

from .config import get_config


def _token_matches(presented: str) -> bool:
    expected = get_config().token
    if not expected or not presented:
        return False
    # 定长比较防时序侧信道。
    return hmac.compare_digest(presented, expected)


def require_token(authorization: str = Header(default="")) -> None:
    """FastAPI 依赖:校验 `Authorization: Bearer <token>`。"""
    prefix = "Bearer "
    presented = authorization[len(prefix):] if authorization.startswith(prefix) else ""
    if not _token_matches(presented):
        raise HTTPException(
            status_code=status.HTTP_401_UNAUTHORIZED,
            detail="invalid or missing bearer token",
        )


def token_ok(presented: str) -> bool:
    """供 WebSocket 手动校验(WS 不走 Header 依赖)。"""
    return _token_matches(presented)
