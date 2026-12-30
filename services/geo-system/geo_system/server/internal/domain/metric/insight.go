// insight.go per-query LLM 单点分析。
//
// 与 Analyzer(task 级报告聚合)分离:每个 query 成功完成后,scheduler 调一次
// InsightBuilder.Build,把答复抽出"维度命中/品牌提及/竞品/引用源/信息缺口"等结构化
// 字段写到 metric_query_insights。analyzer.Build 不再让 LLM 通读全部 response,
// 而是 ListInsightsByTask + 数学聚合,大幅降低 token 消耗和 JSON 截断风险。
//
// LLM 调用预算:单 query 一次,max_tokens 按所选模型 provider 配置的输出上限走(见 llm.resolveMaxTokens)。
package metric

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.uber.org/zap"

	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
)

// InsightBuilder per-query 单点分析器。
type InsightBuilder struct {
	repo *Repository
	llm  *domainllm.Service
	log  *zap.Logger
}

func NewInsightBuilder(repo *Repository, llm *domainllm.Service, log *zap.Logger) *InsightBuilder {
	return &InsightBuilder{repo: repo, llm: llm, log: log}
}

// insightRaw LLM JSON 输出反序列化目标。
//
// 字段命名与 metric_query_insights 表对齐,反序列化后直接搬到 QueryInsight 落库。
type insightRaw struct {
	BrandMentioned         bool             `json:"brand_mentioned"`
	BrandSentiment         string           `json:"brand_sentiment"`         // positive/neutral/negative
	BrandPositionRank      int              `json:"brand_position_rank"`     // 1-based;-1=未提
	RecommendationStrength string           `json:"recommendation_strength"` // strong/weak/none/negative
	AnswerCompleteness     string           `json:"answer_completeness"`     // full/partial/off_topic
	AnswerStage            string           `json:"answer_stage"`            // evaluation/questioning/decision
	DimensionHits          []insightDimHit  `json:"dimension_hits"`
	CompetitorsMentioned   []insightCompMen `json:"competitors_mentioned"`
	EvidenceQuotes         []string         `json:"evidence_quotes"`
	CitationSources        []string         `json:"citation_sources"`
	ContentGaps            []string         `json:"content_gaps"`
	BrandAttributes        []string         `json:"brand_attributes"`
}

// insightDimHit 单 query 命中的一个维度评分。
type insightDimHit struct {
	Dimension string `json:"dimension"`
	Score     int    `json:"score"`
	Evidence  string `json:"evidence"`
}

// insightCompMen 单 query 提到的一个竞品。
type insightCompMen struct {
	Name         string   `json:"name"`
	Sentiment    string   `json:"sentiment"`
	PositionRank int      `json:"position_rank"`
	FirstOffset  int      `json:"first_offset"`
	Advantages   []string `json:"advantages"`
}

// Build per-query 分析主入口。
//
// 调用时机:scheduler.runQuery 成功后,在写完 query 的 done 状态之后调一次。
// LLM 失败不影响 query 流:落一行带 error 的 insight,后续 admin 可重试。
//
// 重跑安全:UpsertInsight 按 query_id upsert,同一 query 重复分析覆盖旧结果。
func (ib *InsightBuilder) Build(ctx context.Context, query *Query, question *Question, brandNames []string) error {
	if query == nil || question == nil {
		return errors.New("insight: query or question nil")
	}
	if strings.TrimSpace(query.ResponseText) == "" {
		return ib.upsertEmpty(ctx, query, "response_text 空,跳过分析")
	}

	t0 := time.Now()
	raw, tokens, err := ib.callLLM(ctx, query, question, brandNames)
	durMs := int(time.Since(t0).Milliseconds())

	if err != nil {
		ib.log.Warn("insight LLM 失败,写空记录保留 query 流",
			zap.Int64("query_id", query.ID),
			zap.Int64("task_id", query.TaskID),
			zap.Error(err))
		return ib.upsertWithError(ctx, query, err.Error(), tokens, durMs)
	}

	ins := &QueryInsight{
		QueryID:                query.ID,
		TaskID:                 query.TaskID,
		TenantID:               query.TenantID,
		BrandMentioned:         boolToInt8(raw.BrandMentioned),
		BrandSentiment:         normSentiment(raw.BrandSentiment),
		BrandPositionRank:      raw.BrandPositionRank,
		RecommendationStrength: normStrength(raw.RecommendationStrength),
		AnswerCompleteness:     normCompleteness(raw.AnswerCompleteness),
		AnswerStage:            normStage(raw.AnswerStage),
		DimensionHits:          mustMarshal(raw.DimensionHits),
		CompetitorsMentioned:   mustMarshal(raw.CompetitorsMentioned),
		EvidenceQuotes:         mustMarshal(raw.EvidenceQuotes),
		CitationSources:        mustMarshal(raw.CitationSources),
		ContentGaps:            mustMarshal(raw.ContentGaps),
		BrandAttributes:        mustMarshal(raw.BrandAttributes),
		TokensUsed:             tokens,
		DurationMs:             durMs,
	}
	return ib.repo.UpsertInsight(ctx, ins)
}

