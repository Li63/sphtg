import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle
CLICK_TAB=r"""(label) => {
    const el=[...document.querySelectorAll('*')].find(e=>e.childElementCount===0 && (e.textContent||'').trim()===label && e.offsetParent!==null);
    if(!el) return 'no-text';
    let n=el; for(let i=0;i<4&&n;i++,n=n.parentElement){ const r=n.getBoundingClientRect(); const o={bubbles:true,cancelable:true,view:window,clientX:r.left+r.width/2,clientY:r.top+r.height/2}; for(const t of ['pointerdown','mousedown','pointerup','mouseup','click']){try{n.dispatchEvent(new MouseEvent(t,o));}catch(e){}} }
    return 'dispatched';
}"""
DUMP=r"""() => { const o={inputs:[],texts:[]}; document.querySelectorAll('input[type=file]').forEach(e=>o.inputs.push({accept:(e.accept||'').slice(0,70),visible:e.offsetParent!==null,cls:String(e.className).slice(0,30)})); document.querySelectorAll('*').forEach(e=>{if(e.childElementCount>0||e.offsetParent===null)return;const t=(e.textContent||'').trim();if(t&&t.length<=16&&/上传|图文|拖拽|图片|添加/.test(t)&&o.texts.length<20)o.texts.push(t);}); o.texts=[...new Set(o.texts)]; return o; }"""
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-25.json").read_text(encoding="utf-8")))
    acc=Account(id=999820,platform_code="xiaohongshu",cookies=b); lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        try: await asyncio.wait_for(page.goto("https://creator.xiaohongshu.com/publish/publish?source=official&from=menu",wait_until="commit"),timeout=25)
        except Exception as e: print("goto",e)
        await asyncio.sleep(5)
        print("CLICK TAB:", await page.evaluate(CLICK_TAB,"上传图文"))
        await asyncio.sleep(3)
        print("AFTER:",json.dumps(await page.evaluate(DUMP),ensure_ascii=False))
        await page.screenshot(path="/tmp/xhs3.jpg",type="jpeg",quality=72)
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
