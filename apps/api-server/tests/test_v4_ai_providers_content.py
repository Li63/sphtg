"""v4 end-to-end coverage for tenant media, billing and the admin configuration surfaces."""
from base64 import b64encode
from io import BytesIO
import json
import subprocess
from urllib.parse import urlsplit
from uuid import uuid4
import zipfile

import httpx
from PIL import Image, ImageChops
import pytest
from sqlalchemy import select, text

from app import ai_http, ai_inference, ai_providers, core, creative_media, main, providers, shop_design
from app.billing_models import Task

MERCHANT = "/api/v1/merchant"
DESIGN = MERCHANT + "/shop-design"
TEMPLATES = "/api/v1/admin/templates"
VIDEO = MERCHANT + "/creative/video_gen"
MASHUPS = MERCHANT + "/matrix/mashups"
GROUP = MERCHANT + "/group-buy"
PROVIDERS = "/api/v1/admin/ai-providers"
POSTERS = MERCHANT + "/creative/ecom_detail/creations"
POSTER = {"title": "假日咖啡", "prompt": "鲜奶拿铁，果香冷萃", "mode": "free"}


def data(response):
    assert response.status_code == 200, response.text
    payload = response.json()
    assert payload["code"] == 0, payload
    return payload["data"]


def test_package_injects_tab_labels_theme_and_shop_title_without_editing_project(client, login):
    shop = login("coffee_direct")
    source = shop_design.MINIAPP_ROOT / "app.json"
    original = source.read_bytes()
    manifest = json.loads(original)
    tabs = [{"pagePath": "pages/index/index", "text": "逛店"},
            {"pagePath": "pages/orders/orders", "text": "券包"}]
    payload = {"shop_name": "桥下咖啡", "theme": {"primary_color": "#315147"},
               "miniapp": {"tab_bar": tabs, "tab_selected_color": "#315147"}}
    saved = data(client.put(DESIGN + "/draft", headers=shop, json=payload))
    assert saved["miniapp"]["tab_bar"] == tabs and saved["miniapp"]["tab_selected_color"] == "#315147"
    response = client.get(DESIGN + "/miniapp-package.zip", headers=shop)
    assert response.status_code == 200
    with zipfile.ZipFile(BytesIO(response.content)) as package:
        assert package.namelist().count("app.json") == 1
        app = json.loads(package.read("app.json"))
        assert app["window"]["navigationBarTitleText"] == payload["shop_name"]
        assert app["tabBar"]["selectedColor"] == payload["theme"]["primary_color"]
        assert [{"pagePath": item["pagePath"], "text": item["text"]} for item in app["tabBar"]["list"]] == tabs
        assert app["pages"] == manifest["pages"] and app["style"] == manifest["style"]
    assert source.read_bytes() == original


def test_banner_items_round_trip_only_after_publish(client, login):
    shop = login("coffee_direct")
    items = [{"image_url": f"https://images.example.test/{i}.png", "tag": tag, "title": f"今日特调 {i}",
              "subtitle": f"供应至下午 {i} 点", "link": f"/pages/product/product?id={i}"}
             for i, tag in enumerate(("热卖", "尝鲜"), start=1)]
    layout = {"components": [{"type": "banner", "props": {"items": items}}]}
    draft = data(client.put(DESIGN + "/draft", headers=shop, json={"draft_schema": layout}))
    assert draft["draft_schema"] == layout
    public = f"/api/v1/customer/shop/{draft['merchant_id']}"
    assert data(client.get(public))["schema"] != layout
    published = data(client.post(DESIGN + "/publish", headers=shop))
    assert published["published_schema"] == data(client.get(public))["schema"] == layout


def test_rollback_restores_latest_layout_without_republishing_or_crossing_tenants(client, login):
    shop, other = login("coffee_direct"), login("window_oem")
    untouched = data(client.get(DESIGN + "/config", headers=other))
    for text in ("夏日特饮", "冬季热饮"):
        latest = data(client.post(DESIGN + "/publish", headers=shop, json={
            "components": [{"type": "notice", "props": {"text": text}}]}))
    data(client.put(DESIGN + "/draft", headers=shop, json={"components": []}))
    restored = data(client.post(DESIGN + "/rollback", headers=shop))
    assert restored == latest == data(client.get(DESIGN + "/config", headers=shop))
    assert restored["draft_schema"] == latest["published_schema"]
    assert data(client.get(DESIGN + "/config", headers=other)) == untouched


