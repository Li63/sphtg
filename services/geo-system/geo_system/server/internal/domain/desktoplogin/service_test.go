package desktoplogin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	appcrypto "github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"gorm.io/gorm"
)

func TestEgressTicketScopeRejectsReplayAndCrossScope(t *testing.T) {
	now := time.Now().UTC()
	ticket := &EgressToken{SessionID: "session", TenantID: 7, UserID: 8, DeviceID: "device", ExpiresAt: now.Add(time.Minute)}
	session := &LoginSession{ID: "session", TenantID: 7, UserID: 8, DeviceID: "device", Status: StatusWaitingCredentials,
		LockedEgress: "direct", ExpiresAt: now.Add(time.Minute)}
	device := &Device{ID: "device", TenantID: 7, UserID: 8, RefreshExpiresAt: now.Add(time.Hour)}
	if !egressTicketScopeValid(ticket, session, device, now) {
		t.Fatal("valid direct ticket scope rejected")
	}
	used := now
	ticket.UsedAt = &used
	if egressTicketScopeValid(ticket, session, device, now) {
		t.Fatal("consumed ticket accepted for replay")
	}
	ticket.UsedAt = nil
	session.UserID++
	if egressTicketScopeValid(ticket, session, device, now) {
		t.Fatal("cross-user ticket accepted")
	}
	session.UserID = ticket.UserID
	session.LockedEgress, session.LockedProxyID = "proxy", 0
	if egressTicketScopeValid(ticket, session, device, now) {
		t.Fatal("proxy session without a locked proxy accepted")
	}
}

func TestValidEgressRouteAllowsServerDirectTunnel(t *testing.T) {
	if !validEgressRoute("direct", 0) || !validEgressRoute("proxy", 13) {
		t.Fatal("valid direct/proxy tunnel route rejected")
	}
	for _, item := range []struct {
		mode string
		id   int64
	}{{"direct", 13}, {"proxy", 0}, {"unknown", 0}} {
		if validEgressRoute(item.mode, item.id) {
			t.Fatalf("invalid route accepted: %+v", item)
		}
	}
}

func TestIssueEgressTokenDisabledAfterLocalCutover(t *testing.T) {
	svc := &Service{}
	response, err := svc.IssueEgressToken(context.Background(), 1, 2, "device", "session")
	if response != nil || !errors.Is(err, ErrEgressDisabled) {
		t.Fatalf("response=%+v error=%v, want disabled", response, err)
	}
}

func TestLocalNetworkRouteNeverRequiresTunnel(t *testing.T) {
	route := networkRouteForSession(&LoginSession{LockedEgress: EgressLocal})
	if route.Mode != EgressLocal || route.RequiresTunnel || route.AllowLocalFallback {
		t.Fatalf("unexpected local route: %+v", route)
	}
}

func TestValidateLocalEvidenceBindsBundleRuleAndFreshness(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	session := &LoginSession{
		LockedEgress: EgressLocal, ValidationSource: EgressLocal,
		CreatedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Minute),
	}
	manifest := PlatformManifest{RuleVersion: "rule-7"}
	bundle := &BundleV2{RuleVersion: manifest.RuleVersion}
	canonical := []byte(`{"schema_version":2,"rule_version":"rule-7"}`)
	sum := sha256.Sum256(canonical)
	valid := LocalValidation{
		LoggedIn: true, CheckedAt: now.Add(-time.Second), BundleSHA256: hex.EncodeToString(sum[:]),
		RuleVersion: manifest.RuleVersion,
	}
	if _, err := validateLocalEvidence(session, manifest, bundle, canonical, valid, now); err != nil {
		t.Fatalf("valid local evidence rejected: %v", err)
	}
	for name, mutate := range map[string]func(*LoginSession, *LocalValidation){
		"forged digest": func(_ *LoginSession, proof *LocalValidation) { proof.BundleSHA256 = strings.Repeat("0", 64) },
		"expired":       func(_ *LoginSession, proof *LocalValidation) { proof.CheckedAt = now.Add(-3 * time.Minute) },
		"wrong rule":    func(_ *LoginSession, proof *LocalValidation) { proof.RuleVersion = "rule-6" },
		"not logged in": func(_ *LoginSession, proof *LocalValidation) { proof.LoggedIn = false },
		"server route":  func(target *LoginSession, _ *LocalValidation) { target.LockedEgress = EgressDirect },
	} {
		t.Run(name, func(t *testing.T) {
			candidateSession := *session
			candidateProof := valid
			mutate(&candidateSession, &candidateProof)
			if _, err := validateLocalEvidence(&candidateSession, manifest, bundle, canonical, candidateProof, now); !errors.Is(err, ErrLocalValidation) {
				t.Fatalf("invalid evidence accepted or wrong error: %v", err)
			}
		})
	}
}

