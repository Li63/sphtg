"""针对性探针:抓首页不显示昵称的 5 个平台(baijiahao/smzdm/zhihu/jianshu/bilibili)。
跑法:docker exec geo-pybrowser-py python -m tools.probe_names2 [code...]
"""
from __future__ import annotations

import asyncio
import json
import logging
import sys
from pathlib import Path

from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle

STRATS = {
    "baijiahao": ("https://baijiahao.baidu.com/builder/rc/home", "header"),
    "smzdm": ("https://post.smzdm.com/", "dump"),
    "zhihu": ("https://www.zhihu.com/people/me", "zhihu"),
    "jianshu": ("https://www.jianshu.com/settings/basic", "jianshu"),
    "bilibili": ("https://member.bilibili.com/platform/home", "bili"),
}

_HEADER_JS = r"""(() => {
  function clean(s){return (s||'').replace(/\s+/g,' ').trim();}
  var out=[], seen={};
  document.querySelectorAll('button,span,div,a,p').forEach(function(el){
    if(el.children&&el.children.length>2) return;
    var r=el.getBoundingClientRect();
    if(r.width<=0||r.height<=0||el.offsetParent===null) return;
    if(r.top>70||r.left<window.innerWidth*0.55) return;   // 仅右上角条带
    var t=clean(el.innerText);
    if(!t||t.length<2||t.length>24) return;
    var s=el.tagName.toLowerCase()+(el.className&&typeof el.className==='string'?'.'+el.className.trim().split(/\s+/).slice(0,2).join('.'):'');
    var k=t+'|'+s; if(seen[k])return; seen[k]=1;
    out.push({text:t, sel:s, x:Math.round(r.left)});
  });
  return out.slice(0,25);
})()"""

_DUMP_JS = r"""(() => {
  function clean(s){return (s||'').replace(/\s+/g,' ').trim();}
  var out=[], seen={};
  document.querySelectorAll('[class*="name" i],[class*="nick" i],[class*="user" i],[class*="avatar" i]').forEach(function(el){
    if(el.children&&el.children.length>3) return;
    var t=clean(el.innerText);
    if(!t||t.length<2||t.length>24) return;
    var r=el.getBoundingClientRect(); if(r.width<=0||r.height<=0||el.offsetParent===null) return;
    var s=el.tagName.toLowerCase()+(el.className&&typeof el.className==='string'?'.'+el.className.trim().split(/\s+/).slice(0,2).join('.'):'');
    var k=t+'|'+s; if(seen[k])return; seen[k]=1;
    out.push({text:t, sel:s, x:Math.round(r.left), y:Math.round(r.top)});
  });
  return out.slice(0,30);
})()"""

_ZHIHU_JS = r"""(() => {
  var el=document.querySelector('.ProfileHeader-name,[class*="ProfileHeader-name"]');
  return el?(el.innerText||'').trim():'';
})()"""

_JIANSHU_JS = r"""(() => {
  var i=document.querySelector('input#user_nickname,input[name="user[nickname]"]');
  if(i&&i.value) return i.value.trim();
  var el=document.querySelector('.name,[class*="nickname"]');
  return el?(el.innerText||'').trim():'';
})()"""

_BILI_JS = r"""(async () => {
  try{
    var r=await fetch('https://api.bilibili.com/x/web-interface/nav',{credentials:'include'});
    var j=await r.json();
    return (j&&j.data&&j.data.uname)||'';
  }catch(e){return 'ERR:'+e;}
})()"""


async def one(pool, code, url, strat, out_dir):
    try:
        bundle = CookieBundle(**json.loads(Path(f"/tmp/ck-{code}.json").read_text(encoding="utf-8")))
    except Exception as exc:  # noqa: BLE001
        return {"code": code, "err": f"no cookie: {exc}"}
    acc = Account(id=795000 + abs(hash(code)) % 1000, platform_code=code, cookies=bundle)
    lease = await pool.acquire(acc.id, "")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page = await lease.context.new_page()
        init = _storage_init_script(acc)
        if init:
            await page.add_init_script(init)
        try:
            await asyncio.wait_for(page.goto(url, wait_until="commit"), timeout=30)
        except Exception:  # noqa: BLE001
            pass
        try:
            await page.wait_for_load_state("load", timeout=15)
        except Exception:  # noqa: BLE001
            pass
        await asyncio.sleep(4.0)
        res = {"code": code, "url_final": page.url}
        try:
            if strat == "header":
                res["cands"] = await asyncio.wait_for(page.evaluate(_HEADER_JS), timeout=8)
            elif strat == "dump":
                res["cands"] = await asyncio.wait_for(page.evaluate(_DUMP_JS), timeout=8)
            elif strat == "zhihu":
                res["name"] = await asyncio.wait_for(page.evaluate(_ZHIHU_JS), timeout=8)
            elif strat == "jianshu":
                res["name"] = await asyncio.wait_for(page.evaluate(_JIANSHU_JS), timeout=8)
            elif strat == "bili":
                res["name"] = await asyncio.wait_for(page.evaluate(_BILI_JS), timeout=12)
        except Exception as exc:  # noqa: BLE001
            res["err"] = str(exc)
        try:
            await page.screenshot(path=str(out_dir / f"p2-{code}.jpg"), type="jpeg", quality=70)
        except Exception:  # noqa: BLE001
            pass
        await page.close()
        return res
    finally:
        await pool.release(lease)


async def main():
    logging.basicConfig(level=logging.ERROR)
    out_dir = Path("/tmp/probe-names2")
    out_dir.mkdir(parents=True, exist_ok=True)
    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    only = [a for a in sys.argv[1:] if a in STRATS] or list(STRATS)
    try:
        for code in only:
            url, strat = STRATS[code]
            r = await one(pool, code, url, strat, out_dir)
            print(json.dumps(r, ensure_ascii=False), flush=True)
    finally:
        await pool.stop()


if __name__ == "__main__":
    asyncio.run(main())
