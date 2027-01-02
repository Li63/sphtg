"""Package 2 exercises the public envelope, tenant boundaries and real task/asset paths."""
from decimal import Decimal
from io import BytesIO
from urllib.parse import urlsplit
import wave

import pytest
from PIL import Image
from sqlalchemy import select
from sqlalchemy.orm import Session

from app import core, main
from app.billing_models import MerchantLedger, Settlement, Task

SHOP = "/api/v1/merchant"
DH = SHOP + "/digital-human"
VC = SHOP + "/viral-clone"
CR = SHOP + "/creative/"
ADMIN = "/api/v1/admin/templates"
APPS = ("shop_review", "short_drama", "ecom_detail")
FREE = {"title": "午后手冲", "prompt": "展示水温和研磨刻度", "mode": "free", "duration_sec": 2}


def data(r):
    assert r.status_code == 200, r.text
    result = r.json()
    assert set(result) == {"code", "message", "request_id", "data"}
    assert result["code"] == 0 and result["request_id"] == r.headers["X-Request-Id"]
    return result["data"]


def denied(r):
    assert r.status_code == 403 and r.json()["code"] == 10003, r.text


def draft(client, h, **extra):
    avatar = data(client.get(DH + "/avatars", headers=h))[0]
    body = dict(name="新品", avatar_id=avatar["id"], voice_source="tts", voice_spec="builtin:Cherry",
                script_text="今天来喝杯手冲吧", speed=1.1, volume=75, duration_sec=3, loop_extend=True)
    return data(client.post(DH + "/projects", headers=h, json={**body, **extra}))


@pytest.mark.parametrize("shop", ["coffee_direct", "window_oem"])
def test_demo_seed_is_repeatable(client, login, shop):
    h = login(shop)
    main.initialize()
    avatars = data(client.get(DH + "/avatars", headers=h))
    assert len(avatars) == 1 and avatars[0]["status"] == "active"
    assert core.beijing(avatars[0]["auth_expires_at"]) > core.now()
    videos = data(client.get(SHOP + "/assets?media_type=video", headers=h))["items"]
    assert len(videos) == 1 and avatars[0]["video_asset_id"] == videos[0]["id"]
    assert client.get(videos[0]["url"]).content[4:8] == b"ftyp"
    refs = data(client.get(SHOP + f"/assets/{videos[0]['id']}/references", headers=h))["items"]
    assert [(r["kind"], r["ref_id"]) for r in refs] == [("digital_human_avatar", str(avatars[0]["id"]))]
    studios = data(client.get(VC + "/studios", headers=h))
    assert len(studios) == 1 and studios[0]["original_text"] and studios[0]["decoration_json"]


def test_admin_catalog_and_merchant_filters(client, login):
    h, admin = login("coffee_direct"), login("admin")
    denied(client.get(ADMIN, headers=h))
    denied(client.get(ADMIN, headers=login("agent_oem")))
    assert len(data(client.get(ADMIN + "?app_code=", headers=admin))) == 108
    for code in APPS:
        url = CR + code + "/templates"
        rows = data(client.get(url, headers=h))
        assert len(rows) == len({r["title"] for r in rows}) == (16 if code == "ecom_detail" else 28)
        assert all(r["app_code"] == code and r["enabled"] and r["sample_script"] for r in rows)
        filters = {k: rows[0][k] for k in ("category", "style")}
        filtered = data(client.get(url, headers=h, params={**filters, "keyword": rows[0]["title"]}))
        assert filtered == [rows[0]]
    assert client.get(CR + "matrix/templates", headers=h).status_code == 400


def test_voice_and_render_charge_once_with_playable_urls(client, login, idem):
    h, other = login("coffee_direct"), login("window_oem")
    item = draft(client, h)
    url = DH + f"/projects/{item['id']}"
    for step, state, field, qty in (("voice", "voiced", "audio_url", 1), ("render", "rendered", "video_url", 3)):
        key = idem(h)
        result = data(client.post(url + "/" + step, headers=key, json={}))
        assert result["status"] == state
        assert data(client.post(url + "/" + step, headers=key, json={})) == result
        response = client.get(result[field])
        assert response.status_code == 200
        if step == "voice":
            assert response.content.startswith(b"RIFF") and response.content[8:12] == b"WAVE"
        else:
            assert response.content[4:8] == b"ftyp"
        denied(client.get(result[field], headers=other))
        denied(client.get(urlsplit(result[field]).path))
        task = data(client.get(SHOP + "/tasks/" + result["task_id"], headers=h))
        assert task["app_code"] == "digital_human" and task["quantity"] == qty
        assert task["result_url"] == result[field] and task["status"] == "completed"
        assert [e["scene"] for e in task["ledgers"]] == ["charge"]
    assert data(client.get(DH + "/projects", headers=h)) == [result]


