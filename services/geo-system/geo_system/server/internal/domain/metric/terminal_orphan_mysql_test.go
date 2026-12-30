package metric

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"gorm.io/gorm"
)

func TestTerminalTaskOrphanRecoveryMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	repo := NewRepository(db)
	ctx := context.Background()
	account := &platformaccount.Account{TenantID: 0, IsPublicPool: 1, PlatformCode: "doubao", AccountName: "shared", CookiesCipher: "test", CredentialVersion: 1}
	if err := db.Create(account).Error; err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	newCase := func(tenantID int64, status, queryStatus, guidance string) (*Task, *Query) {
		t.Helper()
		task := &Task{TenantID: tenantID, Name: "orphan", BrandName: "brand", Platforms: "doubao", EvalKind: EvalKindUnbranded, Status: status, Stage: TaskStageAsking}
		if err := db.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
			t.Fatal(err)
		}
		question := &Question{TaskID: task.ID, TenantID: tenantID, Dimension: "visibility", Question: "which window?"}
		if err := db.Create(question).Error; err != nil {
			t.Fatal(err)
		}
		query := &Query{TaskID: task.ID, TenantID: tenantID, QuestionID: question.ID, AccountID: account.ID, PlatformCode: "doubao", Status: queryStatus, EvalKind: EvalKindUnbranded, ResultMode: ResultModeNatural, GuidanceBrandName: guidance}
		if queryStatus == QueryStatusRunning {
			query.StartedAt = &old
		}
		if err := db.Create(query).Error; err != nil {
			t.Fatal(err)
		}
		return task, query
	}

	naturalTask, natural := newCase(8501, TaskStatusFailed, QueryStatusRunning, "")
	_, pending := newCase(8501, TaskStatusFailed, QueryStatusPending, "")
	_, live := newCase(8501, TaskStatusRunning, QueryStatusRunning, "")
	_, guided := newCase(8502, TaskStatusCancelled, QueryStatusRunning, "brand")
	ids, err := repo.ListTerminalTaskOrphanQueryIDs(ctx, 95*time.Minute, 100)
	if err != nil || len(ids) != 2 || ids[0] != natural.ID || ids[1] != guided.ID {
		t.Fatalf("orphan candidates=%v err=%v", ids, err)
	}
	for _, id := range ids {
		changed, err := repo.FailTerminalTaskOrphanQuery(ctx, id, 95*time.Minute)
		if err != nil || !changed {
			t.Fatalf("close orphan %d: changed=%v err=%v", id, changed, err)
		}
		changed, err = repo.FailTerminalTaskOrphanQuery(ctx, id, 95*time.Minute)
		if err != nil || changed {
			t.Fatalf("duplicate close orphan %d: changed=%v err=%v", id, changed, err)
		}
	}
	for _, id := range []int64{natural.ID, guided.ID} {
		var stored Query
		if err := db.First(&stored, id).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Status != QueryStatusFailed || stored.CompletedAt == nil || !strings.Contains(stored.Error, "避免向平台重复发送") {
			t.Fatalf("query %d not fail-closed: %+v", id, stored)
		}
	}
	if n := snapshotCountForQuery(t, db, guided.ID); n != 1 {
		t.Fatalf("guided interruption snapshots=%d, want 1", n)
	}
	for _, q := range []struct {
		id     int64
		status string
	}{{pending.ID, QueryStatusPending}, {live.ID, QueryStatusRunning}} {
		var stored Query
		if err := db.First(&stored, q.id).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Status != q.status {
			t.Fatalf("query %d status=%s, want %s", q.id, stored.Status, q.status)
		}
	}
	if err := repo.SetQueryRunning(ctx, pending.ID); !errors.Is(err, ErrTaskNotRunning) {
		t.Fatalf("terminal parent dispatched pending query: %v", err)
	}
	if err := repo.SetQueryRunning(ctx, live.ID); err != nil {
		t.Fatalf("live query could not retain shared account after orphan cleanup: %v", err)
	}
	if naturalTask.Status != TaskStatusFailed {
		t.Fatal("test parent unexpectedly changed")
	}
}

