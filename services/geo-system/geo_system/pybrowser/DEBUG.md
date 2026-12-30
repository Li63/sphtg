# pybrowser 平台发布调试指南

调试某个自媒体平台的 publisher(选择器/流程/反检测）出错时,用这套流程在本地直接跑一遍、把
**一切能 debug 的浏览器信息与控制台输出全量留档**,然后对照产物改 `app/publishers/<平台>.py`。

两件工具:
- **`geoctl export-cookies`**(Go CLI):把本地系统里已存的某账号 cookie 解密成 devtest 能吃的 JSON。
- **`app/devtest.py`**(Python CLI):用该 cookie 直驱单个平台的 publisher 跑一遍,全量留档。

> 纯执行器调试:**不连业务 DB、不计费、不去重、不查每日上限**(那些不变量在 Go 后端,调试不需要)。
> 默认 **dry_run**(走到最终「确认发布」前停,绝不真发);要真发加 `--real`。

---

## 一条龙(PowerShell)

```powershell
# 1) 解密导出某账号 cookie(--account = platform_accounts.id 的存活账号)
.\geoctl.exe export-cookies --config configs\config-py.yaml --account 5 > ck.json

# 2) 拷进容器,跑该平台(dry_run;全量留档)
docker cp ck.json geo-pybrowser-py:/tmp/ck.json
docker exec geo-pybrowser-py python -m app.devtest --platform toutiao --cookies /tmp/ck.json

# 3) 取回全部产物
docker cp geo-pybrowser-py:/app/devtest-out .\devtest-out
```

> ⚠ **别用 Git Bash 直接跑 `docker exec ... --out /app/xxx`**:MSYS 会把 `/app/...` 误转成
> `E:/Tools/Git/app/...`,产物写错地方。用 **PowerShell**,或 bash 里加 `MSYS_NO_PATHCONV=1`。

---

## Step 1 — 导出 cookie:`geoctl export-cookies`

```powershell
.\geoctl.exe export-cookies --config configs\config-py.yaml --account <id> > ck.json
# 或写到文件:--out ck.json(此时 stdout 不输出 JSON)
```
- `--account` = `platform_accounts.id`。列存活账号:
  ```powershell
  docker exec geo-mysql-py mysql -uroot -prootpass -N -e `
    "SELECT id,platform_code,account_name FROM yuanxujie_geo.platform_accounts WHERE deleted_at IS NULL ORDER BY id;"
  ```
- 只读一行 + 用 config 的 `master_key` 解密,**不写库**;软删账号会被拒(`record not found`)。
- stdout 是纯 JSON(便于 `> ck.json`),进度/提示走 stderr。
- 没有现成账号?也可在浏览器登录该平台后手动导出 cookie,按 `python -m app.devtest --print-sample` 的格式写 JSON。

## Step 2 — 跑 publisher:`python -m app.devtest`

```powershell
docker exec geo-pybrowser-py python -m app.devtest --platform <code> --cookies /tmp/ck.json
```
常用开关:

| 开关 | 作用 |
|---|---|
| `--platform <code>` | 平台:`toutiao/baijiahao/zhihu/csdn/cnblogs/jianshu/sohu/netease/bilibili` |
| `--cookies <file>` | cookie JSON(Step 1 产出);格式见 `--print-sample` |
| `--real` | **真实发布**(默认 dry_run,只走到最终发布前) |
| `--article <file>` | 自定义测试文章 JSON(缺省用内置长文,够过各平台最小长度校验) |
| `--keep-storage` | 额外导出终态 cookie/localStorage/sessionStorage(**含登录态密钥**) |
| `--no-trace` | 不录 `trace.zip`(省时省盘) |
| `--allow-no-cookies` | 允许空 cookie(只调导航/未登录态) |
| `--out <dir>` | 产物根目录(容器内默认 `./devtest-out` = `/app/devtest-out`) |
| `--print-sample` | 打印 cookie/文章 JSON 样例后退出 |

产物落在 `<out>/<平台>-<时间戳>/`。

## Step 3 — 看产物

| 文件 | 是什么 | 怎么看 |
|---|---|---|
| **`trace.zip`** ⭐ | Playwright 完整追踪:逐动作的 DOM 快照、截图、网络、源码 | 见下方「trace viewer」,**定位卡在哪一步最强** |
| `meta.json` | 结果摘要:`outcome`/`error_code`/`error_detail`/`final_url`/计数/耗时 | 先看它,一眼知道成没成、卡哪、错什么 |
| `zz-final.jpg` | 终态截图(成功或失败定格) | 直接看图 |
| `page.mhtml` | 自包含页面快照(含资源) | 浏览器直接打开,还原案发现场 |
| `page.html` | 终态 DOM | 搜你期望的选择器在不在 |
| `visible-buttons.txt` | 终态页面可见按钮文案 | 对照 publisher 找的按钮文案是否变了(如头条「预览并发布」) |
| `network.jsonl` | 所有请求/响应/失败(每行一条 JSON) | `Select-String` 关键 API,看发布请求有没有发出、响应码多少 |
| `browser-console.jsonl` | 浏览器 `console.*` | 看页面脚本报的错/提示 |
| `page-errors.txt` | 页面未捕获 JS 异常 | 页面挂了会有 |
| `dialogs.txt` | alert/confirm/prompt(已自动 dismiss) | 有没有意外弹窗打断流程 |
| `NN-<步骤>.jpg` | publisher 每报告一步的截图(须 publisher 调 `on_step`) | 多数平台暂未加 on_step → 没有此文件属正常,用 trace 代替 |
| `run.log` | 控制台全量镜像(人读输出 + JSON 日志) | 整体回看这次跑的全过程 |
| `logs.jsonl` | 结构化日志(池/publisher/devtest,含异常栈) | 查 Python 侧报错细节 |
| `storage-final.json` | 终态 cookie+localStorage+sessionStorage(仅 `--keep-storage`) | 看登录态/storage 是否如预期 |

### trace.zip 怎么看 ⭐

`trace.zip` 是这套工具里最有用的产物——它按动作时间线记录了每一步的 **DOM 快照 + 截图 + 网络 + 源码**,
能直接拖动时间轴看"点了某按钮后页面变成什么样"。两种打开方式:

- **零安装(推荐)**:浏览器打开 <https://trace.playwright.dev> → 把 `trace.zip` 拖进去
  (纯本地解析,不上传服务器)。
- **本地 CLI**:装了 Playwright 的机器上 `playwright show-trace trace.zip`
  (或 `npx playwright show-trace trace.zip`)。

> patchright 产出的 trace 与官方 Playwright trace viewer 完全兼容。

---

## 改规则的迭代循环

容器里的 python 是**构建时打进镜像的**(无挂载、无热重载),所以改完 publisher 要重建镜像再测。
推荐用**一次性容器**测最新代码(不动正在跑的服务容器):

```powershell
# 1) 改 app/publishers/<平台>.py
# 2) 重建镜像
docker build -t geo-pybrowser:dev E:\yxj_geo\geo_system\pybrowser

# 3) 用全新镜像起一次性容器跑(挂 cookie 进去、产物挂出来)
docker run --rm `
  -e GEO_PYBROWSER_TOKEN=devtest -e GEO_PYBROWSER_HEADLESS=true `
  -v ${PWD}\ck.json:/tmp/ck.json -v ${PWD}\devtest-out:/app/devtest-out `
  geo-pybrowser:dev python -m app.devtest --platform toutiao --cookies /tmp/ck.json --out /app/devtest-out
```

> 改完想直接在**正在跑的** `geo-pybrowser-py` 里测,只会跑到上次构建进镜像的旧代码;
> 临时验证可 `docker cp app/devtest.py geo-pybrowser-py:/app/app/devtest.py` 后再 `docker exec`,
> 但 publisher 改动仍须重建镜像才生效。

geoctl 改了也要重编:`go -C E:\yxj_geo\geo_system\server build -o geoctl.exe ./cmd/geoctl`。

---

## 安全提醒

- `ck.json` 与 `storage-final.json` 含**真实登录态密钥**,别提交进 git、别外发;调完即删。
- `--real` 会真往平台发文,会污染账号、可能触发风控限流;**默认 dry_run 足够调流程/选择器**,
  只在最后确认"最终一步真能发成功"时才用 `--real`。
