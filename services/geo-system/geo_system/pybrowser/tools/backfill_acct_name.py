"""回填各自媒体账号「真实昵称」备注 —— 用登录态导航各平台首页 → 跑通用昵称抽取器,输出 JSON 供 Go/SQL 落库。

与 tools/acct_name.py 同意图,但:① 复用 app.prober.common.extract_account_name_generic(与登录自动抓昵称
同一抽取器,顺带验证它);② 覆盖全 12 个自媒体平台(含 douyin);③ 每平台输出 {code,name,url} 一行 JSON。

跑法(容器内,先把 /tmp/ck-<code>.json 准备好):
  docker exec geo-pybrowser-py python -m tools.backfill_acct_name              # 全部
  docker exec geo-pybrowser-py python -m tools.backfill_acct_name toutiao zhihu # 指定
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
from app.prober import common
from app.schemas import Account, CookieBundle

# 平台 → 首页 URL(选「登录后能看到头像/昵称」的页:创作者中心/个人主页)。
PLATFORMS: dict[str, str] = {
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


async def one(pool: "BrowserPool", code: str, url: str, out_dir: Path) -> dict:
    ck_path = Path(f"/tmp/ck-{code}.json")
    try:
        bundle = CookieBundle(**json.loads(ck_path.read_text(encoding="utf-8")))
    except Exception as exc:  # noqa: BLE001
        return {"code": code, "name": "", "err": f"no cookie: {exc}"}
    acc = Account(id=780000 + abs(hash(code)) % 1000, platform_code=code, cookies=bundle)
    lease = await pool.acquire(acc.id, "")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(acc))
        page = await lease.context.new_page()
        init = _storage_init_script(acc)
        if init:
            await page.add_init_script(init)
        try:
            await asyncio.wait_for(page.goto(url, wait_until="commit"), timeout=30)
        except Exception:  # noqa: BLE001 导航慢/失败不阻断,已登录态下昵称仍可能可抓
            pass
        try:
            await page.wait_for_load_state("load", timeout=12)
        except Exception:  # noqa: BLE001
            pass
        await asyncio.sleep(3.5)  # 让创作者中心把头像/昵称渲染出来
        name = ""
        try:
            name = await common.extract_account_name_generic(page)
        except Exception as exc:  # noqa: BLE001
            return {"code": code, "name": "", "err": f"extract: {exc}", "url": _safe_url(page, url)}
        try:
            await page.screenshot(path=str(out_dir / f"name-{code}.jpg"), type="jpeg", quality=70)
        except Exception:  # noqa: BLE001
            pass
        cur = _safe_url(page, url)
        await page.close()
        return {"code": code, "name": name, "url": cur}
    finally:
        await pool.release(lease)


def _safe_url(page, fallback: str) -> str:
    try:
        return page.url if not page.is_closed() else fallback
    except Exception:  # noqa: BLE001
        return fallback


async def main() -> None:
    logging.basicConfig(level=logging.ERROR)
    out_dir = Path("/tmp/backfill-acctname")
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
