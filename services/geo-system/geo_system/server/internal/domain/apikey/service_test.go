package apikey

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func newMockDB(t *testing.T) (*gorm.DB, sqlmock.Sqlmock, func()) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	gdb, err := gorm.Open(mysql.New(mysql.Config{
		Conn:                      sqlDB,
		SkipInitializeWithVersion: true,
	}), &gorm.Config{
		Logger: logger.Discard,
	})
	if err != nil {
		_ = sqlDB.Close()
		t.Fatalf("gorm.Open: %v", err)
	}
	return gdb, mock, func() { _ = sqlDB.Close() }
}

func TestCreateSuccessDefaultBindUser(t *testing.T) {
	gdb, mock, cleanup := newMockDB(t)
	defer cleanup()

	svc := NewService(gdb)

	mock.ExpectQuery("SELECT \\* FROM `users` WHERE .*id = \\? AND tenant_id = \\?").
		WithArgs(int64(10), int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "username", "email", "role", "display_name", "status"}).
			AddRow(10, 7, "alice", "alice@acme.com", string(jwt.RoleOrgAdmin), "Alice", 1))

	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `portal_api_keys`").
		WillReturnResult(sqlmock.NewResult(42, 1))
	mock.ExpectCommit()

	res, err := svc.Create(context.Background(), CreateInput{
		TenantID:  7,
		CreatorID: 10,
		Name:      "  MCP Production Key  ",
	})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}
	if !strings.HasPrefix(res.PlainKey, KeyPrefix) {
		t.Fatalf("plain key %q missing prefix %q", res.PlainKey, KeyPrefix)
	}
	if len(res.PlainKey) != len(KeyPrefix)+43 {
		t.Fatalf("unexpected plain key length %d", len(res.PlainKey))
	}
	if res.Item.KeyPrefix != res.PlainKey[:keyPrefixDisplayLen] {
		t.Fatalf("key_prefix=%q want %q", res.Item.KeyPrefix, res.PlainKey[:keyPrefixDisplayLen])
	}
	if res.Item.KeyHash != HashKey(res.PlainKey) {
		t.Fatalf("key_hash mismatch")
	}
	if res.Item.Name != "MCP Production Key" {
		t.Fatalf("name=%q want trimmed", res.Item.Name)
	}
	if res.Item.UserID != 10 || res.Item.UserName != "Alice" || res.Item.UserEmail != "alice@acme.com" || res.Item.UserRole != string(jwt.RoleOrgAdmin) {
		t.Fatalf("unexpected enriched user view: %+v", res.Item)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock expectations: %v", err)
	}
}

func TestCreateValidationErrors(t *testing.T) {
	gdb, mock, cleanup := newMockDB(t)
	defer cleanup()

	svc := NewService(gdb)

	if _, err := svc.Create(context.Background(), CreateInput{TenantID: 7, CreatorID: 10, Name: "   "}); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("empty name err=%v want ErrInvalidName", err)
	}
	if _, err := svc.Create(context.Background(), CreateInput{TenantID: 7, CreatorID: 10, Name: strings.Repeat("a", 101)}); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("too long name err=%v want ErrInvalidName", err)
	}

	// Bound user not found
	mock.ExpectQuery("SELECT \\* FROM `users` WHERE .*id = \\? AND tenant_id = \\?").
		WithArgs(int64(99), int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	if _, err := svc.Create(context.Background(), CreateInput{TenantID: 7, CreatorID: 10, BindUserID: 99, Name: "Key"}); !errors.Is(err, ErrInvalidBindUser) {
		t.Fatalf("missing user err=%v want ErrInvalidBindUser", err)
	}

	// Bound user disabled
	mock.ExpectQuery("SELECT \\* FROM `users` WHERE .*id = \\? AND tenant_id = \\?").
		WithArgs(int64(11), int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "username", "role", "status"}).
			AddRow(11, 7, "bob", string(jwt.RoleOrgUser), 0))
	if _, err := svc.Create(context.Background(), CreateInput{TenantID: 7, CreatorID: 10, BindUserID: 11, Name: "Key"}); !errors.Is(err, ErrInvalidBindUser) {
		t.Fatalf("disabled user err=%v want ErrInvalidBindUser", err)
	}

	// Bound user wrong role (super_admin)
	mock.ExpectQuery("SELECT \\* FROM `users` WHERE .*id = \\? AND tenant_id = \\?").
		WithArgs(int64(12), int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "username", "role", "status"}).
			AddRow(12, 7, "root", string(jwt.RoleSuperAdmin), 1))
	if _, err := svc.Create(context.Background(), CreateInput{TenantID: 7, CreatorID: 10, BindUserID: 12, Name: "Key"}); !errors.Is(err, ErrInvalidBindUser) {
		t.Fatalf("wrong role err=%v want ErrInvalidBindUser", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock expectations: %v", err)
	}
}

