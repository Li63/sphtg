# `portal/metric/{ID}` 分类提示词与参考项说明

> 当前实现快照：2026-07-27
>
> 页面入口：`portal-web/src/views/metric/MetricTaskDetailView.vue`
>
> 文档性质：仅记录当前实现，不包含改版方案、目标提示词或优化建议。

## 1. 文档范围与核心结论

本页面完成态报告并不是“每个分类调用一次 AI”。当前实现只有两类报告分析提示词：

1. **单次询问分析提示词**：每条 AI 平台答复完成后调用一次，生成 `metric_query_insights` 的结构化字段。维度评分、可见度、情感、决策旅程、竞争名次、推荐强度、信源溯源、品牌属性、竞品和内容缺口主要从这些字段聚合而来。
2. **完整分析报告提示词**：任务级结构化数据聚合完成后调用，生成“GEO 价值与前景”的 Markdown 长文。

此外还有两类不使用提示词的数据：

- **确定性统计**：占比、次数、排名分布、综合分和建议优先级均由 Go 代码计算。
- **真实信源洞察**：浏览器从 AI 平台页面 DOM 或对话流 API 抓取真实引用链接，再按域名统计；任务详情页的信源总结和行动提示不调用 AI。

页面中的“信源溯源”和“信源洞察”是两套不同数据：

| 页面分类 | 原始数据 | 数据形态 | 是否由分析 AI 抽取 |
| --- | --- | --- | --- |
| 信源溯源 | `metric_query_insights.citation_sources` | 来源名称数组，如 `百度百科`、`知乎` | 是，从答复正文抽取 |
| 信源洞察 / 单条参考来源 | `metric_queries.citations` | 真实链接数组 `[{title,link}]` | 否，由浏览器引擎抓取 |

## 2. 完整数据流

```mermaid
flowchart TD
    A["关键词问题 × AI 平台"] --> B["浏览器执行询问"]
    B --> C["抓取答复正文 response_text"]
    B --> D["抓取真实引用链接 citations"]
    B --> E["抓取分享链接 / 截图 / 品牌机械命中"]

    C --> F["单次询问分析提示词"]
    F --> G["metric_query_insights"]
    G --> G1["品牌提及 / 情感 / 排名 / 推荐"]
    G --> G2["固定十维评分 / 竞品 / 属性"]
    G --> G3["来源名称 / 内容缺口 / 原文证据"]

    G --> H["aggregateInsights 数学聚合"]
    E --> H0["无有效 insight 时的机械可见度兜底"]
    H0 --> H
    H --> I["评分与报告结构化字段"]
    I --> J["完整分析报告提示词"]
    J --> K["summary_md"]
    I --> L["metric_reports"]
    K --> L

    D --> M["metric_queries.citations"]
    M --> N["任务级真实信源域名聚合"]
    N --> O["citation_intel：比例 / 总结 / 行动提示"]

    L --> P["GET /portal/metric/tasks/{ID}"]
    O --> P
    C --> P
    D --> P
    E --> P
    P --> Q["portal/metric/{ID}"]
```

关键执行顺序：

1. `scheduler.runQueryOnce` 调用平台引擎执行询问。
2. `Repository.SetQueryDone` 保存答复正文、截图、分享链接和机械品牌命中结果。
3. 如果抓到真实引用链接，`Repository.SetQueryCitations` 保存 `metric_queries.citations`。
4. `InsightBuilder.Build` 调用单次询问分析提示词，将结构化结果写入 `metric_query_insights`。
5. 任务全部询问结束后，`Analyzer.Build` 读取 insight，并只聚合 `query.status=done` 的成功监测。
6. `computeVisibilityScore` 或 `computeReputationScore` 计算综合分。
7. `Analyzer.callSummary` 调用完整分析报告提示词生成 `summary_md`。
8. `Service.GetTaskDetail` 返回任务、问题、询问、报告，并现场装配任务级 `citation_intel`。

主要源码：

- `server/internal/domain/metric/scheduler.go`：询问结果保存与 insight 触发。
- `server/internal/domain/metric/insight.go`：单次询问分析提示词和结果解析。
- `server/internal/domain/metric/aggregator.go`：任务级数学聚合。
- `server/internal/domain/metric/score.go`：综合评分。
- `server/internal/domain/metric/analyzer.go`：报告装配和长文提示词。
- `server/internal/domain/metric/citation_intel.go`：真实信源域名聚合。

## 3. 共用提示词一：单次询问分析

### 3.1 调用时机与模型参数

每条 query 成功完成后同步调用一次 `InsightBuilder.Build`。手动点击“重新分析”时也复用同一函数并覆盖旧 insight。

