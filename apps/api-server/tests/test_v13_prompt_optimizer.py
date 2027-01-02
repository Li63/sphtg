"""Offline optimizer contracts: real billing, mocked inference, no real credentials."""
import json
from decimal import Decimal

import httpx
import pytest
from sqlalchemy import select

from app import ai_http, core
from app.billing_models import MerchantLedger, PriceOverride, Settlement, Spec, Task

ROOT = "/api/v1/merchant/creative"


def data(response):
    assert response.status_code == 200, response.text
    assert response.json()["code"] == 0, response.text
    return response.json()["data"]


def add_channel(client, login, **changes):
    return data(client.post("/api/v1/admin/ai-channels", headers=login("admin"), json={
        "capability": "llm_tts", "name": "离线文本测试", "provider_type": "bailian",
        "base_url": "https://dashscope.aliyuncs.com/api/v1", "api_key": "synthetic-optimizer-key",
        "default_model": "qwen-plus", "is_default": True,
        "models_json": [{"id": "qwen-plus"}, {"id": "qwen-max"}, {"id": "cosyvoice-tts"},
                        {"id": "voice-enrollment"}], **changes,
    }))


def body(channel, **changes):
    return {"raw_prompt": "咖啡店双人套餐 59 元，想拍温暖的探店片", "duration_sec": 15,
            "aspect_ratio": "9:16", "llm_channel_id": channel["id"], "llm_model_code": "qwen-plus",
            **changes}


def response_text(**changes):
    return json.dumps({"optimized_prompt": '0–5 秒：近景推进咖啡杯。口播：“双人套餐 59 元。”',
                       "suggested_title": "午后咖啡相约", "shot_summary": ["产品细节", "到店邀请"], **changes}, ensure_ascii=False)


def transport(monkeypatch, content=None, handler=None):
    def default(request):
        return httpx.Response(200, json={"output": {"choices": [{"message": {"content": content or response_text()}}]}})
    monkeypatch.setattr(ai_http, "client", lambda _: httpx.Client(transport=httpx.MockTransport(handler or default)))


def test_llm_catalog_filters_voice_models_and_never_discloses_secrets(client, login):
    channel = add_channel(client, login)
    response = client.get(ROOT + "/llm-models", headers=login("coffee_direct"))
    catalog = data(response)
    assert {m["model_code"] for m in catalog["models"]} == {"qwen-plus", "qwen-max"}
    assert all(m["sale_unit_price"] == "2.00" and m["billing_unit"] == "call" for m in catalog["models"])
    assert catalog["default_channel_id"] == channel["id"]
    assert all(term not in response.text for term in ("synthetic-optimizer-key", "base_price", "markup_pct", "base_url"))


@pytest.mark.parametrize("app", ["video_gen", "shop_review", "short_drama"])
def test_optimizer_charges_normalizes_and_replays_once(client, login, monkeypatch, idem, app):
    channel = add_channel(client, login)
    requests = []
    def handle(request):
        requests.append(request)
        payload = json.loads(request.content)
        assert request.url.path == "/api/v1/services/aigc/text-generation/generation"
        assert payload["model"] == "qwen-plus"
        assert payload['parameters']['response_format'] == {'type': 'json_object'}
        assert len(payload["input"]["messages"]) == 2
        assert "15" in payload["input"]["messages"][0]["content"]
        return httpx.Response(200, json={"output": {"choices": [{"message": {"content": "```json\n" + response_text() + "\n```"}}]}})
    transport(monkeypatch, handler=handle)
    headers = idem(login("coffee_direct"))
    result = data(client.post(f"{ROOT}/{app}/optimize-prompt", headers=headers, json=body(channel)))
    replay = data(client.post(f"{ROOT}/{app}/optimize-prompt", headers=headers, json=body(channel)))
    assert replay == result and len(requests) == 1
    assert result["charged_points"] == "2.00" and "五十九元" in result["optimized_prompt"]
    assert "纯净无字" in result["optimized_prompt"] and "0–5" in result["optimized_prompt"]
    with core.transaction() as db:
        task = db.get(Task, result["task_id"])
        assert task.service_type == "prompt_optimize" and task.quantity == 1
        assert task.billing_unit == "call" and task.service_source == "platform" and task.status == "completed"
        assert len(list(db.scalars(select(MerchantLedger).where(MerchantLedger.task_id == task.task_id)))) == 1
        assert all(s.billing_unit != "call" for s in db.scalars(select(Spec).where(Spec.app_code == app)))


@pytest.mark.parametrize("failure", ["timeout", "empty", "invalid", "secret", "system"])
def test_optimizer_failure_refunds_full_and_redacts(client, login, monkeypatch, idem, failure):
    channel = add_channel(client, login)
    from app import creative_optimizer
    def handle(request):
        if failure == "timeout":
            raise httpx.ReadTimeout("synthetic-optimizer-key", request=request)
        text = {"empty": "", "invalid": "not JSON", "secret": response_text(optimized_prompt="synthetic-optimizer-key"),
                "system": response_text(optimized_prompt=creative_optimizer.system_prompt("video_gen", creative_optimizer.OptimizeInput(**body(channel))))}.get(failure, "")
        return httpx.Response(200, json={"output": {"text": text}})
    transport(monkeypatch, handler=handle)
    headers = idem(login("coffee_direct"))
    response = client.post(ROOT + "/video_gen/optimize-prompt", headers=headers, json=body(channel))
    assert response.status_code == 400 and "已全额退回" in response.text
    assert "synthetic-optimizer-key" not in response.text
    task_id = response.json()["data"]["task_id"]
    with core.transaction() as db:
        task = db.get(Task, task_id)
        assert task.status == "failed" and task.refunded_points == task.charged_points == Decimal("2.00")
        ledger = list(db.scalars(select(MerchantLedger).where(MerchantLedger.task_id == task_id)))
        assert sum(row.delta_points for row in ledger) == 0 and len(ledger) == 2
    replay = client.post(ROOT + "/video_gen/optimize-prompt", headers=headers, json=body(channel))
    assert replay.json()["data"]["task_id"] == task_id


