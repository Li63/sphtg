package proxy

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func healthyProxy(id int64) Proxy {
	return Proxy{ID: id, IP: "10.0.0." + string(rune('0'+id)), Location: "test", Status: StatusHealthy, Enabled: 1}
}

func accountInfo(id, tenantID int64, name string) accountBindingInfo {
	return accountBindingInfo{ID: id, TenantID: tenantID, AccountName: name, Status: "healthy"}
}

func planInput(assignments []Assignment, accounts map[int64]accountBindingInfo, candidates ...Proxy) migrationPlanInput {
	return migrationPlanInput{
		Now:               time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC),
		Source:            healthyProxy(1),
		SourceAssignments: assignments,
		Accounts:          accounts,
		TenantNames:       map[int64]string{7: "企业七", 8: "企业八"},
		Usage:             make(map[int64]UsageSnapshot),
		Candidates:        candidates,
	}
}

func TestPlanProxyMigrateKeepsTenantBindingsTogether(t *testing.T) {
	assignments := []Assignment{
		{ID: 1, PlatformCode: TenantProxyPlatformCode, AccountID: 7, ProxyID: 1},
		{ID: 2, PlatformCode: "zhihu", AccountID: 70, ProxyID: 1},
		{ID: 3, PlatformCode: TenantSharedPlatformCode, AccountID: 7, ProxyID: 1},
		{ID: 4, PlatformCode: "weibo", AccountID: 71, ProxyID: 1},
	}
	accounts := map[int64]accountBindingInfo{
		70: accountInfo(70, 7, "知乎号"),
		71: accountInfo(71, 7, "微博号"),
	}
	input := planInput(assignments, accounts, healthyProxy(2))

	drain := planProxyMigration(input, MigrationRequest{Mode: MigrationModeDrain})
	if drain.PlannedCount != 4 || drain.RemainingCount != 0 {
		t.Fatalf("tenant group was not moved as one unit: planned=%d remaining=%d", drain.PlannedCount, drain.RemainingCount)
	}
	for _, item := range drain.Items {
		if item.GroupKind != "tenant" || item.TenantID != 7 || item.TargetProxyID != 2 {
			t.Fatalf("unexpected tenant item: %+v", item)
		}
	}
	if drain.Items[0].AccountName != "企业七" || drain.Items[1].AccountName != "知乎号" {
		t.Fatalf("tenant/account display names not preserved: %+v", drain.Items)
	}

	limited := planProxyMigration(input, MigrationRequest{Mode: MigrationModeRebalance, Limit: 3})
	if limited.PlannedCount != 0 || limited.RemainingCount != 4 || len(limited.Items) != 0 {
		t.Fatalf("oversized tenant group must stay intact: %+v", limited)
	}

	// Even without a *tenant*/*tenant-shared* marker on the source proxy,
	// multiple accounts belonging to the same positive tenant_id must stay together.
	noMarkerAssignments := []Assignment{
		{ID: 10, PlatformCode: "zhihu", AccountID: 81, ProxyID: 1},
		{ID: 11, PlatformCode: "weibo", AccountID: 82, ProxyID: 1},
	}
	noMarkerInput := planInput(noMarkerAssignments, map[int64]accountBindingInfo{
		81: accountInfo(81, 8, "企业八知乎"),
		82: accountInfo(82, 8, "企业八微博"),
	}, healthyProxy(2), healthyProxy(3))
	noMarkerDrain := planProxyMigration(noMarkerInput, MigrationRequest{Mode: MigrationModeDrain})
	if noMarkerDrain.PlannedCount != 2 || noMarkerDrain.Items[0].TargetProxyID != noMarkerDrain.Items[1].TargetProxyID {
		t.Fatalf("same-tenant accounts without marker must not be split: %+v", noMarkerDrain.Items)
	}
	noMarkerInput.Running = []runningBinding{{TenantID: 8, AccountID: 0, PlatformCode: "toutiao"}}
	noMarkerRunning := planProxyMigration(noMarkerInput, MigrationRequest{Mode: MigrationModeDrain})
	if noMarkerRunning.PlannedCount != 0 || noMarkerRunning.SkippedCount != 2 {
		t.Fatalf("tenant-level running publish must block all tenant accounts: %+v", noMarkerRunning)
	}
}

