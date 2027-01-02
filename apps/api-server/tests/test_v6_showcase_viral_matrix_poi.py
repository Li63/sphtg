"""v6 merchant workflows, with isolated SQLite copies and stubbed text inference."""
import csv
import io
import json
import sqlite3
from contextlib import closing
from datetime import timedelta
from uuid import uuid4

import httpx
import pytest
from sqlalchemy import func, inspect, select
from sqlalchemy.orm import Session

from app import ai_http, core, creative_catalog, main, matrix_publish
from app.assets import Reference
from app.billing_models import MerchantLedger
from app.creative_catalog import CatalogSeed, CreativeTemplate
from app.group_buy_content import Poi, PublishTask
from app.matrix_models import Account, PublishItem, PublishRecord
from app.viral_clone import ViralStudio

M = "/api/v1/merchant"
GB = M + "/group-buy"
MATRIX = M + "/matrix"
QUICK = MATRIX + "/publish/quick"
VIRAL = M + "/viral-clone"
GALLERY = M + "/creative/showcase"
EXPERTS = ("boss_ip", "pain_contrast", "local_review", "high_ticket_edu", "promo_flash")
CONTEXT = {
    "merchant_industry": "餐饮", "merchant_store_name": "河畔咖啡", "merchant_product": "桂花拿铁",
    "merchant_selling_points": "可选燕麦奶", "target_audience": "上班族",
}


def data(response):
    assert response.status_code == 200, response.text
    body = response.json()
    assert body["code"] == 0, body
    return body["data"]


def upload(client, headers, image=False):
    file = ("menu.png", b"menu", "image/png") if image else ("shop.mp4", b"video", "video/mp4")
    return data(client.post(M + "/assets/upload", headers=headers, files={"file": file}))["id"]


def bind(client, headers, nickname="河畔总店", platform="channels"):
    qr = data(client.post(MATRIX + "/accounts/qr", headers=headers, json={"platform": platform}))
    account = data(client.post(MATRIX + "/accounts/bind-confirm", headers=headers,
                               json={"qr_id": qr["qr_id"], "nickname": nickname}))
    assert not account["has_cookie"] and account["cookie_status"] == "unbound"
    return account["id"]


@pytest.fixture(autouse=True)
def offline_adapters(monkeypatch):
    monkeypatch.setattr(matrix_publish, "qr_image", lambda _: None)
    monkeypatch.setattr(ai_http, "PublicTransport", lambda **kwargs: pytest.fail("unexpected outbound HTTP"))


@pytest.fixture
def gallery_root(tmp_path, monkeypatch):
    root = tmp_path / "isolated_showcase"
    monkeypatch.setattr(creative_catalog, "SHOWCASE", root)
    return root


def test_showcase_static_media_is_public_but_manifest_is_merchant_only(gallery_root, client, login):
    owner = login("coffee_direct")
    assert gallery_root.is_dir()
    fallback = data(client.get(GALLERY, headers=owner))["items"]
    assert len(fallback) == 8 and {x["app_code"] for x in fallback} == {
        "product_image", "promo_image", "ecom_detail", "shop_review", "short_drama", "video_gen",
        "digital_human", "viral_clone",
    }
    assert client.get(GALLERY).status_code == 401
    assert client.get(GALLERY, headers=login("admin")).status_code == 403
    cases = gallery_root / "cases"
    cases.mkdir()
    (cases / "store.mp4").write_bytes(b"preview")
    (cases / "store.jpg").write_bytes(b"cover")
    manifest = gallery_root / "manifest.json"
    item = {"id": "example", "app_code": "shop_review", "category": "餐饮美食", "title": "招牌菜",
            "media_type": "video", "media_url": "/showcase/cases/store.mp4",
            "cover_url": "/showcase/cases/store.jpg", "prompt_hint": "出锅特写", "provider_label": "演示"}
    entries = [dict(item, system_prompt="internal"), dict(item, media_url="/media/1/private.mp4")]
    for raw in (entries, {"items": entries}):
        manifest.write_text(json.dumps(raw), encoding="utf-8-sig")
        assert data(client.get(GALLERY, headers=owner)) == {"items": [item]}
    assert client.get("/showcase/manifest.json").status_code == 404
    assert client.get(item["cover_url"]).content == b"cover"
    assert client.get(item["media_url"], headers={"Range": "bytes=0-2"}).content == b"pre"
    assert client.put(item["media_url"], content=b"overwritten").status_code == 405
    assert client.get(item["media_url"]).content == b"preview"
    manifest.write_text("{", encoding="utf-8")
    assert len(data(client.get(GALLERY, headers=owner))["items"]) == 8


