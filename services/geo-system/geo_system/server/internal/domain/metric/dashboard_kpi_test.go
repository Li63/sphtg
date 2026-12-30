package metric

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func TestDashboardKPIWindow_LastSevenCalendarDays(t *testing.T) {
	loc := time.FixedZone("CST", 8*60*60)
	now := time.Date(2026, 7, 29, 15, 42, 18, 0, loc)

	start, end := dashboardKPIWindow(now)
	wantStart := time.Date(2026, 7, 23, 0, 0, 0, 0, loc)
	wantEnd := time.Date(2026, 7, 30, 0, 0, 0, 0, loc)
	if !start.Equal(wantStart) || !end.Equal(wantEnd) {
		t.Fatalf("近7个自然日范围错误:start=%s end=%s", start, end)
	}
}

func TestAggregateDashboardExposure_UsesWindowQueriesAndInsightPriority(t *testing.T) {
	queries := []*Query{
		{ID: 1, Status: QueryStatusDone, EvalKind: EvalKindUnbranded, PlatformCode: "deepseek"},
		{ID: 2, Status: QueryStatusDone, EvalKind: EvalKindUnbranded, PlatformCode: "deepseek", MentionedBrand: 1},
		{ID: 3, Status: QueryStatusDone, EvalKind: EvalKindUnbranded, PlatformCode: "doubao", MentionedBrand: 1},
		{ID: 4, Status: QueryStatusDone, EvalKind: EvalKindUnbranded, PlatformCode: "doubao"},
		{ID: 5, Status: QueryStatusFailed, EvalKind: EvalKindUnbranded, PlatformCode: "doubao", MentionedBrand: 1},
		{ID: 6, Status: QueryStatusDone, EvalKind: EvalKindBranded, PlatformCode: "doubao", MentionedBrand: 1},
	}
	insights := []*QueryInsight{
		{QueryID: 1, BrandMentioned: 1},
		// insight 优先于 query.mentioned_brand:本品牌不命中,但竞品非空,只进入推荐场景分母。
		{QueryID: 2, BrandMentioned: 0, CompetitorsMentioned: json.RawMessage(`[{"name":"竞品A"}]`)},
	}

	buckets, hits, relevant := aggregateDashboardExposure(queries, insights)
	if hits != 2 || relevant != 3 {
		t.Fatalf("总曝光聚合错误:hits=%d relevant=%d", hits, relevant)
	}
	if len(buckets) != 2 {
		t.Fatalf("平台桶数量错误:%d", len(buckets))
	}
	if got := buckets[0]; got.PlatformCode != "deepseek" || got.TotalQueries != 2 || got.BrandHits != 1 || got.RelevantQueries != 2 || math.Abs(got.Rate-0.5) > 1e-9 {
		t.Fatalf("deepseek 平台桶错误:%+v", got)
	}
	if got := buckets[1]; got.PlatformCode != "doubao" || got.TotalQueries != 2 || got.BrandHits != 1 || got.RelevantQueries != 1 || math.Abs(got.Rate-1) > 1e-9 {
		t.Fatalf("doubao 平台桶错误:%+v", got)
	}
}

func TestDashboardVisibilityScore_NoInsightUsesMechanicalFallback(t *testing.T) {
	queries := []*Query{
		{ID: 1, Status: QueryStatusDone, EvalKind: EvalKindUnbranded, PlatformCode: "deepseek", MentionedBrand: 1},
		{ID: 2, Status: QueryStatusFailed, EvalKind: EvalKindUnbranded, PlatformCode: "deepseek"},
	}
	if got := dashboardVisibilityScore(queries, nil); got != 85 {
		t.Fatalf("无 insight 时应按一次成功命中的机械兜底得到 85 分,实际 %d", got)
	}
}

func TestDashboardVisibilityScore_RejectsErroredAndOffTopicInsights(t *testing.T) {
	queries := []*Query{
		{ID: 1, Status: QueryStatusDone, EvalKind: EvalKindUnbranded, PlatformCode: "deepseek", MentionedBrand: 1},
		{ID: 2, Status: QueryStatusDone, EvalKind: EvalKindUnbranded, PlatformCode: "doubao", MentionedBrand: 1},
	}
	insights := []*QueryInsight{
		{QueryID: 1, Error: "分析失败"},
		{QueryID: 2, AnswerCompleteness: "off_topic"},
	}
	if got := dashboardVisibilityScore(queries, insights); got != 0 {
		t.Fatalf("分析报错和答非所问的数据不得通过机械兜底重新进入评分,实际 %d", got)
	}
}

func TestAggregateDashboardExposure_NoRecommendationSceneDoesNotInventDenominator(t *testing.T) {
	queries := []*Query{
		{ID: 1, Status: QueryStatusDone, EvalKind: EvalKindUnbranded, PlatformCode: "deepseek"},
	}
	buckets, hits, relevant := aggregateDashboardExposure(queries, nil)
	if hits != 0 || relevant != 0 || len(buckets) != 1 || buckets[0].Rate != 0 {
		t.Fatalf("无品牌推荐场景应保留成功样本但曝光率为0:buckets=%+v hits=%d relevant=%d", buckets, hits, relevant)
	}
}
