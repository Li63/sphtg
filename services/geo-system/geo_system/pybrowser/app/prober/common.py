"""平台共用工具 —— 逐字节移植自 Go metric/prober/common.go(+ rule_prober.go 的部分 helper)。

铁律:内嵌 JS 字符串【原样】搬过来用 page.evaluate 执行,admin 规则零改继续生效。
Playwright evaluate 语义:传入字符串若求值成函数会被自动调用一次,否则按表达式求值 ——
故 Go 里 `(function(){...})()` IIFE 与裸 `function(){...}` 两种写法在这里都能直接跑(等价 evalIIFE)。

与 Go 的不可避免差异(详见模块尾注):
  - UA/14 段指纹/Client Hints 由常驻池(IdentityContext)注入,这里【不再】重复注 UA
    (ApplyChineseDesktopUA 不移植),避免覆盖池里对齐好的 userAgentData。
  - StealthScript 仍按 EvalOnNewDocument 等价的 add_init_script 注入(visibilityState=visible
    是无头流式不被节流的命门,与指纹正交)。
  - go-rod 的 proto.*.Call → Playwright CDP session(context.new_cdp_session)。
"""

from __future__ import annotations

import asyncio
import base64
import ipaddress
import json
import re
import time
import unicodedata
from dataclasses import dataclass, field
from typing import Any
from urllib.parse import urlsplit

from ..logging import get_logger

_log = get_logger("prober.common")


# ── Stealth 注入 ────────────────────────────────────────────────────────────

# 与 Go StealthScript 逐字节一致(common.go)。无头默认 visibilityState=hidden 会让豆包/DeepSeek
# 暂停 SSE 流式,强制 visible 是整套方案命门。
STEALTH_SCRIPT = r"""
(function() {
  try {
    try { Object.defineProperty(Navigator.prototype, 'webdriver', { get: () => false, configurable: true }); } catch (e0) {}
    try {
      var fakePlugin = function(name, desc, filename) {
        var p = Object.create(Plugin.prototype);
        Object.defineProperties(p, {
          name:        { value: name },
          description: { value: desc },
          filename:    { value: filename },
          length:      { value: 1 }
        });
        return p;
      };
      var plugins = [
        fakePlugin('PDF Viewer', 'Portable Document Format', 'internal-pdf-viewer'),
        fakePlugin('Chrome PDF Viewer', '', 'mhjfbmdgcfjbbpaeojofohoefgiehjai'),
        fakePlugin('Chromium PDF Viewer', '', 'internal-pdf-viewer')
      ];
      var arr = Object.create(PluginArray.prototype);
      plugins.forEach(function(p, i) { arr[i] = p; arr[p.name] = p; });
      Object.defineProperty(arr, 'length', { value: plugins.length });
      Object.defineProperty(navigator, 'plugins', { get: () => arr, configurable: true });
    } catch (e1) {}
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
    if (!window.chrome) window.chrome = {};
    if (!window.chrome.runtime) window.chrome.runtime = {};
    if (!window.chrome.csi) window.chrome.csi = function(){ return {}; };
    if (!window.chrome.loadTimes) window.chrome.loadTimes = function(){ return {}; };
    if (!window.chrome.app) window.chrome.app = { isInstalled: false, InstallState: { DISABLED:'disabled' }, RunningState: { RUNNING:'running' } };
    if (navigator.permissions && navigator.permissions.query) {
      var orig = navigator.permissions.query.bind(navigator.permissions);
      navigator.permissions.query = function(p) {
        if (p && p.name === 'notifications') {
          return Promise.resolve({ state: 'default', onchange: null });
        }
        return orig(p);
      };
    }
    try {
      if (window.Notification) {
        Object.defineProperty(Notification, 'permission', { get: () => 'default', configurable: true });
      }
    } catch (e4) {}
  } catch (e) { /* 静默,绝不抛 */ }
})();
"""


async def inject_stealth(page) -> None:
    """仅对未经 IdentityContext 注入 14 段指纹脚本的裸 page 兜底注入。

    常驻池创建的 page 已在 context 层注入完整且与 Mac/Win UA 配对的 fingerprint.override_js()；
    若在此二次注入会覆盖 navigator.platform/languages/plugins/webdriver 并造成跨系统指纹穿帮。
    """
    if getattr(page, "_geo_fingerprint_injected", False):
        return
    try:
        await page.add_init_script(STEALTH_SCRIPT)
    except Exception as exc:  # noqa: BLE001
        _log.warning("inject_stealth 失败", extra={"fields": {"err": str(exc)}})


# ── CDP 会话(go-rod proto.*.Call 的等价物)────────────────────────────────

async def _cdp(page):
    """取/建本 page 的 CDP session(缓存在 page 上,避免泄漏多个 session)。"""
    sess = getattr(page, "_geo_cdp", None)
    if sess is None:
        sess = await page.context.new_cdp_session(page)
        try:
            page._geo_cdp = sess  # noqa: SLF001
        except Exception:  # noqa: BLE001
            pass
    return sess


async def enable_focus_emulation(page) -> None:
    """CDP Emulation.setFocusEmulationEnabled —— 让 document.hasFocus()=true。
    否则无头下剪贴板写/读被拒、豆包'复制链接'在 hasFocus()===false 时直接 return。失败安全忽略。"""
    try:
        cdp = await _cdp(page)
        await cdp.send("Emulation.setFocusEmulationEnabled", {"enabled": True})
    except Exception:  # noqa: BLE001
        pass


# ── page.evaluate 包装(对齐 evalIIFE)────────────────────────────────────

async def eval_js(page, script: str, default: Any = None, timeout: float = 30.0) -> Any:
    """跑一段 JS,返回结果;异常一律吞掉返回 default(对齐 Go `if err==nil && res!=nil`)。

    ★硬超时(默认 30s,对齐 browserkit.eval_script):Playwright page.evaluate 无内建超时,页面主线程
    被站点脚本卡死 / CDP stall 时会永挂。wait_content_stable 流式轮询循环里每个 evaluate 一旦永挂,
    240s deadline 形同虚设 → ask 永挂 → metric.py 的 finally:pool.release 永不执行 → LEASED context
    永久泄漏(对齐 netease picupload 挂死教训)。用 asyncio.wait_for 兜底,超时按失败返回 default,
    使轮询循环始终能推进到正常 deadline。"""
    try:
        return await asyncio.wait_for(page.evaluate(script), timeout=timeout)
    except Exception as exc:  # noqa: BLE001  含 asyncio.TimeoutError
        _log.debug("eval_js failed", extra={"fields": {"err": str(exc)}})
        return default


async def eval_bool(page, script: str) -> bool:
    return bool(await eval_js(page, script, default=False))


async def eval_bool_state(page, script: str) -> bool | None:
    """三态布尔探测；None 表示脚本异常/超时/上下文丢失，供严格完成门禁 fail-closed。"""
    missing = object()
    value = await eval_js(page, script, default=missing)
    if value is missing or value is None:
        return None
    return bool(value)


async def eval_int(page, script: str) -> int:
    v = await eval_js(page, script, default=0)
    try:
        return int(v)
    except (TypeError, ValueError):
        return 0


async def eval_str(page, script: str) -> str:
    v = await eval_js(page, script, default="")
    return v if isinstance(v, str) else ""


def _arr(items: list[str]) -> str:
    """对齐 Go jsonArrayLiteral:string slice → JS 数组字面量。"""
    if not items:
        return "[]"
    return json.dumps(items, ensure_ascii=False)


def _q(s: str) -> str:
    """对齐 Go %q / jsStringLiteral:Go 字符串 → 合法 JS 字符串字面量(含引号)。"""
    return json.dumps(s, ensure_ascii=False)


# ── localStorage / sessionStorage 注入 ──────────────────────────────────────

def _canonical_http_origin(value: str) -> str:
    try:
        parsed = urlsplit(value or "")
    except (TypeError, ValueError):
        return ""
    scheme = parsed.scheme.lower()
    if scheme not in {"http", "https"} or not parsed.hostname:
        return ""
    try:
        port = parsed.port
    except ValueError:
        return ""
    host = parsed.hostname
    try:
        if ":" in host:
            host = f"[{ipaddress.IPv6Address(host).compressed}]"
        else:
            host = host.encode("idna").decode("ascii").lower()
    except (UnicodeError, ValueError):
        return ""
    default_port = 80 if scheme == "http" else 443
    authority = host if port in (None, default_port) else f"{host}:{port}"
    return f"{scheme}://{authority}"


def _storage_for_target_origin(bundle, target_url: str) -> tuple[str, dict, dict]:
    """Select Bundle-v2 storage for target_url without crossing origins.

    Origin entries are authoritative.  The root maps remain a compatibility
    mirror for legacy bundles and only apply when primaryOrigin is empty or is
    the requested target origin.
    """
    target_origin = _canonical_http_origin(target_url)
    if not target_origin:
        return "", {}, {}

    selected = None
    for item in list(getattr(bundle, "origins", []) or []):
        if _canonical_http_origin(str(getattr(item, "origin", "") or "")) == target_origin:
            selected = item
            break

    local = dict(getattr(selected, "localStorage", {}) or {}) if selected else {}
    session = (
        dict(getattr(selected, "sessionStorage", {}) or {}) if selected else {}
    )
    primary = _canonical_http_origin(
        str(getattr(bundle, "primaryOrigin", "") or "")
    )
    if not primary or primary == target_origin:
        # The v2 origin entry wins; root mirror fills only missing legacy keys.
        for key, value in dict(getattr(bundle, "localStorage", {}) or {}).items():
            local.setdefault(key, value)
        for key, value in dict(
            getattr(bundle, "sessionStorage", {}) or {}
        ).items():
            session.setdefault(key, value)
    return target_origin, local, session


async def install_origin_storage_bootstrap(page, bundle, target_url: str) -> bool:
    """Restore target-origin storage at document start, before SPA auth guards.

    The origin check is inside the browser script, so a redirect to an SSO or
    login host never receives the chat application's tokens.  The page belongs
    to one credential-scoped context and is closed after Ask; keeping this
    guarded init script for that page also makes bounded SPA reloads reliable.
    """
    origin, local, session = _storage_for_target_origin(bundle, target_url)
    if not origin or (not local and not session):
        return False
    payload = json.dumps(
        {"origin": origin, "local": local, "session": session},
        ensure_ascii=True,
        separators=(",", ":"),
    )
    source = (
        "(() => { try { const data="
        + payload
        + "; if(location.origin!==data.origin)return;"
        " for(const [k,v] of Object.entries(data.local||{}))if(localStorage.getItem(k)===null)localStorage.setItem(k,v);"
        " for(const [k,v] of Object.entries(data.session||{}))if(sessionStorage.getItem(k)===null)sessionStorage.setItem(k,v);"
        " } catch (_) {} })();"
    )
    await page.add_init_script(source)
    return True


async def apply_local_storage(page, ls: dict) -> None:
    if not ls:
        return
    payload = json.dumps(ls, ensure_ascii=False)
    script = (
        "(function(){try{var data=__DATA__;for(var k in data){"
        "if(Object.prototype.hasOwnProperty.call(data,k)){try{localStorage.setItem(k,data[k]);}catch(e){}}}"
        "return true;}catch(e){return false;}})()"
    ).replace("__DATA__", payload)
    await eval_js(page, script)


async def apply_session_storage(page, ss: dict) -> None:
    if not ss:
        return
    payload = json.dumps(ss, ensure_ascii=False)
    script = (
        "(function(){try{var data=__DATA__;for(var k in data){"
        "if(Object.prototype.hasOwnProperty.call(data,k)){try{sessionStorage.setItem(k,data[k]);}catch(e){}}}"
        "return true;}catch(e){return false;}})()"
    ).replace("__DATA__", payload)
    await eval_js(page, script)


# ── 流式完成等待(WaitContentStable)────────────────────────────────────────

@dataclass
class WaitStableOpts:
    selectors: list[str] = field(default_factory=list)
    timeout: float = 0.0          # 秒;0 → 240
    stable_for: float = 0.0       # 秒;0 → 4.5
    interval: float = 0.0         # 秒;0 → 1.2
    min_length: int = 0           # 0 → 20
    extra_stable_js: str = ""
    generating_js: str = ""
    hard_stable_for: float = 0.0  # 秒
    # 一轮发送前的 DOM 基线。非空时只观察新增/发生变化的最后一个回答节点,
    # 避免第一轮的长答案在第二轮立即满足 min_length + stable_for。
    baseline: list[dict] = field(default_factory=list)
    require_new_content: bool = False
    # MutationObserver 轮次活动游标。记录发送后曾新增/变化的节点,即使最终内容恢复为基线值也不丢轮次归属。
    activity_token: str = ""
    activity_group: str = ""
    # 严格模式下，“生成中”信号未解除时禁止 hard-stable 兜底成功。
    require_generation_stopped: bool = False
    # wait_content_stable 成功时写入实际通过稳定判定的 DOM 节点 ID；最终正文
    # 抽取必须复用这些 ID，避免由一个完整容器证明稳定、却从更靠前的短片段 selector 取值。
    proven_candidate_ids: set[str] = field(default_factory=set)
    # 诊断专用：本轮稳定等待期间是否至少一次观察到 generating_js=true。
    # settle_generation=True 只代表收尾持续安静，不能单独证明生成曾启动。
    generation_seen: bool = False


_EXTRA_JS_CONFIRM_ROUNDS = 2
_GENERATING_CONFIRM_ROUNDS = 2


_CAPTURE_SELECTOR_STATE_JS = r"""(function(){
    try {
        var sels = __SELS__, out = [];
        var seq = Number(window.__geoRoundNodeSeq || 0);
        function nodeId(node) {
            var id = '';
            try { id = node.__geoRoundNodeId || ''; } catch(e) {}
            if (!id) {
                id = 'geo-round-' + (++seq);
                try {
                    Object.defineProperty(node, '__geoRoundNodeId', {
                        value:id, configurable:false, enumerable:false, writable:false
                    });
                } catch(e) {
                    try { node.__geoRoundNodeId = id; } catch(e2) { id = ''; }
                }
            }
            return String(id || '');
        }
        function normalizedText(node) {
            return (node.innerText || node.textContent || '').replace(/\s+/g, ' ').trim();
        }
        function links(node) {
            var values = [], anchors = node.tagName === 'A' ? [node] : node.querySelectorAll('a');
            for (var i=0;i<anchors.length;i++) {
                values.push(String(anchors[i].href || anchors[i].getAttribute('href') || ''));
            }
            values.sort();
            return values;
        }
        function hash(value) {
            // FNV-1a 32-bit:浏览器内压缩长回答,避免每次稳定轮询把整段历史正文传回 Python。
            var h = 2166136261;
            for (var i=0;i<value.length;i++) {
                h ^= value.charCodeAt(i);
                h = Math.imul(h, 16777619);
            }
            return (h >>> 0).toString(16);
        }
        for (var i=0;i<sels.length;i++) {
            var list = document.querySelectorAll(sels[i]), nodes = [], last = '';
            for (var j=0;j<list.length;j++) {
                var text = normalizedText(list[j]);
                var hrefs = links(list[j]);
                var thinking = !!(list[j].closest && list[j].closest(
                    '[class*="thinking"],[class*="Thinking"],[class*="reasoning"],[class*="Reasoning"]'
                ));
                nodes.push({
                    id:nodeId(list[j]),
                    fingerprint:hash(text + '\u001f' + hrefs.join('\u001e')),
                    length:(list[j].innerText || list[j].textContent || '').length,
                    eligible:!thinking
                });
                last = text;
            }
            out.push({count:list.length,last_text:last,nodes:nodes});
        }
        window.__geoRoundNodeSeq = seq;
        return JSON.stringify(out);
    } catch(e) { return '[]'; }
})()"""


async def capture_selector_state(page, selectors: list[str]) -> list[dict]:
    """抓取选择器节点的稳定 ID + 内容/链接指纹,供同页多轮边界判定。"""
    if not selectors:
        return []
    script = _CAPTURE_SELECTOR_STATE_JS.replace("__SELS__", _arr(selectors))
    raw = await eval_str(page, script)
    try:
        value = json.loads(raw)
    except (json.JSONDecodeError, TypeError):
        return []
    return value if isinstance(value, list) else []


async def capture_selector_baseline(page, selectors: list[str]) -> list[dict]:
    """记录本轮发送前的节点身份与内容指纹。保留旧函数名作为调用契约。"""
    return await capture_selector_state(page, selectors)