def test_catalog_v4_covers_and_admin_video_round_trip(client, login):
    admin, owner = login("admin"), login("coffee_direct")
    url = "/api/v1/admin/templates"
    templates = data(client.get(url, headers=admin))
    assert len(templates) == 108
    covers = {}
    for row in templates:
        key = (row["app_code"], row["category"])
        cover = row["cover_url"]
        assert cover.startswith("/showcase/covers/") and cover.endswith(".jpg")
        assert covers.setdefault(key, cover) == cover
    assert len(set(covers.values())) >= 6
    custom = {"title": "新探店", "app_code": "shop_review", "system_prompt": "内部拍摄说明",
              "cover_url": "/showcase/cases/shop_review_demo.jpg", "sample_video_url": "/showcase/cases/a.mp4"}
    created = data(client.post(url, headers=admin, json=custom))
    assert created["sample_video_url"] == custom["sample_video_url"]
    changes = {"cover_url": "/showcase/covers/food.jpg", "sample_video_url": "/showcase/cases/shop_review_demo.mp4"}
    updated = data(client.put(f"{url}/{created['id']}", headers=admin, json=changes))
    assert updated["system_prompt"] == custom["system_prompt"]
    public = client.get(M + "/creative/shop_review/templates", headers=owner)
    assert "system_prompt" not in public.text and custom["system_prompt"] not in public.text
    assert all(data(public)[-1][k] == v for k, v in changes.items())
    exported = data(client.get(url + "/export", headers=admin))["items"][-1]
    assert all(exported[k] == v for k, v in changes.items())


def assert_rewrite(item):
    report = item["analysis_json"]
    assert set(report) == {"hook_3s", "structure_steps", "emotion_rhythm", "conversion_points", "rewrite_strategy"}
    assert all(report.values())
    assert all(isinstance(report[k], list) for k in ("structure_steps", "conversion_points"))
    assert 0 < len(item["enhanced_text"]) <= item["word_count"]
    assert item["publish_title"] and item["publish_topics"] and item["status"] == "enhanced"


def test_expert_metadata_grant_and_five_offline_rewrites(client, login, idem):
    owner = login("coffee_direct")
    url = VIRAL + "/prompt-templates"
    experts = data(client.get(url, headers=owner))
    assert {e["key"] for e in experts} == set(EXPERTS) and len(experts) == 5
    assert all(set(e) == {"key", "name", "scene", "style_tag", "desc"} and all(e.values()) for e in experts)
    scripts = set()
    for key in EXPERTS:
        studio = data(client.post(VIRAL + "/studios", headers=owner, json={
            **CONTEXT, "prompt_template_key": key, "word_count": 140,
            "original_text": "最好喝的拿铁怎么选？第一步，试试不同的奶。电话 13812345678。",
        }))
        path = VIRAL + f"/studios/{studio['id']}"
        headers = idem(owner)
        result = data(client.post(path + "/enhance", headers=headers))
        assert data(client.post(path + "/enhance", headers=headers)) == result
        assert_rewrite(result)
        assert all(v in result["enhanced_text"] for v in CONTEXT.values())
        assert "13812345678" not in str(result["analysis_json"]) and "最好" not in result["enhanced_text"]
        scripts.add(result["enhanced_text"])
    assert len(scripts) == 5
    assert client.post(VIRAL + "/studios", headers=owner, json={"prompt_template_key": "unknown"}).status_code == 400
    with core.transaction() as db:
        db.get(core.Merchant, 1).grant(["matrix"])
    assert client.get(url, headers=owner).status_code == 403


def test_share_text_is_a_local_hint_never_a_subtitle_download(client, login, monkeypatch):
    owner = login("coffee_direct")
    monkeypatch.setattr("socket.getaddrinfo", lambda *_a, **_k: pytest.fail("share text must not trigger DNS"))
    for value in ("3.58 复制打开抖音，看看【阿林的作品】临街门窗如何隔音？ https://v.douyin.com/demo/",
                  "临街门窗如何隔音？ http://127.0.0.1/private"):
        studio = data(client.post(VIRAL + "/studios", headers=owner, json={
            "source_mode": "douyin_url", "source_url": value}))
        result = data(client.post(VIRAL + f"/studios/{studio['id']}/extract", headers=owner))
        assert "临街门窗" in result["original_text"] and "http" not in result["original_text"]
        assert result["extract_tip"] and "上传" in result["extract_tip"]


