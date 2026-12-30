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
    acc=Account(id=999991,platform_code="smzdm",cookies=b); art=Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
    lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        registry.autodiscover(); await registry.get("smzdm").open_editor(page,acc,art); await asyncio.sleep(2)
        # 关浮层:枚举所有含产品全新升级祖先里的close/svg/i
        d=await page.evaluate(r"""()=>{const pop=[...document.querySelectorAll('*')].find(x=>/产品全新升级/.test(x.textContent||'')&&x.childElementCount<8); let root=pop; for(let i=0;i<6&&root;i++,root=root.parentElement){if(getComputedStyle(root).position==='fixed'||getComputedStyle(root).zIndex>1000)break;} if(!root)return 'no-root'; const cands=[...root.querySelectorAll('i,svg,span,div,button')].filter(e=>{const c=String(e.className)+' '+(e.getAttribute&&e.getAttribute('class')||''); const r=e.getBoundingClientRect(); return (/close|关闭/i.test(c)||(r.width<=30&&r.height<=30&&r.top<root.getBoundingClientRect().top+60&&r.right>root.getBoundingClientRect().right-60))&&e.offsetParent!==null;}); if(cands.length){cands[0].click();return 'closed:'+String(cands[0].className).slice(0,20);} root.style.display='none'; return 'hid-root';}""")
        print("DISMISS:",d); await asyncio.sleep(1.5)
        # 点封面 img-upload-btn,看 file input / 弹窗
        before=await page.evaluate(r"""()=>document.querySelectorAll('input[type=file]').length""")
        c=await page.evaluate(r"""()=>{const f=[...document.querySelectorAll('.el-form-item')].find(x=>/封面图/.test(x.textContent||'')); const b=f&&f.querySelector('.img-upload-btn'); if(!b)return 'no-btn'; b.scrollIntoView({block:'center'}); b.click(); return 'clicked';}""")
        print("CLICK COVER:",c); await asyncio.sleep(2.5)
        dump=await page.evaluate(r"""()=>{const o={files:[],dialog:[],btns:[]}; document.querySelectorAll('input[type=file]').forEach(e=>o.files.push({accept:(e.accept||'').slice(0,40),visible:e.offsetParent!==null,cls:String(e.className).slice(0,24)})); document.querySelectorAll('.el-dialog,[class*="dialog"],[class*="modal"]').forEach(e=>{if(e.offsetParent)o.dialog.push(String(e.className).slice(0,40));}); document.querySelectorAll('button,a,span,div').forEach(e=>{if(e.childElementCount>0||e.offsetParent===null)return;const t=(e.textContent||'').trim();if(t&&t.length<=10&&/上传|本地|图库|素材|确定|确认|从正文/.test(t)&&o.btns.length<15)o.btns.push(t);}); o.btns=[...new Set(o.btns)]; return o;}""")
        print("AFTER COVER:",json.dumps(dump,ensure_ascii=False))
        await page.screenshot(path="/tmp/smzdm_cover2.jpg",type="jpeg",quality=68)
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