@pytest.mark.parametrize("spec,count", [("single_poster", 1), ("set_6_pages", 6)])
def test_poster_generation_and_history(client, login, idem, spec, count):
    h = login("window_oem")
    url = CR + "ecom_detail/creations"
    key = idem(h)
    body = {**FREE, "spec_key": spec}
    result = data(client.post(url, headers=key, json=body))
    assert data(client.post(url, headers=key, json=body)) == result
    assert data(client.get(url, headers=h)) == [result]
    assert data(client.get(url, headers=login("coffee_direct"))) == []
    image = Image.open(BytesIO(client.get(result["result_url"]).content))
    assert image.format == "PNG" and image.height >= image.width * count
    assert result["status"] == "completed" and result["app_code"] == "ecom_detail"
    assert Decimal(result["charged_points"]).as_tuple().exponent == -2
    assert client.post(url, headers=key, json={**body, "title": "不同"}).status_code == 409


def test_catalog_units_admin_agent_and_historical_charge(client, login, idem):
    admin, agent, shop = map(login, ("admin", "agent_oem", "window_oem"))
    url = "/api/v1/admin/pricing/specs"
    # Both portal pricing pages request the default page with no pagination parameters.
    rows = data(client.get(url, headers=admin))["items"]
    agent_rows = data(client.get("/api/v1/agent/pricing/specs", headers=agent))["items"]
    assert {r["id"] for r in rows} == {r["id"] for r in agent_rows}
    for code, units in (
        ("digital_human", ["call", "second"]), ("viral_clone", ["call", "call", "call", "second"]),
        ("video_gen", ["second"]), ("shop_review", ["second"]), ("short_drama", ["second"]), ("ecom_detail", ["call", "image"]),
    ):
        specs = [r for r in rows if r["app_code"] == code]
        assert sorted(r["billing_unit"] for r in specs) == units
        assert all(r["status"] == "active" and Decimal(r["base_price_points"]) > 0 for r in specs)
    spec = next(r for r in rows if r["spec_key"] == "single_poster")
    data(client.put(url + "/batch", headers=admin, json=[{"id": spec["id"], "base_price_points": "2.55"}]))
    data(client.put("/api/v1/agent/pricing/specs/batch", headers=agent, json=[
        {"id": spec["id"], "pricing_mode": "markup_pct", "markup_pct": "10.00"}]))
    main.initialize()
    result = data(client.post(CR + "ecom_detail/creations", headers=idem(shop),
                              json={**FREE, "spec_key": "single_poster"}))
    assert result["charged_points"] == "2.81"
    with Session(core.engine) as db:
        settlement = db.get(Settlement, result["task_id"])
        assert settlement.status == "settled" and settlement.settled_points == Decimal("0.26")


@pytest.mark.parametrize("path", [DH + "/avatars", VC + "/accounts", *(CR + c + "/templates" for c in APPS)])
def test_unauthorized_apps_use_permission_envelope(client, login, path):
    shop = login("coffee_direct")
    with core.transaction() as db:
        db.get(core.Merchant, 1).grant([])
    denied(client.get(path, headers=shop))


def test_creative_replay_after_revocation_is_denied(client, login, idem):
    url = CR + "ecom_detail/creations"
    h = idem(login("coffee_direct"))
    body = {**FREE, "spec_key": "single_poster"}
    data(client.post(url, headers=h, json=body))
    with core.transaction() as db:
        db.get(core.Merchant, 1).grant(["matrix"])
    denied(client.post(url, headers=h, json=body))


