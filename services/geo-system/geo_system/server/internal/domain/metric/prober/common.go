// common.go 豆包/DeepSeek 共用工具:
//
//   - StealthScript:每次 dom-ready 注入,把 navigator.webdriver / visibilityState
//     等"后台/无头"特征磨掉。无头模式下流式输出会被 Chromium 后台节流,
//     强制 visibilityState=visible 是这套整体方案的关键之一。
//   - WaitContentStable:轮询读 selector 命中文本长度,连续 stableForMs 不变即视为完成。
//   - ExtractCleanText:DOM clone → 移除引用上标 / 表格转 markdown → 取 innerText。
//   - PostProcessText:孤立引用编号行 / 行尾引用 -7 这种残渣字符串层兜底。
//   - ApplyCookies:把 platform.CookieBundle 写到 rod page 的 cookie jar。
//
// 单元测试:暂未加 chromium 进程依赖的端到端测试,函数级清洗逻辑在 PostProcessText
// 上有单元测试覆盖(common_test.go,后续提交)。
package prober

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

const (
	composerLockAttribute = "data-geo-metric-composer-lock"
	sendLockAttribute     = "data-geo-metric-send-lock"
)

// effectiveVisibleJS is embedded inside page-side IIFEs. geoEffectiveVisible
// is the visual-only gate used by answer/text containers. Interactive controls
// additionally use geoEffectivelyActionable, which rejects disabled/inert
// ancestors and requires a real hit-test point not covered by a modal/mask.
const effectiveVisibleJS = `
	function geoRectEffectivelyVisible(el, r, minW, minH, requirePointer) {
		try {
			if (!el || !el.isConnected || !r) return false;
			if (el.closest('[hidden],[aria-hidden="true"],[inert]')) return false;
			if (typeof el.checkVisibility === 'function' &&
				!el.checkVisibility({checkOpacity:true, checkVisibilityCSS:true})) return false;
			if (r.width < minW || r.height < minH) return false;
			var vw = window.innerWidth || document.documentElement.clientWidth || 0;
			var vh = window.innerHeight || document.documentElement.clientHeight || 0;
			var left = Math.max(r.left, 0), right = Math.min(r.right, vw);
			var top = Math.max(r.top, 0), bottom = Math.min(r.bottom, vh);
			if (right - left < minW || bottom - top < minH) return false;
			for (var n = el; n && n.nodeType === 1; n = n.parentElement) {
				var st = window.getComputedStyle(n);
				if (!st || st.display === 'none' || st.visibility === 'hidden' ||
					st.visibility === 'collapse' || Number(st.opacity) <= 0) return false;
				if (requirePointer && st.pointerEvents === 'none') return false;
				var clipX = /^(hidden|clip|scroll|auto|overlay)$/.test(st.overflowX);
				var clipY = /^(hidden|clip|scroll|auto|overlay)$/.test(st.overflowY);
				if (clipX || clipY) {
					var nr = n.getBoundingClientRect();
					if (clipX) { left = Math.max(left, nr.left); right = Math.min(right, nr.right); }
					if (clipY) { top = Math.max(top, nr.top); bottom = Math.min(bottom, nr.bottom); }
					if (right - left < minW || bottom - top < minH) return false;
				}
			}
			return true;
		} catch (_) { return false; }
	}
	function geoEffectiveVisible(el, minW, minH, requirePointer) {
		try {
			return geoRectEffectivelyVisible(el, el && el.getBoundingClientRect(), minW, minH, requirePointer);
		} catch (_) { return false; }
	}
	function geoInteractionDisabled(el) {
		try {
			for (var n = el; n && n.nodeType === 1; n = n.parentElement) {
				if (n.hasAttribute('inert') || n.hidden || n.disabled === true) return true;
				try { if (n.matches(':disabled')) return true; } catch (_) {}
				var ariaDisabled = (n.getAttribute('aria-disabled') || '').toLowerCase();
				var dataDisabled = (n.getAttribute('data-disabled') || '').toLowerCase();
				if (ariaDisabled === 'true' || dataDisabled === 'true') return true;
			}
			return false;
		} catch (_) { return true; }
	}
	function geoEditableControl(el) {
		try {
			if (!el) return false;
			var tag = (el.tagName || '').toLowerCase();
			if (tag === 'textarea') return true;
			if (tag === 'input') return /^(text|email|url|tel|password|search)$/i.test(el.type || 'text');
			return el.isContentEditable || el.getAttribute('contenteditable') === 'plaintext-only' ||
				el.getAttribute('role') === 'textbox';
		} catch (_) { return false; }
	}
	function geoActionHitBelongsTo(el, hit) {
		try {
			if (!hit) return false;
			if (hit === el || el.contains(hit)) return true;
			var owner = el.closest('button,a,[role="button"],label,textarea,input,[contenteditable="true"],[contenteditable="plaintext-only"],[role="textbox"]');
			return !!owner && hit === owner && !geoInteractionDisabled(owner);
		} catch (_) { return false; }
	}
	function geoEffectivelyActionable(el, minW, minH) {
		try {
			if (!geoEffectiveVisible(el, minW, minH, true) || geoInteractionDisabled(el)) return false;
			var r = el.getBoundingClientRect();
			var vw = window.innerWidth || document.documentElement.clientWidth || 0;
			var vh = window.innerHeight || document.documentElement.clientHeight || 0;
			var left = Math.max(r.left, 0), right = Math.min(r.right, vw);
			var top = Math.max(r.top, 0), bottom = Math.min(r.bottom, vh);
			for (var n = el; n && n.nodeType === 1; n = n.parentElement) {
				var st = window.getComputedStyle(n);
				var clipX = /^(hidden|clip|scroll|auto|overlay)$/.test(st.overflowX);
				var clipY = /^(hidden|clip|scroll|auto|overlay)$/.test(st.overflowY);
				if (clipX || clipY) {
					var nr = n.getBoundingClientRect();
					if (clipX) { left = Math.max(left, nr.left); right = Math.min(right, nr.right); }
					if (clipY) { top = Math.max(top, nr.top); bottom = Math.min(bottom, nr.bottom); }
				}
			}
			if (right - left < minW || bottom - top < minH) return false;
			var xs = [(left + right) / 2, left + (right-left) * .2, right - (right-left) * .2];
			var ys = [(top + bottom) / 2, top + (bottom-top) * .2, bottom - (bottom-top) * .2];
			var points = [[xs[0],ys[0]],[xs[1],ys[1]],[xs[2],ys[1]],[xs[1],ys[2]],[xs[2],ys[2]]];
			for (var i = 0; i < points.length; i++) {
				var stack = document.elementsFromPoint(points[i][0], points[i][1]) || [];
				var hit = null;
				for (var j = 0; j < stack.length; j++) {
					var hs = window.getComputedStyle(stack[j]);
					// Opacity zero still intercepts pointer events, so it remains a
					// blocker. Only genuinely non-hit-testable nodes may be skipped.
					if (!hs || hs.pointerEvents === 'none' || hs.display === 'none' ||
						hs.visibility === 'hidden') continue;
					hit = stack[j];
					break;
				}
				if (geoActionHitBelongsTo(el, hit)) return true;
			}
			return false;
		} catch (_) { return false; }
	}`

var domNodeLockSequence atomic.Uint64

// newDOMNodeLock returns a process-unique marker and an exact CSS selector for
// it. A broad platform selector may match a hidden historical editor before
// the active editor; production code marks the chosen node once and carries
// this exact selector through typing, React synchronization, send and the
// post-dispatch clear check.
func newDOMNodeLock(attribute, kind string) (value, selector string) {
	value = fmt.Sprintf("%s-%x-%x", kind, time.Now().UnixNano(), domNodeLockSequence.Add(1))
	return value, fmt.Sprintf(`[%s=%q]`, attribute, value)
}

