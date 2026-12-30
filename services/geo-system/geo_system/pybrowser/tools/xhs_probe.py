"""小红书创作发布页诊断:navigate→等SPA渲染→dump 文案/按钮/tab/file input→试点上传图文→截图。"""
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

DUMP = r"""() => {
    const o={url:location.href,title:document.title,inputs:[],tabs:[],texts:[]};
    document.querySelectorAll('input[type=file]').forEach(e=>o.inputs.push({accept:e.accept||'',visible:e.offsetParent!==null,cls:String(e.className).slice(0,30)}));
    document.querySelectorAll('*').forEach(e=>{
        if(e.childElementCount>0||e.offsetParent===null) return;
        const t=(e.textContent||'').trim();
        if(t&&t.length<=14 && /上传|图文|视频|长文|发布|标题|正文|添加话题|封面|声明|AI/.test(t) && o.texts.length<40) o.texts.push(t);
    });
    o.texts=[...new Set(o.texts)];
    return o;
}"""


async def main() -> None:
    logging.basicConfig(level=logging.ERROR)
    url = sys.argv[1] if len(sys.argv) > 1 else "https://creator.xiaohongshu.com/publish/publish?source=official&from=menu"
    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    b = CookieBundle(**json.loads(Path("/tmp/ck-25.json").read_text(encoding="utf-8")))
    acc = Account(id=999800, platform_code="xiaohongshu", cookies=b)
    lease = await pool.acquire(acc.id, "")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page = await lease.context.new_page()
        ini = _storage_init_script(acc)
        if ini:
            await page.add_init_script(ini)
        try:
            await asyncio.wait_for(page.goto(url, wait_until="commit"), timeout=25)
        except Exception as e:
            print("goto err", e)
        for t in (3, 6, 9):
            await asyncio.sleep(3)
            d = await page.evaluate(DUMP)
            print(f"[{t}s]", json.dumps(d, ensure_ascii=False))
        # 试点「上传图文」
        clicked = await page.evaluate(r"""() => { const e=[...document.querySelectorAll('*')].find(x=>x.childElementCount<=2 && /上传图文/.test((x.textContent||'').trim()) && x.offsetParent!==null); if(e){e.click();return 'ok';} return 'no'; }""")
        print("click 上传图文:", clicked)
        await asyncio.sleep(3)
        print("AFTER:", json.dumps(await page.evaluate(DUMP), ensure_ascii=False))
        await page.screenshot(path="/tmp/xhs_probe.jpg", type="jpeg", quality=72)
    finally:
        await pool.release(lease)
        await pool.stop()


if __name__ == "__main__":
    asyncio.run(main())
