import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle
LINKS=r"""() => { const o={links:[],buttons:[]}; document.querySelectorAll('a[href]').forEach(a=>{const t=(a.textContent||'').trim(); if(t&&/发布|创作|写文章|写笔记|原创|发文|投稿|发表/.test(t)&&o.links.length<20)o.links.push(t+' => '+a.href);}); document.querySelectorAll('button,[role=button],span,div').forEach(e=>{if(e.childElementCount>0||e.offsetParent===null)return;const t=(e.textContent||'').trim();if(t&&t.length<=8&&/发布|创作|写|原创|投稿|发文/.test(t)&&o.buttons.length<15)o.buttons.push(t);}); o.buttons=[...new Set(o.buttons)]; return o; }"""
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-26.json").read_text(encoding="utf-8")))
    acc=Account(id=999900,platform_code="smzdm",cookies=b); lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        for url in ["https://post.smzdm.com/","https://zhiyou.smzdm.com/"]:
            try: await asyncio.wait_for(page.goto(url,wait_until="commit"),timeout=25)
            except Exception as e: print("goto",url,e); continue
            await asyncio.sleep(4)
            print(url, "->", page.url)
            print(json.dumps(await page.evaluate(LINKS),ensure_ascii=False))
        await page.screenshot(path="/tmp/smzdm_probe.jpg",type="jpeg",quality=72)
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