func TestLocalCheckOutcomeOnlyConclusiveResultsChangeAccountStatus(t *testing.T) {
	tests := []struct {
		outcome    string
		wantStatus string
		wantErr    bool
	}{
		{outcome: platformaccount.StatusHealthy, wantStatus: platformaccount.StatusHealthy},
		{outcome: platformaccount.StatusExpired, wantStatus: platformaccount.StatusExpired},
		{outcome: "inconclusive", wantStatus: ""},
		{outcome: "unknown", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.outcome, func(t *testing.T) {
			status, note, err := localCheckOutcome(tt.outcome)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error=%v, wantErr=%v", err, tt.wantErr)
			}
			if status != tt.wantStatus {
				t.Fatalf("status=%q, want %q", status, tt.wantStatus)
			}
			if !tt.wantErr && strings.TrimSpace(note) == "" {
				t.Fatal("accepted outcome must retain an audit note")
			}
		})
	}
}

func TestOpenAndReloginSessionTTLIsFifteenMinutes(t *testing.T) {
	if DefaultSessionTTL != 15*time.Minute || DefaultOpenTTL != DefaultSessionTTL {
		t.Fatalf("session TTLs: default=%s open=%s", DefaultSessionTTL, DefaultOpenTTL)
	}
}

func TestCanReloginAccount(t *testing.T) {
	tests := []struct {
		name   string
		role   string
		actorT int64
		actorU int64
		accT   int64
		owner  int64
		public bool
		want   bool
	}{
		{"admin same tenant", RoleOrgAdmin, 1, 10, 1, 20, false, true},
		{"member own", RoleOrgUser, 1, 10, 1, 10, false, true},
		{"member peer", RoleOrgUser, 1, 10, 1, 20, false, false},
		{"admin cross tenant", RoleOrgAdmin, 1, 10, 2, 10, false, false},
		{"public pool", RoleOrgAdmin, 1, 10, 1, 10, true, false},
		{"legacy owner zero", RoleOrgUser, 1, 10, 1, 0, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CanReloginAccount(tt.role, tt.actorT, tt.actorU, tt.accT, tt.owner, tt.public); got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCanOpenAccountAllowsPublicPoolForEnterpriseMembers(t *testing.T) {
	for _, role := range []string{RoleOrgAdmin, RoleOrgUser} {
		if !CanOpenAccount(role, 7, 11, 0, 0, true) {
			t.Fatalf("%s should open a public-pool account", role)
		}
	}
	if CanOpenAccount("super_admin", 7, 11, 0, 0, true) || CanOpenAccount(RoleOrgUser, 0, 11, 0, 0, true) {
		t.Fatal("non-enterprise actor opened a public-pool account")
	}
	if CanOpenAccount(RoleOrgUser, 7, 11, 8, 11, false) {
		t.Fatal("cross-tenant private account became openable")
	}
}

func TestCanRegisterDeviceAllowsEnterpriseMembersOnly(t *testing.T) {
	for _, role := range []string{RoleOrgAdmin, RoleOrgUser} {
		if !CanRegisterDevice(role) {
			t.Fatalf("%s should be allowed to register or replace the desktop device", role)
		}
	}
	for _, role := range []string{"", "super_admin", "agent_admin", "agent_user"} {
		if CanRegisterDevice(role) {
			t.Fatalf("non-enterprise role %q registered a desktop device", role)
		}
	}
}

func TestDesktopAccountManagementPermissions(t *testing.T) {
	if !CanManageAccount(RoleOrgUser, 1, 10, 1, false) {
		t.Fatal("enterprise member should manage same-tenant private account metadata")
	}
	if CanManageAccount(RoleOrgUser, 1, 10, 2, false) || CanManageAccount(RoleOrgUser, 1, 10, 1, true) {
		t.Fatal("cross-tenant or public-pool account became manageable")
	}
	if CanDeleteAccount(RoleOrgUser, 1, 10, 1, false) || !CanDeleteAccount(RoleOrgAdmin, 1, 10, 1, false) {
		t.Fatal("delete permission must be admin-only")
	}
}

func TestCandidateCipherBindsSessionAAD(t *testing.T) {
	cipher, err := appcrypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	session := &LoginSession{
		ID: "11111111-1111-4111-8111-111111111111", DeviceID: "device-1",
		TenantID: 1, UserID: 2, Kind: KindMetric, PlatformCode: "deepseek",
		TargetAccountID: 3, ExpectedCredentialVersion: 4,
		PlatformSubjectHash: platformaccount.HashPlatformSubject("deepseek", "subject-1"),
	}
	canonical, err := json.Marshal(BundleV2{SchemaVersion: 2, Domain: "deepseek.com", PrimaryOrigin: "https://deepseek.com", Cookies: []CookieV2{{Name: "session", Value: "secret", Domain: "deepseek.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	session.CandidateCipher, err = cipher.EncryptWithAAD(canonical, candidateAAD(session))
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{cipher: cipher}
	plain, bundle, err := svc.decryptCandidate(session)
	if err != nil || string(plain) != string(canonical) || bundle.SchemaVersion != 2 {
		t.Fatalf("decrypt candidate: bundle=%+v err=%v", bundle, err)
	}
	session.DeviceID = "device-2"
	if _, _, err := svc.decryptCandidate(session); !errors.Is(err, ErrCandidateInvalid) {
		t.Fatalf("candidate AAD mismatch error=%v, want ErrCandidateInvalid", err)
	}
	session.DeviceID = "device-1"
	session.PlatformSubjectHash = platformaccount.HashPlatformSubject("deepseek", "subject-2")
	if _, _, err := svc.decryptCandidate(session); !errors.Is(err, ErrCandidateInvalid) {
		t.Fatalf("candidate subject mismatch error=%v, want ErrCandidateInvalid", err)
	}
}

func TestTerminalConfirmationErrorClassification(t *testing.T) {
	for _, err := range []error{
		ErrCredentialConflict,
		fmt.Errorf("wrapped: %w", ErrPlatformSubject),
		ErrCandidateInvalid,
		ErrInvalidTransition,
		ErrForbidden,
		ErrNotFound,
		ErrAccountManaged,
		gorm.ErrRecordNotFound,
	} {
		if !IsTerminalCandidateCommitError(err) {
			t.Fatalf("definite error %v must clear the retained candidate", err)
		}
	}
	for _, err := range []error{ErrAccountBusy, errors.New("deadlock found"), errors.New("lock wait timeout"), context.DeadlineExceeded} {
		if IsTerminalCandidateCommitError(err) {
			t.Fatalf("retryable infrastructure error %v cleared the retained candidate", err)
		}
	}
}

func TestCredentialAccountLookupErrorPreservesInfrastructureFailure(t *testing.T) {
	if err := credentialAccountLookupError(gorm.ErrRecordNotFound); !errors.Is(err, ErrForbidden) {
		t.Fatalf("record-not-found error=%v, want ErrForbidden", err)
	}
	deadlock := errors.New("deadlock found")
	if err := credentialAccountLookupError(deadlock); !errors.Is(err, deadlock) || errors.Is(err, ErrForbidden) {
		t.Fatalf("infrastructure error was hidden: %v", err)
	}
}

func TestConfirmationSessionLookupErrorPreservesDatabaseFailure(t *testing.T) {
	if err := confirmationSessionLookupError(gorm.ErrRecordNotFound); !errors.Is(err, ErrNotFound) {
		t.Fatalf("record-not-found error=%v, want ErrNotFound", err)
	}
	dbErr := errors.New("database connection reset")
	if err := confirmationSessionLookupError(dbErr); !errors.Is(err, dbErr) || errors.Is(err, ErrNotFound) {
		t.Fatalf("database error was hidden as not-found: %v", err)
	}
}

func TestConfirmationActorCurrentRejectsMutableAuthorizationChanges(t *testing.T) {
	now := time.Now().UTC()
	session := &LoginSession{ID: "session", TenantID: 7, UserID: 8, DeviceID: "device"}
	device := &Device{ID: "device", TenantID: 7, UserID: 8, UserSessionVersion: 3,
		AccessExpiresAt: now.Add(time.Minute)}
	current := &confirmationUser{ID: 8, TenantID: 7, Role: RoleOrgAdmin, Status: 1, SessionVersion: 3}
	organization := &confirmationOrganization{ID: 7, OrgType: "enterprise", Status: 1,
		ServiceExpiresAt: timePointer(now.Add(time.Minute))}
	if !confirmationActorCurrent(device, current, organization, session, now) {
		t.Fatal("current enterprise actor rejected")
	}

	revoked := now
	device.RevokedAt = &revoked
	if confirmationActorCurrent(device, current, organization, session, now) {
		t.Fatal("revoked device accepted")
	}
	device.RevokedAt = nil
	current.Status = 0
	if confirmationActorCurrent(device, current, organization, session, now) {
		t.Fatal("disabled user accepted")
	}
	current.Status = 1
	current.SessionVersion++
	if confirmationActorCurrent(device, current, organization, session, now) {
		t.Fatal("stale device session version accepted")
	}
	current.SessionVersion = device.UserSessionVersion
	current.Role = "agent_user"
	if confirmationActorCurrent(device, current, organization, session, now) {
		t.Fatal("non-enterprise role accepted")
	}
	current.Role = RoleOrgUser
	organization.ServiceExpiresAt = timePointer(now.Add(-time.Second))
	if confirmationActorCurrent(device, current, organization, session, now) {
		t.Fatal("expired enterprise accepted")
	}
}

func timePointer(value time.Time) *time.Time { return &value }

func TestTerminalCandidateCleanupContextIgnoresRequestCancellationWithBound(t *testing.T) {
	requestCtx, cancelRequest := context.WithCancel(context.Background())
	cancelRequest()
	cleanupCtx, cancelCleanup := terminalCandidateCleanupContext(requestCtx)
	defer cancelCleanup()
	select {
	case <-cleanupCtx.Done():
		t.Fatalf("cleanup inherited request cancellation: %v", cleanupCtx.Err())
	default:
	}
	deadline, ok := cleanupCtx.Deadline()
	if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > terminalCandidateCleanupTimeout {
		t.Fatalf("cleanup deadline=%v ok=%v", deadline, ok)
	}
}

func TestValidateSessionInputFrozenContract(t *testing.T) {
	input := CreateSessionInput{
		TenantID: 1, UserID: 2, DeviceID: "device",
		Request: CreateSessionRequest{
			ClientRequestID: "11111111-1111-4111-8111-111111111111",
			Kind:            KindSelfMedia, PlatformCode: "toutiao", Mode: ModeCreate,
		},
		Manifest:     PlatformManifest{Kind: KindSelfMedia, PlatformCode: "toutiao", Compatibility: "portable_verified", AllowedOrigins: []string{"https://mp.toutiao.com"}, BundleSchemaVersion: 2},
		LockedEgress: "direct",
	}
	if err := validateSessionInput(input); err != nil {
		t.Fatalf("valid contract rejected: %v", err)
	}
	input.Request.TargetAccountID = 9
	if err := validateSessionInput(input); !errors.Is(err, ErrInvalidDeviceInput) {
		t.Fatalf("create target error=%v", err)
	}
	input.Request.Mode = ModeOpen
	if err := validateSessionInput(input); err != nil {
		t.Fatalf("open session contract rejected: %v", err)
	}
	if !isCredentialUpdateMode(ModeOpen) || !isCredentialUpdateMode(ModeRelogin) || isCredentialUpdateMode(ModeCreate) {
		t.Fatal("credential update mode classification is incorrect")
	}
}

func TestValidateTunnelTargetEnforcesManifestBoundary(t *testing.T) {
	manifest, err := json.Marshal(PlatformManifest{AllowedOrigins: []string{
		"https://qq.com", "https://graph.qq.com", "http://legacy.example.com",
	}})
	if err != nil {
		t.Fatal(err)
	}
	session := &LoginSession{ManifestJSON: manifest}
	for _, target := range []string{"om.qq.com:443", "graph.qq.com:443", "legacy.example.com:80"} {
		if _, _, err := ValidateTunnelTarget(session, target); err != nil {
			t.Fatalf("allowed target %q rejected: %v", target, err)
		}
	}
	for _, target := range []string{
		"om.qq.com:80", "legacy.example.com:443", "evilqq.com:443",
		"127.0.0.1:443", "169.254.169.254:80", "om.qq.com:22", "om.qq.com",
	} {
		if _, _, err := ValidateTunnelTarget(session, target); !errors.Is(err, ErrForbidden) {
			t.Fatalf("unsafe target %q error=%v, want ErrForbidden", target, err)
		}
	}
}

func TestNormalizeStoredBundleUpgradesLegacyBundle(t *testing.T) {
	stored := &platform.CookieBundle{Domain: "example.com", Cookies: []platform.Cookie{{
		Name: "sid", Value: "secret", Domain: ".example.com", HttpOnly: true, Secure: true,
	}}, LocalStorage: map[string]string{"token": "value"}}
	got, err := normalizeStoredBundle(stored, PlatformManifest{
		LoginURL: "https://login.example.com/sign-in", HomeURL: "https://app.example.com/home",
		AllowedOrigins: []string{"https://login.example.com", "https://app.example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.SchemaVersion != BundleSchemaVersion || got.PrimaryOrigin != "https://app.example.com" || len(got.Origins) != 1 {
		t.Fatalf("legacy bundle was not normalized: %+v", got)
	}
}

func TestNormalizeStoredBundleDropsLegacyThirdPartyCookies(t *testing.T) {
	stored := &platform.CookieBundle{
		Domain: "https://mp.sohu.com/",
		Cookies: []platform.Cookie{
			{Name: "parent", Value: "secret", Domain: ".sohu.com", Path: "/"},
			{Name: "platform", Value: "secret", Domain: "mp.sohu.com", Path: "/"},
			{Name: "analytics", Value: "irrelevant", Domain: "track.sohu.com", Path: "/"},
		},
	}
	got, err := normalizeStoredBundle(stored, PlatformManifest{
		LoginURL:       "https://mp.sohu.com/mpfe/v4/contentManagement/first/page",
		HomeURL:        "https://mp.sohu.com/mpfe/v4/contentManagement/first/page",
		AllowedOrigins: []string{"https://mp.sohu.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Domain != "https://mp.sohu.com/" || got.PrimaryOrigin != "https://mp.sohu.com" {
		t.Fatalf("legacy Sohu bundle identity changed unexpectedly: %+v", got)
	}
	if len(got.Cookies) != 2 {
		t.Fatalf("normalized cookies=%d, want 2", len(got.Cookies))
	}
	for _, cookie := range got.Cookies {
		if cookie.Domain == "track.sohu.com" {
			t.Fatal("third-party analytics cookie survived legacy normalization")
		}
	}
}

func TestNormalizeStoredBundleDropsUnreplayableLegacyCookies(t *testing.T) {
	for _, tc := range []struct {
		name   string
		origin string
	}{
		{name: "baijiahao", origin: "https://baijiahao.baidu.com"},
		{name: "wenxin", origin: "https://yiyan.baidu.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stored := &platform.CookieBundle{
				Domain: tc.origin + "/home",
				Cookies: []platform.Cookie{
					{Name: "", Value: "legacy", Path: "/"},
					{Name: "bad\nname", Value: "legacy", Path: "/"},
					{Name: "bad-value", Value: "legacy\x00value", Path: "/"},
					{Name: "session", Value: "valid", Path: "/"},
				},
			}
			got, err := normalizeStoredBundle(stored, PlatformManifest{
				HomeURL: tc.origin + "/home", AllowedOrigins: []string{tc.origin},
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Cookies) != 1 || got.Cookies[0].Name != "session" {
				t.Fatalf("replayable cookies=%v, want only session", len(got.Cookies))
			}
		})
	}
}

func TestNormalizeStoredBundleDropsLegacyThirdPartyStorage(t *testing.T) {
	stored := &platform.CookieBundle{
		Domain:        "mp.csdn.net",
		PrimaryOrigin: "https://mp.csdn.net",
		Cookies:       []platform.Cookie{{Name: "UserToken", Value: "secret", Domain: ".csdn.net", Path: "/"}},
		Origins: []platform.StorageOrigin{
			{Origin: "https://mp.csdn.net", LocalStorage: map[string]string{"editor": "state"}},
			{Origin: "https://tracker.example.net", LocalStorage: map[string]string{"tracking": "irrelevant"}},
		},
	}
	got, err := normalizeStoredBundle(stored, PlatformManifest{
		LoginURL: "https://passport.csdn.net/login", HomeURL: "https://mp.csdn.net/",
		AllowedOrigins: []string{"https://passport.csdn.net", "https://mp.csdn.net"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Origins) != 1 || got.Origins[0].Origin != "https://mp.csdn.net" || got.Origins[0].LocalStorage["editor"] != "state" {
		t.Fatalf("legacy platform storage was not retained safely: %+v", got.Origins)
	}
}

func TestNormalizeStoredBundleDoesNotRebindForeignPrimaryStorage(t *testing.T) {
	stored := &platform.CookieBundle{
		Domain:        "mp.csdn.net",
		PrimaryOrigin: "https://www.csdn.net",
		Cookies:       []platform.Cookie{{Name: "UserToken", Value: "secret", Domain: ".csdn.net", Path: "/"}},
		LocalStorage:  map[string]string{"foreign": "token"},
		Origins: []platform.StorageOrigin{
			{Origin: "https://mp.csdn.net", LocalStorage: map[string]string{"editor": "state"}},
		},
	}
	got, err := normalizeStoredBundle(stored, PlatformManifest{
		LoginURL: "https://passport.csdn.net/login", HomeURL: "https://mp.csdn.net/",
		AllowedOrigins: []string{"https://passport.csdn.net", "https://mp.csdn.net"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.PrimaryOrigin != "https://mp.csdn.net" || len(got.LocalStorage) != 0 || len(got.Origins) != 1 {
		t.Fatalf("foreign primary storage was rebound to the platform: %+v", got)
	}
}

func TestOpenSessionResponseWireShapeIsFlat(t *testing.T) {
	raw, err := json.Marshal(OpenSessionResponse{
		CreateSessionResponse: CreateSessionResponse{ID: "session", Manifest: PlatformManifest{HomeURL: "https://app.example.com"}},
		Bundle:                BundleV2{SchemaVersion: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["id"] == nil || decoded["manifest"] == nil || decoded["bundle"] == nil || decoded["CreateSessionResponse"] != nil {
		t.Fatalf("unexpected open-session wire shape: %s", raw)
	}
}

func TestPendingSessionWireShapeSupportsDesktopRecovery(t *testing.T) {
	raw, err := json.Marshal(PendingSession{
		SessionStatus:             SessionStatus{ID: "session", Status: StatusConfirmationRequired},
		Manifest:                  PlatformManifest{Kind: KindMetric, PlatformCode: "doubao"},
		ExpectedCredentialVersion: 7,
		NetworkRoute:              NetworkRoute{Mode: "proxy", AllowLocalFallback: true},
		Mode:                      ModeRelogin,
		TargetAccountID:           42,
		AccountName:               "共享账号",
		IsPublicPool:              true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"id", "status", "manifest", "expected_credential_version", "network_route",
		"mode", "target_account_id", "account_name", "is_public_pool",
	} {
		if decoded[key] == nil {
			t.Fatalf("pending session response is missing %q: %s", key, raw)
		}
	}
}

func TestSessionStateMachine(t *testing.T) {
	allowed := [][2]string{
		{StatusWaitingCredentials, StatusUploaded},
		{StatusWaitingCredentials, StatusCancelled},
		{StatusWaitingCredentials, StatusExpired},
		{StatusUploaded, StatusValidating},
		{StatusUploaded, StatusConfirmationRequired},
		{StatusUploaded, StatusCancelled},
		{StatusUploaded, StatusExpired},
		{StatusValidating, StatusSuccess},
		{StatusValidating, StatusFailed},
		{StatusValidating, StatusActionRequired},
		{StatusValidating, StatusConfirmationRequired},
		{StatusValidating, StatusCancelled},
		{StatusConfirmationRequired, StatusSuccess},
		{StatusConfirmationRequired, StatusFailed},
		{StatusConfirmationRequired, StatusCancelled},
		{StatusConfirmationRequired, StatusExpired},
	}
	for _, transition := range allowed {
		if !CanTransition(transition[0], transition[1]) {
			t.Fatalf("legal transition rejected: %s -> %s", transition[0], transition[1])
		}
	}
	for _, transition := range [][2]string{
		{StatusWaitingCredentials, StatusSuccess},
		{StatusUploaded, StatusSuccess},
		{StatusValidating, StatusUploaded},
		{StatusSuccess, StatusWaitingCredentials},
		{StatusFailed, StatusValidating},
	} {
		if CanTransition(transition[0], transition[1]) {
			t.Fatalf("illegal transition allowed: %s -> %s", transition[0], transition[1])
		}
	}
}
