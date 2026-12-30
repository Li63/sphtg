package db

import (
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

func TestDesktopDryRunMigrationMySQL(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run desktop dry-run migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })

	// Use a unique test-only schema so the migration never touches an existing
	// database. Cleanup only removes the schema created by this test.
	database := fmt.Sprintf("geo_desktop_dry_run_migration_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE DATABASE `" + database + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec("DROP DATABASE `" + database + "`"); err != nil {
			t.Errorf("drop test-only database: %v", err)
		}
	})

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
	if err := m.Migrate(214); err != nil {
		t.Fatalf("migrate to 214: %v", err)
	}
	if count := schemaTableCount(t, testDB, database, "desktop_publish_dry_runs"); count != 0 {
		t.Fatalf("dry-run table before migration 215: %d", count)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("apply migration 215: %v", err)
	}
	if version, dirty, err := m.Version(); err != nil || dirty || version != 215 {
		t.Fatalf("migration version=%d dirty=%v err=%v, want 215/false/nil", version, dirty, err)
	}
	if count := schemaTableCount(t, testDB, database, "desktop_publish_dry_runs"); count != 1 {
		t.Fatalf("dry-run table after migration 215: %d", count)
	}
	for _, column := range []string{"tenant_id", "account_id", "article_id", "device_id", "client_version",
		"snapshot_digest", "status", "platform_post_id", "opened_editor", "checkpoint_requested", "completed_at"} {
		if count := schemaColumnCount(t, testDB, database, "desktop_publish_dry_runs", column); count != 1 {
			t.Fatalf("desktop_publish_dry_runs.%s count=%d, want 1", column, count)
		}
	}
	for _, index := range []string{"PRIMARY", "idx_desktop_dry_run_target", "idx_desktop_dry_run_expiry"} {
		var count int
		if err := testDB.QueryRow(`SELECT COUNT(DISTINCT index_name) FROM information_schema.statistics
			WHERE table_schema = ? AND table_name = 'desktop_publish_dry_runs' AND index_name = ?`, database, index).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("dry-run index %s count=%d, want 1", index, count)
		}
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("revert migration 215: %v", err)
	}
	if count := schemaTableCount(t, testDB, database, "desktop_publish_dry_runs"); count != 0 {
		t.Fatalf("dry-run table after rollback: %d", count)
	}
}

func schemaTableCount(t *testing.T, db *sql.DB, database, table string) int {
	t.Helper()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = ? AND table_name = ?`,
		database, table).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}
