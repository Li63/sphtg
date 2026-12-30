package db

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

// TestArticlesAIGeneratedMigration 验证 0233 对历史文章的回填及新文章默认手动(0)的行为。
// 使用 TEST_MYSQL_ADMIN_DSN 连接管理员并创建/删除专用测试库。
func TestArticlesAIGeneratedMigration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run articles ai_generated migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	const database = "geo_articles_ai_generated_test"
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
	if err := m.Migrate(232); err != nil {
		t.Fatalf("migrate to 232: %v", err)
	}

	legacyRows := []struct {
		title string
		model string
		want  bool
	}{
		{title: "历史手写文章", model: "", want: false},
		{title: "历史AI文章", model: "model-a", want: true},
	}
	for _, row := range legacyRows {
		if _, err := db.Exec(`INSERT INTO articles
			(tenant_id, title, content, content_md, prompt_snapshot, model_snapshot, status)
			VALUES (1, ?, '正文', '正文', '', ?, 'approved')`, row.title, row.model); err != nil {
			t.Fatalf("seed %s: %v", row.title, err)
		}
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("apply migration 233: %v", err)
	}

	for _, row := range legacyRows {
		var got bool
		if err := db.QueryRow("SELECT ai_generated FROM articles WHERE title = ?", row.title).Scan(&got); err != nil {
			t.Fatalf("query %s: %v", row.title, err)
		}
		if got != row.want {
			t.Errorf("%s ai_generated=%v, want %v", row.title, got, row.want)
		}
	}

	// 迁移后新写入的文章（即使带 model_snapshot）默认 ai_generated = 0（手动）。
	if _, err := db.Exec(`INSERT INTO articles
		(tenant_id, title, content, content_md, prompt_snapshot, model_snapshot, status)
		VALUES (1, '上线后新AI文章', '正文', '正文', '', 'model-b', 'approved')`); err != nil {
		t.Fatalf("insert new article: %v", err)
	}
	var gotNew bool
	if err := db.QueryRow("SELECT ai_generated FROM articles WHERE title = '上线后新AI文章'").Scan(&gotNew); err != nil {
		t.Fatalf("query new article: %v", err)
	}
	if gotNew {
		t.Errorf("new article ai_generated=%v, want false", gotNew)
	}
}
