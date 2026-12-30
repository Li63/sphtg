"""geo-pybrowser 入口:FastAPI + 常驻池生命周期 + uvicorn。

由 Go PySupervisor 拉起:`geo-pybrowser`(配置全走环境变量,见 config.py)。
也支持 `--addr host:port` 覆盖,便于本地调试。只监听 127.0.0.1。
"""

from __future__ import annotations

import argparse
import contextlib
import os
from collections.abc import AsyncIterator

import uvicorn
from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse

from . import __version__
from .api import config_options, health, ingest, login, metric, publish, verify_unknown, viewer
from .config import get_config
from .dry_run_inspections import registry as inspection_registry
from .logging import get_logger, setup_logging
from .pool import BrowserPool


async def request_validation_error_handler(
    _request: Request, _exc: RequestValidationError
) -> JSONResponse:
    """Return a fixed 422 response without reflecting rejected request data."""

    return JSONResponse(
        status_code=422,
        content={"code": "invalid_request", "message": "请求参数无效"},
    )


@contextlib.asynccontextmanager
async def lifespan(app: FastAPI) -> AsyncIterator[None]:
    log = get_logger("main")
    cfg = get_config()
    app.state.config = cfg
    pool = BrowserPool(cfg, get_logger("pool"))
    app.state.pool = pool
    await pool.start()
    log.info(
        "geo-pybrowser ready",
        extra={"fields": {"version": __version__, "addr": cfg.addr(), "headless": cfg.headless}},
    )
    try:
        yield
    finally:
        # geo-server Shutdown 时 SIGTERM,这里优雅回收常驻池(关在途 page + Chromium)。
        log.info("geo-pybrowser shutting down")
        await inspection_registry.close_all()
        await pool.stop()


def create_app() -> FastAPI:
    setup_logging(os.environ.get("GEO_PYBROWSER_LOG_LEVEL", "info"), redact=True)
    app = FastAPI(title="geo-pybrowser", version=__version__, lifespan=lifespan)
    app.state.metric_query_activity = metric.MetricQueryActivity()
    app.add_exception_handler(RequestValidationError, request_validation_error_handler)
    app.include_router(health.router)
    app.include_router(metric.router)
    app.include_router(publish.router)
    app.include_router(config_options.router)
    app.include_router(verify_unknown.router)
    app.include_router(login.router)
    app.include_router(viewer.router)
    app.include_router(ingest.router)
    return app


app = create_app()


def main() -> None:
    parser = argparse.ArgumentParser(prog="geo-pybrowser")
    parser.add_argument("--addr", default="", help="host:port 覆盖(默认取环境变量,恒 127.0.0.1)")
    args = parser.parse_args()

    cfg = get_config()
    host, port = cfg.host, cfg.port
    if args.addr:
        host, _, port_s = args.addr.rpartition(":")
        host = host or cfg.host
        port = int(port_s) if port_s else cfg.port

    # 安全护栏:默认绝不对外监听。容器 sidecar 场景须 bind 0.0.0.0(对外隔离由 docker
    # `-p 127.0.0.1:8230:8230` 端口映射保证),用显式 opt-in 放开;生产由 supervisor 设 127.0.0.1。
    allow_nonlocal = os.environ.get("GEO_PYBROWSER_ALLOW_NONLOCAL", "").strip().lower() in ("1", "true", "yes")
    if host not in ("127.0.0.1", "localhost", "::1") and not allow_nonlocal:
        raise SystemExit(
            f"refusing to bind non-loopback host: {host!r} "
            "(set GEO_PYBROWSER_ALLOW_NONLOCAL=1 for container sidecar with loopback port-mapping)"
        )

    # log_config=None:沿用我们自己的 JSON 日志,不让 uvicorn 覆盖。
    uvicorn.run(app, host=host, port=port, log_config=None, access_log=False)


if __name__ == "__main__":
    main()
