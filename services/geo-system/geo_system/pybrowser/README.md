# geo-pybrowser

geo_system 的**浏览器执行层**(Python / Playwright / asyncio)。把 AI 测评(`metric/prober`)
与自媒体发文(`platform/*` 9 平台)的全部浏览器操作从 Go go-rod 抽到这里。

- **定位**:纯浏览器执行器。队列 / per-tenant 串行 / 去重 / 计费 / 代理分配 / cookie 解密**全留 Go**。
- **常驻池**:N 个常驻 Chromium + per-context proxy,换代理/cookie/账号不重启进程。
- **可视化**:CDP screencast 1:1 复刻现 viewer,前端协议冻结零改;Go 持 portal JWT 做 WS 反代边缘。
- **由 Go 管理**:geo-server 的 `PySupervisor` 拉起本服务为子进程,只监听 `127.0.0.1:8230` + Bearer。

> 总纲见 [`../docs/pybrowser-migration-design.md`](../docs/pybrowser-migration-design.md)。

## 本地开发

```bash
cd pybrowser
python -m venv .venv
# Windows: .venv\Scripts\activate    Linux/mac: source .venv/bin/activate
pip install -r requirements-dev.txt
playwright install chromium          # 仅本地开发用;生产复用 Go installer 的 chromium

# 起服务(token 必填,否则鉴权 fail-closed)
GEO_PYBROWSER_TOKEN=devtoken python run.py --addr 127.0.0.1:8230
# 健康检查
curl -s http://127.0.0.1:8230/healthz
curl -s -H "Authorization: Bearer devtoken" http://127.0.0.1:8230/v1/pool/stats
```

未安装 Playwright 时服务仍可启动:池标记为不可用,`/healthz` 与管理端点正常,执行端点回 `platform_down`。

## 配置(环境变量)

| 变量 | 默认 | 说明 |
|---|---|---|
| `GEO_PYBROWSER_TOKEN` | (空,fail-closed) | 与 Go 共享的本次启动随机 Bearer |
| `GEO_PYBROWSER_HOST` / `_PORT` | `127.0.0.1` / `8230` | 监听地址(恒回环) |
| `GEO_PYBROWSER_CHROMIUM_PATH` | (空) | Go installer 解析出的 chromium 路径 |
| `GEO_PYBROWSER_STORAGE_DIR` | (空) | 与 geo-server 共享的 storage 根 |
| `GEO_PYBROWSER_HEADLESS` | `true` | 生产恒 true |
| `GEO_PYBROWSER_DRIVER` | `patchright` | 浏览器驱动(可插拔):`patchright`(默认,undetected)\| `playwright`(回落)\| `drissionpage`(暂未实现) |
| `GEO_PYBROWSER_MAX_SLOTS` / `_MIN_SLOTS` | `3` / `0` | 常驻 Chromium 数 / 预热数 |
| `GEO_PYBROWSER_MAX_CTX_PER_SLOT` / `_MAX_TOTAL_CTX` | `8` / `24` | context 容量 |

## 构建 Linux 二进制

```bash
# 必须在 Linux x86_64(PyInstaller 不能跨平台);用容器或 WSL2。
bash build-pybrowser.sh
# 产物:dist/geo-pybrowser-linux-amd64.tar.gz (+ .sha256),供中心分发、节点运行期拉取。
```

## 构建 Windows 桌面登录 sidecar

```powershell
.\build-desktop-windows.ps1
# 构建脚本会对冻结 exe 强制执行 --selfcheck，并校验 stdio ping/shutdown
# 的两条 JSON-RPC 响应；这些检查不要求构建机安装 Chrome，也不能跳过。
# 装有 Chrome Stable 的验收机可另跑 geo-pybrowser-stdio.exe --selfcheck-chrome
```

桌面 sidecar 不下载或携带 Playwright Chromium。运行时使用 Windows 已安装的
Google Chrome Stable（默认 `channel="chrome"`）；桌面宿主也可通过
`GEO_PYBROWSER_CHROMIUM_PATH` 传入已校验的系统 Chrome 绝对路径。

stdio 为每行一条 JSON-RPC，`stdout` 只输出协议，运行日志只写脱敏后的
`stderr`。新建/重登录使用 `open → collect → close`；打开已有账号使用
`openAuthenticated`，参数为原 `open` 参数加 `homeUrl` 和 `bundle`(CookieBundle v2)。
登录态仅注入 `allowedOrigins` 内的临时 BrowserContext；保存复用 `collect`，
放弃复用 `close`，用户自行关闭 Chrome 窗口只丢弃本次更改。

## 目录

```
app/
  main.py config.py auth.py logging.py errors.py schemas.py
  pool/        pool.py slot.py identity.py fingerprint.py   # 常驻池 + 反检测指纹(阶段2 对齐 Go)
  prober/      rule_prober.py common.py                     # 测评引擎(阶段4)
  publishers/  base.py registry.py <平台>.py                # 自媒体(阶段5)
  api/         health.py metric.py publish.py login.py viewer.py
run.py  build-pybrowser.sh  geo_pybrowser.spec
tests/
```

## 实现进度

| 阶段 | 内容 | 状态 |
|---|---|---|
| 1 | 服务骨架 + 常驻池(per-context proxy) + Go PySupervisor | 进行中(骨架已立) |
| 2 | 反检测指纹逐字节移植 + golden 对齐 | 待办 |
| 3 | 可视化登录 viewer(screencast 1:1) + 4 阶段登录 | 待办 |
| 4 | 测评 RuleProber 移植 + 灰度双跑 | 待办 |
| 5 | 自媒体 9 publisher(低→中→高)+ 逐平台 flag 真站验证 | 待办 |
| 6 | 打包分发(节点运行期拉取) + 运维面 + 旧路径清理 | 待办 |
