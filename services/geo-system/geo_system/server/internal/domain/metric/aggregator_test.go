package metric

import (
	"encoding/json"
	"testing"
)

func TestAggregateInsights_OnlyDoneQueriesEnterStatistics(t *testing.T) {
	queries := []*Query{
		{ID: 1, Status: QueryStatusDone, PlatformCode: "doubao"},
		{ID: 2, Status: QueryStatusFailed, PlatformCode: "deepseek"},
		{ID: 3, Status: QueryStatusSkipped, PlatformCode: "qwen"},
	}
	insights := []*QueryInsight{
		{
			QueryID: 1, BrandMentioned: 1, BrandSentiment: "positive", BrandPositionRank: 1,
			RecommendationStrength: "strong",
			CitationSources:        json.RawMessage(`["成功信源"]`),
			BrandAttributes:        json.RawMessage(`["可靠"]`),
		},
		{
			QueryID: 2, BrandMentioned: 0, BrandSentiment: "negative", BrandPositionRank: -1,
			RecommendationStrength: "negative",
			CitationSources:        json.RawMessage(`["失败信源"]`),
			BrandAttributes:        json.RawMessage(`["失败属性"]`),
		},
		{
			QueryID: 3, BrandMentioned: 1, BrandSentiment: "neutral", BrandPositionRank: 2,
			RecommendationStrength: "weak",
			CitationSources:        json.RawMessage(`["跳过信源"]`),
		},
		{
			QueryID: 999, BrandMentioned: 1, BrandSentiment: "positive", BrandPositionRank: 1,
			RecommendationStrength: "strong",
			CitationSources:        json.RawMessage(`["孤立信源"]`),
		},
	}

	got := aggregateInsights(insights, queries)
	if len(got.Visibility) == 0 {
		t.Fatal("应生成可见度聚合")
	}
	all := got.Visibility[0]
	if all.Platform != "all" || all.TotalQueries != 1 || all.BrandHits != 1 || all.Rate != 1 {
		t.Fatalf("只有成功监测可进入可见度分母,实际 %+v", all)
	}
	if got.BrandSentiment.Total != 1 || got.BrandSentiment.Positive != 1 {
		t.Fatalf("失败/跳过监测不得进入情感统计,实际 %+v", got.BrandSentiment)
	}
	if got.Recommendation.Total != 1 || got.Recommendation.Strong != 1 {
		t.Fatalf("失败/跳过监测不得进入推荐统计,实际 %+v", got.Recommendation)
	}
	if len(got.CitationSources) != 1 || got.CitationSources[0].Source != "成功信源" {
		t.Fatalf("失败/跳过监测不得进入信源统计,实际 %+v", got.CitationSources)
	}
	if len(got.BrandAttributes) != 1 || got.BrandAttributes[0].Word != "可靠" {
		t.Fatalf("失败/跳过监测不得进入品牌属性统计,实际 %+v", got.BrandAttributes)
	}
	if got.RankDistribution.Mentioned != 1 || len(got.RankDistribution.Buckets) == 0 ||
		got.RankDistribution.Buckets[0].Count != 1 {
		t.Fatalf("失败/跳过监测不得进入名次统计,实际 %+v", got.RankDistribution)
	}
}
