package db

import (
	"database/sql"
	"os"
	"testing"
)

func TestRemoveCredentialEgressConstraintsMigration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run credential egress removal migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	const database = "geo_remove_credential_egress_migration_test"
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
	if err := m.Migrate(205); err != nil {
		t.Fatalf("migrate to 205: %v", err)
	}

	removed := []struct{ table, column string }{
		{"platform_accounts", "credential_egress_mode"},
		{"platform_accounts", "credential_proxy_id"},
		{"platform_accounts", "credential_egress_verified_at"},
		{"desktop_login_sessions", "validation_egress"},
		{"desktop_login_sessions", "validation_proxy_id"},
		{"desktop_login_sessions", "route_source"},
	}
	for _, check := range removed {
		if count := schemaColumnCount(t, testDB, database, check.table, check.column); count != 1 {
			t.Fatalf("precondition missing %s.%s", check.table, check.column)
		}
	}
	if _, err := testDB.Exec(`INSERT INTO platform_accounts
		(tenant_id, platform_code, account_name, cookies_cipher, credential_egress_mode, credential_proxy_id)
		VALUES
		(1, 'toutiao', 'historical unknown', 'cipher-1', 'unknown', 0),
		(1, 'sohu', 'historical direct', 'cipher-2', 'direct', 0),
		(1, 'zhihu', 'historical proxy', 'cipher-3', 'proxy', 13)`); err != nil {
		t.Fatalf("insert historical route variants: %v", err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("apply migration 206: %v", err)
	}
	for _, check := range removed {
		if count := schemaColumnCount(t, testDB, database, check.table, check.column); count != 0 {
			t.Fatalf("%s.%s remains after migration", check.table, check.column)
		}
	}
	for _, column := range []string{"locked_egress", "locked_proxy_id"} {
		if count := schemaColumnCount(t, testDB, database, "desktop_login_sessions", column); count != 1 {
			t.Fatalf("desktop session route column %s was removed", column)
		}
	}
	if count := schemaColumnCount(t, testDB, database, "desktop_egress_tokens", "token_hash"); count != 1 {
		t.Fatal("desktop tunnel tokens were removed")
	}
	var accountCount int
	if err := testDB.QueryRow(`SELECT COUNT(*) FROM platform_accounts
		WHERE account_name IN ('historical unknown', 'historical direct', 'historical proxy')`).Scan(&accountCount); err != nil {
		t.Fatal(err)
	}
	if accountCount != 3 {
		t.Fatalf("migration removed historical accounts: count=%d", accountCount)
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("rollback migration 206: %v", err)
	}
	for _, check := range removed {
		if count := schemaColumnCount(t, testDB, database, check.table, check.column); count != 1 {
			t.Fatalf("rollback did not restore %s.%s", check.table, check.column)
		}
	}
	var nonDefaultRoutes int
	if err := testDB.QueryRow(`SELECT COUNT(*) FROM platform_accounts
		WHERE account_name IN ('historical unknown', 'historical direct', 'historical proxy')
		  AND (credential_egress_mode <> 'unknown' OR credential_proxy_id <> 0 OR credential_egress_verified_at IS NOT NULL)`).Scan(&nonDefaultRoutes); err != nil {
		t.Fatal(err)
	}
	if nonDefaultRoutes != 0 {
		t.Fatalf("rollback unexpectedly reconstructed %d historical route values", nonDefaultRoutes)
	}
}
