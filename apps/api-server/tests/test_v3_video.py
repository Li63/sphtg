"""Confidential video templates use the common media, billing and publication pipeline."""
import pytest

from app import core, main, matrix_provider

VIDEO_ADMIN = "/api/v1/admin/templates"
VIDEO_MERCHANT = "/api/v1/merchant/creative/video_gen"
VIDEO_TASKS = "/api/v1/merchant/tasks"
VIDEO_SECRET = "仅内部可见的镜头切换指令"
VIDEO_TEMPLATE = {
    "app_code": "video_gen", "title": "春日茶座", "style": "慢镜头", "duration_sec": 5,
    "system_prompt": VIDEO_SECRET + " 在{store_name}拍摄{product_title}。",
    "variables_schema": [{"key": "store_name", "label": "门店", "required": True},
                         {"key": "product_title", "label": "套餐", "required": False}],
    "aspect_ratio": "16:9", "tags": ["咖啡", "探店"], "cover_url": "/cover.png",
    "model_code": "wan2.6-t2v",
}


def video_data(response):
    assert response.status_code == 200 and response.json()["code"] == 0, response.text
    return response.json()["data"]


def video_public(response):
    data = video_data(response)
    assert "system_prompt" not in response.text and VIDEO_SECRET not in response.text
    return data


def test_video_seeded_templates_private_repeatable(client, login):
    shop, admin = login("coffee_direct"), login("admin")
    url = VIDEO_ADMIN + "?app_code=video_gen"
    private = video_data(client.get(url, headers=admin))
    assert len({item["title"] for item in private}) >= 12
    assert private[0]["id"] > 48  # Existing demo template IDs stay stable on new installs.
    assert all(item["system_prompt"] and item["variables_schema"] for item in private)
    main.initialize()
    assert private == video_data(client.get(url, headers=admin))
    public = video_public(client.get(VIDEO_MERCHANT + "/templates", headers=shop))
    assert public == [{k: v for k, v in row.items() if k != "system_prompt"} for row in private]


@pytest.mark.parametrize("code", ["matrix", "shop_review", "group_buy"])
def test_video_any_supported_grant_allows_generation(client, login, code, monkeypatch):
    h = login("coffee_direct")
    with core.transaction() as db:
        db.get(core.Merchant, 1).grant([code])
    video_public(client.get(VIDEO_MERCHANT + "/templates", headers=h))
    monkeypatch.setattr(matrix_provider, "generate_media", lambda *args: b"test-video")
    result = video_public(client.post(VIDEO_MERCHANT + "/creations", headers=h,
                                      json={"mode": "free", "prompt": "门店开业", "title": "探店",
                                            "duration_sec": 1}))
    assert result["status"] == "completed"
    with core.transaction() as db:
        db.get(core.Merchant, 1).grant(["crm"])
    for path in ("/templates", "/creations"):
        assert client.get(VIDEO_MERCHANT + path, headers=h).status_code == 403


def test_video_batch_admin_round_trip_and_private_templates(client, login):
    admin, h = login("admin"), login("coffee_direct")
    batch = {"items": [VIDEO_TEMPLATE, dict(VIDEO_TEMPLATE, title="鲜花甜品", app_code="shop_review")]}
    assert client.post(VIDEO_ADMIN + "/batch-import", headers=h, json=batch).status_code == 403
    imported = video_data(client.post(VIDEO_ADMIN + "/batch-import", headers=admin, json=batch))
    assert imported["count"] == 2
    first = imported["items"][0]
    assert all(first[key] == value for key, value in VIDEO_TEMPLATE.items())
    changed = video_data(client.put(VIDEO_ADMIN + "/" + str(first["id"]), headers=admin,
                                    json={"system_prompt": VIDEO_SECRET + " {store_name}"}))
    assert changed["system_prompt"] == VIDEO_SECRET + " {store_name}"
    exported = video_data(client.get(VIDEO_ADMIN + "/batch-export?app_code=video_gen", headers=admin))
    assert {**VIDEO_TEMPLATE, "system_prompt": changed["system_prompt"]}.items() <= exported["items"][-1].items()
    assert "id" not in exported["items"][-1]
    assert client.get(VIDEO_ADMIN + "/batch-export", headers=h).status_code == 403
    for code in ("video_gen", "shop_review"):
        video_public(client.get(f"/api/v1/merchant/creative/{code}/templates", headers=h))


def test_video_import_is_atomic(client, login):
    admin = login("admin")
    body = {"items": [VIDEO_TEMPLATE, dict(VIDEO_TEMPLATE, duration_sec=0)]}
    before = video_data(client.get(VIDEO_ADMIN, headers=admin))
    assert client.post(VIDEO_ADMIN + "/batch-import", headers=admin, json=body).status_code == 400
    assert video_data(client.get(VIDEO_ADMIN, headers=admin)) == before


