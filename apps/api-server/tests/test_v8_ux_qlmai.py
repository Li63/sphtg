"""v8 contracts: all upstream requests use in-process HTTP transports."""
from io import BytesIO
import json

import httpx
from PIL import Image
import pytest

from app import ai_http, ai_inference, ai_providers, amap, core, creative_media, matrix_media


def data(response):
    assert response.status_code == 200, response.text
    return response.json()["data"]


def config(**changes):
    return {"provider_type": "qlmai", "base_url": "https://www.qlmai.com/api/open/v1",
            "default_model": "h3-video", "api_key": "test-only-placeholder", "extra_headers": {}, **changes}


def mock_http(monkeypatch, handler):
    real_client = httpx.Client
    monkeypatch.setattr(ai_http, "client", lambda timeout: real_client(transport=httpx.MockTransport(handler)))


@pytest.mark.parametrize("seconds,resolution", [(16, "480p"), (16, "720p"), (30, "768p")])
def test_h3_long_standard_resolution_and_optimization_reach_upstream(monkeypatch, seconds, resolution):
    requests = []
    def handler(request):
        if request.method == "POST":
            requests.append(json.loads(request.content))
            return httpx.Response(200, json={"id": "long-h3", "status": "succeeded",
                "outputs": [{"download_url": "https://media.example.com/long.mp4"}]})
        return httpx.Response(200, content=b"\x00\x00\x00\x18ftypmp42mock")
    mock_http(monkeypatch, handler)
    monkeypatch.setattr(ai_inference, "probe", lambda _: ({"video"}, seconds * 1000))
    ai_inference.generate_video(config(), {"prompt": "商品展示", "duration_sec": seconds,
        "aspect_ratio": "9:16", "resolution": resolution.upper(), "optimize_prompt": True})
    assert requests[0]["parameters"]["resolution"] == resolution
    assert requests[0]["parameters"]["duration"] == seconds
    assert requests[0]["optimize_prompt"] is True


def test_h3_resolution_schema_rejects_unknown_value_and_accepts_null():
    from app.creative import CreateIn
    from pydantic import ValidationError

    payload = {"mode": "free", "title": "H3", "prompt": "商品展示"}
    assert CreateIn(**payload, resolution=None).resolution is None
    assert CreateIn(**payload).optimize_prompt is False
    with pytest.raises(ValidationError):
        CreateIn(**payload, resolution="4k")


@pytest.mark.parametrize("structured", [False, True])
@pytest.mark.parametrize("seconds", [31, 45, 60])
def test_h3_long_video_rebases_shots_per_mock_generation(monkeypatch, structured, seconds):
    a, b, cut = seconds // 3, seconds * 2 // 3, (seconds + 1) // 2
    shots = (f"[Shot 1] At 00:00.000, 放下商品。\n[Shot 2] At 00:{a:02d}.000, 横摇细节。\n[Shot 3] At 00:{b:02d}.000, 拉远中景。"
             if structured else f"0–{a} 秒：放下商品。\n{a}–{b} 秒：横摇细节。\n{b}–{seconds} 秒：拉远中景。")
    prompt = "商业广告\n" + shots + '\n店主 (S1) 用普通话说：“本店套餐68元。”\n环境声与动作声。'
    requests = []
    content = b"\x00\x00\x00\x18ftypmp42mock"
    def handler(request):
        if request.method == "POST":
            requests.append(json.loads(request.content))
            return httpx.Response(200, json={"id": "segment-h3", "status": "succeeded",
                "outputs": [{"download_url": "https://media.example.com/segment.mp4"}]})
        return httpx.Response(200, content=content)
    mock_http(monkeypatch, handler)
    monkeypatch.setattr(ai_inference, "probe", lambda _: ({"video"}, seconds * 1000))
    monkeypatch.setattr(matrix_media, "join_generated_videos", lambda *_: content)
    ai_inference.generate_video(config(), {"prompt": prompt, "duration_sec": seconds,
        "aspect_ratio": "9:16", "resolution": "768p", "optimize_prompt": True})
    assert len(requests) == 2
    first, second = [r["prompt"] for r in requests]
    assert "放下商品" in first and "拉远中景" not in first
    assert "放下商品" not in second and "拉远中景" in second
    assert "横摇细节" in first and "横摇细节" in second
    assert "68元" not in first and "68元" in second
    assert all(r["optimize_prompt"] is True for r in requests)
    if structured:
        assert "[Shot 1] At 00:00.000, 横摇细节" in second
        assert f"[Shot 2] At 00:{b - cut:02d}.000, 拉远中景" in second
    else:
        assert f"0–{b - cut} 秒：横摇细节" in second and f"{b - cut}–{seconds - cut} 秒：拉远中景" in second
        assert f"{a}–{cut} 秒：横摇细节" in first


