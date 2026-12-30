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
    acc=Account(id=994001,platform_code="xiaohongshu",cookies=b); art=Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
    lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        registry.autodiscover(); pub=registry.get("xiaohongshu")
        await pub.open_editor(page,acc,art); await pub._upload_images(page,pub._gather_images(art))
        await pub._fill_title(page,art.title[:20]); await pub._fill_body(page,art); await asyncio.sleep(1)
        try: await page.locator("input[placeholder*='标题']").first.click(timeout=3000)
        except: pass
        await page.keyboard.press("Escape"); await asyncio.sleep(1)
        # 视口高度 + 底部100px内所有可点元素 + 含发布的元素
        r=await page.evaluate(r"""()=>{const H=window.innerHeight; const out={H,bottom:[],pub:[]}; document.querySelectorAll('button,[role=button],div,span,a').forEach(e=>{if(e.offsetParent===null)return;const r=e.getBoundingClientRect();const t=(e.textContent||'').trim();const cs=getComputedStyle(e); if(t&&t.length<=8&&r.top>H-90&&r.width>30){out.bottom.push({t:JSON.stringify(t),tag:e.tagName,cls:String(e.className).slice(0,26),y:Math.round(r.top),bg:cs.backgroundColor.slice(0,16)});} if(/^发布$/.test(t)){out.pub.push({tag:e.tagName,cls:String(e.className).slice(0,26),y:Math.round(r.top),vis:e.offsetParent!==null,bg:cs.backgroundColor.slice(0,16)});}}); return out;}""")
        print("BTNFIX:",json.dumps(r,ensure_ascii=False))
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
