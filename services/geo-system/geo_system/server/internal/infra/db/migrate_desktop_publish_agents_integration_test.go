package db

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

func TestDesktopPublishAgentsMigration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run desktop publish migration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	const database = "geo_desktop_publish_agents_migration_test"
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
	if err := m.Migrate(209); err != nil {
		t.Fatalf("migrate to 209: %v", err)
	}

	if _, err := testDB.Exec(`INSERT INTO organizations (id, name, description)
		VALUES (901, 'desktop migration tenant', '')`); err != nil {
		t.Fatal(err)
	}
	if _, err := testDB.Exec(`INSERT INTO users
		(id, tenant_id, username, password_hash, role) VALUES
		(9101, 901, 'member', 'hash', 'org_user'),
		(9102, 901, 'older-admin', 'hash', 'org_admin'),
		(9103, 901, 'newer-admin', 'hash', 'org_admin')`); err != nil {
		t.Fatal(err)
	}
	insertDevice := `INSERT INTO desktop_devices
		(id, tenant_id, user_id, name, public_key, access_token_hash, access_expires_at,
		 refresh_token_hash, refresh_expires_at, created_at, updated_at)
		VALUES (?, 901, ?, ?, ?, ?, DATE_ADD(NOW(), INTERVAL 1 DAY), ?,
		 DATE_ADD(NOW(), INTERVAL 30 DAY), ?, ?)`
	devices := []struct {
		id, name, accessHash, refreshHash, created string
		userID                                     int64
	}{
		{"11111111-1111-4111-8111-111111111111", "member-device", "a1", "r1", "2026-01-01 00:00:00", 9101},
		{"22222222-2222-4222-8222-222222222222", "older-admin-device", "a2", "r2", "2026-01-02 00:00:00", 9102},
		{"33333333-3333-4333-8333-333333333333", "newer-admin-device", "a3", "r3", "2026-01-03 00:00:00", 9103},
	}
	for _, device := range devices {
		if _, err := testDB.Exec(insertDevice, device.id, device.userID, device.name, make([]byte, 32),
			device.accessHash, device.refreshHash, device.created, device.created); err != nil {
			t.Fatalf("insert %s: %v", device.name, err)
		}
	}
	if _, err := testDB.Exec(`INSERT INTO publish_records
		(tenant_id, article_id, platform_code, account_id, mode, status, error_code, error_message, extra)
		VALUES (901, 7099, 'toutiao', 8099, 'manual', 'failed', 'platform_down', 'lost response',
		'{"submit_state":"final_submit_started"}')`); err != nil {
		t.Fatalf("insert legacy final-submit record: %v", err)
	}
	if _, err := testDB.Exec(`INSERT INTO publish_records
		(tenant_id, article_id, platform_code, account_id, mode, status, error_code, error_message, extra)
		VALUES (901, 7101, 'toutiao', 8101, 'manual', 'pending', '', '',
		'{"submit_state":"final_submit_started"}')`); err != nil {
		t.Fatalf("insert legacy pending final-submit record: %v", err)
	}
	if _, err := testDB.Exec(`INSERT INTO publish_records
		(tenant_id, article_id, platform_code, account_id, mode, status, error_code, extra)
		VALUES
		(901, 7100, 'toutiao', 8100, 'manual', 'failed', 'unknown', '{}'),
		(901, 7100, 'toutiao', 8100, 'manual', 'pending', '', '{}')`); err != nil {
		t.Fatalf("insert legacy conflicting records: %v", err)
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("apply migration 210: %v", err)
	}
	if version, dirty, err := m.Version(); err != nil || dirty || version != 210 {
		t.Fatalf("migration version=%d dirty=%v err=%v, want 210/false/nil", version, dirty, err)
	}

	columns := []string{
		"execution_channel", "executor_revision", "device_id", "current_agent", "current_step",
		"control_mode", "progress_percent", "event_sequence", "last_heartbeat_at",
		"manual_intervention_at", "final_submit_started_at",
	}
	for _, column := range columns {
		if count := schemaColumnCount(t, testDB, database, "publish_records", column); count != 1 {
			t.Fatalf("publish_records.%s count=%d, want 1", column, count)
		}
	}
	for _, table := range []string{"desktop_publish_leases", "desktop_publish_events"} {
		var count int
		if err := testDB.QueryRow(`SELECT COUNT(*) FROM information_schema.tables
			WHERE table_schema=? AND table_name=?`, database, table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("table %s count=%d, want 1", table, count)
		}
	}
	for _, column := range []string{"task_snapshot_digest", "checkpoint_challenge"} {
		if count := schemaColumnCount(t, testDB, database, "desktop_publish_leases", column); count != 1 {
			t.Fatalf("desktop_publish_leases.%s count=%d, want 1", column, count)
		}
	}
	var deviceUnique int
	if err := testDB.QueryRow(`SELECT COUNT(*) FROM information_schema.statistics
		WHERE table_schema=? AND table_name='desktop_publish_leases'
		  AND index_name='uk_desktop_publish_device' AND non_unique=0`, database).Scan(&deviceUnique); err != nil {
		t.Fatal(err)
	}
	if deviceUnique != 2 {
		t.Fatalf("uk_desktop_publish_device columns=%d, want 2", deviceUnique)
	}
	var legacyStatus, legacyCode string
	var legacyCheckpoint sql.NullTime
	if err := testDB.QueryRow(`SELECT status, error_code, final_submit_started_at FROM publish_records
		WHERE tenant_id=901 AND article_id=7099`).Scan(&legacyStatus, &legacyCode, &legacyCheckpoint); err != nil {
		t.Fatal(err)
	}
	if legacyStatus != "unknown" || legacyCode != "submit_result_unknown" || !legacyCheckpoint.Valid {
		t.Fatalf("legacy final-submit evidence not normalized: status=%q code=%q checkpoint=%v",
			legacyStatus, legacyCode, legacyCheckpoint)
	}
	var legacyPendingStatus, legacyPendingCode string
	var legacyPendingCheckpoint sql.NullTime
	if err := testDB.QueryRow(`SELECT status, error_code, final_submit_started_at FROM publish_records
		WHERE tenant_id=901 AND article_id=7101`).Scan(&legacyPendingStatus, &legacyPendingCode, &legacyPendingCheckpoint); err != nil {
		t.Fatal(err)
	}
	if legacyPendingStatus != "unknown" || legacyPendingCode != "submit_result_unknown" || !legacyPendingCheckpoint.Valid {
		t.Fatalf("legacy pending submit evidence not normalized: status=%q code=%q checkpoint=%v",
			legacyPendingStatus, legacyPendingCode, legacyPendingCheckpoint)
	}
	var conflictStatus string
	var conflictCheckpoint sql.NullTime
	if err := testDB.QueryRow(`SELECT status, final_submit_started_at FROM publish_records
		WHERE tenant_id=901 AND article_id=7100 AND error_code='unknown'`).Scan(&conflictStatus, &conflictCheckpoint); err != nil {
		t.Fatal(err)
	}
	if conflictStatus != "failed" || !conflictCheckpoint.Valid {
		t.Fatalf("conflicting legacy evidence must remain immutable without breaking migration: status=%q checkpoint=%v",
			conflictStatus, conflictCheckpoint)
	}

	var activeCount int
	var activeDevice string
	if err := testDB.QueryRow(`SELECT COUNT(*), COALESCE(MAX(id), '') FROM desktop_devices
		WHERE tenant_id=901 AND revoked_at IS NULL`).Scan(&activeCount, &activeDevice); err != nil {
		t.Fatal(err)
	}
	if activeCount != 1 || activeDevice != "33333333-3333-4333-8333-333333333333" {
		t.Fatalf("active devices=%d newest=%q, want one newest admin", activeCount, activeDevice)
	}
	if _, err := testDB.Exec(insertDevice, "44444444-4444-4444-8444-444444444444", int64(9103),
		"second-active", make([]byte, 32), "a4", "r4", "2026-01-04 00:00:00", "2026-01-04 00:00:00"); err == nil {
		t.Fatal("second active device for the tenant did not violate the generated unique slot")
	}

	insertRecord := `INSERT INTO publish_records
		(tenant_id, article_id, platform_code, account_id, mode, status, extra)
		VALUES (901, 7001, 'toutiao', 8001, 'manual', ?, '{}')`
	if _, err := testDB.Exec(insertRecord, "unknown"); err != nil {
		t.Fatalf("insert unknown record: %v", err)
	}
	if _, err := testDB.Exec(insertRecord, "pending"); err == nil {
		t.Fatal("unknown record did not keep the cross-channel active publish slot")
	}
	var channel string
	if err := testDB.QueryRow(`SELECT execution_channel FROM publish_records
		WHERE tenant_id=901 AND article_id=7001`).Scan(&channel); err != nil {
		t.Fatal(err)
	}
	if channel != "online" {
		t.Fatalf("legacy insert execution_channel=%q, want online", channel)
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("rollback migration 210: %v", err)
	}
	for _, column := range columns {
		if count := schemaColumnCount(t, testDB, database, "publish_records", column); count != 0 {
			t.Fatalf("rollback left publish_records.%s", column)
		}
	}
	if count := schemaColumnCount(t, testDB, database, "desktop_devices", "active_tenant_id"); count != 0 {
		t.Fatal("rollback left desktop_devices.active_tenant_id")
	}
}
