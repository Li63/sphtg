import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle
DUMP=r"""() => { const o={url:location.href,inputs:[],titles:[],editors:[],texts:[]}; document.querySelectorAll('input[type=file]').forEach(e=>o.inputs.push({accept:(e.accept||'').slice(0,50),visible:e.offsetParent!==null,cls:String(e.className).slice(0,30)})); document.querySelectorAll('input[type=text],textarea').forEach(e=>{if(e.offsetParent===null)return;o.titles.push({tag:e.tagName,ph:(e.placeholder||'').slice(0,20),cls:String(e.className).slice(0,30),id:e.id});}); document.querySelectorAll('[contenteditable="true"],iframe').forEach(e=>o.editors.push(e.tagName+'.'+String(e.className).slice(0,30)+(e.id?'#'+e.id:''))); document.querySelectorAll('button,a,span').forEach(e=>{if(e.childElementCount>0||e.offsetParent===null)return;const t=(e.textContent||'').trim();if(t&&t.length<=8&&/发布|封面|图片|插入|提交|保存|声明|原创|AI/.test(t)&&o.texts.length<20)o.texts.push(t);}); o.texts=[...new Set(o.texts)]; return o; }"""
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-26.json").read_text(encoding="utf-8")))
    acc=Account(id=999910,platform_code="smzdm",cookies=b); lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        try: await asyncio.wait_for(page.goto("https://post.smzdm.com/",wait_until="commit"),timeout=25)
        except Exception as e: print("goto",e)
        await asyncio.sleep(4)
        # 点「打开编辑器写作」(可能开新标签)
        before=len(page.context.pages)
        await page.evaluate(r"""()=>{const e=[...document.querySelectorAll('a,span,button,div')].find(x=>x.childElementCount<=1&&/打开编辑器写作|打开编辑器|去写文章/.test((x.textContent||'').trim())&&x.offsetParent!==null); if(e)e.click();}""")
        await asyncio.sleep(4)
        pages=page.context.pages
        ed = pages[-1] if len(pages)>before else page
        try: await ed.wait_for_load_state("load",timeout=12)
        except: pass
        await asyncio.sleep(3)
        print("EDITOR:",json.dumps(await ed.evaluate(DUMP),ensure_ascii=False))
        await ed.screenshot(path="/tmp/smzdm_ed.jpg",type="jpeg",quality=72)
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
