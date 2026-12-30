"""反检测指纹派生 —— 逐字节移植自 Go server/internal/infra/browser/browser.go。

移植对应关系(parity 红线,改这里须同步 Go 并跑 golden 对齐测试):
  - deriveFingerprint  ← browser.go:973-1003(FNV-1a,7 个独立 salt:ua/viewport/webgl/hw/net/lang/tz)
  - 各 *Pool          ← browser.go:930-971(uaPool/platformPool 同索引配对等)
  - OverrideJS        ← browser.go:679-914(14 段)
  - buildUAMetadata   ← browser.go:480-510(Client Hints / userAgentData)
  - alignChromeVersion← browser.go:515-554
  - deviceFingerprintSeed ← browser.go:918-926(Canvas 噪声稳定 seed)

指纹漂移 = 风控批量识别。同账号永远同指纹;跨账号不同。

⚠️ Playwright 专属硬化(Go parity 之外)见文末 _PLAYWRIGHT_EXTRA_JS,
   并由 slot.py 在 launch/CDP 层补 WebRTC 防泄漏、ignore --enable-automation、Client Hints。
   完整反检测缺口清单见 ../../docs/pybrowser-anti-detection.md(研究中)。
"""

from __future__ import annotations

import json
from dataclasses import dataclass

# FNV-1a 32bit(与 Go hash/fnv.New32a 一致:先 xor 后乘)。
_FNV_OFFSET_32 = 0x811C9DC5
_FNV_PRIME_32 = 0x01000193


def fnv1a32(data: bytes) -> int:
    h = _FNV_OFFSET_32
    for byte in data:
        h ^= byte
        h = (h * _FNV_PRIME_32) & 0xFFFFFFFF
    return h


def _salt_hash(salt: str, account_id: int) -> int:
    """对齐 Go:hh.Write([]byte(salt)) 后 Fprintf(":%d", accountID) → 字节为 salt + ":" + 十进制ID。"""
    return fnv1a32(f"{salt}:{account_id}".encode())


def _parse_languages(accept_language: str) -> list[str]:
    """把 Accept-Language 头("zh-CN,zh;q=0.9,en;q=0.8")解析成 navigator.languages 数组
    (["zh-CN","zh","en"],去权重 q)。

    修正 Go 的 tell:Go 把整串塞进单元素数组 ['zh-CN,zh;q=0.9'] —— 真机是多元素 tag 数组。
    """
    out: list[str] = []
    for part in accept_language.split(","):
        tag = part.split(";")[0].strip()
        if tag and tag not in out:
            out.append(tag)
    return out


# ── 指纹池(逐字节对齐 browser.go:930-971)──────────────────────────────────────
_UA_POOL = [
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36",
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/129.0.0.0 Safari/537.36",
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36",
]
# 与 _UA_POOL 同索引配对(防 macOS UA 配 Win32 platform)。
_PLATFORM_POOL = ["Win32", "Win32", "Win32", "MacIntel", "MacIntel"]
_VIEWPORT_POOL: list[tuple[int, int]] = [
    (1920, 1080), (1366, 768), (1536, 864), (1440, 900),
    (1280, 720), (1600, 900), (2560, 1440),
]
_LANGUAGE_POOL = ["zh-CN,zh;q=0.9", "zh-CN,zh;q=0.9,en;q=0.8"]
# 仅保留东八区(UTC+8)时区(对齐 browser.go):Asia/Urumqi 在 IANA tzdata 中为 UTC+6,
# 与国内东八区代理 IP 不一致会触发字节/阿里/腾讯异地环境验证码。
_TIMEZONE_POOL = ["Asia/Shanghai", "Asia/Chongqing", "Asia/Harbin"]
_WEBGL_POOL: list[tuple[str, str]] = [
    ("Google Inc. (Intel)", "ANGLE (Intel, Intel(R) UHD Graphics 630 Direct3D11 vs_5_0 ps_5_0, D3D11)"),
    ("Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce GTX 1660 Direct3D11 vs_5_0 ps_5_0, D3D11)"),
    ("Google Inc. (AMD)", "ANGLE (AMD, AMD Radeon RX 580 Direct3D11 vs_5_0 ps_5_0, D3D11)"),
    ("Apple Inc.", "Apple M1"),
    ("Intel Inc.", "Intel Iris Plus Graphics 645"),
]
# 硬件档:memory(GB) + cpu 核数,同档位合理(避免 4GB+16 核这种被判伪造的组合)。
_HARDWARE_POOL: list[tuple[int, int]] = [(4, 4), (8, 8), (8, 4), (16, 8), (16, 16)]
# 网络档:rtt(ms) + downlink(Mbps)。
_NETWORK_POOL: list[tuple[int, int]] = [(50, 10), (100, 10), (80, 20), (150, 5)]


