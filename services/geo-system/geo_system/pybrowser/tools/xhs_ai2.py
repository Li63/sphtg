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
    acc=Account(id=999971,platform_code="xiaohongshu",cookies=b)
    art=Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
    lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        registry.autodiscover(); pub=registry.get("xiaohongshu")
        await pub.open_editor(page,acc,art); await pub._upload_images(page,pub._gather_images(art))
        await asyncio.sleep(2)
        # 点「添加内容类型声明」d-select
        c=await page.evaluate(r"""()=>{const e=[...document.querySelectorAll('.d-select,.d-select-content,*')].find(x=>(x.textContent||'').trim()==='添加内容类型声明'&&x.offsetParent!==null); if(!e)return 'no'; const r=e.getBoundingClientRect(); const o={bubbles:true,cancelable:true,view:window,clientX:r.left+r.width/2,clientY:r.top+r.height/2}; for(const t of ['pointerdown','mousedown','pointerup','mouseup','click'])e.dispatchEvent(new MouseEvent(t,o)); return 'clicked';}""")
        print("click:",c); await asyncio.sleep(2)
        opts=await page.evaluate(r"""()=>{const out=[]; document.querySelectorAll('[class*="dropdown"] *,[class*="option"],[class*="popper"] *,[class*="d-select"] li,[role=option],.d-grid-item,.d-option').forEach(e=>{if(e.childElementCount>0||e.offsetParent===null)return;const t=(e.textContent||'').trim();if(t&&t.length<=16&&out.length<30)out.push(t);}); return [...new Set(out)];}""")
        print("OPTIONS:",json.dumps(opts,ensure_ascii=False))
        await page.screenshot(path="/tmp/xhs_aiopts.jpg",type="jpeg",quality=72)
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
