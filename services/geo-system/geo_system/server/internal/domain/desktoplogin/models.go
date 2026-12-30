package desktoplogin

import (
	"encoding/json"
	"time"
)

const (
	KindSelfMedia = "selfmedia"
	KindMetric    = "metric"

	ModeCreate  = "create"
	ModeRelogin = "relogin"
	ModeOpen    = "open"
	ModeCheck   = "check"

	EgressLocal  = "local"
	EgressDirect = "direct" // legacy server-direct tunnel
	EgressProxy  = "proxy"  // legacy server-proxy tunnel

	StatusWaitingCredentials   = "waiting_credentials"
	StatusUploaded             = "uploaded"
	StatusValidating           = "validating"
	StatusConfirmationRequired = "confirmation_required"
	StatusSuccess              = "success"
	StatusFailed               = "failed"
	StatusActionRequired       = "action_required"
	StatusCancelled            = "cancelled"
	StatusExpired              = "expired"
)

// CanTransition documents the only legal session state changes. Database
// updates still include the source status in their WHERE clause so this table
// is enforced under concurrency rather than only in process memory.
func CanTransition(from, to string) bool {
	switch from {
	case StatusWaitingCredentials:
		return to == StatusUploaded || to == StatusCancelled || to == StatusExpired
	case StatusUploaded:
		return to == StatusValidating || to == StatusActionRequired || to == StatusConfirmationRequired || to == StatusCancelled || to == StatusExpired
	case StatusValidating:
		return to == StatusSuccess || to == StatusFailed || to == StatusActionRequired || to == StatusConfirmationRequired || to == StatusCancelled
	case StatusConfirmationRequired:
		return to == StatusSuccess || to == StatusFailed || to == StatusCancelled || to == StatusExpired
	default:
		return false
	}
}

const (
	DefaultAccessTTL  = 15 * time.Minute
	DefaultRefreshTTL = 30 * 24 * time.Hour
	DefaultSessionTTL = 15 * time.Minute
	DefaultOpenTTL    = 15 * time.Minute
)