@pytest.mark.parametrize("provider", ["openai_compat", "bailian"])
def test_real_text_adapters_are_mocked_and_enforce_speech_limits(client, login, idem, monkeypatch, provider):
    admin, owner = login("admin"), login("coffee_direct")
    dashscope = provider == "bailian"
    base = "https://provider.example.test/" + ("api/v1" if dashscope else "v1")
    config = {"provider_type": provider, "base_url": base, "default_model": "qwen-flash",
              "api_key": uuid4().hex, "enabled": True, "fallback_to_local_demo": False}
    data(client.put("/api/v1/admin/ai-providers/llm_tts", headers=admin, json=config))
    studio = data(client.post(VIRAL + "/studios", headers=owner, json={
        "original_text": "换一种奶，风味有什么不同？", "word_count": 36,
    }))
    calls = []
    answer = {"analysis_json": {"hook_3s": "口味怎么选", "structure_steps": ["提出问题", "现场比较"],
                                "emotion_rhythm": "好奇到认同", "conversion_points": ["到店试饮"],
                                "rewrite_strategy": "展示两杯的差异"},
              "enhanced_text": "【切镜头】旁白：来河畔咖啡试试。最好喝 13812345678。" + "慢慢品尝。" * 10,
              "publish_title": "新鲜试饮", "publish_topics": ["同城", "咖啡"]}

    def handler(request):
        calls.append(request)
        content = json.dumps(answer, ensure_ascii=False)
        response = {"choices": [{"message": {"content": content}}]}
        return httpx.Response(200, json={"output": response} if dashscope else response)

    monkeypatch.setattr(ai_http, "PublicTransport", lambda **kwargs: httpx.MockTransport(handler))
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    path = VIRAL + f"/studios/{studio['id']}/enhance"
    headers = idem(owner)
    form = {**CONTEXT, "prompt_template_key": "local_review"}
    result = data(client.post(path, headers=headers, json=form))
    assert data(client.post(path, headers=headers, json=form)) == result and len(calls) == 1
    request = calls[0]
    assert str(request.url) == base + ("/services/aigc/text-generation/generation" if dashscope else "/chat/completions")
    assert request.extensions["timeout"]["read"] == 25
    payload = json.loads(request.content)
    assert payload["model"] == config["default_model"]
    messages = payload.get("input", payload)["messages"]
    assert messages[0]["role"] == "system" and all(v in messages[1]["content"] for v in CONTEXT.values())
    assert_rewrite(result)
    assert result["analysis_json"] == answer["analysis_json"] and result["publish_title"] == "新鲜试饮"
    assert "138****5678" in result["enhanced_text"]
    assert not any(s in result["enhanced_text"] for s in ("旁白", "切镜头", "最好", "13812345678"))
    assert messages[0]["content"] not in str(result) and config["api_key"] not in str(result)


@pytest.mark.parametrize("allow_fallback", [True, False])
def test_failed_model_fallback_or_exact_refund(client, login, idem, monkeypatch, allow_fallback):
    owner = login("coffee_direct")
    config = {"provider_type": "openai_compat", "base_url": "https://provider.example.test/v1",
              "default_model": "qwen-plus", "api_key": uuid4().hex, "fallback_to_local_demo": allow_fallback}
    data(client.put("/api/v1/admin/ai-providers/llm_tts", headers=login("admin"), json=config))
    calls = []

    def timeout(request):
        calls.append(request)
        raise httpx.ReadTimeout("private upstream data")

    monkeypatch.setattr(ai_http, "PublicTransport", lambda **kwargs: httpx.MockTransport(timeout))
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    studio = data(client.post(VIRAL + "/studios", headers=owner, json={**CONTEXT, "original_text": "怎么选拿铁？"}))
    headers = idem(owner)
    results = [client.post(VIRAL + f"/studios/{studio['id']}/enhance", headers=headers) for _ in range(2)]
    assert len(calls) == 1 and results[0].json()["data"] == results[1].json()["data"]
    assert "private upstream data" not in results[0].text
    if allow_fallback:
        assert_rewrite(data(results[0]))
        assert "桂花拿铁" in data(results[0])["enhanced_text"]
    else:
        assert results[0].status_code == 400
        task = data(client.get(M + "/tasks/" + results[0].json()["data"]["task_id"], headers=owner))
        assert task["status"] == "failed" and task["refund_status"] == "full" and task["net_points"] == "0.00"


