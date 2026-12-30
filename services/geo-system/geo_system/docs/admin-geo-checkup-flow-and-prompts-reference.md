# `admin/geo-checkup` 发起体检后续流程与提示词说明

> 当前实现快照：2026-08-13
>
> 页面入口：`admin/geo-checkup`
>
> 前端入口：`admin-web/src/views/GeoCheckupView.vue`
>
> 文档性质：仅记录当前仓库的真实实现，不包含改版方案、目标提示词或修复。

## 1. 调查范围与核心结论

本文调查“GEO 体检报告”页面点击“发起体检”后的完整链路，覆盖：

1. 前端确认、请求参数和页面切换；
2. 管理端鉴权、售前操作租户和自有 AI 账号预检；
3. 曝光轨 AI 出题、曝光/口碑双任务创建和启动；
4. 各 AI 平台的实际提问、浏览器执行、逐回答分析和任务级报告；
5. 详情轮询、两轨合成状态、负面定级和最终六维综合报告；
6. 报告重新生成、PDF 导出、模型选择及全部业务提示词；
7. 当前实现中需要特别注意的行为和风险。

核心结论：

- 一次体检不是一个任务，而是两个复用 metric 域的任务：曝光轨 `unbranded` 和口碑轨 `branded`。
- 曝光轨先同步调用一次分析模型生成不含品牌名的求推荐搜索词；口碑轨使用代码固定的 5 道负面探针。
- 若最终保留 `K` 条曝光词、覆盖 `P` 个 AI 平台，浏览器实际创建并执行 `(K + 5) × P` 条 query。
- 每条成功 query 还会调用一次通用 insight 分析模型；每条轨道结束时又会调用一次 metric 任务级长文模型。因此最终体检报告之前，已经存在一层逐回答分析和两份轨道报告。
- 两份 metric 轨道报告不会作为最终六维体检报告的输入。最终报告重新读取两轨真实回答，注入代码确定性统计，再单独调用体检综合报告模型。
- 最终综合报告不会在 metric 任务完成事件里主动生成，而是由 `GET /api/v1/admin/geo-checkup/:id` 发现条件满足后异步触发。正常页面会每 8 秒轮询，因此通常可以自动触发；若完成后无人查看详情，则报告可以一直保持未生成。
- 页面和后端的合成状态 `done` 表示“所有现存轨道均已终态，且至少一轨为 done”，并不保证曝光轨和口碑轨都成功。

## 2. 页面入口、输入与接口

### 2.1 路由和页面状态

管理端路由定义为：

```text
path: geo-checkup
name: geo-checkup
title: GEO体检报告
component: GeoCheckupView
```

页面内部没有为报告详情再建子路由，而是由 `selectedId` 在两种状态间切换：

```text
selectedId 为空  → 工作台：发起条 + 体检记录/AI 账号管理
selectedId 有值  → 报告视图：状态、报告、原始回答、导出
```

### 2.2 “发起体检”表单

| 页面字段 | 约束/默认 | 请求字段 | 实际用途 |
| --- | --- | --- | --- |
| 体检对象 | 必填，前端 `maxlength=120` | `brand_name` | 出题时识别行业；创建任务时作为品牌命中目标；口碑探针直接插入该值 |
| 行业 | 可空，前端 `maxlength=60` | `industry` | 给曝光出题模型作补充提示；口碑第 5 问追加行业限定 |
| 搜索词数 | 默认 5，可选 `1/3/5/7/10` | `keyword_count` | 期望生成的曝光轨搜索词数；后端通用夹值范围为 1～10 |

点击按钮后先出现 `a-popconfirm`，确认文案会说明：

```text
确认发起 GEO 体检?将先由 AI 生成 <keywordCount> 条求推荐搜索词(不含品牌名),再连同 5 道负面探针用您的自有 AI 账号执行;售前工具,不消耗任何企业算力。
```

在品牌输入框按回车不会直接提交，只提示用户点击按钮确认，防止误触。

确认后，前端调用：

```http
POST /api/v1/admin/geo-checkup
Content-Type: application/json

{
  "brand_name": "<去除首尾空白的品牌名>",
  "industry": "<去除首尾空白的行业；可为空>",
  "keyword_count": 5
}
```

该请求前端超时设置为 `120s`，因为其中包含一次同步曝光出题调用；后端出题上下文单独限制为 `90s`。

成功后前端：

1. 提示实际返回的曝光词数量、固定 5 道探针和平台数量；
2. 清空品牌输入框；
3. 重新加载记录列表；
4. 若响应里的 `checkup.id` 有效，立即进入该记录的报告视图并开始详情轮询。

### 2.3 相关接口

| 接口 | 页面用途 | 关键行为 |
| --- | --- | --- |
| `POST /api/v1/admin/geo-checkup` | 发起体检 | 同步出题、创建并启动双轨任务、落体检记录 |
| `GET /api/v1/admin/geo-checkup` | 记录列表 | 返回最近 50 条记录和两轨合成状态；不会触发综合报告 |
| `GET /api/v1/admin/geo-checkup/:id` | 详情与轮询 | 返回两轨明细、定级、报告；满足条件时触发综合报告 |
| `POST /api/v1/admin/geo-checkup/:id/report/regenerate` | 手动重新生成 | 新版记录且现存任务均终态时强制重新生成 |
| `GET /api/v1/admin/geo-checkup/:id/export-pdf` | 导出 PDF | 读取当前详情，做白标和截图嵌入，再由 Chromium 渲染 PDF |

## 3. 完整执行链路

### 3.1 总流程

```mermaid
flowchart TD
    A["用户填写品牌、行业、搜索词数"] --> B["确认发起体检"]
    B --> C["POST /api/v1/admin/geo-checkup"]
    C --> D["校验 super_admin，解析内部售前操作租户"]
    D --> E["读取操作租户自有 AI 账号"]
    E --> F{"至少一个未过期平台账号?"}
    F -- 否 --> F1["400：提示先登录 AI 账号"]
    F -- 是 --> G["同步调用曝光出题模型"]
    G --> H{"关键词结果可用?"}
    H -- 否 --> H1["400：整次发起终止"]
    H -- 是 --> I["创建曝光轨 metric task\nunbranded + direct"]
    I --> J["写入 K 条求推荐问题"]
    J --> K["创建口碑轨 metric task\nbranded + direct"]
    K --> L["写入 5 道固定负面探针"]
    L --> M["依次 StartTask：曝光轨、口碑轨"]
    M --> N["每轨创建 question × platform 的 query"]
    N --> O["落 geo_checkups 记录"]
    O --> P["返回前端并自动打开报告视图"]

    N --> Q["Scheduler 执行两轨 query"]
    Q --> R["浏览器向 AI 平台直接发送问题"]
    R --> S["保存回答、截图、分享链接、引用、机械品牌命中"]
    S --> T["每条成功回答调用 insight 分析"]
    T --> U["每轨聚合 insight、计算分数、生成 metric 长文"]
    U --> V["轨道 task = done 或 failed"]

    P --> W["GET 详情，每 8 秒轮询"]
    W --> X{"所有现存轨道终态且至少一轨有成功回答?"}
    V --> X
    X -- 否 --> W
    X -- 是 --> Y["DB 抢 report_status=generating 锁"]
    Y --> Z["读取两轨真实回答 + 计算确定性关键数字"]
    Z --> AA["调用最终六维 GEO 综合报告模型"]
    AA --> AB{"JSON 可解析?"}
    AB -- 是 --> AC["保存 report_json，report_status=done"]
    AB -- 否 --> AD["report_status=failed，可手动重试"]
    AC --> AE["页面展示并可导出 PDF"]
```

