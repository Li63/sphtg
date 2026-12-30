package db

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

func TestMetricGuidedSnapshotMigration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run guided snapshot migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	const database = "geo_metric_guided_snapshot_test"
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
	if err := m.Migrate(201); err != nil {
		t.Fatalf("migrate to 201: %v", err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("apply migration 202: %v", err)
	}
	if version, dirty, err := m.Version(); err != nil || dirty || version != 202 {
		t.Fatalf("migration version after one step = %d dirty=%v err=%v, want 202/false/nil", version, dirty, err)
	}

	var resultModeDefault string
	if err := testDB.QueryRow(`SELECT column_default FROM information_schema.columns
		WHERE table_schema=DATABASE() AND table_name='metric_queries' AND column_name='result_mode'`).Scan(&resultModeDefault); err != nil {
		t.Fatal(err)
	}
	if resultModeDefault != "natural" {
		t.Fatalf("result_mode default = %q, want natural", resultModeDefault)
	}
	var auditColumns int
	if err := testDB.QueryRow(`SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema=DATABASE() AND table_name='metric_guided_snapshots' AND column_name IN
		('natural_duration_ms','natural_mention_rank','guided_duration_ms','guided_mention_rank','guided_error_code')`).Scan(&auditColumns); err != nil {
		t.Fatal(err)
	}
	if auditColumns != 5 {
		t.Fatalf("guided round audit columns = %d, want 5", auditColumns)
	}
	insert := `INSERT INTO metric_guided_snapshots
		(tenant_id, task_id, query_id, platform_code, enterprise_name, question, guidance_prompt, status)
		VALUES (1, 2, 3, 'doubao', '陕西企来客科技有限公司', '问题', '固定引导', 'succeeded')`
	if _, err := testDB.Exec(insert); err != nil {
		t.Fatalf("insert guided snapshot: %v", err)
	}
	if _, err := testDB.Exec(insert); err == nil {
		t.Fatal("duplicate query_id should violate guided snapshot uniqueness")
	}
	var naturalDuration, naturalRank, guidedDuration, guidedRank int
	var guidedErrorCode string
	if err := testDB.QueryRow(`SELECT natural_duration_ms, natural_mention_rank,
		guided_duration_ms, guided_mention_rank, guided_error_code
		FROM metric_guided_snapshots WHERE query_id=3`).Scan(
		&naturalDuration, &naturalRank, &guidedDuration, &guidedRank, &guidedErrorCode,
	); err != nil {
		t.Fatal(err)
	}
	if naturalDuration != 0 || naturalRank != 0 || guidedDuration != 0 || guidedRank != 0 || guidedErrorCode != "" {
		t.Fatalf("round audit defaults = %d/%d/%d/%d/%q, want zero values", naturalDuration, naturalRank, guidedDuration, guidedRank, guidedErrorCode)
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("rollback migration 202: %v", err)
	}
	if version, dirty, err := m.Version(); err != nil || dirty || version != 201 {
		t.Fatalf("migration version after rollback = %d dirty=%v err=%v, want 201/false/nil", version, dirty, err)
	}
	var columns int
	if err := testDB.QueryRow(`SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema=DATABASE() AND
		((table_name='metric_queries' AND column_name IN ('result_mode','guidance_brand_name')) OR
		 (table_name='metric_tasks' AND column_name='archived_at'))`).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	if columns != 0 {
		t.Fatalf("rollback left %d guided/archive columns, want 0", columns)
	}
	var tables int
	if err := testDB.QueryRow(`SELECT COUNT(*) FROM information_schema.tables
		WHERE table_schema=DATABASE() AND table_name='metric_guided_snapshots'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Fatalf("rollback left metric_guided_snapshots table count=%d, want 0", tables)
	}
}
