"""Real consent lists and new-merchant NFC setup through the public API."""
import pytest

M = "/api/v1/merchant"
NFC = M + "/nfc"
CRM = M + "/crm/leads"


def data(response):
    assert response.status_code == 200, response.text
    return response.json()["data"]


def withdraw(client, headers, phone):
    lead = data(client.post(CRM, headers=headers, json={"name": "李女士", "source": "到店", "phone": phone}))
    data(client.post(f"{CRM}/{lead['id']}/opt-out", headers=headers))


@pytest.mark.parametrize("url,fields", [
    (M + "/map-leads/phone-packs", {"source_desc": "门店回访"}),
    (M + "/moments-ad/audiences", {"region": "太原"}),
])
def test_consent_filter_matches_numbers_and_tenant(client, login, url, fields):
    h, other = login("coffee_direct"), login("window_oem")
    a, b, c = "13833331111", "13833332222", "13833333333"
    withdraw(client, h, a)
    withdraw(client, h, "13833334444")
    withdraw(client, other, b)
    form = {"name": "活动会员", **fields}
    saved = data(client.post(url, headers=h, json={
        **form, "count": 999, "phones": [b, "+86" + a, c, a, b]}))
    assert saved["filtered_phones"] == [b, c]
    assert saved["count"] == 2 and saved["excluded_opt_out_count"] == 1
    assert saved in data(client.get(url, headers=h))
    assert saved not in data(client.get(url, headers=other))
    empty = data(client.post(url, headers=h, json={**form, "phones": []}))
    assert empty["filtered_phones"] == [] and empty["count"] == empty["excluded_opt_out_count"] == 0
    # Later withdrawals are applied only to lists including that number.
    withdraw(client, h, b)
    previous = next(item for item in data(client.get(url, headers=h)) if item["id"] == saved["id"])
    assert previous["filtered_phones"] == [c]
    assert previous["count"] == 1 and previous["excluded_opt_out_count"] == 2
    total = data(client.get(M + "/crm/overview", headers=h))["opt_out_count"]
    old = data(client.post(url, headers=h, json={**form, "count": 2}))
    assert old["count"] == 2 and old["excluded_opt_out_count"] == (0 if url.endswith("/audiences") else total)
    assert old in data(client.get(url, headers=h))


def test_new_shop_can_start_multi_prize_lottery(client, login):
    data(client.post("/api/v1/admin/merchants", headers=login("admin"), json={
        "username": "new_lottery", "password": "NewTest@987654", "name": "新店", "storage_limit_mb": 10,
        "authorized_app_codes": ["nfc"]}))
    h = login("new_lottery", "NewTest@987654")
    path = NFC + "/lotteries"
    assert data(client.get(path, headers=h))["items"] == []
    tag = data(client.post(NFC + "/tags", headers=h, json={"store_name": "新店", "tag_code": "FIRST-TAG"}))
    ids = [data(client.post(NFC + "/prizes", headers=h, json={
        "name": name, "stock": 1, "store_id": tag["store_id"]}))["id"] for name in ("咖啡", "蛋糕")]
    fields = {"title": "开业抽奖", "prize_ids": ids, "enabled": True, "win_rate_pct": 100}
    foreign = data(client.get(NFC + "/prizes", headers=login("coffee_direct")))["items"][0]["id"]
    assert client.post(path, headers=h, json={**fields, "prize_ids": [*ids, foreign]}).status_code == 404
    assert client.post(path, headers=h, json={**fields, "win_rate_pct": 101}).status_code == 422
    saved = data(client.post(path, headers=h, json=fields))
    assert all(saved[k] == v for k, v in fields.items())
    assert data(client.get(path, headers=h))["items"] == [saved]
    tap = "/api/v1/customer/nfc/FIRST-TAG"
    assert data(client.get(tap))["lotteries"] == [saved]
    wins = [data(client.post(tap + "/draw", json={
        "lottery_id": saved["id"], "customer_id": visitor})) for visitor in ("A", "B")]
    assert {win["prize_id"] for win in wins} == set(ids)
    assert all(win["won"] and win["remaining_stock"] == 0 for win in wins)
