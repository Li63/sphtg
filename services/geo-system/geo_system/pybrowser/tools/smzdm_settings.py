"""smzdm 编辑器「发布设置」面板探测:进编辑器→点发布设置→dump 封面/AI声明/分类控件 + file input + 截图。"""
from __future__ import annotations

import asyncio
import json
import logging
from pathlib import Path

from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.publishers import registry
from app.schemas import Account, Article, CookieBundle

DUMP = r"""() => {
    const o={files:[],hits:[],btns:[]};
    document.querySelectorAll('input[type=file]').forEach(e=>o.files.push({accept:(e.accept||'').slice(0,40),visible:e.offsetParent!==null,cls:String(e.className).slice(0,30)}));
    const re=/封面|声明|AI生成|AI创作|原创|首图|缩略图|题图|内容类型/;
    document.querySelectorAll('*').forEach(e=>{if(e.childElementCount>2||e.offsetParent===null)return;const t=(e.textContent||'').trim();if(t&&t.length<=18&&re.test(t)&&o.hits.length<25)o.hits.push({t:t.slice(0,18),tag:e.tagName,cls:String(e.className).slice(0,26)});});
    document.querySelectorAll('button,a,span,div').forEach(e=>{if(e.childElementCount>0||e.offsetParent===null)return;const t=(e.textContent||'').trim();if(t&&t.length<=8&&/发布设置|高级|设置|封面|提交|发布/.test(t)&&o.btns.length<15)o.btns.push(t);});
    o.hits=o.hits.filter((v,i,a)=>a.findIndex(x=>x.t===v.t)===i); o.btns=[...new Set(o.btns)];
    return o;
}"""


async def main() -> None:
    logging.basicConfig(level=logging.ERROR)
    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    b = CookieBundle(**json.loads(Path("/tmp/ck-26.json").read_text(encoding="utf-8")))
    acc = Account(id=999980, platform_code="smzdm", cookies=b)
    art = Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
    lease = await pool.acquire(acc.id, "")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page = await lease.context.new_page()
        ini = _storage_init_script(acc)
        if ini:
            await page.add_init_script(ini)
        registry.autodiscover()
        pub = registry.get("smzdm")
        await pub.open_editor(page, acc, art)
        await asyncio.sleep(2)
        print("BEFORE:", json.dumps(await page.evaluate(DUMP), ensure_ascii=False))
        # 点「发布设置」
        await page.evaluate(r"""()=>{const e=[...document.querySelectorAll('*')].find(x=>x.childElementCount<=2&&/发布设置/.test((x.textContent||'').trim())&&(x.textContent||'').trim().length<=8&&x.offsetParent!==null); if(e){e.scrollIntoView({block:'center'});const r=e.getBoundingClientRect();const o={bubbles:true,cancelable:true,view:window,clientX:r.left+r.width/2,clientY:r.top+r.height/2};for(const t of ['pointerdown','mousedown','pointerup','mouseup','click'])e.dispatchEvent(new MouseEvent(t,o));}}""")
        await asyncio.sleep(2.5)
        print("AFTER 发布设置:", json.dumps(await page.evaluate(DUMP), ensure_ascii=False))
        await page.screenshot(path="/tmp/smzdm_set.jpg", type="jpeg", quality=68)
    finally:
        await pool.release(lease)
        await pool.stop()


if __name__ == "__main__":
    asyncio.run(main())
