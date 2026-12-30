package metric

// dashboard_transparency.go 「AI 数据看板·真假参半」后台透明视图(用户诉求 2)。
//
// 面向运营(超管 admin / 代理控制台),**不对外**:把同一企业看板在【当前 ratio】与【ratio=0 纯真】
// 两版并排算出来,逐指标给出 真实值 vs 展示值 + 类型标注(纯真 / 美化 / 虚构),让运营一眼看清
// 「这次对外报告里哪些数字是真的、哪些被美化或凭空生成」。绝不把这些标注下发到公开报告端点。
//
// 实现:复用 BuildAIDashboard(同一套装配逻辑),real=ratio0、shown=当前 ratio,做差归类。

import (
	"context"
	"reflect"
)

// DashboardTransparency 后台透明视图负载。
type DashboardTransparency struct {
	Ratio   int                  `json:"ratio"`   // 当前生效真假比例(0=纯真)
	Metrics []TransparencyMetric `json:"metrics"` // 逐核心指标:真实值 vs 展示值
	Panels  []TransparencyPanel  `json:"panels"`  // 各面板真假归类
}

// TransparencyMetric 单个核心指标的真假对照。
type TransparencyMetric struct {
	Key       string  `json:"key"`
	Label     string  `json:"label"`
	Unit      string  `json:"unit"`      // "%" 或 ""(计数)
	Real      float64 `json:"real"`      // ratio=0 的纯真值
	Displayed float64 `json:"displayed"` // 当前 ratio 的展示值
	Type      string  `json:"type"`      // real / beautified / fabricated
}

// TransparencyPanel 单个面板(整块数据)的真假归类。
type TransparencyPanel struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Type  string `json:"type"` // real / beautified / fabricated / empty
	Note  string `json:"note"`
}

const (
	TransReal       = "real"       // 纯真:展示值=真实值
	TransBeautified = "beautified" // 美化:在真实基线上向上调整
	TransFabricated = "fabricated" // 虚构:无真实基线,凭真实参数生成
	TransEmpty      = "empty"      // 空:纯真下无数据且未生成
)

func transApproxEq(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d < 0.005
}

// classifyNum 按 真实/展示 归类一个数值指标。
func classifyNum(real, disp float64) string {
	if transApproxEq(real, disp) {
		return TransReal
	}
	if real <= 0 {
		return TransFabricated
	}
	return TransBeautified
}

// classifyPanelData 按「纯真版(ratio=0) vs 当前版(ratio>0)」的**实际数据**归类一个面板。
//
// real 与 shown 由同一套 dashRand 种子装配,唯一变量是 fakeRatio——故两版数据 DeepEqual 不相等
// ⟺ ratio 确实改动了该面板。这比旧的「只比长度」精确得多:既能识别「纯真为空、ratio 凭空生成」
// (fabricated),也能识别「真实底座存在、但内部数值/排序被 ratio 美化」(beautified)——后者在
// 旧 classifyPanel 下会因长度不变被漏判成「纯真」,正是用户反馈「真假参半没有全部处理」的来源。
//
//	realLen/shownLen:两版各自"有无数据"(行数;情感类传 P+N+Neg 总量),用于区分 empty / fabricated;
//	realData/shownData:两版完整数据块,DeepEqual 比对内容是否被 ratio 改动。
func classifyPanelData(realLen, shownLen int, realData, shownData any) string {
	switch {
	case realLen == 0 && shownLen == 0:
		return TransEmpty
	case realLen == 0:
		return TransFabricated // 纯真为空、ratio>0 才生成 = 虚构填充
	case !reflect.DeepEqual(realData, shownData):
		return TransBeautified // 真实底座存在但数值/排序/条数被 ratio 美化(含补充虚构平台等)
	default:
		return TransReal // 两版完全一致 = ratio 未触碰,纯真
	}
}

