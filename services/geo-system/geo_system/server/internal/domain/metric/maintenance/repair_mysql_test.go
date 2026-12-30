package maintenance

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/yuanxujie/geo-system/internal/infra/db"
	ormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
	ormlogger "gorm.io/gorm/logger"
)

// The repair transaction and SELECT FOR UPDATE require MySQL. This test uses
// an isolated migrated database and never touches a development/production DB.
func TestRepairPurgesOnlyApprovedTasksAndPreservesBillingMySQL(t *testing.T) {
	gdb := openRepairMySQL(t)
	ctx := context.Background()
	if err := gdb.Exec(`CREATE TABLE IF NOT EXISTS metric_query_waiters (
		query_id BIGINT UNSIGNED NOT NULL PRIMARY KEY,
		task_id BIGINT UNSIGNED NOT NULL,
		tenant_id BIGINT UNSIGNED NOT NULL,
		account_id BIGINT UNSIGNED NOT NULL,
		proxy_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
		wait_reason VARCHAR(24) NOT NULL DEFAULT 'account_busy',
		waiting_since TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		next_eligible_at TIMESTAMP NULL DEFAULT NULL,
		KEY idx_account_fifo (account_id, waiting_since, query_id)
	)`).Error; err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-4 * time.Hour).Truncate(time.Second)
	latest := old.Add(time.Hour)
	insertTask := func(name string, created time.Time) int64 {
		t.Helper()
		res := gdb.Exec(`INSERT INTO metric_tasks (tenant_id, name, platforms, status, stage, created_at)
			VALUES (28, ?, 'qianwen', 'queued', 'asking', ?)`, name, created)
		if res.Error != nil {
			t.Fatal(res.Error)
		}
		var id int64
		if err := gdb.Raw("SELECT id FROM metric_tasks WHERE name = ?", name).Scan(&id).Error; err != nil || id == 0 {
			t.Fatalf("task id: %d %v", id, err)
		}
		return id
	}
	oldID, newID := insertTask("repair-old", old), insertTask("repair-new", latest)
	insertQuestion := func(taskID int64, text string) int64 {
		t.Helper()
		if err := gdb.Exec(`INSERT INTO metric_questions (task_id, tenant_id, dimension, question)
			VALUES (?, 28, 'repair', ?)`, taskID, text).Error; err != nil {
			t.Fatal(err)
		}
		var id int64
		if err := gdb.Raw("SELECT id FROM metric_questions WHERE task_id = ? ORDER BY id DESC LIMIT 1", taskID).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		return id
	}
	insertQuery := func(taskID, questionID int64, status string, started *time.Time) int64 {
		t.Helper()
		if err := gdb.Exec(`INSERT INTO metric_queries (task_id, tenant_id, question_id, platform_code, account_id, status, started_at)
			VALUES (?, 28, ?, 'qianwen', 424, ?, ?)`, taskID, questionID, status, started).Error; err != nil {
			t.Fatal(err)
		}
		var id int64
		if err := gdb.Raw("SELECT id FROM metric_queries WHERE task_id = ? ORDER BY id DESC LIMIT 1", taskID).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		return id
	}
	oldQ1 := insertQuestion(oldID, "old running")
	blockerID := insertQuery(oldID, oldQ1, "running", &old)
	oldQ2 := insertQuestion(oldID, "old pending")
	_ = insertQuery(oldID, oldQ2, "pending", nil)
	newQ1 := insertQuestion(newID, "already failed")
	failedID := insertQuery(newID, newQ1, "failed", nil)
	newQ2 := insertQuestion(newID, "still pending")
	pendingID := insertQuery(newID, newQ2, "pending", nil)
	for _, stmt := range []string{
		`INSERT INTO metric_query_insights (query_id, task_id, tenant_id) VALUES (?, ?, 28)`,
		`INSERT INTO metric_task_query_snapshots (query_id, task_id, stage) VALUES (?, ?, 'sent')`,
		`INSERT INTO metric_guided_snapshots (query_id, task_id, tenant_id, platform_code, enterprise_name, question, guidance_prompt, status)
		 VALUES (?, ?, 28, 'qianwen', 'fixture', 'fixture', 'fixture', 'failed')`,
	} {
		if err := gdb.Exec(stmt, blockerID, oldID).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := gdb.Exec(`INSERT INTO metric_reports
		(task_id, tenant_id, dimensions, competitors, brand_visibility, suggestions, summary_md)
		VALUES (?, 28, '[]', '[]', '{}', '[]', '')`, oldID).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Exec(`INSERT INTO credit_transactions
		(tenant_id, delta, credits_after, biz_type, ref_type, ref_id)
		VALUES (28, -10, 90, 'consume_metric', 'metric_task', ?)`, oldID).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Exec(`INSERT INTO revenue_shares
		(event_type, ref_type, ref_id, payer_tenant_id, gross_cents)
		VALUES ('credit_metric', 'metric_task', ?, 28, 100)`, oldID).Error; err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for _, id := range []int64{oldID, newID} {
		dir := filepath.Join(root, fmt.Sprint(id))
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "shot.png"), []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m, err := BuildManifest(ctx, gdb, 424, blockerID, []int64{oldID}, []int64{newID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(ctx, gdb, m, "wrong hash", root); err == nil {
		t.Fatal("wrong confirmation hash accepted")
	}
	if err := gdb.Exec("UPDATE metric_queries SET status = 'done' WHERE id = ?", pendingID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(ctx, gdb, m, m.SHA256, root); !errors.Is(err, ErrManifestDrift) {
		t.Fatalf("changed query accepted: %v", err)
	}
	if err := gdb.Exec("UPDATE metric_queries SET status = 'pending' WHERE id = ?", pendingID).Error; err != nil {
		t.Fatal(err)
	}
	result, err := Apply(ctx, gdb, m, m.SHA256, root)
	if err != nil {
		t.Fatal(err)
	}
	if result.AlreadyApplied || len(result.DeletedTaskIDs) != 1 || len(result.ResumedTaskIDs) != 1 {
		t.Fatalf("unexpected apply result: %+v", result)
	}
	for _, table := range []string{"metric_questions", "metric_queries", "metric_reports", "metric_query_insights", "metric_guided_snapshots", "metric_task_query_snapshots"} {
		if got := repairCount(t, gdb, table, "task_id = ?", oldID); got != 0 {
			t.Errorf("old task rows remain in %s: %d", table, got)
		}
	}
	if got := repairCount(t, gdb, "metric_tasks", "id = ?", oldID); got != 0 {
		t.Errorf("old task remains: %d", got)
	}
	if got := repairCount(t, gdb, "credit_transactions", "ref_type = 'metric_task' AND ref_id = ?", oldID); got != 1 {
		t.Errorf("credit ledger changed: %d", got)
	}
	if got := repairCount(t, gdb, "revenue_shares", "ref_type = 'metric_task' AND ref_id = ?", oldID); got != 1 {
		t.Errorf("revenue ledger changed: %d", got)
	}
	if got := repairCount(t, gdb, "metric_task_repair_audits", "batch_hash = ?", m.SHA256); got != 2 {
		t.Errorf("audit count: %d", got)
	}
	if got := repairCount(t, gdb, "metric_queries", "id = ? AND status = 'failed'", failedID); got != 1 {
		t.Error("existing failed query was changed")
	}
	if got := repairCount(t, gdb, "metric_queries", "id = ? AND status = 'pending'", pendingID); got != 1 {
		t.Error("pending query was changed")
	}
	if got := repairCount(t, gdb, "metric_query_waiters", "query_id = ? AND account_id = 424", pendingID); got != 1 {
		t.Error("retained query missing durable waiter")
	}
	if _, err := os.Stat(filepath.Join(root, fmt.Sprint(oldID))); !os.IsNotExist(err) {
		t.Errorf("old screenshot directory exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, fmt.Sprint(newID))); err != nil {
		t.Errorf("retained screenshot directory removed: %v", err)
	}
	again, err := Apply(ctx, gdb, m, m.SHA256, root)
	if err != nil || !again.AlreadyApplied {
		t.Fatalf("second apply: %+v %v", again, err)
	}
}

func TestRepairRejectsDispatchLeaseAndTemplateReferencesMySQL(t *testing.T) {
	gdb := openRepairMySQL(t)
	ctx := context.Background()
	if err := gdb.Exec(`CREATE TABLE IF NOT EXISTS metric_query_waiters (
		query_id BIGINT UNSIGNED NOT NULL PRIMARY KEY,
		task_id BIGINT UNSIGNED NOT NULL,
		tenant_id BIGINT UNSIGNED NOT NULL,
		account_id BIGINT UNSIGNED NOT NULL,
		proxy_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
		wait_reason VARCHAR(24) NOT NULL DEFAULT 'account_busy',
		waiting_since TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		next_eligible_at TIMESTAMP NULL DEFAULT NULL
	)`).Error; err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-4 * time.Hour).Truncate(time.Second)
	insertTask := func(name string, created time.Time) {
		t.Helper()
		res := gdb.Exec(`INSERT INTO metric_tasks (tenant_id, name, platforms, status, stage, created_at)
			VALUES (28, ?, 'qianwen', 'queued', 'asking', ?)`, name, created)
		if res.Error != nil {
			t.Fatal(res.Error)
		}
	}
	insertTask("repair-guard-old", old)
	insertTask("repair-guard-new", old.Add(time.Hour))
	insertTask("repair-guard-unrelated", old.Add(2*time.Hour))
	var oldID, newID, unrelatedID int64
	if err := gdb.Raw("SELECT id FROM metric_tasks WHERE name = 'repair-guard-old'").Scan(&oldID).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Raw("SELECT id FROM metric_tasks WHERE name = 'repair-guard-new'").Scan(&newID).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Raw("SELECT id FROM metric_tasks WHERE name = 'repair-guard-unrelated'").Scan(&unrelatedID).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Exec("UPDATE metric_tasks SET status = 'done' WHERE id = ?", unrelatedID).Error; err != nil {
		t.Fatal(err)
	}
	insertQuery := func(taskID int64, status string, started *time.Time) int64 {
		t.Helper()
		if err := gdb.Exec(`INSERT INTO metric_questions (task_id, tenant_id, dimension, question)
			VALUES (?, 28, 'repair', 'guard fixture')`, taskID).Error; err != nil {
			t.Fatal(err)
		}
		var questionID int64
		if err := gdb.Raw("SELECT id FROM metric_questions WHERE task_id = ? ORDER BY id DESC LIMIT 1", taskID).Scan(&questionID).Error; err != nil {
			t.Fatal(err)
		}
		if err := gdb.Exec(`INSERT INTO metric_queries
			(task_id, tenant_id, question_id, platform_code, account_id, status, started_at)
			VALUES (?, 28, ?, 'qianwen', 424, ?, ?)`, taskID, questionID, status, started).Error; err != nil {
			t.Fatal(err)
		}
		var queryID int64
		if err := gdb.Raw("SELECT id FROM metric_queries WHERE task_id = ? ORDER BY id DESC LIMIT 1", taskID).Scan(&queryID).Error; err != nil {
			t.Fatal(err)
		}
		return queryID
	}
	blockerID := insertQuery(oldID, "running", &old)
	_ = insertQuery(oldID, "pending", nil)
	_ = insertQuery(newID, "pending", nil)
	terminalID := insertQuery(unrelatedID, "done", nil)
	m, err := BuildManifest(ctx, gdb, 424, blockerID, []int64{oldID}, []int64{newID})
	if err != nil {
		t.Fatal(err)
	}
	hasDispatchOwner, err := repairColumnExists(gdb, "metric_queries", "dispatch_owner")
	if err != nil {
		t.Fatal(err)
	}
	if !hasDispatchOwner {
		if err := gdb.Exec("ALTER TABLE metric_queries ADD COLUMN dispatch_owner VARCHAR(64) NOT NULL DEFAULT ''").Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := gdb.Exec("UPDATE metric_queries SET dispatch_owner = 'other-owner' WHERE id = ?", terminalID).Error; err != nil {
		t.Fatal(err)
	}
	assertBlocked := func(want string) {
		t.Helper()
		_, err := Apply(ctx, gdb, m, m.SHA256, "")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("Apply error=%v, want %q", err, want)
		}
		if repairCount(t, gdb, "metric_tasks", "id = ?", oldID) != 1 ||
			repairCount(t, gdb, "metric_task_repair_audits", "batch_hash = ?", m.SHA256) != 0 {
			t.Fatal("blocked repair changed task or audit")
		}
	}
	assertBlocked("dispatch leases remain")
	if err := gdb.Exec("UPDATE metric_queries SET dispatch_owner = '' WHERE id = ?", terminalID).Error; err != nil {
		t.Fatal(err)
	}
	hasTemplateRunID, err := repairColumnExists(gdb, "metric_tasks", "template_run_id")
	if err != nil {
		t.Fatal(err)
	}
	hasTemplateRuns, err := repairTableExists(gdb, "metric_template_runs")
	if err != nil {
		t.Fatal(err)
	}
	if hasTemplateRunID != hasTemplateRuns {
		t.Fatal("test database has a partial metric template run migration")
	}
	if !hasTemplateRunID {
		if err := gdb.Exec("ALTER TABLE metric_tasks ADD COLUMN template_run_id BIGINT UNSIGNED NULL").Error; err != nil {
			t.Fatal(err)
		}
		assertBlocked("template run migration is incomplete")
		if err := gdb.Exec(`CREATE TABLE metric_template_runs (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			template_id BIGINT UNSIGNED NOT NULL,
			tenant_id BIGINT UNSIGNED NOT NULL,
			scheduled_slot VARCHAR(24) NOT NULL,
			scheduled_at DATETIME(3) NOT NULL,
			status VARCHAR(20) NOT NULL,
			task_id BIGINT UNSIGNED NULL,
			lease_owner VARCHAR(64) NOT NULL DEFAULT '',
			attempts INT UNSIGNED NOT NULL DEFAULT 0,
			error VARCHAR(500) NOT NULL DEFAULT '',
			created_at DATETIME(3) NOT NULL,
			updated_at DATETIME(3) NOT NULL
		)`).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := gdb.Exec("UPDATE metric_tasks SET template_run_id = 7 WHERE id = ?", oldID).Error; err != nil {
		t.Fatal(err)
	}
	assertBlocked("repair tasks are linked")
	if err := gdb.Exec("UPDATE metric_tasks SET template_run_id = NULL WHERE id = ?", oldID).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Exec(`INSERT INTO metric_template_runs
		(template_id, tenant_id, scheduled_slot, scheduled_at, status, task_id, created_at, updated_at)
		VALUES (999, 28, 'repair-guard-test', NOW(), 'enqueued', ?, NOW(), NOW())`, newID).Error; err != nil {
		t.Fatal(err)
	}
	assertBlocked("template runs reference repair tasks")
	if err := gdb.Exec("DELETE FROM metric_template_runs WHERE task_id = ?", newID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(ctx, gdb, m, m.SHA256, ""); err != nil {
		t.Fatalf("unlinked migrated repair: %v", err)
	}
}

func repairCount(t *testing.T, gdb *gorm.DB, table, predicate string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := gdb.Table(table).Where(predicate, args...).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func openRepairMySQL(t *testing.T) *gorm.DB {
	t.Helper()
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN for isolated MySQL repair test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("geo_metric_repair_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE DATABASE `" + name + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		_ = admin.Close()
		t.Fatal(err)
	}
	cfg, err := mysqldriver.ParseDSN(adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	cfg.DBName, cfg.ParseTime, cfg.MultiStatements = name, true, true
	raw, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.RunMigrationsRaw(raw); err != nil {
		t.Fatal(err)
	}
	gdb, err := gorm.Open(ormmysql.Open(cfg.FormatDSN()), &gorm.Config{Logger: ormlogger.Default.LogMode(ormlogger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = raw.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS `" + name + "`")
		_ = admin.Close()
	})
	return gdb
}
