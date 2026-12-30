"""健康与池运维端点 —— 已可用。

/healthz          供 Go PySupervisor 存活探针(无需鉴权,纯本机)。
/v1/pool/stats    接 admin sysstatus.go 展示常驻池状态。
/v1/pool/recreate 对应 Go RecreateBrowser。
/v1/chromium/status 透传/对齐现状态机(阶段6 接真实安装状态)。
"""

from __future__ import annotations

from fastapi import APIRouter, Depends, Request

from .. import __version__
from ..auth import require_token

router = APIRouter()


@router.get("/healthz")
async def healthz() -> dict:
    return {"status": "ok", "version": __version__}


@router.get("/v1/pool/stats", dependencies=[Depends(require_token)])
async def pool_stats(request: Request) -> dict:
    pool = request.app.state.pool
    return await pool.stats()


@router.post("/v1/pool/recreate", dependencies=[Depends(require_token)])
async def pool_recreate(request: Request) -> dict:
    pool = request.app.state.pool
    await pool.recreate()
    return {"ok": True}


@router.get("/v1/chromium/status", dependencies=[Depends(require_token)])
async def chromium_status(request: Request) -> dict:
    # 阶段6:接 Go installer 解析出的真实状态。当前回报配置里的路径与池可用性。
    cfg = request.app.state.config
    pool = request.app.state.pool
    return {
        "chromium_path": cfg.chromium_path or "(playwright-default)",
        "pool_available": pool.available,
    }
