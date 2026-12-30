import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-26.json").read_text(encoding="utf-8")))
    acc=Account(id=999999,platform_code="smzdm",cookies=b); lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        # 1) 打开刚才的编辑器URL,看状态
        await asyncio.wait_for(page.goto("https://post.smzdm.com/edit/a95dvgoo",wait_until="commit"),timeout=25); await asyncio.sleep(5)
        st=await page.evaluate(r"""()=>{const b=document.body?document.body.innerText:''; const m=b.match(/草稿|审核中|审核未通过|已发布|待审核|发布成功|已提交|未通过/g); return {url:location.href,status:[...new Set(m||[])],title:(document.querySelector('input[placeholder*=标题],textarea[placeholder*=标题]')||{}).value||''};}""")
        print("EDITOR状态:",json.dumps(st,ensure_ascii=False))
        # 2) 个人中心文章tab
        await asyncio.wait_for(page.goto("https://zhiyou.smzdm.com/user",wait_until="commit"),timeout=25); await asyncio.sleep(4)
        await page.evaluate(r"""()=>{const e=[...document.querySelectorAll('a,span,li,div')].find(x=>x.childElementCount<=2&&/^文章\s*\d*$/.test((x.textContent||'').trim())&&x.offsetParent!==null); if(e)e.click();}""")
        await asyncio.sleep(3)
        arts=await page.evaluate(r"""()=>{const out=[]; document.querySelectorAll('[class*="article"],[class*="item"],li,tr').forEach(e=>{const t=(e.textContent||'').replace(/\s+/g,' ').trim(); if(/GEO测试|封面与插图/.test(t)){const a=e.querySelector('a[href]'); out.push({t:t.slice(0,50),href:a?a.href:''});}}); return out.slice(0,5);}""")
        print("个人中心我的文章(含GEO测试):",json.dumps(arts,ensure_ascii=False))
        await page.screenshot(path="/tmp/smzdm_status.jpg",type="jpeg",quality=72)
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
