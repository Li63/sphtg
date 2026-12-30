# 数据看板重做 + 信源洞察 · 设计方案

> 版本 v1（2026-06-27）· 待用户确认后落地 Vue/Go
> 前端遵循 5 skills：frontend-design / ui-ux-pro-max / impeccable / design-md / better-icons
> 对应需求：① GEO AI 数据看板 UI 美工优化（结合拓词×测评，参考 geo.zxaigc.com/geo-dashboard）；② AI 测评信源的总结、分析与提示。

---

## 0. 目标与边界

| | 内容 |
|---|---|
| **要做** | (A) 两个看板的视觉重做 + 信息架构拓充（拓词×测评×信源打通）；(B) 信源洞察模块：真实联网信源 `[{link,title}]` 的展示 / 域名聚合 / AI 总结提示 |
| **不破坏** | 看板「真实数据驱动、绝不暴露模型/token、空面板自动隐藏、白标随归属、尊重 reduce-motion」四不变量；`.geo-report` 研报设计系统与导出 PDF 同源 |
| **不在本期** | 不动测评引擎/Python；不改 fake_ratio 真假参半机制（只换皮 + 拓面板）；规则编辑器 4 新字段适配单列一节（小改） |

---

## 1. 现状盘点（两块看板 + 数据资产）

### 1.1 两块看板

| 看板 | 文件 | 形态 | 受众 | 现状 |
|---|---|---|---|---|
| **内部·效果看板** | `portal-web/src/views/metric/MetricDashboardView.vue` | 浅色研报（`.geo-report` 钴蓝） | 登录客户 | 5 KPI + 平台曝光柱/环 + 情感饼 + 月趋势 + 最近任务表；SVG 自绘 |
| **公开·数据大屏** | `portal-web/src/views/AIReportView.vue` | 深色玻璃拟态 + 粒子背景，3 板纵滑/演示 | 免登录分享（`/ai-report?code=`） | 核心盘 / 竞争·信源 / 记录·建议；已把拓词覆盖+测评聚合在一起 |

> 二者**共享同一份后端负载 `AIDashboard`**（`server/internal/domain/metric/ai_dashboard.go`，15 个面板字段）。公开大屏走 `aiReportApi.get(code)`；内部效果看板走 `dashboard/summary`+`platform-trend`（结构略不同，本期统一向 `AIDashboard` 靠拢）。

### 1.2 数据资产（已有，真实可用）

`AIDashboard` 已含：`headline`(11 KPI) / `benchmarks`(行业对标) / `diagnosis` / `ranking`(Top1-5) / `platforms`(各平台) / `trend`(月度) / `sentiment` / `dimensions`(雷达) / `competitors` / `citation_sources` / `keyword_coverage` / `brand_attributes` / `keyword_ranking`(热门提问榜) / `answer_details`(真实回答+分享链接) / `suggestions`。

**结论：信息维度已经很全，本期重点是「美工重排 + 信源升级」，不是补数据。**

### 1.3 ⭐ 信源数据：两套，差异是本方案核心

| 字段 | 来源 | 形态 | 现状 |
|---|---|---|---|
| `metric_query_insights.citation_sources` → `AICitation{source,count,share}` | LLM 从答复**正文**抽来源**名** | `string[]` / 名称+次数 | ✅ 已聚合、已展示（CitationBars / Top信源平台） |
| **`metric_queries.citations`** | 浏览器引擎从**联网搜索结果卡片**抓的**真实链接** | **`[{link,title}]`** | ✅ 已透传（任务详情 `queries[].citations`）；❌ **前端零展示、零聚合、零分析** |

> 需求二 = 吃掉第二行。`citations` 是真实可点 URL（带标题），价值远高于裸来源名——它能回答 GEO 最关键的问题：**「AI 回答你行业问题时，到底引用了哪些具体文章/站点？我该去哪儿铺内容才能被引用？」**

---

## 2. 信息架构：拓词 × 测评 × 信源 打通

把看板从「测评结果展示」升级为「GEO 作战地图」，三段闭环：

```
拓词(覆盖什么问题) → 测评(AI 怎么答/提没提我) → 信源(AI 从哪儿取材) → 行动(去哪儿发文)
   keyword_coverage      visibility/rank/sentiment    citation_intel        自媒体发文/媒体广场
```

新看板按**四个叙事区**组织（每区 = 一个回答某个业务问题的面板组）：

