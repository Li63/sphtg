# 媒体矩阵（Windows 桌面端 / macOS 内部联调）

Windows 客户端支持本机账号登录态同步，以及由企业端发起的自媒体桌面发布任务。发布任务由原生 `PublishCoordinator` 作为唯一主 Agent；登录后只维持心跳，用户在等待横条点击“开始发布”才会单线程领取任务，并调度 Python sidecar 中固定的平台子 Agent 在可见 Google Chrome 中执行。一次点击会处理到队列首次为空，之后的新任务仍需再次手动开始。0.2.94 起，正常客户端为这一轮的每次领取显式请求 `batch_auto_final`；服务端通过门禁后在租约中持久化 `batch_auto_final`，对客户端签发 `auto_final`。没有点击不会领取，旧客户端保持既有模式，结果未知不会自动重试。

macOS 仅提供本地联调包，不是生产分发目标：使用 macOS Keychain 保存设备会话；包采用 ad-hoc 签名并明确标记为 Internal Test。生产仍以 Windows DPAPI、Job Object 和正式代码签名包为准。

人工可随时直接操作发布页；标题、正文、图片、标签等普通操作与 Agent 并行，不会暂停自动执行。导航离开编辑器、新开或关闭标签页、切换账号等会改变任务身份的操作仍会暂停并要求安全校验。人工可发起最终提交，但浏览器会先拦截原始点击；主 Agent 完成页面复检和服务端持久化检查点后，子 Agent 才会对人工所点的同一个按钮代点一次。自动提交和人工发起提交共用同一个单次提交闩锁。客户端仍不包含 AI 查询、远程 viewer 或动态工作流 DSL。

发文时由用户明确选择桌面版或线上发布，不需要在系统设置中另开桌面发布开关。桌面版仅对客户端内置、已经过安全验收的平台开放；任务开始执行后不会自动切换渠道。

## 安全边界

- 企业入口由产品编译为 `https://geo.shanxiqilaike.com`，桌面用户不能修改，Portal 登录页固定为 `/portal/login`。生产构建不接受任何 HTTP；仅显式使用 `desktopdev` build tag 的开发构建允许通过 ldflags 换成 loopback HTTP。
- 企业密码仅用于设备登录请求，不落盘。access token 只保存在进程内存。
- Windows 使用 DPAPI `CurrentUser` 加密保存 refresh token 和 Ed25519 设备私钥；macOS 使用登录用户的 Keychain。其他不受支持的平台只提供进程内测试存储，不持久化。
- Refresh 与所有受保护接口都带 Ed25519 proof-of-possession 签名；签名覆盖 method、RequestURI、请求体哈希、时间戳、一次性 nonce、access token 哈希。
- Bundle 上传前按服务端 `allowed_origins` 校验 Cookie domain 与 storage origin；限制总 JSON 2 MiB、Cookie 500 个、storage key+value 合计 1 MiB。
- sidecar stderr 经脱敏后才进入日志。客户端不记录密码、token、Cookie 值、storage 或代理 URL。
- 每个企业同时只有一个有效发布设备；企业管理员和普通企业成员均可注册或替换，后注册的设备会使旧设备失效。单客户端同时只执行一个发布任务。
- 素材通过签名接口逐个下载，校验 SHA-256；单文件 12 MiB、单任务 96 MiB。任务临时目录在成功、失败、取消或退出时清理。
- 最终检查点后失联、崩溃或结果不确定统一进入 `unknown`，禁止自动重试和删除。
- Windows sidecar 加入带 `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` 的 Job Object；客户端退出会清理整个浏览器进程树。Unix 开发环境使用独立进程组。

## 目录

- `app.go`：Wails 暴露接口与登录流程编排。
- `publish_coordinator.go`：主 Agent、租约、事件补报、素材校验与最终检查点协调。
- `internal/api`：`desktop-login-v1` 云端契约客户端。
- `internal/sidecar`：newline-delimited JSON stdio sidecar 封装、Bundle camelCase 转换。
- `internal/credential`：Bundle v2 origin/domain/大小校验与兼容字段归一化。
- `internal/securestore`：Windows DPAPI、macOS Keychain 与其他平台测试存储。
- `frontend`：Vue 3/Vite 登录与账号选择 UI。

## pybrowser stdio 契约