def test_video_safe_single_pass_rendering_and_private_history(client, login, idem, monkeypatch):
    admin, h = login("admin"), login("coffee_direct")
    row = video_data(client.post(VIDEO_ADMIN, headers=admin, json=VIDEO_TEMPLATE))
    body = {"mode": "template", "template_id": row["id"], "title": "探店",
            "variables": {"store_name": "拾光{product_title}", "product_title": "双人餐"},
            "prompt": "补拍甜品"}
    captured = []
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    monkeypatch.setenv("BAILIAN_API_KEY", "mock-provider-for-test")

    def capture(config, data, refs):
        captured.append(data)
        return b"test-video"

    monkeypatch.setattr(matrix_provider, "generate_media", capture)
    headers = idem(h)
    url = VIDEO_MERCHANT + "/creations"
    created = video_public(client.post(url, headers=headers, json=body))
    assert created == video_public(client.post(url, headers=headers, json=body))
    assert len(captured) == 1
    assert captured[0]["aspect_ratio"] == "16:9"
    assert captured[0]["model_code"] == "wan2.6-t2v"
    assert VIDEO_SECRET + " 在拾光{product_title}拍摄双人餐。" in captured[0]["prompt"]
    assert "补拍甜品" in captured[0]["prompt"]
    assert video_public(client.get(url, headers=h)) == [created]
    assert video_public(client.get(url, headers=login("window_oem"))) == []
    task = video_public(client.get(VIDEO_TASKS + "/" + created["task_id"], headers=h))
    assert task["app_code"] == "video_gen" and task["quantity"] == 5
    assert task["outputs"][0]["asset_id"] == created["asset_id"]
    assert task["charged_points"] == created["charged_points"] and len(task["ledgers"]) == 1


def test_video_required_variables_and_free_prompt_before_charge(client, login):
    h, admin = login("coffee_direct"), login("admin")
    tpl = video_data(client.post(VIDEO_ADMIN, headers=admin, json=VIDEO_TEMPLATE))
    for invalid in ({"mode": "free"}, {"mode": "template", "template_id": tpl["id"], "variables": {}},
                    {"mode": "template", "template_id": tpl["id"], "variables": {"store_name": "  "}}):
        response = client.post(VIDEO_MERCHANT + "/creations", headers=h, json={"title": "活动", **invalid})
        assert response.status_code == 400 and VIDEO_SECRET not in response.text
    assert video_public(client.get(VIDEO_TASKS + "?app_code=video_gen", headers=h))["total"] == 0


def test_video_offline_mp4_and_group_buy_publish(client, login, idem, monkeypatch):
    admin, h = login("admin"), login("coffee_direct")
    tpl = video_data(client.post(VIDEO_ADMIN, headers=admin, json=VIDEO_TEMPLATE))
    body = {"mode": "template", "template_id": tpl["id"], "title": "套餐", "duration_sec": 1,
            "variables": {"store_name": "花园咖啡"}, "aspect_ratio": "1:1"}
    original = matrix_provider.mock_art

    def verify_public_caption(data, refs):
        assert VIDEO_SECRET not in data["prompt"] and "花园咖啡" in data["prompt"]
        return original(data, refs)

    monkeypatch.setattr(matrix_provider, "mock_art", verify_public_caption)
    created = video_public(client.post(VIDEO_MERCHANT + "/creations", headers=idem(h), json=body))
    assert created["aspect_ratio"] == "1:1" and created["status"] == "completed"
    assert client.get(created["result_url"]).content[4:8] == b"ftyp"
    group = "/api/v1/merchant/group-buy"
    poi = video_data(client.get(group + "/pois", headers=h))["items"][0]
    published = video_data(client.post(group + "/publish-tasks", headers=idem(h),
                                       json={"poi_id": poi["id"], "asset_id": created["asset_id"]}))
    assert published["asset_id"] == created["asset_id"]


def test_video_private_provider_failure_is_sanitized_and_refunded(client, login, idem, monkeypatch):
    shop = login("coffee_direct")
    admin = login("admin")
    row = video_data(client.post(VIDEO_ADMIN, headers=admin, json=VIDEO_TEMPLATE))
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    monkeypatch.setenv("BAILIAN_API_KEY", "mock-only-provider")
    calls = []

    def fail_provider(config, data, refs):
        calls.append(data["prompt"])
        raise RuntimeError(data["prompt"])

    monkeypatch.setattr(matrix_provider, "generate_media", fail_provider)
    payload = {"mode": "template", "template_id": row["id"], "title": "到店",
               "variables": {"store_name": "门店"}}
    headers = idem(shop)
    for _ in range(2):
        response = client.post(VIDEO_MERCHANT + "/creations", json=payload, headers=headers)
        assert response.status_code == 400 and VIDEO_SECRET not in response.text
        task_id = response.json()["data"]["task_id"]
    assert len(calls) == 1 and VIDEO_SECRET in calls[0]
    task = video_public(client.get(VIDEO_TASKS + "/" + task_id, headers=shop))
    assert task["status"] == "failed" and task["net_points"] == "0.00"
    assert [row["scene"] for row in task["ledgers"]] == ["charge", "refund"]
    assert video_public(client.get(VIDEO_MERCHANT + "/creations", headers=shop))[0]["status"] == "failed"


def test_video_missing_price_and_unsafe_template_metadata_rejected(client, login):
    admin, h = login("admin"), login("coffee_direct")
    for variables in ([{"key": "object.__class__"}], [{"key": "system_prompt"}],
                      [{"key": "name", "system_prompt": VIDEO_SECRET}], [{"key": "name"}] * 2):
        invalid = dict(VIDEO_TEMPLATE, variables_schema=variables)
        assert client.post(VIDEO_ADMIN, headers=admin, json=invalid).status_code == 400
    row = video_data(client.post(VIDEO_ADMIN, headers=admin, json=dict(VIDEO_TEMPLATE, model_code="unpriced")))
    payload = {"title": "门店", "template_id": row["id"], "mode": "template", "variables": {"store_name": "店"}}
    response = client.post(VIDEO_MERCHANT + "/creations", headers=h, json=payload)
    assert response.json()["code"] == 20005 and VIDEO_SECRET not in response.text
    assert video_public(client.get(VIDEO_TASKS + "?app_code=video_gen", headers=h))["total"] == 0
