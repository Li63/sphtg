package desktoplogin

import (
	"encoding/json"
	"time"
)

type LoginRequest struct {
	Email           string `json:"email"`
	Password        string `json:"password"`
	DeviceName      string `json:"device_name"`
	OS              string `json:"os"`
	ClientVersion   string `json:"client_version"`
	DevicePublicKey string `json:"device_public_key"`
}

type UserView struct {
	ID          int64  `json:"id"`
	TenantID    int64  `json:"tenant_id"`
	Email       string `json:"email"`
	Role        string `json:"role"`
	DisplayName string `json:"display_name"`
}

type LoginResponse struct {
	TokenPair
	DeviceID string   `json:"device_id"`
	User     UserView `json:"user"`
}

type RefreshRequest struct {
	DeviceID     string `json:"device_id"`
	RefreshToken string `json:"refresh_token"`
}

type CreateSessionRequest struct {
	ClientRequestID            string `json:"client_request_id"`
	Kind                       string `json:"kind"`
	PlatformCode               string `json:"platform_code"`
	Mode                       string `json:"mode"`
	TargetAccountID            int64  `json:"target_account_id,omitempty"`
	ConfirmUnverifiableSubject bool   `json:"confirm_unverifiable_subject,omitempty"`
}

type NetworkRoute struct {
	Mode               string `json:"mode"`
	Status             string `json:"status"`
	Location           string `json:"location,omitempty"`
	Message            string `json:"message,omitempty"`
	RequiresTunnel     bool   `json:"requires_tunnel"`
	AllowLocalFallback bool   `json:"allow_local_fallback"`
}

type CreateSessionResponse struct {
	ID                        string           `json:"id"`
	Status                    string           `json:"status"`
	ExpiresAt                 time.Time        `json:"expires_at"`
	Manifest                  PlatformManifest `json:"manifest"`
	ExpectedCredentialVersion uint64           `json:"expected_credential_version"`
	NetworkRoute              NetworkRoute     `json:"network_route"`
}

type EgressTokenResponse struct {
	Token     string    `json:"token"`
	WSURL     string    `json:"ws_url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// OpenSessionRequest deliberately contains no account or tenant identity.
// Both are derived from the signed URL/desktop actor context.
type OpenSessionRequest struct {
	ClientRequestID string `json:"client_request_id"`
	Kind            string `json:"kind"`
}

// OpenSessionResponse is consumed by the native desktop process only. Bundle
// must never be forwarded to the Vue/WebView layer, persisted, or logged.
type OpenSessionResponse struct {
	CreateSessionResponse
	Bundle BundleV2 `json:"bundle"`
}

type UploadRequest struct {
	Bundle          json.RawMessage `json:"bundle"`
	PlatformSubject string          `json:"platform_subject,omitempty"`
	LocalValidation LocalValidation `json:"local_validation"`
}

// LocalValidation is device-signed evidence that the exact normalized bundle
// was checked in the local system Chrome immediately before upload. The server
// recomputes BundleSHA256 and validates the rule/time window before accepting it.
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
