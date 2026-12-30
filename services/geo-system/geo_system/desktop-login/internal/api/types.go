package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/yuanxujie/geo-system/desktop-login/internal/auth"
)

type ID string

func (id *ID) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		*id = ""
		return nil
	}
	if data[0] == '"' {
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*id = ID(value)
		return nil
	}
	var value int64
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("invalid id: %w", err)
	}
	*id = ID(strconv.FormatInt(value, 10))
	return nil
}

func (id ID) MarshalJSON() ([]byte, error) { return json.Marshal(string(id)) }

type LoginRequest struct {
	Email           string `json:"email"`
	Password        string `json:"password"`
	DeviceName      string `json:"device_name"`
	OS              string `json:"os"`
	ClientVersion   string `json:"client_version"`
	DevicePublicKey string `json:"device_public_key"`
}

type LoginResponse struct {
	AccessToken      string    `json:"access_token"`
	AccessExpiresAt  time.Time `json:"access_expires_at"`
	RefreshToken     string    `json:"refresh_token"`
	RefreshExpiresAt time.Time `json:"refresh_expires_at"`
	DeviceID         string    `json:"device_id"`
	User             auth.User `json:"user"`
}

type BrandingResponse struct {
	Matched   bool   `json:"matched"`
	BrandName string `json:"brand_name"`
	LogoURL   string `json:"logo_url"`
}

type RefreshRequest struct {
	DeviceID     string `json:"device_id"`
	RefreshToken string `json:"refresh_token"`
}

type RefreshResponse struct {
	AccessToken      string    `json:"access_token"`
	AccessExpiresAt  time.Time `json:"access_expires_at"`
	RefreshToken     string    `json:"refresh_token,omitempty"`
	RefreshExpiresAt time.Time `json:"refresh_expires_at,omitempty"`
	DeviceID         string    `json:"device_id"`
	User             auth.User `json:"user"`
}

type PlatformManifest struct {
	Kind                string          `json:"kind"`
	PlatformCode        string          `json:"platform_code"`
	Name                string          `json:"name"`
	Compatibility       string          `json:"compatibility"`
	CanCreate           bool            `json:"can_create"`
	LoginURL            string          `json:"login_url"`
	HomeURL             string          `json:"home_url"`
	AllowedOrigins      []string        `json:"allowed_origins"`
	AuthCookieNames     []string        `json:"auth_cookie_names,omitempty"`
	AuthCookieGroups    [][]string      `json:"auth_cookie_groups,omitempty"`
	RequiredCookieNames []string        `json:"required_cookie_names,omitempty"`
	LoginRule           json.RawMessage `json:"login_rule,omitempty"`
	RuleVersion         string          `json:"rule_version"`
	BundleSchemaVersion int             `json:"bundle_schema_version"`
	MinClientVersion    string          `json:"min_client_version"`
}

type AccountView struct {
	ID                          int64      `json:"id"`
	Kind                        string     `json:"kind"`
	PlatformCode                string     `json:"platform_code"`
	AccountName                 string     `json:"account_name"`
	ObservedAuthorName          string     `json:"observed_author_name,omitempty"`
	AuthorProbeState            string     `json:"author_probe_state,omitempty"`
	Status                      string     `json:"status"`
	CreatedBy                   int64      `json:"created_by"`
	CreatedAt                   time.Time  `json:"created_at"`
	LastCheckAt                 *time.Time `json:"last_check_at,omitempty"`
	CredentialVersion           int64      `json:"credential_version"`
	CanOpen                     bool       `json:"can_open"`
	CanCheck                    bool       `json:"can_check"`
	CanRelogin                  bool       `json:"can_relogin"`
	CanRename                   bool       `json:"can_rename"`
	CanDelete                   bool       `json:"can_delete"`
	DisabledReason              string     `json:"disabled_reason,omitempty"`
	RequiresSubjectConfirmation bool       `json:"requires_subject_confirmation"`
	IsPublicPool                bool       `json:"is_public_pool"`
}

type AccountKindRequest struct {
	Kind string `json:"kind"`
}

type RenameAccountRequest struct {
	Kind        string `json:"kind"`
	AccountName string `json:"account_name"`
}