async def start_round_activity_tracker(page, groups: dict[str, list[str]]) -> str:
    """发送前启动 DOM 活动跟踪;按 selector 组持久记录本轮曾新增/变化的节点 ID。"""
    groups = {key: value for key, value in groups.items() if value}
    if not groups:
        return ""
    token = f"round-{time.time_ns()}"
    script = r"""(function(){
        try {
            var token=__TOKEN__, groups=__GROUPS__;
            window.__geoRoundActivityTrackers = window.__geoRoundActivityTrackers || {};
            var seq = Number(window.__geoRoundNodeSeq || 0);
            function nodeId(node) {
                if (!node || node.nodeType !== 1) return '';
                var id = '';
                try { id = node.__geoRoundNodeId || ''; } catch(e) {}
                if (!id) {
                    id = 'geo-round-' + (++seq);
                    try {
                        Object.defineProperty(node, '__geoRoundNodeId', {
                            value:id, configurable:false, enumerable:false, writable:false
                        });
                    } catch(e) {
                        try { node.__geoRoundNodeId = id; } catch(e2) { id = ''; }
                    }
                }
                return String(id || '');
            }
            // 先装 observer 但保持未武装；输入、聚焦和按钮探测引起的旧回答 mutation
            // 不属于本轮。真实提交紧邻发生前由 arm_round_activity_tracker 清空并武装。
            var state = {groups:{}, selectors:groups, observer:null, armed:false};
            Object.keys(groups).forEach(function(name){ state.groups[name] = {}; });
            function markOwner(element) {
                if (!element) return;
                if (element.nodeType !== 1) element = element.parentElement;
                if (!element) return;
                Object.keys(groups).forEach(function(name){
                    var sels=groups[name] || [], seen=state.groups[name];
                    for (var i=0;i<sels.length;i++) {
                        try {
                            var owner = element.matches && element.matches(sels[i])
                                ? element : (element.closest ? element.closest(sels[i]) : null);
                            if (owner) { var oid=nodeId(owner); if (oid) seen[oid]=true; }
                        } catch(e) {}
                    }
                });
            }
            function markAdded(element) {
                if (!element) return;
                if (element.nodeType !== 1) { markOwner(element); return; }
                markOwner(element);
                Object.keys(groups).forEach(function(name){
                    var sels=groups[name] || [], seen=state.groups[name];
                    for (var i=0;i<sels.length;i++) {
                        try {
                            var nested=element.querySelectorAll(sels[i]);
                            for (var j=0;j<nested.length;j++) {
                                var nid=nodeId(nested[j]); if (nid) seen[nid]=true;
                            }
                        } catch(e) {}
                    }
                });
            }
            var observer = new MutationObserver(function(records){
                if(!state.armed)return;
                for (var i=0;i<records.length;i++) {
                    var record=records[i];
                    // target 只找最近所属回答,绝不从 body/chat 根节点向下扫全部历史回答;
                    // 只有本次 added subtree 才向下找新容器,避免无关全局 DOM 变化污染活动集合。
                    markOwner(record.target);
                    if (record.addedNodes) {
                        for (var j=0;j<record.addedNodes.length;j++) markAdded(record.addedNodes[j]);
                    }
                }
                window.__geoRoundNodeSeq = seq;
            });
            observer.observe(document.documentElement || document.body, {
                subtree:true, childList:true, characterData:true, attributes:true, attributeFilter:['href']
            });
            state.observer=observer;
            window.__geoRoundActivityTrackers[token]=state;
            window.__geoRoundNodeSeq = seq;
            return true;
        } catch(e) { return false; }
    })()""".replace("__TOKEN__", _q(token)).replace(
        "__GROUPS__", json.dumps(groups, ensure_ascii=False)
    )
    return token if await eval_bool(page, script) else ""


async def arm_round_activity_tracker(
    page, token: str
) -> dict[str, list[dict]] | None:
    """原子刷新轮次基线、清空发送前噪声并武装 tracker。"""
    if not token:
        return None
    script = r"""(function(){
        try {
            var root=window.__geoRoundActivityTrackers||{}, state=root[__TOKEN__];
            if(!state)return '';
            var seq=Number(window.__geoRoundNodeSeq||0),baselines={};
            function nodeId(node){
                var id='';try{id=node.__geoRoundNodeId||'';}catch(e){}
                if(!id){id='geo-round-'+(++seq);try{Object.defineProperty(node,'__geoRoundNodeId',{value:id,configurable:false,enumerable:false,writable:false});}catch(e){try{node.__geoRoundNodeId=id;}catch(e2){id='';}}}
                return String(id||'');
            }
            function norm(node){return (node.innerText||node.textContent||'').replace(/\s+/g,' ').trim();}
            function links(node){var out=[],as=node.tagName==='A'?[node]:node.querySelectorAll('a');for(var i=0;i<as.length;i++)out.push(String(as[i].href||as[i].getAttribute('href')||''));out.sort();return out;}
            function hash(value){var h=2166136261;for(var i=0;i<value.length;i++){h^=value.charCodeAt(i);h=Math.imul(h,16777619);}return(h>>>0).toString(16);}
            Object.keys(state.groups||{}).forEach(function(name){state.groups[name]={};});
            Object.keys(state.selectors||{}).forEach(function(name){
                var sels=state.selectors[name]||[],group=[];
                for(var i=0;i<sels.length;i++){
                    var list=document.querySelectorAll(sels[i]),nodes=[],last='';
                    for(var j=0;j<list.length;j++){
                        var text=norm(list[j]),hrefs=links(list[j]);
                        var thinking=!!(list[j].closest&&list[j].closest('[class*="thinking"],[class*="Thinking"],[class*="reasoning"],[class*="Reasoning"]'));
                        nodes.push({id:nodeId(list[j]),fingerprint:hash(text+'\u001f'+hrefs.join('\u001e')),length:(list[j].innerText||list[j].textContent||'').length,eligible:!thinking});
                        last=text;
                    }
                    group.push({count:list.length,last_text:last,nodes:nodes});
                }
                baselines[name]=group;
            });
            state.armed=true;
            window.__geoRoundNodeSeq=seq;
            return JSON.stringify({ok:true,baselines:baselines});
        } catch(e) { return ''; }
    })()""".replace("__TOKEN__", _q(token))
    raw = await eval_str(page, script)
    try:
        value = json.loads(raw)
    except (json.JSONDecodeError, TypeError):
        return None
    if not isinstance(value, dict) or value.get("ok") is not True:
        return None
    baselines = value.get("baselines")
    return baselines if isinstance(baselines, dict) else None


async def read_round_activity_tracker(page, token: str) -> dict[str, set[str]]:
    """读取 tracker 当前累计活动集合;读取不清空,供稳定轮询重复使用。"""
    if not token:
        return {}
    script = r"""(function(){
        try {
            var root=window.__geoRoundActivityTrackers||{}, state=root[__TOKEN__];
            if(!state)return '{}'; var out={};
            Object.keys(state.groups||{}).forEach(function(name){out[name]=Object.keys(state.groups[name]||{});});
            return JSON.stringify(out);
        } catch(e) { return '{}'; }
    })()""".replace("__TOKEN__", _q(token))
    raw = await eval_str(page, script)
    try:
        value = json.loads(raw)
    except (json.JSONDecodeError, TypeError):
        return {}
    if not isinstance(value, dict):
        return {}
    return {
        str(name): {str(node_id) for node_id in ids if node_id}
        for name, ids in value.items()
        if isinstance(ids, list)
    }


async def stop_round_activity_tracker(page, token: str) -> dict[str, set[str]]:
    """停止 tracker 并原子返回累计活动集合。"""
    if not token:
        return {}
    script = r"""(function(){
        try {
            var root=window.__geoRoundActivityTrackers||{}, state=root[__TOKEN__];
            if(!state)return '{}'; var out={};
            Object.keys(state.groups||{}).forEach(function(name){out[name]=Object.keys(state.groups[name]||{});});
            try { if(state.observer)state.observer.disconnect(); } catch(e) {}
            delete root[__TOKEN__];
            return JSON.stringify(out);
        } catch(e) { return '{}'; }
    })()""".replace("__TOKEN__", _q(token))
    raw = await eval_str(page, script)
    try:
        value = json.loads(raw)
    except (json.JSONDecodeError, TypeError):
        return {}
    if not isinstance(value, dict):
        return {}
    return {
        str(name): {str(node_id) for node_id in ids if node_id}
        for name, ids in value.items()
        if isinstance(ids, list)
    }


def _round_changed_indexes(current: dict, baseline: dict) -> list[int]:
    """返回当前 selector 中属于本轮的新/变化节点下标。

    规则:
    - 真正 append 的尾节点(count 增长)总是新节点,即使回答文本恰好重复;
    - 同一 DOM 节点指纹变化视为本轮更新(平台复用同一回答容器);
    - 虚拟列表删掉旧节点、或把旧节点等内容重建时,指纹仍命中基线,不得当新回答。
    """
    nodes = current.get("nodes") if isinstance(current, dict) else None
    old_nodes = baseline.get("nodes") if isinstance(baseline, dict) else None
    if not isinstance(nodes, list):
        return []
    if not isinstance(old_nodes, list):
        old_count = int((baseline or {}).get("count") or 0)
        count = int((current or {}).get("count") or len(nodes))
        if count > old_count:
            return list(range(min(old_count, len(nodes)), len(nodes)))
        if count == old_count and nodes and (current or {}).get("last_text") != (baseline or {}).get("last_text"):
            return [len(nodes) - 1]
        return []

    old_count = int((baseline or {}).get("count") or len(old_nodes))
    current_count = int((current or {}).get("count") or len(nodes))
    old_by_id = {
        str(node.get("id") or ""): str(node.get("fingerprint") or "")
        for node in old_nodes
        if isinstance(node, dict) and node.get("id")
    }
    old_fingerprints = {
        str(node.get("fingerprint") or "")
        for node in old_nodes
        if isinstance(node, dict) and node.get("fingerprint")
    }
    changed: list[int] = []
    for index, node in enumerate(nodes):
        if not isinstance(node, dict):
            continue
        node_id = str(node.get("id") or "")
        fingerprint = str(node.get("fingerprint") or "")
        # 稳定节点身份优先于位置。若本轮在列表头部插入新节点,所有旧节点都会右移,
        # 不能因旧节点下标越过 old_count 就把它误判为本轮回答。
        if node_id and node_id in old_by_id:
            if fingerprint != old_by_id[node_id]:
                changed.append(index)
        elif current_count > old_count and index >= old_count:
            # 只有未知节点才使用 append 位置兜底;允许新回答恰好重复旧回答正文。
            changed.append(index)
        elif not fingerprint or fingerprint not in old_fingerprints:
            changed.append(index)
    return changed


def _round_candidate_map(
    current: list[dict],
    baseline: list[dict],
    *,
    eligible_only: bool = False,
    active_ids: set[str] | None = None,
) -> list[list[int]]:
    """按 selector 返回本轮候选节点下标;供等待、正文和引用抽取共用同一边界。"""
    out: list[list[int]] = []
    for selector_index, state in enumerate(current):
        base = baseline[selector_index] if selector_index < len(baseline) else {
            "count": 0,
            "nodes": [],
        }
        indexes = _round_changed_indexes(state, base)
        if active_ids:
            nodes = state.get("nodes") if isinstance(state, dict) else []
            for index, node in enumerate(nodes):
                if (
                    isinstance(node, dict)
                    and str(node.get("id") or "") in active_ids
                    and index not in indexes
                ):
                    indexes.append(index)
            indexes.sort()
        if eligible_only:
            nodes = state.get("nodes") if isinstance(state, dict) else []
            indexes = [
                index
                for index in indexes
                if index < len(nodes)
                and isinstance(nodes[index], dict)
                and nodes[index].get("eligible") is not False
            ]
        out.append(indexes)
    return out


def _restrict_candidate_map_to_ids(
    current: list[dict], picks: list[list[int]], preferred_ids: set[str] | None
) -> list[list[int]]:
    """把候选严格收窄到已通过稳定判定的节点，保持 selector/index 结构。"""
    if preferred_ids is None:
        return picks
    out: list[list[int]] = []
    for selector_index, indexes in enumerate(picks):
        state = current[selector_index] if selector_index < len(current) else {}
        nodes = state.get("nodes") if isinstance(state, dict) else []
        out.append([
            index
            for index in indexes
            if index < len(nodes)
            and isinstance(nodes[index], dict)
            and str(nodes[index].get("id") or "") in preferred_ids
        ])
    return out


async def _round_text_state(
    page,
    selectors: list[str],
    baseline: list[dict],
    active_ids: set[str] | None = None,
) -> tuple[bool, int, str]:
    """返回(本轮新回答已出现,本轮回答最大长度,对应节点 ID)。"""
    current = await capture_selector_state(page, selectors)
    started = False
    best = 0
    best_id = ""
    candidate_map = _round_candidate_map(
        current, baseline, eligible_only=True, active_ids=active_ids
    )
    for index, state in enumerate(current):
        nodes = state.get("nodes") if isinstance(state, dict) else []
        if not isinstance(nodes, list):
            continue
        for node_index in candidate_map[index]:
            if node_index >= len(nodes) or not isinstance(nodes[node_index], dict):
                continue
            node = nodes[node_index]
            started = True
            try:
                length = int(node.get("length") or 0)
                if length > best:
                    best = length
                    best_id = str(node.get("id") or "")
            except (TypeError, ValueError):
                pass
    return started, best, best_id


async def wait_content_stable(page, opts: WaitStableOpts) -> tuple[bool, int]:
    """通用流式输出完成等待 —— 逐字节移植 common.go WaitContentStable。

    判定路径(谁先满足谁返回):
      1. extra_stable_js 连续命中(带 ever_reached_min 门槛 + 防抖)
      2. selectors 文本长度连续 stable_for 不变 + 曾 ≥ min_length
      3. 内容彻底不变超过 hard_stable_for(普通模式的绝对硬兜底)
    生成门禁(generating_js,滞回 sticky-true):生成中重置软计时器 + 清零 doneJS 连击 + 跳过路径1/2。
    返回 (stable, max_or_current_len)。超时返回 (False, max_len)。
    """
    # 超时语义对齐 Go(WaitContentStable):>0 用传入值;==0(未传)默认 240s;
    # <0 表示前序步骤已把整段预算耗尽 → 立即超时返回,绝不回落 240s 重新等满(否则单次 ask 可被多拖 240s,占住浏览器租约拖垮池)。
    if opts.timeout > 0:
        timeout = opts.timeout
    elif opts.timeout == 0:
        timeout = 240.0
    else:
        timeout = 0.0
    stable_for = opts.stable_for if opts.stable_for > 0 else 4.5
    interval = opts.interval if opts.interval > 0 else 1.2
    min_length = opts.min_length if opts.min_length > 0 else 20
    hard_stable_for = opts.hard_stable_for
    # 配了生成门禁却漏配硬兜底 → 给 45s 安全默认(对齐 Go)。
    if opts.generating_js and hard_stable_for == 0:
        hard_stable_for = 45.0

    sels_json = _arr(opts.selectors)
    probe_js = (
        "(function(){try{var sels=__SELS__;var best=0;"
        "for(var i=0;i<sels.length;i++){var list=document.querySelectorAll(sels[i]);"
        "for(var j=0;j<list.length;j++){var t=(list[j].innerText||list[j].textContent||'').length;"
        "if(t>best)best=t;}}return best;}catch(e){return 0;}})()"
    ).replace("__SELS__", sels_json)

    loop = asyncio.get_event_loop()
    deadline = loop.time() + timeout
    last_len = -1
    stable_start = 0.0       # 软计时器(内容变化 / 生成中重置)
    hard_stable_start = 0.0  # 硬计时器(仅内容变化重置)
    max_len = 0
    ever_reached_min = False
    extra_js_hits = 0
    generating = False
    gen_false_streak = 0
    last_candidate_id = ""
    current_candidate_id = ""
    opts.proven_candidate_ids.clear()
    opts.generation_seen = False

    def mark_proven_candidate() -> None:
        opts.proven_candidate_ids.clear()
        if current_candidate_id:
            opts.proven_candidate_ids.add(current_candidate_id)

    while loop.time() < deadline:
        round_started = True
        if opts.baseline:
            active_ids: set[str] = set()
            if opts.activity_token and opts.activity_group:
                activity = await read_round_activity_tracker(page, opts.activity_token)
                active_ids = activity.get(opts.activity_group, set())
            round_started, current_len, current_candidate_id = await _round_text_state(
                page, opts.selectors, opts.baseline, active_ids
            )
        else:
            current_len = await eval_int(page, probe_js)
            current_candidate_id = ""
        if opts.require_new_content and not round_started:
            last_len = -1
            stable_start = 0.0
            hard_stable_start = 0.0
            extra_js_hits = 0
            await asyncio.sleep(interval)
            continue
        if current_len > max_len:
            max_len = current_len
        if current_len >= min_length:
            ever_reached_min = True

        now = loop.time()
        content_changed = (
            current_len != last_len or current_candidate_id != last_candidate_id
        )
        if content_changed:
            last_len = current_len
            last_candidate_id = current_candidate_id
            stable_start = 0.0
            hard_stable_start = 0.0
        elif hard_stable_start == 0.0:
            hard_stable_start = now

        gen_state: bool | None = False
        if opts.generating_js:
            gen_state = await eval_bool_state(page, opts.generating_js)
        if gen_state is True:
            opts.generation_seen = True
            generating = True
            gen_false_streak = 0
        elif gen_state is None and opts.require_generation_stopped:
            # 严格模式下脚本异常不能等价为“已停止”；保持/进入 generating，
            # 让本轮最终超时失败，禁止 hard/content stable 放行半截回答。
            generating = True
            gen_false_streak = 0
        elif generating:
            gen_false_streak += 1
            if gen_false_streak >= _GENERATING_CONFIRM_ROUNDS:
                generating = False

        if generating:
            stable_start = 0.0
            extra_js_hits = 0
        else:
            # 路径 1:ExtraStableJS 主判定(门槛 + 连续命中防抖)
            if opts.extra_stable_js and ever_reached_min:
                if await eval_bool(page, opts.extra_stable_js):
                    extra_js_hits += 1
                    if extra_js_hits >= _EXTRA_JS_CONFIRM_ROUNDS:
                        await asyncio.sleep(1.5)  # 再缓 1.5s 让最后一个 chunk 渲染
                        mark_proven_candidate()
                        return True, max_len
                else:
                    extra_js_hits = 0
            # 路径 2:内容稳定性兜底
            if not content_changed:
                if stable_start == 0.0:
                    stable_start = now
                if ever_reached_min and (now - stable_start) >= stable_for:
                    mark_proven_candidate()
                    return True, current_len

        # 路径 3:绝对硬兜底
        if (
            hard_stable_for > 0
            and ever_reached_min
            and hard_stable_start != 0.0
            and (now - hard_stable_start) >= hard_stable_for
            and (not opts.require_generation_stopped or not generating)
        ):
            mark_proven_candidate()
            return True, current_len

        await asyncio.sleep(interval)

    return False, max_len


