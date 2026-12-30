package metric

import (
	"context"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"gorm.io/gorm"
)

func TestFailedPendingWaiterDoesNotBlockAccountFIFO_MySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	ctx := context.Background()
	repo := NewRepository(db)
	org := &tenant.Organization{ID: 8201, Name: "waiter-fixture", OrgType: "enterprise", Status: 1, MetricEnabled: 1}
	if err := db.Create(org).Error; err != nil {
		t.Fatal(err)
	}
	account := &platformaccount.Account{TenantID: org.ID, PlatformCode: "doubao", AccountName: "fifo-test", Status: platformaccount.StatusHealthy}
	if err := db.Create(account).Error; err != nil {
		t.Fatal(err)
	}
	makeQuery := func(name string) *Query {
		t.Helper()
		task := &Task{TenantID: org.ID, Name: name, Platforms: "doubao", Status: TaskStatusQueued}
		if err := db.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
			t.Fatal(err)
		}
		question := &Question{TaskID: task.ID, TenantID: org.ID, Dimension: "test", Question: name}
		if err := db.Create(question).Error; err != nil {
			t.Fatal(err)
		}
		query := &Query{TaskID: task.ID, TenantID: org.ID, QuestionID: question.ID,
			PlatformCode: "doubao", AccountID: account.ID, Status: QueryStatusPending}
		if err := db.Create(query).Error; err != nil {
			t.Fatal(err)
		}
		if err := repo.EnsureQueryWaiter(ctx, query.ID); err != nil {
			t.Fatal(err)
		}
		return query
	}
	first := makeQuery("first")
	second := makeQuery("second")
	if err := repo.SetQueryFailedWithDiagnostics(ctx, first.ID, "route unavailable", "", "proxy_check", "route_unavailable", "not_started"); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&QueryWaiter{}).Where("query_id = ?", first.ID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("failed pending query retained %d FIFO waiters", count)
	}
	// Simulate a stale row left by an older process. Admission must ignore it
	// even before the periodic cleanup runs.
	stale := &QueryWaiter{QueryID: first.ID, TaskID: first.TaskID, TenantID: org.ID,
		AccountID: account.ID, WaitReason: "account_busy", WaitingSince: time.Now().Add(-time.Hour)}
	if err := db.Create(stale).Error; err != nil {
		t.Fatal(err)
	}
	// Interactive login is not a manual-browse phase, but SetQueryRunning
	// rejects it. Admission must hold the query pending using the same rule.
	login := &LoginSession{TenantID: org.ID, PlatformCode: "doubao", TargetAccountID: account.ID,
		Status: LoginStatusWaiting, Phase: LoginPhaseInteractiveLogin,
		ExpiresAt: time.Now().Add(10 * time.Minute), CreatedBy: 1}
	if err := db.Create(login).Error; err != nil {
		t.Fatal(err)
	}
	limits := QueryDispatchLimits{Global: 8, Tenant: 4, Proxy: 2}
	claim, err := repo.TryClaimQuery(ctx, second.ID, second.AccountID, second.ProxyID, "test-owner", limits)
	if err != nil {
		t.Fatal(err)
	}
	if claim.Claimed || claim.WaitReason != "manual_session" {
		t.Fatalf("active interactive login claimed query: %+v", claim)
	}
	var pending Query
	if err := db.First(&pending, second.ID).Error; err != nil {
		t.Fatal(err)
	}
	if pending.Status != QueryStatusPending {
		t.Fatalf("query status %q, want pending while login occupies account", pending.Status)
	}
	if err := db.Model(login).Update("status", LoginStatusSuccess).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.WakeAccountWaiter(ctx, account.ID); err != nil {
		t.Fatal(err)
	}
	claim, err = repo.TryClaimQuery(ctx, second.ID, second.AccountID, second.ProxyID, "test-owner", limits)
	if err != nil {
		t.Fatal(err)
	}
	if !claim.Claimed {
		t.Fatalf("valid second query blocked by stale first waiter: %+v", claim)
	}
	removed, err := repo.CleanupInvalidQueryWaiters(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("cleanup removed %d rows, want 1 stale row", removed)
	}
	// A stale route-preparation error from another scheduler must not close an
	// already claimed query or erase its owner while Ask may be in progress.
	closed, err := repo.FailPendingBeforeDispatch(ctx, second.ID, second.AccountID, second.ProxyID, "stale route error")
	if err != nil || closed {
		t.Fatalf("pre-dispatch failure closed claimed query: closed=%v err=%v", closed, err)
	}
	var running Query
	if err := db.First(&running, second.ID).Error; err != nil {
		t.Fatal(err)
	}
	if running.Status != QueryStatusRunning || running.DispatchOwner != "test-owner" {
		t.Fatalf("claimed query changed by stale route error: status=%q owner=%q", running.Status, running.DispatchOwner)
	}
	third := makeQuery("third")
	closed, err = repo.FailPendingBeforeDispatch(ctx, third.ID, third.AccountID, third.ProxyID, "route unavailable")
	if err != nil || !closed {
		t.Fatalf("pending route failure did not close query: closed=%v err=%v", closed, err)
	}
	if err := db.Model(&QueryWaiter{}).Where("query_id = ?", third.ID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("route failure left %d FIFO waiters", count)
	}
}
