import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle
JS=r"""()=>{const out=[];document.querySelectorAll('a[href]').forEach(a=>{const t=(a.textContent||'').trim();if(/发布新文章|发布文章|写文章|新文章/.test(t))out.push(t.slice(0,16)+' => '+a.href);});return out;}"""
DUMP=r"""()=>{const o={url:location.href,files:[],texts:[],edit:[],ph:[]};document.querySelectorAll('input[type=file]').forEach(e=>o.files.push((e.accept||'').slice(0,40)));document.querySelectorAll('input[type=text],textarea').forEach(e=>{if(e.offsetParent)o.texts.push((e.placeholder||e.id||e.name||'').slice(0,20));});document.querySelectorAll('[contenteditable=true],.ql-editor,.CodeMirror,iframe').forEach(e=>o.edit.push(e.tagName+'.'+String(e.className).slice(0,24)+(e.id?'#'+e.id:'')));return o;}"""
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-26.json").read_text(encoding="utf-8")))
    acc=Account(id=999960,platform_code="smzdm",cookies=b); lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        await asyncio.wait_for(page.goto("https://post.smzdm.com/tougao/",wait_until="commit"),timeout=25)
        await asyncio.sleep(5)
        hrefs=await page.evaluate(JS); print("HREFS:",json.dumps(hrefs,ensure_ascii=False))
        target=None
        for h in hrefs:
            if '=> ' in h: target=h.split('=> ')[1]; break
        if target:
            await asyncio.wait_for(page.goto(target,wait_until="commit"),timeout=25)
            await asyncio.sleep(7)
            print("EDITOR:",json.dumps(await page.evaluate(DUMP),ensure_ascii=False))
            await page.screenshot(path="/tmp/smzdm_real.jpg",type="jpeg",quality=68,full_page=False)
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
