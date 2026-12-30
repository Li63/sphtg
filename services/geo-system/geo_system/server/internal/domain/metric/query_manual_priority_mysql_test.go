package metric

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"gorm.io/gorm"
)

func TestOperatorManualSessionParksUnsentQueryMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	ctx := context.Background()
	repo := NewRepository(db)
	org := &tenant.Organization{ID: 8391, Name: "manual-priority", OrgType: "enterprise", Status: 1, MetricEnabled: 1}
	if err := db.Create(org).Error; err != nil {
		t.Fatal(err)
	}
	account := &platformaccount.Account{TenantID: org.ID, PlatformCode: "doubao", AccountName: "manual-priority", Status: platformaccount.StatusHealthy}
	if err := db.Create(account).Error; err != nil {
		t.Fatal(err)
	}
	task := &Task{TenantID: org.ID, Name: "manual-priority", Platforms: "doubao", Status: TaskStatusQueued}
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
		t.Fatalf("first claim: %+v %v", claim, err)
	}
	manual := &LoginSession{TenantID: org.ID, PlatformCode: "doubao", AccountID: account.ID,
		TargetAccountID: account.ID, Status: LoginStatusWaiting, Phase: LoginPhaseManualBrowse,
		ExpiresAt: time.Now().Add(time.Minute)}
	if err := db.Create(manual).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordQueryDispatchEngine(ctx, query.ID, "owner-one", "python", "executor-one", account.CredentialVersion); !errors.Is(err, ErrAccountManualBrowsing) {
		t.Fatalf("manual session should block engine selection: %v", err)
	}
	parked, err := repo.ParkClaimedBeforeAsk(ctx, query.ID, "owner-one", time.Now().Add(time.Minute))
	if err != nil || !parked {
		t.Fatalf("park unsent query: %v %v", parked, err)
	}
	if err := db.Model(&QueryWaiter{}).Where("query_id = ?", query.ID).Update("next_eligible_at", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	claim, err = repo.TryClaimQuery(ctx, query.ID, account.ID, 0, "owner-two", limits)
	if err != nil || claim.Claimed || claim.WaitReason != "manual_session" {
		t.Fatalf("claim during manual session: %+v %v", claim, err)
	}
	if err := db.Model(manual).Update("status", LoginStatusCancelled).Error; err != nil {
		t.Fatal(err)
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
	second := &LoginSession{TenantID: org.ID, PlatformCode: "doubao", AccountID: account.ID,
		TargetAccountID: account.ID, Status: LoginStatusWaiting, Phase: LoginPhaseManualBrowse,
		ExpiresAt: time.Now().Add(time.Minute)}
	if err := db.Create(second).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.SetQueryRunningWithOwner(ctx, query.ID, "owner-two"); err != nil {
		t.Fatalf("dispatched owner should continue beside manual window: %v", err)
	}
	if err := repo.SetQueryRunningWithOwner(ctx, query.ID, "wrong-owner"); err == nil {
		t.Fatal("another worker continued existing lease")
	}
	if err := repo.ResetDispatchEngineAfterVerifiedUnsent(ctx, query.ID, "owner-two", "unknown"); err == nil {
		t.Fatal("unknown send state reset the dispatch engine")
	}
	if err := repo.ResetDispatchEngineAfterVerifiedUnsent(ctx, query.ID, "owner-two", "not_started"); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetQueryRunningWithOwner(ctx, query.ID, "owner-two"); !errors.Is(err, ErrAccountManualBrowsing) {
		t.Fatalf("confirmed unsent retry must wait for manual window: %v", err)
	}
	parked, err = repo.ParkClaimedBeforeAsk(ctx, query.ID, "owner-two", time.Now().Add(time.Minute))
	if err != nil || !parked {
		t.Fatalf("park confirmed unsent retry: %v %v", parked, err)
	}
	if err := db.Model(second).Update("status", LoginStatusCancelled).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&QueryWaiter{}).Where("query_id = ?", query.ID).Update("next_eligible_at", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	claim, err = repo.TryClaimQuery(ctx, query.ID, account.ID, 0, "owner-three", limits)
	if err != nil || !claim.Claimed {
		t.Fatalf("claim after window closes: %+v %v", claim, err)
	}
	oldVersion := account.CredentialVersion
	if err := db.Model(account).Update("credential_version", oldVersion+1).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordQueryDispatchEngine(ctx, query.ID, "owner-three", "python", "executor-one", oldVersion); !errors.Is(err, ErrAccountCredentialChanged) {
		t.Fatalf("stale credential must park before Ask: %v", err)
	}
	parked, err = repo.ParkClaimedBeforeAsk(ctx, query.ID, "owner-three", time.Now().Add(time.Minute))
	if err != nil || !parked {
		t.Fatalf("park stale credential claim: %v %v", parked, err)
	}
}

func TestManualWindowCountsAgainstNewProxyClaimsMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	ctx := context.Background()
	repo := NewRepository(db)
	org := &tenant.Organization{ID: 8392, Name: "manual-proxy-cap", OrgType: "enterprise", Status: 1, MetricEnabled: 1}
	if err := db.Create(org).Error; err != nil {
		t.Fatal(err)
	}
	manualAccount := &platformaccount.Account{TenantID: org.ID, PlatformCode: "doubao", AccountName: "manual", Status: platformaccount.StatusHealthy}
	queryAccount := &platformaccount.Account{TenantID: org.ID, PlatformCode: "doubao", AccountName: "query", Status: platformaccount.StatusHealthy}
	if err := db.Create(manualAccount).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(queryAccount).Error; err != nil {
		t.Fatal(err)
	}
	manual := &LoginSession{TenantID: org.ID, PlatformCode: "doubao", AccountID: manualAccount.ID,
		TargetAccountID: manualAccount.ID, ProxyID: 777, Status: LoginStatusWaiting,
		Phase: LoginPhaseManualBrowse, ExpiresAt: time.Now().Add(time.Minute)}
	if err := db.Create(manual).Error; err != nil {
		t.Fatal(err)
	}
	task := &Task{TenantID: org.ID, Name: "proxy-cap", Platforms: "doubao", Status: TaskStatusQueued}
	if err := db.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
		t.Fatal(err)
	}
	question := &Question{TaskID: task.ID, TenantID: org.ID, Dimension: "test", Question: "one ask"}
	if err := db.Create(question).Error; err != nil {
		t.Fatal(err)
	}
	query := &Query{TaskID: task.ID, TenantID: org.ID, QuestionID: question.ID,
		PlatformCode: "doubao", AccountID: queryAccount.ID, ProxyID: 777, Status: QueryStatusPending}
	if err := db.Create(query).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.EnsureQueryWaiter(ctx, query.ID); err != nil {
		t.Fatal(err)
	}
	claim, err := repo.TryClaimQuery(ctx, query.ID, queryAccount.ID, 777, "owner-one",
		QueryDispatchLimits{Global: 8, Tenant: 4, Proxy: 1})
	if err != nil || claim.Claimed || claim.WaitReason != "capacity" {
		t.Fatalf("manual window should fill proxy slot: %+v %v", claim, err)
	}
}
