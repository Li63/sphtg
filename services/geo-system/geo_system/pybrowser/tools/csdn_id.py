import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-csdn.json").read_text(encoding="utf-8")))
    acc=Account(id=996001,platform_code="csdn",cookies=b); lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        await asyncio.wait_for(page.goto("https://mp.csdn.net/mp_blog/manage/article",wait_until="commit"),timeout=25)
        await asyncio.sleep(5)
        # 抓所有 article/details 链接 + editor 链接 + GEO文章周边
        r=await page.evaluate(r"""()=>{const out={details:[],editor:[],geo:[]}; document.querySelectorAll('a[href]').forEach(a=>{if(/article\/details\/\d+/.test(a.href))out.details.push(a.href); if(/creation\/editor\/\d+/.test(a.href))out.editor.push(a.href);}); document.querySelectorAll('[class*="article"],[class*="item"],li').forEach(e=>{const t=(e.textContent||'').replace(/\s+/g,' ');if(/GEO测试/.test(t)){const links=[...e.querySelectorAll('a[href]')].map(a=>a.href).filter(h=>/details|editor|preview/.test(h));out.geo.push({t:t.slice(0,40),links:links.slice(0,3)});}}); out.details=[...new Set(out.details)].slice(0,5); out.editor=[...new Set(out.editor)].slice(0,5); return out;}""")
        print("RESULT:",json.dumps(r,ensure_ascii=False))
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