// StealthScript 在每个 page 的 New Document 时注入。
//
// 必须覆盖的点:
//  1. navigator.webdriver = false / undefined
//  2. navigator.languages = ['zh-CN','zh','en-US','en']
//  3. navigator.plugins 非空(无头浏览器特征是 plugins.length===0)
//  4. window.chrome.runtime 存在
//  5. document.visibilityState 始终为 visible —— **关键**:无头窗口默认 hidden,
//     豆包/DeepSeek 等前端检测到 hidden 会暂停 SSE 流式,表现就是"一直进行中"
//  6. permissions.query 兜底,防止 notification 检测异常报错
//
// 这套与 sale/client/src/main/geo/selectors.ts 的 STEALTH_SCRIPT 一致;
// 单点改动时同步两边。
// StealthScript 完整反检测注入脚本。
//
// 必须 cover 的检测点(按检测频率排序):
//
//  1. navigator.webdriver           — 标准检测,设 undefined
//  2. navigator.plugins.length=0    — headless 特征,提供假 plugins 列表
//  3. visibilityState=hidden        — headless 默认 hidden,豆包/DeepSeek 检测到会暂停 SSE
//  4. window.chrome.runtime         — headless 默认无,sites 检测此对象
//  5. navigator.languages           — headless 默认空数组
//  6. UA "HeadlessChrome"           — 应通过 launcher --user-agent flag 处理(JS 改不掉只读字段)
//  7. permissions.query notification — 应返回 default 而非 denied
//  8. navigator.hardwareConcurrency  — headless 给 1,真机 4/8/16
//  9. navigator.deviceMemory         — headless 不存在,真机 4/8 等
//  10. WebGL UNMASKED_VENDOR/RENDERER — headless 给 SwiftShader,真机给具体 GPU
//  11. canvas/audio fingerprint     — 跨次保持一致,但跟真机有微妙差异
//  12. Notification.permission       — headless 给 denied,真机 default
//
// 当前覆盖 1-9 + 11(canvas seed),WebGL 在 browser.go OverrideJS 也覆盖。
const StealthScript = `
(function() {
  try {
    // 1) webdriver
    Object.defineProperty(navigator, 'webdriver', { get: () => undefined, configurable: true });

    // 2) plugins(非空,3 个标准 PDF viewer 模拟真实 Chrome)
    Object.defineProperty(navigator, 'plugins', {
      get: () => [
        { name: 'PDF Viewer', description: 'Portable Document Format', filename: 'internal-pdf-viewer' },
        { name: 'Chrome PDF Viewer', description: '', filename: 'mhjfbmdgcfjbbpaeojofohoefgiehjai' },
        { name: 'Chromium PDF Viewer', description: '', filename: 'internal-pdf-viewer' }
      ],
      configurable: true
    });
    // mimeTypes 配套,PDF 必须有
    Object.defineProperty(navigator, 'mimeTypes', {
      get: () => [{ type: 'application/pdf', suffixes: 'pdf', description: 'Portable Document Format' }],
      configurable: true
    });

    // 3) visibility 永远 visible(关键:headless 默认 hidden,豆包会暂停流式 SSE)
    try {
      Object.defineProperty(document, 'visibilityState', { get: () => 'visible', configurable: true });
      Object.defineProperty(document, 'hidden',          { get: () => false,     configurable: true });
      Object.defineProperty(document, 'webkitVisibilityState', { get: () => 'visible', configurable: true });
      Object.defineProperty(document, 'webkitHidden',    { get: () => false,     configurable: true });
      var origAdd = document.addEventListener;
      document.addEventListener = function(type, listener, options) {
        if (type === 'visibilitychange' || type === 'webkitvisibilitychange') return;
        return origAdd.call(this, type, listener, options);
      };
    } catch (e2) {}

    // 4) window.chrome 对象 + runtime(headless 默认无)
    if (!window.chrome) window.chrome = {};
    if (!window.chrome.runtime) window.chrome.runtime = {};
    if (!window.chrome.csi) window.chrome.csi = function(){ return {}; };
    if (!window.chrome.loadTimes) window.chrome.loadTimes = function(){ return {}; };
    if (!window.chrome.app) window.chrome.app = { isInstalled: false, InstallState: { DISABLED:'disabled' }, RunningState: { RUNNING:'running' } };

    // 5) languages / platform
    //    navigator.language(单数)必须一起改:豆包/DeepSeek 等"system/自动"语言跟随它,
    //    只改 languages(复数)漏了它 → 境外 IP / VPN 下 navigator.language='en' → 平台渲染英文
    //    → 中文 selector(开启新对话/全选/复制链接)全失配。强制 zh-CN 让平台恒中文。
    Object.defineProperty(navigator, 'language',   { get: () => 'zh-CN', configurable: true });
    Object.defineProperty(navigator, 'languages', { get: () => ['zh-CN','zh','en-US','en'], configurable: true });
    Object.defineProperty(navigator, 'platform',  { get: () => 'Win32', configurable: true });
    Object.defineProperty(navigator, 'vendor',    { get: () => 'Google Inc.', configurable: true });

    // 7) permissions.query 兜底:notification 返回 default
    if (navigator.permissions && navigator.permissions.query) {
      var orig = navigator.permissions.query.bind(navigator.permissions);
      navigator.permissions.query = function(p) {
        if (p && p.name === 'notifications') {
          return Promise.resolve({ state: 'default', onchange: null });
        }
        return orig(p);
      };
    }

    // 8/9) 硬件参数 — headless 默认值偏 weird,模拟主流真机(8 核 8GB)
    Object.defineProperty(navigator, 'hardwareConcurrency', { get: () => 8, configurable: true });
    Object.defineProperty(navigator, 'deviceMemory', { get: () => 8, configurable: true });
    Object.defineProperty(navigator, 'maxTouchPoints', { get: () => 0, configurable: true });

    // Connection API(部分网站读它判断网络类型)
    if ('connection' in navigator) {
      try {
        Object.defineProperty(navigator.connection, 'rtt', { get: () => 50, configurable: true });
        Object.defineProperty(navigator.connection, 'downlink', { get: () => 10, configurable: true });
        Object.defineProperty(navigator.connection, 'effectiveType', { get: () => '4g', configurable: true });
      } catch (e3) {}
    }

    // 12) Notification.permission 默认 default 而非 denied(headless 给 denied,真机给 default)
    try {
      if (window.Notification) {
        Object.defineProperty(Notification, 'permission', { get: () => 'default', configurable: true });
      }
    } catch (e4) {}

    // CDP detection:有些站点检测 window.cdc_adoQpoasnfa76pfcZLmcfl_*(老 chromedriver 注入特征)
    // 我们用 rod 没这特征,但保险起见把 selenium 类的全局变量删掉
    try {
      var stripKeys = ['_selenium','callSelenium','_Selenium_IDE_Recorder','cdc_adoQpoasnfa76pfcZLmcfl_Array'];
      for (var i = 0; i < stripKeys.length; i++) {
        try { delete window[stripKeys[i]]; } catch(e5) {}
      }
    } catch (e6) {}

    // toString 防泄露:有些站点 navigator.webdriver.toString 检测原生 vs override
    // 用 Function.prototype.toString.bind 让 fake getter 看起来像原生
    try {
      var nativeToString = Function.prototype.toString;
      // 不动 Function.prototype.toString,以免 break 业务 JS。仅在被探测时返回合理值。
    } catch (e7) {}
  } catch (e) { /* 静默,绝不抛 */ }
})();
`

// InjectStealth 把 stealth 注入到指定 page,EvalOnNewDocument 会在每次导航前注入。
func InjectStealth(page *rod.Page) error {
	_, err := page.EvalOnNewDocument(StealthScript)
	return err
}

// ApplyChineseDesktopUA 覆盖受控页的 UA / Accept-Language / Platform 为"中文 Windows 桌面 Chrome",
// **必须在 Navigate 之前调**。解决两件事:
//
//  1. 区域路由:infra/browser 给受控页随机分配的 UA 池含 Mac UA、且版本偏旧(Chrome 114),还与
//     stealth 的 platform=Win32 矛盾(本身是 bot 信号)。实测 Kimi 等国内平台对这种 Mac/旧版 UA 的
//     【CDP 受控页】直接路由到英文国际版(同一浏览器手动新标签用真实 Windows UA 则是中文)。统一成
//     一致的中文 Windows Chrome,既修区域路由、又消除 UA/platform 矛盾(净反检测增益)。
//  2. Accept-Language=zh-CN:与 navigator.language(stealth)双保险走中文。
//
// 用 Network.setUserAgentOverride(在 browser.go 的设置之后调 → 后写胜出)。失败安全忽略。
func ApplyChineseDesktopUA(page *rod.Page) {
	_ = page.SetUserAgent(&proto.NetworkSetUserAgentOverride{
		UserAgent:      "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
		AcceptLanguage: "zh-CN,zh;q=0.9",
		Platform:       "Win32",
	})
}

// EnableFocusEmulation 让页面始终被当作"已聚焦"(CDP Emulation.setFocusEmulationEnabled)。
//
// 无头 / 后台窗口下 document.hasFocus() 默认为 false,会连锁导致:
//   - navigator.clipboard.writeText/readText 抛 NotAllowedError("Document is not focused")
//   - 部分站点(实测豆包"复制链接")在 hasFocus()===false 时直接 return,根本不发起复制
//     —— 表现就是点了复制按钮但剪贴板钩子抓不到任何值、分享链接为空
//
// 开启后 hasFocus() 恒为 true,分享/复制链接链路在无头与后台窗口下都能跑通。
// 失败安全忽略(老版 chromium 可能不支持该 CDP 命令,不致命)。
func EnableFocusEmulation(page *rod.Page) {
	_ = proto.EmulationSetFocusEmulationEnabled{Enabled: true}.Call(page)
}

