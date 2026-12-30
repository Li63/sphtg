"""微信封面深探针 v2:摸清「图片库弹窗缩略图选择器 + 已选中标识 + 下一步可点态随时间变化」,
并探「从正文选择」弹窗结构。为写鲁棒封面选中逻辑(只在未选中时才点)提供 DOM 事实。

用法(本机直跑):
  PYTHONUTF8=1 GEO_PYBROWSER_TOKEN=devtest GEO_PYBROWSER_HEADLESS=true GEO_PYBROWSER_DRIVER=patchright \
  .venv/Scripts/python.exe -m tools.wx_cover_probe2 <wx_ck.json> <cover_image> <inline_img> <out_dir>
"""
from __future__ import annotations

import asyncio
import base64
import json
import logging
import sys
from pathlib import Path

from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.logging import setup_logging
from app.pool import BrowserPool
from app.publishers import browserkit as bk
from app.publishers import registry
from app.schemas import Account, Article, CookieBundle

# 图片库弹窗:列出每张缩略图的 class、是否带选中标识、是否高亮;再读「下一步」可点态。
DIALOG_DUMP_JS = r"""() => {
    const vis = e => e && e.offsetParent !== null;
    const out = {thumbs: [], next: null, dialog_cls: '', selected_hint: []};
    // 找图片库弹窗容器(含「下一步」「我的图片」字样的可见层)
    const dlgs = [...document.querySelectorAll('div,mp-image-dialog,[class*=dialog],[class*=layer]')]
        .filter(e => vis(e) && /下一步|我的图片|选择图片/.test(e.innerText || '') && e.getBoundingClientRect().width > 300);
    dlgs.sort((a,b)=>a.querySelectorAll('*').length - b.querySelectorAll('*').length);
    const dlg = dlgs[0] || document;
    out.dialog_cls = dlg === document ? 'document' : String(dlg.className).slice(0,80);
    // 缩略图候选:弹窗内带 img 的列表项
    const items = [...dlg.querySelectorAll('li,[class*=item],[class*=img],[class*=cell],[class*=card]')]
        .filter(e => vis(e) && e.querySelector('img') && e.getBoundingClientRect().width > 40 && e.getBoundingClientRect().width < 260);
    const seen = new Set();
    for (const it of items) {
        if (seen.has(it)) continue; seen.add(it);
        const cls = String(it.className);
        const r = it.getBoundingClientRect();
        // 选中标识:类名含 selected/checked/active/cur,或内部有勾选/对号元素
        const selByCls = /select|checked|active|cur\b|on\b/i.test(cls);
        const check = it.querySelector('[class*=check],[class*=selected],[class*=tick],[class*=corner],svg,i[class*=icon]');
        out.thumbs.push({
            cls: cls.slice(0,70), w: Math.round(r.width), h: Math.round(r.height),
            selByCls, hasCheckEl: !!check,
            checkCls: check ? String(check.className).slice(0,40) : '',
        });
        if (out.thumbs.length >= 16) break;
    }
    // 「下一步」按钮态
    const nb = [...document.querySelectorAll('button,a,[role=button]')].find(e => vis(e) && (e.textContent||'').trim()==='下一步');
    if (nb) {
        const dis = nb.disabled || /disabled/i.test(String(nb.className)) || nb.getAttribute('aria-disabled')==='true';
        out.next = {found:true, disabled: !!dis, cls: String(nb.className).slice(0,60)};
    } else out.next = {found:false};
    return out;
}"""

# 「从正文选择」弹窗 dump:列出正文图缩略图 + 下一步态。
CONTENT_DLG_JS = r"""() => {
    const vis = e => e && e.offsetParent !== null;
    const out = {imgs: [], next: null, texts: []};
    const dlgs = [...document.querySelectorAll('div,[class*=dialog],[class*=layer]')]
        .filter(e => vis(e) && e.getBoundingClientRect().width > 300 && e.getBoundingClientRect().height > 200);
    dlgs.sort((a,b)=>a.querySelectorAll('*').length - b.querySelectorAll('*').length);
    // 收集可见层里的文案,判断这是不是「从正文选择」弹窗
    for (const d of dlgs.slice(0,3)) out.texts.push(String(d.className).slice(0,50)+':'+(d.innerText||'').replace(/\s+/g,'').slice(0,40));
    const imgs = [...document.querySelectorAll('img')].filter(e => vis(e) && /qpic\.cn|qlogo\.cn/.test(e.src||''));
    out.imgs = imgs.slice(0,12).map(e=>({src:(e.src||'').slice(0,60), w:Math.round(e.getBoundingClientRect().width)}));
    const nb = [...document.querySelectorAll('button,a,[role=button]')].find(e => vis(e) && (e.textContent||'').trim()==='下一步');
    out.next = nb ? {found:true, disabled: !!(nb.disabled||/disabled/i.test(String(nb.className)))} : {found:false};
    return out;
}"""