func (ib *InsightBuilder) callLLM(ctx context.Context, query *Query, question *Question, brandNames []string) (*insightRaw, int, error) {
	prompt := buildInsightPrompt(query, question, brandNames)
	resp, err := ib.llm.Completion(ctx, domainllm.ChatReq{
		TenantID: query.TenantID,
		Messages: []infrallm.Message{
			{Role: "system", Content: "你是 AI 平台答复内容分析师,只输出严格 JSON,不要 ``` 围栏,不要解释性文字。"},
			{Role: "user", Content: prompt},
		},
		Temperature: 0.2,
		// 0=按 provider 配置的输出上限走:dimension_hits + evidence_quotes + competitors_mentioned
		// 含较长中文字段,4000 token 实测会截断在数组中段(报 "unexpected end of JSON input"),
		// 故须在 provider 把该模型输出上限配足;极端情况下 parseInsightJSON 还有 truncate 兜底。
		MaxTokens: 0,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("insight LLM call: %w", err)
	}
	tokens := 0
	if resp != nil {
		tokens = resp.Usage.TotalTokens
	}
	rawText := extractContent(resp)
	parsed, perr := parseInsightJSON(rawText)
	if perr != nil {
		return nil, tokens, fmt.Errorf("insight parse JSON: %w (head=%s)", perr, truncate(rawText, 200))
	}
	return parsed, tokens, nil
}

// parseInsightJSON 容错解析:
//  1. 去掉前后 ``` 围栏和非 JSON 文字
//  2. 正常 json.Unmarshal
//  3. 失败时(典型场景:max_tokens 截断 → 字符串/数组在半截被切)走 repairTruncatedJSON
//     逐步回溯补齐括号,优先恢复尽量多的字段,实在不行才返错。
func parseInsightJSON(raw string) (*insightRaw, error) {
	raw = strings.TrimSpace(raw)
	if i := strings.Index(raw, "{"); i > 0 {
		raw = raw[i:]
	}
	if j := strings.LastIndex(raw, "}"); j > 0 && j < len(raw)-1 {
		raw = raw[:j+1]
	}
	var out insightRaw
	if err := json.Unmarshal([]byte(raw), &out); err == nil {
		return &out, nil
	}
	// Fallback:尝试修复截断 JSON。LLM 在 max_tokens 边界停下来时,常见形态:
	//   - 字符串值未闭合("evidence":"AI 详细介绍了…)
	//   - 对象/数组未闭合(...{"name":"X","sent)
	// repairTruncatedJSON 从尾部往前回溯,丢弃最后一个不完整的 token,然后补齐所有
	// 未闭合的 {[ 配对,最大化保留可解析字段。
	if fixed, ok := repairTruncatedJSON(raw); ok {
		if err := json.Unmarshal([]byte(fixed), &out); err == nil {
			return &out, nil
		}
	}
	// 修复都不行 → 返回原始错误,scheduler 落带 error 的占位让 admin 重跑
	return nil, json.Unmarshal([]byte(raw), &out)
}

// repairTruncatedJSON 尝试把"被 max_tokens 截在半截"的 JSON 修成合法 JSON。
//
// 策略:
//  1. 从尾部往前找最近一个安全的截断点 — 通常是 ',' 或某个完整 token(数字 / 已闭合
//     字符串 / true|false|null)的末尾;丢弃之后的不完整片段
//  2. 按栈追平未闭合的 { 和 [,补对应的 } / ]
//  3. 字符串如果被切在引号内,先补 " 再补结构括号
//
// 不追求 100% 还原 — 只要 json.Unmarshal 能过,字段尽可能多就行。
func repairTruncatedJSON(s string) (string, bool) {
	if len(s) == 0 {
		return "", false
	}
	// 1. 扫一遍,统计括号栈,记录是否在字符串里
	var stack []byte
	inStr := false
	escape := false
	lastSafe := -1 // 最后一个"对象/数组里完成了一项"的位置(逗号或闭括号后)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escape {
			escape = false
			continue
		}
		if c == '\\' && inStr {
			escape = true
			continue
		}
		if c == '"' {
			inStr = !inStr
			if !inStr {
				lastSafe = i // 字符串完整闭合
			}
			continue
		}
		if inStr {
			continue
		}
		switch c {
		case '{', '[':
			stack = append(stack, c)
		case '}', ']':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			lastSafe = i
		case ',':
			lastSafe = i - 1 // 逗号本身不是安全终止点;前一个字符是
		}
	}
	if len(stack) == 0 && !inStr {
		return s, false // 没有截断,不需要修
	}
	// 2. 如果还在字符串里,切到最后一个安全点之前
	if inStr && lastSafe >= 0 {
		s = s[:lastSafe+1]
		// 重新扫一遍栈,因为切掉了一段
		stack = stack[:0]
		inStr = false
		escape = false
		for i := 0; i < len(s); i++ {
			c := s[i]
			if escape {
				escape = false
				continue
			}
			if c == '\\' && inStr {
				escape = true
				continue
			}
			if c == '"' {
				inStr = !inStr
				continue
			}
			if inStr {
				continue
			}
			switch c {
			case '{', '[':
				stack = append(stack, c)
			case '}', ']':
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
			}
		}
	}
	// 3. 去掉尾部"残缺一半的 key"(典型: ..."di)。从后往前找 , 或 { 或 [ 把后面截掉
	for i := len(s) - 1; i >= 0; i-- {
		c := s[i]
		if c == ',' || c == '{' || c == '[' {
			s = s[:i]
			if c == ',' {
				// 不要保留尾巴上的逗号
			} else {
				// 保留 { 或 [
				s += string(c)
			}
			break
		}
		if c == '}' || c == ']' || c == '"' {
			break // 已经是某个完整 token 的结尾
		}
	}
	// 4. 按栈倒序补齐括号
	var sb strings.Builder
	sb.WriteString(s)
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i] == '{' {
			sb.WriteByte('}')
		} else {
			sb.WriteByte(']')
		}
	}
	return sb.String(), true
}

