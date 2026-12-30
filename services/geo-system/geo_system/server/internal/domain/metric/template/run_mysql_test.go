package template

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	infradb "github.com/yuanxujie/geo-system/internal/infra/db"
	ormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
	ormlogger "gorm.io/gorm/logger"
)

func TestTemplateRunClaimAndDeferredPromotionMySQL(t *testing.T) {
	db := openTemplateRunMySQL(t)
	ctx := context.Background()
	tenantID := time.Now().UnixNano() / 1000
	now := time.Now().In(shanghaiLocation)
	due := time.Date(now.Year(), now.Month(), now.Day()-1, 0, 0, 0, 0, shanghaiLocation)
	tmpl := &Template{TenantID: tenantID, Name: "slot test", Platforms: "doubao",
		ScheduleCron: "0 0 * * *", ReviewStatus: ReviewApproved, Enabled: 1, NextRunAt: &due}
	if err := db.Create(tmpl).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		var runIDs []int64
		_ = db.Model(&Run{}).Where("template_id = ?", tmpl.ID).Pluck("id", &runIDs).Error
		if len(runIDs) > 0 {
			_ = db.Exec("DELETE FROM metric_tasks WHERE template_run_id IN ?", runIDs).Error
		}
		_ = db.Where("template_id = ?", tmpl.ID).Delete(&Run{}).Error
		_ = db.Unscoped().Delete(tmpl).Error
	})
	services := []*Service{NewService(db), NewService(db)}
	for _, svc := range services {
		svc.clock = func() time.Time {
			return time.Date(2026, 11, 19, 20, 0, 0, 0, shanghaiLocation)
		}
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	runs := make([]*Run, 2)
	errs := make([]error, 2)
	for i := range services {
		wg.Add(1)
		go func(i int) { defer wg.Done(); <-start; runs[i], errs[i] = services[i].ClaimDueRun(ctx, tmpl.ID) }(i)
	}
	close(start)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var first *Run
	for _, run := range runs {
		if run == nil {
			continue
		}
		if first != nil {
			t.Fatalf("same cron slot claimed twice: %d and %d", first.ID, run.ID)
		}
		first = run
	}
	if first == nil {
		t.Fatal("no scheduler claimed the due slot")
	}
	var count int64
	if err := db.Model(&Run{}).Where("template_id = ?", tmpl.ID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("runs=%d, want 1", count)
	}
	// An edit or stale next_run_at must not recreate an already claimed slot.
	if err := db.Model(&Template{}).Where("id = ?", tmpl.ID).Update("next_run_at", due).Error; err != nil {
		t.Fatal(err)
	}
	duplicate, err := services[1].ClaimDueRun(ctx, tmpl.ID)
	if err != nil || duplicate != nil {
		t.Fatalf("duplicate slot claim: run=%v err=%v", duplicate, err)
	}
	working, owner, err := services[0].AcquireReadyRun(ctx, first.ID)
	if err != nil || working == nil {
		t.Fatalf("acquire first run: run=%v err=%v", working, err)
	}
	result := db.Exec(`INSERT INTO metric_tasks
  (tenant_id, name, platforms, question_count, status, stage, progress, created_by, created_at, updated_at, template_run_id)
  VALUES (?, 'slot test · 自动', 'doubao', 1, 'queued', 'asking', 1, 0, NOW(), NOW(), ?)`, tenantID, first.ID)
	if result.Error != nil {
		t.Fatal(result.Error)
	}
	var taskID int64
	if err := db.Raw("SELECT id FROM metric_tasks WHERE template_run_id = ?", first.ID).Scan(&taskID).Error; err != nil {
		t.Fatal(err)
	}
	if taskID == 0 {
		t.Fatal("linked task missing")
	}
	if err := services[0].AttachTask(ctx, first.ID, owner, taskID); err != nil {
		t.Fatal(err)
	}
	if err := services[0].FinishRun(ctx, first.ID, owner, RunEnqueued, ""); err != nil {
		t.Fatal(err)
	}
	deferred := &Run{TemplateID: tmpl.ID, TenantID: tenantID,
		ScheduledSlot: "209901010000", ScheduledAt: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC), Status: RunDeferred}
	if err := db.Create(deferred).Error; err != nil {
		t.Fatal(err)
	}
	blocked, _, err := services[1].AcquireReadyRun(ctx, deferred.ID)
	if err != nil {
		t.Fatal(err)
	}
	if blocked != nil {
		t.Fatal("deferred slot promoted while previous task is queued")
	}
	if err := db.Exec("UPDATE metric_tasks SET status = 'done' WHERE id = ?", taskID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE metric_template_start_gate SET next_allowed_at = NOW(3) - INTERVAL 1 SECOND WHERE id = 1").Error; err != nil {
		t.Fatal(err)
	}
	promoted, _, err := services[1].AcquireReadyRun(ctx, deferred.ID)
	if err != nil || promoted == nil {
		t.Fatalf("deferred slot not promoted after terminal task: run=%v err=%v", promoted, err)
	}
}

