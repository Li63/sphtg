package db

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

func TestProxyFixedRouteCommentMigrationUpAndDown(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run fixed route migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	const database = "geo_proxy_fixed_route_migration_test"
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
	if err := m.Migrate(195); err != nil {
		t.Fatalf("migrate to 195: %v", err)
	}
	if got := organizationProxyComment(t, testDB); got != "自媒体代理IP分配:0=共享池(默认) 1=独享出口IP;仅企业行有意义" {
		t.Fatalf("0195 comment=%q", got)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("apply 0196: %v", err)
	}
	if got := organizationProxyComment(t, testDB); got != "企业固定出口代理:0=普通共享分配;1=企业固定使用一个出口IP,代理可由多家企业共享" {
		t.Fatalf("0196 up comment=%q", got)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("rollback 0196: %v", err)
	}
	if got := organizationProxyComment(t, testDB); got != "自媒体代理IP分配:0=共享池(默认) 1=独享出口IP;仅企业行有意义" {
		t.Fatalf("0196 down comment=%q", got)
	}
}

func organizationProxyComment(t *testing.T, db *sql.DB) string {
	t.Helper()
	var comment string
	if err := db.QueryRow(`SELECT COLUMN_COMMENT FROM information_schema.COLUMNS
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'organizations' AND COLUMN_NAME = 'proxy_dedicated'`).Scan(&comment); err != nil {
		t.Fatal(err)
	}
	return comment
}
