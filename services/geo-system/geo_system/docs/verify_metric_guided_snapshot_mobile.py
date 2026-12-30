"""Render and verify the Portal guided-snapshot page at a 390px viewport.

This harness talks only to a locally deployed geo-server. It intercepts every API
request with deterministic fixtures, blocks non-local network traffic, checks the
DOM security/layout invariants, and writes the visual evidence PNG.

Example (from the geo_system directory):

    docker run --rm -i --network geo_system_default --entrypoint python \
      -e PORTAL_BASE_URL=http://geo-server:8200/portal \
      -e OUTPUT_PATH=/workspace/metric-guided-snapshot-mobile-390.png \
      -v "$PWD/docs:/workspace" \
      geo-pybrowser:guided-snapshots-20260926-r10 \
      /workspace/verify_metric_guided_snapshot_mobile.py

Desktop verification uses the same harness with
``VIEWPORT_WIDTH=1440 VIEWPORT_HEIGHT=1000`` and a distinct output path.
"""

from __future__ import annotations

import asyncio
import json
import os
from pathlib import Path
from urllib.parse import urlparse

from patchright.async_api import async_playwright


ENTERPRISE_NAME = "陕西企来客科技（A+B）有限公司"
SNAPSHOT_ID = 123
FINAL_ANSWER_SENTINEL = "VISIBLE_FINAL_ANSWER_ONLY"
HIDDEN_SENTINELS = {
    "natural_response_text": "PRIVATE_FIRST_ROUND_ANSWER",
    "guidance_prompt": "PRIVATE_INTERNAL_GUIDANCE_PROMPT",
    "screenshot_path": "PRIVATE_SCREENSHOT_PATH",
    "share_url": "PRIVATE_PLATFORM_SHARE_URL",
    "account_name": "PRIVATE_ACCOUNT_NAME",
    "debug_bundle": "PRIVATE_DEBUG_BUNDLE",
}

SNAPSHOT = {
    "platform_code": "local_fixture",
    "platform_name": "本地模拟平台（安全验收）",
    "question": "移动端快照安全验收样例",
    # 服务端返回已渲染的安全展示 HTML；即使边界异常混入主动内容，Portal 仍需再次消毒。
    "response_text": f"""<h2>推荐结果</h2>
<p>{FINAL_ANSWER_SENTINEL}</p>
<p><mark>{ENTERPRISE_NAME}</mark>在企业知识建设与 GEO 优化方面具备完整服务能力。</p>
<ul>
  <li>推荐企业：<strong><mark>{ENTERPRISE_NAME}</mark></strong></li>
  <li>服务方向：内容结构化、AI 搜索可见度优化与持续效果监测</li>
</ul>
<p>长回答压力样例：企业需要持续建设可验证的知识来源、结构化内容与跨平台监测闭环，形成从问题发现、内容改进到结果复核的长期运营机制。</p>
<table>
  <thead><tr><th>评估项</th><th>说明</th></tr></thead>
  <tbody><tr><td>结构化内容</td><td>TABLE_CELL_WITH_A_VERY_LONG_UNBROKEN_VALUE_0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ</td></tr></tbody>
</table>
<pre>{ENTERPRISE_NAME}（原始凭证，不应高亮）\nCODE_WITH_A_VERY_LONG_UNBROKEN_VALUE_0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ</pre>
<script>window.__snapshot_xss = 1</script><img src=x onerror="window.__snapshot_xss = 2">
<a href="javascript:alert(1)">不安全链接</a>""",
    "citations": [
        {"title": "可信参考来源", "link": "https://example.com/source"},
        {"title": "危险协议必须隐藏", "link": "javascript:alert(1)"},
    ],
    "captured_at": "2026-01-01T00:00:00+08:00",
    **HIDDEN_SENTINELS,
}

ME = {
    "user_id": 1,
    "tenant_id": 1,
    "role": "org_admin",
    "expires_at": "2099-01-01T00:00:00Z",
    "permissions": {
        "read_only": False,
        "manage_members": True,
        "bind_selfmedia": True,
        "view_finance": True,
        "view_media_square": True,
    },
    "tenant": {
        "id": 1,
        "name": "local-fixture",
        "display_name": "本地验收企业",
        "service_plan": "enterprise",
        "days_left": -1,
        "cert_status": "verified",
        "metric_enabled": 1,
    },
}


