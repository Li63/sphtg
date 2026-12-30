package metric

import (
	"context"
	"errors"
	"testing"

	"go.uber.org/zap"
)

func TestRunQueryAccountBusyDoesNotFailOver(t *testing.T) {
	scheduler := &Scheduler{cfgCache: SchedulerConfig{MaxAccountTries: 3}, log: zap.NewNop()}
	task := &Task{ID: 1, TenantID: 10}
	query := &Query{ID: 2, TenantID: 10, AccountID: 3, PlatformCode: "doubao"}
	attempts := 0
	err := scheduler.runQueryWithAccountRunner(context.Background(), task, query,
		func(context.Context, *Task, *Query) error {
			attempts++
			return ErrAccountBusy
		})
	if !errors.Is(err, ErrAccountBusy) {
		t.Fatalf("runQueryWithAccountRunner error=%v, want ErrAccountBusy", err)
	}
	if attempts != 1 {
		t.Fatalf("account lease contention triggered failover: attempts=%d, want 1", attempts)
	}
}
