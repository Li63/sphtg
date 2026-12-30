package metric

import "testing"

func visOut(total, hits int) *analyzerOutput {
	return &analyzerOutput{
		Visibility: []VisibilityBucket{{Platform: "all", TotalQueries: total, BrandHits: hits}},
	}
}

// 核心不变量:可见度为 0 ⇒ 综合分必为 0(根治"可见度0却打70分")。
func TestVisibilityScore_ZeroVisibilityIsZero(t *testing.T) {
	p := visOut(10, 0)
	// 即便维度被打了高分(模拟旧 LLM"无负面=高分"行为),可见度 0 也必须 0 分。
	p.Dimensions = []DimensionScore{{Dimension: "潜在风险", Score: 90, Count: 0}}
	score, bd := computeVisibilityScore(p)
	if score != 0 {
		t.Fatalf("可见度 0 应得 0 分,实际 %d", score)
	}
	if bd.Band != "无可见度" {
		t.Fatalf("band 应为'无可见度',实际 %q", bd.Band)
	}
}

func TestVisibilityScore_NoDataIsZero(t *testing.T) {
	score, bd := computeVisibilityScore(visOut(0, 0))
	if score != 0 || bd.Band != "数据不足" {
		t.Fatalf("无有效答复应 0 分/数据不足,实际 score=%d band=%q", score, bd.Band)
	}
}

// 不变量:综合分恒 ≤ 可见度命中率 × 100(出现率即天花板)。
func TestVisibilityScore_NeverExceedsVisibilityCap(t *testing.T) {
	cases := []struct{ total, hits int }{{10, 1}, {10, 3}, {10, 5}, {10, 7}, {8, 8}, {3, 1}}
	for _, c := range cases {
		p := visOut(c.total, c.hits)
		// 给满质量:全部 Top1、全正面、强推
		p.RankDistribution = RankDist{Mentioned: c.hits, Buckets: []RankBucket{{Label: "Top1", Count: c.hits}}}
		p.BrandSentiment = BrandSentiment{Total: c.hits, Positive: c.hits}
		p.Recommendation = RecommendationDist{Total: c.hits, Strong: c.hits}
		score, _ := computeVisibilityScore(p)
		cap := roundClampScore(float64(c.hits) / float64(c.total) * 100)
		if score > cap {
			t.Fatalf("total=%d hits=%d:综合分 %d 超过可见度上限 %d", c.total, c.hits, score, cap)
		}
	}
}

// 满可见度 + 满质量 ⇒ 接近满分。
func TestVisibilityScore_PerfectIsHigh(t *testing.T) {
	p := visOut(10, 10)
	p.RankDistribution = RankDist{Mentioned: 10, Buckets: []RankBucket{{Label: "Top1", Count: 10}}}
	p.BrandSentiment = BrandSentiment{Total: 10, Positive: 10}
	p.Recommendation = RecommendationDist{Total: 10, Strong: 10}
	score, bd := computeVisibilityScore(p)
	if score < 95 {
		t.Fatalf("满可见度满质量应接近满分,实际 %d", score)
	}
	if bd.Band != "优秀" {
		t.Fatalf("应为'优秀',实际 %q", bd.Band)
	}
}

func TestPositionQuality(t *testing.T) {
	tests := []struct {
		name string
		dist RankDist
		want float64
	}{
		{name: "Top1", dist: RankDist{Mentioned: 1, Buckets: []RankBucket{{Count: 1}}}, want: 1.00},
		{name: "Top2", dist: RankDist{Mentioned: 1, Buckets: []RankBucket{{}, {Count: 1}}}, want: 0.85},
		{name: "Top3", dist: RankDist{Mentioned: 1, Buckets: []RankBucket{{}, {}, {Count: 1}}}, want: 0.70},
		{name: "Top4", dist: RankDist{Mentioned: 1, Buckets: []RankBucket{{}, {}, {}, {Count: 1}}}, want: 0.50},
		{name: "Top5", dist: RankDist{Mentioned: 1, Buckets: []RankBucket{{}, {}, {}, {}, {Count: 1}}}, want: 0.50},
		{name: "Beyond5", dist: RankDist{Mentioned: 1, Beyond5: 1}, want: 0.50},
		{name: "Unknown", dist: RankDist{Mentioned: 1}, want: 0.50},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := positionQuality(tt.dist); got < tt.want-0.001 || got > tt.want+0.001 {
				t.Fatalf("位置质量应为 %.2f,实际 %.3f", tt.want, got)
			}
		})
	}
	if q := positionQuality(RankDist{Mentioned: 0}); q != 0 {
		t.Fatalf("无提及位置质量应 0,实际 %.3f", q)
	}
}

func TestVisibilityScore_NewQualityFormula(t *testing.T) {
	p := visOut(4, 2)
	p.RankDistribution = RankDist{Mentioned: 2, Buckets: []RankBucket{{}, {Count: 2}}} // Top2 → 0.85
	p.BrandSentiment = BrandSentiment{Total: 2, Neutral: 2}                            // neutral → 0.60

	score, bd := computeVisibilityScore(p)
	// V=0.5,M=0.85+0.10×0.85+0.05×0.60=0.965,Score=48.25 → 48。
	if score != 48 {
		t.Fatalf("新公式得分应为 48,实际 %d", score)
	}
	if bd.QualityMult < 0.9649 || bd.QualityMult > 0.9651 {
		t.Fatalf("质量系数应为 0.965,实际 %.4f", bd.QualityMult)
	}
	if bd.DimensionQ != 0 {
		t.Fatalf("维度质量兼容字段应固定为 0,实际 %.3f", bd.DimensionQ)
	}
}

func TestVisibilityScore_DimensionsDoNotAffectScore(t *testing.T) {
	low := visOut(5, 3)
	low.RankDistribution = RankDist{Mentioned: 3}
	low.BrandSentiment = BrandSentiment{Total: 3, Neutral: 3}
	low.Dimensions = []DimensionScore{{Dimension: "口碑评价", Score: 0, Count: 3}}

	high := visOut(5, 3)
	high.RankDistribution = low.RankDistribution
	high.BrandSentiment = low.BrandSentiment
	high.Dimensions = []DimensionScore{{Dimension: "口碑评价", Score: 100, Count: 3}}

	lowScore, _ := computeVisibilityScore(low)
	highScore, _ := computeVisibilityScore(high)
	if lowScore != highScore {
		t.Fatalf("维度评分不得影响综合可见度:low=%d high=%d", lowScore, highScore)
	}
}
