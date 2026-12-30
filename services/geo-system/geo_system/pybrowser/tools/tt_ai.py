import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-toutiao.json").read_text(encoding="utf-8")))
    acc=Account(id=999997,platform_code="toutiao",cookies=b); lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        await asyncio.wait_for(page.goto("https://mp.toutiao.com/profile_v4/graphic/publish",wait_until="commit"),timeout=25)
        await asyncio.sleep(5)
        # 展开「发文设置」
        try:
            await page.get_by_text("发文设置",exact=True).first.click(timeout=5000); print("expand发文设置 ok")
        except Exception as e: print("expand err",str(e)[:60])
        await asyncio.sleep(2)
        # dump 创作来源/声明 相关
        r=await page.evaluate(r"""()=>{const out=[]; document.querySelectorAll('*').forEach(e=>{if(e.childElementCount>1||e.offsetParent===null)return;const t=(e.textContent||'').trim();if(t&&t.length<=20&&/创作来源|声明|AI|取材|虚构|原创|引用/.test(t)&&out.length<30)out.push({t:t.slice(0,20),tag:e.tagName,cls:String(e.className).slice(0,24)});}); return out.filter((v,i,a)=>a.findIndex(x=>x.t===v.t)===i);}""")
        print("CONTROLS:",json.dumps(r,ensure_ascii=False))
        await page.screenshot(path="/tmp/tt_ai.jpg",type="jpeg",quality=70)
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