func TestPlanProxyMigrateSkipsRunningAndIgnoresMeiti(t *testing.T) {
	assignments := []Assignment{
		{ID: 1, PlatformCode: TenantProxyPlatformCode, AccountID: 7, ProxyID: 1},
		{ID: 2, PlatformCode: "zhihu", AccountID: 70, ProxyID: 1},
		{ID: 3, PlatformCode: "weibo", AccountID: 80, ProxyID: 1},
	}
	input := planInput(assignments, map[int64]accountBindingInfo{
		70: accountInfo(70, 7, "企业账号"),
		80: accountInfo(80, 8, "独立账号"),
	}, healthyProxy(2))
	input.Running = []runningBinding{
		{TenantID: 7, AccountID: 0, PlatformCode: "zhihu"},
		{TenantID: 8, AccountID: 80, PlatformCode: "meiti"},
	}

	got := planProxyMigration(input, MigrationRequest{Mode: MigrationModeDrain})
	if got.PlannedCount != 1 || got.Items[0].AssignmentID != 3 {
		t.Fatalf("meiti should not block the standalone account: %+v", got.Items)
	}
	if got.SkippedCount != 2 {
		t.Fatalf("whole running tenant group should be skipped: %+v", got.Skipped)
	}
	for _, item := range got.Skipped {
		if item.Reason != "publish_running" || item.GroupKind != "tenant" {
			t.Fatalf("unexpected running skip: %+v", item)
		}
	}
}

func TestPlanProxyMigrateFiltersTargetsAndHonorsSubset(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	expired := now.Add(-time.Minute)
	unhealthy := healthyProxy(3)
	unhealthy.Status = StatusFailed
	disabled := healthyProxy(4)
	disabled.Enabled = 0
	expiredProxy := healthyProxy(5)
	expiredProxy.ExpiresAt = &expired
	input := planInput(
		[]Assignment{{ID: 1, PlatformCode: "zhihu", AccountID: 10, ProxyID: 1}},
		map[int64]accountBindingInfo{10: accountInfo(10, 0, "公共号")},
		healthyProxy(2), unhealthy, disabled, expiredProxy, healthyProxy(6), healthyProxy(7),
	)
	input.Now = now
	input.Usage[6] = UsageSnapshot{ProxyID: 6, QuotaGB: 100, UsedGB: 95}
	input.TargetAssignments = []Assignment{{ID: 90, PlatformCode: "weibo", AccountID: 90, ProxyID: 7}}

	got := planProxyMigration(input, MigrationRequest{
		Mode: MigrationModeDrain, TargetProxyIDs: []int64{1, 3, 4, 5, 6, 7, 7},
	})
	if len(got.Targets) != 1 || got.Targets[0].ID != 7 || got.Items[0].TargetProxyID != 7 {
		t.Fatalf("only requested, usable, under-quota target should remain: %+v", got.Targets)
	}
	if got.Targets[0].BeforeCount != 1 || got.Targets[0].AfterCount != 2 {
		t.Fatalf("target binding counts are wrong: %+v", got.Targets[0])
	}
}

