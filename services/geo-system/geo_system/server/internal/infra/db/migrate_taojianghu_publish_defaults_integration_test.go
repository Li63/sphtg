package db

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

func TestTaojianghuPublishDefaultsMigration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run taojianghu publish defaults migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	const database = "geo_taojianghu_defaults_test"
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
	if err := m.Migrate(197); err != nil {
		t.Fatalf("migrate to 197: %v", err)
	}

	for _, seed := range []struct {
		name, platform, config string
	}{
		{name: "空配置", platform: "taojianghu", config: "NULL"},
		{name: "非对象配置", platform: "taojianghu", config: `'[]'`},
		{name: "旧分类", platform: "taojianghu", config: `'{"topic_id":"999","category_code":"fitment"}'`},
		{name: "保留其他键", platform: "taojianghu", config: `'{"topic_id":"888","category_code":"computer","keep":"yes"}'`},
		{name: "其他平台", platform: "toutiao", config: `'{"keep":"unchanged"}'`},
	} {
		if _, err := testDB.Exec(`INSERT INTO platform_accounts
			(tenant_id, platform_code, account_name, cookies_cipher, extra_config)
			VALUES (1, ?, ?, '', `+seed.config+`)`, seed.platform, seed.name); err != nil {
			t.Fatalf("seed %s: %v", seed.name, err)
		}
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("apply migration 198: %v", err)
	}

	for _, name := range []string{"空配置", "非对象配置", "旧分类", "保留其他键"} {
		var topicID, categoryCode string
		if err := testDB.QueryRow(`SELECT
			JSON_UNQUOTE(JSON_EXTRACT(extra_config, '$.topic_id')),
			JSON_UNQUOTE(JSON_EXTRACT(extra_config, '$.category_code'))
			FROM platform_accounts WHERE account_name = ?`, name).Scan(&topicID, &categoryCode); err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if topicID != "122601" || categoryCode != "synthesis" {
			t.Fatalf("%s defaults=%q/%q", name, topicID, categoryCode)
		}
	}

	var kept string
	if err := testDB.QueryRow(`SELECT JSON_UNQUOTE(JSON_EXTRACT(extra_config, '$.keep'))
		FROM platform_accounts WHERE account_name = '保留其他键'`).Scan(&kept); err != nil || kept != "yes" {
		t.Fatalf("unrelated config=%q err=%v", kept, err)
	}
	var other string
	if err := testDB.QueryRow(`SELECT JSON_UNQUOTE(JSON_EXTRACT(extra_config, '$.keep'))
		FROM platform_accounts WHERE account_name = '其他平台'`).Scan(&other); err != nil || other != "unchanged" {
		t.Fatalf("other platform config=%q err=%v", other, err)
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("rollback migration 198: %v", err)
	}
	var topicID, categoryCode string
	if err := testDB.QueryRow(`SELECT
		JSON_UNQUOTE(JSON_EXTRACT(extra_config, '$.topic_id')),
		JSON_UNQUOTE(JSON_EXTRACT(extra_config, '$.category_code'))
		FROM platform_accounts WHERE account_name = '旧分类'`).Scan(&topicID, &categoryCode); err != nil {
		t.Fatal(err)
	}
	if topicID != "122601" || categoryCode != "synthesis" {
		t.Fatalf("no-op rollback unexpectedly changed defaults=%q/%q", topicID, categoryCode)
	}
}
