import asyncio
from patchright.async_api import async_playwright

ARGS = ["--no-sandbox", "--disable-gpu", "--disable-dev-shm-usage"]

async def try_cfg(name, launch_kwargs, ctx_kwargs):
    try:
        async with async_playwright() as p:
            b = await p.chromium.launch(executable_path="/usr/bin/chromium", **launch_kwargs)
            try:
                ctx = await b.new_context(**ctx_kwargs)
                page = await ctx.new_page()
                try:
                    r = await page.goto("https://www.baidu.com/", wait_until="commit", timeout=20000)
                    print(f"[{name}] OK status={r.status if r else None} url={page.url}")
                except Exception as e:
                    print(f"[{name}] GOTO ERR: {repr(e)[:160]}")
            finally:
                await b.close()
    except Exception as e:
        print(f"[{name}] LAUNCH/CTX ERR: {repr(e)[:160]}")

async def main():
    await try_cfg("A: no-launch-proxy + direct-ctx", {"headless": True, "args": ARGS}, {})
    await try_cfg("B: placeholder + direct://", {"headless": True, "args": ARGS, "proxy": {"server": "per-context"}}, {"proxy": {"server": "direct://"}})
    await try_cfg("C: http-placeholder + bypass*", {"headless": True, "args": ARGS, "proxy": {"server": "http://per-context"}}, {"proxy": {"server": "http://per-context", "bypass": "*"}})

asyncio.run(main())
