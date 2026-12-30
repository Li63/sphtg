package desktoplogin

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	appcrypto "github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrNotFound            = errors.New("desktop login: not found")
	ErrIdempotencyConflict = errors.New("desktop login: idempotency key reused with different input")
	ErrInvalidTransition   = errors.New("desktop login: invalid session transition")
	ErrCredentialConflict  = errors.New("desktop login: account credentials changed")
	ErrForbidden           = errors.New("desktop login: forbidden")
	ErrPlatformMismatch    = errors.New("desktop login: platform mismatch")
	ErrPlatformSubject     = errors.New("desktop login: platform subject mismatch")
	ErrSessionExpired      = errors.New("desktop login: session expired")
	ErrAccountBusy         = errors.New("desktop login: account has an active browser session")
	ErrCandidateInvalid    = errors.New("desktop login: retained candidate is invalid")
	ErrStoredBundleInvalid = errors.New("desktop login: stored account credential cannot be opened")
	ErrProxyUnavailable    = errors.New("desktop login: locked proxy unavailable")
	ErrEgressToken         = errors.New("desktop login: invalid or replayed egress token")
	ErrEgressDisabled      = errors.New("desktop login: server egress token issuance disabled")
	ErrAccountManaged      = errors.New("desktop login: platform account managed")
	ErrLocalValidation     = errors.New("desktop login: invalid local validation evidence")
)

var safeCodePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

const terminalCandidateCleanupTimeout = 3 * time.Second

const (
	localValidationMaxAge     = 2 * time.Minute
	localValidationFutureSkew = 30 * time.Second
)

type Service struct {
	db                *gorm.DB
	cipher            *appcrypto.Cipher
	now               func() time.Time
	rand              io.Reader
	signer            *jwt.Signer
	accountWriteGuard func(tx *gorm.DB, tenantID int64, kind string) error
}

func NewService(db *gorm.DB, cipher *appcrypto.Cipher) *Service {
	return &Service{db: db, cipher: cipher, now: time.Now, rand: rand.Reader}
}

func (s *Service) SetAccessSigner(signer *jwt.Signer) { s.signer = signer }

// SetAccountWriteGuard injects deployment/domain-specific authorization that
// must run in the same transaction as a final credential/account mutation.
func (s *Service) SetAccountWriteGuard(guard func(tx *gorm.DB, tenantID int64, kind string) error) {
	s.accountWriteGuard = guard
}

func (s *Service) guardAccountWrite(tx *gorm.DB, tenantID int64, kind string) error {
	if s == nil || s.accountWriteGuard == nil {
		return nil
	}
	return s.accountWriteGuard(tx, tenantID, kind)
}

type RegisterDeviceInput struct {
	TenantID           int64
	UserID             int64
	UserSessionVersion uint64
	Role               string
	Name               string
	OS                 string
	ClientVersion      string
	PublicKey          []byte
	AccessTTL          time.Duration
	RefreshTTL         time.Duration
}

func (s *Service) RegisterDevice(ctx context.Context, in RegisterDeviceInput) (*Device, TokenPair, error) {
	if s == nil || s.db == nil || in.TenantID <= 0 || in.UserID <= 0 ||
		strings.TrimSpace(in.Name) == "" || len(in.PublicKey) != ed25519.PublicKeySize || !CanRegisterDevice(in.Role) {
		return nil, TokenPair{}, ErrInvalidDeviceInput
	}
	if in.AccessTTL <= 0 {
		in.AccessTTL = DefaultAccessTTL
	}
	if in.RefreshTTL <= 0 {
		in.RefreshTTL = DefaultRefreshTTL
	}
	now := s.now().UTC()
	pair, err := s.newTokenPair(now, in.AccessTTL, in.RefreshTTL, in.UserID, in.TenantID, in.Role, in.UserSessionVersion)
	if err != nil {
		return nil, TokenPair{}, err
	}
	id, err := newUUID(s.rand)
	if err != nil {
		return nil, TokenPair{}, err
	}
	device := &Device{
		ID: id, TenantID: in.TenantID, UserID: in.UserID,
		Name: trimRunes(in.Name, 120), OS: trimRunes(in.OS, 40),
		ClientVersion:   trimRunes(in.ClientVersion, 40),
		PublicKey:       append([]byte(nil), in.PublicKey...),
		AccessTokenHash: HashToken(pair.AccessToken), AccessExpiresAt: pair.AccessExpiresAt,
		RefreshTokenHash: HashToken(pair.RefreshToken), RefreshExpiresAt: pair.RefreshExpiresAt,
		UserSessionVersion: in.UserSessionVersion, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Serialize replacement on the enterprise row so the generated unique
		// active-device slot cannot race under concurrent logins.
		var tenantID int64
		if err := tx.Table("organizations").Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id").Where("id = ?", in.TenantID).Scan(&tenantID).Error; err != nil || tenantID == 0 {
			return ErrInvalidDeviceInput
		}
		if err := tx.Model(&Device{}).Where("tenant_id = ? AND revoked_at IS NULL", in.TenantID).
			Updates(map[string]any{"revoked_at": now, "updated_at": now}).Error; err != nil {
			return err
		}
		return tx.Create(device).Error
	}); err != nil {
		return nil, TokenPair{}, err
	}
	return device, pair, nil
}

func (s *Service) newTokenPair(now time.Time, accessTTL, refreshTTL time.Duration, userID, tenantID int64, role string, sessionVersion uint64) (TokenPair, error) {
	access, err := generateToken(s.rand)
	if s.signer != nil {
		access, err = s.signer.SignVersionedAudience(userID, tenantID, jwt.Role(role), sessionVersion, "geo-desktop", accessTTL)
	}
	if err != nil {
		return TokenPair{}, err
	}
	refresh, err := generateToken(s.rand)
	if err != nil {
		return TokenPair{}, err
	}
	return TokenPair{
		AccessToken: access, AccessExpiresAt: now.Add(accessTTL),
		RefreshToken: refresh, RefreshExpiresAt: now.Add(refreshTTL),
	}, nil
}

func (s *Service) RotateTokens(ctx context.Context, deviceID, refreshToken, currentRole string, currentSessionVersion uint64) (TokenPair, error) {
	now := s.now().UTC()
	var device Device
	if err := s.db.WithContext(ctx).Where("id = ?", deviceID).First(&device).Error; err != nil {
		return TokenPair{}, ErrInvalidToken
	}
	if device.RevokedAt != nil {
		return TokenPair{}, ErrDeviceRevoked
	}
	if device.UserSessionVersion != currentSessionVersion || !device.RefreshExpiresAt.After(now) ||
		!TokenHashMatches(device.RefreshTokenHash, refreshToken) {
		return TokenPair{}, ErrInvalidToken
	}
	pair, err := s.newTokenPair(now, DefaultAccessTTL, DefaultRefreshTTL, device.UserID, device.TenantID, currentRole, currentSessionVersion)
	if err != nil {
		return TokenPair{}, err
	}
	res := s.db.WithContext(ctx).Model(&Device{}).
		Where("id = ? AND refresh_token_hash = ? AND revoked_at IS NULL AND refresh_expires_at > ?",
			device.ID, device.RefreshTokenHash, now).
		Updates(map[string]any{
			"access_token_hash": HashToken(pair.AccessToken), "access_expires_at": pair.AccessExpiresAt,
			"refresh_token_hash": HashToken(pair.RefreshToken), "refresh_expires_at": pair.RefreshExpiresAt,
			"updated_at": now,
		})
	if res.Error != nil {
		return TokenPair{}, res.Error
	}
	if res.RowsAffected != 1 {
		return TokenPair{}, ErrInvalidToken
	}
	return pair, nil
}

func (s *Service) AuthenticateAccess(ctx context.Context, accessToken string, currentSessionVersion uint64) (*Device, error) {
	device, err := s.LookupAccess(ctx, accessToken)
	if err != nil {
		return nil, err
	}
	if device.UserSessionVersion != currentSessionVersion {
		return nil, ErrInvalidToken
	}
	return device, nil
}

// LookupAccess 校验设备 access token 本身；调用方还必须校验当前用户状态、租户、角色与 session_version。
func (s *Service) LookupAccess(ctx context.Context, accessToken string) (*Device, error) {
	if strings.TrimSpace(accessToken) == "" {
		return nil, ErrInvalidToken
	}
	var device Device
	if err := s.db.WithContext(ctx).Where("access_token_hash = ?", HashToken(accessToken)).First(&device).Error; err != nil {
		return nil, ErrInvalidToken
	}
	if device.RevokedAt != nil {
		return nil, ErrDeviceRevoked
	}
	if !device.AccessExpiresAt.After(s.now().UTC()) {
		return nil, ErrInvalidToken
	}
	if s.signer != nil {
		claims, err := s.signer.ParseAudience(accessToken, "geo-desktop")
		if err != nil || claims.UserID != device.UserID || claims.TenantID != device.TenantID || claims.SessionVersion != device.UserSessionVersion {
			return nil, ErrInvalidToken
		}
	}
	return &device, nil
}

// GetDevice 读取设备供 refresh 请求做私钥签名验证；不会返回任何 token 明文。
func (s *Service) GetDevice(ctx context.Context, deviceID string) (*Device, error) {
	var device Device
	if err := s.db.WithContext(ctx).Where("id = ?", deviceID).First(&device).Error; err != nil {
		return nil, ErrNotFound
	}
	return &device, nil
}