@dataclass(frozen=True)
class Fingerprint:
    ua: str
    accept_language: str
    platform: str
    timezone: str
    viewport_w: int
    viewport_h: int
    webgl_vendor: str
    webgl_renderer: str
    device_memory: int
    hardware_concurrency: int
    connection_rtt: int
    connection_downlink: int

    @property
    def viewport(self) -> tuple[int, int]:
        return (self.viewport_w, self.viewport_h)

    @property
    def locale(self) -> str:
        # navigator.language 单数取首段(zh-CN)。Playwright context locale 用它。
        return self.accept_language.split(",", 1)[0]

    def device_fingerprint_seed(self) -> int:
        """Canvas 噪声稳定 seed(对齐 browser.go:918-926)。"""
        v = fnv1a32(
            f"{self.ua}|{self.viewport_w}|{self.viewport_h}|{self.webgl_renderer}".encode()
        )
        return v if v != 0 else 1  # xorshift 不能 seed=0

    def ua_metadata(self) -> dict | None:
        """Client Hints(userAgentData),供 CDP Emulation.setUserAgentOverride。"""
        return build_ua_metadata(self.ua)

    def worker_override_js(self) -> str:
        """Worker 作用域反检测脚本(反检测 #28:Worker/ServiceWorker/OffscreenCanvas 有独立
        navigator + WebGL,读到未伪造真值导致与主线程不一致即穿)。

        Worker 里**没有** document/window/screen,只 spoof self.navigator 标量 + OffscreenCanvas
        的 WebGL getParameter,且必须与主线程 override_js 的值一致。
        接线(待真机验证):IdentityContext 经 CDP Target.setAutoAttach(waitForDebuggerOnStart)
        在 worker target 上 addScriptToEvaluateOnNewDocument 注入本脚本。见 docs §2 #28。
        """
        script = _WORKER_OVERRIDE_TEMPLATE
        repl = {
            "%%PLATFORM%%": json.dumps(self.platform),
            "%%LANGUAGES%%": json.dumps(_parse_languages(self.accept_language)),
            "%%LANGUAGE_SINGULAR%%": json.dumps(self.locale),
            "%%WEBGL_VENDOR%%": json.dumps(self.webgl_vendor),
            "%%WEBGL_RENDERER%%": json.dumps(self.webgl_renderer),
            "%%DEVICE_MEMORY%%": str(self.device_memory),
            "%%HW%%": str(self.hardware_concurrency),
        }
        for k, v in repl.items():
            script = script.replace(k, v)
        return script

    def override_js(self) -> str:
        """14 段反检测注入脚本(+ Playwright 专属硬化)。"""
        max_touch = 0  # 桌面(Win32/MacIntel)= 0
        script = _OVERRIDE_TEMPLATE
        repl = {
            "%%PLATFORM%%": json.dumps(self.platform),
            "%%LANGUAGES%%": json.dumps(_parse_languages(self.accept_language)),  # 正确多元素数组(反检测#3)
            "%%WEBGL_VENDOR%%": json.dumps(self.webgl_vendor),
            "%%WEBGL_RENDERER%%": json.dumps(self.webgl_renderer),
            "%%RTT%%": str(self.connection_rtt),
            "%%DOWNLINK%%": str(self.connection_downlink),
            "%%DEVICE_MEMORY%%": str(self.device_memory),
            "%%HW%%": str(self.hardware_concurrency),
            "%%MAXTOUCH%%": str(max_touch),
            "%%SEED%%": str(self.device_fingerprint_seed()),
            "%%LANGUAGE_SINGULAR%%": json.dumps(self.locale),
        }
        for k, v in repl.items():
            script = script.replace(k, v)
        return script


