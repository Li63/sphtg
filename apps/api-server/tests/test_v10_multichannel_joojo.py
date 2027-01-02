"""v10 contracts. All upstream calls use MockTransport and synthetic credentials."""
import json
from io import BytesIO

import httpx
import pytest
from PIL import Image

from app import ai_http, ai_inference, ai_providers, core

ADMIN = "/api/v1/admin/ai-channels"
CREATIVE = "/api/v1/merchant/creative"


def data(response):
    assert response.status_code == 200, response.text
    assert response.json()["code"] == 0, response.text
    return response.json()["data"]


def channel(capability="video_gen", **changes):
    return dict({"capability": capability, "name": "Joojo 测试通道", "provider_type": "joojo",
                "api_key": "synthetic-v10-key", "default_model": "test-model",
                "models_json": [{"id": "test-model", "label": "测试模型", "enabled": True,
                              "ratios": ["9:16", "1:1"], "resolutions": ["720p"],
                              "durations": [5, 10] if capability == "video_gen" else []}]},
                **changes)


def mock_http(monkeypatch, handler):
    monkeypatch.setattr(ai_http, "client", lambda timeout: httpx.Client(transport=httpx.MockTransport(handler)))
    monkeypatch.setattr(ai_inference.time, "sleep", lambda _: None)


def test_channels_crud_mask_default_and_access(client, login):
    admin, shop = login("admin"), login("coffee_direct")
    row = data(client.post(ADMIN, headers=admin, json=channel(is_default=True)))
    assert row["has_api_key"] and row["api_key_masked"].startswith("****")
    assert "api_key" not in row and row["base_url"] == "https://xbf.joojo.cn/v1"
    other = data(client.post(ADMIN, headers=admin, json=channel(is_default=True)))
    rows = data(client.get(ADMIN, headers=admin, params={"capability": "video_gen"}))
    assert [r["id"] for r in rows if r["is_default"]] == [other["id"]]
    saved = data(client.put(f"{ADMIN}/{row['id']}", headers=admin, json={"name": "更名", "api_key": "", "enabled": False}))
    assert saved["name"] == "更名" and saved["has_api_key"] and not saved["enabled"]
    assert client.get(ADMIN, headers=shop).status_code == 403
    data(client.delete(f"{ADMIN}/{row['id']}", headers=admin))
    assert len(data(client.get(ADMIN, headers=admin))) == 1


def test_sync_preserves_disabled_models_and_filters_capability(client, login, monkeypatch):
    admin = login("admin")
    row = data(client.post(ADMIN, headers=admin, json=channel()))
    data(client.put(f"{ADMIN}/{row['id']}", headers=admin, json={"models_json": [{"id": "test-model", "label": "已下架", "enabled": False}]}))
    def handler(request):
        assert request.method == "GET" and request.url.path == "/v1/models"
        assert request.headers["authorization"] == "Bearer synthetic-v10-key"
        return httpx.Response(200, json={"data": [
            {"id": "test-model", "capabilities": {"durations": [5, 10], "promptMax": 2000, "refImages": 2}},
            {"id": "new-video", "capabilities": {"durations": [8]}},
            {"id": "image", "capabilities": {}},
            {"id": "unavailable", "available": False, "capabilities": {"durations": [5]}}]})
    mock_http(monkeypatch, handler)
    synced = data(client.post(f"{ADMIN}/{row['id']}/sync-models", headers=admin))
    assert {m["id"] for m in synced["models_json"]} == {"test-model", "new-video"}
    assert not synced["models_json"][0]["enabled"]
    assert synced["models_json"][0]["prompt_max"] == 2000
    assert data(client.post(f"{ADMIN}/{row['id']}/test", headers=admin))["ok"]


def config(**changes):
    return {"provider_type": "joojo", "base_url": "https://xbf.joojo.cn/v1", "api_key": "synthetic-v10-key",
            "extra_headers": {}, "default_model": "test-model", "model_spec": {"durations": [5, 10]}, **changes}


