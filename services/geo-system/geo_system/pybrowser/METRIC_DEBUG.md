# pybrowser 测评(AI 测评 ask)调试指南

调试某个测评平台的**问答内容抽取 / 截图 / 分享链接**三件功能出错时,用这套流程在本地直接跑一次真实
问答、把**一切能 debug 的浏览器信息与控制台输出 + 三件核心产物全量留档**,然后对照产物改规则
(`internal/domain/metric/rule/seed.go` 的 `ResponseSelectors / ScreenshotConfig / ShareConfig`)。

> 与发文调试 [`DEBUG.md`](./DEBUG.md) 平行:那套调 `publisher.publish`,这套调 `RuleProber.ask`。
> 同一套留档基建(DebugCapture / trace / final dump)完全复用。

三件工具:
- **`geoctl export-metric-rule`**(Go CLI):把 DB 里某测评平台的规则 DSL 导出成 JSON(与线上 pyEngine
  下发 Python 的**逐字节一致**)。
- **`geoctl export-cookies`**(Go CLI):把某账号 cookie 解密成 JSON(测评账号与自媒体账号同在
  `platform_accounts` 表,这条命令通用)。
- **`app/metric_devtest.py`**(Python CLI):用规则 + cookie 直驱 `RuleProber.ask` 跑一次真实问答,全量留档。

> 纯执行器调试:**不连业务 DB、不计费、不去重**(那些不变量在 Go 后端,调试不需要)。
> ⚠ ask 会**真往平台发一条消息**(测评本就是真问真答);会消耗该账号的当日额度,注意别刷爆。

---

## 一条龙(PowerShell)

```powershell
cd E:\yxj_geo\geo_system\server

# 1) 导出规则 DSL(--platform = metric_rules.platform_code)
.\geoctl.exe export-metric-rule --config configs\config-py.yaml --platform doubao > rule.json

# 2) 导出账号 cookie(--account = platform_accounts.id 的存活测评账号)
.\geoctl.exe export-cookies --config configs\config-py.yaml --account 1 > ck.json

# 3) 拷进容器,跑该平台一次真实问答(全量留档)
docker cp rule.json geo-pybrowser-py:/tmp/rule.json
docker cp ck.json   geo-pybrowser-py:/tmp/ck.json
docker exec geo-pybrowser-py python -m app.metric_devtest `
  --rule /tmp/rule.json --cookies /tmp/ck.json --question "请简要介绍一下你自己"

# 4) 取回全部产物
docker cp geo-pybrowser-py:/app/metric-devtest-out .\metric-devtest-out
```

> 列存活测评账号(id ↔ platform_code):
> ```powershell
> docker exec geo-mysql-py mysql -uroot -prootpass -N -e `
>   "SELECT id,platform_code,account_name FROM yuanxujie_geo.platform_accounts WHERE deleted_at IS NULL AND platform_code IN ('doubao','deepseek','qianwen','tencent_yuanbao','kimi','wenxin','z_ai','nano_ai') ORDER BY platform_code;"
> ```

---

## Step 1 — 导出规则:`geoctl export-metric-rule`

```powershell
.\geoctl.exe export-metric-rule --config configs\config-py.yaml --platform <code> > rule.json
```
- `--platform` = `metric_rules.platform_code`(doubao / deepseek / qianwen / tencent_yuanbao / kimi /
  wenxin / z_ai / nano_ai …)。
- 导出的 JSON = `json.Marshal(rule.Rule)`,即 `pyEngine.Ask` 下发 Python 的同一份 DSL(内嵌 JS 原样保留),
  Python `parse_rule` 据 json tag 解析成强类型 `Rule`。**纯只读,不写库**。
- stdout 是纯 JSON(便于 `> rule.json`),进度走 stderr。

## Step 2 — 导出 cookie:`geoctl export-cookies`

```powershell
.\geoctl.exe export-cookies --config configs\config-py.yaml --account <id> > ck.json
```
- `--account` = `platform_accounts.id`。测评登录把 cookie+localStorage+sessionStorage 落在这张表
  (与自媒体同表),所以这条命令对测评账号通用。

## Step 3 — 跑 ask:`python -m app.metric_devtest`

```powershell
docker exec geo-pybrowser-py python -m app.metric_devtest --rule /tmp/rule.json --cookies /tmp/ck.json --question "<问题>"
```
常用开关:

| 开关 | 作用 |
|---|---|
| `--rule <file>` | 规则 DSL JSON(Step 1 产出;格式见 `--print-sample`) |
| `--cookies <file>` | cookie 包 JSON(Step 2 产出) |
| `--question <text>` | 发给平台的问题(缺省用内置通用问题) |
| `--brands "A,B"` | 品牌名(逗号分隔),跑命中/rank 分析(口碑/可见度);留空不分析 |
| `--eval-kind` | `unbranded`(可见度,默认)/ `branded`(口碑) |
| `--timeout <sec>` | ask 超时秒数(默认走规则 `ask_timeout_sec`) |
| `--proxy <url>` | 代理 URL(默认直连) |
| `--keep-storage` | 额外导出终态 cookie/localStorage/sessionStorage(**含登录态密钥**) |
| `--no-trace` | 不录 `trace.zip`(省时省盘) |
| `--out <dir>` | 产物根目录(容器内默认 `./metric-devtest-out` = `/app/metric-devtest-out`) |
| `--print-sample` | 打印 rule/cookie JSON 样例后退出 |

