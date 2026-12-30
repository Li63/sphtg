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
    acc=Account(id=999972,platform_code="xiaohongshu",cookies=b)
    art=Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
    lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        registry.autodiscover(); pub=registry.get("xiaohongshu")
        await pub.open_editor(page,acc,art); await pub._upload_images(page,pub._gather_images(art))
        await asyncio.sleep(2)
        # 点最后一个「添加内容类型声明」
        await page.evaluate(r"""()=>{const els=[...document.querySelectorAll('*')].filter(x=>(x.textContent||'').trim()==='添加内容类型声明'&&x.offsetParent!==null); const e=els[els.length-1]; e.scrollIntoView({block:'center'}); const r=e.getBoundingClientRect(); const o={bubbles:true,cancelable:true,view:window,clientX:r.left+r.width/2,clientY:r.top+r.height/2}; for(const t of ['pointerdown','mousedown','pointerup','mouseup','click'])e.dispatchEvent(new MouseEvent(t,o));}""")
        await asyncio.sleep(2.5)
        # dump 所有可见短文本(找选项)
        opts=await page.evaluate(r"""()=>{const out=[]; document.querySelectorAll('li,[role=option],.d-option,.d-grid-item,div,span,p').forEach(e=>{if(e.childElementCount>1||e.offsetParent===null)return;const t=(e.textContent||'').trim();if(t&&t.length>=2&&t.length<=18&&out.length<60)out.push(t);}); return [...new Set(out)];}""")
        print("VISIBLE:",json.dumps(opts,ensure_ascii=False))
        await page.screenshot(path="/tmp/xhs_aidd.jpg",type="jpeg",quality=70)
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
