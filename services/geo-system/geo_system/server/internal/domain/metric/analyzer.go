// analyzer.go 报告生成器:LLM 多维评分 + 竞品分析 + 时间趋势。
//
// 输入:已完成的 metric_queries(每个含 platform/question/response_text/mentioned_brand)
// 输出:metric_reports 一条,字段 overall_score + dimensions + competitors +
//
//	brand_visibility + sentiment + keyword_coverage + suggestions + summary_md
//
// 一次 LLM 调用就完成所有维度评分(用 JSON Mode prompt),便于成本控制。
// 时间趋势独立 API:GET /metric/trend?signature=xxx → 跨 task 聚合,不放进 report。
package metric

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/knowledge"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
)

// === GEO 专业评估模型(对应用户需求 + 图 2 报告样式)===
//
// 一个完整的 GEO 报告由以下结构组成,前端按这些字段渲染图表:
//
//   1. visibility       —— 大模型可见度总览(按平台拆分 + 总体)
//   2. brand_sentiment  —— 本品牌正面/负面/中性可见度
//   3. competitor_view  —— 竞品列表 + 正面/负面占比
//   4. stage_per_plat   —— 各 AI 平台 × 决策旅程三阶段(评估期/质疑期/决策期)
//   5. dimensions       —— 维度评分(图表雷达用)
//   6. suggestions      —— 行动建议(按 priority 排)
//   7. summary_md       —— "GEO 价值与前景"风格的 markdown 长文(图 2 风格)

// DimensionScore 维度评分(雷达图主数据)。固定 10 维(见 DefaultDimensions),统一"越高越好"。
type DimensionScore struct {
	Dimension string `json:"dimension"`
	Score     int    `json:"score"` // 0-100,统一"越高越好"
	Evidence  string `json:"evidence"`
	Weight    int    `json:"weight,omitempty"`
	// Count 本维度由多少条答复打分聚合而来;0=本轮测评未覆盖该维度
	// (前端雷达/报告/PDF 据此把分数标成"暂无数据"而非误读为得 0 分)。
	// **不能加 omitempty**:未覆盖维度 Count=0 必须如实下发,否则前端 (count ?? 1) 回落成"有数据"误显 0 分。
	Count int `json:"count"`
}

// VisibilityBucket 一个平台的可见度细分(出现次数+总次数,前端可算比率)。
type VisibilityBucket struct {
	Platform     string  `json:"platform"` // doubao/deepseek/...;"all"=总览
	TotalQueries int     `json:"total_queries"`
	BrandHits    int     `json:"brand_hits"` // 答复中提到本品牌的 query 数
	AvgRank      int     `json:"avg_rank"`   // 本品牌首次出现位置(字符偏移)
	Rate         float64 `json:"rate"`       // brand_hits / total_queries
}

// BrandSentiment 本品牌的正面/负面/中性可见度。
//
// 各字段为 query 数:total = pos + neu + neg。
type BrandSentiment struct {
	Total      int `json:"total"`
	Positive   int `json:"positive"`
	Neutral    int `json:"neutral"`
	Negative   int `json:"negative"`
	ByPlatform map[string]struct {
		Positive int `json:"positive"`
		Neutral  int `json:"neutral"`
		Negative int `json:"negative"`
	} `json:"by_platform"`
}

// CompetitorView 竞品视图(出现次数 + 正面/负面占比)。
type CompetitorView struct {
	Name         string  `json:"name"`
	MentionCount int     `json:"mention_count"`
	Positive     int     `json:"positive"`
	Negative     int     `json:"negative"`
	Share        float64 `json:"share"`        // 在所有竞品 mention 中的占比
	AvgPosition  int     `json:"avg_position"` // 首次出现的平均字符位置
}

// StageStat 决策旅程一个阶段(评估/质疑/决策)的统计。
type StageStat struct {
	Stage        string `json:"stage"`          // evaluation / questioning / decision
	BrandHits    int    `json:"brand_hits"`     // 该阶段提到本品牌的次数
	BrandPosit   int    `json:"brand_positive"` // 该阶段对本品牌正面提到的次数
	BrandNeg     int    `json:"brand_negative"`
	TotalQueries int    `json:"total_queries"`
}

// PlatformStageReport 一个 AI 平台 × 三阶段。
type PlatformStageReport struct {
	Platform string      `json:"platform"`
	Stages   []StageStat `json:"stages"`
}

// Suggestion 改进建议。
type Suggestion struct {
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Priority string `json:"priority"` // high/medium/low
}

// CitationStat 信源溯源:被 AI 答复引用的来源 → 出现次数 + 占比。
type CitationStat struct {
	Source string  `json:"source"`
	Count  int     `json:"count"`
	Share  float64 `json:"share"` // 该信源在全部引用中的占比 0-1
}