// ListDevices 返回当前操作者有权管理的设备。普通成员仅本人，管理员可查看本租户。
func (s *Service) ListDevices(ctx context.Context, tenantID, userID int64, tenantWide bool) ([]Device, error) {
	q := s.db.WithContext(ctx).Model(&Device{}).Where("tenant_id = ?", tenantID)
	if !tenantWide {
		q = q.Where("user_id = ?", userID)
	}
	var devices []Device
	if err := q.Order("created_at DESC").Find(&devices).Error; err != nil {
		return nil, err
	}
	return devices, nil
}

// TouchDevice 更新非敏感的最近使用信息，不延长 token 生命周期。
func (s *Service) TouchDevice(ctx context.Context, deviceID, ip, clientVersion string) {
	now := s.now().UTC()
	updates := map[string]any{
		"last_seen_at": now, "last_seen_ip": trimRunes(ip, 45), "updated_at": now,
	}
	if clientVersion = trimRunes(clientVersion, 40); clientVersion != "" {
		updates["client_version"] = clientVersion
	}
	_ = s.db.WithContext(ctx).Model(&Device{}).Where("id = ? AND revoked_at IS NULL", deviceID).
		Updates(updates).Error
}

func (s *Service) RevokeDevice(ctx context.Context, tenantID, userID int64, tenantWide bool, deviceID string) error {
	now := s.now().UTC()
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Sessions are updated before the device so CommitValidated (which locks a
		// session first) and revocation use the same lock order. Whichever wins the
		// session row is the only operation allowed to commit credentials.
		if err := tx.Model(&LoginSession{}).
			Where("device_id = ? AND tenant_id = ? AND status IN ?", deviceID, tenantID,
				[]string{StatusWaitingCredentials, StatusUploaded, StatusValidating, StatusConfirmationRequired}).
			Updates(map[string]any{
				"status": StatusCancelled, "candidate_cipher": "", "candidate_digest": "", "platform_subject_hash": "",
				"validation_worker_id": "", "error_code": "device_revoked",
				"error_message": "设备已撤销", "validated_at": now, "updated_at": now,
			}).Error; err != nil {
			return err
		}
		if err := tx.Where("device_id = ? AND tenant_id = ?", deviceID, tenantID).Delete(&EgressToken{}).Error; err != nil {
			return err
		}
		q := tx.Model(&Device{}).
			Where("id = ? AND tenant_id = ? AND revoked_at IS NULL", deviceID, tenantID)
		if !tenantWide {
			q = q.Where("user_id = ?", userID)
		}
		res := q.Updates(map[string]any{"revoked_at": now, "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

type CreateSessionInput struct {
	TenantID              int64
	UserID                int64
	Role                  string
	DeviceID              string
	Request               CreateSessionRequest
	Manifest              PlatformManifest
	TTL                   time.Duration
	LockedEgress          string
	LockedProxyID         int64
	ConfirmationSupported bool
}

type accountOwnership struct {
	ID                int64
	TenantID          int64
	PlatformCode      string
	CreatedBy         int64
	IsPublicPool      int8
	CredentialVersion uint64
}

type confirmationUser struct {
	ID             int64
	TenantID       int64
	Role           string
	Status         int8
	SessionVersion uint64
}

type confirmationOrganization struct {
	ID               int64
	OrgType          string
	Status           int8
	ServiceExpiresAt *time.Time
}

var activeSessionStatuses = []string{StatusWaitingCredentials, StatusUploaded, StatusValidating, StatusConfirmationRequired}

func isCredentialUpdateMode(mode string) bool { return mode == ModeRelogin || mode == ModeOpen }
func isTargetAccountMode(mode string) bool {
	return isCredentialUpdateMode(mode) || mode == ModeCheck
}

func (s *Service) CreateSession(ctx context.Context, in CreateSessionInput) (*CreateSessionResponse, bool, error) {
	if err := validateSessionInput(in); err != nil {
		return nil, false, err
	}
	var device Device
	if err := s.db.WithContext(ctx).Where("id = ? AND tenant_id = ? AND user_id = ? AND revoked_at IS NULL",
		in.DeviceID, in.TenantID, in.UserID).First(&device).Error; err != nil {
		return nil, false, ErrForbidden
	}
	var prior LoginSession
	err := s.db.WithContext(ctx).Where("device_id = ? AND client_request_id = ?", in.DeviceID, in.Request.ClientRequestID).First(&prior).Error
	if err == nil {
		if !sameCreateRequest(&prior, in.Request) {
			return nil, false, ErrIdempotencyConflict
		}
		manifest, decodeErr := decodeManifest(prior.ManifestJSON)
		if decodeErr != nil {
			return nil, false, decodeErr
		}
		return createSessionResponse(&prior, manifest), false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}

	manifestJSON, err := json.Marshal(in.Manifest)
	if err != nil {
		return nil, false, err
	}
	id, err := newUUID(s.rand)
	if err != nil {
		return nil, false, err
	}
	if in.TTL <= 0 {
		in.TTL = DefaultSessionTTL
	}
	now := s.now().UTC()
	session := &LoginSession{
		ID: id, TenantID: in.TenantID, UserID: in.UserID, DeviceID: in.DeviceID,
		ClientRequestID: in.Request.ClientRequestID, Kind: in.Request.Kind,
		PlatformCode: in.Request.PlatformCode, Mode: in.Request.Mode,
		TargetAccountID: in.Request.TargetAccountID,
		LockedEgress:    in.LockedEgress, LockedProxyID: in.LockedProxyID,
		ValidationSource: func() string {
			if in.LockedEgress == EgressLocal {
				return EgressLocal
			}
			return "cloud"
		}(),
		ConfirmationSupported: in.ConfirmationSupported,
		Status:                StatusWaitingCredentials, ManifestJSON: manifestJSON,
		ExpiresAt: now.Add(in.TTL), CreatedAt: now, UpdatedAt: now,
	}
	createSession := func(tx *gorm.DB) error {
		if isTargetAccountMode(in.Request.Mode) {
			var account accountOwnership
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Table("platform_accounts").
				Select("id, tenant_id, platform_code, created_by, is_public_pool, credential_version").
				Where("id = ? AND deleted_at IS NULL", in.Request.TargetAccountID).Take(&account).Error; err != nil {
				return ErrNotFound
			}
			if account.PlatformCode != in.Request.PlatformCode {
				return ErrPlatformMismatch
			}
			allowed := CanReloginAccount(in.Role, in.TenantID, in.UserID, account.TenantID, account.CreatedBy, account.IsPublicPool == 1)
			if in.Request.Mode == ModeOpen {
				allowed = CanOpenAccount(in.Role, in.TenantID, in.UserID, account.TenantID, account.CreatedBy, account.IsPublicPool == 1)
			} else if in.Request.Mode == ModeCheck {
				allowed = CanManageAccount(in.Role, in.TenantID, in.UserID, account.TenantID, account.IsPublicPool == 1)
			}
			if !allowed {
				return ErrForbidden
			}
			cloudBusy, err := cloudBrowserSessionActive(tx, in.Request.Kind, in.Request.TargetAccountID)
			if err != nil {
				return err
			}
			if cloudBusy {
				return ErrAccountBusy
			}
			executing, err := cloudAccountExecutionActive(tx, in.Request.Kind, in.Request.TargetAccountID)
			if err != nil {
				return err
			}
			if executing {
				return ErrAccountBusy
			}
			session.ExpectedCredentialVersion = account.CredentialVersion
		}
		return tx.Create(session).Error
	}
	var createErr error
	if isTargetAccountMode(in.Request.Mode) {
		createErr = s.db.WithContext(ctx).Transaction(createSession)
	} else {
		createErr = createSession(s.db.WithContext(ctx))
	}
	if createErr != nil {
		if errors.Is(createErr, ErrNotFound) || errors.Is(createErr, ErrPlatformMismatch) || errors.Is(createErr, ErrForbidden) {
			return nil, false, createErr
		}
		// A concurrent retry may have won the unique key.
		if qerr := s.db.WithContext(ctx).Where("device_id = ? AND client_request_id = ?", in.DeviceID, in.Request.ClientRequestID).First(&prior).Error; qerr == nil {
			if !sameCreateRequest(&prior, in.Request) {
				return nil, false, ErrIdempotencyConflict
			}
			manifest, decodeErr := decodeManifest(prior.ManifestJSON)
			if decodeErr != nil {
				return nil, false, decodeErr
			}
			return createSessionResponse(&prior, manifest), false, nil
		}
		if isTargetAccountMode(in.Request.Mode) {
			var active int64
			if qerr := s.db.WithContext(ctx).Model(&LoginSession{}).
				Where("target_account_id = ? AND status IN ?", in.Request.TargetAccountID,
					activeSessionStatuses).
				Count(&active).Error; qerr == nil && active > 0 {
				return nil, false, ErrAccountBusy
			}
		}
		return nil, false, createErr
	}
	return createSessionResponse(session, in.Manifest), true, nil
}

func cloudBrowserSessionActive(tx *gorm.DB, kind string, accountID int64) (bool, error) {
	var count int64
	var query *gorm.DB
	switch kind {
	case KindSelfMedia:
		query = tx.Table("selfmedia_login_sessions").
			Where("target_account_id = ? AND status = ? AND phase IN ?",
				accountID, "waiting", []string{"manual_browse", "manual_saving"})
	case KindMetric:
		query = tx.Table("metric_login_sessions").
			// Include the central public-account maintenance lease as well as
			// interactive/manual sessions. The account row is already locked by
			// the caller, so this is race-free across server instances.
			Where("target_account_id = ? AND status IN ?",
				accountID, []string{"waiting", "scanned"})
	default:
		return false, ErrPlatformMismatch
	}
	if err := query.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func cloudAccountExecutionActive(tx *gorm.DB, kind string, accountID int64) (bool, error) {
	var count int64
	var query *gorm.DB
	switch kind {
	case KindSelfMedia:
		query = tx.Table("publish_records").
			Where("account_id = ? AND status = ?", accountID, "running")
	case KindMetric:
		query = tx.Table("metric_queries").
			Where("account_id = ? AND (status = ? OR dispatch_owner <> '')", accountID, "running")
	default:
		return false, ErrPlatformMismatch
	}
	if err := query.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func validateSessionInput(in CreateSessionInput) error {
	if in.TenantID <= 0 || in.UserID <= 0 || strings.TrimSpace(in.DeviceID) == "" ||
		!validUUID(in.Request.ClientRequestID) || !safeCodePattern.MatchString(in.Request.PlatformCode) {
		return ErrInvalidDeviceInput
	}
	if in.Request.Kind != KindSelfMedia && in.Request.Kind != KindMetric {
		return ErrInvalidDeviceInput
	}
	if in.Request.Mode == ModeCreate && in.Request.TargetAccountID != 0 {
		return ErrInvalidDeviceInput
	}
	if isTargetAccountMode(in.Request.Mode) && in.Request.TargetAccountID <= 0 {
		return ErrInvalidDeviceInput
	}
	if in.Request.Mode != ModeCreate && in.Request.Mode != ModeRelogin && in.Request.Mode != ModeOpen && in.Request.Mode != ModeCheck {
		return ErrInvalidDeviceInput
	}
	if in.Manifest.Kind != in.Request.Kind || in.Manifest.PlatformCode != in.Request.PlatformCode ||
		in.Manifest.BundleSchemaVersion != BundleSchemaVersion {
		return ErrPlatformMismatch
	}
	_, origins := normalizeAllowedOrigins(in.Manifest.AllowedOrigins)
	if len(origins) == 0 {
		return ErrPlatformMismatch
	}
	if in.Manifest.Compatibility != "portable_verified" && in.Manifest.Compatibility != "testing" {
		return ErrForbidden
	}
	if in.LockedEgress != EgressLocal && in.LockedEgress != EgressDirect && in.LockedEgress != EgressProxy {
		return ErrInvalidDeviceInput
	}
	if (in.LockedEgress == EgressProxy) != (in.LockedProxyID > 0) {
		return ErrInvalidDeviceInput
	}
	return nil
}

func sameCreateRequest(session *LoginSession, req CreateSessionRequest) bool {
	return session != nil && session.Kind == req.Kind && session.PlatformCode == req.PlatformCode &&
		session.Mode == req.Mode && session.TargetAccountID == req.TargetAccountID
}

func createSessionResponse(session *LoginSession, manifest PlatformManifest) *CreateSessionResponse {
	route := networkRouteForSession(session)
	return &CreateSessionResponse{ID: session.ID, Status: session.Status, ExpiresAt: session.ExpiresAt,
		Manifest: manifest, ExpectedCredentialVersion: session.ExpectedCredentialVersion, NetworkRoute: route}
}

func networkRouteForSession(session *LoginSession) NetworkRoute {
	route := NetworkRoute{Mode: session.LockedEgress, Status: "ready"}
	if route.Mode == EgressLocal {
		route.RequiresTunnel = false
		return route
	}
	if route.Mode == EgressProxy || route.Mode == EgressDirect {
		// "direct" is the server's public egress, not the desktop's local
		// network. Both routes therefore use the same short-lived WSS tunnel.
		route.RequiresTunnel = true
	} else if route.Mode != EgressDirect {
		route.Mode = EgressLocal
		route.Status = "ready"
	}
	return route
}

func decodeManifest(raw json.RawMessage) (PlatformManifest, error) {
	var manifest PlatformManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return PlatformManifest{}, fmt.Errorf("decode desktop manifest: %w", err)
	}
	return manifest, nil
}

// OpenBundle returns a normalized Bundle v2 for a newly-created open session.
// The caller is the native desktop handler; this value must never be exposed to
// the portal SPA or written to logs. The credential version is checked again
// after decrypting so a concurrent credential update cannot be opened under a
// stale lease.
func (s *Service) OpenBundle(ctx context.Context, tenantID, userID int64, deviceID, sessionID string) (*BundleV2, error) {
	session, err := s.getOwnedSession(ctx, tenantID, userID, deviceID, sessionID)
	if err != nil {
		return nil, err
	}
	if (session.Mode != ModeOpen && session.Mode != ModeCheck) || session.TargetAccountID <= 0 || session.Status != StatusWaitingCredentials {
		return nil, ErrInvalidTransition
	}
	if !session.ExpiresAt.After(s.now().UTC()) {
		_ = s.expire(ctx, session.ID, s.now().UTC())
		return nil, ErrSessionExpired
	}
	account, stored, err := platformaccount.NewService(s.db, s.cipher).GetWithCookiesForPublish(tenantID, session.TargetAccountID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if account.PlatformCode != session.PlatformCode {
		return nil, ErrPlatformMismatch
	}
	if account.CredentialVersion != session.ExpectedCredentialVersion {
		return nil, ErrCredentialConflict
	}
	manifest, err := decodeManifest(session.ManifestJSON)
	if err != nil {
		return nil, err
	}
	bundle, err := normalizeStoredBundle(stored, manifest)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoredBundleInvalid, err)
	}
	return bundle, nil
}

func normalizeStoredBundle(stored *platform.CookieBundle, manifest PlatformManifest) (*BundleV2, error) {
	if stored == nil {
		return nil, ErrInvalidBundle
	}
	allowedHosts, allowedOrigins := normalizeAllowedOrigins(manifest.AllowedOrigins)
	primary := strings.TrimSpace(stored.PrimaryOrigin)
	if origin, err := canonicalOrigin(primary); err != nil || !allowedOrigins[origin] {
		primary = ""
	} else {
		primary = origin
	}
	// Flat storage mirrors the stored primary origin. If that origin no longer
	// belongs to the platform manifest, it cannot safely be reassigned to the
	// fallback origin. Older bundles without a primary origin still use the
	// manifest home as their implicit storage origin.
	flatStorageAllowed := primary != "" || (strings.TrimSpace(stored.PrimaryOrigin) == "" && len(stored.Origins) == 0)
	if primary == "" {
		for _, candidate := range append([]string{manifest.HomeURL, manifest.LoginURL}, manifest.AllowedOrigins...) {
			if origin, err := originFromURL(candidate); err == nil && allowedOrigins[origin] {
				primary = origin
				break
			}
		}
	}
	if primary == "" {
		return nil, ErrNoAllowedOrigins
	}
	u, _ := url.Parse(primary)
	domain := strings.TrimSpace(stored.Domain)
	if normalized := normalizeHost(domain); normalized == "" || !hostAllowed(normalized, allowedHosts) {
		domain = u.Hostname()
	}
	bundle := &BundleV2{
		SchemaVersion: BundleSchemaVersion, Domain: domain, PrimaryOrigin: primary,
		Extra: stored.Extra, CapturedAt: stored.CapturedAt,
		BrowserVersion: stored.BrowserVersion, RuleVersion: manifest.RuleVersion,
	}
	if flatStorageAllowed {
		bundle.LocalStorage = stored.LocalStorage
		bundle.SessionStorage = stored.SessionStorage
	}
	for _, cookie := range stored.Cookies {
		// Older browser captures can contain nameless or control-character
		// cookies. Chrome cannot replay those entries, so discard them while
		// upgrading stored credentials instead of rejecting the whole account.
		// New desktop uploads still pass the strict ValidateBundleJSON gate.
		if strings.TrimSpace(cookie.Name) == "" ||
			strings.ContainsAny(cookie.Name, "\r\n\x00") ||
			strings.ContainsAny(cookie.Value, "\r\n\x00") {
			continue
		}
		cookieDomain := strings.TrimSpace(cookie.Domain)
		if cookieDomain == "" {
			cookieDomain = u.Hostname()
		}
		// Credentials saved before the desktop Bundle v2 boundary may contain
		// third-party analytics cookies collected by the old browser context.
		// They are irrelevant to the authenticated platform and must not make the
		// entire historical account unusable. Drop them while upgrading the stored
		// bundle; newly uploaded candidates still go through ValidateBundleJSON
		// unchanged and are rejected if they cross the manifest boundary.
		if !cookieDomainAllowed(cookieDomain, allowedHosts) {
			continue
		}
		path := cookie.Path
		if path == "" {
			path = "/"
		}
		bundle.Cookies = append(bundle.Cookies, CookieV2{Name: cookie.Name, Value: cookie.Value,
			Domain: cookieDomain, Path: path, Secure: cookie.Secure, HTTPOnly: cookie.HttpOnly,
			Expires: cookie.Expires, SameSite: cookie.SameSite, PartitionKey: cookie.PartitionKey})
	}
	for _, origin := range stored.Origins {
		canonical, err := canonicalOrigin(origin.Origin)
		if err != nil || !allowedOrigins[canonical] {
			// Historical browser captures may include storage from unrelated
			// pages. Do not pass it through the desktop login trust boundary.
			continue
		}
		bundle.Origins = append(bundle.Origins, OriginStorage{Origin: canonical,
			LocalStorage: origin.LocalStorage, SessionStorage: origin.SessionStorage})
	}
	if len(stored.Origins) == 0 && (len(bundle.LocalStorage) > 0 || len(bundle.SessionStorage) > 0) {
		bundle.Origins = append(bundle.Origins, OriginStorage{Origin: primary,
			LocalStorage: bundle.LocalStorage, SessionStorage: bundle.SessionStorage})
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		return nil, err
	}
	normalized, _, err := ValidateBundleJSON(raw, manifest.AllowedOrigins)
	return normalized, err
}

func originFromURL(value string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(value))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", ErrInvalidBundle
	}
	return canonicalOrigin(u.Scheme + "://" + u.Host)
}

// AccountHasActiveSession is used to keep cloud health checks from racing a
// local authenticated browser. Rename is intentionally allowed because it does
// not touch credentials.
func (s *Service) AccountHasActiveSession(ctx context.Context, _ int64, accountID int64) (bool, error) {
	var count int64
	err := s.db.WithContext(ctx).Model(&LoginSession{}).
		Where("target_account_id = ? AND mode IN ? AND status IN ?",
			accountID, []string{ModeRelogin, ModeOpen, ModeCheck}, activeSessionStatuses).
		Count(&count).Error
	return count > 0, err
}

// DeleteAccountIfIdle serializes deletion with desktop open/relogin creation by
// locking the same platform_accounts row used by CreateSession. Kind/platform
// validation and admin authorization are performed by the handler first.
func (s *Service) DeleteAccountIfIdle(ctx context.Context, tenantID, accountID int64, kind string) error {
	if tenantID <= 0 || accountID <= 0 {
		return ErrNotFound
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.guardAccountWrite(tx, tenantID, kind); err != nil {
			return err
		}
		var account platformaccount.Account
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("tenant_id = ? AND id = ? AND deleted_at IS NULL", tenantID, accountID).
			First(&account).Error; err != nil {
			return ErrNotFound
		}
		var active int64
		if err := tx.Model(&LoginSession{}).
			Where("target_account_id = ? AND mode IN ? AND status IN ?",
				accountID, []string{ModeRelogin, ModeOpen, ModeCheck}, activeSessionStatuses).
			Count(&active).Error; err != nil {
			return err
		}
		if active > 0 {
			return ErrAccountBusy
		}
		cloudBusy, err := cloudBrowserSessionActive(tx, kind, accountID)
		if err != nil {
			return err
		}
		if cloudBusy {
			return ErrAccountBusy
		}
		executing, err := cloudAccountExecutionActive(tx, kind, accountID)
		if err != nil {
			return err
		}
		if executing {
			return ErrAccountBusy
		}
		// The central GEO checkup account may already be assigned to paid
		// enterprise metric questions that have not started yet. Keep those
		// credentials until every pending query is settled; ordinary tenant
		// and agent accounts retain the historical running-only rule.
		if kind == KindMetric {
			var internalOwner int64
			if err := tx.Table("organizations").Where("id = ? AND org_type = ?", account.TenantID, "internal").
				Count(&internalOwner).Error; err != nil {
				return err
			}
			if internalOwner > 0 {
				var pending int64
				if err := tx.Table("metric_queries").Where("account_id = ? AND status = ?", accountID, "pending").
					Count(&pending).Error; err != nil {
					return err
				}
				if pending > 0 {
					return ErrAccountBusy
				}
			}
		}
		res := tx.Delete(&account)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrNotFound
		}
		return nil
	})
}

