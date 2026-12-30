"""Tenant-selected live providers. Call blocking methods from a worker, never the ASGI loop."""
import asyncio
import os
from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory
from uuid import uuid4

from .core import project_config
from .live_studio.audio_utils import convert_to_standard_wav, validate_clone_sample, write_demo_tone_wav
from .live_studio.bailian import BailianClient
from .live_studio.config import DEFAULT_VC_MODEL

# A fixed command consumes plain UTF-8 over stdin; comments never become script or SSML.
_SAPI = r"""
$ErrorActionPreference = 'Stop'
[Console]::InputEncoding = [System.Text.Encoding]::UTF8
$voice = New-Object -ComObject SAPI.SpVoice
$voices = $voice.GetVoices('Language=804')
if ($voices.Count -eq 0) { throw 'No local Chinese voice' }
$voice.Voice = $voices.Item(0)
$file = New-Object -ComObject SAPI.SpFileStream
$file.Open((Join-Path $PWD 'speech.wav'), 3, $false)
try {
    $voice.AudioOutputStream = $file
    $null = $voice.Speak([Console]::In.ReadToEnd(), 16)
} finally {
    $file.Close()
}
"""


def mock_audio(text: str) -> bytes:
    """Use Windows offline Chinese speech when available, otherwise the legacy test signal."""
    with TemporaryDirectory() as folder:
        out = Path(folder, "output.wav")
        if os.name == "nt":
            try:
                subprocess.run(["powershell.exe", "-NoProfile", "-NonInteractive", "-Command", _SAPI],
                               input=text.encode("utf-8"), stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                               check=True, cwd=folder, timeout=20, creationflags=subprocess.CREATE_NO_WINDOW)
                convert_to_standard_wav(Path(folder, "speech.wav"), out)
                return out.read_bytes()
            except (OSError, subprocess.SubprocessError, RuntimeError):
                pass
        write_demo_tone_wav(out, duration_ms=max(1000, min(3500, len(text) * 120)))
        return out.read_bytes()


class MockLive:
    """Extract only supplied facts. Offline mode never performs biometrics or remote calls."""
    def answer(self, question, knowledge, style, fallback):
        clean = question.replace("星期", "周").replace("礼拜", "周")
        intents = [r"周[一二三四五六日天末]", r"预约|量[尺窗]|上门", r"营业|开门|关门",
                   r"地址|位置|在哪", r"多少钱|价[格钱]|收费|费用", r"活动|优惠", r"售后|保修",
                   r"停车|车位", r"主营|卖什么|产品|业务"]
        for intent in intents:
            match = re.search(intent, clean)
            if not match:
                continue
            pattern = re.escape(match[0]) if intent.startswith("周") else intent
            for line in knowledge.splitlines():
                if re.search(pattern, line.replace("星期", "周")) and "待补充" not in line:
                    return re.sub(r"^[^：:]{1,10}[：:]", "", line).strip()
            return fallback
        return fallback

    def polish(self, text):
        labels = [("门店地址", "地址|街道|路.+号|大厦|广场"),
                  ("营业时间", "营业|开门|闭店"), ("价格说明", "价格|报价|收费|元"),
                  ("活动规则", "优惠|活动|折扣"), ("预约/售后说明", "预约|上门|量尺|售后|保修"),
                  ("主营业务", "主营|经营|提供|销售"), ("门店名称", "展厅|门店|商行|店$|公司|工作室")]
        result = {}
        for line in re.split(r"[；;\n]+", text):
            if not line.strip():
                continue
            if re.match(r"^[^：:]{1,10}[：:]", line):
                key, content = re.split(r"[：:]", line, maxsplit=1)
                result.setdefault(key, []).append(content)
                continue
            for fragment in re.split(r"[，,。]", line):
                if fragment.strip():
                    label = next((k for k, rx in labels if re.search(rx, fragment)), "补充资料")
                    result.setdefault(label, []).append(fragment.strip())
        return "\n".join(f"{key}：{'，'.join(values)}" for key, values in result.items())

    def tts(self, text, voice_spec):
        return mock_audio(text)

    def clone(self, name, sample):
        return "mock-" + uuid4().hex


class BailianLive:
    """Legacy client adapter. Caching and billing belong to the tenant transaction above."""
    def __init__(self, config):
        self.settings = {"bailian_api_key": config["api_key"],
                         "bailian_region": config.get("region") or "cn-beijing",
                         "bailian_workspace_id": config.get("workspace_id") or "",
                         "reply_cache_enabled": False}
        self.client = BailianClient(self)
        self.voice_id = ""

    def add_usage_log(self, *, status, **kwargs):
        # The legacy chat client catches API errors and returns its fallback. Raise here so
        # a transport failure is refunded instead of being settled as a successful answer.
        if status == "error":
            raise RuntimeError("百炼直播服务调用失败")

    def get_cloned_voice(self, voice_id):
        # The caller has already resolved and checked the merchant's own cloned voice.
        return {"provider_voice_id": self.voice_id, "id": voice_id, "name": "克隆音色",
                "target_model": DEFAULT_VC_MODEL, "region": self.settings["bailian_region"]}

    def answer(self, question, knowledge, style, fallback):
        config = {**self.settings, "store_knowledge": knowledge, "style_prompt": style,
                  "fallback_reply": fallback, "max_reply_chars": 150}
        answer, _ = asyncio.run(self.client.generate_reply(comment=question, nickname="", settings=config))
        return answer

    def polish(self, text):
        return asyncio.run(self.client.organize_script_or_knowledge(raw_text=text, mode="knowledge",
                                                                   settings=self.settings))

    def tts(self, text, voice_spec):
        if not voice_spec.startswith("builtin:"):
            self.voice_id, voice_spec = voice_spec, "cloned:1"
        with TemporaryDirectory() as folder:
            path, _, _ = asyncio.run(self.client.synthesize_tts(
                text=text, settings=self.settings, voice_spec=voice_spec,
                target_path=Path(folder, "output.wav"), use_cache=False))
            return path.read_bytes()

    def clone(self, name, sample):
        with TemporaryDirectory() as folder:
            path = Path(folder, "sample.wav")
            path.write_bytes(sample)
            validate_clone_sample(path)
            result = asyncio.run(self.client.enroll_cloned_voice(sample_wav=path, display_name=name,
                                                                 settings=self.settings))
            return result["provider_voice_id"]


def provider(db, merchant):
    config = project_config(db, merchant, "live")
    if os.getenv("LAIKE_OFFLINE") == "1" or not config.get("api_key"):
        return MockLive()
    return BailianLive(config)
