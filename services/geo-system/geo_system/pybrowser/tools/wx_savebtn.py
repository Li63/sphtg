import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.publishers import registry
from app.schemas import Account, Article, CookieBundle
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    b=CookieBundle(**json.loads(Path("/tmp/ck-24.json").read_text(encoding="utf-8")))
    acc=Account(id=993001,platform_code="weixin_mp",cookies=b); art=Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
    from app.schemas import PublishOpts
    lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        registry.autodiscover(); pub=registry.get("weixin_mp")
        await pub.open_editor(page,acc,art); await asyncio.sleep(2)
        await pub._fill_title(page,art.title); await pub._fill_body(page,art,None)
        await pub._upload_cover(page,art.cover_local_path)
        await asyncio.sleep(2)
        r=await page.evaluate(r"""()=>{const out={btns:[],save:[],autosave:'',url:location.href.slice(0,80),mask:false}; document.querySelectorAll('button,a,[role=button]').forEach(e=>{if(e.offsetParent===null)return;const t=(e.textContent||'').trim();if(t&&t.length<=8&&/保存|草稿|发表|预览/.test(t)){const rc=e.getBoundingClientRect();out.btns.push({t,tag:e.tagName,cls:String(e.className).slice(0,24),y:Math.round(rc.top),vis:rc.width>0});}}); document.querySelectorAll('*').forEach(e=>{const t=(e.textContent||'').trim();if(/草稿已保存|草稿保存中|已保存/.test(t)&&t.length<=12&&!out.autosave)out.autosave=t;}); out.mask=!!document.querySelector('.weui-desktop-dialog__wrp:not([style*=none]),.weui-mask:not([style*=none])'); return out;}""")
        print("SAVEBTN:",json.dumps(r,ensure_ascii=False))
        await page.screenshot(path="/tmp/wx_save.jpg",type="jpeg",quality=70)
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