| 区 | 业务问题 | 主要面板（数据来源） |
|---|---|---|
| **① 总览盘** | 我的 AI 可见度现在几分？ | 可见度仪表 + 核心 KPI 带 + 行业对标 + 趋势 + 一句话诊断 |
| **② 平台 & 竞争** | 哪个 AI 平台表现好？谁在抢我位置？ | 各平台曝光/Top1 矩阵 + 竞品声量榜 + 排名分布 + 情感 |
| **③ 内容 & 词** | 我覆盖了哪些问题？AI 怎么描述我？ | 关键词覆盖台账（拓词） + 热门提问命中榜 + 品牌印象词云 + 维度雷达 |
| **④ 信源 & 行动** ⭐新重点 | AI 从哪儿取材？我下一步去哪发？ | **信源域名榜（真实链接）** + **信源结构(自有/第三方/竞品)** + **AI 信源提示** + 优化建议 + 对话回放 |

---

## 3. 需求一：看板 UI 美工重做

### 3.1 视觉方向（design-md「data-dense」 + frontend-design）

吸收 Datadog / PostHog 数据密集型设计语言的硬规则，落到我们已有的 token 体系：

- **数字即主角**：所有指标 `font-variant-numeric: tabular-nums`（已有 `.tabular-nums`），大号评分用等宽 lining 数字。
- **扁平 + 发丝线**：卡片去重阴影，1px 发丝边 + 轻微底色分层（`--g-border` / `--g-bg-subtle`）；hover 只换边色不抬升（大屏例外可保留辉光）。
- **图表配色锁序**：本品牌恒定钴蓝 `--g-chart-1`，竞品/其它走声明序 `--g-chart-2..6`，跨面板语义一致（颜色 = 身份）。状态色（正/负/警）只给情感与升降，绝不混入分类色。
- **4px 栅格节奏**：沿用 `--g-space-*`；卡片内边距统一，区与区之间 24/32px 大间距分章。
- **两套皮，一套骨**：
  - 内部效果看板 = **浅色研报**（`.geo-report` 钴蓝，商务可信，便于截图/导出 PDF 同源）。
  - 公开大屏 = **深色科技大屏**（保留粒子背景+玻璃面板+辉光数字，参考 index-1/index-2 的大屏感），但**收敛配色到 1 主 + 2 辅**，去掉过饱和多色，提升高级感。
- **图标统一走 better-icons**（Iconify SVG，1.5px 同族 stroke），替换现有 emoji/`data-ic` 字形与裸 antd 图标，保证跨端一致。

> 具体视觉以 HTML 原型呈现（见交付物），并对照参考站 index-1/index-2 调校；本节定原则。

### 3.2 内部·效果看板（MetricDashboardView）重做

- KPI 从 5 张升级为「**1 主仪表（可见度综合分）+ 5~6 副指标小卡**」的非对称布局（frontend-design：打破均分网格，主指标占视觉焦点）。
- 平台曝光：双层柱（曝光率/Top1）+ 右侧迷你 sparkline 趋势；环图改为「平台声量占比」donut + 图例带平台图标。
- 新增「**关键词覆盖**」与「**热门提问命中榜**」两卡（拓词数据进内部看板，当前内部看板没有）。
- 新增「**信源洞察**」卡（见 §4）。
- 最近任务表保留，密度收紧到 Datadog 式 28~32px 行高 + 发丝分隔。

### 3.3 公开·数据大屏（AIReportView）重做

- 三板保留，配色收敛；标题区/页码轴/演示模式保留（已是亮点）。
- **板②** 拆分更清晰：竞争 vs 维度 vs 情感分列，避免一屏堆太满（ui-ux-pro-max `data-density`）。
- **板④（原板③记录·建议）升级为「信源 & 行动盘」**：信源从「Top 信源平台横条」升级为**信源域名榜（可点真实链接）+ 信源结构环 + AI 信源提示卡**（见 §4.4）。
- 大屏数字辉光、count-up、stagger 入场全部保留（尊重 reduce-motion）。

### 3.4 内部/大屏统一向 `AIDashboard` 靠拢

内部效果看板当前用 `dashboard/summary` 的旧结构。建议：内部看板复用 `BuildAIDashboard`（已有缓存版），减少两套聚合逻辑分叉。差异仅「内部可显更多真实细节、大屏受 fake_ratio 美化」——已由 `fakeRatio` 参数天然区分（内部传 0=纯真实）。

