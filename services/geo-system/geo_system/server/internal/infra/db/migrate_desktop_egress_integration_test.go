package db

import (
	"database/sql"
	"os"
	"testing"
)

func TestDesktopEgressMigration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run desktop egress migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	const database = "geo_desktop_egress_migration_test"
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
	if err := m.Migrate(202); err != nil {
		t.Fatalf("migrate to 202: %v", err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("apply migration 203: %v", err)
	}
	for _, check := range []struct{ table, column string }{
		{"platform_accounts", "credential_egress_mode"},
		{"platform_accounts", "credential_proxy_id"},
		{"platform_accounts", "credential_egress_verified_at"},
		{"desktop_login_sessions", "locked_egress"},
		{"desktop_login_sessions", "locked_proxy_id"},
		{"desktop_login_sessions", "route_source"},
		{"desktop_egress_tokens", "token_hash"},
		{"desktop_egress_tokens", "used_at"},
	} {
		if count := schemaColumnCount(t, testDB, database, check.table, check.column); count != 1 {
			t.Fatalf("missing %s.%s", check.table, check.column)
		}
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("rollback migration 203: %v", err)
	}
	if count := schemaColumnCount(t, testDB, database, "platform_accounts", "credential_egress_mode"); count != 0 {
		t.Fatal("credential_egress_mode remains after rollback")
	}
}