type OpenAccountRequest struct {
	ClientRequestID string `json:"client_request_id"`
	Kind            string `json:"kind"`
}

type CreateSessionRequest struct {
	ClientRequestID            string `json:"client_request_id"`
	Kind                       string `json:"kind"`
	PlatformCode               string `json:"platform_code"`
	Mode                       string `json:"mode"`
	TargetAccountID            int64  `json:"target_account_id,omitempty"`
	ConfirmUnverifiableSubject bool   `json:"confirm_unverifiable_subject,omitempty"`
}

// NetworkRoute is deliberately non-sensitive. Proxy endpoints and provider
// credentials are never part of desktop API response models.
type NetworkRoute struct {
	Mode               string `json:"mode,omitempty"`
	Status             string `json:"status,omitempty"`
	Location           string `json:"location,omitempty"`
	Message            string `json:"message,omitempty"`
	RequiresTunnel     bool   `json:"requires_tunnel,omitempty"`
	AllowLocalFallback bool   `json:"allow_local_fallback,omitempty"`
}

type LoginSession struct {
	ID                        ID               `json:"id"`
	Status                    string           `json:"status"`
	ExpiresAt                 time.Time        `json:"expires_at"`
	Manifest                  PlatformManifest `json:"manifest"`
	ExpectedCredentialVersion int64            `json:"expected_credential_version"`
	NetworkRoute              NetworkRoute     `json:"network_route,omitempty"`
}

// OpenSessionResponse is intentionally consumed only by the native process.
// Bundle must never cross the Wails binding into the frontend.
type OpenSessionResponse struct {
	ID                        ID               `json:"id"`
	Status                    string           `json:"status"`
	ExpiresAt                 time.Time        `json:"expires_at"`
	Manifest                  PlatformManifest `json:"manifest"`
	ExpectedCredentialVersion int64            `json:"expected_credential_version"`
	NetworkRoute              NetworkRoute     `json:"network_route,omitempty"`
	Bundle                    BundleV2         `json:"bundle"`
}

// DryRunPublishConfigResponse is native-only sensitive account data. Never
// return this type through Wails bindings or persist it in frontend state.
type DryRunPublishConfigResponse struct {
	AccountID           int64             `json:"account_id"`
	PlatformCode        string            `json:"platform_code"`
	AccountName         string            `json:"account_name"`
	LoginName           string            `json:"login_name"`
	PlatformSubjectHash string            `json:"platform_subject_hash"`
	CredentialVersion   int64             `json:"credential_version"`
	ExtraConfig         map[string]string `json:"extra_config"`
	SensitiveConfig     map[string]string `json:"sensitive_config"`
}

// InternalPreSubmitPreflight is a signed, native-only, read-only check. A
// response other than clear must stop the local Toutiao sample before writing.
type InternalPreSubmitPreflightRequest struct {
	SessionID    ID     `json:"session_id"`
	PlatformCode string `json:"platform_code"`
	SampleTitle  string `json:"sample_title"`
}

type InternalPreSubmitPreflightResponse struct {
	Status           string `json:"status"`
	Reason           string `json:"reason"`
	SameTitleRecords int    `json:"same_title_records"`
	ActiveSessions   int    `json:"active_sessions"`
}

func (r OpenSessionResponse) Session() LoginSession {
	return LoginSession{
		ID: r.ID, Status: r.Status, ExpiresAt: r.ExpiresAt, Manifest: r.Manifest,
		ExpectedCredentialVersion: r.ExpectedCredentialVersion, NetworkRoute: r.NetworkRoute,
	}
}

// EgressTokenResponse is consumed only by native Go code. It must never be
// returned through Wails bindings or persisted to disk.
type EgressTokenResponse struct {
	Token     string    `json:"token"`
	WSURL     string    `json:"ws_url"`
	ExpiresAt time.Time `json:"expires_at"`
}

type UploadCredentialsRequest struct {
	Bundle          BundleV2        `json:"bundle"`
	PlatformSubject string          `json:"platform_subject,omitempty"`
	LocalValidation LocalValidation `json:"local_validation"`
}

type LocalValidation struct {
	LoggedIn     bool      `json:"logged_in"`
	CheckedAt    time.Time `json:"checked_at"`
	BundleSHA256 string    `json:"bundle_sha256"`
	RuleVersion  string    `json:"rule_version"`
	AccountName  string    `json:"account_name,omitempty"`
}

