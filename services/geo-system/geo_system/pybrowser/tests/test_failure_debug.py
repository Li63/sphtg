"""失败现场调试包采集器的最小单测:用假 page 验证内存 zip 能打开且含关键条目。

不依赖真实浏览器:monkeypatch 掉 common 的截图/URL,page 用轻量 fake。只验证"组装成一个可解开、
含 meta.json/error.txt 的 zip",不验证真实页面抓取(那需 e2e)。采集器全 best-effort 吞异常,
故这条测试专门兜住"静默产出空包"的回归。
"""

from __future__ import annotations

import asyncio
import base64
import io
import json
import zipfile

from app.prober import common, failure_debug


class _FakeCtx:
    async def cookies(self):
        return [{"name": "sid", "value": "x", "domain": "e.com"}]


class _FakePage:
    def __init__(self):
        self.context = _FakeCtx()

    def on(self, event, handler):  # 监听器 attach:no-op
        return None

    async def content(self):
        return "<html><body>hi</body></html>"

    async def evaluate(self, script):
        return {"k": "v"}

    async def query_selector(self, sel):
        return None


def _build_once() -> str:
    async def run() -> str:
        orig_shot = common.screenshot_full_page
        orig_url = common.current_url

        async def fake_shot(page):
            return b"\x89PNG\r\n\x1a\n"

        async def fake_url(page):
            return "https://example.com/chat"

        common.screenshot_full_page = fake_shot
        common.current_url = fake_url
        try:
            rec = failure_debug.FailureRecorder(_FakePage())
            rec._network.append("200 GET document")
            rec._console.append("[error]")
            return await rec.build_bundle_b64(
                platform_code="doubao",
                question="Q?",
                error_code="platform_down",
                detail="stuck",
                captcha_config=None,
                vision_trace={
                    "phase": "drag",
                    "reason": "submit_still_disabled",
                    "vision_input_png": b"input-png",
                    "before_drag_png": b"before-png",
                    "drag_01_png": b"drag-png",
                    "after_drag_png": b"after-png",
                },
            )
        finally:
            common.screenshot_full_page = orig_shot
            common.current_url = orig_url

    return asyncio.run(run())


def test_bundle_opens_and_has_meta():
    b64 = _build_once()
    assert b64, "应产出非空 base64"
    zf = zipfile.ZipFile(io.BytesIO(base64.b64decode(b64)))
    names = set(zf.namelist())
    for expected in (
        "meta.json",
        "error.txt",
        "network.log",
        "console.log",
    ):
        assert expected in names, f"缺少 {expected}"
    for forbidden in (
        "cookies.json",
        "local_storage.json",
        "session_storage.json",
        "page.html",
        "screenshot.png",
        "captcha_0.png",
        "captcha_frame_0.png",
        "vision_input.png",
        "vision_attempt.json",
    ):
        assert forbidden not in names
    meta = json.loads(zf.read("meta.json"))
    assert meta["platform"] == "doubao"
    assert meta["error_code"] == "platform_down"
    assert meta["origin"] == "https://example.com"
    assert "question" not in meta
    assert "detail" not in meta
    assert meta["vision_image_count"] == 4
    payload = base64.b64decode(b64)
    for secret in (b"Q?", b"stuck", b"input-png", b"submit_still_disabled", b"sid"):
        assert secret not in payload


if __name__ == "__main__":
    test_bundle_opens_and_has_meta()
    print("PASS")