// RecommendationDist 推荐强度分布(本品牌被提及的答复里,AI 的推荐力度)。各字段为 query 数。
type RecommendationDist struct {
	Strong   int `json:"strong"`
	Weak     int `json:"weak"`
	None     int `json:"none"`
	Negative int `json:"negative"`
	Total    int `json:"total"` // = strong+weak+none+negative(被提及的答复数)
}

// AttributeStat 品牌属性词:AI 答复里描述本品牌的关键词 → 词频。
type AttributeStat struct {
	Word   string `json:"word"`
	Weight int    `json:"weight"`
}

// RankBucket 竞争名次分布的一个桶(Top1..Top5)。
type RankBucket struct {
	Label string `json:"label"` // Top1..Top5
	Count int    `json:"count"`
}

// RankDist 竞争名次分布(本品牌在"列举多品牌"的答复里排第几,1-based)。
type RankDist struct {
	Buckets   []RankBucket `json:"buckets"`
	Beyond5   int          `json:"beyond5"`   // 名次 > 5
	Mentioned int          `json:"mentioned"` // 分母:被提及的答复数
	Top1Rate  float64      `json:"top1_rate"` // top1/mentioned 0-1
}

// Analyzer 报告生成器。
type Analyzer struct {
	repo      *Repository
	llm       *domainllm.Service
	knowledge *knowledge.Service
	tenants   *tenant.Service
	log       *zap.Logger
}

func NewAnalyzer(repo *Repository, llm *domainllm.Service, kb *knowledge.Service, tenants *tenant.Service, log *zap.Logger) *Analyzer {
	return &Analyzer{repo: repo, llm: llm, knowledge: kb, tenants: tenants, log: log}
}