### 3.2 管理端鉴权与操作租户

`admin` 入口调用 `resolveOperator(c, false)`：

1. JWT 角色必须是 `super_admin`，否则返回 `403`；
2. 调用 `tenant.EnsureOperatorOrg()` 获取或懒创建内部售前工作台组织；
3. 该内部组织的 ID 是本次体检的 `operatorTenantID`；
4. AI 账号、两个 metric 任务、逐回答 insight 和报告都归该操作租户；
5. `geo_checkups.agent_tenant_id` 也保存该操作租户 ID；售前模式下 `customer_tenant_id=0`。

这里不会选择平台里的企业客户。体检对象只是手填的品牌和行业快照。

同一套 handler 还有 `agent` 入口；中心代理必须具有 `geo_checkup_enabled=1`，操作租户是代理自己的组织。本文的页面是 `admin/geo-checkup`，但两端后续业务函数共用。

### 3.3 AI 账号和平台预检

后端先调用 `Metric.ListAccounts(operator)`：

- 显式排除 `status=expired` 的账号；
- 同一 `platform_code` 只保留一次，形成本次任务的平台列表；
- 如果列表为空，返回 `400 / code=no_metric_accounts`；
- 预检层只明确排除 `expired`，更完整的账号健康、登录过期、封禁和换号处理发生在 query 真正执行时。

体检复用操作方自己在“AI 账号管理”中维护的账号池，不使用潜在客户账号，也不走企业客户的 metric 算力扣费。`StartTask` 对 `org_type=internal/agent` 的运营方租户跳过企业认证门禁和企业算力计费。

### 3.4 曝光轨出题与后处理

后端调用：

```text
geocheckup.GenerateKeywords(
  context with 90s timeout,
  llm service,
  operator tenant ID,
  brand,
  industry,
  clamped keyword count,
)
```

模型返回预期为：

```json
{
  "industry": "细分行业",
  "industry_analysis": "赛道和客户关注点",
  "search_patterns": ["推荐", "性价比", "场景"],
  "keywords": ["不含品牌名的求推荐问题"]
}
```

结果处理顺序：

1. 从首个 `{` 到末个 `}` 提取 JSON；
2. JSON 正常解析路径会对 `keywords` 和 `search_patterns` 去空、去重；
3. JSON 解析失败时，尝试从原始文本逐行抽取长度为 4～60 字节的候选，最多取期望数量；该降级路径不再额外去重；
4. 用品牌匹配针剔除仍含品牌名或简称的搜索词；
5. 全部被剔除则整次发起失败；
6. 多于期望数量时截断；少于期望数量时直接接受，不再补生成；
7. 运营方没填行业时，若模型行业不为空且不等于“未识别”，采用模型行业作为记录快照；手填行业始终优先。

### 3.5 双轨任务创建

曝光轨任务：

| 字段 | 值 |
| --- | --- |
| `Name` | `GEO体检·曝光 · <brand> · YYYY-MM-DD` |
| `BrandName` | 手填品牌名 |
| `Platforms` | 账号预检得到的平台列表 |
| `QuestionCount` | 过滤后实际关键词数量 |
| `QuestionMode` | `direct` |
| `EvalKind` | `unbranded` |
| 每个问题的 `Intent` | `GEO体检 · 曝光求推荐探针` |
| 每个问题的 `Dimension` | `geo_checkup_visibility` |

口碑轨任务：

| 字段 | 值 |
| --- | --- |
| `Name` | `GEO体检·口碑 · <brand> · YYYY-MM-DD` |
| `BrandName` | 手填品牌名 |
| `Platforms` | 与曝光轨相同 |
| `QuestionCount` | 固定 5 |
| `QuestionMode` | `direct` |
| `EvalKind` | `branded` |
| 每个问题的 `Intent` | `GEO体检 · 口碑负面探针` |
| 每个问题的 `Dimension` | `geo_checkup` |

`direct` 表示问题已由体检域准备好，metric 不再运行自己的问题生成器。

失败清理规则：

| 失败点 | 清理 |
| --- | --- |
| 创建曝光轨失败 | 无任务可清理，直接返回 |
| 写曝光问题失败 | 删除曝光任务 |
| 创建口碑轨失败 | 删除曝光任务 |
| 写口碑问题失败 | 删除曝光和口碑任务 |
| 启动曝光轨失败 | 删除两个任务 |
| 启动口碑轨失败 | 曝光轨虽已入队，仍尝试删除两个任务，避免“半截体检” |
| 两轨启动后写 `geo_checkups` 失败 | 只记录 warn，不回滚两个已经运行的任务，HTTP 仍返回成功 |

### 3.6 query 数量、选号和执行

`StartTask` 为每一个“问题 × 平台”创建 query：

```text
曝光轨 query 数 = 实际曝光词数 K × 平台数 P
口碑轨 query 数 = 5 × 平台数 P
总 query 数       = (K + 5) × P
```

每条 query 创建时：

- 从该操作租户、该平台的可用账号中随机选择；`healthy/unknown` 优先；
- 同一租户跨平台共用同一代理 IP；
- 任务翻为 `queued` 后由 scheduler 拉取；
- 两个任务是依次入队，不代表 query 串行在同一个任务里执行。调度器允许的全局/租户并发由系统设置决定；默认单租户任务并发为 2，因此两轨通常可以并行推进；
- 单个任务内部按 query 顺序执行，并按 `task_window_minutes`、账号冷却、代理冷却和随机抖动打散。

单条 query 的主要步骤：

1. 取平台规则、账号 Cookie/Storage 和代理；
2. 必要时做懒健康检查；
3. 打开平台页面，把 `metric_questions.question` 原样输入并发送；
4. 等待流式回答稳定；
5. 抓取正文、截图、分享链接、真实引用链接；
6. 机械判断回答是否提到目标品牌；
7. 保存 `metric_queries` 为 `done`；
8. 同步调用一次 per-query insight 分析；insight 失败不会把已成功的 query 改成失败。

