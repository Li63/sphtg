package automationexec

import (
	"fmt"
	"testing"
)

// TestPickFocusWord 验证自动任务核心长尾词按【持久游标 run_seq】轮换:
// 逐轮 +1 全量覆盖,任何调度间隔下都不会卡死在同一个词
// (旧实现按 last_run_at 分钟取模,间隔被词数整除时恒选同一词,线上实拍 41 篇同词)。
func TestPickFocusWord(t *testing.T) {
	// 边界:空 / 单词。
	if got := pickFocusWord(nil, 1); got != "" {
		t.Errorf("空词表应返回空,got %q", got)
	}
	if got := pickFocusWord([]string{"只此一词"}, 7); got != "只此一词" {
		t.Errorf("单词应恒返回它,got %q", got)
	}

	words := []string{"w0", "w1", "w2", "w3", "w4"}

	// 确定性:同一 run_seq → 同一选择(可复算,便于排障)。
	if a, b := pickFocusWord(words, 3), pickFocusWord(words, 3); a != b {
		t.Errorf("同 run_seq 应确定性同选,got %q vs %q", a, b)
	}

	// 首轮(seq=1)必须命中第一个词,seq 逐轮 +1 时严格逐个推进并环绕。
	if got := pickFocusWord(words, 1); got != "w0" {
		t.Errorf("seq=1 应选首词 w0,got %q", got)
	}
	for i := 0; i < 2*len(words); i++ {
		want := words[i%len(words)]
		if got := pickFocusWord(words, int64(i+1)); got != want {
			t.Errorf("seq=%d 应选 %q,got %q", i+1, want, got)
		}
	}

	// 全覆盖:连续 len(words) 轮恰好覆盖全部词(旧实现的致命缺陷是永远只覆盖一小撮)。
	seen := map[string]bool{}
	for i := 1; i <= len(words); i++ {
		seen[pickFocusWord(words, int64(i))] = true
	}
	if len(seen) != len(words) {
		t.Errorf("连续 %d 轮应覆盖全部词,实际覆盖 %d 个:%v", len(words), len(seen), seen)
	}
}

func TestPickFocusWordCanAdvanceBeyondFormerExpandLimit(t *testing.T) {
	words := make([]string, 401)
	for i := range words {
		words[i] = fmt.Sprintf("keyword-%03d", i)
	}
	for _, tc := range []struct {
		seq  int64
		want string
	}{
		{seq: 351, want: "keyword-350"},
		{seq: 402, want: "keyword-000"},
	} {
		if got := pickFocusWord(words, tc.seq); got != tc.want {
			t.Errorf("seq=%d: got %q, want %q", tc.seq, got, tc.want)
		}
	}
}

// TestPickByStrategySeq 验证 round_robin 用持久游标推进(不再依赖 last_run_at 分钟数),
// 以及 first/未知策略的向后兼容行为。
func TestPickByStrategySeq(t *testing.T) {
	ids := []int64{11, 22, 33}
	for i := 0; i < 6; i++ {
		want := ids[i%len(ids)]
		if got := pickByStrategy(ids, "round_robin", int64(i+1)); got != want {
			t.Errorf("round_robin seq=%d 应选 %d,got %d", i+1, want, got)
		}
	}
	if got := pickByStrategy(ids, "first", 5); got != 11 {
		t.Errorf("first 应恒选首个,got %d", got)
	}
	if got := pickByStrategy(ids, "", 5); got != 11 {
		t.Errorf("未知策略应回落首个,got %d", got)
	}
	if got := pickByStrategy(nil, "round_robin", 5); got != 0 {
		t.Errorf("空候选应返回 0,got %d", got)
	}
	// random:返回值必属候选(不校验分布)。
	if got := pickByStrategy(ids, "random", 9); got != 11 && got != 22 && got != 33 {
		t.Errorf("random 选出的 %d 不在候选内", got)
	}
}
