package platformaccount

import (
	"os"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestNightlyHealthSelectionAndCredentialCASMySQL(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN to run health persistence integration test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Migrator().DropTable(&Account{})
	if err := db.AutoMigrate(&Account{}); err != nil {
		t.Fatal(err)
	}
	svc := NewService(db, nil)
	accounts := []Account{
		{TenantID: 11, PlatformCode: "toutiao", AccountName: "tenant healthy", Status: StatusHealthy, CookiesCipher: "test", CredentialVersion: 1},
		{TenantID: 0, IsPublicPool: 1, PlatformCode: "zhihu", AccountName: "pool healthy", Status: StatusHealthy, CookiesCipher: "test", CredentialVersion: 1},
		{TenantID: 12, PlatformCode: "toutiao", AccountName: "expired", Status: StatusExpired, CookiesCipher: "test", CredentialVersion: 1},
		{TenantID: 12, PlatformCode: "doubao", AccountName: "metric", Status: StatusHealthy, CookiesCipher: "test", CredentialVersion: 1},
		{TenantID: 12, PlatformCode: "zhihu", AccountName: "later healthy", Status: StatusHealthy, CookiesCipher: "test", CredentialVersion: 1},
	}
	for i := range accounts {
		if err := db.Create(&accounts[i]).Error; err != nil {
			t.Fatal(err)
		}
	}
	codes := []string{"toutiao", "zhihu"}
	first, err := svc.ListHealthyForNightlyCheck(0, 2, codes)
	if err != nil || len(first) != 2 || first[0].ID != accounts[0].ID || first[1].ID != accounts[1].ID {
		t.Fatalf("first page=%+v err=%v", first, err)
	}
	second, err := svc.ListHealthyForNightlyCheck(first[1].ID, 2, codes)
	if err != nil || len(second) != 1 || second[0].ID != accounts[4].ID {
		t.Fatalf("second page=%+v err=%v", second, err)
	}

	account := accounts[0]
	start := time.Now()
	updated, err := svc.RecordHealthCheckForPublish(account.TenantID, account.ID, 1, start, "", "platform unavailable")
	if err != nil || !updated {
		t.Fatalf("inconclusive result failed: updated=%v err=%v", updated, err)
	}
	var stored Account
	if err := db.First(&stored, account.ID).Error; err != nil || stored.Status != StatusHealthy || stored.LastCheckNote != "platform unavailable" {
		t.Fatalf("inconclusive check changed status or lost note: %+v err=%v", stored, err)
	}
	updated, err = svc.RecordHealthCheckForPublish(account.TenantID, account.ID, 1, start.Add(-time.Second), StatusExpired, "stale check")
	if err != nil || updated {
		t.Fatalf("older check overwrote result: updated=%v err=%v", updated, err)
	}
	if err := db.Model(&Account{}).Where("id = ?", account.ID).Update("credential_version", 2).Error; err != nil {
		t.Fatal(err)
	}
	updated, err = svc.RecordHealthCheckForPublish(account.TenantID, account.ID, 1, time.Now().Add(time.Second), StatusExpired, "old credential")
	if err != nil || updated {
		t.Fatalf("old credential overwrote relogin: updated=%v err=%v", updated, err)
	}
	updated, err = svc.RecordHealthCheckForPublish(account.TenantID, account.ID, 2, time.Now().Add(time.Second), StatusExpired, "login required")
	if err != nil || !updated {
		t.Fatalf("explicit expiry was not recorded: updated=%v err=%v", updated, err)
	}
	if err := db.First(&stored, account.ID).Error; err != nil || stored.Status != StatusExpired {
		t.Fatalf("explicit expiry did not update status: %+v err=%v", stored, err)
	}
}