// buildInsightPrompt 构造 per-query 分析 prompt。
//
// **关键约束**:
//   - 答复原文截到 4000 字以内(防止单 query 答复异常长撑爆 context)
//   - 输出严格 JSON,不要 summary,不要解释
//   - 不得露出 LLM/token 等技术词汇(用户全局 feedback)
func buildInsightPrompt(query *Query, question *Question, brandNames []string) string {
	var sb strings.Builder
	sb.WriteString("分析一段 AI 答复,抽出结构化字段。\n\n")
	sb.WriteString("【提问维度】" + question.Dimension + "\n")
	sb.WriteString("【提问内容】" + question.Question + "\n")
	sb.WriteString("【AI 平台】" + query.PlatformCode + "\n\n")

	if len(brandNames) > 0 {
		sb.WriteString("【目标品牌候选(在答复中识别曝光)】\n")
		for _, b := range brandNames {
			sb.WriteString("- " + b + "\n")
		}
		sb.WriteString("\n")
	}

	sb.WriteString("【AI 答复原文】\n")
	sb.WriteString(truncate(query.ResponseText, 4000))
	sb.WriteString("\n\n")

	sb.WriteString("【评估维度(对【目标品牌】的 10 个维度,统一 0-100,越高越好;仅在答复确有依据时打分)】\n")
	sb.WriteString("1. 口碑评价:口碑 / 评价越正面越高\n")
	sb.WriteString("2. 性价比:价格与价值越匹配、性价比越高越高\n")
	sb.WriteString("3. 品牌对比:与同行竞品相比越有优势越高\n")
	sb.WriteString("4. 潜在风险:风险越低 / 越可控越高(高分=风险小)\n")
	sb.WriteString("5. 资质合规:资质越齐全、越合规越高\n")
	sb.WriteString("6. 评估期:在客户评估 / 选型阶段越被认可、越易进入候选越高\n")
	sb.WriteString("7. 专业服务:服务越专业、越完善越高\n")
	sb.WriteString("8. 隐形消费:收费越透明、越无隐形消费越高(高分=无隐形消费)\n")
	sb.WriteString("9. 行政处罚:越无行政处罚 / 违规记录、越干净越高(高分=无处罚)\n")
	sb.WriteString("10. 优势分析:差异化优势越突出、越可验证越高\n")
	sb.WriteString("【打分规则(关键)】这 10 个维度都是对【目标品牌】的评估,只反映 AI 答复中关于目标品牌的信息:\n")
	sb.WriteString("- 若答复【根本没有提及目标品牌】(brand_mentioned=false):dimension_hits 必须返回空数组 []。品牌缺席 ≠ 表现良好,绝不能因为答复里\"没有负面信息\"就给高分(那只是因为答复根本没谈这个品牌)。\n")
	sb.WriteString("- 若答复提到了目标品牌:只对答复确有依据的维度打分(0-100,越高越好);确有正面依据给高分,确有负面 / 风险 / 处罚 / 差评信号给低分;答复未涉及的维度可从数组省略,不要硬凑。\n")
	sb.WriteString("- evidence 简短引用判定依据(可空)。\n\n")

	sb.WriteString("【输出 JSON Schema(只返回 JSON,不加 ``` 围栏,不加任何说明)】\n")
	sb.WriteString(`{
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
}` + "\n\n")
	sb.WriteString("【字段约束】\n")
	sb.WriteString("- brand_sentiment ∈ {positive, neutral, negative}\n")
	sb.WriteString("- recommendation_strength ∈ {strong, weak, none, negative}\n")
	sb.WriteString("- answer_completeness ∈ {full, partial, off_topic} — off_topic 表示答非所问\n")
	sb.WriteString("- answer_stage ∈ {evaluation, questioning, decision}\n")
	sb.WriteString("- brand_position_rank: 答复列出多品牌时本品牌排第几(1-based);未提则填 -1\n")
	sb.WriteString("- 若 brand_mentioned=false: dimension_hits、evidence_quotes、brand_attributes 均必须返回空数组 []，仅提取答复中实际出现的 competitors_mentioned、citation_sources 与 content_gaps，切勿输出目标品牌维度评分。\n")
	sb.WriteString("- 若 brand_mentioned=true: dimension_hits 仅对答复确有依据的维度打分，dimension 取值只能是上述 10 个固定维度名之一(口碑评价/性价比/品牌对比/潜在风险/资质合规/评估期/专业服务/隐形消费/行政处罚/优势分析)，score 0-100 越高越好；答复未涉及的维度直接省略。\n")
	sb.WriteString("- 全程使用'AI 答复'这类自然语言,不得露出 LLM/token/模型 等技术词汇\n")
	return sb.String()
}

