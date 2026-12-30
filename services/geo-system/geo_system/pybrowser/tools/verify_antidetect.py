#!/usr/bin/env python3
"""反检测真站验证 harness(在本地 docker / 有 chromium 的机器上跑)。

用真实常驻池(同一指纹/14段脚本/per-context proxy)打开检测站,抓关键信号 + 截图,
出 PASS/FAIL 报告。对应 docs/pybrowser-anti-detection.md §5 真站验证清单。

用法(在 pybrowser/ 目录,装好依赖 + chromium):
  python tools/verify_antidetect.py --account-id 123
  python tools/verify_antidetect.py --account-id 123 --proxy http://user:pass@ip:port --out /tmp/verify
  GEO_PYBROWSER_CHROMIUM_PATH=/path/to/chrome python tools/verify_antidetect.py --account-id 123

注意:这是运行期工具,需真 chromium;结果如实标注(禁假站自测当交付)。CreepJS 等评分仅供参考,
真正命门是各平台(豆包/头条/百家号)真发不被额外标记 —— 那需用真账号 cookie 在对应 publisher 上验。
"""

from __future__ import annotations

import argparse
import asyncio
import json
import os
import sys
from pathlib import Path

# 让 `python tools/verify_antidetect.py` 能 import app.*
sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

from app.config import get_config  # noqa: E402
from app.logging import setup_logging, get_logger  # noqa: E402
from app.pool import BrowserPool  # noqa: E402

_log = get_logger("verify")

# 在主线程抓取的指纹信号(与 override_js spoof 的项一一对应)。
_DUMP_JS = r"""
(async () => {
  const out = {};
  out.webdriver = navigator.webdriver;
  out.languages = navigator.languages;
  out.language = navigator.language;
  out.platform = navigator.platform;
  out.hardwareConcurrency = navigator.hardwareConcurrency;
  out.deviceMemory = navigator.deviceMemory;
  out.maxTouchPoints = navigator.maxTouchPoints;
  out.outerWidth = window.outerWidth;
  out.outerHeight = window.outerHeight;
  out.screen = { width: screen.width, height: screen.height, availWidth: screen.availWidth,
                 availHeight: screen.availHeight, colorDepth: screen.colorDepth };
  out.dpr = window.devicePixelRatio;
  out.hasChrome = !!window.chrome && !!window.chrome.runtime;
  out.pluginsLen = navigator.plugins ? navigator.plugins.length : 0;
  out.uaData = navigator.userAgentData ? {
    brands: navigator.userAgentData.brands, mobile: navigator.userAgentData.mobile,
    platform: navigator.userAgentData.platform } : null;
  // 字体(反检测 #13):声称 Windows 须能命中中文字体
  try { out.fontYaHei = document.fonts.check('12px "Microsoft YaHei"'); } catch(e){ out.fontYaHei = 'err'; }
  try { out.fontSimSun = document.fonts.check('12px "SimSun"'); } catch(e){ out.fontSimSun = 'err'; }
  // WebGL(反检测 #9):renderer 字符串
  try {
    const gl = document.createElement('canvas').getContext('webgl');
    const ext = gl.getExtension('WEBGL_debug_renderer_info');
    out.webglVendor = gl.getParameter(ext ? ext.UNMASKED_VENDOR_WEBGL : 0x1F00);
    out.webglRenderer = gl.getParameter(ext ? ext.UNMASKED_RENDERER_WEBGL : 0x1F01);
  } catch(e){ out.webglRenderer = 'err'; }
  // Playwright 协议层泄漏(反检测 #3):应为 false(Patchright 已修)
  out.pwBindingLeak = ('__playwright__binding__' in window) ||
    Object.getOwnPropertyNames(window).some(k => k.indexOf('__pw') === 0 || k.indexOf('__playwright') === 0);
  // Worker 旁路一致性(反检测 #28):worker 内读到的值须与主线程一致
  try {
    const code = `self.onmessage = () => {
      const r = { hc: navigator.hardwareConcurrency, ua: navigator.userAgent, dm: navigator.deviceMemory };
      try { const gl = new OffscreenCanvas(1,1).getContext('webgl');
        const e = gl.getExtension('WEBGL_debug_renderer_info');
        r.webglRenderer = gl.getParameter(e ? e.UNMASKED_RENDERER_WEBGL : 0x1F01);
      } catch(e){ r.webglRenderer = 'err'; }
      self.postMessage(r);
    };`;
    const blob = new Blob([code], { type: 'application/javascript' });
    const w = new Worker(URL.createObjectURL(blob));
    out.worker = await new Promise((res) => {
      const t = setTimeout(() => res({ timeout: true }), 4000);
      w.onmessage = (e) => { clearTimeout(t); res(e.data); };
      w.postMessage(1);
    });
  } catch(e){ out.worker = { err: String(e) }; }
  return out;
})()
"""