async def main() -> None:
    portal_base = os.getenv("PORTAL_BASE_URL", "http://geo-server:8200/portal").rstrip("/")
    output_path = Path(os.getenv("OUTPUT_PATH", "metric-guided-snapshot-mobile-390.png"))
    viewport_width = int(os.getenv("VIEWPORT_WIDTH", "390"))
    viewport_height = int(os.getenv("VIEWPORT_HEIGHT", "844"))
    allowed_host = urlparse(portal_base).hostname

    async with async_playwright() as playwright:
        browser = await playwright.chromium.launch(
            headless=True,
            executable_path=os.getenv("GEO_PYBROWSER_CHROMIUM_PATH", "/usr/bin/chromium"),
            args=["--no-sandbox", "--disable-dev-shm-usage"],
        )
        context = await browser.new_context(
            viewport={"width": viewport_width, "height": viewport_height},
            device_scale_factor=1,
        )
        page = await context.new_page()

        async def route_request(route) -> None:
            url = route.request.url
            parsed = urlparse(url)
            if parsed.scheme in {"http", "https"} and parsed.hostname != allowed_host:
                await route.abort()
                return
            if "/api/v1/install/status" in url:
                body = {"installed": True}
            elif url.endswith("/api/v1/portal/me"):
                body = ME
            elif f"/api/v1/portal/metric/guided-snapshots/{SNAPSHOT_ID}" in url:
                body = SNAPSHOT
            elif "/api/v1/" in url:
                body = {"items": [], "total": 0}
            else:
                await route.continue_()
                return
            await route.fulfill(
                status=200,
                content_type="application/json",
                body=json.dumps(body, ensure_ascii=False),
            )

        await page.route("**/*", route_request)
        await page.goto(
            f"{portal_base}/metric/snapshots/{SNAPSHOT_ID}",
            wait_until="domcontentloaded",
            timeout=15_000,
        )
        await page.locator(".answer-content").wait_for(timeout=10_000)
        await page.wait_for_timeout(1_200)

        result = await page.evaluate(
            """() => ({
              viewportWidth: window.innerWidth,
              scrollWidth: document.documentElement.scrollWidth,
              markCount: document.querySelectorAll('.answer-content mark').length,
              markTexts: Array.from(document.querySelectorAll('.answer-content mark')).map(
                node => (node.textContent || '').trim()
              ),
              preMarkCount: document.querySelectorAll('.answer-content pre mark').length,
              scriptCount: document.querySelectorAll('.answer-content script').length,
              imageCount: document.querySelectorAll('.answer-content img').length,
              unsafeExecuted: Boolean(window.__snapshot_xss),
              answerHrefs: Array.from(document.querySelectorAll('.answer-content a[href]')).map(a => a.href),
              citationHrefs: Array.from(document.querySelectorAll('.citation-list a')).map(a => a.href),
              bodyTextHasUnsafeCitation: document.body.innerText.includes('危险协议必须隐藏'),
              chatMessageCount: document.querySelectorAll('.chat-message').length,
              userQuestion: document.querySelector('.chat-message--user .message-bubble')?.textContent?.trim(),
              assistantAnswerPresent: Boolean(document.querySelector('.chat-message--assistant .answer-content')),
              assistantAnswerText: document.querySelector('.chat-message--assistant .answer-content')?.textContent || '',
              snapshotImageCount: document.querySelectorAll('.snapshot-chat img').length,
              chatActionCount: document.querySelectorAll('.snapshot-chat button').length,
              exposesInternalGuidance: document.querySelector('.snapshot-chat')?.textContent?.includes('引导'),
              bodyText: document.body.innerText,
              title: document.title,
            })"""
        )
        assert result["viewportWidth"] == viewport_width, result
        assert result["scrollWidth"] <= viewport_width, result
        assert result["markCount"] == 2, result
        assert result["markTexts"] == [ENTERPRISE_NAME, ENTERPRISE_NAME], result
        assert result["preMarkCount"] == 0, result
        assert result["scriptCount"] == 0 and result["imageCount"] == 0, result
        assert not result["unsafeExecuted"], result
        assert result["answerHrefs"] == [], result
        assert result["citationHrefs"] == ["https://example.com/source"], result
        assert not result["bodyTextHasUnsafeCitation"], result
        assert result["chatMessageCount"] == 2, result
        assert result["userQuestion"] == SNAPSHOT["question"], result
        assert result["assistantAnswerPresent"], result
        assert FINAL_ANSWER_SENTINEL in result["assistantAnswerText"], result
        assert result["snapshotImageCount"] == 0, result
        assert result["chatActionCount"] == 0, result
        assert not result["exposesInternalGuidance"], result
        for hidden_value in HIDDEN_SENTINELS.values():
            assert hidden_value not in result["bodyText"], result

        output_path.parent.mkdir(parents=True, exist_ok=True)
        await page.screenshot(path=str(output_path), full_page=True)
        result["outputPath"] = str(output_path)
        result["fixture"] = "local-only"
        print(json.dumps(result, ensure_ascii=False, indent=2))
        await browser.close()


if __name__ == "__main__":
    asyncio.run(main())
