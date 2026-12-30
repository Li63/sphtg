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
    acc=Account(id=994002,platform_code="xiaohongshu",cookies=b); art=Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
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
        await page.keyboard.press("Escape"); await asyncio.sleep(2)
        r=await page.evaluate(r"""()=>{const out={fixed:[],contains:[]}; document.querySelectorAll('*').forEach(e=>{if(e.offsetParent===null)return;const cs=getComputedStyle(e);if((cs.position==='fixed'||cs.position==='sticky')&&e.getBoundingClientRect().top>window.innerHeight-150){const t=(e.textContent||'').replace(/\s+/g,' ').trim();if(t&&t.length<30)out.fixed.push({cls:String(e.className).slice(0,30),t:t.slice(0,28),pos:cs.position});}}); document.querySelectorAll('button,[role=button],div,span').forEach(e=>{if(e.offsetParent===null||e.childElementCount>1)return;const t=(e.textContent||'').trim();if((t==='发布'||t==='暂存离开'||t==='发布笔记')){const rc=e.getBoundingClientRect();const cs=getComputedStyle(e);out.contains.push({t,tag:e.tagName,cls:String(e.className).slice(0,26),y:Math.round(rc.top),pos:cs.position,bg:cs.backgroundColor.slice(0,14)});}}); return out;}""")
        print("BAR:",json.dumps(r,ensure_ascii=False))
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
