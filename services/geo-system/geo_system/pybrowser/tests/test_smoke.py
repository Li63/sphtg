"""冒烟测试:服务能起、健康端点通、鉴权 fail-closed。

不依赖 Playwright/chromium —— 池在 Playwright 缺失时降级为不可用,/healthz 与管理端点照常。
"""

import os

# 必须在导入 app 之前设 token(config 是进程级单例)。
os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from fastapi.testclient import TestClient  # noqa: E402

from app.main import app  # noqa: E402
from app.pool import PoolUnavailableError  # noqa: E402


def test_healthz():
    with TestClient(app) as client:
        r = client.get("/healthz")
        assert r.status_code == 200
        assert r.json()["status"] == "ok"
        assert r.json()["version"] == "0.8.1"


def test_pool_stats_requires_token():
    with TestClient(app) as client:
        # 无 token → 401
        assert client.get("/v1/pool/stats").status_code == 401
        # 错 token → 401
        bad = client.get("/v1/pool/stats", headers={"Authorization": "Bearer wrong"})
        assert bad.status_code == 401
        # 对 token → 200,返回池状态(无 Playwright 时 available=False)
        ok = client.get("/v1/pool/stats", headers={"Authorization": "Bearer testtoken"})
        assert ok.status_code == 200
        body = ok.json()
        assert "available" in body
        assert "slots" in body


def test_publish_pool_unavailable_returns_platform_down(monkeypatch):
    """池不可用时 /v1/publish 不该 5xx，而是 HTTP200 + platform_down。

    显式注入池故障，避免测试结果依赖执行环境是否恰好安装 Chromium。
    """
    with TestClient(app) as client:
        async def unavailable(*_args, **_kwargs):
            raise PoolUnavailableError("browser pool unavailable")

        monkeypatch.setattr(client.app.state.pool, "acquire", unavailable)
        r = client.post(
            "/v1/publish",
            headers={"Authorization": "Bearer testtoken"},
            json={
                "platform_code": "toutiao",
                "account": {"id": 1, "platform_code": "toutiao"},
                "article": {"title": "标题够长可过门槛", "content": "x" * 60},
            },
        )
        assert r.status_code == 200
        assert r.json()["error_code"] == "platform_down"


def test_request_validation_error_never_echoes_request_canaries():
    canaries = {
        "body": "PRIVATE MULTI WORD BODY CANARY",
        "cookie": "PRIVATE COOKIE CANARY",
        "title": "PRIVATE TITLE CANARY",
        "input": "PRIVATE INPUT CANARY",
    }
    with TestClient(app) as client:
        response = client.post(
            "/v1/selfmedia/verify-unknown",
            headers={"Authorization": "Bearer testtoken"},
            json={
                "platform_code": "csdn",
                "account": {
                    "id": canaries["input"],
                    "platform_code": "csdn",
                    "cookies": {
                        "cookies": [
                            {"name": "sid", "value": canaries["cookie"]}
                        ]
                    },
                },
                "title": canaries["title"],
                "body": canaries["body"],
            },
        )

    assert response.status_code == 422
    assert response.json() == {
        "code": "invalid_request",
        "message": "请求参数无效",
    }
    rendered = response.text
    assert all(value not in rendered for value in canaries.values())