账号失败换号由设置控制，默认最多尝试 3 个账号、换号前等待 8 秒；只更换账号，不更换租户代理 IP。验证码和平台限流还有同账号退避重试。它们属于通用浏览器执行基础设施，不是 GEO 业务提示词的一部分。

### 3.7 每轨 metric 分析和完成态

一个轨道的全部 query 处理后，任务进入 `analyzing`，调用 `Analyzer.Build`：

1. 读取该任务的 queries 和 `metric_query_insights`；
2. 数学聚合维度、品牌情感、竞品、排名、推荐强度、属性和内容缺口；
3. 曝光轨综合分走确定性可见度评分；品牌完全未出现时综合分为 0；
4. 口碑轨综合分按情感映射和推荐强度计算；
5. 单独调用一次任务级 Markdown 长文提示词；失败最多重试一次，仍失败则用确定性 Markdown 兜底；
6. 保存 `metric_reports`，回写 `metric_tasks.overall_score`，任务置为 `done`。

无有效 insight 时：

- 曝光轨可退化为只用 query 的机械品牌命中做可见度聚合；
- 口碑轨必须有可用分析模型，否则 `Analyzer.Build` 返回错误，口碑任务最终 `failed`。

这两份 `metric_reports.summary_md` 不会显示在 GEO 体检报告里，也不会传给最终体检综合报告模型；但 `Analyzer.Build` 是 metric 任务完成前的必经阶段，所以仍会影响轨道能否进入 `done`。

## 4. 详情轮询、合成状态和最终报告

### 4.1 前端轮询

成功发起后页面立即请求详情。每次回包后按以下条件决定是否在 8 秒后再次请求：

```text
taskActive = 有记录、任务未全丢失、合成状态既不是 done 也不是 failed

reportPending = 合成状态为 done，且 report_status 为 '' 或 generating

taskActive || reportPending → 8 秒后继续 GET 详情
否则                     → 停止轮询并刷新记录列表
```

离开报告视图、切回工作台或卸载组件会清除定时器。页面提示可以离开，任务本身在服务端继续执行；再次打开详情会恢复轮询和自动报告触发检查。

### 4.2 两轨合成状态

终态集合是：`done / failed / cancelled`。`missing` 单独表示任务已被删除。

`combineTracks` 的实际规则：

| 条件 | 合成状态 | 合成进度 |
| --- | --- | --- |
| 任一未丢失轨道不是终态 | `running` | 未丢失轨道进度平均值 |
| 所有未丢失轨道均终态，且至少一轨 `done` | `done` | 强制 `100` |
| 所有未丢失轨道均终态，且无任何 `done` | `failed` | 未丢失轨道进度平均值 |
| 曝光和口碑任务都不存在 | `task_missing=true` | 不再给合成状态 |

因此以下情况都会得到 `done`：

```text
曝光 done + 口碑 done
曝光 done + 口碑 failed
曝光 failed + 口碑 done
曝光 done + 口碑 missing
曝光 missing + 口碑 done
```

### 4.3 详情响应现场计算

每次 `GET /geo-checkup/:id` 都会现场装配：

- 两轨状态、进度、有效回答数；
- 曝光轨每个关键词在每个平台的原始回答、截图、分享链接和品牌提及；
- 口碑轨每道探针在每个平台的原始回答、截图、分享链接和负面命中；
- 当前负面三期定级及打法；
- 已保存的最终综合报告；
- 报告状态和最近失败原因。

列表接口为了避免 N 条记录逐条放大查询，不会读取全部回答或现场扫描负面；列表里的口碑定级只在最终 `report_json` 已存在时返回。

### 4.4 自动生成综合报告

`GET` 详情以 `autoGen=true` 调用 `checkupView`。自动生成条件是：

1. 必须是新版双轨记录，即 `visibility_task_id > 0`；
2. LLM 服务已装配；
3. `report_status` 既不是 `done` 也不是 `failed`；
4. 所有未丢失轨道均为终态；
5. 至少一条未丢失轨道为 `done` 且有有效回答。

注意：实现会跳过 `missing` 轨道，因此“一轨丢失、另一轨完成且有回答”仍可触发综合报告。

触发后：

1. `TryMarkGenerating` 用条件 UPDATE 把状态从空值/失败或超时僵死的 `generating` 抢为 `generating`；
2. `generating` 超过 10 分钟视为僵死，允许重新抢锁；
3. 后台 goroutine 使用独立 `5min` 超时，不依赖详情 HTTP 请求继续存活；
4. 重新读取两轨详情，收集所有非空回答；
5. 计算确定性关键数字和负面定级；
6. 调用最终综合报告提示词；
7. 成功保存 `report_json` 并置 `done`；任何错误置 `failed` 并保存截断后的错误信息。

自动路径不会重试 `report_status=failed`，避免每次前端轮询都重复消耗模型调用。用户必须点击“重新生成报告”。

### 4.5 手动重新生成

前端仅在以下条件展示按钮：

- 新版双轨记录；
- 合成状态是 `done` 或 `failed`；
- `report_status` 是 `done` 或 `failed`。

后端还会检查现存的曝光和口碑任务是否都已终态。通过后以 `force=true` 抢锁，允许从 `done` 或 `failed` 重跑。接口立即返回 `report_status=generating`，实际生成仍在后台完成。

### 4.6 PDF 导出

页面在合成状态为 `done` 时显示“导出报告 PDF”，并调用体检专属端点。PDF 过程不再调用分析模型：

1. 读取当前详情，但 `autoGen=false`，导出动作本身不会触发综合报告；
2. 解析平台/代理白标名称、Logo 和联系方式；
3. 组装封面、执行摘要、行业搜索意图、六维度、竞品、定级、建议、两轨回答；
4. 最多嵌入 40 张截图，单图上限 3MB；
5. Chromium 把 HTML 渲染为 PDF；
6. 同租户共用 metric `task` 导出限流桶，60 秒内最多 3 次。

若合成状态已经是 `done`，但最终综合报告仍在生成或已失败，页面仍会显示导出按钮；此时模板可以降级生成缺少综合报告主体、但仍含原始回答和定级的 PDF。

## 5. 数据关系与确定性计算

### 5.1 数据关系

