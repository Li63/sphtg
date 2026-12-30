import csv
from concurrent.futures import ThreadPoolExecutor
from decimal import Decimal
from io import StringIO

from sqlalchemy import select

from app import billing
from app.core import Merchant, transaction

ADMIN = "/api/v1/admin"
AGENT = "/api/v1/agent"
SHOP = "/api/v1/merchant"


def ok(response):
    assert response.status_code == 200, response.text
    assert response.json()["code"] == 0, response.text
    return response.json()["data"]


def items(response):
    return ok(response)["items"]


def specs(client, headers, role=AGENT):
    return items(client.get(role + "/pricing/specs", headers=headers))


def pick(rows, service):
    return next(row for row in rows if row["service_type"] == service and row["status"] == "active")


def markup(client, agent, spec, percent="20.00"):
    return ok(client.put(
        AGENT + "/pricing/specs/batch", headers=agent,
        json={"items": [{"id": spec["id"], "pricing_mode": "markup_pct", "markup_pct": percent}]},
    ))


def charge(spec_id, quantity, key="order-1", finish=True):
    with transaction() as db:
        db.info["idempotency_key"] = key
        merchant = db.scalar(select(Merchant).where(Merchant.owner_type == "oem_agent"))
        task = billing.start_task(db, merchant, db.get(billing.Spec, spec_id), quantity)
        if finish:
            billing.finish_task(db, task, [])
        return task.task_id


def test_price_quote_bulk_validation_and_isolation(client, login):
    admin, agent, normal = map(login, ("admin", "agent_oem", "agent_normal"))
    rows = specs(client, admin, ADMIN)
    assert not {"crm", "store_qr"}.intersection(row["app_code"] for row in rows)
    unknown = next(row for row in rows if row["status"] == "unpriced")
    spec = pick(rows, "video")
    markup(client, agent, spec)

    def quote_as(who, spec_id):
        return client.post(AGENT + "/pricing/quote", headers=who, json={"spec_id": spec_id, "quantity": 5})

    assert ok(quote_as(agent, spec["id"])) == {
        "base_unit_price": "10.00", "sale_unit_price": "12.00", "base_total": "50.00",
        "sale_total": "60.00", "estimated_commission": "10.00", "billing_unit": "second",
    }
    assert ok(quote_as(normal, spec["id"]))["sale_total"] == "50.00"
    assert quote_as(agent, unknown["id"]).json()["code"] == 20005
    changes = items(client.get(AGENT + "/pricing/logs", headers=agent))
    assert len(changes) == 1 and changes[0]["operator_username"] == "agent_oem"
    assert changes[0]["new_value"] == "加价 20.00%"
    assert not items(client.get(AGENT + "/pricing/logs", headers=normal))

    changes = [{"id": spec["id"], "base_price_points": "20.20"},
               {"id": unknown["id"], "base_price_points": "1.001"}]
    path = ADMIN + "/pricing/specs/batch"
    assert client.put(path, headers=admin, json={"items": changes}).json()["code"] == 40001
    assert ok(quote_as(agent, spec["id"]))["sale_total"] == "60.00"
    changes[1]["base_price_points"] = "0.01"
    ok(client.put(path, headers=admin, json={"items": changes}))
    assert ok(quote_as(agent, spec["id"]))["sale_total"] == "121.20"
    assert ok(quote_as(agent, unknown["id"]))["sale_total"] == "0.05"
    assert len(items(client.get(ADMIN + "/pricing/logs", headers=admin))) >= 2
    ok(client.put(path, headers=admin, json={"items": [{"id": spec["id"], "base_price_points": None}]}))
    assert quote_as(agent, spec["id"]).json()["code"] == 20005