@pytest.mark.parametrize("prompt", ["自由描述本店商品", "0–20 秒：第一镜头\n25–60 秒：有空档的手动描述"])
def test_h3_segment_keeps_unrecognized_or_incomplete_prompts(prompt):
    assert ai_inference._h3_segment_prompt(prompt, 0, 30, 60) == prompt


@pytest.mark.parametrize("app_code", ["video_gen", "shop_review", "short_drama"])
@pytest.mark.parametrize("options,expected,optimize", [
    ({}, "768p", False),
    ({"resolution": None}, "768p", False),
    ({"resolution": "480p"}, "480p", False),
    ({"resolution": "720p", "optimize_prompt": True}, "720p", True),
    ({"resolution": "768p", "optimize_prompt": True}, "768p", True),
    ({"resolution": "960p"}, "960p", False),
    ({"resolution": "1080p", "optimize_prompt": True}, "1080p", True),
])
def test_h3_creation_parameters_reach_mock_http(client, login, idem, monkeypatch, app_code, options, expected, optimize):
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    admin, shop = login("admin"), login("coffee_direct")
    data(client.put("/api/v1/admin/ai-providers/video_gen", headers=admin, json=config()))
    sent = []
    content = b"\x00\x00\x00\x18ftypmp42test"
    def handler(request):
        if request.method == "POST":
            sent.append(json.loads(request.content))
            return httpx.Response(200, json={"id": "h3-params", "status": "succeeded",
                "outputs": [{"download_url": "https://media.example.com/h3.mp4"}]})
        return httpx.Response(200, content=content)
    mock_http(monkeypatch, handler)
    monkeypatch.setattr(ai_inference, "probe", lambda _: ({"video"}, 15000))
    result = data(client.post(f"/api/v1/merchant/creative/{app_code}/creations", headers=idem(shop), json={
        "mode": "free", "title": "H3 参数", "prompt": "商品展示", "duration_sec": 15, **options}))
    assert result["status"] == "completed"
    assert len(sent) == 1
    assert sent[0]["parameters"]["resolution"] == expected
    assert sent[0]["optimize_prompt"] is optimize


@pytest.mark.parametrize("app_code", ["video_gen", "shop_review", "short_drama"])
@pytest.mark.parametrize("resolution", ["960p", "1080p"])
def test_h3_high_resolution_over_15_seconds_rejected_before_charge(client, login, idem, monkeypatch, app_code, resolution):
    from app.billing_models import Task
    from sqlalchemy import func, select

    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    admin, shop = login("admin"), login("coffee_direct")
    data(client.put("/api/v1/admin/ai-providers/video_gen", headers=admin, json=config()))
    mock_http(monkeypatch, lambda _: pytest.fail("invalid request must not reach upstream"))
    with core.transaction() as db:
        before = db.scalar(select(func.count()).select_from(Task))
    response = client.post(f"/api/v1/merchant/creative/{app_code}/creations", headers=idem(shop), json={
        "mode": "free", "title": "过长高清", "prompt": "商品展示", "duration_sec": 16,
        "resolution": resolution, "optimize_prompt": True})
    assert response.status_code == 400 and response.json()["code"] == 40001
    assert "960p / 1080p 最高支持 15 秒，超过 15 秒请选择 768p、720p 或 480p" in response.json()["message"]
    with core.transaction() as db:
        assert db.scalar(select(func.count()).select_from(Task)) == before


