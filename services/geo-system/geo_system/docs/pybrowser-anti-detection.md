# geo-pybrowser 反检测(防风控)完整性清单

> 来源:对抗式研究工作流(Playwright 检测面 2026 + WebRTC/代理泄漏 + 完整性批判,4 agent)。
> 配套设计总纲见 [`pybrowser-migration-design.md`](./pybrowser-migration-design.md) §8。
> 纪律:**禁假站自测当交付** —— 表内"真站验证"项只能在本地 docker(用已存 cookie)真站/真指纹库验证,结果如实标注。

## 0. 一句话总纲

主-world 标量(navigator.*)的 14 段 OverrideJS 做得扎实,但**三类结构性盲区任一被探到即一票否决**:
1. **协议层**:`__pwInitScripts` / `__playwright__binding__` 全局泄漏、CDP `Runtime.enable` 副作用 —— `add_init_script` **治不了**。
2. **非主-world**:Worker/iframe 旁路(读未伪造真值)、字体度量 `measureText`、WebGL `readPixels`、screen 几何。
3. **网络/进程级**:JA3/JA4、H2 SETTINGS、GPU 进程、数据中心 ASN。

**策略转向**:能用**原生 context 参数 / launch arg / 真二进制 / 部署**解决的,绝不用 `add_init_script`;JS 注入做**减法**,只留无原生等价物的项。

---

## 1. 当前实现状态(geo-pybrowser)

| 已落地(本仓库) | 位置 |
|---|---|
| 14 段 navigator 标量 OverrideJS(逐字节移植 Go,golden 对齐) | `app/pool/fingerprint.py` |
| FNV 派生指纹 + Go golden 零漂移测试(16 账号) | `tests/test_fingerprint_golden.py` |
| WebRTC 防泄漏 `--force-webrtc-ip-handling-policy=disable_non_proxied_udp` | `app/pool/slot.py` |
| Client Hints 经 CDP `Emulation.setUserAgentOverride`(userAgentMetadata) | `app/pool/identity.py` |
| UA 版本对齐真实 chromium、`ignore_default_args=['--enable-automation']` | `app/pool/slot.py` |
| 安全 launch 硬化:禁后台联网/组件更新/no-pings/AsyncDns | `app/pool/slot.py` |
| OverrideJS 风险修正:webdriver 原型层、删 cdc_、languages 正确数组、hasFocus、screen 几何 | `app/pool/fingerprint.py` |

---

## 2. 检测维度全表(48 项,按处理位置与优先级)

> "Go14段" = 现有 Go 移植是否覆盖;"位置" = 应在哪一层解决。

### A. 协议层 / 架构(add_init_script 无解)— 决定性

| # | 维度 | Go14段 | 中和 | 优先级 |
|---|---|---|---|---|
| 3 | `__playwright__binding__`/`__pwInitScripts`(≥1.47)全局泄漏 | 否 | **换 Patchright** / 禁 exposeBinding;init script 删不净(注入晚于读取) | P0 |
| 4 | CDP `Runtime.enable` 副作用(consoleAPICalled / Error.stack 探针) | 否 | **Patchright**(isolated world 不调 Runtime.enable) | P0 |
| 5 | `Console.enable` 痕迹 | 否 | Patchright 禁 Console(代价:失 `page.on('console')`) | 高 |

### B. launch arg / 网络(原生解决)

| # | 维度 | 中和 | 优先级 | 状态 |
|---|---|---|---|---|
| 6 | 启动参数指纹(`--enable-automation` 等) | `ignore_default_args` + `AutomationControlled` 禁用 | 高 | ✅ |
| 29 | WebRTC STUN 泄漏真实 IP | `--force-webrtc-ip-handling-policy=disable_non_proxied_udp` + SOCKS5 | P0 | ✅ |
| 30 | DNS 预取/DoH 绕代理 | SOCKS5(代理侧解析)+ `--disable-features=AsyncDns` + 关 DoH + host-resolver-rules | 高 | ⚠️ 部分(host-resolver-rules 待按代理注入) |
| 31 | 后台联网污染(组件更新/SafeBrowsing/captive) | `--disable-background-networking --disable-component-update --no-pings` | 中高 | ✅ |
| 32 | hosts 钉 IP × 代理解析顺序冲突(CSDN) | 显式二选一:`--proxy-bypass-list` 直连保留钉,或确认出口未黑洞后去钉 | 高 | ⚠️ 运维决策 |
| 7/8 | headless-shell / UA 含 HeadlessChrome | `channel="chromium"` 真 Chrome new headless;CDP 剥 UA/sec-ch-ua 的 Headless | 高 | ⚠️ 待决策(见 §4) |

### C. 原生 context 参数

