package selfmedia

import (
	"errors"
	"fmt"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

func TestFinalSubmitLatchPersistsOnceAndRejectsFallback(t *testing.T) {
	var latch finalSubmitLatch
	calls := 0
	if err := latch.checkpoint(func() error {
		calls++
		return nil
	}); err != nil {
		t.Fatalf("first checkpoint failed: %v", err)
	}
	if err := latch.checkpoint(func() error {
		calls++
		return nil
	}); !errors.Is(err, platform.ErrUnknown) {
		t.Fatalf("second checkpoint err=%v, want ErrUnknown", err)
	}
	if calls != 1 {
		t.Fatalf("checkpoint callback ran %d times, want 1", calls)
	}
}

func TestFinalSubmitLatchAllowsRetryOnlyBeforeCheckpointPersists(t *testing.T) {
	var latch finalSubmitLatch
	want := errors.New("database unavailable")
	if err := latch.checkpoint(func() error { return want }); !errors.Is(err, want) {
		t.Fatalf("first checkpoint err=%v, want %v", err, want)
	}
	calls := 0
	if err := latch.checkpoint(func() error {
		calls++
		return nil
	}); err != nil {
		t.Fatalf("safe pre-click retry failed: %v", err)
	}
	if calls != 1 {
		t.Fatalf("successful persistence calls=%d, want 1", calls)
	}
}

func TestFinalSubmitLatchContinuationRequiresStartAndIsSingleShotPerAction(t *testing.T) {
	var latch finalSubmitLatch
	calls := 0
	if err := latch.continuation("确认发布", submitStateFinalContinuation, func() error {
		calls++
		return nil
	}); !errors.Is(err, platform.ErrUnknown) {
		t.Fatalf("continuation before start err=%v, want ErrUnknown", err)
	}
	if calls != 0 {
		t.Fatal("continuation persisted before final start")
	}
	if err := latch.checkpoint(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := latch.continuation("确认发布", submitStateFinalContinuation, func() error {
		calls++
		return nil
	}); err != nil {
		t.Fatalf("first continuation failed: %v", err)
	}
	if err := latch.continuation("同意使用声明", submitStateFinalContinuation, func() error {
		calls++
		return nil
	}); err != nil {
		t.Fatalf("distinct continuation action failed: %v", err)
	}
	if err := latch.continuation("确认发布", submitStateFinalContinuation, func() error {
		calls++
		return nil
	}); !errors.Is(err, platform.ErrUnknown) {
		t.Fatalf("duplicate continuation err=%v, want ErrUnknown", err)
	}
	if err := latch.continuation("确认阶段结束", submitStateFinalContinuationEnd, func() error {
		calls++
		return nil
	}); err != nil {
		t.Fatalf("distinct continuation end failed: %v", err)
	}
	if calls != 3 {
		t.Fatalf("continuation persistence calls=%d, want 3 distinct actions", calls)
	}
}

func TestFinalSubmitLatchContinuationPersistenceFailureCanRetryBeforeClick(t *testing.T) {
	var latch finalSubmitLatch
	if err := latch.checkpoint(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	want := errors.New("database unavailable")
	if err := latch.continuation("确认发布", submitStateFinalContinuation, func() error { return want }); !errors.Is(err, want) {
		t.Fatalf("continuation persistence err=%v, want %v", err, want)
	}
	if err := latch.continuation("确认发布", submitStateFinalContinuation, func() error { return nil }); err != nil {
		t.Fatalf("safe retry before continuation click failed: %v", err)
	}
}

func TestFinalSubmitLatchContinuationEndRequiresContinuation(t *testing.T) {
	var latch finalSubmitLatch
	if err := latch.checkpoint(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	calls := 0
	err := latch.continuation("确认阶段结束", submitStateFinalContinuationEnd, func() error {
		calls++
		return nil
	})
	if !errors.Is(err, platform.ErrUnknown) {
		t.Fatalf("continuation end before continuation err=%v, want ErrUnknown", err)
	}
	if calls != 0 {
		t.Fatal("invalid continuation end was persisted")
	}
}

func TestFinalSubmitLatchBoundsDistinctContinuationActions(t *testing.T) {
	var latch finalSubmitLatch
	if err := latch.checkpoint(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxFinalSubmitContinuations; i++ {
		action := fmt.Sprintf("确认动作-%d", i)
		if err := latch.continuation(action, submitStateFinalContinuation, func() error { return nil }); err != nil {
			t.Fatalf("continuation %d failed: %v", i, err)
		}
	}
	if err := latch.continuation("额外确认动作", submitStateFinalContinuation, func() error { return nil }); !errors.Is(err, platform.ErrUnknown) {
		t.Fatalf("unbounded continuation err=%v, want ErrUnknown", err)
	}
}
