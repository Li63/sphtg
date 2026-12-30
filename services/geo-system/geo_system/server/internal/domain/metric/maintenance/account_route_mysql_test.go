package maintenance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"gorm.io/gorm"
)

func seedAccountRoute(t *testing.T, db *gorm.DB) (accountID, taskID, pendingID, doneID int64) {
	t.Helper()
	if err := db.Exec(`INSERT INTO organizations (name, description, org_type, status, metric_enabled, proxy_dedicated)
		VALUES (?, '', 'internal', 1, 1, 0)`, fmt.Sprintf("route-test-%p", t)).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Raw("SELECT id FROM organizations WHERE org_type = 'internal' LIMIT 1").Scan(&taskID).Error; err != nil {
		t.Fatal(err)
	}
	tenantID := taskID
	for _, proxyID := range []int64{9001, 9002} {
		if err := db.Exec(`INSERT INTO proxy_pool (id, ip, port, password_cipher, status, enabled)
			VALUES (?, ?, 3128, '', 'healthy', 1)`, proxyID, fmt.Sprintf("127.0.0.%d", proxyID-9000)).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec(`INSERT INTO proxy_assignments (platform_code, account_id, proxy_id)
		VALUES ('*tenant-shared*', ?, 9001)`, tenantID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO platform_accounts
		(tenant_id, platform_code, account_name, cookies_cipher, status, credential_version)
		VALUES (?, 'deepseek', 'route-account', '', 'healthy', 3)`, tenantID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Raw("SELECT id FROM platform_accounts WHERE tenant_id = ?", tenantID).Scan(&accountID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO metric_tasks (tenant_id, name, platforms, status, stage)
		VALUES (?, 'route-task', 'deepseek', 'waiting_account', 'asking')`, tenantID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Raw("SELECT id FROM metric_tasks WHERE tenant_id = ?", tenantID).Scan(&taskID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO metric_questions (task_id, tenant_id, dimension, question)
		VALUES (?, ?, 'test', 'route-test')`, taskID, tenantID).Error; err != nil {
		t.Fatal(err)
	}
	var questionID int64
	if err := db.Raw("SELECT id FROM metric_questions WHERE task_id = ?", taskID).Scan(&questionID).Error; err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"pending", "done"} {
		if err := db.Exec(`INSERT INTO metric_queries
			(task_id, tenant_id, question_id, platform_code, account_id, proxy_id, status)
			VALUES (?, ?, ?, 'deepseek', ?, 9001, ?)`, taskID, tenantID, questionID, accountID, status).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Raw("SELECT id FROM metric_queries WHERE task_id = ? AND status = 'pending'", taskID).Scan(&pendingID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Raw("SELECT id FROM metric_queries WHERE task_id = ? AND status = 'done'", taskID).Scan(&doneID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO metric_query_waiters
		(query_id, task_id, tenant_id, account_id, proxy_id, wait_reason)
		VALUES (?, ?, ?, ?, 9001, 'capacity')`, pendingID, taskID, tenantID, accountID).Error; err != nil {
		t.Fatal(err)
	}
	return accountID, taskID, pendingID, doneID
}

func TestAccountRouteMigrationRebindsOnlyPendingMySQL(t *testing.T) {
	db := openRepairMySQL(t)
	accountID, _, pendingID, doneID := seedAccountRoute(t, db)
	ctx := context.Background()
	m, err := BuildAccountRouteManifest(ctx, db, accountID, 9002)
	if err != nil {
		t.Fatal(err)
	}
	if m.SourceProxyID != 9001 || m.SourcePinned || m.PendingQueries != 1 {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	validated := 0
	check := func(_ context.Context, gotAccount, gotProxy int64) error {
		validated++
		if gotAccount != accountID || gotProxy != 9002 {
			t.Fatalf("wrong validation target: %d %d", gotAccount, gotProxy)
		}
		return nil
	}
	if err := ApplyAccountRouteMigration(ctx, db, m, m.SHA256, strings.Repeat("a", 64), "operator", check); err != nil {
		t.Fatal(err)
	}
	if validated != 1 {
		t.Fatalf("validator called %d times", validated)
	}
	var binding struct{ ProxyID int64 }
	if err := db.Table("proxy_assignments").Select("proxy_id").Where("platform_code = 'deepseek' AND account_id = ?", accountID).Take(&binding).Error; err != nil || binding.ProxyID != 9002 {
		t.Fatalf("binding: %+v %v", binding, err)
	}
	var pending, done struct{ ProxyID int64 }
	if err := db.Table("metric_queries").Select("proxy_id").Where("id = ?", pendingID).Take(&pending).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Table("metric_queries").Select("proxy_id").Where("id = ?", doneID).Take(&done).Error; err != nil {
		t.Fatal(err)
	}
	if pending.ProxyID != 9002 || done.ProxyID != 9001 {
		t.Fatalf("query routes pending=%d done=%d", pending.ProxyID, done.ProxyID)
	}
	if repairCount(t, db, "metric_query_waiters", "query_id = ? AND proxy_id = 9002", pendingID) != 1 ||
		repairCount(t, db, "metric_account_route_audits", "account_id = ?", accountID) != 1 {
		t.Fatal("missing waiter update or audit")
	}
}

func TestAccountRouteMigrationFailsBeforeChangingRouteMySQL(t *testing.T) {
	db := openRepairMySQL(t)
	accountID, _, pendingID, _ := seedAccountRoute(t, db)
	ctx := context.Background()
	m, err := BuildAccountRouteManifest(ctx, db, accountID, 9002)
	if err != nil {
		t.Fatal(err)
	}
	check := func(context.Context, int64, int64) error { return errors.New("login unavailable") }
	if err := ApplyAccountRouteMigration(ctx, db, m, m.SHA256, strings.Repeat("a", 64), "operator", check); err == nil {
		t.Fatal("failed validation changed route")
	}
	if err := db.Exec("UPDATE platform_accounts SET credential_version = 4 WHERE id = ?", accountID).Error; err != nil {
		t.Fatal(err)
	}
	if err := ApplyAccountRouteMigration(ctx, db, m, m.SHA256, strings.Repeat("a", 64), "operator",
		func(context.Context, int64, int64) error { return nil }); !errors.Is(err, ErrManifestDrift) {
		t.Fatalf("credential drift accepted: %v", err)
	}
	if repairCount(t, db, "proxy_assignments", "platform_code = 'deepseek' AND account_id = ?", accountID) != 0 ||
		repairCount(t, db, "metric_query_waiters", "query_id = ? AND proxy_id = 9001", pendingID) != 1 {
		t.Fatal("failed migration modified route")
	}
}