@pytest.mark.parametrize("provider", ["bailian", "kling", "jimeng", "openai_compat"])
def test_h3_controls_do_not_change_other_provider_defaults(client, login, idem, monkeypatch, provider):
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    admin, shop = login("admin"), login("coffee_direct")
    data(client.put("/api/v1/admin/ai-providers/video_gen", headers=admin,
                    json=config(provider_type=provider, default_model=ai_providers.VIDEO_MODELS[provider][0][0])))
    sent = []
    def generate(_, video):
        sent.append(video)
        return b"\x00\x00\x00\x18ftypmp42test"
    monkeypatch.setattr(ai_inference, "generate_video", generate)
    result = data(client.post("/api/v1/merchant/creative/video_gen/creations", headers=idem(shop), json={
        "mode": "free", "title": "原供应商", "prompt": "商品展示", "duration_sec": 15,
        "resolution": "1080p", "optimize_prompt": True}))
    assert result["status"] == "completed"
    assert sent[0]["resolution"] == "720P"
    assert "optimize_prompt" not in sent[0]


@pytest.mark.parametrize("app_code", ["video_gen", "shop_review", "short_drama"])
def test_h3_public_templates_have_shots_speech_and_no_private_prompt(client, login, app_code):
    admin, shop = login("admin"), login("coffee_direct")
    secret = "private-h3-system-prompt"
    template = data(client.post("/api/v1/admin/templates", headers=admin, json={
        "app_code": app_code, "title": "H3 多镜头", "duration_sec": 15, "system_prompt": secret}))
    response = client.get(f"/api/v1/merchant/creative/{app_code}/templates", headers=shop)
    prompt = next(t for t in data(response) if t["id"] == template["id"])["user_prompt_template"]
    for part in ("0–5 秒", "5–10 秒", "10–15 秒", "商业广告", "推", "拉", "近景", "(S1)",
                 "普通话", "环境声与动作声", "轻快舒缓的背景轻音乐", "画面中不要出现任何文字、字幕、水印或价格标签"):
        assert part in prompt
    speech = prompt.split("说：“", 1)[1].split("”", 1)[0]
    for variable in ("{store_name}", "{product_name}", "{selling_points}"):
        assert variable in speech
    assert secret not in response.text and "system_prompt" not in response.text


def test_suggest_demo_validation_and_auth(client, login):
    path = "/api/v1/merchant/map-leads/suggest"
    shop = login("coffee_direct")
    result = data(client.get(path, headers=shop, params={"keyword": "西湖", "city": "杭州"}))
    assert result["mode"] == "demo" and 4 <= len(result["items"]) <= 5
    for item in result["items"]:
        assert "西湖" in item["name"] and item["city"] == "杭州"
        assert -180 <= item["lng"] <= 180 and -90 <= item["lat"] <= 90
        assert set(item) == {"id", "name", "district", "address", "city", "lng", "lat"}
    for keyword in ("", " " * 3, "a" * 121):
        assert client.get(path, headers=shop, params={"keyword": keyword}).status_code in (400, 422)
    assert client.get(path, params={"keyword": "西湖"}).status_code == 401