def derive(account_id: int) -> Fingerprint:
    """由 accountID 稳定派生指纹(对齐 browser.go deriveFingerprint)。"""
    ua_idx = _salt_hash("ua", account_id) % len(_UA_POOL)
    vp = _VIEWPORT_POOL[_salt_hash("viewport", account_id) % len(_VIEWPORT_POOL)]
    wg = _WEBGL_POOL[_salt_hash("webgl", account_id) % len(_WEBGL_POOL)]
    hw = _HARDWARE_POOL[_salt_hash("hw", account_id) % len(_HARDWARE_POOL)]
    nw = _NETWORK_POOL[_salt_hash("net", account_id) % len(_NETWORK_POOL)]
    return Fingerprint(
        ua=_UA_POOL[ua_idx],
        platform=_PLATFORM_POOL[ua_idx],  # 与 UA 配对
        accept_language=_LANGUAGE_POOL[_salt_hash("lang", account_id) % len(_LANGUAGE_POOL)],
        timezone=_TIMEZONE_POOL[_salt_hash("tz", account_id) % len(_TIMEZONE_POOL)],
        viewport_w=vp[0],
        viewport_h=vp[1],
        webgl_vendor=wg[0],
        webgl_renderer=wg[1],
        device_memory=hw[0],
        hardware_concurrency=hw[1],
        connection_rtt=nw[0],
        connection_downlink=nw[1],
    )


def account_fingerprint_seed(account) -> int:
    """优先读取账号登录期固化的 fingerprint_seed,确保存量与新增账号登录↔问询指纹零突变。"""
    if account is None:
        return 0
    try:
        extra = getattr(getattr(account, "cookies", None), "extra", None) or {}
        raw = extra.get("fingerprint_seed")
        if raw is not None and str(raw).strip() != "":
            seed = int(str(raw).strip())
            if seed != 0:
                return seed
    except (TypeError, ValueError):
        pass
    try:
        return int(getattr(account, "id", 0) or 0)
    except (TypeError, ValueError):
        return 0


# ── UA 版本对齐 + Client Hints(browser.go:480-554)──────────────────────────────
def _chrome_version_token(ua: str) -> str:
    k = "Chrome/"
    i = ua.find(k)
    if i < 0:
        return ""
    rest = ua[i + len(k):]
    sp = rest.find(" ")
    return rest[:sp] if sp >= 0 else rest


def _chrome_major(ua: str) -> str:
    tok = _chrome_version_token(ua)
    major = ""
    for ch in tok:
        if ch.isdigit():
            major += ch
        else:
            break
    return major


def align_chrome_version(spoof_ua: str, real_ua: str) -> str:
    """把 spoof UA 的 Chrome 版本替换成真实 chromium 版本(命门:jianshu/bilibili 校验真实版本)。"""
    real_ver = _chrome_version_token(real_ua)
    spoof_ver = _chrome_version_token(spoof_ua)
    if not real_ver or not spoof_ver or real_ver == spoof_ver:
        return spoof_ua
    return spoof_ua.replace("Chrome/" + spoof_ver, "Chrome/" + real_ver, 1)


def build_ua_metadata(ua: str) -> dict | None:
    """据伪造 UA 构造一致的 Client Hints(对齐 browser.go buildUAMetadata)。取不到版本返 None。"""
    major = _chrome_major(ua)
    if not major:
        return None
    plat, plat_ver = "Windows", "10.0.0"
    if "Macintosh" in ua or "Mac OS X" in ua:
        plat, plat_ver = "macOS", "10.15.7"
    full = major + ".0.0.0"
    return {
        "brands": [
            {"brand": "Chromium", "version": major},
            {"brand": "Google Chrome", "version": major},
            {"brand": "Not_A Brand", "version": "24"},
        ],
        "fullVersionList": [
            {"brand": "Chromium", "version": full},
            {"brand": "Google Chrome", "version": full},
            {"brand": "Not_A Brand", "version": "24.0.0.0"},
        ],
        "fullVersion": full,
        "platform": plat,
        "platformVersion": plat_ver,
        "architecture": "x86",
        # model 是 CDP Emulation.UserAgentMetadata 的**必填**字段(桌面恒空串);
        # 漏了它 → setUserAgentOverride 报 "Invalid parameters"(真浏览器实测到的 bug)。
        "model": "",
        "bitness": "64",
        "wow64": False,
        "mobile": False,
    }


