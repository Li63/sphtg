"""smzdm 编辑器捕获 v3:包含文本匹配「打开编辑器写作」→ 走可点祖先点击 → 同页跳转/新标签都查。"""
from __future__ import annotations

import asyncio
import json
import logging
from pathlib import Path

from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle

DUMP = r"""() => {
    const o={url:location.href,title:document.title,fileInputs:[],textInputs:[],editors:[],btns:[]};
    document.querySelectorAll('input[type=file]').forEach(e=>o.fileInputs.push({accept:(e.accept||'').slice(0,50),visible:e.offsetParent!==null,cls:String(e.className).slice(0,30),id:e.id}));
    document.querySelectorAll('input[type=text],textarea').forEach(e=>{if(e.offsetParent===null)return;o.textInputs.push({tag:e.tagName,ph:(e.placeholder||'').slice(0,24),cls:String(e.className).slice(0,30),id:e.id});});
    document.querySelectorAll('[contenteditable="true"],iframe,.ProseMirror,.ql-editor').forEach(e=>{o.editors.push(e.tagName+'.'+String(e.className).slice(0,30)+(e.id?'#'+e.id:''));});
    document.querySelectorAll('button,a,span,div').forEach(e=>{if(e.childElementCount>0||e.offsetParent===null)return;const t=(e.textContent||'').trim();if(t&&t.length<=10&&/发布|提交|封面|插入|上传|保存|草稿|声明|原创|AI/.test(t)&&o.btns.length<25)o.btns.push(t);});
    o.btns=[...new Set(o.btns)];
    return o;
}"""

CLICK = r"""() => {
    const all=[...document.querySelectorAll('a,button,div,span,p')];
    const el=all.find(e=>(e.textContent||'').trim().replace(/\s/g,'').includes('打开编辑器写作') && (e.textContent||'').length<30 && e.offsetParent!==null);
    if(!el) return 'no-text';
    let n=el;
    for(let i=0;i<4&&n;i++,n=n.parentElement){
        if(n.tagName==='A'&&n.href){ return 'href:'+n.href; }
    }
    const r=el.getBoundingClientRect();
    const o={bubbles:true,cancelable:true,view:window,clientX:r.left+r.width/2,clientY:r.top+r.height/2};
    for(const t of ['pointerdown','mousedown','pointerup','mouseup','click']){ try{el.dispatchEvent(new MouseEvent(t,o));}catch(e){} }
    return 'clicked';
}"""


async def main() -> None:
    logging.basicConfig(level=logging.ERROR)
    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    b = CookieBundle(**json.loads(Path("/tmp/ck-26.json").read_text(encoding="utf-8")))
    acc = Account(id=999940, platform_code="smzdm", cookies=b)
    lease = await pool.acquire(acc.id, "")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page = await lease.context.new_page()
        ini = _storage_init_script(acc)
        if ini:
            await page.add_init_script(ini)
        await asyncio.wait_for(page.goto("https://post.smzdm.com/tougao/", wait_until="commit"), timeout=25)
        await asyncio.sleep(7)
        ed = page
        try:
            await ed.wait_for_load_state("load", timeout=15)
        except Exception:
            pass
        await asyncio.sleep(3)
        print("EDITOR:", json.dumps(await ed.evaluate(DUMP), ensure_ascii=False))
        await ed.screenshot(path="/tmp/smzdm_ed.jpg", type="jpeg", quality=72)
    finally:
        await pool.release(lease)
        await pool.stop()


if __name__ == "__main__":
    asyncio.run(main())
