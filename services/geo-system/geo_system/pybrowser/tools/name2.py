import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle

T = {
    "baijiahao": "https://baijiahao.baidu.com/builder/rc/settings/account",
    "zhihu": "https://www.zhihu.com/settings/profile",
    "jianshu": "https://www.jianshu.com/settings/basic",
    "bilibili": "https://account.bilibili.com/account/home/userInfo",
}
JS = r"""() => {
  const out={title:document.title,hits:[]};
  const re=/(nick|user.?name|昵称|name)/i;
  document.querySelectorAll('input').forEach(el=>{
    const c=String(el.className)+' '+String(el.id)+' '+String(el.name);
    if(re.test(c)&&el.value&&el.value.length<=24) out.hits.push('input:'+el.value);
  });
  document.querySelectorAll('[class*="name"],[class*="nick"],h1,h2,.username').forEach(el=>{
    if(out.hits.length>=10)return;
    if(el.offsetParent===null)return;
    const t=(el.innerText||'').trim();
    if(t&&t.length>=2&&t.length<=20&&!/登录|设置|首页|创作|管理/.test(t)) out.hits.push(t);
  });
  return out;
}"""


async def main():
    logging.basicConfig(level=logging.ERROR)
    cfg = get_config()
    pool = BrowserPool(cfg, logging.getLogger("pool"))
    await pool.start()
    Path("/tmp/acctname2").mkdir(exist_ok=True)
    try:
        for code, url in T.items():
            b = CookieBundle(**json.loads(Path(f"/tmp/ck-{code}.json").read_text(encoding="utf-8")))
            acc = Account(id=771000 + abs(hash(code)) % 1000, platform_code=code, cookies=b)
            lease = await pool.acquire(acc.id, "")
            try:
                await lease.context.apply_cookies(_cookies_to_playwright(acc))
                page = await lease.context.new_page()
                ini = _storage_init_script(acc)
                if ini:
                    await page.add_init_script(ini)
                try:
                    await asyncio.wait_for(page.goto(url, wait_until="commit"), timeout=25)
                except Exception:
                    pass
                try:
                    await page.wait_for_load_state("load", timeout=12)
                except Exception:
                    pass
                await asyncio.sleep(3.5)
                try:
                    r = await asyncio.wait_for(page.evaluate(JS), timeout=8)
                except Exception as e:
                    r = {"err": str(e)}
                try:
                    await page.screenshot(path=f"/tmp/acctname2/{code}.jpg", type="jpeg", quality=75)
                except Exception:
                    pass
                print(code, json.dumps(r, ensure_ascii=False))
                await page.close()
            finally:
                await pool.release(lease)
    finally:
        await pool.stop()


asyncio.run(main())