def test_browser_session_is_write_only_and_quick_publish_is_atomic(client, login, idem, monkeypatch):
    owner, other = login("coffee_direct"), login("window_oem")
    account, second = bind(client, owner), bind(client, owner, "公园分店", "douyin")
    foreign = bind(client, other)
    video = upload(client, owner)
    path = MATRIX + f"/accounts/{account}"
    session = path + "/browser-session"
    secret = uuid4().hex
    body = {"auth_mode": "browser_cookie", "browser_profile_name": "default_chrome",
            "cookie_text": json.dumps([{"name": "demo", "value": secret}])}
    assert client.put(session, headers=other, json=body).status_code == 404
    assert client.delete(path, headers=other).status_code == 404
    saved = data(client.put(session, headers=idem(owner), json=body))
    assert saved["has_cookie"] and saved["cookie_status"] == "saved" and saved["cookie_updated_at"]
    assert saved["browser_profile_name"] == "default_chrome" and saved["auth_mode"] == "browser_cookie"
    for result in (saved, data(client.get(MATRIX + "/accounts", headers=owner)),
                   data(client.post(path + "/check", headers=owner)),
                   data(client.patch(path, headers=owner, json={"remark": "已确认"}))):
        assert secret not in str(result) and "cookie_blob" not in str(result) and "cookie_text" not in str(result)
    with Session(core.engine) as db:
        blob = db.get(Account, account).cookie_blob
        assert blob and secret not in blob
        assert all(secret not in str(r.payload) for r in db.scalars(select(core.Receipt)))

    poi = data(client.get(GB + "/pois", headers=owner))["items"][0]
    poi = data(client.put(GB + f"/pois/{poi['id']}", headers=owner, json={"miniapp_path": "pages/shop/index"}))
    foreign_poi = data(client.get(GB + "/pois", headers=other))["items"][0]
    form = {"asset_id": video, "title": "双人手冲", "description": "周末到店",
            "account_ids": [account, second], "hashtags": ["#同城", "同城", "咖啡"], "poi_id": poi["id"],
            "product_id": 1, "external_video_url": "https://channels.weixin.qq.com/demo"}
    assert "X-Idempotency-Key" in client.post(QUICK, headers=owner, json=form).json()["message"]
    for invalid in ({"account_ids": []}, {"account_ids": [account] * 21}, {"account_ids": [account, account]},
                    {"account_ids": [account, foreign]}, {"asset_id": upload(client, other)},
                    {"asset_id": upload(client, owner, image=True)}, {"poi_id": foreign_poi["id"]},
                    {"product_id": 2}, {"publish_mode": "live"}, {"external_video_url": "file:///invalid"}):
        assert client.post(QUICK, headers=idem(owner), json={**form, **invalid}).status_code in (400, 404, 422)
    queue = dict(form, publish_mode="browser_rpa")
    rejected = client.post(QUICK, headers=idem(owner), json=queue)
    assert rejected.status_code == 400 and "请先为该账号保存浏览器登录态 Cookie" in rejected.json()["message"]
    assert data(client.get(MATRIX + "/publish-items", headers=owner))["total"] == 0
    assert data(client.get(MATRIX + "/publish/records", headers=owner))["total"] == 0

    monkeypatch.setattr("subprocess.Popen", lambda *_a, **_k: pytest.fail("unexpected browser process"))
    headers = idem(owner)
    result = data(client.post(QUICK, headers=headers, json=form))
    assert data(client.post(QUICK, headers=headers, json=form)) == result
    assert client.post(QUICK, headers=headers, json=dict(form, title="变更")).status_code == 409
    assert result["publish_mode"] == "demo" and result["total_accounts"] == result["success_count"] == 2
    assert result["queued_count"] == 0 and [r["account_id"] for r in result["records"]] == [account, second]
    assert len({r["item_id"] for r in result["records"]}) == 1
    for record in result["records"]:
        assert record["status"] == "success" and record["hashtags"] == ["同城", "咖啡"]
        assert all(record[k] == poi[k] for k in ("poi_name", "poi_link", "miniapp_path"))
        assert record["external_video_url"] == form["external_video_url"] and record["product_id"] == 1
    queue["account_ids"] = [account]
    queued = data(client.post(QUICK, headers=idem(owner), json=queue))
    assert queued["queued_count"] == 1 and queued["success_count"] == 0
    assert queued["records"][0]["status"] == "queued_browser_rpa"
    records = data(client.get(MATRIX + "/publish/records?status=queued_browser_rpa", headers=owner))
    assert records["items"] == queued["records"] and secret not in str(records) and "cookie_blob" not in str(records)
    dashboard = data(client.get(M + "/workspace", headers=owner))["boss_dashboard"]
    assert dashboard["matrix_publish_count"] == 3
    assert dashboard["matrix_demo_count"] == 2 and dashboard["matrix_queued_count"] == 1
    assert all(item["provider"] == "mock" for item in dashboard["recent_publishes"])
    step = next(item for item in dashboard["action_checklist"] if item["key"] == "quick_publish")
    assert step["done"] and "演练" in step["title"] and "未外发" in step["metric"]
    isolated = data(client.get(M + "/workspace", headers=other))["boss_dashboard"]
    assert isolated["matrix_demo_count"] == isolated["matrix_queued_count"] == 0
    with Session(core.engine) as db:
        assert db.scalar(select(func.count()).select_from(PublishItem)) == 2
        assert db.scalar(select(func.count()).select_from(PublishRecord)) == 3
        assert db.scalar(select(func.count()).select_from(Reference).filter_by(kind="publish_item", asset_id=video)) == 2
    cleared = data(client.put(session, headers=owner, json={"clear_cookie": True}))
    assert not cleared["has_cookie"] and cleared["cookie_status"] == "unbound" and not cleared["cookie_updated_at"]
    assert client.post(QUICK, headers=idem(owner), json=queue).status_code == 400
    data(client.put(session, headers=owner, json=body))
    removed = data(client.delete(path, headers=owner))
    assert removed["status"] == "unbound" and not removed["has_cookie"] and "cookie_blob" not in removed
    with Session(core.engine) as db:
        assert db.get(Account, account).cookie_blob == ""
    assert client.post(QUICK, headers=idem(owner), json=form).status_code == 404


