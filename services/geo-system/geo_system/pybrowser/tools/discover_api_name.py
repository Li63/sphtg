# -*- coding: utf-8 -*-
"""发现 profile/user-info API + 昵称字段:导航首页,捕获所有平台 JSON API 响应,扫含昵称的字段。
用法: python -m tools.discover_api_name <home_url> <cookies.json>
"""
import asyncio
import json
import re
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))
from app.api.metric import _cookies_to_cdp  # noqa: E402
from app.config import get_config  # noqa: E402
from app.logging import get_logger, setup_logging  # noqa: E402
from app.pool import BrowserPool  # noqa: E402
from app.prober import common  # noqa: E402
from app.schemas import Account, CookieBundle  # noqa: E402

_NAME_KEYS = re.compile(r"(nick_?name|screen_?name|user_?name|^name$|display_?name|real_?name|account_?name)", re.I)
_SKIP_URL = re.compile(r"\.(js|css|png|jpg|svg|webp|woff|ico|gif)|google|gtag|beacon|track|report|stat|rumt|doubleclick|sentry|wuji|analytics", re.I)


def _walk(obj, path=""):
    """递归找 key 像昵称、value 是短字符串的字段。"""
    out = []
    if isinstance(obj, dict):
        for k, v in obj.items():
            if isinstance(v, str) and 1 <= len(v) <= 24 and _NAME_KEYS.search(k):
                out.append((path + "." + k if path else k, v))
            else:
                out += _walk(v, path + "." + k if path else k)
    elif isinstance(obj, list):
        for i, v in enumerate(obj[:5]):
            out += _walk(v, f"{path}[{i}]")
    return out


async def main() -> None:
    setup_logging("warning")
    home = sys.argv[1]
    bundle = CookieBundle(**json.loads(Path(sys.argv[2]).read_text(encoding="utf-8")))
    acc = Account(id=999205, platform_code="x", cookies=bundle)
    pool = BrowserPool(get_config(), get_logger("pool"))
    await pool.start()
    lease = await pool.acquire(acc.id, "")
    page = None
    bodies: list = []

    def on_resp(resp) -> None:
        try:
            if _SKIP_URL.search(resp.url):
                return
        except Exception:  # noqa: BLE001
            return

        async def grab() -> None:
            try:
                ct = (resp.headers or {}).get("content-type", "")
                if "json" not in ct.lower():
                    return
                t = await asyncio.wait_for(resp.text(), timeout=8)
                if t and len(t) < 120000:
                    bodies.append({"url": resp.url, "body": t})
            except Exception:  # noqa: BLE001
                pass

        try:
            asyncio.create_task(grab())
        except Exception:  # noqa: BLE001
            pass

    try:
        cks = _cookies_to_cdp(acc)
        for c in cks:
            if "domain" not in c:
                c["url"] = home
        await lease.context.apply_cookies(cks)
        page = await lease.context.new_page()
        page.on("response", on_resp)
        await common.inject_stealth(page)
        try:
            await page.goto(home, wait_until="load", timeout=25000)
        except Exception as e:  # noqa: BLE001
            print("goto err:", e)
        if bundle.localStorage:
            await common.apply_local_storage(page, bundle.localStorage)
            try:
                await page.reload(wait_until="load", timeout=25000)
            except Exception:  # noqa: BLE001
                pass
        await asyncio.sleep(8)
        seen = set()
        for b in bodies:
            try:
                hits = _walk(json.loads(b["body"]))
            except Exception:  # noqa: BLE001
                continue
            for path, val in hits:
                key = b["url"].split("?")[0] + "|" + path
                if key in seen:
                    continue
                seen.add(key)
                u = b["url"].split("?")[0]
                print(f"  API={u[-55:]}  field={path}  value={val!r}")
    finally:
        if page is not None:
            await page.close()
        await pool.release(lease)
        await pool.stop()


asyncio.run(main())
