"""微信封面 probe3:干净验证「从正文选择」当封面的完整链路 + dump 图片库弹窗 HTML(找缩略图选择器)。

用法:
  PYTHONUTF8=1 GEO_PYBROWSER_TOKEN=devtest GEO_PYBROWSER_HEADLESS=true GEO_PYBROWSER_DRIVER=patchright \
  .venv/Scripts/python.exe -m tools.wx_cover_probe3 <wx_ck.json> <inline_img> <out_dir>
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
from app.publishers import browserkit as bk
from app.publishers import registry
from app.schemas import Account, Article, CookieBundle

# 找「从正文选择」弹窗(请从正文插入的图片…中选择封面)里的可点缩略图,打标第一张。
MARK_CONTENT_IMG_JS = r"""() => {
    const visR = e => { const r=e.getBoundingClientRect(); return r.width>20 && r.height>20; };
    // 定位「选择图片」弹窗:含「从正文插入」「选择封面」字样的可见层
    const dlg=[...document.querySelectorAll('div')].filter(e=>visR(e) && /从正文插入|选择封面/.test(e.innerText||'') && e.getBoundingClientRect().width>300)
        .sort((a,b)=>a.querySelectorAll('*').length-b.querySelectorAll('*').length)[0];
    const root = dlg || document;
    // 缩略图候选:弹窗内、方形、含 img 或有 background-image、可点的小块
    const cands=[...root.querySelectorAll('div,li,a,span,img')].filter(e=>{
        if(!visR(e)) return false;
        const r=e.getBoundingClientRect();
        if(r.width>260||r.height>260) return false;            // 排除大容器
        const hasImg = e.tagName==='IMG' || e.querySelector('img');
        const bg=(getComputedStyle(e).backgroundImage||'');
        return hasImg || /url\(/.test(bg);
    });
    const info={count:cands.length, marked:false, dlg_cls:String((dlg||{}).className||'').slice(0,50), samples:[]};
    for(const c of cands.slice(0,5)){
        const r=c.getBoundingClientRect();
        info.samples.push({tag:c.tagName.toLowerCase(),cls:String(c.className||'').slice(0,40),w:Math.round(r.width),h:Math.round(r.height)});
    }
    if(cands.length){
        // 取最像缩略图的:面积适中的第一个可点祖先
        const t=cands[0]; const tgt=t.closest('li,a,[class*=item],[class*=cell],[class*=img_item],div')||t;
        tgt.setAttribute('data-geo-contentimg','1'); info.marked=true;
    }
    return info;
}"""

NEXT_STATE_JS = r"""() => {
    const vis = e => e && e.offsetParent !== null;
    const nb = [...document.querySelectorAll('button,a,[role=button]')].find(e => vis(e) && (e.textContent||'').trim()==='下一步');
    if (!nb) return {found:false};
    return {found:true, disabled: !!(nb.disabled||/disabled/i.test(String(nb.className))||nb.getAttribute('aria-disabled')==='true')};
}"""


async def shot(page, out, name):
    try:
        await page.screenshot(path=str(out / f"{name}.png"), full_page=False, timeout=8000)
    except Exception as exc:  # noqa: BLE001
        print(f"  shot {name} fail: {exc}")


async def main() -> int:
    ck_path, inline_path, out_dir = sys.argv[1], sys.argv[2], sys.argv[3]
    out = Path(out_dir)
    out.mkdir(parents=True, exist_ok=True)
    setup_logging("info")
    registry.autodiscover()
    pub = registry.get("weixin_mp")

    bundle = CookieBundle(**json.loads(Path(ck_path).read_text(encoding="utf-8")))
    account = Account(id=81, platform_code="weixin_mp", account_name="devtest", cookies=bundle)
    article = Article(
        id=1, title="封面策略验证文章标题2026",
        content="## 正文段一\n\n这是用于进入编辑器并放入正文图片的测试正文,内容足够长以越过校验门槛,确保进入真实编辑流程。\n\n![插图](ia.png)\n\n## 正文段二\n\n再来一段正文文本，保证编辑器内有图有文,便于从正文选择封面。\n",
        inline_images={"ia.png": inline_path},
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
        await asyncio.sleep(1.5)
        await shot(page, out, "p0_body")

        # 开封面面板 → 点「从正文选择」
        op = await pub._open_cover_panel(page)
        await asyncio.sleep(1.2)
        await shot(page, out, "p1_panel")
        # 先 dump popover 里「从正文选择」节点的真实 class 链(本地/生产 DOM 可能不同)
        dom = await bk.eval_script(page, None, default={}, _arg=None, _func=r"""()=>{
            const vis=e=>{const r=e.getBoundingClientRect();return r.width>2&&r.height>2;};
            const btns=[...document.querySelectorAll('.pop-opr__button,[class*=CoverFromContent],[class*=imagedialog],li.pop-opr__item a,#js_cover_null a')];
            const info=btns.map(b=>({cls:String(b.className||''),txt:(b.textContent||'').replace(/\s+/g,'').slice(0,16),vis:vis(b)}));
            const nullpop=document.querySelector('#js_cover_null,.js_cover_null_pop');
            return {btns:info, nullpop_html:(nullpop?nullpop.outerHTML:'').replace(/\s+/g,' ').slice(0,500)};
        }""")
        print("== popover DOM:", json.dumps(dom, ensure_ascii=False))
        # 用稳定 class 点(文案被隐藏 span 污染,精确文本匹配失败)
        mk0 = await bk.eval_script(page, None, default=False, _arg=None,
            _func=r"""()=>{const a=[...document.querySelectorAll('.js_selectCoverFromContent')].find(e=>{const r=e.getBoundingClientRect();return r.width>2&&r.height>2;}); if(!a)return false; a.setAttribute('data-geo-cfc','1'); return true;}""")
        cc = False
        if mk0:
            try:
                await page.locator('[data-geo-cfc="1"]').first.click(timeout=6000)
                cc = True
            except Exception as exc:  # noqa: BLE001
                print(f"== click 从正文选择 EXC: {exc}")
        print(f"== open_panel={op}  mark_cfc={mk0} click 从正文选择={cc}")
        await asyncio.sleep(2.5)
        await shot(page, out, "p2_content_dialog")

        # dump 从正文选择弹窗真实 HTML
        raw = await bk.eval_script(page, None, default="", _arg=None, _func=r"""()=>{let d=document.querySelector('.appmsg_content_img_hd'); if(!d)return '(none)'; let p=d.parentElement||d; for(let i=0;i<2&&p.parentElement;i++) p=p.parentElement; return p.outerHTML.replace(/\s+/g,' ').slice(0,1600);}""")
        (out / "content_dlg_html.txt").write_text(str(raw), encoding="utf-8")
        print("== content_dlg_html head:", str(raw)[:700])
        # 弹窗里点第一张正文图(li.appmsg_content_img_item)
        mk = await bk.eval_script(page, None, default={}, _arg=None, _func=r"""()=>{
            const its=[...document.querySelectorAll('li.appmsg_content_img_item,.appmsg_content_img_list>li')].filter(e=>{const r=e.getBoundingClientRect();return r.width>20&&r.height>20;});
            if(!its.length) return {count:0,marked:false};
            its[0].setAttribute('data-geo-contentimg','1');
            return {count:its.length, marked:true};
        }""")
        print(f"== content imgs: {mk}")
        if mk.get("marked"):
            try:
                await page.locator('[data-geo-contentimg="1"]').first.click(timeout=6000)
                print("== 点第一张正文图 OK")
            except Exception as exc:  # noqa: BLE001
                print(f"== 点正文图 EXC: {exc}")
            await asyncio.sleep(1.5)
            for i in range(6):
                ns = await bk.eval_script(page, None, default={}, _func=NEXT_STATE_JS, _arg=None)
                print(f"  [content next t={i}] {ns}")
                await asyncio.sleep(1.0)
            await shot(page, out, "p3_after_pick")
            # 下一步 → 确认
            await pub._wait_and_click_next(page, 15.0)
            await asyncio.sleep(2.0)
            await shot(page, out, "p4_after_next")
            ok = await pub._mark_click_cover_confirm(page)
            print(f"== confirm -> {ok}")
            await asyncio.sleep(2.0)
            await shot(page, out, "p5_after_confirm")
        cover_set = await pub._cover_is_set(page)
        print(f"==== 从正文选择 封面是否设上: {cover_set}")

        await page.close()
    finally:
        await pool.release(lease)
        await pool.stop()
    print(f"== done -> {out}")
    return 0


if __name__ == "__main__":
    raise SystemExit(asyncio.run(main()))
