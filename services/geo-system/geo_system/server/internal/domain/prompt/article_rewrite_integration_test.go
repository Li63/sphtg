package prompt

import (
	"database/sql"
	"errors"
	"os"
	"testing"

	mysqldriver "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// TestArticleRewritePromptPersistenceIntegration exercises the singleton and
// node-cache semantics against real MySQL. TEST_MYSQL_ADMIN_DSN must point to
// an account allowed to create/drop this dedicated test database.
func TestArticleRewritePromptPersistenceIntegration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run article rewrite prompt integration test")
	}
	const database = "geo_article_rewrite_prompt_test"
	db := openRewritePromptTestDB(t, adminDSN, database)
	if err := db.AutoMigrate(&Template{}, &Category{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	svc := NewService(db)

	first, err := svc.SaveArticleRewritePrompt("first quality policy", true, 7)
	if err != nil {
		t.Fatalf("initial save: %v", err)
	}
	if first.Code != ArticleRewritePromptCode || first.Version != 1 || first.Enabled != 1 {
		t.Fatalf("initial row=%+v", first)
	}
	second, err := svc.SaveArticleRewritePrompt("second quality policy", true, 8)
	if err != nil {
		t.Fatalf("published update: %v", err)
	}
	if second.Version != 2 || second.Content != "second quality policy" {
		t.Fatalf("updated row=%+v", second)
	}

	zero := int64(0)
	rows, total, err := svc.List(ListOpts{
		TenantID: &zero, OwnerAgentIn: []int64{0},
		Page: 1, PageSize: 20,
	})
	if err != nil || total != 0 || len(rows) != 0 {
		t.Fatalf("internal prompt leaked from list: total=%d rows=%d err=%v", total, len(rows), err)
	}
	if _, err := svc.CopyToTenant(second.ID, 10, 20, 0); err == nil {
		t.Fatal("tenant copy should reject internal prompt")
	}
	if _, _, err := svc.CopyToAgent(second.ID, 30, 20); err == nil {
		t.Fatal("agent copy should reject internal prompt")
	}
	if err := svc.Create(&Template{Code: ArticleRewritePromptCode, Name: "bad", Content: "bad"}); err == nil {
		t.Fatal("generic create should reject reserved code")
	}
	if err := svc.Update(&Template{ID: second.ID, Name: "bad", Content: "bad", Enabled: 1}); err == nil {
		t.Fatal("generic update should reject reserved prompt")
	}
	if err := svc.SetEnabled(second.ID, 0); err == nil {
		t.Fatal("generic enable endpoint should reject reserved prompt")
	}

	// Shared migration seeds the row on nodes too. Until a center-origin source
	// ID exists, node startup must keep that seed unavailable.
	if err := svc.PrepareNodeArticleRewritePromptCache(); err != nil {
		t.Fatalf("prepare node cache: %v", err)
	}
	if _, err := svc.GetActiveArticleRewritePrompt(); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("unsynchronized node cache unexpectedly active: %v", err)
	}

	active, err := svc.ImportArticleRewritePrompt(Template{
		ID: 99, Code: ArticleRewritePromptCode, Name: "managed", Content: "synced policy",
		Description: "managed", IsSystem: 1, Enabled: 1, Version: 5,
	})
	if err != nil {
		t.Fatalf("first node sync: %v", err)
	}
	if active.SourceSystemID != 99 || active.Version != 5 || active.ContentLocked != 1 {
		t.Fatalf("node cache audit fields=%+v", active)
	}
	// No mutation represents an offline interval: the last successful cache
	// remains executable.
	if cached, err := svc.GetActiveArticleRewritePrompt(); err != nil || cached.Version != 5 {
		t.Fatalf("offline cache unavailable: cached=%+v err=%v", cached, err)
	}

	if _, err := svc.ImportArticleRewritePrompt(Template{
		ID: 99, Code: ArticleRewritePromptCode, Name: "managed", Content: "synced policy",
		Enabled: 0, Version: 6,
	}); err != nil {
		t.Fatalf("disabled sync: %v", err)
	}
	if _, err := svc.GetActiveArticleRewritePrompt(); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("disabled center prompt still active: %v", err)
	}
}

func openRewritePromptTestDB(t *testing.T, adminDSN, database string) *gorm.DB {
	t.Helper()
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	if _, err := admin.Exec("DROP DATABASE IF EXISTS `" + database + "`"); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec("CREATE DATABASE `" + database + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec("DROP DATABASE IF EXISTS `" + database + "`") })
	cfg, err := mysqldriver.ParseDSN(adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	cfg.DBName = database
	db, err := gorm.Open(mysql.Open(cfg.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	return db
}