func TestPlanProxyMigrateRebalanceAverageAndConflictPriority(t *testing.T) {
	assignments := make([]Assignment, 0, 6)
	accounts := make(map[int64]accountBindingInfo)
	for i := int64(1); i <= 6; i++ {
		assignments = append(assignments, Assignment{ID: i, PlatformCode: "p" + string(rune('0'+i)), AccountID: 100 + i, ProxyID: 1})
		accounts[100+i] = accountInfo(100+i, 0, "account")
	}
	input := planInput(assignments, accounts, healthyProxy(2), healthyProxy(3))
	got := planProxyMigration(input, MigrationRequest{Mode: MigrationModeRebalance})
	if got.PlannedCount != 4 || got.RemainingCount != 2 {
		t.Fatalf("default rebalance should lower source to ceil average: %+v", got)
	}
	if got.Targets[0].AfterCount != 2 || got.Targets[1].AfterCount != 2 {
		t.Fatalf("targets should be balanced evenly: %+v", got.Targets)
	}

	duplicateInput := planInput([]Assignment{
		{ID: 1, PlatformCode: "weibo", AccountID: 11, ProxyID: 1},
		{ID: 5, PlatformCode: "zhihu", AccountID: 12, ProxyID: 1},
		{ID: 6, PlatformCode: "zhihu", AccountID: 13, ProxyID: 1},
	}, map[int64]accountBindingInfo{
		11: accountInfo(11, 0, "微博"), 12: accountInfo(12, 0, "知乎一"), 13: accountInfo(13, 0, "知乎二"),
	}, healthyProxy(2), healthyProxy(3))
	duplicateInput.TargetAssignments = []Assignment{
		{ID: 20, PlatformCode: "zhihu", AccountID: 20, ProxyID: 2},
		{ID: 21, PlatformCode: "other", AccountID: 21, ProxyID: 3},
		{ID: 22, PlatformCode: "other", AccountID: 22, ProxyID: 3},
	}
	priority := planProxyMigration(duplicateInput, MigrationRequest{Mode: MigrationModeRebalance, Limit: 1})
	if len(priority.Items) != 1 || priority.Items[0].AssignmentID != 5 || priority.Items[0].TargetProxyID != 3 {
		t.Fatalf("duplicate platform account should move first to conflict-free target: %+v", priority.Items)
	}
	if priority.Items[0].SamePlatformConflict {
		t.Fatalf("conflict-free target was incorrectly marked: %+v", priority.Items[0])
	}

	unavoidableInput := planInput(
		[]Assignment{{ID: 1, PlatformCode: "zhihu", AccountID: 12, ProxyID: 1}},
		map[int64]accountBindingInfo{12: accountInfo(12, 0, "知乎")}, healthyProxy(2), healthyProxy(3),
	)
	// Both targets already have zhihu conflicts (target 2 has 2 zhihu / 2 total;
	// target 3 has 1 zhihu / 4 total). With binary conflict preference, the less
	// loaded target (proxy 2) must win.
	unavoidableInput.TargetAssignments = []Assignment{
		{ID: 30, PlatformCode: "zhihu", AccountID: 30, ProxyID: 2},
		{ID: 31, PlatformCode: "zhihu", AccountID: 31, ProxyID: 2},
		{ID: 32, PlatformCode: "zhihu", AccountID: 32, ProxyID: 3},
		{ID: 33, PlatformCode: "weibo", AccountID: 33, ProxyID: 3},
		{ID: 34, PlatformCode: "toutiao", AccountID: 34, ProxyID: 3},
		{ID: 35, PlatformCode: "sohu", AccountID: 35, ProxyID: 3},
	}
	unavoidable := planProxyMigration(unavoidableInput, MigrationRequest{Mode: MigrationModeDrain})
	if len(unavoidable.Items) != 1 || !unavoidable.Items[0].SamePlatformConflict || unavoidable.Items[0].TargetProxyID != 2 {
		t.Fatalf("when all targets conflict, least-loaded target must win: %+v", unavoidable.Items)
	}
}

func TestPlanProxyMigrateRebalanceRespectsAverageQuota(t *testing.T) {
	input := planInput([]Assignment{
		{ID: 1, PlatformCode: "zhihu", AccountID: 11, ProxyID: 1},
		{ID: 2, PlatformCode: "zhihu", AccountID: 12, ProxyID: 1},
	}, map[int64]accountBindingInfo{
		11: accountInfo(11, 0, "一号"), 12: accountInfo(12, 0, "二号"),
	}, healthyProxy(2))
	// Target already has 5 bindings so source (2) is below average (4) and
	// balanceNeed is zero; default rebalance must not worsen load balance.
	for i := int64(0); i < 5; i++ {
		input.TargetAssignments = append(input.TargetAssignments,
			Assignment{ID: 100 + i, PlatformCode: "other", AccountID: 100 + i, ProxyID: 2})
	}
	got := planProxyMigration(input, MigrationRequest{Mode: MigrationModeRebalance})
	if got.PlannedCount != 0 || got.RemainingCount != 2 {
		t.Fatalf("default rebalance must not exceed balanceNeed when source is already below average: %+v", got)
	}
}