---

## 4. 需求二：信源总结、分析与提示 ⭐

### 4.1 现状与缺口

- 已有：真实 `citations:[{link,title}]` 透传到任务详情，但前端只在每条 query 下显示 LLM 抽的 `citation_sources` 裸名 tag（`MetricTaskDetailView.vue:442`）。
- 缺口：① 真实链接没展示（不可点、看不到具体文章）；② 没按域名聚合（看不到「AI 最常从哪个站取材」）；③ 没有总结与行动提示。

### 4.2 后端：聚合 + 提示（两层，先确定性后 LLM）

**层一 · 域名聚合（确定性，必做，零成本）**
扫租户/任务全部 `query.citations` → 解析每条 link 的注册域名（`zhihu.com`/`baike.baidu.com`/`mp.weixin.qq.com`…）→ 归一映射到可读站点名 → 聚合：

```
每个域名: { domain, site_name, count, share, is_owned(命中企业官网域?),
            platforms[](哪些 AI 引了它), samples[]:{title, link}(取前 3 条真实链接) }
```

- `is_owned`：拿企业 `sites` 自有域名/官网域比对，判定「自有内容 vs 第三方 vs 竞品域」。
- 复用 `aggregateInsights` 同款一次扫描；新增 `aggregateCitations(tenantID/taskID)`。
- 站点名映射表（知乎/百度百科/公众号/今日头条/搜狐/百家号/小红书/B站/官网…）放 `ai_dashboard.go` 常量，未知域名回落主域。

**层二 · AI 信源提示（LLM，可选缓存）**
把「域名榜 Top N + 是否含自有域 + 样本标题」喂轻量 LLM，产出：

```
summary: 1~2 句话总结（"AI 回答你所在行业的问题时，约 62% 的引用来自知乎、百度百科与垂直媒体，自有官网仅占 4%。"）
hints:  2~4 条可执行 GEO 建议，每条带 action 锚点：
        - "知乎被引用最多(31%) → 你已开通自媒体发文，建议优先发知乎"  → 跳 /selfmedia
        - "百度百科占 18% 但无你的词条 → 建议补建/优化品牌词条"
        - "自有官网被引仅 4% → 官网内容结构化不足，建议..."
```

- 复用现有 LLM 调用基建（report/summary 同路径），**输出绝不含模型/token**（不变量）。
- 缓存：随 `BuildAIDashboardCached` 一起缓存；任务级随 report 落库或 5min TTL。
- 失败/无数据：`summary` 空 + 回落「确定性模板提示」（如「AI 最常引用 {topDomain}，建议在该渠道加强内容」），保证永不白屏。

> 行动提示与系统现有能力打通是最大产品价值：**自媒体发文（9 平台）/ 媒体广场采买**正好覆盖「去哪发」，信源提示直接给跳转锚点，形成「测评→发现→发文」闭环。

### 4.3 DTO / 接口设计

**新增结构（Go `ai_dashboard.go` + TS `aiReport.ts`/`metric.ts` 同步）**

```go
// 信源域名(真实链接聚合)
type AICitationDomain struct {
    Domain    string             `json:"domain"`
    SiteName  string             `json:"site_name"`
    Count     int                `json:"count"`
    Share     float64            `json:"share"`      // 0-1
    IsOwned   bool               `json:"is_owned"`   // 命中企业自有域
    Platforms []string           `json:"platforms"`  // 哪些 AI 引了它
    Samples   []AICitationLink   `json:"samples"`    // 前 3 条真实链接
}
type AICitationLink struct {
    Title string `json:"title"`
    Link  string `json:"link"`
}
// 信源洞察(总结+提示)
type AICitationIntel struct {
    Domains    []AICitationDomain `json:"domains"`      // 域名榜(按 share 降序)
    OwnedShare float64            `json:"owned_share"`  // 自有内容被引占比 0-1
    ThirdShare float64            `json:"third_share"`
    Summary    string             `json:"summary"`      // AI 总结(可空)
    Hints      []AICitationHint   `json:"hints"`        // 行动提示
}
type AICitationHint struct {
    Text   string `json:"text"`
    Action string `json:"action"`  // "" | "selfmedia" | "media_square" | "site" | "knowledge"
}
```