# ── 文本抽取 / 清洗 ─────────────────────────────────────────────────────────

# ExtractCleanText:DOM clone → 删引用上标 / 跳 thinking 祖先 → 按块级结构转 Markdown。
_EXTRACT_CLEAN_TEXT_JS = r"""(function(){
    try {
        var sels = __SELS__;
        var baseline = __BASE__;
        var picks = __PICKS__;
        var pick = null;
        for (var i = 0; i < sels.length; i++) {
            var list = document.querySelectorAll(sels[i]);
            if (!list || !list.length) continue;
            var selected = picks && Array.isArray(picks[i]) ? picks[i] : null;
            var b = (baseline && baseline[i]) || null;
            var start = 0;
            if (!selected && b) {
                var oldCount = Number(b.count || 0);
                if (list.length > oldCount) start = oldCount;
                else if (list.length < oldCount) start = 0;
                else {
                    var now = (list[list.length-1].innerText || list[list.length-1].textContent || '').trim();
                    if (oldCount > 0 && now !== String(b.last_text || '')) start = list.length-1;
                    else continue;
                }
            }
            var best = null, bestLen = 0;
            var indexes = selected || [];
            if (!selected) for (var fill = start; fill < list.length; fill++) indexes.push(fill);
            for (var ji = 0; ji < indexes.length; ji++) {
                var cand = list[indexes[ji]];
                if (!cand) continue;
                if (cand.closest && cand.closest('[class*="thinking"],[class*="Thinking"],[class*="reasoning"],[class*="Reasoning"]')) continue;
                var tlen = (cand.innerText || cand.textContent || '').length;
                if (tlen > 0) { best = cand; bestLen = tlen; }
            }
            if (best && bestLen > 0) { pick = best; break; }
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
})()"""


async def extract_clean_text(page, response_selectors: list[str]) -> str:
    script = (
        _EXTRACT_CLEAN_TEXT_JS.replace("__SELS__", _arr(response_selectors))
        .replace("__BASE__", "[]")
        .replace("__PICKS__", "null")
    )
    return await eval_str(page, script)


async def extract_clean_text_since(
    page,
    response_selectors: list[str],
    baseline: list[dict],
    active_ids: set[str] | None = None,
    preferred_ids: set[str] | None = None,
) -> str:
    """仅抽取基线之后新增/改变的最后一条 AI 回答。"""
    current = await capture_selector_state(page, response_selectors)
    picks = _round_candidate_map(
        current, baseline, eligible_only=True, active_ids=active_ids
    )
    picks = _restrict_candidate_map_to_ids(current, picks, preferred_ids)
    script = (
        _EXTRACT_CLEAN_TEXT_JS.replace("__SELS__", _arr(response_selectors))
        .replace("__BASE__", "[]")
        .replace("__PICKS__", json.dumps(picks, ensure_ascii=False))
    )
    return await eval_str(page, script)


_READ_LAST_TEXT_JS = r"""(function(){
    try {
        var sels = __SELS__;
        var baseline = __BASE__;
        var picks = __PICKS__;
        for (var i=0;i<sels.length;i++) {
            var list = document.querySelectorAll(sels[i]);
            if (!list || !list.length) continue;
            var selected = picks && Array.isArray(picks[i]) ? picks[i] : null;
            var b = (baseline && baseline[i]) || null;
            var start = 0;
            if (!selected && b) {
                var oldCount = Number(b.count || 0);
                if (list.length > oldCount) start = oldCount;
                else if (list.length < oldCount) start = 0;
                else {
                    var now = (list[list.length-1].innerText || list[list.length-1].textContent || '').trim();
                    if (oldCount > 0 && now !== String(b.last_text || '')) start = list.length-1;
                    else continue;
                }
            }
            var best = '';
            var indexes = selected || [];
            if (!selected) for (var fill=start;fill<list.length;fill++) indexes.push(fill);
            for (var ji=0;ji<indexes.length;ji++) {
                var node = list[indexes[ji]];
                if (!node) continue;
                if (node.closest && node.closest('[class*="thinking"],[class*="Thinking"],[class*="reasoning"],[class*="Reasoning"]')) continue;
                var t = (node.innerText || node.textContent || '').trim();
                if (t.length > 0) best = t;
            }
            if (best.length > 0) return best;
        }
        return '';
    } catch(e) { return ''; }
})()"""


async def read_last_text(page, response_selectors: list[str]) -> str:
    script = (
        _READ_LAST_TEXT_JS.replace("__SELS__", _arr(response_selectors))
        .replace("__BASE__", "[]")
        .replace("__PICKS__", "null")
    )
    return await eval_str(page, script)


async def read_last_text_since(
    page,
    response_selectors: list[str],
    baseline: list[dict],
    active_ids: set[str] | None = None,
    preferred_ids: set[str] | None = None,
) -> str:
    current = await capture_selector_state(page, response_selectors)
    picks = _round_candidate_map(
        current, baseline, eligible_only=True, active_ids=active_ids
    )
    picks = _restrict_candidate_map_to_ids(current, picks, preferred_ids)
    script = (
        _READ_LAST_TEXT_JS.replace("__SELS__", _arr(response_selectors))
        .replace("__BASE__", "[]")
        .replace("__PICKS__", json.dumps(picks, ensure_ascii=False))
    )
    return await eval_str(page, script)


# 联网搜索信源抽取:命中 citation_selectors 容器内的 <a>,解码跳转包装取真实文章 URL + 取干净标题。
# 各平台的「参考资料/信源卡片」常把真实 URL 藏在跳转参数里(豆包 link.wtturl.cn/?target=<真实URL>),
# 直接存 href 会得到一堆跳转中转域名、无法做信源域名分析;故解 target/url/u 等参数还原真实 URL。
_EXTRACT_CITATIONS_JS = r"""(function(){
    try {
        var sels = __SELS__;
        var baseline = __BASE__;
        var picks = __PICKS__;
        var out = [], seen = {};
        function unwrap(href){
            try {
                var u = new URL(href, location.href);
                var keys = ['target','url','u','link','to','dest','redirect'];
                for (var k=0;k<keys.length;k++){
                    var v = u.searchParams.get(keys[k]);
                    if (v && /^https?(:|%3a)/i.test(v)) {
                        try { return decodeURIComponent(v); } catch(e){ return v; }
                    }
                }
            } catch(e){}
            return href;
        }
        for (var i=0;i<sels.length;i++){
            var list = document.querySelectorAll(sels[i]);
            var selected = picks && Array.isArray(picks[i]) ? picks[i] : null;
            var start = 0;
            if (!selected && baseline && baseline[i]) {
                var oldCount = Number(baseline[i].count || 0);
                start = list.length >= oldCount ? oldCount : 0;
            }
            var indexes = selected || [];
            if (!selected) for (var fill=start;fill<list.length;fill++) indexes.push(fill);
            for (var ji=0;ji<indexes.length;ji++){
                var el = list[indexes[ji]];
                if (!el) continue;
                var anchors = (el.tagName === 'A') ? [el] : el.querySelectorAll('a');
                for (var k=0;k<anchors.length;k++){
                    var a = anchors[k];
                    var href = a.href || a.getAttribute('href') || '';
                    if (!href || !/^https?:/.test(href)) continue;
                    href = unwrap(href);
                    if (seen[href]) continue;
                    seen[href] = 1;
                    // 标题:优先可见文本(信源名/文章标题),其次 title 属性(排除 autolink/link 占位),最后域名。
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
})()"""


def parse_citations_from_api(body: str, cfg) -> list[dict]:
    """从对话流响应体解析信源数组 —— 由 CitationAPIConfig 驱动(与 Go ParseCitationsFromAPI 对齐)。
    sse/jsonl:逐 JSON 取 type==type_value 的对象的 docs_path 数组,每条取 url_field/title_field →
    [{link,title}](按 URL 去重,上限 30)。元宝:type=searchGuid 的 docs[].url/title。"""
    if not body or not getattr(cfg, "docs_path", "") or not getattr(cfg, "url_field", ""):
        return []
    fmt = (cfg.format or "sse").lower()
    if fmt == "json":
        try:
            objs = [json.loads(body)]
        except (json.JSONDecodeError, ValueError):
            return []
    else:
        objs = list(_iter_json_lines(body, sse=(fmt != "jsonl")))
    out: list[dict] = []
    seen: set[str] = set()
    for obj in objs:
        if cfg.type_path and cfg.type_value and _dig(obj, cfg.type_path) != cfg.type_value:
            continue
        docs = _dig(obj, cfg.docs_path)
        if not isinstance(docs, list):
            continue
        for doc in docs:
            if not isinstance(doc, dict):
                continue
            url = doc.get(cfg.url_field) or ""
            if not isinstance(url, str) or not url.startswith("http") or url in seen:
                continue
            seen.add(url)
            title = (doc.get(cfg.title_field) if cfg.title_field else "") or ""
            out.append({"link": url, "title": (title if isinstance(title, str) else "")[:200]})
            if len(out) >= 30:
                return out
    return out


async def extract_citations(page, citation_selectors: list[str]) -> list[dict]:
    """返回 [{'link','title'}]。selectors 为空 → []。"""
    if not citation_selectors:
        return []
    script = (
        _EXTRACT_CITATIONS_JS.replace("__SELS__", _arr(citation_selectors))
        .replace("__BASE__", "[]")
        .replace("__PICKS__", "null")
    )
    raw = await eval_str(page, script)
    if not raw:
        return []
    try:
        out = json.loads(raw)
        return out if isinstance(out, list) else []
    except json.JSONDecodeError:
        return []


async def extract_citations_since(
    page,
    citation_selectors: list[str],
    baseline: list[dict],
    active_ids: set[str] | None = None,
) -> list[dict]:
    """只抽取本轮新增/替换的 DOM 信源;节点身份+内容/URL 指纹分轮。"""
    if not citation_selectors:
        return []
    current = await capture_selector_state(page, citation_selectors)
    picks = _round_candidate_map(current, baseline, active_ids=active_ids)
    script = (
        _EXTRACT_CITATIONS_JS.replace("__SELS__", _arr(citation_selectors))
        .replace("__BASE__", "[]")
        .replace("__PICKS__", json.dumps(picks, ensure_ascii=False))
    )
    raw = await eval_str(page, script)
    if not raw:
        return []
    try:
        out = json.loads(raw)
        return out if isinstance(out, list) else []
    except json.JSONDecodeError:
        return []


_ISOLATED_REF_LINE = re.compile(r"^(?:-?\s*\d+\s*)+$")
_TRAILING_REF_LINE = re.compile(r"(?:\s*-\s*\d+\s*)+$")


def post_process_text(s: str) -> str:
    """字符串层兜底清洗 —— 逐字节移植 PostProcessText(纯函数,可单测)。"""
    if s == "":
        return ""
    lines = s.split("\n")
    out: list[str] = []
    blank_run = 0
    for raw in lines:
        line = raw.rstrip(" \t\r")
        line = _TRAILING_REF_LINE.sub("", line)
        if line.strip() == "":
            blank_run += 1
            if blank_run <= 1:
                out.append("")
            continue
        if _ISOLATED_REF_LINE.match(line.strip()):
            continue
        blank_run = 0
        out.append(line)
    return "\n".join(out).strip()


# ── 限流提示识别(通用引擎能力,防止 Ask 把「平台繁忙」误当正常答案)──────────────────────
# 各平台高峰期返回的不是真答案而是「使用人数较多/稍后再试/算力不足」类提示(实测 z_ai「当前模型使用
# 人数较多,请稍后再试或切换到其他模型」、kimi「Kimi有点累了…高峰期算力不足」)。这些短提示若被当答案
# 返回,系统会误判成功。识别后由 prober 抛 RateLimitError；若问题已派发,出口会收口为 UNKNOWN,
# 避免调度器因限流文案而重复发送同一问题。
RATE_LIMIT_PHRASES = (
    "使用人数较多", "使用人数过多", "对话人数过多", "访问人数过多",
    "稍后再试", "稍后重试", "请稍候再试", "请稍后再问", "晚点再问",
    "服务繁忙", "系统繁忙", "服务器繁忙", "网络繁忙",
    "高峰期", "算力不足", "有点累了", "太多了",
    "请求过于频繁", "操作过于频繁", "访问过于频繁", "请求过多",
    "正在排队", "排队中", "前往升级", "切换到其他模型", "切换其他模型",
)
# 限流提示一般很短(整条就是提示语);超过此长度认为是正常答案,绝不误判(避免长答案里偶含短语)。
_RATE_LIMIT_MAX_LEN = 150


def is_rate_limit_text(text: str) -> bool:
    """答复是否是平台限流提示(短文本 + 命中限流短语)。逐字节对齐 Go IsRateLimitText。"""
    s = (text or "").strip()
    if not s or len(s) > _RATE_LIMIT_MAX_LEN:
        return False
    return any(p in s for p in RATE_LIMIT_PHRASES)


# ── 网络层答案抽取(AnswerAPIConfig 驱动;答案不进 DOM 只走流式 API 的平台,如纳米AI)──────────
def _dig(obj: Any, path: str) -> Any:
    """点路径取值,如 'message.content';任一层缺失返回 None。"""
    cur = obj
    for key in path.split("."):
        if isinstance(cur, dict) and key in cur:
            cur = cur[key]
        else:
            return None
    return cur


def _iter_json_lines(body: str, sse: bool):
    """逐行 yield 解析后的 JSON。sse=只认 'data: <json>' 行;否则认裸 JSON 行(jsonl)。非 JSON 跳过。"""
    for raw in body.splitlines():
        line = raw.strip()
        if sse:
            if not line.startswith("data:"):
                continue
            line = line[5:].strip()
        if not line or line[0] not in "{[":
            continue
        try:
            yield json.loads(line)
        except (json.JSONDecodeError, ValueError):
            continue


def attach_api_capture(page, url_pattern: str) -> list[dict]:
    """注册浏览器级响应监听,把 URL 含 url_pattern 的响应体 eager 抓进返回的 list(跨导航/worker 可靠)。
    须在导航前调。request 事件到达时同步占位,response 按 request 身份回填;这样响应头/body
    即使跨到下一轮才返回,也仍位于发起请求那一轮的游标切片。"""
    bodies: list[dict] = []
    pending_by_request: dict[int, dict] = {}

    def _matches(obj) -> bool:
        try:
            return url_pattern in obj.url
        except Exception:  # noqa: BLE001
            return False

    def _on_request(req) -> None:
        if not _matches(req):
            return
        entry = {
            "request_id": id(req),
            "url": getattr(req, "url", ""),
            "status": 0,
            "body": "",
            "complete": False,
        }
        bodies.append(entry)
        pending_by_request[id(req)] = entry

    def _on_resp(resp) -> None:
        if not _matches(resp):
            return

        request_obj = getattr(resp, "request", None)
        if callable(request_obj):
            try:
                request_obj = request_obj()
            except Exception:  # noqa: BLE001
                request_obj = None
        entry = pending_by_request.pop(id(request_obj), None) if request_obj is not None else None
        if entry is None:
            # 极端兼容兜底:监听挂载时请求已发出、只收到 response。正常 Ask 在导航前挂监听,
            # 所有本功能请求都会走上面的 request 身份绑定。
            entry = {
                "request_id": id(request_obj) if request_obj is not None else 0,
                "url": getattr(resp, "url", ""),
                "status": 0,
                "body": "",
                "complete": False,
            }
            bodies.append(entry)
        entry["status"] = getattr(resp, "status", 0)

        async def _grab() -> None:
            try:
                body = await asyncio.wait_for(resp.text(), timeout=120)
                entry["body"] = body or ""
            except Exception:  # noqa: BLE001 流被中止/目标关闭等,保留占位供游标隔离
                entry["body"] = ""
            finally:
                entry["complete"] = True

        try:
            asyncio.create_task(_grab())
        except Exception:  # noqa: BLE001
            entry["complete"] = True

    page.on("request", _on_request)
    page.on("response", _on_resp)
    return bodies


