package batchpublish

import (
	"slices"
	"testing"
)

func TestPickResources(t *testing.T) {
	ids := []int64{1, 2, 3, 4, 5}

	// all / 空策略 → 原样全投。
	if got := pickResources(ids, "all", 0); len(got) != len(ids) {
		t.Fatalf("all 应全投,got %v", got)
	}
	if got := pickResources(ids, "", 3); len(got) != len(ids) {
		t.Fatalf("空策略应全投(忽略 N),got %v", got)
	}

	// random:N 在 [1,len) 时取 N 个、且都来自原集合、无重复。
	got := pickResources(ids, "random", 3)
	if len(got) != 3 {
		t.Fatalf("random 3 应取 3 个,got %v", got)
	}
	seen := map[int64]bool{}
	for _, v := range got {
		if seen[v] {
			t.Fatalf("random 取到重复 id:%v", got)
		}
		seen[v] = true
		if v < 1 || v > 5 {
			t.Fatalf("random 取到集合外 id:%d", v)
		}
	}

	// random:N>=len 等价全投。
	all := pickResources(ids, "random", 9)
	slices.Sort(all)
	if len(all) != len(ids) {
		t.Fatalf("random N>=len 应全投,got %v", all)
	}

	// rotate(批量场景)等同 random:取 N 个。
	if got := pickResources(ids, "rotate", 2); len(got) != 2 {
		t.Fatalf("rotate 2 应取 2 个,got %v", got)
	}

	// 空集合安全返回。
	if got := pickResources(nil, "random", 3); len(got) != 0 {
		t.Fatalf("空集合应返回空,got %v", got)
	}
}
