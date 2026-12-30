import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle
T={
 "csdn":("https://mp.csdn.net/mp_blog/manage/article","ck-csdn"),
 "netease":("https://mp.163.com/","ck-netease"),
 "sohu":("https://mp.sohu.com/","ck-sohu"),
}
JS=r"""()=>{const out=[];document.querySelectorAll('a[href],[class*="article"],[class*="item"],[class*="list"] li,tr').forEach(e=>{const t=(e.textContent||'').replace(/\s+/g,' ').trim();if(/GEO测试|封面与插图/.test(t)){const a=e.tagName==='A'?e:e.querySelector('a[href]');out.push({t:t.slice(0,55),href:a?a.href:''});}});return out.slice(0,4);}"""
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    for code,(url,ck) in T.items():
        b=CookieBundle(**json.loads(Path(f"/tmp/{ck}.json").read_text(encoding="utf-8")))
        acc=Account(id=997000+hash(code)%1000,platform_code=code,cookies=b); lease=await pool.acquire(acc.id,"")
        try:
            await lease.context.apply_cookies(_cookies_to_playwright(acc))
            page=await lease.context.new_page(); ini=_storage_init_script(acc)
            if ini: await page.add_init_script(ini)
            try: await asyncio.wait_for(page.goto(url,wait_until="commit"),timeout=25)
            except Exception as e: print(code,"goto-err",str(e)[:40]); await pool.release(lease); continue
            await asyncio.sleep(5)
            print(code,"@",page.url[:50],"->",json.dumps(await page.evaluate(JS),ensure_ascii=False))
        finally:
            await pool.release(lease)
    await pool.stop()
asyncio.run(main())
