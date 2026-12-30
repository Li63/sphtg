"""微信封面流程逐步探针:打开编辑器→填标题/正文→**手动逐步驱动封面流程**,每一子步截图 + dump
弹窗 DOM(file input / 按钮 / mp-image-dialog / 封面是否设上),定位封面到底卡在哪一步、为何"走完却没设上"。

用法(本机直跑,非容器):
  GEO_PYBROWSER_TOKEN=devtest GEO_PYBROWSER_HEADLESS=true GEO_PYBROWSER_DRIVER=patchright \
  .venv/Scripts/python.exe -m tools.wx_cover_debug <wx_ck.json> <cover_image_path> <out_dir>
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
from app.publishers import browserkit as bk
from app.schemas import Account, Article, CookieBundle

DUMP_JS = r"""() => {
    const vis = e => e && e.offsetParent !== null;
    const out = {file_inputs: [], buttons: [], dialogs: [], cover_set: null, img_dialog: null};
    document.querySelectorAll('input[type=file]').forEach(e => out.file_inputs.push({
        accept: e.accept || '', cls: String(e.className).slice(0, 40), id: e.id || '',
        visible: vis(e), parent: String((e.parentElement || {}).className || '').slice(0, 50)}));
    document.querySelectorAll('button,a,[role=button]').forEach(e => {
        if (!vis(e)) return; const t = (e.textContent || '').trim();
        if (t && t.length <= 14 && out.buttons.length < 40) out.buttons.push(t);
    });
    document.querySelectorAll('[class*="dialog"],[class*="Dialog"],[class*="modal"],[class*="layer"],mp-image-dialog,mp-image-edit-dialog').forEach(e => {
        if (!vis(e)) return; const r = e.getBoundingClientRect(); if (r.width < 150 || r.height < 80) return;
        out.dialogs.push({tag: e.tagName.toLowerCase(), cls: String(e.className).slice(0, 60), w: Math.round(r.width), h: Math.round(r.height)});
    });
    // 图片库 dialog(mp-image-dialog)是否打开 + 其内 tab/上传区
    const md = document.querySelector('mp-image-dialog');
    if (md) out.img_dialog = {visible: vis(md), html_head: (md.outerHTML || '').slice(0, 400)};
    // 封面是否设上:文章卡封面预览区有真实背景图 / .js_cover_preview_new 可见且有 background-image
    const prev = document.querySelector('.js_cover_preview_new');
    if (prev) {
        const bg = (prev.style.backgroundImage || '') + (getComputedStyle(prev).backgroundImage || '');
        out.cover_set = {visible: vis(prev), bg: bg.slice(0, 120), display: getComputedStyle(prev).display};
    }
    out.buttons = [...new Set(out.buttons)];
    return out;
}"""


async def shot_dump(page, out: Path, name: str) -> None:
    try:
        await page.screenshot(path=str(out / f"{name}.png"), full_page=False, timeout=8000)
    except Exception as exc:  # noqa: BLE001
        print(f"  shot {name} failed: {exc}")
    d = await bk.eval_script(page, None, default={}, _func=DUMP_JS, _arg=None)
    (out / f"{name}.json").write_text(json.dumps(d, ensure_ascii=False, indent=2), encoding="utf-8")
    fi = d.get("file_inputs", []) if isinstance(d, dict) else []
    cs = d.get("cover_set") if isinstance(d, dict) else None
    print(f"  [{name}] file_inputs={len(fi)} dialogs={len(d.get('dialogs',[]))} cover_set={cs}")
    for x in fi:
        print(f"      input accept={x['accept']!r} visible={x['visible']} cls={x['cls']!r} parent={x['parent']!r}")


async def main() -> int:
    ck_path, cover_path, out_dir = sys.argv[1], sys.argv[2], sys.argv[3]
    out = Path(out_dir)
    out.mkdir(parents=True, exist_ok=True)
    setup_logging("info")
    registry.autodiscover()
    pub = registry.get("weixin_mp")

    bundle = CookieBundle(**json.loads(Path(ck_path).read_text(encoding="utf-8")))
    account = Account(id=81, platform_code="weixin_mp", account_name="devtest", cookies=bundle)
    article = Article(id=1, title="封面探针测试标题", content="## 测试\n\n正文内容用于进入编辑器。",
                      cover_local_path=cover_path)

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

        # 进编辑器 + 填标题/正文(复用 publisher 方法)。
        await pub.open_editor(page, account, article)
        await pub._fill_title(page, article.title)
        await pub._fill_body(page, article, None)
        await asyncio.sleep(1.0)
        await shot_dump(page, out, "00-before-cover")

        # 子步0:点封面按钮(.select-cover__btn,在下方需 scrollIntoView)展开「未设封面」选项 popover。
        opened = await pub._open_cover_panel(page)
        print(f"== _open_cover_panel -> {opened}")
        await asyncio.sleep(1.5)
        await shot_dump(page, out, "01-after-cover-btn")

        # 子步1:点「从图片库选择」打开图片库弹窗 mp-image-dialog。
        clicked = await pub._real_click_text(page, "从图片库选择")
        print(f"== _real_click_text(从图片库选择) -> {clicked}")
        await asyncio.sleep(3.0)
        await shot_dump(page, out, "02-after-img-dialog")

        # 子步2:把弹窗里【可见的】file input 全找出来,挑封面上传 input(非正文 tpl_dropdown_menu_item)塞图。
        pick = await bk.eval_script(page, None, default=None, _arg=None, _func=r"""() => {
            const ins=[...document.querySelectorAll('input[type=file]')];
            // 优先弹窗内(祖先含 dialog/upload/image)的 input;排除正文 tpl_dropdown_menu_item。
            const score=e=>{let n=e,s=0;for(let i=0;i<6&&n;i++,n=n.parentElement){const c=String(n.className||'');if(/tpl_dropdown_menu_item/.test(c))s-=100;if(/dialog|upload|image|cover|drop/i.test(c))s+=10;}return s;};
            ins.sort((a,b)=>score(b)-score(a));
            const best=ins[0]; if(!best)return null;
            best.setAttribute('data-geo-coverin','1');
            return {accept:best.accept||'',cls:String(best.className).slice(0,40),parent:String((best.parentElement||{}).className||'').slice(0,50),score:score(best),total:ins.length};
        }""")
        print(f"== picked cover input: {pick}")
        if pick:
            await bk.set_files_on_input(page, '[data-geo-coverin="1"]', cover_path)
            await asyncio.sleep(4.0)
            await shot_dump(page, out, "03-after-setfiles")
            try:
                await pub._wait_and_click_next(page, 20.0)
                print("== _wait_and_click_next ok")
            except Exception as exc:  # noqa: BLE001
                print(f"== _wait_and_click_next EXC: {exc}")
            await asyncio.sleep(2.5)
            await shot_dump(page, out, "04-after-next")
            try:
                ok = await pub._mark_click_cover_confirm(page)
                print(f"== _mark_click_cover_confirm -> {ok}")
            except Exception as exc:  # noqa: BLE001
                print(f"== _mark_click_cover_confirm EXC: {exc}")
            await asyncio.sleep(2.5)
            await shot_dump(page, out, "05-after-confirm")
        await page.close()
    finally:
        await pool.release(lease)
        await pool.stop()
    print(f"== done -> {out}")
    return 0


if __name__ == "__main__":
    raise SystemExit(asyncio.run(main()))
