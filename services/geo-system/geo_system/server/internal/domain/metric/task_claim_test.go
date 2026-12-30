package metric

import (
	"testing"
	"time"
)

func TestQueuedTaskClaimPatchStartsOneExecutionAttempt(t *testing.T) {
	now := time.Date(2026, 10, 13, 8, 30, 0, 0, time.UTC)
	patch := queuedTaskClaimPatch(now)

	if patch["status"] != TaskStatusRunning || patch["stage"] != TaskStageAsking {
		t.Fatalf("claim state=%v/%v, want running/asking", patch["status"], patch["stage"])
	}
	if patch["progress"] != uint8(5) || patch["error"] != "" {
		t.Fatalf("claim progress/error=%v/%v, want 5/empty", patch["progress"], patch["error"])
	}
	if started, ok := patch["started_at"].(time.Time); !ok || !started.Equal(now) {
		t.Fatalf("claim started_at=%v, want %v", patch["started_at"], now)
	}
}
