package metric

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"gorm.io/gorm"
)

func TestQueryDispatchCrossInstanceCapacityFIFOAndAnalysisMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	ctx := context.Background()
	instances := []*Repository{NewRepository(db), NewRepository(db.Session(&gorm.Session{NewDB: true}))}
	org := &tenant.Organization{ID: 8301, Name: "parallel-metric-fixture", OrgType: "enterprise", Status: 1, MetricEnabled: 1}
	if err := db.Create(org).Error; err != nil {
		t.Fatal(err)
	}
	account := func(name string) int64 {
		t.Helper()
		a := &platformaccount.Account{TenantID: org.ID, PlatformCode: "doubao", AccountName: name, Status: platformaccount.StatusHealthy}
		if err := db.Create(a).Error; err != nil {
			t.Fatal(err)
		}
		return a.ID
	}
	a1, a2 := account("same-account"), account("other-account")
	makeTask := func(name string) *Task {
		t.Helper()
		task := &Task{TenantID: org.ID, Name: name, Platforms: "doubao", Status: TaskStatusQueued}
		if err := db.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
			t.Fatal(err)
		}
		return task
	}
	makeQuery := func(task *Task, accountID, proxyID int64, text string) *Query {
		t.Helper()
		question := &Question{TaskID: task.ID, TenantID: org.ID, Dimension: "test", Question: text}
		if err := db.Create(question).Error; err != nil {
			t.Fatal(err)
		}
		q := &Query{TaskID: task.ID, TenantID: org.ID, QuestionID: question.ID, PlatformCode: "doubao",
			AccountID: accountID, ProxyID: proxyID, Status: QueryStatusPending}
		if err := db.Create(q).Error; err != nil {
			t.Fatal(err)
		}
		if err := instances[0].EnsureQueryWaiter(ctx, q.ID); err != nil {
			t.Fatal(err)
		}
		return q
	}
	task1, task2 := makeTask("cross-account task"), makeTask("later same account")
	q1 := makeQuery(task1, a1, 0, "first")
	q2 := makeQuery(task2, a1, 0, "second")
	q3 := makeQuery(task1, a2, 0, "other account")
	if err := instances[0].AlignPendingQueryProxy(ctx, q1.ID, q1.AccountID, q1.ProxyID); err != nil {
		t.Fatalf("healthy current route must be admitted: %v", err)
	}
	limits := QueryDispatchLimits{Global: 8, Tenant: 4, Proxy: 2, AccountCooldown: 60 * time.Second, ProxyCooldown: 30 * time.Second}
	staleRoute, staleErr := instances[1].TryClaimQuery(ctx, q1.ID, a2, 0, "stale-route-owner", limits)
	if staleErr != nil || staleRoute.Claimed {
		t.Fatalf("stale account route claimed query: %+v %v", staleRoute, staleErr)
	}
	type claimResult struct {
		result QueryDispatchClaim
		err    error
	}
	results := make([]claimResult, 2)
	var wg sync.WaitGroup
	for i, q := range []*Query{q1, q2} {
		wg.Add(1)
		go func(i int, q *Query) {
			defer wg.Done()
			results[i].result, results[i].err = instances[i].TryClaimQuery(ctx, q.ID, q.AccountID, q.ProxyID, "owner-"+string(rune('A'+i)), limits)
		}(i, q)
	}
	wg.Wait()
	for i := range results {
		if results[i].err != nil {
			t.Fatal(results[i].err)
		}
	}
	if !results[0].result.Claimed || results[1].result.Claimed {
		t.Fatalf("FIFO across instances violated: first=%+v second=%+v", results[0].result, results[1].result)
	}
	other, err := instances[1].TryClaimQuery(ctx, q3.ID, q3.AccountID, q3.ProxyID, "owner-other", limits)
	if err != nil || !other.Claimed {
		t.Fatalf("different account in same task did not run concurrently: %+v %v", other, err)
	}
	if err := instances[0].SetQueryFailedWithDiagnostics(ctx, q1.ID, "test", "", "browser_execution", "unclassified", "unknown"); err != nil {
		t.Fatal(err)
	}
	if err := instances[0].WakeAccountWaiter(ctx, a1); err != nil {
		t.Fatal(err)
	}
	blocked, err := instances[1].TryClaimQuery(ctx, q2.ID, q2.AccountID, q2.ProxyID, "owner-second", limits)
	if err != nil || blocked.Claimed || blocked.WaitReason != "account_busy" {
		t.Fatalf("terminal query with held executor lease released account: %+v %v", blocked, err)
	}
	if ok, err := instances[0].ReleaseTerminalDispatch(ctx, q1.ID, "owner-A"); err != nil || !ok {
		t.Fatalf("release proven lease: %v %v", ok, err)
	}
	if err := db.Model(&Query{}).Where("id = ?", q1.ID).Update("completed_at", time.Now().Add(-61*time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	if err := instances[0].WakeAccountWaiter(ctx, a1); err != nil {
		t.Fatal(err)
	}
	second, err := instances[1].TryClaimQuery(ctx, q2.ID, q2.AccountID, q2.ProxyID, "owner-second", limits)
	if err != nil || !second.Claimed {
		t.Fatalf("FIFO successor did not run after release/cooldown: %+v %v", second, err)
	}
	changed, _, _, err := instances[0].FailStaleDispatch(ctx, q2.ID, "previous-owner", "", "")
	if err != nil || changed {
		t.Fatalf("stale proof closed a newer owner: changed=%v err=%v", changed, err)
	}
	var stillRunning Query
	if err := db.First(&stillRunning, q2.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stillRunning.Status != QueryStatusRunning || stillRunning.DispatchOwner != "owner-second" {
		t.Fatalf("new owner changed after stale proof: %+v", stillRunning)
	}

	// The same proxy admits two distinct accounts, then enforces its
	// database-backed 30-second gap even after one slot is released.
	proxyTask := makeTask("proxy-limited")
	p1 := makeQuery(proxyTask, account("proxy-one"), 99, "proxy one")
	p2 := makeQuery(proxyTask, account("proxy-two"), 99, "proxy two")
	p3 := makeQuery(proxyTask, account("proxy-three"), 99, "proxy three")
	proxyLimits := QueryDispatchLimits{Global: 8, Tenant: 8, Proxy: 2, ProxyCooldown: 30 * time.Second}
	for _, item := range []struct {
		query *Query
		owner string
	}{{p1, "proxy-owner-1"}, {p2, "proxy-owner-2"}} {
		claimed, claimErr := instances[0].TryClaimQuery(ctx, item.query.ID, item.query.AccountID, item.query.ProxyID, item.owner, proxyLimits)
		if claimErr != nil || !claimed.Claimed {
			t.Fatalf("proxy slot did not admit first two accounts: %+v %v", claimed, claimErr)
		}
	}
	proxyBlocked, err := instances[1].TryClaimQuery(ctx, p3.ID, p3.AccountID, p3.ProxyID, "proxy-owner-3", proxyLimits)
	if err != nil || proxyBlocked.Claimed || proxyBlocked.WaitReason != "capacity" {
		t.Fatalf("third proxy account bypassed two-slot limit: %+v %v", proxyBlocked, err)
	}
	if err := instances[0].SetQueryFailed(ctx, p1.ID, "fixture", ""); err != nil {
		t.Fatal(err)
	}
	if ok, releaseErr := instances[0].ReleaseTerminalDispatch(ctx, p1.ID, "proxy-owner-1"); releaseErr != nil || !ok {
		t.Fatalf("release proxy lease: %v %v", ok, releaseErr)
	}
	if err := instances[0].WakeAccountWaiter(ctx, p3.AccountID); err != nil {
		t.Fatal(err)
	}
	proxyBlocked, err = instances[1].TryClaimQuery(ctx, p3.ID, p3.AccountID, p3.ProxyID, "proxy-owner-3", proxyLimits)
	if err != nil || proxyBlocked.Claimed || proxyBlocked.WaitReason != "proxy_cooldown" {
		t.Fatalf("proxy cooldown not enforced: %+v %v", proxyBlocked, err)
	}
	if err := db.Model(&Query{}).Where("id = ?", p1.ID).Update("completed_at", time.Now().Add(-31*time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	if err := instances[0].WakeAccountWaiter(ctx, p3.AccountID); err != nil {
		t.Fatal(err)
	}
	proxyReady, err := instances[1].TryClaimQuery(ctx, p3.ID, p3.AccountID, p3.ProxyID, "proxy-owner-3", proxyLimits)
	if err != nil || !proxyReady.Claimed {
		t.Fatalf("proxy successor did not run after cooldown: %+v %v", proxyReady, err)
	}

	// Two instances race for report ownership after every query is terminal.
	reportTask := makeTask("analysis once")
	rq := makeQuery(reportTask, account("report"), 0, "report")
	if err := instances[0].SetQueryFailed(ctx, rq.ID, "fixture", ""); err != nil {
		t.Fatal(err)
	}
	claims := make([]bool, 2)
	for i := range claims {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var e error
			claims[i], e = instances[i].ClaimAnalysisReady(ctx, reportTask.ID)
			if e != nil {
				t.Error(e)
			}
		}(i)
	}
	wg.Wait()
	if claims[0] == claims[1] {
		t.Fatalf("report claimed %v times, want once", claims)
	}
}

func TestInsightJobLeaseRecoveryAndReportGateMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	ctx := context.Background()
	repos := []*Repository{NewRepository(db), NewRepository(db.Session(&gorm.Session{NewDB: true}))}
	org := &tenant.Organization{ID: 8302, Name: "insight-lease-fixture", OrgType: "enterprise", Status: 1, MetricEnabled: 1}
	if err := db.Create(org).Error; err != nil {
		t.Fatal(err)
	}
	acc := &platformaccount.Account{TenantID: org.ID, PlatformCode: "doubao", AccountName: "insight", Status: platformaccount.StatusHealthy}
	if err := db.Create(acc).Error; err != nil {
		t.Fatal(err)
	}
	task := &Task{TenantID: org.ID, Name: "insight job", Platforms: "doubao", Status: TaskStatusQueued}
	if err := db.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
		t.Fatal(err)
	}
	question := &Question{TaskID: task.ID, TenantID: org.ID, Dimension: "test", Question: "mock question"}
	if err := db.Create(question).Error; err != nil {
		t.Fatal(err)
	}
	query := &Query{TaskID: task.ID, TenantID: org.ID, QuestionID: question.ID, PlatformCode: "doubao", AccountID: acc.ID, Status: QueryStatusRunning}
	if err := db.Create(query).Error; err != nil {
		t.Fatal(err)
	}
	if err := repos[0].CompleteQueryWithSnapshot(ctx, query.ID, "", "", "mock answer", 0, 0, 1, 0, ResultModeNatural, nil, nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := repos[0].ClaimAnalysisReady(ctx, task.ID); err != nil || ok {
		t.Fatalf("report claimed before insight: %v %v", ok, err)
	}
	if ok, err := repos[0].ClaimInsightJob(ctx, query.ID, "instance-a"); err != nil || !ok {
		t.Fatalf("first insight claim: %v %v", ok, err)
	}
	if ok, err := repos[1].ClaimInsightJob(ctx, query.ID, "instance-b"); err != nil || ok {
		t.Fatalf("duplicate insight claim: %v %v", ok, err)
	}
	if err := db.Model(&insightJob{}).Where("query_id = ?", query.ID).Update("lease_until", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	if ok, err := repos[1].ClaimInsightJob(ctx, query.ID, "instance-b"); err != nil || !ok {
		t.Fatalf("expired insight claim: %v %v", ok, err)
	}
	if err := db.Create(&QueryInsight{QueryID: query.ID, TaskID: task.ID, TenantID: org.ID}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&insightJob{}).Where("query_id = ?", query.ID).Update("lease_until", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	if ok, err := repos[0].ClaimInsightJob(ctx, query.ID, "instance-a"); err != nil || ok {
		t.Fatalf("existing insight should close job: %v %v", ok, err)
	}
	if ok, err := repos[1].ClaimAnalysisReady(ctx, task.ID); err != nil || !ok {
		t.Fatalf("report not claimed after insight: %v %v", ok, err)
	}
}

func TestCaptchaCooldownIgnoresPassiveAccountUpdatesMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	ctx := context.Background()
	repo := NewRepository(db)
	org := &tenant.Organization{ID: 8303, Name: "captcha-cooldown-fixture", OrgType: "enterprise", Status: 1, MetricEnabled: 1}
	if err := db.Create(org).Error; err != nil {
		t.Fatal(err)
	}
	acc := &platformaccount.Account{TenantID: org.ID, PlatformCode: "doubao", AccountName: "captcha", Status: platformaccount.StatusHealthy}
	if err := db.Create(acc).Error; err != nil {
		t.Fatal(err)
	}
	task := &Task{TenantID: org.ID, Name: "captcha cooldown", Platforms: "doubao", Status: TaskStatusQueued}
	if err := db.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
		t.Fatal(err)
	}
	question := &Question{TaskID: task.ID, TenantID: org.ID, Dimension: "test", Question: "mock"}
	if err := db.Create(question).Error; err != nil {
		t.Fatal(err)
	}
	failedAt := time.Now().Add(-time.Minute)
	failed := &Query{TaskID: task.ID, TenantID: org.ID, QuestionID: question.ID, PlatformCode: "doubao", AccountID: acc.ID,
		Status: QueryStatusFailed, FailureReason: "captcha_required", CompletedAt: &failedAt}
	if err := db.Create(failed).Error; err != nil {
		t.Fatal(err)
	}
	next := &Query{TaskID: task.ID, TenantID: org.ID, QuestionID: question.ID, PlatformCode: "doubao", AccountID: acc.ID, Status: QueryStatusPending}
	if err := db.Create(next).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.EnsureQueryWaiter(ctx, next.ID); err != nil {
		t.Fatal(err)
	}
	for _, change := range []map[string]any{{"updated_at": time.Now()}, {"updated_at": time.Now(), "metric_refresh_revision": 1}} {
		if err := db.Model(acc).Updates(change).Error; err != nil {
			t.Fatal(err)
		}
		claim, err := repo.TryClaimQuery(ctx, next.ID, acc.ID, 0, "cooldown", QueryDispatchLimits{Global: 4, Tenant: 4, Proxy: 1})
		if err != nil || claim.Claimed || claim.WaitReason != "account_cooldown" {
			t.Fatalf("passive update bypassed cooldown: %+v %v", claim, err)
		}
	}
	if err := db.Model(acc).Update("manual_credential_updated_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	claim, err := repo.TryClaimQuery(ctx, next.ID, acc.ID, 0, "after-manual", QueryDispatchLimits{Global: 4, Tenant: 4, Proxy: 1})
	if err != nil || !claim.Claimed {
		t.Fatalf("manual save did not clear cooldown: %+v %v", claim, err)
	}
}
