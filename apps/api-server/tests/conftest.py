"""Every API test gets a private copy of a real, freshly seeded database and media tree."""
import os
import shutil
from uuid import uuid4

import pytest
from fastapi.testclient import TestClient

os.environ["LAIKE_ENV"] = "dev"
os.environ["LAIKE_SEED_DEMO"] = "1"
os.environ["LAIKE_OFFLINE"] = "1"
os.environ["LAIKE_SCHEDULER"] = "0"
os.environ["DATABASE_URL"] = "sqlite://"
for key in ("BAILIAN_API_KEY", "DASHSCOPE_API_KEY", "OSS_ACCESS_KEY_SECRET"):
    os.environ.pop(key, None)


@pytest.fixture(scope="session")
def baseline(tmp_path_factory):
    from app import core, main
    root = tmp_path_factory.mktemp("laike")
    old_engine, old_media = core.engine, core.MEDIA
    core.engine = core.make_engine(f"sqlite:///{root / 'test.db'}")
    core.MEDIA = root / "media"
    core.MEDIA.mkdir()
    try:
        main.initialize()
    finally:
        core.engine.dispose()
        core.engine, core.MEDIA = old_engine, old_media
    return root


@pytest.fixture
def client(tmp_path, baseline, monkeypatch):
    from app import core, main
    shutil.copytree(baseline, tmp_path, dirs_exist_ok=True)
    monkeypatch.setattr(core, "engine", core.make_engine(f"sqlite:///{tmp_path / 'test.db'}"))
    monkeypatch.setattr(core, "MEDIA", tmp_path / "media")
    with TestClient(main.create_app()) as test:
        yield test


@pytest.fixture
def login(client):
    def sign_in(username, password=None):
        prefix = "Admin" if username == "admin" else "Agent" if username.startswith("agent_") else "Merchant"
        response = client.post("/api/v1/auth/login", json={
            "username": username, "password": password or prefix + "@123456"})
        assert response.status_code == 200, response.text
        return {"Authorization": "Bearer " + response.json()["data"]["access_token"]}
    return sign_in


@pytest.fixture
def idem():
    return lambda headers, key=None: {**headers, "X-Idempotency-Key": key or uuid4().hex}
