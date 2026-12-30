"""All Bailian calls are intercepted. Mock synthesis is strictly local."""
import base64
from io import BytesIO
import json
import wave

import httpx
import pytest

from app import providers


def sample():
    buf = BytesIO()
    with wave.open(buf, "wb") as f:
        f.setparams((1, 2, 48000, 0, "NONE", ""))
        f.writeframes(b"\0\0" * 48000 * 3)
    return buf.getvalue()


def test_offline_switch_overrides_credentials(monkeypatch):
    monkeypatch.setenv("LAIKE_OFFLINE", "1")
    monkeypatch.setattr(providers, "project_config", lambda *a: {"api_key": "unused-placeholder"})
    api = providers.provider(None, None)
    assert isinstance(api, providers.MockLive)
    assert "周六" in api.answer("星期六能量窗吗", "周六可预约量尺。", "", "请咨询门店")
    assert api.answer("多少钱", "周六可预约量尺。", "", "请咨询门店") == "请咨询门店"
    assert api.answer("星期六能量窗吗", "本店主营双层窗。", "", "请咨询门店") == "请咨询门店"
    assert api.clone("示例", sample()).startswith("mock-")
    assert "周六" in api.polish("静界门窗展厅，周六可预约量尺")
    for payload in (api.tts("欢迎来到展厅。", "builtin:Cherry"), providers.mock_audio("展厅演示")):
        with wave.open(BytesIO(payload), "rb") as audio:
            assert (audio.getframerate(), audio.getnchannels(), audio.getsampwidth()) == (48000, 1, 2)
            assert audio.getnframes() > 1000 and any(audio.readframes(audio.getnframes()))


def test_bailian_legacy_calls_use_tenant_workspace_and_voice(monkeypatch):
    monkeypatch.setenv("LAIKE_OFFLINE", "0")
    config = {"api_key": "placeholder", "region": "cn-beijing", "workspace_id": "demo-space"}
    monkeypatch.setattr(providers, "project_config", lambda *a: config)
    requests = []

    def handler(request):
        assert request.headers["Authorization"] == "Bearer placeholder"
        assert request.headers["X-DashScope-WorkSpace"] == "demo-space"
        body = json.loads(request.content)
        requests.append(body)
        if "messages" in body:
            data = {"choices": [{"message": {"content": "周六可预约量尺。"}}]}
        elif "audio" in body["input"]:
            assert body["input"]["audio"]["data"].startswith("data:audio/wav;base64,")
            data = {"output": {"voice": "test-voice-id"}}
        else:
            data = {"output": {"audio": {"data": base64.b64encode(sample()).decode()}}}
        return httpx.Response(200, json=data)

    client_type = httpx.AsyncClient
    monkeypatch.setattr(httpx, "AsyncClient", lambda **kw: client_type(transport=httpx.MockTransport(handler), **kw))
    api = providers.provider(None, None)
    assert api.answer("周六能预约吗", "周六可预约量尺", "简短", "请咨询") == "周六可预约量尺。"
    assert "量尺" in api.polish("资料")
    voice = api.clone("授权样音", sample())
    assert voice == "test-voice-id"
    assert api.tts("测试", voice)[:4] == b"RIFF"
    assert requests[-1]["input"]["voice"] == voice and "vc" in requests[-1]["model"]
    api.tts("测试", "builtin:Cherry")
    assert requests[-1]["input"]["voice"] == "Cherry" and len(requests) == 5


def test_provider_error_is_not_a_successful_fallback(monkeypatch):
    def unavailable(request):
        return httpx.Response(503, text="sensitive-upstream-debug-detail")
    client_type = httpx.AsyncClient
    monkeypatch.setattr(httpx, "AsyncClient", lambda **kw: client_type(transport=httpx.MockTransport(unavailable), **kw))
    api = providers.BailianLive({"api_key": "test-value"})
    with pytest.raises(RuntimeError) as caught:
        api.answer("问题", "商家资料", "风格", "兜底")
    assert "test-value" not in str(caught.value) and "sensitive" not in str(caught.value)