def test_rollback_without_published_snapshot_keeps_draft(client, login):
    shop = login("coffee_direct")
    draft = data(client.get(DESIGN + "/config", headers=shop))
    with core.transaction() as db:
        db.get(shop_design.ShopDesign, draft["merchant_id"]).published_schema = {}
    assert client.post(DESIGN + "/rollback", headers=shop).status_code == 400
    assert data(client.get(DESIGN + "/config", headers=shop))["draft_schema"] == draft["draft_schema"]


def test_template_edit_exports_disabled_templates_and_all_fields(client, login):
    admin = login("admin")
    row = data(client.post(TEMPLATES, headers=admin, json={"app_code": "video_gen", "title": "初稿"}))
    changes = {"title": "春季限定", "category": "咖啡", "style": "自然光", "sample_script": "今天的手冲",
               "system_prompt": "内部镜头脚本 {shop}", "variables_schema": [{"key": "shop", "required": True}],
               "model_code": "custom-video", "aspect_ratio": "16:9", "duration_sec": 10,
               "enabled": False, "tags": ["门店", "春日"], "cover_url": "/spring.png"}
    saved = data(client.put(f"{TEMPLATES}/{row['id']}", headers=admin, json=changes))
    assert saved == {**row, **changes}
    for params in ({}, {"app_code": "video_gen"}):
        export = data(client.get(TEMPLATES + "/export", headers=admin, params=params))
        assert core.beijing(export["exported_at"]) <= core.now()
        assert export["items"] == data(client.get(TEMPLATES, headers=admin, params=params))
        assert export["count"] == len(export["items"]) and saved in export["items"]
    public = data(client.get(VIDEO + "/templates", headers=login("coffee_direct")))
    assert all(item["id"] != row["id"] for item in public)


def test_preview_prompt_single_pass_validates_variables_and_keeps_private_fields_hidden(client, login):
    admin, shop = login("admin"), login("coffee_direct")
    private = "内部镜头调度"
    row = data(client.post(TEMPLATES, headers=admin, json={
        "app_code": "video_gen", "title": "甜品套餐",
        "system_prompt": private + " {shop}拍摄{items}，{missing}保留{shop.__class__}",
        "variables_schema": [{"key": "shop", "required": True}, {"key": "items"}]}))
    path = f"{TEMPLATES}/{row['id']}/preview-prompt"
    variables = {"shop": "拾光{items}", "items": ["咖啡", "蛋糕"]}
    preview = data(client.post(path, headers=admin, json={"variables": variables}))
    assert preview == {"template_id": row["id"],
                       "rendered_prompt": private + " 拾光{items}拍摄咖啡、蛋糕，保留{shop.__class__}"}
    for invalid in ({"shop": "  "}, {"shop": ["a" * 1500, "b" * 1000]}):
        response = client.post(path, headers=admin, json={"variables": invalid})
        assert response.status_code == 400 and private not in response.text
    public = client.get(VIDEO + "/templates", headers=shop)
    assert any(item["id"] == row["id"] for item in data(public))
    assert all(value not in public.text for value in ("system_prompt", "rendered_prompt", private))
    assert data(client.get(MERCHANT + "/tasks?app_code=video_gen", headers=shop))["total"] == 0


@pytest.mark.parametrize("username", ["coffee_direct", "agent_oem"])
def test_template_export_and_preview_are_admin_only(client, login, username):
    headers = login(username)
    assert client.get(TEMPLATES + "/export", headers=headers).status_code == 403
    assert client.post(TEMPLATES + "/1/preview-prompt", headers=headers, json={"variables": {}}).status_code == 403


def test_video_and_its_mashup_both_publish_by_asset_id(client, login, idem):
    shop = login("coffee_direct")
    created = data(client.post(VIDEO + "/creations", headers=idem(shop), json={
        "mode": "free", "title": "门店短片", "prompt": "手冲咖啡", "duration_sec": 1, "aspect_ratio": "1:1"}))
    assert created["asset_id"] and created["status"] == "completed"
    clip = {"asset_id": created["asset_id"], "media_type": "video", "order": 1, "end_ms": 200}
    mixed = data(client.post(MASHUPS, headers=idem(shop), json={
        "name": "今日特调", "clips": [clip], "aspect_ratio": "1:1", "bgm_style": "upbeat", "subtitle_preset": "warm"}))
    assert mixed["asset_id"] and mixed["asset_id"] != created["asset_id"]
    assert mixed["bgm_style"] == "upbeat" and mixed["subtitle_preset"] == "warm"
    assert mixed["placeholder_clip_orders"] == []
    assert mixed == data(client.get(MASHUPS, headers=shop))["items"][0]
    poi = data(client.get(GROUP + "/pois", headers=shop))["items"][0]
    for result in (created, mixed):
        task = data(client.get(MERCHANT + "/tasks/" + result["task_id"], headers=shop))
        assert task["outputs"][0]["asset_id"] == result["asset_id"]
        assert client.get(result["result_url"]).content[4:8] == b"ftyp"
        published = data(client.post(GROUP + "/publish-tasks", headers=idem(shop), json={
            "poi_id": poi["id"], "asset_id": result["asset_id"]}))
        assert published["asset_id"] == result["asset_id"] and published["status"] == "success"