@pytest.mark.parametrize("fallback", [False, True])
def test_suggest_live_inputtips_and_fallback(client, login, monkeypatch, fallback):
    from app.merchant_settings import MerchantSettings
    from sqlalchemy import select
    shop = login("coffee_direct")
    with core.transaction() as db:
        row = db.scalars(select(MerchantSettings)).first()
        row.server_key = "amap-test-placeholder"
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    calls = []
    def handler(request):
        calls.append(request.url.path)
        item = {"id": "poi1", "name": "西湖广场", "district": "浙江省杭州市西湖区",
                "address": "广场路1号", "location": [] if fallback and len(calls) == 1 else "120.1,30.2",
                "cityname": "杭州", "adname": "西湖区"}
        return httpx.Response(200, json={"status": "1", "tips" if len(calls) == 1 else "pois": [item]})
    real_client = httpx.Client
    monkeypatch.setattr(amap.httpx, "Client", lambda **kw: real_client(transport=httpx.MockTransport(handler)))
    result = data(client.get("/api/v1/merchant/map-leads/suggest", headers=shop,
                             params={"keyword": "西湖", "city": "杭州"}))
    assert result["mode"] == "amap_live" and result["items"][0]["lng"] == 120.1
    assert calls == ["/v3/assistant/inputtips"] + (["/v5/place/text"] if fallback else [])


def test_qlmai_provider_probe_is_read_only(client, login, monkeypatch):
    admin = login("admin")
    calls = []
    def handler(request):
        calls.append(request)
        return httpx.Response(200, json={"data": [{"id": "h3-video"}, {"id": "img-2"}]})
    mock_http(monkeypatch, handler)
    data(client.put("/api/v1/admin/ai-providers/video_gen", headers=admin, json=config()))
    result = data(client.post("/api/v1/admin/ai-providers/video_gen/test", headers=admin))
    assert result["ok"] and result["status_code"] == 200
    assert result["models"] == ["h3-video", "img-2"]
    assert len(calls) == 1 and calls[0].method == "GET"
    assert calls[0].url.path.endswith("/models")
    assert calls[0].headers["authorization"] == "Bearer test-only-placeholder"


@pytest.mark.parametrize("seconds,segments", [(2, [4]), (15, [15]), (31, [16, 15]), (45, [23, 22]), (60, [30, 30])])
def test_qlmai_video_download_and_join(monkeypatch, seconds, segments):
    posts, downloads, joins, waits = [], [], [], []
    polls = {}
    content = b"\x00\x00\x00\x18ftypmp42mock-video"
    def handler(request):
        if request.method == "POST":
            posts.append((json.loads(request.content), request.headers["idempotency-key"]))
            polls[f"/api/open/v1/generations/job-{len(posts)}"] = ["queued"]
            return httpx.Response(200, json={"id": f"job-{len(posts)}", "status": "queued"})
        if request.url.host == "media.example.com":
            assert "authorization" not in request.headers
            downloads.append(str(request.url))
            return httpx.Response(200, content=content)
        assert request.method == "GET"
        statuses = polls[request.url.path]
        statuses.append("generating" if len(statuses) == 1 else "succeeded")
        if statuses[-1] == "generating":
            return httpx.Response(200, json={"status": "generating"})
        return httpx.Response(200, json={"status": "succeeded", "outputs": [{"download_url": "https://media.example.com/result.mp4?signature=test"}]})
    mock_http(monkeypatch, handler)
    monkeypatch.setattr(ai_inference.time, "sleep", waits.append)
    monkeypatch.setattr(ai_inference, "probe", lambda _: ({"video"}, seconds * 1000))
    def join(parts, duration):
        joins.append((parts, duration))
        return content
    monkeypatch.setattr(matrix_media, "join_generated_videos", join, raising=False)
    result = ai_inference.generate_video(config(), {"prompt": "商品展示", "duration_sec": seconds,
                                                   "aspect_ratio": "9:16", "resolution": "480P"})
    assert result == content and len(downloads) == len(segments)
    assert [p[0]["parameters"]["duration"] for p in posts] == segments
    assert len({p[1] for p in posts}) == len(segments)
    for payload, _ in posts:
        assert payload["model"] == "h3-video" and payload["optimize_prompt"] is False
        assert payload["parameters"]["resolution"] == "480p"
    assert len(joins) == (1 if seconds < 4 or seconds > 30 else 0)
    if joins:
        assert joins[0] == ([content] * len(segments), seconds)
    assert polls == {f"/api/open/v1/generations/job-{i}": ["queued", "generating", "succeeded"]
                     for i in range(1, len(segments) + 1)}
    assert waits == [5] * (2 * len(segments))


