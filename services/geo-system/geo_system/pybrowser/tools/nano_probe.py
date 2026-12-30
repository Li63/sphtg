# -*- coding: utf-8 -*-
"""nano_ai 渲染诊断:直接加载一个已存在的 agentchat 会话(不发消息),看 #nworld-app-container
是否渲染。隔离「发送导航问题」vs「路由本身白屏/反爬」。用法:
  python -m tools.nano_probe <conversation_url> <cookies.json> [--no-stealth]
"""
import asyncio
import json
import logging
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))
from app.api.metric import _cookies_to_cdp  # noqa: E402
from app.config import get_config  # noqa: E402
from app.logging import get_logger, setup_logging  # noqa: E402
from app.pool import BrowserPool  # noqa: E402
from app.prober import common  # noqa: E402
from app.schemas import Account, CookieBundle  # noqa: E402


async def main() -> None:
    setup_logging("warning")
    url = sys.argv[1]
    ck = json.loads(Path(sys.argv[2]).read_text(encoding="utf-8"))
    no_stealth = "--no-stealth" in sys.argv
    bundle = CookieBundle(**ck)
    acc = Account(id=999111, platform_code="nano_ai", cookies=bundle)

    pool = BrowserPool(get_config(), get_logger("pool"))
    await pool.start()
    lease = await pool.acquire(acc.id, "")
    page = None
    try:
        cookies = _cookies_to_cdp(acc)
        for c in cookies:
            if "domain" not in c:
                c["url"] = "https://bot.n.cn/"
        await lease.context.apply_cookies(cookies)
        page = await lease.context.new_page()
        if not no_stealth:
            await common.inject_stealth(page)
        await common.enable_focus_emulation(page)
        ls, ss = bundle.localStorage, bundle.sessionStorage
        try:
            await page.goto("https://bot.n.cn/", wait_until="load", timeout=20000)
        except Exception as e:  # noqa: BLE001
            print("goto home err:", e)
        if ls or ss:
            await common.apply_local_storage(page, ls)
            await common.apply_session_storage(page, ss)
        try:
            await page.goto(url, wait_until="load", timeout=25000)
        except Exception as e:  # noqa: BLE001
            print("goto agentchat err:", e)
        await asyncio.sleep(12)  # 给 React 充分时间挂载
        out = Path("/app/metric-devtest-out/nano_probe")
        out.mkdir(parents=True, exist_ok=True)
        tag = "nostealth" if no_stealth else "stealth"
        await page.screenshot(path=str(out / f"probe-{tag}.png"), full_page=True)
        info = await page.evaluate(
            "() => { var c=document.getElementById('nworld-app-container');"
            " return {container_html_len: c? c.innerHTML.length:-1,"
            " body_text_len: (document.body.innerText||'').trim().length,"
            " div_count: document.querySelectorAll('div').length,"
            " canvas: document.querySelectorAll('canvas').length,"
            " url: location.href }; }"
        )
        print(f"[{tag}] {json.dumps(info, ensure_ascii=False)}")
    finally:
        if page is not None:
            await page.close()
        await pool.release(lease)
        await pool.stop()


asyncio.run(main())
