// aggregator.go 从 per-query insight 数学聚合出报告结构化字段。
//
// 老路径:让 LLM 通读全部 query response 一次性输出 dimensions/visibility/
// sentiment/competitors/stage_per_platform/suggestions/summary_md,token 容易超限
// 导致 JSON 截断 + 解析失败,且无法呈现单 query 视角。
//
// 新路径:scheduler.runQueryOnce 完成后立即跑 InsightBuilder.Build,把单 query 的
// 维度命中/品牌提及/竞品/引用源/信息缺口写到 metric_query_insights;Build 改成
// 这里的纯数学聚合,LLM 只剩"出 markdown 长文"这一职责。
package metric

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// aggregateInsights 把 task 全部 query 的 insight 聚合成 analyzerOutput。
//
// 过滤策略:
//   - query.status != done → 跳过(失败/跳过/未完成的监测不进入任何统计分母)
//   - error 非空 → 跳过(LLM 失败的 query)
//   - answer_completeness == off_topic → 跳过(答非所问的脏数据不参与聚合)
//
// 各字段聚合算法:
//   - dimensions:跨 query 求平均分,weight = 该维度出现次数的占比 × 100
//   - visibility:按 platform 桶 count brand_hits / total_queries
//   - brand_sentiment:统计 positive/neutral/negative + by_platform
//   - competitors:汇总 mention_count,按出现次数排序;avg_position = 各 first_offset 求均
//   - stage_per_platform:按 insight.answer_stage(LLM 重判的实际偏向阶段)
//   - suggestions:按 content_gaps 出现频次取 top 5,频次 ≥3 → high 优先级
func aggregateInsights(insights []*QueryInsight, queries []*Query) *analyzerOutput {
	out := &analyzerOutput{}

	queryByID := make(map[int64]*Query, len(queries))
	for _, q := range queries {
		if q != nil {
			queryByID[q.ID] = q
		}
	}

	// 过滤:仅保留监测成功且可信的 insight。失败 query 即使残留旧 insight,也不能进入分母。
	valid := make([]*QueryInsight, 0, len(insights))
	for _, ins := range insights {
		if ins == nil {
			continue
		}
		q := queryByID[ins.QueryID]
		if q == nil || q.Status != QueryStatusDone {
			continue
		}
		if strings.TrimSpace(ins.Error) != "" {
			continue
		}
		if ins.AnswerCompleteness == "off_topic" {
			continue
		}
		valid = append(valid, ins)
	}
	if len(valid) == 0 {
		return out // 空报告,调用方决定是否报错
	}

	// 1. 维度评分聚合
	out.Dimensions = aggregateDimensions(valid)

	// 2. 可见度桶 + 总览
	out.Visibility = aggregateVisibility(valid, queryByID)

	// 3. brand_sentiment 总览 + by_platform
	out.BrandSentiment = aggregateSentiment(valid, queryByID)

	// 4. 竞品列表
	out.Competitors = aggregateCompetitors(valid)

	// 5. 决策旅程三阶段 × 各平台
	out.StagePerPlatform = aggregateStages(valid, queryByID)

	// 6. 行动建议(从 content_gaps 累积)
	out.Suggestions = aggregateSuggestions(valid)

	// 7-10. 信源 / 推荐强度 / 品牌属性 / 竞争名次(口径同租户级 AI 大屏,落到任务级报告)
	out.CitationSources = aggregateCitations(valid)
	out.Recommendation = aggregateRecommendation(valid)
	out.BrandAttributes = aggregateAttributes(valid)
	out.RankDistribution = aggregateRankDist(valid)

	return out
}

// aggregateCitations 信源溯源:统计 citation_sources 词频 → Top10 + 占比。
func aggregateCitations(valid []*QueryInsight) []CitationStat {
	counts := map[string]int{}
	total := 0
	for _, ins := range valid {
		if len(ins.CitationSources) == 0 {
			continue
		}
		var cites []string
		if json.Unmarshal(ins.CitationSources, &cites) != nil {
			continue
		}
		for _, c := range cites {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			counts[c]++
			total++
		}
	}
	if total == 0 {
		return nil
	}
	type kv struct {
		k string
		v int
	}
	arr := make([]kv, 0, len(counts))
	for k, v := range counts {
		arr = append(arr, kv{k, v})
	}
	sort.Slice(arr, func(i, j int) bool {
		if arr[i].v != arr[j].v {
			return arr[i].v > arr[j].v
		}
		return arr[i].k < arr[j].k
	})
	out := make([]CitationStat, 0, 10)
	for i, e := range arr {
		if i >= 10 {
			break
		}
		out = append(out, CitationStat{Source: e.k, Count: e.v, Share: float64(e.v) / float64(total)})
	}
	return out
}