func TestPlanProxyMigrateStopsPrioritizingPlatformAfterDedup(t *testing.T) {
	input := planInput([]Assignment{
		{ID: 1, PlatformCode: "weibo", AccountID: 10, ProxyID: 1},
		{ID: 5, PlatformCode: "zhihu", AccountID: 11, ProxyID: 1},
		{ID: 6, PlatformCode: "zhihu", AccountID: 12, ProxyID: 1},
		{ID: 7, PlatformCode: "zhihu", AccountID: 13, ProxyID: 1},
	}, map[int64]accountBindingInfo{
		10: accountInfo(10, 0, "微博"), 11: accountInfo(11, 0, "知乎一"),
		12: accountInfo(12, 0, "知乎二"), 13: accountInfo(13, 0, "知乎三"),
	}, healthyProxy(2))
	got := planProxyMigration(input, MigrationRequest{Mode: MigrationModeRebalance, Limit: 3})
	if len(got.Items) != 3 {
		t.Fatalf("planned=%d, want 3", len(got.Items))
	}
	want := []int64{5, 6, 1}
	for i, id := range want {
		if got.Items[i].AssignmentID != id {
			t.Fatalf("dynamic duplicate priority order=%+v, want %v", got.Items, want)
		}
	}
}

func TestPlanProxyMigrateNoEligibleTarget(t *testing.T) {
	input := planInput([]Assignment{
		{ID: 1, PlatformCode: "zhihu", AccountID: 11, ProxyID: 1},
		{ID: 2, PlatformCode: "weibo", AccountID: 12, ProxyID: 1},
	}, map[int64]accountBindingInfo{
		11: accountInfo(11, 0, "知乎"), 12: accountInfo(12, 0, "微博"),
	})
	input.Running = []runningBinding{{AccountID: 11, PlatformCode: "zhihu"}}
	got := planProxyMigration(input, MigrationRequest{Mode: MigrationModeDrain})
	if got.PlannedCount != 0 || got.RemainingCount != 2 || got.SkippedCount != 2 {
		t.Fatalf("unexpected no-target result: %+v", got)
	}
	if got.Skipped[0].Reason != "publish_running" || got.Skipped[1].Reason != "no_eligible_target" {
		t.Fatalf("skip reasons are wrong: %+v", got.Skipped)
	}
	if got.Targets == nil || got.Items == nil || got.Skipped == nil {
		t.Fatal("all response arrays must be non-nil")
	}
}

func mockProxyService(t *testing.T) (*Service, sqlmock.Sqlmock) {
	t.Helper()
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	return NewService(db, nil), mock
}

