package generation

import (
	"context"
	"sync"
	"testing"
)

// fakeIntentCreator 记录被调用的参数,验证通过 atomic.Pointer 注入的接口能在 Set 返回后正确调用。
type fakeIntentCreator struct {
	mu    sync.Mutex
	calls [][3]int64
}

func (f *fakeIntentCreator) CreateIntent(_ context.Context, tenantID, batchTaskID, articleID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, [3]int64{tenantID, batchTaskID, articleID})
	return nil
}

// TestSetPublishIntents_NoDanglingPointer 回归:SetPublishIntents 用 atomic.Pointer[接口] 存 &p,
// 验证 Set 返回(p 离开函数栈)后,Load 出来的指针解引用调用仍有效 —— Go 逃逸分析保证 &p 在堆上,非悬空。
func TestSetPublishIntents_NoDanglingPointer(t *testing.T) {
	w := &Worker{}

	// 未注入:Load 返回 nil,调用方据此跳过(不 panic)。
	if pc := w.publishIntents.Load(); pc != nil {
		t.Fatalf("未注入时应为 nil,got %v", pc)
	}

	fake := &fakeIntentCreator{}
	w.SetPublishIntents(fake) // p 在此函数内取地址存入;返回后 p 出栈

	// 触发一次 GC 压力,逼出潜在的悬空/被回收问题(若真悬空,后续解引用会暴露)。
	bumpHeap()

	pc := w.publishIntents.Load()
	if pc == nil {
		t.Fatal("注入后 Load 不应为 nil")
	}
	if err := (*pc).CreateIntent(context.Background(), 7, 8, 9); err != nil {
		t.Fatalf("CreateIntent 调用失败: %v", err)
	}
	if len(fake.calls) != 1 || fake.calls[0] != [3]int64{7, 8, 9} {
		t.Fatalf("CreateIntent 参数不符: %v", fake.calls)
	}

	// 注入 nil 等同关闭。
	w.SetPublishIntents(nil)
	if pc := w.publishIntents.Load(); pc != nil {
		t.Fatalf("注入 nil 后应为 nil,got %v", pc)
	}
}

// bumpHeap 制造一些短命堆分配,促使下一次 GC 可能发生(放大悬空指针被发现的概率)。
func bumpHeap() {
	sink := make([][]byte, 0, 1024)
	for range 1024 {
		sink = append(sink, make([]byte, 1024))
	}
	_ = sink
}
