"""Cross-app integration of private media, pricing, error compensation and POI dispatch."""
from io import BytesIO

from PIL import Image
from sqlalchemy import func, select

from app import core, matrix_media
from app.billing_models import MerchantLedger, Spec, Task
from app.commerce import CashEntry
from app.group_buy_content import Miniapp

M = "/api/v1/merchant"
GB = M + "/group-buy"
COMPOSE = GB + "/videos/compose"


def ok(response):
    assert response.status_code == 200 and response.json()["code"] == 0, response.text
    return response.json()["data"]


def upload(client, h):
    image = BytesIO()
    Image.new("RGB", (64, 64), "#aa5522").save(image, format="PNG")
    return ok(client.post(M + "/assets/upload", headers=h, files={"file": ("menu.png", image.getvalue(),
                                                                            "image/png")}))["id"]


def test_compose_validates_middle_and_tenant_before_charging(client, login, idem):
    h, other = login("coffee_direct"), login("window_oem")
    foreign = upload(client, other)
    local = upload(client, h)
    for form in ({}, {"middle_asset_ids": []}, {"intro_asset_id": local}, {"middle_asset_ids": [True]}):
        assert client.post(COMPOSE, headers=idem(h), json=form).json()["code"] == 40001
    for part in ("intro_asset_id", "outro_asset_id", "middle_asset_ids"):
        form = {"middle_asset_ids": [local], part: [foreign] if part == "middle_asset_ids" else foreign}
        assert client.post(COMPOSE, headers=idem(h), json=form).status_code == 404
    with core.transaction() as db:
        db.scalar(select(Spec).filter_by(service_type="video_compose")).status = "unpriced"
    assert client.post(COMPOSE, headers=idem(h), json={"middle_asset_ids": [local]}).json()["code"] == 20005
    assert ok(client.get(COMPOSE, headers=h))["total"] == 0
    with core.transaction() as db:
        assert db.get(core.Merchant, 1).credit_balance == 10000


def test_ffmpeg_composition_and_poi_publish_are_separate_from_matrix(client, login, idem):
    h, other = login("coffee_direct"), login("window_oem")
    content = ok(client.post(GB + "/copywritings", headers=h, json={"title": "春季款", "content": "新品双人餐"}))
    asset_id = upload(client, h)
    form = {"middle_asset_ids": [asset_id], "copywriting_id": content["id"], "aspect_ratio": "1:1"}
    headers = idem(h)
    row = ok(client.post(COMPOSE, headers=headers, json=form))
    assert row["status"] == "completed" and row["provider"] == "ffmpeg"
    assert row["charged_points"] == "10.00" and row["placeholder_clip_orders"] == []
    assert ok(client.post(COMPOSE, headers=headers, json=form))["task_id"] == row["task_id"]
    assert client.post(COMPOSE, headers=headers, json={**form, "name": "changed"}).status_code == 409
    assert b"ftyp" in client.get(row["result_url"]).content[:64]
    assert ok(client.get(COMPOSE, headers=h))["items"][0]["id"] == row["id"]
    assert ok(client.get(COMPOSE, headers=other))["total"] == 0
    task = ok(client.get(M + "/tasks/" + row["task_id"], headers=h))
    assert task["net_points"] == "10.00" and task["app_code"] == "group_buy"
    assert len(task["ledgers"]) == 1 and task["service_type"] == "video_compose"
    assert ok(client.get(M + "/matrix/mashups", headers=h))["total"] == 0
    poi = ok(client.get(GB + "/pois", headers=h))["items"][0]
    foreign = ok(client.get(GB + "/pois", headers=other))["items"][0]
    payload = {"poi_id": poi["id"], "video_id": row["id"], "copywriting_id": content["id"]}
    assert client.post(GB + "/publish-tasks", headers=idem(h), json={**payload, "poi_id": foreign["id"]}).status_code == 404
    publish_headers = idem(h)
    for _ in range(2):
        result = ok(client.post(GB + "/publish-tasks", headers=publish_headers, json=payload))
        assert result["provider"] == "mock" and result["content"] == content["content"]
    assert ok(client.get(GB + "/publish-tasks", headers=h))["total"] == 1
    assert ok(client.get(M + "/matrix/publish/records", headers=h))["total"] == 0
    with core.transaction() as db:
        assert db.get(core.Merchant, 1).credit_balance == 9990
        assert not db.scalar(select(CashEntry).filter_by(reference=task["task_id"]))


def test_batch_composition_charges_once_per_output_and_cleans_partial_results(client, login, idem, monkeypatch):
    h = login("coffee_direct")
    ids = [upload(client, h), upload(client, h)]
    payload = {"task_name": "团购套餐推广短片", "middle_asset_ids": ids, "quantity": 2, "scripts": ["今日套餐"]}
    batches = []

    def render(clips, *args):
        batches.append([clip.path for clip in clips])
        if len(batches) == 4:
            raise RuntimeError("second output failed")
        return b"mock output"

    monkeypatch.setattr(matrix_media, "render", render)
    headers = idem(h)
    for _ in range(2):
        result = ok(client.post(COMPOSE, headers=headers, json=payload))
        assert result["charged_points"] == "20.00" and len(result["outputs"]) == 2
        assert result["task_name"] == payload["task_name"] and result["scripts"] == payload["scripts"]
    assert len(batches) == 2 and batches[0] == batches[1][::-1]
    before = set(core.MEDIA.rglob("*.mp4"))
    response = client.post(COMPOSE, headers=idem(h), json=payload)
    assert response.status_code == 400
    assert set(core.MEDIA.rglob("*.mp4")) == before
    with core.transaction() as db:
        assert db.get(core.Merchant, 1).credit_balance == 9980
        failed = db.scalar(select(Task).filter_by(app_code="group_buy", status="failed"))
        assert failed.refunded_points == failed.charged_points == 20 and not failed.outputs


def test_failed_render_rolls_back_points_exactly_once(client, login, idem, monkeypatch):
    h = login("coffee_direct")
    payload = {"middle_asset_ids": [upload(client, h)]}
    headers = idem(h)

    def reject(*_):
        raise RuntimeError("provider sensitive detail")

    monkeypatch.setattr(matrix_media, "render", reject)
    for _ in range(2):
        response = client.post(COMPOSE, headers=headers, json=payload)
        assert response.status_code == 400 and "sensitive" not in response.text
    with core.transaction() as db:
        task = db.scalar(select(Task).filter_by(app_code="group_buy"))
        assert task.status == "failed" and task.charged_points == task.refunded_points == 10
        assert db.get(core.Merchant, 1).credit_balance == 10000
        assert db.scalar(select(func.count()).select_from(MerchantLedger).filter_by(task_id=task.task_id)) == 2


def test_miniapp_nested_secrets_survive_redacted_roundtrips(client, login):
    h, other = login("coffee_direct"), login("window_oem")
    url = GB + "/miniapp-config"
    form = {"app_id": "wx-demo", "app_secret": "private1", "api_config": {"apiV3Key": "private2",
            "mchKey": "private3", "providers": [{"access_token": "private4"}]}}
    result = ok(client.put(url, headers=h, json=form))
    assert "private" not in str(result)
    assert "wx-demo" not in client.get(url, headers=other).text
    assert "private" not in client.get(url, headers=h).text
    ok(client.put(url, headers=h, json={**result, "page_path": "/home"}))
    with core.transaction() as db:
        saved = db.get(Miniapp, 1).config
        assert saved["api_config"] == form["api_config"] and saved["app_secret"] == "private1"
        assert saved["page_path"] == "/home"