// aggregateRecommendation 推荐强度分布:仅统计"本品牌被提及"的答复(口径同大屏推荐率分母)。
func aggregateRecommendation(valid []*QueryInsight) RecommendationDist {
	var d RecommendationDist
	for _, ins := range valid {
		if ins.BrandMentioned != 1 {
			continue
		}
		d.Total++
		switch ins.RecommendationStrength {
		case "strong":
			d.Strong++
		case "weak":
			d.Weak++
		case "negative":
			d.Negative++
		default:
			d.None++
		}
	}
	return d
}

// aggregateAttributes 品牌属性词词频 → Top12。
func aggregateAttributes(valid []*QueryInsight) []AttributeStat {
	counts := map[string]int{}
	for _, ins := range valid {
		if len(ins.BrandAttributes) == 0 {
			continue
		}
		var attrs []string
		if json.Unmarshal(ins.BrandAttributes, &attrs) != nil {
			continue
		}
		for _, a := range attrs {
			a = strings.TrimSpace(a)
			if a == "" {
				continue
			}
			counts[a]++
		}
	}
	if len(counts) == 0 {
		return nil
	}
	type kv struct {
		k string
		v int
	}
	arr := make([]kv, 0, len(counts))
	for k, v := range counts {
		arr = append(arr, kv{k, v})
	}
	sort.Slice(arr, func(i, j int) bool {
		if arr[i].v != arr[j].v {
			return arr[i].v > arr[j].v
		}
		return arr[i].k < arr[j].k
	})
	out := make([]AttributeStat, 0, 12)
	for i, e := range arr {
		if i >= 12 {
			break
		}
		out = append(out, AttributeStat{Word: e.k, Weight: e.v})
	}
	return out
}

// aggregateRankDist 竞争名次分布:本品牌被提及的答复里,brand_position_rank 的 Top1..Top5 计数。
func aggregateRankDist(valid []*QueryInsight) RankDist {
	var ranks [6]int // ranks[1..5]
	d := RankDist{}
	for _, ins := range valid {
		if ins.BrandMentioned != 1 {
			continue
		}
		d.Mentioned++
		r := ins.BrandPositionRank
		switch {
		case r >= 1 && r <= 5:
			ranks[r]++
		case r > 5:
			d.Beyond5++
		}
	}
	d.Buckets = make([]RankBucket, 0, 5)
	for i := 1; i <= 5; i++ {
		d.Buckets = append(d.Buckets, RankBucket{Label: fmt.Sprintf("Top%d", i), Count: ranks[i]})
	}
	if d.Mentioned > 0 {
		d.Top1Rate = float64(ranks[1]) / float64(d.Mentioned)
	}
	return d
}