type CompleteLocalCheckRequest struct {
	Outcome      string    `json:"outcome"`
	CheckedAt    time.Time `json:"checked_at"`
	BundleSHA256 string    `json:"bundle_sha256"`
	RuleVersion  string    `json:"rule_version"`
	AccountName  string    `json:"account_name,omitempty"`
}

type SessionStatus struct {
	ID              ID        `json:"id"`
	Status          string    `json:"status"`
	ErrorCode       string    `json:"error_code,omitempty"`
	ErrorMessage    string    `json:"error_message,omitempty"`
	ResultAccountID int64     `json:"result_account_id,omitempty"`
	ExpiresAt       time.Time `json:"expires_at"`
}

// PendingSession is an uploaded desktop candidate that no longer needs a live
// local browser. It can be resumed after the desktop application restarts.
type PendingSession struct {
	ID                        ID               `json:"id"`
	Status                    string           `json:"status"`
	ExpiresAt                 time.Time        `json:"expires_at"`
	Manifest                  PlatformManifest `json:"manifest"`
	ExpectedCredentialVersion int64            `json:"expected_credential_version"`
	NetworkRoute              NetworkRoute     `json:"network_route,omitempty"`
	Mode                      string           `json:"mode"`
	TargetAccountID           int64            `json:"target_account_id,omitempty"`
	AccountName               string           `json:"account_name,omitempty"`
	IsPublicPool              bool             `json:"is_public_pool"`
}

func (p PendingSession) Session() LoginSession {
	return LoginSession{
		ID: p.ID, Status: p.Status, ExpiresAt: p.ExpiresAt, Manifest: p.Manifest,
		ExpectedCredentialVersion: p.ExpectedCredentialVersion, NetworkRoute: p.NetworkRoute,
	}
}

type CookieV2 struct {
	Name         string  `json:"name"`
	Value        string  `json:"value"`
	Domain       string  `json:"domain,omitempty"`
	Path         string  `json:"path,omitempty"`
	Secure       bool    `json:"secure,omitempty"`
	HTTPOnly     bool    `json:"http_only,omitempty"`
	Expires      float64 `json:"expires,omitempty"`
	SameSite     string  `json:"same_site,omitempty"`
	PartitionKey string  `json:"partition_key,omitempty"`
}

type OriginStorage struct {
	Origin         string            `json:"origin"`
	LocalStorage   map[string]string `json:"local_storage,omitempty"`
	SessionStorage map[string]string `json:"session_storage,omitempty"`
}

type BundleV2 struct {
	SchemaVersion  int               `json:"schema_version"`
	Domain         string            `json:"domain"`
	PrimaryOrigin  string            `json:"primary_origin"`
	Cookies        []CookieV2        `json:"cookies"`
	Origins        []OriginStorage   `json:"origins"`
	LocalStorage   map[string]string `json:"local_storage,omitempty"`
	SessionStorage map[string]string `json:"session_storage,omitempty"`
	Extra          map[string]string `json:"extra,omitempty"`
	CapturedAt     time.Time         `json:"captured_at"`
	BrowserVersion string            `json:"browser_version,omitempty"`
	RuleVersion    string            `json:"rule_version,omitempty"`
}

type listPlatformsResponse struct {
	Items []PlatformManifest `json:"items"`
}

type listAccountsResponse struct {
	Items []AccountView `json:"items"`
}

type PublishTaskAsset struct {
	ID        string `json:"id"`
	SourceRef string `json:"source_ref"`
	Kind      string `json:"kind"`
}

type PublishTaskArticle struct {
	ID       int64    `json:"id"`
	Title    string   `json:"title"`
	Content  string   `json:"content"`
	Summary  string   `json:"summary"`
	CoverURL string   `json:"cover_url"`
	Keywords []string `json:"keywords"`
}

type PublishTaskAccount struct {
	ID                  int64             `json:"id"`
	TenantID            int64             `json:"tenant_id"`
	PlatformCode        string            `json:"platform_code"`
	AccountName         string            `json:"account_name"`
	LoginName           string            `json:"login_name"`
	PlatformSubjectHash string            `json:"platform_subject_hash,omitempty"`
	Cookies             BundleV2          `json:"cookies"`
	ExtraConfig         map[string]string `json:"extra_config"`
	SensitiveConfig     map[string]string `json:"sensitive_config"`
}