func TestLegacyPendingAutomaticTaskStopsBlockingAfterUnchargedTimeoutMySQL(t *testing.T) {
	db := openTemplateRunMySQL(t)
	ctx := context.Background()
	createTask := func(tenantID int64, created time.Time) int64 {
		t.Helper()
		if err := db.Exec(`INSERT INTO metric_tasks
			(tenant_id, name, platforms, question_count, status, stage, progress, created_by, created_at, updated_at)
			VALUES (?, 'legacy · 自动', 'doubao', 1, 'pending', 'questions', 0, 0, ?, ?)`,
			tenantID, created, created).Error; err != nil {
			t.Fatal(err)
		}
		var taskID int64
		if err := db.Raw("SELECT id FROM metric_tasks WHERE tenant_id = ?", tenantID).Scan(&taskID).Error; err != nil {
			t.Fatal(err)
		}
		return taskID
	}
	checkActive := func(tenantID int64) bool {
		t.Helper()
		var active bool
		if err := db.Transaction(func(tx *gorm.DB) error {
			var err error
			active, err = activeRunExists(tx, 1, tenantID, 0)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return active
	}
	checkTask := func(taskID int64, wantStatus string, wantCompleted bool) {
		t.Helper()
		var row struct {
			Status      string
			Error       string
			CompletedAt *time.Time
		}
		if err := db.Table("metric_tasks").Select("status, error, completed_at").Where("id = ?", taskID).Take(&row).Error; err != nil {
			t.Fatal(err)
		}
		if row.Status != wantStatus || (row.CompletedAt != nil) != wantCompleted {
			t.Fatalf("task %d status=%q completed=%v; want %q completed=%v", taskID, row.Status, row.CompletedAt != nil, wantStatus, wantCompleted)
		}
		if wantCompleted && row.Error == "" {
			t.Fatalf("task %d closed without audit reason", taskID)
		}
	}
	old := time.Now().Add(-legacyPendingGrace - time.Minute)
	recent := time.Now().Add(-legacyPendingGrace + time.Minute)
	emptyID := createTask(91001, old)
	if checkActive(91001) {
		t.Fatal("old uncharged draft still blocks a scheduled run")
	}
	checkTask(emptyID, "failed", true)
	if checkActive(91001) {
		t.Fatal("closed draft blocks a later scheduled run")
	}
	recentID := createTask(91002, recent)
	if !checkActive(91002) {
		t.Fatal("recent legacy draft was not protected")
	}
	checkTask(recentID, "pending", false)
	queryID := createTask(91003, old)
	if err := db.Exec(`INSERT INTO metric_queries
		(task_id, tenant_id, question_id, platform_code, account_id, status)
		VALUES (?, 91003, 1, 'doubao', 1, 'pending')`, queryID).Error; err != nil {
		t.Fatal(err)
	}
	if !checkActive(91003) {
		t.Fatal("legacy task with query evidence was released")
	}
	checkTask(queryID, "pending", false)
	chargedID := createTask(91004, old)
	if err := db.Exec(`INSERT INTO credit_transactions
		(tenant_id, delta, credits_after, biz_type, ref_type, ref_id)
		VALUES (91004, -1, 0, 'consume_metric', 'metric_task', ?)`, chargedID).Error; err != nil {
		t.Fatal(err)
	}
	if !checkActive(91004) {
		t.Fatal("legacy task with active charge was released")
	}
	checkTask(chargedID, "pending", false)
	// A refunded preparation has no active charge and can be closed safely.
	if err := db.Exec(`INSERT INTO credit_transactions
		(tenant_id, delta, credits_after, biz_type, ref_type, ref_id)
		VALUES (91004, 1, 1, 'refund', 'metric_task', ?)`, chargedID).Error; err != nil {
		t.Fatal(err)
	}
	if checkActive(91004) {
		t.Fatal("refunded legacy draft still blocks a scheduled run")
	}
	checkTask(chargedID, "failed", true)

	// The actual deferred-run acquisition uses the same cleanup gate.
	tmpl := &Template{TenantID: 91001, Name: "legacy", Platforms: "doubao",
		ScheduleCron: "0 0 * * *", ReviewStatus: ReviewApproved, Enabled: 1}
	if err := db.Create(tmpl).Error; err != nil {
		t.Fatal(err)
	}
	run := &Run{TemplateID: tmpl.ID, TenantID: tmpl.TenantID,
		ScheduledSlot: "209901010000", ScheduledAt: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC), Status: RunDeferred}
	if err := db.Create(run).Error; err != nil {
		t.Fatal(err)
	}
	svc := NewService(db)
	svc.clock = func() time.Time {
		return time.Date(2026, 11, 19, 20, 0, 0, 0, shanghaiLocation)
	}
	promoted, _, err := svc.AcquireReadyRun(ctx, run.ID)
	if err != nil || promoted == nil {
		t.Fatalf("deferred run not promoted after safe legacy cleanup: run=%v err=%v", promoted, err)
	}
}

func TestTemplateNightWindowAndCrossInstanceStartGapMySQL(t *testing.T) {
	db := openTemplateRunMySQL(t)
	ctx := context.Background()
	due := time.Now().In(shanghaiLocation).Add(-24 * time.Hour)
	services := []*Service{NewService(db), NewService(db)}
	for _, svc := range services {
		svc.clock = func() time.Time {
			return time.Date(2026, 11, 19, 12, 0, 0, 0, shanghaiLocation)
		}
	}
	runs := make([]*Run, 2)
	for i := range runs {
		tmpl := &Template{TenantID: time.Now().UnixNano()/1000 + int64(i), Name: "night gap",
			Platforms: "doubao", ScheduleCron: "0 0 * * *", ReviewStatus: ReviewApproved,
			Enabled: 1, NextRunAt: &due}
		if err := db.Create(tmpl).Error; err != nil {
			t.Fatal(err)
		}
		run, err := services[i].ClaimDueRun(ctx, tmpl.ID)
		if err != nil || run == nil {
			t.Fatalf("claim template %d: run=%v err=%v", i, run, err)
		}
		runs[i] = run
	}
	for i, run := range runs {
		got, _, err := services[i].AcquireReadyRun(ctx, run.ID)
		if err != nil || got != nil {
			t.Fatalf("daytime run %d: got=%v err=%v", i, got, err)
		}
	}
	for _, svc := range services {
		svc.clock = func() time.Time {
			return time.Date(2026, 11, 19, 18, 0, 0, 0, shanghaiLocation)
		}
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([]*Run, 2)
	errs := make([]error, 2)
	for i := range runs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i], _, errs[i] = services[i].AcquireReadyRun(ctx, runs[i].ID)
		}(i)
	}
	close(start)
	wg.Wait()
	winner, loser := -1, -1
	for i, run := range results {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if run != nil {
			if winner >= 0 {
				t.Fatal("two automatic runs crossed the global start gate")
			}
			winner = i
		} else {
			loser = i
		}
	}
	if winner < 0 || loser < 0 {
		t.Fatalf("winner=%d loser=%d", winner, loser)
	}
	// A restarted service sees the same persisted gap.
	restarted := NewService(db)
	restarted.clock = services[loser].clock
	blocked, _, err := restarted.AcquireReadyRun(ctx, runs[loser].ID)
	if err != nil || blocked != nil {
		t.Fatalf("restart bypassed start gap: run=%v err=%v", blocked, err)
	}
	if err := db.Exec("UPDATE metric_template_start_gate SET next_allowed_at = NOW(3) - INTERVAL 1 SECOND WHERE id = 1").Error; err != nil {
		t.Fatal(err)
	}
	started, _, err := restarted.AcquireReadyRun(ctx, runs[loser].ID)
	if err != nil || started == nil {
		t.Fatalf("run did not start after gap: run=%v err=%v", started, err)
	}
}