type UploadCandidateInput struct {
	TenantID        int64
	UserID          int64
	DeviceID        string
	SessionID       string
	BundleJSON      []byte
	PlatformSubject string
	LocalValidation LocalValidation
}

func (s *Service) UploadCandidate(ctx context.Context, in UploadCandidateInput) (*SessionStatus, error) {
	session, err := s.getOwnedSession(ctx, in.TenantID, in.UserID, in.DeviceID, in.SessionID)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	if !session.ExpiresAt.After(now) {
		_ = s.expire(ctx, session.ID, now)
		return nil, ErrSessionExpired
	}
	manifest, err := decodeManifest(session.ManifestJSON)
	if err != nil {
		return nil, err
	}
	bundle, canonical, err := ValidateBundleJSON(in.BundleJSON, manifest.AllowedOrigins)
	if err != nil {
		return nil, err
	}
	subjectHash := platformaccount.HashPlatformSubject(session.PlatformCode, in.PlatformSubject)
	digestInput := make([]byte, 0, len(canonical)+1+len(subjectHash))
	digestInput = append(digestInput, canonical...)
	digestInput = append(digestInput, 0)
	digestInput = append(digestInput, subjectHash...)
	digestBytes := sha256.Sum256(digestInput)
	digest := hex.EncodeToString(digestBytes[:])
	if session.CandidateDigest != "" {
		if session.CandidateDigest == digest {
			status := session.PublicStatus()
			return &status, nil
		}
		return nil, ErrIdempotencyConflict
	}
	if session.Status != StatusWaitingCredentials {
		return nil, ErrInvalidTransition
	}
	localDigest, err := validateLocalEvidence(session, manifest, bundle, canonical, in.LocalValidation, now)
	if err != nil {
		return nil, err
	}
	session.PlatformSubjectHash = subjectHash
	ciphertext, err := s.cipher.EncryptWithAAD(canonical, candidateAAD(session))
	if err != nil {
		return nil, err
	}
	res := s.db.WithContext(ctx).Model(&LoginSession{}).
		Where("id = ? AND tenant_id = ? AND user_id = ? AND device_id = ? AND status = ? AND candidate_digest = ''",
			session.ID, in.TenantID, in.UserID, in.DeviceID, StatusWaitingCredentials).
		Updates(map[string]any{
			"status": StatusUploaded, "candidate_cipher": ciphertext, "candidate_digest": digest,
			"platform_subject_hash": subjectHash, "uploaded_at": now, "updated_at": now,
			"validation_source": EgressLocal, "local_validation_digest": localDigest,
			"local_validation_account": trimRunes(in.LocalValidation.AccountName, 120),
			"local_validated_at":       in.LocalValidation.CheckedAt.UTC(),
		})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected != 1 {
		fresh, getErr := s.getOwnedSession(ctx, in.TenantID, in.UserID, in.DeviceID, in.SessionID)
		if getErr == nil && fresh.CandidateDigest == digest {
			status := fresh.PublicStatus()
			return &status, nil
		}
		return nil, ErrIdempotencyConflict
	}
	session.Status = StatusUploaded
	session.CandidateDigest = digest
	status := session.PublicStatus()
	return &status, nil
}