async def wait_for_api_body(bodies: list[dict], timeout: float, start_index: int = 0) -> str:
    """轮询等 attach_api_capture 的 bodies 出现至少一条完成的响应(流结束),返回最长一条的 body。
    答案流结束 = response.text() resolve = 该条落入 bodies。超时返回已抓到的(可能空)。"""
    loop = asyncio.get_running_loop()
    # 超时语义对齐 wait_content_stable:>0 用传入;==0 默认 240s;<0(预算耗尽)立即返回已抓到的最长 body,
    # 不再起 240s 轮询(否则 nano_ai 等网络抽答案平台在紧预算下会额外阻塞 240s 占住租约)。
    if timeout > 0:
        eff = timeout
    elif timeout == 0:
        eff = 240.0
    else:
        eff = 0.0
    start_index = max(0, int(start_index or 0))

    def current() -> list[dict]:
        rows = bodies[start_index:] if start_index < len(bodies) else []
        # 兼容手工/旧测试注入的无 complete 字段记录;新 capture 占位只在 body 完成后可见。
        return [b for b in rows if b.get("complete", True) and b.get("body", "")]

    deadline = loop.time() + eff
    while loop.time() < deadline:
        rows = current()
        if rows:
            return max((b.get("body", "") for b in rows), key=len)
        await asyncio.sleep(0.5)
    rows = current()
    return max((b.get("body", "") for b in rows), key=len) if rows else ""


def parse_answer_from_api(body: str, cfg) -> str:
    """从答案流响应体解析答案文本 —— 由 AnswerAPIConfig 驱动(与 Go ParseAnswerFromAPI 对齐)。
    sse/jsonl:逐 JSON 取 text_path 增量,可选按 type_path==type_value 过滤(滤掉思考态);
    prefer_longest=取最长单条(末尾全文),否则拼接增量。json:整体解析后取 text_path。"""
    if not body or not getattr(cfg, "text_path", ""):
        return ""
    fmt = (cfg.format or "sse").lower()
    if fmt == "json":
        try:
            v = _dig(json.loads(body), cfg.text_path)
        except (json.JSONDecodeError, ValueError):
            return ""
        return v.strip() if isinstance(v, str) else ""
    contents: list[str] = []
    for obj in _iter_json_lines(body, sse=(fmt != "jsonl")):
        if cfg.type_path and cfg.type_value and _dig(obj, cfg.type_path) != cfg.type_value:
            continue
        v = _dig(obj, cfg.text_path)
        if isinstance(v, str) and v:
            contents.append(v)
    if not contents:
        return ""
    return (max(contents, key=len) if cfg.prefer_longest else "".join(contents)).strip()


# ── 账号显示名抽取(登录后取平台用户名,存为账号备注)──────────────────────────
# 通用启发式:头像 img 邻近(往上 5 层)的短文本 / class 含 user/nick/name/profile 的短文本。
# 排除登录/设置/会员等功能文案与纯数字。规则可用 account_name_js 覆盖(平台特有选择器)。
_ACCOUNT_NAME_JS = r"""(function(){
  try {
    function clean(s){ return (s||'').replace(/\s+/g,' ').trim(); }
    function ok(t){ return t && t.length>=1 && t.length<=24 &&
      !/登录|注册|退出|设置|个人中心|账号|管理|VIP|会员|升级|开通|帮助|反馈|新建|历史|会话|模式|^\d{1,3}$/.test(t); }
    var cands = [];
    document.querySelectorAll('img[class*="avatar" i],[class*="avatar" i] img').forEach(function(img){
      var n = img;
      for (var i=0;i<5 && n;i++){ n = n.parentElement; if(!n) break;
        if (n.children && n.children.length>6) continue;
        var t = clean(n.innerText); if (ok(t)) { cands.push(t); break; } }
    });
    document.querySelectorAll('[class*="userName" i],[class*="user-name" i],[class*="nickname" i],[class*="nick-name" i],[class*="username" i],[class*="userInfo" i],[class*="user-info" i],[class*="account-name" i]').forEach(function(e){
      if (e.children && e.children.length>3) return;
      var t = clean(e.innerText); if (ok(t)) cands.push(t);
    });
    // 取第一个(头像邻近优先);再取该串首个 token(剥掉「Qwen8620 高考档案待完善」这类提示尾巴)。
    if (!cands.length) return '';
    var name = cands[0];
    var head = name.split(' ')[0];
    return (head.length>=2 ? head : name);
  } catch(e){ return ''; }
})()"""


# 兜底:点击头像/用户区/设置齿轮(真鼠标 pointer 序列)展开用户菜单,名字常在菜单里。
_CLICK_USER_AREA_JS = r"""(function(){
  try {
    var el = document.querySelector('img[class*="avatar" i],[class*="avatar" i] img,[class*="userInfo" i],[class*="user-info" i],[class*="header_setting" i],[aria-label*="ser Menu" i],[aria-label*="设置"],[aria-label*="账号"]');
    if (!el) {
      // 左下角最底部的可点元素(z_ai/deepseek 用户区在 sidebar 底)
      var best=null,by=0,vh=innerHeight;
      document.querySelectorAll('div,button,a').forEach(function(e){var r=e.getBoundingClientRect();if(r.left<260&&r.top>vh-150&&r.width>20&&r.width<260&&r.top>by){by=r.top;best=e;}});
      el=best;
    }
    if (!el) return false;
    var c = el.closest('button,[role="button"],a') || el;
    var r = c.getBoundingClientRect();
    var o = {bubbles:true,cancelable:true,view:window,clientX:r.left+r.width/2,clientY:r.top+r.height/2,button:0,pointerId:1,pointerType:'mouse',isPrimary:true};
    ['pointerover','pointerenter','mouseover','pointerdown','mousedown','pointerup','mouseup','click'].forEach(function(tp){
      try { c.dispatchEvent(new (tp.indexOf('pointer')===0?PointerEvent:MouseEvent)(tp,o)); } catch(e){}
    });
    try { c.click(); } catch(e){}
    return true;
  } catch(e){ return false; }
})()"""

# 点开菜单后扫:含「退出登录/账号设置/个人中心」的弹层里的短文本(账号名)。
_ACCOUNT_NAME_MENU_JS = r"""(function(){
  try {
    function clean(s){ return (s||'').replace(/\s+/g,' ').trim(); }
    function ok(t){ return t && t.length>=1 && t.length<=24 &&
      !/登录|注册|退出|设置|个人中心|账号|管理|VIP|会员|升级|开通|帮助|反馈|新建|历史|会话|模式|主页|^\d{1,3}$|@/.test(t); }
    var anchors=['退出登录','退出','账号设置','个人中心','我的账号','设置'];
    var found='';
    document.querySelectorAll('[class*="menu" i],[class*="popover" i],[class*="dropdown" i],[role="menu"],[class*="popup" i],[class*="profile" i],[class*="modal" i]').forEach(function(box){
      if (found) return;
      var bt=clean(box.innerText);
      if (!anchors.some(function(a){return bt.indexOf(a)>=0;})) return;
      box.querySelectorAll('div,span,p,strong,b,h1,h2,h3').forEach(function(n){
        if (found || (n.children&&n.children.length>1)) return;
        var t=clean(n.innerText); if (ok(t)) found=t;
      });
    });
    return found;
  } catch(e){ return ''; }
})()"""


def parse_name_from_api_bodies(api_bodies: list, name_path: str) -> str:
    """从被动捕获的 profile API 响应体里按 name_path 取昵称(与 Go ParseNameFromAPIBodies 对齐)。
    平台 profile API 带鉴权,裸 fetch 401/404,只能被动捕获页面自身请求 → 这里解析。"""
    if not name_path:
        return ""
    for b in api_bodies or []:
        body = b.get("body", "") if isinstance(b, dict) else ""
        if not body:
            continue
        try:
            v = _dig(json.loads(body), name_path)
        except (json.JSONDecodeError, ValueError):
            continue
        if isinstance(v, str) and v.strip():
            return v.strip()
    return ""


# 自媒体平台特定昵称抽取(登录 collect 时页面停在各平台创作者主页 → 用平台专有选择器/profile API
# 取真实账号昵称,远比通用启发式准)。选择器/接口由真站探针实测确定(2026-06)。取不到回落通用启发式。
# baijiahao/zhihu/bilibili 的昵称不在 DOM(或被风控遮挡),走平台自身带鉴权的 profile API(同域 credentials)。
_SELFMEDIA_NAME_JS: dict[str, str] = {
    "toutiao": "(function(){var e=document.querySelector('.auth-avator-name,.user-panel .auth-avator-name,.user-auth-avator .auth-avator-name');return e?(e.innerText||e.textContent||'').trim():'';})()",
    "csdn": "(function(){var e=document.querySelector('.user-info-box .name,.name-box .name,p.name');return e?(e.innerText||'').trim():'';})()",
    "sohu": "(function(){var e=document.querySelector('#header-user .user-name,.user-info-wrap .user-name,span.user-name');return e?(e.innerText||'').trim():'';})()",
    "netease": "(function(){var e=document.querySelector('.homeV4__userInfo__tname,[class*=\"userInfo__tname\"]');return e?(e.innerText||'').trim():'';})()",
    "weixin_mp": "(function(){var e=document.querySelector('.acount_box-nickname,.weui-desktop-account__nickname');return e?(e.innerText||'').trim():'';})()",
    "xiaohongshu": "(function(){var e=document.querySelector('.name-box,.account-name');return e?(e.innerText||'').trim():'';})()",
    # 简书:/writer 页 DOM 无昵称(头像/用户名不在 DOM)→ 走 settings/basic.json(同域带鉴权)取 data.nickname。
    "jianshu": "(async function(){try{var r=await fetch('https://www.jianshu.com/settings/basic.json',{credentials:'include',headers:{'Accept':'application/json'}});var j=await r.json();return ((j&&j.data&&j.data.nickname)||'').toString().trim();}catch(e){return '';}})()",
    "douyin": "(function(){var els=document.querySelectorAll('[class*=\"name-\"]');for(var i=0;i<els.length;i++){var el=els[i],r=el.getBoundingClientRect();if(r.top>=0&&r.top<130&&r.left<700&&r.width>0){var t=(el.innerText||'').trim();if(t&&t.length>=3&&t.length<=40&&!/标签|tag/i.test(el.className||''))return t;}}return '';})()",
    "smzdm": "(function(){var e=document.querySelector('.nav-username,.J_nav_username');return e?(e.innerText||'').trim():'';})()",
    "yidian": "(function(){var e=document.querySelector('.topbar .user-name,.user-name');return e?(e.innerText||e.textContent||'').trim():'';})()",
    "tonghuashun": "(function(){var e=document.querySelector('.user-info .nickname,.user-name,.nick-name');return e?(e.innerText||e.textContent||'').trim():'';})()",
    "baijiahao": "(async function(){try{var r=await fetch('https://baijiahao.baidu.com/user-ui/cms/settingInfo',{credentials:'include'});var j=await r.json();var d=(j&&j.data)||j||{};return (d.name||(d.user&&d.user.name)||'').toString().trim();}catch(e){return '';}})()",
    "zhihu": "(async function(){try{var r=await fetch('https://www.zhihu.com/api/v4/me?include=name',{credentials:'include',headers:{'x-requested-with':'fetch'}});var j=await r.json();return ((j&&j.name)||'').toString().trim();}catch(e){return '';}})()",
    "bilibili": "(async function(){try{var r=await fetch('https://api.bilibili.com/x/web-interface/nav',{credentials:'include'});var j=await r.json();return ((j&&j.data&&j.data.uname)||'').toString().trim();}catch(e){return '';}})()",
}


# 问候语前缀:部分平台 header 是"晚上好,<昵称>"(随时段变),启发式会把整串当昵称 → 收尾剥掉前缀。
_GREETING_RE = re.compile(
    r"^\s*(早上好|上午好|中午好|下午好|晚上好|夜深了|晚安|你好|您好|欢迎回来|欢迎你|欢迎|Hi|Hello)[\s,，、:：!！~]+",
    re.IGNORECASE,
)


def _finalize_name(name: str) -> str:
    """昵称收尾:压空白 → 剥问候语前缀 → 截断 60。空进空出。"""
    s = " ".join((name or "").split()).strip()
    s = _GREETING_RE.sub("", s).strip()
    return s[:60].strip()


async def extract_account_name_generic(page, extra_js: str = "", platform_code: str = "") -> str:
    """rule-free 通用账号昵称抽取(自媒体登录 / 备注回填用):① 显式 JS(metric rule 的 account_name_js)→
    ② 自媒体平台特定选择器/profile API(_SELFMEDIA_NAME_JS)→ ③ 通用内联启发式 → ④ 点用户区展开菜单再扫。
    取不到返回 ''(调用方回落占位名,绝不清空已有备注)。与 extract_account_name 的「无 API」分支同源。"""
    name = ""
    js = (extra_js or "").strip()
    if js:
        name = await eval_str(page, js)
    if not name.strip():
        pjs = _SELFMEDIA_NAME_JS.get(platform_code or "")
        if pjs:
            name = await eval_str(page, pjs)
    if not name.strip():
        name = await eval_str(page, _ACCOUNT_NAME_JS)
    if not name.strip():
        # 兜底:名字藏在用户菜单里(doubao/deepseek/nano_ai 等)——点开用户区再扫。
        await eval_js(page, _CLICK_USER_AREA_JS)
        await asyncio.sleep(1.3)
        name = await eval_str(page, _ACCOUNT_NAME_MENU_JS)
    return _finalize_name(name)


async def extract_account_name(page, rule, api_bodies: list | None = None) -> str:
    """登录后抓平台账号显示名(存为账号备注)。优先级:① account_name_api(被动捕获 profile API 取昵称,
    最可靠)→ ② account_name_js → ③ 通用内联启发式 → ④ 点用户区扫菜单。取不到返回 ''(回落占位名)。"""
    api = getattr(rule, "account_name_api", None)
    if api is not None and api.enabled() and api_bodies:
        name = parse_name_from_api_bodies(api_bodies, api.name_path)
        if name.strip():
            return _finalize_name(name)
    js = (getattr(rule, "account_name_js", "") or "").strip()
    # ②③④ 复用 rule-free 通用抽取器(平台特有 js 作为可选覆盖,无则走通用启发式 + 菜单兜底)。
    return await extract_account_name_generic(page, js)


def _is_ascii_word_char(ch: str) -> bool:
    return ("a" <= ch <= "z") or ("A" <= ch <= "Z") or ("0" <= ch <= "9")


def _has_brand_word_boundary(low_text: str, start: int, length: int) -> bool:
    if length <= 0:
        return False
    if _is_ascii_word_char(low_text[start]) and start > 0 and _is_ascii_word_char(low_text[start - 1]):
        return False
    end = start + length
    if _is_ascii_word_char(low_text[end - 1]) and end < len(low_text) and _is_ascii_word_char(low_text[end]):
        return False
    return True


def analyze_brand_mention(text: str, brand_names: list[str]) -> tuple[bool, int]:
    """在答复正文里找品牌名,返回 (命中, 首次出现字符位置 rank=idx+1),带英文/数字词边界防误报。"""
    low = text.lower()
    best = -1
    for name in brand_names:
        name = name.strip().lower()
        if name == "":
            continue
        offset = 0
        nlen = len(name)
        while offset <= len(low) - nlen:
            idx = low.find(name, offset)
            if idx < 0:
                break
            if _has_brand_word_boundary(low, idx, nlen):
                if best == -1 or idx < best:
                    best = idx
                break
            offset = idx + 1
    if best < 0:
        return False, 0
    return True, best + 1


# ── 截图基操 ────────────────────────────────────────────────────────────────

async def screenshot_full_page(page) -> bytes:
    return await page.screenshot(full_page=True, type="png")


async def screenshot_element(page, selector: str) -> bytes | None:
    """截第一个命中元素;不存在/不可见返回 None(对齐 Go 容错)。"""
    try:
        loc = page.locator(selector).first
        if await loc.count() == 0:
            return None
        return await loc.screenshot(type="png", timeout=2000)
    except Exception:  # noqa: BLE001
        return None


def screenshot_to_base64(b: bytes) -> str:
    if not b:
        return ""
    return base64.b64encode(b).decode("ascii")


# ── 人类节奏输入 / 多级兜底发送 ─────────────────────────────────────────────

async def human_type(page, selector: str, text: str) -> None:
    """真人节奏输入(每字 35-120ms)——用 insert_text 触发 React/Vue 受控 input 事件。"""
    await page.focus(selector)
    for ch in text:
        await page.keyboard.insert_text(ch)
        jitter = 35 + (time.time_ns() % 85)
        await asyncio.sleep(jitter / 1000.0)


class ComposerInputError(RuntimeError):
    """Fail-closed composer input error with a log-safe reason code."""

    def __init__(self, reason_code: str, message: str):
        super().__init__(message)
        self.reason_code = reason_code


def composer_input_failure_reason(exc: BaseException) -> str:
    """Return only a fixed diagnostic code; never include DOM text or values."""
    reason = getattr(exc, "reason_code", "")
    if reason in {
        "state_unavailable_after_clear",
        "contenteditable_not_empty_after_clear",
        "field_not_empty_after_clear",
    }:
        return reason
    return "unexpected_input_error"


