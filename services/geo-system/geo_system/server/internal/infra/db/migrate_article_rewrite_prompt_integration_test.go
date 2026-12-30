package db

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

// TestArticleRewritePromptMigration verifies that migration 0194 seeds exactly
// one enabled platform singleton with the expected immutable code and policy.
func TestArticleRewritePromptMigration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run article rewrite prompt migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	const database = "geo_article_rewrite_migration_test"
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
	if err := m.Migrate(194); err != nil {
		t.Fatalf("migrate to 194: %v", err)
	}

	var count, enabled, version int
	var content string
	if err := testDB.QueryRow(`SELECT COUNT(*), MAX(enabled), MAX(version), MAX(content)
		FROM prompt_templates
		WHERE tenant_id=0 AND owner_agent_id=0 AND code='article_llm_rewrite_v1' AND deleted_at IS NULL`).
		Scan(&count, &enabled, &version, &content); err != nil {
		t.Fatal(err)
	}
	if count != 1 || enabled != 1 || version != 1 {
		t.Fatalf("seed count/enabled/version=%d/%d/%d", count, enabled, version)
	}
	for _, required := range []string{"保留初稿", "不确定程度", "二级、三级标题", "关键词堆砌", "表格", "FAQ", "联系方式", "敏感话术", "正文插图"} {
		if !strings.Contains(content, required) {
			t.Fatalf("default policy missing %q", required)
		}
	}

	if err := m.Migrate(218); err != nil {
		t.Fatalf("migrate to 218: %v", err)
	}
	// Recreate the exact untouched legacy default from the guarded migration's
	// comparison value, then prove that only it receives the new policy.
	migration, err := migrationsFS.ReadFile("migrations/0219_article_rewrite_fidelity.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	const needle = "  AND BINARY `content` = BINARY '"
	start := strings.LastIndex(string(migration), needle)
	if start < 0 {
		t.Fatal("guarded legacy content missing from migration")
	}
	legacy := strings.TrimSuffix(strings.TrimSpace(string(migration)[start+len(needle):]), "';")
	if _, err := testDB.Exec(`UPDATE prompt_templates SET content=?, version=1 WHERE code='article_llm_rewrite_v1'`, legacy); err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(219); err != nil {
		t.Fatalf("migrate to 219: %v", err)
	}
	if err := testDB.QueryRow(`SELECT content, version FROM prompt_templates WHERE code='article_llm_rewrite_v1'`).Scan(&content, &version); err != nil {
		t.Fatal(err)
	}
	if version != 2 || !strings.Contains(content, "已有内容清楚时可以不改") {
		t.Fatalf("untouched legacy default not upgraded: version=%d content=%q", version, content)
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("revert 219: %v", err)
	}
	if _, err := testDB.Exec(`UPDATE prompt_templates SET content='管理员自定义策略', version=3 WHERE code='article_llm_rewrite_v1'`); err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(219); err != nil {
		t.Fatalf("reapply 219: %v", err)
	}
	if err := testDB.QueryRow(`SELECT content, version FROM prompt_templates WHERE code='article_llm_rewrite_v1'`).Scan(&content, &version); err != nil {
		t.Fatal(err)
	}
	if content != "管理员自定义策略" || version != 3 {
		t.Fatalf("administrator policy overwritten: version=%d content=%q", version, content)
	}
}