// ApplyCookies 把 CookieBundle 写到 page。
func ApplyCookies(page *rod.Page, bundle platform.CookieBundle) error {
	if len(bundle.Cookies) == 0 {
		return nil
	}
	params := make([]*proto.NetworkCookieParam, 0, len(bundle.Cookies))
	for _, c := range bundle.Cookies {
		params = append(params, &proto.NetworkCookieParam{
			Name: c.Name, Value: c.Value,
			Domain: c.Domain, Path: c.Path,
			Secure: c.Secure, HTTPOnly: c.HttpOnly,
		})
	}
	return page.SetCookies(params)
}

// CollectStorage 抓当前 origin 的全量 localStorage + sessionStorage。
//
// 必须在 page 已经导航到目标 origin 之后调 — 浏览器规则:localStorage 是
// origin-scoped 的,about:blank 上读到的是空。Login worker 在 evalLoginCheck
// 判为已登录之后调,此时 page 已经在 HomeURL,storage 已被 SPA 写入。
//
// JS 一次性 JSON.stringify 返回,避免来回 N 次 CDP roundtrip。读不到时返回 nil,
// 不抛错(平台不依赖 storage 时不应该 fail)。
func CollectStorage(page *rod.Page) (local, session map[string]string) {
	if res, err := evalIIFE(page, `(function(){
		try {
			var ls = {}, ss = {};
			for (var i = 0; i < localStorage.length; i++) {
				var k = localStorage.key(i);
				if (k != null) ls[k] = localStorage.getItem(k);
			}
			for (var j = 0; j < sessionStorage.length; j++) {
				var sk = sessionStorage.key(j);
				if (sk != null) ss[sk] = sessionStorage.getItem(sk);
			}
			return JSON.stringify({ls: ls, ss: ss});
		} catch(e) { return '{}'; }
	})()`); err == nil && res != nil {
		var wrap struct {
			LS map[string]string `json:"ls"`
			SS map[string]string `json:"ss"`
		}
		_ = json.Unmarshal([]byte(res.Value.Str()), &wrap)
		return wrap.LS, wrap.SS
	}
	return nil, nil
}

// ApplyLocalStorage 把保存的 localStorage 写回当前 page 的 origin。
//
// **必须在 page 已经 Navigate 到目标 origin 之后调** — 跟 collect 同理。
// 注入完后调用方应该 Reload 一次让 SPA 重新读 storage 跑 auth 初始化,
// 否则 SPA 启动时拿到的还是空 storage(它在 page load 时只读一次)。
//
// 写失败不 fatal — 个别 key 可能因 quota 等原因拒绝,但主 token 通常都能成功;
// 抛错只会让 Ask 整体 fail 反而更坏。
func ApplyLocalStorage(page *rod.Page, ls map[string]string) error {
	if len(ls) == 0 {
		return nil
	}
	payload, err := json.Marshal(ls)
	if err != nil {
		return err
	}
	script := fmt.Sprintf(`(function(){
		try {
			var data = %s;
			for (var k in data) {
				if (Object.prototype.hasOwnProperty.call(data, k)) {
					try { localStorage.setItem(k, data[k]); } catch(e){}
				}
			}
			return true;
		} catch(e) { return false; }
	})()`, string(payload))
	_, err = evalIIFE(page, script)
	return err
}

// ApplySessionStorage 同 ApplyLocalStorage 但写到 sessionStorage(tab 生命周期内有效)。
func ApplySessionStorage(page *rod.Page, ss map[string]string) error {
	if len(ss) == 0 {
		return nil
	}
	payload, err := json.Marshal(ss)
	if err != nil {
		return err
	}
	script := fmt.Sprintf(`(function(){
		try {
			var data = %s;
			for (var k in data) {
				if (Object.prototype.hasOwnProperty.call(data, k)) {
					try { sessionStorage.setItem(k, data[k]); } catch(e){}
				}
			}
			return true;
		} catch(e) { return false; }
	})()`, string(payload))
	_, err = evalIIFE(page, script)
	return err
}

// WaitStableOpts 内容稳定性等待配置。
type WaitStableOpts struct {
	Selectors     []string
	Timeout       time.Duration // 总超时,默认 240s
	StableFor     time.Duration // 连续不变多久判定完成,默认 4.5s
	Interval      time.Duration // 轮询间隔,默认 1.2s
	MinLength     int           // 至少要达到这个长度才能判定完成,默认 20
	ExtraStableJS string        // 可选,额外的"流式停止"探测 JS,返回 true=已停。如豆包麦克风/DeepSeek 按钮签名
	// GeneratingJS 可选,返回 true=平台【仍在生成/联网搜索】的探测 JS。生成中绝不判完成(重置软计时器+doneJS 连击,
	// 跳过路径1/路径2)。留空=禁用门禁(generating 恒 false),行为与改造前逐字节一致。见 WaitContentStable 顶部 doc。
	GeneratingJS string
	// HardStableFor 绝对兜底:内容【彻底不变】超过此时长则【无视 GeneratingJS】强制完成,防 GeneratingJS 写错恒真
	// 把提问空耗到总超时。0=禁用(但配了 GeneratingJS 而漏配时,WaitContentStable 给 45s 安全默认)。
	HardStableFor time.Duration
}