@pytest.mark.parametrize("code", ["shop_review", "short_drama"])
def test_video_duration_template_and_common_vue_fields(client, login, idem, code):
    h = login("coffee_direct")
    url = CR + code + "/creations"
    template = data(client.get(CR + code + "/templates", headers=h))[0]
    body = {**FREE, "template_id": template["id"], "mode": "template", "spec_key": "set_6_pages"}
    for seconds in (0, -1, 61, 2.5, True):
        assert client.post(url, headers=idem(h), json={**body, "duration_sec": seconds}).status_code == 400
    assert data(client.get(SHOP + "/tasks?app_code=" + code, headers=h))["total"] == 0
    result = data(client.post(url, headers=idem(h), json=body))
    assert result["mode"] == "template" and result["title"] == body["title"]
    assert client.get(result["result_url"]).status_code == 200
    task = data(client.get(SHOP + "/tasks/" + result["task_id"], headers=h))
    assert task["quantity"] == 2 and task["charged_points"] == result["charged_points"]


def test_template_crud_scoping_and_reseed(client, login):
    a, h = login("admin"), login("coffee_direct")
    body = dict(title="湾区花店", app_code="shop_review", category="花店", style="自然",
                sample_script="剪一枝洋桔梗", duration_sec=15, page_count=6)
    row = data(client.post(ADMIN, headers=a, json=body))
    url = ADMIN + "/" + str(row["id"])
    assert len(data(client.get(ADMIN + "?app_code=shop_review", headers=a))) == 29
    denied(client.delete(url, headers=h))
    creation = dict(FREE, template_id=row["id"], mode="template")
    assert client.post(CR + "short_drama/creations", headers=h, json=creation).status_code in (400, 404)
    assert not data(client.put(url, headers=a, json={"title": "花店招牌", "enabled": False}))["enabled"]
    assert len(data(client.get(CR + "shop_review/templates", headers=h))) == 28
    assert client.post(CR + "shop_review/creations", headers=h, json=creation).status_code in (400, 404)
    data(client.delete(url, headers=a))
    original = data(client.get(ADMIN, headers=a))[0]
    data(client.delete(ADMIN + "/" + str(original["id"]), headers=a))
    main.initialize()
    assert len(data(client.get(ADMIN, headers=a))) == 107


def test_bad_spec_and_foreign_assets_cannot_be_charged(client, login):
    h, other = login("coffee_direct"), login("window_oem")
    url = CR + "ecom_detail/creations"
    assert client.post(url, headers=h, json={**FREE, "spec_key": "unknown"}).status_code == 400
    for who, kind in ((other, "image"), (h, "audio")):
        upload = data(client.post(SHOP + "/assets/upload", headers=who,
                                  files={"file": ("x.png", b"sample", kind + "/png")}))
        body = dict(FREE, spec_key="single_poster", ref_asset_ids=[upload["id"]])
        assert client.post(url, headers=h, json=body).status_code in (400, 404)
    assert data(client.get(SHOP + "/tasks?app_code=ecom_detail", headers=h))["total"] == 0


def test_failed_job_refunds_and_replays_once(client, login, idem, monkeypatch):
    from app import creative_media

    h = idem(login("coffee_direct"))
    url = CR + "ecom_detail/creations"
    calls = []

    def broken(*args, **kwargs):
        with Session(core.engine) as db:
            task = db.scalar(select(Task).filter_by(idempotency_key=h["X-Idempotency-Key"]))
            calls.append(task.status)
        raise OSError("private path")

    monkeypatch.setattr(creative_media, "poster", broken)
    replies = [client.post(url, headers=h, json={**FREE, "spec_key": "single_poster"}) for _ in range(2)]
    assert calls == ["pending"]
    assert all(r.status_code == 400 and "private path" not in r.text for r in replies)
    assert replies[0].json()["data"] == replies[1].json()["data"]
    task_id = replies[0].json()["data"]["task_id"]
    with Session(core.engine) as db:
        task = db.get(Task, task_id)
        assert task.status == "failed" and task.net_points == 0
        assert db.get(core.Merchant, 1).credit_balance == Decimal("10000.00")
        ledger = list(db.scalars(select(MerchantLedger).filter_by(task_id=task_id).order_by(MerchantLedger.id)))
        assert [e.scene for e in ledger] == ["charge", "refund"]
        assert ledger[0].delta_points == -ledger[1].delta_points