// aggregateDimensions 把各答复的 dimension_hits 聚合成**固定 10 维**雷达(见 DefaultDimensions)。
//
// 固定坐标轴:无论本轮答复覆盖了几维,输出恒为 DefaultDimensions 全 10 维、且顺序固定。
//   - 已覆盖维度(count>0):跨答复求平均分,weight=该维命中次数占比(供雷达解释,不参与综合分)。
//   - 未覆盖维度(count==0):占一轴但 Score=0、Weight=0,并标注"暂无数据",前端据 Count 区分
//     "得 0 分"与"未覆盖"。
//   - 维度名只接受固定 10 维之内的(LLM 偶尔输出别名/越界的一律丢弃),保证坐标轴稳定。
func aggregateDimensions(valid []*QueryInsight) []DimensionScore {
	type acc struct {
		sum, count int
		evidences  []string
	}
	accs := map[string]*acc{}
	for _, ins := range valid {
		// 维度只在【提及目标品牌】的答复上聚合:这 10 维都是对品牌的评估,品牌缺席的答复没有依据,
		// 不能参与维度分。否则品牌完全没出现时,LLM 因"答复无负面"给高分会污染雷达;
		// 综合分由 score.go 的可见度硬锚独立计算,不再参考维度。
		if ins.BrandMentioned != 1 {
			continue
		}
		if len(ins.DimensionHits) == 0 {
			continue
		}
		var hits []insightDimHit
		if err := json.Unmarshal(ins.DimensionHits, &hits); err != nil {
			continue
		}
		for _, h := range hits {
			name := strings.TrimSpace(h.Dimension)
			if !dimensionSet[name] {
				continue // 丢弃固定 10 维之外的维度名
			}
			a := accs[name]
			if a == nil {
				a = &acc{}
				accs[name] = a
			}
			a.sum += clampScore(h.Score)
			a.count++
			if strings.TrimSpace(h.Evidence) != "" && len(a.evidences) < 3 {
				a.evidences = append(a.evidences, h.Evidence)
			}
		}
	}
	totalCount := 0
	for _, a := range accs {
		totalCount += a.count
	}
	// 固定 10 维全量输出(顺序 = DefaultDimensions),未覆盖维度也占一轴。
	out := make([]DimensionScore, 0, len(DefaultDimensions))
	for _, name := range DefaultDimensions {
		a := accs[name]
		if a == nil || a.count == 0 {
			out = append(out, DimensionScore{
				Dimension: name, Score: 0, Weight: 0, Count: 0,
				Evidence: "本轮测评未覆盖该维度",
			})
			continue
		}
		weight := 0
		if totalCount > 0 {
			weight = (a.count * 100) / totalCount
		}
		evidence := ""
		if len(a.evidences) > 0 {
			evidence = a.evidences[0]
		}
		out = append(out, DimensionScore{
			Dimension: name, Score: a.sum / a.count, Evidence: evidence,
			Weight: weight, Count: a.count,
		})
	}
	return out
}

// clampScore 把维度分钳到 [0,100],抵御 LLM 偶发越界输出。
func clampScore(s int) int {
	if s < 0 {
		return 0
	}
	if s > 100 {
		return 100
	}
	return s
}

// aggregateVisibilityFromQueries 仅凭已完成 query 的【机械品牌命中】(metric_queries.mentioned_brand,
// 由 prober 抽取期算定,不经分析 LLM)聚合可见度桶 + 固定 10 维占位。
//
// 用途:当本轮【无任何可用 insight】(典型:平台未配置分析 LLM,每条 insight 落 error 被 aggregateInsights
// 全部过滤)时,analyzer.Build 回退调用本函数,保证【可见度轨】测评仍能出有效报告——可见度是机械指标,
// 绝不应因分析模型缺失而整单失败(可见度 0% 本身就是有效结论)。维度/竞品/情感等需 LLM 的字段留空降级。
func aggregateVisibilityFromQueries(queries []*Query) *analyzerOutput {
	out := &analyzerOutput{}
	platforms := map[string]*VisibilityBucket{}
	all := &VisibilityBucket{Platform: "all"}
	names := make([]string, 0, len(queries))
	for _, q := range queries {
		if q == nil || q.Status != QueryStatusDone {
			continue // 仅成功答复计入分母(failed/skipped/pending 不算)
		}
		b := platforms[q.PlatformCode]
		if b == nil {
			b = &VisibilityBucket{Platform: q.PlatformCode}
			platforms[q.PlatformCode] = b
			names = append(names, q.PlatformCode)
		}
		b.TotalQueries++
		all.TotalQueries++
		if q.MentionedBrand == 1 {
			b.BrandHits++
			all.BrandHits++
		}
	}
	if all.TotalQueries == 0 {
		return out // 无成功答复 → 空,调用方据此硬失败
	}
	all.Rate = float64(all.BrandHits) / float64(all.TotalQueries)
	out.Visibility = append(out.Visibility, *all)
	sort.Strings(names)
	for _, p := range names {
		b := platforms[p]
		if b.TotalQueries > 0 {
			b.Rate = float64(b.BrandHits) / float64(b.TotalQueries)
		}
		out.Visibility = append(out.Visibility, *b)
	}
	// 固定 10 维全部"暂无数据"(Count=0):保持雷达坐标轴完整,前端据 Count 区分"未覆盖"与"得 0 分"。
	out.Dimensions = make([]DimensionScore, 0, len(DefaultDimensions))
	for _, name := range DefaultDimensions {
		out.Dimensions = append(out.Dimensions, DimensionScore{
			Dimension: name, Score: 0, Weight: 0, Count: 0,
			Evidence: "本轮测评未覆盖该维度",
		})
	}
	return out
}