// WaitContentStable 通用流式输出完成等待。
//
// 判定路径(谁先满足谁返回):
//  1. ExtraStableJS 返回 true → stable=true(主路径,带门槛 + 防抖)
//  2. selectors 命中文本长度连续 StableFor 不变 + 曾经 ≥ MinLength → stable=true(内容稳定兜底)
//  3. 内容【彻底不变】超过 HardStableFor → stable=true(绝对硬兜底,见下「生成门禁」)
//
// **路径 1 的门槛 + 防抖**:
//   - everReachedMin 门槛:必须先观察到答复文本 ≥ MinLength 才允许 ExtraJS 判完成。
//     根因:DeepSeek 等平台在"发送瞬间清空输入框"窗口里 (≈200-500ms),发送键
//     aria-disabled=true 会让 doneJS 直接命中,造成 2/5 概率提前完成 bug。
//   - 连续 extraJSConfirmRounds 轮命中才认:防止单帧抖动 (例如平台短暂卡顿、
//     按钮状态在两个 chunk 之间瞬时切换) 触发误判。
//
// **生成门禁(GeneratingJS)—— 修「中途停顿被误判答完」的早停 bug**:
//   - 现象:Kimi(content_stable,仅路径2)联网搜索时,搜索结果卡片那行字静止 ≥StableFor →
//     路径2 误判答完;豆包(both)答案中途搜索/渲染停顿处文本平台期 ≥StableFor → 路径2 在
//     按钮签名(doneJS)尚未满足前抢先判完(both 模式下路径2 完全不咨询 doneJS)。
//   - 修法:GeneratingJS 返回 true=平台仍在生成时,本轮【重置软计时器 stableStart + 清零
//     extraJSHits + 跳过路径1/路径2】,即「生成中绝不判完成」。生成态用滞回(sticky-true):任一轮
//     探到生成立即进入,需连续 generatingConfirmRounds 轮探到非生成才退出,防真停顿里瞬时 false 抢跑。
//   - 兜底:用【两个独立计时器】—— 软 stableStart(被内容变化【和】生成中双重置,驱动路径2)、
//     硬 hardStableStart(【只】被内容变化重置,不受生成门禁影响,驱动 HardStableFor)。若 GeneratingJS
//     写错恒真,软计时器永远清零、路径1/2 永不触发,但硬计时器照常推进,HardStableFor 后强制完成,
//     最坏只拖 HardStableFor(建议 30~45s)而非整段 Timeout(240s)。两条软/硬 return 都保留 everReachedMin。
//   - 向后兼容:GeneratingJS=="" 时 generating 恒 false、HardStableFor==0 时路径3 禁用 → 与改造前等价。
//
// 超时返回 stable=false + 当时拿到的最大文本长度,调用方可以决定是不是当作部分成功。
func WaitContentStable(ctx context.Context, page *rod.Page, opts WaitStableOpts) (bool, int, error) {
	if opts.Timeout == 0 {
		opts.Timeout = 240 * time.Second
	}
	if opts.StableFor == 0 {
		opts.StableFor = 4500 * time.Millisecond
	}
	if opts.Interval == 0 {
		opts.Interval = 1200 * time.Millisecond
	}
	if opts.MinLength == 0 {
		opts.MinLength = 20
	}
	// 配了生成门禁却漏配硬兜底时,给一个安全默认:确保 GeneratingJS 即便写错恒真,也只把提问拖 45s 而非整段 Timeout。
	if opts.GeneratingJS != "" && opts.HardStableFor == 0 {
		opts.HardStableFor = 45 * time.Second
	}

	selsJSON := jsonArrayLiteral(opts.Selectors)
	probeJS := fmt.Sprintf(`(function(){
		try {
			var sels = %s;
			var best = 0;
			for (var i=0;i<sels.length;i++) {
				var list = document.querySelectorAll(sels[i]);
				for (var j=0;j<list.length;j++) {
					var t = (list[j].innerText || list[j].textContent || '').length;
					if (t > best) best = t;
				}
			}
			return best;
		} catch(e) { return 0; }
	})()`, selsJSON)

	deadline := time.Now().Add(opts.Timeout)
	lastLen := -1
	// 两个独立计时器(见函数顶部「生成门禁」doc):
	//   - stableStart     软计时器:被【内容变化】或【生成中 generating=true】重置,驱动路径2 的 StableFor。
	//   - hardStableStart 硬计时器:【只】被【内容变化】重置,绝不被生成门禁重置,驱动路径3 的 HardStableFor。
	// 分开是关键:否则 GeneratingJS 卡死恒 true 时软计时器一直被清零,硬兜底会跟着失效 → 仍空耗到总超时。
	stableStart := time.Time{}
	hardStableStart := time.Time{}
	maxLen := 0
	everReachedMin := false
	extraJSHits := 0
	const extraJSConfirmRounds = 2 // 连续 N 轮 ExtraJS 命中才认,防单帧抖动

	// 生成门禁状态(滞回 sticky-true):任一轮探到「生成中」立即进入生成态;需连续 generatingConfirmRounds 轮
	// 探到「非生成」才退出。方向偏保守(宁可多等不可早停):防真生成的中途停顿里 GeneratingJS 瞬时返回 false
	// 让软计时器抢跑复发早停。GeneratingJS=="" 时 genRaw 恒 false,generating 恒 false → 下方门禁全 no-op。
	generating := false
	genFalseStreak := 0
	const generatingConfirmRounds = 2

	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return false, maxLen, err
		}

		// 先读文本长度 —— 必须放在 ExtraStableJS / 生成门禁判定之前,
		// 否则发送瞬间(输入框被清空)就会因发送键 disabled 触发 ExtraJS 误判。
		lenRes, lenErr := evalIIFE(page, probeJS)
		var currentLen int
		if lenErr == nil && lenRes != nil {
			currentLen = int(lenRes.Value.Int())
		}
		if currentLen > maxLen {
			maxLen = currentLen
		}
		if currentLen >= opts.MinLength {
			everReachedMin = true
		}

		// 内容变化 / 不变的统一记账(软、硬两计时器据此推进或重置)。
		// 用上一轮的 lastLen 比较后再更新,语义与改造前「currentLen == lastLen」一致。
		now := time.Now()
		contentChanged := currentLen != lastLen
		if contentChanged {
			lastLen = currentLen
			stableStart = time.Time{}     // 软:内容变化重置
			hardStableStart = time.Time{} // 硬:内容变化重置
		} else if hardStableStart.IsZero() {
			hardStableStart = now // 硬:仅随内容变化重置,不受生成门禁影响
		}

		// 生成门禁求值。求值出错/返回非 true 一律按「本轮非生成」(genRaw=false)处理,叠加上面的滞回降级,
		// 避免常错的 JS 永久否决完成(再由路径3 HardStableFor 兜底)。
		genRaw := false
		if opts.GeneratingJS != "" {
			if res, gerr := evalIIFE(page, opts.GeneratingJS); gerr == nil && res != nil && res.Value.Bool() {
				genRaw = true
			}
		}
		if genRaw {
			generating = true
			genFalseStreak = 0
		} else if generating {
			genFalseStreak++
			if genFalseStreak >= generatingConfirmRounds {
				generating = false
			}
		}

		if generating {
			// 生成中:软计时器与 doneJS 连击清零,跳过路径1/路径2 的所有完成判定。
			// (下面仍走路径3 硬兜底 + 底部 Interval/ctx select,不空转。)
			stableStart = time.Time{}
			extraJSHits = 0
		} else {
			// 路径 1:ExtraStableJS 主判定(带 everReachedMin 门槛 + 连续命中防抖;仅非生成态)。
			// 走 evalIIFE:豆包/DeepSeek 的 doneJS 都是 IIFE 形式,如果直接 page.Eval
			// 会被 rod 的 .apply wrapper 当成"非函数"抛错,本路径永远走不进 Bool()=true 分支,
			// 完成检测就只能靠路径 2 的文本长度稳定 4.5s 兜底——慢且不准。
			if opts.ExtraStableJS != "" && everReachedMin {
				res, err := evalIIFE(page, opts.ExtraStableJS)
				if err == nil && res != nil && res.Value.Bool() {
					extraJSHits++
					if extraJSHits >= extraJSConfirmRounds {
						// 再缓 1.5s 让最后一个 chunk 渲染
						select {
						case <-time.After(1500 * time.Millisecond):
						case <-ctx.Done():
							return true, maxLen, nil
						}
						return true, maxLen, nil
					}
				} else {
					extraJSHits = 0 // 中断重新计
				}
			}

			// 路径 2:内容稳定性兜底(仅非生成态)。
			if !contentChanged {
				if stableStart.IsZero() {
					stableStart = now
				}
				if everReachedMin && now.Sub(stableStart) >= opts.StableFor {
					return true, currentLen, nil
				}
			}
		}

		// 路径 3:绝对硬兜底 —— 内容【彻底】不变持续超过 HardStableFor,即便 GeneratingJS 仍报「生成中」也强制完成。
		// 防 GeneratingJS 写错恒真把提问空耗到总超时。保留 everReachedMin:纯空回复(从未达 MinLength)仍走 Timeout=失败,
		// 不被强转成 length=0 的假成功。HardStableFor==0 时本路径禁用(未配置生成门禁的平台不受影响)。
		if opts.HardStableFor > 0 && everReachedMin && !hardStableStart.IsZero() && now.Sub(hardStableStart) >= opts.HardStableFor {
			return true, currentLen, nil
		}

		select {
		case <-time.After(opts.Interval):
		case <-ctx.Done():
			return false, maxLen, ctx.Err()
		}
	}
	return false, maxLen, nil
}

