package db

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

// TestDesktopLoginMigration verifies the v2 credential columns, desktop
// device/session tables and the generated-column uniqueness guard used to
// serialize concurrent relogins for one platform account.
func TestDesktopLoginMigration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run desktop login migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	const database = "geo_desktop_login_migration_test"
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
	if err := m.Migrate(198); err != nil {
		t.Fatalf("migrate to 198: %v", err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("apply migration 199: %v", err)
	}

	for _, check := range []struct {
		table, column string
	}{
		{"platform_accounts", "credential_version"},
		{"platform_accounts", "platform_subject_hash"},
		{"platform_accounts", "bundle_schema_version"},
		{"selfmedia_login_sessions", "expected_credential_version"},
		{"metric_login_sessions", "expected_credential_version"},
		{"desktop_login_sessions", "validation_egress"},
		{"desktop_login_sessions", "validation_proxy_id"},
	} {
		if count := schemaColumnCount(t, testDB, database, check.table, check.column); count != 1 {
			t.Fatalf("missing %s.%s", check.table, check.column)
		}
	}

	insert := `INSERT INTO desktop_login_sessions
		(id, tenant_id, user_id, device_id, client_request_id, kind, platform_code, mode,
		 target_account_id, expected_credential_version, status, manifest, expires_at)
		VALUES (?, 1, 2, ?, ?, 'selfmedia', 'toutiao', 'relogin', 99, 0, ?, '{}', DATE_ADD(NOW(), INTERVAL 15 MINUTE))`
	if _, err := testDB.Exec(insert,
		"11111111-1111-4111-8111-111111111111", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		"bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", "waiting_credentials"); err != nil {
		t.Fatalf("insert first active relogin: %v", err)
	}
	if _, err := testDB.Exec(insert,
		"22222222-2222-4222-8222-222222222222", "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
		"dddddddd-dddd-4ddd-8ddd-dddddddddddd", "uploaded"); err == nil {
		t.Fatal("second active relogin for one account bypassed unique guard")
	}
	if _, err := testDB.Exec(`UPDATE desktop_login_sessions SET status='success' WHERE target_account_id=99`); err != nil {
		t.Fatal(err)
	}
	if _, err := testDB.Exec(insert,
		"22222222-2222-4222-8222-222222222222", "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
		"dddddddd-dddd-4ddd-8ddd-dddddddddddd", "uploaded"); err != nil {
		t.Fatalf("terminal predecessor should release active relogin guard: %v", err)
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("rollback migration 199: %v", err)
	}
	for _, table := range []string{"desktop_devices", "desktop_login_sessions"} {
		var count int
		if err := testDB.QueryRow(`SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=? AND table_name=?`, database, table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("table %s still exists after rollback", table)
		}
	}
	if count := schemaColumnCount(t, testDB, database, "platform_accounts", "credential_version"); count != 0 {
		t.Fatal("platform_accounts.credential_version still exists after rollback")
	}
}

func schemaColumnCount(t *testing.T, db *sql.DB, database, table, column string) int {
	t.Helper()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema=? AND table_name=? AND column_name=?`, database, table, column).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}