func validateLocalEvidence(session *LoginSession, manifest PlatformManifest, bundle *BundleV2, canonical []byte,
	evidence LocalValidation, now time.Time) (string, error) {
	if session == nil || session.LockedEgress != EgressLocal || session.ValidationSource != EgressLocal ||
		!evidence.LoggedIn || evidence.CheckedAt.IsZero() || bundle == nil {
		return "", ErrLocalValidation
	}
	checkedAt := evidence.CheckedAt.UTC()
	if checkedAt.Before(now.Add(-localValidationMaxAge)) || checkedAt.After(now.Add(localValidationFutureSkew)) ||
		checkedAt.Before(session.CreatedAt.Add(-localValidationFutureSkew)) || !session.ExpiresAt.After(checkedAt) {
		return "", ErrLocalValidation
	}
	if strings.TrimSpace(evidence.RuleVersion) == "" || evidence.RuleVersion != manifest.RuleVersion ||
		bundle.RuleVersion != manifest.RuleVersion {
		return "", ErrLocalValidation
	}
	digestBytes := sha256.Sum256(canonical)
	digest := hex.EncodeToString(digestBytes[:])
	if !strings.EqualFold(strings.TrimSpace(evidence.BundleSHA256), digest) {
		return "", ErrLocalValidation
	}
	return digest, nil
}

type CompleteLocalCheckInput struct {
	TenantID  int64
	UserID    int64
	DeviceID  string
	SessionID string
	AccountID int64
	Evidence  CompleteLocalCheckRequest
}