# ── 14 段 OverrideJS(逐字节移植 browser.go:684-906)──────────────────────────────
# 用 %%TOKEN%% 占位 + str.replace 注入,避免 JS 大量花括号与 f-string/format 冲突。
_OVERRIDE_TEMPLATE = r"""
(() => {
  // 1) navigator.webdriver:覆到 Navigator.prototype(原型层 getter),不要实例层。
  //    配 --disable-blink-features=AutomationControlled 本已使其原生 false;实例层 defineProperty
  //    会被 getOwnPropertyDescriptor(navigator,'webdriver') 识破为"被 patch"(反检测清单 #1/#20)。
  try { Object.defineProperty(Navigator.prototype, 'webdriver', { get: () => false, configurable: true }); } catch(e){}

  // 2) navigator.platform / languages
  try { Object.defineProperty(navigator, 'platform', { get: () => %%PLATFORM%%, configurable: true }); } catch(e){}
  try { Object.defineProperty(navigator, 'languages', { get: () => %%LANGUAGES%%, configurable: true }); } catch(e){}

  // 3) WebGL vendor/renderer(WebGL1 + WebGL2)
  try {
    const _getParameter = WebGLRenderingContext.prototype.getParameter;
    WebGLRenderingContext.prototype.getParameter = function (p) {
      if (p === 37445) return %%WEBGL_VENDOR%%;
      if (p === 37446) return %%WEBGL_RENDERER%%;
      return _getParameter.call(this, p);
    };
    if (typeof WebGL2RenderingContext !== 'undefined') {
      const _getParameter2 = WebGL2RenderingContext.prototype.getParameter;
      WebGL2RenderingContext.prototype.getParameter = function (p) {
        if (p === 37445) return %%WEBGL_VENDOR%%;
        if (p === 37446) return %%WEBGL_RENDERER%%;
        return _getParameter2.call(this, p);
      };
    }
  } catch(e){}

  // 4) chrome.* 全家桶
  try {
    window.chrome = window.chrome || {};
    window.chrome.runtime = window.chrome.runtime || { OnInstalledReason: {}, PlatformOs: {} };
    window.chrome.app = window.chrome.app || { isInstalled: false };
    window.chrome.csi = window.chrome.csi || function(){};
    window.chrome.loadTimes = window.chrome.loadTimes || function(){};
  } catch(e){}

  // 5) plugins(PluginArray 原型,过 instanceof)
  try {
    const fakePlugin = (name, desc, filename) => {
      const p = Object.create(Plugin.prototype);
      Object.defineProperties(p, {
        name:        { value: name },
        description: { value: desc },
        filename:    { value: filename },
        length:      { value: 1 },
      });
      return p;
    };
    const plugins = [
      fakePlugin('PDF Viewer',         'Portable Document Format', 'internal-pdf-viewer'),
      fakePlugin('Chrome PDF Viewer',  '',                         'mhjfbmdgcfjbbpaeojofohoefgiehjai'),
      fakePlugin('Chromium PDF Viewer','',                         'internal-pdf-viewer'),
    ];
    const arr = Object.create(PluginArray.prototype);
    plugins.forEach((p, i) => { arr[i] = p; arr[p.name] = p; });
    Object.defineProperty(arr, 'length', { value: plugins.length });
    Object.defineProperty(navigator, 'plugins', { get: () => arr, configurable: true });
  } catch(e){}

  // 6) visibilityState 强制 visible(关键:否则豆包/DeepSeek 后台 lifecycle 暂停 SSE)
  try {
    Object.defineProperty(document, 'visibilityState',       { get: () => 'visible', configurable: true });
    Object.defineProperty(document, 'hidden',                { get: () => false,     configurable: true });
    Object.defineProperty(document, 'webkitVisibilityState', { get: () => 'visible', configurable: true });
    Object.defineProperty(document, 'webkitHidden',          { get: () => false,     configurable: true });
    const origAdd = document.addEventListener;
    document.addEventListener = function(type, listener, options) {
      if (type === 'visibilitychange' || type === 'webkitvisibilitychange') return;
      return origAdd.call(this, type, listener, options);
    };
  } catch(e){}

  // 7) permissions.query 枚举返合理值
  try {
    if (navigator.permissions && navigator.permissions.query) {
      const orig = navigator.permissions.query.bind(navigator.permissions);
      const fakeStates = {
        notifications: 'default',
        geolocation:   'prompt',
        camera:        'prompt',
        microphone:    'prompt',
        'clipboard-read':  'prompt',
        'clipboard-write': 'granted',
        'persistent-storage': 'granted',
      };
      navigator.permissions.query = function(p) {
        const name = p && p.name;
        if (name in fakeStates) {
          return Promise.resolve({ state: fakeStates[name], onchange: null });
        }
        return orig(p);
      };
    }
  } catch(e){}

  // 8) navigator.connection(NetworkInformation)
  try {
    const conn = {
      effectiveType: '4g',
      rtt:        %%RTT%%,
      downlink:   %%DOWNLINK%%,
      saveData:   false,
      type:       'wifi',
      onchange:   null,
      addEventListener: function(){}, removeEventListener: function(){},
    };
    Object.defineProperty(navigator, 'connection',      { get: () => conn, configurable: true });
    Object.defineProperty(navigator, 'mozConnection',   { get: () => conn, configurable: true });
    Object.defineProperty(navigator, 'webkitConnection',{ get: () => conn, configurable: true });
  } catch(e){}

  // 9) deviceMemory / hardwareConcurrency / maxTouchPoints
  try {
    Object.defineProperty(navigator, 'deviceMemory',        { get: () => %%DEVICE_MEMORY%%, configurable: true });
    Object.defineProperty(navigator, 'hardwareConcurrency', { get: () => %%HW%%, configurable: true });
    Object.defineProperty(navigator, 'maxTouchPoints',      { get: () => %%MAXTOUCH%%, configurable: true });
  } catch(e){}

  // 10) Canvas 噪声(账号稳定 xorshift seed)
  try {
    const seed = %%SEED%%;
    let rngState = seed >>> 0;
    const rng = function() {
      rngState ^= rngState << 13; rngState >>>= 0;
      rngState ^= rngState >>> 17; rngState >>>= 0;
      rngState ^= rngState << 5;  rngState >>>= 0;
      return (rngState >>> 0) / 4294967296;
    };
    const origToDataURL = HTMLCanvasElement.prototype.toDataURL;
    HTMLCanvasElement.prototype.toDataURL = function() {
      try {
        const ctx = this.getContext('2d');
        if (ctx) {
          const w = this.width, h = this.height;
          if (w > 0 && h > 0) {
            const img = ctx.getImageData(0, 0, w, h);
            for (let i = 3; i < img.data.length; i += 4 * 50) {
              img.data[i] = Math.max(0, Math.min(255, img.data[i] + (rng() < 0.5 ? -1 : 1)));
            }
            ctx.putImageData(img, 0, 0);
          }
        }
      } catch(e){}
      return origToDataURL.apply(this, arguments);
    };
    const origGetImageData = CanvasRenderingContext2D.prototype.getImageData;
    CanvasRenderingContext2D.prototype.getImageData = function() {
      const data = origGetImageData.apply(this, arguments);
      try {
        for (let i = 0; i < data.data.length; i += 4 * 100) {
          data.data[i] = Math.max(0, Math.min(255, data.data[i] + (rng() < 0.5 ? -1 : 1)));
        }
      } catch(e){}
      return data;
    };
  } catch(e){}

  // 11) AudioContext 噪声
  try {
    const origGetChannelData = AudioBuffer.prototype.getChannelData;
    AudioBuffer.prototype.getChannelData = function() {
      const data = origGetChannelData.apply(this, arguments);
      try {
        const start = Math.floor(data.length * 0.9);
        for (let i = start; i < data.length; i += 100) {
          data[i] += (Math.random() - 0.5) * 1e-7;
        }
      } catch(e){}
      return data;
    };
  } catch(e){}

  // 12) (已删)cdc_ 清理段 —— 那是 Selenium/ChromeDriver 的注入痕迹,Playwright 不注入 cdc_,
  //     给错框架擦屁股属无效代码且占注入面(反检测清单 #2)。Playwright 的 __pwInitScripts/
  //     __playwright__binding__ 全局泄漏 add_init_script 删不净(注入晚于检测读取),根治走 Patchright。

  // 13) Notification.permission = 'default'
  try {
    if (typeof Notification !== 'undefined') {
      Object.defineProperty(Notification, 'permission', { get: function(){ return 'default'; }, configurable: true });
    }
  } catch(e){}

  // 14) navigator.getBattery 补全(仅缺失时)
  try {
    if (!('getBattery' in navigator)) {
      const battery = {
        charging: true, chargingTime: 0, dischargingTime: Infinity, level: 1.0,
        onchargingchange: null, onchargingtimechange: null,
        ondischargingtimechange: null, onlevelchange: null,
        addEventListener: function(){}, removeEventListener: function(){},
        dispatchEvent: function(){ return true; },
      };
      Object.defineProperty(navigator, 'getBattery', {
        value: function(){ return Promise.resolve(battery); },
        configurable: true, writable: true,
      });
    }
  } catch(e){}

  // ── Playwright 专属硬化(Go parity 之外;完整缺口清单见 docs/pybrowser-anti-detection.md)──
  // P0-a) navigator.language 单数对齐(豆包/DeepSeek 在境外代理 IP 下据它渲染语言;只改 languages 复数会漏)
  try { Object.defineProperty(navigator, 'language', { get: () => %%LANGUAGE_SINGULAR%%, configurable: true }); } catch(e){}

  // P0-b) document.hasFocus 恒 true:缓解"强制 visibilityState=visible 却 hasFocus=false"的互搏
  //       (反检测清单 #24;根治=headful+Xvfb,见 docs)。
  try { document.hasFocus = function(){ return true; }; } catch(e){}

  // P0-c) 窗口/屏幕几何整组,从 inner 计算保证 screen >= avail >= outer >= inner 自洽(反检测清单 #11)。
  //       headless 下 outerWidth/Height 常为 0(经典 tell);screen 缺省可能 < 窗口(不可能态)。
  try {
    const iw = window.innerWidth, ih = window.innerHeight;
    const ow = iw, oh = ih + 88;                       // 外框 = inner + 标签栏/工具栏
    const sw = Math.max(screen.width || 0, ow);        // 显示器 >= 窗口
    const sh = Math.max(screen.height || 0, oh + 40);  // +任务栏
    Object.defineProperty(window, 'outerWidth',  { get: () => ow, configurable: true });
    Object.defineProperty(window, 'outerHeight', { get: () => oh, configurable: true });
    const sv = { width: sw, height: sh, availWidth: sw, availHeight: sh - 40, colorDepth: 24, pixelDepth: 24 };
    for (const k in sv) { try { Object.defineProperty(screen, k, { get: () => sv[k], configurable: true }); } catch(e){} }
  } catch(e){}

  // TODO(渐进,见 docs/pybrowser-anti-detection.md §2):
  //   #28 Worker/iframe 旁路(CDP Target.setAutoAttach 注同款脚本)— 最大结构性盲区,P0
  //   #15/#16 enumerateDevices / speechSynthesis.getVoices 注入
  //   #12 DPR/matchMedia/orientation 整档自洽
  //   #19 Function.prototype.toString 守卫(JS 天花板,根治走 Patchright)
})();
"""


