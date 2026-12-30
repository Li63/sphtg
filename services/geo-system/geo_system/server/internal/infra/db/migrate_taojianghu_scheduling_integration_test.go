package db

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

func TestTaojianghuSchedulingMigration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run taojianghu scheduling migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	const database = "geo_taojianghu_schedule_test"
	if _, err := admin.Exec("DROP DATABASE IF EXISTS `" + database + "`"); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec("CREATE DATABASE `" + database + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec("DROP DATABASE IF EXISTS `" + database + "`") //nolint:errcheck

	testDB, err := sql.Open("mysql", dsnWithDatabase(adminDSN, database))
	if err != nil {
		t.Fatal(err)
	}
	defer testDB.Close()
	m, err := newMigrateFromSQLDB(testDB)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close() //nolint:errcheck
	if err := m.Migrate(199); err != nil {
		t.Fatalf("migrate to 199: %v", err)
	}

	if _, err := testDB.Exec(`INSERT INTO platform_accounts
		(tenant_id, platform_code, account_name, cookies_cipher, status)
		VALUES (1, 'taojianghu', '淘江湖账号', '', 'healthy'),
		       (1, 'toutiao', '其他账号', '', 'healthy')`); err != nil {
		t.Fatal(err)
	}
	if _, err := testDB.Exec(`INSERT INTO publish_records
		(tenant_id, article_id, platform_code, account_id, status, published_at, extra)
		VALUES (1, 1, 'taojianghu', 1, 'success', '2026-09-22 10:00:00', JSON_OBJECT()),
		       (1, 2, 'taojianghu', 1, 'pending', NULL, JSON_OBJECT('kind', 'selfmedia'))`); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("apply migration 200: %v", err)
	}

	var scheduledAt, lastSubmit sql.NullString
	if err := testDB.QueryRow(`SELECT CAST(scheduled_at AS CHAR) FROM publish_records WHERE article_id = 2`).Scan(&scheduledAt); err != nil || !scheduledAt.Valid {
		t.Fatalf("pending scheduled_at=%v err=%v", scheduledAt, err)
	}
	if err := testDB.QueryRow(`SELECT CAST(last_submit_started_at AS CHAR) FROM platform_accounts WHERE id = 1`).Scan(&lastSubmit); err != nil || !lastSubmit.Valid {
		t.Fatalf("last_submit_started_at=%v err=%v", lastSubmit, err)
	}
	var other sql.NullString
	if err := testDB.QueryRow(`SELECT CAST(last_submit_started_at AS CHAR) FROM platform_accounts WHERE id = 2`).Scan(&other); err != nil || other.Valid {
		t.Fatalf("other platform should stay NULL: %v err=%v", other, err)
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("rollback migration 200: %v", err)
	}
	if _, err := testDB.Exec(`SELECT scheduled_at FROM publish_records LIMIT 1`); err == nil {
		t.Fatal("down migration should remove scheduled_at")
	}
}