def test_qlmai_image_and_terminal_failure(monkeypatch):
    stream = BytesIO()
    Image.new("RGB", (8, 8)).save(stream, "PNG")
    requests = []
    def handler(request):
        requests.append(request)
        if request.method == "POST":
            payload = json.loads(request.content)
            assert payload["model"] == "img-2"
            assert payload["parameters"] == {"quality": "standard", "aspect_ratio": "1:1", "output_count": 1}
            assert payload["optimize_prompt"] is False
            return httpx.Response(200, json={"id": "image1", "status": "pending"})
        if request.url.host == "media.example.com":
            assert "authorization" not in request.headers
            return httpx.Response(200, content=stream.getvalue())
        return httpx.Response(200, json={"status": "completed", "outputs": [{"download_url": "https://media.example.com/image.png"}]})
    mock_http(monkeypatch, handler)
    monkeypatch.setattr(ai_inference.time, "sleep", lambda _: None)
    assert ai_inference.generate_image(config(default_model=""), "商品图片") == stream.getvalue()
    assert len(requests) == 3


@pytest.mark.parametrize("status", ["failed", "cancelled", "canceled"])
def test_qlmai_stops_on_failure(monkeypatch, status):
    calls = []
    def handler(request):
        calls.append(request)
        return httpx.Response(200, json={"id": "task1", "status": status})
    mock_http(monkeypatch, handler)
    monkeypatch.setattr(ai_inference.time, "sleep", lambda _: pytest.fail("terminal job must stop"))
    with pytest.raises(ValueError):
        ai_inference.generate_image(config(default_model="img-2"), "图片")
    assert len(calls) == 1


def test_video_60_seconds_and_template_public_prompt(client, login, idem, monkeypatch):
    admin, shop = login("admin"), login("coffee_direct")
    secret = "private-system-instruction-test"
    template = data(client.post("/api/v1/admin/templates", headers=admin, json={
        "app_code": "video_gen", "title": "门店同款", "duration_sec": 60, "system_prompt": secret}))
    response = client.get("/api/v1/merchant/creative/video_gen/templates", headers=shop)
    public = next(t for t in data(response) if t["id"] == template["id"])
    assert "{product_name}" in public["user_prompt_template"]
    assert len(public["variables_schema"]) == 4
    assert secret not in response.text and "system_prompt" not in response.text
    # Exercise billing/validation and asset publication with a tiny local media fixture.
    from app import matrix_provider
    monkeypatch.setattr(matrix_provider, "generate_media", lambda *_: b"\x00\x00\x00\x18ftypmp42test")
    payload = {"mode": "free", "title": "一分钟", "prompt": "产品展示", "duration_sec": 60}
    assert data(client.post("/api/v1/merchant/creative/video_gen/creations", headers=idem(shop), json=payload))["status"] == "completed"
    payload["duration_sec"] = 61
    assert client.post("/api/v1/merchant/creative/video_gen/creations", headers=idem(shop), json=payload).status_code == 400


def test_product_image_upload_plan_confirm_and_update(client, login):
    shop = login("coffee_direct")
    stream = BytesIO()
    Image.new("RGB", (8, 8)).save(stream, "PNG")
    content = stream.getvalue()
    plan = data(client.post("/api/v1/merchant/assets/presign", headers=shop, json={
        "filename": "product.png", "media_type": "image", "size_bytes": len(content)}))
    uploaded = data(client.post(plan["upload_url"], headers=shop, data={"media_type": "image"},
                                files={"file": ("product.png", content, "image/png")}))
    asset = data(client.post("/api/v1/merchant/assets/confirm", headers=shop, json={"asset_id": uploaded["id"]}))
    assert asset["url"].startswith("/media/")
    product = data(client.post("/api/v1/merchant/group-buy/products", headers=shop, json={
        "title": "有图套餐", "price_fen": 100, "original_price_fen": 200, "stock": 10,
        "cover_image_url": asset["url"], "detail_images": [asset["url"]]}))
    saved = data(client.put(f"/api/v1/merchant/group-buy/products/{product['id']}", headers=shop,
                            json={"cover_image_url": asset["url"], "detail_images": []}))
    assert saved["cover_image_url"] == asset["url"] and saved["detail_images"] == []


