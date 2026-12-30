"""小红书 AI 创作声明定位:走到笔记编辑器(传图)→ dump 含 AI/声明/创作/设置 的元素 + 邻近开关 + 截图。"""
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
    const o={hits:[],switches:[],expanders:[]};
    const re=/声明|AI创作|AI生成|人工智能|创作来源|内容来源/;
    document.querySelectorAll('*').forEach(e=>{
        if(e.childElementCount>2||e.offsetParent===null) return;
        const t=(e.textContent||'').trim();
        if(t&&t.length<=20&&re.test(t)&&o.hits.length<20) o.hits.push({t:t.slice(0,20),tag:e.tagName,cls:String(e.className).slice(0,30)});
    });
    document.querySelectorAll('[class*="switch"],[class*="Switch"],[role="switch"],input[type=checkbox]').forEach(e=>{
        if(e.offsetParent===null) return;
        const near=(e.closest('[class]')||e).textContent||'';
        o.switches.push({cls:String(e.className).slice(0,30),near:near.replace(/\s+/g,' ').slice(0,30)});
    });
    document.querySelectorAll('*').forEach(e=>{
        if(e.childElementCount>1||e.offsetParent===null) return;
        const t=(e.textContent||'').trim();
        if(/更多设置|高级设置|添加设置|发布设置|更多选项/.test(t)&&t.length<=10&&o.expanders.length<6) o.expanders.push(t);
    });
    o.expanders=[...new Set(o.expanders)];
    return o;
}"""


async def main() -> None:
    logging.basicConfig(level=logging.ERROR)
    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    b = CookieBundle(**json.loads(Path("/tmp/ck-25.json").read_text(encoding="utf-8")))
    acc = Account(id=999970, platform_code="xiaohongshu", cookies=b)
    art = Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
    lease = await pool.acquire(acc.id, "")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page = await lease.context.new_page()
        ini = _storage_init_script(acc)
        if ini:
            await page.add_init_script(ini)
        registry.autodiscover()
        pub = registry.get("xiaohongshu")
        await pub.open_editor(page, acc, art)
        await pub._upload_images(page, pub._gather_images(art))
        await asyncio.sleep(2)
        print("EDITOR:", json.dumps(await page.evaluate(DUMP), ensure_ascii=False))
        # 试展开「更多设置」类
        await page.evaluate(r"""()=>{const e=[...document.querySelectorAll('*')].find(x=>x.childElementCount<=1&&/更多设置|高级设置|添加设置/.test((x.textContent||'').trim())&&x.offsetParent!==null); if(e)e.click();}""")
        await asyncio.sleep(2)
        print("AFTER-EXPAND:", json.dumps(await page.evaluate(DUMP), ensure_ascii=False))
        await page.screenshot(path="/tmp/xhs_ai.jpg", type="jpeg", quality=70)
    finally:
        await pool.release(lease)
        await pool.stop()


if __name__ == "__main__":
    asyncio.run(main())
