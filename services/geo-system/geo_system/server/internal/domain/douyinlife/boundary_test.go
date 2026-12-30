package douyinlife

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

func mockLifeService(t *testing.T) (*Service, sqlmock.Sqlmock) {
	t.Helper()
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	return &Service{DB: db, Cipher: cipher}, mock
}

func lifeRows(tenantID int64, groupID, cipher string) *sqlmock.Rows {
	now := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	return sqlmock.NewRows([]string{"tenant_id", "group_id", "group_name", "credentials_cipher", "status", "created_at", "updated_at"}).
		AddRow(tenantID, groupID, groupID, cipher, "active", now, now)
}

func TestGetBindingScopesEveryLookupToTenant(t *testing.T) {
	svc, mock := mockLifeService(t)
	mock.ExpectQuery("SELECT .* FROM .*douyin_life_bindings").
		WithArgs(int64(7), 1).WillReturnRows(lifeRows(7, "100", "encrypted"))
	b, err := svc.GetBinding(context.Background(), 7)
	if err != nil || b.GroupID != "100" {
		t.Fatalf("tenant 7 binding: %+v %v", b, err)
	}
	mock.ExpectQuery("SELECT .* FROM .*douyin_life_bindings").
		WithArgs(int64(8), 1).WillReturnRows(sqlmock.NewRows([]string{"tenant_id"}))
	if _, err := svc.GetBinding(context.Background(), 8); !errors.Is(err, ErrNotBound) {
		t.Fatalf("other tenant must not see binding: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCredentialCipherCannotCrossTenant(t *testing.T) {
	svc, mock := mockLifeService(t)
	bundle := platform.CookieBundle{Domain: ".douyin.com", Cookies: []platform.Cookie{{Name: "token", Value: "secret", Domain: ".douyin.com", Path: "/"}}}
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := svc.Cipher.EncryptWithAAD(raw, aad(7))
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery("SELECT .* FROM .*douyin_life_bindings").
		WithArgs(int64(8), 1).WillReturnRows(lifeRows(8, "100", encrypted))
	if _, _, err := svc.Credential(context.Background(), 8); err == nil {
		t.Fatal("tenant 8 decrypted tenant 7 credential")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestExpiredBindingRejectsOverviewBeforeUsingCredential(t *testing.T) {
	svc, mock := mockLifeService(t)
	now := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery("SELECT .* FROM .*douyin_life_bindings").
		WithArgs(int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"tenant_id", "group_id", "group_name", "credentials_cipher", "status", "created_at", "updated_at"}).
			AddRow(7, "100", "merchant", "invalid-cipher", "expired", now, now))
	_, err := svc.ReadOverview(context.Background(), 7, "2026-10-26", "2026-11-01", "")
	if !errors.Is(err, ErrLoginRequired) {
		t.Fatalf("expired binding must require login before decrypt or browser access: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSaveVerifiedRejectsDifferentMerchant(t *testing.T) {
	svc, mock := mockLifeService(t)
	bundle := platform.CookieBundle{Domain: ".douyin.com", Cookies: []platform.Cookie{{Name: "token", Value: "opaque", Domain: ".douyin.com", Path: "/"}}}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM .*douyin_life_bindings").
		WithArgs(int64(7), 1).WillReturnRows(lifeRows(7, "original", "encrypted"))
	mock.ExpectRollback()
	err := svc.SaveVerified(context.Background(), 7, "other", "", bundle)
	if !errors.Is(err, ErrGroupConflict) {
		t.Fatalf("expected group conflict, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestIncompleteCookieInputRejectedBeforeBrowser(t *testing.T) {
	for _, raw := range []string{"", "{", "[]", "not a cookie"} {
		if _, err := platform.ParseCookieInputForPlatform([]byte(raw), origin); err == nil {
			t.Fatalf("accepted incomplete cookie input %q", raw)
		}
	}
}