def test_join_generated_video_preserves_audio_and_duration(tmp_path):
    first = matrix_media._ffmpeg([
        "-f", "lavfi", "-i", "color=c=black:s=32x32:r=25:d=1",
        "-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo",
        "-t", "1", "-c:v", "libx264", "-c:a", "aac",
    ], tmp_path / "first.mp4")
    second = matrix_media._ffmpeg([
        "-f", "lavfi", "-i", "color=c=white:s=32x32:r=25:d=1",
        "-an", "-c:v", "libx264",
    ], tmp_path / "second.mp4")
    result = tmp_path / "joined.mp4"
    result.write_bytes(matrix_media.join_generated_videos([first, second], 2))
    streams, duration = matrix_media.probe(result)
    assert streams == {"video", "audio"}
    assert abs(duration - 2000) <= 100


@pytest.mark.parametrize("provider,default,common", [
    ("qlmai", "h3-video-flex", {"h3-video", "h3-video-prism", "h3-video-flex", "h3-video-frames"}),
    ("bailian", "wan-private-model", {"wan2.6-t2v", "wan2.1-t2v-turbo"}),
    ("kling", "kling-v1", {"kling-v1", "kling-v1-6"}),
    ("jimeng", "doubao-seedance-1-0-pro", {"doubao-seedance-1-0-pro", "doubao-seedance-1-0-lite"}),
    ("openai_compat", "private-video-model", {"sora-2", "sora-2-pro"}),
    ("local_demo", "demo-video", {"demo-video"}),
])
def test_merchant_video_models_are_public_and_provider_specific(client, login, monkeypatch, provider, default, common):
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    admin, shop = login("admin"), login("coffee_direct")
    data(client.put("/api/v1/admin/ai-providers/video_gen", headers=admin, json=config(
        provider_type=provider, default_model=default,
        extra_headers={"X-Private-Token": "private-header-value"})))
    path = "/api/v1/merchant/creative/video-models"
    response = client.get(path, headers=shop)
    catalog = data(response)
    assert set(catalog) == {"provider_type", "default_model", "models"}
    assert catalog["provider_type"] == provider
    assert catalog["default_model"] == default
    codes = {model["model_code"] for model in catalog["models"]}
    assert common | {default} <= codes
    assert [model["model_code"] for model in catalog["models"] if model["is_default"]] == [default]
    for private in ("api_key", "base_url", "extra_headers", "test-only-placeholder", "private-header-value", "https://"):
        assert private not in response.text
    assert client.get(path).status_code == 401
    assert client.get(path, headers=admin).status_code == 403
    assert client.get(path, headers=login("agent_normal")).status_code == 403


