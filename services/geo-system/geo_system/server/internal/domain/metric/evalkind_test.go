package metric

import (
	"strings"
	"testing"
)

// TestNormalizeEvalKind 测评类型归一化:branded 识别,其它(含空/大小写/非法)回落 unbranded。
func TestNormalizeEvalKind(t *testing.T) {
	cases := map[string]string{
		"branded":    EvalKindBranded,
		"BRANDED":    EvalKindBranded,
		" branded ":  EvalKindBranded,
		"unbranded":  EvalKindUnbranded,
		"":           EvalKindUnbranded,
		"garbage":    EvalKindUnbranded,
		"visibility": EvalKindUnbranded,
	}
	for in, want := range cases {
		if got := normalizeEvalKind(in); got != want {
			t.Errorf("normalizeEvalKind(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestTaskIsBranded Task.IsBranded 仅在 eval_kind=branded 时为真。
func TestTaskIsBranded(t *testing.T) {
	if (&Task{EvalKind: EvalKindBranded}).IsBranded() != true {
		t.Error("branded task should report IsBranded()=true")
	}
	if (&Task{EvalKind: EvalKindUnbranded}).IsBranded() != false {
		t.Error("unbranded task should report IsBranded()=false")
	}
	if (&Task{}).IsBranded() != false {
		t.Error("empty eval_kind should default to not-branded")
	}
	var nilTask *Task
	if nilTask.IsBranded() != false {
		t.Error("nil task IsBranded must be false (no panic)")
	}
}

// TestComputeReputationScore 口碑综合分:情感映射 + 推荐微调 + 边界。
func TestComputeReputationScore(t *testing.T) {
	// 无样本 → 0
	if s := computeReputationScore(BrandSentiment{}, RecommendationDist{}); s != 0 {
		t.Errorf("empty sentiment → 0, got %d", s)
	}
	// 全正面 → 100(+ 强推不超过 100 上限)
	if s := computeReputationScore(BrandSentiment{Total: 4, Positive: 4}, RecommendationDist{Total: 4, Strong: 4}); s != 100 {
		t.Errorf("all positive+strong → 100, got %d", s)
	}
	// 全负面 → 0(下限)
	if s := computeReputationScore(BrandSentiment{Total: 3, Negative: 3}, RecommendationDist{Total: 3, Negative: 3}); s != 0 {
		t.Errorf("all negative → 0, got %d", s)
	}
	// 全中性 → 55
	if s := computeReputationScore(BrandSentiment{Total: 2, Neutral: 2}, RecommendationDist{}); s != 55 {
		t.Errorf("all neutral → 55, got %d", s)
	}
	// 半正半负、无推荐数据 → 50
	if s := computeReputationScore(BrandSentiment{Total: 2, Positive: 1, Negative: 1}, RecommendationDist{}); s != 50 {
		t.Errorf("half pos half neg → 50, got %d", s)
	}
}

// TestBuildBrandedQuestionsPrompt 口碑出题 prompt:必含品牌名 + "必须出现品牌名"硬约束 + 正确 JSON schema;
// 词驱动时含 source_word 回填要求。
func TestBuildBrandedQuestionsPrompt(t *testing.T) {
	s := &Service{}
	task := &Task{BrandName: "数智京云", ProductDescription: "企业建站"}

	t.Run("non-word-driven", func(t *testing.T) {
		p := s.buildBrandedQuestionsPrompt(task, 5, nil, nil, "", nil, []string{"数智京云"}, "", nil)
		for _, want := range []string{"数智京云", "必须", "口碑", `"questions"`, `"dimension"`} {
			if !strings.Contains(p, want) {
				t.Errorf("branded prompt missing %q", want)
			}
		}
		// 非词驱动不应要求 source_word
		if strings.Contains(p, "source_word") {
			t.Errorf("non-word-driven branded prompt should not mention source_word")
		}
	})

	t.Run("word-driven keeps source_word + brand", func(t *testing.T) {
		working := []wordPoolItem{{Word: "保定企业建站", MatrixIdx: -1}, {Word: "网站制作多少钱", MatrixIdx: -1}}
		p := s.buildBrandedQuestionsPrompt(task, 0, working, nil, "", nil, []string{"数智京云"}, "", nil)
		for _, want := range []string{"数智京云", "source_word", "保定企业建站", "话题词"} {
			if !strings.Contains(p, want) {
				t.Errorf("word-driven branded prompt missing %q", want)
			}
		}
	})
}
