import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.publishers import registry
from app.publishers.csdn import _EXTRACT_FROM_MANAGE_JS, _resolve_article_href
from app.schemas import Account, CookieBundle
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-csdn.json").read_text(encoding="utf-8")))
    acc=Account(id=996002,platform_code="csdn",cookies=b); lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        await asyncio.wait_for(page.goto("https://mp.csdn.net/mp_blog/manage/article",wait_until="commit"),timeout=25)
        await asyncio.sleep(5)
        h=await page.evaluate(_EXTRACT_FROM_MANAGE_JS,"GEO测试文章:封面与插图能力验证")
        print("抽取href:",h)
        print("规范化URL:",_resolve_article_href(h))
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
