import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle
DUMP=r"""() => { const o={inputs:[],texts:[]}; document.querySelectorAll('input[type=file]').forEach(e=>o.inputs.push({accept:(e.accept||'').slice(0,60),visible:e.offsetParent!==null,cls:String(e.className).slice(0,30)})); document.querySelectorAll('*').forEach(e=>{if(e.childElementCount>0||e.offsetParent===null)return;const t=(e.textContent||'').trim();if(t&&t.length<=14&&/上传|图文|拖拽|标题|正文|话题|封面|声明|AI|图片/.test(t)&&o.texts.length<30)o.texts.push(t);}); o.texts=[...new Set(o.texts)]; return o; }"""
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-25.json").read_text(encoding="utf-8")))
    acc=Account(id=999810,platform_code="xiaohongshu",cookies=b); lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        try: await asyncio.wait_for(page.goto("https://creator.xiaohongshu.com/publish/publish?source=official&from=menu",wait_until="commit"),timeout=25)
        except Exception as e: print("goto",e)
        await asyncio.sleep(5)
        try:
            await page.get_by_text("上传图文",exact=True).first.click(timeout=5000)
            print("clicked 上传图文 via playwright")
        except Exception as e:
            print("click err",e)
        await asyncio.sleep(3)
        print("AFTER:",json.dumps(await page.evaluate(DUMP),ensure_ascii=False))
        await page.screenshot(path="/tmp/xhs2.jpg",type="jpeg",quality=72)
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
