import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.publishers import registry
from app.schemas import Account, Article, CookieBundle
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-26.json").read_text(encoding="utf-8")))
    acc=Account(id=999992,platform_code="smzdm",cookies=b); art=Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
    lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        registry.autodiscover(); await registry.get("smzdm").open_editor(page,acc,art); await asyncio.sleep(2)
        # dump 创作声明 el-form-item 内部所有元素(tag/class/text/可点)
        r=await page.evaluate(r"""()=>{const f=[...document.querySelectorAll('.el-form-item')].find(x=>/创作声明/.test(x.textContent||'')); if(!f)return 'no-form-item'; const out=[]; f.querySelectorAll('*').forEach(e=>{const t=(e.textContent||'').trim(); if(t&&t.length<=24)out.push({tag:e.tagName,cls:String(e.className).slice(0,28),t:t.slice(0,24)});}); return out.slice(0,25);}""")
        print("创作声明结构:",json.dumps(r,ensure_ascii=False))
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