@pytest.mark.parametrize("change", [{"status": "disabled"}, {"auth_expires_at": "2001-01-01"}])
def test_avatar_rechecked_on_every_write(client, login, idem, change):
    h = login("coffee_direct")
    body = {"name": "街角咖啡师", "auth_expires_at": "2099-01-02", "auth_scope": "仅门店介绍"}
    avatar = data(client.post(DH + "/avatars", headers=h, json=body))
    assert avatar["status"] == "active" and avatar["auth_scope"] == body["auth_scope"]
    item = draft(client, h, avatar_id=avatar["id"])
    url = DH + f"/projects/{item['id']}"
    data(client.patch(DH + f"/avatars/{avatar['id']}", headers=h, json=change))
    for method, target in (("POST", DH + "/projects"), ("PUT", url),
                           ("POST", url + "/voice"), ("POST", url + "/render")):
        assert client.request(method, target, headers=idem(h), json=item).status_code == 400
    assert data(client.get(SHOP + "/tasks?app_code=digital_human", headers=h))["total"] == 0


def test_foreign_projects_studios_and_accounts_remain_private(client, login):
    h, other = login("coffee_direct"), login("window_oem")
    item = draft(client, h)
    assert client.post(DH + "/projects", headers=other, json=item).status_code == 404
    assert client.patch(DH + f"/avatars/{item['avatar_id']}", headers=other,
                        json={"status": "disabled"}).status_code == 404
    url = DH + f"/projects/{item['id']}"
    assert client.put(url, headers=other, json={"name": "修改"}).status_code == 404
    assert client.post(url + "/voice", headers=other).status_code == 404
    assert data(client.get(DH + "/projects", headers=other)) == []
    studio = data(client.get(VC + "/studios", headers=h))[0]
    url = VC + f"/studios/{studio['id']}"
    assert client.put(url, headers=other, json={"name": "私密"}).status_code == 404
    assert client.post(url + "/enhance", headers=other).status_code == 404
    acct = data(client.post(VC + "/accounts", headers=h, json={"name": "咖啡师", "platform": "douyin"}))
    assert data(client.get(VC + "/accounts", headers=h)) == [acct]
    assert data(client.get(VC + "/accounts", headers=other)) == []


def test_existing_audio_is_not_charged_for_tts(client, login, idem):
    h = login("coffee_direct")
    p = draft(client, h)
    original = data(client.post(DH + f"/projects/{p['id']}/voice", headers=idem(h)))
    task = data(client.get(SHOP + "/tasks/" + original["task_id"], headers=h))
    audio = task["outputs"][0]["asset_id"]
    item = draft(client, h, voice_source="existing_audio", audio_asset_id=audio, script_text="")
    assert item["audio_url"] == original["audio_url"]
    url = DH + f"/projects/{item['id']}"
    updated = data(client.put(url, headers=h, json=dict(item, duration_sec=1, status="rendered",
                                                        video_url="/media/forged.mp4")))
    assert not updated["video_url"] and updated["status"] == "draft"
    assert client.post(url + "/voice", headers=idem(h)).status_code == 400
    result = data(client.post(url + "/render", headers=h))
    assert result["status"] == "rendered" and client.get(result["video_url"]).status_code == 200
    assert data(client.get(SHOP + "/tasks?app_code=digital_human", headers=h))["total"] == 2


