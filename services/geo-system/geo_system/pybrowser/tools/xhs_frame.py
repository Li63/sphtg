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
    acc=Account(id=994007,platform_code="xiaohongshu",cookies=b); art=Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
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
        print("frames:",[f.url[:50] for f in page.frames])
        # Playwright locator(穿open shadow)找发布
        for sel in ["text=发布","button >> text=发布",".d-button","button"]:
            try:
                c=await page.locator(sel).count(); print(f"locator '{sel}' count={c}")
            except Exception as e: print(sel,"err",str(e)[:40])
        # shadow root 检测
        sh=await page.evaluate(r"""()=>{let n=0;document.querySelectorAll('*').forEach(e=>{if(e.shadowRoot)n++;});return n;}""")
        print("shadowRoots:",sh)
        # 暴力:所有元素含「发布」文本(穿shadow手动递归)
        deep=await page.evaluate(r"""()=>{const out=[];function walk(root){root.querySelectorAll('*').forEach(e=>{if(e.shadowRoot)walk(e.shadowRoot);const t=(e.textContent||'').trim();if(t==='发布'&&e.childElementCount<=1){const rc=e.getBoundingClientRect();out.push({cls:String(e.className).slice(0,24),x:Math.round(rc.left+rc.width/2),y:Math.round(rc.top+rc.height/2)});}});}walk(document);return out.slice(0,5);}""")
        print("deep发布:",json.dumps(deep,ensure_ascii=False))
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