func TestNewCronSlotSupersedesUnstartedDaytimeSlotMySQL(t *testing.T) {
	db := openTemplateRunMySQL(t)
	ctx := context.Background()
	now := time.Now().In(shanghaiLocation)
	today := time.Date(now.Year(), now.Month(), now.Day(), 8, 0, 0, 0, shanghaiLocation)
	if today.After(now) {
		today = today.AddDate(0, 0, -1)
	}
	yesterday := today.AddDate(0, 0, -1)
	tmpl := &Template{TenantID: time.Now().UnixNano() / 1000, Name: "daytime slot",
		Platforms: "doubao", ScheduleCron: "0 8 * * *", ReviewStatus: ReviewApproved,
		Enabled: 1, NextRunAt: &today}
	if err := db.Create(tmpl).Error; err != nil {
		t.Fatal(err)
	}
	old := &Run{TemplateID: tmpl.ID, TenantID: tmpl.TenantID,
		ScheduledSlot: cronSlot(yesterday, false), ScheduledAt: yesterday.UTC(), Status: RunClaimed}
	if err := db.Create(old).Error; err != nil {
		t.Fatal(err)
	}
	svc := NewService(db)
	latest, err := svc.ClaimDueRun(ctx, tmpl.ID)
	if err != nil || latest == nil {
		t.Fatalf("latest slot: run=%v err=%v", latest, err)
	}
	if err := db.First(old, old.ID).Error; err != nil {
		t.Fatal(err)
	}
	if old.Status != RunSuperseded || latest.Status != RunClaimed {
		t.Fatalf("old=%s latest=%s", old.Status, latest.Status)
	}
}

func openTemplateRunMySQL(t *testing.T) *gorm.DB {
	t.Helper()
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN for isolated MySQL integration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	database := fmt.Sprintf("geo_metric_template_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE DATABASE `" + database + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		_ = admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec("DROP DATABASE IF EXISTS `" + database + "`"); _ = admin.Close() })
	cfg, err := mysqldriver.ParseDSN(adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	cfg.DBName, cfg.ParseTime, cfg.MultiStatements = database, true, true
	dsn := cfg.FormatDSN()
	raw, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	if err := infradb.RunMigrationsRaw(raw); err != nil {
		t.Fatal(err)
	}
	gdb, err := gorm.Open(ormmysql.Open(dsn), &gorm.Config{Logger: ormlogger.Default.LogMode(ormlogger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	return gdb
}
