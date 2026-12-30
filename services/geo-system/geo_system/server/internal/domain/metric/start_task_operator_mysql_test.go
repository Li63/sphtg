package metric_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/credit"
	"github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	"github.com/yuanxujie/geo-system/internal/domain/metric"
	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/domain/wallet"
	appcrypto "github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

// Uses the existing isolated, migrated MySQL fixture because StartTask's
// account-row locks and pending -> queued transaction are MySQL behavior.
func TestStartTaskUsesOneGEOAccountPerPlatformForAllQuestionsMySQL(t *testing.T) {
	db := openGuidedMetricMySQL(t)
	tenants := tenant.NewService(db)
	operatorOrgID, err := tenants.EnsureOperatorOrg()
	if err != nil {
		t.Fatal(err)
	}
	org := &tenant.Organization{
		Name: "managed-metric-start-enterprise", OrgType: "enterprise",
		MetricEnabled: 1, MetricAccountSource: tenant.MetricAccountSourcePlatform,
		CertStatus: "verified", Status: 1,
	}
	if err := db.Create(org).Error; err != nil {
		t.Fatal(err)
	}
	cipher, err := appcrypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := json.Marshal(platform.CookieBundle{Domain: "example.com", Cookies: []platform.Cookie{{Name: "sid", Value: "valid"}}})
	if err != nil {
		t.Fatal(err)
	}
	credential, err := cipher.Encrypt(bundle)
	if err != nil {
		t.Fatal(err)
	}
	accounts := []*platformaccount.Account{
		{TenantID: operatorOrgID, PlatformCode: "doubao", AccountName: "geo-1", Status: platformaccount.StatusHealthy, CookiesCipher: credential},
		{TenantID: operatorOrgID, PlatformCode: "doubao", AccountName: "geo-2", Status: platformaccount.StatusHealthy, CookiesCipher: credential},
		{TenantID: operatorOrgID, PlatformCode: "doubao", AccountName: "geo-unchecked", Status: platformaccount.StatusUnknown, CookiesCipher: credential},
		{TenantID: 0, IsPublicPool: 1, PlatformCode: "deepseek", AccountName: "old-public-pool", Status: platformaccount.StatusHealthy, CookiesCipher: credential},
	}
	for _, account := range accounts {
		if err := db.Create(account).Error; err != nil {
			t.Fatal(err)
		}
	}
	doubaoRule := rule.BuiltinRules()[0]
	if err := db.Create(&doubaoRule).Error; err != nil {
		t.Fatal(err)
	}
	repo := metric.NewRepository(db)
	walletSvc := wallet.NewService(db, zap.NewNop())
	creditSvc := credit.NewService(db, walletSvc, nil, zap.NewNop())
	pricingSvc := pricing.NewService(db, walletSvc, creditSvc, zap.NewNop())
	if err := pricingSvc.SaveCreditPricing(pricing.ActionMetric, pricing.LevelDirect, 0, 20); err != nil {
		t.Fatalf("set platform metric unit price: %v", err)
	}
	if _, err := creditSvc.Add(credit.TxnInput{TenantID: org.ID, Credits: 100,
		BizType: "test_grant", RefType: "seed", RefID: org.ID, Memo: "managed metric acceptance"}); err != nil {
		t.Fatalf("seed enterprise credits: %v", err)
	}
	svc := metric.NewService(repo, nil, rule.NewService(db), nil, platformaccount.NewService(db, cipher), nil,
		nil, tenants, nil, nil, nil, nil, nil, nil, zap.NewNop())
	svc.SetPricing(pricingSvc)
	t.Cleanup(svc.Shutdown)

	createTask := func(name, platforms string) *metric.Task {
		t.Helper()
		task := &metric.Task{TenantID: org.ID, Name: name, BrandName: name,
			Platforms: platforms, EvalKind: metric.EvalKindUnbranded, Status: metric.TaskStatusPending}
		if err := db.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
			t.Fatal(err)
		}
		for n := 1; n <= 3; n++ {
			question := &metric.Question{TaskID: task.ID, TenantID: org.ID, Position: n,
				Dimension: "口碑评价", Question: "问题", CreatedAt: time.Now()}
			if err := db.Create(question).Error; err != nil {
				t.Fatal(err)
			}
		}
		return task
	}

	managedTask := createTask("managed", "doubao,deepseek")
	if err := svc.StartTask(context.Background(), org.ID, managedTask.ID); err != nil {
		t.Fatalf("start managed task: %v", err)
	}
	managedQueries, err := repo.ListQueriesByTask(context.Background(), managedTask.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(managedQueries) != 3 {
		t.Fatalf("managed query count = %d, want 3", len(managedQueries))
	}
	selectedID := int64(0)
	for _, q := range managedQueries {
		if q.PlatformCode != "doubao" || q.Status != metric.QueryStatusPending ||
			(q.AccountID != accounts[0].ID && q.AccountID != accounts[1].ID) {
			t.Fatalf("managed query used unavailable platform/account: %+v", q)
		}
		if selectedID == 0 {
			selectedID = q.AccountID
		} else if q.AccountID != selectedID {
			t.Fatalf("one task/platform used multiple GEO accounts: first=%d later=%d", selectedID, q.AccountID)
		}
	}
	var storedManaged metric.Task
	if err := db.First(&storedManaged, managedTask.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedManaged.Platforms != "doubao" {
		t.Fatalf("managed task platforms = %q, want only doubao", storedManaged.Platforms)
	}
	if balance, err := creditSvc.Get(org.ID); err != nil || balance != 40 {
		t.Fatalf("managed balance=%d err=%v, want 40 after 3 x 20 credits", balance, err)
	}
	managedEmptyTask := createTask("managed-empty", "kimi")
	if err := svc.StartTask(context.Background(), org.ID, managedEmptyTask.ID); err == nil {
		t.Fatal("all-unavailable managed task unexpectedly started")
	}
	var storedManagedEmpty metric.Task
	if err := db.First(&storedManagedEmpty, managedEmptyTask.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedManagedEmpty.Status != metric.TaskStatusPending || storedManagedEmpty.Platforms != "kimi" {
		t.Fatalf("unavailable managed task changed: status=%q platforms=%q", storedManagedEmpty.Status, storedManagedEmpty.Platforms)
	}
	if managedEmptyQueries, err := repo.ListQueriesByTask(context.Background(), managedEmptyTask.ID); err != nil || len(managedEmptyQueries) != 0 {
		t.Fatalf("unavailable managed task queries=%d err=%v, want none", len(managedEmptyQueries), err)
	}
	if balance, err := creditSvc.Get(org.ID); err != nil || balance != 40 {
		t.Fatalf("balance after unavailable managed run=%d err=%v, want 40", balance, err)
	}
	if err := svc.DeleteAccount(context.Background(), operatorOrgID, selectedID); !errors.Is(err, metric.ErrAccountBusy) {
		t.Fatalf("delete operator account assigned to paid pending queries = %v, want busy", err)
	}
	if err := desktoplogin.NewService(db, cipher).DeleteAccountIfIdle(context.Background(), operatorOrgID, selectedID, desktoplogin.KindMetric); !errors.Is(err, desktoplogin.ErrAccountBusy) {
		t.Fatalf("desktop delete operator account assigned to paid pending queries = %v, want busy", err)
	}
	if _, err := svc.CheckHealth(context.Background(), operatorOrgID, selectedID); !errors.Is(err, metric.ErrAccountBusy) {
		t.Fatalf("check operator account assigned to paid pending queries = %v, want busy", err)
	}

	// A durable operator maintenance lease is visible to query claiming across
	// processes, including when a task is enqueued while the check is underway.
	lease := &metric.LoginSession{TenantID: operatorOrgID, PlatformCode: "doubao",
		AccountID: selectedID, TargetAccountID: selectedID,
		Status: metric.LoginStatusWaiting, Phase: "operator_maintenance",
		ExpiresAt: time.Now().Add(time.Minute)}
	if err := db.Create(lease).Error; err != nil {
		t.Fatal(err)
	}
	var firstPending *metric.Query
	for _, q := range managedQueries {
		if q.AccountID == selectedID {
			firstPending = q
			break
		}
	}
	if firstPending == nil {
		t.Fatal("managed task has no pending operator query")
	}
	if err := db.Model(&metric.Task{}).Where("id = ?", firstPending.TaskID).
		Update("status", metric.TaskStatusRunning).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.SetQueryRunning(context.Background(), firstPending.ID); !errors.Is(err, metric.ErrAccountManualBrowsing) {
		t.Fatalf("query claim during operator maintenance = %v, want lease conflict", err)
	}
	if err := db.Model(lease).Update("status", metric.LoginStatusFailed).Error; err != nil {
		t.Fatal(err)
	}
	unusedID := accounts[0].ID
	if selectedID == unusedID {
		unusedID = accounts[1].ID
	}
	if _, err := svc.CheckHealth(context.Background(), operatorOrgID, unusedID); err == nil {
		t.Fatal("fixture without prober/browser unexpectedly completed health check")
	}
	var failedLease metric.LoginSession
	if err := db.Where("target_account_id = ? AND phase = ?", unusedID, "operator_maintenance").
		Order("id DESC").First(&failedLease).Error; err != nil {
		t.Fatalf("operator health check did not create durable lease: %v", err)
	}
	if failedLease.Status != metric.LoginStatusFailed {
		t.Fatalf("operator health lease status = %q, want failed release", failedLease.Status)
	}
	if err := svc.DeleteAccount(context.Background(), operatorOrgID, unusedID); err != nil {
		t.Fatalf("delete idle operator account after lease release: %v", err)
	}
	if _, err := platformaccount.NewService(db, cipher).Get(operatorOrgID, unusedID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("deleted operator account still readable: %v", err)
	}

	// Switching the enterprise back to its own source does not mutate the old
	// task. A new task must select only its private credential.
	if err := db.Model(org).Update("metric_account_source", tenant.MetricAccountSourceTenant).Error; err != nil {
		t.Fatal(err)
	}
	private := &platformaccount.Account{TenantID: org.ID, PlatformCode: "doubao", AccountName: "enterprise",
		Status: platformaccount.StatusHealthy, CookiesCipher: credential}
	if err := db.Create(private).Error; err != nil {
		t.Fatal(err)
	}
	privateExpired := &platformaccount.Account{TenantID: org.ID, PlatformCode: "doubao", AccountName: "enterprise-expired",
		Status: platformaccount.StatusExpired, CookiesCipher: credential}
	if err := db.Create(privateExpired).Error; err != nil {
		t.Fatal(err)
	}
	recovered := &platformaccount.Account{TenantID: org.ID, PlatformCode: "deepseek", AccountName: "enterprise-recovered",
		Status: platformaccount.StatusExpired, CookiesCipher: credential}
	if err := db.Create(recovered).Error; err != nil {
		t.Fatal(err)
	}
	privateTask := createTask("private", "doubao,deepseek")
	if err := svc.StartTask(context.Background(), org.ID, privateTask.ID); err != nil {
		t.Fatalf("start private task: %v", err)
	}
	privateQueries, err := repo.ListQueriesByTask(context.Background(), privateTask.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(privateQueries) != 3 {
		t.Fatalf("private query count = %d, want 3", len(privateQueries))
	}
	for _, q := range privateQueries {
		if q.PlatformCode != "doubao" || q.Status != metric.QueryStatusPending || q.AccountID != private.ID {
			t.Fatalf("private task crossed account source: %+v", q)
		}
	}
	var storedPrivate metric.Task
	if err := db.First(&storedPrivate, privateTask.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedPrivate.Platforms != "doubao" {
		t.Fatalf("private task platforms = %q, want only doubao", storedPrivate.Platforms)
	}
	if balance, err := creditSvc.Get(org.ID); err != nil || balance != 20 {
		t.Fatalf("private balance=%d err=%v, want 20 after one more 20-credit task", balance, err)
	}

	// A fully unavailable run remains pending and leaves both queries and billing untouched.
	emptyTask := createTask("empty", "kimi")
	if err := svc.StartTask(context.Background(), org.ID, emptyTask.ID); err == nil {
		t.Fatal("all-unavailable private task unexpectedly started")
	}
	var storedEmpty metric.Task
	if err := db.First(&storedEmpty, emptyTask.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedEmpty.Status != metric.TaskStatusPending || storedEmpty.Platforms != "kimi" {
		t.Fatalf("unavailable task changed: status=%q platforms=%q", storedEmpty.Status, storedEmpty.Platforms)
	}
	if emptyQueries, err := repo.ListQueriesByTask(context.Background(), emptyTask.ID); err != nil || len(emptyQueries) != 0 {
		t.Fatalf("unavailable task queries=%d err=%v, want none", len(emptyQueries), err)
	}
	if balance, err := creditSvc.Get(org.ID); err != nil || balance != 20 {
		t.Fatalf("balance after unavailable run=%d err=%v, want 20", balance, err)
	}

	// New tasks inspect accounts again. A recovered platform joins the next run.
	if err := db.Model(recovered).Update("status", platformaccount.StatusHealthy).Error; err != nil {
		t.Fatal(err)
	}
	recoveredTask := createTask("recovered", "doubao,deepseek")
	if err := svc.StartTask(context.Background(), org.ID, recoveredTask.ID); err != nil {
		t.Fatalf("start task after account recovery: %v", err)
	}
	recoveredQueries, err := repo.ListQueriesByTask(context.Background(), recoveredTask.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(recoveredQueries) != 6 {
		t.Fatalf("recovered query count = %d, want 6", len(recoveredQueries))
	}
	perPlatform := map[string]int{}
	for _, q := range recoveredQueries {
		if q.Status != metric.QueryStatusPending {
			t.Fatalf("recovered query not pending: %+v", q)
		}
		perPlatform[q.PlatformCode]++
		if q.PlatformCode == "deepseek" && q.AccountID != recovered.ID {
			t.Fatalf("recovered platform used wrong account: %+v", q)
		}
	}
	if perPlatform["doubao"] != 3 || perPlatform["deepseek"] != 3 || len(perPlatform) != 2 {
		t.Fatalf("recovered platform query counts = %v, want three each", perPlatform)
	}
	var storedRecovered metric.Task
	if err := db.First(&storedRecovered, recoveredTask.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedRecovered.Platforms != "doubao,deepseek" {
		t.Fatalf("recovered task platforms = %q", storedRecovered.Platforms)
	}
	if balance, err := creditSvc.Get(org.ID); err != nil || balance != 0 {
		t.Fatalf("balance after recovered tenant run=%d err=%v, want 0", balance, err)
	}
}
