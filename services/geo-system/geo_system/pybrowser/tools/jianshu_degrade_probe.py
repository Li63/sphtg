"""简书降级逻辑探针(不真发):验证 ①_clear_editor 防累积(填后字数≈本篇,非旧草稿累积)
②_remove_broken_images 只删坏图(blob/data)留 jianshu.io 好图 ③_image_upload_fail_gate 识别拦截弹窗。

用法:
  PYTHONUTF8=1 GEO_PYBROWSER_TOKEN=devtest GEO_PYBROWSER_HEADLESS=true GEO_PYBROWSER_DRIVER=patchright \
  .venv/Scripts/python.exe -m tools.jianshu_degrade_probe <jianshu_ck.json> <inline_img>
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

_EDITOR = 'div.kalamu-area[contenteditable="true"]'


async def editor_text_len(page):
    return int(await bk.eval_script(page, None, default=0, _arg=_EDITOR,
        _func=r"""(sel)=>{const e=document.querySelector(sel);return e?((e.innerText||'').replace(/\s+/g,'')).length:0;}""") or 0)


async def img_count(page):
    return await bk.eval_script(page, None, default={}, _arg=_EDITOR, _func=r"""(sel)=>{
        const e=document.querySelector(sel)||document; let good=0,bad=0;
        e.querySelectorAll('img').forEach(im=>{const s=im.getAttribute('src')||im.src||''; if(s.startsWith('http')&&/jianshu\.io/i.test(s))good++;else bad++;});
        return {good,bad,total:good+bad};
    }""")


async def main() -> int:
    ck_path, inline_path = sys.argv[1], sys.argv[2]
    setup_logging("warning")
    registry.autodiscover()
    pub = registry.get("jianshu")
    bundle = CookieBundle(**json.loads(Path(ck_path).read_text(encoding="utf-8")))
    account = Account(id=85, platform_code="jianshu", account_name="devtest", cookies=bundle)
    content = ("# 简书降级探针标题\n\n这是一段足够长的测试正文用于越过最小长度校验并进入真实编辑流程，"
               "再写一些文字确保字数可观便于核对清空是否生效。\n\n## 小节\n\n继续一段文字内容。\n")
    article = Article(id=1, title="简书降级探针标题2026", content=content, inline_images={"x.png": inline_path})

    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    lease = await pool.acquire(account.id, "")
    try:
        await lease.context.apply_cookies(_cookies_to_playwright(account))
        page = await lease.context.new_page()
        ijs = _storage_init_script(account)
        if ijs:
            await page.add_init_script(ijs)
        # 进编辑器
        await page.goto(pub.editor_url, wait_until="commit", timeout=30000)
        try:
            await page.wait_for_load_state("load", timeout=20000)
        except Exception:  # noqa: BLE001
            pass
        await pub._dismiss_overlays(page)
        await pub._maybe_new_article(page)
        await pub._fill_title(page, article.title)

        # 故意往编辑器塞一段「旧内容」模拟复用旧草稿
        await bk.eval_script(page, None, default=None, _arg=_EDITOR, _func=r"""(sel)=>{const e=document.querySelector(sel);if(e){e.focus();document.execCommand('insertText',false,'这是上一篇残留的旧草稿内容'.repeat(20));}}""")
        before = await editor_text_len(page)
        # 走真实 _fill_body(内部会 _clear_editor 再灌本篇)
        await pub._fill_body(page, article)
        after = await editor_text_len(page)
        print(f"[clear] 注入旧内容后字数={before}  _fill_body后字数={after}  (应≈本篇而非累积)")

        # 注入一张坏图(blob)+一张冒充 jianshu.io 的好图,验证只删坏图
        await bk.eval_script(page, None, default=None, _arg=_EDITOR, _func=r"""(sel)=>{
            const e=document.querySelector(sel); if(!e)return;
            const bad=document.createElement('img'); bad.src='blob:https://www.jianshu.com/fake-broken'; e.appendChild(bad);
            const good=document.createElement('img'); good.src='https://upload-images.jianshu.io/upload_images/abc.png'; e.appendChild(good);
        }""")
        c0 = await img_count(page)
        removed = await pub._remove_broken_images(page)
        c1 = await img_count(page)
        print(f"[remove] 注入后={c0}  删除数={removed}  删后={c1}  (应只删 bad,good 保留)")

        # 注入拦截弹窗文本,验证 gate 识别
        await bk.eval_script(page, None, default=None, _arg=None, _func=r"""()=>{const d=document.createElement('div');d.textContent='有图片未上传成功,请删除或重新上传图片。';d.style.cssText='position:fixed;left:40px;top:40px;width:300px;height:80px;z-index:99999;background:#fff;';d.id='geo-fake-gate';document.body.appendChild(d);}""")
        gate = await pub._image_upload_fail_gate(page)
        print(f"[gate] 注入拦截弹窗后 _image_upload_fail_gate={gate}  (应 True)")

        await page.close()
    finally:
        await pool.release(lease)
        await pool.stop()
    return 0


if __name__ == "__main__":
    raise SystemExit(asyncio.run(main()))
