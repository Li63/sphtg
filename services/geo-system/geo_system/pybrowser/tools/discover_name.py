# -*- coding: utf-8 -*-
"""账号显示名发现:打开登录态会话、导航首页,dump 候选账号名元素(头像附近文本 / user/nick 类)。
用法: python -m tools.discover_name <home_url> <cookies.json>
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

# 候选发现:① 头像 img 附近(往上 4 层容器)的短文本;② class 含 user/nick/name/profile/account 的短文本。
DISCOVER_JS = r"""(function(){
  try {
    function clean(s){ return (s||'').replace(/\s+/g,' ').trim(); }
    function shortName(t){ return t && t.length>=1 && t.length<=24 && !/登录|注册|新建|会话|历史|设置|升级|开通|VIP|会员|^\d+$/.test(t); }
    var out = [];
    // ① 头像附近
    document.querySelectorAll('img[class*="avatar" i], img[class*="Avatar"], [class*="avatar" i] img').forEach(function(img){
      var n = img;
      for (var i=0;i<5 && n;i++){
        n = n.parentElement;
        if (!n) break;
        var t = clean(n.innerText);
        if (shortName(t)) { out.push({src:'avatar', sel:(n.className||'').split(' ')[0], text:t}); break; }
      }
    });
    // ② user/nick/name 类
    document.querySelectorAll('[class*="userName" i],[class*="user-name" i],[class*="nickname" i],[class*="nick-name" i],[class*="username" i],[class*="userInfo" i],[class*="account-name" i],[class*="profile" i]').forEach(function(e){
      var t = clean(e.innerText);
      if (shortName(t)) out.push({src:'class', sel:(e.className||'').split(' ').slice(0,2).join('.'), text:t});
    });
    // 去重
    var seen={}, res=[];
    out.forEach(function(o){ var k=o.text+'|'+o.src; if(!seen[k]){seen[k]=1;res.push(o);} });
    return JSON.stringify(res.slice(0,15));
  } catch(e){ return '[]'; }
})()"""


async def main() -> None:
    setup_logging("warning")
    home = sys.argv[1]
    ck = json.loads(Path(sys.argv[2]).read_text(encoding="utf-8"))
    bundle = CookieBundle(**ck)
    acc = Account(id=999201, platform_code="x", cookies=bundle)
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
        raw = await page.evaluate(DISCOVER_JS)
        print("候选账号名:", raw)
    finally:
        if page is not None:
            await page.close()
        await pool.release(lease)
        await pool.stop()


asyncio.run(main())
