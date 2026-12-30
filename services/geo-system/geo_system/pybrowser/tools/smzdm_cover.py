"""smzdm 封面+创作声明探测:关引导浮层→查封面el-upload input + 点封面区 + 创作声明radio选项。"""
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
    const o={files:[],coverArea:'',decl:[],popup:false};
    document.querySelectorAll('input[type=file]').forEach(e=>o.files.push({accept:(e.accept||'').slice(0,40),visible:e.offsetParent!==null,cls:String(e.className).slice(0,30),parent:String((e.closest('[class]')||{}).className||'').slice(0,40)}));
    // 封面图 el-form-item 内的可点区
    const cov=[...document.querySelectorAll('.el-form-item')].find(f=>/封面图/.test((f.textContent||'')));
    if(cov){o.coverArea=String((cov.querySelector('.el-upload,.upload,[class*="upload"]')||{}).className||'no-upload-el').slice(0,40);}
    // 创作声明 radio
    [...document.querySelectorAll('.el-radio,.el-radio-button,label')].forEach(e=>{if(e.offsetParent===null)return;const t=(e.textContent||'').trim();if(t&&t.length<=20&&/AI生成|暂不表态|含AI|提示含/.test(t))o.decl.push(t.slice(0,20));});
    o.decl=[...new Set(o.decl)];
    o.popup=/产品全新升级|立即体验/.test(document.body.innerText||'');
    return o;
}"""


async def main() -> None:
    logging.basicConfig(level=logging.ERROR)
    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    b = CookieBundle(**json.loads(Path("/tmp/ck-26.json").read_text(encoding="utf-8")))
    acc = Account(id=999990, platform_code="smzdm", cookies=b)
    art = Article(**json.loads(Path("/tmp/test-article.json").read_text(encoding="utf-8")))
    lease = await pool.acquire(acc.id, "")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page = await lease.context.new_page()
        ini = _storage_init_script(acc)
        if ini:
            await page.add_init_script(ini)
        registry.autodiscover()
        await registry.get("smzdm").open_editor(page, acc, art)
        await asyncio.sleep(2)
        print("BEFORE dismiss:", json.dumps(await page.evaluate(DUMP), ensure_ascii=False))
        # 关「产品全新升级」浮层:点「立即体验」或找 close
        dismissed = await page.evaluate(r"""()=>{const e=[...document.querySelectorAll('*')].find(x=>x.childElementCount<=1&&/立即体验/.test((x.textContent||'').trim())&&x.offsetParent!==null); if(e){e.click();return 'clicked立即体验';} const c=document.querySelector('.el-dialog__close,[class*="close"]'); if(c){c.click();return 'clicked-close';} return 'no-dismiss';}""")
        print("DISMISS:", dismissed)
        await asyncio.sleep(2)
        print("AFTER dismiss:", json.dumps(await page.evaluate(DUMP), ensure_ascii=False))
        await page.screenshot(path="/tmp/smzdm_cover.jpg", type="jpeg", quality=68)
    finally:
        await pool.release(lease)
        await pool.stop()


if __name__ == "__main__":
    asyncio.run(main())
