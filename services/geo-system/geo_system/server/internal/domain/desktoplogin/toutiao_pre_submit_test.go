package desktoplogin

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func toutiaoPreSubmitMock(t *testing.T) (*Service, sqlmock.Sqlmock) {
	t.Helper()
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}),
		&gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	return &Service{db: db}, mock
}

func validToutiaoPreSubmitInput() ToutiaoPreSubmitInput {
	return ToutiaoPreSubmitInput{TenantID: 7, UserID: 8, Role: RoleOrgUser, DeviceID: "device-1",
		AccountID: 42, SessionID: "session-1", PlatformCode: "toutiao",
		SampleTitle: toutiaoSessionSampleTitle("session-1")}
}

func TestToutiaoSessionSampleTitleDoesNotExposeSessionID(t *testing.T) {
	title := toutiaoSessionSampleTitle("session-1")
	if title != "头条预填-84097828fc31a8c8d29210df" ||
		len([]rune(title)) > 30 || strings.Contains(title, "session-1") ||
		!validToutiaoSampleTitleShape(title) {
		t.Fatalf("invalid session-bound local sample title")
	}
}

func expectToutiaoIdentity(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("FROM `desktop_login_sessions`").
		WithArgs("session-1", int64(7), int64(8), "device-1", KindSelfMedia, "toutiao",
			ModeOpen, int64(42), StatusWaitingCredentials, sqlmock.AnyArg(), int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "user_id", "device_id",
			"kind", "platform_code", "mode", "target_account_id", "status", "expires_at",
			"expected_credential_version"}).
			AddRow("session-1", 7, 8, "device-1", KindSelfMedia, "toutiao", ModeOpen,
				42, StatusWaitingCredentials, time.Now().Add(time.Minute), 3))
	mock.ExpectQuery("FROM `platform_accounts`").
		WithArgs(int64(42), "toutiao", int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "created_by", "platform_code",
			"status", "credential_version", "platform_subject_hash", "is_public_pool"}).
			AddRow(42, 7, 8, "toutiao", "healthy", 3, strings.Repeat("a", 64), 0))
	mock.ExpectQuery("FROM `platform_accounts`").
		WithArgs("toutiao", strings.Repeat("a", 64)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
}

func expectToutiaoNoOccupancy(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("FROM `publish_records`").
		WithArgs(int64(42), "running").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery("FROM `selfmedia_login_sessions`").
		WithArgs(int64(42), "waiting", "manual_browse", "manual_saving").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery("FROM `desktop_login_sessions`").
		WithArgs(int64(42), "session-1", StatusWaitingCredentials,
			StatusUploaded, StatusValidating, StatusConfirmationRequired).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
}

func expectToutiaoNoSubmittedTitle(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("FROM `publish_records`.*JSON_EXTRACT").
		WithArgs(int64(42), "toutiao", toutiaoSessionSampleTitle("session-1"), toutiaoInternalSampleTitle).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
}