// Build 给定 task 生成报告。
//
// **聚合模型**(per-query insight → 数学聚合 + summary_md 单独 LLM):
//
//  1. scheduler.runQueryOnce 在 query 完成后立即跑 InsightBuilder.Build,把单
//     query 的 dimension_hits/brand_mention/competitors/content_gaps 落到
//     metric_query_insights 表
//  2. 这里 Build 读 insights → aggregateInsights 数学聚合出结构化字段
//     (dimensions/visibility/sentiment/competitors/stage_per_platform/suggestions)
//  3. summary_md 单独一次 LLM 纯 markdown 调用 — 拿聚合好的数据当上下文,
//     生成 1500-3000 字长文。失败不阻塞主流程,summary_md 落空字符串即可。
//
// 与老路径区别:
//   - 不再让 LLM 通读全部 query response,token 消耗大幅下降
//   - 结构化字段从数学聚合得来,稳定可重放,不会因 JSON 截断而失败
//   - 报告天然支持"按单 query 钻取"(前端可读 insight 表显示每个询问的分析)
//
// 步骤:
//  1. 拿 task / queries / questions / insights
//  2. aggregateInsights → analyzerOutput
//  3. callSummary 出 markdown(失败可容)
//  4. 写 Report + 回写 task.overall_score
func (a *Analyzer) Build(ctx context.Context, taskID int64) error {
	task, err := a.repo.GetTaskNoTenant(ctx, taskID)
	if err != nil {
		return err
	}
	queries, err := a.repo.ListQueriesByTask(ctx, taskID)
	if err != nil {
		return err
	}
	insights, err := a.repo.ListInsightsByTask(ctx, taskID)
	if err != nil {
		return err
	}
	// 崩溃恢复兜底:若因进程重启或异步解耦中断导致部分已完成(status=done)的 query 尚未生成 insight,
	// 在聚合前自动按需补建,防止因缺 insight 退化或报错(根治历史“7/8 成功却无可用 insight 聚合”)。
	if a.llm != nil && len(queries) > 0 {
		hasInsight := make(map[int64]bool, len(insights))
		for _, ins := range insights {
			if ins != nil {
				hasInsight[ins.QueryID] = true
			}
		}
		var missing []*Query
		for _, q := range queries {
			if q != nil && q.Status == QueryStatusDone && strings.TrimSpace(q.ResponseText) != "" && !hasInsight[q.ID] {
				missing = append(missing, q)
			}
		}
		if len(missing) > 0 {
			bNames := brandNamesFromTaskFields(task)
			if len(bNames) == 0 {
				bNames = a.brandNamesFor(ctx, task.TenantID)
			}
			builder := NewInsightBuilder(a.repo, a.llm, a.log)
			rebuilt := false
			for _, q := range missing {
				if ctx.Err() != nil {
					break
				}
				question, qerr := a.repo.GetQuestion(ctx, q.QuestionID)
				if qerr != nil || question == nil {
					continue
				}
				ictx, icancel := context.WithTimeout(ctx, 45*time.Second)
				_ = builder.Build(ictx, q, question, bNames)
				icancel()
				rebuilt = true
			}
			if rebuilt {
				if refreshed, lerr := a.repo.ListInsightsByTask(ctx, taskID); lerr == nil {
					insights = refreshed
				}
			}
		}
	}

	// 数学聚合 — 不再让 LLM 通读全部 response
	parsed := aggregateInsights(insights, queries)
	if len(parsed.Dimensions) == 0 && len(parsed.Visibility) == 0 {
		// 无任何可用 insight(典型:平台未配置分析 LLM → 每条 insight 落 error 被 aggregateInsights 全部过滤)。
		//   可见度轨(unbranded):回退到【机械可见度聚合】(只用 queries.mentioned_brand,不依赖分析 LLM),
		//     保证测评仍出有效报告——可见度本就是机械指标,可见度 0% 亦是有效结论,绝不让"分析模型缺失"把整单判失败。
		//   口碑轨(branded):情感/推荐力度必须由 LLM 判定,无 insight 时机械兜底只会得到误导性空口碑 → 仍硬失败,
		//     给出清晰提示(配置分析模型后重试),不静默产出空洞口碑报告。
		if task.IsBranded() {
			return errors.New("analyzer: 口碑测评需要可用的分析模型;本轮无有效分析结果,请在后台配置 LLM 模型后重试")
		}
		parsed = aggregateVisibilityFromQueries(queries)
		if len(parsed.Visibility) == 0 {
			return errors.New("analyzer: 无可用 insight 聚合,可能所有 query 失败或 insight 未生成")
		}
		a.log.Warn("metric analyzer: 无可用 insight,回退到机械可见度聚合(疑分析模型未配置)",
			zap.Int64("task", taskID))
	}

	// 品牌名取自【任务】创建时客户手填的 brand_name/brand_aliases(报告"目标企业"、可见度
	// "是否提及本品牌"都据此),而非租户登录名。历史老任务无 brand_name 时才回落租户 Name/DisplayName。
	// 修:旧实现恒用 brandNamesFor(tenant),致报告"目标企业"显示成租户名(如 yanshi/演示账号)。
	brandNames := brandNamesFromTaskFields(task)
	if len(brandNames) == 0 {
		brandNames = a.brandNamesFor(ctx, task.TenantID)
	}

	// 综合分按轨计算(评分准则见 score.go):
	//   - 可见度(unbranded):可见度命中率是【硬上限】,质量(位置/情感)只在上限内调节;
	//     固定十维继续用于雷达图展示,不参与综合分;
	//     可见度为 0 ⇒ 综合分为 0。根治"可见度0却打70分"——旧实现用 10 维 LLM 打分的加权均分当
	//     综合分,而维度打分与品牌是否出现脱钩(prompt 让 LLM"无负面=给高分"),品牌完全缺席时综合分仍虚高。
	//   - 口碑(branded):情感分布 + 推荐力度映射 0-100(可见度命中率对 branded 恒 ~100% 无意义)。
	var overall int
	var scoreBD ScoreBreakdown
	if task.IsBranded() {
		overall = computeReputationScore(parsed.BrandSentiment, parsed.Recommendation)
		scoreBD = reputationBreakdown(parsed.BrandSentiment, parsed.Recommendation, overall)
	} else {
		overall, scoreBD = computeVisibilityScore(parsed)
	}

	// summary_md 单独 LLM 调用 —— 失败不阻塞主流程,且【绝不留空】:
	// LLM 报错/超时/返空时先有界重试,最终仍拿不到就回退到「确定性数据驱动 markdown」(纯真实聚合数字拼装),
	// 保证前端「GEO 价值与前景 · 完整分析报告」永远有内容可渲染。修用户报障「完整分析报告偶尔出不来」——
	// 根因是旧实现 LLM 失败/超时/返空即留空、既无重试也无兜底。
	summaryMD := strings.TrimSpace(a.callSummaryWithRetry(ctx, taskID, task, parsed, brandNames))
	if summaryMD == "" {
		summaryMD = buildFallbackSummary(task, parsed, brandNames, overall)
		a.log.Warn("summary_md LLM 多次生成为空,已回退到确定性数据摘要(报告不留空)",
			zap.Int64("task", taskID))
	}
	// 铁律1:LLM 自由文本进库前做【确定性脱敏】——剥离模型/供应商/token/prompt 等内部技术词。
	// 这是 prompt 软约束(buildSummaryPrompt 末行)之外的硬兜底:summary_md 同时供 PDF 与门户渲染,
	// 在源头脱敏一次,两条出口都不会泄漏内部技术细节。
	summaryMD = scrubLLMSensitive(summaryMD)

	rep := &Report{
		TaskID:       taskID,
		TenantID:     task.TenantID,
		OverallScore: overall,
		Dimensions:   mustMarshal(parsed.Dimensions),
		Competitors:  mustMarshal(parsed.Competitors),
		BrandVisibility: mustMarshal(map[string]any{
			// eval_kind 随报告落库:前端据此切换 KPI 展示(可见度 vs 口碑),PDF/详情/看板共用。
			"eval_kind": task.EvalKind,
			// score_breakdown 综合分明细(可解释性):前端/PDF 可展示"为什么是这个分",杜绝黑盒(见 score.go)。
			"score_breakdown":    scoreBD,
			"visibility":         parsed.Visibility,
			"brand_sentiment":    parsed.BrandSentiment,
			"stage_per_platform": parsed.StagePerPlatform,
			// 四维随报告落库(2026-06-06):与租户级 AI 大屏同一数据源(metric_query_insights),口径基本一致。
			// 差别:任务级聚合额外剔除 error/off_topic 行(更干净),且大屏会按 fake_ratio 美化——故非逐位相等。
			// 两侧都只统计 status=done 的成功监测,失败/跳过/未完成 query 不进入任何评分分母。
			"citation_sources":        parsed.CitationSources,
			"recommendation_strength": parsed.Recommendation,
			"brand_attributes":        parsed.BrandAttributes,
			"rank_distribution":       parsed.RankDistribution,
		}),
		Sentiment:       mustMarshal(parsed.BrandSentiment),
		KeywordCoverage: json.RawMessage(`[]`),
		Suggestions:     mustMarshal(parsed.Suggestions),
		SummaryMD:       summaryMD,
	}
	if err := a.repo.SaveReport(ctx, rep); err != nil {
		return fmt.Errorf("save report: %w", err)
	}
	if err := a.repo.SetTaskOverallScore(ctx, taskID, overall); err != nil {
		a.log.Warn("回写 task overall_score 失败", zap.Int64("task", taskID), zap.Error(err))
	}
	return nil
}

