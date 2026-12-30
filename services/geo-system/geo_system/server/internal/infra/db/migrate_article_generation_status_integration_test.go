package db

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

// TestArticleGenerationStatusMigration 验证 0186 对四类历史文章的回填口径。
// 使用 TEST_MYSQL_ADMIN_DSN 连接管理员并创建/删除专用测试库。
func TestArticleGenerationStatusMigration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run article generation status migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	const database = "geo_article_generation_status_test"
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
	if err := m.Migrate(185); err != nil {
		t.Fatalf("migrate to 185: %v", err)
	}

	rows := []struct {
		title      string
		batchID    int
		status     string
		model      string
		reviewNote string
		want       string
	}{
		{title: "手写文章", status: "approved", want: ""},
		{title: "AI 成功稿", batchID: 1, status: "approved", model: "model-a", want: "succeeded"},
		{title: "质量待确认", batchID: 1, status: "draft", model: "model-a", reviewNote: "模型输出容量不足，已保留结果；请人工检查补全后再发布", want: "needs_review"},
		{title: "计费暂缓", batchID: 1, status: "draft", model: "model-a", reviewNote: "生成扣费失败，文章已保存为计费暂缓草稿", want: "billing_hold"},
	}
	for _, row := range rows {
		if _, err := db.Exec(`INSERT INTO articles
			(tenant_id, batch_task_id, title, content, content_md, prompt_snapshot, model_snapshot, status, review_note)
			VALUES (1, ?, ?, '正文', '正文', '', ?, ?, ?)`, row.batchID, row.title, row.model, row.status, row.reviewNote); err != nil {
			t.Fatalf("seed %s: %v", row.title, err)
		}
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("apply migration 186: %v", err)
	}

	for _, row := range rows {
		var got string
		if err := db.QueryRow("SELECT generation_status FROM articles WHERE title = ?", row.title).Scan(&got); err != nil {
			t.Fatalf("query %s: %v", row.title, err)
		}
		if got != row.want {
			t.Errorf("%s generation_status=%q, want %q", row.title, got, row.want)
		}
	}
}
