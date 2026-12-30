import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-25.json").read_text(encoding="utf-8")))
    acc=Account(id=994020,platform_code="xiaohongshu",cookies=b); lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        await asyncio.wait_for(page.goto("https://creator.xiaohongshu.com/new/note-manager",wait_until="commit"),timeout=25)
        await asyncio.sleep(5)
        r=await page.evaluate(r"""()=>{const out=[];document.querySelectorAll('*').forEach(e=>{if(e.childElementCount>3)return;const t=(e.textContent||'').replace(/\s+/g,' ').trim();if(/GEO测试|封面与插图/.test(t)&&t.length<60)out.push(t.slice(0,40));});return [...new Set(out)].slice(0,8);}""")
        print("GEO笔记:",json.dumps(r,ensure_ascii=False),"| url:",page.url[:50])
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