def test_pending_plan_blocks_unbind_and_snapshots_omit_cookie(client, login, idem):
    h = login("coffee_direct")
    account = bind(client, h)
    path = MATRIX + f"/accounts/{account}"
    secret = uuid4().hex
    data(client.put(path + "/browser-session", headers=h, json={"cookie_text": secret}))
    group = data(client.post(MATRIX + "/publish-item-groups", headers=h, json={"name": "周末活动"}))
    data(client.post(MATRIX + "/publish-items", headers=h, json={
        "group_id": group["id"], "media_type": "video", "asset_ids": [upload(client, h)],
        "platforms": ["channels"], "title": "新活动"}))
    plan = data(client.post(MATRIX + "/publish/plans", headers=idem(h), json={
        "name": "活动预告", "account_select_mode": "accounts", "account_ids": [account], "item_group_id": group["id"],
        "schedule_type": "once", "run_at": (core.now() + timedelta(days=2)).isoformat(),
        "daily_target": 1, "total_target": 1}))
    assert secret not in str(plan) and "cookie_blob" not in str(plan)
    assert client.delete(path, headers=h).status_code == 400
    assert data(client.get(MATRIX + "/accounts", headers=h))["items"][0]["has_cookie"]


def test_workspace_billing_month_recent_activity_and_dynamic_checklist(client, login, idem):
    h, other = login("coffee_direct"), login("window_oem")
    url = M + "/workspace"
    initial = data(client.get(url, headers=h))
    assert {"period_charged_points", "merchant", "onboarding_steps", "asset_stats", "trends"} <= initial.keys()
    before = initial["boss_dashboard"]
    assert before["total_charged_points"] == "1440.00" and before["total_refunded_points"] == "960.00"
    assert before["total_net_points"] == before["month_net_points"] == "480.00"
    assert before["group_buy_order_count"] == before["group_buy_poi_count"] == before["group_buy_product_count"] == 1
    assert before["group_buy_verified_count"] == before["matrix_publish_count"] == 0
    assert [step["key"] for step in before["action_checklist"]] == [
        "shop_design", "group_buy_products", "content_assets", "matrix_accounts", "quick_publish"]
    assert not next(step["done"] for step in before["action_checklist"] if step["key"] == "quick_publish")
    with core.transaction() as db:
        charge = db.scalar(select(MerchantLedger).filter_by(merchant_id=1, scene="charge"))
        charge.created_at = (core.now().replace(day=1) - timedelta(days=1)).isoformat()
        merchant = db.get(core.Merchant, 1)
        merchant.expires_at = (core.now() + timedelta(days=12)).isoformat()
        merchant.used_bytes = merchant.storage_limit_mb * core.MB // 8
    changed = data(client.get(url, headers=h))["boss_dashboard"]
    assert changed["total_net_points"] == "480.00" and changed["month_net_points"] == "-960.00"
    assert changed["days_remaining"] == 12 and changed["storage_usage_pct"] == 12.5

    data(client.post(M + "/shop-design/publish", headers=h))
    data(client.post(GB + "/verify/voucher", headers=h, json={"store_id": 1, "voucher_code": "V-COFFEE-001"}))
    video = upload(client, h)
    account = bind(client, h)
    data(client.put(MATRIX + f"/accounts/{account}/browser-session", headers=h, json={"cookie_text": uuid4().hex}))
    studio = data(client.get(VIRAL + "/studios", headers=h))[0]
    for index in range(6):
        data(client.post(VIRAL + f"/studios/{studio['id']}/extract", headers=idem(h)))
        data(client.post(QUICK, headers=idem(h), json={"asset_id": video, "account_ids": [account], "title": f"视频{index}"}))
    dashboard = data(client.get(url + "?range=30d&keyword=no-app", headers=h))["boss_dashboard"]
    assert dashboard["matrix_account_count"] == dashboard["matrix_cookie_ready_count"] == 1
    assert dashboard["matrix_publish_count"] == 6 and dashboard["group_buy_verified_count"] == 1
    assert all(step["done"] and step["metric"] and step["path"].startswith("/merchant/")
               for step in dashboard["action_checklist"])
    records = dashboard["recent_publishes"]
    assert [r["title"] for r in records] == [f"视频{i}" for i in range(5, 0, -1)]
    assert all(r["account_name"] == "河畔总店" and r["platform"] == "channels" for r in records)
    tasks = data(client.get(M + "/tasks?page_size=5", headers=h))["items"]
    keys = {"task_id", "app_code", "title", "status", "charged_points", "created_at"}
    assert dashboard["recent_tasks"] == [{k: task[k] for k in keys} for task in tasks]
    isolated = data(client.get(url, headers=other))["boss_dashboard"]
    assert isolated["total_charged_points"] == "0.00" and not isolated["recent_publishes"]
    assert isolated["matrix_cookie_ready_count"] == isolated["group_buy_verified_count"] == 0


