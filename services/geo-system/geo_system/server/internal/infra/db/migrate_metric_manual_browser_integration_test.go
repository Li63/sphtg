package db

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

// TestMetricManualBrowserMigration 验证 0188 的目标账号字段、活动槽唯一约束和 down 回滚。
// 使用 TEST_MYSQL_ADMIN_DSN 连接管理员并创建/删除专用测试库。
func TestMetricManualBrowserMigration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run metric manual browser migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	const database = "geo_metric_manual_browser_test"
	if _, err := admin.Exec("DROP DATABASE IF EXISTS `" + database + "`"); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec("CREATE DATABASE `" + database + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec("DROP DATABASE IF EXISTS `" + database + "`") //nolint:errcheck

	db, err := sql.Open("mysql", dsnWithDatabase(adminDSN, database))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m, err := newMigrateFromSQLDB(db)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close() //nolint:errcheck
	if err := m.Migrate(187); err != nil {
		t.Fatalf("migrate to 187: %v", err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("apply migration 188: %v", err)
	}

	insert := func(target int64, status, phase string) error {
		_, err := db.Exec(`INSERT INTO metric_login_sessions
			(tenant_id, platform_code, account_id, target_account_id, status, qrcode_image,
			 proxy_id, worker_id, expires_at, note, created_by, phase)
			VALUES (1, 'doubao', 0, ?, ?, '', 0, '', DATE_ADD(NOW(), INTERVAL 30 MINUTE), '', 1, ?)`,
			target, status, phase)
		return err
	}

	if err := insert(101, "waiting", "manual_browse"); err != nil {
		t.Fatalf("insert first active target slot: %v", err)
	}
	if err := insert(101, "waiting", "interactive_login"); err == nil {
		t.Fatal("same target account should not allow a concurrent relogin/manual session")
	}
	if _, err := db.Exec("UPDATE metric_login_sessions SET status = 'cancelled' WHERE target_account_id = 101"); err != nil {
		t.Fatal(err)
	}
	if err := insert(101, "waiting", "interactive_login"); err != nil {
		t.Fatalf("terminal session should release target slot: %v", err)
	}
	if err := insert(0, "waiting", "interactive_login"); err != nil {
		t.Fatalf("new-account login target=0 should not occupy slot: %v", err)
	}
	if err := insert(0, "waiting", "interactive_login"); err != nil {
		t.Fatalf("multiple new-account logins should remain allowed: %v", err)
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("rollback migration 188: %v", err)
	}
	var columns int
	if err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema = DATABASE() AND table_name = 'metric_login_sessions'
		  AND column_name IN ('target_account_id', 'active_target_account_id')`).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	if columns != 0 {
		t.Fatalf("rollback left %d manual browser columns, want 0", columns)
	}
}