生产包只把 `geo-pybrowser-stdio.exe` 放在 `GeoLoginAssistant.exe` 同目录，不再携带 Chromium。客户端会检测并启动 Windows 上已安装的 Google Chrome Stable；每次登录使用独立临时上下文，不读写用户的日常 Chrome 配置。开发时可用 `GEO_DESKTOP_SIDECAR` 指定 sidecar 绝对路径。

每行一个 JSON request/response：

```json
{"jsonrpc":"2.0","id":1,"method":"open","params":{"sessionId":"42","platformCode":"doubao","loginUrl":"https://..."}}
{"jsonrpc":"2.0","id":1,"result":{"sessionId":"42","status":"waiting","phase":"interactive_login","loggedIn":false}}
```

客户端使用以下方法：

- `open`
- `status`
- `confirm`
- `collect`
- `close`
- `publishStart`
- `publishStatus`
- `publishPause`
- `publishResume`
- `checkpointAck`
- `publishCancel`
- `publishClose`

`login.collect` 返回 camelCase Bundle v2；客户端转换成 snake_case 上传，并把 primary origin 的 storage 同步写入兼容字段 `local_storage`、`session_storage`。

发布侧的 `controlChanged`、`humanActivity`、`checkpointRequest`、`publishComplete` 等异步事件由 `publishStatus(afterSequence)` 按会话单调序号返回；原生主 Agent 逐条持久化到云端后再推进游标。这样 stdio 仍保持一问一答，不允许 sidecar 绕过主 Agent 主动修改云端状态。

sidecar 必须把第三方浏览器显示给当前桌面用户，不得开放本地 TCP 监听端口。stdout 仅允许协议 JSON；诊断信息写 stderr 且不得包含登录态。

## 本地开发

要求：Go 1.23+、Node.js 20+、npm、Wails CLI v2。

```powershell
cd geo_system\desktop-login\frontend
npm install
npm run build

cd ..
go test ./...
go install github.com/wailsapp/wails/v2/cmd/wails@v2.10.2
wails dev -tags desktopdev
```

开发服务器可使用 `-tags desktopdev -ldflags "-X main.compiledEnterpriseOrigin=http://localhost:8200"`。真实企业入口不允许 HTTP。

## Windows 构建

在 Windows 10 2004+ / Windows 11 x64 构建机执行。先生成包含登录能力和固定桌面发布子 Agent 的 sidecar：

```powershell
cd geo_system\pybrowser
.\build-desktop-windows.ps1
```

脚本使用 `requirements-desktop.txt` 和 `geo_pybrowser_stdio.spec` 生成 one-file `geo-pybrowser-stdio.exe`，固定打包 19 个自媒体平台发布器。代码打包不等于允许生产派发：每个平台须单独完成桌面验收，服务端仍默认拒绝未验收平台。sidecar 排除 HTTP API、AI probe、PDF/OCR、viewer 和调试转储模块。

生产 MSIX（证书须已安装在当前用户证书库，Publisher 必须与证书 Subject 完全一致）：

```powershell
cd geo_system\desktop-login
.\scripts\package-msix.ps1 `
  -Publisher "CN=Your Company" `
  -CertificateThumbprint "0123456789ABCDEF..." `
  -Version "0.2.67.0" `
  -AppInstallerUri "https://downloads.example.com/GeoLoginAssistant.appinstaller"
```

内部 POC 可显式加 `-SkipSign`；该产物不得对外分发。脚本会构建 Wails 和 sidecar，签名主程序和 sidecar，生成并签名 MSIX；提供 `AppInstallerUri` 时同时生成自动更新清单。

需要传统单文件 EXE 安装程序时，安装 NSIS 3 后执行：

```powershell
.\scripts\package-exe.ps1 `
  -Version "0.2.67.0" `
  -Publisher "Your Company" `
  -CertificateThumbprint "0123456789ABCDEF..."
