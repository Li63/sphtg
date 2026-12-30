package metric

import (
	"context"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"gorm.io/gorm"
)

func TestParkClaimedBeforeAskMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	ctx := context.Background()
	repo := NewRepository(db)
	org := &tenant.Organization{ID: 8291, Name: "park-fixture", OrgType: "enterprise", Status: 1, MetricEnabled: 1}
	if err := db.Create(org).Error; err != nil {
		t.Fatal(err)
	}
	account := &platformaccount.Account{TenantID: org.ID, PlatformCode: "doubao", AccountName: "park-account", Status: platformaccount.StatusHealthy}
	if err := db.Create(account).Error; err != nil {
		t.Fatal(err)
	}
	task := &Task{TenantID: org.ID, Name: "park-before-send", Platforms: "doubao", Status: TaskStatusQueued}
	if err := db.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
		t.Fatal(err)
	}
	question := &Question{TaskID: task.ID, TenantID: org.ID, Dimension: "test", Question: "ask once"}
	if err := db.Create(question).Error; err != nil {
		t.Fatal(err)
	}
	query := &Query{TaskID: task.ID, TenantID: org.ID, QuestionID: question.ID, PlatformCode: "doubao", AccountID: account.ID, Status: QueryStatusPending}
	if err := db.Create(query).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.EnsureQueryWaiter(ctx, query.ID); err != nil {
		t.Fatal(err)
	}
	limits := QueryDispatchLimits{Global: 8, Tenant: 4, Proxy: 2}
	claim, err := repo.TryClaimQuery(ctx, query.ID, account.ID, 0, "owner-one", limits)
	if err != nil || !claim.Claimed {
		t.Fatalf("claim: %+v %v", claim, err)
	}
	// TryClaimQuery already marks the row running. MySQL started_at has
	// second precision, so repeated immediate SetQueryRunning calls can be
	// no-op updates; they must not be mistaken for manual account occupancy.
	for i := 0; i < 3; i++ {
		if err := repo.SetQueryRunning(ctx, query.ID); err != nil {
			t.Fatalf("dispatcher running idempotency attempt %d: %v", i+1, err)
		}
	}
	parked, err := repo.ParkClaimedBeforeAsk(ctx, query.ID, "owner-one", time.Now().Add(time.Minute))
	if err != nil || !parked {
		t.Fatalf("park before Ask: %v %v", parked, err)
	}
	var pending Query
	if err := db.First(&pending, query.ID).Error; err != nil {
		t.Fatal(err)
	}
	if pending.Status != QueryStatusPending || pending.DispatchOwner != "" || pending.StartedAt != nil {
		t.Fatalf("unsent query was not returned to persistent queue: %+v", pending)
	}
	var waiter QueryWaiter
	if err := db.Where("query_id = ?", query.ID).Take(&waiter).Error; err != nil {
		t.Fatal(err)
	}
	if waiter.NextEligibleAt == nil || waiter.WaitReason != "account_busy" {
		t.Fatalf("account wait missing: %+v", waiter)
	}
	if err := db.Model(&QueryWaiter{}).Where("query_id = ?", query.ID).Update("next_eligible_at", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	claim, err = repo.TryClaimQuery(ctx, query.ID, account.ID, 0, "owner-two", limits)
	if err != nil || !claim.Claimed {
		t.Fatalf("reclaim: %+v %v", claim, err)
	}
	if err := repo.RecordQueryDispatchEngine(ctx, query.ID, "owner-two", "python", "executor-one", account.CredentialVersion); err != nil {
		t.Fatal(err)
	}
	parked, err = repo.ParkClaimedBeforeAsk(ctx, query.ID, "owner-two", time.Now().Add(time.Minute))
	if err != nil || parked {
		t.Fatalf("already selected engine may not be replayed: %v %v", parked, err)
	}
	var running Query
	if err := db.First(&running, query.ID).Error; err != nil {
		t.Fatal(err)
	}
	if running.Status != QueryStatusRunning || running.DispatchOwner != "owner-two" {
		t.Fatalf("selected engine lease changed: %+v", running)
	}
}
