"""#10 and #13 — startup and provider selection must fail closed."""
import pytest
from fastapi.testclient import TestClient
from sqlalchemy import func, select
from sqlalchemy.orm import Session

from app import core, main
from app.billing_models import Spec, Task
from app.matrix_models import MatrixPolicy


@pytest.fixture
def isolated_db(tmp_path, monkeypatch):
    monkeypatch.setattr(core, "engine", core.make_engine(f"sqlite:///{tmp_path / 'empty.db'}"))
    monkeypatch.setattr(core, "MEDIA", tmp_path / "media")
    core.MEDIA.mkdir()
    monkeypatch.setenv("LAIKE_ENV", "prod")
    monkeypatch.delenv("LAIKE_BOOTSTRAP_ADMIN_PASSWORD", raising=False)
    monkeypatch.delenv("LAIKE_SEED_DEMO", raising=False)
    yield
    core.engine.dispose()


@pytest.mark.parametrize("value", [None, "  ", "Admin@123456"])
def test_prod_without_private_password_never_writes_demo_accounts(isolated_db, monkeypatch, value):
    if value is not None:
        monkeypatch.setenv("LAIKE_BOOTSTRAP_ADMIN_PASSWORD", value)
    with pytest.raises(RuntimeError, match="LAIKE_BOOTSTRAP_ADMIN_PASSWORD"):
        main.initialize()
    with Session(core.engine) as db:
        assert not db.scalar(select(core.User.id))


@pytest.mark.parametrize(("env", "flag"), [("prod", None), ("prod", "1"), ("dev", "0")])
def test_non_demo_initialization_is_repeatable_and_preserves_catalog(isolated_db, monkeypatch, env, flag):
    monkeypatch.setenv("LAIKE_ENV", env)
    if flag is not None:
        monkeypatch.setenv("LAIKE_SEED_DEMO", flag)
    password = "private-test-password-134"
    monkeypatch.setenv("LAIKE_BOOTSTRAP_ADMIN_PASSWORD", password)
    main.initialize()
    monkeypatch.delenv("LAIKE_BOOTSTRAP_ADMIN_PASSWORD")
    with TestClient(main.create_app()) as test:
        brand = test.get("/api/v1/public/brand-config").json()["data"]
        assert brand["demo_mode"] is False
        url = "/api/v1/auth/login"
        assert test.post(url, json={"username":"admin", "password":"Admin@123456"}).status_code == 401
        assert test.post(url, json={"username":"admin", "password":password}).status_code == 200
        with Session(core.engine) as db:
            assert list(db.scalars(select(core.User.username))) == ["admin"]
            assert db.scalar(select(func.count()).select_from(core.App)) == 18
            assert db.get(core.App, "video_gen")
            assert db.get(MatrixPolicy, 1)
            assert db.scalar(select(Spec).filter_by(service_type="mashup"))
            assert not db.scalar(select(Task.task_id))
            assert not db.scalar(select(core.Merchant.id))


def test_demo_indicator_and_production_refuses_existing_public_credentials(client, monkeypatch):
    for host in ("localhost", "brand.demo.local"):
        assert client.get("/api/v1/public/brand-config", headers={"X-Brand-Host":host}).json()["data"]["demo_mode"]
    monkeypatch.setenv("LAIKE_ENV", "prod")
    with pytest.raises(RuntimeError, match="演示"):
        main.initialize()


def test_switch_own_service_requires_nonblank_stored_or_submitted_key(client, login):
    headers = login("agent_oem")
    path = "/api/v1/agent/oem/project-configs/matrix"
    for extra in ({}, {"bailian_api_key":"  "}, {"bailian_api_key":"******"}):
        result = client.put(path, headers=headers, json={"service_source":"oem_own", **extra}).json()
        assert result["code"] == 40001
        assert result["message"] == "切换自有百炼接口前请先配置有效的百炼 API Key"
    with Session(core.engine) as db:
        assert db.get(core.Project, (2, "matrix")) is None
    assert client.put(path, headers=headers, json={
        "service_source":"platform", "bailian_api_key":"unit-test-only"}).status_code == 200
    result = client.put(path, headers=headers, json={
        "service_source":"oem_own", "bailian_api_key":""}).json()["data"]
    assert result["key_configured"] and result["service_source"] == "oem_own"
    assert "unit-test-only" not in str(result)


@pytest.mark.parametrize("key,offline", [("", "0"), ("   ", "0"), ("unit-test", "1")])
def test_legacy_own_without_active_key_stays_mock_and_earns_no_full_return(client, login, idem,
                                                                        monkeypatch, key, offline):
    from app.billing_models import Settlement
    monkeypatch.setenv("LAIKE_OFFLINE", offline)
    # An invalid OEM configuration must not silently consume platform credentials.
    monkeypatch.setenv("BAILIAN_API_KEY", "platform-should-not-be-used")
    with core.transaction() as db:
        db.add(core.Project(agent_id=2, app_code="matrix", config={"service_source":"oem_own", "api_key":key}))
        db.flush()
        config = core.project_config(db, db.get(core.Merchant, 2), "matrix")
        assert config["service_source"] == "platform" and not config["api_key"]
    result = client.post("/api/v1/merchant/matrix/generations", headers=idem(login("window_oem")),
                         json={"mode":"image","model_code":"qwen-image-2.0","aspect_ratio":"1:1",
                               "resolution":"1K","prompt":"门窗"}).json()["data"]
    assert result["provider"] == "mock" and result["service_source"] == "platform"
    with Session(core.engine) as db:
        settlement = db.get(Settlement, result["task_id"])
        assert settlement.commission_points == settlement.settled_points == 0
