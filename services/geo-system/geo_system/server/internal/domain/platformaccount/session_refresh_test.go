package platformaccount

import (
	"encoding/json"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestRefreshMetricSessionBundlePreservesVersionAndFingerprintSeed(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}), &gorm.Config{SkipDefaultTransaction: true})
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(db, cipher)

	initialBundle := platform.CookieBundle{
		SchemaVersion: 2,
		Domain:        "www.doubao.com",
		Cookies:       []platform.Cookie{{Name: "sessionid", Value: "old-token", Domain: ".doubao.com"}},
		Extra:         map[string]string{"fingerprint_seed": "1357924680"},
	}
	initialPlain, err := json.Marshal(initialBundle)
	if err != nil {
		t.Fatal(err)
	}
	initialCipher, err := cipher.EncryptWithAAD(initialPlain, credentialAAD(9, 21, "doubao", 4))
	if err != nil {
		t.Fatal(err)
	}

	rows := sqlmock.NewRows([]string{"id", "tenant_id", "platform_code", "cookies_cipher", "credential_version", "metric_refresh_revision", "bundle_schema_version"}).
		AddRow(int64(21), int64(9), "doubao", initialCipher, uint64(4), uint64(0), uint8(2))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT `id`,`tenant_id`,`platform_code`,`cookies_cipher`,`credential_version`,`metric_refresh_revision`,`bundle_schema_version` FROM `platform_accounts` WHERE id = ? AND `platform_accounts`.`deleted_at` IS NULL ORDER BY `platform_accounts`.`id` LIMIT ?")).
		WithArgs(int64(21), 1).
		WillReturnRows(rows)

	mock.ExpectExec("UPDATE `platform_accounts` SET").
		WillReturnResult(sqlmock.NewResult(0, 1))

	refreshed := platform.CookieBundle{
		SchemaVersion: 2,
		Domain:        "www.doubao.com",
		Cookies:       []platform.Cookie{{Name: "sessionid", Value: "rotated-token", Domain: ".doubao.com"}},
	}
	updated, err := svc.RefreshMetricSessionBundle(21, 4, 0, refreshed)
	if err != nil {
		t.Fatalf("RefreshMetricSessionBundle error: %v", err)
	}
	if !updated {
		t.Fatal("expected RefreshMetricSessionBundle to update row")
	}

	// 同一人工凭据版本下，先完成的被动写回已推进修订号；旧快照不得覆盖它。
	rowsRevision := sqlmock.NewRows([]string{"id", "tenant_id", "platform_code", "cookies_cipher", "credential_version", "metric_refresh_revision", "bundle_schema_version"}).
		AddRow(int64(21), int64(9), "doubao", initialCipher, uint64(4), uint64(1), uint8(2))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT `id`,`tenant_id`,`platform_code`,`cookies_cipher`,`credential_version`,`metric_refresh_revision`,`bundle_schema_version` FROM `platform_accounts` WHERE id = ? AND `platform_accounts`.`deleted_at` IS NULL ORDER BY `platform_accounts`.`id` LIMIT ?")).
		WithArgs(int64(21), 1).WillReturnRows(rowsRevision)
	updatedRevision, err := svc.RefreshMetricSessionBundle(21, 4, 0, refreshed)
	if err != nil || updatedRevision {
		t.Fatalf("stale revision updated=%v err=%v", updatedRevision, err)
	}

	// 当期间已发生人工重登(credential_version 从 4 升到 5),旧会话写回应静默跳过不报错
	rowsStale := sqlmock.NewRows([]string{"id", "tenant_id", "platform_code", "cookies_cipher", "credential_version", "metric_refresh_revision", "bundle_schema_version"}).
		AddRow(int64(21), int64(9), "doubao", initialCipher, uint64(5), uint64(0), uint8(2))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT `id`,`tenant_id`,`platform_code`,`cookies_cipher`,`credential_version`,`metric_refresh_revision`,`bundle_schema_version` FROM `platform_accounts` WHERE id = ? AND `platform_accounts`.`deleted_at` IS NULL ORDER BY `platform_accounts`.`id` LIMIT ?")).
		WithArgs(int64(21), 1).
		WillReturnRows(rowsStale)

	updatedStale, err := svc.RefreshMetricSessionBundle(21, 4, 0, refreshed)
	if err != nil {
		t.Fatalf("stale RefreshMetricSessionBundle returned error: %v", err)
	}
	if updatedStale {
		t.Fatal("stale RefreshMetricSessionBundle must not overwrite newer credential_version")
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
