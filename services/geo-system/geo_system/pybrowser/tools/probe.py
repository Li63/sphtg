import asyncio, sys
from pathlib import Path
sys.path.insert(0, str(Path(__file__).resolve().parent.parent))
from app.config import get_config
from app.logging import setup_logging, get_logger
from app.pool import BrowserPool

async def main():
    setup_logging("warning")
    url = sys.argv[1] if len(sys.argv) > 1 else "https://mp.toutiao.com/profile_v4/graphic/publish"
    proxy = sys.argv[2] if len(sys.argv) > 2 else ""
    pool = BrowserPool(get_config(), get_logger("pool"))
    await pool.start()
    if not pool.available:
        print("POOL UNAVAILABLE"); return
    lease = await pool.acquire(999, proxy)
    try:
        page = await lease.context.new_page()
        try:
            resp = await page.goto(url, wait_until="commit", timeout=30000)
            print("GOTO OK status=", resp.status if resp else None)
            print("landed url=", page.url)
            try: print("title=", await asyncio.wait_for(page.title(), timeout=5))
            except Exception as e: print("title err:", repr(e))
        except Exception as e:
            print("GOTO ERR:", repr(e))
        await page.close()
    finally:
        await pool.release(lease); await pool.stop()

asyncio.run(main())
