// report.go 体检综合报告:两轨(曝光/口碑)跑完后,把全部真实回答 + 确定性统计喂给
// LLM,产出对齐 sale 版客户 GEO 分析的结构化报告 —— 6 固定维度锚点评分 + 竞品识别 +
// 优化建议 + 汇总(结构化执行摘要 + Markdown 正文)。
//
// 与 sale 版的差异(优化点):
//   - 关键数字(提及率/负面命中数等)由代码确定性计算(KeyNumbers),不靠 LLM 数数,
//     并作为「已核实事实」注入 prompt,要求评分引用而不许改写;
//   - 汇总从一段 markdown 升级为结构化执行摘要(headline + 曝光/口碑双轨一句话),
//     谈单时一眼可念;summary_md 仍保留为完整正文;
//   - 口碑轨(负面探针 + 三期定级)是本系统特有,一并纳入报告与汇总。
package geocheckup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/llm"
	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
)

// Dimension 单维度评分(6 固定维度,0-100)。
type Dimension struct {
	Name  string `json:"name"`
	Score int    `json:"score"`
	Notes string `json:"notes"`
}

// CompetitorItem AI 回答中识别到的同业/竞品。
type CompetitorItem struct {
	Name          string `json:"name"`
	MentionsCount int    `json:"mentions_count"`
	Notes         string `json:"notes"`
}

// ReportSummary 结构化执行摘要(汇总优化):headline 一句话结论 + 双轨各一句。
type ReportSummary struct {
	Headline          string `json:"headline"`
	ExposureSummary   string `json:"exposure_summary"`
	ReputationSummary string `json:"reputation_summary"`
}

// KeyNumbers 代码确定性计算的关键数字(不经 LLM,可复现)。
type KeyNumbers struct {
	Platforms       int     `json:"platforms"`        // 覆盖平台数
	Keywords        int     `json:"keywords"`         // 曝光轨搜索词数
	VisAnswered     int     `json:"vis_answered"`     // 曝光轨有效回答数
	VisMentioned    int     `json:"vis_mentioned"`    // 其中提及品牌的回答数
	MentionRate     float64 `json:"mention_rate"`     // VisMentioned/VisAnswered,0-1
	RepAnswered     int     `json:"rep_answered"`     // 口碑轨有效回答数
	NegStrongCount  int     `json:"neg_strong_count"` // 命中严重负面的回答数
	NegMildCount    int     `json:"neg_mild_count"`   // 仅命中轻负面的回答数
	CompetitorCount int     `json:"competitor_count"` // LLM 识别竞品数(报告生成后回填)
}

// Report 体检综合报告(落 geo_checkups.report_json)。
type Report struct {
	OverallScore  int              `json:"overall_score"`
	Dimensions    []Dimension      `json:"dimensions"`
	Competitors   []CompetitorItem `json:"competitors"`
	Suggestions   []string         `json:"suggestions"`
	Summary       ReportSummary    `json:"summary"`
	SummaryMD     string           `json:"summary_md"`
	KeyNumbers    KeyNumbers       `json:"key_numbers"`
	NegLevel      string           `json:"neg_level"`       // 定级快照(prevent|dilute|counter)
	NegLevelLabel string           `json:"neg_level_label"` // 中文名快照
	GeneratedAt   time.Time        `json:"generated_at"`
	Raw           string           `json:"raw,omitempty"` // 解析失败时的 LLM 原文(调试)
}

// VisAnswer 曝光轨单条回答(求推荐词)。
type VisAnswer struct {
	Platform  string
	Keyword   string
	Response  string
	Mentioned bool
}

// RepAnswer 口碑轨单条回答(负面探针)。
type RepAnswer struct {
	Platform string
	Question string
	Response string
	Strong   []string
	Mild     []string
}

// BuildReportInput 报告生成输入(两轨回答 + 已算好的确定性数字)。
type BuildReportInput struct {
	Brand    string
	Industry string
	NegLevel string
	Vis      []VisAnswer
	Rep      []RepAnswer
	Numbers  KeyNumbers
}

const analyzeSystemPrompt = `你是一名 GEO（Generative Engine Optimization）效果评估专家。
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
- 输出必须以 { 开头、} 结尾，中间所有字段都填值（没有就给空字符串/空数组）`