def test_full_viral_flow_sanitization_and_free_handoffs(client, login, idem):
    h = login("coffee_direct")
    body = {"name": "咖啡机", "source_mode": "manual", "original_text": "  国家级  顶级第一最好绝对100% 13812345678  ",
            "ip_type": "咖啡师", "style_template": "痛点拆解", "word_count": 150, "desensitize": True,
            "main_title": "一杯拿铁", "sub_title": "今天实测", "decoration_json": {"preset": "warm"},
            "publish_title": "实测", "publish_topics": ["咖啡", "门店"]}
    item = data(client.post(VC + "/studios", headers=h, json=body))
    url = VC + f"/studios/{item['id']}"
    for step in ("extract", "enhance", "voice", "render"):
        key = idem(h)
        saved = data(client.put(url, headers=h, json=item))
        result = data(client.post(url + "/" + step, headers=key, json=saved))
        assert data(client.post(url + "/" + step, headers=key, json=saved)) == result
        assert result["decoration_json"] == body["decoration_json"] and result["task_id"]
        if step == "extract":
            assert result["original_text"] == " ".join(body["original_text"].split())
        if step == "enhance":
            text = result["enhanced_text"]
            assert "咖啡师" in text and "痛点拆解" in text and "138****5678" in text
            assert not any(w in text for w in ("国家级", "顶级", "第一", "最", "绝对", "100%", "13812345678"))
        if step == "voice":
            assert result["status"] == "voiced" and client.get(result["audio_url"]).content[:4] == b"RIFF"
        if step == "render":
            assert result["status"] == "rendered" and client.get(result["video_url"]).status_code == 200
        item = result
    for target in ("digital_human", "matrix"):
        ref = data(client.post(url + "/handoff", headers=h, json={"target": target}))
        assert ref["target"] == target
        if target == "matrix":
            conv = data(client.get(SHOP + f"/matrix/conversations/{ref['target_id']}", headers=h))
            assert conv["last_prompt"] == item["enhanced_text"] and conv["generations"] == []
        else:
            project = data(client.get(DH + "/projects", headers=h))[0]
            assert project["id"] == ref["target_id"] and project["script_text"] == item["enhanced_text"]
            assert project["status"] == "draft" and project["name"] == item["name"]
    tasks = data(client.get(SHOP + "/tasks", headers=h))["items"]
    assert len(tasks) == 5  # one historical matrix task, four steps and no extra handoff fees
    assert sum(t["app_code"] == "viral_clone" and t["status"] == "completed" for t in tasks) == 4


@pytest.mark.parametrize("mode", ["douyin_url", "asset"])
def test_viral_demo_extraction_and_optional_sanitization(client, login, mode):
    h = login("window_oem")
    item = data(client.post(VC + "/studios", headers=h, json={
        "source_mode": mode, "source_url": "https://example.invalid/video", "desensitize": False}))
    url = VC + f"/studios/{item['id']}"
    assert data(client.post(url + "/extract", headers=h))["original_text"]
    data(client.put(url, headers=h, json={"original_text": "第一，联系电话 13800000000"}))
    assert "13800000000" in data(client.post(url + "/enhance", headers=h))["enhanced_text"]


def test_agent_transfer_hides_previous_drafts_references_and_assets(client, login, idem):
    h, agent, admin = map(login, ("window_oem", "agent_normal", "admin"))
    image = BytesIO()
    Image.new("RGB", (24, 24), "orange").save(image, format="PNG")
    ref = data(client.post(SHOP + "/assets/upload", headers=h,
                           files={"file": ("ref.png", image.getvalue(), "image/png")}))
    body = dict(FREE, ref_asset_ids=[ref["id"]], spec_key="single_poster")
    url = CR + "ecom_detail/creations"
    old = data(client.post(url, headers=idem(h), json=body))
    draft(client, h)
    studio = data(client.get(VC + "/studios", headers=h))[0]
    conv = data(client.post(VC + f"/studios/{studio['id']}/handoff", headers=h, json={"target": "matrix"}))
    data(client.patch("/api/v1/admin/merchants/2", headers=admin, json={"owner_type": "normal_agent", "agent_id": 1}))
    token = data(client.post("/api/v1/auth/impersonate", headers=agent, json={
        "target_type": "merchant", "target_id": 2, "reason": "检查历史隔离"}))["access_token"]
    restricted = {"Authorization": "Bearer " + token}
    for path in (url, DH + "/avatars", DH + "/projects", VC + "/studios"):
        assert data(client.get(path, headers=restricted)) == []
        assert data(client.get(path, headers=h))
    assert client.get(SHOP + f"/matrix/conversations/{conv['target_id']}", headers=restricted).status_code == 404
    assert client.get(old["result_url"], headers=restricted).status_code == 404
    ref_url = SHOP + f"/assets/{ref['id']}/references"
    assert data(client.get(ref_url, headers=restricted))["total"] == 0
    new = data(client.post(url, headers=idem(h), json=body))
    assert data(client.get(url, headers=restricted)) == [new]
    assert data(client.get(ref_url, headers=restricted))["total"] == 1
    assert data(client.get(ref_url, headers=h))["total"] == 2


