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
    acc=Account(id=994005,platform_code="xiaohongshu",cookies=b); art=Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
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
        # 扫底部100px x 整宽,凡 elementFromPoint 命中非空 cls 的,走上找带 cursor:pointer 的祖先
        r=await page.evaluate(r"""()=>{const W=window.innerWidth,H=window.innerHeight;const seen=new Set();const out=[];for(let y=H-90;y<H-10;y+=15){for(let x=W*0.35;x<W*0.65;x+=25){let el=document.elementFromPoint(x,y);if(!el)continue;let n=el;for(let i=0;i<5&&n;i++,n=n.parentElement){if(getComputedStyle(n).cursor==='pointer'){const rc=n.getBoundingClientRect();const key=Math.round(rc.left)+','+Math.round(rc.top);if(seen.has(key))break;seen.add(key);out.push({cls:String(n.className).slice(0,30),t:(n.textContent||'').trim().slice(0,12),x:Math.round(rc.left+rc.width/2),y:Math.round(rc.top+rc.height/2),w:Math.round(rc.width)});break;}}}}return {W,H,hits:out};}""")
        print("EP:",json.dumps(r,ensure_ascii=False))
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