| # | 维度 | 中和 | 优先级 | 状态 |
|---|---|---|---|---|
| 25 | 时区↔IP 地理不符 | `new_context(timezone_id=...)`;固定中国出口→Asia/Shanghai | P0 | ✅(context) |
| 27 | Accept-Language 头 vs JS 矛盾 | `new_context(locale='zh-CN')` 同步头+languages | P0 | ✅(context locale+header) |
| 26 | Intl(DateTimeFormat/NumberFormat/Collator)一致 | 与 timezone/locale 绑定 | 高 | ✅(随 locale) |
| 37 | context 跨账号串号(cookie/localStorage/SW) | **一账号一 storageState**,context 绝不跨账号 | 高 | ✅(key=accountID\|proxy,见 identity.py) |

### D. add_init_script(JS 注入,有天花板)

| # | 维度 | Go14段 | 中和 | 优先级 | 状态 |
|---|---|---|---|---|---|
| 1 | `navigator.webdriver` | 值错(=false 实例层) | **原型层 getter**;`AutomationControlled` 已使其原生 false | P0 | ✅ 修正 |
| 2 | `cdc_` 清理段 | 给错框架 | **删**(Playwright 不注入 cdc_) | P0 | ✅ 删除 |
| 11 | outerWidth/Height=0、screen.* 未覆盖 | 否 | outer=inner+边框;screen/avail/colorDepth 整组自洽 | P0 | ✅ 补 |
| 20 | 属性描述符/原型链位置 | 否 | defineProperty 在正确原型层、getter、configurable 对齐 | P0/高 | ⚠️ 部分(webdriver 已上原型,其余渐进) |
| 9/10 | WebGL 只改字符串 vs readPixels / WebGPU | 部分(高危) | 真 GPU/`--use-angle`;否则整套参数同档 | 高/P0 | ⚠️ 待真 GPU 验证 |
| 12 | DPR/matchMedia/orientation 整档 | 否 | DPR/screen/matchMedia/orientation 互洽 | 高 | ⚠️ 渐进 |
| 15 | enumerateDevices 空 | 否 | 注入合理设备列表(稳定 id) | 高 | ⚠️ 待补 |
| 16 | speechSynthesis.getVoices() 空 | 否 | 注入 Windows 语音(含中文) | 高 | ⚠️ 待补 |
| 18/43 | window.chrome 深度 / plugins 精确 | 基本 | 方法签名+枚举;**新版别补已弃用 loadTimes/csi** | 中 | ⚠️ 渐进 |
| 39/40 | AudioContext 参数 / 硬件极值 | 部分 | sampleRate/通道同档;核数落 4-8 | 中 | ⚠️ 渐进 |
| 44 | Permissions↔Notification 一致 | 部分 | 二者强一致 | 中高 | ⚠️ 渐进 |
| 48 | getBattery | 是 | charging/level 合理稳定 | 中 | ✅ |
| 19/45 | Function.toString 守卫 / error.stack | 计划 | 做但认清天花板(可被 toString.toString 穿) | 高 | ⚠️ 见 §4 Patchright |

### E. 非主-world / 部署 / 进程(JS 无解,结构性)

| # | 维度 | 中和 | 优先级 | 状态 |
|---|---|---|---|---|
| 28 | **Worker/iframe 旁路**(独立 navigator+WebGL 读真值) | CDP `Target.setAutoAttach(waitForDebuggerOnStart)` 注同款脚本到 worker | **P0** | ⚠️ 待实现(最大旁路) |
| 13 | **字体度量(中文)** measureText fallback 宽度 | 容器装 Windows 核心字体+中文(雅黑/宋体/黑体/等线)+fontconfig 别名;**不 hook measureText** | **P0** | ⚠️ 部署(见 §4) |
| 14 | emoji 字形 | 装 Segoe UI Emoji 同等 | 中高 | ⚠️ 部署 |
| 17 | 专有编解码器(H.264/AAC/MP3) | Chrome 品牌构建(`proprietary_codecs=true`)或降 UA 声称 | 高 | ⚠️ 决策(真 Chrome) |
| 35 | **整机不自洽组合**(逐轴 FNV) | **整机 profile 池**(真实设备采集),accountID 选 profile | 高 | ⚠️ 决策(破 Go parity) |
| 38 | 进程级共享指纹(同进程多 context 同 GPU/字体) | 高价值账号独立进程/容器 | 高 | ⚠️ 部署 |
| 33 | JA3/JA4 + H2 SETTINGS | 真 Chromium 天然一致;**铁律 UA/UA-CH 版本=真实二进制**;彻底需 uTLS/住宅代理 | 高 | ✅(对齐版本)+ 代理 |
| 34 | TCP/IP OS 被动指纹(TTL) | SOCKS5 出口端重建 TCP;否则容器改 TTL=128 | 中 | ⚠️ 部署 |
| 36 | 数据中心 ASN 代理评分低 | 关键账号住宅/移动代理;同段账号限流 | 高 | ⚠️ 代理/运维 |
| 22 | isTrusted(合成事件=false) | 全路径零 JS 合成,统一 Playwright 真实输入;CDP Input 域 isTrusted=true | 高 | ⚠️ 阶段5 publisher 纪律 |
| 23 | 行为画像(轨迹/键入/滚动) | 贝塞尔鼠标+高斯键入+惯性滚动,每账号差异化 | 高 | ⚠️ 阶段5 |
| 24 | hasFocus/visibility 互搏 | headful+Xvfb 自然态;或 hasFocus=true 不硬拦事件 | 中高 | ⚠️ 决策(见 §4) |