@pytest.mark.parametrize("field", ["bgm_style", "subtitle_preset"])
def test_mashup_invalid_preset_rejected_before_processing(client, login, idem, field):
    shop = login("coffee_direct")
    asset = data(client.get(MERCHANT + "/assets?media_type=video", headers=shop))["items"][0]
    payload = {"name": "无效预设", "clips": [{"asset_id": asset["id"], "media_type": "video", "order": 1}],
               "aspect_ratio": "1:1", field: "unknown"}
    assert client.post(MASHUPS, headers=idem(shop), json=payload).status_code in (400, 422)
    assert data(client.get(MASHUPS, headers=shop))["items"] == []


@pytest.mark.parametrize("speed,volume", [(1.2, 100), (1, 70)])
def test_voice_filter_failure_refunds_once_and_preserves_draft(client, login, idem, monkeypatch, speed, volume):
    shop = login("coffee_direct")
    path = MERCHANT + "/digital-human"
    avatar = data(client.get(path + "/avatars", headers=shop))[0]
    project = data(client.post(path + "/projects", headers=shop, json={
        "avatar_id": avatar["id"], "script_text": "尝尝手冲咖啡", "speed": speed, "volume": volume}))
    calls = []

    def broken_filter(args, output):
        calls.append(args)
        raise subprocess.CalledProcessError(1, "private-ffmpeg-path")

    monkeypatch.setattr(providers.MockLive, "tts", lambda *_: b"RIFFtestWAVE")
    monkeypatch.setattr(creative_media, "_ffmpeg", broken_filter)
    headers = idem(shop)
    replies = [client.post(f"{path}/projects/{project['id']}/voice", headers=headers) for _ in range(2)]
    assert all(r.status_code == 400 and "private-ffmpeg-path" not in r.text for r in replies)
    assert len(calls) == 1 and "-af" in calls[0]
    assert replies[0].json()["data"] == replies[1].json()["data"]
    task = data(client.get(MERCHANT + "/tasks/" + replies[0].json()["data"]["task_id"], headers=shop))
    assert task["status"] == "failed" and not task["outputs"] and task["refund_status"] == "full"
    assert task["net_points"] == "0.00" and task["charged_points"] == task["refunded_points"] != "0.00"
    assert [row["scene"] for row in task["ledgers"]] == ["charge", "refund"]
    assert task["ledgers"][0]["balance_before"] == task["ledgers"][1]["balance_after"]
    assert data(client.get(path + "/projects", headers=shop)) == [project]


def config(**values):
    return {"provider_type": "openai_compat", "base_url": "https://gateway.example.test/v1",
            "default_model": "example-model", "enabled": True, "fallback_to_local_demo": True, **values}


def mock_http(monkeypatch, handler):
    monkeypatch.setattr(ai_http, "PublicTransport", lambda **kwargs: httpx.MockTransport(handler))


def test_default_configs_are_complete_private_and_stable(client, login):
    admin = login("admin")
    original = data(client.get(PROVIDERS, headers=admin))
    assert [(r["capability"], r["default_model"]) for r in original] == [
        ("video_gen", "wan2.6-t2v"), ("image_gen", "wanx2.1-t2i-turbo"), ("llm_tts", "qwen3-tts-flash")]
    for row in original:
        assert row["provider_type"] == "bailian" and row["base_url"] == "https://dashscope.aliyuncs.com/api/v1"
        assert row["enabled"] and row["fallback_to_local_demo"] and row["label"] and row["updated_at"]
        assert "api_key" not in row and not row["api_key_masked"] and row["extra_headers"] == {}
    main.initialize()
    assert data(client.get(PROVIDERS, headers=admin)) == original


