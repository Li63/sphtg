# -*- coding: utf-8 -*-
"""验证**自媒体**账号昵称抽取(登录自动抓昵称同一逻辑):对每个平台,加载该账号 cookies →
导航创作者首页 → 调真实 `common.extract_account_name_generic(page, platform_code=...)` → 打印实得 vs 期望。

用法(容器内):python -m tools.verify_selfmedia_name /tmp/names_manifest.json
manifest = [{"platform":"baijiahao","home":"https://...","cookies":"/tmp/ck6.json","expect":"百度网友28c2a5b","account_id":6}, ...]
"""
import asyncio
import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))
from app.api.publish import _cookies_to_playwright  # noqa: E402
from app.config import get_config  # noqa: E402
from app.logging import get_logger, setup_logging  # noqa: E402
from app.pool import BrowserPool  # noqa: E402
from app.prober import common  # noqa: E402
from app.schemas import Account, CookieBundle  # noqa: E402


async def one(pool, item) -> dict:
    bundle = CookieBundle(**json.loads(Path(item["cookies"]).read_text(encoding="utf-8")))
    acc = Account(id=int(item.get("account_id", 999500)), platform_code=item["platform"], cookies=bundle)
    lease = await pool.acquire(acc.id, "")
    page = None
    got = ""
    err = ""
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page = await lease.context.new_page()
        try:
            await page.goto(item["home"], wait_until="load", timeout=25000)
        except Exception as e:  # noqa: BLE001 SPA 常 load 超时,容忍后靠元素/API 抓
            err = f"goto:{str(e)[:40]}"
        await asyncio.sleep(5)
        try:
            got = await common.extract_account_name_generic(page, platform_code=item["platform"])
        except Exception as e:  # noqa: BLE001
            err = f"extract:{str(e)[:60]}"
    finally:
        if page is not None:
            await page.close()
        await pool.release(lease)
    expect = item.get("expect", "")
    ok = bool(got) and (got == expect or expect in got or got in expect)
    return {"platform": item["platform"], "got": got, "expect": expect, "ok": ok, "err": err}


async def main() -> None:
    setup_logging("warning")
    manifest = json.loads(Path(sys.argv[1]).read_text(encoding="utf-8"))
    pool = BrowserPool(get_config(), get_logger("pool"))
    await pool.start()
    rows = []
    try:
        for item in manifest:
            r = await one(pool, item)
            rows.append(r)
            mark = "OK " if r["ok"] else ("空 " if not r["got"] else "差异")
            print(f"[{mark}] {r['platform']:<12} got={r['got']!r:<34} expect={r['expect']!r}" + (f"  ({r['err']})" if r["err"] else ""))
    finally:
        await pool.stop()
    okc = sum(1 for r in rows if r["ok"])
    print(f"\n汇总: {okc}/{len(rows)} 抓到且匹配")


asyncio.run(main())
