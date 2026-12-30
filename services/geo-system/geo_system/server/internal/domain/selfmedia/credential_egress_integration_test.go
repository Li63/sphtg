package selfmedia

import (
	"fmt"
	"os"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

// A route assignment may change while a browser is open. Credential saving is
// deliberately independent: version CAS and account identity remain the only
// concurrency gates. This opt-in test creates a temporary MySQL database.
func TestCloudReloginRouteChangeDoesNotRollbackCredentialCAS(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run credential egress transaction test")
	}
	adminConfig, err := mysqldriver.ParseDSN(adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	database := fmt.Sprintf("geo_selfmedia_egress_%d", time.Now().UnixNano())
	adminDB, err := gorm.Open(gormmysql.Open(adminDSN), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := adminDB.Exec("CREATE DATABASE `" + database + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci").Error; err != nil {
		t.Fatal(err)
	}
	defer adminDB.Exec("DROP DATABASE IF EXISTS `" + database + "`") //nolint:errcheck

	adminConfig.DBName = database
	db, err := gorm.Open(gormmysql.Open(adminConfig.FormatDSN()), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&tenant.Organization{}, &platformaccount.Account{}, &proxy.Proxy{}, &proxy.Assignment{}); err != nil {
		t.Fatal(err)
	}
	org := tenant.Organization{Name: "egress transaction", ProxyDedicated: 0}
	if err := db.Create(&org).Error; err != nil {
		t.Fatal(err)
	}
	account := platformaccount.Account{
		TenantID: org.ID, PlatformCode: "qq", AccountName: "企鹅号", CookiesCipher: "old",
		Status: platformaccount.StatusHealthy, CredentialVersion: 1,
	}
	if err := db.Create(&account).Error; err != nil {
		t.Fatal(err)
	}
	for _, route := range []proxy.Proxy{
		{ID: 13, IP: "192.0.2.13", Port: 8080, Status: proxy.StatusHealthy, Enabled: 1},
		{ID: 14, IP: "192.0.2.14", Port: 8080, Status: proxy.StatusHealthy, Enabled: 1},
	} {
		if err := db.Create(&route).Error; err != nil {
			t.Fatal(err)
		}
	}
	// The browser session used proxy 13, but current policy rotated the durable
	// assignment to 14 before the new credential was saved.
	if err := db.Create(&proxy.Assignment{PlatformCode: "qq", AccountID: account.ID, ProxyID: 14, AssignedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	accounts := platformaccount.NewService(db, cipher)
	bundle := platform.CookieBundle{SchemaVersion: 2, Cookies: []platform.Cookie{{Name: "sid", Value: "new", Domain: ".qq.com", Path: "/"}}}
	err = db.Transaction(func(tx *gorm.DB) error {
		_, err := accounts.CommitCredentialCandidateInTx(tx, platformaccount.CommitCredentialCandidateInput{
			TenantID: org.ID, AccountID: account.ID, PlatformCode: account.PlatformCode,
			ExpectedVersion: 1, Bundle: bundle, Status: platformaccount.StatusHealthy,
		})
		return err
	})
	if err != nil {
		t.Fatalf("credential save rejected after route change: %v", err)
	}
	var after platformaccount.Account
	if err := db.First(&after, account.ID).Error; err != nil {
		t.Fatal(err)
	}
	if after.CredentialVersion != 2 || after.CookiesCipher == "old" {
		t.Fatalf("credential CAS did not commit: version=%d cipher=%q", after.CredentialVersion, after.CookiesCipher)
	}
}
