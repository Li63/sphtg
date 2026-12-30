# geo-pybrowser:浏览器自动化子系统 Python 化 — 架构与迁移设计

> 状态:设计已定稿,4 项关键决策已由产品负责人拍板(见 §0)。本文是后续所有实现的总纲。
> 范围:把 **AI 测评(`metric/prober`)** + **自媒体发文(`selfmedia` / 9 个 `platform/*` publisher)** 的**全部浏览器操作**,从 go-rod 抽到一个独立 Python 服务 `geo-pybrowser`。
> 落地原则:有真实代码依据、可灰度、可回退、禁假站自测当交付。

---

## 0. 已锁定决策(2026-06-26)

| # | 决策 | 选定 | 含义 |
|---|---|---|---|
| 1 | 迁移顺序 | **双线并行** | 测评与自媒体同时推进;但**共享地基**(常驻池/指纹/viewer/登录/API/supervisor/分发)必须先建一次,两条业务线在同一地基上并行。 |
| 2 | 服务边界 | **Python 纯执行器** | Go 保留队列、`per-tenant=1` 串行、去重 fail-closed、僵尸回收、`AllCodes` 共享表隔离、退费幂等、4 套代理分配、cookie 解密。Python 只暴露幂等、可取消、无业务状态的执行 API。 |
| 3 | 技术栈 | **Playwright + per-context proxy + CDP screencast 1:1 + 复用 installer chromium** | 见 §3/§5/§6/§9。 |
| 4 | 打包分发 | **节点运行期从中心拉取** | `geo-pybrowser` 二进制不塞进 node zip;节点启动期像 chromium 那样从中心智能下载 + 校验 + 缓存。见 §9。 |

---

## 1. 现状病灶:go-rod 浏览器层为什么"太差劲"

把 7 份子系统测绘报告的 painPoints 归并,真正的病灶是 **6 类系统性缺陷**,不是单点 bug:

1. **共享 chromium 进程被"导航黑洞"毒化 → 级联堵死整条队列(头号病灶)。**
   `browser.Manager` 按 `proxyURL` 复用一个 chromium 进程;任一 worker 卡在目标站 TCP 丢包 / provisional load 永不结束,后续每个建 tab / CDP 调用都无界阻塞,各撑到 8min 看门狗才死;`per_tenant_concurrency=1` 时整租户队列永久堵。`createTabBounded`、`ErrBrowserUnresponsive`、`RecreateBrowser`、20s `pageSetupTimeout`、`finishCtx 90s`、viewer 800ms 截图保活——全是围着这一个缺陷打的补丁。注释里"宁可泄漏一个进程也不堵队列"就是认输。
2. **go-rod 超时模型是定时炸弹。** browser 级 `Timeout()+CancelTimeout()` 包 `Page()` 会级联取消 page 的 `sessionCtx`、连根杀掉事件系统(已复现),被迫手写 `goroutine+select`;每个 CDP 调用要现派生 `page.Timeout(3~4s)` 且不可复用克隆。
3. **无真正池化、无上限、无健康度量**,`browsers/contexts` map 无限增长,`RecreateBrowser` 关不掉就泄漏 chromium。
4. **代理绑死在启动参数,换代理 = 换进程。** chromium `--proxy-server` 不接受运行时热切。正面顶撞"常驻浏览器只换代理"的需求。
5. **可视化登录脆弱。** screencast 只对前台 target 产帧,多 tab 共享时目标 page 退后台永久黑屏;首调失败旧逻辑 `return` → WS 1006 → 前端无限重连;叠了"800ms 截图保活 + 8s 重启 screencast + 先暴露再 Navigate + 每帧立即 ack"四重兜底。
6. **Linux 部署在 Go 里复刻了一个包管理器。** `preflight.go` 用 `ldd` 探缺 `.so` + 包名映射 + t64 改名 + `sudo -n` 探活 + `fc-cache` 装中文字体。

**结论:** #1/#2/#4 是 go-rod + chromium 共享进程模型的**结构性缺陷,Python + Playwright 能从架构上消解**(尤其 per-context proxy 直接破 #4);#3/#5/#6 是工程缺位,迁移时**主动补齐**而非照搬补丁。反检测指纹、UA 对齐、各平台 selector 逆向**不是"差劲",是不可简化的资产,只能逐字搬运**(见 §10)。

---

## 2. 总体架构