def test_openai_compat_native_contract(client, login, monkeypatch):
    channel = add_channel(client, login, provider_type="openai_compat", base_url="https://text.example.test/v1")
    def handler(request):
        assert request.url.path == "/v1/chat/completions"
        payload = json.loads(request.content)
        assert payload["response_format"] == {"type": "json_object"}
        user = json.loads(payload["messages"][1]["content"])
        assert user["variables"]["price"] == "59 元" and user["raw_prompt"].startswith("咖啡店")
        assert "H3" in payload["messages"][0]["content"]
        return httpx.Response(200, json={"choices": [{"message": {"content": response_text()}}]})
    transport(monkeypatch, handler=handler)
    result = data(client.post(ROOT + "/video_gen/optimize-prompt", headers=login("coffee_direct"),
                              json=body(channel, variables={"price": "59 元"}, prompt_format="structured")))
    assert result["status"] == "completed"


@pytest.mark.parametrize("changes", [{"duration_sec": 0}, {"duration_sec": 61}, {"duration_sec": True},
                                    {"raw_prompt": "   "}, {"prompt_format": "other"}, {"llm_model_code": "voice-enrollment"}])
def test_invalid_inputs_never_charge(client, login, monkeypatch, changes):
    channel = add_channel(client, login)
    transport(monkeypatch, handler=lambda _: pytest.fail("invalid input must not call upstream"))
    response = client.post(ROOT + "/video_gen/optimize-prompt", headers=login("coffee_direct"), json=body(channel, **changes))
    assert response.status_code == 400
    with core.transaction() as db:
        assert not list(db.scalars(select(Task).where(Task.service_type == "prompt_optimize")))


def test_missing_key_is_clear_and_no_fake_result(client, login, monkeypatch):
    channel = add_channel(client, login, api_key="", fallback_to_local_demo=False)
    transport(monkeypatch, handler=lambda _: pytest.fail("missing key must not call upstream"))
    response = client.post(ROOT + "/video_gen/optimize-prompt", headers=login("coffee_direct"), json=body(channel))
    assert response.status_code == 400 and "密钥" in response.text
    with core.transaction() as db:
        assert not list(db.scalars(select(Task).where(Task.service_type == "prompt_optimize")))


def test_optimizer_model_price_agent_markup_and_settlement(client, login, monkeypatch):
    channel = add_channel(client, login, models_json=[{'id': 'qwen-plus', 'base_price_points': '2.35', 'billing_unit': 'call'}])
    with core.transaction() as db:
        merchant = db.scalar(select(core.Merchant).join(core.User, core.User.id == core.Merchant.user_id).where(core.User.username == 'window_oem'))
        spec = db.scalar(select(Spec).filter_by(app_code='video_gen', spec_key='video_second'))
        rule = db.get(PriceOverride, (merchant.agent_id, spec.id))
        if rule is None:
            rule = PriceOverride(agent_id=merchant.agent_id, spec_id=spec.id)
            db.add(rule)
        rule.pricing_mode, rule.markup_pct = 'markup_pct', Decimal('10')
    transport(monkeypatch)
    result = data(client.post(ROOT + '/video_gen/optimize-prompt', headers=login('window_oem'), json=body(channel)))
    assert result['charged_points'] == '2.59'
    with core.transaction() as db:
        task = db.get(Task, result['task_id'])
        settlement = db.get(Settlement, task.task_id)
        assert task.base_total == Decimal('2.35') and task.service_source == 'platform'
        assert settlement.commission_points == settlement.settled_points == Decimal('0.24')


def test_optimizer_ignores_harmless_extra_metadata(monkeypatch):
    from app import creative_optimizer as optimizer
    transport(monkeypatch, content=response_text(metadata={'director': 'synthetic'}, status='extra'))
    result = optimizer.infer({'provider_type': 'bailian', 'base_url': 'https://text.example.test/api/v1',
                              'default_model': 'qwen-plus', 'api_key': 'synthetic-key', 'extra_headers': {}},
                             'video_gen', optimizer.OptimizeInput(raw_prompt='咖啡店'))
    assert set(result) == {'optimized_prompt', 'suggested_title', 'shot_summary'}


@pytest.mark.parametrize('leak', ['secret', 'system'])
def test_optimizer_checks_raw_extra_metadata_for_private_output(monkeypatch, leak):
    from app import creative_optimizer as optimizer
    body = optimizer.OptimizeInput(raw_prompt='咖啡店')
    private = 'synthetic-key' if leak == 'secret' else optimizer.system_prompt('video_gen', body)
    transport(monkeypatch, content=response_text(metadata={'private': private}))
    with pytest.raises(ValueError, match='private output rejected'):
        optimizer.infer({'provider_type': 'bailian', 'base_url': 'https://text.example.test/api/v1',
                         'default_model': 'qwen-plus', 'api_key': 'synthetic-key', 'extra_headers': {}}, 'video_gen', body)


def test_director_prompt_explicitly_forbids_ellipsis_and_partial_signage():
    from app import creative_optimizer as optimizer
    prompt = optimizer.system_prompt('video_gen', optimizer.OptimizeInput(raw_prompt='咖啡店'))
    assert '省略号' in prompt and '…' in prompt and '...' in prompt
    assert '店名招牌文字' in prompt and '半露文字轮廓' in prompt
