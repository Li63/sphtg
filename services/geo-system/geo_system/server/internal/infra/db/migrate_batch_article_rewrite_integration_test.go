package db

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

// TestBatchArticleRewriteMigration verifies migration 0197 defaults historical
// tasks to single-pass, persists one server-only prompt snapshot per batch and
// removes all three columns on rollback.
func TestBatchArticleRewriteMigration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run batch article rewrite migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	const database = "geo_batch_article_rewrite_test"
	if _, err := admin.Exec("DROP DATABASE IF EXISTS `" + database + "`"); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec("CREATE DATABASE `" + database + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec("DROP DATABASE IF EXISTS `" + database + "`") //nolint:errcheck

	db, err := sql.Open("mysql", dsnWithDatabase(adminDSN, database))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m, err := newMigrateFromSQLDB(db)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close() //nolint:errcheck
	if err := m.Migrate(196); err != nil {
		t.Fatalf("migrate to 196: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO batch_tasks (tenant_id, name, total, status) VALUES (1, '历史批次', 1, 'done')`); err != nil {
		t.Fatalf("seed historical batch: %v", err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("apply migration 197: %v", err)
	}

	var enabled, version int
	var content sql.NullString
	if err := db.QueryRow(`SELECT optimize_for_llm, rewrite_prompt_version, rewrite_prompt_content FROM batch_tasks WHERE name='历史批次'`).Scan(&enabled, &version, &content); err != nil {
		t.Fatal(err)
	}
	if enabled != 0 || version != 0 || content.Valid {
		t.Fatalf("historical defaults=%d/%d/%+v", enabled, version, content)
	}
	if _, err := db.Exec(`UPDATE batch_tasks SET optimize_for_llm=1, rewrite_prompt_version=8, rewrite_prompt_content='locked policy' WHERE name='历史批次'`); err != nil {
		t.Fatalf("persist snapshot: %v", err)
	}
	var got string
	if err := db.QueryRow(`SELECT rewrite_prompt_content FROM batch_tasks WHERE name='历史批次'`).Scan(&got); err != nil || got != "locked policy" {
		t.Fatalf("snapshot=%q err=%v", got, err)
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("rollback migration 197: %v", err)
	}
	for _, column := range []string{"optimize_for_llm", "rewrite_prompt_version", "rewrite_prompt_content"} {
		var count int
		err := db.QueryRow(`SELECT COUNT(*)
			FROM information_schema.columns
			WHERE table_schema = ? AND table_name = 'batch_tasks' AND column_name = ?`, database, column).Scan(&count)
		if err != nil {
			t.Fatalf("inspect rollback column %s: %v", column, err)
		}
		if count != 0 {
			t.Fatalf("column %s still exists after rollback", column)
		}
	}
}