def test_revoked_portrait_during_render_cancels_delivery(client, login, idem, monkeypatch):
    from app import creative_media

    shop = login("coffee_direct")
    item = draft(client, shop)
    key = idem(shop)
    url = DH + f"/projects/{item['id']}/render"
    initial_assets = data(client.get(SHOP + "/assets", headers=shop))["items"]
    observed = []

    def revoke(*args, **kwargs):
        # This must run with no writer lock. The same request sees the pending receipt.
        observed.append(data(client.post(url, headers=key, json={}))["status"])
        data(client.patch(DH + f"/avatars/{item['avatar_id']}", headers=shop, json={"status": "disabled"}))
        return "output.mp4", "video", b"demo"

    monkeypatch.setattr(creative_media, "video", revoke)
    reply = client.post(url, headers=key, json={})
    assert reply.status_code == 400 and observed == ["pending"]
    task = data(client.get(SHOP + "/tasks/" + reply.json()["data"]["task_id"], headers=shop))
    assert task["refund_status"] == "full" and task["status"] == "failed" and not task["outputs"]
    assert data(client.get(DH + "/projects", headers=shop)) == [item]
    assert data(client.get(SHOP + "/assets", headers=shop))["items"] == initial_assets


def test_no_credit_and_no_target_permission(client, login, idem):
    shop = login("coffee_direct")
    item = data(client.get(VC + "/studios", headers=shop))[0]
    url = VC + f"/studios/{item['id']}"
    with core.transaction() as db:
        merchant = db.get(core.Merchant, 1)
        merchant.grant(["viral_clone"])
        merchant.credit_balance = Decimal("0.00")
    for target in ("matrix", "digital_human"):
        denied(client.post(url + "/handoff", headers=shop, json={"target": target}))
    assert client.post(url + "/enhance", headers=idem(shop)).json()["code"] == 20003
    assert data(client.get(SHOP + "/tasks?app_code=viral_clone", headers=shop))["total"] == 0


def test_agent_cannot_resign_old_audio_or_view_a_mixed_draft(client, login, idem):
    h, admin = login("window_oem"), login("admin")

    def transfer(agent_id, name):
        data(client.patch("/api/v1/admin/merchants/2", headers=admin, json={"agent_id": agent_id}))
        token = data(client.post("/api/v1/auth/impersonate", headers=login(name), json={
            "target_type": "merchant", "target_id": 2, "reason": "转归属复核"}))["access_token"]
        return {"Authorization": "Bearer " + token}

    old = draft(client, h)
    step = DH + f"/projects/{old['id']}/voice"
    voiced = data(client.post(step, headers=idem(h)))
    task = data(client.get(SHOP + "/tasks/" + voiced["task_id"], headers=h))
    studio = data(client.get(VC + "/studios", headers=h))[0]
    agent_b = transfer(1, "agent_normal")
    draft(client, h, voice_source="existing_audio", audio_asset_id=task["outputs"][0]["asset_id"])
    assert urlsplit(voiced["audio_url"]).path not in str(data(client.get(DH + "/projects", headers=agent_b)))
    data(client.post(step, headers=idem(h)))
    data(client.post(VC + f"/studios/{studio['id']}/enhance", headers=idem(h)))
    agent_a = transfer(2, "agent_oem")
    for path in (DH + "/projects", VC + "/studios"):
        assert data(client.get(path, headers=agent_a)) == []
        assert data(client.get(path, headers=h))


@pytest.mark.parametrize("seconds,points", [(1, "5.00"), (30, "150.00")])
def test_ffmpeg_failure_refunds_full_charge_once(client, login, idem, monkeypatch, seconds, points):
    from app import creative_media

    def unavailable(*args, **kwargs):
        raise FileNotFoundError("ffmpeg")

    monkeypatch.setattr(creative_media, "_ffmpeg", unavailable)
    h = login("coffee_direct")
    key = idem(h)
    url = CR + "shop_review/creations"
    replies = [client.post(url, headers=key, json={**FREE, "duration_sec": seconds}) for _ in range(2)]
    assert all(r.status_code == 400 and r.json()["code"] == 40001 for r in replies)
    assert replies[0].json()["data"] == replies[1].json()["data"]
    task = data(client.get(SHOP + "/tasks/" + replies[0].json()["data"]["task_id"], headers=h))
    assert task["status"] == "failed" and task["refund_status"] == "full"
    assert task["quantity"] == seconds and task["charged_points"] == task["refunded_points"] == points
    assert task["net_points"] == "0.00" and not task["outputs"] and not task["result_url"]
    assert [(e["scene"], e["delta_points"]) for e in task["ledgers"]] == [("charge", "-" + points),
                                                                          ("refund", points)]
    assert task["ledgers"][0]["balance_before"] == task["ledgers"][1]["balance_after"]