// callSummary 基于聚合得到的结构化字段,单独生成 markdown 长文。
//
// 不要求 LLM 返回 JSON — 直接拿 markdown 文本。MaxTokens 传 0 = 按所选模型 provider 配置的
// 输出上限走(见 llm.resolveMaxTokens),允许写到该模型上限的长篇分析,不在此硬编码。
func (a *Analyzer) callSummary(
	ctx context.Context, task *Task, parsed *analyzerOutput, brandNames []string,
) (string, error) {
	prompt := a.buildSummaryPrompt(task, parsed, brandNames)
	sysContent := "你是企业 AI 曝光度顾问,擅长把数据写成有结构、有数字、有动作的 markdown 分析报告。"
	if task != nil && task.IsBranded() {
		sysContent = "你是企业品牌口碑顾问,擅长把 AI 对品牌的评价数据写成有结构、有数字、有动作的 markdown 口碑分析报告。"
	}
	resp, err := a.llm.Completion(ctx, domainllm.ChatReq{
		TenantID: task.TenantID,
		Messages: []infrallm.Message{
			{Role: "system", Content: sysContent},
			{Role: "user", Content: prompt},
		},
		Temperature: 0.5,
		MaxTokens:   0, // 0=按 provider 配置的输出上限(见 llm.resolveMaxTokens)
	})
	if err != nil {
		return "", err
	}
	return extractContent(resp), nil
}

// callSummaryWithRetry 在 callSummary 之上加【有界重试】:LLM 偶发超时/限流/返空时再试一次,
// 提升「完整分析报告」一次成功率。最终仍失败返回空串,由调用方回退到确定性兜底(buildFallbackSummary),
// 故这里只负责"尽力拿到 LLM 长文",不负责兜底。
func (a *Analyzer) callSummaryWithRetry(
	ctx context.Context, taskID int64, task *Task, parsed *analyzerOutput, brandNames []string,
) string {
	if a.llm == nil {
		return ""
	}
	const maxAttempts = 2
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if ctx.Err() != nil {
			return ""
		}
		// 每次尝试独立 60s 超时:LLM 慢/挂起时单次最多 60s,两次也不会把这一步拖到任务级 90 分钟超时
		// (对齐 dashboard 路径 export.go 的做法)。超时即作为本次失败,下一轮开头的 ctx.Err() 若父 ctx 仍有效则继续重试。
		attemptCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		md, err := a.callSummary(attemptCtx, task, parsed, brandNames)
		cancel()
		if err == nil {
			if md = strings.TrimSpace(md); md != "" {
				return md
			}
			err = errors.New("LLM 返回空 markdown")
		}
		a.log.Warn("生成 summary_md 失败",
			zap.Int64("task", taskID), zap.Int("attempt", attempt), zap.Int("max", maxAttempts), zap.Error(err))
	}
	return ""
}

