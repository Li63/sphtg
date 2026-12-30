package metric

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"gorm.io/gorm"
)

// Production had three task/account lanes where a later query's waiter was
// older than the task head's waiter. Neither could be admitted until both
// candidate scanning and account FIFO agreed on which query was eligible.
func TestInvertedTaskWaitersRecoverWithoutReplayingQueriesMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	ctx := context.Background()
	repos := []*Repository{NewRepository(db), NewRepository(db.Session(&gorm.Session{NewDB: true}))}
	org := &tenant.Organization{ID: 8451, Name: "inverted-fifo-fixture", OrgType: "enterprise", Status: 1, MetricEnabled: 1}
	if err := db.Create(org).Error; err != nil {
		t.Fatal(err)
	}
	type lane struct {
		account *platformaccount.Account
		first   *Query
		later   *Query
	}
	lanes := make([]lane, 0, 3)
	for i := 0; i < 3; i++ {
		account := &platformaccount.Account{TenantID: org.ID, PlatformCode: "deepseek",
			AccountName: fmt.Sprintf("account-%d", i), Status: platformaccount.StatusHealthy}
		if err := db.Create(account).Error; err != nil {
			t.Fatal(err)
		}
		task := &Task{TenantID: org.ID, Name: fmt.Sprintf("inverted-%d", i), Platforms: "deepseek", Status: TaskStatusWaitingAccount}
		if err := db.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
			t.Fatal(err)
		}
		makeQuery := func(text string) *Query {
			t.Helper()
			question := &Question{TaskID: task.ID, TenantID: org.ID, Dimension: "test", Question: text}
			if err := db.Create(question).Error; err != nil {
				t.Fatal(err)
			}
			query := &Query{TaskID: task.ID, TenantID: org.ID, QuestionID: question.ID,
				PlatformCode: "deepseek", AccountID: account.ID, Status: QueryStatusPending}
			if err := db.Create(query).Error; err != nil {
				t.Fatal(err)
			}
			return query
		}
		first, later := makeQuery("first"), makeQuery("later")
		future := time.Now().Add(time.Hour)
		for _, row := range []QueryWaiter{
			{QueryID: first.ID, TaskID: task.ID, TenantID: org.ID, AccountID: account.ID,
				WaitReason: "account_busy", WaitingSince: time.Now().Add(-3 * time.Hour), NextEligibleAt: &future},
			{QueryID: later.ID, TaskID: task.ID, TenantID: org.ID, AccountID: account.ID,
				WaitReason: "account_busy", WaitingSince: time.Now().Add(-4 * time.Hour)},
		} {
			if err := db.Create(&row).Error; err != nil {
				t.Fatal(err)
			}
		}
		lanes = append(lanes, lane{account: account, first: first, later: later})
	}

	for _, lane := range lanes {
		if err := repos[0].WakeAccountWaiter(ctx, lane.account.ID); err != nil {
			t.Fatal(err)
		}
		var firstWaiter QueryWaiter
		if err := db.Where("query_id = ?", lane.first.ID).Take(&firstWaiter).Error; err != nil {
			t.Fatal(err)
		}
		if firstWaiter.NextEligibleAt != nil {
			t.Fatalf("task head %d was not woken", lane.first.ID)
		}
	}
	heads, err := repos[0].ListDispatchHeads(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(heads) != len(lanes) {
		t.Fatalf("candidate count = %d, want %d", len(heads), len(lanes))
	}
	for i, head := range heads {
		if head.ID != lanes[i].first.ID {
			t.Fatalf("candidate %d = %d, want task head %d", i, head.ID, lanes[i].first.ID)
		}
	}
	shown, err := repos[0].ListQueriesByTask(ctx, lanes[0].first.TaskID)
	if err != nil || len(shown) != 2 {
		t.Fatalf("task detail queries = %d, want 2: %v", len(shown), err)
	}
	if shown[0].WaitReason != "account_busy" || shown[0].QueuePosition != 1 ||
		shown[1].WaitReason != "" || shown[1].QueuePosition != 0 {
		t.Fatalf("task detail exposed a future waiter as account queue head: %+v %+v", shown[0], shown[1])
	}
	alerts, err := repos[0].ListLongAccountWaiters(ctx, 20)
	if err != nil || len(alerts) != len(lanes) {
		t.Fatalf("long-wait alert count = %d, want %d: %v", len(alerts), len(lanes), err)
	}
	for i, alert := range alerts {
		if alert.QueryID != lanes[i].first.ID {
			t.Fatalf("alert %d names future waiter %d", i, alert.QueryID)
		}
	}
	limits := QueryDispatchLimits{Global: 8, Tenant: 4, Proxy: 2}
	blocked, err := repos[1].TryClaimQuery(ctx, lanes[0].later.ID, lanes[0].account.ID, 0, "premature", limits)
	if err != nil || blocked.Claimed {
		t.Fatalf("future query bypassed task head: %+v %v", blocked, err)
	}
	removed, err := repos[0].CleanupInvalidQueryWaiters(ctx)
	if err != nil || removed != 2 {
		t.Fatalf("future waiter cleanup = %d, want 2: %v", removed, err)
	}
	for i, lane := range lanes {
		owner := fmt.Sprintf("head-%d", i)
		claim, err := repos[i%2].TryClaimQuery(ctx, lane.first.ID, lane.account.ID, 0, owner, limits)
		if err != nil || !claim.Claimed {
			t.Fatalf("task head %d could not run: %+v %v", lane.first.ID, claim, err)
		}
		if err := repos[0].EnsureQueryWaiter(ctx, lane.later.ID); err != nil {
			t.Fatal(err)
		}
		var count int64
		if err := db.Model(&QueryWaiter{}).Where("query_id = ?", lane.later.ID).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("future query %d entered FIFO while predecessor owns it: count=%d err=%v", lane.later.ID, count, err)
		}
		if err := repos[0].SetQueryFailedWithDiagnostics(ctx, lane.first.ID, "fixture", "", "browser_execution", "unclassified", "not_started"); err != nil {
			t.Fatal(err)
		}
		if ok, err := repos[0].ReleaseTerminalDispatch(ctx, lane.first.ID, owner); err != nil || !ok {
			t.Fatalf("release completed head %d: ok=%v err=%v", lane.first.ID, ok, err)
		}
		if err := repos[0].EnsureQueryWaiter(ctx, lane.later.ID); err != nil {
			t.Fatal(err)
		}
		claim, err = repos[1].TryClaimQuery(ctx, lane.later.ID, lane.account.ID, 0, "successor", limits)
		if err != nil || !claim.Claimed {
			t.Fatalf("successor %d did not advance: %+v %v", lane.later.ID, claim, err)
		}
		var original Query
		if err := db.First(&original, lane.first.ID).Error; err != nil {
			t.Fatal(err)
		}
		if original.Status != QueryStatusFailed || original.DispatchOwner != "" {
			t.Fatalf("terminal query %d was replayed: status=%q owner=%q", original.ID, original.Status, original.DispatchOwner)
		}
	}
}

