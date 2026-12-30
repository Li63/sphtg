"""一次性导航探针(校准辅助,非生产):用某账号 cookie 依次导航若干 URL,dump 每页的
title/最终URL/可见链接(文本+href)/可见按钮/截图/HTML,用于发现各平台真实编辑器入口。

复用与 devtest 同一套池/指纹/cookie 注入(行为与线上发布一致)。纯导航,不发布。

    docker exec geo-pybrowser-py python -m app.probe_nav --cookies /tmp/qiehao-ck.json \
        --urls "https://om.qq.com/main/home,https://om.qq.com/userAuth/index" --out /app/probe-out/qiehao
"""
from __future__ import annotations

import argparse
import asyncio
import json
import logging
from pathlib import Path

from .api.publish import _cookies_to_playwright, _storage_init_script
from .config import get_config
from .pool import BrowserPool
from .schemas import Account, CookieBundle

_DUMP_JS = r"""() => {
    const vis = (el) => { const r = el.getBoundingClientRect(); return r.width>0 && r.height>0 && el.offsetParent!==null; };
    const links = [...document.querySelectorAll('a[href]')]
        .filter(vis)
        .map(a => ({t:(a.textContent||'').replace(/\s+/g,' ').trim(), h:a.href}))
        .filter(x => x.t).slice(0, 250);
    const btns = [...document.querySelectorAll('button,[role=button],[class*=btn],[class*=Btn]')]
        .filter(vis)
        .map(b => (b.innerText||b.textContent||'').replace(/\s+/g,' ').trim())
        .filter(Boolean).slice(0, 120);
    // 含「发表/发布/写/图文/文章/创作」字样的可点元素(找入口最有用)
    const kw = [...document.querySelectorAll('a,button,[role=button],div,span,li')]
        .filter(vis)
        .map(e => ({t:(e.innerText||e.textContent||'').replace(/\s+/g,' ').trim(), tag:e.tagName, h:e.getAttribute('href')||''}))
        .filter(x => x.t && x.t.length<=20 && /发表|发布|写文章|写图文|图文|文章|创作|发文/.test(x.t)).slice(0, 60);
    return {title: document.title, url: location.href, htmlLen: document.documentElement.outerHTML.length, links, btns, kw};
}"""


