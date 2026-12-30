import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.publishers import registry
from app.schemas import Account, Article, CookieBundle
DUMP=r"""() => { const o={inputs:[],buttons:[],imgs:0}; document.querySelectorAll('input[type=file]').forEach(e=>o.inputs.push({accept:e.accept||'',visible:e.offsetParent!==null,parent:String((e.parentElement||{}).className||'').slice(0,40)})); document.querySelectorAll('button,a,[role=button]').forEach(e=>{if(e.offsetParent===null)return;const t=(e.textContent||'').trim();if(t&&t.length<=10&&o.buttons.length<25)o.buttons.push(t);}); o.buttons=[...new Set(o.buttons)]; o.imgs=document.querySelectorAll('[class*="dialog"] img,[class*="modal"] img,[class*="image_list"] img,[class*="material"] img').length; return o; }"""
async def main():
    logging.basicConfig(level=logging.ERROR)
    cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-24.json").read_text(encoding="utf-8")))
    acc=Account(id=999700,platform_code="weixin_mp",cookies=b); lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        registry.autodiscover()
        await registry.get("weixin_mp").open_editor(page,acc,Article(title="probe"))
        await asyncio.sleep(2)
        await page.evaluate(r"""() => { const els=[...document.querySelectorAll('.js_cover_btn,.select-cover__btn')]; if(els.length){els[0].scrollIntoView({block:'center'});els[0].click();} }""")
        await asyncio.sleep(2)
        c=await page.evaluate(r"""() => { const e=[...document.querySelectorAll('*')].find(x=>x.childElementCount===0 && /从图片库选择/.test((x.textContent||'').trim()) && x.offsetParent!==null); if(e){e.click();return 'ok';} return 'no'; }""")
        print("click 从图片库选择:",c); await asyncio.sleep(3)
        print("DUMP:",json.dumps(await page.evaluate(DUMP),ensure_ascii=False))
        await page.screenshot(path="/tmp/wx_lib.jpg",type="jpeg",quality=72)
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