| 项目 | 当前值 |
| --- | --- |
| 系统角色 | AI 平台答复内容分析师 |
| Temperature | `0.2` |
| MaxTokens | `0`，使用当前 provider 配置的输出上限 |
| 输入答复长度 | 调用 `truncate(response_text, 4000)`；实际实现按 UTF-8 **字节预算**截断并回退到合法字符边界 |
| 输出格式 | 严格 JSON |
| 保存表 | `metric_query_insights` |
| 失败行为 | query 本身仍保持成功，insight 写入带 `error` 的占位行，可手动重跑 |

系统提示词原文：

````text
你是 AI 平台答复内容分析师,只输出严格 JSON,不要 ``` 围栏,不要解释性文字。
````

### 3.2 用户提示词原文（动态值以占位符表示）

以下内容对应 `buildInsightPrompt` 当前拼装结果；`<...>` 是运行时动态值，不属于原始固定文案。

````text
分析一段 AI 答复,抽出结构化字段。

【提问维度】<question.Dimension>
【提问内容】<question.Question>
【AI 平台】<query.PlatformCode>

【目标品牌候选(在答复中识别曝光)】
- <品牌名或别名 1>
- <品牌名或别名 2>

【AI 答复原文】
<query.ResponseText，按 4000 字节预算截断>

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

### 3.3 当前提示词实际参考项

| 参考项 | 来源 | 用途 |
| --- | --- | --- |
| 提问维度 | `metric_questions.dimension` | 告诉分析 AI 当前问题的业务角度 |
| 提问内容 | `metric_questions.question` | 判断答复是否完整、处于什么决策阶段 |
| AI 平台 | `metric_queries.platform_code` | 提供平台上下文，后续聚合按平台分桶 |
| 目标品牌候选 | 优先任务 `brand_name + brand_aliases`；老任务回落租户名称 | 判断品牌提及、情感、排名和品牌属性 |
| AI 答复原文 | `metric_queries.response_text` | 所有结构化分析的直接文本证据 |

当前提示词**没有**把以下数据传给单次分析 AI：

- 浏览器抓到的真实引用链接 `metric_queries.citations`；
- 截图或 AI 对话分享链接；
- 企业知识库内容；
- 任务级历史结果或其它 query 的答复；
- 任务配置中的产品描述、品牌描述、地域和关键词矩阵。

### 3.4 输出字段与归一化

| 字段 | 落库字段 | 归一化/兜底 |
| --- | --- | --- |
| `brand_mentioned` | `brand_mentioned` | bool 直接转 `0/1` |
| `brand_sentiment` | `brand_sentiment` | 非法值回落 `neutral` |
| `brand_position_rank` | `brand_position_rank` | 原值落库；未提示例为 `-1` |
| `recommendation_strength` | `recommendation_strength` | 非法值回落 `none` |
| `answer_completeness` | `answer_completeness` | 非法值回落 `partial` |
| `answer_stage` | `answer_stage` | 非法值回落空字符串 |
| `dimension_hits` | JSON | 聚合时只接受固定十维，分数夹到 `0..100` |
| `competitors_mentioned` | JSON | 名称、情感、排名、位置和优势原样保存 |
| `evidence_quotes` | JSON | 原样保存 |
| `citation_sources` | JSON | 来源名称原样保存 |
| `content_gaps` | JSON | 缺口文本原样保存 |
| `brand_attributes` | JSON | 属性文本原样保存 |

当前提示词中的维度规则存在两段并列文案：前段允许“未涉及的维度从数组省略”，最后字段约束又写“必须对十个固定维度逐一打分”。后端最终以实际返回内容为准；缺失维度在任务聚合时补为“暂无数据”。

源码位置：

- `server/internal/domain/metric/insight.go`：`InsightBuilder.callLLM`、`buildInsightPrompt`、`normSentiment`、`normStrength`、`normCompleteness`、`normStage`。
- `server/internal/domain/metric/service.go`：`RebuildQueryInsight`。

## 4. 共用提示词二：“GEO 价值与前景”完整分析报告

### 4.1 调用方式

任务级结构化字段聚合和综合分计算完成后，`Analyzer.callSummary` 单独调用一次 AI 生成 Markdown 长文。

| 项目 | 当前值 |
| --- | --- |
| Temperature | `0.5` |
| MaxTokens | `0`，使用 provider 输出上限 |
| 单次超时 | `60s` |
| 最大尝试次数 | `2` |
| 输出 | Markdown 纯文本 |
| 失败兜底 | `buildFallbackSummary` 根据聚合数据确定性生成 Markdown |
| 入库前处理 | `scrubLLMSensitive` 替换内部模型、token、prompt 等技术词 |

### 4.2 系统提示词原文

可见度测评：

```text
你是企业 AI 曝光度顾问,擅长把数据写成有结构、有数字、有动作的 markdown 分析报告。
```

口碑/品牌词测评：

```text
你是企业品牌口碑顾问,擅长把 AI 对品牌的评价数据写成有结构、有数字、有动作的 markdown 口碑分析报告。
```

### 4.3 用户提示词原文（动态 JSON 以占位符表示）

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
  "suggestions": <确定性生成的改进建议>,
  "brand_attributes": <品牌属性词>,
  "recommendation_strength": <推荐强度分布>
}
```