// CompleteLocalCheck records a device-signed, read-only check performed in
// local Chrome. Only conclusive healthy/expired results change account status;
// inconclusive browser failures keep the previous status and only record a note.
func (s *Service) CompleteLocalCheck(ctx context.Context, in CompleteLocalCheckInput) (*LoginSession, error) {
	session, err := s.getOwnedSession(ctx, in.TenantID, in.UserID, in.DeviceID, in.SessionID)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	if session.Mode != ModeCheck || session.TargetAccountID <= 0 || session.TargetAccountID != in.AccountID ||
		session.Status != StatusWaitingCredentials ||
		session.LockedEgress != EgressLocal || !session.ExpiresAt.After(now) {
		return nil, ErrInvalidTransition
	}
	manifest, err := decodeManifest(session.ManifestJSON)
	if err != nil {
		return nil, err
	}
	bundle, err := s.OpenBundle(ctx, in.TenantID, in.UserID, in.DeviceID, in.SessionID)
	if err != nil {
		return nil, err
	}
	canonical, err := json.Marshal(bundle)
	if err != nil {
		return nil, err
	}
	proof := LocalValidation{
		LoggedIn:  true,
		CheckedAt: in.Evidence.CheckedAt, BundleSHA256: in.Evidence.BundleSHA256,
		RuleVersion: in.Evidence.RuleVersion, AccountName: in.Evidence.AccountName,
	}
	digest, err := validateLocalEvidence(session, manifest, bundle, canonical, proof, now)
	if err != nil {
		return nil, err
	}
	accountStatus, note, err := localCheckOutcome(in.Evidence.Outcome)
	if err != nil {
		return nil, err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked LoginSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ? AND user_id = ? AND device_id = ?", session.ID, in.TenantID, in.UserID, in.DeviceID).
			Take(&locked).Error; err != nil {
			return ErrNotFound
		}
		if locked.Status != StatusWaitingCredentials || locked.Mode != ModeCheck ||
			locked.TargetAccountID != session.TargetAccountID || locked.ExpectedCredentialVersion != session.ExpectedCredentialVersion {
			return ErrInvalidTransition
		}
		accountQuery := tx.Model(&platformaccount.Account{}).
			Where("id = ? AND credential_version = ?", locked.TargetAccountID, locked.ExpectedCredentialVersion).
			Where("last_check_at IS NULL OR last_check_at <= ?", locked.CreatedAt)
		if in.TenantID == 0 {
			accountQuery = accountQuery.Where("tenant_id = 0 AND is_public_pool = 1")
		} else {
			accountQuery = accountQuery.Where("((tenant_id = ?) OR (tenant_id = 0 AND is_public_pool = 1))", in.TenantID)
		}
		accountUpdates := map[string]any{
			"last_check_at": now, "last_check_note": trimRunes(note, 480), "updated_at": now,
		}
		if accountStatus != "" {
			accountUpdates["status"] = accountStatus
		}
		accountResult := accountQuery.Updates(accountUpdates)
		if accountResult.Error != nil {
			return accountResult.Error
		}
		if accountResult.RowsAffected != 1 {
			return ErrCredentialConflict
		}
		result := tx.Model(&LoginSession{}).
			Where("id = ? AND status = ? AND expected_credential_version = ?", locked.ID, StatusWaitingCredentials, locked.ExpectedCredentialVersion).
			Updates(map[string]any{
				"status": StatusSuccess, "result_account_id": locked.TargetAccountID,
				"validation_source": EgressLocal, "local_validation_digest": digest,
				"local_validation_account": trimRunes(in.Evidence.AccountName, 120),
				"local_validated_at":       in.Evidence.CheckedAt.UTC(), "validated_at": now, "updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrInvalidTransition
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	session.Status = StatusSuccess
	session.ResultAccountID = session.TargetAccountID
	session.ValidationSource = EgressLocal
	session.LocalValidationDigest = digest
	session.LocalValidationAccount = trimRunes(in.Evidence.AccountName, 120)
	localValidatedAt := in.Evidence.CheckedAt.UTC()
	session.LocalValidatedAt = &localValidatedAt
	return session, nil
}

func localCheckOutcome(outcome string) (accountStatus, note string, err error) {
	switch strings.TrimSpace(outcome) {
	case platformaccount.StatusHealthy:
		return platformaccount.StatusHealthy, "本机 Chrome 只读验活通过", nil
	case platformaccount.StatusExpired:
		return platformaccount.StatusExpired, "本机 Chrome 确认登录态已失效", nil
	case "inconclusive":
		return "", "本机 Chrome 账号检测未能得出确定结果，账号状态保持不变", nil
	default:
		return "", "", ErrLocalValidation
	}
}

func (s *Service) GetStatus(ctx context.Context, tenantID, userID int64, deviceID, sessionID string) (*SessionStatus, error) {
	session, err := s.getOwnedSession(ctx, tenantID, userID, deviceID, sessionID)
	if err != nil {
		return nil, err
	}
	if (session.Status == StatusWaitingCredentials || session.Status == StatusUploaded || session.Status == StatusConfirmationRequired) && !session.ExpiresAt.After(s.now().UTC()) {
		if err := s.expire(ctx, session.ID, s.now().UTC()); err != nil {
			return nil, err
		}
		// A concurrent cancellation may have won the conditional update. Reload so
		// the API never reports expired while the durable state is cancelled.
		return s.GetStatus(ctx, tenantID, userID, deviceID, sessionID)
	}
	status := session.PublicStatus()
	return &status, nil
}

// OwnedSessionKind returns the immutable account domain for an actor-owned
// desktop session. Handlers use it to enforce live organization policy before
// accepting or confirming a credential candidate created under an older policy.
func (s *Service) OwnedSessionKind(ctx context.Context, tenantID, userID int64, deviceID, sessionID string) (string, error) {
	session, err := s.getOwnedSession(ctx, tenantID, userID, deviceID, sessionID)
	if err != nil {
		return "", err
	}
	return session.Kind, nil
}

// PendingSessionForDevice restores a candidate that survived a client restart.
// It deliberately excludes waiting_credentials because there is no uploaded
// secret to recover yet.
func (s *Service) PendingSessionForDevice(ctx context.Context, tenantID, userID int64, deviceID string) (*PendingSession, error) {
	var session LoginSession
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND user_id = ? AND device_id = ? AND status IN ?", tenantID, userID, deviceID,
			[]string{StatusUploaded, StatusValidating, StatusConfirmationRequired}).
		Where("expires_at > ?", s.now().UTC()).
		Order("updated_at DESC").First(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if session.Status != StatusValidating && !session.ExpiresAt.After(s.now().UTC()) {
		if err := s.expire(ctx, session.ID, s.now().UTC()); err != nil {
			return nil, err
		}
		return nil, nil
	}
	manifest, err := decodeManifest(session.ManifestJSON)
	if err != nil {
		return nil, err
	}
	item := &PendingSession{
		SessionStatus:             session.PublicStatus(),
		Manifest:                  manifest,
		ExpectedCredentialVersion: session.ExpectedCredentialVersion,
		NetworkRoute:              networkRouteForSession(&session),
		Mode:                      session.Mode,
		TargetAccountID:           session.TargetAccountID,
	}
	if session.TargetAccountID > 0 {
		if account, accountErr := platformaccount.NewService(s.db, s.cipher).GetForPublish(tenantID, session.TargetAccountID); accountErr == nil {
			item.AccountName = account.AccountName
			item.IsPublicPool = account.IsPublicPool == 1
		}
	}
	return item, nil
}

func (s *Service) Cancel(ctx context.Context, tenantID, userID int64, deviceID, sessionID string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&LoginSession{}).
			Where("id = ? AND tenant_id = ? AND user_id = ? AND device_id = ? AND status IN ?",
				sessionID, tenantID, userID, deviceID,
				[]string{StatusWaitingCredentials, StatusUploaded, StatusValidating, StatusConfirmationRequired}).
			Updates(map[string]any{
				"status": StatusCancelled, "candidate_cipher": "", "candidate_digest": "", "platform_subject_hash": "",
				"validation_worker_id": "", "updated_at": s.now().UTC(),
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrInvalidTransition
		}
		return tx.Where("session_id = ?", sessionID).Delete(&EgressToken{}).Error
	})
}

// CleanupAbandoned enforces bounded retention when a client disappears or the
// process dies during validation. A validating row is only reclaimed after the
// caller-supplied grace period, which must exceed the validation timeout so a
// worker in another instance is not interrupted.
func (s *Service) CleanupAbandoned(ctx context.Context, validationStaleAfter time.Duration) (int64, error) {
	if validationStaleAfter <= 0 {
		validationStaleAfter = 3 * time.Minute
	}
	now := s.now().UTC()
	var changed int64
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		expired := tx.Model(&LoginSession{}).
			Where("status IN ? AND expires_at <= ?", []string{StatusWaitingCredentials, StatusUploaded, StatusValidating, StatusConfirmationRequired}, now).
			Updates(map[string]any{
				"status": StatusExpired, "candidate_cipher": "", "candidate_digest": "", "platform_subject_hash": "",
				"error_code": "session_expired", "error_message": "登录会话已过期", "updated_at": now,
			})
		if expired.Error != nil {
			return expired.Error
		}
		changed += expired.RowsAffected

		// Upload dispatch is in-process. If the process dies after accepting the
		// upload but before ClaimForValidation, no queue will redispatch it. Bound
		// that state instead of retaining the encrypted candidate until full TTL.
		notStarted := tx.Model(&LoginSession{}).
			Where("status = ? AND confirmation_supported = 1 AND updated_at <= ? AND expires_at > ?", StatusUploaded, now.Add(-validationStaleAfter), now).
			Updates(map[string]any{
				"status": StatusConfirmationRequired, "confirmation_required_at": now,
				"validation_worker_id": "", "error_code": "validation_not_started",
				"error_message": "本机验活结果未处理，可人工确认保存登录态", "validated_at": now, "updated_at": now,
			})
		if notStarted.Error != nil {
			return notStarted.Error
		}
		changed += notStarted.RowsAffected
		legacyNotStarted := tx.Model(&LoginSession{}).
			Where("status = ? AND confirmation_supported = 0 AND updated_at <= ? AND expires_at > ?", StatusUploaded, now.Add(-validationStaleAfter), now).
			Updates(map[string]any{
				"status": StatusActionRequired, "candidate_cipher": "", "candidate_digest": "", "platform_subject_hash": "",
				"validation_worker_id": "", "error_code": "validation_not_started",
				"error_message": "本机验活结果未处理，请升级客户端后重新登录", "validated_at": now, "updated_at": now,
			})
		if legacyNotStarted.Error != nil {
			return legacyNotStarted.Error
		}
		changed += legacyNotStarted.RowsAffected

		interrupted := tx.Model(&LoginSession{}).
			Where("status = ? AND confirmation_supported = 1 AND updated_at <= ? AND expires_at > ?", StatusValidating, now.Add(-validationStaleAfter), now).
			Updates(map[string]any{
				"status": StatusConfirmationRequired, "confirmation_required_at": now,
				"validation_worker_id": "", "error_code": "validation_interrupted",
				"error_message": "本机验活结果处理被中断，可人工确认保存登录态", "validated_at": now, "updated_at": now,
			})
		if interrupted.Error != nil {
			return interrupted.Error
		}
		changed += interrupted.RowsAffected
		legacyInterrupted := tx.Model(&LoginSession{}).
			Where("status = ? AND confirmation_supported = 0 AND updated_at <= ? AND expires_at > ?", StatusValidating, now.Add(-validationStaleAfter), now).
			Updates(map[string]any{
				"status": StatusActionRequired, "candidate_cipher": "", "candidate_digest": "", "platform_subject_hash": "",
				"validation_worker_id": "", "error_code": "validation_interrupted",
				"error_message": "本机验活结果处理被中断，请升级客户端后重新登录", "validated_at": now, "updated_at": now,
			})
		if legacyInterrupted.Error != nil {
			return legacyInterrupted.Error
		}
		changed += legacyInterrupted.RowsAffected
		return tx.Where("expires_at <= ? OR used_at IS NOT NULL OR session_id IN (?)", now,
			tx.Model(&LoginSession{}).Select("id").Where("status NOT IN ?", activeSessionStatuses)).Delete(&EgressToken{}).Error
	})
	return changed, err
}

