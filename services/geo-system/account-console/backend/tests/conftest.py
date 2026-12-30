import os
os.environ["CONSOLE_DATABASE_URL"] = "sqlite:///./test-account-console.db"
os.environ["CONSOLE_COOKIE_SECURE"] = "false"
os.environ["CONSOLE_MASTER_KEY"] = "unit-test-master-key"
os.environ["CONSOLE_JWT_SECRET"] = "unit-test-jwt-key"
os.environ["CONSOLE_DEMO_MODE"] = "true"
os.environ["CONSOLE_START_WORKER"] = "false"
os.environ["CONSOLE_INITIALIZE_OBJECT_STORAGE"] = "false"

import pytest
from fastapi.testclient import TestClient

from app.db import Base, engine
from app.main import app


@pytest.fixture(autouse=True)
def clean_db():
    Base.metadata.drop_all(engine); Base.metadata.create_all(engine)
    yield
    Base.metadata.drop_all(engine)


@pytest.fixture
def client():
    with TestClient(app) as c: yield c


@pytest.fixture
def authed(client):
    r = client.post("/api/v1/auth/login", json={"email":"admin@example.com","password":"Admin123!"})
    assert r.status_code == 200
    return client
