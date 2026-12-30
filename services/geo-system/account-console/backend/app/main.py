import asyncio
import json
from contextlib import asynccontextmanager
from pathlib import Path
from urllib.parse import urljoin, urlparse, urlunparse

import websockets
from fastapi import FastAPI, WebSocket
from fastapi.middleware.cors import CORSMiddleware
from fastapi.responses import FileResponse
from fastapi.staticfiles import StaticFiles

from . import __version__
from .api import internal, router
from .bootstrap import bootstrap
from .db import Base, SessionLocal, engine
from .execution import worker
from .infra import ensure_bucket, redis_client
from .models import User
from .security import mint_tool_service_token, token_hash
from .config import get_settings
from jose import JWTError, jwt


@asynccontextmanager
async def lifespan(_app: FastAPI):
    # 开发/首次启动兜底；生产部署仍由 Alembic 在 api 启动前执行升级。
    Base.metadata.create_all(engine)
    with SessionLocal() as db: bootstrap(db)
    if get_settings().initialize_object_storage:
        ensure_bucket()
    if get_settings().start_worker:
        worker.start()
    yield
    if get_settings().start_worker:
        worker.stop()


app = FastAPI(title="账号能力中心", version=__version__, lifespan=lifespan)
app.add_middleware(CORSMiddleware, allow_origins=["http://localhost:5173", "http://127.0.0.1:5173"],
    allow_credentials=True, allow_methods=["*"], allow_headers=["*"])
app.include_router(router); app.include_router(internal)


@app.get("/healthz")
def health():
    redis_ok = False
    try: redis_ok = bool(redis_client().ping())
    except Exception: pass
    worker_state = "embedded" if worker.thread and worker.thread.is_alive() else "external" if not get_settings().start_worker else "stopped"
    return {"ok": True, "version": __version__, "worker": worker_state, "redis": redis_ok}


@app.websocket("/api/v1/viewer/{ticket}")
async def viewer_proxy(websocket: WebSocket, ticket: str):
    session = websocket.cookies.get("console_session", "")
    try:
        claims = jwt.decode(session, get_settings().jwt_secret, algorithms=["HS256"])
        raw = redis_client().getdel(f"console-viewer:{token_hash(ticket)}")
        grant = json.loads(raw) if raw else None
        if not grant or grant.get("user_id") != claims.get("sub") or grant.get("organization_id") != claims.get("org"):
            raise ValueError("viewer ticket mismatch")
        with SessionLocal() as db:
            user = db.get(User, claims.get("sub", ""))
            if not user or not user.is_active: raise ValueError("user disabled")
    except (JWTError, ValueError, TypeError, json.JSONDecodeError):
        await websocket.close(code=4401); return
    base = str(grant["base_url"]).rstrip("/") + "/"
    absolute = urljoin(base, str(grant["upstream_path"]).lstrip("/"))
    parsed = urlparse(absolute)
    upstream_url = urlunparse(("wss" if parsed.scheme == "https" else "ws", parsed.netloc, parsed.path, "", parsed.query, ""))
    await websocket.accept()
    try:
        async with websockets.connect(upstream_url, additional_headers={"Authorization":f"Bearer {mint_tool_service_token(grant['tool'])}"}, max_size=8*1024*1024) as upstream:
            async def browser_to_tool():
                while True:
                    msg=await websocket.receive()
                    if msg["type"]=="websocket.disconnect": return
                    data=msg.get("text") if msg.get("text") is not None else msg.get("bytes")
                    if data is not None: await upstream.send(data)
            async def tool_to_browser():
                async for data in upstream:
                    await (websocket.send_bytes(data) if isinstance(data,bytes) else websocket.send_text(data))
            tasks=[asyncio.create_task(browser_to_tool()),asyncio.create_task(tool_to_browser())]
            done,pending=await asyncio.wait(tasks,return_when=asyncio.FIRST_COMPLETED)
            for task in pending: task.cancel()
            await asyncio.gather(*tasks,return_exceptions=True)
    except Exception:
        await websocket.close(code=1013)


web_dist = Path(__file__).resolve().parents[2] / "frontend" / "dist"
if web_dist.exists():
    app.mount("/assets", StaticFiles(directory=web_dist / "assets"), name="assets")

    @app.get("/{path:path}", include_in_schema=False)
    def spa(path: str):
        target = web_dist / path
        return FileResponse(target if path and target.is_file() else web_dist / "index.html")