def test_joojo_image_upload_poll_and_result_without_credentials(monkeypatch, tmp_path):
    output = BytesIO()
    Image.new("RGB", (8, 8)).save(output, "PNG")
    picture = tmp_path / "ref.png"
    picture.write_bytes(output.getvalue())
    states = iter([{"status": "submitting"}, {"status": "running"}, {"status": "downloading"},
                   {"status": "succeeded", "delivery_status": "saving"},
                   {"status": "succeeded", "delivery_status": "ready", "result_url": "https://cdn.example.test/image.png"}])
    def handler(request):
        if request.url.host == "cdn.example.test":
            assert "authorization" not in request.headers
            return httpx.Response(200, content=output.getvalue())
        assert request.headers["authorization"] == "Bearer synthetic-v10-key"
        if request.url.path.endswith("/files"):
            assert b'name="file"' in request.content
            return httpx.Response(201, json={"id": "file-one"})
        if request.method == "POST":
            assert request.url.path == "/v1/images/generations"
            assert request.headers["Idempotency-Key"]
            assert json.loads(request.content) == {"model": "test-model", "prompt": "杯子", "aspect_ratio": "1:1", "image_file_ids": ["file-one"]}
            return httpx.Response(202, json={"task_id": "task-one", "status": "queued"})
        return httpx.Response(200, json=next(states))
    mock_http(monkeypatch, handler)
    assert ai_inference.generate_image(config(reference_paths=[picture]), "杯子") == output.getvalue()


@pytest.mark.parametrize("delivery", ["ready", "refreshable", "", None])
def test_joojo_video_content_redirect_strips_headers(monkeypatch, delivery):
    calls = []
    def handler(request):
        calls.append(request)
        if request.method == "POST":
            body = json.loads(request.content)
            assert body["resolution"] == "720p" and body["duration"] == 10
            return httpx.Response(202, json={"id": "task-one", "status": "queued"})
        if request.url.path == "/v1/tasks/task-one":
            return httpx.Response(200, json={"status": "succeeded", "delivery_status": delivery})
        if request.url.path.endswith("/content"):
            assert request.headers["authorization"]
            return httpx.Response(302, headers={"Location": "https://cdn.example.test/movie.mp4"})
        assert "authorization" not in request.headers and "x-api-secret" not in request.headers
        return httpx.Response(200, content=b"mock-mp4")
    mock_http(monkeypatch, handler)
    result = ai_inference._video_content(config(extra_headers={"X-API-Secret": "synthetic-header"}),
                                        {"prompt": "杯子", "duration_sec": 10, "resolution": "720P", "aspect_ratio": "9:16"})
    assert result == b"mock-mp4" and len(calls) == 4


@pytest.mark.parametrize("state", ["failed", "cancelled"])
def test_joojo_failure_raises(monkeypatch, state):
    mock_http(monkeypatch, lambda _: httpx.Response(200, json={"id": "task-one", "status": state}))
    with pytest.raises(ValueError):
        ai_inference.generate_image(config(), "杯子")


def test_public_multichannel_catalog(client, login):
    admin, shop = login("admin"), login("coffee_direct")
    for capability in ("video_gen", "image_gen"):
        row = data(client.post(ADMIN, headers=admin, json=channel(capability, is_default=True)))
        response = client.get(CREATIVE + ("/video-models" if capability == "video_gen" else "/image-models"), headers=shop)
        catalog = data(response)
        selected = next(m for m in catalog["models"] if m["channel_id"] == row["id"])
        assert selected["default"] and selected["provider_type"] == "joojo"
        assert not any(secret in response.text for secret in ("synthetic-v10", "xbf.joojo.cn", "api_key", "base_url"))


@pytest.mark.parametrize("source,expected", [("59元", "五十九元"), ("68.5元", "六十八点五元"), ("100%", "百分之百"), ("2人", "两人"), ("2.2人", "二点二人")])
def test_spoken_numbers(source, expected):
    from app.creative_catalog import preprocess_spoken_text
    assert preprocess_spoken_text(source) == expected


def test_channel_changed_origin_drops_saved_credentials(client, login):
    from app.ai_channels import AIProviderChannel
    admin = login("admin")
    row = data(client.post(ADMIN, headers=admin, json=channel(extra_headers={"X-Secret": "synthetic-header"})))
    data(client.put(f"{ADMIN}/{row['id']}", headers=admin, json={"base_url": "https://new.example.test/v1"}))
    with core.transaction() as db:
        saved = db.get(AIProviderChannel, row["id"])
        assert saved.api_key == "" and saved.extra_headers == {}


def test_channels_initialize_is_additive_and_model_validation(client, login):
    from app.ai_channels import AIProviderChannel
    admin = login("admin")
    row = data(client.post(ADMIN, headers=admin, json=channel()))
    with core.transaction() as db:
        ai_providers.initialize(db)
        ai_providers.initialize(db)
        assert db.get(AIProviderChannel, row["id"]).name == row["name"]
        assert db.get(ai_providers.AIProviderConfig, "video_gen") is not None
    for models in ([{"id": "a"}, {"id": "a"}], [{"id": "x", "durations": [-1]}]):
        response = client.put(f"{ADMIN}/{row['id']}", headers=admin, json={"models_json": models})
        assert response.status_code == 400


