package platformaccount

import (
	"errors"
	"os"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	appcrypto "github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestPublicCredentialCommitRequiresPreboundMatchingSubjectMySQL(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN to run public subject integration test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Migrator().DropTable(&Account{})
	if err := db.AutoMigrate(&Account{}); err != nil {
		t.Fatal(err)
	}
	cipher, err := appcrypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(db, cipher)
	account := &Account{
		TenantID: 0, IsPublicPool: 1, PlatformCode: "doubao", AccountName: "shared",
		CookiesCipher: "old-cipher", CredentialVersion: 1, BundleSchemaVersion: 2,
	}
	if err := db.Create(account).Error; err != nil {
		t.Fatal(err)
	}
	bundle := platform.CookieBundle{SchemaVersion: 2, Domain: "doubao.com", Cookies: []platform.Cookie{{Name: "sid", Value: "secret"}}}
	commit := func(expected uint64, subject string) error {
		return db.Transaction(func(tx *gorm.DB) error {
			_, err := svc.CommitCredentialCandidateInTx(tx, CommitCredentialCandidateInput{
				TenantID: 101, AccountID: account.ID, PlatformCode: account.PlatformCode,
				ExpectedVersion: expected, Bundle: bundle, Status: StatusHealthy,
				PlatformSubjectHash: subject, AllowPublicPool: true,
			})
			return err
		})
	}
	bound := HashPlatformSubject("doubao", "subject-a")
	if err := commit(1, bound); !errors.Is(err, ErrPlatformSubjectMismatch) {
		t.Fatalf("unbound public account accepted first writer: %v", err)
	}
	var stored Account
	if err := db.First(&stored, account.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.CredentialVersion != 1 || stored.CookiesCipher != "old-cipher" || stored.PlatformSubjectHash != "" {
		t.Fatalf("rejected first writer mutated public credential: %+v", stored)
	}
	if err := db.Model(&Account{}).Where("id = ?", account.ID).Update("platform_subject_hash", bound).Error; err != nil {
		t.Fatal(err)
	}
	for _, subject := range []string{"", HashPlatformSubject("doubao", "subject-b")} {
		if err := commit(1, subject); !errors.Is(err, ErrPlatformSubjectMismatch) {
			t.Fatalf("public account accepted subject %q: %v", subject, err)
		}
	}
	if err := commit(1, bound); err != nil {
		t.Fatalf("matching public subject rejected: %v", err)
	}
	stored = Account{}
	if err := db.First(&stored, account.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.CredentialVersion != 2 || stored.PlatformSubjectHash != bound || stored.CookiesCipher == "old-cipher" {
		t.Fatalf("matching public commit not persisted safely: %+v", stored)
	}
}