// BuildDashboardTransparency 算出某企业看板在当前 ratio 下的真假对照(后台用)。
func (s *Service) BuildDashboardTransparency(ctx context.Context, tenantID int64, ratio int) (*DashboardTransparency, error) {
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 100 {
		ratio = 100
	}
	real, err := s.BuildAIDashboard(ctx, tenantID, 0)
	if err != nil {
		return nil, err
	}
	shown := real
	if ratio > 0 {
		shown, err = s.BuildAIDashboard(ctx, tenantID, ratio)
		if err != nil {
			return nil, err
		}
	}

	rh, sh := real.Headline, shown.Headline
	out := &DashboardTransparency{Ratio: ratio}

	pct := func(v float64) float64 { return round2(v * 100) }
	out.Metrics = []TransparencyMetric{
		{Key: "visibility_score", Label: "AI 可见度综合分", Unit: "", Real: float64(rh.VisibilityScore), Displayed: float64(sh.VisibilityScore), Type: classifyNum(float64(rh.VisibilityScore), float64(sh.VisibilityScore))},
		{Key: "visibility_rate", Label: "可见占比", Unit: "%", Real: pct(rh.VisibilityRate), Displayed: pct(sh.VisibilityRate), Type: classifyNum(rh.VisibilityRate, sh.VisibilityRate)},
		{Key: "top1_rate", Label: "Top1 占比", Unit: "%", Real: pct(rh.Top1Rate), Displayed: pct(sh.Top1Rate), Type: classifyNum(rh.Top1Rate, sh.Top1Rate)},
		{Key: "citation_rate", Label: "信源占比", Unit: "%", Real: pct(rh.CitationRate), Displayed: pct(sh.CitationRate), Type: classifyNum(rh.CitationRate, sh.CitationRate)},
		{Key: "recommend_rate", Label: "推荐率", Unit: "%", Real: pct(rh.RecommendRate), Displayed: pct(sh.RecommendRate), Type: classifyNum(rh.RecommendRate, sh.RecommendRate)},
		{Key: "monitored_answers", Label: "AI 回答总数", Unit: "", Real: float64(rh.MonitoredAnswers), Displayed: float64(sh.MonitoredAnswers), Type: classifyNum(float64(rh.MonitoredAnswers), float64(sh.MonitoredAnswers))},
		{Key: "brand_hits", Label: "品牌被提及次数", Unit: "", Real: float64(rh.BrandHits), Displayed: float64(sh.BrandHits), Type: classifyNum(float64(rh.BrandHits), float64(sh.BrandHits))},
		{Key: "source_count", Label: "信源平台数", Unit: "", Real: float64(rh.SourceCount), Displayed: float64(sh.SourceCount), Type: classifyNum(float64(rh.SourceCount), float64(sh.SourceCount))},
		{Key: "visibility_delta", Label: "环比涨幅", Unit: "%", Real: rh.VisibilityDelta, Displayed: sh.VisibilityDelta, Type: classifyNum(rh.VisibilityDelta, sh.VisibilityDelta)},
		// 累计覆盖关键词数:永远纯真(两版相等),作为"诚实锚点"展示。
		{Key: "keywords_covered", Label: "累计覆盖关键词数", Unit: "", Real: float64(rh.KeywordsCovered), Displayed: float64(sh.KeywordsCovered), Type: TransReal},
		{Key: "ai_platforms", Label: "覆盖 AI 平台数", Unit: "", Real: float64(rh.AIPlatforms), Displayed: float64(sh.AIPlatforms), Type: classifyNum(float64(rh.AIPlatforms), float64(sh.AIPlatforms))},
		{Key: "competitor_count", Label: "竞品数量", Unit: "", Real: float64(rh.CompetitorCount), Displayed: float64(sh.CompetitorCount), Type: classifyNum(float64(rh.CompetitorCount), float64(sh.CompetitorCount))},
	}

	// 各面板按「实际数据 real vs shown」逐块归类(classifyPanelData 用 DeepEqual 识别数值级美化,
	// 不再只看长度——否则真实底座存在但内部数值被 ratio 抬高的面板会被漏判成「纯真」)。
	sentTotal := func(s DashboardSentiment) int { return s.Positive + s.Neutral + s.Negative }
	heatRows := func(d *AICompetitorHeat) int {
		if d == nil {
			return 0
		}
		return len(d.Rows)
	}
	deltaLen := func(d *AIHeadlineDeltas) int {
		if d == nil {
			return 0
		}
		return 1
	}
	out.Panels = []TransparencyPanel{
		{Key: "benchmarks", Label: "行业平均对标", Type: classifyPanelData(len(real.Benchmarks), len(shown.Benchmarks), real.Benchmarks, shown.Benchmarks), Note: "行业均值由真实展示值按比例派生(无真实行业库);ratio>0 才出现"},
		{Key: "trend", Label: "可见度趋势", Type: classifyPanelData(len(real.Trend.Buckets), len(shown.Trend.Buckets), real.Trend, shown.Trend), Note: "≥2 个月真实测评→真实月份曲线(可见度按综合分缩放);否则 ratio>0 平滑回溯"},
		{Key: "platforms", Label: "各平台曝光", Type: classifyPanelData(len(real.Platforms), len(shown.Platforms), real.Platforms, shown.Platforms), Note: "真实平台的可见占比/Top1/回答数随 ratio 美化;真实平台不足时补虚构平台"},
		{Key: "ranking", Label: "AI 排名占比", Type: classifyPanelData(len(real.Ranking), len(shown.Ranking), real.Ranking, shown.Ranking), Note: "Top1 锚定展示值,Top2-5 按真实形状缩放"},
		{Key: "competitors", Label: "竞品对比", Type: classifyPanelData(len(real.Competitors), len(shown.Competitors), real.Competitors, shown.Competitors), Note: "真实竞品来自最近报告(本品牌行随 ratio 美化);无真实竞品则 ratio>0 生成行业品牌"},
		{Key: "citation_sources", Label: "Top 信源", Type: classifyPanelData(len(real.CitationSources), len(shown.CitationSources), real.CitationSources, shown.CitationSources), Note: "真实被引用来源(不随 ratio 美化);空则 ratio>0 用中性来源名"},
		{Key: "dimensions", Label: "多维度评分", Type: classifyPanelData(len(real.Dimensions), len(shown.Dimensions), real.Dimensions, shown.Dimensions), Note: "真实来自报告维度(分数随 ratio 美化);空则 ratio>0 用通用维度"},
		{Key: "suggestions", Label: "优化建议", Type: classifyPanelData(len(real.Suggestions), len(shown.Suggestions), real.Suggestions, shown.Suggestions), Note: "真实来自报告;空则 ratio>0 用通用建议"},
		{Key: "keyword_coverage", Label: "关键词覆盖", Type: classifyPanelData(len(real.KeywordCoverage), len(shown.KeywordCoverage), real.KeywordCoverage, shown.KeywordCoverage), Note: "关键词取企业真实矩阵;命中率以真实可见占比为基线,ratio>0 美化"},
		{Key: "brand_attributes", Label: "品牌印象词", Type: classifyPanelData(len(real.BrandAttributes), len(shown.BrandAttributes), real.BrandAttributes, shown.BrandAttributes), Note: "纯真实词频聚合,绝不美化"},
		{Key: "answer_details", Label: "AI 询问记录", Type: classifyPanelData(len(real.AnswerDetails), len(shown.AnswerDetails), real.AnswerDetails, shown.AnswerDetails), Note: "纯真实 done 询问 + 分享链接,绝不造假"},
		{Key: "keyword_ranking", Label: "热门提问榜", Type: classifyPanelData(len(real.KeywordRanking), len(shown.KeywordRanking), real.KeywordRanking, shown.KeywordRanking), Note: "真实提问命中聚合;计数随 ratio 美化"},
		{Key: "sentiment", Label: "口碑情感", Type: classifyPanelData(sentTotal(real.Sentiment), sentTotal(shown.Sentiment), real.Sentiment, shown.Sentiment), Note: "真实情感判定;ratio>0 把部分中性/负向挪到正向"},
		// 此前遗漏的两块:都会随 ratio>0 被派生/虚构并对外展示,运营核对"哪些是假的"时必须看得到。
		{Key: "competitor_heat", Label: "竞品×平台热力", Type: classifyPanelData(heatRows(real.CompetitorHeat), heatRows(shown.CompetitorHeat), real.CompetitorHeat, shown.CompetitorHeat), Note: "竞品×平台能见度热力(真实 competitors_mentioned 按平台聚合);无真实竞品提及时 ratio>0 用真实可见度派生整张热力"},
		{Key: "deltas", Label: "近7日环比", Type: classifyPanelData(deltaLen(real.Deltas), deltaLen(shown.Deltas), real.Deltas, shown.Deltas), Note: "顶部 KPI「近7日 vs 前7日」真实环比;真实基线不足时 ratio>0 派生小幅正向环比"},
	}
	return out, nil
}
