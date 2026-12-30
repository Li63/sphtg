"""微信公众号图片机制诊断:进编辑器 → paste 图片观察 src 流转 → 枚举 file input → 点封面区看哪个 input 出现。"""
from __future__ import annotations

import asyncio
import base64
import json
import logging
from pathlib import Path

from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.publishers import registry
from app.schemas import Account, Article, CookieBundle

LIST_INPUTS_JS = r"""() => [...document.querySelectorAll('input[type=file]')].map((e,i)=>({
    i, accept: e.accept||'', cls: String(e.className).slice(0,40), id: e.id||'',
    name: e.name||'', visible: e.offsetParent!==null,
    parent: String((e.closest('[class]')||{}).className||'').slice(0,50)
}))"""

PASTE_JS = r"""(args) => {
    const b64=args[0], mime=args[1], name=args[2];
    const el=document.querySelector('.ProseMirror[data-geo-body="1"]');
    if(!el) return 'no-editor';
    const arr=Uint8Array.from(atob(b64),c=>c.charCodeAt(0));
    const file=new File([arr],name,{type:mime});
    const dt=new DataTransfer(); dt.items.add(file);
    const evt=new ClipboardEvent('paste',{clipboardData:dt,bubbles:true,cancelable:true});
    try{Object.defineProperty(evt,'clipboardData',{value:dt});}catch(e){}
    el.focus(); el.dispatchEvent(evt); return 'pasted';
}"""

IMGS_JS = r"""() => { const e=document.querySelector('.ProseMirror[data-geo-body="1"]'); return e? [...e.querySelectorAll('img')].map(im=>(im.src||'').slice(0,80)) : []; }"""
FIND_BODY_JS = r"""() => { const eds=[...document.querySelectorAll('.ProseMirror[contenteditable="true"]')].filter(e=>e.offsetParent!==null); if(!eds.length) return false; eds.sort((a,b)=>b.clientHeight-a.clientHeight); eds[0].setAttribute('data-geo-body','1'); eds[0].focus(); return true; }"""
CLICK_COVER_JS = r"""() => { const els=[...document.querySelectorAll('*')].filter(e=>e.childElementCount===0 && /拖拽或选择封面|选择封面|添加封面/.test((e.textContent||'').trim()) && e.offsetParent!==null); if(!els.length) return 'no-cover-text'; let n=els[0]; for(let i=0;i<5&&n;i++,n=n.parentElement){const r=n.getBoundingClientRect(); if(r.width>=80&&r.height>=60){n.click();return 'clicked';}} return 'no-tile'; }"""


async def main() -> None:
    logging.basicConfig(level=logging.ERROR)
    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    b = CookieBundle(**json.loads(Path("/tmp/ck-24.json").read_text(encoding="utf-8")))
    acc = Account(id=999500, platform_code="weixin_mp", cookies=b)
    lease = await pool.acquire(acc.id, "")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page = await lease.context.new_page()
        ini = _storage_init_script(acc)
        if ini:
            await page.add_init_script(ini)
        registry.autodiscover()
        pub = registry.get("weixin_mp")
        await pub.open_editor(page, acc, Article(title="probe"))
        await asyncio.sleep(2)
        print("BODY FOUND:", await page.evaluate(FIND_BODY_JS))
        print("FILE INPUTS (before):", json.dumps(await page.evaluate(LIST_INPUTS_JS), ensure_ascii=False))

        data = Path("/tmp/test-img1.jpg").read_bytes()
        b64 = base64.b64encode(data).decode()
        print("PASTE:", await page.evaluate(PASTE_JS, [b64, "image/jpeg", "img1.jpg"]))
        for t in range(10):
            await asyncio.sleep(2)
            imgs = await page.evaluate(IMGS_JS)
            print(f"[{t*2:02d}s] imgs:", json.dumps(imgs, ensure_ascii=False))
            if any("mmbiz" in s for s in imgs):
                print(">> mmbiz 成功!")
                break

        print("CLICK COVER:", await page.evaluate(CLICK_COVER_JS))
        await asyncio.sleep(2)
        print("FILE INPUTS (after cover click):", json.dumps(await page.evaluate(LIST_INPUTS_JS), ensure_ascii=False))
        await page.screenshot(path="/tmp/wx_img_probe.jpg", type="jpeg", quality=70)
    finally:
        await pool.release(lease)
        await pool.stop()


if __name__ == "__main__":
    asyncio.run(main())