func TestListBindingsSQLMock(t *testing.T) {
	svc, mock := mockProxyService(t)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
	mock.ExpectQuery("FROM `proxy_pool`").WithArgs(int64(18), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "ip", "location", "status", "enabled", "deleted_at"}).
			AddRow(18, "150.223.195.18", "上海", StatusHealthy, 1, nil))
	mock.ExpectQuery("FROM `proxy_assignments`.*ORDER BY id ASC").WithArgs(int64(18)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "platform_code", "account_id", "proxy_id", "assigned_at", "note"}).
			AddRow(101, TenantProxyPlatformCode, 7, 18, now, "enterprise fixed outbound IP").
			AddRow(102, "zhihu", 55, 18, now, "").
			AddRow(103, "weibo", 66, 18, now, ""))
	mock.ExpectQuery("FROM `platform_accounts`.*CASE WHEN deleted_at IS NULL").
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "platform_code", "account_name", "status", "is_public_pool", "deleted_at"}).
			AddRow(55, 7, "zhihu", "知乎主号", "healthy", 0, nil).
			AddRow(66, 0, "weibo", "公共微博", "healthy", 1, now))
	mock.ExpectQuery("FROM `organizations`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "name"}).AddRow(7, "示例企业"))
	mock.ExpectQuery("FROM `publish_records`.*status = .*platform_code <>").WithArgs("running", "meiti").
		WillReturnRows(sqlmock.NewRows([]string{"tenant_id", "account_id", "platform_code"}).
			AddRow(7, 0, "zhihu"))

	got, err := svc.ListBindings(18)
	if err != nil {
		t.Fatal(err)
	}
	if got.Total != 3 || got.TenantFixedCount != 1 || got.AccountCount != 2 || got.TenantSharedCount != 0 {
		t.Fatalf("wrong binding counts: %+v", got)
	}
	if !got.Items[0].PublishRunning || !got.Items[1].PublishRunning {
		t.Fatalf("tenant running state must cover its account: %+v", got.Items)
	}
	if got.Items[2].TenantName != "公共池" || !got.Items[2].IsPublicPool {
		t.Fatalf("public-pool account not normalized: %+v", got.Items[2])
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"\"port\"", "\"username\"", "password_cipher", "cookies_cipher"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("response leaks forbidden field %s: %s", forbidden, encoded)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestListBindingsEmptyItemsSerializeAsArray(t *testing.T) {
	svc, mock := mockProxyService(t)
	mock.ExpectQuery("FROM `proxy_pool`").WithArgs(int64(18), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "ip", "location", "status", "enabled", "deleted_at"}).
			AddRow(18, "150.223.195.18", "上海", StatusHealthy, 1, nil))
	mock.ExpectQuery("FROM `proxy_assignments`.*ORDER BY id ASC").WithArgs(int64(18)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "platform_code", "account_id", "proxy_id", "assigned_at", "note"}))
	mock.ExpectQuery("FROM `publish_records`").WithArgs("running", "meiti").
		WillReturnRows(sqlmock.NewRows([]string{"tenant_id", "account_id", "platform_code"}))

	got, err := svc.ListBindings(18)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"items":[]`) {
		t.Fatalf("empty items must be a JSON array: %s", encoded)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func expectMigrationReadQueries(mock sqlmock.Sqlmock, assignments *sqlmock.Rows, accountRows *sqlmock.Rows, targetRows *sqlmock.Rows) {
	mock.ExpectQuery("FROM `proxy_pool`.*FOR UPDATE").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1).AddRow(2))
	mock.ExpectQuery("FROM `proxy_pool`").WithArgs(int64(1), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "ip", "location", "status", "enabled", "deleted_at"}).
			AddRow(1, "10.0.0.1", "源", StatusHealthy, 1, nil))
	mock.ExpectQuery("FROM `proxy_assignments`.*ORDER BY id ASC").WithArgs(int64(1)).WillReturnRows(assignments)
	mock.ExpectQuery("FROM `platform_accounts`").WillReturnRows(accountRows)
	mock.ExpectQuery("FROM `publish_records`").WithArgs("running", "meiti").
		WillReturnRows(sqlmock.NewRows([]string{"tenant_id", "account_id", "platform_code"}))
	mock.ExpectQuery("FROM `proxy_pool`.*id <>.*ORDER BY id ASC").WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "ip", "location", "status", "enabled", "deleted_at"}).
			AddRow(2, "10.0.0.2", "目标", StatusHealthy, 1, nil))
	mock.ExpectQuery("FROM `proxy_usage_snapshots`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "quota_gb", "used_gb", "period_start", "captured_at"}))
	mock.ExpectQuery("FROM `proxy_assignments`.*ORDER BY id ASC").WillReturnRows(targetRows)
}

func TestExecuteMigrateLocksUpdatesAndDisablesEmptySource(t *testing.T) {
	svc, mock := mockProxyService(t)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	mock.ExpectBegin()
	expectMigrationReadQueries(mock,
		sqlmock.NewRows([]string{"id", "platform_code", "account_id", "proxy_id", "assigned_at", "note"}).
			AddRow(10, "zhihu", 55, 1, now, ""),
		sqlmock.NewRows([]string{"id", "tenant_id", "platform_code", "account_name", "status", "is_public_pool", "deleted_at"}).
			AddRow(55, 0, "zhihu", "知乎", "healthy", 1, nil),
		sqlmock.NewRows([]string{"id", "platform_code", "account_id", "proxy_id", "assigned_at", "note"}),
	)
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `proxy_assignments` SET `assigned_at`=?,`proxy_id`=? WHERE id IN (?) AND proxy_id = ?")).
		WithArgs(sqlmock.AnyArg(), int64(2), int64(10), int64(1)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT `id` FROM `proxy_assignments` WHERE proxy_id = .*FOR UPDATE").WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectExec("UPDATE `proxy_pool` SET .*enabled.*updated_at.*WHERE id = .*deleted_at.*IS NULL").
		WithArgs(int8(0), sqlmock.AnyArg(), int64(1)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	got, err := svc.ExecuteMigrate(1, MigrationRequest{Mode: MigrationModeDrain, DisableSource: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.DryRun || got.MigratedCount != 1 || !got.SourceDisabled || got.Source.Enabled != 0 || got.RemainingCount != 0 {
		t.Fatalf("unexpected execute result: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestExecuteMigrateKeepsSourceEnabledWhenBindingsRemain(t *testing.T) {
	svc, mock := mockProxyService(t)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	mock.ExpectBegin()
	expectMigrationReadQueries(mock,
		sqlmock.NewRows([]string{"id", "platform_code", "account_id", "proxy_id", "assigned_at", "note"}).
			AddRow(10, "zhihu", 55, 1, now, "").
			AddRow(11, "zhihu", 56, 1, now, ""),
		sqlmock.NewRows([]string{"id", "tenant_id", "platform_code", "account_name", "status", "is_public_pool", "deleted_at"}).
			AddRow(55, 0, "zhihu", "知乎一", "healthy", 1, nil).
			AddRow(56, 0, "zhihu", "知乎二", "healthy", 1, nil),
		sqlmock.NewRows([]string{"id", "platform_code", "account_id", "proxy_id", "assigned_at", "note"}),
	)
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `proxy_assignments` SET `assigned_at`=?,`proxy_id`=? WHERE id IN (?) AND proxy_id = ?")).
		WithArgs(sqlmock.AnyArg(), int64(2), int64(10), int64(1)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT `id` FROM `proxy_assignments` WHERE proxy_id = .*FOR UPDATE").WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(11))
	mock.ExpectCommit()

	got, err := svc.ExecuteMigrate(1, MigrationRequest{Mode: MigrationModeRebalance, Limit: 1, DisableSource: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.MigratedCount != 1 || got.SourceDisabled || got.Source.Enabled != 1 || got.RemainingCount != 1 {
		t.Fatalf("source with remaining bindings must stay enabled: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateExpirySQLMock(t *testing.T) {
	t.Run("extend expired proxy resets status to unknown", func(t *testing.T) {
		svc, mock := mockProxyService(t)
		future := time.Now().Add(30 * 24 * time.Hour)
		mock.ExpectQuery("FROM `proxy_pool`").WithArgs(int64(18), 1).
			WillReturnRows(sqlmock.NewRows([]string{"id", "ip", "status", "enabled", "last_check_note", "deleted_at"}).
				AddRow(18, "150.223.195.18", StatusExpired, 1, "代理已过期", nil))
		mock.ExpectBegin()
		mock.ExpectExec("UPDATE `proxy_pool` SET .*expires_at.*last_check_note.*status.*updated_at.*WHERE id = .*deleted_at.*IS NULL").
			WithArgs(future, "", StatusUnknown, sqlmock.AnyArg(), int64(18)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		got, err := svc.UpdateExpiry(18, &future)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != StatusUnknown || got.LastCheckNote != "" || got.ExpiresAt == nil || !got.ExpiresAt.Equal(future) {
			t.Fatalf("unexpected updated proxy: %+v", got)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("set permanent clears expiry", func(t *testing.T) {
		svc, mock := mockProxyService(t)
		mock.ExpectQuery("FROM `proxy_pool`").WithArgs(int64(18), 1).
			WillReturnRows(sqlmock.NewRows([]string{"id", "ip", "status", "enabled", "last_check_note", "deleted_at"}).
				AddRow(18, "150.223.195.18", StatusHealthy, 1, "OK", nil))
		mock.ExpectBegin()
		mock.ExpectExec("UPDATE `proxy_pool` SET .*expires_at.*updated_at.*WHERE id = .*deleted_at.*IS NULL").
			WithArgs(nil, sqlmock.AnyArg(), int64(18)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		got, err := svc.UpdateExpiry(18, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != StatusHealthy || got.ExpiresAt != nil {
			t.Fatalf("unexpected permanent proxy: %+v", got)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("past expiry marks status expired", func(t *testing.T) {
		svc, mock := mockProxyService(t)
		past := time.Now().Add(-24 * time.Hour)
		mock.ExpectQuery("FROM `proxy_pool`").WithArgs(int64(18), 1).
			WillReturnRows(sqlmock.NewRows([]string{"id", "ip", "status", "enabled", "last_check_note", "deleted_at"}).
				AddRow(18, "150.223.195.18", StatusHealthy, 1, "OK", nil))
		mock.ExpectBegin()
		mock.ExpectExec("UPDATE `proxy_pool` SET .*expires_at.*last_check_note.*status.*updated_at.*WHERE id = .*deleted_at.*IS NULL").
			WithArgs(past, "代理已过期", StatusExpired, sqlmock.AnyArg(), int64(18)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		got, err := svc.UpdateExpiry(18, &past)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != StatusExpired || got.LastCheckNote != "代理已过期" {
			t.Fatalf("unexpected expired proxy: %+v", got)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}
