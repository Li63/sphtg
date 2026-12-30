package db

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

func TestMetricFailureDiagnosticsMigration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run metric failure diagnostics migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	const database = "geo_metric_failure_diagnostics_test"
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
	if err := m.Migrate(216); err != nil {
		t.Fatalf("migrate to 216: %v", err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("apply migration 217: %v", err)
	}
	if version, dirty, err := m.Version(); err != nil || dirty || version != 217 {
		t.Fatalf("migration version after up = %d dirty=%v err=%v, want 217/false/nil", version, dirty, err)
	}
	var columns int
	if err := testDB.QueryRow(`SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema=DATABASE() AND table_name='metric_queries'
		AND column_name IN ('failure_stage','failure_reason','dispatch_state')
		AND is_nullable='NO' AND column_default=''`).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	if columns != 3 {
		t.Fatalf("diagnostic columns with non-null empty defaults = %d, want 3", columns)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("rollback migration 217: %v", err)
	}
	if version, dirty, err := m.Version(); err != nil || dirty || version != 216 {
		t.Fatalf("migration version after down = %d dirty=%v err=%v, want 216/false/nil", version, dirty, err)
	}
	if err := testDB.QueryRow(`SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema=DATABASE() AND table_name='metric_queries'
		AND column_name IN ('failure_stage','failure_reason','dispatch_state')`).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	if columns != 0 {
		t.Fatalf("rollback left %d diagnostic columns, want 0", columns)
	}
}
