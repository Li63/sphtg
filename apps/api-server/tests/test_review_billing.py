"""Reviewer regressions for independent voice rates, real-source settlement and reconciliation."""
import csv
from datetime import timedelta
from decimal import Decimal
from io import StringIO

import pytest
from sqlalchemy import func, select
from sqlalchemy.orm import Session

from app import billing, core
from app.live_studio.config import DEFAULT_VC_MODEL

FINANCE = "/api/v1/merchant/finance"


def data(response):
    assert response.status_code == 200 and response.json()["code"] == 0, response.text
    return response.json()["data"]


def test_seed_catalog_repairs_an_existing_store_without_demo_users_or_price_reset():
    engine = core.make_engine("sqlite:///:memory:")
    try:
        core.Base.metadata.create_all(engine)
        with Session(engine) as db:
            billing.seed_catalog(db)
            voices = {row.model_code: row for row in db.scalars(
                select(billing.Spec).filter_by(app_code="live", service_type="tts")
            )}
            builtin = voices["qwen3-tts-flash"]
            cloned = voices[DEFAULT_VC_MODEL]
            assert builtin.spec_key != cloned.spec_key and builtin.base_price_points != cloned.base_price_points
            count = db.scalar(select(func.count()).select_from(billing.Spec))
            builtin.base_price_points = Decimal("8.97")
            db.delete(cloned)
            db.commit()
            billing.seed_catalog(db)
            billing.seed_catalog(db)
            db.commit()
            assert db.scalar(select(func.count()).select_from(billing.Spec)) == count
            assert db.scalar(select(billing.Spec).filter_by(model_code=DEFAULT_VC_MODEL))
            assert builtin.base_price_points == Decimal("8.97")
            for model in (core.User, core.Merchant, billing.Task, billing.MerchantLedger):
                assert db.scalar(select(func.count()).select_from(model)) == 0
    finally:
        engine.dispose()


def test_demo_seed_is_idempotent_and_separate_tts_prices_reach_tasks(client):
    with core.transaction() as db:
        shop, window = db.get(core.Merchant, 1), db.get(core.Merchant, 2)
        billing.seed(db, shop, window)
        billing.seed(db, shop, window)
        assert shop.credit_balance == Decimal("10000.00")
        assert db.scalar(select(func.count()).select_from(billing.Task)) == 1
        assert db.scalar(select(func.count()).select_from(billing.MerchantLedger)) == 2
        for model, amount in (("qwen3-tts-flash", "1.23"), (DEFAULT_VC_MODEL, "7.89")):
            spec = db.scalar(select(billing.Spec).filter_by(service_type="tts", model_code=model))
            spec.base_price_points = Decimal(amount)
            task = billing.start_task(db, shop, spec)
            billing.finish_task(db, task, [])
            assert task.charged_points == Decimal(amount)
            assert task.model_code == model and task.spec_id == spec.id
        assert shop.credit_balance == Decimal("9990.88")


@pytest.mark.parametrize(("offline", "key", "provider"), [
    ("1", "test-only", None), ("0", "", None), ("0", "  ", None), ("0", "test-only", "mock"),
])
def test_mock_never_receives_full_oem_commission(client, monkeypatch, offline, key, provider):
    # Make even a stale or incorrectly classified provider configuration safe. No API is invoked.
    monkeypatch.setenv("LAIKE_OFFLINE", offline)
    monkeypatch.setattr(billing, "project_config", lambda *_: {"service_source": "oem_own", "api_key": key})
    with core.transaction() as db:
        shop = db.get(core.Merchant, 2)
        agent = db.get(core.Agent, shop.agent_id)
        before = agent.credit_balance
        spec = db.scalar(select(billing.Spec).filter_by(service_type="image"))
        db.add(billing.PriceOverride(agent_id=shop.agent_id, spec_id=spec.id,
                                     pricing_mode="markup_pct", markup_pct=Decimal("20.00")))
        task = billing.start_task(db, shop, spec)
        if provider is None:
            assert task.service_source == "platform"
            billing.finish_task(db, task, [])
        else:
            billing.finish_task(db, task, [], provider=provider)
        settlement = db.get(billing.Settlement, task.task_id)
        assert task.service_source == "platform"
        assert settlement.commission_points == settlement.settled_points == Decimal("2.00")
        assert agent.credit_balance - before == Decimal("2.00")


def test_task_header_and_csv_share_filters_and_exact_task_totals(client, login):
    shop, other = login("coffee_direct"), login("window_oem")
    with core.transaction() as db:
        merchant = db.get(core.Merchant, 1)
        original = db.scalar(select(billing.Task).filter_by(merchant_id=merchant.id))
        other_task = billing.start_task(db, merchant, db.scalar(select(billing.Spec).filter_by(service_type="image")))
        billing.finish_task(db, other_task, [])
        live = billing.start_task(db, merchant, db.scalar(select(billing.Spec).filter_by(service_type="comment_qa")))
        billing.finish_task(db, live, [])
        task_id = original.task_id
        past = (core.now().date() - timedelta(days=45)).isoformat()
        db.scalar(select(billing.MerchantLedger).filter_by(
            task_id=task_id, scene="charge")).created_at = past + "T23:59:59+08:00"

    def overview(headers=shop, **query):
        return data(client.get(FINANCE + "/overview", headers=headers, params=query))

    def csv_rows(headers=shop, **query):
        result = client.get(FINANCE + "/ledgers/export", headers=headers, params=query)
        assert result.status_code == 200, result.text
        return list(csv.DictReader(StringIO(result.content.decode("utf-8-sig"))))

    report = overview(task_id=task_id)
    assert report["charged_points"] == "1440.00" and report["refunded_points"] == "960.00"
    assert report["net_points"] == "480.00" and report["charge_count"] == 1
    assert overview(task_id=task_id, range="today")["net_points"] == "480.00"
    assert overview(task_id=task_id, app_code="live")["charge_count"] == 0
    assert overview(app_code="live")["net_points"] == "1.00"
    assert overview(start_date=past, end_date=past)["net_points"] == "1440.00"
    assert overview(other, task_id=task_id)["net_points"] == "0.00"
    query = dict(task_id=task_id, app_code="matrix", scene="charge", start_date=past, end_date=past, range="custom")
    rows = csv_rows(**query)
    assert len(rows) == 1 and rows[0]["task_id"] == task_id and rows[0]["delta_points"] == "-1440.00"
    for field in ("charged_points", "refunded_points", "net_points"):
        assert rows[0]["task_" + field] == report[field]
    assert not csv_rows(other, **query)
    assert not csv_rows(**{**query, "app_code": "live"})
    assert not csv_rows(**{**query, "scene": "refund"})
    assert not csv_rows(**{**query, "range": "today"})
    for period in ("today", "7d", "30d"):
        filters = dict(task_id=task_id, scene="charge", range=period)
        summary = overview(**filters)
        page = data(client.get(FINANCE + "/ledgers", headers=shop, params=filters))
        exported = csv_rows(**filters)
        assert len(exported) == page["total"] == summary["charge_count"] == 1
        assert exported[0]["delta_points"] == page["items"][0]["delta_points"] == "-1440.00"
        assert summary["net_points"] == "1440.00" and summary["refunded_points"] == "0.00"
        assert csv_rows(**filters, business_id=exported[0]["business_id"]) == exported
        assert not csv_rows(**filters, keyword="不匹配的关键词")