async def _wait_empty_composer_remount(
    page,
    selector: str,
    *,
    timeout: float = 1.5,
) -> tuple[str, tuple[str, str]] | None:
    """Wait briefly for an emptied composer replaced by its SPA framework.

    ``wait_first_selector`` records the rule's original selector list on its
    returned ``str`` subclass. That lets this recovery locate only another
    rule-approved, strictly interactable composer; it never falls back to a
    broad contenteditable query. The replacement must independently read back
    empty both before and after focus, otherwise typing stays fail-closed.
    """
    source_selectors = tuple(getattr(selector, "source_selectors", ()))
    if not source_selectors:
        return None

    loop = asyncio.get_event_loop()
    deadline = loop.time() + max(0.0, timeout)
    while loop.time() < deadline:
        remaining = deadline - loop.time()
        try:
            candidate = await wait_first_selector(
                page,
                list(source_selectors),
                min(0.35, remaining),
            )
        except (TimeoutError, asyncio.TimeoutError):
            continue

        observed = await _read_interactable_composer_state(page, candidate)
        if observed is None or _normalize_composer_text(observed[0]) != "":
            await asyncio.sleep(min(0.05, max(0.0, deadline - loop.time())))
            continue
        try:
            await page.focus(candidate)
        except Exception:  # noqa: BLE001 replacement detached again
            continue
        confirmed = await _read_interactable_composer_state(page, candidate)
        if confirmed is not None and _normalize_composer_text(confirmed[0]) == "":
            return candidate, confirmed
    return None


async def human_replace(page, selector: str, text: str) -> str:
    """精确替换输入框内容后再按人类节奏输入。

    Kimi/纳米等平台发送后不清空 contenteditable;二轮若直接 human_type 会把
    引导词追加到首轮问题。键盘清空后逐字输入；普通 field 可用原生
    value setter 兜底，contenteditable/Quill 清空失败则 fail-closed。Slate 等
    SPA 若在可信清空事件后短暂替换 composer，只会在原规则 selector 内有界
    重找一个可交互且仍为空的节点，重新聚焦后再输入。

    返回实际承载输入的唯一 marker selector；没有发生重挂载时即原 selector。
    """
    active_selector = selector
    await page.focus(selector)
    try:
        await page.keyboard.press("ControlOrMeta+A")
        await page.keyboard.press("Backspace")
    except Exception:  # noqa: BLE001 下方仅允许普通 field 使用原生 setter 兜底
        pass

    observed = await _read_composer_state(page, selector)
    if observed is None:
        remounted = await _wait_empty_composer_remount(page, selector)
        if remounted is None:
            raise ComposerInputError(
                "state_unavailable_after_clear",
                "composer state unavailable after trusted clear",
            )
        active_selector, observed = remounted
    actual, kind = observed
    if _normalize_composer_text(actual) != "":
        # Quill/contenteditable 的 DOM 是 Delta 投影，直接改 innerHTML/innerText
        # 会让界面文本与内部状态分裂。受控 Slate 可能先短暂回显旧值再替换成
        # 空节点，因此仍在原规则 selector 内短等一次；始终非空才 fail-closed。
        if kind == "contenteditable":
            remounted = await _wait_empty_composer_remount(page, selector)
            if remounted is None:
                raise ComposerInputError(
                    "contenteditable_not_empty_after_clear",
                    "contenteditable composer did not clear",
                )
            active_selector, observed = remounted
            actual, kind = observed
        if _normalize_composer_text(actual) == "":
            await human_type(page, active_selector, text)
            return active_selector
        clear_script = (
            "(function(){try{var el=document.querySelector(__SEL__);if(!el)return false;el.focus();"
            "if(el.tagName!=='TEXTAREA'&&el.tagName!=='INPUT')return false;"
            "var p=el.tagName==='TEXTAREA'?HTMLTextAreaElement.prototype:HTMLInputElement.prototype;"
            "var d=Object.getOwnPropertyDescriptor(p,'value');if(d&&d.set)d.set.call(el,'');else el.value='';"
            "el.dispatchEvent(new Event('input',{bubbles:true}));el.dispatchEvent(new Event('change',{bubbles:true}));"
            "return true;}catch(e){return false;}})()"
        ).replace("__SEL__", _q(selector))
        await eval_js(page, clear_script)
        cleared = await _read_composer_state(page, selector)
        if cleared is None:
            remounted = await _wait_empty_composer_remount(page, selector)
            if remounted is not None:
                active_selector, cleared = remounted
        if cleared is None or _normalize_composer_text(cleared[0]) != "":
            raise ComposerInputError(
                "field_not_empty_after_clear",
                "field composer did not clear",
            )
    await human_type(page, active_selector, text)
    return active_selector


class _EnterPressUnconfirmed(Exception):
    """真实 Enter 已开始派发但没有可靠返回；必须消费 single-submit latch。"""


class _InputMismatchBeforeSubmit(Exception):
    """实际提交动作前输入读回已变化；尚无发送副作用，必须 fail-closed。"""


class _PreSubmitGuardRejected(Exception):
    """轮次跟踪等发送前门禁未通过；必须与 composer 失配分类。"""


async def _check_before_submit(before_actual) -> None:
    if before_actual is not None and not await before_actual():
        raise _InputMismatchBeforeSubmit


async def _notify_dispatch_started(on_dispatch_started) -> None:
    """Mark the irreversible boundary immediately before the browser action."""
    if on_dispatch_started is not None:
        await on_dispatch_started()


async def press_enter(
    page,
    selector: str,
    before_actual=None,
    on_dispatch_started=None,
) -> bool:
    # 聚焦失败发生在实际按键前，没有提交副作用，可以安全回落下一机制。
    try:
        await page.focus(selector)
    except Exception:  # noqa: BLE001
        return False
    await _check_before_submit(before_actual)
    await _notify_dispatch_started(on_dispatch_started)
    try:
        # 一旦调用 keyboard.press，keydown/keypress/keyup 可能已部分或全部到达页面；
        # 即使随后因导航、上下文销毁或超时抛错，也绝不能再补发 JS Enter。
        await page.keyboard.press("Enter")
    except Exception as exc:  # noqa: BLE001 actual Enter 可能已经到达页面
        raise _EnterPressUnconfirmed from exc
    return True


async def _ensure_react_input_sync(page, selector: str, question: str) -> None:
    # human_replace 已用真实键盘事件逐字输入。若此时 DOM 读回完全一致，绝不能再
    # innerText/value 重写一次：Quill 等富文本编辑器会把脚本变更视为外部 DOM
    # 篡改，显示文本仍正确但内部 Delta/selection 可能已失配，随后点击发送无响应。
    # 只有真实输入未能得到目标值时才使用下面的受控组件兜底，再由调用方最终读回。
    observed = await _read_composer_state(page, selector)
    if observed is None:
        # SPA 重渲染/执行上下文中断时 fail-closed；此处重写一个未知节点可能破坏
        # Quill 内部 Delta，调用方最终读回会阻止实际提交。
        return
    actual, kind = observed
    # contenteditable 无论当前是否匹配都不做 DOM 覆写。匹配时无需修复；
    # 失配时由最终读回 fail-closed，不破坏 Quill Delta/selection。
    if kind == "contenteditable":
        return
    q_json = json.dumps(question, ensure_ascii=False)
    script = (
        "(function(){try{var el=document.querySelector(__SEL__);if(!el)return false;el.focus();var q=__Q__;"
        "if(el.tagName==='TEXTAREA'||el.tagName==='INPUT'){"
        "var proto=el.tagName==='TEXTAREA'?window.HTMLTextAreaElement.prototype:window.HTMLInputElement.prototype;"
        "var setter=Object.getOwnPropertyDescriptor(proto,'value');"
        "if(setter&&setter.set){setter.set.call(el,q);}else{el.value=q;}"
        "el.dispatchEvent(new Event('input',{bubbles:true}));"
        "el.dispatchEvent(new Event('change',{bubbles:true}));return true;}"
        "return false;}catch(e){return false;}})()"
    ).replace("__SEL__", _q(selector)).replace("__Q__", q_json)
    await eval_js(page, script)


def _normalize_composer_text(value: str) -> str:
    """只消除浏览器/编辑器的表示差异，保留问题内部空白与标点语义。"""
    return unicodedata.normalize(
        "NFC",
        (value or "")
        .replace("\r\n", "\n")
        .replace("\r", "\n")
        .replace("\u00a0", " ")
        .replace("\u200b", "")
        .replace("\ufeff", ""),
    ).strip()


async def _input_matches_question(
    page,
    selector: str,
    question: str,
    *,
    require_interactable: bool = False,
) -> bool:
    """发送前权威读回当前输入；节点缺失、脚本失败或值不一致一律 fail-closed。

    ``require_interactable`` is reserved for the irreversible submit boundary.
    It reads both the marker node's current value and strict actionability in a
    single renderer evaluation, so a post-input overlay cannot be bypassed by
    a programmatic click/Enter.
    """
    observed = (
        await _read_interactable_composer_state(page, selector)
        if require_interactable
        else await _read_composer_state(page, selector)
    )
    if observed is None:
        return False
    actual, _kind = observed
    return _normalize_composer_text(actual) == _normalize_composer_text(question)


_COMPOSER_TEXT_VALUE_HELPER_JS = r"""
function composerTextValue(el) {
    // Slate renders its placeholder inside the contenteditable tree, so the
    // editor's innerText is not an authoritative value. Prefer Slate's real
    // text leaves and never count placeholder/zero-width scaffolding.
    if ((el.getAttribute && el.getAttribute('data-slate-editor') || '').toLowerCase() === 'true') {
        var strings = el.querySelectorAll('[data-slate-string]');
        if (strings.length) {
            var parts = [];
            for (var i = 0; i < strings.length; i++) {
                var node = strings[i];
                if (node.closest && node.closest('[data-slate-placeholder]')) continue;
                parts.push(node.textContent || '');
            }
            return parts.join('');
        }
        // During a narrowly timed Slate remount the framework may not have
        // wrapped a newly inserted text node yet. Accept only text outside
        // Slate placeholder/zero-width scaffolding; this keeps the fallback
        // compatible with real keyboard input without trusting innerText.
        var out = [];
        var walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
        var textNode;
        while ((textNode = walker.nextNode())) {
            var parent = textNode.parentElement;
            if (parent && parent.closest &&
                parent.closest('[data-slate-placeholder],[data-slate-zero-width]')) continue;
            out.push(textNode.nodeValue || '');
        }
        return out.join('');
    }
    return typeof el.innerText === 'string' ? el.innerText : el.textContent;
}
"""


async def _read_composer_state(page, selector: str) -> tuple[str, str] | None:
    """一次 evaluate 原子读取输入类型和值，避免两次探测间 SPA 替换节点。"""
    script = (
        "(function(){try{"
        + _COMPOSER_TEXT_VALUE_HELPER_JS
        + "var el=document.querySelector(__SEL__);if(!el)return null;var v;"
        "var kind='';"
        "if(el.tagName==='TEXTAREA'||el.tagName==='INPUT'){v=el.value;kind='field';}"
        "else if(el.isContentEditable){v=composerTextValue(el);kind='contenteditable';}"
        "else{return null;}return {found:true,value:String(v||''),kind:kind};}catch(e){return null;}})()"
    ).replace("__SEL__", _q(selector))
    observed = await eval_js(page, script, default=None)
    if not isinstance(observed, dict) or observed.get("found") is not True:
        return None
    actual = observed.get("value")
    kind = observed.get("kind")
    if not isinstance(actual, str) or kind not in {"field", "contenteditable"}:
        return None
    return actual, kind


_EFFECTIVE_VISIBILITY_HELPER_JS = r"""
        function effectiveVisible(el) {
            if (!el || !el.isConnected) return false;
            // Chromium's native predicate covers CSS visibility, cumulative
            // opacity and content-visibility (including hidden ancestors).
            // Keep the explicit walk below as a fail-closed fallback for older
            // browser builds and for semantic hidden/inert attributes.
            if (typeof el.checkVisibility === 'function') {
                try {
                    if (!el.checkVisibility({
                        opacityProperty:true,
                        visibilityProperty:true,
                        checkOpacity:true,
                        checkVisibilityCSS:true,
                        contentVisibilityAuto:true
                    })) return false;
                } catch(e) {}
            }
            var r=el.getBoundingClientRect(), left=Math.max(0,r.left), top=Math.max(0,r.top);
            var right=Math.min(window.innerWidth||document.documentElement.clientWidth,r.right);
            var bottom=Math.min(window.innerHeight||document.documentElement.clientHeight,r.bottom);
            if (r.width<=0 || r.height<=0 || right<=left || bottom<=top) return false;
            for (var n=el;n&&n.nodeType===1;n=n.parentElement) {
                var cs=getComputedStyle(n), opacity=parseFloat(cs.opacity||'1');
                if (cs.display==='none' || cs.visibility==='hidden' ||
                    cs.visibility==='collapse' || opacity<=0.01 || n.hidden ||
                    (n.getAttribute('aria-hidden')||'').trim().toLowerCase()==='true' ||
                    n.hasAttribute('inert')) return false;
                // Root overflow is propagated to the viewport by CSS. Treating
                // BODY/HTML's own (sometimes zero-height) box as an additional
                // clip incorrectly hides fixed/absolute SPA shells such as
                // DeepSeek's composer even when hit-testing proves it visible.
                if (n!==el && n!==document.body && n!==document.documentElement) {
                    var clips=/(hidden|clip|auto|scroll)/.test(String(cs.overflowX||''))+
                        /(hidden|clip|auto|scroll)/.test(String(cs.overflowY||''));
                    if (clips) {
                        var ar=n.getBoundingClientRect();
                        left=Math.max(left,ar.left); top=Math.max(top,ar.top);
                        right=Math.min(right,ar.right); bottom=Math.min(bottom,ar.bottom);
                        if (right<=left || bottom<=top) return false;
                    }
                }
            }
            return true;
        }
"""


_EFFECTIVE_ACTIONABILITY_HELPER_JS = r"""
        function effectiveActionable(el) {
            if (!effectiveVisible(el)) return false;
            try {
                if (el.disabled || el.hasAttribute('disabled') ||
                    (el.matches && el.matches(':disabled'))) return false;
                var left=0, top=0;
                var right=window.innerWidth||document.documentElement.clientWidth;
                var bottom=window.innerHeight||document.documentElement.clientHeight;
                for (var n=el;n&&n.nodeType===1;n=n.parentElement) {
                    var cs=getComputedStyle(n);
                    if (cs.pointerEvents==='none' || n.hasAttribute('inert') ||
                        (n.getAttribute('aria-disabled')||'').trim().toLowerCase()==='true') return false;
                    var nr=n.getBoundingClientRect();
                    var rootNode=(n===document.body || n===document.documentElement);
                    if (n===el || (!rootNode &&
                        (/(hidden|clip|auto|scroll)/.test(String(cs.overflowX||'')) ||
                         /(hidden|clip|auto|scroll)/.test(String(cs.overflowY||''))))) {
                        left=Math.max(left,nr.left); top=Math.max(top,nr.top);
                        right=Math.min(right,nr.right); bottom=Math.min(bottom,nr.bottom);
                    }
                    if (right<=left || bottom<=top) return false;
                }
                var xs=[0.5,0.2,0.8], ys=[0.5,0.2,0.8];
                for (var i=0;i<xs.length;i++) {
                    for (var j=0;j<ys.length;j++) {
                        var x=left+(right-left)*xs[i], y=top+(bottom-top)*ys[j];
                        var hits=(typeof document.elementsFromPoint==='function')
                            ? document.elementsFromPoint(x,y)
                            : [document.elementFromPoint(x,y)];
                        var hit=hits&&hits.length ? hits[0] : null;
                        if (hit && (hit===el || el.contains(hit))) return true;
                    }
                }
            } catch(e) {}
            return false;
        }
"""


_SEND_BUTTON_INTERACTABLE_JS = r"""(el) => {
    try {
""" + _EFFECTIVE_VISIBILITY_HELPER_JS + r"""
""" + _EFFECTIVE_ACTIONABILITY_HELPER_JS + r"""
        if (!effectiveActionable(el)) return false;
        if (el.disabled || el.readOnly || el.hasAttribute('inert') ||
            (el.closest && el.closest('[inert]'))) return false;
        if ((el.getAttribute('aria-disabled') || '').toLowerCase()==='true') return false;
        if ((el.getAttribute('data-disabled') || '').toLowerCase()==='true') return false;
        // 很多 SPA（包括腾讯元宝）用 <a class="...disabled..."> 充当按钮，
        // 没有原生 disabled 属性。此类节点不能被 force click 当作可发送态。
        var classTokens = String(el.className || '').split(/\s+/);
        for (var i=0;i<classTokens.length;i++) {
            var token=classTokens[i];
            if (/(^|[-_])not[-_]disabled([-_]|$)/i.test(token)) continue;
            if (/(^|[-_])disabled([-_]|$)/i.test(token)) return false;
        }
        return true;
    } catch(e) { return false; }
}"""


async def _send_locator_is_interactable(locator) -> bool:
    """JS dispatcher/CDP click 共用的发送按钮可交互谓词。"""
    try:
        if not await locator.is_visible():
            return False
        return bool(await locator.evaluate(_SEND_BUTTON_INTERACTABLE_JS))
    except Exception:  # noqa: BLE001 SPA 重渲染导致节点消失则视为不可交互
        return False


async def _first_interactable_send_locator(page, selectors: list[str]):
    """按 selector 优先级与 DOM 顺序返回首个可交互发送按钮。"""
    for selector in selectors:
        try:
            locator = page.locator(selector)
            count = await locator.count()
        except Exception:  # noqa: BLE001
            continue
        for index in range(count):
            candidate = locator.nth(index)
            if await _send_locator_is_interactable(candidate):
                return selector, candidate
    return None


async def _first_actionable_send_locator(page, selectors: list[str]):
    """CDP 真实 click 前只用 trial 做 actionability;不可点节点可安全继续后选。"""
    for selector in selectors:
        try:
            locator = page.locator(selector)
            count = await locator.count()
        except Exception:  # noqa: BLE001
            continue
        for index in range(count):
            candidate = locator.nth(index)
            if not await _send_locator_passes_trial(candidate):
                continue
            return selector, candidate
    return None


