package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

func seedStrandedManualSession(t *testing.T, db *gorm.DB, confirmed int8, note string) int64 {
	t.Helper()
	worker := "w-old-owner"
	if err := db.Exec(`INSERT INTO metric_login_sessions
		(tenant_id, platform_code, account_id, target_account_id, status, phase,
		 qrcode_image, proxy_id, worker_id, expires_at, note, created_by, manual_confirm)
		 VALUES (28, 'doubao', 406, 406, 'waiting', 'manual_saving', '', 0, ?, ?, ?, 7, ?)`,
		worker, time.Now().UTC().Add(time.Hour), note, confirmed).Error; err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := db.Raw("SELECT id FROM metric_login_sessions WHERE worker_id = ?", worker).Scan(&id).Error; err != nil {
		t.Fatal(err)
	}
	return id
}

func TestManualSessionReleaseSavedWithAuditMySQL(t *testing.T) {
	db := openRepairMySQL(t)
	ctx := context.Background()
	id := seedStrandedManualSession(t, db, 1, "登录态已保存,正在关闭浏览器")
	m, err := BuildManualSessionReleaseManifest(ctx, db, id, "w-old-owner")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "登录态已保存") || strings.Contains(string(data), "qrcode_image") {
		t.Fatal("manifest exposed session content")
	}
	backup := strings.Repeat("a", 64)
	tampered := *m
	tampered.Session.WorkerID = "w-forged"
	if _, err := ApplyManualSessionRelease(ctx, db, &tampered, m.SHA256, backup, "operator", "old Go and Chrome exited"); err == nil {
		t.Fatal("tampered manifest accepted")
	}
	if _, err := ApplyManualSessionRelease(ctx, db, m, m.SHA256, "bad-backup-hash", "operator", "old Go and Chrome exited"); err == nil {
		t.Fatal("unverified backup accepted")
	}
	if _, err := ApplyManualSessionRelease(ctx, db, m, m.SHA256, backup, "operator", ""); err == nil {
		t.Fatal("missing old-process proof accepted")
	}
	if _, err := BuildManualSessionReleaseManifest(ctx, db, id, "wrong-worker"); !errors.Is(err, ErrManifestDrift) {
		t.Fatalf("wrong worker accepted: %v", err)
	}
	if err := db.Exec("UPDATE metric_login_sessions SET updated_at = DATE_ADD(updated_at, INTERVAL 1 SECOND) WHERE id = ?", id).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyManualSessionRelease(ctx, db, m, m.SHA256, backup, "operator", "old Go and Chrome exited"); !errors.Is(err, ErrManifestDrift) {
		t.Fatalf("changed session accepted: %v", err)
	}
	if n := repairCount(t, db, "metric_manual_session_release_audits", "session_id = ?", id); n != 0 {
		t.Fatalf("drift wrote audit: %d", n)
	}
	m, err = BuildManualSessionReleaseManifest(ctx, db, id, "w-old-owner")
	if err != nil {
		t.Fatal(err)
	}
	result, err := ApplyManualSessionRelease(ctx, db, m, m.SHA256, backup, "operator", "old Go PID and Chrome process group exited")
	if err != nil {
		t.Fatal(err)
	}
	if result.FinalStatus != "success" || result.AlreadyApplied {
		t.Fatalf("result: %+v", result)
	}
	var row struct {
		Status        string
		AccountID     int64
		ManualConfirm int8
	}
	if err := db.Table("metric_login_sessions").Select("status, account_id, manual_confirm").Where("id = ?", id).Take(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Status != "success" || row.AccountID != 406 || row.ManualConfirm != 1 {
		t.Fatalf("row: %+v", row)
	}
	if n := repairCount(t, db, "metric_manual_session_release_audits", "session_id = ? AND final_status = 'success'", id); n != 1 {
		t.Fatalf("audit count: %d", n)
	}
	again, err := ApplyManualSessionRelease(ctx, db, m, m.SHA256, backup, "operator", "old Go PID and Chrome process group exited")
	if err != nil || !again.AlreadyApplied {
		t.Fatalf("idempotent apply: %+v %v", again, err)
	}
}

func TestManualSessionReleaseCloseAndRejectValidationMySQL(t *testing.T) {
	db := openRepairMySQL(t)
	ctx := context.Background()
	id := seedStrandedManualSession(t, db, 0, manualSessionClosingNote)
	m, err := BuildManualSessionReleaseManifest(ctx, db, id, "w-old-owner")
	if err != nil {
		t.Fatal(err)
	}
	backup := strings.Repeat("b", 64)
	result, err := ApplyManualSessionRelease(ctx, db, m, m.SHA256, backup, "operator", "old Go and Chrome exited")
	if err != nil || result.FinalStatus != "cancelled" {
		t.Fatalf("close result: %+v %v", result, err)
	}
	var status string
	if err := db.Table("metric_login_sessions").Where("id = ?", id).Select("status").Scan(&status).Error; err != nil {
		t.Fatal(err)
	}
	if status != "cancelled" {
		t.Fatalf("session status=%q", status)
	}
	if n := repairCount(t, db, "metric_manual_session_release_audits", "session_id = ? AND final_status = 'cancelled'", id); n != 1 {
		t.Fatalf("audit count: %d", n)
	}
}

func TestManualSessionReleaseNeedsDurableCloseIntentMySQL(t *testing.T) {
	db := openRepairMySQL(t)
	id := seedStrandedManualSession(t, db, 0, "正在校验登录态")
	if _, err := BuildManualSessionReleaseManifest(context.Background(), db, id, "w-old-owner"); !errors.Is(err, ErrManifestDrift) {
		t.Fatalf("unconfirmed validation was releasable: %v", err)
	}
	m, err := BuildManualSessionReleaseManifestWithAbort(context.Background(), db, id, "w-old-owner", true)
	if err != nil {
		t.Fatal(err)
	}
	result, err := ApplyManualSessionRelease(context.Background(), db, m, m.SHA256, strings.Repeat("c", 64),
		"operator", "old Go and Chrome exited; abort stranded validation")
	if err != nil || result.FinalStatus != "cancelled" {
		t.Fatalf("explicit abort: %+v %v", result, err)
	}
	if n := repairCount(t, db, "metric_manual_session_release_audits", "session_id = ? AND abort_unconfirmed_validation = 1", id); n != 1 {
		t.Fatalf("explicit abort missing from audit: %d", n)
	}
}