```
┌─────────────────────────────── geo-server (Go, :8200) ───────────────────────────────┐
│  metric.scheduler / selfmedia.Service  ← 队列/limiter/CAS/去重/僵尸回收/计费(全留 Go)│
│  proxy.Service(4 套分配规则)  platformaccount(AES-GCM 解密)  spec/AllCodes 隔离      │
│        │ 解密后的 CookieBundle + 明文 proxyURL + Article(本地图路径) + 归一错误码        │
│        ▼                                                                                │
│  PyBrowserProvider(实现 platform.BrowserProvider / prober.Engine 接口) ──HTTP/WS──┐    │
│  PySupervisor(拉起/守护/重启/健康/日志桥接 子进程)                                  │    │
│  Viewer WS Edge(前端 portal JWT 不变,Go 反代帧流到 Python)                         │    │
└─────────────────────────────────────────────────────────────────────────────────┼────┘
                                                                                    │ 127.0.0.1:8230 (+Bearer)
┌──────────────────────────── geo-pybrowser (Python, asyncio) ──────────────────────▼────┐
│  FastAPI/uvicorn(REST) + websockets(viewer 内部端)                                     │
│  BrowserPool: N 个常驻 Chromium(Playwright Browser) → 多 IdentityContext(账号+代理)   │
│  指纹派生(FNV 1:1)/ 14 段 add_init_script / UA+ClientHints(CDP)/ cookie 注入        │
│  RuleProber(metric, DSL 驱动)  +  9 个 Publisher(selfmedia)                          │
│  Viewer(CDP screencast + 截图保活)  ddddocr(B站过码)                                 │
│  Chromium 二进制:复用 Go installer.go 解析出的路径(不自带)                            │
└─────────────────────────────────────────────────────────────────────────────────────┘
```