**挂载点**
- `AIDashboard` 新增 `citation_intel AICitationIntel`（公开大屏 + 内部看板共用）。
- 任务详情 `Report` 可加 `citation_intel`（任务级聚合，钻取用）；每条 query 的 `citations:[{link,title}]` 已透传，前端直接渲染。
- **无需新增免登录端点**；公开大屏沿用 `/api/v1/public/ai-dashboard`，内部沿用任务详情/看板接口。

### 4.4 前端：信源洞察模块（3 处落点，1 套组件）

新增 1 个可复用组件族（`charts/CitationIntel*`），3 处复用：

1. **任务详情·单 query（`MetricTaskDetailView`）**：在「AI 引用源」裸 tag 之上，新增「**参考来源**」卡：真实链接列表（站点 favicon + 标题 + 域名，可点新窗打开）。`citations` 空时不渲染。
2. **任务详情·任务级**：在报告区新增「**信源洞察**」章：域名榜横条（带样本链接展开）+ 自有/第三方/竞品占比环 + AI 总结提示卡（提示带 action 跳转按钮）。
3. **公开大屏 / 内部看板**：原「Top 信源平台」面板升级为「信源洞察」面板（域名榜 + 结构环 + 提示）。

组件清单（沿用 SVG 自绘 + token 体系）：
- `CitationLinkList.vue`：真实链接卡片列表（favicon/标题/域名/平台徽标）。
- `CitationDomainBars.vue`：域名榜横条（升级版 CitationBars，可展开样本链接，标注 `is_owned`）。
- `CitationStructDonut.vue`：自有/第三方/竞品 三段环。
- `CitationHints.vue`：AI 总结 + 行动提示卡（提示按 action 渲染跳转按钮）。

---

## 5. 规则编辑器适配 + 账号名展示（小改，配套交付）

> 来自本次 8 平台打通的交接遗留项，顺带在本批次闭环，避免编辑规则丢字段。

1. **admin 规则编辑器**：`metric_rules` 新增 4 字段 `answer_api` / `citation_api` / `account_name_js` / `account_name_api`。
   - **先核对编辑器形态**：若是整条 JSON 编辑 → 零改；若是逐字段表单 → 必须补这 4 个输入框，否则保存丢字段（⚠ 坑）。
2. **账号名展示**：`platform_accounts.account_name` 已变真实平台用户名，列表展示自动生效；可选加「重新抓取账号名」按钮（需新后端接口，列为 P2）。
3. **失败文案**：限流重试耗尽 note=「平台连续 N 次返回繁忙/限流」，任务详情失败识别可加「限流」类型。

---

## 6. 落地拆解与里程碑

| 阶段 | 内容 | 产出 |
|---|---|---|
| **M0 方案 + 原型**（本轮） | 本文档 + HTML 看板原型（含信源模块） | 用户审阅确认 |
| **M1 信源后端** | `aggregateCitations` + `AICitationIntel` + LLM 提示 + 挂 `AIDashboard`/Report | Go，迁移如需站点名/owned 配置 |
| **M2 信源前端** | `CitationIntel*` 组件族 + 3 处落点接线 | Vue |
| **M3 看板视觉重做** | 内部效果看板 + 公开大屏换皮 + 拓词面板进内部看板 + better-icons 图标 | Vue |
| **M4 规则编辑器适配** | admin 4 字段表单（若逐字段） | Vue |
| **M5 验收** | `go build ./... && go test ./internal/domain/metric/...`；前端 build；真站抽样验证信源链接可点 | — |

---

## 7. 风险与不变量（红线）

- **真实优先**：信源域名聚合 100% 真实链接；LLM 提示失败必回落确定性模板，绝不编造链接。
- **不暴露内部**：信源提示/总结输出绝不含模型/token；公开大屏受 `fake_ratio` 影响的面板维持现有「有据可依」边界，信源真实链接属真实层不美化。
- **白标**：信源提示文案不得硬编码「元序界 GEO」，品牌全程取 `resp.brand`。
- **空态诚实**：无 citations 的租户/任务 → 信源面板自动隐藏或显「暂无信源数据」，不占位。
- **性能**：域名聚合复用单次扫描（≤5000 行上限同 insight）；favicon 用 `https://{domain}/favicon.ico` 或域名首字母兜底，懒加载。
- **GPT 审查**：DTO 字段、聚合 SQL、LLM 提示拼装均需可读、可测；前端组件遵循 5 skills 验收清单。
```