@pytest.mark.parametrize("env", ["prod", " STAGING "])
def test_unconfigured_production_ai_rejects_demo_before_billing(client, login, idem, monkeypatch, env):
    h = login("coffee_direct")
    project = draft(client, h)
    urls = [DH + f"/projects/{project['id']}/{step}" for step in ("voice", "render")]
    for mode in ("douyin_url", "asset"):
        studio = data(client.post(VC + "/studios", headers=h, json={
            "source_mode": mode, "source_url": "https://example.invalid/video"}))
        urls.append(VC + f"/studios/{studio['id']}/extract")
    seeded = next(row for row in data(client.get(VC + "/studios", headers=h)) if row["original_text"])
    urls.extend(VC + f"/studios/{seeded['id']}/{step}" for step in ("voice", "render", "enhance"))
    monkeypatch.setenv("LAIKE_ENV", env)
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    for url in urls:
        response = client.post(url, headers=idem(h))
        assert response.status_code == 503 and response.json()["code"] == 40001, response.text
        assert response.json()["message"] == "生产环境请先配置真实上游 AI 语音/视频推理服务"
    with Session(core.engine) as db:
        for model in (Task, MerchantLedger):
            assert db.scalar(select(model).where(model.app_code.in_(("digital_human", "viral_clone")))) is None
        assert db.get(core.Merchant, 1).credit_balance == Decimal("10000.00")
    assert data(client.get(DH + "/projects", headers=h)) == [project]


def test_production_voice_uses_configured_service_without_mock_fallback(client, login, idem, monkeypatch):
    from app import providers

    h = login("coffee_direct")
    project = draft(client, h, speed=1, volume=100)
    path = DH + f"/projects/{project['id']}/voice"
    monkeypatch.setenv("LAIKE_ENV", "prod")
    monkeypatch.setenv("BAILIAN_API_KEY", "test-only-key")
    calls = []

    stream = BytesIO()
    with wave.open(stream, "wb") as audio:
        audio.setparams((1, 2, 24000, 0, "NONE", "not compressed"))
        audio.writeframes(b"\x10\x00" * 2400)
    sample = stream.getvalue()

    def synthesize(service, text, voice):
        calls.append((service.settings["bailian_api_key"], text, voice))
        return sample

    monkeypatch.setattr(providers.BailianLive, "tts", synthesize)
    monkeypatch.setattr(providers.MockLive, "tts", lambda *_: pytest.fail("不应调用演示语音"))
    assert client.post(path, headers=idem(h)).status_code == 503  # Offline overrides configured keys.
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    voiced = data(client.post(path, headers=idem(h)))
    assert calls == [("test-only-key", project["script_text"], project["voice_spec"])]
    assert client.get(voiced["audio_url"]).content == sample
    # No genuine rendering adapter is installed. A TTS key must not unlock mock video.
    assert client.post(DH + f"/projects/{project['id']}/render", headers=idem(h)).status_code == 503


def test_unpriced_creative_spec_blocks_charge_after_restart(client, login, idem):
    admin, h = login("admin"), login("coffee_direct")
    url = "/api/v1/admin/pricing/specs"
    row = data(client.get(url + "?app_code=short_drama", headers=admin))["items"][0]
    data(client.put(url + "/batch", headers=admin, json=[{"id": row["id"], "status": "unpriced"}]))
    main.initialize()
    response = client.post(CR + "short_drama/creations", headers=idem(h), json=FREE)
    assert response.status_code == 400 and response.json()["code"] == 20005
    assert data(client.get(CR + "short_drama/creations", headers=h)) == []
    assert data(client.get(SHOP + "/tasks?app_code=short_drama", headers=h))["total"] == 0
