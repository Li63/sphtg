package metric

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// This transactional test runs only against a dedicated MySQL test DSN. Its
// synthetic rows are rolled back; no real platform account is read or changed.
func TestManagedTaskPlatformAccountSwitchIsAtomicMySQL(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN to run managed account failover integration test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&tenant.Organization{}, &platformaccount.Account{}, &Query{}, &QueryWaiter{}, &LoginSession{}, &desktoplogin.LoginSession{}); err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()

	operator := &tenant.Organization{
		Name:        "__metric_failover_test_" + time.Now().Format("20060102150405.000000000"),
		DisplayName: "metric failover test", OrgType: "internal", Status: 1,
	}
	if err := tx.Create(operator).Error; err != nil {
		t.Fatal(err)
	}
	old := &platformaccount.Account{TenantID: operator.ID, PlatformCode: "doubao", AccountName: "old", Status: platformaccount.StatusExpired, CookiesCipher: "test-cipher"}
	next := &platformaccount.Account{TenantID: operator.ID, PlatformCode: "doubao", AccountName: "next", Status: platformaccount.StatusHealthy, CookiesCipher: "test-cipher"}
	otherPlatform := &platformaccount.Account{TenantID: operator.ID, PlatformCode: "deepseek", AccountName: "other platform", Status: platformaccount.StatusHealthy, CookiesCipher: "test-cipher"}
	for _, account := range []*platformaccount.Account{old, next, otherPlatform} {
		if err := tx.Create(account).Error; err != nil {
			t.Fatal(err)
		}
	}
	const enterpriseID int64 = 910001
	const taskID int64 = 920001
	earlierPending := &Query{TaskID: taskID, TenantID: enterpriseID, QuestionID: 0, PlatformCode: "doubao", AccountID: old.ID, Status: QueryStatusPending}
	if err := tx.Create(earlierPending).Error; err != nil {
		t.Fatal(err)
	}
	rows := []*Query{
		{TaskID: taskID, TenantID: enterpriseID, QuestionID: 1, PlatformCode: "doubao", AccountID: old.ID, Status: QueryStatusFailed, Error: "input unavailable", FailureStage: "input_wait", FailureReason: "input_not_found", DispatchState: "not_started", ResponseText: "stale"},
		{TaskID: taskID, TenantID: enterpriseID, QuestionID: 2, PlatformCode: "doubao", AccountID: old.ID, Status: QueryStatusPending},
		{TaskID: taskID, TenantID: enterpriseID, QuestionID: 3, PlatformCode: "deepseek", AccountID: otherPlatform.ID, Status: QueryStatusPending},
		{TaskID: taskID, TenantID: enterpriseID, QuestionID: 4, PlatformCode: "doubao", AccountID: old.ID, Status: QueryStatusDone},
		{TaskID: taskID + 1, TenantID: enterpriseID, QuestionID: 5, PlatformCode: "doubao", AccountID: old.ID, Status: QueryStatusPending},
	}
	if err := tx.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(tx)
	ctx := context.Background()
	if err := repo.SwitchManagedTaskPlatformAccount(ctx, taskID, rows[0].ID, old.ID, next.ID, operator.ID); err != nil {
		t.Fatal(err)
	}
	var storedEarlier Query
	if err := tx.First(&storedEarlier, earlierPending.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedEarlier.AccountID != next.ID || storedEarlier.Status != QueryStatusPending {
		t.Fatalf("earlier pending query kept old account: %+v", storedEarlier)
	}
	var stored []Query
	if err := tx.Where("id IN ?", []int64{rows[0].ID, rows[1].ID, rows[2].ID, rows[3].ID, rows[4].ID}).Order("id ASC").Find(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if len(stored) != 5 || stored[0].AccountID != next.ID || stored[0].Status != QueryStatusPending ||
		stored[0].RetryCount != 1 || stored[0].Error != "" || stored[0].FailureReason != "" || stored[0].DispatchState != "" || stored[0].ResponseText != "" ||
		stored[1].AccountID != next.ID || stored[2].AccountID != otherPlatform.ID ||
		stored[3].AccountID != old.ID || stored[4].AccountID != old.ID {
		t.Fatalf("managed switch crossed task/platform/status boundary: %+v", stored)
	}

	// A running or guided-projected query may already have reached the platform.
	// Even if an upstream error is misclassified, persistence must reject replay.
	for _, status := range []string{QueryStatusRunning, QueryStatusDone} {
		unsafe := &Query{TaskID: taskID, TenantID: enterpriseID, QuestionID: 6, PlatformCode: "doubao", AccountID: old.ID, Status: status}
		if err := tx.Create(unsafe).Error; err != nil {
			t.Fatal(err)
		}
		if err := repo.SwitchManagedTaskPlatformAccount(ctx, taskID, unsafe.ID, old.ID, next.ID, operator.ID); !errors.Is(err, ErrQueryStateConflict) {
			t.Fatalf("status=%s switch error=%v, want state conflict", status, err)
		}
	}
	guided := &Query{TaskID: taskID, TenantID: enterpriseID, QuestionID: 7, PlatformCode: "doubao", AccountID: old.ID, Status: QueryStatusFailed, ResultMode: ResultModeGuidedSnapshot}
	if err := tx.Create(guided).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.SwitchManagedTaskPlatformAccount(ctx, taskID, guided.ID, old.ID, next.ID, operator.ID); !errors.Is(err, ErrQueryStateConflict) {
		t.Fatalf("guided snapshot switched after possible send: %v", err)
	}
	for _, dispatchState := range []string{"started", "unknown"} {
		unsafe := &Query{TaskID: taskID, TenantID: enterpriseID, QuestionID: 11, PlatformCode: "doubao", AccountID: old.ID, Status: QueryStatusFailed, DispatchState: dispatchState}
		if err := tx.Create(unsafe).Error; err != nil {
			t.Fatal(err)
		}
		if err := repo.SwitchManagedTaskPlatformAccount(ctx, taskID, unsafe.ID, old.ID, next.ID, operator.ID); !errors.Is(err, ErrQueryStateConflict) {
			t.Fatalf("dispatch_state=%s switched after uncertain send: %v", dispatchState, err)
		}
	}
	deletedReplacement := &platformaccount.Account{TenantID: operator.ID, PlatformCode: "doubao", AccountName: "deleted", Status: platformaccount.StatusHealthy, CookiesCipher: "test-cipher"}
	if err := tx.Create(deletedReplacement).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Delete(deletedReplacement).Error; err != nil {
		t.Fatal(err)
	}
	failedForDeleted := &Query{TaskID: taskID + 4, TenantID: enterpriseID, QuestionID: 10, PlatformCode: "doubao", AccountID: old.ID, Status: QueryStatusFailed}
	if err := tx.Create(failedForDeleted).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.SwitchManagedTaskPlatformAccount(ctx, failedForDeleted.TaskID, failedForDeleted.ID, old.ID, deletedReplacement.ID, operator.ID); !errors.Is(err, ErrQueryStateConflict) {
		t.Fatalf("deleted replacement account accepted: %v", err)
	}

	// Busy replacement lease is global across enterprises, but the account
	// rebind must remain committed as pending for the next scheduling pass.
	foreignRunning := &Query{TaskID: taskID + 2, TenantID: enterpriseID + 1, QuestionID: 8, PlatformCode: "doubao", AccountID: next.ID, Status: QueryStatusRunning}
	if err := tx.Create(foreignRunning).Error; err != nil {
		t.Fatal(err)
	}
	busy := &Query{TaskID: taskID + 3, TenantID: enterpriseID, QuestionID: 9, PlatformCode: "doubao", AccountID: old.ID, Status: QueryStatusFailed}
	if err := tx.Create(busy).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.SwitchManagedTaskPlatformAccount(ctx, busy.TaskID, busy.ID, old.ID, next.ID, operator.ID); !errors.Is(err, ErrAccountBusy) {
		t.Fatalf("busy replacement error=%v, want ErrAccountBusy", err)
	}
	var persistedBusy Query
	if err := tx.First(&persistedBusy, busy.ID).Error; err != nil {
		t.Fatal(err)
	}
	if persistedBusy.AccountID != next.ID || persistedBusy.Status != QueryStatusPending {
		t.Fatalf("busy switch did not preserve pending assignment: %+v", persistedBusy)
	}
}

func TestManagedGuidedLoginWithoutReplacementRecordsReasonMySQL(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN to run managed account failover integration test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&tenant.Organization{}, &platformaccount.Account{}, &Query{}, &QueryWaiter{}, &LoginSession{}, &desktoplogin.LoginSession{}); err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	operatorID, err := tenant.NewService(tx).FindOperatorOrgID()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		operator := &tenant.Organization{
			Name:        "__metric_no_replacement_" + time.Now().Format("20060102150405.000000000"),
			DisplayName: "metric no replacement", OrgType: "internal", Status: 1,
		}
		if err := tx.Create(operator).Error; err != nil {
			t.Fatal(err)
		}
		operatorID = operator.ID
	} else if err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.New(strings.Repeat("33", 32))
	if err != nil {
		t.Fatal(err)
	}
	cookies, err := cipher.Encrypt([]byte(`{"domain":"https://example.invalid","cookies":[{"name":"session","value":"test","domain":"example.invalid","path":"/"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	old := &platformaccount.Account{TenantID: operatorID, PlatformCode: "deepseek", AccountName: "old", Status: platformaccount.StatusHealthy, CookiesCipher: cookies}
	otherPlatform := &platformaccount.Account{TenantID: operatorID, PlatformCode: "kimi", AccountName: "other platform", Status: platformaccount.StatusHealthy, CookiesCipher: cookies}
	for _, account := range []*platformaccount.Account{old, otherPlatform} {
		if err := tx.Create(account).Error; err != nil {
			t.Fatal(err)
		}
	}
	const enterpriseID int64 = 910001
	const taskID int64 = 920001
	query := &Query{TaskID: taskID, TenantID: enterpriseID, QuestionID: 1, PlatformCode: "deepseek", AccountID: old.ID, Status: QueryStatusPending, ResultMode: ResultModeNatural}
	if err := tx.Create(query).Error; err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(tx)
	scheduler := &Scheduler{
		repo: repo, accountsSvc: platformaccount.NewService(tx, cipher), tenants: tenant.NewService(tx),
		cfgCache: SchedulerConfig{MaxAccountTries: 2}, log: zap.NewNop(),
	}
	loginErr := fmt.Errorf("%w: %w", prober.ErrLoginRequired, &pybrowser.APIError{
		Code: pybrowser.CodeLoginRequired, Status: http.StatusOK,
		FailureStage: "browser_execution", FailureReason: "unclassified", DispatchState: "not_started",
	})
	// Existing rows in a dedicated test database must not become replacements
	// for this synthetic query. Mark them as already failed in the task context.
	var existingDeepSeek []platformaccount.Account
	if err := tx.Where("tenant_id = ? AND platform_code = ? AND id <> ?", operatorID, "deepseek", old.ID).Find(&existingDeepSeek).Error; err != nil {
		t.Fatal(err)
	}
	failures := &managedAccountFailures{causes: map[int64]error{}}
	for _, account := range existingDeepSeek {
		failures.causes[account.ID] = loginErr
	}
	ctx := context.WithValue(context.Background(), managedAccountFailuresKey{}, failures)
	runs := 0
	err = scheduler.runQueryWithRetryPolicy(ctx, &Task{ID: taskID, TenantID: enterpriseID}, query,
		func(context.Context, *Task, *Query) error { runs++; return loginErr }, nil)
	if !errors.Is(err, prober.ErrLoginRequired) || runs != 1 {
		t.Fatalf("managed login failure was retried across platform or without a candidate: err=%v runs=%d", err, runs)
	}
	var stored Query
	if err := tx.First(&stored, query.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != QueryStatusFailed || stored.AccountID != old.ID || stored.RetryCount != 0 ||
		stored.FailureStage != "account_selection" || stored.FailureReason != "no_eligible_replacement" || stored.DispatchState != "not_started" {
		t.Fatalf("no same-platform replacement was not explained: %+v", stored)
	}
}