// BuildReport 调 LLM 生成体检综合报告。llm 失败或输出不可解析时返回 error
// (由调用方落 report_status=failed,支持手动重试),不产出半截报告误导运营。
func BuildReport(ctx context.Context, llmSvc *llm.Service, operatorTenantID int64, in BuildReportInput) (*Report, error) {
	if strings.TrimSpace(in.Brand) == "" {
		return nil, errors.New("brand required")
	}
	if llmSvc == nil {
		return nil, errors.New("LLM 服务未装配")
	}
	if len(in.Vis) == 0 && len(in.Rep) == 0 {
		return nil, errors.New("没有任何有效回答,无法生成报告")
	}

	user := buildAnalyzeUserPrompt(in)
	resp, err := llmSvc.Completion(ctx, llm.ChatReq{
		TenantID: operatorTenantID,
		Messages: []infrallm.Message{
			{Role: "system", Content: analyzeSystemPrompt},
			{Role: "user", Content: user},
		},
		Temperature: 0.3,
		// 6 维度 + 竞品 + 结构化汇总 + summary_md + 建议,中文 JSON 常落 4500~6500 token,
		// 给 7000 防截断(截断另有 repairTruncatedJSON 兜底)。
		MaxTokens: 7000,
	})
	if err != nil {
		return nil, fmt.Errorf("LLM 分析失败: %w", err)
	}
	text := pickLLMText(resp)
	if text == "" {
		return nil, errors.New("LLM 分析返回为空")
	}

	rep, parseErr := parseReportJSON(text)
	if parseErr != nil {
		return nil, fmt.Errorf("分析结果解析失败: %v", parseErr)
	}
	// 确定性字段以代码计算为准(LLM 不参与):关键数字 + 定级快照 + 竞品数回填。
	rep.KeyNumbers = in.Numbers
	rep.KeyNumbers.CompetitorCount = len(rep.Competitors)
	rep.NegLevel = in.NegLevel
	rep.NegLevelLabel = LevelMeta[in.NegLevel].Label
	rep.GeneratedAt = time.Now()
	return rep, nil
}

// buildAnalyzeUserPrompt 组装 user prompt:对象信息 → 已核实数据 → 两轨真实回答。
// 回答按条数自适应截断,总字符预算 ~60000,避免撑爆上下文。
func buildAnalyzeUserPrompt(in BuildReportInput) string {
	var b strings.Builder
	fmt.Fprintf(&b, "体检对象名：%s\n", in.Brand)
	if strings.TrimSpace(in.Industry) != "" {
		fmt.Fprintf(&b, "行业：%s\n", in.Industry)
	}
	meta := LevelMeta[in.NegLevel]
	fmt.Fprintf(&b, "口碑定级（已按负面词表确定性判定，报告必须沿用此级别）：%s\n\n", meta.Label)

	n := in.Numbers
	b.WriteString("【已核实数据】（由系统程序统计，评分与 notes 必须引用这些数字，不许改写）：\n")
	fmt.Fprintf(&b, "- 覆盖 AI 平台数：%d\n", n.Platforms)
	fmt.Fprintf(&b, "- 曝光轨：%d 个求推荐搜索词，共 %d 条有效回答，其中 %d 条提及对象（提及率 %.0f%%）\n",
		n.Keywords, n.VisAnswered, n.VisMentioned, n.MentionRate*100)
	fmt.Fprintf(&b, "- 口碑轨：%d 条有效回答，%d 条命中严重负面标记，%d 条命中轻负面标记\n\n",
		n.RepAnswered, n.NegStrongCount, n.NegMildCount)

	// 自适应截断:条数越多每条越短,下限 400 上限 1500。
	total := len(in.Vis) + len(in.Rep)
	per := 1500
	if total > 0 {
		per = 60000 / total
	}
	if per > 1500 {
		per = 1500
	}
	if per < 400 {
		per = 400
	}

	if len(in.Vis) > 0 {
		b.WriteString("【曝光轨】各平台对求推荐搜索词的真实回答（已截断）：\n\n")
		for i, it := range in.Vis {
			mark := "未提及对象"
			if it.Mentioned {
				mark = "★提及了对象"
			}
			fmt.Fprintf(&b, "--- [曝光%d] 平台: %s | 搜索词: %s | %s ---\n%s\n\n",
				i+1, it.Platform, it.Keyword, mark, truncateRunes(it.Response, per))
		}
	}
	if len(in.Rep) > 0 {
		b.WriteString("【口碑轨】各平台对负面探针问法的真实回答（已截断）：\n\n")
		for i, it := range in.Rep {
			marks := ""
			if len(it.Strong) > 0 {
				marks += " | 命中严重负面:" + strings.Join(it.Strong, "、")
			}
			if len(it.Mild) > 0 {
				marks += " | 命中轻负面:" + strings.Join(it.Mild, "、")
			}
			fmt.Fprintf(&b, "--- [口碑%d] 平台: %s | 问法: %s%s ---\n%s\n\n",
				i+1, it.Platform, it.Question, marks, truncateRunes(it.Response, per))
		}
	}
	b.WriteString("请基于上述全部内容做综合评估并按规定 JSON 输出。")
	return b.String()
}

