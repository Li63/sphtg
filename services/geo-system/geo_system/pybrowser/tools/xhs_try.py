import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.publishers import registry
from app.schemas import Account, Article, CookieBundle
posts=[]
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-25.json").read_text(encoding="utf-8")))
    acc=Account(id=994010,platform_code="xiaohongshu",cookies=b); art=Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
    lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        def on_resp(r):
            u=r.url or ''
            if 'xiaohongshu.com' in u and r.request.method=='POST' and not any(k in u for k in ['apm','/sec/','redcaptcha','sbtsource','/collect','track','loghub','/pj','getconfig','/data','beacon']):
                posts.append(u[:75])
        page.on('response',on_resp)
        registry.autodiscover(); pub=registry.get("xiaohongshu")
        await pub.open_editor(page,acc,art); await pub._upload_images(page,pub._gather_images(art))
        await pub._fill_title(page,art.title[:20]); await pub._fill_body(page,art)
        try: await page.locator("input[placeholder*='标题']").first.click(timeout=3000)
        except: pass
        await page.keyboard.press("Escape"); await asyncio.sleep(1)
        W=await page.evaluate("()=>window.innerWidth"); H=await page.evaluate("()=>window.innerHeight")
        print("viewport",W,H)
        # 试法A: 滚到底 + 坐标点击底部发布位置(右于中心)
        await page.evaluate("()=>window.scrollTo(0,document.body.scrollHeight)"); await asyncio.sleep(1)
        posts.clear()
        for (px,py) in [(0.56,0.97),(0.56,0.95),(0.52,0.97)]:
            await page.mouse.click(W*px, H*py); await asyncio.sleep(1.5)
            if posts: print(f"坐标({px},{py})后POST:",posts[:5]); break
        else: print("坐标点击无note POST")
        await page.screenshot(path="/tmp/xhs_try.jpg",type="jpeg",quality=68)
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