func (s *Service) ClaimForValidation(ctx context.Context, sessionID, workerID string) (*LoginSession, error) {
	if strings.TrimSpace(workerID) == "" {
		return nil, ErrInvalidTransition
	}
	now := s.now().UTC()
	res := s.db.WithContext(ctx).Model(&LoginSession{}).
		Where("id = ? AND status = ? AND expires_at > ?", sessionID, StatusUploaded, now).
		Updates(map[string]any{
			"status": StatusValidating, "validation_worker_id": trimRunes(workerID, 64),
			"validation_attempts": gorm.Expr("validation_attempts + 1"), "updated_at": now,
		})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected != 1 {
		return nil, ErrInvalidTransition
	}
	var session LoginSession
	if err := s.db.WithContext(ctx).Where("id = ?", sessionID).First(&session).Error; err != nil {
		return nil, err
	}
	return &session, nil
}

// RequireConfirmation retains the locally validated encrypted candidate when
// a human identity confirmation is still required. The owning device may
// commit it explicitly before the original session expiry.
func (s *Service) RequireConfirmation(ctx context.Context, sessionID, workerID, code, message string) error {
	now := s.now().UTC()
	res := s.db.WithContext(ctx).Model(&LoginSession{}).
		Where("id = ? AND status = ? AND validation_worker_id = ? AND expires_at > ?", sessionID, StatusValidating, workerID, now).
		Updates(map[string]any{
			"status": StatusConfirmationRequired, "validation_worker_id": "",
			"error_code": trimRunes(code, 64), "error_message": trimRunes(message, 500),
			"confirmation_required_at": now, "validated_at": now, "updated_at": now,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrInvalidTransition
	}
	return s.db.WithContext(ctx).Where("session_id = ?", sessionID).Delete(&EgressToken{}).Error
}

type CommitCandidate func(tx *gorm.DB, session *LoginSession, bundle *BundleV2, canonical []byte) (accountID int64, err error)

func (s *Service) CommitValidated(ctx context.Context, sessionID, workerID string, commit CommitCandidate) error {
	if commit == nil {
		return errors.New("desktop login: commit callback required")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var session LoginSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", sessionID).First(&session).Error; err != nil {
			return err
		}
		if session.Status != StatusValidating || session.ValidationWorkerID != workerID {
			return ErrInvalidTransition
		}
		canonical, bundle, err := s.decryptCandidate(&session)
		if err != nil {
			return err
		}
		accountID, err := commit(tx, &session, bundle, canonical)
		if err != nil {
			return err
		}
		now := s.now().UTC()
		res := tx.Model(&LoginSession{}).
			Where("id = ? AND status = ? AND validation_worker_id = ?", session.ID, StatusValidating, workerID).
			Updates(map[string]any{
				"status": StatusSuccess, "result_account_id": accountID,
				"candidate_cipher": "", "candidate_digest": "", "platform_subject_hash": "", "validation_worker_id": "",
				"validated_at": now, "updated_at": now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrInvalidTransition
		}
		return tx.Where("session_id = ?", session.ID).Delete(&EgressToken{}).Error
	})
}

// CommitRelogin performs the version-checked platform_accounts credential swap
// after the caller has verified the signed local-validation evidence.
func (s *Service) CommitRelogin(ctx context.Context, sessionID, workerID, status, note string, hook CreateAccountHook) error {
	return s.CommitValidated(ctx, sessionID, workerID, func(tx *gorm.DB, session *LoginSession, _ *BundleV2, canonical []byte) (int64, error) {
		accountID, err := s.commitReloginCandidateInTx(tx, session, canonical, status, note, false)
		if err != nil || hook == nil {
			return accountID, err
		}
		return accountID, hook(tx, session, accountID)
	})
}

func (s *Service) commitReloginCandidateInTx(tx *gorm.DB, session *LoginSession, canonical []byte, status, note string, allowUnverifiedSubject bool) (int64, error) {
	if session == nil || !isCredentialUpdateMode(session.Mode) || session.TargetAccountID <= 0 {
		return 0, ErrInvalidTransition
	}
	if err := s.guardAccountWrite(tx, session.TenantID, session.Kind); err != nil {
		return 0, err
	}
	var locked accountOwnership
	accountQuery := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Table("platform_accounts").
		Select("id, tenant_id, platform_code, created_by, is_public_pool, credential_version").
		Where("id = ? AND platform_code = ? AND deleted_at IS NULL", session.TargetAccountID, session.PlatformCode)
	if session.Mode == ModeOpen {
		accountQuery = accountQuery.Where("(tenant_id = ? AND is_public_pool = 0) OR (tenant_id = 0 AND is_public_pool = 1)", session.TenantID)
	} else {
		accountQuery = accountQuery.Where("tenant_id = ? AND is_public_pool = 0", session.TenantID)
	}
	if err := credentialAccountLookupError(accountQuery.Take(&locked).Error); err != nil {
		return 0, err
	}
	if locked.CredentialVersion != session.ExpectedCredentialVersion {
		return 0, ErrCredentialConflict
	}
	cloudBusy, err := cloudBrowserSessionActive(tx, session.Kind, session.TargetAccountID)
	if err != nil {
		return 0, err
	}
	executing, err := cloudAccountExecutionActive(tx, session.Kind, session.TargetAccountID)
	if err != nil {
		return 0, err
	}
	if cloudBusy || executing {
		return 0, ErrAccountBusy
	}
	var bundle platform.CookieBundle
	if err := json.Unmarshal(canonical, &bundle); err != nil {
		return 0, fmt.Errorf("%w: convert Bundle v2 for account commit", ErrCandidateInvalid)
	}
	accounts := platformaccount.NewService(s.db, s.cipher)
	_, err = accounts.CommitCredentialCandidateInTx(tx, platformaccount.CommitCredentialCandidateInput{
		TenantID: session.TenantID, AccountID: session.TargetAccountID,
		PlatformCode: session.PlatformCode, ExpectedVersion: session.ExpectedCredentialVersion,
		Bundle: bundle, Status: status, Note: trimRunes(note, 500),
		PlatformSubjectHash:    session.PlatformSubjectHash,
		AllowPublicPool:        session.Mode == ModeOpen,
		AllowUnverifiedSubject: allowUnverifiedSubject && locked.IsPublicPool == 0,
		RequireVerifiedSubject: locked.IsPublicPool == 1,
	})
	if errors.Is(err, platformaccount.ErrCredentialConflict) {
		return 0, ErrCredentialConflict
	}
	if errors.Is(err, platformaccount.ErrPlatformSubjectMismatch) {
		return 0, ErrPlatformSubject
	}
	if err != nil {
		return 0, err
	}
	return session.TargetAccountID, nil
}

func credentialAccountLookupError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrForbidden
	}
	return err
}

// CandidateBundle decrypts an already claimed, locally validated candidate for
// the final subject/CAS checks. It must never be logged or returned to an API
// response.
func (s *Service) CandidateBundle(session *LoginSession) (*BundleV2, error) {
	_, bundle, err := s.decryptCandidate(session)
	return bundle, err
}

// CommitCreate atomically creates a private platform account and marks the
// desktop session successful after the caller has accepted signed local
// validation evidence.
type CreateAccountHook func(tx *gorm.DB, session *LoginSession, accountID int64) error

func (s *Service) CommitCreate(ctx context.Context, sessionID, workerID, accountName, status, note string, hook CreateAccountHook) error {
	return s.CommitValidated(ctx, sessionID, workerID, func(tx *gorm.DB, session *LoginSession, _ *BundleV2, canonical []byte) (int64, error) {
		if session.Mode != ModeCreate || session.TargetAccountID != 0 {
			return 0, ErrInvalidTransition
		}
		if err := s.guardAccountWrite(tx, session.TenantID, session.Kind); err != nil {
			return 0, err
		}
		var bundle platform.CookieBundle
		if err := json.Unmarshal(canonical, &bundle); err != nil {
			return 0, fmt.Errorf("%w: convert Bundle v2 for account create", ErrCandidateInvalid)
		}
		accounts := platformaccount.NewService(s.db, s.cipher)
		accountID, err := accounts.CreateCredentialCandidateInTx(tx, session.TenantID, session.UserID,
			session.PlatformCode, accountName, bundle, status, trimRunes(note, 500), session.PlatformSubjectHash,
		)
		if err != nil {
			return 0, err
		}
		if hook != nil {
			if err := hook(tx, session, accountID); err != nil {
				return 0, err
			}
		}
		return accountID, nil
	})
}

