package maintenance

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestManualLeaseReleaseFailsClosedAndAuditsMySQL(t *testing.T) {
	gdb := openRepairMySQL(t)
	ctx := context.Background()
	queryID := seedLeaseReleaseQuery(t, gdb, "running", "run-owner", "run-instance", "")
	m, err := BuildLeaseReleaseManifest(ctx, gdb, queryID, "run-owner", "run-instance")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := BuildLeaseReleaseManifest(ctx, gdb, queryID, "wrong-owner", "run-instance"); !errors.Is(err, ErrManifestDrift) {
		t.Fatalf("wrong owner error=%v", err)
	}
	backupHash := strings.Repeat("a", 64)
	if _, err := ApplyLeaseRelease(ctx, gdb, m, "wrong-sha", backupHash, "operator", "old process exited"); err == nil {
		t.Fatal("wrong manifest hash accepted")
	}
	if _, err := ApplyLeaseRelease(ctx, gdb, m, m.SHA256, backupHash, "", "old process exited"); err == nil {
		t.Fatal("missing operator accepted")
	}
	if err := gdb.Exec("UPDATE metric_queries SET heartbeat_at = ? WHERE id = ?", time.Now().UTC().Add(-time.Minute), queryID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyLeaseRelease(ctx, gdb, m, m.SHA256, backupHash, "operator", "old process exited"); !errors.Is(err, ErrManifestDrift) {
		t.Fatalf("changed heartbeat accepted: %v", err)
	}
	if got := repairCount(t, gdb, "metric_query_lease_release_audits", "query_id = ?", queryID); got != 0 {
		t.Fatalf("drifted release wrote audit: %d", got)
	}
	m, err = BuildLeaseReleaseManifest(ctx, gdb, queryID, "run-owner", "run-instance")
	if err != nil {
		t.Fatal(err)
	}
	result, err := ApplyLeaseRelease(ctx, gdb, m, m.SHA256, backupHash, "operator", "old Go worker PID verified absent")
	if err != nil {
		t.Fatal(err)
	}
	if result.FinalStatus != "failed" || result.AlreadyApplied {
		t.Fatalf("unexpected result %+v", result)
	}
	var row struct {
		Status             string
		DispatchOwner      string
		DispatchInstanceID string
		DispatchState      string
		FailureReason      string
	}
	if err := gdb.Table("metric_queries").Select("status, dispatch_owner, dispatch_instance_id, dispatch_state, failure_reason").Where("id = ?", queryID).Take(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Status != "failed" || row.DispatchOwner != "" || row.DispatchInstanceID != "" || row.DispatchState != "unknown" || row.FailureReason != "result_unknown" {
		t.Fatalf("running query was not safely sealed: %+v", row)
	}
	if got := repairCount(t, gdb, "metric_query_lease_release_audits", "query_id = ? AND original_status = 'running' AND final_status = 'failed'", queryID); got != 1 {
		t.Fatalf("missing atomic audit: %d", got)
	}
	again, err := ApplyLeaseRelease(ctx, gdb, m, m.SHA256, backupHash, "operator", "old Go worker PID verified absent")
	if err != nil || !again.AlreadyApplied {
		t.Fatalf("idempotent release result=%+v err=%v", again, err)
	}
}

func TestManualLeaseReleasePreservesTerminalResultMySQL(t *testing.T) {
	gdb := openRepairMySQL(t)
	ctx := context.Background()
	queryID := seedLeaseReleaseQuery(t, gdb, "done", "done-owner", "done-instance", "saved answer")
	m, err := BuildLeaseReleaseManifest(ctx, gdb, queryID, "done-owner", "done-instance")
	if err != nil {
		t.Fatal(err)
	}
	result, err := ApplyLeaseRelease(ctx, gdb, m, m.SHA256, strings.Repeat("b", 64), "operator", "Python active endpoint false after service restart")
	if err != nil {
		t.Fatal(err)
	}
	if result.FinalStatus != "done" {
		t.Fatalf("terminal query changed status: %+v", result)
	}
	var row struct {
		Status        string
		ResponseText  string
		DispatchOwner string
	}
	if err := gdb.Table("metric_queries").Select("status, response_text, dispatch_owner").Where("id = ?", queryID).Take(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Status != "done" || row.ResponseText != "saved answer" || row.DispatchOwner != "" {
		t.Fatalf("terminal result changed: %+v", row)
	}
	if got := repairCount(t, gdb, "metric_query_lease_release_audits", "query_id = ? AND original_status = 'done' AND final_status = 'done'", queryID); got != 1 {
		t.Fatalf("missing terminal audit: %d", got)
	}
}

func seedLeaseReleaseQuery(t *testing.T, gdb *gorm.DB, status, owner, instance, response string) int64 {
	t.Helper()
	if err := gdb.Exec(`INSERT INTO metric_tasks (tenant_id, name, platforms, status, stage)
		VALUES (28, ?, 'qianwen', 'running', 'asking')`, "manual-lease-"+owner).Error; err != nil {
		t.Fatal(err)
	}
	var taskID int64
	if err := gdb.Raw("SELECT id FROM metric_tasks WHERE name = ?", "manual-lease-"+owner).Scan(&taskID).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Exec(`INSERT INTO metric_questions (task_id, tenant_id, dimension, question)
		VALUES (?, 28, 'repair', 'question must never be replayed')`, taskID).Error; err != nil {
		t.Fatal(err)
	}
	var questionID int64
	if err := gdb.Raw("SELECT id FROM metric_questions WHERE task_id = ?", taskID).Scan(&questionID).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Exec(`INSERT INTO metric_queries
		(task_id, tenant_id, question_id, platform_code, account_id, status, response_text,
		 dispatch_owner, dispatch_instance_id, dispatch_engine, started_at, heartbeat_at)
		VALUES (?, 28, ?, 'qianwen', 424, ?, ?, ?, ?, 'python', ?, ?)`,
		taskID, questionID, status, response, owner, instance, time.Now().UTC().Add(-time.Hour), time.Now().UTC().Add(-time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	var queryID int64
	if err := gdb.Raw("SELECT id FROM metric_queries WHERE task_id = ?", taskID).Scan(&queryID).Error; err != nil {
		t.Fatal(err)
	}
	return queryID
}