def test_seed_finance_csv_and_tenant_scope(client, login, idem):
    coffee, window = map(login, ("coffee_direct", "window_oem"))
    task = items(client.get(SHOP + "/tasks?app_code=matrix&status=completed", headers=coffee))[0]
    path = SHOP + "/tasks/" + task["task_id"]
    detail = ok(client.get(path, headers=coffee))
    assert detail["charged_points"] == "1440.00"
    assert detail["refunded_points"] == "960.00"
    assert detail["net_points"] == "480.00"
    assert detail["refund_status"] == "partial"
    assert [row["delta_points"] for row in detail["ledgers"]] == ["-1440.00", "960.00"]
    assert detail["ledgers"][-1]["balance_after"] == "10000.00"
    assert client.get(path, headers=window).status_code in (403, 404)
    assert client.post(path + "/refund-simulate", headers=idem(window),
                       json={"refund_points": "1.00"}).status_code in (403, 404)

    finance = SHOP + "/finance"
    report = ok(client.get(finance + "/overview?range=30d", headers=coffee))
    assert report["charged_points"] == "1440.00" and report["refunded_points"] == "960.00"
    assert report["net_points"] == "480.00" and report["charge_count"] == 1
    ledgers = finance + "/ledgers"
    query = {"task_id": task["task_id"]}
    assert not items(client.get(ledgers, headers=window, params=query))
    assert len(items(client.get(ledgers, headers=coffee, params=query))) == 2
    response = client.get(ledgers + "/export", headers=coffee, params={**query, "scene": "refund"})
    assert response.headers["content-type"].startswith("text/csv")
    rows = list(csv.DictReader(StringIO(response.content.decode("utf-8-sig"))))
    assert len(rows) == 1 and rows[0]["delta_points"] == "960.00"
    assert rows[0]["task_id"] == task["task_id"]
    assert not items(client.get(ledgers, headers=coffee, params={"end_date": "2000-01-01"}))
    assert client.get(finance + "/overview?range=custom", headers=coffee).json()["code"] == 40001


def test_atomic_transfers_and_concurrent_replay(client, login, idem):
    agent, other, admin = map(login, ("agent_oem", "agent_normal", "admin"))
    shop = ok(client.get(SHOP + "/workspace", headers=login("window_oem")))["merchant"]
    target = f"/merchants/{shop['id']}/credits/adjust"
    path = AGENT + target
    body = {"delta_points": "+1.23", "reason": "为展厅补充算力"}
    assert client.post(path, headers=agent, json=body).json()["code"] == 40001
    assert client.post(path, headers=idem(other), json=body).json()["code"] == 10003
    headers = idem(agent)
    with ThreadPoolExecutor(3) as workers:
        results = list(workers.map(lambda _: ok(client.post(path, headers=headers, json=body)), range(3)))
    assert results[0] == results[1] == results[2]
    assert results[0]["merchant_balance_after"] == "8001.23"
    assert client.post(path, headers=headers, json={**body, "reason": "不同请求"}).json()["code"] == 40009

    for delta, code in [("-8001.24", 20003), ("9999999999", 20003), ("0", 40001),
                        ("1.234", 40001), ("NaN", 40001), ("1e2", 40001), (1.23, 40001)]:
        assert client.post(path, headers=idem(agent),
                           json={**body, "delta_points": delta}).json()["code"] == code
    assert client.post(path, headers=idem(agent), json={**body, "reason": "  "}).json()["code"] == 40001
    ok(client.post(path, headers=idem(agent), json={**body, "delta_points": "-1.23"}))
    own = items(client.get(AGENT + "/ledgers/self", headers=agent))
    merchants = items(client.get(AGENT + "/ledgers/merchants", headers=agent))
    assert len(own) == len(merchants) == 2
    assert own[0]["delta_points"] == "1.23" and merchants[0]["delta_points"] == "-1.23"
    assert own[0]["balance_after"] == own[1]["balance_before"]
    assert merchants[0]["balance_after"] == "8000.00"
    assert not items(client.get(AGENT + "/ledgers/merchants", headers=other))
    ok(client.post(ADMIN + target, headers=idem(admin), json=body))
    assert len(items(client.get(AGENT + "/ledgers/self", headers=agent))) == 2
    ok(client.post(ADMIN + f"/agents/{shop['agent_id']}/credits/adjust", headers=idem(admin), json=body))
    assert len(items(client.get(ADMIN + "/ledgers?ledger_type=agent", headers=admin))) == 3


