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
    acc=Account(id=999993,platform_code="smzdm",cookies=b); art=Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
    lease=await pool.acquire(acc.id,"")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page=await lease.context.new_page(); ini=_storage_init_script(acc)
        if ini: await page.add_init_script(ini)
        registry.autodiscover(); pub=registry.get("smzdm")
        await pub.open_editor(page,acc,art); await asyncio.sleep(2)
        await pub._dismiss_guide(page)
        # 点封面btn + 传图
        await page.evaluate(r"""()=>{const f=[...document.querySelectorAll('.el-form-item')].find(x=>/封面图/.test(x.textContent||'')); f.querySelector('.img-upload-btn').click();}""")
        await asyncio.sleep(1.5)
        inp=await page.query_selector("input[type='file'][accept*='image']")
        await inp.set_input_files("/tmp/test-cover.jpg"); await asyncio.sleep(3)
        # dump 设为封面图 元素结构 + 关闭按钮
        r=await page.evaluate(r"""()=>{const o={setbtn:[],close:[]}; document.querySelectorAll('*').forEach(e=>{if(e.offsetParent===null)return;const t=(e.textContent||'').trim();if(/设为封面/.test(t)&&t.length<=10)o.setbtn.push({tag:e.tagName,cls:String(e.className).slice(0,30),children:e.childElementCount});}); document.querySelectorAll('i,svg,span,button,a').forEach(e=>{if(e.offsetParent===null)return;const c=String(e.className);if(/close|关闭|icon-close|el-icon/i.test(c)&&e.getBoundingClientRect().top<200)o.close.push({tag:e.tagName,cls:c.slice(0,30)});}); return o;}""")
        print("STRUCT:",json.dumps(r,ensure_ascii=False))
        # 试合成hover+click设为封面
        c=await page.evaluate(r"""()=>{const el=[...document.querySelectorAll('*')].find(e=>e.offsetParent!==null&&/设为封面/.test((e.textContent||'').trim())&&(e.textContent||'').trim().length<=10); if(!el)return 'no'; const img=el.closest('[class*="item"],[class*="img"],li,div'); const r=(img||el).getBoundingClientRect(); const o={bubbles:true,cancelable:true,view:window,clientX:r.left+r.width/2,clientY:r.top+r.height/2}; for(const t of ['pointerover','mouseover','mouseenter','mousemove'])(img||el).dispatchEvent(new MouseEvent(t,o)); const r2=el.getBoundingClientRect(); const o2={bubbles:true,cancelable:true,view:window,clientX:r2.left+r2.width/2,clientY:r2.top+r2.height/2}; for(const t of ['pointerdown','mousedown','pointerup','mouseup','click'])el.dispatchEvent(new MouseEvent(t,o2)); return 'hovered+clicked';}""")
        print("SETCOVER:",c); await asyncio.sleep(2)
        st=await page.evaluate(r"""()=>{const f=[...document.querySelectorAll('.el-form-item')].find(x=>/封面图/.test(x.textContent||'')); return {coverHasImg: !!(f&&f.querySelector('img')), modalOpen:/已上传图片|本地上传/.test(document.body.innerText||'')};}""")
        print("STATE:",json.dumps(st,ensure_ascii=False))
    finally:
        await pool.release(lease); await pool.stop()
asyncio.run(main())