// ── LLM JSON 解析(三级容错,移植自 sale 版并简化) ─────────────────────────
//
// LLM 输出常见毛病:围栏包裹/前后寒暄/注释/尾逗号/max_tokens 截断。解析顺序:
//   A. 抠出 JSON 主体 + 清洗后严格 unmarshal;
//   B. 截断修复(状态机补齐未闭合引号/括号)后重试;
//   C. 从最后一个平衡闭合位置硬截断重试。
// 数字字段用 flexInt 兼容 "85"/85.0 这类类型漂移。

type flexInt int

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		*f = 0
		return nil // 宽容:解析不了当 0,不废整份报告
	}
	*f = flexInt(int(v))
	return nil
}

// llmReport LLM 原始输出结构(数字用 flexInt 兜类型漂移)。
type llmReport struct {
	OverallScore flexInt `json:"overall_score"`
	Dimensions   []struct {
		Name  string  `json:"name"`
		Score flexInt `json:"score"`
		Notes string  `json:"notes"`
	} `json:"dimensions"`
	Competitors []struct {
		Name          string  `json:"name"`
		MentionsCount flexInt `json:"mentions_count"`
		Notes         string  `json:"notes"`
	} `json:"competitors"`
	Summary     ReportSummary `json:"summary"`
	SummaryMD   string        `json:"summary_md"`
	Suggestions []string      `json:"suggestions"`
}

func parseReportJSON(text string) (*Report, error) {
	raw := extractJSONObject(text)
	if raw == "" {
		return nil, errors.New("未找到 JSON 主体")
	}
	raw = sanitizeJSONInput(raw)

	candidates := []string{raw}
	if patched := repairTruncatedJSON(raw); patched != raw {
		candidates = append(candidates, patched)
	}
	if last := findLastBalanced(raw); last > 0 && last < len(raw) {
		candidates = append(candidates, raw[:last])
	}

	var firstErr error
	for _, cand := range candidates {
		var lr llmReport
		if err := json.Unmarshal([]byte(cand), &lr); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		return convertLLMReport(&lr), nil
	}
	return nil, firstErr
}

func convertLLMReport(lr *llmReport) *Report {
	out := &Report{
		OverallScore: clampScore(int(lr.OverallScore)),
		Summary: ReportSummary{
			Headline:          strings.TrimSpace(lr.Summary.Headline),
			ExposureSummary:   strings.TrimSpace(lr.Summary.ExposureSummary),
			ReputationSummary: strings.TrimSpace(lr.Summary.ReputationSummary),
		},
		SummaryMD: strings.TrimSpace(lr.SummaryMD),
	}
	for _, d := range lr.Dimensions {
		if strings.TrimSpace(d.Name) == "" {
			continue
		}
		out.Dimensions = append(out.Dimensions, Dimension{
			Name:  strings.TrimSpace(d.Name),
			Score: clampScore(int(d.Score)),
			Notes: strings.TrimSpace(d.Notes),
		})
	}
	for _, c := range lr.Competitors {
		if strings.TrimSpace(c.Name) == "" {
			continue
		}
		out.Competitors = append(out.Competitors, CompetitorItem{
			Name:          strings.TrimSpace(c.Name),
			MentionsCount: int(c.MentionsCount),
			Notes:         strings.TrimSpace(c.Notes),
		})
	}
	for _, s := range lr.Suggestions {
		if v := strings.TrimSpace(s); v != "" {
			out.Suggestions = append(out.Suggestions, v)
		}
	}
	return out
}

