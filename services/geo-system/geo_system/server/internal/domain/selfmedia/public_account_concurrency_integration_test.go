package selfmedia

import (
	"os"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// TestPublicAccountPublishClaimIsGlobalMySQL proves that a running publish from
// one tenant holds a public account lease against every other tenant, and that
// a terminal transition releases the lease.
func TestPublicAccountPublishClaimIsGlobalMySQL(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN to run public account concurrency test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range []any{&LoginSession{}, &desktoplogin.LoginSession{}, &publish.Record{}, &platformaccount.Account{}, &article.Article{}, &tenant.Organization{}} {
		_ = db.Migrator().DropTable(model)
	}
	if err := db.AutoMigrate(&tenant.Organization{}, &article.Article{}, &platformaccount.Account{}, &publish.Record{}, &LoginSession{}, &desktoplogin.LoginSession{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE IF NOT EXISTS tenant_seq_counters (tenant_id BIGINT NOT NULL, entity VARCHAR(64) NOT NULL, seq BIGINT NOT NULL DEFAULT 0, PRIMARY KEY (tenant_id, entity))").Error; err != nil {
		t.Fatal(err)
	}
	for _, org := range []tenant.Organization{{ID: 101, Name: "tenant-a"}, {ID: 202, Name: "tenant-b"}} {
		if err := db.Create(&org).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, art := range []article.Article{
		{ID: 1, TenantID: 101, Title: "a", Status: article.StatusApproved},
		{ID: 2, TenantID: 202, Title: "b", Status: article.StatusApproved},
		{ID: 3, TenantID: 202, Title: "c", Status: article.StatusApproved},
	} {
		if err := db.Create(&art).Error; err != nil {
			t.Fatal(err)
		}
	}
	account := &platformaccount.Account{
		TenantID: 0, IsPublicPool: 1, PlatformCode: "toutiao", AccountName: "shared",
		CookiesCipher: "credential", CredentialVersion: 1,
	}
	if err := db.Create(account).Error; err != nil {
		t.Fatal(err)
	}
	running := &publish.Record{
		TenantID: 101, ArticleID: 1, AccountID: account.ID, PlatformCode: "toutiao",
		Mode: publish.ModeManual, Status: publish.StatusRunning, ReviewStatus: publish.ReviewAutoApproved,
	}
	pending := &publish.Record{
		TenantID: 202, ArticleID: 2, AccountID: account.ID, PlatformCode: "toutiao",
		Mode: publish.ModeManual, Status: publish.StatusPending, ReviewStatus: publish.ReviewAutoApproved,
	}
	if err := db.Create(running).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(pending).Error; err != nil {
		t.Fatal(err)
	}
	svc := &Service{db: db}
	if svc.claimPublishRecord(*pending) {
		t.Fatal("tenant B claimed a public account while tenant A had a running publish")
	}
	var stored publish.Record
	if err := db.First(&stored, pending.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != publish.StatusPending {
		t.Fatalf("blocked record status=%q, want pending", stored.Status)
	}
	if err := db.Model(running).Update("status", publish.StatusSuccess).Error; err != nil {
		t.Fatal(err)
	}
	if !svc.claimPublishRecord(*pending) {
		t.Fatal("terminal publish did not release the public account lease")
	}
	if err := db.First(&stored, pending.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != publish.StatusRunning {
		t.Fatalf("released record status=%q, want running", stored.Status)
	}
	if len(stored.AttemptID) != 36 {
		t.Fatal("online claim did not persist a unique attempt_id")
	}
	if err := db.Model(&stored).Update("status", publish.StatusSuccess).Error; err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	protected := &publish.Record{
		TenantID: 202, ArticleID: 3, AccountID: account.ID, PlatformCode: "toutiao",
		Mode: publish.ModeManual, Status: publish.StatusPending, ExecutionChannel: publish.ExecutionOnline,
		ReviewStatus: publish.ReviewAutoApproved, FinalSubmitStartedAt: &started,
	}
	if err := db.Create(protected).Error; err != nil {
		t.Fatal(err)
	}
	if svc.claimPublishRecord(*protected) {
		t.Fatal("pending row with final-submit evidence was reclaimed")
	}
	var protectedStored publish.Record
	if err := db.First(&protectedStored, protected.ID).Error; err != nil || protectedStored.Status != publish.StatusPending {
		t.Fatalf("protected pending record was mutated: %+v err=%v", protectedStored, err)
	}
}