def test_bootstrap_upgrades_partial_sqlite_without_clobbering_settings(client, login):
    admin = login("admin")
    with core.transaction() as db:
        db.execute(text("DROP TABLE ai_provider_configs"))
        db.execute(text("CREATE TABLE ai_provider_configs (capability VARCHAR PRIMARY KEY, default_model VARCHAR)"))
        db.execute(text("INSERT INTO ai_provider_configs VALUES ('image_gen', 'saved-model')"))
    main.initialize()
    main.initialize()
    rows = data(client.get(PROVIDERS, headers=admin))
    assert len(rows) == 3 and rows[1]["default_model"] == "saved-model"
    assert rows[1]["label"] and rows[1]["extra_headers"] == {} and rows[1]["enabled"]


@pytest.mark.parametrize("who", [None, "agent_oem", "coffee_direct"])
def test_provider_endpoints_are_admin_only(client, login, who):
    headers = login(who) if who else {}
    for method, suffix in (("GET", ""), ("PUT", "/video_gen"), ("POST", "/image_gen/test")):
        response = client.request(method, PROVIDERS + suffix, headers=headers, json=config())
        assert response.status_code == (403 if who else 401)


def test_update_retains_masked_secret_and_audits_only_field_names(client, login, idem):
    admin, secret = login("admin"), uuid4().hex
    url = PROVIDERS + "/image_gen"
    headers = {"X-Workspace": "example", "X-Token": uuid4().hex}
    result = data(client.put(url, headers=idem(admin), json=config(api_key=secret, extra_headers=headers)))
    assert result["api_key_masked"] == "****" + secret[-4:] and "api_key" not in result
    assert result["extra_headers"] == {"X-Workspace": "example", "X-Token": "****"}
    for key in ("", "   ", None, "abcd****1234"):
        updated = data(client.put(url, headers=admin, json=config(api_key=key, enabled=False,
                       extra_headers=result["extra_headers"], fallback_to_local_demo=False)))
        assert not updated["enabled"] and not updated["fallback_to_local_demo"]
        assert updated["api_key_masked"] == result["api_key_masked"]
    main.initialize()
    assert secret not in client.get(PROVIDERS, headers=admin).text
    with core.transaction() as db:
        runtime = ai_providers.get_runtime_provider(db, "image_gen")
        assert runtime["api_key"] == secret and runtime["extra_headers"] == headers
        changes = list(db.scalars(select(ai_providers.ProviderChange).order_by(ai_providers.ProviderChange.id)))
        assert len(changes) == 5 and "api_key" in changes[0].changed_fields and changes[0].operator_id
        assert all("api_key" not in item.changed_fields for item in changes[1:])
        assert all(secret not in str(r.payload) for r in db.scalars(select(core.Receipt)))


def test_reject_invalid_provider_or_unsafe_endpoint_before_saving(client, login):
    admin = login("admin")
    url = PROVIDERS + "/llm_tts"
    before = data(client.get(PROVIDERS, headers=admin))
    for base in ("", "file:///tmp", "https://", "http://169.254.169.254/latest", "http://127.1",
                 "http://10.0.0.1", "http://[::1]", "http://[::ffff:169.254.169.254]", "http://localhost",
                 "http://metadata.google.internal", "http://2130706433", "http://0x7f000001", "https://foo.test:70000",
                 "https://user:pass@example.test", "https://host.test/v1?token=private"):
        assert client.put(url, headers=admin, json=config(base_url=base)).status_code == 400, base
    for invalid in ({"provider_type": "unknown"}, {"extra_headers": {"Host": "metadata.google.internal"}},
                    {"extra_headers": {"X-App": "foo\r\nHost: localhost"}}, {"default_model": ""}):
        assert client.put(url, headers=admin, json=config(**invalid)).status_code == 400
    assert client.put(PROVIDERS + "/other", headers=admin, json=config()).status_code == 400
    assert data(client.get(PROVIDERS, headers=admin)) == before


def test_probe_demo_and_absent_key_never_issue_requests(client, login, monkeypatch):
    admin = login("admin")
    url = PROVIDERS + "/video_gen"
    mock_http(monkeypatch, lambda _: pytest.fail("本地演示和空密钥禁止联网"))
    assert not data(client.post(url + "/test", headers=admin))["ok"]
    data(client.put(url, headers=admin, json=config(provider_type="local_demo")))
    assert data(client.post(url + "/test", headers=admin)) == {
        "ok": True, "mode": "local_demo", "latency_ms": 0, "message": "本地演示引擎就绪"}