**进程模型:单 Python 进程 + asyncio 单事件循环 + N 个常驻 Chromium 子进程。**
- 为什么单进程:viewer 必须持有 worker 正在驱动的**同一个 page 对象**,留在一个进程内等价于现状 Go 的 `sessionPages/recordPages` 内存 map,避免跨进程共享 CDP target 的 use-after-close 竞态。需要 CPU 隔离时,v2 再按端口横向起多个 Python 实例分片。
- 并发模型:`asyncio.Semaphore` 表达全局 + per-tenant 资源闸(语义对齐 `limiter.go` 默 16/1),但**真正的不变量守卫仍在 Go**;Python 信号量只是"别压垮常驻池"。单个卡死操作用 `asyncio.wait_for(op, timeout)` 取消;若判定该 Chromium slot 已 wedged,只杀这一个 slot 重建(**不级联**——这正是对病灶 #1 的架构级修复)。

**Playwright 对位 go-rod 痛点:**

| 现状 go-rod 痛点 | Playwright 对策 |
|---|---|
| 代理 = 启动参数,换代理 = 换进程(#4) | **per-context proxy**:`new_context(proxy=...)`,一个 Chromium 挂多代理 |
| 代理 auth 需 CDP `Fetch.continueWithAuth` 常驻 goroutine | `proxy={server,username,password}` 原生,删掉整套拦截 |
| `Timeout+CancelTimeout` 级联杀事件系统(#2) | `asyncio.wait_for` / `page.set_default_timeout`,无级联取消坑 |
| 隐藏 input 上传要绕系统文件框 | `set_input_files` 对隐藏 input 同样生效(等价 `DOM.setFileInputFiles`) |
| `EvalOnNewDocument` 注指纹 | `add_init_script` 一一对应 |
| 原生文件框拦截(B站) | `page.on("filechooser")` 比手写 `HandleFileDialog` 干净 |
| screencast 要裸 CDP | `context.new_cdp_session(page)` → `cdp.send/on` 双向桥 |

**可行性边界(诚实):** Playwright 把 screencast 抽象掉了,必须降到 `new_cdp_session` 走裸 CDP(可行,但非高层 API);B站 `DOM.setFileInputFiles by BackendNodeID` 也要 `cdp_session.send`。这些都有路径,但工作量不为零。

---

## 3. 边界与职责划分(决策 #2:Python 纯执行器)

**留在 Go(绝不迁):** 队列与 worker、`per-tenant=1` 串行、`(tenant,article,account)` 唯一幂等、三种去重 fail-closed、僵尸回收(`runningStaleAfter`)、`platform_code IN AllCodes()` 共享表隔离、每日上限计数、退费幂等、4 套代理分配规则、`cookies_cipher` AES-256-GCM 解密、代理密码解密。

**搬到 Python:** 浏览器进程/池、指纹与反检测、cookie 注入、导航/输入/上传/截图、各平台 selector 逻辑、viewer 帧流、登录会话 page 句柄、ddddocr 过码。

**理由:** 这些不变量牵动**扣费正确性**,跨语言重写一遍是灾难性回归面;留 Go 让迁移面最小、最可回退。代价是每任务一次回环调用 + 进度回调,本地回环可忽略。

**解密边界(重要):** Go 解密后,把**明文** `proxyURL` + `CookieBundle` + `accountID` 经回环 + Bearer 传 Python;Python **永不持有 `master_key`**,不复刻 `crypto.Cipher`。回环 only + Bearer 让明文传输可接受,且避免跨语言密钥分发/格式对齐风险。共享表隔离、`AllCodes`、每日上限、代理分配全部在 Go 完成后,只把"最终 proxyURL + 解密 bundle + accountID"喂给 Python——**Python 不感知隔离策略**。

---

## 4. 常驻浏览器池设计(需求核心:常驻热换身份)

**三层模型(对齐现状,去掉"换代理 = 换进程"枷锁):**

```
BrowserSlot (常驻 Chromium 进程, Playwright Browser)
  launch(proxy={"server":"per-context"}, headless=cfg, executable_path=<installer 解析>)
   └── IdentityContext (BrowserContext, key = accountID|proxyURL)
        proxy = {server, username, password}        ← 创建时绑定(per-context)
        add_init_script(deriveFingerprint(accountID))← FNV 选池, 14 段反检测, 1:1 移植
        UA + userAgentData(Client Hints)            ← CDP Emulation.setUserAgentOverride
         └── Page (临时, 每任务新建用完关)
              ApplyCookies → Navigate → 注 localStorage/sessionStorage → reload
```

**"只换代理 / cookie / 账号"的务实落地:**
- **换 cookie / 换账号(同 Chromium 进程内):** 切到 / 新建对应 `IdentityContext`,cookie 在 page 级注入。**浏览器进程不重启**——天然满足。
- **换代理(关键):** Playwright Chromium 支持 **per-context proxy**:`browser.launch(proxy={"server":"per-context"})` 作占位开关,随后 `browser.new_context(proxy={...})` 逐 context 覆盖。"换代理 = 在同一个常驻 Chromium 里新建一个带新代理的 context",**不再重启 chromium 进程**。
  - **诚实边界:** context 创建后代理**不可变更**,所以"换代理" = 回收旧 context + 建新 context(代价是建 context,毫秒级,不是建进程的秒级)。"常驻浏览器、热换身份"在 Playwright 的准确含义是**进程常驻、context 轮换**。
  - **必须真站验证(放量前置门,缺一不可):** ① per-context proxy 在 9 个自媒体站 + 各 AI 平台上代理 auth 是否都生效;② CSDN 的 `/etc/hosts` 钉 IP 仍有效(Chromium 用系统解析器,`/etc/hosts` 照吃,**登录前 TCP 预检需在 Python 复刻或仍由 Go 做**);③ 同进程多 context 多代理的网络隔离无串味。

**池容量与状态机(补现状缺位):**
- 配额:`max_slots`(常驻 Chromium 数,默 2~4)、`max_contexts_per_slot`、`max_total_contexts`、`min_slots`(启动预热)。
- **Slot 状态机:** `launching → ready → draining → dead`;heartbeat = 周期性一次廉价 CDP(带 3s 超时),超时即 `dead` → 异步杀进程 + 丢弃其全部 context + 重建(对应 `RecreateBrowser`,但只影响一个 slot)。
- **Context 状态机:** `idle → leased → active → releasing → idle`,或 `→ evicting → closed`。LRU + TTL 主动回收。**租约(lease)模型**替代现状 `Release()`:Go 每次执行请求带一个 lease,执行完归还;超时未归还由池强制回收。
- **指纹稳定性铁律:** `IdentityContext` 必须用 `FNV32a(salt+accountID)` 选池,4 个独立 salt、5 个池子**逐字节复刻**;同账号永远同指纹(漂移 = 风控)。golden 测试把 Python 派生结果与 Go `deriveFingerprint` 输出逐账号比对,CI 红线。

---

## 5. 可视化登录 / 可视化操作(决策 #3:CDP screencast 1:1)

**方案对比:**

| 方案 | 机制 | 前端改动 | 部署成本 | 结论 |
|---|---|---|---|---|
| **CDP screencast + 截图保活(现状)** | `startScreencast` 推 JPEG 帧 + `captureScreenshot` 兜底 + `Input.dispatch*` 回灌 | **零**(协议冻结) | 无(headless 即可) | ✅ 选定 |
| noVNC(真桌面流) | Xvfb + VNC + noVNC | 大 | 高:每浏览器一个 X 显示,被迫 headful,资源翻倍 | ❌ |
| 截图轮询 | 纯定时 `captureScreenshot` | 中 | 低 | ❌ 延迟高、无输入回程 |

**实现要点(漏一条 = 生产黑屏,必须照搬 `viewer.go:107-431`):**
- **Go 继续做 WS 边缘:** 前端 WS 仍连 Go(`/api/v1/portal/.../viewer`,沿用 portal JWT + TenantGate + phase/归属校验),Go 把帧流**反向代理**到 Python 内部 WS `/internal/viewer/{session}`(Bearer,127.0.0.1)。前端**绝不直连 chromium**,多租户隔离不变;Python 不需要懂 portal JWT;Go 只做哑字节转发。
- **前端协议冻结:** `MetricInteractiveBrowser.vue` / `SelfMediaBrowserViewer.vue` 已写死 `frameMsg{type,data,device_width,device_height,scale,offset_top}` / `inputMsg{mouse|wheel|key|text|copy|cut}` / `statusMsg` / `clipboardMsg`。Python 产出/消费同样字段,前端一行不改。
- **命门:** screencast 只对前台 target 产帧 → `bringToFront` + **无条件 800ms 截图保活**(不依赖 screencast 启动成功);**先 ack 再写 WS**(顺序反了 chromium 30s 后 OOM);每个 CDP 调用现派生 3~4s 超时盒;功能键 `rawKeyDown + WindowsVirtualKeyCode`,可打印字符 `keyDown+Text`,中文 `insertText`;登录页视口收窄 1280×800(只对人脸面对的登录页,自动发文页保留指纹原始视口)。asyncio 用 `asyncio.wait_for` 取代 goroutine+select,逻辑等价。
- **WebRTC 不在 v1:** 灰度通过率 <90% 再考虑切 WebRTC(部署侧大改,不绑迁移)。

---

## 6. Go ↔ Python API 契约

**传输:REST(请求-响应)+ WebSocket(viewer 长流),不用 gRPC。** 理由:现栈已有 `gorilla/websocket`;无 protobuf 工具链负担;本地回环延迟可忽略。全部监听 `127.0.0.1`,每请求 `Authorization: Bearer <boot-token>`。

**端点草案(Python 侧):**
```
# 执行类(Go 编排层调用,长任务 Go 自带看门狗)
POST /v1/metric/ask              → AskResult         # 对应 prober.Ask
POST /v1/publish                 → PublishResult     # 对应 platform.Publisher.Publish
POST /v1/health/account          → HealthReport      # 账号活性

# 登录会话(有状态:Python 持 page 句柄)
POST   /v1/login/sessions        → {session_id}      # 开浏览器/收窄视口/先暴露再导航
GET    /v1/login/sessions/{id}   → {status, phase}   # 4 阶段状态机
POST   /v1/login/sessions/{id}/confirm               # manual_confirm
POST   /v1/login/sessions/{id}/captcha-solved        # metric Phase3
DELETE /v1/login/sessions/{id}                       # 关弹窗 → 取消 worker
POST   /v1/login/sessions/{id}/collect → CookieBundle# 收尾全量抓 cookies+storage

# 可视化(Go 反代 portal WS 到这里)
WS   /internal/viewer/{session_or_record}            # 帧/输入桥,协议同前端

# 运维/池
GET  /v1/pool/stats              → {slots, contexts, health}  # 接 admin sysstatus.go
POST /v1/pool/recreate           → {}                # 对应 RecreateBrowser
GET  /v1/chromium/status         → InstallStatus     # 透传/对齐现状态机
GET  /healthz                    → 200               # supervisor 存活探针
```

**数据结构(进程间 JSON,字段语义照搬现有契约):**
```jsonc
// POST /v1/publish 入参
{
  "platform_code": "toutiao",
  "proxy_url": "http://user:pass@ip:port",   // Go 已解密,明文经回环传入
  "account": {
    "id": 123, "tenant_id": 9, "platform_code": "toutiao",
    "account_name": "...", "login_name": "...",
    "cookies": { "domain":"...", "cookies":[{"name":"","value":"","domain":"","path":"","secure":false,"httpOnly":false}],
                 "extra":{}, "expiresAt":"", "localStorage":{}, "sessionStorage":{} },
    "extra_config": {}                          // 明文 JSON(搜狐子账号名等)
  },
  "article": {
    "id": 456, "title":"...", "content":"<md源>", "summary":"...",
    "cover_url":"...", "keywords":["..."],
    "cover_local_path":"/www/geo/storage/tmp/xxx.jpg",  // 浏览器 input 只吃本地路径
    "inline_images": { "原URL或/uploads相对路径":"本地绝对路径" }
  },
  "opts": { "dry_run": false, "schedule_at": null, "category":"...",
            "snapshot_dir":"/.../taskID", "callback_url":"http://127.0.0.1:8200/internal/pybrowser/step" }
}
// 出参 PublishResult
{ "url":"...", "preview_url":"...", "platform_post_id":"...", "published_at":"...",
  "error_code": null }   // 失败时归一为 8 码之一
```

**错误码契约必须 1:1:** `login_required / captcha / rate_limit / content_rejected / account_banned / platform_down / unsupported / unknown`。Python 在响应回 `error_code`,Go 据此走转投 / 标 banned / 退避 / 退费——**Go 分流逻辑完全不动**。Python 内部用异常类承载,出口序列化成这 8 个稳定码。映射现状:`prober.ErrLoginRequired/ErrCaptcha/ErrRateLimit/ErrAccountBanned/ErrPlatformDown/ErrUnknown` + `platform.ErrContentRejected/ErrUnsupported`。

**进度回调 OnStep:** Python 执行中把 `current_step/step_history` POST 回 Go `callback_url`(对应现状 `extra.current_step` 前端轮询);或并入 viewer 流。推荐独立轻量回调,解耦。

---

## 7. 进程管理(PySupervisor)

在 `app.go:592`(现 `a.browser = browser.New(...)`)旁构造 `PySupervisor`:
- **二进制解析(类比 installer.go):** `cfg.PyBrowser.BinPath` 显式 → 缓存目录 `storage/pybrowser/geo-pybrowser`(节点运行期从中心拉,见 §9)→ 缺失则 fail-fast / 降级回 Go。
- **拉起:** `geo-pybrowser --addr 127.0.0.1:8230`;**token 走环境变量** `GEO_PYBROWSER_TOKEN`(每次启动随机 32 字节 hex)**不走 argv**(防 `ps` 泄漏);把 Go 解析出的 `CHROMIUM_PATH`、`storage/` 路径、`headless` 经 env 透传。
- **端口:** 默认 `127.0.0.1:8230`(geo-server 占 8200);**绝不监听 0.0.0.0**,chromium 调试口恒 127.0.0.1。
- **健康 / 重启:** 后台轮询 `/healthz`(warm-up,失败不阻断 geo-server 启动);崩溃退避重启 + 熔断;熔断期间执行请求快速失败 → feature flag 回落 Go(过渡期保留)。
- **日志:** 捕获子进程 stdout/stderr 桥接 zap(类比 `rodZapLogger`),或落 `storage/logs/pybrowser.log`(lumberjack 滚动)。
- **生命周期:** geo-server `Shutdown` 时先 SIGTERM Python(留 30s 优雅窗口,对齐 `ShutdownTimeout` / `stop.sh`),超时 SIGKILL;Python 收 SIGTERM 后停收新活、关在途 page、回收 Chromium。
- **接管 admin 运维面:** `sysstatus.go` 的 `chromium.state` / `reinstall` / `install-deps` 改为透传 Python `/v1/chromium/status` 与 `/v1/pool/stats`。

---

## 8. 反检测指纹与真站资产(只能逐字搬,不能简化)

**这是迁移里最不能"重构"的部分。** 以下行为漏一条就会在真站翻车:
- `deriveFingerprint`(`browser.go:658-1003`):`FNV32a(salt+accountID)` 选池,4 个独立 salt 避免各维度同选第 1 个;`platformPool` 与 `uaPool` **同索引配对**(防 macOS UA 配 Win32)。
- 14 段 `OverrideJS`:webdriver / plugins / WebGL / `chrome.runtime` / `visibilityState`(**强制 visible**,否则豆包后台 lifecycle 暂停 SSE)/ permissions / connection / deviceMemory / Canvas 噪声(同账号稳定 seed)/ AudioContext / `cdc_` 清理 / Notification / getBattery。每段 try 独立失败静默。→ Python 用 `context.add_init_script` 逐段移植。
- `alignChromeVersion` + `buildUAMetadata`(`browser.go:436-554`):**命门**——只改 UA 字符串不改 `navigator.userAgentData` 会自相矛盾,jianshu/bilibili 据 Client Hints 校验一致性判异常 → 编辑器不初始化、标题框永不出现。先 `evaluate navigator.userAgent` 取真实版本对齐,再整套对齐 Client Hints。
- 登录视口收窄 1280×800(`viewport.go`):指纹池有 2560×1440,命中账号在 viewer(按 1280 压缩)里二维码被缩到一半没法操作。只对登录页 cap,自动发文/探测保留指纹原始视口。
- 上传:`set_input_files` 对隐藏 input 有效,**绝不点系统文件框**(headless 无)。
- 图床等待:轮询 `naturalWidth` 判上传完成(`WaitImagePreview`),**绝不固定 sleep**。

---

## 9. 打包与分发(决策 #4:节点运行期从中心拉取)

**本地开发:** `pybrowser/` 用 venv(`python -m venv .venv`)开发调试。

**构建 Linux 二进制:** PyInstaller `--onedir`(**不是 onefile**——onefile 每次解压到 `/tmp` 慢且打乱 Playwright driver 路径)。`--collect-all playwright`、`--collect-all ddddocr` 收 driver(node 子进程)与 onnx 模型。
- **硬约束:PyInstaller 必须在 Linux x86_64 上运行**(它不是交叉编译器),与现状 `deploy.ps1` 在 Windows 用 zig 交叉编译 Go 根本 divergence。→ `pybrowser/build-pybrowser.sh` 在 ubuntu/manylinux 容器里跑,产出 `pybrowser/dist/linux-amd64/geo-pybrowser/`。
- **Playwright chromium 不能被 PyInstaller 打进去** → 与现状一致:**chromium 不进包、运行期解析**。复用现有 `installer.go`(npmmirror/google 智能下载)+ `preflight.go`(.so/CJK 字体/t64/sudo)解析出的路径,`chromium.launch(executable_path=...)` 指过去,保住整套 Linux 部署投资。

**分发链路(决策 #4 = 节点运行期拉取,区别于"塞进 node zip"):**
1. `build-pybrowser.sh` 在 Linux 产出 onedir 产物(打成 `geo-pybrowser-linux-amd64.tar.gz` + sha256)。
2. `deploy.ps1` 新增步骤:**校验并把预构建产物拷到中心可服务的位置**(如 `release/dist/pybrowser/` 或中心 storage),缺失则 fail-fast(或 `-SkipPyBrowser` 降级为"仅 Go 回退路径")。中心 release tar.gz **不**额外塞 200MB 到每个 node zip。
3. 中心 geo-server 暴露一个**分发端点**(类比 chromium 智能下载),按 `os/arch/version` 提供 `geo-pybrowser-*.tar.gz` + sha256。
4. **节点启动期**:`PySupervisor` 解析二进制 → 缓存 `storage/pybrowser/<version>/geo-pybrowser` 不存在则从中心拉取 → 校验 sha256 → 解压 → 启动。版本随 geo-server 版本走;升级时拉新版。失败退避重试,期间 feature flag 回落 Go。
5. `node/release.go buildPackage` **不**拷 `geo-pybrowser`(决策 #4),只确保节点知道中心分发端点 URL。

**CGO / embedding 不被本次迁移移除:** zig→CGO=1 仍是**内置 embedding(fastembed/onnxruntime)** 必需,与浏览器无关。唯一能从 Go 卸下的 CGO 消费者是 `captchaocr`(B站过码)——Python `pip install ddddocr` 更自然,可把这块 onnxruntime+CGO 从 Go 删掉,**但 embedding 仍在,zig 依旧要装**(发布说明须讲清,免运维误以为可省 zig)。

**源码打包:** `pybrowser/` 源码 git 跟踪 → `pack-source.ps1` 自动入包。但其安全闸门会拒 `vendor\`、`node_modules\`、`*.exe`、`*.log`,因此 `pybrowser/.venv/`、`pybrowser/build/`、`pybrowser/dist/`、`pybrowser/__pycache__/` **必须 gitignore**(否则既炸闸门又把产物塞进源码 zip)。

**资源占用:** 每个常驻 Chromium ~150-400MB RSS;`max_slots` 默 2~4 → 浏览器侧 ~1-2GB;Python 进程(含 Playwright driver / ddddocr)~200-400MB。比现状"每代理一个 chromium 无上限"**更可控**。节点机内存建议 ≥4GB。

---

## 10. 迁移策略(双线并行,共享地基先行;灰度可回退)

**接口先收口(第 0 步,Go 侧零行为变更):** metric 的 `Prober` 现在**直接吃 `*browser.Manager` 具体类型**(`prober.go:22`),先抽成接口;selfmedia 侧已有 `platform.BrowserProvider`(`registry.go:40`)。让 Go 旧实现 `browser.NewProvider(a.browser)` 与新实现 `pybrowser.NewProvider(supervisor)` **实现同一 seam**。

**feature flag(对齐现有体系):** 加 `browser_engine = go | python`,粒度 = 按动作(metric/selfmedia)× 按租户 × 按平台。落 `systemsettings`(热配,5s 刷新)+ `organizations.*` 覆盖。默认 `go`。即时回退:翻 flag 即回 Go,**无需重新部署**(过渡期 Go 旧路径保持编译在内);Python 熔断时 supervisor 也可自动回落。

**双线并行的工程顺序:** 共享地基(§4 池 + §8 指纹 + §5 viewer + 登录会话 + §6 API + §7 supervisor + §9 分发)是两条线的公共底座,**先建一次**;之后:
- **测评线**:`RuleProber` 单引擎,行为全在 `metric_rules` JSON DSL(含内嵌 JS,Python `page.evaluate` 复用,**admin 规则零改**)。爆炸半径小(失败 = 一条 failed query + 幂等退费),先灰度;可对同一 query 影子跑 Go+Python 比对可见度/rank/正文抽取(不计费只采差异)。
- **自媒体线**:9 份手写 publisher,按复杂度分级、逐平台 flag、真站验证后放量。

**9 publisher 工作量分级与顺序(`platform/*` 复杂度):**
1. **低(先做,验框架):** `cnblogs`(几乎不设防,HTTP fetch+FormData,监听响应码)、`jianshu`(降级 HTML,计数判完成)。
2. **中:** `csdn`(CKEDITOR `setData` + 标签必填 + hosts 钉 IP)、`zhihu`(Draft.js 合成 paste + 封面)、`baijiahao`(UEditor iframe + 草稿清空防标题雪崩)、`sohu`(两段进编辑器 + 企业子账号 + Quill `dangerouslyPasteHTML`)。
3. **高(最后,真站逆向最深):** `toutiao`(CDP 监听 `/article/publish` body.code,7050 瞬时重试;分段;封面顺序陷阱;isTrusted 播种)、`bilibili`(shadow DOM + filechooser 拦原生框 + gaia 字符码 ddddocr 过码 + 嵌套 iframe)、`netease`(自适应探测 + hint-card 定位 docId,**真站未定型**)。

每平台:合成事件优先(抗共享浏览器抢焦点的静默落空)、`set_input_files` 对隐藏 input、发布判定三套(URL 跳转 / 成功文案 / `page.on("response")` 监听)、DryRun smoke 真账号校准。**禁假站自测当交付**(真站契约只能真站验证)。

---

## 11. 风险与缓解

| 风险 | 影响 | 缓解 |
|---|---|---|
| per-context proxy 在某站 auth 失效 / hosts 钉 IP 失灵 | 该平台不通 | 真站验证为放量前置;Go 保留 `net.DialTimeout` 预检;必要时该平台回落 browser-per-proxy |
| Playwright 钉版 vs installer chromium 版本耦合 | 某些 CDP 行为差异 | config 开关二选一(复用 installer / `playwright install` 钉版);真站回归;`alignChromeVersion` 必照搬 |
| PyInstaller 必须 Linux 构建 | 发布流程 divergence | `build-pybrowser.sh` + Docker/CI;deploy.ps1 只校验拷贝;文档明示 |
| 节点运行期拉取失败 / 中心分发端点不可达 | 节点浏览器不可用 | 退避重试 + 本地缓存复用旧版本 + feature flag 回落 Go;首次拉取前置健康检查 |
| 9 publisher 真站回归海量、只能真站验 | 发错文 / 封号 | 双跑影子 + DryRun + 逐平台 flag + 低→高顺序 |
| 指纹派生漂移 | 风控批量识别 | FNV 5 池逐字节移植 + golden 测试对齐 Go 输出 |
| viewer 跨进程 page 句柄 | use-after-close 竞态 | **不跨进程**:viewer 在 Python 内,Go 只反代 WS |
| 计费正确性与浏览器卡死耦合 | 错扣费 | 编排 + 计费全留 Go;Python 失败映射 8 码;退费幂等不动 |
| asyncio 事件循环被某操作长阻塞 | 整服务停摆 | 所有浏览器调用 `asyncio.wait_for` 超时;CPU 重活(图片转码)丢 `run_in_executor` |

---

## 12. 目录结构与接线点

**新增目录 `geo_system/pybrowser/`:**
```
pybrowser/
  README.md  requirements.txt  build-pybrowser.sh  geo_pybrowser.spec  .gitignore
  app/
    main.py        # FastAPI + lifespan + uvicorn 入口(--addr / 环境变量 token)
    config.py      # 环境变量配置(addr/token/chromium_path/storage/headless/池容量)
    auth.py        # Bearer 依赖(127.0.0.1 + token)
    logging.py     # JSON 日志到 stdout(Go 桥接)
    errors.py      # 8 码 ↔ 异常类
    pool/  pool.py slot.py identity.py fingerprint.py
    prober/  rule_prober.py common.py        # 移植自 metric/prober
    publishers/  base.py registry.py <平台>.py
    api/  health.py metric.py publish.py login.py viewer.py
  tests/  test_fingerprint_golden.py ...
```

**Go 侧接线点(绝对路径):**
- `E:\yxj_geo\geo_system\server\internal\app\app.go`(约 592 行,`browser.New(...)` 旁构造 `PySupervisor` + `pybrowser.NewProvider`)
- `E:\yxj_geo\geo_system\server\internal\domain\metric\prober\prober.go`(把 `*browser.Manager` 抽成接口 seam)
- `E:\yxj_geo\geo_system\server\internal\domain\platform\registry.go`(`BrowserProvider`/`PageSession` 已是 seam)、`infra\browser\adapter.go`(现有 Go 适配器雏形)
- `E:\yxj_geo\geo_system\server\internal\domain\metric\prober\viewer.go`(1:1 移植到 Python;前端 `portal-web\src\views\metric\MetricInteractiveBrowser.vue` / `selfMedia\SelfMediaBrowserViewer.vue` 零改)
- `E:\yxj_geo\geo_system\server\deploy.ps1`(新增 `Build-PyBrowser` 校验拷贝;分发到中心可服务位置)
- `E:\yxj_geo\geo_system\pack-source.ps1`(`pybrowser\.venv|build|dist` 必须 gitignore)
- `E:\yxj_geo\geo_system\server\internal\domain\node\release.go`(决策 #4:**不**拷二进制进 node zip,改运行期拉取)

---

## 13. 验收门(真站验证清单,放量前必过)

- [ ] per-context proxy 在 9 自媒体 + 各 AI 平台代理 auth 生效
- [ ] CSDN `/etc/hosts` 钉 IP 在 Python+Playwright 下仍生效(或 Go 预检兜底)
- [ ] 同进程多 context 多代理网络隔离无串味
- [ ] 指纹 golden 测试:Python 派生 == Go `deriveFingerprint`(逐账号)
- [ ] viewer:扫码登录全程不黑屏(含 CSDN);功能键/中文输入/剪贴板回灌正确
- [ ] 测评影子双跑:可见度命中/rank/正文抽取与 Go 一致
- [ ] 每个 publisher:DryRun 真账号 smoke 通过;发布判定三套命中;错误归一 8 码正确
- [ ] 节点运行期拉取 geo-pybrowser:sha256 校验 + 缓存复用 + 拉取失败回落 Go
- [ ] geo-server Shutdown 优雅退出 Python(30s 窗口 + SIGKILL 兜底)

---

## 14. 实现状态(2026-06-26 全量落地)

| 模块 | 实现 | 验证 |
|---|---|---|
| Python 服务骨架 + 配置/鉴权/日志/错误码 | `pybrowser/app/{main,config,auth,logging,errors,schemas}.py` | 服务可启,/healthz 通 |
| 常驻池 per-context proxy(slot/identity/pool 状态机 + 租约 + LRU + heartbeat 自愈) | `app/pool/*` | 单测 |
| **可插拔驱动**(patchright 默认 / playwright 回落 / drissionpage 接口) | `app/drivers.py` | 单测(选择/回落) |
| 反检测指纹(逐字节移植 Go + Client Hints + WebRTC/字体/Worker 硬化) | `app/pool/fingerprint.py`、`deploy/setup-fonts.sh`、`docs/pybrowser-anti-detection.md` | **16 账号 Go golden 零漂移** |
| 测评 RuleProber + common + metric API | `app/prober/*`、`app/api/metric.py` | 纯函数单测 |
| viewer screencast 双向桥 + 4 阶段登录会话 | `app/viewer/*`、`app/api/{viewer,login}.py` | 前端协议逐字段比对零改 |
| 9 platform publisher + browserkit + 自动注册 | `app/publishers/*`、`app/api/publish.py` | **9 平台全注册**,74 测试过 |
| Go PySupervisor(拉起/守护/退避重启/SIGTERM/日志桥接) | `server/internal/infra/pybrowser/supervisor.go` | 双平台编译/vet |
| Go 动作级 engine seam + browser_engine flag + client + pyPublisher + 路由 + 影子(日志版) | `prober/engine*.go`、`browserengine/*`、`infra/pybrowser/client.go`、`selfmedia/pypublisher.go` | **go build/vet/交叉编译全 exit 0** |
| 二进制分发(本地 archive 解压 + 运行期拉取 + sha256) | `infra/pybrowser/dist.go`、`build-pybrowser.sh`、`deploy.ps1` Pack-PyBrowser | 编译 |

**Go ↔ Python 真实契约(以 Python schemas.py 为准,纠正了初版规格)**:cookie 字段 **camelCase**(`httpOnly`/`localStorage`);截图走**共享 storage 路径**(非 base64);执行类失败 **HTTP 200 + body error_code**(in-band,非状态码);`AskRequest` 必带 `rule` dict(Go 下发 DSL,Python 不读 DB);`PublishRequest` 的 `proxy_url` 顶层、其余在 `opts`。

### 14.1 分发收尾(剩余集成)
- **中心分发端点(节点拉取的服务端)**:supervisor 的 `DistURL` 拉取逻辑已就绪(sha256 校验 + 解压);中心需暴露一个**受节点联邦密钥鉴权**的静态端点提供 `dist/pybrowser/geo-pybrowser-linux-amd64.tar.gz(.sha256)`,节点配置 `pybrowser.dist_url` + `dist_token`。当前中心**本地 archive 解压**已开箱即用(`deploy.ps1` 把产物放 `release/dist/pybrowser/`,supervisor 默认从 `<exeDir>/dist/pybrowser` 解压)。
- **admin 运维面**:`sysstatus` 接 `/v1/pool/stats` 与 `/v1/chromium/status`(透传 supervisor)。
- **旧路径清理**:过渡期保留 Go 浏览器路径;稳定后可把 `captchaocr`(onnxruntime+CGO)从 Go 卸到 Python `ddddocr`(zig/embedding 仍保留)。
- **viewer Go WS 反代边缘**:仅当登录也迁 Python 时才需(当前 Login 走 Go、cookie 桥接 Python,端到端已闭环);规格见 viewer 移植产出。

### 14.2 真站验证(只能本地 docker + 已存 cookie,放量前必过)
见 `docs/pybrowser-anti-detection.md §5` + §13。核心:CreepJS/browserleaks/豆包实测、每平台 DryRun smoke、per-context proxy auth + CSDN hosts 钉 IP、指纹 golden 已过。
