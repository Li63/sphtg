package metric_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/metric"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

// These tests intentionally use MySQL because SELECT ... FOR UPDATE and the
// concurrent pending CAS are production semantics. Set TEST_MYSQL_ADMIN_DSN;
// openGuidedMetricMySQL creates and drops an isolated migrated database.
func TestEnqueueQueuedWithQueriesAndHookIsAtomic(t *testing.T) {
	gdb := openGuidedMetricMySQL(t)
	repo := metric.NewRepository(gdb)
	ctx := context.Background()

	createFixture := func(t *testing.T, tenantID int64, name string) (*metric.Task, *metric.Query) {
		t.Helper()
		if err := gdb.Exec(`INSERT INTO organizations
			(id, name, display_name, description, cert_status, cert_payload)
			VALUES (?, ?, ?, '', 'verified', '{}')`, tenantID, name+"-org", name).Error; err != nil {
			t.Fatalf("create organization: %v", err)
		}
		task := &metric.Task{
			TenantID: tenantID, Name: name, BrandName: name, Platforms: "doubao",
			EvalKind: metric.EvalKindUnbranded, Status: metric.TaskStatusPending,
		}
		if err := gdb.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
			t.Fatalf("create task: %v", err)
		}
		question := &metric.Question{
			TaskID: task.ID, TenantID: tenantID, Position: 0,
			Dimension: "口碑评价", Question: "测试问题", CreatedAt: time.Now(),
		}
		if err := gdb.Create(question).Error; err != nil {
			t.Fatalf("create question: %v", err)
		}
		query := &metric.Query{
			TaskID: task.ID, TenantID: tenantID, QuestionID: question.ID,
			PlatformCode: "doubao", AccountID: 0, ProxyID: 0,
			Status: metric.QueryStatusSkipped, EvalKind: metric.EvalKindUnbranded,
			ResultMode: metric.ResultModeNatural, Error: "fixture", CreatedAt: time.Now(),
		}
		return task, query
	}

	t.Run("hook failure rolls back task and queries", func(t *testing.T) {
		task, query := createFixture(t, 48101, "hook-rollback")
		var calls atomic.Int64
		wantErr := errors.New("billing failed")
		err := repo.EnqueueQueuedWithQueriesAndHook(ctx, task.TenantID, task.ID, []*metric.Query{query}, func(tx *gorm.DB) error {
			calls.Add(1)
			if err := tx.Model(&metric.Task{}).Where("id = ?", task.ID).Update("error", "provisional billing write").Error; err != nil {
				return err
			}
			return wantErr
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("enqueue error = %v, want %v", err, wantErr)
		}
		if calls.Load() != 1 {
			t.Fatalf("hook calls = %d, want 1", calls.Load())
		}
		var stored metric.Task
		if err := gdb.First(&stored, task.ID).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Status != metric.TaskStatusPending {
			t.Fatalf("task status = %q, want pending", stored.Status)
		}
		if stored.Error != "" {
			t.Fatalf("hook write was not rolled back: task error = %q", stored.Error)
		}
		if got := countRows(t, gdb, &metric.Query{}, "task_id = ?", task.ID); got != 0 {
			t.Fatalf("query count = %d, want 0", got)
		}
	})

	t.Run("platform snapshot rolls back with billing failure", func(t *testing.T) {
		task, query := createFixture(t, 48105, "platform-rollback")
		if err := gdb.Model(task).Update("platforms", "doubao,deepseek").Error; err != nil {
			t.Fatal(err)
		}
		wantErr := errors.New("billing failed")
		err := repo.EnqueueQueuedWithQueriesAndHookForPlatforms(ctx, task.TenantID, task.ID, "doubao", []*metric.Query{query},
			func(*gorm.DB) error { return wantErr })
		if !errors.Is(err, wantErr) {
			t.Fatalf("enqueue error = %v, want %v", err, wantErr)
		}
		var stored metric.Task
		if err := gdb.First(&stored, task.ID).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Status != metric.TaskStatusPending || stored.Platforms != "doubao,deepseek" {
			t.Fatalf("platform snapshot survived failed billing: status=%q platforms=%q", stored.Status, stored.Platforms)
		}
		if got := countRows(t, gdb, &metric.Query{}, "task_id = ?", task.ID); got != 0 {
			t.Fatalf("query count = %d, want 0", got)
		}
	})

	t.Run("platform snapshot commits with queries", func(t *testing.T) {
		task, query := createFixture(t, 48106, "platform-commit")
		if err := gdb.Model(task).Update("platforms", "doubao,deepseek").Error; err != nil {
			t.Fatal(err)
		}
		if err := repo.EnqueueQueuedWithQueriesAndHookForPlatforms(ctx, task.TenantID, task.ID, "doubao", []*metric.Query{query}, nil); err != nil {
			t.Fatalf("enqueue runnable platform: %v", err)
		}
		var stored metric.Task
		if err := gdb.First(&stored, task.ID).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Status != metric.TaskStatusQueued || stored.Platforms != "doubao" {
			t.Fatalf("platform snapshot missing from queued task: status=%q platforms=%q", stored.Status, stored.Platforms)
		}
		if got := countRows(t, gdb, &metric.Query{}, "task_id = ?", task.ID); got != 1 {
			t.Fatalf("query count = %d, want 1", got)
		}
	})

	t.Run("second start does not execute hook", func(t *testing.T) {
		task, query := createFixture(t, 48102, "single-winner")
		var firstCalls atomic.Int64
		if err := repo.EnqueueQueuedWithQueriesAndHook(ctx, task.TenantID, task.ID, []*metric.Query{query}, func(*gorm.DB) error {
			firstCalls.Add(1)
			return nil
		}); err != nil {
			t.Fatalf("first enqueue: %v", err)
		}
		if firstCalls.Load() != 1 {
			t.Fatalf("first hook calls = %d, want 1", firstCalls.Load())
		}

		var secondCalls atomic.Int64
		err := repo.EnqueueQueuedWithQueriesAndHook(ctx, task.TenantID, task.ID, []*metric.Query{query}, func(*gorm.DB) error {
			secondCalls.Add(1)
			return nil
		})
		if err == nil {
			t.Fatal("second enqueue unexpectedly succeeded")
		}
		if secondCalls.Load() != 0 {
			t.Fatalf("second hook calls = %d, want 0", secondCalls.Load())
		}
		if got := countRows(t, gdb, &metric.Query{}, "task_id = ?", task.ID); got != 1 {
			t.Fatalf("query count = %d, want 1", got)
		}
	})

	t.Run("concurrent starts have one billing winner", func(t *testing.T) {
		task, query := createFixture(t, 48103, "concurrent-winner")
		firstQuery, secondQuery := *query, *query
		var calls atomic.Int64
		hookEntered := make(chan struct{})
		releaseHook := make(chan struct{})
		firstDone := make(chan error, 1)
		go func() {
			firstDone <- repo.EnqueueQueuedWithQueriesAndHook(ctx, task.TenantID, task.ID, []*metric.Query{&firstQuery}, func(*gorm.DB) error {
				calls.Add(1)
				close(hookEntered)
				<-releaseHook
				return nil
			})
		}()
		select {
		case <-hookEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("first enqueue did not reach hook")
		}

		secondDone := make(chan error, 1)
		go func() {
			secondDone <- repo.EnqueueQueuedWithQueriesAndHook(ctx, task.TenantID, task.ID, []*metric.Query{&secondQuery}, func(*gorm.DB) error {
				calls.Add(1)
				return nil
			})
		}()
		// Keep the winner transaction open briefly so the second connection reaches
		// the production row-lock/CAS path instead of merely observing queued later.
		time.Sleep(100 * time.Millisecond)
		close(releaseHook)
		if err := <-firstDone; err != nil {
			t.Fatalf("first concurrent enqueue: %v", err)
		}
		if err := <-secondDone; err == nil {
			t.Fatal("second concurrent enqueue unexpectedly succeeded")
		}
		if calls.Load() != 1 {
			t.Fatalf("billing hook calls = %d, want 1", calls.Load())
		}
	})

	t.Run("manual account lease keeps paid task queued", func(t *testing.T) {
		task, query := createFixture(t, 48104, "manual-lease")
		account := &platformaccount.Account{
			TenantID: task.TenantID, PlatformCode: "doubao", AccountName: "manual-busy",
			CookiesCipher: "fixture", Status: platformaccount.StatusHealthy,
		}
		if err := gdb.Create(account).Error; err != nil {
			t.Fatalf("create account: %v", err)
		}
		query.AccountID = account.ID
		query.Status = metric.QueryStatusPending
		query.Error = ""
		session := &metric.LoginSession{
			TenantID: task.TenantID, PlatformCode: "doubao", TargetAccountID: account.ID,
			Status: metric.LoginStatusWaiting, Phase: metric.LoginPhaseManualBrowse,
			ExpiresAt: time.Now().Add(10 * time.Minute), CreatedBy: 1,
		}
		if err := gdb.Create(session).Error; err != nil {
			t.Fatalf("create manual session: %v", err)
		}
		var calls atomic.Int64
		if err := repo.EnqueueQueuedWithQueriesAndHook(ctx, task.TenantID, task.ID, []*metric.Query{query}, func(*gorm.DB) error {
			calls.Add(1)
			return nil
		}); err != nil {
			t.Fatalf("enqueue while manual session active: %v", err)
		}
		if calls.Load() != 1 {
			t.Fatalf("billing hook calls = %d, want 1", calls.Load())
		}
		var storedTask metric.Task
		if err := gdb.First(&storedTask, task.ID).Error; err != nil {
			t.Fatal(err)
		}
		if storedTask.Status != metric.TaskStatusQueued {
			t.Fatalf("task status = %q, want queued", storedTask.Status)
		}
		if err := gdb.Model(&metric.Task{}).Where("id = ?", task.ID).
			Update("status", metric.TaskStatusRunning).Error; err != nil {
			t.Fatal(err)
		}
		if err := repo.SetQueryRunning(ctx, query.ID); !errors.Is(err, metric.ErrAccountManualBrowsing) {
			t.Fatalf("running query error = %v, want manual lease contention", err)
		}
	})
}
