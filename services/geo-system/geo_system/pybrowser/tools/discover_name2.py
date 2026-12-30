# -*- coding: utf-8 -*-
"""账号名发现 v2:导航首页 → 点头像/用户区展开菜单 → 扫菜单里的账号名(靠近 退出登录/个人中心/设置)。
用法: python -m tools.discover_name2 <home_url> <cookies.json>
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

# 点击头像/用户区(真鼠标 pointer 序列),触发用户菜单。
CLICK_AVATAR_JS = r"""(function(){
  try {
    var el = document.querySelector('img[class*="avatar" i]') ||
             document.querySelector('[class*="avatar" i]') ||
             document.querySelector('[class*="userInfo" i],[class*="user-info" i],[class*="header_setting" i]');
    if (!el) return false;
    var c = el.closest('button,[role="button"],a,div') || el;
    var r = c.getBoundingClientRect();
    var o = {bubbles:true,cancelable:true,view:window,clientX:r.left+r.width/2,clientY:r.top+r.height/2,button:0,pointerId:1,pointerType:'mouse',isPrimary:true};
    ['pointerover','pointerenter','mouseover','pointerdown','mousedown','pointerup','mouseup','click'].forEach(function(tp){
      try { c.dispatchEvent(new (tp.indexOf('pointer')===0?PointerEvent:MouseEvent)(tp,o)); } catch(e){}
    });
    try { c.click(); } catch(e){}
    return true;
  } catch(e){ return false; }
})()"""

# 扫菜单:找靠近「退出登录/个人中心/设置/账号」的短文本(账号名),或弹层里独立短文本。
SCAN_MENU_JS = r"""(function(){
  try {
    function clean(s){ return (s||'').replace(/\s+/g,' ').trim(); }
    function ok(t){ return t && t.length>=1 && t.length<=24 && !/登录|注册|退出|设置|个人中心|账号|管理|VIP|会员|升级|开通|帮助|反馈|^\d{1,3}$|模式|新建|历史|会话/.test(t); }
    var anchors = ['退出登录','退出','个人中心','账号设置','设置','我的'];
    var out=[];
    // 弹层/菜单容器
    document.querySelectorAll('[class*="menu" i],[class*="popover" i],[class*="dropdown" i],[role="menu"],[class*="popup" i],[class*="profile" i],[class*="userInfo" i]').forEach(function(box){
      var bt = clean(box.innerText);
      var hasAnchor = anchors.some(function(a){ return bt.indexOf(a)>=0; });
      if (!hasAnchor) return;
      // 该容器里的短文本节点
      box.querySelectorAll('div,span,p,h1,h2,h3,strong,b').forEach(function(n){
        if (n.children.length>1) return;
        var t = clean(n.innerText);
        if (ok(t)) out.push({sel:(n.className||'').split(' ')[0]||n.tagName, text:t});
      });
    });
    var seen={},res=[];
    out.forEach(function(o){ if(!seen[o.text]){seen[o.text]=1;res.push(o);} });
    return JSON.stringify(res.slice(0,12));
  } catch(e){ return '[]'; }
})()"""


async def main() -> None:
    setup_logging("warning")
    home = sys.argv[1]
    ck = json.loads(Path(sys.argv[2]).read_text(encoding="utf-8"))
    bundle = CookieBundle(**ck)
    acc = Account(id=999202, platform_code="x", cookies=bundle)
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
        clicked = await page.evaluate(CLICK_AVATAR_JS)
        await asyncio.sleep(2.5)
        raw = await page.evaluate(SCAN_MENU_JS)
        print(f"clicked={clicked} 菜单候选名:", raw)
    finally:
        if page is not None:
            await page.close()
        await pool.release(lease)
        await pool.stop()


asyncio.run(main())
