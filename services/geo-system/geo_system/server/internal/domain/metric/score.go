// score.go —— AI 测评「综合评分」准则与实现(单一权威)。
//
// ============================ 评分准则(设计) ============================
//
// 一、双轨(随 task.eval_kind)
//   - 可见度轨(unbranded):衡量"目标品牌在 AI 答复中出现得多不多、出现时位置/情感好不好"。
//   - 口碑轨(branded):直接问 AI 对品牌的评价,衡量情感正负与推荐力度(可见度对 branded 恒 ~100% 无意义)。
//
// 二、可见度轨核心准则(根治"可见度 0 却打 70 分")
//
//	综合分 = 可见度命中率 V × 质量系数 M × 100
//	  V = 提及本品牌的有效答复数 / 全部有效答复数               —— 0..1,【硬上限】
//	  M = 0.85 + 0.10·位置质量 + 0.05·情感质量               —— ∈ [0.85, 1.0]
//	关键不变量:
//	  1) V = 0 ⇒ 综合分 = 0。品牌一次都没出现 = 没有可见度 = 0 分,绝不因"答复无负面"虚高。
//	  2) 综合分 ≤ V × 100。出现率即天花板;质量只能在天花板内"打折",不能把分顶上去
//	     (0.85+0.10+0.05 = 1.0,故 M ≤ 1.0)。
//	  3) 位置/情感质量只在【提及本品牌的答复】上计算,品牌缺席的答复不参与质量。
//	  4) 固定十维继续用于雷达图展示,不参与综合可见度评分。
//	为什么这样设计:GEO 可见度测评的第一性指标就是"品牌是否被 AI 提及"。旧实现把 10 维 LLM 打分的
//	加权均分直接当综合分,而维度打分与品牌是否出现脱钩(且 prompt 让 LLM"无负面=给高分"),
//	导致品牌完全缺席时综合分仍 ~70。新模型把可见度做成硬锚,从结构上杜绝该现象。
//
// 三、口碑轨准则(computeReputationScore,在 analyzer.go)
//
//	综合分 = 情感映射(positive=100 / neutral=55 / negative=0 的加权均)+ 推荐力度微调(强推 + / 负推 -)。
//	无有效评价样本 ⇒ 0 分(不编造)。
//
// 四、分档(band)与数据充足度
//
//	90-100 优秀 / 75-89 良好 / 60-74 一般 / 40-59 偏弱 / 1-39 差 / 0 无可见度(或数据不足)。
//	有效答复 < minScoreSample(3)标记"数据不足"(仍给分但低置信,前端据此提示)。
//
// 五、可解释性
//
//	每次计分产出 ScoreBreakdown(随 report.brand_visibility.score_breakdown 落库,无需迁移),
//	记录 V/位置/情感/系数/分档/人类可读说明,前端/PDF 可展示"为什么是这个分",杜绝黑盒。
//
// =======================================================================
package metric

import "fmt"

// 可见度轨综合分权重。约束:base+pos+sent 必须 = 1.0,以保证 M∈[base,1.0]、综合分 ≤ V×100。
const (
	visScoreBase   = 0.85 // 仅"出现"即得的基础系数
	visScorePos    = 0.10 // 出现时的排名/位置质量占比
	visScoreSent   = 0.05 // 出现时的情感/推荐质量占比
	minScoreSample = 3    // 计分最低有效样本量,低于此标记"数据不足"(低置信)
)

// ScoreBreakdown 综合分明细(可解释性),随 report.brand_visibility.score_breakdown 落库。
type ScoreBreakdown struct {
	Track        string  `json:"track"`              // visibility / reputation
	Score        int     `json:"score"`              // 最终综合分 0-100
	Band         string  `json:"band"`               // 优秀/良好/一般/偏弱/差/无可见度/数据不足
	SampleSize   int     `json:"sample_size"`        // 参与计分的有效答复数
	Sufficient   bool    `json:"sufficient"`         // 样本是否达 minScoreSample
	Visibility   float64 `json:"visibility"`         // 可见度命中率 0-1(可见度轨;硬上限)
	BrandHits    int     `json:"brand_hits"`         // 提及本品牌的答复数
	TotalQueries int     `json:"total_queries"`      // 有效答复总数
	PositionQ    float64 `json:"position_quality"`   // 出现时位置质量 0-1
	SentimentQ   float64 `json:"sentiment_quality"`  // 出现时情感质量 0-1
	DimensionQ   float64 `json:"dimension_quality"`  // 兼容旧报告字段;新公式固定为 0,不参与综合分
	QualityMult  float64 `json:"quality_multiplier"` // 质量系数 M ∈ [base,1.0]
	Positive     int     `json:"positive,omitempty"` // 口碑轨:正面评价数
	Neutral      int     `json:"neutral,omitempty"`  // 口碑轨:中性评价数
	Negative     int     `json:"negative,omitempty"` // 口碑轨:负面评价数
	Note         string  `json:"note"`               // 人类可读说明(为什么是这个分)
}