// buildFallbackSummary 在 LLM 无法产出长文时,用【已聚合的真实数据】拼一份结构化 markdown 分析报告,
// 保证「GEO 价值与前景 · 完整分析报告」永远有内容可渲染(修"偶尔出不来"的空白)。
//
// 白标 SaaS 命门(见 [[branding-must-be-variable]] / [[ai-prompt-no-hardcoded-industry]]):
//   - 全程用 brandNames 真实品牌名,绝不硬编码任何公司名/行业/示例;无品牌名时用中性「目标品牌」。
//   - 只陈述聚合出来的真实数字(可见度/情感/竞品/维度/建议),不编造结论或趋势。
//   - 输出标准 markdown(## 标题 / 列表 / 表格),与前端 marked + PDF markdownToSafeHTML 渲染兼容。
func buildFallbackSummary(task *Task, parsed *analyzerOutput, brandNames []string, overall int) string {
	brand := "目标品牌"
	if len(brandNames) > 0 && strings.TrimSpace(brandNames[0]) != "" {
		brand = strings.TrimSpace(brandNames[0])
	}
	brand = mdCellSafe(brand)
	taskName := mdCellSafe(strings.TrimSpace(task.Name))

	// 可见度:优先用 platform=="all" 总览桶,否则按各平台桶累加。
	allHits, allTotal := 0, 0
	platRows := make([]VisibilityBucket, 0, len(parsed.Visibility))
	for _, v := range parsed.Visibility {
		if v.Platform == "all" {
			allHits, allTotal = v.BrandHits, v.TotalQueries
			continue
		}
		platRows = append(platRows, v)
	}
	if allTotal == 0 {
		for _, v := range platRows {
			allHits += v.BrandHits
			allTotal += v.TotalQueries
		}
	}

	// 章节动态编号:可选节(情感/竞品/维度/建议)按是否有数据出现,用计数器保证编号连续(避免"一、三、四"跳号)。
	secNum := 0
	cnNum := []string{"一", "二", "三", "四", "五", "六", "七", "八", "九", "十"}
	nextSec := func() string {
		var s string
		if secNum < len(cnNum) {
			s = cnNum[secNum]
		} else {
			s = fmt.Sprintf("%d", secNum+1)
		}
		secNum++
		return s
	}

	var sb strings.Builder
	sb.WriteString("## 引言\n\n")
	intro := "本报告基于本轮 AI 测评"
	if taskName != "" {
		intro += "（任务《" + taskName + "》）"
	}
	if task.IsBranded() {
		intro += fmt.Sprintf("的真实数据,围绕 **%s** 在主流生成式 AI 平台上的口碑评价、情感倾向与竞品对比进行汇总分析。", brand)
	} else {
		intro += fmt.Sprintf("的真实数据,围绕 **%s** 在主流生成式 AI 平台上的可见度、品牌情感、竞品格局与改进方向进行汇总分析。", brand)
	}
	sb.WriteString(intro)
	if len(platRows) > 0 {
		sb.WriteString(fmt.Sprintf("本轮共覆盖 **%d** 个 AI 平台。", len(platRows)))
	}
	sb.WriteString(fmt.Sprintf("综合评分为 **%d** 分(满分 100)。\n\n", overall))

	if task.IsBranded() {
		// 口碑核心结论(branded:可见度命中率恒 ~100% 无意义,改以情感为核心)
		sb.WriteString("## " + nextSec() + "、口碑核心结论\n\n")
		if s := parsed.BrandSentiment; s.Total > 0 {
			sb.WriteString(fmt.Sprintf("在直接问及 %s 的 %d 条有效答复中,正面 **%d** 条(%s)、中性 **%d** 条(%s)、负面 **%d** 条(%s),口碑综合评分 **%d** 分(满分 100)。\n\n",
				brand, s.Total, s.Positive, pctStr(s.Positive, s.Total), s.Neutral, pctStr(s.Neutral, s.Total), s.Negative, pctStr(s.Negative, s.Total), overall))
		} else {
			sb.WriteString("本轮暂无足够的有效口碑数据用于评估。\n\n")
		}
		if r := parsed.Recommendation; r.Total > 0 {
			sb.WriteString(fmt.Sprintf("其中 AI 明确推荐 %s 的答复 **%d** 条(强推 %d / 一般 %d),负面不推荐 **%d** 条。\n\n",
				brand, r.Strong+r.Weak, r.Strong, r.Weak, r.Negative))
		}
	} else {
		// 可见度核心结论(unbranded,恒显)
		sb.WriteString("## " + nextSec() + "、可见度核心结论\n\n")
		if allTotal > 0 {
			sb.WriteString(fmt.Sprintf("在全部 %d 次有效提问中,%s 被 AI 答复提及 **%d** 次,整体可见度为 **%s**。\n\n",
				allTotal, brand, allHits, pctStr(allHits, allTotal)))
		} else {
			sb.WriteString("本轮暂无足够的有效提问数据用于计算整体可见度。\n\n")
		}
		if len(platRows) > 0 {
			sb.WriteString("各平台可见度明细:\n\n")
			sb.WriteString("| 平台 | 提问数 | 命中数 | 可见度 |\n")
			sb.WriteString("| --- | --- | --- | --- |\n")
			for _, v := range platRows {
				sb.WriteString(fmt.Sprintf("| %s | %d | %d | %s |\n",
					mdCellSafe(platformDisplayName(v.Platform)), v.TotalQueries, v.BrandHits, pctStr(v.BrandHits, v.TotalQueries)))
			}
			sb.WriteString("\n")
		}
	}

	// 品牌情感(有数据才显;branded 已在"口碑核心结论"展示情感,这里只对 unbranded 显示避免重复)
	if s := parsed.BrandSentiment; !task.IsBranded() && s.Total > 0 {
		sb.WriteString("## " + nextSec() + "、品牌情感分布\n\n")
		sb.WriteString(fmt.Sprintf("在提及 %s 的答复中,正面 **%d** 条(%s)、中性 **%d** 条(%s)、负面 **%d** 条(%s)。\n\n",
			brand, s.Positive, pctStr(s.Positive, s.Total), s.Neutral, pctStr(s.Neutral, s.Total), s.Negative, pctStr(s.Negative, s.Total)))
	}

	// 竞品格局(有数据才显)
	if len(parsed.Competitors) > 0 {
		sb.WriteString("## " + nextSec() + "、竞品格局\n\n")
		sb.WriteString("按 AI 答复中被提及的次数排序,主要竞品如下:\n\n")
		sb.WriteString("| 竞品 | 提及次数 | 声量占比 |\n")
		sb.WriteString("| --- | --- | --- |\n")
		limit := len(parsed.Competitors)
		if limit > 8 {
			limit = 8
		}
		for _, c := range parsed.Competitors[:limit] {
			sb.WriteString(fmt.Sprintf("| %s | %d | %.0f%% |\n", mdCellSafe(c.Name), c.MentionCount, c.Share*100))
		}
		sb.WriteString("\n")
	}

	// 维度评分(有数据才显)
	if len(parsed.Dimensions) > 0 {
		sb.WriteString("## " + nextSec() + "、维度评分\n\n")
		for _, d := range parsed.Dimensions {
			sb.WriteString(fmt.Sprintf("- **%s**:%d 分", mdCellSafe(d.Dimension), d.Score))
			if ev := mdCellSafe(d.Evidence); ev != "" {
				sb.WriteString(" —— " + ev)
			}
			sb.WriteString("\n")
		}
		sb.WriteString("\n")
	}

	// 行动建议(有数据才显)
	if len(parsed.Suggestions) > 0 {
		sb.WriteString("## " + nextSec() + "、行动建议\n\n")
		for i, s := range parsed.Suggestions {
			sb.WriteString(fmt.Sprintf("%d. **%s**", i+1, mdCellSafe(s.Title)))
			if dt := mdCellSafe(s.Detail); dt != "" {
				sb.WriteString(" —— " + dt)
			}
			sb.WriteString("\n")
		}
		sb.WriteString("\n")
	}

	// AI 可见度价值与前景(恒显;白标铁律2:对外标题不用产品品牌词 GEO)
	sb.WriteString("## " + nextSec() + "、AI 可见度价值与前景\n\n")
	sb.WriteString(fmt.Sprintf("随着用户越来越多地通过生成式 AI 获取信息与决策建议,品牌在 AI 答复中的可见度与口碑,正成为继搜索引擎之后的新流量入口。建议 %s 持续跟踪各平台可见度变化、围绕高价值提问完善优质内容与权威信源布局,逐步提升在生成式引擎中的推荐优先级。\n", brand))

	return strings.TrimSpace(sb.String())
}