def test_poi_category_crud_filters_summary_and_employee_csv(client, login):
    h, other = login("coffee_direct"), login("window_oem")
    categories = GB + "/poi-categories"
    pois = GB + "/pois"
    cat = data(client.post(categories, headers=h, json={"name": "甜品", "sort_order": -1}))
    assert data(client.get(categories, headers=h))["items"][0] == cat
    assert client.post(categories, headers=h, json={"name": "甜品"}).status_code == 409
    foreign = data(client.post(categories, headers=other, json={"name": "甜品"}))
    category_url = f"{categories}/{cat['id']}"
    assert client.put(category_url, headers=other, json={"enabled": False}).status_code == 404
    assert client.delete(category_url, headers=other).status_code == 404
    original = data(client.get(pois, headers=h))
    store = original["items"][0]["store_id"]
    body = {"poi_name": "茶点体验", "store_id": store, "category_id": cat["id"], "sort_order": -2,
            "poi_link": "pages/product/product?id=1", "miniapp_path": "pages/product/product?id=1",
            "description": "堂食,仅限周末", "remark": "午后限定", "product_id": 1,
            "cover_image_url": "/showcase/covers/bakery.jpg"}
    for bad in ({"poi_link": "javascript:alert(1)"}, {"poi_link": "pages/../private"},
                {"poi_link": "https://"}, {"miniapp_path": "https://unrelated.test"},
                {"category_id": foreign["id"]}, {"product_id": 2}):
        assert client.post(pois, headers=h, json={**body, **bad}).status_code in (400, 404)
    row = data(client.post(pois, headers=h, json=body))
    assert row["category"] == cat["name"] and all(row[k] == v for k, v in body.items())
    url = f"{pois}/{row['id']}"
    assert client.put(url, headers=other, json={"enabled": False}).status_code == 404
    assert client.delete(url, headers=other).status_code == 404
    assert client.delete(category_url, headers=h).status_code == 400
    data(client.put(category_url, headers=h, json={"name": "周末茶点", "enabled": False}))
    for link in ("http://example.test/poi", "https://example.test/shop", "weixin://dl/business/?t=demo"):
        updated = data(client.put(url, headers=h, json={"enabled": False, "poi_link": link}))
        assert updated["poi_link"] == link and updated["category"] == "周末茶点" and updated["updated_at"]
    filters = {"store_id": store, "category_id": cat["id"], "category": "周末茶点", "enabled": "false",
               "keyword": "午后限定", "page_size": 1}
    result = data(client.get(pois, headers=h, params=filters))
    assert result["total"] == 1 and result["items"] == [updated]
    assert result["summary"] == {**original["summary"], "total": original["total"] + 1, "disabled": 1,
                                  "updated_today": original["summary"]["updated_today"] + 1}
    assert data(client.get(pois, headers=h, params=dict(filters, enabled="true")))["total"] == 0
    assert data(client.get(pois, headers=h, params={"enabled": "", "category_id": ""}))["total"] == 2
    assert data(client.get(pois, headers=other, params={"keyword": "茶点体验"}))["total"] == 0

    def employee(permissions):
        path = M + "/settings/staff"
        staff = data(client.post(path, headers=h, json={"name": permissions[0], "permissions": permissions}))
        token = data(client.post(f"{path}/{staff['id']}/token", headers=h))["access_token"]
        return {"Authorization": "Bearer " + token}

    export = pois + "/export-csv"
    viewer = employee(["view"])
    assert client.get(pois, headers=viewer).status_code == 200
    assert client.get(export, headers=viewer).status_code == 403
    response = client.get(export, headers=employee(["export"]), params=filters)
    assert response.headers["content-type"].startswith("text/csv") and response.content.startswith(b"\xef\xbb\xbf")
    rows = list(csv.reader(io.StringIO(response.content.decode("utf-8-sig"))))
    assert rows[0] == ["挂载名称", "挂载分类", "挂载链接", "小程序路径", "说明", "状态", "更新时间"]
    assert rows[1:] == [["茶点体验", "周末茶点", link, body["miniapp_path"], body["description"],
                        "已停用", updated["updated_at"]]]
    assert data(client.delete(url, headers=h))["deleted"]
    assert data(client.delete(category_url, headers=h))["deleted"]
    assert data(client.get(pois, headers=h))["summary"] == original["summary"]


def test_mount_external_wechat_links_and_platform_assets(client, login, idem):
    h, other = login("coffee_direct"), login("window_oem")
    poi = data(client.get(GB + "/pois", headers=h))["items"][0]
    url = GB + "/publish-tasks"
    video = upload(client, h)
    link = "https://channels.weixin.qq.com/platform/post/123"
    form = {"poi_id": poi["id"], "video_url": link}
    assert client.post(url, headers=idem(other), json=form).status_code == 404
    for invalid in ({"video_url": "javascript:invalid"}, {"video_url": "pages/product/index"},
                    {"video_url": "https://"}, {"asset_id": video}, {"video_id": 1}, {"video_task_id": "mixed"},
                    {"product_id": 2}, {"mount_mode": "platform_video"}):
        assert client.post(url, headers=idem(h), json={**form, **invalid}).status_code in (400, 404)
    headers = idem(h)
    external = data(client.post(url, headers=headers, json=form))
    assert external == data(client.post(url, headers=headers, json=form))
    assert external["asset_id"] is None and external["mount_mode"] == "external_video_link" and external["video_url"] == link
    custom = data(client.post(url, headers=idem(h), json=dict(
        form, video_url="weixin://channels/feed/888", product_id=1, title="挂载到店套餐", mount_mode="external_video_link")))
    assert custom["product_id"] == 1 and custom["asset_id"] is None
    local = {"poi_id": poi["id"], "asset_id": video}
    platform = data(client.post(url, headers=idem(h), json=local))
    assert platform["mount_mode"] == "platform_video" and platform["video_url"] == "" and platform["asset_id"] == video
    with Session(core.engine) as db:
        refs = list(db.scalars(select(Reference).filter_by(kind="group_buy_publish")))
        assert len(refs) == 1 and refs[0].ref_id == str(platform["id"])
    poi_url = GB + f"/pois/{poi['id']}"
    assert client.delete(poi_url, headers=h).status_code == 400
    data(client.put(poi_url, headers=h, json={"enabled": False}))
    for request in (form, local):
        assert client.post(url, headers=idem(h), json=request).status_code == 400
    assert data(client.get(url, headers=h))["total"] == 3
    assert data(client.get(url, headers=other))["total"] == 0