type PublishTask struct {
	RecordID            int64              `json:"record_id"`
	AttemptID           string             `json:"attempt_id"`
	LeaseID             string             `json:"lease_id"`
	CheckpointChallenge string             `json:"checkpoint_challenge"`
	LeaseUntil          time.Time          `json:"lease_until"`
	PlatformCode        string             `json:"platform_code"`
	FinalSubmitMode     string             `json:"final_submit_mode,omitempty"`
	DeclareAIGenerated  bool               `json:"declare_ai_generated"`
	ScheduledAt         *time.Time         `json:"scheduled_at,omitempty"`
	Article             PublishTaskArticle `json:"article"`
	Account             PublishTaskAccount `json:"account"`
	Assets              []PublishTaskAsset `json:"assets"`
	MaxAssetBytes       int64              `json:"max_asset_bytes"`
	MaxTotalAssetBytes  int64              `json:"max_total_asset_bytes"`
}

type DesktopDryRunRequest struct {
	AccountID          int64 `json:"account_id"`
	ArticleID          int64 `json:"article_id"`
	DeclareAIGenerated bool  `json:"declare_ai_generated"`
}

type DesktopDryRunPrepare struct {
	RunID          string      `json:"run_id"`
	ExpiresAt      time.Time   `json:"expires_at"`
	SnapshotDigest string      `json:"snapshot_digest"`
	Task           PublishTask `json:"task"`
}

type DesktopDryRunCompleteRequest struct {
	Status              string `json:"status"`
	PlatformPostID      string `json:"platform_post_id"`
	OpenedEditor        bool   `json:"opened_editor"`
	CheckpointRequested bool   `json:"checkpoint_requested"`
}

type DesktopDryRunCompleteResponse struct {
	Status     string     `json:"status"`
	EvidenceAt *time.Time `json:"evidence_at,omitempty"`
}

// PublishClaimResult reports conclusive task-preparation failures that the
// server terminalized while scanning the queue, together with the next task (if
// any). A transport error remains distinct because its outcome is uncertain.
type PublishClaimResult struct {
	Task              *PublishTask `json:"task"`
	FailedBeforeStart uint64       `json:"failed_before_start"`
	PendingDesktop    int64        `json:"pending_desktop"`
	BlockedReason     string       `json:"blocked_reason,omitempty"`
}

type PublishTaskEvent struct {
	AttemptID       string          `json:"attempt_id"`
	LeaseID         string          `json:"lease_id"`
	EventSequence   uint64          `json:"event_sequence"`
	AgentName       string          `json:"agent_name"`
	EventType       string          `json:"event_type"`
	ControlMode     string          `json:"control_mode"`
	CurrentStep     string          `json:"current_step"`
	ProgressPercent uint8           `json:"progress_percent"`
	Payload         json.RawMessage `json:"payload,omitempty"`
	OccurredAt      time.Time       `json:"occurred_at"`
}

type PublishControl struct {
	CancelRequested bool   `json:"cancel_requested"`
	ControlMode     string `json:"control_mode"`
	Status          string `json:"status"`
}

// FinalSubmitCheckpointResponse carries a one-shot authorization. A replay
// may be acknowledged by the server as already persisted, but Armed remains
// false so the desktop client cannot treat that response as permission for a
// second final click.
type FinalSubmitCheckpointResponse struct {
	OK             bool `json:"ok"`
	Armed          bool `json:"armed"`
	AlreadyStarted bool `json:"already_started"`
}

type PublishCompleteRequest struct {
	AttemptID         string     `json:"attempt_id"`
	LeaseID           string     `json:"lease_id"`
	EventSequence     uint64     `json:"event_sequence"`
	PlatformPostID    string     `json:"platform_post_id"`
	PublishedURL      string     `json:"published_url"`
	SubmissionReceipt string     `json:"submission_receipt,omitempty"`
	PublishedAt       *time.Time `json:"published_at,omitempty"`
}

type DownloadedAsset struct {
	ContentType string
	SHA256      string
	Size        int64
}
