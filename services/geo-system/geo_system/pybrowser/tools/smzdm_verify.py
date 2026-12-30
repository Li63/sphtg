"""smzdm 真发实证:导航个人中心文章列表 → 找刚提交的文章 → 输出标题/链接/状态。"""
from __future__ import annotations

import asyncio
import json
import logging
from pathlib import Path

from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle

LIST_JS = r"""() => {
    const out=[];
    // 文章卡片:含标题 + 链接 + 状态
    document.querySelectorAll('a[href*="/p/"],a[href*="/edit/"],[class*="article"],[class*="item"],[class*="list"] li').forEach(e=>{
        const t=(e.textContent||'').replace(/\s+/g,' ').trim();
        const a=e.tagName==='A'?e:e.querySelector('a[href]');
        const href=a?a.href:'';
        if(t && t.length>2 && t.length<120 && (href.includes('/p/')||href.includes('/edit/')||/审核|发布|草稿|未通过|已发布/.test(t)))
            out.push({t:t.slice(0,60),href});
    });
    return out.slice(0,20);
}"""


async def main() -> None:
    logging.basicConfig(level=logging.ERROR)
    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    b = CookieBundle(**json.loads(Path("/tmp/ck-26.json").read_text(encoding="utf-8")))
    acc = Account(id=999998, platform_code="smzdm", cookies=b)
    lease = await pool.acquire(acc.id, "")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page = await lease.context.new_page()
        ini = _storage_init_script(acc)
        if ini:
            await page.add_init_script(ini)
        for url in ["https://post.smzdm.com/", "https://zhiyou.smzdm.com/user/articles/"]:
            try:
                await asyncio.wait_for(page.goto(url, wait_until="commit"), timeout=25)
            except Exception as e:
                print("goto", url, e)
                continue
            await asyncio.sleep(4)
            # 点「文章」tab(若在个人中心)
            await page.evaluate(r"""()=>{const e=[...document.querySelectorAll('a,span,div,li')].find(x=>x.childElementCount<=2&&/^文章\s*\d*$/.test((x.textContent||'').trim())&&x.offsetParent!==null); if(e)e.click();}""")
            await asyncio.sleep(2.5)
            items = await page.evaluate(LIST_JS)
            print(f"=== {page.url} ===")
            print(json.dumps(items, ensure_ascii=False))
        await page.screenshot(path="/tmp/smzdm_articles.jpg", type="jpeg", quality=72)
    finally:
        await pool.release(lease)
        await pool.stop()


if __name__ == "__main__":
    asyncio.run(main())