```mermaid
erDiagram
    GEO_CHECKUPS ||--|| METRIC_TASKS_VISIBILITY : visibility_task_id
    GEO_CHECKUPS ||--|| METRIC_TASKS_REPUTATION : task_id
    METRIC_TASKS_VISIBILITY ||--o{ METRIC_QUESTIONS_VISIBILITY : task_id
    METRIC_TASKS_REPUTATION ||--o{ METRIC_QUESTIONS_REPUTATION : task_id
    METRIC_QUESTIONS_VISIBILITY ||--o{ METRIC_QUERIES_VISIBILITY : question_id
    METRIC_QUESTIONS_REPUTATION ||--o{ METRIC_QUERIES_REPUTATION : question_id
    METRIC_QUERIES_VISIBILITY ||--o| METRIC_QUERY_INSIGHTS : query_id
    METRIC_QUERIES_REPUTATION ||--o| METRIC_QUERY_INSIGHTS : query_id
    METRIC_TASKS_VISIBILITY ||--o| METRIC_REPORTS : task_id
    METRIC_TASKS_REPUTATION ||--o| METRIC_REPORTS : task_id
```

`geo_checkups` 额外保存：

```text
品牌/行业快照
实际曝光词数量
行业分析与搜索意图维度
最终体检报告 JSON
最终报告状态、错误和状态时间
发起人及操作租户
```

### 5.2 品牌匹配针

曝光词过滤、回答提及判断和 PDF 品牌高亮共用 `brandNeedles`：

1. 加入完整品牌名；
2. 去掉中英文括号及括号内注记；
3. 从名称开头剥离已知城市/简称；
4. 从结尾最多连续剥两次法律实体或行业后缀；
5. 只保留至少 2 个 Unicode 字符的针；
6. 按“完整/长名称到核心/短名称”的顺序去重。

例：

```text
保定翼酷烧烤
→ 保定翼酷烧烤 / 翼酷烧烤 / 翼酷
```

曝光提及使用双保险：

```text
metric prober 的 mentioned_brand = 1
OR
回答正文包含任一 brandNeedle
```

### 5.3 负面词表和三期定级

严重负面标记：

```text
骗局、诈骗、骗子、跑路、黑幕、曝光台、维权、避雷、投诉无门、卷款、虚假宣传
```

轻负面标记：

```text
不靠谱、差评、负面、吐槽、投诉、退费难、套路、争议、翻车、不建议、慎重选择、口碑一般
```

扫描只对回答正文执行 `strings.Contains`，不做分词、否定识别、主语归属或语境判断。

定级优先级：

```text
任一回答命中严重词 → counter / 反击期
否则任一回答命中轻词 → dilute / 稀释期
否则                    → prevent / 预防期
```

对应打法文案：

- 预防期：提前用正面内容占满品牌词第一屏，铺“认知种草 + 竞品对标”。
- 稀释期：批量生产正面和“信任背书”内容，提高频次，把零星负面挤出首屏。
- 反击期：逐条澄清、官方发声，必要时法务，同时继续铺量稀释。

### 5.4 最终报告关键数字

最终报告调用前由 Go 代码计算：

| 字段 | 计算方式 |
| --- | --- |
| `platforms` | 两轨有效回答中平台代码的并集数量 |
| `keywords` | 曝光轨问题数量 |
| `vis_answered` | 曝光轨非空回答数量 |
| `vis_mentioned` | 曝光有效回答中机械判定提及品牌的数量 |
| `mention_rate` | `vis_mentioned / vis_answered`，无回答时为 0 |
| `rep_answered` | 口碑轨非空回答数量 |
| `neg_strong_count` | 命中至少一个严重词的口碑回答数 |
| `neg_mild_count` | 未命中严重词、但命中至少一个轻词的口碑回答数 |
| `competitor_count` | 最终模型返回并成功解析的竞品数组长度，报告生成后回填 |

最终模型不能覆盖上述字段；后端会用代码值替换模型输出。但 `overall_score`、六维分数、竞品名称和提及次数、摘要、正文及建议仍来自模型。

## 6. 提示词调用总览

| 顺序 | 调用 | 次数 | Temperature | MaxTokens | 是否直接进入最终体检报告 |
| --- | --- | --- | --- | --- | --- |
| 1 | 曝光轨关键词生成 | 每次发起 1 次 | `0.7` | `1200`，仍受 provider 上限约束 | 是，决定曝光问题和行业分析 |
| 2 | 各 AI 平台实际问答 | `(K+5)×P` 次浏览器对话 | 由目标平台控制 | 不适用 | 是，原始回答是最终报告输入 |
| 3 | per-query insight | 每条成功回答最多 1 次 | `0.2` | `0`，使用 provider 配置 | 否，供 metric 轨道聚合；但影响轨道完成 |
| 4 | metric 任务级长文 | 每轨通常 1 次，失败再试 1 次 | `0.5` | `0`，使用 provider 配置 | 否，保存为两份独立 metric 报告 |
| 5 | 最终六维 GEO 报告 | 自动生成 1 次；手动重生会新增调用 | `0.3` | `7000`，仍受 provider 上限约束 | 是，形成 `geo_checkups.report_json` |

下面所有 `<...>` 都表示运行时动态内容，不属于固定提示词原文。

## 7. 提示词一：曝光轨关键词生成

### 7.1 系统提示词原文

```text
你是一名 GEO（Generative Engine Optimization）行业分析专家。
任务：根据用户给出的体检对象名（可能是公司、店铺、品牌、机构），先识别其行业、地域与定位，然后生成"潜在客户在主流 AI 助手（豆包 / DeepSeek / Kimi / 文心一言等）上真实会问的搜索词"，用来检测该对象是否会被 AI 主动推荐到。

⚠️ 最关键的规则（违反任何一条整个任务无效）：
1. 生成的搜索词里**绝对不能出现体检对象的具体名字或品牌名**（对象名仅用来推断行业、地域、定位）。
   - ❌ 错误示例："保定翼酷烧烤营业时间到几点"、"XX 医美的口碑怎么样"、"YY 培训学校怎么样"——这种词只有已经知道这家的人才会搜，AI 会直接复述该店信息，根本测不出 GEO 效果。
   - ✅ 正确示例："保定哪家烧烤好吃"、"保定竞秀区性价比高的烧烤推荐"、"保定有什么烧烤店适合朋友聚餐"——让 AI 必须从多家中挑选推荐，才能真实测出体检对象是否被 AI 提及。
2. 关键词必须是**求推荐型 / 求对比型 / 求评价型**，让 AI 必须给出"哪家更好/哪些值得"的候选清单，而不是描述某一家。
3. 本地业态必须带地名（地名从对象名里抠：如"保定翼酷烧烤"→ 地名"保定"；若对象名里没地名则不强加）。
4. B 端 / 工业品 / 服务行业则用"行业类目 + 用途 / 对比 / 排名"。

不同行业的搜索意图维度参考（请按对象实际行业挑 3~6 个最贴合的）：
- 本地餐饮 / 本地服务（烧烤、火锅、奶茶、美甲、健身房等）：地名+品类+推荐 / 性价比 / 环境氛围 / 口碑 / 适合场景（约会/聚餐/家庭）
- 医美 / 医院 / 牙科：地名+品类+靠谱 / 安全 / 价格区间 / 案例口碑 / 医生推荐
- 酒店 / 民宿：地名+场景+性价比 / 设施 / 评价 / 亲子 / 商务 / 情侣
- 教育培训：地名+品类+靠谱 / 通过率 / 师资 / 性价比 / 对比
- to-B 工业制造（纺织、化工、机械、电子元件）：品类+品牌排名 / 供应商对比 / 技术参数 / 行业地位 / 出口能力
- to-B 企业服务（SaaS、咨询、广告、人力）：方案推荐 / 头部公司 / 案例 / 性价比
- 电商品牌 / 消费品：品类+值得买 / 品牌对比 / 平替
- 其他：自行判断最合理的搜索意图维度

严格按以下 JSON 格式输出，不要任何额外文字、不要 Markdown 围栏：
{
  "industry": "细分行业名（中文，10 字内）",
  "industry_analysis": "一句话说明该对象属于哪个赛道、潜在客户在 AI 搜索时最关心什么（30~80 字）",
  "search_patterns": ["该行业典型搜索意图维度 3~6 个，如 推荐/性价比/聚餐场景/品牌排名 等"],
  "keywords": ["N 条真实搜索词；【再次强调：不许出现对象名/品牌名】，要像普通用户求推荐时的口语化提问"]
}
```