def test_commission_snapshot_partial_refund_replay_and_failure(client, login, idem):
    agent, shop, other = map(login, ("agent_oem", "window_oem", "agent_normal"))
    spec = pick(specs(client, agent), "video")
    markup(client, agent, spec)
    task_id = charge(spec["id"], 5)
    markup(client, agent, spec, "5.00")  # 渠道后续调价不能改变历史入账和冲回
    path = SHOP + "/tasks/" + task_id + "/refund-simulate"
    details = AGENT + "/settlement/details?task_id=" + task_id

    def summary():
        return ok(client.get(AGENT + "/settlement/summary", headers=agent))

    assert not items(client.get(details, headers=other))
    assert summary()["settled_net_points"] == "10.00"
    headers = idem(shop)
    with ThreadPoolExecutor(3) as workers:
        refunds = list(workers.map(lambda _: ok(client.post(
            path, headers=headers, json={"refund_points": "20.00"})), range(3)))
    assert refunds[0] == refunds[1] == refunds[2]
    assert refunds[0]["status"] == "completed"
    assert refunds[0]["net_points"] == "40.00"
    assert summary()["clawed_back_points"] == "3.33"
    assert client.post(path, headers=idem(shop), json={"refund_points": "40.01"}).json()["code"] == 40001
    ok(client.post(path, headers=idem(shop), json={"refund_points": "20.00"}))
    assert summary()["clawed_back_points"] == "6.67"
    failure = ok(client.post(path, headers=idem(shop), json={"status": "failed", "reason": "生成失败"}))
    assert failure["refunded_points"] == "60.00" and failure["status"] == "failed"
    assert summary() == {"pending_points": "0.00", "settled_net_points": "0.00",
                         "pending_clawback_points": "0.00", "clawed_back_points": "10.00"}
    assert items(client.get(details, headers=agent))[0]["clawed_back_points"] == "10.00"
    assert len(items(client.get(AGENT + "/ledgers/self?task_id=" + task_id, headers=agent))) == 4
    assert len(items(client.get(AGENT + "/ledgers/merchants?task_id=" + task_id, headers=agent))) == 4


def test_oem_own_full_return_and_platform_editing(client, login, idem, monkeypatch):
    agent, shop = map(login, ("agent_oem", "window_oem"))
    rows = specs(client, agent)
    video, mashup = pick(rows, "video"), pick(rows, "mashup")
    for spec in (video, mashup):
        markup(client, agent, spec)
    config = {"service_source": "oem_own", "bailian_api_key": "fake-offline-key"}
    ok(client.put(AGENT + "/oem/project-configs/matrix", headers=agent, json=config))
    log = items(client.get(AGENT + "/pricing/logs", headers=agent))[0]
    assert log["new_value"] == "oem_own" and config["bailian_api_key"] not in str(log)
    # 直接调用账务服务验证自有渠道结算，不会创建或调用外部供应商客户端。
    with monkeypatch.context() as environment:
        environment.setenv("LAIKE_OFFLINE", "0")
        own = charge(video["id"], 5)
    public = charge(mashup["id"], 5, key="editing")
    details = items(client.get(AGENT + "/settlement/details", headers=agent))
    detail = {row["task_id"]: row for row in details}
    assert detail[own]["service_source"] == "oem_own" and detail[own]["commission_points"] == "60.00"
    assert detail[public]["service_source"] == "platform" and detail[public]["commission_points"] == "10.00"
    ok(client.post(SHOP + f"/tasks/{own}/refund-simulate", headers=idem(shop),
                   json={"refund_points": "4.05"}))
    report = ok(client.get(AGENT + "/settlement/summary", headers=agent))
    assert report["settled_net_points"] == "65.95" and report["clawed_back_points"] == "4.05"


def test_failure_before_settlement_and_duplicate_callback(client, login):
    agent, shop = map(login, ("agent_oem", "window_oem"))
    spec = pick(specs(client, agent), "video")
    markup(client, agent, spec)
    task_id = charge(spec["id"], 5, finish=False)
    summary = AGENT + "/settlement/summary"
    assert ok(client.get(summary, headers=agent))["pending_points"] == "10.00"
    with transaction() as db:
        task = db.get(billing.Task, task_id)
        for _ in range(3):
            billing.fail_task(db, task, "模型未返回结果")
        assert task.refunded_points == task.charged_points == Decimal("60.00")
    task = ok(client.get(SHOP + "/tasks/" + task_id, headers=shop))
    assert task["status"] == "failed" and task["net_points"] == "0.00"
    assert len(task["ledgers"]) == 2
    assert set(ok(client.get(summary, headers=agent)).values()) == {"0.00"}
    assert not items(client.get(AGENT + "/ledgers/self", headers=agent))


def test_agent_can_owe_a_clawback_without_blocking_merchant_refund(client, login, idem):
    agent, shop, admin = map(login, ("agent_oem", "window_oem", "admin"))
    spec = pick(specs(client, agent), "video")
    markup(client, agent, spec)
    task_id = charge(spec["id"], 5)
    entry = items(client.get(AGENT + "/ledgers/self", headers=agent))[0]
    adjust = ADMIN + f"/agents/{entry['agent_id']}/credits/adjust"
    ok(client.post(adjust, headers=idem(admin),
                   json={"delta_points": "-" + entry["balance_after"], "reason": "提走可用余额"}))
    refunded = ok(client.post(SHOP + f"/tasks/{task_id}/refund-simulate", headers=idem(shop),
                              json={"failed": True}))
    assert refunded["net_points"] == "0.00"
    assert refunded["ledgers"][-1]["balance_after"] == "8000.00"

    def summary():
        return ok(client.get(AGENT + "/settlement/summary", headers=agent))

    assert summary()["pending_clawback_points"] == "10.00"
    for amount, pending, available in (("3.15", "6.85", "0.00"), ("7.00", "0.00", "0.15")):
        balance = ok(client.post(adjust, headers=idem(admin), json={"delta_points": amount, "reason": "补充"}))
        assert balance["balance_after"] == available
        assert summary()["pending_clawback_points"] == pending
    assert summary()["settled_net_points"] == "0.00"
    assert summary()["clawed_back_points"] == "10.00"


