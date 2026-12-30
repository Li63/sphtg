from datetime import timedelta
from decimal import Decimal

from app.core import Merchant, now, transaction


def data(response):
    assert response.status_code == 200 and response.json()["code"] == 0, response.text
    return response.json()["data"]


def test_admin_and_agent_reports_use_consumption_only(client, login, idem):
    admin, normal, oem = map(login, ("admin", "agent_normal", "agent_oem"))
    overview = data(client.get("/api/v1/admin/overview", headers=admin))
    assert overview["normal_agent_count"] == overview["oem_agent_count"] == 1
    assert overview["direct_merchant_count"] == overview["agent_merchant_count"] == 1
    assert overview["total_charged_points"] == "1440.00"
    assert overview["total_refunded_points"] == "960.00"
    assert overview["total_net_points"] == "480.00"
    assert len(overview["trend_7d"]) == 7 and len(overview["trend_30d"]) == 30
    assert overview["trend_7d"][-1]["net_points"] == "480.00"
    path = "/api/v1/agent/overview"
    empty = data(client.get(path, headers=normal))
    assert empty["credit_balance"] == "50000.00" and empty["remaining_merchants"] == 50
    assert empty["remaining_storage_mb"] == 50 * 1024
    with transaction() as db:
        window = db.get(Merchant, 2)
        window.expires_at = (now() + timedelta(days=5)).isoformat()
        allocated = window.storage_limit_mb
    body = {"reason": "演示客户余额提醒", "delta_points": "-8000.00"}
    data(client.post("/api/v1/admin/merchants/2/credits/adjust", headers=idem(admin), json=body))
    report = data(client.get(path, headers=oem))
    assert report["remaining_merchants"] == report["max_merchants"] - 1
    assert report["remaining_storage_mb"] == report["total_storage_mb"] - allocated
    for kind in ("expiring_soon_merchants", "low_credit_merchants"):
        assert [row["username"] for row in report[kind]] == ["window_oem"]
        assert not data(client.get(path, headers=normal))[kind]
    assert all(day["net_points"] == "0.00" for day in report["trend_30d"])
    assert data(client.get("/api/v1/admin/overview", headers=admin))["total_net_points"] == "480.00"


def test_workspace_filters_authorizations_assets_and_help(client, login):
    shop, other = map(login, ("coffee_direct", "window_oem"))
    base = "/api/v1/merchant"
    workspace = base + "/workspace"
    result = data(client.get(workspace, headers=shop))
    assert result["authorized_app_codes"] == [
        "matrix", "live", "store_qr", "nfc", "digital_human", "crm", "viral_clone", "moments_ad",
        "geo", "geo_city", "group_buy", "shop_review", "short_drama", "ecom_detail", "map_leads",
    ]
    assert result["credit_balance"] == "10000.00" and result["period_refunded_points"] == "960.00"
    assert result["trends"]["7d"] == result["trends"]["30d"][-7:]
    assert sum(Decimal(day["net_points"]) for day in result["trends"]["7d"]) == Decimal("480.00")
    assert len(result["onboarding_steps"]) == 4 and not result["onboarding_completed"]
    before = data(client.get(workspace, headers=other))["asset_counts"]
    data(client.post(base + "/assets/upload", headers=shop, files={"file": ("menu.png", b"png", "image/png")}))
    after = data(client.get(workspace, headers=shop, params={"keyword": "MATRIX"}))
    assert [row["app_code"] for row in after["authorized_apps"]] == ["matrix"]
    assert "service_config" not in after["authorized_apps"][0]
    assert after["asset_counts"]["image"] == result["asset_counts"]["image"] + 1
    assert after["storage_used_bytes"] == result["storage_used_bytes"] + 3
    assert after["storage_reserved_bytes"] == 0
    assert data(client.get(workspace, headers=other))["asset_counts"] == before
    for _ in range(2):
        assert data(client.post(workspace + "/onboarding/complete", headers=shop))["onboarding_completed"]
    assert not data(client.get(workspace, headers=other))["onboarding_completed"]
    articles = data(client.get(base + "/help/articles?module=matrix", headers=shop))["items"]
    assert articles and all(a["module"] == "matrix" and a["content"] for a in articles)