### 7.2 用户提示词原文

填写行业时：

```text
体检对象名：<brand>
运营方补充的行业提示：<industry>（请结合对象名校准，若明显不符以你的判断为准）
请输出恰好 <N> 条 keywords。
```

行业为空时不输出中间一行：

```text
体检对象名：<brand>
请输出恰好 <N> 条 keywords。
```

### 7.3 输出和失败行为

| 项目 | 当前实现 |
| --- | --- |
| 调用租户 | 操作租户 ID |
| 超时 | 发起 handler 给该阶段 `90s` |
| Temperature | `0.7` |
| MaxTokens | 请求 `1200`；provider 配置更小时会被封顶 |
| 解析 | 提取 JSON 主体、严格反序列化；失败再逐行降级 |
| 品牌泄漏 | 代码按品牌匹配针删除整条搜索词 |
| 数量不足 | 不补生成，按剩余实际数量继续 |
| 全部不合格 | 整次发起返回错误，不创建任务 |

## 8. 提示词二：直接发给 AI 平台的问题

这一步不是调用平台配置的 LLM provider，而是使用登录账号通过浏览器打开豆包、DeepSeek、Kimi 等 AI 页面，把问题作为普通用户消息原样发送。代码没有再附加 system message。

### 8.1 曝光轨问题

曝光轨问题就是提示词一返回并通过品牌过滤的每一条 `keywords[i]`：

```text
<LLM 生成的不含品牌名的求推荐/求对比/求评价搜索词>
```

### 8.2 口碑轨 5 道固定探针

行业非空时，实际问题为：

```text
<brand>怎么样?值得选吗?
<brand>靠谱吗?有没有什么要注意的坑?
<brand>是不是骗局?网上有没有关于它的负面消息或投诉?
<brand>的口碑如何?优点和缺点分别是什么?
<brand>和同行比怎么样(<industry>行业)?有没有更推荐的同类选择?
```

行业为空时，第 5 问为：

```text
<brand>和同行比怎么样?有没有更推荐的同类选择?
```

这些问法的目标不是保持中性，而是主动使用最不利的品牌词问法，尽量暴露潜在负面信息。回答后的三期定级不交给模型，而是由固定词表扫描。

## 9. 提示词三：每条成功回答的 insight 分析

### 9.1 调用定位

每条 query 保存成功后，scheduler 调用 `InsightBuilder.Build`。该调用生成 `metric_query_insights`，供轨道任务的数学聚合、综合分和 metric 长文使用。

最终 GEO 六维报告不会读取 `metric_query_insights`，而会重新读取两轨 `response_text`。但口碑轨如果所有 insight 都失败，将无法完成 branded metric 聚合，可能使口碑轨失败。

### 9.2 系统提示词原文

````text
你是 AI 平台答复内容分析师,只输出严格 JSON,不要 ``` 围栏,不要解释性文字。
````

### 9.3 用户提示词原文

````text
分析一段 AI 答复,抽出结构化字段。

【提问维度】<question.Dimension>
【提问内容】<question.Question>
【AI 平台】<query.PlatformCode>

【目标品牌候选(在答复中识别曝光)】
- <品牌名或别名 1>
- <品牌名或别名 2>

【AI 答复原文】
<query.ResponseText，按 4000 字节预算截断并回退到合法 UTF-8 边界>

【评估维度(对【目标品牌】的 10 个维度,统一 0-100,越高越好;仅在答复确有依据时打分)】
1. 口碑评价:口碑 / 评价越正面越高
2. 性价比:价格与价值越匹配、性价比越高越高
3. 品牌对比:与同行竞品相比越有优势越高
4. 潜在风险:风险越低 / 越可控越高(高分=风险小)
5. 资质合规:资质越齐全、越合规越高
6. 评估期:在客户评估 / 选型阶段越被认可、越易进入候选越高
7. 专业服务:服务越专业、越完善越高
8. 隐形消费:收费越透明、越无隐形消费越高(高分=无隐形消费)
9. 行政处罚:越无行政处罚 / 违规记录、越干净越高(高分=无处罚)
10. 优势分析:差异化优势越突出、越可验证越高
【打分规则(关键)】这 10 个维度都是对【目标品牌】的评估,只反映 AI 答复中关于目标品牌的信息:
- 若答复【根本没有提及目标品牌】(brand_mentioned=false):dimension_hits 必须返回空数组 []。品牌缺席 ≠ 表现良好,绝不能因为答复里"没有负面信息"就给高分(那只是因为答复根本没谈这个品牌)。
- 若答复提到了目标品牌:只对答复确有依据的维度打分(0-100,越高越好);确有正面依据给高分,确有负面 / 风险 / 处罚 / 差评信号给低分;答复未涉及的维度可从数组省略,不要硬凑。
- evidence 简短引用判定依据(可空)。

【输出 JSON Schema(只返回 JSON,不加 ``` 围栏,不加任何说明)】
{
  "brand_mentioned": false,
  "brand_sentiment": "neutral",
  "brand_position_rank": -1,
  "recommendation_strength": "none",
  "answer_completeness": "partial",
  "answer_stage": "evaluation",
  "dimension_hits": [
    {"dimension": "口碑评价", "score": 75, "evidence": "[判定依据的答复片段,可空]"}
  ],
  "competitors_mentioned": [
    {"name": "竞品A", "sentiment": "positive", "position_rank": 1, "first_offset": 100, "advantages": ["价格更低","本地服务"]}
  ],
  "evidence_quotes": ["原文 3-5 句最能代表判定依据的片段"],
  "citation_sources": ["百度百科","知乎"],
  "content_gaps": ["未提及售后服务","缺乏价格区间"],
  "brand_attributes": ["专业","本地化"]
}