async def _send_locator_passes_trial(locator) -> bool:
    """Side-effect-free final actionability check for a trusted browser click."""
    if not await _send_locator_is_interactable(locator):
        return False
    try:
        await locator.click(button="left", timeout=1500, trial=True)
    except Exception:  # noqa: BLE001 trial never dispatches click
        return False
    return True


async def _wait_for_send_button_enabled(page, send_sels: list[str], max_wait: float) -> str:
    if not send_sels:
        return "btn_wait: no_selectors"
    loop = asyncio.get_event_loop()
    deadline = loop.time() + max_wait
    start = loop.time()
    while loop.time() < deadline:
        found = await _first_interactable_send_locator(page, send_sels)
        hit = found[0] if found else ""
        if hit:
            return f"btn_wait: enabled in {int((loop.time()-start)*1000)}ms selector={hit}"
        await asyncio.sleep(0.15)
    return f"btn_wait: all_disabled after {int((loop.time()-start)*1000)}ms"


class _DispatchClickUnconfirmed(Exception):
    """真实 JS click 已开始，但浏览器没有可靠返回；必须消费 single-submit latch。"""

    def __init__(self, selector: str):
        super().__init__(selector)
        self.selector = selector


_DISPATCH_CLICK_JS = r"""(el) => {
    var sendButtonInteractable = """ + _SEND_BUTTON_INTERACTABLE_JS + r""";
    // Recheck and click in the same renderer task. A modal/disabled transition
    // after the Python guard can never be bypassed by the programmatic click.
    if (!sendButtonInteractable(el)) return false;
    var r = el.getBoundingClientRect();
    var cx = r.left + r.width / 2, cy = r.top + r.height / 2;
    var o = { bubbles: true, cancelable: true, view: window, button: 0, clientX: cx, clientY: cy };
    var po = { bubbles: true, cancelable: true, view: window, button: 0, clientX: cx, clientY: cy, pointerId: 1, pointerType: 'mouse', isPrimary: true };
    function P(t){ try { el.dispatchEvent(new PointerEvent(t, po)); } catch(e){} }
    function M(t){ try { el.dispatchEvent(new MouseEvent(t, o)); } catch(e){} }
    P('pointerover'); M('mouseover');
    P('pointerdown'); M('mousedown');
    P('pointerup'); M('mouseup');
    // 只调用一次原生 click；一旦进入本 evaluate，调用方即视为已经尝试发送。
    el.click();
    return true;
}"""


async def _dispatch_click_first_visible(
    page,
    selectors: list[str],
    before_actual=None,
    on_dispatch_started=None,
) -> str:
    """无副作用定位首个按钮，再且仅再对该节点执行一次 JS click。

    locator.evaluate 可能在 click 已送达页面后因导航或执行上下文销毁而抛错。此时不能
    返回空串继续 CDP/Enter，而要显式报告“已尝试但未确认”，由调用方消费提交锁。
    """
    found = await _first_interactable_send_locator(page, selectors)
    if not found:
        return ""
    selector, locator = found
    await _check_before_submit(before_actual)
    # ``before_actual`` may itself trigger a React render, login overlay, or
    # disabled state. Revalidate after that await and before consuming the
    # dispatch latch; failure is a terminal pre-dispatch guard rejection.
    if not await _send_locator_is_interactable(locator):
        raise _PreSubmitGuardRejected
    await _notify_dispatch_started(on_dispatch_started)
    try:
        clicked = await locator.evaluate(_DISPATCH_CLICK_JS)
    except Exception as exc:  # noqa: BLE001 actual click 可能已经到达页面
        raise _DispatchClickUnconfirmed(selector) from exc
    if clicked is not True:
        # The atomic renderer recheck rejected a still later race. The latch is
        # already consumed because the evaluate crossed the irreversible
        # boundary; report unconfirmed so no fallback can duplicate a send.
        raise _DispatchClickUnconfirmed(selector)
    return selector


async def _dispatch_enter_keydown(
    page,
    input_sel: str,
    before_actual=None,
    on_dispatch_started=None,
) -> bool:
    await _check_before_submit(before_actual)
    await _notify_dispatch_started(on_dispatch_started)
    script = (
        "(function(){try{var el=document.querySelector(__SEL__);if(!el)return false;el.focus();"
        "var mk=function(type){return new KeyboardEvent(type,{key:'Enter',code:'Enter',keyCode:13,which:13,charCode:13,bubbles:true,cancelable:true});};"
        "el.dispatchEvent(mk('keydown'));el.dispatchEvent(mk('keypress'));el.dispatchEvent(mk('keyup'));return true;}catch(e){return false;}})()"
    ).replace("__SEL__", _q(input_sel))
    return await eval_bool(page, script)


async def _is_input_cleared(page, selector: str) -> bool:
    script = (
        "(function(){try{"
        + _COMPOSER_TEXT_VALUE_HELPER_JS
        + "var el=document.querySelector(__SEL__);if(!el)return true;var v='';"
        "if(el.tagName==='TEXTAREA'||el.tagName==='INPUT'){v=el.value||'';}else{v=composerTextValue(el)||'';}"
        "return (v||'').replace(/\\s+/g,'').trim()==='';}catch(e){return false;}})()"
    ).replace("__SEL__", _q(selector))
    return await eval_bool(page, script)


async def try_send_with_fallback(
    page,
    input_sel: str,
    send_sels: list[str],
    question: str,
    input_clears: bool,
    send_strategy: str = "",
    before_actual_send=None,
    on_dispatch_started=None,
) -> str:
    """带 single-submit latch 的多级发送。

    只有某机制在发送前抛错/找不到目标时才尝试下一机制;任一 click/Enter 无异常发出后立即锁定,
    输入框未及时清空只返回 sent_unconfirmed,由后续本轮回答游标判断是否真正成功,绝不自动重发。

    send_strategy=cdp_enter 时聚焦输入框并最多发送一次可信 Enter，不进入任何 click 回落；
    send_strategy=cdp_click 时先做无副作用 DOM 可见/启用/hit-test 筛选，门禁后再以
    Playwright trial 复核首个候选并最多调用一次非 force 的可信 click。真实 click 一经调用
    （无论成功或抛错）即消费 latch；只有 DOM 筛选未找到候选时才回落 JS/Enter。
    空值或未知值保持原有 JS dispatch -> CDP trial/click -> Enter 顺序。
    初始校准后以及每个真实 JS click/CDP click/keyboard Enter/JS Enter 紧邻执行前均精确读回，
    防止受控编辑器在按钮等待或回落期间把本轮问题回滚为旧值。
    """
    mismatch_note = (
        "FAILED_INPUT_MISMATCH: 发送前输入读回与本轮 question 不一致,未尝试发送"
    )
    guard_note = (
        "FAILED_PRE_SUBMIT_GUARD: 发送前轮次跟踪门禁未通过,未尝试发送"
    )

    async def input_still_exact() -> bool:
        return await _input_matches_question(page, input_sel, question)

    send_boundary_armed = False

    async def ready_to_submit() -> bool:
        nonlocal send_boundary_armed
        if not send_boundary_armed and before_actual_send is not None:
            if not await before_actual_send():
                raise _PreSubmitGuardRejected
            send_boundary_armed = True
        # tracker 基线/arm 之后，以一次 renderer evaluation 原子复核唯一
        # marker composer 的有效可交互性和值。输入后才出现的通用浮层/验证码
        # 即使没有登录文案，也不能被 force click 或程序化 Enter 穿透。
        return await _input_matches_question(
            page,
            input_sel,
            question,
            require_interactable=True,
        )

    await _ensure_react_input_sync(page, input_sel, question)
    if not await input_still_exact():
        # 读回不一致说明可能仍残留首轮问题。此状态明确发生在所有实际发送机制之前，
        # 返回专用失败码，让清空型/非清空型平台都立即终止且不得进入任何后备发送。
        return mismatch_note
    await asyncio.sleep(0.3)  # 0a' 给 React 一拍提交 state 再点发送
    prefer_cdp_enter = (send_strategy or "").strip().lower() == "cdp_enter"
    prefer_cdp_click = (send_strategy or "").strip().lower() == "cdp_click"
    enabled_note = (
        "btn_wait: skipped_for_cdp_enter"
        if prefer_cdp_enter
        else await _wait_for_send_button_enabled(page, send_sels, 2.0)
    )

    async def cleared() -> bool:
        return await _is_input_cleared(page, input_sel)

    def soft(via: str, sel: str, reason: str = "input_not_cleared") -> str:
        if sel:
            return (
                f"sent_unconfirmed via {via} selector={sel} reason={reason} | "
                f"{enabled_note}"
            )
        return f"sent_unconfirmed via {via} reason={reason} | {enabled_note}"

    # 规则显式要求可信 Enter：元宝 Quill 明确提示 Shift+Enter 换行，因此 Enter 是
    # 平台原生提交手势。focus 后由 press_enter 紧邻实际按键再次读回输入；按键调用
    # 一经开始即消费 latch，成功、异常或未清空都禁止回落 click/JS Enter。
    if prefer_cdp_enter:
        try:
            enter_sent = await press_enter(
                page,
                input_sel,
                before_actual=ready_to_submit,
                on_dispatch_started=on_dispatch_started,
            )
        except _PreSubmitGuardRejected:
            return guard_note
        except _InputMismatchBeforeSubmit:
            return mismatch_note
        except _EnterPressUnconfirmed:
            return soft("cdp_enter", "", "exception")
        if not enter_sent:
            return (
                "FAILED: cdp_enter 聚焦输入框失败,未尝试发送且不进入其他发送机制 | "
                + enabled_note
            )
        await asyncio.sleep(0.8)
        if await cleared():
            return f"ok via cdp_enter | {enabled_note}"
        return soft("cdp_enter", "")

    # 规则显式要求可信 click：初筛后仍须在轮次门禁之后重跑 strict actionability
    # 与 Playwright trial；实际 click 不使用 force，避免穿透刚出现的遮挡或禁用态。
    # actual 一旦调用即消费 latch，异常也可能意味着事件已到达页面，禁止任何重发。
    if prefer_cdp_click:
        found = await _first_interactable_send_locator(page, send_sels)
        if found:
            send_sel, loc = found
            try:
                if not await ready_to_submit():
                    return mismatch_note
            except _PreSubmitGuardRejected:
                return guard_note
            if not await _send_locator_passes_trial(loc):
                return guard_note
            await _notify_dispatch_started(on_dispatch_started)
            try:
                await loc.click(button="left", timeout=1500, no_wait_after=True)
            except Exception:  # noqa: BLE001 actual 可能已到达页面，禁止任何重发
                return soft("cdp_click", send_sel, "exception")
            await asyncio.sleep(0.8)
            if await cleared():
                return f"ok via cdp_click selector={send_sel} | {enabled_note}"
            return soft("cdp_click", send_sel)

    # 默认第 1 级 / cdp_click DOM 筛选无候选后的安全回落：JS dispatchEvent 序列点击。
    try:
        hit = await _dispatch_click_first_visible(
            page,
            send_sels,
            before_actual=ready_to_submit,
            on_dispatch_started=on_dispatch_started,
        )
    except _PreSubmitGuardRejected:
        return guard_note
    except _InputMismatchBeforeSubmit:
        return mismatch_note
    except _DispatchClickUnconfirmed as exc:
        return soft("dispatch_click", exc.selector, "exception")
    if hit:
        await asyncio.sleep(0.8)
        if await cleared():
            return f"ok via dispatch_click selector={hit} | {enabled_note}"
        return soft("dispatch_click", hit)
    # 默认第 2 级：CDP trial + Click。显式优先策略不进入此路径。
    if not prefer_cdp_click:
        found = await _first_actionable_send_locator(page, send_sels)
        if found:
            send_sel, loc = found
            try:
                if not await ready_to_submit():
                    return mismatch_note
            except _PreSubmitGuardRejected:
                return guard_note
            # The first trial preceded ``ready_to_submit``. Repeat it after the
            # guard because that await can dynamically cover/disable the node.
            if not await _send_locator_passes_trial(loc):
                return guard_note
            await _notify_dispatch_started(on_dispatch_started)
            try:
                # no_wait_after 避免导航等待误报;但真实 click 一经调用就必须消费 latch。
                await loc.click(button="left", timeout=1500, no_wait_after=True)
            except Exception:  # noqa: BLE001
                return soft("cdp_click", send_sel, "exception")
            else:
                await asyncio.sleep(0.8)
                if await cleared():
                    return f"ok via cdp_click selector={send_sel} | {enabled_note}"
                return soft("cdp_click", send_sel)
    # 3. Enter
    try:
        enter_sent = await press_enter(
            page,
            input_sel,
            before_actual=ready_to_submit,
            on_dispatch_started=on_dispatch_started,
        )
    except _PreSubmitGuardRejected:
        return guard_note
    except _InputMismatchBeforeSubmit:
        return mismatch_note
    except _EnterPressUnconfirmed:
        return soft("cdp_enter", "", "exception")
    if enter_sent:
        await asyncio.sleep(0.8)
        if await cleared():
            return f"ok via cdp_enter | {enabled_note}"
        return soft("cdp_enter", "")
    # 4. JS dispatch Enter keydown
    try:
        js_enter_sent = await _dispatch_enter_keydown(
            page,
            input_sel,
            before_actual=ready_to_submit,
            on_dispatch_started=on_dispatch_started,
        )
    except _PreSubmitGuardRejected:
        return guard_note
    except _InputMismatchBeforeSubmit:
        return mismatch_note
    if js_enter_sent:
        await asyncio.sleep(0.8)
        if await cleared():
            return f"ok via js_enter | {enabled_note}"
        return soft("js_enter", "")
    return (
        "FAILED: 四级兜底全部失败,输入框始终保留 question 文本(发送键 selector 可能失效/平台改版) | "
        + enabled_note
    )


# ── URL / 选择器 / captcha 工具 ─────────────────────────────────────────────

async def current_url(page) -> str:
    """读 location.href 实时值(SPA pushState 后准确)。"""
    try:
        u = await page.evaluate("location.href")
        if isinstance(u, str) and u:
            return u
    except Exception:  # noqa: BLE001
        pass
    try:
        return page.url
    except Exception:  # noqa: BLE001
        return ""


async def is_on_login_page(page) -> bool:
    cur = await current_url(page)
    if not cur:
        return False
    try:
        path = (urlsplit(cur).path or "").lower()
    except (TypeError, ValueError):
        return False
    segments = {segment for segment in path.split("/") if segment}
    return bool(segments & {"login", "sign_in", "passport"})


async def has_selector(page, selector: str) -> bool:
    try:
        return await page.query_selector(selector) is not None
    except Exception:  # noqa: BLE001
        return False


async def has_any_selector(page, selectors: list[str]) -> bool:
    for sel in selectors:
        if await has_selector(page, sel):
            return True
    return False


_VISIBLE_NODE_JS = r"""(el) => {
    try {
""" + _EFFECTIVE_VISIBILITY_HELPER_JS + r"""
        return effectiveVisible(el);
    } catch(e) { return false; }
}"""


async def has_visible_selector(page, selector: str) -> bool:
    """Return true only for a selector with an effectively visible node."""
    try:
        locator = page.locator(selector)
        count = await locator.count()
    except Exception:  # noqa: BLE001 renderer/navigation transition
        return False
    for index in range(count):
        candidate = locator.nth(index)
        try:
            if await candidate.is_visible() and await candidate.evaluate(
                _VISIBLE_NODE_JS
            ):
                return True
        except Exception:  # noqa: BLE001 SPA can detach a matched node at any time
            continue
    return False


_INPUT_INTERACTABLE_JS = r"""(el) => {
    try {
""" + _EFFECTIVE_VISIBILITY_HELPER_JS + r"""
""" + _EFFECTIVE_ACTIONABILITY_HELPER_JS + r"""
        if(!effectiveActionable(el))return false;
        if(el.disabled||el.readOnly||el.hasAttribute('inert')||
           (el.closest&&el.closest('[inert]')))return false;
        if((el.getAttribute('aria-disabled')||'').toLowerCase()==='true')return false;
        var tag=(el.tagName||'').toUpperCase();
        var editable=false;
        if(tag==='TEXTAREA')editable=true;
        else if(tag==='INPUT'){
            var type=(el.getAttribute('type')||'text').toLowerCase();
            // A broad platform selector must never turn a search field into the
            // chat composer. Metric rules may use an input only when it is a
            // normal text control.
            editable=(type===''||type==='text');
        } else {
            // role=textbox alone is only accessibility metadata; keyboard input
            // is safe solely when the browser confirms actual editability.
            editable=!!el.isContentEditable;
        }
        if(!editable)return false;
        if(el.matches&&!el.matches(':read-write'))return false;
        return true;
    } catch(e) { return false; }
}"""