func aggregateVisibility(valid []*QueryInsight, queryByID map[int64]*Query) []VisibilityBucket {
	platforms := map[string]*VisibilityBucket{}
	all := &VisibilityBucket{Platform: "all"}
	for _, ins := range valid {
		q := queryByID[ins.QueryID]
		if q == nil {
			continue
		}
		b := platforms[q.PlatformCode]
		if b == nil {
			b = &VisibilityBucket{Platform: q.PlatformCode}
			platforms[q.PlatformCode] = b
		}
		b.TotalQueries++
		all.TotalQueries++
		if ins.BrandMentioned == 1 {
			b.BrandHits++
			all.BrandHits++
		}
	}
	if all.TotalQueries > 0 {
		all.Rate = float64(all.BrandHits) / float64(all.TotalQueries)
	}
	out := []VisibilityBucket{*all}
	names := make([]string, 0, len(platforms))
	for k := range platforms {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, p := range names {
		b := platforms[p]
		if b.TotalQueries > 0 {
			b.Rate = float64(b.BrandHits) / float64(b.TotalQueries)
		}
		out = append(out, *b)
	}
	return out
}

func aggregateSentiment(valid []*QueryInsight, queryByID map[int64]*Query) BrandSentiment {
	sent := BrandSentiment{
		ByPlatform: map[string]struct {
			Positive int `json:"positive"`
			Neutral  int `json:"neutral"`
			Negative int `json:"negative"`
		}{},
	}
	type triple struct{ pos, neu, neg int }
	byPlat := map[string]*triple{}
	for _, ins := range valid {
		q := queryByID[ins.QueryID]
		if q == nil {
			continue
		}
		if ins.BrandMentioned != 1 {
			continue
		}
		sent.Total++
		t := byPlat[q.PlatformCode]
		if t == nil {
			t = &triple{}
			byPlat[q.PlatformCode] = t
		}
		switch ins.BrandSentiment {
		case "positive":
			sent.Positive++
			t.pos++
		case "negative":
			sent.Negative++
			t.neg++
		default:
			sent.Neutral++
			t.neu++
		}
	}
	for p, t := range byPlat {
		sent.ByPlatform[p] = struct {
			Positive int `json:"positive"`
			Neutral  int `json:"neutral"`
			Negative int `json:"negative"`
		}{Positive: t.pos, Neutral: t.neu, Negative: t.neg}
	}
	return sent
}

func aggregateCompetitors(valid []*QueryInsight) []CompetitorView {
	type acc struct {
		mentionCount, positive, negative int
		firstOffsets                     []int
	}
	accs := map[string]*acc{}
	for _, ins := range valid {
		if len(ins.CompetitorsMentioned) == 0 {
			continue
		}
		var cms []insightCompMen
		if err := json.Unmarshal(ins.CompetitorsMentioned, &cms); err != nil {
			continue
		}
		for _, cm := range cms {
			name := strings.TrimSpace(cm.Name)
			if name == "" {
				continue
			}
			a := accs[name]
			if a == nil {
				a = &acc{}
				accs[name] = a
			}
			a.mentionCount++
			switch cm.Sentiment {
			case "positive":
				a.positive++
			case "negative":
				a.negative++
			}
			if cm.FirstOffset > 0 {
				a.firstOffsets = append(a.firstOffsets, cm.FirstOffset)
			}
		}
	}
	if len(accs) == 0 {
		return nil
	}
	totalMen := 0
	for _, a := range accs {
		totalMen += a.mentionCount
	}
	names := make([]string, 0, len(accs))
	for k := range accs {
		names = append(names, k)
	}
	sort.Slice(names, func(i, j int) bool {
		// 同分按名字字典序 tie-break:否则同 mentionCount 的竞品顺序随 map 迭代抖动,
		// top-N 截断甚至会选入不同竞品,报告/PDF 不可复现(与 aggregateCitations/aggregateAttributes 口径统一)。
		if accs[names[i]].mentionCount != accs[names[j]].mentionCount {
			return accs[names[i]].mentionCount > accs[names[j]].mentionCount
		}
		return names[i] < names[j]
	})
	out := make([]CompetitorView, 0, len(names))
	for _, name := range names {
		a := accs[name]
		share := 0.0
		if totalMen > 0 {
			share = float64(a.mentionCount) / float64(totalMen)
		}
		avgPos := 0
		if len(a.firstOffsets) > 0 {
			sum := 0
			for _, x := range a.firstOffsets {
				sum += x
			}
			avgPos = sum / len(a.firstOffsets)
		}
		out = append(out, CompetitorView{
			Name: name, MentionCount: a.mentionCount,
			Positive: a.positive, Negative: a.negative,
			Share: share, AvgPosition: avgPos,
		})
	}
	return out
}

func aggregateStages(valid []*QueryInsight, queryByID map[int64]*Query) []PlatformStageReport {
	type key struct{ platform, stage string }
	stats := map[key]*StageStat{}
	for _, ins := range valid {
		q := queryByID[ins.QueryID]
		if q == nil {
			continue
		}
		stage := strings.TrimSpace(ins.AnswerStage)
		if stage == "" {
			continue
		}
		k := key{q.PlatformCode, stage}
		st := stats[k]
		if st == nil {
			st = &StageStat{Stage: stage}
			stats[k] = st
		}
		st.TotalQueries++
		if ins.BrandMentioned == 1 {
			st.BrandHits++
			switch ins.BrandSentiment {
			case "positive":
				st.BrandPosit++
			case "negative":
				st.BrandNeg++
			}
		}
	}
	if len(stats) == 0 {
		return nil
	}
	byPlat := map[string]*PlatformStageReport{}
	for k, st := range stats {
		p := byPlat[k.platform]
		if p == nil {
			p = &PlatformStageReport{Platform: k.platform}
			byPlat[k.platform] = p
		}
		p.Stages = append(p.Stages, *st)
	}
	names := make([]string, 0, len(byPlat))
	for k := range byPlat {
		names = append(names, k)
	}
	sort.Strings(names)
	out := make([]PlatformStageReport, 0, len(names))
	order := map[string]int{"evaluation": 0, "questioning": 1, "decision": 2}
	for _, p := range names {
		r := byPlat[p]
		sort.Slice(r.Stages, func(i, j int) bool {
			return order[r.Stages[i].Stage] < order[r.Stages[j].Stage]
		})
		out = append(out, *r)
	}
	return out
}

func aggregateSuggestions(valid []*QueryInsight) []Suggestion {
	counts := map[string]int{}
	for _, ins := range valid {
		if len(ins.ContentGaps) == 0 {
			continue
		}
		var gaps []string
		if err := json.Unmarshal(ins.ContentGaps, &gaps); err != nil {
			continue
		}
		for _, g := range gaps {
			g = strings.TrimSpace(g)
			if g == "" {
				continue
			}
			counts[g]++
		}
	}
	if len(counts) == 0 {
		return nil
	}
	type pair struct {
		text string
		cnt  int
	}
	list := make([]pair, 0, len(counts))
	for k, v := range counts {
		list = append(list, pair{k, v})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].cnt != list[j].cnt {
			return list[i].cnt > list[j].cnt
		}
		return list[i].text < list[j].text // 同频次按文本字典序 tie-break,保证建议顺序/top5 入选可复现
	})
	out := make([]Suggestion, 0, 5)
	for i, p := range list {
		if i >= 5 {
			break
		}
		priority := "medium"
		if p.cnt >= 3 {
			priority = "high"
		}
		out = append(out, Suggestion{
			Title:    "补足内容: " + p.text,
			Detail:   fmt.Sprintf("有 %d 个询问的答复均缺失此类信息,建议在权威知识源(百度百科 / 知乎专栏 / 企业官网)补充相关内容并明确品牌主体。", p.cnt),
			Priority: priority,
		})
	}
	return out
}