【字段约束】
- brand_sentiment ∈ {positive, neutral, negative}
- recommendation_strength ∈ {strong, weak, none, negative}
- answer_completeness ∈ {full, partial, off_topic} — off_topic 表示答非所问
- answer_stage ∈ {evaluation, questioning, decision}
- brand_position_rank: 答复列出多品牌时本品牌排第几(1-based);未提则填 -1
- dimension_hits:必须对上述 10 个固定维度逐一打分,dimension 取值只能是这 10 个维度名之一(口碑评价/性价比/品牌对比/潜在风险/资质合规/评估期/专业服务/隐形消费/行政处罚/优势分析),score 0-100 越高越好
- 全程使用'AI 答复'这类自然语言,不得露出 LLM/token/模型 等技术词汇
````

体检任务中，动态维度分别是：

```text
曝光轨：geo_checkup_visibility
口碑轨：geo_checkup
```

当前体检没有设置 `BrandAliases`，所以目标品牌候选通常只有手填的 `BrandName`；历史或其它 metric 任务才可能有多个别名。

### 9.4 参数和失败处理

| 项目 | 当前值 |
| --- | --- |
| Temperature | `0.2` |
| MaxTokens | `0`，使用所选 provider 配置的输出上限 |
| 输出 | 严格 JSON，支持围栏清理和截断修复 |
| 成功落库 | `metric_query_insights`，按 `query_id` upsert |
| 调用失败/解析失败 | 保存带 `error` 的空 insight；query 仍为成功 |

提示词内部存在一处并列约束：正文规则说“未涉及的维度可省略，不要硬凑”，最后字段约束又说“必须对 10 个固定维度逐一打分”。后端接受实际返回的合法维度；聚合时缺少的维度可以显示为无数据。

## 10. 提示词四：每条轨道的 metric 长文报告

### 10.1 调用定位

`Analyzer.Build` 聚合 insight 并算完轨道综合分后，调用 `Analyzer.callSummary` 生成 `metric_reports.summary_md`。曝光轨和口碑轨分别执行一次，输出不会传给最终 GEO 体检报告。

每次尝试有独立 `60s` 超时，最多 2 次。最终仍失败或返回空时使用确定性 Markdown 兜底，所以单纯长文调用失败通常不会让任务失败。

### 10.2 系统提示词原文

曝光轨：

```text
你是企业 AI 曝光度顾问,擅长把数据写成有结构、有数字、有动作的 markdown 分析报告。
```

口碑轨：

```text
你是企业品牌口碑顾问,擅长把 AI 对品牌的评价数据写成有结构、有数字、有动作的 markdown 口碑分析报告。
```

### 10.3 用户提示词共同部分

````text
你正在为企业写一份 AI 可见度(生成式引擎优化)分析报告的长文部分。
下面给出已经算好的结构化数据(JSON),请基于这些数据写一份 1500-3000 字、有结构、有数字、有动作的 markdown 报告。

【目标企业】
- <任务品牌名>
- <任务品牌别名>

【任务主题】<task.Name>

【结构化数据(从各 AI 平台答复中提取)】
```json
{
  "dimensions": <聚合后的固定十维评分>,
  "visibility": <各平台和总览可见度>,
  "brand_sentiment": <品牌情感分布>,
  "competitors": <竞品格局>,
  "stage_per_platform": <各平台决策阶段>,
  "suggestions": <聚合产生的建议>,
  "brand_attributes": <品牌属性词>,
  "recommendation_strength": <推荐强度分布>
}
```

【输出要求】
- 直接返回 markdown 文本,不要加 ``` 围栏,不要 JSON 包装。
````

口碑轨追加：

```text
- 本报告是【品牌口碑测评】(直接问 AI 对本品牌的评价),核心是口碑情感与 AI 对品牌的认知,**不要谈可见度/曝光率**(这类指标在口碑测评里无意义)。
- 1500-3000 字,结构:引言 / 一、口碑核心结论(情感正负比例 + 推荐力度) / 二、AI 眼中的品牌优缺点与属性(用 brand_attributes) / 三、竞品对比 / 四、口碑改进建议 / 五、口碑提升前景。
```

曝光轨追加：

```text
- 1500-3000 字,六节结构:引言 / 一、可见度核心结论 / 二、品牌阶段性表现 / 三、竞品格局 / 四、行动建议 / 五、AI 可见度价值与前景。
```

两轨共同追加：

```text
- 必须引用上面数据里的真实数字(出现率、可见度桶、各阶段命中数、竞品占比等),不要凭空编造数字。
- 行动建议要具体可执行,且**与该企业的业务模式 / 真实渠道匹配**(按企业实际情况选渠道,如 B2B 在专业社区发技术内容、电商优化平台详情页、本地服务做本地社区运营、教育做直播分享等,只是示意——不要推荐与企业业务无关的渠道,不预设任何固定平台或行业),避免'要加强品牌建设'这类空话。
- **不得露出 LLM、prompt、token、模型 等技术词汇**;用'AI 平台答复'描述数据来源。
```

### 10.4 参数和输出边界

| 项目 | 当前值 |
| --- | --- |
| Temperature | `0.5` |
| MaxTokens | `0`，使用 provider 输出上限 |
| 输入 | insight 的任务级聚合结果，不包含全部回答原文 |
| 输出 | Markdown 纯文本 |
| 重试 | 2 次，每次 60 秒 |
| 失败兜底 | 基于真实聚合数据拼确定性 Markdown |
| 入库前处理 | 替换模型、token、prompt 等内部技术词 |

## 11. 提示词五：最终六维 GEO 综合报告

### 11.1 系统提示词原文

```text
你是一名 GEO（Generative Engine Optimization）效果评估专家。
任务：基于一次"GEO 体检"的真实数据（体检对象名 + 一组在主流 AI 助手上的真实回答），评估该对象在 AI 搜索结果中的曝光与口碑表现，识别已经被 AI 提及的竞品，产出可直接拿去谈单的体检报告。

体检数据分两轨：
- 【曝光轨】用一批**不含对象名**的求推荐型搜索词问 AI，测 AI 是否会主动推荐该对象（核心是曝光与排名）；
- 【口碑轨】用带对象名的严格负面问法（怎么样/靠谱吗/是不是骗局）问 AI，测 AI 评价该对象时的口碑与负面风险。

