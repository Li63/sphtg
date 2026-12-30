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
    acc=Account(id=999881,platform_code="xiaohongshu",cookies=b); art=Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
    lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        registry.autodiscover(); pub=registry.get("xiaohongshu")
        await pub.open_editor(page,acc,art); await pub._upload_images(page,pub._gather_images(art)); await asyncio.sleep(2)
        # dump 所有含"发布"的元素 + 底部区域可点元素
        r=await page.evaluate(r"""()=>{const out=[]; document.querySelectorAll('button,[role=button],div,span,a').forEach(e=>{if(e.offsetParent===null)return;const t=(e.textContent||'').trim(); if(t.includes('发布')&&t.length<=8){const r=e.getBoundingClientRect(); const cs=getComputedStyle(e); out.push({t:JSON.stringify(t),tag:e.tagName,cls:String(e.className).slice(0,30),ch:e.childElementCount,y:Math.round(r.top),bg:cs.backgroundColor.slice(0,20)});}}); return out.slice(0,15);}""")
        print("含发布元素:",json.dumps(r,ensure_ascii=False))
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