@pytest.mark.parametrize("outcome", [200, 401, 302, "timeout", "network"])
def test_probe_is_bounded_never_follows_redirects_or_echoes_secrets(client, login, monkeypatch, outcome):
    admin, key = login("admin"), uuid4().hex
    url = PROVIDERS + "/video_gen"
    data(client.put(url, headers=admin, json=config(api_key=key, extra_headers={"X-Project": "sample"})))
    calls = []

    def handle(request):
        calls.append(request)
        assert request.method == "GET" and request.headers["Authorization"] == "Bearer " + key
        assert request.headers["X-Project"] == "sample" and set(request.extensions["timeout"].values()) == {5}
        if outcome == "timeout":
            raise httpx.ReadTimeout(key, request=request)
        if outcome == "network":
            raise httpx.ConnectError(key, request=request)
        return httpx.Response(outcome, text=key, headers={"Location": "http://169.254.169.254/"})

    mock_http(monkeypatch, handle)
    response = client.post(url + "/test", headers=admin)
    result = data(response)
    assert len(calls) == 1 and key not in response.text
    assert result["ok"] is (outcome == 200) and result["latency_ms"] >= 0 and result["message"]
    if isinstance(outcome, int):
        assert result["status_code"] == outcome


def test_public_transport_refuses_mixed_dns_answers_and_pins_public_ip(monkeypatch):
    results = [(0, 0, 0, "", (address, 443)) for address in ("8.8.8.8", "169.254.169.254")]
    monkeypatch.setattr(ai_http.socket, "getaddrinfo", lambda *args, **kwargs: results)
    sent = []

    def transport(self, request):
        sent.append(request)
        return httpx.Response(200, content=b"ok")

    monkeypatch.setattr(httpx.HTTPTransport, "handle_request", transport)
    with ai_http.client(5) as http:
        with pytest.raises(ValueError):
            http.get("https://gateway.example.test/v1")
        assert not sent
        results.pop()
        assert http.get("https://gateway.example.test/v1").is_success
    assert sent[0].url.host == "8.8.8.8" and sent[0].headers["Host"] == "gateway.example.test"
    assert sent[0].extensions["sni_hostname"] == "gateway.example.test"


def photo_bytes(color):
    output = BytesIO()
    Image.new("RGB", (96, 72), color).save(output, format="PNG")
    return output.getvalue()


def upload(client, shop, color):
    return data(client.post(MERCHANT + "/assets/upload", headers=shop,
                            files={"file": ("实拍.png", photo_bytes(color), "image/png")}))


