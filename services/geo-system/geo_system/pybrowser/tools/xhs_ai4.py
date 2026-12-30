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
    acc=Account(id=999994,platform_code="xiaohongshu",cookies=b); art=Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
    lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        registry.autodiscover(); pub=registry.get("xiaohongshu")
        await pub.open_editor(page,acc,art); await pub._upload_images(page,pub._gather_images(art)); await asyncio.sleep(2)
        try:
            await page.get_by_text("添加内容类型声明",exact=True).first.click(timeout=6000)
            print("real-click ok")
        except Exception as e:
            print("real-click err",str(e)[:80])
            try:
                await page.locator(".d-select").filter(has_text="添加内容类型声明").first.click(timeout=5000,force=True); print("d-select force ok")
            except Exception as e2: print("d-select err",str(e2)[:80])
        await asyncio.sleep(2)
        opts=await page.evaluate(r"""()=>{const out=[]; document.querySelectorAll('.d-dropdown-item,.d-popover *,[class*="dropdown"] *,[class*="option"],[class*="popper"] *,[role=option],li').forEach(e=>{if(e.childElementCount>1||e.offsetParent===null)return;const t=(e.textContent||'').trim();if(t&&t.length>=2&&t.length<=18&&out.length<40)out.push(t);}); return [...new Set(out)];}""")
        print("OPTIONS:",json.dumps(opts,ensure_ascii=False))
        await page.screenshot(path="/tmp/xhs_ai4.jpg",type="jpeg",quality=70)
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
