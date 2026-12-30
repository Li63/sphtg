// eval.go 召回评测脚手架。
//
// 工作流(运营):
//  1. portal 录入金标问答对 (question, expected_items[])
//  2. 调 RunEval 让后端按当前 RAG 配置(默认 SearchOptions)挨条检索
//  3. 后端计算 recall@k / MRR@k,并返回每条命中明细
//
// 应用场景:每次调整 chunker / topK / minScore / reranker 前后,跑同一份
// eval set 对比指标,作为"改 RAG 没有翻车"的客观依据。
package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// EvalCase 单条评测用例。
type EvalCase struct {
	ID            int64           `gorm:"primaryKey" json:"id"`
	TenantID      int64           `gorm:"not null" json:"tenant_id"`
	Question      string          `gorm:"size:500;not null" json:"question"`
	ExpectedItems json.RawMessage `gorm:"type:json" json:"expected_items"`
	Note          string          `gorm:"size:300;not null;default:''" json:"note"`
	CreatedBy     int64           `gorm:"not null;default:0" json:"created_by"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

func (EvalCase) TableName() string { return "knowledge_eval_cases" }

// ListEvalCases 按租户分页列出评测集。
func (s *Service) ListEvalCases(tenantID int64) ([]EvalCase, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	var rows []EvalCase
	err := s.db.Where("tenant_id = ?", tenantID).Order("id DESC").Find(&rows).Error
	return rows, err
}

// SaveEvalCase upsert(id=0 新建,否则更新)。
func (s *Service) SaveEvalCase(in EvalCase) (*EvalCase, error) {
	if in.TenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	in.Question = strings.TrimSpace(in.Question)
	if in.Question == "" {
		return nil, errors.New("question required")
	}
	if len(in.ExpectedItems) == 0 {
		in.ExpectedItems = json.RawMessage("[]")
	}
	in.UpdatedAt = time.Now()
	if in.ID == 0 {
		in.CreatedAt = in.UpdatedAt
		if err := s.db.Create(&in).Error; err != nil {
			return nil, err
		}
		return &in, nil
	}
	if err := s.db.Model(&EvalCase{}).Where("id = ? AND tenant_id = ?", in.ID, in.TenantID).
		Updates(map[string]any{
			"question":       in.Question,
			"expected_items": in.ExpectedItems,
			"note":           in.Note,
			"updated_at":     in.UpdatedAt,
		}).Error; err != nil {
		return nil, err
	}
	return &in, nil
}

// DeleteEvalCase 按 (tenant_id, id) 删。
func (s *Service) DeleteEvalCase(tenantID, id int64) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id and id required")
	}
	return s.db.Where("id = ? AND tenant_id = ?", id, tenantID).Delete(&EvalCase{}).Error
}

// EvalCaseResult 单条评测结果。
type EvalCaseResult struct {
	CaseID       int64       `json:"case_id"`
	Question     string      `json:"question"`
	Expected     []int64     `json:"expected"`
	HitItemIDs   []int64     `json:"hit_item_ids"`
	HitInTopK    bool        `json:"hit_in_topk"`     // 任一 expected 出现在 topK
	RecallAtK    float64     `json:"recall_at_k"`     // |hit ∩ expected| / |expected|
	ReciprocalRk float64     `json:"reciprocal_rank"` // 1/rank(首个 expected 命中位次);未命中 0
	Hits         []SearchHit `json:"hits"`
}

// EvalSummary 评测汇总。
type EvalSummary struct {
	TopK        int              `json:"top_k"`
	Cases       int              `json:"cases"`
	HitRate     float64          `json:"hit_rate"` // # cases with HitInTopK / # cases
	RecallAtK   float64          `json:"recall_at_k"`
	MRRAtK      float64          `json:"mrr_at_k"`
	PerCase     []EvalCaseResult `json:"per_case"`
	RanAt       time.Time        `json:"ran_at"`
	DurationsMs int64            `json:"duration_ms"`
}

// RunEval 按 tenant 的全部 EvalCase 跑当前 SearchOptions,聚合 recall/MRR。
func (s *Service) RunEval(ctx context.Context, tenantID int64, opts SearchOptions) (*EvalSummary, error) {
	cases, err := s.ListEvalCases(tenantID)
	if err != nil {
		return nil, err
	}
	if len(cases) == 0 {
		return &EvalSummary{TopK: opts.withDefaults().TopK, RanAt: time.Now()}, nil
	}
	start := time.Now()
	results := make([]EvalCaseResult, 0, len(cases))
	var (
		hitCases int
		sumRec   float64
		sumMRR   float64
	)
	for _, cs := range cases {
		var expected []int64
		_ = json.Unmarshal(cs.ExpectedItems, &expected)
		expSet := make(map[int64]bool, len(expected))
		for _, id := range expected {
			expSet[id] = true
		}

		hits, herr := s.SearchWithOptions(ctx, tenantID, cs.Question, opts)
		if herr != nil {
			results = append(results, EvalCaseResult{
				CaseID:   cs.ID,
				Question: cs.Question,
				Expected: expected,
			})
			continue
		}

		hitItemIDs := make([]int64, 0, len(hits))
		seenItem := make(map[int64]bool, len(hits))
		matchedExpect := make(map[int64]bool, len(expSet))
		firstRank := 0
		for i, h := range hits {
			if !seenItem[h.ItemID] {
				seenItem[h.ItemID] = true
				hitItemIDs = append(hitItemIDs, h.ItemID)
			}
			if expSet[h.ItemID] {
				if firstRank == 0 {
					firstRank = i + 1
				}
				matchedExpect[h.ItemID] = true
			}
		}
		hitMatched := len(matchedExpect)
		recall := 0.0
		if len(expSet) > 0 {
			recall = float64(hitMatched) / float64(len(expSet))
		}
		mrr := 0.0
		if firstRank > 0 {
			mrr = 1.0 / float64(firstRank)
			hitCases++
		}
		sumRec += recall
		sumMRR += mrr
		results = append(results, EvalCaseResult{
			CaseID:       cs.ID,
			Question:     cs.Question,
			Expected:     expected,
			HitItemIDs:   hitItemIDs,
			HitInTopK:    firstRank > 0,
			RecallAtK:    recall,
			ReciprocalRk: mrr,
			Hits:         hits,
		})
	}
	n := float64(len(cases))
	return &EvalSummary{
		TopK:        opts.withDefaults().TopK,
		Cases:       len(cases),
		HitRate:     float64(hitCases) / n,
		RecallAtK:   sumRec / n,
		MRRAtK:      sumMRR / n,
		PerCase:     results,
		RanAt:       start,
		DurationsMs: time.Since(start).Milliseconds(),
	}, nil
}