func TestListEnrichesUsers(t *testing.T) {
	gdb, mock, cleanup := newMockDB(t)
	defer cleanup()

	svc := NewService(gdb)
	now := time.Now().UTC().Truncate(time.Second)

	mock.ExpectQuery("SELECT \\* FROM `portal_api_keys` WHERE tenant_id = \\? ORDER BY id DESC").
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "user_id", "created_by", "name", "key_prefix", "key_hash", "status", "created_at", "updated_at"}).
			AddRow(2, 7, 11, 10, "Reader", "geo_pk_bbbbbbbb", "hash2", 1, now, now).
			AddRow(1, 7, 10, 10, "Admin", "geo_pk_aaaaaaaa", "hash1", 1, now, now))

	mock.ExpectQuery("SELECT `id`,`username`,`display_name`,`email`,`role` FROM `users` WHERE id IN").
		WithArgs(int64(11), int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "username", "display_name", "email", "role"}).
			AddRow(10, "alice", "Alice", "alice@acme.com", string(jwt.RoleOrgAdmin)).
			AddRow(11, "bob", "", "bob@acme.com", string(jwt.RoleOrgUser)))

	items, err := svc.List(context.Background(), 7)
	if err != nil {
		t.Fatalf("List error: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("len=%d want 2", len(items))
	}
	if items[0].ID != 2 || items[0].UserName != "bob" || items[0].UserRole != string(jwt.RoleOrgUser) {
		t.Fatalf("unexpected item[0]: %+v", items[0])
	}
	if items[1].ID != 1 || items[1].UserName != "Alice" || items[1].UserRole != string(jwt.RoleOrgAdmin) {
		t.Fatalf("unexpected item[1]: %+v", items[1])
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock expectations: %v", err)
	}
}

func TestRevoke(t *testing.T) {
	gdb, mock, cleanup := newMockDB(t)
	defer cleanup()

	svc := NewService(gdb)

	// Not found
	mock.ExpectQuery("SELECT \\* FROM `portal_api_keys` WHERE id = \\? AND tenant_id = \\?").
		WithArgs(int64(99), int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	if err := svc.Revoke(context.Background(), 7, 99); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not found err=%v want ErrNotFound", err)
	}

	// Active -> revoked
	mock.ExpectQuery("SELECT \\* FROM `portal_api_keys` WHERE id = \\? AND tenant_id = \\?").
		WithArgs(int64(5), int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "status"}).AddRow(5, 7, 1))
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `portal_api_keys` SET").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	if err := svc.Revoke(context.Background(), 7, 5); err != nil {
		t.Fatalf("Revoke error: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock expectations: %v", err)
	}
}