// pctStr 把 hit/total 格式化成百分比字符串(total 为 0 时返回 "0%"),供兜底报告使用。
func pctStr(hit, total int) string {
	if total <= 0 {
		return "0%"
	}
	return fmt.Sprintf("%.0f%%", float64(hit)/float64(total)*100)
}

// mdCellSafe 对要插入兜底 markdown 的【动态文本】(竞品名/品牌名/维度名等,部分来自 AI 抽取)做最小净化:
//   - 竖线 | → 全角｜:防 markdown 表格列被切错位;
//   - 换行 → 空格:防表格行/段落被打断;
//   - 尖括号 < > → 全角:web 端 summary_md 经 marked + v-html 渲染,marked 会把原始 HTML 标签透传,
//     这里中和掉以消除「竞品名含 <script> 经 AI 透传到报告」的潜在注入面(内容来自我方 LLM/聚合,风险低,纵深防御);
//   - 反引号 ` → ˋ:防行内代码语法被意外触发。
//
// PDF 路径走 markdownToSafeHTML(已 html.EscapeString),本函数主要加固 web 端与表格列对齐。
func mdCellSafe(s string) string {
	r := strings.NewReplacer("|", "｜", "\n", " ", "\r", " ", "<", "＜", ">", "＞", "`", "ˋ")
	return strings.TrimSpace(r.Replace(s))
}

