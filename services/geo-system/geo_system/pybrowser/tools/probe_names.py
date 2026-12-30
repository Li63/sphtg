"""探针:各平台首页 dump「昵称候选」(text + 选择器 + 坐标),供人挑真实昵称并定平台特定选择器。
跑法:docker exec geo-pybrowser-py python -m tools.probe_names [code...]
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

PLATFORMS = {
    "baijiahao": "https://baijiahao.baidu.com/builder/rc/home",
    "toutiao": "https://mp.toutiao.com/profile_v4/index",
    "zhihu": "https://www.zhihu.com/",
    "csdn": "https://mp.csdn.net/",
    "jianshu": "https://www.jianshu.com/writer",
    "sohu": "https://mp.sohu.com/",
    "netease": "https://mp.163.com/",
    "bilibili": "https://member.bilibili.com/platform/home",
    "weixin_mp": "https://mp.weixin.qq.com/",
    "xiaohongshu": "https://creator.xiaohongshu.com/new/home",
    "smzdm": "https://www.smzdm.com/",
    "douyin": "https://creator.douyin.com/creator-micro/home",
}

_JS = r"""(() => {
  function clean(s){return (s||'').replace(/\s+/g,' ').trim();}
  function sel(el){
    var s = el.tagName.toLowerCase();
    if (el.id) s += '#'+el.id;
    if (el.className && typeof el.className==='string'){
      var c = el.className.trim().split(/\s+/).filter(Boolean).slice(0,3).join('.');
      if (c) s += '.'+c;
    }
    return s;
  }
  var out=[], seen={};
  var nodes = document.querySelectorAll('[class*="name" i],[class*="nick" i],[class*="user" i],[class*="account" i],[class*="avatar" i],[class*="profile" i]');
  nodes.forEach(function(el){
    if (el.children && el.children.length>3) return;
    var t = clean(el.innerText);
    if (!t || t.length<2 || t.length>24) return;
    var r = el.getBoundingClientRect();
    if (r.width<=0||r.height<=0||el.offsetParent===null) return;
    var k=t+'|'+sel(el); if(seen[k])return; seen[k]=1;
    out.push({text:t, sel:sel(el), x:Math.round(r.left), y:Math.round(r.top)});
  });
  // avatar 邻近(往上 4 层)的短文本兜底
  document.querySelectorAll('img[class*="avatar" i],[class*="avatar" i] img').forEach(function(img){
    var n=img;
    for(var i=0;i<4&&n;i++){ n=n.parentElement; if(!n)break;
      if(n.children&&n.children.length>6) continue;
      var t=clean(n.innerText);
      if(t&&t.length>=2&&t.length<=24){ var k=t+'|A:'+sel(n); if(!seen[k]){seen[k]=1; out.push({text:t,sel:'AV '+sel(n),x:0,y:0});} break; }
    }
  });
  return out.slice(0,40);
})()"""


async def one(pool, code, url, out_dir):
    try:
        bundle = CookieBundle(**json.loads(Path(f"/tmp/ck-{code}.json").read_text(encoding="utf-8")))
    except Exception as exc:  # noqa: BLE001
        return {"code": code, "err": f"no cookie: {exc}"}
    acc = Account(id=790000 + abs(hash(code)) % 1000, platform_code=code, cookies=bundle)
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
            await page.wait_for_load_state("load", timeout=12)
        except Exception:  # noqa: BLE001
            pass
        await asyncio.sleep(3.5)
        try:
            cands = await asyncio.wait_for(page.evaluate(_JS), timeout=8)
        except Exception as exc:  # noqa: BLE001
            cands = [{"err": str(exc)}]
        try:
            await page.screenshot(path=str(out_dir / f"probe-{code}.jpg"), type="jpeg", quality=70)
        except Exception:  # noqa: BLE001
            pass
        await page.close()
        return {"code": code, "candidates": cands}
    finally:
        await pool.release(lease)


async def main():
    logging.basicConfig(level=logging.ERROR)
    out_dir = Path("/tmp/probe-names")
    out_dir.mkdir(parents=True, exist_ok=True)
    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    only = [a for a in sys.argv[1:] if a in PLATFORMS] or list(PLATFORMS)
    try:
        for code in only:
            r = await one(pool, code, PLATFORMS[code], out_dir)
            print(json.dumps(r, ensure_ascii=False), flush=True)
    finally:
        await pool.stop()


if __name__ == "__main__":
    asyncio.run(main())