_CHECK_PAGES = [
    ("creepjs", "https://abrahamjuliot.github.io/creepjs/"),
    ("webrtc_leak", "https://browserleaks.com/webrtc"),
    ("ip", "https://browserleaks.com/ip"),
]


def _evaluate(signals: dict) -> list[tuple[str, bool, str]]:
    """据抓到的信号给 PASS/FAIL 判定(对齐反检测红线)。"""
    checks: list[tuple[str, bool, str]] = []
    w = signals.get("worker") or {}

    def add(name, ok, detail):
        checks.append((name, bool(ok), str(detail)))

    add("webdriver 非 true", signals.get("webdriver") is not True, signals.get("webdriver"))
    add("languages 多元素数组", isinstance(signals.get("languages"), list) and len(signals.get("languages") or []) >= 1
        and "," not in (signals.get("languages") or [""])[0], signals.get("languages"))
    add("outerWidth 非 0(#11)", signals.get("outerWidth", 0) != 0, signals.get("outerWidth"))
    add("hasChrome.runtime", signals.get("hasChrome"), signals.get("hasChrome"))
    add("plugins 非空", signals.get("pluginsLen", 0) > 0, signals.get("pluginsLen"))
    add("字体 Microsoft YaHei 命中(#13)", signals.get("fontYaHei") is True, signals.get("fontYaHei"))
    add("无 Playwright 协议泄漏(#3,需 Patchright)", signals.get("pwBindingLeak") is False, signals.get("pwBindingLeak"))
    # Worker 一致性(#28)
    add("Worker hardwareConcurrency 一致(#28)",
        w.get("hc") == signals.get("hardwareConcurrency"), f'{w.get("hc")} vs {signals.get("hardwareConcurrency")}')
    add("Worker WebGL renderer 一致(#28)",
        w.get("webglRenderer") == signals.get("webglRenderer"),
        f'{w.get("webglRenderer")} vs {signals.get("webglRenderer")}')
    return checks


async def run(account_id: int, proxy: str, out_dir: str) -> int:
    setup_logging("info")
    os.makedirs(out_dir, exist_ok=True)
    cfg = get_config()
    pool = BrowserPool(cfg, get_logger("pool"))
    await pool.start()
    if not pool.available:
        print("FAIL: 浏览器池不可用(未装 chromium / driver?)。装好后重试。")
        return 2
    print(f"driver = {pool.driver_name}")

    lease = await pool.acquire(account_id, proxy)
    report: dict = {"account_id": account_id, "proxy": bool(proxy), "driver": pool.driver_name}
    try:
        page = await lease.context.new_page()
        try:
            # 1) 自带指纹/Worker/字体信号
            await page.goto("about:blank")
            signals = await page.evaluate(_DUMP_JS)
            report["signals"] = signals
            # 2) 真站截图(CreepJS / WebRTC / IP)
            shots = {}
            for name, url in _CHECK_PAGES:
                try:
                    await page.goto(url, wait_until="load", timeout=45000)
                    await asyncio.sleep(6)  # 等 CreepJS 等算分
                    p = os.path.join(out_dir, f"{name}.png")
                    await page.screenshot(path=p, full_page=False)
                    shots[name] = p
                except Exception as exc:  # noqa: BLE001
                    shots[name] = f"ERR: {exc}"
            report["screenshots"] = shots
        finally:
            await page.close()
    finally:
        await pool.release(lease)
        await pool.stop()

    checks = _evaluate(report.get("signals") or {})
    report["checks"] = [{"name": n, "pass": ok, "detail": d} for n, ok, d in checks]
    failed = [n for n, ok, _ in checks if not ok]

    with open(os.path.join(out_dir, "report.json"), "w", encoding="utf-8") as f:
        json.dump(report, f, ensure_ascii=False, indent=2)

    print("\n==== 反检测验证 ====")
    for n, ok, d in checks:
        print(f"  [{'PASS' if ok else 'FAIL'}] {n}  ({d})")
    print(f"\n截图 + report.json → {out_dir}")
    print("注意:CreepJS 评分需人工看截图;平台真发命门须用真账号 cookie 在对应 publisher 上验。")
    if failed:
        print(f"\n{len(failed)} 项未过:{failed}")
        return 1
    print("\n本机信号全过(真站平台行为仍须人工复核)。")
    return 0


def main() -> None:
    ap = argparse.ArgumentParser(prog="verify_antidetect")
    ap.add_argument("--account-id", type=int, required=True, help="用哪个账号的稳定指纹")
    ap.add_argument("--proxy", default="", help="可选代理 http://user:pass@ip:port")
    ap.add_argument("--out", default="./verify-out", help="截图/报告输出目录")
    args = ap.parse_args()
    raise SystemExit(asyncio.run(run(args.account_id, args.proxy, args.out)))


if __name__ == "__main__":
    main()