@pytest.mark.parametrize("app_code", ["video_gen", "shop_review", "short_drama"])
def test_creation_selected_model_reaches_inference_without_changing_price(client, login, idem, monkeypatch, app_code):
    from app.billing_models import Task
    from sqlalchemy import func, select

    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    admin, shop = login("admin"), login("coffee_direct")
    data(client.put("/api/v1/admin/ai-providers/video_gen", headers=admin, json=config()))
    calls = []
    def generate(options, video):
        calls.append((options["default_model"], video["model_code"]))
        return b"\x00\x00\x00\x18ftypmp42test"
    monkeypatch.setattr(ai_inference, "generate_video", generate)
    path = f"/api/v1/merchant/creative/{app_code}/creations"
    payload = {"mode": "free", "title": "选择模型", "prompt": "产品展示", "duration_sec": 5}
    original = data(client.post(path, headers=idem(shop), json=payload))
    selected = data(client.post(path, headers=idem(shop), json={**payload, "model_code": "h3-video-flex"}))
    assert selected["status"] == "completed"
    assert selected["model_code"] == "h3-video-flex"
    assert selected["charged_points"] == original["charged_points"]
    assert calls == [("h3-video", "h3-video"), ("h3-video-flex", "h3-video-flex")]
    with core.transaction() as db:
        task_count = db.scalar(select(func.count()).select_from(Task))
    for invalid in ("not-a-model", "wan2.6-t2v", ""):
        response = client.post(path, headers=idem(shop), json={**payload, "model_code": invalid})
        assert response.status_code == 400 and response.json()["code"] == 40001
    assert len(calls) == 2
    with core.transaction() as db:
        assert db.scalar(select(func.count()).select_from(Task)) == task_count
        first_task = db.get(Task, original["task_id"])
        selected_task = db.get(Task, selected["task_id"])
        assert first_task.spec_id == selected_task.spec_id
        assert db.get(ai_providers.AIProviderConfig, "video_gen").default_model == "h3-video"


def test_creation_library_opt_in_and_tenant_ownership(client, login, idem, monkeypatch):
    from app import matrix_provider
    monkeypatch.setattr(matrix_provider, "generate_media", lambda *_: b"\x00\x00\x00\x18ftypmp42test")
    shop, other = login("coffee_direct"), login("window_oem")
    path = "/api/v1/merchant/creative/video_gen/creations"
    payload = {"mode": "free", "title": "暂不入库", "prompt": "产品展示", "duration_sec": 5}
    hidden = data(client.post(path, headers=idem(shop), json={**payload, "add_to_library": False}))
    assert hidden["in_library"] is False
    asset_id = hidden["asset_id"]
    def listed(headers=shop, **params):
        return {item["id"] for item in data(client.get("/api/v1/merchant/assets", headers=headers,
                                                     params={"page_size": 100, **params}))["items"]}
    assert asset_id not in listed()
    assert asset_id in listed(include_unlisted=True)
    assert asset_id not in listed(other, include_unlisted=True)
    assert next(row for row in data(client.get(path, headers=shop)) if row["id"] == hidden["id"])["in_library"] is False
    add_path = f"/api/v1/merchant/assets/{asset_id}/add-to-library"
    assert client.post(add_path, headers=other).status_code == 404
    assert client.post(add_path).status_code == 401
    for _ in range(2):
        assert data(client.post(add_path, headers=shop))["in_library"] is True
    assert asset_id in listed()
    assert next(row for row in data(client.get(path, headers=shop)) if row["id"] == hidden["id"])["in_library"] is True
    legacy = data(client.post(path, headers=idem(shop), json=payload))
    assert legacy["in_library"] is True and legacy["asset_id"] in listed()
    uploaded = data(client.post("/api/v1/merchant/assets/upload", headers=shop,
                                files={"file": ("note.txt", b"uploaded", "text/plain")}))
    assert uploaded["in_library"] is True and uploaded["id"] in listed()


def test_asset_library_migration_preserves_existing_rows():
    from app import assets
    from sqlalchemy import create_engine, text
    from sqlalchemy.orm import Session

    engine = create_engine("sqlite://")
    try:
        with Session(engine) as db:
            db.execute(text("CREATE TABLE assets (id INTEGER PRIMARY KEY, name VARCHAR NOT NULL)"))
            db.execute(text("INSERT INTO assets (name) VALUES ('historical')"))
            assets.migrate(db)
            assets.migrate(db)
            assert db.execute(text("SELECT name, in_library FROM assets")).one() == ("historical", 1)
            db.execute(text("INSERT INTO assets (name) VALUES ('default')"))
            assert db.execute(text("SELECT in_library FROM assets WHERE name = 'default'")).scalar_one() == 1
    finally:
        engine.dispose()


