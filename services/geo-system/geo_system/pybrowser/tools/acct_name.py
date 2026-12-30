"""抓各平台登录后的真实账号名(昵称),用作备注列。

navigate 各平台首页(带 cookie)→ 跑平台特定 + 通用昵称抽取 → 截图兜底(人读)。
跑法:docker exec geo-pybrowser-py python -m tools.acct_name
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

# 平台 → (home_url, 昵称候选选择器列表)
PLATFORMS = {
    "baijiahao": ("https://baijiahao.baidu.com/builder/rc/home", [".user-name", ".author-name", "[class*='nickname']", "[class*='userName']"]),
    "toutiao": ("https://mp.toutiao.com/profile_v4/index", ["[class*='user-name']", "[class*='name']", ".user-info-name"]),
    "zhihu": ("https://www.zhihu.com/", [".AppHeader-profile .Avatar", "[class*='UserLink']", ".name"]),
    "csdn": ("https://mp.csdn.net/", ["[class*='nickname']", "[class*='user-name']", ".name"]),
    "jianshu": ("https://www.jianshu.com/writer", [".name", "[class*='user-name']", "a.user-name"]),
    "sohu": ("https://mp.sohu.com/", ["[class*='nickname']", "[class*='userName']", "[class*='account-name']"]),
    "netease": ("https://mp.163.com/", ["[class*='nickname']", "[class*='userName']", "[class*='account']"]),
    "bilibili": ("https://member.bilibili.com/platform/home", ["[class*='nickname']", "[class*='user-name']", ".name"]),
    "weixin_mp": ("https://mp.weixin.qq.com/", [".weui-desktop-account__nickname", "[class*='nickname']", "[class*='account_nickname']"]),
    "xiaohongshu": ("https://creator.xiaohongshu.com/new/home", ["[class*='name']", "[class*='nickname']", "[class*='user-name']"]),
    "smzdm": ("https://www.smzdm.com/", ["[class*='nickname']", "[class*='user-name']", ".user-name", "[class*='J_user_name']"]),
}

_GENERIC_JS = r"""(sels) => {
    const out = {sel: '', title: document.title, candidates: []};
    for (const s of sels) {
        try {
            const el = document.querySelector(s);
            if (el) { const t=(el.innerText||el.textContent||'').trim(); if(t && t.length<=30){ out.sel=t; break; } }
        } catch(e){}
    }
    // 通用兜底:含 name/nick 的可见元素短文本
    const re=/(nick|user.?name|account.?name|昵称)/i;
    document.querySelectorAll('[class*="name"],[class*="nick"],[id*="name"]').forEach(el=>{
        if(out.candidates.length>=8) return;
        const c=String(el.className||'')+' '+String(el.id||'');
        if(!re.test(c)) return;
        if(el.offsetParent===null) return;
        const t=(el.innerText||'').trim();
        if(t && t.length>=2 && t.length<=24) out.candidates.push(t);
    });
    return out;
}"""


async def one(pool: "BrowserPool", code: str, url: str, sels: list[str], out_dir: Path) -> dict:
    try:
        bundle = CookieBundle(**json.loads(Path(f"/tmp/ck-{code}.json").read_text(encoding="utf-8")))
    except Exception as exc:  # noqa: BLE001
        return {"code": code, "err": f"no cookie: {exc}"}
    acc = Account(id=770000 + abs(hash(code)) % 1000, platform_code=code, cookies=bundle)
    lease = await pool.acquire(acc.id, "")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page = await lease.context.new_page()
        init = _storage_init_script(acc)
        if init:
            await page.add_init_script(init)
        try:
            await asyncio.wait_for(page.goto(url, wait_until="commit"), timeout=25)
        except Exception:  # noqa: BLE001
            pass
        try:
            await page.wait_for_load_state("load", timeout=12)
        except Exception:  # noqa: BLE001
            pass
        await asyncio.sleep(3)
        try:
            res = await asyncio.wait_for(page.evaluate(_GENERIC_JS, sels), timeout=8)
        except Exception as exc:  # noqa: BLE001
            res = {"err": str(exc)}
        try:
            await page.screenshot(path=str(out_dir / f"name-{code}.jpg"), type="jpeg", quality=70)
        except Exception:  # noqa: BLE001
            pass
        await page.close()
        return {"code": code, "url": page.url if not page.is_closed() else url, **res}
    finally:
        await pool.release(lease)


async def main() -> None:
    logging.basicConfig(level=logging.ERROR)
    out_dir = Path("/tmp/acctname")
    out_dir.mkdir(parents=True, exist_ok=True)
    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    only = sys.argv[1:] or list(PLATFORMS)
    try:
        for code in only:
            url, sels = PLATFORMS[code]
            r = await one(pool, code, url, sels, out_dir)
            print(json.dumps(r, ensure_ascii=False))
    finally:
        await pool.stop()


if __name__ == "__main__":
    asyncio.run(main())
