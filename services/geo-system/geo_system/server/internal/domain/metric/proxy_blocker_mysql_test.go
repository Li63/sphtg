package metric

import (
	"context"
	"testing"
	"time"
)

func TestProxyCapacityBlockerRequiresFullTerminalOccupancyAndOldWaiterMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	if err := db.Exec(`INSERT INTO metric_tasks (tenant_id, name, platforms, status, stage)
		VALUES (17, 'proxy-blocker-test', 'deepseek', 'waiting_account', 'asking')`).Error; err != nil {
		t.Fatal(err)
	}
	var taskID int64
	if err := db.Raw("SELECT id FROM metric_tasks WHERE name = 'proxy-blocker-test'").Scan(&taskID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO metric_questions (task_id, tenant_id, dimension, question)
		VALUES (?, 17, 'test', 'must not replay')`, taskID).Error; err != nil {
		t.Fatal(err)
	}
	var questionID int64
	if err := db.Raw("SELECT id FROM metric_questions WHERE task_id = ?", taskID).Scan(&questionID).Error; err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"done", "failed", "pending"} {
		owner := "owner-" + status
		if status == "pending" {
			owner = ""
		}
		if err := db.Exec(`INSERT INTO metric_queries
			(task_id, tenant_id, question_id, platform_code, account_id, proxy_id, status, dispatch_owner)
			VALUES (?, 17, ?, 'deepseek', 1001, 9201, ?, ?)`, taskID, questionID, status, owner).Error; err != nil {
			t.Fatal(err)
		}
	}
	var pendingID int64
	if err := db.Raw("SELECT id FROM metric_queries WHERE task_id = ? AND status = 'pending'", taskID).Scan(&pendingID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO metric_query_waiters
		(query_id, task_id, tenant_id, account_id, proxy_id, waiting_since)
		VALUES (?, ?, 17, 1001, 9201, ?)`, pendingID, taskID, time.Now().Add(-6*time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(db)
	blockers, err := repo.ListProxyCapacityBlockers(context.Background(), 2)
	if err != nil || len(blockers) != 1 || blockers[0].ProxyID != 9201 || blockers[0].Held != 2 || blockers[0].Pending != 1 {
		t.Fatalf("blockers=%+v err=%v", blockers, err)
	}
	if err := db.Exec("UPDATE metric_queries SET dispatch_owner = '' WHERE status = 'done' AND task_id = ?", taskID).Error; err != nil {
		t.Fatal(err)
	}
	blockers, err = repo.ListProxyCapacityBlockers(context.Background(), 2)
	if err != nil || len(blockers) != 0 {
		t.Fatalf("released capacity still alerted: %+v %v", blockers, err)
	}
}