// upsertEmpty 答复为空时落空记录,确保 task 任何 query 都有对应 insight 行(便于聚合 join)。
func (ib *InsightBuilder) upsertEmpty(ctx context.Context, q *Query, note string) error {
	return ib.repo.UpsertInsight(ctx, &QueryInsight{
		QueryID:           q.ID,
		TaskID:            q.TaskID,
		TenantID:          q.TenantID,
		BrandPositionRank: -1,
		Error:             truncate(note, 480),
	})
}

// upsertWithError LLM 调用 / 解析失败时落带 error 的空记录,允许 admin 后续重跑。
func (ib *InsightBuilder) upsertWithError(ctx context.Context, q *Query, errMsg string, tokens, durMs int) error {
	return ib.repo.UpsertInsight(ctx, &QueryInsight{
		QueryID:           q.ID,
		TaskID:            q.TaskID,
		TenantID:          q.TenantID,
		BrandPositionRank: -1,
		TokensUsed:        tokens,
		DurationMs:        durMs,
		Error:             truncate(errMsg, 480),
	})
}

// boolToInt8 GORM TINYINT(1) 存 0/1。
func boolToInt8(b bool) int8 {
	if b {
		return 1
	}
	return 0
}

// 归一化函数:把 LLM 偶尔不规范的大小写 / 全角空格洗成枚举值,保证下游 SQL 聚合稳定。
func normSentiment(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "positive", "neutral", "negative":
		return s
	}
	return "neutral"
}

func normStrength(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "strong", "weak", "none", "negative":
		return s
	}
	return "none"
}

func normCompleteness(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "full", "partial", "off_topic":
		return s
	}
	return "partial"
}

func normStage(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "evaluation", "questioning", "decision":
		return s
	}
	return ""
}