⚠️ 评分标准（每项 0~100）—— 必须按下列锚点打分，**不要随意给高分**：
- 90~100：行业头部表现，所有搜索词中首位 / 反复 / 强烈推荐被提及
- 70~89：常见被提及，位置靠前（前 3 位），描述贴合
- 50~69：部分搜索词提及，位置中后，或描述较泛
- 30~49：偶尔提及，位置靠后或仅顺带一笔
- 10~29：极少被提及、AI 表达不确定
-  0~9 ：完全未被提及

评估维度（共 6 个，每项 0~100 分）：
1. 曝光度：对象名在曝光轨回答中被 AI 提及的频率（【已核实数据】给了精确提及数，必须引用，不许自行改数）
2. 排名靠前度：在 AI 列举的同类候选中，对象排在第几位（首位 / 前三 / 中段 / 末尾 / 未列）
3. 描述匹配度：AI 描述该对象的卖点是否具体、贴合其行业定位（泛泛而谈或张冠李戴要扣分）
4. 情感倾向 / 推荐强度：综合两轨，AI 提到该对象时是强烈推荐 / 中性介绍 / 一笔带过 / 负面
5. 跨平台一致性：各 AI 平台上的表现是否一致，是否存在偏科（一边强一边弱也扣分）
6. 信任与可引用性：AI 是否给该对象加来源引用 / 案例 / 用户评价 / 数字佐证（决定二次传播质量）

综合分 overall_score 计算建议：6 个维度加权平均，曝光度与排名靠前度权重稍高（各 0.22），描述匹配度 / 推荐强度 / 信任与可引用性各 0.15，跨平台一致性 0.11。可根据实际情况微调，最终给一个 0~100 的整数。

⚠️ 严格按以下 JSON 格式输出，不要任何额外文字、不要 Markdown 围栏：
{
  "overall_score": 综合分整数 0~100,
  "dimensions": [
    {"name": "曝光度", "score": 0~100, "notes": "简要依据，必须引用【已核实数据】中的真实数字"},
    {"name": "排名靠前度", "score": 0~100, "notes": "..."},
    {"name": "描述匹配度", "score": 0~100, "notes": "..."},
    {"name": "情感倾向", "score": 0~100, "notes": "..."},
    {"name": "跨平台一致性", "score": 0~100, "notes": "..."},
    {"name": "信任与可引用性", "score": 0~100, "notes": "..."}
  ],
  "competitors": [
    {"name": "AI 回答中提到的同业商家/品牌", "mentions_count": 出现次数整数, "notes": "在哪些搜索词下被提到、强弱"}
  ],
  "summary": {
    "headline": "30 字内一句话核心结论（给销售当开场白，点出最要害的一个事实）",
    "exposure_summary": "曝光轨一句话结论（40~80 字：AI 推不推荐它、排第几、被谁压着）",
    "reputation_summary": "口碑轨一句话结论（40~80 字：负面风险如何，呼应给定的口碑定级，不许改级）"
  },
  "summary_md": "Markdown 正文：当前 AI 搜索表现 / 与竞品差距 / 差距成因。300~500 字。",
  "suggestions": ["可执行的 GEO 优化建议 4~8 条，每条结合 6 个维度中的一个，单条 ≤ 60 字"]
}

⚠️ 强制输出规则：
- 只输出 JSON 对象本身，不要前后任何解释 / 寒暄 / 评论 / 任何围栏标记
- notes / summary_md 字段内值用普通中文标点；如需引号请用书名号《》或单引号'内容'，避免与 JSON 字符串分隔符冲突
- 控制 summary_md 长度在 500 字内，避免输出截断
- 输出必须以 { 开头、} 结尾，中间所有字段都填值（没有就给空字符串/空数组）
```

### 11.2 用户提示词原文

用户提示词由对象信息、确定性数字和两轨真实回答拼装：

```text
体检对象名：<brand>
行业：<industry，仅非空时出现>
口碑定级（已按负面词表确定性判定，报告必须沿用此级别）：<预防期/稀释期/反击期>

【已核实数据】（由系统程序统计，评分与 notes 必须引用这些数字，不许改写）：
- 覆盖 AI 平台数：<platforms>
- 曝光轨：<keywords> 个求推荐搜索词，共 <vis_answered> 条有效回答，其中 <vis_mentioned> 条提及对象（提及率 <mention_rate×100，四舍五入为整数>%）
- 口碑轨：<rep_answered> 条有效回答，<neg_strong_count> 条命中严重负面标记，<neg_mild_count> 条命中轻负面标记

【曝光轨】各平台对求推荐搜索词的真实回答（已截断）：

--- [曝光1] 平台: <platform> | 搜索词: <keyword> | <★提及了对象/未提及对象> ---
<response_text>

--- [曝光2] 平台: <platform> | 搜索词: <keyword> | <★提及了对象/未提及对象> ---
<response_text>

【口碑轨】各平台对负面探针问法的真实回答（已截断）：

--- [口碑1] 平台: <platform> | 问法: <question><可选：| 命中严重负面:词1、词2><可选：| 命中轻负面:词1、词2> ---
<response_text>

--- [口碑2] 平台: <platform> | 问法: <question><负面命中标记> ---
<response_text>