def test_six_screen_assets_are_signed_ordered_exact_slices_and_billed_once(client, login, idem):
    shop, other = login("coffee_direct"), login("window_oem")
    colors = [(34 * i, 255 - 25 * i, 15 * i) for i in range(1, 7)]
    screens = [{"heading": f"第{i}道工序", "copy": f"手工烘焙 {i} 分钟", "asset_id": upload(client, shop, color)["id"]}
               for i, color in enumerate(colors, start=1)]
    body = {"mode": "free", "title": "节日限定", "screens": screens, "price_label": "团购价 ¥68",
            "spec_key": "set_6_pages", "theme_style": "luxury_gold", "ref_asset_ids": [screens[-1]["asset_id"]]}
    headers = idem(shop)
    result = data(client.post(POSTERS, json=body, headers=headers))
    assert data(client.post(POSTERS, json=body, headers=headers)) == result
    assert data(client.get(POSTERS, headers=shop)) == [result]
    assert data(client.get(POSTERS, headers=other)) == []
    task = data(client.get(MERCHANT + "/tasks/" + result["task_id"], headers=shop))
    outputs = task["outputs"]
    assert len({item["asset_id"] for item in outputs}) == len(outputs) == 7
    assert [item["url"] for item in outputs] == [result["result_url"], *result["screen_urls"]]
    assert result["asset_id"] == outputs[0]["asset_id"] and task["quantity"] == 1
    assert [row["scene"] for row in task["ledgers"]] == ["charge"]
    sheet = Image.open(BytesIO(client.get(result["result_url"]).content))
    assert sheet.format == "PNG" and sheet.width >= 1080
    for index, url in enumerate(result["screen_urls"]):
        assert url.startswith("/media/") and "sig=" in url
        assert client.get(urlsplit(url).path).status_code == 403 and client.get(url, headers=other).status_code == 403
        screen = Image.open(BytesIO(client.get(url).content))
        w, h = screen.size
        assert screen.format == "PNG" and sheet.size == (w, h * 6)
        assert screen.getpixel((w // 2, h // 2)) == colors[index]
        assert not ImageChops.difference(screen, sheet.crop((0, index * h, w, (index + 1) * h))).getbbox()
    with core.transaction() as db:
        saved = db.get(Task, result["task_id"])
        assert all("?" not in item["url"] for item in saved.outputs)
    binding = data(client.post(GROUP + "/products/1/bind-detail-images", headers=shop,
                               json={"detail_images": result["screen_urls"]}))
    assert binding["detail_images"] == result["screen_urls"]


def test_four_rendered_themes_and_price_capsule_are_distinct():
    pages = [creative_media.poster("咖啡", "鲜奶拿铁", 1, theme_style=style)[2]
             for style in ("luxury_gold", "food_red", "fresh_craft", "tech_blue")]
    assert len({Image.open(BytesIO(page)).getpixel((0, 0)) for page in pages}) == 4
    regular = Image.open(BytesIO(pages[1]))
    priced = Image.open(BytesIO(creative_media.poster("咖啡", "鲜奶拿铁", 1, price_label="¥68")[2]))
    assert ImageChops.difference(regular, priced).getbbox() is not None


def test_screen_heading_and_copy_are_rendered_independently():
    def draw(heading, copy):
        page = creative_media.poster("手冲", "默认文案", 1, screens=[{"heading": heading, "copy": copy}])
        return Image.open(BytesIO(page[2]))

    first = draw("果香冷萃", "冰爽回甘")
    assert ImageChops.difference(first, draw("今日特调", "冰爽回甘")).getbbox()[3] < first.height // 3
    assert ImageChops.difference(first, draw("果香冷萃", "香气浓郁")).getbbox()[1] > first.height // 2


def test_invalid_screens_foreign_assets_and_video_are_rejected_before_charge(client, login):
    shop = login("coffee_direct")
    foreign = upload(client, login("window_oem"), "red")
    video = data(client.get(MERCHANT + "/assets?media_type=video", headers=shop))["items"][0]
    for bad in ({"screens": [{}] * 7}, {"screens": [{"asset_id": True}]}, {"theme_style": "purple"},
                {"screens": [{"asset_id": foreign["id"]}]}, {"screens": [{"asset_id": video["id"]}]}):
        assert client.post(POSTERS, headers=shop, json={**POSTER, "spec_key": "set_6_pages", **bad}).status_code in (400, 404)
    assert data(client.get(MERCHANT + "/tasks?app_code=ecom_detail", headers=shop))["total"] == 0


def test_six_screen_partial_write_failure_discards_every_file_and_refunds(client, login, monkeypatch):
    from app import matrix

    shop = login("coffee_direct")
    staged = []
    original = matrix.stage_asset

    def interrupt(*args):
        if len(staged) == 3:
            raise OSError("unexpected staging failure")
        asset = original(*args)
        staged.append(matrix.asset_path(asset))
        return asset

    monkeypatch.setattr(matrix, "stage_asset", interrupt)
    result = client.post(POSTERS, headers=shop, json={**POSTER, "spec_key": "set_6_pages"})
    assert result.status_code == 400 and len(staged) == 3 and not any(p.exists() for p in staged)
    task = data(client.get(MERCHANT + "/tasks/" + result.json()["data"]["task_id"], headers=shop))
    assert task["outputs"] == [] and task["refund_status"] == "full" and task["net_points"] == "0.00"
    failed = data(client.get(POSTERS, headers=shop))[0]
    assert failed["screen_urls"] == [] and failed["asset_id"] is None and not failed["result_url"]


def test_banner_local_images_reissued_and_other_merchants_rejected(client, login):
    owner = login("coffee_direct")
    photo = upload(client, owner, "orange")
    layout = {"components": [{"type": "banner", "props": {"items": [{"image_url": photo["url"]}]}}]}
    data(client.post(DESIGN + "/publish", headers=owner, json=layout))
    shop = data(client.get("/api/v1/customer/shop/1"))
    link = shop["schema"]["components"][0]["props"]["items"][0]["image_url"]
    assert "sig=" in link and client.get(link).content == photo_bytes("orange")
    assert client.put(DESIGN + "/draft", headers=login("window_oem"), json=layout).status_code == 404


def test_image_gateway_uses_saved_model_and_base64_result(client, login, monkeypatch):
    admin, shop, key = login("admin"), login("coffee_direct"), uuid4().hex
    data(client.put(PROVIDERS + "/image_gen", headers=admin, json=config(api_key=key, fallback_to_local_demo=False)))
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    calls = []

    def handle(request):
        calls.append(request)
        assert str(request.url) == "https://gateway.example.test/v1/images/generations"
        payload = json.loads(request.content)
        assert payload["model"] == "example-model" and POSTER["title"] in payload["prompt"]
        assert request.headers["Authorization"] == "Bearer " + key
        return httpx.Response(200, json={"data": [{"b64_json": b64encode(photo_bytes("cyan")).decode()}]})

    mock_http(monkeypatch, handle)
    response = client.post(POSTERS, headers=shop, json=POSTER)
    result = data(response)
    assert len(calls) == 1 and not result["screen_urls"] and key not in response.text
    assert Image.open(BytesIO(client.get(result["result_url"]).content)).getpixel((540, 700)) == (0, 255, 255)


@pytest.mark.parametrize("env,fallback,expected", [("dev", True, 200), ("dev", False, 400), ("prod", True, 400)])
def test_image_failure_only_falls_back_in_opted_in_development(client, login, monkeypatch, env, fallback, expected):
    admin, shop, key = login("admin"), login("coffee_direct"), uuid4().hex
    data(client.put(PROVIDERS + "/image_gen", headers=admin, json=config(api_key=key, fallback_to_local_demo=fallback)))
    monkeypatch.setenv("LAIKE_ENV", env)
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    mock_http(monkeypatch, lambda _: httpx.Response(502, text=key))
    reply = client.post(POSTERS, headers=shop, json=POSTER)
    assert reply.status_code == expected and key not in reply.text
    task = data(client.get(MERCHANT + "/tasks/" + reply.json()["data"]["task_id"], headers=shop))
    if expected == 400:
        assert task["status"] == "failed" and task["net_points"] == "0.00" and task["refund_status"] == "full"
    else:
        assert task["status"] == "completed" and client.get(task["result_url"]).content.startswith(b"\x89PNG")


def test_strict_production_or_disabled_provider_blocks_billing_before_submission(client, login, monkeypatch):
    admin, shop = login("admin"), login("coffee_direct")
    for env, enabled in (("prod", True), ("dev", False)):
        data(client.put(PROVIDERS + "/image_gen", headers=admin,
                        json=config(enabled=enabled, fallback_to_local_demo=False)))
        monkeypatch.setenv("LAIKE_ENV", env)
        assert client.post(POSTERS, headers=shop, json=POSTER).status_code == 503
        assert data(client.get(MERCHANT + "/tasks?app_code=ecom_detail", headers=shop))["total"] == 0


def test_key_remains_saved_but_cannot_follow_endpoint_to_another_host(client, login, monkeypatch):
    admin, key = login("admin"), uuid4().hex
    path = PROVIDERS + "/video_gen"
    saved = data(client.put(path, headers=admin, json=config(api_key=key, extra_headers={"X-Token": uuid4().hex})))
    switched = data(client.put(path, headers=admin, json=config(
        api_key=saved["api_key_masked"], base_url="https://other.example.test/v1")))
    assert switched["api_key_masked"] == saved["api_key_masked"] and switched["extra_headers"] == {}
    mock_http(monkeypatch, lambda _: pytest.fail("不得跨域转发旧密钥"))
    assert not data(client.post(path + "/test", headers=admin))["ok"]
    data(client.put(path, headers=admin, json=config()))
    with core.transaction() as db:
        assert ai_providers.get_runtime_provider(db, "video_gen")["api_key"] == key


@pytest.mark.parametrize("kind", ["bailian", "jimeng", "kling"])
def test_image_adapters_fetch_result_without_forwarding_authorization(monkeypatch, kind):
    key = uuid4().hex
    obj = "https://cdn.example.test/photo.png?sig=temporary"
    photo = photo_bytes("teal")
    calls = []

    def handle(request):
        calls.append(request.url.path)
        if request.url.host == "cdn.example.test":
            assert "authorization" not in request.headers and "X-Workspace" not in request.headers
            return httpx.Response(200, content=photo)
        assert request.headers["Authorization"] == "Bearer " + key
        assert request.headers["X-Workspace"] == "store"
        if request.method == "POST":
            if kind == "bailian":
                assert request.headers["X-DashScope-Async"] == "enable"
                return httpx.Response(200, json={"output": {"task_id": "job"}})
            if kind == "kling":
                return httpx.Response(200, json={"data": {"task_id": "job"}})
            return httpx.Response(200, json={"data": [{"url": obj}]})
        assert request.url.path.endswith("/job")
        if kind == "kling":
            response = {"data": {"task_status": "succeed", "task_result": {"images": [{"url": obj}]}}}
        else:
            response = {"output": {"task_status": "SUCCEEDED", "results": [{"url": obj}]}}
        return httpx.Response(200, json=response)

    mock_http(monkeypatch, handle)
    cfg = config(provider_type=kind, api_key=key, extra_headers={"X-Workspace": "store"})
    assert ai_inference.generate_image(cfg, "商品主图") == photo
    assert calls[-1] == "/photo.png" and len(calls) == (2 if kind == "jimeng" else 3)


def test_video_provider_uses_configured_model_with_original_pricing_and_private_download(client, login, monkeypatch):
    admin, shop = login("admin"), login("coffee_direct")
    asset = data(client.get(MERCHANT + "/assets?media_type=video", headers=shop))["items"][0]
    source = client.get(asset["url"]).content
    data(client.put(PROVIDERS + "/video_gen", headers=admin, json=config(
        provider_type="jimeng", api_key=uuid4().hex, default_model="configured-video")))
    monkeypatch.setenv("LAIKE_OFFLINE", "0")

    def handle(request):
        if request.method == "POST":
            assert request.url.path == "/v1/contents/generations/tasks"
            payload = json.loads(request.content)
            assert payload["model"] == "configured-video" and payload["duration"] == 5
            return httpx.Response(200, json={"id": "job1"})
        if request.url.host == "cdn.example.test":
            assert "authorization" not in request.headers
            return httpx.Response(200, content=source)
        return httpx.Response(200, json={"status": "succeeded", "content": {
            "video_url": "https://cdn.example.test/short.mp4"}})

    mock_http(monkeypatch, handle)
    created = data(client.post(VIDEO + "/creations", headers=shop, json={**POSTER, "duration_sec": 5}))
    assert client.get(created["result_url"]).content == source
    assert created["asset_id"] and created["charged_points"] == "50.00"


def test_video_gateway_error_document_is_never_published(client, login, monkeypatch):
    shop = login("coffee_direct")
    data(client.put(PROVIDERS + "/video_gen", headers=login("admin"), json=config(api_key=uuid4().hex)))
    monkeypatch.setenv("LAIKE_OFFLINE", "0")

    def handle(request):
        if request.method == "POST":
            return httpx.Response(200, json={"data": [{"url": "https://cdn.example.test/clip.mp4"}]})
        return httpx.Response(200, json={"message": "private-provider-error"})

    mock_http(monkeypatch, handle)
    reply = client.post(VIDEO + "/creations", headers=shop, json={**POSTER, "duration_sec": 5})
    assert reply.status_code == 400 and "private-provider-error" not in reply.text
    task = data(client.get(MERCHANT + "/tasks/" + reply.json()["data"]["task_id"], headers=shop))
    assert not task["outputs"] and task["net_points"] == "0.00"


def test_speech_provider_uses_saved_config_and_does_not_expose_key(client, login, monkeypatch):
    admin, shop, key = login("admin"), login("coffee_direct"), uuid4().hex
    data(client.put(PROVIDERS + "/llm_tts", headers=admin, json=config(api_key=key, default_model="speech-demo")))
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    calls = []

    def handle(request):
        assert request.url.path == "/v1/audio/speech" and request.headers["Authorization"] == "Bearer " + key
        calls.append(json.loads(request.content))
        return httpx.Response(200, content=b"RIFFtestWAVE")

    mock_http(monkeypatch, handle)
    path = MERCHANT + "/digital-human"
    avatar = data(client.get(path + "/avatars", headers=shop))[0]
    project = data(client.post(path + "/projects", headers=shop, json={
        "avatar_id": avatar["id"], "script_text": "新品推荐", "speed": 1, "volume": 100}))
    result = client.post(f"{path}/projects/{project['id']}/voice", headers=shop)
    assert data(result)["status"] == "voiced" and key not in result.text
    assert len(calls) == 1 and calls[0]["model"] == "speech-demo" and calls[0]["input"] == "新品推荐"