@pytest.mark.parametrize("app,capability", [("video_gen", "video_gen"), ("product_image", "image_gen")])
def test_creation_routes_same_model_to_selected_channel(client, login, monkeypatch, app, capability):
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    admin, shop = login("admin"), login("coffee_direct")
    first = data(client.post(ADMIN, headers=admin, json=channel(capability, is_default=True)))
    second = data(client.post(ADMIN, headers=admin, json=channel(capability, name="第二通道", api_key="synthetic-second-key")))
    received = []
    def generate(options, brief):
        received.append((options["channel_id"], options["default_model"], options["api_key"]))
        if capability == "video_gen":
            return b"\x00\x00\x00\x18ftypmp42test"
        image = BytesIO()
        Image.new("RGB", (16, 16)).save(image, "PNG")
        return image.getvalue()
    monkeypatch.setattr(ai_inference, "generate_video" if capability == "video_gen" else "generate_image", generate)
    base = {"mode": "free", "title": "跨通道作品", "prompt": "展示杯子", "duration_sec": 5, "aspect_ratio": "1:1"}
    for row in (first, second):
        created = data(client.post(f"{CREATIVE}/{app}/creations", headers=shop,
                                   json={**base, "channel_id": row["id"], "model_code": "test-model"}))
        assert created["status"] == "completed" and created["model_code"] == "test-model"
    assert received == [(first["id"], "test-model", "synthetic-v10-key"), (second["id"], "test-model", "synthetic-second-key")]
    for changes in ({"models_json": []}, {"enabled": False}):
        data(client.put(f"{ADMIN}/{second['id']}", headers=admin, json=changes))
        response = client.post(f"{CREATIVE}/{app}/creations", headers=shop, json={**base, "channel_id": second["id"], "model_code": "test-model"})
        assert response.status_code == 400
    assert len(received) == 2


@pytest.mark.parametrize("state", ["failed", "cancelled"])
@pytest.mark.parametrize("fallback", [False, True])
def test_failed_joojo_job_refunds_once(client, login, monkeypatch, idem, state, fallback):
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    admin, shop = login("admin"), login("coffee_direct")
    row = data(client.post(ADMIN, headers=admin, json=channel("image_gen", fallback_to_local_demo=fallback)))
    mock_http(monkeypatch, lambda request: httpx.Response(200, json={"task_id": "failed-job", "status": state}))
    headers = idem(shop)
    payload = {"mode": "free", "title": "退款测试", "prompt": "杯子", "channel_id": row["id"], "model_code": "test-model"}
    response = client.post(CREATIVE + "/product_image/creations", headers=headers, json=payload)
    assert response.status_code == 400
    task_id = response.json()["data"]["task_id"]
    client.post(CREATIVE + "/product_image/creations", headers=headers, json=payload)
    task = data(client.get(f"/api/v1/merchant/tasks/{task_id}", headers=shop))
    assert task["status"] == "failed" and task["refund_status"] == "full"
    assert task["net_points"] == "0.00" and [r["scene"] for r in task["ledgers"]] == ["charge", "refund"]


def test_joojo_segments_use_model_max_and_trim(monkeypatch):
    from app import matrix_media
    requests, joins = [], []
    def handler(request):
        if request.method == "POST":
            requests.append(json.loads(request.content))
            return httpx.Response(200, json={"id": "part", "status": "succeeded", "result_url": "https://cdn.example.test/part.mp4"})
        return httpx.Response(200, content=b"part")
    mock_http(monkeypatch, handler)
    monkeypatch.setattr(matrix_media, "join_generated_videos", lambda parts, seconds: joins.append((parts, seconds)) or b"joined")
    assert ai_inference._video_content(config(), {"prompt": "展示", "duration_sec": 23, "aspect_ratio": "1:1"}) == b"joined"
    assert [r["duration"] for r in requests] == [10, 10, 5]
    assert joins == [([b"part"] * 3, 23)]


def test_joojo_download_checks_each_redirect(monkeypatch):
    checked = []
    original = ai_http.check_url
    def check(url, **kwargs):
        checked.append(url)
        return original(url, **kwargs)
    monkeypatch.setattr(ai_http, "check_url", check)
    def handler(request):
        if request.url.path.endswith("/content"):
            return httpx.Response(302, headers={"Location": "https://cdn.example.test/first"})
        assert "authorization" not in request.headers
        if request.url.path == "/first":
            return httpx.Response(302, headers={"Location": "/second"})
        return httpx.Response(200, content=b"image")
    with httpx.Client(transport=httpx.MockTransport(handler)) as client:
        assert ai_inference._joojo_download(client, config(), "task", {}, 100) == b"image"
    assert "https://cdn.example.test/first" in checked and "https://cdn.example.test/second" in checked