func TestResolveAndTouchDebounce(t *testing.T) {
	gdb, mock, cleanup := newMockDB(t)
	defer cleanup()

	cur := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	svc := NewService(gdb)
	svc.syncTouch = true
	svc.now = func() time.Time { return cur }

	rawKey := KeyPrefix + "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"
	hash := HashKey(rawKey)
	future := cur.Add(24 * time.Hour)

	// First resolve triggers touch update
	mock.ExpectQuery("SELECT \\* FROM `portal_api_keys` WHERE key_hash = \\?").
		WithArgs(hash, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "user_id", "status", "expires_at"}).
			AddRow(5, 7, 10, 1, future))
	mock.ExpectQuery("SELECT `id`,`tenant_id`,`role`,`status` FROM `users` WHERE id = \\?").
		WithArgs(int64(10), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "role", "status"}).
			AddRow(10, 7, string(jwt.RoleOrgAdmin), 1))
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `portal_api_keys` SET").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	resolved, err := svc.Resolve(context.Background(), rawKey, "127.0.0.1")
	if err != nil {
		t.Fatalf("first Resolve error: %v", err)
	}
	if resolved.KeyID != 5 || resolved.UserID != 10 || resolved.TenantID != 7 || resolved.Role != jwt.RoleOrgAdmin {
		t.Fatalf("unexpected resolved: %+v", resolved)
	}

	// Second resolve within 60s should NOT execute UPDATE
	cur = cur.Add(30 * time.Second)
	mock.ExpectQuery("SELECT \\* FROM `portal_api_keys` WHERE key_hash = \\?").
		WithArgs(hash, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "user_id", "status", "expires_at"}).
			AddRow(5, 7, 10, 1, future))
	mock.ExpectQuery("SELECT `id`,`tenant_id`,`role`,`status` FROM `users` WHERE id = \\?").
		WithArgs(int64(10), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "role", "status"}).
			AddRow(10, 7, string(jwt.RoleOrgAdmin), 1))

	if _, err := svc.Resolve(context.Background(), rawKey, "127.0.0.1"); err != nil {
		t.Fatalf("second Resolve error: %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock expectations: %v", err)
	}
}

func TestResolveRejectionCases(t *testing.T) {
	gdb, mock, cleanup := newMockDB(t)
	defer cleanup()

	cur := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	svc := NewService(gdb)
	svc.syncTouch = true
	svc.now = func() time.Time { return cur }

	// Wrong prefix
	if _, err := svc.Resolve(context.Background(), "not_a_key", "127.0.0.1"); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("bad prefix err=%v want ErrInvalidKey", err)
	}

	rawKey := KeyPrefix + "testkey12345"
	hash := HashKey(rawKey)

	// Revoked
	mock.ExpectQuery("SELECT \\* FROM `portal_api_keys` WHERE key_hash = \\?").
		WithArgs(hash, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "user_id", "status"}).AddRow(5, 7, 10, 0))
	if _, err := svc.Resolve(context.Background(), rawKey, "127.0.0.1"); !errors.Is(err, ErrKeyRevoked) {
		t.Fatalf("revoked err=%v want ErrKeyRevoked", err)
	}

	// Expired
	past := cur.Add(-time.Minute)
	mock.ExpectQuery("SELECT \\* FROM `portal_api_keys` WHERE key_hash = \\?").
		WithArgs(hash, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "user_id", "status", "expires_at"}).AddRow(5, 7, 10, 1, past))
	if _, err := svc.Resolve(context.Background(), rawKey, "127.0.0.1"); !errors.Is(err, ErrKeyExpired) {
		t.Fatalf("expired err=%v want ErrKeyExpired", err)
	}

	// Disabled bound user
	mock.ExpectQuery("SELECT \\* FROM `portal_api_keys` WHERE key_hash = \\?").
		WithArgs(hash, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "user_id", "status"}).AddRow(5, 7, 10, 1))
	mock.ExpectQuery("SELECT `id`,`tenant_id`,`role`,`status` FROM `users` WHERE id = \\?").
		WithArgs(int64(10), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "role", "status"}).AddRow(10, 7, string(jwt.RoleOrgUser), 0))
	if _, err := svc.Resolve(context.Background(), rawKey, "127.0.0.1"); !errors.Is(err, ErrUserDisabled) {
		t.Fatalf("disabled user err=%v want ErrUserDisabled", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock expectations: %v", err)
	}
}