def test_v5_sqlite_upgrade_is_repeatable_and_preserves_data_and_constraints(client, login, idem, tmp_path):
    h = login("coffee_direct")
    account = bind(client, h)
    video = upload(client, h)
    poi = data(client.get(GB + "/pois", headers=h))["items"][0]
    url = GB + "/publish-tasks"
    original = data(client.post(url, headers=idem(h), json={"poi_id": poi["id"], "asset_id": video, "title": "原成片"}))
    studio = data(client.get(VIRAL + "/studios", headers=h))[0]
    # Only reconstruct the pre-upgrade schema in the fixture's disposable copy.
    assert (tmp_path / "test.db").samefile(core.engine.url.database)
    with closing(sqlite3.connect(tmp_path / "test.db")) as conn, conn:
        conn.executescript("""
            CREATE TABLE legacy_pois (
                id INTEGER PRIMARY KEY, merchant_id INTEGER NOT NULL REFERENCES merchants(id),
                created_at VARCHAR NOT NULL, store_id INTEGER NOT NULL REFERENCES group_buy_stores(id),
                poi_name VARCHAR NOT NULL, category VARCHAR NOT NULL, poi_link VARCHAR NOT NULL, address VARCHAR NOT NULL);
            INSERT INTO legacy_pois SELECT id, merchant_id, created_at, store_id, poi_name, category, poi_link, address
                FROM group_buy_pois;
            CREATE TABLE legacy_tasks (
                id INTEGER PRIMARY KEY, merchant_id INTEGER NOT NULL REFERENCES merchants(id), created_at VARCHAR NOT NULL,
                agent_id INTEGER REFERENCES agents(id), task_id VARCHAR NOT NULL UNIQUE,
                poi_id INTEGER NOT NULL REFERENCES group_buy_pois(id), product_id INTEGER REFERENCES group_buy_products(id),
                asset_id INTEGER NOT NULL REFERENCES assets(id), title VARCHAR NOT NULL, content VARCHAR NOT NULL,
                status VARCHAR NOT NULL, provider VARCHAR NOT NULL);
            INSERT INTO legacy_tasks SELECT id, merchant_id, created_at, agent_id, task_id, poi_id, product_id,
                asset_id, title, content, status, provider FROM group_buy_publish_tasks;
            DROP TABLE group_buy_publish_tasks;
            DROP TABLE group_buy_pois;
            DROP TABLE group_buy_poi_categories;
            ALTER TABLE legacy_pois RENAME TO group_buy_pois;
            ALTER TABLE legacy_tasks RENAME TO group_buy_publish_tasks;
            CREATE INDEX legacy_tasks_merchant ON group_buy_publish_tasks (merchant_id);
            DELETE FROM creative_catalog_seeds WHERE version=4;
            UPDATE creative_templates SET cover_url=CASE WHEN id=1 THEN '/original.jpg' ELSE '' END;
            ALTER TABLE creative_templates DROP COLUMN sample_video_url;
        """)
        for table, columns in {
            "matrix_accounts": ("auth_mode", "browser_profile_name", "cookie_blob", "cookie_updated_at", "cookie_status"),
            "viral_clone_studios": ("prompt_template_key", *CONTEXT, "analysis_json"),
        }.items():
            for name in columns:
                conn.execute(f"ALTER TABLE {table} DROP COLUMN {name}")
    main.initialize()
    main.initialize()
    schema = inspect(core.engine)
    tasks = PublishTask.__tablename__
    assert next(c for c in schema.get_columns(tasks) if c["name"] == "asset_id")["nullable"]
    assert "legacy_tasks_merchant" in {i["name"] for i in schema.get_indexes(tasks)}
    assert len(schema.get_foreign_keys(tasks)) == 5
    assert any(u["column_names"] == ["task_id"] for u in schema.get_unique_constraints(tasks))
    with Session(core.engine) as db:
        assert db.connection().exec_driver_sql("PRAGMA foreign_key_check").all() == []
        assert db.get(CatalogSeed, 4)
        assert db.get(CreativeTemplate, 1).cover_url == "/original.jpg"
        templates = db.scalars(select(CreativeTemplate)).all()
        assert len(templates) == 108 and all(t.cover_url and t.sample_video_url == "" for t in templates)
        saved = db.get(Account, account)
        assert saved.nickname == "河畔总店" and not saved.has_cookie and saved.auth_mode == "demo"
        draft = db.get(ViralStudio, studio["id"])
        assert draft.original_text == studio["original_text"] and draft.prompt_template_key == "boss_ip"
        assert draft.analysis_json == {} and all(getattr(draft, key) == "" for key in CONTEXT)
        location = db.get(Poi, poi["id"])
        assert location.category_id and location.enabled and location.updated_at == location.created_at
        old = db.get(PublishTask, original["id"])
        assert old.asset_id == video and old.title == "原成片" and old.task_id == original["task_id"]
        assert old.mount_mode == "platform_video" and old.video_url == ""
    external = data(client.post(url, headers=idem(h), json={"poi_id": poi["id"], "video_url": "weixin://channels/a"}))
    assert external["asset_id"] is None and data(client.get(url, headers=h))["total"] == 2