def test_fractional_points_exactness_and_competing_debits(client, login, idem):
    admin, shop = map(login, ("admin", "coffee_direct"))
    target = ADMIN + "/merchants/1/credits/adjust"
    top_up = {"delta_points": "90071992547409.93", "reason": "高精度对账"}
    response = ok(client.post(target, headers=idem(admin), json=top_up))
    assert response["balance_after"] == "90071992557409.93"
    # 一次扣回后只留 1 分点，两个不同请求并发时只有一个能成功。
    ok(client.post(target, headers=idem(admin),
                   json={"delta_points": "-90071992557409.92", "reason": "冲销"}))
    attempts = [idem(admin), idem(admin)]
    with ThreadPoolExecutor(2) as workers:
        results = list(workers.map(lambda h: client.post(
            target, headers=h, json={"delta_points": "-0.01", "reason": "竞争扣款"}).json(), attempts))
    assert sorted(row["code"] for row in results) == [0, 20003]
    assert items(client.get(SHOP + "/finance/ledgers", headers=shop))[0]["balance_after"] == "0.00"
    assert ok(client.get(SHOP + "/finance/overview?range=30d", headers=shop))["net_points"] == "480.00"


def test_refund_simulation_can_be_disabled(client, login, idem, monkeypatch):
    shop = login("coffee_direct")
    item = items(client.get(SHOP + "/tasks", headers=shop))[0]
    path = SHOP + "/tasks/" + item["task_id"]
    monkeypatch.setenv("LAIKE_ALLOW_REFUND_SIMULATE", "0")
    response = client.post(path + "/refund-simulate", headers=idem(shop), json={"refund_points": "1.00"})
    assert response.status_code == 403 and response.json()["code"] == 10003
    assert ok(client.get(path, headers=shop))["net_points"] == "480.00"


def test_cross_day_finance_reports_refund_on_its_actual_posting_date(client, login):
    from datetime import timedelta
    from app.core import now

    shop = login("coffee_direct")
    day = (now() - timedelta(days=45)).date().isoformat()
    with transaction() as db:
        charge_row = db.scalar(select(billing.MerchantLedger).where(billing.MerchantLedger.scene == "charge"))
        charge_row.created_at = day + "T23:59:59+08:00"
    finance = SHOP + "/finance/overview"
    early = ok(client.get(finance, headers=shop, params={"range": "custom", "start_date": day, "end_date": day}))
    assert early["net_points"] == "1440.00" and early["charge_count"] == 1
    assert early["business_breakdown"][0]["share_pct"] == "100.00"
    current = ok(client.get(finance, headers=shop, params={"range": "7d"}))
    assert current["charged_points"] == "0.00" and current["refunded_points"] == "960.00"
    assert current["net_points"] == "-960.00"
    assert current["business_breakdown"][0]["share_pct"] == "0.00"
    report = ok(client.get(SHOP + "/workspace", headers=shop))
    assert report["period_net_points"] == "-960.00"