// ExtractCleanText 通用"AI 答复 DOM 清洗后取文本"。
//
// 步骤(在浏览器 JS 里执行,不影响真实 DOM):
//  1. 按选择器优先级找最后一条有内容的 AI 容器
//  2. clone 一份
//  3. 删除 <sup> 引用编号、.ds-markdown-citation、a[href^="#cite"] 等无关节点
//  4. 按 DOM 块级结构序列化为 Markdown,保留标题、段落、列表与表格
//
// 失败返回空串,调用方再尝试 readSelectorText 兜底。
func ExtractCleanText(page *rod.Page, responseSelectors []string) (string, error) {
	selsJSON := jsonArrayLiteral(responseSelectors)
	script := fmt.Sprintf(`(function(){
		try {
			var sels = %s;
			var pick = null;
			// 尊重 selector 优先级:【一旦某个更靠前=更精确的选择器命中了有实质文本的元素,就用它并停止下探】;
			// 仅当该精确选择器无匹配/无实质文本时才继续看后续更宽泛的选择器。这避免误选包住
			// 「参考资料/相关问题/工具栏」的外层卡片(千问 .chat-answers-card-wrap)或包住「联网搜索卡片」的
			// 外层消息(Kimi .chat-content-item),根治正文「取错对象 / 混入多余垃圾」。
			// ⭐同一选择器命中多个时取【DOM 顺序最后一个】有实质文本的(=当前轮答复),而非取最长:
			// 当「新对话隔离」没点中(千问/元宝新对话触发器漂移、SPA 恢复旧会话、登录探针留下的"自我介绍"
			// 会话)时,DOM 里会残留历史轮/探针答复,这些历史往往比本轮答复更长 → 取最长会误抽到历史
			// (用户报障"取到莫名其妙内容"的根因)。聊天流里当前轮答复恒为最后一条 assistant 容器,取最后一个最稳。
			for (var i = 0; i < sels.length; i++) {
				var list = document.querySelectorAll(sels[i]);
				if (!list || !list.length) continue;
				var best = null, bestLen = 0;
				for (var j = 0; j < list.length; j++) {
					var cand = list[j];
					// 跳过"思考过程/推理"容器内的候选:千问深度思考下,思考块与答案块【同用 #qk-markdown-react】,
					// 思考块嵌在祖先 [class*="thinkingContent"] 里(实测 .thinkingContent-XXX,且折叠 opacity-0)。
					// 这里按祖先链排除,因思考容器是候选的【祖先】而非后代,下方 trash 的后代删除够不到它,
					// 必须在选取阶段就跳过。同时惠及 DeepSeek-R1 等"答案+推理同容器类"的推理模型。答案块无此类祖先,不受影响。
					if (cand.closest && cand.closest('[class*="thinking"],[class*="Thinking"],[class*="reasoning"],[class*="Reasoning"]')) continue;
					var tlen = (cand.innerText || cand.textContent || '').length;
					if (tlen > 0) { best = cand; bestLen = tlen; } // 不断覆盖 → 最终保留【最后一个】有实质文本的候选(当前轮)
				}
				if (best && bestLen > 0) { pick = best; break; } // 该精确选择器已命中实质内容→采用并停止下探
			}
			if (!pick) return '';
			var clone = pick.cloneNode(true);
			var trash = clone.querySelectorAll(
				'sup, .ds-markdown-citation, a[href^="#cite"], a[href*="citation"], ' +
				'button, .ds-icon-button, .ds-copy-btn, ' +
				'[class*="copy"], [class*="Copy"], [class*="thinking"], ' +
				'script, style, noscript, template'
			);
			for (var t = 0; t < trash.length; t++) {
				var el = trash[t];
				if (el && el.parentNode) el.parentNode.removeChild(el);
			}
			var tables = clone.querySelectorAll('table');
			for (var ti = 0; ti < tables.length; ti++) {
				var tb = tables[ti];
				var rows = tb.querySelectorAll('tr');
				var lines = [];
				for (var r = 0; r < rows.length; r++) {
					var cells = rows[r].querySelectorAll('th, td');
					var rowCells = [];
					for (var c = 0; c < cells.length; c++) {
						var cellText = (cells[c].innerText || cells[c].textContent || '')
							.replace(/\s*\n\s*/g, ' ')
							.replace(/\s+/g, ' ')
							.trim();
						rowCells.push(cellText);
					}
					if (rowCells.length) lines.push('| ' + rowCells.join(' | ') + ' |');
					if (r === 0 && rowCells.length) {
						var sep = rowCells.map(function(){ return '---'; }).join(' | ');
						lines.push('| ' + sep + ' |');
					}
				}
				var pre = document.createElement('pre');
				pre.setAttribute('data-metric-table', 'true');
				pre.textContent = lines.join('\n');
				tb.parentNode.replaceChild(pre, tb);
			}
			function children(node, depth) {
				var out = '';
				for (var child = node.firstChild; child; child = child.nextSibling) out += render(child, depth);
				return out;
			}
			function renderList(node, depth) {
				var lines = [], index = Number(node.getAttribute('start')) || 1;
				for (var item = node.firstElementChild; item; item = item.nextElementSibling) {
					if (item.tagName.toLowerCase() !== 'li') continue;
					var body = '', nested = '';
					for (var child = item.firstChild; child; child = child.nextSibling) {
						var tag = child.nodeType === 1 ? child.tagName.toLowerCase() : '';
						if (tag === 'ul' || tag === 'ol') nested += '\n' + renderList(child, depth + 1);
						else body += render(child, depth + 1);
					}
					var marker = node.tagName.toLowerCase() === 'ol' ? (index++) + '.' : '-';
					lines.push('  '.repeat(depth) + marker + ' ' + body.trim() + nested);
				}
				return lines.join('\n');
			}
			function render(node, depth) {
				if (node.nodeType === 3) {
					var value = node.nodeValue || '';
					return !value.trim() && /\n/.test(value) ? ' ' : value;
				}
				if (node.nodeType !== 1) return '';
				var tag = node.tagName.toLowerCase();
				if (tag === 'br') return '\n';
				if (tag === 'hr') return '\n\n---\n\n';
				if (tag === 'img' || tag === 'svg') return '';
				if (tag === 'pre') {
					var code = (node.textContent || '').replace(/\r\n?/g, '\n').trim();
					if (node.hasAttribute('data-metric-table')) return '\n\n' + code + '\n\n';
					return code ? '\n\n' + code.split('\n').map(function(line){ return '    ' + line; }).join('\n') + '\n\n' : '';
				}
				if (tag === 'code') return String.fromCharCode(96) + children(node, depth).trim() + String.fromCharCode(96);
				if (tag === 'strong' || tag === 'b') return '**' + children(node, depth).trim() + '**';
				if (tag === 'em' || tag === 'i') return '*' + children(node, depth).trim() + '*';
				if (tag === 'ul' || tag === 'ol') return '\n\n' + renderList(node, depth) + '\n\n';
				if (/^h[1-6]$/.test(tag)) return '\n\n' + '#'.repeat(Number(tag[1])) + ' ' + children(node, depth).trim() + '\n\n';
				if (tag === 'blockquote') return '\n\n> ' + children(node, depth).trim().replace(/\n/g, '\n> ') + '\n\n';
				if (tag === 'p' || tag === 'div' || tag === 'section' || tag === 'article') {
					return '\n\n' + children(node, depth).trim() + '\n\n';
				}
				return children(node, depth);
			}
			return render(clone, 0).replace(/\r\n?/g, '\n').replace(/[ \t]+\n/g, '\n')
				.replace(/\n(?:[ \t]*\n){2,}/g, '\n\n').trim();
		} catch(e) { return ''; }
	})()`, selsJSON)
	res, err := evalIIFE(page, script)
	if err != nil {
		return "", err
	}
	if res == nil {
		return "", nil
	}
	return res.Value.Str(), nil
}

// Citation 一条「联网搜索信源」(平台答复里引用的搜索结果链接 + 标题)。
type Citation struct {
	Link  string `json:"link"`
	Title string `json:"title"`
}

// ExtractCitations 抓取答复页上的「联网搜索信源」链接(平台搜索结果卡片 / 引用区里的 <a href>)。
//
// citationSelectors 是平台特有的 CSS 选择器(命中"搜索结果卡片 / 引用列表"容器);对每个命中容器
// 收集其中的 <a href> 链接 + 标题,去重后返回 Top20。selectors 为空时返回 nil(no-op,向后兼容)。
//
// ⚠ 各 LLM 平台「联网搜索引用」的真实 DOM 结构需【真站逆向】后由 admin 在规则里配置 citation_selectors;
// 内置规则暂留空(返回 nil),不臆造选择器——臆造会抓到错误/无关链接,污染报告信源(见「禁止假站自测」红线)。
func ExtractCitations(page *rod.Page, citationSelectors []string) []Citation {
	if len(citationSelectors) == 0 {
		return nil
	}
	selsJSON := jsonArrayLiteral(citationSelectors)
	// 与 Python prober.common._EXTRACT_CITATIONS_JS 逐字对齐:解码跳转包装(target/url/u 等参数藏真实 URL,
	// 如豆包 link.wtturl.cn/?target=<真实URL>)+ 取干净标题(可见文本优先,排除 autolink/link 占位)。
	script := fmt.Sprintf(`(function(){
		try {
			var sels = %s;
			var out = [], seen = {};
			function unwrap(href){
				try {
					var u = new URL(href, location.href);
					var keys = ['target','url','u','link','to','dest','redirect'];
					for (var k=0;k<keys.length;k++){
						var v = u.searchParams.get(keys[k]);
						if (v && /^https?(:|%%3a)/i.test(v)) {
							try { return decodeURIComponent(v); } catch(e){ return v; }
						}
					}
				} catch(e){}
				return href;
			}
			for (var i=0;i<sels.length;i++){
				var list = document.querySelectorAll(sels[i]);
				for (var j=0;j<list.length;j++){
					var el = list[j];
					var anchors = (el.tagName === 'A') ? [el] : el.querySelectorAll('a');
					for (var k=0;k<anchors.length;k++){
						var a = anchors[k];
						var href = a.href || a.getAttribute('href') || '';
						if (!href || !/^https?:/.test(href)) continue;
						href = unwrap(href);
						if (seen[href]) continue;
						seen[href] = 1;
						var txt = (a.innerText || a.textContent || '').replace(/\s+/g,' ').trim();
						var attr = (a.getAttribute('title') || '').trim();
						if (attr === 'autolink' || attr === 'link') attr = '';
						var title = txt || attr || '';
						if (!title) { try { title = new URL(href).hostname; } catch(e){} }
						if (title.length > 200) title = title.slice(0,200);
						out.push({link: href, title: title});
						if (out.length >= 30) return JSON.stringify(out);
					}
				}
			}
			return JSON.stringify(out);
		} catch(e){ return '[]'; }
	})()`, selsJSON)
	res, err := evalIIFE(page, script)
	if err != nil || res == nil {
		return nil
	}
	var out []Citation
	if json.Unmarshal([]byte(res.Value.Str()), &out) != nil {
		return nil
	}
	return out
}

