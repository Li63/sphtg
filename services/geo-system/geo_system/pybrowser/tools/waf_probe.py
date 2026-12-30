"""smzdm 腾讯防水墙 TCaptcha 诊断/抓图探针。

跑法:docker exec geo-pybrowser-py python -m tools.waf_probe
产物:/tmp/tcap_iframe.png(验证码 iframe 区高清截图)+ /tmp/tcap_meta.json(bbox/尺寸)
"""

from __future__ import annotations

import asyncio
import json
import logging

from app.config import get_config
from app.pool import BrowserPool

URL = "https://post.smzdm.com/"


async def main() -> None:
    logging.basicConfig(level=logging.WARNING)
    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    lease = await pool.acquire(888002, "")
    page = await lease.context.new_page()
    try:
        try:
            await asyncio.wait_for(page.goto(URL, wait_until="commit"), timeout=25)
        except Exception as exc:  # noqa: BLE001
            print("goto err:", exc)
        # 等 TCaptcha iframe 弹出可见。
        iframe = None
        for _ in range(20):
            await asyncio.sleep(1)
            el = await page.query_selector("#tcaptcha_iframe_dy")
            if el:
                box = await el.bounding_box()
                if box and box["width"] > 50 and box["height"] > 50:
                    iframe = el
                    break
        if iframe is None:
            print("iframe 未弹出/不可见")
            await page.screenshot(path="/tmp/tcap_iframe.png")
            return
        box = await iframe.bounding_box()
        print("iframe bbox:", box)
        # 截 iframe 区(略放大边界确保拼图+滑轨都进来)。
        clip = {
            "x": max(0, box["x"] - 4),
            "y": max(0, box["y"] - 4),
            "width": box["width"] + 8,
            "height": box["height"] + 8,
        }
        await page.screenshot(path="/tmp/tcap_iframe.png", clip=clip)
        meta = {"bbox": box, "clip": clip}
        with open("/tmp/tcap_meta.json", "w") as f:
            json.dump(meta, f, ensure_ascii=False, indent=2)
        print("saved /tmp/tcap_iframe.png + /tmp/tcap_meta.json")
    finally:
        try:
            await page.close()
        except Exception:  # noqa: BLE001
            pass
        await pool.release(lease)
        await pool.stop()


if __name__ == "__main__":
    asyncio.run(main())