def test_spoken_long_clauses_and_template_only_normalize_speech():
    from types import SimpleNamespace
    from app.creative_catalog import render_prompt, preprocess_spoken_text
    from app.creative_speech import commercial_video_prompt
    prompt, caption = render_prompt({"selling": "59元"}, SimpleNamespace(
        app_code="video_gen", variables_schema=[], system_prompt='0–5 秒：推进镜头。店主说：“{selling}”'))
    assert "0–5 秒" in prompt and "五十九元" in prompt and caption == "59元"
    directions = commercial_video_prompt(prompt)
    assert "标准普通话、咬字清晰、语速舒缓自然" in directions and "保持画面纯净无字" in directions
    text = preprocess_spoken_text("新鲜现磨咖啡搭配当天制作甜点适合周末和朋友一起享用")
    assert all(6 <= len(clause) <= 12 for clause in text.split("，"))
    assert preprocess_spoken_text("110元") == "一百一十元"


def test_image_sync_and_probe_are_read_only_and_free(client, login, monkeypatch):
    from sqlalchemy import func, select
    from app.billing_models import Task
    admin = login("admin")
    row = data(client.post(ADMIN, headers=admin, json=channel("image_gen")))
    calls = []
    def handler(request):
        calls.append(request.method)
        return httpx.Response(200, json={"data": [
            {"id": "picture", "capabilities": {"ratios": ["1:1"], "resolutions": ["2k"], "durations": [], "refImages": 4}},
            {"id": "movie", "capabilities": {"durations": [5]}},
            {"id": "offline", "available": False, "capabilities": {}}]})
    mock_http(monkeypatch, handler)
    with core.transaction() as db:
        before = db.scalar(select(func.count()).select_from(Task))
    result = data(client.post(f"{ADMIN}/{row['id']}/sync-models", headers=admin))
    assert [m["id"] for m in result["models_json"]] == ["picture"]
    assert result["models_json"][0]["ref_images"] == 4
    assert data(client.post(f"{ADMIN}/{row['id']}/test", headers=admin))["ok"]
    with core.transaction() as db:
        assert db.scalar(select(func.count()).select_from(Task)) == before
    assert calls == ["GET", "GET"]


@pytest.mark.parametrize("code", ["img-2", "img-2-5f", "img-2-5s"])
def test_legacy_image_selection_remains_available_with_default_channel(client, login, monkeypatch, code):
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    admin, shop = login("admin"), login("coffee_direct")
    data(client.put("/api/v1/admin/ai-providers/image_gen", headers=admin, json={
        "provider_type": "qlmai", "base_url": "https://www.qlmai.com/api/open/v1", "default_model": "img-2",
        "api_key": "synthetic-legacy-key", "fallback_to_local_demo": False}))
    data(client.post(ADMIN, headers=admin, json=channel("image_gen", is_default=True)))
    catalog = data(client.get(CREATIVE + "/image-models", headers=shop))
    assert {m["model_code"] for m in catalog["models"] if m["channel_id"] is None} == {"img-2", "img-2-5f", "img-2-5s"}
    output = BytesIO()
    Image.new("RGB", (8, 8)).save(output, "PNG")
    selected = []
    monkeypatch.setattr(ai_inference, "generate_image", lambda config, prompt: selected.append((config["provider_type"], config["default_model"])) or output.getvalue())
    result = data(client.post(CREATIVE + "/product_image/creations", headers=shop, json={
        "mode": "free", "title": "千里马图片", "prompt": "杯子", "model_code": code, "channel_id": None}))
    assert result["status"] == "completed" and selected == [("qlmai", code)]


def test_joojo_multisegment_result_is_playable_with_exact_duration(monkeypatch, tmp_path):
    import subprocess
    from app.media_tools import resolve_binary
    from app.matrix_media import probe
    source = tmp_path / "part.mp4"
    subprocess.run([resolve_binary("ffmpeg"), "-v", "error", "-f", "lavfi", "-i", "color=c=gray:s=96x96:r=25:d=2",
                    "-c:v", "libx264", "-pix_fmt", "yuv420p", str(source)], check=True, capture_output=True)
    def handler(request):
        if request.method == "POST":
            return httpx.Response(200, json={"id": "part", "status": "succeeded", "result_url": "https://cdn.example.test/part.mp4"})
        return httpx.Response(200, content=source.read_bytes())
    mock_http(monkeypatch, handler)
    content = ai_inference.generate_video(config(model_spec={"durations": [2]}), {"prompt": "静物", "duration_sec": 5, "aspect_ratio": "1:1"})
    final = tmp_path / "final.mp4"
    final.write_bytes(content)
    streams, duration = probe(final)
    assert "video" in streams and 4900 <= duration <= 5100


