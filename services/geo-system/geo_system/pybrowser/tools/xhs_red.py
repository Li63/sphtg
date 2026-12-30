import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.publishers import registry
from app.schemas import Account, Article, CookieBundle
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-25.json").read_text(encoding="utf-8")))
    acc=Account(id=994004,platform_code="xiaohongshu",cookies=b); art=Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
    lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        registry.autodiscover(); pub=registry.get("xiaohongshu")
        await pub.open_editor(page,acc,art); await pub._upload_images(page,pub._gather_images(art))
        await pub._fill_title(page,art.title[:20]); await pub._fill_body(page,art)
        try: await page.locator("input[placeholder*='标题']").first.click(timeout=3000)
        except: pass
        await page.keyboard.press("Escape"); await asyncio.sleep(1.5)
        r=await page.evaluate(r"""()=>{const W=window.innerWidth,H=window.innerHeight;const out={W,H,red:[],ep:[]}; document.querySelectorAll('*').forEach(e=>{if(e.offsetParent===null)return;const cs=getComputedStyle(e);const m=cs.backgroundColor.match(/rgba?\((\d+),\s*(\d+),\s*(\d+)/);if(!m)return;const R=+m[1],G=+m[2],B=+m[3];if(R>200&&G<90&&B<110){const rc=e.getBoundingClientRect();if(rc.width>30&&rc.width<300&&rc.height>20)out.red.push({t:(e.textContent||'').trim().slice(0,10),cls:String(e.className).slice(0,22),x:Math.round(rc.left+rc.width/2),y:Math.round(rc.top+rc.height/2)});}});
        // elementFromPoint 扫底部一行
        for(let x=W*0.3;x<W*0.7;x+=30){const el=document.elementFromPoint(x,H-40);if(el){const t=(el.textContent||'').trim();out.ep.push({x:Math.round(x),t:t.slice(0,8),cls:String(el.className).slice(0,20)});}}
        return out;}""")
        print("RED:",json.dumps(r,ensure_ascii=False))
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