func TestToutiaoPreSubmitPreflightBlocksNonterminalSessionWithoutExpiryFilter(t *testing.T) {
	svc, mock := toutiaoPreSubmitMock(t)
	expectToutiaoIdentity(mock)
	mock.ExpectQuery("FROM `publish_records`").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery("FROM `selfmedia_login_sessions`").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	// The argument list must not contain expires_at: a stale active row still
	// owns the account lease until its status is explicitly finalized.
	mock.ExpectQuery("FROM `desktop_login_sessions`").
		WithArgs(int64(42), "session-1", StatusWaitingCredentials,
			StatusUploaded, StatusValidating, StatusConfirmationRequired).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	got := svc.ToutiaoPreSubmitPreflight(context.Background(), validToutiaoPreSubmitInput())
	if got.Status != "blocked" || got.Reason != "account_busy" || got.ActiveSessions != 1 {
		t.Fatalf("nonterminal session was admitted: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestToutiaoPreSubmitPreflightRequiresExactScope(t *testing.T) {
	svc, mock := toutiaoPreSubmitMock(t)
	in := validToutiaoPreSubmitInput()
	in.SampleTitle = "different"
	got := svc.ToutiaoPreSubmitPreflight(context.Background(), in)
	if got.Status != "unverified" || got.Reason != "invalid_scope" {
		t.Fatalf("invalid fixture scope: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestToutiaoPreSubmitPreflightRejectsOtherSessionTitle(t *testing.T) {
	svc, mock := toutiaoPreSubmitMock(t)
	mock.ExpectQuery("FROM `desktop_login_sessions`").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("session-1"))
	in := validToutiaoPreSubmitInput()
	in.SampleTitle = toutiaoSessionSampleTitle("other-session")
	got := svc.ToutiaoPreSubmitPreflight(context.Background(), in)
	if got.Status != "unverified" || got.Reason != "invalid_scope" {
		t.Fatalf("other session title was admitted: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestToutiaoPreSubmitPreflightRejectsUnboundHealthyAccount(t *testing.T) {
	svc, mock := toutiaoPreSubmitMock(t)
	mock.ExpectQuery("FROM `desktop_login_sessions`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "user_id", "device_id",
			"kind", "platform_code", "mode", "target_account_id", "status", "expires_at",
			"expected_credential_version"}).
			AddRow("session-1", 7, 8, "device-1", KindSelfMedia, "toutiao", ModeOpen,
				42, StatusWaitingCredentials, time.Now().Add(time.Minute), 3))
	mock.ExpectQuery("FROM `platform_accounts`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "created_by", "platform_code",
			"status", "credential_version", "platform_subject_hash", "is_public_pool"}).
			AddRow(42, 7, 8, "toutiao", "healthy", 3, "", 0))
	got := svc.ToutiaoPreSubmitPreflight(context.Background(), validToutiaoPreSubmitInput())
	if got.Status != "unverified" || got.Reason != "account_unverified" {
		t.Fatalf("unbound healthy account was admitted: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestToutiaoPreSubmitPreflightRejectsUnknownAccountHealth(t *testing.T) {
	svc, mock := toutiaoPreSubmitMock(t)
	mock.ExpectQuery("FROM `desktop_login_sessions`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "expected_credential_version"}).
			AddRow("session-1", 3))
	mock.ExpectQuery("FROM `platform_accounts`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "created_by", "platform_code",
			"status", "credential_version", "platform_subject_hash", "is_public_pool"}).
			AddRow(42, 7, 8, "toutiao", "unknown", 3, strings.Repeat("a", 64), 0))
	got := svc.ToutiaoPreSubmitPreflight(context.Background(), validToutiaoPreSubmitInput())
	if got.Status != "unverified" || got.Reason != "account_unverified" {
		t.Fatalf("unknown account health was admitted: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestToutiaoPreSubmitPreflightRejectsCredentialChange(t *testing.T) {
	svc, mock := toutiaoPreSubmitMock(t)
	mock.ExpectQuery("FROM `desktop_login_sessions`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "expected_credential_version"}).
			AddRow("session-1", 3))
	mock.ExpectQuery("FROM `platform_accounts`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "created_by", "platform_code",
			"status", "credential_version", "platform_subject_hash", "is_public_pool"}).
			AddRow(42, 7, 8, "toutiao", "healthy", 4, strings.Repeat("a", 64), 0))
	got := svc.ToutiaoPreSubmitPreflight(context.Background(), validToutiaoPreSubmitInput())
	if got.Status != "unverified" || got.Reason != "account_unverified" {
		t.Fatalf("changed credential was admitted: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestToutiaoPreSubmitPreflightRechecksCurrentAccountPermission(t *testing.T) {
	for _, tc := range []struct {
		name     string
		role     string
		tenantID int64
		ownerID  int64
		pool     int
	}{
		{name: "private account owner changed", role: RoleOrgUser, tenantID: 7, ownerID: 9},
		{name: "private account moved to another tenant", role: RoleOrgUser, tenantID: 9, ownerID: 8},
		{name: "invalid tenant owned public pool", role: RoleOrgUser, tenantID: 7, ownerID: 8, pool: 1},
		{name: "role no longer permitted", role: "viewer", tenantID: 7, ownerID: 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, mock := toutiaoPreSubmitMock(t)
			mock.ExpectQuery("FROM `desktop_login_sessions`").
				WillReturnRows(sqlmock.NewRows([]string{"id", "expected_credential_version"}).
					AddRow("session-1", 3))
			mock.ExpectQuery("FROM `platform_accounts`").
				WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "created_by", "platform_code",
					"status", "credential_version", "platform_subject_hash", "is_public_pool"}).
					AddRow(42, tc.tenantID, tc.ownerID, "toutiao", "healthy", 3, strings.Repeat("a", 64), tc.pool))
			in := validToutiaoPreSubmitInput()
			in.Role = tc.role
			got := svc.ToutiaoPreSubmitPreflight(context.Background(), in)
			if got.Status != "unverified" || got.Reason != "account_unverified" ||
				got.SameTitleRecords != 0 || got.ActiveSessions != 0 {
				t.Fatalf("changed account permission was admitted: %+v", got)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestToutiaoPreSubmitPreflightAllowsEligiblePublicPool(t *testing.T) {
	svc, mock := toutiaoPreSubmitMock(t)
	mock.ExpectQuery("FROM `desktop_login_sessions`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "expected_credential_version"}).
			AddRow("session-1", 3))
	mock.ExpectQuery("FROM `platform_accounts`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "created_by", "platform_code",
			"status", "credential_version", "platform_subject_hash", "is_public_pool"}).
			AddRow(42, 0, 0, "toutiao", "healthy", 3, strings.Repeat("a", 64), 1))
	mock.ExpectQuery("FROM `platform_accounts`").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	expectToutiaoNoOccupancy(mock)
	expectToutiaoNoSubmittedTitle(mock)
	for _, table := range []string{"publish_records AS r", "selfmedia_acceptance_attempts AS x", "desktop_publish_dry_runs AS d"} {
		mock.ExpectQuery("FROM " + table).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	}
	got := svc.ToutiaoPreSubmitPreflight(context.Background(), validToutiaoPreSubmitInput())
	if got.Status != "clear" || got.Reason != "clear" {
		t.Fatalf("eligible public account was blocked: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestToutiaoPreSubmitPreflightFailClosedOnSameTitleHistory(t *testing.T) {
	svc, mock := toutiaoPreSubmitMock(t)
	expectToutiaoIdentity(mock)
	expectToutiaoNoOccupancy(mock)
	expectToutiaoNoSubmittedTitle(mock)
	mock.ExpectQuery("FROM publish_records AS r").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	got := svc.ToutiaoPreSubmitPreflight(context.Background(), validToutiaoPreSubmitInput())
	if got.Status != "blocked" || got.Reason != "same_title_found" || got.SameTitleRecords != 1 {
		t.Fatalf("historical record was admitted: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestToutiaoPreSubmitPreflightBlocksRenamedArticleBySubmittedTitle(t *testing.T) {
	svc, mock := toutiaoPreSubmitMock(t)
	expectToutiaoIdentity(mock)
	expectToutiaoNoOccupancy(mock)
	mock.ExpectQuery("FROM `publish_records`.*JSON_EXTRACT").
		WithArgs(int64(42), "toutiao", toutiaoSessionSampleTitle("session-1"), toutiaoInternalSampleTitle).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	got := svc.ToutiaoPreSubmitPreflight(context.Background(), validToutiaoPreSubmitInput())
	if got.Status != "blocked" || got.Reason != "same_title_found" || got.SameTitleRecords != 1 {
		t.Fatalf("submitted title snapshot was ignored: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestToutiaoPreSubmitPreflightAllowsOnlyClearReadOnlyResult(t *testing.T) {
	svc, mock := toutiaoPreSubmitMock(t)
	expectToutiaoIdentity(mock)
	expectToutiaoNoOccupancy(mock)
	expectToutiaoNoSubmittedTitle(mock)
	for _, table := range []string{"publish_records AS r", "selfmedia_acceptance_attempts AS x", "desktop_publish_dry_runs AS d"} {
		mock.ExpectQuery("FROM "+table).
			WithArgs(int64(42), toutiaoSessionSampleTitle("session-1"), toutiaoInternalSampleTitle).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	}
	got := svc.ToutiaoPreSubmitPreflight(context.Background(), validToutiaoPreSubmitInput())
	if got.Status != "clear" || got.Reason != "clear" || got.SameTitleRecords != 0 || got.ActiveSessions != 0 {
		t.Fatalf("clean fixture did not pass: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestToutiaoPreSubmitPreflightQueryFailureStaysUnverified(t *testing.T) {
	svc, mock := toutiaoPreSubmitMock(t)
	expectToutiaoIdentity(mock)
	expectToutiaoNoOccupancy(mock)
	expectToutiaoNoSubmittedTitle(mock)
	mock.ExpectQuery("FROM publish_records AS r").WillReturnError(errors.New("database failed"))
	got := svc.ToutiaoPreSubmitPreflight(context.Background(), validToutiaoPreSubmitInput())
	if got.Status != "unverified" || got.Reason != "query_unavailable" {
		t.Fatalf("query error must not admit: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestToutiaoPreSubmitCountsBounded(t *testing.T) {
	got := toutiaoPreSubmitResult("blocked", "same_title_found", 1000, 2000)
	if got.SameTitleRecords != 99 || got.ActiveSessions != 99 {
		t.Fatalf("unbounded response: %+v", got)
	}
}

func TestToutiaoPreSubmitPreflightRejectsAccountOccupancy(t *testing.T) {
	svc, mock := toutiaoPreSubmitMock(t)
	expectToutiaoIdentity(mock)
	mock.ExpectQuery("FROM `publish_records`").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	got := svc.ToutiaoPreSubmitPreflight(context.Background(), validToutiaoPreSubmitInput())
	if got.Status != "blocked" || got.Reason != "account_busy" || got.ActiveSessions != 2 {
		t.Fatalf("occupied account was admitted: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestToutiaoPreSubmitPreflightRejectsAcceptanceHistory(t *testing.T) {
	svc, mock := toutiaoPreSubmitMock(t)
	expectToutiaoIdentity(mock)
	expectToutiaoNoOccupancy(mock)
	expectToutiaoNoSubmittedTitle(mock)
	mock.ExpectQuery("FROM publish_records AS r").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery("FROM selfmedia_acceptance_attempts AS x").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	got := svc.ToutiaoPreSubmitPreflight(context.Background(), validToutiaoPreSubmitInput())
	if got.Status != "blocked" || got.Reason != "same_title_found" || got.SameTitleRecords != 1 {
		t.Fatalf("acceptance history was admitted: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestToutiaoPreSubmitPreflightDoesNotTreatUnlinkedArticleAsAccountDuplicate(t *testing.T) {
	svc, mock := toutiaoPreSubmitMock(t)
	expectToutiaoIdentity(mock)
	expectToutiaoNoOccupancy(mock)
	expectToutiaoNoSubmittedTitle(mock)
	for _, table := range []string{"publish_records AS r", "selfmedia_acceptance_attempts AS x", "desktop_publish_dry_runs AS d"} {
		mock.ExpectQuery("FROM " + table).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	}
	got := svc.ToutiaoPreSubmitPreflight(context.Background(), validToutiaoPreSubmitInput())
	if got.Status != "clear" || got.Reason != "clear" {
		t.Fatalf("unlinked article blocked account-specific prefill: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestToutiaoPreSubmitPreflightRequiresLiveOpenSession(t *testing.T) {
	svc, mock := toutiaoPreSubmitMock(t)
	mock.ExpectQuery("FROM `desktop_login_sessions`").
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	got := svc.ToutiaoPreSubmitPreflight(context.Background(), validToutiaoPreSubmitInput())
	if got.Status != "unverified" || got.Reason != "session_unverified" {
		t.Fatalf("missing open session was admitted: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestToutiaoPreSubmitPreflightRejectsSubjectAlias(t *testing.T) {
	svc, mock := toutiaoPreSubmitMock(t)
	mock.ExpectQuery("FROM `desktop_login_sessions`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "expected_credential_version"}).
			AddRow("session-1", 3))
	mock.ExpectQuery("FROM `platform_accounts`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "created_by", "platform_code",
			"status", "credential_version", "platform_subject_hash", "is_public_pool"}).
			AddRow(42, 7, 8, "toutiao", "healthy", 3, strings.Repeat("a", 64), 0))
	mock.ExpectQuery("FROM `platform_accounts`").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	got := svc.ToutiaoPreSubmitPreflight(context.Background(), validToutiaoPreSubmitInput())
	if got.Status != "unverified" || got.Reason != "subject_ambiguous" {
		t.Fatalf("cross-account alias was admitted: %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