```

内部 POC 可显式加 `-SkipSign`，已有主程序和 sidecar 构建产物时可再加 `-SkipBuild`。`-SkipBuild` 只跳过编译；EXE/MSIX 脚本仍会对现有冻结 sidecar 强制执行 `--selfcheck` 和 stdio `ping`/`shutdown` 响应校验，任何失败都会停止组包。安装器使用 NSIS 的 zlib 压缩模块，采用当前用户安装，不请求管理员权限，默认安装到 `%LOCALAPPDATA%\Programs\Geo Login Assistant`。`-SkipSign` 产物的安装器 PE `Comments`/`SpecialBuild` 会明确标记 `Internal Test - Unsigned`。未签名 EXE 会触发 Windows SmartScreen/未知发布者提示，不得用于正式对外分发。

正式发布前必须：

1. 对主程序、sidecar、安装包做同一发布者代码签名。
2. 在干净 Windows 10/11 VM 验证 DPAPI、Job Object、WebView2、安装/升级/卸载。
3. 验证客户端退出、崩溃、注销 Windows 用户时 Chrome 子进程全部终止。
4. 用测试账号走完整登录态同步和桌面发布 dry-run；先核对既有记录、检查点和平台文章 ID。0.2.94 的正常客户端只有在用户点击“开始发布”后才请求本轮自动最终提交；服务端对每条任务独立复核平台验收、账号、熔断和去重。结果未知禁止自动重试。

完整门禁和证据清单见 [`docs/desktop-publish-acceptance.md`](../docs/desktop-publish-acceptance.md)。

## macOS 联调包

Apple Silicon Mac 上默认构建连接线上企业服务的内部签名测试包：

```bash
cd geo_system/desktop-login
GEO_GO_BIN=/tmp/geo-go-toolchain/go/bin/go \
  ./scripts/package-mac.sh
```

默认包内置 `https://geo.shanxiqilaike.com`，不带 `desktopdev` 标签，生成 ad-hoc 签名的 `build/macos/MediaMatrix-0.2.94-macos-arm64-online-internal.dmg`。ad-hoc 签名仅用于内部联调，不得作为正式对外分发签名。正式任务仍只在手动点击“开始发布”后领取。0.2.94 要求服务端为本轮签发 `auto_final`；若旧服务端返回人工模式，客户端会在打开浏览器前释放任务并停下。页面预检查、无人操作等待、倒计时及单次自动最终提交仍由 sidecar 执行；人工介入会取消倒计时，结果未知禁止自动重试。

真实后台的最终提交前验收使用单独的 `--acceptance-dry-run` 包：它固定连接上述 HTTPS 企业入口，从原生界面选择目标账号和文章并调用设备签名的目标文章 dry-run 接口，生成 `build/macos/MediaMatrix-0.2.94-macos-arm64-acceptance-dry-run.dmg`，使用独立的应用标识与名称“媒体矩阵-模拟任务”。普通线上包仍不开放模拟入口；验收包不能执行最终提交。目标文章 dry-run 须待对应服务端接口部署后才可在真实后台运行。

```bash
./scripts/package-mac.sh --acceptance-dry-run
```

只有本地开发需要时才显式启用 loopback 和 `desktopdev`：

```bash
./scripts/package-mac.sh --local-origin http://127.0.0.1:8200
```

## 云端接口

客户端使用：

- `POST /api/v1/public/desktop/auth/login`
- `POST /api/v1/public/desktop/auth/refresh`
- `GET /api/v1/desktop/platforms`
- `GET /api/v1/desktop/accounts`
- `POST /api/v1/desktop/login-sessions`
- `POST /api/v1/desktop/login-sessions/:id/credentials`
- `POST /api/v1/desktop/login-sessions/:id/confirm-candidate`
- `GET /api/v1/desktop/login-sessions/:id`
- `DELETE /api/v1/desktop/login-sessions/:id`
- `POST /api/v1/desktop/executor/heartbeat`
- `POST /api/v1/desktop/publish-tasks/claim`
- `GET /api/v1/desktop/publish-tasks/:id/assets/:assetId`
- `POST /api/v1/desktop/publish-tasks/:id/events`
- `POST /api/v1/desktop/publish-tasks/:id/lease/renew`
- `POST /api/v1/desktop/publish-tasks/:id/final-submit-checkpoint`
- `POST /api/v1/desktop/publish-tasks/:id/complete`
- `POST /api/v1/desktop/publish-tasks/:id/fail`
- `POST /api/v1/desktop/publish-tasks/:id/release`

access token 通过 `Authorization: Bearer` 发送。除公开登录外，请求同时发送 `X-Geo-Device-Id`、`X-Geo-Timestamp`、`X-Geo-Nonce`、`X-Geo-Signature`；refresh 的签名按空 access token 计算。客户端不复用 Portal Cookie/JWT。