// ConfirmCandidate atomically commits a retained candidate for its owning
// tenant/user/device. A repeated call after success returns the same status.
func (s *Service) ConfirmCandidate(ctx context.Context, tenantID, userID int64, deviceID, sessionID, status, note string, hook CreateAccountHook) (*SessionStatus, error) {
	var result SessionStatus
	expired := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var session LoginSession
		if err := confirmationSessionLookupError(tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ? AND user_id = ? AND device_id = ?", sessionID, tenantID, userID, deviceID).
			First(&session).Error); err != nil {
			return err
		}
		if session.Status != StatusSuccess && session.Status != StatusConfirmationRequired {
			return ErrInvalidTransition
		}
		now := s.now().UTC()
		if session.Status == StatusConfirmationRequired && !session.ExpiresAt.After(now) {
			if err := tx.Model(&LoginSession{}).Where("id = ? AND status = ?", session.ID, StatusConfirmationRequired).
				Updates(map[string]any{"status": StatusExpired, "candidate_cipher": "", "candidate_digest": "", "platform_subject_hash": "", "validation_worker_id": "", "updated_at": now}).Error; err != nil {
				return err
			}
			if err := tx.Where("session_id = ?", session.ID).Delete(&EgressToken{}).Error; err != nil {
				return err
			}
			expired = true
			return nil
		}
		role, err := confirmationActorRoleInTx(tx, &session, now)
		if err != nil {
			return err
		}
		if session.Status == StatusSuccess {
			result = session.PublicStatus()
			return nil
		}
		if isCredentialUpdateMode(session.Mode) {
			if err := confirmationAccountPermissionInTx(tx, &session, role); err != nil {
				return err
			}
		}
		canonical, _, err := s.decryptCandidate(&session)
		if err != nil {
			return err
		}
		var accountID int64
		if isCredentialUpdateMode(session.Mode) {
			allowUnverified := mayClearSubjectAfterConfirmation(&session)
			accountID, err = s.commitReloginCandidateInTx(tx, &session, canonical, status, note, allowUnverified)
		} else if session.Mode == ModeCreate {
			if err = s.guardAccountWrite(tx, session.TenantID, session.Kind); err == nil {
				var bundle platform.CookieBundle
				err = json.Unmarshal(canonical, &bundle)
				if err == nil {
					accountID, err = platformaccount.NewService(s.db, s.cipher).CreateCredentialCandidateInTx(tx,
						session.TenantID, session.UserID, session.PlatformCode, session.PlatformCode+" 桌面登录账号",
						bundle, status, trimRunes(note, 500), session.PlatformSubjectHash,
					)
				} else {
					err = fmt.Errorf("%w: decode candidate bundle", ErrCandidateInvalid)
				}
			}
		} else {
			err = ErrInvalidTransition
		}
		if err != nil {
			return err
		}
		if hook != nil {
			if err := hook(tx, &session, accountID); err != nil {
				return err
			}
		}
		res := tx.Model(&LoginSession{}).Where("id = ? AND status = ?", session.ID, StatusConfirmationRequired).
			Updates(map[string]any{
				"status": StatusSuccess, "result_account_id": accountID,
				"candidate_cipher": "", "candidate_digest": "", "platform_subject_hash": "", "validation_worker_id": "", "confirmed_at": now,
				"confirmation_source": "desktop_user", "error_code": "", "error_message": "", "updated_at": now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrInvalidTransition
		}
		session.Status = StatusSuccess
		session.ResultAccountID = accountID
		result = session.PublicStatus()
		return tx.Where("session_id = ?", session.ID).Delete(&EgressToken{}).Error
	})
	if err != nil {
		if IsTerminalCandidateCommitError(err) {
			now := s.now().UTC()
			cleanupCtx, cancelCleanup := terminalCandidateCleanupContext(ctx)
			defer cancelCleanup()
			cleanupErr := s.db.WithContext(cleanupCtx).Transaction(func(tx *gorm.DB) error {
				res := tx.Model(&LoginSession{}).
					Where("id = ? AND tenant_id = ? AND user_id = ? AND device_id = ? AND status = ?", sessionID, tenantID, userID, deviceID, StatusConfirmationRequired).
					Updates(map[string]any{
						"status": StatusFailed, "candidate_cipher": "", "candidate_digest": "", "platform_subject_hash": "", "validation_worker_id": "",
						"error_code": "credential_commit_failed", "error_message": "人工确认保存登录态失败；候选凭据已清理", "updated_at": now,
					})
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected == 0 {
					return nil
				}
				return tx.Where("session_id = ?", sessionID).Delete(&EgressToken{}).Error
			})
			if cleanupErr != nil {
				return nil, fmt.Errorf("%w (candidate cleanup failed: %v)", err, cleanupErr)
			}
		}
		return nil, err
	}
	if expired {
		return nil, ErrSessionExpired
	}
	return &result, nil
}

func mayClearSubjectAfterConfirmation(session *LoginSession) bool {
	if session == nil {
		return false
	}
	return session.ErrorCode == "author_confirmation_required" &&
		OptionalSubjectPlatform(session.Kind, session.PlatformCode) && session.PlatformSubjectHash == ""
}

// confirmationActorRoleInTx repeats the mutable parts of DesktopAuth while the
// retained credential is being committed. Locking the device, user and tenant
// rows closes the gap in which an administrator could revoke or downgrade the
// actor after the HTTP middleware check but before the credential swap.
func confirmationActorRoleInTx(tx *gorm.DB, session *LoginSession, now time.Time) (string, error) {
	if tx == nil || session == nil {
		return "", ErrForbidden
	}
	var device Device
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND tenant_id = ? AND user_id = ?", session.DeviceID, session.TenantID, session.UserID).
		Take(&device).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", ErrForbidden
		}
		return "", err
	}
	var current confirmationUser
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Table("users").
		Select("id, tenant_id, role, status, session_version").
		Where("id = ? AND tenant_id = ? AND deleted_at IS NULL", session.UserID, session.TenantID).
		Take(&current).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", ErrForbidden
		}
		return "", err
	}
	var organization confirmationOrganization
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Table("organizations").
		Select("id, org_type, status, service_expires_at").
		Where("id = ? AND deleted_at IS NULL", session.TenantID).
		Take(&organization).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", ErrForbidden
		}
		return "", err
	}
	if !confirmationActorCurrent(&device, &current, &organization, session, now) {
		return "", ErrForbidden
	}
	return current.Role, nil
}

func confirmationActorCurrent(device *Device, current *confirmationUser, organization *confirmationOrganization, session *LoginSession, now time.Time) bool {
	if device == nil || current == nil || organization == nil || session == nil ||
		device.ID != session.DeviceID || device.TenantID != session.TenantID || device.UserID != session.UserID ||
		device.RevokedAt != nil ||
		current.ID != session.UserID || current.TenantID != session.TenantID || current.Status != 1 ||
		current.SessionVersion != device.UserSessionVersion ||
		(current.Role != RoleOrgAdmin && current.Role != RoleOrgUser) ||
		organization.ID != session.TenantID || organization.Status != 1 || organization.OrgType != "enterprise" {
		return false
	}
	return organization.ServiceExpiresAt == nil || organization.ServiceExpiresAt.After(now)
}

func confirmationAccountPermissionInTx(tx *gorm.DB, session *LoginSession, role string) error {
	if tx == nil || session == nil || !isCredentialUpdateMode(session.Mode) || session.TargetAccountID <= 0 {
		return ErrInvalidTransition
	}
	var account accountOwnership
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Table("platform_accounts").
		Select("id, tenant_id, platform_code, created_by, is_public_pool, credential_version").
		Where("id = ? AND deleted_at IS NULL", session.TargetAccountID).
		Take(&account).Error
	if err := credentialAccountLookupError(err); err != nil {
		return err
	}
	if account.PlatformCode != session.PlatformCode {
		return ErrForbidden
	}
	allowed := CanReloginAccount(role, session.TenantID, session.UserID,
		account.TenantID, account.CreatedBy, account.IsPublicPool == 1)
	if session.Mode == ModeOpen {
		allowed = CanOpenAccount(role, session.TenantID, session.UserID,
			account.TenantID, account.CreatedBy, account.IsPublicPool == 1)
	}
	if !allowed {
		return ErrForbidden
	}
	return nil
}

func confirmationSessionLookupError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	return err
}

func terminalCandidateCleanupContext(parent context.Context) (context.Context, context.CancelFunc) {
	base := context.Background()
	if parent != nil {
		base = context.WithoutCancel(parent)
	}
	return context.WithTimeout(base, terminalCandidateCleanupTimeout)
}

// IsTerminalCandidateCommitError identifies definite failures for which retrying
// the same retained secret cannot succeed. Infrastructure and locking failures
// deliberately remain retryable.
func IsTerminalCandidateCommitError(err error) bool {
	return errors.Is(err, ErrCredentialConflict) || errors.Is(err, ErrPlatformSubject) ||
		errors.Is(err, ErrCandidateInvalid) || errors.Is(err, ErrInvalidTransition) ||
		errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrAccountManaged) ||
		errors.Is(err, gorm.ErrRecordNotFound)
}