// Device is one desktop installation authorized by a portal user. Token
// plaintext is returned only when issued; only SHA-256 hashes are persisted.
type Device struct {
	ID                 string     `gorm:"type:char(36);primaryKey" json:"id"`
	TenantID           int64      `gorm:"not null;index" json:"tenant_id"`
	UserID             int64      `gorm:"not null;index" json:"user_id"`
	Name               string     `gorm:"size:120;not null" json:"name"`
	OS                 string     `gorm:"size:40;not null;default:''" json:"os"`
	ClientVersion      string     `gorm:"size:40;not null;default:''" json:"client_version"`
	PublicKey          []byte     `gorm:"type:varbinary(32);not null" json:"-"`
	AccessTokenHash    string     `gorm:"size:64;not null;uniqueIndex" json:"-"`
	AccessExpiresAt    time.Time  `gorm:"not null" json:"access_expires_at"`
	RefreshTokenHash   string     `gorm:"size:64;not null;uniqueIndex" json:"-"`
	RefreshExpiresAt   time.Time  `gorm:"not null" json:"refresh_expires_at"`
	UserSessionVersion uint64     `gorm:"not null;default:0" json:"-"`
	RevokedAt          *time.Time `json:"revoked_at,omitempty"`
	LastSeenAt         *time.Time `json:"last_seen_at,omitempty"`
	LastSeenIP         string     `gorm:"size:45;not null;default:''" json:"-"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

func (Device) TableName() string { return "desktop_devices" }

// LoginSession is a local-login credential handoff. CandidateCipher contains
// an application-encrypted Bundle v2 and is never serialized to API clients.
type LoginSession struct {
	ID                        string          `gorm:"type:char(36);primaryKey" json:"id"`
	TenantID                  int64           `gorm:"not null;index" json:"tenant_id"`
	UserID                    int64           `gorm:"not null;index" json:"user_id"`
	DeviceID                  string          `gorm:"type:char(36);not null;index" json:"device_id"`
	ClientRequestID           string          `gorm:"type:char(36);not null" json:"client_request_id"`
	Kind                      string          `gorm:"size:20;not null" json:"kind"`
	PlatformCode              string          `gorm:"size:40;not null" json:"platform_code"`
	Mode                      string          `gorm:"size:20;not null" json:"mode"`
	TargetAccountID           int64           `gorm:"not null;default:0" json:"target_account_id,omitempty"`
	ExpectedCredentialVersion uint64          `gorm:"not null;default:0" json:"expected_credential_version"`
	ResultAccountID           int64           `gorm:"not null;default:0" json:"result_account_id,omitempty"`
	Status                    string          `gorm:"size:32;not null" json:"status"`
	ManifestJSON              json.RawMessage `gorm:"column:manifest;type:json;not null" json:"-"`
	PlatformSubjectHash       string          `gorm:"size:64;not null;default:''" json:"-"`
	CandidateCipher           string          `gorm:"type:mediumtext" json:"-"`
	CandidateDigest           string          `gorm:"size:64;not null;default:''" json:"-"`
	ValidationWorkerID        string          `gorm:"size:64;not null;default:''" json:"-"`
	ValidationAttempts        int             `gorm:"not null;default:0" json:"-"`
	LockedEgress              string          `gorm:"size:20;not null;default:'unknown'" json:"locked_egress"`
	LockedProxyID             int64           `gorm:"not null;default:0" json:"locked_proxy_id,omitempty"`
	ValidationSource          string          `gorm:"size:16;not null;default:'cloud'" json:"-"`
	LocalValidationDigest     string          `gorm:"size:64;not null;default:''" json:"-"`
	LocalValidationAccount    string          `gorm:"size:120;not null;default:''" json:"-"`
	LocalValidatedAt          *time.Time      `json:"-"`
	ErrorCode                 string          `gorm:"size:64;not null;default:''" json:"error_code,omitempty"`
	ErrorMessage              string          `gorm:"size:500;not null;default:''" json:"error_message,omitempty"`
	ExpiresAt                 time.Time       `gorm:"not null" json:"expires_at"`
	UploadedAt                *time.Time      `json:"uploaded_at,omitempty"`
	ValidatedAt               *time.Time      `json:"validated_at,omitempty"`
	ConfirmationRequiredAt    *time.Time      `json:"confirmation_required_at,omitempty"`
	ConfirmedAt               *time.Time      `json:"confirmed_at,omitempty"`
	ConfirmationSource        string          `gorm:"size:20;not null;default:''" json:"confirmation_source,omitempty"`
	ConfirmationSupported     bool            `gorm:"not null;default:0" json:"-"`
	CreatedAt                 time.Time       `json:"created_at"`
	UpdatedAt                 time.Time       `json:"updated_at"`
}

func (LoginSession) TableName() string { return "desktop_login_sessions" }

type PlatformManifest struct {
	Kind                string     `json:"kind"`
	PlatformCode        string     `json:"platform_code"`
	Name                string     `json:"name"`
	Compatibility       string     `json:"compatibility"`
	LoginURL            string     `json:"login_url"`
	HomeURL             string     `json:"home_url"`
	AllowedOrigins      []string   `json:"allowed_origins"`
	AuthCookieNames     []string   `json:"auth_cookie_names,omitempty"`
	AuthCookieGroups    [][]string `json:"auth_cookie_groups,omitempty"`
	RequiredCookieNames []string   `json:"required_cookie_names,omitempty"`
	// LoginRule is a deliberately reduced metric rule used only for local login
	// completion detection. It never contains send/probe/publish configuration.
	LoginRule           json.RawMessage `json:"login_rule,omitempty"`
	RuleVersion         string          `json:"rule_version"`
	BundleSchemaVersion int             `json:"bundle_schema_version"`
	MinClientVersion    string          `json:"min_client_version"`
	CanCreate           bool            `json:"can_create"`
}

type AccountView struct {
	ID                          int64      `json:"id"`
	Kind                        string     `json:"kind"`
	PlatformCode                string     `json:"platform_code"`
	AccountName                 string     `json:"account_name"`
	ObservedAuthorName          string     `json:"observed_author_name,omitempty"`
	AuthorProbeState            string     `json:"author_probe_state,omitempty"`
	Status                      string     `json:"status"`
	LastCheckAt                 *time.Time `json:"last_check_at,omitempty"`
	CreatedAt                   time.Time  `json:"created_at"`
	CreatedBy                   int64      `json:"created_by"`
	CredentialVersion           uint64     `json:"credential_version"`
	IsPublicPool                bool       `json:"is_public_pool"`
	CanOpen                     bool       `json:"can_open"`
	CanCheck                    bool       `json:"can_check"`
	CanRelogin                  bool       `json:"can_relogin"`
	CanRename                   bool       `json:"can_rename"`
	CanDelete                   bool       `json:"can_delete"`
	DisabledReason              string     `json:"disabled_reason,omitempty"`
	RequiresSubjectConfirmation bool       `json:"requires_subject_confirmation,omitempty"`
}

type EgressToken struct {
	ID        int64     `gorm:"primaryKey"`
	TokenHash string    `gorm:"size:64;not null;uniqueIndex"`
	SessionID string    `gorm:"type:char(36);not null;index"`
	TenantID  int64     `gorm:"not null"`
	UserID    int64     `gorm:"not null"`
	DeviceID  string    `gorm:"type:char(36);not null"`
	ExpiresAt time.Time `gorm:"not null"`
	UsedAt    *time.Time
	CreatedAt time.Time
}

func (EgressToken) TableName() string { return "desktop_egress_tokens" }

type SessionStatus struct {
	ID              string    `json:"id"`
	Status          string    `json:"status"`
	ErrorCode       string    `json:"error_code,omitempty"`
	ErrorMessage    string    `json:"error_message,omitempty"`
	ResultAccountID int64     `json:"result_account_id,omitempty"`
	ExpiresAt       time.Time `json:"expires_at"`
}

type PendingSession struct {
	SessionStatus
	Manifest                  PlatformManifest `json:"manifest"`
	ExpectedCredentialVersion uint64           `json:"expected_credential_version"`
	NetworkRoute              NetworkRoute     `json:"network_route"`
	Mode                      string           `json:"mode"`
	TargetAccountID           int64            `json:"target_account_id"`
	AccountName               string           `json:"account_name"`
	IsPublicPool              bool             `json:"is_public_pool"`
}

func (s *LoginSession) PublicStatus() SessionStatus {
	return SessionStatus{
		ID: s.ID, Status: s.Status, ErrorCode: s.ErrorCode,
		ErrorMessage: s.ErrorMessage, ResultAccountID: s.ResultAccountID,
		ExpiresAt: s.ExpiresAt,
	}
}
