package metric

// keyword_progress.go 拓词 × 测评联动:覆盖进度。
//
// 把「拓词」(关键词矩阵展开的词池)与「测评」(词级覆盖台账)打通成一个进度指标:
//   词池大小(拓词产出) vs 已覆盖词数(测评跑过) → 覆盖率。
// 回答客户「我这套关键词,AI 测评铺到了多少」。
//
// 纯真实计数,**绝不美化**(与 KeywordsCovered 同口径):counts 不是 rate,不存在与
// fake_ratio 美化层冲突/穿帮的风险,可安全展示给客户。

import "context"

// AIKeywordProgress 拓词覆盖进度。
type AIKeywordProgress struct {
	PoolSize int     `json:"pool_size"` // 全部关键词矩阵展开去重后的词池大小(拓词产出)
	Covered  int     `json:"covered"`   // 已被测评覆盖的词数(词级台账 COUNT(DISTINCT word))
	Rate     float64 `json:"rate"`      // covered/pool 0-1
	Capped   bool    `json:"capped"`    // 词池是否被上限截断(超 maxWordPool;前端可标「池过大已截断」)
}

// buildKeywordProgress 装配拓词覆盖进度。无矩阵/无词池 → 返回 nil(前端面板隐藏)。
//
// 性能:ExpandedWordPool 会对全部矩阵做一次展开(多走缓存的 ai_keywords);本调用在
// BuildAIDashboard 内,已被 BuildAIDashboardCached 的进程内 TTL 缓存兜住,不会每命中重算。
func (s *Service) buildKeywordProgress(ctx context.Context, tenantID int64) *AIKeywordProgress {
	pool, capped, err := s.ExpandedWordPool(tenantID, nil)
	if err != nil || pool <= 0 {
		return nil
	}
	covered := s.CoveredWordCount(ctx, tenantID)
	if covered < 0 {
		covered = 0
	}
	if covered > pool {
		// 防御:台账可能含已删矩阵的历史覆盖词,夹到当前池上限,避免 rate>100% 的客户端矛盾。
		covered = pool
	}
	return &AIKeywordProgress{
		PoolSize: pool,
		Covered:  covered,
		Rate:     round2(ratioOf(covered, pool)),
		Capped:   capped,
	}
}
