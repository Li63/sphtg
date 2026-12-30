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
    acc=Account(id=994006,platform_code="xiaohongshu",cookies=b); art=Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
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
        for name in ["发布","暂存离开"]:
            try:
                loc=page.get_by_role("button",name=name,exact=True)
                cnt=await loc.count()
                bb=await loc.first.bounding_box() if cnt else None
                print(f"role button '{name}': count={cnt} box={bb}")
            except Exception as e: print(name,"err",str(e)[:50])
        # 也试 .submit / .d-button 类 + 文本节点扫描底部DOM
        r=await page.evaluate(r"""()=>{const out=[]; document.querySelectorAll('[class*="submit"],[class*="publish-btn"],[class*="footer"] *,.d-button,[class*="operate"]').forEach(e=>{if(e.offsetParent===null)return;const rc=e.getBoundingClientRect();out.push({cls:String(e.className).slice(0,28),t:(e.textContent||'').trim().slice(0,8),y:Math.round(rc.top)});}); return out.slice(0,12);}""")
        print("classes:",json.dumps(r,ensure_ascii=False))
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
