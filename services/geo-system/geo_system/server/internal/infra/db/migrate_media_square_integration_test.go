package db

import (
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

// TestMediaSquareMultiProviderMigration verifies the two supported upgrade shapes against MySQL:
// an installation with an existing credential row and a fresh/unconfigured installation without one.
// It is opt-in because it creates and drops two dedicated databases.
func TestMediaSquareMultiProviderMigration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run MySQL migration integration tests")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	for _, tc := range []struct {
		name               string
		database           string
		existingCredential bool
		expectedEnabled    int
	}{
		{name: "without old credentials", database: "geo_ms_migration_empty_test", expectedEnabled: 0},
		{name: "with old credentials", database: "geo_ms_migration_existing_test", existingCredential: true, expectedEnabled: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := admin.Exec("DROP DATABASE IF EXISTS `" + tc.database + "`"); err != nil {
				t.Fatal(err)
			}
			if _, err := admin.Exec("CREATE DATABASE `" + tc.database + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
				t.Fatal(err)
			}
			defer admin.Exec("DROP DATABASE IF EXISTS `" + tc.database + "`") //nolint:errcheck

			dsn := dsnWithDatabase(adminDSN, tc.database)
			db, err := sql.Open("mysql", dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()

			m, err := newMigrateFromSQLDB(db)
			if err != nil {
				t.Fatal(err)
			}
			defer m.Close() //nolint:errcheck
			if err := m.Migrate(183); err != nil {
				t.Fatalf("migrate to 183: %v", err)
			}

			if tc.existingCredential {
				if _, err := db.Exec(`INSERT INTO meiti_credentials
					(app_key_cipher, base_url, exclude_keywords, created_at, updated_at)
					VALUES ('encrypted-old-key', 'https://old.example.test', '测试', NOW(), NOW())`); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.Exec(`INSERT INTO meiti_resources (model_id, resource_id, name) VALUES (1, 77, '旧资源')`); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`INSERT INTO meiti_sync_log (tenant_id, model_id, trigger_type, result) VALUES (0, 1, 'auto', 'success')`); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`INSERT INTO meiti_node_callback_outbox (license_id, local_order_id, event) VALUES (1, 9, 'receipt')`); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`INSERT INTO publish_records
				(tenant_id, article_id, platform_code, account_id, status, extra)
				VALUES (1, 1, 'meiti', 0, 'pending', JSON_OBJECT('model_id', 1, 'resource_id', 77))`); err != nil {
				t.Fatal(err)
			}

			if err := m.Steps(1); err != nil {
				t.Fatalf("apply migration 184: %v", err)
			}

			var providerID int64
			var providerName string
			var enabled int
			if err := db.QueryRow(`SELECT id, name, enabled FROM meiti_providers ORDER BY id LIMIT 1`).Scan(&providerID, &providerName, &enabled); err != nil {
				t.Fatal(err)
			}
			if providerName != "默认平台" || enabled != tc.expectedEnabled {
				t.Fatalf("default provider = (%q,%d), want (%q,%d)", providerName, enabled, "默认平台", tc.expectedEnabled)
			}
			for table := range map[string]struct{}{"meiti_resources": {}, "meiti_sync_log": {}, "meiti_node_callback_outbox": {}} {
				var got int64
				if err := db.QueryRow(fmt.Sprintf("SELECT provider_id FROM `%s` LIMIT 1", table)).Scan(&got); err != nil {
					t.Fatal(err)
				}
				if got != providerID {
					t.Fatalf("%s provider_id=%d, want %d", table, got, providerID)
				}
			}
			var orderProvider int64
			if err := db.QueryRow(`SELECT JSON_UNQUOTE(JSON_EXTRACT(extra, '$.provider_id')) FROM publish_records LIMIT 1`).Scan(&orderProvider); err != nil {
				t.Fatal(err)
			}
			if orderProvider != providerID {
				t.Fatalf("order provider_id=%d, want %d", orderProvider, providerID)
			}

			res, err := db.Exec(`INSERT INTO meiti_providers
				(name, logo_url, enabled, sort_order, app_key_cipher, base_url, exclude_keywords, created_at, updated_at)
				VALUES ('第二平台', '', 0, 10, 'encrypted-key-2', 'https://two.example.test', '', NOW(), NOW())`)
			if err != nil {
				t.Fatal(err)
			}
			provider2, _ := res.LastInsertId()
			if _, err := db.Exec(`INSERT INTO meiti_resources (provider_id, model_id, resource_id, name) VALUES (?, 1, 77, '同 ID 资源')`, provider2); err != nil {
				t.Fatalf("same resource id in a second provider must be allowed: %v", err)
			}
			resOrder, err := db.Exec(`INSERT INTO publish_records
				(tenant_id, article_id, platform_code, account_id, status, extra)
				VALUES (1, 1, 'meiti', 0, 'pending', JSON_OBJECT('provider_id', ?, 'provider_name', '第二平台', 'model_id', 1, 'resource_id', 77))`, provider2)
			if err != nil {
				t.Fatalf("same active resource id in a second provider must be allowed: %v", err)
			}
			// 历史迁移 0208 曾临时收窄 active_slot，先清理 184 阶段测试行后再升至 236 验证恢复后的多平台+多品类唯一键。
			order2ID, _ := resOrder.LastInsertId()
			if _, err := db.Exec(`DELETE FROM publish_records WHERE id = ?`, order2ID); err != nil {
				t.Fatal(err)
			}
			if err := m.Migrate(236); err != nil {
				t.Fatalf("migrate to 236: %v", err)
			}
			var migrated int
			if err := db.QueryRow(`SELECT COUNT(*) FROM meiti_providers WHERE id IN (?, ?) AND protocol = '' AND app_secret_cipher = ''`, providerID, provider2).Scan(&migrated); err != nil || migrated != 2 {
				t.Fatalf("unexpected provider defaults: count=%d err=%v", migrated, err)
			}
			resCrossProvider, err := db.Exec(`INSERT INTO publish_records
				(tenant_id, article_id, platform_code, account_id, status, extra)
				VALUES (1, 1, 'meiti', 0, 'pending', JSON_OBJECT('provider_id', ?, 'provider_name', '第二平台', 'model_id', 1, 'resource_id', 77))`, provider2)
			if err != nil {
				t.Fatalf("after 236, same active resource id in a second provider must be allowed: %v", err)
			}
			resCrossModel, err := db.Exec(`INSERT INTO publish_records
				(tenant_id, article_id, platform_code, account_id, status, extra)
				VALUES (1, 1, 'meiti', 0, 'pending', JSON_OBJECT('provider_id', ?, 'provider_name', '第二平台', 'model_id', 2, 'resource_id', 77))`, provider2)
			if err != nil {
				t.Fatalf("after 236, same active resource id in a different model_id must be allowed: %v", err)
			}
			cpID, _ := resCrossProvider.LastInsertId()
			cmID, _ := resCrossModel.LastInsertId()
			if _, err := db.Exec(`DELETE FROM publish_records WHERE id IN (?, ?)`, cpID, cmID); err != nil {
				t.Fatal(err)
			}
			if err := m.Steps(-1); err != nil {
				t.Fatalf("roll back migration 236: %v", err)
			}
			var key string
			if err := db.QueryRow(`SELECT app_key_cipher FROM meiti_providers WHERE id = ?`, provider2).Scan(&key); err != nil || key != "encrypted-key-2" {
				t.Fatalf("provider key did not survive rollback: %v", err)
			}
		})
	}
}

func dsnWithDatabase(adminDSN, database string) string {
	queryAt := strings.Index(adminDSN, "?")
	base, query := adminDSN, ""
	if queryAt >= 0 {
		base, query = adminDSN[:queryAt], adminDSN[queryAt:]
	}
	base = strings.TrimSuffix(base, "/")
	return base + "/" + database + query
}
