# -*- coding: utf-8 -*-
"""dump 用户区:头像 img(alt/title/src)+ 其祖先链 innerText + aria-label 含 user/menu/设置 的元素文本 +
左下角/右上角区域文本。用法: python -m tools.dump_user <home_url> <cookies.json>
"""
import asyncio
import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))
from app.api.metric import _cookies_to_cdp  # noqa: E402
from app.config import get_config  # noqa: E402
from app.logging import get_logger, setup_logging  # noqa: E402
from app.pool import BrowserPool  # noqa: E402
from app.prober import common  # noqa: E402
from app.schemas import Account, CookieBundle  # noqa: E402

JS = r"""(function(){
  function clean(s){ return (s||'').replace(/\s+/g,' ').trim().slice(0,60); }
  var out = {avatars:[], aria:[], corners:[]};
  document.querySelectorAll('img[class*="avatar" i],[class*="avatar" i] img,img[class*="Avatar"]').forEach(function(img){
    var anc=[]; var n=img;
    for(var i=0;i<7&&n;i++){ n=n.parentElement; if(!n)break; var t=clean(n.innerText); if(t) anc.push((n.className||n.tagName).toString().split(' ').slice(0,2).join('.')+':'+t); }
    out.avatars.push({alt:img.alt||'',title:img.title||'',anc:anc.slice(0,4)});
  });
  document.querySelectorAll('[aria-label*="ser" i],[aria-label*="enu" i],[aria-label*="设置"],[aria-label*="账号"],[aria-label*="个人"]').forEach(function(e){
    out.aria.push({label:e.getAttribute('aria-label'),text:clean(e.innerText),near:clean(e.parentElement&&e.parentElement.innerText)});
  });
  // 左下/右上角:viewport 四角附近最深的短文本元素
  var vw=innerWidth,vh=innerHeight;
  document.querySelectorAll('div,span,a,button').forEach(function(e){
    if(e.children.length>1)return; var t=clean(e.innerText); if(!t||t.length>20)return;
    var r=e.getBoundingClientRect(); if(r.width<=0)return;
    var bl=(r.left<260&&r.top>vh-160), tr=(r.right>vw-260&&r.top<120);
    if(bl) out.corners.push({pos:'BL',cls:(e.className||'').toString().split(' ')[0],text:t});
    else if(tr) out.corners.push({pos:'TR',cls:(e.className||'').toString().split(' ')[0],text:t});
  });
  // 去重 corners
  var seen={}; out.corners=out.corners.filter(function(c){var k=c.pos+c.text;if(seen[k])return false;seen[k]=1;return true;}).slice(0,14);
  return JSON.stringify(out);
})()"""


async def main() -> None:
    setup_logging("warning")
    home = sys.argv[1]
    bundle = CookieBundle(**json.loads(Path(sys.argv[2]).read_text(encoding="utf-8")))
    acc = Account(id=999204, platform_code="x", cookies=bundle)
    pool = BrowserPool(get_config(), get_logger("pool"))
    await pool.start()
    lease = await pool.acquire(acc.id, "")
    page = None
    try:
        cks = _cookies_to_cdp(acc)
        for c in cks:
            if "domain" not in c:
                c["url"] = home
        await lease.context.apply_cookies(cks)
        page = await lease.context.new_page()
        await common.inject_stealth(page)
        try:
            await page.goto(home, wait_until="load", timeout=25000)
        except Exception as e:  # noqa: BLE001
            print("goto err:", e)
        if bundle.localStorage:
            await common.apply_local_storage(page, bundle.localStorage)
            try:
                await page.reload(wait_until="load", timeout=25000)
            except Exception:  # noqa: BLE001
                pass
        await asyncio.sleep(6)
        print(await page.evaluate(JS))
    finally:
        if page is not None:
            await page.close()
        await pool.release(lease)
        await pool.stop()


asyncio.run(main())
