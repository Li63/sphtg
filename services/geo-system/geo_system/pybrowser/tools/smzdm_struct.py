import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle
JS=r"""() => {
  const o={iframes:[],bodytext:'',h:[],placeholders:[]};
  document.querySelectorAll('iframe').forEach(f=>o.iframes.push({src:(f.src||'').slice(0,80),id:f.id,cls:String(f.className).slice(0,30)}));
  o.bodytext=(document.body.innerText||'').replace(/\s+/g,' ').slice(0,300);
  document.querySelectorAll('h1,h2,h3').forEach(e=>{const t=(e.textContent||'').trim();if(t)o.h.push(t.slice(0,30));});
  document.querySelectorAll('[placeholder]').forEach(e=>{const p=e.getAttribute('placeholder');if(p)o.placeholders.push(p.slice(0,30));});
  return o;
}"""
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-26.json").read_text(encoding="utf-8")))
    acc=Account(id=999950,platform_code="smzdm",cookies=b); lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        await asyncio.wait_for(page.goto("https://post.smzdm.com/tougao/",wait_until="commit"),timeout=25)
        await asyncio.sleep(7)
        print("MAIN:",json.dumps(await page.evaluate(JS),ensure_ascii=False))
        # 进每个非chat iframe抓输入
        for fr in page.frames:
            if fr==page.main_frame: continue
            try:
                d=await fr.evaluate(r"""()=>({url:location.href.slice(0,70),files:document.querySelectorAll('input[type=file]').length,texts:[...document.querySelectorAll('input[type=text],textarea')].map(e=>e.placeholder||e.id||e.name).slice(0,6),edit:document.querySelectorAll('[contenteditable=true]').length})""")
                print("FRAME:",json.dumps(d,ensure_ascii=False))
            except Exception as e: print("frame err",str(e)[:60])
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
