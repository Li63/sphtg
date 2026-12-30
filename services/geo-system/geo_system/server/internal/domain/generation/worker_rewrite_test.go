package generation

import (
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/batchtask"
	"github.com/yuanxujie/geo-system/internal/infra/queue"
)

func TestRewriteConfigForJob(t *testing.T) {
	t.Run("batch uses persisted snapshot", func(t *testing.T) {
		bt := &batchtask.BatchTask{
			Kind:                 batchtask.KindBatch,
			OptimizeForLLM:       1,
			RewritePromptVersion: 9,
			RewritePromptContent: "locked policy",
		}
		enabled, snapshot := rewriteConfigForJob(bt, &queue.GenerateJob{OptimizeForLLM: true})
		if !enabled || snapshot == nil || snapshot.Version != 9 || snapshot.Content != "locked policy" {
			t.Fatalf("enabled=%v snapshot=%+v", enabled, snapshot)
		}
	})

	t.Run("batch task flag is authoritative", func(t *testing.T) {
		bt := &batchtask.BatchTask{Kind: batchtask.KindBatch}
		enabled, snapshot := rewriteConfigForJob(bt, &queue.GenerateJob{OptimizeForLLM: true})
		if enabled || snapshot != nil {
			t.Fatalf("enabled=%v snapshot=%+v", enabled, snapshot)
		}
	})

	t.Run("single background resolves active prompt later", func(t *testing.T) {
		bt := &batchtask.BatchTask{Kind: batchtask.KindSingle}
		enabled, snapshot := rewriteConfigForJob(bt, &queue.GenerateJob{OptimizeForLLM: true})
		if !enabled || snapshot != nil {
			t.Fatalf("enabled=%v snapshot=%+v", enabled, snapshot)
		}
	})
}