def test_transfer_keeps_charge_refund_and_commission_under_original_agent(client, login, idem):
    admin, old, new, shop = map(login, ("admin", "agent_oem", "agent_normal", "window_oem"))
    spec = pick(specs(client, old), "video")
    markup(client, old, spec)
    task = charge(spec["id"], 5)
    before = ok(client.get(SHOP + "/workspace", headers=shop))["merchant"]
    new_id = ok(client.get("/api/v1/auth/me", headers=new))["agent_id"]
    shop_id = before["id"]
    ok(client.patch(ADMIN + f"/merchants/{shop_id}", headers=admin,
                    json={"agent_id": new_id, "owner_type": "normal_agent", "name": "新代理接手后的名称"}))
    ok(client.post(AGENT + f"/merchants/{shop_id}/credits/adjust", headers=idem(new),
                   json={"delta_points": "37.00", "reason": "新代理划拨"}))
    task_path = SHOP + f"/tasks/{task}"
    ok(client.post(task_path + "/refund-simulate", headers=idem(shop), json={"refund_points": "30.00"}))
    detail = ok(client.get(task_path, headers=shop))
    assert detail["net_points"] == "30.00"
    assert all(row["agent_id"] == before["agent_id"] for row in detail["ledgers"])
    assert detail["ledgers"][-1]["balance_after"] == "8007.00"
    for suffix in ("ledgers/self", "ledgers/merchants", "settlement/details"):
        path = AGENT + "/" + suffix + "?task_id=" + task
        assert not items(client.get(path, headers=new))
        old_rows = items(client.get(path, headers=old))
        assert old_rows and "新代理接手后的名称" not in str(old_rows)
        if suffix == "ledgers/merchants":
            assert [item["delta_points"] for item in old_rows] == ["30.00", "-60.00"]
            assert old_rows[0]["balance_after"] is None
    assert ok(client.get(AGENT + "/settlement/summary", headers=old))["settled_net_points"] == "5.00"
    assert ok(client.get(AGENT + "/settlement/summary", headers=new))["settled_net_points"] == "0.00"
    assert ok(client.get(AGENT + "/overview", headers=old))["trend_7d"][-1]["net_points"] == "30.00"
    assert ok(client.get(AGENT + "/overview", headers=new))["trend_7d"][-1]["net_points"] == "0.00"

    def as_merchant(operator):
        request = {"target_type": "merchant", "target_id": shop_id, "reason": "核账"}
        token = ok(client.post("/api/v1/auth/impersonate", headers=operator, json=request))["access_token"]
        return {"Authorization": "Bearer " + token}

    agent_view = as_merchant(new)
    assert client.get(task_path, headers=agent_view).status_code == 404
    assert not items(client.get(SHOP + "/tasks", headers=agent_view))
    assert not items(client.get(SHOP + "/finance/ledgers?task_id=" + task, headers=agent_view))
    assert task not in client.get(SHOP + "/finance/ledgers/export", headers=agent_view).text
    assert ok(client.get(SHOP + "/finance/overview", headers=agent_view))["net_points"] == "0.00"
    assert ok(client.get(SHOP + "/workspace", headers=agent_view))["period_net_points"] == "0.00"
    assert ok(client.get(task_path, headers=as_merchant(admin)))["net_points"] == "30.00"


def test_refund_simulation_defaults_to_demo_only_and_respects_override(client, login, idem, monkeypatch):
    shop, admin = map(login, ("coffee_direct", "admin"))
    task = items(client.get(SHOP + "/tasks", headers=shop))[0]
    path = SHOP + f"/tasks/{task['task_id']}/refund-simulate"

    def refund():
        return client.post(path, headers=idem(shop), json={"refund_points": "1.00"})

    monkeypatch.delenv("LAIKE_ALLOW_REFUND_SIMULATE", raising=False)
    monkeypatch.delenv("LAIKE_OFFLINE", raising=False)
    assert ok(refund())["net_points"] == "479.00"
    monkeypatch.setenv("DASHSCOPE_API_KEY", "placeholder-never-invoke")
    assert refund().json()["code"] == 10003
    monkeypatch.delenv("DASHSCOPE_API_KEY")
    ok(client.patch(ADMIN + "/apps/matrix", headers=admin,
                    json={"service_config": {"bailian_api_key": "placeholder-never-invoke"}}))
    assert refund().json()["code"] == 10003
    monkeypatch.setenv("LAIKE_ALLOW_REFUND_SIMULATE", "1")
    assert ok(refund())["net_points"] == "478.00"


def test_oem_key_only_disables_simulation_for_its_own_tasks(client, login, idem, monkeypatch):
    agent, shop, direct = map(login, ("agent_oem", "window_oem", "coffee_direct"))
    task_id = charge(pick(specs(client, agent), "video")["id"], 5)
    direct_id = items(client.get(SHOP + "/tasks", headers=direct))[0]["task_id"]
    ok(client.put(AGENT + "/oem/project-configs/matrix", headers=agent,
                  json={"service_source": "oem_own", "bailian_api_key": "offline-placeholder"}))
    monkeypatch.delenv("LAIKE_ALLOW_REFUND_SIMULATE", raising=False)
    monkeypatch.delenv("LAIKE_OFFLINE", raising=False)
    body = {"refund_points": "0.01"}
    path = SHOP + f"/tasks/{task_id}/refund-simulate"
    assert client.post(path, headers=idem(shop), json=body).json()["code"] == 10003
    direct_path = SHOP + f"/tasks/{direct_id}/refund-simulate"
    assert ok(client.post(direct_path, headers=idem(direct), json=body))["net_points"] == "479.99"
