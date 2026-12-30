// Package apikey manages enterprise portal API keys for programmatic and MCP access.
package apikey

import (
	"context"
	"errors"
	"time"

	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

const (
	// KeyPrefix is the fixed prefix for all enterprise portal API keys.
	KeyPrefix = "geo_pk_"

	// keyPrefixDisplayLen is the number of leading characters persisted for display.
	keyPrefixDisplayLen = 15

	// StatusActive indicates an active API key.
	StatusActive int8 = 1
	// StatusRevoked indicates a revoked API key.
	StatusRevoked int8 = 0
)

var (
	ErrNotFound        = errors.New("API 密钥不存在")
	ErrInvalidName     = errors.New("密钥名称长度需为 1~100 个字符")
	ErrInvalidBindUser = errors.New("绑定的成员不存在、已停用或不属于当前企业")
	ErrInvalidKey      = errors.New("invalid api key")
	ErrKeyRevoked      = errors.New("api key revoked")
	ErrKeyExpired      = errors.New("api key expired")
	ErrUserDisabled    = errors.New("bound user disabled")
)

// APIKey corresponds to the portal_api_keys table.
type APIKey struct {
	ID         int64      `gorm:"primaryKey" json:"id"`
	TenantID   int64      `gorm:"not null" json:"tenant_id"`
	UserID     int64      `gorm:"not null" json:"user_id"`
	CreatedBy  int64      `gorm:"not null" json:"created_by"`
	Name       string     `gorm:"size:100;not null" json:"name"`
	KeyPrefix  string     `gorm:"size:24;not null" json:"key_prefix"`
	KeyHash    string     `gorm:"size:64;not null;uniqueIndex:uk_portal_api_keys_hash" json:"-"`
	Status     int8       `gorm:"not null;default:1" json:"status"`
	ExpiresAt  *time.Time `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	LastUsedIP string     `gorm:"size:45;not null;default:''" json:"last_used_ip"`
	RevokedAt  *time.Time `json:"revoked_at"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

func (APIKey) TableName() string { return "portal_api_keys" }

// APIKeyView enriches an APIKey with its bound user's profile fields.
type APIKeyView struct {
	APIKey
	UserName  string `json:"user_name"`
	UserEmail string `json:"user_email"`
	UserRole  string `json:"user_role"`
}

// CreateInput defines parameters for issuing a new enterprise API key.
type CreateInput struct {
	TenantID   int64
	CreatorID  int64
	BindUserID int64
	Name       string
	ExpiresAt  *time.Time
}

// CreateResult contains the newly created key metadata and the one-time plaintext key.
type CreateResult struct {
	Item     APIKeyView `json:"item"`
	PlainKey string     `json:"key"`
}

// ResolvedKey represents a verified API key identity for request authentication.
type ResolvedKey struct {
	KeyID    int64
	UserID   int64
	TenantID int64
	Role     jwt.Role
}

// Resolver authenticates a raw API key and returns its bound identity.
type Resolver interface {
	Resolve(ctx context.Context, rawKey, clientIP string) (*ResolvedKey, error)
}