# ── Worker 作用域脚本(反检测 #28;经 CDP setAutoAttach 注入 worker target,待真机验证)──
# Worker 无 document/window/screen;只 spoof navigator 标量 + OffscreenCanvas WebGL。
# userAgent 不在此 spoof —— CDP Emulation.setUserAgentOverride 通常已传播到 worker,避免与对齐 UA 不一致。
_WORKER_OVERRIDE_TEMPLATE = r"""
(() => {
  try { Object.defineProperty(navigator, 'hardwareConcurrency', { get: () => %%HW%%, configurable: true }); } catch(e){}
  try { Object.defineProperty(navigator, 'deviceMemory',        { get: () => %%DEVICE_MEMORY%%, configurable: true }); } catch(e){}
  try { Object.defineProperty(navigator, 'platform',  { get: () => %%PLATFORM%%, configurable: true }); } catch(e){}
  try { Object.defineProperty(navigator, 'languages', { get: () => %%LANGUAGES%%, configurable: true }); } catch(e){}
  try { Object.defineProperty(navigator, 'language',  { get: () => %%LANGUAGE_SINGULAR%%, configurable: true }); } catch(e){}
  // OffscreenCanvas WebGL vendor/renderer 与主线程一致(否则 worker 读到 SwiftShader 真值即穿)。
  try {
    if (typeof WebGLRenderingContext !== 'undefined') {
      const _gp = WebGLRenderingContext.prototype.getParameter;
      WebGLRenderingContext.prototype.getParameter = function (p) {
        if (p === 37445) return %%WEBGL_VENDOR%%;
        if (p === 37446) return %%WEBGL_RENDERER%%;
        return _gp.call(this, p);
      };
    }
    if (typeof WebGL2RenderingContext !== 'undefined') {
      const _gp2 = WebGL2RenderingContext.prototype.getParameter;
      WebGL2RenderingContext.prototype.getParameter = function (p) {
        if (p === 37445) return %%WEBGL_VENDOR%%;
        if (p === 37446) return %%WEBGL_RENDERER%%;
        return _gp2.call(this, p);
      };
    }
  } catch(e){}
})();
"""


# ── 给测评(metric/prober)预留:StealthScript 变体(navigator.language 单数 + toString 守卫)──
# 阶段4 读 prober/common.go StealthScript 后在此补;当前 selfmedia override_js 已含 language 单数。
