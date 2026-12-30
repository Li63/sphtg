"""头条/百家/知乎 编辑器 AI 声明控件探测:导航各编辑器→dump 含AI/声明/创作类型的控件+截图。"""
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

EDITORS = {
    "baijiahao": "https://baijiahao.baidu.com/builder/rc/edit?type=news",
    "zhihu": "https://zhuanlan.zhihu.com/write",
    "toutiao": "https://mp.toutiao.com/profile_v4/graphic/publish",
}

DUMP = r"""() => {
    const o={url:location.href,hits:[],toggles:[]};
    const re=/AI生成|AI创作|人工智能|内容由?AI|疑似AI|AIGC|创作类型|内容类型|生成式|AI技术/;
    document.querySelectorAll('*').forEach(e=>{if(e.childElementCount>2||e.offsetParent===null)return;const t=(e.textContent||'').trim();if(t&&t.length<=24&&re.test(t)&&o.hits.length<25)o.hits.push({t:t.slice(0,24),tag:e.tagName,cls:String(e.className).slice(0,26)});});
    o.hits=o.hits.filter((v,i,a)=>a.findIndex(x=>x.t===v.t)===i);
    document.querySelectorAll('[class*="switch"],[role="switch"],input[type=checkbox],[class*="checkbox"],[class*="radio"]').forEach(e=>{if(e.offsetParent===null)return;const near=((e.closest('label,[class]')||e).textContent||'').replace(/\s+/g,' ').slice(0,26);if(near&&/AI|声明|生成/.test(near))o.toggles.push(near);});
    o.toggles=[...new Set(o.toggles)].slice(0,12);
    return o;
}"""


async def main() -> None:
    logging.basicConfig(level=logging.ERROR)
    code = sys.argv[1]
    acct = {"baijiahao": "ck-baijiahao", "zhihu": "ck-zhihu", "toutiao": "ck-toutiao"}[code]
    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    b = CookieBundle(**json.loads(Path(f"/tmp/{acct}.json").read_text(encoding="utf-8")))
    acc = Account(id=999996, platform_code=code, cookies=b)
    lease = await pool.acquire(acc.id, "")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page = await lease.context.new_page()
        ini = _storage_init_script(acc)
        if ini:
            await page.add_init_script(ini)
        try:
            await asyncio.wait_for(page.goto(EDITORS[code], wait_until="commit"), timeout=25)
        except Exception as e:
            print("goto", e)
        try:
            await page.wait_for_load_state("load", timeout=15)
        except Exception:
            pass
        await asyncio.sleep(5)
        print("DUMP:", json.dumps(await page.evaluate(DUMP), ensure_ascii=False))
        await page.screenshot(path=f"/tmp/ai_{code}.jpg", type="jpeg", quality=68)
    finally:
        await pool.release(lease)
        await pool.stop()


if __name__ == "__main__":
    asyncio.run(main())
