package metric

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// TestPublicAccountOccupancyIsGlobalMySQL proves that enterprise tenant IDs do
// not partition the execution lease of a shared tenant_id=0 account.
func TestPublicAccountOccupancyIsGlobalMySQL(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN to run public account concurrency test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range []any{&LoginSession{}, &desktoplogin.LoginSession{}, &Query{}, &Task{}, &platformaccount.Account{}} {
		_ = db.Migrator().DropTable(model)
	}
	if err := db.AutoMigrate(&platformaccount.Account{}, &Task{}, &Query{}, &QueryWaiter{}, &LoginSession{}, &desktoplogin.LoginSession{}); err != nil {
		t.Fatal(err)
	}
	for id, tenantID := range []int64{101, 404, 505, 606} {
		task := &Task{ID: int64(id + 1), TenantID: tenantID, Name: "lease fixture", Platforms: "doubao", Status: TaskStatusRunning}
		if err := db.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
			t.Fatal(err)
		}
	}
	account := &platformaccount.Account{
		TenantID: 0, IsPublicPool: 1, PlatformCode: "doubao", AccountName: "shared",
		CookiesCipher: "credential", CredentialVersion: 1,
	}
	if err := db.Create(account).Error; err != nil {
		t.Fatal(err)
	}
	query := &Query{
		TaskID: 1, TenantID: 101, QuestionID: 1, PlatformCode: "doubao",
		AccountID: account.ID, Status: QueryStatusPending,
	}
	if err := db.Create(query).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	manual := &LoginSession{
		TenantID: 202, PlatformCode: "doubao", TargetAccountID: account.ID,
		Status: LoginStatusWaiting, Phase: LoginPhaseManualBrowse,
		ExpiresAt: now.Add(10 * time.Minute), CreatedBy: 2,
	}
	if err := db.Create(manual).Error; err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(db)
	if err := repo.SetQueryRunning(context.Background(), query.ID); !errors.Is(err, ErrAccountManualBrowsing) {
		t.Fatalf("cross-tenant manual session did not block public query: %v", err)
	}
	if err := db.Model(manual).Update("status", LoginStatusSuccess).Error; err != nil {
		t.Fatal(err)
	}
	desktop := &desktoplogin.LoginSession{
		ID: "11111111-1111-4111-8111-111111111111", TenantID: 303, UserID: 3,
		DeviceID: "22222222-2222-4222-8222-222222222222", ClientRequestID: "33333333-3333-4333-8333-333333333333",
		Kind: desktoplogin.KindMetric, PlatformCode: "doubao", Mode: desktoplogin.ModeOpen,
		TargetAccountID: account.ID, Status: desktoplogin.StatusWaitingCredentials,
		ManifestJSON: json.RawMessage(`{}`), LockedEgress: "direct", ExpiresAt: now.Add(10 * time.Minute),
	}
	if err := db.Create(desktop).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.SetQueryRunning(context.Background(), query.ID); !errors.Is(err, ErrAccountManualBrowsing) {
		t.Fatalf("cross-tenant desktop session did not block public query: %v", err)
	}
	if err := db.Model(desktop).Update("status", desktoplogin.StatusCancelled).Error; err != nil {
		t.Fatal(err)
	}
	foreignRunning := &Query{
		TaskID: 2, TenantID: 404, QuestionID: 2, PlatformCode: "doubao",
		AccountID: account.ID, Status: QueryStatusRunning,
	}
	if err := db.Create(foreignRunning).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.SetQueryRunning(context.Background(), query.ID); !errors.Is(err, ErrAccountBusy) {
		t.Fatalf("cross-tenant running query did not hold public account lease: %v", err)
	}
	sourceAccount := &platformaccount.Account{
		TenantID: 505, PlatformCode: "doubao", AccountName: "private source",
		CookiesCipher: "credential", CredentialVersion: 1,
	}
	if err := db.Create(sourceAccount).Error; err != nil {
		t.Fatal(err)
	}
	switching := &Query{
		TaskID: 3, TenantID: 505, QuestionID: 3, PlatformCode: "doubao",
		AccountID: sourceAccount.ID, Status: QueryStatusPending,
	}
	if err := db.Create(switching).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.SwitchQueryAccount(context.Background(), switching.ID, account.ID); !errors.Is(err, ErrAccountBusy) {
		t.Fatalf("account switch bypassed cross-tenant running public query: %v", err)
	}
	if err := db.First(&switching, switching.ID).Error; err != nil {
		t.Fatal(err)
	}
	if switching.AccountID != account.ID || switching.Status != QueryStatusPending || switching.RetryCount != 1 {
		t.Fatalf("busy switch did not persist clean pending target: %+v", switching)
	}
	if err := db.Model(foreignRunning).Update("status", QueryStatusDone).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.SetQueryRunning(context.Background(), switching.ID); err != nil {
		t.Fatalf("terminal query did not release switched public account: %v", err)
	}
	if err := db.First(&switching, switching.ID).Error; err != nil {
		t.Fatal(err)
	}
	if switching.AccountID != account.ID || switching.Status != QueryStatusRunning {
		t.Fatalf("switched query did not claim target: %+v", switching)
	}
	if err := db.Model(&Query{}).Where("id = ?", switching.ID).Update("status", QueryStatusDone).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.SetQueryRunning(context.Background(), query.ID); err != nil {
		t.Fatalf("terminal sessions and query did not release public account: %v", err)
	}
	var stored Query
	if err := db.First(&stored, query.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != QueryStatusRunning {
		t.Fatalf("query status=%q, want running", stored.Status)
	}

	maintenanceSvc := &Service{
		repo: repo, accountsSvc: platformaccount.NewService(db, nil), log: zap.NewNop(),
	}
	if _, err := maintenanceSvc.acquirePublicMetricAccountMaintenanceLease(context.Background(), 9001, account.ID); !errors.Is(err, ErrAccountBusy) {
		t.Fatalf("running query did not block public maintenance lease: %v", err)
	}
	if err := db.Model(&Query{}).Where("id = ?", query.ID).Update("status", QueryStatusDone).Error; err != nil {
		t.Fatal(err)
	}
	lease, err := maintenanceSvc.acquirePublicMetricAccountMaintenanceLease(context.Background(), 9001, account.ID)
	if err != nil {
		t.Fatalf("idle public account could not acquire maintenance lease: %v", err)
	}
	duringMaintenance := &Query{
		TaskID: 4, TenantID: 606, QuestionID: 4, PlatformCode: "doubao",
		AccountID: account.ID, Status: QueryStatusPending,
	}
	if err := db.Create(duringMaintenance).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.SetQueryRunning(context.Background(), duringMaintenance.ID); !errors.Is(err, ErrAccountManualBrowsing) {
		t.Fatalf("maintenance lease did not block public query claim: %v", err)
	}
	if err := maintenanceSvc.finishPublicMetricAccountMaintenanceLease(lease.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetQueryRunning(context.Background(), duringMaintenance.ID); err != nil {
		t.Fatalf("released maintenance lease still blocked public query: %v", err)
	}
}

func TestMultiAccountFailoverResetsTerminalStateMySQL(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN to run metric failover test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range []any{&Query{}, &Task{}, &platformaccount.Account{}} {
		_ = db.Migrator().DropTable(model)
	}
	if err := db.AutoMigrate(&platformaccount.Account{}, &Task{}, &Query{}, &QueryWaiter{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Session(&gorm.Session{SkipHooks: true}).Create(&Task{ID: 1, TenantID: 202, Name: "failover fixture", Platforms: "doubao", Status: TaskStatusRunning}).Error; err != nil {
		t.Fatal(err)
	}
	firstAccount := &platformaccount.Account{
		TenantID: 202, PlatformCode: "doubao", AccountName: "first",
		CookiesCipher: "credential", CredentialVersion: 1, Status: platformaccount.StatusHealthy,
	}
	secondAccount := &platformaccount.Account{
		TenantID: 202, PlatformCode: "doubao", AccountName: "second",
		CookiesCipher: "credential", CredentialVersion: 1, Status: platformaccount.StatusHealthy,
	}
	if err := db.Create(firstAccount).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(secondAccount).Error; err != nil {
		t.Fatal(err)
	}
	query := &Query{
		TaskID: 1, TenantID: 202, QuestionID: 1, PlatformCode: "doubao",
		AccountID: firstAccount.ID, Status: QueryStatusPending, ResultMode: ResultModeNatural,
	}
	if err := db.Create(query).Error; err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(db)
	scheduler := &Scheduler{
		repo: repo, accountsSvc: platformaccount.NewService(db, nil), log: zap.NewNop(),
		cfgCache: SchedulerConfig{MaxAccountTries: 2},
	}
	cleanPendingObserved := false
	attempts := 0
	err = scheduler.runQueryWithAccountRunner(context.Background(), &Task{ID: 1, TenantID: 202}, query,
		func(ctx context.Context, _ *Task, current *Query) error {
			attempts++
			if current.AccountID == firstAccount.ID {
				if err := repo.SetQueryRunning(ctx, current.ID); err != nil {
					return err
				}
				if err := repo.SetQueryFailed(ctx, current.ID, "first account failed", "old.png"); err != nil {
					return err
				}
				return prober.ErrLoginRequired
			}
			var before Query
			if err := db.First(&before, current.ID).Error; err != nil {
				return err
			}
			cleanPendingObserved = before.Status == QueryStatusPending && before.Error == "" &&
				before.ScreenshotPath == "" && before.StartedAt == nil && before.CompletedAt == nil
			if err := repo.SetQueryRunning(ctx, current.ID); err != nil {
				return err
			}
			return repo.SetQueryDone(ctx, current.ID, "", "", "second account answer", 1, 1, 10, 0)
		})
	if err != nil {
		t.Fatalf("multi-account failover failed: %v", err)
	}
	var stored Query
	if err := db.First(&stored, query.ID).Error; err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || !cleanPendingObserved {
		t.Fatalf("failover attempts=%d clean_pending=%v, want 2/true", attempts, cleanPendingObserved)
	}
	if stored.Status != QueryStatusDone || stored.AccountID != secondAccount.ID || stored.RetryCount != 1 ||
		stored.Error != "" || stored.ResponseText != "second account answer" {
		t.Fatalf("unexpected successful failover state: %+v", stored)
	}
}

// TestSchedulerDefersFailoverTargetLeaseContentionMySQL proves that a first
// account terminal failure followed by a busy second account leaves the query
// cleanly pending and the task queued. Releasing the second account then lets
// the same query complete without analysis/refund/resume side effects.
func TestSchedulerDefersFailoverTargetLeaseContentionMySQL(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN to run scheduler failover contention test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range []any{&Query{}, &Task{}, &platformaccount.Account{}} {
		_ = db.Migrator().DropTable(model)
	}
	if err := db.AutoMigrate(&platformaccount.Account{}, &Task{}, &Query{}, &QueryWaiter{}); err != nil {
		t.Fatal(err)
	}
	firstAccount := &platformaccount.Account{
		TenantID: 202, PlatformCode: "doubao", AccountName: "first",
		CookiesCipher: "credential", CredentialVersion: 1, Status: platformaccount.StatusHealthy,
	}
	secondAccount := &platformaccount.Account{
		TenantID: 202, PlatformCode: "doubao", AccountName: "second",
		CookiesCipher: "credential", CredentialVersion: 1, Status: platformaccount.StatusHealthy,
	}
	if err := db.Create(firstAccount).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(secondAccount).Error; err != nil {
		t.Fatal(err)
	}
	task := &Task{
		TenantID: 202, Name: "failover lease retry", Platforms: "doubao", QuestionCount: 1,
		Status: TaskStatusRunning, Stage: TaskStageAsking,
	}
	if err := db.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
		t.Fatal(err)
	}
	foreignRunning := &Query{
		TaskID: task.ID + 1000, TenantID: 202, QuestionID: 1, PlatformCode: "doubao",
		AccountID: secondAccount.ID, Status: QueryStatusRunning,
	}
	pending := &Query{
		TaskID: task.ID, TenantID: task.TenantID, QuestionID: 2, PlatformCode: "doubao",
		AccountID: firstAccount.ID, Status: QueryStatusPending, ResultMode: ResultModeNatural,
	}
	if err := db.Create(foreignRunning).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(pending).Error; err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(db)
	analysisCalls := 0
	runCalls := 0
	scheduler := &Scheduler{
		repo: repo, accountsSvc: platformaccount.NewService(db, nil), log: zap.NewNop(),
		cfgCache: SchedulerConfig{BannedThreshold: 1, MaxAccountTries: 2},
		analyzeOverride: func(context.Context, int64) error {
			analysisCalls++
			return nil
		},
	}
	runAccount := func(ctx context.Context, _ *Task, query *Query) error {
		runCalls++
		if err := repo.SetQueryRunning(ctx, query.ID); err != nil {
			return err
		}
		if query.AccountID == firstAccount.ID {
			if err := repo.SetQueryFailed(ctx, query.ID, "first account failed", ""); err != nil {
				return err
			}
			return prober.ErrLoginRequired
		}
		return repo.SetQueryDone(ctx, query.ID, "", "", "answer", 0, 0, 1, 0)
	}
	scheduler.runQueryOverride = func(ctx context.Context, task *Task, query *Query) error {
		return scheduler.runQueryWithAccountRunner(ctx, task, query, runAccount)
	}

	scheduler.executeTask(task)
	if analysisCalls != 0 || runCalls != 1 {
		t.Fatalf("busy execution calls: run=%d analysis=%d, want 1/0", runCalls, analysisCalls)
	}
	var storedTask Task
	if err := db.First(&storedTask, task.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedTask.Status != TaskStatusQueued || storedTask.ResumeCount != 0 || storedTask.ScheduledAt == nil {
		t.Fatalf("busy task not safely deferred: status=%q resumes=%d scheduled=%v",
			storedTask.Status, storedTask.ResumeCount, storedTask.ScheduledAt)
	}
	var storedQuery Query
	if err := db.First(&storedQuery, pending.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedQuery.Status != QueryStatusPending || storedQuery.AccountID != secondAccount.ID ||
		storedQuery.RetryCount != 1 || storedQuery.Error != "" {
		t.Fatalf("busy failover query not clean pending on second account: %+v", storedQuery)
	}

	if err := db.Model(foreignRunning).Update("status", QueryStatusDone).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.SetTaskStatus(context.Background(), task.ID, TaskStatusRunning, TaskStageAsking, 5, ""); err != nil {
		t.Fatal(err)
	}
	scheduler.executeTask(task)
	if analysisCalls != 1 || runCalls != 2 {
		t.Fatalf("released execution calls: run=%d analysis=%d, want 2/1", runCalls, analysisCalls)
	}
	if err := db.First(&storedTask, task.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&storedQuery, pending.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedTask.Status != TaskStatusDone || storedQuery.Status != QueryStatusDone {
		t.Fatalf("released lease did not finish: task=%q query=%q", storedTask.Status, storedQuery.Status)
	}
}
