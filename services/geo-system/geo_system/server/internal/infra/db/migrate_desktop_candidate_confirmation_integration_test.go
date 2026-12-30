package db

import (
	"database/sql"
	"os"
	"testing"
)

func TestDesktopCandidateConfirmationMigration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run desktop confirmation migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	const database = "geo_desktop_confirmation_migration_test"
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
	if err := m.Migrate(204); err != nil {
		t.Fatalf("migrate to 204: %v", err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("apply migration 205: %v", err)
	}
	for _, column := range []string{"confirmation_required_at", "confirmed_at", "confirmation_source", "confirmation_supported"} {
		if count := schemaColumnCount(t, testDB, database, "desktop_login_sessions", column); count != 1 {
			t.Fatalf("missing desktop_login_sessions.%s", column)
		}
	}

	insert := `INSERT INTO desktop_login_sessions
		(id, tenant_id, user_id, device_id, client_request_id, kind, platform_code, mode,
		 target_account_id, expected_credential_version, status, manifest, expires_at)
		VALUES (?, ?, 2, ?, ?, 'metric', 'doubao', 'open', 77, 3, ?, '{}', DATE_ADD(NOW(), INTERVAL 30 MINUTE))`
	if _, err := testDB.Exec(insert, "11111111-1111-4111-8111-111111111111", 1,
		"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", "confirmation_required"); err != nil {
		t.Fatalf("insert confirmation-required session: %v", err)
	}
	if _, err := testDB.Exec(insert, "22222222-2222-4222-8222-222222222222", 9,
		"cccccccc-cccc-4ccc-8ccc-cccccccccccc", "dddddddd-dddd-4ddd-8ddd-dddddddddddd", "waiting_credentials"); err == nil {
		t.Fatal("confirmation-required session did not hold the global account lease")
	}
	if _, err := testDB.Exec(`UPDATE desktop_login_sessions SET status='success' WHERE target_account_id=77`); err != nil {
		t.Fatal(err)
	}
	if _, err := testDB.Exec(insert, "22222222-2222-4222-8222-222222222222", 9,
		"cccccccc-cccc-4ccc-8ccc-cccccccccccc", "dddddddd-dddd-4ddd-8ddd-dddddddddddd", "waiting_credentials"); err != nil {
		t.Fatalf("terminal session should release account lease: %v", err)
	}
	if _, err := testDB.Exec(`INSERT INTO desktop_login_sessions
		(id, tenant_id, user_id, device_id, client_request_id, kind, platform_code, mode,
		 target_account_id, expected_credential_version, status, manifest, candidate_cipher, candidate_digest, expires_at)
		VALUES ('33333333-3333-4333-8333-333333333333', 1, 2,
		 'eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee', 'ffffffff-ffff-4fff-8fff-ffffffffffff',
		 'metric', 'doubao', 'open', 88, 3, 'confirmation_required', '{}', 'encrypted-secret', 'candidate-digest',
		 DATE_ADD(NOW(), INTERVAL 30 MINUTE))`); err != nil {
		t.Fatalf("insert rollback cleanup candidate: %v", err)
	}
	if _, err := testDB.Exec(`INSERT INTO desktop_egress_tokens
		(token_hash, session_id, tenant_id, user_id, device_id, expires_at)
		VALUES (REPEAT('a', 64), '33333333-3333-4333-8333-333333333333', 1, 2,
		 'eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee', DATE_ADD(NOW(), INTERVAL 1 MINUTE))`); err != nil {
		t.Fatalf("insert rollback cleanup token: %v", err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("rollback migration 205: %v", err)
	}
	var status, candidate, digest string
	if err := testDB.QueryRow(`SELECT status, candidate_cipher, candidate_digest FROM desktop_login_sessions WHERE id = '33333333-3333-4333-8333-333333333333'`).Scan(&status, &candidate, &digest); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || candidate != "" || digest != "" {
		t.Fatalf("rollback retained pending candidate: status=%q candidate=%q digest=%q", status, candidate, digest)
	}
	var tokenCount int
	if err := testDB.QueryRow(`SELECT COUNT(*) FROM desktop_egress_tokens WHERE session_id = '33333333-3333-4333-8333-333333333333'`).Scan(&tokenCount); err != nil {
		t.Fatal(err)
	}
	if tokenCount != 0 {
		t.Fatalf("rollback retained %d candidate egress tokens", tokenCount)
	}
}