func (s *Service) CompleteWithError(ctx context.Context, sessionID, workerID, status, code, message string) error {
	if status != StatusFailed && status != StatusActionRequired {
		return ErrInvalidTransition
	}
	now := s.now().UTC()
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&LoginSession{}).
			Where("id = ? AND status = ? AND validation_worker_id = ?", sessionID, StatusValidating, workerID).
			Updates(map[string]any{
				"status": status, "error_code": trimRunes(code, 64), "error_message": trimRunes(message, 500),
				"candidate_cipher": "", "candidate_digest": "", "platform_subject_hash": "", "validation_worker_id": "", "validated_at": now, "updated_at": now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrInvalidTransition
		}
		return tx.Where("session_id = ?", sessionID).Delete(&EgressToken{}).Error
	})
}

func (s *Service) decryptCandidate(session *LoginSession) ([]byte, *BundleV2, error) {
	if session == nil || session.CandidateCipher == "" {
		return nil, nil, ErrInvalidTransition
	}
	plain, err := s.cipher.DecryptWithAAD(session.CandidateCipher, candidateAAD(session))
	if err != nil {
		return nil, nil, fmt.Errorf("%w: decrypt retained candidate", ErrCandidateInvalid)
	}
	var bundle BundleV2
	if err := json.Unmarshal(plain, &bundle); err != nil {
		return nil, nil, fmt.Errorf("%w: decode retained candidate", ErrCandidateInvalid)
	}
	return plain, &bundle, nil
}

func candidateAAD(session *LoginSession) []byte {
	return []byte(fmt.Sprintf("desktop-login:candidate:v2|%s|%s|%d|%d|%s|%s|%d|%d|%s",
		session.ID, session.DeviceID, session.TenantID, session.UserID, session.Kind,
		session.PlatformCode, session.TargetAccountID, session.ExpectedCredentialVersion, session.PlatformSubjectHash))
}

func (s *Service) getOwnedSession(ctx context.Context, tenantID, userID int64, deviceID, sessionID string) (*LoginSession, error) {
	var session LoginSession
	if err := s.db.WithContext(ctx).Where("id = ? AND tenant_id = ? AND user_id = ? AND device_id = ?",
		sessionID, tenantID, userID, deviceID).First(&session).Error; err != nil {
		return nil, ErrNotFound
	}
	return &session, nil
}

func (s *Service) expire(ctx context.Context, sessionID string, now time.Time) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&LoginSession{}).
			Where("id = ? AND status IN ?", sessionID, []string{StatusWaitingCredentials, StatusUploaded, StatusConfirmationRequired}).
			Updates(map[string]any{
				"status": StatusExpired, "candidate_cipher": "", "candidate_digest": "", "platform_subject_hash": "", "validation_worker_id": "", "updated_at": now,
			})
		if res.Error != nil {
			return res.Error
		}
		return tx.Where("session_id = ?", sessionID).Delete(&EgressToken{}).Error
	})
}

// IssueEgressToken is retained as a compatibility surface for pre-cutover
// clients, but the local-network cutover permanently stopped issuing new
// server-egress tickets. ConsumeEgressToken remains available only to drain a
// ticket that was already issued before deployment.
func (s *Service) IssueEgressToken(ctx context.Context, tenantID, userID int64, deviceID, sessionID string) (*EgressTokenResponse, error) {
	_ = ctx
	_ = tenantID
	_ = userID
	_ = deviceID
	_ = sessionID
	return nil, ErrEgressDisabled
}

// ConsumeEgressToken atomically burns a ticket before the target is accepted.
// A failed target validation still consumes it, preventing oracle/replay use.
func (s *Service) ConsumeEgressToken(ctx context.Context, sessionID, token string) (*LoginSession, error) {
	if !validUUID(sessionID) || len(token) != 64 {
		return nil, ErrEgressToken
	}
	hash := sha256.Sum256([]byte(token))
	now := s.now().UTC()
	var claimed LoginSession
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ticket EgressToken
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("token_hash = ? AND session_id = ?", hex.EncodeToString(hash[:]), sessionID).Take(&ticket).Error; err != nil {
			return ErrEgressToken
		}
		if ticket.UsedAt != nil || !ticket.ExpiresAt.After(now) {
			return ErrEgressToken
		}
		if err := tx.Where("id = ? AND tenant_id = ? AND user_id = ? AND device_id = ?", ticket.SessionID,
			ticket.TenantID, ticket.UserID, ticket.DeviceID).Take(&claimed).Error; err != nil {
			return ErrEgressToken
		}
		var device Device
		if err := tx.Where("id = ? AND tenant_id = ? AND user_id = ? AND revoked_at IS NULL",
			ticket.DeviceID, ticket.TenantID, ticket.UserID).Take(&device).Error; err != nil {
			return ErrEgressToken
		}
		if !egressTicketScopeValid(&ticket, &claimed, &device, now) {
			return ErrEgressToken
		}
		var active int64
		if err := tx.Table("users AS u").Joins("JOIN organizations AS o ON o.id = u.tenant_id").
			Where("u.id = ? AND u.tenant_id = ? AND u.status = 1 AND u.session_version = ? AND u.deleted_at IS NULL",
				ticket.UserID, ticket.TenantID, device.UserSessionVersion).
			Where("o.status = 1 AND o.org_type = ? AND o.deleted_at IS NULL", "enterprise").
			Where("o.service_expires_at IS NULL OR o.service_expires_at > ?", now).
			Count(&active).Error; err != nil || active != 1 {
			return ErrEgressToken
		}
		res := tx.Model(&EgressToken{}).Where("id = ? AND used_at IS NULL AND expires_at > ?", ticket.ID, now).
			Update("used_at", now)
		if res.Error != nil || res.RowsAffected != 1 {
			return ErrEgressToken
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &claimed, nil
}

func egressTicketScopeValid(ticket *EgressToken, session *LoginSession, device *Device, now time.Time) bool {
	if ticket == nil || session == nil || device == nil || ticket.UsedAt != nil || !ticket.ExpiresAt.After(now) ||
		ticket.SessionID != session.ID || ticket.TenantID != session.TenantID || ticket.UserID != session.UserID ||
		ticket.DeviceID != session.DeviceID || device.ID != session.DeviceID || device.TenantID != session.TenantID ||
		device.UserID != session.UserID || device.RevokedAt != nil || !device.RefreshExpiresAt.After(now) || session.Status != StatusWaitingCredentials ||
		!session.ExpiresAt.After(now) {
		return false
	}
	return validEgressRoute(session.LockedEgress, session.LockedProxyID)
}

func validEgressRoute(mode string, proxyID int64) bool {
	return (mode == "proxy" && proxyID > 0) || (mode == "direct" && proxyID == 0)
}

func (s *Service) EgressSessionActive(ctx context.Context, sessionID string) bool {
	var count int64
	now := s.now().UTC()
	err := s.db.WithContext(ctx).Table("desktop_login_sessions AS s").
		Joins("JOIN desktop_devices AS d ON d.id = s.device_id AND d.tenant_id = s.tenant_id AND d.user_id = s.user_id").
		Joins("JOIN users AS u ON u.id = s.user_id AND u.tenant_id = s.tenant_id").
		Joins("JOIN organizations AS o ON o.id = s.tenant_id").
		Where("s.id = ? AND s.status = ? AND s.expires_at > ?", sessionID, StatusWaitingCredentials, now).
		Where("((s.locked_egress = ? AND s.locked_proxy_id > 0) OR (s.locked_egress = ? AND s.locked_proxy_id = 0))", "proxy", "direct").
		Where("d.revoked_at IS NULL AND d.refresh_expires_at > ? AND u.status = 1 AND u.session_version = d.user_session_version AND u.deleted_at IS NULL", now).
		Where("o.status = 1 AND o.org_type = ? AND o.deleted_at IS NULL", "enterprise").
		Where("o.service_expires_at IS NULL OR o.service_expires_at > ?", now).
		Count(&count).Error
	return err == nil && count == 1
}

// ValidateTunnelTarget applies the manifest host boundary before any network
// connection is attempted. Only standard web ports are tunnelled.
func ValidateTunnelTarget(session *LoginSession, target string) (string, string, error) {
	if session == nil {
		return "", "", ErrForbidden
	}
	host, port, err := net.SplitHostPort(strings.TrimSpace(target))
	if err != nil || (port != "443" && port != "80") {
		return "", "", ErrForbidden
	}
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" || net.ParseIP(host) != nil {
		return "", "", ErrForbidden
	}
	manifest, err := decodeManifest(session.ManifestJSON)
	if err != nil {
		return "", "", ErrForbidden
	}
	allowedHosts, _ := normalizeAllowedOrigins(manifest.AllowedOrigins)
	if !hostAllowed(host, allowedHosts) {
		return "", "", ErrForbidden
	}
	portAllowed := false
	for _, rawOrigin := range manifest.AllowedOrigins {
		origin, parseErr := url.Parse(strings.TrimSpace(rawOrigin))
		if parseErr != nil || !hostAllowed(host, []string{strings.ToLower(origin.Hostname())}) {
			continue
		}
		allowedPort := origin.Port()
		if allowedPort == "" {
			if strings.EqualFold(origin.Scheme, "https") {
				allowedPort = "443"
			} else if strings.EqualFold(origin.Scheme, "http") {
				allowedPort = "80"
			}
		}
		if port == allowedPort {
			portAllowed = true
			break
		}
	}
	if !portAllowed {
		return "", "", ErrForbidden
	}
	return host, port, nil
}

func newUUID(r io.Reader) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	b := make([]byte, 16)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func validUUID(v string) bool {
	if len(v) != 36 {
		return false
	}
	for i, r := range v {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if r != '-' {
				return false
			}
			continue
		}
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return true
}

func trimRunes(value string, max int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) > max {
		return string(runes[:max])
	}
	return value
}
