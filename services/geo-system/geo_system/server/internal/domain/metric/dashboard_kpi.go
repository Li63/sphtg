package metric

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

const (
	dashboardKPIModeLast7Days   = "last_7_days"
	dashboardKPIModeLatestQuery = "latest_query"
	dashboardKPIModeEmpty       = "empty"
)

// DashboardKPIScope 说明效果看板当前两个 KPI 与“各 AI 平台曝光”的数据范围。
type DashboardKPIScope struct {
	Mode            string `json:"mode"`
	StartDate       string `json:"start_date"`
	EndDate         string `json:"end_date"`
	LatestQueryDate string `json:"latest_query_date"`
	SampleQueries   int    `json:"sample_queries"`
	RelevantQueries int    `json:"relevant_queries"`
	BrandHits       int    `json:"brand_hits"`
}

// dashboardKPIWindow 返回“今天及前 6 个自然日”的左闭右开区间。
func dashboardKPIWindow(now time.Time) (time.Time, time.Time) {
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	return today.AddDate(0, 0, -6), today.AddDate(0, 0, 1)
}

// populateDashboardKPIs 填充近 7 天 KPI。窗口无成功询问时只回退到最近一条成功询问。
func (s *Service) populateDashboardKPIs(ctx context.Context, tenantID int64, now time.Time, out *DashboardSummary) error {
	queries, scope, err := s.dashboardKPIQueries(ctx, tenantID, now)
	if err != nil {
		return err
	}
	out.KPIScope = scope
	if len(queries) == 0 {
		return nil
	}

	ids := make([]int64, 0, len(queries))
	for _, q := range queries {
		ids = append(ids, q.ID)
	}
	var insights []*QueryInsight
	if err := s.repo.DB().WithContext(ctx).
		Where("tenant_id = ? AND query_id IN ?", tenantID, ids).
		Find(&insights).Error; err != nil {
		return err
	}

	out.KPIVisibilityScore = dashboardVisibilityScore(queries, insights)
	buckets, hits, relevant := aggregateDashboardExposure(queries, insights)
	out.KPIPlatformMentions = buckets
	out.KPIScope.BrandHits = hits
	out.KPIScope.RelevantQueries = relevant
	if relevant > 0 {
		out.KPIBrandExposureRate = float64(hits) / float64(relevant)
	}
	return nil
}

func (s *Service) dashboardKPIQueries(ctx context.Context, tenantID int64, now time.Time) ([]*Query, DashboardKPIScope, error) {
	start, end := dashboardKPIWindow(now)
	scope := DashboardKPIScope{
		Mode:      dashboardKPIModeEmpty,
		StartDate: start.Format("2006-01-02"),
		EndDate:   end.AddDate(0, 0, -1).Format("2006-01-02"),
	}
	db := s.repo.DB().WithContext(ctx)

	var queries []*Query
	if err := db.Where(
		"tenant_id = ? AND status = ? AND eval_kind = ? AND completed_at >= ? AND completed_at < ?",
		tenantID, QueryStatusDone, EvalKindUnbranded, start, end,
	).Order("completed_at ASC, id ASC").Find(&queries).Error; err != nil {
		return nil, scope, err
	}
	if len(queries) > 0 {
		scope.Mode = dashboardKPIModeLast7Days
	} else {
		if err := db.Where(
			"tenant_id = ? AND status = ? AND eval_kind = ? AND completed_at IS NOT NULL",
			tenantID, QueryStatusDone, EvalKindUnbranded,
		).Order("completed_at DESC, id DESC").Limit(1).Find(&queries).Error; err != nil {
			return nil, scope, err
		}
		if len(queries) == 0 {
			return queries, scope, nil
		}
		scope.Mode = dashboardKPIModeLatestQuery
	}

	scope.SampleQueries = len(queries)
	if latest := latestCompletedAt(queries); latest != nil {
		scope.LatestQueryDate = latest.In(now.Location()).Format("2006-01-02")
	}
	return queries, scope, nil
}

func latestCompletedAt(queries []*Query) *time.Time {
	var latest *time.Time
	for _, q := range queries {
		if q == nil || q.CompletedAt == nil {
			continue
		}
		if latest == nil || q.CompletedAt.After(*latest) {
			v := *q.CompletedAt
			latest = &v
		}
	}
	return latest
}

// dashboardVisibilityScore 保持任务报告现有评分路径:优先 insight,完全无可用 insight 时机械命中兜底。
func dashboardVisibilityScore(queries []*Query, insights []*QueryInsight) int {
	parsed := aggregateInsights(insights, queries)
	if len(parsed.Dimensions) == 0 && len(parsed.Visibility) == 0 {
		// 没有 insight 的成功询问可以机械兜底;已有 insight 但分析报错/答非所问的询问仍须排除。
		rejected := make(map[int64]struct{})
		for _, ins := range insights {
			if ins == nil {
				continue
			}
			if strings.TrimSpace(ins.Error) != "" || ins.AnswerCompleteness == "off_topic" {
				rejected[ins.QueryID] = struct{}{}
			}
		}
		fallbackQueries := make([]*Query, 0, len(queries))
		for _, q := range queries {
			if q == nil {
				continue
			}
			if _, excluded := rejected[q.ID]; !excluded {
				fallbackQueries = append(fallbackQueries, q)
			}
		}
		parsed = aggregateVisibilityFromQueries(fallbackQueries)
	}
	if len(parsed.Visibility) == 0 {
		return 0
	}
	score, _ := computeVisibilityScore(parsed)
	return score
}

// aggregateDashboardExposure 按现有效果看板口径计算总曝光率及每个平台曝光率。
// insight 存在时优先采用其品牌命中和竞品列表;不存在时回退 query.mentioned_brand。
func aggregateDashboardExposure(queries []*Query, insights []*QueryInsight) ([]DashboardPlatformBucket, int, int) {
	insightByQuery := make(map[int64]*QueryInsight, len(insights))
	for _, ins := range insights {
		if ins != nil {
			insightByQuery[ins.QueryID] = ins
		}
	}
	buckets := make(map[string]*DashboardPlatformBucket)
	var totalHits, totalRelevant int
	for _, q := range queries {
		if q == nil || q.Status != QueryStatusDone || q.EvalKind != EvalKindUnbranded {
			continue
		}
		b := buckets[q.PlatformCode]
		if b == nil {
			b = &DashboardPlatformBucket{PlatformCode: q.PlatformCode}
			buckets[q.PlatformCode] = b
		}
		b.TotalQueries++

		hit := q.MentionedBrand == 1
		relevant := hit
		if ins, ok := insightByQuery[q.ID]; ok {
			hit = ins.BrandMentioned == 1
			relevant = hit || jsonArrayHasItems(ins.CompetitorsMentioned)
		}
		if hit {
			b.BrandHits++
			totalHits++
		}
		if relevant {
			b.RelevantQueries++
			totalRelevant++
		}
	}

	codes := make([]string, 0, len(buckets))
	for code := range buckets {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	out := make([]DashboardPlatformBucket, 0, len(codes))
	for _, code := range codes {
		b := buckets[code]
		if b.RelevantQueries > 0 {
			b.Rate = float64(b.BrandHits) / float64(b.RelevantQueries)
		}
		out = append(out, *b)
	}
	return out, totalHits, totalRelevant
}

func jsonArrayHasItems(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var items []json.RawMessage
	return json.Unmarshal(raw, &items) == nil && len(items) > 0
}
