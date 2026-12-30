"""微信公众号 AI/原创声明探测:进编辑器→dump 含AI/声明/原创的控件→点原创区看弹窗选项。"""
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
    const o={hits:[],radios:[],checks:[]};
    const re=/AI生成|AI创作|人工智能|内容由?AI|疑似AI|声明|原创|创作类型|内容类型/;
    document.querySelectorAll('*').forEach(e=>{if(e.childElementCount>2||e.offsetParent===null)return;const t=(e.textContent||'').trim();if(t&&t.length<=20&&re.test(t)&&o.hits.length<25)o.hits.push({t:t.slice(0,20),tag:e.tagName,cls:String(e.className).slice(0,26)});});
    o.hits=o.hits.filter((v,i,a)=>a.findIndex(x=>x.t===v.t)===i);
    document.querySelectorAll('input[type=radio],input[type=checkbox],[role=radio],[role=checkbox],[class*="radio"],[class*="checkbox"]').forEach(e=>{if(e.offsetParent===null)return;const near=((e.closest('label,[class]')||e).textContent||'').replace(/\s+/g,' ').slice(0,24);if(near)o.checks.push(near);});
    o.checks=[...new Set(o.checks)].slice(0,15);
    return o;
}"""


async def main() -> None:
    logging.basicConfig(level=logging.ERROR)
    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    b = CookieBundle(**json.loads(Path("/tmp/ck-24.json").read_text(encoding="utf-8")))
    acc = Account(id=999995, platform_code="weixin_mp", cookies=b)
    art = Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
    lease = await pool.acquire(acc.id, "")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page = await lease.context.new_page()
        ini = _storage_init_script(acc)
        if ini:
            await page.add_init_script(ini)
        registry.autodiscover()
        await registry.get("weixin_mp").open_editor(page, acc, art)
        await asyncio.sleep(3)
        print("BEFORE:", json.dumps(await page.evaluate(DUMP), ensure_ascii=False))
        # 点「原创」声明区(js_reprint_source / 含未声明)
        c = await page.evaluate(r"""()=>{const e=[...document.querySelectorAll('*')].find(x=>x.childElementCount<=2&&/原创|未声明/.test((x.textContent||'').trim())&&(x.textContent||'').trim().length<=8&&x.offsetParent!==null); if(e){e.scrollIntoView({block:'center'});e.click();return (e.textContent||'').trim();} return 'no';}""")
        print("CLICK 原创:", c)
        await asyncio.sleep(2.5)
        print("AFTER:", json.dumps(await page.evaluate(DUMP), ensure_ascii=False))
        await page.screenshot(path="/tmp/wx_ai.jpg", type="jpeg", quality=70)
    finally:
        await pool.release(lease)
        await pool.stop()


if __name__ == "__main__":
    asyncio.run(main())