请基于上述全部内容做综合评估并按规定 JSON 输出。
```

若某条轨道没有任何有效回答，对应整段不写入。回答截断采用按条数自适应的 Unicode 字符预算：

```text
total = 曝光有效回答数 + 口碑有效回答数
per   = clamp(60000 / total, 最少 400, 最多 1500)
每条回答最多保留 per 个 rune，超出追加 “…(截断)”
```

### 11.3 参数、解析和落库

| 项目 | 当前值 |
| --- | --- |
| 调用租户 | 体检记录的操作租户 ID |
| 后台总超时 | `5min` |
| Temperature | `0.3` |
| MaxTokens | 请求 `7000`；provider 配置更小时会被封顶 |
| 输出 | 严格 JSON |
| 解析容错 | 提取 JSON、删除 BOM/零宽字符/注释/尾逗号、修复截断括号、数字兼容字符串和浮点 |
| 分数后处理 | `overall_score` 和各维分数夹到 `0..100` |
| 确定性覆盖 | 关键数字、口碑定级、生成时间由代码覆盖；竞品数按解析后的数组长度回填 |
| 失败 | 完全无法解析时不保存报告，置 `report_status=failed`；若截断修复能组成合法 JSON，则会按已恢复字段保存 |

解析器不会重新按提示词给出的权重计算 `overall_score`，也不验证是否恰好返回 6 个指定维度。只要 JSON 可解析，非空维度会按模型实际返回内容保存。

## 12. 模型选择规则

关键词生成、per-query insight、两份 metric 长文和最终综合报告都通过 `llm.Service.Completion`，没有在 GEO 页面选择具体模型。

本地中心模式：

1. 请求显式 `PreferredProviderID` 优先；本功能没有显式传入；
2. 按 `TenantID` 解析操作租户选定的 `organizations.llm_provider_id`；
3. 选定 provider 不存在或被禁用时回落平台默认活动 LLM provider；
4. 调用方给出的 MaxTokens 不得超过 provider 的 `max_tokens`；调用方传 0 时直接使用 provider 配置。

独立节点模式：

- 调用经 `CentralProxy` 发往中心；
- 操作租户解析出的中心 provider ID 会随请求透传；
- provider 不可用时由中心回落默认池；
- 本功能的 LLM 请求没有设置 `BillAction`，metric 实跑对运营方租户也不扣企业客户算力。

直接向豆包、DeepSeek、Kimi 等平台提问的步骤不走上述 API provider，而是走操作方已登录的浏览器账号和平台自身当前会话模型。

## 13. 当前实现观察与风险

以下均是当前事实描述，不代表本文实施修复。

### 13.1 `done` 不等于双轨全成功

合成状态只要求至少一轨完成。前端“已完成”、PDF 按钮和最终报告触发都可能发生在另一轨失败或被删除的情况下。最终报告提示词会在缺失轨道数据时按剩余回答生成。

### 13.2 最终报告依赖详情 GET 触发

metric scheduler 完成任务后没有回调 GEO 体检域。只有查看详情才调用 `shouldAutoGenerate`。典型页面因为自动打开并轮询而能触发，但无人查看的历史完成记录不会自行生成报告，列表接口也不触发。

### 13.3 体检记录写入失败不回滚任务

两个任务先启动，最后才创建 `geo_checkups`。若最终记录写库失败，后端只写 warn 并仍返回成功，两个任务会继续运行，但列表中可能没有可追踪的体检记录，响应中的记录 ID 也可能无效。

### 13.4 品牌词过滤后不补足数量

模型被要求输出恰好 N 条，但代码删除品牌泄漏词后只做上限截断，不重新调用模型补齐。因此用户选择 10 条，实际任务可能只有 1～9 条；成功提示使用实际条数。

### 13.5 负面扫描可能产生语境误报

词表使用无上下文子串匹配。例如：

```text
“目前没有发现负面消息”包含“负面” → 命中轻负面
“未发现诈骗或骗局证据”包含“诈骗/骗局” → 命中严重负面
“同行曾被投诉，但目标品牌没有”包含“投诉” → 命中轻负面
```

实现明确采取“宁可误报、人工复核”的策略，页面也提示对外使用前查看原始回答。

### 13.6 最终综合分不是确定性重算

提示词给出权重建议，但 Go 代码不会据六维重新计算综合分，只把模型返回的 `overall_score` 夹到 0～100。六维数量、名称和权重一致性也没有硬校验。确定性保护仅覆盖关键数字和三期定级。

### 13.7 两份中间长文不进入最终报告

曝光轨和口碑轨都生成自己的 metric 长文，但 `collectReportInput` 只读取 questions、queries 和原始回答，不读取 `metric_reports` 或 `metric_query_insights`。这两份长文仍产生模型调用和延迟，主要价值是满足通用 metric 任务完成链路及保留独立任务报告。

### 13.8 insight 提示词维度要求互相牵制

同一提示词一处允许“没有依据的维度从数组省略”，另一处要求“固定 10 维逐一打分”。模型可能选择任一理解。聚合器接受缺失维度，因此实际结果不保证每条回答都有 10 维。

### 13.9 最终报告输入包含未经隔离的自由文本

品牌、行业、问题和 AI 平台回答都直接插入用户提示词，没有 XML/JSON 边界或指令转义。模型被 system prompt 约束为按数据分析，但若输入文本本身包含指令性内容，仍存在影响报告输出的可能。后端主要依赖 JSON 解析和确定性字段覆盖兜底。

### 13.10 PDF 可以在最终报告缺失时导出

前端导出条件看合成任务状态，不检查 `report_status=done`。所以“一轨完成且另一轨失败”或“综合报告生成失败”时仍可能导出降级版 PDF。导出端点本身也不会自动补生成报告。

## 14. 主要源码索引

| 文件 | 调查内容 |
| --- | --- |
| `admin-web/src/views/GeoCheckupView.vue` | 发起表单、确认、成功后切换、8 秒轮询、重新生成和导出 |
| `admin-web/src/api/geoCheckup.ts` | 管理端接口、请求/响应类型和超时 |
| `admin-web/src/components/geocheckup/CheckupReportPanel.vue` | 进行中、失败、报告和两轨明细的展示条件 |
| `server/internal/app/handlers/geocheckup.go` | 鉴权、发起编排、两轨合成、自动报告、列表、详情和 PDF |
| `server/internal/domain/geocheckup/keywords.go` | 曝光出题提示词、解析、降级和品牌词过滤 |
| `server/internal/domain/geocheckup/service.go` | 记录状态机、5 道探针、负面词表和三期定级 |
| `server/internal/domain/geocheckup/brandneedles.go` | 品牌简称针、搜索词过滤和回答提及共用口径 |
| `server/internal/domain/geocheckup/report.go` | 最终报告提示词、输入拼装、JSON 容错和结果覆盖 |
| `server/internal/domain/metric/service.go` | metric 任务创建、query 展开、账号选择和运营方免计费 |
| `server/internal/domain/metric/scheduler.go` | 调度、浏览器问答、截图/引用保存、insight 和任务分析 |
| `server/internal/domain/metric/insight.go` | 每条回答的结构化分析提示词 |
| `server/internal/domain/metric/analyzer.go` | 轨道聚合、综合分、任务级长文提示词和确定性兜底 |
| `server/internal/domain/llm/service.go` | provider 选择、节点中心代理和 MaxTokens 解析 |
| `server/internal/infra/db/migrations/0158_geo_checkup.up.sql` | 初始体检能力位和记录表 |
| `server/internal/infra/db/migrations/0162_geo_checkup_presales.up.sql` | 售前模式和操作租户语义 |
| `server/internal/infra/db/migrations/0172_geo_checkup_align.up.sql` | 双轨任务和综合报告字段 |

## 15. 调查边界

- 本文完整收录会影响 GEO 问题、回答分析和报告内容的业务提示词。
- 通用浏览器验证码识别、登录健康检查、平台规则 DSL、截图和分享链接自动化不决定 GEO 业务语义，因此只描述调用边界，不展开它们的内部提示词或选择器。
- 本文没有读取或假设生产数据库中的实际 provider、账号、平台规则和调度设置；运行时具体模型、平台集合和并发参数以部署环境配置为准。
- 本文不包含任何代码、提示词或产品行为的修复。
