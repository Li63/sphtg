import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.publishers import registry
from app.schemas import Account, Article, CookieBundle
DUMP=r"""()=>{const out=[];document.querySelectorAll('button,[role=button],div,span').forEach(e=>{if(e.offsetParent===null||e.childElementCount>1)return;const t=(e.textContent||'').trim();if(t==='发布'||t==='暂存离开'){const rc=e.getBoundingClientRect();out.push({t,tag:e.tagName,cls:String(e.className).slice(0,22),y:Math.round(rc.top),vy:rc.top>=0&&rc.top<window.innerHeight});}});return out;}"""
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-25.json").read_text(encoding="utf-8")))
    acc=Account(id=994003,platform_code="xiaohongshu",cookies=b); art=Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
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
        await page.keyboard.press("Escape"); await asyncio.sleep(1)
        # 找页面真正的滚动容器并滚到顶
        await page.evaluate("()=>{window.scrollTo(0,0); document.querySelectorAll('*').forEach(e=>{if(e.scrollHeight>e.clientHeight+100)e.scrollTop=0;});}")
        await asyncio.sleep(1.5)
        print("TOP:",json.dumps(await page.evaluate(DUMP),ensure_ascii=False))
        await page.screenshot(path="/tmp/xhs_top.jpg",type="jpeg",quality=70)
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
