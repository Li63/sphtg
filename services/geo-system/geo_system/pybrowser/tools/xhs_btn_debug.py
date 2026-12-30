"""小红书「发布」按钮定位探针:开编辑器→传图→填标题/正文→滚到底→验证发布按钮定位器是否命中真按钮。

只**定位 + 量坐标 + 截图,绝不点击**(不真发到账号)。验证我的修复:
  page.locator('xhs-publish-btn').get_by_text('发布', exact=True) 是否唯一命中底部红色「发布」键
  (而非顶部「发布笔记▲」导航),以及闭合 shadow 时 host*0.78 兜底坐标是否落在按钮上。

用法:
  GEO_PYBROWSER_TOKEN=devtest GEO_PYBROWSER_HEADLESS=true GEO_PYBROWSER_DRIVER=patchright \
  .venv/Scripts/python.exe -m tools.xhs_btn_debug <xhs_ck.json> <image_path> <out_dir>
"""

from __future__ import annotations

import asyncio
import json
import logging
import sys
from pathlib import Path

from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.logging import setup_logging
from app.pool import BrowserPool
from app.publishers import registry
from app.schemas import Account, Article, CookieBundle


async def main() -> int:
    ck_path, img_path, out_dir = sys.argv[1], sys.argv[2], sys.argv[3]
    out = Path(out_dir)
    out.mkdir(parents=True, exist_ok=True)
    setup_logging("info")
    registry.autodiscover()
    pub = registry.get("xiaohongshu")

    bundle = CookieBundle(**json.loads(Path(ck_path).read_text(encoding="utf-8")))
    account = Account(id=86, platform_code="xiaohongshu", account_name="devtest", cookies=bundle)
    article = Article(id=1, title="发布按钮定位探针标题", content="## 测试\n\n正文内容用于进入编辑器并填充。",
                      cover_local_path=img_path)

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

        await pub.open_editor(page, account, article)
        imgs = pub._gather_images(article)
        await pub._upload_images(page, imgs)
        await pub._fill_title(page, (article.title or "")[:20])
        await pub._fill_body(page, article)
        await page.evaluate("() => window.scrollTo(0, document.body.scrollHeight)")
        await asyncio.sleep(1.2)
        await page.screenshot(path=str(out / "final.png"), full_page=False, timeout=8000)

        # ① 我的修复主路径:Playwright 穿透 open shadow,精确文案「发布」,限定在 xhs-publish-btn 内。
        loc = page.locator("xhs-publish-btn").get_by_text("发布", exact=True)
        cnt = await loc.count()
        box = None
        try:
            box = await loc.last.bounding_box()
        except Exception as exc:  # noqa: BLE001
            box = {"err": str(exc)}
        print(f"== [primary] locator(xhs-publish-btn).get_by_text('发布',exact) count={cnt} box={box}")

        # ② 顶部「发布笔记」导航是否会被误命中(exact=True 应排除)。
        bad = await page.get_by_text("发布", exact=True).count()
        print(f"== get_by_text('发布',exact) 全页命中数={bad}(应只对应底部按钮,不含「发布笔记」)")

        # ③ host bbox + 闭合 shadow 兜底 0.78 坐标 + shadow 是否开放。
        info = await page.evaluate(r"""() => {
            const h = document.querySelector('xhs-publish-btn');
            if (!h) return null;
            const r = h.getBoundingClientRect();
            const shadow = !!h.shadowRoot;
            let leaf = null;
            if (h.shadowRoot) {
                const c = [...h.shadowRoot.querySelectorAll('button,div,span,a')]
                    .filter(e=>{const t=(e.textContent||'').trim();const b=e.getBoundingClientRect();return b.width>10&&b.height>10&&b.width<360&&t==='发布';});
                if (c.length){const b=c[0].getBoundingClientRect();leaf={x:Math.round(b.left+b.width/2),y:Math.round(b.top+b.height/2)};}
            }
            return {host:{x:Math.round(r.left),y:Math.round(r.top),w:Math.round(r.width),h:Math.round(r.height)},
                    open_shadow:shadow, leaf, fallback_x:Math.round(r.left+r.width*0.78), fallback_y:Math.round(r.top+r.height/2),
                    old_058_x:Math.round(r.left+r.width*0.58)};
        }""")
        print(f"== host/shadow/coords: {json.dumps(info, ensure_ascii=False)}")

        # ④ 我的最终修复:红点质心定位(不点击,只看坐标是否落在按钮上)。
        pt = await pub._locate_publish_by_red(page)
        print(f"== [FIX] _locate_publish_by_red -> {pt}")
        (out / "btn.json").write_text(json.dumps({"primary_count": cnt, "primary_box": box, "bad_count": bad, "info": info}, ensure_ascii=False, indent=2), encoding="utf-8")
        await page.close()
    finally:
        await pool.release(lease)
        await pool.stop()
    print(f"== done -> {out}")
    return 0


if __name__ == "__main__":
    raise SystemExit(asyncio.run(main()))