---

## 3. "反而增加风险"自检红线(已逐条处理或记录)

1. **webdriver=false 实例层** → 现代检测专标"显式 false=被 patch"。**改原型层 getter**(`AutomationControlled` flag 本已使其原生 false)。✅
2. **cdc_ 清理段** → 给错框架(Selenium),Playwright 不注入,无效占注入面。**删**。✅
3. **`navigator.languages=['zh-CN,zh;q=0.9']`**(Go 的 bug)→ 真机是 `['zh-CN','zh']`;塞 Accept-Language 头值进 JS 数组即矛盾。**改正确数组**(从 accept_language 解析,去 q 值)。✅(Python 优于 Go;Go 路径同问题,可后续单独修)
4. **强制 visibilityState=visible + 硬拦 visibilitychange** → 与 hasFocus=false 互搏。**功能命门(豆包后台暂停 SSE)不能删**;已补 hasFocus=true 缓解,根治=headful+Xvfb(§4 决策)。⚠️
5. **逐轴 FNV 独立派生** → 产出现实不存在组合。→ **整机 profile 池**(§4 决策,破 golden parity)。⚠️
6. **只改 WebGL vendor/renderer 字符串** → 渲染产物仍 SwiftShader,自相矛盾。→ 真 GPU/ANGLE(§4)。⚠️
7. **新版本补 loadTimes/csi** → 已弃用 API,补了=版本矛盾。→ 绑声称版本决定;当前保留 Go parity(低危),记录待定。⚠️
8. **toString/Proxy 守卫本身** → 可被 `toString.toString()`/原型环检出。JS 天花板,勿当万能盾。⚠️
9. **常驻 context 跨账号复用** → 串号=账号关联即封。**一账号一 context**(key=accountID\|proxy)。✅
10. **hosts 钉 IP 与代理同时启用** → 钉失效行为不可预期。**显式二选一**(运维)。⚠️
11. **UA 版本上调 > 真实二进制** → JA4/H2/UA-CH 四方矛盾(简书挂根因)。**只读真实版本,要新版升级二进制**。✅(alignChromeVersion 只对齐不上调)

---

## 4. 留给决策的架构/部署级杠杆(性价比从高到低)

### 4.1 浏览器驱动可插拔(已定:config 选择,默认 Patchright)

驱动经 `GEO_PYBROWSER_DRIVER` 选择(`app/drivers.py`),三方对比:

| 驱动 | 范式 | 代理模型 | 反检测 | 与本架构契合 | 结论 |
|---|---|---|---|---|---|
| **Patchright** | 异步(drop-in Playwright) | **per-context proxy**(沿用) | 修协议层泄漏 `__pwInitScripts`/`__playwright__binding__`/`Runtime.enable`(#3/#4/#5)——add_init_script 治不了的 | ✅ 完美(直接套 pool/slot/identity) | **默认** |
| Playwright(原生) | 异步 | per-context proxy | 协议层泄漏未修 | ✅ | 回落 |
| **DrissionPage** | **同步**(无原生 asyncio) | **实例/启动级**(无 per-context 热换) | 不走 WebDriver、中文生态口碑好、自动反检测 | ❌ 冲突:① 同步需 thread/executor 包装,撕裂 asyncio 单事件循环池 ② 代理回到"换代理=换进程",**牺牲核心需求 #7** | 独立驱动候选,暂未实现;真站验证某平台确实更优时再上 |

**决策**:驱动做成可插拔(`patchright|playwright|drissionpage`),**默认 Patchright**(API 兼容,直接消掉 #3/#4/#5 协议层泄漏),Playwright 回落。DrissionPage 因牺牲 per-context 热换 + 撕裂 asyncio,作为**独立驱动**保留接口,不进默认路径。
- 代价:Patchright 第三方分叉(版本可能滞后 Playwright、供应链/GPT 审三方依赖)、禁 Console API(失 `page.on('console')`)。
- 注:Patchright 官方推荐 `channel="chrome"` 真 Chrome;我们仍可用 `executable_path` 指 installer chromium(Playwright launch 参数,Patchright 继承)。真站验证后定 channel vs executable_path。
- **headless-shell tell(#7)已被现状绕过**:我们用 `executable_path` 指 installer 的**完整 chromium**(非 Playwright 默认的 chromium-headless-shell),new-headless 模式 UA 不含 HeadlessChrome;codecs(#17)为低优,暂不引真 Chrome。
2. **真 Chrome channel vs installer 开源 Chromium**:真 Chrome(`channel="chromium"` new headless 或 Google Chrome)消掉 #7/#8(HeadlessChrome 串)+ #17(专有编解码器)。代价:与"复用 installer chromium"决策(设计文档决策#3-④)冲突,需另起下载/字体/依赖路径。
3. **字体部署(#13,即死项)**:容器装 Windows 核心字体 + 中文(雅黑/宋体/黑体/等线)+ Segoe UI Emoji + fontconfig 别名。声称 Windows 就**必须**有 Windows 字体栈,否则 measureText fallback 宽度一测即穿。走部署,不走 JS。
4. **Worker/iframe 注入(#28,最大旁路)**:CDP `Target.setAutoAttach` 给 worker 注同款脚本。必须实现 + 回归测试。
5. **整机 profile 池(#35)**:用真实采集的整机 profile(UA+GPU+字体+DPR+screen 自洽)替代逐轴 FNV,accountID 选 profile。**会破当前 Go golden parity**(需重建 golden 基准 + Go 侧同步或接受 Python 独立 profile 体系)。
6. **headful + Xvfb vs headless(#24)**:headful 让 focus/visibility 自然为真,消掉强制 visible 的互搏。代价:每浏览器一个 X 显示、资源上升(与"常驻池 headless"模型冲突)。

---

## 5. 真站验证清单(本地 docker + 已存 cookie,放量前必过)

1. **CreepJS**:lies/headless 评分、worker 一致性、stack/toString 守卫是否被穿。
2. **browserleaks.com/webrtc**:零公网 IP 泄漏(每次 Chromium 升级复测)。
3. **browserleaks.com/ip + ja3(tlsfingerprint.io)**:出口 IP=代理 IP;多账号 JA3 是否全同(聚类风险显式管理)。
4. **Worker 一致性**:页面 `new Worker(blob)` 回传 `hardwareConcurrency/userAgent` + OffscreenCanvas WebGL vendor,与主线程必须一致(#28 验证)。
5. **字体**:`document.fonts.check('12px "Microsoft YaHei"')`=true;隐藏 span fallback 宽度比对真 Win Chrome(#13)。
6. **几何**:`outerWidth!==0`、`availHeight<height`、`matchMedia('(resolution:'+devicePixelRatio+'dppx)').matches`=true。
7. **设备/语音**:`enumerateDevices().length>0`、`getVoices().length>0`(含中文)。
8. **编解码**:`canPlayType('audio/mpeg')`、`isTypeSupported('video/mp4;codecs="avc1.640028"')` 非空。
9. **平台实测(命门)**:豆包/今日头条/百家号/简书 headless 是否被额外标记。
10. **isTrusted 全量审计**:`addEventListener('click',e=>log(e.isTrusted),true)` + grep 代码 `dispatchEvent`/`.click()`/合成 paste。
11. **串号检查**:跨任务读 cookie/localStorage 无上一账号痕迹;`serviceWorker.getRegistrations()` 干净。

---

## 6. 明确"不处理"及理由

| 项 | 理由 |
|---|---|
| TLS JA3/JA4、H2 SETTINGS、QUIC | BoringSSL+网络栈从真二进制生成,JS 改不了;真 Chromium 天然一致。唯一动作=UA/UA-CH 版本不超真实二进制。彻底逐账号变需 uTLS/住宅代理。 |
| WebSocket/fetch/XHR 走代理 | Chromium 证实均走代理,无需处理。 |
| WebRTC JS 删 RTCPeerConnection | flag+SOCKS5 已闭环;JS 删反成 `typeof RTCPeerConnection` 检测面。只用 flag。 |
| mDNS `.local` 候选 | 默认混淆已隐藏 LAN IP,保持默认勿关。 |
| performance.now 高精度 | Chrome v91 起已钳精,真机/headless 同钳;别引入异常高精度。 |
| measureText/字体 hook | 脆弱可探;本质"声称 Windows 就装 Windows 字体栈",走部署。 |
| geolocation 主动授权 | 无头无定位源,默认拒绝是真实常态,主动授权反异常。 |
