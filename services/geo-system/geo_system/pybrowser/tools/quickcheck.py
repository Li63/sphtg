#!/usr/bin/env python3
"""本机反检测信号快检(不碰境外站,秒出)。在容器里 docker exec 跑。"""
import asyncio, json, sys
from pathlib import Path
sys.path.insert(0, str(Path(__file__).resolve().parent.parent))
from app.config import get_config
from app.logging import setup_logging, get_logger
from app.pool import BrowserPool

DUMP = r"""
(async () => {
  const o = {};
  o.webdriver = navigator.webdriver;
  o.languages = navigator.languages;
  o.platform = navigator.platform;
  o.hardwareConcurrency = navigator.hardwareConcurrency;
  o.deviceMemory = navigator.deviceMemory;
  o.outerWidth = window.outerWidth; o.outerHeight = window.outerHeight;
  o.pluginsLen = navigator.plugins ? navigator.plugins.length : 0;
  o.uaData = navigator.userAgentData ? {brands: navigator.userAgentData.brands, platform: navigator.userAgentData.platform} : null;
  o.ua = navigator.userAgent;
  try { o.fontYaHei = document.fonts.check('12px "Microsoft YaHei"'); } catch(e){ o.fontYaHei='err'; }
  try { const gl=document.createElement('canvas').getContext('webgl'); const e=gl.getExtension('WEBGL_debug_renderer_info'); o.webglRenderer=gl.getParameter(e?e.UNMASKED_RENDERER_WEBGL:0x1F01);} catch(e){o.webglRenderer='err';}
  o.pwLeak = ('__playwright__binding__' in window) || Object.getOwnPropertyNames(window).some(k=>k.indexOf('__pw')===0||k.indexOf('__playwright')===0);
  try {
    const code = `self.onmessage=()=>{const r={hc:navigator.hardwareConcurrency,ua:navigator.userAgent};try{const gl=new OffscreenCanvas(1,1).getContext('webgl');const e=gl.getExtension('WEBGL_debug_renderer_info');r.webglRenderer=gl.getParameter(e?e.UNMASKED_RENDERER_WEBGL:0x1F01);}catch(e){r.webglRenderer='err';}self.postMessage(r);};`;
    const w = new Worker(URL.createObjectURL(new Blob([code],{type:'application/javascript'})));
    o.worker = await new Promise(res=>{const t=setTimeout(()=>res({timeout:true}),4000); w.onmessage=e=>{clearTimeout(t);res(e.data);}; w.postMessage(1);});
  } catch(e){ o.worker={err:String(e)}; }
  return o;
})()
"""

async def main():
    setup_logging("warning")
    cfg = get_config()
    pool = BrowserPool(cfg, get_logger("pool"))
    await pool.start()
    if not pool.available:
        print("POOL UNAVAILABLE"); return 2
    lease = await pool.acquire(123, "")
    try:
        page = await lease.context.new_page()
        await page.goto("about:blank")
        sig = await page.evaluate(DUMP)
        await page.close()
    finally:
        await pool.release(lease); await pool.stop()
    w = sig.get("worker") or {}
    checks = [
        ("webdriver!=true", sig.get("webdriver") is not True, sig.get("webdriver")),
        ("languages 多元素数组", isinstance(sig.get("languages"),list) and "," not in (sig.get("languages") or [""])[0], sig.get("languages")),
        ("Client Hints uaData 注入成功(UA命门修复)", sig.get("uaData") is not None, (sig.get("uaData") or {}).get("brands")),
        ("outerWidth!=0", sig.get("outerWidth",0)!=0, sig.get("outerWidth")),
        ("plugins 非空", sig.get("pluginsLen",0)>0, sig.get("pluginsLen")),
        ("字体 Microsoft YaHei 命中(#13)", sig.get("fontYaHei") is True, sig.get("fontYaHei")),
        ("无 Playwright 协议泄漏(#3)", sig.get("pwLeak") is False, sig.get("pwLeak")),
        ("Worker hardwareConcurrency 一致(#28)", w.get("hc")==sig.get("hardwareConcurrency"), f"{w.get('hc')} vs {sig.get('hardwareConcurrency')}"),
        ("Worker WebGL 一致(#28)", w.get("webglRenderer")==sig.get("webglRenderer"), f"{w.get('webglRenderer')} vs {sig.get('webglRenderer')}"),
    ]
    print("\n==== 本机反检测信号 ====")
    for n,ok,d in checks: print(f"  [{'PASS' if ok else 'FAIL'}] {n}  ({d})")
    print("\nUA:", sig.get("ua"))
    print("uaData:", json.dumps(sig.get("uaData"), ensure_ascii=False))
    fails=[n for n,ok,_ in checks if not ok]
    print(f"\n{'ALL PASS' if not fails else str(len(fails))+' FAIL: '+str(fails)}")
    return 0 if not fails else 1

if __name__ == "__main__":
    raise SystemExit(asyncio.run(main()))
