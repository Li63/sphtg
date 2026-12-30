"""Regression coverage for staff grants and nested channel credentials."""
import pytest
from sqlalchemy.orm import Session

from app import core, group_buy_content, map_leads, store_qr

M = "/api/v1/merchant"
STAFF = M + "/settings/staff"
GB = M + "/group-buy"
ADS = M + "/moments-ad/ads"
ME = "/api/v1/auth/me"


def data(response):
    assert response.status_code == 200, response.text
    return response.json()["data"]


def denied(response):
    assert (response.status_code, response.json()["code"]) == (403, 10003), response.text


@pytest.mark.parametrize("url,model", [
    (GB + "/miniapp-config", group_buy_content.Miniapp),
    (M + "/store-qr/channel-config", store_qr.Channel),
    (M + "/map-leads/miniapp", map_leads.Miniapp),
])
def test_nested_credentials_round_trip(client, login, url, model):
    h = login("coffee_direct")
    secrets = {"AUTHORIZATION": "Bearer confidential-1234", "PrivateData": "abcd", "appSECRET": "ab",
               "password": "password-6789", "keyId": "k-5678", "credentialJson": "private-json",
               "someToken": "header-abcd"}
    obj = {"providers": [[{"headers": secrets, "label": "微信"}]]}
    masked = data(client.put(url, headers=h, json=obj))
    assert data(client.get(url, headers=h)) == masked
    entry = masked["providers"][0][0]
    assert entry["label"] == "微信"
    assert entry["headers"] == {k: "****" + (v[-4:] if len(v) > 4 else "") for k, v in secrets.items()}
    entry["headers"].update(PrivateData="", password=None, keyId="prefix****1234", appSECRET="  ")
    entry["label"] = "更新"
    data(client.put(url, headers=h, json=masked))
    with Session(core.engine) as db:
        assert db.get(model, 1).config["providers"] == [[{"headers": secrets, "label": "更新"}]]


def new_staff(client, owner, permissions, **kwargs):
    staff = data(client.post(STAFF, headers=owner, json={"name": "林店员", "permissions": permissions, **kwargs}))
    url = f"{STAFF}/{staff['id']}"
    token = data(client.post(url + "/token", headers=owner))
    assert token["user"]["staff_id"] == staff["id"] and token["user"]["id"] == staff["user_id"]
    return url, {"Authorization": "Bearer " + token["access_token"]}


def test_revoke_staff_account_immediately(client, login):
    owner = login("coffee_direct")
    url, employee = new_staff(client, owner, ["view"])
    profile = data(client.get(ME, headers=employee))
    assert profile["merchant_id"] == 1 and profile["role"] == "merchant"
    denied(client.post(url + "/token", headers=employee))
    denied(client.put(url, headers=employee, json={"permissions": ["approve"]}))
    assert client.post(url + "/token", headers=login("window_oem")).status_code == 404
    with Session(core.engine) as db:
        version = db.get(core.User, profile["id"]).version
    data(client.delete(url, headers=owner))
    for path in (ME, GB + "/overview"):
        response = client.get(path, headers=employee)
        assert (response.status_code, response.json()["code"]) == (401, 10001)
    with Session(core.engine) as db:
        user = db.get(core.User, profile["id"])
        assert not user.enabled and user.version == version + 1
    assert client.post(url + "/token", headers=owner).status_code == 404


@pytest.mark.parametrize("action,status", [("approve", "approved"), ("reject", "rejected")])
def test_ad_review_requires_current_approval_grant(client, login, action, status):
    owner = login("coffee_direct")
    url, staff = new_staff(client, owner, ["view", "verify"])
    pending = next(ad for ad in data(client.get(ADS, headers=owner)) if ad["status"] == "pending_approval")
    path = f"{ADS}/{pending['id']}/{action}"
    denied(client.post(path, headers=staff))
    data(client.put(url, headers=owner, json={"permissions": ["approve"]}))
    assert data(client.post(path, headers=staff))["status"] == status
    data(client.put(url, headers=owner, json={"enabled": False}))
    assert client.get(ME, headers=staff).status_code == 401
    denied(client.post(url + "/token", headers=owner))
    data(client.put(url, headers=owner, json={"enabled": True}))
    assert client.get(ME, headers=staff).status_code == 401


@pytest.mark.parametrize("kind", ["booking", "voucher"])
def test_verify_requires_permission_and_store_and_valid_verifier(client, login, kind):
    owner = login("coffee_direct")
    page = data(client.get("/api/v1/customer/group-buy/store/1"))
    main, branch = page["stores"]
    url, staff = new_staff(client, owner, ["view"], store_scope=main["name"])
    if kind == "booking":
        form = page["booking_forms"][0]
        booking = data(client.post("/api/v1/customer/group-buy/bookings", json={
            "form_id": form["id"], "booking_date": form["available_dates"][0], "slot": "10:00",
            "name": "陈女士", "phone": "13911112222", "store_id": main["id"]}))
        code = booking["booking_code"]
    else:
        code = "V-COFFEE-001"
    body = {kind + "_code": code, "store_id": main["id"]}
    path = GB + "/verify/" + kind
    denied(client.post(path, headers=staff, json=body))
    data(client.put(url, headers=owner, json={"permissions": ["verify"], "store_scope": branch["name"]}))
    denied(client.post(path, headers=staff, json={**body, "verifier_name": "前台"}))
    data(client.put(url, headers=owner, json={"store_scope": str(main["id"])}))
    for name, enabled, store_id in (("未启用", False, main["id"]), ("分店员工", True, branch["id"])):
        data(client.post(GB + "/verifiers", headers=owner, json={
            "employee_name": name, "enabled": enabled, "store_ids": [store_id]}))
        denied(client.post(path, headers=staff, json={**body, "verifier_name": name}))
    denied(client.post(path, headers=staff, json={**body, "verifier_name": "名单外"}))
    assert data(client.post(path, headers=staff, json=body))["verifier_name"] == "林店员"


def test_numeric_store_name_cannot_impersonate_authorized_id(client, login):
    owner = login("coffee_direct")
    main = data(client.get("/api/v1/customer/group-buy/store/1"))["stores"][0]
    other = data(client.post(GB + "/stores", headers=owner, json={"name": str(main["id"])}))
    _, employee = new_staff(client, owner, ["verify"], store_scope=str(main["id"]))
    denied(client.post(GB + "/verify/voucher", headers=employee, json={
        "store_id": other["id"], "voucher_code": "V-COFFEE-001"}))