【输出要求】
- 直接返回 markdown 文本,不要加 ``` 围栏,不要 JSON 包装。
````

口碑测评追加：

```text
- 本报告是【品牌口碑测评】(直接问 AI 对本品牌的评价),核心是口碑情感与 AI 对品牌的认知,**不要谈可见度/曝光率**(这类指标在口碑测评里无意义)。
- 1500-3000 字,结构:引言 / 一、口碑核心结论(情感正负比例 + 推荐力度) / 二、AI 眼中的品牌优缺点与属性(用 brand_attributes) / 三、竞品对比 / 四、口碑改进建议 / 五、口碑提升前景。
```

可见度测评追加：

```text
- 1500-3000 字,六节结构:引言 / 一、可见度核心结论 / 二、品牌阶段性表现 / 三、竞品格局 / 四、行动建议 / 五、AI 可见度价值与前景。
```

两种测评共同追加：

```text
- 必须引用上面数据里的真实数字(出现率、可见度桶、各阶段命中数、竞品占比等),不要凭空编造数字。
- 行动建议要具体可执行,且**与该企业的业务模式 / 真实渠道匹配**(按企业实际情况选渠道,如 B2B 在专业社区发技术内容、电商优化平台详情页、本地服务做本地社区运营、教育做直播分享等,只是示意——不要推荐与企业业务无关的渠道,不预设任何固定平台或行业),避免'要加强品牌建设'这类空话。
- **不得露出 LLM、prompt、token、模型 等技术词汇**;用'AI 平台答复'描述数据来源。
```

### 4.4 当前长文提示词参考项边界

实际传入长文 AI 的结构化字段只有：

- `dimensions`
- `visibility`
- `brand_sentiment`
- `competitors`
- `stage_per_platform`
- `suggestions`
- `brand_attributes`
- `recommendation_strength`

当前没有传入：

- `overall_score` 和 `score_breakdown`；
- `citation_sources`；
- `citation_intel` 和真实引用链接；
- `rank_distribution`；
- 每条答复原文、证据片段和分享链接；
- 企业知识库内容。

`Analyzer.ragContext` 当前存在于代码中，可以按任务名检索知识库，但没有调用方，未进入 `buildSummaryPrompt`。

源码位置：`server/internal/domain/metric/analyzer.go` 的 `callSummary`、`callSummaryWithRetry`、`buildSummaryPrompt`、`buildFallbackSummary`、`ragContext`、`scrubLLMSensitive`。

## 5. 报告分类总览

所有结构化分类在聚合前统一过滤：

- query 的 `status` 必须为 `done`；`failed`、`skipped`、`pending`、`running` 均不进入统计和评分分母；
- insight 的 `error` 非空时不参与；
- `answer_completeness == off_topic` 时不参与；
- 若所有 insight 均不可用，可见度任务回落机械品牌命中统计；口碑任务直接失败，因为情感和推荐无法机械判断。

失败监测仍保留在任务进度、失败数量和询问记录中，只是不参与报告聚合、综合评分、大屏比例和信源比例。

| 页面分类标题 | 前端字段 | 直接数据来源 | AI 使用方式 | 最终算法 |
| --- | --- | --- | --- | --- |
| 综合可见度评分 | `report.overall_score`、`score_breakdown` | 多个聚合分类 | 间接使用单问分析结果 | 确定性公式 |
| 口碑综合评分 | 同上 | 情感 + 推荐强度 | 间接使用单问分析结果 | 确定性公式 |
| 维度评分(雷达) | `report.dimensions` | `dimension_hits` | 单问提示词直接产出 | 固定十维跨答复平均 |
| 大模型可见度 | `brand_visibility.visibility` | `brand_mentioned` | 单问提示词判断；全失效时机械兜底 | 平台命中数 / 有效答复数 |
| 品牌情感分布 / 品牌口碑情感 | `brand_visibility.brand_sentiment` | `brand_sentiment` | 单问提示词直接产出 | 仅品牌被提及答复计数 |
| 各平台决策旅程 / 口碑分布 | `stage_per_platform` | `answer_stage` 等 | 单问提示词直接产出 | 平台 × 阶段分桶 |
| 竞争名次分布 | `rank_distribution` | `brand_position_rank` | 单问提示词直接产出 | Top1..Top5 计数 |
| 推荐强度分布 | `recommendation_strength` | `recommendation_strength` | 单问提示词直接产出 | strong/weak/none/negative 计数 |
| 信源溯源 | `citation_sources` | insight 的来源名称数组 | 单问提示词直接产出 | 来源词频 Top10 |
| 品牌属性词 | `brand_attributes` | insight 的属性数组 | 单问提示词直接产出 | 属性词频 Top12 |
| 信源洞察 | `citation_intel` | `metric_queries.citations` | 不使用分析 AI | 真实链接域名聚合 |
| 竞品格局 | `report.competitors` | `competitors_mentioned` | 单问提示词直接产出 | 竞品词频与声量占比 |
| 改进建议 | `report.suggestions` | `content_gaps` | 缺口由单问提示词产出 | 代码生成标题、详情、优先级 |
| GEO 价值与前景 | `report.summary_md` | 聚合结构化数据 | 独立长文提示词 | AI Markdown；失败时模板兜底 |

## 6. 各分类详细参考

### 6.1 综合可见度评分

| 项目 | 当前实现 |
| --- | --- |
| 页面标题 | `综合可见度评分`，仅 `eval_kind=unbranded` |
| 参考项 | 总体可见度、竞争名次、品牌情感、推荐强度 |
| 独立提示词 | 无；使用单问提示词产生的结构化字段 |
| 公式 | `Score = V × M × 100` |
| 可见度 `V` | `品牌命中答复数 / 全部有效答复数`，是硬上限 |
| 质量系数 `M` | `0.85 + 0.10×位置质量 + 0.05×情感质量`，范围为 `0.85..1.0` |
| 位置质量 | Top1=`1.0`、Top2=`0.85`、Top3=`0.70`、Top4及以后=`0.50`、提及但无名次=`0.50` |
| 情感质量 | positive=`1.0`、neutral=`0.6`、negative=`0`；强推荐占比加最多 `0.1`，负推荐占比减最多 `0.1` |
| 维度质量 | 不参与综合可见度评分；`score_breakdown.dimension_quality` 仅为兼容旧报告保留，新报告固定为 `0` |
| 硬约束 | 品牌一次未出现则综合分直接为 `0`；最终分不高于 `V×100` |
| 样本提示 | 有效答复少于 3 条时仍计算，但 `sufficient=false` |
| 分档 | 90优秀、75良好、60一般、40偏弱、1差、0无可见度/数据不足 |
| 兜底 | 无有效 insight 时，可见度任务从成功 query 的 `metric_queries.mentioned_brand` 机械聚合 |

源码位置：`server/internal/domain/metric/score.go` 的 `computeVisibilityScore`、`positionQuality`、`visSentimentQuality`。

### 6.2 口碑综合评分

| 项目 | 当前实现 |
| --- | --- |
| 页面标题 | `口碑综合评分`，仅 `eval_kind=branded` |
| 参考项 | 品牌情感分布、推荐强度分布 |
| 独立提示词 | 无；使用单问提示词的 `brand_sentiment` 和 `recommendation_strength` |
| 基础分 | `(positive×100 + neutral×55 + negative×0) / total` |
| 推荐微调 | `+ 8×strong/total - 6×negative/total` |
| 结果范围 | 夹到 `0..100` 并四舍五入 |
| 兜底 | 无有效情感样本为 0；口碑任务没有机械情感兜底，无有效 insight 时任务分析失败 |

源码位置：`server/internal/domain/metric/analyzer.go` 的 `computeReputationScore`；`server/internal/domain/metric/score.go` 的 `reputationBreakdown`。

### 6.3 维度评分(雷达)

固定十维及含义：

| 维度 | 当前分数方向 |
| --- | --- |
| 口碑评价 | 越正面越高 |
| 性价比 | 价格与价值越匹配越高 |
| 品牌对比 | 相比竞品越有优势越高 |
| 潜在风险 | 风险越低越高 |
| 资质合规 | 资质越齐全、越合规越高 |
| 评估期 | 评估/选型阶段越被认可越高 |
| 专业服务 | 服务越专业、完善越高 |
| 隐形消费 | 收费越透明越高 |
| 行政处罚 | 越无处罚/违规越高 |
| 优势分析 | 差异化优势越突出、可验证越高 |

当前聚合口径：

- 只聚合 `brand_mentioned=1` 的答复；品牌缺席时没有品牌维度评分依据。
- 只接受上述固定十维，模型返回的其它名称直接丢弃。
- 单条分数夹到 `0..100`。
- 每个维度跨答复取整数平均分。
- `weight = 该维度命中次数 / 全部维度命中次数 × 100`；维度评分只用于雷达图，不参与综合可见度评分。
- 每个维度最多保留前三条 evidence，报告字段只取第一条。
- 未覆盖维度仍输出雷达坐标轴，`score=0`、`count=0`、`weight=0`、证据为“本轮测评未覆盖该维度”。

提示词来源：第 3 节单次询问分析中的十维定义和 `dimension_hits`。

源码位置：`server/internal/domain/metric/models.go` 的 `DefaultDimensions`；`server/internal/domain/metric/aggregator.go` 的 `aggregateDimensions`。

### 6.4 大模型可见度

| 项目 | 当前实现 |
| --- | --- |
| 页面标题 | `大模型可见度`，口碑任务隐藏 |
| 前端字段 | `report.brand_visibility.visibility` |
| 参考项 | 单问 `brand_mentioned`、query 平台代码 |
| 提示词 | 单问提示词通过目标品牌候选与答复正文判断 `brand_mentioned` |
| 聚合 | 总览 `all` + 每个平台分别计算 `brand_hits / total_queries` |
| 过滤 | 只统计 `query.status=done`，并排除 insight error 和 off_topic |
| 兜底 | 所有 insight 不可用时，用浏览器文本机械匹配得到的 `query.mentioned_brand` |
| 当前字段事实 | `VisibilityBucket.avg_rank` 类型存在，但当前 `aggregateVisibility` 不填充，保持零值 |

源码位置：`server/internal/domain/metric/aggregator.go` 的 `aggregateVisibility`、`aggregateVisibilityFromQueries`。

### 6.5 品牌情感分布 / 品牌口碑情感

| 项目 | 当前实现 |
| --- | --- |
| 页面标题 | 可见度任务为“品牌情感分布”，口碑任务为“品牌口碑情感” |
| 前端字段 | `brand_visibility.brand_sentiment`，老报告回落 `report.sentiment` |
| 参考项 | `brand_mentioned`、`brand_sentiment`、平台代码 |
| 提示词 | 单问提示词输出 positive/neutral/negative |
| 分母 | 仅 `brand_mentioned=1` 的有效答复 |
| 非法值 | 落库前归一为 neutral |
| 聚合 | 总体 positive/neutral/negative 次数，并保存 `by_platform` |
| 兜底 | 无有效情感样本时全零；没有机械情感分析 |

源码位置：`server/internal/domain/metric/aggregator.go` 的 `aggregateSentiment`。

### 6.6 各平台决策旅程 / 各平台口碑分布

| 项目 | 当前实现 |
| --- | --- |
| 页面标题 | 可见度任务为“各平台决策旅程”，口碑任务为“各平台口碑分布” |
| 前端字段 | `brand_visibility.stage_per_platform` |
| 参考项 | `answer_stage`、平台、品牌提及、品牌情感 |
| 提示词 | 单问提示词输出 evaluation/questioning/decision |
| 聚合 | 按 `platform × stage` 分桶，统计总答复、品牌命中、正面命中和负面命中 |
| 排序 | 阶段固定为 evaluation → questioning → decision；平台按代码字典序 |
| 非法值 | `answer_stage` 归一为空字符串，不参与阶段统计 |
| 过滤 | 只统计 `query.status=done`，error/off_topic 不参与 |

当前提示词只给出阶段枚举，没有逐项解释 evaluation、questioning、decision 的详细判定边界。

源码位置：`server/internal/domain/metric/aggregator.go` 的 `aggregateStages`。

### 6.7 竞争名次分布

| 项目 | 当前实现 |
| --- | --- |
| 前端字段 | `brand_visibility.rank_distribution` |
| 参考项 | `brand_mentioned`、`brand_position_rank` |
| 提示词 | “答复列出多品牌时本品牌排第几；未提填 -1” |
| 分母 | 所有 `query.status=done` 且 `brand_mentioned=1` 的有效答复，包括没有明确排名的答复 |
| 分桶 | Top1..Top5；大于 5 进入 `beyond5`；小于 1 不进桶 |
| Top1 占比 | `Top1次数 / mentioned` |
| 展示条件 | `mentioned > 0` |

源码位置：`server/internal/domain/metric/aggregator.go` 的 `aggregateRankDist`。

### 6.8 推荐强度分布

| 项目 | 当前实现 |
| --- | --- |
| 前端字段 | `brand_visibility.recommendation_strength` |
| 参考项 | `brand_mentioned`、`recommendation_strength` |
| 提示词 | 单问提示词输出 strong/weak/none/negative |
| 分母 | 仅 `query.status=done` 且 `brand_mentioned=1` 的有效答复 |
| 非法值 | 归一为 none |
| 聚合 | strong、weak、negative 分别计数，其余计入 none |

当前提示词只给出推荐强度枚举，没有逐级定义 strong、weak、none、negative 的详细判定阈值。

源码位置：`server/internal/domain/metric/aggregator.go` 的 `aggregateRecommendation`。

### 6.9 信源溯源

| 项目 | 当前实现 |
| --- | --- |
| 页面标题 | `信源溯源`，副标题“AI 答复引用的来源 Top10” |
| 前端字段 | `brand_visibility.citation_sources` |
| 原始来源 | `metric_query_insights.citation_sources` |
| 提示词 | 单问提示词 JSON 示例中的 `citation_sources:["百度百科","知乎"]` |
| 模型参考 | 只有答复正文，不包含浏览器抓到的真实 citations |
| 聚合 | 所有有效 insight 中来源名称逐项计数；`share=该来源次数/全部来源次数` |
| 去重 | 聚合层不去重；同一 insight 数组内的重复名称会重复计数 |
| 排序 | 次数降序，同次数按来源名字典序，取 Top10 |
| 展示 | 右侧百分比为真实 share 四舍五入；横条宽度为 `share / 最大share`，因此榜首始终满条 |

当前提示词没有定义“什么才算引用来源”、是否必须存在明确引用标记、站点名标准化规则或禁止推断来源的约束。

源码位置：

- `server/internal/domain/metric/insight.go` 的 `buildInsightPrompt`。
- `server/internal/domain/metric/aggregator.go` 的 `aggregateCitations`。
- `portal-web/src/views/metric/charts/CitationBars.vue`。

### 6.10 品牌属性词

| 项目 | 当前实现 |
| --- | --- |
| 页面标题 | `品牌属性词`，副标题“AI 如何描述本品牌” |
| 前端字段 | `brand_visibility.brand_attributes` |
| 原始来源 | `metric_query_insights.brand_attributes` |
| 提示词 | 单问 JSON 示例 `brand_attributes:["专业","本地化"]` |
| 聚合 | 属性文本 trim 后词频统计，次数降序、同次数字典序，取 Top12 |
| 权重 | `weight` 等于该属性出现次数 |
| 当前过滤事实 | 统一要求 `query.status=done` 且 insight 有效，但没有额外要求 `brand_mentioned=1`；只要 insight 有属性数组就计入 |

当前提示词没有规定属性词数量、长度、粒度、同义词归一或必须有原文证据。

源码位置：`server/internal/domain/metric/aggregator.go` 的 `aggregateAttributes`。

### 6.11 信源洞察

| 项目 | 当前实现 |
| --- | --- |
| 页面标题 | `信源洞察`，副标题“AI 联网搜索引用了哪些站点 · 指引内容投放方向” |
| 前端字段 | TaskDetail 顶层 `citation_intel` |
| 原始来源 | `metric_queries.citations` 的真实 `{title,link}` |
| AI 调用 | 任务详情页不调用 AI |
| 取数范围 | 当前 tenant + task 中 `status=done` 且 citations 非空的 query，按 query id 倒序，最多 5000 行；任务级不额外过滤测评轨道 |
| 域名聚合 | 特殊百度子站、微信公众号、知乎专栏等按完整 host；其它按注册域名 |
| 站点名称 | 已知域名映射为中文名，未知回落注册域名 |
| 域名占比 | `该域名链接计数 / 全部有效链接计数`，保留两位小数 |
| 自有占比 | 命中当前企业 `sites.custom_domain` 注册域名的链接数 / 总链接数 |
| 第三方占比 | `(总链接数 - 自有链接数) / 总链接数` |
| 榜单 | 次数降序，同次数域名字典序，最多 12 个域名 |
| 样本 | 每个域名去重保留前 3 条真实链接；标题为空时用链接 |
| 总结 | `deterministicCitationSummary` 固定模板，不调用 AI |
| 行动提示 | `buildCitationHints` 根据自媒体站点、百度百科、第三方媒体数量确定性生成 |
| 空数据 | 返回 `nil`，前端整卡隐藏 |

任务详情总结模板：

```text
本轮 AI 联网搜索共捕获 <total> 条引用来源,最常被引用的是<前三个站点名>,可据此判断在哪些渠道投放内容更易被 AI 引用。
```

当前真实信源采集路径：

- DOM：按平台规则 `citation_selectors` 查找引用卡片/答复区中的 `<a href>`，解开常见跳转包装参数并去重。
- 网络层：Python 浏览器引擎在 DOM 没抓到时，可按 `citation_api` 从平台对话流响应中解析来源；腾讯元宝当前通过 `/api/chat/` SSE 的 `searchGuid.docs` 取 URL 和标题。
- 单次询问结果保存到 `metric_queries.citations` 后，任务详情直接显示“参考来源”，任务级再聚合为“信源洞察”。

源码位置：

- `server/internal/domain/metric/prober/common.go`：DOM 信源抽取。
- `pybrowser/app/prober/rule_prober.py`：DOM/API 两级信源抽取。
- `server/internal/domain/metric/scheduler.go`：信源落库。
- `server/internal/domain/metric/citation_intel.go`：任务级聚合、总结和行动提示。

### 6.12 竞品格局

| 项目 | 当前实现 |
| --- | --- |
| 页面标题 | `竞品格局`，副标题“按提及次数排序” |
| 前端字段 | `report.competitors` |
| 原始来源 | `metric_query_insights.competitors_mentioned` |
| 提示词 | 单问 JSON 中返回竞品名称、情感、排名、首次字符位置和优势 |
| 聚合 | 按竞品名称精确字符串分组；累计提及次数、正面次数、负面次数和首次位置 |
| 声量占比 | `该竞品提及次数 / 所有竞品提及次数` |
| 平均位置 | 仅统计 `first_offset>0` 的整数平均 |
| 排序 | 提及次数降序，同次数按名称字典序 |
| 当前标准化事实 | 没有竞品别名合并、大小写归一或品牌实体去重 |

提示词没有在字段约束中进一步定义竞品识别、情感、`position_rank`、`first_offset` 和 `advantages` 的判定方法，只有 JSON 示例。

源码位置：`server/internal/domain/metric/aggregator.go` 的 `aggregateCompetitors`。

### 6.13 改进建议

| 项目 | 当前实现 |
| --- | --- |
| 页面标题 | `改进建议`，副标题“按优先级排序” |
| 前端字段 | `report.suggestions` |
| AI 负责部分 | 单问提示词产出 `content_gaps` 文本数组 |
| 代码负责部分 | 合并缺口词频、排序、生成标题/详情/优先级 |
| 排序 | 缺口出现次数降序，同次数按文本字典序，取 Top5 |
| 优先级 | 出现次数 `>=3` 为 high，否则 medium；当前不会生成 low |

固定生成格式：

```text
标题：补足内容: <缺口文本>
详情：有 <次数> 个询问的答复均缺失此类信息,建议在权威知识源(百度百科 / 知乎专栏 / 企业官网)补充相关内容并明确品牌主体。
```

当前提示词对 `content_gaps` 只有 JSON 示例，没有定义什么情况属于缺口、是否必须与提问相关、数量限制或跨答复同义归一规则。

源码位置：`server/internal/domain/metric/aggregator.go` 的 `aggregateSuggestions`。

### 6.14 GEO 价值与前景

| 项目 | 当前实现 |
| --- | --- |
| 页面标题 | `GEO 价值与前景`，副标题“完整分析报告” |
| 前端字段 | `report.summary_md` |
| 提示词 | 第 4 节独立长文提示词 |
| 参考项 | 品牌名/别名、任务名以及八类聚合结构化数据 |
| 输出 | 1500–3000 字 Markdown |
| 尝试 | 每次 60 秒，最多 2 次 |
| 失败兜底 | `buildFallbackSummary` 用真实聚合数字拼装确定性报告 |
| 安全处理 | 前端 `DOMPurify` 消毒；入库前替换内部模型/token/prompt 等技术词 |

可见度和口碑任务使用不同系统角色和章节要求。口碑任务明确禁止谈可见度/曝光率；可见度任务要求围绕可见度、阶段、竞品和行动建议展开。

源码位置：`server/internal/domain/metric/analyzer.go` 的 `buildSummaryPrompt` 和 `buildFallbackSummary`；前端 `MetricTaskDetailView.vue` 的 `renderedSummary`。

## 7. “询问记录与截图”分类参考

“询问记录与截图”展示任务下所有 query。它既包含平台原始执行结果，也包含按需加载的单问 insight。

### 7.1 顶部折叠项摘要

| 展示项 | 来源 | 提示词关系 |
| --- | --- | --- |
| AI 平台 | `query.platform_code` | 无 |
| 提问内容 | 根据 `query.question_id` 查 `metric_questions.question` | 提问本身由创建任务时的出题链路生成，不属于详情页分析提示词 |
| 品牌情感标签 | `insight.brand_sentiment` | 单问提示词 |
| 竞品数量 | `insight.competitors_mentioned.length` | 单问提示词 |
| 答非所问 | `insight.answer_completeness == off_topic` | 单问提示词 |
| 提到品牌兜底标签 | `query.mentioned_brand` | 浏览器答复文本机械匹配，不调用分析 AI |
| 验证码次数 | `query.captcha_passed_count` | 浏览器执行记录 |
| 状态与耗时 | query 状态、`duration_ms` | 无 |

### 7.2 AI 答复

- 标题：`AI 答复`。
- 来源：浏览器引擎从平台当前轮回答区域抽取并清洗后保存的 `metric_queries.response_text`。
- 它是单问分析提示词最主要的参考内容。
- 页面展示完整入库文本；送分析 AI 时按 4000 字节预算截断。

### 7.3 AI 对话分享链接 / 截图

- `query.share_url` 有值时展示分享链接，可弹窗或新标签打开。
- 无分享链接但 `query.screenshot_path` 有值时展示截图。
- 二者都不传入单问分析提示词，也不参与任何报告分类计算。

### 7.4 参考来源

- 标题格式：`参考来源 · N 条`。
- 来源：`query.citations`，即浏览器从平台联网搜索引用区抓到的真实 `{title,link}`。
- 页面直接渲染可点击标题和 URL host。
- 不经过单问分析 AI；与下面“AI 引用源”的来源名称数组相互独立。

### 7.5 本次询问的分析

展开已完成 query 时懒加载 `GET /tasks/{taskID}/queries/{queryID}/insight`。点击“重新分析”调用同一套单问提示词覆盖当前 insight。

| 子分类 | 字段 | 参考项/算法 |
| --- | --- | --- |
| 完整性 | `answer_completeness` | 单问提示词 full/partial/off_topic；非法回落 partial |
| 决策阶段 | `answer_stage` | 单问提示词 evaluation/questioning/decision；非法回落空 |
| 品牌情感 | `brand_sentiment` | 仅品牌提及时显示 |
| 推荐力度 | `recommendation_strength` | 仅品牌提及时显示 |
| 品牌排名 | `brand_position_rank` | 品牌提及且排名大于 0 时显示 |
| 维度命中 | `dimension_hits` | 单问提示词的十维评分、score 和 evidence |
| 品牌画像 | `brand_attributes` | 单问提示词输出的属性词 |
| 提及竞品 | `competitors_mentioned` | 名称、情感、排名和优势 |
| AI 引用源 | `citation_sources` | 分析 AI 从答复正文抽取的来源名称，不是 `query.citations` |
| 信息缺口 | `content_gaps` | 单问提示词输出，任务级“改进建议”的原始参考 |
| 关键原文片段 | `evidence_quotes` | 单问提示词从答复正文抽取 |

### 7.6 调试时间线

仅 `task.debug_enabled=1` 时显示。数据来自 Ask worker 在输入、发送、等待、分享、完成或错误等节点写入的快照，包括阶段、时间、URL、备注和截图。它不调用分析 AI，也不参与报告聚合。

## 8. 状态类页面分支

以下分类属于任务生命周期展示，不涉及报告提示词：

| 状态/标题 | 当前行为 |
| --- | --- |
| 任务进行中 | 展示进度、当前阶段、总询问数、完成数、失败数和平台数 |
| 任务尚未开始 | 展示提问词，允许继续编辑或开始测评 |
| 任务失败 | 展示 `task.error` |
| 任务已取消 | 展示取消原因 |

## 9. 当前实现事实索引

以下内容是现状记录，不代表修改建议：

1. 大多数报告分类共用一套单问分析提示词，并非逐分类调用 AI。
2. `brand_sentiment`、`recommendation_strength`、`answer_stage` 有枚举约束，但没有详细分档定义。
3. `citation_sources`、`content_gaps`、`brand_attributes`、竞品明细主要依赖 JSON 示例，没有独立字段判定规则。
4. 信源溯源只参考答复正文，没有参考浏览器抓到的真实引用链接。
5. 信源洞察完全来自真实链接，并在任务详情中确定性计算比例、总结和行动提示。
6. 长文提示词不包含综合分、真实信源、信源名称、竞争名次分布或企业知识库。
7. `Analyzer.ragContext` 当前无调用方。
8. 单问提示词前段允许省略未覆盖维度，末尾字段约束又要求十维逐一打分；后端按实际返回内容聚合并补齐空维度。
9. 可见度在无有效 insight 时可以机械兜底；口碑情感、推荐、竞品、属性和缺口没有机械兜底。
10. 结构化分类的比例和综合分均由代码计算，不由提示词直接输出。
11. 任务报告、租户级大屏和信源洞察均只将 `status=done` 的成功监测计入统计；失败记录仍在询问记录中展示。
12. 固定十维只用于雷达图，不参与综合可见度评分。

## 10. 源码导航

| 子系统 | 文件与关键符号 |
| --- | --- |
| 页面分类与字段映射 | `portal-web/src/views/metric/MetricTaskDetailView.vue` |
| 前端报告类型 | `portal-web/src/api/metric.ts`：`MetricReport`、`BrandVisibilityWrap`、`AICitationIntel`、`QueryInsight` |
| 单问提示词 | `server/internal/domain/metric/insight.go`：`buildInsightPrompt`、`InsightBuilder.callLLM` |
| 固定十维 | `server/internal/domain/metric/models.go`：`DefaultDimensions` |
| 数学聚合 | `server/internal/domain/metric/aggregator.go`：`aggregateInsights` 及各 `aggregate*` 函数 |
| 综合评分 | `server/internal/domain/metric/score.go`：`computeVisibilityScore` |
| 口碑评分与长文 | `server/internal/domain/metric/analyzer.go`：`computeReputationScore`、`buildSummaryPrompt`、`buildFallbackSummary` |
| 真实信源采集 | `server/internal/domain/metric/prober/common.go`、`pybrowser/app/prober/rule_prober.py` |
| 真实信源聚合 | `server/internal/domain/metric/citation_intel.go`：`aggregateCitationIntel`、`buildTaskCitationIntel` |
| 调度与落库 | `server/internal/domain/metric/scheduler.go`、`server/internal/domain/metric/repository.go` |