产物落在 `<out>/<平台>-<时间戳>/`。

## Step 4 — 看产物(⭐ 三件核心 + 全量 debug)

| 文件 | 是什么 | 怎么看 |
|---|---|---|
| **`response.txt`** ⭐ | 抽取到的问答正文(`ExtractCleanText` 后) | 核对**问答内容保存**:是否干净、有没有把引用/按钮/thinking 混进来 |
| **`<query_id>.png`** ⭐ | 答复页截图(按 `ScreenshotConfig` 截) | 核对**截图保存**:是否截全答复、有没有浮层/侧栏遮挡 |
| **`ask-result.json`** ⭐ | `AskResult` 全字段 | 核对**分享链接保存**(`share_url`)+ mention/rank/citations/duration/error_code |
| `<query_id>-<stage>.png` | ask 五节点中间快照 | `navigated/input_ready/sent/streaming/done/share/error` —— **定位卡在哪一步最强** |
| `meta.json` | 元信息 + 计数 + `artifacts` 三件摘要 + 结果/错误 | 先看它,一眼知道三件产物成没成 |
| `trace.zip` | Playwright 完整追踪(逐动作 DOM/截图/网络/源码) | <https://trace.playwright.dev> 拖进去,或 `playwright show-trace trace.zip` |
| `page.html` / `page.mhtml` | 终态 DOM / 自包含快照 | 搜你期望的 ResponseSelectors / 分享按钮在不在 |
| `network.jsonl` | 所有请求/响应/失败 | 看答复流式接口、分享创建接口有没有发出、响应码多少 |
| `browser-console.jsonl` / `page-errors.txt` | 浏览器 console / 未捕获异常 | 页面脚本报的错 |
| `visible-buttons.txt` | 终态可见按钮文案 | 对照分享 `Steps` 里 `click_by_text` 找的按钮文案有没有变 |
| `run.log` / `logs.jsonl` | 控制台镜像 / 结构化日志(含异常栈) | 整体回看 + 查 Python 侧报错细节 |
| `storage-final.json` | 终态 cookie+storage(仅 `--keep-storage`) | 看登录态是否如预期 |

---

## 改规则的迭代循环(关键:校准**只改规则,不改 Python**)

`RuleProber` 是**全规则驱动**的——没有平台分支。问答抽取/截图/分享三件功能的实现都在
`app/prober/common.py`(通用),逐平台差异**全部**落在规则的
`ResponseSelectors / DoneDetection / ScreenshotConfig / ShareConfig` 字段里。所以校准循环是:

```powershell
# 1) 看产物发现问题(如截图被分享弹窗遮挡 / 正文混进搜索卡片)
# 2) 直接编辑本地 rule.json 的对应字段(无需重建镜像!规则是数据)
# 3) 重拷 + 重跑(Python 引擎代码没动,容器里的已是最新)
docker cp rule.json geo-pybrowser-py:/tmp/rule.json
docker exec geo-pybrowser-py python -m app.metric_devtest --rule /tmp/rule.json --cookies /tmp/ck.json --question "..."
# 4) 调通后,把改好的字段回填到 internal/domain/metric/rule/seed.go 的对应平台 BuiltinRules(),
#    重启 geo-server 触发 SeedDefaults 刷进 DB(user_modified=0 的规则会被 seed 覆盖更新)。
```

> ⚠ **Python 引擎代码(common.py / rule_prober.py)只在引擎本身有 bug 时才改**;改了须重建镜像
> (`docker build -t geo-pybrowser:dev .`)或临时 `docker cp app/xxx.py geo-pybrowser-py:/app/app/xxx.py`。
> 选择器/截图模式/分享步骤这类**平台校准一律走规则 JSON**,不碰引擎、不重建镜像。

### 三件功能各自的规则抓手

- **问答内容**:`response_selectors`(收窄到纯答案容器,排除搜索卡片/思考区)。抽取空时,`done_detection`
  可能误判早停(`stable_selectors` 收窄探针)或答复确实未生成(平台限流/未登录)。
- **截图**:`screenshot_config.mode` = `fullpage`(整页)/ `element`(单元素)/ `tall_element`(撑高视口截
  滚动容器,千问/元宝)/ `long_expand`(虚拟列表展开,豆包/DeepSeek)。被浮层遮挡 → 截图前应先关弹窗
  (分享在截图**之后**,顺序已对;若是平台自身的引导浮层,加 `prepare_steps` 关掉)。
- **分享链接**:`share_config.enabled=true` + `steps`(点分享→全选→复制/创建)。链接读取优先级:
  `link_selector`(弹窗里的链接元素)→ 剪贴板钩子(点"复制链接"型)→ DOM 正则兜底。`link_regex`
  收窄到该平台 share URL 形态。

---

## 安全提醒

- `ck.json` 与 `storage-final.json` 含**真实登录态密钥**,别提交进 git、别外发;调完即删。
- `--question` 会真往平台发问,消耗账号当日额度;调试用低频、内容中性的问题即可。
