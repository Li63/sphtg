"""微信封面弹窗诊断:进编辑器→滚到封面区→点「拖拽或选择封面」→dump 弹窗(按钮/tab/file input)。"""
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

CLICK_COVER_JS = r"""() => {
    const els=[...document.querySelectorAll('*')].filter(e=>e.childElementCount===0 && /拖拽或选择封面|选择封面|添加封面/.test((e.textContent||'').trim()) && e.offsetParent!==null);
    if(!els.length) return 'no-cover-text';
    let n=els[0];
    for(let i=0;i<6&&n;i++,n=n.parentElement){const r=n.getBoundingClientRect(); if(r.width>=80&&r.height>=60){ n.scrollIntoView({block:'center'}); n.click(); return 'clicked@'+n.tagName+'.'+String(n.className).slice(0,30);}}
    return 'no-tile';
}"""

DUMP_JS = r"""() => {
    const out={inputs:[],dialogs:[],tabs:[],buttons:[]};
    document.querySelectorAll('input[type=file]').forEach(e=>out.inputs.push({accept:e.accept||'',cls:String(e.className).slice(0,30),id:e.id,visible:e.offsetParent!==null,parent:String((e.parentElement||{}).className||'').slice(0,40)}));
    // 弹窗容器
    document.querySelectorAll('[class*="dialog"],[class*="Dialog"],[class*="modal"],[class*="Modal"],[class*="popup"],[class*="layer"]').forEach(e=>{
        if(e.offsetParent===null) return; const r=e.getBoundingClientRect(); if(r.width<200||r.height<100) return;
        out.dialogs.push(String(e.className).slice(0,60));
    });
    // tab 文案
    document.querySelectorAll('[class*="tab"],[role=tab],li').forEach(e=>{
        if(e.offsetParent===null||e.childElementCount>0) return; const t=(e.textContent||'').trim();
        if(t&&t.length<=12&&/图片库|本地上传|从正文|上传|图库|选择/.test(t)) out.tabs.push(t);
    });
    document.querySelectorAll('button,a,[role=button]').forEach(e=>{
        if(e.offsetParent===null) return; const t=(e.textContent||'').trim();
        if(t&&t.length<=12&&out.buttons.length<30) out.buttons.push(t);
    });
    out.tabs=[...new Set(out.tabs)]; out.buttons=[...new Set(out.buttons)];
    return out;
}"""


async def main() -> None:
    logging.basicConfig(level=logging.ERROR)
    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    b = CookieBundle(**json.loads(Path("/tmp/ck-24.json").read_text(encoding="utf-8")))
    acc = Account(id=999600, platform_code="weixin_mp", cookies=b)
    lease = await pool.acquire(acc.id, "")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page = await lease.context.new_page()
        ini = _storage_init_script(acc)
        if ini:
            await page.add_init_script(ini)
        registry.autodiscover()
        await registry.get("weixin_mp").open_editor(page, acc, Article(title="probe"))
        await asyncio.sleep(2)
        print("CLICK COVER:", await page.evaluate(CLICK_COVER_JS))
        await asyncio.sleep(2.5)
        print("DUMP1:", json.dumps(await page.evaluate(DUMP_JS), ensure_ascii=False))
        await page.screenshot(path="/tmp/wx_cover1.jpg", type="jpeg", quality=72)
        # 尝试点「本地上传」/「上传」tab 再 dump
        clicked = await page.evaluate(r"""() => { const e=[...document.querySelectorAll('*')].find(x=>x.childElementCount===0 && /本地上传|上传图片|从本地/.test((x.textContent||'').trim()) && x.offsetParent!==null); if(e){e.click(); return (e.textContent||'').trim();} return ''; }""")
        print("CLICK 本地上传:", repr(clicked))
        await asyncio.sleep(2)
        print("DUMP2:", json.dumps(await page.evaluate(DUMP_JS), ensure_ascii=False))
        await page.screenshot(path="/tmp/wx_cover2.jpg", type="jpeg", quality=72)
    finally:
        await pool.release(lease)
        await pool.stop()


if __name__ == "__main__":
    asyncio.run(main())
