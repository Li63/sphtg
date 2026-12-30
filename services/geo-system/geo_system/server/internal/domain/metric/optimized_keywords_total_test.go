package metric

import (
	"encoding/json"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/keywordgroup"
)

func TestDashboardSummaryJSONIncludesOptimizedKeywordsTotal(t *testing.T) {
	payload, err := json.Marshal(DashboardSummary{OptimizedKeywordsTotal: 123})
	if err != nil {
		t.Fatalf("marshal dashboard summary: %v", err)
	}
	var object map[string]any
	if err := json.Unmarshal(payload, &object); err != nil {
		t.Fatalf("unmarshal dashboard summary: %v", err)
	}
	if got, ok := object["optimized_keywords_total"].(float64); !ok || got != 123 {
		t.Fatalf("optimized_keywords_total=%v, want 123", object["optimized_keywords_total"])
	}
}

func TestOptimizedKeywordsTotalFromGroups_SumsPerGroupWithoutCrossGroupDedup(t *testing.T) {
	groupIDs := []int64{101, 102, 103}
	expandCalls := make([]int64, 0, len(groupIDs))
	expand := func(tenantID, id int64, max int) (*keywordgroup.ExpandResult, error) {
		if tenantID != 7 {
			t.Fatalf("expand tenant=%d want 7", tenantID)
		}
		expandCalls = append(expandCalls, id)
		if max != keywordgroup.MaxExpandLimit {
			t.Fatalf("expand max=%d want %d", max, keywordgroup.MaxExpandLimit)
		}
		switch id {
		case 101:
			return &keywordgroup.ExpandResult{Words: []string{"a", "b"}}, nil
		case 102:
			return &keywordgroup.ExpandResult{Words: []string{"b", "c"}}, nil
		case 103:
			return &keywordgroup.ExpandResult{Words: []string{"c"}}, nil
		default:
			t.Fatalf("unexpected group id %d", id)
			return nil, nil
		}
	}

	if got := optimizedKeywordsTotalFromGroups(7, groupIDs, expand); got != 5 {
		t.Fatalf("optimized total=%d want 5", got)
	}
	if len(expandCalls) != len(groupIDs) {
		t.Fatalf("expand call count=%d want %d", len(expandCalls), len(groupIDs))
	}
}

func TestOptimizedKeywordsTotalFromGroups_SkipsGroupErrors(t *testing.T) {
	groupIDs := []int64{1, 2, 3}
	expand := func(tenantID, id int64, max int) (*keywordgroup.ExpandResult, error) {
		switch id {
		case 1:
			return &keywordgroup.ExpandResult{Words: []string{"x", "y"}}, nil
		case 2:
			return nil, expectedErr{}
		case 3:
			return &keywordgroup.ExpandResult{Words: []string{"z"}}, nil
		default:
			return nil, nil
		}
	}

	if got := optimizedKeywordsTotalFromGroups(7, groupIDs, expand); got != 3 {
		t.Fatalf("optimized total=%d want 3", got)
	}
}

func TestOptimizedKeywordsTotalFromGroups_EmptyInputs(t *testing.T) {
	if got := optimizedKeywordsTotalFromGroups(7, nil, nil); got != 0 {
		t.Fatalf("empty input total=%d want 0", got)
	}
}

func TestOptimizedKeywordsTotalFromGroups_IsModeAgnostic(t *testing.T) {
	results := map[int64]*keywordgroup.ExpandResult{
		1: {Mode: "ai", Words: []string{"ai-1", "ai-2"}},
		2: {Mode: "mechanical", Words: []string{"机械-1"}},
		3: {Mode: "manual", Words: []string{"手动-1", "手动-2", "手动-3"}},
		4: {Mode: "mechanical", Words: []string{"兜底-1"}},
	}
	expand := func(_ int64, id int64, _ int) (*keywordgroup.ExpandResult, error) {
		return results[id], nil
	}
	if got := optimizedKeywordsTotalFromGroups(7, []int64{1, 2, 3, 4}, expand); got != 7 {
		t.Fatalf("mode-agnostic total=%d want 7", got)
	}
}

type expectedErr struct{}

func (expectedErr) Error() string { return "expected err" }
