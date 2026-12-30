package metric

import "testing"

func TestDispatchEligibleQueriesExcludesPossiblySentRunningRows(t *testing.T) {
	pending := &Query{ID: 1, Status: QueryStatusPending}
	running := &Query{ID: 2, Status: QueryStatusRunning}
	got := dispatchEligibleQueries([]*Query{
		pending,
		running,
		{ID: 3, Status: QueryStatusDone},
		{ID: 4, Status: QueryStatusFailed},
		nil,
	})
	if len(got) != 1 || got[0] != pending {
		t.Fatalf("dispatch eligible queries=%+v, want only original pending query", got)
	}
}

// TestZombieRecoverable 钉住僵尸任务"能否续跑 analyze 恢复"的判定边界:
// 必须 query 全部终态(无 pending/running)且至少 1 条 done;否则不可恢复(走 fail+退费)。
func TestZombieRecoverable(t *testing.T) {
	cases := []struct {
		name                  string
		total, terminal, done int
		want                  bool
	}{
		{"all-done", 5, 5, 5, true},                     // 全 done → 可恢复
		{"done-and-failed-all-terminal", 5, 5, 3, true}, // done+failed 全终态、有 done → 可恢复
		{"has-pending", 5, 4, 3, false},                 // 仍有 1 条未终态(进程中途死)→ 不可恢复
		{"all-failed", 5, 5, 0, false},                  // 全失败、无 done 底座 → 不可恢复(Build 必硬失败)
		{"no-queries", 0, 0, 0, false},                  // 无 query 记录 → 不可恢复
		{"single-done", 1, 1, 1, true},
	}
	for _, c := range cases {
		if got := zombieRecoverable(c.total, c.terminal, c.done); got != c.want {
			t.Errorf("%s: zombieRecoverable(%d,%d,%d)=%v want %v",
				c.name, c.total, c.terminal, c.done, got, c.want)
		}
	}
}

// TestZombieResumable 钉住中断任务"是否需要进入非终态 query 收口"的判定边界(0159):
// 仍有未终态 query(terminal<total)时 RequeueZombie 会把 running 一律 fail-closed，
// 仅让原本 pending 的 query 保持可执行；与 zombieRecoverable 互斥衔接。
// 全终态的走 analyze 恢复(有 done)或 fail(全失败),绝不重入队。
// resume 次数上限不在此判定,由 RequeueZombie 的 CAS(resume_count<max)把关。
func TestZombieResumable(t *testing.T) {
	cases := []struct {
		name            string
		total, terminal int
		want            bool
	}{
		{"has-unfinished", 25, 1, true}, // 进入 RequeueZombie：running 封死，pending 可续跑
		{"mostly-done", 25, 24, true},   // 剩余行必须按自身 pending/running 语义收口
		{"none-terminal", 25, 0, true},  // 所有非终态行进入原子收口
		{"all-terminal", 25, 25, false}, // 全终态 → 走 analyze 恢复/fail,不重入队
		{"no-queries", 0, 0, false},     // 无 query 记录 → 不可续跑(交 fail 收口)
		{"single-all-terminal", 1, 1, false},
	}
	for _, c := range cases {
		if got := zombieResumable(c.total, c.terminal); got != c.want {
			t.Errorf("%s: zombieResumable(%d,%d)=%v want %v",
				c.name, c.total, c.terminal, got, c.want)
		}
	}
}

// TestZombieDecisionExclusive 钉住三分支互斥完备:任一 (total,terminal,done) 组合,
// recoverable 与 resumable 至多一个为真(二者都假=fail 分支),不存在双真的歧义态。
func TestZombieDecisionExclusive(t *testing.T) {
	for total := 0; total <= 4; total++ {
		for terminal := 0; terminal <= total; terminal++ {
			for done := 0; done <= terminal; done++ {
				rec := zombieRecoverable(total, terminal, done)
				res := zombieResumable(total, terminal)
				if rec && res {
					t.Errorf("ambiguous: total=%d terminal=%d done=%d recoverable && resumable",
						total, terminal, done)
				}
			}
		}
	}
}