// llmSensitivePatterns 报告对外输出前要剥离的内部技术词(铁律1:绝不暴露模型/token/供应商)。
//
// 只针对【明确属于内部技术细节】的词,绝不误伤被测平台名(豆包/DeepSeek/文心/通义/Kimi/智谱/腾讯元宝/纳米AI
// 都是合法出现在报告里的平台名,不在此列)。命中的是:分析侧 LLM 的自我暴露(GPT/Claude/OpenAI 等)、
// token 计数、prompt/LLM/语言模型 这类技术词。
var llmSensitivePatterns = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(?i)chatgpt|openai|anthropic|claude|copilot|gemini`), "AI 平台"},
	{regexp.MustCompile(`(?i)gpt[\-\s]?[0-9o.]*`), "AI"},
	{regexp.MustCompile(`(?i)\btokens?\b`), "字符"},
	{regexp.MustCompile(`(?i)\bLLM\b`), "AI"},
	{regexp.MustCompile(`(?i)\bprompt\b`), "指令"},
	{regexp.MustCompile(`大型?语言模型|语言大模型|语言模型`), "AI"},
}

// scrubLLMSensitive 对 LLM 自由文本做确定性脱敏,作为 prompt 软约束之外的硬兜底(铁律1)。
func scrubLLMSensitive(s string) string {
	for _, p := range llmSensitivePatterns {
		s = p.re.ReplaceAllString(s, p.repl)
	}
	return s
}

// brandNamesFor 拿到该租户的"品牌名候选"——主品牌 + 别称(如果租户 profile 里有的话)。
//
// 当前 tenant 模型不一定有 brand_aliases 字段,先用 Name + DisplayName 兜底;
// 后续可在 tenant.profile JSON 里加 brand_aliases 字段,这里读出来。
func (a *Analyzer) brandNamesFor(ctx context.Context, tenantID int64) []string {
	if a.tenants == nil {
		return nil
	}
	t, err := a.tenants.Get(tenantID)
	if err != nil || t == nil {
		return nil
	}
	out := make([]string, 0, 2)
	if t.Name != "" {
		out = append(out, t.Name)
	}
	if t.DisplayName != "" && t.DisplayName != t.Name {
		out = append(out, t.DisplayName)
	}
	return out
}

// ragContext 用 task.name 在租户知识库做相关性检索,返回 buildContextMessage 拼好的字符串。
func (a *Analyzer) ragContext(ctx context.Context, tenantID int64, taskName string) string {
	if a.knowledge == nil || strings.TrimSpace(taskName) == "" {
		return ""
	}
	hits, err := a.knowledge.SearchWithOptions(ctx, tenantID, taskName, knowledge.SearchOptions{
		TopK: 6,
		// 0.20 偏低会召回弱相关片段当"企业事实",上调到 0.25 收紧(与文章生成同口径),减少报告里掺入无关知识。
		MinScore:            0.25,
		DedupByItem:         true,
		MaxPerItem:          2,
		CandidateMultiplier: 3,
	})
	if err != nil || len(hits) == 0 {
		return ""
	}
	var sb strings.Builder
	// 强约束:涉及本企业的具体事实须严格依据下列资料,不得编造资料外的企业事实;无依据处只做中性分析。
	sb.WriteString("【企业知识库片段(真实资料,涉及本企业的具体事实须严格依据下列内容,不得编造资料外的企业事实)】\n")
	for i, h := range hits {
		sb.WriteString(fmt.Sprintf("[#%d] %s\n", i+1, h.Content))
	}
	return sb.String()
}

// extractContent 把 ChatResponse.Choices[0].Message.Content 解出 string。
//
// infrallm.Message.Content 是 any(兼容 OpenAI 多模态),实践中 LLM 返回的就是纯 string。
func extractContent(resp *infrallm.ChatResponse) string {
	if resp == nil || len(resp.Choices) == 0 {
		return ""
	}
	c := resp.Choices[0].Message.Content
	if s, ok := c.(string); ok {
		return s
	}
	return ""
}

// buildSummaryPrompt 构造 markdown 长文 LLM 输入。
//
// 拿第一步算出来的结构化字段当上下文,让 LLM 写一份图 2 风格的 GEO 报告 markdown。
// **不要求 LLM 输出 JSON** — 直接返回 markdown 文本,因此即使写到 5000 字也不会
// 破坏调用方的解析路径。
func (a *Analyzer) buildSummaryPrompt(task *Task, parsed *analyzerOutput, brandNames []string) string {
	var sb strings.Builder
	sb.WriteString("你正在为企业写一份 AI 可见度(生成式引擎优化)分析报告的长文部分。\n")
	sb.WriteString("下面给出已经算好的结构化数据(JSON),请基于这些数据写一份 1500-3000 字、有结构、有数字、有动作的 markdown 报告。\n\n")

	if len(brandNames) > 0 {
		sb.WriteString("【目标企业】\n")
		for _, b := range brandNames {
			sb.WriteString("- " + b + "\n")
		}
		sb.WriteString("\n")
	}

	if task != nil && strings.TrimSpace(task.Name) != "" {
		sb.WriteString("【任务主题】" + task.Name + "\n\n")
	}

	sb.WriteString("【结构化数据(从各 AI 平台答复中提取)】\n")
	sb.WriteString("```json\n")
	if data, mErr := json.MarshalIndent(map[string]any{
		"dimensions":              parsed.Dimensions,
		"visibility":              parsed.Visibility,
		"brand_sentiment":         parsed.BrandSentiment,
		"competitors":             parsed.Competitors,
		"stage_per_platform":      parsed.StagePerPlatform,
		"suggestions":             parsed.Suggestions,
		"brand_attributes":        parsed.BrandAttributes,
		"recommendation_strength": parsed.Recommendation,
	}, "", "  "); mErr == nil {
		sb.Write(data)
	}
	sb.WriteString("\n```\n\n")

	sb.WriteString("【输出要求】\n")
	sb.WriteString("- 直接返回 markdown 文本,不要加 ``` 围栏,不要 JSON 包装。\n")
	if task != nil && task.IsBranded() {
		sb.WriteString("- 本报告是【品牌口碑测评】(直接问 AI 对本品牌的评价),核心是口碑情感与 AI 对品牌的认知,**不要谈可见度/曝光率**(这类指标在口碑测评里无意义)。\n")
		sb.WriteString("- 1500-3000 字,结构:引言 / 一、口碑核心结论(情感正负比例 + 推荐力度) / 二、AI 眼中的品牌优缺点与属性(用 brand_attributes) / 三、竞品对比 / 四、口碑改进建议 / 五、口碑提升前景。\n")
	} else {
		sb.WriteString("- 1500-3000 字,六节结构:引言 / 一、可见度核心结论 / 二、品牌阶段性表现 / 三、竞品格局 / 四、行动建议 / 五、AI 可见度价值与前景。\n")
	}
	sb.WriteString("- 必须引用上面数据里的真实数字(出现率、可见度桶、各阶段命中数、竞品占比等),不要凭空编造数字。\n")
	sb.WriteString("- 行动建议要具体可执行,且**与该企业的业务模式 / 真实渠道匹配**(按企业实际情况选渠道,如 B2B 在专业社区发技术内容、电商优化平台详情页、本地服务做本地社区运营、教育做直播分享等,只是示意——不要推荐与企业业务无关的渠道,不预设任何固定平台或行业),避免'要加强品牌建设'这类空话。\n")
	sb.WriteString("- **不得露出 LLM、prompt、token、模型 等技术词汇**;用'AI 平台答复'描述数据来源。\n")
	return sb.String()
}