async def _read_interactable_composer_state(
    page, selector: str
) -> tuple[str, str] | None:
    """Atomically read a unique marker composer only while it is actionable."""
    script = (
        "(el) => {try{var inputInteractable="
        + _INPUT_INTERACTABLE_JS
        + ";"
        + _COMPOSER_TEXT_VALUE_HELPER_JS
        + "if(!inputInteractable(el))return null;var v;var kind='';"
        "if(el.tagName==='TEXTAREA'||el.tagName==='INPUT'){v=el.value;kind='field';}"
        "else if(el.isContentEditable){v=composerTextValue(el);kind='contenteditable';}"
        "else{return null;}return {found:true,value:String(v||''),kind:kind};"
        "}catch(e){return null;}}"
    )
    try:
        # The data-geo-active-input marker is unique. Locator.evaluate is
        # strict, so a detached or duplicated marker fails closed.
        observed = await page.locator(selector).evaluate(script)
    except Exception:  # noqa: BLE001 SPA/overlay transition
        return None
    if not isinstance(observed, dict) or observed.get("found") is not True:
        return None
    actual = observed.get("value")
    kind = observed.get("kind")
    if not isinstance(actual, str) or kind not in {"field", "contenteditable"}:
        return None
    return actual, kind


async def _input_locator_is_interactable(locator) -> bool:
    try:
        if not await locator.is_visible():
            return False
        return bool(await locator.evaluate(_INPUT_INTERACTABLE_JS))
    except Exception:  # noqa: BLE001 SPA 重渲染中节点可随时被替换
        return False


async def has_interactable_input(page, selectors: list[str]) -> bool:
    """被动判定是否已有可见、真实可编辑的 composer，不聚焦、不输入、不派发。"""
    for selector in selectors:
        try:
            locator = page.locator(selector)
            count = await locator.count()
        except Exception:  # noqa: BLE001
            continue
        for index in range(count):
            if await _input_locator_is_interactable(locator.nth(index)):
                return True
    return False


async def _mark_first_interactable_input(page, selectors: list[str]) -> str:
    """标记并返回首个可见、可编辑输入节点的唯一 selector;隐藏旧 composer 必须跳过。"""
    marker = f"geo-input-{time.time_ns()}"
    marker_selector = f'[data-geo-active-input="{marker}"]'
    for selector in selectors:
        try:
            locator = page.locator(selector)
            count = await locator.count()
        except Exception:  # noqa: BLE001
            continue
        for index in range(count):
            try:
                candidate = locator.nth(index)
                if not await _input_locator_is_interactable(candidate):
                    continue
                # Apply the unique marker node-locally. If the SPA detached the
                # already-validated candidate, evaluate fails and the next
                # candidate/poll is considered.
                marked = await candidate.evaluate(
                    "(el, marker) => {"
                    "if(!el.isConnected)return false;"
                    "el.setAttribute('data-geo-active-input',marker);return true;}",
                    marker,
                )
                if marked:
                    return marker_selector
            except Exception:  # noqa: BLE001 节点在 SPA 重渲染中消失则继续找下一个
                continue
    return ""


class _MarkedInputSelector(str):
    """Unique DOM marker plus its rule-approved selector provenance."""

    def __new__(cls, value: str, source_selectors: list[str]):
        marked = super().__new__(cls, value)
        marked.source_selectors = tuple(source_selectors)
        return marked


async def wait_first_selector(page, selectors: list[str], timeout: float) -> str:
    """多 selector 候选轮询,返回首个可见可编辑节点的唯一标记 selector。"""
    loop = asyncio.get_event_loop()
    deadline = loop.time() + timeout
    while loop.time() < deadline:
        hit = await _mark_first_interactable_input(page, selectors)
        if hit:
            return _MarkedInputSelector(hit, selectors)
        await asyncio.sleep(0.3)
    raise TimeoutError(f"none of {len(selectors)} selectors matched within {timeout}s")


# ── PrepareStep 执行 ────────────────────────────────────────────────────────

async def run_prepare_step(page, step) -> None:
    """执行一条 prepare 步骤(click_by_text / click / hover / wait_ms / eval)。单步失败不抛(对齐 Ask 容错)。"""
    action = step.action
    try:
        if action == "click_by_text":
            await _click_by_text(page, step.texts, step.ensure_active)
        elif action == "click":
            loc = page.locator(step.selector).first
            await loc.click(button="left", timeout=15000)
        elif action == "hover":
            await _hover_reveal_toolbar(page, step.selector)
        elif action == "wait_ms":
            dur = step.value if step.value > 0 else 200
            await asyncio.sleep(dur / 1000.0)
        elif action == "eval":
            await eval_js(page, step.script)
    except Exception as exc:  # noqa: BLE001
        _log.debug("prepare step failed", extra={"fields": {"action": action, "err": str(exc)}})


_CLICK_BY_TEXT_JS = r"""(function(){
    try {
""" + _EFFECTIVE_VISIBILITY_HELPER_JS + r"""
""" + _EFFECTIVE_ACTIONABILITY_HELPER_JS + r"""
        var actionable = function(el){
            try {
                return effectiveActionable(el);
            } catch(e){ return false; }
        };
        var clickableSelf = function(el){
            try {
                if (el.tagName === 'BUTTON' || el.tagName === 'A') return true;
                if (el.getAttribute && el.getAttribute('role') === 'button') return true;
                if (getComputedStyle(el).cursor === 'pointer') return true;
            } catch(e){}
            return false;
        };
        function findClickableByText(textList) {
            var nodes = document.querySelectorAll('button, div[role="button"], span[role="button"], a, label, span, div');
            var norm = function(s){ return (s||'').replace(/\s+/g,'').trim(); };
            var targets = textList.map(norm);
            var pickId = function(el){ if(!el.id) el.id = '__geo_' + Math.random().toString(36).slice(2,8); return '#' + el.id; };
            for (var i=0;i<nodes.length;i++) {
                var n = nodes[i];
                if (!actionable(n)) continue;
                if (n.children && n.children.length > 4) continue;
                var t = norm(n.innerText || '');
                if (!t) continue;
                var hit = false;
                for (var j=0;j<targets.length;j++) {
                    if (t === targets[j] || (t.indexOf(targets[j]) >= 0 && t.length < targets[j].length + 6)) { hit = true; break; }
                }
                if (!hit) continue;
                var clk = n.closest('button,[role="button"],a') || (clickableSelf(n) ? n : null);
                if (clk && actionable(clk)) return pickId(clk);
            }
            return null;
        }
        var sel = findClickableByText(__TEXTS__);
        if (!sel) return false;
        var el = document.querySelector(sel);
        if (!el || !clickableSelf(el) || !actionable(el)) return false;
        if (__ENSURE__) {
            if (el.getAttribute('aria-pressed') === 'true') return true;
            if (el.getAttribute('aria-checked') === 'true') return true;
            var inp = (el.tagName === 'INPUT') ? el : (el.querySelector && el.querySelector('input[type="checkbox"], input[type="radio"]'));
            if (inp && inp.checked) return true;
            if (el.querySelector && el.querySelector('[aria-checked="true"]')) return true;
            var cls = (el.className || '') + ' ' + (el.parentElement ? (el.parentElement.className||'') : '');
            if (/active|selected|primary|checked/i.test(cls)) return true;
        }
        try { el.scrollIntoView({block:'center', inline:'center'}); } catch(e){}
        var br = el.getBoundingClientRect();
        var opts = { bubbles:true, cancelable:true, view:window, button:0, clientX: br.left + br.width/2, clientY: br.top + br.height/2 };
        var popts = {}; for (var k in opts) popts[k] = opts[k];
        popts.pointerId = 1; popts.pointerType = 'mouse'; popts.isPrimary = true;
        try { el.dispatchEvent(new PointerEvent('pointerover', popts)); } catch(e){}
        try { el.dispatchEvent(new PointerEvent('pointerdown', popts)); } catch(e){}
        el.dispatchEvent(new MouseEvent('mousedown', opts));
        try { el.dispatchEvent(new PointerEvent('pointerup', popts)); } catch(e){}
        el.dispatchEvent(new MouseEvent('mouseup', opts));
        try { el.click(); } catch(e){}
        return true;
    } catch(e) { return false; }
})()"""


async def _click_by_text(page, texts: list[str], ensure_active: bool) -> None:
    script = _CLICK_BY_TEXT_JS.replace("__TEXTS__", _arr(texts)).replace(
        "__ENSURE__", "true" if ensure_active else "false"
    )
    await eval_js(page, script)


_HOVER_POINT_JS = r"""(function(){
    try {
        var els = document.querySelectorAll(__SEL__);
        if (!els.length) return '';
        var el = els[els.length-1];
        try { el.scrollIntoView({block:'end', inline:'nearest'}); } catch(e){}
        var r = el.getBoundingClientRect();
        var vw = window.innerWidth, vh = window.innerHeight;
        var x = Math.max(8, Math.min(vw - 8, r.left + Math.min(r.width / 2, 200)));
        var composerGuard = 140;
        try {
            var comp = document.querySelector('textarea.semi-input-textarea, [data-testid="chat_input_input"], #flow-end-msg-send, [class*="composer"], form [contenteditable="true"]');
            if (comp) {
                var cr = comp.getBoundingClientRect();
                if (cr && cr.height > 0 && cr.top > vh * 0.3 && cr.top < vh) {
                    composerGuard = Math.max(90, Math.min(280, (vh - cr.top) + 16));
                }
            }
        } catch(e){}
        var y = Math.min(r.bottom - 12, vh - composerGuard);
        y = Math.max(r.top + 8, y);
        y = Math.max(8, Math.min(vh - 12, y));
        return JSON.stringify({x: Math.round(x), y: Math.round(y)});
    } catch(e){ return ''; }
})()"""


async def _hover_reveal_toolbar(page, selector: str) -> None:
    """真实 CDP 鼠标 hover 到末位匹配元素(触发 hover 才挂载的工具栏)。"""
    script = _HOVER_POINT_JS.replace("__SEL__", _q(selector))
    raw = await eval_str(page, script)
    if not raw.strip():
        return
    try:
        pt = json.loads(raw)
    except json.JSONDecodeError:
        return
    cdp = await _cdp(page)
    # 两步移动(先上方 30px 再目标点)触发 hover-intent
    try:
        await cdp.send(
            "Input.dispatchMouseEvent",
            {"type": "mouseMoved", "x": pt["x"], "y": pt["y"] - 30, "button": "none"},
        )
        await asyncio.sleep(0.09)
        await cdp.send(
            "Input.dispatchMouseEvent",
            {"type": "mouseMoved", "x": pt["x"], "y": pt["y"], "button": "none"},
        )
    except Exception:  # noqa: BLE001
        pass


async def detect_captcha(page, captcha_cfg) -> bool:
    """captcha 检测:命中任一可见 selector 或可见正文关键字。"""
    selectors = captcha_cfg.selectors
    keywords = captcha_cfg.keywords
    if not selectors and not keywords:
        return False
    for sel in selectors:
        if await has_visible_selector(page, sel):
            return True
    if keywords:
        body = await eval_str(page, _VISIBLE_BODY_TEXT_JS)
        for kw in keywords:
            if kw in body:
                return True
    return False


_VISIBLE_BODY_TEXT_JS = (
    r"""(function(){try{
"""
    + _EFFECTIVE_VISIBILITY_HELPER_JS
    + r"""
        if(!document.body)return '';
        var parts=[], total=0, walker=document.createTreeWalker(document.body,4);
        while(walker.nextNode() && total<20000){
            var node=walker.currentNode, raw=String(node.nodeValue||'');
            if(!raw.trim() || !node.parentElement || !effectiveVisible(node.parentElement))continue;
            var range=document.createRange(); range.selectNodeContents(node);
            var r=range.getBoundingClientRect();
            var left=Math.max(0,r.left), top=Math.max(0,r.top);
            var right=Math.min(window.innerWidth||document.documentElement.clientWidth,r.right);
            var bottom=Math.min(window.innerHeight||document.documentElement.clientHeight,r.bottom);
            if(r.width<=0 || r.height<=0 || right<=left || bottom<=top)continue;
            parts.push(raw); total+=raw.length;
        }
        return parts.join(' ').slice(0,20000);
    }catch(e){return '';}})()"""
)


# ── 截图分发(含 tall_element 撑高 CDP viewport)──────────────────────────────

_DOUBAO_MAIN_SCROLLER = "[data-geo-main-scroller]"


async def capture(page, sc) -> bytes | None:
    """按 ScreenshotConfig.mode 分发截图(对齐 RuleProber.capture)。"""
    mode = sc.mode
    if mode == "element":
        if sc.selector == "":
            return await screenshot_full_page(page)
        return await screenshot_element(page, sc.selector)
    if mode == "tall_element":
        return await capture_tall_element(page, sc)
    if mode == "long_expand":
        return await capture_long_expand(page, sc)
    # fullpage / "" / 未知
    return await screenshot_full_page(page)


async def _set_viewport(page, w: int, h: int) -> None:
    await page.set_viewport_size({"width": int(w), "height": int(h)})


async def capture_tall_element(page, sc) -> bytes:
    """撑高 CDP viewport → height:100% 滚动容器自然长到容纳全文 → 截 CropSelector 容器(千问/元宝)。"""
    sel = sc.crop_selector.strip()
    if sel == "":
        return await screenshot_full_page(page)

    orig_vp = page.viewport_size or {"width": 1280, "height": 800}

    if sc.expand_css:
        inject = (
            "(function(){try{var s=document.createElement('style');s.id='__geo_tall_expand__';"
            "s.textContent=__CSS__;document.head.appendChild(s);return true;}catch(e){return false;}})()"
        ).replace("__CSS__", _q(sc.expand_css))
        await eval_js(page, inject)

    # 先滚到底触发懒加载
    await eval_js(
        page,
        ("(function(){try{var el=document.querySelector(__SEL__);if(el)el.scrollTop=el.scrollHeight;}catch(e){}})()").replace(
            "__SEL__", _q(sel)
        ),
    )
    await asyncio.sleep(0.4)

    w, h = 1280, 2000
    measure = (
        "(function(){var el=document.querySelector(__SEL__);var iw=window.innerWidth||1280;"
        "if(!el)return iw*100000;var r=el.getBoundingClientRect();var top=r.top>0?r.top:0;"
        "var hh=Math.ceil(el.scrollHeight+top+240);return iw*100000+hh;})()"
    ).replace("__SEL__", _q(sel))
    v = await eval_int(page, measure)
    if v > 0:
        w = v // 100000
        h = v % 100000
    if w < 320:
        w = 1280
    if h < 800:
        h = 800
    if h > 20000:
        h = 20000  # 防 OOM 上限

    try:
        await _set_viewport(page, w, h)
        await asyncio.sleep(0.9)
        await eval_js(
            page,
            ("(function(){try{var el=document.querySelector(__SEL__);if(el){el.scrollTop=el.scrollHeight;}}catch(e){}})()").replace(
                "__SEL__", _q(sel)
            ),
        )
        await asyncio.sleep(0.3)
        await eval_js(
            page,
            ("(function(){try{var el=document.querySelector(__SEL__);if(el){el.scrollTop=0;}}catch(e){}})()").replace(
                "__SEL__", _q(sel)
            ),
        )
        await asyncio.sleep(0.2)
        clip = await _compute_crop_clip(page, sel)
        return await _capture_viewport(page, clip)
    finally:
        try:
            await _set_viewport(page, orig_vp["width"], orig_vp["height"])
        except Exception:  # noqa: BLE001
            pass
        if sc.expand_css:
            await eval_js(
                page,
                "(function(){var s=document.getElementById('__geo_tall_expand__');if(s&&s.parentNode)s.parentNode.removeChild(s);})()",
            )


