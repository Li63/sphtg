package db

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

func TestDesktopOpenSessionMigration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run desktop open-session migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	const database = "geo_desktop_open_session_migration_test"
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
	if err := m.Migrate(200); err != nil {
		t.Fatalf("migrate to 200: %v", err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("apply migration 201: %v", err)
	}

	insert := `INSERT INTO desktop_login_sessions
		(id, tenant_id, user_id, device_id, client_request_id, kind, platform_code, mode,
		 target_account_id, expected_credential_version, status, manifest, expires_at)
		VALUES (?, 1, 2, ?, ?, 'metric', 'doubao', ?, 77, 3, ?, '{}', DATE_ADD(NOW(), INTERVAL 30 MINUTE))`
	if _, err := testDB.Exec(insert,
		"11111111-1111-4111-8111-111111111111", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		"bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", "open", "waiting_credentials"); err != nil {
		t.Fatalf("insert active open session: %v", err)
	}
	if _, err := testDB.Exec(insert,
		"22222222-2222-4222-8222-222222222222", "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
		"dddddddd-dddd-4ddd-8ddd-dddddddddddd", "relogin", "uploaded"); err == nil {
		t.Fatal("active open session did not occupy the shared account lease")
	}
	if _, err := testDB.Exec(`UPDATE desktop_login_sessions SET status='cancelled' WHERE target_account_id=77`); err != nil {
		t.Fatal(err)
	}
	if _, err := testDB.Exec(insert,
		"22222222-2222-4222-8222-222222222222", "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
		"dddddddd-dddd-4ddd-8ddd-dddddddddddd", "relogin", "uploaded"); err != nil {
		t.Fatalf("terminal open session should release account lease: %v", err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("rollback migration 201: %v", err)
	}
}