def test_video_model_catalog_uses_effective_offline_provider_without_mutating_config(client, login):
    from app.commerce import fields

    admin, shop = login("admin"), login("coffee_direct")
    data(client.put("/api/v1/admin/ai-providers/video_gen", headers=admin, json=config()))
    with core.transaction() as db:
        before = fields(db.get(ai_providers.AIProviderConfig, "video_gen"))
    for app_code in ("video_gen", "shop_review", "short_drama"):
        catalog = data(client.get("/api/v1/merchant/creative/video-models", headers=shop,
                                  params={"app_code": app_code}))
        assert catalog["provider_type"] == "local_demo"
        assert catalog["default_model"] in {item["model_code"] for item in catalog["models"]}
    with core.transaction() as db:
        assert fields(db.get(ai_providers.AIProviderConfig, "video_gen")) == before


@pytest.mark.parametrize("model", ["h3-video-prism", "h3-video-flex", "h3-video-frames"])
def test_selected_video_model_is_sent_in_qlmai_http_request(client, login, idem, monkeypatch, model):
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    admin, shop = login("admin"), login("coffee_direct")
    data(client.put("/api/v1/admin/ai-providers/video_gen", headers=admin, json=config()))
    # v14 frames models require a real owned frame; retain the upstream routing assertion.
    frame_params = {}
    if model == 'h3-video-frames':
        from io import BytesIO
        from PIL import Image
        image = BytesIO()
        Image.new('RGB', (80, 80), 'white').save(image, format='PNG')
        asset = data(client.post('/api/v1/merchant/assets/upload', headers=shop,
                                files={'file': ('frame.png', image.getvalue(), 'image/png')}))
        frame_params = {'generation_mode': 'first_last_frame', 'first_frame_asset_id': asset['id']}
        monkeypatch.setattr(ai_inference, '_qlmai_upload', lambda *args: 'synthetic-frame')
    sent = []
    content = b"\x00\x00\x00\x18ftypmp42test"

    def handler(request):
        if request.method == "POST":
            sent.append(json.loads(request.content))
            return httpx.Response(200, json={"id": "selected-model", "status": "succeeded",
                                             "outputs": [{"download_url": "https://media.example.com/video.mp4"}]})
        return httpx.Response(200, content=content)

    mock_http(monkeypatch, handler)
    monkeypatch.setattr(ai_inference, "probe", lambda _: ({"video"}, 5000))
    result = data(client.post("/api/v1/merchant/creative/video_gen/creations", headers=idem(shop), json={
        "mode": "free", "title": "指定上游模型", "prompt": "产品展示", "duration_sec": 5,
        "model_code": model, "add_to_library": False, **frame_params}))
    assert result["status"] == "completed" and result["model_code"] == model
    assert result["in_library"] is False
    assert len(sent) == 1 and sent[0]["model"] == model


@pytest.mark.parametrize("model,seconds", [
    ("h3-video-frames", 20), ("h3-video-frames", 60), ("h3-video-frames", 3),
    ("h3-video-flex", 31), ("h3-video-prism", 3),
])
def test_selected_model_duration_rejected_before_charging(client, login, idem, monkeypatch, model, seconds):
    from app.billing_models import Task
    from sqlalchemy import func, select

    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    admin, shop = login("admin"), login("coffee_direct")
    data(client.put("/api/v1/admin/ai-providers/video_gen", headers=admin, json=config()))
    calls = []
    monkeypatch.setattr(ai_inference, "generate_video", lambda *_: calls.append(True) or b"\x00\x00\x00\x18ftypmp42test")
    with core.transaction() as db:
        before = db.scalar(select(func.count()).select_from(Task))
    response = client.post("/api/v1/merchant/creative/video_gen/creations", headers=idem(shop), json={
        "mode": "free", "title": "模型时长限制", "prompt": "产品展示", "duration_sec": seconds, "model_code": model})
    assert response.status_code == 400 and response.json()["code"] == 40001
    assert not calls
    with core.transaction() as db:
        assert db.scalar(select(func.count()).select_from(Task)) == before