func TestFailZombieClosesRunningChildrenAtomicallyMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	repo := NewRepository(db)
	task := &Task{TenantID: 8701, Name: "failed parent", BrandName: "brand", Platforms: "doubao", Status: TaskStatusRunning, Stage: TaskStageAsking}
	if err := db.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
		t.Fatal(err)
	}
	question := &Question{TaskID: task.ID, TenantID: task.TenantID, Dimension: "visibility", Question: "which window?"}
	if err := db.Create(question).Error; err != nil {
		t.Fatal(err)
	}
	queries := []*Query{
		{TaskID: task.ID, TenantID: task.TenantID, QuestionID: question.ID, PlatformCode: "doubao", AccountID: 701, Status: QueryStatusRunning, EvalKind: EvalKindUnbranded, GuidanceBrandName: "brand"},
		{TaskID: task.ID, TenantID: task.TenantID, QuestionID: question.ID, PlatformCode: "doubao", AccountID: 702, Status: QueryStatusRunning},
		{TaskID: task.ID, TenantID: task.TenantID, QuestionID: question.ID, PlatformCode: "doubao", AccountID: 703, Status: QueryStatusPending},
	}
	for _, q := range queries {
		if err := db.Create(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	changed, err := repo.FailZombie(context.Background(), task.ID, "task failed")
	if err != nil || !changed {
		t.Fatalf("fail task: changed=%v err=%v", changed, err)
	}
	changed, err = repo.FailZombie(context.Background(), task.ID, "duplicate")
	if err != nil || changed {
		t.Fatalf("duplicate task failure: changed=%v err=%v", changed, err)
	}
	var storedTask Task
	if err := db.First(&storedTask, task.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedTask.Status != TaskStatusFailed || storedTask.Error != "task failed" {
		t.Fatalf("task=%+v", storedTask)
	}
	for i, q := range queries {
		var stored Query
		if err := db.First(&stored, q.ID).Error; err != nil {
			t.Fatal(err)
		}
		want := QueryStatusFailed
		if i == 2 {
			want = QueryStatusPending
		}
		if stored.Status != want {
			t.Fatalf("query %d status=%s, want %s", q.ID, stored.Status, want)
		}
	}
	if n := snapshotCountForQuery(t, db, queries[0].ID); n != 1 {
		t.Fatalf("guided snapshot count=%d", n)
	}
}

func TestTerminalTaskOrphanRecoveryRacesCompletionMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	repo := NewRepository(db)
	old := time.Now().Add(-2 * time.Hour)
	task := &Task{TenantID: 8801, Name: "race", BrandName: "brand", Platforms: "doubao", Status: TaskStatusFailed}
	if err := db.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
		t.Fatal(err)
	}
	question := &Question{TaskID: task.ID, TenantID: task.TenantID, Question: "question"}
	if err := db.Create(question).Error; err != nil {
		t.Fatal(err)
	}
	query := &Query{TaskID: task.ID, TenantID: task.TenantID, QuestionID: question.ID, PlatformCode: "doubao", Status: QueryStatusRunning, StartedAt: &old}
	if err := db.Create(query).Error; err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, 2)
	for _, action := range []func() error{
		func() error {
			_, err := repo.FailTerminalTaskOrphanQuery(context.Background(), query.ID, 95*time.Minute)
			return err
		},
		func() error {
			return repo.SetQueryDone(context.Background(), query.ID, "", "", "late result", 0, 0, 1, 0)
		},
	} {
		wg.Add(1)
		go func(action func() error) {
			defer wg.Done()
			<-start
			errs <- action()
		}(action)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil && !errors.Is(err, ErrQueryStateConflict) {
			t.Fatalf("unexpected race error: %v", err)
		}
	}
	var stored Query
	if err := db.First(&stored, query.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != QueryStatusDone && stored.Status != QueryStatusFailed {
		t.Fatalf("query not terminal: %+v", stored)
	}
}

func TestFailZombieRollsBackWhenGuidedAuditFailsMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	repo := NewRepository(db)
	task := &Task{TenantID: 8901, Name: "rollback", BrandName: "brand", Platforms: "doubao", Status: TaskStatusRunning}
	if err := db.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
		t.Fatal(err)
	}
	question := &Question{TaskID: task.ID, TenantID: task.TenantID, Question: "question"}
	if err := db.Create(question).Error; err != nil {
		t.Fatal(err)
	}
	query := &Query{TaskID: task.ID, TenantID: task.TenantID, QuestionID: question.ID, PlatformCode: "doubao", Status: QueryStatusRunning, EvalKind: EvalKindUnbranded, GuidanceBrandName: "brand"}
	if err := db.Create(query).Error; err != nil {
		t.Fatal(err)
	}
	forced := errors.New("forced guided audit failure")
	const callback = "test:fail-guided-audit"
	if err := db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Table == "metric_guided_snapshots" {
			tx.AddError(forced)
		}
	}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Callback().Create().Remove(callback) }()
	changed, err := repo.FailZombie(context.Background(), task.ID, "failed")
	if changed || !errors.Is(err, forced) {
		t.Fatalf("failure should roll back: changed=%v err=%v", changed, err)
	}
	var storedTask Task
	var storedQuery Query
	if err := db.First(&storedTask, task.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&storedQuery, query.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedTask.Status != TaskStatusRunning || storedQuery.Status != QueryStatusRunning || snapshotCountForQuery(t, db, query.ID) != 0 {
		t.Fatalf("partial failure escaped transaction: task=%s query=%s", storedTask.Status, storedQuery.Status)
	}
}
