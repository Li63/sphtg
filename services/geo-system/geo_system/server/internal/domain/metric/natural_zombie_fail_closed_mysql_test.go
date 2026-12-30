package metric

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

// TestNaturalRunningQueryRecoveryNeverDispatchesAgainMySQL locks the two
// duplicate-send boundaries for natural monitoring queries:
//   - the external Ask succeeded but the final query projection could not be
//     persisted; and
//   - a process starts with a query already left in running.
//
// A running row is irreversible-send evidence. Recovery must make it failed,
// preserve existing debug snapshots, and never expose it to Ask again.
func TestNaturalRunningQueryRecoveryNeverDispatchesAgainMySQL(t *testing.T) {
	gdb := openMetricSchedulerMySQL(t)
	repo := NewRepository(gdb)

	newQuery := func(name, status string) (*Task, *Query) {
		t.Helper()
		task := &Task{
			TenantID: 8501, Name: name, BrandName: "test", Platforms: "doubao",
			EvalKind: EvalKindUnbranded, Status: TaskStatusRunning, Stage: TaskStageAsking,
		}
		if err := gdb.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
			t.Fatalf("create task: %v", err)
		}
		question := &Question{
			TaskID: task.ID, TenantID: task.TenantID, Dimension: "visibility", Question: "natural question",
		}
		if err := gdb.Create(question).Error; err != nil {
			t.Fatalf("create question: %v", err)
		}
		query := &Query{
			TaskID: task.ID, TenantID: task.TenantID, QuestionID: question.ID,
			PlatformCode: "doubao", AccountID: task.ID + 1000, Status: status,
			EvalKind: EvalKindUnbranded, ResultMode: ResultModeNatural,
		}
		if err := gdb.Create(query).Error; err != nil {
			t.Fatalf("create query: %v", err)
		}
		return task, query
	}

	assertFailedClosed := func(queryID int64) Query {
		t.Helper()
		var stored Query
		if err := gdb.First(&stored, queryID).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Status != QueryStatusFailed || stored.ResultMode != ResultModeNatural ||
			stored.ResponseText != "" || stored.ShareURL != "" || stored.ScreenshotPath != "" ||
			stored.MentionedBrand != 0 || stored.MentionRank != 0 || string(stored.Citations) != "[]" ||
			stored.CompletedAt == nil || !strings.Contains(stored.Error, "避免向平台重复发送") {
			t.Fatalf("natural running query was not failed closed: %+v citations=%s", stored, stored.Citations)
		}
		return stored
	}

	t.Run("final projection write failure", func(t *testing.T) {
		task, query := newQuery("natural completion failure", QueryStatusPending)
		forcedPersistenceErr := errors.New("forced final query projection failure")
		failCompletion := true
		callbackName := "test:fail-natural-final-projection"
		failFinalProjection := func(tx *gorm.DB) {
			table := tx.Statement.Table
			if tx.Statement.Schema != nil {
				table = tx.Statement.Schema.Table
			}
			if failCompletion && table == "metric_queries" {
				failCompletion = false
				tx.AddError(forcedPersistenceErr)
			}
		}

		askCalls := 0
		var completionErr error
		scheduler := &Scheduler{
			repo: repo, log: zap.NewNop(), cfgCache: DefaultSchedulerConfig(),
			runQueryOverride: func(runCtx context.Context, _ *Task, running *Query) error {
				if err := gdb.Model(&Query{}).Where("id = ? AND status = ?", running.ID, QueryStatusPending).
					Update("status", QueryStatusRunning).Error; err != nil {
					return err
				}
				running.Status = QueryStatusRunning
				// The synthetic external Ask has now succeeded. Install the fault
				// only around the durable final projection, not the running claim.
				askCalls++
				if err := gdb.Callback().Update().Before("gorm:update").Register(callbackName, failFinalProjection); err != nil {
					return err
				}
				completionErr = repo.CompleteQueryWithSnapshot(runCtx, running.ID, "result.png", "https://example.invalid/share",
					"remote answer", 1, 1, 12, 0, ResultModeNatural,
					json.RawMessage(`[{"link":"https://example.invalid"}]`), nil)
				_ = gdb.Callback().Update().Remove(callbackName)
				return completionErr
			},
			analyzeOverride: func(context.Context, int64) error {
				return errors.New("no successful query available")
			},
		}

		scheduler.executeTask(task)
		if failCompletion || !errors.Is(completionErr, forcedPersistenceErr) {
			t.Fatalf("final projection failure was not injected: hit=%v err=%v", !failCompletion, completionErr)
		}
		assertFailedClosed(query.ID)
		if askCalls != 1 {
			t.Fatalf("first execution Ask calls=%d, want 1", askCalls)
		}

		// A queued recovery pass may continue genuinely pending siblings, but
		// this failed-closed row must never reach the Ask runner again.
		scheduler.executeTask(task)
		if askCalls != 1 {
			t.Fatalf("result persistence failure resent natural query: Ask calls=%d", askCalls)
		}
	})

	t.Run("startup recovery", func(t *testing.T) {
		task, query := newQuery("natural startup recovery", QueryStatusRunning)
		debugSnapshot := &QuerySnapshot{
			QueryID: query.ID, TaskID: task.ID, Stage: "sent", Note: "dispatch started before process exit",
		}
		if err := gdb.Create(debugSnapshot).Error; err != nil {
			t.Fatal(err)
		}
		askCalls := 0
		scheduler := &Scheduler{
			repo: repo, log: zap.NewNop(), cfgCache: DefaultSchedulerConfig(),
			runQueryOverride: func(context.Context, *Task, *Query) error {
				askCalls++
				return nil
			},
			analyzeOverride: func(context.Context, int64) error {
				return errors.New("no successful query available")
			},
		}

		if outcome := scheduler.settleZombie(task.ID, true); outcome != settleResumed {
			t.Fatalf("startup settle outcome=%v, want settleResumed", outcome)
		}
		assertFailedClosed(query.ID)
		var snapshotCount int64
		if err := gdb.Model(&QuerySnapshot{}).Where("query_id = ?", query.ID).Count(&snapshotCount).Error; err != nil {
			t.Fatal(err)
		}
		if snapshotCount != 1 {
			t.Fatalf("startup recovery lost existing debug evidence: snapshots=%d", snapshotCount)
		}

		scheduler.executeTask(task)
		if askCalls != 0 {
			t.Fatalf("startup recovery resent natural query: Ask calls=%d", askCalls)
		}
	})
}
