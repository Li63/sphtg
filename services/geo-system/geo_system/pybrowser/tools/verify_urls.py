import asyncio, json, logging
from pathlib import Path
from app.api.publish import _cookies_to_playwright, _storage_init_script
from app.config import get_config
from app.pool import BrowserPool
from app.schemas import Account, CookieBundle
URLS={
 "zhihu":("https://zhuanlan.zhihu.com/p/2054042359256572238","ck-zhihu"),
 "csdn":("https://blog.csdn.net/2403_89157345/article/details/16235326","ck-csdn"),
 "bilibili":("https://www.bilibili.com/opus/1218326868673953797","ck-bilibili"),
 "sohu":("https://www.sohu.com/a/1042229694_122806174","ck-sohu"),
 "jianshu":("https://www.jianshu.com/p/962b07c2a225","ck-jianshu"),
}
async def main():
    logging.basicConfig(level=logging.ERROR); cfg=get_config(); pool=BrowserPool(cfg,logging.getLogger("pool")); await pool.start()
    for code,(url,ck) in URLS.items():
        b=CookieBundle(**json.loads(Path(f"/tmp/{ck}.json").read_text(encoding="utf-8")))
        acc=Account(id=998000+hash(code)%1000,platform_code=code,cookies=b); lease=await pool.acquire(acc.id,"")
        try:
            await lease.context.apply_cookies(_cookies_to_playwright(acc))
            page=await lease.context.new_page(); ini=_storage_init_script(acc)
            if ini: await page.add_init_script(ini)
            try: await asyncio.wait_for(page.goto(url,wait_until="commit"),timeout=25)
            except Exception as e: print(code,"goto-err",str(e)[:40]); await pool.release(lease); continue
            await asyncio.sleep(4)
            r=await page.evaluate(r"""()=>({title:document.title.slice(0,50),hasGEO:/GEO测试|封面与插图|测试正文/.test(document.body?document.body.innerText:''),http:location.href.slice(0,60)})""")
            print(code,"->",json.dumps(r,ensure_ascii=False))
        finally:
            await pool.release(lease)
    await pool.stop()
asyncio.run(main())
