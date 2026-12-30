"""最后两个平台 zhihu/baijiahao 的昵称抓取。
docker exec geo-pybrowser-py python -m tools.probe_names3
"""
from __future__ import annotations

import asyncio
import json
import logging
from pathlib import Path

from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle

_ZHIHU_API_JS = r"""(async () => {
  try{
    var r=await fetch('https://www.zhihu.com/api/v4/me?include=name', {credentials:'include', headers:{'x-requested-with':'fetch'}});
    var j=await r.json();
    return (j&&j.name)||('STATUS:'+r.status);
  }catch(e){return 'ERR:'+e;}
})()"""

_ZHIHU_AVATAR_JS = r"""(() => {
  function clean(s){return (s||'').replace(/\s+/g,' ').trim();}
  var out=[];
  document.querySelectorAll('.Popover-content a,[role="menu"] a,.AppHeaderUserMenu a,[class*="UserMenu"] a,[class*="Popover"] [class*="name" i]').forEach(function(el){
    var t=clean(el.innerText); if(t&&t.length>=2&&t.length<=24) out.push({text:t, sel:el.tagName.toLowerCase()+'.'+(el.className||'').trim().split(/\s+/).slice(0,2).join('.'), href:el.href||''});
  });
  return out.slice(0,20);
})()"""

_BJH_DUMP_JS = r"""(() => {
  function clean(s){return (s||'').replace(/\s+/g,' ').trim();}
  var out=[], seen={};
  document.querySelectorAll('*').forEach(function(el){
    if(el.children&&el.children.length>0) return;          // 只看叶子文本节点
    var t=clean(el.innerText||el.textContent);
    if(!t||t.length<2||t.length>24) return;
    var r=el.getBoundingClientRect();
    if(r.width<=0||r.height<=0) return;
    if(r.top>70||r.left<window.innerWidth*0.5) return;     // 右上角条带
    var p=el.parentElement, ps=p?(p.tagName.toLowerCase()+'.'+(typeof p.className==='string'?p.className.trim().split(/\s+/).slice(0,2).join('.'):'')):'';
    var k=t+'|'+ps; if(seen[k])return; seen[k]=1;
    out.push({text:t, parent_sel:ps, x:Math.round(r.left), y:Math.round(r.top)});
  });
  return out.slice(0,30);
})()"""


async def zhihu(pool):
    bundle = CookieBundle(**json.loads(Path("/tmp/ck-zhihu.json").read_text(encoding="utf-8")))
    acc = Account(id=796100, platform_code="zhihu", cookies=bundle)
    lease = await pool.acquire(acc.id, "")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page = await lease.context.new_page()
        init = _storage_init_script(acc)
        if init:
            await page.add_init_script(init)
        try:
            await asyncio.wait_for(page.goto("https://www.zhihu.com/", wait_until="commit"), timeout=30)
        except Exception:  # noqa: BLE001
            pass
        await asyncio.sleep(4.0)
        res = {"code": "zhihu"}
        try:
            res["api_name"] = await asyncio.wait_for(page.evaluate(_ZHIHU_API_JS), timeout=12)
        except Exception as exc:  # noqa: BLE001
            res["api_err"] = str(exc)
        # 兜底:点头像展开菜单
        try:
            await page.evaluate("""(()=>{var a=document.querySelector('.AppHeader-profileAvatar,.Avatar,[class*="profileAvatar"],img.Avatar');if(a){a.dispatchEvent(new MouseEvent('mouseover',{bubbles:true}));a.click&&a.click();}})()""")
            await asyncio.sleep(1.5)
            res["menu"] = await asyncio.wait_for(page.evaluate(_ZHIHU_AVATAR_JS), timeout=8)
        except Exception as exc:  # noqa: BLE001
            res["menu_err"] = str(exc)
        await page.close()
        return res
    finally:
        await pool.release(lease)


async def baijiahao(pool):
    bundle = CookieBundle(**json.loads(Path("/tmp/ck-baijiahao.json").read_text(encoding="utf-8")))
    acc = Account(id=796200, platform_code="baijiahao", cookies=bundle)
    lease = await pool.acquire(acc.id, "")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page = await lease.context.new_page()
        init = _storage_init_script(acc)
        if init:
            await page.add_init_script(init)
        try:
            await asyncio.wait_for(page.goto("https://baijiahao.baidu.com/builder/rc/home", wait_until="commit"), timeout=35)
        except Exception:  # noqa: BLE001
            pass
        try:
            await page.wait_for_load_state("load", timeout=15)
        except Exception:  # noqa: BLE001
            pass
        await asyncio.sleep(5.0)
        res = {"code": "baijiahao", "url": page.url}
        try:
            res["cands"] = await asyncio.wait_for(page.evaluate(_BJH_DUMP_JS), timeout=8)
        except Exception as exc:  # noqa: BLE001
            res["err"] = str(exc)
        try:
            await page.screenshot(path="/tmp/p3-baijiahao.jpg", type="jpeg", quality=72)
        except Exception:  # noqa: BLE001
            pass
        await page.close()
        return res
    finally:
        await pool.release(lease)


async def main():
    logging.basicConfig(level=logging.ERROR)
    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    try:
        print(json.dumps(await zhihu(pool), ensure_ascii=False), flush=True)
        print(json.dumps(await baijiahao(pool), ensure_ascii=False), flush=True)
    finally:
        await pool.stop()


if __name__ == "__main__":
    asyncio.run(main())
