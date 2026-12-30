import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-26.json").read_text(encoding="utf-8")))
    acc=Account(id=999920,platform_code="smzdm",cookies=b); lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        await asyncio.wait_for(page.goto("https://post.smzdm.com/",wait_until="commit"),timeout=25)
        await asyncio.sleep(4)
        r=await page.evaluate(r"""()=>{const out=[]; document.querySelectorAll('a[href]').forEach(a=>{const t=(a.textContent||'').trim(); if(/编辑器|写作|写文章/.test(t)) out.push(t+' => '+a.href);}); return out;}""")
        print("HREFS:",json.dumps(r,ensure_ascii=False))
        # 试直接进编辑器
        for u in ["https://post.smzdm.com/edit/","https://post.smzdm.com/zhiyou/"]:
            try:
                await asyncio.wait_for(page.goto(u,wait_until="commit"),timeout=20); await asyncio.sleep(3)
                d=await page.evaluate(r"""()=>({url:location.href,inputs:document.querySelectorAll('input[type=file]').length,editable:document.querySelectorAll('[contenteditable=true]').length,title:document.querySelectorAll('input[placeholder*=标题],textarea[placeholder*=标题]').length})""")
                print(u,"->",json.dumps(d,ensure_ascii=False))
            except Exception as e: print(u,"ERR",e)
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