def test_transferred_merchant_keeps_own_history_without_delegating_prior_outputs(client, login, idem):
    h, admin, agent = login("window_oem"), login("admin"), login("agent_normal")
    image = data(client.post(M + "/creative/ecom_detail/creations", headers=idem(h), json={
        "mode": "free", "title": "展厅样窗", "prompt": "门窗剖面与五金件", "spec_key": "single_poster",
    }))
    poi = data(client.get(GB + "/pois", headers=h))["items"][0]
    path = GB + f"/pois/{poi['id']}"
    product = data(client.post(GB + "/products", headers=h, json={"title": "量尺", "price_fen": 500, "stock": 2}))
    data(client.put(path, headers=h, json={"cover_image_url": image["result_url"], "product_id": product["id"]}))
    assert client.delete(GB + f"/products/{product['id']}", headers=h).status_code == 400
    data(client.post(QUICK, headers=idem(h), json={
        "title": "旧时期成片", "asset_id": upload(client, h), "account_ids": [bind(client, h)]}))
    data(client.patch("/api/v1/admin/merchants/2", headers=admin, json={"owner_type": "normal_agent", "agent_id": 1}))
    token = data(client.post("/api/v1/auth/impersonate", headers=agent, json={
        "target_type": "merchant", "target_id": 2, "reason": "代查新接手店铺"}))["access_token"]
    delegated = {"Authorization": "Bearer " + token}
    dashboard = data(client.get(M + "/workspace", headers=delegated))["boss_dashboard"]
    assert not dashboard["recent_tasks"] and not dashboard["recent_publishes"]
    assert dashboard["matrix_publish_count"] == 0 and dashboard["total_net_points"] == "0.00"
    assert data(client.get(GB + "/pois", headers=delegated))["items"][0]["cover_image_url"] == ""
    assert data(client.get(GB + "/pois", headers=h))["items"][0]["cover_image_url"].startswith("/media/")
    own = data(client.get(M + "/workspace", headers=h))["boss_dashboard"]
    assert own["matrix_publish_count"] == 1 and own["recent_tasks"][0]["task_id"] == image["task_id"]


def test_oem_viral_provider_pending_replay_and_concurrent_edit(client, login, idem, monkeypatch):
    owner, agent = login("window_oem"), login("agent_oem")
    data(client.put("/api/v1/agent/oem/project-configs/viral_clone", headers=agent,
                    json={"service_source": "oem_own", "api_key": uuid4().hex}))
    studio = data(client.get(VIRAL + "/studios", headers=owner))[0]
    path = VIRAL + f"/studios/{studio['id']}"
    enhance = path + "/enhance"
    observations = []
    answer = {"analysis_json": {"hook_3s": "怎么选", "structure_steps": ["对比", "解释"], "emotion_rhythm": "释疑",
                                "conversion_points": ["咨询"], "rewrite_strategy": "同场对比"},
              "enhanced_text": "这扇窗，咱们关上试试。", "publish_title": "关窗对比", "publish_topics": ["门窗"]}

    def simulate(request):
        observations.append(data(client.post(enhance, headers=headers))["status"])
        if len(observations) == 2:
            data(client.put(path, headers=owner, json={"original_text": "新改的口播原稿"}))
        return httpx.Response(200, json={"output": {"text": json.dumps(answer)}})

    monkeypatch.setattr(ai_http, "PublicTransport", lambda **kwargs: httpx.MockTransport(simulate))
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    headers = idem(owner)
    first = data(client.post(enhance, headers=headers))
    task = data(client.get(M + "/tasks/" + first["task_id"], headers=owner))
    assert task["service_source"] == "oem_own" and first["enhanced_text"] == answer["enhanced_text"]
    headers = idem(owner)
    conflict = client.post(enhance, headers=headers)
    assert conflict.status_code == 409 and observations == ["pending", "pending"]
    assert client.post(enhance, headers=headers).json()["data"] == conflict.json()["data"]
    task = data(client.get(M + "/tasks/" + conflict.json()["data"]["task_id"], headers=owner))
    assert task["refund_status"] == "full" and task["net_points"] == "0.00"
    latest = data(client.get(VIRAL + "/studios", headers=owner))[0]
    assert latest["original_text"] == "新改的口播原稿" and not latest["analysis_json"] and not latest["enhanced_text"]