type analyzerOutput struct {
	Dimensions       []DimensionScore      `json:"dimensions"`
	Visibility       []VisibilityBucket    `json:"visibility"`
	BrandSentiment   BrandSentiment        `json:"brand_sentiment"`
	Competitors      []CompetitorView      `json:"competitors"`
	StagePerPlatform []PlatformStageReport `json:"stage_per_platform"`
	Suggestions      []Suggestion          `json:"suggestions"`
	SummaryMD        string                `json:"summary_md"`
	// 以下四维此前只在租户级 AI 大屏聚合,现一并落到任务级 report(口径统一,任务报告/PDF 也能看):
	CitationSources  []CitationStat     `json:"citation_sources"`
	Recommendation   RecommendationDist `json:"recommendation_strength"`
	BrandAttributes  []AttributeStat    `json:"brand_attributes"`
	RankDistribution RankDist           `json:"rank_distribution"`
}

// computeReputationScore 口碑测评(branded)的综合分:把情感分布映射到 0-100
// (positive=100 / neutral=55 / negative=0 加权平均),再按推荐强度微调(强推占比加分、负推扣分)。
// 无情感样本时回 0。可见度命中率对 branded 恒 ~100% 无意义,故口碑任务的综合分改用本函数。
func computeReputationScore(s BrandSentiment, rec RecommendationDist) int {
	if s.Total <= 0 {
		return 0
	}
	score := float64(s.Positive*100+s.Neutral*55) / float64(s.Total)
	if rec.Total > 0 {
		score += 8 * float64(rec.Strong) / float64(rec.Total)
		score -= 6 * float64(rec.Negative) / float64(rec.Total)
	}
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	return int(score + 0.5)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	// 保持字节预算 n(调用方按字节用,如写 DB error 列 / 限 prompt 体积),但回退到最近的 UTF-8 边界,
	// 绝不把多字节中文切成半个 rune 生成非法 UTF-8(否则污染 LLM prompt 尾部、写坏 utf8mb4 列)。
	b := s[:n]
	for len(b) > 0 && !utf8.ValidString(b) {
		b = b[:len(b)-1]
	}
	return b + "…"
}

func mustMarshal(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		// 业务结构体 marshal 不该失败;失败时落空对象避免阻塞主流程
		return json.RawMessage(`{}`)
	}
	return b
}
