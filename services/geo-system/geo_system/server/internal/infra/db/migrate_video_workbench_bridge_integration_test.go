package db

import (
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

func TestVideoWorkbenchBridgeMigrationMySQL(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run the MySQL migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	database := fmt.Sprintf("geo_video_bridge_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE DATABASE `" + database + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec("DROP DATABASE `" + database + "`") //nolint:errcheck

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
	if err := m.Migrate(212); err != nil {
		t.Fatalf("migrate to 212: %v", err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("apply migration 213: %v", err)
	}

	for _, table := range []string{"video_workbench_account_events", "video_workbench_quotes"} {
		var count int
		if err := testDB.QueryRow(`SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=? AND table_name=?`, database, table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("missing %s", table)
		}
	}
	for _, index := range []string{"uq_video_quote_external", "uq_video_quote_job"} {
		var count int
		if err := testDB.QueryRow(`SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema=? AND table_name='video_workbench_quotes' AND index_name=? AND non_unique=0`, database, index).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("missing unique index %s", index)
		}
	}
}