async def capture_long_expand(page, sc) -> bytes:
    """虚拟列表型(豆包/DeepSeek):注 expandCSS + (可选 print media) + 撑 viewport + flatten + clip 截长图。"""
    media_emulated = False
    cdp = await _cdp(page)
    if sc.emulate_print:
        try:
            await cdp.send("Emulation.setEmulatedMedia", {"media": "print"})
            media_emulated = True
        except Exception:  # noqa: BLE001
            pass

    orig_vp = page.viewport_size or {"width": 1280, "height": 800}
    use_anchor = sc.crop_selector == _DOUBAO_MAIN_SCROLLER

    try:
        if sc.expand_css:
            inject = (
                "(function(){try{var s=document.createElement('style');s.id='__geo_metric_expand__';"
                "s.textContent=__CSS__;document.head.appendChild(s);return true;}catch(e){return false;}})()"
            ).replace("__CSS__", _q(sc.expand_css))
            await eval_js(page, inject)

        if use_anchor:
            await _anchor_doubao_main_scroller(page)
            await _flatten_spa_layout(page)

        scroll_repeats = sc.scroll_repeats if sc.scroll_repeats > 0 else 4
        for _ in range(scroll_repeats):
            await eval_js(
                page,
                r"""(function(){try{var main=document.querySelector('[data-geo-main-scroller]');if(main){main.scrollTop=main.scrollHeight;}document.querySelectorAll('*').forEach(function(el){var cs=window.getComputedStyle(el);if(cs.overflow==='auto'||cs.overflow==='scroll'||cs.overflowY==='auto'||cs.overflowY==='scroll'){el.scrollTop=el.scrollHeight;}});window.scrollTo(0,document.documentElement.scrollHeight);}catch(e){}})()""",
            )
            await asyncio.sleep(0.4)
        if use_anchor:
            await _flatten_spa_layout(page)
        await eval_js(page, "(function(){ window.scrollTo(0, 0); })()")
        await asyncio.sleep(0.9)

        viewport_max_h = 8000
        if use_anchor:
            _, vw, vh = await _measure_main_content_size(page)
            if vw > 0 and vh > 0:
                try:
                    await _set_viewport(page, vw, viewport_max_h)
                    await asyncio.sleep(0.9)
                    await _flatten_spa_layout(page)
                    await eval_js(page, "(function(){ window.scrollTo(0, 0); })()")
                    await asyncio.sleep(0.3)
                    ch, vw2, _ = await _measure_main_content_size(page)
                    if ch > 0 and vw2 > 0:
                        if ch > viewport_max_h:
                            ch = viewport_max_h
                        if ch < vh:
                            ch = vh
                        await _set_viewport(page, vw2, ch)
                        await asyncio.sleep(0.5)
                        await _flatten_spa_layout(page)
                        await eval_js(page, "(function(){ window.scrollTo(0, 0); })()")
                        await asyncio.sleep(0.2)
                finally:
                    # 恢复测得的原始 viewport(对齐 Go 的 defer SetViewport(vw,vh))
                    try:
                        await _set_viewport(page, vw, vh)
                    except Exception:  # noqa: BLE001
                        pass

        clip = await _compute_crop_clip(page, sc.crop_selector)
        if use_anchor:
            return await _capture_viewport(page, clip)
        return await _capture_screenshot_with_clip(page, clip)
    finally:
        if media_emulated:
            try:
                await cdp.send("Emulation.setEmulatedMedia", {"media": ""})
            except Exception:  # noqa: BLE001
                pass
        # 还原注入 CSS + data-* 标
        await eval_js(
            page,
            r"""(function(){var s=document.getElementById('__geo_metric_expand__');if(s&&s.parentNode)s.parentNode.removeChild(s);document.querySelectorAll('[data-geo-main-scroller]').forEach(function(el){el.removeAttribute('data-geo-main-scroller');});document.querySelectorAll('[data-geo-flat]').forEach(function(el){el.style.position='';el.style.top='';el.style.left='';el.style.right='';el.style.bottom='';el.style.transform='';el.style.contain='';el.style.overflow='';el.style.maxHeight='';el.style.minHeight='';el.style.height='';el.removeAttribute('data-geo-flat');});})()""",
        )
        try:
            await _set_viewport(page, orig_vp["width"], orig_vp["height"])
        except Exception:  # noqa: BLE001
            pass


async def _measure_main_content_size(page) -> tuple[int, int, int]:
    raw = await eval_str(
        page,
        r"""(function(){try{var ch=0;var msgList=document.querySelectorAll('[data-target-id="message-box-target-id"], .md-box-root, [data-message-id]');var msgBottom=0;for(var i=0;i<msgList.length;i++){var r=msgList[i].getBoundingClientRect();if(r.bottom>msgBottom)msgBottom=r.bottom;}if(msgBottom>0){ch=Math.round(msgBottom+window.scrollY+120);}if(ch===0){var main=document.querySelector('[data-geo-main-scroller]');if(main)ch=main.scrollHeight||0;}return JSON.stringify({ch:ch,vw:document.documentElement.clientWidth||window.innerWidth||0,vh:window.innerHeight||0});}catch(e){return '';}})()""",
    )
    if not raw:
        return 0, 0, 0
    try:
        m = json.loads(raw)
        return int(m.get("ch", 0)), int(m.get("vw", 0)), int(m.get("vh", 0))
    except (json.JSONDecodeError, TypeError, ValueError):
        return 0, 0, 0


async def _anchor_doubao_main_scroller(page) -> bool:
    return await eval_bool(
        page,
        r"""(function(){try{document.querySelectorAll('[data-geo-main-scroller]').forEach(function(el){el.removeAttribute('data-geo-main-scroller');});var msgList=document.querySelectorAll('[data-target-id="message-box-target-id"], .md-box-root, [data-message-id]');var anchor=msgList.length?msgList[msgList.length-1]:null;if(!anchor)return false;var node=anchor.parentElement;while(node&&node!==document.body){var st=window.getComputedStyle(node);if(st.overflow==='auto'||st.overflow==='scroll'||st.overflowY==='auto'||st.overflowY==='scroll'){node.setAttribute('data-geo-main-scroller','1');return true;}node=node.parentElement;}return false;}catch(e){return false;}})()""",
    )


async def _flatten_spa_layout(page) -> None:
    await eval_js(
        page,
        r"""(function(){try{var main=document.querySelector('[data-geo-main-scroller]');if(!main)return false;var msgAncestors=new Set();var msgNodes=main.querySelectorAll('[data-target-id="message-box-target-id"], .md-box-root, [data-message-id]');for(var mi=0;mi<msgNodes.length;mi++){var p=msgNodes[mi];while(p&&p!==main){msgAncestors.add(p);p=p.parentElement;}}var nodes=main.querySelectorAll('*');for(var i=0;i<nodes.length;i++){var el=nodes[i];var cs=window.getComputedStyle(el);var changed=false;if(cs.position==='absolute'||cs.position==='fixed'){el.style.position='static';el.style.top='auto';el.style.left='auto';el.style.right='auto';el.style.bottom='auto';changed=true;}if(cs.transform&&cs.transform!=='none'){el.style.transform='none';changed=true;}if(cs.contain&&cs.contain!=='none'){el.style.contain='none';changed=true;}if(cs.overflow==='auto'||cs.overflow==='scroll'||cs.overflowY==='auto'||cs.overflowY==='scroll'){el.style.overflow='visible';el.style.maxHeight='none';changed=true;}if(el!==main&&!msgAncestors.has(el)&&el.children.length<=2&&el.scrollHeight>=800&&(el.textContent||'').trim().length<20){el.style.height='auto';el.style.minHeight='0';el.style.maxHeight='none';changed=true;}if(changed)el.setAttribute('data-geo-flat','1');}return true;}catch(e){return false;}})()""",
    )


async def _compute_crop_clip(page, selector: str) -> dict | None:
    if selector == "":
        return None
    is_main = selector == _DOUBAO_MAIN_SCROLLER
    if is_main:
        script = r"""(function(){try{var el=document.querySelector(__SEL__);if(!el)return null;try{el.scrollTop=0;}catch(e){}var r=el.getBoundingClientRect();var msgList=el.querySelectorAll('[data-target-id="message-box-target-id"], .md-box-root, [data-message-id]');var msgBottom=0;for(var i=0;i<msgList.length;i++){var mr=msgList[i].getBoundingClientRect();if(mr.bottom>msgBottom)msgBottom=mr.bottom;}var bestH=0;if(msgBottom>0){bestH=Math.round(msgBottom-r.top+120);}if(bestH<100)bestH=Math.round(Math.max(r.height,el.scrollHeight||0));return JSON.stringify({x:Math.max(0,Math.round(r.left+window.scrollX)),y:Math.max(0,Math.round(r.top+window.scrollY)),w:Math.max(0,Math.round(r.width)),h:Math.max(0,bestH)});}catch(e){return null;}})()""".replace(
            "__SEL__", _q(selector)
        )
    else:
        script = r"""(function(){try{var el=document.querySelector(__SEL__);if(!el)return null;try{el.scrollTop=0;}catch(e){}var r=el.getBoundingClientRect();return JSON.stringify({x:Math.max(0,Math.round(r.left+window.scrollX)),y:Math.max(0,Math.round(r.top+window.scrollY)),w:Math.max(0,Math.round(r.width)),h:Math.max(0,Math.round(Math.max(r.height,el.scrollHeight||0)))});}catch(e){return null;}})()""".replace(
            "__SEL__", _q(selector)
        )
    raw = await eval_str(page, script)
    if not raw or raw == "null":
        return None
    try:
        rect = json.loads(raw)
    except json.JSONDecodeError:
        return None
    rw, rh = int(rect.get("w", 0)), int(rect.get("h", 0))
    if rw < 100 or rh < 100:
        return None
    if rh > 8000:
        rh = 8000
    return {"x": float(rect["x"]), "y": float(rect["y"]), "width": float(rw), "height": float(rh), "scale": 1}


async def _capture_viewport(page, clip: dict | None) -> bytes:
    """只截当前 viewport(captureBeyondViewport=False);失败回退 fullpage。"""
    params: dict = {"format": "png", "captureBeyondViewport": False, "fromSurface": True}
    if clip is not None:
        params["clip"] = clip
    try:
        cdp = await _cdp(page)
        res = await cdp.send("Page.captureScreenshot", params)
        data = res.get("data", "") if isinstance(res, dict) else ""
        if data:
            return base64.b64decode(data)
    except Exception:  # noqa: BLE001
        pass
    return await screenshot_full_page(page)


async def _capture_screenshot_with_clip(page, clip: dict | None) -> bytes:
    if clip is None:
        return await screenshot_full_page(page)
    try:
        cdp = await _cdp(page)
        res = await cdp.send(
            "Page.captureScreenshot",
            {"format": "png", "captureBeyondViewport": True, "fromSurface": True, "clip": clip},
        )
        data = res.get("data", "") if isinstance(res, dict) else ""
        if data:
            return base64.b64decode(data)
    except Exception:  # noqa: BLE001
        pass
    return await screenshot_full_page(page)


# ── 分享链接抓取(剪贴板钩子 + DOM 兜底)────────────────────────────────────

# 拦站点'复制链接'的剪贴板写入,同步暂存到 window.__geo_share_clip(不依赖剪贴板写权限)。
CLIPBOARD_HOOK_JS = r"""function(){
    try {
        if (window.__geo_share_hooked) return true;
        window.__geo_share_hooked = true;
        window.__geo_share_clip = '';
        var stash = function(t){ try { var s = String(t == null ? '' : t); if (s) window.__geo_share_clip = s; } catch(e){} };
        try {
            if (navigator.clipboard && navigator.clipboard.writeText) {
                var ow = navigator.clipboard.writeText.bind(navigator.clipboard);
                navigator.clipboard.writeText = function(t){ stash(t); return ow(t); };
            }
        } catch(e){}
        try {
            if (navigator.clipboard && navigator.clipboard.write) {
                var owr = navigator.clipboard.write.bind(navigator.clipboard);
                navigator.clipboard.write = function(items){
                    try {
                        (items || []).forEach(function(it){
                            if (it && it.getType) {
                                try { it.getType('text/plain').then(function(b){ if (b && b.text) b.text().then(stash); }); } catch(e){}
                            }
                        });
                    } catch(e){}
                    return owr(items);
                };
            }
        } catch(e){}
        try {
            var od = document.execCommand.bind(document);
            document.execCommand = function(cmd){
                try {
                    if (('' + cmd).toLowerCase() === 'copy') {
                        var a = document.activeElement;
                        if (a && a.value != null) stash(a.value);
                    }
                } catch(e){}
                return od.apply(document, arguments);
            };
        } catch(e){}
        return true;
    } catch(e){ return false; }
}"""

_SHARE_URL_RE = re.compile(r"https?://[^\s\"'<>]+")


def _safe_http_share_url(value: str) -> str:
    """只允许可公开打开的绝对 HTTP(S) 分享链接。"""
    value = (value or "").strip()
    if value == "" or any(c in value for c in " \t\n\r"):
        return ""
    try:
        parsed = urlsplit(value)
    except ValueError:
        return ""
    if parsed.scheme.lower() not in {"http", "https"} or not parsed.netloc:
        return ""
    return value


async def _grant_clipboard(page) -> None:
    """尽力给当前 origin 授剪贴板读写权限(钩子兜底读取路径)。失败安全忽略。"""
    try:
        u = await current_url(page)
        from urllib.parse import urlparse

        pu = urlparse(u)
        if not pu.scheme or not pu.netloc:
            return
        origin = f"{pu.scheme}://{pu.netloc}"
        await page.context.grant_permissions(
            ["clipboard-read", "clipboard-write"], origin=origin
        )
    except Exception:  # noqa: BLE001
        pass


def _extract_share_url(raw: str, link_regex: str) -> str:
    raw = (raw or "").strip()
    if raw == "":
        return ""
    if link_regex:
        try:
            m = re.search(link_regex, raw)
            if m:
                return _safe_http_share_url(m.group(0))
        except re.error:
            pass
    if raw.startswith("http://") or raw.startswith("https://"):
        if safe := _safe_http_share_url(raw):
            return safe
    m = _SHARE_URL_RE.search(raw)
    return _safe_http_share_url(m.group(0)) if m else ""


async def _read_share_link_from_dom(page, selector: str) -> str:
    script = (
        "(function(){try{var el=document.querySelector(__SEL__);if(!el)return '';var v='';"
        "if(el.value!=null&&el.value!=='')v=el.value;else if(el.getAttribute&&el.getAttribute('href'))v=el.getAttribute('href');"
        "else v=el.textContent||el.innerText||'';return (''+v).trim();}catch(e){return '';}})()"
    ).replace("__SEL__", _q(selector))
    return (await eval_str(page, script)).strip()


async def _read_share_link_from_clipboard(page) -> str:
    v = await eval_str(
        page,
        "(function(){ try { return String(window.__geo_share_clip || ''); } catch(e){ return ''; } })()",
    )
    if v.strip():
        return v.strip()
    # readText 套 2s 超时,防无权限/焦点竞态下永不 settle
    v2 = await eval_str(
        page,
        "(async function(){ try { var p=navigator.clipboard.readText(); var t=new Promise(function(r){setTimeout(function(){r('');},2000);}); return String((await Promise.race([p,t])) || ''); } catch(e){ return ''; } })()",
    )
    return v2.strip()


async def _scan_share_url_in_dom(page, link_regex: str) -> str:
    pattern = (link_regex or "").strip()
    if pattern == "":
        pattern = r"https?://[^\s\"'<>]+/share/[^\s\"'<>]+"
    script = (
        "(function(){try{var re=new RegExp(__PAT__);var ins=document.querySelectorAll('input, textarea');"
        "for(var i=0;i<ins.length;i++){var v=ins[i].value||'';var m=v.match(re);if(m)return m[0];}"
        "var t=document.body?(document.body.innerText||''):'';var mm=t.match(re);return mm?mm[0]:'';}catch(e){return '';}})()"
    ).replace("__PAT__", _q(pattern))
    return _safe_http_share_url(await eval_str(page, script))


async def _read_share_url(page, cfg) -> str:
    if cfg.link_selector:
        url = _extract_share_url(await _read_share_link_from_dom(page, cfg.link_selector), cfg.link_regex)
        if url:
            return url
    url = _extract_share_url(await _read_share_link_from_clipboard(page), cfg.link_regex)
    if url:
        return url
    return await _scan_share_url_in_dom(page, cfg.link_regex)


async def _dismiss_share_popup(page) -> None:
    await eval_js(
        page,
        r"""(function(){ try { var ev = function(type){ return new KeyboardEvent(type, {key:'Escape', code:'Escape', keyCode:27, which:27, bubbles:true, cancelable:true}); }; document.body.dispatchEvent(ev('keydown')); document.body.dispatchEvent(ev('keyup')); } catch(e){} return true; })()""",
    )


async def _clear_share_clipboard(page) -> None:
    await eval_js(
        page,
        "(async function(){ try { window.__geo_share_clip = ''; } catch(e){} try { await navigator.clipboard.writeText(''); } catch(e){} return true; })()",
    )


async def create_share_link(page, cfg, budget: float = 45.0) -> str:
    """答复完成后按 ShareConfig 自动创建对话分享链接并抓回 URL。任一步失败返回 ''(绝不影响主流程)。"""
    loop = asyncio.get_event_loop()
    share_deadline = loop.time() + budget
    await enable_focus_emulation(page)
    await eval_js(page, f"({CLIPBOARD_HOOK_JS})()")
    await _grant_clipboard(page)

    wait_ms = cfg.wait_ms if cfg.wait_ms > 0 else 1500

    for attempt in range(3):
        if loop.time() >= share_deadline:
            return ""
        if attempt > 0:
            await _dismiss_share_popup(page)
            await asyncio.sleep(0.5)
        await _clear_share_clipboard(page)

        for step in cfg.steps:
            await run_prepare_step(page, step)
            if loop.time() >= share_deadline:
                return ""

        read_deadline = loop.time() + (wait_ms / 1000.0) + 2.5
        while True:
            url = await _read_share_url(page, cfg)
            if url:
                return url
            if loop.time() > read_deadline or loop.time() >= share_deadline:
                break
            await asyncio.sleep(0.3)
    return ""


# ── 生成态结算复核 ──────────────────────────────────────────────────────────

_SETTLE_MAX_WAIT = 15.0
_SETTLE_QUIET_FOR = 2.5


async def settle_generation(
    page, generating_js: str, interval_ms: int, *, strict: bool = False
) -> bool:
    """收尾前用 GeneratingJS 再确认'生成确已停止'(连续静默 _SETTLE_QUIET_FOR 才放行)。纯加性:未配则直接返回。"""
    if not generating_js.strip():
        return True
    interval = (interval_ms / 1000.0) if interval_ms > 0 else 1.2
    loop = asyncio.get_event_loop()
    deadline = loop.time() + _SETTLE_MAX_WAIT
    quiet_start = 0.0
    while loop.time() < deadline:
        generating = await eval_bool_state(page, generating_js)
        if generating is True:
            quiet_start = 0.0
        elif generating is None and strict:
            quiet_start = 0.0
        else:
            if quiet_start == 0.0:
                quiet_start = loop.time()
            if loop.time() - quiet_start >= _SETTLE_QUIET_FOR:
                return True
        await asyncio.sleep(interval)
    return False