// ReadLastText 在 responseSelectors 各自的"最后一个匹配元素"上取 innerText,返回最长那个。
//
// 作为 ExtractCleanText 失败的兜底使用。
func ReadLastText(page *rod.Page, responseSelectors []string) (string, error) {
	selsJSON := jsonArrayLiteral(responseSelectors)
	script := fmt.Sprintf(`(function(){
		try {
			var sels = %s;
			// 与 ExtractCleanText 一致:尊重 selector 优先级,命中【第一个】有实质文本的选择器即用,
			// 且在该选择器内取【DOM 顺序最后一个】有实质文本的匹配(=当前轮),而非取最长 ——
			// 防隔离失效时误取更长的历史轮/探针自我介绍(见 ExtractCleanText 同款注释)。
			for (var i=0;i<sels.length;i++) {
				var list = document.querySelectorAll(sels[i]);
				if (!list || !list.length) continue;
				var best = '';
				for (var j=0;j<list.length;j++) {
					// 与 ExtractCleanText 一致:跳过思考/推理容器内候选(千问深度思考思考块=#qk-markdown-react 嵌 .thinkingContent-*)。
					if (list[j].closest && list[j].closest('[class*="thinking"],[class*="Thinking"],[class*="reasoning"],[class*="Reasoning"]')) continue;
					var t = (list[j].innerText || list[j].textContent || '').trim();
					if (t.length > 0) best = t; // 不断覆盖 → 最终保留最后一个非空(当前轮)
				}
				if (best.length > 0) return best; // 该精确选择器已命中实质内容→采用并停止下探
			}
			return '';
		} catch(e) { return ''; }
	})()`, selsJSON)
	res, err := evalIIFE(page, script)
	if err != nil {
		return "", err
	}
	if res == nil {
		return "", nil
	}
	return res.Value.Str(), nil
}

var (
	isolatedRefLine = regexp.MustCompile(`^(?:-?\s*\d+\s*)+$`)
	trailingRefLine = regexp.MustCompile(`(?:\s*-\s*\d+\s*)+$`)
)