// computeVisibilityScore 可见度轨综合分:可见度命中率为硬上限,质量在上限内调节;可见度 0 ⇒ 0 分。
func computeVisibilityScore(p *analyzerOutput) (int, ScoreBreakdown) {
	var hits, total int
	for _, v := range p.Visibility {
		if v.Platform == "all" {
			hits, total = v.BrandHits, v.TotalQueries
			break
		}
	}
	bd := ScoreBreakdown{Track: "visibility", BrandHits: hits, TotalQueries: total, SampleSize: total}
	if total <= 0 {
		bd.Band = "数据不足"
		bd.Note = "本轮没有有效答复,无法计算可见度评分。"
		return 0, bd
	}
	bd.Sufficient = total >= minScoreSample
	v := float64(hits) / float64(total)
	bd.Visibility = v
	// 不变量 1:可见度为 0 ⇒ 综合分为 0(品牌一次都没出现)。
	if hits == 0 {
		bd.Band = "无可见度"
		bd.Note = fmt.Sprintf("目标品牌在全部 %d 次 AI 提问中均未被提及,可见度为 0,综合分为 0。", total)
		return 0, bd
	}
	pq := positionQuality(p.RankDistribution)
	sq := visSentimentQuality(p.BrandSentiment, p.Recommendation)
	mult := visScoreBase + visScorePos*pq + visScoreSent*sq
	if mult > 1 {
		mult = 1 // 防浮点误差越过 1.0(不变量 2:综合分 ≤ V×100)
	}
	bd.PositionQ, bd.SentimentQ, bd.QualityMult = pq, sq, mult
	score := roundClampScore(v * mult * 100)
	bd.Score = score
	bd.Band = scoreBand(score)
	suffix := ""
	if !bd.Sufficient {
		suffix = "(样本偏少,置信度较低)"
	}
	bd.Note = fmt.Sprintf("可见度 %.0f%%(%d/%d)为综合分上限;出现时位置/情感质量系数 %.2f,综合分 %d%s。",
		v*100, hits, total, mult, score, suffix)
	return score, bd
}

// reputationBreakdown 为口碑轨综合分(computeReputationScore 的结果)构造可解释明细。
func reputationBreakdown(s BrandSentiment, _ RecommendationDist, score int) ScoreBreakdown {
	bd := ScoreBreakdown{
		Track: "reputation", Score: score, SampleSize: s.Total, Sufficient: s.Total >= minScoreSample,
		Positive: s.Positive, Neutral: s.Neutral, Negative: s.Negative,
	}
	if s.Total <= 0 {
		bd.Band = "数据不足"
		bd.Note = "本轮没有 AI 实质评价目标品牌的有效答复,无法计算口碑评分。"
		return bd
	}
	bd.Band = scoreBand(score)
	suffix := ""
	if !bd.Sufficient {
		suffix = "(样本偏少,置信度较低)"
	}
	bd.Note = fmt.Sprintf("基于 %d 条 AI 评价(正面 %d / 中性 %d / 负面 %d)与推荐力度,口碑综合分 %d%s。",
		s.Total, s.Positive, s.Neutral, s.Negative, score, suffix)
	return bd
}

// positionQuality 出现时的位置质量 0-1:
// Top1=1.0、Top2=0.85、Top3=0.70;Top4 及以后与名次未知统一取 0.50。
// 仅在提及本品牌的答复上计(分母 = RankDist.Mentioned)。
func positionQuality(d RankDist) float64 {
	if d.Mentioned <= 0 {
		return 0
	}
	coeff := []float64{1.0, 0.85, 0.70, 0.50, 0.50} // Top1..Top5(Buckets 即按此顺序构造)
	var sum float64
	ranked := 0
	for i, b := range d.Buckets {
		if i < len(coeff) {
			sum += float64(b.Count) * coeff[i]
		}
		ranked += b.Count
	}
	sum += float64(d.Beyond5) * 0.50
	ranked += d.Beyond5
	if unknown := d.Mentioned - ranked; unknown > 0 {
		sum += float64(unknown) * 0.50 // 提及但非多品牌排名形态,名次未知 → 取中
	}
	return clamp01(sum / float64(d.Mentioned))
}

// visSentimentQuality 可见度轨"出现时的情感质量"0-1:positive=1 / neutral=0.6 / negative=0,叠加推荐力度 ±0.1。
// 与口碑轨 computeReputationScore 独立(后者保留既有 neutral=55 口径与回归测试),互不影响。
func visSentimentQuality(s BrandSentiment, rec RecommendationDist) float64 {
	if s.Total <= 0 {
		return 0
	}
	base := (float64(s.Positive)*1.0 + float64(s.Neutral)*0.6) / float64(s.Total)
	if rec.Total > 0 {
		base += 0.10*float64(rec.Strong)/float64(rec.Total) - 0.10*float64(rec.Negative)/float64(rec.Total)
	}
	return clamp01(base)
}

// scoreBand 综合分分档(与准则四一致)。score=0 由调用方按轨设"无可见度"/"数据不足",此处兜底返回"无可见度"。
func scoreBand(score int) string {
	switch {
	case score >= 90:
		return "优秀"
	case score >= 75:
		return "良好"
	case score >= 60:
		return "一般"
	case score >= 40:
		return "偏弱"
	case score >= 1:
		return "差"
	default:
		return "无可见度"
	}
}

func roundClampScore(f float64) int {
	if f < 0 {
		f = 0
	}
	if f > 100 {
		f = 100
	}
	return int(f + 0.5)
}
