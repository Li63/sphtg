"""Regression cases for historical agency access and explicit preview modes."""
from io import BytesIO
from uuid import uuid4

import pytest
from PIL import Image

API = "/api/v1"
MATRIX = API + "/merchant/matrix"


def data(response):
    assert response.status_code == 200 and response.json()["code"] == 0, response.text
    return response.json()["data"]


def post(client, headers, path, body):
    return data(client.post(MATRIX + path, json=body,
                            headers={**headers, "X-Idempotency-Key": uuid4().hex}))


def test_agent_may_see_only_its_own_turns_and_mashups_after_transfer(client, login):
    merchant, agent, admin = map(login, ("window_oem", "agent_normal", "admin"))
    mid = data(client.get(API + "/auth/me", headers=merchant))["merchant_id"]
    new_id = data(client.get(API + "/auth/me", headers=agent))["agent_id"]

    def generate(prompt, conversation_id=None):
        return post(client, merchant, "/generations", {
            "mode": "image", "model_code": "qwen-image-2.0", "resolution": "1K",
            "aspect_ratio": "1:1", "prompt": prompt, "conversation_id": conversation_id,
            "ref_asset_ids": [],
        })

    def cut(name, asset):
        return post(client, merchant, "/mashups", {
            "name": name, "aspect_ratio": "1:1", "output_count": 1,
            "clips": [{"media_type": "image", "asset_id": asset, "display_ms": 200, "order": 1}],
        })

    def impersonate(who):
        request = {"target_type": "merchant", "target_id": mid, "reason": "核查矩阵历史归属"}
        token = data(client.post(API + "/auth/impersonate", json=request, headers=who))["access_token"]
        return {"Authorization": "Bearer " + token}

    old = generate("旧代理私有会话")
    original = generate("旧代理原始标题")
    mixed_id = original["conversation_id"]
    old_cut = cut("旧代理成片", original["asset_id"])
    data(client.patch(API + f"/admin/merchants/{mid}", headers=admin,
                      json={"agent_id": new_id, "owner_type": "normal_agent"}))
    view = impersonate(agent)
    for path in ("/conversations", "/mashups"):
        assert data(client.get(MATRIX + path, headers=view))["total"] == 0
    hidden = client.get(MATRIX + f"/conversations/{old['conversation_id']}", headers=view)
    assert hidden.status_code == 404 and hidden.json()["code"] == 40004

    current = generate("新代理首轮", mixed_id)
    last = generate("新代理后续", mixed_id)
    new_cut = cut("新代理成片", last["asset_id"])
    listing = data(client.get(MATRIX + "/conversations?page_size=1", headers=view))
    assert listing["total"] == 1
    visible = data(client.get(MATRIX + f"/conversations/{mixed_id}", headers=view))
    for conversation in (listing["items"][0], visible):
        assert conversation["title"] == "新代理首轮"
        assert [g["task_id"] for g in conversation["generations"]] == [current["task_id"], last["task_id"]]
    assert listing["items"][0]["last_prompt"] == "新代理后续"
    mashups = data(client.get(MATRIX + "/mashups?page_size=1", headers=view))
    assert mashups["total"] == 1 and mashups["items"][0]["task_id"] == new_cut["task_id"]
    exposed = str((listing, visible, mashups))
    assert "旧代理" not in exposed
    for hidden_row in (old, original, old_cut):
        assert hidden_row["task_id"] not in exposed and hidden_row["url"].split("?")[0] not in exposed
    for privileged in (merchant, impersonate(admin)):
        full = data(client.get(MATRIX + f"/conversations/{mixed_id}", headers=privileged))
        assert full["title"] == "旧代理原始标题" and len(full["generations"]) == 3
        assert data(client.get(MATRIX + "/mashups", headers=privileged))["total"] == 2