async def main() -> None:
    p = argparse.ArgumentParser(prog="python -m app.probe_nav")
    p.add_argument("--cookies", required=True)
    p.add_argument("--urls", required=True, help="逗号分隔的若干 URL,按序在同一 context 导航")
    p.add_argument("--out", default="probe-out")
    p.add_argument("--wait", type=float, default=4.0, help="每页导航后等待秒数(SPA 渲染)")
    p.add_argument("--account-id", type=int, default=999000)
    p.add_argument("--mobile", action="store_true", help="移动设备模拟(CDP 改 UA+视口390x844+触摸),探 h5/移动端入口")
    p.add_argument("--click", default="", help="导航完最后一个 URL 后,真实 click 该精确文案元素,再 dump(发现点击跳转入口)")
    a = p.parse_args()

    logging.basicConfig(level=logging.INFO)
    out = Path(a.out)
    out.mkdir(parents=True, exist_ok=True)
    bundle = CookieBundle(**json.loads(Path(a.cookies).read_text(encoding="utf-8")))
    account = Account(id=a.account_id, platform_code="probe", cookies=bundle)

    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    lease = await pool.acquire(account.id, "")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(account))
        page = await lease.context.new_page()
        init_js = _storage_init_script(account)
        if init_js:
            await page.add_init_script(init_js)
        if a.mobile:
            # 移动设备模拟:CDP 覆盖 UA(含 mobile)+ 设备指标 + 触摸,探 h5/移动端发布入口。
            ua = ("Mozilla/5.0 (Linux; Android 13; Pixel 7) AppleWebKit/537.36 "
                  "(KHTML, like Gecko) Chrome/124.0.0.0 Mobile Safari/537.36")
            try:
                await page.set_viewport_size({"width": 390, "height": 844})
            except Exception as exc:  # noqa: BLE001
                print(f"  set_viewport_size failed: {exc}")
            try:
                cdp = await page.context.new_cdp_session(page)
                await cdp.send("Emulation.setUserAgentOverride", {
                    "userAgent": ua,
                    "userAgentMetadata": {"platform": "Android", "platformVersion": "13", "mobile": True,
                                           "architecture": "", "model": "Pixel 7", "brands": []},
                })
                await cdp.send("Emulation.setDeviceMetricsOverride", {
                    "width": 390, "height": 844, "deviceScaleFactor": 3, "mobile": True,
                    "screenWidth": 390, "screenHeight": 844,
                })
                await cdp.send("Emulation.setTouchEmulationEnabled", {"enabled": True, "maxTouchPoints": 5})
                print("  (mobile emulation on: Pixel 7 390x844)")
            except Exception as exc:  # noqa: BLE001
                print(f"  mobile emulation failed: {exc}")
        urls = [u.strip() for u in a.urls.split(",") if u.strip()]
        for i, u in enumerate(urls):
            tag = f"{i:02d}"
            try:
                await page.goto(u, wait_until="commit", timeout=30000)
                try:
                    await page.wait_for_load_state("load", timeout=20000)
                except Exception:
                    pass
                await asyncio.sleep(a.wait)
            except Exception as exc:  # noqa: BLE001
                print(f"\n### [{tag}] GOTO FAIL {u}: {exc}")
                continue
            try:
                info = await asyncio.wait_for(page.evaluate(_DUMP_JS), timeout=15)
            except Exception as exc:  # noqa: BLE001
                print(f"\n### [{tag}] DUMP FAIL {u}: {exc}")
                info = {}
            try:
                await asyncio.wait_for(page.screenshot(path=str(out / f"{tag}.jpg"), type="jpeg", quality=55), timeout=10)
            except Exception:
                pass
            try:
                (out / f"{tag}.html").write_text(await page.content(), encoding="utf-8")
            except Exception:
                pass
            print(f"\n### [{tag}] {u}")
            print(f"  final_url = {info.get('url')}")
            print(f"  title     = {info.get('title')}  htmlLen={info.get('htmlLen')}")
            if info.get("kw"):
                print(f"  入口候选(发表/图文/文章): {json.dumps(info['kw'], ensure_ascii=False)}")
            if info.get("btns"):
                print(f"  按钮: {json.dumps(info['btns'][:40], ensure_ascii=False)}")
            if info.get("links"):
                # 只打印含关键词或较短的链接,避免刷屏
                useful = [link for link in info["links"] if len(link["t"]) <= 18][:60]
                print(f"  链接: {json.dumps(useful, ensure_ascii=False)}")

        # 可选:点击某文案元素,看跳转/弹窗 → dump 一个 click-result。
        if a.click:
            print(f"\n### [click] 真实 click 文案: {a.click!r}")
            clicked = False
            for mk in (
                lambda: page.get_by_text(a.click, exact=True).first.click(timeout=6000),
                lambda: page.get_by_role("button", name=a.click, exact=True).first.click(timeout=4000),
                lambda: page.get_by_text(a.click).first.click(timeout=4000),
            ):
                try:
                    await mk()
                    clicked = True
                    break
                except Exception:  # noqa: BLE001
                    continue
            print(f"  clicked={clicked}")
            await asyncio.sleep(a.wait)
            try:
                info = await asyncio.wait_for(page.evaluate(_DUMP_JS), timeout=15)
            except Exception as exc:  # noqa: BLE001
                info = {"err": str(exc)}
            try:
                await asyncio.wait_for(page.screenshot(path=str(out / "click.jpg"), type="jpeg", quality=55), timeout=10)
                (out / "click.html").write_text(await page.content(), encoding="utf-8")
            except Exception:
                pass
            print(f"  final_url = {info.get('url')}")
            print(f"  title     = {info.get('title')}  htmlLen={info.get('htmlLen')}")
            if info.get("kw"):
                print(f"  入口候选: {json.dumps(info['kw'], ensure_ascii=False)}")
            if info.get("btns"):
                print(f"  按钮: {json.dumps(info['btns'][:40], ensure_ascii=False)}")
    finally:
        await pool.release(lease)
        await pool.stop()
    print(f"\n产物: {out}")


if __name__ == "__main__":
    asyncio.run(main())
