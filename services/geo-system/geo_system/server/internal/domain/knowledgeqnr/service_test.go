package knowledgeqnr

import "testing"

// TestRequiredQuestionsCoverAllBoards 必答 15 题覆盖全部 8 个知识板块(规则②的前提)。
func TestRequiredQuestionsCoverAllBoards(t *testing.T) {
	qs := RequiredQuestions()
	if len(qs) != 15 {
		t.Fatalf("必答区应为 15 题, got %d", len(qs))
	}
	covered := map[string]bool{}
	keys := map[string]bool{}
	for _, q := range qs {
		if keys[q.Key] {
			t.Fatalf("题 key 重复: %s", q.Key)
		}
		keys[q.Key] = true
		covered[q.Board] = true
		if BoardLabel(q.Board) == q.Board {
			t.Fatalf("题 %s 归属了未知板块 %q", q.Key, q.Board)
		}
	}
	for _, b := range Boards {
		if !covered[b.Key] {
			t.Fatalf("板块 %s(%s) 无必答题覆盖", b.Key, b.Label)
		}
	}
}

// TestUnprocessedAndPending 规则①判定:未答且未标待补=未处理;标了待补不算未处理但计入待补清单。
func TestUnprocessedAndPending(t *testing.T) {
	q := &Questionnaire{
		Required: []Question{
			{Key: "a", Board: "intro", Text: "A"},
			{Key: "b", Board: "faq", Text: "B"},
			{Key: "c", Board: "cases", Text: "C"},
		},
		Optional: []Question{{Key: "opt_1", Board: "faq", Text: "O"}},
		Answers: map[string]Answer{
			"a":     {Answer: "答了"},
			"b":     {Pending: true}, // 待补:算已处理
			"opt_1": {Pending: true}, // 选答的待补也进待补清单
		},
	}
	missing := q.UnprocessedRequired()
	if len(missing) != 1 || missing[0].Key != "c" {
		t.Fatalf("未处理题应只剩 c: %#v", missing)
	}
	pending := q.PendingItems()
	if len(pending) != 2 {
		t.Fatalf("待补清单应为 2 条(b + opt_1): %#v", pending)
	}
}

// TestBoardLabelFallback 未知板块 key 原样返回(向前兼容老快照)。
func TestBoardLabelFallback(t *testing.T) {
	if BoardLabel("intro") != "企业介绍" {
		t.Fatalf("intro 应译为 企业介绍")
	}
	if BoardLabel("nope") != "nope" {
		t.Fatalf("未知 key 应原样返回")
	}
}

// TestInheritableAnswers 改填继承:只带新一轮题集仍存在的 key;孤儿答案(题已下线)丢弃;
// 待补标记原样继承;prev 为空安全返回空 map。
func TestInheritableAnswers(t *testing.T) {
	required := []Question{{Key: "a", Board: "intro", Text: "A"}}
	optional := []Question{{Key: "opt_1", Board: "faq", Text: "O"}}
	prev := map[string]Answer{
		"a":      {Answer: "答了"},
		"opt_1":  {Pending: true},   // 待补标记要带过来
		"orphan": {Answer: "孤儿题"}, // 新题集里没有这题 → 丢弃
	}
	got := InheritableAnswers(prev, required, optional)
	if len(got) != 2 {
		t.Fatalf("应继承 2 条(a + opt_1): %#v", got)
	}
	if got["a"].Answer != "答了" {
		t.Fatalf("必答答案应原样继承: %#v", got["a"])
	}
	if !got["opt_1"].Pending {
		t.Fatalf("待补标记应继承: %#v", got["opt_1"])
	}
	if _, ok := got["orphan"]; ok {
		t.Fatalf("孤儿答案不应带入新轮")
	}
	if got := InheritableAnswers(nil, required, optional); len(got) != 0 {
		t.Fatalf("prev 为空应返回空 map: %#v", got)
	}
}
