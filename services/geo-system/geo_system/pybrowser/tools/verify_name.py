# -*- coding: utf-8 -*-
"""验证账号名抽取:加载 rule.json(可含 account_name_js)+ cookies,导航 home,调真实
common.extract_account_name 打印结果。用法: python -m tools.verify_name <rule.json> <cookies.json>
"""
import asyncio
import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))
from app.api.metric import _cookies_to_cdp  # noqa: E402
from app.config import get_config  # noqa: E402
from app.logging import get_logger, setup_logging  # noqa: E402
from app.pool import BrowserPool  # noqa: E402
from app.prober import common, parse_rule  # noqa: E402
from app.schemas import Account, CookieBundle  # noqa: E402


async def main() -> None:
    setup_logging("warning")
    rule = parse_rule(json.loads(Path(sys.argv[1]).read_text(encoding="utf-8")))
    bundle = CookieBundle(**json.loads(Path(sys.argv[2]).read_text(encoding="utf-8")))
    acc = Account(id=999203, platform_code=rule.platform_code, cookies=bundle)
    pool = BrowserPool(get_config(), get_logger("pool"))
    await pool.start()
    lease = await pool.acquire(acc.id, "")
    page = None
    try:
        cks = _cookies_to_cdp(acc)
        for c in cks:
            if "domain" not in c:
                c["url"] = rule.home_url
        await lease.context.apply_cookies(cks)
        page = await lease.context.new_page()
        api_bodies = []
        if rule.account_name_api.enabled():
            api_bodies = common.attach_api_capture(page, rule.account_name_api.url_pattern)
        await common.inject_stealth(page)
        try:
            await page.goto(rule.home_url, wait_until="load", timeout=25000)
        except Exception as e:  # noqa: BLE001
            print("goto err:", e)
        if bundle.localStorage:
            await common.apply_local_storage(page, bundle.localStorage)
            try:
                await page.reload(wait_until="load", timeout=25000)
            except Exception:  # noqa: BLE001
                pass
        await asyncio.sleep(6)
        name = await common.extract_account_name(page, rule, api_bodies)
        print(f"[{rule.platform_code}] account_name = {name!r} (api_bodies={len(api_bodies)})")
    finally:
        if page is not None:
            await page.close()
        await pool.release(lease)
        await pool.stop()


asyncio.run(main())