async def shot(page, out, name):
    try:
        await page.screenshot(path=str(out / f"{name}.png"), full_page=False, timeout=8000)
    except Exception as exc:  # noqa: BLE001
        print(f"  shot {name} fail: {exc}")


async def main() -> int:
    ck_path, cover_path, inline_path, out_dir = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]
    out = Path(out_dir)
    out.mkdir(parents=True, exist_ok=True)
    setup_logging("info")
    registry.autodiscover()
    pub = registry.get("weixin_mp")

    bundle = CookieBundle(**json.loads(Path(ck_path).read_text(encoding="utf-8")))
    account = Account(id=81, platform_code="weixin_mp", account_name="devtest", cookies=bundle)
    with open(inline_path, "rb") as f:
        ib = base64.b64encode(f.read()).decode("ascii")
    article = Article(
        id=1, title="封面深探针测试标题2026",
        content="## 测试段落\n\n这是用于进入编辑器并放入正文图片的测试正文,内容足够长以越过校验门槛。\n\n![插图](ia.png)\n\n再来一段正文文本，保证编辑器内有图有文。\n",
        cover_local_path=cover_path, inline_images={"ia.png": inline_path},
    )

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
        await pub._fill_title(page, article.title)
        await pub._fill_body(page, article, None)
        await asyncio.sleep(1.0)

        # ===== A) 图片库路径:开面板→从图片库选择→set_files→逐秒观察选中态/下一步 =====
        await pub._open_cover_panel(page)
        await asyncio.sleep(1.2)
        await pub._real_click_text(page, "从图片库选择")
        await asyncio.sleep(2.5)
        # 塞图(用 publisher 的封面 input 选择器)
        if await bk.has_element(page, "css", pub._COVER_LIB_INPUT_SEL, "", 8.0):
            await bk.set_files_on_input(page, pub._COVER_LIB_INPUT_SEL, cover_path)
        else:
            print("!! 封面库 input 未出现")
        # 逐秒 dump 选中态 + 下一步(看 auto-select 何时/是否触发)
        for i in range(10):
            d = await bk.eval_script(page, None, default={}, _func=DIALOG_DUMP_JS, _arg=None)
            sel = [t for t in d.get("thumbs", []) if t.get("selByCls") or t.get("hasCheckEl")]
            print(f"  [lib t={i}] thumbs={len(d.get('thumbs',[]))} selected={len(sel)} next={d.get('next')}")
            if i in (1, 4, 9):
                (out / f"lib_t{i}.json").write_text(json.dumps(d, ensure_ascii=False, indent=2), encoding="utf-8")
                await shot(page, out, f"lib_t{i}")
            await asyncio.sleep(1.0)

        # ===== B) 关弹窗,再开面板探「从正文选择」 =====
        await pub._dismiss_leftover_overlays(page)
        await asyncio.sleep(1.0)
        await pub._open_cover_panel(page)
        await asyncio.sleep(1.0)
        cc = await pub._real_click_text(page, "从正文选择")
        print(f"== click 从正文选择 -> {cc}")
        await asyncio.sleep(2.5)
        d2 = await bk.eval_script(page, None, default={}, _func=CONTENT_DLG_JS, _arg=None)
        (out / "content_dlg.json").write_text(json.dumps(d2, ensure_ascii=False, indent=2), encoding="utf-8")
        print(f"== 从正文选择 dialog: imgs={len(d2.get('imgs',[]))} next={d2.get('next')} texts={d2.get('texts')}")
        await shot(page, out, "content_dlg")

        await page.close()
    finally:
        await pool.release(lease)
        await pool.stop()
    print(f"== done -> {out}")
    return 0


if __name__ == "__main__":
    raise SystemExit(asyncio.run(main()))
