package desktoplogin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/domain/user"
	appcrypto "github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// TestConfirmCandidateCleanupSurvivesCancelledRequest verifies that a definite
// commit failure cannot leave a secret or global lease behind merely because
// the HTTP request was cancelled while the transaction rolled back.
func TestConfirmCandidateCleanupSurvivesCancelledRequest(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN to run confirmation cleanup integration test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range []any{&EgressToken{}, &LoginSession{}, &platformaccount.Account{}, &Device{}, &user.User{}, &tenant.Organization{}} {
		_ = db.Migrator().DropTable(model)
	}
	if err := db.AutoMigrate(&tenant.Organization{}, &user.User{}, &Device{}, &platformaccount.Account{}, &LoginSession{}, &EgressToken{}); err != nil {
		t.Fatal(err)
	}
	cipher, err := appcrypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	serviceExpiresAt := now.Add(time.Hour)
	if err := db.Create(&tenant.Organization{ID: 7, Name: "confirmation-test", OrgType: "enterprise", Status: 1,
		ServiceExpiresAt: &serviceExpiresAt}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&user.User{ID: 8, TenantID: 7, Username: "confirmation-test", Email: "confirmation@example.test",
		PasswordHash: "not-used", Role: RoleOrgAdmin, Status: 1, SessionVersion: 0}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&Device{
		ID: "22222222-2222-4222-8222-222222222222", TenantID: 7, UserID: 8, Name: "test", OS: "test",
		PublicKey: make([]byte, 32), AccessTokenHash: strings.Repeat("a", 64), AccessExpiresAt: now.Add(time.Hour),
		RefreshTokenHash: strings.Repeat("b", 64), RefreshExpiresAt: now.Add(time.Hour), UserSessionVersion: 0,
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	session := &LoginSession{
		ID: "11111111-1111-4111-8111-111111111111", TenantID: 7, UserID: 8,
		DeviceID: "22222222-2222-4222-8222-222222222222", ClientRequestID: "33333333-3333-4333-8333-333333333333",
		Kind: KindMetric, PlatformCode: "doubao", Mode: ModeCreate, Status: StatusConfirmationRequired,
		ManifestJSON: json.RawMessage(`{}`), LockedEgress: "direct", ConfirmationSupported: true,
		CandidateDigest:     "candidate-digest-must-clear",
		PlatformSubjectHash: platformaccount.HashPlatformSubject("doubao", "subject-1"),
		ExpiresAt:           now.Add(10 * time.Minute), CreatedAt: now, UpdatedAt: now,
	}
	bundleJSON, err := json.Marshal(BundleV2{
		SchemaVersion: BundleSchemaVersion, Domain: "doubao.com", PrimaryOrigin: "https://www.doubao.com",
		Cookies:    []CookieV2{{Name: "sessionid", Value: "secret", Domain: ".doubao.com", Path: "/"}},
		CapturedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	session.CandidateCipher, err = cipher.EncryptWithAAD(bundleJSON, candidateAAD(session))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Create(session).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&EgressToken{
		TokenHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		SessionID: session.ID, TenantID: session.TenantID, UserID: session.UserID, DeviceID: session.DeviceID,
		ExpiresAt: session.ExpiresAt, CreatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}

	requestCtx, cancelRequest := context.WithCancel(context.Background())
	svc := NewService(db, cipher)
	_, err = svc.ConfirmCandidate(requestCtx, session.TenantID, session.UserID, session.DeviceID, session.ID,
		platformaccount.StatusHealthy, "manual confirmation", func(_ *gorm.DB, _ *LoginSession, _ int64) error {
			cancelRequest()
			return ErrPlatformSubject
		})
	if !errors.Is(err, ErrPlatformSubject) {
		t.Fatalf("confirm error=%v, want ErrPlatformSubject", err)
	}
	var stored LoginSession
	if err := db.First(&stored, "id = ?", session.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != StatusFailed || stored.CandidateCipher != "" || stored.CandidateDigest != "" || stored.PlatformSubjectHash != "" || stored.ValidationWorkerID != "" {
		t.Fatalf("cancelled request retained terminal candidate metadata: status=%q cipher=%q digest=%q subject=%q worker=%q",
			stored.Status, stored.CandidateCipher, stored.CandidateDigest, stored.PlatformSubjectHash, stored.ValidationWorkerID)
	}
	var tokens int64
	if err := db.Model(&EgressToken{}).Where("session_id = ?", session.ID).Count(&tokens).Error; err != nil {
		t.Fatal(err)
	}
	if tokens != 0 {
		t.Fatalf("terminal cleanup retained %d egress tokens", tokens)
	}
	var accounts int64
	if err := db.Model(&platformaccount.Account{}).Count(&accounts).Error; err != nil {
		t.Fatal(err)
	}
	if accounts != 0 {
		t.Fatalf("failed confirmation transaction committed %d accounts", accounts)
	}

	lookupSession := &LoginSession{
		ID: "44444444-4444-4444-8444-444444444444", TenantID: 7, UserID: 8,
		DeviceID: session.DeviceID, ClientRequestID: "55555555-5555-4555-8555-555555555555",
		Kind: KindMetric, PlatformCode: "doubao", Mode: ModeCreate, Status: StatusConfirmationRequired,
		ManifestJSON: json.RawMessage(`{}`), CandidateCipher: "must-remain", LockedEgress: "direct",
		ConfirmationSupported: true, ExpiresAt: now.Add(10 * time.Minute), CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(lookupSession).Error; err != nil {
		t.Fatal(err)
	}
	cancelledLookupCtx, cancelLookup := context.WithCancel(context.Background())
	cancelLookup()
	_, err = svc.ConfirmCandidate(cancelledLookupCtx, lookupSession.TenantID, lookupSession.UserID,
		lookupSession.DeviceID, lookupSession.ID, platformaccount.StatusHealthy, "manual confirmation", nil)
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrNotFound) {
		t.Fatalf("cancelled lookup error=%v, want context.Canceled without ErrNotFound", err)
	}
	stored = LoginSession{}
	if err := db.First(&stored, "id = ?", lookupSession.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != StatusConfirmationRequired || stored.CandidateCipher != "must-remain" {
		t.Fatalf("lookup DB error cleared retryable candidate: status=%q cipher=%q", stored.Status, stored.CandidateCipher)
	}

	createPending := func(id, mode string, targetAccountID int64) {
		t.Helper()
		pending := &LoginSession{
			ID: id, TenantID: 7, UserID: 8, DeviceID: session.DeviceID,
			ClientRequestID: strings.Replace(id, "6", "7", 1), Kind: KindMetric, PlatformCode: "doubao",
			Mode: mode, TargetAccountID: targetAccountID, Status: StatusConfirmationRequired,
			ManifestJSON: json.RawMessage(`{}`), CandidateCipher: "retained-candidate", CandidateDigest: "retained-digest",
			LockedEgress: "direct", ConfirmationSupported: true, ExpiresAt: now.Add(10 * time.Minute),
			CreatedAt: now, UpdatedAt: now,
		}
		if err := db.Create(pending).Error; err != nil {
			t.Fatal(err)
		}
	}
	assertAuthorizationRejected := func(id string) {
		t.Helper()
		_, confirmErr := svc.ConfirmCandidate(context.Background(), 7, 8, session.DeviceID, id,
			platformaccount.StatusHealthy, "manual confirmation", nil)
		if !errors.Is(confirmErr, ErrForbidden) {
			t.Fatalf("confirmation error=%v, want ErrForbidden", confirmErr)
		}
		var rejected LoginSession
		if err := db.First(&rejected, "id = ?", id).Error; err != nil {
			t.Fatal(err)
		}
		if rejected.Status != StatusFailed || rejected.CandidateCipher != "" || rejected.CandidateDigest != "" {
			t.Fatalf("authorization rejection retained candidate: status=%q cipher=%q digest=%q",
				rejected.Status, rejected.CandidateCipher, rejected.CandidateDigest)
		}
	}

	revokedAt := now
	if err := db.Model(&Device{}).Where("id = ?", session.DeviceID).Update("revoked_at", revokedAt).Error; err != nil {
		t.Fatal(err)
	}
	createPending("66666666-6666-4666-8666-666666666661", ModeCreate, 0)
	assertAuthorizationRejected("66666666-6666-4666-8666-666666666661")

	if err := db.Model(&Device{}).Where("id = ?", session.DeviceID).Update("revoked_at", nil).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&user.User{}).Where("id = ?", 8).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	createPending("66666666-6666-4666-8666-666666666662", ModeCreate, 0)
	assertAuthorizationRejected("66666666-6666-4666-8666-666666666662")

	if err := db.Model(&user.User{}).Where("id = ?", 8).Updates(map[string]any{"status": 1, "session_version": 1}).Error; err != nil {
		t.Fatal(err)
	}
	createPending("66666666-6666-4666-8666-666666666663", ModeCreate, 0)
	assertAuthorizationRejected("66666666-6666-4666-8666-666666666663")

	if err := db.Model(&Device{}).Where("id = ?", session.DeviceID).Update("user_session_version", 1).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&user.User{}).Where("id = ?", 8).Update("role", RoleOrgUser).Error; err != nil {
		t.Fatal(err)
	}
	peerAccount := &platformaccount.Account{TenantID: 7, PlatformCode: "doubao", AccountName: "peer",
		CookiesCipher: "not-read", Status: platformaccount.StatusHealthy, CreatedBy: 99, CredentialVersion: 1,
		CreatedAt: now, UpdatedAt: now}
	if err := db.Create(peerAccount).Error; err != nil {
		t.Fatal(err)
	}
	createPending("66666666-6666-4666-8666-666666666664", ModeRelogin, peerAccount.ID)
	assertAuthorizationRejected("66666666-6666-4666-8666-666666666664")

	if err := db.Model(&user.User{}).Where("id = ?", 8).Update("role", RoleOrgAdmin).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&tenant.Organization{}).Where("id = ?", 7).Update("service_expires_at", now.Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	createPending("66666666-6666-4666-8666-666666666665", ModeCreate, 0)
	assertAuthorizationRejected("66666666-6666-4666-8666-666666666665")
}