def test_oem_implicit_keeps_own_key_explicit_platform_channel_settles_platform(client, login, monkeypatch):
    from app.core import Project, User, Merchant
    from app.billing_models import Task, Settlement
    from sqlalchemy import select
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    admin, shop = login("admin"), login("window_oem")
    row = data(client.post(ADMIN, headers=admin, json=channel(provider_type="bailian", is_default=True)))
    with core.transaction() as db:
        user = db.scalar(select(User).filter_by(username="window_oem"))
        merchant = db.scalar(select(Merchant).filter_by(user_id=user.id))
        project = db.get(Project, (merchant.agent_id, "video_gen"))
        if project is None:
            project = Project(agent_id=merchant.agent_id, app_code="video_gen", config={})
            db.add(project)
        project.config = {"service_source": "oem_own", "api_key": "synthetic-own-key"}
        db.flush()
        cfg = ai_providers.runtime_config(db, merchant, "video_gen", "video_gen", demo=True)
        assert cfg["api_key"] == "synthetic-own-key" and not cfg.get("channel_id")
    seen = []
    monkeypatch.setattr(ai_inference, "generate_video", lambda cfg, video: seen.append(cfg["api_key"]) or b"\x00\x00\x00\x18ftypmp42test")
    result = data(client.post(CREATIVE + "/video_gen/creations", headers=shop, json={
        "mode": "free", "title": "平台通道", "prompt": "杯子", "duration_sec": 5, "channel_id": row["id"]}))
    assert seen == ["synthetic-v10-key"]
    with core.transaction() as db:
        task = db.get(Task, result["task_id"])
        settlement = db.get(Settlement, task.task_id)
        assert task.service_source == "platform"
        assert settlement.commission_points == task.charged_points - task.base_total


def test_channel_capabilities_allow_custom_ratio_and_resolution(client, login, monkeypatch):
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    admin, shop = login("admin"), login("coffee_direct")
    row = data(client.post(ADMIN, headers=admin, json=channel(models_json=[{
        "id": "test-model", "enabled": True, "ratios": ["4:3"], "resolutions": ["540p"], "durations": [5]}])))
    sent = []
    monkeypatch.setattr(ai_inference, "generate_video", lambda cfg, video: sent.append(video) or b"\x00\x00\x00\x18ftypmp42test")
    result = data(client.post(CREATIVE + "/video_gen/creations", headers=shop, json={
        "mode": "free", "title": "模型规格", "prompt": "杯子", "channel_id": row["id"], "duration_sec": 5, "aspect_ratio": "4:3", "resolution": "540p"}))
    assert result["status"] == "completed" and sent[0]["aspect_ratio"] == "4:3" and sent[0]["resolution"] == "540p"


def test_custom_image_ratio_preserves_native_result(client, login, monkeypatch):
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    admin, shop = login("admin"), login("coffee_direct")
    row = data(client.post(ADMIN, headers=admin, json=channel("image_gen", models_json=[{
        "id": "test-model", "enabled": True, "ratios": ["4:3"]}])))
    image = BytesIO()
    Image.new("RGB", (160, 120)).save(image, "PNG")
    monkeypatch.setattr(ai_inference, "generate_image", lambda cfg, prompt: image.getvalue())
    result = data(client.post(CREATIVE + "/product_image/creations", headers=shop, json={
        "mode": "free", "title": "比例", "prompt": "杯子", "channel_id": row["id"], "aspect_ratio": "4:3"}))
    with Image.open(BytesIO(client.get(result["result_url"]).content)) as output:
        assert output.size == (160, 120)


def test_dialogue_preserves_structured_tags_and_unquoted_speech():
    from app.creative_speech import normalize_dialogue
    result = normalize_dialogue('0–5 秒：中景。店主说：“<d>[Chinese]欢迎来到咖啡馆双人套餐59元。</d>”')
    assert '<d>[Chinese]' in result and '</d>' in result and '五十九元' in result
    assert '0–5 秒' in result
    assert normalize_dialogue('口播：2人只需59元\n5–10 秒：拉远') == '口播：两人只需五十九元\n5–10 秒：拉远'