func TestWaiterCleanupDoesNotReplayUnknownQueryMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	ctx := context.Background()
	repo := NewRepository(db)
	org := &tenant.Organization{ID: 8452, Name: "terminal-waiter-fixture", OrgType: "enterprise", Status: 1, MetricEnabled: 1}
	if err := db.Create(org).Error; err != nil {
		t.Fatal(err)
	}
	account := &platformaccount.Account{TenantID: org.ID, PlatformCode: "deepseek", AccountName: "unknown", Status: platformaccount.StatusHealthy}
	if err := db.Create(account).Error; err != nil {
		t.Fatal(err)
	}
	task := &Task{TenantID: org.ID, Name: "unknown stays terminal", Platforms: "deepseek", Status: TaskStatusWaitingAccount}
	if err := db.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
		t.Fatal(err)
	}
	question := &Question{TaskID: task.ID, TenantID: org.ID, Dimension: "test", Question: "unknown send"}
	if err := db.Create(question).Error; err != nil {
		t.Fatal(err)
	}
	query := &Query{TaskID: task.ID, TenantID: org.ID, QuestionID: question.ID, PlatformCode: "deepseek",
		AccountID: account.ID, Status: QueryStatusFailed, DispatchState: "unknown", Error: "send status unknown"}
	if err := db.Create(query).Error; err != nil {
		t.Fatal(err)
	}
	waiter := &QueryWaiter{QueryID: query.ID, TaskID: task.ID, TenantID: org.ID, AccountID: account.ID,
		WaitReason: "account_busy", WaitingSince: time.Now().Add(-3 * time.Hour)}
	if err := db.Create(waiter).Error; err != nil {
		t.Fatal(err)
	}
	removed, err := repo.CleanupInvalidQueryWaiters(ctx)
	if err != nil || removed != 1 {
		t.Fatalf("terminal waiter cleanup = %d, want 1: %v", removed, err)
	}
	var persisted Query
	if err := db.First(&persisted, query.ID).Error; err != nil {
		t.Fatal(err)
	}
	if persisted.Status != QueryStatusFailed || persisted.DispatchState != "unknown" || persisted.Error != query.Error {
		t.Fatalf("unknown send was changed: %+v", persisted)
	}
	heads, err := repo.ListDispatchHeads(ctx, 10)
	if err != nil || len(heads) != 0 {
		t.Fatalf("terminal query became dispatchable: heads=%d err=%v", len(heads), err)
	}
}