def test_explicit_immediate_preview_matches_submission_and_preserves_plan_default(client, login):
    h = login("coffee_direct")
    accounts = []
    for platform in ("douyin", "kuaishou", "douyin"):
        qr = post(client, h, "/accounts/qr", {"platform": platform})
        accounts.append(post(client, h, "/accounts/bind-confirm", {"qr_id": qr["qr_id"]})["id"])
    group = post(client, h, "/publish-item-groups", {"name": "预览回归"})["id"]
    asset = data(client.post(API + "/merchant/assets/upload", headers=h,
                             files={"file": ("sample.mp4", b"sample", "video/mp4")}))["id"]
    for i in range(3):
        post(client, h, "/publish-items", {
            "group_id": group, "media_type": "video", "asset_ids": [asset],
            "platforms": ["douyin", "kuaishou"], "title": f"新品{i}",
        })
    form = dict(name="日发六条", schedule_type="daily", time_window_start="09:00",
                time_window_end="21:00", daily_target=6, total_target=18,
                account_select_mode="accounts", account_ids=accounts, item_group_id=group,
                allow_reuse=False)
    for body in (form, dict(form, publish_mode="plan")):
        schedule = post(client, h, "/publish/preview", body)
        assert len(schedule["matches"]) == 18 and schedule["missing_count"] == 15
        assert all(s["scheduled_at"] for s in schedule["matches"])
    immediate = dict(form, publish_mode="immediate")
    preview = post(client, h, "/publish/preview", immediate)
    assert preview["matched_count"] == len(accounts) and preview["missing_count"] == 0
    assert all(s["scheduled_at"] is None for s in preview["matches"])
    assert data(client.get(MATRIX + "/publish/records", headers=h))["total"] == 0
    batch = post(client, h, "/publish/immediate", immediate)
    assert [(r["account_id"], r["item_id"]) for r in batch["records"]] == [
        (s["account_id"], s["item_id"]) for s in preview["matches"]
    ]


@pytest.mark.parametrize("shop", ["coffee_direct", "window_oem"])
def test_transferred_asset_views_hide_old_outputs_and_only_their_references(client, login, shop):
    merchant, admin, agent = map(login, (shop, "admin", "agent_normal"))
    mid = data(client.get(API + "/auth/me", headers=merchant))["merchant_id"]
    aid = data(client.get(API + "/auth/me", headers=agent))["agent_id"]
    route = API + "/merchant/assets"
    png = BytesIO()
    Image.new("RGB", (64, 64), "green").save(png, format="PNG")
    original = data(client.post(route + "/upload", headers=merchant,
                                files={"file": ("packaging.png", png.getvalue(), "image/png")}))

    def create(label):
        image = post(client, merchant, "/generations", {
            "mode": "image", "model_code": "qwen-image-2.0", "resolution": "1K",
            "aspect_ratio": "1:1", "prompt": label, "ref_asset_ids": [original["id"]],
        })
        cut = post(client, merchant, "/mashups", {
            "name": label, "aspect_ratio": "1:1", "output_count": 1,
            "clips": [{"media_type": "image", "asset_id": original["id"], "display_ms": 100, "order": 1}],
        })
        return image, cut

    def as_shop(who):
        body = {"target_type": "merchant", "target_id": mid, "reason": "素材检查"}
        token = data(client.post(API + "/auth/impersonate", headers=who, json=body))["access_token"]
        return {"Authorization": "Bearer " + token}

    old = create("转交前")
    data(client.patch(API + f"/admin/merchants/{mid}", headers=admin,
                      json={"agent_id": aid, "owner_type": "normal_agent"}))
    new = create("转交后")
    restricted = as_shop(agent)
    old_ids = {r["asset_id"] for r in old}
    visible_ids = {original["id"], *(r["asset_id"] for r in new)}
    refs_url = route + f"/{original['id']}/references"
    for headers in (merchant, as_shop(admin), restricted):
        limited = headers is restricted
        assets = data(client.get(route + "?page_size=100", headers=headers))
        ids = {r["id"] for r in assets["items"]}
        logs = data(client.get(route + "/storage-logs?page_size=100", headers=headers))
        log_ids = {r["asset_id"] for r in logs["items"]}
        for seen in (ids, log_ids):
            assert visible_ids <= seen
            assert old_ids.intersection(seen) == (set() if limited else old_ids)
        refs = data(client.get(refs_url, headers=headers))
        expected = [new] if limited else [old, new]
        assert {(r["kind"], r["ref_id"]) for r in refs["items"]} == {
            (kind, str(row["id"])) for pair in expected for kind, row in zip(("generation", "mashup"), pair)
        }
        for row in old:
            assert client.get(route + f"/{row['asset_id']}/references", headers=headers).status_code == (
                404 if limited else 200
            )
            for url in (row["url"], row["url"].split("?")[0]):
                assert client.get(url, headers=headers).status_code == (404 if limited else 200)
        for row in (original, *new):
            assert client.get(row["url"], headers=headers).status_code == 200
    assert data(client.get(route + "?keyword=转交前", headers=restricted))["total"] == 0


def test_product_history_query_compiles_for_postgres():
    from sqlalchemy.dialects import postgresql
    from app.assets import previous_output_ids

    sql = str(previous_output_ids("postgresql", 23, 5).compile(dialect=postgresql.dialect()))
    assert "json_array_elements(tasks.outputs)" in sql and "json_each" not in sql
    assert "tasks.merchant_id =" in sql and "tasks.agent_id IS DISTINCT FROM" in sql