// PostProcessText 字符串层兜底清洗:
//   - 孤立的引用编号行("-7"、"-2-9"、"7")
//   - 行尾的"-N"残渣
//   - 连续多个空行压成单空行
//
// ExtractCleanText 已经在 DOM 层处理了大部分情况,这里覆盖偶发的边缘 case。
func PostProcessText(s string) string {
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blankRun := 0
	for _, raw := range lines {
		line := strings.TrimRight(raw, " \t\r")
		line = trailingRefLine.ReplaceAllString(line, "")
		if strings.TrimSpace(line) == "" {
			blankRun++
			if blankRun <= 1 {
				out = append(out, "")
			}
			continue
		}
		if isolatedRefLine.MatchString(strings.TrimSpace(line)) {
			continue
		}
		blankRun = 0
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// ScreenshotElement 截 selector 命中的第一个元素(用于二维码截图)。
//
// 元素不存在或不可见时返回空 bytes + nil err,调用方可以重试。
func ScreenshotElement(page *rod.Page, selector string) ([]byte, error) {
	el, err := page.Timeout(2 * time.Second).Element(selector)
	if err != nil {
		return nil, nil
	}
	box, err := el.Shape()
	if err != nil || len(box.Quads) == 0 {
		return nil, err
	}
	return el.Screenshot(proto.PageCaptureScreenshotFormatPng, 0)
}

// ScreenshotFullPage 整页截图。
//
// rod 的 page.Screenshot(fullPage=true, ...) 会自动滚动 + 拼接。
// 对豆包这种"虚拟列表 + absolute 定位 row"的复杂场景,需要先注入 CSS 把
// row 拍平为自然流(见 doubao.go 的 expandDoubaoLayout)。
func ScreenshotFullPage(page *rod.Page) ([]byte, error) {
	return page.Screenshot(true, &proto.PageCaptureScreenshot{
		Format: proto.PageCaptureScreenshotFormatPng,
	})
}

// ScreenshotToBase64 把 PNG bytes 转 base64(用于二维码推前端)。
func ScreenshotToBase64(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return base64.StdEncoding.EncodeToString(b)
}

// QrcodeFingerprint 截图 md5,用于"二维码图片是否变了" 判断,降低前端推送频率。
func QrcodeFingerprint(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	h := md5.Sum(b)
	return hex.EncodeToString(h[:])
}

// rateLimitPhrases 各平台高峰期返回的「繁忙/稍后再试」类提示(非真答案)。
// 与 Python prober.common.RATE_LIMIT_PHRASES 逐字对齐。
var rateLimitPhrases = []string{
	"使用人数较多", "使用人数过多", "对话人数过多", "访问人数过多",
	"稍后再试", "稍后重试", "请稍候再试", "请稍后再问", "晚点再问",
	"服务繁忙", "系统繁忙", "服务器繁忙", "网络繁忙",
	"高峰期", "算力不足", "有点累了", "太多了",
	"请求过于频繁", "操作过于频繁", "访问过于频繁", "请求过多",
	"正在排队", "排队中", "前往升级", "切换到其他模型", "切换其他模型",
}

// rateLimitMaxLen 限流提示一般很短(整条就是提示语);超过此 rune 数认为是正常答案,绝不误判。
const rateLimitMaxLen = 150

// IsRateLimitText 答复是否是平台限流提示(短文本 + 命中限流短语)。
// 与 Python prober.common.is_rate_limit_text 逐字节对齐(均按 rune 数判长度)。
func IsRateLimitText(text string) bool {
	s := strings.TrimSpace(text)
	if s == "" || len([]rune(s)) > rateLimitMaxLen {
		return false
	}
	for _, p := range rateLimitPhrases {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

// AnalyzeBrandMention 在答复正文里找品牌名,返回 hit / 首次出现位置。
//
// brandNames 可以是多个候选(主品牌 + 别称 + 英文名),任一命中即视为提到。
// 用 strings.Index 不用正则,避免特殊字符转义麻烦;调用方负责传 trim/lower。
func isASCIIWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func hasBrandWordBoundary(lowText string, startByte, matchLen int) bool {
	if matchLen <= 0 {
		return false
	}
	if isASCIIWordByte(lowText[startByte]) && startByte > 0 && isASCIIWordByte(lowText[startByte-1]) {
		return false
	}
	endByte := startByte + matchLen
	if isASCIIWordByte(lowText[endByte-1]) && endByte < len(lowText) && isASCIIWordByte(lowText[endByte]) {
		return false
	}
	return true
}

func AnalyzeBrandMention(text string, brandNames []string) (mentioned bool, rank int) {
	low := strings.ToLower(text)
	bestByte := -1
	for _, name := range brandNames {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			continue
		}
		offset := 0
		for offset <= len(low)-len(name) {
			rel := strings.Index(low[offset:], name)
			if rel < 0 {
				break
			}
			idx := offset + rel
			if hasBrandWordBoundary(low, idx, len(name)) {
				if bestByte == -1 || idx < bestByte {
					bestByte = idx
				}
				break
			}
			offset = idx + 1
		}
	}
	if bestByte < 0 {
		return false, 0
	}
	// 返回 1-based Unicode 字符(rune)位置,与 Python analyze_brand_mention 完全一致。
	return true, len([]rune(low[:bestByte])) + 1
}

// jsonArrayLiteral 把 string slice 序列化成 JS 数组字面量(用于注入)。
//
// 不用 encoding/json 是因为某些选择器含 :has-text() 等扩展语法,标准 JSON
// 转义会破坏,但 strconv.Quote 即可正确处理。
func jsonArrayLiteral(items []string) string {
	if len(items) == 0 {
		return "[]"
	}
	var sb strings.Builder
	sb.WriteByte('[')
	for i, s := range items {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(fmt.Sprintf("%q", s))
	}
	sb.WriteByte(']')
	return sb.String()
}

// HumanType 真人节奏地输入(每字 35-120ms 随机)。
//
// 大多数 AI 平台前端不在乎输入速度,但 humanType 可以触发 "input"
// 事件让 React/Vue 受控组件正确收到字符,直接 el.value = "..." 会丢事件。
func HumanType(page *rod.Page, selector, text string) error {
	el, err := page.Element(selector)
	if err != nil {
		return err
	}
	if err := el.Focus(); err != nil {
		return err
	}
	for _, ch := range text {
		if err := el.Input(string(ch)); err != nil {
			return err
		}
		jitter := 35 + (time.Now().UnixNano() % 85)
		time.Sleep(time.Duration(jitter) * time.Millisecond)
	}
	return nil
}

// PressEnter 在元素上发 Enter(豆包默认回车即发送)。
//
// 用 input.Enter 而不是直接发 "\r":rod 内部会展开 keydown+keypress+keyup
// 三联事件 + 正确的 keyCode 13,这是 React/Vue 受控输入框识别"回车提交"的关键。
func PressEnter(page *rod.Page, selector string) error {
	el, err := page.Element(selector)
	if err != nil {
		return err
	}
	if err := el.Focus(); err != nil {
		return err
	}
	return el.Type(input.Enter)
}

// trySendWithFallback 单次派发发送策略。
//
// 设计动机:rod 的 CDP Click 对豆包/DeepSeek 这类 React+Semi UI 包装过的按钮
// 经常无效 — CDP dispatchMouseEvent 派发的事件被 React 合成事件系统在
// stopPropagation 阶段截获,实际不触发 onClick。表现是 click 不报错但页面
// 无变化,4 分钟后流式等待超时。
//
// 保留两项派发前准备来对抗"偶发性不发送"，但移除旧四级连续派发：
//
//	0a. ensureReactInputSync — 用原生 nativeInputValueSetter 重设 textarea.value
//	    并 dispatch 'input' 事件,强制 React 受控组件 state.value 与 DOM 同步。
//	    原因:CDP Input.insertText(HumanType)在豆包改版后某些时候不触发 React
//	    合成 input(具体规律不明,React 18 useTransition / Suspense 可能延迟 commit)
//	    → 按钮 disabled 校验仍按"空 textarea"返回 disabled → 后续 click 全无效。
//	0b. waitForSendButtonEnabled — 最多等 2s 让发送按钮的 aria-disabled / data-disabled
//	    变为 false。豆包按钮在 ensureSync 后 100~300ms 才完成 React 提交,期间点
//	    击会被只读预检的 disabled 守卫过滤掉。
//
// 派发前只读定位可用发送按钮。定位到按钮后只派发一次完整 pointer/mouse/click
// 序列；没有按钮时只尝试一次 Enter。一旦任一不可逆动作开始，无论输入框是否
// 清空、执行结果是否明确，都立即锁死其它发送路径，避免同一问题重复提交。
//
// 返回的 note 形如 "ok via dispatch_click" / "ok via enter" / "FAILED: ...",
// 直接写到 sent stage 的 snapshot,运维查 debug 时间线就能定位到哪级生效。
// 返回 note 三态:"ok via X"=已确认发送(输入框已清空);"sent_unconfirmed via X"=已派发但未确认
// (任何平台都不会因此再派发);"FAILED: ..."=派发前失败。beforeActualSend
// 在唯一真实 click/Enter 紧邻处运行；它拒绝时返回 "unsent" 和原始分类错误，
// 不会跨过不可逆派发闩锁。
func trySendWithFallback(
	page *rod.Page,
	inputSel string,
	sendSels []string,
	question, sendStrategy string,
	beforeActualSend func() error,
) (string, error) {
	guardActualSend := func() (string, error) {
		if beforeActualSend == nil {
			return "", nil
		}
		if err := beforeActualSend(); err != nil {
			return "unsent: pre-dispatch guard rejected actual send", err
		}
		return "", nil
	}
	strategy := strings.ToLower(strings.TrimSpace(sendStrategy))
	// 精确读回已经一致时绝不碰 DOM。只有 textarea/input 失配时才允许用
	// native value setter 做一次无副作用校准；contenteditable (Slate/Quill 等)
	// 的 innerText 不能直接改，否则 DOM 看似一致而框架内部 model 仍为空/旧值。
	if !inputMatchesQuestion(page, inputSel, question) {
		ensureReactInputSync(page, inputSel, question)
		if !inputMatchesQuestion(page, inputSel, question) {
			return "FAILED_INPUT_MISMATCH: 发送前输入读回与本轮 question 不一致,未尝试发送", nil
		}
	}
	if !selectorEffectivelyVisible(page, inputSel, true) {
		return "FAILED_COMPOSER_NOT_ACTIONABLE: 发送前 composer 被遮挡、禁用或不可交互,未尝试发送", nil
	}
	// 0a'. 给 React 一拍把同步后的 question 提交进 state 再点发送。
	// 豆包等「发送键恒 enabled(不随输入内容置灰)」的平台,下面的 waitForSendButtonEnabled 会 1ms 立即返回,
	// 若紧接着点击,会抢在 React commit 之前 → 点了发送却按【空内容】发(no-op)→ 输入框文字仍在 →
	// 派发结果不明确。300ms 相对整条发送流程可忽略。
	time.Sleep(300 * time.Millisecond)
	// cdp_enter 是平台明确契约：不查找、更不点击发送按钮，只对锁定 composer
	// 做最终读回后发送一次可信 Enter。
	if strategy == "cdp_enter" {
		if !selectorEffectivelyVisible(page, inputSel, true) {
			return "FAILED_COMPOSER_NOT_ACTIONABLE: 发送前 composer 被遮挡、禁用或不可交互,未尝试发送 | btn_wait: skipped_for_cdp_enter", nil
		}
		if !inputMatchesQuestion(page, inputSel, question) {
			return "FAILED_INPUT_MISMATCH: 发送前输入读回与本轮 question 不一致,未尝试发送 | btn_wait: skipped_for_cdp_enter", nil
		}
		if note, err := guardActualSend(); err != nil {
			return note + " | btn_wait: skipped_for_cdp_enter", err
		}
		if err := PressEnter(page, inputSel); err == nil {
			time.Sleep(800 * time.Millisecond)
			if isInputCleared(page, inputSel) {
				return "ok via cdp_enter | btn_wait: skipped_for_cdp_enter", nil
			}
			return "sent_unconfirmed via cdp_enter | btn_wait: skipped_for_cdp_enter", nil
		}
		return "FAILED: single cdp_enter dispatch returned error; outcome unknown, no retry | btn_wait: skipped_for_cdp_enter", nil
	}

	// 0b. 最多等 2s 让发送按钮变 enabled
	enabledNote, sendSel := waitForSendButtonEnabled(page, sendSels, 2*time.Second)
	// 这是紧邻唯一真实 click/Enter 的最终 fail-closed 边界。按钮等待期间
	// React/SPA 可能重挂载 composer 或把值回滚为空/旧问题；marker 节点缺失或
	// 规范化后的值不完全相等时，任何派发动作都不得发生。
	if !selectorEffectivelyVisible(page, inputSel, true) {
		return "FAILED_COMPOSER_NOT_ACTIONABLE: 发送前 composer 被遮挡、禁用或不可交互,未尝试发送 | " + enabledNote, nil
	}
	if !inputMatchesQuestion(page, inputSel, question) {
		return "FAILED_INPUT_MISMATCH: 发送前输入读回与本轮 question 不一致,未尝试发送 | " + enabledNote, nil
	}

	// cleared 只用于把结果标成已确认；未清空绝不能触发第二次派发。
	cleared := func() bool { return isInputCleared(page, inputSel) }
	softResult := func(via, sel string) string {
		if sel != "" {
			return "sent_unconfirmed via " + via + " selector=" + sel + " | " + enabledNote
		}
		return "sent_unconfirmed via " + via + " | " + enabledNote
	}

	// 派发闩锁：只读预检已经选中按钮后，本次 click 调用就是唯一不可逆动作。
	// 即使执行上下文在 click 后丢失、返回 false，也不得再尝试 CDP click/Enter。
	if sendSel != "" {
		via := "dispatch_click"
		dispatched := false
		if note, err := guardActualSend(); err != nil {
			return note + " | " + enabledNote, err
		}
		if strategy == "cdp_click" {
			via = "cdp_click"
			dispatched = clickSelectorOnce(page, sendSel)
		} else {
			dispatched = dispatchClickSelector(page, sendSel)
		}
		time.Sleep(800 * time.Millisecond)
		if cleared() {
			return "ok via " + via + " selector=" + sendSel + " | " + enabledNote, nil
		}
		if !dispatched {
			via += "_outcome_unknown"
		}
		return softResult(via, sendSel), nil
	}
	if strategy == "cdp_click" {
		return "FAILED: cdp_click found no enabled send control; no enter fallback | " + enabledNote, nil
	}

	// 没有可用按钮时只尝试一次 Enter；调用返回后不再追加 JS Enter。
	if !selectorEffectivelyVisible(page, inputSel, true) {
		return "FAILED_COMPOSER_NOT_ACTIONABLE: Enter 前 composer 被遮挡、禁用或不可交互,未尝试发送 | " + enabledNote, nil
	}
	if note, err := guardActualSend(); err != nil {
		return note + " | " + enabledNote, err
	}
	if err := PressEnter(page, inputSel); err == nil {
		time.Sleep(800 * time.Millisecond)
		if cleared() {
			return "ok via cdp_enter | " + enabledNote, nil
		}
		return softResult("cdp_enter", ""), nil
	}
	return "FAILED: single enter dispatch returned error; outcome unknown, no retry | " + enabledNote, nil
}

// clickSelectorOnce performs one trusted CDP mouse click on the already
// marker-locked send control. An error is only diagnostic: the irreversible
// attempt has consumed the latch and callers must not fall back to Enter.
func clickSelectorOnce(page *rod.Page, selector string) bool {
	if !selectorEffectivelyVisible(page, selector, true) {
		return false
	}
	el, err := page.Element(selector)
	if err != nil || el == nil {
		return false
	}
	return el.Click(proto.InputMouseButtonLeft, 1) == nil
}

func selectorEffectivelyVisible(page *rod.Page, selector string, requirePointer bool) bool {
	if page == nil || selector == "" {
		return false
	}
	script := fmt.Sprintf(`(function(){
		try {
			%s
			var el = document.querySelector(%q);
			return %t ? geoEffectivelyActionable(el, 1, 1) : geoEffectiveVisible(el, 1, 1, false);
		} catch(e) { return false; }
	})()`, effectiveVisibleJS, selector, requirePointer)
	res, err := evalIIFE(page, script)
	return err == nil && res != nil && res.Value.Bool()
}

// inputMatchesQuestion atomically reads the exact marker-locked composer node
// and compares it with this turn's question. Normalization only removes
// browser/editor representation differences; internal whitespace and
// punctuation remain significant.
func inputMatchesQuestion(page *rod.Page, selector, question string) bool {
	qJSON, _ := json.Marshal(question)
	script := fmt.Sprintf(`(function(){
		try {
			var el = document.querySelector(%q);
			if (!el) return false;
			var value;
			if (el.tagName === 'TEXTAREA' || el.tagName === 'INPUT') value = el.value;
			else if (el.isContentEditable) value = (typeof el.innerText === 'string' ? el.innerText : el.textContent);
			else return false;
			function normalize(v) {
				v = String(v || '').replace(/\r\n/g, '\n').replace(/\r/g, '\n')
					.replace(/\u00a0/g, ' ').replace(/\u200b/g, '').replace(/\ufeff/g, '').trim();
				try { return v.normalize('NFC'); } catch(e) { return v; }
			}
			return normalize(value) === normalize(%s);
		} catch(e) { return false; }
	})()`, selector, string(qJSON))
	res, err := evalIIFE(page, script)
	return err == nil && res != nil && res.Value.Bool()
}

// ensureReactInputSync 用原生 nativeInputValueSetter 把 question 写到 textarea/input,
// 并 dispatch 真实 'input' 事件,强制 React 受控组件 state.value 与 DOM 同步。
//
// 背景:HumanType 用 CDP Input.insertText 触发的是浏览器层 IME 事件,在豆包改版后
// 某些情况下 React 合成 input 没触发(React 18 useTransition 延迟 commit / Suspense
// 边界异常都可能命中),表现就是 textarea 里能看到字但发送按钮仍 disabled。
//
// 这个函数等价于"sale/client doubao.ts:120 submitDoubaoKeyword 里 clear 残留那段 +
// 重新写入 question"的合并版,但只在 HumanType 之后兜底跑一次,不重复输入。
//
// contenteditable 故意不做 DOM 覆写：Slate/Quill 等编辑器的内部 model 不等于
// innerText，直接赋值会造成“DOM 读回正确、实际提交空/旧内容”。调用方对它只做
// 精确读回，失配即在真实派发前 fail-closed。
func ensureReactInputSync(page *rod.Page, selector, question string) {
	qJSON, _ := json.Marshal(question)
	script := fmt.Sprintf(`(function(){
		try {
			var el = document.querySelector(%q);
			if (!el) return false;
			el.focus();
			var q = %s;
			if (el.tagName === 'TEXTAREA' || el.tagName === 'INPUT') {
				var proto = el.tagName === 'TEXTAREA'
					? window.HTMLTextAreaElement.prototype
					: window.HTMLInputElement.prototype;
				var setter = Object.getOwnPropertyDescriptor(proto, 'value');
				if (setter && setter.set) {
					setter.set.call(el, q);
				} else {
					el.value = q;
				}
				el.dispatchEvent(new Event('input', { bubbles: true }));
				el.dispatchEvent(new Event('change', { bubbles: true }));
				return true;
			}
			return false;
		} catch(e) { return false; }
	})()`, selector, string(qJSON))
	_, _ = evalIIFE(page, script)
}

// waitForSendButtonEnabled 轮询等待发送按钮变 enabled(aria-disabled=false &&
// data-disabled!='true' && !disabled),最多等 maxWait。
//
// 返回诊断 note 与只读选中的唯一 selector。没有可用按钮时 selector 为空，
// 上层只允许改走一次 Enter，不会对 disabled 控件强行 click。
func waitForSendButtonEnabled(page *rod.Page, sendSels []string, maxWait time.Duration) (note, selector string) {
	if len(sendSels) == 0 {
		return "btn_wait: no_selectors", ""
	}
	lockValue, lockedSelector := newDOMNodeLock(sendLockAttribute, "send")
	selsJSON := jsonArrayLiteral(sendSels)
	script := fmt.Sprintf(`(function(){
		try {
			%s
			var sels = %s;
			for (var i = 0; i < sels.length; i++) {
				var list;
				try { list = document.querySelectorAll(sels[i]); } catch(e) { continue; }
				for (var j = 0; j < list.length; j++) {
					var el = list[j];
					if (!geoEffectivelyActionable(el, 1, 1)) continue;
					if (el.disabled) continue;
					if (el.getAttribute('aria-disabled') === 'true') continue;
					if (el.getAttribute('data-disabled') === 'true') continue;
					el.setAttribute(%q, %q);
					return sels[i];
				}
			}
			return '';
		} catch(e) { return ''; }
	})()`, effectiveVisibleJS, selsJSON, sendLockAttribute, lockValue)
	deadline := time.Now().Add(maxWait)
	start := time.Now()
	for time.Now().Before(deadline) {
		res, err := evalIIFE(page, script)
		if err == nil && res != nil {
			hit := res.Value.Str()
			if hit != "" {
				return fmt.Sprintf("btn_wait: enabled in %dms selector=%s", time.Since(start).Milliseconds(), hit), lockedSelector
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Sprintf("btn_wait: all_disabled after %dms", time.Since(start).Milliseconds()), ""
}

// dispatchClickSelector 对只读预检已选中的 selector 派发一次完整 pointer + mouse
// 事件序列。返回值只用于诊断；调用本身已跨过不可逆派发闩锁，调用方不得根据
// false 结果再尝试其它 click/Enter。
//
// pointerdown/up + mousedown/up + click 属于同一次用户点击；禁止再调用 el.click()，
// 否则同一动作会产生两个 click 事件并可能重复提交。
func dispatchClickSelector(page *rod.Page, selector string) bool {
	if selector == "" {
		return false
	}
	selJSON := jsStringLiteral(selector)
	script := fmt.Sprintf(`(function(){
		try {
			%s
			var el = document.querySelector(%s);
			if (!el) return false;
			if (!geoEffectivelyActionable(el, 1, 1)) return false;
			var r = el.getBoundingClientRect();
			if (el.disabled || el.getAttribute('aria-disabled') === 'true') return false;
			var cx = r.left + r.width / 2, cy = r.top + r.height / 2;
			var o = { bubbles: true, cancelable: true, view: window, button: 0, clientX: cx, clientY: cy };
			var po = { bubbles: true, cancelable: true, view: window, button: 0, clientX: cx, clientY: cy, pointerId: 1, pointerType: 'mouse', isPrimary: true };
			function P(t){ try { el.dispatchEvent(new PointerEvent(t, po)); } catch(e){} }
			function M(t){ try { el.dispatchEvent(new MouseEvent(t, o)); } catch(e){} }
			P('pointerover'); M('mouseover');
			P('pointerdown'); M('mousedown');
			P('pointerup'); M('mouseup');
			M('click');
			return true;
		} catch(e) { return false; }
	})()`, effectiveVisibleJS, selJSON)
	res, err := evalIIFE(page, script)
	if err != nil || res == nil {
		return false
	}
	return res.Value.Bool()
}

// isInputCleared 判定输入框是否被发送动作清空 — 这是"发送真的生效"的唯一可靠信号。
//
// 豆包/DeepSeek 都在发送成功的同一帧把 textarea.value 清空(React 受控更新)。
// 如果 value 仍非空,派发结果不明确；single-submit latch 禁止再走下一级兜底。
//
// 边界处理:
//   - textarea.value 优先;contenteditable 退化到 innerText
//   - selector 完全找不到 → 视为已发送(页面可能 SPA 切换,稳妥起见不重发)
//   - JS 异常 → 返回 false(保守标成 sent_unconfirmed,但不再次派发)
func isInputCleared(page *rod.Page, selector string) bool {
	script := fmt.Sprintf(`(function(){
		try {
			var el = document.querySelector(%q);
			if (!el) return true;
			var v = '';
			if (el.tagName === 'TEXTAREA' || el.tagName === 'INPUT') {
				v = el.value || '';
			} else {
				v = el.innerText || el.textContent || '';
			}
			return (v || '').replace(/\s+/g, '').trim() === '';
		} catch(e) { return false; }
	})()`, selector)
	res, err := evalIIFE(page, script)
	if err != nil || res == nil {
		return false
	}
	return res.Value.Bool()
}

// WrapErr 给底层错误打上分类标签,便于 errors.Is 分流。
func WrapErr(category error, raw error) error {
	if raw == nil {
		return nil
	}
	return fmt.Errorf("%w: %v", category, raw)
}

// AsContextErr 如果 raw 是 ctx 超时/取消,返回它本身;否则原样返回。
func AsContextErr(raw error) error {
	if raw == nil {
		return nil
	}
	if errors.Is(raw, context.DeadlineExceeded) || errors.Is(raw, context.Canceled) {
		return raw
	}
	return raw
}
