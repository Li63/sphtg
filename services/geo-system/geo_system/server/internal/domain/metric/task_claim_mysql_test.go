package metric

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"gorm.io/gorm"
)

// TestClaimQueuedTaskHasOneWinnerMySQL models two scheduler processes that
// fetched the same queued candidate. Only the database CAS winner may dispatch
// executeTask. It also locks the stale-poll race where another worker has moved
// scheduled_at into the future before this worker reaches the claim.
func TestClaimQueuedTaskHasOneWinnerMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	ctx := context.Background()

	org := &tenant.Organization{
		Name: "metric task claim", DisplayName: "metric task claim",
		OrgType: "enterprise", MetricEnabled: 1, Status: 1,
	}
	if err := db.Create(org).Error; err != nil {
		t.Fatalf("create organization: %v", err)
	}

	newQueuedTask := func(name string, scheduledAt *time.Time) *Task {
		t.Helper()
		task := &Task{
			TenantID: org.ID, Name: name, BrandName: "claim",
			Platforms: "doubao", QuestionCount: 1, EvalKind: EvalKindUnbranded,
			Status: TaskStatusQueued, Stage: TaskStageAsking, ScheduledAt: scheduledAt,
		}
		if err := db.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
			t.Fatalf("create task: %v", err)
		}
		return task
	}

	due := time.Now().Add(-time.Minute)
	task := newQueuedTask("single winner", &due)
	repositories := []*Repository{
		NewRepository(db.Session(&gorm.Session{NewDB: true})),
		NewRepository(db.Session(&gorm.Session{NewDB: true})),
	}
	start := make(chan struct{})
	results := make(chan bool, len(repositories))
	errs := make(chan error, len(repositories))
	var wg sync.WaitGroup
	for _, repo := range repositories {
		wg.Add(1)
		go func(repo *Repository) {
			defer wg.Done()
			<-start
			claimed, err := repo.ClaimQueuedTask(ctx, task.ID)
			results <- claimed
			errs <- err
		}(repo)
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)

	winners := 0
	for claimed := range results {
		if claimed {
			winners++
		}
	}
	for err := range errs {
		if err != nil {
			t.Fatalf("claim queued task: %v", err)
		}
	}
	if winners != 1 {
		t.Fatalf("claim winners=%d, want exactly 1", winners)
	}
	var stored Task
	if err := db.First(&stored, task.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != TaskStatusRunning || stored.Stage != TaskStageAsking ||
		stored.Progress != 5 || stored.StartedAt == nil {
		t.Fatalf("claimed task state=%+v", stored)
	}

	// A candidate may have been read as due before account contention requeued
	// it. Claim must repeat scheduled_at in the CAS instead of trusting the old
	// in-memory snapshot.
	future := time.Now().Add(time.Hour)
	deferred := newQueuedTask("deferred after stale poll", nil)
	if err := db.Model(&Task{}).Where("id = ?", deferred.ID).Update("scheduled_at", future).Error; err != nil {
		t.Fatal(err)
	}
	claimed, err := NewRepository(db).ClaimQueuedTask(ctx, deferred.ID)
	if err != nil {
		t.Fatal(err)
	}
	if claimed {
		t.Fatal("future scheduled task was claimed from a stale due-task snapshot")
	}

	// A stale candidate must also respect a tenant capability change made after
	// polling but before claim.
	disabled := newQueuedTask("disabled after stale poll", nil)
	if err := db.Model(&tenant.Organization{}).Where("id = ?", org.ID).Update("metric_enabled", 0).Error; err != nil {
		t.Fatal(err)
	}
	claimed, err = NewRepository(db).ClaimQueuedTask(ctx, disabled.ID)
	if err != nil {
		t.Fatal(err)
	}
	if claimed {
		t.Fatal("task was claimed after tenant metric capability was disabled")
	}
}