func clampScore(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

var jsonFenceRe = regexp.MustCompile("(?s)```(?:json)?\\s*(\\{.*?\\})\\s*```")

// extractJSONObject 把 LLM 输出里的 JSON 对象抠出来:优先 ``` 围栏内,其次首 { 到末 }。
func extractJSONObject(text string) string {
	if m := jsonFenceRe.FindStringSubmatch(text); len(m) >= 2 {
		return m[1]
	}
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start >= 0 && end > start {
		return text[start : end+1]
	}
	// 截断输出可能连收尾 } 都没有:从首 { 起全给后续修复路径。
	if start >= 0 {
		return text[start:]
	}
	return ""
}

// sanitizeJSONInput 清洗 LLM 输出常见非法噪声:BOM/零宽字符、//与/* */注释、尾逗号。
// 不可见字符用 \u 转义形式书写,避免在源文件里嵌入肉眼不可见的字节。
func sanitizeJSONInput(s string) string {
	s = strings.NewReplacer(
		"\uFEFF", "", // BOM
		"\u200B", "", // zero-width space
		"\u200C", "", // ZWNJ
		"\u200D", "", // ZWJ
		"\u2060", "", // word joiner
	).Replace(s)
	s = stripJSONComments(s)
	trailingCommaRe := regexp.MustCompile(`,(\s*[}\]])`)
	return trailingCommaRe.ReplaceAllString(s, "$1")
}

// stripJSONComments 删除字符串字面值之外的 // 行注释和 /* */ 块注释。
func stripJSONComments(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	inStr := false
	escape := false
	i := 0
	for i < len(s) {
		c := s[i]
		if inStr {
			out.WriteByte(c)
			if escape {
				escape = false
			} else if c == '\\' {
				escape = true
			} else if c == '"' {
				inStr = false
			}
			i++
			continue
		}
		if c == '"' {
			inStr = true
			out.WriteByte(c)
			i++
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '/' {
			j := i + 2
			for j < len(s) && s[j] != '\n' {
				j++
			}
			i = j
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '*' {
			j := i + 2
			for j+1 < len(s) && !(s[j] == '*' && s[j+1] == '/') {
				j++
			}
			i = j + 2
			if i > len(s) {
				i = len(s)
			}
			continue
		}
		out.WriteByte(c)
		i++
	}
	return out.String()
}

// repairTruncatedJSON 状态机扫描,补齐 max_tokens 截断留下的未闭合引号/数组/对象,
// 让 json.Unmarshal 至少能读出已完整的字段。
func repairTruncatedJSON(s string) string {
	inStr := false
	escape := false
	stack := make([]byte, 0, 32) // 'O' = object, 'A' = array

	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			if escape {
				escape = false
				continue
			}
			if c == '\\' {
				escape = true
				continue
			}
			if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			stack = append(stack, 'O')
		case '[':
			stack = append(stack, 'A')
		case '}', ']':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}

	var out strings.Builder
	out.WriteString(s)
	if inStr {
		out.WriteByte('"')
	}
	trimmed := strings.TrimRight(out.String(), " \t\r\n")
	if n := len(trimmed); n > 0 {
		last := trimmed[n-1]
		if last == ',' {
			out.Reset()
			out.WriteString(trimmed[:n-1])
		} else if last == ':' {
			out.WriteString("null")
		}
	}
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i] == 'O' {
			out.WriteByte('}')
		} else {
			out.WriteByte(']')
		}
	}
	return out.String()
}

// findLastBalanced 找到最后一个大括号/方括号成对闭合的位置+1;修复失败时硬截断用。
func findLastBalanced(s string) int {
	inStr := false
	escape := false
	depthObj := 0
	depthArr := 0
	lastGood := 0

	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			if escape {
				escape = false
				continue
			}
			if c == '\\' {
				escape = true
				continue
			}
			if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depthObj++
		case '[':
			depthArr++
		case '}':
			depthObj--
			if depthObj == 0 && depthArr == 0 {
				lastGood = i + 1
			}
		case ']':
			depthArr--
		}
	}
	return lastGood
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…(截断)"
}
